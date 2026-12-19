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
	if quality != nil {
		quality.observeStream(info, claudeInfo, &claudeResponse, data)
		if quality.tool && !info.IsChannelTest && toolcompat.NoDeclaredTools(info.Request) {
			return info.MarkResponseFailure("invalid_tool", nil)
		}
		if claudeResponse.Type == "message_stop" || claudeResponse.Type == "message_delta" && claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
			if reason := quality.failure(); reason != "" {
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
	if info.RelayFormat == types.RelayFormatClaude {
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)

		if claudeResponse.Type == "message_start" {
			// message_start, 获取usage
			if claudeResponse.Message != nil {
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
		countClaudeStreamBillableTools(c, info, &claudeResponse)
		if err := helper.ClaudeChunkData(c, claudeResponse, data); err != nil && info.ChannelMeta != nil && info.ToolCompatibility != nil {
			return toolcompat.ResponseError(errClaudeStreamWrite)
		}
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		response := StreamResponseClaude2OpenAI(&claudeResponse)

		if !FormatClaudeResponseInfo(&claudeResponse, response, claudeInfo) {
			return nil
		}
		response.Model = info.PublicResponseModelName(response.Model)
		countClaudeStreamBillableTools(c, info, &claudeResponse)

		err = helper.ObjectData(c, response)
		if err != nil {
			if info.ChannelMeta != nil && info.ToolCompatibility != nil {
				return toolcompat.ResponseError(errClaudeStreamWrite)
			}
			logger.LogError(c, "send_stream_response_failed: "+err.Error())
		}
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
	if !q.tool || event.Type != "message_delta" || info.ChannelMeta == nil || info.ToolCompatibility == nil {
		return
	}
	// message_start is provisional. The cumulative delta replaces its output
	// even when zero. With no final count, estimate the complete tool turn.
	q.reportedToolOutput = gjson.Get(data, "usage.output_tokens").Type == gjson.Number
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
	if !freeRefusal && !q.reportedToolOutput && (claudeInfo.Usage.CompletionTokens == 0 || !claudeInfo.Done) {
		if common.DebugEnabled {
			common.SysLog("claude response usage is not complete, maybe upstream error")
		}
		// 只补缺失字段，不整份覆盖——保留 message_start 已拿到的 cache 字段
		fallback := service.ResponseText2Usage(c, claudeInfo.ResponseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		if claudeInfo.Usage.CompletionTokens == 0 ||
			(!claudeInfo.Done && fallback.CompletionTokens > claudeInfo.Usage.CompletionTokens) {
			claudeInfo.Usage.CompletionTokens = fallback.CompletionTokens
		}
		if missingInputUsage {
			claudeInfo.Usage.PromptTokens = fallback.PromptTokens
		}
		claudeInfo.Usage.TotalTokens = claudeInfo.Usage.PromptTokens + claudeInfo.Usage.CompletionTokens
		// The initial snapshot may contain only input/cache counts. Keep
		// those counts and carry the tool estimate through to settlement.
		if q.tool && info.ChannelMeta != nil && info.ToolCompatibility != nil && claudeInfo.Usage.CompletionTokens > 0 {
			billing := claudeInfo.Usage.BillingUsage
			if billing == nil {
				usage := buildMessageDeltaPatchUsage(nil, claudeInfo)
				usage.OutputTokens = claudeInfo.Usage.CompletionTokens
				billing = dto.NewClaudeMessagesBillingUsage(usage)
				billing.Estimated = true
				claudeInfo.Usage.BillingUsage = billing
			} else if billing.ClaudeUsage != nil && billing.ClaudeUsage.OutputTokens == 0 {
				billing.ClaudeUsage.OutputTokens = claudeInfo.Usage.CompletionTokens
				billing.Estimated = true
			}
		}
	}
	if claudeInfo.Usage != nil {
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

func (q *claudeAnswerQuality) finishStream(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) {
	q.finalizeUsage(c, info, claudeInfo)
	if info.RelayFormat == types.RelayFormatClaude {
		//
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		if info.ShouldIncludeUsage {
			openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(claudeInfo.Usage)
			response := helper.GenerateFinalUsageResponse(claudeInfo.ResponseId, claudeInfo.Created, info.PublicResponseModelName(info.UpstreamModelName), openAIUsage)
			err := helper.ObjectData(c, response)
			if err != nil {
				common.SysLog("send final response failed: " + err.Error())
			}
		}
		helper.Done(c)
	}
}

func (e *claudeAnswerQuality) interrupt(c *gin.Context, info *relaycommon.RelayInfo, parsed *ClaudeResponseInfo, reason string) *types.NewAPIError {
	var partial *dto.Usage
	if (e.visible || e.tool && e.stopped) && helper.StreamDataWritten(c) {
		e.finalizeUsage(c, info, parsed)
		partial = parsed.Usage
	}
	return info.MarkResponseFailure(reason, partial)
}

func ClaudeStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	var err *types.NewAPIError
	var quality claudeAnswerQuality
	compatErr := scanClaudeStream(c, resp, info, claudeInfo, func(data string, sr *helper.StreamResult) {
		err = handleStreamResponseData(c, info, claudeInfo, data, &quality, sr.ErrorEvent)
		if err != nil {
			sr.Stop(err)
		} else if quality.stopped {
			sr.Done()
		}
	})
	if err != nil {
		if helper.StreamDataWritten(c) {
			quality.interrupt(c, info, claudeInfo, "stream_error")
		}
		return nil, err
	}
	if c.Request.Context().Err() != nil && !info.StreamOutcome().UpstreamFailed {
		info.MarkDownstreamCancelled()
		if !quality.visible && !quality.tool && !quality.thinking && claudeInfo.Usage.CompletionTokens == 0 {
			info.MarkCancelledWithoutBillableOutput()
		} else {
			quality.finalizeUsage(c, info, claudeInfo)
		}
		return claudeInfo.Usage, nil
	}
	if compatErr != nil {
		quality.interrupt(c, info, claudeInfo, "invalid_tool")
		return nil, compatErr
	}
	if !quality.stopped || info.StreamStatus != nil && !info.StreamStatus.IsNormalEnd() && info.StreamStatus.EndReason != relaycommon.StreamEndReasonScannerErr {
		return nil, quality.interrupt(c, info, claudeInfo, "abnormal_end")
	}
	if reason := quality.failure(); reason != "" {
		return nil, info.MarkResponseFailure(reason, nil)
	}

	quality.finishStream(c, info, claudeInfo)
	return claudeInfo.Usage, nil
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
