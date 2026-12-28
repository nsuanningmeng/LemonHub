package geminichat

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func UsageFromGeminiMetadata(metadata *dto.GeminiUsageMetadata, fallbackPromptTokens int) *dto.Usage {
	if metadata == nil {
		if fallbackPromptTokens <= 0 {
			return nil
		}
		usage := &dto.Usage{PromptTokens: fallbackPromptTokens}
		usage.PromptTokensDetails.TextTokens = fallbackPromptTokens
		return usage
	}

	// Gemini normally reports thoughts separately. Compatible providers may
	// include them in candidates. Only remove a provable overlap, before we
	// construct either the client usage or the private settlement snapshot.
	// An estimated prompt or a requested limit cannot establish an overlap.
	if metadata.ThoughtsTokenCount > 0 && metadata.CandidatesTokenCount >= metadata.ThoughtsTokenCount &&
		metadata.PromptTokenCount > 0 && metadata.ToolUsePromptTokenCount >= 0 && metadata.TotalTokenCount > metadata.PromptTokenCount &&
		metadata.TotalTokenCount-metadata.PromptTokenCount-metadata.ToolUsePromptTokenCount == metadata.CandidatesTokenCount {
		normalized := *metadata
		normalized.CandidatesTokenCount -= metadata.ThoughtsTokenCount
		metadata = &normalized
	}
	// Tool-use prompt tokens are additional input. They cannot replace
	// the original request's prompt when that counter is missing.
	if metadata.PromptTokenCount == 0 && metadata.CandidatesTokenCount == 0 && metadata.ThoughtsTokenCount == 0 &&
		metadata.ToolUsePromptTokenCount >= 0 && metadata.TotalTokenCount > metadata.ToolUsePromptTokenCount {
		// A total alone cannot establish the output size. If the input
		// estimate is missing or exceeds the available total, leave the
		// split to the adapter that has observed the actual response.
		available := metadata.TotalTokenCount - metadata.ToolUsePromptTokenCount
		if fallbackPromptTokens <= 0 || fallbackPromptTokens > available {
			fallbackPromptTokens = available
		}
		fallbackPromptTokens = max(fallbackPromptTokens, min(available, metadata.CachedContentTokenCount))
	}
	if derived := metadata.DerivedPromptTokens(); derived > 0 {
		fallbackPromptTokens = derived
	}
	estimatedPrompt := metadata.PromptTokenCount == 0 && fallbackPromptTokens > 0
	if estimatedPrompt {
		estimated := *metadata
		estimated.PromptTokenCount = fallbackPromptTokens
		metadata = &estimated
	}
	promptTokens := metadata.PromptTokenCount + metadata.ToolUsePromptTokenCount

	usage := &dto.Usage{
		PromptTokens:     promptTokens,
		CompletionTokens: metadata.CandidatesTokenCount + metadata.ThoughtsTokenCount,
		TotalTokens:      metadata.TotalTokenCount,
		BillingUsage:     dto.CloneBillingUsage(metadata.BillingUsage),
	}
	if usage.BillingUsage == nil {
		usage.BillingUsage = dto.NewGeminiChatBillingUsage(metadata)
		// A total-only report must use the same input estimate at settlement.
		// Otherwise total minus zero would charge the entire prompt as output.
		if estimatedPrompt && usage.BillingUsage != nil {
			usage.BillingUsage.Estimated = true
		}
	}
	usage.CompletionTokenDetails.ReasoningTokens = metadata.ThoughtsTokenCount
	usage.PromptTokensDetails.CachedTokens = metadata.CachedContentTokenCount

	for _, detail := range metadata.PromptTokensDetails {
		if detail.Modality == "AUDIO" {
			usage.PromptTokensDetails.AudioTokens += detail.TokenCount
		} else if detail.Modality == "IMAGE" {
			usage.PromptTokensDetails.ImageTokens += detail.TokenCount
		} else if detail.Modality == "TEXT" {
			usage.PromptTokensDetails.TextTokens += detail.TokenCount
		}
	}
	for _, detail := range metadata.ToolUsePromptTokensDetails {
		if detail.Modality == "AUDIO" {
			usage.PromptTokensDetails.AudioTokens += detail.TokenCount
		} else if detail.Modality == "IMAGE" {
			usage.PromptTokensDetails.ImageTokens += detail.TokenCount
		} else if detail.Modality == "TEXT" {
			usage.PromptTokensDetails.TextTokens += detail.TokenCount
		}
	}
	for _, detail := range metadata.CandidatesTokensDetails {
		switch detail.Modality {
		case "IMAGE":
			usage.CompletionTokenDetails.ImageTokens += detail.TokenCount
		case "AUDIO":
			usage.CompletionTokenDetails.AudioTokens += detail.TokenCount
		case "TEXT":
			usage.CompletionTokenDetails.TextTokens += detail.TokenCount
		}
	}

	if usage.TotalTokens > 0 && usage.CompletionTokens <= 0 {
		// Clamp: metadata claiming total < prompt must not yield a negative
		// completion count (it would poison downstream billing).
		if derived := usage.TotalTokens - usage.PromptTokens; derived > 0 {
			usage.CompletionTokens = derived
		}
	}

	if usage.PromptTokens > 0 && usage.PromptTokensDetails.TextTokens == 0 && usage.PromptTokensDetails.AudioTokens == 0 {
		usage.PromptTokensDetails.TextTokens = usage.PromptTokens
	}

	return usage
}

