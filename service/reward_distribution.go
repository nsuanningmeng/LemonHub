package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	rewardDistributionTaskType = "reward_distribution"
	rewardBackfillPageSize     = 500
	rewardDistributionPause    = 25 * time.Millisecond
	rewardProgressInterval     = 2 * time.Second
)

type rewardDistributionHandler struct{}

func init() {
	RegisterSystemTaskHandler(rewardDistributionHandler{})
}

func (rewardDistributionHandler) Type() string            { return rewardDistributionTaskType }
func (rewardDistributionHandler) Enabled() bool           { return model.RewardDistributionReady() }
func (rewardDistributionHandler) Interval() time.Duration { return 15 * time.Second }
func (rewardDistributionHandler) NewPayload() any         { return nil }

// WakeRewardDistribution is best-effort latency reduction. Registration and
// source work are already durable; the periodic scheduler recovers a lost wake.
func WakeRewardDistribution() {
	if _, _, err := EnqueueSystemTask(rewardDistributionTaskType, nil); err != nil {
		common.SysError("reward distribution wake failed; periodic runner will retry: " + err.Error())
	}
}

func (rewardDistributionHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	var total, reported model.RewardDistributionResult
	var lastReport time.Time
	var runErr error
	for runErr == nil {
		result, err := model.RunRewardDistributionPass(ctx, rewardBackfillPageSize)
		if err != nil {
			runErr = err
			break
		}
		total.EventsProcessed += result.EventsProcessed
		total.CampaignsProcessed += result.CampaignsProcessed
		if !result.More {
			break
		}
		// Each pass commits its own cursors. Only the task's progress display
		// is throttled here, independently of the runner's lease heartbeat.
		if time.Since(lastReport) >= rewardProgressInterval {
			if err := model.UpdateSystemTaskState(task.TaskID, runnerID, total); err != nil {
				failSystemTask(task, runnerID, err)
				return
			}
			lastReport = time.Now()
			reported = total
		}
		// Leave room for foreground writes without waiting a scheduler cycle.
		select {
		case <-ctx.Done():
			runErr = ctx.Err()
		case <-time.After(rewardDistributionPause):
		}
	}
	if reported != total || (runErr == nil && lastReport.IsZero()) {
		if err := model.UpdateSystemTaskState(task.TaskID, runnerID, total); err != nil {
			failSystemTask(task, runnerID, err)
			return
		}
	}
	if runErr != nil {
		failSystemTask(task, runnerID, runErr)
		return
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, total, ""); err != nil {
		common.SysError("reward distribution completion failed: " + err.Error())
	}
}
