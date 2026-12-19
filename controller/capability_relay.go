package controller

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

func capabilityProtocol(info *relaycommon.RelayInfo) string {
	switch info.Request.(type) {
	case *dto.GeneralOpenAIRequest:
		if info.RelayMode == relayconstant.RelayModeChatCompletions {
			return "chat"
		}
	case *dto.ClaudeRequest:
		return "claude"
	case *dto.OpenAIResponsesRequest:
		return "responses"
	case *dto.GeminiChatRequest:
		return "gemini"
	}
	return ""
}

func (s *capabilityPolicies) match(c *gin.Context, route capabilityRoute) *model.ChannelCapability {
	if s.keyed[route.channel] && common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) {
		route.key = service.CapabilityKeyFingerprint(common.GetContextKeyString(c, constant.ContextKeyChannelKey))
		if p := s.profiles[route]; p != nil {
			return p
		}
		route.key = ""
	}
	return s.profiles[route]
}

func applyCapabilityPolicy(c *gin.Context, info *relaycommon.RelayInfo, p model.ChannelCapability) (dto.Request, string) {
	settings, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	settings.PassThroughBodyEnabled = settings.PassThroughBodyEnabled || model_setting.GetGlobalSettings().PassThroughRequestEnabled
	if p.Strategy == "trim" {
		ua := strings.ToLower(c.Request.UserAgent())
		if c.GetInt("channel_type") == constant.ChannelTypeCodex || strings.Contains(ua, "codex") || strings.Contains(ua, "claude-code") || strings.Contains(ua, "claude-cli") || strings.Contains(ua, "cursor") {
			p.Strategy = "reject"
		}
	}
	return service.ProtectCapabilityRequest(info.Request, p, info.GetEstimatePromptTokens(), settings)
}

// An alternate has to fit before it is selected. For automatic destinations
// require a positive full-recall sample rather than an old high-water mark.
// A key-specific result cannot promise room on a randomly selected sibling.
func capabilityDestination(p model.ChannelCapability) model.ChannelCapability {
	if p.ContextLimit == 0 && p.ProbeKey != "" && p.KeyFingerprint != p.ProbeKey {
		p.VerifiedTokens = 0
	} else if p.ContextLimit == 0 && (p.Strategy == "auto" || p.ProbeBoundary > 0) {
		p.VerifiedTokens = p.ReliableTokens
		if p.ProbeBoundary > 0 && p.ReliableTokens >= p.ProbeBoundary {
			p.VerifiedTokens = 0
		}
	}
	p.Strategy = "reject"
	return p
}

// A capacity reroute happens before the first byte is sent. Consider only
// authorized, enabled channels in the same billing group with a known window.
// Never take a pinned or a server-side conversation to a different backend.
func (s *capabilityPolicies) alternative(c *gin.Context, info *relaycommon.RelayInfo, route capabilityRoute) *model.Channel {
	if _, pinned := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId); pinned || service.ShouldSkipRetryAfterChannelAffinityFailure(c) || c.Writer.Written() {
		return nil
	}
	if service.CapabilityHasExternalContext(info.Request) {
		return nil
	}
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	candidates := s.alternatives[capabilityRoute{model: route.model, protocol: route.protocol}]
	if len(candidates) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 200*time.Millisecond)
	defer cancel()
	used := c.GetStringSlice("use_channel")
	ids := make([]int, 0, min(len(candidates), 128))
	for _, p := range candidates {
		if len(ids) >= 128 || ctx.Err() != nil {
			break
		}
		if p.ChannelID == route.channel || slices.Contains(used, strconv.Itoa(p.ChannelID)) {
			continue
		}
		if limit := service.CapabilityInputLimit(info.Request, capabilityDestination(*p)); limit <= 0 || limit < info.GetEstimatePromptTokens() {
			continue
		}
		ids = append(ids, p.ChannelID)
	}
	if len(ids) == 0 {
		return nil
	}
	channels, err := model.CapabilityAlternativeChannels(ctx, group, route.model, ids)
	if err != nil {
		return nil
	}
	for _, ch := range channels {
		if ctx.Err() != nil {
			return nil
		}
		p := s.profiles[capabilityRoute{channel: ch.Id, model: route.model, protocol: route.protocol}]
		if p == nil || service.CapabilityRouteHash(ch, route.model) != p.RouteHash || s.recallAction(p, info, "") != "" {
			continue
		}
		if ch.Type == constant.ChannelTypeAdvancedCustom {
			cfg := ch.GetOtherSettings().AdvancedCustom
			if cfg == nil || !cfg.SupportsPathForModel(common.NormalizeRelayPath(c.Request.URL.Path), route.model) {
				continue
			}
		}
		// Do not silently clip a conversation on its alternate route.
		test := capabilityDestination(*p)
		test.ReinforceAt = 0
		if _, decision := service.ProtectCapabilityRequest(info.Request, test, info.GetEstimatePromptTokens(), ch.GetSetting()); decision == "" {
			return ch
		}
	}
	return nil
}

