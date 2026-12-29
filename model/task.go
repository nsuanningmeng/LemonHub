package model

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

type TaskStatus string

func (t TaskStatus) ToVideoStatus() string {
	var status string
	switch t {
	case TaskStatusQueued, TaskStatusSubmitted:
		status = dto.VideoStatusQueued
	case TaskStatusInProgress:
		status = dto.VideoStatusInProgress
	case TaskStatusSuccess:
		status = dto.VideoStatusCompleted
	case TaskStatusFailure:
		status = dto.VideoStatusFailed
	default:
		status = dto.VideoStatusUnknown // Default fallback
	}
	return status
}

const (
	TaskStatusNotStart   TaskStatus = "NOT_START"
	TaskStatusSubmitted             = "SUBMITTED"
	TaskStatusQueued                = "QUEUED"
	TaskStatusInProgress            = "IN_PROGRESS"
	TaskStatusFailure               = "FAILURE"
	TaskStatusSuccess               = "SUCCESS"
	TaskStatusUnknown               = "UNKNOWN"
)

// TaskRefundLegacyCutoff separates tasks created before timeout refunds were
// introduced. Those legacy tasks are failed without an automatic refund.
const TaskRefundLegacyCutoff int64 = 1771718400 // 2026-02-22 00:00:00 UTC

type Task struct {
	ID        int64                 `json:"id" gorm:"primary_key;AUTO_INCREMENT"`
	CreatedAt int64                 `json:"created_at" gorm:"index"`
	UpdatedAt int64                 `json:"updated_at"`
	TaskID    string                `json:"task_id" gorm:"type:varchar(191);index"` // 第三方id，不一定有/ song id\ Task id
	Platform  constant.TaskPlatform `json:"platform" gorm:"type:varchar(30);index"` // 平台
	UserId    int                   `json:"user_id" gorm:"index"`
	Group     string                `json:"group" gorm:"type:varchar(50)"` // 修正计费用
	ChannelId int                   `json:"channel_id" gorm:"index"`
	Quota     int                   `json:"quota"`
	// BillingStatus gates automatic poll/settle/refund side effects. Empty is
	// the legacy-ready value; new submissions remain pending until their
	// aggregate baseline and ready marker commit together.
	BillingStatus string `json:"-" gorm:"type:varchar(32);index"`
	// TokenCharged is tri-state for compatibility: nil means a legacy row whose
	// token participation is inferred from PrivateData.TokenId. New rows persist
	// true/false explicitly, including false for playground requests.
	TokenCharged *bool      `json:"-"`
	Action       string     `json:"action" gorm:"type:varchar(40);index"` // 任务类型, song, lyrics, description-mode
	Status       TaskStatus `json:"status" gorm:"type:varchar(20);index"` // 任务状态
	FailReason   string     `json:"fail_reason"`
	SubmitTime   int64      `json:"submit_time" gorm:"index"`
	StartTime    int64      `json:"start_time" gorm:"index"`
	FinishTime   int64      `json:"finish_time" gorm:"index"`
	Progress     string     `json:"progress" gorm:"type:varchar(20);index"`
	Properties   Properties `json:"properties" gorm:"type:json"`
	Username     string     `json:"username,omitempty" gorm:"-"`
	// 禁止返回给用户，内部可能包含key等隐私信息
	PrivateData TaskPrivateData `json:"-" gorm:"column:private_data;type:json"`
	Data        json.RawMessage `json:"data" gorm:"type:json"`
}

func (t *Task) SetData(data any) {
	b, _ := common.Marshal(data)
	t.Data = json.RawMessage(b)
}

func (t *Task) GetData(v any) error {
	return common.Unmarshal(t.Data, &v)
}

type Properties struct {
	Input             string `json:"input"`
	UpstreamModelName string `json:"upstream_model_name,omitempty"`
	OriginModelName   string `json:"origin_model_name,omitempty"`
}

func (m *Properties) Scan(val interface{}) error {
	bytesValue, _ := val.([]byte)
	if len(bytesValue) == 0 {
		*m = Properties{}
		return nil
	}
	return common.Unmarshal(bytesValue, m)
}

func (m Properties) Value() (driver.Value, error) {
	if m == (Properties{}) {
		return nil, nil
	}
	return common.Marshal(m)
}

