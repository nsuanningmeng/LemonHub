package model

import (
	"context"
	"encoding/hex"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// The caller holds the singleton settings row lock. Bound the number of paid
// jobs as well as tokens, including providers billing per call. Each job sends
// at most two synthetic requests. Keep expired leases charged until UTC reset.
func checkProbeConcurrency(tx *gorm.DB, now int64, channelID int, tool bool) error {
	var rows []CapabilityProbe
	midnight := now - now%86400
	if err := tx.Select("channel_id", "started_at", "finished_at", "reason").Where("started_at >= ?", min(midnight, now-capabilityProbeLeaseSeconds)).Order("started_at DESC").Limit(129).Find(&rows).Error; err != nil {
		return err
	}
	// The lease may cross midnight. More than two days of admitted jobs
	// indicates legacy traffic which cannot safely be treated as idle.
	if len(rows) > 128 {
		return ErrCapabilityBudget
	}
	var active, daily, channelDaily int
	for _, row := range rows {
		if row.StartedAt >= midnight {
			daily++
			if row.ChannelID == channelID {
				channelDaily++
			}
		}
		if row.FinishedAt != 0 || row.StartedAt <= now-capabilityProbeLeaseSeconds {
			continue
		}
		active++
		if row.ChannelID == channelID && (tool || row.Reason == "tool") {
			return ErrCapabilityRunning
		}
	}
	if active >= 4 {
		return ErrCapabilityRunning
	}
	if daily >= 64 || channelDaily >= 8 {
		return ErrCapabilityBudget
	}
	return nil
}

func activeToolProbeSettings(tx *gorm.DB, channelID int) (CapabilitySettings, error) {
	var settings CapabilitySettings
	if err := lockForUpdate(tx).Limit(1).Find(&settings, 1).Error; err != nil {
		return settings, err
	}
	if !settings.Enabled || !settings.ProbesEnabled {
		return settings, ErrCapabilityDisabled
	}
	// A detached validation can outlive a channel edit or deletion.
	var ch Channel
	res := lockForUpdate(tx).Select("id", "type", "setting").Where("id = ? AND status = ?", channelID, common.ChannelStatusEnabled).Limit(1).Find(&ch)
	if res.Error != nil {
		return settings, res.Error
	}
	if res.RowsAffected == 0 || settings.GeminiOnly && ch.Type != constant.ChannelTypeGemini {
		return settings, ErrCapabilityDisabled
	}
	channelSetting := ch.GetSetting()
	if !channelSetting.ToolCallCompatibilityEnabled || channelSetting.PassThroughBodyEnabled {
		return settings, ErrCapabilityDisabled
	}
	return settings, nil
}

// Tool and context probes share admission and the daily ledger. The tool
// strategy lease is a separate fence against applying a stale result.
func ReserveToolProbe(ctx context.Context, channelID int, cacheKey, protocol string, tokens, timeoutSeconds int) (CapabilityProbe, error) {
	if channelID <= 0 || len(cacheKey) == 0 || len(cacheKey) > 256 || len(protocol) > 16 || tokens <= 0 || tokens > 100000000 || timeoutSeconds < 1 || timeoutSeconds > 300 {
		return CapabilityProbe{}, ErrCapabilityChanged
	}
	digest := hex.EncodeToString(common.Sha256Raw([]byte("tool/" + cacheKey)))
	var probe CapabilityProbe
	err := capabilityWrite(ctx, 0, func(tx *gorm.DB) error {
		settings, err := activeToolProbeSettings(tx, channelID)
		if err != nil {
			return err
		}
		now := GetDBTimestampTx(tx)
		if err := checkProbeConcurrency(tx, now, channelID, true); err != nil {
			return err
		}
		total, channelTokens, err := capabilityProbeUsage(tx, now, channelID)
		if err != nil {
			return err
		}
		amount := int64(tokens)
		if settings.DailyTokens < amount || settings.ChannelDailyTokens < amount || total > settings.DailyTokens-amount || channelTokens > settings.ChannelDailyTokens-amount {
			return ErrCapabilityBudget
		}
		// A cold detector can outlive its cache entry. Consult the durable
		// ledger so multiple instances observe the same outage and output caps.
		var recent []CapabilityProbe
		if err := tx.Select("started_at", "result").Where("upstream_hash = ?", digest).
			Order("started_at DESC, id DESC").Limit(3).Find(&recent).Error; err != nil {
			return err
		}
		if len(recent) > 0 {
			cooldown := int64(max(settings.CooldownHours, 1)) * 3600
			failures := 0
			for _, previous := range recent {
				if recent[0].StartedAt-previous.StartedAt <= 7*86400 && (previous.Result == "timeout" || previous.Result == "unknown" || previous.Result == "running") {
					failures++
				}
			}
			if recent[0].Result == "output_overrun" || failures == 3 {
				cooldown = max(cooldown, 7*86400)
			}
			if recent[0].StartedAt > now-cooldown {
				return ErrCapabilityCooldown
			}
		}
		probe = CapabilityProbe{ChannelID: channelID, UpstreamHash: digest, Reason: "tool", Result: "running", UpstreamProtocol: protocol, ReservedTokens: tokens, TimeoutSeconds: timeoutSeconds, StartedAt: now}
		return tx.Create(&probe).Error
	})
	if err != nil {
		return CapabilityProbe{}, err
	}
	return probe, nil
}

// The prompt fallback is already reserved but must not spend yesterday's
// budget, ignore a new lock, or outlive a superseded detector. No lock is
// held across either upstream request.
func CanContinueToolProbe(ctx context.Context, probe CapabilityProbe, owner ToolCompatibility) bool {
	if ctx.Err() != nil || probe.ID == 0 || owner.CacheKey == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		settings, err := activeToolProbeSettings(tx, probe.ChannelID)
		if err != nil {
			return err
		}
		now := GetDBTimestampTx(tx)
		if now/86400 != probe.StartedAt/86400 || now >= probe.StartedAt+int64(probe.TimeoutSeconds) {
			return ErrCapabilityChanged
		}
		total, channel, err := capabilityProbeUsage(tx, now, probe.ChannelID)
		if err != nil {
			return err
		}
		if total > settings.DailyTokens || channel > settings.ChannelDailyTokens {
			return ErrCapabilityBudget
		}
		var current ToolCompatibility
		res := tx.Where("cache_key = ? AND channel_id = ?", owner.CacheKey, probe.ChannelID).Limit(1).Find(&current)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 || current.Locked || current.ProbeID != owner.ProbeID || current.RefreshAfter != owner.RefreshAfter {
			return ErrCapabilityChanged
		}
		return nil
	}) == nil
}

func FinishToolProbeBudget(probe CapabilityProbe, result string, tokens int) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	switch result {
	case "native", "prompt", "repair", "timeout", "output_overrun", "unknown":
	default:
		result = "unknown"
	}
	// Missing usage keeps the full reservation, including on crashes. A late
	// worker cannot overwrite a completed ledger entry.
	db := DB.WithContext(ctx)
	res := db.Model(&CapabilityProbe{}).Where("id = ? AND reason = ? AND finished_at = 0", probe.ID, "tool").
		Updates(map[string]any{"finished_at": GetDBTimestampTx(db), "tokens": max(0, tokens), "result": result})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrCapabilityChanged
	}
	return nil
}
