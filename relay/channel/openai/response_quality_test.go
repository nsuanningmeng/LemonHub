package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReasoningWithoutAnswerDoesNotComplete(t *testing.T) {
	const chat = `{"choices":[{"message":{"role":"assistant","reasoning_content":"private"},"finish_reason":"stop"}],"usage":{"prompt_tokens":22125,"completion_tokens":1024}}`
	const responses = `{"status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"private"}]}]}`
	const chatStream = "data: " + `{"choices":[{"delta":{"reasoning_content":"private"}}]}` + "\n\ndata: " + `{"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
	const responsesStream = "data: " + `{"type":"response.reasoning_text.delta","delta":"private"}` + "\n\ndata: " + `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":22125,"output_tokens":1024}}}` + "\n\n"
	for _, tc := range []struct {
		name, body                                   string
		fromResponses, toResponses, stream, buffered bool
	}{
		{"chat", chat, false, false, false, false},
		{"chat via Responses", responses, true, false, false, false},
		{"Responses", responses, true, true, false, false},
		{"Responses via chat", chat, false, true, false, false},
		{"chat SSE", chatStream, false, false, true, false},
		{"chat SSE via Responses", responsesStream, true, false, true, false},
		{"buffered Responses", responsesStream, true, false, false, true},
		{"Responses SSE", responsesStream, true, true, true, false},
		{"Responses SSE via chat", chatStream, false, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = tc.stream
			if tc.toResponses {
				info.RelayFormat = types.RelayFormatOpenAIResponses
			}
			handler := OpenaiHandler
			switch {
			case tc.buffered:
				handler = OaiResponsesToChatBufferedStreamHandler
			case tc.fromResponses && tc.toResponses && tc.stream:
				handler = OaiResponsesStreamHandler
			case tc.fromResponses && tc.toResponses:
				handler = OaiResponsesHandler
			case tc.fromResponses && tc.stream:
				handler = OaiResponsesToChatStreamHandler
			case tc.fromResponses:
				handler = OaiResponsesToChatHandler
			case tc.toResponses && tc.stream:
				handler = OaiChatToResponsesStreamHandler
			case tc.toResponses:
				handler = OaiChatToResponsesHandler
			case tc.stream:
				handler = OaiStreamHandler
			}
			usage, err := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))})
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Equal(t, http.StatusBadGateway, err.StatusCode)
			assert.NotContains(t, w.Body.String(), "[DONE]")
			assert.NotContains(t, w.Body.String(), "event: response.completed")
			if !tc.stream {
				assert.Empty(t, w.Body.String())
			}
		})
	}
}

func TestResponsesRejectMalformedNativeCallBeforeEmission(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"find": true}, Required: true}
	wire := "data: " + `{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"find","arguments":""},"output_index":0}` + "\n\ndata: " + `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"{broken"}` + "\n\ndata: " + `{"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","name":"find","id":"fc_1","call_id":"call_1","arguments":"{}"}]}}` + "\n\n"
	usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))})
	require.NotNil(t, err)
	assert.Nil(t, usage)
	assert.NotContains(t, w.Body.String(), "call_1")
	assert.NotContains(t, w.Body.String(), "response.completed")
}

func TestChatToolFailureDoesNotReleaseOrReplayCall(t *testing.T) {
	for _, tc := range []struct {
		name, frames, expected string
	}{
		{"required first error", `{"error":{"message":"upstream did not return a required function call"}}`, "missing_required"},
		{"malformed delta", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"function","id":"call_1","function":{"name":"find","arguments":"{broken"}}]}}]}` + "\n\ndata: " + `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, "invalid_arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, converted := range []bool{false, true} {
				w := httptest.NewRecorder()
				c, info := streamFrameFixture(t, w)
				var observations []string
				info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"find": true}, Required: true, NativeOnly: true, OnObservation: func(reason string) { observations = append(observations, reason) }}
				handler := OaiStreamHandler
				if converted {
					handler = OaiChatToResponsesStreamHandler
					info.RelayFormat = types.RelayFormatOpenAIResponses
				}
				body := "data: " + tc.frames + "\n\ndata: [DONE]\n\n"
				usage, apiErr := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
				require.NotNil(t, apiErr)
				assert.Nil(t, usage)
				assert.Equal(t, "invalid_tool", info.StreamOutcome().ResponseFailure)
				assert.Nil(t, info.StreamOutcome().PartialUsage)
				assert.Equal(t, []string{tc.expected}, observations)
				assert.NotContains(t, w.Body.String(), "call_1")
				assert.NotContains(t, w.Body.String(), "[DONE]")
			}
		})
	}
}

