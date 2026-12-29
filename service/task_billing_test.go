package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMain(m *testing.M) {
	if err := i18n.Init(); err != nil {
		panic("failed to initialize test translations: " + err.Error())
	}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		panic("failed to open test db: " + err.Error())
	}
	sqlDB, err := db.DB()
	if err != nil {
		panic("failed to get sql.DB: " + err.Error())
	}
	sqlDB.SetMaxOpenConns(1)

	model.DB = db
	model.LOG_DB = db

	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	common.LogConsumeEnabled = true

	if err := db.AutoMigrate(
		&model.Task{},
		&model.TaskBillingLedger{},
		&model.User{},
		&model.Token{},
		&model.Log{},
		&model.Channel{},
		&model.Midjourney{},
		&model.TopUp{},
		&model.UserSubscription{},
		&model.SystemTask{},
		&model.SystemTaskLock{},
	); err != nil {
		panic("failed to migrate: " + err.Error())
	}

	os.Exit(m.Run())
}

// ---------------------------------------------------------------------------
// Seed helpers
// ---------------------------------------------------------------------------

func truncate(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM tasks")
		model.DB.Exec("DELETE FROM task_billing_ledgers")
		model.DB.Exec("DELETE FROM users")
		model.DB.Exec("DELETE FROM tokens")
		model.DB.Exec("DELETE FROM logs")
		model.DB.Exec("DELETE FROM channels")
		model.DB.Exec("DELETE FROM midjourneys")
		model.DB.Exec("DELETE FROM top_ups")
		model.DB.Exec("DELETE FROM user_subscriptions")
		model.DB.Exec("DELETE FROM system_task_locks")
		model.DB.Exec("DELETE FROM system_tasks")
	})
}

func seedUser(t *testing.T, id int, quota int) {
	t.Helper()
	user := &model.User{Id: id, Username: "test_user", Quota: quota, Status: common.UserStatusEnabled}
	require.NoError(t, model.DB.Create(user).Error)
}

func seedToken(t *testing.T, id int, userId int, key string, remainQuota int) {
	t.Helper()
	token := &model.Token{
		Id:          id,
		UserId:      userId,
		Key:         key,
		Name:        "test_token",
		Status:      common.TokenStatusEnabled,
		RemainQuota: remainQuota,
		UsedQuota:   0,
	}
	require.NoError(t, model.DB.Create(token).Error)
}

func seedSubscription(t *testing.T, id int, userId int, amountTotal int64, amountUsed int64) {
	t.Helper()
	sub := &model.UserSubscription{
		Id:          id,
		UserId:      userId,
		AmountTotal: amountTotal,
		AmountUsed:  amountUsed,
		Status:      "active",
		StartTime:   time.Now().Unix(),
		EndTime:     time.Now().Add(30 * 24 * time.Hour).Unix(),
	}
	require.NoError(t, model.DB.Create(sub).Error)
}

func seedChannel(t *testing.T, id int) {
	t.Helper()
	ch := &model.Channel{Id: id, Name: "test_channel", Key: "sk-test", Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(ch).Error)
}

func seedChargedAccounting(t *testing.T, userID, channelID, tokenID, quota, requestCount int) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Updates(map[string]any{
		"used_quota":    quota,
		"request_count": requestCount,
	}).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).
		Update("used_quota", quota).Error)
	if tokenID > 0 {
		require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).
			Update("used_quota", quota).Error)
	}
}

func assertLegacyUsageAccountingUnchanged(t *testing.T, userID, tokenID, channelID, usedQuota, requestCount int) {
	t.Helper()
	actualUsedQuota, actualRequestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, usedQuota, actualUsedQuota)
	assert.Equal(t, requestCount, actualRequestCount)
	assert.Equal(t, usedQuota, getTokenUsedQuota(t, tokenID))
	assert.Equal(t, int64(usedQuota), getChannelUsedQuota(t, channelID))
}

func makeTask(userId, channelId, quota, tokenId int, billingSource string, subscriptionId int) *model.Task {
	return &model.Task{
		TaskID:    "task_" + time.Now().Format("150405.000"),
		UserId:    userId,
		ChannelId: channelId,
		Quota:     quota,
		Status:    model.TaskStatus(model.TaskStatusInProgress),
		Group:     "default",
		Data:      json.RawMessage(`{}`),
		CreatedAt: time.Now().Unix(),
		UpdatedAt: time.Now().Unix(),
		Properties: model.Properties{
			OriginModelName: "test-model",
		},
		PrivateData: model.TaskPrivateData{
			BillingSource:       billingSource,
			SubscriptionId:      subscriptionId,
			TokenId:             tokenId,
			AggregateUsageState: model.TaskAggregateUsageAccounted,
			BillingContext: &model.TaskBillingContext{
				ModelPrice:      0.02,
				GroupRatio:      1.0,
				OriginModelName: "test-model",
			},
		},
	}
}

type taskSubmissionBillingRecorder struct {
	taskID             string
	settleErr          error
	settleCalls        int
	taskExistsAtSettle bool
	needsRefund        bool
	preConsumedQuota   int
	onSettle           func(int)
}

type scriptedTaskFunding struct {
	mu          sync.Mutex
	settleCalls []int
	rollbackErr error
}

func (*scriptedTaskFunding) Source() string       { return BillingSourceWallet }
func (*scriptedTaskFunding) PreConsume(int) error { return nil }
func (*scriptedTaskFunding) Refund() error        { return nil }
func (f *scriptedTaskFunding) Settle(delta int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settleCalls = append(f.settleCalls, delta)
	if len(f.settleCalls) > 1 && f.rollbackErr != nil {
		return f.rollbackErr
	}
	return nil
}

func (f *scriptedTaskFunding) calls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.settleCalls...)
}

func (b *taskSubmissionBillingRecorder) Settle(targetQuota int) error {
	b.settleCalls++
	var count int64
	if err := model.DB.Model(&model.Task{}).Where("task_id = ?", b.taskID).Count(&count).Error; err == nil {
		b.taskExistsAtSettle = count == 1
	}
	if b.onSettle != nil {
		b.onSettle(targetQuota)
	}
	return b.settleErr
}

func (*taskSubmissionBillingRecorder) Refund(*gin.Context) {}

func (b *taskSubmissionBillingRecorder) NeedsRefund() bool { return b.needsRefund }

func (b *taskSubmissionBillingRecorder) GetPreConsumedQuota() int { return b.preConsumedQuota }

func (*taskSubmissionBillingRecorder) Reserve(int) error { return nil }

func taskBillingTestContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", nil)
	return c
}

func useTaskBillingRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	oldEnabled := common.RedisEnabled
	oldClient := common.RDB
	common.RedisEnabled = true
	common.RDB = client
	t.Cleanup(func() {
		common.RedisEnabled = oldEnabled
		common.RDB = oldClient
		require.NoError(t, client.Close())
	})
	return server
}

