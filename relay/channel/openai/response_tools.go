package openai

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Responses repeats the same output in deltas, completed items and the
// terminal snapshot. Only replace a single, consistent assistant message.
// An item added event must stay with the text it describes until its type is
// known. Releasing a normal answer also releases its original event metadata.
type responseTools struct {
	// Only client-executed tools are constrained by a function declaration.
	functionsOnly bool
	declarations  *toolcompat.ResponseDeclarations
	history       []byte
	searchBatch   bool

	policy     *toolcompat.Policy
	body       *toolcompat.ResponseBody
	held       []responseToolEvent
	heldBytes  int
	restored   int
	text       strings.Builder
	snapshot   string
	snapped    bool
	alias      string
	index      int
	itemID     string
	plain      bool
	refused    bool
	hostedDone bool
	sequence   int64
	native     map[int]*responseNativeCall
	ids        map[string]int
	callIDs    map[string]int
	indexes    map[int]int
	seen       map[string]bool
	generated  int
	calls      []responseFunction
}

type responseNativeCall struct {
	itemAdded     bool
	itemDone      bool
	implicit      bool
	outputIndex   *int
	tool          toolcompat.ResponseTool
	itemID        string
	callID        string
	deltas        strings.Builder
	snapshot      string
	partialSearch bool
}

func (call *responseNativeCall) matchesInput(input string) bool {
	return call.snapshot == input || call.tool.Type == "tool_search" &&
		toolcompat.SearchArgumentsMatch(call.snapshot, input, call.partialSearch)
}

type responseToolEvent struct {
	event dto.ResponsesStreamResponse
	data  string
}

type responseFunction struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Status    string `json:"status"`
}

func newResponseTools(info *relaycommon.RelayInfo, resp *http.Response, stream bool) *responseTools {
	if info.ChannelMeta == nil {
		return nil
	}
	policy := info.ToolCompatibility
	var declarations *toolcompat.ResponseDeclarations
	var history []byte
	if req, ok := info.Request.(*dto.OpenAIResponsesRequest); ok && req != nil && !info.IsChannelTest && !info.ToolCheckUsed {
		// Raw passthrough has no outbound copy. A client prohibition still
		// wins if a channel override replaced the original choice.
		if info.ResponseDeclarations == nil || gjson.ParseBytes(req.ToolChoice).Str == "none" {
			info.ResponseDeclarations = toolcompat.ResponsesRequestTools(req)
		} else {
			info.ResponseDeclarations.LimitClientTools(req)
		}
		declared := info.ResponseDeclarations
		inherited := declared.Inherits() && (policy == nil || len(policy.Allowed) == 0)
		if inherited || (policy == nil || policy.NativeOnly && policy.Allowed == nil) && (declared.HasClients() || declared.Required) {
			// Native-only validation never consults a function emulation
			// strategy or rewrites the user's tools or conversation.
			declarations = declared
			history = req.Input
			policy = &toolcompat.Policy{NativeOnly: true, Required: declared.Required, Parallel: declared.Parallel}
			// The shared response reader and embedded-error handler must
			// also prevent replay after evidence of a generated turn.
			info.ToolCompatibility = policy
		}
	}
	if policy == nil {
		return nil
	}
	body, ok := resp.Body.(*toolcompat.ResponseBody)
	if !ok {
		body = toolcompat.LimitResponse(resp, stream)
	}
	return &responseTools{
		policy: policy, index: -1, body: body,
		native: make(map[int]*responseNativeCall), seen: make(map[string]bool),
		ids: make(map[string]int), callIDs: make(map[string]int), indexes: make(map[int]int),
		plain:         policy.NativeOnly || len(policy.Allowed) == 0 && !policy.Required,
		functionsOnly: policy.Allowed != nil,
		declarations:  declarations,
		history:       history,
	}
}

// gjson selects the first matching key, while the DTO decoder accepts
// case-insensitive aliases and later values. Reject ambiguous decision fields
// before either interpretation can turn a partial answer into a call.
type responseToolShape struct {
	entries    int
	outputText string
	refusal    bool
}

func (t *responseTools) validate(data string, stream bool) error {
	if len(data) > toolcompat.MaxResponseBytes || t.body.Overflowed() {
		return toolcompat.ErrResponseTooLarge
	}
	root := gjson.Parse(data)
	if !root.IsObject() {
		return errToolResponseInvalid
	}
	kind := "response"
	if stream {
		kind = "event"
	}
	if err := toolcompat.CheckResponseValues(root); err != nil {
		return err
	}
	var shape responseToolShape
	if err := shape.object(root, kind); err != nil {
		return err
	}
	t.alias = shape.outputText
	if shape.refusal {
		t.refused, t.plain = true, true
	}
	return nil
}

