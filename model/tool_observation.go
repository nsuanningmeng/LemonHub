package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A single conclusive failure on a required turn is sufficient to try a
// temporary fallback on another required turn. Ordinary and strict requests
// continue using the persisted strategy. Recompute the deadline on cache hits.
func (row ToolCompatibility) ForcedToolTrial(now int64) (string, int64) {
	until := min(row.ExpiresAt, row.ObservedAt+15*60)
	if row.Locked || row.Failures != 1 || row.ObservedAt > now || until <= now ||
		row.Strategy != "native" && row.Strategy != "unknown" {
		return "", 0
	}
	switch row.LastFailure {
	case "text_call":
		return "repair", until
	case "missing_required":
		return "prompt", until
	default:
		return "", 0
	}
}

func ListChannelToolStrategies(ctx context.Context, channelID int) ([]ToolCompatibility, error) {
	rows := make([]ToolCompatibility, 0)
	// Locked routes stop receiving observations. Keep them accessible ahead
	// of active routes, treating a pre-upgrade NULL as unlocked on every DB.
	err := DB.WithContext(ctx).Where("channel_id = ?", channelID).
		Order("CASE WHEN locked THEN 0 ELSE 1 END, observed_at DESC, cache_key").Limit(128).Find(&rows).Error
	now := time.Now().Unix()
	for i := range rows {
		rows[i].ForcedTrialStrategy, rows[i].ForcedTrialUntil = rows[i].ForcedToolTrial(now)
	}
	return rows, err
}

// Older clients omit both expectations. New clients submit the two values
// shown in the dialog, including an empty strategy and an unlocked state.
type ToolStrategyEdit struct {
	CacheKey         string  `json:"cache_key"`
	Strategy         string  `json:"strategy"`
	ExpectedStrategy *string `json:"expected_strategy"`
	ExpectedLocked   *bool   `json:"expected_locked"`
}

// An administrator update also fences in-flight refresh and detector owners.
func SetChannelToolStrategy(ctx context.Context, channelID int, edit ToolStrategyEdit) error {
	if channelID <= 0 || edit.CacheKey == "" {
		return gorm.ErrRecordNotFound
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row ToolCompatibility
		if err := lockForUpdate(tx).Where("channel_id = ? AND cache_key = ?", channelID, edit.CacheKey).Take(&row).Error; err != nil {
			return err
		}
		if (edit.ExpectedStrategy != nil && *edit.ExpectedStrategy != row.Strategy) ||
			(edit.ExpectedLocked != nil && *edit.ExpectedLocked != row.Locked) {
			return ErrToolProbeChanged
		}
		// Fence current probe owners without waiving the interval between
		// recovery checks when the administrator resumes automatic learning.
		updates := map[string]any{"probe_id": "", "refresh_after": 0}
		switch edit.Strategy {
		case "reset":
			return tx.Delete(&row).Error
		case "auto":
			if !row.Locked {
				return nil
			}
			updates["locked"] = false
			updates["expires_at"] = time.Now().Unix() + 7*86400
		case "native", "prompt", "repair":
			updates["locked"] = true
			updates["strategy"] = edit.Strategy
			updates["expires_at"] = int64(253402300799) // Only an explicit unlock can expire it.
		default:
			return errors.New("invalid tool strategy")
		}
		return tx.Model(&row).Updates(updates).Error
	})
}

// Attach only the public route metadata to a detector's existing lease.
func BindToolTarget(ctx context.Context, target ToolCompatibility) error {
	if DB == nil {
		return gorm.ErrInvalidDB
	}
	return DB.WithContext(ctx).Model(&ToolCompatibility{}).Where("cache_key = ? AND (channel_id IS NULL OR channel_id = 0)", target.CacheKey).
		Updates(map[string]any{"channel_id": target.ChannelID, "key_fingerprint": target.KeyFingerprint, "upstream_model": target.UpstreamModel, "upstream_protocol": target.UpstreamProtocol, "stream": target.Stream, "context_floor": target.ContextFloor, "observed_at": time.Now().Unix()}).Error
}

// RecordToolObservation never waits for a probe and cannot override an
// administrator lock.
func RecordToolObservation(ctx context.Context, target ToolCompatibility, expected, reason string, now int64) error {
	if DB == nil {
		return gorm.ErrInvalidDB
	}
	if target.ChannelID <= 0 || target.CacheKey == "" {
		return nil
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&target).Error; err != nil {
			return err
		}
		var current ToolCompatibility
		if err := lockForUpdate(tx).Where("cache_key = ?", target.CacheKey).Take(&current).Error; err != nil {
			return err
		}
		if expected == "" || expected == "unknown" {
			expected = "native"
		}
		retained := current.retainsDowngrade(now)
		if current.Locked || (current.ExpiresAt > now || retained) && current.Strategy != "" && current.Strategy != "unknown" && current.Strategy != expected {
			return nil
		}
		updates := map[string]any{"channel_id": target.ChannelID, "key_fingerprint": target.KeyFingerprint, "upstream_model": target.UpstreamModel, "upstream_protocol": target.UpstreamProtocol, "stream": target.Stream, "context_floor": target.ContextFloor, "observed_at": now}
		if current.ExpiresAt <= now && !retained && current.DegradedAt > 0 {
			updates["degraded_at"], updates["recoveries"] = 0, 0
		}
		if current.ExpiresAt <= now && !retained || current.Strategy == "unknown" || current.Strategy == "" {
			// A cold automatic challenge cannot verify mandatory calls. Fence
			// its owner immediately on clear evidence to avoid spending another
			// challenge and losing the trial to an inconclusive result.
			if reason == "" {
				updates["strategy"], updates["expires_at"], updates["probe_id"] = expected, now+7*86400, ""
			} else if current.ProbeID == "" || current.ExpiresAt <= now || reason == "missing_required" || reason == "text_call" {
				updates["strategy"], updates["expires_at"], updates["probe_id"] = "unknown", now+3600, ""
			}
		}
		if reason == "" {
			updates["failures"] = 0
		} else {
			count := 1
			if current.ObservedAt >= now-86400 {
				count = min(current.Failures+1, 100)
			}
			updates["failures"], updates["last_failure"], updates["refresh_after"], updates["recoveries"] = count, reason, 0, 0
			if count >= 2 && expected != "prompt" {
				fallback := "prompt"
				if reason == "text_call" && current.LastFailure == reason && expected == "native" {
					fallback = "repair"
				}
				updates["strategy"], updates["degraded_at"] = fallback, now
				updates["recheck_after"], updates["probe_id"], updates["expires_at"] = now+86400, "", now+7*86400
			}
		}
		return tx.Model(&current).Updates(updates).Error
	})
}
