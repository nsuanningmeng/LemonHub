package service

import (
	"bytes"
	"encoding/binary"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWhisperDefaultMinuteCharge(t *testing.T) {
	previous := constant.CountToken
	constant.CountToken = true
	t.Cleanup(func() { constant.CountToken = previous })

	// A minute of mono 16-bit PCM, so the test follows the actual duration estimator.
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "minute.wav")
	require.NoError(t, err)
	const rate, size = 8000, 60 * 8000 * 2
	for _, field := range []any{
		[]byte("RIFF"), uint32(36 + size), []byte("WAVEfmt "), uint32(16),
		uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16),
		[]byte("data"), uint32(size), make([]byte, size),
	} {
		require.NoError(t, binary.Write(file, binary.LittleEndian, field))
	}
	require.NoError(t, form.Close())

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/transcriptions", &body)
	ctx.Request.Header.Set("Content-Type", form.FormDataContentType())
	t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAIAudio,
		RelayMode:       relayconstant.RelayModeAudioTranscription,
		OriginModelName: "whisper-1",
		PriceData: hosttypes.PriceData{
			ModelRatio:     ratio_setting.GetDefaultModelRatioMap()["whisper-1"],
			GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1},
		},
	}
	tokens, err := EstimateRequestToken(ctx, &types.TokenCountMeta{}, info)
	require.NoError(t, err)
	require.Equal(t, 1000, tokens)

	// Whisper returns text without token usage, so OpenaiSTTHandler bills the estimate as input.
	usage := &dto.Usage{PromptTokens: tokens, TotalTokens: tokens}
	summary := calculateTextQuotaSummary(ctx, info, usage)
	assert.Equal(t, 3000, summary.Quota) // $0.006 at 500,000 quota units per dollar
}