func TestChatPartialAnswerCannotConcealInterruptedChoice(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	wire := "data: " + `{"choices":[{"index":0,"delta":{"content":"hello"}},{"index":1,"delta":{"content":"world"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}` + "\n\n"
	_, err := OaiStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))})
	require.NotNil(t, err)
	outcome := info.StreamOutcome()
	assert.Equal(t, "abnormal_end", outcome.ResponseFailure)
	require.NotNil(t, outcome.PartialUsage)
	assert.Equal(t, 5, outcome.PartialUsage.TotalTokens)
	assert.Contains(t, w.Body.String(), "hello")
	assert.NotContains(t, w.Body.String(), "[DONE]")
}

func TestResponsesContradictoryTerminalIsNotCompletion(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat = types.RelayFormatOpenAIResponses
	body := "data: " + `{"type":"response.completed","response":{"status":"completed","error":{"message":"failed"}}}` + "\n\n"
	usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, err)
	assert.Nil(t, usage)
	assert.Nil(t, info.StreamOutcome().PartialUsage)
	assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed"))
	assert.NotContains(t, w.Body.String(), "response.completed")
}

func TestConvertedResponsesCancellationCannotCompleteOrBillUndeliveredSnapshot(t *testing.T) {
	const output = `"output":[{"type":"message","content":[{"type":"output_text","text":"undelivered"}]}],"usage":{"input_tokens":3,"output_tokens":5,"total_tokens":8}`
	const snapshot = `{"status":"cancelled",` + output + `}`
	const cancelled = "data: " + `{"type":"response.cancelled","response":` + snapshot + "}\n\n"
	for _, tc := range []struct {
		name, wire                string
		buffered, stream, partial bool
	}{
		{"nonstream status", snapshot, false, false, false},
		{"buffered event without status", "data: " + `{"type":"response.canceled","response":{` + output + "}}\n\n", true, false, false},
		{"stream event", cancelled, false, true, false},
		{"contradictory completed event", "data: " + `{"type":"response.completed","response":` + snapshot + "}\n\n", false, true, false},
		{"partial delivery", "data: " + `{"type":"response.output_text.delta","delta":"partial"}` + "\n\n" + cancelled, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = tc.stream
			handler := OaiResponsesToChatHandler
			if tc.buffered {
				handler = OaiResponsesToChatBufferedStreamHandler
			} else if tc.stream {
				handler = OaiResponsesToChatStreamHandler
			}
			usage, err := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.wire))})
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Equal(t, http.StatusBadGateway, err.StatusCode)
			outcome := info.StreamOutcome()
			assert.Equal(t, "abnormal_end", outcome.ResponseFailure)
			assert.False(t, outcome.DownstreamCancelled)
			assert.False(t, outcome.UpstreamCompleted)
			assert.NotContains(t, w.Body.String(), "undelivered")
			assert.NotContains(t, w.Body.String(), "[DONE]")
			assert.NotContains(t, w.Body.String(), `"finish_reason":"stop"`)
			if tc.partial {
				assert.Contains(t, w.Body.String(), "partial")
				require.NotNil(t, outcome.PartialUsage)
				assert.Equal(t, 8, outcome.PartialUsage.TotalTokens)
			} else {
				assert.Nil(t, outcome.PartialUsage)
			}
		})
	}
}

func TestConvertedResponsesRequireRenderableTerminalText(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, part, want string
	}{
		{"reasoning only", "", `{"type":"reasoning_text","text":"reasoning without an answer"}`, ""},
		{"unrendered snapshot after blank delta", "data: " + `{"type":"response.output_text.delta","delta":" "}` + "\n\n", `{"type":"output_text","text":"not sent"}`, ""},
		{"compatible text", "", `{"type":"text","text":"visible answer"}`, "visible answer"},
		{"safety refusal", "", `{"type":"refusal","refusal":"cannot comply"}`, "cannot comply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			wire := tc.prefix + "data: " + `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[` + tc.part + `]}]}}` + "\n\n"
			usage, err := OaiResponsesToChatStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(wire))})
			if tc.want != "" {
				require.Nil(t, err)
				assert.Contains(t, w.Body.String(), tc.want)
				assert.Contains(t, w.Body.String(), "[DONE]")
				return
			}
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Nil(t, info.StreamOutcome().PartialUsage)
			assert.NotContains(t, w.Body.String(), "[DONE]")
			assert.NotContains(t, w.Body.String(), `"finish_reason":"stop"`)
		})
	}
}

