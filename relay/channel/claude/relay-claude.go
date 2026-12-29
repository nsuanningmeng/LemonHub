package claude

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func stopReasonClaude2OpenAI(reason string) string {
	return relayconvert.StopReasonClaudeToOpenAI(reason)
}

func maybeMarkClaudeRefusal(c *gin.Context, stopReason string) {
	if c == nil {
		return
	}
	if strings.EqualFold(stopReason, "refusal") {
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "claude_stop_reason=refusal")
	}
}

func StreamResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.ChatCompletionsStreamResponse {
	return relayconvert.StreamResponseClaude2OpenAI(claudeResponse)
}

func ResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseClaude2OpenAI(claudeResponse)
}

type ClaudeResponseInfo = relayconvert.ClaudeResponseInfo

func cacheCreationTokensForOpenAIUsage(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	openAIUsage := relayconvert.UsageFromClaudeUsage(usage)
	if openAIUsage == nil {
		return 0
	}
	return openAIUsage.PromptTokens - usage.PromptTokens - usage.PromptTokensDetails.CachedTokens
}

func buildOpenAIStyleUsageFromClaudeUsage(usage *dto.Usage) dto.Usage {
	mapped := relayconvert.UsageFromClaudeUsage(usage)
	if mapped == nil {
		return dto.Usage{}
	}
	return *mapped
}

func buildMessageDeltaPatchUsage(claudeResponse *dto.ClaudeResponse, claudeInfo *ClaudeResponseInfo) *dto.ClaudeUsage {
	return relayconvert.BuildMessageDeltaPatchUsage(claudeResponse, claudeInfo)
}

func shouldSkipClaudeMessageDeltaUsagePatch(info *relaycommon.RelayInfo) bool {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return true
	}
	if info == nil {
		return false
	}
	return info.ChannelSetting.PassThroughBodyEnabled
}

func patchClaudeMessageDeltaUsageData(data string, usage *dto.ClaudeUsage) string {
	return relayconvert.PatchClaudeMessageDeltaUsageData(data, usage)
}

func FormatClaudeResponseInfo(claudeResponse *dto.ClaudeResponse, oaiResponse *dto.ChatCompletionsStreamResponse, claudeInfo *ClaudeResponseInfo) bool {
	return relayconvert.FormatClaudeResponseInfo(claudeResponse, oaiResponse, claudeInfo)
}

func HandleStreamResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, data string) *types.NewAPIError {
	return handleStreamResponseData(c, info, claudeInfo, data, nil, false)
}

