package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesLiteDeliveryWithoutItemDone(t *testing.T) {
	const added = `{"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","namespace":"functions","name":"exec","id":"ct","call_id":"call_test_2","input":""}}`
	const first = `{"type":"response.custom_tool_call_input.delta","output_index":0,"delta":"text("}`
	const last = `{"type":"response.custom_tool_call_input.delta","item_id":"ct","delta":"1)"}`
	const inputDone = `{"type":"response.custom_tool_call_input.done","item_id":"ct","input":"text(1)"}`
	const itemDone = `{"type":"response.output_item.done","output_index":0,"item":` + liteCustom + `}`
	const parallel = `{"type":"response.output_item.done","output_index":1,"item":` + liteCall + `}`
	const trailing = `{"type":"response.output_text.delta","output_index":1,"item_id":"msg","delta":"Undelivered text after the tool"}`
	const progress = `{"type":"response.in_progress","response":{"status":"in_progress","output":[` + liteCustom + `]}}`
	const completed = `{"type":"response.completed","response":{"status":"completed"}}`
	for _, tc := range []struct {
		name, cancelAfter string
		events            []string
		delivered         bool
	}{
		{"partial input", `"delta":"text("`, []string{added, first, last}, false},
		{"last fragment", `"delta":"1)"`, []string{added, first, last}, true},
		{"only input done", `"input":"text(1)"`, []string{added, inputDone}, true},
		{"explicit item still pending", `"delta":"1)"`, []string{added, first, last, itemDone}, false},
		{"parallel item withheld", `"delta":"1)"`, []string{added, first, last, parallel}, true},
		{"text withheld after last fragment", `"delta":"1)"`, []string{added, first, last, trailing}, true},
		{"text withheld after item done", "response.output_item.done", []string{added, first, last, itemDone, trailing}, true},
		{"identity not delivered", `"delta":"1)"`, []string{strings.Replace(added, `"call_id":"call_test_2",`, "", 1), first, last, progress}, false},
		{"name not delivered", `"delta":"1)"`, []string{strings.Replace(added, `"name":"exec",`, "", 1), first, last, progress}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := &responsesCancelOnFlushWriter{ResponseRecorder: httptest.NewRecorder(), cancel: cancel, match: tc.cancelAfter}
			c, info := streamFrameFixture(t, w)
			c.Request = c.Request.WithContext(ctx)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr("{"+liteInput+"}", &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			body := "data: " + strings.Join(append(tc.events, completed), "\n\ndata: ") + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			require.Contains(t, w.Body.String(), tc.cancelAfter)
			assert.NotContains(t, w.Body.String(), "response.completed")
			assert.NotContains(t, w.Body.String(), "Undelivered text")
			assert.NotContains(t, w.Body.String(), "response.in_progress")
			assert.NotContains(t, w.Body.String(), "call_test_1")
			if tc.cancelAfter != "response.output_item.done" {
				assert.NotContains(t, w.Body.String(), "response.output_item.done")
			}
			if tc.delivered {
				assert.Equal(t, service.CountTextToken("text(1)", info.UpstreamModelName), usage.CompletionTokens)
			} else {
				assert.Zero(t, usage.TotalTokens)
			}
		})
	}
}

