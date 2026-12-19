package model

import (
	"context"
	"errors"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const MaxGeminiDefaultProfiles = 4096

func ListGeminiCapabilityChannels(ctx context.Context, afterID, limit int) ([]*Channel, error) {
	if ctx.Err() != nil || limit <= 0 {
		return nil, ctx.Err()
	}
	var channels []*Channel
	err := DB.WithContext(ctx).
		Where("id > ? AND type = ? AND status = ?", afterID, constant.ChannelTypeGemini, common.ChannelStatusEnabled).
		Order("id ASC").Limit(limit).Find(&channels).Error
	return channels, err
}

// Only discovery may see deletion markers. Read just enough identity and
// binding metadata to deduplicate candidates and locate newly created rows.
func GeminiCapabilityRegistrations(ctx context.Context, ids []int) ([]ChannelCapability, error) {
	if ctx.Err() != nil || len(ids) == 0 {
		return nil, ctx.Err()
	}
	var rows []ChannelCapability
	err := DB.WithContext(ctx).Unscoped().Where("channel_id IN ?", ids).
		Select("id", "identity_hash", "channel_id", "model", "protocol", "key_fingerprint",
			"config_version", "route_hash", "gemini_default", "deleted_at").Find(&rows).Error
	return rows, err
}

// EnsureGeminiCapabilities is called with a small batch of bound profiles.
// The normal repeat scan is read-only. Keep the unique constraint as the
// final arbiter when another node or an administrator writes concurrently.
func EnsureGeminiCapabilities(ctx context.Context, profiles []ChannelCapability) error {
	if ctx.Err() != nil || len(profiles) == 0 {
		return ctx.Err()
	}
	db := DB.WithContext(ctx)
	var saved CapabilitySettings
	res := db.Limit(1).Find(&saved, 1)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 && (!saved.Enabled || saved.GeminiDefaults != nil && !*saved.GeminiDefaults) {
		return nil
	}
	identities := make([]string, 0, len(profiles))
	ids := make([]int, 0, len(profiles))
	pending := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		if p.ChannelID <= 0 || p.Identity == "" || pending[p.Identity] {
			continue
		}
		pending[p.Identity] = true
		identities = append(identities, p.Identity)
		ids = append(ids, p.ChannelID)
	}
	if len(pending) == 0 {
		return nil
	}
	var existing []string
	if err := db.Unscoped().Model(&ChannelCapability{}).
		Where("identity_hash IN ?", identities).Pluck("identity_hash", &existing).Error; err != nil {
		return err
	}
	for _, identity := range existing {
		delete(pending, identity)
	}
	if len(pending) == 0 {
		return nil
	}

	// Roll back any provisional settings if no eligible registration was
	// created. In particular, a stale discovery page cannot turn on probes.
	noNewProfiles := errors.New("no new Gemini capability profiles")
	err := capabilityWrite(ctx, 0, func(tx *gorm.DB) error {
		if res.RowsAffected == 0 {
			settings := DefaultCapabilitySettings()
			defaults := true
			settings.GeminiOnly, settings.ProbesEnabled, settings.GeminiDefaults = true, true, &defaults
			settings.DailyTokens, settings.ChannelDailyTokens = 65536, 16384
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&settings).Error; err != nil {
				return err
			}
		}
		var settings CapabilitySettings
		if err := lockForUpdate(tx).Limit(1).Find(&settings, 1).Error; err != nil {
			return err
		}
		if !settings.Enabled || settings.GeminiDefaults != nil && !*settings.GeminiDefaults {
			return noNewProfiles
		}
		var count int64
		if err := tx.Model(&ChannelCapability{}).Where("gemini_default = ?", true).Count(&count).Error; err != nil {
			return err
		}
		if count >= MaxGeminiDefaultProfiles {
			return noNewProfiles
		}
		var enabled []int
		if err := lockForUpdate(tx).Model(&Channel{}).
			Where("id IN ? AND type = ? AND status = ?", ids, constant.ChannelTypeGemini, common.ChannelStatusEnabled).
			Pluck("id", &enabled).Error; err != nil {
			return err
		}
		batch := make([]ChannelCapability, 0, len(pending))
		for _, p := range profiles {
			if !pending[p.Identity] || !slices.Contains(enabled, p.ChannelID) {
				continue
			}
			delete(pending, p.Identity)
			p.ID, p.DeletedAt, p.GeminiDefault = 0, gorm.DeletedAt{}, true
			batch = append(batch, p)
			if count+int64(len(batch)) == MaxGeminiDefaultProfiles {
				break
			}
		}
		if len(batch) == 0 {
			return noNewProfiles
		}
		// Stay within the bind-variable limit of older SQLite builds.
		created := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "identity_hash"}},
			DoNothing: true,
		}).CreateInBatches(&batch, 10)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected == 0 {
			return noNewProfiles
		}
		return nil
	})
	if errors.Is(err, noNewProfiles) {
		return nil
	}
	return err
}

// Administrators take ownership (GeminiDefault=false) on the first edit.
// Normalize untouched v0.5.33 defaults on read, without a table-wide write or
// re-enabling probes for anyone who opted out. Existing evidence is retained.
func (p *ChannelCapability) AfterFind(_ *gorm.DB) error {
	if p.GeminiDefault && !p.Locked && p.Strategy == "monitor" {
		p.Strategy = "auto"
		if p.ProbeTarget == 8192 {
			p.ProbeTarget = GeminiProbeTarget
		}
	}
	return nil
}

// Fits the original 16K channel budget, including the short control sample,
// tokenizer margin and both output reservations on an unmodified route.
const GeminiProbeTarget = 11264
