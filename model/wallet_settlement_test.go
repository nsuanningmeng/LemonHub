package model

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWalletSettlementMirrorsOneAtomicBalanceChange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		charge   int
		rollback bool
	}{
		{"credit", -30, false}, {"debit", 20, false}, {"rejected_debit", 20, true}, {"rejected_credit", -30, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newSubscriptionSettlementFixture(t, 100, 60)
			enableSubscriptionSettlementCache(t, fixture)
			if tc.rollback {
				injectPostCommitUpdateError(t, "users")
			}
			err := SettleWalletAndToken(fixture.params.RequestId, fixture.user.Id, fixture.token.Id, fixture.token.Key, tc.charge)
			charge := tc.charge
			if tc.rollback {
				require.Error(t, err)
				charge = 0
			} else {
				require.NoError(t, err)
			}
			assertSubscriptionSettlementBalances(t, fixture, 60, 1000-charge, 940-charge, 60+charge)
			wallet, err := cacheGetUserBase(fixture.user.Id)
			require.NoError(t, err)
			assert.Equal(t, 1000-charge, wallet.Quota)
			token, err := cacheGetTokenByKey(fixture.token.Key)
			require.NoError(t, err)
			assert.Equal(t, 940-charge, token.RemainQuota)
			assert.Equal(t, 60+charge, token.UsedQuota)
			assert.Zero(t, common.RDB.SCard(context.Background(), getTaskBillingUserQuotaFenceKey(fixture.user.Id)).Val())
			assert.Zero(t, common.RDB.SCard(context.Background(), getTaskBillingTokenQuotaFenceKey(fixture.token.Key)).Val())
		})
	}
}

func TestWalletSettlementLostCommitAcknowledgementFencesBothBalances(t *testing.T) {
	fixture := newSubscriptionSettlementFixture(t, 100, 60)
	enableSubscriptionSettlementCache(t, fixture)
	db, err := DB.DB()
	require.NoError(t, err)
	original, statement := DB.ConnPool, DB.Statement.ConnPool
	pool := &batchOutcomeTestPool{DB: db, mode: "commit_applied", forced: errors.New("commit acknowledgement lost")}
	DB.ConnPool, DB.Statement.ConnPool = pool, pool
	t.Cleanup(func() { DB.ConnPool, DB.Statement.ConnPool = original, statement })
	err = SettleWalletAndToken(fixture.params.RequestId, fixture.user.Id, fixture.token.Id, fixture.token.Key, -60)
	require.ErrorIs(t, err, ErrWalletSettlementUncertain)
	DB.ConnPool, DB.Statement.ConnPool = original, statement
	assertSubscriptionSettlementBalances(t, fixture, 60, 1060, 1000, 0)
	_, err = TryReserveUserQuota(fixture.user.Id, 1)
	assert.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	_, err = TryReserveTokenQuota(fixture.token.Id, fixture.token.Key, 1, false)
	assert.ErrorIs(t, err, ErrQuotaCacheUnavailable)
}

func TestTerminalRefundOfDeletedTokenDoesNotReenableIt(t *testing.T) {
	for _, source := range []string{"wallet", "subscription"} {
		t.Run(source, func(t *testing.T) {
			fixture := newSubscriptionSettlementFixture(t, 100, 60)
			enableSubscriptionSettlementCache(t, fixture)
			require.NoError(t, fixture.token.Delete())
			wallet, subscription := 1000, 0
			if source == "wallet" {
				require.NoError(t, SettleWalletAndToken(fixture.params.RequestId, fixture.user.Id, fixture.token.Id, fixture.token.Key, -60))
				wallet, subscription = 1060, 60
			} else {
				_, err := ReserveSubscriptionBilling(fixture.params)
				require.Error(t, err)
				require.NoError(t, RefundSubscriptionBilling(fixture.params))
			}
			var token Token
			require.NoError(t, DB.Unscoped().First(&token, fixture.token.Id).Error)
			assert.True(t, token.DeletedAt.Valid)
			assert.Equal(t, 1000, token.RemainQuota)
			assert.Zero(t, token.UsedQuota)
			assert.Equal(t, wallet, getUserQuotaFromDB(t, fixture.user.Id))
			var sub UserSubscription
			require.NoError(t, DB.First(&sub, fixture.sub.Id).Error)
			assert.EqualValues(t, subscription, sub.AmountUsed)
			_, err := ValidateUserToken(fixture.token.Key)
			assert.Error(t, err)
		})
	}
}

