package controller

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"gorm.io/gorm"
)

type capabilityRoute struct {
	channel              int
	model, protocol, key string
}
type capabilityHealthRoute struct {
	channel int
	model   string
	stream  bool
}
type capabilityPolicies struct {
	healthRoutes   map[capabilityHealthRoute]service.CapabilityProtocolEvent
	settings       model.CapabilitySettings
	profiles       map[capabilityRoute]*model.ChannelCapability
	protocolOwners map[capabilityRoute]*model.ChannelCapability
	keyed          map[int]bool
	alternatives   map[capabilityRoute][]*model.ChannelCapability
	health         map[int]*capabilityHealthTargets
	gemini         map[int]bool
	recall         sync.Map // profile ID -> active account-scoped guards, bounded by registered profiles
	geminiPassive  sync.Map // capabilityRoute -> newly registered protocol, or nil if suppressed
}

var capabilityRuntime struct {
	observer atomic.Pointer[behaviorQueue]
	probes   atomic.Pointer[capabilityProbeQueue]
	snapshot atomic.Pointer[capabilityPolicies]
	refresh  sync.Mutex
}

// Only retain one batch of channel credentials at a time. A channel may
// have many profiles and keys, so validate the route once per wire format.
func loadCapabilityProfiles(ctx context.Context, onlyEnabled bool) ([]model.ChannelCapability, model.CapabilitySettings, map[int]int64, error) {
	settings, err := model.GetCapabilitySettingsContext(ctx)
	if err != nil || onlyEnabled && !settings.Enabled {
		return nil, settings, nil, err
	}
	profiles, err := model.ListCapabilityPolicies(ctx)
	if err != nil || len(profiles) == 0 {
		return profiles, settings, nil, err
	}
	priority := make(map[int]int64)
	byChannel := make(map[int][]*model.ChannelCapability)
	var ids []int
	for i := range profiles {
		p := &profiles[i]
		if byChannel[p.ChannelID] == nil {
			ids = append(ids, p.ChannelID)
		}
		byChannel[p.ChannelID] = append(byChannel[p.ChannelID], p)
	}
	for chunk := range slices.Chunk(ids, 128) {
		channels, err := model.CapabilityPolicyChannels(ctx, chunk)
		if err != nil {
			return nil, settings, nil, err
		}
		for _, ch := range channels {
			if err := ctx.Err(); err != nil {
				return nil, settings, nil, err
			}
			priority[ch.Id] = ch.GetPriority()
			models := make(map[string]bool)
			for _, name := range ch.GetModels() {
				models[name] = true
			}
			var keys map[string]bool
			hashes := make(map[bool]string)
			for _, p := range byChannel[ch.Id] {
				p.ChannelName = ch.Name
				p.GeminiChannel = ch.Type == constant.ChannelTypeGemini
				responses := service.ShouldChatCompletionsUseResponsesGlobal(ch.Id, ch.Type, p.Model)
				hash, ok := hashes[responses]
				if !ok {
					hash = service.CapabilityRouteHash(ch, p.Model)
					hashes[responses] = hash
				}
				if p.KeyFingerprint != "" && keys == nil && ch.ChannelInfo.IsMultiKey {
					keys = make(map[string]bool)
					for _, key := range ch.GetKeys() {
						keys[service.CapabilityKeyFingerprint(key)] = true
					}
				}
				if !models[p.Model] || hash == "" || hash != p.RouteHash || p.KeyFingerprint != "" && !keys[p.KeyFingerprint] ||
					p.GeminiDefault && (!p.GeminiChannel || ch.Status != common.ChannelStatusEnabled) {
					p.State = "stale"
				}
			}
			delete(byChannel, ch.Id)
		}
	}
	for _, missing := range byChannel {
		for _, p := range missing {
			p.State = "stale"
		}
	}
	shareGeminiProbeEvidence(profiles, time.Now())
	return profiles, settings, priority, nil
}

