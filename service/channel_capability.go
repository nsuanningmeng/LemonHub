package service

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// A key index can change when an administrator reorders a multi-key channel.
// Never include the actual key (or an unkeyed digest of it) in observations.
func CapabilityKeyFingerprint(key string) string {
	// Use the credential to sign a domain-separated, fixed challenge.
	// Process-local session keys can rotate on a restart or differ across nodes.
	return common.GenerateHMACWithKey([]byte(key), "LemonHub/channel-capability/v1")[:24]
}

// CapabilityRouteHash invalidates learning when the provider, transformations
// or model mapping change. Transient health, weights and quotas are irrelevant.
func CapabilityRouteHash(ch *model.Channel, name string) string {
	// GetBaseURL resolves an empty URL through the provider index. A stale
	// or unrecognized provider must never take down the background refresh.
	if ch.Type < 0 || ch.Type >= len(constant.ChannelBaseURLs) {
		return ""
	}
	var keys []string
	if ch.ChannelInfo.IsMultiKey {
		for _, key := range ch.GetKeys() {
			keys = append(keys, CapabilityKeyFingerprint(key))
		}
		slices.Sort(keys)
	} else {
		keys = []string{CapabilityKeyFingerprint(ch.Key)}
	}
	data, _ := common.Marshal([]any{ch.Type, ch.CreatedTime, ch.GetBaseURL(), ch.GetModelMapping(), ch.Other, ch.Setting,
		ch.OtherSettings, ch.ParamOverride, ch.HeaderOverride, ch.OpenAIOrganization, keys,
		model_setting.GetGlobalSettings().PassThroughRequestEnabled, ShouldChatCompletionsUseResponsesGlobal(ch.Id, ch.Type, name)})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

// IsCapabilityRelayOverflow keeps the provider's structured fields together.
// RelayErrorHandler can expose only the message in apiErr.Error(), losing
// the distinction between an input window, an output limit and a rate quota.
func IsCapabilityRelayOverflow(apiErr *types.NewAPIError) bool {
	if apiErr == nil {
		return false
	}
	code := string(apiErr.GetErrorCode())
	switch detail := apiErr.RelayError.(type) {
	case types.OpenAIError:
		providerCode, _ := detail.Code.(string)
		return capabilityInputOverflow(apiErr.StatusCode, detail.Message, detail.Param, detail.Type, code, providerCode)
	case types.ClaudeError:
		return capabilityInputOverflow(apiErr.StatusCode, detail.Message, "", detail.Type, code)
	default:
		return capabilityInputOverflow(apiErr.StatusCode, apiErr.Error(), "", code)
	}
}

// IsCapabilityOverflow accepts raw provider errors or a single error message.
// Never treat reflected request data inside an error as evidence of overflow.
func IsCapabilityOverflow(status int, message string) bool {
	if len(message) > 8192 {
		return false
	}
	message = strings.TrimSpace(message)
	if strings.HasPrefix(message, "{") {
		if !withinCapabilityJSONBudget(message) || !gjson.Valid(message) {
			return false
		}
		detail := gjson.Parse(message)
		if nested := detail.Get("error"); nested.Exists() {
			detail = nested
		}
		if detail.IsObject() {
			return capabilityInputOverflow(status, detail.Get("message").Str, detail.Get("param").Str,
				detail.Get("code").Str, detail.Get("type").Str, detail.Get("status").Str)
		}
		message = detail.Str
	}
	return capabilityInputOverflow(status, message, "")
}

func capabilityInputOverflow(status int, message, param string, codes ...string) bool {
	if (status != 400 && status != 413 && status != 422) || len(message) > 8192 || len(param) > 128 {
		return false
	}
	switch strings.ToLower(param) {
	case "max_tokens", "max_output_tokens", "max_completion_tokens", "maxoutputtokens":
		return false
	}
	var explicit bool
	for _, code := range codes {
		if len(code) > 128 {
			return false
		}
		switch strings.ToLower(code) {
		case "rate_limit_error", "rate_limit_exceeded", "too_many_requests", "resource_exhausted", "insufficient_quota",
			"authentication_error", "permission_denied", "permission_error", "invalid_api_key", "unauthorized",
			"model_not_found", "model_unavailable", "unsupported_endpoint", "unsupported_protocol":
			return false
		case "context_length_exceeded":
			explicit = true
		}
	}
	message = strings.ToLower(message)
	for _, limit := range []string{"per minute", "rate limit", "rate_limit", "tokens per day", "quota"} {
		if strings.Contains(message, limit) {
			return false
		}
	}
	for _, field := range []string{"max_tokens", "max_output_tokens", "max_completion_tokens", "maxoutputtokens"} {
		if strings.Contains(message, field+" is too large") || strings.Contains(message, field+" must be") ||
			strings.Contains(message, field+" cannot exceed") || strings.Contains(message, field+" exceeds") {
			return false
		}
	}
	if explicit {
		return true
	}
	for _, match := range []string{"context_length_exceeded", "maximum context length", "exceeds the context window", "exceeds the maximum context", "prompt is too long", "input token count exceeds", "input tokens exceed", "input is too long", "too many input tokens", "输入长度超过", "超出上下文长度"} {
		if strings.Contains(message, match) {
			return true
		}
	}
	return false
}

// Record only comparable provider input counts, never the locally filled
// fallback used for settlement. This is scoped to the current relay attempt.
func captureCapabilityUsage(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
	if info.CapabilityInput == nil || *info.CapabilityInput < 0 || usage == nil || common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens) || (usage.BillingUsage != nil && (usage.BillingUsage.Estimated || usage.BillingUsage.ClaudePreOutputRefusal)) {
		return
	}
	if input := UsageInputTokensForStatistics(info, usage); input != nil && *input > 0 && *input <= 20000000 {
		*info.CapabilityInput = int(*input)
	}
}

