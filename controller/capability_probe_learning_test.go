package controller

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// The provider returns a clean STOP and a plausible total. Only the middle
// and tail remain visible above 8K, even though it bills every input token.
func TestCapabilityProbeHeadLossWithNormalUsage(t *testing.T) {
	var calls atomic.Int32
	markers := regexp.MustCompile(`(?:PREFIX|HEAD|MIDDLE|TAIL)=([0-9A-F]{12})`)
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		system := gjson.GetBytes(body, "systemInstruction.parts.0.text").Str
		user := gjson.GetBytes(body, "contents.0.parts.0.text").Str
		codes := markers.FindAllStringSubmatch(system+" "+user, -1)
		if !assert.Len(t, codes, 4) {
			return
		}
		text := fmt.Sprintf("%s %s %s %s", codes[0][1], codes[1][1], codes[2][1], codes[3][1])
		input := 636
		if len(body) > 8192 {
			input = 11007
			text = fmt.Sprintf("%s %s", codes[2][1], codes[3][1])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"%s"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":%d,"candidatesTokenCount":20,"totalTokenCount":%d}}`, text, input, input+20)
	})
	f.channel.Type, f.channel.Models, f.channel.ResponseTime = constant.ChannelTypeGemini, "gemini-4-carbon", 135490
	require.NoError(t, model.DB.Save(&f.channel).Error)
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "gemini", "monitor", 0)
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "probe_target": 11007}, true)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, true)
	capabilityRuntime.probes.Load().wg.Wait()
	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	probe := history[0]
	assert.Equal(t, "head_loss", probe.Result)
	assert.Greater(t, probe.TimeoutSeconds, 180, "slow successful health checks should allow longer than the standard long probe")
	assert.False(t, probe.Head || probe.Instruction)
	assert.True(t, probe.Middle && probe.Tail)
	assert.Equal(t, 636+11007+40, probe.Tokens)
	assert.EqualValues(t, 2, calls.Load())
	f.assertBalancesUnchanged(t)
}

func TestCapabilityProbeOutputOverrunStopsBeforeLongSample(t *testing.T) {
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"reasoning","thought":true}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":636,"candidatesTokenCount":1056,"thoughtsTokenCount":1024,"totalTokenCount":1692}}`)
	})
	f.channel.Type, f.channel.Models = constant.ChannelTypeGemini, "gemini-4-carbon"
	require.NoError(t, model.DB.Save(&f.channel).Error)
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "gemini", "monitor", 0)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, true)
	capabilityRuntime.probes.Load().wg.Wait()
	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "output_overrun", history[0].Result)
	assert.Equal(t, 1692, history[0].Tokens)
	assert.EqualValues(t, 1, calls.Load())
	f.assertBalancesUnchanged(t)
}

func TestCapabilityHealthStagesAndConfirmsRecovery(t *testing.T) {
	const start = int64(1_700_000_000)
	p := model.ChannelCapability{AutoProbe: true, ProbeTarget: 11264, InitialProbeMode: "health_check", Strategy: "auto"}
	require.True(t, p.NeedsHealthProbe(start))
	first := p.CapabilityProbeTarget("health_check")
	require.Less(t, first, p.ProbeTarget)
	applyCapabilityProbeResult(&p, model.CapabilityProbe{Result: "ok", Instruction: true, Reason: "health_check", Target: first, StartedAt: start}, first)
	p.LastProbeAt, p.LastResult = start, "ok"
	assert.False(t, p.NeedsHealthProbe(start+86400), "do not probe larger sizes without demand")
	p.DemandTokens = 11007
	require.True(t, p.NeedsHealthProbe(start+86400))
	require.Equal(t, p.ProbeTarget, p.CapabilityProbeTarget("health_check"))
	loss := model.CapabilityProbe{Result: "head_loss", Reason: "health_check", Target: p.ProbeTarget, StartedAt: start + 86400}
	applyCapabilityProbeResult(&p, loss, 0)
	p.LastProbeAt, p.LastResult = loss.StartedAt, loss.Result
	assert.Zero(t, service.CapabilityProtectionWindow(p), "one bad recall is not proof")
	require.True(t, p.NeedsHealthProbe(start+2*86400))
	loss.StartedAt += 86400
	applyCapabilityProbeResult(&p, loss, 0)
	p.LastProbeAt = loss.StartedAt
	require.Equal(t, first, service.CapabilityProtectionWindow(p))
	p.DemandTokens = 0
	assert.False(t, p.NeedsHealthProbe(p.LastProbeAt+7*86400), "idle routes must not spend a weekly budget")
	p.DemandTokens = 11007
	assert.False(t, p.NeedsHealthProbe(p.LastProbeAt+86400), "do not charge every health cycle")
	require.True(t, p.NeedsHealthProbe(p.LastProbeAt+7*86400))
	success := model.CapabilityProbe{Result: "ok", Instruction: true, Reason: "health_check", Target: p.ProbeTarget, StartedAt: p.LastProbeAt + 7*86400}
	applyCapabilityProbeResult(&p, success, p.ProbeTarget)
	p.LastProbeAt, p.LastResult = success.StartedAt, success.Result
	assert.Equal(t, first, service.CapabilityProtectionWindow(p), "a single win must not clear confirmed loss")
	require.True(t, p.NeedsHealthProbe(p.LastProbeAt+86400))
	success.StartedAt += 86400
	applyCapabilityProbeResult(&p, success, p.ProbeTarget)
	assert.Zero(t, service.CapabilityProtectionWindow(p))
	assert.Equal(t, p.ProbeTarget, p.ReliableTokens)
	assert.False(t, p.NeedsHealthProbe(success.StartedAt+86400))
}

