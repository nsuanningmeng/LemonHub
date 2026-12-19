package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCapabilityAutoProtectTrimAndVersionedReset(t *testing.T) {
	var requests atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.NotContains(t, string(body), "discard")
		assert.Contains(t, string(body), "preserve")
		assert.Contains(t, string(body), "latest")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":2,"total_tokens":32}}`)
	})
	setupCapabilityQueue(t)
	constant.CountToken = true
	id := f.createProfile(t, "chat", "auto", 0)
	now := time.Now().Unix()
	require.NoError(t, model.UpdateCapability(id, func(p *model.ChannelCapability) error {
		p.ReliableTokens, p.ProbeBoundary, p.ProbeMisses = 256, 512, 2
		p.ProbeCount, p.ProbeTokens = 2, 1300
		p.Quality.Empty = 1
		p.ProbeProtocol = "chat"
		return nil
	}))
	require.NoError(t, model.DB.Model(&model.ChannelCapability{}).Where("id = ?", id).UpdateColumn("last_probe_at", now-1).Error)
	refreshCapabilityPolicies()
	body := fmt.Sprintf(`{"model":"gpt-4o","max_tokens":64,"messages":[{"role":"system","content":"preserve"},{"role":"user","content":"%s"},{"role":"assistant","content":"discard too"},{"role":"user","content":"latest"}]}`, strings.Repeat("discard ", 500))
	rec, _ := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", body, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.EqualValues(t, 1, requests.Load())
	flushCapabilityObservations()
	view := gjson.GetBytes(f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true), "data.profiles.0")
	assert.Equal(t, "trim", view.Get("protection_action").String())
	assert.Equal(t, "confirmed_loss", view.Get("protection_reason").String())
	assert.Positive(t, view.Get("protection_at").Int())
	assert.EqualValues(t, 256, view.Get("effective_tokens").Int())
	assert.EqualValues(t, 1, view.Get("quality.empty").Int())
	assert.Zero(t, view.Get("samples").Int()+view.Get("unknown_samples").Int())
	version := view.Get("config_version").Int()
	f.request(t, http.MethodPost, ResetChannelCapability, id, gin.H{"config_version": version + 1}, false)
	require.NoError(t, model.DB.Model(&model.ChannelCapability{}).Where("id = ?", id).Updates(map[string]any{"running_probe_id": 44, "running_until": now + 600}).Error)
	f.request(t, http.MethodPost, ResetChannelCapability, id, gin.H{"config_version": version}, false)
	require.NoError(t, model.DB.Model(&model.ChannelCapability{}).Where("id = ?", id).UpdateColumn("running_until", now-1).Error)
	f.request(t, http.MethodPost, ResetChannelCapability, id, gin.H{"config_version": version}, true)
	queueCapabilityObservation(service.CapabilityObservation{ProfileID: id, Version: version, At: now, Failure: "empty"})
	flushCapabilityObservations()
	row, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.Zero(t, row.Quality.Empty)
	assert.Zero(t, row.ReliableTokens)
	assert.True(t, row.NeedsInitialProbe())
	assert.Empty(t, row.ProtectionAction)
	assert.Equal(t, "auto", row.Strategy)
	assert.EqualValues(t, 1300, row.ProbeTokens)
	assert.Equal(t, now-1, row.LastProbeAt)
}

func TestCapabilityFailureQualityIsolatedFromEvidenceAndCharges(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 10
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+`{"candidates":[{"content":{"parts":[{"thought":true,"text":"PRIVATE_TEXT"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":22125,"candidatesTokenCount":1056,"thoughtsTokenCount":1024,"totalTokenCount":23181}}`+"\n\n")
	})
	setupCapabilityQueue(t)
	f.channel.Type = constant.ChannelTypeGemini
	require.NoError(t, model.DB.Save(&f.channel).Error)
	id := f.createProfile(t, "chat", "auto", 0)
	rec, _ := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", `{"model":"gpt-4o","messages":[{"role":"user","content":"question"}],"stream":true,"max_tokens":768}`, types.RelayFormatOpenAI)
	require.EqualValues(t, 1, calls.Load())
	assert.NotContains(t, rec.Body.String(), "[DONE]")
	assert.Contains(t, rec.Body.String(), `"error"`)
	flushCapabilityObservations()
	require.NoError(t, service.WaitBillingRefunds(t.Context()))
	f.assertBalancesUnchanged(t)
	row, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, row.Quality.ReasoningOnly)
	assert.EqualValues(t, 1, row.Quality.OutputOverrun)
	assert.Zero(t, row.Samples)
	assert.Empty(t, row.ProtocolData)
	assert.Empty(t, row.BehaviorData)
}

