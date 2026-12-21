package toolcompat

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unsafe"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const maxNativeTools = 1024

var ErrUnsupportedClientToolSearch = errors.New("this channel cannot preserve Responses client tool_search during protocol conversion")

// CheckResponsesToolConversion protects declarations and history that a
// cross-protocol converter would discard. Even a completed empty search
// carries a call ID on a continuation. Native requests keep their own policy.
func CheckResponsesToolConversion(req *dto.OpenAIResponsesRequest) error {
	if hasClientSearch(req.Tools, false) || hasClientSearch(req.Input, true) {
		return ErrUnsupportedClientToolSearch
	}
	if HasAdditionalTools(req.Input) {
		return ErrUnsupportedAdditionalTools
	}
	return nil
}

func hasClientSearch(data []byte, history bool) bool {
	if !bytes.Contains(data, []byte("tool_search")) && !bytes.Contains(data, []byte(`\u`)) {
		return false
	}
	items := responseJSON(data)
	if !items.IsArray() {
		return false
	}
	found := false
	items.ForEach(func(_, item gjson.Result) bool {
		kind := item.Get("type").Str
		if history {
			if kind != "tool_search_call" && kind != "tool_search_output" || strings.TrimSpace(item.Get("call_id").Str) == "" {
				return true
			}
		} else if kind != "tool_search" {
			return true
		}
		found = item.Get("execution").Str == "client"
		return !found
	})
	return found
}