// Passive losses are scoped to the caller. They never supply a safe
// trimming threshold. Check this on the original and any candidate route.
func (s *capabilityPolicies) recallAction(p *model.ChannelCapability, info *relaycommon.RelayInfo, key string) string {
	raw, ok := s.recall.Load(p.ID)
	if !ok {
		return ""
	}
	return service.RecallGuardAction(raw.([]service.RecallGuard), info, key, p.UpstreamModel)
}

func checkCapabilityAttempt(c *gin.Context, info *relaycommon.RelayInfo, ch *model.Channel) (*model.Channel, *model.ChannelCapability, *types.NewAPIError) {
	s := capabilityRuntime.snapshot.Load()
	if s == nil || info.IsChannelTest {
		return ch, nil, nil
	}
	route := capabilityRoute{channel: ch.Id, model: info.OriginModelName, protocol: capabilityProtocol(info)}
	p := s.match(c, route)
	if p == nil && ch.Type == constant.ChannelTypeGemini {
		p = s.geminiConversion(route)
	}
	if p != nil && p.GeminiDefault && ch.Type != constant.ChannelTypeGemini {
		return ch, nil, nil
	}
	if p == nil {
		return ch, nil, nil
	}
	origin := p
	credential := capabilityCredential(c)
	policy, reason := service.ResolveCapabilityProtection(*p, info.Request, credential, info.IsStream)
	if p.Strategy == "auto" && policy.Reminder != "" && p.Reminder == "" {
		// Parameter overrides can replace the original instructions after this
		// point. Never privilege a client constraint over administrator policy.
		settings, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
		if settings.SystemPrompt != "" || len(common.GetContextKeyStringMap(c, constant.ContextKeyChannelParamOverride)) != 0 {
			policy.ReinforceAt, policy.Reminder = 0, ""
		}
	}
	req, action := applyCapabilityPolicy(c, info, policy)
	if decision := s.recallAction(origin, info, credential); decision != "" && action != "reject" {
		req, action, reason = info.Request, decision, "prefix_loss"
	}
	applied := action
	if action == "reroute" {
		if alt := s.alternative(c, info, route); alt != nil {
			// Setup can change channel metadata before key selection fails. Never
			// fall back to a trim on the original channel after attempting a switch.
			if err := middleware.SetupContextForSelectedChannel(c, alt, info.OriginModelName); err == nil {
				route.channel, ch = alt.Id, alt
				p = s.match(c, route)
				if p != nil {
					alternate := capabilityDestination(*p)
					if (alternate.ContextLimit > 0 || alternate.VerifiedTokens > 0) && s.recallAction(p, info, capabilityCredential(c)) == "" {
						req, action = applyCapabilityPolicy(c, info, alternate)
					}
				}
			}
		} else if origin.Strategy == "auto" && reason != "prefix_loss" && !service.CapabilityHasExternalContext(info.Request) {
			policy.Strategy = "trim"
			req, action = applyCapabilityPolicy(c, info, policy)
			applied = action
		}
	}
	if action == "reroute" || action == "reject" {
		applied = "reject"
	}
	if applied != "" {
		obs := service.CapabilityObservation{ProfileID: origin.ID, Version: origin.ConfigVersion, At: time.Now().Unix(), Demand: applied != "reinforce", DemandOnly: applied == "reinforce",
			ProtectionAction: applied, ProtectionReason: reason, Estimated: info.GetEstimatePromptTokens()}
		if origin.ID == 0 && origin.GeminiDefault {
			obs.PendingGemini = origin
		}
		queueCapabilityObservation(obs)
		if origin.GeminiDefault && origin.Protocol != "gemini" && origin.ProbeProtocol != "" && obs.Demand {
			s.observeGeminiDemand(origin, origin.ProbeProtocol, origin.ProbeKey, max(obs.Estimated, origin.ProbeBoundary), obs.At)
		}
	}
	if action == "reject" || action == "reroute" {
		return ch, nil, types.NewErrorWithStatusCode(errors.New("request exceeds the configured context window"), types.ErrorCode("context_length_exceeded"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if action != "" {
		info.Request = req
		settings, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
		updated := service.EstimateCapabilityInput(req, p.UpstreamModel, settings)
		if action == "trim" {
			info.SetEstimatePromptTokens(updated)
			// This shortened input cannot verify the original requested size.
			// Keep observing delivery failures without learning a new window.
			info.CapabilityInput = nil
			return ch, p, nil
		}
		info.SetEstimatePromptTokens(max(updated, info.GetEstimatePromptTokens()))
	}
	info.CapabilityInput = new(int)
	return ch, p, nil
}

func observeCapabilityAttempt(c *gin.Context, info *relaycommon.RelayInfo, p *model.ChannelCapability, apiErr *types.NewAPIError, capture *capabilityResponse, protocol *service.CapabilityProtocolEvent) {
	outcome := info.StreamOutcome()
	if p == nil || outcome.ResponseFailure == "" && (c.Request.Context().Err() != nil || info.IsPureDownstreamCancellation()) {
		return
	}
	obs := service.CapabilityObservation{Protocol: protocol, ProfileID: p.ID, Version: p.ConfigVersion, At: time.Now().Unix(), UserID: info.UserId, Estimated: info.GetEstimatePromptTokens()}
	if p.ID == 0 && p.GeminiDefault {
		obs.PendingGemini = p
	}
	obs.Failure, obs.OutputOverrun = outcome.ResponseFailure, outcome.OutputOverrun
	// Before any delivery, a transient error frame may still be retried.
	// Count the failed attempt without changing the retry decision.
	if obs.Failure == "" && apiErr != nil && info.StreamStatus != nil && !c.GetBool("relay_stream_write_failed") && !service.IsCapabilityRelayOverflow(apiErr) {
		obs.Failure = "stream_error"
	}
	if info.CapabilityInput == nil {
		// A trim or a synthetic tool prompt invalidates token comparisons
		// and instruction samples, but cannot hide a failed delivery.
		if obs.Failure != "" || obs.OutputOverrun {
			obs.Estimated, obs.DemandOnly = 0, obs.Failure == ""
			queueCapabilityObservation(obs)
		} else if protocol != nil && p.ID != 0 {
			queueProtocolObservation(p, protocol)
		}
		return
	}
	if p.GeminiDefault && p.Protocol != "gemini" && *info.CapabilityInput >= 0 {
		// A failed delivery can still show demand on a previously proven
		// conversion. Never create protocol evidence from a failed reply.
		demand := max(obs.Estimated, *info.CapabilityInput)
		if demand >= 8192 {
			wire, credential := "", ""
			if protocol != nil {
				wire, credential = protocol.UpstreamProtocol, protocol.KeyFingerprint
			} else if obs.Failure != "" && p.ProbeKey == capabilityCredential(c) {
				wire, credential = p.ProbeProtocol, p.ProbeKey
			}
			if wire != "" {
				if snapshot := capabilityRuntime.snapshot.Load(); snapshot != nil {
					snapshot.observeGeminiDemand(p, wire, credential, demand, obs.At)
				}
			}
		}
	}
	if obs.Failure != "" {
		obs.Protocol = nil
		queueCapabilityObservation(obs)
		return
	}
	if apiErr != nil {
		if !service.IsCapabilityRelayOverflow(apiErr) {
			return
		}
		obs.Overflow = true
	} else {
		if info.StreamStatus != nil && (!info.StreamStatus.IsNormalEnd() || info.StreamStatus.HasErrors()) {
			return
		}
		obs.Reported = *info.CapabilityInput
		if p.BehaviorMode != "off" {
			// When the local analyzer is saturated, retain ordinary token
			// observations without waiting for it or marking a rule failure.
			if capture != nil && capture.submit(c, info, obs) {
				return
			}
			obs.Behavior = &service.BehaviorSample{Skipped: true, At: obs.At}
		}
	}
	queueCapabilityObservation(obs)
}
