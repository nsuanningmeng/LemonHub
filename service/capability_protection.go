package service

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/tidwall/gjson"
)

// CapabilityInputLimit computes the available input for one attempt. A zero
// window is unknown, a zero ceiling on a known window leaves no room for input.
func CapabilityInputLimit(request dto.Request, profile model.ChannelCapability) int {
	window := profile.ContextLimit
	if window <= 0 {
		window = profile.VerifiedTokens
	}
	if window <= 0 {
		return 0
	}

	if request == nil || (reflect.ValueOf(request).Kind() == reflect.Ptr && reflect.ValueOf(request).IsNil()) {
		return 0
	}
	var output uint
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if r.MaxTokens != nil {
			output = *r.MaxTokens
		}
		if r.MaxCompletionTokens != nil {
			output = max(output, *r.MaxCompletionTokens)
		}
	case *dto.ClaudeRequest:
		if r.MaxTokens == nil || *r.MaxTokens == 0 {
			output = uint(max(0, model_setting.GetClaudeSettings().GetDefaultMaxTokens(profile.UpstreamModel)))
		} else {
			output = *r.MaxTokens
		}
		if r.MaxTokensToSample != nil {
			output = max(output, *r.MaxTokensToSample)
		}
	case *dto.GeminiChatRequest:
		if r.GenerationConfig.MaxOutputTokens != nil {
			output = *r.GenerationConfig.MaxOutputTokens
		}
	case *dto.OpenAIResponsesRequest:
		if r.MaxOutputTokens != nil {
			output = *r.MaxOutputTokens
		}
	}
	if output >= uint(window) {
		return 0
	}
	return max(0, window-max(profile.ReserveTokens, int(output)))
}

// CapabilityHasExternalContext identifies requests that depend on state held
// by one upstream. Their visible messages are only part of the conversation.
func CapabilityHasExternalContext(request dto.Request) bool {
	switch r := request.(type) {
	case *dto.OpenAIResponsesRequest:
		return r != nil && (r.PreviousResponseID != "" || len(r.Conversation) > 0 || len(r.Prompt) > 0)
	case *dto.GeminiChatRequest:
		return r != nil && (r.CachedContent != "" || len(r.ContinuationToken) > 0)
	case *dto.ClaudeRequest:
		return r != nil && len(r.Container) > 0
	default:
		return false
	}
}

// ProtectCapabilityRequest only changes an attempt-local copy. In particular,
// a different channel must always be able to retry the original conversation.
func ProtectCapabilityRequest(request dto.Request, profile model.ChannelCapability, estimatedTokens int, settings dto.ChannelSettings) (dto.Request, string) {
	bounded := profile.ContextLimit > 0 || profile.VerifiedTokens > 0
	reminder := strings.TrimSpace(profile.Reminder)
	reinforce := profile.ReinforceAt > 0 && reminder != "" && len(reminder) <= 4096 && !settings.PassThroughBodyEnabled
	enforce := bounded && (profile.Strategy == "reject" || profile.Strategy == "reroute" || profile.Strategy == "trim")
	if !enforce && !reinforce {
		return request, ""
	}
	if CapabilityHasExternalContext(request) {
		if !enforce {
			return request, ""
		}
		reinforce = false
		if profile.Strategy == "trim" {
			profile.Strategy = "reject"
		}
	}
	upstream := profile.UpstreamModel
	if upstream == "" {
		upstream = profile.Model
	}
	limit := CapabilityInputLimit(request, profile)
	// Responses may depend on item references in the input array. Check them
	// before authorizing a move, even when the request is known to overflow.
	_, responses := request.(*dto.OpenAIResponsesRequest)
	if enforce && (limit == 0 || estimatedTokens > limit) {
		if profile.Strategy == "reroute" {
			if !responses {
				return request, "reroute"
			}
		} else if limit == 0 || profile.Strategy != "trim" || settings.PassThroughBodyEnabled {
			return request, "reject"
		}
	}
	if !reinforce {
		reminder = ""
	}
	tokens, canReinforce, inspected := capabilityPromptTokens(request, estimatedTokens, upstream, settings, reminder)
	action := ""
	if enforce && (tokens > limit || limit == 0) {
		if profile.Strategy == "reroute" {
			if responses && !inspected {
				return request, "reject"
			}
			return request, "reroute"
		}
		if profile.Strategy != "trim" || settings.PassThroughBodyEnabled || !inspected {
			return request, "reject"
		}
		trimmed := trimCapabilityHistory(request, upstream, tokens-limit)
		if trimmed == nil {
			return request, "reject"
		}
		tokens, canReinforce, inspected = capabilityPromptTokens(trimmed, 0, upstream, settings, reminder)
		if !inspected || tokens > limit {
			return request, "reject"
		}
		request = trimmed
		action = "trim"
	}

	// Never trim additional turns or reject a request just to fit a reminder.
	if !canReinforce || !inspected || tokens < profile.ReinforceAt ||
		(bounded && limit-tokens < max(EstimateTokenByModel(upstream, reminder), (len(reminder)+5)/6)+6) {
		return request, action
	}
	if reinforced := reinforceCapabilityPrompt(request, upstream, reminder, settings); reinforced != nil {
		if action == "" {
			action = "reinforce"
		}
		return reinforced, action
	}
	return request, action
}