func TestCapabilityAdminToolStrategyScope(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	require.NoError(t, model.DB.AutoMigrate(&model.ToolCompatibility{}))
	key := strings.Repeat("a", 64)
	require.NoError(t, model.DB.Create(&model.ToolCompatibility{ChannelID: f.channel.Id, CacheKey: key, UpstreamModel: "provider", ProbeID: "private-lease", Strategy: "repair"}).Error)
	call := func(id int, method string, body any) gjson.Result {
		data, err := common.Marshal(body)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, "/api/channel/capabilities/tools/"+strconv.Itoa(id), strings.NewReader(string(data)))
		c.AddParam("channel_id", strconv.Itoa(id))
		if method == http.MethodGet {
			ListChannelToolStrategies(c)
		} else {
			SetChannelToolStrategy(c)
		}
		assert.NotContains(t, w.Body.String(), "private-lease")
		assert.NotContains(t, w.Body.String(), f.channel.Key)
		return gjson.Parse(w.Body.String())
	}
	update := gin.H{"cache_key": key, "strategy": "prompt"}
	assert.False(t, call(f.channel.Id+1, http.MethodPost, update).Get("success").Bool())
	assert.True(t, call(f.channel.Id, http.MethodPost, update).Get("success").Bool())
	got := call(f.channel.Id, http.MethodGet, nil).Get("data.strategies.0")
	assert.True(t, got.Get("locked").Bool())
	assert.Equal(t, "prompt", got.Get("strategy").String())
	update["strategy"] = "reset"
	// A second administrator may have changed only the lock or only the
	// strategy while this administrator was reviewing the reset dialog.
	update["expected_strategy"] = "prompt"
	assert.False(t, call(f.channel.Id, http.MethodPost, update).Get("success").Bool())
	update["expected_locked"] = false
	assert.False(t, call(f.channel.Id, http.MethodPost, update).Get("success").Bool())
	update["expected_locked"], update["expected_strategy"] = true, "repair"
	assert.False(t, call(f.channel.Id, http.MethodPost, update).Get("success").Bool())
	got = call(f.channel.Id, http.MethodGet, nil).Get("data.strategies.0")
	assert.True(t, got.Get("locked").Bool())
	assert.Equal(t, "prompt", got.Get("strategy").String())
	update["expected_strategy"] = "prompt"
	assert.True(t, call(f.channel.Id, http.MethodPost, update).Get("success").Bool())
	assert.Empty(t, call(f.channel.Id, http.MethodGet, nil).Get("data.strategies").Array())
}

func TestCapabilityConvertedDemandDoesNotInventSuccess(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	setupCapabilityQueue(t)
	f.channel.Type = constant.ChannelTypeGemini
	require.NoError(t, model.DB.Save(&f.channel).Error)
	var discovery geminiCapabilityDiscovery
	discovery.scan(t.Context())
	refreshCapabilityPolicies()
	route := capabilityRoute{channel: f.channel.Id, model: f.channel.Models, protocol: "gemini"}
	snapshot := capabilityRuntime.snapshot.Load()
	require.NotNil(t, snapshot)
	native := snapshot.profiles[route]
	require.NotNil(t, native)
	require.NoError(t, model.UpdateCapability(native.ID, func(p *model.ChannelCapability) error {
		p.ProbeProtocol, p.ProbeStep, p.LastResult, p.ReliableTokens = "gemini", p.ProbeTarget, "ok", 8192
		return nil
	}))
	route.protocol = "chat"
	peer := snapshot.geminiConversion(route)
	require.NotNil(t, peer)
	peer.Identity = capabilityIdentity(peer)
	now := time.Now()
	event := service.CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "gemini", At: now.UnixMilli(), Source: "relay", Stream: true}
	require.True(t, service.RecordCapabilityProtocol(peer, event))
	require.NoError(t, model.EnsureGeminiCapabilities(t.Context(), []model.ChannelCapability{*peer}))
	refreshCapabilityPolicies()
	snapshot = capabilityRuntime.snapshot.Load()
	peer = snapshot.profiles[route]
	require.NotNil(t, peer)
	assert.Equal(t, 8192, peer.ReliableTokens)
	assert.Equal(t, "chat", snapshot.healthRoutes[capabilityHealthRoute{f.channel.Id, f.channel.Models, true}].Ingress)
	assert.Empty(t, snapshot.healthRoutes[capabilityHealthRoute{f.channel.Id, f.channel.Models, false}].Ingress)
	info := &relaycommon.RelayInfo{IsStream: true, CapabilityInput: new(int)}
	info.SetEstimatePromptTokens(22125)
	apiErr := info.MarkResponseFailure("reasoning_only", nil)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	observeCapabilityAttempt(c, info, peer, apiErr, nil, nil)
	flushCapabilityObservations()
	updated, err := model.GetCapability(native.ID)
	require.NoError(t, err)
	assert.Equal(t, 22125, updated.DemandTokens)
	assert.True(t, updated.NeedsHealthProbe(now.Unix()))
	assert.Zero(t, updated.Samples)
	assert.Zero(t, updated.Quality.ReasoningOnly)
	assert.Empty(t, updated.ProtocolData)
	observed, err := model.GetCapability(peer.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, observed.Quality.ReasoningOnly)
	assert.Zero(t, observed.ReliableTokens)
	assert.Zero(t, observed.ProbeCount)
	ledger, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	assert.Empty(t, ledger)
}

