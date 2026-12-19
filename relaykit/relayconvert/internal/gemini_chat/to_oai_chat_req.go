package geminichat

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/jsonutil"
	sharedgemini "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/gemini"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func GeminiGenerateContentRequestToOpenAIChat(geminiRequest *dto.GeminiChatRequest, info convmeta.Meta) (*dto.GeneralOpenAIRequest, error) {
	modelName := ""
	isStream := false
	if info != nil {
		isStream = info.GetIsStream()
	}
	modelName = convmeta.UpstreamModelName(info)
	openaiRequest := &dto.GeneralOpenAIRequest{
		Model:  modelName,
		Stream: kitutil.GetPointer(isStream),
	}

	var messages []dto.Message
	history := geminiToolHistory{pending: make(map[string]string), byName: make(map[string][]string)}
	for _, content := range geminiRequest.Contents {
		message := dto.Message{
			Role: convertGeminiRoleToOpenAI(content.Role),
		}

		var mediaContents []dto.MediaContent
		var toolCalls []dto.ToolCallRequest
		for _, part := range content.Parts {
			if part.Text != "" {
				mediaContent := dto.MediaContent{
					Type: "text",
					Text: part.Text,
				}
				mediaContents = append(mediaContents, mediaContent)
			} else if part.InlineData != nil || part.FileData != nil {
				mediaContent, err := geminiMediaToChatContent(part.InlineData, part.FileData)
				if err != nil {
					return nil, err
				}
				mediaContents = append(mediaContents, mediaContent)
			} else if part.FunctionCall != nil {
				id, err := history.register(part.FunctionCall)
				if err != nil {
					return nil, err
				}
				toolCall := dto.ToolCallRequest{
					ID:   id,
					Type: "function",
					Function: dto.FunctionRequest{
						Name:      part.FunctionCall.FunctionName,
						Arguments: jsonutil.ToJSONString(part.FunctionCall.Arguments),
					},
				}
				toolCalls = append(toolCalls, toolCall)
			} else if part.FunctionResponse != nil {
				id, err := history.resolve(part.FunctionResponse)
				if err != nil {
					return nil, err
				}
				toolMessage := dto.Message{Role: "tool", ToolCallId: id}
				toolMessage.SetStringContent(jsonutil.ToJSONString(part.FunctionResponse.Response))
				messages = append(messages, toolMessage)
			}
		}

		if len(toolCalls) > 0 {
			message.SetToolCalls(toolCalls)
		}
		if len(mediaContents) == 1 && mediaContents[0].Type == "text" {
			message.Content = mediaContents[0].Text
		} else if len(mediaContents) > 0 {
			message.SetMediaContent(mediaContents)
		}

		if len(message.ParseContent()) > 0 || len(message.ToolCalls) > 0 {
			messages = append(messages, message)
		}
	}

	openaiRequest.Messages = messages

	if geminiRequest.GenerationConfig.Temperature != nil {
		openaiRequest.Temperature = geminiRequest.GenerationConfig.Temperature
	}
	if geminiRequest.GenerationConfig.TopP != nil {
		openaiRequest.TopP = kitutil.GetPointer(*geminiRequest.GenerationConfig.TopP)
	}
	if geminiRequest.GenerationConfig.TopK != nil {
		openaiRequest.TopK = kitutil.GetPointer(int(*geminiRequest.GenerationConfig.TopK))
	}
	if geminiRequest.GenerationConfig.MaxOutputTokens != nil {
		openaiRequest.MaxTokens = kitutil.GetPointer(*geminiRequest.GenerationConfig.MaxOutputTokens)
	}
	if len(geminiRequest.GenerationConfig.StopSequences) > 0 {
		openaiRequest.Stop = geminiRequest.GenerationConfig.StopSequences[:min(len(geminiRequest.GenerationConfig.StopSequences), 4)]
	}
	if geminiRequest.GenerationConfig.CandidateCount != nil && *geminiRequest.GenerationConfig.CandidateCount > 0 {
		openaiRequest.N = kitutil.GetPointer(*geminiRequest.GenerationConfig.CandidateCount)
	}

	if len(geminiRequest.GetTools()) > 0 {
		var tools []dto.ToolCallRequest
		for _, tool := range geminiRequest.GetTools() {
			if tool.FunctionDeclarations == nil {
				continue
			}
			functionDeclarations, err := kitutil.Any2Type[[]dto.GeminiFunctionDeclaration](tool.FunctionDeclarations)
			if err != nil {
				kitutil.LogSystemError(fmt.Sprintf("failed to parse gemini function declarations: %v (type=%T)", err, tool.FunctionDeclarations))
				continue
			}
			for _, function := range functionDeclarations {
				if function.Parameters != nil && function.ParametersJSONSchema != nil {
					return nil, types.NewErrorWithStatusCode(errors.New("tools.functionDeclarations must not specify both parameters and parametersJsonSchema"), types.ErrorCodeInvalidRequest, 400, types.ErrOptionWithSkipRetry())
				}
				parameters := function.ParametersJSONSchema
				if parameters == nil {
					var dropped []string
					parameters, dropped = sharedgemini.OpenAPISchemaToJSONSchema(function.Parameters)
					if len(dropped) > 0 {
						convmeta.ReportConversionDiagnostic(info, convmeta.ConversionDiagnostic{Code: convmeta.DiagnosticGeminiSchemaNormalized, Source: types.RelayFormatGemini, Target: types.RelayFormatOpenAI, Field: "tools.functionDeclarations.parameters"})
					}
				}
				rawParameters, err := kitutil.Marshal(parameters)
				if err != nil {
					return nil, err
				}
				openAITool := dto.ToolCallRequest{
					Type: "function",
					Function: dto.FunctionRequest{
						Name:        function.Name,
						Description: function.Description,
						Parameters:  rawParameters,
					},
				}
				tools = append(tools, openAITool)
			}
		}
		if len(tools) > 0 {
			openaiRequest.Tools = tools
		}
	}

	if geminiRequest.SystemInstructions != nil {
		systemMessage := dto.Message{
			Role:    "system",
			Content: extractTextFromGeminiParts(geminiRequest.SystemInstructions.Parts),
		}
		openaiRequest.Messages = append([]dto.Message{systemMessage}, openaiRequest.Messages...)
	}

	return openaiRequest, nil
}

