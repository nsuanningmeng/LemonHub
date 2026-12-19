package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrCapabilityDisabled  = errors.New("capability probes disabled")
	ErrCapabilityLocked    = errors.New("capability profile locked")
	ErrCapabilityChanged   = errors.New("capability profile changed")
	ErrCapabilityRunning   = errors.New("capability probe already running")
	ErrCapabilityCooldown  = errors.New("capability probe cooling down")
	ErrCapabilityBudget    = errors.New("capability probe budget exhausted")
	ErrCapabilityDuplicate = errors.New("capability profile already exists")
)

func DefaultCapabilitySettings() CapabilitySettings {
	return CapabilitySettings{ID: 1, Enabled: true, CooldownHours: 24, AnomalyThreshold: 3}
}

func GetCapabilitySettings() (CapabilitySettings, error) {
	return GetCapabilitySettingsContext(context.Background())
}

func GetCapabilitySettingsContext(ctx context.Context) (CapabilitySettings, error) {
	if err := ctx.Err(); err != nil {
		return CapabilitySettings{}, err
	}
	var settings CapabilitySettings
	res := DB.WithContext(ctx).Limit(1).Find(&settings, 1)
	if res.Error != nil {
		return CapabilitySettings{}, res.Error
	}
	if res.RowsAffected == 0 {
		return DefaultCapabilitySettings(), nil
	}
	return settings, nil
}

func SaveCapabilitySettings(settings CapabilitySettings) error {
	return SaveCapabilitySettingsPatch(settings, false)
}

// Older clients omit Gemini controls. Leave those columns out of the
// conflict update so a concurrent bootstrap or opt-out remains authoritative.
func SaveCapabilitySettingsPatch(settings CapabilitySettings, preserveGeminiOnly bool) error {
	settings.ID = 1
	columns := []string{"enabled", "probes_enabled", "daily_tokens", "channel_daily_tokens", "cooldown_hours", "anomaly_threshold"}
	if !preserveGeminiOnly {
		columns = append(columns, "gemini_only")
	}
	if settings.GeminiDefaults != nil {
		columns = append(columns, "gemini_defaults")
	}
	return DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns(columns),
	}).Create(&settings).Error
}

// CapabilityHistories reads only the current page of private learner data.
// The version protects against applying old evidence to a newly edited rule.
func CapabilityHistories(ctx context.Context, ids []int) (map[int]ChannelCapability, error) {
	var rows []ChannelCapability
	err := DB.WithContext(ctx).Select("id", "config_version", "behavior_data").Where("id IN ?", ids).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int]ChannelCapability, len(rows))
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

// ListCapabilityPolicies includes the compact protocol counters but keeps
// the much larger behavior history out of the relay snapshot.
func ListCapabilityPolicies(ctx context.Context) ([]ChannelCapability, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var profiles []ChannelCapability
	err := DB.WithContext(ctx).Omit("behavior_data").Order("id DESC").Find(&profiles).Error
	return profiles, err
}

// CapabilityProtocolPeers reads current route evidence across ingress
// protocols. Keep each key fingerprint so the caller can isolate credentials.
func CapabilityProtocolPeers(ctx context.Context, channelID int, modelName, routeHash string) ([]ChannelCapability, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if channelID <= 0 || modelName == "" || routeHash == "" {
		return nil, nil
	}
	query := DB.WithContext(ctx).
		Select("id", "channel_id", "model", "route_hash", "key_fingerprint", "protocol", "protocol_data", "gemini_default", "auto_probe").
		Where("channel_id = ? AND model = ? AND route_hash = ?", channelID, modelName, routeHash)
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		query = query.Where(mysqlExactColumn("model")+" = ? AND "+mysqlExactColumn("route_hash")+" = ?", modelName, routeHash)
	}
	var peers []ChannelCapability
	err := query.Order("id ASC").Find(&peers).Error
	return peers, err
}

// CapabilityPolicyChannels fetches a batch of complete upstream configurations.
// Keys and overrides are required for route checks and must stay server-side.
func CapabilityPolicyChannels(ctx context.Context, ids []int) ([]*Channel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var channels []*Channel
	err := DB.WithContext(ctx).Where("id IN ?", ids).Find(&channels).Error
	return channels, err
}

func GetCapability(id int) (ChannelCapability, error) {
	return GetCapabilityContext(context.Background(), id)
}

