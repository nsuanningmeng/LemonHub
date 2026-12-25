package model

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRewardActivityIdleSharedStoreKeepsHistoryAndResumesDelivery(t *testing.T) {
	setupContinuousRewardTestDB(t)
	LOG_DB = DB
	require.NoError(t, DB.AutoMigrate(&Log{}))
	require.NoError(t, InitializeRewardActivityCapture())
	checkIdleRewardDelivery(t)
}

func TestMySQLRewardActivityIdleSharedStoreKeepsHistoryAndResumesDelivery(t *testing.T) {
	db := setupRewardMySQLTestDB(t)
	migrateRewardContinuousMySQLFixture(t, db)
	var version string
	require.NoError(t, db.Raw("SELECT VERSION()").Scan(&version).Error)
	if !strings.HasPrefix(version, "8.") {
		t.Skip("idle range locking requires MySQL 8")
	}
	checkIdleRewardDelivery(t)
}

func checkIdleRewardDelivery(t *testing.T) {
	t.Helper()
	before := createReserveTestUser(t, 0)
	after := createReserveTestUser(t, 0)
	require.NoError(t, createLog(&Log{UserId: before.Id, CreatedAt: 110, Type: LogTypeConsume}))
	var count int64
	require.NoError(t, DB.Model(&RewardActivityEvent{}).Count(&count).Error)
	require.Zero(t, count)
	assert.False(t, RewardDistributionReady())

	input := rewardTestCampaignInput("first-activity")
	input.Continuous = true
	campaign, err := CreateRewardCampaign(input, before.Id)
	require.NoError(t, err)
	require.True(t, RewardDistributionReady(), "the scheduler must recover even if the explicit wakeup was lost")
	drainRewardDistributionForTest(t, 100)
	require.False(t, RewardDistributionReady())
	// A late write into an already backfilled, closed window must still
	// enqueue, even when this writer had previously seen no campaigns.
	require.NoError(t, createLog(&Log{UserId: after.Id, CreatedAt: 150, Type: LogTypeConsume}))
	require.True(t, RewardDistributionReady())
	require.NoError(t, InitializeRewardActivityCapture())
	drainRewardDistributionForTest(t, 100)
	var recipients []int
	require.NoError(t, DB.Model(&UserReward{}).Where("campaign_id = ?", campaign.Id).Pluck("user_id", &recipients).Error)
	assert.ElementsMatch(t, []int{before.Id, after.Id}, recipients)
	require.NoError(t, DB.Model(&Log{}).Count(&count).Error)
	assert.EqualValues(t, 2, count)
	assert.False(t, RewardDistributionReady())
}

func TestMySQLRewardActivityUncommittedFirstCampaignKeepsEvent(t *testing.T) {
	db := setupRewardMySQLTestDB(t)
	migrateRewardContinuousMySQLFixture(t, db)
	user := createReserveTestUser(t, 0)
	// Hold the first campaign uncommitted on another connection. A snapshot
	// read here could wrongly conclude there are no campaigns. The source
	// writer must use the durable fallback without waiting on this creator.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	campaign := RewardCampaign{Continuous: true, RequestID: "in-flight", Title: "in-flight", Audience: "usage",
		Type: RewardTypeFixed, MinQuota: 1, MaxQuota: 1, StartTime: 100, EndTime: 200, ExpiresInDays: 1}
	require.NoError(t, tx.Create(&campaign).Error)
	require.NoError(t, tx.Create(&RewardDistributionState{CampaignID: campaign.Id}).Error)
	require.NoError(t, createLog(&Log{UserId: user.Id, Type: LogTypeConsume, CreatedAt: 150}))
	events, err := ListPendingRewardActivityEvents(context.Background(), 5)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.NoError(t, tx.Commit().Error)
	drainRewardDistributionForTest(t, 100)
	var rewards []UserReward
	require.NoError(t, DB.Find(&rewards).Error)
	require.Len(t, rewards, 1)
	assert.Equal(t, user.Id, rewards[0].UserID)
}

func TestRewardDistributionReadyRecoversPendingCandidateAfterCooldown(t *testing.T) {
	setupContinuousRewardTestDB(t)
	LOG_DB = DB
	require.NoError(t, DB.AutoMigrate(&Log{}))
	user := createReserveTestUser(t, 0)
	input := rewardTestCampaignInput("pending-candidate")
	input.Continuous = true
	campaign, err := CreateRewardCampaign(input, user.Id)
	require.NoError(t, err)
	drainRewardDistributionForTest(t, 100)
	require.NoError(t, DB.Create(&RewardDistributionCandidate{CampaignID: campaign.Id, UserID: user.Id, HasUsage: true, UsageOccurredAt: 110}).Error)
	require.NoError(t, DB.Model(&RewardDistributionState{}).Where("campaign_id = ?", campaign.Id).Update("next_candidate_check_at", common.GetTimestamp()+3600).Error)
	require.False(t, RewardDistributionReady())
	require.NoError(t, DB.Model(&RewardDistributionState{}).Where("campaign_id = ?", campaign.Id).Update("next_candidate_check_at", 0).Error)
	require.True(t, RewardDistributionReady())
	drainRewardDistributionForTest(t, 100)
	var reward UserReward
	require.NoError(t, DB.Where("campaign_id = ? AND user_id = ?", campaign.Id, user.Id).First(&reward).Error)
	require.False(t, RewardDistributionReady())
}
