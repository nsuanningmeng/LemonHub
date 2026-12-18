package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func (channel *Channel) BeforeCreate(_ *gorm.DB) error {
	if channel.ContentRiskEnabled == nil {
		enabled := true
		channel.ContentRiskEnabled = &enabled
	}
	return nil
}

// Channels are shared by all sites. A policy ID on a channel references
// the authenticated site's own published policy, never another site's keys.
func RiskChannel(ctx context.Context, _ int, channelID int) (bool, string, error) {
	var channel Channel
	err := DB.WithContext(ctx).Select("content_risk_enabled", "content_risk_policy").Where("id = ?", channelID).Take(&channel).Error
	if err != nil {
		return false, "", err
	}
	var policy string
	if channel.ContentRiskPolicy != nil {
		policy = *channel.ContentRiskPolicy
	}
	return channel.ContentRiskEnabled != nil && *channel.ContentRiskEnabled, policy, nil
}

func ValidateRiskChannelPolicy(ctx context.Context, policy *string) error {
	if policy == nil || *policy == "" {
		return nil
	}
	cfg, err := GetRiskConfig(ctx, 0)
	if err != nil {
		return ErrRiskInvalid
	}
	if _, ok := cfg.Policy(*policy); !ok || len(*policy) > 128 {
		return errors.Join(ErrRiskInvalid, errors.New("unknown content review policy"))
	}
	return nil
}

type RiskChannelChange struct {
	IDs     []int   `json:"ids"`
	Legacy  bool    `json:"legacy"`
	Enabled *bool   `json:"content_risk_enabled"`
	Policy  *string `json:"content_risk_policy"`
}

func SetRiskChannels(ctx context.Context, actorID int, change RiskChannelChange) (int64, error) {
	if actorID <= 0 || change.Enabled == nil && change.Policy == nil || change.Legacy == (len(change.IDs) > 0) || len(change.IDs) > 500 {
		return 0, ErrRiskInvalid
	}
	if err := ValidateRiskChannelPolicy(ctx, change.Policy); err != nil {
		return 0, err
	}
	updates := map[string]any{}
	if change.Enabled != nil {
		updates["content_risk_enabled"] = *change.Enabled
	}
	if change.Policy != nil {
		updates["content_risk_policy"] = *change.Policy
	}
	var count int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		before := "legacy"
		if !change.Legacy {
			var channels []struct {
				ID                 int     `json:"id"`
				ContentRiskEnabled *bool   `json:"enabled"`
				ContentRiskPolicy  *string `json:"policy"`
			}
			if err := lockForUpdate(tx).Model(&Channel{}).Select("id", "content_risk_enabled", "content_risk_policy").
				Where("id IN ?", change.IDs).Order("id").Find(&channels).Error; err != nil {
				return err
			}
			if len(channels) != len(change.IDs) {
				return ErrRiskConflict
			}
			raw, err := common.Marshal(channels)
			if err != nil {
				return err
			}
			before = string(raw)
		}
		query := tx.Model(&Channel{})
		if change.Legacy {
			query = query.Where("content_risk_enabled IS NULL")
		} else {
			query = query.Where("id IN ?", change.IDs)
		}
		result := query.Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		count = result.RowsAffected
		after, err := common.Marshal(change)
		if err != nil {
			return err
		}
		return tx.Create(&RiskConfigAudit{ActorID: actorID, Action: "channels", Before: before, After: string(after), Reason: fmt.Sprintf("%d updated", count)}).Error
	})
	if err == nil {
		_ = InitChannelCache()
	}
	return count, err
}