func GetCapabilityContext(ctx context.Context, id int) (ChannelCapability, error) {
	if err := ctx.Err(); err != nil {
		return ChannelCapability{}, err
	}
	var profile ChannelCapability
	err := DB.WithContext(ctx).First(&profile, id).Error
	return profile, err
}

func CreateCapability(profile *ChannelCapability) error {
	// Only a manual creation may replace a deletion marker. Allocate a new
	// ID so stale work for the removed profile cannot reach its replacement.
	next := *profile
	next.ID, next.DeletedAt = 0, gorm.DeletedAt{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "identity_hash"}},
			DoNothing: true,
		}).Create(&next)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 && next.ID != 0 {
			return nil
		}
		var marker ChannelCapability
		res = lockForUpdate(tx.Unscoped()).Select("id").
			Where("identity_hash = ? AND deleted_at IS NOT NULL", next.Identity).Limit(1).Find(&marker)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrCapabilityDuplicate
		}
		// SQLite can recycle the highest row ID immediately after a delete.
		// Release the unique identity but keep the old ID occupied until the
		// new row exists. Both changes roll back if the replacement fails.
		if err := tx.Unscoped().Model(&marker).UpdateColumn("identity_hash", nil).Error; err != nil {
			return err
		}
		next.ID = 0
		if err := tx.Create(&next).Error; err != nil {
			return err
		}
		return tx.Unscoped().Delete(&marker).Error
	})
	if err == nil {
		*profile = next
	}
	return err
}

// SQLite deferred transactions can fail immediately on a read-to-write lock
// upgrade. Acquire the write lock before the first read so competing connections
// wait under the driver's busy timeout. Other engines use row locks below.
func capabilityWrite(ctx context.Context, id int, write func(*gorm.DB) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&ChannelCapability{}).Where("id = ?", id).
				UpdateColumn("config_version", gorm.Expr("config_version")).Error; err != nil {
				return err
			}
		}
		return write(tx)
	})
}

// Avoid retransmitting large unchanged TEXT fields on token observations and
// probe completion. Deliberately clearing a value must still persist.
func persistCapabilityChanges(tx *gorm.DB, before, profile *ChannelCapability) error {
	if *before == *profile {
		return nil
	}
	// Protocol evidence belongs to the observed route and credential.
	// Ordinary policy edits may bump ConfigVersion without changing either.
	if before.RouteHash != profile.RouteHash || before.UpstreamModel != profile.UpstreamModel ||
		before.ChannelID != profile.ChannelID || before.Model != profile.Model ||
		before.Protocol != profile.Protocol || before.KeyFingerprint != profile.KeyFingerprint {
		profile.ProtocolData, profile.RecallData = "", ""
		// The old worker still owns its lease and must settle the cost.
		// Its result must never become the first result on the new route.
		profile.ProbeRouteChanged = profile.RunningProbeID != 0
	}
	omit := []string{"id", "identity_hash", "last_probe_at", "deleted_at"}
	if before.RecallData == profile.RecallData {
		omit = append(omit, "recall_data")
	}
	if before.BehaviorData == profile.BehaviorData {
		omit = append(omit, "behavior_data")
	}
	if before.ProtocolData == profile.ProtocolData {
		omit = append(omit, "protocol_data")
	}
	if before.Reminder == profile.Reminder {
		omit = append(omit, "reminder")
	}
	return tx.Model(&ChannelCapability{}).Where("id = ?", before.ID).Select("*").Omit(omit...).Updates(profile).Error
}

// Keep budget use, cooldown and configuration, but never carry evidence
// or pending retests to a different upstream model or credential.
func (p *ChannelCapability) ResetRoute(hash, upstream string) {
	p.RouteHash, p.UpstreamModel = hash, upstream
	p.Quality = ResponseQuality{}
	p.ProtectionAction, p.ProtectionReason, p.ProtectionAt = "", "", 0
	p.DeclineTokens, p.DeclineUntil, p.DeclineKey, p.DeclineStream = 0, 0, "", false
	p.ProbeFailures, p.ProbeRetryAt, p.ProbeStep, p.ProbeMisses, p.ProbeRecoveries = 0, 0, 0, 0, 0
	p.DemandTokens, p.ReliableTokens, p.ProbeBoundary, p.ProbeKey, p.ProbeProtocol = 0, 0, 0, "", ""
	p.ProtocolData, p.RecallData = "", ""
	p.State, p.LastResult, p.LastActor = "unknown", "", ""
	p.BehaviorData, p.BehaviorKey, p.BehaviorTarget, p.BehaviorPendingAt = "", "", 0, 0
	p.VerifiedTokens, p.InstructionTokens, p.FailedTokens, p.ObservedTokens, p.SuspectTokens = 0, 0, 0, 0, 0
	p.Samples, p.UnknownSamples, p.Anomalies, p.Consecutive, p.LastAnomalyAt, p.LastObservedAt = 0, 0, 0, 0, 0, 0
}

