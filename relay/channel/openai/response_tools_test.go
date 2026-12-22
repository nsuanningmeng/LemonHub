package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func responsesToolMessage(t *testing.T, text string) string {
	t.Helper()
	content, err := common.Marshal(text)
	require.NoError(t, err)
	return `{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":` + string(content) + `}]}`
}

func TestResponsesToolCompatibilityOutput(t *testing.T) {
	for _, tc := range []struct {
		name, status, extra string
		convert             bool
	}{
		{"complete", "completed", "", true},
		{"incomplete", "incomplete", "", false},
		{"mixed", "completed", `,{"type":"message","content":[{"type":"output_text","text":"example"}]}`, false},
		{"native", "completed", `,{"type":"function_call","call_id":"call_actual","name":"weather","arguments":"{}"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.UpstreamModelName = "test-model"
			info.IsStream = false
			info.IsModelMapped, info.OriginModelName = true, "public"
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Prompt: true, OriginalInstructions: []byte(`"original"`)}
			body := `{"model":"hidden","instructions":"gateway prompt","vendor":321,"status":"` + tc.status + `","output":[` + responsesToolMessage(t, weatherCallText) + tc.extra + `]}`
			usage, apiErr := OaiResponsesHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			got := gjson.Parse(w.Body.String())
			assert.Equal(t, "public", got.Get("model").Str)
			assert.Equal(t, "original", got.Get("instructions").Str)
			assert.EqualValues(t, 321, got.Get("vendor").Int())
			if tc.convert {
				assert.Equal(t, "function_call", got.Get("output.0.type").Str)
				assert.Equal(t, "weather", got.Get("output.0.name").Str)
				assert.True(t, strings.HasPrefix(got.Get("output.0.call_id").Str, toolcompat.EmulatedCallIDPrefix))
				assert.JSONEq(t, `{"city":"Paris"}`, got.Get("output.0.arguments").Str)
				assert.Equal(t, service.CountTextToken(weatherCallText, info.UpstreamModelName), usage.CompletionTokens)
			} else {
				assert.Equal(t, weatherCallText, got.Get("output.0.content.0.text").Str)
			}
		})
	}
}

func TestResponsesToolCompatibilityEvents(t *testing.T) {
	operation_setting.SetToolPriceForTest("weather", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("weather") })
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.UpstreamModelName = "test-model"
	info.IsModelMapped, info.OriginModelName = true, "public"
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Prompt: true, Parallel: true}
	const text = `<tool_calls>[{"name":"weather","arguments":{"city":"Paris"}},{"name":"weather","arguments":{"city":"Lyon"}}]</tool_calls>`
	rest, err := common.Marshal(text[3:])
	require.NoError(t, err)
	message := responsesToolMessage(t, text)
	reasoning := `{"type":"reasoning","id":"rs_1","encrypted_content":"keep","summary":[]}`
	frames := []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"r","model":"hidden","instructions":"gateway prompt"}}`,
		`{"type":"response.output_item.done","sequence_number":1,"output_index":0,"item":` + reasoning + `}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_1","type":"message","content":[]}}`,
		`{"type":"response.content_part.added","output_index":1,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","output_index":1,"delta":"<to"}`,
		`{"type":"response.output_text.delta","output_index":1,"delta":` + string(rest) + `}`,
		`{"type":"response.output_item.done","output_index":1,"item":` + message + `}`,
		`{"type":"response.completed","sequence_number":7,"response":{"id":"r","model":"hidden","instructions":"gateway prompt","status":"completed","usage":{"input_tokens":4,"output_tokens":0,"total_tokens":4},"output":[` + reasoning + `,` + message + `]}}`,
	}
	body := "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
	usage, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	assert.Equal(t, 4, usage.TotalTokens)
	assert.Zero(t, usage.CompletionTokens)
	require.NotNil(t, info.ResponsesUsageInfo)
	require.NotNil(t, info.ResponsesUsageInfo.BuiltInTools["weather"])
	assert.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools["weather"].CallCount)
	wire := w.Body.String()
	assert.NotContains(t, wire, "gateway prompt")
	assert.NotContains(t, wire, "hidden")
	assert.NotContains(t, wire, "msg_1")
	assert.NotContains(t, wire, "output_text")
	var events []gjson.Result
	for _, line := range strings.Split(wire, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			evt := gjson.Parse(data)
			assert.EqualValues(t, len(events), evt.Get("sequence_number").Int())
			events = append(events, evt)
		}
	}
	require.Len(t, events, 11)
	last := events[10]
	assert.Equal(t, "response.completed", last.Get("type").Str)
	assert.Equal(t, "keep", last.Get("response.output.0.encrypted_content").Str)
	items := last.Get("response.output").Array()
	require.Len(t, items, 3)
	for i, item := range items[1:] {
		added, delta, done, completed := events[2+i*4], events[3+i*4], events[4+i*4], events[5+i*4]
		assert.Equal(t, "response.output_item.added", added.Get("type").Str)
		assert.EqualValues(t, i+1, added.Get("output_index").Int())
		assert.Equal(t, item.Get("call_id").Str, added.Get("item.call_id").Str)
		assert.Equal(t, item.Get("id").Str, delta.Get("item_id").Str)
		assert.Equal(t, "response.function_call_arguments.delta", delta.Get("type").Str)
		assert.Equal(t, "response.function_call_arguments.done", done.Get("type").Str)
		assert.Equal(t, item.Get("arguments").Str, delta.Get("delta").Str)
		assert.Equal(t, item.Get("arguments").Str, done.Get("arguments").Str)
		assert.JSONEq(t, item.Raw, completed.Get("item").Raw)
	}
	assert.NotEqual(t, items[1].Get("call_id").Str, items[2].Get("call_id").Str)
}

