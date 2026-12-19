package channel

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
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
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func toolCompatibilityTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	service.InitHttpClient()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	before := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = before; assert.NoError(t, sqlDB.Close()) })
	setupToolProbeBudget(t)
	return db
}

func TestToolCompatibilityCorrectsCachedNativeRejection(t *testing.T) {
	toolCompatibilityTestDB(t)
	var mu sync.Mutex
	var actions []string
	var nativeRequests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, int64(len(data)), r.ContentLength)
		assert.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
		assert.Equal(t, "server", r.Header.Get("X-Route"))
		request := gjson.ParseBytes(data)
		if strings.Contains(request.Raw, "verify_tool") {
			assert.Empty(t, r.URL.RawQuery)
			assert.Empty(t, r.Header.Get("X-Request-ID"))
			assert.Empty(t, r.Header.Get("Idempotency-Key"))
			assert.NotContains(t, request.Raw, "client-secret")
			assert.NotContains(t, request.Raw, "weather")
			if request.Get("tools").Exists() {
				actions = append(actions, "native probe")
				key := request.Get("tools.0.function.parameters.properties.key.enum.0").String()
				_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[{"type":"function","id":"p","function":{"name":"verify_tool","arguments":"{\"key\":\"%s\"}"}}]},"finish_reason":"tool_calls"}]}`, key)
				return
			}
			actions = append(actions, "prompt probe")
			match := regexp.MustCompile(`"enum":\["(.*?)"\]`).FindStringSubmatch(request.Get("messages.0.content").String())
			if assert.Len(t, match, 2) {
				_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"content":"<tool_calls>[{\"name\":\"verify_tool\",\"arguments\":{\"key\":\"%s\"}}]</tool_calls>"},"finish_reason":"stop"}]}`, match[1])
			}
			return
		}
		assert.NotEmpty(t, r.URL.RawQuery)
		assert.Equal(t, "client-secret", r.Header.Get("X-Request-ID"))
		assert.Equal(t, "original", r.Header.Get("Idempotency-Key"))
		assert.Equal(t, "5000000000000000001", request.Get("extension").Raw)
		if request.Get("tools").Exists() {
			actions = append(actions, "native")
			nativeRequests++
			switch nativeRequests {
			case 2:
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"message":"tools unsupported while throttled"}}`)
				return
			case 3:
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"param":"parallel_tool_calls","code":"unsupported_parameter"}}`)
				return
			case 5:
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"param":"tools","code":"unsupported_parameter"}}`)
				return
			}
		} else {
			actions = append(actions, "prompt")
			assert.Contains(t, request.Get("messages.0.content").String(), "weather")
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()

	for i, expected := range []int{200, 429, 200, 200, 200, 200, 200, 200} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		c.Request.Header.Set("X-Request-ID", "client-secret")
		c.Request.Header.Set("Idempotency-Key", "original")
		info := &relaycommon.RelayInfo{
			RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
			ChannelMeta: &relaycommon.ChannelMeta{
				ApiType: constant.APITypeOpenAI, ChannelId: 1, ChannelType: constant.ChannelTypeOpenAI,
				ChannelSetting:  dto.ChannelSettings{ToolCallCompatibilityEnabled: true},
				HeadersOverride: map[string]any{"*": true, "X-Route": "server"},
			},
		}
		data := []byte(`{"model":"m","messages":[{"role":"user","content":"client-secret"}],"tools":[{"type":"function","function":{"name":"weather"}}],"extension":5000000000000000001}`)
		if i == 2 || i == 3 {
			data = bytes.Replace(data, []byte(`"model"`), []byte(`"parallel_tool_calls":false,"model"`), 1)
		}
		if i == 7 {
			info.ApiKey = "another-account"
		}
		var chat dto.GeneralOpenAIRequest
		require.NoError(t, common.Unmarshal(data, &chat))
		relaycommon.AppendRequestConversionFromRequest(info, &chat)
		adapter := contextHTTPAdaptor{target: fmt.Sprintf("%s/v1/chat/completions?trace=%d", server.URL, i)}
		resp, err := DoApiRequest(adapter, c, info, bytes.NewReader(data))
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		resp.Body.Close()
		assert.Equal(t, expected, resp.StatusCode)
		if expected == http.StatusTooManyRequests {
			assert.JSONEq(t, `{"error":{"message":"tools unsupported while throttled"}}`, string(raw))
		} else {
			assert.Equal(t, "ok", string(raw))
		}
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{
		"native probe", "native", "native", // A 429 keeps the native strategy.
		"native", "prompt probe", "prompt", "prompt", // Option-specific fallback.
		"native",                                     // Other requests still work natively.
		"native", "prompt probe", "prompt", "prompt", // General rejection.
		"native probe", "native", // Separate credentials on the same channel.
	}, actions)
}

func TestToolCompatibilityRespectsChannelOverrides(t *testing.T) {
	toolCompatibilityTestDB(t)
	const request = `{"model":"m","messages":[{"role":"user","content":"Paris?"}],"tools":[{"type":"function","function":{"name":"weather"}}]}`
	for _, tc := range []struct {
		name, override, auth string
		clientHeader         bool
		passthrough          string
		query                string
		disabled             bool
	}{
		{name: "web search options", override: `{"web_search_options":{}}`},
		{name: "enabled search", override: `{"enable_search":true}`},
		{name: "web search tool", override: `{"web_search":{"enable":true}}`},
		{name: "search parameters", override: `{"search_parameters":{"mode":"auto"}}`},
		{name: "runtime credentials", override: `{"operations":[{"mode":"set_header","path":"Authorization","value":"Bearer alternate"}]}`, auth: "Bearer alternate"},
		{name: "client credentials", clientHeader: true, auth: "Bearer private"},
		{name: "client query credential", query: "?api_key=private"},
		{name: "client query deployment", query: "?deployment=alternate"},
		{name: "wildcard credentials", passthrough: "Api-Key"},
		{name: "wildcard tenant", passthrough: "X-Tenant"},
		{name: "wildcard project", passthrough: "OpenAI-Project"},
		{name: "dynamic beta", passthrough: "Anthropic-Beta"},
		{name: "dynamic version", passthrough: "Anthropic-Version"},
		{name: "DashScope provider tools", passthrough: "X-DashScope-Plugin"},
		{name: "disabled search and functions", override: `{"enable_search":false,"web_search":{"enable":false},"search_parameters":{"mode":"off"},"tool_choice":"none"}`, disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions"+tc.query, nil)
			var chat dto.GeneralOpenAIRequest
			require.NoError(t, common.UnmarshalJsonStr(request, &chat))
			info := &relaycommon.RelayInfo{
				Request: &chat, RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
				ChannelMeta: &relaycommon.ChannelMeta{
					ApiType: constant.APITypeOpenAI, ChannelId: 1, ChannelType: constant.ChannelTypeOpenAI,
					ChannelSetting:  dto.ChannelSettings{ToolCallCompatibilityEnabled: true},
					HeadersOverride: map[string]any{"X-Route": "fixed"},
				},
			}
			if tc.clientHeader {
				c.Request.Header.Set("X-Credential", "Bearer private")
				info.HeadersOverride["Authorization"] = "{client_header:X-Credential}"
			}
			if tc.passthrough != "" {
				c.Request.Header.Set(tc.passthrough, "private")
				info.HeadersOverride["*"] = true
				if tc.passthrough == "X-DashScope-Plugin" {
					info.ApiType, info.ChannelType = constant.APITypeAli, constant.ChannelTypeAli
				}
			}
			if tc.override != "" {
				require.NoError(t, common.UnmarshalJsonStr(tc.override, &info.ParamOverride))
			}
			relaycommon.AppendRequestConversionFromRequest(info, &chat)
			wire, err := relaycommon.ApplyParamOverrideWithRelayInfo([]byte(request), info)
			require.NoError(t, err)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, "fixed", r.Header.Get("X-Route"))
				if tc.auth != "" {
					assert.Equal(t, tc.auth, r.Header.Get("Authorization"))
				}
				if tc.passthrough != "" {
					assert.Equal(t, "private", r.Header.Get(tc.passthrough))
				}
				if tc.disabled {
					assert.False(t, gjson.GetBytes(raw, "tools").Exists())
					assert.False(t, gjson.GetBytes(raw, "tool_choice").Exists())
				} else {
					assert.Equal(t, wire, raw)
				}
				_, _ = io.WriteString(w, "ok")
			}))
			defer server.Close()
			resp, err := DoApiRequest(contextHTTPAdaptor{target: server.URL + "/v1/chat/completions" + tc.query}, c, info, bytes.NewReader(wire))
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			assert.EqualValues(t, 1, calls.Load())
			if tc.disabled {
				require.NotNil(t, info.ToolCompatibility)
				assert.NotNil(t, info.ToolCompatibility.Allowed)
				assert.Empty(t, info.ToolCompatibility.Allowed)
			} else if tc.query != "" || tc.auth != "" || tc.passthrough != "" && tc.passthrough != "X-DashScope-Plugin" {
				require.NotNil(t, info.ToolCompatibility)
				assert.True(t, info.ToolCompatibility.NativeOnly)
				assert.Error(t, info.ToolCompatibility.CheckNative("unlisted", 1))
				assert.Nil(t, info.ToolCompatibility.OnObservation)
			} else {
				assert.Nil(t, info.ToolCompatibility)
			}
		})
	}
}

func TestChannelToolCheckPreservesExplicitLimitsAndCustomMessages(t *testing.T) {
	db := toolCompatibilityTestDB(t)
	for _, tc := range []struct {
		name, content, limit, override string
		wantProbe                      bool
	}{
		{name: "Mistral greeting", content: `[{"type":"text","text":"hi"}]`, limit: "max_tokens", wantProbe: true},
		{name: "extra part", content: `[{"type":"text","text":"hi"},{"type":"text","text":"custom"}]`, limit: "max_tokens"},
		{name: "same explicit token limit", content: `"hi"`, limit: "max_tokens", override: `{"max_tokens":16}`},
		{name: "same explicit completion limit", content: `"hi"`, limit: "max_completion_tokens", override: `{"operations":[{"mode":"set","path":"max_completion_tokens","value":16}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := model.Channel{Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeMistral}
			ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
			require.NoError(t, db.Create(&ch).Error)
			due := time.Now().Add(-time.Minute).Unix()
			ok, err := model.ScheduleChannelToolCheck(t.Context(), ch.Id, 0, due)
			require.NoError(t, err)
			require.True(t, ok)
			data := []byte(fmt.Sprintf(`{"model":"m","messages":[{"role":"user","content":%s}],"%s":16}`, tc.content, tc.limit))
			var chat dto.GeneralOpenAIRequest
			require.NoError(t, common.Unmarshal(data, &chat))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{
				IsChannelTest: true, RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions, Request: &chat,
				ChannelMeta: &relaycommon.ChannelMeta{
					ApiType: constant.APITypeMistral, ChannelId: ch.Id, ChannelType: constant.ChannelTypeMistral,
					ChannelSetting:  dto.ChannelSettings{ToolCallCompatibilityEnabled: true},
					ToolChatRequest: &chat, NextToolCheckAt: due,
				},
			}
			if tc.override != "" {
				require.NoError(t, common.UnmarshalJsonStr(tc.override, &info.ParamOverride))
			}
			wire, err := relaycommon.ApplyParamOverrideWithRelayInfo(data, info)
			require.NoError(t, err)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				if !tc.wantProbe {
					assert.Equal(t, wire, raw)
					_, _ = io.WriteString(w, "ok")
					return
				}
				key := gjson.GetBytes(raw, "tools.0.function.parameters.properties.key.enum.0").String()
				assert.NotEmpty(t, key)
				_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[{"type":"function","id":"p","function":{"name":"verify_tool","arguments":"{\"key\":\"%s\"}"}}]},"finish_reason":"tool_calls"}]}`, key)
			}))
			defer server.Close()
			resp, err := DoApiRequest(contextHTTPAdaptor{target: server.URL + "/v1/chat/completions"}, c, info, bytes.NewReader(wire))
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			assert.Equal(t, tc.wantProbe, info.ToolCheckUsed)
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestToolProbeDetectsStreamCapabilities(t *testing.T) {
	service.InitHttpClient()
	for _, tc := range []struct {
		name, first string
		want        service.ToolStrategy
		count       int
	}{
		{"native fragments", `{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"verify_tool","arguments":"{\"key\":"}}]}`, service.ToolNative, 1},
		{"repair", `{"content":"<tool_call>{\"name\":\"verify_tool\",\"arguments\":{\"key\":\"NONCE\"}}</tool_call>"}`, service.ToolRepair, 1},
		{"ignored tools", `{"content":"no tools available"}`, service.ToolPrompt, 2},
		{"stream rejection", `{"error":{"message":"tools not supported"}}`, service.ToolPrompt, 2},
		{"stream limited", `{"error":{"message":"tools not allowed","type":"rate_limit_error"}}`, service.ToolUnknown, 1},
		{"wrong nonce", `{"content":"<tool_call>{\"name\":\"verify_tool\",\"arguments\":{\"key\":\"guessed\"}}</tool_call>"}`, service.ToolPrompt, 2},
		{"truncated", `{"content":"<tool_call>{\"name\":\"verify_tool\",\"arguments\":{\"key\":\"NONCE\"}}</tool_call>"}`, service.ToolUnknown, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			count := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				count++
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				query := gjson.ParseBytes(raw)
				assert.True(t, query.Get("stream").Bool())
				assert.LessOrEqual(t, query.Get("max_tokens").Int(), int64(128))
				w.Header().Set("Content-Type", "text/event-stream")
				if count == 1 {
					key := query.Get("tools.0.function.parameters.properties.key.enum.0").String()
					assert.NotEmpty(t, key)
					if gjson.Get(tc.first, "error").Exists() {
						_, _ = fmt.Fprintf(w, "data: %s\n\n", tc.first)
						return
					}
					_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\n", strings.ReplaceAll(tc.first, "NONCE", key))
					if tc.name == "native fragments" {
						_, _ = fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"%s\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n", key)
					}
					if tc.name == "truncated" {
						return
					}
				} else {
					assert.False(t, query.Get("tools").Exists())
					match := regexp.MustCompile(`"enum":\["(.*?)"\]`).FindStringSubmatch(query.Get("messages.0.content").String())
					if assert.Len(t, match, 2) {
						_, _ = fmt.Fprintf(w, `data: {"choices":[{"delta":{"content":"<tool_calls>[{\"name\":\"verify_tool\",\"arguments\":{\"key\":\"%s\"}}]</tool_calls>"},"finish_reason":"stop"}]}`+"\n\n", match[1])
					}
				}
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}))
			defer server.Close()
			probe := toolProbe{adaptor: contextHTTPAdaptor{target: server.URL}, info: &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}, url: server.URL, model: "m", stream: true}
			assert.Equal(t, tc.want, probe.detect(t.Context()))
			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tc.count, count)
		})
	}
}

func TestToolCompatibilityAdmissionAndRecovery(t *testing.T) {
	service.InitHttpClient()
	var calls int
	var mu sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.False(t, gjson.GetBytes(raw, "tools").Exists())
		assert.Equal(t, "0", gjson.GetBytes(raw, "temperature").Raw)
		assert.Equal(t, "false", gjson.GetBytes(raw, "stream").Raw)
		assert.Equal(t, "5000000000000000001", gjson.GetBytes(raw, "extension.id").Raw)
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	request := func() (*http.Response, error) {
		data := []byte(`{"model":"m","temperature":0,"stream":false,"extension":{"id":5000000000000000001},"messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"lookup"}}],"tool_choice":"none"}`)
		var chat dto.GeneralOpenAIRequest
		require.NoError(t, common.Unmarshal(data, &chat))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
			ChannelMeta: &relaycommon.ChannelMeta{ApiType: constant.APITypeOpenAI, ChannelSetting: dto.ChannelSettings{ToolCallCompatibilityEnabled: true}},
		}
		relaycommon.AppendRequestConversionFromRequest(info, &chat)
		return DoApiRequest(contextHTTPAdaptor{target: upstream.URL}, c, info, bytes.NewReader(data))
	}

	require.True(t, toolWork.TryAcquire(toolWorkBytes))
	resp, err := request()
	toolWork.Release(toolWorkBytes)
	require.Nil(t, resp)
	var apiErr *types.NewAPIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.False(t, service.ShouldDisableChannel(apiErr))

	resp, err = request()
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, calls, "an overloaded request must never reach the upstream")
}