func TestWalletSettlementDatabaseMatrix(t *testing.T) {
	runSettlementDatabaseMatrix(t, func(t *testing.T, db *gorm.DB) {
		redis := common.RedisEnabled
		common.RedisEnabled = false
		t.Cleanup(func() { common.RedisEnabled = redis })
		t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(&Token{}, &User{})) })
		require.NoError(t, db.AutoMigrate(&User{}, &Token{}))
		u := User{Username: "ledger", Quota: 940}
		require.NoError(t, db.Create(&u).Error)
		token := Token{UserId: u.Id, Key: "fixture", RemainQuota: 940, UsedQuota: 60}
		require.NoError(t, db.Create(&token).Error)

		// Simulate a site transfer between the hold and the refund. Rejecting
		// the wallet credit must also roll back the preceding token update.
		require.NoError(t, db.Model(&u).UpdateColumn("site_id", u.SiteId+1).Error)
		require.Error(t, SettleWalletAndToken("refused", u.Id, token.Id, token.Key, -60))
		var stored Token
		require.NoError(t, db.First(&stored, token.Id).Error)
		assert.Equal(t, 940, stored.RemainQuota)
		assert.Equal(t, 60, stored.UsedQuota)
		require.NoError(t, db.Model(&u).UpdateColumn("site_id", token.SiteId).Error)
		require.NoError(t, SettleWalletAndToken("refund", u.Id, token.Id, token.Key, -60))
		require.NoError(t, db.First(&stored, token.Id).Error)
		assert.Equal(t, 1000, stored.RemainQuota)
		assert.Zero(t, stored.UsedQuota)
		var wallet User
		require.NoError(t, db.First(&wallet, u.Id).Error)
		assert.Equal(t, 1000, wallet.Quota)
	})
}

// A separate Redis connection models a peer starting its transaction between
// preflight and Lua. Release the owner only after the first guarded rejection,
// without scheduling sleeps or depending on worker timing.
type quotaSettlementPeer struct {
	client              *redis.Client
	key, trigger, owner string
	installed, released bool
}

func (*quotaSettlementPeer) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*quotaSettlementPeer) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func (p *quotaSettlementPeer) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	args := cmd.Args()
	if !p.installed && len(args) > 1 && args[1] == p.trigger {
		p.installed = true
		return ctx, p.client.SAdd(ctx, p.key, p.owner).Err()
	}
	return ctx, nil
}

func (p *quotaSettlementPeer) AfterProcess(ctx context.Context, cmd redis.Cmder) error {
	args := cmd.Args()
	if p.installed && !p.released && len(args) > 1 && args[1] == quotaSettlementState {
		p.released = true
		return p.client.SRem(ctx, p.key, p.owner).Err()
	}
	return nil
}

func TestWalletSettlementDoesNotRejectConcurrentAuthenticationOrReservation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		user    bool
		trigger string
	}{
		{"wallet_read", true, ""}, {"token_read", false, ""},
		{"wallet_reserve", true, userQuotaReserveScript}, {"token_reserve", false, tokenQuotaReserveScript},
		{"unlimited_token_reserve", false, tokenQuotaDeltaScript}, {"compensation", false, tokenQuotaDeltaScript},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			enableSubscriptionSettlementCache(t, f)
			options := *common.RDB.Options()
			client := redis.NewClient(&options)
			t.Cleanup(func() { _ = client.Close() })
			peer := &quotaSettlementPeer{client: client, key: getTaskBillingTokenQuotaFenceKey(f.token.Key), trigger: tc.trigger, owner: subscriptionBillingFencePrefix + "peer|settling"}
			if tc.user {
				peer.key = getTaskBillingUserQuotaFenceKey(f.user.Id)
			}
			if tc.trigger == "" {
				require.NoError(t, client.SAdd(t.Context(), peer.key, peer.owner).Err())
				peer.installed = true
			}
			common.RDB.AddHook(peer)
			wallet, remaining, used := 1000, 940, 60
			switch tc.name {
			case "wallet_read":
				got, err := GetUserQuota(f.user.Id, false)
				require.NoError(t, err)
				assert.Equal(t, wallet, got)
			case "token_read":
				got, err := GetTokenByKey(f.token.Key, false)
				require.NoError(t, err)
				assert.Equal(t, remaining, got.RemainQuota)
			case "wallet_reserve":
				ok, err := TryReserveUserQuota(f.user.Id, 20)
				require.NoError(t, err)
				require.True(t, ok)
				wallet -= 20
			case "compensation":
				require.NoError(t, IncreaseTokenQuota(f.token.Id, f.token.Key, 20))
				remaining, used = remaining+20, used-20
			default:
				ok, err := TryReserveTokenQuota(f.token.Id, f.token.Key, 20, tc.name == "unlimited_token_reserve")
				require.NoError(t, err)
				require.True(t, ok)
				remaining, used = remaining-20, used+20
			}
			require.True(t, peer.released)
			assertSubscriptionSettlementBalances(t, f, 60, wallet, remaining, used)
			cachedUser, err := cacheGetUserBase(f.user.Id)
			require.NoError(t, err)
			assert.Equal(t, wallet, cachedUser.Quota)
			cachedToken, err := cacheGetTokenByKey(f.token.Key)
			require.NoError(t, err)
			assert.Equal(t, remaining, cachedToken.RemainQuota)
			assert.Equal(t, used, cachedToken.UsedQuota)
		})
	}
}

