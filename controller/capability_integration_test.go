package controller

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type capabilityFixture struct {
	user    model.User
	token   model.Token
	channel model.Channel
}

func setupCapabilityFixture(t *testing.T, handler http.HandlerFunc) capabilityFixture {
	t.Helper()
	db, user, token, _ := mediaConversionBillingFixture(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelCapability{}, &model.CapabilitySettings{}, &model.CapabilityProbe{}))
	fetch := system_setting.GetFetchSetting()
	old := *fetch
	t.Cleanup(func() { *fetch = old })
	*fetch = system_setting.FetchSetting{EnableSSRFProtection: true, AllowPrivateIp: true, AllowedPorts: []string{"1-65535"}}
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	channel := model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "long context", Key: "PRIVATE_PROVIDER_KEY",
		OpenAIOrganization: common.GetPointer("primary-org"),
		BaseURL:            &upstream.URL, Status: common.ChannelStatusEnabled, Models: "gpt-4o", Group: "default",
	}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: channel.Group, Model: channel.Models, ChannelId: channel.Id, Enabled: true}).Error)
	return capabilityFixture{user: user, token: token, channel: channel}
}

func (f capabilityFixture) request(t *testing.T, method string, handler gin.HandlerFunc, profileID int, payload any, wantSuccess bool) []byte {
	t.Helper()
	raw, err := common.Marshal(payload)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("id", f.user.Id)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(method, "/api/channel/capabilities", bytes.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	if profileID != 0 {
		c.AddParam("id", strconv.Itoa(profileID))
	}
	defer common.CleanupBodyStorage(c)
	handler(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var result struct {
		Success *bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	require.NotNil(t, result.Success)
	require.Equal(t, wantSuccess, *result.Success, w.Body.String())
	assert.NotContains(t, w.Body.String(), f.channel.Key)
	return w.Body.Bytes()
}

func (f capabilityFixture) createProfile(t *testing.T, protocol, strategy string, limit int) int {
	t.Helper()
	profile := gin.H{
		"channel_id": f.channel.Id, "model": f.channel.Models, "protocol": protocol,
		"probe_target": 4096, "strategy": strategy, "context_limit": limit,
	}
	raw := f.request(t, http.MethodPost, CreateChannelCapability, 0, profile, true)
	var created struct {
		Data model.ChannelCapability `json:"data"`
	}
	require.NoError(t, common.Unmarshal(raw, &created))
	id := created.Data.ID
	require.Positive(t, id)
	return id
}

func (f capabilityFixture) assertBalancesUnchanged(t *testing.T) {
	t.Helper()
	var afterUser model.User
	var afterToken model.Token
	require.NoError(t, model.DB.First(&afterUser, f.user.Id).Error)
	require.NoError(t, model.DB.First(&afterToken, f.token.Id).Error)
	assert.Equal(t, f.user.Quota, afterUser.Quota)
	assert.Equal(t, f.token.RemainQuota, afterToken.RemainQuota)
	assert.Equal(t, f.user.UsedQuota, afterUser.UsedQuota)
	assert.Equal(t, f.token.UsedQuota, afterToken.UsedQuota)
}

func TestCapabilityProbeRequiresBudgetAndKeepsChargesSeparate(t *testing.T) {
	var requests atomic.Int32
	markers := regexp.MustCompile(`(?:PREFIX|HEAD|MIDDLE|TAIL)=([0-9A-F]{12})`)
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, err := io.ReadAll(r.Body)
		if !assert.NoError(t, err) {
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
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"%s %s %s %s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":16,"total_tokens":%d}}`, codes[0][1], codes[1][1], codes[2][1], codes[3][1], input, input+16)
	})
	t.Cleanup(StartChannelCapabilities())
	id := f.createProfile(t, "chat", "monitor", 0)

	settings := model.DefaultCapabilitySettings()
	settings.ProbesEnabled = true
	f.request(t, http.MethodPut, SaveCapabilitySettings, 0, settings, true)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, false)
	assert.Zero(t, requests.Load())
	var rows int64
	require.NoError(t, model.DB.Model(&model.CapabilityProbe{}).Count(&rows).Error)
	assert.Zero(t, rows, "budget denial must not start a cooldown")

	settings.DailyTokens, settings.ChannelDailyTokens = 10000, 10000
	f.request(t, http.MethodPut, SaveCapabilitySettings, 0, settings, true)
	f.request(t, http.MethodPost, ProbeChannelCapability, id, nil, true)
	capabilityRuntime.probes.Load().wg.Wait()
	raw := f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	var response struct {
		Data struct {
			Profiles []model.ChannelCapability `json:"profiles"`
			History  []model.CapabilityProbe   `json:"history"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(raw, &response))
	require.Len(t, response.Data.Profiles, 1)
	require.Len(t, response.Data.History, 1)
	assert.Equal(t, int32(2), requests.Load(), "one baseline and one long input")
	history := response.Data.History[0]
	assert.Equal(t, "manual", history.Reason)
	assert.Equal(t, "ok", history.Result)
	assert.True(t, history.Instruction && history.Head && history.Middle && history.Tail)
	assert.Equal(t, 512+4096+2*16, history.Tokens)
	profile := response.Data.Profiles[0]
	assert.EqualValues(t, history.Tokens, profile.ProbeTokens)
	assert.Equal(t, 4096, profile.VerifiedTokens)
	assert.Equal(t, 4096, profile.InstructionTokens)
	f.assertBalancesUnchanged(t)
	require.NoError(t, model.DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&rows).Error)
	assert.Zero(t, rows)
}

