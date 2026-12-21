package openai

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// responsesUsageAccumulator estimates only observed generation when upstream
// omits usage. Lifecycle events alone are not evidence of billable work.
// The handler owns it and settles its result once through the normal billing path.
type responsesUsageAccumulator struct {
	info      *relaycommon.RelayInfo
	usage     *dto.Usage
	generated bool
	aliases   map[string]*responsesOutputEstimate
	outputs   []*responsesOutputEstimate
}

type responsesOutputEstimate struct {
	delta    strings.Builder
	snapshot string
}

func (a *responsesUsageAccumulator) output(index *int, id, callID string) *responsesOutputEstimate {
	if a.aliases == nil {
		a.aliases = make(map[string]*responsesOutputEstimate)
	}
	// A minimal completion can carry just call_id. Keep the item and
	// index aliases for deltas, without merging all such calls into index 0.
	var refs [3]string
	if callID != "" {
		refs[0] = "call:" + callID
	}
	if id != "" {
		refs[1] = "id:" + id
	}
	if index != nil {
		refs[2] = "index:" + strconv.Itoa(*index)
	} else if id == "" && callID == "" {
		refs[2] = "index:0"
	}
	var output *responsesOutputEstimate
	for _, ref := range refs {
		if ref != "" && a.aliases[ref] != nil {
			output = a.aliases[ref]
			break
		}
	}
	if output == nil {
		output = &responsesOutputEstimate{}
		a.outputs = append(a.outputs, output)
	}
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		// A completed tool item can be the first frame linking an ID-only
		// event to index-only deltas. Its full input supersedes both estimates.
		if previous := a.aliases[ref]; callID != "" && previous != nil && previous != output {
			previous.delta.Reset()
			previous.snapshot = ""
		}
		a.aliases[ref] = output
	}
	return output
}

func (a *responsesUsageAccumulator) observeItem(item *dto.ResponsesOutput, index *int) {
	if item == nil {
		return
	}
	var text strings.Builder
	var callID string
	for _, content := range item.Content {
		text.WriteString(content.Text)
		text.WriteString(content.Refusal)
	}
	for _, summary := range item.Summary {
		text.WriteString(summary.Text)
	}
	switch item.Type {
	case dto.BuildInCallFunctionCall:
		callID = item.CallId
		text.WriteString(item.ArgumentsString())
	case "custom_tool_call":
		callID = item.CallId
		text.WriteString(dto.ResponsesArgumentsString(item.Input))
	case "tool_search_call":
		if item.Execution == "client" {
			callID = item.CallId
			text.WriteString(item.ArgumentsString())
		}
	}
	if text.Len() > 0 {
		a.output(index, item.ID, callID).snapshot = text.String()
		a.generated = true
	}
	if item.Status == "" || item.Status == "completed" {
		switch item.Type {
		case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall, dto.BuildInCallFunctionCall:
			a.generated = true
		}
	}
}

func (a *responsesUsageAccumulator) observeResponse(response *dto.OpenAIResponsesResponse) {
	if response == nil {
		return
	}
	if response.Usage != nil {
		// Presence, not a nonzero token count, distinguishes authoritative usage
		// from missing usage. In particular, a real output_tokens:0 stays zero.
		usage := *response.Usage
		usage.PromptTokens = usage.InputTokens
		usage.CompletionTokens = usage.OutputTokens
		if usage.InputTokensDetails != nil {
			details := usage.InputTokensDetails.Clone()
			usage.InputTokensDetails = &details
			usage.PromptTokensDetails = details.Clone()
		}
		if usage.OutputTokensDetails != nil {
			details := *usage.OutputTokensDetails
			usage.OutputTokensDetails = &details
			usage.CompletionTokenDetails = details
		}
		usage.BillingUsage = dto.CloneBillingUsage(response.Usage.BillingUsage)
		if usage.BillingUsage == nil {
			usage.BillingUsage = dto.NewOpenAIResponsesBillingUsage(&usage)
		}
		a.usage = &usage
	}
	for i := range response.Output {
		a.observeItem(&response.Output[i], &i)
	}
}