// Never read settings or persist statistics synchronously on a normal relay.
func refreshCapabilityPolicies() {
	capabilityRuntime.refresh.Lock()
	defer capabilityRuntime.refresh.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	profiles, settings, priority, err := loadCapabilityProfiles(ctx, true)
	if err != nil {
		capabilityRuntime.snapshot.Store(nil)
		common.SysError("could not refresh channel capability settings")
		return
	}
	if !settings.Enabled || len(profiles) == 0 {
		capabilityRuntime.snapshot.Store(nil)
		return
	}
	previous := capabilityRuntime.snapshot.Load()
	snapshot := &capabilityPolicies{
		settings:       settings,
		profiles:       make(map[capabilityRoute]*model.ChannelCapability, len(profiles)),
		protocolOwners: make(map[capabilityRoute]*model.ChannelCapability),
		keyed:          make(map[int]bool),
		alternatives:   make(map[capabilityRoute][]*model.ChannelCapability),
		health:         make(map[int]*capabilityHealthTargets),
		healthRoutes:   make(map[capabilityHealthRoute]service.CapabilityProtocolEvent),
		gemini:         make(map[int]bool),
	}
	managed := make(map[capabilityRoute]bool)
	for i := range profiles {
		p := &profiles[i]
		if p.GeminiChannel && !p.GeminiDefault {
			managed[capabilityRoute{channel: p.ChannelID, model: p.Model}] = true
		}
	}
	refreshed := time.Now()
	now := refreshed.Unix()
	// A long response may keep its own profile past multiple refreshes.
	// Do not pin the complete backing array for the lifetime of each stream.
	for _, profile := range profiles {
		p := &profile
		if p.State == "stale" {
			continue
		}
		if p.GeminiChannel {
			snapshot.gemini[p.ChannelID] = true
		}
		// Keep only bounded, credential-free routing metadata. Multi-key
		// health checks select a key later and cannot safely use this hint.
		if p.ProtocolData != "" && p.KeyFingerprint == "" {
			for _, e := range service.RecordedHealthIngresses(*p, refreshed) {
				route := capabilityHealthRoute{p.ChannelID, p.Model, e.Stream}
				if e.At > snapshot.healthRoutes[route].At {
					snapshot.healthRoutes[route] = e
				}
			}
		}
		// Only the worker and the admin API decode protocol history.
		if guards := service.ActiveRecallGuards(p, refreshed); len(guards) > 0 {
			snapshot.recall.Store(p.ID, guards)
		}
		p.ProtocolData, p.RecallData = "", ""
		snapshot.profiles[capabilityRoute{p.ChannelID, p.Model, p.Protocol, p.KeyFingerprint}] = p
		snapshot.protocolOwners[capabilityRoute{channel: p.ChannelID, model: p.Model, key: p.KeyFingerprint}] = p
		if p.KeyFingerprint != "" {
			snapshot.keyed[p.ChannelID] = true
		} else if p.State != "unstable" && (p.ContextLimit > 0 || p.VerifiedTokens > 0 || p.ReliableTokens > 0) {
			key := capabilityRoute{model: p.Model, protocol: p.Protocol}
			snapshot.alternatives[key] = append(snapshot.alternatives[key], p)
		}
		if p.GeminiDefault && managed[capabilityRoute{channel: p.ChannelID, model: p.Model}] {
			continue
		}
		if settings.ProbesEnabled && (!settings.GeminiOnly || p.GeminiChannel) && min(settings.ChannelDailyTokens, settings.DailyTokens) > 0 && p.AutoProbe &&
			p.InitialProbeMode == "health_check" && p.NeedsHealthProbe(now) && !p.Locked && p.RunningUntil <= now &&
			now-p.LastProbeAt >= int64(settings.CooldownHours)*3600 {
			targets := snapshot.health[p.ChannelID]
			if targets == nil {
				targets = &capabilityHealthTargets{next: new(atomic.Uint64)}
				if previous != nil && previous.health[p.ChannelID] != nil {
					targets.next = previous.health[p.ChannelID].next
				}
				snapshot.health[p.ChannelID] = targets
			}
			targets.profiles = append(targets.profiles, p)
		}
	}
	for _, targets := range snapshot.health {
		// Honor manual probes first. Discovery inserts the configured test
		// model first, whereas the admin list is ordered newest first.
		slices.SortStableFunc(targets.profiles, func(a, b *model.ChannelCapability) int {
			if a.GeminiDefault && b.GeminiDefault {
				return cmp.Compare(a.ID, b.ID)
			}
			if a.GeminiDefault != b.GeminiDefault {
				if a.GeminiDefault {
					return 1
				}
				return -1
			}
			return 0
		})
	}
	for _, choices := range snapshot.alternatives {
		slices.SortStableFunc(choices, func(a, b *model.ChannelCapability) int {
			return cmp.Compare(priority[b.ChannelID], priority[a.ChannelID])
		})
	}
	capabilityRuntime.snapshot.Store(snapshot)
}

