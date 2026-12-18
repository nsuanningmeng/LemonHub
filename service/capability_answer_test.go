package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func capabilitySSE(records ...string) string {
	return "data: " + strings.Join(records, "\n\ndata: ") + "\n\n"
}

func TestDecodeCapabilityAnswerVisibleText(t *testing.T) {
	for _, tt := range []struct {
		name, protocol, body string
		stream               bool
	}{
		{"chat", "chat", `{"model":"v1","choices":[{"message":{"role":"assistant","content":"A B","reasoning_content":"private"},"finish_reason":"stop"}]}`, false},
		{"claude", "claude", `{"model":"v1","role":"assistant","content":[{"type":"thinking","thinking":"hidden"},{"type":"text","text":"A "},{"type":"text","text":"B"}],"stop_reason":"end_turn"}`, false},
		{"responses", "responses", `{"model":"v1","status":"completed","input":"echo","output":[{"type":"reasoning","summary":[{"text":"private"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"A B"}]}]}`, false},
		{"gemini", "gemini", `{"modelVersion":"v1","candidates":[{"content":{"role":"model","parts":[{"text":"private","thought":true},{"text":"A B"}]},"finishReason":"STOP"}]}`, false},
		{"chat usage and heartbeat", "chat", ": keep-alive\r\n\r\n" + strings.ReplaceAll(capabilitySSE(
			`{"model":"v1","choices":[{"delta":{"role":"assistant","reasoning_content":"private"}}]}`,
			`{"choices":[{"index":0,"delta":{"content":"A "},"finish_reason":null}]}`,
			`{"choices":[{"index":0,"delta":{"content":"B"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"total_tokens":16}}`, "[DONE]"), "\n", "\r\n"), true},
		{"claude blocks", "claude", "event: message_start\n" + capabilitySSE(
			`{"type":"message_start","message":{"role":"assistant","model":"v1","content":[]}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hidden"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"A "}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"B"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`, `{"type":"message_stop"}`), true},
		{"gemini deltas", "gemini", capabilitySSE(
			`{"modelVersion":"v1","candidates":[{"index":0,"content":{"parts":[{"text":"private","thought":true},{"text":"A "}]}}]}`,
			`{"candidates":[{"index":0,"content":{"parts":[{"text":"B"}]},"finishReason":"STOP"}]}`), true},
		{"responses final snapshot", "responses", capabilitySSE(
			`{"type":"response.created","response":{"model":"v1","status":"in_progress"}}`,
			`{"type":"response.output_text.delta","delta":"A B"}`,
			`{"type":"response.output_text.done","text":"A B"}`,
			`{"type":"response.completed","response":{"model":"v1","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"A B"}]}]}}`), true},
		{"responses terminal usage only", "responses", capabilitySSE(
			`{"type":"response.reasoning_summary_text.delta","delta":"private"}`,
			`{"type":"response.output_text.delta","delta":"A "}`,
			`{"type":"response.output_text.delta","delta":"B"}`,
			`{"type":"response.completed","response":{"model":"v1","status":"completed","usage":{"total_tokens":16}}}`), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, ok := DecodeCapabilityAnswer(tt.protocol, []byte(tt.body), tt.stream)
			require.True(t, ok)
			assert.Equal(t, CapabilityAnswer{Model: "v1", Text: "A B"}, result)
		})
	}
}

func TestDecodeCapabilityAnswerToolNamesOnly(t *testing.T) {
	for _, tt := range []struct {
		name, protocol, body string
		stream               bool
		names                []string
	}{
		{"chat", "chat", `{"choices":[{"message":{"content":"not a final answer","tool_calls":[{"type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, false, []string{"read"}},
		{"legacy", "chat", `{"choices":[{"message":{"function_call":{"name":"read","arguments":"{}"}},"finish_reason":"function_call"}]}`, false, []string{"read"}},
		{"chat parallel fragmented arguments", "chat", capabilitySSE(
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{"}},{"index":1,"function":{"name":"list","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]},"finish_reason":"tool_calls"}]}`, "[DONE]"), true, []string{"read", "list"}},
		{"claude", "claude", `{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","name":"read","input":{"arg":"private"}}]}`, false, []string{"read"}},
		{"claude fragmented arguments", "claude", capabilitySSE(
			`{"type":"message_start","message":{"role":"assistant"}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"read","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`, `{"type":"message_stop"}`), true, []string{"read"}},
		{"gemini", "gemini", `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"functionCall":{"name":"read","args":{"x":"private"}}}]}}]}`, false, []string{"read"}},
		{"responses", "responses", capabilitySSE(
			`{"type":"response.function_call_arguments.delta","delta":"{}"}`,
			`{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"read","arguments":"{}"}]}}`), true, []string{"read"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, ok := DecodeCapabilityAnswer(tt.protocol, []byte(tt.body), tt.stream)
			require.True(t, ok)
			assert.Equal(t, CapabilityAnswer{Tools: tt.names}, result)
		})
	}
}

