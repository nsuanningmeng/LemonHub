package service

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/shopspring/decimal"

	"github.com/gin-gonic/gin"
)

const (
	ViolationFeeCodePrefix     = "violation_fee."
	CSAMViolationMarker        = "Failed check: SAFETY_CHECK_TYPE"
	ContentViolatesUsageMarker = "Content violates usage guidelines"
)

func IsViolationFeeCode(code types.ErrorCode) bool {
	return strings.HasPrefix(string(code), ViolationFeeCodePrefix)
}

func HasCSAMViolationMarker(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if strings.Contains(err.Error(), CSAMViolationMarker) || strings.Contains(err.Error(), ContentViolatesUsageMarker) {
		return true
	}
	msg := err.ToOpenAIError().Message
	return strings.Contains(msg, CSAMViolationMarker) || strings.Contains(err.Error(), ContentViolatesUsageMarker)
}

func WrapAsViolationFeeGrokCSAM(err *types.NewAPIError) *types.NewAPIError {
	if err == nil {
		return nil
	}
	oai := err.ToOpenAIError()
	oai.Type = string(types.ErrorCodeViolationFeeGrokCSAM)
	oai.Code = string(types.ErrorCodeViolationFeeGrokCSAM)
	wrapped := types.WithOpenAIError(oai, err.StatusCode, types.ErrOptionWithSkipRetry())
	// 重新包装会生成新的错误对象，渠道统一错误信息标记必须随之保留
	if overrideText, ok := err.UserMessageOverride(); ok {
		wrapped.SetUserMessageOverride(overrideText)
	}
	return wrapped
}

// NormalizeViolationFeeError ensures:
// - if the CSAM marker is present, error.code is set to a stable violation-fee code and skip-retry is enabled.
// - if error.code already has the violation-fee prefix, skip-retry is enabled.
//
// It must be called before retry decision logic.
func NormalizeViolationFeeError(err *types.NewAPIError) *types.NewAPIError {
	if err == nil {
		return nil
	}

	if HasCSAMViolationMarker(err) {
		return WrapAsViolationFeeGrokCSAM(err)
	}

	if IsViolationFeeCode(err.GetErrorCode()) {
		oai := err.ToOpenAIError()
		wrapped := types.WithOpenAIError(oai, err.StatusCode, types.ErrOptionWithSkipRetry())
		if overrideText, ok := err.UserMessageOverride(); ok {
			wrapped.SetUserMessageOverride(overrideText)
		}
		return wrapped
	}

	return err
}

func shouldChargeViolationFee(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if err.GetErrorCode() == types.ErrorCodeViolationFeeGrokCSAM {
		return true
	}
	// In case some callers didn't normalize, keep a safety net.
	return HasCSAMViolationMarker(err)
}

func calcViolationFeeQuota(amount, groupRatio float64) (int, *common.QuotaClamp) {
	perUnit := common.QuotaPerUnit
	for _, factor := range []float64{amount, groupRatio, perUnit} {
		if math.IsNaN(factor) || math.IsInf(factor, 0) {
			common.SysError("invalid non-finite violation fee factor")
			return 0, nil
		}
		if factor <= 0 {
			return 0, nil
		}
	}
	quota, clamp := common.QuotaFromDecimalChecked(decimal.NewFromFloat(amount).
		Mul(decimal.NewFromFloat(perUnit)).
		Mul(decimal.NewFromFloat(groupRatio)))
	if quota <= 0 {
		return 0, clamp
	}
	return quota, clamp
}

// ChargeViolationFeeIfNeeded settles the failed request at its fee. The caller
// releases the hold through the normal refund path if no fee was committed.
func ChargeViolationFeeIfNeeded(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, apiErr *types.NewAPIError) bool {
	if ctx == nil || relayInfo == nil || apiErr == nil {
		return false
	}
	if !shouldChargeViolationFee(apiErr) {
		return false
	}

	settings := model_setting.GetGrokSettings()
	if settings == nil || !settings.ViolationDeductionEnabled {
		return false
	}

	groupRatio := relayInfo.PriceData.GroupRatioInfo.GroupRatio
	amount := settings.ViolationDeductionAmount
	feeQuota, feeClamp := calcViolationFeeQuota(amount, groupRatio)
	if feeQuota <= 0 || !beginResponseSettlement(ctx, relayInfo) {
		return false
	}

	// A zero-priced model may have skipped funding selection. Apply the user's
	// billing preference to the fee before any wallet debit.
	if relayInfo.Billing == nil && relayInfo.BillingSource == "" {
		session, apiErr := NewBillingSession(ctx, relayInfo, feeQuota)
		if apiErr != nil {
			logger.LogError(ctx, "failed to reserve violation fee: "+apiErr.Error())
			return false
		}
		relayInfo.Billing = session
	}

	// Refunding first can leave the subscription full or its token cache
	// fenced while a separate fee races the refund. Reuse the original hold.
	var err error
	switch billing := relayInfo.Billing.(type) {
	case *BillingSession:
		err = billing.settle(feeQuota, true)
	case nil:
		err = PostConsumeQuota(relayInfo, feeQuota, 0, false)
	default:
		logger.LogError(ctx, "unsupported billing session for violation fee")
		return false
	}
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("failed to charge violation fee: %s", err.Error()))
		return false
	}
	if relayInfo.BillingSource == BillingSourceSubscription {
		checkAndSendSubscriptionQuotaNotify(relayInfo)
	} else {
		checkAndSendQuotaNotify(relayInfo)
	}

	model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, feeQuota)
	model.UpdateChannelUsedQuota(relayInfo.ChannelId, feeQuota)

	useTimeSeconds := time.Now().Unix() - relayInfo.StartTime.Unix()
	tokenName := ctx.GetString("token_name")
	oai := apiErr.ToOpenAIError()

	other := map[string]any{
		"violation_fee":        true,
		"violation_fee_code":   string(types.ErrorCodeViolationFeeGrokCSAM),
		"fee_quota":            feeQuota,
		"base_amount":          amount,
		"group_ratio":          groupRatio,
		"status_code":          apiErr.StatusCode,
		"upstream_error_type":  oai.Type,
		"upstream_error_code":  fmt.Sprintf("%v", oai.Code),
		"violation_fee_marker": CSAMViolationMarker,
	}
	appendBillingInfo(relayInfo, other)
	if feeClamp != nil {
		attachQuotaSaturationToOther(other, feeClamp)
		logger.LogWarn(ctx, fmt.Sprintf("quota saturation on violation fee: op=%s kind=%s original=%g clamped=%d user=%d",
			feeClamp.Op, feeClamp.Kind, feeClamp.Original, feeClamp.Clamped, relayInfo.UserId))
	}

	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:      relayInfo.ChannelId,
		ModelName:      relayInfo.OriginModelName,
		TokenName:      tokenName,
		Quota:          feeQuota,
		Content:        "Violation fee charged",
		TokenId:        relayInfo.TokenId,
		UseTimeSeconds: int(useTimeSeconds),
		IsStream:       relayInfo.IsStream,
		Group:          relayInfo.UsingGroup,
		Other:          other,
	})

	return true
}
