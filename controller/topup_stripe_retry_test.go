package controller

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stripe/stripe-go/v81/webhook"
	"gorm.io/gorm"
)

func setupStripeWebhookRetry(t *testing.T) (*gorm.DB, model.User) {
	t.Helper()
	db, user := setupTopUpRequest(t)
	confirmPaymentComplianceForTest(t)
	previousLogDB := model.LOG_DB
	previousAPI, previousSecret, previousPrice := setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId
	t.Cleanup(func() {
		model.LOG_DB = previousLogDB
		setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = previousAPI, previousSecret, previousPrice
	})
	model.LOG_DB = db
	setting.StripeApiSecret, setting.StripeWebhookSecret, setting.StripePriceId = "sk_test_retry", "whsec_test_retry", "price_test_retry"
	require.NoError(t, db.AutoMigrate(&model.SubscriptionOrder{}, &model.Log{}, &model.AffiliateCommission{}))
	return db, user
}

func deliverStripeRetryEvent(t *testing.T, eventType string, object map[string]any) int {
	t.Helper()
	payload, err := common.Marshal(map[string]any{
		"id": "evt_retry_" + strings.ReplaceAll(eventType, ".", "_"), "object": "event", "type": eventType,
		"data": map[string]any{"object": object},
	})
	require.NoError(t, err)
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: setting.StripeWebhookSecret})
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/stripe/webhook", bytes.NewReader(payload))
	ctx.Request.Header.Set("Stripe-Signature", signed.Header)
	StripeWebhook(ctx)
	ctx.Writer.WriteHeaderNow()
	return recorder.Code
}

func TestStripeWebhookDelayedPaymentCreditsOnlyAfterSuccess(t *testing.T) {
	db, user := setupStripeWebhookRetry(t)
	order := model.TopUp{UserId: user.Id, TradeNo: stripeTradeNo("cs_fixture"), Amount: 1, Money: 1,
		PaymentProvider: model.PaymentProviderStripe, PaymentMethod: model.PaymentMethodStripe, Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(&order).Error)
	object := map[string]any{"id": "cs_fixture", "metadata": map[string]any{"lemonhub_order": "session_v1"}, "payment_intent": "pi_delayed",
		"customer": "cus_delayed", "status": "complete", "payment_status": "unpaid", "amount_total": 100, "currency": "usd"}
	for _, step := range []struct {
		eventType, paymentStatus, orderStatus string
		quotaChange                           int
	}{
		{"checkout.session.completed", "unpaid", common.TopUpStatusPending, 0},
		{"checkout.session.async_payment_succeeded", "paid", common.TopUpStatusSuccess, 500000},
		{"checkout.session.completed", "unpaid", common.TopUpStatusSuccess, 500000},
		{"checkout.session.async_payment_succeeded", "paid", common.TopUpStatusSuccess, 500000},
	} {
		object["payment_status"] = step.paymentStatus
		require.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, step.eventType, object))
		var persisted model.TopUp
		var settled model.User
		require.NoError(t, db.First(&persisted, order.Id).Error)
		require.NoError(t, db.First(&settled, user.Id).Error)
		assert.Equal(t, step.orderStatus, persisted.Status, "event %s", step.eventType)
		assert.Equal(t, user.Quota+step.quotaChange, settled.Quota, "event %s", step.eventType)
	}
}

func TestStripeWebhookSettlesExistingTopUpAfterCheckoutDisabled(t *testing.T) {
	for _, disabled := range []string{"price", "api_key", "compliance", "terms_version"} {
		for _, eventType := range []string{"checkout.session.completed", "checkout.session.async_payment_succeeded"} {
			t.Run(disabled+"/"+eventType, func(t *testing.T) {
				db, user := setupStripeWebhookRetry(t)
				order := model.TopUp{UserId: user.Id, TradeNo: stripeTradeNo("cs_fixture"), Amount: 1, Money: 1,
					PaymentProvider: model.PaymentProviderStripe, PaymentMethod: model.PaymentMethodStripe, Status: common.TopUpStatusPending}
				require.NoError(t, db.Create(&order).Error)
				switch disabled {
				case "price":
					setting.StripePriceId = ""
				case "api_key":
					setting.StripeApiSecret = ""
				case "compliance":
					operation_setting.GetPaymentSetting().ComplianceConfirmed = false
				case "terms_version":
					operation_setting.GetPaymentSetting().ComplianceTermsVersion = "old-terms"
				}
				require.False(t, isStripeTopUpEnabled())
				object := map[string]any{"id": "cs_fixture", "metadata": map[string]any{"lemonhub_order": "session_v1"}, "payment_intent": "pi_existing",
					"customer": "cus_existing", "status": "complete", "payment_status": "paid", "amount_total": 100, "currency": "usd"}
				assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, eventType, object))
				assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, eventType, object))
				var persisted model.TopUp
				var settled model.User
				require.NoError(t, db.First(&persisted, order.Id).Error)
				require.NoError(t, db.First(&settled, user.Id).Error)
				assert.Equal(t, common.TopUpStatusSuccess, persisted.Status)
				assert.Equal(t, "pi_existing", persisted.PaymentIntent)
				assert.Equal(t, user.Quota+500000, settled.Quota, "a repeated event must credit only once")
			})
		}
	}
}