func TestPersistAndSettleTaskSubmissionInsertFailureDoesNotCharge(t *testing.T) {
	truncate(t)
	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_task_insert BEFORE INSERT ON tasks
		BEGIN SELECT RAISE(FAIL, 'forced task insert failure'); END`).Error)
	t.Cleanup(func() { model.DB.Exec("DROP TRIGGER IF EXISTS fail_task_insert") })

	task := makeTask(1, 1, 125, 0, BillingSourceWallet, 0)
	billing := &taskSubmissionBillingRecorder{taskID: task.TaskID}
	info := &relaycommon.RelayInfo{Billing: billing}

	err := PersistAndSettleTaskSubmission(taskBillingTestContext(), info, task)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "persist submitted task before billing settlement")
	assert.Zero(t, billing.settleCalls)
}

func TestPersistAndSettleTaskSubmissionPersistsPendingBeforeSettleAndMarksManualOnFailure(t *testing.T) {
	truncate(t)
	settleErr := errors.New("forced settlement failure")
	task := makeTask(1, 1, 125, 0, BillingSourceWallet, 0)
	billing := &taskSubmissionBillingRecorder{
		taskID: task.TaskID, settleErr: settleErr, needsRefund: true, preConsumedQuota: 100,
	}
	info := &relaycommon.RelayInfo{Billing: billing}

	err := PersistAndSettleTaskSubmission(taskBillingTestContext(), info, task)
	require.ErrorIs(t, err, settleErr)
	assert.Equal(t, 1, billing.settleCalls)
	assert.True(t, billing.taskExistsAtSettle)

	var persisted model.Task
	require.NoError(t, model.DB.Where("task_id = ?", task.TaskID).First(&persisted).Error)
	assert.Equal(t, 125, persisted.Quota)
	assert.Equal(t, model.TaskBillingStatusManualReview, persisted.BillingStatus)
	assert.Nil(t, info.Billing, "the request defer must not guess a rollback from one target quota")
	require.NotNil(t, persisted.PrivateData.SubmissionBilling)
	assert.Equal(t, 100, persisted.PrivateData.SubmissionBilling.PreConsumedQuota)
	assert.Equal(t, 125, persisted.PrivateData.SubmissionBilling.TargetQuota)
	assert.Equal(t, 100, persisted.PrivateData.SubmissionBilling.FundingQuota)
	assert.Equal(t, "settlement_failed", persisted.PrivateData.SubmissionBilling.Failure)
}

func TestPersistAndSettleTaskSubmissionFailurePreservesRecoverySnapshot(t *testing.T) {
	truncate(t)
	settleErr := errors.New("forced settlement failure")
	task := makeTask(1, 1, 125, 0, BillingSourceWallet, 0)
	billing := &taskSubmissionBillingRecorder{
		taskID: task.TaskID, settleErr: settleErr, needsRefund: true, preConsumedQuota: 75,
	}
	info := &relaycommon.RelayInfo{Billing: billing}

	err := PersistAndSettleTaskSubmission(taskBillingTestContext(), info, task)

	require.ErrorIs(t, err, settleErr)
	assert.Nil(t, info.Billing, "the controller defer must not refund while the durable task marker is still charged")
	assert.Equal(t, 125, getTaskQuota(t, task.ID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusManualReview, persisted.BillingStatus)
	require.NotNil(t, persisted.PrivateData.SubmissionBilling)
	assert.Equal(t, 75, persisted.PrivateData.SubmissionBilling.FundingQuota)
	assert.Equal(t, "settlement_failed", persisted.PrivateData.SubmissionBilling.Failure)
}

func TestPersistAndSettleTaskSubmissionNonRefundableFailureStillRequiresManualReview(t *testing.T) {
	truncate(t)
	settleErr := errors.New("forced non-refundable settlement failure")
	task := makeTask(1, 1, 125, 0, BillingSourceWallet, 0)
	billing := &taskSubmissionBillingRecorder{taskID: task.TaskID, settleErr: settleErr, needsRefund: false}
	info := &relaycommon.RelayInfo{Billing: billing}

	err := PersistAndSettleTaskSubmission(taskBillingTestContext(), info, task)

	require.ErrorIs(t, err, settleErr)
	assert.Nil(t, info.Billing)
	assert.Equal(t, 125, getTaskQuota(t, task.ID))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusManualReview, persisted.BillingStatus)
}

func TestPersistAndSettleTaskSubmissionKeepsPendingTaskHiddenUntilBaselineIsReady(t *testing.T) {
	truncate(t)

	const userID, channelID, quota = 68, 68, 125
	seedUser(t, userID, 1_000)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, quota, 0, BillingSourceWallet, 0)
	task.PrivateData.AggregateUsageState = ""
	billing := &taskSubmissionBillingRecorder{
		taskID: task.TaskID, preConsumedQuota: 100,
		onSettle: func(targetQuota int) {
			assert.Equal(t, quota, targetQuota)
			var pending model.Task
			require.NoError(t, model.DB.Where("task_id = ?", task.TaskID).First(&pending).Error)
			assert.Equal(t, model.TaskBillingStatusPending, pending.BillingStatus)
			assert.False(t, pending.BillingReady())

			_, exists, err := model.GetByTaskId(userID, task.TaskID)
			require.NoError(t, err)
			assert.False(t, exists, "a second instance must not expose a task before billing is ready")
			assert.Empty(t, model.GetAllUnFinishSyncTasks(10), "a poller must not observe the pending task")
			assert.False(t, RefundTaskQuota(context.Background(), &pending, "concurrent callback"))
			RecalculateTaskQuota(context.Background(), &pending, 0, "concurrent callback")
			assert.Equal(t, quota, getTaskQuota(t, task.ID))
		},
	}
	info := &relaycommon.RelayInfo{UserId: userID, Billing: billing}

	require.NoError(t, PersistAndSettleTaskSubmission(taskBillingTestContext(), info, task))
	assert.Equal(t, model.TaskBillingStatusReady, task.BillingStatus)
	assert.True(t, task.BillingReady())

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusReady, persisted.BillingStatus)
	assert.Equal(t, model.TaskAggregateUsageAccounted, persisted.PrivateData.AggregateUsageState)
	require.NotNil(t, persisted.PrivateData.SubmissionBilling)
	assert.Empty(t, persisted.PrivateData.SubmissionBilling.Failure)
	assert.Equal(t, 100, persisted.PrivateData.SubmissionBilling.FundingQuota)
	assert.Equal(t, quota, persisted.PrivateData.SubmissionBilling.TargetQuota)

	_, exists, err := model.GetByTaskId(userID, task.TaskID)
	require.NoError(t, err)
	assert.True(t, exists)
	require.Len(t, model.GetAllUnFinishSyncTasks(10), 1)
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, quota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(quota), getChannelUsedQuota(t, channelID))
}

func TestPersistAndSettleTaskSubmissionBaselineFailureStaysManualAndRollsBackAggregates(t *testing.T) {
	truncate(t)

	const userID, missingChannelID, quota = 69, 69, 150
	seedUser(t, userID, 1_000)
	task := makeTask(userID, missingChannelID, quota, 0, BillingSourceWallet, 0)
	task.PrivateData.AggregateUsageState = ""
	billing := &taskSubmissionBillingRecorder{taskID: task.TaskID, preConsumedQuota: 100}
	info := &relaycommon.RelayInfo{UserId: userID, Billing: billing}

	err := PersistAndSettleTaskSubmission(taskBillingTestContext(), info, task)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "record task aggregate baseline")
	assert.Nil(t, info.Billing, "the request defer must not refund after settlement succeeded")

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusManualReview, persisted.BillingStatus)
	assert.Equal(t, quota, persisted.Quota)
	require.NotNil(t, persisted.PrivateData.SubmissionBilling)
	assert.Equal(t, "aggregate_baseline_failed", persisted.PrivateData.SubmissionBilling.Failure)
	assert.Empty(t, model.GetAllUnFinishSyncTasks(10))
	_, exists, getErr := model.GetByTaskId(userID, task.TaskID)
	require.NoError(t, getErr)
	assert.False(t, exists)
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota, "the failed baseline transaction must roll back its user aggregate")
	assert.Zero(t, requestCount)
}

func TestPersistAndSettleTaskSubmissionPlaygroundNeverCreditsTokenOnRefund(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID, quota = 73, 73, 73, 100
	seedUser(t, userID, 900)
	seedToken(t, tokenID, userID, "sk-playground-task", 500)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, quota, tokenID, BillingSourceWallet, 0)
	task.PrivateData.AggregateUsageState = ""
	billing := &taskSubmissionBillingRecorder{taskID: task.TaskID, preConsumedQuota: quota}
	info := &relaycommon.RelayInfo{
		UserId: userID, TokenId: tokenID, TokenKey: "sk-playground-task",
		IsPlayground: true, Billing: billing,
	}

	require.NoError(t, PersistAndSettleTaskSubmission(taskBillingTestContext(), info, task))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	require.NotNil(t, persisted.TokenCharged)
	assert.False(t, *persisted.TokenCharged)
	assert.False(t, persisted.TokenBillingEnabled())
	assert.Equal(t, tokenID, persisted.PrivateData.TokenId, "the audit identity is retained even though no token quota was charged")
	assert.Zero(t, getTokenUsedQuota(t, tokenID))

	assert.True(t, RefundTaskQuota(context.Background(), &persisted, "playground task failed"))
	assert.Equal(t, 1_000, getUserQuota(t, userID))
	assert.Equal(t, 500, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID), "refund must not mint token quota that playground never consumed")
	assert.Zero(t, getTaskQuota(t, task.ID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Zero(t, log.TokenId)
}

func TestPersistAndSettleTaskSubmissionPartialSettlementSnapshotBlocksAutomaticRecovery(t *testing.T) {
	for _, testCase := range []struct {
		name                 string
		actualQuota          int
		expectedFundingQuota int
		expectedFundingCalls []int
	}{
		{name: "additional charge", actualQuota: 150, expectedFundingQuota: 150, expectedFundingCalls: []int{50, -50}},
		{name: "partial refund", actualQuota: 50, expectedFundingQuota: 50, expectedFundingCalls: []int{-50, 50}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)

			const userID, tokenID, channelID, preConsumed = 74, 74, 74, 100
			seedUser(t, userID, 900)
			seedToken(t, tokenID, userID, "sk-partial-submission", 900)
			seedChannel(t, channelID)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).
				Update("used_quota", preConsumed).Error)
			require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_partial_submission_token BEFORE UPDATE ON tokens
				WHEN OLD.id = 74 BEGIN SELECT RAISE(ABORT, 'forced token settlement failure'); END;`).Error)
			t.Cleanup(func() { model.DB.Exec("DROP TRIGGER IF EXISTS fail_partial_submission_token") })

			funding := &scriptedTaskFunding{rollbackErr: errors.New("forced funding rollback failure")}
			info := &relaycommon.RelayInfo{
				UserId: userID, TokenId: tokenID, TokenKey: "sk-partial-submission",
			}
			session := &BillingSession{
				relayInfo: info, funding: funding,
				preConsumedQuota: preConsumed, fundingConsumed: preConsumed, tokenConsumed: preConsumed,
			}
			info.Billing = session
			task := makeTask(userID, channelID, testCase.actualQuota, tokenID, BillingSourceWallet, 0)
			task.PrivateData.AggregateUsageState = ""

			err := PersistAndSettleTaskSubmission(taskBillingTestContext(), info, task)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "forced token settlement failure")
			assert.Contains(t, err.Error(), "forced funding rollback failure")
			assert.Equal(t, testCase.expectedFundingCalls, funding.calls())
			assert.Nil(t, info.Billing)

			var restarted model.Task
			require.NoError(t, model.DB.First(&restarted, task.ID).Error)
			assert.Equal(t, model.TaskBillingStatusManualReview, restarted.BillingStatus)
			require.NotNil(t, restarted.TokenCharged)
			assert.True(t, *restarted.TokenCharged)
			require.NotNil(t, restarted.PrivateData.SubmissionBilling)
			snapshot := restarted.PrivateData.SubmissionBilling
			assert.Equal(t, preConsumed, snapshot.PreConsumedQuota)
			assert.Equal(t, testCase.actualQuota, snapshot.TargetQuota)
			assert.Equal(t, testCase.expectedFundingQuota, snapshot.FundingQuota)
			assert.Equal(t, preConsumed, snapshot.TokenQuota)
			assert.True(t, snapshot.FundingUncertain)
			assert.True(t, snapshot.TokenUncertain)
			assert.Equal(t, "settlement_failed", snapshot.Failure)

			assert.False(t, RefundTaskQuota(context.Background(), &restarted, "automatic retry after restart"))
			RecalculateTaskQuota(context.Background(), &restarted, 0, "automatic retry after restart")
			assert.Equal(t, testCase.actualQuota, getTaskQuota(t, task.ID))
			assert.Equal(t, 900, getUserQuota(t, userID))
			assert.Equal(t, 900, getTokenRemainQuota(t, tokenID))
			assert.Equal(t, preConsumed, getTokenUsedQuota(t, tokenID))
			assert.Empty(t, model.GetAllUnFinishSyncTasks(10))
		})
	}
}

func TestLogTaskConsumptionPersistsAggregateBaselineWithBatchEnabled(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 70, 70, 70
	const quota, tokenRemain = 2_500, 7_500
	seedUser(t, userID, 10_000)
	seedToken(t, tokenID, userID, "sk-task-baseline", tokenRemain)
	seedChannel(t, channelID)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).
		Update("used_quota", quota).Error)

	task := makeTask(userID, channelID, quota, tokenID, BillingSourceWallet, 0)
	task.PrivateData.AggregateUsageState = ""
	require.NoError(t, model.DB.Create(task).Error)

	previousBatchUpdateEnabled := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() { common.BatchUpdateEnabled = previousBatchUpdateEnabled })

	info := &relaycommon.RelayInfo{
		UserId:          userID,
		TokenId:         tokenID,
		UsingGroup:      "default",
		OriginModelName: "test-model",
		PriceData: types.PriceData{
			Quota:          quota,
			GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
		},
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channelID},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			Action: "generate",
		},
	}
	require.NoError(t, LogTaskConsumption(taskBillingTestContext(), info, task))

	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, quota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(quota), getChannelUsedQuota(t, channelID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, quota, getTokenUsedQuota(t, tokenID))

	var persisted model.Task
	require.NoError(t, model.DB.Select("private_data").First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskAggregateUsageAccounted, persisted.PrivateData.AggregateUsageState)
	assert.Equal(t, model.TaskAggregateUsageAccounted, task.PrivateData.AggregateUsageState)

	ledger, err := model.GetTaskBillingStage(
		model.TaskBillingTypeTask, task.ID, "submit", model.TaskBillingStageAggregateBaseline,
	)
	require.NoError(t, err)
	require.NotNil(t, ledger)
	assert.Equal(t, quota, ledger.Delta)
	assert.Equal(t, quota, ledger.TokenUsedDelta)
	assert.Equal(t, 1, ledger.RequestCountDelta)
}

func TestPriceDataOtherRatiosFilterAndSnapshot(t *testing.T) {
	priceData := types.PriceData{}

	priceData.AddOtherRatio("zero", 0)
	priceData.AddOtherRatio("negative", -0.5)
	priceData.AddOtherRatio("nan", math.NaN())
	priceData.AddOtherRatio("inf", math.Inf(1))
	priceData.AddOtherRatio("one", 1)
	priceData.AddOtherRatio("positive", 2.5)

	ratios := priceData.OtherRatios()
	require.Len(t, ratios, 2)
	assert.Equal(t, 1.0, ratios["one"])
	assert.Equal(t, 2.5, ratios["positive"])
	assert.True(t, priceData.HasOtherRatio("one"))
	assert.False(t, priceData.HasOtherRatio("zero"))

	ratios["positive"] = 99
	ratios["new"] = 3
	nextSnapshot := priceData.OtherRatios()
	assert.Equal(t, 2.5, nextSnapshot["positive"])
	assert.NotContains(t, nextSnapshot, "new")
}