func (s *responseToolShape) object(obj gjson.Result, kind string) error {
	var fields []string
	switch kind {
	case "event":
		fields = []string{"type", "response", "error", "item", "item_id", "call_id", "output_index", "content_index", "delta", "text", "part", "name", "arguments", "input", "sequence_number", "code", "message"}
	case "response":
		fields = []string{"id", "model", "status", "error", "output", "output_text", "incomplete_details", "instructions", "tools", "usage"}
	case "item", "output":
		fields = []string{"type", "id", "name", "status", "role", "content", "summary", "arguments", "call_id", "namespace", "input", "execution"}
	case "part", "content", "summary":
		fields = []string{"type", "text", "refusal", "annotations"}
	}
	if !obj.IsObject() {
		return errToolResponseInvalid
	}
	var seen uint32
	var err error
	obj.ForEach(func(key, value gjson.Result) bool {
		for i, field := range fields {
			if !strings.EqualFold(key.Str, field) {
				continue
			}
			if seen&(1<<i) != 0 || key.Str != field || len(key.Raw) != len(field)+2 {
				err = errToolResponseInvalid
				return false
			}
			seen |= 1 << i
			if value.Type == gjson.Null {
				break
			}
			switch field {
			case "status":
				if value.Type != gjson.String {
					err = errToolResponseInvalid
				}
			case "output_text":
				s.outputText = value.Str
			case "refusal":
				s.refusal = s.refusal || value.Str != ""
			case "response", "item", "part":
				err = s.object(value, field)
			case "output", "content", "summary", "tools", "annotations":
				err = s.array(value, field)
			}
			break
		}
		return err == nil
	})
	return err
}

// A wire limit alone permits huge arrays of empty DTOs. Bound each list
// and the aggregate number of items, content parts and annotations per frame.
// An echoed tool catalog may contain up to 1024 declarations.
func (s *responseToolShape) array(array gjson.Result, field string) error {
	if !array.IsArray() {
		return errToolResponseInvalid
	}
	var err error
	n := 0
	array.ForEach(func(_, item gjson.Result) bool {
		n++
		if field != "tools" {
			s.entries++
		}
		switch {
		case n > 1024 || field != "tools" && (n > maxChatToolChoices || s.entries > 1024):
			err = toolcompat.ErrResponseTooLarge
		case field != "tools" && field != "annotations":
			err = s.object(item, field)
		}
		return err == nil
	})
	return err
}

// Bound unique identities even when an upstream omits the output index.
// Apply the limit before the usage accumulator stores aliases or deltas.
func (t *responseTools) decodeEvent(data string, event *dto.ResponsesStreamResponse) error {
	if t == nil {
		return common.UnmarshalJsonStr(data, event)
	}
	if err := t.validate(data, true); err != nil {
		return err
	}
	if err := common.UnmarshalJsonStr(data, event); err != nil {
		return errToolResponseInvalid
	}
	if strings.ContainsAny(event.Type, "\r\n") || event.OutputIndex != nil && (*event.OutputIndex < 0 || *event.OutputIndex >= maxChatToolChoices) {
		return errToolResponseInvalid
	}
	if event.ItemID != "" {
		t.seen[event.ItemID] = true
	}
	if event.Item != nil && event.Item.ID != "" {
		t.seen[event.Item.ID] = true
	}
	t.generated += len(event.Delta)
	if len(t.seen) > maxChatToolChoices || t.generated > toolcompat.MaxResponseBytes {
		return toolcompat.ErrResponseTooLarge
	}
	return nil
}

func (t *responseTools) embeddedError(data string, errorEvent bool) bool {
	if gjson.Get(data, "response.error").Type != gjson.Null {
		data = gjson.Get(data, "response").Raw
	}
	return t.policy.StreamError(common.StringToByteSlice(data), errorEvent)
}

// Restore only an echoed instructions field. Preserve the remaining upstream
// response, including unknown extensions and the original usage object.
func (t *responseTools) publicData(data, prefix string) (string, error) {
	if !t.policy.Prompt || !gjson.Get(data, prefix+"instructions").Exists() {
		return data, nil
	}
	if len(t.policy.OriginalInstructions) == 0 {
		return sjson.Delete(data, prefix+"instructions")
	}
	// A stream can repeat the instructions field in arbitrarily many frames.
	// Bound the total inserted bytes independently of the upstream wire size.
	t.restored += len(t.policy.OriginalInstructions)
	if t.restored > toolcompat.MaxResponseBytes {
		return "", toolcompat.ErrResponseTooLarge
	}
	return sjson.SetRaw(data, prefix+"instructions", string(t.policy.OriginalInstructions))
}

// output_index, item.id and call_id can arrive in different events.
// The internal slot is stable even if an index appears only in the snapshot.
func (t *responseTools) callSlot(index *int, item *dto.ResponsesOutput) int {
	if i, ok := t.ids[item.ID]; ok {
		return i
	}
	if i, ok := t.callIDs[item.CallId]; ok {
		return i
	}
	if index != nil {
		if i, ok := t.indexes[*index]; ok {
			return i
		}
		if t.native[*index] == nil || (item.ID == "" && item.CallId == "" && t.native[*index].outputIndex == nil) {
			return *index
		}
	} else if item.ID == "" && item.CallId == "" {
		return t.indexes[0]
	}
	for i := 0; i < maxChatToolChoices; i++ {
		if t.native[i] == nil {
			return i
		}
	}
	return maxChatToolChoices
}

