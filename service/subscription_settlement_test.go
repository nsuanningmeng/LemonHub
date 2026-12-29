package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type subscriptionSessionFixture struct {
	ctx     *gin.Context
	info    *relaycommon.RelayInfo
	session *BillingSession
	user    model.User
	token   model.Token
	sub     model.UserSubscription
}

func newSubscriptionSessionFixture(t *testing.T, preference string, total int64, forcePreConsume bool) subscriptionSessionFixture {
	t.Helper()
	truncate(t)
	resetShutdownRefundFailures(t)
	for _, record := range []interface{}{&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}} {
		if !model.DB.Migrator().HasTable(record) {
			require.NoError(t, model.DB.AutoMigrate(record))
		}
	}
	t.Cleanup(func() {
		require.NoError(t, model.DB.Where("1 = 1").Delete(&model.SubscriptionPreConsumeRecord{}).Error)
		require.NoError(t, model.DB.Where("1 = 1").Delete(&model.SubscriptionPlan{}).Error)
	})
	// TestMain already disables both. Async performance samples still read
	// RedisEnabled after settlement, so avoid rewriting it during cleanup.
	require.False(t, common.RedisEnabled)
	require.False(t, common.BatchUpdateEnabled)
	// Service TestMain installs the shared database directly. Initialize the
	// model's dialect-specific quoted columns through its normal DB setup path.
	t.Setenv("LOG_SQL_DSN", "")
	previousLogDB := model.LOG_DB
	require.NoError(t, model.InitLogDB())
	t.Cleanup(func() { model.LOG_DB = previousLogDB })

	user := model.User{
		Username: "subscription-session-" + common.GetUUID(), SiteId: 17,
		Quota: 1000, Status: common.UserStatusEnabled, Group: "default",
		AffCode: "sub-session-" + common.GetRandomString(8),
	}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{
		UserId: user.Id, SiteId: user.SiteId, Key: "sub-session-token-" + common.GetUUID(),
		RemainQuota: 1000, Status: common.TokenStatusEnabled, ExpiredTime: -1,
	}
	require.NoError(t, model.DB.Create(&token).Error)
	plan := model.SubscriptionPlan{
		Title: "Session plan", DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1,
		Enabled: true, TotalAmount: total, QuotaResetPeriod: model.SubscriptionResetNever,
	}
	require.NoError(t, model.DB.Create(&plan).Error)
	model.InvalidateSubscriptionPlanCache(plan.Id)
	now := model.GetDBTimestamp()
	sub := model.UserSubscription{
		UserId: user.Id, PlanId: plan.Id, AmountTotal: total, AllowWalletOverflow: true,
		Status: "active", StartTime: now - 60, EndTime: now + 3600,
	}
	require.NoError(t, model.DB.Create(&sub).Error)
	info := &relaycommon.RelayInfo{
		RequestId: "subscription-session-request-" + common.GetUUID(), OriginModelName: "test-model",
		UserId: user.Id, UserQuota: 1000, TokenId: token.Id, TokenKey: token.Key,
		ForcePreConsume: forcePreConsume, UserSetting: dto.UserSetting{BillingPreference: preference},
	}
	ctx := taskBillingTestContext()
	ctx.Set("token_quota", 1000)
	session, apiErr := NewBillingSession(ctx, info, 60)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	info.Billing = session
	require.Equal(t, BillingSourceSubscription, info.BillingSource)
	return subscriptionSessionFixture{ctx: ctx, info: info, session: session, user: user, token: token, sub: sub}
}

func assertSubscriptionSessionBalances(t *testing.T, fixture subscriptionSessionFixture, subscriptionUsed int64, wallet, tokenRemaining, tokenUsed int) {
	t.Helper()
	assert.Equal(t, subscriptionUsed, getSubscriptionUsed(t, fixture.sub.Id))
	assert.Equal(t, wallet, getUserQuota(t, fixture.user.Id))
	assert.Equal(t, tokenRemaining, getTokenRemainQuota(t, fixture.token.Id))
	assert.Equal(t, tokenUsed, getTokenUsedQuota(t, fixture.token.Id))
}

func waitSubscriptionSessionRefund(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, WaitBillingRefunds(ctx))
}

