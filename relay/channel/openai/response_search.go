package openai

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

func (t *responseTools) observeSearchItem(index *int, item *dto.ResponsesOutput, phase responseCallPhase) error {
	done := phase == callCompleted
	if len(item.Arguments) > toolcompat.MaxCallBytes {
		return toolcompat.ErrResponseTooLarge
	}
	// An added search can be just an ID and a status. The client
	// dispatches on item.done, which must stand on its own even if
	// a later response.completed contains a fuller snapshot.
	if item.Name != "" || item.Namespace != "" {
		return t.invalidCall("unexpected_search_name_or_namespace")
	}
	if !done && item.Status != "" && item.Status != "in_progress" && item.Status != "completed" {
		return t.invalidCall("invalid_search_status")
	}
	if done && item.Execution == "" {
		return t.invalidCall("missing_execution")
	}
	if item.Execution != "" && item.Execution != "client" {
		return t.invalidCall("invalid_execution")
	}
	// Some added items already say completed even though their
	// arguments are placeholders. Only the event closes the item.
	if !done && (len(item.Arguments) == 0 || string(item.Arguments) == "null" || string(item.Arguments) == `""`) {
		return t.observeCall(index, item, "", "", phase)
	}
	var fields map[string]json.RawMessage
	if err := common.UnmarshalUniqueObject(item.Arguments, &fields); err != nil {
		t.failureDetail = "invalid_search_arguments"
		return errResponseToolArguments
	}
	if !done && len(fields) == 0 {
		return t.observeCall(index, item, "", "", phase)
	}
	return t.observeCall(index, item, "", string(item.Arguments), phase)
}

// A repeated terminal entry is not an executable item.done. Inherit missing
// fields only from a complete item with matching identity. A changed call_id
// requires independent confirmation, never inheritance. Keep the wire intact.
func (t *responseTools) searchSnapshot(index int, item *dto.ResponsesOutput) *dto.ResponsesOutput {
	if item.Execution != "" && item.CallId != "" && len(item.Arguments) != 0 {
		return item
	}
	call := t.native[t.callSlot(&index, item)]
	if call == nil || !call.itemDone || call.tool.Type != "tool_search" || call.searchIDChanged() ||
		!(item.ID != "" && item.ID == call.itemID || item.CallId != "" && item.CallId == call.callID) {
		return item
	}
	repeated := *item
	repeated.Execution = cmp.Or(item.Execution, "client")
	repeated.CallId = cmp.Or(item.CallId, call.callID)
	if len(item.Arguments) == 0 {
		repeated.Arguments = json.RawMessage(call.snapshot)
	}
	return &repeated
}

// Only a known search item can give a generic argument event search
// semantics. Never infer a tool from the payload or an unbound fragment.
func (t *responseTools) searchArgumentCall(event *dto.ResponsesStreamResponse) *responseNativeCall {
	if t.declarations == nil || event.OutputIndex == nil && event.ItemID == "" && event.CallID == "" {
		return nil
	}
	i := t.callSlot(event.OutputIndex, &dto.ResponsesOutput{ID: event.ItemID, CallId: event.CallID})
	call := t.native[i]
	if call == nil || call.tool.Type != "tool_search" {
		return nil
	}
	if event.ItemID != "" && event.ItemID == call.itemID || event.CallID != "" && event.CallID == call.callID ||
		event.OutputIndex != nil && call.outputIndex != nil && *event.OutputIndex == *call.outputIndex {
		return call
	}
	return nil
}

func (t *responseTools) decodeSearchObject(data string, event *dto.ResponsesStreamResponse) bool {
	var wire struct {
		dto.ResponsesStreamResponse
		Delta     json.RawMessage `json:"delta"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if common.UnmarshalJsonStr(data, &wire) != nil || t.searchArgumentCall(&wire.ResponsesStreamResponse) == nil {
		return false
	}
	switch wire.Type {
	case "response.function_call_arguments.delta", "response.tool_search_call_arguments.delta":
		if len(wire.Arguments) != 0 || !gjson.ParseBytes(wire.Delta).IsObject() {
			return false
		}
		wire.ResponsesStreamResponse.Delta = string(wire.Delta)
	case "response.function_call_arguments.done", "response.tool_search_call_arguments.done":
		if len(wire.Delta) != 0 || !gjson.ParseBytes(wire.Arguments).IsObject() {
			return false
		}
		args := string(wire.Arguments)
		wire.ResponsesStreamResponse.Arguments = &args
	default:
		return false
	}
	*event = wire.ResponsesStreamResponse
	return true
}

// No argument event authorizes execution. Its input must agree with the
// eventual output item even when a provider uses function argument events.
func (t *responseTools) observeSearchArguments(event *dto.ResponsesStreamResponse, call *responseNativeCall, snapshot string) error {
	if call.itemDone || call.searchArgsDone {
		return t.invalidCall("search_arguments_after_done")
	}
	if event.Name != "" {
		return t.invalidCall("unexpected_search_name_or_namespace")
	}
	argsDone := strings.HasSuffix(event.Type, ".done")
	if argsDone {
		if len(snapshot) > toolcompat.MaxCallBytes {
			return toolcompat.ErrResponseTooLarge
		}
		var fields map[string]json.RawMessage
		if event.Delta != "" || common.UnmarshalUniqueObject(common.StringToByteSlice(snapshot), &fields) != nil {
			t.failureDetail = "invalid_search_arguments"
			return errResponseToolArguments
		}
	} else if event.Arguments != nil {
		return t.invalidCall("unexpected_search_snapshot")
	}
	item := &dto.ResponsesOutput{Type: "tool_search_call", ID: event.ItemID, CallId: event.CallID}
	err := t.observeCall(event.OutputIndex, item, event.Delta, snapshot, callArguments)
	if argsDone && err == nil {
		call.searchArgsDone = true
	}
	return err
}
