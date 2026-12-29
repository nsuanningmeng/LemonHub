package common_test

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
)

func TestDeepSeekModelEndpoints(t *testing.T) {
	assert.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI, constant.EndpointTypeOpenAIResponse, constant.EndpointTypeAnthropic}, common.GetEndpointTypesByChannelType(constant.ChannelTypeDeepSeek, "deepseek-flash"))
	for _, kind := range []int{constant.ChannelTypeDeepSeek, constant.ChannelTypeNewAPI} {
		assert.Equal(t, []constant.EndpointType{constant.EndpointTypeDeepSeekToolsSearch}, common.GetEndpointTypesByChannelType(kind, constant.DeepSeekSearchModel))
		assert.Equal(t, []constant.EndpointType{constant.EndpointTypeDeepSeekToolsFetch}, common.GetEndpointTypesByChannelType(kind, constant.DeepSeekFetchModel))
	}
}

func TestImageOnlyModelsAdvertiseImageEndpoint(t *testing.T) {
	for _, name := range []string{"gpt-image-2", "gpt-image-1-mini", "dall-e-2", "chatgpt-image-latest"} {
		assert.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, name))
	}
	for _, name := range []string{"vendor/gpt-image-2", "gpt-image-2-chat", "gpt-4o", "gemini-2.5-flash-image"} {
		assert.Contains(t, common.GetEndpointTypesByChannelType(constant.ChannelTypeOpenAI, name), constant.EndpointTypeOpenAI)
	}
}