func TestSubscriptionSessionSettlesOverflowAndLogsFundingSplit(t *testing.T) {
	fixture := newSubscriptionSessionFixture(t, "subscription_first", 100, false)
	assertSubscriptionSessionBalances(t, fixture, 60, 1000, 940, 60)
	require.NoError(t, fixture.session.Settle(160))
	assertSubscriptionSessionBalances(t, fixture, 100, 940, 840, 160)
	assert.False(t, fixture.session.NeedsRefund())

	other := make(map[string]interface{})
	appendBillingInfo(fixture.info, other)
	assert.Equal(t, BillingSourceSubscription, other["billing_source"])
	assert.Equal(t, "subscription_first", other["billing_preference"])
	assert.Equal(t, fixture.sub.Id, other["subscription_id"])
	assert.EqualValues(t, 60, other["subscription_pre_consumed"])
	assert.EqualValues(t, 40, other["subscription_post_delta"])
	assert.EqualValues(t, 100, other["subscription_consumed"])
	assert.EqualValues(t, 100, other["subscription_total"])
	assert.EqualValues(t, 100, other["subscription_used"])
	assert.EqualValues(t, 0, other["subscription_remain"])
	assert.EqualValues(t, 60, other["wallet_quota_deducted"])

	require.NoError(t, fixture.session.Settle(160))
	require.ErrorIs(t, fixture.session.Settle(161), model.ErrSubscriptionBillingConflict)
	fixture.session.Refund(fixture.ctx)
	waitSubscriptionSessionRefund(t)
	assertSubscriptionSessionBalances(t, fixture, 100, 940, 840, 160)
	repeated := make(map[string]interface{})
	appendBillingInfo(fixture.info, repeated)
	assert.Equal(t, other, repeated, "idempotent re-entry cannot alter the funding split reported to the user")
}

func TestSubscriptionSessionEnforcesOnlyAndForcedPreConsumePolicies(t *testing.T) {
	for _, tc := range []struct {
		name       string
		preference string
		force      bool
	}{
		{name: "subscription only", preference: "subscription_only"},
		{name: "task forces preconsume", preference: "subscription_first", force: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newSubscriptionSessionFixture(t, tc.preference, 100, tc.force)
			require.Error(t, fixture.session.Settle(160))
			assertSubscriptionSessionBalances(t, fixture, 60, 1000, 940, 60)
			assert.Zero(t, fixture.info.SubscriptionWalletQuota)
			assert.False(t, fixture.info.SubscriptionSettlementApplied)
			assert.True(t, fixture.session.NeedsRefund(), "a proven failed settlement still owns the original reservation")
			fixture.session.Refund(fixture.ctx)
			waitSubscriptionSessionRefund(t)
			fixture.session.Refund(fixture.ctx)
			waitSubscriptionSessionRefund(t)
			assertSubscriptionSessionBalances(t, fixture, 0, 1000, 1000, 0)
		})
	}
}

func TestSubscriptionSessionZeroSettlementReturnsEveryReservation(t *testing.T) {
	for _, reserveTarget := range []int{60, 120} {
		name := "initial reservation"
		if reserveTarget == 120 {
			name = "additional reservation"
		}
		t.Run(name, func(t *testing.T) {
			fixture := newSubscriptionSessionFixture(t, "subscription_only", 200, false)
			if reserveTarget > 60 {
				require.NoError(t, fixture.session.Reserve(reserveTarget))
			}
			assert.Equal(t, reserveTarget, fixture.session.GetPreConsumedQuota())
			assertSubscriptionSessionBalances(t, fixture, int64(reserveTarget), 1000, 1000-reserveTarget, reserveTarget)
			require.NoError(t, fixture.session.Settle(0))
			require.NoError(t, fixture.session.Settle(0))
			fixture.session.Refund(fixture.ctx)
			waitSubscriptionSessionRefund(t)
			assertSubscriptionSessionBalances(t, fixture, 0, 1000, 1000, 0)

			other := make(map[string]interface{})
			appendBillingInfo(fixture.info, other)
			assert.EqualValues(t, reserveTarget, other["subscription_pre_consumed"])
			assert.EqualValues(t, -reserveTarget, other["subscription_post_delta"])
			assert.EqualValues(t, 0, other["subscription_consumed"])
			assert.EqualValues(t, 0, other["subscription_used"])
			assert.EqualValues(t, 200, other["subscription_remain"])
			assert.EqualValues(t, 0, other["wallet_quota_deducted"])
		})
	}
}

