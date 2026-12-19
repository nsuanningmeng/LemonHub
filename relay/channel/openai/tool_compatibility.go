package openai

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	// A single response or frame and the fallback token transcript each
	// have the same cap. SSE has extra room for per-token JSON framing.
	maxChatToolBytes   = toolcompat.MaxResponseBytes
	maxChatToolChoices = 128
)

var (
	errToolResponseTooLarge = toolcompat.ErrResponseTooLarge
	errToolResponseInvalid  = errors.New("invalid upstream tool response")
)

// Tool compatibility is scoped to this response and each Chat choice. Never
// promote a fragment of a normal answer, reasoning, or a filtered completion.
type chatTools struct {
	policy    *toolcompat.Policy
	body      *toolcompat.ResponseBody
	choices   map[int]*toolChoice
	raw       []string
	buffered  int
	generated int

	// Responses conversion drops the original text and its token estimate.
	toResponses bool
	sourceText  string
	names       []string
}

type toolChoice struct {
	text      strings.Builder
	plain     bool
	native    bool
	finished  bool
	truncated bool
	calls     map[int]*nativeTool
	ids       map[string]int
	unnamed   int
}

type nativeTool struct {
	id   string
	name string
	args strings.Builder
}

func newChatTools(info *relaycommon.RelayInfo, resp *http.Response, stream bool) *chatTools {
	if info.ChannelMeta == nil || info.ToolCompatibility == nil {
		return nil
	}
	body := toolcompat.LimitResponse(resp, stream)
	return &chatTools{
		policy:      info.ToolCompatibility,
		body:        body,
		choices:     make(map[int]*toolChoice),
		toResponses: info.RelayFormat == types.RelayFormatOpenAIResponses,
	}
}

// The scanner checks first-token timing before the handler sees the frame.
// Bound its choice array before decoding, without sharing mutable frame state
// with the handler running in a different goroutine.
func (t *chatTools) hasStreamOutput(data string) bool {
	if t != nil {
		if len(data) > maxChatToolBytes || t.body.Overflowed() {
			return false
		}
		choices, ok := chatField(gjson.Parse(data), "choices")
		if !ok || choices.Get(strconv.Itoa(maxChatToolChoices)).Exists() {
			return false
		}
	}
	return hasOpenAIStreamOutput(data)
}

// gjson reads the first matching field. The DTO decoder uses the last and
// accepts case variants. Reject ambiguous inputs before enforcing limits or
// rewriting the wire representation.
func chatField(object gjson.Result, field string) (gjson.Result, bool) {
	var raw gjson.Result
	valid := true
	object.ForEach(func(key, value gjson.Result) bool {
		if strings.EqualFold(key.Str, field) {
			valid = !raw.Exists() && key.Str == field
			raw = value
		}
		return valid
	})
	return raw, valid
}