func TestWalletSettlementLostReservationAcknowledgmentDoesNotReplayDebit(t *testing.T) {
	f := newSubscriptionSettlementFixture(t, 100, 60)
	enableSubscriptionSettlementCache(t, f)
	hook := &failAfterMatchingRedisCommand{needle: tokenQuotaReserveScript, err: errors.New("lost debit reply")}
	common.RDB.AddHook(hook)
	ok, err := TryReserveTokenQuota(f.token.Id, f.token.Key, 20, false)
	require.True(t, hook.fired.Load())
	require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	assert.False(t, ok)
	cached, err := cacheGetTokenByKey(f.token.Key)
	require.NoError(t, err)
	assert.Equal(t, 920, cached.RemainQuota)
	assert.Equal(t, 80, cached.UsedQuota)
	assertSubscriptionSettlementBalances(t, f, 60, 1000, 940, 60)
}

func TestWalletSettlementPreservesConcurrentTopUpCredit(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })
	user := createReserveTestUser(t, 1000)
	require.NoError(t, populateUserCache(user))
	order := TopUp{UserId: user.Id, Amount: 1, Money: 1, TradeNo: "topup-during-settlement",
		PaymentProvider: PaymentProviderEpay, PaymentMethod: "alipay", Status: common.TopUpStatusPending}
	require.NoError(t, DB.Create(&order).Error)

	options := *common.RDB.Options()
	client := redis.NewClient(&options)
	t.Cleanup(func() { _ = client.Close() })
	peer := &quotaSettlementPeer{client: client, key: getTaskBillingUserQuotaFenceKey(user.Id),
		trigger: userQuotaDeltaScript, owner: subscriptionBillingFencePrefix + "peer|settling"}
	common.RDB.AddHook(peer)
	status, credit, err := CompleteEpayTopUp(order.TradeNo, 0, 1)
	require.NoError(t, err)
	require.Equal(t, common.TopUpStatusSuccess, status)
	require.Equal(t, 500000, credit)
	require.True(t, peer.installed)
	// End the peer's settlement even if the credit path did not wait for it.
	require.NoError(t, client.SRem(t.Context(), peer.key, peer.owner).Err())
	_, repeated, err := CompleteEpayTopUp(order.TradeNo, 0, 1)
	require.NoError(t, err)
	assert.Zero(t, repeated)
	assert.Equal(t, 501000, getUserQuotaFromDB(t, user.Id))
	available, err := GetUserQuota(user.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 501000, available)
}

func TestWalletAndTaskSettlementDoNotStrandEachOthersFences(t *testing.T) {
	for _, first := range []string{"task", "subscription_token"} {
		t.Run(first, func(t *testing.T) {
			f := newSubscriptionSettlementFixture(t, 100, 60)
			enableSubscriptionSettlementCache(t, f)
			base := TaskBillingStageParams{
				TaskType: TaskBillingTypeTask, TaskRecordId: 17, Operation: "refund",
				UserId: f.user.Id, TokenId: f.token.Id, TokenKey: f.token.Key, BillingSource: "wallet",
			}
			userFence := getTaskBillingUserQuotaFenceKey(f.user.Id)
			tokenFence := getTaskBillingTokenQuotaFenceKey(f.token.Key)
			var expectedUser, expectedToken []string
			if first == "task" {
				owner, err := BeginTaskBillingOperationFences(base)
				require.NoError(t, err)
				expectedUser, expectedToken = []string{owner}, []string{owner}
				err = SettleWalletAndToken(f.params.RequestId, f.user.Id, f.token.Id, f.token.Key, -60)
				assert.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			} else {
				// A subscription settlement can own the token alone. Failed
				// task admission must not leave its new wallet fence behind.
				owner := subscriptionBillingFencePrefix + "peer|settling"
				require.NoError(t, common.RDB.SAdd(t.Context(), tokenFence, owner).Err())
				expectedToken = []string{owner}
				_, err := BeginTaskBillingOperationFences(base)
				assert.ErrorIs(t, err, ErrQuotaCacheUnavailable)
			}
			assertSubscriptionSettlementBalances(t, f, 60, 1000, 940, 60)
			assert.ElementsMatch(t, expectedUser, common.RDB.SMembers(t.Context(), userFence).Val())
			assert.ElementsMatch(t, expectedToken, common.RDB.SMembers(t.Context(), tokenFence).Val())
		})
	}
}