func TestResponsesToolCompatibilityChatConversion(t *testing.T) {
	for _, mode := range []string{"json", "stream", "buffered"} {
		t.Run(mode, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.UpstreamModelName = "test-model"
			info.IsStream = mode == "stream"
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Required: true}
			body := `{"status":"completed","output":[` + responsesToolMessage(t, weatherCallText) + `]}`
			handler := OaiResponsesToChatHandler
			if mode != "json" {
				handler = OaiResponsesToChatStreamHandler
				if mode == "buffered" {
					handler = OaiResponsesToChatBufferedStreamHandler
				}
				encoded, err := common.Marshal(weatherCallText)
				require.NoError(t, err)
				body = `data: {"type":"response.output_text.delta","delta":` + string(encoded) + `}` + "\n\n" + `data: {"type":"response.completed","response":` + body + `}` + "\n\n"
			}
			usage, apiErr := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			assert.Equal(t, service.CountTextToken(weatherCallText, info.UpstreamModelName), usage.CompletionTokens)
			got := w.Body.String()
			assert.Equal(t, 1, strings.Count(got, `"name":"weather"`), got)
			assert.Contains(t, got, `"finish_reason":"tool_calls"`)
			assert.NotContains(t, got, `u003ctool_calls`)
			assert.Equal(t, 1, strings.Count(got, "Paris"))
		})
	}
}

func TestResponsesToolCompatibilityAutoStreamsPlainAnswer(t *testing.T) {
	w := &frameNotifyWriter{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{}, 1)}
	c, info := streamFrameFixture(t, w)
	info.UpstreamModelName = "test-model"
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	reader, writer := io.Pipe()
	defer writer.Close()
	done := make(chan *types.NewAPIError, 1)
	go func() {
		_, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: reader})
		done <- apiErr
	}()
	_, err := io.WriteString(writer, `data: {"type":"response.output_text.delta","delta":"plain answer"}`+"\n\n")
	require.NoError(t, err)
	select {
	case <-w.flushed:
	case <-time.After(3 * time.Second):
		t.Error("ordinary output must not wait for completion")
	}
	_, err = io.WriteString(writer, `data: {"type":"response.completed","response":{"status":"completed"}}`+"\n\n")
	require.NoError(t, err)
	require.Nil(t, <-done)
	assert.Equal(t, 1, strings.Count(w.Body.String(), "plain answer"))
}

