package oaichat

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatCompletionsRequestToResponsesRequestInstructionsAndTools(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(1),
		Messages: []dto.Message{
			{Role: "system", Content: "system rules"},
			{Role: "developer", Content: "developer rules"},
			{Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "look"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.png"}},
			}},
			assistantMessageWithTool("partial text", "call_1", "lookup", `{"q":"x"}`),
			{Role: "tool", ToolCallId: "call_1", Content: "tool result"},
		},
	}

	got, err := ChatCompletionsRequestToResponsesRequest(req)
	require.NoError(t, err)

	assert.Equal(t, "gpt-test", got.Model)
	assert.Equal(t, `"system rules\n\ndeveloper rules"`, string(got.Instructions))
	assert.Equal(t, "input_image", gjson.GetBytes(got.Input, "0.content.1.type").String())
	assert.Equal(t, "function_call", gjson.GetBytes(got.Input, "2.type").String())
	assert.Equal(t, "call_1", gjson.GetBytes(got.Input, "2.call_id").String())
	assert.Equal(t, "function_call_output", gjson.GetBytes(got.Input, "3.type").String())
}

func TestChatCompletionsRequestToResponsesRequestPreservesPromptCacheKey(t *testing.T) {
	t.Run("present", func(t *testing.T) {
		key := "session-\"quoted\"\\path\n世界"
		got, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
			Model:                "gpt-test",
			Messages:             []dto.Message{{Role: "user", Content: "hello"}},
			PromptCacheKey:       key,
			PromptCacheOptions:   json.RawMessage(`{"ttl":"12h"}`),
			PromptCacheRetention: json.RawMessage(`"24h"`),
		})
		require.NoError(t, err)

		keyRaw, err := kitutil.Marshal(key)
		require.NoError(t, err)
		assert.Equal(t, keyRaw, []byte(got.PromptCacheKey))

		encoded, err := kitutil.Marshal(got)
		require.NoError(t, err)
		assert.Equal(t, key, gjson.GetBytes(encoded, "prompt_cache_key").String())
		assert.Equal(t, "12h", gjson.GetBytes(encoded, "prompt_cache_options.ttl").String())
		assert.Equal(t, "24h", gjson.GetBytes(encoded, "prompt_cache_retention").String())
	})

	t.Run("absent", func(t *testing.T) {
		got, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
			Model:    "gpt-test",
			Messages: []dto.Message{{Role: "user", Content: "hello"}},
		})
		require.NoError(t, err)

		encoded, err := kitutil.Marshal(got)
		require.NoError(t, err)
		assert.False(t, gjson.GetBytes(encoded, "prompt_cache_key").Exists())
	})
}

func TestChatCompletionsRequestToResponsesRequestPreservesQwenThinkingBudget(t *testing.T) {
	tests := []struct {
		name   string
		budget json.RawMessage
		want   int64
	}{
		{name: "positive budget", budget: json.RawMessage(`128`), want: 128},
		{name: "zero budget", budget: json.RawMessage(`0`), want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &dto.GeneralOpenAIRequest{
				Model:          "qwen-plus",
				EnableThinking: json.RawMessage(`true`),
				ThinkingBudget: tt.budget,
				Messages: []dto.Message{
					{Role: "user", Content: "hello"},
				},
			}

			got, err := ChatCompletionsRequestToResponsesRequest(req)
			require.NoError(t, err)
			assert.Equal(t, tt.budget, got.ThinkingBudget)

			encoded, err := kitutil.Marshal(got)
			require.NoError(t, err)

			assert.True(t, gjson.GetBytes(encoded, "enable_thinking").Bool())
			value := gjson.GetBytes(encoded, "thinking_budget")
			assert.True(t, value.Exists())
			assert.Equal(t, tt.want, value.Int())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestRejectsMultipleChoices(t *testing.T) {
	_, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(2),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "n>1")
}

func TestChatCompletionsRequestToResponsesRequestPreservesPenalties(t *testing.T) {
	tests := []struct {
		name          string
		frequency     *float64
		frequencyWant json.RawMessage
		presence      *float64
		presenceWant  json.RawMessage
	}{
		{
			name:          "positive values",
			frequency:     lo.ToPtr(0.5),
			frequencyWant: json.RawMessage(`0.5`),
			presence:      lo.ToPtr(1.5),
			presenceWant:  json.RawMessage(`1.5`),
		},
		{
			name:          "explicit zero values",
			frequency:     lo.ToPtr(0.0),
			frequencyWant: json.RawMessage(`0`),
			presence:      lo.ToPtr(0.0),
			presenceWant:  json.RawMessage(`0`),
		},
		{
			name:      "unset stays nil",
			frequency: nil,
			presence:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
				Model:            "gpt-test",
				Messages:         []dto.Message{{Role: "user", Content: "hello"}},
				FrequencyPenalty: tt.frequency,
				PresencePenalty:  tt.presence,
			})
			require.NoError(t, err)

			assert.Equal(t, tt.frequencyWant, got.FrequencyPenalty)
			assert.Equal(t, tt.presenceWant, got.PresencePenalty)
		})
	}
}

func assistantMessageWithTool(content string, id string, name string, args string) dto.Message {
	msg := dto.Message{Role: "assistant", Content: content}
	msg.SetToolCalls([]dto.ToolCallRequest{
		{
			ID:   id,
			Type: "function",
			Function: dto.FunctionRequest{
				Name:      name,
				Arguments: args,
			},
		},
	})
	return msg
}