func TestToolProbeEnterpriseAndMalformedReplies(t *testing.T) {
	enabled := true
	probe := toolProbe{info: &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:          constant.ChannelTypeOpenRouter,
		ChannelOtherSettings: dto.ChannelOtherSettings{OpenRouterEnterprise: &enabled},
	}}}
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"wrapped", `{"success":true,"data":{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}}`, true},
		{"failed", `{"success":false,"data":{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}}`, false},
		{"multiple choices", `{"success":true,"data":{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"},{}]}}`, false},
		{"multiple calls", `{"success":true,"data":{"choices":[{"message":{"tool_calls":[{},{}]},"finish_reason":"tool_calls"}]}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, text, conclusive := probe.readReply(&http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))})
			assert.Equal(t, tc.valid, conclusive)
			if tc.valid {
				assert.Equal(t, "ok", text)
			}
		})
	}
}

func setupToolProbeBudget(t *testing.T) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.ToolCompatibility{}, &model.ToolProbeSettings{}, &model.ToolProbe{}, &model.Channel{}))
	for _, id := range []int{1, 355} {
		ch := model.Channel{Id: id, Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeOpenAI}
		ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
		require.NoError(t, model.DB.Create(&ch).Error)
	}
	require.NoError(t, model.SaveToolProbeSettings(model.ToolProbeSettings{Enabled: true, ProbesEnabled: true, DailyTokens: 65536, ChannelDailyTokens: 16384, CooldownHours: 24}))
}

func TestToolCompatibilityLongFailureOnlyChangesMatchingRoute(t *testing.T) {
	toolCompatibilityTestDB(t)
	require.NoError(t, model.SaveToolProbeSettings(model.ToolProbeSettings{Enabled: true}))
	var turns atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turns.Add(1)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.NotContains(t, string(body), "verify_tool")
		if !gjson.GetBytes(body, "tools").Exists() {
			assert.Contains(t, gjson.GetBytes(body, "messages.0.content").Str, "weather")
			_, _ = io.WriteString(w, "prompt")
			return
		}
		_, _ = io.WriteString(w, "native")
	}))
	defer upstream.Close()
	for _, tc := range []struct {
		tokens     int
		credential string
		stream     bool
		want       string
		failure    bool
	}{
		{636, "first", true, "native", false},
		{11007, "first", true, "native", true},
		{11007, "first", true, "prompt", true},
		{44170, "first", true, "native", false},
		{11007, "first", true, "native", true},
		{11007, "first", true, "prompt", false},
		{637, "first", true, "native", false},
		{11007, "second", true, "native", false},
		{0, "unmetered", true, "native", true},
		{636, "unmetered", true, "native", false},
		{0, "unmetered", true, "prompt", false},
		{11007, "first", false, "native", false},
	} {
		data := []byte(fmt.Sprintf(`{"model":"mapped","messages":[{"role":"user","content":"Paris?"}],"tools":[{"type":"function","function":{"name":"weather"}}],"tool_choice":"required","stream":%t}`, tc.stream))
		if tc.tokens == 0 {
			data = bytes.Replace(data, []byte("Paris?"), []byte(strings.Repeat(" garden", 9500)), 1)
		}
		var chat dto.GeneralOpenAIRequest
		require.NoError(t, common.Unmarshal(data, &chat))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{IsStream: tc.stream, Request: &chat, RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 355, ChannelType: constant.ChannelTypeOpenAI, ApiType: constant.APITypeOpenAI, ApiKey: tc.credential, ChannelSetting: dto.ChannelSettings{ToolCallCompatibilityEnabled: true}}}
		info.SetEstimatePromptTokens(tc.tokens)
		relaycommon.AppendRequestConversionFromRequest(info, &chat)
		resp, err := DoApiRequest(contextHTTPAdaptor{target: upstream.URL}, c, info, bytes.NewReader(data))
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, tc.want, string(body))
		require.NotNil(t, info.ToolCompatibility)
		if tc.failure {
			_, err = info.ToolCompatibility.ResolveText("ordinary answer")
			require.Error(t, err)
			if tc.want == "prompt" {
				// Failed emulation cannot count as a second native failure.
				var row model.ToolCompatibility
				require.NoError(t, model.DB.Where("channel_id = ? AND context_floor = ?", 355, 8192).Take(&row).Error)
				require.Equal(t, 1, row.Failures)
				require.Zero(t, row.DegradedAt)
				require.NoError(t, model.DB.Model(&row).Update("observed_at", time.Now().Add(-16*time.Minute).Unix()).Error)
				service.ForgetToolStrategy(row.CacheKey)
			}
		}
	}
	assert.EqualValues(t, 12, turns.Load())
	var strategy model.ToolCompatibility
	require.NoError(t, model.DB.Where("strategy = ?", "prompt").Take(&strategy).Error)
	assert.Equal(t, 8192, strategy.ContextFloor)
	assert.True(t, strategy.Stream)
	assert.Equal(t, "mapped", strategy.UpstreamModel)
}

func TestToolProbeCostOverrunStopsBeforeSecondSend(t *testing.T) {
	db := toolCompatibilityTestDB(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{
			"choices":[{"message":{"content":"ignoring tools"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":64,"completion_tokens":1056,"total_tokens":1120}
		}`)
	}))
	defer upstream.Close()
	probe := toolProbe{adaptor: contextHTTPAdaptor{target: upstream.URL}, info: &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 355}}, url: upstream.URL, model: "mapped"}
	probe.target = probe.route("cost-overrun")
	assert.Equal(t, service.ToolUnknown, probe.detect(t.Context()))
	assert.EqualValues(t, 1, calls.Load())
	var record model.ToolProbe
	require.NoError(t, db.First(&record).Error)
	assert.Equal(t, "output_overrun", record.Result)
	assert.Equal(t, 1120, record.Tokens)
}

