package controller

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayResponsesPartialUsageExcludesUndeliveredTools(t *testing.T) {
	cache := ratio_setting.CacheRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(cache)) })
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"gpt-4o":0.5}`))

	const standard = `{"model":"gpt-4o","stream":true,"tools":[{"type":"custom","name":"apply_patch"}],"input":[` + liteMessage + `]}`
	const rejected = `{"type":"response.output_item.done","output_index":1,"item":{"type":"custom_tool_call","name":"other","call_id":"exec1","status":"completed","input":"<svg><title>鹈鹕骑自行车</title></svg>"}}`
	const added = `{"type":"response.output_item.added","output_index":1,"item":{"type":"tool_search_call","id":"ts_1","call_id":"pending","status":"in_progress","execution":"client","arguments":{}}}`
	const done = `{"type":"response.output_item.done","output_index":1,"item":` + searchCall + `}`
	const unconfirmed = `{"type":"response.completed","response":{"status":"completed"}}`
	const held = `{"type":"response.output_text.delta","output_index":0,"item_id":"msg_cancel","delta":"withheld text"}`
	const failed = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"generation failed"}}}`
	const measured = `{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"generation failed"},"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":0,"total_tokens":10}}}`

	for _, tc := range []struct {
		name, request, header, preference string
		events                            []string
		measured                          bool
	}{
		{"undeclared SVG", `{"model":"gpt-4o","stream":true,"input":[` + liteMessage + `]}`, "", "wallet_only", []string{rejected}, false},
		{"tool choice none", `{"model":"gpt-4o","stream":true,"tool_choice":"none","input":[` + liteMessage + `]}`, "", "subscription_only", []string{rejected}, false},
		{"standard rejected SVG", standard, "", "wallet_only", []string{rejected}, false},
		{"Lite unconfirmed search", searchFailureRequest, "true", "subscription_only", []string{added, done, unconfirmed}, false},
		{"Lite upstream failure", searchFailureRequest, "true", "wallet_only", []string{added, done, held, failed}, false},
		{"Lite explicit zero output", searchFailureRequest, "true", "subscription_only", []string{added, done, measured}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "responses")
			reserved := observeCancellationReservation(t, db, user, token, sub)
			events := append([]string{cancelHostCreated, cancelHostText}, tc.events...)
			body := "data: " + strings.Join(events, "\n\ndata: ") + "\n\n"
			server := liteUpstream(t, liteTurn{tc.request, tc.header, http.StatusOK, body})
			ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
			c, w := runReadinessHost(t, user, token, ch, tc.preference, "/v1/responses", "application/json", []byte(tc.request), func(c *gin.Context, _ *lifecycleHostWriter) {
				if tc.header != "" {
					c.Request.Header.Set(liteHeader, tc.header)
				}
			})
			assert.Len(t, c.GetStringSlice("use_channel"), 1)
			wire := w.Body.String()
			assert.Equal(t, 1, strings.Count(wire, "visible generated answer"))
			assert.Equal(t, 1, strings.Count(wire, "event: response.failed"))
			assert.NotContains(t, wire, "response.completed")
			assert.NotContains(t, wire, "withheld text")
			assert.NotContains(t, wire, "response.output_item.")
			assert.NotContains(t, wire, "<svg>")

			completion := service.CountTextToken("visible generated answer", "gpt-4o")
			prompt, cached, quota := 0, 0, 4*completion
			if tc.measured {
				// Six uncached inputs, four half-price inputs and no outputs.
				prompt, cached, completion, quota = 10, 4, 0, 8
			}
			assertCancellationBalances(t, db, user, token, sub, tc.preference, quota, "settled")
			reserved(tc.preference)
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, quota, logs[0].Quota)
			assert.Equal(t, prompt, logs[0].PromptTokens)
			assert.Equal(t, completion, logs[0].CompletionTokens)
			other := gjson.Parse(logs[0].Other)
			assert.True(t, other.Get("admin_info.partial_output").Bool())
			assert.EqualValues(t, cached, other.Get("cache_tokens").Int())
			assert.False(t, other.Get("tool_surcharges").Exists())
		})
	}
}
