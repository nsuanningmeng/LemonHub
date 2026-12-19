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

func TestCapabilityResponsesJSONEvidence(t *testing.T) {
	const output = `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"reply"}]}]`
	for _, tc := range []struct {
		name, body, want string
		chat             bool
	}{
		{"native completed", `{"status":"completed","output":` + output + `}`, "responses", false},
		{"native function call", `{"output":[{"type":"function_call","name":"list_files","arguments":"{}"}]}`, "responses", false},
		{"native refusal", `{"output":[{"type":"message","content":[{"type":"refusal","refusal":"cannot answer"}]}]}`, "", false},
		{"native empty message", `{"status":"completed","output":[{"type":"message","content":[]}]}`, "", false},
		{"native error without type", `{"error":{"message":"rejected"},"output":` + output + `}`, "", false},
		{"native failed", `{"status":"failed","output":` + output + `}`, "", false},
		{"converted success", `{"output":` + output + `}`, "responses", true},
		{"converted incomplete", `{"status":"incomplete","output":` + output + `}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec, resp, info := newResponsesChatTestContext(t, tc.body, false)
			resp.Header.Set("Content-Type", "application/json")
			info.UpstreamModelName = "compatible-model"
			info.CapabilityProtocol = "responses"
			handler := OaiResponsesHandler
			info.RelayFormat = types.RelayFormatOpenAIResponses
			if tc.chat {
				handler = OaiResponsesToChatHandler
				info.RelayFormat = types.RelayFormatOpenAI
			}
			_, apiErr := handler(c, info, resp)
			if tc.name == "native empty message" || tc.name == "native failed" || tc.name == "native error without type" {
				require.NotNil(t, apiErr)
				assert.Empty(t, rec.Body.String())
				assert.Empty(t, info.CapabilityProtocol)
				return
			}
			require.Nil(t, apiErr)
			assert.Equal(t, http.StatusOK, rec.Code)
			if tc.chat {
				assert.Contains(t, rec.Body.String(), "reply")
			} else {
				assert.JSONEq(t, tc.body, rec.Body.String())
			}
			assert.Equal(t, tc.want, info.CapabilityProtocol)
		})
	}
}

func TestCapabilityResponsesStreamEvidence(t *testing.T) {
	prev := constant.StreamingTimeout
	constant.StreamingTimeout = 10
	t.Cleanup(func() { constant.StreamingTimeout = prev })
	const delta = "data: " + `{"type":"response.output_text.delta","delta":"reply"}` + "\n\n"
	const end = "data: " + `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":4,"output_tokens":2,"total_tokens":6}}}` + "\n\n"
	const incomplete = "data: " + `{"type":"response.incomplete","response":{"status":"incomplete"}}` + "\n\n"
	for _, tc := range []struct {
		name, mode, wire, want, visible string
	}{
		{"native complete", "native", delta + end, "responses", "reply"},
		{"native no output", "native", end, "", "response.completed"},
		{"native unconfirmed EOF", "native", delta, "", "reply"},
		{"native partial", "native", delta + incomplete, "", "response.incomplete"},
		{"chat complete", "chat", delta + end, "responses", "reply"},
		{"chat partial", "chat", delta + incomplete, "", "reply"},
		{"buffered complete", "buffered", delta + end, "responses", "reply"},
		{"buffered error on completion", "buffered", delta + strings.Replace(end, "{", `{"error":{"message":"failed"},`, 1), "", "reply"},
		{"buffered null error", "buffered", delta + strings.Replace(end, "{", `{"error":null,`, 1), "responses", "reply"},
		{"buffered transport done only", "buffered", delta + "data: [DONE]\n\n", "", "reply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, rec, resp, info := newResponsesChatTestContext(t, tc.wire, tc.mode != "buffered")
			info.UpstreamModelName = "compatible-model"
			info.CapabilityProtocol = "responses"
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
			if tc.wire == end || tc.mode == "buffered" && tc.want == "" {
				require.NotNil(t, apiErr)
				assert.Empty(t, rec.Body.String())
				assert.Empty(t, info.CapabilityProtocol)
				assert.Nil(t, usage)
				return
			}
			require.Nil(t, apiErr)
			assert.Contains(t, rec.Body.String(), tc.visible)
			if tc.want != "" {
				require.NotNil(t, usage)
				assert.Equal(t, 6, usage.TotalTokens)
			}
			assert.Equal(t, tc.want, info.CapabilityProtocol)
		})
	}
}