func convertGeminiRoleToOpenAI(geminiRole string) string {
	switch geminiRole {
	case "user":
		return "user"
	case "model":
		return "assistant"
	case "function":
		return "function"
	default:
		return "user"
	}
}

func extractTextFromGeminiParts(parts []dto.GeminiPart) string {
	texts := make([]string, 0)
	for _, part := range parts {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// Gemini permits omitted IDs. Match explicit results first by ID, otherwise
// use the earliest unresolved call of this name, including repeated names.
type geminiToolHistory struct {
	next    int
	pending map[string]string
	byName  map[string][]string
}

func (h *geminiToolHistory) register(call *dto.FunctionCall) (string, error) {
	id, err := geminiHistoryID(call.ID)
	if err != nil {
		return "", err
	}
	if len(h.pending) == 0 {
		clear(h.byName)
	}
	for id == "" {
		h.next++
		candidate := fmt.Sprintf("call_%d", h.next)
		if _, exists := h.pending[candidate]; !exists {
			id = candidate
		}
	}
	if _, exists := h.pending[id]; exists {
		return "", types.NewErrorWithStatusCode(errors.New("duplicate pending function call ID"), types.ErrorCodeInvalidRequest, 400, types.ErrOptionWithSkipRetry())
	}
	h.pending[id] = call.FunctionName
	h.byName[call.FunctionName] = append(h.byName[call.FunctionName], id)
	return id, nil
}

func (h *geminiToolHistory) resolve(result *dto.GeminiFunctionResponse) (string, error) {
	id, err := geminiHistoryID(result.ID)
	if err != nil {
		return "", err
	}
	if id == "" {
		queue := h.byName[result.Name]
		for len(queue) > 0 {
			candidate := queue[0]
			queue = queue[1:]
			if h.pending[candidate] == result.Name {
				id = candidate
				break
			}
		}
		h.byName[result.Name] = queue
	}
	if name, exists := h.pending[id]; !exists || name != result.Name {
		return "", types.NewErrorWithStatusCode(errors.New("unmatched function response"), types.ErrorCodeInvalidRequest, 400, types.ErrOptionWithSkipRetry())
	}
	delete(h.pending, id)
	return id, nil
}

func geminiHistoryID(raw []byte) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	var id string
	if kitutil.Unmarshal(raw, &id) != nil || strings.TrimSpace(id) == "" {
		return "", types.NewErrorWithStatusCode(errors.New("invalid function call ID"), types.ErrorCodeInvalidRequest, 400, types.ErrOptionWithSkipRetry())
	}
	return id, nil
}
