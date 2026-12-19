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

func TestChatJSONDeliveryAndUsage(t *testing.T) {
	const text = `{"message":{"role":"assistant","content":"reply"},"finish_reason":"stop"}`
	const empty = `{"message":{"role":"assistant","content":"  "},"finish_reason":"stop"}`
	for _, tc := range []struct {
		name, choice string
		wantError    bool
		responses    bool
	}{
		{"text", text, false, false},
		{"text parts", `{"message":{"content":[{"type":"text","text":"hello"}]}}`, false, false},
		{"tool", `{"message":{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"search","arguments":"{}"}}]},"finish_reason":"tool_calls"}`, false, false},
		{"no choice", "", true, false},
		{"whitespace", empty, true, false},
		{"blocked", `{"message":{"role":"assistant","content":"blocked"},"finish_reason":"content_filter"}`, false, false},
		{"converted", text, false, true},
		{"converted whitespace", empty, true, true},
		{"converted echoed user", strings.Replace(text, "assistant", "user", 1), false, true},
		{"converted upstream error", strings.Replace(text, "stop", "error", 1), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			info.IsStream = false
			body := `{"choices":[` + tc.choice + `],"usage":{"prompt_tokens":23,"completion_tokens":4,"total_tokens":27}}`
			handler := OpenaiHandler
			if tc.responses {
				info.RelayFormat = types.RelayFormatOpenAIResponses
				handler = OaiChatToResponsesHandler
			}
			usage, apiErr := handler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
			if tc.wantError {
				require.NotNil(t, apiErr)
				assert.Nil(t, usage)
				assert.Empty(t, w.Body.String())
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
		})
	}
}

func TestChatStreamDeliveryAndPartialUsage(t *testing.T) {
	const text = "data: " + `{"choices":[{"index":0,"delta":{"role":"assistant","content":"reply"}}]}` + "\n\n"
	const stop = "data: " + `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	const usage = "data: " + `{"choices":[],"usage":{"prompt_tokens":23,"completion_tokens":4,"total_tokens":27}}` + "\n\n"
	const done = "data: [DONE]\n\n"
	for _, tc := range []struct {
		name, body                    string
		responses, wantError, partial bool
	}{
		{name: "reply", body: text + stop + usage + done},
		{name: "premature eof", body: text, wantError: true, partial: true},
		{name: "missing finish", body: text + usage + done},
		{name: "no output", body: stop + usage + done, wantError: true},
		{name: "converted", body: text + stop + usage + done, responses: true},
		{name: "converted no output", body: stop + usage + done, responses: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, info := streamFrameFixture(t, w)
			handler := OaiStreamHandler
			if tc.responses {
				info.RelayFormat = types.RelayFormatOpenAIResponses
				handler = OaiChatToResponsesStreamHandler
			}
			u, apiErr := handler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))})
			if tc.wantError {
				require.NotNil(t, apiErr)
				assert.Nil(t, u)
				assert.NotContains(t, w.Body.String(), "[DONE]")
				assert.NotContains(t, w.Body.String(), "response.completed")
				if tc.partial {
					assert.Contains(t, w.Body.String(), "reply")
					assert.NotNil(t, info.StreamOutcome().PartialUsage)
				} else {
					assert.Nil(t, info.StreamOutcome().PartialUsage)
				}
				return
			}
			require.Nil(t, apiErr)
			require.NotNil(t, u)
			assert.Equal(t, 27, u.TotalTokens)
			assert.Contains(t, w.Body.String(), "reply")
		})
	}
}

func TestChatEmbeddedErrorDiscardsOutput(t *testing.T) {
	w := httptest.NewRecorder()
	c, info := streamFrameFixture(t, w)
	info.IsStream = false
	body := `{"error":{"message":"failed","type":"server_error"},"choices":[{"message":{"content":"partial"}}]}`
	_, apiErr := OpenaiHandler(c, info, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))})
	require.NotNil(t, apiErr)
	assert.Empty(t, w.Body.String())
}
