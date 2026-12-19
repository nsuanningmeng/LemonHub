package service

import (
	"net/http/httptest"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiSettlementPricesReconciledOutputOnce(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		reported                  dto.GeminiUsageMetadata
		prompt, completion, quota int
	}{
		{"separate", dto.GeminiUsageMetadata{PromptTokenCount: 44170, CandidatesTokenCount: 652, ThoughtsTokenCount: 632, TotalTokenCount: 45454}, 44170, 1284, 46738},
		{"included", dto.GeminiUsageMetadata{PromptTokenCount: 22125, CandidatesTokenCount: 1056, ThoughtsTokenCount: 1024, TotalTokenCount: 23181}, 22125, 1056, 24237},
		{"input estimate plus measured tool input", dto.GeminiUsageMetadata{ToolUsePromptTokenCount: 5, TotalTokenCount: 45454}, 44005, 1449, 46903},
		{"estimated input", dto.GeminiUsageMetadata{TotalTokenCount: 45454}, 44000, 1454, 46908},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{
				RelayFormat: types.RelayFormatOpenAI, OriginModelName: "gemini-4-carbon", StartTime: time.Now(),
				PriceData: hosttypes.PriceData{ModelRatio: 1, CompletionRatio: 2, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
			}
			usage := relayconvert.UsageFromGeminiMetadata(&tc.reported, 44000)
			require.NotNil(t, usage)
			require.NotNil(t, usage.BillingUsage)
			assert.Equal(t, tc.reported.PromptTokenCount == 0, usage.BillingUsage.Estimated)
			summary := calculateTextQuotaSummary(ctx, info, effectiveBillingUsage(usage))
			assert.Equal(t, tc.prompt, summary.PromptTokens)
			assert.Equal(t, tc.completion, summary.CompletionTokens)
			assert.Equal(t, usage.CompletionTokens, summary.CompletionTokens)
			assert.Equal(t, tc.reported.TotalTokenCount, summary.TotalTokens)
			assert.Equal(t, tc.quota, summary.Quota)
		})
	}
}
