package service

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// CapabilityAnswer is ephemeral. Only the resulting check counts can be
// retained. Tool turns expose names, never arguments, results or text.
type CapabilityAnswer struct {
	Model string
	Text  string
	Tools []string
}

// The byte cap alone permits deeply nested arrays and very wide lists of
// scalars. Bound both before gjson's recursive validation or Array expansion.
// This scan only budgets the work. Syntax is still checked by the parser.
func withinCapabilityJSONBudget[T string | []byte](data T) bool {
	const maxDepth = 128
	if len(data) <= maxDepth {
		return true
	}
	var counts [maxDepth]uint16
	depth := 0
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '"':
			for i++; i < len(data) && data[i] != '"'; i++ {
				if data[i] == '\\' {
					i++
				}
			}
		case '[', '{':
			if depth == maxDepth {
				return false
			}
			counts[depth] = 1
			depth++
		case ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth > 0 {
				counts[depth-1]++
				if counts[depth-1] > 4096 {
					return false
				}
			}
		}
	}
	return true
}

func capabilityToolArguments(raw string) bool {
	return withinCapabilityJSONBudget(raw) && gjson.Valid(raw) && gjson.Parse(raw).IsObject()
}

// DecodeCapabilityAnswer examines what was delivered to the client. Missing
// terminal events, incomplete turns and ambiguous shapes are not evidence.
func DecodeCapabilityAnswer(protocol string, data []byte, stream bool) (CapabilityAnswer, bool) {
	if len(data) == 0 || len(data) > 128<<10 || !utf8.Valid(data) {
		return CapabilityAnswer{}, false
	}
	frames, done := capabilityFrames(string(data), stream)
	if len(frames) == 0 {
		return CapabilityAnswer{}, false
	}
	var answer CapabilityAnswer
	var ok bool
	switch protocol {
	case "chat":
		if stream && !done {
			return CapabilityAnswer{}, false
		}
		answer, ok = capabilityChatAnswer(frames, stream)
	case "claude":
		answer, ok = capabilityClaudeAnswer(frames, stream)
	case "gemini":
		answer, ok = capabilityGeminiAnswer(frames)
	case "responses":
		answer, ok = capabilityResponsesAnswer(frames, stream)
	}
	if !ok {
		return CapabilityAnswer{}, false
	}
	for _, frame := range frames {
		model := frame.Get("model")
		switch protocol {
		case "claude":
			if stream {
				model = frame.Get("message.model")
			}
		case "gemini":
			model = frame.Get("modelVersion")
		case "responses":
			if stream {
				model = frame.Get("response.model")
			}
		}
		if model.Type == gjson.Null {
			continue
		}
		if model.Type != gjson.String || len(model.Str) > 255 || (answer.Model != "" && model.Str != "" && model.Str != answer.Model) {
			return CapabilityAnswer{}, false
		}
		if answer.Model == "" && model.Str != "" {
			answer.Model = strings.Clone(model.Str)
		}
	}
	if len(answer.Tools) > 0 {
		for i, name := range answer.Tools {
			if strings.TrimSpace(name) == "" || len(name) > 256 {
				return CapabilityAnswer{}, false
			}
			answer.Tools[i] = strings.Clone(name)
		}
		answer.Text = ""
		return answer, true
	}
	// Some gateways expose thinking as markup in a text field.
	if strings.TrimSpace(answer.Text) == "" || strings.Contains(strings.ToLower(answer.Text), "<think") {
		return CapabilityAnswer{}, false
	}
	return answer, true
}

// CapabilityResponseObject validates an upstream envelope independently
// of visible content. An incomplete probe may still report excessive usage.
func CapabilityResponseObject(raw string) (gjson.Result, bool) {
	if len(raw) > 128<<10 || !withinCapabilityJSONBudget(raw) || !gjson.Valid(raw) {
		return gjson.Result{}, false
	}
	frame := gjson.Parse(raw)
	return frame, frame.IsObject() && frame.Get("error").Type == gjson.Null
}