// Reject incomplete deltas before conversion. In particular an absent
// partial_json is not an empty JSON fragment.
func validateClaudeStreamEvent(event *dto.ClaudeResponse) *types.NewAPIError {
	invalid := false
	switch event.Type {
	case "message_start":
		invalid = event.Message == nil
	case "content_block_start":
		invalid = event.ContentBlock == nil
	case "content_block_delta":
		if event.Delta == nil {
			invalid = true
		} else {
			switch event.Delta.Type {
			case "input_json_delta":
				invalid = event.Delta.PartialJson == nil
			case "text_delta":
				invalid = event.Delta.Text == nil
			case "thinking_delta":
				invalid = event.Delta.Thinking == nil
			}
		}
	}
	if invalid {
		return types.NewOpenAIError(errors.New("invalid Claude stream event"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	return nil
}

func handleStreamResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, data string, quality *claudeAnswerQuality, errorEvent bool) *types.NewAPIError {
	var claudeResponse dto.ClaudeResponse
	err := common.UnmarshalJsonStr(data, &claudeResponse)
	if err != nil {
		common.SysLog("error unmarshalling stream response: " + err.Error())
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && (claudeError.Type != "" || claudeError.Message != "") {
		return types.WithClaudeError(*claudeError, http.StatusInternalServerError)
	}
	if errorEvent || claudeResponse.Type == "error" {
		return info.MarkResponseFailure("stream_error", nil)
	}
	if invalid := validateClaudeStreamEvent(&claudeResponse); invalid != nil {
		return invalid
	}
	// Only commit the new answer state after the frame was flushed.
	var next claudeAnswerQuality
	if quality != nil {
		next = *quality
		next.observeStream(info, claudeInfo, &claudeResponse, data)
		if next.tool && !info.IsChannelTest && toolcompat.NoDeclaredTools(info.Request) {
			return info.MarkResponseFailure("invalid_tool", nil)
		}
		if claudeResponse.Type == "message_stop" || claudeResponse.Type == "message_delta" && claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
			if reason := next.failure(); reason != "" {
				return info.MarkResponseFailure(reason, nil)
			}
		}
	}
	claudeInfo.ObserveRefusalStreamEvent(&claudeResponse, data)
	if claudeResponse.StopReason != "" {
		maybeMarkClaudeRefusal(c, claudeResponse.StopReason)
	}
	if claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
		maybeMarkClaudeRefusal(c, *claudeResponse.Delta.StopReason)
	}
	content := claudeResponse.Type == "content_block_start" || claudeResponse.Type == "content_block_delta"
	if !content {
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)
	}
	if info.RelayFormat == types.RelayFormatClaude {
		if claudeResponse.Type == "message_start" {
			// Bedrock can echo a provider ID distinct from the configured mapping.
			// FormatClaudeResponseInfo already keeps that ID in claudeInfo.Model.
			if claudeResponse.Message != nil && !info.IsModelMapped && claudeResponse.Message.Model != "" {
				info.UpstreamModelName = claudeResponse.Message.Model
			}
		} else if claudeResponse.Type == "message_delta" {
			// 确保 message_delta 的 usage 包含完整的 input_tokens 和 cache 相关字段
			// 解决 AWS Bedrock 等上游返回的 message_delta 缺少这些字段的问题
			if !shouldSkipClaudeMessageDeltaUsagePatch(info) {
				data = patchClaudeMessageDeltaUsageData(data, buildMessageDeltaPatchUsage(&claudeResponse, claudeInfo))
			}
		}
		publicData, rewriteErr := info.RewriteModelForPublicResponse([]byte(data), "model", "message.model")
		if rewriteErr != nil {
			return types.NewError(rewriteErr, types.ErrorCodeBadResponseBody)
		}
		data = string(publicData)
		err = helper.ClaudeChunkData(c, claudeResponse, data)
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		if response := StreamResponseClaude2OpenAI(&claudeResponse); response != nil {
			response.Id = claudeInfo.ResponseId
			response.Created = claudeInfo.Created
			response.Model = info.PublicResponseModelName(claudeInfo.Model)
			err = helper.ObjectData(c, response)
		}
	}
	if err != nil {
		if info.ChannelMeta != nil && info.ToolCompatibility != nil {
			return toolcompat.ResponseError(errClaudeStreamWrite)
		}
		return types.NewError(errClaudeStreamWrite, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
	}
	if content {
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)
	}
	countClaudeStreamBillableTools(c, info, &claudeResponse)
	if quality != nil {
		*quality = next
	}
	return nil
}

func countClaudeStreamBillableTools(c *gin.Context, info *relaycommon.RelayInfo, response *dto.ClaudeResponse) {
	if response == nil {
		return
	}
	if response.Type == "content_block_start" && response.ContentBlock != nil {
		countClaudeContentBlockTools(info, response.ContentBlock, response.Index)
	}
	if response.Type == "message_delta" && response.Usage != nil {
		recordClaudeServerToolUse(c, info, response.Usage.ServerToolUse)
	}
}

