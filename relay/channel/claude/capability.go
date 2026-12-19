package claude

import (
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

func claudeCapabilityOutput(block *dto.ClaudeMediaMessage) bool {
	if block == nil {
		return false
	}
	switch block.Type {
	case "text", "text_delta":
		return strings.TrimSpace(block.GetText()) != ""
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
}

func (s *claudeCapabilityStream) observe(r *dto.ClaudeResponse) {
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