func TestToolProbeRecoveryUsesMandatoryChoiceAndCountsAbortedAttempt(t *testing.T) {
	db := toolCompatibilityTestDB(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		if calls.Add(1) == 1 {
			assert.Equal(t, "required", gjson.GetBytes(raw, "tool_choice").Str)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"No call"},"finish_reason":"stop"}],"usage":{"prompt_tokens":988,"completion_tokens":12,"total_tokens":1000}}`)
			return
		}
		assert.False(t, gjson.GetBytes(raw, "tool_choice").Exists())
		panic(http.ErrAbortHandler)
	}))
	defer upstream.Close()
	probe := toolProbe{adaptor: contextHTTPAdaptor{target: upstream.URL}, info: &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 355}}, url: upstream.URL, model: "mapped"}
	probe.target = probe.route("recovery")
	previous := probe.target
	previous.DegradedAt, previous.Strategy = time.Now().Unix(), "prompt"
	require.NoError(t, db.Create(&previous).Error)
	assert.Equal(t, service.ToolUnknown, probe.detect(t.Context()))
	assert.EqualValues(t, 2, calls.Load())
	var record model.ToolProbe
	require.NoError(t, db.First(&record).Error)
	assert.Equal(t, "unknown", record.Result)
	assert.Equal(t, 1000+record.ReservedTokens/2, record.Tokens)
}

func TestToolProbeStopsWhenAdministratorLocksBeforeFallback(t *testing.T) {
	db := toolCompatibilityTestDB(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.NoError(t, model.SetChannelToolStrategy(r.Context(), 355, model.ToolStrategyEdit{CacheKey: "learning", Strategy: "native"}))
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"No call"},"finish_reason":"stop"}],"usage":{"prompt_tokens":22,"completion_tokens":2}}`)
	}))
	defer upstream.Close()
	probe := toolProbe{adaptor: contextHTTPAdaptor{target: upstream.URL}, info: &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 355}}, url: upstream.URL, model: "mapped"}
	probe.target = probe.route("learning")
	require.NoError(t, db.Create(&probe.target).Error)
	assert.Equal(t, service.ToolUnknown, probe.detect(t.Context()))
	assert.EqualValues(t, 1, calls.Load())
	var record model.ToolProbe
	require.NoError(t, db.First(&record).Error)
	assert.Equal(t, 24, record.Tokens)
}