// Split the wire choices once, before decoding arrays into DTOs. Only the
// individual choice being rewritten is rescanned, preserving provider fields.
func (t *chatTools) frame(data string, field string, errorEvent bool) error {
	if t == nil {
		return nil
	}
	if len(data) > maxChatToolBytes || t.body.Overflowed() {
		return errToolResponseTooLarge
	}
	t.raw = nil
	root := gjson.Parse(data)
	raw, valid := chatField(root, "choices")
	if !root.IsObject() || !valid {
		return errToolResponseInvalid
	}
	// An error event is not a generation. Let the caller classify the
	// bounded envelope and record a missing mandatory call before stopping.
	if errorEvent || field == "delta" && root.Get("type").Str == "error" {
		return nil
	}
	if !raw.Exists() && (root.Get("usage").IsObject() || root.Get("error").Exists()) {
		return nil
	}
	if !raw.IsArray() {
		return errToolResponseInvalid
	}
	var seen [maxChatToolChoices]bool
	var invalid bool
	raw.ForEach(func(_, choice gjson.Result) bool {
		id, ok := chatField(choice, "index")
		index := id.Int()
		if !ok || !choice.IsObject() || index < 0 || index >= maxChatToolChoices || seen[index] {
			invalid = true
			return false
		}
		seen[index] = true
		message, ok := chatField(choice, field)
		finish, validFinish := chatField(choice, "finish_reason")
		if !ok || !validFinish || !message.IsObject() && (field == "message" || finish.String() == "") {
			invalid = true
			return false
		}
		var calls int
		tools, validCalls := chatField(message, "tool_calls")
		_, validContent := chatField(message, "content")
		_, validRefusal := chatField(message, "refusal")
		if !validCalls || !validContent || !validRefusal || tools.Type != gjson.Null && !tools.IsArray() {
			invalid = true
			return false
		}
		if t.policy.Allowed != nil {
			// A legacy function_call cannot bypass a modern tool_choice.
			if legacy, ok := chatField(message, "function_call"); !ok || legacy.Type != gjson.Null {
				invalid = true
				return false
			}
		}
		if tools.IsArray() {
			tools.ForEach(func(_, call gjson.Result) bool {
				calls++
				index, validIndex := chatField(call, "index")
				function, validFunction := chatField(call, "function")
				name, validName := chatField(function, "name")
				_, validID := chatField(call, "id")
				_, validType := chatField(call, "type")
				_, validArgs := chatField(function, "arguments")
				missingName := field == "message" && strings.TrimSpace(name.Str) == ""
				emptyDelta := !function.IsObject() && call.Get("id").Str == "" && call.Get("type").Str == ""
				invalid = !call.IsObject() || calls > maxChatToolChoices || !validIndex || index.Int() < 0 || index.Int() >= maxChatToolChoices ||
					!validFunction || !validID || !validType || !validArgs || !validName || missingName || emptyDelta
				return !invalid
			})
		}
		t.raw = append(t.raw, choice.Raw)
		return !invalid
	})
	if invalid {
		return errToolResponseInvalid
	}
	return nil
}

// Charge the transcript budget before estimating tokens or buffering deltas.
func (t *chatTools) observe(chunk *dto.ChatCompletionsStreamResponse) error {
	if t == nil {
		return nil
	}
	if len(t.raw) != len(chunk.Choices) {
		return errToolResponseInvalid
	}
	for _, choice := range chunk.Choices {
		if choice.Index < 0 || choice.Index >= maxChatToolChoices {
			return errToolResponseInvalid
		}
		t.generated += len(choice.Delta.GetContentString()) + len(choice.Delta.GetReasoningContent())
		for _, call := range choice.Delta.ToolCalls {
			if call.Index != nil && (*call.Index < 0 || *call.Index >= maxChatToolChoices) {
				return errToolResponseInvalid
			}
			t.generated += len(call.Function.Name) + len(call.Function.Arguments)
		}
	}
	if t.generated > maxChatToolBytes {
		return errToolResponseTooLarge
	}
	return nil
}

func (t *chatTools) embeddedError(status int, body []byte, errorEvent bool) bool {
	// Untyped errors inside HTTP 200 are classified as Bad Gateway. Explicit
	// authentication, rate-limit and overload statuses must not invalidate.
	if status == http.StatusBadGateway {
		status = http.StatusBadRequest
	}
	if t != nil && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) {
		return t.policy.StreamError(body, errorEvent)
	}
	return false
}

func (t *chatTools) resolve(text string) ([]dto.ToolCallResponse, error) {
	calls, err := t.policy.ResolveText(text)
	if len(calls) > 0 && t.toResponses {
		t.sourceText = text
		for _, call := range calls {
			t.names = append(t.names, call.Function.Name)
		}
	}
	return calls, err
}

func validNativeCallID(id string) bool {
	return len(id) <= 512 && strings.TrimSpace(id) != "" && !strings.HasPrefix(id, toolcompat.EmulatedCallIDPrefix)
}

func truncatedToolCall(reason string) bool {
	switch strings.ToLower(reason) {
	case "length", "max_tokens", "content_filter", "safety", "refusal":
		return true
	}
	return false
}

