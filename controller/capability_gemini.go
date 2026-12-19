package controller

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
)

const geminiDiscoveryBatch = 32

// The monitor owns this cursor. A busy installation can populate profiles
// over several refreshes, without enumerating the entire channel table at boot.
type geminiCapabilityDiscovery struct {
	afterID     int
	modelOffset int
}

type geminiChannelEvent struct {
	channelID int
	check     *capabilityHealthEvidence
}

// Channel configuration and health checks only send IDs and route metadata. The worker reads
// current configuration and rechecks permissions to spend before dispatch.
func notifyGeminiChannel(channelID int, check *capabilityHealthEvidence) {
	if q := capabilityRuntime.observer.Load(); q != nil && !q.stopped.Load() {
		select {
		case q.gemini <- geminiChannelEvent{channelID, check}:
		default:
		}
	}
}

func (d *geminiCapabilityDiscovery) scan(parent context.Context) {
	if capabilityOverloaded() {
		return
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	channels, err := model.ListGeminiCapabilityChannels(ctx, d.afterID, geminiDiscoveryBatch)
	if err != nil {
		common.SysError("could not list Gemini channels for capability monitoring")
		return
	}
	if _, err := d.register(ctx, channels); err != nil {
		common.SysError("could not register Gemini capability profiles")
	}
}

// Coalesce changes and an immediate first test of a newly added channel.
// One successful health check still offers at most one independent probe.
func (q *behaviorQueue) discoverGeminiChannels(parent context.Context) {
	if len(q.gemini) == 0 || capabilityOverloaded() {
		return
	}
	healthy := make(map[int]*capabilityHealthEvidence)
	var ids []int
	for range len(q.gemini) {
		event := <-q.gemini
		if _, seen := healthy[event.channelID]; !seen {
			ids = append(ids, event.channelID)
		}
		if event.check != nil || healthy[event.channelID] == nil {
			healthy[event.channelID] = event.check
		}
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	channels, err := model.CapabilityPolicyChannels(ctx, ids)
	if err != nil {
		return
	}
	var discovery geminiCapabilityDiscovery
	created, err := discovery.register(ctx, channels)
	if err != nil {
		return
	}
	if created {
		refreshCapabilityPolicies()
	}
	for id, passed := range healthy {
		if passed != nil {
			offerCapabilityHealthCheck(parent, id, passed)
		}
	}
}

func (d *geminiCapabilityDiscovery) register(ctx context.Context, channels []*model.Channel) (bool, error) {
	startID, offset := d.afterID+1, d.modelOffset
	*d = geminiCapabilityDiscovery{}
	if len(channels) == 0 {
		return false, nil
	}
	if len(channels) == geminiDiscoveryBatch {
		d.afterID = channels[len(channels)-1].Id
	}
	settings, err := model.GetCapabilitySettingsContext(ctx)
	if err != nil || !settings.Enabled || settings.GeminiDefaults != nil && !*settings.GeminiDefaults {
		return false, err
	}
	ids := make([]int, len(channels))
	for i, ch := range channels {
		ids[i] = ch.Id
	}
	rows, err := model.GeminiCapabilityRegistrations(ctx, ids)
	if err != nil {
		return false, err
	}
	known := make(map[string]bool, len(rows))
	managed := make(map[capabilityRoute]bool)
	automatic := make(map[capabilityRoute][]*model.ChannelCapability)
	for i := range rows {
		p := &rows[i]
		known[p.Identity] = true
		// Do not bypass a manual choice or key restriction by creating
		// a second, channel-wide probe for the same model.
		key := capabilityRoute{channel: p.ChannelID, model: p.Model}
		if !p.GeminiDefault {
			managed[key] = true
		} else if !p.DeletedAt.Valid {
			automatic[key] = append(automatic[key], p)
		}
	}

	// Bound inspected models as well as inserts. An image-only catalogue
	// must not repeatedly decode the channel mapping or hash all its keys.
	remaining, refreshed := 256, 0
	var batch []model.ChannelCapability
	for _, ch := range channels {
		if ch.Type != constant.ChannelTypeGemini || ch.Status != common.ChannelStatusEnabled || ch.Key == "" {
			continue
		}
		var mapping map[string]string
		if raw := ch.GetModelMapping(); raw != "" && common.UnmarshalJsonStr(raw, &mapping) != nil {
			continue
		}
		hashes := make(map[bool]string)
		names := ch.GetModels()
		if ch.TestModel != nil {
			if i := slices.Index(names, strings.TrimSpace(*ch.TestModel)); i > 0 {
				names[0], names[i] = names[i], names[0]
			}
		}
		for i, name := range names {
			if ch.Id == startID && i < offset {
				continue
			}
			if len(batch)+refreshed >= geminiDiscoveryBatch || remaining == 0 || ctx.Err() != nil {
				d.afterID, d.modelOffset = ch.Id-1, i
				return len(batch)+refreshed > 0, model.EnsureGeminiCapabilities(ctx, batch)
			}
			remaining--
			if name == "" || len(name) > 255 || strings.TrimSpace(name) != name {
				continue
			}
			key := capabilityRoute{channel: ch.Id, model: name}
			upstream, err := helper.ResolveMappedModel(mapping, name)
			if err != nil || !geminiCapabilityTextModel(upstream) {
				continue
			}
			responses := service.ShouldChatCompletionsUseResponsesGlobal(ch.Id, ch.Type, name)
			if _, found := hashes[responses]; !found {
				hashes[responses] = service.CapabilityRouteHash(ch, name)
			}
			hash := hashes[responses]
			if hash == "" {
				continue
			}
			// A rotated key or changed alias invalidates all four protocols.
			// Rebind only untouched defaults and fence work held by other nodes.
			for _, old := range automatic[key] {
				if old.RouteHash == hash {
					continue
				}
				err = model.UpdateCapabilityContext(ctx, old.ID, func(current *model.ChannelCapability) error {
					if !current.GeminiDefault || current.Locked || current.ConfigVersion != old.ConfigVersion ||
						current.RunningUntil > time.Now().Unix() {
						return model.ErrCapabilityChanged
					}
					current.ResetRoute(hash, upstream)
					current.ConfigVersion++
					return nil
				})
				if err != nil && !errors.Is(err, model.ErrCapabilityChanged) {
					return false, err
				}
				refreshed++
			}
			if managed[key] || len(automatic[key]) > 0 {
				continue
			}
			p := model.ChannelCapability{
				ChannelID: ch.Id, Model: name, UpstreamModel: upstream, RouteHash: hash, Protocol: "gemini",
				GeminiDefault: true, ConfigVersion: 1, State: "unknown", Strategy: "auto", BehaviorMode: "auto",
				AutoProbe: true, InitialProbeMode: "health_check", ProbeTarget: model.GeminiProbeTarget,
			}
			p.Identity = capabilityIdentity(&p)
			if !known[p.Identity] {
				known[p.Identity] = true
				batch = append(batch, p)
			}
		}
	}
	return len(batch)+refreshed > 0, model.EnsureGeminiCapabilities(ctx, batch)
}

// Conversions have distinct output formats and therefore distinct histories.
// Only an already bound native text model may supply a new passive profile.
// On the relay path we never build identities from arbitrary client model names.
func (s *capabilityPolicies) geminiConversion(route capabilityRoute) *model.ChannelCapability {
	if route.protocol == "" || route.protocol == "gemini" || s.settings.GeminiDefaults != nil && !*s.settings.GeminiDefaults {
		return nil
	}
	if cached, ok := s.geminiPassive.Load(route); ok {
		return cached.(*model.ChannelCapability)
	}
	native := s.profiles[capabilityRoute{channel: route.channel, model: route.model, protocol: "gemini"}]
	if native == nil || !native.GeminiDefault {
		return nil
	}
	return &model.ChannelCapability{
		ChannelID: native.ChannelID, Model: native.Model, Protocol: route.protocol, UpstreamModel: native.UpstreamModel,
		RouteHash: native.RouteHash, ConfigVersion: 1, State: "unknown", Strategy: "auto", BehaviorMode: "auto",
		GeminiDefault: true, GeminiChannel: true, InitialProbeMode: "health_check", ProbeTarget: native.ProbeTarget,
	}
}

// Resolve the first sample on the monitoring worker so that even a client's
// first converted reply can be counted without delaying its delivery.
func (s *capabilityPolicies) registerGeminiObservations(ctx context.Context, pending []service.CapabilityObservation, batches map[int][]service.CapabilityObservation) {
	candidates := make(map[capabilityRoute]model.ChannelCapability)
	var ids []int
	var profiles []model.ChannelCapability
	for _, obs := range pending {
		p := *obs.PendingGemini
		route := capabilityRoute{channel: p.ChannelID, model: p.Model, protocol: p.Protocol}
		if _, seen := candidates[route]; seen {
			continue
		}
		native := s.profiles[capabilityRoute{channel: p.ChannelID, model: p.Model, protocol: "gemini"}]
		if native == nil || !native.GeminiDefault || native.RouteHash != p.RouteHash {
			continue
		}
		p.Identity = capabilityIdentity(&p)
		candidates[route] = p
		ids = append(ids, p.ChannelID)
		profiles = append(profiles, p)
		if len(profiles) == geminiDiscoveryBatch {
			break
		}
	}
	if len(profiles) == 0 || model.EnsureGeminiCapabilities(ctx, profiles) != nil {
		return
	}
	rows, err := model.GeminiCapabilityRegistrations(ctx, ids)
	if err != nil {
		return
	}
	for _, row := range rows {
		route := capabilityRoute{channel: row.ChannelID, model: row.Model, protocol: row.Protocol}
		p, ok := candidates[route]
		if ok && p.Identity == row.Identity && row.GeminiDefault && !row.DeletedAt.Valid &&
			row.ConfigVersion == p.ConfigVersion && row.RouteHash == p.RouteHash {
			p.ID = row.ID
			candidates[route] = p
		}
	}
	for route, p := range candidates {
		// Negative entries suppress deleted profiles until the next policy refresh.
		var resolved *model.ChannelCapability
		if p.ID > 0 {
			resolved = &p
		}
		s.geminiPassive.Store(route, resolved)
	}
	for _, obs := range pending {
		p := obs.PendingGemini
		registered := candidates[capabilityRoute{channel: p.ChannelID, model: p.Model, protocol: p.Protocol}]
		if registered.ID != 0 && registered.RouteHash == p.RouteHash && obs.Version == registered.ConfigVersion {
			obs.ProfileID, obs.PendingGemini = registered.ID, nil
			batches[registered.ID] = append(batches[registered.ID], obs)
		}
	}
}

// Ingress behavior, quality and probe history remain separate. Only share the
// bound in the read snapshot after this ingress has itself reached the same
// wire, using the same mapped model, route and credential. Never persist a
// synthesized pass, spend or protocol event in another profile.
func shareGeminiProbeEvidence(profiles []model.ChannelCapability, now time.Time) {
	native := make(map[capabilityRoute]*model.ChannelCapability)
	for i := range profiles {
		p := &profiles[i]
		if p.GeminiDefault && p.GeminiChannel && p.Protocol == "gemini" && p.State != "stale" && p.ProbeProtocol != "" && p.ReliableTokens > 0 {
			native[capabilityRoute{channel: p.ChannelID, model: p.Model}] = p
		}
	}
	for i := range profiles {
		p := &profiles[i]
		if !p.GeminiDefault || !p.GeminiChannel || p.Protocol == "gemini" || p.State == "stale" || p.Locked || p.ProbeProtocol != "" {
			continue
		}
		source := native[capabilityRoute{channel: p.ChannelID, model: p.Model}]
		if source == nil || source.RouteHash != p.RouteHash || source.UpstreamModel != p.UpstreamModel {
			continue
		}
		for _, event := range service.CapabilityProtocolCandidates(*p, nil, now) {
			if event.KeyFingerprint != source.ProbeKey {
				continue
			}
			if !event.Unsupported && event.UpstreamProtocol == source.ProbeProtocol && event.Ingress == p.Protocol && event.Source == "relay" {
				p.ProbeKey, p.ProbeProtocol = source.ProbeKey, source.ProbeProtocol
				p.ProbeBoundary, p.ProbeMisses, p.ReliableTokens = source.ProbeBoundary, source.ProbeMisses, source.ReliableTokens
			}
			break
		}
	}
}

func (s *capabilityPolicies) observeGeminiDemand(p *model.ChannelCapability, wire, credential string, demand int, at int64) {
	native := s.profiles[capabilityRoute{channel: p.ChannelID, model: p.Model, protocol: "gemini"}]
	if native == nil || !native.GeminiDefault || native.Locked || native.RouteHash != p.RouteHash || native.UpstreamModel != p.UpstreamModel ||
		native.ProbeProtocol != "" && native.ProbeProtocol != wire || native.ProbeProtocol == "" && wire != "gemini" ||
		native.ProbeKey != "" && native.ProbeKey != credential {
		return
	}
	if demand <= native.DemandTokens || native.DemandTokens >= native.ProbeTarget {
		return
	}
	queueCapabilityObservation(service.CapabilityObservation{ProfileID: native.ID, Version: native.ConfigVersion, At: at, DemandOnly: true, Estimated: demand})
}
