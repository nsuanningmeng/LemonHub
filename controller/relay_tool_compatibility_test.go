package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskgate"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const compatibilityBody = `{"model":"gpt-4o","messages":[{"role":"user","content":"Private question"}],"tools":[{"type":"function","function":{"name":"weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}],"tool_choice":"auto","parallel_tool_calls":false,"temperature":0}`
const compatibilityTextCall = `{"name":"weather","arguments":{"city":"Paris"}}`

type toolCompatibilityUpstream struct {
	t                   *testing.T
	nativeResponse      string
	stream, passthrough bool
	mu                  sync.Mutex
	calls               []string
	turns               []gjson.Result
}

func (u *toolCompatibilityUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	t := u.t
	raw, err := io.ReadAll(r.Body)
	assert.NoError(t, err)
	assert.Equal(t, "/v1/chat/completions", r.URL.Path)
	req := gjson.ParseBytes(raw)
	assert.Equal(t, u.stream, req.Get("stream").Bool())
	if u.passthrough {
		assert.Equal(t, "gpt-4o", req.Get("model").String())
	} else {
		assert.Equal(t, "private-alias", req.Get("model").String())
	}
	w.Header().Set("Content-Type", "application/json")
	u.mu.Lock()
	defer u.mu.Unlock()
	if strings.Contains(req.Raw, "verify_tool") {
		assert.NotContains(t, req.Raw, "Private question")
		assert.NotContains(t, req.Raw, "weather")
		assert.NotContains(t, req.Raw, "Channel instructions")
		if req.Get("tools.0.function.name").String() == "verify_tool" {
			u.calls = append(u.calls, "native probe")
			if u.nativeResponse == "ignore" {
				u.reply(w, "probe", "I can help with that.")
				return
			}
			if u.nativeResponse == "error" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"tools are not supported","param":"tools"}}`)
				return
			}
			key := req.Get("tools.0.function.parameters.properties.key.enum.0").String()
			assert.NotEmpty(t, key)
			if u.nativeResponse == "text" {
				u.reply(w, "probe", fmt.Sprintf(`{"name":"verify_tool","arguments":{"key":"%s"}}`, key))
				return
			}
			_, _ = fmt.Fprintf(w, `{"id":"probe","model":"private-alias","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_test","type":"function","function":{"name":"verify_tool","arguments":"{\"key\":\"%s\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":700,"completion_tokens":50,"total_tokens":750}}`, key)
			return
		}
		u.calls = append(u.calls, "prompt probe")
		key := regexp.MustCompile(`"enum"\s*:\s*\[\s*"([^"]+)"`).FindStringSubmatch(req.Get("messages.0.content").String())
		if !assert.Len(t, key, 2) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		u.reply(w, "probe", fmt.Sprintf(`<tool_calls>[{"name":"verify_tool","arguments":{"key":"%s"}}]</tool_calls>`, key[1]))
		return
	}

	assert.Contains(t, req.Get("messages").Raw, "Private question")
	if u.nativeResponse == "ignore" {
		u.turns = append(u.turns, req)
		u.calls = append(u.calls, "request")
		if strings.Contains(req.Raw, "Sunny") {
			u.reply(w, "real", "Paris is sunny.")
		} else {
			u.reply(w, "real", "<tool_calls>["+compatibilityTextCall+"]</tool_calls>")
		}
		return
	}
	if !u.stream {
		assert.Equal(t, float64(0), req.Get("temperature").Value())
	}
	if !u.passthrough {
		assert.Contains(t, req.Get("messages").Raw, "Channel instructions")
	}
	if req.Get("tools").Exists() {
		u.calls = append(u.calls, "native")
		assert.JSONEq(t, gjson.Get(compatibilityBody, "tools").Raw, req.Get("tools").Raw)
		assert.Equal(t, "auto", req.Get("tool_choice").String())
		assert.Equal(t, false, req.Get("parallel_tool_calls").Value())
	} else {
		u.calls = append(u.calls, "prompt")
		assert.False(t, req.Get("tool_choice").Exists())
		assert.False(t, req.Get("parallel_tool_calls").Exists())
		assert.Contains(t, req.Get("messages").Raw, "weather")
		assert.Contains(t, req.Get("messages").Raw, "city")
	}
	if !strings.Contains(req.Raw, "Paris") {
		u.reply(w, "real", "Hello")
		return
	}
	if u.nativeResponse == "tool_calls" {
		_, _ = io.WriteString(w, `{"id":"real","model":"private-alias","choices":[{"index":0,"message":{"role":"assistant","tool_calls":[{"id":"call_native","type":"function","function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":35,"completion_tokens":20,"total_tokens":55},"provider_extension":"keep"}`)
		return
	}
	if u.nativeResponse == "text" {
		u.reply(w, "real", compatibilityTextCall)
		return
	}
	u.reply(w, "real", "<tool_calls>["+compatibilityTextCall+"]</tool_calls>")
}

