package controller

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskgate"
	"github.com/QuantumNous/new-api/pkg/risklimit"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRiskRelayLookupFailureRespectsPublishedSwitch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		enabled    bool
		legacy     bool
		failRoute  int32
		failConfig bool
	}{
		{name: "off_at_admission", failRoute: 1},
		{name: "legacy_off_before_billing", legacy: true, failRoute: 1},
		{name: "legacy_off_before_send", legacy: true, failRoute: 2},
		{name: "legacy_off_loading_policy", legacy: true, failConfig: true},
		{name: "on_before_billing", enabled: true, failRoute: 1},
		{name: "on_loading_policy", enabled: true, failConfig: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) { riskScore(w, 1) })
			h.cfg.Enabled = tc.enabled
			require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))

			if tc.legacy {
				// Upgrade without a settings change. v0.5.31 stored the switch
				// only in the published policy, outside the admission snapshot.
				old, err := common.Marshal(map[string]any{"Limits": h.cfg.Limits, "Groups": h.cfg.Groups, "Users": h.cfg.Users})
				require.NoError(t, err)
				require.NoError(t, model.DB.Model(&model.RiskConfigState{}).Where("site_id = ?", 0).Update("admission", old).Error)
			}

			// Drive the native Gemini streaming path through an OpenAI-compatible upstream.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, `data: {"id":"reply","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"answer"}}]}