func TestResponsesLiteCustomUsageWithoutUpstreamTotals(t *testing.T) {
	const added = `{"type":"response.output_item.added","output_index":0,"item":{"type":"custom_tool_call","namespace":"functions","name":"exec","id":"ct","call_id":"call_test_2","input":""}}`
	const delta = `{"type":"response.custom_tool_call_input.delta","output_index":0,"delta":"text(1)"}`
	const inputDone = `{"type":"response.custom_tool_call_input.done","item_id":"ct","input":"text(1)"}`
	const done = `{"type":"response.output_item.done","item":` + liteCustom + `}`
	const terminal = `{"type":"response.completed","response":{"status":"completed","output":[` + liteCustom + `]}}`
	const noSnapshot = `{"type":"response.completed","response":{"status":"completed"}}`
	for _, tc := range []struct {
		name   string
		events []string
	}{
		{"index and ID refer to one output", []string{added, delta, inputDone, done, terminal}},
		{"completed input without deltas", []string{added, inputDone, noSnapshot}},
		{"unindexed added before indexed input", []string{
			strings.Replace(strings.Replace(added, `"output_index":0,`, "", 1), `"id":"ct",`, "", 1),
			delta, strings.Replace(done, `"item":`, `"output_index":0,"item":`, 1), terminal,
		}},
		{"sparse completion after indexed input", []string{
			strings.Replace(added, `"output_index":0`, `"output_index":1`, 1),
			strings.Replace(delta, `"output_index":0`, `"output_index":1`, 1),
			strings.Replace(done, `"id":"ct",`, "", 1), noSnapshot,
		}},
		{"completion via call ID after item ID", []string{
			strings.Replace(added, `"output_index":0,`, "", 1),
			strings.Replace(delta, `"output_index":0`, `"item_id":"ct"`, 1),
			strings.Replace(done, `"id":"ct",`, "", 1), noSnapshot,
		}},
		{"completion connects separate ID and index", []string{
			strings.Replace(added, `"output_index":0,`, "", 1),
			delta, strings.Replace(done, `"item":`, `"output_index":0,"item":`, 1), terminal,
		}},
		{"input done first connects ID and index", []string{
			strings.Replace(added, `"output_index":0,`, "", 1),
			delta, strings.Replace(inputDone, `"item_id":`, `"output_index":0,"item_id":`, 1),
			done, terminal,
		}},
		{"index only appears on delta", []string{
			strings.Replace(strings.Replace(added, `"output_index":0,`, "", 1), `"id":"ct",`, "", 1),
			delta, strings.Replace(done, `"id":"ct",`, "", 1), noSnapshot,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := streamFrameFixture(t, httptest.NewRecorder())
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr("{"+liteInput+"}", &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			body := "data: " + strings.Join(tc.events, "\n\ndata: ") + "\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, info.GetEstimatePromptTokens(), usage.PromptTokens)
			assert.Equal(t, service.CountTextToken("text(1)", info.UpstreamModelName), usage.CompletionTokens)
		})
	}
}

func TestResponsesLiteEstimatedUsageAfterDeliveredCall(t *testing.T) {
	operation_setting.SetToolPriceForTest("echo_word", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("echo_word") })
	w := &rejectingStreamWriter{ResponseRecorder: httptest.NewRecorder(), reject: "response.completed"}
	c, info := streamFrameFixture(t, w)
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr("{"+liteInput+"}", &req))
	info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
	// Only the second delta links the first fragment to the opened item.
	frames := []string{
		`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc","call_id":"call_test_1","name":"echo_word","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"word\":"}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc","delta":"\"lemon\"}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":` + liteCall + `}`,
		`{"type":"response.completed","response":{"status":"completed","output":[` + liteCall + `]}}`,
	}
	body := "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
	usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, err)
	require.NotNil(t, usage)
	require.True(t, c.GetBool("relay_stream_write_failed"))
	assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.output_item.done"))
	assert.NotContains(t, w.Body.String(), "response.completed")
	require.NotNil(t, info.ResponsesUsageInfo)
	require.Contains(t, info.BuiltInTools, "echo_word")
	assert.Equal(t, 1, info.BuiltInTools["echo_word"].CallCount)
	assert.Equal(t, service.CountTextToken(`{"word":"lemon"}`, info.UpstreamModelName), usage.CompletionTokens)
}

func TestResponsesUsageWithSparseEvents(t *testing.T) {
	const first = `{"type":"tool_search_call","execution":"client","call_id":"call_1","arguments":{"query":"lemon"}}`
	const second = `{"type":"tool_search_call","execution":"client","call_id":"call_2","arguments":{"query":"pear"}}`
	const frames = `data: {"type":"response.output_item.done","item":` + first + "}\n\n" +
		`data: {"type":"response.output_item.done","item":` + second + "}\n\n"
	for _, tc := range []struct{ name, output string }{
		{"no snapshot", ""},
		{"repeated snapshot", `,"output":[` + first + `,` + second + `]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"tools":[`+liteSearch+`],"parallel_tool_calls":true}`, &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			body := frames + `data: {"type":"response.completed","response":{"status":"completed"` + tc.output + "}}\n\n"
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, 2, strings.Count(w.Body.String(), "event: response.output_item.done"))
			assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.completed"))
			assert.Equal(t, service.CountTextToken(`{"query":"lemon"}{"query":"pear"}`, info.UpstreamModelName), usage.CompletionTokens)
		})
	}
}

