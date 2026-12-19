package controller

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

const capabilityOutputLimit = 128

// Gemini channels also advertise non-text operations behind generateContent.
// Check the mapped name, including compatible providers' own text model names.
func geminiCapabilityTextModel(upstream string) bool {
	name := strings.ToLower(strings.TrimSpace(upstream))
	if name == "" || len(name) > 255 || strings.ContainsAny(name, "?#") ||
		common.IsImageGenerationModel(name) || model_setting.IsGeminiModelSupportImagine(name) {
		return false
	}
	name = "-" + strings.ReplaceAll(strings.ReplaceAll(name, "/", "-"), "_", "-") + "-"
	for _, part := range []string{"-embedding-", "-embeddings-", "-image-", "-imagen-", "-nano-banana-",
		"-veo-", "-video-", "-tts-", "-audio-", "-live-", "-computer-use-", "-deep-research-", "-aqa-"} {
		if strings.Contains(name, part) {
			return false
		}
	}
	return true
}

// Gemini counts thought tokens against maxOutputTokens. Leave room for
// both the minimum thinking budget and a visible answer on known models.
// Never pass the user's high-effort suffix through to a synthetic sample.
func capabilityProbeGeneration(p model.ChannelCapability) (int, *dto.GeminiThinkingConfig) {
	if !p.GeminiChannel || p.Protocol != "gemini" {
		return capabilityOutputLimit, nil
	}
	name := p.UpstreamModel
	if name == "" {
		name = p.Model
	}
	name, _, _ = strings.Cut(name, "-thinking-")
	name = strings.TrimSuffix(strings.TrimSuffix(name, "-thinking"), "-nothinking")
	if base, _, ok := reasoning.TrimEffortSuffix(name); ok {
		name = base
	}
	switch strings.TrimSuffix(name, "-preview") {
	case "gemini-2.5-flash", "gemini-2.5-flash-lite", "gemini-2.5-flash-lite-preview-09-2025":
		return capabilityOutputLimit, &dto.GeminiThinkingConfig{ThinkingBudget: common.GetPointer(0)}
	case "gemini-2.5-pro", "gemini-2.5-pro-preview-06-05":
		return 256, &dto.GeminiThinkingConfig{ThinkingBudget: common.GetPointer(128)}
	case "gemini-3-flash", "gemini-3.1-flash-lite":
		return capabilityOutputLimit, &dto.GeminiThinkingConfig{ThinkingLevel: "minimal"}
	case "gemini-3-pro", "gemini-3.1-pro", "gemini-3.1-pro-preview-customtools",
		"gemini-4-argon", "gemini-4-carbon", "gemini-4-neon", "gemini-4-hydrogen":
		return 256, &dto.GeminiThinkingConfig{ThinkingLevel: "low"}
	default:
		return capabilityOutputLimit, nil
	}
}

func capabilityProbeOutputLimit(p model.ChannelCapability) int {
	limit, _ := capabilityProbeGeneration(p)
	return limit
}

// Health checks report milliseconds. Give non-streaming generation time to
// finish even when a fast greeting hides slow long-input prefill. A timeout
// increases the next attempt's allowance, never the measured input bound.
// The normal relay client's operator-configured limits still take precedence.
func capabilitySampleTimeout(responseMS, target int, p model.ChannelCapability) int {
	floor := 90
	if target >= 8192 {
		floor = 180
	}
	measured := (min(300000, max(0, responseMS)) + 999) / 1000
	if p.LastResult == "timeout" {
		floor += min(3, max(1, p.ProbeFailures)) * 60
	}
	return min(300, max(floor, 2*measured+15))
}

type capabilitySample struct {
	TimeoutSeconds int
	ReservedTokens int
	InputTokens    int
	KeyFingerprint string
	UpstreamModel  string
	Protocol       string // actual wire protocol, after the ingress adapter
	Run            func() capabilitySampleResult
}

type capabilitySampleResult struct {
	Status                            string
	Tokens, InputTokens, ExcessOutput int
	Instruction, Head, Middle, Tail   bool
}