// ResetCapabilityLearning fences expired workers while retaining the original
// reservation and cooldown. A live worker must finish before a reset.
func ResetCapabilityLearning(ctx context.Context, id int, version int64) error {
	return capabilityWrite(ctx, id, func(tx *gorm.DB) error {
		var p ChannelCapability
		if err := lockForUpdate(tx).First(&p, id).Error; err != nil {
			return err
		}
		if p.ConfigVersion != version {
			return ErrCapabilityChanged
		}
		if p.Locked {
			return ErrCapabilityLocked
		}
		if p.RunningUntil > GetDBTimestampTx(tx) {
			return ErrCapabilityRunning
		}
		before := p
		p.ResetRoute(p.RouteHash, p.UpstreamModel)
		p.RunningProbeID, p.RunningUntil, p.ProbeRouteChanged = 0, 0, false
		p.ConfigVersion++
		return persistCapabilityChanges(tx, &before, &p)
	})
}

// UpdateCapability serializes passive observations, configuration edits and
// probe completion. Only Reserve/Finish manage the lease and its timestamp.
func UpdateCapability(id int, edit func(*ChannelCapability) error) error {
	return UpdateCapabilityContext(context.Background(), id, edit)
}

func UpdateCapabilityContext(ctx context.Context, id int, edit func(*ChannelCapability) error) error {
	return capabilityWrite(ctx, id, func(tx *gorm.DB) error {
		var profile ChannelCapability
		if err := lockForUpdate(tx).First(&profile, id).Error; err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		before := profile
		if err := edit(&profile); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		profile.RunningUntil, profile.RunningProbeID = before.RunningUntil, before.RunningProbeID
		profile.ProbeRouteChanged = before.ProbeRouteChanged
		return persistCapabilityChanges(tx, &before, &profile)
	})
}

func DeleteCapability(id int) error {
	return capabilityWrite(context.Background(), id, func(tx *gorm.DB) error {
		var profile ChannelCapability
		if err := lockForUpdate(tx).Select("id", "running_until").First(&profile, id).Error; err != nil {
			return err
		}
		if profile.RunningUntil > GetDBTimestampTx(tx) {
			return ErrCapabilityRunning
		}
		// Discovery respects both an exact deletion and a manual choice for
		// the same model. The independent ledger keeps spend and cooldown.
		marker := ChannelCapability{DeletedAt: gorm.DeletedAt{Time: tx.NowFunc(), Valid: true}}
		return tx.Model(&profile).Select("*").
			Omit("id", "identity_hash", "channel_id", "model", "gemini_default").Updates(&marker).Error
	})
}

// A crash, timeout or missing usage leaves the full reservation in the ledger.
// A completed probe with known usage is charged for the actual tokens instead.
const capabilityCharge = "CASE WHEN tokens > 0 THEN tokens ELSE reserved_tokens END"

func capabilityUsageToday(tx *gorm.DB, now int64) (int64, map[int]int64, error) {
	var rows []struct {
		ChannelID  int
		UsedTokens int64
	}
	utcMidnight := now - now%86400
	err := tx.Model(&CapabilityProbe{}).Where("started_at >= ?", utcMidnight).
		Select("channel_id, SUM(" + capabilityCharge + ") AS used_tokens").
		Group("channel_id").Scan(&rows).Error
	if err != nil {
		return 0, nil, err
	}
	byChannel := make(map[int]int64, len(rows))
	var total int64
	for _, row := range rows {
		byChannel[row.ChannelID] = row.UsedTokens
		total = common.SumTokenCountsForStatistics(total, row.UsedTokens)
	}
	return total, byChannel, nil
}

func CapabilityUsageToday() (int64, map[int]int64, error) {
	return capabilityUsageToday(DB, GetDBTimestamp())
}

