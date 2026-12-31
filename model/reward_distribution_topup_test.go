package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContinuousRewardTopupBackfillResumesInsideLegacyBounds(t *testing.T) {
	setupContinuousRewardTestDB(t)
	admin := createReserveTestUser(t, 0)
	older := createReserveTestUser(t, 0)
	recent := createReserveTestUser(t, 0)
	newest := createReserveTestUser(t, 0)
	input := rewardTestCampaignInput("topup-resume")
	input.Continuous, input.Audience = true, "either"
	campaign, err := CreateRewardCampaign(input, admin.Id)
	require.NoError(t, err)

	// The old worker passed ID 10 and captured 99 as its high watermark.
	// The two orders outside that interval must await their own events.
	require.NoError(t, DB.Create(&[]TopUp{
		{Id: 10, UserId: admin.Id, TradeNo: "passed", Status: common.TopUpStatusSuccess, CompleteTime: 115},
		{Id: 11, UserId: older.Id, TradeNo: "old", Status: common.TopUpStatusSuccess, CompleteTime: 199},
		{Id: 42, UserId: newest.Id, TradeNo: "repeat", Status: common.TopUpStatusSuccess, CompleteTime: 160},
		{Id: 75, UserId: recent.Id, TradeNo: "recent", Status: common.TopUpStatusSuccess, CompleteTime: 130},
		{Id: 99, UserId: newest.Id, TradeNo: "new", Status: common.TopUpStatusSuccess, CompleteTime: 100},
		{Id: 101, UserId: admin.Id, TradeNo: "after", Status: common.TopUpStatusSuccess, CompleteTime: 140},
	}).Error)
	require.NoError(t, DB.Model(&RewardDistributionState{}).Where("campaign_id = ?", campaign.Id).Updates(map[string]any{
		"initialized": true, "topup_cursor_id": 10, "topup_upper_id": 99, "backfill_end": input.EndTime, "usage_done": true,
	}).Error)

	require.NoError(t, ProcessRewardCampaignBatch(t.Context(), campaign.Id, 2))
	var first []UserReward
	require.NoError(t, DB.Order("user_id").Find(&first).Error)
	require.Len(t, first, 2)
	assert.Equal(t, recent.Id, first[0].UserID)
	assert.Equal(t, newest.Id, first[1].UserID)
	var state RewardDistributionState
	require.NoError(t, DB.First(&state, "campaign_id = ?", campaign.Id).Error)
	assert.EqualValues(t, 10, state.TopupCursorID)
	assert.EqualValues(t, 74, state.TopupUpperID)
	assert.False(t, state.TopupDone)

	drainRewardDistributionForTest(t, 2)
	var all []UserReward
	require.NoError(t, DB.Order("user_id").Find(&all).Error)
	require.Len(t, all, 3)
	assert.Equal(t, older.Id, all[0].UserID, "an older order can have a later payment time")
	assert.Equal(t, first, all[1:], "repeat orders cannot extend an issued reward")
	require.NoError(t, DB.First(campaign, campaign.Id).Error)
	assert.Equal(t, 3, campaign.RecipientCount)
}

func TestContinuousRewardTopupBackfillRejectsStaleCheckpoints(t *testing.T) {
	setupContinuousRewardTestDB(t)
	user := createReserveTestUser(t, 0)
	input := rewardTestCampaignInput("topup-stale-checkpoint")
	input.Continuous, input.Audience = true, "topup"
	campaign, err := CreateRewardCampaign(input, user.Id)
	require.NoError(t, err)
	require.NoError(t, DB.Create(&[]TopUp{
		{Id: 2, UserId: user.Id, TradeNo: "a", Status: common.TopUpStatusPending},
		{Id: 3, UserId: user.Id, TradeNo: "b", Status: common.TopUpStatusPending},
		{Id: 4, UserId: user.Id, TradeNo: "c", Status: common.TopUpStatusPending},
	}).Error)
	original := RewardDistributionState{CampaignID: campaign.Id, Initialized: true, TopupUpperID: 4, BackfillEnd: input.EndTime}
	require.NoError(t, DB.Save(&original).Error)

	// A legacy worker commits a forward page after the new worker read
	// its state. The stale page cannot change the remaining interval.
	require.NoError(t, DB.Model(&RewardDistributionState{}).Where("campaign_id = ?", campaign.Id).UpdateColumn("topup_cursor_id", 1).Error)
	require.NoError(t, backfillRewardTopups(t.Context(), *campaign, original, 1))
	var current RewardDistributionState
	require.NoError(t, DB.First(&current, "campaign_id = ?", campaign.Id).Error)
	require.EqualValues(t, 1, current.TopupCursorID)
	require.EqualValues(t, 4, current.TopupUpperID)

	// Two descending workers read the same state. A smaller page finishes
	// last and must not widen the range that the larger page already shrank.
	require.NoError(t, backfillRewardTopups(t.Context(), *campaign, current, 2))
	require.NoError(t, backfillRewardTopups(t.Context(), *campaign, current, 1))
	require.NoError(t, DB.First(&current, "campaign_id = ?", campaign.Id).Error)
	assert.EqualValues(t, 1, current.TopupCursorID)
	assert.EqualValues(t, 2, current.TopupUpperID)
	assert.False(t, current.TopupDone)
}
