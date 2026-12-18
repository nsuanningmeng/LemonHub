package controller

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
)

// Administrator-initiated probes use the selected input size. A retest only
// samples the disputed region, never sweeping every power of two.
func capabilityProbeTarget(p model.ChannelCapability, reason string) int {
	target := p.ProbeTarget
	switch reason {
	case "behavior":
		target = p.BehaviorTarget
	case "anomaly":
		if p.FailedTokens > 1024 && (p.VerifiedTokens == 0 || p.VerifiedTokens >= p.FailedTokens) {
			// Find a usable lower point following a confirmed failure.
			target = min(target, max(1024, p.FailedTokens*3/4))
		} else if p.SuspectTokens > 0 {
			target = min(target, max(1024, p.SuspectTokens))
		}
	case "recovery":
		if p.FailedTokens > 0 {
			target = min(target, p.FailedTokens)
		}
	}
	return target
}

func capabilityOverloaded() bool {
	return common.CheckSystemOverload(common.GetSystemStatus(), common.GetPerformanceMonitorConfig(), time.Now()) != nil
}

// Manual runs return after reservation. Automatic runs are already on a
// dedicated worker, so no user request or health check waits for preflight.
func (q *capabilityProbeQueue) schedule(job capabilityProbeJob) (result model.CapabilityProbe, err error) {
	if q == nil || q.ctx.Err() != nil || capabilityOverloaded() {
		return result, errCapabilityBusy
	}
	id, reason := job.id, job.reason
	if reason == "manual" {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return result, errCapabilityBusy
		}
		select {
		case q.slot <- struct{}{}:
			q.wg.Add(1)
			q.mu.Unlock()
		default:
			q.mu.Unlock()
			return result, errCapabilityBusy
		}
	} else {
		select {
		case q.slot <- struct{}{}:
		case <-q.ctx.Done():
			return result, errCapabilityBusy
		}
	}
	ctx, cancel := context.WithTimeout(q.ctx, 210*time.Second)
	started := false
	defer func() {
		if !started {
			cancel()
			<-q.slot
			if reason == "manual" {
				q.wg.Done()
			}
		}
		if recover() != nil {
			err = errCapabilityUnsafe
		}
	}()
	if job.expires != 0 && time.Now().Unix() >= job.expires {
		return result, errCapabilityBusy
	}
	preflight, finishPreflight := context.WithTimeout(ctx, 10*time.Second)
	defer finishPreflight()
	settings, err := model.GetCapabilitySettingsContext(preflight)
	if err != nil {
		return result, err
	}
	if !settings.Enabled || !settings.ProbesEnabled {
		return result, model.ErrCapabilityDisabled
	}
	p, err := model.GetCapabilityContext(preflight, id)
	if err != nil {
		return result, err
	}
	if p.Locked {
		return result, model.ErrCapabilityLocked
	}
	now := time.Now().Unix()
	if p.RunningUntil > now {
		return result, model.ErrCapabilityRunning
	}
	if p.LastProbeAt != 0 && now-p.LastProbeAt < int64(settings.CooldownHours)*3600 {
		return result, model.ErrCapabilityCooldown
	}
	if reason != "manual" && p.ConfigVersion != job.version {
		return result, model.ErrCapabilityChanged
	}
	if reason == "health_check" {
		if !p.AutoProbe || p.InitialProbeMode != "health_check" || !p.NeedsInitialProbe() {
			return result, model.ErrCapabilityChanged
		}
	} else if reason != "manual" && automaticProbeReason(p, settings, now, true) != reason {
		return result, model.ErrCapabilityChanged
	}
	if reason == "behavior" {
		evidence := service.CapabilityBehaviorSummary(&p)
		if !evidence.PendingMatch || evidence.SuspectTokens != p.BehaviorTarget {
			return result, model.ErrCapabilityChanged
		}
	}
	target := capabilityProbeTarget(p, reason)
	// Check the cheapest possible cost before preparing a large payload.
	minimum := int64(target + (target+3)/4 + 640 + 2*capabilityOutputLimit)
	if min(settings.DailyTokens, settings.ChannelDailyTokens) < minimum {
		return result, model.ErrCapabilityBudget
	}
	total, byChannel, err := model.CapabilityProbeUsage(preflight, p.ChannelID)
	if err != nil {
		return result, err
	}
	if min(settings.DailyTokens-total, settings.ChannelDailyTokens-byChannel) < minimum {
		return result, model.ErrCapabilityBudget
	}
	channels, err := model.CapabilityPolicyChannels(preflight, []int{p.ChannelID})
	if err != nil {
		return result, err
	}
	if len(channels) != 1 || channels[0].Status != common.ChannelStatusEnabled ||
		reason == "health_check" && channels[0].GetSetting().AutoTestDisabled {
		return result, model.ErrCapabilityChanged
	}
	ch := channels[0]
	savedHash := p.RouteHash
	if err = bindCapabilityProfile(&p, ch); err != nil || p.RouteHash != savedHash {
		return result, model.ErrCapabilityChanged
	}
	if reason == "behavior" && ch.ChannelInfo.IsMultiKey {
		// Recheck the credential that produced the signal, including for a
		// channel-wide profile. Never sample a random sibling key instead.
		if p.BehaviorKey == "" || (p.KeyFingerprint != "" && p.KeyFingerprint != p.BehaviorKey) {
			return result, model.ErrCapabilityChanged
		}
		p.KeyFingerprint = p.BehaviorKey
	}
	baseline, err := prepareCapabilitySample(ctx, ch, p, 512)
	if err != nil {
		return result, errCapabilityUnsafe
	}
	// A multi-key channel must not compare different credentials in one run.
	p.KeyFingerprint = baseline.KeyFingerprint
	sample, err := prepareCapabilitySample(ctx, ch, p, target)
	if err != nil || ctx.Err() != nil {
		return result, errCapabilityUnsafe
	}
	if capabilityOverloaded() {
		return result, errCapabilityBusy
	}
	result, err = model.ReserveCapabilityProbeForKey(preflight, id, reason, baseline.ReservedTokens+sample.ReservedTokens, p.ConfigVersion, target, p.BehaviorKey)
	if err != nil {
		return result, err
	}
	if reason != "manual" {
		runCapabilityProbe(ctx, result, baseline, sample)
		return result, nil
	}
	started = true
	go func(probe model.CapabilityProbe) {
		defer q.wg.Done()
		defer func() {
			cancel()
			<-q.slot
			if recover() != nil {
				common.SysError("could not finalize channel capability probe")
			}
		}()
		runCapabilityProbe(ctx, probe, baseline, sample)
	}(result)
	return result, nil
}