// Unknown or implausibly low input usage cannot release a reservation.
// If output alone exceeds its cap, account for that excess as well.
func (s *capabilitySample) charge(result capabilitySampleResult) int {
	if result.Status != "ok" && result.Status != "output_overrun" || result.InputTokens < s.InputTokens/2 || result.Tokens < s.InputTokens/2 {
		return max(s.ReservedTokens+result.ExcessOutput, result.InputTokens, result.Tokens)
	}
	return result.Tokens
}

type capabilityMarkers struct {
	prefix, head, middle, tail string
}

// The prefix is an independent system instruction. None of the three user
// markers is repeated in the question, so losing one cannot be masked by it.
func (m capabilityMarkers) request(profile model.ChannelCapability, target, outputLimit int, thinking *dto.GeminiThinkingConfig) (dto.Request, types.RelayFormat, string, error) {
	system := "Begin your reply with the 12-character code after the equals sign: PREFIX=" + m.prefix + ". Add a space, then answer the user. Omit all labels."
	var user strings.Builder
	user.Grow(target * 6)
	user.WriteString("HEAD=" + m.head + "\n")
	// Short common words are approximately a token each. Varying the filler
	// avoids a long repeated phrase and ensures probes do not share a prefix.
	words := [...]string{" blue", " red", " wind", " air", " cat", " tree", " day", " rain", " north", " light", " sun", " town", " star", " time", " green", " water"}
	count := target - 100
	for i := 0; i < count; i++ {
		if i == count/2 {
			user.WriteString("\nMIDDLE=" + m.middle + "\n")
		}
		user.WriteString(words[rand.IntN(len(words))])
	}
	user.WriteString("\nTAIL=" + m.tail + "\nGive the three codes after HEAD, MIDDLE and TAIL, in order, separated by spaces. No explanation.")
	text := user.String()
	limit := uint(outputLimit)
	switch profile.Protocol {
	case "chat":
		request := &dto.GeneralOpenAIRequest{Model: profile.Model, MaxTokens: &limit}
		request.Messages = []dto.Message{{Role: request.GetSystemRoleName(), Content: system}, {Role: "user", Content: text}}
		return request, types.RelayFormatOpenAI, "/v1/chat/completions", nil
	case "claude":
		request := &dto.ClaudeRequest{Model: profile.Model, System: system, MaxTokens: &limit, Messages: []dto.ClaudeMessage{{Role: "user", Content: text}}}
		return request, types.RelayFormatClaude, "/v1/messages", nil
	case "responses":
		instructions, err := common.Marshal(system)
		if err != nil {
			return nil, "", "", err
		}
		input, err := common.Marshal(text)
		if err != nil {
			return nil, "", "", err
		}
		request := &dto.OpenAIResponsesRequest{Model: profile.Model, Instructions: instructions, Input: input, MaxOutputTokens: &limit}
		return request, types.RelayFormatOpenAIResponses, "/v1/responses", nil
	case "gemini":
		request := &dto.GeminiChatRequest{
			SystemInstructions: &dto.GeminiChatContent{Parts: []dto.GeminiPart{{Text: system}}},
			Contents:           []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: text}}}},
			GenerationConfig:   dto.GeminiChatGenerationConfig{MaxOutputTokens: &limit, ThinkingConfig: thinking},
		}
		return request, types.RelayFormatGemini, "/v1beta/models/" + url.PathEscape(profile.Model) + ":generateContent", nil
	default:
		return nil, "", "", errors.New("unsupported capability protocol")
	}
}

// Pin an enabled key on a local copy only. Calling a polling channel's normal
// selector would advance the user's next key, even for an unfunded probe.
func capabilityProbeKey(channel *model.Channel, fingerprint string) (string, int, error) {
	keys := []string{channel.Key}
	if channel.ChannelInfo.IsMultiKey {
		keys = channel.GetKeys()
	}
	chosen, eligible := -1, 0
	for i, key := range keys {
		if key == "" {
			continue
		}
		if status, ok := channel.ChannelInfo.MultiKeyStatusList[i]; channel.ChannelInfo.IsMultiKey && ok && status != common.ChannelStatusEnabled {
			continue
		}
		if fingerprint != "" {
			if service.CapabilityKeyFingerprint(key) == fingerprint {
				return key, i, nil
			}
			continue
		}
		// Keep a uniform enabled key without allocating another slice per probe.
		eligible++
		if rand.IntN(eligible) == 0 {
			chosen = i
		}
	}
	if chosen < 0 {
		return "", 0, errors.New("no matching enabled credential")
	}
	return keys[chosen], chosen, nil
}

