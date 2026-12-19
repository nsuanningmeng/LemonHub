package relay

import (
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// finishGeneration is the common settlement boundary for conversational
// adapters. An error after delivery is still returned to the client. Only
// parser-confirmed partial delivery can make that failed response billable.
func finishGeneration(c *gin.Context, info *relaycommon.RelayInfo, result any, apiErr *types.NewAPIError) *types.NewAPIError {
	outcome := info.StreamOutcome()
	if outcome.ResponseFailure != "" && apiErr == nil {
		apiErr = info.MarkResponseFailure(outcome.ResponseFailure, nil)
	}
	usage, _ := result.(*dto.Usage)
	if apiErr != nil {
		if outcome.PartialUsage == nil {
			return apiErr
		}
		usage = outcome.PartialUsage
	} else if outcome.CancelledWithoutBillableOutput && info.IsPureDownstreamCancellation() {
		if info.Billing != nil {
			info.Billing.Refund(c)
		}
		return nil
	}
	if usage == nil && !c.Writer.Written() {
		return info.MarkResponseFailure("empty", nil)
	}

	audio := false
	if usage != nil {
		switch info.RelayFormat {
		case types.RelayFormatOpenAIResponses:
			audio = strings.HasPrefix(info.OriginModelName, "gpt-4o-audio")
		case types.RelayFormatOpenAI:
			hasAudio := usage.CompletionTokenDetails.AudioTokens > 0 || usage.PromptTokensDetails.AudioTokens > 0
			audio = hasAudio && (ratio_setting.ContainsAudioRatio(info.OriginModelName) || ratio_setting.ContainsAudioCompletionRatio(info.OriginModelName))
		}
	}
	if audio {
		service.PostAudioConsumeQuota(c, info, usage, "")
	} else {
		service.PostTextConsumeQuota(c, info, usage, nil)
	}
	return apiErr
}
