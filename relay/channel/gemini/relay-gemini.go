package gemini

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relay/toolcompat"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func buildUsageFromGeminiMetadata(metadata *dto.GeminiUsageMetadata, fallbackPromptTokens int) dto.Usage {
	usage := relayconvert.UsageFromGeminiMetadata(metadata, fallbackPromptTokens)
	if usage == nil {
		return dto.Usage{}
	}
	return *usage
}

const geminiAudioTokenDuration = time.Second / 25 // Gemini TTS tokens per second

// A single TTS response can contain thousands of PCM chunks. Sum durations
// before rounding so the estimate is independent of transport chunk size.
type geminiOutputEstimate struct {
	hasInline bool
	text      strings.Builder
	images    int
	audio     time.Duration
}

func (o *geminiOutputEstimate) observe(response *dto.GeminiChatResponse) {
	if response == nil {
		return
	}
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			o.text.WriteString(part.Text)
			data := part.InlineData
			if data == nil {
				continue
			}
			o.hasInline = true
			if strings.TrimSpace(data.Data) == "" {
				continue
			}
			media, params, err := mime.ParseMediaType(data.MimeType)
			if err != nil {
				continue
			}
			switch {
			case strings.HasPrefix(media, "image/"):
				o.images++
			case media == "audio/l16" || media == "audio/pcm":
				// Stop accumulating once the result already saturates the
				// per-request quota. Never wrap the duration on long streams.
				if o.audio < time.Duration(common.MaxQuota)*geminiAudioTokenDuration {
					o.audio += geminiPCMDuration(params, data.Data)
				}
			}
		}
	}
}

// Gemini TTS emits base64-encoded 16-bit PCM. Ignore invalid parameters,
// malformed base64 or incomplete sample frames instead of guessing duration.
func geminiPCMDuration(params map[string]string, data string) time.Duration {
	rate, err := strconv.Atoi(params["rate"])
	if err != nil || rate < 8000 || rate > 192000 {
		return 0
	}
	channels := 1
	if value, ok := params["channels"]; ok {
		channels, err = strconv.Atoi(value)
		if err != nil || channels < 1 || channels > 8 {
			return 0
		}
	}
	if codec := params["codec"]; codec != "" && !strings.EqualFold(codec, "pcm") {
		return 0
	}
	n, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(data)))
	if err != nil || n%int64(2*channels) != 0 {
		return 0
	}
	bytesPerSecond := int64(rate * channels * 2)
	return time.Duration(n/bytesPerSecond)*time.Second +
		time.Duration(n%bytesPerSecond)*time.Second/time.Duration(bytesPerSecond)
}

// Only fill in missing output. Settlement reads the billing snapshot in
// preference to usage, so both must agree without losing cached input details.
func (o *geminiOutputEstimate) fillMissingCompletion(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
	if usage.CompletionTokens > 0 {
		return
	}
	if usage.BillingUsage != nil && o.text.Len() == 0 && !o.hasInline {
		return
	}
	common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
	usage.CompletionTokens = service.EstimateTokenByModel(info.UpstreamModelName, o.text.String())
	usage.CompletionTokenDetails = dto.OutputTokenDetails{}
	if usage.CompletionTokens == 0 {
		audio := o.audio / geminiAudioTokenDuration
		if o.audio%geminiAudioTokenDuration != 0 {
			audio++
		}
		completion, clamp := common.QuotaFromFloatChecked(float64(o.images)*1400 + float64(audio))
		if info.QuotaClamp == nil {
			info.QuotaClamp = clamp
		}
		usage.CompletionTokens = completion
		usage.CompletionTokenDetails.AudioTokens = common.QuotaFromFloat(min(float64(audio), float64(completion)))
	}
	total, clamp := common.QuotaFromFloatChecked(float64(usage.PromptTokens) + float64(usage.CompletionTokens))
	if info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
	usage.TotalTokens = total
	if usage.BillingUsage == nil || usage.BillingUsage.GeminiUsageMetadata == nil {
		usage.BillingUsage = dto.NewEstimatedGeminiChatBillingUsage(usage)
	}
	if usage.BillingUsage == nil {
		return
	}
	// buildUsageFromGeminiMetadata owns a deep copy of this snapshot.
	usage.BillingUsage.Estimated = true
	meta := usage.BillingUsage.GeminiUsageMetadata
	if meta.PromptTokenCount == 0 && meta.ToolUsePromptTokenCount == 0 {
		meta.PromptTokenCount = usage.PromptTokens
	}
	meta.CandidatesTokenCount = usage.CompletionTokens
	meta.TotalTokenCount = usage.TotalTokens
	// A prompt-only snapshot may carry contradictory output details.
	// Rebuild only the estimated output so stale AUDIO or IMAGE entries
	// cannot incur extra charges when ao or img_o are priced separately.
	meta.ThoughtsTokenCount = 0
	meta.CandidatesTokensDetails = nil
	if audio := usage.CompletionTokenDetails.AudioTokens; audio > 0 {
		meta.CandidatesTokensDetails = append(meta.CandidatesTokensDetails, dto.GeminiPromptTokensDetails{Modality: "AUDIO", TokenCount: audio})
	}
}