func TestChatCompletionsRequestToResponsesRequestImageDetail(t *testing.T) {
	tests := []struct {
		name     string
		imageURL any
		want     string
	}{
		{name: "object without detail defaults to auto", imageURL: map[string]any{"url": "https://example.test/a.png"}, want: "auto"},
		{name: "low detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "low"}, want: "low"},
		{name: "high detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "high"}, want: "high"},
		{name: "auto detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "auto"}, want: "auto"},
		{name: "original detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "original"}, want: "original"},
		{name: "unknown detail falls back to auto", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "bogus"}, want: "auto"},
		{name: "plain string url defaults to auto", imageURL: "https://example.test/a.png", want: "auto"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
				Model: "gpt-test",
				Messages: []dto.Message{{Role: "user", Content: []any{
					map[string]any{"type": "image_url", "image_url": tt.imageURL},
				}}},
			})
			require.NoError(t, err)

			assert.Equal(t, "input_image", gjson.GetBytes(got.Input, "0.content.0.type").String())
			assert.Equal(t, tt.want, gjson.GetBytes(got.Input, "0.content.0.detail").String())
		})
	}
}

func TestChatCustomToolsSurviveRoundTripAndConvertToResponses(t *testing.T) {
	const flat = `{"type":"custom","name":"patch","description":"edit","format":{"type":"grammar","syntax":"lark","definition":"start: \"x\""}}`
	const nested = `{"type":"custom","name":"ignored","custom":{"name":"patch","description":"edit","format":{"type":"grammar","grammar":{"syntax":"lark","definition":"start: \"x\""}}}}`
	for _, tc := range []struct{ name, tool, choice string }{
		{"flat", flat, `{"type":"custom","name":"patch"}`},
		{"nested", nested, `{"type":"custom","name":"ignored","custom":{"name":"patch"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req dto.GeneralOpenAIRequest
			require.NoError(t, kitutil.UnmarshalJsonStr(`{
				"model":"m","tools":[`+tc.tool+`],"tool_choice":`+tc.choice+`,"parallel_tool_calls":false,
				"messages":[
					{"role":"assistant","tool_calls":[{"type":"custom","id":"c","custom":{"name":"patch","input":"a\nb"}},{"type":"function","id":"f","function":{"name":"lookup","arguments":"{}"}}]},
					{"role":"tool","tool_call_id":"f","content":"found"},
					{"role":"tool","tool_call_id":"c","content":"applied"}
				]}`, &req))
			raw, err := kitutil.Marshal(req)
			require.NoError(t, err)
			assert.False(t, gjson.GetBytes(raw, "tools.0.function").Exists())
			require.NoError(t, kitutil.Unmarshal(raw, &req))
			got, err := ChatCompletionsRequestToResponsesRequest(&req)
			require.NoError(t, err)
			assert.JSONEq(t, "["+flat+"]", string(got.Tools))
			assert.JSONEq(t, `{"type":"custom","name":"patch"}`, string(got.ToolChoice))
			assert.JSONEq(t, `false`, string(got.ParallelToolCalls))
			assert.JSONEq(t, `[{"role":"assistant","content":""},
				{"type":"custom_tool_call","call_id":"c","name":"patch","input":"a\nb"},
				{"type":"function_call","call_id":"f","name":"lookup","arguments":"{}"},
				{"type":"function_call_output","call_id":"f","output":"found"},
				{"type":"custom_tool_call_output","call_id":"c","output":"applied"}]`, string(got.Input))
			assert.Contains(t, req.GetTokenCountMeta().CombineText, "start:")
			assert.Contains(t, req.GetTokenCountMeta().CombineText, `a\nb`)
		})
	}
}

func TestChatCustomToolInvalidFieldsRejectConversion(t *testing.T) {
	for _, fields := range []string{
		`"tools":[{"type":"custom","name":123}]`,
		`"tools":[{"type":"custom","name":"edit","custom":{}}]`,
		`"tools":[{"type":"custom","name":"edit"}],"tool_choice":{"type":"custom","name":" "}`,
		`"tools":[{"type":"custom","name":"edit"}],"tool_choice":{"type":"custom","name":"other"}`,
		`"messages":[{"role":"assistant","tool_calls":[{"type":"custom","id":"call","custom":{"name":"edit","input":{}}}]}]`,
		`"messages":[{"role":"assistant","tool_calls":[{"type":"function","id":"id","function":{"name":"f"}},{"type":"custom","id":"id","custom":{"name":"edit","input":"data"}}]}]`,
		`"messages":[{"role":"assistant","tool_calls":[{"type":"custom","id":"id","custom":{"name":"edit","input":"data"}},{"type":"function","id":"id","function":{"name":"f"}}]}]`,
	} {
		var req dto.GeneralOpenAIRequest
		require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"m",`+fields+`}`, &req))
		_, err := ChatCompletionsRequestToResponsesRequest(&req)
		require.Error(t, err, fields)
	}
}

func TestChatVerbosityAlongsideFormat(t *testing.T) {
	for _, format := range []*dto.ResponseFormat{nil, {Type: "json_object"}} {
		got, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{Model: "test", Messages: []dto.Message{{Role: "user", Content: "hi"}}, Verbosity: json.RawMessage(`"low"`), ResponseFormat: format})
		require.NoError(t, err)
		assert.Equal(t, "low", gjson.GetBytes(got.Text, "verbosity").String())
		assert.Equal(t, format != nil, gjson.GetBytes(got.Text, "format").Exists())
	}
}