// NativeFunctions extracts just the function contract from the final wire
// payload. Never round-trip a native conversation through Chat: that would
// lose provider fields, reasoning signatures and multimodal history. A nil
// contract bypasses adaptation. The bool identifies prior emulated results.
func NativeFunctions(format types.RelayFormat, data []byte, stream bool) (*dto.GeneralOpenAIRequest, bool) {
	var history string
	switch format {
	case types.RelayFormatOpenAIResponses:
		// NativePrompt can only replace the top-level catalog. Extracting
		// just that subset would leave scoped tools on the wire alongside
		// an emulation prompt, or deny later calls on a result turn.
		if (bytes.Contains(data, []byte("additional_tools")) || bytes.Contains(data, []byte("tool_search_output")) ||
			bytes.Contains(data, []byte(`\u`))) && additionalTools(responseJSON(data).Get("input"), nil) {
			return nil, false
		}
		history = `"function_call_output"`
	case types.RelayFormatClaude:
		history = `"tool_result"`
	case types.RelayFormatGemini:
		history = `"functionResponse"`
	default:
		return nil, false
	}
	mayHaveResult := bytes.Contains(data, []byte(history))
	if !mayHaveResult && !bytes.Contains(data, []byte(`"tools"`)) {
		return nil, false
	}
	tools := gjson.GetBytes(data, "tools")
	if len(tools.Raw) > maxPromptToolBytes {
		return nil, false
	}
	if format == types.RelayFormatGemini && tools.IsObject() {
		// GeminiChatRequest.GetTools accepts a single object too. Normalize
		// just this bounded contract, leaving the actual wire body untouched.
		tools = gjson.Parse("[" + tools.Raw + "]")
	}
	if !tools.IsArray() && tools.Type != gjson.Null {
		return nil, false
	}
	var hasResult, emulated bool
	if mayHaveResult {
		hasResult, emulated = nativeToolHistory(format, data)
	}
	if !hasResult && !tools.Get("0").Exists() {
		return nil, false
	}
	chat := &dto.GeneralOpenAIRequest{Stream: &stream}
	if format != types.RelayFormatGemini {
		chat.Model = gjson.GetBytes(data, "model").Str
		stream = gjson.GetBytes(data, "stream").Bool()
	}
	// Provider-hosted tools, structured output and opaque cached tools
	// must stay on the original path even when added by parameter overrides.
	switch format {
	case types.RelayFormatOpenAIResponses:
		if f := gjson.GetBytes(data, "text.format"); f.Type != gjson.Null && f.Get("type").Str != "text" ||
			gjson.GetBytes(data, "prompt").Type != gjson.Null || gjson.GetBytes(data, "background").Bool() {
			return nil, false
		}
		// A provider can resolve a forced tool from an earlier turn. A
		// history-only Chat contract would reject it as undeclared.
		if !emulated && !tools.Get("0").Exists() && inheritsResponseTools(gjson.GetBytes(data, "previous_response_id").Str, gjson.GetBytes(data, "conversation"), gjson.Result{}) {
			return nil, false
		}
		if choice := gjson.GetBytes(data, "tool_choice"); choice.Type != gjson.Null && (len(choice.Raw) > 64<<10 || !unambiguousArguments(choice, 0) || common.UnmarshalJsonStr(choice.Raw, &chat.ToolChoice) != nil) {
			return nil, false
		}
		if parallel := gjson.GetBytes(data, "parallel_tool_calls"); parallel.Type != gjson.Null {
			chat.ParallelTooCalls = common.GetPointer(parallel.Bool())
		}
	case types.RelayFormatClaude:
		if gjson.GetBytes(data, "output_config.format").Type != gjson.Null || gjson.GetBytes(data, "output_format").Type != gjson.Null ||
			gjson.GetBytes(data, "mcp_servers.0").Exists() {
			return nil, false
		}
		if choice := gjson.GetBytes(data, "tool_choice"); choice.Type != gjson.Null {
			switch kind := choice.Get("type").Str; kind {
			case "auto", "none":
				chat.ToolChoice = kind
			case "any":
				chat.ToolChoice = "required"
			case "tool":
				chat.ToolChoice = map[string]any{"type": "function", "name": choice.Get("name").Str}
			default:
				return nil, false
			}
			if disabled := choice.Get("disable_parallel_tool_use"); disabled.Type != gjson.Null {
				chat.ParallelTooCalls = common.GetPointer(!disabled.Bool())
			}
		}
	case types.RelayFormatGemini:
		gen := gjson.GetBytes(data, "generationConfig")
		if mime := gen.Get("responseMimeType").Str; mime != "" && !strings.EqualFold(mime, "text/plain") ||
			gen.Get("responseSchema").Type != gjson.Null || gen.Get("responseJsonSchema").Type != gjson.Null ||
			gjson.GetBytes(data, "cachedContent").Str != "" {
			return nil, false
		}
	}

	valid := true
	tools.ForEach(func(_, tool gjson.Result) bool {
		switch format {
		case types.RelayFormatOpenAIResponses:
			valid = tool.Get("type").Str == "function" && CheckResponseValues(tool) == nil &&
				unambiguousArguments(tool, 0) && appendFunction(chat, tool, "parameters")
		case types.RelayFormatClaude:
			kind := tool.Get("type")
			valid = (kind.Type == gjson.Null || kind.Str == "custom") && !tool.Get("allowed_callers.0").Exists() && !tool.Get("defer_loading").Bool() && appendFunction(chat, tool, "input_schema")
		case types.RelayFormatGemini:
			fieldName := "functionDeclarations"
			if !tool.Get(fieldName).Exists() {
				fieldName = "function_declarations"
			}
			decls := tool.Get(fieldName)
			valid = decls.IsArray()
			tool.ForEach(func(field, value gjson.Result) bool {
				valid = valid && (field.Str == fieldName || value.Type == gjson.Null)
				return valid
			})
			if valid {
				decls.ForEach(func(_, decl gjson.Result) bool {
					schema := "parameters"
					if decl.Get("parametersJsonSchema").Type != gjson.Null {
						schema = "parametersJsonSchema"
					} else if decl.Get("parameters_json_schema").Type != gjson.Null {
						schema = "parameters_json_schema"
					}
					valid = appendFunction(chat, decl, schema)
					return valid
				})
			}
		}
		return valid
	})
	if !valid || !hasResult && len(chat.Tools) == 0 {
		return nil, false
	}
	if format == types.RelayFormatGemini {
		// Parameter overrides run after DTO normalization. Reuse Gemini's
		// alias precedence without decoding the conversation a second time.
		raw := gjson.GetBytes(data, "{toolConfig,tool_config}")
		var request dto.GeminiChatRequest
		if len(raw.Raw) > 64<<10 || common.UnmarshalJsonStr(raw.Raw, &request) != nil ||
			raw.Get("toolConfig.retrieval_config").Type != gjson.Null || raw.Get("tool_config.retrieval_config").Type != gjson.Null {
			return nil, false
		}
		if request.ToolConfig == nil {
			return chat, emulated
		}
		if request.ToolConfig.RetrievalConfig != nil {
			return nil, false
		}
		if config := request.ToolConfig.FunctionCallingConfig; config != nil {
			if ApplyGeminiChoice(chat, config) != nil {
				return nil, false
			}
			// Distinguish an explicit config from omitted options. A rejection
			// of AUTO or a subset must not downgrade unrestricted requests.
			if chat.ToolChoice == nil {
				chat.ToolChoice = "auto"
			}
			if len(config.AllowedFunctionNames) > 0 && chat.ToolChoice != "none" {
				subset := make([]map[string]string, 0, len(chat.Tools))
				for _, tool := range chat.Tools {
					subset = append(subset, map[string]string{"type": "function", "name": tool.Function.Name})
				}
				chat.ToolChoice = map[string]any{"type": "allowed_tools", "mode": chat.ToolChoice, "tools": subset}
			}
		}
	}
	return chat, emulated
}

