package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCapabilityGeminiDefaultProbeUsesNativeProtocolOnce(t *testing.T) {
	var requests atomic.Int32
	markers := regexp.MustCompile(`(?:PREFIX|HEAD|MIDDLE|TAIL)=([0-9A-F]{12})`)
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls := requests.Add(1)
		assert.True(t, strings.HasSuffix(r.URL.Path, "/models/gemini-2.5-flash:generateContent"), r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		wire := gjson.ParseBytes(body)
		prompt := wire.Get("systemInstruction.parts.0.text").String() + " " + wire.Get("contents.0.parts.0.text").String()
		codes := markers.FindAllStringSubmatch(prompt, -1)
		if !assert.Len(t, codes, 4) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		input := 512
		if calls == 2 {
			input = 8192
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"%s %s %s %s"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":%d,"candidatesTokenCount":16,"totalTokenCount":%d}}`, codes[0][1], codes[1][1], codes[2][1], codes[3][1], input, input+16)
	})
	setupCapabilityQueue(t)
	other := f
	other.channel.Models = "gemini-2.5-flash"
	require.NoError(t, model.DB.Save(&other.channel).Error)
	otherID := other.createProfile(t, "chat", "monitor", 0)
	// Simulate a newly created channel followed immediately by a successful
	// authorized test, before the next periodic refresh.
	f.channel.Id = 0
	f.channel.Type = constant.ChannelTypeGemini
	f.channel.Models = "alias,gemini-embedding-001,image-alias,cycle"
	f.channel.ModelMapping = common.GetPointer(`{"alias":"chain","chain":"gemini-2.5-flash","image-alias":"gemini-2.5-flash-image","cycle":"other","other":"cycle"}`)
	require.NoError(t, model.DB.Create(&f.channel).Error)
	notifyGeminiChannel(f.channel.Id, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	offerSuccessfulChannelCheck(ctx, &f.channel, testedCapabilityRoute(&f.channel))
	observer := capabilityRuntime.observer.Load()
	observer.discoverGeminiChannels(t.Context())
	probes := capabilityRuntime.probes.Load()
	probes.wg.Wait()
	require.Zero(t, requests.Load())
	list := gjson.ParseBytes(f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)).Get("data")
	assert.True(t, list.Get("settings.gemini_defaults").Bool())
	assert.True(t, list.Get("settings.gemini_only").Bool())
	assert.True(t, list.Get("settings.probes_enabled").Bool())
	require.Len(t, list.Get("profiles").Array(), 2)
	native := list.Get("profiles.0")
	assert.True(t, native.Get("gemini_default").Bool())
	assert.True(t, native.Get("gemini_channel").Bool())
	assert.True(t, native.Get("auto_probe").Bool())
	assert.False(t, native.Get("behavior_retest").Bool())
	assert.Equal(t, "monitor", native.Get("strategy").String())
	assert.Equal(t, "alias", native.Get("model").String())
	assert.Equal(t, "gemini-2.5-flash", native.Get("upstream_model").String())
	assert.Equal(t, "gemini", native.Get("protocol").String())
	assert.Equal(t, "health_check", native.Get("initial_probe_mode").String())
	assert.EqualValues(t, 128, native.Get("probe_output_limit").Int())
	assert.False(t, list.Get("profiles.1.gemini_channel").Bool())
	other.request(t, http.MethodPost, ProbeChannelCapability, otherID, nil, false)
	offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
	probes.wg.Wait()
	offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
	probes.wg.Wait()
	assert.EqualValues(t, 2, requests.Load())
	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "ok", history[0].Result)
	assert.Equal(t, "health_check", history[0].Reason)
	assert.Equal(t, 8736, history[0].Tokens)
	assert.Equal(t, f.channel.Id, history[0].ChannelID)
	f.assertBalancesUnchanged(t)
}

