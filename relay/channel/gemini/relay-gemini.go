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
	counted   int
	images    int
	audio     time.Duration
}

func (o *geminiOutputEstimate) observe(info *relaycommon.RelayInfo, response *dto.GeminiChatResponse) {
	if response == nil {
		return
	}
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			// Keep a bounded fallback for streams without a final usage
			// report. Estimate completed blocks once and release the text.
			const block = 1 << 20
			if o.text.Len()+len(part.Text) > block {
				o.countText(info, o.text.String())
				o.text.Reset()
			}
			if len(part.Text) > block {
				o.countText(info, part.Text)
			} else {
				o.text.WriteString(part.Text)
			}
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

func (o *geminiOutputEstimate) countText(info *relaycommon.RelayInfo, text string) {
	if text == "" || o.counted == common.MaxQuota {
		return
	}
	tokens := service.EstimateTokenByModel(info.UpstreamModelName, text)
	next, clamp := common.QuotaFromFloatChecked(float64(o.counted) + float64(tokens))
	if info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
	o.counted = next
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
	if usage.BillingUsage != nil && o.counted == 0 && o.text.Len() == 0 && !o.hasInline {
		return
	}
	common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
	o.countText(info, o.text.String())
	usage.CompletionTokens = o.counted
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
	// A total-only reply with no usable prompt estimate starts with the
	// entire total reserved for input. Split out the locally observed
	// response without increasing the total or consuming measured cache
	// and tool input. Never adjust an explicitly reported prompt.
	if b := usage.BillingUsage; b != nil && b.Estimated && b.GeminiUsageMetadata != nil &&
		usage.TotalTokens > 0 && usage.TotalTokens == usage.PromptTokens {
		m := b.GeminiUsageMetadata
		usage.CompletionTokens = min(usage.CompletionTokens, max(0, m.PromptTokenCount-m.CachedContentTokenCount))
		usage.CompletionTokenDetails.AudioTokens = min(usage.CompletionTokenDetails.AudioTokens, usage.CompletionTokens)
		m.PromptTokenCount -= usage.CompletionTokens
		usage.PromptTokens -= usage.CompletionTokens
		usage.PromptTokensDetails.TextTokens = min(usage.PromptTokensDetails.TextTokens, usage.PromptTokens)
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

func responseGeminiChat2OpenAI(c *gin.Context, response *dto.GeminiChatResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseGeminiChat2OpenAI(helper.GetResponseID(c), common.GetTimestamp(), response)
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

func (e *geminiProtocolEvidence) observe(reply *dto.GeminiChatResponse) {
	if e.invalid {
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
			if relaycommon.HasAnswerText(part.Text) || part.FunctionCall != nil && strings.TrimSpace(part.FunctionCall.FunctionName) != "" {
				e.output = true
				break
			}
		}
	}
}

func (e geminiProtocolEvidence) complete() bool {
	return e.output && e.finished && !e.invalid
}

func confirmGeminiProtocol(info *relaycommon.RelayInfo, reply *dto.GeminiChatResponse) {
	if info.CapabilityProtocol != "gemini" {
		return
	}
	var evidence geminiProtocolEvidence
	evidence.observe(reply)
	if !evidence.complete() {
		info.CapabilityProtocol = ""
	}
}

func geminiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, callback func(data string, geminiResponse *dto.GeminiChatResponse) bool) (*dto.Usage, *types.NewAPIError) {
	usage := &dto.Usage{}
	var output geminiOutputEstimate
	var evidence geminiProtocolEvidence
	var metadata dto.GeminiUsageMetadata
	delivery := newGeminiDelivery(info)
	tools := newGeminiTools(info)
	var failure string
	var delivered bool
	// Preserve native frame order, but wait for trailing provider errors
	// before publishing a small STOP and its final metering frames.
	type terminalFrame struct {
		data  string
		reply *dto.GeminiChatResponse
	}
	var tail []terminalFrame
	remaining := 128 << 10

	// Do not count text held by tool repair as delivered. A failed required
	// call may have produced reasoning and usage without yielding any result.
	deliver := func(data string, reply *dto.GeminiChatResponse) bool {
		if failure = delivery.observe(info, reply, true); failure != "" {
			if failure == "invalid_tool" && tools != nil {
				tools.policy.InvalidCall()
			}
			return false
		}
		// Suppress a false native STOP, even if a later usage frame follows.
		if delivery.stopped && delivery.failure(false) != "" {
			return true
		}
		// A client can execute a structured call as soon as it sees it.
		// Wait for completion, including any later calls that could violate
		// parallel=false or reuse an earlier ID.
		if delivery.tool {
			if len(data) > remaining+toolcompat.MaxCallBytes || len(tail) >= 256 {
				failure = "invalid_tool"
				return false
			}
			tail = append(tail, terminalFrame{data, reply})
			remaining -= len(data)
			return true
		}
		if info.RelayFormat == types.RelayFormatGemini && delivery.stopped {
			if len(data) <= remaining && len(tail) < 16 {
				tail = append(tail, terminalFrame{data, reply})
				remaining -= len(data)
				return true
			}
			// Large media or multi-candidate responses stay streaming.
			for _, frame := range tail {
				if !callback(frame.data, frame.reply) {
					return false
				}
			}
			tail, remaining = nil, 0
		}
		if !callback(data, reply) {
			return false
		}
		delivered = delivery.visible
		return true
	}
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		frame := common.StringToByteSlice(data)
		if sr.ErrorEvent || relaycommon.CapabilityResponseHasError(frame) {
			failure = "stream_error"
			if tools != nil && tools.policy.StreamError(frame, sr.ErrorEvent) {
				failure = "invalid_tool"
			}
			sr.Stop(errors.New("Gemini stream returned an error"))
			return
		}
		var reply dto.GeminiChatResponse
		if err := tools.decode(frame, &reply); err != nil {
			failure = "abnormal_end"
			sr.Stop(errors.New("invalid Gemini stream data"))
			return
		}
		if info.CapabilityProtocol == "gemini" {
			evidence.observe(&reply)
		}
		if len(reply.Candidates) == 0 && reply.PromptFeedback != nil && reply.PromptFeedback.BlockReason != nil {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *reply.PromptFeedback.BlockReason))
		}
		markGeminiGoogleSearchCall(c, &reply)
		output.observe(info, &reply)
		// Gemini reports cumulative usage. Clone the final snapshot once
		// after the reader joins.
		if measured := reply.GetUsageMetadata(); validGeminiGenerationUsage(measured) {
			metadata = mergeGeminiStreamUsage(metadata, *measured)
		}
		if tools != nil {
			wire, err := tools.adapt(frame, &reply, true)
			if err != nil {
				failure = "invalid_tool"
				sr.Stop(err)
				return
			}
			if wire == nil {
				return
			}
			data = string(wire)
		}
		if !deliver(data, &reply) {
			sr.Stop(errors.New("Gemini stream interrupted"))
		}
	})

	status := info.StreamStatus
	requestErr := c.Request.Context().Err()
	cancelled := requestErr != nil || info.StreamOutcome().DownstreamCancelled
	if status != nil {
		switch status.EndReason {
		case relaycommon.StreamEndReasonPanic, relaycommon.StreamEndReasonTimeout:
			cancelled = false
		case relaycommon.StreamEndReasonScannerErr:
			cancelled = requestErr != nil && errors.Is(status.EndError, requestErr)
		}
	}
	if failure == "" && !cancelled {
		switch {
		case status == nil || !status.IsNormalEnd() || status.HasErrors() || c.GetBool("relay_stream_write_failed"):
			failure = "abnormal_end"
		case tools != nil:
			limited, _ := resp.Body.(*toolcompat.ResponseBody)
			if limited != nil && limited.Overflowed() || tools.tail(deliver) != nil {
				failure = "invalid_tool"
			}
		}
	}
	if failure == "" && !cancelled {
		failure = delivery.failure(true)
	}
	if failure == "" && !cancelled {
		for _, frame := range tail {
			if !callback(frame.data, frame.reply) {
				if c.Request.Context().Err() != nil {
					cancelled = true
				} else {
					failure = "abnormal_end"
				}
				break
			}
			delivered = delivery.visible
		}
	}
	if info.CapabilityProtocol == "gemini" && (!evidence.complete() || failure != "" || cancelled) {
		info.CapabilityProtocol = ""
	}
	if dto.HasGeminiUsageMetadataTokens(&metadata) {
		*usage = buildUsageFromGeminiMetadata(&metadata, info.GetEstimatePromptTokens())
		delivery.checkLimit(info, usage, &metadata)
	}
	if failure != "" && !delivered {
		return nil, info.MarkResponseFailure(failure, nil)
	}
	if cancelled && failure == "" {
		info.MarkDownstreamCancelled()
		if usage.BillingUsage == nil && !delivery.visible && !delivery.thought {
			info.MarkCancelledWithoutBillableOutput()
			return usage, nil
		}
	}
	if usage.BillingUsage == nil {
		usage.PromptTokens = info.GetEstimatePromptTokens()
	}
	output.fillMissingCompletion(c, info, usage)
	if failure != "" {
		return usage, info.MarkResponseFailure(failure, usage)
	}
	if !cancelled {
		info.MarkUpstreamCompleted()
		if tools != nil && !delivery.limited && !delivery.blocked {
			tools.confirmNative()
		}
	}
	return usage, nil
}