func (a *responsesUsageAccumulator) observe(event *dto.ResponsesStreamResponse, tools *responseTools) {
	switch event.Type {
	case "response.completed", "response.done", "response.failed", "response.error", "error", "response.incomplete", "response.cancelled", "response.canceled":
		a.observeResponse(event.Response)
	case dto.ResponsesOutputTypeItemAdded:
		// A later delta may have only an index, while the completed input
		// has only an item ID. Bind both before observing any generation.
		if item := event.Item; item != nil && (event.OutputIndex != nil || item.ID != "") {
			if responsesClientCall(item) && item.CallId != "" {
				a.output(event.OutputIndex, item.ID, item.CallId)
			} else if event.OutputIndex != nil && item.ID != "" {
				a.output(event.OutputIndex, item.ID, "")
			}
		}
	case "response.function_call_arguments.delta", "response.custom_tool_call_input.delta",
		"response.function_call_arguments.done", "response.custom_tool_call_input.done":
		// Reuse the validator's identities for sparse fragments. Keep the
		// upstream event untouched for validation and delivery.
		index, id, callID := event.OutputIndex, event.ItemID, event.CallID
		if tools != nil {
			slot := tools.callSlot(index, &dto.ResponsesOutput{ID: id, CallId: callID})
			if call := tools.native[slot]; call != nil {
				index = cmp.Or(index, call.outputIndex)
				id = cmp.Or(id, call.itemID)
				callID = cmp.Or(callID, call.callID)
			}
		}
		if strings.HasSuffix(event.Type, ".delta") {
			if event.Delta != "" {
				a.output(index, id, callID).delta.WriteString(event.Delta)
				a.generated = true
			}
			return
		}
		input := event.Arguments
		if event.Type == "response.custom_tool_call_input.done" {
			input = event.Input
		}
		if input != nil && *input != "" {
			a.output(index, id, callID).snapshot = *input
			a.generated = true
		}
	case "response.output_text.delta", "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.refusal.delta":
		if event.Delta != "" {
			a.output(event.OutputIndex, event.ItemID, "").delta.WriteString(event.Delta)
			a.generated = true
		}
	case dto.ResponsesOutputTypeItemDone:
		a.observeItem(event.Item, event.OutputIndex)
	}
}

func (a *responsesUsageAccumulator) finish() *dto.Usage {
	if a.usage != nil {
		return a.usage
	}
	var outputText strings.Builder
	for _, output := range a.outputs {
		// Item-done and terminal snapshots repeat the deltas for that output.
		// Take the fuller observed representation once, never sum both.
		if len(output.snapshot) >= output.delta.Len() {
			outputText.WriteString(output.snapshot)
		} else {
			outputText.WriteString(output.delta.String())
		}
	}
	model := a.info.GetUpstreamModelName()
	if model == "" {
		model = a.info.OriginModelName
	}
	usage := &dto.Usage{CompletionTokens: service.CountTextToken(outputText.String(), model)}
	if a.generated {
		usage.PromptTokens = a.info.GetEstimatePromptTokens()
	}
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	usage.BillingUsage = dto.NewOpenAIResponsesBillingUsage(usage)
	if usage.BillingUsage != nil {
		usage.BillingUsage.Estimated = true
	}
	a.usage = usage
	return usage
}

// Only actual upstream faults override a downstream cancellation. A body close
// caused by cancellation can itself produce context.Canceled while cleaning up.
func observeResponsesStreamEnd(c *gin.Context, info *relaycommon.RelayInfo) {
	status := info.StreamStatus
	if status == nil {
		return
	}
	markFailure := func() {
		info.MarkUpstreamFailure()
		if info.StreamOutcome().UpstreamFailureStatus == 0 {
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
		}
	}
	requestErr := c.Request.Context().Err()
	actualCancellation := requestErr != nil && errors.Is(status.EndError, requestErr)
	switch status.EndReason {
	case relaycommon.StreamEndReasonTimeout, relaycommon.StreamEndReasonPanic:
		markFailure()
	case relaycommon.StreamEndReasonPingFail:
		if !actualCancellation || c.GetBool("relay_stream_write_failed") {
			markFailure()
		}
	case relaycommon.StreamEndReasonScannerErr:
		if !actualCancellation {
			markFailure()
		}
	}
}
func responsesCancellationUsage(c *gin.Context, a *responsesUsageAccumulator) (*dto.Usage, bool) {
	outcome := a.info.StreamOutcome()
	if outcome.UpstreamFailed || outcome.UpstreamCompleted || outcome.OtherUpstreamTerminal {
		return nil, false
	}
	if c.Request.Context().Err() == nil && !outcome.DownstreamCancelled {
		return nil, false
	}
	a.info.MarkDownstreamCancelled()
	if !a.generated && a.usage == nil {
		a.info.MarkCancelledWithoutBillableOutput()
	}
	return a.finish(), true
}
func responsesStreamEndError() *types.NewAPIError {
	return types.NewOpenAIError(fmt.Errorf("upstream Responses stream ended unsuccessfully"), types.ErrorCodeBadResponse, http.StatusBadGateway)
}

func responsesStreamWriteError(c *gin.Context, err error) *types.NewAPIError {
	if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
		return types.NewErrorWithStatusCode(fmt.Errorf("downstream stream write cancelled: %w", requestErr), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	return types.NewOpenAIError(fmt.Errorf("downstream stream write failed"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
}
func responsesConvertedWriteFailure(c *gin.Context, a *responsesUsageAccumulator, err error) (*dto.Usage, *types.NewAPIError) {
	if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
		if a.info.StreamOutcome().UpstreamCompleted {
			return a.finish(), nil
		}
		if usage, cancelled := responsesCancellationUsage(c, a); cancelled {
			return usage, nil
		}
	}
	return nil, responsesStreamWriteError(c, err)
}