func TestResponsesToolCompatibilityOnlyPromotesConsistentCompletion(t *testing.T) {
	encoded, err := common.Marshal(weatherCallText)
	require.NoError(t, err)
	first := `data: {"type":"response.output_text.delta","delta":` + string(encoded) + `}` + "\n\n"
	message := responsesToolMessage(t, weatherCallText)
	for _, tc := range []struct {
		name, terminal       string
		required, invalidate bool
	}{
		{"incomplete", `{"type":"response.incomplete","response":{"status":"incomplete","output":[` + message + `]}}`, true, false},
		{"filtered", `{"type":"response.completed","response":{"status":"completed","incomplete_details":{"reason":"content_filter"},"output":[` + message + `]}}`, true, false},
		{"refusal", `{"type":"response.done","response":{"output":[{"type":"message","content":[{"type":"refusal","refusal":"denied"}]}]}}`, true, false},
		{"conflict", `{"type":"response.completed","response":{"output":[` + responsesToolMessage(t, "") + `]}}`, false, false},
		{"mixed alias", `{"type":"response.completed","response":{"output_text":"ordinary answer","output":[` + message + `]}}`, false, false},
		{"nested rejection", `{"type":"response.failed","response":{"status":"failed","instructions":"gateway prompt","error":{"message":"tools are not supported"}}}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.UpstreamModelName = "test-model"
			invalidated := false
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Required: tc.required, Prompt: true, OnFailure: func() { invalidated = true }}
			body := first + "data: " + tc.terminal + "\n\n"
			_, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			assert.Equal(t, tc.invalidate, invalidated)
			assert.NotContains(t, w.Body.String(), "function_call")
			assert.NotContains(t, w.Body.String(), "gateway prompt")
			assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.output_text.delta"))
			assert.Contains(t, w.Body.String(), "event: "+gjson.Get(tc.terminal, "type").Str)
		})
	}
}

func TestResponsesToolCompatibilityNativeOnly(t *testing.T) {
	encoded, err := common.Marshal(weatherCallText)
	require.NoError(t, err)
	const call = `{"type":"function_call","call_id":"fc_1","name":"weather","arguments":"{}"}`
	for _, tc := range []struct {
		name, output     string
		required, reject bool
	}{
		{"auto text", responsesToolMessage(t, weatherCallText), false, false},
		{"required text", responsesToolMessage(t, weatherCallText), true, true},
		{"valid native", call, true, false},
		{"unexpected native", strings.Replace(call, "weather", "other", 1), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.UpstreamModelName = "test-model"
			invalidated := false
			info.ToolCompatibility = &toolcompat.Policy{NativeOnly: true, Allowed: map[string]bool{"weather": true}, Required: tc.required, OnFailure: func() { invalidated = true }}
			body := `data: {"type":"response.completed","response":{"status":"completed","output":[` + tc.output + `]}}` + "\n\n"
			text := gjson.Get(tc.output, "type").Str == "message"
			if text {
				body = `data: {"type":"response.output_text.delta","delta":` + string(encoded) + `}` + "\n\n" + body
			}
			_, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			assert.Equal(t, tc.reject, invalidated)
			if tc.reject {
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.Zero(t, w.Body.Len())
				return
			}
			require.Nil(t, apiErr)
			if text {
				assert.Contains(t, w.Body.String(), "event: response.output_text.delta")
				assert.NotContains(t, w.Body.String(), "function_call")
			} else {
				assert.Contains(t, w.Body.String(), `"call_id":"fc_1"`)
			}
		})
	}
}

func TestResponsesToolCompatibilityFailedSnapshotKeepsUsage(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.UpstreamModelName = "test-model"
	info.WebSearchBillingKey = "deepseek_search"
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Required: true}
	body := `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"limit"},"output":[{"type":"web_search_call","id":"s_1","status":"completed"},{"type":"function_call","name":"other","arguments":"{}"}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}` + "\n\n"
	usage, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 5, usage.TotalTokens)
	assert.True(t, info.StreamOutcome().UpstreamFailed)
	assert.Equal(t, http.StatusTooManyRequests, info.StreamOutcome().UpstreamFailureStatus)
	assert.Contains(t, w.Body.String(), "event: response.failed")
	assert.NotContains(t, w.Body.String(), "function_call")
	require.NotNil(t, info.ResponsesUsageInfo)
	require.NotNil(t, info.BuiltInTools["deepseek_search"])
	assert.Equal(t, 1, info.BuiltInTools["deepseek_search"].CallCount)
}

func TestResponsesToolCompatibilityRejectsInvalidStream(t *testing.T) {
	encoded, err := common.Marshal(weatherCallText)
	require.NoError(t, err)
	const stop = `{"type":"response.completed","response":{"status":"completed"}}`
	const text = `{"type":"response.output_text.delta","delta":"ordinary answer"}`
	for _, tc := range []struct {
		name                  string
		frames                []string
		invalidate, skipRetry bool
	}{
		{"missing terminal", []string{`{"type":"response.output_text.delta","delta":` + string(encoded) + `}`, "[DONE]"}, false, false},
		{"required", []string{text, stop}, true, true},
		{"unexpected native", []string{`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_wrong","name":"other"}}`}, true, true},
		{"incomplete snapshot", []string{`{"type":"response.incomplete","response":{"status":"incomplete","output":[{"type":"function_call","name":"other","arguments":"{}"}]}}`}, true, true},
		{"unnamed on cancellation", []string{`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_0"}}`, `{"type":"response.cancelled"}`}, false, false},
		{"delayed native name", []string{`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_0"}}`, `{"type":"response.function_call_arguments.done","item_id":"fc_0","name":"other","arguments":"{}"}`}, true, true},
		{"malformed", []string{text, `{"type":"response.completed"`}, false, false},
		{"oversized candidate", []string{`{"type":"response.output_text.delta","delta":` + string(encoded) + `}`, `{"type":"response.output_text.delta","delta":"` + strings.Repeat(" ", 1<<20) + `"}`, stop}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.UpstreamModelName = "test-model"
			invalidated := false
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, Required: true, OnFailure: func() { invalidated = true }}
			body := "data: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\n"
			_, apiErr := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, tc.skipRetry, types.IsSkipRetryError(apiErr))
			assert.Equal(t, tc.invalidate, invalidated)
			assert.Zero(t, w.Body.Len())
		})
	}
}