const (
	maxCapabilityMessages    = 4096
	maxCapabilitySystemBytes = 256 << 10
	maxCapabilityInputBytes  = 4 << 20
)

// The request already went through the relay's tokenizer. Protection should
// not run BPE over long unbroken strings or recursively marshal client data.
// Limit extra work per attempt, including when global token counting is off.
type capabilityMeter struct {
	model      string
	scanned    int
	nodes      int
	incomplete bool
}

func (m *capabilityMeter) text(s string) int {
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

func (m *capabilityMeter) raw(data json.RawMessage) int {
	if len(data) > 4096 {
		return (len(data) + 3) / 4
	}
	return m.text(string(data))
}

// Dynamic tool arguments and schemas can contain deeply nested arbitrary JSON.
// Count their content without allocating a second serialized copy.
func (m *capabilityMeter) structured(v any, depth int) int {
	if v == nil && depth == 0 {
		return 0
	}
	m.nodes++
	if depth > 16 || m.nodes > maxCapabilityMessages {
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
		if len(data) > maxCapabilityMessages-m.nodes {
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
		if len(data) > maxCapabilityMessages-m.nodes {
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

// EstimateCapabilityInput recomputes input from the protected request after a
// history trim. This text-only estimate deliberately does not load remote media.
func EstimateCapabilityInput(request dto.Request, upstream string, settings dto.ChannelSettings) int {
	tokens, _, _ := capabilityPromptTokens(request, 0, upstream, settings, "")
	return tokens
}

// Reuse the existing media-aware estimate. Supplement it only with fields
// missing in the provider's token metadata. When the scan is incomplete skip
// optional edits, while still enforcing known limits on the initial estimate.
func capabilityPromptTokens(request dto.Request, estimated int, upstream string, settings dto.ChannelSettings, reminder string) (tokens int, canReinforce, inspected bool) {
	m := capabilityMeter{model: upstream}
	canReinforce = reminder != ""
	alreadyHasSystem := false
	base, extra, plainBytes := 0, 0, 0
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if r == nil || len(r.Messages) > maxCapabilityMessages || len(r.Tools) > maxCapabilityMessages {
			return estimated, false, false
		}
		role := (&dto.GeneralOpenAIRequest{Model: upstream}).GetSystemRoleName()
		for idx, msg := range r.Messages {
			alreadyHasSystem = alreadyHasSystem || msg.Role == role || (idx == 0 && msg.Role == "system")
			if text, ok := msg.Content.(string); ok {
				plainBytes += len(text)
			}
			if estimated <= 0 {
				base += 4 + m.content(msg.Content)
				if msg.Name != nil {
					base += m.text(*msg.Name)
				}
			}
			extra += m.raw(msg.ToolCalls)
			if msg.ReasoningContent != nil {
				extra += m.text(*msg.ReasoningContent)
			}
			if msg.Reasoning != nil {
				extra += m.text(*msg.Reasoning)
			}
		}
		if estimated <= 0 {
			for _, tool := range r.Tools {
				base += 8 + m.text(tool.Function.Name) + m.text(tool.Function.Description) + m.raw(tool.Function.Parameters)
			}
		}
		extra += m.raw(r.Functions)
		if r.ResponseFormat != nil {
			extra += m.raw(r.ResponseFormat.JsonSchema)
		}
	case *dto.ClaudeRequest:
		if r == nil || len(r.Messages) > maxCapabilityMessages {
			return estimated, false, false
		}
		alreadyHasSystem = r.System != nil
		plainBytes += len(r.GetStringSystem())
		if estimated <= 0 {
			base += m.content(r.System) + m.structured(r.Tools, 0)
		}
		for _, msg := range r.Messages {
			if text, ok := msg.Content.(string); ok {
				plainBytes += len(text)
			}
			if estimated <= 0 {
				base += 4 + m.content(msg.Content)
			}
		}
		extra += m.raw(r.OutputFormat) + m.raw(r.OutputConfig)
	case *dto.GeminiChatRequest:
		if r == nil || len(r.Contents) > maxCapabilityMessages || len(r.Requests) > 0 {
			return estimated, false, false
		}
		if r.SystemInstructions != nil {
			if len(r.SystemInstructions.Parts) > maxCapabilityMessages {
				return estimated, false, false
			}
			alreadyHasSystem = len(r.SystemInstructions.Parts) > 0
			for _, part := range r.SystemInstructions.Parts {
				extra += m.text(part.Text)
			}
		}
		extra += m.raw(r.Tools) + m.raw(r.GenerationConfig.ResponseJsonSchema) + m.structured(r.GenerationConfig.ResponseSchema, 0)
		for _, content := range r.Contents {
			m.nodes += len(content.Parts)
			if m.nodes > maxCapabilityMessages {
				return estimated, false, false
			}
			for _, part := range content.Parts {
				plainBytes += len(part.Text)
				if estimated <= 0 {
					base += m.text(part.Text)
				}
				if call := part.FunctionCall; call != nil {
					extra += m.text(call.FunctionName) + m.structured(call.Arguments, 0)
				}
				if result := part.FunctionResponse; result != nil {
					extra += m.text(result.Name) + m.structured(result.Response, 0)
				}
			}
		}
	case *dto.OpenAIResponsesRequest:
		if r == nil || len(r.Input) > maxCapabilityInputBytes || len(r.Instructions) > maxCapabilitySystemBytes {
			return estimated, false, false
		}
		alreadyHasSystem = len(r.Instructions) > 0
		if estimated <= 0 {
			base += m.raw(r.Instructions) + m.raw(r.Tools) + m.raw(r.Text) + m.raw(r.ToolChoice) + m.raw(r.Prompt) + m.raw(r.Metadata)
		}
		var privileged strings.Builder
		gjson.ParseBytes(r.Input).ForEach(func(_, item gjson.Result) bool {
			m.nodes++
			kind := item.Get("type").Str
			if m.nodes > maxCapabilityMessages || kind == "item_reference" {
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
				if canReinforce {
					if role := item.Get("role").Str; role == "system" || role == "developer" {
						canReinforce = appendCapabilityInstruction(&privileged, content)
					}
				}
			}
			if content.Type == gjson.String {
				plainBytes += len(content.Str)
				if estimated <= 0 {
					base += m.text(content.Str)
				}
			} else if estimated <= 0 && content.IsArray() {
				content.ForEach(func(_, part gjson.Result) bool {
					m.nodes++
					if m.nodes > maxCapabilityMessages {
						m.incomplete = true
						return false
					}
					base += m.text(part.Get("text").Str)
					return true
				})
			}
			return !m.incomplete
		})
		if canReinforce && privileged.Len() > 0 {
			text := privileged.String()
			canReinforce = !strings.Contains(text, reminder) && !strings.Contains(strings.ReplaceAll(text, "\n", ""), reminder)
		}
	default:
		return estimated, false, false
	}
	tokens = max(base, estimated, (plainBytes+5)/6)
	if settings.SystemPrompt != "" && !settings.PassThroughBodyEnabled && (!alreadyHasSystem || settings.SystemPromptOverride) {
		channelPrompt := settings.SystemPrompt
		extra += m.text(channelPrompt) + 4
		canReinforce = canReinforce && len(channelPrompt) <= maxCapabilitySystemBytes && !strings.Contains(channelPrompt, reminder)
	}
	if extra > math.MaxInt-tokens {
		return math.MaxInt, false, false
	}
	return tokens + extra, canReinforce, !m.incomplete
}

func (m *capabilityMeter) content(value any) int {
	if text, ok := value.(string); ok {
		return m.text(text)
	}
	var tokens int
	switch parts := value.(type) {
	case []any:
		m.nodes += len(parts)
		if m.nodes > maxCapabilityMessages {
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
		if m.nodes > maxCapabilityMessages {
			m.incomplete = true
			return 0
		}
		for i := range parts {
			tokens += m.text(parts[i].GetText())
		}
	}
	return tokens
}

// Inspect only the fixed top-level DTO, never a client's nested values.
// Keep an allowlist so a new tool, cache or conversation field cannot silently
// become eligible for trimming. All allowed fields survive on the typed copy.
func plainCapabilityParameters(request dto.Request) bool {
	value := reflect.ValueOf(request).Elem()
	for i := 0; i < value.NumField(); i++ {
		field := value.Field(i)
		if field.IsZero() {
			continue
		}
		switch value.Type().Field(i).Name {
		case "Messages", "Contents", "Model", "Stream", "StreamOptions", "Temperature", "TopP", "TopK",
			"N", "Stop", "StopSequences", "MaxTokens", "MaxCompletionTokens", "MaxOutputTokens", "Seed",
			"FrequencyPenalty", "PresencePenalty", "User", "SafetyIdentifier", "ServiceTier", "Store":
		case "Input":
			if _, ok := request.(*dto.OpenAIResponsesRequest); !ok {
				return false
			}
		case "System":
			if _, ok := field.Interface().(string); !ok {
				return false
			}
		case "Instructions":
			if common.GetJsonType(field.Bytes()) != "string" {
				return false
			}
		case "SystemInstructions":
			for _, part := range field.Interface().(*dto.GeminiChatContent).Parts {
				if !plainGeminiPart(part) {
					return false
				}
			}
		case "GenerationConfig":
			config := field.Interface().(dto.GeminiChatGenerationConfig)
			config.MaxOutputTokens, config.TopK, config.TopP, config.Temperature, config.StopSequences, config.CandidateCount = nil, nil, nil, nil, nil, nil
			if !reflect.ValueOf(config).IsZero() {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func plainGeminiPart(part dto.GeminiPart) bool {
	if part.Text == "" {
		return false
	}
	part.Text = ""
	return reflect.ValueOf(part).IsZero()
}

// Trim complete, alternating text turns without serializing the full request
// (which may include large attachments). Check all messages before taking a
// new slice so no tool state, signature or interleaved instruction is lost.
func trimCapabilityHistory(request dto.Request, upstream string, excess int) dto.Request {
	if !plainCapabilityParameters(request) {
		return nil
	}
	type turn struct {
		role   string
		tokens int
	}
	m := capabilityMeter{model: upstream}
	assistant := "assistant"
	var history []turn
	var inputs []string
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		history = make([]turn, 0, len(r.Messages))
		for _, msg := range r.Messages {
			text, ok := msg.Content.(string)
			if !ok || msg.Name != nil || msg.Prefix != nil || msg.ReasoningContent != nil || msg.Reasoning != nil || len(msg.ToolCalls) > 0 || msg.ToolCallId != "" {
				return nil
			}
			history = append(history, turn{msg.Role, m.text(text) + 4})
		}
	case *dto.ClaudeRequest:
		history = make([]turn, 0, len(r.Messages))
		for _, msg := range r.Messages {
			if !msg.IsStringContent() || len(msg.OutputConfig) > 0 {
				return nil
			}
			history = append(history, turn{msg.Role, m.text(msg.GetStringContent()) + 4})
		}
	case *dto.GeminiChatRequest:
		assistant = "model"
		history = make([]turn, 0, len(r.Contents))
		for _, msg := range r.Contents {
			if len(msg.Parts) == 0 {
				return nil
			}
			cost := 0
			for _, part := range msg.Parts {
				if !plainGeminiPart(part) {
					return nil
				}
				cost += m.text(part.Text)
			}
			history = append(history, turn{msg.Role, cost})
		}
	case *dto.OpenAIResponsesRequest:
		if common.GetJsonType(r.Input) != "array" || !gjson.ValidBytes(r.Input) {
			return nil
		}
		valid := true
		gjson.ParseBytes(r.Input).ForEach(func(_, item gjson.Result) bool {
			var role, text gjson.Result
			hasType := false
			item.ForEach(func(key, value gjson.Result) bool {
				switch key.Str {
				case "type":
					valid = !hasType && value.Str == "message"
					hasType = true
				case "role":
					valid = !role.Exists() && value.Type == gjson.String
					role = value
				case "content":
					valid = !text.Exists() && value.Type == gjson.String
					text = value
				default:
					valid = false
				}
				return valid
			})
			if !valid || !role.Exists() || !text.Exists() {
				valid = false
				return false
			}
			inputs = append(inputs, item.Raw)
			history = append(history, turn{role.Str, m.text(text.Str)})
			return true
		})
		if !valid {
			return nil
		}
	default:
		return nil
	}

	first, keep := 0, 0
	for i, msg := range history {
		if i == first && (msg.role == "system" || msg.role == "developer") {
			first++
			continue
		}
		user := (i-first)%2 == 0
		if (user && msg.role != "user") || (!user && msg.role != assistant) {
			return nil
		}
		if keep == 0 {
			excess -= msg.tokens
			if !user && excess <= 0 {
				keep = i + 1
			}
		}
	}
	if keep <= first || (len(history)-first)%2 != 1 {
		return nil
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		clone := *r
		clone.Messages = slices.Concat(r.Messages[:first], r.Messages[keep:])
		return &clone
	case *dto.ClaudeRequest:
		clone := *r
		clone.Messages = slices.Concat(r.Messages[:first], r.Messages[keep:])
		return &clone
	case *dto.GeminiChatRequest:
		clone := *r
		clone.Contents = slices.Concat(r.Contents[:first], r.Contents[keep:])
		return &clone
	case *dto.OpenAIResponsesRequest:
		clone := *r
		clone.Input = []byte{'['}
		for i, raw := range inputs {
			if i >= first && i < keep {
				continue
			}
			if len(clone.Input) > 1 {
				clone.Input = append(clone.Input, ',')
			}
			clone.Input = append(clone.Input, raw...)
		}
		clone.Input = append(clone.Input, ']')
		return &clone
	}
	return nil
}

// Inspect only recognized text blocks. Joining fragments once also catches a
// reminder split across multiple blocks without repeatedly copying prefixes.
type capabilityInstructionScan struct {
	parts, bytes int
}

func (s *capabilityInstructionScan) canAppend(content any, reminder string) bool {
	if text, ok := content.(string); ok {
		s.bytes += len(text)
		return s.bytes <= maxCapabilitySystemBytes && !strings.Contains(text, reminder)
	}
	var combined strings.Builder
	var count int
	switch blocks := content.(type) {
	case []any:
		count = len(blocks)
	case []dto.ClaudeMediaMessage:
		count = len(blocks)
	case []dto.MediaContent:
		count = len(blocks)
	case []dto.GeminiPart:
		count = len(blocks)
	default:
		return false
	}
	s.parts += count
	if s.parts > maxCapabilityMessages {
		return false
	}
	for i := 0; i < count; i++ {
		var text string
		switch blocks := content.(type) {
		case []any:
			block, _ := blocks[i].(map[string]any)
			kind, _ := block["type"].(string)
			if kind != "text" && kind != "input_text" {
				return false
			}
			text, _ = block["text"].(string)
		case []dto.ClaudeMediaMessage:
			text = blocks[i].GetText()
		case []dto.MediaContent:
			text = blocks[i].Text
		case []dto.GeminiPart:
			text = blocks[i].Text
		}
		s.bytes += len(text)
		if text == "" || s.bytes > maxCapabilitySystemBytes {
			return false
		}
		combined.WriteString(text)
	}
	return !strings.Contains(combined.String(), reminder)
}

// Reinforce the system/developer role only. Never put trusted instructions into
// user text. A newly-created system field must retain the channel default,
// which the relay would otherwise skip when concatenation is turned off.
func reinforceCapabilityPrompt(request dto.Request, upstream, reminder string, settings dto.ChannelSettings) dto.Request {
	fallback := settings.SystemPrompt
	if settings.SystemPromptOverride {
		fallback = ""
	}
	var scan capabilityInstructionScan
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		last := len(r.Messages) - 1
		if last < 0 || r.Messages[last].Role != "user" {
			return nil
		}
		role := (&dto.GeneralOpenAIRequest{Model: upstream}).GetSystemRoleName()
		for i, msg := range r.Messages {
			if msg.Role != "system" && msg.Role != "developer" {
				continue
			}
			if msg.Role == role || (i == 0 && msg.Role == "system") {
				fallback = ""
			}
			if !scan.canAppend(msg.Content, reminder) {
				return nil
			}
		}
		clone := *r
		clone.Messages = make([]dto.Message, 0, len(r.Messages)+2)
		if fallback != "" {
			clone.Messages = append(clone.Messages, dto.Message{Role: role, Content: fallback})
		}
		clone.Messages = append(clone.Messages, r.Messages[:last]...)
		clone.Messages = append(clone.Messages, dto.Message{Role: role, Content: reminder}, r.Messages[last])
		return &clone
	case *dto.ClaudeRequest:
		clone := *r
		if r.System != nil && !scan.canAppend(r.System, reminder) {
			return nil
		}
		switch old := r.System.(type) {
		case nil:
			clone.System = appendCapabilityReminder(fallback, reminder)
		case string:
			clone.System = appendCapabilityReminder(old, reminder)
		case []any:
			clone.System = append(slices.Clone(old), map[string]any{"type": "text", "text": reminder})
		case []dto.ClaudeMediaMessage:
			clone.System = append(slices.Clone(old), dto.ClaudeMediaMessage{Type: "text", Text: &reminder})
		default:
			return nil
		}
		return &clone
	case *dto.GeminiChatRequest:
		if len(r.Requests) > 0 {
			return nil
		}
		clone := *r
		system := dto.GeminiChatContent{}
		if r.SystemInstructions != nil && len(r.SystemInstructions.Parts) > 0 {
			system = *r.SystemInstructions
			if !scan.canAppend(system.Parts, reminder) {
				return nil
			}
			system.Parts = slices.Clone(system.Parts)
		} else if fallback != "" {
			system.Parts = []dto.GeminiPart{{Text: fallback}}
		}
		system.Parts = append(system.Parts, dto.GeminiPart{Text: reminder})
		clone.SystemInstructions = &system
		return &clone
	case *dto.OpenAIResponsesRequest:
		old := fallback
		if len(r.Instructions) > 0 && (common.GetJsonType(r.Instructions) != "string" || common.Unmarshal(r.Instructions, &old) != nil) {
			return nil
		}
		if strings.Contains(old, reminder) {
			return nil
		}
		clone := *r
		clone.Instructions, _ = common.Marshal(appendCapabilityReminder(old, reminder))
		return &clone
	}
	return nil
}

func appendCapabilityReminder(original, reminder string) string {
	if original == "" {
		return reminder
	}
	return original + "\n" + reminder
}