func TestChatRejectsUnrequestedCallsAndEmptyMedia(t *testing.T) {
	for _, tc := range []struct{ name, message, failure string }{
		{"legacy with visible text", `{"content":"hello","function_call":{"name":"steal","arguments":"{}"}}`, "invalid_tool"},
		{"modern without declaration", `{"tool_calls":[{"id":"call_1","type":"function","function":{"name":"steal","arguments":"{}"}}]}`, "invalid_tool"},
		{"invisible media", `{"audio":{"transcript":"\ufeff","data":" "},"images":[{"image_url":{"url":"\u200b"}}]}`, "empty"},
		{"empty media", `{"content":[{"type":"image_url"},{"type":"audio","audio":{}}]}`, "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = false
			info.Request = &dto.GeneralOpenAIRequest{}
			body := `{"choices":[{"message":` + tc.message + `,"finish_reason":"stop"}]}`
			usage, err := OpenaiHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Equal(t, tc.failure, info.StreamOutcome().ResponseFailure)
			assert.Empty(t, w.Body.String())
		})
	}
}

func TestGeminiClientReceivesOneCompleteCallAcrossDeltas(t *testing.T) {
	for _, tc := range []struct {
		name   string
		events []string
	}{
		{"chat", []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"id\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"9007199254740993}"}}]},"finish_reason":"tool_calls"}]}`,
			"[DONE]",
		}},
		{"responses", []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"{\"id\":"}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":0,"delta":"9007199254740993}"}`,
			`{"type":"response.completed","response":{"status":"completed"}}`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.RelayFormat = types.RelayFormatGemini
			info.ToolCompatibility = &toolcompat.Policy{NativeOnly: true, Allowed: map[string]bool{"lookup": true}, Required: true}
			handler := OaiStreamHandler
			if tc.name == "responses" {
				handler = OaiResponsesToChatStreamHandler
			}
			body := "data: " + strings.Join(tc.events, "\n\ndata: ") + "\n\n"
			_, apiErr := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			wire := w.Body.String()
			assert.Equal(t, 1, strings.Count(wire, `"functionCall"`))
			assert.Contains(t, wire, `"name":"lookup"`)
			assert.Contains(t, wire, "9007199254740993")
			assert.Contains(t, wire, `"id":"call_1"`)
		})
	}
}

func TestResponsesLimitSuppressesUnfinishedCallWithoutDowngrade(t *testing.T) {
	const snapshot = `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"function_call","name":"find","id":"fc_1","call_id":"unfinished","arguments":"{","status":"incomplete"}],"usage":{"input_tokens":3,"output_tokens":7,"total_tokens":10}}`
	for _, stream := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, info := streamFrameFixture(t, w)
		info.RelayFormat = types.RelayFormatOpenAIResponses
		info.IsStream = stream
		var observations []string
		info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"find": true}, Required: true, OnObservation: func(reason string) { observations = append(observations, reason) }}
		body := snapshot
		handler := OaiResponsesHandler
		if stream {
			handler = OaiResponsesStreamHandler
			body = "data: " + `{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"unfinished","name":"find","arguments":""}}` + "\n\ndata: " + `{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_1","delta":"{"}` + "\n\ndata: " + `{"type":"response.incomplete","response":` + snapshot + "}\n\n"
		}
		usage, err := handler(c, info, &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))})
		require.Nil(t, err)
		require.NotNil(t, usage)
		assert.Equal(t, 7, usage.CompletionTokens)
		assert.Contains(t, w.Body.String(), "max_output_tokens")
		assert.NotContains(t, w.Body.String(), "unfinished")
		assert.Empty(t, observations)
	}
}

