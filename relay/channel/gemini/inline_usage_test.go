package gemini

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"
)

func TestGeminiInlineUsageFallback(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	inline := func(mimeType, data string) dto.GeminiPart {
		return dto.GeminiPart{InlineData: &dto.GeminiInlineData{MimeType: mimeType, Data: data}}
	}
	pcm := base64.StdEncoding.EncodeToString(make([]byte, 4800)) // mono 100 ms at 24 kHz
	audio := inline("audio/L16;codec=pcm; rate=24000", pcm)
	image := inline("IMAGE/PNG", "iVBORw0KGgo=")
	promptOnly := dto.GeminiUsageMetadata{
		PromptTokenCount: 90, ToolUsePromptTokenCount: 10, TotalTokenCount: 100, CachedContentTokenCount: 20,
		CandidatesTokensDetails: []dto.GeminiPromptTokensDetails{
			{Modality: "AUDIO", TokenCount: 999},
			{Modality: "IMAGE", TokenCount: 998},
		},
	}
	for _, tc := range []struct {
		name       string
		parts      []dto.GeminiPart
		metadata   dto.GeminiUsageMetadata
		completion int
		audio      int
	}{
		{"aggregate before rounding", []dto.GeminiPart{audio, audio, audio}, dto.GeminiUsageMetadata{}, 8, 8},
		{"stereo PCM", []dto.GeminiPart{inline("audio/pcm;rate=24000;channels=2", pcm)}, dto.GeminiUsageMetadata{}, 2, 2},
		{"not measurable", []dto.GeminiPart{inline("audio/mpeg", pcm), inline("audio/l16;rate=24000", "AA=="), inline("audio/l16;rate=24000", "Ax!!"), inline("audio/l16;rate=1", pcm), inline("image/png", ""), inline("video/mp4", pcm)}, dto.GeminiUsageMetadata{}, 0, 0},
		{"invalid PCM clears stale audio", []dto.GeminiPart{inline("audio/l16;rate=24000", "Ax!!")}, promptOnly, 0, 0},
		{"replace stale audio", []dto.GeminiPart{audio}, promptOnly, 3, 3},
		{"text takes precedence", []dto.GeminiPart{{Text: "hello"}, audio}, promptOnly, service.EstimateTokenByModel("gemini-tts", "hello"), 0},
		{"image removes stale audio", []dto.GeminiPart{image}, promptOnly, 1400, 0},
		{"mixed image and audio", []dto.GeminiPart{image, audio}, promptOnly, 1403, 3},
		{"saturated total", []dto.GeminiPart{audio}, dto.GeminiUsageMetadata{PromptTokenCount: common.MaxQuota, TotalTokenCount: common.MaxQuota}, 3, 3},
		{"authoritative completion", []dto.GeminiPart{audio}, dto.GeminiUsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 42, TotalTokenCount: 142}, 42, 0},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatGemini, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-tts"}}
				info.SetEstimatePromptTokens(100)
				var body bytes.Buffer
				frames := [][]dto.GeminiPart{tc.parts}
				if stream {
					frames = nil
					for _, part := range tc.parts {
						frames = append(frames, []dto.GeminiPart{part})
					}
				}
				for i, parts := range frames {
					frame := dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{Content: dto.GeminiChatContent{Role: "model", Parts: parts}}}}
					if i == len(frames)-1 {
						frame.Candidates[0].FinishReason = common.GetPointer("STOP")
						frame.UsageMetadata = tc.metadata
					}
					raw, err := common.Marshal(frame)
					require.NoError(t, err)
					if frame.UsageMetadata.CandidatesTokenCount == 0 {
						// Exercise missing output, not an explicit provider count of zero.
						raw, err = sjson.DeleteBytes(raw, "usageMetadata.candidatesTokenCount")
						require.NoError(t, err)
					}
					if stream {
						body.WriteString("data: ")
					}
					body.Write(raw)
					body.WriteString("\n\n")
				}
				resp := &http.Response{Body: io.NopCloser(&body)}
				var usage *dto.Usage
				var apiErr *types.NewAPIError
				if stream {
					usage, apiErr = geminiStreamHandler(c, info, resp, func(string, *dto.GeminiChatResponse) bool { return true })
				} else {
					usage, apiErr = GeminiChatHandler(c, info, resp)
				}
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				prompt, total := 100, 100+tc.completion
				if tc.metadata.PromptTokenCount == common.MaxQuota {
					prompt, total = common.MaxQuota, common.MaxQuota
					require.NotNil(t, info.QuotaClamp)
					assert.Equal(t, common.QuotaClampOverflow, info.QuotaClamp.Kind)
				} else {
					assert.Nil(t, info.QuotaClamp)
				}
				assert.Equal(t, prompt, usage.PromptTokens)
				assert.Equal(t, tc.completion, usage.CompletionTokens)
				assert.Equal(t, tc.audio, usage.CompletionTokenDetails.AudioTokens)
				assert.Equal(t, total, usage.TotalTokens)
				require.NotNil(t, usage.BillingUsage)
				meta := usage.BillingUsage.GeminiUsageMetadata
				require.NotNil(t, meta)
				assert.Equal(t, total, meta.TotalTokenCount)
				assert.Equal(t, tc.completion, meta.CandidatesTokenCount)
				assert.Equal(t, tc.metadata.CachedContentTokenCount, meta.CachedContentTokenCount)
				assert.Equal(t, tc.metadata.ToolUsePromptTokenCount, meta.ToolUsePromptTokenCount)
				settled := buildUsageFromGeminiMetadata(meta, 0)
				params := service.BuildTieredTokenParams(&settled, false, map[string]bool{"ao": true, "img_o": true})
				assert.Zero(t, params.ImgO)
				assert.Equal(t, float64(tc.audio), params.AO)
				assert.Equal(t, float64(tc.completion-tc.audio), params.C)
			})
		}
	}
}