func TestSubscriptionSessionRefundsAdditionalReservationOnce(t *testing.T) {
	fixture := newSubscriptionSessionFixture(t, "subscription_only", 200, false)
	require.NoError(t, fixture.session.Reserve(120))
	fixture.session.Refund(fixture.ctx)
	waitSubscriptionSessionRefund(t)
	fixture.session.Refund(fixture.ctx)
	waitSubscriptionSessionRefund(t)
	assertSubscriptionSessionBalances(t, fixture, 0, 1000, 1000, 0)
}

func TestSubscriptionSessionTaskSettlementKeepsSingleFundingSource(t *testing.T) {
	fixture := newSubscriptionSessionFixture(t, "subscription_first", 100, true)
	task := makeTask(fixture.user.Id, 0, 60, fixture.token.Id, BillingSourceSubscription, fixture.sub.Id)
	task.TokenCharged = common.GetPointer(true)
	require.NoError(t, model.DB.Create(task).Error)

	RecalculateTaskQuota(context.Background(), task, 160, "subscription task exceeds remaining quota")
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, model.TaskBillingStatusManualReview, persisted.BillingStatus)
	assert.Equal(t, 60, persisted.Quota)
	assert.Equal(t, BillingSourceSubscription, persisted.PrivateData.BillingSource)
	assert.Equal(t, fixture.sub.Id, persisted.PrivateData.SubscriptionId)
	assertSubscriptionSessionBalances(t, fixture, 60, 1000, 940, 60)
	var stages int64
	require.NoError(t, model.DB.Model(&model.TaskBillingLedger{}).Where("task_record_id = ?", task.ID).Count(&stages).Error)
	assert.Zero(t, stages, "a task that cannot stay on its original funding source must not commit partial accounting")
}

func TestSubscriptionTaskRetryAfterReset(t *testing.T) {
	f := newSubscriptionSessionFixture(t, "subscription_first", 200, true)
	var before model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.Where("request_id = ?", f.info.RequestId).First(&before).Error)
	// A reset in the same second as the receipt cannot be distinguished by
	// CreatedAt alone. The new period already contains unrelated usage.
	require.NoError(t, model.DB.Model(&f.sub).Updates(map[string]any{
		"last_reset_time": before.CreatedAt, "amount_used": 80,
	}).Error)

	apiErr := PreConsumeBilling(f.ctx, 120, f.info)
	assert.ErrorIs(t, apiErr, model.ErrTaskSubscriptionPeriodChanged)
	assert.Equal(t, 60, f.session.GetPreConsumedQuota())
	assert.Equal(t, 60, f.info.FinalPreConsumedQuota)
	assertSubscriptionSessionBalances(t, f, 80, 1000, 940, 60)
	require.NotNil(t, apiErr)
	assert.True(t, types.IsSkipRetryError(apiErr))
	require.ErrorIs(t, f.session.Settle(120), model.ErrTaskSubscriptionPeriodChanged)
	require.ErrorIs(t, f.session.Settle(30), model.ErrTaskSubscriptionPeriodChanged)
	require.ErrorIs(t, model.RefundSubscriptionBilling(f.session.subscriptionBillingParams(0)), model.ErrTaskSubscriptionPeriodChanged)
	var after model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.First(&after, before.Id).Error)
	assert.Equal(t, before, after)
	assertSubscriptionSessionBalances(t, f, 80, 1000, 940, 60)

	// A submission matching the old reservation can close its receipt.
	require.NoError(t, f.session.Settle(60))
	assertSubscriptionSessionBalances(t, f, 80, 1000, 940, 60)
}

func TestSubscriptionTaskReceiptReplayAfterReset(t *testing.T) {
	for _, operation := range []string{"reserve", "settle", "refund"} {
		t.Run(operation, func(t *testing.T) {
			f := newSubscriptionSessionFixture(t, "subscription_only", 200, true)
			params := f.session.subscriptionBillingParams(120)
			var replay func() error
			used := 120
			switch operation {
			case "reserve":
				require.Nil(t, PreConsumeBilling(f.ctx, 120, f.info))
				replay = func() error { _, err := model.ReserveSubscriptionBilling(params); return err }
			case "settle":
				require.NoError(t, f.session.Settle(120))
				replay = func() error { _, err := model.SettleSubscriptionBilling(params); return err }
			case "refund":
				used = 0
				params.ActualQuota = 0
				require.NoError(t, model.RefundSubscriptionBilling(params))
				replay = func() error { return model.RefundSubscriptionBilling(params) }
			}
			require.NoError(t, model.DB.Model(&f.sub).Updates(map[string]any{
				"last_reset_time": model.GetDBTimestamp() + 1, "amount_used": 80,
			}).Error)
			require.NoError(t, replay())
			assertSubscriptionSessionBalances(t, f, 80, 1000, 1000-used, used)
		})
	}
}