// Probe admission needs two numbers, not a map of all participating channels.
// Use one snapshot for the global and channel totals, including active leases.
func capabilityProbeUsage(tx *gorm.DB, now int64, channelID int) (int64, int64, error) {
	var usage struct {
		Total         int64
		ChannelTokens int64
	}
	err := tx.Model(&CapabilityProbe{}).Where("started_at >= ?", now-now%86400).
		Select("COALESCE(SUM("+capabilityCharge+"), 0) AS total, "+
			"COALESCE(SUM(CASE WHEN channel_id = ? THEN "+capabilityCharge+" ELSE 0 END), 0) AS channel_tokens", channelID).
		Scan(&usage).Error
	return usage.Total, usage.ChannelTokens, err
}

func CapabilityProbeUsage(ctx context.Context, channelID int) (int64, int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	db := DB.WithContext(ctx)
	return capabilityProbeUsage(db, GetDBTimestampTx(db), channelID)
}

// Two bounded five-minute calls, preflight and settlement must all fit
// inside the durable cross-instance lease.
const capabilityProbeLeaseSeconds = 660

func RecentCapabilityProbes() ([]CapabilityProbe, error) {
	var probes []CapabilityProbe
	if err := DB.Order("id DESC").Limit(50).Find(&probes).Error; err != nil {
		return nil, err
	}
	now := GetDBTimestamp()
	for i := range probes {
		if probes[i].FinishedAt == 0 && probes[i].StartedAt+capabilityProbeLeaseSeconds <= now {
			probes[i].Result = "expired"
		}
	}
	return probes, nil
}

// CanRetestBehavior requires separate consent, a recent alert and a target
// within the administrator's chosen ceiling. Never spend on a shorter sample
// that cannot reach the disputed range.
func (p *ChannelCapability) CanRetestBehavior(now int64) bool {
	return p.BehaviorMode != "off" && p.BehaviorRetest && !p.Locked &&
		p.BehaviorTarget >= 8192 && p.BehaviorTarget <= p.ProbeTarget &&
		p.BehaviorPendingAt > 0 && p.BehaviorPendingAt >= p.LastProbeAt &&
		now >= p.BehaviorPendingAt && now-p.BehaviorPendingAt <= 48*3600
}

// A route rebind preserves spend and cooldown, but explicitly clears prior
// measurements. An expired lease with no settlement still counts as an
// attempt on its original route. For an unsupported protocol, the scheduler
// checks for a new successful protocol before retrying.
func (p *ChannelCapability) NeedsInitialProbe() bool {
	return (p.RunningProbeID == 0 || p.ProbeRouteChanged) &&
		(p.LastResult == "" || p.LastResult == "protocol_unsupported") &&
		p.VerifiedTokens == 0 && p.InstructionTokens == 0 && p.FailedTokens == 0
}

func ReserveCapabilityProbe(id int, reason string, tokens int, version int64, target int) (CapabilityProbe, error) {
	return ReserveCapabilityProbeForKey(context.Background(), id, reason, tokens, version, target, "")
}

func ReserveCapabilityProbeForKey(ctx context.Context, id int, reason string, tokens int, version int64, target int, behaviorKey string) (CapabilityProbe, error) {
	return ReserveCapabilityProbeWithProtocol(ctx, id, reason, tokens, version, target, behaviorKey, CapabilityProbeRoute{})
}

// CapabilityProbeRoute describes the selected synthetic request. The resolved
// model and credential are hashed for admission, never returned to clients.
type CapabilityProbeRoute struct {
	Protocol, Ingress, Source     string
	KeyFingerprint, UpstreamModel string
	DiagnosticOnly                bool
	TimeoutSeconds                int
	ControlTokens                 int // short sample already included in the requested reservation
}

