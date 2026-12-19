package model

import (
	"encoding/hex"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// AutomaticProbeReason is shared by the scheduler and the final locked
// admission check. Passive measurements can change without a version bump.
func (p *ChannelCapability) AutomaticProbeReason(settings CapabilitySettings, now int64, demand bool) string {
	// Default Gemini probes are initial health-check jobs only. No real
	// request can initiate a paid probe or a retest on one of these profiles.
	if p.GeminiDefault || settings.GeminiOnly && !p.GeminiChannel {
		return ""
	}
	if !settings.Enabled || !settings.ProbesEnabled || p.Locked || p.RunningUntil > now ||
		now-p.LastProbeAt < int64(settings.CooldownHours)*3600 || settings.ChannelDailyTokens <= 0 || settings.DailyTokens <= 0 {
		return ""
	}
	if p.AutoProbe && p.InitialProbeMode == "health_check" && p.NeedsInitialProbe() {
		return ""
	}
	if p.CanRetestBehavior(now) {
		return "behavior"
	}
	if !p.AutoProbe {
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
	if p.NeedsInitialProbe() {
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
	if probe.Reason == "manual" || cooldownHours <= 0 {
		query = query.Where("finished_at = 0 AND started_at > ?", leaseCutoff)
	} else {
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
