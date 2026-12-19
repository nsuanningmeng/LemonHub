package common

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

// GuessRelayFormatFromRequest moved to convmeta with the converters; the
// delegation keeps host callers unchanged.
func GuessRelayFormatFromRequest(req any) (types.RelayFormat, bool) {
	return convmeta.GuessRelayFormatFromRequest(req)
}

func AppendRequestConversionFromRequest(info *RelayInfo, req any) {
	if info == nil {
		return
	}
	format, ok := GuessRelayFormatFromRequest(req)
	if !ok {
		return
	}
	info.AppendRequestConversion(format)
	// Passthrough requests bypass conversion, and a retry gets a new
	// ChannelMeta. Only the final upstream protocol determines the probe.
	if info.ChannelMeta == nil || info.IsChannelTest {
		return
	}
	if !info.ChannelSetting.ToolCallCompatibilityEnabled {
		// Native validation is independent of paid detection or emulation.
		// Skip ordinary requests before scanning any final native payload.
		switch source := info.Request.(type) {
		case *dto.GeneralOpenAIRequest:
			if source == nil || len(source.Tools) == 0 {
				return
			}
		case *dto.OpenAIResponsesRequest:
			if source == nil || len(source.Tools) == 0 || source.PreviousResponseID != "" || len(source.Conversation) > 0 {
				return
			}
		case *dto.GeminiChatRequest:
			if source == nil || len(source.Tools) == 0 || source.CachedContent != "" {
				return
			}
		case *dto.ClaudeRequest:
			if source == nil || source.Tools == nil || len(source.Container) > 0 {
				return
			}
		default:
			return
		}
	}
	switch format {
	case types.RelayFormatClaude, types.RelayFormatGemini, types.RelayFormatOpenAIResponses:
		info.NativeToolFormat = format
		return
	}
	chat, ok := req.(*dto.GeneralOpenAIRequest)
	if !ok || chat == nil || len(chat.Tools) == 0 && !slices.ContainsFunc(chat.Messages, func(message dto.Message) bool {
		return message.Role == "tool" || len(message.ToolCalls) > 0
	}) {
		return
	}
	if supportsSourceToolCompatibility(info.Request) {
		info.ToolChatRequest = chat
	}
}

// ChatAllowsToolCompatibility must hold both before conversion and after
// parameter overrides. Either step can add or remove provider search options.
func ChatAllowsToolCompatibility(req *dto.GeneralOpenAIRequest) bool {
	if req.ResponseFormat != nil && req.ResponseFormat.Type != "text" ||
		len(req.Functions) > 0 || len(req.FunctionCall) > 0 || req.WebSearchOptions != nil {
		return false
	}
	// A disabled search option does not add a provider tool.
	webSearch := gjson.ParseBytes(req.WebSearch)
	searchParams := gjson.ParseBytes(req.SearchParameters)
	if gjson.ParseBytes(req.EnableSearch).Bool() || webSearch.Bool() || webSearch.Get("enable").Bool() ||
		searchParams.IsObject() && !strings.EqualFold(searchParams.Get("mode").String(), "off") {
		return false
	}
	for _, tool := range req.Tools {
		if tool.Type != "function" || strings.TrimSpace(tool.Function.Name) == "" {
			return false
		}
	}
	return true
}

// HasChatOutputLimitOverride protects explicit limits even when their value
// happens to equal the default health check's short output budget.
func HasChatOutputLimitOverride(overrides map[string]any) bool {
	if _, ok := overrides["max_tokens"]; ok {
		return true
	}
	if _, ok := overrides["max_completion_tokens"]; ok {
		return true
	}
	operations, _ := tryParseOperations(overrides)
	for _, op := range operations {
		if op.Path == "max_tokens" || op.Path == "max_completion_tokens" || op.To == "max_tokens" || op.To == "max_completion_tokens" {
			return true
		}
	}
	return false
}

// Chat conversion can flatten or omit provider tools and output constraints.
// Leave those requests on their ordinary conversion path.
func supportsSourceToolCompatibility(source dto.Request) bool {
	switch req := source.(type) {
	case *dto.GeneralOpenAIRequest:
		return ChatAllowsToolCompatibility(req)
	case *dto.OpenAIResponsesRequest:
		if format := gjson.GetBytes(req.Text, "format"); format.Type != gjson.Null && format.Get("type").String() != "text" {
			return false
		}
		if gjson.ParseBytes(req.Prompt).Type != gjson.Null {
			return false
		}
		valid := true
		gjson.ParseBytes(req.Tools).ForEach(func(_, tool gjson.Result) bool {
			valid = tool.Get("type").Str == "function"
			return valid
		})
		return valid
	case *dto.ClaudeRequest:
		if gjson.ParseBytes(req.OutputFormat).Type != gjson.Null || gjson.GetBytes(req.OutputConfig, "format").Type != gjson.Null ||
			gjson.GetBytes(req.McpServers, "0").Exists() {
			return false
		}
		if tools, ok := req.Tools.(json.RawMessage); ok {
			valid := true
			gjson.ParseBytes(tools).ForEach(func(_, tool gjson.Result) bool {
				kind := tool.Get("type")
				valid = (kind.Type == gjson.Null || kind.Str == "custom") && !tool.Get("defer_loading").Bool() && !tool.Get("allowed_callers.0").Exists()
				return valid
			})
			return valid
		}
		for _, raw := range req.GetTools() {
			tool, ok := raw.(map[string]any)
			if !ok || tool["type"] != nil && tool["type"] != "custom" {
				return false
			}
		}
	case *dto.GeminiChatRequest:
		config := req.GenerationConfig
		if mime := strings.TrimSpace(config.ResponseMimeType); mime != "" && !strings.EqualFold(mime, "text/plain") {
			return false
		}
		if config.ResponseSchema != nil || gjson.ParseBytes(config.ResponseJsonSchema).Type != gjson.Null {
			return false
		}
		// GetTools drops unrecognized built-ins, including ones declared
		// alongside functionDeclarations in the same object.
		if req.CachedContent != "" || req.ToolConfig != nil && req.ToolConfig.RetrievalConfig != nil {
			return false
		}
		valid := true
		inspect := func(_, tool gjson.Result) bool {
			tool.ForEach(func(field, value gjson.Result) bool {
				valid = field.Str == "functionDeclarations" || field.Str == "function_declarations" || value.Type == gjson.Null
				return valid
			})
			return valid
		}
		tools := gjson.ParseBytes(req.Tools)
		if tools.IsObject() {
			return inspect(gjson.Result{}, tools)
		}
		tools.ForEach(inspect)
		return valid
	}
	return true
}
