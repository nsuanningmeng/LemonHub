package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityProtectionWindowAndPolicy(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "monitor", VerifiedTokens: 1000, ReserveTokens: 100}
	request := &dto.GeneralOpenAIRequest{
		MaxTokens:           common.GetPointer(uint(30)),
		MaxCompletionTokens: common.GetPointer(uint(200)),
		Messages:            []dto.Message{{Role: "user", Content: "hello"}},
	}
	settings := dto.ChannelSettings{SystemPrompt: "reply in French"}
	assert.Equal(t, 800, CapabilityInputLimit(request, profile))
	got, action := ProtectCapabilityRequest(request, profile, 2000, settings)
	assert.Same(t, request, got)
	assert.Empty(t, action)

	profile.Strategy = "reroute"
	_, action = ProtectCapabilityRequest(request, profile, 800, settings)
	assert.Equal(t, "reroute", action, "include the channel prompt before testing the input limit")
	profile.ContextLimit = 1200
	_, action = ProtectCapabilityRequest(request, profile, 800, settings)
	assert.Empty(t, action, "the explicit window overrides the probe")
	profile.Strategy = "reject"
	request.MaxTokens = common.GetPointer(uint(1201))
	_, action = ProtectCapabilityRequest(request, profile, 1, settings)
	assert.Equal(t, "reject", action)
	profile.ContextLimit, profile.VerifiedTokens = 0, 0
	_, action = ProtectCapabilityRequest(request, profile, 100000, settings)
	assert.Empty(t, action, "an unknown limit must leave normal requests alone")
}

