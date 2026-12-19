package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func claudeCapabilityFixture(body string) (*gin.Context, *httptest.ResponseRecorder, *http.Response, *relaycommon.RelayInfo) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	info := &relaycommon.RelayInfo{
		CapabilityProtocol: "claude",
		RelayFormat:        types.RelayFormatClaude,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "public-model"},
		StartTime:          time.Now(),
	}
	return c, w, resp, info
}

func TestCapabilityClaudeMessages(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"text without optional stop reason", `{"type":"message","role":"assistant","content":[{"type":"text","text":"ok"}]}`, "claude"},
		{"tool", `{"type":"message","content":[{"type":"tool_use","id":"tool","name":"lookup","input":{}}],"stop_reason":"tool_use"}`, "claude"},
		{"empty", `{"type":"message","content":[],"stop_reason":"end_turn"}`, ""},
		{"blank", `{"type":"message","content":[{"type":"text","text":"  "}]}`, ""},
		{"embedded error", `{"type":"message","error":{"message":"untyped"},"content":[{"type":"text","text":"ok"}]}`, ""},
		{"refusal", `{"type":"message","content":[{"type":"text","text":"sorry"}],"stop_reason":"refusal"}`, ""},
		{"token limit", `{"type":"message","content":[{"type":"text","text":"partial"}],"stop_reason":"max_tokens"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := claudeCapabilityFixture(tc.body)
			_, err := ClaudeHandler(c, resp, info)
			if tc.name == "empty" || tc.name == "blank" || tc.name == "embedded error" {
				require.NotNil(t, err)
				assert.Empty(t, w.Body.String())
				assert.Empty(t, info.CapabilityProtocol)
				return
			}
			require.Nil(t, err)
			assert.Equal(t, tc.body, w.Body.String())
			assert.Equal(t, tc.want, info.CapabilityProtocol)
		})
	}
}

func TestCapabilityClaudeStream(t *testing.T) {
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	const start = `data: {"type":"message_start","message":{"id":"msg_test","type":"message","role":"assistant","model":"public-model","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}` + "\n\n"
	const text = `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}` + "\n\n"
	const tool = `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool","name":"lookup","input":{}}}` + "\n\n"
	const failure = `data: {"type":"error","error":{"message":"untyped"}}` + "\n\n"
	const delta = `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}` + "\n\n"
	const stop = `data: {"type":"message_stop"}` + "\n\n"
	for _, tc := range []struct{ name, body, want string }{
		{"text", start + text + delta + stop, "claude"},
		{"tool", start + tool + delta + stop, "claude"},
		{"empty", start + delta + stop, ""},
		{"truncated", start + text + delta, ""},
		{"token limit", start + text + strings.Replace(delta, "end_turn", "max_tokens", 1) + stop, ""},
		{"embedded error", start + text + failure + delta + stop, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := claudeCapabilityFixture(tc.body)
			info.IsStream = true
			usage, err := ClaudeStreamHandler(c, resp, info)
			if tc.want == "" && tc.name != "token limit" {
				require.NotNil(t, err)
				assert.Nil(t, usage)
				assert.Empty(t, info.CapabilityProtocol)
				assert.NotContains(t, w.Body.String(), "event: message_stop")
				assert.NotContains(t, w.Body.String(), "event: response.completed")
				assert.Equal(t, strings.Contains(tc.body, text), info.StreamOutcome().PartialUsage != nil)
				return
			}
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Equal(t, 2, usage.CompletionTokens)
			assert.Contains(t, w.Body.String(), "message_delta")
			assert.Equal(t, tc.want, info.CapabilityProtocol)
		})
	}
	for _, tc := range []struct{ name, body, want string }{
		{"Responses text", start + text + delta + stop, "claude"},
		{"Responses empty", start + delta + stop, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := claudeCapabilityFixture(tc.body)
			info.IsStream = true
			info.RelayFormat = types.RelayFormatOpenAIResponses
			usage, err := ClaudeResponsesStreamHandler(c, resp, info)
			if tc.want == "" && tc.name != "token limit" {
				require.NotNil(t, err)
				assert.Nil(t, usage)
				assert.Empty(t, info.CapabilityProtocol)
				assert.NotContains(t, w.Body.String(), "event: message_stop")
				assert.NotContains(t, w.Body.String(), "event: response.completed")
				assert.Equal(t, strings.Contains(tc.body, text), info.StreamOutcome().PartialUsage != nil)
				return
			}
			require.Nil(t, err)
			require.NotNil(t, usage)
			assert.Contains(t, w.Body.String(), "event: response.completed")
			assert.Equal(t, tc.want, info.CapabilityProtocol)
		})
	}
}
