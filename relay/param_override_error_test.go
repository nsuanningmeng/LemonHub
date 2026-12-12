package relay

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageHelperDistinguishesRequestAndChannelErrors(t *testing.T) {
	oldGlobal := model_setting.GetGlobalSettings().PassThroughRequestEnabled
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	t.Cleanup(func() { model_setting.GetGlobalSettings().PassThroughRequestEnabled = oldGlobal })
	condition := func(mode string, value any) map[string]any {
		return map[string]any{"operations": []any{map[string]any{
			"path": "size", "mode": "set", "value": "1024x1024",
			"conditions": []any{map[string]any{"path": "quality", "mode": mode, "value": value}},
		}}}
	}
	for _, tc := range []struct {
		name        string
		channelType int
		passthrough bool
		override    map[string]any
		code        types.ErrorCode
		status      int
	}{
		{"adaptor conversion", constant.ChannelTypeAnthropic, false, nil, types.ErrorCodeConvertRequestFailed, 500},
		{"numeric comparison", constant.ChannelTypeOpenAI, false, condition("gt", 1), types.ErrorCodeInvalidRequest, 400},
		{"equality comparison", constant.ChannelTypeOpenAI, false, condition("full", 1), types.ErrorCodeInvalidRequest, 400},
		{"passthrough comparison", constant.ChannelTypeOpenAI, true, condition("gt", 1), types.ErrorCodeInvalidRequest, 400},
		{"invalid numeric rule", constant.ChannelTypeOpenAI, false, condition("gt", "1"), types.ErrorCodeChannelParamOverrideInvalid, 500},
		{"unsupported comparison", constant.ChannelTypeOpenAI, false, condition("between", 1), types.ErrorCodeChannelParamOverrideInvalid, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := imageOutboundContext(t, []byte(`{"model":"client-model","prompt":"a cat","quality":"high"}`), tc.channelType, "https://unused.invalid", tc.override, tc.passthrough)
			apiErr := ImageHelper(c, info)
			require.NotNil(t, apiErr)
			assert.Equal(t, tc.code, apiErr.GetErrorCode())
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.Equal(t, tc.code == types.ErrorCodeChannelParamOverrideInvalid, types.IsChannelError(apiErr))
			assert.True(t, types.IsSkipRetryError(apiErr))
			if tc.status == http.StatusBadRequest {
				assert.NotContains(t, apiErr.Error(), "high")
			}
		})
	}
}
