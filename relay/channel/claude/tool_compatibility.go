package claude

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	errClaudeToolResponse = errors.New("invalid or incomplete Claude tool response")
	errClaudeStreamWrite  = errors.New("Claude stream write failed")
)

// The wire reader and DTO decoder disagree on duplicate and case-variant
// fields. Check the envelope before choosing text to turn into executable calls.
func unambiguousClaudeObject(object gjson.Result) bool {
	if !object.IsObject() {
		return false
	}
	seen := make(map[string]bool)
	valid := true
	object.ForEach(func(key, _ gjson.Result) bool {
		name := strings.ToLower(key.Str)
		switch name {
		case "type", "role", "content", "content_block", "message", "delta", "index", "error", "stop_reason", "refusal", "text", "name", "id", "input", "partial_json":
			valid = key.Str == name && !seen[name]
			seen[name] = true
		}
		return valid
	})
	return valid
}

func claudeToolEnvelope(data string) (gjson.Result, error) {
	if len(data) > toolcompat.MaxResponseBytes {
		return gjson.Result{}, toolcompat.ErrResponseTooLarge
	}
	if common.UnmarshalJsonStr(data, &struct{}{}) != nil {
		return gjson.Result{}, errClaudeToolResponse
	}
	root := gjson.Parse(data)
	if !unambiguousClaudeObject(root) {
		return gjson.Result{}, errClaudeToolResponse
	}
	if err := toolcompat.CheckResponseValues(root); err != nil {
		return gjson.Result{}, err
	}
	// A tiny JSON object expands to a large ClaudeMediaMessage. Bound the
	// number of blocks before the normal handler allocates the DTO slice.
	if root.Get("content.1024").Exists() {
		return gjson.Result{}, toolcompat.ErrResponseTooLarge
	}
	return root, nil
}

// Citations, filters or other payloads attached to text must survive intact.
func plainClaudeText(block gjson.Result) bool {
	plain := true
	block.ForEach(func(key, _ gjson.Result) bool {
		plain = key.Str == "type" || key.Str == "text"
		return plain
	})
	return plain
}

func adaptClaudeTools(policy *toolcompat.Policy, response *dto.ClaudeResponse, root gjson.Result, data []byte) ([]byte, error) {
	if response.Type == "error" || response.Error != nil || response.StopReason == "" {
		return nil, errClaudeToolResponse
	}
	var native int
	var text string
	refused := root.Get("refusal").Type != gjson.Null
	canParse := response.Type == "message" && (response.Role == "" || response.Role == "assistant") &&
		response.StopReason == "end_turn" && response.Completion == ""
	blocks := root.Get("content").Array()
	if len(blocks) != len(response.Content) {
		return nil, errClaudeToolResponse
	}
	for i, block := range response.Content {
		if !unambiguousClaudeObject(blocks[i]) {
			return nil, errClaudeToolResponse
		}
		refused = refused || block.Type == "refusal" || blocks[i].Get("refusal").Type != gjson.Null
		switch block.Type {
		case "tool_use":
			if strings.TrimSpace(block.Name) == "" {
				return nil, errClaudeToolResponse
			}
			native++
			if err := policy.CheckNative(block.Name, native); err != nil {
				return nil, err
			}
			// Preserve argument integers in converted Chat and Responses replies.
			if input := blocks[i].Get("input"); input.IsObject() {
				response.Content[i].Input = json.RawMessage(input.Raw)
			}
		case "thinking", "redacted_thinking":
		case "text":
			canParse = canParse && i == len(blocks)-1 && plainClaudeText(blocks[i])
			text = block.GetText()
		default:
			canParse = false
		}
	}
	if native > 0 || refused || (response.StopReason != "end_turn" && response.StopReason != "tool_use") {
		return data, nil
	}
	if !canParse {
		text = ""
	}
	calls, err := policy.ResolveText(text)
	if err != nil || len(calls) == 0 {
		return data, err
	}
	// Keep upstream thinking signatures, metadata and the original usage bytes.
	content := response.Content[:len(response.Content)-1]
	raw := make([]json.RawMessage, 0, len(content)+len(calls))
	for _, block := range blocks[:len(content)] {
		raw = append(raw, json.RawMessage(block.Raw))
	}
	for _, call := range calls {
		block := dto.ClaudeMediaMessage{Type: "tool_use", Id: call.ID, Name: call.Function.Name, Input: json.RawMessage(call.Function.Arguments)}
		encoded, err := common.Marshal(block)
		if err != nil {
			return nil, err
		}
		content = append(content, block)
		raw = append(raw, encoded)
	}
	response.Content, response.StopReason = content, "tool_use"
	encoded, err := common.Marshal(raw)
	if err != nil {
		return nil, err
	}
	data, err = sjson.SetRawBytes(data, "content", encoded)
	if err != nil {
		return nil, err
	}
	return sjson.SetBytes(data, "stop_reason", "tool_use")
}