func TestPriceDataReplaceAndApplyOtherRatios(t *testing.T) {
	priceData := types.PriceData{}

	replaced := priceData.ReplaceOtherRatios(map[string]float64{
		"zero":     0,
		"negative": -3,
		"nan":      math.NaN(),
		"inf":      math.Inf(1),
		"one":      1,
		"duration": 2,
		"size":     1.5,
	})

	require.True(t, replaced)
	assert.Equal(t, 3.0, priceData.OtherRatioMultiplier())
	assert.Equal(t, 30.0, priceData.ApplyOtherRatiosToFloat(10))
	assert.Equal(t, 10.0, priceData.RemoveOtherRatiosFromFloat(30))
	assert.True(t, decimal.NewFromInt(30).Equal(priceData.ApplyOtherRatiosToDecimal(decimal.NewFromInt(10))))

	replaced = priceData.ReplaceOtherRatios(map[string]float64{
		"zero": 0,
		"nan":  math.NaN(),
	})

	require.False(t, replaced)
	assert.Nil(t, priceData.OtherRatios())
	assert.Equal(t, 1.0, priceData.OtherRatioMultiplier())
}

func TestTaskBillingOtherFiltersHistoricalOtherRatios(t *testing.T) {
	task := makeTask(1, 1, 100, 0, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.OtherRatios = map[string]float64{
		"seconds":  2,
		"identity": 1,
		"zero":     0,
		"negative": -1,
		"nan":      math.NaN(),
		"inf":      math.Inf(1),
	}

	other := taskBillingOther(task)

	assert.Equal(t, 2.0, other["seconds"])
	assert.Equal(t, 1.0, other["identity"])
	assert.NotContains(t, other, "zero")
	assert.NotContains(t, other, "negative")
	assert.NotContains(t, other, "nan")
	assert.NotContains(t, other, "inf")
}

func TestTaskBillingContextPriceDataFiltersMultiplier(t *testing.T) {
	priceData := taskBillingContextPriceData(&model.TaskBillingContext{
		OtherRatios: map[string]float64{
			"seconds":  2,
			"size":     3,
			"identity": 1,
			"zero":     0,
			"negative": -1,
			"nan":      math.NaN(),
			"inf":      math.Inf(1),
		},
	})

	require.NotNil(t, priceData)
	assert.Equal(t, 6.0, priceData.OtherRatioMultiplier())
	assert.Equal(t, map[string]float64{
		"seconds":  2,
		"size":     3,
		"identity": 1,
	}, priceData.OtherRatios())
}

// ---------------------------------------------------------------------------
// Read-back helpers
// ---------------------------------------------------------------------------

func getUserQuota(t *testing.T, id int) int {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("quota").Where("id = ?", id).First(&user).Error)
	return user.Quota
}

func getUserUsageAccounting(t *testing.T, id int) (int, int) {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.Select("used_quota", "request_count").Where("id = ?", id).First(&user).Error)
	return user.UsedQuota, user.RequestCount
}

func getChannelUsedQuota(t *testing.T, id int) int64 {
	t.Helper()
	var channel model.Channel
	require.NoError(t, model.DB.Select("used_quota").Where("id = ?", id).First(&channel).Error)
	return channel.UsedQuota
}

func getTokenRemainQuota(t *testing.T, id int) int {
	t.Helper()
	var token model.Token
	require.NoError(t, model.DB.Select("remain_quota").Where("id = ?", id).First(&token).Error)
	return token.RemainQuota
}

func getTokenUsedQuota(t *testing.T, id int) int {
	t.Helper()
	var token model.Token
	require.NoError(t, model.DB.Select("used_quota").Where("id = ?", id).First(&token).Error)
	return token.UsedQuota
}

func getSubscriptionUsed(t *testing.T, id int) int64 {
	t.Helper()
	var sub model.UserSubscription
	require.NoError(t, model.DB.Select("amount_used").Where("id = ?", id).First(&sub).Error)
	return sub.AmountUsed
}

func getTaskQuota(t *testing.T, id int64) int {
	t.Helper()
	var task model.Task
	require.NoError(t, model.DB.Select("quota").Where("id = ?", id).First(&task).Error)
	return task.Quota
}

func getMidjourneyTask(t *testing.T, id int) model.Midjourney {
	t.Helper()
	var task model.Midjourney
	require.NoError(t, model.DB.First(&task, id).Error)
	return task
}

func getLastLog(t *testing.T) *model.Log {
	t.Helper()
	var log model.Log
	err := model.LOG_DB.Order("id desc").First(&log).Error
	if err != nil {
		return nil
	}
	return &log
}

func countLogs(t *testing.T) int64 {
	t.Helper()
	var count int64
	model.LOG_DB.Model(&model.Log{}).Count(&count)
	return count
}

// ===========================================================================
// Legacy Midjourney billing tests
// ===========================================================================

func TestPrepareMidjourneyTaskBillingKeepsUnbilledMarkerClear(t *testing.T) {
	task := &model.Midjourney{Quota: 900, TokenId: 7, BillingChannelId: 8}

	prepared, err := PrepareMidjourneyTaskBilling(&relaycommon.RelayInfo{}, task, 900, false)

	require.NoError(t, err)
	assert.False(t, prepared)
	assert.Zero(t, task.Quota)
	assert.Zero(t, task.TokenId)
	assert.Zero(t, task.BillingChannelId)
}

func TestSettleMidjourneyTaskBillingRequiresPersistedTask(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 49, 49, 49
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-unpersisted", initialTokenQuota)
	seedChannel(t, channelID)

	relayInfo := &relaycommon.RelayInfo{
		UserId:    userID,
		TokenId:   tokenID,
		TokenKey:  "sk-midjourney-unpersisted",
		UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: channelID,
		},
	}
	task := &model.Midjourney{UserId: userID, ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)

	require.Error(t, err)
	assert.False(t, billed)
	assert.Equal(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
}

func TestMidjourneyRefundRestoresEveryAccountingElementOnBillingChannel(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, billingChannelID, executionChannelID = 50, 50, 50, 51
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney", initialTokenQuota)
	seedChannel(t, billingChannelID)
	seedChannel(t, executionChannelID)

	relayInfo := &relaycommon.RelayInfo{
		UserId:     userID,
		TokenId:    tokenID,
		TokenKey:   "sk-midjourney",
		UserQuota:  initialUserQuota,
		UsingGroup: "default",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: billingChannelID,
		},
	}
	task := &model.Midjourney{
		UserId:    userID,
		Action:    "IMAGINE",
		MjId:      "mj-accounting-refund",
		ChannelId: executionChannelID,
		Progress:  "0%",
	}

	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	assert.Equal(t, chargedQuota, task.Quota)
	assert.Zero(t, task.TokenId)
	assert.Equal(t, billingChannelID, task.BillingChannelId)
	require.NoError(t, task.Insert())

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)
	require.NoError(t, err)
	require.True(t, billed)
	assert.Equal(t, initialUserQuota-chargedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota-chargedQuota, getTokenRemainQuota(t, tokenID))
	persisted := getMidjourneyTask(t, task.Id)
	assert.Equal(t, chargedQuota, persisted.Quota)
	assert.Equal(t, tokenID, persisted.TokenId)
	assert.Equal(t, billingChannelID, persisted.BillingChannelId)

	seedChargedAccounting(t, userID, billingChannelID, tokenID, chargedQuota, 1)

	assert.True(t, RefundMidjourneyQuota(ctx, task, "构图失败"))
	assert.Equal(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, billingChannelID))
	assert.Zero(t, getChannelUsedQuota(t, executionChannelID))

	persisted = getMidjourneyTask(t, task.Id)
	assert.Zero(t, persisted.Quota)
	assert.Equal(t, tokenID, persisted.TokenId)
	assert.Equal(t, billingChannelID, persisted.BillingChannelId)
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, chargedQuota, log.Quota)
	assert.Equal(t, tokenID, log.TokenId)
	assert.Equal(t, billingChannelID, log.ChannelId)

	assert.True(t, RefundMidjourneyQuota(ctx, task, "duplicate poll"))
	assert.Equal(t, int64(1), countLogs(t))
}

func TestSettleMidjourneyTaskBillingFundingFailureClearsMarkers(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 52, 52, 52
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-funding-failure", initialTokenQuota)
	seedChannel(t, channelID)

	relayInfo := &relaycommon.RelayInfo{
		UserId:    userID,
		TokenId:   tokenID,
		TokenKey:  "sk-midjourney-funding-failure",
		UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: channelID,
		},
	}
	task := &model.Midjourney{UserId: userID, MjId: "mj-funding-failure", ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	require.NoError(t, task.Insert())

	require.NoError(t, model.DB.Exec(`
		CREATE TRIGGER fail_midjourney_user_update
		BEFORE UPDATE ON users
		WHEN OLD.id = 52
		BEGIN
			SELECT RAISE(ABORT, 'forced user quota failure');
		END;
	`).Error)
	t.Cleanup(func() {
		model.DB.Exec("DROP TRIGGER IF EXISTS fail_midjourney_user_update")
	})

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)

	require.Error(t, err)
	assert.False(t, billed)
	assert.Equal(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	persisted := getMidjourneyTask(t, task.Id)
	assert.Zero(t, persisted.Quota)
	assert.Zero(t, persisted.TokenId)
	assert.Zero(t, persisted.BillingChannelId)
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Zero(t, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))
	assert.Zero(t, countLogs(t))
}

func TestSettleMidjourneyTaskBillingTokenFailureCompensatesFunding(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 53, 53, 53
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-token-failure", initialTokenQuota)
	seedChannel(t, channelID)

	relayInfo := &relaycommon.RelayInfo{
		UserId:    userID,
		TokenId:   tokenID,
		TokenKey:  "sk-midjourney-token-failure",
		UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelId: channelID,
		},
	}
	task := &model.Midjourney{UserId: userID, MjId: "mj-token-failure", ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	require.NoError(t, task.Insert())

	require.NoError(t, model.DB.Exec(`
		CREATE TRIGGER fail_midjourney_token_update
		BEFORE UPDATE ON tokens
		WHEN OLD.id = 53
		BEGIN
			SELECT RAISE(ABORT, 'forced token quota failure');
		END;
	`).Error)
	t.Cleanup(func() {
		model.DB.Exec("DROP TRIGGER IF EXISTS fail_midjourney_token_update")
	})

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)

	require.Error(t, err)
	require.False(t, billed)
	assert.Equal(t, initialUserQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	persisted := getMidjourneyTask(t, task.Id)
	assert.Zero(t, persisted.Quota)
	assert.Zero(t, persisted.TokenId)
	assert.Equal(t, channelID, persisted.BillingChannelId)
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Zero(t, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))
	assert.Zero(t, countLogs(t))
}

