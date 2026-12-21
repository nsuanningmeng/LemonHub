package controller

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayResponsesFailureSource(t *testing.T) {
	const stream = `{"model":"gpt-4o","stream":true,"input":` + liteFunctionInput + `}`
	const plain = `{"model":"gpt-4o","stream":true,"input":"Hello"}`
	const nonstream = `{"model":"gpt-4o","input":` + liteFunctionInput + `}`
	const done = `{"type":"response.output_item.done","output_index":0,"item":` + liteFunctionCall + `}`
	const empty = `{"type":"response.completed","response":{"status":"completed","output":[]}}`
	const complete = `{"type":"response.completed","response":{"status":"completed","output":[` + liteFunctionCall + `]}}`
	undeclared := strings.Replace(done, "echo_word", "other_word", 1)
	for _, tc := range []struct {
		name, request, reason, source string
		frames                        []string
		partial                       bool
	}{
		{"malformed SSE with tools", stream, "invalid_tool", "sse_parse", []string{`{"type":`}, false},
		{"malformed SSE without tools", plain, "abnormal_end", "sse_parse", []string{`{"type":`}, false},
		{"empty completion", stream, "empty", "empty_response", []string{empty}, false},
		{"undeclared function", stream, "invalid_tool", "tool_choice", []string{undeclared}, false},
		{"duplicate item", stream, "invalid_tool", "tool_lifecycle", []string{done, done}, false},
		{"partial settlement", stream, "invalid_tool", "tool_choice", []string{cancelHostText, undeclared}, true},
		{"JSON invalid arguments", nonstream, "invalid_tool", "tool_arguments", []string{
			`{"status":"completed","output":[` + strings.Replace(liteFunctionCall, `\"word\"`, `\"other\"`, 1) + `]}`,
		}, false},
		{"success", stream, "", "", []string{done, complete}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "responses")
			reply := tc.frames[0]
			streaming := gjson.Get(tc.request, "stream").Bool()
			if streaming {
				reply = "data: " + cancelHostCreated + "\n\ndata: " + strings.Join(tc.frames, "\n\ndata: ") + "\n\n"
			}
			upstream := liteUpstream(t, liteTurn{tc.request, "", http.StatusOK, reply})
			ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
			_, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(tc.request), nil)
			waitCancellationHostWork(t)
			assert.NotContains(t, w.Body.String(), "response_failure_source")
			if !streaming {
				assert.Equal(t, http.StatusBadGateway, w.Code)
			} else if tc.reason != "" {
				assert.Equal(t, 1, strings.Count(w.Body.String(), "event: response.failed"))
				assert.Contains(t, w.Body.String(), "upstream_stream_interrupted")
				assert.NotContains(t, w.Body.String(), "event: response.completed")
			}
			kind := model.LogTypeError
			if tc.partial || tc.reason == "" {
				kind = model.LogTypeConsume
			}
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", kind).Find(&logs).Error)
			require.Len(t, logs, 1)
			other := gjson.Parse(logs[0].Other)
			assert.False(t, other.Get("response_failure_source").Exists())
			assert.Equal(t, tc.reason, other.Get("admin_info.response_failure").Str)
			assert.Equal(t, tc.partial, other.Get("admin_info.partial_output").Bool())
			source := other.Get("admin_info.response_failure_source")
			assert.Equal(t, tc.source != "", source.Exists())
			assert.Equal(t, tc.source, source.Str)
		})
	}
}
