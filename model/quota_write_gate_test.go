package model

import (
	"testing"
	"testing/synctest"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQuotaWriteGateWaitsOnlyForSameRow(t *testing.T) {
	defer common.SetMainDatabaseType(common.MainDatabaseType())
	common.SetMainDatabaseType(common.DatabaseTypeMySQL)
	synctest.Test(t, func(t *testing.T) {
		var users, channels quotaWriteGate
		done := make(chan struct{})
		release := users.lock(DB, 7)
		go func() {
			users.lock(DB, 7)()
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Error("same-row writer entered before release")
		default:
		}

		users.lock(DB, 8)()
		channels.lock(DB, 7)()
		release()
		<-done
		synctest.Wait()
		assert.Empty(t, users.rows)
		assert.Empty(t, channels.rows)
	})
}

func TestQuotaWriteGatePoolAndTransactionScope(t *testing.T) {
	oldDB := DB
	defer func() { DB = oldDB }()
	defer common.SetMainDatabaseType(common.MainDatabaseType())
	var gate quotaWriteGate
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	unlock := gate.lock(DB, 1)
	assert.Empty(t, gate.rows)
	unlock()
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	DB = DB.Session(&gorm.Session{PrepareStmt: true})
	unlock = gate.lock(DB, 1)
	assert.Len(t, gate.rows, 1)
	unlock()

	tx := DB.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	DB = tx
	unlock = gate.lock(DB, 1)
	assert.Empty(t, gate.rows, "even the global handle must bypass a pinned transaction")
	unlock()
}

func TestQuotaWriteGateIndependentWalletAndUsageWrites(t *testing.T) {
	setupUserUpdateTestState(t)
	user := createReserveTestUser(t, 100)
	defer common.SetMainDatabaseType(common.MainDatabaseType())
	common.SetMainDatabaseType(common.DatabaseTypeMySQL)
	failure := injectPostCommitUpdateError(t, "users")
	require.ErrorIs(t, persistUserQuotaDeltaDirect(user.Id, -5), failure)
	require.Empty(t, userQuotaWrites.rows)
	UpdateUserUsedQuotaAndRequestCount(user.Id, 5)
	UpdateUserUsedQuota(user.Id, -2)
	require.NoError(t, persistUserQuotaDeltaDirect(user.Id, 2))
	var got User
	require.NoError(t, DB.First(&got, user.Id).Error)
	assert.Equal(t, 97, got.Quota)
	assert.Equal(t, 3, got.UsedQuota)
	assert.Equal(t, 1, got.RequestCount)
	assert.Empty(t, userQuotaWrites.rows)
}

func TestQuotaWriteGateAtCapacityKeepsExistingRowsSerialized(t *testing.T) {
	defer common.SetMainDatabaseType(common.MainDatabaseType())
	common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	synctest.Test(t, func(t *testing.T) {
		var gate quotaWriteGate
		releases := make([]func(), 4096)
		for i := range releases {
			releases[i] = gate.lock(DB, i+1)
		}
		done := make(chan struct{})
		go func() {
			gate.lock(DB, 1)()
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Error("active row lost its gate at capacity")
		default:
		}
		release := gate.lock(DB, 4097)
		assert.Len(t, gate.rows, len(releases))
		release()
		for _, release := range releases {
			release()
		}
		<-done
		synctest.Wait()
		assert.Empty(t, gate.rows)
	})
}
