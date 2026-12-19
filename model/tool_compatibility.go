package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Keep a missed recheck from turning a learned downgrade into a first probe.
// Retire inactive routes even if their configuration has never been reset.
const toolDowngradeGrace = 30 * 86400

// ToolCompatibility never stores prompts, tool definitions, URLs or credentials.
// While a detector owns the row, ExpiresAt bounds its lease instead of the TTL.
type ToolCompatibility struct {
	CacheKey         string `json:"cache_key" gorm:"type:varchar(64);primaryKey"`
	Strategy         string `json:"strategy" gorm:"type:varchar(16);not null"`
	ProbeID          string `json:"-" gorm:"type:varchar(32);not null"`
	ExpiresAt        int64  `json:"expires_at" gorm:"not null;index"`
	RecheckAfter     int64  `json:"-" gorm:"not null;default:0"`
	RefreshAfter     int64  `json:"-" gorm:"not null;default:0"`
	ChannelID        int    `json:"channel_id" gorm:"index"`
	KeyFingerprint   string `json:"key_fingerprint" gorm:"size:24"`
	UpstreamModel    string `json:"upstream_model" gorm:"size:255"`
	UpstreamProtocol string `json:"upstream_protocol" gorm:"size:16"`
	Stream           bool   `json:"stream"`
	ContextFloor     int    `json:"context_floor"`
	Failures         int    `json:"failures"`
	LastFailure      string `json:"last_failure" gorm:"size:24"`
	ObservedAt       int64  `json:"observed_at"`
	Locked           bool   `json:"locked"`
	DegradedAt       int64  `json:"degraded_at"`
	Recoveries       int    `json:"recoveries"`
	// Derived at read time from the latest observation. Trials never replace
	// the stored route strategy or renew themselves through prompt deliveries.
	ForcedTrialStrategy string `json:"forced_trial_strategy,omitempty" gorm:"-"`
	ForcedTrialUntil    int64  `json:"forced_trial_until,omitempty" gorm:"-"`
}

// ScheduleChannelToolCheck advances one shared deadline for all of a
// channel's models, credentials and stream modes. The column is read-only
// on Channel so a stale channel edit or clone cannot reset the schedule.
func ScheduleChannelToolCheck(ctx context.Context, channelID int, expected, next int64) (bool, error) {
	if DB == nil {
		return false, gorm.ErrInvalidDB
	}
	if channelID <= 0 || next <= expected {
		return false, nil
	}
	db := DB.WithContext(ctx).Table(DB.NamingStrategy.TableName("Channel")).
		Where("id = ? AND status = ?", channelID, common.ChannelStatusEnabled)
	if expected == 0 {
		db = db.Where("next_tool_check_at IS NULL OR next_tool_check_at = 0")
	} else {
		db = db.Where("next_tool_check_at = ?", expected)
	}
	result := db.UpdateColumn("next_tool_check_at", next)
	return result.RowsAffected == 1, result.Error
}

// GetToolCompatibility returns a zero value on a cache miss.
func GetToolCompatibility(ctx context.Context, key string) (ToolCompatibility, error) {
	var entry ToolCompatibility
	if DB == nil {
		return entry, gorm.ErrInvalidDB
	}
	err := DB.WithContext(ctx).Where("cache_key = ?", key).Limit(1).Find(&entry).Error
	return entry, err
}

func (entry ToolCompatibility) retainsDowngrade(now int64) bool {
	return entry.DegradedAt > 0 && entry.ContextFloor == 0 && entry.ProbeID == "" &&
		entry.ExpiresAt >= now-toolDowngradeGrace && (entry.Strategy == "prompt" || entry.Strategy == "repair")
}

// LookupToolCompatibility renews a missed recovery check on actual use, even
// when no detector can run. Long segments learn again from real traffic.
func LookupToolCompatibility(ctx context.Context, key string, now int64) (ToolCompatibility, error) {
	entry, err := GetToolCompatibility(ctx, key)
	if err != nil || entry.ExpiresAt > now || !entry.retainsDowngrade(now) {
		return entry, err
	}
	saved := DB.WithContext(ctx).Model(&ToolCompatibility{}).
		Where("cache_key = ? AND expires_at = ? AND strategy = ? AND probe_id = '' AND degraded_at = ?", key, entry.ExpiresAt, entry.Strategy, entry.DegradedAt).
		Update("expires_at", now+86400)
	if saved.Error != nil {
		return ToolCompatibility{}, saved.Error
	}
	if saved.RowsAffected == 0 {
		// Another worker renewed, reset or locked this route during lookup.
		return GetToolCompatibility(ctx, key)
	}
	entry.ExpiresAt = now + 86400
	return entry, nil
}

// GetOrClaimToolCompatibility returns a cached strategy, a new probe ID, or
// two empty strings when another instance is already probing this upstream.
// The conditional update commits before the caller contacts the upstream.
func GetOrClaimToolCompatibility(ctx context.Context, key string, now, leaseUntil int64) (strategy, probeID string, err error) {
	entry, err := LookupToolCompatibility(ctx, key, now)
	if err != nil {
		return "", "", err
	}
	if entry.ExpiresAt > now {
		return entry.Strategy, "", nil
	}
	db := DB.WithContext(ctx)
	if entry.CacheKey == "" {
		// MySQL's affected-row count for a conflicting insert depends on
		// connection options. Always acquire ownership with the update below.
		err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&ToolCompatibility{CacheKey: key}).Error
		if err != nil {
			return "", "", err
		}
	}
	id := common.GetUUID()
	claimed := db.Model(&ToolCompatibility{}).Where("cache_key = ? AND expires_at <= ?", key, now).
		Updates(map[string]any{"probe_id": id, "strategy": "", "expires_at": leaseUntil, "refresh_after": 0, "degraded_at": 0, "recoveries": 0})
	if claimed.Error != nil || claimed.RowsAffected == 0 {
		return "", "", claimed.Error
	}
	return "", id, nil
}

