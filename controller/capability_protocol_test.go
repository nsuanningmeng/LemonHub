package controller

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const protocolChatRequest = `{"model":"gpt-4o","messages":[{"role":"user","content":"ordinary-private-message"}]}`
const protocolChatAnswer = `{"id":"answer","model":"gpt-4o","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":48,"completion_tokens":1,"total_tokens":49}}`

func enableProtocolProbes(t *testing.T, f capabilityFixture) {
	t.Helper()
	setupCapabilityQueue(t)
	s := model.DefaultCapabilitySettings()
	s.ProbesEnabled, s.DailyTokens, s.ChannelDailyTokens = true, 50000, 20000
	f.request(t, http.MethodPut, SaveCapabilitySettings, 0, s, true)
}

func TestCapabilityProtocolReusesSiblingSuccessWithoutTransferringLimits(t *testing.T) {
	var calls atomic.Int32
	markers := regexp.MustCompile(`(?:PREFIX|HEAD|MIDDLE|TAIL)=([0-9A-F]{12})`)
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v1/chat/completions", r.URL.Path, "this provider only accepts chat")
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		if bytes.Contains(body, []byte("ordinary-private-message")) {
			_, _ = io.WriteString(w, protocolChatAnswer)
			return
		}
		codes := markers.FindAllSubmatch(body, -1)
		if !assert.Len(t, codes, 4) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		input := 512
		if len(body) > 8192 {
			input = 4096
		}
		_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"%s %s %s %s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":16,"total_tokens":%d}}`, codes[0][1], codes[1][1], codes[2][1], codes[3][1], input, input+16)
	})
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "responses", "monitor", 0)
	rec, _ := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", protocolChatRequest, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	flushCapabilityObservations()
	require.EqualValues(t, 1, calls.Load())
	raw := f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	selection := gjson.GetBytes(raw, "data.profiles.0.protocol_selection")
	require.Equal(t, "ready", selection.Get("status").String(), string(raw))
	assert.Equal(t, "relay", selection.Get("source").String())
	assert.Equal(t, "chat", selection.Get("upstream_protocol").String())
	assert.NotContains(t, string(raw), "ordinary-private-message")
	// Cross-protocol results may diagnose a provider. They cannot set
	// a rejection threshold, or be used to substantiate an anomaly.
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "reject", "probe_target": 4096}, true)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, false)
	require.EqualValues(t, 1, calls.Load())
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "probe_target": 4096}, true)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, true)
	capabilityRuntime.probes.Load().wg.Wait()
	require.EqualValues(t, 3, calls.Load())
	probes, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, probes, 1)
	assert.Equal(t, "relay", probes[0].ProtocolSource)
	assert.Equal(t, "chat", probes[0].ProbeIngress)
	assert.Equal(t, "chat", probes[0].UpstreamProtocol)
	assert.Equal(t, "ok", probes[0].Result)
	assert.True(t, probes[0].DiagnosticOnly)
	saved, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.Zero(t, saved.VerifiedTokens)
	assert.Zero(t, saved.InstructionTokens)
	assert.Zero(t, saved.Samples)
	assert.Zero(t, saved.UnknownSamples)
	assert.NotContains(t, saved.ProtocolData, "ordinary-private-message")
	assert.NotContains(t, saved.ProtocolData, f.channel.Key)
}

func TestCapabilityProtocolWaitsForRealSuccessAndStopsOnExplicitRefusal(t *testing.T) {
	var paid, ordinary atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		if !bytes.Contains(body, []byte("PREFIX=")) {
			ordinary.Add(1)
			_, _ = io.WriteString(w, protocolChatAnswer)
			return
		}
		paid.Add(1)
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"Invalid URL (POST /v1/chat/completions)"}}`)
	})
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "chat", "monitor", 0)
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "probe_target": 4096, "auto_probe": true, "behavior_mode": "off"}, true)
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	queueCapabilityObservation(service.CapabilityObservation{ProfileID: id, Version: p.ConfigVersion, At: time.Now().Unix(), Demand: true})
	flushCapabilityObservations()
	q := capabilityRuntime.probes.Load()
	q.wg.Wait()
	probes, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Empty(t, probes, "unknown protocol must not reserve a single token")
	require.Zero(t, paid.Load())
	rec, _ := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", protocolChatRequest, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, rec.Code)
	flushCapabilityObservations()
	q.wg.Wait()
	require.EqualValues(t, 1, paid.Load(), "endpoint refusal suppresses long sample and additional protocol attempts")
	raw := f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	assert.Equal(t, "protocol_unsupported", gjson.GetBytes(raw, "data.history.0.result").String())
	assert.Equal(t, "unsupported", gjson.GetBytes(raw, "data.profiles.0.protocol_selection.status").String())
	assert.Zero(t, gjson.GetBytes(raw, "data.profiles.0.failed_tokens").Int())
	// Simulate elapsed cooldown. The failed route must still stay blocked.
	require.NoError(t, model.DB.Model(&model.ChannelCapability{}).Where("id = ?", id).UpdateColumn("last_probe_at", 1).Error)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, false)
	require.EqualValues(t, 1, paid.Load())
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "probe_target": 4096, "auto_probe": false, "behavior_mode": "off"}, true)
	rec, _ = runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", protocolChatRequest, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, rec.Code)
	flushCapabilityObservations()
	raw = f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	assert.Equal(t, "ready", gjson.GetBytes(raw, "data.profiles.0.protocol_selection.status").String())
	assert.EqualValues(t, 2, ordinary.Load())
	assert.EqualValues(t, 1, paid.Load())
}