func (t *chatTools) response(resp *dto.OpenAITextResponse, body []byte) ([]byte, error) {
	if t == nil {
		return body, nil
	}
	if len(resp.Choices) == 0 || len(resp.Choices) != len(t.raw) {
		return nil, errToolResponseInvalid
	}
	if t.policy.Allowed == nil && !t.policy.Required {
		return body, nil
	}
	changed, validNative := false, false
	for i := range resp.Choices {
		if t.toResponses && i > 0 {
			break
		}
		choice := &resp.Choices[i]
		var native []dto.ToolCallRequest
		if len(choice.Message.ToolCalls) != 0 && common.Unmarshal(choice.Message.ToolCalls, &native) != nil {
			return nil, errToolResponseInvalid
		}
		if len(native) > 0 {
			if truncatedToolCall(choice.FinishReason) || gjson.Get(t.raw[i], "message.refusal").String() != "" {
				// Preserve an explicit limit or refusal and its usage. Never
				// forward even syntactically complete calls from such a choice.
				choice.Message.ToolCalls = nil
				if !t.toResponses {
					raw, err := sjson.Delete(t.raw[i], "message.tool_calls")
					if err != nil {
						return nil, err
					}
					t.raw[i], changed = raw, true
				}
				continue
			}
			if choice.FinishReason != "" && choice.FinishReason != "stop" && choice.FinishReason != "tool_calls" {
				return nil, errToolResponseInvalid
			}
			ids := make(map[string]bool, len(native))
			for _, call := range native {
				if call.Type != "" && call.Type != "function" || strings.TrimSpace(call.Function.Name) == "" || !validNativeCallID(call.ID) || ids[call.ID] {
					return nil, t.policy.InvalidCall()
				}
				ids[call.ID] = true
				if err := t.policy.CheckNative(call.Function.Name, len(native)); err != nil {
					return nil, err
				}
				if err := t.policy.CheckArguments(call.Function.Name, call.Function.Arguments); err != nil {
					return nil, err
				}
			}
			validNative = validNative || choice.FinishReason == "stop" || choice.FinishReason == "tool_calls"
			continue
		}
		switch choice.FinishReason {
		case "", "stop", "tool_calls":
		default:
			continue
		}
		raw := t.raw[i]
		if gjson.Get(raw, "message.refusal").String() != "" {
			continue
		}
		text, _ := choice.Message.Content.(string)
		calls, err := t.resolve(text)
		if err != nil {
			return nil, err
		}
		if len(calls) == 0 {
			continue
		}
		encoded, err := common.Marshal(calls)
		if err != nil {
			return nil, err
		}
		choice.Message.Content, choice.Message.ToolCalls, choice.FinishReason = nil, encoded, "tool_calls"
		if t.toResponses {
			continue
		}
		raw, err = sjson.Set(raw, "message.content", nil)
		if err == nil {
			raw, err = sjson.SetRaw(raw, "message.tool_calls", string(encoded))
		}
		if err == nil {
			t.raw[i], err = sjson.Set(raw, "finish_reason", "tool_calls")
		}
		if err != nil {
			return nil, err
		}
		changed = true
	}
	if validNative {
		t.policy.ValidCall()
	}
	if !changed {
		return body, nil
	}
	return sjson.SetRawBytes(body, "choices", []byte("["+strings.Join(t.raw, ",")+"]"))
}

