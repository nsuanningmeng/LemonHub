package geminichat

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiSplitTextAndThoughtsRetainTheirOwnWhitespace(t *testing.T) {
	frame := &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{
		Content: dto.GeminiChatContent{Parts: []dto.GeminiPart{
			{Thought: true, Text: "look"}, {Thought: true, Text: "ing"},
			{Text: `{"reply`}, {Text: `":"你好"}`}, {Text: "\n"}, {Text: "\n"},
		}},
	}}}
	want := "{\"reply\":\"你好\"}\n\n"
	full := ResponseGeminiChat2OpenAI("id", 1, frame)
	require.Len(t, full.Choices, 1)
	assert.Equal(t, want, full.Choices[0].Message.Content)
	assert.Equal(t, "looking", full.Choices[0].Message.GetReasoningContent())
	stream, _ := StreamResponseGeminiChat2OpenAI(frame)
	require.Len(t, stream.Choices, 1)
	assert.Equal(t, want, stream.Choices[0].Delta.GetContentString())
	assert.Equal(t, "looking", stream.Choices[0].Delta.GetReasoningContent())
}

func TestGeminiToolFinishIsPerCandidateAndDoesNotMaskTruncation(t *testing.T) {
	frame := &dto.GeminiChatResponse{}
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"candidates":[
        {"index":0,"content":{"parts":[{"functionCall":{"name":"lookup","args":{}}}]},"finishReason":"MAX_TOKENS"},
        {"index":1,"content":{"parts":[{"functionCall":{"name":"lookup","args":{}}}]},"finishReason":"SAFETY"},
        {"index":2,"content":{"parts":[{"functionCall":{"name":"lookup","args":{}}}]},"finishReason":"STOP"},
        {"index":3,"content":{"parts":[{"text":"hello"}]},"finishReason":"STOP"}
    ]}`, frame))
	result := ResponseGeminiChat2OpenAI("id", 1, frame)
	require.Len(t, result.Choices, 4)
	for i, reason := range []string{"length", "content_filter", "tool_calls", "stop"} {
		assert.Equal(t, reason, result.Choices[i].FinishReason)
		if i < 3 {
			assert.Len(t, result.Choices[i].Message.ParseToolCalls(), 1)
		}
	}
	frame.Candidates = frame.Candidates[:1]
	state := NewGeminiToChatStreamState("id", 1)
	chunks := state.ConvertChunk(frame, "model", nil)
	require.Len(t, chunks, 2)
	require.Len(t, chunks[0].Choices[0].Delta.ToolCalls, 1)
	assert.Nil(t, chunks[0].Choices[0].FinishReason)
	require.NotNil(t, chunks[1].Choices[0].FinishReason)
	assert.Equal(t, "length", *chunks[1].Choices[0].FinishReason)
	assert.Empty(t, state.Finalize("model"))
}

func TestGeminiFunctionResultsMatchDistinctCallsByNameAndOrder(t *testing.T) {
	var req dto.GeminiChatRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"contents":[
        {"role":"model","parts":[{"functionCall":{"name":"weather"}},{"functionCall":{"name":"time"}},{"functionCall":{"name":"weather"}}]},
        {"role":"user","parts":[{"functionResponse":{"name":"time"}},{"functionResponse":{"name":"weather"}},{"functionResponse":{"name":"weather"}}]},
        {"role":"model","parts":[{"functionCall":{"name":"weather"}}]},
        {"role":"user","parts":[{"functionResponse":{"name":"weather"}}]}
    ]}`, &req))
	chat, err := GeminiGenerateContentRequestToOpenAIChat(&req, nil)
	require.NoError(t, err)
	require.Len(t, chat.Messages, 6)
	calls := chat.Messages[0].ParseToolCalls()
	require.Len(t, calls, 3)
	for i, idx := range []int{1, 0, 2} {
		assert.Equal(t, calls[idx].ID, chat.Messages[i+1].ToolCallId)
	}
	next := chat.Messages[4].ParseToolCalls()
	require.Len(t, next, 1)
	assert.NotEqual(t, calls[0].ID, next[0].ID)
	assert.Equal(t, next[0].ID, chat.Messages[5].ToolCallId)
}

func TestGeminiMissingPromptOnlyUsesConsistentTotal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		metadata  dto.GeminiUsageMetadata
		prompt    int
		estimated bool
	}{
		{"derived", dto.GeminiUsageMetadata{CandidatesTokenCount: 1200, ThoughtsTokenCount: 236, TotalTokenCount: 1947, CachedContentTokenCount: 50}, 511, true},
		{"reported", dto.GeminiUsageMetadata{PromptTokenCount: 123, CandidatesTokenCount: 1200, ThoughtsTokenCount: 236, TotalTokenCount: 1947}, 123, false},
		{"tool input", dto.GeminiUsageMetadata{ToolUsePromptTokenCount: 22, CandidatesTokenCount: 1200, ThoughtsTokenCount: 236, TotalTokenCount: 1947}, 41, true},
		{"missing total", dto.GeminiUsageMetadata{CandidatesTokenCount: 1200, ThoughtsTokenCount: 236}, 19, true},
		{"inconsistent total", dto.GeminiUsageMetadata{CandidatesTokenCount: 1200, ThoughtsTokenCount: 236, TotalTokenCount: 1222}, 19, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := tc.metadata.PromptTokenCount
			got := UsageFromGeminiMetadata(&tc.metadata, 19)
			assert.Equal(t, original, tc.metadata.PromptTokenCount)
			assert.Equal(t, tc.prompt, got.PromptTokens)
			assert.Equal(t, 1436, got.CompletionTokens)
			require.NotNil(t, got.BillingUsage)
			assert.Equal(t, tc.estimated, got.BillingUsage.Estimated)
			if tc.estimated {
				detail := got.BillingUsage.GeminiUsageMetadata
				require.NotNil(t, detail)
				assert.Equal(t, tc.prompt-tc.metadata.ToolUsePromptTokenCount, detail.PromptTokenCount)
				assert.Equal(t, tc.metadata.CachedContentTokenCount, detail.CachedContentTokenCount)
				assert.Equal(t, 236, detail.ThoughtsTokenCount)
			}
		})
	}
}
