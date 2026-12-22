package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type customToolAdaptor struct {
	channel.Adaptor
	wire []byte
}

func (a *customToolAdaptor) ConvertOpenAIResponsesRequest(_ *gin.Context, _ *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return request, nil
}

func (a *customToolAdaptor) DoRequest(_ *gin.Context, _ *relaycommon.RelayInfo, body io.Reader) (any, error) {
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	a.wire = data
	const reply = `{"status":"completed","output":[{"type":"custom_tool_call","status":"completed","id":"ct","call_id":"call_patch","name":"patch","input":"ok"}],"usage":{"input_tokens":6,"output_tokens":8,"total_tokens":14}}`
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply))}, nil
}

func TestChatViaResponsesPreservesCustomToolSelection(t *testing.T) {
	for _, override := range []bool{false, true} {
		writer := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(writer)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		var req dto.GeneralOpenAIRequest
		require.NoError(t, common.UnmarshalJsonStr(`{"model":"test","messages":[{"role":"user","content":"edit"}],"tools":[{"type":"custom","name":"patch"}],"tool_choice":{"type":"custom","custom":{"name":"patch"}}}`, &req))
		info := &relaycommon.RelayInfo{Request: &req, RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "test"}}
		info.ParamOverride = map[string]any{"temperature": 0}
		if override {
			info.ParamOverride["tool_choice"] = "auto"
		}
		adaptor := &customToolAdaptor{}
		usage, apiErr := chatCompletionsViaResponses(c, info, adaptor, &req)
		if override {
			require.NotNil(t, apiErr)
			assert.True(t, types.IsSkipRetryError(apiErr))
			assert.Empty(t, adaptor.wire)
			assert.Nil(t, usage)
			continue
		}
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		assert.Equal(t, 8, usage.CompletionTokens)
		assert.JSONEq(t, `[{"type":"custom","name":"patch"}]`, gjson.GetBytes(adaptor.wire, "tools").Raw)
		assert.JSONEq(t, `{"type":"custom","name":"patch"}`, gjson.GetBytes(adaptor.wire, "tool_choice").Raw)
		assert.Equal(t, "0", gjson.GetBytes(adaptor.wire, "temperature").Raw)
		assert.JSONEq(t, `[{"type":"custom","id":"call_patch","custom":{"name":"patch","input":"ok"}}]`, gjson.Get(writer.Body.String(), "choices.0.message.tool_calls").Raw)
	}
}
