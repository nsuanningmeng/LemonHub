package openai

import (
	"bytes"
	"errors"
	"fmt"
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

	"github.com/gin-gonic/gin"
)

// Capability evidence is stricter than relay success. Reasoning, refusals
// and usage alone do not demonstrate a usable generation.
func capabilityResponsesOutput(item *dto.ResponsesOutput) bool {
	if item == nil || (item.Status != "" && item.Status != "completed") {
		return false
	}
	if item.Type == dto.BuildInCallFunctionCall {
		return strings.TrimSpace(item.Name) != "" && hasNonEmptyJSONValue(item.Arguments)
	}
	if item.Type != "message" || (item.Role != "" && item.Role != "assistant") {
		return false
	}
	for i := range item.Content {
		part := &item.Content[i]
		if (part.Type == "output_text" || part.Type == "text") && part.Refusal == "" && relaycommon.HasAnswerText(part.Text) {
			return true
		}
	}
	return false
}

func validCapabilityResponsesReply(response *dto.OpenAIResponsesResponse, priorOutput bool) bool {
	if response == nil || response.Error != nil || response.IncompleteDetails != nil ||
		(len(response.Status) != 0 && !bytes.Equal(response.Status, []byte(`"completed"`))) {
		return false
	}
	// Some providers send only metadata and usage in the terminal event.
	if priorOutput {
		return true
	}
	for i := range response.Output {
		if capabilityResponsesOutput(&response.Output[i]) {
			return true
		}
	}
	return false
}

type responsesCapabilityEvidence struct {
	output, complete bool
}