// Keep only a single possible text block. Plain auto output is released as
// soon as its prefix rules out a call. Never synthesize before message_stop.
type claudeToolStream struct {
	policy           *toolcompat.Policy
	started, stopped bool
	index, native    int
	block            string
	plain            bool
	refused          bool
	text             strings.Builder
	pending          []string
	wire             int
	terminal         string
}

func (s *claudeToolStream) releaseText(data string) []string {
	s.plain = true
	frames := append(s.pending, data)
	s.pending = nil
	s.text.Reset()
	return frames
}

func (s *claudeToolStream) frame(data string, info *ClaudeResponseInfo, converted bool) ([]string, error) {
	root, err := claudeToolEnvelope(data)
	if err != nil {
		return nil, err
	}
	kind := root.Get("type").Str
	if root.Get("error").Type != gjson.Null || kind == "error" {
		s.policy.EmbeddedError([]byte(data))
		if root.Get("error.type").Str == "" && root.Get("error").Type != gjson.String {
			return nil, errClaudeToolResponse
		}
		return []string{data}, nil
	}
	if kind == "ping" {
		return []string{data}, nil
	}
	s.refused = s.refused || root.Get("refusal").Type != gjson.Null || root.Get("stop_reason").Str != ""
	if s.stopped || !s.started && kind != "message_start" || s.terminal != "" && kind != "message_stop" {
		return nil, errClaudeToolResponse
	}
	if strings.HasPrefix(kind, "content_block_") {
		index := root.Get("index")
		if index.Type != gjson.Number || index.Num != float64(s.index) || s.index >= 1024 {
			return nil, errClaudeToolResponse
		}
	}
	var piece string
	switch kind {
	case "message_start":
		message := root.Get("message")
		content := message.Get("content")
		if s.started || !unambiguousClaudeObject(message) || content.Exists() && (!content.IsArray() || content.Get("0").Exists()) {
			return nil, errClaudeToolResponse
		}
		s.started = true
		role := message.Get("role").Str
		s.refused = s.refused || message.Get("refusal").Type != gjson.Null || message.Get("stop_reason").Str != ""
		s.plain = (s.policy.NativeOnly || len(s.policy.Allowed) == 0) && !s.policy.Required || role != "" && role != "assistant"
	case "content_block_start":
		block := root.Get("content_block")
		if s.block != "" || !unambiguousClaudeObject(block) || block.Get("type").Str == "" {
			return nil, errClaudeToolResponse
		}
		s.block = block.Get("type").Str
		s.refused = s.refused || s.block == "refusal" || block.Get("refusal").Type != gjson.Null
		switch s.block {
		case "tool_use":
			if strings.TrimSpace(block.Get("name").Str) == "" {
				return nil, errClaudeToolResponse
			}
			s.native++
			if err := s.policy.CheckNative(block.Get("name").Str, s.native); err != nil {
				return nil, err
			}
			s.plain = true
		case "thinking", "redacted_thinking":
		case "text":
			if text := block.Get("text"); text.Exists() && text.Type != gjson.String {
				return nil, errClaudeToolResponse
			}
			piece = block.Get("text").Str
			s.plain = s.plain || !plainClaudeText(block)
		default:
			s.plain = true
		}
		// Two content blocks must not be concatenated into one tool call.
		s.plain = s.plain || len(s.pending) > 0
	case "content_block_delta":
		delta := root.Get("delta")
		if s.block == "" || !unambiguousClaudeObject(delta) {
			return nil, errClaudeToolResponse
		}
		s.refused = s.refused || delta.Get("refusal").Type != gjson.Null
		switch delta.Get("type").Str {
		case "text_delta":
			if s.block != "text" || delta.Get("text").Type != gjson.String {
				return nil, errClaudeToolResponse
			}
			piece = delta.Get("text").Str
			s.plain = s.plain || !plainClaudeText(delta)
		case "input_json_delta":
			if s.block != "tool_use" || delta.Get("partial_json").Type != gjson.String {
				return nil, errClaudeToolResponse
			}
		default:
			s.plain = s.plain || s.block == "text"
		}
	case "content_block_stop":
		if s.block == "" {
			return nil, errClaudeToolResponse
		}
		s.index++
		s.block = ""
	case "message_delta":
		if s.block != "" || !unambiguousClaudeObject(root.Get("delta")) || root.Get("delta.stop_reason").Str == "" {
			return nil, errClaudeToolResponse
		}
		s.terminal = data
		return nil, nil
	case "message_stop":
		if s.terminal == "" {
			return nil, errClaudeToolResponse
		}
		s.stopped = true
		return s.finish(data, info, converted)
	default:
		s.plain = true
	}
	if s.plain || s.refused {
		return s.releaseText(data), nil
	}
	if s.block != "text" && len(s.pending) == 0 {
		return []string{data}, nil
	}
	if len(piece) > toolcompat.MaxCallBytes-s.text.Len() || len(data) > 4*toolcompat.MaxCallBytes-s.wire {
		// Don't apply the call budget to a large first ordinary text delta.
		head := s.text.String()[:min(256, s.text.Len())] + piece[:min(256, len(piece))]
		if s.policy.Required || s.policy.PossiblePrefix(head) {
			return nil, toolcompat.ErrResponseTooLarge
		}
		return s.releaseText(data), nil
	}
	s.text.WriteString(piece)
	if !s.policy.Required && !s.policy.PossiblePrefix(s.text.String()) {
		return s.releaseText(data), nil
	}
	s.wire += len(data)
	s.pending = append(s.pending, data)
	return nil, nil
}

