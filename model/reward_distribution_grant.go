package model

import (
	"context"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const rewardGrantBatchSize = 25

func grantRewardDistributionCandidates(ctx context.Context, campaignID int, userIDs []int, now func() int64) error {
	// Keep user locks short and reward inserts within SQLite parameter limits.
	// Commit independently: replay skips completed chunks after interruption.
	slices.Sort(userIDs)
	for ids := range slices.Chunk(userIDs, rewardGrantBatchSize) {
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var candidates []RewardDistributionCandidate
			if err := lockForUpdate(tx).Where("campaign_id = ? AND user_id IN ?", campaignID, ids).
				Order("user_id").Find(&candidates).Error; err != nil {
				return err
			}
			if len(candidates) != len(ids) {
				// A missing durable candidate must not advance the cursor or ACK.
				return gorm.ErrRecordNotFound
			}
			var campaign RewardCampaign
			if err := lockForUpdate(tx).First(&campaign, campaignID).Error; err != nil {
				return err
			}
			if !campaign.Continuous || now() < campaign.StartTime {
				return nil
			}
			eligible, err := eligibleRewardUsers(tx, campaign, candidates, now())
			if err != nil || len(eligible) == 0 {
				return err
			}
			return issueContinuousRewards(tx, campaign, eligible, now())
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func issueContinuousRewards(tx *gorm.DB, campaign RewardCampaign, eligible []int, grantedAt int64) error {
	// The ledger is authoritative even if an older candidate is
	// missing its grant marker. Repair it without counting it twice.
	var existing []UserReward
	if err := tx.Select("user_id, created_at").Where("campaign_id = ? AND user_id IN ?", campaign.Id, eligible).
		Find(&existing).Error; err != nil {
		return err
	}
	issued := make(map[int]bool, len(existing))
	for _, reward := range existing {
		issued[reward.UserID] = true
		if err := tx.Model(&RewardDistributionCandidate{}).Where("campaign_id = ? AND user_id = ?", campaign.Id, reward.UserID).
			Update("granted_at", reward.CreatedAt).Error; err != nil {
			return err
		}
	}
	eligible = slices.DeleteFunc(eligible, func(id int) bool { return issued[id] })
	if len(eligible) == 0 {
		return nil
	}
	rewards := make([]UserReward, 0, len(eligible))
	for _, id := range eligible {
		rewards = append(rewards, UserReward{
			CampaignID: campaign.Id, UserID: id, Title: campaign.Title, Description: campaign.Description,
			Type: campaign.Type, MinQuota: campaign.MinQuota, MaxQuota: campaign.MaxQuota,
			Status: RewardStatusPending, CreatedAt: grantedAt,
			ExpiresAt: grantedAt + int64(campaign.ExpiresInDays)*86400,
		})
	}
	if err := tx.Create(&rewards).Error; err != nil {
		return err
	}
	if err := tx.Model(&campaign).UpdateColumn("recipient_count", gorm.Expr("recipient_count + ?", len(rewards))).Error; err != nil {
		return err
	}
	return tx.Model(&RewardDistributionCandidate{}).Where("campaign_id = ? AND user_id IN ?", campaign.Id, eligible).
		Update("granted_at", grantedAt).Error
}

// Lock active main-site accounts in a consistent order. Orders can be refunded
// after evidence was recorded, so verify them after acquiring the user locks.
func eligibleRewardUsers(tx *gorm.DB, campaign RewardCampaign, candidates []RewardDistributionCandidate, checkedAt int64) ([]int, error) {
	var ids, checkOrders []int
	for _, candidate := range candidates {
		if candidate.GrantedAt != 0 {
			continue
		}
		usage := candidate.HasUsage && candidate.UsageOccurredAt <= checkedAt
		topup := candidate.HasTopup && candidate.TopupOccurredAt <= checkedAt
		if usage && (campaign.Audience == "usage" || campaign.Audience == "either") {
			ids = append(ids, candidate.UserID)
		} else if topup && (campaign.Audience == "topup" || campaign.Audience == "either" || (campaign.Audience == "both" && usage)) {
			ids = append(ids, candidate.UserID)
			checkOrders = append(checkOrders, candidate.UserID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// Restrict the locking read to primary keys. Filtering by site in SQL
	// could select a secondary index and lock unrelated accounts.
	var users []struct {
		Id     int
		SiteId *int
		Status int
	}
	if err := lockForUpdate(tx).Model(&User{}).Select("id, site_id, status").Where("id IN ?", ids).
		Order("id").Find(&users).Error; err != nil {
		return nil, err
	}
	active := make([]int, 0, len(users))
	for _, user := range users {
		if user.SiteId != nil && *user.SiteId == 0 && user.Status == common.UserStatusEnabled {
			active = append(active, user.Id)
		}
	}
	if len(checkOrders) == 0 || len(active) == 0 {
		return active, nil
	}
	var paid []int
	if err := tx.Model(&TopUp{}).Distinct("user_id").
		Where("user_id IN ? AND site_id = ? AND status = ? AND clawed_back_quota = 0", checkOrders, 0, common.TopUpStatusSuccess).
		Where("complete_time >= ? AND complete_time < ? AND complete_time <= ?", campaign.StartTime, campaign.EndTime, checkedAt).
		Pluck("user_id", &paid).Error; err != nil {
		return nil, err
	}
	return slices.DeleteFunc(active, func(id int) bool {
		return slices.Contains(checkOrders, id) && !slices.Contains(paid, id)
	}), nil
}