func runCapabilityProbe(ctx context.Context, probe model.CapabilityProbe, baseline, sample *capabilitySample) {
	verified := 0
	probe.Result = "error"
	defer func() {
		if recover() != nil {
			probe.Result = "error"
			probe.Tokens = 0
		}
		settlement, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := model.FinishCapabilityProbeContext(settlement, probe, func(p *model.ChannelCapability) {
			applyCapabilityProbeResult(p, probe, verified)
		})
		if err != nil {
			common.SysError("could not finish channel capability probe")
			return
		}
		if ctx.Err() == nil {
			refreshCapabilityPolicies()
		}
	}()
	if ctx.Err() != nil || capabilityOverloaded() {
		return
	}
	first := baseline.Run()
	probe.Tokens = first.Tokens
	if probe.Tokens < baseline.InputTokens/2 {
		probe.Tokens = baseline.ReservedTokens
	}
	if first.Status != "ok" {
		return
	}
	if !first.Instruction || !first.Head || !first.Middle || !first.Tail {
		probe.Result = "baseline"
		return
	}
	// A changed profile or disabled switch stops the costly second dispatch.
	if probe.Tokens > baseline.ReservedTokens || ctx.Err() != nil {
		return
	}
	if capabilityOverloaded() {
		return
	}
	recheck, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	settings, err := model.GetCapabilitySettingsContext(recheck)
	if err != nil || !settings.Enabled || !settings.ProbesEnabled {
		return
	}
	total, byChannel, err := model.CapabilityProbeUsage(recheck, probe.ChannelID)
	if err != nil || settings.DailyTokens < total || settings.ChannelDailyTokens < byChannel ||
		time.Now().Unix()/86400 != probe.StartedAt/86400 {
		return
	}
	current, err := model.GetCapabilityContext(recheck, probe.ProfileID)
	if err != nil || current.ConfigVersion != probe.ConfigVersion || current.Locked || current.RunningProbeID != probe.ID {
		return
	}
	channels, err := model.CapabilityPolicyChannels(recheck, []int{current.ChannelID})
	if err != nil || len(channels) != 1 {
		return
	}
	ch := channels[0]
	if probe.Reason == "health_check" && ch.GetSetting().AutoTestDisabled {
		return
	}
	if ch.Status != common.ChannelStatusEnabled || service.CapabilityRouteHash(ch, current.Model) != current.RouteHash {
		return
	}
	if _, _, err := capabilityProbeKey(ch, sample.KeyFingerprint); err != nil {
		return
	}
	r := sample.Run()
	if r.Tokens < sample.InputTokens/2 {
		// Missing or implausibly small usage cannot replenish a paid budget.
		r.Tokens = sample.ReservedTokens
	}
	probe.Tokens += r.Tokens
	probe.Instruction, probe.Head, probe.Middle, probe.Tail = r.Instruction, r.Head, r.Middle, r.Tail
	if r.Status == "overflow" {
		probe.Result = "overflow"
		return
	}
	if r.Status != "ok" {
		return
	}
	verified = probe.Target
	if r.InputTokens > 0 && r.InputTokens < verified/2 && r.Head && r.Middle && r.Tail {
		// A tiny reported count conflicts with intact synthetic markers. Do not
		// use that report to impose a tiny capacity on real traffic.
		return
	}
	if r.InputTokens > 0 {
		verified = min(verified, r.InputTokens)
	}
	switch {
	case !r.Head || !r.Middle || !r.Tail:
		probe.Result = "recall"
	case !r.Instruction:
		probe.Result = "instruction"
	default:
		probe.Result = "ok"
	}
}