func TestCapabilityRelayRejectRefundsAndMonitorForwards(t *testing.T) {
	var requests atomic.Int32
	prompt := strings.Repeat("blue ", 300)
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		attempt := requests.Add(1)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Contains(t, string(body), "PRIVATE_SYSTEM")
		assert.Contains(t, string(body), prompt)
		w.Header().Set("Content-Type", "application/json")
		usage := ""
		if attempt == 1 {
			usage = `,"usage":{"prompt_tokens":320,"completion_tokens":1,"total_tokens":321}`
		}
		_, _ = fmt.Fprintf(w, `{"id":"normal","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]%s}`, usage)
	})
	constant.CountToken = true
	stop := sync.OnceFunc(StartChannelCapabilities())
	t.Cleanup(stop)
	id := f.createProfile(t, "chat", "reject", 256)
	body := fmt.Sprintf(`{"model":"gpt-4o","messages":[{"role":"system","content":"PRIVATE_SYSTEM"},{"role":"user","content":"%s"}]}`, prompt)
	response, _ := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", body, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "context_length_exceeded")
	assert.NotContains(t, response.Body.String(), "PRIVATE_SYSTEM")
	assert.Zero(t, requests.Load())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, service.WaitBillingRefunds(ctx))
	f.assertBalancesUnchanged(t)

	f.request(t, http.MethodPut, UpdateChannelCapability, id, gin.H{"strategy": "monitor", "probe_target": 4096, "context_limit": 256}, true)
	for range 2 {
		response, _ = runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", body, types.RelayFormatOpenAI)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	stop()
	assert.Equal(t, int32(2), requests.Load())
	observed, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, observed.Samples)
	assert.EqualValues(t, 1, observed.UnknownSamples, "local billing fallback is not upstream evidence")
	assert.Equal(t, 320, observed.ObservedTokens)
	assert.Zero(t, observed.VerifiedTokens, "usage alone must not establish instruction adherence")
}

