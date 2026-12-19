package channel

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

// Only the synthetic verification turn supplies messages and tool definitions.
// A channel check may also have provider routing and generation overrides.
func (p toolProbe) nativePayload(probe *dto.GeneralOpenAIRequest) ([]byte, error) {
	fields := make(map[string]any)
	if p.check != nil {
		for key, value := range p.check.fields {
			switch key {
			case "messages", "input", "contents", "system", "instructions", "systemInstruction", "system_instruction",
				"user", "metadata", "previous_response_id", "conversation", "cachedContent", "cached_content",
				"tools", "tool_choice", "toolConfig", "tool_config", "parallel_tool_calls",
				"max_tokens", "max_completion_tokens", "max_output_tokens", "generationConfig", "generation_config":
				continue
			}
			fields[key] = value
		}
	}
	limit := probe.MaxTokens
	if limit == nil {
		limit = probe.MaxCompletionTokens
	}
	var user, system string
	for _, msg := range probe.Messages {
		if msg.Role == "user" {
			user = msg.StringContent()
		} else if msg.Role == "system" || msg.Role == "developer" {
			system = msg.StringContent()
		}
	}
	if p.format != types.RelayFormatGemini {
		fields["model"], fields["stream"] = probe.Model, p.stream
	}
	switch p.format {
	case types.RelayFormatOpenAIResponses:
		fields["max_output_tokens"] = limit
		fields["input"] = []map[string]string{{"role": "user", "content": user}}
		if system != "" {
			fields["instructions"] = system
		}
		if len(probe.Tools) != 0 {
			fn := probe.Tools[0].Function
			fields["tools"] = []map[string]any{{"type": "function", "name": fn.Name, "description": fn.Description, "parameters": fn.Parameters}}
			if probe.ToolChoice == "required" {
				fields["tool_choice"] = "required"
			}
		}
	case types.RelayFormatClaude:
		fields["max_tokens"] = limit
		fields["messages"] = []dto.ClaudeMessage{{Role: "user", Content: user}}
		if system != "" {
			fields["system"] = system
		}
		if len(probe.Tools) != 0 {
			fn := probe.Tools[0].Function
			fields["tools"] = []dto.Tool{{Name: fn.Name, Description: fn.Description, InputSchema: fn.Parameters}}
			if probe.ToolChoice == "required" {
				fields["tool_choice"] = map[string]string{"type": "any"}
			}
		}
	case types.RelayFormatGemini:
		// Model and streaming mode are encoded in the Gemini URL.
		var generation map[string]json.RawMessage
		if p.check != nil {
			raw := p.check.fields["generationConfig"]
			if raw == nil {
				raw = p.check.fields["generation_config"]
			}
			if len(raw) > 0 {
				if err := common.Unmarshal(raw, &generation); err != nil {
					return nil, err
				}
			}
		}
		if generation == nil {
			generation = make(map[string]json.RawMessage)
		}
		delete(generation, "max_output_tokens")
		maxTokens, err := common.Marshal(limit)
		if err != nil {
			return nil, err
		}
		generation["maxOutputTokens"] = maxTokens
		fields["generationConfig"] = generation
		fields["contents"] = []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: user}}}}
		if system != "" {
			fields["systemInstruction"] = dto.GeminiChatContent{Parts: []dto.GeminiPart{{Text: system}}}
		}
		if len(probe.Tools) != 0 {
			fn := probe.Tools[0].Function
			fields["tools"] = []dto.GeminiChatTool{{FunctionDeclarations: []dto.GeminiFunctionDeclaration{
				{Name: fn.Name, Description: fn.Description, Parameters: fn.Parameters},
			}}}
			if probe.ToolChoice == "required" {
				fields["toolConfig"] = map[string]any{"functionCallingConfig": map[string]string{"mode": "ANY"}}
			}
		}
	default:
		return nil, errors.New("unsupported native tool probe format")
	}
	return common.Marshal(fields)
}

type nativeProbeReply struct {
	call      dto.ToolCallResponse
	callIndex int64
	args      strings.Builder
	text      strings.Builder
	complete  bool
	rejected  bool
	generated bool
}

