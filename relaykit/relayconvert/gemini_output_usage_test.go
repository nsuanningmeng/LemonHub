package relayconvert

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiOutputTotalsAcrossBridges(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		total, prompt, output, candidates int
	}{
		{"separate", 24210, 22125, 2080, 1056},
		{"included", 23186, 22125, 1056, 32},
		{"total missing", 0, 22125, 2080, 1056},
		{"no measured prompt", 23181, 0, 2080, 1056},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := &dto.GeminiChatResponse{
				Candidates: []dto.GeminiChatCandidate{{Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "ok"}}}}},
				UsageMetadata: dto.GeminiUsageMetadata{
					PromptTokenCount: tc.prompt, ToolUsePromptTokenCount: 5, CandidatesTokenCount: 1056, ThoughtsTokenCount: 1024, TotalTokenCount: tc.total,
				},
			}
			for _, target := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude} {
				out, err := ConvertResponse(nil, &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: "gemini-4-carbon"}, target, reply)
				require.NoError(t, err)
				require.NotNil(t, out.Usage)
				require.NotNil(t, out.Usage.BillingUsage)
				m := out.Usage.BillingUsage.GeminiUsageMetadata
				require.NotNil(t, m)
				assert.Equal(t, tc.candidates, m.CandidatesTokenCount, target)
				assert.Equal(t, tc.output, m.CandidatesTokenCount+m.ThoughtsTokenCount, target)
				assert.Equal(t, 1056, reply.UsageMetadata.CandidatesTokenCount, "native frame must remain untouched")
			}
		})
	}
}
