package service

import (
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// NormalizeViolationFeeError re-wraps violation errors into new NewAPIError
// objects (in the retry loop AND again in the refund defer). The channel
// user-message-override tag must survive both re-wraps, or the raw upstream
// violation text reaches the user despite override being enabled.
func TestNormalizeViolationFeeErrorPreservesUserMessageOverride(t *testing.T) {
	t.Parallel()

	err := types.WithOpenAIError(types.OpenAIError{
		Message: "Failed check: SAFETY_CHECK_TYPE csam detected in prompt",
		Type:    "invalid_request_error",
	}, http.StatusBadRequest)
	err.SetUserMessageOverride("渠道固定文案")

	// First normalize: CSAM marker path re-wraps into a new error object.
	wrapped := NormalizeViolationFeeError(err)
	require.NotSame(t, err, wrapped)
	require.Equal(t, types.ErrorCodeViolationFeeGrokCSAM, wrapped.GetErrorCode())
	overrideText, ok := wrapped.UserMessageOverride()
	require.True(t, ok, "override tag must survive CSAM re-wrap")
	assert.Equal(t, "渠道固定文案", overrideText)

	// Second normalize (refund defer path): violation-fee code branch re-wraps again.
	wrapped2 := NormalizeViolationFeeError(wrapped)
	overrideText2, ok := wrapped2.UserMessageOverride()
	require.True(t, ok, "override tag must survive violation-code re-wrap")
	assert.Equal(t, "渠道固定文案", overrideText2)
}

func enableViolationFee(t *testing.T, quota int) *types.NewAPIError {
	t.Helper()
	settings := model_setting.GetGrokSettings()
	before := *settings
	t.Cleanup(func() { *settings = before })
	settings.ViolationDeductionEnabled = true
	settings.ViolationDeductionAmount = float64(quota) / common.QuotaPerUnit
	return types.WithOpenAIError(types.OpenAIError{Code: string(types.ErrorCodeViolationFeeGrokCSAM)}, http.StatusBadRequest)
}

func TestViolationFeeSettlesOriginalSubscriptionOnce(t *testing.T) {
	for _, status := range []string{"active", "expired", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			f := newSubscriptionSessionFixture(t, "subscription_first", 60, false)
			seedChannel(t, 3)
			f.info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 3}
			f.info.PriceData.GroupRatioInfo.GroupRatio = 1
			f.info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
			f.info.StartTime = time.Now()
			if status != "active" {
				require.NoError(t, model.DB.Model(&f.sub).Updates(map[string]any{
					"status": status, "end_time": model.GetDBTimestamp() - 1,
				}).Error)
			}
			apiErr := enableViolationFee(t, 15)
			require.True(t, ChargeViolationFeeIfNeeded(f.ctx, f.info, apiErr))
			assert.False(t, ChargeViolationFeeIfNeeded(f.ctx, f.info, apiErr))
			f.session.Refund(f.ctx)
			waitSubscriptionSessionRefund(t)
			assertSubscriptionSessionBalances(t, f, 15, 1000, 985, 15)
			var receipt model.SubscriptionPreConsumeRecord
			require.NoError(t, model.DB.Where("request_id = ?", f.info.RequestId).First(&receipt).Error)
			assert.Equal(t, "settled", receipt.Status)
			assert.EqualValues(t, 15, receipt.SettledQuota)
			assert.EqualValues(t, -45, receipt.SubscriptionDelta)
			assert.Zero(t, receipt.WalletDelta)
			assert.EqualValues(t, 15, getChannelUsedQuota(t, 3))
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", f.user.Id, model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, 15, logs[0].Quota)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
			assert.Equal(t, BillingSourceSubscription, other["billing_source"])
			assert.EqualValues(t, 15, other["subscription_consumed"])
			assert.EqualValues(t, 0, other["wallet_quota_deducted"])
		})
	}
}

func TestViolationFeeCannotSpillIntoWallet(t *testing.T) {
	f := newSubscriptionSessionFixture(t, "subscription_first", 60, false)
	f.info.PriceData.GroupRatioInfo.GroupRatio = 1
	apiErr := enableViolationFee(t, 61)
	require.False(t, ChargeViolationFeeIfNeeded(f.ctx, f.info, apiErr))
	f.session.Refund(f.ctx)
	waitSubscriptionSessionRefund(t)
	assertSubscriptionSessionBalances(t, f, 0, 1000, 1000, 0)
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
	assert.Zero(t, count)
}