func TestResponsesLiteSearchUsesDeclaredPriceOnce(t *testing.T) {
	const search = `{"type":"web_search_call","id":"ws","status":"completed"}`
	const file = `{"type":"file_search_call","id":"fs","status":"completed"}`
	const output = `{"status":"completed","output":[` + search + `,` + file + `]}`
	const terminal = "data: " + `{"type":"response.completed","response":` + output + `}` + "\n\n"
	const done = "data: " + `{"type":"response.output_item.done","output_index":0,"item":` + search + `}` + "\n\n"
	for _, tc := range []struct {
		name, body string
		stream     bool
	}{
		{"json", output, false},
		{"snapshot", terminal, true},
		{"item and snapshot", done + terminal, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := streamFrameFixture(t, httptest.NewRecorder())
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"web_search"},{"type":"file_search","vector_store_ids":["vs"]}]}]}`, &req))
			info.Request, info.RelayFormat, info.RelayMode, info.IsStream = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses, tc.stream
			handler := OaiResponsesHandler
			if tc.stream {
				handler = OaiResponsesStreamHandler
			}
			_, err := handler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body))})
			require.Nil(t, err)
			require.NotNil(t, info.ResponsesUsageInfo)
			assert.NotContains(t, info.BuiltInTools, dto.BuildInToolWebSearchPreview)
			for _, key := range []string{dto.BuildInToolWebSearch, dto.BuildInToolFileSearch} {
				require.Contains(t, info.BuiltInTools, key)
				assert.Equal(t, 1, info.BuiltInTools[key].CallCount)
			}
		})
	}
}

func TestResponsesLiteSearchBeforeGenerationFailure(t *testing.T) {
	for _, kind := range []string{dto.BuildInToolWebSearch, dto.BuildInToolFileSearch} {
		t.Run(kind, func(t *testing.T) {
			c, info := streamFrameFixture(t, httptest.NewRecorder())
			var req dto.OpenAIResponsesRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"web_search"},{"type":"file_search","vector_store_ids":["vs"]}]}]}`, &req))
			info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
			const snapshot = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"generation failed after search"},"output":[{"id":"ws","type":"web_search_call","status":"completed"},{"id":"invalid","type":"web_search_call","status":"failed"}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`
			failed := strings.ReplaceAll(snapshot, "web_search_call", kind+"_call")
			usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: " + failed + "\n\n"))})
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, 12, usage.TotalTokens)
			assert.Equal(t, "stream_error", info.StreamOutcome().ResponseFailure)
			require.Contains(t, info.BuiltInTools, kind)
			assert.Equal(t, 1, info.BuiltInTools[kind].CallCount)
		})
	}
}

func TestResponsesEstimateOnlyDeliveredParallelTools(t *testing.T) {
	w := &rejectingStreamWriter{ResponseRecorder: httptest.NewRecorder(), reject: "call_second"}
	c, info := streamFrameFixture(t, w)
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr("{"+liteInput+"}", &req))
	info.Request, info.RelayFormat, info.RelayMode = &req, types.RelayFormatOpenAIResponses, relayconstant.RelayModeResponses
	second := strings.NewReplacer(`"ct"`, `"ct2"`, "call_test_2", "call_second", "text(1)", "text('withheld')").Replace(liteCustom)
	frames := []string{
		`{"type":"response.output_item.done","output_index":0,"item":` + liteCustom + `}`,
		`{"type":"response.output_item.done","output_index":1,"item":` + second + `}`,
		`{"type":"response.completed","response":{"status":"completed","output":[` + liteCustom + `,` + second + `]}}`,
	}
	body := "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
	usage, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, err)
	require.NotNil(t, usage)
	require.True(t, c.GetBool("relay_stream_write_failed"))
	assert.Contains(t, w.Body.String(), "call_test_2")
	assert.NotContains(t, w.Body.String(), "call_second")
	assert.Equal(t, service.CountTextToken("text(1)", info.UpstreamModelName), usage.CompletionTokens)
}
