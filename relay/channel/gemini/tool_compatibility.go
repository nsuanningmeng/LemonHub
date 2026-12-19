package gemini

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var errGeminiToolResponse = errors.New("invalid or incomplete Gemini tool response")

// Only hold the undecided text of each candidate. Neither reasoning nor the
// metadata used for accounting is part of a function's arguments.
type geminiTools struct {
	info       *relaycommon.RelayInfo
	policy     *toolcompat.Policy
	choices    map[int64]*geminiToolChoice
	nativeText strings.Builder
	buffered   int
	generated  int
	blocked    bool
}

type geminiToolChoice struct {
	text      strings.Builder
	signature json.RawMessage
	native    int
	emulated  bool
	ids       map[string]bool
	plain     bool
	refused   bool
	finished  bool
}

func newGeminiTools(info *relaycommon.RelayInfo) *geminiTools {
	if info.ChannelMeta == nil || info.ToolCompatibility == nil {
		return nil
	}
	return &geminiTools{info: info, policy: info.ToolCompatibility, choices: make(map[int64]*geminiToolChoice)}
}

// The native wire response is patched in place while converters read the DTO.
// Reject conflicting fields that the two JSON readers could resolve differently.
func geminiToolObject(object gjson.Result) bool {
	if !object.IsObject() {
		return false
	}
	valid := true
	seen := make(map[string]bool)
	object.ForEach(func(key, _ gjson.Result) bool {
		name := key.Str
		if name == "function_call" {
			name = "functionCall"
		}
		switch name {
		case "usageMetadata", "cacheTokensDetails", "promptTokensDetails", "toolUsePromptTokensDetails", "candidatesTokensDetails", "candidates", "promptFeedback", "blockReason", "error", "index", "content", "role", "parts",
			"finishReason", "safetyRatings", "blocked", "refusal", "text", "thought", "thoughtSignature", "functionCall", "name", "args", "id":
			valid = !seen[name]
			seen[name] = true
		default:
			switch strings.ToLower(name) {
			case "usagemetadata", "cachetokensdetails", "prompttokensdetails", "tooluseprompttokensdetails", "candidatestokensdetails", "candidates", "promptfeedback", "blockreason", "error", "index", "content", "role", "parts",
				"finishreason", "safetyratings", "blocked", "refusal", "text", "thought", "thoughtsignature", "functioncall", "function_call", "name", "args", "id":
				valid = false
			}
		}
		return valid
	})
	return valid
}

func validGeminiToolRatings(ratings gjson.Result) bool {
	for _, rating := range ratings.Array() {
		if !geminiToolObject(rating) {
			return false
		}
		switch rating.Get("blocked").Type {
		case gjson.Null, gjson.False, gjson.True:
		default:
			return false
		}
	}
	return true
}