func TestStripeWebhookSettlesSubscriptionWithoutWalletPrice(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			db, user := setupStripeWebhookRetry(t)
			require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}))
			plan := model.SubscriptionPlan{Title: "Stripe subscription", PriceAmount: 10, Currency: "USD",
				DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1, Enabled: true,
				TotalAmount: 12345, QuotaResetPeriod: model.SubscriptionResetNever, StripePriceId: "price_plan"}
			require.NoError(t, db.Create(&plan).Error)
			t.Cleanup(func() { model.InvalidateSubscriptionPlanCache(plan.Id) })
			tradeNo := stripeTradeNo("cs_fixture")
			if legacy {
				tradeNo = "sub_ref_" + strings.Repeat("a", 40)
			}
			order := model.SubscriptionOrder{UserId: user.Id, PlanId: plan.Id, TradeNo: tradeNo, Money: 10,
				PaymentProvider: model.PaymentProviderStripe, PaymentMethod: model.PaymentMethodStripe, Status: common.TopUpStatusPending}
			require.NoError(t, order.InsertWithPlanSnapshot(&plan))
			setting.StripePriceId = ""
			object := map[string]any{"id": "cs_fixture", "metadata": map[string]any{"lemonhub_order": "session_v1"}, "customer": "cus_subscription",
				"status": "complete", "payment_status": "paid", "amount_total": 1000, "currency": "usd"}
			if legacy {
				delete(object, "metadata")
				object["client_reference_id"] = tradeNo
			}
			assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, "checkout.session.completed", object))
			assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, "checkout.session.completed", object))
			var persisted model.SubscriptionOrder
			var subscriptions []model.UserSubscription
			var settled model.User
			require.NoError(t, db.First(&persisted, order.Id).Error)
			require.NoError(t, db.Where("user_id = ?", user.Id).Find(&subscriptions).Error)
			require.NoError(t, db.First(&settled, user.Id).Error)
			assert.Equal(t, common.TopUpStatusSuccess, persisted.Status)
			require.Len(t, subscriptions, 1, "replaying a paid subscription must not grant another subscription")
			assert.Equal(t, plan.TotalAmount, subscriptions[0].AmountTotal)
			assert.Equal(t, user.Quota, settled.Quota, "subscription fulfillment must not credit the wallet")
		})
	}
}

func TestStripeWebhookRejectsMissingSigningSecret(t *testing.T) {
	for _, secret := range []string{"", "   "} {
		t.Run("secret="+secret, func(t *testing.T) {
			setupStripeWebhookRetry(t)
			setting.StripeWebhookSecret = secret
			assert.Equal(t, http.StatusForbidden, deliverStripeRetryEvent(t, "checkout.session.completed", map[string]any{}))
		})
	}
}

