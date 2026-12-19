package service

import (
	"encoding/json"
	"math"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

const (
	maxToolContextNodes       = 4096
	maxToolContextSystemBytes = 256 << 10
	maxToolContextInputBytes  = 4 << 20
)

// Limit per-attempt work even when ordinary token counting is disabled.
type toolContextMeter struct {
	model      string
	scanned    int
	nodes      int
	incomplete bool
}

func (m *toolContextMeter) text(s string) int {
	if s == "" {
		return 0
	}
	n := min(len(s), 4096, 64<<10-m.scanned)
	if n < 256 && n < len(s) {
		return (len(s) + 3) / 4
	}
	m.scanned += n
	if n == len(s) {
		return max((n+5)/6, EstimateTokenByModel(m.model, s))
	}
	// Avoid extrapolating a large block of text from just its heading.
	span := n / 3
	middle := (len(s) - span) / 2
	cost := EstimateTokenByModel(m.model, s[:span]) + EstimateTokenByModel(m.model, s[middle:middle+span]) + EstimateTokenByModel(m.model, s[len(s)-span:])
	return max((len(s)+5)/6, int(int64(cost)*int64(len(s))/int64(3*span)))
}

func (m *toolContextMeter) raw(data json.RawMessage) int {
	if len(data) > 4096 {
		return (len(data) + 3) / 4
	}
	return m.text(string(data))
}

// Dynamic tool arguments and schemas can contain deeply nested arbitrary JSON.
// Count their content without allocating a second serialized copy.
func (m *toolContextMeter) structured(v any, depth int) int {
	if v == nil && depth == 0 {
		return 0
	}
	m.nodes++
	if depth > 16 || m.nodes > maxToolContextNodes {
		m.incomplete = true
		return 0
	}
	var n int
	switch data := v.(type) {
	case nil:
		return 0
	case string:
		return m.text(data)
	case json.RawMessage:
		return m.raw(data)
	case []any:
		if len(data) > maxToolContextNodes-m.nodes {
			m.incomplete = true
			return 0
		}
		for _, item := range data {
			n += m.structured(item, depth+1) + 1
			if m.incomplete {
				break
			}
		}
	case map[string]any:
		if len(data) > maxToolContextNodes-m.nodes {
			m.incomplete = true
			return 0
		}
		for k, item := range data {
			n += m.text(k) + m.structured(item, depth+1) + 2
			if m.incomplete {
				break
			}
		}
	default:
		return 1
	}
	return n
}

func (m *toolContextMeter) content(value any) int {
	if text, ok := value.(string); ok {
		return m.text(text)
	}
	var tokens int
	switch parts := value.(type) {
	case []any:
		m.nodes += len(parts)
		if m.nodes > maxToolContextNodes {
			m.incomplete = true
			return 0
		}
		for _, part := range parts {
			block, _ := part.(map[string]any)
			if text, ok := block["text"].(string); ok {
				tokens += m.text(text)
			}
			if text, ok := block["content"].(string); ok {
				tokens += m.text(text)
			}
			tokens += m.structured(block["input"], 0)
		}
	case []dto.ClaudeMediaMessage:
		m.nodes += len(parts)
		if m.nodes > maxToolContextNodes {
			m.incomplete = true
			return 0
		}
		for i := range parts {
			tokens += m.text(parts[i].GetText())
		}
	}
	return tokens
}

// EstimateToolContextTokens estimates visible input for the tool strategy's
// context range. It never loads media or changes the billing estimate.
func EstimateToolContextTokens(request dto.Request, upstream string, settings dto.ChannelSettings) int {
	m := toolContextMeter{model: upstream}
	alreadyHasSystem := false
	base, extra := 0, 0
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if r == nil || len(r.Messages) > maxToolContextNodes || len(r.Tools) > maxToolContextNodes {
			return 0
		}
		role := (&dto.GeneralOpenAIRequest{Model: upstream}).GetSystemRoleName()
		for idx, msg := range r.Messages {
			alreadyHasSystem = alreadyHasSystem || msg.Role == role || (idx == 0 && msg.Role == "system")
			base += 4 + m.content(msg.Content)
			if msg.Name != nil {
				base += m.text(*msg.Name)
			}
			extra += m.raw(msg.ToolCalls)
			if msg.ReasoningContent != nil {
				extra += m.text(*msg.ReasoningContent)
			}
			if msg.Reasoning != nil {
				extra += m.text(*msg.Reasoning)
			}
		}
		for _, tool := range r.Tools {
			base += 8 + m.text(tool.Function.Name) + m.text(tool.Function.Description) + m.raw(tool.Function.Parameters)
		}
		extra += m.raw(r.Functions)
		if r.ResponseFormat != nil {
			extra += m.raw(r.ResponseFormat.JsonSchema)
		}
	case *dto.ClaudeRequest:
		if r == nil || len(r.Messages) > maxToolContextNodes {
			return 0
		}
		alreadyHasSystem = r.System != nil
		base += m.content(r.System) + m.structured(r.Tools, 0)
		for _, msg := range r.Messages {
			base += 4 + m.content(msg.Content)
		}
		extra += m.raw(r.OutputFormat) + m.raw(r.OutputConfig)
	case *dto.GeminiChatRequest:
		if r == nil || len(r.Contents) > maxToolContextNodes || len(r.Requests) > 0 {
			return 0
		}
		if r.SystemInstructions != nil {
			if len(r.SystemInstructions.Parts) > maxToolContextNodes {
				return 0
			}
			alreadyHasSystem = len(r.SystemInstructions.Parts) > 0
			for _, part := range r.SystemInstructions.Parts {
				extra += m.text(part.Text)
			}
		}
		extra += m.raw(r.Tools) + m.raw(r.GenerationConfig.ResponseJsonSchema) + m.structured(r.GenerationConfig.ResponseSchema, 0)
		for _, content := range r.Contents {
			m.nodes += len(content.Parts)
			if m.nodes > maxToolContextNodes {
				return 0
			}
			for _, part := range content.Parts {
				base += m.text(part.Text)
				if call := part.FunctionCall; call != nil {
					extra += m.text(call.FunctionName) + m.structured(call.Arguments, 0)
				}
				if result := part.FunctionResponse; result != nil {
					extra += m.text(result.Name) + m.structured(result.Response, 0)
				}
			}
		}
	case *dto.OpenAIResponsesRequest:
		if r == nil || len(r.Input) > maxToolContextInputBytes || len(r.Instructions) > maxToolContextSystemBytes {
			return 0
		}
		alreadyHasSystem = len(r.Instructions) > 0
		base += m.raw(r.Instructions) + m.raw(r.Tools) + m.raw(r.Text) + m.raw(r.ToolChoice) + m.raw(r.Prompt) + m.raw(r.Metadata)
		gjson.ParseBytes(r.Input).ForEach(func(_, item gjson.Result) bool {
			m.nodes++
			kind := item.Get("type").Str
			if m.nodes > maxToolContextNodes || kind == "item_reference" {
				m.incomplete = true
				return false
			}
			if kind == "function_call" {
				extra += m.text(item.Raw)
				return true
			}
			content := item
			if item.IsObject() {
				content = item.Get("content")
				if kind == "function_call_output" {
					content = item.Get("output")
				}
			}
			if content.Type == gjson.String {
				base += m.text(content.Str)
			} else if content.IsArray() {
				content.ForEach(func(_, part gjson.Result) bool {
					m.nodes++
					if m.nodes > maxToolContextNodes {
						m.incomplete = true
						return false
					}
					base += m.text(part.Get("text").Str)
					return true
				})
			}
			return !m.incomplete
		})
	default:
		return 0
	}
	if settings.SystemPrompt != "" && !settings.PassThroughBodyEnabled && (!alreadyHasSystem || settings.SystemPromptOverride) {
		extra += m.text(settings.SystemPrompt) + 4
	}
	if extra > math.MaxInt-base {
		return math.MaxInt
	}
	return base + extra
}
