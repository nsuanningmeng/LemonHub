package controller

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayResponsesToolDeliverySettlement(t *testing.T) {
	operation_setting.SetToolPriceForTest("echo_word", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("echo_word") })
	oldCache := ratio_setting.CacheRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(oldCache)) })
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"gpt-4o":0.5}`))

	const lite = `{"model":"gpt-4o","stream":true,"input":` + liteFunctionInput + `}`
	const top = `{"model":"gpt-4o","stream":true,"tools":[` + liteFunction + `],"input":"Echo lemon."}`
	const usage = `"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2,"total_tokens":12}`
	const done = `{"type":"response.output_item.done","output_index":0,"item":` + liteFunctionCall + `}`
	const completed = `{"type":"response.completed","response":{"status":"completed","output":[` + liteFunctionCall + `],` + usage + `}}`
	const failed = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"unavailable"},` + usage + `}}`
	second := strings.NewReplacer("fc_1", "fc_2", "call_test_1", "call_test_2").Replace(liteFunctionCall)
	secondDone := `{"type":"response.output_item.done","output_index":1,"item":` + second + `}`
	both := strings.Replace(completed, liteFunctionCall, liteFunctionCall+","+second, 1)
	for _, tc := range []struct {
		name, request, preference, failWrite, cancelOnFlush string
		events                                              []string
	}{
		{"lite completed with failed terminal write", lite, "wallet_only", "response.completed", "", []string{done, completed}},
		{"top level cancelled after first of two calls", top, "subscription_only", "", "response.output_item.done", []string{done, secondDone, both}},
		{"invalid tool and failed error write", lite, "wallet_only", "response.failed", "", []string{done, strings.Replace(completed, "echo_word", "other", 1)}},
		{"upstream failure and failed error write", lite, "subscription_only", "response.failed", "", []string{done, failed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			reserved := observeCancellationReservation(t, db, user, token, sub)
			body := "data: " + cancelHostCreated + "\n\ndata: " + strings.Join(tc.events, "\n\ndata: ") + "\n\n"
			server := liteUpstream(t, liteTurn{tc.request, "", http.StatusOK, body})
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			_, writer := runReadinessHost(t, user, token, ch, tc.preference, "/v1/responses", "application/json", []byte(tc.request), func(_ *gin.Context, writer *lifecycleHostWriter) {
				writer.failWriteNeedle, writer.cancelOnFlush = tc.failWrite, tc.cancelOnFlush
			})
			require.Equal(t, tc.failWrite != "", writer.failed.Load())
			require.Equal(t, tc.cancelOnFlush != "", writer.cancelled.Load())
			require.Contains(t, writer.Body.String(), "response.created")
			waitCancellationHostWork(t)
			reserved(tc.preference)
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			if tc.failWrite == "response.failed" {
				assert.NotContains(t, writer.Body.String(), "call_test_1")
				assert.Empty(t, logs)
				assertCancellationBalances(t, db, user, token, sub, tc.preference, 0, "refunded")
				return
			}
			assert.Equal(t, 1, strings.Count(writer.Body.String(), "call_test_1"))
			assert.NotContains(t, writer.Body.String(), "call_test_2")
			require.Len(t, logs, 1)
			assert.JSONEq(t, `[{"name":"echo_word","count":1,"price":1}]`, gjson.Get(logs[0].Other, "tool_surcharges").Raw)
			assert.Equal(t, int64(4), gjson.Get(logs[0].Other, "cache_tokens").Int())
			assert.Equal(t, 516, logs[0].Quota)
			assertCancellationBalances(t, db, user, token, sub, tc.preference, 516, "settled")
		})
	}
}

func TestRelayResponsesLiteGeneratedErrorDoesNotReplay(t *testing.T) {
	const request = `{"model":"gpt-4o","input":` + liteFunctionInput + `}`
	const hosted = `{"model":"gpt-4o","input":[{"type":"additional_tools","role":"developer","tools":[{"type":"web_search"}]},` + liteMessage + `]}`
	const searchFailure = `{"error":{"type":"overloaded_error","message":"busy"},"output":[{"id":"ws","type":"web_search_call","status":"completed"}],"usage":{"output_tokens":2}}`
	for _, tc := range []struct {
		name, request, failure string
		status                 int
		passthrough            bool
	}{
		{"generated call", request, `{"error":{"message":"unavailable"},"output":[` + liteFunctionCall + `]}`, http.StatusServiceUnavailable, false},
		{"completed search event", searchFailureRequest, searchDone, http.StatusServiceUnavailable, false},
		{"wrapped search event", searchFailureRequest, `{"error":{"message":"busy"},"data":` + searchDone + `}`, http.StatusServiceUnavailable, true},
		{"metered turn", request, `{"error":{"message":"unavailable"},"usage":{"output_tokens":2}}`, http.StatusServiceUnavailable, true},
		{"upstream tool validation", request, `{"error":{"message":"upstream did not return a valid function call"}}`, http.StatusServiceUnavailable, true},
		{"hosted search", hosted, searchFailure, http.StatusServiceUnavailable, false},
		{"hosted search embedded error", hosted, searchFailure, http.StatusOK, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			reserved := observeCancellationReservation(t, db, user, token, sub)
			server := liteUpstream(t, liteTurn{tc.request, "", tc.status, tc.failure})
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			ch.SetSetting(dto.ChannelSettings{PassThroughBodyEnabled: tc.passthrough})
			require.NoError(t, db.Save(&ch).Error)
			c, w := runReadinessHost(t, user, token, ch, "wallet_only", "/v1/responses", "application/json", []byte(tc.request), nil)
			assert.Equal(t, http.StatusBadGateway, w.Code)
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			assert.NotContains(t, w.Body.String(), "call_test_1")
			assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
			reserved("wallet_only")
		})
	}
}
