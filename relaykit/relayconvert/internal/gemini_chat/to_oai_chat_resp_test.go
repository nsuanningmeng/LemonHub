package geminichat

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func renderGeminiTextParts(t *testing.T, texts []string) map[string]string {
	t.Helper()
	parts := make([]dto.GeminiPart, len(texts))
	for i, text := range texts {
		parts[i] = dto.GeminiPart{Text: text}
	}

	response := ResponseGeminiChat2OpenAI("chatcmpl-test", 1, &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{
		Content:      dto.GeminiChatContent{Role: "model", Parts: parts},
		FinishReason: kitutil.GetPointer("STOP"),
	}}})
	require.Len(t, response.Choices, 1)

	event, _ := StreamResponseGeminiChat2OpenAI(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{
		Content: dto.GeminiChatContent{Role: "model", Parts: parts},
	}}})
	require.Len(t, event.Choices, 1)

	state := NewGeminiToChatStreamState("chatcmpl-test", 1)
	var streamed strings.Builder
	for _, part := range parts {
		chunks := state.ConvertChunk(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{
			Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{part}},
		}}}, "gemini-test", nil)
		for _, chunk := range chunks {
			for _, choice := range chunk.Choices {
				streamed.WriteString(choice.Delta.GetContentString())
			}
		}
	}

	return map[string]string{
		"non-stream":            response.Choices[0].Message.StringContent(),
		"one stream event":      event.Choices[0].Delta.GetContentString(),
		"stream event per part": streamed.String(),
	}
}

func TestGeminiToChatJoinsTextPartsVerbatim(t *testing.T) {
	for _, tt := range []struct {
		name  string
		texts []string
		want  string
		json  bool
	}{
		{name: "split word", texts: []string{"hel", "lo"}, want: "hello"},
		{name: "empty part", texts: []string{"a", "", "b"}, want: "ab"},
		{name: "newline only", texts: []string{"\n"}, want: "\n"},
		{name: "newline part", texts: []string{"a", "\n", "b"}, want: "a\nb"},
		{name: "trailing newline", texts: []string{"a\n", "b"}, want: "a\nb"},
		{name: "consecutive newline parts", texts: []string{"a", "\n", "\n", "b"}, want: "a\n\nb"},
		{name: "crlf part", texts: []string{"a", "\r\n", "b"}, want: "a\r\nb"},
		{name: "spaces backslashes and unicode", texts: []string{"  路径 C:\\", "temp\\n ", "😀\t"}, want: "  路径 C:\\temp\\n 😀\t"},
		{name: "json split in key", texts: []string{`{"reply`, `":"你好","reactions":[]}`}, want: `{"reply":"你好","reactions":[]}`, json: true},
		{name: "json split in chinese value", texts: []string{`{"reply":"你`, `好","reactions":[]}`}, want: `{"reply":"你好","reactions":[]}`, json: true},
		{name: "json split in number", texts: []string{`{"count":12`, `345}`}, want: `{"count":12345}`, json: true},
		{name: "json split in escape", texts: []string{`{"quote":"say \`, `"hi\"\u4f`, `60"}`}, want: `{"quote":"say \"hi\"\u4f60"}`, json: true},
		{name: "json split at whitespace boundary", texts: []string{`{"a":1,`, `"b":[1,2]}`}, want: `{"a":1,"b":[1,2]}`, json: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for form, got := range renderGeminiTextParts(t, tt.texts) {
				assert.Equal(t, tt.want, got, form)
				if tt.json {
					assert.JSONEq(t, tt.want, got, form)
				}
			}
		})
	}
}

func TestGeminiToChatPreservesFunctionCallIDsAndGeneratesMissingIDs(t *testing.T) {
	var input dto.GeminiChatResponse
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"candidates":[{"content":{"role":"model","parts":[
		{"functionCall":{"name":"lookup","args":{},"id":"call_lh_1"}},
		{"functionCall":{"name":"lookup","args":{}}},
		{"functionCall":{"name":"lookup","args":{},"id":""}},
		{"functionCall":{"name":"lookup","args":{},"id":7}}
	]}}]}`, &input))

	response := ResponseGeminiChat2OpenAI("chatcmpl-test", 1, &input)
	require.Len(t, response.Choices, 1)
	calls := response.Choices[0].Message.ParseToolCalls()
	stream, _ := StreamResponseGeminiChat2OpenAI(&input)
	require.Len(t, stream.Choices, 1)
	deltas := stream.Choices[0].Delta.ToolCalls
	require.Len(t, calls, 4)
	require.Len(t, deltas, 4)
	assert.Equal(t, "call_lh_1", calls[0].ID)
	assert.Equal(t, "call_lh_1", deltas[0].ID)
	for i := 1; i < len(calls); i++ {
		assert.True(t, strings.HasPrefix(calls[i].ID, "call_"))
		assert.True(t, strings.HasPrefix(deltas[i].ID, "call_"))
		assert.NotEqual(t, calls[i-1].ID, calls[i].ID)
		assert.NotEqual(t, deltas[i-1].ID, deltas[i].ID)
	}
}

