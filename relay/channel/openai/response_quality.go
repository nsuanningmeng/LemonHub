package openai

import (
	"bytes"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Only inspect decoded output. Usage, roles, finish and reasoning by
// themselves are not evidence of a deliverable answer. A limit or safety
// terminal is a legitimate outcome even if the provider withheld all text.
type answerQuality struct {
	visible, thinking, allowed          bool
	tool, expectsTool, finished, failed bool
	convertedResponses, textDeltaSent   bool
}

func (q answerQuality) failure() string {
	switch {
	case q.failed:
		return "stream_error"
	case q.allowed:
		return ""
	case q.expectsTool && !q.tool:
		return "invalid_tool"
	case q.visible || q.tool:
		return ""
	case q.thinking:
		return "reasoning_only"
	default:
		return "empty"
	}
}

func (q answerQuality) partial(usage *dto.Usage) *dto.Usage {
	if q.visible || q.tool && q.finished {
		return usage
	}
	return nil
}

func (q *answerQuality) finishChat(reason string, info *relaycommon.RelayInfo) {
	if reason == "" {
		return
	}
	q.finished = true
	switch strings.ToLower(reason) {
	case "length", "max_tokens", "content_filter", "safety", "refusal":
		q.allowed = true
	case "error", "failed":
		q.failed = true
	case "tool_calls", "function_call":
		q.expectsTool = true
	case "stop":
		// The first generated token may itself match an explicit stop sequence.
		if req, ok := info.Request.(*dto.GeneralOpenAIRequest); ok && req != nil && !q.thinking {
			switch stop := req.Stop.(type) {
			case string:
				q.allowed = q.allowed || stop != ""
			case []any:
				for _, value := range stop {
					if str, ok := value.(string); ok && str != "" {
						q.allowed = true
						break
					}
				}
			case []string:
				for _, value := range stop {
					if value != "" {
						q.allowed = true
						break
					}
				}
			}
		}
	}
}

// The Chat DTO omits legacy function_call and multimodal extension fields.
// Check for legacy calls even when an answer is present. Never use arbitrary
// vendor metadata, annotations or an empty audio object as an answer.
func (q *answerQuality) observeChatExtensions(choices gjson.Result, field string, info *relaycommon.RelayInfo) {
	// Raw extensions do not survive a typed conversion. A refusal remains
	// a valid safety outcome, but dropped media cannot justify settlement.
	raw := info.RelayFormat == types.RelayFormatOpenAI && (info.ChannelMeta == nil || !info.ChannelSetting.ForceFormat && (field != "delta" || !info.ChannelSetting.ThinkingToContent))
	choices.ForEach(func(_, choice gjson.Result) bool {
		part := choice.Get(field)
		if !raw {
			q.allowed = q.allowed || relaycommon.HasAnswerText(part.Get("refusal").Str)
			return !q.allowed
		}
		q.visible = q.visible || relaycommon.HasAnswerText(choice.Get("text").Str) || relaycommon.HasAnswerText(part.Get("refusal").Str) ||
			relaycommon.HasAnswerText(part.Get("audio.data").Str) || relaycommon.HasAnswerText(part.Get("audio.transcript").Str) || relaycommon.HasAnswerText(part.Get("images.0.image_url.url").Str)
		q.tool = q.tool || strings.TrimSpace(part.Get("function_call.name").Str) != ""
		return !q.tool
	})
}

func (q *answerQuality) observeChat(chunk *dto.ChatCompletionsStreamResponse, data string, info *relaycommon.RelayInfo) {
	for i := range chunk.Choices {
		choice := &chunk.Choices[i]
		q.visible = q.visible || relaycommon.HasAnswerText(choice.Delta.GetContentString())
		q.thinking = q.thinking || choice.Delta.GetReasoningContent() != ""
		for _, call := range choice.Delta.ToolCalls {
			q.tool = q.tool || strings.TrimSpace(call.Function.Name) != ""
		}
		if choice.FinishReason != nil {
			q.finishChat(*choice.FinishReason, info)
		}
	}
	if len(chunk.Choices) > 0 && data != "" && (!q.visible && !q.allowed || strings.Contains(data, `"function_call"`)) {
		q.observeChatExtensions(gjson.Get(data, "choices"), "delta", info)
	}
}

func noFunctionTools(info *relaycommon.RelayInfo) bool {
	if info.IsChannelTest || info.ChannelMeta != nil && info.ToolCheckUsed {
		return false
	}
	if info.ChannelMeta != nil && info.ResponseDeclarations != nil {
		return !info.ResponseDeclarations.HasClients() && !info.ResponseDeclarations.Inherits()
	}
	if req, ok := info.Request.(*dto.OpenAIResponsesRequest); ok && req != nil && info.GetFinalRequestRelayFormat() != types.RelayFormatOpenAIResponses {
		// A converted Chat request can only carry top-level declarations.
		converted := *req
		converted.Input = nil
		return toolcompat.NoDeclaredTools(&converted)
	}
	return toolcompat.NoDeclaredTools(info.Request)
}

func checkChatAnswer(info *relaycommon.RelayInfo, reply *dto.OpenAITextResponse, raw []byte) *types.NewAPIError {
	// Embeddings, moderation and other non-generation endpoints share OpenaiHandler.
	switch info.RelayMode {
	case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeCompletions, relayconstant.RelayModeGemini, relayconstant.RelayModeResponses, relayconstant.RelayModeUnknown:
	default:
		return nil
	}
	var q answerQuality
	for i := range reply.Choices {
		choice := &reply.Choices[i]
		switch content := choice.Content.(type) {
		case string:
			q.visible = q.visible || relaycommon.HasAnswerText(content)
		case []any:
			for _, part := range content {
				if item, ok := part.(map[string]any); ok {
					if info.RelayFormat != types.RelayFormatOpenAI && item["type"] != "text" {
						continue
					}
					text, _ := item["text"].(string)
					switch item["type"] {
					case "text", "output_text":
						q.visible = q.visible || relaycommon.HasAnswerText(text)
					case "image_url", "video_url", "audio", "refusal":
						kind := item["type"].(string)
						switch payload := item[kind].(type) {
						case string:
							q.visible = q.visible || relaycommon.HasAnswerText(payload)
						case map[string]any:
							for _, field := range []string{"url", "data", "transcript"} {
								if value, ok := payload[field].(string); ok && relaycommon.HasAnswerText(value) {
									q.visible = true
									break
								}
							}
						}
					}
				}
			}
		}
		q.thinking = q.thinking || choice.GetReasoningContent() != ""
		if len(choice.ToolCalls) > 0 && gjson.GetBytes(choice.ToolCalls, "0").Exists() {
			if noFunctionTools(info) {
				return info.MarkResponseFailure("invalid_tool", nil)
			}
			q.tool = q.tool || strings.TrimSpace(gjson.GetBytes(choice.ToolCalls, "0.function.name").Str) != ""
		}
		q.finishChat(choice.FinishReason, info)
	}
	if !q.visible && !q.allowed || bytes.Contains(raw, []byte(`"function_call"`)) {
		q.observeChatExtensions(gjson.GetBytes(raw, "choices"), "message", info)
	}
	if q.tool && noFunctionTools(info) {
		return info.MarkResponseFailure("invalid_tool", nil)
	}
	if reason := q.failure(); reason != "" {
		return info.MarkResponseFailure(reason, nil)
	}
	return nil
}

func (q *answerQuality) observeItem(item *dto.ResponsesOutput) {
	if item == nil {
		return
	}
	if q.convertedResponses {
		switch item.Type {
		case "message", "reasoning", dto.BuildInCallFunctionCall, "custom_tool_call":
		default:
			return
		}
	}
	switch item.Type {
	case "message":
		// ResponsesToChatStreamState skips the entire message snapshot
		// once it has streamed any text, including a whitespace delta.
		if q.convertedResponses && q.textDeltaSent {
			return
		}
		for _, part := range item.Content {
			if part.Type == "reasoning_text" || part.Type == "summary_text" {
				q.thinking = true
				continue
			}
			// Only count content that survives the Responses-to-Chat
			// conversion, including the compatible text/refusal forms.
			if q.convertedResponses && part.Type != "output_text" && part.Type != "text" && part.Type != "" && part.Refusal == "" {
				continue
			}
			if relaycommon.HasAnswerText(part.Text) || relaycommon.HasAnswerText(part.Refusal) {
				q.visible = true
			}
		}
	case "reasoning":
		q.thinking = true
	case dto.BuildInCallFunctionCall:
		if item.Status == "" || item.Status == "completed" {
			q.tool = q.tool || strings.TrimSpace(item.Name) != ""
			q.finished = q.finished || q.tool
			q.expectsTool = true
		}
	case "tool_search_call":
		if item.Execution == "client" && (item.Status == "" || item.Status == "completed") {
			q.expectsTool = true
			if strings.TrimSpace(item.CallId) != "" && gjson.ParseBytes(item.Arguments).IsObject() {
				q.tool, q.finished = true, true
			}
		}
	case dto.ResponsesOutputTypeImageGenerationCall:
		q.visible = q.visible || item.Status == "completed" && relaycommon.HasAnswerText(item.Result)
	case dto.BuildInCallWebSearchCall, dto.BuildInCallFileSearchCall, "code_interpreter_call", "computer_call", "custom_tool_call", "mcp_call", "mcp_approval_request", "local_shell_call", "shell_call", "apply_patch_call":
		q.visible = q.visible || item.Status == "" || item.Status == "completed"
	}
}

func (q *answerQuality) observeResponse(resp *dto.OpenAIResponsesResponse) {
	if resp == nil {
		return
	}
	if resp.IncompleteDetails != nil {
		switch resp.IncompleteDetails.Reason {
		case "max_output_tokens", "content_filter":
			q.allowed = true
		}
	}
	switch gjson.ParseBytes(resp.Status).Str {
	case "failed":
		q.failed = true
	}
	for i := range resp.Output {
		q.observeItem(&resp.Output[i])
	}
}

func (q *answerQuality) observeEvent(event *dto.ResponsesStreamResponse) {
	if q.convertedResponses {
		switch event.Type {
		case "response.output_text.done", "response.audio.delta", "response.output_audio.delta":
			return
		case dto.ResponsesOutputTypeItemDone:
			if event.Item != nil && event.Item.Type == "message" {
				return
			}
		}
	}
	switch event.Type {
	case "response.output_text.delta", "response.refusal.delta", "response.audio.delta", "response.output_audio.delta":
		q.textDeltaSent = q.textDeltaSent || event.Delta != ""
		q.visible = q.visible || relaycommon.HasAnswerText(event.Delta)
	case "response.output_text.done":
		q.visible = q.visible || event.Text != nil && relaycommon.HasAnswerText(*event.Text)
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		q.thinking = true
	case dto.ResponsesOutputTypeItemDone:
		q.observeItem(event.Item)
	case "response.failed":
		// A completed hosted search is billable even when the following
		// generation failed. Ignore other items from failed snapshots.
		if event.Response != nil {
			for _, item := range event.Response.Output {
				if (item.Type == dto.BuildInCallWebSearchCall || item.Type == dto.BuildInCallFileSearchCall) && item.Status == "completed" {
					q.visible = true
				}
			}
		}
	case "response.completed", "response.done", "response.incomplete", "response.cancelled", "response.canceled":
		q.observeResponse(event.Response)
	}
}

func checkResponsesAnswer(info *relaycommon.RelayInfo, resp *dto.OpenAIResponsesResponse, converted bool) *types.NewAPIError {
	q := answerQuality{convertedResponses: converted}
	q.observeResponse(resp)
	if !converted && resp.ID != "" {
		switch gjson.ParseBytes(resp.Status).Str {
		case "queued", "in_progress":
			// Only asynchronous native Responses can return just a handle.
			q.allowed = true
		}
	}
	for _, item := range resp.Output {
		if undeclaredResponseItem(info, &item) {
			return info.MarkResponseFailure("invalid_tool", nil)
		}
	}
	if reason := q.failure(); reason != "" {
		return info.MarkResponseFailure(reason, nil)
	}
	return nil
}

func responsesClientCall(item *dto.ResponsesOutput) bool {
	switch item.Type {
	case "tool_search_call":
		return item.Execution != "server"
	case dto.BuildInCallFunctionCall, "custom_tool_call", "computer_call", "local_shell_call", "shell_call", "apply_patch_call":
		return true
	}
	return false
}

func undeclaredResponseItem(info *relaycommon.RelayInfo, item *dto.ResponsesOutput) bool {
	if item.Type == "custom_tool_call" && info.RelayFormat == types.RelayFormatOpenAI && (info.ChannelMeta == nil || info.ResponseDeclarations == nil) {
		// A Chat function declaration does not authorize a free-form call.
		return true
	}
	if responsesClientCall(item) {
		return noFunctionTools(info)
	}
	return info.ChannelMeta != nil && info.ResponseDeclarations != nil && info.ResponseDeclarations.ForbidsHostedCall(item.Type)
}

func undeclaredResponseCall(info *relaycommon.RelayInfo, event *dto.ResponsesStreamResponse) bool {
	if event.Item != nil && undeclaredResponseItem(info, event.Item) {
		return true
	}
	switch event.Type {
	case "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		if info.RelayFormat == types.RelayFormatOpenAI && (info.ChannelMeta == nil || info.ResponseDeclarations == nil) {
			return true
		}
		fallthrough
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		if noFunctionTools(info) {
			return true
		}
	}
	if event.Response != nil {
		for _, item := range event.Response.Output {
			if undeclaredResponseItem(info, &item) {
				return true
			}
		}
	}
	return false
}