func TestSettleMidjourneyRetryRecoversPartialCompensationWithoutFreeTask(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 55, 55, 55
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-partial-rollback", initialTokenQuota)
	seedChannel(t, channelID)
	relayInfo := &relaycommon.RelayInfo{
		UserId: userID, TokenId: tokenID, TokenKey: "sk-midjourney-partial-rollback", UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channelID},
	}
	task := &model.Midjourney{UserId: userID, MjId: "mj-partial-rollback", ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	require.NoError(t, task.Insert())

	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_midjourney_finalize BEFORE UPDATE OF used_quota ON channels
		WHEN OLD.id = 55 BEGIN SELECT RAISE(ABORT, 'forced finalize failure'); END;`).Error)
	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_midjourney_funding_refund BEFORE UPDATE OF quota ON users
		WHEN OLD.id = 55 AND NEW.quota > OLD.quota BEGIN SELECT RAISE(ABORT, 'forced funding compensation failure'); END;`).Error)
	t.Cleanup(func() {
		model.DB.Exec("DROP TRIGGER IF EXISTS fail_midjourney_finalize")
		model.DB.Exec("DROP TRIGGER IF EXISTS fail_midjourney_funding_refund")
	})

	billed, err := SettleMidjourneyTaskBilling(relayInfo, task, prepared)
	require.Error(t, err)
	assert.False(t, billed)
	assert.Equal(t, initialUserQuota-chargedQuota, getUserQuota(t, userID), "the un-compensated funding stage stays journaled")
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID), "the token compensation committed")
	funding, getErr := model.GetTaskBillingStageRecord(model.TaskBillingTypeMidjourney, int64(task.Id), "submit", model.TaskBillingStageFunding)
	require.NoError(t, getErr)
	require.NotNil(t, funding)
	assert.False(t, funding.Undone)
	token, getErr := model.GetTaskBillingStageRecord(model.TaskBillingTypeMidjourney, int64(task.Id), "submit", model.TaskBillingStageToken)
	require.NoError(t, getErr)
	require.NotNil(t, token)
	assert.True(t, token.Undone)

	require.NoError(t, model.DB.Exec("DROP TRIGGER fail_midjourney_finalize").Error)
	require.NoError(t, model.DB.Exec("DROP TRIGGER fail_midjourney_funding_refund").Error)
	billed, err = SettleMidjourneyTaskBilling(relayInfo, task, prepared)
	require.NoError(t, err)
	require.True(t, billed)
	assert.Equal(t, initialUserQuota-chargedQuota, getUserQuota(t, userID), "funding must not run twice")
	assert.Equal(t, initialTokenQuota-chargedQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, chargedQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, chargedQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(chargedQuota), getChannelUsedQuota(t, channelID))
}

func TestRefundMidjourneyQuotaRejectsPendingJournalAwareSubmit(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 56, 56, 56
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-pending", initialTokenQuota)
	seedChannel(t, channelID)
	relayInfo := &relaycommon.RelayInfo{
		UserId: userID, TokenId: tokenID, TokenKey: "sk-midjourney-pending", UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channelID},
	}
	task := &model.Midjourney{UserId: userID, MjId: "mj-pending-submit", ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	require.NoError(t, task.Insert())

	assert.False(t, RefundMidjourneyQuota(ctx, task, "callback before submit billing"))
	assert.Equal(t, initialUserQuota, getUserQuota(t, userID), "an uncharged prepared marker is not a legacy refund")
	assert.Zero(t, countLogs(t))

	funding := model.TaskBillingStageParams{
		TaskType: model.TaskBillingTypeMidjourney, TaskRecordId: int64(task.Id),
		Operation: "submit", Stage: model.TaskBillingStageFunding,
		Delta: chargedQuota, TargetQuota: chargedQuota, RequestCountDelta: 1,
		UserId: userID, TokenId: tokenID, TokenKey: relayInfo.TokenKey,
		ChannelId: channelID, BillingSource: BillingSourceWallet,
	}
	applied, err := model.ApplyTaskBillingStage(funding)
	require.NoError(t, err)
	require.True(t, applied)
	assert.False(t, RefundMidjourneyQuota(ctx, task, "callback during submit billing"))
	assert.Equal(t, initialUserQuota-chargedQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, countLogs(t))
}

func TestMidjourneyRefundRacingSubmitIsNeverPartiallyAccounted(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 57, 57, 57
	const initialUserQuota, initialTokenQuota, chargedQuota = 10000, 5000, 3000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-midjourney-race", initialTokenQuota)
	seedChannel(t, channelID)
	relayInfo := &relaycommon.RelayInfo{
		UserId: userID, TokenId: tokenID, TokenKey: "sk-midjourney-race", UserQuota: initialUserQuota,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channelID},
	}
	task := &model.Midjourney{UserId: userID, MjId: "mj-submit-refund-race", ChannelId: channelID}
	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, chargedQuota, true)
	require.NoError(t, err)
	require.True(t, prepared)
	require.NoError(t, task.Insert())

	funding := model.TaskBillingStageParams{
		TaskType: model.TaskBillingTypeMidjourney, TaskRecordId: int64(task.Id),
		Operation: "submit", Stage: model.TaskBillingStageFunding,
		Delta: chargedQuota, TargetQuota: chargedQuota, RequestCountDelta: 1,
		UserId: userID, TokenId: tokenID, TokenKey: relayInfo.TokenKey,
		ChannelId: channelID, BillingSource: BillingSourceWallet,
	}
	applied, err := model.ApplyTaskBillingStage(funding)
	require.NoError(t, err)
	require.True(t, applied)

	settleTask := getMidjourneyTask(t, task.Id)
	refundTask := settleTask
	start := make(chan struct{})
	var wg sync.WaitGroup
	var billed, refunded bool
	var settleErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		billed, settleErr = SettleMidjourneyTaskBilling(relayInfo, &settleTask, prepared)
	}()
	go func() {
		defer wg.Done()
		<-start
		refunded = RefundMidjourneyQuota(ctx, &refundTask, "concurrent callback")
	}()
	close(start)
	wg.Wait()
	require.NoError(t, settleErr)
	require.True(t, billed)

	persisted := getMidjourneyTask(t, task.Id)
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	if refunded {
		assert.Zero(t, persisted.Quota)
		assert.Equal(t, initialUserQuota, getUserQuota(t, userID))
		assert.Equal(t, initialTokenQuota, getTokenRemainQuota(t, tokenID))
		assert.Zero(t, getTokenUsedQuota(t, tokenID))
		assert.Zero(t, usedQuota)
		assert.Equal(t, 1, requestCount)
		assert.Zero(t, getChannelUsedQuota(t, channelID))
		assert.Equal(t, int64(1), countLogs(t))
	} else {
		assert.Equal(t, chargedQuota, persisted.Quota)
		assert.Equal(t, initialUserQuota-chargedQuota, getUserQuota(t, userID))
		assert.Equal(t, initialTokenQuota-chargedQuota, getTokenRemainQuota(t, tokenID))
		assert.Equal(t, chargedQuota, getTokenUsedQuota(t, tokenID))
		assert.Equal(t, chargedQuota, usedQuota)
		assert.Equal(t, 1, requestCount)
		assert.Equal(t, int64(chargedQuota), getChannelUsedQuota(t, channelID))
		assert.Zero(t, countLogs(t))
	}
}

func TestPrepareMidjourneyTaskBillingRejectsSubscriptionBeforeCharge(t *testing.T) {
	task := &model.Midjourney{Quota: 900, TokenId: 7, BillingChannelId: 8}
	relayInfo := &relaycommon.RelayInfo{BillingSource: BillingSourceSubscription, SubscriptionId: 1}

	prepared, err := PrepareMidjourneyTaskBilling(relayInfo, task, 900, true)

	require.Error(t, err)
	assert.False(t, prepared)
	assert.Zero(t, task.Quota)
	assert.Zero(t, task.TokenId)
	assert.Zero(t, task.BillingChannelId)
}

func TestRefundMidjourneyQuotaUsesLegacyChannelFallbackWithoutTokenAdjustment(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 54, 54, 54
	const walletAfterCharge, tokenQuota, chargedQuota = 7000, 5000, 3000
	seedUser(t, userID, walletAfterCharge)
	seedToken(t, tokenID, userID, "sk-midjourney-legacy", tokenQuota)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, 0, chargedQuota, 1)
	task := &model.Midjourney{
		UserId:    userID,
		MjId:      "mj-legacy-fallback",
		Action:    "IMAGINE",
		ChannelId: channelID,
		Quota:     chargedQuota,
		TokenId:   0,
		Progress:  "0%",
	}
	require.NoError(t, task.Insert())

	assert.True(t, RefundMidjourneyQuota(ctx, task, "legacy failure"))

	assert.Equal(t, walletAfterCharge+chargedQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenQuota, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, channelID, log.ChannelId)
	assert.Zero(t, log.TokenId)
}

// ===========================================================================
// RefundTaskQuota tests
// ===========================================================================

func TestRefundTaskQuota_Wallet(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 1, 1, 1
	const initQuota, preConsumed = 10000, 3000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-test-key", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "task failed: upstream error"))

	// User quota should increase by preConsumed
	assert.Equal(t, initQuota+preConsumed, getUserQuota(t, userID))

	// Token remain_quota should increase, used_quota should decrease
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	// A refund log should be created
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumed, log.Quota)
	assert.Equal(t, "test-model", log.ModelName)
	var other map[string]interface{}
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, true, other["is_task"])
	assert.Zero(t, task.Quota)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

func TestRefundTaskQuota_Subscription(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID, subID = 2, 2, 2, 1
	const preConsumed = 2000
	const subTotal, subUsed int64 = 100000, 50000
	const tokenRemain = 8000

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-key", tokenRemain)
	seedChannel(t, channelID)
	seedSubscription(t, subID, userID, subTotal, subUsed)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, subID)
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "subscription task failed"))

	// Subscription used should decrease by preConsumed
	assert.Equal(t, subUsed-int64(preConsumed), getSubscriptionUsed(t, subID))

	// Token should also be refunded
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

func TestRefundTaskQuota_ZeroQuota(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID = 3
	seedUser(t, userID, 5000)

	task := makeTask(userID, 0, 0, 0, BillingSourceWallet, 0)

	assert.True(t, RefundTaskQuota(ctx, task, "zero quota task"))

	// No change to user quota
	assert.Equal(t, 5000, getUserQuota(t, userID))

	// No log created
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRefundTaskQuota_NoToken(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID = 4, 4
	const initQuota, preConsumed = 10000, 1500

	seedUser(t, userID, initQuota)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0) // TokenId=0
	require.NoError(t, model.DB.Create(task).Error)

	assert.True(t, RefundTaskQuota(ctx, task, "no token task failed"))

	// User quota refunded
	assert.Equal(t, initQuota+preConsumed, getUserQuota(t, userID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	// Log created
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Zero(t, getTaskQuota(t, task.ID))
}

func TestRefundTaskQuota_FundingFailureKeepsAccountingAndPendingMarker(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID, preConsumed = 5, 5, 1200
	seedUser(t, userID, 5000)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)
	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceSubscription, 9999)
	task.Status = model.TaskStatusFailure
	require.NoError(t, model.DB.Create(task).Error)

	assert.False(t, RefundTaskQuota(ctx, task, "subscription missing"))
	assert.Equal(t, 5000, getUserQuota(t, userID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, preConsumed, getTaskQuota(t, task.ID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, preConsumed, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(preConsumed), getChannelUsedQuota(t, channelID))
	assert.Equal(t, int64(0), countLogs(t))
}

// ===========================================================================
// RecalculateTaskQuota tests
// ===========================================================================

func TestRecalculate_PositiveDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 10, 10, 10
	const initQuota, preConsumed = 10000, 2000
	const actualQuota = 3000 // under-charged by 1000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-recalc-pos", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, actualQuota, "adaptor adjustment")

	// User quota should decrease by the delta (1000 additional charge)
	assert.Equal(t, initQuota-(actualQuota-preConsumed), getUserQuota(t, userID))

	// Token should also be charged the delta
	assert.Equal(t, tokenRemain-(actualQuota-preConsumed), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota should be updated to actualQuota
	assert.Equal(t, actualQuota, task.Quota)

	// Log type should be Consume (additional charge)
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeConsume, log.Type)
	assert.Equal(t, actualQuota-preConsumed, log.Quota)
	var other map[string]interface{}
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, true, other["is_task"])
}