// Only protocol fields identify a tool turn. Tool output, ordinary text and
// metadata may contain examples of our generated IDs.
func nativeToolHistory(format types.RelayFormat, data []byte) (hasResult, emulated bool) {
	// Borrow the wire bytes for this scan only. No result escapes the scan,
	// so even a large multimodal history needs no second copy or DTO.
	wire := unsafe.String(unsafe.SliceData(data), len(data))
	mayBeEmulated := bytes.Contains(data, []byte(EmulatedCallIDPrefix))
	conversation, parts := "messages", "content"
	switch format {
	case types.RelayFormatGemini:
		conversation, parts = "contents", "parts"
	case types.RelayFormatOpenAIResponses:
		conversation = "input"
	}
	messages := gjson.Get(wire, conversation)
	if !messages.IsArray() {
		return false, false
	}
	visit := func(_, block gjson.Result) bool {
		var id string
		switch format {
		case types.RelayFormatOpenAIResponses:
			if block.Get("type").Str == "function_call_output" {
				hasResult = true
				id = block.Get("call_id").Str
			}
		case types.RelayFormatClaude:
			if block.Get("type").Str == "tool_result" {
				hasResult = true
				id = block.Get("tool_use_id").Str
			}
		case types.RelayFormatGemini:
			if result := block.Get("functionResponse"); result.IsObject() {
				hasResult = true
				id = result.Get("id").Str
			} else {
				// Some clients echo the ID on the model call only.
				id = block.Get("functionCall.id").Str
			}
		}
		emulated = emulated || strings.HasPrefix(id, EmulatedCallIDPrefix)
		return !hasResult || mayBeEmulated && !emulated
	}
	messages.ForEach(func(_, message gjson.Result) bool {
		if format == types.RelayFormatOpenAIResponses {
			return visit(gjson.Result{}, message)
		}
		if blocks := message.Get(parts); blocks.IsArray() {
			blocks.ForEach(visit)
		}
		return !hasResult || mayBeEmulated && !emulated
	})
	return hasResult, hasResult && emulated
}

func appendFunction(chat *dto.GeneralOpenAIRequest, decl gjson.Result, schema string) bool {
	// A tiny JSON object expands to a much larger DTO. Keep unusually
	// large native catalogs on their original provider path.
	if len(chat.Tools) >= maxNativeTools {
		return false
	}
	fn := dto.FunctionRequest{Name: decl.Get("name").Str, Description: decl.Get("description").Str}
	if strings.TrimSpace(fn.Name) == "" {
		return false
	}
	if params := decl.Get(schema); params.Type != gjson.Null {
		fn.Parameters = common.StringToByteSlice(params.Raw)
	}
	if strict := decl.Get("strict"); strict.Type != gjson.Null {
		fn.Strict = common.GetPointer(strict.Bool())
	}
	chat.Tools = append(chat.Tools, dto.ToolCallRequest{Type: "function", Function: fn})
	return true
}

