package relay

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/require"
)

func TestResponsesClientSearchGeminiRetry(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	old := settings.PassThroughRequestEnabled
	settings.PassThroughRequestEnabled = false
	t.Cleanup(func() { settings.PassThroughRequestEnabled = old })
	raw := []byte(`{"model":"client-model","previous_response_id":"resp_1","input":[{"type":"tool_search_output","execution":"client","call_id":"s1","status":"completed","tools":[]}]}`)
	c, info := passthroughTestContext(t, raw, false, "http://127.0.0.1:1", nil)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
	c.Request.URL.Path = "/v1/responses"
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.Unmarshal(raw, &req))
	info.Request = &req
	info.RequestURLPath = c.Request.URL.Path
	info.RelayMode = relayconstant.RelayModeResponses
	info.RelayFormat = types.RelayFormatOpenAIResponses
	err := ResponsesHelper(c, info)
	require.NotNil(t, err)
	require.Equal(t, http.StatusBadGateway, err.StatusCode, err.Error())
	require.Equal(t, types.ErrorCodeConvertRequestFailed, err.GetErrorCode())
	require.False(t, types.IsSkipRetryError(err))
}