// Reserve identities belonging to non-client output. A message or hosted
// search cannot become a client call, or replace one already in the buffer.
func (t *responseTools) reserveNonClient(index *int, item *dto.ResponsesOutput) error {
	const nonClient = -1
	if index != nil {
		if slot, ok := t.indexes[*index]; ok && slot != nonClient {
			return t.policy.InvalidCall()
		}
		t.indexes[*index] = nonClient
	}
	if item.ID != "" {
		if slot, ok := t.ids[item.ID]; ok && slot != nonClient {
			return t.policy.InvalidCall()
		}
		t.ids[item.ID] = nonClient
	}
	if item.Type == "tool_search_call" && item.CallId != "" {
		if slot, ok := t.callIDs[item.CallId]; ok && slot != nonClient {
			return t.policy.InvalidCall()
		}
		t.callIDs[item.CallId] = nonClient
	}
	if len(t.ids) > maxChatToolChoices || len(t.callIDs) > maxChatToolChoices {
		return toolcompat.ErrResponseTooLarge
	}
	return nil
}

func (t *responseTools) bindCallIdentity(i int, index *int, item *dto.ResponsesOutput, completion string) error {
	args := t.native[i]
	id, callID := item.ID, item.CallId
	// A complete snapshot may be the first frame to associate an
	// item-only start with a call-only completion. Never join two
	// starts, two completions, or conflicting identities and inputs.
	if id != "" && callID != "" && completion != "" {
		if end, ok := t.callIDs[callID]; ok && end != i {
			completed := t.native[end]
			if !args.itemAdded || args.itemDone || args.itemID != id || args.callID != "" ||
				completed == nil || completed.itemAdded || !completed.itemDone || completed.itemID != "" ||
				completed.tool != args.tool || !completed.matchesInput(completion) {
				return t.policy.InvalidCall()
			}
			if prev := completed.outputIndex; prev != nil {
				if index == nil || *prev != *index {
					return t.policy.InvalidCall()
				}
				t.indexes[*prev] = i
			}
			args.itemDone = true
			args.implicit = args.implicit || completed.implicit
			t.callIDs[callID] = i
			delete(t.native, end)
		}
	}
	if index != nil {
		if known, ok := t.indexes[*index]; ok && known != i || args.outputIndex != nil && *args.outputIndex != *index {
			return t.policy.InvalidCall()
		}
		t.indexes[*index], args.outputIndex = i, index
	}
	if id != "" {
		if known, ok := t.ids[id]; ok && known != i || args.itemID != "" && args.itemID != id {
			return t.policy.InvalidCall()
		}
		t.ids[id], args.itemID = i, id
	}
	if callID != "" {
		if strings.TrimSpace(callID) == "" || len(callID) > 512 || strings.HasPrefix(callID, toolcompat.EmulatedCallIDPrefix) || args.callID != "" && args.callID != callID {
			return t.policy.InvalidCall()
		}
		if known, ok := t.callIDs[callID]; ok && known != i {
			return t.policy.InvalidCall()
		}
		t.callIDs[callID], args.callID = i, callID
	}
	return nil
}

// Keep client calls buffered until their identities and inputs agree,
// without interpreting a custom tool's free-form input as JSON.
func (t *responseTools) observeCall(index *int, item *dto.ResponsesOutput, delta, snapshot string, done bool) error {
	callID := item.CallId
	i := t.callSlot(index, item)
	if i < 0 || i >= maxChatToolChoices {
		return errToolResponseInvalid
	}
	kind := strings.TrimSuffix(item.Type, "_call")
	if item.Type == "custom_tool_call" {
		kind = "custom"
	}
	namespace := item.Namespace
	if t.declarations != nil && done {
		// An item and its final snapshot may spell the default namespace
		// differently. Resolve each independently against the selected tools.
		declared, ok := t.declarations.Resolve(toolcompat.ResponseTool{Type: kind, Namespace: namespace, Name: item.Name})
		if !ok {
			return toolcompat.ErrToolChoiceViolation
		}
		namespace = declared.Namespace
	}
	args := t.native[i]
	if args == nil {
		args = &responseNativeCall{tool: toolcompat.ResponseTool{Type: kind}, partialSearch: kind == "tool_search"}
		t.native[i] = args
	}
	key := &args.tool
	args.implicit = args.implicit || namespace != item.Namespace
	if done && t.declarations != nil && args.itemAdded && key.Name != "" && key.Namespace != namespace {
		added, ok := t.declarations.Resolve(*key)
		if ok && added.Namespace != namespace {
			return t.policy.InvalidCall()
		}
		args.implicit = args.implicit || ok && added.Namespace != key.Namespace
	}
	if key.Type != kind ||
		item.Name != "" && key.Name != "" && key.Name != item.Name ||
		namespace != "" && key.Namespace != "" && key.Namespace != namespace ||
		done && args.itemDone && key.Namespace != namespace {
		return t.policy.InvalidCall()
	}
	key.Name = cmp.Or(item.Name, key.Name)
	key.Namespace = cmp.Or(namespace, key.Namespace)
	if (kind == "function" || kind == "custom") && done && strings.TrimSpace(key.Name) == "" {
		return t.policy.InvalidCall()
	}
	t.plain = true
	if t.declarations != nil {
		hasInput := kind == "function" || kind == "custom" || kind == "tool_search"
		if done && (namespace != key.Namespace || item.Name != key.Name || callID == "") {
			return t.policy.InvalidCall()
		}
		if done && hasInput && snapshot == "" {
			return errResponseToolArguments
		}
	} else {
		if key.Namespace != "" && t.functionsOnly {
			return t.policy.InvalidCall()
		}
		// Reject unauthorized names as soon as they arrive. The final
		// batch size is only known once the snapshot links sparse items.
		if key.Name != "" || done || len(t.policy.Allowed) == 0 {
			if err := t.policy.CheckNative(key.Name, 1); err != nil {
				return err
			}
		}
	}
	var completion string
	if done {
		completion = snapshot
	}
	if err := t.bindCallIdentity(i, index, item, completion); err != nil {
		return err
	}
	if len(delta) > toolcompat.MaxCallBytes-args.deltas.Len() || len(snapshot) > toolcompat.MaxCallBytes {
		return toolcompat.ErrResponseTooLarge
	}
	if delta != "" {
		if args.snapshot != "" {
			return t.policy.InvalidCall()
		}
		args.deltas.WriteString(delta)
	}
	if snapshot != "" {
		if args.snapshot != "" && !args.matchesInput(snapshot) || args.deltas.Len() > 0 && args.deltas.String() != snapshot {
			return t.policy.InvalidCall()
		}
		args.snapshot = snapshot
		// A later progress snapshot cannot reopen completed search input.
		args.partialSearch = args.partialSearch && !done && item.Status != "completed"
	}
	return nil
}

