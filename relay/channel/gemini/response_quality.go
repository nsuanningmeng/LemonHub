package gemini

import (
	"bytes"
	"strings"
	"unsafe"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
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
				d.thought = d.thought || relaycommon.HasAnswerText(part.Text)
				continue
			}
			if data := part.InlineData; data != nil && relaycommon.HasAnswerText(data.Data) {
				// Streaming Chat conversion supports inline images only.
				if !stream || info.RelayFormat == types.RelayFormatGemini || strings.HasPrefix(data.MimeType, "image") {
					d.visible = true
				}
			}
			d.visible = d.visible || relaycommon.HasAnswerText(part.Text) ||
				part.ExecutableCode != nil && relaycommon.HasAnswerText(part.ExecutableCode.Code) ||
				part.CodeExecutionResult != nil && (relaycommon.HasAnswerText(part.CodeExecutionResult.Output) || info.RelayFormat == types.RelayFormatGemini && relaycommon.HasAnswerText(part.CodeExecutionResult.Outcome)) ||
				info.RelayFormat == types.RelayFormatGemini && part.FileData != nil && relaycommon.HasAnswerText(part.FileData.FileUri)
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

func (d *geminiDelivery) checkLimit(info *relaycommon.RelayInfo, usage *dto.Usage, m *dto.GeminiUsageMetadata) {
	if d.outputLimit == 0 || usage.CompletionTokens <= 0 || uint(usage.CompletionTokens) <= d.outputLimit {
		return
	}
	// The difference between a total and a locally estimated prompt is
	// not evidence that the provider exceeded the requested output budget.
	if m.PromptTokenCount == 0 && m.CandidatesTokenCount == 0 && m.ThoughtsTokenCount == 0 {
		return
	}
	info.MarkGeminiOutputOverrun(relaycommon.GeminiOutputTokens{
		Limit: d.outputLimit, Prompt: m.PromptTokenCount, ToolPrompt: m.ToolUsePromptTokenCount,
		Candidates: m.CandidatesTokenCount, Thoughts: m.ThoughtsTokenCount, Total: m.TotalTokenCount,
		Completion:           usage.CompletionTokens,
		ThoughtsInCandidates: m.ThoughtsTokenCount > 0 && m.CandidatesTokenCount == usage.CompletionTokens,
	})
}

func (o *geminiOutputEstimate) observeUsage(frame []byte, m *dto.GeminiUsageMetadata, previous *dto.GeminiUsageMetadata) bool {
	if !dto.HasGeminiUsageMetadataTokens(m) {
		// A split terminal report can contain only an explicit zero. Keep
		// the measured input and cache without erasing a positive snapshot.
		if m != nil && previous != nil && previous.PromptTokenCount > 0 &&
			previous.CandidatesTokenCount == 0 && previous.ThoughtsTokenCount == 0 &&
			gjson.GetBytes(frame, "usageMetadata.candidatesTokenCount").Type == gjson.Number {
			o.reportedZero = true
		}
		return false
	}
	for _, n := range []int{m.PromptTokenCount, m.ToolUsePromptTokenCount, m.CandidatesTokenCount,
		m.ThoughtsTokenCount, m.TotalTokenCount, m.CachedContentTokenCount} {
		if n < 0 || n > common.MaxQuota {
			return false
		}
	}
	for _, details := range [][]dto.GeminiPromptTokensDetails{m.CacheTokensDetails, m.PromptTokensDetails, m.ToolUsePromptTokensDetails, m.CandidatesTokensDetails} {
		remaining := common.MaxQuota
		for _, detail := range details {
			if detail.TokenCount < 0 || detail.TokenCount > remaining {
				return false
			}
			remaining -= detail.TokenCount
		}
	}
	// The DTO maps absent, null and numeric zero to the same value. Only
	// the last valid cumulative report can explicitly rule out a fallback.
	// Positive totals and thoughts are still reconciled by the converter.
	o.reportedZero = m.CandidatesTokenCount == 0 && m.ThoughtsTokenCount == 0 &&
		gjson.GetBytes(frame, "usageMetadata.candidatesTokenCount").Type == gjson.Number
	return true
}

// Some compatible streams send input and output usage in separate frames.
// Retain the measured input, without ever adding cumulative output snapshots
// or modifying a frame which may still be waiting to reach a native client.
func mergeGeminiStreamUsage(previous, next dto.GeminiUsageMetadata) dto.GeminiUsageMetadata {
	if next.PromptTokenCount == 0 {
		next.PromptTokenCount = previous.PromptTokenCount
	}
	if next.PromptTokenCount > 0 && next.PromptTokenCount == previous.PromptTokenCount {
		if len(next.PromptTokensDetails) == 0 {
			next.PromptTokensDetails = previous.PromptTokensDetails
		}
		if next.CachedContentTokenCount == 0 && previous.CachedContentTokenCount <= next.PromptTokenCount {
			next.CachedContentTokenCount = previous.CachedContentTokenCount
		}
		if next.CachedContentTokenCount == previous.CachedContentTokenCount && len(next.CacheTokensDetails) == 0 {
			next.CacheTokensDetails = previous.CacheTokensDetails
		}
		if next.ToolUsePromptTokenCount == 0 {
			next.ToolUsePromptTokenCount = previous.ToolUsePromptTokenCount
		}
		if next.ToolUsePromptTokenCount == previous.ToolUsePromptTokenCount && len(next.ToolUsePromptTokensDetails) == 0 {
			next.ToolUsePromptTokensDetails = previous.ToolUsePromptTokensDetails
		}
	}
	// Carry over an omitted output counter only when the final total
	// corroborates the split. A newer complete report always wins.
	if next.PromptTokenCount > 0 && next.TotalTokenCount > next.PromptTokenCount {
		output := next.TotalTokenCount - next.PromptTokenCount - next.ToolUsePromptTokenCount
		if next.ThoughtsTokenCount == 0 && previous.ThoughtsTokenCount > 0 &&
			output == next.CandidatesTokenCount+previous.ThoughtsTokenCount {
			next.ThoughtsTokenCount = previous.ThoughtsTokenCount
		}
		if next.CandidatesTokenCount == 0 && previous.CandidatesTokenCount > 0 &&
			output == previous.CandidatesTokenCount+next.ThoughtsTokenCount {
			next.CandidatesTokenCount = previous.CandidatesTokenCount
			next.CandidatesTokensDetails = previous.CandidatesTokensDetails
		}
	}
	return next
}

// geminiResponseHasError checks the response envelope because the Gemini DTO omits
// the top-level error field. A tool argument named error is ordinary payload.
func geminiResponseHasError(data []byte) bool {
	if !bytes.Contains(data, []byte(`"error"`)) {
		return false
	}
	// Borrow the immutable frame for this lookup only. GetBytes would copy
	// the matched value, potentially the entire provider error payload.
	frame := unsafe.String(unsafe.SliceData(data), len(data))
	return gjson.Get(frame, "error").Type != gjson.Null || gjson.Get(frame, "type").Str == "error"
}
