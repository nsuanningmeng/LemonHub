package model

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDirectSubscriptionChargePairsTokenAndUsage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mutate     func(*testing.T, subscriptionSettlementFixture)
		wantCharge int
	}{
		{"applied", nil, 20},
		{"token write rejected", func(t *testing.T, _ subscriptionSettlementFixture) { injectPostCommitUpdateError(t, "tokens") }, 0},
		{"wrong account", func(t *testing.T, f subscriptionSettlementFixture) {
			require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", f.sub.Id).Update("user_id", f.user.Id+1).Error)
		}, 0},
		{"plan exhausted", func(t *testing.T, f subscriptionSettlementFixture) {
			require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", f.sub.Id).Update("amount_total", 79).Error)
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			enableSubscriptionSettlementCache(t, f)
			if tc.mutate != nil {
				tc.mutate(t, f)
			}
			err := SettleDirectSubscriptionCharge(f.params.RequestId, f.user.Id, f.token.Id, f.token.Key, f.sub.Id, 20)
			if tc.wantCharge > 0 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			assertSubscriptionSettlementBalances(t, f, int64(60+tc.wantCharge), 1000, 940-tc.wantCharge, 60+tc.wantCharge)
			wallet, err := cacheGetUserBase(f.user.Id)
			require.NoError(t, err)
			assert.Equal(t, 1000, wallet.Quota)
			token, err := cacheGetTokenByKey(f.token.Key)
			require.NoError(t, err)
			assert.Equal(t, 940-tc.wantCharge, token.RemainQuota)
			assert.Equal(t, 60+tc.wantCharge, token.UsedQuota)
		})
	}
}

func TestDirectSubscriptionChargeCannotWrapUsage(t *testing.T) {
	f := newSubscriptionSettlementFixture(t, 100, 60)
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", f.sub.Id).Updates(map[string]any{"amount_total": 0, "amount_used": int64(math.MaxInt64 - 1)}).Error)
	require.Error(t, SettleDirectSubscriptionCharge(f.params.RequestId, f.user.Id, f.token.Id, f.token.Key, f.sub.Id, 2))
	assertSubscriptionSettlementBalances(t, f, math.MaxInt64-1, 1000, 940, 60)
}

func TestLegacySubscriptionRefundHonorsReceiptAndRollsBack(t *testing.T) {
	f := newSubscriptionSettlementFixture(t, 100, 60)
	injectPostCommitUpdateError(t, "subscription_pre_consume_records")
	require.Error(t, RefundSubscriptionPreConsume(f.params.RequestId))
	assertSubscriptionSettlementBalances(t, f, 60, 1000, 940, 60)
	for range 2 {
		require.NoError(t, RefundSubscriptionPreConsume(f.params.RequestId))
	}
	assertSubscriptionSettlementBalances(t, f, 0, 1000, 940, 60)
}

func TestLegacyRefundPreservesSettledZeroReceipt(t *testing.T) {
	f := newSubscriptionSettlementFixture(t, 100, 60)
	require.NoError(t, DB.Model(&SubscriptionPreConsumeRecord{}).Where("request_id = ?", f.params.RequestId).Updates(map[string]any{"status": "settled", "pre_consumed": 0}).Error)
	require.NoError(t, RefundSubscriptionPreConsume(f.params.RequestId))
	var record SubscriptionPreConsumeRecord
	require.NoError(t, DB.Where("request_id = ?", f.params.RequestId).First(&record).Error)
	assert.Equal(t, "settled", record.Status)
}