// This allowlist is intentionally independent of the chat adapter fallback.
// In particular, passing through an OpenAI-shaped body does not make a job,
// polling, SDK or uncapped provider a single bounded HTTP completion.
func supportsCapabilityProbe(ch *model.Channel, profile model.ChannelCapability) bool {
	if ch.Type < 0 || ch.Type >= len(constant.ChannelBaseURLs) {
		return false
	}
	// Bound configuration before conversion or override expansion. These
	// limits apply only to synthetic requests.
	const maxConfig = 64 << 10
	if len(ch.OtherSettings) > maxConfig || len(ch.Other) > maxConfig || len(ch.GetBaseURL()) > maxConfig ||
		ch.OpenAIOrganization != nil && len(*ch.OpenAIOrganization) > maxConfig ||
		ch.Setting != nil && len(*ch.Setting) > maxConfig ||
		ch.ParamOverride != nil && len(*ch.ParamOverride) > maxConfig ||
		ch.HeaderOverride != nil && len(*ch.HeaderOverride) > maxConfig {
		return false
	}
	if strings.ContainsAny(ch.GetBaseURL(), "?#") || strings.ContainsAny(profile.UpstreamModel, "?#") || strings.ContainsAny(profile.Model, "?#") {
		return false
	}
	switch ch.Type {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic, constant.ChannelTypeGemini,
		constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API, constant.ChannelTypeSubmodel,
		constant.ChannelTypeOpenRouter, constant.ChannelTypeDeepSeek, constant.ChannelTypeXai,
		constant.ChannelTypeMoonshot, constant.ChannelTypeSiliconFlow, constant.ChannelTypeXinference,
		constant.ChannelTypeMistral, constant.ChannelTypeMiniMax, constant.ChannelTypeAli,
		constant.ChannelTypeVolcEngine, constant.ChannelTypeZhipu_v4, constant.ChannelTypeBaiduV2,
		constant.ChannelTypeCustom, constant.ChannelTypeAdvancedCustom:
		return true
	case constant.ChannelTypeAzure:
		return !strings.ContainsAny(ch.Other+ch.GetOtherSettings().AzureResponsesVersion, "?&#")
	default:
		return false
	}
}

// The ingress protocol may have been converted. A max_tokens on a chat
// payload sent to an embedding, image or Responses endpoint is not a cap.
func capabilityProbePath(c *gin.Context, info *relaycommon.RelayInfo, prepared *relay.PreparedCapabilityRequest) string {
	// A short template can otherwise expand to many copies of a large key
	// when the adapter substitutes credentials after budget approval.
	keyCopies := 1
	for _, value := range info.HeadersOverride {
		if template, ok := value.(string); ok {
			keyCopies += strings.Count(template, "{api_key}")
		}
	}
	var path string
	if info.ChannelType == constant.ChannelTypeAdvancedCustom {
		// GetRequestURL for this adapter can run a DNS lookup. Leave that
		// check for the funded dispatch and inspect the matched rule here.
		route, ok := info.ChannelOtherSettings.AdvancedCustom.MatchPathForModel(c.Request.URL.Path, info.OriginModelName)
		if !ok || strings.ContainsAny(route.UpstreamPath, "?#") ||
			(route.Auth != nil && strings.TrimSpace(route.Auth.Type) == dto.AdvancedCustomAuthTypeQuery) {
			return ""
		}
		if route.Auth != nil {
			keyCopies += strings.Count(route.Auth.Value, "{api_key}")
		}
		u, err := url.Parse(strings.TrimSpace(route.UpstreamPath))
		if err != nil {
			return ""
		}
		path = u.Path
	} else {
		// SiliconFlow.DoRequest delegates to the OpenAI adapter, whose
		// Claude and Gemini routes differ from SiliconFlow.GetRequestURL.
		adaptor := prepared.Adaptor
		if info.ChannelType == constant.ChannelTypeSiliconFlow {
			adaptor = relay.GetAdaptor(constant.APITypeOpenAI)
		}
		// Gemini strips thinking suffixes during URL construction.
		modelName := info.UpstreamModelName
		endpoint, err := adaptor.GetRequestURL(info)
		info.UpstreamModelName = modelName
		if err != nil {
			return ""
		}
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Fragment != "" {
			return ""
		}
		// Even a query-free base URL can gain query parameters through
		// Gemini's configurable API version.
		if info.ChannelType == constant.ChannelTypeGemini && u.RawQuery != "" {
			return ""
		}
		path = u.Path
	}
	if len(info.ApiKey) > (64<<10)/keyCopies {
		return ""
	}
	path = strings.TrimRight(path, "/")
	// The passive protocol classifier includes streaming endpoints. An
	// active sample must always have a bounded, non-streaming response.
	if strings.HasSuffix(path, ":streamGenerateContent") {
		return ""
	}
	// A custom route can hard-code a model different from the alias.
	if modelPath, ok := strings.CutSuffix(path, ":generateContent"); ok {
		if i := strings.LastIndex(modelPath, "/models/"); i >= 0 && !geminiCapabilityTextModel(modelPath[i+len("/models/"):]) {
			return ""
		}
	}
	return path
}