// Gemini may split plain text anywhere, including inside a JSON string.
// Only rendered blocks such as code or images need a separator. Keep
// thoughts in their own field even when one event also contains an answer.
func renderGeminiParts(parts []dto.GeminiPart, stream bool) (string, string, []dto.ToolCallResponse) {
	var content, thoughts strings.Builder
	var inlineSize int
	for _, part := range parts {
		if data := part.InlineData; data != nil && (!stream || strings.HasPrefix(data.MimeType, "image")) {
			inlineSize += len(data.MimeType) + len(data.Data) + 32
		}
	}
	content.Grow(inlineSize)
	var calls []dto.ToolCallResponse
	lastWasText := false
	for _, part := range parts {
		if part.InlineData == nil {
			if part.FunctionCall != nil {
				if call := geminiResponseToolCall(&part); call != nil {
					if stream {
						call.SetIndex(len(calls))
					}
					calls = append(calls, *call)
				}
				continue
			}
			if part.Thought {
				thoughts.WriteString(part.Text)
				continue
			}
		}
		plainText := part.InlineData == nil && part.ExecutableCode == nil && part.CodeExecutionResult == nil
		if plainText && part.Text == "" {
			continue
		}
		if stream && part.InlineData != nil && !strings.HasPrefix(part.InlineData.MimeType, "image") {
			continue
		}
		if content.Len() != 0 && !(plainText && lastWasText) {
			content.WriteByte('\n')
		}
		lastWasText = plainText
		switch {
		case part.InlineData != nil:
			if strings.HasPrefix(part.InlineData.MimeType, "image") {
				content.WriteString("![image](data:")
			} else {
				content.WriteString("[media](data:")
			}
			content.WriteString(part.InlineData.MimeType)
			content.WriteString(";base64,")
			content.WriteString(part.InlineData.Data)
			content.WriteByte(')')
		case part.ExecutableCode != nil:
			content.WriteString("```")
			content.WriteString(part.ExecutableCode.Language)
			content.WriteByte('\n')
			content.WriteString(part.ExecutableCode.Code)
			content.WriteString("\n```")
			if stream {
				content.WriteByte('\n')
			}
		case part.CodeExecutionResult != nil:
			content.WriteString("```output\n")
			content.WriteString(part.CodeExecutionResult.Output)
			content.WriteString("\n```")
			if stream {
				content.WriteByte('\n')
			}
		default:
			content.WriteString(part.Text)
		}
	}
	return content.String(), thoughts.String(), calls
}