func (t *responseTools) validateCalls(hasSnapshot bool) error {
	seen := make(map[string]bool, len(t.native))
	for _, call := range t.native {
		// A call_id on an argument event only identifies the fragment.
		// Without an output item it cannot authorize a call or a charge.
		if !hasSnapshot && !call.itemAdded && !call.itemDone {
			return t.policy.InvalidCall()
		}
		switch call.tool.Type {
		case "function", "custom":
			if strings.TrimSpace(call.tool.Name) == "" {
				// Cancellation can arrive before the provider supplied a name.
				return errToolResponseInvalid
			}
		default:
			// Only functions and custom tools can finish via input deltas.
			if !call.itemDone && !hasSnapshot {
				return t.policy.InvalidCall()
			}
		}
		if call.callID == "" || seen[call.callID] {
			return t.policy.InvalidCall()
		}
		seen[call.callID] = true
		args := cmp.Or(call.snapshot, call.deltas.String())
		if t.declarations != nil {
			// A snapshot can be the first frame linking a partial item
			// to its completion. Check the final batch before releasing it.
			if len(t.native) > 1 && !t.declarations.AllowsParallel(call.tool, call.implicit) {
				return toolcompat.ErrToolChoiceViolation
			}
			if err := t.declarations.CheckArguments(call.tool, args); err != nil {
				if err == toolcompat.ErrInvalidCall {
					return errResponseToolArguments
				}
				return err
			}
			t.searchBatch = t.searchBatch || t.declarations.IsClientSearchTool(call.tool)
		} else if err := t.policy.CheckNative(call.tool.Name, len(t.native)); err != nil {
			return err
		} else if err := t.policy.CheckArguments(call.tool.Name, args); err != nil {
			if err == toolcompat.ErrInvalidCall {
				return errResponseToolArguments
			}
			return err
		}
	}
	if t.searchBatch && toolcompat.RepeatsResponsesCall(t.history, seen) {
		return t.policy.InvalidCall()
	}
	return nil
}

func (t *responseTools) identify(index *int, id string) {
	if index != nil {
		if t.index >= 0 && t.index != *index {
			t.plain = true
		}
		t.index = *index
	}
	if id != "" {
		if t.itemID != "" && t.itemID != id {
			t.plain = true
		}
		t.itemID = id
	}
}

func (t *responseTools) observeMessage(item *dto.ResponsesOutput, index *int, done bool) {
	t.identify(index, item.ID)
	if item.Role != "" && item.Role != "assistant" || done && item.Status != "" && item.Status != "completed" {
		t.plain = true
		t.refused = true
	}
	if len(item.Content) > 1 || done && len(item.Content) == 0 {
		t.plain = true
	}
	for _, part := range item.Content {
		if part.Refusal != "" || part.Type == "refusal" {
			t.refused = true
		}
		if part.Type != "output_text" || len(part.Annotations) > 0 || t.refused {
			t.plain = true
		}
		if done {
			t.observeSnapshot(part.Text)
		} else if part.Text != "" {
			t.plain = true
		}
	}
}

func (t *responseTools) observeSnapshot(text string) {
	if t.plain {
		return
	}
	if t.snapped && t.snapshot != text || t.text.Len() > 0 && t.text.String() != text {
		t.plain = true
	}
	t.snapped = true
	t.snapshot = text
}

func responsesTruncated(resp *dto.OpenAIResponsesResponse) bool {
	return resp != nil && resp.IncompleteDetails != nil &&
		(resp.IncompleteDetails.Reason == "max_output_tokens" || resp.IncompleteDetails.Reason == "content_filter")
}