type TaskPrivateData struct {
	// Preserve the submission's tenant and correlation IDs for background settlement.
	SiteId            int    `json:"site_id,omitempty"`
	RequestId         string `json:"request_id,omitempty"`
	UpstreamRequestId string `json:"upstream_request_id,omitempty"`
	Key               string `json:"key,omitempty"`
	IsMultiKey        *bool  `json:"is_multi_key,omitempty"`
	KeyIndex          *int   `json:"key_index,omitempty"`
	UpstreamTaskID    string `json:"upstream_task_id,omitempty"` // 上游真实 task ID
	ResultURL         string `json:"result_url,omitempty"`       // 任务成功后的结果 URL（视频地址等）
	// 计费上下文：用于异步退款/差额结算（轮询阶段读取）
	BillingSource  string              `json:"billing_source,omitempty"`  // "wallet" 或 "subscription"
	SubscriptionId int                 `json:"subscription_id,omitempty"` // 订阅 ID，用于订阅退款
	TokenId        int                 `json:"token_id,omitempty"`        // 令牌 ID，用于令牌额度退款
	NodeName       string              `json:"node_name,omitempty"`       // 发起任务的节点名，轮询结算阶段据此归属日志而非最后查询节点
	BillingContext *TaskBillingContext `json:"billing_context,omitempty"` // 计费参数快照（用于轮询阶段重新计算）
	// AggregateUsageState is written together with the initial usage journal.
	// An empty value is legacy-unknown and is persisted as such on first
	// settlement; unknown rows never mutate aggregate used counters.
	AggregateUsageState string                 `json:"aggregate_usage_state,omitempty"`
	SubmissionBilling   *TaskSubmissionBilling `json:"submission_billing,omitempty"`
	BillingOperation    *TaskBillingOperation  `json:"billing_operation,omitempty"`
}

const (
	TaskAggregateUsageAccounted     = "accounted"
	TaskAggregateUsageLegacyUnknown = "legacy_unknown"

	TaskBillingStatusPending      = "settlement_pending"
	TaskBillingStatusCompleting   = "completion_pending"
	TaskBillingStatusReconciling  = "reconciliation_pending"
	TaskBillingStatusReady        = "ready"
	TaskBillingStatusManualReview = "manual_review"

	TaskBillingStageStatePending       = "pending"
	TaskBillingStageStateApplied       = "applied"
	TaskBillingStageStateUndone        = "undone"
	TaskBillingStageStateNotApplied    = "not_applied"
	TaskBillingStageStateNotApplicable = "not_applicable"
)

// TaskSubmissionBilling is the durable recovery snapshot for the window
// between upstream acceptance and billing readiness. It contains accounting
// amounts and uncertainty markers only; no credentials are persisted.
type TaskSubmissionBilling struct {
	// Snapshot taken under the reservation lock. Zero is a valid initial period.
	SubscriptionLastReset *int64 `json:"subscription_last_reset,omitempty"`
	PreConsumedQuota      int    `json:"pre_consumed_quota"`
	TargetQuota           int    `json:"target_quota"`
	FundingQuota          int    `json:"funding_quota"`
	TokenQuota            int    `json:"token_quota"`
	FundingUncertain      bool   `json:"funding_uncertain,omitempty"`
	TokenUncertain        bool   `json:"token_uncertain,omitempty"`
	Failure               string `json:"failure,omitempty"`
	UpdatedAt             int64  `json:"updated_at"`
}

// TaskBillingOperation is the durable admin-facing snapshot for a terminal
// refund/settlement that has not yet reached a complete journal state.
type TaskBillingOperation struct {
	Operation     string `json:"operation"`
	PreQuota      int    `json:"pre_quota"`
	TargetQuota   int    `json:"target_quota"`
	Delta         int    `json:"delta"`
	FundingStage  string `json:"funding_stage"`
	TokenStage    string `json:"token_stage"`
	FinalizeStage string `json:"finalize_stage"`
	Failure       string `json:"failure,omitempty"`
	UpdatedAt     int64  `json:"updated_at"`
}

// BillingReady reports whether automatic billing side effects are allowed.
// Empty is deliberately accepted for rows created before the readiness gate.
func (t *Task) BillingReady() bool {
	return t != nil && (t.BillingStatus == "" || t.BillingStatus == TaskBillingStatusReady)
}

// TokenBillingEnabled preserves legacy TokenId semantics while letting new
// rows explicitly record that no token balance was ever charged.
func (t *Task) TokenBillingEnabled() bool {
	if t == nil || t.PrivateData.TokenId <= 0 {
		return false
	}
	if t.TokenCharged == nil {
		return true
	}
	return *t.TokenCharged
}

