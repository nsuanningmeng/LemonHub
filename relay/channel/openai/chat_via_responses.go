package openai

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// A provider cancellation has no successful Chat terminal. Its snapshot
// can include text or calls that were never forwarded to the client.
func cancelledResponsesSnapshot(eventType string, response *dto.OpenAIResponsesResponse) bool {
	if eventType == "response.cancelled" || eventType == "response.canceled" {
		return true
	}
	if response == nil {
		return false
	}
	status := strings.TrimSpace(gjson.ParseBytes(response.Status).Str)
	return strings.EqualFold(status, "cancelled") || strings.EqualFold(status, "canceled")
}

// The streaming converter renders only output_text from terminal snapshots.
// Preserve refusals and text aliases accepted by compatible gateways.
func normalizeResponsesMessageText(resp *dto.OpenAIResponsesResponse) {
	for i := range resp.Output {
		item := &resp.Output[i]
		if item.Type != "message" {
			continue
		}
		for j := range item.Content {
			part := &item.Content[j]
			if part.Refusal != "" && (part.Text == "" || part.Type == "refusal") {
				part.Text, part.Type = part.Refusal, "output_text"
			} else if (part.Type == "" || part.Type == "text") && part.Text != "" {
				part.Type = "output_text"
			}
		}
	}
}

func OaiResponsesToChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)
	tools := newResponseTools(info, resp, false)

	var responsesResp dto.OpenAIResponsesResponse
	body, err := io.ReadAll(resp.Body)
	if errors.Is(err, toolcompat.ErrResponseTooLarge) {
		info.MarkResponseFailure("invalid_tool", nil)
		return nil, toolcompat.ResponseError(err)
	}
	if err != nil {
		if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
			return nil, types.NewErrorWithStatusCode(requestErr, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}

	if tools != nil {
		if err := tools.validate(string(body), false); err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
	}
	if err := common.Unmarshal(body, &responsesResp); err != nil {
		if tools != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(errToolResponseInvalid)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	observed := responsesUsageAccumulator{info: info}
	if apiErr := ClassifyOpenAIEmbeddedError(responsesResp.Error); apiErr != nil {
		if tools != nil && tools.policy.EmbeddedError(body) {
			info.MarkResponseFailure("invalid_tool", nil)
		}
		return nil, apiErr
	}
	if cancelledResponsesSnapshot("", &responsesResp) {
		info.CapabilityProtocol = ""
		return nil, info.MarkResponseFailure("abnormal_end", nil)
	}
	if tools != nil {
		observed.observeResponse(&responsesResp)
		_, err = tools.dropTruncatedCalls(&responsesResp, "", "")
		if err == nil {
			err = tools.complete(&responsesResp, false)
		}
		if err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
	}
	if info.CapabilityProtocol != "" && !validCapabilityResponsesReply(&responsesResp, false) {
		info.CapabilityProtocol = ""
	}
	if apiErr := checkResponsesAnswer(info, &responsesResp, true); apiErr != nil {
		return nil, apiErr
	}
	normalizeResponsesMessageText(&responsesResp)
	responsesResp.Model = info.PublicResponseModelName(responsesResp.Model)

	chatResult, err := relayconvert.ConvertResponse(c, info, types.RelayFormatOpenAI, &responsesResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	chatResp, ok := chatResult.Value.(*dto.OpenAITextResponse)
	if !ok {
		return nil, types.NewOpenAIError(fmt.Errorf("expected OpenAI chat response, got %T", chatResult.Value), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if chatID := helper.GetResponseID(c); chatID != "" {
		chatResp.Id = chatID
	}
	usage := chatResult.Usage

	if tools != nil && (observed.usage != nil || len(tools.calls) > 0) {
		usage = observed.finish()
		chatResp.Usage = *usage
	} else if usage == nil || usage.TotalTokens == 0 {
		text := service.ExtractOutputTextFromResponses(&responsesResp)
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		chatResp.Usage = *usage
	}

	responseValue := any(chatResp)
	if info.RelayFormat != types.RelayFormatOpenAI {
		targetResult, err := relayconvert.ConvertResponse(c, info, info.RelayFormat, chatResp)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		responseValue = targetResult.Value
	}
	responseBody, err := common.Marshal(responseValue)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}

	tools.countConverted(info)
	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiResponsesToChatBufferedStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)
	tools := newResponseTools(info, resp, true)

	observed := responsesUsageAccumulator{info: info}
	accumulator := relayconvert.NewResponsesBufferedAccumulator()
	var evidence responsesCapabilityEvidence
	var finalResponse *dto.OpenAIResponsesResponse
	var streamErr *types.NewAPIError

	scanner := helper.NewStreamScanner(resp.Body)
	scanner.Split(bufio.ScanLines)
	var errorEvent bool
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			errorEvent = false
			continue
		}
		if strings.HasPrefix(line, "event:") {
			errorEvent = helper.SSEErrorEvent(line)
			continue
		}
		if len(line) < 6 || line[:5] != "data:" {
			continue
		}
		data := line[5:]
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			if data == "[DONE]" {
				break
			}
			continue
		}

		var streamResp dto.ResponsesStreamResponse
		if err := tools.decodeEvent(data, &streamResp); err != nil {
			if tools != nil {
				info.MarkResponseFailure("invalid_tool", nil)
				return nil, toolcompat.ResponseError(err)
			}
			logger.LogError(c, "failed to unmarshal buffered responses stream event: "+err.Error())
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			break
		}
		if info.CapabilityProtocol != "" {
			if streamResp.Type == "error" || streamResp.Type == "response.canceled" || streamResp.Type == "response.cancelled" ||
				(streamResp.Response != nil && streamResp.Response.Error != nil) || relaycommon.CapabilityResponseHasError(common.StringToByteSlice(data)) {
				info.CapabilityProtocol = ""
			} else {
				evidence.observe(&streamResp, streamResp.Type == "response.completed" || streamResp.Type == "response.done")
			}
		}
		completed, other, failed := responsesStreamTerminal(&streamResp, data, errorEvent)
		if failed {
			if tools != nil {
				tools.embeddedError(data, errorEvent)
			}
			info.MarkResponseFailure("stream_error", nil)
			return nil, responsesStreamUpstreamError(data)
		}
		if other && cancelledResponsesSnapshot(streamResp.Type, streamResp.Response) {
			info.CapabilityProtocol = ""
			return nil, info.MarkResponseFailure("abnormal_end", nil)
		}
		if tools != nil {
			observed.observe(&streamResp)
			frames, err := tools.events(responseToolEvent{event: streamResp, data: data}, completed, other, false)
			if err != nil {
				info.MarkResponseFailure("invalid_tool", nil)
				return nil, toolcompat.ResponseError(err)
			}
			for i := range frames {
				accumulator.ProcessEvent(&frames[i].event)
			}
		} else {
			accumulator.ProcessEvent(&streamResp)
		}
		if completed || other {
			finalResponse = streamResp.Response
			if streamResp.Type == "response.incomplete" && finalResponse != nil && len(finalResponse.Status) == 0 {
				finalResponse.Status = []byte(`"incomplete"`)
			}
			break
		}
	}
	// Transport EOF or [DONE] alone must never synthesize completion.
	if info.CapabilityProtocol != "" && !evidence.complete {
		info.CapabilityProtocol = ""
	}
	if streamErr != nil {
		return nil, streamErr
	}
	if err := scanner.Err(); errors.Is(err, toolcompat.ErrResponseTooLarge) {
		return nil, toolcompat.ResponseError(err)
	}
	if err := scanner.Err(); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	if finalResponse == nil {
		return nil, info.MarkResponseFailure("abnormal_end", nil)
	}
	finalResponse.Model = info.PublicResponseModelName(finalResponse.Model)
	accumulator.SupplementResponseOutput(finalResponse)
	normalizeResponsesMessageText(finalResponse)
	if apiErr := checkResponsesAnswer(info, finalResponse, true); apiErr != nil {
		return nil, apiErr
	}

	chatResult, err := relayconvert.ConvertResponse(c, info, types.RelayFormatOpenAI, finalResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	chatResp, ok := chatResult.Value.(*dto.OpenAITextResponse)
	if !ok {
		return nil, types.NewOpenAIError(fmt.Errorf("expected OpenAI chat response, got %T", chatResult.Value), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if chatID := helper.GetResponseID(c); chatID != "" {
		chatResp.Id = chatID
	}
	usage := chatResult.Usage
	if tools != nil && (observed.usage != nil || len(tools.calls) > 0) {
		usage = observed.finish()
		chatResp.Usage = *usage
	} else if usage == nil || usage.TotalTokens == 0 {
		text := service.ExtractOutputTextFromResponses(finalResponse)
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		chatResp.Usage = *usage
	}

	responseValue := any(chatResp)
	if info.RelayFormat != types.RelayFormatOpenAI {
		targetResult, err := relayconvert.ConvertResponse(c, info, info.RelayFormat, chatResp)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		responseValue = targetResult.Value
	}
	responseBody, err := common.Marshal(responseValue)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}

	tools.countConverted(info)
	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiResponsesToChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)
	tools := newResponseTools(info, resp, true)

	responseId := helper.GetResponseID(c)
	createAt := time.Now().Unix()
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAIResponses, info.RelayFormat, relayconvert.ResponseStreamOptions{
		ID:      responseId,
		Model:   info.PublicResponseModelName(info.UpstreamModelName),
		Created: createAt,
	})
	if err != nil {
		info.MarkUpstreamFailureStatus(http.StatusBadGateway)
		return nil, types.NewOpenAIError(fmt.Errorf("invalid Responses conversion route"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	streamErr := (*types.NewAPIError)(nil)
	accumulator := responsesUsageAccumulator{info: info}
	var evidence responsesCapabilityEvidence
	quality := answerQuality{convertedResponses: true}
	var failureReason string

	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo == nil {
		info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}
	}

	sendGeminiResponse := func(geminiResponse *dto.GeminiChatResponse) bool {
		if geminiResponse == nil {
			return true
		}

		if err := helper.ObjectData(c, geminiResponse); err != nil {
			streamErr = responsesStreamWriteError(c, err)
			return false
		}
		return true
	}

	sendStreamResult := func(result relayconvert.ResponseResult) bool {
		switch value := result.Value.(type) {
		case dto.ChatCompletionsStreamResponse:
			if len(value.Choices) == 0 && value.Usage == nil {
				return true
			}
			if err := helper.ObjectData(c, &value); err != nil {
				streamErr = responsesStreamWriteError(c, err)
				return false
			}
			return true
		case *dto.ChatCompletionsStreamResponse:
			if value == nil || (len(value.Choices) == 0 && value.Usage == nil) {
				return true
			}
			if err := helper.ObjectData(c, value); err != nil {
				streamErr = responsesStreamWriteError(c, err)
				return false
			}
			return true
		case dto.ClaudeResponse:
			if err := helper.ClaudeData(c, value); err != nil {
				streamErr = responsesStreamWriteError(c, err)
				return false
			}
			return true
		case *dto.ClaudeResponse:
			if value == nil {
				return true
			}
			if err := helper.ClaudeData(c, *value); err != nil {
				streamErr = responsesStreamWriteError(c, err)
				return false
			}
			return true
		case dto.GeminiChatResponse:
			return sendGeminiResponse(&value)
		case *dto.GeminiChatResponse:
			return sendGeminiResponse(value)
		default:
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
			streamErr = types.NewOpenAIError(fmt.Errorf("invalid converted stream response type"), types.ErrorCodeBadResponse, http.StatusBadGateway)
			return false
		}
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var streamResp dto.ResponsesStreamResponse
		if err := tools.decodeEvent(data, &streamResp); err != nil {
			streamErr = types.NewOpenAIError(fmt.Errorf("invalid upstream Responses stream event"), types.ErrorCodeBadResponse, http.StatusBadGateway)
			if tools != nil {
				failureReason = "invalid_tool"
				streamErr = toolcompat.ResponseError(err)
			}
			info.MarkUpstreamFailureStatus(streamErr.StatusCode)
			sr.Stop(streamErr)
			return
		}
		completed, otherTerminal, failed := responsesStreamTerminal(&streamResp, data, sr.ErrorEvent)
		if info.CapabilityProtocol != "" {
			evidence.observe(&streamResp, completed)
		}
		if c.Request.Context().Err() != nil && !completed && !otherTerminal && !failed {
			info.MarkDownstreamCancelled()
			return
		}
		if otherTerminal && cancelledResponsesSnapshot(streamResp.Type, streamResp.Response) {
			// Preserve measured usage for a delivered partial answer without
			// estimating tokens from an undelivered cancellation snapshot.
			if streamResp.Response != nil && streamResp.Response.Usage != nil {
				accumulator.observeResponse(&dto.OpenAIResponsesResponse{Usage: streamResp.Response.Usage})
			}
			info.MarkOtherUpstreamTerminal()
			failureReason = "abnormal_end"
			streamErr = info.MarkResponseFailure(failureReason, nil)
			sr.Stop(streamErr)
			return
		}
		accumulator.observe(&streamResp)
		if failed {
			if tools != nil && tools.embeddedError(data, sr.ErrorEvent) {
				failureReason = "invalid_tool"
			}
			streamErr = responsesStreamUpstreamError(data)
			info.MarkUpstreamFailureStatus(streamErr.StatusCode)
			sr.Stop(streamErr)
			return
		}
		frames := []responseToolEvent{{event: streamResp, data: data}}
		if tools != nil {
			var err error
			frames, err = tools.events(frames[0], completed, otherTerminal, false)
			if err != nil {
				failureReason = "invalid_tool"
				streamErr = toolcompat.ResponseError(err)
				info.MarkUpstreamFailureStatus(streamErr.StatusCode)
				sr.Stop(streamErr)
				return
			}
		}
		next := quality
		if completed && tools != nil && len(tools.native) > 0 {
			// A completed event may omit output after all call deltas were sent.
			next.tool, next.finished = true, true
		}
		for i := range frames {
			event := &frames[i].event
			next.observeEvent(event)
			if undeclaredResponseCall(info, event) {
				failureReason = "invalid_tool"
				streamErr = info.MarkResponseFailure(failureReason, nil)
				sr.Stop(streamErr)
				return
			}
		}
		if completed || otherTerminal {
			if reason := next.failure(); reason != "" {
				failureReason = reason
				streamErr = info.MarkResponseFailure(reason, nil)
				sr.Stop(streamErr)
				return
			}
		}
		if completed {
			info.MarkUpstreamCompleted()
			sr.Done()
		} else if otherTerminal {
			info.MarkOtherUpstreamTerminal()
			sr.Stop(nil)
		}
		if c.Request.Context().Err() != nil {
			info.MarkDownstreamCancelled()
			streamErr = responsesStreamWriteError(c, c.Request.Context().Err())
			return
		}
		if info.RelayFormat == types.RelayFormatGemini && (completed || otherTerminal) {
			frames = tools.geminiEvents(frames)
		}
		for i := range frames {
			streamResp := frames[i].event
			if streamResp.Type == "response.refusal.delta" {
				streamResp.Type = "response.output_text.delta"
			}
			if streamResp.Response != nil {
				normalizeResponsesMessageText(streamResp.Response)
				streamResp.Response.Model = info.PublicResponseModelName(streamResp.Response.Model)
			}

			results, err := relayconvert.ConvertStreamResponseChunk(c, info, state, &streamResp)
			if err != nil {
				streamErr = types.NewOpenAIError(fmt.Errorf("invalid converted Responses stream event"), types.ErrorCodeBadResponse, http.StatusBadGateway)
				info.MarkUpstreamFailureStatus(streamErr.StatusCode)
				sr.Stop(streamErr)
				return
			}
			for _, result := range results {
				if !sendStreamResult(result) {
					if c.Request.Context().Err() != nil {
						info.MarkDownstreamCancelled()
					} else {
						sr.Stop(nil)
					}
					return
				}
			}
		}
		quality = next
		if c.Request.Context().Err() != nil {
			info.MarkDownstreamCancelled()
		}
	})

	if info.CapabilityProtocol != "" && !evidence.complete {
		info.CapabilityProtocol = ""
	}
	observeResponsesStreamEnd(c, info)
	if tools != nil && info.StreamStatus != nil && errors.Is(info.StreamStatus.EndError, toolcompat.ErrResponseTooLarge) {
		info.MarkResponseFailure("invalid_tool", quality.partial(accumulator.finish()))
		return nil, toolcompat.ResponseError(toolcompat.ErrResponseTooLarge)
	}
	if tools != nil && !info.StreamOutcome().UpstreamCompleted && !info.StreamOutcome().OtherUpstreamTerminal && !info.StreamOutcome().UpstreamFailed && c.Request.Context().Err() == nil && (tools.policy.Required || len(tools.held) > 0) {
		info.MarkUpstreamFailureStatus(http.StatusBadGateway)
		info.MarkResponseFailure("invalid_tool", quality.partial(accumulator.finish()))
		return nil, toolcompat.ResponseError(errToolResponseInvalid)
	}
	if info.StreamOutcome().UpstreamFailed {
		if failureReason == "" {
			failureReason = "stream_error"
		}
		if failureReason == "invalid_tool" || helper.StreamDataWritten(c) || quality.visible || quality.thinking {
			info.MarkResponseFailure(failureReason, quality.partial(accumulator.finish()))
		}
		if streamErr != nil {
			return nil, streamErr
		}
		return nil, responsesStreamEndError()
	}
	if streamErr != nil {
		return responsesConvertedWriteFailure(c, &accumulator, streamErr)
	}
	if usage, cancelled := responsesCancellationUsage(c, &accumulator); cancelled {
		return usage, nil
	}
	usage := accumulator.finish()
	if outcome := info.StreamOutcome(); !outcome.UpstreamCompleted && !outcome.OtherUpstreamTerminal {
		return nil, info.MarkResponseFailure("abnormal_end", quality.partial(usage))
	}
	state.SetUsage(usage)
	if c.Request.Context().Err() != nil {
		return responsesConvertedWriteFailure(c, &accumulator, c.Request.Context().Err())
	}

	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo != nil {
		info.ClaudeConvertInfo.Usage = usage
	}
	finalResults, err := relayconvert.FinalizeStreamResponse(c, info, state)
	if err != nil {
		info.MarkUpstreamFailureStatus(http.StatusBadGateway)
		return nil, types.NewOpenAIError(fmt.Errorf("invalid finalized Responses stream"), types.ErrorCodeBadResponse, http.StatusBadGateway)
	}

	for _, result := range finalResults {
		if !sendStreamResult(result) {
			return responsesConvertedWriteFailure(c, &accumulator, streamErr)
		}
	}
	if info.RelayFormat == types.RelayFormatOpenAI && info.ShouldIncludeUsage && usage != nil {
		if err := helper.ObjectData(c, helper.GenerateFinalUsageResponse(responseId, createAt, info.PublicResponseModelName(info.UpstreamModelName), *usage)); err != nil {
			return responsesConvertedWriteFailure(c, &accumulator, err)
		}
	}
	if info.RelayFormat == types.RelayFormatOpenAI {
		if err := helper.Done(c); err != nil {
			return responsesConvertedWriteFailure(c, &accumulator, err)
		}
	}
	tools.countConverted(info)
	return usage, nil
}
