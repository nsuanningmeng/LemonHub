package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolContextIncludesInstructionsAndToolHistory(t *testing.T) {
	// These fields can be missing from the relay's ordinary prompt estimate.
	// Long turns must use a separate strategy from the short tool probe.
	long := strings.Repeat("x", 48<<10)
	for _, tc := range []struct {
		name, model string
		request     dto.Request
		body        string
	}{
		{"chat tool declaration", "gpt-4o", &dto.GeneralOpenAIRequest{}, `{"tools":[{"type":"function","function":{"name":"lookup","description":"LONG"}}]}`},
		{"claude tool result", "claude-sonnet-4", &dto.ClaudeRequest{}, `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"id","content":"LONG"}]}]}`},
		{"gemini system instruction", "gemini-2.5-pro", &dto.GeminiChatRequest{}, `{"systemInstruction":{"parts":[{"text":"LONG"}]}}`},
		{"responses tool output", "gpt-5", &dto.OpenAIResponsesRequest{}, `{"input":[{"type":"function_call_output","call_id":"id","output":"LONG"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, common.UnmarshalJsonStr(strings.Replace(tc.body, "LONG", long, 1), tc.request))
			tokens := EstimateToolContextTokens(tc.request, tc.model, dto.ChannelSettings{})
			assert.GreaterOrEqual(t, tokens, 8192)
			assert.Less(t, tokens, 32768)
		})
	}
}

func TestToolContextCountsOnlyApplicableChannelPrompt(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: "Hello"}}}
	settings := dto.ChannelSettings{SystemPrompt: strings.Repeat("x", 48<<10)}
	assert.GreaterOrEqual(t, EstimateToolContextTokens(req, "gpt-5", settings), 8192)

	req.Messages = append([]dto.Message{{Role: "developer", Content: "Be brief"}}, req.Messages...)
	short := EstimateToolContextTokens(req, "gpt-5", dto.ChannelSettings{})
	require.Less(t, short, 8192)
	assert.Equal(t, short, EstimateToolContextTokens(req, "gpt-5", settings))
	settings.SystemPromptOverride = true
	assert.GreaterOrEqual(t, EstimateToolContextTokens(req, "gpt-5", settings), 8192)
	settings.PassThroughBodyEnabled = true
	assert.Equal(t, short, EstimateToolContextTokens(req, "gpt-5", settings))
}
