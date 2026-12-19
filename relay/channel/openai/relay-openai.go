package openai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openrouter"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

func sendStreamData(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool) error {
	if data == "" {
		return nil
	}
	publicData, err := info.RewriteModelForPublicResponse(common.StringToByteSlice(data), "model")
	if err != nil {
		return err
	}
	data = string(publicData)

	if !forceFormat && !thinkToContent {
		return writeOpenAIStreamData(c, "data: "+data+"\n\n")
	}

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &lastStreamResponse); err != nil {
		return err
	}

	if !thinkToContent {
		return writeOpenAIChatObject(c, info, lastStreamResponse)
	}

	hasThinkingContent := false
	hasContent := false
	compatibility := info.ChannelMeta != nil && info.ToolCompatibility != nil
	var thinkingContent strings.Builder
	for _, choice := range lastStreamResponse.Choices {
		if len(choice.Delta.GetReasoningContent()) > 0 {
			hasThinkingContent = true
			thinkingContent.WriteString(choice.Delta.GetReasoningContent())
		}
		if len(choice.Delta.GetContentString()) > 0 || compatibility && len(choice.Delta.ToolCalls) > 0 {
			hasContent = true
		}
	}

	// Handle think to content conversion
	if info.ThinkingContentInfo.IsFirstThinkingContent {
		if hasThinkingContent {
			response := lastStreamResponse.Copy()
			for i := range response.Choices {
				// send `think` tag with thinking content
				response.Choices[i].Delta.SetContentString("<think>\n" + thinkingContent.String())
				response.Choices[i].Delta.ReasoningContent = nil
				response.Choices[i].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.IsFirstThinkingContent = false
			info.ThinkingContentInfo.HasSentThinkingContent = true
			return writeOpenAIChatObject(c, info, response)
		}
	}

	if lastStreamResponse.Choices == nil || len(lastStreamResponse.Choices) == 0 {
		return writeOpenAIChatObject(c, info, lastStreamResponse)
	}

	// Process each choice
	for i, choice := range lastStreamResponse.Choices {
		// Handle transition from thinking to content
		// only send `</think>` tag when previous thinking content has been sent
		if hasContent && !info.ThinkingContentInfo.SendLastThinkingContent && info.ThinkingContentInfo.HasSentThinkingContent {
			response := lastStreamResponse.Copy()
			if compatibility {
				// The closing tag is a separate frame. Only the original chunk
				// may carry a function call, finish or usage.
				response.Usage = nil
			}
			for j := range response.Choices {
				if compatibility {
					response.Choices[j] = dto.ChatCompletionsStreamResponseChoice{Index: response.Choices[j].Index}
				}
				response.Choices[j].Delta.SetContentString("\n</think>\n")
				response.Choices[j].Delta.ReasoningContent = nil
				response.Choices[j].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.SendLastThinkingContent = true
			if err := writeOpenAIChatObject(c, info, response); err != nil {
				return err
			}
		}

		// Convert reasoning content to regular content if any
		if len(choice.Delta.GetReasoningContent()) > 0 {
			lastStreamResponse.Choices[i].Delta.SetContentString(choice.Delta.GetReasoningContent())
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		} else if !hasThinkingContent && !hasContent {
			// flush thinking content
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		}
	}

	return writeOpenAIChatObject(c, info, lastStreamResponse)
}

// Only decode metadata here. The typed Chat response below parses the
// choices once, without also retaining a second tree of untyped objects.
type chatResponseEnvelope struct {
	Error any `json:"error"`
	Usage any `json:"usage"`
}

func validChatFinish(reason string) bool {
	return reason == "stop" || reason == "tool_calls" || reason == "function_call"
}

func validCapabilityChatChoice(reply *dto.OpenAITextResponse) bool {
	if reply.Error != nil || len(reply.Choices) != 1 {
		return false
	}
	choice := &reply.Choices[0]
	return (choice.Role == "" || choice.Role == "assistant") && (choice.FinishReason == "" || validChatFinish(choice.FinishReason))
}

func validCapabilityChatReply(reply *dto.OpenAITextResponse, tool bool) bool {
	if !validCapabilityChatChoice(reply) {
		return false
	}
	if tool {
		return true
	}
	switch content := reply.Choices[0].Content.(type) {
	case string:
		return strings.TrimSpace(content) != ""
	case []any:
		for _, part := range content {
			item, _ := part.(map[string]any)
			text, _ := item["text"].(string)
			if item["type"] == "text" && strings.TrimSpace(text) != "" {
				return true
			}
		}
	}
	return false
}

// Use the upstream finish reason, since downstream conversion can generate a
// terminal event even when the provider ended the stream prematurely.
type chatCapabilityEvidence struct {
	protocol         string
	output, finished bool
}

func (e *chatCapabilityEvidence) observe(chunk *dto.ChatCompletionsStreamResponse) {
	if e.protocol == "" {
		return
	}
	if hasNonEmptyJSONValue(chunk.Error) {
		e.protocol = ""
		return
	}
	if len(chunk.Choices) == 0 {
		return // Usage-only frame.
	}
	choice := &chunk.Choices[0]
	if e.finished || len(chunk.Choices) != 1 || choice.Index != 0 || choice.Delta.Role != "" && choice.Delta.Role != "assistant" {
		e.protocol = ""
		return
	}
	if !e.output {
		e.output = strings.TrimSpace(choice.Delta.GetContentString()) != ""
		for i := range choice.Delta.ToolCalls {
			if strings.TrimSpace(choice.Delta.ToolCalls[i].Function.Name) != "" {
				e.output = true
				break
			}
		}
	}
	if reason := choice.FinishReason; reason != nil && *reason != "" {
		e.finished = validChatFinish(*reason)
		if !e.finished {
			e.protocol = ""
		}
	}
}

func OaiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	evidence := chatCapabilityEvidence{protocol: info.CapabilityProtocol}
	info.CapabilityProtocol = ""
	model := info.UpstreamModelName
	var responseId string
	var createAt int64 = 0
	var systemFingerprint string
	var containStreamUsage bool
	var responseTextBuilder strings.Builder
	var toolCount int
	var usage = &dto.Usage{}

	var usageStreamData, lastObservedData string
	seenStreamToolCalls := make(map[string]struct{})
	var streamFunctionCallNames []string
	tools := newChatTools(info, resp, true)
	emit := func(data string, changed bool) error {
		hideUsage := info.RelayFormat == types.RelayFormatOpenAI && !info.ShouldIncludeUsage
		if hideUsage || changed {
			filtered, send, err := filterChatStreamData(data, hideUsage, changed)
			if err != nil {
				return errors.New("invalid upstream stream frame")
			}
			if !send {
				return nil
			}
			data = filtered
		}
		collectStreamFunctionCallNames(data, seenStreamToolCalls, &streamFunctionCallNames)
		return HandleStreamFormat(c, info, data, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent, true)
	}
	var fatal *types.NewAPIError
	var quality answerQuality
	var pending chatCallBuffer
	var progress chatProgress
	var geminiFinishes []dto.ChatCompletionsStreamResponseChoice
	var deferGeminiUsage bool
	deliveredBytes := 0
	failureReason := "stream_error"
	// The scanner joins callbacks before inspecting this state. Only generate
	// a partial estimate when actual output survived compatibility filtering.
	failGeneration := func(reason string) *types.NewAPIError {
		var partial *dto.Usage
		if quality.visible || quality.tool && quality.finished {
			partial = usage
			if !containStreamUsage {
				partial = service.ResponseText2Usage(c, responseTextBuilder.String()[:deliveredBytes], info.UpstreamModelName, info.GetEstimatePromptTokens())
			}
			applyUsagePostProcessing(info, partial, common.StringToByteSlice(usageStreamData))
		}
		return info.MarkResponseFailure(reason, partial)
	}
	helper.StreamScannerHandlerWithFirstResponse(c, resp, info, tools.hasStreamOutput, func(data string, sr *helper.StreamResult) {
		fail := func(err *types.NewAPIError) { fatal = err; sr.Stop(err) }
		if err := tools.frame(data, "delta"); err != nil {
			failureReason = "invalid_tool"
			fail(toolcompat.ResponseErrorWithCode(err, types.ErrorCodeBadResponse))
			return
		}
		var envelope *chatResponseEnvelope
		if err := common.UnmarshalJsonStr(data, &envelope); err != nil || envelope == nil {
			fail(types.NewOpenAIError(fmt.Errorf("invalid upstream stream frame"), types.ErrorCodeBadResponse, http.StatusBadGateway))
			return
		}
		if embedded := ClassifyOpenAIEmbeddedError(envelope.Error); embedded != nil {
			if tools.embeddedError(embedded.StatusCode, common.StringToByteSlice(data)) {
				failureReason = "invalid_tool"
			}
			fail(embedded)
			return
		}
		lastObservedData = data
		var chunk dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &chunk); err != nil {
			fail(types.NewOpenAIError(fmt.Errorf("invalid upstream stream frame"), types.ErrorCodeBadResponse, http.StatusBadGateway))
			return
		}
		if !progress.observe(&chunk) {
			fail(info.MarkResponseFailure("abnormal_end", nil))
			return
		}
		evidence.observe(&chunk)
		if chunk.Id != "" {
			responseId = chunk.Id
		}
		if chunk.Created != 0 {
			createAt = chunk.Created
		}
		if chunk.Model != "" {
			model = chunk.Model
		}
		if chunk.GetSystemFingerprint() != "" {
			systemFingerprint = chunk.GetSystemFingerprint()
		}
		if service.ValidUsage(chunk.Usage) {
			usage = chunk.Usage
			containStreamUsage = true
			usageStreamData = data
		}
		// A Claude or Gemini client can have a non-Chat RelayMode. Estimate
		// from the actual Chat completion before converting any tool text.
		var err error
		if tools != nil {
			if err := tools.observe(&chunk); err != nil {
				failureReason = "invalid_tool"
				fail(toolcompat.ResponseErrorWithCode(err, types.ErrorCodeBadResponse))
				return
			}
		}
		if info.RelayMode == relayconstant.RelayModeCompletions {
			err = processTokenData(info.RelayMode, data, &responseTextBuilder, &toolCount)
		} else {
			err = ProcessStreamResponse(chunk, &responseTextBuilder, &toolCount)
		}
		if err != nil {
			fail(types.NewOpenAIError(fmt.Errorf("invalid upstream stream frame"), types.ErrorCodeBadResponse, http.StatusBadGateway))
			return
		}
		output, err := tools.chunk(&chunk, data)
		if err != nil {
			failureReason = "invalid_tool"
			fail(toolcompat.ResponseErrorWithCode(err, types.ErrorCodeBadResponse))
			return
		}
		if held, err := pending.hold(&chunk, output, output != data, info); err != nil {
			failureReason = "invalid_tool"
			fail(toolcompat.ResponseErrorWithCode(err, types.ErrorCodeBadResponse))
			return
		} else if held {
			return
		}
		next := quality
		next.observeChat(&chunk, output, info)
		if next.tool && noFunctionTools(info) {
			failureReason = "invalid_tool"
			fail(info.MarkResponseFailure(failureReason, nil))
			return
		}
		if next.failed {
			fail(info.MarkResponseFailure("stream_error", nil))
			return
		}
		if next.finished && next.failure() != "" {
			// A fabricated stop must not escape before an error event.
			quality = next
			return
		}
		// The native Gemini finish is the client terminal. Keep text
		// incremental but do not emit STOP ahead of a late error frame.
		if info.RelayFormat == types.RelayFormatGemini && next.finished {
			// Keep an upstream usage tail after the deferred finish.
			changed := chunk.Usage != nil
			if changed {
				deferGeminiUsage = true
				if len(chunk.Choices) == 0 {
					return
				}
				chunk.Usage = nil
			}
			for i := range chunk.Choices {
				choice := &chunk.Choices[i]
				if choice.FinishReason == nil || *choice.FinishReason == "" {
					continue
				}
				if len(geminiFinishes) >= maxChatToolChoices {
					fail(info.MarkResponseFailure("abnormal_end", nil))
					return
				}
				geminiFinishes = append(geminiFinishes, dto.ChatCompletionsStreamResponseChoice{Index: choice.Index, FinishReason: choice.FinishReason})
				choice.FinishReason = nil
				changed = true
			}
			if changed {
				encoded, err := common.Marshal(chunk)
				if err != nil {
					fail(info.MarkResponseFailure("abnormal_end", nil))
					return
				}
				output = string(encoded)
			}
		}
		if err := emit(output, output != data); err != nil {
			if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
				fail(types.NewErrorWithStatusCode(requestErr, types.ErrorCodeBadResponse, http.StatusBadGateway))
			} else {
				fail(types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway))
			}
			return
		}
		quality = next
		deliveredBytes = responseTextBuilder.Len()
	})
	// A scanner can hand its callback a partial line after a read error.
	// The original overflow, not that secondary decode error, controls retry.
	if tools != nil && tools.body.Overflowed() {
		failGeneration("invalid_tool")
		return nil, toolcompat.ResponseErrorWithCode(errToolResponseTooLarge, types.ErrorCodeBadResponse)
	}
	// A callback fatal wins even if the scanner recorded DONE while it was queued.
	if fatal != nil && (c.Request.Context().Err() == nil || !errors.Is(fatal, c.Request.Context().Err())) {
		if failureReason == "invalid_tool" || helper.StreamDataWritten(c) || quality.visible || quality.thinking {
			failGeneration(failureReason)
		}
		return nil, fatal
	}
	if requestErr := c.Request.Context().Err(); requestErr != nil && !info.StreamOutcome().UpstreamFailed {
		status := info.StreamStatus
		if status == nil || status.EndReason != relaycommon.StreamEndReasonTimeout && status.EndReason != relaycommon.StreamEndReasonPanic && (status.EndError == nil || errors.Is(status.EndError, requestErr)) {
			info.MarkDownstreamCancelled()
			if !containStreamUsage && !quality.visible && !quality.thinking && !quality.tool {
				info.MarkCancelledWithoutBillableOutput()
			} else if !containStreamUsage {
				usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
			}
			applyUsagePostProcessing(info, usage, common.StringToByteSlice(usageStreamData))
			return usage, nil
		}
	}
	if info.StreamStatus != nil && (!info.StreamStatus.IsNormalEnd() || info.StreamStatus.HasErrors() || info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF && !progress.complete()) {
		return nil, failGeneration("abnormal_end")
	}
	tail, err := tools.tail(info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone)
	if err != nil {
		failGeneration("invalid_tool")
		return nil, toolcompat.ResponseErrorWithCode(err, types.ErrorCodeBadResponse)
	}
	if err := pending.stripTruncatedCalls(tools); err != nil {
		return nil, failGeneration("invalid_tool")
	}
	if info.RelayFormat == types.RelayFormatGemini && tools != nil {
		if err := pending.assembleGeminiCalls(tools); err != nil {
			return nil, failGeneration("invalid_tool")
		}
	}
	for i := range pending.frames {
		frame := &pending.frames[i]
		if err := emit(frame.raw, frame.changed); err != nil {
			return nil, failGeneration("abnormal_end")
		}
		quality.observeChat(&frame.chunk, frame.raw, info)
	}
	if tail != nil {
		tail.Id, tail.Created, tail.Model = responseId, createAt, model
		tail.SetSystemFingerprint(systemFingerprint)
		encoded, err := common.Marshal(tail)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		if err := emit(string(encoded), true); err != nil {
			return nil, failGeneration("abnormal_end")
		}
		quality.observeChat(tail, "", info)
	}
	if reason := quality.failure(); reason != "" {
		return nil, failGeneration(reason)
	}
	if len(geminiFinishes) > 0 {
		encoded, err := common.Marshal(dto.ChatCompletionsStreamResponse{Id: responseId, Created: createAt, Model: model, Choices: geminiFinishes})
		if err != nil || emit(string(encoded), false) != nil {
			return nil, failGeneration("abnormal_end")
		}
	}
	if !containStreamUsage {
		usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		usage.CompletionTokens += toolCount * 7
	}
	if usageStreamData == "" {
		usageStreamData = lastObservedData
	}
	applyUsagePostProcessing(info, usage, common.StringToByteSlice(usageStreamData))
	if err := finalizeObservedOpenAIStream(c, info, responseId, createAt, info.PublicResponseModelName(model), systemFingerprint, usage, containStreamUsage && !deferGeminiUsage); err != nil {
		info.MarkResponseFailure("abnormal_end", quality.partial(usage))
		if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
			return nil, types.NewErrorWithStatusCode(requestErr, types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	for _, name := range streamFunctionCallNames {
		info.CountBillableToolCall(dto.BuildInCallFunctionCall, name)
	}
	if evidence.output && evidence.finished {
		info.CapabilityProtocol = evidence.protocol
	}

	return usage, nil
}

func collectStreamFunctionCallNames(data string, seen map[string]struct{}, names *[]string) {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
		return
	}
	for _, choice := range streamResponse.Choices {
		for i, tc := range choice.Delta.ToolCalls {
			name := tc.Function.Name
			if name == "" {
				continue
			}
			toolIdx := i
			if tc.Index != nil {
				toolIdx = *tc.Index
			}
			key := fmt.Sprintf("%d-%d", choice.Index, toolIdx)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			*names = append(*names, name)
		}
	}
}

func OpenaiHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(errors.New("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	protocol := info.CapabilityProtocol
	info.CapabilityProtocol = ""
	tools := newChatTools(info, resp, false)
	var simpleResponse dto.OpenAITextResponse
	responseBody, err := io.ReadAll(resp.Body)
	if errors.Is(err, errToolResponseTooLarge) {
		info.MarkResponseFailure("invalid_tool", nil)
		return nil, toolcompat.ResponseError(err)
	}
	if err != nil {
		if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
			return nil, types.NewErrorWithStatusCode(requestErr, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	logger.LogDebug(c, "upstream response body: %s", responseBody)
	// Unmarshal to simpleResponse
	if info.ChannelType == constant.ChannelTypeOpenRouter && info.ChannelOtherSettings.IsOpenRouterEnterprise() {
		// 尝试解析为 openrouter enterprise
		var enterpriseResponse openrouter.OpenRouterEnterpriseResponse
		err = common.Unmarshal(responseBody, &enterpriseResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if enterpriseResponse.Success {
			responseBody = enterpriseResponse.Data
		} else {
			logger.LogError(c, fmt.Sprintf("openrouter enterprise response success=false, data: %s", enterpriseResponse.Data))
			return nil, types.NewOpenAIError(fmt.Errorf("openrouter response success=false"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	if tools != nil {
		if err := tools.frame(string(responseBody), "message"); err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
	}
	var envelope chatResponseEnvelope
	if err := common.Unmarshal(responseBody, &envelope); err == nil {
		if embedded := ClassifyOpenAIEmbeddedError(envelope.Error); embedded != nil {
			if tools.embeddedError(embedded.StatusCode, responseBody) {
				info.MarkResponseFailure("invalid_tool", nil)
			}
			return nil, embedded
		}
	}
	err = common.Unmarshal(responseBody, &simpleResponse)
	if err != nil {
		if tools != nil {
			return nil, types.NewOpenAIError(errToolResponseInvalid, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	simpleResponse.Model = info.PublicResponseModelName(simpleResponse.Model)
	responseBody, err = info.RewriteModelForPublicResponse(responseBody, "model")
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	for _, choice := range simpleResponse.Choices {
		if choice.FinishReason == constant.FinishReasonContentFilter {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_finish_reason=content_filter")
			break
		}
	}

	forceFormat := false
	if info.ChannelSetting.ForceFormat {
		forceFormat = true
	}

	usageModified := false
	usageHasTokenFields := false
	if rawUsage, ok := envelope.Usage.(map[string]any); ok {
		for _, key := range []string{"prompt_tokens", "completion_tokens", "total_tokens"} {
			if value, present := rawUsage[key]; present && value != nil {
				usageHasTokenFields = true
				break
			}
		}
	}
	if !usageHasTokenFields && simpleResponse.Usage.PromptTokens == 0 {
		completionTokens := simpleResponse.Usage.CompletionTokens
		if completionTokens == 0 {
			for _, choice := range simpleResponse.Choices {
				ctkm := service.CountTextToken(choice.Message.StringContent()+choice.Message.GetReasoningContent(), info.UpstreamModelName)
				completionTokens += ctkm
			}
		}
		simpleResponse.Usage = dto.Usage{
			PromptTokens:     info.GetEstimatePromptTokens(),
			CompletionTokens: completionTokens,
			TotalTokens:      info.GetEstimatePromptTokens() + completionTokens,
		}
		if info.CapabilityInput != nil {
			*info.CapabilityInput = -1
		}
		usageModified = true
	}

	applyUsagePostProcessing(info, &simpleResponse.Usage, responseBody)

	responseBody, err = tools.response(&simpleResponse, responseBody)
	if err != nil {
		info.MarkResponseFailure("invalid_tool", nil)
		return nil, toolcompat.ResponseError(err)
	}
	if apiErr := checkChatAnswer(info, &simpleResponse, responseBody); apiErr != nil {
		return nil, apiErr
	}
	hasTool := false
	for _, choice := range simpleResponse.Choices {
		for _, tc := range choice.Message.ParseToolCalls() {
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, tc.Function.Name)
			if protocol != "" && strings.TrimSpace(tc.Function.Name) != "" {
				hasTool = true
			}
		}
	}

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if usageModified {
			var bodyMap map[string]interface{}
			err = common.Unmarshal(responseBody, &bodyMap)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
			bodyMap["usage"] = simpleResponse.Usage
			responseBody, _ = common.Marshal(bodyMap)
		}
		if forceFormat {
			responseBody, err = common.Marshal(simpleResponse)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		} else {
			break
		}
	case types.RelayFormatClaude:
		convertResult, err := relayconvert.ConvertResponse(c, info, types.RelayFormatClaude, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		convertResult, err := relayconvert.ConvertResponse(c, info, types.RelayFormatGemini, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		geminiRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = geminiRespStr
	}

	if protocol != "" && validCapabilityChatReply(&simpleResponse, hasTool) {
		info.CapabilityProtocol = protocol
	}
	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &simpleResponse.Usage, nil
}

func writeOpenAIChatObject(c *gin.Context, info *relaycommon.RelayInfo, value any) error {
	data, err := common.Marshal(value)
	if err != nil {
		return err
	}
	if !info.ShouldIncludeUsage {
		var frame map[string]json.RawMessage
		if err := common.Unmarshal(data, &frame); err != nil {
			return err
		}
		delete(frame, "usage")
		data, err = common.Marshal(frame)
		if err != nil {
			return err
		}
	}
	return writeOpenAIStreamData(c, "data: "+string(data)+"\n\n")
}