func StartChannelCapabilities() func() {
	ctx, cancel := context.WithCancel(context.Background())
	probes := newCapabilityProbeQueue(ctx)
	capabilityRuntime.probes.Store(probes)
	observer := newBehaviorQueue()
	capabilityRuntime.observer.Store(observer)
	var discovery geminiCapabilityDiscovery
	discovery.scan(ctx)
	refreshCapabilityPolicies()
	done := make(chan struct{})
	go func() {
		defer close(done)
		flush := time.NewTicker(2 * time.Second)
		refresh := time.NewTicker(30 * time.Second)
		defer flush.Stop()
		defer refresh.Stop()
		// Keep the single analyzer from occupying an entire core indefinitely.
		// Account wall time between samples, allowing short bursts. Pausing
		// only the consumer leaves flush, refresh and cancellation responsive.
		var analysis <-chan behaviorWork = observer.analysis
		var resume <-chan time.Time
		var busy time.Duration
		window := time.Now()
		for {
			select {
			case <-ctx.Done():
				for range len(observer.analysis) {
					job := <-observer.analysis
					job.analyze()
				}
				flushCapabilityObservations()
				return
			case <-resume:
				analysis, resume = observer.analysis, nil
			case job := <-analysis:
				start := time.Now()
				if start.Sub(window) >= 100*time.Millisecond {
					busy, window = 0, start
				}
				job.analyze()
				busy += time.Since(start)
				if busy >= 25*time.Millisecond {
					if pause := 4*busy - time.Since(window); pause > 0 {
						analysis, resume = nil, time.After(min(pause, time.Second))
					}
				}
			case <-refresh.C:
				discovery.scan(ctx)
				refreshCapabilityPolicies()
			case <-flush.C:
				flushCapabilityObservations()
				observer.discoverGeminiChannels(ctx)
			}
		}
	}()
	return func() {
		observer.stop()
		capabilityRuntime.probes.CompareAndSwap(probes, nil)
		cancel()
		<-done
		capabilityRuntime.observer.CompareAndSwap(observer, nil)
		probes.close()
		capabilityRuntime.snapshot.Store(nil)
	}
}

func queueCapabilityObservation(obs service.CapabilityObservation) {
	// Monitoring is best effort. Never block a client on missing workers or storage.
	if observer := capabilityRuntime.observer.Load(); observer != nil {
		select {
		case observer.events <- obs:
		default:
		}
	}
}

