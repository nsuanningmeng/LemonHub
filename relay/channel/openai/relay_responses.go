package openai

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Keep the existing invalid-call text and retry policy. Only the admin
// diagnostic distinguishes malformed arguments from a lifecycle fault.
var errResponseToolArguments = fmt.Errorf("%w", toolcompat.ErrInvalidCall)

// Classify the original error before it becomes a shared 502 or synthetic
// response.failed event. Never use provider text or tool names as labels.
func responseValidationSource(err error, fallback string) string {
	switch {
	case errors.Is(err, toolcompat.ErrResponseTooLarge):
		return "tool_limit"
	case errors.Is(err, toolcompat.ErrToolChoiceViolation), errors.Is(err, toolcompat.ErrRequiredCall):
		return "tool_choice"
	case errors.Is(err, errResponseToolArguments):
		return "tool_arguments"
	default:
		return fallback
	}
}

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	tools := newResponseTools(info, resp, false)
	responseBody, readErr := readOpenAIGeneration(c, info, resp)
	if readErr != nil {
		switch info.StreamOutcome().ResponseFailure {
		case "invalid_tool":
			// The bounded reader rejects overflows before decoding any tools.
			c.Set(service.ResponseFailureSourceKey, "tool_limit")
		case "abnormal_end":
			c.Set(service.ResponseFailureSourceKey, "upstream_disconnect")
		}
		return nil, readErr
	}
	var data string
	if tools != nil {
		data = string(responseBody)
		defer func() {
			if source := c.GetString(service.ResponseFailureSourceKey); source != "" && source != "empty_response" {
				tools.diagnoseToolFailure(c, source, data, false)
			}
		}()
		if err := tools.validate(data, false); err != nil {
			c.Set(service.ResponseFailureSourceKey, responseValidationSource(err, "response_parse"))
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
	}
	err := common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		if tools != nil {
			c.Set(service.ResponseFailureSourceKey, "response_parse")
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(errToolResponseInvalid)
		}
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	var responseStatus string
	_ = common.Unmarshal(responsesResponse.Status, &responseStatus)
	if strings.EqualFold(strings.TrimSpace(responseStatus), "failed") {
		common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
	}
	if embedded := generationError(info, responsesResponse.Error, responseBody); embedded != nil {
		c.Set(service.ResponseFailureSourceKey, "upstream_error")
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
		if err == nil {
			data, err = tools.discardAbortedCalls(&responsesResponse, data, "")
		}
		if err != nil {
			c.Set(service.ResponseFailureSourceKey, responseValidationSource(err, "tool_lifecycle"))
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
		data, err = tools.publicData(data, "")
		if err == nil && len(tools.calls) > 0 {
			data, err = tools.replaceOutput(data, "")
		}
		if err != nil {
			c.Set(service.ResponseFailureSourceKey, responseValidationSource(err, "response_parse"))
			info.MarkResponseFailure("invalid_tool", nil)
			return nil, toolcompat.ResponseError(err)
		}
		responseBody = common.StringToByteSlice(data)
		if tools.abortedBatch && accumulator.usage == nil {
			accumulator = responsesUsageAccumulator{info: info}
			accumulator.observeResponse(&responsesResponse)
		}
	}
	if apiErr := checkResponsesAnswer(info, &responsesResponse, false); apiErr != nil {
		switch info.StreamOutcome().ResponseFailure {
		case "invalid_tool":
			c.Set(service.ResponseFailureSourceKey, "tool_choice")
		case "stream_error":
			c.Set(service.ResponseFailureSourceKey, "upstream_error")
		case "empty", "reasoning_only":
			c.Set(service.ResponseFailureSourceKey, "empty_response")
		}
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
	for i, output := range responsesResponse.Output {
		switch output.Type {
		case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall:
			info.ObserveResponsesSearchResult(&output, &i)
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

// The server may acknowledge a request long before generating its first token.
func hasResponsesStreamOutput(data string) bool {
	event := gjson.Parse(data)
	switch event.Get("type").Str {
	case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta",
		"response.function_call_arguments.delta", "response.custom_tool_call_input.delta", "response.refusal.delta",
		"response.audio.delta", "response.audio_transcript.delta", "response.output_audio.delta":
		return event.Get("delta").Str != ""
	case "response.output_item.added", "response.output_item.done":
		item := event.Get("item")
		return strings.HasSuffix(item.Get("type").Str, "_call") || item.Get("content.0.text").Str != ""
	case "response.output_text.done", "response.reasoning_summary_text.done", "response.reasoning_text.done":
		return event.Get("text").Str != ""
	case "response.completed", "response.incomplete":
		// Some providers only include the output in the terminal snapshot.
		for _, item := range event.Get("response.output").Array() {
			if strings.HasSuffix(item.Get("type").Str, "_call") || item.Get("content.0.text").Str != "" || item.Get("summary.0.text").Str != "" {
				return true
			}
		}
	}
	return false
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	accumulator := responsesUsageAccumulator{info: info}
	delivered := responsesUsageAccumulator{info: info}
	imageCounter := &relaycommon.ImageGenerationCallCounter{}
	var quality answerQuality
	var failureReason, failureSource string
	imageCommitted := false
	forwardedSemantic := false
	sourceTerminal := false
	responseID := helper.GetResponseID(c)
	responseModel := info.PublicResponseModelName(info.UpstreamModelName)
	var responseCreated int64
	tools := newResponseTools(info, resp, true)
	codex := strings.EqualFold(c.GetHeader("X-OpenAI-Internal-Codex-Responses-Lite"), "true") ||
		strings.HasPrefix(strings.ToLower(c.GetHeader("Originator")), "codex") ||
		strings.HasPrefix(strings.ToLower(c.Request.UserAgent()), "codex")
	var compatErr *types.NewAPIError

	helper.StreamScannerHandlerWithFirstResponse(c, resp, info, hasResponsesStreamOutput, func(data string, sr *helper.StreamResult) {

		failCompatibility := func(err error, frame string) {
			failureReason = "invalid_tool"
			if failureSource == "" {
				failureSource = responseValidationSource(err, "tool_lifecycle")
			}
			if failureSource != "upstream_error" {
				tools.diagnoseToolFailure(c, failureSource, frame, true)
			}
			compatErr = toolcompat.ResponseError(err)
			info.MarkUpstreamFailureStatus(compatErr.StatusCode)
			common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
			sr.Stop(compatErr)
		}
		var streamResponse dto.ResponsesStreamResponse
		if err := tools.decodeEvent(data, &streamResponse); err != nil {
			failureSource = responseValidationSource(err, "sse_parse")
			if tools != nil {
				failCompatibility(err, data)
				return
			}
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
			sr.Error(fmt.Errorf("invalid upstream Responses stream event"))
			sr.Stop(nil)
			return
		}
		completed, otherTerminal, failed := responsesStreamTerminal(&streamResponse, data, sr.ErrorEvent)
		if failed {
			failureSource = "upstream_error"
			// A bare upstream error may follow an unfinished client call.
			// Capture its shape before the failed batch is discarded.
			tools.diagnoseUpstreamStreamError(c, data, sr.ErrorEvent)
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
		frames := []responseToolEvent{{event: streamResponse, data: data}}
		var originalOutput []dto.ResponsesOutput
		if tools != nil {
			accumulator.observe(&streamResponse, tools)
			// The filter compacts these snapshots in place. Preserve upstream
			// indexes so a hosted search still matches its earlier item.done.
			if response := streamResponse.Response; response != nil && (failed || otherTerminal || completed && response.IncompleteDetails != nil) {
				originalOutput = slices.Clone(response.Output)
			}
			if failed {
				tools.embeddedError(data, sr.ErrorEvent)
			}
			var err error
			frames, err = tools.events(frames[0], completed, otherTerminal, failed)
			if err != nil {
				failCompatibility(err, data)
				return
			}
			sr.CodexToolPending = codex && len(frames) == 0 && len(tools.native) > 0
		} else if response := streamResponse.Response; (completed || otherTerminal || failed) && response != nil && response.Usage != nil {
			// Keep authoritative usage even when the terminal output itself
			// is rejected by the undeclared-call or answer quality check.
			accumulator.observeResponse(&dto.OpenAIResponsesResponse{Usage: response.Usage})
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
					failCompatibility(toolcompat.ErrToolChoiceViolation, frames[i].data)
					return
				}
			}
			if completed || otherTerminal {
				if reason := next.failure(); reason != "" {
					failureReason = reason
					failureSource = "empty_response"
					if reason == "invalid_tool" {
						failureSource = "tool_lifecycle"
						tools.diagnoseToolFailure(c, failureSource, data, true)
					}
					sr.Stop(nil)
					return
				}
			}
		}
		// Without a compatibility buffer each validated event is ready for
		// delivery. Don't estimate a rejected call as part of earlier text.
		if tools == nil && accumulator.usage == nil && (!failed || !undeclaredResponseCall(info, &streamResponse)) {
			accumulator.observe(&streamResponse, nil)
		}
		if completed || otherTerminal || failed {
			sourceTerminal = true
		}
		// A completed upstream turn can be the first chance to send any
		// part of a native batch. Opening an item is not successful delivery.
		pendingItems := 0
		if (completed || otherTerminal) && tools != nil && (accumulator.usage == nil || !quality.visible && !quality.tool) {
			pendingItems = len(tools.native)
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
			overrideText, override := service.ErrorOverrideForChannelError(info.ChannelSetting, terminal.data)
			terminal.data = common.PublicErrorFieldsJSON(terminal.data)
			if override {
				logger.LogError(c, "responses stream error event (masked for user)")
				terminal.data = maskResponsesErrorEvent(terminal.data, overrideText)
			}
		} else if completed && pendingItems == 0 {
			info.MarkUpstreamCompleted()
		} else if otherTerminal {
			if pendingItems == 0 {
				info.MarkOtherUpstreamTerminal()
			}
			sr.Stop(nil)
		}
		// A validated native batch is released together. A client may
		// disconnect after item.done and before the terminal snapshot.
		var pendingFunctions map[string]string
		if tools != nil && len(tools.native) > 0 && (completed || otherTerminal) {
			pendingFunctions = make(map[string]string, len(tools.native))
			for _, call := range tools.native {
				if call.tool.Type == "function" {
					pendingFunctions[call.callID] = call.tool.Name
				}
			}
		}
		for i, frame := range frames {
			streamResponse := frame.event
			if i > 0 {
				// A long tool batch may take many independent downstream writes.
				helper.ExtendWriteDeadline(c)
			}
			publicData, err := info.RewriteModelForPublicResponse(common.StringToByteSlice(frame.data), "model", "response.model")
			// Strict Responses clients require a model even before the first
			// token. Fill only missing startup fields using the public name.
			if err == nil && (streamResponse.Type == "response.created" || streamResponse.Type == "response.in_progress") &&
				streamResponse.Response != nil && streamResponse.Response.Model == "" && info.OriginModelName != "" {
				publicData, err = sjson.SetBytes(publicData, "response.model", info.OriginModelName)
			}
			if err != nil {
				failureSource = "response_parse"
				info.MarkUpstreamFailureStatus(http.StatusBadGateway)
				sr.Error(err)
				sr.Stop(nil)
				return
			}
			hostedData := publicData
			// A completed hosted search can survive a later generation fault.
			// Failed snapshots must explicitly confirm each completed result.
			if i == len(frames)-1 && sourceTerminal && streamResponse.Response != nil {
				output := streamResponse.Response.Output
				if originalOutput != nil {
					output = originalOutput
					hostedData = common.StringToByteSlice(data)
				}
				for j := range output {
					item := &output[j]
					if !failed || item.Status == "completed" {
						info.ObserveResponsesSearchResult(item, &j)
					}
				}
			}
			info.ObserveResponsesHostedWebTools(hostedData)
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
					case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall:
						info.ObserveResponsesSearchResult(streamResponse.Item, streamResponse.OutputIndex)
					case dto.BuildInCallFunctionCall:
						if pendingFunctions == nil {
							info.CountBillableToolCall(dto.BuildInCallFunctionCall, streamResponse.Item.Name)
						}
					case dto.ResponsesOutputTypeImageGenerationCall:
						if !imageCommitted {
							imageCounter.Observe(streamResponse.Item, streamResponse.OutputIndex)
						}
					}
				}
			}
			if err := helper.ResponseChunkData(c, streamResponse, string(publicData)); err != nil {
				sr.Stop(nil)
				// Even after the last tool, queued text can still be withheld.
				if tools != nil && len(tools.native) > 0 {
					tools.abortedBatch = true
				}
				if c.Request.Context().Err() != nil {
					info.MarkDownstreamCancelled()
				} else if pendingItems > 0 {
					failureReason, failureSource = "abnormal_end", "downstream_write"
				}
				return
			} else {
				quality.observeEvent(&streamResponse)
				if call := frame.finalInput; call != nil {
					quality.tool, quality.finished = true, true
					if accumulator.usage == nil {
						delivered.output(call.outputIndex, call.itemID, call.callID).snapshot = cmp.Or(call.deltas.String(), call.snapshot)
						delivered.generated = true
					}
				}
				if pendingItems > 0 {
					if frame.finalInput != nil || streamResponse.Type == dto.ResponsesOutputTypeItemDone && streamResponse.Item != nil && responsesClientCall(streamResponse.Item) {
						pendingItems--
					}
					// Actual usage applies once there is usable output. With
					// estimates, count each item only as it reaches the client.
					if pendingItems == 0 || i == len(frames)-1 || accumulator.usage != nil && (quality.visible || quality.tool) {
						if completed {
							info.MarkUpstreamCompleted()
						} else {
							info.MarkOtherUpstreamTerminal()
						}
						pendingItems = 0
					}
				}
				// A later tool failure can discard an entire buffered batch.
				// Estimate a partial answer only from successfully written frames.
				if tools != nil && accumulator.usage == nil {
					if !sourceTerminal || i < len(frames)-1 {
						switch streamResponse.Type {
						case "response.function_call_arguments.delta", "response.function_call_arguments.done",
							"response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
							// Count only item.done or the final input identified above.
						default:
							delivered.observe(&streamResponse, tools)
						}
					} else if (failed || tools.abortedBatch) && streamResponse.Response != nil {
						// Filtering reindexes the terminal output. Match text
						// deltas by their original index when there is no item ID.
						for j := range originalOutput {
							if !responsesClientCall(&originalOutput[j]) {
								delivered.observeItem(&originalOutput[j], &j)
							}
						}
					}
				}
				if item := streamResponse.Item; streamResponse.Type == dto.ResponsesOutputTypeItemDone && item != nil && item.Type == dto.BuildInCallFunctionCall {
					if name, ok := pendingFunctions[item.CallId]; ok {
						info.CountBillableToolCall(item.Type, name)
						delete(pendingFunctions, item.CallId)
					}
				}
				if i == len(frames)-1 {
					for _, name := range pendingFunctions {
						info.CountBillableToolCall(dto.BuildInCallFunctionCall, name)
					}
				}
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
		failureSource = "tool_limit"
		if compatErr == nil {
			tools.diagnoseToolFailure(c, failureSource, "", true)
		}
		compatErr = toolcompat.ResponseError(toolcompat.ErrResponseTooLarge)
		info.MarkUpstreamFailureStatus(compatErr.StatusCode)
	}
	if compatErr != nil {
		failureReason = "invalid_tool"
	} else if tools != nil && failureReason == "" && !sourceTerminal && c.Request.Context().Err() == nil && (len(tools.held) > 0 || tools.policy.Required) {
		// EOF with pending calls is a transport failure. No completed
		// response was available to judge the provider's tool choice.
		failureReason = "abnormal_end"
		compatErr = responsesStreamEndError()
		info.MarkUpstreamFailureStatus(compatErr.StatusCode)
	}
	// A scanner's EOF can race an already received protocol error. Only
	// consult transport status when no event explained the failure.
	if !sourceTerminal && failureSource == "" && c.GetBool("relay_stream_write_failed") {
		failureSource = "downstream_write"
	}
	if !sourceTerminal && failureSource == "" && info.StreamStatus != nil {
		switch info.StreamStatus.EndReason {
		case relaycommon.StreamEndReasonTimeout:
			failureSource = "upstream_timeout"
		case relaycommon.StreamEndReasonPanic:
			failureSource = "stream_handler"
		case relaycommon.StreamEndReasonPingFail:
			failureSource = "downstream_write"
		default:
			failureSource = "upstream_disconnect"
		}
	}
	if tools != nil && len(tools.native) > 0 && c.Request.Context().Err() == nil && (failureSource == "upstream_timeout" || failureSource == "upstream_disconnect") {
		tools.diagnoseToolFailure(c, failureSource, "", true)
	}
	if compatErr != nil && !forwardedSemantic {
		c.Set(service.ResponseFailureSourceKey, failureSource)
		info.MarkResponseFailure(failureReason, nil)
		return nil, compatErr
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
	if failureReason == "" {
		observed := &accumulator
		if tools != nil && len(tools.native) > 0 && !info.StreamOutcome().UpstreamCompleted {
			// A disconnect while the client is waiting for validation must
			// not turn private, unexecutable input into a billable response.
			observed = &delivered
			if !quality.visible && !quality.tool {
				observed = &responsesUsageAccumulator{info: info}
			}
		}
		if usage, cancelled := responsesCancellationUsage(c, observed); cancelled {
			return usage, nil
		}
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
	// Failure to deliver an error frame cannot turn the original upstream
	// failure into a successful, chargeable response.
	if failureReason != "" || info.StreamOutcome().UpstreamFailed || !sourceTerminal && !c.GetBool("relay_stream_write_failed") {
		c.Set(service.ResponseFailureSourceKey, failureSource)
		if failureReason == "" {
			failureReason = "abnormal_end"
		}
		var partial *dto.Usage
		if quality.visible || quality.tool && quality.finished {
			if tools != nil && accumulator.usage == nil {
				partial = delivered.finish()
			} else {
				partial = accumulator.finish()
			}
		}
		failure := info.MarkResponseFailure(failureReason, partial)
		if partial == nil {
			return nil, failure
		}
		// Native Responses already sent a single failure event. Preserve its
		// partial settlement via the existing successful-handler path.
		return partial, nil
	}
	if tools != nil && tools.abortedBatch && accumulator.usage == nil {
		return delivered.finish(), nil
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