func TestResponsesToolCompatibilityRequiresNativeChoice(t *testing.T) {
	const call = `{"type":"function_call","name":"weather","call_id":"call_1","arguments":"{}"}`
	for _, tc := range []struct {
		name, fields, output string
		allowed              map[string]bool
	}{
		{"none", `"status":"completed",`, call, map[string]bool{}},
		{"named", `"status":"completed",`, call, map[string]bool{"other": true}},
		{"single", `"status":"completed",`, call + "," + strings.Replace(call, "call_1", "call_2", 1), map[string]bool{"weather": true}},
		{"missing status", "", call, map[string]bool{}},
		{"incomplete", `"status":"incomplete",`, call, map[string]bool{"other": true}},
		{"filtered", `"status":"completed","incomplete_details":{"reason":"content_filter"},`, call, map[string]bool{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = false
			info.UpstreamModelName = "test-model"
			invalidated := false
			info.ToolCompatibility = &toolcompat.Policy{Allowed: tc.allowed, OnFailure: func() { invalidated = true }}
			body := `{` + tc.fields + `"output":[` + tc.output + `]}`
			_, apiErr := OaiResponsesHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.True(t, invalidated)
			assert.Zero(t, w.Body.Len())
		})
	}
}

func TestResponsesToolCompatibilityRejectsAmbiguousWireData(t *testing.T) {
	message := responsesToolMessage(t, weatherCallText)
	output := `"output":[` + message + `]`
	valid := `{"status":"completed",` + output + `}`
	many := `[` + strings.Repeat(`{},`, 128) + `{}]`
	for _, tc := range []struct {
		name, raw         string
		stream, oversized bool
	}{
		{"status", `{"status":"incomplete","status":"completed",` + output + `}`, false, false},
		{"text", strings.Replace(valid, `"text":`, `"Text":"example","text":`, 1), false, false},
		{"refusal", strings.Replace(valid, `"type":"output_text"`, `"type":"refusal","type":"output_text"`, 1), false, false},
		{"native name", `{"status":"completed","output":[{"type":"function_call","name":"other","NAME":"weather"}]}`, false, false},
		{"delta", `{"type":"response.output_text.delta","delta":"example","delta":"<tool_calls>"}`, true, false},
		{"terminal", `{"type":"response.failed","type":"response.completed","response":` + valid + `}`, true, false},
		{"error", `{"type":"response.completed","ERROR":{"message":"failed"},"error":null,"response":` + valid + `}`, true, false},
		{"tools", `{"status":"completed","tools":[` + strings.Repeat(`{},`, 1024) + `{}],` + output + `}`, false, true},
		{"annotations", strings.Replace(valid, `"text":`, `"annotations":`+many+`,"text":`, 1), false, true},
		{"part", `{"type":"response.content_part.done","part":{"type":"output_text","annotations":` + many + `}}`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = tc.stream
			info.UpstreamModelName = "test-model"
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
			handler := OaiResponsesHandler
			if tc.stream {
				handler = OaiResponsesStreamHandler
				tc.raw = "data: " + tc.raw + "\n\n"
			}
			_, apiErr := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.raw))})
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, tc.oversized, types.IsSkipRetryError(apiErr))
			assert.Zero(t, w.Body.Len())
		})
	}
}