func TestStripeWebhookRetriesFailedPersistenceWithoutDuplicateAccounting(t *testing.T) {
	for _, test := range []struct {
		eventType   string
		initial     string
		terminal    string
		quotaChange int
	}{
		{"checkout.session.completed", common.TopUpStatusPending, common.TopUpStatusSuccess, 500000},
		{"checkout.session.async_payment_succeeded", common.TopUpStatusPending, common.TopUpStatusSuccess, 500000},
		{"checkout.session.expired", common.TopUpStatusPending, common.TopUpStatusExpired, 0},
		{"checkout.session.async_payment_failed", common.TopUpStatusPending, common.TopUpStatusFailed, 0},
		{"charge.refunded", common.TopUpStatusSuccess, common.TopUpStatusRefunded, -500000},
		{"charge.dispute.created", common.TopUpStatusSuccess, common.TopUpStatusDisputed, -500000},
	} {
		t.Run(test.eventType, func(t *testing.T) {
			db, user := setupStripeWebhookRetry(t)
			order := model.TopUp{UserId: user.Id, TradeNo: stripeTradeNo("cs_fixture"), PaymentIntent: "pi_retry", Amount: 1, Money: 1,
				PaymentProvider: model.PaymentProviderStripe, PaymentMethod: model.PaymentMethodStripe, Status: test.initial}
			require.NoError(t, db.Create(&order).Error)
			object := map[string]any{"id": "cs_fixture", "metadata": map[string]any{"lemonhub_order": "session_v1"}, "payment_intent": order.PaymentIntent,
				"customer": "cus_retry", "status": "complete", "payment_status": "paid", "currency": "usd",
				"amount_total": 100, "amount": 100, "amount_refunded": 100}
			if test.eventType == "checkout.session.expired" {
				object["status"] = "expired"
			}
			const callback = "test:stripe_persistence_failure"
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == "top_ups" {
					tx.AddError(errors.New("database temporarily unavailable"))
				}
			}))
			t.Cleanup(func() { _ = db.Callback().Update().Remove(callback) })
			assert.Equal(t, http.StatusServiceUnavailable, deliverStripeRetryEvent(t, test.eventType, object))
			var failedOrder model.TopUp
			var unchanged model.User
			require.NoError(t, db.First(&failedOrder, order.Id).Error)
			require.NoError(t, db.First(&unchanged, user.Id).Error)
			assert.Equal(t, test.initial, failedOrder.Status)
			assert.Equal(t, user.Quota, unchanged.Quota)

			require.NoError(t, db.Callback().Update().Remove(callback))
			assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, test.eventType, object))
			assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, test.eventType, object), "an acknowledged replay must never charge or credit twice")
			var persisted model.TopUp
			var settled model.User
			require.NoError(t, db.First(&persisted, order.Id).Error)
			require.NoError(t, db.First(&settled, user.Id).Error)
			assert.Equal(t, test.terminal, persisted.Status)
			assert.Equal(t, user.Quota+test.quotaChange, settled.Quota)
		})
	}
}

func TestStripeWebhookDoesNotAcknowledgeOrderLookupFailures(t *testing.T) {
	for _, eventType := range []string{"checkout.session.completed", "checkout.session.expired", "checkout.session.async_payment_failed", "charge.refunded"} {
		t.Run(eventType, func(t *testing.T) {
			db, _ := setupStripeWebhookRetry(t)
			const callback = "test:stripe_lookup_failure"
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				tx.AddError(errors.New("database unavailable during order lookup"))
			}))
			t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
			status := "complete"
			if eventType == "checkout.session.expired" {
				status = "expired"
			}
			assert.Equal(t, http.StatusServiceUnavailable, deliverStripeRetryEvent(t, eventType, map[string]any{
				"id": "cs_pending", "metadata": map[string]any{"lemonhub_order": "session_v1"}, "payment_intent": "pi_pending", "status": status,
				"payment_status": "paid", "amount": 100, "amount_refunded": 100,
			}))
		})
	}
}

func TestStripeFailedEventCannotOverwriteConcurrentPaidOrder(t *testing.T) {
	db, user := setupStripeWebhookRetry(t)
	order := model.TopUp{UserId: user.Id, TradeNo: stripeTradeNo("cs_fixture"), Amount: 1, Money: 1,
		PaymentProvider: model.PaymentProviderStripe, PaymentMethod: model.PaymentMethodStripe, Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(&order).Error)
	const callback = "test:concurrent_paid_order"
	completed := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "top_ups" || completed || tx.Error != nil {
			return
		}
		completed = true
		// Another application's paid callback commits after the failed-event
		// handler's initial read, before it attempts to mark that order failed.
		require.NoError(t, db.Model(&model.TopUp{}).Where("id = ?", order.Id).Updates(map[string]any{
			"status": common.TopUpStatusSuccess, "payment_intent": "pi_concurrent", "complete_time": int64(12345),
		}).Error)
		require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("quota", user.Quota+500000).Error)
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
	assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, "checkout.session.async_payment_failed", map[string]any{
		"id": "cs_fixture", "metadata": map[string]any{"lemonhub_order": "session_v1"},
	}))
	var persisted model.TopUp
	var settled model.User
	require.NoError(t, db.First(&persisted, order.Id).Error)
	require.NoError(t, db.First(&settled, user.Id).Error)
	assert.True(t, completed)
	assert.Equal(t, common.TopUpStatusSuccess, persisted.Status)
	assert.Equal(t, "pi_concurrent", persisted.PaymentIntent)
	assert.Equal(t, int64(12345), persisted.CompleteTime)
	assert.Equal(t, user.Quota+500000, settled.Quota)
}

