package oaichat

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponseOpenAI2ClaudeToolUseInputIsObject(t *testing.T) {
	tests := []struct {
		name string
		args string
		want string
	}{
		{name: "large integer", args: `{"id":9007199254740993}`, want: `{"id":9007199254740993}`},
		{name: "nested integer", args: `{"ids":[18446744073709551615]}`, want: `{"ids":[18446744073709551615]}`},
		{name: "precise decimal", args: `{"value":0.123456789012345678901}`, want: `{"value":0.123456789012345678901}`},
		{name: "object", args: `{"q":"x"}`, want: `{"q":"x"}`},
		{name: "empty", args: "", want: `{}`},
		{name: "invalid", args: "{", want: `{}`},
		{name: "null", args: "null", want: `{}`},
		{name: "array", args: `["x"]`, want: `{}`},
		{name: "string", args: `"x"`, want: `{}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := dto.Message{Role: "assistant"}
			msg.SetToolCalls([]dto.ToolCallRequest{
				{
					ID:   "call_1",
					Type: "function",
					Function: dto.FunctionRequest{
						Name:      "lookup",
						Arguments: tt.args,
					},
				},
			})

			resp := ResponseOpenAI2Claude(&dto.OpenAITextResponse{
				Id:    "chatcmpl_1",
				Model: "gpt-test",
				Choices: []dto.OpenAITextResponseChoice{
					{Message: msg, FinishReason: "tool_calls"},
				},
			}, nil)

			require.Len(t, resp.Content, 1)
			assert.Equal(t, "tool_use", resp.Content[0].Type)
			encoded, err := kitutil.Marshal(resp.Content[0].Input)
			require.NoError(t, err)
			assert.Equal(t, tt.want, string(encoded))
		})
	}
}

func TestResponseOpenAI2ClaudeUsageCarriesOpenAIBillingUsage(t *testing.T) {
	resp := ResponseOpenAI2Claude(&dto.OpenAITextResponse{
		Id:    "chatcmpl_1",
		Model: "gpt-test",
		Choices: []dto.OpenAITextResponseChoice{
			{Message: dto.Message{Role: "assistant", Content: "hello"}, FinishReason: "stop"},
		},
		Usage: dto.Usage{
			PromptTokens:     11,
			CompletionTokens: 5,
			TotalTokens:      16,
		},
	}, nil)

	require.NotNil(t, resp.Usage)
	assert.Equal(t, 11, resp.Usage.InputTokens)
	assert.Equal(t, 5, resp.Usage.OutputTokens)
	require.NotNil(t, resp.Usage.BillingUsage)
	require.NotNil(t, resp.Usage.BillingUsage.OpenAIUsage)
	assert.Equal(t, dto.BillingUsageSourceOAIChat, resp.Usage.BillingUsage.Source)
	assert.Equal(t, dto.BillingUsageSemanticOpenAI, resp.Usage.BillingUsage.Semantic)
	assert.Equal(t, 11, resp.Usage.BillingUsage.OpenAIUsage.PromptTokens)
	assert.Equal(t, 5, resp.Usage.BillingUsage.OpenAIUsage.CompletionTokens)
	assert.Equal(t, 16, resp.Usage.BillingUsage.OpenAIUsage.TotalTokens)
	assert.Nil(t, resp.Usage.BillingUsage.OpenAIUsage.BillingUsage)
}

func TestBuildClaudeUsageFromOpenAICacheWriteUsage(t *testing.T) {
	usage := buildClaudeUsageFromOpenAIUsage(&dto.Usage{
		PromptTokens:     3619,
		CompletionTokens: 36,
		TotalTokens:      3655,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens:     2921,
			CacheWriteTokens: 3616,
		},
	})

	require.NotNil(t, usage)
	// Claude semantics reports input_tokens excluding cache read/write; the
	// overlapping unadjusted prefixes drive the remainder negative, clamp to 0.
	assert.Equal(t, 0, usage.InputTokens)
	assert.Equal(t, 2921, usage.CacheReadInputTokens)
	assert.Equal(t, 3616, usage.CacheCreationInputTokens)
	assert.Equal(t, 36, usage.OutputTokens)
	require.NotNil(t, usage.BillingUsage)
	require.NotNil(t, usage.BillingUsage.OpenAIUsage)
	assert.Equal(t, dto.BillingUsageSemanticOpenAI, usage.BillingUsage.Semantic)
	assert.Equal(t, 3616, usage.BillingUsage.OpenAIUsage.PromptTokensDetails.CacheWriteTokens)
}

func TestStreamResponseOpenAI2ClaudeClosesTextThinkingAndToolBlocks(t *testing.T) {
	info := &convmeta.Values{
		ClaudeConvertInfo: &convmeta.ClaudeConvertInfo{
			LastMessagesType: convmeta.LastMessageTypeNone,
		},
	}

	info.SendResponseCount = 1
	textResponses := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
		Id:    "chatcmpl_1",
		Model: "gpt-test",
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					Content: ptr("hello"),
				},
			},
		},
	}, info)
	require.Len(t, textResponses, 3)
	assert.Equal(t, "message_start", textResponses[0].Type)
	assert.Equal(t, "content_block_start", textResponses[1].Type)
	assert.Equal(t, 0, textResponses[1].GetIndex())
	assert.Equal(t, "content_block_delta", textResponses[2].Type)

	info.SendResponseCount = 2
	thinkingResponses := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
		Id:    "chatcmpl_1",
		Model: "gpt-test",
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					ReasoningContent: ptr("thinking"),
				},
			},
		},
	}, info)
	require.Len(t, thinkingResponses, 3)
	assert.Equal(t, "content_block_stop", thinkingResponses[0].Type)
	assert.Equal(t, 0, thinkingResponses[0].GetIndex())
	assert.Equal(t, "content_block_start", thinkingResponses[1].Type)
	assert.Equal(t, 1, thinkingResponses[1].GetIndex())
	assert.Equal(t, "thinking", thinkingResponses[1].ContentBlock.Type)
	assert.Equal(t, "content_block_delta", thinkingResponses[2].Type)

	info.SendResponseCount = 3
	toolResponses := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
		Id:    "chatcmpl_1",
		Model: "gpt-test",
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					ToolCalls: []dto.ToolCallResponse{
						{
							Index: ptr(0),
							ID:    "call_1",
							Type:  "function",
							Function: dto.FunctionResponse{
								Name:      "lookup",
								Arguments: `{"q":"x"}`,
							},
						},
					},
				},
			},
		},
	}, info)
	require.Len(t, toolResponses, 3)
	assert.Equal(t, "content_block_stop", toolResponses[0].Type)
	assert.Equal(t, 1, toolResponses[0].GetIndex())
	assert.Equal(t, "content_block_start", toolResponses[1].Type)
	assert.Equal(t, 2, toolResponses[1].GetIndex())
	assert.Equal(t, "tool_use", toolResponses[1].ContentBlock.Type)
	assert.Equal(t, "content_block_delta", toolResponses[2].Type)

	info.SendResponseCount = 4
	finishResponses := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
		Id:    "chatcmpl_1",
		Model: "gpt-test",
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{FinishReason: ptr("tool_calls")},
		},
		Usage: &dto.Usage{
			PromptTokens:     7,
			CompletionTokens: 3,
			TotalTokens:      10,
		},
	}, info)
	require.Len(t, finishResponses, 3)
	assert.Equal(t, "content_block_stop", finishResponses[0].Type)
	assert.Equal(t, 2, finishResponses[0].GetIndex())
	assert.Equal(t, "message_delta", finishResponses[1].Type)
	assert.Equal(t, "tool_use", *finishResponses[1].Delta.StopReason)
	require.NotNil(t, finishResponses[1].Usage)
	require.NotNil(t, finishResponses[1].Usage.BillingUsage)
	require.NotNil(t, finishResponses[1].Usage.BillingUsage.OpenAIUsage)
	assert.Equal(t, 7, finishResponses[1].Usage.BillingUsage.OpenAIUsage.PromptTokens)
	assert.Equal(t, 3, finishResponses[1].Usage.BillingUsage.OpenAIUsage.CompletionTokens)
	assert.Equal(t, "message_stop", finishResponses[2].Type)
}

func TestNormalizeCacheCreationSplit(t *testing.T) {
	cache5m, cache1h := NormalizeCacheCreationSplit(10, 3, 2)
	assert.Equal(t, 8, cache5m)
	assert.Equal(t, 2, cache1h)

	cache5m, cache1h = NormalizeCacheCreationSplit(3, 5, 1)
	assert.Equal(t, 5, cache5m)
	assert.Equal(t, 1, cache1h)
}

func ptr[T any](value T) *T {
	return &value
}

func TestClaudeToolStreamClosesOnlyOpenedBlocks(t *testing.T) {
	info := &convmeta.Values{SendResponseCount: 1}
	first := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Delta: dto.ChatCompletionsStreamResponseChoiceDelta{ToolCalls: []dto.ToolCallResponse{
				{Index: ptr(18), ID: "read", Function: dto.FunctionResponse{Name: "lookup", Arguments: "{"}},
				{Index: ptr(3), ID: "write", Function: dto.FunctionResponse{Name: "save", Arguments: "{}"}},
			}},
		}},
	}, info)
	require.Len(t, first, 5)
	assert.Equal(t, "message_start", first[0].Type)
	assert.Equal(t, "read", first[1].ContentBlock.Id)
	assert.Equal(t, 0, first[1].GetIndex())
	assert.Equal(t, "write", first[3].ContentBlock.Id)
	assert.Equal(t, 1, first[3].GetIndex())

	info.IncrSendResponseCount()
	finalDelta := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Delta: dto.ChatCompletionsStreamResponseChoiceDelta{ToolCalls: []dto.ToolCallResponse{
				{Index: ptr(18), Function: dto.FunctionResponse{Arguments: "}"}},
				{Index: ptr(1024), ID: "third", Function: dto.FunctionResponse{Name: "confirm", Arguments: "{}"}},
			}},
			FinishReason: ptr("tool_calls"),
		}},
	}, info)
	require.Len(t, finalDelta, 3)
	assert.Equal(t, 0, finalDelta[0].GetIndex())
	assert.Equal(t, "}", *finalDelta[0].Delta.PartialJson)
	assert.Equal(t, 2, finalDelta[1].GetIndex())
	assert.Equal(t, 2, finalDelta[2].GetIndex())

	info.IncrSendResponseCount()
	end := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{Usage: &dto.Usage{TotalTokens: 10}}, info)
	require.Len(t, end, 5)
	for i := range 3 {
		assert.Equal(t, "content_block_stop", end[i].Type)
		assert.Equal(t, i, end[i].GetIndex())
	}
	assert.Equal(t, "tool_use", *end[3].Delta.StopReason)
	assert.Equal(t, "message_stop", end[4].Type)
	assert.Empty(t, FinalizeStreamResponseOpenAI2Claude(info))
}

func TestClaudeMixedChunkKeepsToolOpenForArguments(t *testing.T) {
	for _, tc := range []struct {
		name          string
		roleOnlyFirst bool
	}{{"first", false}, {"after role", true}} {
		t.Run(tc.name, func(t *testing.T) {
			info := &convmeta.Values{SendResponseCount: 1}
			if tc.roleOnlyFirst {
				StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
					Choices: []dto.ChatCompletionsStreamResponseChoice{{Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Role: "assistant"}}},
				}, info)
				info.IncrSendResponseCount()
			}
			events := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
				Choices: []dto.ChatCompletionsStreamResponseChoice{{
					Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
						ReasoningContent: ptr("consider"),
						Content:          ptr("checking"),
						ToolCalls: []dto.ToolCallResponse{
							{Index: ptr(7), ID: "read", Function: dto.FunctionResponse{Name: "lookup", Arguments: `{"id":`}},
						},
					},
				}},
			}, info)
			if !tc.roleOnlyFirst {
				require.NotEmpty(t, events)
				require.Equal(t, "message_start", events[0].Type)
				events = events[1:]
			}
			require.Len(t, events, 8)
			for i, kind := range []string{"thinking", "text", "tool_use"} {
				start, delta := events[i*3], events[i*3+1]
				require.Equal(t, "content_block_start", start.Type)
				require.Equal(t, kind, start.ContentBlock.Type)
				assert.Equal(t, i, start.GetIndex())
				require.Equal(t, "content_block_delta", delta.Type)
				assert.Equal(t, i, delta.GetIndex())
				if i < 2 {
					assert.Equal(t, "content_block_stop", events[i*3+2].Type)
					assert.Equal(t, i, events[i*3+2].GetIndex())
				}
			}
			assert.Equal(t, ptr("consider"), events[1].Delta.Thinking)
			assert.Equal(t, ptr("checking"), events[4].Delta.Text)
			assert.Equal(t, ptr(`{"id":`), events[7].Delta.PartialJson)

			info.IncrSendResponseCount()
			end := StreamResponseOpenAI2Claude(&dto.ChatCompletionsStreamResponse{
				Choices: []dto.ChatCompletionsStreamResponseChoice{{
					Delta: dto.ChatCompletionsStreamResponseChoiceDelta{ToolCalls: []dto.ToolCallResponse{
						{Index: ptr(7), Function: dto.FunctionResponse{Arguments: `9007199254740993}`}},
					}},
					FinishReason: ptr("tool_calls"),
				}},
				Usage: &dto.Usage{PromptTokens: 17, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 6}},
			}, info)
			require.Len(t, end, 4)
			require.Equal(t, "content_block_delta", end[0].Type)
			assert.Equal(t, 2, end[0].GetIndex())
			assert.Equal(t, ptr(`9007199254740993}`), end[0].Delta.PartialJson)
			assert.Equal(t, "content_block_stop", end[1].Type)
			assert.Equal(t, 2, end[1].GetIndex())
			require.Equal(t, "message_delta", end[2].Type)
			assert.Equal(t, ptr("tool_use"), end[2].Delta.StopReason)
			require.NotNil(t, end[2].Usage)
			assert.Equal(t, 11, end[2].Usage.InputTokens)
			assert.Equal(t, 6, end[2].Usage.CacheReadInputTokens)
			assert.Equal(t, "message_stop", end[3].Type)
		})
	}
}
