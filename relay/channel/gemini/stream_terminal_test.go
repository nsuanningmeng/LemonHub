package gemini

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiChatStreamDedicatedFinishAndUsage(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	for _, tc := range []struct {
		name, frames, wantReason string
		wantTools                int
	}{
		{"length", `data: {"candidates":[{"content":{"parts":[{"text":"par"},{"text":"tial"}]},"finishReason":"MAX_TOKENS"}]}`, "length", 0},
		{"end of stream", `data: {"candidates":[{"content":{"parts":[{"text":"partial"}]}}]}`, "stop", 0},
		{"tools across frames", `data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"run","args":{"id":1}}}]}}]}

data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"check","args":{"id":2}}}]},"finishReason":"STOP"}]}

data: {"candidates":[{"finishReason":"STOP"}]}`, "tool_calls", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{IsStream: true, RelayFormat: types.RelayFormatOpenAI, DisablePing: true, ShouldIncludeUsage: true,
				OriginModelName: "alias", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "private-name", IsModelMapped: true}}
			wire := tc.frames + "\n\n" + `data: {"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13}}` + "\n\ndata: [DONE]\n\n"
			usage, apiErr := GeminiChatStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(wire))})
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 13, usage.TotalTokens)
			body := recorder.Body.String()
			assert.NotContains(t, body, "private-name")
			var text string
			var finishes []string
			var arguments []string
			var usageTail bool
			for _, line := range strings.Split(body, "\n") {
				data, ok := strings.CutPrefix(line, "data: ")
				if !ok || data == "[DONE]" {
					continue
				}
				var chunk dto.ChatCompletionsStreamResponse
				require.NoError(t, common.UnmarshalJsonStr(data, &chunk))
				if chunk.Usage != nil {
					require.Len(t, finishes, 1)
					assert.Empty(t, chunk.Choices)
					assert.Equal(t, 13, chunk.Usage.TotalTokens)
					usageTail = true
				}
				for _, choice := range chunk.Choices {
					if choice.FinishReason != nil {
						assert.Nil(t, choice.Delta.Content)
						assert.Empty(t, choice.Delta.ToolCalls)
						finishes = append(finishes, *choice.FinishReason)
						continue
					}
					assert.Empty(t, finishes)
					text += choice.Delta.GetContentString()
					for _, tool := range choice.Delta.ToolCalls {
						if tool.Function.Arguments == "" {
							continue
						}
						require.NotNil(t, tool.Index)
						assert.Equal(t, len(arguments), *tool.Index)
						arguments = append(arguments, tool.Function.Arguments)
					}
				}
			}
			assert.Equal(t, []string{tc.wantReason}, finishes)
			assert.True(t, usageTail)
			if tc.wantTools > 0 {
				assert.Equal(t, []string{`{"id":1}`, `{"id":2}`}, arguments)
			} else {
				assert.Equal(t, "partial", text)
			}
		})
	}
}

func TestGeminiClaudeTerminalOnlyStreamSendsOneStartAndFinalUsage(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info := &relaycommon.RelayInfo{IsStream: true, RelayFormat: types.RelayFormatClaude, DisablePing: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-neon"}}
	wire := `data: {"candidates":[{"finishReason":"MAX_TOKENS"}]}

data: {"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13}}

data: [DONE]

`
	usage, apiErr := GeminiChatStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(wire))})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 13, usage.TotalTokens)
	body := recorder.Body.String()
	assert.Equal(t, 1, strings.Count(body, "event: message_start"))
	assert.Equal(t, 1, strings.Count(body, "event: message_delta"))
	assert.Equal(t, 1, strings.Count(body, "event: message_stop"))
	assert.Contains(t, body, `"stop_reason":"max_tokens"`)
	assert.Contains(t, body, `"output_tokens":3`)
}

func TestGeminiChatStreamEmbeddedErrorDoesNotComplete(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatClaude} {
		t.Run(string(format), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{IsStream: true, RelayFormat: format, DisablePing: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-neon"}}
			wire := `data: {"candidates":[{"content":{"parts":[{"text":"partial"}]}}],"error":null}

data: {"error":{"code":503,"message":"private-error"}}

data: [DONE]

`
			_, apiErr := GeminiChatStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(wire))})
			body := recorder.Body.String()
			assert.Contains(t, body, "partial")
			assert.NotContains(t, body, `"finish_reason":"stop"`)
			assert.NotContains(t, body, "[DONE]")
			assert.NotContains(t, body, "message_stop")
			assert.NotContains(t, body, "private-error")
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.NotContains(t, apiErr.Error(), "private-error")
		})
	}
}
