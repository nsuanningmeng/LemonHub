package controller

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

var errRedemptionCostBelowMinimum = errors.New("positive procurement cost rounds to zero")

func redemptionErrorResponse(c *gin.Context, key string) {
	c.JSON(http.StatusOK, gin.H{"success": false, "code": key, "message": common.TranslateMessage(c, key)})
}

func redemptionCostErrorKey(err error) string {
	if errors.Is(err, errRedemptionCostBelowMinimum) {
		return i18n.MsgRedemptionIncreaseFaceValue
	}
	return i18n.MsgInvalidParams
}

// calcRedemptionCostMilli computes a sub-site's procurement cost (in 厘) for ONE
// redemption code of the given quota face value at the site's discount rate:
//
//	face元 = quota / QuotaPerUnit (USD) × Price (CNY/USD)
//	cost厘 = face元 × 1000 × discountRate / 10000
//
// Unconfigured pricing is free. An unrepresentable configured price must fail
// before procurement so the debit always matches the refundable per-code cost.
func calcRedemptionCostMilli(quota int, discountRate int) (int64, error) {
	price, unit := operation_setting.Price, common.QuotaPerUnit
	if quota < 1 || quota > common.MaxWalletQuota || math.IsNaN(price) || math.IsInf(price, 0) || math.IsNaN(unit) || math.IsInf(unit, 0) {
		return 0, model.ErrRedemptionAmountOutOfRange
	}
	if discountRate < 0 || price < 0 || unit < 0 {
		return 0, model.ErrRedemptionAmountOutOfRange
	}
	if discountRate == 0 || price == 0 || unit == 0 {
		return 0, nil
	}
	cost := decimal.NewFromInt(int64(quota)).
		Mul(decimal.NewFromFloat(price)).
		Mul(decimal.NewFromInt(1000)).
		Mul(decimal.NewFromInt(int64(discountRate))).
		DivRound(decimal.NewFromFloat(unit).Mul(decimal.NewFromInt(model.DiscountRateBase)), 0)
	if cost.IsZero() {
		return 0, errRedemptionCostBelowMinimum
	}
	if cost.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, model.ErrRedemptionAmountOutOfRange
	}
	return cost.IntPart(), nil
}

