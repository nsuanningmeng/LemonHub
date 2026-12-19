package controller

import (
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityBehaviorRecheckIsSeparatelyBudgeted(t *testing.T) {
	for _, tc := range []struct {
		name      string
		optIn     bool
		target    int
		wantCalls int32
	}{
		{"passive only", false, 16384, 0},
		{"disputed range above authorized target", true, 4096, 0},
		{"recheck affected key once", true, 16384, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, "Bearer affected-key", r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ignored"},"finish_reason":"stop"}]}`))
			})
			setupCapabilityQueue(t)
			f.channel.Key = "other-key\naffected-key"
			f.channel.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}
			require.NoError(t, model.DB.Save(&f.channel).Error)
			settings := model.DefaultCapabilitySettings()
			settings.ProbesEnabled = true
			settings.DailyTokens, settings.ChannelDailyTokens = 40000, 30000
			f.request(t, http.MethodPut, SaveCapabilitySettings, 0, settings, true)
			id := f.createProfile(t, "chat", "monitor", 0)
			f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "probe_target": tc.target,
				"behavior_mode": "auto", "behavior_retest": tc.optIn, "auto_probe": false}, true)
			p, err := model.GetCapability(id)
			require.NoError(t, err)
			now := time.Now().Unix()
			key := service.CapabilityKeyFingerprint("affected-key")
			// Accurate token counts throughout. Only instruction adherence changes.
			for i := range 18 {
				sample := &service.BehaviorSample{At: now, Tokens: 1000, Fingerprint: "instructions",
					Actor: strconv.Itoa(i%2 + 1), Duplicate: strconv.Itoa(i), KeyFingerprint: key}
				if i >= 10 {
					sample.Tokens = 9500
				}
				if i >= 14 {
					sample.Failure = "json"
				}
				queueCapabilityObservation(service.CapabilityObservation{ProfileID: id, Version: p.ConfigVersion, At: now,
					Estimated: sample.Tokens, Reported: sample.Tokens, Behavior: sample,
					Protocol: &service.CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "chat", Source: "relay", KeyFingerprint: key, At: time.Now().UnixMilli()}})
			}
			flushCapabilityObservations()
			capabilityRuntime.probes.Load().wg.Wait()
			assert.Equal(t, tc.wantCalls, calls.Load())
			saved, err := model.GetCapability(id)
			require.NoError(t, err)
			evidence := service.CapabilityBehaviorSummary(&saved)
			assert.Equal(t, "degraded", evidence.State)
			assert.Equal(t, 8192, evidence.SuspectTokens)
			assert.Zero(t, saved.Anomalies)
			assert.Zero(t, saved.VerifiedTokens)
			assert.Zero(t, saved.FailedTokens)
			assert.Zero(t, saved.BehaviorTarget)
			assert.Empty(t, saved.BehaviorKey)
			history, err := model.RecentCapabilityProbes()
			require.NoError(t, err)
			require.Len(t, history, int(tc.wantCalls))
			if tc.wantCalls > 0 {
				assert.Equal(t, "behavior", history[0].Reason)
				assert.Equal(t, 8192, history[0].Target)
				assert.Equal(t, "baseline", history[0].Result)
			} else {
				assert.Zero(t, saved.ProbeTokens)
			}
			f.assertBalancesUnchanged(t)
		})
	}
}

func TestCapabilityBehaviorPolicyValidation(t *testing.T) {
	for _, ed := range []capabilityEdit{
		{BehaviorMode: "semantic"},
		{BehaviorMode: "custom"},
		{BehaviorMode: "custom", ReplyLanguage: "xx"},
		{BehaviorMode: "custom", RequiredText: "hello", ForbiddenText: "ell"},
		{BehaviorMode: "custom", RequiredTool: "foo\x00bar"},
	} {
		ed.Strategy, ed.ProbeTarget = "monitor", 8192
		require.ErrorIs(t, ed.apply(&model.ChannelCapability{}), errCapabilityInvalid)
	}
	p := model.ChannelCapability{BehaviorMode: "off", ConfigVersion: 1}
	oldClient := capabilityEdit{Strategy: "monitor", ProbeTarget: 8192, AutoProbe: true}
	require.NoError(t, oldClient.apply(&p))
	assert.Equal(t, "off", p.BehaviorMode)
	assert.False(t, p.BehaviorRetest)
}