// ReserveCapabilityProbeWithProtocol takes the singleton settings row lock before
// aggregate reads, so all workers share one global and channel budget. Check
// the current alert and consent again under the profile lock: other replicas
// can update measurements without changing ConfigVersion during preflight.
func ReserveCapabilityProbeWithProtocol(ctx context.Context, id int, reason string, tokens int, version int64, target int, behaviorKey string, route CapabilityProbeRoute) (CapabilityProbe, error) {
	if target <= 0 || tokens < target {
		return CapabilityProbe{}, ErrCapabilityBudget
	}
	if len(route.Protocol) > 16 || len(route.Ingress) > 16 || len(route.Source) > 16 {
		return CapabilityProbe{}, ErrCapabilityChanged
	}
	var probe CapabilityProbe
	err := capabilityWrite(ctx, id, func(tx *gorm.DB) error {
		var settings CapabilitySettings
		if err := lockForUpdate(tx).Limit(1).Find(&settings, 1).Error; err != nil {
			return err
		}
		if !settings.Enabled || !settings.ProbesEnabled {
			return ErrCapabilityDisabled
		}

		var profile ChannelCapability
		if err := lockForUpdate(tx).Omit("behavior_data", "protocol_data", "reminder").First(&profile, id).Error; err != nil {
			return err
		}
		if profile.ConfigVersion != version {
			return ErrCapabilityChanged
		}
		if profile.Locked {
			return ErrCapabilityLocked
		}
		if profile.GeminiDefault && reason != "manual" && (reason != "health_check" || profile.Protocol != "gemini") {
			return ErrCapabilityDisabled
		}
		if settings.GeminiOnly || profile.GeminiDefault {
			var channel Channel
			res := lockForUpdate(tx).Select("id").
				Where("id = ? AND type = ? AND status = ?", profile.ChannelID, constant.ChannelTypeGemini, common.ChannelStatusEnabled).
				Limit(1).Find(&channel)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrCapabilityDisabled
			}
			profile.GeminiChannel = true
		}
		if profile.GeminiDefault && reason == "health_check" {
			// A new manual binding, including one restricted to a specific
			// key, takes precedence over a queued channel-wide health check.
			// Legacy manual rows have NULL gemini_default. Retain exclusions
			// on deletion, consistently with background discovery.
			managed := tx.Unscoped().Select("id").Where("channel_id = ? AND model = ?", profile.ChannelID, profile.Model).
				Where("(gemini_default = ? OR gemini_default IS NULL)", false)
			if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
				managed = managed.Where(mysqlExactColumn("model")+" = ?", profile.Model)
			}
			res := managed.Limit(1).Find(&ChannelCapability{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 0 {
				return ErrCapabilityDisabled
			}
		}
		now := GetDBTimestampTx(tx)
		if profile.RunningUntil > now {
			return ErrCapabilityRunning
		}
		if reason != "manual" && (profile.ProbeFailures >= 3 || profile.ProbeRetryAt > now) {
			return ErrCapabilityCooldown
		}
		switch reason {
		case "manual":
			// Explicit administrator action still honors lock, cooldown and budget.
		case "behavior":
			if !profile.CanRetestBehavior(now) || target != profile.BehaviorTarget {
				return ErrCapabilityDisabled
			}
			if profile.BehaviorKey != behaviorKey || profile.KeyFingerprint != "" && profile.KeyFingerprint != behaviorKey {
				return ErrCapabilityChanged
			}
		case "initial", "health_check":
			if !profile.AutoProbe || (reason == "health_check") != (profile.InitialProbeMode == "health_check") {
				return ErrCapabilityDisabled
			}
			if reason == "health_check" {
				if !profile.NeedsHealthProbe(now) || route.Protocol != "" && profile.CapabilityProbeTarget(reason) != target {
					return ErrCapabilityChanged
				}
			} else if !profile.NeedsInitialProbe() && (profile.LastObservedAt <= profile.LastProbeAt || !profile.needsProbeStep() || profile.CapabilityProbeTarget(reason) != target) {
				return ErrCapabilityChanged
			}
		case "anomaly", "recovery":
			if !profile.AutoProbe {
				return ErrCapabilityDisabled
			}
		default:
			return ErrCapabilityDisabled
		}
		if profile.ProbeTarget > 0 && target > profile.ProbeTarget {
			return ErrCapabilityChanged
		}
		last := profile.LastProbeAt
		if last == 0 {
			if err := tx.Model(&CapabilityProbe{}).Where("identity_hash = ?", profile.Identity).
				Order("id DESC").Limit(1).Select("started_at").Scan(&last).Error; err != nil {
				return err
			}
		}
		if last > 0 && (now-last)/3600 < int64(settings.CooldownHours) {
			return ErrCapabilityCooldown
		}
		if reason == "anomaly" || reason == "recovery" {
			observed := profile.LastObservedAt > profile.LastProbeAt
			if profile.AutomaticProbeReason(settings, now, observed) != reason || profile.CapabilityProbeTarget(reason) != target {
				return ErrCapabilityChanged
			}
		}
		probe = CapabilityProbe{
			ProfileID: id, ChannelID: profile.ChannelID, Identity: profile.Identity,
			ConfigVersion: version, Reason: reason, Result: "running",
			UpstreamProtocol: route.Protocol, ProbeIngress: route.Ingress, ProtocolSource: route.Source,
			DiagnosticOnly: route.DiagnosticOnly,
			Target:         target, ReservedTokens: tokens, StartedAt: now, TimeoutSeconds: route.TimeoutSeconds,
		}
		if err := profile.checkUpstreamProbe(tx, &probe, route, settings.CooldownHours); err != nil {
			return err
		}
		if route.ControlTokens > 0 && route.ControlTokens <= tokens-target {
			reuse, err := profile.canReuseProbeControl(tx, probe)
			if err != nil {
				return err
			}
			if reuse {
				probe.ReservedTokens -= route.ControlTokens
			}
		}
		total, channelTokens, err := capabilityProbeUsage(tx, now, profile.ChannelID)
		if err != nil {
			return err
		}
		amount := int64(probe.ReservedTokens)
		if settings.DailyTokens < amount || settings.ChannelDailyTokens < amount ||
			total > settings.DailyTokens-amount || channelTokens > settings.ChannelDailyTokens-amount {
			return ErrCapabilityBudget
		}

		if err := checkProbeConcurrency(tx, now, profile.ChannelID, false); err != nil {
			return err
		}
		if err := tx.Create(&probe).Error; err != nil {
			return err
		}
		updates := map[string]any{
			"running_probe_id": probe.ID, "running_until": now + capabilityProbeLeaseSeconds, "last_probe_at": now,
			"probe_route_changed": false,
			"behavior_target":     0, "behavior_pending_at": 0, "behavior_key": "",
		}
		if profile.ProbeMisses > 0 {
			// A later low-frequency recovery check needs new long demand.
			updates["demand_tokens"] = 0
		}
		// A timeout must not let an unrelated short request revive the
		// same recovery signal. A new long success can raise it again.
		if profile.State == "recovery" && profile.FailedTokens > 0 && target >= profile.FailedTokens {
			updates["state"] = "degraded"
		}
		return tx.Model(&profile).Updates(updates).Error
	})
	if err != nil {
		return CapabilityProbe{}, err
	}
	return probe, nil
}