func taskBillingReadyScope(query *gorm.DB) *gorm.DB {
	return query.Where("(billing_status IS NULL OR billing_status = ? OR billing_status = ?)", "", TaskBillingStatusReady)
}

// TaskBillingContext 记录任务提交时的计费参数，以便轮询阶段可以重新计算额度。
type TaskBillingContext struct {
	// nil means an older total-only snapshot. An explicit zero prices output for free.
	CompletionRatio *float64           `json:"completion_ratio,omitempty"`
	ModelPrice      float64            `json:"model_price,omitempty"`       // 模型单价
	GroupRatio      float64            `json:"group_ratio,omitempty"`       // 分组倍率
	ModelRatio      float64            `json:"model_ratio,omitempty"`       // 模型倍率
	OtherRatios     map[string]float64 `json:"other_ratios,omitempty"`      // 附加倍率（时长、分辨率等）
	OriginModelName string             `json:"origin_model_name,omitempty"` // 模型名称，必须为OriginModelName
	PerCallBilling  bool               `json:"per_call_billing,omitempty"`  // 按次计费：跳过轮询阶段的差额结算
}

// GetUpstreamTaskID 获取上游真实 task ID（用于与 provider 通信）
// 旧数据没有 UpstreamTaskID 时，TaskID 本身就是上游 ID
func (t *Task) GetUpstreamTaskID() string {
	if t.PrivateData.UpstreamTaskID != "" {
		return t.PrivateData.UpstreamTaskID
	}
	return t.TaskID
}

// GetResultURL 获取任务结果 URL（视频地址等）
// 新数据存在 PrivateData.ResultURL 中；旧数据回退到 FailReason（历史兼容）
func (t *Task) GetResultURL() string {
	if t.PrivateData.ResultURL != "" {
		if t.Status == TaskStatusFailure && common.PublicErrorText(t.PrivateData.ResultURL) != t.PrivateData.ResultURL {
			return ""
		}
		return t.PrivateData.ResultURL
	}
	if t.HasLegacyResultURL() {
		return t.FailReason
	}
	return ""
}

func (t *Task) HasLegacyResultURL() bool {
	if t.Status == TaskStatusFailure {
		return false
	}
	scheme, rest, ok := strings.Cut(strings.TrimSpace(t.FailReason), ":")
	return ok && (strings.EqualFold(scheme, "data") || strings.HasPrefix(rest, "//") &&
		(strings.EqualFold(scheme, "https") || strings.EqualFold(scheme, "http")))
}

// Older successful tasks use FailReason for their result URL.
func (t *Task) PublicFailReason() string {
	if t.Status == TaskStatusSuccess && t.HasLegacyResultURL() {
		return t.FailReason
	}
	return common.PublicErrorText(t.FailReason)
}

func (t *Task) PublicData() json.RawMessage {
	if t.Status == TaskStatusFailure && len(t.Data) > 0 {
		return json.RawMessage(common.PublicErrorFieldsJSON(string(t.Data)))
	}
	return t.Data
}

// GenerateTaskID 生成对外暴露的 task_xxxx 格式 ID
func GenerateTaskID() string {
	key, _ := common.GenerateRandomCharsKey(32)
	return "task_" + key
}

func (p *TaskPrivateData) Scan(val interface{}) error {
	bytesValue, _ := val.([]byte)
	if len(bytesValue) == 0 {
		return nil
	}
	return common.Unmarshal(bytesValue, p)
}

func (p TaskPrivateData) Value() (driver.Value, error) {
	if (p == TaskPrivateData{}) {
		return nil, nil
	}
	return common.Marshal(p)
}

// SyncTaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type SyncTaskQueryParams struct {
	Platform       constant.TaskPlatform
	ChannelID      string
	TaskID         string
	UserID         string
	Action         string
	Status         string
	StartTimestamp int64
	EndTimestamp   int64
	UserIDs        []int
}