func geminiChatFinishReason(reason *string) string {
	if reason == nil {
		return ""
	}
	switch *reason {
	case "", "FINISH_REASON_UNSPECIFIED":
		return ""
	case "STOP":
		return types.FinishReasonStop
	case "MAX_TOKENS", "CONTINUATION":
		return types.FinishReasonLength
	default:
		return types.FinishReasonContentFilter
	}
}

func ResponseGeminiChat2OpenAI(id string, created int64, response *dto.GeminiChatResponse) *dto.OpenAITextResponse {
	result := &dto.OpenAITextResponse{
		Id:      id,
		Object:  "chat.completion",
		Created: created,
		Choices: make([]dto.OpenAITextResponseChoice, 0, len(response.Candidates)),
	}
	for _, candidate := range response.Candidates {
		text, thought, calls := renderGeminiParts(candidate.Content.Parts, false)
		choice := dto.OpenAITextResponseChoice{
			Index:        int(candidate.Index),
			Message:      dto.Message{Role: "assistant", Content: text},
			FinishReason: geminiChatFinishReason(candidate.FinishReason),
		}
		if choice.FinishReason == "" {
			choice.FinishReason = types.FinishReasonStop
		}
		if thought != "" {
			choice.Message.ReasoningContent = &thought
		}
		if len(calls) > 0 {
			choice.Message.SetToolCalls(calls)
			if choice.FinishReason == types.FinishReasonStop {
				choice.FinishReason = types.FinishReasonToolCalls
			}
		}
		result.Choices = append(result.Choices, choice)
	}
	return result
}

func StreamResponseGeminiChat2OpenAI(input *dto.GeminiChatResponse) (*dto.ChatCompletionsStreamResponse, bool) {
	response := &dto.ChatCompletionsStreamResponse{
		Object:  "chat.completion.chunk",
		Choices: make([]dto.ChatCompletionsStreamResponseChoice, 0, len(input.Candidates)),
	}
	isStop := false
	for _, candidate := range input.Candidates {
		choice := dto.ChatCompletionsStreamResponseChoice{Index: int(candidate.Index)}
		text, thought, calls := renderGeminiParts(candidate.Content.Parts, true)
		if text != "" {
			choice.Delta.SetContentString(text)
		}
		if thought != "" {
			choice.Delta.SetReasoningContent(thought)
		}
		choice.Delta.ToolCalls = calls
		// Preserve the stateless converter's existing STOP return convention.
		reason := geminiChatFinishReason(candidate.FinishReason)
		if reason == types.FinishReasonStop {
			isStop = true
		} else if reason != "" {
			choice.FinishReason = &reason
		}
		response.Choices = append(response.Choices, choice)
	}
	return response, isStop
}

type geminiStreamChoice struct {
	nextToolIndex int
	finished      bool
}

type GeminiToChatStreamState struct {
	id          string
	created     int64
	choices     map[int]*geminiStreamChoice
	latestUsage *dto.Usage
}

func NewGeminiToChatStreamState(id string, created int64) *GeminiToChatStreamState {
	id = strings.TrimSpace(id)
	if id == "" {
		id = fmt.Sprintf("chatcmpl-%s", kitutil.GetUUID())
	}
	if created == 0 {
		created = kitutil.GetTimestamp()
	}
	return &GeminiToChatStreamState{id: id, created: created, choices: make(map[int]*geminiStreamChoice)}
}

