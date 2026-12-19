package claude

import (
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func claudeCapabilityOutput(block *dto.ClaudeMediaMessage) bool {
	if block == nil {
		return false
	}
	switch block.Type {
	case "text", "text_delta":
		return relaycommon.HasAnswerText(block.GetText())
	case "tool_use", "server_tool_use":
		return strings.TrimSpace(block.Name) != ""
	}
	return false
}

func claudeIncomplete(reason string) bool {
	return reason == "max_tokens" || reason == "model_context_window_exceeded" || strings.EqualFold(reason, "refusal")
}

func claudeCapabilityMessage(r *dto.ClaudeResponse) bool {
	if r.Error != nil || claudeIncomplete(r.StopReason) ||
		(r.Type != "" && r.Type != "message") || (r.Role != "" && r.Role != "assistant") {
		return false
	}
	for i := range r.Content {
		if claudeCapabilityOutput(&r.Content[i]) {
			return true
		}
	}
	return false
}

// Only retain flags from decoded upstream events. A relay can synthesize a
// downstream terminal event even if the upstream closed before message_stop.
type claudeCapabilityStream struct {
	started, output, stopped, invalid bool
	visible, thinking, allowed, tool  bool
}

// Capability evidence is deliberately stricter than a billable result.
// These fields also cover streams collected with learning disabled.
func (s *claudeCapabilityStream) observeBlock(block *dto.ClaudeMediaMessage) {
	if block == nil {
		return
	}
	switch block.Type {
	case "tool_use":
		s.tool = s.tool || strings.TrimSpace(block.Name) != ""
	case "thinking", "thinking_delta", "redacted_thinking":
		s.thinking = true
	case "refusal":
		s.allowed = true
	case "image", "document":
		if block.Source != nil {
			data, _ := block.Source.Data.(string)
			s.visible = s.visible || relaycommon.HasAnswerText(data) || relaycommon.HasAnswerText(block.Source.Url)
		}
	case "web_search_tool_result":
		_, completed := block.Content.([]any)
		s.visible = s.visible || completed
	case "web_fetch_tool_result":
		content, _ := block.Content.(map[string]any)
		s.visible = s.visible || content["type"] == "web_fetch_result"
	case "code_execution_tool_result":
		content, _ := block.Content.(map[string]any)
		s.visible = s.visible || content["type"] == "code_execution_result"
	default:
		s.visible = s.visible || claudeCapabilityOutput(block)
	}
}

func (s *claudeCapabilityStream) observe(r *dto.ClaudeResponse) {
	s.visible = s.visible || relaycommon.HasAnswerText(r.Completion)
	s.observeBlock(r.ContentBlock)
	s.observeBlock(r.Delta)
	for i := range r.Content {
		s.observeBlock(&r.Content[i])
	}
	reason := r.StopReason
	if r.Delta != nil && r.Delta.StopReason != nil {
		reason = *r.Delta.StopReason
	}
	switch reason {
	case "max_tokens", "model_context_window_exceeded", "refusal", "stop_sequence", "pause_turn", "content_filter":
		s.allowed = true
	}

	if r.Error != nil || r.Type == "error" || claudeIncomplete(r.StopReason) ||
		(r.Delta != nil && r.Delta.StopReason != nil && claudeIncomplete(*r.Delta.StopReason)) {
		s.invalid = true
		return
	}
	switch r.Type {
	case "message_start":
		if s.started || r.Message == nil || (r.Message.Role != "" && r.Message.Role != "assistant") {
			s.invalid = true
		}
		s.started = true
	case "content_block_start", "content_block_delta":
		if !s.started || s.stopped {
			s.invalid = true
		}
		s.output = s.output || claudeCapabilityOutput(r.ContentBlock) || claudeCapabilityOutput(r.Delta)
	case "message_stop":
		s.stopped = true
	}
}

func (s *claudeCapabilityStream) complete() bool {
	return s.started && s.output && s.stopped && !s.invalid
}

func (s *claudeCapabilityStream) failure() string {
	if s.allowed || s.visible || s.tool {
		return ""
	}
	if s.thinking {
		return "reasoning_only"
	}
	return "empty"
}