func markGeminiGoogleSearchCall(c *gin.Context, response *dto.GeminiChatResponse) {
	if c == nil || response == nil {
		return
	}
	for _, candidate := range response.Candidates {
		if candidate.GroundingMetadata != nil && len(candidate.GroundingMetadata.WebSearchQueries) > 0 {
			c.Set("gemini_google_search_call", true)
			return
		}
	}
}

func buildUsageFromGeminiResponse(c *gin.Context, info *relaycommon.RelayInfo, response *dto.GeminiChatResponse) dto.Usage {
	usage := dto.Usage{PromptTokens: info.GetEstimatePromptTokens()}
	if metadata := response.GetUsageMetadata(); dto.HasGeminiUsageMetadataTokens(metadata) {
		usage = buildUsageFromGeminiMetadata(metadata, info.GetEstimatePromptTokens())
		if usage.CompletionTokens > 0 {
			return usage
		}
	}
	var output geminiOutputEstimate
	output.observe(response)
	output.fillMissingCompletion(c, info, &usage)
	return usage
}

func responseGeminiChat2OpenAI(c *gin.Context, response *dto.GeminiChatResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseGeminiChat2OpenAI(helper.GetResponseID(c), common.GetTimestamp(), response)
}

func streamResponseGeminiChat2OpenAI(geminiResponse *dto.GeminiChatResponse) (*dto.ChatCompletionsStreamResponse, bool) {
	return relayconvert.StreamResponseGeminiChat2OpenAI(geminiResponse)
}

func handleStream(c *gin.Context, info *relaycommon.RelayInfo, resp *dto.ChatCompletionsStreamResponse) error {
	streamData, err := common.Marshal(resp)
	if err != nil {
		return fmt.Errorf("failed to marshal stream response: %w", err)
	}
	err = openai.HandleStreamFormat(c, info, string(streamData), info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent)
	if err != nil {
		return fmt.Errorf("failed to handle stream format: %w", err)
	}
	return nil
}

func handleFinalStream(c *gin.Context, info *relaycommon.RelayInfo, resp *dto.ChatCompletionsStreamResponse) error {
	streamData, err := common.Marshal(resp)
	if err != nil {
		return fmt.Errorf("failed to marshal stream response: %w", err)
	}
	openai.HandleFinalResponse(c, info, string(streamData), resp.Id, resp.Created, resp.Model, resp.GetSystemFingerprint(), resp.Usage, false)
	return nil
}

// An HTTP 200 or a converter's synthetic finish is insufficient proof that the
// upstream answered. Track only the primary candidate, across frames if needed.
type geminiProtocolEvidence struct {
	output, finished, invalid bool
}

