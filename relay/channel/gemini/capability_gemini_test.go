package gemini

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityGeminiRequiresCompletedOutput(t *testing.T) {
	const usage = `"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}`
	const text = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],` + usage + `}`
	const tool = `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{}}}]},"finishReason":"STOP"}],` + usage + `}`
	const embedded = `{"error":{"code":400,"message":"unsupported"}}`
	const delta = `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}]}` + "\n\n"
	const end = `data: {"candidates":[{"index":0,"finishReason":"STOP"}]}` + "\n\n"
	const metadata = "data: {" + usage + "}\n\n"
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 10
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	for _, tc := range []struct {
		name           string
		format         types.RelayFormat
		body, protocol string
		stream         bool
	}{
		{"native error in HTTP 200", types.RelayFormatGemini, embedded, "", false},
		{"native output with error", types.RelayFormatGemini, strings.Replace(text, "{", `{"error":{"code":400},`, 1), "", false},
		{"native null error", types.RelayFormatGemini, strings.Replace(text, "{", `{"error":null,`, 1), "gemini", false},
		{"nested tool error is data", types.RelayFormatGemini, strings.Replace(tool, `"args":{}`, `"args":{"error":true}`, 1), "gemini", false},
		{"native empty", types.RelayFormatGemini, `{}`, "", false},
		{"native truncated", types.RelayFormatGemini, strings.Replace(text, "STOP", "MAX_TOKENS", 1), "", false},
		{"native named tool", types.RelayFormatGemini, tool, "gemini", false},
		{"chat empty candidate", types.RelayFormatOpenAI, `{"candidates":[{"content":{"role":"model","parts":[{"text":"   "}]},"finishReason":"STOP"}],` + usage + `}`, "", false},
		{"messages completed", types.RelayFormatClaude, text, "gemini", false},
		{"responses reasoning only", types.RelayFormatOpenAIResponses, `{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"thinking"}]},"finishReason":"STOP"}],` + usage + `}`, "", false},
		{"native stream with late usage", types.RelayFormatGemini, delta + end + metadata, "gemini", true},
		{"native stream mismatched candidate", types.RelayFormatGemini, delta + strings.Replace(end, `"index":0`, `"index":1`, 1), "", true},
		{"native stream trailing error", types.RelayFormatGemini, delta + end + "data: " + embedded + "\n\n", "", true},
		{"native stream error with late usage", types.RelayFormatGemini, delta + end + strings.Replace(metadata, "{", `{"error":{"message":"failed"},`, 1), "", true},
		{"chat stream premature EOF", types.RelayFormatOpenAI, delta + metadata, "", true},
		{"responses stream premature EOF", types.RelayFormatOpenAIResponses, delta + metadata, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{
				CapabilityProtocol: "gemini", RelayFormat: tc.format, IsStream: tc.stream,
				OriginModelName: "gemini-2.5-flash",
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-2.5-flash"},
			}
			resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}
			info.RelayMode = relayconstant.RelayModeChatCompletions
			switch tc.format {
			case types.RelayFormatGemini:
				info.RelayMode = relayconstant.RelayModeGemini
			case types.RelayFormatOpenAIResponses:
				info.RelayMode = relayconstant.RelayModeResponses
			}
			usageResult, apiErr := (&Adaptor{}).DoResponse(c, resp, info)
			require.Nil(t, apiErr)
			require.IsType(t, (*dto.Usage)(nil), usageResult)
			u := usageResult.(*dto.Usage)
			require.NotNil(t, u)
			assert.Equal(t, tc.protocol, info.CapabilityProtocol)
			assert.Equal(t, http.StatusOK, w.Code)
			if strings.Contains(tc.body, usage) {
				assert.Equal(t, 9, u.PromptTokens)
				assert.Equal(t, 2, u.CompletionTokens)
			}
			if tc.format == types.RelayFormatGemini && !tc.stream {
				assert.JSONEq(t, tc.body, w.Body.String())
			}
			if strings.Contains(tc.body, "hello") {
				assert.Contains(t, w.Body.String(), "hello")
			}
		})
	}
}