data: {"id":"reply","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}

data: [DONE]

`)
			}))
			t.Cleanup(server.Close)
			h.channel = lifecycleHostChannel(t, model.DB, server.URL, constant.ChannelTypeOpenAI)

			// Fail only the selected review read. Admission and any later
			// verification of the published switch still have a healthy DB.
			var routes atomic.Int32
			var failedConfig atomic.Bool
			require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("test:review_lookup_failure", func(tx *gorm.DB) {
				switch tx.Statement.Dest.(type) {
				case *model.RiskRoute:
					if routes.Add(1) == tc.failRoute {
						tx.AddError(context.DeadlineExceeded)
					}
				case *model.RiskConfigState:
					if tc.failConfig && routes.Load() > 0 && failedConfig.CompareAndSwap(false, true) {
						tx.AddError(context.DeadlineExceeded)
					}
				}
			}))

			w := httptest.NewRecorder()
			h.protocol(t.Context(), "/v1beta/models/gpt-4o:streamGenerateContent", types.RelayFormatGemini, `{"contents":[{"role":"user","parts":[{"text":"fixture"}]}]}`, w)
			require.NoError(t, riskgate.Drain(t.Context()))
			waitCancellationHostWork(t)
			assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "answer")
			assert.EqualValues(t, 1, h.calls.Load())
			assert.Zero(t, h.reviews.Load())
			var events []model.RiskEvent
			require.NoError(t, model.DB.Find(&events).Error)
			if !tc.enabled {
				assert.Empty(t, events)
				assert.Equal(t, tc.failConfig, failedConfig.Load())
				if tc.failRoute == 2 {
					assert.EqualValues(t, 2, routes.Load(), "check for policy changes before sending")
				}
				return
			}
			require.Len(t, events, 1)
			assert.Equal(t, "fault", events[0].Result)
			if tc.failConfig {
				assert.Equal(t, "configuration_unavailable", events[0].Reason)
			} else {
				assert.Equal(t, "channel_or_whitelist_unavailable", events[0].Reason)
			}
			assert.Positive(t, events[0].SentAt)
			assert.Zero(t, events[0].Count)
			assert.Zero(t, events[0].EvidenceBytes)
		})
	}
}

func TestRiskRelayUpstreamSignalRespectsPublishedSwitch(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "off", true: "on"}[enabled], func(t *testing.T) {
			h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) { riskScore(w, .1) })
			h.cfg.Enabled = enabled
			require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, strings.Replace(riskResponse, `"stop"`, `"content_filter"`, 1))
			}))
			t.Cleanup(server.Close)
			h.channel = lifecycleHostChannel(t, model.DB, server.URL, constant.ChannelTypeOpenAI)
			w := httptest.NewRecorder()
			h.serve(t.Context(), riskRequest, w)
			require.NoError(t, riskgate.Drain(t.Context()))
			waitCancellationHostWork(t)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "content_filter")
			var events []model.RiskEvent
			require.NoError(t, model.DB.Find(&events).Error)
			if !enabled {
				assert.Zero(t, h.reviews.Load())
				assert.Empty(t, events)
				return
			}
			assert.EqualValues(t, 1, h.reviews.Load())
			var signal model.RiskEvent
			require.NoError(t, model.DB.Where("result = ?", "upstream").Take(&signal).Error)
			assert.Equal(t, "openai_finish_reason=content_filter", signal.Reason)
			assert.Zero(t, signal.Count)
		})
	}
}

// Account denials are sampled once a minute per site and user, across tests.
var riskLimitTestUser atomic.Int32

func TestRiskRelayAccountLimitRespectsPublishedSwitch(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "off", true: "on"}[enabled], func(t *testing.T) {
			h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) { riskScore(w, .1) })
			h.cfg.Enabled = enabled
			h.cfg.Limits.Business = 1
			require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
			userID := 880000 + int(riskLimitTestUser.Add(1))
			require.NoError(t, model.DB.Model(&h.user).Update("id", userID).Error)
			require.NoError(t, model.DB.Model(&h.key).Update("user_id", userID).Error)
			other, err := risklimit.Acquire(t.Context(), 0, userID, "active-key", h.cfg.Limits, false)
			require.NoError(t, err)
			defer other.Release()
			w := httptest.NewRecorder()
			h.serve(t.Context(), riskRequest, w)
			require.NoError(t, riskgate.Drain(t.Context()))
			require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "account_concurrency_exceeded")
			assert.Zero(t, h.reviews.Load())
			assert.Zero(t, h.calls.Load())
			var events []model.RiskEvent
			require.NoError(t, model.DB.Find(&events).Error)
			if !enabled {
				assert.Empty(t, events)
				return
			}
			require.Len(t, events, 1)
			assert.Equal(t, "account_limit", events[0].Result)
			assert.Equal(t, "account_concurrency_exceeded", events[0].Reason)
			assert.Zero(t, events[0].SentAt)
		})
	}
}

// A real upstream failure may be followed by an operator enabling review
// before the next channel is contacted. Business retries must see that change.
func TestRiskRelayEnablingSiteBeforeRetryChecksNewChannel(t *testing.T) {
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) { riskScore(w, 1) })
	h.cfg.Enabled = false
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	enabled := h.cfg
	enabled.Version, enabled.Enabled = 1, true
	var firstCalls atomic.Int64
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstCalls.Add(1)
		assert.NoError(t, model.WriteRiskConfig(r.Context(), 0, 1, "publish", enabled, 0))
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"message":"fixture unavailable"}}`)
	}))
	t.Cleanup(first.Close)
	h.channel = lifecycleHostChannel(t, model.DB, first.URL, constant.ChannelTypeOpenAI)
	require.NoError(t, model.DB.Where("channel_id = ?", h.channel.Id).Delete(&model.Ability{}).Error)
	before := riskgate.Stats(0)["upstream_errors"]
	w := httptest.NewRecorder()
	h.serve(t.Context(), riskRequest, w)
	require.NoError(t, riskgate.Drain(t.Context()))
	waitCancellationHostWork(t)
	assert.EqualValues(t, 1, firstCalls.Load())
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.EqualValues(t, 1, h.reviews.Load())
	assert.Zero(t, h.calls.Load())
	assert.Equal(t, before+1, riskgate.Stats(0)["upstream_errors"])
	var events []model.RiskEvent
	require.NoError(t, model.DB.Find(&events).Error)
	require.Len(t, events, 1)
	assert.Equal(t, "block", events[0].Result)
	assert.EqualValues(t, 2, events[0].Version)
	assert.NotEqual(t, h.channel.Id, events[0].ChannelID)
	// The earlier attempt went upstream while review was off. The later
	// block must not automatically penalize an already forwarded request.
	assert.Positive(t, events[0].SentAt)
	assert.Zero(t, events[0].Count)
	assert.Equal(t, "pending", events[0].Status)
	var token model.Token
	require.NoError(t, model.DB.First(&token, h.key.Id).Error)
	assert.Equal(t, h.key.RemainQuota, token.RemainQuota)
}
