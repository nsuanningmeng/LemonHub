package controller

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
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
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const capabilityOutputLimit = 128

type capabilitySample struct {
	ReservedTokens int
	InputTokens    int
	KeyFingerprint string
	Run            func() capabilitySampleResult
}

type capabilitySampleResult struct {
	Status                          string
	Tokens, InputTokens             int
	Instruction, Head, Middle, Tail bool
}

type capabilityMarkers struct {
	prefix, head, middle, tail string
}

// The prefix is an independent system instruction. None of the three user
// markers is repeated in the question, so losing one cannot be masked by it.
func (m capabilityMarkers) request(profile model.ChannelCapability, target int) (dto.Request, types.RelayFormat, string, error) {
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
	limit := uint(capabilityOutputLimit)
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
			GenerationConfig:   dto.GeminiChatGenerationConfig{MaxOutputTokens: &limit},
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
func capabilityProbeProtocol(c *gin.Context, info *relaycommon.RelayInfo, prepared *relay.PreparedCapabilityRequest) string {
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
		path = route.UpstreamPath
	} else {
		// Gemini strips thinking suffixes during URL construction.
		modelName := info.UpstreamModelName
		endpoint, err := prepared.Adaptor.GetRequestURL(info)
		info.UpstreamModelName = modelName
		if err != nil {
			return ""
		}
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Fragment != "" {
			return ""
		}
		path = u.Path
	}
	if len(info.ApiKey) > (64<<10)/keyCopies {
		return ""
	}
	path = strings.TrimRight(path, "/")
	switch {
	case strings.HasSuffix(path, "/chat/completions"), info.ChannelType == constant.ChannelTypeMiniMax && strings.HasSuffix(path, "/text/chatcompletion_v2"):
		return "chat"
	case strings.HasSuffix(path, "/messages"):
		return "claude"
	case strings.HasSuffix(path, "/responses"):
		return "responses"
	case strings.HasSuffix(path, ":generateContent"):
		return "gemini"
	default:
		return ""
	}
}

func prepareCapabilitySample(ctx context.Context, channel *model.Channel, profile model.ChannelCapability, target int) (*capabilitySample, error) {
	if channel == nil || channel.Id != profile.ChannelID || channel.Status != common.ChannelStatusEnabled ||
		target < 512 || target > 262144 || ctx == nil || ctx.Err() != nil ||
		profile.Model == "" || len(profile.Model) > 255 || len(profile.UpstreamModel) > 255 ||
		common.IsImageGenerationModel(profile.UpstreamModel) || !supportsCapabilityProbe(channel, profile) {
		return nil, errors.New("invalid capability probe target")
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
	request, format, path, err := markers.request(profile, target)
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
	protocol := capabilityProbeProtocol(c, info, prepared)
	extra := max(0, len(prepared.Body)-len(body))
	if common.GetContextKeyBool(c, constant.ContextKeySystemPromptOverride) {
		extra = max(extra, len(info.ChannelSetting.SystemPrompt))
	}
	if protocol == "" || info.IsStream || extra > 64<<10 || !markers.validRequest(prepared.Body, info.UpstreamModelName, protocol) {
		return nil, errors.New("unbounded or altered capability probe")
	}
	// Filler consists of known single-token words. Count each additional
	// wire byte as a token, then allow another 25% for tokenizer differences.
	// Never run the shared tokenizer over a large synthetic payload.
	reserve := target + extra
	// The original request is no longer needed for dispatch.
	c.Request.Body = http.NoBody
	info.Request = nil
	return &capabilitySample{
		InputTokens:    target,
		ReservedTokens: reserve + (reserve+3)/4 + capabilityOutputLimit,
		KeyFingerprint: service.CapabilityKeyFingerprint(key),
		Run: sync.OnceValue(func() capabilitySampleResult {
			failed := capabilitySampleResult{Status: "error"}
			timeout, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			if timeout.Err() != nil {
				return failed
			}
			c.Request = c.Request.WithContext(timeout)
			response, err := prepared.Adaptor.DoRequest(c, info, bytes.NewReader(prepared.Body))
			resp, ok := response.(*http.Response)
			if !ok || resp == nil || resp.Body == nil {
				return failed
			}
			defer resp.Body.Close()
			const maxResponse = 128 << 10
			contentType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
			if err != nil || resp.ContentLength > maxResponse || strings.EqualFold(strings.TrimSpace(contentType), "text/event-stream") {
				cancel()
				return failed
			}
			data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
			if err != nil || len(data) > maxResponse || timeout.Err() != nil {
				cancel()
				return failed
			}
			if resp.StatusCode != http.StatusOK {
				if service.IsCapabilityOverflow(resp.StatusCode, string(data)) {
					return capabilitySampleResult{Status: "overflow"}
				}
				return failed
			}
			return markers.evaluate(protocol, data)
		}),
	}, nil
}