func TestDecodeCapabilityAnswerRejectsAmbiguousOrIncompleteTurns(t *testing.T) {
	const chatEnd = `{"model":"a","choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`
	deep := strings.Repeat("[", 256) + "0" + strings.Repeat("]", 256)
	for _, tt := range []struct {
		name, protocol, body string
		stream               bool
	}{
		{"unnamed", "unknown", `{}`, false},
		{"invalid json", "chat", `{"choices":[}`, false},
		{"nested SSE", "chat", capabilitySSE(`{"metadata":`+deep+`,"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`, "[DONE]"), true},
		{"nested tool arguments", "chat", `{"choices":[{"message":{"function_call":{"name":"read","arguments":"{\"arg\":` + deep + `}"}},"finish_reason":"function_call"}]}`, false},
		{"oversize", "chat", strings.Repeat(" ", 128<<10) + `{"choices":[{"message":{"content":"x"},"finish_reason":"stop"}]}`, false},
		{"multiple", "chat", `{"choices":[{"message":{"content":"x"},"finish_reason":"stop"},{}]}`, false},
		{"echo", "chat", `{"choices":[{"message":{"role":"user","content":"x"},"finish_reason":"stop"}]}`, false},
		{"refusal", "chat", `{"choices":[{"message":{"content":"x","refusal":"denied"},"finish_reason":"stop"}]}`, false},
		{"length", "chat", `{"choices":[{"message":{"content":"x"},"finish_reason":"length"}]}`, false},
		{"thinking markup", "chat", `{"choices":[{"message":{"content":"<think>private</think>"},"finish_reason":"stop"}]}`, false},
		{"no done", "chat", capabilitySSE(chatEnd), true},
		{"no finish", "chat", capabilitySSE(`{"choices":[{"delta":{"content":"x"}}]}`, "[DONE]"), true},
		{"model change", "chat", capabilitySSE(`{"model":"b","choices":[{"delta":{"content":"x"}}]}`, chatEnd, "[DONE]"), true},
		{"trailing error", "chat", capabilitySSE(chatEnd, "[DONE]", `{"error":{}}`), true},
		{"partial tool", "chat", capabilitySSE(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{"}}]},"finish_reason":"tool_calls"}]}`, "[DONE]"), true},
		{"refused", "claude", `{"stop_reason":"refusal","content":[{"type":"text","text":"x"}]}`, false},
		{"unclosed block", "claude", capabilitySSE(`{"type":"message_start","message":{"role":"assistant"}}`, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"x"}}`, `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`, `{"type":"message_stop"}`), true},
		{"safety", "gemini", `{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"SAFETY"}]}`, false},
		{"blocked", "gemini", `{"candidates":[{"safetyRatings":[{"blocked":true}],"content":{"parts":[{"text":"x"}]},"finishReason":"STOP"}]}`, false},
		{"tool response", "gemini", `{"candidates":[{"content":{"parts":[{"text":"x"},{"functionResponse":{"name":"read"}}]},"finishReason":"STOP"}]}`, false},
		{"multiple candidate", "gemini", `{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"STOP"},{}]}`, false},
		{"missing terminal", "responses", capabilitySSE(`{"type":"response.output_text.delta","delta":"x"}`), true},
		{"incomplete terminal", "responses", capabilitySSE(`{"type":"response.output_text.delta","delta":"x"}`, `{"type":"response.incomplete","response":{"status":"incomplete"}}`), true},
		{"refusal part", "responses", `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"x"},{"type":"refusal","refusal":"no"}]}]}`, false},
		{"terminal mismatch", "responses", capabilitySSE(`{"type":"response.created","response":{"model":"a"}}`, `{"type":"response.output_text.delta","delta":"x"}`, `{"type":"response.completed","response":{"status":"completed","model":"b"}}`), true},
		{"divergent terminal snapshot", "responses", capabilitySSE(`{"type":"response.output_text.delta","delta":"x"}`, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"y"}]}]}}`), true},
		{"mixed streams", "gemini", capabilitySSE(`{"responseId":"a","candidates":[{"content":{"parts":[{"text":"x"}]}}]}`, `{"responseId":"b","candidates":[{"finishReason":"STOP"}]}`), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, ok := DecodeCapabilityAnswer(tt.protocol, []byte(tt.body), tt.stream)
			assert.False(t, ok)
			assert.Equal(t, CapabilityAnswer{}, result)
		})
	}
}