// A length or safety terminal may interrupt function arguments. Discard
// unfinished calls and validate only completed items in the final snapshot.
// Missing fragments under these conditions are not a tool failure signal.
func (t *responseTools) dropTruncatedCalls(resp *dto.OpenAIResponsesResponse, data, prefix string) (string, error) {
	if !responsesTruncated(resp) {
		return data, nil
	}
	if len(t.native) > 0 {
		t.held = nil
		clear(t.native)
		clear(t.ids)
		clear(t.callIDs)
		clear(t.indexes)
	}
	return t.filterSnapshotCalls(resp, data, prefix, false)
}

// A failed turn must never deliver client calls, even if an individual item
// says it completed. Keep hosted tool results, usage and provider extensions.
func (t *responseTools) filterSnapshotCalls(resp *dto.OpenAIResponsesResponse, data, prefix string, failed bool) (string, error) {
	if resp == nil || len(resp.Output) == 0 {
		return data, nil
	}
	kept := resp.Output[:0]
	removed := make([]bool, len(resp.Output))
	for i, item := range resp.Output {
		if responsesClientCall(&item) && (failed || (item.Type == dto.BuildInCallFunctionCall || t.declarations != nil) && item.Status != "completed") {
			if !failed && item.Name != "" {
				if err := t.policy.CheckNative(item.Name, 1); err != nil {
					return "", err
				}
			}
			removed[i] = true
			continue
		}
		kept = append(kept, item)
	}
	if len(kept) == len(resp.Output) {
		return data, nil
	}
	resp.Output = kept
	if data == "" {
		return "", nil
	}
	output := make([]string, 0, len(kept))
	items := gjson.Get(data, prefix+"output").Array()
	if len(items) != len(removed) {
		return "", errToolResponseInvalid
	}
	for i, item := range items {
		if !removed[i] {
			output = append(output, item.Raw)
		}
	}
	return sjson.SetRaw(data, prefix+"output", "["+strings.Join(output, ",")+"]")
}

func (t *responseTools) observeClientItem(index *int, item *dto.ResponsesOutput, done bool) error {
	if item.Type != dto.BuildInCallFunctionCall && t.declarations == nil {
		if t.functionsOnly {
			return t.policy.InvalidCall()
		}
		return nil
	}
	if done && t.declarations != nil && item.Status != "" && item.Status != "completed" {
		return t.policy.InvalidCall()
	}
	switch item.Type {
	case dto.BuildInCallFunctionCall:
		return t.observeCall(index, item, "", item.ArgumentsString(), done)
	case "tool_search_call":
		if len(item.Arguments) > toolcompat.MaxCallBytes {
			return toolcompat.ErrResponseTooLarge
		}
		// An added search can be just an ID and a status. The client
		// dispatches on item.done, which must stand on its own even if
		// a later response.completed contains a fuller snapshot.
		pending := !done && (item.Status == "" || item.Status == "in_progress")
		if item.Name != "" || item.Namespace != "" || !done && !pending && item.Status != "completed" {
			return t.policy.InvalidCall()
		}
		if item.Execution != "client" && !(pending && item.Execution == "") {
			return t.policy.InvalidCall()
		}
		if pending && (len(item.Arguments) == 0 || string(item.Arguments) == "null" || string(item.Arguments) == `""`) {
			return t.observeCall(index, item, "", "", false)
		}
		var fields map[string]json.RawMessage
		if err := common.UnmarshalUniqueObject(item.Arguments, &fields); err != nil {
			return errResponseToolArguments
		}
		if pending && len(fields) == 0 {
			return t.observeCall(index, item, "", "", false)
		}
		return t.observeCall(index, item, "", string(item.Arguments), done)
	case "custom_tool_call":
		input := gjson.ParseBytes(item.Input)
		if input.Type != gjson.String && (done || input.Type != gjson.Null) {
			return errResponseToolArguments
		}
		return t.observeCall(index, item, "", input.Str, done)
	default:
		// Built-ins such as shell and computer carry actions instead of
		// arguments. Their IDs, type and parallel limit still apply.
		return t.observeCall(index, item, "", "", done)
	}
}

// A partial snapshot can contain finished calls even when the model ran out
// of tokens later. Check those independently of eligibility for text parsing.
func (t *responseTools) checkNativeSnapshot(resp *dto.OpenAIResponsesResponse, terminal bool) error {
	if resp != nil {
		for i := range resp.Output {
			item := &resp.Output[i]
			if responsesClientCall(item) {
				if err := t.observeClientItem(&i, item, terminal); err != nil {
					return err
				}
			} else if err := t.reserveNonClient(&i, item); err != nil {
				return err
			} else if terminal && t.declarations != nil && (item.Status == "" || item.Status == "completed") && t.declarations.AllowsHostedCall(item.Type) {
				t.hostedDone = true
			}
		}
	}
	if terminal && len(t.native) > 0 {
		// A populated terminal snapshot must account for every buffered
		// call, including those that originally had no output index.
		if resp != nil && len(resp.Output) > 0 {
			for _, call := range t.native {
				idx := call.outputIndex
				if idx == nil || *idx >= len(resp.Output) || !responsesClientCall(&resp.Output[*idx]) {
					return t.policy.InvalidCall()
				}
			}
		}
		return t.validateCalls(resp != nil && len(resp.Output) > 0)
	}
	return nil
}