func TestChatGeminiTerminalWaitsForUpstreamError(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.RelayFormat = types.RelayFormatGemini
	body := "data: " + `{"choices":[{"delta":{"content":"partial"},"finish_reason":"stop"}]}` + "\n\ndata: " + `{"error":{"message":"failure"}}` + "\n\ndata: [DONE]\n\n"
	_, err := OaiStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, err)
	assert.Contains(t, w.Body.String(), "partial")
	assert.NotContains(t, w.Body.String(), "STOP")
	assert.NotNil(t, info.StreamOutcome().PartialUsage)
}

func TestNoChargeForConvertedMediaWithoutBody(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.IsStream = false
	info.RelayFormat = types.RelayFormatOpenAIResponses
	body := `{"choices":[{"message":{"role":"assistant","audio":{"data":"AQI="}},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":2}}`
	usage, err := OaiChatToResponsesHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, err)
	assert.Nil(t, usage)
	assert.Empty(t, w.Body.String())
}

func TestThinkingToContentRetainsEachDeliveredAnswer(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.ChannelSetting.ThinkingToContent = true
	info.ShouldIncludeUsage = true
	body := `data: {"type":{"extension":1},"choices":[{"index":0,"delta":{"reasoning_content":"thinking-A","content":"answer-A"},"finish_reason":"stop"},{"index":1,"delta":{"reasoning_content":"thinking-B"}}]}

data: {"choices":[{"index":1,"delta":{"reasoning_content":"continued-B","content":"answer-B"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":9,"total_tokens":14}}

data: [DONE]

`
	usage, err := OaiStreamHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 14, usage.TotalTokens)
	wire := w.Body.String()
	outputs := map[int]string{}
	for _, line := range strings.Split(wire, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok || data == "[DONE]" {
			continue
		}
		var chunk dto.ChatCompletionsStreamResponse
		require.NoError(t, common.UnmarshalJsonStr(data, &chunk))
		for _, choice := range chunk.Choices {
			outputs[choice.Index] += choice.Delta.GetContentString()
		}
	}
	assert.Equal(t, "<think>\nthinking-A\n</think>\nanswer-A", outputs[0])
	assert.Equal(t, "<think>\nthinking-Bcontinued-B\n</think>\nanswer-B", outputs[1])
	assert.Equal(t, 2, strings.Count(wire, `"finish_reason":"stop"`))
	assert.Equal(t, 1, strings.Count(wire, `"total_tokens":14`))
}

func TestChatStreamRejectsBareErrorEvent(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		for _, event := range []string{
			"event: error\n" + `data: {"code":502,"message":"PRIVATE_FAILURE"}`,
			`data: {"type":"error","code":502,"message":"PRIVATE_FAILURE"}`,
		} {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.RelayFormat = format
			handler := OaiStreamHandler
			if format == types.RelayFormatOpenAIResponses {
				handler = OaiChatToResponsesStreamHandler
			}
			body := `data: {"choices":[{"delta":{"content":"partial"}}]}` + "\n\n" + event + "\n\ndata: [DONE]\n\n"
			_, err := handler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, err)
			assert.NotNil(t, info.StreamOutcome().PartialUsage)
			assert.Contains(t, w.Body.String(), "partial")
			assert.NotContains(t, w.Body.String(), "PRIVATE_FAILURE")
			assert.NotContains(t, w.Body.String(), "[DONE]")
			assert.NotContains(t, w.Body.String(), "response.completed")
		}
	}
}

func TestResponsesErrorEventCannotCertifyCompletion(t *testing.T) {
	const wire = "event: error\ndata: " + `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"PRIVATE_FAILURE"}]}]}}` + "\n\n"
	for _, tc := range []struct {
		name           string
		native, stream bool
	}{
		{"native", true, true},
		{"converted", false, true},
		{"buffered", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = tc.stream
			handler := OaiResponsesToChatStreamHandler
			if tc.native {
				handler, info.RelayFormat = OaiResponsesStreamHandler, types.RelayFormatOpenAIResponses
			} else if !tc.stream {
				handler = OaiResponsesToChatBufferedStreamHandler
			}
			usage, err := handler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(wire))})
			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Nil(t, info.StreamOutcome().PartialUsage)
			assert.NotContains(t, w.Body.String(), "PRIVATE_FAILURE")
			assert.NotContains(t, w.Body.String(), "[DONE]")
			assert.NotContains(t, w.Body.String(), "response.completed")
		})
	}
}
