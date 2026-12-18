package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRiskConfigSharedPoolAndInitializationFailure(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), newGormConfig(true))
	require.NoError(t, err)
	main, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, main.Close()) })
	for _, tc := range []struct {
		driver common.DatabaseType
		open   int
	}{{common.DatabaseTypeSQLite, 24}, {common.DatabaseTypeMySQL, 4}, {common.DatabaseTypePostgreSQL, 0}} {
		budget := sqlPoolBudget{open: tc.open}
		budget.apply(main)
		p, err := openRiskReadPools(db, tc.driver, budget, func() (*gorm.DB, error) {
			t.Fatal("unexpected extra connection pool")
			return nil, nil
		})
		require.NoError(t, err)
		assert.Nil(t, p)
		assert.Equal(t, tc.open, main.Stats().MaxOpenConnections)
	}

	// Exercise a failure on the second dial without requiring a live server.
	budget := sqlPoolBudget{open: 24, idle: 12}
	budget.apply(main)
	first, err := gorm.Open(sqlite.Open(":memory:"), newGormConfig(true))
	require.NoError(t, err)
	extra, err := first.DB()
	require.NoError(t, err)
	injected := errors.New("dial failed")
	calls := 0
	p, err := openRiskReadPools(db, common.DatabaseTypeMySQL, budget, func() (*gorm.DB, error) {
		calls++
		if calls == 1 {
			return first, nil
		}
		return nil, injected
	})
	require.ErrorIs(t, err, injected)
	assert.Nil(t, p)
	assert.Error(t, extra.Ping())
	require.NoError(t, main.Ping())
	assert.Equal(t, budget.open, main.Stats().MaxOpenConnections)
}

// Called only with the validated, disposable MySQL and PostgreSQL fixtures.
func testRiskReadPools(t *testing.T, dsn string) {
	oldDB, oldLog, oldMaster := DB, LOG_DB, common.IsMasterNode
	oldLogType, oldPools := common.LogDatabaseType(), riskPools.Swap(nil)
	DB, LOG_DB, common.IsMasterNode = nil, nil, false
	t.Cleanup(func() {
		riskLimitsCache.Delete(riskSnapshotKey{DB, 29})
		riskPolicyCache.Delete(riskSnapshotKey{DB, 29})
		closeErr := CloseDB()
		DB, LOG_DB, common.IsMasterNode = oldDB, oldLog, oldMaster
		common.SetLogDatabaseType(oldLogType)
		initCol()
		riskPools.Store(oldPools)
		require.NoError(t, closeErr)
	})
	t.Setenv("SQL_DSN", dsn)
	t.Setenv("LOG_SQL_DSN", "")
	t.Setenv("SQL_MAX_OPEN_CONNS", "24")
	t.Setenv("SQL_MAX_IDLE_CONNS", "12")
	require.NoError(t, InitDB())
	require.NoError(t, InitLogDB())
	stats := RiskPoolStats()
	require.EqualValues(t, 1, stats["sql_pools_isolated"])
	assert.EqualValues(t, 24, stats["sql_main_max_open"]+stats["sql_admission_max_open"]+stats["sql_review_max_open"])
	main, err := DB.DB()
	require.NoError(t, err)
	admission, err := admissionDB().DB()
	require.NoError(t, err)
	review, err := reviewDB().DB()
	require.NoError(t, err)

	user := User{SiteId: 29, Username: "pool", AffCode: "test04", AuthVersion: 7}
	require.NoError(t, DB.Create(&user).Error)
	token := Token{SiteId: user.SiteId, UserId: user.Id, Key: "synthetic-pool-key"}
	require.NoError(t, DB.Create(&token).Error)
	channel := Channel{Name: "pool", Key: "synthetic-pool-channel"}
	require.NoError(t, DB.Create(&channel).Error)
	cfg := riskcfg.Default()
	cfg.Version = 1
	cfg.Limits.Mode = "redis"
	limits, err := common.Marshal(riskAdmission{Limits: cfg.Limits})
	require.NoError(t, err)
	policy, err := sealRiskSettings(user.SiteId, cfg, false)
	require.NoError(t, err)
	require.NoError(t, DB.Create(&RiskConfigState{SiteID: user.SiteId, Version: cfg.Version, Published: policy, Admission: limits}).Error)

	// Occupy the entire normal pool. Both lanes must still read the same
	// committed data, even on cache misses.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	main.SetMaxOpenConns(1)
	held, err := main.Conn(ctx)
	require.NoError(t, err)
	defer held.Close()
	got, _, err := GetRiskLimits(ctx, user.SiteId, user.Id, "")
	require.NoError(t, err)
	assert.Equal(t, cfg.Limits, got)
	ok, err := RelayAuthorized(ctx, user.SiteId, user.Id, token.Id, user.AuthVersion, token.Key)
	require.NoError(t, err)
	assert.True(t, ok)
	event := riskcfg.Event{SiteID: user.SiteId, UserID: user.Id, ChannelID: channel.Id, Version: cfg.Version, Policy: cfg.DefaultPolicy}
	route, err := ReadRiskRoute(ctx, event)
	require.NoError(t, err)
	published, err := route.Config(ctx)
	require.NoError(t, err)
	assert.Equal(t, cfg.Version, published.Version)
	_, err = RiskCacheEpoch(ctx, event.SiteID, event.Policy)
	require.NoError(t, err)
	assert.True(t, RiskDispatchAllowed(ctx, event, cfg.DefaultPolicy))
	require.NoError(t, held.Close())

	// Review failures must neither permit disclosure nor break business auth.
	require.NoError(t, review.Close())
	assert.False(t, RiskDispatchAllowed(ctx, event, cfg.DefaultPolicy))
	_, err = RiskCacheEpoch(ctx, event.SiteID, event.Policy)
	assert.Error(t, err)
	ok, err = RelayAuthorized(ctx, user.SiteId, user.Id, token.Id, user.AuthVersion, token.Key)
	require.NoError(t, err)
	assert.True(t, ok)
	require.NoError(t, DB.Model(&user).Update("status", common.UserStatusDisabled).Error)
	ok, err = RelayAuthorized(ctx, user.SiteId, user.Id, token.Id, user.AuthVersion, token.Key)
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, CloseDB())
	assert.Error(t, main.Ping())
	assert.Error(t, admission.Ping())
}
