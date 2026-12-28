package minimax

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpeechUsesMappedModelAfterMetadata(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: "alias", RelayMode: constant.RelayModeAudioSpeech, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "speech-2.6-turbo", IsModelMapped: true}}
	body, err := (&Adaptor{}).ConvertAudioRequest(c, info, dto.AudioRequest{Model: "alias", Input: "hello", Metadata: []byte(`{"model":"other","voice_setting":{"voice_id":"v1"}}`)})
	require.NoError(t, err)
	var got MiniMaxTTSRequest
	require.NoError(t, common.DecodeJson(body, &got))
	assert.Equal(t, "speech-2.6-turbo", got.Model)
	assert.Equal(t, "v1", got.VoiceSetting.VoiceID)
}
