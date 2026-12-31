package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
)

func rewardUsagePage(ctx context.Context, campaign RewardCampaign, state RewardDistributionState, limit int) ([]Log, error) {
	var rows []Log
	query := LOG_DB.WithContext(ctx).Model(&Log{}).
		Select("id, user_id, site_id, type, created_at, request_id").
		Where("created_at >= ? AND created_at < ?", max(campaign.StartTime, state.UsageCursorAt), state.BackfillEnd)
	clickHouse := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	if clickHouse {
		// ClickHouse stores logs in (created_at, request_id) order, without a
		// durable numeric ID. The user tie-breaker avoids dropping distinct
		// recipients with imported equal request IDs; duplicate evidence for
		// the same user is intentionally harmless.
		query = query.Where("site_id = ? AND type = ?", 0, LogTypeConsume).
			Where("created_at > ? OR (created_at = ? AND request_id > ?) OR (created_at = ? AND request_id = ? AND user_id > ?)",
				state.UsageCursorAt, state.UsageCursorAt, state.UsageCursorKey, state.UsageCursorAt, state.UsageCursorKey, state.UsageCursorUserID).
			Order("created_at, request_id, user_id")
	} else {
		// Do not filter errors/sites before LIMIT: each indexed page has a
		// bounded row count even in a period dominated by other log types.
		query = query.Where("created_at > ? OR (created_at = ? AND id > ?)", state.UsageCursorAt, state.UsageCursorAt, state.UsageCursorID).
			Order("created_at, id")
	}
	if err := query.Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func backfillRewardUsage(ctx context.Context, campaign RewardCampaign, state RewardDistributionState, limit int) error {
	indexes := rewardUsageIndexes(ctx)
	probeCursor := state.UsageProbeCursorID
	var extra []Log
	// Skip small campaigns. Reserve room within the existing page budget
	// for the extra reads, without introducing more concurrent workers.
	if indexes.allowProbe(campaign, state, limit) {
		var err error
		extra, probeCursor, err = probeRewardUsage(ctx, state, indexes)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			forgetMissingRewardIndex(indexes, err)
			common.SysError("reward usage probe failed, continuing time scan: " + err.Error())
		}
		limit -= rewardProbeBudget
	}
	var rows []Log
	var done bool
	var err error
	at, id, key, userID := state.UsageCursorAt, state.UsageCursorID, state.UsageCursorKey, state.UsageCursorUserID
	legacy := indexes != nil && !indexes.timeID && indexes.timeType
	if legacy {
		rows, at, id, done, err = legacyMySQLRewardUsagePage(ctx, state, limit)
		key, userID = "", 0
	}
	if !legacy || (err != nil && forgetMissingRewardIndex(indexes, err)) {
		rows, err = rewardUsagePage(ctx, campaign, state, limit)
		done = len(rows) < limit
		if len(rows) > 0 {
			last := rows[len(rows)-1]
			at, id, key, userID = last.CreatedAt, int64(last.Id), last.RequestId, last.UserId
		}
	}
	if err != nil {
		return err
	}
	evidence := make(rewardEvidence, len(rows)+len(extra))
	for _, row := range append(rows, extra...) {
		if row.SiteId == 0 && row.Type == LogTypeConsume && row.UserId > 0 && row.CreatedAt >= campaign.StartTime && row.CreatedAt < state.BackfillEnd {
			evidence.add(row.UserId, "usage", row.CreatedAt)
		}
	}
	if err := evidence.distribute(ctx, campaign); err != nil {
		return err
	}
	return DB.WithContext(ctx).Model(&RewardDistributionState{}).
		Where("campaign_id = ? AND usage_cursor_at = ? AND usage_cursor_id = ? AND usage_cursor_key = ? AND usage_cursor_user_id = ? AND usage_done = ?", campaign.Id, state.UsageCursorAt, state.UsageCursorID, state.UsageCursorKey, state.UsageCursorUserID, false).
		Where("usage_probe_cursor_id = ?", state.UsageProbeCursorID).
		Updates(map[string]any{
			"usage_cursor_at": at, "usage_cursor_id": id, "usage_cursor_key": key,
			"usage_cursor_user_id": userID, "usage_done": done, "usage_probe_cursor_id": probeCursor,
		}).Error
}

func (candidate RewardDistributionCandidate) missingSecondSource(audience string) bool {
	return audience == "both" && (!candidate.HasTopup || !candidate.HasUsage)
}

func retryRewardDistributionCandidates(ctx context.Context, state RewardDistributionState, audience string, limit int) error {
	var candidates []RewardDistributionCandidate
	// Filter after paging because neither evidence flag is indexed. Looking
	// ahead one row lets an exactly full final page start its cooldown immediately.
	if err := DB.WithContext(ctx).Select("id, user_id, has_topup, has_usage").
		Where("campaign_id = ? AND granted_at = ? AND id > ?", state.CampaignID, 0, state.CandidateCursorID).
		Order("id").Limit(limit + 1).Find(&candidates).Error; err != nil {
		return err
	}
	cursor := int64(0)
	pending := make([]int, 0, len(candidates))
	for _, candidate := range candidates[:min(len(candidates), limit)] {
		cursor = candidate.Id
		// A second source always attempts delivery when saved, even if this
		// page raced that write. No grant transaction can help before then.
		if candidate.missingSecondSource(audience) {
			continue
		}
		pending = append(pending, candidate.UserID)
	}
	if err := grantRewardDistributionCandidates(ctx, state.CampaignID, pending, common.GetTimestamp); err != nil {
		return err
	}
	nextCheck := int64(0)
	if len(candidates) <= limit {
		cursor = 0
		// Missing AND evidence and disabled accounts are durable but cannot
		// improve by tight-looping while unrelated source events are drained.
		// New source evidence still attempts a grant immediately.
		nextCheck = common.GetTimestamp() + 15
	}
	return DB.WithContext(ctx).Model(&RewardDistributionState{}).
		Where("campaign_id = ? AND candidate_cursor_id = ?", state.CampaignID, state.CandidateCursorID).
		Updates(map[string]interface{}{"candidate_cursor_id": cursor, "next_candidate_check_at": nextCheck}).Error
}