func TestCapabilityRelayReroutesOnlyUnpinnedStatelessRequests(t *testing.T) {
	var primaryCalls, alternateCalls atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})
	prompt := strings.Repeat("blue ", 300)
	alternate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		alternateCalls.Add(1)
		assert.Equal(t, "Bearer alternate-key", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("OpenAI-Organization"), "do not forward the first channel's organization on reroute")
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Contains(t, string(body), prompt)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"alternate","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":320,"completion_tokens":1,"total_tokens":321}}`)
	}))
	t.Cleanup(alternate.Close)
	other := f
	other.channel.OpenAIOrganization = nil
	other.channel.Id, other.channel.Name, other.channel.Key, other.channel.BaseURL = 0, "alternate", "alternate-key", &alternate.URL
	require.NoError(t, model.DB.Create(&other.channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: f.channel.Group, Model: f.channel.Models, ChannelId: other.channel.Id, Enabled: true}).Error)
	constant.CountToken = true
	stop := sync.OnceFunc(StartChannelCapabilities())
	t.Cleanup(stop)
	primary := f.createProfile(t, "chat", "reroute", 256)
	destination := other.createProfile(t, "chat", "monitor", 10000)
	f.createProfile(t, "responses", "reroute", 256)
	other.createProfile(t, "responses", "monitor", 10000)

	chat := fmt.Sprintf(`{"model":"gpt-4o","messages":[{"role":"user","content":"%s"}]}`, prompt)
	response, c := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", chat, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, []string{strconv.Itoa(other.channel.Id)}, c.GetStringSlice("use_channel"))
	assert.EqualValues(t, 1, alternateCalls.Load())

	pinned := httptest.NewRecorder()
	c, _ = gin.CreateTestContext(pinned)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chat))
	c.Request.Header.Set("Content-Type", "application/json")
	defer common.CleanupBodyStorage(c)
	user, err := model.GetUserCache(f.user.Id)
	require.NoError(t, err)
	user.WriteContext(c)
	f.token.Group = f.channel.Group
	require.NoError(t, middleware.SetupContextForToken(c, &f.token))
	common.SetContextKey(c, constant.ContextKeyUsingGroup, f.channel.Group)
	common.SetContextKey(c, constant.ContextKeyTokenSpecificChannelId, strconv.Itoa(f.channel.Id))
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, &f.channel, f.channel.Models))
	Relay(c, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusBadRequest, pinned.Code, pinned.Body.String())
	assert.Contains(t, pinned.Body.String(), "context_length_exceeded")

	history := fmt.Sprintf(`{"model":"gpt-4o","previous_response_id":"resp_private","input":"%s"}`, prompt)
	response, _ = runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/responses", history, types.RelayFormatOpenAIResponses)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "context_length_exceeded")

	// Recall without instruction compliance is unsafe for an alternate,
	// including channels that only monitor their own inbound requests.
	require.NoError(t, model.UpdateCapability(destination, func(p *model.ChannelCapability) error {
		p.ContextLimit, p.VerifiedTokens, p.ReliableTokens = 0, 10000, 256
		p.ProbeBoundary, p.ProbeMisses = 8192, 2
		return nil
	}))
	refreshCapabilityPolicies()
	response, _ = runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", chat, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "context_length_exceeded")
	stop()
	assert.Zero(t, primaryCalls.Load())
	assert.EqualValues(t, 1, alternateCalls.Load())
	source, err := model.GetCapability(primary)
	require.NoError(t, err)
	assert.Zero(t, source.Samples)
	target, err := model.GetCapability(destination)
	require.NoError(t, err)
	assert.EqualValues(t, 1, target.Samples)
	assert.Equal(t, 320, target.ObservedTokens)
}

func setupCapabilityQueue(t *testing.T) {
	t.Helper()
	// Drive the observation queue explicitly so no ticker or sleep controls
	// when independent users' samples are processed.
	probes := newCapabilityProbeQueue(t.Context())
	capabilityRuntime.probes.Store(probes)
	observer := newBehaviorQueue()
	capabilityRuntime.observer.Store(observer)
	t.Cleanup(func() {
		capabilityRuntime.probes.Store(nil)
		probes.close()
		observer.stop()
		for range len(observer.analysis) {
			(<-observer.analysis).analyze()
		}
		capabilityRuntime.observer.Store(nil)
		capabilityRuntime.snapshot.Store(nil)
	})
}

func TestCapabilityAutomaticRecheckRequiresConflictingEvidence(t *testing.T) {
	var requests atomic.Int32
	f := setupCapabilityFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ignored"},"finish_reason":"stop"}]}`)
	})
	setupCapabilityQueue(t)
	s := model.DefaultCapabilitySettings()
	s.ProbesEnabled = true
	s.DailyTokens, s.ChannelDailyTokens = 10000, 10000
	f.request(t, http.MethodPut, SaveCapabilitySettings, 0, s, true)
	id := f.createProfile(t, "chat", "monitor", 0)
	require.NoError(t, model.UpdateCapability(id, func(p *model.ChannelCapability) error {
		p.AutoProbe, p.LastResult, p.State, p.VerifiedTokens = true, "ok", "normal", 4096
		return nil
	}))
	refreshCapabilityPolicies()
	p, err := model.GetCapability(id)
	require.NoError(t, err)

	obs := service.CapabilityObservation{ProfileID: id, Version: p.ConfigVersion, At: time.Now().Unix(), UserID: 1, Estimated: 4096, Reported: 4096,
		Protocol: &service.CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "chat", Source: "relay", At: time.Now().UnixMilli()}}
	queueCapabilityObservation(obs)
	flushCapabilityObservations()
	capabilityRuntime.probes.Load().wg.Wait()
	require.Zero(t, requests.Load(), "the saved measurement agrees with live traffic")

	obs.Reported = 1024
	queueCapabilityObservation(obs)
	queueCapabilityObservation(obs)
	obs.UserID = 2
	queueCapabilityObservation(obs)
	flushCapabilityObservations()
	capabilityRuntime.probes.Load().wg.Wait()
	require.Zero(t, requests.Load(), "duplicates cannot trigger paid revalidation")
	obs.UserID = 3
	queueCapabilityObservation(obs)
	flushCapabilityObservations()
	capabilityRuntime.probes.Load().wg.Wait()

	history, err := model.RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "anomaly", history[0].Reason)
	assert.Equal(t, 2048, history[0].Target, "only probe the disputed range")
	assert.EqualValues(t, 1, requests.Load(), "the failed baseline suppresses the long sample")
	p, err = model.GetCapability(id)
	require.NoError(t, err)
	assert.Equal(t, 4096, p.VerifiedTokens, "an inconclusive recheck must preserve prior evidence")
	f.assertBalancesUnchanged(t)
}

