package channel

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCapabilityProtocolUsesActualHTTPEndpoint(t *testing.T) {
	service.InitHttpClient()
	for _, tc := range []struct {
		name, path, want         string
		request                  dto.Request
		channel                  int
		tracking, health, stream bool
	}{
		{"Chat via Responses", "/v1/responses?model=private", "responses", &dto.GeneralOpenAIRequest{}, constant.ChannelTypeOpenAI, true, false, false},
		{"Claude health via Chat stream", "/openai/deployments/m/chat/completions/?api-version=1", "chat", &dto.ClaudeRequest{}, constant.ChannelTypeAzure, false, true, true},
		{"Chat health via Messages", "/anthropic/v1/messages?beta=true", "claude", &dto.GeneralOpenAIRequest{}, constant.ChannelTypeMiniMax, false, true, false},
		{"Responses via Gemini", "/v1beta/models/m:generateContent", "gemini", &dto.OpenAIResponsesRequest{}, constant.ChannelTypeGemini, true, false, false},
		{"Gemini stream", "/v1/models/m:streamGenerateContent?alt=sse", "gemini", &dto.GeminiChatRequest{}, constant.ChannelTypeGemini, true, false, true},
		{"MiniMax Chat", "/v1/text/chatcompletion_v2", "chat", &dto.GeneralOpenAIRequest{}, constant.ChannelTypeMiniMax, true, false, false},
		{"unrelated custom path", "/v1/text/chatcompletion_v2", "", &dto.GeneralOpenAIRequest{}, constant.ChannelTypeCustom, true, false, false},
		{"query cannot identify protocol", "/custom?target=/v1/messages", "", &dto.ClaudeRequest{}, constant.ChannelTypeCustom, true, false, false},
		{"unrelated operation", "/v1/messages", "", &dto.EmbeddingRequest{}, constant.ChannelTypeCustom, false, true, false},
		{"detached challenge", "/v1/chat/completions", "", nil, constant.ChannelTypeOpenAI, false, true, false},
		{"untracked", "/v1/chat/completions", "", &dto.GeneralOpenAIRequest{}, constant.ChannelTypeOpenAI, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			body := `{"id":"preserve_opaque_provider_data"}`
			if tc.stream {
				body = "data: " + body + "\n\n"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: tc.channel},
				Request:     tc.request, IsChannelTest: tc.health, IsStream: tc.stream,
				CapabilityProtocol: "previous", CapabilityTracking: tc.tracking,
			}
			resp, err := DoApiRequest(contextHTTPAdaptor{target: server.URL + tc.path}, c, info, strings.NewReader("{}"))
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tc.want, info.CapabilityProtocol)
			received, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			assert.Equal(t, body, string(received))
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestCapabilityProtocolDoesNotSurviveFailedAttempts(t *testing.T) {
	service.InitHttpClient()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/v1/messages":
			w.Header().Set("Location", "/v1/chat/completions")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/v1/responses":
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info := &relaycommon.RelayInfo{CapabilityTracking: true, Request: &dto.ClaudeRequest{}, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeAnthropic}}
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/v1/messages", http.StatusTemporaryRedirect},
		{"/v1/responses", http.StatusTooManyRequests},
	} {
		info.CapabilityProtocol = "chat"
		req, err := http.NewRequest(http.MethodPost, server.URL+tc.path, strings.NewReader("{}"))
		require.NoError(t, err)
		resp, err := DoRequest(c, req, info)
		require.NoError(t, err)
		assert.Equal(t, tc.status, resp.StatusCode)
		require.NoError(t, resp.Body.Close())
		assert.Empty(t, info.CapabilityProtocol)
	}
	info.CapabilityProtocol = "chat"
	_, err := DoApiRequest(contextHTTPAdaptor{target: "://bad-url"}, c, info, strings.NewReader("{}"))
	require.Error(t, err)
	assert.Empty(t, info.CapabilityProtocol)
	assert.EqualValues(t, 2, calls.Load(), "redirects must never be followed")
}

func TestCapabilityProtocolIgnoresGeminiToolRepair(t *testing.T) {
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
			CapabilityTracking: true, Request: &req, RelayFormat: types.RelayFormatGemini,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1, ChannelType: constant.ChannelTypeGemini, ApiType: constant.APITypeGemini,
				UpstreamModelName: "gemini-test", ChannelSetting: dto.ChannelSettings{ToolCallCompatibilityEnabled: true}},
		}
		relaycommon.AppendRequestConversionFromRequest(info, &req)
		body, closer, err := info.NewObservedJSONBody([]byte(request))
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
		assert.Empty(t, info.CapabilityProtocol)
	}
	assert.EqualValues(t, 1, probes.Load())
	assert.EqualValues(t, 2, calls.Load())
}