func TestGeminiToChatSeparatesOnlyStructuredBlocks(t *testing.T) {
	image := dto.GeminiPart{InlineData: &dto.GeminiInlineData{MimeType: "image/png", Data: "iVBO"}}
	code := dto.GeminiPart{ExecutableCode: &dto.GeminiPartExecutableCode{Language: "python", Code: "print(1)"}}
	output := dto.GeminiPart{CodeExecutionResult: &dto.GeminiPartCodeExecutionResult{Outcome: "OUTCOME_OK", Output: "1"}}
	call := dto.GeminiPart{FunctionCall: &dto.FunctionCall{FunctionName: "get_weather", Arguments: map[string]any{"city": "Paris"}}}
	for _, tt := range []struct {
		name       string
		parts      []dto.GeminiPart
		want       string
		wantStream string
		toolCalls  int
	}{
		{
			name:       "text around image",
			parts:      []dto.GeminiPart{{Text: "See"}, {Text: " this:"}, image, {Text: "Done"}, {Text: "."}},
			want:       "See this:\n![image](data:image/png;base64,iVBO)\nDone.",
			wantStream: "See this:\n![image](data:image/png;base64,iVBO)\nDone.",
		},
		{
			name:       "empty text beside image",
			parts:      []dto.GeminiPart{{Text: ""}, image, {Text: ""}, {Text: "ok"}},
			want:       "![image](data:image/png;base64,iVBO)\nok",
			wantStream: "![image](data:image/png;base64,iVBO)\nok",
		},
		{
			name:       "code execution",
			parts:      []dto.GeminiPart{{Text: "Run"}, {Text: "ning:"}, code, output, {Text: "Result"}, {Text: " is 1."}},
			want:       "Running:\n```python\nprint(1)\n```\n```output\n1\n```\nResult is 1.",
			wantStream: "Running:\n```python\nprint(1)\n```\n\n```output\n1\n```\n\nResult is 1.",
		},
		{
			name:       "text around tool call",
			parts:      []dto.GeminiPart{{Text: "Checking"}, call, {Text: " weather."}},
			want:       "Checking weather.",
			wantStream: "Checking weather.",
			toolCalls:  1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			response := ResponseGeminiChat2OpenAI("chatcmpl-test", 1, &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{
				Content:      dto.GeminiChatContent{Role: "model", Parts: tt.parts},
				FinishReason: kitutil.GetPointer("STOP"),
			}}})
			require.Len(t, response.Choices, 1)
			choice := response.Choices[0]
			assert.Equal(t, tt.want, choice.Message.StringContent())
			assert.Len(t, choice.Message.ParseToolCalls(), tt.toolCalls)
			wantFinish := types.FinishReasonStop
			if tt.toolCalls > 0 {
				wantFinish = types.FinishReasonToolCalls
			}
			assert.Equal(t, wantFinish, choice.FinishReason)

			event, _ := StreamResponseGeminiChat2OpenAI(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{
				Content: dto.GeminiChatContent{Role: "model", Parts: tt.parts},
			}}})
			require.Len(t, event.Choices, 1)
			assert.Equal(t, tt.wantStream, event.Choices[0].Delta.GetContentString())
			assert.Len(t, event.Choices[0].Delta.ToolCalls, tt.toolCalls)
		})
	}
}

