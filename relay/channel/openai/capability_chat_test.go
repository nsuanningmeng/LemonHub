package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityChatJSONEvidence(t *testing.T) {
	const text = `{"message":{"role":"assistant","content":"reply"},"finish_reason":"stop"}`
	const empty = `{"message":{"role":"assistant","content":"  "},"finish_reason":"stop"}`
	for _, tc := range []struct {
		name, choice, want string
		responses          bool
	}{
		{"text", text, "chat", false},
		{"text parts", `{"message":{"content":[{"type":"text","text":"hello"}]}}`, "chat", false},
		{"tool", `{"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"search","arguments":"{}"}}]},"finish_reason":"tool_calls"}`, "chat", false},
		{"no choice", "", "", false},
		{"whitespace", empty, "", false},
		{"blocked", `{"message":{"role":"assistant","content":"blocked"},"finish_reason":"content_filter"}`, "", false},
		{"converted", text, "chat", true},
		{"converted whitespace", empty, "", true},
		{"converted echoed user", strings.Replace(text, "assistant", "user", 1), "", true},
		{"converted upstream error", strings.Replace(text, "stop", "error", 1), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = false
			info.CapabilityProtocol = "chat"
			body := `{"choices":[` + tc.choice + `],"usage":{"prompt_tokens":23,"completion_tokens":4,"total_tokens":27}}`
			handler := OpenaiHandler
			if tc.responses {
				info.RelayFormat = types.RelayFormatOpenAIResponses
				handler = OaiChatToResponsesHandler
			}
			usage, apiErr := handler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
			if tc.choice == "" || tc.choice == empty || tc.name == "converted upstream error" {
				require.NotNil(t, apiErr)
				assert.Nil(t, usage)
				assert.Empty(t, w.Body.String())
				assert.Empty(t, info.CapabilityProtocol)
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 27, usage.TotalTokens)
			if tc.responses {
				assert.Contains(t, w.Body.String(), `"object":"response"`)
			} else {
				assert.JSONEq(t, body, w.Body.String())
			}
			assert.Equal(t, tc.want, info.CapabilityProtocol)
		})
	}
}

func TestCapabilityChatStreamEvidence(t *testing.T) {
	const text = "data: " + `{"choices":[{"index":0,"delta":{"role":"assistant","content":"reply"}}]}` + "\n\n"
	const stop = "data: " + `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	const usage = "data: " + `{"choices":[],"usage":{"prompt_tokens":23,"completion_tokens":4,"total_tokens":27}}` + "\n\n"
	const done = "data: [DONE]\n\n"
	for _, tc := range []struct {
		name, body, want, visible string
		responses                 bool
	}{
		{"reply", text + stop + usage + done, "chat", "reply", false},
		{"premature eof", text, "", "reply", false},
		{"missing finish", text + usage + done, "", "reply", false},
		{"no output", stop + usage + done, "", "[DONE]", false},
		{"converted", text + stop + usage + done, "chat", "reply", true},
		{"converted no output", stop + usage + done, "", "response.completed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.CapabilityProtocol = "chat"
			handler := OaiStreamHandler
			if tc.responses {
				info.RelayFormat = types.RelayFormatOpenAIResponses
				handler = OaiChatToResponsesStreamHandler
			}
			u, apiErr := handler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))})
			if tc.body == text || tc.body == stop+usage+done {
				require.NotNil(t, apiErr)
				assert.Nil(t, u)
				assert.Empty(t, info.CapabilityProtocol)
				assert.NotContains(t, w.Body.String(), "[DONE]")
				assert.NotContains(t, w.Body.String(), "response.completed")
				if tc.body == text {
					assert.Contains(t, w.Body.String(), "reply")
					assert.NotNil(t, info.StreamOutcome().PartialUsage)
				} else {
					assert.Nil(t, info.StreamOutcome().PartialUsage)
				}
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, u)
			if strings.Contains(tc.body, usage) {
				assert.Equal(t, 27, u.TotalTokens)
			}
			assert.Contains(t, w.Body.String(), tc.visible)
			assert.Equal(t, tc.want, info.CapabilityProtocol)
		})
	}
}

func TestCapabilityChatEmbeddedError(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.IsStream = false
	info.CapabilityProtocol = "chat"
	body := `{"error":{"message":"failed","type":"server_error"},"choices":[{"message":{"content":"partial"}}]}`
	_, apiErr := OpenaiHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, apiErr)
	assert.Empty(t, w.Body.String())
	assert.Empty(t, info.CapabilityProtocol)
}
