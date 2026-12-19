package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCapabilityPreparationIsolatesSyntheticTraffic(t *testing.T) {
	previous := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 64, Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(previous) })
	settings := model_setting.GetGlobalSettings()
	old := *settings
	t.Cleanup(func() { *settings = old })
	settings.PassThroughRequestEnabled = false
	settings.ChatCompletionsToResponsesPolicy = model_setting.ChatCompletionsToResponsesPolicy{}

	// Even if conversion produces a tool declaration, the controller must
	// inspect that wire body before dispatch and no other check can run.
	payload := []byte(`{"model":"client-model","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"sample"}}]}`)
	c, info := passthroughTestContext(t, payload, false, "http://unused.invalid/v1/chat/completions", nil)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.Unmarshal(payload, &req))
	info.Request = &req
	info.CapabilityInput = new(int)
	info.CapabilityWire = func([]byte) { t.Error("synthetic probes must not be observed as real traffic") }

	before := common.GetDiskCacheStats()
	prepared, err := PrepareCapabilityRequest(c, info)
	require.NoError(t, err)
	assert.Equal(t, "sample", gjson.GetBytes(prepared.Body, "tools.0.function.name").String())
	assert.Nil(t, info.ToolChatRequest)
	assert.Nil(t, info.CapabilityInput)
	assert.Equal(t, before.ActiveDiskFiles, common.GetDiskCacheStats().ActiveDiskFiles, "release the replay cursor after reading exactly the stored size")

	// A native probe has no Chat DTO, so its format marker alone could turn
	// a paid capability sample into a scheduled tool check at dispatch.
	payload = []byte(`{"contents":[{"role":"user","parts":[{"text":"sample"}]}]}`)
	c, info = passthroughTestContext(t, payload, false, "http://unused.invalid", nil)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
	var gemini dto.GeminiChatRequest
	require.NoError(t, common.Unmarshal(payload, &gemini))
	info.Request, info.RelayFormat = &gemini, types.RelayFormatGemini
	prepared, err = PrepareCapabilityRequest(c, info)
	require.NoError(t, err)
	assert.Equal(t, "sample", gjson.GetBytes(prepared.Body, "contents.0.parts.0.text").Str)
	assert.Empty(t, info.NativeToolFormat)
	assert.Nil(t, info.ToolChatRequest)
}