func TestToolProbeExcludesAdditionalInputFromOutputLimit(t *testing.T) {
	used, excess := toolProbeUsage("data: "+`{"usageMetadata":{"promptTokenCount":100,"toolUsePromptTokenCount":100}}`+"\n\ndata: "+`{"usageMetadata":{"candidatesTokenCount":60,"thoughtsTokenCount":50,"totalTokenCount":260}}`+"\n\n", 1024)
	assert.Equal(t, 260, used)
	assert.False(t, excess, "tool input is not model output")
}

func TestGeminiToolRepairReusesProbeWithoutChangingClientRequest(t *testing.T) {
	toolCompatibilityTestDB(t)
	const path = "/v1beta/models/gemini-test:generateContent"
	const request = `{"contents":[{"role":"user","parts":[{"text":"Paris"}]}],"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"OBJECT","properties":{"city":{"type":"STRING"}}}}]}]}`
	const reply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"reply"}]},"finishReason":"STOP"}]}`
	var probes, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		if key := gjson.GetBytes(data, "tools.0.functionDeclarations.0.parameters.properties.key.enum.0").Str; key != "" {
			probes.Add(1)
			assert.NotContains(t, string(data), "Paris")
			text, err := common.Marshal(fmt.Sprintf(`<tool_calls>[{"name":"verify_tool","arguments":{"key":"%s"}}]</tool_calls>`, key))
			assert.NoError(t, err)
			_, _ = fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":%s}]},"finishReason":"STOP"}]}`, text)
			return
		}
		calls.Add(1)
		assert.JSONEq(t, request, string(data))
		_, _ = io.WriteString(w, reply)
	}))
	defer server.Close()
	for range 2 {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, path, nil)
		var req dto.GeminiChatRequest
		require.NoError(t, common.UnmarshalJsonStr(request, &req))
		info := &relaycommon.RelayInfo{
			Request: &req, RelayFormat: types.RelayFormatGemini,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1, ChannelType: constant.ChannelTypeGemini, ApiType: constant.APITypeGemini,
				UpstreamModelName: "gemini-test", ChannelSetting: dto.ChannelSettings{ToolCallCompatibilityEnabled: true}},
		}
		relaycommon.AppendRequestConversionFromRequest(info, &req)
		body, closer, err := info.NewOutboundJSONBody([]byte(request))
		require.NoError(t, err)
		resp, err := DoApiRequest(contextHTTPAdaptor{target: server.URL + path}, c, info, body)
		require.NoError(t, closer.Close())
		require.NoError(t, err)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		assert.JSONEq(t, reply, string(raw))
		require.NotNil(t, info.ToolCompatibility)
		require.True(t, info.ToolCompatibility.Repair)
	}
	assert.EqualValues(t, 1, probes.Load())
	assert.EqualValues(t, 2, calls.Load())
}