func (p toolProbe) readNativeReply(resp *http.Response) (dto.ToolCallResponse, string, bool) {
	defer resp.Body.Close()
	var reply nativeProbeReply
	reader := &io.LimitedReader{R: resp.Body, N: maxProbeBytes + 1}
	buffered := bufio.NewReader(reader)
	first, _ := buffered.Peek(1)
	if !p.stream || resp.StatusCode != http.StatusOK || string(first) == "{" {
		body, err := io.ReadAll(buffered)
		if err != nil || reader.N == 0 {
			return dto.ToolCallResponse{}, "", false
		}
		if resp.StatusCode != http.StatusOK {
			return dto.ToolCallResponse{}, "", toolcompat.ClassifyRejection(resp.StatusCode, body) == toolcompat.RejectFunctions
		}
		if !reply.consume(p.format, string(body), false) || p.stream && !reply.rejected {
			return dto.ToolCallResponse{}, "", false
		}
	} else {
		scanner := bufio.NewScanner(buffered)
		scanner.Buffer(nil, maxProbeBytes)
		for scanner.Scan() {
			data, ok := strings.CutPrefix(scanner.Text(), "data:")
			if !ok {
				continue
			}
			data = strings.TrimSpace(data)
			if data == "[DONE]" {
				break
			}
			if p.check != nil && p.check.firstEvent.IsZero() {
				p.check.firstEvent = time.Now()
			}
			if !reply.consume(p.format, data, true) {
				return dto.ToolCallResponse{}, "", false
			}
			if reply.complete || reply.rejected {
				break
			}
		}
		if scanner.Err() != nil || reader.N == 0 {
			return dto.ToolCallResponse{}, "", false
		}
	}
	if reply.rejected {
		return dto.ToolCallResponse{}, "", true
	}
	if !reply.complete || reply.call.ID == "" && reply.text.Len() == 0 {
		return dto.ToolCallResponse{}, "", false
	}
	if reply.args.Len() != 0 {
		reply.call.Function.Arguments = reply.args.String()
	}
	if reply.call.ID != "" {
		args := reply.call.Function.Arguments
		if !gjson.Parse(args).IsObject() || common.UnmarshalJsonStr(args, &struct{}{}) != nil {
			return dto.ToolCallResponse{}, "", false
		}
	}
	return reply.call, reply.text.String(), true
}

// Validate before inspecting individual fields. Walk arrays without allocating
// a DTO per element for an unexpected response containing many empty objects.
func (r *nativeProbeReply) consume(format types.RelayFormat, data string, stream bool) bool {
	if common.UnmarshalJsonStr(data, &struct{}{}) != nil {
		return false
	}
	frame := gjson.Parse(data)
	if !frame.IsObject() {
		return false
	}
	kind := frame.Get("type").Str
	if nested := frame.Get("response"); nested.Get("error").Type != gjson.Null {
		// A gateway may meter the outer event and nest only the error.
		if toolcompat.HasGenerationEvidence([]byte(data)) {
			return false
		}
		frame = nested
	}
	if frame.Get("error").Type != gjson.Null || kind == "error" || kind == "response.error" || kind == "response.failed" {
		// A late stream failure does not prove that the provider rejected
		// the request before generation. Don't fund a prompt retry for it.
		if r.generated {
			return false
		}
		r.rejected = toolcompat.ClassifyRejection(http.StatusBadRequest, []byte(frame.Raw)) == toolcompat.RejectFunctions
		return r.rejected
	}
	if stream && !r.generated {
		r.generated = kind == "message_start" || strings.HasPrefix(kind, "response.output_") ||
			strings.HasPrefix(kind, "response.reasoning") || toolcompat.HasGenerationEvidence([]byte(data))
	}
	switch format {
	case types.RelayFormatOpenAIResponses:
		return r.responses(frame, kind, stream)
	case types.RelayFormatClaude:
		return r.claude(frame, kind, stream)
	case types.RelayFormatGemini:
		return r.gemini(frame)
	}
	return false
}

func (r *nativeProbeReply) function(id, name, args string, index int64) bool {
	if r.call.ID != "" || id == "" || name == "" {
		return false
	}
	r.callIndex = index
	r.call = dto.ToolCallResponse{ID: id, Type: "function", Function: dto.FunctionResponse{Name: name, Arguments: args}}
	return true
}

// GeminiPartFunctionCall uses the same aliases as GeminiPart.UnmarshalJSON.
// Reject duplicate declarations before the probe and relay can disagree on
// the function a client is being asked to invoke.
func GeminiPartFunctionCall(part gjson.Result) (gjson.Result, bool) {
	var call gjson.Result
	valid := true
	part.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "functionCall", "function_call":
			valid = !call.Exists()
			call = value
		default:
			valid = !strings.EqualFold(key.Str, "functionCall") && !strings.EqualFold(key.Str, "function_call")
		}
		return valid
	})
	return call, valid
}

// GeminiHasTextAttribution reports whether a reply contains sourced text
// that must not be interpreted as instructions to execute a function.
func GeminiHasTextAttribution(candidate gjson.Result) bool {
	return candidate.Get("citationMetadata").Type != gjson.Null || candidate.Get("groundingMetadata").Type != gjson.Null ||
		candidate.Get("citation_metadata").Type != gjson.Null || candidate.Get("grounding_metadata").Type != gjson.Null
}