func (e *responsesCapabilityEvidence) observe(event *dto.ResponsesStreamResponse, completed bool) {
	if completed {
		e.complete = validCapabilityResponsesReply(event.Response, e.output)
		return
	}
	if e.output {
		return
	}
	switch event.Type {
	case "response.output_text.delta":
		e.output = relaycommon.HasAnswerText(event.Delta)
	case "response.output_text.done":
		e.output = event.Text != nil && relaycommon.HasAnswerText(*event.Text)
	case dto.ResponsesOutputTypeItemDone:
		e.output = capabilityResponsesOutput(event.Item)
	}
}

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	tools := newResponseTools(info, resp, false)
	responseBody, err := io.ReadAll(resp.Body)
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
	var data string
	if tools != nil {
		data = string(responseBody)
		if err := tools.validate(data, false); err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		if tools != nil {
			return nil, toolcompat.ResponseError(errToolResponseInvalid)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if info.CapabilityProtocol != "" && !validCapabilityResponsesReply(&responsesResponse, false) {
		info.CapabilityProtocol = ""
	}
	var responseStatus string
	_ = common.Unmarshal(responsesResponse.Status, &responseStatus)
	if strings.EqualFold(strings.TrimSpace(responseStatus), "failed") {
		common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
	}
	if embedded := ClassifyOpenAIEmbeddedError(responsesResponse.Error); embedded != nil {
		if tools != nil && tools.policy.EmbeddedError(responseBody) {
			info.MarkResponseFailure("invalid_tool", nil)
		}
		return nil, embedded
	}
	// Account for the actual upstream text even when it becomes a call.
	accumulator := responsesUsageAccumulator{info: info}
	accumulator.observeResponse(&responsesResponse)
	if tools != nil {
		data, err = tools.dropTruncatedCalls(&responsesResponse, data, "")
		if err == nil {
			err = tools.complete(&responsesResponse, false)
		}
		if err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
		data, err = tools.publicData(data, "")
		if err == nil && len(tools.calls) > 0 {
			data, err = tools.replaceOutput(data, "")
		}
		if err != nil {
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
		responseBody = common.StringToByteSlice(data)
	}
	if apiErr := checkResponsesAnswer(info, &responsesResponse, false); apiErr != nil {
		return nil, apiErr
	}
	responsesResponse.Model = info.PublicResponseModelName(responsesResponse.Model)
	responseBody, err = info.RewriteModelForPublicResponse(responseBody, "model")
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	info.ObserveResponsesHostedWebTools(responseBody)
	// Count actual tool invocations from Output (not tool declarations).
	for _, output := range responsesResponse.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall:
			if info.WebSearchBillingKey == "" && info.WebFetchBillingKey == "" {
				info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
			}
		case dto.BuildInCallFileSearchCall:
			info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
		case dto.BuildInCallFunctionCall:
			info.CountBillableToolCall(dto.BuildInCallFunctionCall, output.Name)
		}
	}

	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	if !relaycommon.IsNonBillableResponsesStatus(responsesResponse.Status) {
		for i := range responsesResponse.Output {
			idx := i
			imageCounter.Observe(&responsesResponse.Output[i], &idx)
		}
	}
	imageCounter.Commit(info)

	return accumulator.finish(), nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := responsesUsageAccumulator{info: info}
	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	var evidence responsesCapabilityEvidence
	var quality answerQuality
	var failureReason string
	imageCommitted := false
	forwardedSemantic := false
	sourceTerminal := false
	responseID := helper.GetResponseID(c)
	responseModel := info.PublicResponseModelName(info.UpstreamModelName)
	var responseCreated int64
	tools := newResponseTools(info, resp, true)
	var compatErr *types.NewAPIError

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		failCompatibility := func(err error) {
			failureReason = "invalid_tool"
			compatErr = toolcompat.ResponseError(err)
			info.MarkUpstreamFailureStatus(compatErr.StatusCode)
			common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
			sr.Stop(compatErr)
		}
		var streamResponse dto.ResponsesStreamResponse
		if err := tools.decodeEvent(data, &streamResponse); err != nil {
			if tools != nil {
				failCompatibility(err)
				return
			}
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
			sr.Error(fmt.Errorf("invalid upstream Responses stream event"))
			sr.Stop(nil)
			return
		}
		completed, otherTerminal, failed := responsesStreamTerminal(&streamResponse, data, sr.ErrorEvent)
		if info.CapabilityProtocol != "" {
			evidence.observe(&streamResponse, completed)
		}
		if streamResponse.Response != nil {
			if streamResponse.Response.ID != "" {
				responseID = streamResponse.Response.ID
			}
			if streamResponse.Response.Model != "" {
				responseModel = info.PublicResponseModelName(streamResponse.Response.Model)
			}
			if streamResponse.Response.CreatedAt != 0 {
				responseCreated = int64(streamResponse.Response.CreatedAt)
			}
		}
		if c.Request.Context().Err() != nil && !completed && !otherTerminal && !failed {
			info.MarkDownstreamCancelled()
			return
		}
		accumulator.observe(&streamResponse)
		frames := []responseToolEvent{{event: streamResponse, data: data}}
		if tools != nil {
			if failed {
				tools.embeddedError(data, sr.ErrorEvent)
			}
			var err error
			frames, err = tools.events(frames[0], completed, otherTerminal, failed)
			if err != nil {
				failCompatibility(err)
				return
			}
		}
		if !failed {
			// Inspect only frames actually released by the compatibility filter.
			// Buffered, undecided text is not a delivered partial answer.
			next := quality
			if completed && tools != nil && len(tools.native) > 0 {
				// A completed event may omit output after all call deltas were sent.
				next.tool, next.finished = true, true
			}
			for i := range frames {
				event := &frames[i].event
				next.observeEvent(event)
				if undeclaredResponseCall(info, event) {
					failCompatibility(toolcompat.ErrToolChoiceViolation)
					return
				}
			}
			if completed || otherTerminal {
				if reason := next.failure(); reason != "" {
					failureReason = reason
					sr.Stop(nil)
					return
				}
			}
		}
		if completed || otherTerminal || failed {
			sourceTerminal = true
		}
		if failed {
			failureReason = "stream_error"
			apiErr := responsesStreamUpstreamError(data)
			info.MarkUpstreamFailureStatus(apiErr.StatusCode)
			common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
			sr.Stop(nil)
			imageCounter.Reset()
			imageCounter.Commit(info)
			imageCommitted = true
			terminal := &frames[len(frames)-1]
			kind := terminal.event.Type
			if kind != "error" && kind != "response.error" && kind != "response.failed" || undeclaredResponseCall(info, &terminal.event) {
				// Do not expose a contradictory success terminal or content
				// carried by an error envelope as valid client output.
				failure := relayconvert.BuildResponsesStreamFailure(responseID, responseModel, responseCreated)
				wire, _ := common.Marshal(failure.Payload)
				terminal.event = dto.ResponsesStreamResponse{Type: failure.Type}
				terminal.data = string(wire)
			}
			if overrideText, ok := service.ErrorOverrideForChannelError(info.ChannelSetting, terminal.data); ok {
				logger.LogError(c, "responses stream error event (masked for user): "+common.LocalLogPreview(terminal.data))
				terminal.data = maskResponsesErrorEvent(terminal.data, overrideText)
			}
		} else if completed {
			info.MarkUpstreamCompleted()
		} else if otherTerminal {
			info.MarkOtherUpstreamTerminal()
			sr.Stop(nil)
		}
		for i, frame := range frames {
			streamResponse := frame.event
			publicData, err := info.RewriteModelForPublicResponse(common.StringToByteSlice(frame.data), "model", "response.model")
			if err != nil {
				info.MarkUpstreamFailureStatus(http.StatusBadGateway)
				sr.Error(err)
				sr.Stop(nil)
				return
			}
			if tools != nil && failed && i == len(frames)-1 {
				// A failed snapshot may have had unsafe calls removed. Bill
				// completed hosted tools using the original output indexes.
				info.ObserveResponsesHostedWebTools(common.StringToByteSlice(data))
			} else {
				info.ObserveResponsesHostedWebTools(publicData)
			}
			switch streamResponse.Type {
			case "response.completed", "response.done":
				if streamResponse.Response != nil {
					if !imageCommitted {
						if relaycommon.IsNonBillableResponsesStatus(streamResponse.Response.Status) {
							imageCounter.Reset()
							imageCounter.Commit(info)
							imageCommitted = true
						} else {
							for i := range streamResponse.Response.Output {
								idx := i
								imageCounter.Observe(&streamResponse.Response.Output[i], &idx)
							}
							imageCounter.Commit(info)
							imageCommitted = true
						}
					}
				} else if !imageCommitted {
					imageCounter.Commit(info)
					imageCommitted = true
				}
			case "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
				if !imageCommitted {
					imageCounter.Reset()
					imageCounter.Commit(info)
					imageCommitted = true
				}
			case dto.ResponsesOutputTypeItemDone:
				if streamResponse.Item != nil {
					switch streamResponse.Item.Type {
					case dto.BuildInCallWebSearchCall:
						if info.WebSearchBillingKey == "" && info.WebFetchBillingKey == "" {
							info.CountBillableToolCall(dto.BuildInCallWebSearchCall, "")
						}
					case dto.BuildInCallFileSearchCall:
						info.CountBillableToolCall(dto.BuildInCallFileSearchCall, "")
					case dto.BuildInCallFunctionCall:
						info.CountBillableToolCall(dto.BuildInCallFunctionCall, streamResponse.Item.Name)
					case dto.ResponsesOutputTypeImageGenerationCall:
						if !imageCommitted {
							imageCounter.Observe(streamResponse.Item, streamResponse.OutputIndex)
						}
					}
				}
			}
			if err := helper.ResponseChunkData(c, streamResponse, string(publicData)); err != nil {
				sr.Stop(nil)
				if c.Request.Context().Err() != nil {
					info.MarkDownstreamCancelled()
				}
				return
			} else {
				quality.observeEvent(&streamResponse)
				if failed && i == len(frames)-1 {
					// A compatibility filter can strip an invalid call from the
					// snapshot alongside a separately completed hosted search.
					if info.ResponsesUsageInfo != nil {
						for _, key := range []string{info.WebSearchBillingKey, info.WebFetchBillingKey} {
							if search := info.BuiltInTools[key]; key != "" && search != nil && search.CallCount > 0 {
								quality.visible = true
							}
						}
					}
					c.Set("relay_stream_error_emitted", true)
				}
				if completed && i == len(frames)-1 {
					sr.Done()
				}
				if strings.HasPrefix(streamResponse.Type, "response.") {
					forwardedSemantic = true
				}
				if c.Request.Context().Err() != nil {
					info.MarkDownstreamCancelled()
				}
			}
		}
	})
	if tools != nil && info.StreamStatus != nil && errors.Is(info.StreamStatus.EndError, toolcompat.ErrResponseTooLarge) {
		compatErr = toolcompat.ResponseError(toolcompat.ErrResponseTooLarge)
		info.MarkUpstreamFailureStatus(compatErr.StatusCode)
	}
	if tools != nil && compatErr == nil && failureReason == "" && !sourceTerminal && c.Request.Context().Err() == nil && (len(tools.held) > 0 || tools.policy.Required) {
		compatErr = toolcompat.ResponseError(errToolResponseInvalid)
		info.MarkUpstreamFailureStatus(compatErr.StatusCode)
	}
	if compatErr != nil {
		failureReason = "invalid_tool"
	}
	if compatErr != nil && !forwardedSemantic {
		info.MarkResponseFailure(failureReason, nil)
		return nil, compatErr
	}
	if info.CapabilityProtocol != "" && (!evidence.complete || failureReason != "") {
		info.CapabilityProtocol = ""
	}
	if !sourceTerminal || (info.StreamStatus != nil && info.StreamStatus.EndReason != relaycommon.StreamEndReasonEOF && info.StreamStatus.EndReason != relaycommon.StreamEndReasonDone && info.StreamStatus.EndReason != relaycommon.StreamEndReasonScannerErr) {
		observeResponsesStreamEnd(c, info)
	}
	if c.Request.Context().Err() != nil {
		outcome := info.StreamOutcome()
		if !outcome.UpstreamFailed && !outcome.UpstreamCompleted && !outcome.OtherUpstreamTerminal && !imageCommitted && imageCounter.Count() > 0 {
			imageCounter.Commit(info)
			imageCommitted = true
			accumulator.generated = true
		}
	}
	if usage, cancelled := responsesCancellationUsage(c, &accumulator); cancelled {
		return usage, nil
	}
	if forwardedSemantic && !sourceTerminal && c.Request.Context().Err() == nil && !c.GetBool("relay_stream_write_failed") {
		info.MarkUpstreamFailure()
		if info.StreamOutcome().UpstreamFailureStatus == 0 {
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
		}
		common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
		event := relayconvert.BuildResponsesStreamFailure(responseID, responseModel, responseCreated)
		data, err := common.Marshal(event.Payload)
		if err == nil && helper.ResponseChunkData(c, event.Payload, string(data)) == nil {
			c.Set("relay_stream_error_emitted", true)
		}
	}
	if !c.GetBool("relay_stream_write_failed") && (failureReason != "" || !sourceTerminal || info.StreamOutcome().UpstreamFailed) {
		if failureReason == "" {
			failureReason = "abnormal_end"
		}
		var partial *dto.Usage
		if quality.visible || quality.tool && quality.finished {
			partial = accumulator.finish()
		}
		failure := info.MarkResponseFailure(failureReason, partial)
		if partial == nil {
			return nil, failure
		}
		// Native Responses already sent a single failure event. Preserve its
		// partial settlement via the existing successful-handler path.
		return partial, nil
	}
	return accumulator.finish(), nil
}