func capabilityFrames(raw string, stream bool) ([]gjson.Result, bool) {
	if !stream {
		frame, ok := CapabilityResponseObject(raw)
		if !ok {
			return nil, false
		}
		return []gjson.Result{frame}, false
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasSuffix(raw, "\n\n") {
		return nil, false
	}
	var frames []gjson.Result
	var done bool
	var id string
	for record := range strings.SplitSeq(raw, "\n\n") {
		var event string
		var parts []string
		for line := range strings.SplitSeq(record, "\n") {
			if line == "" || strings.HasPrefix(line, ":") {
				continue
			}
			field, value, ok := strings.Cut(line, ":")
			if !ok {
				return nil, false
			}
			switch field {
			case "event":
				event = strings.TrimSpace(value)
			case "data":
				if len(parts) >= 256 {
					return nil, false
				}
				parts = append(parts, strings.TrimPrefix(value, " "))
			case "id", "retry":
			default:
				return nil, false
			}
		}
		if len(parts) == 0 && event == "" {
			continue
		}
		if done || event == "error" {
			return nil, false
		}
		payload := strings.TrimSpace(strings.Join(parts, "\n"))
		if payload == "[DONE]" {
			done = true
			continue
		}
		if len(frames) >= 2048 || !withinCapabilityJSONBudget(payload) || !gjson.Valid(payload) {
			return nil, false
		}
		frame := gjson.Parse(payload)
		if !frame.IsObject() || frame.Get("error").Type != gjson.Null || (event != "" && event != "message" && event != frame.Get("type").String()) {
			return nil, false
		}
		current := frame.Get("id").String()
		if current == "" {
			current = frame.Get("response.id").String()
		}
		if current == "" {
			current = frame.Get("responseId").String()
		}
		if current != "" {
			if id != "" && current != id {
				return nil, false
			}
			id = current
		}
		frames = append(frames, frame)
	}
	return frames, done
}

func capabilityChatAnswer(frames []gjson.Result, stream bool) (CapabilityAnswer, bool) {
	var answer CapabilityAnswer
	var text strings.Builder
	var calls capabilityFunctionCalls
	var finish string
	var legacy bool
	for _, frame := range frames {
		choices := frame.Get("choices")
		if !choices.IsArray() {
			return answer, false
		}
		choice := choices.Get("0")
		if stream && !choice.Exists() && frame.Get("usage").IsObject() {
			continue
		}
		if finish != "" || !choice.IsObject() || choices.Get("1").Exists() {
			return answer, false
		}
		if idx := choice.Get("index"); idx.Exists() && idx.Raw != "0" {
			return answer, false
		}
		msg := choice.Get("message")
		if stream {
			msg = choice.Get("delta")
		}
		if !msg.IsObject() || msg.Get("refusal").Type != gjson.Null || msg.Get("audio").Type != gjson.Null {
			return answer, false
		}
		if role := msg.Get("role"); role.Exists() && role.String() != "assistant" {
			return answer, false
		}
		if content := msg.Get("content"); content.Type != gjson.Null {
			if content.Type != gjson.String {
				return answer, false
			}
			text.WriteString(content.String())
		}
		tools := msg.Get("tool_calls")
		legacyCall := msg.Get("function_call")
		if legacyCall.Type != gjson.Null {
			if tools.Type != gjson.Null || (!legacy && len(calls.names) > 0) {
				return answer, false
			}
			legacy = true
			if !calls.add(legacyCall, 0) {
				return answer, false
			}
		}
		if tools.Type != gjson.Null {
			if legacy || !tools.IsArray() {
				return answer, false
			}
			for index, call := range tools.Array() {
				if stream {
					n, err := strconv.Atoi(call.Get("index").Raw)
					if err != nil {
						return answer, false
					}
					index = n
				}
				if kind := call.Get("type"); kind.Exists() && kind.String() != "function" {
					return answer, false
				}
				if !calls.add(call.Get("function"), index) {
					return answer, false
				}
			}
		}
		finish = choice.Get("finish_reason").String()
	}
	if len(calls.names) == 0 {
		answer.Text = text.String()
		return answer, finish == "stop"
	}
	for _, arg := range calls.arguments {
		if !capabilityToolArguments(arg.String()) {
			return answer, false
		}
	}
	answer.Tools = calls.names
	return answer, legacy && finish == "function_call" || !legacy && finish == "tool_calls"
}

// Tool arguments may span chunks and multiple parallel calls may interleave.
// A truncated call does not count as a successful tool selection.
type capabilityFunctionCalls struct {
	names     []string
	arguments []*strings.Builder
}

func (a *capabilityFunctionCalls) add(fn gjson.Result, index int) bool {
	if index < 0 || index > len(a.names) || !fn.IsObject() {
		return false
	}
	name := fn.Get("name")
	if index == len(a.names) {
		if name.Type != gjson.String {
			return false
		}
		a.names = append(a.names, name.String())
		a.arguments = append(a.arguments, &strings.Builder{})
	} else if name.Exists() && name.String() != "" && name.String() != a.names[index] {
		return false
	}
	if arg := fn.Get("arguments"); arg.Exists() {
		if arg.Type != gjson.String {
			return false
		}
		a.arguments[index].WriteString(arg.String())
	}
	return true
}

func capabilityGeminiAnswer(frames []gjson.Result) (CapabilityAnswer, bool) {
	var answer CapabilityAnswer
	var text strings.Builder
	finished := false
	for _, frame := range frames {
		if frame.Get("promptFeedback.blockReason").Exists() {
			return answer, false
		}
		candidates := frame.Get("candidates")
		if !candidates.Exists() && frame.Get("usageMetadata").IsObject() {
			continue
		}
		item := candidates.Get("0")
		if !candidates.IsArray() || !item.IsObject() || candidates.Get("1").Exists() || finished {
			return answer, false
		}
		if idx := item.Get("index"); idx.Exists() && idx.Raw != "0" {
			return answer, false
		}
		if role := item.Get("content.role"); role.Exists() && role.String() != "model" {
			return answer, false
		}
		if item.Get(`safetyRatings.#(blocked==true)`).Exists() || (item.Get("content.parts").Exists() && !item.Get("content.parts").IsArray()) {
			return answer, false
		}
		for _, part := range item.Get("content.parts").Array() {
			if part.Get("functionResponse").Exists() || part.Get("inlineData").Exists() {
				return answer, false
			}
			switch {
			case part.Get("thought").Bool():
			case part.Get("functionCall.name").Type == gjson.String && part.Get("functionCall.args").IsObject():
				answer.Tools = append(answer.Tools, part.Get("functionCall.name").String())
			case part.Get("text").Type == gjson.String:
				text.WriteString(part.Get("text").String())
			default:
				return answer, false
			}
		}
		if reason := item.Get("finishReason").String(); reason != "" {
			if reason != "STOP" {
				return answer, false
			}
			finished = true
		}
	}
	answer.Text = text.String()
	return answer, finished
}

func capabilityClaudeAnswer(frames []gjson.Result, stream bool) (CapabilityAnswer, bool) {
	var answer CapabilityAnswer
	var text, partial strings.Builder
	var reason string
	var blocks []gjson.Result
	if stream {
		var active string
		started, stopped := false, false
		index := 0
		for _, frame := range frames {
			event := frame.Get("type").String()
			if event == "ping" {
				continue
			}
			if stopped || (!started && event != "message_start") || (reason != "" && event != "message_stop") {
				return answer, false
			}
			switch event {
			case "message_start":
				msg := frame.Get("message")
				content := msg.Get("content")
				if started || !msg.IsObject() || msg.Get("role").String() != "assistant" || (content.Exists() && (!content.IsArray() || content.Get("0").Exists())) {
					return answer, false
				}
				started = true
			case "content_block_start":
				block := frame.Get("content_block")
				if active != "" || frame.Get("index").Raw != strconv.Itoa(index) || block.Get("type").String() == "" {
					return answer, false
				}
				active = block.Get("type").String()
				blocks = append(blocks, block)
				partial.Reset()
			case "content_block_delta":
				if active == "" || frame.Get("index").Raw != strconv.Itoa(index) {
					return answer, false
				}
				delta := frame.Get("delta")
				kind := delta.Get("type").String()
				switch {
				case active == "text" && kind == "text_delta" && delta.Get("text").Type == gjson.String:
					partial.WriteString(delta.Get("text").String())
				case active == "tool_use" && kind == "input_json_delta" && delta.Get("partial_json").Type == gjson.String:
					partial.WriteString(delta.Get("partial_json").String())
				case active == "thinking" && (kind == "thinking_delta" || kind == "signature_delta"):
				default:
					return answer, false
				}
			case "content_block_stop":
				if active == "" || frame.Get("index").Raw != strconv.Itoa(index) {
					return answer, false
				}
				if active == "text" {
					text.WriteString(blocks[index].Get("text").String())
					text.WriteString(partial.String())
				}
				if active == "tool_use" && partial.Len() > 0 && !capabilityToolArguments(partial.String()) {
					return answer, false
				}
				index++
				active = ""
			case "message_delta":
				if active != "" {
					return answer, false
				}
				reason = frame.Get("delta.stop_reason").String()
			case "message_stop":
				if reason == "" || active != "" {
					return answer, false
				}
				stopped = true
			default:
				return answer, false
			}
		}
		if !stopped {
			return answer, false
		}
	} else {
		msg := frames[0]
		if kind := msg.Get("type"); kind.Exists() && kind.String() != "message" {
			return answer, false
		}
		if role := msg.Get("role"); role.Exists() && role.String() != "assistant" {
			return answer, false
		}
		if !msg.Get("content").IsArray() {
			return answer, false
		}
		blocks = msg.Get("content").Array()
		reason = msg.Get("stop_reason").String()
	}
	for _, block := range blocks {
		switch block.Get("type").String() {
		case "text":
			if block.Get("text").Type != gjson.String {
				return answer, false
			}
			if !stream {
				text.WriteString(block.Get("text").String())
			}
		case "thinking", "redacted_thinking":
		case "tool_use":
			if block.Get("name").Type != gjson.String || !block.Get("input").IsObject() {
				return answer, false
			}
			answer.Tools = append(answer.Tools, block.Get("name").String())
		default:
			return answer, false
		}
	}
	if len(answer.Tools) > 0 {
		return answer, reason == "tool_use"
	}
	answer.Text = text.String()
	return answer, reason == "end_turn" || reason == "stop_sequence"
}

func capabilityResponsesAnswer(frames []gjson.Result, stream bool) (CapabilityAnswer, bool) {
	var answer CapabilityAnswer
	var text strings.Builder
	resp := frames[0]
	var streamedText string
	var tool bool
	if stream {
		// The terminal response repeats complete output items. Prefer it over
		// deltas and *.done snapshots, and never concatenate the three.
		resp = gjson.Result{}
		var itemID string
		for i, frame := range frames {
			kind := frame.Get("type").String()
			switch kind {
			case "response.completed", "response.done":
				if i != len(frames)-1 {
					return answer, false
				}
				resp = frame.Get("response")
			case "response.output_text.delta":
				if frame.Get("delta").Type != gjson.String {
					return answer, false
				}
				if id := frame.Get("item_id").String(); id != "" {
					if itemID != "" && id != itemID {
						return answer, false
					}
					itemID = id
				}
				text.WriteString(frame.Get("delta").String())
			case "response.output_item.added", "response.output_item.done":
				switch frame.Get("item.type").String() {
				case "message", "reasoning":
				case "function_call":
					tool = true
				default:
					return answer, false
				}
			case "response.function_call_arguments.delta", "response.function_call_arguments.done":
				tool = true
			case "response.created", "response.in_progress", "response.content_part.added", "response.content_part.done",
				"response.output_text.done", "response.output_text.annotation.added":
				if frame.Get("part.type").String() == "refusal" {
					return answer, false
				}
			default:
				if !strings.HasPrefix(kind, "response.reasoning_") {
					return answer, false
				}
			}
		}
		if !resp.IsObject() || resp.Get("status").String() != "completed" || resp.Get("error").Type != gjson.Null || resp.Get("incomplete_details").Type != gjson.Null {
			return answer, false
		}
		streamedText = text.String()
		if !resp.Get("output").Exists() {
			answer.Text = streamedText
			return answer, !tool
		}
		text.Reset()
	}
	if resp.Get("status").String() != "completed" || !resp.Get("output").IsArray() || resp.Get("incomplete_details").Type != gjson.Null {
		return answer, false
	}
	seenMessage := false
	for _, item := range resp.Get("output").Array() {
		if status := item.Get("status"); status.Exists() && status.String() != "completed" {
			return answer, false
		}
		switch item.Get("type").String() {
		case "reasoning":
		case "message":
			if seenMessage || !item.Get("content").IsArray() {
				return answer, false
			}
			if role := item.Get("role"); role.Exists() && role.String() != "assistant" {
				return answer, false
			}
			seenMessage = true
			for _, part := range item.Get("content").Array() {
				if part.Get("type").String() != "output_text" || part.Get("text").Type != gjson.String {
					return answer, false
				}
				text.WriteString(part.Get("text").String())
			}
		case "function_call":
			args := item.Get("arguments")
			if item.Get("name").Type != gjson.String || args.Type != gjson.String || !capabilityToolArguments(args.String()) {
				return answer, false
			}
			answer.Tools = append(answer.Tools, item.Get("name").String())
		default:
			return answer, false
		}
	}
	answer.Text = text.String()
	return answer, (!tool || len(answer.Tools) > 0) && (streamedText == "" || streamedText == answer.Text)
}