func TestSubscriptionSessionReserveInsufficientQuotaPreservesHTTPContract(t *testing.T) {
	for _, tc := range []struct {
		name           string
		total          int64
		tokenRemaining int
		tokenUsed      int
		insufficient   error
		code           types.ErrorCode
	}{
		{name: "subscription limit", total: 100, tokenRemaining: 940, tokenUsed: 60,
			insufficient: model.ErrSubscriptionQuotaInsufficient, code: types.ErrorCodeInsufficientUserQuota},
		{name: "token limit", total: 200, tokenRemaining: 40, tokenUsed: 960,
			insufficient: model.ErrSubscriptionTokenQuotaInsufficient, code: types.ErrorCodePreConsumeTokenQuotaFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newSubscriptionSessionFixture(t, "subscription_first", tc.total, false)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", fixture.token.Id).
				Updates(map[string]interface{}{"remain_quota": tc.tokenRemaining, "used_quota": tc.tokenUsed}).Error)

			err := fixture.session.Reserve(120)
			require.ErrorIs(t, err, tc.insufficient)
			var apiErr *types.NewAPIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusForbidden, apiErr.StatusCode)
			assert.Equal(t, tc.code, apiErr.GetErrorCode())
			assert.True(t, types.IsSkipRetryError(apiErr))

			// A more expensive selected group asks the real routing boundary to
			// reserve 120; its outer error wrapper must preserve the original 403.
			fixture.info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
				BillingMode: "tiered_expr", GroupRatio: 1,
				EstimatedQuotaBeforeGroup: 60, EstimatedQuotaAfterGroup: 60,
			}
			fixture.info.PriceData.GroupRatioInfo.GroupRatio = 2
			routingErr := PrepareTieredBillingForSelectedGroup(fixture.ctx, fixture.info)
			require.NotNil(t, routingErr)
			assert.ErrorIs(t, routingErr, tc.insufficient)
			assert.Equal(t, http.StatusForbidden, routingErr.StatusCode)
			assert.Equal(t, tc.code, routingErr.GetErrorCode())
			assert.Equal(t, 60, fixture.session.GetPreConsumedQuota())
			assert.Equal(t, 60, fixture.info.FinalPreConsumedQuota)
			assertSubscriptionSessionBalances(t, fixture, 60, 1000, tc.tokenRemaining, tc.tokenUsed)
		})
	}
}

func TestSubscriptionSessionReserveDatabaseErrorsRemainServerErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "database failure", err: errors.New("database rejected reservation update")},
		{name: "outcome uncertain", err: errors.Join(model.ErrSubscriptionBillingUncertain, errors.New("transaction result unavailable"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newSubscriptionSessionFixture(t, "subscription_first", 200, false)
			callbackName := "test:subscription_reserve_error_contract:" + common.GetUUID()
			attempts := 0
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
				if tx.Statement != nil && tx.Statement.Table == "user_subscriptions" {
					attempts++
					tx.AddError(tc.err)
				}
			}))
			t.Cleanup(func() { model.DB.Callback().Update().Remove(callbackName) })

			err := fixture.session.Reserve(120)
			require.ErrorIs(t, err, tc.err)
			var apiErr *types.NewAPIError
			assert.False(t, errors.As(err, &apiErr), "persistence errors must not be classified as insufficient balance")
			fixture.info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{
				BillingMode: "tiered_expr", GroupRatio: 1,
				EstimatedQuotaBeforeGroup: 60, EstimatedQuotaAfterGroup: 60,
			}
			fixture.info.PriceData.GroupRatioInfo.GroupRatio = 2
			routingErr := PrepareTieredBillingForSelectedGroup(fixture.ctx, fixture.info)
			require.NotNil(t, routingErr)
			assert.ErrorIs(t, routingErr, tc.err)
			assert.Equal(t, http.StatusInternalServerError, routingErr.StatusCode)
			assert.Equal(t, types.ErrorCodeUpdateDataError, routingErr.GetErrorCode())
			if errors.Is(tc.err, model.ErrSubscriptionBillingUncertain) {
				assert.Equal(t, 1, attempts, "an uncertain reservation must not be replayed")
			}
			assert.Equal(t, 60, fixture.session.GetPreConsumedQuota())
			assert.Equal(t, 60, fixture.info.FinalPreConsumedQuota)
			assertSubscriptionSessionBalances(t, fixture, 60, 1000, 940, 60)
		})
	}
}

