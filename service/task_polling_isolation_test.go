package service

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Observe which endpoint would receive each submission credential without
// applying any upstream result to a potentially ambiguous local task.
type taskPollingCredentialProbe struct {
	taskPollingFetchAdaptor
	channelID int
	requests  chan string
}

func (a *taskPollingCredentialProbe) Init(info *relaycommon.RelayInfo) {
	a.channelID = info.ChannelId
}

func (a *taskPollingCredentialProbe) FetchTask(_ string, key string, body map[string]any, _ string) (*http.Response, error) {
	ids, ok := body["ids"].([]string)
	if !ok {
		ids = []string{body["task_id"].(string)}
	}
	for _, id := range ids {
		a.requests <- fmt.Sprintf("%d/%s/%s", a.channelID, key, id)
	}
	return nil, errors.New("probe stopped after credential selection")
}

func setupPollingIsolation(t *testing.T) {
	t.Helper()
	truncate(t)
	factory, cache, limit, timeout := GetTaskAdaptorFunc, common.MemoryCacheEnabled, constant.TaskQueryLimit, constant.TaskTimeoutMinutes
	common.MemoryCacheEnabled, constant.TaskQueryLimit, constant.TaskTimeoutMinutes = false, 100, 60
	t.Cleanup(func() {
		GetTaskAdaptorFunc, common.MemoryCacheEnabled, constant.TaskQueryLimit, constant.TaskTimeoutMinutes = factory, cache, limit, timeout
	})
}

func TestTaskPollingIsolatesChannelCredentialsAndDefersAmbiguousTasks(t *testing.T) {
	for _, platform := range []constant.TaskPlatform{constant.TaskPlatformSuno, "kling"} {
		t.Run(string(platform), func(t *testing.T) {
			setupPollingIsolation(t)
			seedTaskPollingChannel(t, 501, true)
			seedTaskPollingChannel(t, 502, true)
			requests := make(chan string, 10)
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
				return &taskPollingCredentialProbe{requests: requests}
			}
			for _, tc := range []struct {
				channel               int
				public, upstream, key string
			}{
				{501, "a", "shared", "first"},
				{502, "b", "shared", "second"},
				{501, "c", "ambiguous", "third"},
				{501, "d", "ambiguous", "fourth"},
				{501, "", "", "missing"},
				{502, "legacy", "", "legacy-key"},
			} {
				task := makeTask(501, tc.channel, 200, 0, BillingSourceWallet, 0)
				task.TaskID, task.Platform = tc.public, platform
				task.SubmitTime, task.Progress = time.Now().Unix(), "100%"
				task.PrivateData.UpstreamTaskID, task.PrivateData.Key = tc.upstream, tc.key
				require.NoError(t, model.DB.Create(task).Error)
			}
			summary := RunTaskPollingOnce(t.Context(), nil)
			close(requests)
			var got []string
			for request := range requests {
				got = append(got, request)
			}
			assert.ElementsMatch(t, []string{"501/first/shared", "502/second/shared", "502/legacy-key/legacy"}, got)
			assert.Zero(t, summary.NullTasksFailed)
			assert.Len(t, model.GetAllUnFinishSyncTasks(100), 6)
			var billed int64
			require.NoError(t, model.DB.Model(&model.TaskBillingLedger{}).Count(&billed).Error)
			assert.Zero(t, billed)
		})
	}
}

func TestTaskPollingRetriesMissingChannelBeforeRefund(t *testing.T) {
	for _, platform := range []constant.TaskPlatform{constant.TaskPlatformSuno, "kling"} {
		t.Run(string(platform), func(t *testing.T) {
			setupPollingIsolation(t)
			const id, balance, charge = 503, 8800, 1200
			seedUser(t, id, balance)
			seedToken(t, id, id, "poll-recovery", balance)
			seedChargedAccounting(t, id, id, id, charge, 1)
			task := makeTask(id, id, charge, id, BillingSourceWallet, 0)
			task.TaskID, task.Platform = "recovery", platform
			task.SubmitTime, task.Progress = time.Now().Unix(), "100%"
			task.BillingStatus = model.TaskBillingStatusReady
			task.PrivateData.UpstreamTaskID = "upstream"
			require.NoError(t, model.DB.Create(task).Error)
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
				if platform == constant.TaskPlatformSuno {
					return &sunoFailurePollingAdaptor{failReason: "confirmed failure"}
				}
				return &taskPollingFetchAdaptor{response: &model.Task{TaskID: "upstream", Status: model.TaskStatusFailure, FailReason: "confirmed failure"}}
			}

			RunTaskPollingOnce(t.Context(), nil)
			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			require.Equal(t, task.Status, persisted.Status)
			assert.Equal(t, charge, persisted.Quota)
			assert.Equal(t, balance, getUserQuota(t, id))
			assert.Equal(t, balance, getTokenRemainQuota(t, id))
			assert.Zero(t, countLogs(t))

			seedTaskPollingChannel(t, id, true)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", id).Update("used_quota", charge).Error)
			assert.Equal(t, 1, RunTaskPollingOnce(t.Context(), nil).UnfinishedTasks)
			assert.Zero(t, RunTaskPollingOnce(t.Context(), nil).UnfinishedTasks)
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.EqualValues(t, model.TaskStatusFailure, persisted.Status)
			assert.Zero(t, persisted.Quota)
			assert.Equal(t, balance+charge, getUserQuota(t, id))
			assert.Equal(t, balance+charge, getTokenRemainQuota(t, id))
			assert.Zero(t, getTokenUsedQuota(t, id))
			assert.Zero(t, getChannelUsedQuota(t, id))
			assert.EqualValues(t, 1, countLogs(t))
		})
	}
}