func TestRecalculate_NegativeDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 11, 11, 11
	const initQuota, preConsumed = 10000, 5000
	const actualQuota = 3000 // over-charged by 2000
	const tokenRemain = 5000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-recalc-neg", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, actualQuota, "adaptor adjustment")

	// User quota should increase by abs(delta) = 2000 (refund overpayment)
	assert.Equal(t, initQuota+(preConsumed-actualQuota), getUserQuota(t, userID))

	// Token should be refunded the difference
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota updated
	assert.Equal(t, actualQuota, task.Quota)

	// Log type should be Refund
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumed-actualQuota, log.Quota)
	var other map[string]interface{}
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, true, other["is_task"])
}

func TestRecalculate_ZeroDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID = 12
	const initQuota, preConsumed = 10000, 3000

	seedUser(t, userID, initQuota)

	task := makeTask(userID, 0, preConsumed, 0, BillingSourceWallet, 0)

	RecalculateTaskQuota(ctx, task, preConsumed, "exact match")

	// No change to user quota
	assert.Equal(t, initQuota, getUserQuota(t, userID))

	// No log created (delta is zero)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestRecalculate_ActualQuotaZero(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 13, 13, 13
	const initQuota, tokenRemain, preConsumed = 10000, 5000, 3000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-recalc-zero", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, 0, "zero actual")

	assert.Equal(t, initQuota+preConsumed, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))
	assert.Zero(t, getTaskQuota(t, task.ID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumed, log.Quota)
}

func TestRecalculateTaskQuotaByTokensPricingRatios(t *testing.T) {
	previousModelRatios := ratio_setting.ModelRatio2JSONString()
	previousGroupRatios := ratio_setting.GroupRatio2JSONString()
	previousGroupGroupRatios := ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousModelRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(previousGroupGroupRatios))
	})

	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"test-model":9}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"routed":3}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(
		`{"default":{"routed":13},"account":{"routed":4},"routed":{"routed":7}}`,
	))

	t.Run("uses the submission pricing snapshot", func(t *testing.T) {
		truncate(t)
		const userID, channelID = 80, 80
		const initialQuota, preConsumed, totalTokens, actualQuota = 10_000, 100, 100, 600

		seedUser(t, userID, initialQuota)
		seedChannel(t, channelID)
		seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)
		task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0)
		task.Group = "routed"
		task.PrivateData.BillingContext.ModelRatio = 2
		task.PrivateData.BillingContext.GroupRatio = 3
		require.NoError(t, model.DB.Create(task).Error)

		RecalculateTaskQuotaByTokens(context.Background(), task, totalTokens)

		assert.Equal(t, actualQuota, task.Quota)
		assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
		assert.Equal(t, initialQuota-(actualQuota-preConsumed), getUserQuota(t, userID))
		usedQuota, requestCount := getUserUsageAccounting(t, userID)
		assert.Equal(t, actualQuota, usedQuota)
		assert.Equal(t, 1, requestCount)
		assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))
		log := getLastLog(t)
		require.NotNil(t, log)
		assert.Equal(t, model.LogTypeConsume, log.Type)
		assert.Equal(t, actualQuota-preConsumed, log.Quota)
	})

	t.Run("keeps an explicit zero group ratio", func(t *testing.T) {
		truncate(t)
		const userID, channelID = 81, 81
		const initialQuota, preConsumed, totalTokens = 10_000, 400, 100

		seedUser(t, userID, initialQuota)
		seedChannel(t, channelID)
		seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)
		task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0)
		task.Group = "routed"
		task.PrivateData.BillingContext.ModelRatio = 2
		task.PrivateData.BillingContext.GroupRatio = 0
		require.NoError(t, model.DB.Create(task).Error)

		RecalculateTaskQuotaByTokens(context.Background(), task, totalTokens)

		assert.Zero(t, task.Quota)
		assert.Zero(t, getTaskQuota(t, task.ID))
		assert.Equal(t, initialQuota+preConsumed, getUserQuota(t, userID))
		usedQuota, requestCount := getUserUsageAccounting(t, userID)
		assert.Zero(t, usedQuota)
		assert.Equal(t, 1, requestCount)
		assert.Zero(t, getChannelUsedQuota(t, channelID))
		log := getLastLog(t)
		require.NotNil(t, log)
		assert.Equal(t, model.LogTypeRefund, log.Type)
		assert.Equal(t, preConsumed, log.Quota)
	})

	t.Run("legacy task uses user group to routed group override", func(t *testing.T) {
		truncate(t)
		const userID, channelID = 82, 82
		const initialQuota, preConsumed, totalTokens, actualQuota = 10_000, 1_000, 100, 3_600

		user := &model.User{
			Id: userID, Username: "legacy_group_user", Quota: initialQuota,
			Status: common.UserStatusEnabled, Group: "account",
		}
		require.NoError(t, model.DB.Create(user).Error)
		seedChannel(t, channelID)
		seedChargedAccounting(t, userID, channelID, 0, preConsumed, 1)
		task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0)
		task.Group = "routed"
		task.PrivateData.BillingContext = nil
		require.NoError(t, model.DB.Create(task).Error)

		RecalculateTaskQuotaByTokens(context.Background(), task, totalTokens)

		assert.Equal(t, actualQuota, task.Quota)
		assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
		assert.Equal(t, initialQuota-(actualQuota-preConsumed), getUserQuota(t, userID))
		usedQuota, requestCount := getUserUsageAccounting(t, userID)
		assert.Equal(t, actualQuota, usedQuota)
		assert.Equal(t, 1, requestCount)
		assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))
		log := getLastLog(t)
		require.NotNil(t, log)
		assert.Equal(t, actualQuota-preConsumed, log.Quota)
	})
}

func TestLegacyUnknownTaskNeverMutatesSharedUsageAggregates(t *testing.T) {
	const preConsumed = 5_000
	for _, currentUsed := range []int{0, preConsumed - 1, preConsumed, preConsumed + 1, 9_000} {
		currentUsed := currentUsed
		t.Run(fmt.Sprintf("current_%d", currentUsed), func(t *testing.T) {
			truncate(t)
			ctx := context.Background()

			const userID, tokenID, channelID = 71, 71, 71
			const initialUserQuota, initialTokenRemain = 10_000, 8_000
			seedUser(t, userID, initialUserQuota)
			seedToken(t, tokenID, userID, "sk-legacy-unknown", initialTokenRemain)
			seedChannel(t, channelID)
			require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Updates(map[string]any{
				"used_quota":    currentUsed,
				"request_count": 7,
			}).Error)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).
				Update("used_quota", currentUsed).Error)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channelID).
				Update("used_quota", currentUsed).Error)

			task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
			task.PrivateData.AggregateUsageState = ""
			require.NoError(t, model.DB.Create(task).Error)

			RecalculateTaskQuota(ctx, task, 3_000, "legacy first settlement")
			assert.Equal(t, initialUserQuota+2_000, getUserQuota(t, userID))
			assert.Equal(t, initialTokenRemain+2_000, getTokenRemainQuota(t, tokenID))
			assert.Equal(t, 3_000, getTaskQuota(t, task.ID))
			assertLegacyUsageAccountingUnchanged(t, userID, tokenID, channelID, currentUsed, 7)

			var persisted model.Task
			require.NoError(t, model.DB.Select("private_data").First(&persisted, task.ID).Error)
			assert.Equal(t, model.TaskAggregateUsageLegacyUnknown, persisted.PrivateData.AggregateUsageState)

			RecalculateTaskQuota(ctx, task, 2_000, "legacy later settlement")
			assert.Equal(t, initialUserQuota+3_000, getUserQuota(t, userID))
			assert.Equal(t, initialTokenRemain+3_000, getTokenRemainQuota(t, tokenID))
			assert.Equal(t, 2_000, getTaskQuota(t, task.ID))
			assertLegacyUsageAccountingUnchanged(t, userID, tokenID, channelID, currentUsed, 7)

			assert.True(t, RefundTaskQuota(ctx, task, "legacy final refund"))
			assert.Equal(t, initialUserQuota+preConsumed, getUserQuota(t, userID))
			assert.Equal(t, initialTokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
			assert.Zero(t, getTaskQuota(t, task.ID))
			assertLegacyUsageAccountingUnchanged(t, userID, tokenID, channelID, currentUsed, 7)
		})
	}
}