func TestCapabilityGeminiDefaultsPreserveAdministrativeChoices(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	setupCapabilityQueue(t)
	f.channel.Models, f.channel.Type = "gemini-2.5-pro", constant.ChannelTypeGemini
	require.NoError(t, model.DB.Save(&f.channel).Error)
	var d geminiCapabilityDiscovery
	d.scan(t.Context())
	refreshCapabilityPolicies()
	raw := f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	p := gjson.GetBytes(raw, "data.profiles.0")
	require.EqualValues(t, 256, p.Get("probe_output_limit").Int())
	id := int(p.Get("id").Int())
	// A legacy client may lower budgets but cannot lift the scope restriction.
	settings := gin.H{"enabled": true, "probes_enabled": false, "daily_tokens": 0, "channel_daily_tokens": 0, "cooldown_hours": 36, "anomaly_threshold": 4}
	saved := f.request(t, http.MethodPut, SaveCapabilitySettings, 0, settings, true)
	assert.True(t, gjson.GetBytes(saved, "data.gemini_only").Bool())
	assert.True(t, gjson.GetBytes(saved, "data.gemini_defaults").Bool())
	edit := gin.H{"strategy": "monitor", "probe_target": 4096, "auto_probe": false, "behavior_mode": "off"}
	updated := f.request(t, http.MethodPut, UpdateChannelCapability, id, edit, true)
	assert.False(t, gjson.GetBytes(updated, "data.gemini_default").Bool())
	assert.True(t, gjson.GetBytes(updated, "data.gemini_channel").Bool())
	d.scan(t.Context())
	profile, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.False(t, profile.AutoProbe)
	assert.Equal(t, "off", profile.BehaviorMode)
	f.request(t, http.MethodDelete, DeleteChannelCapability, id, nil, true)
	d.scan(t.Context())
	rows, err := model.ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Empty(t, rows)
	settings["gemini_defaults"] = false
	settings["gemini_only"] = false
	f.request(t, http.MethodPut, SaveCapabilitySettings, 0, settings, true)
	f.channel.Models = "gemini-2.5-flash"
	require.NoError(t, model.DB.Save(&f.channel).Error)
	d.scan(t.Context())
	raw = f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	assert.False(t, gjson.GetBytes(raw, "data.settings.gemini_defaults").Bool())
	assert.False(t, gjson.GetBytes(raw, "data.settings.gemini_only").Bool())
	assert.Empty(t, gjson.GetBytes(raw, "data.profiles").Array())
}

func TestCapabilityGeminiKeyRotationKeepsSpendAndCooldown(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	setupCapabilityQueue(t)
	f.channel.Models, f.channel.Type = "gemini-2.5-flash", constant.ChannelTypeGemini
	require.NoError(t, model.DB.Save(&f.channel).Error)
	var discovery geminiCapabilityDiscovery
	discovery.scan(t.Context())
	rows, err := model.ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	original := rows[0]
	probe, err := model.ReserveCapabilityProbe(original.ID, "health_check", 12000, original.ConfigVersion, original.ProbeTarget)
	require.NoError(t, err)
	probe.Result, probe.Tokens = "ok", 9000
	require.NoError(t, model.FinishCapabilityProbe(probe, func(p *model.ChannelCapability) {
		p.VerifiedTokens, p.InstructionTokens, p.Samples = 8192, 8192, 5
		p.BehaviorData = "prior observations"
	}))
	f.channel.Key = "replacement"
	require.NoError(t, model.DB.Save(&f.channel).Error)
	notifyGeminiChannel(f.channel.Id, nil)
	capabilityRuntime.observer.Load().discoverGeminiChannels(t.Context())
	after, err := model.GetCapability(original.ID)
	require.NoError(t, err)
	assert.NotEqual(t, original.RouteHash, after.RouteHash)
	assert.Greater(t, after.ConfigVersion, original.ConfigVersion)
	assert.Equal(t, probe.StartedAt, after.LastProbeAt)
	assert.EqualValues(t, 9000, after.ProbeTokens)
	assert.Zero(t, after.VerifiedTokens)
	assert.Zero(t, after.Samples)
	assert.Empty(t, after.BehaviorData)
	_, err = model.ReserveCapabilityProbe(after.ID, "health_check", 12000, after.ConfigVersion, after.ProbeTarget)
	require.ErrorIs(t, err, model.ErrCapabilityCooldown)
}

func TestCapabilityGeminiPrioritizesConfiguredHealthModel(t *testing.T) {
	var requests atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		assert.True(t, strings.HasSuffix(r.URL.Path, "/models/gemini-2.5-flash:generateContent"), r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":512,"candidatesTokenCount":1,"totalTokenCount":513}}`)
	})
	f.channel.Type = constant.ChannelTypeGemini
	f.channel.Models = "gemini-2.5-pro,gemini-2.5-flash,gemini-2.5-flash-lite"
	f.channel.TestModel = common.GetPointer("gemini-2.5-flash")
	require.NoError(t, model.DB.Save(&f.channel).Error)
	t.Cleanup(StartChannelCapabilities())
	offerSuccessfulChannelCheck(t.Context(), &f.channel, testedCapabilityRoute(&f.channel))
	capabilityRuntime.probes.Load().wg.Wait()
	records, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, "baseline", records[0].Result)
	assert.EqualValues(t, 1, requests.Load(), "a failed baseline must stop before the long request")
}
