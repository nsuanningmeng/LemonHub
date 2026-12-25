package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacySettlementRecoveryOnAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		charge, cachedCharge int
	}{
		{"committed_refund_missing_from_redis", -60, 0},
		{"rolled_back_debit_still_in_redis", 0, 30},
		{"committed_debit_missing_from_redis", 20, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			requestID := common.GetUUID()
			if tc.charge != 0 {
				// Ordinary wallet requests have no subscription receipt.
				require.NoError(t, SettleWalletAndToken(requestID, f.user.Id, f.token.Id, f.token.Key, tc.charge))
			}
			server := useUserCacheMiniRedis(t)
			now := time.Now()
			server.SetTime(now.Add(-2 * time.Minute))
			ctx := t.Context()
			require.NoError(t, populateUserCache(f.user))
			_, err := GetTokenByKey(f.token.Key, true)
			require.NoError(t, err)
			require.NoError(t, common.RDB.HSet(ctx, getUserCacheKey(f.user.Id), "Quota", 1000-tc.cachedCharge).Err())
			require.NoError(t, common.RDB.HSet(ctx, getTokenCacheKey(f.token.Key),
				"RemainQuota", 940-tc.cachedCharge, "UsedQuota", 60+tc.cachedCharge).Err())

			// This is the complete pre-upgrade Redis record. No timestamps,
			// lease, or journal entry are available to the recovering node.
			walletFence := getTaskBillingUserQuotaFenceKey(f.user.Id)
			tokenFence := getTaskBillingTokenQuotaFenceKey(f.token.Key)
			for _, key := range []string{walletFence, tokenFence} {
				require.NoError(t, common.RDB.SAdd(ctx, key, "inflight:subscription-billing|"+requestID+"|"+common.GetUUID()).Err())
			}
			_, err = GetTokenByKey(f.token.Key, false)
			require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			_, err = GetUserCache(f.user.Id)
			require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			server.FastForward(2 * time.Minute)
			server.SetTime(now)

			for range 2 {
				token, err := ValidateUserToken(f.token.Key)
				require.NoError(t, err)
				assert.Equal(t, 940-tc.charge, token.RemainQuota)
				assert.Equal(t, 60+tc.charge, token.UsedQuota)
				user, err := GetUserCache(token.UserId)
				require.NoError(t, err)
				assert.Equal(t, 1000-tc.charge, user.Quota)
			}
			assert.False(t, server.Exists(walletFence))
			assert.False(t, server.Exists(tokenFence))
			assertSubscriptionSettlementBalances(t, f, 60, 1000-tc.charge, 940-tc.charge, 60+tc.charge)

			require.NoError(t, SettleWalletAndToken(common.GetUUID(), f.user.Id, f.token.Id, f.token.Key, 10))
			assertSubscriptionSettlementBalances(t, f, 60, 990-tc.charge, 930-tc.charge, 70+tc.charge)
		})
	}
}

func TestLegacySettlementRecoveryOnFirstUserReadAfterUpgrade(t *testing.T) {
	f := newSubscriptionSettlementFixture(t, 100, 60)
	server := useUserCacheMiniRedis(t)
	key := getTaskBillingUserQuotaFenceKey(f.user.Id)
	// Only the old persistent wallet set remains, as after an upgrade
	// with the token already settled and the live wallet hash expired.
	for range 2 {
		owner := "inflight:subscription-billing|" + common.GetUUID() + "|" + common.GetUUID()
		require.NoError(t, common.RDB.SAdd(t.Context(), key, owner).Err())
	}
	token, err := ValidateUserToken(f.token.Key)
	require.NoError(t, err)
	user, err := GetUserCache(token.UserId)
	require.NoError(t, err)
	assert.Equal(t, f.user.Quota, user.Quota)
	assert.Equal(t, f.user.SiteId, user.SiteId)
	assert.False(t, server.Exists(key))
	assertSubscriptionSettlementBalances(t, f, 60, 1000, 940, 60)
}

func TestLegacySettlementRecoveryPreservesOtherOwners(t *testing.T) {
	for _, tc := range []string{"task_operation", "user_commit_unknown", "malformed_attempt"} {
		t.Run(tc, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			useUserCacheMiniRedis(t)
			ctx := t.Context()
			key := getTaskBillingUserQuotaFenceKey(f.user.Id)
			owner := "inflight:subscription-billing|" + f.params.RequestId + "|" + common.GetUUID()
			if tc == "malformed_attempt" {
				owner = "inflight:subscription-billing|request|zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"
			}
			require.NoError(t, common.RDB.SAdd(ctx, key, owner).Err())
			if tc == "task_operation" {
				owner = taskBillingOperationFenceValue(TaskBillingStageParams{TaskType: TaskBillingTypeTask, TaskRecordId: 77, Operation: "refund"})
				require.NoError(t, common.RDB.SAdd(ctx, key, owner).Err())
			} else if tc == "user_commit_unknown" {
				require.NoError(t, common.RDB.Set(ctx, getUserQuotaUncertaintyKey(f.user.Id), "subscription_commit_unknown:pending", 0).Err())
			}
			_, err := GetUserCache(f.user.Id)
			require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			present, err := common.RDB.SIsMember(ctx, key, owner).Result()
			require.NoError(t, err)
			assert.True(t, present)
			if tc == "user_commit_unknown" {
				value, err := common.RDB.Get(ctx, getUserQuotaUncertaintyKey(f.user.Id)).Result()
				require.NoError(t, err)
				assert.Equal(t, "subscription_commit_unknown:pending", value)
			}
			assertSubscriptionSettlementBalances(t, f, 60, 1000, 940, 60)
		})
	}
}

