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
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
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

// Only explicit upstream input-size errors are evidence. Failures such as
// a cancelled stream, a rate limit or an invalid output cap aren't probes.
func IsCapabilityOverflow(status int, message string) bool {
	if status != 400 && status != 413 && status != 422 {
		return false
	}
	// Avoid copying very large upstream error bodies or interpreting quoted
	// user payloads near their tail as channel failures.
	message = strings.ToLower(message[:min(len(message), 8192)])
	if strings.Contains(message, "per minute") || strings.Contains(message, "rate limit") || strings.Contains(message, "tokens per day") {
		return false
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
	ProfileID           int
	PendingGemini       *model.ChannelCapability
	Protocol            *CapabilityProtocolEvent
	ProtocolOnly        bool
	Version             int64
	At                  int64
	UserID              int
	Estimated, Reported int
	Overflow, Demand    bool
	Behavior            *BehaviorSample
}

// ApplyCapabilityObservation updates evidence, never a verified limit. A user
// repeatedly replaying the same request cannot trigger a sequence of probes.
func ApplyCapabilityObservation(p *model.ChannelCapability, obs CapabilityObservation, threshold int) {
	if obs.Version != p.ConfigVersion {
		return
	}
	p.LastObservedAt = max(p.LastObservedAt, obs.At)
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
