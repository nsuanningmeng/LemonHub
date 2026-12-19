package controller

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityManualProbeHonorsConfirmedVersion(t *testing.T) {
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(429) })
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "chat", "monitor", 0)
	original, err := model.GetCapability(id)
	require.NoError(t, err)
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "probe_target": 8192}, true)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, gin.H{"config_version": original.ConfigVersion}, false)
	capabilityRuntime.probes.Load().wg.Wait()
	assert.Zero(t, calls.Load())
	h, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	assert.Empty(t, h)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, gin.H{}, true)
	capabilityRuntime.probes.Load().wg.Wait()
	assert.EqualValues(t, 1, calls.Load(), "an older client can still confirm an explicit run")
}

func TestCapabilityRejectsSupersededFirstObservation(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	setupCapabilityQueue(t)
	f.channel.Type = constant.ChannelTypeGemini
	require.NoError(t, model.DB.Save(&f.channel).Error)
	var discovery geminiCapabilityDiscovery
	discovery.scan(t.Context())
	refreshCapabilityPolicies()
	snapshot := capabilityRuntime.snapshot.Load()
	require.NotNil(t, snapshot)
	p := snapshot.geminiConversion(capabilityRoute{channel: f.channel.Id, model: f.channel.Models, protocol: "chat"})
	require.NotNil(t, p)
	old := *p
	old.RouteHash = "previous-key"
	now := time.Now()
	queueCapabilityObservation(service.CapabilityObservation{PendingGemini: &old, At: now.Unix(), Version: old.ConfigVersion, Estimated: 9000, Reported: 9000,
		Protocol: &service.CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "responses", At: now.UnixMilli(), Source: "relay"}})
	queueCapabilityObservation(service.CapabilityObservation{PendingGemini: p, At: now.Unix(), Version: p.ConfigVersion, Estimated: 100, Reported: 100})
	flushCapabilityObservations()
	rows, err := model.ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, r := range rows {
		if r.Protocol == "chat" {
			assert.EqualValues(t, 1, r.Samples)
			assert.Equal(t, 100, r.ObservedTokens)
			assert.Empty(t, r.ProtocolData)
		}
	}
}

func TestCapabilityHealthSkipsPaidProbeAfterFailedToolCheck(t *testing.T) {
	var tools, normal, paid atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case bytes.Contains(body, []byte("verify_tool")):
			tools.Add(1)
			w.WriteHeader(429)
			_, _ = io.WriteString(w, `{"error":{"message":"busy"}}`)
			return
		case bytes.Contains(body, []byte("PREFIX=")):
			paid.Add(1)
		default:
			normal.Add(1)
		}
		_, _ = io.WriteString(w, protocolChatAnswer)
	})
	require.NoError(t, model.DB.AutoMigrate(&model.ToolCompatibility{}))
	f.channel.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
	require.NoError(t, model.DB.Save(&f.channel).Error)
	makeChannelToolCheckDue(t, &f.channel)
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "chat", "monitor", 0)
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "auto_probe": true, "initial_probe_mode": "health_check", "probe_target": 4096}, true)
	denied := context.WithValue(t.Context(), capabilityHealthPermission{}, false)
	require.Equal(t, 1, testChannelForHealthCheck(denied, &f.channel, f.user.Id, false, 100000).Succeeded)
	capabilityRuntime.probes.Load().wg.Wait()
	assert.Zero(t, tools.Load())
	assert.Zero(t, paid.Load())
	require.EqualValues(t, 1, normal.Swap(0))
	ctx := context.WithValue(t.Context(), capabilityHealthPermission{}, true)
	summary := testChannelForHealthCheck(ctx, &f.channel, f.user.Id, false, 100000)
	require.Equal(t, 1, summary.Succeeded)
	capabilityRuntime.probes.Load().wg.Wait()
	flushCapabilityObservations()
	require.EqualValues(t, 1, tools.Load())
	assert.EqualValues(t, 1, normal.Load())
	assert.Zero(t, paid.Load(), "one round may not fund both tool and capability probes")
	saved, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.NotEmpty(t, saved.ProtocolData, "the ordinary greeting is still valid evidence")
	summary = testChannelForHealthCheck(ctx, &f.channel, f.user.Id, false, 100000)
	require.Equal(t, 1, summary.Succeeded)
	capabilityRuntime.probes.Load().wg.Wait()
	assert.EqualValues(t, 1, paid.Load())
	assert.EqualValues(t, 2, normal.Load())
	f.assertBalancesUnchanged(t)
}