func TestSettlementRecoveryAfterLostSubscriptionCommitReply(t *testing.T) {
	for _, mode := range []string{"commit_applied", "commit_not_applied"} {
		t.Run(mode, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			server := useUserCacheMiniRedis(t)
			now := time.Now()
			server.SetTime(now.Add(-2 * time.Minute))
			require.NoError(t, populateUserCache(f.user))
			_, err := GetTokenByKey(f.token.Key, true)
			require.NoError(t, err)
			db, err := DB.DB()
			require.NoError(t, err)
			original, statement := DB.ConnPool, DB.Statement.ConnPool
			pool := &batchOutcomeTestPool{DB: db, mode: mode, forced: errors.New("lost subscription commit acknowledgement")}
			DB.ConnPool, DB.Statement.ConnPool = pool, pool
			t.Cleanup(func() { DB.ConnPool, DB.Statement.ConnPool = original, statement })
			_, err = SettleSubscriptionBilling(f.params)
			DB.ConnPool, DB.Statement.ConnPool = original, statement
			require.ErrorIs(t, err, ErrSubscriptionBillingUncertain)
			var before SubscriptionPreConsumeRecord
			require.NoError(t, DB.Where("request_id = ?", f.params.RequestId).First(&before).Error)
			_, err = GetUserCache(f.user.Id)
			require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			_, err = GetTokenByKey(f.token.Key, false)
			require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			server.FastForward(2 * time.Minute)
			server.SetTime(now)

			token, err := ValidateUserToken(f.token.Key)
			require.NoError(t, err)
			user, err := GetUserCache(token.UserId)
			require.NoError(t, err)
			var after SubscriptionPreConsumeRecord
			require.NoError(t, DB.Where("request_id = ?", f.params.RequestId).First(&after).Error)
			assert.Equal(t, before, after, "recovering the cache must preserve the original settlement receipt")
			if mode == "commit_not_applied" {
				assert.Equal(t, 1000, user.Quota)
				assert.Equal(t, 940, token.RemainQuota)
				assert.Equal(t, 60, token.UsedQuota)
				assertSubscriptionSettlementBalances(t, f, 60, 1000, 940, 60)
				return
			}
			assert.Equal(t, 940, user.Quota)
			assert.Equal(t, 840, token.RemainQuota)
			assert.Equal(t, 160, token.UsedQuota)
			receipt, err := SettleSubscriptionBilling(f.params)
			require.NoError(t, err)
			assert.Equal(t, subscriptionBillingReceipt(&before), receipt)
			assertSubscriptionSettlementBalances(t, f, 100, 940, 840, 160)
		})
	}
}

// Run a second authentication between the wallet's SQL commit and the
// first Redis refund. The suspended finalizer then resumes normally.
type beforeSettlementCredit struct {
	run func()
}

func (h *beforeSettlementCredit) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	args := cmd.Args()
	if h.run != nil && len(args) > 1 && args[1] == taskUserQuotaDeltaScript {
		run := h.run
		h.run = nil
		run()
	}
	return ctx, nil
}

func (*beforeSettlementCredit) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (*beforeSettlementCredit) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*beforeSettlementCredit) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestSettlementRecoveryAfterDelayedWalletCredit(t *testing.T) {
	f := newSubscriptionSettlementFixture(t, 100, 60)
	server := useUserCacheMiniRedis(t)
	now := time.Now()
	server.SetTime(now.Add(-2 * time.Minute))
	require.NoError(t, populateUserCache(f.user))
	_, err := GetTokenByKey(f.token.Key, true)
	require.NoError(t, err)
	hook := &beforeSettlementCredit{run: func() {
		server.FastForward(2 * time.Minute)
		server.SetTime(now)
		token, err := ValidateUserToken(f.token.Key)
		require.NoError(t, err)
		user, err := GetUserCache(token.UserId)
		require.NoError(t, err)
		assert.Equal(t, 1020, user.Quota)
		assert.Equal(t, 960, token.RemainQuota)
		assert.Equal(t, 40, token.UsedQuota)
	}}
	common.RDB.AddHook(hook)
	require.NoError(t, SettleWalletAndToken(common.GetUUID(), f.user.Id, f.token.Id, f.token.Key, -20))
	require.Nil(t, hook.run)
	wallet, err := cacheGetUserBase(f.user.Id)
	require.NoError(t, err)
	token, err := cacheGetTokenByKey(f.token.Key)
	require.NoError(t, err)
	assert.Equal(t, 1020, wallet.Quota)
	assert.Equal(t, 960, token.RemainQuota)
	assert.Equal(t, 40, token.UsedQuota)
	assertSubscriptionSettlementBalances(t, f, 60, 1020, 960, 40)
}