// FinishCapabilityProbe fences late workers with the durable probe ID. A config
// change invalidates the measurement but never erases the cost of the attempt.
func FinishCapabilityProbe(probe CapabilityProbe, edit func(*ChannelCapability)) error {
	return FinishCapabilityProbeContext(context.Background(), probe, edit)
}

func FinishCapabilityProbeContext(ctx context.Context, probe CapabilityProbe, edit func(*ChannelCapability)) error {
	return capabilityWrite(ctx, probe.ProfileID, func(tx *gorm.DB) error {
		var profile ChannelCapability
		if err := lockForUpdate(tx).First(&profile, probe.ProfileID).Error; err != nil {
			return err
		}
		if probe.ID == 0 || profile.RunningProbeID != probe.ID {
			return ErrCapabilityChanged
		}
		var reserved CapabilityProbe
		if err := tx.Where("profile_id = ? AND finished_at = 0", profile.ID).First(&reserved, probe.ID).Error; err != nil {
			return err
		}
		before := profile
		probe.FinishedAt = GetDBTimestampTx(tx)
		if probe.Tokens < 0 {
			probe.Tokens = 0
		}
		if profile.RunningUntil <= probe.FinishedAt {
			probe.Result = "expired"
		} else if reserved.ConfigVersion != profile.ConfigVersion || profile.Locked || profile.ProbeRouteChanged {
			probe.Result = "changed"
		} else if edit != nil {
			edit(&profile)
		}
		if err := tx.Model(&reserved).
			Select("result", "tokens", "finished_at", "instruction", "head", "middle", "tail", "timeout_seconds").
			Updates(&probe).Error; err != nil {
			return err
		}
		charge := probe.Tokens
		if charge == 0 {
			charge = reserved.ReservedTokens
		}
		profile.ProbeCount++
		profile.ProbeTokens = common.SumTokenCountsForStatistics(profile.ProbeTokens, int64(charge))
		if !profile.ProbeRouteChanged {
			profile.LastResult = probe.Result
		}
		profile.ProbeRouteChanged = false
		profile.RunningProbeID = 0
		profile.RunningUntil = 0
		return persistCapabilityChanges(tx, &before, &profile)
	})
}