func InitTask(platform constant.TaskPlatform, relayInfo *commonRelay.RelayInfo) *Task {
	properties := Properties{}
	privateData := TaskPrivateData{}
	if relayInfo != nil && relayInfo.ChannelMeta != nil {
		privateData.Key = relayInfo.ChannelMeta.ApiKey
		multi := relayInfo.ChannelMeta.ChannelIsMultiKey
		privateData.IsMultiKey = &multi
		if multi {
			index := relayInfo.ChannelMeta.ChannelMultiKeyIndex
			privateData.KeyIndex = &index
		}
		if relayInfo.UpstreamModelName != "" {
			properties.UpstreamModelName = relayInfo.UpstreamModelName
		}
		if relayInfo.OriginModelName != "" {
			properties.OriginModelName = relayInfo.OriginModelName
		}
	}

	// 使用预生成的公开 ID（如果有），否则新生成
	taskID := ""
	if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.PublicTaskID != "" {
		taskID = relayInfo.TaskRelayInfo.PublicTaskID
	} else {
		taskID = GenerateTaskID()
	}

	t := &Task{
		TaskID:      taskID,
		UserId:      relayInfo.UserId,
		Group:       relayInfo.UsingGroup,
		SubmitTime:  time.Now().Unix(),
		Status:      TaskStatusNotStart,
		Progress:    "0%",
		ChannelId:   relayInfo.ChannelId,
		Platform:    platform,
		Properties:  properties,
		PrivateData: privateData,
	}
	return t
}

func TaskGetAllUserTask(userId int, startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := taskBillingReadyScope(DB).Where("user_id = ?", userId)

	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		// 假设您已将前端传来的时间戳转换为数据库所需的时间格式，并处理了时间戳的验证和解析
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	// 获取数据
	err = query.Omit("channel_id").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

func TaskGetAllTasks(startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB

	// 添加过滤条件
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	// 获取数据
	err = query.Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}

	return tasks
}

// Progress can reach 100% before upstream finalization. Use the ranges
// around the two terminal statuses so the status index remains usable for
// older and unknown states as well. Always honor outstanding billing holds.
func unfinishedSyncTasks(query *gorm.DB) *gorm.DB {
	return taskBillingReadyScope(query).Where(
		"(status < ? OR (status > ? AND status < ?) OR status > ?)",
		TaskStatusFailure, TaskStatusFailure, TaskStatusSuccess, TaskStatusSuccess)
}

