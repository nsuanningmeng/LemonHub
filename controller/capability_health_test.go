package controller

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testedCapabilityRoute(ch *model.Channel) testResult {
	name := ch.GetModels()[0]
	if ch.TestModel != nil {
		name = *ch.TestModel
	}
	protocol := "chat"
	if ch.Type == constant.ChannelTypeGemini {
		protocol = "gemini"
	}
	return testResult{perfModel: name, protocol: &service.CapabilityProtocolEvent{Ingress: protocol, UpstreamProtocol: protocol, Source: "health_check", At: time.Now().UnixMilli()}}
}

// Hold the synthetic request open until both a normal relay and another
// ordinary test have completed. This tests ordering without latency thresholds.
func TestCapabilityHealthCheckIndependentFromUserTraffic(t *testing.T) {
	var paid, normal atomic.Int32
	var reject atomic.Bool
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if bytes.Contains(body, []byte("PREFIX=")) {
			assert.NotContains(t, string(body), "PRIVATE_INPUT")
			if paid.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		} else {
			normal.Add(1)
			if reject.Load() {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"message":"test failed","type":"rate_limit_error"}}`)
				return
			}
		}
		_, _ = io.WriteString(w, `{"id":"answer","model":"gpt-4o","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":48,"completion_tokens":1,"total_tokens":49}}`)
	})
	setupCapabilityQueue(t)
	t.Cleanup(unblock)
	settings := model.DefaultCapabilitySettings()
	settings.ProbesEnabled = true
	settings.DailyTokens, settings.ChannelDailyTokens = 10000, 10000
	f.request(t, http.MethodPut, SaveCapabilitySettings, 0, settings, true)
	id := f.createProfile(t, "chat", "monitor", 0)
	edit := gin.H{"strategy": "monitor", "probe_target": 4096, "auto_probe": true, "initial_probe_mode": "unknown", "behavior_mode": "off"}
	f.request(t, http.MethodPut, UpdateChannelCapability, id, edit, false)
	edit["initial_probe_mode"] = "health_check"
	f.request(t, http.MethodPut, UpdateChannelCapability, id, edit, true)
	delete(edit, "initial_probe_mode")
	f.request(t, http.MethodPut, UpdateChannelCapability, id, edit, true)
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	require.Equal(t, "health_check", p.InitialProbeMode, "old clients must preserve the trigger")
	const input = `{"model":"gpt-4o","messages":[{"role":"user","content":"PRIVATE_INPUT"}]}`
	response, _ := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", input, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	flushCapabilityObservations()
	probes := capabilityRuntime.probes.Load()
	probes.wg.Wait()
	p, err = model.GetCapability(id)
	require.NoError(t, err)
	require.EqualValues(t, 1, p.Samples+p.UnknownSamples)
	require.Zero(t, paid.Load(), "first user request must never initialize this profile")

	summary := testChannelForHealthCheck(t.Context(), &f.channel, f.user.Id, false, 100000)
	require.Equal(t, 1, summary.Succeeded)
	probes.wg.Wait()
	require.Zero(t, paid.Load(), "a manual batch lacking sensitive write permission cannot trigger paid work")
	ctx := context.WithValue(t.Context(), capabilityHealthPermission{}, true)
	reject.Store(true)
	summary = testChannelForHealthCheck(ctx, &f.channel, f.user.Id, false, 100000)
	require.Equal(t, 1, summary.Failed)
	probes.wg.Wait()
	require.Zero(t, paid.Load(), "unhealthy channels must not get more work")
	reject.Store(false)
	summary = testChannelForHealthCheck(ctx, &f.channel, f.user.Id, false, 100000)
	require.Equal(t, 1, summary.Succeeded)
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("synthetic baseline never dispatched")
	}
	// Even with the paid request blocked, ordinary calls can finish.
	response, _ = runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", input, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"content":"ok"`)
	summary = testChannelForHealthCheck(ctx, &f.channel, f.user.Id, false, 100000)
	require.Equal(t, 1, summary.Succeeded)
	require.EqualValues(t, 6, normal.Load())
	unblock()
	probes.wg.Wait()
	offerSuccessfulChannelCheck(ctx, &f.channel, testedCapabilityRoute(&f.channel))
	probes.wg.Wait()
	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "health_check", history[0].Reason)
	assert.Equal(t, "baseline", history[0].Result)
	assert.EqualValues(t, 1, paid.Load())
}

func TestCapabilityHealthCheckRevalidatesConsentAndExclusions(t *testing.T) {
	var requests atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	})
	setupCapabilityQueue(t)
	q := capabilityRuntime.probes.Load()
	id := f.createProfile(t, "chat", "monitor", 0)
	settings := model.DefaultCapabilitySettings()
	settings.ProbesEnabled = true
	settings.DailyTokens, settings.ChannelDailyTokens = 10000, 10000
	f.request(t, http.MethodPut, SaveCapabilitySettings, 0, settings, true)
	edit := gin.H{"strategy": "monitor", "probe_target": 4096, "auto_probe": true, "initial_probe_mode": "health_check"}
	f.request(t, http.MethodPut, UpdateChannelCapability, id, edit, true)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	offerSuccessfulChannelCheck(cancelled, &f.channel, testedCapabilityRoute(&f.channel))
	q.wg.Wait()
	require.Zero(t, requests.Load())

	// Simulate another profile holding the single paid slot while this
	// check is accepted. Editing the profile must invalidate queued work.
	q.slot <- struct{}{}
	free := sync.OnceFunc(func() { <-q.slot })
	t.Cleanup(free)
	offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
	edit["auto_probe"] = false
	f.request(t, http.MethodPut, UpdateChannelCapability, id, edit, true)
	free()
	q.wg.Wait()
	require.Zero(t, requests.Load())

	config := f.channel.GetSetting()
	config.AutoTestDisabled = true
	f.channel.SetSetting(config)
	require.NoError(t, model.DB.Save(&f.channel).Error)
	edit["auto_probe"] = true
	f.request(t, http.MethodPut, UpdateChannelCapability, id, edit, true)
	offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
	q.wg.Wait()
	require.Zero(t, requests.Load())
	records, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Empty(t, records, "skipping a probe must not spend budget or start a cooldown")
	config.AutoTestDisabled = false
	f.channel.SetSetting(config)
	require.NoError(t, model.DB.Save(&f.channel).Error)
	f.request(t, http.MethodPut, UpdateChannelCapability, id, edit, true)
	offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
	q.wg.Wait()
	require.EqualValues(t, 1, requests.Load(), "a corrected profile can initialize on its next successful check")
}
