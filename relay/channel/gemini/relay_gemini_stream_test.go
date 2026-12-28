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

func TestGeminiChatStreamSeparatesToolDeltasAndFinishes(t *testing.T) {
	timeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() { constant.StreamingTimeout = timeout })
	for _, tc := range []struct{ reason, want string }{{"STOP", "tool_calls"}, {"MAX_TOKENS", "length"}, {"SAFETY", "content_filter"}} {
		t.Run(tc.reason, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, IsStream: true, DisablePing: true, OriginModelName: "gemini-test", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-test"}}
			body := `data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"one","args":{"n":1}}}]}}]}

data: {"candidates":[{"content":{"parts":[{"text":"next"},{"functionCall":{"name":"two","args":{"n":2}}}]},"finishReason":"` + tc.reason + `"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}

data: [DONE]

`
			_, apiErr := GeminiChatStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
			require.Nil(t, apiErr)
			var args, finishes []string
			var indices []int
			var text string
			for _, line := range strings.Split(recorder.Body.String(), "\n") {
				data, ok := strings.CutPrefix(line, "data: ")
				if !ok || data == "[DONE]" {
					continue
				}
				var chat dto.ChatCompletionsStreamResponse
				require.NoError(t, common.UnmarshalJsonStr(data, &chat))
				for _, choice := range chat.Choices {
					require.Empty(t, finishes, "received data after finish")
					if choice.FinishReason != nil {
						finishes = append(finishes, *choice.FinishReason)
						assert.Equal(t, dto.ChatCompletionsStreamResponseChoiceDelta{}, choice.Delta)
					}
					text += choice.Delta.GetContentString()
					for _, tool := range choice.Delta.ToolCalls {
						if tool.Function.Arguments != "" {
							require.NotNil(t, tool.Index)
							indices = append(indices, *tool.Index)
							args = append(args, tool.Function.Arguments)
						}
					}
				}
			}
			assert.Equal(t, "next", text)
			assert.Equal(t, []int{0, 1}, indices)
			assert.Equal(t, []string{`{"n":1}`, `{"n":2}`}, args)
			assert.Equal(t, []string{tc.want}, finishes)
		})
	}
}