type ambiguousSunoResponse struct{ taskPollingFetchAdaptor }

func (*ambiguousSunoResponse) FetchTask(string, string, map[string]any, string) (*http.Response, error) {
	const body = `{"code":"success","data":[
		{"task_id":"conflict","status":"SUCCESS"},
		{"task_id":"conflict","status":"FAILURE"},
		{"task_id":"normal","status":"SUCCESS"}
	]}`
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestSunoPollingDefersConflictingResultsBeforeBilling(t *testing.T) {
	setupPollingIsolation(t)
	const id, balance, charge = 504, 8800, 1200
	seedUser(t, id, balance)
	seedTaskPollingChannel(t, id, true)
	seedChargedAccounting(t, id, id, 0, charge*2, 2)
	for _, ref := range []string{"conflict", "normal"} {
		task := makeTask(id, id, charge, 0, BillingSourceWallet, 0)
		task.Platform, task.TaskID, task.SubmitTime = constant.TaskPlatformSuno, ref, time.Now().Unix()
		require.NoError(t, model.DB.Create(task).Error)
	}
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return &ambiguousSunoResponse{} }
	RunTaskPollingOnce(t.Context(), nil)
	var tasks []model.Task
	require.NoError(t, model.DB.Order("id").Find(&tasks).Error)
	require.Len(t, tasks, 2)
	assert.EqualValues(t, model.TaskStatusInProgress, tasks[0].Status)
	assert.Equal(t, charge, tasks[0].Quota)
	assert.EqualValues(t, model.TaskStatusSuccess, tasks[1].Status)
	assert.Equal(t, balance, getUserQuota(t, id))
	assert.Zero(t, countLogs(t))
}

func TestTaskPollingRotatesPastUnavailableChannel(t *testing.T) {
	setupPollingIsolation(t)
	previousCursor := taskPollCursor
	taskPollCursor = new(model.TaskPollCursor)
	t.Cleanup(func() { taskPollCursor = previousCursor })
	constant.TaskQueryLimit, constant.TaskTimeoutMinutes = 1, 0
	seedTaskPollingChannel(t, 602, true)
	requests := make(chan string, 4)
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &taskPollingCredentialProbe{requests: requests}
	}
	for _, id := range []int{601, 602} {
		task := makeTask(id, id, 200, 0, BillingSourceWallet, 0)
		task.Platform, task.TaskID, task.PrivateData.Key = "kling", fmt.Sprint(id), "probe"
		task.SubmitTime, task.Progress = time.Now().Unix(), "100%"
		require.NoError(t, model.DB.Create(task).Error)
	}
	// A permanently unavailable first row must not monopolize the batch.
	require.Equal(t, 1, RunTaskPollingOnce(t.Context(), nil).UnfinishedTasks)
	require.Empty(t, requests)
	// Continuous appends must not prevent the cursor wrapping back to 601.
	extra := makeTask(603, 602, 200, 0, BillingSourceWallet, 0)
	extra.Platform, extra.TaskID, extra.PrivateData.Key = "kling", "603", "probe"
	require.NoError(t, model.DB.Create(extra).Error)
	require.Equal(t, 1, RunTaskPollingOnce(t.Context(), nil).UnfinishedTasks)
	require.Len(t, requests, 1)
	assert.Equal(t, "602/probe/602", <-requests)
	// The previous first row must also be retried when it recovers.
	seedTaskPollingChannel(t, 601, true)
	require.Equal(t, 1, RunTaskPollingOnce(t.Context(), nil).UnfinishedTasks)
	require.Len(t, requests, 1)
	assert.Equal(t, "601/probe/601", <-requests)
}
