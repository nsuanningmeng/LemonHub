package controller

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
)

// Administrator-initiated probes use the selected input size. A retest only
// samples the disputed region, never sweeping every power of two.
func capabilityProbeTarget(p model.ChannelCapability, reason string) int {
	return p.CapabilityProbeTarget(reason)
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
	ctx, cancel := context.WithTimeout(q.ctx, 630*time.Second)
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
	if (reason != "manual" || job.version != 0) && p.ConfigVersion != job.version {
		return result, model.ErrCapabilityChanged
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
	if (settings.GeminiOnly || p.GeminiDefault) && ch.Type != constant.ChannelTypeGemini {
		return result, model.ErrCapabilityDisabled
	}
	savedHash := p.RouteHash
	if err = bindCapabilityProfile(&p, ch); err != nil || p.RouteHash != savedHash {
		return result, model.ErrCapabilityChanged
	}
	if reason == "health_check" {
		if !p.NeedsHealthProbe(now) {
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
	minimum := int64(target + (target+3)/4 + capabilityProbeOutputLimit(p))
	if p.ProbeStep != target || p.LastResult != "ok" || (reason != "health_check" && reason != "initial") {
		minimum += int64(640 + capabilityProbeOutputLimit(p))
	}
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
	if ch.ChannelInfo.IsMultiKey && p.ProbeKey != "" && (p.ProbeMisses > 0 || (reason == "health_check" || reason == "initial") && p.ProbeStep > 0) {
		// A successful sibling credential cannot clear a failed bound.
		p.KeyFingerprint = p.ProbeKey
	}
	if reason == "behavior" && ch.ChannelInfo.IsMultiKey {
		// Recheck the credential that produced the signal, including for a
		// channel-wide profile. Never sample a random sibling key instead.
		if p.BehaviorKey == "" || (p.KeyFingerprint != "" && p.KeyFingerprint != p.BehaviorKey) {
			return result, model.ErrCapabilityChanged
		}
		p.KeyFingerprint = p.BehaviorKey
	}
	peers, err := model.CapabilityProtocolPeers(preflight, p.ChannelID, p.Model, p.RouteHash)
	if err != nil {
		return result, err
	}
	plan, err := selectCapabilityBaseline(ctx, ch, p, job, peers)
	if err != nil {
		return result, err
	}
	if plan.diagnosticOnly && reason != "manual" && p.LastResult != "" && p.LastResult != "protocol_unsupported" {
		// A diagnostic never establishes or repairs the original path. Do
		// not keep paying for it when a previous measurement is inconclusive.
		return result, errCapabilityNoProtocol
	}
	baseline := plan.baseline
	// A multi-key channel must not compare different credentials in one run.
	p.Protocol, p.KeyFingerprint = plan.ingress, baseline.KeyFingerprint
	protocolKey := ""
	if ch.ChannelInfo.IsMultiKey {
		protocolKey = baseline.KeyFingerprint
	}
	sample, err := prepareCapabilitySample(ctx, ch, p, target)
	if err != nil || ctx.Err() != nil || sample.Protocol != baseline.Protocol ||
		sample.UpstreamModel != baseline.UpstreamModel || sample.KeyFingerprint != baseline.KeyFingerprint {
		return result, errCapabilityUnsafe
	}
	if capabilityOverloaded() {
		return result, errCapabilityBusy
	}
	sample.TimeoutSeconds = max(sample.TimeoutSeconds, baseline.TimeoutSeconds)
	result, err = model.ReserveCapabilityProbeWithProtocol(preflight, id, reason, baseline.ReservedTokens+sample.ReservedTokens, p.ConfigVersion, target, p.BehaviorKey,
		model.CapabilityProbeRoute{
			Protocol: baseline.Protocol, Ingress: plan.ingress, Source: plan.source, TimeoutSeconds: sample.TimeoutSeconds,
			DiagnosticOnly: plan.diagnosticOnly, KeyFingerprint: baseline.KeyFingerprint, UpstreamModel: baseline.UpstreamModel,
			ControlTokens: baseline.ReservedTokens,
		})
	if err != nil {
		return result, err
	}
	if result.ReservedTokens == sample.ReservedTokens {
		// Admission verified a recent, smaller success on this exact path
		// and reserved only the larger request. Do not repay the control.
		baseline = nil
	}
	if reason != "manual" {
		runCapabilityProbe(ctx, result, baseline, sample, protocolKey)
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
		runCapabilityProbe(ctx, probe, baseline, sample, protocolKey)
	}(result)
	return result, nil
}

func runCapabilityProbe(ctx context.Context, probe model.CapabilityProbe, baseline, sample *capabilitySample, protocolKey string) {
	verified := 0
	probe.Result = "error"
	defer func() {
		if recover() != nil {
			probe.Result = "error"
			probe.Tokens = 0
		}
		completedAt := time.Now().UnixMilli()
		settlement, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := model.FinishCapabilityProbeContext(settlement, probe, func(p *model.ChannelCapability) {
			switch probe.Result {
			case "ok", "recall", "head_loss", "truncated", "instruction", "protocol_unsupported":
				service.RecordCapabilityProtocol(p, service.CapabilityProtocolEvent{
					Ingress: probe.ProbeIngress, UpstreamProtocol: probe.UpstreamProtocol, Source: "probe",
					At: completedAt, KeyFingerprint: protocolKey, Unsupported: probe.Result == "protocol_unsupported",
				})
			}
			if !probe.DiagnosticOnly {
				if p.ProbeProtocol != "" && (p.ProbeKey != protocolKey || p.ProbeProtocol != probe.UpstreamProtocol) {
					// Channel-wide profiles may sample another key after an
					// administrator request. Never combine their measurements.
					p.ReliableTokens, p.ProbeStep, p.ProbeBoundary, p.ProbeMisses, p.ProbeRecoveries = 0, 0, 0, 0, 0
					p.ProbeFailures, p.ProbeRetryAt = 0, 0
				}
				p.ProbeKey, p.ProbeProtocol = protocolKey, probe.UpstreamProtocol
				applyCapabilityProbeResult(p, probe, verified)
			}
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
	if baseline != nil {
		probe.TimeoutSeconds = baseline.TimeoutSeconds
		first := baseline.Run()
		probe.Tokens = baseline.charge(first)
		if first.Status != "ok" {
			// Even an explicit overflow at baseline says nothing about the
			// (unsent) long sample.
			if first.Status != "overflow" {
				probe.Result = first.Status
			}
			return
		}
		if !first.Instruction || !first.Head || !first.Middle || !first.Tail {
			probe.Instruction, probe.Head, probe.Middle, probe.Tail = first.Instruction, first.Head, first.Middle, first.Tail
			probe.Result = "baseline"
			return
		}
		// A changed profile or disabled switch stops the costly second dispatch.
		if probe.Tokens > baseline.ReservedTokens || ctx.Err() != nil {
			return
		}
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
	if (settings.GeminiOnly || current.GeminiDefault) && ch.Type != constant.ChannelTypeGemini {
		return
	}
	if probe.Reason == "health_check" && ch.GetSetting().AutoTestDisabled {
		return
	}
	if ch.Status != common.ChannelStatusEnabled || service.CapabilityRouteHash(ch, current.Model) != current.RouteHash {
		return
	}
	if _, _, err := capabilityProbeKey(ch, sample.KeyFingerprint); err != nil {
		return
	}
	probe.TimeoutSeconds = sample.TimeoutSeconds
	r := sample.Run()
	probe.Tokens += sample.charge(r)
	probe.Instruction, probe.Head, probe.Middle, probe.Tail = r.Instruction, r.Head, r.Middle, r.Tail
	if r.Status != "ok" {
		// The same endpoint already answered the short sample. Conflicting
		// evidence in one run cannot establish a protocol refusal.
		if baseline == nil || r.Status != "protocol_unsupported" {
			probe.Result = r.Status
		}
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
	case !r.Head && r.Middle && r.Tail:
		probe.Result = "head_loss"
	case !r.Head || !r.Middle || !r.Tail:
		probe.Result = "recall"
		if probe.Target >= 4096 && r.InputTokens > 0 && r.InputTokens*10 < probe.Target*7 {
			probe.Result = "truncated"
		} else if !r.Head && !r.Instruction && r.Tail {
			// Severe front loss can leave the tail as the sole valid marker.
			probe.Result = "head_loss"
		}
	case !r.Instruction:
		probe.Result = "instruction"
	default:
		probe.Result = "ok"
	}
}

func applyCapabilityProbeResult(p *model.ChannelCapability, probe model.CapabilityProbe, verified int) {
	if probe.Result != "ok" && probe.Target >= p.ProbeBoundary {
		p.ProbeRecoveries = 0
	}
	switch probe.Result {
	case "ok", "instruction", "overflow", "recall", "head_loss", "truncated":
		applyCapabilityMeasurement(p, probe, verified)
	case "output_overrun":
		// A complete long answer with the independent tail but neither
		// system nor head code can confirm loss even if it was over budget.
		// A short overrun never sets the long sample's markers. Never learn
		// a successful bound or release protection on an overrun.
		if !probe.Instruction && !probe.Head && probe.Tail {
			probe.Result = "head_loss"
			applyCapabilityMeasurement(p, probe, 0)
		}
		// No more automatic spending until an operator verifies the
		// provider's caps or resets learning on this route.
		p.ProbeFailures, p.ProbeStep, p.ProbeRetryAt = 3, 0, 0
		return
	case "timeout", "rate_limited", "upstream_error", "baseline":
		if probe.Result == "baseline" && p.State == "unknown" {
			p.State = "insufficient"
		}
		p.ProbeFailures = min(3, p.ProbeFailures+1)
		p.ProbeStep, p.ProbeRetryAt = 0, 0
		if p.ProbeFailures < 3 {
			backoff := int64(6 * 3600)
			if p.ProbeFailures == 2 {
				backoff = 24 * 3600
			}
			p.ProbeRetryAt = probe.StartedAt + backoff
			if probe.Reason == "health_check" || probe.Reason == "initial" {
				p.ProbeStep = probe.Target
			}
		}
		return
	case "error":
		if p.State == "unknown" {
			p.State = "insufficient"
		}
		return
	default:
		// Transport, authentication and protocol errors do not measure capacity.
		return
	}
}

func applyCapabilityMeasurement(p *model.ChannelCapability, probe model.CapabilityProbe, verified int) {
	p.Consecutive, p.LastActor, p.SuspectTokens = 0, "", 0
	p.ProbeFailures, p.ProbeRetryAt = 0, 0
	if probe.Result == "ok" {
		// A smaller success supplies a usable bound, but cannot clear a
		// failure at a larger size. A confirmed failure needs two fresh
		// successes at the disputed size before that protection is lifted.
		if p.ProbeBoundary > 0 && probe.Target >= p.ProbeBoundary {
			if p.ProbeMisses >= 2 && (verified <= p.ReliableTokens || int64(verified)*10 < int64(p.ProbeBoundary)*9) {
				// Require a measured input near the failed size, allowing 10%
				// tokenizer drift. Merely passing the lower control proves little.
				p.ProbeRecoveries, p.ProbeStep, p.State = 0, p.ProbeBoundary, "degraded"
				p.ProbeRetryAt = probe.StartedAt + 7*86400
				return
			}
			if p.ProbeMisses >= 2 && p.ProbeRecoveries == 0 {
				p.ProbeRecoveries, p.ProbeStep, p.State = 1, p.ProbeBoundary, "recovery"
				return
			}
			p.ProbeBoundary, p.ProbeMisses, p.ProbeRecoveries = 0, 0, 0
		}
		p.ReliableTokens = max(p.ReliableTokens, verified)
		p.ProbeStep = p.ProbeBoundary
		if p.ProbeMisses >= 2 {
			p.ProbeRetryAt = probe.StartedAt + 7*86400
		} else if p.ProbeMisses == 0 && (probe.Reason == "health_check" || probe.Reason == "initial") && probe.Target < p.ProbeTarget {
			p.ProbeStep = min(p.ProbeTarget, 2*probe.Target)
		}
	} else {
		p.ProbeMisses, p.ProbeRecoveries = min(2, p.ProbeMisses+1), 0
		if p.ProbeBoundary == 0 || probe.Target < p.ProbeBoundary {
			p.ProbeBoundary = probe.Target
		}
		p.ProbeStep = p.ProbeBoundary
		if p.ProbeMisses >= 2 {
			if p.ReliableTokens >= p.ProbeBoundary {
				p.ReliableTokens = 0
			}
			if p.ReliableTokens == 0 && p.ProbeBoundary > 1024 {
				// The short control alone is never a production limit.
				p.ProbeStep = max(1024, p.ProbeBoundary*3/4)
			} else {
				p.ProbeRetryAt = probe.StartedAt + 7*86400
			}
		}
	}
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
		if p.ProbeMisses >= 2 {
			p.State = "degraded"
		}
		if probe.Result == "instruction" {
			p.State = "degraded"
			if p.InstructionTokens >= probe.Target {
				p.State = "unstable"
			}
		}
	case "overflow", "recall", "head_loss", "truncated":
		if p.FailedTokens == 0 || p.FailedTokens > probe.Target {
			p.FailedTokens = probe.Target
		}
		p.State = "degraded"
		if p.VerifiedTokens >= probe.Target {
			p.State = "unstable"
		}
	}
}