func TestGeminiToChatKeepsCandidateTextIndependent(t *testing.T) {
	candidates := []dto.GeminiChatCandidate{
		{Index: 0, Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: `{"a`}, {Text: `":1}`}}}},
		{Index: 1, Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "x"}, {Text: "\n"}}}},
	}
	want := map[int]string{0: `{"a":1}`, 1: "x\n"}

	response := ResponseGeminiChat2OpenAI("chatcmpl-test", 1, &dto.GeminiChatResponse{Candidates: candidates})
	require.Len(t, response.Choices, 2)
	for _, choice := range response.Choices {
		assert.Equal(t, want[choice.Index], choice.Message.StringContent())
	}

	event, _ := StreamResponseGeminiChat2OpenAI(&dto.GeminiChatResponse{Candidates: candidates})
	require.Len(t, event.Choices, 2)
	for _, choice := range event.Choices {
		assert.Equal(t, want[choice.Index], choice.Delta.GetContentString())
	}
}

func TestGeminiThoughtAndAnswerInOneEvent(t *testing.T) {
	input := &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{Content: dto.GeminiChatContent{Parts: []dto.GeminiPart{
		{Thought: true, Text: "think"}, {Thought: true, Text: "ing"}, {Text: "an"}, {Text: "swer"},
	}}}}}
	full := ResponseGeminiChat2OpenAI("id", 1, input)
	require.Len(t, full.Choices, 1)
	require.NotNil(t, full.Choices[0].Message.ReasoningContent)
	assert.Equal(t, "thinking", *full.Choices[0].Message.ReasoningContent)
	assert.Equal(t, "answer", full.Choices[0].Message.StringContent())
	event, _ := StreamResponseGeminiChat2OpenAI(input)
	require.Len(t, event.Choices, 1)
	assert.Equal(t, "thinking", event.Choices[0].Delta.GetReasoningContent())
	assert.Equal(t, "answer", event.Choices[0].Delta.GetContentString())
}

func TestGeminiStreamEndsEachCandidateOnceAndRetainsUsageTail(t *testing.T) {
	state := NewGeminiToChatStreamState("id", 1)
	var input dto.GeminiChatResponse
	require.NoError(t, kitutil.UnmarshalJsonStr(`{"candidates":[{"index":0,"finishReason":"FINISH_REASON_UNSPECIFIED","content":{"parts":[{"functionCall":{"name":"weather","args":{}}}]}},{"index":1,"finishReason":"MAX_TOKENS","content":{"parts":[{"text":"partial"}]}}]}`, &input))
	chunks := state.ConvertChunk(&input, "model", nil)
	require.Len(t, chunks, 2)
	require.Len(t, chunks[0].Choices, 2)
	assert.Nil(t, chunks[0].Choices[0].FinishReason)
	assert.Nil(t, chunks[0].Choices[1].FinishReason)
	require.Len(t, chunks[1].Choices, 1)
	assert.Equal(t, 1, chunks[1].Choices[0].Index)
	require.NotNil(t, chunks[1].Choices[0].FinishReason)
	assert.Equal(t, "length", *chunks[1].Choices[0].FinishReason)
	assert.Nil(t, chunks[1].Choices[0].Delta.Content)
	stop := &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{Index: 0, FinishReason: kitutil.GetPointer("STOP")}}}
	chunks = state.ConvertChunk(stop, "model", nil)
	require.Len(t, chunks, 1)
	require.Len(t, chunks[0].Choices, 1)
	require.NotNil(t, chunks[0].Choices[0].FinishReason)
	assert.Equal(t, "tool_calls", *chunks[0].Choices[0].FinishReason)
	assert.Empty(t, state.ConvertChunk(stop, "model", nil))
	chunks = state.ConvertChunk(&dto.GeminiChatResponse{}, "model", &dto.Usage{TotalTokens: 42})
	require.Len(t, chunks, 1)
	assert.Empty(t, chunks[0].Choices)
	require.NotNil(t, chunks[0].Usage)
	assert.Equal(t, 42, chunks[0].Usage.TotalTokens)
	assert.Empty(t, state.Finalize("model"))
}