// A late conversion or write failure must not refund an answer that
// already reached the client, nor turn a pure cancellation into a 502.
func geminiTerminalWriteError(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) *types.NewAPIError {
	if c.Request.Context().Err() != nil {
		info.MarkDownstreamCancelled()
		return nil
	}
	if !helper.StreamDataWritten(c) {
		usage = nil
	}
	return info.MarkResponseFailure("abnormal_end", usage)
}

func GeminiChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	id := helper.GetResponseID(c)
	createAt := common.GetTimestamp()
	publicModel := info.PublicResponseModelName(info.UpstreamModelName)
	state := relayconvert.NewGeminiToChatStreamState(id, createAt)
	var finishes []*dto.ChatCompletionsStreamResponse
	send := func(chunk *dto.ChatCompletionsStreamResponse) bool {
		if info.SendResponseCount == 0 {
			start := helper.GenerateStartEmptyResponse(id, createAt, publicModel, nil)
			if err := handleStream(c, info, start); err != nil {
				logger.LogError(c, err.Error())
				return false
			}
		}
		if err := handleStream(c, info, chunk); err != nil {
			logger.LogError(c, err.Error())
			return false
		}
		return true
	}

	var promptBlocked bool
	usage, err := geminiStreamHandler(c, info, resp, func(_ string, input *dto.GeminiChatResponse) bool {
		if feedback := input.PromptFeedback; len(input.Candidates) == 0 && feedback != nil && feedback.BlockReason != nil {
			reason := strings.TrimSpace(*feedback.BlockReason)
			if reason != "" && !strings.EqualFold(reason, "BLOCK_REASON_UNSPECIFIED") {
				promptBlocked = true
			}
		}
		for _, chunk := range state.ConvertChunk(input, publicModel, nil) {
			// A late provider error can invalidate a candidate finish.
			// The converter emits at most one finish per candidate.
			if chunk.IsFinished() {
				finishes = append(finishes, chunk)
				continue
			}
			if !send(chunk) {
				return false
			}
		}
		return true
	})
	if err != nil {
		return usage, err
	}
	if c.Request.Context().Err() != nil || c.GetBool("relay_stream_write_failed") || !info.StreamStatus.IsNormalEnd() || info.StreamStatus.HasErrors() {
		return usage, nil
	}
	if promptBlocked && len(finishes) == 0 {
		finishes = append(finishes, helper.GenerateStopResponse(id, createAt, publicModel, types.FinishReasonContentFilter))
	}
	for _, finish := range finishes {
		if info.RelayFormat == types.RelayFormatClaude {
			finish.Usage = usage
		}
		if !send(finish) {
			return usage, geminiTerminalWriteError(c, info, usage)
		}
	}
	if info.RelayFormat == types.RelayFormatClaude {
		return usage, nil
	}
	response := helper.GenerateFinalUsageResponse(id, createAt, publicModel, *usage)
	if err := handleFinalStream(c, info, response); err != nil {
		common.SysLog("send final response failed: " + err.Error())
		return usage, geminiTerminalWriteError(c, info, usage)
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