func TestCapabilityHealthInstructionMissFindsLowerControl(t *testing.T) {
	p := model.ChannelCapability{AutoProbe: true, ProbeTarget: 8192, InitialProbeMode: "health_check", Strategy: "auto"}
	probe := model.CapabilityProbe{Result: "instruction", Reason: "health_check", Target: 8192, StartedAt: 1700000000}
	applyCapabilityProbeResult(&p, probe, 8192)
	probe.StartedAt += 86400
	applyCapabilityProbeResult(&p, probe, 8192)
	p.LastResult, p.LastProbeAt = probe.Result, probe.StartedAt
	assert.Zero(t, service.CapabilityProtectionWindow(p), "the 512 token control is not a usable window")
	assert.Zero(t, p.FailedTokens, "disobeyed instructions do not prove physical truncation")
	require.True(t, p.NeedsHealthProbe(probe.StartedAt+86400))
	lower := p.CapabilityProbeTarget("health_check")
	require.Greater(t, lower, 512)
	require.Less(t, lower, 8192)
	applyCapabilityProbeResult(&p, model.CapabilityProbe{Result: "ok", Instruction: true, Reason: "health_check", Target: lower, StartedAt: probe.StartedAt + 86400}, lower)
	assert.Equal(t, lower, service.CapabilityProtectionWindow(p))
	assert.Equal(t, 8192, p.VerifiedTokens, "all three content markers were recalled")
}

func TestCapabilityHealthTimeoutBackoffPersists(t *testing.T) {
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusGatewayTimeout)
	})
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "chat", "monitor", 0)
	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "initial_probe_mode": "health_check", "auto_probe": true, "probe_target": 8192}, true)
	offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
	capabilityRuntime.probes.Load().wg.Wait()
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	require.Equal(t, "timeout", p.LastResult)
	assert.Zero(t, p.FailedTokens)
	assert.Zero(t, p.ProbeMisses)
	assert.False(t, p.NeedsHealthProbe(p.LastProbeAt))
	require.True(t, p.NeedsHealthProbe(p.LastProbeAt+86400))
	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	retry, err := prepareCapabilitySample(t.Context(), &f.channel, p, 512)
	require.NoError(t, err)
	assert.Greater(t, retry.TimeoutSeconds, history[0].TimeoutSeconds)
	assert.EqualValues(t, 1, calls.Load(), "no immediate paid replay")
	for i := 1; i <= 2; i++ {
		timeout := model.CapabilityProbe{Result: "timeout", Reason: "health_check", Target: 8192, StartedAt: p.LastProbeAt + int64(i*86400)}
		applyCapabilityProbeResult(&p, timeout, 0)
	}
	assert.False(t, p.NeedsHealthProbe(p.LastProbeAt+365*86400), "repeated timeouts suspend automatic retries")
}

func TestCapabilityHealthUsesSuccessfulRequestLatency(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	enableProtocolProbes(t, f)
	profile, err := model.GetCapability(f.createProfile(t, "chat", "monitor", 0))
	require.NoError(t, err)
	event := service.CapabilityProtocolEvent{Source: "relay", UpstreamProtocol: "chat", Ingress: "chat", At: time.Now().Add(-time.Minute).UnixMilli(), DurationMS: 135490}
	require.True(t, service.RecordCapabilityProtocol(&profile, event))
	event.Source, event.At, event.DurationMS = "health_check", time.Now().UnixMilli(), 100
	job := capabilityProbeJob{reason: "health_check", check: &capabilityHealthEvidence{model: profile.Model, routeHash: profile.RouteHash, event: event}}
	plan, err := selectCapabilityBaseline(t.Context(), &f.channel, profile, job, nil)
	require.NoError(t, err)
	assert.Greater(t, plan.baseline.TimeoutSeconds, 180, "a fast greeting should not erase slow completion history")
}

