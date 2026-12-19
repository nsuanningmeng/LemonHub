package claude

import (
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func claudeIncomplete(reason string) bool {
	return reason == "max_tokens" || reason == "model_context_window_exceeded" || strings.EqualFold(reason, "refusal")
}

// Track output that can be delivered and billed across Claude messages and streams.
type claudeAnswerQuality struct {
	stopped, visible, thinking, allowed, tool bool
	reportedToolOutput                        bool
}

func (s *claudeAnswerQuality) observeBlock(block *dto.ClaudeMediaMessage) {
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
	case "text", "text_delta":
		s.visible = s.visible || relaycommon.HasAnswerText(block.GetText())
	case "server_tool_use":
		s.visible = s.visible || strings.TrimSpace(block.Name) != ""
	}
}

func (s *claudeAnswerQuality) observe(r *dto.ClaudeResponse) {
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

	if r.Type == "message_stop" && r.Error == nil && !claudeIncomplete(r.StopReason) && !claudeIncomplete(reason) {
		s.stopped = true
	}
}

func (s *claudeAnswerQuality) failure() string {
	if s.allowed || s.visible || s.tool {
		return ""
	}
	if s.thinking {
		return "reasoning_only"
	}
	return "empty"
}