func applyCapabilityProbeResult(p *model.ChannelCapability, probe model.CapabilityProbe, verified int) {
	p.Consecutive, p.LastActor, p.SuspectTokens = 0, "", 0
	switch probe.Result {
	case "ok", "instruction":
		// A positive sample establishes a lower bound only. Never interpret a
		// failed instruction as proof that the provider trimmed the conversation.
		// Downgrade only once both observations exist: a failed size at or
		// below the previous bound and a successful smaller sample.
		if p.FailedTokens > 0 && p.VerifiedTokens >= p.FailedTokens && probe.Target < p.FailedTokens {
			p.VerifiedTokens = verified
			p.InstructionTokens = min(p.InstructionTokens, verified)
		}
		p.VerifiedTokens = max(p.VerifiedTokens, verified)
		if probe.Instruction {
			p.InstructionTokens = max(p.InstructionTokens, verified)
		}
		p.State = "normal"
		if p.FailedTokens > 0 {
			if probe.Target >= p.FailedTokens {
				p.FailedTokens = 0
			} else {
				p.State = "degraded"
			}
		}
		if probe.Result == "instruction" {
			p.State = "degraded"
			if p.InstructionTokens >= probe.Target {
				p.State = "unstable"
			}
		}
	case "overflow", "recall":
		if p.FailedTokens == 0 || p.FailedTokens > probe.Target {
			p.FailedTokens = probe.Target
		}
		p.State = "degraded"
		if p.VerifiedTokens >= probe.Target {
			p.State = "unstable"
		}
	case "baseline", "error":
		// Failures and timeouts do not erase a previously verified capacity.
		p.State = "insufficient"
	}
}