func (t *geminiTools) decode(data []byte, response *dto.GeminiChatResponse) error {
	if t == nil {
		return common.Unmarshal(data, response)
	}
	root := gjson.ParseBytes(data)
	if !geminiToolObject(root) {
		return errGeminiToolResponse
	}
	if err := toolcompat.CheckResponseValues(root); err != nil {
		return err
	}
	if feedback := root.Get("promptFeedback"); feedback.Type != gjson.Null && !geminiToolObject(feedback) {
		return errGeminiToolResponse
	}
	if root.Get("error").Type != gjson.Null {
		t.policy.EmbeddedError(data)
		return errors.New("Gemini returned an upstream error")
	}
	// Bound expansion into DTO slices before unmarshaling. A small frame
	// containing only empty objects could otherwise allocate millions of parts.
	if root.Get("candidates.128").Exists() || root.Get("promptFeedback.safetyRatings.128").Exists() {
		return toolcompat.ErrResponseTooLarge
	}
	if !validGeminiToolRatings(root.Get("promptFeedback.safetyRatings")) {
		return errGeminiToolResponse
	}
	if usage := root.Get("usageMetadata"); usage.Type != gjson.Null {
		if !geminiToolObject(usage) {
			return errGeminiToolResponse
		}
		for _, field := range []string{"cacheTokensDetails", "promptTokensDetails", "toolUsePromptTokensDetails", "candidatesTokensDetails"} {
			if usage.Get(field + ".128").Exists() {
				return toolcompat.ErrResponseTooLarge
			}
		}
	}
	var partCount int
	for _, item := range root.Get("candidates").Array() {
		content := item.Get("content")
		if !geminiToolObject(item) || content.Type != gjson.Null && !geminiToolObject(content) {
			return errGeminiToolResponse
		}
		parts := content.Get("parts")
		if parts.Type != gjson.Null && !parts.IsArray() {
			return errGeminiToolResponse
		}
		if parts.Get("1024").Exists() || item.Get("safetyRatings.128").Exists() {
			return toolcompat.ErrResponseTooLarge
		}
		if !validGeminiToolRatings(item.Get("safetyRatings")) {
			return errGeminiToolResponse
		}
		partCount += int(parts.Get("#").Int())
		if partCount > 4096 {
			return toolcompat.ErrResponseTooLarge
		}
	}
	if common.Unmarshal(data, response) != nil {
		return errGeminiToolResponse
	}
	// The fallback token estimator accumulates output across the stream.
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			t.generated += len(part.Text)
		}
	}
	if t.generated > toolcompat.MaxResponseBytes {
		return toolcompat.ErrResponseTooLarge
	}
	return nil
}

// Buffer only text. Metadata on a frame, candidate, or content object can be
// sent immediately even when none of the text parts are ready for the client.
func geminiHasMetadata(object gjson.Result, structuralKeys ...string) bool {
	extra := false
	object.ForEach(func(key, _ gjson.Result) bool {
		extra = !slices.Contains(structuralKeys, key.Str)
		return !extra
	})
	return extra
}

// Keep untouched parts verbatim, including provider extensions and signed
// thoughts. A STOP frame can carry no content at all after a text delta.
func replaceGeminiToolParts(candidate *dto.GeminiChatCandidate, raw gjson.Result, parts []gjson.Result, replacement []dto.GeminiPart, prepend bool) (string, error) {
	updated := make([]dto.GeminiPart, 0, len(parts)+len(replacement))
	wire := make([]string, 0, cap(updated))
	for i, part := range candidate.Content.Parts {
		if !prepend && !part.Thought && part.Text != "" {
			continue
		}
		updated = append(updated, part)
		wire = append(wire, parts[i].Raw)
	}
	var encoded []string
	for _, part := range replacement {
		body, err := common.Marshal(part)
		if err != nil {
			return "", errGeminiToolResponse
		}
		encoded = append(encoded, string(body))
	}
	if prepend {
		updated = append(replacement, updated...)
		wire = append(encoded, wire...)
	} else {
		updated = append(updated, replacement...)
		wire = append(wire, encoded...)
	}
	candidate.Content.Parts = updated
	if len(updated) == 0 && !geminiHasMetadata(raw, "index", "content") && !geminiHasMetadata(raw.Get("content"), "role", "parts") {
		return "", nil
	}
	body, err := sjson.SetRaw(raw.Raw, "content.parts", "["+strings.Join(wire, ",")+"]")
	if err == nil && candidate.Content.Role == "" {
		candidate.Content.Role = "model"
		body, err = sjson.Set(body, "content.role", "model")
	}
	return body, err
}

