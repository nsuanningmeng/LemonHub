package model

import (
	"encoding/hex"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// NeedsHealthProbe requires a fresh successful channel test. A staged
// increase also needs demand above the proven lower bound. An expired,
// unsettled job is deliberately left for an administrator to reconcile.
func (p *ChannelCapability) NeedsHealthProbe(now int64) bool {
	if !p.AutoProbe || p.InitialProbeMode != "health_check" || p.Locked || p.RunningUntil > now ||
		p.RunningProbeID != 0 && !p.ProbeRouteChanged || p.ProbeFailures >= 3 || p.ProbeRetryAt > now {
		return false
	}
	if p.NeedsInitialProbe() {
		return true
	}
	if p.LastResult == "timeout" && p.ProbeFailures == 0 && p.VerifiedTokens == 0 {
		// A pre-upgrade timeout has no step metadata. Give it the same
		// bounded retry opportunity as a new slow channel.
		return true
	}
	// Older releases did not distinguish an empty generation from a
	// configuration error. Require new demand before spending again. New
	// measurements record their wire and use explicit retry state instead.
	if p.ProbeProtocol == "" && p.ProbeFailures == 0 && p.DemandTokens > p.VerifiedTokens {
		switch p.LastResult {
		case "error", "baseline", "rate_limited", "upstream_error":
			return true
		}
	}
	// Legacy managed profiles have no credential-bound active evidence.
	// A larger demand permits a new sample, never a guessed lower bound.
	if p.GeminiDefault && p.ProbeProtocol == "" && p.DemandTokens > 8192 &&
		p.ProbeTarget > 8192 && p.LastResult == "ok" && p.VerifiedTokens > 0 && p.VerifiedTokens <= 8192 {
		return true
	}
	return p.needsProbeStep()
}

func (p *ChannelCapability) needsProbeStep() bool {
	if p.ProbeStep < 1024 || p.ProbeStep > p.ProbeTarget {
		return false
	}
	switch p.LastResult {
	case "timeout", "upstream_error", "rate_limited", "baseline":
		return p.ProbeFailures > 0
	case "head_loss", "truncated", "recall", "instruction", "overflow", "ok":
		if p.ProbeMisses > 0 {
			// Once a lower point is known, only try recovery when this
			// window is still in use or a first recovery needs confirmation.
			return p.ProbeMisses < 2 || p.ReliableTokens == 0 || p.ProbeRecoveries > 0 ||
				p.DemandTokens > p.ReliableTokens
		}
		return max(p.ObservedTokens, p.DemandTokens) >= p.ReliableTokens+1024 ||
			p.SuspectTokens > p.ReliableTokens || p.State == "pending" && p.LastAnomalyAt > p.LastProbeAt
	}
	return false
}

// AutomaticProbeReason is shared by the scheduler and the final locked
// admission check. Passive measurements can change without a version bump.
func (p *ChannelCapability) AutomaticProbeReason(settings CapabilitySettings, now int64, demand bool) string {
	// Default Gemini probes are health-check jobs only. No real
	// request can initiate a paid probe or a retest on one of these profiles.
	if p.GeminiDefault || settings.GeminiOnly && !p.GeminiChannel {
		return ""
	}
	if !settings.Enabled || !settings.ProbesEnabled || p.Locked || p.RunningUntil > now ||
		p.ProbeFailures >= 3 || p.ProbeRetryAt > now ||
		now-p.LastProbeAt < int64(settings.CooldownHours)*3600 || settings.ChannelDailyTokens <= 0 || settings.DailyTokens <= 0 {
		return ""
	}
	if p.AutoProbe && p.InitialProbeMode == "health_check" && p.NeedsInitialProbe() {
		return ""
	}
	if p.CanRetestBehavior(now) {
		return "behavior"
	}
	if !p.AutoProbe || p.InitialProbeMode == "health_check" && p.ProbeStep > 0 && p.ProbeMisses > 0 {
		return ""
	}
	if p.State == "pending" {
		// The same signal cannot fall through to a demand-based lower
		// sample after a timeout, even when a failed bound also exists.
		if p.LastAnomalyAt <= p.LastProbeAt {
			return ""
		}
		if now-p.LastAnomalyAt <= 86400 {
			return "anomaly"
		}
	}
	if p.NeedsInitialProbe() || p.InitialProbeMode != "health_check" && p.LastObservedAt > p.LastProbeAt && p.needsProbeStep() {
		return "initial"
	}
	// A previously failed size gets one lower validation when long requests
	// recur. A demand-only upward check waits at least a week. A successful
	// but slightly smaller token count alone never triggers more spending.
	if p.FailedTokens > 0 && p.FailedTokens <= p.ProbeTarget {
		if p.State == "recovery" && p.LastObservedAt > p.LastProbeAt {
			return "recovery"
		}
		if (p.VerifiedTokens == 0 || p.VerifiedTokens >= p.FailedTokens) && p.FailedTokens > 1024 && (demand || p.LastAnomalyAt > p.LastProbeAt && p.Consecutive > 0) {
			return "anomaly"
		}
		if demand && p.ContextLimit == 0 && p.VerifiedTokens > 0 && p.VerifiedTokens < p.FailedTokens && now-p.LastProbeAt >= 7*86400 {
			return "recovery"
		}
	}
	return ""
}

// Administrator-initiated probes use the selected input size. A retest only
// samples the disputed region, never sweeping every power of two.
func (p *ChannelCapability) CapabilityProbeTarget(reason string) int {
	target := p.ProbeTarget
	switch reason {
	case "health_check", "initial":
		if p.ProbeStep > 0 {
			return min(target, p.ProbeStep)
		}
		if p.GeminiDefault && p.LastResult == "ok" && p.VerifiedTokens > 0 {
			return min(GeminiProbeTarget, target)
		}
		return min(8192, target)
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

// Different ingress profiles and model aliases may resolve to one upstream
// request. Serialize this check and insertion with the budget lock. Only a
// digest of the resolved route and key fingerprint belongs in the ledger.
func (p *ChannelCapability) checkUpstreamProbe(tx *gorm.DB, probe *CapabilityProbe, route CapabilityProbeRoute, cooldownHours int) error {
	keyFingerprint := route.KeyFingerprint
	upstream := route.UpstreamModel
	if upstream == "" {
		upstream = p.UpstreamModel
	}
	if probe.UpstreamProtocol == "" || p.RouteHash == "" || upstream == "" {
		// Legacy probes have no resolved protocol. Never match an empty hash.
		return nil
	}
	if p.ProbeMisses > 0 && (p.ProbeKey != "" && p.ProbeKey != keyFingerprint ||
		p.ProbeProtocol != "" && p.ProbeProtocol != route.Protocol) {
		return ErrCapabilityChanged
	}
	if p.KeyFingerprint != "" && p.KeyFingerprint != keyFingerprint ||
		probe.Reason == "behavior" && p.BehaviorKey != "" && p.BehaviorKey != keyFingerprint {
		return ErrCapabilityChanged
	}
	binding, err := common.Marshal([]any{p.ChannelID, upstream, p.RouteHash, probe.UpstreamProtocol, keyFingerprint})
	if err != nil {
		return err
	}
	probe.UpstreamHash = hex.EncodeToString(common.Sha256Raw(binding))
	leaseCutoff := probe.StartedAt - capabilityProbeLeaseSeconds
	query := tx.Select("started_at", "finished_at").Where("upstream_hash = ?", probe.UpstreamHash)
	switch {
	case probe.Reason == "manual":
		query = query.Where("finished_at = 0 AND started_at > ?", leaseCutoff)
	case (probe.Reason == "initial" || probe.Reason == "health_check") && p.NeedsInitialProbe():
		// A recent successful test by another ingress is enough to avoid
		// buying the same sample twice. Do not transfer its policy or turn
		// old evidence into a veto on a conflicting measurement.
		query = query.Where("((finished_at = 0 AND started_at > ?) OR (target = ? AND (started_at > ? OR (profile_id <> ? AND result = ? AND started_at > ?))))",
			leaseCutoff, probe.Target, probe.StartedAt-int64(cooldownHours)*3600, p.ID, "ok", probe.StartedAt-30*86400)
	default:
		query = query.Where("((finished_at = 0 AND started_at > ?) OR (target = ? AND started_at > ?))",
			leaseCutoff, probe.Target, probe.StartedAt-int64(cooldownHours)*3600)
	}
	var prior CapabilityProbe
	res := query.Order("id DESC").Limit(1).Find(&prior)
	if res.Error != nil || res.RowsAffected == 0 {
		return res.Error
	}
	if prior.FinishedAt == 0 && prior.StartedAt > leaseCutoff {
		return ErrCapabilityRunning
	}
	return ErrCapabilityCooldown
}

// Only an automatic increase can reuse the last fully successful, smaller
// sample. Check its resolved model, wire and credential under the admission
// lock. LastResult alone can also describe a diagnostic on another path.
func (p *ChannelCapability) canReuseProbeControl(tx *gorm.DB, probe CapabilityProbe) (bool, error) {
	if probe.Reason != "health_check" && probe.Reason != "initial" || probe.DiagnosticOnly ||
		probe.UpstreamHash == "" || p.ProbeProtocol != probe.UpstreamProtocol || p.Protocol != probe.ProbeIngress ||
		p.LastProbeAt <= 0 || p.LastProbeAt > probe.StartedAt || probe.StartedAt-p.LastProbeAt > 30*86400 ||
		p.State != "normal" || p.LastResult != "ok" || p.ProbeMisses != 0 || p.ProbeFailures != 0 ||
		p.ProbeStep != probe.Target || p.ReliableTokens <= 0 || p.ReliableTokens >= probe.Target {
		return false, nil
	}
	var prior CapabilityProbe
	res := tx.Where("profile_id = ? AND started_at = ?", p.ID, p.LastProbeAt).Order("id DESC").Limit(1).Find(&prior)
	if res.Error != nil || res.RowsAffected == 0 {
		return false, res.Error
	}
	return prior.ConfigVersion == p.ConfigVersion && prior.UpstreamHash == probe.UpstreamHash &&
		prior.ProbeIngress == probe.ProbeIngress && !prior.DiagnosticOnly && prior.Result == "ok" &&
		prior.FinishedAt > 0 && prior.Target < probe.Target && prior.Target >= p.ReliableTokens &&
		prior.Instruction && prior.Head && prior.Middle && prior.Tail, nil
}
