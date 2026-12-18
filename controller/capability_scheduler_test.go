package controller

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityAutomaticProbeTriggers(t *testing.T) {
	now := int64(1700000000)
	settings := model.DefaultCapabilitySettings()
	p := model.ChannelCapability{AutoProbe: true, ProbeTarget: 64000}
	assert.Empty(t, automaticProbeReason(p, settings, now, true))
	settings.ProbesEnabled = true
	settings.DailyTokens, settings.ChannelDailyTokens = 200000, 100000
	assert.Equal(t, "initial", automaticProbeReason(p, settings, now, false))
	p.LastResult = "ok"
	p.VerifiedTokens = 63997
	assert.Empty(t, automaticProbeReason(p, settings, now, true), "normal use never schedules a periodic test")
	p.State = "pending"
	p.SuspectTokens = 34000
	p.LastAnomalyAt = now
	p.LastProbeAt = now - 3600
	assert.Empty(t, automaticProbeReason(p, settings, now, false))
	p.LastProbeAt = now - 86400
	assert.Equal(t, "anomaly", automaticProbeReason(p, settings, now, false))
	assert.Equal(t, 34000, capabilityProbeTarget(p, "anomaly"))
	p.Locked = true
	assert.Empty(t, automaticProbeReason(p, settings, now, true))
}

func TestCapabilityLowerBoundAndRecovery(t *testing.T) {
	p := model.ChannelCapability{VerifiedTokens: 64000, InstructionTokens: 64000, ProbeTarget: 64000, AutoProbe: true, LastProbeAt: 1700000000, LastResult: "ok"}
	applyCapabilityProbeResult(&p, model.CapabilityProbe{Target: 36000, Result: "overflow"}, 0)
	require.Equal(t, "unstable", p.State)
	assert.Equal(t, 64000, p.VerifiedTokens)
	target := capabilityProbeTarget(p, "anomaly")
	require.Less(t, target, 36000)
	applyCapabilityProbeResult(&p, model.CapabilityProbe{Target: target, Result: "ok", Instruction: true}, 27000)
	assert.Equal(t, 27000, p.VerifiedTokens)
	assert.Equal(t, 36000, p.FailedTokens)
	assert.Equal(t, 27000, p.InstructionTokens)
	settings := model.DefaultCapabilitySettings()
	settings.ProbesEnabled = true
	settings.DailyTokens, settings.ChannelDailyTokens = 200000, 100000
	assert.Empty(t, automaticProbeReason(p, settings, p.LastProbeAt+86400, true))
	assert.Empty(t, automaticProbeReason(p, settings, p.LastProbeAt+7*86400, false))
	assert.Equal(t, "recovery", automaticProbeReason(p, settings, p.LastProbeAt+7*86400, true))
	assert.Equal(t, 36000, capabilityProbeTarget(p, "recovery"))
	applyCapabilityProbeResult(&p, model.CapabilityProbe{Target: 36000, Result: "instruction"}, 36000)
	assert.Zero(t, p.FailedTokens)
	assert.Equal(t, 36000, p.VerifiedTokens)
	assert.Equal(t, 27000, p.InstructionTokens, "retrieval and instruction compliance are separate")
}

func TestCapabilityFailedBaselineStopsLongSample(t *testing.T) {
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ignored"},"finish_reason":"stop"}]}`))
	})
	t.Cleanup(StartChannelCapabilities())
	id := f.createProfile(t, "chat", "monitor", 0)
	s := model.DefaultCapabilitySettings()
	s.ProbesEnabled = true
	s.DailyTokens, s.ChannelDailyTokens = 10000, 10000
	f.request(t, http.MethodPut, SaveCapabilitySettings, 0, s, true)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, true)
	capabilityRuntime.probes.Load().wg.Wait()
	assert.EqualValues(t, 1, calls.Load())
	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "baseline", history[0].Result)
	assert.Positive(t, history[0].Tokens)
	assert.Less(t, history[0].Tokens, history[0].ReservedTokens)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, false)
	assert.EqualValues(t, 1, calls.Load())
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.Equal(t, history[0].StartedAt, p.LastProbeAt)
	assert.Zero(t, p.VerifiedTokens)
	f.assertBalancesUnchanged(t)
}