func TestCapabilityProfileInvalidatesOnModelChange(t *testing.T) {
	f := setupCapabilityFixture(t, func(http.ResponseWriter, *http.Request) {
		t.Error("editing a profile must not dispatch a probe")
	})
	t.Cleanup(StartChannelCapabilities())
	id := f.createProfile(t, "chat", "reject", 0)
	require.NoError(t, model.UpdateCapability(id, func(p *model.ChannelCapability) error {
		p.State, p.VerifiedTokens, p.InstructionTokens, p.ProbeTokens = "normal", 4096, 4096, 4608
		return nil
	}))
	require.NoError(t, model.DB.Model(&f.channel).Update("model_mapping", `{"gpt-4o":"gpt-4o-mini"}`).Error)
	refreshCapabilityPolicies()
	raw := f.request(t, http.MethodGet, ListChannelCapabilities, 0, nil, true)
	var listed struct {
		Data struct {
			Profiles []model.ChannelCapability `json:"profiles"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(raw, &listed))
	require.Len(t, listed.Data.Profiles, 1)
	stale := listed.Data.Profiles[0]
	require.Equal(t, "stale", stale.State)
	payload := gin.H{"strategy": "reject", "probe_target": 4096, "config_version": stale.ConfigVersion, "verified_tokens": 9999}
	f.request(t, http.MethodPut, UpdateChannelCapability, id, payload, true)
	f.request(t, http.MethodPut, UpdateChannelCapability, id, payload, false)
	p, err := model.GetCapability(id)
	require.NoError(t, err)
	assert.Equal(t, "unknown", p.State)
	assert.Equal(t, "gpt-4o-mini", p.UpstreamModel)
	assert.Zero(t, p.VerifiedTokens)
	assert.Zero(t, p.InstructionTokens)
	assert.EqualValues(t, 4608, p.ProbeTokens)
}
