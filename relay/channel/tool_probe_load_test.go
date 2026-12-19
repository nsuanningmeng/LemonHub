package channel

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiToolProbePressureKeepsNativeRequestAndPolicy(t *testing.T) {
	toolCompatibilityTestDB(t)
	var calls atomic.Int32
	data := []byte(`{"contents":[{"role":"user","parts":[{"text":"Paris?"}]}],"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"OBJECT"}}]}]}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		payload, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, data, payload)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/model:generateContent", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatGemini,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeGemini, ApiType: constant.APITypeGemini,
			UpstreamModelName: "model", NativeToolFormat: types.RelayFormatGemini,
			ChannelSetting: dto.ChannelSettings{ToolCallCompatibilityEnabled: true},
			ToolChatRequest: &dto.GeneralOpenAIRequest{Model: "model", Tools: []dto.ToolCallRequest{
				{Type: "function", Function: dto.FunctionRequest{Name: "weather"}},
			}},
		},
	}
	require.True(t, toolWaiting.TryAcquire(toolWorkBytes))
	defer toolWaiting.Release(toolWorkBytes)
	resp, err := DoApiRequest(contextHTTPAdaptor{target: server.URL + "/v1beta/models/model:generateContent"}, c, info, bytes.NewReader(data))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.NotNil(t, info.ToolCompatibility)
	assert.True(t, info.ToolCompatibility.NativeOnly)
	assert.True(t, info.ToolCompatibility.Allowed["weather"])
	assert.EqualValues(t, 1, calls.Load())
}