// maskResponsesErrorEvent replaces the upstream error text inside a Responses
// stream error event (`error` / `response.failed` / `response.error`) with the
// configured fixed message while preserving the event shape. Upstream error
// codes are neutralized too — they can identify the upstream just like the
// message text.
func maskResponsesErrorEvent(data string, overrideText string) string {
	var event map[string]any
	if err := common.UnmarshalJsonStr(data, &event); err != nil {
		return data
	}
	maskErrorFields := func(m map[string]any) {
		if _, ok := m["message"]; ok {
			m["message"] = overrideText
		}
		if _, ok := m["code"]; ok {
			m["code"] = "upstream_error"
		}
		if _, ok := m["param"]; ok {
			m["param"] = ""
		}
	}
	maskErrorFields(event)
	if resp, ok := event["response"].(map[string]any); ok {
		if errObj, ok := resp["error"].(map[string]any); ok {
			maskErrorFields(errObj)
		}
	}
	masked, err := common.Marshal(event)
	if err != nil {
		return data
	}
	return string(masked)
}

// Explicit status wins over an inconsistent event name. Missing status is
// accepted for compatible providers, but transport DONE/EOF is not completion.
func responsesStreamTerminal(event *dto.ResponsesStreamResponse, data string, errorEvent bool) (completed, otherTerminal, failed bool) {
	if errorEvent {
		return false, false, true
	}
	var envelope struct {
		Error any `json:"error"`
	}
	if common.UnmarshalJsonStr(data, &envelope) == nil && ClassifyOpenAIEmbeddedError(envelope.Error) != nil {
		return false, false, true
	}
	if event.Response != nil && ClassifyOpenAIEmbeddedError(event.Response.Error) != nil {
		return false, false, true
	}
	status := ""
	if event.Response != nil {
		_ = common.Unmarshal(event.Response.Status, &status)
	}
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "failed" || event.Type == "response.failed" || event.Type == "response.error" || event.Type == "error" {
		return false, false, true
	}
	if status == "incomplete" || status == "cancelled" || status == "canceled" {
		return false, true, false
	}
	switch event.Type {
	case "response.completed", "response.done":
		return status == "" || status == "completed", false, status != "" && status != "completed"
	case "response.incomplete", "response.cancelled", "response.canceled":
		return false, true, false
	}
	return false, false, false
}
func responsesStreamUpstreamError(data string) *types.NewAPIError {
	var envelope map[string]any
	if common.UnmarshalJsonStr(data, &envelope) == nil {
		if err := ClassifyOpenAIEmbeddedError(envelope["error"]); err != nil {
			return err
		}
		if response, ok := envelope["response"].(map[string]any); ok {
			if err := ClassifyOpenAIEmbeddedError(response["error"]); err != nil {
				return err
			}
		}
		if envelope["type"] == "error" {
			if err := ClassifyOpenAIEmbeddedError(map[string]any{"code": envelope["code"], "message": envelope["message"]}); err != nil {
				return err
			}
		}
	}
	return responsesStreamEndError()
}
