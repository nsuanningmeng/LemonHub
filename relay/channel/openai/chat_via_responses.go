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
)

func OaiResponsesToChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)
	tools := newResponseTools(info, resp, false)

	var responsesResp dto.OpenAIResponsesResponse
	body, err := io.ReadAll(resp.Body)
	if errors.Is(err, toolcompat.ErrResponseTooLarge) {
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
			return nil, toolcompat.ResponseError(err)
		}
	}
	if err := common.Unmarshal(body, &responsesResp); err != nil {
		if tools != nil {
			return nil, toolcompat.ResponseError(errToolResponseInvalid)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	observed := responsesUsageAccumulator{info: info}
	if tools != nil {
		if responsesResp.Error != nil {
			tools.policy.EmbeddedError(body)
			if apiErr := ClassifyOpenAIEmbeddedError(responsesResp.Error); apiErr != nil {
				return nil, apiErr
			}
		}
		observed.observeResponse(&responsesResp)
		if err := tools.complete(&responsesResp, false); err != nil {
			return nil, toolcompat.ResponseError(err)
		}
	}
	if info.CapabilityProtocol != "" && !validCapabilityResponsesReply(&responsesResp, false) {
		info.CapabilityProtocol = ""
	}
	if oaiError := responsesResp.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}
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
	for scanner.Scan() {
		line := scanner.Text()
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
		if tools != nil {
			observed.observe(&streamResp)
			completed, other, failed := responsesStreamTerminal(&streamResp, data)
			if failed {
				tools.embeddedError(data)
				return nil, responsesStreamUpstreamError(data)
			}
			frames, err := tools.events(responseToolEvent{event: streamResp, data: data}, completed, other, false)
			if err != nil {
				return nil, toolcompat.ResponseError(err)
			}
			for i := range frames {
				accumulator.ProcessEvent(&frames[i].event)
			}
		} else {
			accumulator.ProcessEvent(&streamResp)
		}
		switch streamResp.Type {
		case "response.completed", "response.done", "response.incomplete":
			finalResponse = streamResp.Response
			if streamResp.Type == "response.incomplete" {
				if finalResponse == nil {
					finalResponse = &dto.OpenAIResponsesResponse{}
				}
				if len(finalResponse.Status) == 0 {
					finalResponse.Status = []byte(`"incomplete"`)
				}
			}
		case "response.failed", "response.error":
			if streamResp.Response != nil {
				if oaiErr := streamResp.Response.GetOpenAIError(); oaiErr != nil && oaiErr.Type != "" {
					streamErr = types.WithOpenAIError(*oaiErr, http.StatusInternalServerError)
					break
				}
			}
			streamErr = types.NewOpenAIError(fmt.Errorf("responses stream error: %s", streamResp.Type), types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
		if streamErr != nil || finalResponse != nil {
			break
		}
	}
	// A synthesized response after EOF is valid for compatibility only.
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
	if finalResponse == nil && tools != nil && (len(tools.held) > 0 || tools.policy.Required) {
		return nil, toolcompat.ResponseError(errToolResponseInvalid)
	}
	if finalResponse == nil {
		finalResponse = &dto.OpenAIResponsesResponse{
			ID:        helper.GetResponseID(c),
			CreatedAt: dto.IntValue(time.Now().Unix()),
			Model:     info.PublicResponseModelName(info.UpstreamModelName),
			Status:    []byte(`"completed"`),
		}
	}
	finalResponse.Model = info.PublicResponseModelName(finalResponse.Model)
	accumulator.SupplementResponseOutput(finalResponse)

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
				streamErr = toolcompat.ResponseError(err)
			}
			info.MarkUpstreamFailureStatus(streamErr.StatusCode)
			sr.Stop(streamErr)
			return
		}
		completed, otherTerminal, failed := responsesStreamTerminal(&streamResp, data)
		if info.CapabilityProtocol != "" {
			evidence.observe(&streamResp, completed)
		}
		if c.Request.Context().Err() != nil && !completed && !otherTerminal && !failed {
			info.MarkDownstreamCancelled()
			return
		}
		accumulator.observe(&streamResp)
		if failed {
			if tools != nil {
				tools.embeddedError(data)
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
				streamErr = toolcompat.ResponseError(err)
				info.MarkUpstreamFailureStatus(streamErr.StatusCode)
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
		for i := range frames {
			streamResp := frames[i].event
			if streamResp.Response != nil {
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
		if c.Request.Context().Err() != nil {
			info.MarkDownstreamCancelled()
		}
	})

	if info.CapabilityProtocol != "" && !evidence.complete {
		info.CapabilityProtocol = ""
	}
	observeResponsesStreamEnd(c, info)
	if tools != nil && info.StreamStatus != nil && errors.Is(info.StreamStatus.EndError, toolcompat.ErrResponseTooLarge) {
		return nil, toolcompat.ResponseError(toolcompat.ErrResponseTooLarge)
	}
	if tools != nil && !info.StreamOutcome().UpstreamCompleted && !info.StreamOutcome().OtherUpstreamTerminal && !info.StreamOutcome().UpstreamFailed && c.Request.Context().Err() == nil && (tools.policy.Required || len(tools.held) > 0) {
		info.MarkUpstreamFailureStatus(http.StatusBadGateway)
		return nil, toolcompat.ResponseError(errToolResponseInvalid)
	}
	if info.StreamOutcome().UpstreamFailed {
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