func (t *geminiTools) candidate(raw gjson.Result, candidate *dto.GeminiChatCandidate, stream bool) (string, error) {
	choice := t.choices[candidate.Index]
	if choice == nil {
		choice = &geminiToolChoice{plain: t.policy.NativeOnly || len(t.policy.Allowed) == 0}
		t.choices[candidate.Index] = choice
	}
	parts := raw.Get("content.parts").Array()
	if len(parts) != len(candidate.Content.Parts) || choice.finished && len(parts) != 0 {
		return "", errGeminiToolResponse
	}
	reason := raw.Get("finishReason").Str
	choice.refused = choice.refused || t.blocked || raw.Get("refusal").Type != gjson.Null ||
		raw.Get("content.refusal").Type != gjson.Null || raw.Get("safetyRatings.#(blocked==true)").Exists()
	if choice.finished {
		// A usage-only tail is valid, but a later refusal or contradictory
		// finish invalidates the buffered call before the client can run it.
		if (choice.native > 0 || choice.emulated) && (choice.refused || reason != "" && reason != "STOP" && reason != "FINISH_REASON_UNSPECIFIED") {
			return "", errGeminiToolResponse
		}
		return raw.Raw, nil
	}
	choice.finished = reason != "" && reason != "FINISH_REASON_UNSPECIFIED"
	if channel.GeminiHasTextAttribution(raw) || candidate.Content.Role != "" && candidate.Content.Role != "model" {
		choice.plain = true
	}
	previous := dto.GeminiPart{Text: choice.text.String(), ThoughtSignature: choice.signature}
	visible := false
	for i, part := range candidate.Content.Parts {
		item := parts[i]
		if !geminiToolObject(item) {
			return "", errGeminiToolResponse
		}
		if call := part.FunctionCall; call != nil {
			// A truncated or rejected tool call cannot be forwarded, but
			// says nothing about support for this function or schema.
			if choice.refused || reason == "MAX_TOKENS" || reason == "CONTINUATION" {
				return "", errGeminiToolResponse
			}
			rawCall, ok := channel.GeminiPartFunctionCall(item)
			choice.native++
			if !ok || !geminiToolObject(rawCall) {
				return "", errGeminiToolResponse
			}
			if choice.native > 128 || part.Thought || strings.TrimSpace(call.FunctionName) == "" ||
				candidate.Content.Role != "" && candidate.Content.Role != "model" {
				return "", t.policy.InvalidCall()
			}
			if id := rawCall.Get("id"); id.Exists() {
				if id.Type != gjson.String || len(id.Str) > 512 || strings.TrimSpace(id.Str) == "" ||
					strings.HasPrefix(id.Str, toolcompat.EmulatedCallIDPrefix) || choice.ids[id.Str] {
					return "", t.policy.InvalidCall()
				}
				if choice.ids == nil {
					choice.ids = make(map[string]bool)
				}
				choice.ids[strings.Clone(id.Str)] = true
			}
			if err := t.policy.CheckNative(call.FunctionName, choice.native); err != nil {
				return "", err
			}
			// Converted clients need the original JSON to preserve large IDs.
			args := rawCall.Get("args").Raw
			if args == "" {
				args = "{}"
			}
			if err := t.policy.CheckArguments(call.FunctionName, args); err != nil {
				return "", err
			}
			call.Arguments = json.RawMessage(args)
			t.nativeText.WriteString(call.FunctionName)
			t.nativeText.WriteString(args)
		}
		if item.Get("refusal").Type != gjson.Null {
			choice.refused = true
		}
		if part.Thought {
			continue
		}
		// A visible code, media, provider-tool or annotated part must not be
		// discarded in order to manufacture a function-only answer.
		item.ForEach(func(key, _ gjson.Result) bool {
			if key.Str != "text" && key.Str != "thought" && key.Str != "thoughtSignature" {
				choice.plain = true
				return false
			}
			return true
		})
		if part.Text == "" || choice.native != 0 || choice.refused {
			continue
		}
		visible = true
		if choice.text.Len() == 0 && !t.policy.PossiblePrefix(part.Text[:min(len(part.Text), toolcompat.MaxCallBytes)]) {
			choice.plain = true
		}
		if choice.plain && !t.policy.Required {
			continue
		}
		if len(part.ThoughtSignature) != 0 {
			if len(choice.signature) != 0 {
				choice.plain = true
			} else {
				choice.signature = part.ThoughtSignature
				t.buffered += len(choice.signature)
			}
		}
		if len(part.Text) > toolcompat.MaxCallBytes-t.buffered {
			return "", toolcompat.ErrResponseTooLarge
		}
		choice.text.WriteString(part.Text)
		t.buffered += len(part.Text)
		if !t.policy.PossiblePrefix(choice.text.String()) {
			choice.plain = true
		}
	}
	if choice.native > 0 && (choice.refused || choice.finished && reason != "STOP") {
		switch reason {
		case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS", "MISSING_THOUGHT_SIGNATURE":
			return "", t.policy.InvalidCall()
		default:
			return "", errGeminiToolResponse
		}
	}
	if !choice.refused && choice.native == 0 && (!choice.plain || t.policy.Required) {
		if !choice.finished && stream {
			if !visible {
				return raw.Raw, nil
			}
			return replaceGeminiToolParts(candidate, raw, parts, nil, false)
		}
		if !choice.finished && t.policy.Required {
			return "", errGeminiToolResponse
		}
		if reason == "STOP" {
			text := choice.text.String()
			if choice.plain && !t.policy.NativeOnly {
				text = ""
			}
			calls, err := t.policy.ResolveText(text)
			if err != nil {
				return "", err
			}
			if len(calls) != 0 {
				replacement := make([]dto.GeminiPart, len(calls))
				for i, call := range calls {
					id, err := common.Marshal(call.ID)
					if err != nil {
						return "", errGeminiToolResponse
					}
					replacement[i].FunctionCall = &dto.FunctionCall{
						FunctionName: call.Function.Name,
						Arguments:    json.RawMessage(call.Function.Arguments),
						ID:           id,
					}
				}
				replacement[0].ThoughtSignature = choice.signature
				t.release(choice)
				updated, err := replaceGeminiToolParts(candidate, raw, parts, replacement, false)
				if err != nil {
					return "", err
				}
				choice.emulated = true
				return updated, nil
			}
		}
	}
	t.release(choice)
	if previous.Text != "" {
		return replaceGeminiToolParts(candidate, raw, parts, []dto.GeminiPart{previous}, true)
	}
	return raw.Raw, nil
}