func TestCapabilityHealthRetriesIncompleteGenerationWithoutLoweringWindow(t *testing.T) {
	var calls atomic.Int32
	markers := regexp.MustCompile(`(?:PREFIX|HEAD|MIDDLE|TAIL)=([0-9A-F]{12})`)
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			codes := markers.FindAllSubmatch(body, -1)
			if !assert.Len(t, codes, 4) {
				return
			}
			_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"content":"%s %s %s %s"},"finish_reason":"stop"}]}`, codes[0][1], codes[1][1], codes[2][1], codes[3][1])
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"reasoning_content":"thinking"},"finish_reason":"stop"}]}`)
	})
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "chat", "auto", 0)
	require.NoError(t, model.UpdateCapability(id, func(p *model.ChannelCapability) error {
		p.AutoProbe, p.InitialProbeMode, p.ProbeTarget = true, "health_check", 11264
		p.ProbeProtocol, p.LastResult, p.ProbeStep = "chat", "ok", 11264
		p.VerifiedTokens, p.ReliableTokens, p.DemandTokens = 8192, 8192, 11007
		return nil
	}))
	refreshCapabilityPolicies()
	offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
	capabilityRuntime.probes.Load().wg.Wait()
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	require.EqualValues(t, 2, calls.Load())
	assert.Equal(t, 8192, p.ReliableTokens)
	assert.Zero(t, p.ProbeMisses)
	assert.Zero(t, service.CapabilityProtectionWindow(p))
	assert.False(t, p.NeedsHealthProbe(p.LastProbeAt))
	require.True(t, p.NeedsHealthProbe(p.LastProbeAt+86400))
	assert.Equal(t, 11264, p.CapabilityProbeTarget("health_check"))
	f.assertBalancesUnchanged(t)
}

func TestCapabilityHealthRetryRequiresEvidence(t *testing.T) {
	const start = int64(1700000000)
	p := model.ChannelCapability{AutoProbe: true, InitialProbeMode: "health_check", ProbeTarget: 8192, LastProbeAt: start, LastResult: "error"}
	assert.False(t, p.NeedsHealthProbe(start+86400), "an ambiguous pre-upgrade error alone cannot authorize a new charge")
	p.DemandTokens = 11007
	assert.True(t, p.NeedsHealthProbe(start+86400), "new demand permits a fresh check after a legacy failure")
	p.ProbeProtocol = "chat"
	assert.False(t, p.NeedsHealthProbe(start+86400), "ordinary parameter and configuration failures are not retried")
	p.LastResult = "baseline"
	for i := 1; i <= 3; i++ {
		applyCapabilityProbeResult(&p, model.CapabilityProbe{Result: "baseline", Reason: "health_check", Target: 8192, StartedAt: start}, 0)
		assert.Equal(t, i < 3, p.NeedsHealthProbe(start+86400))
	}
	assert.Zero(t, p.ProbeMisses)
}