func (e *geminiProtocolEvidence) observe(reply *dto.GeminiChatResponse, data []byte) {
	if e.invalid || relaycommon.CapabilityResponseHasError(data) {
		e.invalid = true
		return
	}
	if feedback := reply.PromptFeedback; feedback != nil && feedback.BlockReason != nil {
		if reason := *feedback.BlockReason; reason != "" && reason != "BLOCK_REASON_UNSPECIFIED" {
			e.invalid = true
			return
		}
	}
	if len(reply.Candidates) == 0 {
		// An error envelope decodes as an empty reply. A usage-only frame
		// can legitimately follow the terminal candidate.
		e.invalid = !reply.HasUsageMetadata && reply.PromptFeedback == nil
		return
	}
	for i := range reply.Candidates {
		candidate := &reply.Candidates[i]
		if candidate.Index != 0 {
			continue
		}
		if e.finished || candidate.Content.Role != "" && candidate.Content.Role != "model" {
			e.invalid = true
			return
		}
		if reason := candidate.FinishReason; reason != nil {
			switch *reason {
			case "STOP":
				e.finished = true
			case "", "FINISH_REASON_UNSPECIFIED":
			default:
				e.invalid = true
				return
			}
		}
		if e.output {
			continue
		}
		for j := range candidate.Content.Parts {
			part := &candidate.Content.Parts[j]
			if part.Thought {
				continue
			}
			if strings.TrimSpace(part.Text) != "" || part.FunctionCall != nil && strings.TrimSpace(part.FunctionCall.FunctionName) != "" {
				e.output = true
				break
			}
		}
	}
}

func (e geminiProtocolEvidence) complete() bool {
	return e.output && e.finished && !e.invalid
}

func confirmGeminiProtocol(info *relaycommon.RelayInfo, reply *dto.GeminiChatResponse, body []byte) {
	if info.CapabilityProtocol != "gemini" {
		return
	}
	var evidence geminiProtocolEvidence
	evidence.observe(reply, body)
	if !evidence.complete() {
		info.CapabilityProtocol = ""
	}
}

func geminiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, callback func(data string, geminiResponse *dto.GeminiChatResponse) bool) (*dto.Usage, *types.NewAPIError) {
	var usage = &dto.Usage{}
	var output geminiOutputEstimate
	var hasBillableUsageMetadata bool
	var evidence geminiProtocolEvidence
	tools := newGeminiTools(info)
	var toolErr error

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var geminiResponse dto.GeminiChatResponse
		if err := tools.decode(common.StringToByteSlice(data), &geminiResponse); err != nil {
			if tools != nil {
				toolErr = err
			}
			evidence.invalid = true
			sr.Stop(fmt.Errorf("unmarshal: %w", err))
			return
		}
		if info.CapabilityProtocol == "gemini" {
			evidence.observe(&geminiResponse, common.StringToByteSlice(data))
		}

		if len(geminiResponse.Candidates) == 0 && geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
		}

		markGeminiGoogleSearchCall(c, &geminiResponse)

		output.observe(&geminiResponse)

		// 更新使用量统计
		if metadata := geminiResponse.GetUsageMetadata(); dto.HasGeminiUsageMetadataTokens(metadata) {
			mappedUsage := buildUsageFromGeminiMetadata(metadata, info.GetEstimatePromptTokens())
			*usage = mappedUsage
			hasBillableUsageMetadata = true
		}

		if tools != nil {
			wire, err := tools.adapt(common.StringToByteSlice(data), &geminiResponse, true)
			if err != nil {
				toolErr = err
				sr.Stop(err)
				return
			}
			if wire == nil {
				return
			}
			data = string(wire)
		}
		if !callback(data, &geminiResponse) {
			evidence.invalid = true
			sr.Stop(fmt.Errorf("gemini callback stopped"))
		}
	})

	if tools != nil && info.StreamStatus != nil {
		status := info.StreamStatus
		limited, _ := resp.Body.(*toolcompat.ResponseBody)
		if errors.Is(status.EndError, toolcompat.ErrResponseTooLarge) || limited != nil && limited.Overflowed() {
			toolErr = toolcompat.ErrResponseTooLarge
		}
		if toolErr == nil && c.Request.Context().Err() == nil && !c.GetBool("relay_stream_write_failed") {
			switch status.EndReason {
			case relaycommon.StreamEndReasonEOF, relaycommon.StreamEndReasonDone:
				toolErr = tools.tail(callback)
			case relaycommon.StreamEndReasonScannerErr, relaycommon.StreamEndReasonPanic, relaycommon.StreamEndReasonTimeout:
				toolErr = errGeminiToolResponse
			}
		}
		if toolErr != nil {
			info.MarkUpstreamFailureStatus(http.StatusBadGateway)
			return usage, toolcompat.ResponseError(toolErr)
		}
	}
	if info.CapabilityProtocol == "gemini" && !evidence.complete() {
		info.CapabilityProtocol = ""
	}
	if !hasBillableUsageMetadata {
		if info.ReceivedResponseCount == 0 {
			return usage, nil
		}
		usage.PromptTokens = info.GetEstimatePromptTokens()
	}
	output.fillMissingCompletion(c, info, usage)

	return usage, nil
}

func GeminiChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	id := helper.GetResponseID(c)
	createAt := common.GetTimestamp()
	publicModel := info.PublicResponseModelName(info.UpstreamModelName)
	state := relayconvert.NewGeminiToChatStreamState(id, createAt)
	var claudeFinish *dto.ChatCompletionsStreamResponse
	send := func(chunk *dto.ChatCompletionsStreamResponse) bool {
		if info.SendResponseCount == 0 {
			start := helper.GenerateStartEmptyResponse(id, createAt, publicModel, nil)
			if err := handleStream(c, info, start); err != nil {
				logger.LogError(c, err.Error())
				return false
			}
		}
		// Claude's final message_delta must include the last usage, which can
		// arrive after the candidate's terminal event.
		if info.RelayFormat == types.RelayFormatClaude && chunk.IsFinished() {
			claudeFinish = chunk
			return true
		}
		if err := handleStream(c, info, chunk); err != nil {
			logger.LogError(c, err.Error())
			return false
		}
		return true
	}

	var upstreamErr *types.NewAPIError
	var promptBlocked bool
	usage, err := geminiStreamHandler(c, info, resp, func(data string, input *dto.GeminiChatResponse) bool {
		// Gemini can return an error inside an otherwise valid SSE stream.
		// The successful response DTO ignores this field, as it does unknown fields.
		if gjson.Get(data, "error").Type != gjson.Null {
			upstreamErr = types.NewOpenAIError(errors.New("Gemini stream returned an error"), types.ErrorCodeBadResponse, http.StatusBadGateway)
			return false
		}
		if feedback := input.PromptFeedback; len(input.Candidates) == 0 && feedback != nil && feedback.BlockReason != nil {
			reason := strings.TrimSpace(*feedback.BlockReason)
			if reason != "" && !strings.EqualFold(reason, "BLOCK_REASON_UNSPECIFIED") {
				promptBlocked = true
			}
		}
		for _, chunk := range state.ConvertChunk(input, publicModel, nil) {
			if !send(chunk) {
				return false
			}
		}
		return true
	})
	if upstreamErr != nil {
		return nil, upstreamErr
	}
	if err != nil {
		return usage, err
	}
	if c.Request.Context().Err() != nil || c.GetBool("relay_stream_write_failed") || !info.StreamStatus.IsNormalEnd() || info.StreamStatus.HasErrors() {
		return usage, nil
	}
	// A blocked prompt has feedback but no candidate to finalize. Wait for
	// normal EOF so a later error wins and late usage reaches the client.
	if promptBlocked && info.SendResponseCount == 0 {
		if !send(helper.GenerateStopResponse(id, createAt, publicModel, types.FinishReasonContentFilter)) {
			return usage, nil
		}
	} else if info.SendResponseCount > 0 {
		for _, chunk := range state.Finalize(publicModel) {
			if !send(chunk) {
				return usage, nil
			}
		}
	}

	if info.RelayFormat == types.RelayFormatClaude {
		if claudeFinish == nil || info.EnsureClaudeConvertInfo().Done {
			return usage, nil
		}
		// Count the terminal chunk even when no content came between it and
		// message_start. The Claude converter uses the count to send its start.
		claudeFinish.Usage = usage
		if err := handleStream(c, info, claudeFinish); err != nil {
			logger.LogError(c, err.Error())
		}
		return usage, nil
	}
	response := helper.GenerateFinalUsageResponse(id, createAt, publicModel, *usage)
	if err := handleFinalStream(c, info, response); err != nil {
		common.SysLog("send final response failed: " + err.Error())
	}
	return usage, nil
}

func GeminiChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	output, apiErr := readGeminiGeneration(c, info, resp)
	if apiErr != nil {
		return nil, apiErr
	}
	geminiResponse, usage := output.response, output.usage
	responseBody := output.body
	var err error
	markGeminiGoogleSearchCall(c, &geminiResponse)
	if len(geminiResponse.Candidates) == 0 {
		var newAPIError *types.NewAPIError
		if geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
			newAPIError = types.NewOpenAIError(
				errors.New("request blocked by Gemini API: "+*geminiResponse.PromptFeedback.BlockReason),
				types.ErrorCodePromptBlocked,
				http.StatusBadRequest,
			)
		} else {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "gemini_empty_candidates")
			newAPIError = types.NewOpenAIError(
				errors.New("empty response from Gemini API"),
				types.ErrorCodeEmptyResponse,
				http.StatusInternalServerError,
			)
		}

		service.ResetStatusCode(newAPIError, c.GetString("status_code_mapping"))

		// 仅命中泄密关键词才替换（安全拦截原因等对用户有用，原样透传）
		if overrideText, ok := service.ErrorOverrideForChannelError(info.ChannelSetting, newAPIError.Error()); ok {
			newAPIError.ApplyUserMessageOverride(common.MessageWithRequestId(overrideText, c.GetString(common.RequestIdKey)))
		}

		switch info.RelayFormat {
		case types.RelayFormatClaude:
			c.JSON(newAPIError.StatusCode, gin.H{
				"type":  "error",
				"error": newAPIError.ToClaudeError(),
			})
		default:
			c.JSON(newAPIError.StatusCode, gin.H{
				"error": newAPIError.ToOpenAIError(),
			})
		}
		return &usage, nil
	}
	fullTextResponse := responseGeminiChat2OpenAI(c, &geminiResponse)
	fullTextResponse.Model = info.PublicResponseModelName(info.UpstreamModelName)

	fullTextResponse.Usage = usage

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		responseBody, err = common.Marshal(fullTextResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		convertResult, err := relayconvert.ConvertResponse(c, info, types.RelayFormatClaude, fullTextResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		break
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &usage, nil
}

func GeminiEmbeddingHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, types.NewOpenAIError(readErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	var geminiResponse dto.GeminiBatchEmbeddingResponse
	if jsonErr := common.Unmarshal(responseBody, &geminiResponse); jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if err := validateGeminiEmbeddingResponse(geminiResponse.Embeddings, geminiResponse.UsageMetadata); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}

	// convert to openai format response
	openAIResponse := dto.OpenAIEmbeddingResponse{
		Object: "list",
		Data:   make([]dto.OpenAIEmbeddingResponseItem, 0, len(geminiResponse.Embeddings)),
		Model:  info.PublicResponseModelName(info.UpstreamModelName),
	}

	for i, embedding := range geminiResponse.Embeddings {
		openAIResponse.Data = append(openAIResponse.Data, dto.OpenAIEmbeddingResponseItem{
			Object:    "embedding",
			Embedding: embedding.Values,
			Index:     i,
		})
	}

	// Prefer authoritative token counts and retain the existing estimate when absent.
	var usage *dto.Usage
	if upstream := geminiResponse.UsageMetadata.GeminiUsageMetadata(); upstream != nil {
		upstreamUsage := buildUsageFromGeminiMetadata(upstream, info.GetEstimatePromptTokens())
		usage = &upstreamUsage
	} else {
		usage = service.ResponseText2Usage(c, "", info.UpstreamModelName, info.GetEstimatePromptTokens())
	}
	openAIResponse.Usage = *usage

	jsonResponse, jsonErr := common.Marshal(openAIResponse)
	if jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	service.IOCopyBytesGracefully(c, resp, jsonResponse)
	return usage, nil
}

func GeminiImageHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	responseBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, types.NewOpenAIError(readErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	_ = resp.Body.Close()

	var geminiResponse dto.GeminiImageResponse
	if jsonErr := common.Unmarshal(responseBody, &geminiResponse); jsonErr != nil {
		return nil, types.NewOpenAIError(jsonErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if len(geminiResponse.Predictions) == 0 {
		return nil, types.NewOpenAIError(errors.New("no images generated"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	// convert to openai format response
	openAIResponse := dto.ImageResponse{
		Created: common.GetTimestamp(),
		Data:    make([]dto.ImageData, 0, len(geminiResponse.Predictions)),
	}

	for _, prediction := range geminiResponse.Predictions {
		if prediction.RaiFilteredReason != "" {
			continue // skip filtered image
		}
		openAIResponse.Data = append(openAIResponse.Data, dto.ImageData{
			B64Json: prediction.BytesBase64Encoded,
		})
	}

	jsonResponse, jsonErr := common.Marshal(openAIResponse)
	if jsonErr != nil {
		return nil, types.NewError(jsonErr, types.ErrorCodeBadResponseBody)
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	_, _ = c.Writer.Write(jsonResponse)

	// https://github.com/google-gemini/cookbook/blob/719a27d752aac33f39de18a8d3cb42a70874917e/quickstarts/Counting_Tokens.ipynb
	// each image has fixed 258 tokens
	const imageTokens = 258
	generatedImages := len(openAIResponse.Data)

	usage := &dto.Usage{
		PromptTokens:     imageTokens * generatedImages, // each generated image has fixed 258 tokens
		CompletionTokens: 0,                             // image generation does not calculate completion tokens
		TotalTokens:      imageTokens * generatedImages,
	}

	return usage, nil
}

type GeminiModelsResponse struct {
	Models        []dto.GeminiModel `json:"models"`
	NextPageToken string            `json:"nextPageToken"`
}

func FetchGeminiModels(baseURL, apiKey, proxyURL string) ([]string, error) {
	client, err := service.GetHttpClientWithProxy(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("创建HTTP客户端失败: %v", err)
	}

	allModels := make([]string, 0)
	nextPageToken := ""
	maxPages := 100 // Safety limit to prevent infinite loops

	for page := 0; page < maxPages; page++ {
		url := fmt.Sprintf("%s/v1beta/models", baseURL)
		if nextPageToken != "" {
			url = fmt.Sprintf("%s?pageToken=%s", url, nextPageToken)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		request, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("创建请求失败: %v", err)
		}

		request.Header.Set("x-goog-api-key", apiKey)

		response, err := client.Do(request)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("请求失败: %v", err)
		}

		if response.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			cancel()
			return nil, fmt.Errorf("服务器返回错误 %d: %s", response.StatusCode, string(body))
		}

		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		cancel()
		if err != nil {
			return nil, fmt.Errorf("读取响应失败: %v", err)
		}

		var modelsResponse GeminiModelsResponse
		if err = common.Unmarshal(body, &modelsResponse); err != nil {
			return nil, fmt.Errorf("解析响应失败: %v", err)
		}

		for _, model := range modelsResponse.Models {
			modelNameValue, ok := model.Name.(string)
			if !ok {
				continue
			}
			modelName := strings.TrimPrefix(modelNameValue, "models/")
			allModels = append(allModels, modelName)
		}

		nextPageToken = modelsResponse.NextPageToken
		if nextPageToken == "" {
			break
		}
	}

	return allModels, nil
}

// Embedding HTTP 200 responses must contain vectors and coherent nonnegative
// token counts before they can be returned and billed as successful requests.
func validateGeminiEmbeddingResponse(embeddings []*dto.ContentEmbedding, metadata *dto.GeminiEmbeddingUsageMetadata) error {
	if len(embeddings) == 0 {
		return errors.New("Gemini embedding response has no vectors")
	}
	for _, embedding := range embeddings {
		if embedding == nil || len(embedding.Values) == 0 {
			return errors.New("Gemini embedding response has an empty vector")
		}
	}
	if metadata == nil {
		return nil
	}
	if metadata.PromptTokenCount < 0 {
		return errors.New("Gemini embedding response has negative token usage")
	}
	remaining := metadata.PromptTokenCount
	for _, detail := range metadata.PromptTokenDetails {
		if detail.TokenCount < 0 || detail.TokenCount > remaining {
			return errors.New("Gemini embedding response has invalid modality token usage")
		}
		remaining -= detail.TokenCount
	}
	return nil
}