// Track completion per choice. One choice finishing cannot certify that
// another choice reached its terminal frame before a transport EOF.
type chatProgress struct {
	states   [maxChatToolChoices]uint8
	pending  int
	finished bool
}

func (p *chatProgress) observe(chunk *dto.ChatCompletionsStreamResponse) bool {
	for i := range chunk.Choices {
		choice := &chunk.Choices[i]
		if choice.Index < 0 || choice.Index >= len(p.states) {
			return false
		}
		state := &p.states[choice.Index]
		if *state == 0 {
			*state = 1
			p.pending++
		}
		if choice.FinishReason != nil && strings.TrimSpace(*choice.FinishReason) != "" && *state == 1 {
			*state = 2
			p.pending--
			p.finished = true
		}
	}
	return true
}

func (p *chatProgress) complete() bool { return p.finished && p.pending == 0 }

// A name, ID and arguments can arrive in different frames. Keep the call
// and any following frames in order until all choices are validated. Ordinary
// text before the first call still streams without buffering.
type chatCallBuffer struct {
	frames []chatCallFrame
	bytes  int
}

type chatCallFrame struct {
	chunk   dto.ChatCompletionsStreamResponse
	raw     string
	changed bool
}

func (b *chatCallBuffer) hold(chunk *dto.ChatCompletionsStreamResponse, data string, changed bool, info *relaycommon.RelayInfo) (bool, error) {
	hasCall := false
	for i := range chunk.Choices {
		if len(chunk.Choices[i].Delta.ToolCalls) > 0 {
			hasCall = true
			break
		}
	}
	if len(b.frames) == 0 {
		if !hasCall {
			return false, nil
		}
		if noFunctionTools(info) {
			return false, toolcompat.ErrToolChoiceViolation
		}
		if info.ChannelMeta == nil || info.ToolCompatibility == nil {
			return false, nil
		}
	}
	// Include retained DTOs in the budget. An upstream can otherwise
	// expand small empty choices into much larger typed slices.
	cost := len(data) + len(chunk.Choices)*128
	for i := range chunk.Choices {
		cost += len(chunk.Choices[i].Delta.ToolCalls) * 128
	}
	if len(b.frames) >= 16384 || cost > (8<<20)-b.bytes {
		return false, toolcompat.ErrResponseTooLarge
	}
	for i := range chunk.Choices {
		if reason := chunk.Choices[i].FinishReason; reason != nil && *reason != "" {
			if *reason == "error" || *reason == "failed" {
				return false, toolcompat.ErrInvalidCall
			}
		}
	}
	b.frames = append(b.frames, chatCallFrame{chunk: *chunk, raw: data, changed: changed})
	b.bytes += cost
	return true, nil
}

