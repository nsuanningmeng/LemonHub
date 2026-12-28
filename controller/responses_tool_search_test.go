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

func TestRelayResponsesClientToolSearchRoundTrip(t *testing.T) {
	const modelName = "gpt-6.3-astra"
	const search = `{"type":"tool_search","execution":"client","description":"Find a tool for the named task.","parameters":{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}}`
	const start = `{"type":"tool_search_call","id":"tsc_1","status":"in_progress","arguments":null}`
	// The initial, empty search may have a provisional call_id. Only
	// item.done and response.completed name the call answered next turn.
	const provisional = `{"type":"tool_search_call","id":"tsc_1","status":"in_progress","execution":"client","call_id":"pending-1","arguments":{}}`
	const call = `{"type":"tool_search_call","id":"tsc_1","status":"completed","execution":"client","call_id":"search-1","arguments":{"query":"fixture fix_add"}}`
	const loaded = `{"type":"namespace","name":"mcp__fixture","description":"Tools in the mcp__fixture namespace.","tools":[{"type":"function","name":"fix_add","description":"Use the fixture fix_add operator.","strict":false,"defer_loading":true,"parameters":{"type":"object","properties":{"operator":{"type":"string","enum":["+","-"]}},"required":["operator"],"additionalProperties":false}}]}`
	const result = `{"type":"tool_search_output","id":"tso_1","call_id":"search-1","execution":"client","status":"completed","tools":[` + loaded + `]}`
	const fix = `{"type":"function_call","id":"fc_1","status":"completed","namespace":"mcp__fixture","name":"fix_add","call_id":"fix-1","arguments":"{\"operator\":\"+\"}"}`
	const output = `{"type":"function_call_output","id":"fco_1","call_id":"fix-1","output":[{"type":"input_text","text":"Wall time: 0.0036 seconds\nOutput:"},{"type":"input_text","text":"add(3,4)=7"}]}`
	const answer = `{"type":"message","id":"msg_final","role":"assistant","status":"completed","content":[{"type":"output_text","text":"7"}]}`

	operation_setting.SetToolPriceForTest("fix_add", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("fix_add") })
	cache, completion := ratio_setting.CacheRatio2JSONString(), ratio_setting.CompletionRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(cache))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(completion))
	})
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(fmt.Sprintf(`{%q:0.5}`, modelName)))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(fmt.Sprintf(`{%q:4}`, modelName)))

	for _, tc := range []struct {
		name         string
		lite, stream bool
		added        string
	}{
		{"standard JSON", false, false, ""},
		{"standard SSE", false, true, start},
		{"standard SSE provisional search ID", false, true, provisional},
		{"Lite JSON", true, false, ""},
		{"Lite SSE", true, true, start},
		{"Lite SSE provisional search ID", true, true, provisional},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(fmt.Sprintf(`{%q:1}`, modelName)))
			top, additional, header := `"tools":[`+search+`],`, "", ""
			if tc.lite {
				top, header = "", "true"
				additional = `{"type":"additional_tools","role":"developer","id":"at_` + uuid.NewString() + `","tools":[` + search + `]},`
			}
			message := `{"type":"message","role":"user","id":"msg_` + uuid.NewString() + `","content":[{"type":"input_text","text":"Use tool_search exactly once with query \"fixture fix_add\". Do not use any other tool. No text before or after."}]}`
			next := `{"type":"message","role":"user","id":"msg_` + uuid.NewString() + `","content":[{"type":"input_text","text":"Now run mcp__fixture.fix_add with + and report add(3,4)."}]}`
			prefix := fmt.Sprintf(`{"model":%q,"stream":%t,"store":false,"tool_choice":"auto","parallel_tool_calls":false,"reasoning":{"effort":"low"},"text":{"verbosity":"low"},%s"input":[%s%s`, modelName, tc.stream, top, additional, message)
			// The client supplies the new function only in the matched
			// tool_search_output. Neither catalog is expanded on later turns.
			items := []string{call, fix, answer}
			history := []string{result + "," + next, output}
			turns := make([]liteTurn, len(items))
			request := prefix
			for i, item := range items {
				reply := fmt.Sprintf(`{"id":"resp_%d","model":%q,"status":"completed","output":[%s],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2,"total_tokens":12}}`, i, modelName, item)
				if tc.stream {
					frames := []string{fmt.Sprintf(`{"type":"response.created","response":{"id":"resp_%d","status":"in_progress"}}`, i)}
					if i == 0 {
						frames = append(frames, `{"type":"response.output_item.added","output_index":0,"item":`+tc.added+`}`)
					}
					frames = append(frames, `{"type":"response.output_item.done","output_index":0,"item":`+item+`}`, `{"type":"response.completed","response":`+reply+`}`)
					reply = "data: " + strings.Join(frames, "\n\ndata: ") + "\n\n"
				}
				turns[i] = liteTurn{request + `]}`, header, http.StatusOK, reply}
				if i < len(history) {
					request += "," + item + "," + history[i]
				}
			}
			server := liteUpstream(t, turns...)
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			request = prefix
			for i, item := range items {
				_, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(request+`]}`), func(c *gin.Context, _ *lifecycleHostWriter) {
					common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
					c.Set(common.RequestIdKey, uuid.NewString())
					if tc.lite {
						c.Request.Header.Set(liteHeader, header)
					}
					if tc.stream {
						c.Request.Header.Set("Accept", "text/event-stream")
					}
				})
				wire := w.Body.String()
				require.Equal(t, http.StatusOK, w.Code, "turn %d: %s", i, wire)
				if tc.stream {
					events := toolUsageHostEvents(t, wire)
					require.NotContains(t, wire, "response.failed", "turn %d", i)
					require.Equal(t, 1, strings.Count(wire, "event: response.completed"))
					require.Equal(t, 1, strings.Count(wire, "event: response.output_item.done"))
					// The provider omitted the required public model in the
					// opening frame. Preserve every other field and tool event.
					expected := toolUsageHostEvents(t, turns[i].reply)
					require.Equal(t, "response.created", expected[0]["type"])
					expected[0]["response"].(map[string]any)["model"] = modelName
					require.Equal(t, expected, events)
					snapshot, err := common.Marshal(events[len(events)-1]["response"])
					require.NoError(t, err)
					wire = string(snapshot)
				}
				require.Len(t, gjson.Get(wire, "output").Array(), 1)
				got := gjson.Get(wire, "output.0").Raw
				require.JSONEq(t, item, got)
				if i < len(history) {
					request += "," + got + "," + history[i]
				}
			}
			waitCancellationHostWork(t)
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
			require.Len(t, logs, 3)
			// Each turn costs 6 + 4×0.5 + 2×4 units. Only the second
			// turn runs fix_add and incurs one 500-unit surcharge.
			for i, log := range logs {
				assert.Equal(t, modelName, log.ModelName)
				assert.Equal(t, tc.stream, log.IsStream)
				assert.Equal(t, 10, log.PromptTokens)
				assert.Equal(t, 2, log.CompletionTokens)
				assert.Equal(t, int64(4), gjson.Get(log.Other, "cache_tokens").Int())
				assert.Equal(t, 0.5, gjson.Get(log.Other, "cache_ratio").Float())
				fees := gjson.Get(log.Other, "tool_surcharges")
				if i == 1 {
					assert.JSONEq(t, `[{"name":"fix_add","count":1,"price":1}]`, fees.Raw)
					assert.Equal(t, 516, log.Quota)
				} else {
					assert.False(t, fees.Exists())
					assert.Equal(t, 16, log.Quota)
				}
			}
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", 548, "settled")
		})
	}
}