func countClaudeContentBlockTools(info *relaycommon.RelayInfo, block *dto.ClaudeMediaMessage, index *int) {
	switch block.Type {
	case "tool_use":
		info.CountBillableToolCall(dto.BuildInCallToolUse, block.Name)
	case "web_search_tool_result":
		if _, completed := block.Content.([]any); completed {
			info.ObserveHostedWebToolResult(info.WebSearchBillingKey, block.ToolUseId, index)
		}
	case "web_fetch_tool_result":
		if content, ok := block.Content.(map[string]any); ok && content["type"] == "web_fetch_result" {
			info.ObserveHostedWebToolResult(info.WebFetchBillingKey, block.ToolUseId, index)
		}
	}
}

func recordClaudeServerToolUse(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.ClaudeServerToolUse) {
	if usage == nil {
		return
	}
	if info.WebSearchBillingKey != "" || info.WebFetchBillingKey != "" {
		info.RecordHostedWebToolUsage(usage.WebSearchRequests, usage.WebFetchRequests)
		return
	}
	// Native Claude billing retains its existing context-based search accounting.
	if usage.WebSearchRequests > 0 {
		c.Set("claude_web_search_requests", usage.WebSearchRequests)
	}
}

func (q *claudeAnswerQuality) observeStream(info *relaycommon.RelayInfo, parsed *ClaudeResponseInfo, event *dto.ClaudeResponse, data string) {
	q.observe(event)
	if event.Type != "message_delta" {
		return
	}
	reported := gjson.Get(data, "usage.output_tokens").Type == gjson.Number
	if !q.tool || info.ChannelMeta == nil || info.ToolCompatibility == nil {
		q.missingOutput = !reported && parsed.ResponseText.Len() > 0
		return
	}
	// message_start is provisional. The cumulative delta replaces its output
	// even when zero. With no final count, estimate the complete tool turn.
	q.reportedToolOutput = reported
	parsed.Usage.CompletionTokens = 0
	if billing := parsed.Usage.BillingUsage; billing != nil && billing.ClaudeUsage != nil {
		billing.ClaudeUsage.OutputTokens = 0
	}
}

func (q *claudeAnswerQuality) finalizeUsage(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) {
	// Anthropic input_tokens excludes cache reads and writes. A cached prompt
	// with zero fresh input must not be replaced by the full prompt estimate.
	missingInputUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage).PromptTokens == 0
	freeRefusal := model_setting.GetGlobalSettings().ClaudePreOutputRefusalFreeEnabled && claudeInfo.HasPreOutputRefusalEvidence()
	// A client cancellation retains any reported partial count. Only an
	// upstream interruption or missing terminal count can raise that count.
	incomplete := (!claudeInfo.Done || q.missingOutput) && !info.IsPureDownstreamCancellation()
	if !freeRefusal && !q.reportedToolOutput && (claudeInfo.Usage.CompletionTokens == 0 || incomplete) {
		if common.DebugEnabled {
			common.SysLog("claude response usage is not complete, maybe upstream error")
		}
		// 只补缺失字段，不整份覆盖——保留 message_start 已拿到的 cache 字段
		fallback := service.ResponseText2Usage(c, claudeInfo.ResponseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		if claudeInfo.Usage.CompletionTokens == 0 ||
			(incomplete && fallback.CompletionTokens > claudeInfo.Usage.CompletionTokens) {
			claudeInfo.Usage.CompletionTokens = fallback.CompletionTokens
		}
		// Before message_delta there is no evidence that the whole
		// estimated prompt was processed. Retain only reported input.
		if missingInputUsage && claudeInfo.Done {
			claudeInfo.Usage.PromptTokens = fallback.PromptTokens
		}
		// The initial snapshot may contain only input/cache counts. Keep
		// those counts and carry the delivered output estimate through to settlement.
		if claudeInfo.Usage.CompletionTokens > 0 {
			billing := claudeInfo.Usage.BillingUsage
			if billing == nil {
				usage := buildMessageDeltaPatchUsage(nil, claudeInfo)
				usage.OutputTokens = claudeInfo.Usage.CompletionTokens
				billing = dto.NewClaudeMessagesBillingUsage(usage)
				billing.Estimated = true
				claudeInfo.Usage.BillingUsage = billing
			} else if billing.ClaudeUsage != nil && billing.ClaudeUsage.OutputTokens < claudeInfo.Usage.CompletionTokens {
				billing.ClaudeUsage.OutputTokens = claudeInfo.Usage.CompletionTokens
				billing.Estimated = true
			}
		}
	}
	if claudeInfo.Usage != nil {
		claudeInfo.Usage.TotalTokens = claudeInfo.Usage.PromptTokens + claudeInfo.Usage.CompletionTokens
		claudeInfo.Usage.UsageSemantic = "anthropic"
	}
	if claudeInfo.Usage != nil && claudeInfo.Usage.BillingUsage == nil {
		claudeInfo.Usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(buildMessageDeltaPatchUsage(nil, claudeInfo))
	}
	claudeInfo.FinalizeRefusalBilling()
}

