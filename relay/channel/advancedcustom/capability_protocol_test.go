package advancedcustom

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityProtocolRequiresMatchingCustomRoute(t *testing.T) {
	const gemini = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":2,"totalTokenCount":9}}`
	const chat = `{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":2,"total_tokens":9}}`
	for _, tc := range []struct {
		name, converter, path, body, want string
	}{
		{"converted", relayconvert.ConverterOpenAIChatToGeminiContent, "/v1beta/models/{model}:generateContent", gemini, "gemini"},
		{"conversion conflicts with suffix", relayconvert.ConverterOpenAIChatToGeminiContent, "/v1/chat/completions", gemini, ""},
		{"native", relayconvert.ConverterNone, "/v1/chat/completions", chat, "chat"},
		{"native conflicts with suffix", relayconvert.ConverterNone, "/v1/messages", chat, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Adaptor{}
			info := advancedCustomRelayInfo(&dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
				IncomingPath: "/v1/chat/completions", UpstreamPath: tc.path, Converter: tc.converter,
			}}})
			endpoint, err := a.GetRequestURL(info)
			require.NoError(t, err)
			upstream, err := url.Parse(endpoint)
			require.NoError(t, err)
			info.CapabilityProtocol = relaycommon.CapabilityUpstreamProtocol(upstream.Path, info.ChannelType)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, info.RequestURLPath, nil)
			usage, apiErr := a.DoResponse(c, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, info)
			require.Nil(t, apiErr)
			require.IsType(t, (*dto.Usage)(nil), usage)
			assert.Equal(t, 9, usage.(*dto.Usage).TotalTokens)
			assert.Contains(t, rec.Body.String(), `"content":"hello"`)
			assert.Equal(t, tc.want, info.CapabilityProtocol)
		})
	}
}
