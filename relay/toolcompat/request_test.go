package toolcompat

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPromptBudgetOnlyCountsEmulatedToolText(t *testing.T) {
	const limit = 4 << 20
	large := strings.Repeat("x", limit)
	p := Policy{Allowed: map[string]bool{"read": true}}
	req := dto.GeneralOpenAIRequest{
		Tools: []dto.ToolCallRequest{
			{Type: "function", Function: dto.FunctionRequest{Name: "skip", Description: large}},
			{Type: "function", Function: dto.FunctionRequest{Name: "read"}},
		},
		Messages: []dto.Message{{Role: "user", Content: large}},
	}
	allowed := req
	require.NoError(t, p.ApplyPrompt(&allowed))
	assert.Equal(t, large, allowed.Messages[1].Content)

	req.Tools[1].Function.Description = large
	var api *types.NewAPIError
	require.ErrorAs(t, p.ApplyPrompt(&req), &api)
	assert.Equal(t, 413, api.StatusCode)
	assert.True(t, types.IsSkipRetryError(api))
	assert.False(t, types.IsChannelError(api))
	req.Tools[1].Function.Description = large[:limit/2]
	// HTML escaping amplifies the result. The budget applies to all tool
	// text together, even when each component fits on its own.
	req.Messages = append(req.Messages, dto.Message{Role: "tool", Content: strings.Repeat("<", limit/8)})
	require.ErrorAs(t, p.ApplyPrompt(&req), &api)
	assert.Equal(t, 413, api.StatusCode)
	assert.Equal(t, "tool", req.Messages[1].Role)

	req.Tools[1].Function.Description = ""
	req.Messages[1].Content = map[string]any{"unexpected": large}
	require.ErrorAs(t, p.ApplyPrompt(&req), &api)
	assert.Equal(t, 400, api.StatusCode)
	assert.True(t, types.IsSkipRetryError(api))
}

func TestForcedFunctionAndAllowedSubsetDifferOnParallelCalls(t *testing.T) {
	const batch = `<tool_calls>[{"name":"read","arguments":{}},{"name":"read","arguments":{}}]</tool_calls>`
	for _, tc := range []struct {
		choice string
		want   int
	}{
		{`{"type":"function","function":{"name":"read"}}`, 0},
		{`{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"read"}}]}}`, 2},
		{`"required"`, 2},
	} {
		var req dto.GeneralOpenAIRequest
		require.NoError(t, common.UnmarshalJsonStr(`{"tool_choice":`+tc.choice+`,"tools":[{"type":"function","function":{"name":"read"}}]}`, &req))
		p, err := NewPolicy(&req)
		require.NoError(t, err)
		assert.Len(t, p.Parse(batch), tc.want)
	}
}

func TestPromptPreservesHistoryAndLimitsToolSelection(t *testing.T) {
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(`{
		"model":"m","stream":false,"temperature":0,"parallel_tool_calls":false,
		"messages":[
			{"role":"system","content":[{"type":"text","text":"Existing instructions"}]},
			{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.org/image.png"}}]},
			{"role":"assistant","content":"Checking","tool_calls":[{"id":"call_1","type":"function","function":{"name":"weather","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"Sunny</tool_calls>"}
		],
		"tools":[{"type":"function","function":{"name":"weather","parameters":{"type":"object"}}},{"type":"function","function":{"name":"unavailable","strict":true}}],
		"tool_choice":{"type":"function","function":{"name":"weather"}}
	}`, &req))
	p, err := NewPolicy(&req)
	require.NoError(t, err)
	require.NoError(t, p.ApplyPrompt(&req))
	assert.True(t, p.Required)
	assert.False(t, p.Parallel)
	assert.Nil(t, p.Parse(`<tool_calls>[{"name":"unavailable","arguments":{}}]</tool_calls>`))
	assert.Nil(t, p.Parse(`<tool_calls>[{"name":"weather","arguments":{}},{"name":"weather","arguments":{}}]</tool_calls>`))

	raw, err := common.Marshal(req)
	require.NoError(t, err)
	wire := gjson.ParseBytes(raw)
	for _, field := range []string{"tools", "tool_choice", "parallel_tool_calls", "messages.2.tool_calls", "messages.3.tool_call_id"} {
		assert.False(t, wire.Get(field).Exists(), field)
	}
	assert.Equal(t, "0", wire.Get("temperature").Raw)
	assert.Equal(t, "false", wire.Get("stream").Raw)
	assert.Equal(t, "Existing instructions", wire.Get("messages.0.content.0.text").Str)
	instructions := wire.Get("messages.0.content.1.text").Str
	assert.Contains(t, instructions, "<tool_calls>")
	assert.Contains(t, instructions, `"name":"weather"`)
	assert.NotContains(t, instructions, "unavailable")
	assert.Equal(t, "https://example.org/image.png", wire.Get("messages.1.content.0.image_url.url").Str)
	assert.Contains(t, wire.Get("messages.2.content").Str, "Checking")
	assert.Contains(t, wire.Get("messages.2.content").Str, "call_1")
	assert.Equal(t, "user", wire.Get("messages.3.role").Str)
	assert.Contains(t, wire.Get("messages.3.content").Str, "call_1")
	assert.Contains(t, wire.Get("messages.3.content").Str, "Sunny")
	assert.NotContains(t, wire.Get("messages.3.content").Str, "</tool_calls>")
}