func (u *toolCompatibilityUpstream) reply(w http.ResponseWriter, id, text string) {
	content, err := common.Marshal(text)
	assert.NoError(u.t, err)
	usage := `{"prompt_tokens":35,"completion_tokens":20,"total_tokens":55}`
	if id == "probe" {
		usage = `{"prompt_tokens":700,"completion_tokens":50,"total_tokens":750}`
	}
	if !u.stream {
		_, _ = fmt.Fprintf(w, `{"id":"%s","model":"private-alias","choices":[{"index":0,"message":{"role":"assistant","content":%s},"finish_reason":"stop"}],"usage":%s,"provider_extension":"keep"}`, id, content, usage)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprintf(w, `data: {"id":"%[1]s","model":"private-alias","choices":[{"index":0,"delta":{"role":"assistant"}}]}

data: {"id":"%[1]s","model":"private-alias","choices":[{"index":0,"delta":{"content":%[2]s}}]}

data: {"id":"%[1]s","model":"private-alias","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"%[1]s","model":"private-alias","choices":[],"usage":%[3]s}

data: [DONE]

`, id, content, usage)
}

func TestRelayToolCompatibilityReviewsRewrittenPromptBeforeDispatch(t *testing.T) {
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.NotContains(t, string(raw), "verify_tool")
		if strings.Contains(string(raw), "Available functions") {
			riskScore(w, 1)
			return
		}
		riskScore(w, .1)
	})
	mock := &toolCompatibilityUpstream{t: t, nativeResponse: "ignore"}
	server := httptest.NewServer(mock)
	t.Cleanup(server.Close)
	h.channel.BaseURL = &server.URL
	h.channel.ModelMapping = common.GetPointer(`{"gpt-4o":"private-alias"}`)
	h.channel.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
	setupToolProbeBudget(t)
	require.NoError(t, model.DB.Save(&h.channel).Error)
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))

	w := httptest.NewRecorder()
	h.serve(t.Context(), compatibilityBody, w)
	require.NoError(t, riskgate.Drain(t.Context()))
	waitCancellationHostWork(t)
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "fixture_violation")
	assert.EqualValues(t, 2, h.reviews.Load())
	mock.mu.Lock()
	assert.Equal(t, []string{"native probe", "prompt probe"}, mock.calls)
	mock.mu.Unlock()
	assertRecoveryNoWalletDebit(t, model.DB, h.user, h.key)
}

