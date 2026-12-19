package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func capabilityCredential(c *gin.Context) string {
	if common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) {
		if key := common.GetContextKeyString(c, constant.ContextKeyChannelKey); key != "" {
			return service.CapabilityKeyFingerprint(key)
		}
	}
	return ""
}

// A converted request can prove a wire protocol even if only a different
// ingress is registered. It must never supply that sibling's capacity samples.
func (s *capabilityPolicies) protocolOwner(channel int, name, ingress, key string) *model.ChannelCapability {
	if key != "" {
		if p := s.profiles[capabilityRoute{channel, name, ingress, key}]; p != nil {
			return p
		}
	}
	if p := s.profiles[capabilityRoute{channel, name, ingress, ""}]; p != nil {
		return p
	}
	if key != "" {
		if p := s.protocolOwners[capabilityRoute{channel: channel, model: name, key: key}]; p != nil {
			return p
		}
	}
	return s.protocolOwners[capabilityRoute{channel: channel, model: name}]
}

// Require success at both boundaries. A 200 from the provider alone can
// still contain an error or be followed by an incomplete stream.
func successfulCapabilityProtocol(c *gin.Context, info *relaycommon.RelayInfo, ingress, source string) (event *service.CapabilityProtocolEvent) {
	// A custom writer may not expose status after the response has been
	// handed off. Observing it must never interrupt a completed relay.
	defer func() {
		if recover() != nil {
			event = nil
		}
	}()
	if w, ok := c.Writer.(*capabilityResponse); ok && w.deliveryFailed {
		return nil
	}
	if ingress == "" || info.CapabilityProtocol == "" || c.Request.Context().Err() != nil ||
		c.Writer.Status() != http.StatusOK || c.Writer.Size() <= 0 || c.GetBool("relay_body_write_failed") || c.GetBool("relay_stream_write_failed") ||
		common.GetContextKeyBool(c, constant.ContextKeyResponseFailed) ||
		info.StreamStatus != nil && (!info.StreamStatus.IsNormalEnd() || info.StreamStatus.HasErrors()) {
		return nil
	}
	outcome := info.StreamOutcome()
	if outcome.DownstreamCancelled || outcome.UpstreamFailed {
		return nil
	}
	key := capabilityCredential(c)
	if common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) && key == "" {
		return nil
	}
	now := time.Now()
	elapsed := 0
	if info.RetryIndex == 0 && !info.StartTime.IsZero() {
		elapsed = int(min(300000, max(0, now.Sub(info.StartTime).Milliseconds())))
	}
	return &service.CapabilityProtocolEvent{Ingress: ingress, UpstreamProtocol: info.CapabilityProtocol,
		Source: source, Stream: info.IsStream, KeyFingerprint: key, At: now.UnixMilli(), DurationMS: elapsed}
}

func queueProtocolObservation(p *model.ChannelCapability, event *service.CapabilityProtocolEvent) {
	queueCapabilityObservation(service.CapabilityObservation{ProfileID: p.ID, Version: p.ConfigVersion,
		At: event.At / 1000, Protocol: event, ProtocolOnly: true})
}

type capabilityHealthEvidence struct {
	skipProbe        bool
	model, routeHash string
	event            service.CapabilityProtocolEvent
}

func offerSuccessfulChannelCheck(ctx context.Context, ch *model.Channel, result testResult) {
	if ctx.Err() != nil || result.toolCheckUsed || result.protocol == nil || result.perfModel == "" || len(result.perfModel) > 255 ||
		result.newAPIError != nil || result.localErr != nil || ch.Status != common.ChannelStatusEnabled {
		return
	}
	s := capabilityRuntime.snapshot.Load()
	if s == nil && ch.Type != constant.ChannelTypeGemini {
		return
	}
	check := &capabilityHealthEvidence{skipProbe: result.toolCheckAttempted, model: result.perfModel, routeHash: service.CapabilityRouteHash(ch, result.perfModel), event: *result.protocol}
	if ch.Type == constant.ChannelTypeGemini {
		var owner *model.ChannelCapability
		if s != nil {
			owner = s.protocolOwner(ch.Id, check.model, check.event.Ingress, check.event.KeyFingerprint)
		}
		if owner == nil || owner.RouteHash != check.routeHash {
			notifyGeminiChannel(ch.Id, check)
			return
		}
	}
	offerCapabilityHealthCheck(ctx, ch.Id, check)
}

type capabilityProbePlan struct {
	baseline        *capabilitySample
	ingress, source string
	diagnosticOnly  bool
}