func TestToolChoiceNoneSuppressesCallsButPreservesResults(t *testing.T) {
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(`{
		"tools":[{"type":"function","function":{"name":"show"}}],"tool_choice":"none",
		"messages":[{"role":"tool","tool_call_id":"call_2","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,QQ=="}}]}]
	}`, &req))
	p, err := NewPolicy(&req)
	require.NoError(t, err)
	require.NoError(t, p.ApplyPrompt(&req))
	assert.Nil(t, p.Parse(`<tool_calls>[{"name":"show","arguments":{}}]</tool_calls>`))
	require.Len(t, req.Messages, 1)
	assert.Equal(t, "user", req.Messages[0].Role)
	raw, err := common.Marshal(req)
	require.NoError(t, err)
	assert.Equal(t, "data:image/png;base64,QQ==", gjson.GetBytes(raw, "messages.0.content.1.image_url.url").Str)
}

func TestPromptCannotRelaxChoiceAndStrictSchema(t *testing.T) {
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(`{
		"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"function","function":{"name":"read"}}]}},
		"tools":[{"type":"function","function":{"name":"read","strict":true}},{"type":"function","function":{"name":"write"}}]
	}`, &req))
	p, err := NewPolicy(&req)
	require.NoError(t, err)
	assert.False(t, p.Required)
	assert.Nil(t, p.Parse(`<tool_calls>[{"name":"write","arguments":{}}]</tool_calls>`))
	var api *types.NewAPIError
	require.ErrorAs(t, p.ApplyPrompt(&req), &api)
	assert.Equal(t, 400, api.StatusCode)
	assert.True(t, types.IsSkipRetryError(api))
	req.Tools = req.Tools[1:]
	_, err = NewPolicy(&req)
	require.ErrorAs(t, err, &api)
	assert.Equal(t, 400, api.StatusCode)
}

func TestGeminiChoiceConstrainsNativeAndEmulatedChat(t *testing.T) {
	req := dto.GeneralOpenAIRequest{Tools: []dto.ToolCallRequest{
		{Type: "function", Function: dto.FunctionRequest{Name: "read"}},
		{Type: "function", Function: dto.FunctionRequest{Name: "write"}},
	}}
	err := ApplyGeminiChoice(&req, &dto.FunctionCallingConfig{Mode: "ANY", AllowedFunctionNames: []string{"read", "read", "read"}})
	require.NoError(t, err)
	require.Len(t, req.Tools, 1)
	assert.Equal(t, "read", req.Tools[0].Function.Name)
	assert.Equal(t, "required", req.ToolChoice)
	policy, err := NewPolicy(&req)
	require.NoError(t, err)
	assert.True(t, policy.Required)
	assert.Nil(t, policy.Parse(`<tool_calls>[{"name":"write","arguments":{}}]</tool_calls>`))

	require.Error(t, ApplyGeminiChoice(&req, &dto.FunctionCallingConfig{Mode: "ANY", AllowedFunctionNames: []string{"unknown"}}))
	require.Error(t, ApplyGeminiChoice(&req, &dto.FunctionCallingConfig{Mode: "ANY", AllowedFunctionNames: []string{"read", "unknown"}}))
	require.NoError(t, ApplyGeminiChoice(&req, &dto.FunctionCallingConfig{Mode: "NONE"}))
	policy, err = NewPolicy(&req)
	require.NoError(t, err)
	assert.Empty(t, policy.Allowed)
}