func TestCapabilityProtectionTrimWholeTurns(t *testing.T) {
	long := strings.Repeat("old message ", 100)
	for _, tc := range []struct {
		name     string
		request  dto.Request
		original string
		want     string
	}{
		{
			"chat", &dto.GeneralOpenAIRequest{},
			`{"messages":[{"role":"system","content":"one"},{"role":"developer","content":"two"},{"role":"user","content":"OLD"},{"role":"assistant","content":"discard"},{"role":"user","content":"keep"},{"role":"assistant","content":"still here"},{"role":"user","content":"latest"}],"stream":false,"temperature":0}`,
			`{"messages":[{"role":"system","content":"one"},{"role":"developer","content":"two"},{"role":"user","content":"keep"},{"role":"assistant","content":"still here"},{"role":"user","content":"latest"}],"stream":false,"temperature":0}`,
		},
		{
			"claude", &dto.ClaudeRequest{},
			`{"model":"claude","max_tokens":32,"system":"stay","messages":[{"role":"user","content":"OLD"},{"role":"assistant","content":"discard"},{"role":"user","content":"latest"}]}`,
			`{"model":"claude","max_tokens":32,"system":"stay","messages":[{"role":"user","content":"latest"}]}`,
		},
		{
			"gemini", &dto.GeminiChatRequest{},
			`{"generationConfig":{"maxOutputTokens":32},"systemInstruction":{"parts":[{"text":"stay"}]},"contents":[{"role":"user","parts":[{"text":"OLD"}]},{"role":"model","parts":[{"text":"discard"}]},{"role":"user","parts":[{"text":"latest"}]}]}`,
			`{"generationConfig":{"maxOutputTokens":32},"systemInstruction":{"parts":[{"text":"stay"}]},"contents":[{"role":"user","parts":[{"text":"latest"}]}]}`,
		},
		{
			"responses", &dto.OpenAIResponsesRequest{},
			`{"model":"example","max_output_tokens":32,"instructions":"stay","input":[{"role":"user","content":"OLD"},{"role":"assistant","content":"discard"},{"type":"message","role":"user","content":"latest"}]}`,
			`{"model":"example","max_output_tokens":32,"instructions":"stay","input":[{"type":"message","role":"user","content":"latest"}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := strings.ReplaceAll(tc.original, "OLD", long)
			require.NoError(t, common.UnmarshalJsonStr(original, tc.request))
			assert.False(t, CapabilityHasExternalContext(tc.request))
			profile := model.ChannelCapability{Strategy: "trim", ContextLimit: 128, ReserveTokens: 32}
			result, action := ProtectCapabilityRequest(tc.request, profile, 0, dto.ChannelSettings{})
			require.Equal(t, "trim", action)
			remaining := EstimateCapabilityInput(result, tc.name, dto.ChannelSettings{})
			assert.Positive(t, remaining)
			assert.LessOrEqual(t, remaining, CapabilityInputLimit(result, profile))
			assert.Less(t, remaining, EstimateCapabilityInput(tc.request, tc.name, dto.ChannelSettings{}))
			data, err := common.Marshal(result)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(data))
			data, err = common.Marshal(tc.request)
			require.NoError(t, err)
			assert.JSONEq(t, original, string(data), "retries must begin with the original request")
		})
	}
}

func TestCapabilityProtectionRejectsUnsafeTrimming(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "trim", ContextLimit: 64}
	for _, tc := range []struct {
		name    string
		request dto.Request
		body    string
	}{
		{"openai tools", &dto.GeneralOpenAIRequest{}, `{"tools":[{"type":"function","function":{"name":"send"}}],"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"answer"},{"role":"user","content":"last"}]}`},
		{"tool call", &dto.GeneralOpenAIRequest{}, `{"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"answer","tool_calls":[{"type":"function"}]},{"role":"user","content":"last"}]}`},
		{"missing turn", &dto.GeneralOpenAIRequest{}, `{"messages":[{"role":"user","content":"a"},{"role":"user","content":"b"},{"role":"user","content":"c"}]}`},
		{"claude tool result", &dto.ClaudeRequest{}, `{"max_tokens":8,"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"answer"},{"role":"user","content":[{"type":"tool_result","content":"data"}]}]}`},
		{"gemini image", &dto.GeminiChatRequest{}, `{"contents":[{"role":"user","parts":[{"text":"first"}]},{"role":"model","parts":[{"text":"answer"}]},{"role":"user","parts":[{"inlineData":{"mimeType":"image/png","data":"AAAA"}}]}]}`},
		{"responses conversation", &dto.OpenAIResponsesRequest{}, `{"previous_response_id":"prev","input":[{"role":"user","content":"first"},{"role":"assistant","content":"answer"},{"role":"user","content":"last"}]}`},
		{"no removable turns", &dto.GeneralOpenAIRequest{}, `{"messages":[{"role":"user","content":"last"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, common.UnmarshalJsonStr(tc.body, tc.request))
			result, action := ProtectCapabilityRequest(tc.request, profile, 65, dto.ChannelSettings{})
			assert.Equal(t, "reject", action)
			assert.Same(t, tc.request, result)
		})
	}
}

func TestCapabilityProtectionReinforcesOnlyNativeInstructionFields(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "monitor", ReinforceAt: 100, Reminder: "guard", UpstreamModel: "gpt-5"}
	settings := dto.ChannelSettings{SystemPrompt: "default"}
	for _, tc := range []struct {
		name     string
		request  dto.Request
		original string
		want     string
	}{
		{
			"chat default retained with mapped role", &dto.GeneralOpenAIRequest{},
			`{"messages":[{"role":"user","content":"hi"}]}`,
			`{"messages":[{"role":"developer","content":"default"},{"role":"developer","content":"guard"},{"role":"user","content":"hi"}]}`,
		},
		{
			"claude cache block", &dto.ClaudeRequest{},
			`{"model":"claude","system":[{"type":"text","text":"stay","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"claude","system":[{"type":"text","text":"stay","cache_control":{"type":"ephemeral"}},{"type":"text","text":"guard"}],"messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			"gemini instructions", &dto.GeminiChatRequest{},
			`{"contents":[],"generationConfig":{},"systemInstruction":{"parts":[{"text":"stay"}]}}`,
			`{"contents":[],"generationConfig":{},"systemInstruction":{"parts":[{"text":"stay"},{"text":"guard"}]}}`,
		},
		{
			"responses", &dto.OpenAIResponsesRequest{},
			`{"model":"example","input":"hi","instructions":"stay"}`,
			`{"model":"example","input":"hi","instructions":"stay\nguard"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, common.UnmarshalJsonStr(tc.original, tc.request))
			result, action := ProtectCapabilityRequest(tc.request, profile, 1000, settings)
			require.Equal(t, "reinforce", action)
			data, err := common.Marshal(result)
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(data))
			data, err = common.Marshal(tc.request)
			require.NoError(t, err)
			assert.JSONEq(t, tc.original, string(data))
			again, action := ProtectCapabilityRequest(result, profile, 1000, settings)
			assert.Empty(t, action)
			assert.Same(t, result, again)
		})
	}
}

func TestCapabilityProtectionAvoidsOptionalOverflow(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "trim", ContextLimit: 128, ReinforceAt: 32, Reminder: "guard"}
	req := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: "latest"}}}
	for _, estimate := range []int{30, 128} {
		result, action := ProtectCapabilityRequest(req, profile, estimate, dto.ChannelSettings{})
		assert.Same(t, req, result)
		assert.Empty(t, action)
	}
	settings := dto.ChannelSettings{PassThroughBodyEnabled: true}
	got, action := ProtectCapabilityRequest(req, profile, 70, settings)
	assert.Empty(t, action)
	assert.Same(t, req, got)
	got, action = ProtectCapabilityRequest(req, profile, 70, dto.ChannelSettings{SystemPrompt: "default\nguard"})
	assert.Empty(t, action, "the channel's own instruction already contains the reminder")
	assert.Same(t, req, got)
}

func TestCapabilityProtectionRefusesWhenLatestTurnCannotFit(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "trim", ContextLimit: 50}
	request := &dto.GeneralOpenAIRequest{Messages: []dto.Message{
		{Role: "user", Content: "first"},
		{Role: "assistant", Content: "second"},
		{Role: "user", Content: strings.Repeat("a", 1024)},
	}}
	// A word-based estimator can report a small count for one long identifier.
	got, action := ProtectCapabilityRequest(request, profile, 15, dto.ChannelSettings{})
	assert.Equal(t, "reject", action)
	assert.Same(t, request, got)
}

func TestCapabilityProtectionHiddenFields(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "reject", ContextLimit: 120}
	req := &dto.GeminiChatRequest{SystemInstructions: &dto.GeminiChatContent{Parts: []dto.GeminiPart{{Text: strings.Repeat("system instruction ", 60)}}}}
	_, action := ProtectCapabilityRequest(req, profile, 10, dto.ChannelSettings{})
	assert.Equal(t, "reject", action, "Gemini's ordinary token metadata omits system instructions")
}

func TestCapabilityProtectionSkipsUnsafeOptionalEdits(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "trim", ContextLimit: 512, ReinforceAt: 32, Reminder: "guard"}
	var nested any
	require.NoError(t, common.UnmarshalJsonStr(strings.Repeat("[", 40)+"null"+strings.Repeat("]", 40), &nested))
	for _, tc := range []struct {
		name string
		req  dto.Request
	}{
		{"nested schema", &dto.GeminiChatRequest{GenerationConfig: dto.GeminiChatGenerationConfig{ResponseSchema: nested}}},
		{"long privileged block", &dto.ClaudeRequest{MaxTokens: common.GetPointer(uint(16)), System: strings.Repeat("policy ", 40000)}},
		{"external instructions", &dto.OpenAIResponsesRequest{PreviousResponseID: "stored", Input: []byte(`"continue"`)}},
		{"large tool response", &dto.OpenAIResponsesRequest{Input: []byte(`[{"type":"function_call_output","output":"` + strings.Repeat("K", 4<<20) + `"}]`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			monitor := profile
			monitor.Strategy = "monitor"
			got, action := ProtectCapabilityRequest(tc.req, monitor, 100, dto.ChannelSettings{})
			assert.Empty(t, action)
			assert.Same(t, tc.req, got)
			got, action = ProtectCapabilityRequest(tc.req, profile, 600, dto.ChannelSettings{})
			assert.Equal(t, "reject", action, "an uninspectable payload cannot be trimmed to bypass known overflow")
			assert.Same(t, tc.req, got)
		})
	}
}

func TestCapabilityProtectionPreservesExternalContext(t *testing.T) {
	const gemini = `"systemInstruction":{"parts":[{"text":"keep"}]},"contents":[{"role":"user","parts":[{"text":"first"}]},{"role":"model","parts":[{"text":"answer"}]},{"role":"user","parts":[{"text":"last"}]}]}`
	const claude = `"system":"keep","max_tokens":16,"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"answer"},{"role":"user","content":"last"}]}`
	for _, tc := range []struct {
		name    string
		request dto.Request
		body    string
	}{
		{"gemini continuation", &dto.GeminiChatRequest{}, `{"continuationToken":"next",` + gemini},
		{"gemini snake continuation", &dto.GeminiChatRequest{}, `{"continuation_token":"next",` + gemini},
		{"gemini cache", &dto.GeminiChatRequest{}, `{"cachedContent":"cachedContents/123",` + gemini},
		{"claude container", &dto.ClaudeRequest{}, `{"container":"c123",` + claude},
		{"claude beta container", &dto.ClaudeRequest{}, `{"container":{"id":"c123"},` + claude},
		{"responses conversation", &dto.OpenAIResponsesRequest{}, `{"conversation":"conv_1","input":"continue"}`},
		{"responses history", &dto.OpenAIResponsesRequest{}, `{"previous_response_id":"resp_1","input":"continue"}`},
		{"responses template", &dto.OpenAIResponsesRequest{}, `{"prompt":{"id":"pmpt_1"},"input":"continue"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, common.UnmarshalJsonStr(tc.body, tc.request))
			assert.True(t, CapabilityHasExternalContext(tc.request))
			before, err := common.Marshal(tc.request)
			require.NoError(t, err)
			profile := model.ChannelCapability{Strategy: "monitor", ContextLimit: 512}
			got, action := ProtectCapabilityRequest(tc.request, profile, 513, dto.ChannelSettings{})
			assert.Empty(t, action)
			assert.Same(t, tc.request, got)

			profile.ReinforceAt, profile.Reminder = 32, "guard"
			got, action = ProtectCapabilityRequest(tc.request, profile, 100, dto.ChannelSettings{})
			assert.Empty(t, action)
			assert.Same(t, tc.request, got)

			profile.Strategy = "trim"
			got, action = ProtectCapabilityRequest(tc.request, profile, 513, dto.ChannelSettings{})
			assert.Equal(t, "reject", action)
			assert.Same(t, tc.request, got)
			after, err := common.Marshal(tc.request)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

func TestCapabilityProtectionDeduplicatesSplitInstructions(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "monitor", ReinforceAt: 16, Reminder: "keep-private"}
	blocks := []any{map[string]any{"type": "text", "text": "keep-"}, map[string]any{"type": "text", "text": "private"}}
	for _, request := range []dto.Request{
		&dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "system", Content: blocks}, {Role: "user", Content: "question"}}},
		&dto.ClaudeRequest{System: blocks},
		&dto.GeminiChatRequest{SystemInstructions: &dto.GeminiChatContent{Parts: []dto.GeminiPart{{Text: "keep-"}, {Text: "private"}}}},
		&dto.OpenAIResponsesRequest{Input: []byte(`[{"role":"developer","content":[{"type":"input_text","text":"keep-"},{"type":"input_text","text":"private"}]},{"role":"user","content":"continue"}]`)},
		&dto.OpenAIResponsesRequest{Input: []byte(`[{"role":"system","content":"keep-private"},{"role":"user","content":"continue"}]`)},
	} {
		got, action := ProtectCapabilityRequest(request, profile, 100, dto.ChannelSettings{})
		assert.Empty(t, action)
		assert.Same(t, request, got)
	}
}

func TestCapabilityProtectionResponsesItemReference(t *testing.T) {
	req := &dto.OpenAIResponsesRequest{Input: []byte(`[{"type":"item_reference","id":"msg_stored"},{"role":"user","content":"continue"}]`)}
	profile := model.ChannelCapability{Strategy: "reroute", ContextLimit: 512, ReinforceAt: 32, Reminder: "guard"}
	got, action := ProtectCapabilityRequest(req, profile, 100, dto.ChannelSettings{})
	assert.Empty(t, action, "unseen server-side instructions cannot be reinforced safely")
	assert.Same(t, req, got)
	got, action = ProtectCapabilityRequest(req, profile, 600, dto.ChannelSettings{})
	assert.Equal(t, "reject", action, "an external item cannot be moved to another backend")
	assert.Same(t, req, got)
	req.Input = []byte(`[{"role":"user","content":"Tell me about item_reference and guard."}]`)
	_, action = ProtectCapabilityRequest(req, profile, 100, dto.ChannelSettings{})
	assert.Equal(t, "reinforce", action, "user content cannot impersonate a system reminder or an external item")
}

func TestCapabilityProtectionTrimPreservesResponsesMessageBody(t *testing.T) {
	profile := model.ChannelCapability{Strategy: "trim", ContextLimit: 48}
	// Do not change or normalize the remaining escaped text. A duplicate role
	// is ambiguous, even when the final value looks like a normal user turn.
	const retained = `{"type":"message","role":"user","content":"\\n\\u00a9"}`
	body := `[{"role":"user","content":"` + strings.Repeat("old ", 100) + `"},{"role":"assistant","content":"done"},` + retained + `]`
	request := &dto.OpenAIResponsesRequest{Input: []byte(body)}
	got, action := ProtectCapabilityRequest(request, profile, 0, dto.ChannelSettings{})
	require.Equal(t, "trim", action)
	assert.Equal(t, "["+retained+"]", string(got.(*dto.OpenAIResponsesRequest).Input))
	assert.Equal(t, body, string(request.Input))
	request.Input = []byte(strings.Replace(body, `"role":"user"`, `"role":"system","role":"user"`, 1))
	_, action = ProtectCapabilityRequest(request, profile, 0, dto.ChannelSettings{})
	assert.Equal(t, "reject", action)
}