func TestToolGenerationDetectsLateHTTPError(t *testing.T) {
	service.InitHttpClient()
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"metered wrapper", 400, `{"error":{"message":"tools not supported"},"data":{"usage":{"completion_tokens_details":{"reasoning_tokens":4}}}}`},
		{"late rate limit", 429, `{"error":{"message":"late rate limit"},"usage":{"completion_tokens":3}}`},
		{"comment before SSE", 400, ": keepalive\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"generated\"}}]}\n\ndata: {\"error\":{\"message\":\"tools not supported\"}}\n\n"},
		{"oversized interrupted error", 502, strings.Repeat("x", (1<<20)+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			data := []byte(`{"model":"m","messages":[{"role":"user","content":"Paris?"}],"tools":[{"type":"function","function":{"name":"weather"}}]}`)
			var chat dto.GeneralOpenAIRequest
			require.NoError(t, common.Unmarshal(data, &chat))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{Request: &chat, RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
				ChannelMeta: &relaycommon.ChannelMeta{ApiType: constant.APITypeOpenAI, ChannelType: constant.ChannelTypeOpenAI}}
			relaycommon.AppendRequestConversionFromRequest(info, &chat)
			resp, err := DoApiRequest(contextHTTPAdaptor{target: upstream.URL}, c, info, bytes.NewReader(data))
			if resp != nil {
				_ = resp.Body.Close()
			}
			require.Error(t, err)
			assert.Equal(t, "abnormal_end", info.StreamOutcome().ResponseFailure)
		})
	}
}
