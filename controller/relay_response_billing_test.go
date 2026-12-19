package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayGeminiFailureAccounting(t *testing.T) {
	const thoughts = `{"candidates":[{"content":{"parts":[{"thought":true,"text":"thinking"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":22125,"candidatesTokenCount":1056,"thoughtsTokenCount":1024,"totalTokenCount":24205}}`
	const invisible = `{"candidates":[{"content":{"parts":[{"thought":true,"text":"thinking"},{"text":"\ufeff\u200b\u200d\u2060\n"}]},"finishReason":"STOP"}]}`
	const lateError = "\n\nevent: error\ndata: " + `{"code":502,"message":"PRIVATE_FAILURE"}`
	const withheld = `{"candidates":[{"content":{"parts":[{"text":"withheld"}]},"finishReason":"STOP"}]}`
	const empty = `{"candidates":[{"content":{"parts":[]}}]}`
	const visible = `{"candidates":[{"content":{"parts":[{"text":"visible fragment"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}`
	const failed = `{"error":{"code":502,"message":"PRIVATE_FAILURE"}}`
	for _, preference := range []string{"wallet_only", "subscription_only"} {
		for _, tc := range []struct {
			name             string
			format           types.RelayFormat
			frames           []string
			partial, perCall bool
		}{
			{"thought only stop", types.RelayFormatOpenAI, []string{thoughts, "[DONE]"}, false, false},
			{"invisible placeholder after thought", types.RelayFormatOpenAI, []string{invisible, "[DONE]"}, false, true},
			{"native uncommitted stop then SSE error", types.RelayFormatGemini, []string{withheld + lateError, "[DONE]"}, false, true},
			{"chat SSE error after delivery", types.RelayFormatOpenAI, []string{visible, `{"candidates":[{"finishReason":"STOP"}]}` + lateError, "[DONE]"}, true, true},
			{"native empty EOF", types.RelayFormatGemini, []string{empty}, false, false},
			{"native error after generation", types.RelayFormatGemini, []string{visible, failed}, true, false},
			{"chat error after generation", types.RelayFormatOpenAI, []string{visible, failed}, true, false},
		} {
			t.Run(preference+"/"+tc.name, func(t *testing.T) {
				db, user, token, sub := cancellationHostFixture(t, "openai")
				if tc.perCall {
					oldPrice := ratio_setting.ModelPrice2JSONString()
					t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrice)) })
					require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-4o":0.001}`))
				}
				reserved := observeCancellationReservation(t, db, user, token, sub)
				var calls atomic.Int64
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Content-Type", "text/event-stream")
					for _, frame := range tc.frames {
						_, _ = io.WriteString(w, "data: "+frame+"\n\n")
					}
				}))
				t.Cleanup(upstream.Close)
				channel := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeGemini)
				response := httptest.NewRecorder()
				runProtocolErrorHost(t, user, token, channel, preference, true, response, tc.format)
				waitCancellationHostWork(t)
				reserved(preference)
				assert.EqualValues(t, 1, calls.Load())
				wire := response.Body.String()
				assert.Contains(t, wire, `"error"`)
				assert.NotContains(t, wire, "[DONE]")
				assert.NotContains(t, wire, "PRIVATE_FAILURE")
				assert.NotContains(t, wire, "withheld")
				assert.NotContains(t, wire, `"finish_reason":"stop"`)
				assert.Equal(t, tc.partial, strings.Contains(wire, "visible fragment"))
				var consumes, failures []model.Log
				require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&consumes).Error)
				require.NoError(t, db.Where("type = ?", model.LogTypeError).Find(&failures).Error)
				require.Len(t, failures, 1)
				assert.Contains(t, failures[0].Other, `"response_failure"`)
				quota, status := 0, "refunded"
				if tc.partial {
					require.Len(t, consumes, 1)
					assert.Contains(t, consumes[0].Other, `"partial_output":true`)
					quota, status = 18, "settled" // 10 input + 2 output at ratio 1/4
					if tc.perCall {
						quota = 500
					}
					assert.Equal(t, quota, consumes[0].Quota)
				} else {
					assert.Empty(t, consumes, "estimated or reported thought tokens cannot authorize charging")
				}
				assertCancellationBalances(t, db, user, token, sub, preference, quota, status)
				var after model.Channel
				require.NoError(t, db.First(&after, channel.Id).Error)
				assert.EqualValues(t, quota, after.UsedQuota)
				metrics, err := perfmetrics.QuerySummaryAll(24, map[string][]string{"gpt-4o": {"default"}})
				require.NoError(t, err)
				require.Len(t, metrics.Models, 1)
				assert.EqualValues(t, 1, metrics.Models[0].RequestCount)
				assert.Zero(t, metrics.Models[0].SuccessRate)
			})
		}
	}
}

func TestRelayPanicBeforeDeliveryRefundsBothHolds(t *testing.T) {
	for _, preference := range []string{"wallet_only", "subscription_only"} {
		t.Run(preference, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "openai")
			verifyRefund := observeOpenAIErrorReservation(t, db, user, token, sub)
			channel := lifecycleHostChannel(t, db, "http://127.0.0.1", constant.ChannelTypeOpenAI)
			client := service.GetHttpClient()
			if client == nil {
				service.InitHttpClient()
				client = service.GetHttpClient()
			}
			previous := client.Transport
			client.Transport = cancellationHostRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.Body != nil {
					_ = r.Body.Close()
				}
				panic("simulated adapter panic")
			})
			t.Cleanup(func() { client.Transport = previous })
			response := httptest.NewRecorder()
			require.PanicsWithValue(t, "simulated adapter panic", func() {
				runOpenAIErrorHost(t, user, token, channel, preference, false, response)
			})
			assert.Empty(t, response.Body.String())
			verifyRefund(preference)
		})
	}
}