func TestCapabilityProbeSkipsDisabledCredentialWithoutBorrowingForPinnedCheck(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	f.channel.Key = "active-secret\ndisabled-secret"
	f.channel.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyStatusList: map[int]int{1: common.ChannelStatusAutoDisabled}}
	require.NoError(t, model.DB.Save(&f.channel).Error)
	enableProtocolProbes(t, f)
	p, err := model.GetCapability(f.createProfile(t, "chat", "monitor", 0))
	require.NoError(t, err)
	event := service.CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "chat", Source: "relay", At: time.Now().Add(-time.Minute).UnixMilli(), KeyFingerprint: service.CapabilityKeyFingerprint("active-secret")}
	require.True(t, service.RecordCapabilityProtocol(&p, event))
	event.KeyFingerprint = service.CapabilityKeyFingerprint("disabled-secret")
	event.At++
	require.True(t, service.RecordCapabilityProtocol(&p, event))
	plan, err := selectCapabilityBaseline(t.Context(), &f.channel, p, capabilityProbeJob{reason: "initial"}, nil)
	require.NoError(t, err)
	assert.Equal(t, service.CapabilityKeyFingerprint("active-secret"), plan.baseline.KeyFingerprint)
	event.Source = "health_check"
	event.At++
	_, err = selectCapabilityBaseline(t.Context(), &f.channel, p, capabilityProbeJob{reason: "health_check", check: &capabilityHealthEvidence{model: p.Model, routeHash: p.RouteHash, event: event}}, nil)
	require.Error(t, err)
}

func TestCapabilityProbeDoesNotReplaySiblingsOwnAutomaticTest(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	enableProtocolProbes(t, f)
	chat, err := model.GetCapability(f.createProfile(t, "chat", "monitor", 0))
	require.NoError(t, err)
	responses, err := model.GetCapability(f.createProfile(t, "responses", "monitor", 0))
	require.NoError(t, err)
	require.True(t, service.RecordCapabilityProtocol(&chat, service.CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "chat", Source: "health_check", At: time.Now().UnixMilli()}))
	_, err = selectCapabilityBaseline(t.Context(), &f.channel, responses, capabilityProbeJob{reason: "initial"}, []model.ChannelCapability{chat})
	require.ErrorIs(t, err, errCapabilityNoProtocol)
	plan, err := selectCapabilityBaseline(t.Context(), &f.channel, responses, capabilityProbeJob{reason: "manual"}, []model.ChannelCapability{chat})
	require.NoError(t, err)
	assert.True(t, plan.diagnosticOnly)
	assert.Equal(t, "chat", plan.baseline.Protocol)
}

func TestCapabilityExcessInputWithoutTotalStopsBeforeLongSample(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "chat", "monitor", 0)
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	probe, err := model.ReserveCapabilityProbe(id, "manual", 6400, p.ConfigVersion, 4096)
	require.NoError(t, err)
	baseline := &capabilitySample{ReservedTokens: 800, InputTokens: 512, Run: func() capabilitySampleResult {
		return capabilitySampleResult{Status: "ok", InputTokens: 3000, Instruction: true, Head: true, Middle: true, Tail: true}
	}}
	sample := &capabilitySample{KeyFingerprint: service.CapabilityKeyFingerprint(f.channel.Key), InputTokens: 4096, ReservedTokens: 5600, Run: func() capabilitySampleResult {
		t.Error("long sample was dispatched after excessive reported input")
		return capabilitySampleResult{}
	}}
	runCapabilityProbe(t.Context(), probe, baseline, sample, "")
	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, 3000, history[0].Tokens)
	assert.Equal(t, "error", history[0].Result)
	f.assertBalancesUnchanged(t)
}
