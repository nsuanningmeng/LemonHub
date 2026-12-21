package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayResponsesLiteToolSearchPartialSettlement(t *testing.T) {
	operation_setting.SetToolPriceForTest("web_search:gpt-4o*", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("web_search:gpt-4o*") })
	cache := ratio_setting.CacheRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(cache)) })
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"gpt-4o":0.5}`))

	const usage = `"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2,"total_tokens":12}`
	const first = `{"type":"web_search_call","id":"ws_1","status":"completed"}`
	const second = `{"type":"web_search_call","id":"ws_2","status":"completed"}`
	const withoutID = `{"type":"web_search_call","status":"completed"}`
	const done = `{"type":"response.output_item.done","output_index":1,"item":` + first + `}`
	request := strings.Replace(searchFailureRequest, `"parallel_tool_calls":false`, `"parallel_tool_calls":true,"tools":[{"type":"web_search"}]`, 1)
	for _, tc := range []struct {
		name, preference, hosted string
		count                    int
	}{
		{"repeat by ID", "wallet_only", first, 1},
		{"repeat by index", "subscription_only", withoutID, 1},
		{"additional completed search", "wallet_only", first + "," + second, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			reserved := observeCancellationReservation(t, db, user, token, sub)
			// Parallel output 1 finishes before the client call at index 0.
			// Removing the latter from a failed snapshot must not renumber
			// already billed searches or hide a second completed result.
			failed := `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"generation failed"},"output":[` + searchCall + `,` + tc.hosted + `],` + usage + `}}`
			body := "data: " + strings.Join([]string{cancelHostCreated, done, searchAdded, searchDone, failed}, "\n\ndata: ") + "\n\n"
			server := liteUpstream(t, liteTurn{request, "true", http.StatusOK, body})
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, tc.preference, "/v1/responses", "application/json", []byte(request), func(c *gin.Context, _ *lifecycleHostWriter) {
				c.Request.Header.Set(liteHeader, "true")
			})
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			wire := w.Body.String()
			assert.NotContains(t, wire, "tool_search_call")
			assert.NotContains(t, wire, "response.completed")
			assert.Equal(t, 1, strings.Count(wire, "event: response.failed"))

			// Six uncached inputs, four half-price inputs and two 4x outputs.
			quota := 16 + 500*tc.count
			assertCancellationBalances(t, db, user, token, sub, tc.preference, quota, "settled")
			reserved(tc.preference)
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 1)
			other := gjson.Parse(logs[0].Other)
			assert.Equal(t, "upstream_error", other.Get("admin_info.response_failure_source").Str)
			assert.True(t, other.Get("admin_info.partial_output").Bool())
			assert.EqualValues(t, 4, other.Get("cache_tokens").Int())
			assert.JSONEq(t, fmt.Sprintf(`[{"name":"web_search","count":%d,"price":1}]`, tc.count), other.Get("tool_surcharges").Raw)
			assert.Equal(t, quota, logs[0].Quota)
			var after model.Channel
			require.NoError(t, db.First(&after, ch.Id).Error)
			assert.EqualValues(t, quota, after.UsedQuota)
		})
	}
}