func TestSubscriptionReservationFailureCannotSwitchToWallet(t *testing.T) {
	for _, tc := range []struct {
		name         string
		tokenCharged int
	}{
		{"subscription lock failed", 0},
		{"token rollback not confirmed", 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSubscriptionSessionFixture(t, "subscription_first", 60, false)
			if tc.tokenCharged == 0 {
				const callback = "test:subscription-lock-failure"
				require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*[]model.UserSubscription); ok {
						tx.AddError(errors.New("subscription lookup failed"))
					}
				}))
				t.Cleanup(func() { model.DB.Callback().Query().Remove(callback) })
			} else {
				require.NoError(t, model.DB.Exec(`CREATE TRIGGER reject_token_rollback BEFORE UPDATE ON tokens
					WHEN NEW.remain_quota > OLD.remain_quota BEGIN SELECT RAISE(ABORT, 'rollback failed'); END;`).Error)
				t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER reject_token_rollback").Error) })
			}
			info := &relaycommon.RelayInfo{
				RequestId: common.GetUUID(), UserId: f.user.Id, UserSetting: f.info.UserSetting,
				TokenId: f.token.Id, TokenKey: f.token.Key, OriginModelName: "test-model",
			}
			session, apiErr := NewBillingSession(f.ctx, info, 15)
			assert.Nil(t, session)
			require.NotNil(t, apiErr)
			assert.Equal(t, types.ErrorCodeUpdateDataError, apiErr.GetErrorCode())
			assert.True(t, types.IsSkipRetryError(apiErr))
			// An unconfirmed refund requires reconciliation. A second reservation
			// against the wallet would charge this same token a second time.
			assertSubscriptionSessionBalances(t, f, 60, 1000, 940-tc.tokenCharged, 60+tc.tokenCharged)
		})
	}
}

func TestCanceledSubscriptionEligibilityDoesNotStartBilling(t *testing.T) {
	ctx := taskBillingTestContext()
	requestCtx, cancel := context.WithCancel(ctx.Request.Context())
	ctx.Request = ctx.Request.WithContext(requestCtx)
	cancel()
	info := &relaycommon.RelayInfo{UserId: 1, UserSetting: dto.UserSetting{BillingPreference: "subscription_first"}}
	session, err := NewBillingSession(ctx, info, 60)
	require.Nil(t, session)
	require.NotNil(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestSubscriptionFirstPreConsumeFallsBackForInsufficientRemainder(t *testing.T) {
	f := newSubscriptionSessionFixture(t, "subscription_first", 100, true)
	require.NoError(t, f.session.Settle(60))
	f.info.RequestId = common.GetUUID()
	session, err := NewBillingSession(f.ctx, f.info, 60)
	require.Nil(t, err)
	require.NotNil(t, session)
	require.NoError(t, session.Settle(60))
	assert.Equal(t, BillingSourceWallet, f.info.BillingSource)
	assertSubscriptionSessionBalances(t, f, 60, 940, 880, 120)
}

func TestFixedPriceAudioAndRealtimeSettleOnce(t *testing.T) {
	prev := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = prev })
	for _, mode := range []string{"speech", "realtime"} {
		t.Run(mode, func(t *testing.T) {
			f := newSubscriptionSessionFixture(t, "subscription_first", 1000, true)
			f.info.StartTime = time.Now()
			f.info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 42}
			seedChannel(t, 42)
			f.info.PriceData.UsePrice = true
			f.info.PriceData.ModelPrice = 0.0004
			f.info.PriceData.GroupRatioInfo.GroupRatio = 1.5
			if mode == "speech" {
				PostAudioConsumeQuota(f.ctx, f.info, &dto.Usage{TotalTokens: 4, CompletionTokens: 4, CompletionTokenDetails: dto.OutputTokenDetails{AudioTokens: 4}}, "")
			} else {
				PostWssConsumeQuota(f.ctx, f.info, f.info.OriginModelName, &dto.RealtimeUsage{TotalTokens: 4, OutputTokens: 4, OutputTokenDetails: dto.OutputTokenDetails{AudioTokens: 4}}, "")
			}
			assertSubscriptionSessionBalances(t, f, 300, 1000, 700, 300)
		})
	}
}