func flushCapabilityObservations() {
	snapshot := capabilityRuntime.snapshot.Load()
	events := capabilityRuntime.observer.Load().events
	batches := make(map[int][]service.CapabilityObservation)
	var pending []service.CapabilityObservation
	drop := snapshot == nil || capabilityOverloaded()
	for range len(events) {
		event := <-events
		if drop {
			continue
		}
		if event.PendingGemini != nil {
			pending = append(pending, event)
		} else {
			batches[event.ProfileID] = append(batches[event.ProfileID], event)
		}
	}
	if len(batches) == 0 && len(pending) == 0 {
		return
	}
	// Bound the entire flush, including pool waits. Random map iteration
	// shares limited write slots across busy profiles on successive ticks.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if len(pending) != 0 {
		snapshot.registerGeminiObservations(ctx, pending, batches)
	}
	now := time.Now().Unix()
	remaining := 64
	for id, batch := range batches {
		if remaining == 0 || ctx.Err() != nil {
			break
		}
		remaining--
		var reason string
		var version int64
		var learned, recallChanged bool
		var guards []service.RecallGuard
		err := model.UpdateCapabilityContext(ctx, id, func(p *model.ChannelCapability) error {
			version = p.ConfigVersion
			p.GeminiChannel = snapshot.gemini[p.ChannelID]
			var demand, valid bool
			var protocols []service.CapabilityProtocolEvent
			var samples []service.BehaviorSample
			for _, obs := range batch {
				if obs.Version != p.ConfigVersion {
					continue
				}
				if obs.Protocol != nil {
					protocols = append(protocols, *obs.Protocol)
				}
				if obs.ProtocolOnly || obs.At < p.LastProbeAt {
					continue
				}
				valid = true
				demand = demand || obs.Demand
				service.ApplyCapabilityObservation(p, obs, snapshot.settings.AnomalyThreshold)
				if obs.Behavior != nil && p.BehaviorMode != "off" {
					samples = append(samples, *obs.Behavior)
				}
			}
			learned = len(protocols) > 0 && service.RecordCapabilityProtocols(p, protocols)
			if !valid {
				if learned {
					return nil
				}
				return model.ErrCapabilityChanged
			}
			if len(samples) > 0 {
				before := p.RecallData
				target := service.LearnCapabilityBehavior(p, samples, snapshot.settings.AnomalyThreshold, now)
				if p.RecallData != before || learned && p.RecallData != "" {
					guards = service.ActiveRecallGuards(p, time.Now())
					recallChanged = true
				}
				if target > 0 && target <= p.ProbeTarget && p.BehaviorRetest && !p.Locked &&
					snapshot.settings.ProbesEnabled && (!snapshot.settings.GeminiOnly || p.GeminiChannel) && min(snapshot.settings.DailyTokens, snapshot.settings.ChannelDailyTokens) > 0 {
					p.BehaviorTarget, p.BehaviorPendingAt = target, now
				}
				if p.BehaviorTarget != 0 {
					evidence := service.CapabilityBehaviorSummary(p)
					if !evidence.PendingMatch || evidence.SuspectTokens != p.BehaviorTarget || now-p.BehaviorPendingAt > 48*3600 {
						p.BehaviorTarget, p.BehaviorPendingAt = 0, 0
					}
				}
				if p.BehaviorTarget == 0 {
					p.BehaviorKey = ""
				}
			}
			reason = automaticProbeReason(*p, snapshot.settings, now, demand)
			return nil
		})
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) && !errors.Is(err, model.ErrCapabilityChanged) {
				common.SysError("could not save channel capability observations")
				return // Avoid a burst of failed writes when storage is unavailable.
			}
			continue
		}
		// Publish only after commit. Other instances pick up the same bounded
		// data on their normal policy refresh, without blocking relay workers.
		if recallChanged {
			if len(guards) > 0 {
				snapshot.recall.Store(id, guards)
			} else {
				snapshot.recall.Delete(id)
			}
		}
		if reason != "" {
			capabilityRuntime.probes.Load().submit(capabilityProbeJob{id: id, version: version, reason: reason, learned: learned})
		}
	}
}

func automaticProbeReason(p model.ChannelCapability, settings model.CapabilitySettings, now int64, demand bool) string {
	return p.AutomaticProbeReason(settings, now, demand)
}
