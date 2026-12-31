package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMySQLRewardBackfillFindsDistinctUsersBeforeHotHistoryDrains(t *testing.T) {
	db := setupRewardMySQLTestDB(t)
	migrateRewardContinuousMySQLFixture(t, db)
	busy := createReserveTestUser(t, 0)
	quiet := createReserveTestUser(t, 0)
	missed := createReserveTestUser(t, 0)
	other := createReserveTestUser(t, 0)
	payer := createReserveTestUser(t, 0)
	// Leave exactly one user on the next probe page.
	for range rewardProbeUsers - 5 {
		createReserveTestUser(t, 0)
	}
	last := createReserveTestUser(t, 0)
	logs := make([]Log, 1500)
	for i := range logs {
		logs[i] = Log{UserId: busy.Id, Type: LogTypeConsume, CreatedAt: 100}
	}
	logs = append(logs,
		Log{UserId: last.Id, Type: LogTypeConsume, CreatedAt: 180},
		Log{UserId: quiet.Id, Type: LogTypeConsume, CreatedAt: 190},
		Log{UserId: missed.Id, Type: LogTypeConsume, CreatedAt: 191},
		Log{UserId: missed.Id, Type: LogTypeError, CreatedAt: 192},
		Log{UserId: missed.Id, Type: LogTypeError, CreatedAt: 193},
		Log{UserId: other.Id, Type: LogTypeConsume, SiteId: 1, CreatedAt: 194},
		Log{UserId: other.Id, Type: LogTypeError, CreatedAt: 195},
		Log{UserId: payer.Id, Type: LogTypeConsume, CreatedAt: 199},
		Log{UserId: other.Id, Type: LogTypeConsume, CreatedAt: 200},
	)
	require.NoError(t, db.CreateInBatches(&logs, 100).Error)
	require.NoError(t, db.Create(&TopUp{UserId: payer.Id, TradeNo: "already-paid", Status: common.TopUpStatusSuccess, CompleteTime: 110}).Error)
	campaign, err := CreateRewardCampaign(continuousMySQLInput("hot-history", "either", 100, 200), busy.Id)
	require.NoError(t, err)
	require.NoError(t, ProcessRewardCampaignBatch(t.Context(), campaign.Id, 500))
	var initial []UserReward
	require.NoError(t, db.Order("id").Find(&initial).Error)
	require.Len(t, initial, 2)
	// Reconstruct the v0.5.50 progress table with a committed partial page.
	var before RewardDistributionState
	require.NoError(t, db.First(&before, campaign.Id).Error)
	require.NoError(t, db.Exec("ALTER TABLE reward_distribution_states DROP COLUMN usage_probe_cursor_id").Error)
	for range 2 {
		require.NoError(t, db.AutoMigrate(&RewardDistributionState{}))
	}
	var upgraded RewardDistributionState
	require.NoError(t, db.First(&upgraded, campaign.Id).Error)
	require.Equal(t, before, upgraded)
	require.NoError(t, InitializeRewardActivityCapture())
	require.NoError(t, ProcessRewardCampaignBatch(t.Context(), campaign.Id, 500))
	var early []int
	require.NoError(t, db.Model(&UserReward{}).Pluck("user_id", &early).Error)
	assert.ElementsMatch(t, []int{payer.Id, busy.Id, quiet.Id}, early, "a quiet user must not wait behind thousands of repeat calls")
	var state RewardDistributionState
	require.NoError(t, db.First(&state, campaign.Id).Error)
	assert.False(t, state.UsageDone)
	assert.LessOrEqual(t, state.UsageCursorID, int64(1000))
	require.Positive(t, state.UsageProbeCursorID)
	require.Less(t, state.UsageProbeCursorID, int64(last.Id))
	require.NoError(t, InitializeRewardActivityCapture())
	require.NoError(t, ProcessRewardCampaignBatch(t.Context(), campaign.Id, 500))
	require.NoError(t, db.First(&state, campaign.Id).Error)
	require.EqualValues(t, -1, state.UsageProbeCursorID)
	require.False(t, state.UsageDone)
	require.NoError(t, db.Model(&UserReward{}).Pluck("user_id", &early).Error)
	assert.ElementsMatch(t, []int{payer.Id, busy.Id, quiet.Id, last.Id}, early)
	drainRewardContinuousMySQL(t, db, 500)
	var all []UserReward
	require.NoError(t, db.Order("id").Find(&all).Error)
	require.Len(t, all, 5)
	assert.Equal(t, initial, all[:2])
	assert.Equal(t, missed.Id, all[4].UserID)
	require.NoError(t, db.First(campaign, campaign.Id).Error)
	assert.Equal(t, 5, campaign.RecipientCount)
}

