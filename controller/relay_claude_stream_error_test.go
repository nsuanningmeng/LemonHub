package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeErrorAfterStreamStartDoesNotRetryOrDoubleBill(t *testing.T) {
	for _, tc := range []struct {
		name    string
		partial bool
	}{
		{"before text", false},
		{"after text", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, sub := cancellationHostFixture(t, "openai")
			reserved := observeCancellationReservation(t, db, user, token, sub)
			oldRetry := common.RetryTimes
			common.RetryTimes = 2
			t.Cleanup(func() { common.RetryTimes = oldRetry })
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, `data: {"type":"message_start","message":{"id":"msg_test","type":"message","model":"gpt-4o","role":"assistant","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}`+"\n\n")
				if tc.partial {
					_, _ = io.WriteString(w, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial output"}}`+"\n\n")
				}
				_, _ = io.WriteString(w, `data: {"type":"error","error":{"type":"overloaded_error","message":"fixture overload"}}`+"\n\n")
			}))
			t.Cleanup(server.Close)
			channel := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeAnthropic)
			recorder, _ := runProtocolConversionRelay(t, user, token, channel, "/v1/messages", `{"model":"gpt-4o","stream":true,"max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`, types.RelayFormatClaude)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
			wire := recorder.Body.String()
			assert.EqualValues(t, 1, calls.Load())
			assert.Equal(t, 1, strings.Count(wire, "event: message_start\n"))
			assert.Equal(t, tc.partial, strings.Contains(wire, "partial output"))
			assert.Equal(t, 1, strings.Count(wire, "event: error\n"))
			assert.Contains(t, wire, `"type":"overloaded_error"`)
			assert.Contains(t, wire, "fixture overload")
			assert.NotContains(t, wire, "event: message_stop")
			waitCancellationHostWork(t)
			reserved("wallet_only")
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			if tc.partial {
				require.Len(t, logs, 1)
				assert.Positive(t, logs[0].Quota)
				assert.Contains(t, logs[0].Other, `"partial_output":true`)
				assertCancellationBalances(t, db, user, token, sub, "wallet_only", logs[0].Quota, "settled")
			} else {
				assert.Empty(t, logs)
				assertCancellationBalances(t, db, user, token, sub, "wallet_only", 0, "refunded")
			}
		})
	}
}