// A later SSE error can discard an entire buffered call batch while a
// previously delivered text answer remains billable. Only count repaired
// calls on the specific frame that passed the downstream writer.
func (t *geminiTools) countDeliveredRepairs(reply *dto.GeminiChatResponse) {
	if t == nil {
		return
	}
	for _, candidate := range reply.Candidates {
		if choice := t.choices[candidate.Index]; choice == nil || !choice.emulated {
			continue
		}
		for _, part := range candidate.Content.Parts {
			if call := part.FunctionCall; call != nil {
				t.info.CountBillableToolCall(dto.BuildInCallFunctionCall, call.FunctionName)
			}
		}
	}
}

func (t *geminiTools) release(choice *geminiToolChoice) {
	t.buffered -= choice.text.Len() + len(choice.signature)
	choice.text.Reset()
	choice.signature = nil
}

func (t *geminiTools) adapt(data []byte, response *dto.GeminiChatResponse, stream bool) ([]byte, error) {
	if t == nil {
		return data, nil
	}
	root := gjson.ParseBytes(data)
	if feedback := response.PromptFeedback; feedback != nil && feedback.BlockReason != nil {
		t.blocked = t.blocked || *feedback.BlockReason != "" && *feedback.BlockReason != "BLOCK_REASON_UNSPECIFIED"
	}
	t.blocked = t.blocked || root.Get("refusal").Type != gjson.Null || root.Get("promptFeedback.safetyRatings.#(blocked==true)").Exists()
	if !stream && len(response.Candidates) == 0 && !t.blocked && t.policy.Required {
		return nil, errGeminiToolResponse
	}
	items := root.Get("candidates").Array()
	var seen [128]bool
	var changed bool
	var wire []string
	output := response.Candidates[:0]
	for i := range response.Candidates {
		candidate := &response.Candidates[i]
		if i >= len(items) || candidate.Index < 0 || candidate.Index >= int64(len(seen)) || seen[candidate.Index] {
			return nil, errGeminiToolResponse
		}
		seen[candidate.Index] = true
		raw, err := t.candidate(items[i], candidate, stream)
		if err != nil {
			return nil, err
		}
		changed = changed || raw != items[i].Raw
		if raw != "" {
			wire = append(wire, raw)
			output = append(output, *candidate)
		}
	}
	if !changed {
		return data, nil
	}
	response.Candidates = output
	if len(output) == 0 && !geminiHasMetadata(root, "candidates") {
		return nil, nil
	}
	return sjson.SetRawBytes(data, "candidates", []byte("["+strings.Join(wire, ",")+"]"))
}

