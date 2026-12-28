package oaichat

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/toolpolicy"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/samber/lo"
)

func normalizeChatImageURLToString(v any) any {
	switch vv := v.(type) {
	case string:
		return vv
	case map[string]any:
		if url := kitutil.Interface2String(vv["url"]); url != "" {
			return url
		}
		return v
	case dto.MessageImageUrl:
		if vv.Url != "" {
			return vv.Url
		}
		return v
	case *dto.MessageImageUrl:
		if vv != nil && vv.Url != "" {
			return vv.Url
		}
		return v
	default:
		return v
	}
}

func chatResponseFormat(reqFormat *dto.ResponseFormat) map[string]any {
	if reqFormat == nil || strings.TrimSpace(reqFormat.Type) == "" {
		return nil
	}

	format := map[string]any{
		"type": reqFormat.Type,
	}

	if reqFormat.Type == "json_schema" && len(reqFormat.JsonSchema) > 0 {
		// Members stay raw JSON: the model fills the schema properties in
		// their order, and a decoded map would sort them.
		var chatSchema map[string]json.RawMessage
		if err := kitutil.Unmarshal(reqFormat.JsonSchema, &chatSchema); err == nil {
			for key, value := range chatSchema {
				if key == "type" {
					continue
				}
				format[key] = value
			}

			var nested map[string]json.RawMessage
			if err := kitutil.Unmarshal(chatSchema["json_schema"], &nested); err == nil && nested != nil {
				for key, value := range nested {
					if _, exists := format[key]; !exists {
						format[key] = value
					}
				}
				delete(format, "json_schema")
			}
		} else {
			format["json_schema"] = reqFormat.JsonSchema
		}
	}

	return format
}

// Custom tools use free-form strings, including "". Missing, null and
// non-string input must not turn into a valid empty call in either direction.
func chatCustomToolCall(raw json.RawMessage) (name, input string, ok bool) {
	var call struct {
		Name  string  `json:"name"`
		Input *string `json:"input"`
	}
	if kitutil.Unmarshal(raw, &call) != nil || strings.TrimSpace(call.Name) == "" || call.Input == nil {
		return "", "", false
	}
	return call.Name, *call.Input, true
}