// The transport [DONE] marker and EOF do not establish Responses completion.
// A completed terminal may omit output when all deltas were sent separately.
func (t *responseTools) complete(resp *dto.OpenAIResponsesResponse, stream bool) error {
	if resp == nil {
		return errToolResponseInvalid
	}
	if err := t.checkNativeSnapshot(resp, true); err != nil {
		return err
	}
	if resp.IncompleteDetails != nil || resp.Error != nil {
		return nil
	}
	status := strings.ToLower(strings.TrimSpace(gjson.ParseBytes(resp.Status).Str))
	if status != "completed" && status != "" {
		return nil
	}
	if t.hostedDone && len(t.native) == 0 {
		return nil
	}
	if !stream && status == "" {
		if len(t.native) == 0 && t.policy.Required {
			_, err := t.policy.ResolveText("")
			return err
		}
		return nil
	}
	if len(t.native) > 0 {
		t.policy.ValidCall()
		return nil
	}
	messages := 0
	for i := range resp.Output {
		item := &resp.Output[i]
		switch item.Type {
		case "message":
			messages++
			if messages > 1 || i != len(resp.Output)-1 || len(item.Content) != 1 {
				t.plain = true
			}
			t.observeMessage(item, &i, true)
		case "reasoning":
		default:
			t.plain = true
		}
	}
	if t.refused {
		return nil
	}
	text := cmp.Or(t.snapshot, t.text.String())
	if t.plain || messages == 0 && (len(resp.Output) != 0 || t.index > 0) || t.alias != "" && t.alias != text {
		if t.policy.Required {
			if t.policy.NativeOnly && messages == 1 && len(resp.Output) > 0 {
				item := resp.Output[len(resp.Output)-1]
				if item.Type == "message" && len(item.Content) == 1 {
					text = item.Content[0].Text
				}
			} else if !t.policy.NativeOnly {
				text = ""
			}
			_, err := t.policy.ResolveText(text)
			return err
		}
		return nil
	}
	calls, err := t.policy.ResolveText(text)
	if err != nil || len(calls) == 0 {
		return err
	}
	if t.index < 0 {
		t.index = 0
	}
	if t.index+len(calls) > maxChatToolChoices {
		return toolcompat.ErrResponseTooLarge
	}
	resp.Output = resp.Output[:t.index]
	for _, call := range calls {
		item := responseFunction{
			Type: dto.BuildInCallFunctionCall, ID: "fc_" + common.GetUUID()[:24], CallID: call.ID,
			Name: call.Function.Name, Arguments: call.Function.Arguments, Status: "completed",
		}
		args, err := common.Marshal(item.Arguments)
		if err != nil {
			return err
		}
		t.calls = append(t.calls, item)
		resp.Output = append(resp.Output, dto.ResponsesOutput{
			Type: item.Type, ID: item.ID, CallId: item.CallID, Name: item.Name, Arguments: args, Status: item.Status,
		})
	}
	return nil
}

func (t *responseTools) replaceOutput(data, prefix string) (string, error) {
	output := make([]json.RawMessage, 0, t.index+len(t.calls))
	gjson.Get(data, prefix+"output").ForEach(func(_, item gjson.Result) bool {
		if len(output) >= t.index {
			return false
		}
		output = append(output, json.RawMessage(item.Raw))
		return true
	})
	for _, item := range t.calls {
		raw, err := common.Marshal(item)
		if err != nil {
			return "", err
		}
		output = append(output, raw)
	}
	raw, err := common.Marshal(output)
	if err != nil {
		return "", err
	}
	data, err = sjson.SetRaw(data, prefix+"output", string(raw))
	if err == nil && gjson.Get(data, prefix+"output_text").Exists() {
		data, err = sjson.Set(data, prefix+"output_text", "")
	}
	return data, err
}

// Each synthetic item has one stable item ID, a separate call ID that can
// be sent back in function_call_output, and a complete lifecycle.
func (t *responseTools) callEvents(terminal responseToolEvent) ([]responseToolEvent, error) {
	frames := make([]responseToolEvent, 0, len(t.calls)*4+1)
	for i, item := range t.calls {
		for _, kind := range []string{dto.ResponsesOutputTypeItemAdded, "response.function_call_arguments.delta", "response.function_call_arguments.done", dto.ResponsesOutputTypeItemDone} {
			wire := map[string]any{"type": kind, "output_index": t.index + i, "sequence_number": t.sequence}
			t.sequence++
			switch kind {
			case dto.ResponsesOutputTypeItemAdded:
				start := item
				start.Status, start.Arguments = "in_progress", ""
				wire["item"] = start
			case "response.function_call_arguments.delta":
				wire["item_id"], wire["delta"] = item.ID, item.Arguments
			case "response.function_call_arguments.done":
				wire["item_id"], wire["name"], wire["arguments"] = item.ID, item.Name, item.Arguments
			case dto.ResponsesOutputTypeItemDone:
				wire["item"] = item
			}
			raw, err := common.Marshal(wire)
			if err != nil {
				return nil, err
			}
			frame := responseToolEvent{data: string(raw)}
			if err := common.Unmarshal(raw, &frame.event); err != nil {
				return nil, err
			}
			frames = append(frames, frame)
		}
	}
	data, err := t.replaceOutput(terminal.data, "response.")
	if err != nil {
		return nil, err
	}
	terminal.data, err = sjson.Set(data, "sequence_number", t.sequence)
	return append(frames, terminal), err
}

