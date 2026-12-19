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

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChannelToolStrategyAdminScope(t *testing.T) {
	db, _, _, _ := mediaConversionBillingFixture(t)
	channel := lifecycleHostChannel(t, db, "https://example.invalid", constant.ChannelTypeGemini)
	require.NoError(t, model.DB.AutoMigrate(&model.ToolCompatibility{}))
	key := strings.Repeat("a", 64)
	require.NoError(t, model.DB.Create(&model.ToolCompatibility{ChannelID: channel.Id, CacheKey: key, UpstreamModel: "provider", ProbeID: "private-lease", Strategy: "repair"}).Error)
	call := func(id int, method string, body any) gjson.Result {
		data, err := common.Marshal(body)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, "/api/channel/tool-compatibility/strategies/"+strconv.Itoa(id), strings.NewReader(string(data)))
		c.AddParam("channel_id", strconv.Itoa(id))
		if method == http.MethodGet {
			ListChannelToolStrategies(c)
		} else {
			SetChannelToolStrategy(c)
		}
		assert.NotContains(t, w.Body.String(), "private-lease")
		assert.NotContains(t, w.Body.String(), channel.Key)
		return gjson.Parse(w.Body.String())
	}
	update := gin.H{"cache_key": key, "strategy": "prompt"}
	assert.False(t, call(channel.Id+1, http.MethodPost, update).Get("success").Bool())
	assert.True(t, call(channel.Id, http.MethodPost, update).Get("success").Bool())
	got := call(channel.Id, http.MethodGet, nil).Get("data.strategies.0")
	assert.True(t, got.Get("locked").Bool())
	assert.Equal(t, "prompt", got.Get("strategy").String())
	update["strategy"] = "reset"
	// A second administrator may have changed only the lock or only the
	// strategy while this administrator was reviewing the reset dialog.
	update["expected_strategy"] = "prompt"
	assert.False(t, call(channel.Id, http.MethodPost, update).Get("success").Bool())
	update["expected_locked"] = false
	assert.False(t, call(channel.Id, http.MethodPost, update).Get("success").Bool())
	update["expected_locked"], update["expected_strategy"] = true, "repair"
	assert.False(t, call(channel.Id, http.MethodPost, update).Get("success").Bool())
	got = call(channel.Id, http.MethodGet, nil).Get("data.strategies.0")
	assert.True(t, got.Get("locked").Bool())
	assert.Equal(t, "prompt", got.Get("strategy").String())
	update["expected_strategy"] = "prompt"
	assert.True(t, call(channel.Id, http.MethodPost, update).Get("success").Bool())
	assert.Empty(t, call(channel.Id, http.MethodGet, nil).Get("data.strategies").Array())
}

func TestToolProbeAdminConsentAndUsage(t *testing.T) {
	db, _, _, _ := mediaConversionBillingFixture(t)
	require.NoError(t, db.AutoMigrate(&model.ToolProbeSettings{}, &model.ToolProbe{}))
	call := func(body string) gjson.Result {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		if body == "" {
			c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/tool-compatibility", nil)
			GetToolCompatibility(c)
		} else {
			c.Request = httptest.NewRequest(http.MethodPut, "/api/channel/tool-compatibility/settings", strings.NewReader(body))
			SaveToolProbeSettings(c)
		}
		require.Equal(t, http.StatusOK, w.Code)
		return gjson.Parse(w.Body.String())
	}
	initial := call("")
	require.True(t, initial.Get("success").Bool(), initial.Raw)
	assert.False(t, initial.Get("data.settings.probes_enabled").Bool())
	assert.False(t, initial.Get("data.profiles").Exists())
	assert.False(t, initial.Get("data.settings.gemini_defaults").Exists())

	const body = `{"enabled":true,"probes_enabled":true,"gemini_only":true,"daily_tokens":10000,"channel_daily_tokens":4000,"cooldown_hours":24}`
	withSnapshot := func(next, current string) string {
		return `{"expected_settings":` + current + "," + next[1:]
	}
	assert.False(t, call(body).Get("success").Bool(), "a missing snapshot must not enable paid checks")
	require.True(t, call(withSnapshot(body, initial.Get("data.settings").Raw)).Get("success").Bool())
	for _, invalid := range []string{
		strings.Replace(body, `"gemini_only":true,`, "", 1),
		strings.Replace(body, "10000", "-1", 1),
		strings.Replace(body, "4000", "100000001", 1),
		body + "{}",
	} {
		assert.False(t, call(withSnapshot(invalid, body)).Get("success").Bool(), invalid)
	}

	// Do not expose retired profile probes or upstream identifiers. Charges
	// and in-flight holds still consume the same day's budget after upgrade.
	now := model.GetDBTimestamp()
	require.NoError(t, db.Create(&[]model.ToolProbe{
		{ChannelID: 355, Reason: "manual", StartedAt: now, FinishedAt: now, Tokens: 300, Result: "head_loss"},
		{ChannelID: 355, Reason: "tool", StartedAt: now, ReservedTokens: 1024, UpstreamHash: "private-route", Result: "running", UpstreamProtocol: "gemini"},
	}).Error)
	got := call("")
	require.True(t, got.Get("success").Bool(), got.Raw)
	assert.JSONEq(t, body, got.Get("data.settings").Raw)
	assert.EqualValues(t, 1324, got.Get("data.used_tokens").Int())
	assert.EqualValues(t, 1324, got.Get("data.channel_usage.355").Int())
	require.Len(t, got.Get("data.history").Array(), 1)
	assert.Equal(t, "gemini", got.Get("data.history.0.upstream_protocol").Str)
	assert.NotContains(t, got.Raw, "private-route")
	assert.NotContains(t, got.Raw, "head_loss")

	disabled := strings.Replace(body, `"probes_enabled":true`, `"probes_enabled":false`, 1)
	disabled = strings.Replace(disabled, "10000", "0", 1)
	require.True(t, call(withSnapshot(disabled, body)).Get("success").Bool())
	stale := strings.Replace(body, "4000", "8000", 1)
	assert.False(t, call(withSnapshot(stale, body)).Get("success").Bool(), "another administrator already disabled paid checks")
	assert.JSONEq(t, disabled, call("").Get("data.settings").Raw)
}

