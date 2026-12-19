package channel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