func TestAccountedTaskSettlesAndRefundsExactAggregateDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 72, 72, 72
	const initialUserQuota, initialTokenRemain = 10_000, 8_000
	const preConsumed, actualQuota = 5_000, 3_000
	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-accounted-lifecycle", initialTokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, actualQuota, "accounted settlement")
	assert.Equal(t, initialUserQuota+(preConsumed-actualQuota), getUserQuota(t, userID))
	assert.Equal(t, initialTokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTaskQuota(t, task.ID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	assert.True(t, RefundTaskQuota(ctx, task, "accounted final refund"))
	assert.Equal(t, initialUserQuota+preConsumed, getUserQuota(t, userID))
	assert.Equal(t, initialTokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTaskQuota(t, task.ID))
	usedQuota, requestCount = getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	var persisted model.Task
	require.NoError(t, model.DB.Select("private_data").First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskAggregateUsageAccounted, persisted.PrivateData.AggregateUsageState)
}

func TestRecalculate_Subscription_NegativeDelta(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID, subID = 14, 14, 14, 2
	const preConsumed = 5000
	const actualQuota = 2000 // over-charged by 3000
	const subTotal, subUsed int64 = 100000, 50000
	const tokenRemain = 8000

	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-recalc", tokenRemain)
	seedChannel(t, channelID)
	seedSubscription(t, subID, userID, subTotal, subUsed)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceSubscription, subID)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(ctx, task, actualQuota, "subscription over-charge")

	// Subscription used should decrease by delta (refund 3000)
	assert.Equal(t, subUsed-int64(preConsumed-actualQuota), getSubscriptionUsed(t, subID))

	// Token refunded
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, actualQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	assert.Equal(t, actualQuota, task.Quota)

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

func TestRefundTaskQuotaTokenFailureRequiresManualReview(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 61, 61, 61
	const quota = 1200
	seedUser(t, userID, 8000)
	seedToken(t, tokenID, userID, "sk-refund-retry", 4000)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, quota, 1)
	task := makeTask(userID, channelID, quota, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_refund_token_update BEFORE UPDATE ON tokens
		WHEN OLD.id = 61 BEGIN SELECT RAISE(ABORT, 'forced token failure'); END;`).Error)
	assert.False(t, RefundTaskQuota(ctx, task, "first attempt"))
	assert.Equal(t, 8000, getUserQuota(t, userID), "failed refund is compensated")
	assert.Equal(t, quota, getTaskQuota(t, task.ID))
	assert.Zero(t, countLogs(t))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusManualReview, persisted.BillingStatus)
	require.NotNil(t, persisted.PrivateData.BillingOperation)
	assert.Equal(t, "refund", persisted.PrivateData.BillingOperation.Operation)
	assert.Equal(t, model.TaskBillingStageStateUndone, persisted.PrivateData.BillingOperation.FundingStage)
	assert.Equal(t, model.TaskBillingStageStateNotApplied, persisted.PrivateData.BillingOperation.TokenStage)
	assert.Equal(t, model.TaskBillingStageStatePending, persisted.PrivateData.BillingOperation.FinalizeStage)

	require.NoError(t, model.DB.Exec("DROP TRIGGER fail_refund_token_update").Error)
	assert.False(t, RefundTaskQuota(ctx, task, "automatic retry must fail closed"))
	assert.Equal(t, 8000, getUserQuota(t, userID))
	assert.Equal(t, 4000, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, quota, getTaskQuota(t, task.ID))
	assert.Zero(t, countLogs(t))
}

func TestRefundTaskQuotaPartialCompensationPersistsManualFenceAcrossReload(t *testing.T) {
	truncate(t)
	useTaskBillingRedis(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 611, 611, 611
	const quota = 1_200
	seedUser(t, userID, 8_000)
	seedToken(t, tokenID, userID, "sk-refund-partial-manual", 4_000)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, quota, 1)
	task := makeTask(userID, channelID, quota, tokenID, BillingSourceWallet, 0)
	task.TokenCharged = common.GetPointer(true)
	require.NoError(t, model.DB.Create(task).Error)

	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_partial_refund_token BEFORE UPDATE ON tokens
		WHEN OLD.id = 611 BEGIN SELECT RAISE(ABORT, 'forced token failure'); END;`).Error)
	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_partial_refund_funding_undo BEFORE UPDATE ON users
		WHEN OLD.id = 611 AND OLD.quota = 9200 AND NEW.quota = 8000
		BEGIN SELECT RAISE(ABORT, 'forced funding undo failure'); END;`).Error)
	t.Cleanup(func() {
		model.DB.Exec("DROP TRIGGER IF EXISTS fail_partial_refund_token")
		model.DB.Exec("DROP TRIGGER IF EXISTS fail_partial_refund_funding_undo")
	})

	assert.False(t, RefundTaskQuota(ctx, task, "partial compensation"))
	assert.Equal(t, 9_200, getUserQuota(t, userID), "the durable funding credit remains until manual reconciliation")
	assert.Equal(t, 4_000, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, quota, getTaskQuota(t, task.ID))
	assert.Zero(t, countLogs(t))

	var restarted model.Task
	require.NoError(t, model.DB.First(&restarted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusManualReview, restarted.BillingStatus)
	require.NotNil(t, restarted.PrivateData.BillingOperation)
	assert.Equal(t, model.TaskBillingStageStateApplied, restarted.PrivateData.BillingOperation.FundingStage)
	assert.Equal(t, model.TaskBillingStageStateNotApplied, restarted.PrivateData.BillingOperation.TokenStage)
	assert.Equal(t, model.TaskBillingStageStatePending, restarted.PrivateData.BillingOperation.FinalizeStage)
	reserved, err := model.TryReserveUserQuota(userID, 1)
	assert.False(t, reserved)
	assert.ErrorIs(t, err, model.ErrQuotaCacheUnavailable)
	reserved, err = model.TryReserveTokenQuota(tokenID, "sk-refund-partial-manual", 1, false)
	assert.False(t, reserved)
	assert.ErrorIs(t, err, model.ErrQuotaCacheUnavailable)
	assert.False(t, RefundTaskQuota(ctx, &restarted, "automatic restart retry"))
}

func TestRecalculateTaskQuotaTokenFailureRequiresManualReview(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 62, 62, 62
	const preConsumed, actualQuota = 1000, 1800
	seedUser(t, userID, 8000)
	seedToken(t, tokenID, userID, "sk-settle-retry", 4000)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)
	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_settle_token_update BEFORE UPDATE ON tokens
		WHEN OLD.id = 62 BEGIN SELECT RAISE(ABORT, 'forced token failure'); END;`).Error)
	RecalculateTaskQuota(ctx, task, actualQuota, "first attempt")
	assert.Equal(t, 8000, getUserQuota(t, userID), "failed settlement is compensated")
	assert.Equal(t, preConsumed, getTaskQuota(t, task.ID))
	assert.Zero(t, countLogs(t))
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusManualReview, persisted.BillingStatus)
	require.NotNil(t, persisted.PrivateData.BillingOperation)
	assert.Equal(t, fmt.Sprintf("settle:%d", actualQuota), persisted.PrivateData.BillingOperation.Operation)
	assert.Equal(t, model.TaskBillingStageStateUndone, persisted.PrivateData.BillingOperation.FundingStage)
	assert.Equal(t, model.TaskBillingStageStateNotApplied, persisted.PrivateData.BillingOperation.TokenStage)
	assert.Equal(t, model.TaskBillingStageStatePending, persisted.PrivateData.BillingOperation.FinalizeStage)

	require.NoError(t, model.DB.Exec("DROP TRIGGER fail_settle_token_update").Error)
	RecalculateTaskQuota(ctx, task, actualQuota, "automatic retry must fail closed")
	assert.Equal(t, 8000, getUserQuota(t, userID))
	assert.Equal(t, 4000, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, getTaskQuota(t, task.ID))
	assert.Zero(t, countLogs(t))
}

func TestRecalculateTaskQuotaPartialCompensationPersistsManualFenceAcrossReload(t *testing.T) {
	truncate(t)
	useTaskBillingRedis(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 621, 621, 621
	const preConsumed, actualQuota = 1_000, 500
	seedUser(t, userID, 8_000)
	seedToken(t, tokenID, userID, "sk-settle-partial-manual", 4_000)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)
	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.TokenCharged = common.GetPointer(true)
	require.NoError(t, model.DB.Create(task).Error)

	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_partial_settle_token BEFORE UPDATE ON tokens
		WHEN OLD.id = 621 BEGIN SELECT RAISE(ABORT, 'forced token failure'); END;`).Error)
	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_partial_settle_funding_undo BEFORE UPDATE ON users
		WHEN OLD.id = 621 AND OLD.quota = 8500 AND NEW.quota = 8000
		BEGIN SELECT RAISE(ABORT, 'forced funding undo failure'); END;`).Error)
	t.Cleanup(func() {
		model.DB.Exec("DROP TRIGGER IF EXISTS fail_partial_settle_token")
		model.DB.Exec("DROP TRIGGER IF EXISTS fail_partial_settle_funding_undo")
	})

	RecalculateTaskQuota(ctx, task, actualQuota, "partial compensation")
	assert.Equal(t, 8_500, getUserQuota(t, userID), "the durable settlement credit remains until manual reconciliation")
	assert.Equal(t, 4_000, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, getTaskQuota(t, task.ID))
	assert.Zero(t, countLogs(t))

	var restarted model.Task
	require.NoError(t, model.DB.First(&restarted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusManualReview, restarted.BillingStatus)
	require.NotNil(t, restarted.PrivateData.BillingOperation)
	assert.Equal(t, model.TaskBillingStageStateApplied, restarted.PrivateData.BillingOperation.FundingStage)
	assert.Equal(t, model.TaskBillingStageStateNotApplied, restarted.PrivateData.BillingOperation.TokenStage)
	assert.Equal(t, model.TaskBillingStageStatePending, restarted.PrivateData.BillingOperation.FinalizeStage)
	reserved, err := model.TryReserveUserQuota(userID, 1)
	assert.False(t, reserved)
	assert.ErrorIs(t, err, model.ErrQuotaCacheUnavailable)
	reserved, err = model.TryReserveTokenQuota(tokenID, "sk-settle-partial-manual", 1, false)
	assert.False(t, reserved)
	assert.ErrorIs(t, err, model.ErrQuotaCacheUnavailable)
	RecalculateTaskQuota(ctx, &restarted, actualQuota, "automatic restart retry")
	assert.Equal(t, 8_500, getUserQuota(t, userID))
	assert.Equal(t, preConsumed, getTaskQuota(t, task.ID))
}

func TestTaskBillingLedgerFailsClosedAcrossRedisOutage(t *testing.T) {
	truncate(t)
	server := useTaskBillingRedis(t)
	const userID = 64
	seedUser(t, userID, 8000)
	task := makeTask(userID, 0, 1000, 0, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)
	_, err := model.GetUserCache(userID)
	require.NoError(t, err)

	stage := model.TaskBillingStageParams{
		TaskType: model.TaskBillingTypeTask, TaskRecordId: task.ID,
		Operation: "settle:1500", Stage: model.TaskBillingStageFunding,
		Delta: 500, TargetQuota: 1500, UserId: userID, BillingSource: BillingSourceWallet,
	}
	server.Close()
	applied, err := model.ApplyTaskBillingStage(stage)
	assert.False(t, applied)
	assert.ErrorIs(t, err, model.ErrQuotaCacheUnavailable)
	assert.Equal(t, 8000, getUserQuota(t, userID))
	ledger, getErr := model.GetTaskBillingStageRecord(stage.TaskType, stage.TaskRecordId, stage.Operation, stage.Stage)
	require.NoError(t, getErr)
	assert.Nil(t, ledger)

	require.NoError(t, server.Restart())
	cached, err := model.GetUserCache(userID)
	require.NoError(t, err)
	assert.Equal(t, 8000, cached.Quota, "the pre-outage hash must not authorize a stale higher balance")
	applied, err = model.ApplyTaskBillingStage(stage)
	require.NoError(t, err)
	assert.True(t, applied)
	assert.Equal(t, 7500, getUserQuota(t, userID))
	cached, err = model.GetUserCache(userID)
	require.NoError(t, err)
	assert.Equal(t, 7500, cached.Quota)
}