// Observe the upstream event before any replacement.
func (t *responseTools) observe(event *dto.ResponsesStreamResponse) (bool, error) {
	if event.ContentIndex != nil && *event.ContentIndex != 0 || event.Response != nil && (len(event.Response.Output) > 0 || t.alias != "") {
		t.plain = true
	}
	switch event.Type {
	case dto.ResponsesOutputTypeItemAdded, dto.ResponsesOutputTypeItemDone:
		item := event.Item
		if item == nil {
			return false, errToolResponseInvalid
		}
		done := event.Type == dto.ResponsesOutputTypeItemDone
		if responsesClientCall(item) {
			if err := t.observeClientItem(event.OutputIndex, item, done); err != nil {
				return false, err
			}
			// A terminal snapshot may repeat an item, a second lifecycle
			// event would deliver the executable call to the client twice.
			i := t.callSlot(event.OutputIndex, item)
			if call := t.native[i]; call != nil {
				if call.itemDone || !done && call.itemAdded {
					return false, t.policy.InvalidCall()
				}
				call.itemAdded, call.itemDone = !done, done
			}
			return false, nil
		}
		if err := t.reserveNonClient(event.OutputIndex, item); err != nil {
			return false, err
		}
		if done && t.declarations != nil && (item.Status == "" || item.Status == "completed") && t.declarations.AllowsHostedCall(item.Type) {
			t.hostedDone = true
		}
		switch item.Type {
		case "message":
			t.observeMessage(item, event.OutputIndex, done)
			return true, nil
		case "reasoning":
		default:
			t.plain = true
		}
	case "response.content_part.added", "response.content_part.done":
		t.identify(event.OutputIndex, event.ItemID)
		if event.Part == nil || event.Part.Type != "output_text" || event.Part.Annotations != nil && len(*event.Part.Annotations) > 0 {
			t.plain = true
			t.refused = t.refused || event.Part != nil && event.Part.Type == "refusal"
		} else if event.Type == "response.content_part.done" {
			t.observeSnapshot(event.Part.Text)
		} else if event.Part.Text != "" {
			t.plain = true
		}
		return true, nil
	case "response.output_text.delta":
		if t.policy.NativeOnly && !t.policy.Required {
			return true, nil
		}
		t.identify(event.OutputIndex, event.ItemID)
		delta := event.Delta
		if t.snapped && delta != "" || t.text.Len() == 0 && !t.policy.PossiblePrefix(delta[:min(len(delta), toolcompat.MaxCallBytes)]) {
			t.plain = true
		}
		if !t.plain || t.policy.Required && !t.refused && len(t.native) == 0 {
			if len(delta) > toolcompat.MaxCallBytes-t.text.Len() {
				return false, toolcompat.ErrResponseTooLarge
			}
			t.text.WriteString(delta)
			t.plain = t.plain || !t.policy.PossiblePrefix(t.text.String())
		}
		return true, nil
	case "response.output_text.done":
		t.identify(event.OutputIndex, event.ItemID)
		if event.Text != nil {
			t.observeSnapshot(*event.Text)
		}
		return true, nil
	case "response.refusal.delta", "response.refusal.done":
		t.plain, t.refused = true, true
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		var snapshot string
		if event.Arguments != nil {
			snapshot = *event.Arguments
		}
		if t.declarations != nil && event.Type == "response.function_call_arguments.done" && snapshot == "" {
			return false, t.policy.InvalidCall()
		}
		item := &dto.ResponsesOutput{Type: dto.BuildInCallFunctionCall, ID: event.ItemID, CallId: event.CallID, Name: event.Name}
		return false, t.observeCall(event.OutputIndex, item, event.Delta, snapshot, false)
	case "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		if t.declarations != nil {
			var input string
			if event.Input != nil {
				input = *event.Input
			}
			if event.Type == "response.custom_tool_call_input.done" && input == "" {
				return false, t.policy.InvalidCall()
			}
			item := &dto.ResponsesOutput{Type: "custom_tool_call", ID: event.ItemID, CallId: event.CallID, Name: event.Name}
			return false, t.observeCall(event.OutputIndex, item, event.Delta, input, false)
		}
	case "response.output_text.annotation.added":
		t.plain = true
	}
	return false, nil
}

