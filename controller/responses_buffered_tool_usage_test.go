package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayResponsesBufferedToolUsage(t *testing.T) {
	const added = `{"type":"response.output_item.added","output_index":1,"item":{"type":"custom_tool_call","namespace":"functions","name":"exec","id":"ct_1","call_id":"call_exec","status":"in_progress","input":""}}`
	const blank = `{"type":"response.output_text.delta","output_index":0,"item_id":"msg_cancel","delta":" \n\t\u200b"}`
	const usage = `,"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2394,"total_tokens":2404}`
	const completed = `{"type":"response.completed","response":{"status":"completed"` + usage + `}}`
	const continuation = `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"interrupted"}` + usage + `}}`
	const unmeasured = `{"type":"response.completed","response":{"status":"completed"}}`
	const failed = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"generation failed"}` + usage + `}}`
	// A complete input is still withheld until the upstream confirms the turn.
	fragments := []string{`return "<html><svg>`, strings.Repeat(`<path d='M0 1L1 4L3 6'/>`, 64), `</svg></html>";`}
	tool := []string{added}
	for _, part := range fragments {
		raw, err := common.Marshal(part)
		require.NoError(t, err)
		tool = append(tool, `{"type":"response.custom_tool_call_input.delta","output_index":1,"item_id":"ct_1","delta":`+string(raw)+`}`)
	}
	input, err := common.Marshal(strings.Join(fragments, ""))
	require.NoError(t, err)
	tool = append(tool, `{"type":"response.output_item.done","output_index":1,"item":{"type":"custom_tool_call","namespace":"functions","name":"exec","id":"ct_1","call_id":"call_exec","status":"completed","input":`+string(input)+`}}`)

	const heartbeat = ": keep-alive"
	const addedEvent = "event: response.output_item.added"
	const doneEvent = "event: response.output_item.done"
	const deltaEvent = "event: response.custom_tool_call_input.delta"
	for _, tc := range []struct {
		name, first, terminal, cancelOnFlush, failWrite string
		lite                                            bool
	}{
		{"cancel before any answer", "", "", heartbeat, "", true},
		{"cancel after text", cancelHostText, "", heartbeat, "", false},
		{"failure after whitespace", blank, failed, "", "", false},
		{"failure after text", cancelHostText, failed, "", "", true},
		{"cancel after tool added", "", completed, addedEvent, "", false},
		{"cancel before continuation can execute", "", continuation, addedEvent, "", true},
		{"reject input delta", "", completed, "", deltaEvent, true},
		{"cancel after tool added with text", cancelHostText, completed, addedEvent, "", true},
		{"cancel after executable item", "", completed, doneEvent, "", false},
		{"unmeasured cancel after input fragment", "", unmeasured, deltaEvent, "", false},
		{"unmeasured cancel after text and input fragment", cancelHostText, unmeasured, deltaEvent, "", true},
		{"unmeasured reject item done after text", cancelHostText, unmeasured, "", doneEvent, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pending := tc.terminal == ""
			upstreamFailure := tc.terminal == failed
			measured := tc.terminal == completed || tc.terminal == continuation || upstreamFailure
			db, user, token, sub := cancellationHostFixture(t, "responses")
			reserved := observeCancellationReservation(t, db, user, token, sub)
			modelName := "gpt-4o"
			if measured {
				modelName = "gpt-6.3-astra"
				ratios, cache, completion := ratio_setting.ModelRatio2JSONString(), ratio_setting.CacheRatio2JSONString(), ratio_setting.CompletionRatio2JSONString()
				t.Cleanup(func() {
					require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(ratios))
					require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(cache))
					require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(completion))
				})
				require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-6.3-astra":1}`))
				require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"gpt-6.3-astra":0.5}`))
				require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"gpt-6.3-astra":2}`))
			}
			preference := "wallet_only"
			catalog := `"tools":[` + liteExec + `],"input":[`
			if tc.lite {
				preference = "subscription_only"
				catalog = `"input":[{"type":"additional_tools","role":"developer","tools":[` + liteExec + `]},`
			}
			request := fmt.Sprintf(`{"model":%q,"stream":true,%s%s]}`, modelName, catalog, liteMessage)
			frames := []string{strings.Replace(cancelHostCreated, "gpt-4o", modelName, 1)}
			if tc.first != "" {
				frames = append(frames, tc.first)
			}
			frames = append(frames, tool...)
			body := "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
			if pending {
				// The scanner flushes this heartbeat only after processing every
				// preceding frame. Keep the upstream open to avoid racing EOF.
				body += ": barrier\n\n"
			} else {
				body += "data: " + tc.terminal + "\n\n"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, body)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			t.Cleanup(server.Close)
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, preference, "/v1/responses", "application/json", []byte(request), func(c *gin.Context, writer *lifecycleHostWriter) {
				common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
				if tc.lite {
					c.Request.Header.Set(liteHeader, "true")
				}
				writer.cancelOnFlush = tc.cancelOnFlush
				writer.failWriteNeedle = tc.failWrite
			})
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			require.Equal(t, tc.cancelOnFlush != "", w.cancelled.Load())
			require.Equal(t, tc.failWrite != "", w.failed.Load())
			wire := w.Body.String()
			assert.Contains(t, wire, "event: response.created")
			assert.Equal(t, tc.first == cancelHostText, strings.Contains(wire, "visible generated answer"))
			assert.Equal(t, upstreamFailure, strings.Contains(wire, "event: response.failed"))
			assert.NotContains(t, wire, "event: response.completed")
			if pending || upstreamFailure {
				assert.NotContains(t, wire, "custom_tool_call")
				assert.NotContains(t, wire, "call_exec")
			} else {
				assert.Equal(t, 1, strings.Count(wire, addedEvent))
			}
			deliveredCall := tc.cancelOnFlush == doneEvent
			assert.Equal(t, deliveredCall, strings.Contains(wire, doneEvent))
			if tc.cancelOnFlush == deltaEvent {
				assert.Equal(t, 1, strings.Count(wire, deltaEvent))
			}

			prompt, output, quota, receipt := 0, 0, 0, "refunded"
			if tc.first == cancelHostText || deliveredCall {
				receipt = "settled"
				if !measured {
					output = service.CountTextToken("visible generated answer", modelName)
					quota = 4 * output
				} else {
					// Six regular inputs, four half-price inputs and 2394 double-price outputs.
					prompt, output, quota = 10, 2394, 8+2394*2
				}
			}
			assertCancellationBalances(t, db, user, token, sub, preference, quota, receipt)
			reserved(preference)
			var failures, consumes []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeError).Find(&failures).Error)
			if pending || upstreamFailure {
				require.Len(t, failures, 1)
				assert.False(t, failures[0].IsRetry)
				if pending {
					assert.Equal(t, "downstream_cancelled", failures[0].Content)
				} else {
					assert.Contains(t, failures[0].Content, "status_code=502, upstream response was interrupted")
					assert.Equal(t, "upstream_error", gjson.Get(failures[0].Other, "admin_info.response_failure_source").Str)
				}
			}
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&consumes).Error)
			if quota == 0 {
				assert.Empty(t, consumes)
				return
			}
			require.Len(t, consumes, 1)
			assert.Equal(t, prompt, consumes[0].PromptTokens)
			assert.Equal(t, output, consumes[0].CompletionTokens)
			assert.Equal(t, quota, consumes[0].Quota)
			other := gjson.Parse(consumes[0].Other)
			assert.False(t, other.Get("tool_surcharges").Exists())
			if measured {
				assert.EqualValues(t, 4, other.Get("cache_tokens").Int())
			}
			if upstreamFailure {
				assert.True(t, other.Get("admin_info.partial_output").Bool())
				assert.Equal(t, "handler_stop", other.Get("stream_status.end_reason").Str)
			}
		})
	}
}
