package model

import (
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTaskBillingResumesAtOwnerLimit(t *testing.T) {
	for _, count := range []int{64, 65} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			useUserCacheMiniRedis(t)
			ctx := t.Context()
			p := TaskBillingStageParams{TaskType: TaskBillingTypeTask, Operation: "refund",
				UserId: 7, TokenId: 8, TokenKey: common.GetUUID(), BillingSource: "wallet"}
			userKey := getTaskBillingUserQuotaFenceKey(p.UserId)
			tokenKey := getTaskBillingTokenQuotaFenceKey(p.TokenKey)
			owners := make([]string, count)
			for i := range owners {
				p.TaskRecordId = int64(i + 1)
				owners[i] = taskBillingOperationFenceValue(p)
			}
			// Previous versions could leave a 65th owner before an upgrade.
			for _, key := range []string{userKey, tokenKey} {
				require.NoError(t, common.RDB.SAdd(ctx, key, owners).Err())
			}
			resumed, err := BeginTaskBillingOperationFences(p)
			require.NoError(t, err)
			assert.Equal(t, owners[count-1], resumed)
			next := p
			next.TaskRecordId++
			_, err = BeginTaskBillingOperationFences(next)
			require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			for _, key := range []string{userKey, tokenKey} {
				got, err := common.RDB.SMembers(ctx, key).Result()
				require.NoError(t, err)
				assert.ElementsMatch(t, owners, got)
			}

			// Resuming a known owner still cannot bypass an unknown commit.
			require.NoError(t, common.RDB.SRem(ctx, tokenKey, owners[0]).Err())
			require.NoError(t, common.RDB.SAdd(ctx, tokenKey, "inflight:task-billing|uncertain").Err())
			_, err = BeginTaskBillingOperationFences(p)
			require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			assert.True(t, common.RDB.SIsMember(ctx, userKey, resumed).Val())
			assert.True(t, common.RDB.SIsMember(ctx, tokenKey, resumed).Val())
		})
	}
}

func TestSettlementDebitKeepsBalanceWhileWaitingForSQL(t *testing.T) {
	for _, source := range []string{"wallet", "subscription_overflow"} {
		t.Run(source, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			server := useUserCacheMiniRedis(t)
			ctx := t.Context()
			require.NoError(t, populateUserCache(f.user))
			_, err := GetTokenByKey(f.token.Key, true)
			require.NoError(t, err)
			userKey := getUserCacheKey(f.user.Id)
			tokenKey := getTokenCacheKey(f.token.Key)
			metadata := func(key string) []any {
				fields, err := common.RDB.HMGet(ctx, key, "QuotaGeneration", "CacheExpiresAt", "CacheMAC").Result()
				require.NoError(t, err)
				return fields
			}
			userMeta, tokenMeta := metadata(userKey), metadata(tokenKey)
			server.SetTTL(userKey, 10*time.Millisecond)
			server.SetTTL(tokenKey, 10*time.Millisecond)

			// Let both original TTLs elapse after generation capture but before
			// the wallet write finishes. No settlement owner may be visible yet.
			const callback = "test:balance-expiry-during-settlement"
			waited := false
			require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table != "users" || waited {
					return
				}
				waited = true
				assert.False(t, server.Exists(getTaskBillingUserQuotaFenceKey(f.user.Id)))
				assert.False(t, server.Exists(getTaskBillingTokenQuotaFenceKey(f.token.Key)))
				server.FastForward(time.Second)
			}))
			t.Cleanup(func() { assert.NoError(t, DB.Callback().Update().Remove(callback)) })
			subUsed, wallet, remaining, used := int64(60), 980, 920, 80
			if source == "wallet" {
				err = SettleWalletAndToken(f.params.RequestId, f.user.Id, f.token.Id, f.token.Key, 20)
			} else {
				_, err = SettleSubscriptionBilling(f.params)
				subUsed, wallet, remaining, used = 100, 940, 840, 160
			}
			require.NoError(t, err)
			require.True(t, waited)
			assertSubscriptionSettlementBalances(t, f, subUsed, wallet, remaining, used)
			assert.Equal(t, userMeta, metadata(userKey))
			assert.Equal(t, tokenMeta, metadata(tokenKey))
			assert.Equal(t, strconv.Itoa(wallet), common.RDB.HGet(ctx, userKey, "Quota").Val())
			assert.Equal(t, strconv.Itoa(remaining), common.RDB.HGet(ctx, tokenKey, "RemainQuota").Val())
			assert.Equal(t, strconv.Itoa(used), common.RDB.HGet(ctx, tokenKey, "UsedQuota").Val())
			assert.False(t, server.Exists(getTaskBillingUserQuotaFenceKey(f.user.Id)))
			assert.False(t, server.Exists(getTaskBillingTokenQuotaFenceKey(f.token.Key)))
		})
	}
}