// Never append usage and [DONE] after a failure. Partial results still need
// the same token semantics (including cache reads) as completed responses.
func HandleStreamFinalResponse(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) {
	var quality claudeAnswerQuality
	quality.finishStream(c, info, claudeInfo)
}

func (q *claudeAnswerQuality) finishStream(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) error {
	q.finalizeUsage(c, info, claudeInfo)
	if info.RelayFormat != types.RelayFormatOpenAI {
		return nil
	}
	if info.ShouldIncludeUsage {
		openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
		response := helper.GenerateFinalUsageResponse(claudeInfo.ResponseId, claudeInfo.Created, info.PublicResponseModelName(info.UpstreamModelName), openAIUsage)
		if err := helper.ObjectData(c, response); err != nil {
			return err
		}
	}
	return helper.Done(c)
}

func (e *claudeAnswerQuality) interrupt(c *gin.Context, info *relaycommon.RelayInfo, parsed *ClaudeResponseInfo, reason string) *types.NewAPIError {
	var partial *dto.Usage
	if (e.visible || e.tool && e.stopped) && helper.StreamDataWritten(c) {
		e.finalizeUsage(c, info, parsed)
		partial = parsed.Usage
	}
	return info.MarkResponseFailure(reason, partial)
}

// Stream owns one attempt, whether events arrive over HTTP SSE or the
// Bedrock SDK. A received message_start alone is never billable output.
type Stream struct {
	parsed  *ClaudeResponseInfo
	quality claudeAnswerQuality
}

func NewStream(c *gin.Context, info *relaycommon.RelayInfo) *Stream {
	return &Stream{parsed: &ClaudeResponseInfo{
		ResponseId: helper.GetResponseID(c), Created: common.GetTimestamp(),
		Model: info.UpstreamModelName, Usage: &dto.Usage{},
	}}
}

func (s *Stream) HandleData(c *gin.Context, info *relaycommon.RelayInfo, data string, errorEvent bool) *types.NewAPIError {
	return handleStreamResponseData(c, info, s.parsed, data, &s.quality, errorEvent)
}

func (s *Stream) Stopped() bool { return s.quality.stopped }

func (q *claudeAnswerQuality) cancelledUsage(c *gin.Context, info *relaycommon.RelayInfo, parsed *ClaudeResponseInfo) *dto.Usage {
	info.MarkDownstreamCancelled()
	if !q.visible && !q.tool && !(q.thinking && parsed.ResponseText.Len() > 0) {
		info.MarkCancelledWithoutBillableOutput()
	} else {
		q.finalizeUsage(c, info, parsed)
	}
	return parsed.Usage
}