func TestCapabilityProtocolRequiresStaticIdentity(t *testing.T) {
	service.InitHttpClient()
	const path = "/v1/chat/completions"
	for _, tc := range []struct {
		name                            string
		headers, runtime                map[string]any
		query, version, beta, route     string
		azure, direct, health, eligible bool
	}{
		{name: "static", headers: map[string]any{"X-Route": "{api_key}"}, route: "configured", eligible: true},
		{name: "equivalent runtime", headers: map[string]any{"X-Route": "fixed"}, runtime: map[string]any{"x-route": "fixed"}, route: "fixed", eligible: true},
		{name: "changed runtime", headers: map[string]any{"X-Route": "fixed"}, runtime: map[string]any{"x-route": "runtime"}, route: "runtime"},
		{name: "client header", headers: map[string]any{"X-Route": " {client_header:X-Route} "}, route: "external"},
		{name: "pass all", headers: map[string]any{"*": true}, route: "external"},
		{name: "regular expression", headers: map[string]any{"regex:(?i)^x-route$": true}, route: "external"},
		{name: "direct request", headers: map[string]any{"X-Route": "{client_header:X-Route}"}, route: "external", direct: true},
		{name: "azure client version", azure: true, query: "?api-version=custom"},
		{name: "azure static version", azure: true, eligible: true},
		{name: "query credential", query: "?api_key=custom"},
		{name: "client beta", beta: "context-1m-2025-08-07", direct: true},
		{name: "default version", version: "2023-06-01", direct: true, eligible: true},
		{name: "different version", version: "custom", direct: true},
		{name: "health ignores client header", headers: map[string]any{"*": true}, health: true, eligible: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, tc.route, r.Header.Get("X-Route"))
				assert.Equal(t, path+tc.query, r.URL.RequestURI())
				assert.Equal(t, tc.version, r.Header.Get("Anthropic-Version"))
				assert.Equal(t, tc.beta, r.Header.Get("Anthropic-Beta"))
				_, _ = io.WriteString(w, "reply")
			}))
			defer server.Close()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, path+tc.query, nil)
			c.Request.Header.Set("X-Route", "external")
			c.Request.Header.Set("Anthropic-Version", tc.version)
			c.Request.Header.Set("Anthropic-Beta", tc.beta)
			var discarded bool
			info := &relaycommon.RelayInfo{
				Request: &dto.GeneralOpenAIRequest{}, IsChannelTest: tc.health, CapabilityTracking: true, CapabilityInput: new(int),
				CapabilityWire:         func(data []byte) { discarded = data == nil },
				RuntimeHeadersOverride: tc.runtime, UseRuntimeHeadersOverride: tc.runtime != nil,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, ApiKey: "configured", HeadersOverride: tc.headers},
			}
			if tc.azure {
				info.ChannelType = constant.ChannelTypeAzure
				c.Set("api_version", "channel")
				info.ApiVersion = relaycommon.GetAPIVersion(c)
			}
			target := server.URL + path + tc.query
			var resp *http.Response
			var err error
			if tc.direct {
				req, e := http.NewRequest(http.MethodPost, target, strings.NewReader("{}"))
				require.NoError(t, e)
				req.Header.Set("Anthropic-Version", tc.version)
				req.Header.Set("Anthropic-Beta", tc.beta)
				require.NoError(t, ApplyHeaderOverride(info, c, req))
				resp, err = DoRequest(c, req, info)
			} else {
				resp, err = DoApiRequest(contextHTTPAdaptor{target: target}, c, info, strings.NewReader("{}"))
			}
			require.NoError(t, err)
			raw, err := io.ReadAll(resp.Body)
			require.NoError(t, resp.Body.Close())
			require.NoError(t, err)
			assert.Equal(t, "reply", string(raw))
			assert.EqualValues(t, 1, calls.Load())
			assert.Equal(t, tc.eligible, info.CapabilityTracking)
			assert.Equal(t, tc.eligible, info.CapabilityInput != nil)
			assert.Equal(t, !tc.eligible, discarded)
			if tc.eligible {
				assert.Equal(t, "chat", info.CapabilityProtocol)
			} else {
				assert.Empty(t, info.CapabilityProtocol)
			}
		})
	}
}