func TestWaffoPancakeOrderLookupKeepsDatabaseFailuresRetryable(t *testing.T) {
	for _, subscription := range []bool{false, true} {
		name := "topup"
		resolve := service.ResolveWaffoPancakeTradeNo
		if subscription {
			name, resolve = "subscription", service.ResolveWaffoPancakeSubscriptionTradeNo
		}
		t.Run(name, func(t *testing.T) {
			db, user := setupStripeWebhookRetry(t)
			const tradeNo = "pancake-lookup"
			if subscription {
				require.NoError(t, db.Create(&model.SubscriptionOrder{TradeNo: tradeNo, UserId: user.Id, Money: 3, PaymentProvider: model.PaymentProviderWaffoPancake}).Error)
			} else {
				require.NoError(t, db.Create(&model.TopUp{TradeNo: tradeNo, UserId: user.Id, Money: 3, PaymentProvider: model.PaymentProviderWaffoPancake}).Error)
			}
			event := &service.WaffoPancakeWebhookEvent{Data: service.WaffoPancakeWebhookData{
				OrderMerchantExternalID: tradeNo, Amount: "3.00", Currency: "USD", MerchantProvidedBuyerIdentity: service.WaffoPancakeBuyerIdentityFromUserID(user.Id),
			}}
			const callback = "test:pancake_lookup_outage"
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				tx.AddError(errors.New("database temporarily unavailable"))
			}))
			t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
			_, err := resolve(event)
			require.ErrorIs(t, err, service.ErrWaffoPancakeOrderLookup)
			require.NoError(t, db.Callback().Query().Remove(callback))
			resolved, err := resolve(event)
			require.NoError(t, err)
			assert.Equal(t, tradeNo, resolved)
			event.Data.MerchantProvidedBuyerIdentity = "wrong-buyer"
			_, err = resolve(event)
			require.Error(t, err)
			assert.NotErrorIs(t, err, service.ErrWaffoPancakeOrderLookup, "a proven identity mismatch stays a permanent rejection")
		})
	}
}

func TestStripeCheckoutBindsNewOrdersAndPreservesLegacyPayments(t *testing.T) {
	db, user := setupStripeWebhookRetry(t)
	legacy := "ref_" + strings.Repeat("a", 40)
	for _, ref := range []string{legacy, stripeTradeNo("cs_current")} {
		order := model.TopUp{UserId: user.Id, TradeNo: ref, Amount: 1, Money: 1, PaymentProvider: model.PaymentProviderStripe, PaymentMethod: model.PaymentMethodStripe, Status: common.TopUpStatusPending}
		require.NoError(t, db.Create(&order).Error)
	}
	for _, ref := range []string{legacy, stripeTradeNo("cs_current")} {
		event := map[string]any{"id": "cs_elsewhere", "client_reference_id": ref, "payment_link": "plink_external", "status": "complete", "payment_status": "paid", "payment_intent": "pi_elsewhere", "amount_total": 100}
		assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, "checkout.session.completed", event))
		event["metadata"] = map[string]any{"lemonhub_order": "session_v1"}
		event["id"] = "cs_current"
		assert.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, "checkout.session.completed", event))
	}
	event := map[string]any{
		"id": "cs_current", "metadata": map[string]any{"lemonhub_order": "session_v1"},
		"client_reference_id": legacy, "status": "complete", "payment_status": "paid",
		"payment_intent": "pi_current", "amount_total": 100,
	}
	require.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, "checkout.session.completed", event))
	current, err := model.FindTopUpByTradeNo(stripeTradeNo("cs_current"))
	require.NoError(t, err)
	require.NotNil(t, current)
	assert.Equal(t, "pi_current", current.PaymentIntent)
	previous, err := model.FindTopUpByTradeNo(legacy)
	require.NoError(t, err)
	require.NotNil(t, previous)
	assert.Equal(t, common.TopUpStatusPending, previous.Status)
	delete(event, "metadata")
	event["client_reference_id"], event["id"], event["payment_intent"] = legacy, "cs_previous", "pi_previous"
	for range 2 {
		require.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, "checkout.session.completed", event))
	}
	require.NoError(t, db.First(previous, previous.Id).Error)
	assert.Equal(t, "pi_previous", previous.PaymentIntent)
	var after model.User
	require.NoError(t, db.First(&after, user.Id).Error)
	assert.Equal(t, user.Quota+1000000, after.Quota)
}

func TestStripeDelayedFailureReleasesPendingSubscription(t *testing.T) {
	db, user := setupStripeWebhookRetry(t)
	order := model.SubscriptionOrder{UserId: user.Id, TradeNo: stripeTradeNo("cs_declined"), PaymentProvider: model.PaymentProviderStripe, Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(&order).Error)
	event := map[string]any{"id": "cs_declined", "metadata": map[string]any{"lemonhub_order": "session_v1"}, "payment_status": "unpaid"}
	for range 2 {
		require.Equal(t, http.StatusOK, deliverStripeRetryEvent(t, "checkout.session.async_payment_failed", event))
	}
	require.NoError(t, db.First(&order, order.Id).Error)
	assert.Equal(t, common.TopUpStatusExpired, order.Status)
}