func TestCapabilityGeminiHealthGrowthReusesControlAndRetainsHeadLossOnOverrun(t *testing.T) {
	var short, medium, long atomic.Int32
	markers := regexp.MustCompile(`(?:PREFIX|HEAD|MIDDLE|TAIL)=([0-9A-F]{12})`)
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
			return
		}
		system := gjson.GetBytes(body, "systemInstruction.parts.0.text").Str
		user := gjson.GetBytes(body, "contents.0.parts.0.text").Str
		codes := markers.FindAllStringSubmatch(system+" "+user, -1)
		if !assert.Len(t, codes, 4) {
			return
		}
		text := fmt.Sprintf("%s %s %s %s", codes[0][1], codes[1][1], codes[2][1], codes[3][1])
		input, output, thoughts := 636, 36, 64
		switch {
		case len(user) < 8192:
			short.Add(1)
		case strings.Count(user, " ") < 10000:
			medium.Add(1)
			input = 8192
		default:
			input = 11001
			text = fmt.Sprintf("? ? %s %s", codes[2][1], codes[3][1])
			if long.Add(1) == 2 {
				text = "? ? ? " + codes[3][1]
				output, thoughts = 652, 632
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"%s"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":%d,"candidatesTokenCount":%d,"thoughtsTokenCount":%d,"totalTokenCount":%d}}`, text, input, output, thoughts, input+output+thoughts)
	})
	f.channel.Type, f.channel.Models = constant.ChannelTypeGemini, "gemini-4-carbon"
	require.NoError(t, model.DB.Save(&f.channel).Error)
	setupCapabilityQueue(t)
	var discovery geminiCapabilityDiscovery
	discovery.scan(t.Context())
	// Simulate three eligible health checks on different UTC days with real
	// reservations, without disabling cooldown or altering the daily budget.
	for round := range 3 {
		refreshCapabilityPolicies()
		offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
		capabilityRuntime.probes.Load().wg.Wait()
		history, err := model.RecentCapabilityProbes()
		require.NoError(t, err)
		require.Len(t, history, round+1)
		probe := history[0]
		saved, err := model.GetCapability(probe.ProfileID)
		require.NoError(t, err)
		require.Equal(t, 8192, saved.ReliableTokens)
		switch round {
		case 0:
			require.Equal(t, "ok", probe.Result)
			assert.EqualValues(t, 1, medium.Load())
			assert.EqualValues(t, 1, short.Load())
		case 1:
			require.Equal(t, "head_loss", probe.Result)
			assert.EqualValues(t, 1, short.Load(), "a known lower point already passed on this wire")
			assert.Equal(t, 11101, probe.Tokens)
			assert.Zero(t, service.CapabilityProtectionWindow(saved), "one loss cannot impose a window")
		case 2:
			assert.Equal(t, "output_overrun", probe.Result)
			assert.True(t, probe.Tail)
			assert.False(t, probe.Instruction || probe.Head || probe.Middle)
			assert.Equal(t, 736+11001+652+632, probe.Tokens)
			assert.EqualValues(t, 2, short.Load(), "a disputed check requires a fresh short control")
			assert.Equal(t, 8192, service.CapabilityProtectionWindow(saved), "a completed loss still counts while spending is suspended")
			assert.False(t, saved.NeedsHealthProbe(probe.StartedAt+60*86400))
			continue
		}
		past := probe.StartedAt - int64(3-round)*86400
		require.NoError(t, model.DB.Model(&probe).Updates(map[string]any{"started_at": past, "finished_at": past + 1}).Error)
		require.NoError(t, model.DB.Model(&saved).Updates(map[string]any{"last_probe_at": past, "demand_tokens": 11001}).Error)
	}
	f.assertBalancesUnchanged(t)
}

func TestCapabilityProbeIncompleteUsageRetainsHigherCost(t *testing.T) {
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"reasoning","thought":true}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3000,"thoughtsTokenCount":20,"totalTokenCount":3020}}`)
	})
	f.channel.Type, f.channel.Models = constant.ChannelTypeGemini, "gemini-4-carbon"
	require.NoError(t, model.DB.Save(&f.channel).Error)
	enableProtocolProbes(t, f)
	id := f.createProfile(t, "gemini", "monitor", 0)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, true)
	capabilityRuntime.probes.Load().wg.Wait()
	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "upstream_error", history[0].Result)
	assert.Equal(t, 3020, history[0].Tokens)
	f.assertBalancesUnchanged(t)
}

func TestCapabilityRecoveryRequiresLongerEvidence(t *testing.T) {
	p := model.ChannelCapability{AutoProbe: true, ProbeTarget: 11264, InitialProbeMode: "health_check", Strategy: "auto",
		ProbeBoundary: 11264, ProbeMisses: 2, ReliableTokens: 8192, FailedTokens: 11264, VerifiedTokens: 8192}
	probe := model.CapabilityProbe{Result: "ok", Reason: "health_check", Target: 11264, Instruction: true, StartedAt: 1700000000}
	applyCapabilityProbeResult(&p, probe, 11250)
	require.Equal(t, 8192, service.CapabilityProtectionWindow(p))
	probe.StartedAt += 86400
	for _, reported := range []int{7200, 8193, 8193} {
		applyCapabilityProbeResult(&p, probe, reported)
		assert.Equal(t, 8192, service.CapabilityProtectionWindow(p), "a counter near the known good length cannot confirm recovery at 11K")
		probe.StartedAt += 86400 * 7
	}
	probe.StartedAt += 86400 * 7
	applyCapabilityProbeResult(&p, probe, 11250)
	assert.Equal(t, 8192, service.CapabilityProtectionWindow(p), "conflicting reports break the recovery sequence")
}

func TestCapabilityProbeAdditionalInputDoesNotTripOutputBreaker(t *testing.T) {
	markers := capabilityMarkers{prefix: "ROOT", head: "A", middle: "B", tail: "C"}
	result := markers.evaluate("gemini", []byte(`{"candidates":[{"content":{"parts":[{"text":"ROOT A B C"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"toolUsePromptTokenCount":100,"candidatesTokenCount":60,"thoughtsTokenCount":50,"totalTokenCount":260}}`), 128)
	assert.Equal(t, "ok", result.Status)
	assert.Equal(t, 200, result.InputTokens)
	assert.Equal(t, 260, result.Tokens)
}
