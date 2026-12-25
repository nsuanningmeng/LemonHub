package model

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSettlementRecoveryRejectsChangedState(t *testing.T) {
	for _, change := range []string{"new_owner", "new_hash", "new_fence", "db_failure", "pending_debit", "recovered_by_peer"} {
		t.Run(change, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			server := useUserCacheMiniRedis(t)
			ctx := t.Context()
			key := getTaskBillingUserQuotaFenceKey(f.user.Id)
			cacheKey := getUserCacheKey(f.user.Id)
			owner := subscriptionBillingFencePrefix + f.params.RequestId + "|" + common.GetUUID()
			require.NoError(t, common.RDB.SAdd(ctx, key, owner).Err())
			if change == "pending_debit" {
				resetBatchUpdateTestState(t)
				addNewRecord(BatchUpdateTypeUserQuota, f.user.Id, -10)
			}
			// Change state after Redis was inspected and before publication.
			const callback = "test:change-during-settlement-recovery"
			require.NoError(t, DB.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table != "users" {
					return
				}
				switch change {
				case "recovered_by_peer":
					peer := f.user
					peer.Quota -= 20 // A later reservation already hit the new hash.
					tx.AddError(populateUserCacheAfterTaskBillingFences(peer, []string{owner}))
				case "new_owner":
					owner = subscriptionBillingFencePrefix + "replacement|" + common.GetUUID()
					tx.AddError(common.RDB.Del(ctx, key).Err())
					tx.AddError(common.RDB.SAdd(ctx, key, owner).Err())
				case "new_hash":
					tx.AddError(common.RDB.HSet(ctx, cacheKey, "Quota", 50, "QuotaGeneration", "replacement").Err())
				case "new_fence":
					tx.AddError(common.RDB.Set(ctx, getUserQuotaUncertaintyKey(f.user.Id), "inflight:other", 0).Err())
				case "db_failure":
					tx.AddError(errors.New("lost connection while reading balance"))
				}
			}))
			t.Cleanup(func() { assert.NoError(t, DB.Callback().Query().Remove(callback)) })
			got, err := GetUserCache(f.user.Id)
			if change == "recovered_by_peer" {
				require.NoError(t, err)
				assert.Equal(t, f.user.Quota-20, got.Quota)
				return
			}
			require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			assert.True(t, common.RDB.SIsMember(ctx, key, owner).Val())
			if change == "new_hash" {
				assert.Equal(t, "50", common.RDB.HGet(ctx, cacheKey, "Quota").Val())
				assert.Equal(t, "replacement", common.RDB.HGet(ctx, cacheKey, "QuotaGeneration").Val())
			} else {
				assert.False(t, server.Exists(cacheKey))
			}
		})
	}
}

func TestSettlementRecoveryDatabaseMatrix(t *testing.T) {
	runSettlementDatabaseMatrix(t, func(t *testing.T, db *gorm.DB) {
		t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(&Token{}, &User{})) })
		require.NoError(t, db.AutoMigrate(&User{}, &Token{}))
		useUserCacheMiniRedis(t)
		ctx := t.Context()
		user := createReserveTestUser(t, 1000)
		token := Token{UserId: user.Id, Key: common.GetUUID(), RemainQuota: 940, UsedQuota: 60, Status: common.TokenStatusEnabled, ExpiredTime: -1}
		require.NoError(t, db.Create(&token).Error)

		// A settlement has debited both rows but its connection hasn't yet
		// confirmed COMMIT. Both hashes are gone. A separate reader must not
		// publish the pre-commit snapshot while the original writer is active.
		tx := db.Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		require.NoError(t, applyDirectCharge(tx, user.Id, token.Id, token.Key, 0, 40, false))
		for _, key := range []string{getTaskBillingUserQuotaFenceKey(user.Id), getTaskBillingTokenQuotaFenceKey(token.Key)} {
			require.NoError(t, common.RDB.SAdd(ctx, key, subscriptionBillingFencePrefix+"pending|"+common.GetUUID()).Err())
		}

		// Wait for the actual recovery SELECT, without relying on sleeps.
		var started sync.Once
		reading := make(chan struct{})
		const callback = "test:await-recovery-read"
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(q *gorm.DB) {
			if _, ok := q.Statement.Model.(*User); ok {
				started.Do(func() { close(reading) })
			}
		}))
		t.Cleanup(func() { assert.NoError(t, db.Callback().Query().Remove(callback)) })
		done := make(chan error, 1)
		go func() {
			got, err := GetUserCache(user.Id)
			if err == nil && got.Quota != 960 {
				err = errors.New("recovery published the uncommitted wallet snapshot")
			}
			done <- err
		}()
		select {
		case <-reading:
			err := tx.Commit().Error
			result := <-done
			require.NoError(t, err)
			require.NoError(t, result)
		case err := <-done:
			t.Fatalf("recovery finished before the writer released its row: %v", err)
		case <-time.After(5 * time.Second):
			tx.Rollback()
			t.Fatalf("recovery did not lock the wallet row: %v", <-done)
		}
		recovered, err := ValidateUserToken(token.Key)
		require.NoError(t, err)
		assert.Equal(t, 900, recovered.RemainQuota)
		assert.Equal(t, 100, recovered.UsedQuota)
		ok, err := TryReserveUserQuota(user.Id, 961)
		require.NoError(t, err)
		assert.False(t, ok)
		require.NoError(t, SettleWalletAndToken(common.GetUUID(), user.Id, token.Id, token.Key, 10))
		assert.Equal(t, 950, getUserQuotaFromDB(t, user.Id))
		stored := getTokenFromDB(t, token.Id)
		assert.Equal(t, 890, stored.RemainQuota)
		assert.Equal(t, 110, stored.UsedQuota)
	})
}

