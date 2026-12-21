package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayResponsesNamespaceRoundTrip(t *testing.T) {
	operation_setting.SetToolPriceForTest("echo_word", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("echo_word") })
	oldCache := ratio_setting.CacheRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(oldCache)) })
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"gpt-4o":0.5}`))

	for _, tc := range []struct {
		name, namespace string
		lite, stream    bool
	}{
		{"lite json", "functions", true, false},
		{"lite stream", "functions", true, true},
		{"standard json", "functions", false, false},
		{"standard stream", "functions", false, true},
		{"explicit fixture", "fixture", true, true},
		{"unqualified", "", true, true},
	} {
		for _, kind := range []string{"function", "custom"} {
			t.Run(tc.name+"/"+kind, func(t *testing.T) {
				db, user, token, sub := cancellationHostFixture(t, "responses")
				decl, call, output := liteFunction, liteFunctionCall, liteFunctionOutput
				field, event := "arguments", "response.function_call_arguments"
				if kind == "custom" {
					decl = `{"type":"custom","name":"echo_word","description":"Echo a word.","format":{"type":"text"}}`
					call = `{"type":"custom_tool_call","id":"ct_1","call_id":"call_test_1","name":"echo_word","status":"completed","input":"lemon"}`
					output = `{"type":"custom_tool_call_output","call_id":"call_test_1","output":"lemon"}`
					field, event = "input", "response.custom_tool_call_input"
				}
				if tc.namespace != "" {
					decl = fmt.Sprintf(`{"type":"namespace","name":%q,"description":"Text operations","tools":[%s]}`, tc.namespace, decl)
				}
				// The simulated provider elides only the default functions namespace.
				if tc.namespace == "fixture" {
					call = strings.Replace(call, `"name":`, `"namespace":"fixture","name":`, 1)
				}
				message := strings.Replace(liteMessage, `"role":`, `"id":"msg_`+uuid.NewString()+`","role":`, 1)
				header, top, additional := "", `"tools":[`+decl+`],`, ""
				if tc.lite {
					header, top = "true", ""
					additional = `{"type":"additional_tools","role":"developer","id":"at_` + uuid.NewString() + `","tools":[` + decl + `]},`
				}
				prefix := fmt.Sprintf(`{"model":"gpt-4o","stream":%t,"store":false,"tool_choice":"auto","parallel_tool_calls":false,"reasoning":{"effort":"low"},"text":{"verbosity":"low"},%s"input":[%s%s`, tc.stream, top, additional, message)
				request := prefix + `]}`

				var ch model.Channel
				for turn, item := range []string{call, liteAnswer} {
					response := fmt.Sprintf(`{"id":"resp_%d","model":"gpt-4o","status":"completed","output":[%s],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2,"total_tokens":12}}`, turn, item)
					reply := response
					if tc.stream {
						frames := []string{fmt.Sprintf(`{"type":"response.created","response":{"id":"resp_%d","status":"in_progress"}}`, turn)}
						if turn == 0 {
							payload := gjson.Get(call, field)
							added := strings.NewReplacer(payload.Raw, `""`, `"completed"`, `"in_progress"`).Replace(call)
							ref := fmt.Sprintf(`"output_index":0,"item_id":%q`, gjson.Get(call, "id").Str)
							frames = append(frames,
								`{"type":"response.output_item.added","output_index":0,"item":`+added+`}`,
								fmt.Sprintf(`{"type":"%s.delta",%s,"delta":%q}`, event, ref, payload.Str[:2]),
								fmt.Sprintf(`{"type":"%s.delta",%s,"delta":%q}`, event, ref, payload.Str[2:]),
								fmt.Sprintf(`{"type":"%s.done",%s,"%s":%s}`, event, ref, field, payload.Raw),
							)
						}
						frames = append(frames, `{"type":"response.output_item.done","output_index":0,"item":`+item+`}`, `{"type":"response.completed","response":`+response+`}`)
						reply = "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
					}
					// Compare every outbound request, including the actual returned
					// call as resubmitted by the client and its matching result.
					server := liteUpstream(t, liteTurn{request, header, http.StatusOK, reply})
					if turn == 0 {
						ch = lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
					} else {
						ch.BaseURL = common.GetPointer(server.URL)
						require.NoError(t, db.Save(&ch).Error)
					}
					_, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(request), func(c *gin.Context, _ *lifecycleHostWriter) {
						if tc.lite {
							c.Request.Header.Set(liteHeader, header)
						}
						c.Set(common.RequestIdKey, uuid.NewString())
					})
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					wire := w.Body.String()
					if tc.stream {
						events := toolUsageHostEvents(t, wire)
						require.NotContains(t, wire, "response.failed")
						require.Equal(t, 1, strings.Count(wire, "event: response.completed"))
						require.Equal(t, 1, strings.Count(wire, "event: response.output_item.done"))
						if turn == 0 {
							assertToolUsageOpenItems(t, events)
							require.Len(t, events, 7)
							assert.Equal(t, gjson.Get(call, field).Str, fmt.Sprint(events[2]["delta"], events[3]["delta"]))
						}
						require.GreaterOrEqual(t, len(events), 3)
						last := len(events) - 1
						require.Equal(t, "response.completed", events[last]["type"])
						snapshot, err := common.Marshal(events[last]["response"])
						require.NoError(t, err)
						wire = string(snapshot)
						assert.Equal(t, events[last-1]["item"], gjson.Get(wire, "output.0").Value())
					}
					require.Len(t, gjson.Get(wire, "output").Array(), 1)
					got := gjson.Get(wire, "output.0")
					require.JSONEq(t, item, got.Raw)
					request = prefix + "," + got.Raw + "," + output + `]}`
				}
				waitCancellationHostWork(t)
				var logs []model.Log
				require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
				require.Len(t, logs, 2)
				total := 0
				for turn, log := range logs {
					assert.Equal(t, int64(4), gjson.Get(log.Other, "cache_tokens").Int())
					quota := 16
					if turn == 0 && kind == "function" {
						assert.JSONEq(t, `[{"name":"echo_word","count":1,"price":1}]`, gjson.Get(log.Other, "tool_surcharges").Raw)
						quota += 500
					} else {
						assert.False(t, gjson.Get(log.Other, "tool_surcharges").Exists())
					}
					assert.Equal(t, quota, log.Quota)
					total += quota
				}
				assertCancellationBalances(t, db, user, token, sub, "wallet_only", total, "settled")
			})
		}
	}
}
