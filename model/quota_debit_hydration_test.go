package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Pause the actual reservation just before its SQL commit. A second connection
// can still read the old committed balance while the Redis debit is visible.
type quotaHydrationPool struct {
	*sql.DB
	beforeCommit func()
}

func (p *quotaHydrationPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &quotaHydrationTx{Tx: tx, pool: p}, nil
}

type quotaHydrationTx struct {
	*sql.Tx
	pool *quotaHydrationPool
}

func (tx *quotaHydrationTx) Commit() error {
	if run := tx.pool.beforeCommit; run != nil {
		tx.pool.beforeCommit = nil
		run()
	}
	return tx.Tx.Commit()
}

func TestQuotaDebitHydrationDuringCommit(t *testing.T) {
	for _, target := range []string{"user", "token"} {
		t.Run(target, func(t *testing.T) {
			// File-backed SQLite allows a separate reader to see the last
			// committed row. The package's default in-memory DB has one connection.
			setupToolStore(t)
			require.NoError(t, DB.AutoMigrate(&User{}, &Token{}))
			server := useUserCacheMiniRedis(t)
			now := time.Now()
			server.SetTime(now)
			user := createReserveTestUser(t, 100)
			token := createReserveTestToken(t, 100)
			require.NoError(t, populateUserCache(user))
			_, err := GetTokenByKey(token.Key, true)
			require.NoError(t, err)

			db, err := DB.DB()
			require.NoError(t, err)
			db.SetMaxOpenConns(2)
			pool := &quotaHydrationPool{DB: db}
			pool.beforeCommit = func() {
				// The writer owns one connection. Have the reader report contention
				// immediately instead of waiting on the transaction paused here.
				assert.NoError(t, DB.Exec("PRAGMA busy_timeout = 0").Error)
				// The old balance hash expires between the debit and COMMIT.
				// The competing read may temporarily fail closed. It must never
				// leave an old snapshot spendable after the writer commits.
				server.FastForward(2 * time.Minute)
				server.SetTime(now.Add(2 * time.Minute))
				if target == "user" {
					_, _ = GetUserCache(user.Id)
				} else {
					_, _ = GetTokenByKey(token.Key, false)
				}
			}
			original, statement := DB.ConnPool, DB.Statement.ConnPool
			DB.ConnPool, DB.Statement.ConnPool = pool, pool
			t.Cleanup(func() { DB.ConnPool, DB.Statement.ConnPool = original, statement })

			var reserved bool
			if target == "user" {
				reserved, err = TryReserveUserQuota(user.Id, 70)
			} else {
				reserved, err = TryReserveTokenQuota(token.Id, token.Key, 70, false)
			}
			require.NoError(t, err)
			require.True(t, reserved)
			require.Nil(t, pool.beforeCommit)
			if target == "user" {
				got, err := GetUserCache(user.Id)
				require.NoError(t, err)
				assert.Equal(t, 30, getUserQuotaFromDB(t, user.Id))
				assert.Equal(t, 30, got.Quota)
				return
			}
			got, err := ValidateUserToken(token.Key)
			require.NoError(t, err)
			stored := getTokenFromDB(t, token.Id)
			assert.Equal(t, 30, stored.RemainQuota)
			assert.Equal(t, 70, stored.UsedQuota)
			assert.Equal(t, 30, got.RemainQuota)
			assert.Equal(t, 70, got.UsedQuota)
		})
	}
}
