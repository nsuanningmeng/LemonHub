package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestContinuousRewardIncompleteEvidenceDoesNotBlockRetryOrLateDelivery(t *testing.T) {
	setupContinuousRewardTestDB(t)
	ctx := context.Background()
	admin := createReserveTestUser(t, 0)
	usageOnly := createReserveTestUser(t, 0)
	topupOnly := createReserveTestUser(t, 0)
	disabled := createReserveTestUser(t, 0)
	require.NoError(t, DB.Model(&disabled).Update("status", common.UserStatusDisabled).Error)
	input := rewardTestCampaignInput("retry-incomplete-evidence")
	input.Continuous, input.Audience = true, "both"
	campaign, err := CreateRewardCampaign(input, admin.Id)
	require.NoError(t, err)
	drainRewardDistributionForTest(t, 2)
	require.NoError(t, DB.Create(&[]TopUp{
		{UserId: topupOnly.Id, TradeNo: "topup-only", Status: common.TopUpStatusSuccess, CompleteTime: 120},
		{UserId: disabled.Id, TradeNo: "disabled", Status: common.TopUpStatusSuccess, CompleteTime: 130},
	}).Error)

	// The first source must remain durable even when the account is busy.
	const callback = "test:busy_reward_account"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			tx.AddError(assert.AnError)
		}
	}))
	require.NoError(t, ProcessRewardActivityEvent(ctx, RewardActivityEvent{Kind: "usage", UserID: usageOnly.Id, OccurredAt: 110, Confirmed: true}))
	require.NoError(t, ProcessRewardActivityEvent(ctx, RewardActivityEvent{Kind: "topup", UserID: topupOnly.Id, OccurredAt: 120, Confirmed: true}))
	require.NoError(t, DB.Callback().Query().Remove(callback))
	require.NoError(t, ProcessRewardActivityEvent(ctx, RewardActivityEvent{Kind: "topup", UserID: disabled.Id, OccurredAt: 130, Confirmed: true}))
	require.NoError(t, ProcessRewardActivityEvent(ctx, RewardActivityEvent{Kind: "usage", UserID: disabled.Id, OccurredAt: 140, Confirmed: true}))
	require.NoError(t, DB.Model(&disabled).Update("status", common.UserStatusEnabled).Error)
	require.NoError(t, DB.Model(&RewardDistributionState{}).Where("campaign_id = ?", campaign.Id).Update("next_candidate_check_at", 0).Error)

	// Simulate contention on candidate rows during grant transactions. A
	// whole page of incomplete evidence must advance without locking any.
	const busyCandidate = "test:busy_incomplete_candidate"
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(busyCandidate, func(tx *gorm.DB) {
		if _, inTx := tx.Statement.ConnPool.(gorm.TxCommitter); inTx && tx.Statement.Table == "reward_distribution_candidates" {
			tx.AddError(assert.AnError)
		}
	}))
	result, err := RunRewardDistributionPass(ctx, 2)
	require.NoError(t, err)
	require.True(t, result.More)
	require.NoError(t, DB.Callback().Query().Remove(busyCandidate))
	result, err = RunRewardDistributionPass(ctx, 1)
	require.NoError(t, err)
	assert.False(t, result.More)
	var state RewardDistributionState
	require.NoError(t, DB.First(&state, "campaign_id = ?", campaign.Id).Error)
	assert.Greater(t, state.NextCandidateCheckAt, common.GetTimestamp())
	var recipients []int
	require.NoError(t, DB.Model(&UserReward{}).Pluck("user_id", &recipients).Error)
	assert.Equal(t, []int{disabled.Id}, recipients)

	// The missing sources can arrive after the campaign ended and while
	// periodic retries are cooling down. Each user still gets one reward.
	require.NoError(t, DB.Create(&TopUp{UserId: usageOnly.Id, TradeNo: "late", Status: common.TopUpStatusSuccess, CompleteTime: 150}).Error)
	require.NoError(t, ProcessRewardActivityEvent(ctx, RewardActivityEvent{Kind: "topup", UserID: usageOnly.Id, OccurredAt: 150, Confirmed: true}))
	require.NoError(t, ProcessRewardActivityEvent(ctx, RewardActivityEvent{Kind: "usage", UserID: topupOnly.Id, OccurredAt: 160, Confirmed: true}))
	require.NoError(t, DB.Model(&UserReward{}).Pluck("user_id", &recipients).Error)
	assert.ElementsMatch(t, []int{disabled.Id, usageOnly.Id, topupOnly.Id}, recipients)
}
