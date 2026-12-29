package controller

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPancakeCheckoutErrorCannotOverwritePaidOrder(t *testing.T) {
	db, user := setupStripeWebhookRetry(t)
	store, merchant := setting.WaffoPancakeStoreID, setting.WaffoPancakeMerchantID
	privateKey, product := setting.WaffoPancakePrivateKey, setting.WaffoPancakeProductID
	unit, minimum := setting.WaffoPancakeUnitPrice, setting.WaffoPancakeMinTopUp
	t.Cleanup(func() {
		setting.WaffoPancakeStoreID, setting.WaffoPancakeMerchantID = store, merchant
		setting.WaffoPancakePrivateKey, setting.WaffoPancakeProductID = privateKey, product
		setting.WaffoPancakeUnitPrice, setting.WaffoPancakeMinTopUp = unit, minimum
	})
	// A malformed private key makes session creation fail locally.
	setting.WaffoPancakeMerchantID, setting.WaffoPancakePrivateKey = "merchant", "invalid"
	setting.WaffoPancakeStoreID, setting.WaffoPancakeProductID = "STO_ours", "PRO_ours"
	setting.WaffoPancakeUnitPrice, setting.WaffoPancakeMinTopUp = 1, 1
	require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}))
	plan := model.SubscriptionPlan{Id: 6633, Title: "Plan", PriceAmount: 3, Currency: "USD", Enabled: true,
		WaffoPancakeProductId: "PRO_ours", DurationUnit: model.SubscriptionDurationDay, DurationValue: 1, TotalAmount: 100}
	require.NoError(t, db.Create(&plan).Error)
	model.InvalidateSubscriptionPlanCache(plan.Id)
	t.Cleanup(func() { model.InvalidateSubscriptionPlanCache(plan.Id) })
	// Simulate a provider notification arriving before the checkout request
	// returns an error. The in-memory order still contains its pending state.
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:paid_first", func(tx *gorm.DB) {
		switch tx.Statement.Dest.(type) {
		case *model.TopUp, *model.SubscriptionOrder:
			u := tx.Session(&gorm.Session{NewDB: true}).Model(tx.Statement.Dest).Updates(map[string]any{
				"status": common.TopUpStatusSuccess, "complete_time": 1234,
			})
			tx.AddError(u.Error)
		}
	}))
	for _, test := range []struct {
		handler     gin.HandlerFunc
		body, table string
	}{
		{RequestWaffoPancakePay, `{"amount":3}`, "top_ups"},
		{SubscriptionRequestWaffoPancakePay, fmt.Sprintf(`{"plan_id":%d}`, plan.Id), "subscription_orders"},
	} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Set("id", user.Id)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.body))
		test.handler(ctx)
		require.Contains(t, rec.Body.String(), "拉起支付失败")
		var stored struct {
			Status       string
			CompleteTime int64
		}
		require.NoError(t, db.Table(test.table).Take(&stored).Error)
		assert.Equal(t, common.TopUpStatusSuccess, stored.Status, test.table)
		assert.EqualValues(t, 1234, stored.CompleteTime)
	}
}

func TestCreemPaidTopUpTransientLookupFailureCanRetry(t *testing.T) {
	db, user := setupStripeWebhookRetry(t)
	apiKey, products, secret := setting.CreemApiKey, setting.CreemProducts, setting.CreemWebhookSecret
	t.Cleanup(func() {
		setting.CreemApiKey, setting.CreemProducts, setting.CreemWebhookSecret = apiKey, products, secret
	})
	setting.CreemApiKey, setting.CreemProducts, setting.CreemWebhookSecret = "test", "[{}]", "secret"
	order := model.TopUp{TradeNo: "creem-retry", UserId: user.Id, PaymentProvider: model.PaymentProviderCreem, PaymentMethod: model.PaymentMethodCreem, Money: 2, Amount: 1200, Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(&order).Error)
	const payload = `{"eventType":"checkout.completed","object":{"request_id":"creem-retry","order":{"id":"creem-paid","status":"paid","type":"onetime","amount_paid":200,"currency":"USD"}}}`
	deliver := func() int {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/creem/webhook", strings.NewReader(payload))
		ctx.Request.Header.Set(CreemSignatureHeader, generateCreemSignature(payload, setting.CreemWebhookSecret))
		CreemWebhook(ctx)
		ctx.Writer.WriteHeaderNow()
		return rec.Code
	}
	const callback = "test:creem_lookup_failure"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "top_ups" {
			tx.AddError(errors.New("database temporarily unavailable"))
		}
	}))
	assert.Equal(t, http.StatusServiceUnavailable, deliver())
	require.NoError(t, db.Callback().Query().Remove(callback))
	require.NoError(t, db.First(&order, order.Id).Error)
	assert.Equal(t, common.TopUpStatusPending, order.Status)
	for range 2 {
		require.Equal(t, http.StatusOK, deliver())
	}
	require.NoError(t, db.First(&order, order.Id).Error)
	require.Equal(t, common.TopUpStatusSuccess, order.Status)
	var stored model.User
	require.NoError(t, db.First(&stored, user.Id).Error)
	assert.Equal(t, user.Quota+int(order.Amount), stored.Quota)
}