func (t *chatTools) observeNativeCalls(state *toolChoice, calls []dto.ToolCallResponse) error {
	// A call's ID, function name and arguments can arrive in different
	// frames. Count each index once and require a name on successful finish.
	if state.calls == nil {
		state.calls = make(map[int]*nativeTool)
		state.ids = make(map[string]int)
	}
	var seen [maxChatToolChoices]bool
	for i, call := range calls {
		index := i
		if call.Index != nil {
			index = *call.Index
		}
		if index < 0 || index >= maxChatToolChoices || seen[index] || call.Type != nil && call.Type != "function" && call.Type != "" {
			return errToolResponseInvalid
		}
		seen[index] = true
		current := state.calls[index]
		if current == nil {
			state.unnamed++
			current = &nativeTool{}
			state.calls[index] = current
		}
		if call.ID != "" {
			owner, exists := state.ids[call.ID]
			if current.id != "" && current.id != call.ID || exists && owner != index || !validNativeCallID(call.ID) {
				return t.policy.InvalidCall()
			}
			current.id = call.ID
			state.ids[call.ID] = index
		}
		if name := call.Function.Name; name != "" {
			if strings.TrimSpace(name) == "" || current.name != "" {
				return t.policy.InvalidCall()
			}
			if err := t.policy.CheckNative(name, len(state.calls)); err != nil {
				return err
			}
			current.name = name
			state.unnamed--
		} else if t.policy.Allowed != nil && (len(t.policy.Allowed) == 0 || len(state.calls) > 1 && !t.policy.Parallel) {
			return t.policy.CheckNative("", len(state.calls))
		}
		if len(call.Function.Arguments) > toolcompat.MaxCallBytes-current.args.Len() {
			return errToolResponseTooLarge
		}
		current.args.WriteString(call.Function.Arguments)
	}
	return nil
}

// Chat streams may split IDs, names and arguments across frames. Never send
// a successful terminal event for an invalid or incomplete call.
func (t *chatTools) completeNative(state *toolChoice) error {
	if state.truncated {
		return nil
	}
	if state.unnamed > 0 {
		return errToolResponseInvalid
	}
	for _, call := range state.calls {
		if call.id == "" {
			return t.policy.InvalidCall()
		}
		if err := t.policy.CheckArguments(call.name, call.args.String()); err != nil {
			return err
		}
	}
	return nil
}

// Ordinary auto answers stream as soon as a tool prefix is ruled out. With a
// mandatory choice, hold undecided text until a tool arrives or the choice
// finishes. A failed required call cannot leak a partial ordinary answer.
func (t *chatTools) update(choice *dto.ChatCompletionsStreamResponseChoice, refused bool) error {
	state := t.choices[choice.Index]
	if state == nil {
		state = &toolChoice{plain: len(t.policy.Allowed) == 0}
		t.choices[choice.Index] = state
	}
	reason := ""
	if choice.FinishReason != nil {
		reason = *choice.FinishReason
	}
	text := choice.Delta.GetContentString()
	// A refusal may precede or follow a buffered call in the same choice.
	// A subsequent ordinary finish must not restore that call.
	state.truncated = state.truncated || refused || truncatedToolCall(reason)
	if state.finished {
		if reason != "" || text != "" || len(choice.Delta.ToolCalls) > 0 || choice.Delta.GetReasoningContent() != "" {
			return errToolResponseInvalid
		}
		return nil
	}
	state.finished = reason != ""
	if len(choice.Delta.ToolCalls) > 0 && !state.truncated {
		if err := t.observeNativeCalls(state, choice.Delta.ToolCalls); err != nil {
			return err
		}
	}
	if state.finished {
		if !state.truncated && len(state.calls) != 0 && reason != "stop" && reason != "tool_calls" {
			return errToolResponseInvalid
		}
		if err := t.completeNative(state); err != nil {
			return err
		}
	}
	state.native = state.native || len(choice.Delta.ToolCalls) > 0 || refused
	if !state.plain && state.text.Len() == 0 {
		state.plain = !t.policy.PossiblePrefix(text[:min(len(text), toolcompat.MaxCallBytes)])
	}
	previous := state.text.Len()
	awaitingRequired := t.policy.Required && (!state.native || state.unnamed > 0)
	if !state.native && !state.plain || awaitingRequired {
		if len(text) > toolcompat.MaxCallBytes-t.buffered {
			return errToolResponseTooLarge
		}
		state.text.WriteString(text)
		t.buffered += len(text)
		text = ""
		state.plain = !t.policy.PossiblePrefix(state.text.String())
		if !state.finished && (!state.plain || t.policy.Required) {
			choice.Delta.Content = nil
			return nil
		}
	}
	t.buffered -= state.text.Len()
	defer state.text.Reset()
	if !state.native && (reason == "stop" || reason == "tool_calls") && (!state.plain || t.policy.Required) {
		calls, err := t.resolve(state.text.String())
		if err != nil {
			return err
		}
		if len(calls) > 0 {
			for j := range calls {
				calls[j].SetIndex(j)
			}
			choice.Delta.Content, choice.Delta.ToolCalls = nil, calls
			choice.FinishReason = common.GetPointer("tool_calls")
			return nil
		}
	}
	if previous > 0 {
		choice.Delta.SetContentString(state.text.String() + text)
	}
	return nil
}