func (s *GeminiToChatStreamState) ConvertChunk(input *dto.GeminiChatResponse, model string, usage *dto.Usage) []*dto.ChatCompletionsStreamResponse {
	if s == nil || input == nil {
		return nil
	}
	if usage != nil {
		s.latestUsage = usage
	}
	response, _ := StreamResponseGeminiChat2OpenAI(input)
	response.Id = s.id
	response.Created = s.created
	response.Model = model
	response.Usage = usage

	var finishes []dto.ChatCompletionsStreamResponseChoice
	deltas := response.Choices[:0]
	for i, choice := range response.Choices {
		state := s.choices[choice.Index]
		if state == nil {
			state = &geminiStreamChoice{}
			s.choices[choice.Index] = state
		}
		if state.finished {
			continue
		}
		// Each Gemini functionCall here contains a complete call. Indices must
		// increase across events without leaking into another candidate.
		for j := range choice.Delta.ToolCalls {
			choice.Delta.ToolCalls[j].SetIndex(state.nextToolIndex)
			state.nextToolIndex++
		}
		if reason := geminiChatFinishReason(input.Candidates[i].FinishReason); reason != "" {
			finishes = append(finishes, state.finish(choice.Index, reason))
		}
		choice.FinishReason = nil
		if choice.Delta.Content != nil || choice.Delta.ReasoningContent != nil || len(choice.Delta.ToolCalls) > 0 {
			deltas = append(deltas, choice)
		}
	}
	response.Choices = deltas
	responses := make([]*dto.ChatCompletionsStreamResponse, 0, 2)
	if len(deltas) > 0 || (len(input.Candidates) == 0 && usage != nil) {
		responses = append(responses, response)
	}
	if len(finishes) > 0 {
		responses = append(responses, s.terminalChunk(model, finishes))
	}
	return responses
}

func (s *geminiStreamChoice) finish(index int, reason string) dto.ChatCompletionsStreamResponseChoice {
	if reason == types.FinishReasonStop && s.nextToolIndex > 0 {
		reason = types.FinishReasonToolCalls
	}
	s.finished = true
	return dto.ChatCompletionsStreamResponseChoice{Index: index, FinishReason: &reason}
}

func (s *GeminiToChatStreamState) Finalize(model string) []*dto.ChatCompletionsStreamResponse {
	if s == nil {
		return nil
	}
	if len(s.choices) == 0 {
		s.choices[0] = &geminiStreamChoice{}
	}
	var finishes []dto.ChatCompletionsStreamResponseChoice
	for _, index := range slices.Sorted(maps.Keys(s.choices)) {
		if choice := s.choices[index]; !choice.finished {
			finishes = append(finishes, choice.finish(index, types.FinishReasonStop))
		}
	}
	if len(finishes) == 0 {
		return nil
	}
	return []*dto.ChatCompletionsStreamResponse{s.terminalChunk(model, finishes)}
}

func (s *GeminiToChatStreamState) Usage() *dto.Usage {
	if s == nil {
		return nil
	}
	return s.latestUsage
}

func (s *GeminiToChatStreamState) terminalChunk(model string, choices []dto.ChatCompletionsStreamResponseChoice) *dto.ChatCompletionsStreamResponse {
	return &dto.ChatCompletionsStreamResponse{
		Id:      s.id,
		Object:  "chat.completion.chunk",
		Created: s.created,
		Model:   model,
		Choices: choices,
		Usage:   s.latestUsage,
	}
}

func geminiResponseToolCall(item *dto.GeminiPart) *dto.ToolCallResponse {
	argsBytes, err := kitutil.Marshal(item.FunctionCall.Arguments)
	if err != nil {
		return nil
	}
	var id string
	if len(item.FunctionCall.ID) == 0 || kitutil.Unmarshal(item.FunctionCall.ID, &id) != nil || strings.TrimSpace(id) == "" {
		id = "call_" + kitutil.GetUUID()
	}
	return &dto.ToolCallResponse{
		ID:   id,
		Type: "function",
		Function: dto.FunctionResponse{
			Arguments: string(argsBytes),
			Name:      item.FunctionCall.FunctionName,
		},
	}
}