func TestTaskBillingLedgerRejectsConflictsAndStaleConcurrentDelta(t *testing.T) {
	truncate(t)
	const userID = 65
	seedUser(t, userID, 8000)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", userID).Update("used_quota", 1000).Error)
	task := makeTask(userID, 0, 1000, 0, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)

	first := model.TaskBillingStageParams{
		TaskType: model.TaskBillingTypeTask, TaskRecordId: task.ID,
		Operation: "settle:1800", Stage: model.TaskBillingStageFunding,
		Delta: 800, TargetQuota: 1800, UserId: userID, BillingSource: BillingSourceWallet,
	}
	applied, err := model.ApplyTaskBillingStage(first)
	require.NoError(t, err)
	require.True(t, applied)
	assert.Equal(t, 7200, getUserQuota(t, userID))

	conflict := first
	conflict.Delta = 700
	applied, err = model.ApplyTaskBillingStage(conflict)
	assert.False(t, applied)
	assert.ErrorIs(t, err, model.ErrTaskBillingStageConflict)
	assert.Equal(t, 7200, getUserQuota(t, userID))

	stale := model.TaskBillingStageParams{
		TaskType: model.TaskBillingTypeTask, TaskRecordId: task.ID,
		Operation: "settle:2000", Stage: model.TaskBillingStageFunding,
		Delta: 1000, TargetQuota: 2000, UserId: userID, BillingSource: BillingSourceWallet,
	}
	applied, err = model.ApplyTaskBillingStage(stale)
	assert.False(t, applied)
	assert.ErrorIs(t, err, model.ErrTaskBillingOperationPending)

	finalize := first
	finalize.Stage = model.TaskBillingStageFinalize
	applied, err = model.ApplyTaskBillingStage(finalize)
	require.NoError(t, err)
	require.True(t, applied)
	assert.Equal(t, 1800, getTaskQuota(t, task.ID))

	applied, err = model.ApplyTaskBillingStage(stale)
	assert.False(t, applied)
	assert.ErrorIs(t, err, model.ErrTaskBillingQuotaChanged)
	assert.Equal(t, 7200, getUserQuota(t, userID))

	stale.Delta = 200
	applied, err = model.ApplyTaskBillingStage(stale)
	require.NoError(t, err)
	assert.True(t, applied)
	assert.Equal(t, 7000, getUserQuota(t, userID))
}

func TestBillingSessionSettleTokenFailureRollsBackOnlyFundingDelta(t *testing.T) {
	truncate(t)
	const userID, tokenID = 63, 63
	seedUser(t, userID, 9000)
	seedToken(t, tokenID, userID, "sk-session-compensate", 4000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).Update("used_quota", 1000).Error)
	require.NoError(t, model.DB.Exec(`CREATE TRIGGER fail_session_token_update BEFORE UPDATE ON tokens
		WHEN OLD.id = 63 BEGIN SELECT RAISE(ABORT, 'forced token failure'); END;`).Error)
	t.Cleanup(func() { model.DB.Exec("DROP TRIGGER IF EXISTS fail_session_token_update") })

	session := &BillingSession{
		relayInfo: &relaycommon.RelayInfo{UserId: userID, TokenId: tokenID, TokenKey: "sk-session-compensate"},
		funding:   &WalletFunding{userId: userID, consumed: 1000}, preConsumedQuota: 1000, tokenConsumed: 1000,
	}
	require.Error(t, session.Settle(2000))
	assert.Equal(t, 9000, getUserQuota(t, userID))
	assert.Equal(t, 4000, getTokenRemainQuota(t, tokenID))
	assert.False(t, session.settled)
	assert.False(t, session.fundingSettled)
	assert.True(t, session.NeedsRefund())
}

func TestBillingSessionSettleRejectsNegativeActualQuota(t *testing.T) {
	session := &BillingSession{
		relayInfo: &relaycommon.RelayInfo{UserId: 1, IsPlayground: true},
		funding:   &WalletFunding{userId: 1},
	}

	err := session.Settle(-1)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "actual quota out of range")
	assert.False(t, session.settled)
}

func TestBillingSessionSettleAllowsZeroActualQuota(t *testing.T) {
	truncate(t)
	const userID, tokenID = 66, 66
	seedUser(t, userID, 9000)
	seedToken(t, tokenID, userID, "sk-session-zero", 4000)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", tokenID).Update("used_quota", 1000).Error)
	session := &BillingSession{
		relayInfo: &relaycommon.RelayInfo{UserId: userID, TokenId: tokenID, TokenKey: "sk-session-zero"},
		funding:   &WalletFunding{userId: userID, consumed: 1000}, preConsumedQuota: 1000, tokenConsumed: 1000,
	}

	require.NoError(t, session.Settle(0))
	assert.Equal(t, 10000, getUserQuota(t, userID))
	assert.Equal(t, 5000, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	assert.True(t, session.settled)
	assert.False(t, session.NeedsRefund())
}

func TestRefundsRejectNegativePersistedQuota(t *testing.T) {
	truncate(t)
	ctx := context.Background()
	const userID, tokenID, channelID = 67, 67, 67
	seedUser(t, userID, 9000)
	seedToken(t, tokenID, userID, "sk-negative-refund", 4000)
	seedChannel(t, channelID)
	task := makeTask(userID, channelID, -100, tokenID, BillingSourceWallet, 0)
	require.NoError(t, model.DB.Create(task).Error)
	midjourney := &model.Midjourney{
		UserId: userID, MjId: "mj-negative-refund", ChannelId: channelID,
		Quota: -100, TokenId: tokenID,
	}
	require.NoError(t, midjourney.Insert())

	assert.False(t, RefundTaskQuota(ctx, task, "corrupt negative marker"))
	assert.False(t, RefundMidjourneyQuota(ctx, midjourney, "corrupt negative marker"))
	assert.Equal(t, 9000, getUserQuota(t, userID))
	assert.Equal(t, 4000, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTokenUsedQuota(t, tokenID))
	assert.Zero(t, countLogs(t))
}

// ===========================================================================
// CAS + Billing integration tests
// Simulates the flow in updateVideoSingleTask (service/task_polling.go)
// ===========================================================================

// simulatePollBilling reproduces the CAS + billing logic from updateVideoSingleTask.
// It takes a persisted task (already in DB), applies the new status, and performs
// the conditional update + billing exactly as the polling loop does.
func simulatePollBilling(ctx context.Context, task *model.Task, newStatus model.TaskStatus, actualQuota int) {
	snap := task.Snapshot()

	shouldRefund := false
	shouldSettle := false
	quota := task.Quota

	task.Status = newStatus
	switch string(newStatus) {
	case model.TaskStatusSuccess:
		task.Progress = "100%"
		task.FinishTime = 9999
		shouldSettle = true
	case model.TaskStatusFailure:
		task.Progress = "100%"
		task.FinishTime = 9999
		task.FailReason = "upstream error"
		if quota != 0 {
			shouldRefund = true
		}
	default:
		task.Progress = "50%"
	}

	isDone := task.Status == model.TaskStatus(model.TaskStatusSuccess) || task.Status == model.TaskStatus(model.TaskStatusFailure)
	if isDone && snap.Status != task.Status {
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			shouldRefund = false
			shouldSettle = false
		} else if !won {
			shouldRefund = false
			shouldSettle = false
		}
	} else if !snap.Equal(task.Snapshot()) {
		_, _ = task.UpdateWithStatus(snap.Status)
	}

	if shouldSettle && actualQuota > 0 {
		RecalculateTaskQuota(ctx, task, actualQuota, "test settle")
	}
	if shouldRefund {
		RefundTaskQuota(ctx, task, task.FailReason)
	}
}

func TestCASGuardedRefund_Win(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 20, 20, 20
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 6000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-refund-win", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusFailure), 0)

	// CAS wins: task in DB should now be FAILURE
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	assert.Zero(t, reloaded.Quota)

	// Refund should have happened
	assert.Equal(t, initQuota+preConsumed, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Zero(t, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Zero(t, getChannelUsedQuota(t, channelID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

func TestCASGuardedRefund_Lose(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 21, 21, 21
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 6000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-refund-lose", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	// Create task with IN_PROGRESS in DB
	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	// Simulate another process already transitioning to FAILURE
	model.DB.Model(&model.Task{}).Where("id = ?", task.ID).Update("status", model.TaskStatusFailure)

	// Our process still has the old in-memory state (IN_PROGRESS) and tries to transition
	// task.Status is still IN_PROGRESS in the snapshot
	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusFailure), 0)

	// CAS lost: user quota should NOT change (no double refund)
	assert.Equal(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, preConsumed, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(preConsumed), getChannelUsedQuota(t, channelID))

	// No billing log should be created
	assert.Equal(t, int64(0), countLogs(t))
}

func TestCASGuardedSettle_Win(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 22, 22, 22
	const initQuota, preConsumed = 10000, 5000
	const actualQuota = 3000 // over-charged, should get partial refund
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-cas-settle-win", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	require.NoError(t, model.DB.Create(task).Error)

	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusSuccess), actualQuota)

	// CAS wins: task should be SUCCESS
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusSuccess, reloaded.Status)

	// Settlement should refund the over-charge (5000 - 3000 = 2000 back to user)
	assert.Equal(t, initQuota+(preConsumed-actualQuota), getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+(preConsumed-actualQuota), getTokenRemainQuota(t, tokenID))
	usedQuota, requestCount := getUserUsageAccounting(t, userID)
	assert.Equal(t, actualQuota, usedQuota)
	assert.Equal(t, 1, requestCount)
	assert.Equal(t, int64(actualQuota), getChannelUsedQuota(t, channelID))

	// task.Quota should be updated to actualQuota
	assert.Equal(t, actualQuota, task.Quota)
}

func TestNonTerminalUpdate_NoBilling(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, channelID = 23, 23
	const initQuota, preConsumed = 10000, 3000

	seedUser(t, userID, initQuota)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, 0, BillingSourceWallet, 0)
	task.Status = model.TaskStatus(model.TaskStatusInProgress)
	task.Progress = "20%"
	require.NoError(t, model.DB.Create(task).Error)

	// Simulate a non-terminal poll update (still IN_PROGRESS, progress changed)
	simulatePollBilling(ctx, task, model.TaskStatus(model.TaskStatusInProgress), 0)

	// User quota should NOT change
	assert.Equal(t, initQuota, getUserQuota(t, userID))

	// No billing log
	assert.Equal(t, int64(0), countLogs(t))

	// Task progress should be updated in DB
	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.Equal(t, "50%", reloaded.Progress)
}

// ===========================================================================
// Mock adaptor for settleTaskBillingOnComplete tests
// ===========================================================================

type mockAdaptor struct {
	adjustReturn int
}

func (m *mockAdaptor) Init(_ *relaycommon.RelayInfo) {}
func (m *mockAdaptor) FetchTask(string, string, map[string]any, string) (*http.Response, error) {
	return nil, nil
}
func (m *mockAdaptor) ParseTaskResult([]byte) (*relaycommon.TaskInfo, error) { return nil, nil }
func (m *mockAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return m.adjustReturn
}

// ===========================================================================
// PerCallBilling tests — settleTaskBillingOnComplete
// ===========================================================================