// Do not forward arguments that were cut off by a length or safety
// terminal. Keep unrelated deltas and the provider's actual finish reason.
func (b *chatCallBuffer) stripTruncatedCalls(tools *chatTools) error {
	for i := range b.frames {
		frame := &b.frames[i]
		for j := range frame.chunk.Choices {
			choice := &frame.chunk.Choices[j]
			if len(choice.Delta.ToolCalls) == 0 {
				continue
			}
			if state := tools.choices[choice.Index]; state != nil && state.truncated {
				choice.Delta.ToolCalls = nil
				if !tools.toResponses {
					raw, err := sjson.Delete(frame.raw, "choices."+strconv.Itoa(j)+".delta.tool_calls")
					if err != nil {
						return err
					}
					frame.raw, frame.changed = raw, true
				}
			}
		}
	}
	return nil
}

// Gemini expects a whole functionCall object per part. Forwarding Chat
// fragments separately would turn each partial JSON delta into a new call.
// Reuse the validated argument builders instead of parsing the stream again.
func (b *chatCallBuffer) assembleGeminiCalls(tools *chatTools) error {
	var emitted [maxChatToolChoices]bool
	for i := range b.frames {
		frame := &b.frames[i]
		changed := false
		for j := range frame.chunk.Choices {
			choice := &frame.chunk.Choices[j]
			if len(choice.Delta.ToolCalls) == 0 {
				continue
			}
			state := tools.choices[choice.Index]
			if state == nil || len(state.calls) == 0 {
				continue
			} // already-complete repair
			choice.Delta.ToolCalls = nil
			changed = true
			if emitted[choice.Index] {
				continue
			}
			emitted[choice.Index] = true
			for _, index := range slices.Sorted(maps.Keys(state.calls)) {
				call := state.calls[index]
				choice.Delta.ToolCalls = append(choice.Delta.ToolCalls, dto.ToolCallResponse{
					Index: &index, ID: call.id, Type: "function",
					Function: dto.FunctionResponse{Name: call.name, Arguments: call.args.String()},
				})
			}
		}
		if changed {
			wire, err := common.Marshal(frame.chunk)
			if err != nil {
				return err
			}
			frame.raw, frame.changed = string(wire), true
		}
	}
	return nil
}