func TestMySQLRewardLegacyTimeIndexKeepsCursorAcrossUpgrades(t *testing.T) {
	db := setupRewardMySQLTestDB(t)
	migrateRewardContinuousMySQLFixture(t, db)
	require.NoError(t, db.Exec("ALTER TABLE logs DROP INDEX idx_created_at_id, ADD INDEX idx_created_at_id(id,created_at)").Error)
	require.NoError(t, InitializeRewardActivityCapture())
	busy := createReserveTestUser(t, 0)
	campaign, err := CreateRewardCampaign(continuousMySQLInput("legacy-time", "either", 100, 200), busy.Id)
	require.NoError(t, err)
	var logs []Log
	var expected []int
	for i := range 19 {
		user := createReserveTestUser(t, 0)
		row := Log{UserId: user.Id, Type: LogTypeConsume, CreatedAt: 100 + int64(i/7), RequestId: fmt.Sprint(i)}
		if i%4 == 0 {
			row.Type = LogTypeError
		} else {
			expected = append(expected, user.Id)
		}
		logs = append(logs, row)
	}
	require.NoError(t, db.Create(&logs).Error)
	require.NoError(t, ProcessRewardCampaignBatch(t.Context(), campaign.Id, 3))
	var state RewardDistributionState
	require.NoError(t, db.First(&state, campaign.Id).Error)
	require.False(t, state.UsageDone)
	require.EqualValues(t, logs[3].Id, state.UsageCursorID, "legacy index seek skips errors in the cursor second")
	// Old workers also persisted a request ID alongside the numeric cursor.
	require.NoError(t, db.Model(&state).Update("usage_cursor_key", logs[3].RequestId).Error)
	require.NoError(t, InitializeRewardActivityCapture())
	drainRewardContinuousMySQL(t, db, 3)
	var granted []int
	require.NoError(t, db.Model(&UserReward{}).Pluck("user_id", &granted).Error)
	assert.ElementsMatch(t, expected, granted)
}

func TestMySQLRewardTimeIndexRemovedDuringBackfill(t *testing.T) {
	db := setupRewardMySQLTestDB(t)
	migrateRewardContinuousMySQLFixture(t, db)
	require.NoError(t, db.Exec("ALTER TABLE logs DROP INDEX idx_created_at_id").Error)
	user := createReserveTestUser(t, 0)
	next := createReserveTestUser(t, 0)
	campaign, err := CreateRewardCampaign(continuousMySQLInput("changed-index", "usage", 100, 200), user.Id)
	require.NoError(t, err)
	require.NoError(t, db.Create(&[]Log{
		{UserId: user.Id, Type: LogTypeConsume, CreatedAt: 100},
		{UserId: next.Id, Type: LogTypeConsume, CreatedAt: 110},
	}).Error)
	require.NoError(t, ProcessRewardCampaignBatch(t.Context(), campaign.Id, 1))
	require.NoError(t, db.Exec("ALTER TABLE logs DROP INDEX idx_created_at_type").Error)
	drainRewardContinuousMySQL(t, db, 1)
	require.NoError(t, db.First(campaign, campaign.Id).Error)
	assert.Equal(t, 2, campaign.RecipientCount)
	var granted []int
	require.NoError(t, db.Model(&UserReward{}).Pluck("user_id", &granted).Error)
	assert.ElementsMatch(t, []int{user.Id, next.Id}, granted)
}