func TestCapabilityProtocolHealthCheckOnlyFundsTestedModelAndKey(t *testing.T) {
	var paid atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		paid.Add(1)
		assert.Equal(t, "Bearer tested-key", r.Header.Get("Authorization"))
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"endpoint is not supported","code":"unsupported_endpoint"}}`)
	})
	f.channel.Models = "gpt-4o,another-model"
	f.channel.Key = "untested-key\ntested-key"
	f.channel.ChannelInfo = model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2}
	require.NoError(t, model.DB.Save(&f.channel).Error)
	enableProtocolProbes(t, f)
	edit := gin.H{"channel_id": f.channel.Id, "model": "gpt-4o", "protocol": "chat", "strategy": "monitor", "auto_probe": true, "initial_probe_mode": "health_check", "probe_target": 4096, "key_index": 1}
	raw := f.request(t, http.MethodPost, CreateChannelCapability, 0, edit, true)
	id := int(gjson.GetBytes(raw, "data.id").Int())
	other := testedCapabilityRoute(&f.channel)
	other.perfModel = "another-model"
	other.protocol.KeyFingerprint = service.CapabilityKeyFingerprint("tested-key")
	offerSuccessfulChannelCheck(t.Context(), &f.channel, other)
	wrongKey := testedCapabilityRoute(&f.channel)
	wrongKey.protocol.KeyFingerprint = service.CapabilityKeyFingerprint("untested-key")
	offerSuccessfulChannelCheck(t.Context(), &f.channel, wrongKey)
	q := capabilityRuntime.probes.Load()
	q.wg.Wait()
	assert.Zero(t, paid.Load())
	check := testedCapabilityRoute(&f.channel)
	check.protocol.KeyFingerprint = service.CapabilityKeyFingerprint("tested-key")
	offerSuccessfulChannelCheck(t.Context(), &f.channel, check)
	q.wg.Wait()
	flushCapabilityObservations()
	assert.EqualValues(t, 1, paid.Load())
	saved, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.Equal(t, "rate_limited", saved.LastResult)
	assert.Zero(t, saved.FailedTokens)
	assert.Zero(t, saved.Samples+saved.UnknownSamples)
	raw = f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	assert.Equal(t, "ready", gjson.GetBytes(raw, "data.profiles.0.protocol_selection.status").String())
	assert.Equal(t, "health_check", gjson.GetBytes(raw, "data.history.0.protocol_source").String())
	assert.Equal(t, "chat", gjson.GetBytes(raw, "data.history.0.upstream_protocol").String())
	assert.NotContains(t, string(raw), "tested-key")
	f.assertBalancesUnchanged(t)
}

func TestCapabilityProtocolPrefersCompatibleOriginalPathWhenSeveralSucceeded(t *testing.T) {
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, protocolChatAnswer)
	})
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "chat", "monitor", 0)
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	for _, event := range []service.CapabilityProtocolEvent{
		{Ingress: "chat", UpstreamProtocol: "chat", Source: "relay", At: now - 1000},
		{Ingress: "responses", UpstreamProtocol: "responses", Source: "health_check", At: now},
	} {
		queueProtocolObservation(&p, &event)
	}
	flushCapabilityObservations()
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, true)
	capabilityRuntime.probes.Load().wg.Wait()
	probes, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, probes, 1)
	assert.False(t, probes[0].DiagnosticOnly)
	assert.Equal(t, "chat", probes[0].UpstreamProtocol)
	assert.Equal(t, "relay", probes[0].ProtocolSource)
	assert.EqualValues(t, 1, calls.Load())
}