func TestRelayToolCompatibility(t *testing.T) {
	operation_setting.SetToolPriceForTest("weather:gpt-4o*", 1)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest("weather:gpt-4o*") })
	for _, tc := range []struct {
		name                               string
		nativeResponse                     string
		enabled, passthrough, claudeStream bool
		want                               []string
	}{
		{name: "native", enabled: true, nativeResponse: "tool_calls", want: []string{"native probe", "native", "native"}},
		{name: "fallback after rejection", enabled: true, nativeResponse: "error", want: []string{"native probe", "prompt probe", "prompt", "prompt"}},
		{name: "repair", enabled: true, nativeResponse: "text", want: []string{"native probe", "native", "native"}},
		{name: "disabled", nativeResponse: "text", want: []string{"native", "native"}},
		{name: "passthrough", enabled: true, passthrough: true, nativeResponse: "text", want: []string{"native", "native"}},
		{name: "Claude streaming", enabled: true, nativeResponse: "error", claudeStream: true, want: []string{"native probe", "prompt probe", "prompt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			setupToolProbeBudget(t)
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
			mock := &toolCompatibilityUpstream{t: t, nativeResponse: tc.nativeResponse, stream: tc.claudeStream, passthrough: tc.passthrough}
			upstream := httptest.NewServer(mock)
			t.Cleanup(upstream.Close)
			ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
			ch.ModelMapping = common.GetPointer(`{"gpt-4o":"private-alias"}`)
			ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: tc.enabled, PassThroughBodyEnabled: tc.passthrough, SystemPrompt: "Channel instructions"})
			require.NoError(t, db.Save(&ch).Error)

			if tc.claudeStream {
				body := `{"model":"gpt-4o","stream":true,"max_tokens":128,"messages":[{"role":"user","content":"Private question about Paris"}],"tools":[{"name":"weather","input_schema":{"type":"object","properties":{"city":{"type":"string"}}}}]}`
				rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/messages", body, types.RelayFormatClaude)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				wire := rec.Body.String()
				assert.NotContains(t, wire, "verify_tool")
				assert.NotContains(t, wire, "private-alias")
				assert.Contains(t, wire, `"type":"tool_use"`)
				assert.Contains(t, wire, `"name":"weather"`)
				assert.Contains(t, wire, `"partial_json":"{\"city\":\"Paris\"}"`)
				assert.Contains(t, wire, `"stop_reason":"tool_use"`)
				assert.Equal(t, 1, strings.Count(wire, `"type":"message_stop"`))
			} else {
				// An ordinary response to tool_choice=auto must not trigger another probe.
				first, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", compatibilityBody, types.RelayFormatOpenAI)
				require.Equal(t, http.StatusOK, first.Code, first.Body.String())
				assert.Equal(t, "Hello", gjson.Get(first.Body.String(), "choices.0.message.content").String())
				body := strings.Replace(compatibilityBody, "Private question", "Private question about Paris", 1)
				rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", body, types.RelayFormatOpenAI)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				res := gjson.ParseBytes(rec.Body.Bytes())
				assert.Equal(t, "real", res.Get("id").String())
				assert.Equal(t, "gpt-4o", res.Get("model").String())
				assert.Equal(t, "keep", res.Get("provider_extension").String())
				assert.EqualValues(t, 55, res.Get("usage.total_tokens").Int())
				msg := res.Get("choices.0.message")
				if !tc.enabled || tc.passthrough {
					assert.Equal(t, compatibilityTextCall, msg.Get("content").String())
					assert.False(t, msg.Get("tool_calls").Exists())
				} else {
					assert.Equal(t, "tool_calls", res.Get("choices.0.finish_reason").String())
					require.Len(t, msg.Get("tool_calls").Array(), 1)
					assert.NotEmpty(t, msg.Get("tool_calls.0.id").String())
					if tc.nativeResponse == "tool_calls" {
						assert.Equal(t, "call_native", msg.Get("tool_calls.0.id").String())
					}
					assert.Equal(t, "weather", msg.Get("tool_calls.0.function.name").String())
					assert.JSONEq(t, `{"city":"Paris"}`, msg.Get("tool_calls.0.function.arguments").String())
				}
			}
			mock.mu.Lock()
			assert.Equal(t, tc.want, mock.calls)
			mock.mu.Unlock()
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Order("id").Find(&logs).Error)
			if tc.claudeStream {
				require.Len(t, logs, 1)
			} else {
				require.Len(t, logs, 2)
				assert.False(t, gjson.Get(logs[0].Other, "tool_surcharges").Exists())
			}
			for _, log := range logs {
				assert.Equal(t, 35, log.PromptTokens)
				assert.Equal(t, 20, log.CompletionTokens)
				assert.NotContains(t, log.Other, "verify_tool")
			}
			surcharges := gjson.Get(logs[len(logs)-1].Other, "tool_surcharges")
			if tc.enabled && !tc.passthrough {
				assert.JSONEq(t, `[{"name":"weather","count":1,"price":1}]`, surcharges.Raw)
			} else {
				assert.False(t, surcharges.Exists())
			}
		})
	}
}