func FinishToolProbe(ctx context.Context, key, probeID, strategy string, expiresAt int64) error {
	if DB == nil {
		return gorm.ErrInvalidDB
	}
	saved := DB.WithContext(ctx).Model(&ToolCompatibility{}).
		Where("cache_key = ? AND probe_id = ? AND probe_id <> ''", key, probeID).
		Updates(map[string]any{"probe_id": "", "strategy": strategy, "expires_at": expiresAt, "refresh_after": 0})
	if saved.Error == nil && saved.RowsAffected == 0 {
		return errors.New("tool compatibility probe lease lost")
	}
	return saved.Error
}

// Expire a failed strategy immediately once. If the next probe succeeds but
// actual calls keep failing, expire the new result at the end of the same
// cooldown. A late response must not cancel a lease or extend the cooldown.
func InvalidateToolCompatibility(ctx context.Context, key, expected string, now, recheckAfter int64) error {
	entry, err := GetToolCompatibility(ctx, key)
	if err != nil || entry.Locked || entry.Strategy != expected || entry.ProbeID != "" || entry.ExpiresAt <= now {
		return err
	}
	expiresAt := now
	if entry.RecheckAfter > now {
		if entry.ExpiresAt <= entry.RecheckAfter {
			return nil
		}
		expiresAt, recheckAfter = entry.RecheckAfter, entry.RecheckAfter
	}
	// A concurrent refresh can renew the same strategy between the read and
	// this update. An actual failure still wins, but can only shorten its TTL.
	return DB.WithContext(ctx).Model(&ToolCompatibility{}).
		Where("locked IS NULL OR locked = ?", false).
		Where("cache_key = ? AND strategy = ? AND probe_id = '' AND expires_at > ? AND recheck_after = ?", key, expected, expiresAt, entry.RecheckAfter).
		Updates(map[string]any{"expires_at": expiresAt, "recheck_after": recheckAfter, "refresh_after": 0}).Error
}

// ClaimToolCompatibilityRefresh leaves the current strategy readable. The
// cooldown timestamp also identifies the owner and fences late completions.
func ClaimToolCompatibilityRefresh(ctx context.Context, key, strategy string, expiresAt, now, refreshAfter int64) (bool, error) {
	if DB == nil {
		return false, gorm.ErrInvalidDB
	}
	if strategy == "" || expiresAt <= now || refreshAfter <= now {
		return false, nil
	}
	claimed := DB.WithContext(ctx).Model(&ToolCompatibility{}).
		Where("locked IS NULL OR locked = ?", false).
		Where("cache_key = ? AND strategy = ? AND expires_at = ? AND probe_id = ''", key, strategy, expiresAt).
		Where("recheck_after <= ? AND refresh_after <= ?", now, now).
		Update("refresh_after", refreshAfter)
	return claimed.RowsAffected == 1, claimed.Error
}

// FinishToolCompatibilityRefresh publishes only while both the cached result
// and the refresh lease are valid. A foreground failure clears the lease.
func FinishToolCompatibilityRefresh(ctx context.Context, key, strategy string, expiresAt, refreshAfter int64, newStrategy string, newExpiresAt int64) (bool, error) {
	if DB == nil {
		return false, gorm.ErrInvalidDB
	}
	now := common.GetTimestamp()
	if strategy == "" || newStrategy == "" || expiresAt <= now || refreshAfter <= now || newExpiresAt <= now {
		return false, nil
	}
	updates := map[string]any{"strategy": newStrategy, "expires_at": newExpiresAt, "refresh_after": 0}
	if strategy != "native" && newStrategy == "native" {
		// A single short success must not erase a persistent downgrade.
		entry, err := GetToolCompatibility(ctx, key)
		if err != nil {
			return false, err
		}
		if entry.DegradedAt > 0 {
			if entry.Recoveries == 0 {
				updates["strategy"] = strategy
				updates["recoveries"] = 1
				updates["recheck_after"] = now + 86400
			} else {
				updates["recoveries"], updates["degraded_at"], updates["failures"] = 0, 0, 0
			}
		}
	} else if newStrategy != "native" {
		updates["recoveries"] = 0
		updates["recheck_after"] = gorm.Expr("CASE WHEN degraded_at > 0 THEN ? ELSE recheck_after END", now+86400)
	}
	saved := DB.WithContext(ctx).Model(&ToolCompatibility{}).
		Where("cache_key = ? AND strategy = ? AND expires_at = ? AND probe_id = ''", key, strategy, expiresAt).
		Where("recheck_after <= ? AND refresh_after = ?", now, refreshAfter).
		Updates(updates)
	return saved.RowsAffected == 1, saved.Error
}

// PruneToolCompatibility deletes one bounded batch. Rechecking expiry on the
// delete protects a lease or result refreshed since the initial selection.
func PruneToolCompatibility(ctx context.Context, before int64) error {
	if DB == nil {
		return gorm.ErrInvalidDB
	}
	db := DB.WithContext(ctx)
	var keys []string
	err := db.Model(&ToolCompatibility{}).Where("expires_at < ?", before).
		Where("degraded_at IS NULL OR degraded_at = 0 OR expires_at < ?", before-toolDowngradeGrace).
		Order("expires_at").Limit(128).Pluck("cache_key", &keys).Error
	if err != nil || len(keys) == 0 {
		return err
	}
	return db.Where("cache_key IN ? AND expires_at < ?", keys, before).Delete(&ToolCompatibility{}).Error
}
