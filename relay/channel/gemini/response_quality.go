package gemini

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// Classify what the selected conversion can actually return. Track completion
// per candidate: a finish for choice 1 cannot close a truncated choice 0.
type geminiDelivery struct {
	visible, thought, blocked, limited, stopped bool
	tool, stopSequence, zeroBudget              bool
	outputLimit                                 uint
	started                                     [128]bool
	finished                                    [128]bool
	pending                                     int
}

func newGeminiDelivery(info *relaycommon.RelayInfo) geminiDelivery {
	var d geminiDelivery
	var limit *uint
	switch req := info.Request.(type) {
	case *dto.GeminiChatRequest:
		for _, stop := range req.GenerationConfig.StopSequences {
			d.stopSequence = d.stopSequence || stop != ""
		}
		limit = req.GenerationConfig.MaxOutputTokens
		if n := req.GenerationConfig.CandidateCount; n != nil && *n > 1 {
			// The provider reports a single aggregate across all candidates.
			limit = nil
		}
	case *dto.GeneralOpenAIRequest:
		switch stop := req.Stop.(type) {
		case string:
			d.stopSequence = stop != ""
		case []string:
			for _, value := range stop {
				d.stopSequence = d.stopSequence || value != ""
			}
		case []any:
			for _, value := range stop {
				if text, ok := value.(string); ok && text != "" {
					d.stopSequence = true
					break
				}
			}
		}
		if req.N == nil || *req.N <= 1 {
			limit = req.GetMaxTokensPointer()
		}
	case *dto.ClaudeRequest:
		for _, stop := range req.StopSequences {
			d.stopSequence = d.stopSequence || stop != ""
		}
		limit = req.MaxTokens
	case *dto.OpenAIResponsesRequest:
		limit = req.MaxOutputTokens
	}
	if limit != nil {
		d.zeroBudget = *limit == 0
		if info.ChannelMeta != nil && len(info.ParamOverride) == 0 {
			d.outputLimit = *limit
		}
	}
	return d
}

func (d *geminiDelivery) observe(info *relaycommon.RelayInfo, reply *dto.GeminiChatResponse, stream bool) string {
	if feedback := reply.PromptFeedback; feedback != nil && feedback.BlockReason != nil {
		reason := strings.TrimSpace(*feedback.BlockReason)
		d.blocked = d.blocked || reason != "" && reason != "BLOCK_REASON_UNSPECIFIED"
	}
	for i := range reply.Candidates {
		candidate := &reply.Candidates[i]
		idx := candidate.Index
		if idx < 0 || idx >= int64(len(d.started)) || d.finished[idx] && len(candidate.Content.Parts) > 0 {
			return "abnormal_end"
		}
		if !d.started[idx] {
			d.started[idx] = true
			d.pending++
		}
		if reason := candidate.FinishReason; reason != nil && *reason != "" && *reason != "FINISH_REASON_UNSPECIFIED" {
			switch *reason {
			case "STOP":
				d.stopped = true
			case "MAX_TOKENS", "CONTINUATION":
				d.limited = true
			case "SAFETY", "RECITATION", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
				d.blocked = true
			case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS", "MISSING_THOUGHT_SIGNATURE":
				return "invalid_tool"
			default:
				return "abnormal_end"
			}
			if !d.finished[idx] {
				d.finished[idx] = true
				d.pending--
			}
		}
		for j := range candidate.Content.Parts {
			part := &candidate.Content.Parts[j]
			if call := part.FunctionCall; call != nil {
				if part.Thought || strings.TrimSpace(call.FunctionName) == "" {
					return "invalid_tool"
				}
				if info.ChannelMeta != nil && info.ToolCompatibility == nil && !info.IsChannelTest &&
					!info.ToolCheckUsed && toolcompat.NoDeclaredTools(info.Request) {
					return "invalid_tool"
				}
				d.visible, d.tool = true, true
			}
			if part.Thought {
				d.thought = d.thought || strings.TrimSpace(part.Text) != ""
				continue
			}
			if data := part.InlineData; data != nil && strings.TrimSpace(data.Data) != "" {
				// Streaming Chat conversion supports inline images only.
				if !stream || info.RelayFormat == types.RelayFormatGemini || strings.HasPrefix(data.MimeType, "image") {
					d.visible = true
				}
			}
			d.visible = d.visible || strings.TrimSpace(part.Text) != "" ||
				part.ExecutableCode != nil && part.ExecutableCode.Code != "" ||
				part.CodeExecutionResult != nil && (part.CodeExecutionResult.Output != "" || info.RelayFormat == types.RelayFormatGemini && part.CodeExecutionResult.Outcome != "") ||
				info.RelayFormat == types.RelayFormatGemini && part.FileData != nil && part.FileData.FileUri != ""
		}
	}
	return ""
}

func (d *geminiDelivery) failure(stream bool) string {
	if stream && d.pending != 0 {
		return "abnormal_end"
	}
	if d.visible || d.limited || d.blocked || d.stopped && (d.zeroBudget || d.stopSequence && !d.thought) {
		return ""
	}
	if d.thought {
		return "reasoning_only"
	}
	if stream && !d.stopped {
		return "abnormal_end"
	}
	return "empty"
}

func (d *geminiDelivery) checkLimit(info *relaycommon.RelayInfo, usage *dto.Usage) {
	if d.outputLimit > 0 && usage.CompletionTokens > 0 && uint(usage.CompletionTokens) > d.outputLimit &&
		usage.BillingUsage != nil && !usage.BillingUsage.Estimated {
		info.MarkOutputOverrun()
	}
}

// Gemini normally reports thoughts separately. Some compatible gateways
// include them in candidates. Only correct an exact overlap with measured
// input and a reported total, never infer it from a client output budget.
func normalizeGeminiGenerationUsage(m *dto.GeminiUsageMetadata) *dto.GeminiUsageMetadata {
	if !dto.HasGeminiUsageMetadataTokens(m) {
		return nil
	}
	for _, n := range []int{m.PromptTokenCount, m.ToolUsePromptTokenCount, m.CandidatesTokenCount,
		m.ThoughtsTokenCount, m.TotalTokenCount, m.CachedContentTokenCount} {
		if n < 0 || n > common.MaxQuota {
			return nil
		}
	}
	for _, details := range [][]dto.GeminiPromptTokensDetails{m.CacheTokensDetails, m.PromptTokensDetails, m.ToolUsePromptTokensDetails, m.CandidatesTokensDetails} {
		remaining := common.MaxQuota
		for _, detail := range details {
			if detail.TokenCount < 0 || detail.TokenCount > remaining {
				return nil
			}
			remaining -= detail.TokenCount
		}
	}
	if m.ThoughtsTokenCount > 0 && m.CandidatesTokenCount >= m.ThoughtsTokenCount && m.PromptTokenCount > 0 &&
		m.TotalTokenCount-m.PromptTokenCount-m.ToolUsePromptTokenCount == m.CandidatesTokenCount {
		normalized := *m
		normalized.CandidatesTokenCount -= m.ThoughtsTokenCount
		return &normalized
	}
	return m
}