func (t *chatTools) chunk(chunk *dto.ChatCompletionsStreamResponse, data string) (string, error) {
	if t == nil {
		return data, nil
	}
	changed := false
	for i := range chunk.Choices {
		choice := &chunk.Choices[i]
		raw := t.raw[i]
		original, finish := choice.Delta.Content, choice.FinishReason
		if err := t.update(choice, gjson.Get(raw, "delta.refusal").String() != ""); err != nil {
			return "", err
		}
		if t.toResponses || original == choice.Delta.Content && finish == choice.FinishReason {
			continue
		}
		var err error
		if choice.Delta.Content == nil {
			raw, err = sjson.Delete(raw, "delta.content")
		} else {
			raw, err = sjson.Set(raw, "delta.content", *choice.Delta.Content)
		}
		if err == nil && finish != choice.FinishReason {
			encoded, encodeErr := common.Marshal(choice.Delta.ToolCalls)
			if encodeErr != nil {
				return "", encodeErr
			}
			raw, err = sjson.SetRaw(raw, "delta.tool_calls", string(encoded))
			if err == nil {
				raw, err = sjson.Set(raw, "finish_reason", "tool_calls")
			}
		}
		if err != nil {
			return "", err
		}
		t.raw[i] = raw
		changed = true
	}
	if !changed {
		return data, nil
	}
	return sjson.SetRaw(data, "choices", "["+strings.Join(t.raw, ",")+"]")
}

// Some Chat upstreams emit [DONE] without a finish chunk. A bare EOF may
// be a truncated reply, so flush held content as text only in that case.
func (t *chatTools) tail(done bool) (*dto.ChatCompletionsStreamResponse, error) {
	if t == nil {
		return nil, nil
	}
	if len(t.choices) == 0 {
		return nil, errToolResponseInvalid
	}
	var indexes []int
	validNative := false
	for i, state := range t.choices {
		if len(state.calls) > 0 {
			if !state.finished {
				if !done {
					return nil, errToolResponseInvalid
				}
				if err := t.completeNative(state); err != nil {
					return nil, err
				}
			}
			validNative = validNative || !state.truncated
		}
		if !state.finished && !done && t.policy.Required && !state.native {
			return nil, errToolResponseInvalid
		}
		if !state.finished && (state.text.Len() > 0 || done && t.policy.Required && !state.native) {
			indexes = append(indexes, i)
		}
	}
	if validNative {
		t.policy.ValidCall()
	}
	if len(indexes) == 0 {
		return nil, nil
	}
	slices.Sort(indexes)
	chunk := &dto.ChatCompletionsStreamResponse{Object: "chat.completion.chunk"}
	for _, index := range indexes {
		choice := dto.ChatCompletionsStreamResponseChoice{Index: index}
		if done {
			choice.FinishReason = common.GetPointer("stop")
			if err := t.update(&choice, false); err != nil {
				return nil, err
			}
		} else {
			choice.Delta.SetContentString(t.choices[index].text.String())
		}
		chunk.Choices = append(chunk.Choices, choice)
	}
	return chunk, nil
}

func (t *chatTools) countEmulatedCalls(info *relaycommon.RelayInfo) {
	if t == nil {
		return
	}
	for _, name := range t.names {
		info.CountBillableToolCall(dto.BuildInCallFunctionCall, name)
	}
}