// Only build a short, local sample when there is a usable candidate. The
// adapter must produce the wire that actually worked. No request is sent
// here, including when a different client format must be considered.
func selectCapabilityBaseline(ctx context.Context, ch *model.Channel, p model.ChannelCapability, job capabilityProbeJob, peers []model.ChannelCapability) (*capabilityProbePlan, error) {
	if check := job.check; check != nil {
		if check.model != p.Model || check.routeHash != p.RouteHash ||
			p.KeyFingerprint != "" && p.KeyFingerprint != check.event.KeyFingerprint {
			return nil, model.ErrCapabilityChanged
		}
		// A successful test may still be waiting for the next observation
		// flush. Compare it with newer evidence, including explicit refusals.
		p.KeyFingerprint = check.event.KeyFingerprint
		current := p
		current.ProtocolData = ""
		if !service.RecordCapabilityProtocol(&current, check.event) {
			return nil, errCapabilityUnsafe
		}
		peers = append(peers, current)
	}
	candidates := service.CapabilityProtocolCandidates(p, peers, time.Now())
	if len(candidates) == 0 {
		if job.reason != "manual" {
			return nil, errCapabilityNoProtocol
		}
		// Explicit administrator action is the only cold-start exception.
		baseline, err := prepareCapabilitySample(ctx, ch, p, 512)
		if err != nil {
			return nil, errCapabilityUnsafe
		}
		return &capabilityProbePlan{baseline: baseline, ingress: p.Protocol, source: "manual"}, nil
	}
	if ch.ChannelInfo.IsMultiKey && p.KeyFingerprint == "" {
		// Do not let a recently disabled credential hide viable evidence for
		// another credential. Never substitute a key for a pinned check.
		enabled := make(map[string]bool)
		for i, key := range ch.GetKeys() {
			status, set := ch.ChannelInfo.MultiKeyStatusList[i]
			if key != "" && (!set || status == common.ChannelStatusEnabled) {
				enabled[service.CapabilityKeyFingerprint(key)] = true
			}
		}
		for len(candidates) > 0 && !enabled[candidates[0].KeyFingerprint] {
			candidates = candidates[1:]
		}
		if len(candidates) == 0 {
			return nil, errCapabilityNoProtocol
		}
	}
	best := candidates[0]
	if best.Unsupported && job.reason != "manual" {
		return nil, errCapabilityNoProtocol
	}
	if best.Unsupported || ch.ChannelInfo.IsMultiKey != (best.KeyFingerprint != "") {
		return nil, errCapabilityUnsafe
	}
	p.KeyFingerprint = best.KeyFingerprint
	baseline, err := prepareCapabilitySample(ctx, ch, p, 512)
	// For protection and disputed samples, only the configured path is
	// relevant. A different successful wire may also exist for this key.
	diagnostic := (p.Strategy == "monitor" || p.Strategy == "auto") && p.ProbeMisses == 0 && (job.reason == "initial" || job.reason == "health_check" || job.reason == "manual")
	if err == nil {
		for _, e := range candidates {
			if !e.Unsupported && e.KeyFingerprint == p.KeyFingerprint && e.UpstreamProtocol == baseline.Protocol {
				baseline.TimeoutSeconds = max(baseline.TimeoutSeconds, capabilitySampleTimeout(e.DurationMS, 512, p))
				return &capabilityProbePlan{baseline: baseline, ingress: p.Protocol, source: e.Source}, nil
			}
		}
	}
	if !diagnostic || best.Ingress == p.Protocol || ctx.Err() != nil {
		return nil, errCapabilityUnsafe
	}
	if job.reason != "manual" {
		for _, peer := range peers {
			if peer.ID != p.ID && !(p.GeminiDefault && peer.GeminiDefault && !peer.AutoProbe) && peer.Protocol == best.Ingress && (peer.KeyFingerprint == "" || peer.KeyFingerprint == best.KeyFingerprint) {
				// The proven ingress has its own profile. A diagnostic replay
				// here cannot establish capacity for a different ingress.
				return nil, errCapabilityNoProtocol
			}
		}
	}
	p.Protocol = best.Ingress
	alternate, err := prepareCapabilitySample(ctx, ch, p, 512)
	if err != nil || alternate.Protocol != best.UpstreamProtocol {
		return nil, errCapabilityUnsafe
	}
	alternate.TimeoutSeconds = max(alternate.TimeoutSeconds, capabilitySampleTimeout(best.DurationMS, 512, p))
	return &capabilityProbePlan{baseline: alternate, ingress: p.Protocol, source: best.Source, diagnosticOnly: true}, nil
}