func TestRelayToolCompatibilityNoneThenSilentUpstreamAndHistory(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	mock := &toolCompatibilityUpstream{t: t, nativeResponse: "ignore"}
	upstream := httptest.NewServer(mock)
	t.Cleanup(upstream.Close)
	ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
	ch.ModelMapping = common.GetPointer(`{"gpt-4o":"private-alias"}`)
	ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true, SystemPrompt: "Channel instructions"})
	require.NoError(t, db.Save(&ch).Error)

	// Identical tagged output must stay text when the caller forbids tools.
	disabled := strings.Replace(compatibilityBody, `"auto"`, `"none"`, 1)
	first, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", disabled, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, first.Code, first.Body.String())
	msg := gjson.GetBytes(first.Body.Bytes(), "choices.0.message")
	assert.Equal(t, "<tool_calls>["+compatibilityTextCall+"]</tool_calls>", msg.Get("content").String())
	assert.False(t, msg.Get("tool_calls").Exists())

	second, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", compatibilityBody, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, second.Code, second.Body.String())
	assistant := gjson.GetBytes(second.Body.Bytes(), "choices.0.message")
	id := assistant.Get("tool_calls.0.id").String()
	require.NotEmpty(t, id)
	assert.Equal(t, "weather", assistant.Get("tool_calls.0.function.name").String())

	// A tool can finish after the original strategy expires. The result
	// still has to round-trip without probing a turn with no new tools.
	require.NoError(t, db.Model(&model.ToolCompatibility{}).Where("expires_at > ?", 0).Update("expires_at", 0).Error)
	body := fmt.Sprintf(`{"model":"gpt-4o","messages":[{"role":"user","content":"Private question"},%s,{"role":"tool","tool_call_id":"%s","content":"Sunny"}]}`, assistant.Raw, id)
	third, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", body, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, third.Code, third.Body.String())
	assert.Equal(t, "Paris is sunny.", gjson.GetBytes(third.Body.Bytes(), "choices.0.message.content").String())

	mock.mu.Lock()
	defer mock.mu.Unlock()
	assert.Equal(t, []string{"request", "native probe", "prompt probe", "request", "request"}, mock.calls)
	require.Len(t, mock.turns, 3)
	for _, turn := range mock.turns {
		for _, field := range []string{"tools", "tool_choice", "parallel_tool_calls"} {
			assert.False(t, turn.Get(field).Exists(), field)
		}
	}
	assert.NotContains(t, mock.turns[0].Raw, "weather")
	assert.Contains(t, mock.turns[1].Get("messages.0.content").String(), "weather")
	history := mock.turns[2].Get("messages").Array()
	require.Len(t, history, 4)
	assert.Equal(t, "Channel instructions", history[0].Get("content").String())
	assert.Equal(t, "assistant", history[2].Get("role").String())
	assert.False(t, history[2].Get("tool_calls").Exists())
	assert.Contains(t, history[2].Get("content").String(), id)
	assert.Contains(t, history[2].Get("content").String(), "weather")
	assert.Equal(t, "user", history[3].Get("role").String())
	assert.False(t, history[3].Get("tool_call_id").Exists())
	assert.Contains(t, history[3].Get("content").String(), id)
	assert.Contains(t, history[3].Get("content").String(), "Sunny")
}

func TestRelayToolCompatibilityInconclusiveProbeRespectsChoice(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	common.RetryTimes = 0
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	var mu sync.Mutex
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if gjson.GetBytes(data, "tools.0.function.name").String() == "verify_tool" {
			calls = append(calls, "probe")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"retry later"}}`)
			return
		}
		calls = append(calls, gjson.GetBytes(data, "tool_choice").String())
		_, _ = io.WriteString(w, `{"id":"answer","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ordinary answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":35,"completion_tokens":20,"total_tokens":55}}`)
	}))
	t.Cleanup(upstream.Close)
	ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
	ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
	require.NoError(t, db.Save(&ch).Error)

	auto, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", compatibilityBody, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, auto.Code, auto.Body.String())
	assert.Equal(t, "ordinary answer", gjson.GetBytes(auto.Body.Bytes(), "choices.0.message.content").String())
	forced := strings.Replace(compatibilityBody, `"auto"`, `"required"`, 1)
	rejected, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", forced, types.RelayFormatOpenAI)
	assert.Equal(t, http.StatusBadGateway, rejected.Code, rejected.Body.String())
	assert.NotContains(t, rejected.Body.String(), "ordinary answer")
	waitCancellationHostWork(t)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"probe", "auto", "required"}, calls)
	var logs []model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	assert.Len(t, logs, 1, "only the successful auto answer may be charged")
}

func setupToolProbeBudget(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.ToolCompatibility{}, &model.CapabilitySettings{}, &model.CapabilityProbe{}, &model.ChannelCapability{}))
	require.NoError(t, model.SaveCapabilitySettings(model.CapabilitySettings{Enabled: true, ProbesEnabled: true, DailyTokens: 65536, ChannelDailyTokens: 16384, CooldownHours: 24}))
}
