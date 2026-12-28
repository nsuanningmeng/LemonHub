package relayconvert

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeToChatSkipsEmptyTextParts(t *testing.T) {
	var req dto.ClaudeRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{
        "model":"m","max_tokens":32,
        "system":[{"type":"text","text":""},{"type":"text","text":"sys"}],
        "messages":[
            {"role":"user","content":[{"type":"input_text","text":""},{"type":"text","text":" "} ]},
            {"role":"assistant","content":[{"type":"text","text":""},{"type":"text","text":"answer"}]},
            {"role":"user","content":[{"type":"text","text":""}]}
        ]
    }`, &req))
	info := &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: "anthropic/claude-test", Options: &convmeta.Options{OpenRouterDialect: true}}
	result, err := ConvertRequest(context.Background(), info, types.RelayFormatOpenAI, &req)
	require.NoError(t, err)
	messages, err := kitutil.Marshal(result.Value.(*dto.GeneralOpenAIRequest).Messages)
	require.NoError(t, err)
	assert.JSONEq(t, `[
        {"role":"system","content":[{"type":"text","text":"sys"}]},
        {"role":"user","content":[{"type":"text","text":" "}]},
        {"role":"assistant","content":[{"type":"text","text":"answer"}]}
    ]`, string(messages))
}

func TestClaudeToolInputKeepsExactNumbers(t *testing.T) {
	const params = `{"id":9007199254740993,"nested":[3.1234567890123456789,1e400]}`
	encoded, err := kitutil.Marshal(params)
	require.NoError(t, err)
	message := dto.Message{Role: "assistant"}
	message.SetToolCalls([]dto.ToolCallRequest{{ID: "call_1", Type: "function", Function: dto.FunctionRequest{Name: "lookup", Arguments: params}}})
	maxTokens := uint(100)
	chatReq := &dto.GeneralOpenAIRequest{Model: "m", MaxTokens: &maxTokens, Messages: []dto.Message{{Role: "user", Content: "go"}, message}}
	converted, err := ConvertRequest(context.Background(), nil, types.RelayFormatClaude, chatReq)
	require.NoError(t, err)
	wire, err := kitutil.Marshal(converted.Value)
	require.NoError(t, err)
	assert.Contains(t, string(wire), `"input":`+params)
	assert.NotContains(t, string(wire), `"text":"..."`)
	for _, src := range []any{
		&dto.OpenAITextResponse{Choices: []dto.OpenAITextResponseChoice{{Message: message, FinishReason: "tool_calls"}}},
		&dto.OpenAIResponsesResponse{Model: "m", Output: []dto.ResponsesOutput{{Type: "function_call", CallId: "call_1", Name: "lookup", Arguments: encoded}}},
	} {
		result, err := ConvertResponse(context.Background(), nil, types.RelayFormatClaude, src)
		require.NoError(t, err)
		wire, err := kitutil.Marshal(result.Value)
		require.NoError(t, err)
		assert.Contains(t, string(wire), `"input":`+params)
	}
}

func TestClaudeUsageThinkingTokensDoNotIncreaseTotal(t *testing.T) {
	for _, tc := range []struct{ thinking, want int }{{4, 4}, {99, 6}, {-1, 0}} {
		usage := &dto.ClaudeUsage{InputTokens: 2, OutputTokens: 6, OutputTokensDetails: &dto.ClaudeOutputTokensDetails{ThinkingTokens: &tc.thinking}}
		full := UsageFromClaudeAPIUsage(usage)
		assert.Equal(t, tc.want, full.CompletionTokenDetails.ReasoningTokens)
		assert.Equal(t, 8, full.TotalTokens)
		state := &ClaudeResponseInfo{}
		FormatClaudeResponseInfo(&dto.ClaudeResponse{Type: "message_delta", Usage: usage}, nil, state)
		require.NotNil(t, state.Usage)
		assert.Equal(t, tc.want, state.Usage.CompletionTokenDetails.ReasoningTokens)
		assert.Equal(t, 8, state.Usage.TotalTokens)
	}
}

func TestClaudeToGeminiPreservesMidTurnSystemBlocks(t *testing.T) {
	var req dto.ClaudeRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{
        "model":"m","system":"start","messages":[
            {"role":"user","content":"question"},
            {"role":"system","content":[{"type":"text","text":"part "},{"type":"text","text":"two"}]},
            {"role":"user","content":"follow up"}
        ]
    }`, &req))
	result, err := ConvertRequest(context.Background(), &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: "gemini-test"}, types.RelayFormatGemini, &req)
	require.NoError(t, err)
	system := result.Value.(*dto.GeminiChatRequest).SystemInstructions
	require.NotNil(t, system)
	require.Len(t, system.Parts, 1)
	assert.Equal(t, "start\npart two", system.Parts[0].Text)
}