func GetTimedOutUnfinishedTasks(cutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	err := unfinishedSyncTasks(DB).
		Where("submit_time < ?", cutoffUnix).
		Order("submit_time").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// GetStalePendingBillingTasks returns submissions or terminal reconciliations
// whose worker may have died before billing became ready. UpdatedAt is the
// operation heartbeat: using SubmitTime would immediately reap an actively
// settling task that happened to run for longer than the grace period.
func GetStalePendingBillingTasks(cutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	err := DB.Where("billing_status IN ?", []string{TaskBillingStatusPending, TaskBillingStatusCompleting, TaskBillingStatusReconciling}).
		Where("updated_at < ?", cutoffUnix).
		Order("submit_time").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// MarkBillingManualReview is a pending->manual CAS. A concurrently committed
// aggregate baseline wins by changing the row to ready in its own transaction.
func (t *Task) MarkBillingManualReview(reason string) (bool, error) {
	if t == nil || t.ID <= 0 {
		return false, errors.New("task must be persisted before billing review")
	}
	if t.BillingStatus == TaskBillingStatusReconciling && t.PrivateData.BillingOperation != nil {
		t.PrivateData.BillingOperation.Failure = reason
		t.PrivateData.BillingOperation.UpdatedAt = common.GetTimestamp()
	} else {
		if t.PrivateData.SubmissionBilling == nil {
			t.PrivateData.SubmissionBilling = &TaskSubmissionBilling{}
		}
		t.PrivateData.SubmissionBilling.Failure = reason
		t.PrivateData.SubmissionBilling.UpdatedAt = common.GetTimestamp()
	}
	result := DB.Model(&Task{}).
		Where("id = ? AND billing_status = ?", t.ID, t.BillingStatus).
		Where("billing_status IN ?", []string{TaskBillingStatusPending, TaskBillingStatusCompleting, TaskBillingStatusReconciling}).
		Updates(map[string]interface{}{
			"billing_status": TaskBillingStatusManualReview,
			"private_data":   t.PrivateData,
			"updated_at":     common.GetTimestamp(),
		})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected > 0 {
		t.BillingStatus = TaskBillingStatusManualReview
		return true, nil
	}
	return false, nil
}

func (t *Task) BeginBillingReconciliation(operation TaskBillingOperation) (bool, error) {
	if t == nil || t.ID <= 0 {
		return false, errors.New("task must be persisted before billing reconciliation")
	}
	now := common.GetTimestamp()
	operation.UpdatedAt = now
	t.PrivateData.BillingOperation = &operation
	query := DB.Model(&Task{}).Where("id = ?", t.ID)
	if t.BillingStatus == TaskBillingStatusCompleting {
		query = query.Where("billing_status = ? AND status = ?", TaskBillingStatusCompleting, TaskStatusSuccess)
	} else {
		query = taskBillingReadyScope(query)
	}
	result := query.Updates(map[string]interface{}{
		"billing_status": TaskBillingStatusReconciling,
		"private_data":   t.PrivateData,
		"updated_at":     now,
	})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	t.BillingStatus = TaskBillingStatusReconciling
	return true, nil
}

func (t *Task) CompleteBillingReconciliation() (bool, error) {
	if t == nil || t.ID <= 0 {
		return false, errors.New("task must be persisted before billing reconciliation")
	}
	expected := TaskBillingStatusReconciling
	if t.BillingStatus == TaskBillingStatusCompleting {
		expected = TaskBillingStatusCompleting
	}
	result := DB.Model(&Task{}).
		Where("id = ? AND billing_status = ?", t.ID, expected).
		Updates(map[string]interface{}{
			"billing_status": TaskBillingStatusReady,
			"updated_at":     common.GetTimestamp(),
		})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected == 0 {
		return false, nil
	}
	t.BillingStatus = TaskBillingStatusReady
	return true, nil
}

func (t *Task) UpdateBillingReconciliationSnapshot(operation TaskBillingOperation, manual bool) error {
	if t == nil || t.ID <= 0 {
		return errors.New("task must be persisted before billing reconciliation")
	}
	now := common.GetTimestamp()
	operation.UpdatedAt = now
	status := TaskBillingStatusReconciling
	if manual {
		status = TaskBillingStatusManualReview
	}
	var mergedPrivateData TaskPrivateData
	err := DB.Transaction(func(tx *gorm.DB) error {
		var current Task
		if err := lockForUpdate(tx).Select("id", "billing_status", "private_data").
			Where("id = ?", t.ID).First(&current).Error; err != nil {
			return err
		}
		if current.BillingStatus != TaskBillingStatusReconciling {
			return ErrTaskBillingOperationPending
		}
		current.PrivateData.BillingOperation = &operation
		result := tx.Model(&Task{}).
			Where("id = ? AND billing_status = ?", t.ID, TaskBillingStatusReconciling).
			Updates(map[string]interface{}{
				"billing_status": status,
				"private_data":   current.PrivateData,
				"updated_at":     now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrTaskBillingOperationPending
		}
		mergedPrivateData = current.PrivateData
		return nil
	})
	if err != nil {
		return err
	}
	t.PrivateData = mergedPrivateData
	t.BillingStatus = status
	return nil
}

func GetAllUnFinishSyncTasks(limit int) []*Task {
	var tasks []*Task
	err := unfinishedSyncTasks(DB).Limit(limit).Order("id").Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// TaskPollCursor rotates bounded batches without writing to task rows. Each
// cycle has a fixed upper ID so that new submissions cannot postpone retries
// indefinitely. A restart simply begins a new cycle.
type TaskPollCursor struct {
	mu             sync.Mutex
	after, through int64
}

func (cursor *TaskPollCursor) Next(limit int) []*Task {
	cursor.mu.Lock()
	defer cursor.mu.Unlock()

	if cursor.after > 0 && limit > 0 {
		var tasks []*Task
		err := unfinishedSyncTasks(DB).
			Where("id > ? AND id <= ?", cursor.after, cursor.through).
			Order("id").Limit(limit).Find(&tasks).Error
		if err != nil {
			return nil
		}
		if len(tasks) > 0 {
			cursor.after = tasks[len(tasks)-1].ID
			if len(tasks) < limit || cursor.after == cursor.through {
				cursor.after = 0
			}
			return tasks
		}
		// The remaining rows may have finished via realtime queries.
	}
	cursor.after = 0
	tasks := GetAllUnFinishSyncTasks(limit)
	if limit > 0 && len(tasks) == limit {
		var latest Task
		if err := DB.Select("id").Last(&latest).Error; err == nil && latest.ID > tasks[len(tasks)-1].ID {
			cursor.after, cursor.through = tasks[len(tasks)-1].ID, latest.ID
		}
	}
	return tasks
}

// HasUnfinishedSyncTasks reports whether at least one async (Suno/video) task is
// still in progress. It is a cheap existence check (LIMIT 1) used to decide
// whether the async_task_poll system task needs to run; when no task is pending
// the scheduler skips creating a row entirely.
func HasUnfinishedSyncTasks() bool {
	var id int64
	err := unfinishedSyncTasks(DB.Model(&Task{})).
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByTaskId(userId int, taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = taskBillingReadyScope(DB).Where("user_id = ? and task_id = ?", userId, taskId).
		First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

func GetByTaskIds(userId int, taskIds []any) ([]*Task, error) {
	if len(taskIds) == 0 {
		return nil, nil
	}
	var task []*Task
	var err error
	err = taskBillingReadyScope(DB).Where("user_id = ? and task_id in (?)", userId, taskIds).
		Find(&task).Error
	if err != nil {
		return nil, err
	}
	return task, nil
}

func (Task *Task) Insert() error {
	var err error
	err = DB.Create(Task).Error
	return err
}

type taskSnapshot struct {
	Status     TaskStatus
	Progress   string
	StartTime  int64
	FinishTime int64
	FailReason string
	ResultURL  string
	Data       json.RawMessage
}

func (s taskSnapshot) Equal(other taskSnapshot) bool {
	return s.Status == other.Status &&
		s.Progress == other.Progress &&
		s.StartTime == other.StartTime &&
		s.FinishTime == other.FinishTime &&
		s.FailReason == other.FailReason &&
		s.ResultURL == other.ResultURL &&
		bytes.Equal(s.Data, other.Data)
}

func (t *Task) Snapshot() taskSnapshot {
	return taskSnapshot{
		Status:     t.Status,
		Progress:   t.Progress,
		StartTime:  t.StartTime,
		FinishTime: t.FinishTime,
		FailReason: t.FailReason,
		ResultURL:  t.PrivateData.ResultURL,
		Data:       t.Data,
	}
}

func (Task *Task) Update() error {
	var err error
	err = DB.Save(Task).Error
	return err
}

func (t *Task) UpdateQuota() error {
	return DB.Model(t).Update("quota", t.Quota).Error
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus and
// billing readiness. A stale poll must not clear a newer reconciliation hold.
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus. MySQL commonly
// reports changed rows rather than matched rows, so a same-value no-op update
// can also return false even when the status predicate still matched.
//
// Uses Model().Select("*").Updates() instead of Save() because GORM's Save
// falls back to INSERT ON CONFLICT when the WHERE-guarded UPDATE matches
// zero rows, which silently bypasses the CAS guard.
func (t *Task) UpdateWithStatus(fromStatus TaskStatus) (bool, error) {
	result := taskBillingReadyScope(DB.Model(t)).Where("status = ?", fromStatus).Select("*").Updates(t)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// TaskBulkUpdateByID applies polling errors only to tasks still eligible to
// poll. It has no per-task CAS; use UpdateWithStatus for billing transitions.
func TaskBulkUpdateByID(ids []int64, params map[string]any) error {
	if len(ids) == 0 {
		return nil
	}
	return unfinishedSyncTasks(DB.Model(&Task{})).
		Where("id in (?)", ids).
		Updates(params).Error
}

type TaskQuotaUsage struct {
	Mode  string  `json:"mode"`
	Count float64 `json:"count"`
}

// TaskCountAllTasks returns total tasks that match the given query params (admin usage)
func TaskCountAllTasks(queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{})
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	_ = query.Count(&total).Error
	return total
}

// TaskCountAllUserTask returns total tasks for given user
func TaskCountAllUserTask(userId int, queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := taskBillingReadyScope(DB.Model(&Task{})).Where("user_id = ?", userId)
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	_ = query.Count(&total).Error
	return total
}
func (t *Task) ToOpenAIVideo() *dto.OpenAIVideo {
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = t.TaskID
	openAIVideo.Status = t.Status.ToVideoStatus()
	openAIVideo.Model = t.Properties.OriginModelName
	openAIVideo.SetProgressStr(t.Progress)
	openAIVideo.CreatedAt = t.CreatedAt
	openAIVideo.CompletedAt = t.UpdatedAt
	openAIVideo.SetMetadata("url", t.GetResultURL())
	return openAIVideo
}

// ResolveTaskCredential uses submission provenance before current channel credentials.
// Legacy multi-key tasks cannot safely identify their submitting credential.
func ResolveTaskCredential(task *Task, channel *Channel) (string, error) {
	if task == nil {
		return "", errors.New("task credential unavailable")
	}
	if task.PrivateData.Key != "" {
		return task.PrivateData.Key, nil
	}
	if task.PrivateData.IsMultiKey != nil && *task.PrivateData.IsMultiKey {
		return "", errors.New("task credential provenance unavailable")
	}
	if channel == nil || channel.ChannelInfo.IsMultiKey || channel.Key == "" {
		return "", errors.New("task credential provenance unavailable")
	}
	return channel.Key, nil
}