func TestQuotaDebitRecoversLostCommitWhenDatabaseReadbackFails(t *testing.T) {
	for _, mode := range []string{"commit_applied", "commit_not_applied"} {
		t.Run(mode, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			server := useUserCacheMiniRedis(t)
			require.NoError(t, populateUserCache(f.user))
			_, err := GetTokenByKey(f.token.Key, true)
			require.NoError(t, err)
			original, statement := DB.ConnPool, DB.Statement.ConnPool
			forced := injectDebitOutcomeError(t, mode)
			const callback = "test:unavailable-after-lost-commit"
			require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				tx.AddError(errors.New("database unavailable"))
			}))
			failing := true
			t.Cleanup(func() {
				if failing {
					assert.NoError(t, DB.Callback().Query().Remove(callback))
				}
			})
			ok, err := TryReserveUserQuota(f.user.Id, 10)
			require.ErrorIs(t, err, forced)
			assert.False(t, ok)
			ok, err = TryReserveTokenQuota(f.token.Id, f.token.Key, 10, false)
			require.ErrorIs(t, err, forced)
			assert.False(t, ok)
			DB.ConnPool, DB.Statement.ConnPool = original, statement
			require.NoError(t, DB.Callback().Query().Remove(callback))
			failing = false
			assert.True(t, server.Exists(getTaskBillingUserQuotaFenceKey(f.user.Id)))
			assert.True(t, server.Exists(getTaskBillingTokenQuotaFenceKey(f.token.Key)))
			server.FastForward(time.Minute)
			user, err := GetUserCache(f.user.Id)
			require.NoError(t, err)
			token, err := ValidateUserToken(f.token.Key)
			require.NoError(t, err)
			charge := 0
			if mode == "commit_applied" {
				charge = 10
			}
			assert.Equal(t, 1000-charge, user.Quota)
			assert.Equal(t, 940-charge, token.RemainQuota)
			assert.Equal(t, 60+charge, token.UsedQuota)
			assertSubscriptionSettlementBalances(t, f, 60, user.Quota, token.RemainQuota, token.UsedQuota)
		})
	}
}

// Requests that share recovery still own separate precharges. No successful
// caller may inherit another caller's debit result or spend the same units.
func TestConcurrentReservationsAfterSettlementRecovery(t *testing.T) {
	f := newSubscriptionSettlementFixture(t, 100, 60)
	useUserCacheMiniRedis(t)
	ctx := t.Context()
	for _, key := range []string{getTaskBillingUserQuotaFenceKey(f.user.Id), getTaskBillingTokenQuotaFenceKey(f.token.Key)} {
		require.NoError(t, common.RDB.SAdd(ctx, key, subscriptionBillingFencePrefix+"lost|"+common.GetUUID()).Err())
	}
	const peers = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan error, peers)
	for range peers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ok, err := TryReserveTokenQuota(f.token.Id, f.token.Key, 10, false)
			if err == nil && ok {
				ok, err = TryReserveUserQuota(f.user.Id, 10)
			}
			if !ok && err == nil {
				err = errors.New("rejected a valid reservation after recovery")
			}
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	wallet, err := GetUserCache(f.user.Id)
	require.NoError(t, err)
	token, err := ValidateUserToken(f.token.Key)
	require.NoError(t, err)
	assert.Equal(t, 1000-10*peers, wallet.Quota)
	assert.Equal(t, 940-10*peers, token.RemainQuota)
	assert.Equal(t, 60+10*peers, token.UsedQuota)
	assertSubscriptionSettlementBalances(t, f, 60, wallet.Quota, token.RemainQuota, token.UsedQuota)
}
