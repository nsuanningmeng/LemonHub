package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealtimeTaskResultRefundsOnceAndRejectsStaleTransition(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 841, 842, 843
	seedUser(t, userID, 800)
	seedToken(t, tokenID, userID, "realtime-refund-token", 800)
	seedChannel(t, channelID)
	seedChargedAccounting(t, userID, channelID, tokenID, 200, 1)
	task := makeTask(userID, channelID, 200, tokenID, BillingSourceWallet, 0)
	task.TaskID = "realtime-refund"
	task.PrivateData.UpstreamTaskID = "provider-task"
	require.NoError(t, model.DB.Create(task).Error)
	stale := *task
	body, err := common.Marshal(taskdto.TaskResponse[model.Task]{Code: taskdto.TaskSuccessCode, Data: model.Task{Status: model.TaskStatusFailure, FailReason: "upstream failed"}})
	require.NoError(t, err)
	adaptor := &taskPollingFetchAdaptor{}
	require.NoError(t, ApplyVideoTaskResult(context.Background(), adaptor, task, body))
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), task.Status)
	assert.Equal(t, 1000, getUserQuota(t, userID))
	assert.Equal(t, 1000, getTokenRemainQuota(t, tokenID))
	assert.Zero(t, getTaskQuota(t, task.ID))
	require.Error(t, ApplyVideoTaskResult(context.Background(), adaptor, &stale, body))
	assert.Equal(t, model.TaskStatus(model.TaskStatusInProgress), stale.Status, "failed CAS must restore the caller's original state")
	require.NoError(t, ApplyVideoTaskResult(context.Background(), adaptor, task, body))
	assert.Equal(t, 1000, getUserQuota(t, userID))
	assert.Equal(t, 1000, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, int64(1), countLogs(t))
	assert.Zero(t, adaptor.fetchCount(), "applying an already fetched result must not send another upstream request")
}

func TestRealtimeTaskResultDoesNotRefundHistoricalTerminalTask(t *testing.T) {
	truncate(t)
	seedUser(t, 844, 800)
	task := makeTask(844, 0, 200, 0, BillingSourceWallet, 0)
	task.Status = model.TaskStatusFailure
	require.NoError(t, model.DB.Create(task).Error)
	require.NoError(t, ApplyVideoTaskResult(context.Background(), &taskPollingFetchAdaptor{}, task, []byte(`{}`)))
	assert.Equal(t, 800, getUserQuota(t, 844))
	assert.Equal(t, int64(0), countLogs(t))
}

func TestVideoPollingReadsNewAPITaskResultURL(t *testing.T) {
	const publicURL = "https://media.example.test/public/video.mp4"
	const legacyURL = "https://media.example.test/legacy/video.mp4"
	for _, tc := range []struct{ name, resultURL, failReason, want string }{
		{"top level", publicURL, "", publicURL},
		{"prefer top level to legacy", publicURL, legacyURL, publicURL},
		{"legacy", "", legacyURL, legacyURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			task := makeTask(845, 0, 200, 0, BillingSourceWallet, 0)
			task.PrivateData.BillingContext.PerCallBilling = true
			require.NoError(t, model.DB.Create(task).Error)
			body, err := common.Marshal(taskdto.TaskResponse[taskdto.TaskDto]{
				Code: taskdto.TaskSuccessCode, Data: taskdto.TaskDto{Status: model.TaskStatusSuccess, TaskID: "upstream-task", ResultURL: tc.resultURL, FailReason: tc.failReason, Quota: 5000},
			})
			require.NoError(t, err)
			require.NoError(t, ApplyVideoTaskResult(context.Background(), &taskPollingFetchAdaptor{}, task, body))
			var saved model.Task
			require.NoError(t, model.DB.First(&saved, task.ID).Error)
			assert.Equal(t, tc.want, saved.GetResultURL())
			assert.Equal(t, 200, saved.Quota)
			assert.Zero(t, countLogs(t))
		})
	}
}

type subscriptionCompletionAdaptor struct {
	taskPollingFetchAdaptor
	t      *testing.T
	actual int
}

func (a *subscriptionCompletionAdaptor) AdjustBillingOnComplete(task *model.Task, _ *relaycommon.TaskInfo) int {
	var saved model.Task
	require.NoError(a.t, model.DB.First(&saved, task.ID).Error)
	require.EqualValues(a.t, model.TaskStatusSuccess, saved.Status)
	require.Equal(a.t, model.TaskBillingStatusCompleting, saved.BillingStatus)
	return a.actual
}

func TestSubscriptionCompletionHoldsResetUntilRepriced(t *testing.T) {
	for _, tc := range []struct {
		name         string
		actual, want int
	}{
		{"adjust", 140, 140}, {"no adjustment", 0, 200}, {"unchanged", 200, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const userID, tokenID, channelID, subID = 851, 852, 853, 854
			seedUser(t, userID, 800)
			seedToken(t, tokenID, userID, "subscription-completion-token", 800)
			seedChannel(t, channelID)
			seedSubscription(t, subID, userID, 1000, 200)
			seedChargedAccounting(t, userID, channelID, tokenID, 200, 1)
			task := makeTask(userID, channelID, 200, tokenID, BillingSourceSubscription, subID)
			require.NoError(t, model.DB.Create(task).Error)
			body, err := common.Marshal(taskdto.TaskResponse[model.Task]{Code: taskdto.TaskSuccessCode, Data: model.Task{Status: model.TaskStatusSuccess}})
			require.NoError(t, err)
			require.NoError(t, ApplyVideoTaskResult(context.Background(), &subscriptionCompletionAdaptor{t: t, actual: tc.actual}, task, body))
			var saved model.Task
			require.NoError(t, model.DB.First(&saved, task.ID).Error)
			require.True(t, saved.BillingReady())
			assert.Equal(t, tc.want, saved.Quota)
			assert.EqualValues(t, tc.want, getSubscriptionUsed(t, subID))
			assert.Equal(t, 1000-tc.want, getTokenRemainQuota(t, tokenID))
		})
	}
}