func (q *claudeAnswerQuality) streamError(c *gin.Context, info *relaycommon.RelayInfo, parsed *ClaudeResponseInfo, err *types.NewAPIError) *types.NewAPIError {
	if helper.StreamDataWritten(c) || c.Writer.Written() || c.GetBool("relay_stream_write_failed") {
		q.interrupt(c, info, parsed, "stream_error")
		return types.NewError(err, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
	}
	return err
}

func (s *Stream) Finish(c *gin.Context, info *relaycommon.RelayInfo, err *types.NewAPIError) (*dto.Usage, *types.NewAPIError) {
	if err != nil {
		return nil, s.quality.streamError(c, info, s.parsed, err)
	}
	if c.Request.Context().Err() != nil && !info.StreamOutcome().UpstreamFailed {
		return s.quality.cancelledUsage(c, info, s.parsed), nil
	}
	if !s.Stopped() || info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() && info.StreamStatus.EndReason != relaycommon.StreamEndReasonScannerErr {
		if !c.Writer.Written() && !helper.StreamDataWritten(c) {
			return nil, types.NewOpenAIError(io.ErrUnexpectedEOF, types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		return nil, s.quality.interrupt(c, info, s.parsed, "abnormal_end")
	}
	if reason := s.quality.failure(); reason != "" {
		return nil, info.MarkResponseFailure(reason, nil)
	}
	if err := s.quality.finishStream(c, info, s.parsed); err != nil {
		return nil, s.quality.interrupt(c, info, s.parsed, "stream_error")
	}
	info.MarkUpstreamCompleted()
	return s.parsed.Usage, nil
}

func ClaudeStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	output := NewStream(c, info)
	var err *types.NewAPIError
	compatErr := scanClaudeStream(c, resp, info, output.parsed, func(data string, sr *helper.StreamResult) {
		err = output.HandleData(c, info, data, sr.ErrorEvent)
		if err != nil {
			sr.Stop(err)
		} else if output.Stopped() {
			sr.Done()
		}
	})
	if err == nil && compatErr != nil && (c.Request.Context().Err() == nil || info.StreamOutcome().UpstreamFailed) {
		output.quality.interrupt(c, info, output.parsed, "invalid_tool")
		return nil, compatErr
	}
	return output.Finish(c, info, err)
}

func HandleClaudeResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, httpResp *http.Response, data []byte) *types.NewAPIError {
	var root gjson.Result
	if info.ChannelMeta != nil && info.ToolCompatibility != nil {
		var err error
		root, err = claudeToolEnvelope(string(data))
		if err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return toolcompat.ResponseError(err)
		}
	}
	var claudeResponse dto.ClaudeResponse
	err := common.Unmarshal(data, &claudeResponse)
	if err != nil {
		if root.Exists() {
			return info.MarkResponseFailure("invalid_tool", nil)
		}
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && (claudeError.Type != "" || claudeError.Message != "") {
		if root.Exists() && toolcompat.HasGenerationEvidence(data) {
			return info.MarkResponseFailure("abnormal_end", nil)
		}
		if root.Exists() && info.ToolCompatibility.EmbeddedError(data) {
			info.MarkResponseFailure("invalid_tool", nil)
		}
		return types.WithClaudeError(*claudeError, http.StatusInternalServerError)
	}
	maybeMarkClaudeRefusal(c, claudeResponse.StopReason)
	claudeInfo.ObserveRefusalResponse(&claudeResponse, string(data))
	if root.Exists() {
		data, err = adaptClaudeTools(info.ToolCompatibility, &claudeResponse, root, data)
		if err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return toolcompat.ResponseError(err)
		}
	}
	var quality claudeAnswerQuality
	quality.observe(&claudeResponse)
	if claudeResponse.Type == "error" {
		return info.MarkResponseFailure("stream_error", nil)
	}
	if quality.tool && !info.IsChannelTest && toolcompat.NoDeclaredTools(info.Request) {
		return info.MarkResponseFailure("invalid_tool", nil)
	}
	if reason := quality.failure(); reason != "" {
		return info.MarkResponseFailure(reason, nil)
	}
	if claudeInfo.Usage == nil {
		claudeInfo.Usage = &dto.Usage{}
	}
	if claudeResponse.Usage != nil {
		claudeInfo.Usage.PromptTokens = claudeResponse.Usage.InputTokens
		claudeInfo.Usage.CompletionTokens = claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.TotalTokens = claudeResponse.Usage.InputTokens + claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.UsageSemantic = "anthropic"
		claudeInfo.Usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(claudeResponse.Usage)
		claudeInfo.Usage.PromptTokensDetails.CachedTokens = claudeResponse.Usage.CacheReadInputTokens
		claudeInfo.Usage.PromptTokensDetails.CachedCreationTokens = claudeResponse.Usage.CacheCreationInputTokens
		claudeInfo.Usage.ClaudeCacheCreation5mTokens = claudeResponse.Usage.GetCacheCreation5mTokens()
		claudeInfo.Usage.ClaudeCacheCreation1hTokens = claudeResponse.Usage.GetCacheCreation1hTokens()
		claudeInfo.Usage.CompletionTokenDetails.ReasoningTokens = claudeResponse.Usage.GetThinkingTokens()
	}
	if quality.tool && root.Exists() && root.Get("usage.output_tokens").Type != gjson.Number {
		// Measure the original answer once. A text call may have been
		// converted to tool_use by adaptClaudeTools above.
		for _, block := range root.Get("content").Array() {
			switch kind := block.Get("type").Str; kind {
			case "text", "thinking":
				claudeInfo.ResponseText.WriteString(block.Get(kind).Str)
			case "tool_use":
				claudeInfo.ResponseText.WriteString(block.Get("name").Str)
				claudeInfo.ResponseText.WriteString(block.Get("input").Raw)
			}
		}
		claudeInfo.Done = true
		quality.finalizeUsage(c, info, claudeInfo)
		if info.RelayFormat == types.RelayFormatOpenAIResponses {
			// The Responses converter reads the provider DTO directly.
			claudeResponse.Usage = buildMessageDeltaPatchUsage(&claudeResponse, claudeInfo)
			claudeResponse.Usage.OutputTokens = claudeInfo.Usage.CompletionTokens
		}
	} else {
		claudeInfo.FinalizeRefusalBilling()
	}
	var responseData []byte
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		openaiResponse := ResponseClaude2OpenAI(&claudeResponse)
		openaiResponse.Model = info.PublicResponseModelName(openaiResponse.Model)
		openaiResponse.Usage = buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
		responseData, err = common.Marshal(openaiResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatOpenAIResponses:
		claudeResponse.Model = info.PublicResponseModelName(claudeResponse.Model)
		if id := helper.GetResponseID(c); id != "" {
			claudeResponse.Id = id
		}
		result, convertErr := relayconvert.ConvertResponse(c, info, types.RelayFormatOpenAIResponses, &claudeResponse)
		if convertErr != nil {
			return types.NewError(convertErr, types.ErrorCodeBadResponseBody)
		}
		responseData, err = common.Marshal(result.Value)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		responseData, err = info.RewriteModelForPublicResponse(data, "model", "message.model")
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	}

	for i := range claudeResponse.Content {
		countClaudeContentBlockTools(info, &claudeResponse.Content[i], &i)
	}
	if claudeResponse.Usage != nil {
		recordClaudeServerToolUse(c, info, claudeResponse.Usage.ServerToolUse)
	}

	service.IOCopyBytesGracefully(c, httpResp, responseData)
	return nil
}

func ClaudeHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		if errors.Is(err, toolcompat.ErrResponseTooLarge) {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
		if info.ChannelMeta != nil && info.ToolCompatibility != nil && len(responseBody) > 0 && c.Request.Context().Err() == nil {
			return nil, info.MarkResponseFailure("abnormal_end", nil)
		}
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if info.ChannelMeta == nil || info.ToolCompatibility == nil {
		logger.LogDebug(c, "responseBody: %s", responseBody)
	}
	handleErr := HandleClaudeResponseData(c, info, claudeInfo, resp, responseBody)
	if handleErr != nil {
		return nil, handleErr
	}
	return claudeInfo.Usage, nil
}
