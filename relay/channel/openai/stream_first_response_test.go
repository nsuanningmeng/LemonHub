package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChatStreamFirstResponseRequiresOutput(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	for _, tc := range []struct {
		name      string
		choice    string
		hasOutput bool
	}{
		{"role only", `{"delta":{"role":"assistant"}}`, false},
		{"empty delta", `{"delta":{"content":"","tool_calls":[],"audio":{}}}`, false},
		{"null content", `{"delta":{"content":null}}`, false},
		{"whitespace token", `{"delta":{"content":" "}}`, true},
		{"reasoning", `{"delta":{"reasoning_content":"think"}}`, true},
		{"tool invocation", `{"delta":{"tool_calls":[{"index":0,"id":"tool_a","type":"function","function":{"name":"weather","arguments":"{}"}}]}}`, true},
		{"audio", `{"delta":{"audio":{"data":"AQI="}}}`, true},
		{"legacy text", `{"text":"hello"}`, true},
		{"refusal", `{"delta":{"refusal":"declined"}}`, true},
	} {
		for _, path := range []string{"/v1/chat/completions", "/v1/responses"} {
			t.Run(tc.name+path, func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, path, nil)
				stream := true
				var info *relaycommon.RelayInfo
				handler := OaiStreamHandler
				if path == "/v1/responses" {
					info = relaycommon.GenRelayInfoResponses(c, &dto.OpenAIResponsesRequest{Model: "gpt-4o", Stream: &stream, Tools: []byte(`[{"type":"function","name":"weather"}]`)})
					handler = OaiChatToResponsesStreamHandler
				} else {
					info = relaycommon.GenRelayInfoOpenAI(c, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: &stream, Tools: []dto.ToolCallRequest{{Type: "function", Function: dto.FunctionRequest{Name: "weather"}}}})
				}
				info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}
				info.DisablePing = true
				body := strings.Join([]string{
					`data: {"choices":[{"delta":{"role":"assistant","content":""}}]}`,
					`data: {"choices":[` + tc.choice + `]}`,
					`data: {"choices":[{"delta":{},"finish_reason":"length"}]}`,
					`data: {"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":0,"total_tokens":12}}`,
					`data: [DONE]`, "",
				}, "\n\n")
				usage, apiErr := handler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				assert.Equal(t, 12, usage.PromptTokens)
				assert.Equal(t, 4, info.ReceivedResponseCount)
				assert.Equal(t, tc.hasOutput, info.HasSendResponse())
			})
		}
	}
}