// Gemini uses finishReason=STOP for completed calls. A bare EOF or an SSE
// [DONE] marker alone cannot certify a buffered prefix as executable.
func (t *geminiTools) tail(callback func(string, *dto.GeminiChatResponse) bool) error {
	if len(t.choices) == 0 && !t.blocked && t.policy.Required {
		return errGeminiToolResponse
	}
	var response dto.GeminiChatResponse
	for i := range int64(128) {
		choice := t.choices[i]
		if t.blocked && choice != nil && (choice.native > 0 || choice.emulated) {
			return errGeminiToolResponse
		}
		if choice == nil || choice.finished || choice.native != 0 {
			continue
		}
		if t.policy.Required && !choice.refused && !t.blocked {
			return errGeminiToolResponse
		}
		if choice.text.Len() != 0 {
			response.Candidates = append(response.Candidates, dto.GeminiChatCandidate{
				Index: i, Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: choice.text.String(), ThoughtSignature: choice.signature}}},
			})
		}
	}
	if len(response.Candidates) == 0 {
		return nil
	}
	data, err := common.Marshal(map[string]any{"candidates": response.Candidates})
	if err != nil || !callback(string(data), &response) {
		return errGeminiToolResponse
	}
	return nil
}

func (t *geminiTools) confirmNative() {
	if t.blocked {
		return
	}
	for _, choice := range t.choices {
		if choice.native > 0 && choice.finished && !choice.refused {
			t.policy.ValidCall()
			return
		}
	}
}

type geminiGeneration struct {
	body     []byte
	response dto.GeminiChatResponse
	usage    dto.Usage
}

// All three non-streaming handlers must account for the original output
// before any text is replaced with functionCall parts.
func readGeminiGeneration(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*geminiGeneration, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
			return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		return nil, info.MarkResponseFailure("abnormal_end", nil)
	}
	tools := newGeminiTools(info)
	if geminiResponseHasError(body) {
		if tools != nil && tools.policy.EmbeddedError(body) {
			return nil, info.MarkResponseFailure("invalid_tool", nil)
		}
		return nil, info.MarkResponseFailure("stream_error", nil)
	}
	output := &geminiGeneration{}
	if err := tools.decode(body, &output.response); err != nil {
		return nil, info.MarkResponseFailure("abnormal_end", nil)
	}
	delivery := newGeminiDelivery(info)
	output.usage.PromptTokens = info.GetEstimatePromptTokens()
	var estimate geminiOutputEstimate
	if metadata := output.response.GetUsageMetadata(); estimate.observeUsage(body, metadata, nil) {
		output.usage = buildUsageFromGeminiMetadata(metadata, info.GetEstimatePromptTokens())
		delivery.checkLimit(info, &output.usage, metadata)
	}
	if output.usage.CompletionTokens == 0 && !estimate.reportedZero {
		estimate.observe(info, &output.response)
	}
	output.body, err = tools.adapt(body, &output.response, false)
	if err != nil {
		return nil, info.MarkResponseFailure("invalid_tool", nil)
	}
	failure := delivery.observe(info, &output.response, false)
	if failure == "invalid_tool" && tools != nil {
		tools.policy.InvalidCall()
	}
	if failure == "" {
		failure = delivery.failure(false)
	}
	if failure != "" {
		return nil, info.MarkResponseFailure(failure, nil)
	}
	estimate.fillMissingCompletion(c, info, &output.usage, tools)
	tools.countDeliveredRepairs(&output.response)
	if tools != nil && !delivery.limited && !delivery.blocked {
		tools.confirmNative()
	}
	return output, nil
}