func TestSettle_PerCallBilling_SkipsAdaptorAdjust(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 30, 30, 30
	const initQuota, preConsumed = 10000, 5000
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-percall-adaptor", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.PerCallBilling = true

	adaptor := &mockAdaptor{adjustReturn: 2000}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Per-call: no adjustment despite adaptor returning 2000
	assert.Equal(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestSettle_PerCallBilling_SkipsTotalTokens(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 31, 31, 31
	const initQuota, preConsumed = 10000, 4000
	const tokenRemain = 7000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-percall-tokens", tokenRemain)
	seedChannel(t, channelID)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.PrivateData.BillingContext.PerCallBilling = true

	adaptor := &mockAdaptor{adjustReturn: 0}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: 9999}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Per-call: no recalculation by tokens
	assert.Equal(t, initQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, preConsumed, task.Quota)
	assert.Equal(t, int64(0), countLogs(t))
}

func TestSettle_NonPerCallBilling_AppliesAdaptorAdjustment(t *testing.T) {
	truncate(t)
	ctx := context.Background()

	const userID, tokenID, channelID = 32, 32, 32
	const initQuota, preConsumed = 10000, 5000
	const adaptorQuota = 3000
	const tokenRemain = 8000

	seedUser(t, userID, initQuota)
	seedToken(t, tokenID, userID, "sk-nonpercall-adj", tokenRemain)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, preConsumed, 1)

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	// PerCallBilling defaults to false
	require.NoError(t, model.DB.Create(task).Error)

	adaptor := &mockAdaptor{adjustReturn: adaptorQuota}
	taskResult := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess}

	settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)

	// Non-per-call: adaptor adjustment applies (refund 2000)
	assert.Equal(t, initQuota+(preConsumed-adaptorQuota), getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+(preConsumed-adaptorQuota), getTokenRemainQuota(t, tokenID))
	assert.Equal(t, adaptorQuota, getTokenUsedQuota(t, tokenID))
	usedQuota, _ := getUserUsageAccounting(t, userID)
	assert.Equal(t, adaptorQuota, usedQuota)
	assert.Equal(t, int64(adaptorQuota), getChannelUsedQuota(t, channelID))
	assert.Equal(t, adaptorQuota, task.Quota)

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

func (s *taskSubmissionBillingRecorder) ReserveBeforeSubmit(targetQuota int) error {
	return s.Reserve(targetQuota)
}

func TestTaskPollingLogsKeepSubmissionIdentity(t *testing.T) {
	for _, refund := range []bool{false, true} {
		t.Run(fmt.Sprintf("refund=%v", refund), func(t *testing.T) {
			truncate(t)
			const userID, channelID, quota = 91, 91, 125
			seedUser(t, userID, 1000)
			seedChannel(t, channelID)
			task := makeTask(userID, channelID, quota, 0, BillingSourceWallet, 0)
			task.PrivateData.AggregateUsageState = ""
			info := &relaycommon.RelayInfo{UserId: userID, Billing: &taskSubmissionBillingRecorder{taskID: task.TaskID, preConsumedQuota: quota}}
			info.PriceData.ModelRatio = 0.5
			info.PriceData.CompletionRatio = 140.25
			task.PrivateData.BillingContext.ModelRatio = info.PriceData.ModelRatio
			ctx := taskBillingTestContext()
			common.SetContextKey(ctx, constant.ContextKeySiteId, 8)
			ctx.Set(common.RequestIdKey, "gateway-req")
			ctx.Set(common.UpstreamRequestIdKey, "provider-req")
			require.NoError(t, PersistAndSettleTaskSubmission(ctx, info, task))
			// Poll without the original HTTP context, even after a process restart.
			reloaded := &model.Task{ID: task.ID}
			for i := 0; i < 2; i++ {
				if refund {
					require.True(t, RefundTaskQuota(context.Background(), reloaded, "failed"))
				} else {
					RecalculateTaskQuota(context.Background(), reloaded, 150, "adjust")
				}
			}
			require.EqualValues(t, 1, countLogs(t))
			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, "gateway-req", log.RequestId)
			assert.Equal(t, "provider-req", log.UpstreamRequestId)
			assert.Equal(t, 8, log.SiteId)
			require.NotNil(t, reloaded.PrivateData.BillingContext.CompletionRatio)
			assert.Equal(t, 140.25, *reloaded.PrivateData.BillingContext.CompletionRatio)
		})
	}
}

func TestTaskTokenSettlementUsesSnapshotOutputPrice(t *testing.T) {
	for _, tc := range []struct {
		name                string
		ratio               float64
		total, output, want int
	}{
		{"mixed", 3, 100, 40, 540},
		{"all output", 2.5, 100, 100, 750},
		{"zero output price", 0, 100, 100, 0},
		{"no breakdown", 3, 100, 0, 300},
		{"inconsistent breakdown", 3, 100, 120, 300},
		{"negative output", 3, 100, -10, 300},
		{"no total", 3, 0, 30, 100},
		{"negative total", 3, -1, 30, 100},
		{"overflows quota", 3, common.MaxQuota, 30, 100},
		{"legacy snapshot", 3, 100, 50, 300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const uid, token, channel, held, initial = 92, 92, 92, 100, 10000
			seedUser(t, uid, initial)
			seedChannel(t, channel)
			seedToken(t, token, uid, "test-task-pricing", initial)
			seedChargedAccounting(t, uid, channel, token, held, 1)
			task := makeTask(uid, channel, held, token, BillingSourceWallet, 0)
			raw := fmt.Sprintf(`{"model_ratio":0.5,"completion_ratio":%v,"group_ratio":2,"other_ratios":{"size":3},"origin_model_name":"test-model"}`, tc.ratio)
			require.NoError(t, common.Unmarshal([]byte(raw), task.PrivateData.BillingContext))
			if tc.name == "legacy snapshot" {
				task.PrivateData.BillingContext.CompletionRatio = nil
			}
			require.NoError(t, model.DB.Create(task).Error)
			var saved model.Task
			require.NoError(t, model.DB.First(&saved, task.ID).Error)
			result := &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, TotalTokens: tc.total, CompletionTokens: tc.output}
			for range 2 {
				settleTaskBillingOnComplete(context.Background(), &mockAdaptor{}, &saved, result)
			}
			assert.Equal(t, tc.want, getTaskQuota(t, task.ID))
			assert.Equal(t, initial+held-tc.want, getUserQuota(t, uid))
			assert.Equal(t, initial+held-tc.want, getTokenRemainQuota(t, token))
			assertLegacyUsageAccountingUnchanged(t, uid, token, channel, tc.want, 1)
			if tc.want != held {
				assert.EqualValues(t, 1, countLogs(t))
			} else {
				assert.Zero(t, countLogs(t))
			}
		})
	}
}

func TestSubscriptionTaskFundingIsolation(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		owner                           int
		limit, used, resetAt, submitted int64
		target                          int
	}{
		{"refund after renewal", 1, 1000, 150, 200, 100, 0},
		{"extra charge after renewal", 1, 1000, 150, 200, 100, 140},
		{"refund with ambiguous legacy timestamp", 1, 1000, 150, 200, 200, 0},
		{"another subscriber", 2, 1000, 150, 0, 100, 0},
		{"unlimited subscription", 1, 0, 150, 100, 200, 140},
		{"unlimited refund", 1, 0, 150, 100, 200, 0},
		{"unlimited overflow", 1, 0, math.MaxInt64 - 1, 100, 200, 140},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const userID, tokenID, channelID, subID, initial = 1, 2, 3, 4, 100
			seedUser(t, userID, 900)
			seedToken(t, tokenID, userID, "subscription-task", 900)
			seedChannel(t, channelID)
			seedSubscription(t, subID, tc.owner, tc.limit, tc.used)
			require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subID).Update("last_reset_time", tc.resetAt).Error)
			seedChargedAccounting(t, userID, channelID, tokenID, initial, 1)
			task := makeTask(userID, channelID, initial, tokenID, BillingSourceSubscription, subID)
			task.SubmitTime = tc.submitted
			require.NoError(t, model.DB.Create(task).Error)

			for attempt := 0; attempt < 2; attempt++ {
				if tc.target == 0 {
					RefundTaskQuota(context.Background(), task, "subscription task failed")
				} else {
					RecalculateTaskQuota(context.Background(), task, tc.target, "subscription task completed")
				}
			}
			var saved model.Task
			require.NoError(t, model.DB.First(&saved, task.ID).Error)
			assert.Equal(t, 900, getUserQuota(t, userID))
			if tc.limit == 0 && tc.used == 150 {
				assert.True(t, saved.BillingReady())
				assert.Equal(t, tc.used+int64(tc.target-initial), getSubscriptionUsed(t, subID))
				assert.Equal(t, 1000-tc.target, getTokenRemainQuota(t, tokenID))
				assert.Equal(t, tc.target, saved.Quota)
				return
			}
			assert.Equal(t, model.TaskBillingStatusManualReview, saved.BillingStatus)
			assert.Equal(t, initial, saved.Quota)
			assert.Equal(t, tc.used, getSubscriptionUsed(t, subID))
			assert.Equal(t, 900, getTokenRemainQuota(t, tokenID))
			assertLegacyUsageAccountingUnchanged(t, userID, tokenID, channelID, initial, 1)
			var rows int64
			require.NoError(t, model.DB.Model(&model.TaskBillingLedger{}).Where("task_record_id = ?", task.ID).Count(&rows).Error)
			assert.Zero(t, rows)
		})
	}
}

func TestSubscriptionTaskReservationSnapshotSurvivesRestart(t *testing.T) {
	const userID, tokenID, channelID, subID, initial = 1, 2, 3, 4, 100
	for _, tc := range []struct {
		name           string
		reservedPeriod int64
		tokenOwner     int
		manual         bool
	}{
		{"same period as submission", 200, userID, false},
		{"reset after reservation before upstream returned", 0, userID, true},
		{"task linked to a different user's token", 200, userID + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			seedUser(t, userID, 900)
			seedToken(t, tokenID, tc.tokenOwner, "subscription-owner", 900)
			seedChannel(t, channelID)
			seedSubscription(t, subID, userID, 500, 150)
			require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", subID).Update("last_reset_time", 200).Error)
			seedChargedAccounting(t, userID, channelID, tokenID, initial, 1)
			task := makeTask(userID, channelID, initial, tokenID, BillingSourceSubscription, subID)
			task.SubmitTime = 201
			session := &BillingSession{funding: &SubscriptionFunding{subscriptionId: subID, lastResetTime: tc.reservedPeriod}, preConsumedQuota: initial, fundingConsumed: initial, tokenConsumed: initial}
			snapshot := session.taskSubmissionBillingSnapshot(initial, "")
			task.PrivateData.SubmissionBilling = &snapshot
			require.NoError(t, model.DB.Create(task).Error)
			var restarted model.Task
			require.NoError(t, model.DB.First(&restarted, task.ID).Error)
			require.NotNil(t, restarted.PrivateData.SubmissionBilling)
			require.NotNil(t, restarted.PrivateData.SubmissionBilling.SubscriptionLastReset)
			require.Equal(t, tc.reservedPeriod, *restarted.PrivateData.SubmissionBilling.SubscriptionLastReset)
			refunded := RefundTaskQuota(context.Background(), &restarted, "subscription task failed")
			assert.Equal(t, !tc.manual, refunded)
			assert.Equal(t, 900, getUserQuota(t, userID))
			if tc.manual {
				assert.Equal(t, model.TaskBillingStatusManualReview, restarted.BillingStatus)
				assert.EqualValues(t, 150, getSubscriptionUsed(t, subID))
				assert.Equal(t, 900, getTokenRemainQuota(t, tokenID))
				assertLegacyUsageAccountingUnchanged(t, userID, tokenID, channelID, initial, 1)
			} else {
				assert.EqualValues(t, 50, getSubscriptionUsed(t, subID))
				assert.Equal(t, 1000, getTokenRemainQuota(t, tokenID))
			}
		})
	}
}