// CapabilityObservation is a bounded metadata-only record; it is safe to
// queue after the Gin context and request body have been released.
type CapabilityObservation struct {
	ProfileID                          int
	PendingGemini                      *model.ChannelCapability
	Protocol                           *CapabilityProtocolEvent
	ProtocolOnly                       bool
	Version                            int64
	At                                 int64
	UserID                             int
	Estimated, Reported                int
	Overflow, Demand                   bool
	Failure                            string
	OutputOverrun                      bool
	ProtectionAction, ProtectionReason string
	DemandOnly                         bool
	Behavior                           *BehaviorSample
}

// ApplyCapabilityObservation updates evidence, never a verified limit. A user
// repeatedly replaying the same request cannot trigger a sequence of probes.
func ApplyCapabilityObservation(p *model.ChannelCapability, obs CapabilityObservation, threshold int) {
	if obs.Version != p.ConfigVersion {
		return
	}
	if obs.ProtectionAction != "" && obs.At >= p.ProtectionAt {
		p.ProtectionAt, p.ProtectionAction, p.ProtectionReason = obs.At, obs.ProtectionAction, obs.ProtectionReason
	}
	if obs.OutputOverrun {
		p.Quality.OutputOverrun++
	}
	if !p.Locked && obs.Estimated > 0 && obs.Estimated <= 20000000 {
		p.DemandTokens = max(p.DemandTokens, obs.Estimated)
	}
	if obs.DemandOnly {
		return
	}
	p.LastObservedAt = max(p.LastObservedAt, obs.At)
	// A broken stream is not evidence of input truncation. Do not count
	// missing usage as a zero input or a pass in the behavior baseline.
	switch obs.Failure {
	case "empty":
		p.Quality.Empty++
	case "reasoning_only":
		p.Quality.ReasoningOnly++
	case "abnormal_end":
		p.Quality.Interrupted++
	case "stream_error":
		p.Quality.StreamError++
	case "invalid_tool":
		p.Quality.InvalidTool++
	}
	if obs.Failure != "" {
		return
	}
	if obs.Demand {
		return
	}
	if !obs.Overflow && (obs.Reported <= 0 || obs.Estimated <= 0) {
		p.UnknownSamples++
		if !p.Locked && p.Samples == 0 && p.State == "unknown" {
			p.State = "insufficient"
		}
		return
	}
	p.Samples++
	p.ObservedTokens = max(p.ObservedTokens, obs.Reported)
	if p.Locked {
		return
	}
	// Wide tolerance for tokenizer differences. A high provider count may be
	// caused by extra system instructions, cache reads, or server-side history.
	anomalous := obs.Overflow || (obs.Estimated >= 4096 && int64(obs.Reported)*10 < int64(obs.Estimated)*7)
	if !anomalous {
		// A short successful turn says nothing about a suspected long-input limit.
		if p.Consecutive > 0 && obs.Estimated >= p.SuspectTokens {
			p.Consecutive = 0
			p.LastActor = ""
			if p.State == "suspect" || p.State == "pending" {
				p.State = "unstable"
			}
		}
		if p.FailedTokens > 0 && obs.Reported >= p.FailedTokens {
			p.State = "recovery"
		}
		return
	}
	p.Anomalies++
	if p.LastAnomalyAt+86400 < obs.At {
		p.Consecutive = 0
		p.LastActor = ""
	}
	actor := common.GenerateHMAC("capability/user/" + strconv.Itoa(obs.UserID))[:24]
	if actor == p.LastActor && obs.At-p.LastAnomalyAt < 1800 {
		return
	}
	p.Consecutive++
	p.LastActor = actor
	p.LastAnomalyAt = obs.At
	p.SuspectTokens = obs.Estimated
	// A stable, much smaller upstream count gives a useful point just
	// above the suspected cut, without resending the entire conversation.
	if !obs.Overflow && obs.Reported > 0 {
		p.SuspectTokens = min(obs.Estimated, obs.Reported+max(1024, obs.Reported/8))
	}
	p.State = "suspect"
	if p.Consecutive >= threshold {
		p.State = "pending"
	}
}
