package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRewardDistributionServiceTest(t *testing.T) *model.RewardCampaign {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMainType, previousLogType)
		require.NoError(t, connection.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TopUp{}, &model.Log{}, &model.RewardCampaign{}, &model.UserReward{},
		&model.RewardDistributionState{}, &model.RewardDistributionCandidate{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	require.NoError(t, model.MigrateRewardActivityEvents(db))
	user := model.User{Username: "reward-service-test", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	campaign, err := model.CreateRewardCampaign(model.RewardCampaignInput{
		Title: "Recoverable activity", Type: "fixed", MinQuota: 20, MaxQuota: 20, ExpiresInDays: 7,
		Audience: "usage", StartTime: 100, EndTime: 200, Continuous: true, RequestID: "service-campaign",
	}, user.Id)
	require.NoError(t, err)
	return campaign
}

func setupRewardUsageBackfill(t *testing.T, logCount int) (*model.RewardCampaign, *model.SystemTask, []model.Log) {
	t.Helper()
	campaign := setupRewardDistributionServiceTest(t)
	logs := make([]model.Log, logCount)
	for i := range logs {
		logs[i] = model.Log{UserId: campaign.CreatedBy, CreatedAt: 150, Type: model.LogTypeConsume}
	}
	require.NoError(t, model.LOG_DB.CreateInBatches(&logs, 20).Error)
	task, err := model.CreateSystemTask(rewardDistributionTaskType, nil, nil)
	require.NoError(t, err)
	claimed, acquired, err := model.ClaimSystemTask(task.ID, rewardDistributionTaskType, "worker", common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, acquired)
	return campaign, claimed, logs
}

func TestRewardDistributionHandlerDrainsSeveralBatchesUnderOneTask(t *testing.T) {
	campaign, task, _ := setupRewardUsageBackfill(t, rewardBackfillPageSize+1)
	rewardDistributionHandler{}.Run(context.Background(), task, "worker")
	require.NoError(t, model.DB.First(task, task.ID).Error)
	assert.Equal(t, model.SystemTaskStatusSucceeded, task.Status)
	var result model.RewardDistributionResult
	require.NoError(t, common.UnmarshalJsonStr(task.Result, &result))
	assert.GreaterOrEqual(t, result.CampaignsProcessed, 2, "the scheduler must drain beyond one page")
	assert.JSONEq(t, task.Result, task.State)
	var state model.RewardDistributionState
	require.NoError(t, model.DB.First(&state, "campaign_id = ?", campaign.Id).Error)
	assert.True(t, state.UsageDone)
	var count int64
	require.NoError(t, model.DB.Model(&model.UserReward{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestRewardDistributionCancellationFlushesProgressBetweenBatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		campaign, task, logs := setupRewardUsageBackfill(t, 2*rewardBackfillPageSize+1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go rewardDistributionHandler{}.Run(ctx, task, "worker")
		synctest.Wait()
		// Advance the virtual clock by one pause. The second cursor must be
		// durable even while the task still shows the first progress report.
		<-time.After(rewardDistributionPause)
		synctest.Wait()
		var state model.RewardDistributionState
		require.NoError(t, model.DB.First(&state, "campaign_id = ?", campaign.Id).Error)
		require.False(t, state.UsageDone)
		assert.EqualValues(t, logs[len(logs)-2].Id, state.UsageCursorID)
		require.NoError(t, model.DB.First(task, task.ID).Error)
		require.Equal(t, model.SystemTaskStatusRunning, task.Status)
		var progress model.RewardDistributionResult
		require.NoError(t, task.DecodeState(&progress))
		assert.Equal(t, 1, progress.CampaignsProcessed)

		cancel()
		synctest.Wait()
		require.NoError(t, model.DB.First(task, task.ID).Error)
		assert.Equal(t, model.SystemTaskStatusFailed, task.Status)
		require.NoError(t, task.DecodeState(&progress))
		assert.Equal(t, 2, progress.CampaignsProcessed)
		_, err := model.RunRewardDistributionPass(context.Background(), 100)
		require.NoError(t, err)
		require.NoError(t, model.DB.First(&state, "campaign_id = ?", campaign.Id).Error)
		assert.True(t, state.UsageDone)
		var count int64
		require.NoError(t, model.DB.Model(&model.UserReward{}).Count(&count).Error)
		assert.EqualValues(t, 1, count)
	})
}

func TestRewardDistributionHandlerCancellationLeavesDurableWorkForNextTask(t *testing.T) {
	campaign := setupRewardDistributionServiceTest(t)
	event := model.RewardActivityEvent{Kind: "usage", UserID: campaign.CreatedBy, OccurredAt: 150, Confirmed: true}
	require.NoError(t, model.DB.Create(&event).Error)
	task, err := model.CreateSystemTask(rewardDistributionTaskType, nil, nil)
	require.NoError(t, err)
	claimed, acquired, err := model.ClaimSystemTask(task.ID, rewardDistributionTaskType, "worker", common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, acquired)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rewardDistributionHandler{}.Run(ctx, claimed, "worker")
	require.NoError(t, model.DB.First(task, task.ID).Error)
	assert.Equal(t, model.SystemTaskStatusFailed, task.Status)
	var count int64
	require.NoError(t, model.DB.Model(&model.RewardActivityEvent{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, model.DB.Model(&model.UserReward{}).Count(&count).Error)
	assert.Zero(t, count)
	_, err = model.RunRewardDistributionPass(context.Background(), 100)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.UserReward{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestRewardDistributionRecoversRunningTaskWithoutLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		withSystemTaskRegistry(t, rewardDistributionHandler{})
		campaign, oldTask, _ := setupRewardUsageBackfill(t, 1)
		next := model.User{Username: "after-restart", Email: "after@example.org", AffCode: "after", Status: common.UserStatusEnabled}
		require.NoError(t, model.DB.Create(&next).Error)
		require.NoError(t, model.LOG_DB.Create(&model.Log{UserId: next.Id, Type: model.LogTypeConsume, CreatedAt: 160}).Error)
		require.NoError(t, model.ProcessRewardCampaignBatch(t.Context(), campaign.Id, 1))
		var first model.UserReward
		require.NoError(t, model.DB.First(&first).Error)

		// The previous process lost the lease without recording a terminal
		// state. The running row must not block a new worker forever.
		require.NoError(t, model.ReleaseSystemTaskLock(oldTask.TaskID, "worker"))
		<-time.After(2 * time.Minute)
		require.NoError(t, model.ExpireStaleSystemTaskLocks(common.GetTimestamp()))
		<-time.After((rewardDistributionHandler{}).Interval())
		runSystemTaskScheduler()
		replacement, err := model.GetActiveSystemTask(rewardDistributionTaskType)
		require.NoError(t, err)
		require.NotNil(t, replacement)
		require.NotEqual(t, oldTask.TaskID, replacement.TaskID)
		claimed, acquired, err := model.ClaimSystemTask(replacement.ID, replacement.Type, "replacement", common.GetTimestamp()+60)
		require.NoError(t, err)
		require.True(t, acquired)
		rewardDistributionHandler{}.Run(t.Context(), claimed, "replacement")

		var rewards []model.UserReward
		require.NoError(t, model.DB.Order("id").Find(&rewards).Error)
		require.Len(t, rewards, 2)
		assert.Equal(t, first, rewards[0])
		assert.Equal(t, next.Id, rewards[1].UserID)
		require.NoError(t, model.DB.First(campaign, campaign.Id).Error)
		assert.Equal(t, 2, campaign.RecipientCount)
	})
}
