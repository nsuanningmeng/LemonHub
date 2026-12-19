package openai

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesJSONDelivery(t *testing.T) {
	const output = `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"reply"}]}]`
	for _, tc := range []struct {
		name, body string
		wantError  bool
		chat       bool
	}{
		{"native completed", `{"status":"completed","output":` + output + `}`, false, false},
		{"native function call", `{"output":[{"type":"function_call","name":"list_files","arguments":"{}"}]}`, false, false},
		{"native refusal", `{"output":[{"type":"message","content":[{"type":"refusal","refusal":"cannot answer"}]}]}`, false, false},
		{"native empty message", `{"status":"completed","output":[{"type":"message","content":[]}]}`, true, false},
		{"native error without type", `{"error":{"message":"rejected"},"output":` + output + `}`, true, false},
		{"native failed", `{"status":"failed","output":` + output + `}`, true, false},
		{"converted success", `{"output":` + output + `}`, false, true},
		{"converted incomplete", `{"status":"incomplete","output":` + output + `}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec, resp, info := newResponsesChatTestContext(t, tc.body, false)
			resp.Header.Set("Content-Type", "application/json")
			info.UpstreamModelName = "compatible-model"
			handler := OaiResponsesHandler
			info.RelayFormat = types.RelayFormatOpenAIResponses
			if tc.chat {
				handler = OaiResponsesToChatHandler
				info.RelayFormat = types.RelayFormatOpenAI
			}
			_, apiErr := handler(c, info, resp)
			if tc.wantError {
				require.NotNil(t, apiErr)
				assert.Empty(t, rec.Body.String())
				return
			}
			require.Nil(t, apiErr)
			assert.Equal(t, http.StatusOK, rec.Code)
			if tc.chat {
				assert.Contains(t, rec.Body.String(), "reply")
			} else {
				assert.JSONEq(t, tc.body, rec.Body.String())
			}
		})
	}
}

func TestResponsesStreamDeliveryAndUsage(t *testing.T) {
	prev := constant.StreamingTimeout
	constant.StreamingTimeout = 10
	t.Cleanup(func() { constant.StreamingTimeout = prev })
	const delta = "data: " + `{"type":"response.output_text.delta","delta":"reply"}` + "\n\n"
	const end = "data: " + `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":4,"output_tokens":2,"total_tokens":6}}}` + "\n\n"
	const incomplete = "data: " + `{"type":"response.incomplete","response":{"status":"incomplete"}}` + "\n\n"
	for _, tc := range []struct {
		name, mode, wire string
		wantError        bool
		visible          string
		reportedTokens   int
	}{
		{"native complete", "native", delta + end, false, "reply", 6},
		{"native no output", "native", end, true, "", 0},
		{"native unconfirmed EOF", "native", delta, false, "reply", 0},
		{"native partial", "native", delta + incomplete, false, "response.incomplete", 0},
		{"chat complete", "chat", delta + end, false, "reply", 6},
		{"chat partial", "chat", delta + incomplete, false, "reply", 0},
		{"buffered complete", "buffered", delta + end, false, "reply", 6},
		{"buffered error on completion", "buffered", delta + strings.Replace(end, "{", `{"error":{"message":"failed"},`, 1), true, "", 0},
		{"buffered null error", "buffered", delta + strings.Replace(end, "{", `{"error":null,`, 1), false, "reply", 6},
		{"buffered transport done only", "buffered", delta + "data: [DONE]\n\n", true, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec, resp, info := newResponsesChatTestContext(t, tc.wire, tc.mode != "buffered")
			info.UpstreamModelName = "compatible-model"
			handler := OaiResponsesStreamHandler
			switch tc.mode {
			case "native":
				info.RelayFormat = types.RelayFormatOpenAIResponses
			case "chat":
				handler = OaiResponsesToChatStreamHandler
			case "buffered":
				handler = OaiResponsesToChatBufferedStreamHandler
			}
			usage, apiErr := handler(c, info, resp)
			if tc.wantError {
				require.NotNil(t, apiErr)
				assert.Empty(t, rec.Body.String())
				assert.Nil(t, usage)
				return
			}
			require.Nil(t, apiErr)
			assert.Contains(t, rec.Body.String(), tc.visible)
			require.NotNil(t, usage)
			if tc.wire == delta {
				assert.Contains(t, rec.Body.String(), "response.failed")
				assert.Same(t, usage, info.StreamOutcome().PartialUsage)
			}
			if tc.reportedTokens != 0 {
				assert.Equal(t, tc.reportedTokens, usage.TotalTokens)
			}
		})
	}
}
