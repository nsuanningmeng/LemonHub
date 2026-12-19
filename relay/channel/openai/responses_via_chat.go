package openai

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func OaiChatToResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	tools := newChatTools(info, resp, false)
	body, readErr := readOpenAIGeneration(c, info, resp)
	if readErr != nil {
		return nil, readErr
	}

	if tools != nil {
		if err := tools.frame(string(body), "message", false); err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
	}
	var chatResp dto.OpenAITextResponse
	if err := common.Unmarshal(body, &chatResp); err != nil {
		if tools != nil {
			return nil, info.MarkResponseFailure("invalid_tool", nil)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if embedded := generationError(info, chatResp.Error, body); embedded != nil {
		return nil, embedded
	}
	if _, err := tools.response(&chatResp, body); err != nil {
		info.MarkResponseFailure("invalid_tool", nil)
		return nil, toolcompat.ResponseError(err)
	}
	if apiErr := checkChatAnswer(info, &chatResp, body); apiErr != nil {
		return nil, apiErr
	}
	chatResp.Model = info.PublicResponseModelName(chatResp.Model)

	if responseID := helper.GetResponseID(c); responseID != "" {
		chatResp.Id = responseID
	}
	convertResult, err := relayconvert.ConvertResponse(c, info, types.RelayFormatOpenAIResponses, &chatResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	responsesResp, ok := convertResult.Value.(*dto.OpenAIResponsesResponse)
	if !ok {
		return nil, types.NewOpenAIError(fmt.Errorf("expected OpenAI responses response, got %T", convertResult.Value), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	usage := convertResult.Usage
	var envelope chatResponseEnvelope
	hasTokenUsage := common.Unmarshal(body, &envelope) == nil && envelope.hasTokenUsage()
	if !hasTokenUsage && (usage == nil || usage.TotalTokens == 0) {
		text := service.ExtractOutputTextFromResponses(responsesResp)
		if tools != nil && tools.sourceText != "" {
			text = tools.sourceText
		} else if len(chatResp.Choices) != 0 && len(chatResp.Choices[0].Message.ToolCalls) > 0 {
			text = chatCompletionText(&chatResp.Choices[0].Message)
		}
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		responsesResp.Usage = relayconvert.UsageFromChatUsage(usage)
	}

	responseBody, err := common.Marshal(responsesResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}

	tools.countEmulatedCalls(info)
	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiChatToResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	responseID := helper.GetResponseID(c)
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, relayconvert.ResponseStreamOptions{
		ID:    responseID,
		Model: info.PublicResponseModelName(info.UpstreamModelName),
	})
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	var streamErr *types.NewAPIError
	forwardedSemantic := false
	var progress chatProgress
	observedGeneration := false
	usageObserved := false
	var toolTranscript strings.Builder
	writeFailed := false
	var quality answerQuality
	var pending chatCallBuffer
	var failureReason string

	sendEvent := func(event relayconvert.ChatToResponsesStreamEvent) bool {
		data, err := common.Marshal(event.Payload)
		if err != nil {
			streamErr = types.NewOpenAIError(fmt.Errorf("invalid converted Responses event"), types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := helper.ResponseChunkData(c, event.Payload, string(data)); err != nil {
			writeFailed = true
			if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
				info.MarkDownstreamCancelled()
			} else {
				info.MarkUpstreamFailure()
				if info.StreamOutcome().UpstreamFailureStatus == 0 {
					info.MarkUpstreamFailureStatus(http.StatusBadGateway)
				}
			}
			return false
		}
		forwardedSemantic = true
		return true
	}

	tools := newChatTools(info, resp, true)
	mayCallTools := tools != nil || !noFunctionTools(info)
	sendChunk := func(chunk *dto.ChatCompletionsStreamResponse) bool {
		chunk.Model = info.PublicResponseModelName(chunk.Model)
		results, err := relayconvert.ConvertStreamResponseChunk(c, info, state, chunk)
		if err != nil {
			streamErr = types.NewOpenAIError(fmt.Errorf("invalid upstream chat stream event"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
			return false
		}
		for _, result := range results {
			event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
			if !ok {
				streamErr = types.NewOpenAIError(fmt.Errorf("invalid converted Responses event"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
				info.MarkUpstreamFailureStatus(http.StatusBadGateway)
				return false
			}
			if !sendEvent(event) {
				return false
			}
		}
		return true
	}
	helper.StreamScannerHandlerWithFirstResponse(c, resp, info, tools.hasStreamOutput, func(data string, sr *helper.StreamResult) {
		fail := func(err error) {
			failureReason = "invalid_tool"
			streamErr = toolcompat.ResponseErrorWithCode(err, types.ErrorCodeBadResponse)
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
			sr.Stop(streamErr)
		}
		if err := tools.frame(data, "delta", sr.ErrorEvent); err != nil {
			fail(err)
			return
		}
		var envelope chatResponseEnvelope
		if err := common.UnmarshalJsonStr(data, &envelope); err == nil {
			if apiErr := envelope.streamError(sr.ErrorEvent); apiErr != nil {
				if tools.embeddedError(apiErr.StatusCode, common.StringToByteSlice(data), sr.ErrorEvent) {
					failureReason = "invalid_tool"
				}
				streamErr = apiErr
				info.MarkUpstreamFailureStatus(apiErr.StatusCode)
				sr.Stop(apiErr)
				return
			}
		}
		if streamErr != nil || writeFailed {
			sr.Stop(streamErr)
			return
		}
		var chunk dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &chunk); err != nil {
			if tools != nil {
				fail(errToolResponseInvalid)
				return
			}
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
			sr.Error(fmt.Errorf("invalid upstream chat stream event"))
			sr.Stop(nil)
			return
		}
		if err := tools.observe(&chunk); err != nil {
			fail(err)
			return
		}
		if !progress.observe(&chunk) {
			failureReason = "abnormal_end"
			streamErr = info.MarkResponseFailure(failureReason, nil)
			sr.Stop(streamErr)
			return
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.GetContentString() != "" || choice.Delta.GetReasoningContent() != "" || len(choice.Delta.ToolCalls) != 0 {
				observedGeneration = true
			}
		}
		if chunk.Usage != nil && envelope.hasTokenUsage() {
			usageObserved = true
			state.SetUsage(chunk.Usage)
			toolTranscript.Reset()
		}
		// Responses retains only assistant text for estimation. Record
		// original Chat deltas before repair, never the synthesized calls.
		if mayCallTools && !usageObserved {
			// Without a policy, observe does not enforce the transcript
			// limit. Fall back to the converter's text on oversized turns.
			if tools == nil && len(data) > maxChatToolBytes-toolTranscript.Len() {
				mayCallTools = false
				toolTranscript.Reset()
			} else if err := ProcessStreamResponse(chunk, &toolTranscript, nil); err != nil {
				fail(err)
				return
			}
		}
		if c.Request.Context().Err() != nil {
			info.MarkDownstreamCancelled()
			return
		}
		if _, err := tools.chunk(&chunk, data); err != nil {
			fail(err)
			return
		}
		// A buffered fragment has no Responses event yet. In particular
		// don't commit response.created for an unsatisfied required call.
		if tools != nil && !forwardedSemantic && len(chunk.Choices) == 1 {
			choice := chunk.Choices[0]
			if tools.choices[choice.Index].text.Len() > 0 && choice.Delta.GetReasoningContent() == "" && len(choice.Delta.ToolCalls) == 0 {
				return
			}
		}
		if held, err := pending.hold(&chunk, data, false, info); err != nil {
			fail(err)
			return
		} else if held {
			return
		}
		next := quality
		next.observeChat(&chunk, data, info)
		if next.tool && noFunctionTools(info) {
			fail(toolcompat.ErrToolChoiceViolation)
			return
		}
		if next.failed {
			failureReason = "stream_error"
			streamErr = info.MarkResponseFailure(failureReason, nil)
			sr.Stop(streamErr)
			return
		}
		if !sendChunk(&chunk) {
			sr.Stop(streamErr)
			return
		}
		quality = next
	})
	if tools != nil && tools.body.Overflowed() {
		failureReason = "invalid_tool"
		streamErr = toolcompat.ResponseErrorWithCode(errToolResponseTooLarge, types.ErrorCodeBadResponse)
		info.MarkUpstreamFailureStatus(http.StatusBadGateway)
	}
	validChatTerminal := progress.complete() || (info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone)
	// A completed Chat choice/[DONE] can precede a harmless transport reset.
	// Callback failures and actual timeout/panic/ping failures still win.
	if !validChatTerminal || (info.StreamStatus != nil && info.StreamStatus.EndReason != relaycommon.StreamEndReasonEOF && info.StreamStatus.EndReason != relaycommon.StreamEndReasonDone && info.StreamStatus.EndReason != relaycommon.StreamEndReasonScannerErr) {
		observeResponsesStreamEnd(c, info)
	}
	if validChatTerminal && streamErr == nil && !info.StreamOutcome().UpstreamFailed {
		if tail, err := tools.tail(true); err != nil {
			failureReason = "invalid_tool"
			streamErr = toolcompat.ResponseErrorWithCode(err, types.ErrorCodeBadResponse)
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
		} else if err := pending.stripTruncatedCalls(tools); err != nil {
			failureReason = "invalid_tool"
			streamErr = info.MarkResponseFailure(failureReason, nil)
		} else {
			for i := range pending.frames {
				frame := &pending.frames[i]
				if !sendChunk(&frame.chunk) {
					break
				}
				quality.observeChat(&frame.chunk, frame.raw, info)
			}
			if tail != nil && streamErr == nil && !writeFailed && sendChunk(tail) {
				quality.observeChat(tail, "", info)
			}
		}
	}

	usage := state.Usage()
	if !usageObserved || usage == nil {
		text := state.UsageText()
		// Estimate only the delivered text when a held call was discarded.
		if quality.tool && toolTranscript.Len() > 0 && validChatTerminal && streamErr == nil && !writeFailed && !info.StreamOutcome().UpstreamFailed {
			text = toolTranscript.String()
		}
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		state.SetUsage(usage)
	}
	if c.Request.Context().Err() != nil && !info.StreamOutcome().UpstreamFailed && streamErr == nil {
		info.MarkDownstreamCancelled()
		if info.IsPureDownstreamCancellation() && !observedGeneration && !usageObserved {
			info.MarkCancelledWithoutBillableOutput()
		}
		return usage, nil
	}
	if writeFailed {
		return usage, streamErr
	}

	// Abort only once. Keep the historical observed-usage path for a
	// delivered partial answer. Empty output must enter the refund path.
	if streamErr == nil && !info.StreamOutcome().UpstreamFailed && validChatTerminal {
		failureReason = quality.failure()
		if failureReason != "" {
			streamErr = info.MarkResponseFailure(failureReason, nil)
		}
	}
	interrupted := streamErr != nil || info.StreamOutcome().UpstreamFailed || !validChatTerminal
	if interrupted {
		info.MarkUpstreamFailure()
		if info.StreamOutcome().UpstreamFailureStatus == 0 {
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
		}
		common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
		if forwardedSemantic && c.Request.Context().Err() == nil && !c.GetBool("relay_stream_write_failed") {
			results, err := relayconvert.AbortStreamResponse(state)
			if err == nil {
				for _, result := range results {
					if event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent); ok && sendEvent(event) {
						c.Set("relay_stream_error_emitted", true)
					}
				}
			}
		}
		if failureReason == "" {
			failureReason = "abnormal_end"
			if streamErr != nil {
				failureReason = "stream_error"
			}
		}
		if streamErr != nil && !forwardedSemantic && failureReason == "stream_error" {
			return nil, streamErr
		}
		failure := info.MarkResponseFailure(failureReason, quality.partial(usage))
		if streamErr != nil {
			return nil, streamErr
		}
		if quality.partial(usage) == nil {
			return nil, failure
		}
		return usage, nil
	}

	info.MarkUpstreamCompleted()
	finalResults, err := relayconvert.FinalizeStreamResponse(c, info, state)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	for _, result := range finalResults {
		event, ok := result.Value.(relayconvert.ChatToResponsesStreamEvent)
		if !ok {
			return nil, types.NewOpenAIError(fmt.Errorf("invalid converted Responses event"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
		if !sendEvent(event) {
			return usage, streamErr
		}
	}
	tools.countEmulatedCalls(info)
	return usage, nil
}
