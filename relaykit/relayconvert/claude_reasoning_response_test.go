package relayconvert_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeResponseConversionPreservesReasoning(t *testing.T) {
	reasoning := "consider the input"
	input := &dto.OpenAITextResponse{
		Choices: []dto.OpenAITextResponseChoice{{Message: dto.Message{
			Role: "assistant", Content: "answer", ReasoningContent: &reasoning,
		}, FinishReason: "stop"}},
		Usage: dto.Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12},
	}
	result, err := relayconvert.ConvertResponse(context.Background(), nil, types.RelayFormatClaude, input)
	require.NoError(t, err)
	out, ok := result.Value.(*dto.ClaudeResponse)
	require.True(t, ok)
	require.Len(t, out.Content, 2)
	assert.Equal(t, "thinking", out.Content[0].Type)
	require.NotNil(t, out.Content[0].Thinking)
	assert.Equal(t, reasoning, *out.Content[0].Thinking)
	assert.Empty(t, out.Content[0].Signature)
	assert.Equal(t, "text", out.Content[1].Type)
	assert.Equal(t, "answer", out.Content[1].GetText())
	assert.Equal(t, 10, out.Usage.InputTokens)
	assert.Equal(t, 2, out.Usage.OutputTokens)
	assert.Equal(t, 12, result.Usage.TotalTokens)
}

func TestClaudeThinkingTokensArePartOfCompletionUsage(t *testing.T) {
	for _, tc := range []struct{ thinking, want int }{
		{40, 40}, {-1, 0}, {130, 120},
	} {
		var input dto.ClaudeResponse
		require.NoError(t, kitutil.UnmarshalJsonStr(fmt.Sprintf(`{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":4,"output_tokens":120,"output_tokens_details":{"thinking_tokens":%d}}}`, tc.thinking), &input))
		result, err := relayconvert.ConvertResponse(context.Background(), nil, types.RelayFormatOpenAI, &input)
		require.NoError(t, err)
		out, ok := result.Value.(*dto.OpenAITextResponse)
		require.True(t, ok)
		assert.Equal(t, tc.want, out.CompletionTokenDetails.ReasoningTokens)
		assert.Equal(t, 120, out.CompletionTokens)
		assert.Equal(t, 124, out.TotalTokens)
	}
}

func TestClaudeStreamThinkingUsageIsCumulative(t *testing.T) {
	for _, tc := range []struct {
		delta string
		want  int
	}{
		{`{"output_tokens":120}`, 40},
		{`{"output_tokens":120,"output_tokens_details":{}}`, 40},
		{`{"output_tokens":120,"output_tokens_details":{"thinking_tokens":0}}`, 0},
		{`{"output_tokens":120,"output_tokens_details":{"thinking_tokens":75}}`, 75},
		{`{"output_tokens":20}`, 20},
	} {
		info := &relayconvert.ClaudeResponseInfo{}
		var start, delta dto.ClaudeResponse
		require.NoError(t, kitutil.UnmarshalJsonStr(`{"type":"message_start","message":{"usage":{"input_tokens":4,"output_tokens":50,"output_tokens_details":{"thinking_tokens":40}}}}`, &start))
		require.NoError(t, kitutil.UnmarshalJsonStr(`{"type":"message_delta","usage":`+tc.delta+`}`, &delta))
		require.True(t, relayconvert.FormatClaudeResponseInfo(&start, nil, info))
		assert.Equal(t, 40, info.Usage.CompletionTokenDetails.ReasoningTokens)
		require.True(t, relayconvert.FormatClaudeResponseInfo(&delta, nil, info))
		assert.Equal(t, tc.want, info.Usage.CompletionTokenDetails.ReasoningTokens, tc.delta)
	}
}

func TestClaudeStreamInitialBlockTokens(t *testing.T) {
	state := &relayconvert.ClaudeResponseInfo{}
	for _, block := range []dto.ClaudeMediaMessage{
		{Type: "thinking", Thinking: kitutil.GetPointer("consider ")},
		{Type: "text", Text: kitutil.GetPointer("answer")},
	} {
		event := &dto.ClaudeResponse{Type: "content_block_start", ContentBlock: &block}
		chunk := relayconvert.StreamResponseClaude2OpenAI(event)
		require.NotNil(t, chunk)
		require.Len(t, chunk.Choices, 1)
		require.True(t, relayconvert.FormatClaudeResponseInfo(event, chunk, state))
		assert.Equal(t, block.Thinking, chunk.Choices[0].Delta.ReasoningContent)
		assert.Equal(t, block.Text, chunk.Choices[0].Delta.Content)
	}
	assert.Equal(t, "consider answer", state.ResponseText.String())
}