func TestFreeModelViolationFeeHonorsFundingPreference(t *testing.T) {
	for _, tc := range []struct {
		name, preference string
		total            int64
		allowWallet      bool
		wantSource       string
	}{
		{"subscription available", "subscription_only", 100, true, BillingSourceSubscription},
		{"subscription only exhausted", "subscription_only", 60, true, ""},
		{"strict subscription exhausted", "subscription_first", 60, false, ""},
		{"wallet fallback allowed", "subscription_first", 60, true, BillingSourceWallet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An unrelated request already holds 60 units on this subscription.
			f := newSubscriptionSessionFixture(t, tc.preference, tc.total, false)
			require.NoError(t, model.DB.Model(&f.sub).Update("allow_wallet_overflow", tc.allowWallet).Error)
			seedChannel(t, 3)
			info := &relaycommon.RelayInfo{
				RequestId: common.GetUUID(), UserId: f.user.Id, UserSetting: f.info.UserSetting,
				TokenId: f.token.Id, TokenKey: f.token.Key, OriginModelName: "free-model",
				ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 3}, StartTime: time.Now(),
			}
			info.PriceData.FreeModel = true
			info.PriceData.GroupRatioInfo.GroupRatio = 1
			info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
			apiErr := enableViolationFee(t, 15)
			assert.Equal(t, tc.wantSource != "", ChargeViolationFeeIfNeeded(f.ctx, info, apiErr))
			assert.False(t, ChargeViolationFeeIfNeeded(f.ctx, info, apiErr))
			assert.Equal(t, tc.wantSource, info.BillingSource)
			switch tc.wantSource {
			case BillingSourceSubscription:
				assertSubscriptionSessionBalances(t, f, 75, 1000, 925, 75)
			case BillingSourceWallet:
				assertSubscriptionSessionBalances(t, f, 60, 985, 925, 75)
			default:
				assertSubscriptionSessionBalances(t, f, 60, 1000, 940, 60)
			}
		})
	}
}

func TestViolationFeeUncertainSettlementWithholdsRefundAndRetry(t *testing.T) {
	f := newSubscriptionSessionFixture(t, "subscription_only", 60, false)
	f.info.PriceData.GroupRatioInfo.GroupRatio = 1
	apiErr := enableViolationFee(t, 15)
	const callback = "test:violation-settlement-uncertain"
	attempts := 0
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "subscription_pre_consume_records" {
			attempts++
			tx.AddError(model.ErrSubscriptionBillingUncertain)
		}
	}))
	t.Cleanup(func() { model.DB.Callback().Update().Remove(callback) })
	require.False(t, ChargeViolationFeeIfNeeded(f.ctx, f.info, apiErr))
	f.session.Refund(f.ctx)
	waitSubscriptionSessionRefund(t)
	assert.False(t, ChargeViolationFeeIfNeeded(f.ctx, f.info, apiErr))
	assert.Equal(t, 1, attempts)
	assertSubscriptionSessionBalances(t, f, 60, 1000, 940, 60)
}

func TestViolationFeeWalletAndDownstreamCancellation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cancelled bool
		want      int
	}{
		{"held wallet", false, 15},
		{"cancelled before output", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := newResponseWallet(t)
			info.UserSetting.QuotaWarningEnabled = common.GetPointer(false)
			ctx := taskBillingTestContext()
			apiErr := enableViolationFee(t, 15)
			if tc.cancelled {
				info.MarkCancelledWithoutBillableOutput()
			}
			assert.Equal(t, !tc.cancelled, ChargeViolationFeeIfNeeded(ctx, info, apiErr))
			assert.False(t, ChargeViolationFeeIfNeeded(ctx, info, apiErr))
			info.Billing.Refund(ctx)
			waitSubscriptionSessionRefund(t)
			assert.Equal(t, 500-tc.want, getUserQuota(t, info.UserId))
			assert.Equal(t, 500-tc.want, getTokenRemainQuota(t, info.TokenId))
			assert.Equal(t, tc.want, getTokenUsedQuota(t, info.TokenId))
			assert.EqualValues(t, tc.want, getChannelUsedQuota(t, info.ChannelId))
		})
	}
}

func TestViolationFeeRejectsNonFiniteFactors(t *testing.T) {
	previous := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = previous })
	for _, invalid := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		for _, factors := range [][3]float64{{invalid, 1, 1}, {1, invalid, 1}, {1, 1, invalid}} {
			common.QuotaPerUnit = factors[2]
			quota, _ := calcViolationFeeQuota(factors[0], factors[1])
			assert.Zero(t, quota)
		}
	}
}