func GetAllRedemptions(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	redemptions, total, err := model.GetAllRedemptions(pageInfo.GetStartIdx(), pageInfo.GetPageSize(), middleware.EffectiveSiteScope(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(redemptions)
	common.ApiSuccess(c, pageInfo)
	return
}

func SearchRedemptions(c *gin.Context) {
	keyword := c.Query("keyword")
	status := c.Query("status")
	pageInfo := common.GetPageQuery(c)
	redemptions, total, err := model.SearchRedemptions(keyword, status, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), middleware.EffectiveSiteScope(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(redemptions)
	common.ApiSuccess(c, pageInfo)
	return
}

func GetRedemption(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	redemption, err := model.GetRedemptionById(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    redemption,
	})
	return
}

func AddRedemption(c *gin.Context) {
	if !operation_setting.IsPaymentComplianceConfirmed() {
		common.ApiErrorI18n(c, i18n.MsgPaymentComplianceRequired)
		return
	}

	redemption := model.Redemption{}
	err := c.ShouldBindJSON(&redemption)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if utf8.RuneCountInString(redemption.Name) == 0 || utf8.RuneCountInString(redemption.Name) > 20 {
		common.ApiErrorI18n(c, i18n.MsgRedemptionNameLength)
		return
	}
	if redemption.Count <= 0 {
		common.ApiErrorI18n(c, i18n.MsgRedemptionCountPositive)
		return
	}
	if redemption.Count > model.MaxRedemptionBatchSize {
		common.ApiErrorI18n(c, i18n.MsgRedemptionCountMax)
		return
	}
	if valid, msg := validateExpiredTime(c, redemption.ExpiredTime); !valid {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": msg})
		return
	}
	// For a sub-site, generating codes atomically debits its procurement wallet
	// (面值 × discount_rate) in the SAME transaction as the inserts — insufficient
	// balance fails the whole batch. Main-site codes (site_id=0) are free.
	siteId := middleware.GetRequestSiteId(c)
	var costPerCode int64
	if site := middleware.GetRequestSite(c); site != nil {
		costPerCode, err = calcRedemptionCostMilli(redemption.Quota, site.DiscountRate)
		if err != nil {
			redemptionErrorResponse(c, redemptionCostErrorKey(err))
			return
		}
	}
	keys, err := model.GenerateRedemptions(siteId, c.GetInt("id"), redemption.Name, redemption.Quota, redemption.Count, redemption.ExpiredTime, costPerCode)
	if err != nil {
		if errors.Is(err, model.ErrRedemptionAmountOutOfRange) {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		if errors.Is(err, model.ErrInsufficientWalletBalance) {
			common.ApiErrorMsg(c, "子站钱包余额不足，无法生成兑换码")
			return
		}
		common.SysError("failed to generate redemptions: " + err.Error())
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": i18n.T(c, i18n.MsgRedemptionCreateFailed),
		})
		return
	}
	recordManageAudit(c, "redemption.create", map[string]interface{}{
		"name":  redemption.Name,
		"count": redemption.Count,
		"quota": logger.LogQuota(redemption.Quota),
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    keys,
	})
	return
}

func DeleteRedemption(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	err := model.DeleteRedemptionById(id)
	if errors.Is(err, model.ErrRedemptionNeedsRefund) {
		redemptionErrorResponse(c, i18n.MsgRedemptionVoidBeforeDelete)
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

// VoidRedemption disables an unused code and refunds its cost to the owning sub-site's
// wallet (原路退, type=3) in one transaction. EffectiveSiteScope enforces ownership:
// a sub-site admin may only void their own site's codes; a main admin (SiteScopeAll)
// may void any.
func VoidRedemption(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.VoidRedemption(id, middleware.EffectiveSiteScope(c), c.GetInt("id")); err != nil {
		if errors.Is(err, model.ErrRedemptionAlreadyRefunded) {
			redemptionErrorResponse(c, i18n.MsgRedemptionAlreadyRefunded)
			return
		}
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "redemption.void", map[string]interface{}{"id": id})
	common.ApiSuccess(c, nil)
}

func UpdateRedemption(c *gin.Context) {
	statusOnly := c.Query("status_only") != ""
	redemption := model.Redemption{}
	err := c.ShouldBindJSON(&redemption)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !statusOnly {
		if utf8.RuneCountInString(redemption.Name) == 0 || utf8.RuneCountInString(redemption.Name) > 20 {
			common.ApiErrorI18n(c, i18n.MsgRedemptionNameLength)
			return
		}
		if redemption.Quota <= 0 || redemption.Quota > common.MaxWalletQuota {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		if valid, msg := validateExpiredTime(c, redemption.ExpiredTime); !valid {
			c.JSON(http.StatusOK, gin.H{"success": false, "message": msg})
			return
		}
	}
	cleanRedemption, err := model.EditRedemption(c.Request.Context(), redemption, middleware.EffectiveSiteScope(c), statusOnly)
	if errors.Is(err, model.ErrRedemptionEditUnavailable) {
		redemptionErrorResponse(c, i18n.MsgRedemptionEditUnavailable)
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    cleanRedemption,
	})
	return
}

func DeleteInvalidRedemption(c *gin.Context) {
	rows, err := model.DeleteInvalidRedemptions()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    rows,
	})
	return
}

func validateExpiredTime(c *gin.Context, expired int64) (bool, string) {
	if expired != 0 && expired < common.GetTimestamp() {
		return false, i18n.T(c, i18n.MsgRedemptionExpireTimeInvalid)
	}
	return true, ""
}