func ChatCompletionsRequestToResponsesRequest(req *dto.GeneralOpenAIRequest) (*dto.OpenAIResponsesRequest, error) {
	if req == nil {
		return nil, errors.New("request is nil")
	}
	if req.Model == "" {
		return nil, errors.New("model is required")
	}
	if lo.FromPtrOr(req.N, 1) > 1 {
		return nil, fmt.Errorf("n>1 is not supported in responses compatibility mode")
	}

	var instructionsParts []string
	inputItems := make([]map[string]any, 0, len(req.Messages))
	// Keep track of outstanding IDs so concurrent custom and function results
	// can be returned in either order without crossing tool types.
	customCalls := make(map[string]bool)

	for _, msg := range req.Messages {
		role := strings.TrimSpace(msg.Role)
		if role == "" {
			continue
		}

		if role == "tool" || role == "function" {
			callID := strings.TrimSpace(msg.ToolCallId)

			var output any
			if msg.Content == nil {
				output = ""
			} else if msg.IsStringContent() {
				output = msg.StringContent()
			} else {
				if b, err := kitutil.Marshal(msg.Content); err == nil {
					output = string(b)
				} else {
					output = fmt.Sprintf("%v", msg.Content)
				}
			}

			if callID == "" {
				inputItems = append(inputItems, map[string]any{
					"role":    "user",
					"content": fmt.Sprintf("[tool_output_missing_call_id] %v", output),
				})
				continue
			}

			outputType := "function_call_output"
			if customCalls[callID] {
				outputType = "custom_tool_call_output"
			}
			delete(customCalls, callID)
			inputItems = append(inputItems, map[string]any{
				"type":    outputType,
				"call_id": callID,
				"output":  output,
			})
			continue
		}

		// Prefer mapping system/developer messages into `instructions`.
		if role == "system" || role == "developer" {
			if msg.Content == nil {
				continue
			}
			if msg.IsStringContent() {
				if s := strings.TrimSpace(msg.StringContent()); s != "" {
					instructionsParts = append(instructionsParts, s)
				}
				continue
			}
			parts := msg.ParseContent()
			var sb strings.Builder
			for _, part := range parts {
				if part.Type == dto.ContentTypeText && strings.TrimSpace(part.Text) != "" {
					if sb.Len() > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(part.Text)
				}
			}
			if s := strings.TrimSpace(sb.String()); s != "" {
				instructionsParts = append(instructionsParts, s)
			}
			continue
		}

		item := map[string]any{
			"role": role,
		}

		if msg.Content == nil {
			item["content"] = ""
		} else if msg.IsStringContent() {
			item["content"] = msg.StringContent()
		} else {
			parts := msg.ParseContent()
			contentParts := make([]map[string]any, 0, len(parts))
			for _, part := range parts {
				switch part.Type {
				case dto.ContentTypeText:
					textType := "input_text"
					if role == "assistant" {
						textType = "output_text"
					}
					contentParts = append(contentParts, map[string]any{
						"type": textType,
						"text": part.Text,
					})
				case dto.ContentTypeImageURL:
					sourceDetail := part.OriginalImageDetail()
					contentParts = append(contentParts, map[string]any{
						"type":      "input_image",
						"image_url": normalizeChatImageURLToString(part.ImageUrl),
						"detail":    relaymedia.ResponsesImageDetail(sourceDetail),
					})
				case dto.ContentTypeInputAudio:
					contentParts = append(contentParts, map[string]any{
						"type":        "input_audio",
						"input_audio": part.InputAudio,
					})
				case dto.ContentTypeFile:
					file := part.GetFile()
					if file == nil {
						return nil, types.NewErrorWithStatusCode(errors.New("messages.content.file: invalid file"), types.ErrorCodeInvalidRequest, 400, types.ErrOptionWithSkipRetry())
					}
					if (file.FileData == "" && file.FileId == "") || (file.FileData != "" && file.FileId != "") {
						return nil, types.NewErrorWithStatusCode(errors.New("messages.content.file: expected exactly one file source"), types.ErrorCodeInvalidRequest, 400, types.ErrOptionWithSkipRetry())
					}
					item := map[string]any{"type": "input_file"}
					if file.FileData != "" {
						item["file_data"] = file.FileData
					}
					if file.FileName != "" {
						item["filename"] = file.FileName
					}
					if file.FileId != "" {
						item["file_id"] = file.FileId
					}
					contentParts = append(contentParts, item)
				case dto.ContentTypeVideoUrl:
					contentParts = append(contentParts, map[string]any{
						"type":      "input_video",
						"video_url": part.VideoUrl,
					})
				default:
					contentParts = append(contentParts, map[string]any{
						"type": part.Type,
					})
				}
			}
			item["content"] = contentParts
		}
		inputItems = append(inputItems, item)

		if role == "assistant" {
			var calls []dto.ToolCallRequest
			if len(msg.ToolCalls) > 0 && kitutil.Unmarshal(msg.ToolCalls, &calls) != nil {
				return nil, toolpolicy.Invalid("messages.tool_calls")
			}
			for _, tc := range calls {
				callID := strings.TrimSpace(tc.ID)
				if tc.Type == dto.CustomType {
					name, input, valid := chatCustomToolCall(tc.Custom)
					if _, pending := customCalls[callID]; callID == "" || pending || !valid {
						return nil, toolpolicy.Invalid("messages.tool_calls.custom")
					}
					customCalls[callID] = true
					inputItems = append(inputItems, map[string]any{
						"type": "custom_tool_call", "call_id": callID, "name": name, "input": input,
					})
					continue
				}
				if callID == "" {
					continue
				}
				if tc.Type != "" && tc.Type != "function" {
					continue
				}
				name := strings.TrimSpace(tc.Function.Name)
				if name == "" {
					continue
				}
				if customCalls[callID] {
					return nil, toolpolicy.Invalid("messages.tool_calls.id")
				}
				customCalls[callID] = false
				inputItems = append(inputItems, map[string]any{
					"type":      "function_call",
					"call_id":   tc.ID,
					"name":      name,
					"arguments": tc.Function.Arguments,
				})
			}
		}
	}

	inputRaw, err := kitutil.Marshal(inputItems)
	if err != nil {
		return nil, err
	}

	var instructionsRaw json.RawMessage
	if len(instructionsParts) > 0 {
		instructions := strings.Join(instructionsParts, "\n\n")
		instructionsRaw, _ = kitutil.Marshal(instructions)
	}

	var toolsRaw json.RawMessage
	customNames := make(map[string]bool)
	if req.Tools != nil {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, tool := range req.Tools {
			switch tool.Type {
			case "function":
				function := map[string]any{"type": "function", "name": tool.Function.Name, "description": tool.Function.Description, "parameters": tool.Function.Parameters}
				if tool.Function.Strict != nil {
					function["strict"] = *tool.Function.Strict
				}
				tools = append(tools, function)
			case dto.CustomType:
				var custom map[string]any
				if err := kitutil.UnmarshalWithNumber(tool.Custom, &custom); err != nil {
					return nil, toolpolicy.Invalid("tools.custom")
				}
				name, _ := custom["name"].(string)
				if strings.TrimSpace(name) == "" || customNames[name] {
					return nil, toolpolicy.Invalid("tools.custom.name")
				}
				customNames[name] = true
				if format, ok := custom["format"].(map[string]any); ok && format["type"] == "grammar" {
					if grammar, nested := format["grammar"]; nested {
						flat, ok := grammar.(map[string]any)
						if !ok {
							return nil, toolpolicy.Invalid("tools.custom.format.grammar")
						}
						flat["type"] = "grammar"
						custom["format"] = flat
					}
				}
				custom["type"] = dto.CustomType
				tools = append(tools, custom)
			default:
				// Best-effort: keep original tool shape for unknown types.
				var m map[string]any
				if b, err := kitutil.Marshal(tool); err == nil {
					_ = kitutil.Unmarshal(b, &m)
				}
				if len(m) == 0 {
					m = map[string]any{"type": tool.Type}
				}
				tools = append(tools, m)
			}
		}
		toolsRaw, _ = kitutil.Marshal(tools)
	}

	var toolChoiceRaw json.RawMessage
	if req.ToolChoice != nil {
		switch v := req.ToolChoice.(type) {
		case string:
			toolChoiceRaw, _ = kitutil.Marshal(v)
		default:
			var m map[string]any
			if b, err := kitutil.Marshal(v); err == nil {
				_ = kitutil.Unmarshal(b, &m)
			}
			if m == nil {
				toolChoiceRaw, _ = kitutil.Marshal(v)
			} else if t, _ := m["type"].(string); t == "allowed_tools" {
				choice, err := toolpolicy.OpenAIChoice(m)
				if err != nil {
					return nil, err
				}
				if err := toolpolicy.ValidateChoiceTools(choice, req.Tools); err != nil {
					return nil, err
				}
				allowed := make([]map[string]any, 0, len(choice.Names))
				for _, name := range choice.Names {
					allowed = append(allowed, map[string]any{"type": "function", "name": name})
				}
				toolChoiceRaw, _ = kitutil.Marshal(map[string]any{"type": "allowed_tools", "mode": choice.Mode, "tools": allowed})
			} else if m["type"] == dto.CustomType {
				source := m
				if nested, exists := m["custom"]; exists {
					source, _ = nested.(map[string]any)
				}
				name, _ := source["name"].(string)
				if !customNames[name] {
					return nil, toolpolicy.Invalid("tool_choice.custom.name")
				}
				toolChoiceRaw, _ = kitutil.Marshal(map[string]string{"type": dto.CustomType, "name": name})
			} else if t, _ := m["type"].(string); t == "function" {
				// Chat: {"type":"function","function":{"name":"..."}}
				// Responses: {"type":"function","name":"..."}
				if name, ok := m["name"].(string); ok && name != "" {
					toolChoiceRaw, _ = kitutil.Marshal(map[string]any{
						"type": "function",
						"name": name,
					})
				} else if fn, ok := m["function"].(map[string]any); ok {
					if name, ok := fn["name"].(string); ok && name != "" {
						toolChoiceRaw, _ = kitutil.Marshal(map[string]any{
							"type": "function",
							"name": name,
						})
					} else {
						toolChoiceRaw, _ = kitutil.Marshal(v)
					}
				} else {
					toolChoiceRaw, _ = kitutil.Marshal(v)
				}
			} else {
				toolChoiceRaw, _ = kitutil.Marshal(v)
			}
		}
	}

	var parallelToolCallsRaw json.RawMessage
	if req.ParallelTooCalls != nil {
		parallelToolCallsRaw, _ = kitutil.Marshal(*req.ParallelTooCalls)
	}

	var textRaw json.RawMessage
	format := chatResponseFormat(req.ResponseFormat)
	if format != nil || len(req.Verbosity) > 0 {
		textRaw, err = kitutil.Marshal(struct {
			Format    map[string]any  `json:"format,omitempty"`
			Verbosity json.RawMessage `json:"verbosity,omitempty"`
		}{format, req.Verbosity})
		if err != nil {
			return nil, fmt.Errorf("invalid text config: %w", err)
		}
	}

	maxOutputTokens := lo.FromPtrOr(req.MaxTokens, uint(0))
	maxCompletionTokens := lo.FromPtrOr(req.MaxCompletionTokens, uint(0))
	if maxCompletionTokens > maxOutputTokens {
		maxOutputTokens = maxCompletionTokens
	}
	// OpenAI Responses API rejects max_output_tokens < 16 when explicitly provided.
	//if maxOutputTokens > 0 && maxOutputTokens < 16 {
	//	maxOutputTokens = 16
	//}

	var topP *float64
	if req.TopP != nil {
		topP = kitutil.GetPointer(lo.FromPtr(req.TopP))
	}

	var frequencyPenaltyRaw, presencePenaltyRaw json.RawMessage
	if req.FrequencyPenalty != nil {
		frequencyPenaltyRaw, _ = kitutil.Marshal(req.FrequencyPenalty)
	}
	if req.PresencePenalty != nil {
		presencePenaltyRaw, _ = kitutil.Marshal(req.PresencePenalty)
	}

	var promptCacheKeyRaw json.RawMessage
	if req.PromptCacheKey != "" {
		promptCacheKeyRaw, err = kitutil.Marshal(req.PromptCacheKey)
		if err != nil {
			return nil, fmt.Errorf("marshal prompt_cache_key: %w", err)
		}
	}

	out := &dto.OpenAIResponsesRequest{
		Model:                req.Model,
		Input:                inputRaw,
		Instructions:         instructionsRaw,
		Stream:               req.Stream,
		Temperature:          req.Temperature,
		Text:                 textRaw,
		ToolChoice:           toolChoiceRaw,
		Tools:                toolsRaw,
		TopP:                 topP,
		FrequencyPenalty:     frequencyPenaltyRaw,
		PresencePenalty:      presencePenaltyRaw,
		User:                 req.User,
		ParallelToolCalls:    parallelToolCallsRaw,
		Store:                req.Store,
		Metadata:             req.Metadata,
		PromptCacheKey:       promptCacheKeyRaw,
		PromptCacheOptions:   req.PromptCacheOptions,
		PromptCacheRetention: req.PromptCacheRetention,
		EnableThinking:       req.EnableThinking,
		ThinkingBudget:       req.ThinkingBudget,
	}
	if req.MaxTokens != nil || req.MaxCompletionTokens != nil {
		out.MaxOutputTokens = lo.ToPtr(maxOutputTokens)
	}

	if req.ReasoningEffort != "" {
		out.Reasoning = &dto.Reasoning{
			Effort:  req.ReasoningEffort,
			Summary: "detailed",
		}
	}

	return out, nil
}