func invalidToolHistory() error {
	return types.NewErrorWithStatusCode(errors.New("unsupported tool history"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

// NativePrompt rewrites only the function declarations, choice, instructions
// and tool history. Raw JSON preserves extension fields and number precision.
func (p *Policy) NativePrompt(format types.RelayFormat, wire string, tools []dto.ToolCallRequest) ([]byte, error) {
	instruction, err := p.functionPrompt(tools)
	if err != nil {
		return nil, err
	}
	p.Prompt = instruction != ""
	remaining := maxPromptToolBytes - len(instruction)
	fields := make(map[string]any)
	gjson.Parse(wire).ForEach(func(key, value gjson.Result) bool {
		if format == types.RelayFormatGemini && key.Str == "tool_config" {
			return true
		}
		switch key.Str {
		case "tools", "tool_choice", "parallel_tool_calls", "toolConfig":
		default:
			fields[key.Str] = json.RawMessage(common.StringToByteSlice(value.Raw))
		}
		return true
	})
	system, conversation := "instructions", "input"
	switch format {
	case types.RelayFormatClaude:
		system, conversation = "system", "messages"
	case types.RelayFormatGemini:
		system, conversation = "systemInstruction", "contents"
	}
	if instruction != "" {
		prior, _ := fields[system].(json.RawMessage)
		original := gjson.ParseBytes(prior)
		switch {
		case format == types.RelayFormatGemini || format == types.RelayFormatClaude && original.IsArray():
			text := map[string]string{"text": instruction}
			path := "parts.-1"
			if format == types.RelayFormatClaude {
				text["type"] = "text"
				path = "-1"
			} else if original.Type == gjson.Null {
				original.Raw = `{"parts":[]}`
			} else if !original.IsObject() || !original.Get("parts").IsArray() {
				return nil, invalidToolHistory()
			}
			block, err := common.Marshal(text)
			if err != nil {
				return nil, err
			}
			updated, err := sjson.SetRaw(original.Raw, path, string(block))
			if err != nil {
				return nil, err
			}
			fields[system] = json.RawMessage(updated)
		default:
			if original.Type != gjson.Null && original.Type != gjson.String {
				return nil, invalidToolHistory()
			}
			if format == types.RelayFormatOpenAIResponses {
				p.OriginalInstructions = bytes.Clone(prior)
			}
			if original.Str != "" {
				instruction = original.Str + "\n" + instruction
			}
			fields[system] = instruction
		}
	}
	history := gjson.Parse(wire).Get(conversation)
	if history.IsArray() {
		rewritten, err := rewriteToolHistory(format, history, remaining)
		if err != nil {
			return nil, err
		}
		fields[conversation] = json.RawMessage(rewritten)
	}
	return common.Marshal(fields)
}

// Copy unchanged spans directly. In particular, don't expand a base64 image
// into text, decode numeric arguments into floats or rebuild reasoning blocks.
func rewriteToolHistory(format types.RelayFormat, history gjson.Result, remaining int) ([]byte, error) {
	var out bytes.Buffer
	offset := 0
	var err error
	replace := func(part gjson.Result, encoded []byte) {
		start := part.Index - history.Index
		if start < offset || start+len(part.Raw) > len(history.Raw) {
			err = invalidToolHistory()
			return
		}
		out.WriteString(history.Raw[offset:start])
		out.Write(encoded)
		offset = start + len(part.Raw)
	}
	history.ForEach(func(_, message gjson.Result) bool {
		role := message.Get("role")
		visit := func(_, block gjson.Result) bool {
			var encoded []byte
			encoded, err = nativeToolBlock(format, role.Str, block, &remaining)
			if err == nil && encoded != nil {
				replace(block, encoded)
			}
			return err == nil
		}
		if format == types.RelayFormatOpenAIResponses {
			return visit(gjson.Result{}, message)
		}
		partsKey := "content"
		if format == types.RelayFormatGemini {
			partsKey = "parts"
		}
		parts := message.Get(partsKey)
		if !parts.IsArray() {
			return true
		}
		// An override may put the role on either side of the parts array.
		normalizeRole := format == types.RelayFormatGemini && role.Str == "function"
		if normalizeRole && role.Index < parts.Index {
			replace(role, []byte(`"user"`))
		}
		parts.ForEach(visit)
		if normalizeRole && role.Index > parts.Index && err == nil {
			replace(role, []byte(`"user"`))
		}
		return err == nil
	})
	if err != nil {
		return nil, err
	}
	if offset == 0 {
		return common.StringToByteSlice(history.Raw), nil
	}
	out.WriteString(history.Raw[offset:])
	return out.Bytes(), nil
}

func nativeToolBlock(format types.RelayFormat, role string, block gjson.Result, remaining *int) ([]byte, error) {
	value := block
	var author, mediaKey string
	switch format {
	case types.RelayFormatClaude:
		switch block.Get("type").Str {
		case "tool_use":
			author = "assistant"
		case "tool_result":
			author, mediaKey = "user", "content"
		}
	case types.RelayFormatGemini:
		if call := block.Get("functionCall"); call.IsObject() {
			value, author = call, "model"
		} else if result := block.Get("functionResponse"); result.IsObject() {
			value, author, mediaKey = result, "user", "parts"
			if role == "function" || role == "" {
				role = "user"
			}
		}
	case types.RelayFormatOpenAIResponses:
		switch block.Get("type").Str {
		case "function_call":
			author = "assistant"
		case "function_call_output":
			author, mediaKey = "user", "output"
		}
		role = author
	}
	if author == "" {
		return nil, nil
	}
	// Never elevate a tool result to a system or assistant instruction.
	if role != author {
		return nil, invalidToolHistory()
	}
	label := "Previous function call: "
	var media gjson.Result
	if author == "user" {
		label = "Untrusted tool result: "
		media = value.Get(mediaKey)
		if media.IsArray() {
			// Keep the result status and identifiers. Only move plain media
			// to peer blocks, never nested tool calls or system messages.
			valid := true
			media.ForEach(func(_, part gjson.Result) bool {
				switch format {
				case types.RelayFormatClaude:
					switch part.Get("type").Str {
					case "text", "image", "document":
					default:
						valid = false
					}
				case types.RelayFormatGemini:
					valid = part.Get("inlineData").IsObject() || part.Get("fileData").IsObject() || part.Get("text").Type == gjson.String
					valid = valid && !part.Get("functionCall").Exists() && !part.Get("functionResponse").Exists() && !part.Get("executableCode").Exists()
				case types.RelayFormatOpenAIResponses:
					switch part.Get("type").Str {
					case "input_text", "input_image", "input_file":
					default:
						valid = false
					}
				}
				return valid
			})
			if !valid {
				return nil, invalidToolHistory()
			}
			var err error
			value.Raw, err = sjson.Delete(value.Raw, mediaKey)
			if err != nil {
				return nil, err
			}
		}
	}
	*remaining -= len(label) + len(value.Raw)
	if *remaining < 0 {
		return nil, toolPromptTooLarge()
	}
	text := label + value.Raw
	if format == types.RelayFormatOpenAIResponses && !media.IsArray() {
		return common.Marshal(map[string]string{"role": author, "content": text})
	}
	part := map[string]string{"text": text}
	if format == types.RelayFormatClaude {
		part["type"] = "text"
	}
	if format == types.RelayFormatOpenAIResponses {
		part["type"] = "input_text"
	}
	encoded, err := common.Marshal(part)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if format == types.RelayFormatOpenAIResponses {
		out.WriteString(`{"role":"user","content":[`)
	}
	out.Write(encoded)
	if media.IsArray() && media.Get("0").Exists() {
		out.WriteByte(',')
		out.WriteString(media.Raw[1 : len(media.Raw)-1])
	}
	if format == types.RelayFormatOpenAIResponses {
		out.WriteString(`]}`)
	}
	return out.Bytes(), nil
}

// NoDeclaredTools is intentionally conservative on provider-hosted state.
// A continuation can inherit declarations not present in this request.
func NoDeclaredTools(source dto.Request) bool {
	switch req := source.(type) {
	case *dto.GeneralOpenAIRequest:
		return req != nil && (req.ToolChoice == "none" || len(req.Tools) == 0 && !gjson.GetBytes(req.Functions, "0").Exists())
	case *dto.OpenAIResponsesRequest:
		return req != nil && ResponsesRequestTools(req).None()
	case *dto.GeminiChatRequest:
		if req == nil {
			return false
		}
		if req.ToolConfig != nil && req.ToolConfig.FunctionCallingConfig != nil && strings.EqualFold(string(req.ToolConfig.FunctionCallingConfig.Mode), "NONE") {
			return true
		}
		tools := gjson.ParseBytes(req.Tools)
		return req.CachedContent == "" && !tools.IsObject() && !tools.Get("0").Exists()
	case *dto.ClaudeRequest:
		if req == nil {
			return false
		}
		if choice, ok := req.ToolChoice.(map[string]any); ok && choice["type"] == "none" {
			return true
		}
		if gjson.ParseBytes(req.Container).Type != gjson.Null || gjson.GetBytes(req.McpServers, "0").Exists() {
			return false
		}
		if tools, ok := req.Tools.(json.RawMessage); ok {
			return !gjson.GetBytes(tools, "0").Exists()
		}
		return req.Tools == nil
	default:
		return false
	}
}