func TestResponsesFunctionPolicyRejectsOtherClientTools(t *testing.T) {
	const custom = `{"type":"custom_tool_call","call_id":"bogus-id","name":"weather","input":"unexpected"}`
	for _, tc := range []struct {
		name, body string
		stream     bool
	}{
		{"snapshot", `{"status":"completed","output":[` + custom + `]}`, false},
		{"item", `{"type":"response.output_item.added","item":` + custom + `}`, true},
		{"fragment", `{"type":"response.custom_tool_call_input.delta","delta":"unexpected"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = tc.stream
			info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, NativeOnly: true}
			handle := OaiResponsesHandler
			body := tc.body
			if tc.stream {
				handle = OaiResponsesStreamHandler
				body = "data: " + body + "\n\n"
			}
			_, err := handle(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.NotNil(t, err)
			assert.True(t, types.IsSkipRetryError(err))
			assert.Empty(t, w.Body.String())
		})
	}
}

func TestResponsesToolCompatibilityFailedSnapshotDropsCompletedCall(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}}
	body := `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"limit"},"output":[{"type":"function_call","status":"completed","name":"weather","call_id":"unsafe","arguments":"{}"}],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}` + "\n\n"
	usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, err)
	assert.Nil(t, usage)
	assert.Contains(t, w.Body.String(), "event: response.failed")
	assert.NotContains(t, w.Body.String(), "unsafe")
}

func TestResponsesNativeToolMalformedUsageIsTerminal(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.IsStream = false
	info.ToolCompatibility = &toolcompat.Policy{Allowed: map[string]bool{"weather": true}, NativeOnly: true}
	const body = `{"status":"completed","output":[{"type":"function_call","id":"fc_native","call_id":"native","name":"weather","arguments":"{}"}],"usage":{"output_tokens":"bad"}}`
	usage, err := OaiResponsesHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, err)
	assert.Equal(t, http.StatusBadGateway, err.StatusCode)
	assert.Equal(t, "invalid_tool", info.StreamOutcome().ResponseFailure)
	assert.Nil(t, usage)
	assert.Empty(t, w.Body.String())
}

func TestChatViaResponsesCustomChoiceAndInput(t *testing.T) {
	const selection = `{"tools":[{"type":"custom","name":"patch"},{"type":"function","name":"other"}],"tool_choice":{"type":"custom","name":"patch"}}`
	const call = `{"type":"custom_tool_call","status":"completed","id":"ct","call_id":"call_patch","name":"patch","input":"line 1\nline 2"}`
	for _, mode := range []string{"json", "stream", "buffered", "outside choice", "conflicting input", "function only"} {
		t.Run(mode, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.ResponseDeclarations = toolcompat.ResponsesWireTools([]byte(selection))
			info.IsStream = mode == "stream" || mode == "conflicting input"
			body := `{"status":"completed","output":[` + call + `]}`
			handler := OaiResponsesToChatHandler
			if mode == "function only" {
				info.ResponseDeclarations = nil
				info.Request = &dto.GeneralOpenAIRequest{Tools: []dto.ToolCallRequest{{Type: "function", Function: dto.FunctionRequest{Name: "patch"}}}}
			} else if mode == "outside choice" {
				body = strings.Replace(body, `"name":"patch"`, `"name":"other"`, 1)
			} else if info.IsStream || mode == "buffered" {
				handler = OaiResponsesToChatStreamHandler
				if mode == "buffered" {
					handler = OaiResponsesToChatBufferedStreamHandler
				}
				frames := []string{
					`{"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","id":"ct","call_id":"call_patch","name":"patch","input":""}}`,
					`{"type":"response.custom_tool_call_input.delta","output_index":0,"item_id":"ct","delta":"line 1\nline 2"}`,
					`{"type":"response.output_item.done","output_index":0,"item":` + call + `}`,
					`{"type":"response.completed","response":` + body + `}`,
				}
				if mode == "conflicting input" {
					frames[1] = strings.Replace(frames[1], "line 2", "conflict", 1)
				}
				body = "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
			}
			usage, apiErr := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			if mode == "outside choice" || mode == "conflicting input" || mode == "function only" {
				require.NotNil(t, apiErr)
				assert.Nil(t, usage)
				assert.NotContains(t, w.Body.String(), "call_patch")
				assert.NotContains(t, w.Body.String(), "[DONE]")
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, service.CountTextToken("line 1\nline 2", "test-model"), usage.CompletionTokens)
			got := w.Body.String()
			assert.Equal(t, 1, strings.Count(got, `"input":"line 1\nline 2"`), got)
			assert.Equal(t, 1, strings.Count(got, `"name":"patch"`), got)
			assert.Contains(t, got, `"type":"custom"`)
			assert.NotContains(t, got, `"function":`)
			assert.Contains(t, got, `"finish_reason":"tool_calls"`)
		})
	}
}
