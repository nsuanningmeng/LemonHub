package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-sql-driver/mysql"
	"golang.org/x/time/rate"
)

// Old installations can have idx_created_at_id(id,created_at). GORM does
// not reorder existing indexes. Check the actual keys once per log store
// before using a MySQL-specific plan, including for a separate log DB.
type rewardLogIndexes struct {
	timeID, timeType, userID bool
	probes                   *rate.Limiter
}

func rewardUsageIndexes(ctx context.Context) *rewardLogIndexes {
	if !common.UsingLogDatabase(common.DatabaseTypeMySQL) {
		return nil
	}
	store := registeredRewardActivityStore(LOG_DB)
	if store == nil {
		return nil
	}
	if cached := store.logIndexes.Load(); cached != nil {
		return cached
	}
	// SHOW INDEX also works on MySQL 5.7, which has no IS_VISIBLE column.
	var keys []struct {
		Name      string `gorm:"column:Key_name"`
		Position  int    `gorm:"column:Seq_in_index"`
		Column    string `gorm:"column:Column_name"`
		Kind      string `gorm:"column:Index_type"`
		Visible   string `gorm:"column:Visible"`
		Ignored   string `gorm:"column:Ignored"`
		Direction string `gorm:"column:Collation"`
	}
	if err := LOG_DB.WithContext(ctx).Raw("SHOW INDEX FROM logs").Scan(&keys).Error; err != nil {
		if ctx.Err() == nil {
			common.SysError("reward log index check failed, using default pagination: " + err.Error())
			store.logIndexes.Store(&rewardLogIndexes{})
		}
		return nil
	}
	cols := map[string][2]string{}
	for _, key := range keys {
		if key.Position < 1 || key.Position > 2 || key.Visible == "NO" || key.Ignored == "YES" || key.Kind != "BTREE" || key.Direction != "A" {
			continue
		}
		pair := cols[key.Name]
		pair[key.Position-1] = key.Column
		cols[key.Name] = pair
	}
	indexes := &rewardLogIndexes{
		timeID:   cols["idx_created_at_id"] == [2]string{"created_at", "id"},
		timeType: cols["idx_created_at_type"] == [2]string{"created_at", "type"},
		userID:   cols["idx_user_id_id"] == [2]string{"user_id", "id"},
		// Shared across all campaigns on this log store. Never wait for a
		// token: the authoritative scan and queued events take precedence.
		probes: rate.NewLimiter(rate.Every(100*time.Millisecond), 1),
	}
	store.logIndexes.Store(indexes)
	return indexes
}

// Online index maintenance can invalidate an earlier SHOW INDEX. Retry
// the original unhinted page only for MySQL's missing-key error.
func forgetMissingRewardIndex(indexes *rewardLogIndexes, err error) bool {
	var mysqlErr *mysql.MySQLError
	if !errors.As(err, &mysqlErr) || mysqlErr.Number != 1176 {
		return false
	}
	if store := registeredRewardActivityStore(LOG_DB); store != nil {
		store.logIndexes.CompareAndSwap(indexes, nil)
	}
	return true
}

func (indexes *rewardLogIndexes) allowProbe(campaign RewardCampaign, state RewardDistributionState, limit int) bool {
	if indexes == nil || !indexes.userID || (!indexes.timeID && !indexes.timeType) {
		return false
	}
	// Don't probe a short first page or restart a finished user sweep.
	started := state.UsageCursorID > 0 || state.UsageCursorAt > campaign.StartTime
	return started && state.UsageProbeCursorID >= 0 && limit >= 128 && indexes.probes.Allow()
}

// When only (created_at,type) is available, ordering the whole remaining
// interval by created_at,id can scan and sort millions of rows per page.
// Finish the current second using the exact time and type, then read later
// seconds in index order. A full page may end anywhere within a second, so
// only commit complete seconds and resume the last one from its first ID.
func legacyMySQLRewardUsagePage(ctx context.Context, state RewardDistributionState, limit int) ([]Log, int64, int64, bool, error) {
	const source = "logs FORCE INDEX (idx_created_at_type)"
	const fields = "id, user_id, site_id, type, created_at"
	db := LOG_DB.WithContext(ctx)
	var rows []Log
	err := db.Table(source).Select(fields).
		Where("created_at = ? AND type = ? AND id > ?", state.UsageCursorAt, LogTypeConsume, state.UsageCursorID).
		Order("id").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, 0, 0, false, err
	}
	remaining := limit - len(rows)
	if remaining == 0 {
		return rows, state.UsageCursorAt, int64(rows[len(rows)-1].Id), false, nil
	}
	var later []Log
	err = db.Table(source).Select(fields).
		Where("created_at > ? AND created_at < ?", state.UsageCursorAt, state.BackfillEnd).
		Order("created_at").Limit(remaining).Find(&later).Error
	if err != nil {
		return nil, 0, 0, false, err
	}
	if len(later) == remaining {
		last := later[len(later)-1].CreatedAt
		for len(later) > 0 && later[len(later)-1].CreatedAt == last {
			later = later[:len(later)-1]
		}
		return append(rows, later...), last, 0, false, nil
	}
	return append(rows, later...), state.BackfillEnd, 0, true, nil
}

const (
	rewardProbeUsers = 16
	// One user ID plus two log rows per account, and a shared upper bound.
	rewardProbeBudget = 3*rewardProbeUsers + 1
)

// A few heavy callers can occupy thousands of time pages. While that scan
// runs, sample two recent rows per user with bounded index seeks. The ID
// near the end of the interval is only a hint. Missing or out-of-order logs
// remain covered by the independent time cursor and durable source events.
func probeRewardUsage(ctx context.Context, state RewardDistributionState, indexes *rewardLogIndexes) ([]Log, int64, error) {
	var ids []int
	err := DB.WithContext(ctx).Unscoped().Model(&User{}).Where("id > ?", state.UsageProbeCursorID).
		Order("id").Limit(rewardProbeUsers).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return nil, -1, err
	}
	source := "logs FORCE INDEX (idx_created_at_id)"
	if !indexes.timeID {
		source = "logs FORCE INDEX (idx_created_at_type)"
	}
	db := LOG_DB.WithContext(ctx)
	var upper []int
	err = db.Table(source).Where("created_at >= ? AND created_at < ?", state.UsageCursorAt, state.BackfillEnd).
		Order("created_at DESC").Limit(1).Pluck("id", &upper).Error
	if err != nil || len(upper) == 0 {
		return nil, -1, err
	}
	// LIMIT before any site, status or time filtering: even an ineligible
	// user with a long history must not turn a seek into an unbounded scan.
	const recent = `SELECT id, user_id, site_id, type, created_at
        FROM logs FORCE INDEX (idx_user_id_id)
        WHERE user_id = ? AND id <= ? ORDER BY id DESC LIMIT 2`
	queries := make([]string, len(ids))
	args := make([]any, 0, 2*len(ids))
	for i, id := range ids {
		queries[i] = "(" + recent + ")"
		args = append(args, id, upper[0])
	}
	var rows []Log
	query := recent
	if len(queries) > 1 {
		query = strings.Join(queries, " UNION ALL ")
	}
	if err := db.Raw(query, args...).Scan(&rows).Error; err != nil {
		return nil, -1, err
	}
	if len(ids) < rewardProbeUsers {
		return rows, -1, nil
	}
	return rows, int64(ids[len(ids)-1]), nil
}
