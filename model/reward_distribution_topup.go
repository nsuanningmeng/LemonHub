package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
)

// Both old and new workers interpret (topup_cursor_id, topup_upper_id] as
// unprocessed history. Work down from the high end so recent orders don't
// wait behind years of older ones. IDs do not imply payment time, so check
// each page in full and keep late completions on the durable event path.
func backfillRewardTopups(ctx context.Context, campaign RewardCampaign, state RewardDistributionState, limit int) error {
	var rows []TopUp
	if err := DB.WithContext(ctx).Select("id, user_id, site_id, status, clawed_back_quota, complete_time").
		Where("id > ? AND id <= ?", state.TopupCursorID, state.TopupUpperID).
		Order("id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return err
	}
	evidence := make(rewardEvidence, len(rows))
	for _, row := range rows {
		if row.SiteId == 0 && row.UserId > 0 && row.Status == common.TopUpStatusSuccess && row.ClawedBackQuota == 0 && row.CompleteTime >= campaign.StartTime && row.CompleteTime < state.BackfillEnd {
			evidence.add(row.UserId, "topup", row.CompleteTime)
		}
	}
	if err := evidence.distribute(ctx, campaign); err != nil {
		return err
	}

	// A short page exhausts the range even when IDs have gaps. Compare both
	// bounds so a stale worker cannot overwrite progress from either direction.
	upper := state.TopupUpperID
	if len(rows) < limit {
		upper = state.TopupCursorID
	} else if len(rows) > 0 {
		upper = int64(rows[len(rows)-1].Id) - 1
	}
	return DB.WithContext(ctx).Model(&RewardDistributionState{}).
		Where("campaign_id = ? AND topup_cursor_id = ? AND topup_upper_id = ? AND topup_done = ?", campaign.Id, state.TopupCursorID, state.TopupUpperID, false).
		Updates(map[string]interface{}{"topup_upper_id": upper, "topup_done": upper <= state.TopupCursorID}).Error
}