func (t *responseTools) events(frame responseToolEvent, completed, otherTerminal, failed bool) ([]responseToolEvent, error) {
	item := frame.event.Item
	if (t.functionsOnly || t.declarations != nil) && !failed {
		kind := frame.event.Type
		if t.functionsOnly && (kind == "response.custom_tool_call_input.delta" || kind == "response.custom_tool_call_input.done") {
			return nil, t.policy.InvalidCall()
		}
		// Only output_item events pass the item through observeCall. A call
		// attached to an unrelated event would otherwise skip validation.
		if item != nil && responsesClientCall(item) {
			itemEvent := kind == dto.ResponsesOutputTypeItemAdded || kind == dto.ResponsesOutputTypeItemDone
			if t.functionsOnly && item.Type != dto.BuildInCallFunctionCall || !itemEvent || completed || otherTerminal {
				return nil, t.policy.InvalidCall()
			}
		}
	}
	if completed || otherTerminal {
		var err error
		frame.data, err = t.dropTruncatedCalls(frame.event.Response, frame.data, "response.")
		if err != nil {
			return nil, err
		}
	}
	data, err := t.publicData(frame.data, "response.")
	if err != nil {
		return nil, err
	}
	frame.data = data
	if resp := frame.event.Response; t.policy.Prompt && resp != nil && len(resp.Instructions) > 0 {
		resp.Instructions = t.policy.OriginalInstructions
	}
	heldCalls := len(t.native) > 0
	if failed {
		frame.data, err = t.filterSnapshotCalls(frame.event.Response, frame.data, "response.", true)
		if err != nil {
			return nil, err
		}
		if item != nil && responsesClientCall(item) {
			frame.event.Item = nil
			frame.data, err = sjson.Delete(frame.data, "item")
			if err != nil {
				return nil, err
			}
		}
	} else if completed {
		if err := t.complete(frame.event.Response, true); err != nil {
			return nil, err
		}
		if len(t.calls) > 0 {
			t.held = nil
			return t.callEvents(frame)
		}
	} else if err := t.checkNativeSnapshot(frame.event.Response, otherTerminal); err != nil {
		return nil, err
	} else if otherTerminal && t.searchBatch && !responsesTruncated(frame.event.Response) {
		// Codex dispatches item.done before reading the terminal status.
		// A cancelled or interrupted search batch must never be released.
		t.held = nil
		clear(t.native)
		frame.data, err = t.filterSnapshotCalls(frame.event.Response, frame.data, "response.", true)
		if err != nil {
			return nil, err
		}
	} else if !otherTerminal {
		message, err := t.observe(&frame.event)
		if err != nil {
			return nil, err
		}
		if !message && len(t.held) > 0 {
			t.plain = true
		}
		pendingText := !t.refused && len(t.native) == 0 && (message && !t.plain || t.policy.Required && (message || len(t.held) > 0))
		if len(t.native) > 0 || pendingText {
			// Raw event metadata and repeated done snapshots have a separate
			// budget from the 1 MiB of candidate text.
			if len(t.held) >= 16384 || len(data) > (8<<20)-t.heldBytes {
				return nil, toolcompat.ErrResponseTooLarge
			}
			t.heldBytes += len(data)
			t.held = append(t.held, frame)
			return nil, nil
		}
	}
	if failed && (heldCalls || t.policy.Required) {
		t.held = nil
	}
	t.sequence++
	if seq := gjson.Get(data, "sequence_number"); seq.Type == gjson.Number && seq.Int() >= 0 && seq.Int() < 1<<53 {
		t.sequence = seq.Int() + 1
	}
	frames := append(t.held, frame)
	t.held = nil
	t.heldBytes = 0
	return frames, nil
}

func (t *responseTools) countConverted(info *relaycommon.RelayInfo) {
	if t == nil {
		return
	}
	for _, call := range t.calls {
		info.CountBillableToolCall(dto.BuildInCallFunctionCall, call.Name)
	}
}

// The Responses-to-Gemini route goes through a stateless Chat converter.
// Feed it a single complete terminal snapshot instead of per-delta calls.
func (t *responseTools) geminiEvents(frames []responseToolEvent) []responseToolEvent {
	if t == nil || len(frames) == 0 || len(t.native) == 0 && len(t.calls) == 0 {
		return frames
	}
	terminal := frames[len(frames)-1]
	response := terminal.event.Response
	if response == nil {
		return frames
	}
	kept := frames[:0]
	for _, frame := range frames[:len(frames)-1] {
		if frame.event.Item != nil && frame.event.Item.Type == dto.BuildInCallFunctionCall || frame.event.Type == "response.function_call_arguments.delta" || frame.event.Type == "response.function_call_arguments.done" {
			continue
		}
		kept = append(kept, frame)
	}
	if len(t.native) > 0 {
		output := response.Output[:0]
		for _, item := range response.Output {
			if item.Type != dto.BuildInCallFunctionCall {
				output = append(output, item)
			}
		}
		for _, index := range slices.Sorted(maps.Keys(t.native)) {
			call := t.native[index]
			output = append(output, dto.ResponsesOutput{
				Type: dto.BuildInCallFunctionCall, CallId: call.callID, Name: call.tool.Name,
				Arguments: json.RawMessage(cmp.Or(call.snapshot, call.deltas.String())), Status: "completed",
			})
		}
		response.Output = output
	}
	return append(kept, terminal)
}