func (r *nativeProbeReply) gemini(frame gjson.Result) bool {
	if frame.Get("promptFeedback.blockReason").Str != "" || frame.Get("candidates.1").Exists() {
		return false
	}
	candidate := frame.Get("candidates.0")
	if candidate.Get("index").Int() != 0 || GeminiHasTextAttribution(candidate) {
		return false
	}
	switch candidate.Get("finishReason").Str {
	case "STOP":
		r.complete = true
	case "", "FINISH_REASON_UNSPECIFIED":
	default:
		return false
	}
	valid := true
	candidate.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
		if part.Get("thought").Bool() {
			return true
		}
		call, ok := GeminiPartFunctionCall(part)
		if !ok {
			valid = false
			return false
		}
		if call.Exists() {
			id := call.Get("id").Str
			if id == "" {
				id = "probe" // Older Gemini versions do not return a call ID.
			}
			valid = call.Get("args").IsObject() && r.function(id, call.Get("name").Str, call.Get("args").Raw, 0)
			return valid
		}
		r.text.WriteString(part.Get("text").Str)
		return true
	})
	return valid
}

func (r *nativeProbeReply) claude(frame gjson.Result, kind string, stream bool) bool {
	reason := frame.Get("stop_reason").Str
	if stream {
		reason = frame.Get("delta.stop_reason").Str
	}
	switch reason {
	case "tool_use", "end_turn", "stop_sequence":
	case "":
		if !stream {
			return false
		}
	default:
		return false
	}
	if !stream {
		r.complete = true
		valid := true
		frame.Get("content").ForEach(func(_, block gjson.Result) bool {
			valid = r.claudeBlock(block, 0)
			return valid
		})
		return valid
	}
	switch kind {
	case "content_block_start":
		return r.claudeBlock(frame.Get("content_block"), frame.Get("index").Int())
	case "content_block_delta":
		switch frame.Get("delta.type").Str {
		case "text_delta":
			r.text.WriteString(frame.Get("delta.text").Str)
		case "input_json_delta":
			if r.call.ID == "" || frame.Get("index").Int() != r.callIndex {
				return false
			}
			r.args.WriteString(frame.Get("delta.partial_json").Str)
		}
	case "message_stop":
		r.complete = true
	}
	return true
}

func (r *nativeProbeReply) claudeBlock(block gjson.Result, index int64) bool {
	switch block.Get("type").Str {
	case "text":
		r.text.WriteString(block.Get("text").Str)
	case "tool_use":
		return r.function(block.Get("id").Str, block.Get("name").Str, block.Get("input").Raw, index)
	}
	return true
}

func (r *nativeProbeReply) responses(frame gjson.Result, kind string, stream bool) bool {
	if !stream || kind == "response.completed" || kind == "response.done" {
		if stream {
			frame = frame.Get("response")
		}
		if status := frame.Get("status").Str; status != "completed" && (!stream || status != "") {
			return false
		}
		r.complete = true
		if !frame.Get("output.0").Exists() {
			return true
		}
		// A terminal snapshot repeats the earlier delta sequence.
		r.call = dto.ToolCallResponse{}
		r.args.Reset()
		r.text.Reset()
		valid := true
		frame.Get("output").ForEach(func(_, item gjson.Result) bool {
			valid = r.responseItem(item, 0)
			return valid
		})
		return valid
	}
	index := frame.Get("output_index").Int()
	switch kind {
	case "response.incomplete", "response.cancelled", "response.canceled", "response.refusal.delta", "response.refusal.done":
		return false
	case "response.output_item.added", "response.output_item.done":
		item := frame.Get("item")
		if kind == "response.output_item.done" {
			switch item.Get("type").Str {
			case "function_call":
				if r.call.ID != "" && r.callIndex != index {
					return false
				}
				r.call = dto.ToolCallResponse{}
				r.args.Reset()
			case "message":
				r.text.Reset()
			}
		}
		return r.responseItem(item, index)
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		if r.call.ID == "" || r.callIndex != index {
			return false
		}
		if kind == "response.function_call_arguments.done" {
			r.args.Reset()
			r.args.WriteString(frame.Get("arguments").Str)
		} else {
			r.args.WriteString(frame.Get("delta").Str)
		}
	case "response.output_text.delta":
		r.text.WriteString(frame.Get("delta").Str)
	case "response.output_text.done":
		r.text.Reset()
		r.text.WriteString(frame.Get("text").Str)
	}
	return true
}

func (r *nativeProbeReply) responseItem(item gjson.Result, index int64) bool {
	switch item.Get("status").Str {
	case "", "completed", "in_progress":
	default:
		return false
	}
	switch item.Get("type").Str {
	case "function_call":
		id := item.Get("call_id").Str
		if id == "" {
			id = item.Get("id").Str
		}
		return r.function(id, item.Get("name").Str, item.Get("arguments").String(), index)
	case "message":
		valid := true
		item.Get("content").ForEach(func(_, part gjson.Result) bool {
			if part.Get("type").Str == "refusal" {
				valid = false
				return false
			}
			if part.Get("type").Str == "output_text" {
				r.text.WriteString(part.Get("text").Str)
			}
			return true
		})
		return valid
	}
	return true
}