func TestCapabilityAutoReminderRespectsAdminOverrides(t *testing.T) {
	f := setupCapabilityFixture(t, nil)
	setupCapabilityQueue(t)
	id := f.createProfile(t, "chat", "auto", 0)
	require.NoError(t, model.UpdateCapability(id, func(p *model.ChannelCapability) error {
		p.DeclineTokens, p.DeclineUntil = 8192, time.Now().Unix()+3600
		return nil
	}))
	refreshCapabilityPolicies()
	for _, tc := range []struct {
		prompt    string
		overrides map[string]any
		want      int
	}{
		{"", nil, 3}, {"请用中文回复。", nil, 2}, {"", map[string]any{"messages": []string{}}, 2},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{SystemPrompt: tc.prompt, SystemPromptOverride: true})
		common.SetContextKey(c, constant.ContextKeyChannelParamOverride, tc.overrides)
		req := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "system", Content: "Always answer in English."}, {Role: "user", Content: "hello"}}}
		info := &relaycommon.RelayInfo{Request: req, OriginModelName: f.channel.Models, RelayMode: relayconstant.RelayModeChatCompletions}
		info.SetEstimatePromptTokens(11007)
		_, _, apiErr := checkCapabilityAttempt(c, info, &f.channel)
		require.Nil(t, apiErr)
		assert.Len(t, info.Request.(*dto.GeneralOpenAIRequest).Messages, tc.want)
		assert.Len(t, req.Messages, 2)
	}
}

func TestCapabilityHealthReusesConvertedResponsesWire(t *testing.T) {
	var calls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v1/responses", r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "hi", gjson.GetBytes(raw, "input.0.content").String())
		assert.Positive(t, gjson.GetBytes(raw, "max_output_tokens").Int())
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"resp_check","model":"gpt-4o","object":"response","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":8,"output_tokens":2,"total_tokens":10}}`)
	})
	setupCapabilityQueue(t)
	settings := model_setting.GetGlobalSettings()
	previous := settings.ChatCompletionsToResponsesPolicy
	t.Cleanup(func() { settings.ChatCompletionsToResponsesPolicy = previous })
	settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{Enabled: true, AllChannels: true, ModelPatterns: []string{"^gpt-4o$"}}
	id := f.createProfile(t, "chat", "monitor", 0)
	require.NoError(t, model.UpdateCapability(id, func(p *model.ChannelCapability) error {
		service.RecordCapabilityProtocol(p, service.CapabilityProtocolEvent{At: time.Now().UnixMilli(), Source: "relay", Ingress: "chat", UpstreamProtocol: "responses"})
		return nil
	}))
	refreshCapabilityPolicies()
	result := testChannel(t.Context(), &f.channel, f.user.Id, f.channel.Models, "", false)
	require.NoError(t, result.localErr)
	require.Nil(t, result.newAPIError)
	assert.EqualValues(t, 1, calls.Load())
}
