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
		if limit := service.CapabilityInputLimit(info.Request, *p); limit <= 0 || limit < info.GetEstimatePromptTokens() {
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
		if p == nil || service.CapabilityRouteHash(ch, route.model) != p.RouteHash {
			continue
		}
		if ch.Type == constant.ChannelTypeAdvancedCustom {
			cfg := ch.GetOtherSettings().AdvancedCustom
			if cfg == nil || !cfg.SupportsPathForModel(common.NormalizeRelayPath(c.Request.URL.Path), route.model) {
				continue
			}
		}
		// Do not silently clip a conversation on its alternate route.
		test := *p
		test.Strategy = "reject"
		test.ReinforceAt = 0
		if _, decision := service.ProtectCapabilityRequest(info.Request, test, info.GetEstimatePromptTokens(), ch.GetSetting()); decision == "" {
			return ch
		}
	}
	return nil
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
	req, action := applyCapabilityPolicy(c, info, *p)
	if action == "reject" || action == "reroute" || action == "trim" {
		queueCapabilityObservation(service.CapabilityObservation{ProfileID: p.ID, Version: p.ConfigVersion, At: time.Now().Unix(), Demand: true})
	}
	if action == "reroute" {
		if alt := s.alternative(c, info, route); alt != nil {
			if err := middleware.SetupContextForSelectedChannel(c, alt, info.OriginModelName); err == nil {
				route.channel = alt.Id
				ch = alt
				p = s.match(c, route)
				// A selected key may have a stricter window than the channel-wide policy.
				if p != nil && (p.ContextLimit > 0 || p.VerifiedTokens > 0) {
					alternate := *p
					alternate.Strategy = "reject"
					req, action = applyCapabilityPolicy(c, info, alternate)
				}
			}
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
			return ch, p, nil
		}
		info.SetEstimatePromptTokens(max(updated, info.GetEstimatePromptTokens()))
	}
	info.CapabilityInput = new(int)
	return ch, p, nil
}

func observeCapabilityAttempt(c *gin.Context, info *relaycommon.RelayInfo, p *model.ChannelCapability, apiErr *types.NewAPIError, capture *capabilityResponse, protocol *service.CapabilityProtocolEvent) {
	if p == nil || info.CapabilityInput == nil || c.Request.Context().Err() != nil || info.IsPureDownstreamCancellation() {
		return
	}
	obs := service.CapabilityObservation{Protocol: protocol, ProfileID: p.ID, Version: p.ConfigVersion, At: time.Now().Unix(), UserID: info.UserId, Estimated: info.GetEstimatePromptTokens()}
	if p.ID == 0 && p.GeminiDefault {
		obs.PendingGemini = p
	}
	if apiErr != nil {
		if !service.IsCapabilityOverflow(apiErr.StatusCode, string(apiErr.GetErrorCode())) && !service.IsCapabilityOverflow(apiErr.StatusCode, apiErr.Error()) {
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