// A channel with tool compatibility enabled must still forward ordinary long
// conversations intact, even when old per-channel policies remain in the DB.
func TestRelayLongChatPreservesRouteAndHistoryAfterUpgrade(t *testing.T) {
	db, user, token, _ := mediaConversionBillingFixture(t)
	setupToolProbeBudget(t)
	const instruction = "Return the system code SYS42 and the first word of the conversation as JSON."
	history := "HEAD " + strings.Repeat(" garden", 11000) + " TAIL"
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "selected-key", r.Header.Get("x-goog-api-key"))
		assert.Contains(t, r.URL.Path, "/models/gemini-4-carbon:generateContent")
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		wire := gjson.ParseBytes(raw)
		assert.Equal(t, instruction, wire.Get("systemInstruction.parts.0.text").Str)
		assert.Equal(t, 1, strings.Count(string(raw), "SYS42"))
		messages := wire.Get("contents").Array()
		if assert.Len(t, messages, 3) {
			assert.Equal(t, history, messages[0].Get("parts.0.text").Str)
			assert.Equal(t, "earlier reply", messages[1].Get("parts.0.text").Str)
			assert.Equal(t, "latest question", messages[2].Get("parts.0.text").Str)
		}
		assert.EqualValues(t, 768, wire.Get("generationConfig.maxOutputTokens").Int())
		w.Header().Set("Content-Type", "application/json")
		// Simulate a provider repeatedly ignoring the prefix despite full usage.
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"unknown"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":11007,"candidatesTokenCount":2,"totalTokenCount":11009}}`)
	}))
	t.Cleanup(upstream.Close)
	// The old policy would have substituted the lower priority channel.
	type oldProfile struct {
		ChannelID                           int
		Model, Protocol, Strategy, Reminder string
		ContextLimit, ReinforceAt           int
	}
	legacy := db.Table("channel_capabilities")
	require.NoError(t, legacy.AutoMigrate(&oldProfile{}))
	for _, ch := range []model.Channel{
		{Id: 355, Key: "selected-key", Priority: common.GetPointer(int64(10))},
		{Id: 356, Key: "other-key", Priority: common.GetPointer(int64(0))},
	} {
		ch.Type, ch.Status = constant.ChannelTypeGemini, common.ChannelStatusEnabled
		ch.Name, ch.Group, ch.Models, ch.BaseURL = "test", "default", "gpt-4o", &upstream.URL
		ch.ModelMapping = common.GetPointer(`{"gpt-4o":"gemini-4-carbon"}`)
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: ch.Id, Model: ch.Models, Group: ch.Group, Priority: ch.Priority, Enabled: true}).Error)
	}
	require.NoError(t, db.Table("channel_capabilities").Create(&[]oldProfile{
		{ChannelID: 355, Model: "gpt-4o", Protocol: "chat", Strategy: "reroute", ContextLimit: 8192, ReinforceAt: 512, Reminder: "old reminder"},
		{ChannelID: 356, Model: "gpt-4o", Protocol: "chat", Strategy: "monitor", ContextLimit: 32768},
	}).Error)
	user.Quota, token.RemainQuota = 100000, 100000
	require.NoError(t, db.Save(&user).Error)
	require.NoError(t, db.Save(&token).Error)
	constant.CountToken = true
	chat := fmt.Sprintf(`{"model":"gpt-4o","max_tokens":768,"messages":[{"role":"system","content":"%s"},{"role":"user","content":"%s"},{"role":"assistant","content":"earlier reply"},{"role":"user","content":"latest question"}]}`, instruction, history)
	native := fmt.Sprintf(`{"systemInstruction":{"parts":[{"text":"%s"}]},"contents":[{"role":"user","parts":[{"text":"%s"}]},{"role":"model","parts":[{"text":"earlier reply"}]},{"role":"user","parts":[{"text":"latest question"}]}],"generationConfig":{"maxOutputTokens":768}}`, instruction, history)
	for i, body := range []string{chat, chat, chat, native} {
		path, format := "/v1/chat/completions", types.RelayFormatOpenAI
		if body == native {
			path, format = "/v1beta/models/gpt-4o:generateContent", types.RelayFormatGemini
		}
		selected, err := model.GetChannel("default", "gpt-4o", 0, path)
		require.NoError(t, err)
		require.NotNil(t, selected)
		require.Equal(t, 355, selected.Id)
		require.True(t, selected.GetSetting().ToolCallCompatibilityEnabled)
		response, c := runProtocolConversionRelay(t, user, token, *selected, path, body, format)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), "unknown")
		assert.EqualValues(t, i+1, calls.Load())
		assert.Equal(t, []string{"355"}, c.GetStringSlice("use_channel"))
	}
	var charges []model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&charges).Error)
	require.Len(t, charges, 4)
	for _, charge := range charges {
		assert.Equal(t, 355, charge.ChannelId)
		assert.Equal(t, 11007, charge.PromptTokens)
	}
	var jobs int64
	require.NoError(t, db.Model(&model.ToolProbe{}).Count(&jobs).Error)
	assert.Zero(t, jobs)
}
