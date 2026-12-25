package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestContinuousRewardBatchSeparatesCampaignsUsersAndSources(t *testing.T) {
	setupContinuousRewardTestDB(t)
	ctx := context.Background()
	admin := createReserveTestUser(t, 0)
	alice := createReserveTestUser(t, 0)
	bob := createReserveTestUser(t, 0)
	carol := createReserveTestUser(t, 0)
	future := common.GetTimestamp() + 3600
	input := rewardTestCampaignInput("batch-usage")
	input.Continuous = true
	usage, err := CreateRewardCampaign(input, admin.Id)
	require.NoError(t, err)
	input.RequestID, input.Audience = "batch-both", "both"
	input.StartTime, input.EndTime = 200, future+1
	both, err := CreateRewardCampaign(input, admin.Id)
	require.NoError(t, err)
	drainRewardDistributionForTest(t, 10)

	require.NoError(t, DB.Create(&[]TopUp{
		{UserId: alice.Id, TradeNo: "alice", Status: common.TopUpStatusSuccess, CompleteTime: 250},
		{UserId: bob.Id, TradeNo: "bob", Status: common.TopUpStatusSuccess, CompleteTime: 251},
	}).Error)
	require.NoError(t, DB.Create(&[]RewardActivityEvent{
		{Kind: "topup", UserID: alice.Id, OccurredAt: 250, Confirmed: true},
		{Kind: "topup", UserID: bob.Id, OccurredAt: 251, Confirmed: true},
	}).Error)
	// Alice's earlier usage arrives after a future timestamp in this batch.
	// Bob's usage in the first campaign cannot qualify him for the second.
	for _, entry := range []struct {
		userID int
		at     int64
	}{{alice.Id, 100}, {alice.Id, 199}, {alice.Id, future}, {alice.Id, 200}, {alice.Id, 210},
		{bob.Id, 199}, {bob.Id, future}, {carol.Id, 200}} {
		require.NoError(t, createLog(&Log{UserId: entry.userID, Type: LogTypeConsume, CreatedAt: entry.at}))
	}
	result, err := RunRewardDistributionPass(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, 10, result.EventsProcessed)
	var recipients []int
	require.NoError(t, DB.Model(&UserReward{}).Where("campaign_id = ?", usage.Id).Pluck("user_id", &recipients).Error)
	assert.ElementsMatch(t, []int{alice.Id, bob.Id}, recipients)
	require.NoError(t, DB.Model(&UserReward{}).Where("campaign_id = ?", both.Id).Pluck("user_id", &recipients).Error)
	assert.Equal(t, []int{alice.Id}, recipients)

	// A later batch must also be able to replace persisted future evidence.
	require.NoError(t, createLog(&Log{UserId: bob.Id, Type: LogTypeConsume, CreatedAt: 220}))
	drainRewardDistributionForTest(t, 10)
	require.NoError(t, DB.Model(&UserReward{}).Where("campaign_id = ?", both.Id).Pluck("user_id", &recipients).Error)
	assert.ElementsMatch(t, []int{alice.Id, bob.Id}, recipients)
	var times []int64
	require.NoError(t, DB.Model(&RewardDistributionCandidate{}).Where("campaign_id = ? AND granted_at > 0", both.Id).
		Order("user_id").Pluck("usage_occurred_at", &times).Error)
	assert.Equal(t, []int64{200, 220}, times)
}

func TestContinuousRewardBatchDefersAcknowledgementUntilAllCampaignsSucceed(t *testing.T) {
	setupContinuousRewardTestDB(t)
	ctx := context.Background()
	admin := createReserveTestUser(t, 0)
	user := createReserveTestUser(t, 0)
	input := rewardTestCampaignInput("partial-first")
	input.Continuous, input.Audience = true, "topup"
	first, err := CreateRewardCampaign(input, admin.Id)
	require.NoError(t, err)
	input.RequestID, input.Audience = "partial-second", "both"
	second, err := CreateRewardCampaign(input, admin.Id)
	require.NoError(t, err)
	drainRewardDistributionForTest(t, 2)
	require.NoError(t, DB.Create(&TopUp{UserId: user.Id, TradeNo: "partial", Status: common.TopUpStatusSuccess, CompleteTime: 120}).Error)
	require.NoError(t, DB.Create(&RewardActivityEvent{Kind: "topup", UserID: user.Id, OccurredAt: 120, Confirmed: true}).Error)
	require.NoError(t, createLog(&Log{UserId: user.Id, Type: LogTypeConsume, CreatedAt: 130}))
	before, err := ListPendingRewardActivityEvents(ctx, 2)
	require.NoError(t, err)
	require.Len(t, before, 2)

	const callback = "test:fail_second_campaign"
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if reward, ok := tx.Statement.Dest.(*UserReward); ok && reward.CampaignID == second.Id {
			tx.AddError(assert.AnError)
		}
	}))
	_, err = RunRewardDistributionPass(ctx, 2)
	require.ErrorIs(t, err, assert.AnError)
	require.NoError(t, DB.Callback().Create().Remove(callback))
	pending, err := ListPendingRewardActivityEvents(ctx, 2)
	require.NoError(t, err)
	assert.Equal(t, before, pending)
	var granted UserReward
	require.NoError(t, DB.Where("campaign_id = ?", first.Id).First(&granted).Error)
	claimed, fresh, err := ClaimUserReward(user.Id, granted.Id)
	require.NoError(t, err)
	require.True(t, fresh)

	drainRewardDistributionForTest(t, 2)
	pending, err = ListPendingRewardActivityEvents(ctx, 2)
	require.NoError(t, err)
	assert.Empty(t, pending)
	var rewards []UserReward
	require.NoError(t, DB.Order("campaign_id").Find(&rewards).Error)
	require.Len(t, rewards, 2)
	assert.Equal(t, *claimed, rewards[0])
	assert.Equal(t, second.Id, rewards[1].CampaignID)
	assert.Equal(t, user.Id, rewards[1].UserID)
	assert.Equal(t, RewardStatusPending, rewards[1].Status)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.Equal(t, claimed.QuotaAwarded, user.Quota)
	var totals []int
	require.NoError(t, DB.Model(&RewardCampaign{}).Order("id").Pluck("recipient_count", &totals).Error)
	assert.Equal(t, []int{1, 1}, totals)
}