func (s *claudeToolStream) finish(stop string, info *ClaudeResponseInfo, converted bool) ([]string, error) {
	terminal := gjson.Parse(s.terminal)
	reason := terminal.Get("delta.stop_reason").Str
	var calls []dto.ToolCallResponse
	if s.native == 0 && !s.refused && (reason == "end_turn" || reason == "tool_use") && terminal.Get("delta.refusal").Type == gjson.Null {
		text := s.text.String()
		if reason != "end_turn" {
			text = ""
		}
		var err error
		calls, err = s.policy.ResolveText(text)
		if err != nil {
			return nil, err
		}
	}
	if len(calls) == 0 {
		return append(s.pending, s.terminal, stop), nil
	}
	delta, err := sjson.Set(s.terminal, "delta.stop_reason", "tool_use")
	if err != nil {
		return nil, err
	}
	// FormatClaudeResponseInfo counts text deltas, not JSON deltas. Keep
	// the model's actual text for fallback usage when output_tokens is absent.
	info.ResponseText.WriteString(s.text.String())
	frames := make([]string, 0, 3*len(calls)+2)
	for i, call := range calls {
		index := s.index - 1 + i
		if converted {
			index = i
		}
		for _, event := range []dto.ClaudeResponse{
			{Type: "content_block_start", Index: &index, ContentBlock: &dto.ClaudeMediaMessage{Type: "tool_use", Id: call.ID, Name: call.Function.Name, Input: map[string]any{}}},
			{Type: "content_block_delta", Index: &index, Delta: &dto.ClaudeMediaMessage{Type: "input_json_delta", PartialJson: &call.Function.Arguments}},
			{Type: "content_block_stop", Index: &index},
		} {
			encoded, err := common.Marshal(event)
			if err != nil {
				return nil, err
			}
			frames = append(frames, string(encoded))
		}
	}
	return append(frames, delta, stop), nil
}

func scanClaudeStream(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, parsed *ClaudeResponseInfo, emit func(string, *helper.StreamResult)) *types.NewAPIError {
	if info.ChannelMeta == nil || info.ToolCompatibility == nil {
		helper.StreamScannerHandler(c, resp, info, emit)
		return nil
	}
	if resp == nil || resp.Body == nil {
		return toolcompat.ResponseError(errClaudeToolResponse)
	}
	stream := &claudeToolStream{policy: info.ToolCompatibility}
	body, _ := resp.Body.(*toolcompat.ResponseBody)
	var apiErr *types.NewAPIError
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if body != nil && body.Overflowed() {
			apiErr = toolcompat.ResponseError(toolcompat.ErrResponseTooLarge)
			sr.Stop(apiErr)
			return
		}
		frames, err := stream.frame(data, parsed, info.RelayFormat != types.RelayFormatClaude)
		if err != nil {
			apiErr = toolcompat.ResponseError(err)
			sr.Stop(apiErr)
			return
		}
		for _, frame := range frames {
			emit(frame, sr)
			if sr.IsStopped() {
				return
			}
		}
		if stream.stopped {
			sr.Done()
		}
	})
	// A read error can leave the scanner with a partial event. Report the
	// original limit violation even if that event was invalid JSON.
	if body != nil && body.Overflowed() {
		return toolcompat.ResponseError(toolcompat.ErrResponseTooLarge)
	}
	if apiErr == nil && !stream.stopped {
		return toolcompat.ResponseError(errClaudeToolResponse)
	}
	return apiErr
}
