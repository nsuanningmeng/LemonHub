package model

import (
	"context"
	"maps"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Match against one bounded page of campaigns at a time. The coarse time
// range is only a SQL prefilter: each event has its own half-open interval
// test, including late deliveries and batches spanning several campaigns.
func processRewardActivityEvents(ctx context.Context, items []PendingRewardActivityEvent) error {
	if len(items) == 0 {
		return nil
	}
	first, last := items[0].Event.OccurredAt, items[0].Event.OccurredAt
	for _, item := range items {
		first = min(first, item.Event.OccurredAt)
		last = max(last, item.Event.OccurredAt)
	}
	afterID := 0
	for {
		var campaigns []RewardCampaign
		if err := DB.WithContext(ctx).Select("id, audience, start_time, end_time").
			Where("continuous = ? AND id > ? AND start_time <= ? AND end_time > ?", true, afterID, last, first).
			Order("id").Limit(rewardDistributionBatchSize).Find(&campaigns).Error; err != nil {
			return err
		}
		for _, campaign := range campaigns {
			evidence := make(rewardEvidence)
			for _, item := range items {
				e := item.Event
				if !e.Confirmed || e.UserID <= 0 || (e.Kind != "usage" && e.Kind != "topup") ||
					e.OccurredAt < campaign.StartTime || e.OccurredAt >= campaign.EndTime {
					continue
				}
				if campaign.Audience == e.Kind || campaign.Audience == "both" || campaign.Audience == "either" {
					evidence.add(e.UserID, e.Kind, e.OccurredAt)
				}
			}
			if err := evidence.distribute(ctx, campaign); err != nil {
				return err
			}
			afterID = campaign.Id
		}
		if len(campaigns) < rewardDistributionBatchSize {
			return nil
		}
	}
}

// One entry per user within one campaign. A future timestamp must never
// obscure an earlier qualifying source that arrived later.
type rewardEvidence map[int]RewardDistributionCandidate

func (evidence rewardEvidence) add(userID int, kind string, at int64) {
	c := evidence[userID]
	c.UserID = userID
	if kind == "topup" {
		if !c.HasTopup || at < c.TopupOccurredAt {
			c.TopupOccurredAt = at
		}
		c.HasTopup = true
	} else {
		if !c.HasUsage || at < c.UsageOccurredAt {
			c.UsageOccurredAt = at
		}
		c.HasUsage = true
	}
	evidence[userID] = c
}

func (evidence rewardEvidence) distribute(ctx context.Context, campaign RewardCampaign) error {
	campaignID := campaign.Id
	// Stable lock order, with room for all insert parameters on SQLite.
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(evidence)), rewardDistributionBatchSize) {
		var existing []RewardDistributionCandidate
		if err := DB.WithContext(ctx).Where("campaign_id = ? AND user_id IN ?", campaignID, ids).Find(&existing).Error; err != nil {
			return err
		}
		for _, old := range existing {
			if old.GrantedAt != 0 {
				delete(evidence, old.UserID)
				continue
			}
			// Evidence only accumulates. Repeated activity can still trigger a
			// grant (e.g. a replacement for a refunded order) without a rewrite.
			c := evidence[old.UserID]
			if old.HasUsage && old.UsageOccurredAt <= c.UsageOccurredAt {
				c.HasUsage = false
			}
			if old.HasTopup && old.TopupOccurredAt <= c.TopupOccurredAt {
				c.HasTopup = false
			}
			if !c.HasTopup && !c.HasUsage && old.missingSecondSource(campaign.Audience) {
				// No new evidence. The other source attempts delivery when
				// it commits, even if that happens during this read.
				delete(evidence, old.UserID)
				continue
			}
			evidence[old.UserID] = c
		}
		var usage, topups []RewardDistributionCandidate
		pending := make([]int, 0, len(ids))
		for _, id := range ids {
			c, ok := evidence[id]
			if !ok {
				continue
			}
			pending = append(pending, id)
			if c.HasUsage {
				usage = append(usage, RewardDistributionCandidate{CampaignID: campaignID, UserID: id, HasUsage: true, UsageOccurredAt: c.UsageOccurredAt})
			}
			if c.HasTopup {
				topups = append(topups, RewardDistributionCandidate{CampaignID: campaignID, UserID: id, HasTopup: true, TopupOccurredAt: c.TopupOccurredAt})
			}
		}
		if err := upsertRewardEvidence(ctx, usage, "usage"); err != nil {
			return err
		}
		if err := upsertRewardEvidence(ctx, topups, "topup"); err != nil {
			return err
		}
		if campaign.Audience == "both" && (len(usage) > 0 || len(topups) > 0) {
			// Recheck *after* writing. When two workers race with opposite
			// sources, the last committer sees both. A page of partial
			// evidence costs one read instead of a transaction per user.
			var ready []int
			if err := DB.WithContext(ctx).Model(&RewardDistributionCandidate{}).
				Where("campaign_id = ? AND user_id IN ? AND has_topup = ? AND has_usage = ? AND granted_at = 0", campaignID, pending, true, true).
				Order("user_id").Pluck("user_id", &ready).Error; err != nil {
				return err
			}
			pending = ready
		}
		for _, id := range pending {
			// Only the transaction below can authorize a grant.
			if err := grantRewardDistributionCandidate(ctx, campaignID, id, common.GetTimestamp); err != nil {
				return err
			}
		}
	}
	return nil
}

// Each upsert touches only one source. A concurrent backfill or delivery
// cannot clear the other source, replace earlier evidence or reset a grant.
func upsertRewardEvidence(ctx context.Context, rows []RewardDistributionCandidate, kind string) error {
	if len(rows) == 0 {
		return nil
	}
	timeField := kind + "_occurred_at"
	stored := "reward_distribution_candidates." + timeField
	incoming := "excluded." + timeField
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		incoming = "VALUES(" + timeField + ")"
	}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "campaign_id"}, {Name: "user_id"}},
		// MySQL evaluates assignments in order. Test the original flag
		// before setting it, as Unix epoch zero is valid evidence.
		DoUpdates: clause.Set{
			{Column: clause.Column{Name: timeField}, Value: gorm.Expr("CASE WHEN NOT reward_distribution_candidates.has_" + kind + " OR " + stored + " > " + incoming + " THEN " + incoming + " ELSE " + stored + " END")},
			{Column: clause.Column{Name: "has_" + kind}, Value: true},
		},
	}).Create(&rows).Error
}
