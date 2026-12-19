package relayconvert

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiToolHistoryPreservesParallelIDsAndNumbers(t *testing.T) {
	var chat dto.GeneralOpenAIRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"m","messages":[
		{"role":"assistant","tool_calls":[
			{"type":"function","id":"call_lh_first","function":{"name":"lookup","arguments":"{\"number\":9007199254740993}"}},
			{"type":"function","id":"second","function":{"name":"lookup","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"second","content":"found"},
		{"role":"tool","tool_call_id":"call_lh_first","content":"{\"key\":9007199254740995}"}]}`, &chat))
	var responses dto.OpenAIResponsesRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"model":"m","input":[
		{"type":"function_call","call_id":"call_lh_first","name":"lookup","arguments":"{\"number\":9007199254740993}"},
		{"type":"function_call","call_id":"second","name":"lookup","arguments":"{}"},
		{"type":"function_call_output","call_id":"second","output":"found"},
		{"type":"function_call_output","call_id":"call_lh_first","output":"{\"key\":9007199254740995}"}]}`, &responses))
	fromChat, err := OpenAIChatRequestToGeminiGenerateContent(context.Background(), chat, nil)
	require.NoError(t, err)
	fromResponses, err := OpenAIResponsesRequestToGeminiChat(context.Background(), &responses, nil)
	require.NoError(t, err)
	for _, request := range []*dto.GeminiChatRequest{fromChat, fromResponses} {
		raw, err := kitutil.Marshal(request)
		require.NoError(t, err)
		assert.Contains(t, string(raw), "9007199254740993")
		assert.Contains(t, string(raw), "9007199254740995")
		var history dto.GeminiChatRequest
		require.NoError(t, kitutil.Unmarshal(raw, &history))
		restored, err := GeminiGenerateContentRequestToOpenAIChat(&history, nil)
		require.NoError(t, err)
		require.Len(t, restored.Messages, 3)
		calls := restored.Messages[0].ParseToolCalls()
		require.Len(t, calls, 2)
		assert.Equal(t, "call_lh_first", calls[0].ID)
		assert.Equal(t, "second", calls[1].ID)
		assert.Equal(t, `{"number":9007199254740993}`, calls[0].Function.Arguments)
		assert.Equal(t, calls[1].ID, restored.Messages[1].ToolCallId)
		assert.Equal(t, calls[0].ID, restored.Messages[2].ToolCallId)
		assert.Contains(t, restored.Messages[2].StringContent(), "9007199254740995")
	}
}

func TestGeminiToolHistoryPairsImplicitResultsByNameAndOrder(t *testing.T) {
	var input dto.GeminiChatRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"contents":[
		{"role":"model","parts":[{"functionCall":{"name":"a","args":{}}},{"functionCall":{"name":"b","args":{}}},{"functionCall":{"name":"a","args":{}}}]},
		{"role":"user","parts":[{"functionResponse":{"name":"b","response":{}}},{"functionResponse":{"name":"a","response":{}}},{"functionResponse":{"name":"a","response":{}}}]}]}`, &input))
	result, err := GeminiGenerateContentRequestToOpenAIChat(&input, nil)
	require.NoError(t, err)
	require.Len(t, result.Messages, 4)
	calls := result.Messages[0].ParseToolCalls()
	require.Len(t, calls, 3)
	assert.Equal(t, calls[1].ID, result.Messages[1].ToolCallId)
	assert.Equal(t, calls[0].ID, result.Messages[2].ToolCallId)
	assert.Equal(t, calls[2].ID, result.Messages[3].ToolCallId)
	assert.NotEqual(t, calls[0].ID, calls[2].ID)
}

func TestGeminiHistoryRejectsMismatchedToolResult(t *testing.T) {
	var input dto.GeminiChatRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"contents":[
		{"role":"model","parts":[{"functionCall":{"name":"read","id":"lookup","args":{}}}]},
		{"role":"user","parts":[{"functionResponse":{"name":"write","id":"lookup","response":{}}}]}]}`, &input))
	_, err := GeminiGenerateContentRequestToOpenAIChat(&input, nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "lookup")
}

func TestGeminiConversionPreservesExplicitZeroLimits(t *testing.T) {
	var req dto.GeminiChatRequest
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"generationConfig":{"maxOutputTokens":0,"topP":0,"topK":0}}`, &req))
	chat, err := GeminiGenerateContentRequestToOpenAIChat(&req, nil)
	require.NoError(t, err)
	require.NotNil(t, chat.MaxTokens)
	assert.Zero(t, *chat.MaxTokens)
	require.NotNil(t, chat.TopK)
	assert.Zero(t, *chat.TopK)
	require.NotNil(t, chat.TopP)
	assert.Zero(t, *chat.TopP)
}

func TestGeminiFunctionResponsePreservesIDAndArgumentPrecision(t *testing.T) {
	const call = `{"tool_calls":[{"type":"function","id":"x","function":{"name":"find","arguments":"{\"id\":9007199254740993}"}}]}`
	var response dto.OpenAITextResponse
	var stream dto.ChatCompletionsStreamResponse
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"choices":[{"message":`+call+`}]}`, &response))
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"choices":[{"delta":`+call+`}]}`, &stream))
	for _, out := range []*dto.GeminiChatResponse{ResponseOpenAI2Gemini(&response, nil), StreamResponseOpenAI2Gemini(&stream, nil)} {
		require.NotNil(t, out)
		require.Len(t, out.Candidates, 1)
		parts := out.Candidates[0].Content.Parts
		require.Len(t, parts, 1)
		require.NotNil(t, parts[0].FunctionCall)
		assert.Equal(t, `"x"`, string(parts[0].FunctionCall.ID))
		raw, err := kitutil.Marshal(parts[0].FunctionCall.Arguments)
		require.NoError(t, err)
		assert.Equal(t, `{"id":9007199254740993}`, string(raw))
	}
}