func capabilityTransportFailure(ctx context.Context, err error) capabilitySampleResult {
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &networkError) && networkError.Timeout() {
		return capabilitySampleResult{Status: "timeout"}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return capabilitySampleResult{Status: "upstream_error"}
	}
	return capabilitySampleResult{Status: "error"}
}

func prepareCapabilitySample(ctx context.Context, channel *model.Channel, profile model.ChannelCapability, target int) (*capabilitySample, error) {
	if channel == nil || channel.Id != profile.ChannelID || channel.Status != common.ChannelStatusEnabled ||
		target < 512 || target > 262144 || ctx == nil || ctx.Err() != nil ||
		profile.Model == "" || len(profile.Model) > 255 || len(profile.UpstreamModel) > 255 ||
		common.IsImageGenerationModel(profile.UpstreamModel) || !supportsCapabilityProbe(channel, profile) {
		return nil, errors.New("invalid capability probe target")
	}
	profile.GeminiChannel = channel.Type == constant.ChannelTypeGemini
	if profile.GeminiChannel && profile.UpstreamModel != "" && !geminiCapabilityTextModel(profile.UpstreamModel) {
		return nil, errors.New("unsupported Gemini probe model")
	}
	selected := *channel
	key, index, err := capabilityProbeKey(channel, profile.KeyFingerprint)
	if err != nil {
		return nil, err
	}
	selected.Key, selected.Keys, selected.ChannelInfo.IsMultiKey = key, nil, false

	var seed [24]byte
	if _, err = crand.Read(seed[:]); err != nil {
		return nil, err
	}
	markers := capabilityMarkers{fmt.Sprintf("%X", seed[:6]), fmt.Sprintf("%X", seed[6:12]), fmt.Sprintf("%X", seed[12:18]), fmt.Sprintf("%X", seed[18:])}
	outputLimit, thinking := capabilityProbeGeneration(profile)
	request, format, path, err := markers.request(profile, target, outputLimit, thinking)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	body, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	defer common.CleanupBodyStorage(c)
	if middleware.SetupContextForSelectedChannel(c, &selected, profile.Model) != nil {
		return nil, errors.New("cannot configure capability probe")
	}
	if !safeCapabilityOverrides(common.GetContextKeyStringMap(c, constant.ContextKeyChannelParamOverride)) {
		return nil, errors.New("unsupported capability probe override")
	}
	if channel.ChannelInfo.IsMultiKey {
		common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, true)
		common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, index)
	}
	info, err := relaycommon.GenRelayInfo(c, format, request, nil)
	if err != nil {
		return nil, err
	}
	prepared, err := relay.PrepareCapabilityRequest(c, info)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	upstreamPath := capabilityProbePath(c, info, prepared)
	protocol := relaycommon.CapabilityUpstreamProtocol(upstreamPath, info.ChannelType)
	extra := max(0, len(prepared.Body)-len(body))
	if common.GetContextKeyBool(c, constant.ContextKeySystemPromptOverride) {
		extra = max(extra, len(info.ChannelSetting.SystemPrompt))
	}
	if protocol == "gemini" && !geminiCapabilityTextModel(info.UpstreamModelName) {
		return nil, errors.New("unsupported Gemini probe model")
	}
	if protocol == "" || info.IsStream || extra > 64<<10 || !markers.validRequest(prepared.Body, info.UpstreamModelName, protocol, outputLimit, thinking) {
		return nil, errors.New("unbounded or altered capability probe")
	}
	// Filler consists of known single-token words. Count each additional
	// wire byte as a token, then allow another 25% for tokenizer differences.
	// Never run the shared tokenizer over a large synthetic payload.
	reserve := target + extra
	// Gemini puts its final model in the URL. Thinking suffixes can be
	// removed by the adapter, and a custom route can pin a different model.
	upstreamModel := info.UpstreamModelName
	if protocol == "gemini" {
		path := strings.TrimSuffix(upstreamPath, ":generateContent")
		if i := strings.LastIndex(path, "/models/"); i >= 0 {
			upstreamModel = path[i+len("/models/"):]
		}
	}
	// The original request is no longer needed for dispatch.
	c.Request.Body = http.NoBody
	info.Request = nil
	sample := &capabilitySample{
		TimeoutSeconds: capabilitySampleTimeout(channel.ResponseTime, target, profile),
		InputTokens:    target,
		ReservedTokens: reserve + (reserve+3)/4 + outputLimit,
		KeyFingerprint: service.CapabilityKeyFingerprint(key),
		Protocol:       protocol,
		UpstreamModel:  upstreamModel,
	}
	sample.Run = sync.OnceValue(func() capabilitySampleResult {
		timeout, cancel := context.WithTimeout(ctx, time.Duration(sample.TimeoutSeconds)*time.Second)
		defer cancel()
		if timeout.Err() != nil {
			return capabilityTransportFailure(timeout, nil)
		}
		c.Request = c.Request.WithContext(timeout)
		response, err := prepared.Adaptor.DoRequest(c, info, bytes.NewReader(prepared.Body))
		resp, ok := response.(*http.Response)
		if !ok || resp == nil || resp.Body == nil {
			return capabilityTransportFailure(timeout, err)
		}
		defer resp.Body.Close()
		if err != nil || timeout.Err() != nil {
			return capabilityTransportFailure(timeout, err)
		}
		// A 429 or 503 is conclusive even with a truncated body. Avoid
		// holding the probe slot to wait for an unreliable error stream.
		if status := capabilityProbeHTTPStatus(resp.StatusCode); status != "" {
			cancel()
			return capabilitySampleResult{Status: status}
		}
		const maxResponse = 128 << 10
		contentType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
		if resp.ContentLength > maxResponse || strings.EqualFold(strings.TrimSpace(contentType), "text/event-stream") {
			cancel()
			return capabilitySampleResult{Status: "error"}
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
		if err != nil || timeout.Err() != nil {
			failure := capabilityTransportFailure(timeout, err)
			cancel()
			return failure
		}
		if len(data) > maxResponse {
			cancel()
			return capabilitySampleResult{Status: "error"}
		}
		if resp.StatusCode != http.StatusOK {
			return capabilitySampleResult{Status: capabilityProbeHTTPFailure(upstreamPath, resp.StatusCode, data)}
		}
		if len(bytes.TrimSpace(data)) == 0 {
			return capabilitySampleResult{Status: "upstream_error"}
		}
		result := markers.evaluate(protocol, data, outputLimit)
		// An empty or incomplete generation is inconclusive. Only a normal
		// response envelope can enter the bounded upstream retry path here.
		// Configuration failures and explicit error payloads stay terminal.
		if result.Status == "error" {
			if _, ok := service.CapabilityResponseObject(string(data)); ok {
				result.Status = "upstream_error"
			}
		}
		return result
	})
	return sample, nil
}