func TestAdminManualSiteEpaySettlementRequiresProcurementDebit(t *testing.T) {
	db, user := setupStripeWebhookRetry(t)
	require.NoError(t, db.AutoMigrate(&model.SiteWalletLog{}))
	site := model.Site{Name: "manual", Status: model.SiteStatusNormal, DiscountRate: 7000, WalletBalance: 6000}
	require.NoError(t, db.Create(&site).Error)
	require.NoError(t, db.Model(&user).Update("site_id", site.Id).Error)
	order := model.TopUp{SiteId: site.Id, TradeNo: "site-epay", UserId: user.Id, PaymentProvider: model.PaymentProviderEpay,
		PaymentMethod: "alipay", Money: 10, Amount: 2, Status: common.TopUpStatusPending}
	require.NoError(t, db.Create(&order).Error)
	complete := func() bool {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Set("id", 7331)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/topup/complete", strings.NewReader(`{"trade_no":"site-epay"}`))
		AdminCompleteTopUp(ctx)
		var result struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		return result.Success
	}
	check := func(status string, quota int, wallet int64, logCount int) {
		t.Helper()
		var owner model.User
		require.NoError(t, db.First(&owner, user.Id).Error)
		assert.Equal(t, quota, owner.Quota)
		var account model.Site
		require.NoError(t, db.First(&account, site.Id).Error)
		assert.Equal(t, wallet, account.WalletBalance)
		var stored model.TopUp
		require.NoError(t, db.First(&stored, order.Id).Error)
		assert.Equal(t, status, stored.Status)
		var logs []model.SiteWalletLog
		require.NoError(t, db.Where("site_id = ?", site.Id).Find(&logs).Error)
		require.Len(t, logs, logCount)
		if logCount == 1 {
			assert.EqualValues(t, -7000, logs[0].Amount)
			assert.Equal(t, order.TradeNo, logs[0].RelatedId)
			assert.Equal(t, model.WalletLogTypeTopupDeduct, logs[0].Type)
			assert.Equal(t, 7331, logs[0].OperatorUserId)
		}
	}
	require.False(t, complete(), "insufficient site wallet")
	check(common.TopUpStatusPending, user.Quota, 6000, 0)
	require.NoError(t, db.Model(&site).Update("wallet_balance", 10000).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("quota", common.MaxWalletQuota).Error)
	require.False(t, complete(), "overflow must roll back the procurement debit and log")
	check(common.TopUpStatusPending, common.MaxWalletQuota, 10000, 0)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("quota", user.Quota).Error)
	require.NoError(t, db.Model(&order).Update("payment_provider", "").Error)
	require.False(t, complete(), "missing provider cannot bypass the procurement debit")
	check(common.TopUpStatusPending, user.Quota, 10000, 0)
	require.NoError(t, db.Model(&order).Update("payment_provider", model.PaymentProviderEpay).Error)
	for range 2 {
		require.True(t, complete())
		check(common.TopUpStatusSuccess, user.Quota+int(2*common.QuotaPerUnit), 3000, 1)
	}
}

func TestTokenQuoteRejectsPaidRemainderThatCannotBeCredited(t *testing.T) {
	_, user := setupTopUpRequest(t)
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	for _, handler := range []gin.HandlerFunc{RequestAmount, RequestWaffoAmount, RequestWaffoPancakeAmount} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Set("id", user.Id)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"amount":750000}`))
		handler(ctx)
		assert.Contains(t, rec.Body.String(), "充值数量必须是")
	}
}
