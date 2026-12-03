package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"gorm.io/gorm"
)

const MaxRedemptionBatchSize = 100

var (
	ErrRedemptionAmountOutOfRange = errors.New("redemption amount or batch is out of range")
	ErrRedemptionAlreadyRefunded  = errors.New("redemption code has already been refunded")
)

// GenerateRedemptions creates `count` redemption codes for a site inside a single
// transaction. For a sub-site (siteId > 0) it FIRST atomically debits the owning
// wallet by costPerCode*count (flow type=2); if the balance is insufficient the whole
// batch fails and nothing is written — code generation and the wallet debit are
// inseparable. Main-site codes (siteId = 0) are free (no wallet). Each code records its
// own cost_amount so a later void can refund exactly the原路 amount.
func GenerateRedemptions(siteId, userId int, name string, quota, count int, expiredTime int64, costPerCode int64) ([]string, error) {
	if siteId < 0 || userId <= 0 || (siteId == 0 && costPerCode != 0) || count < 1 || count > MaxRedemptionBatchSize || quota < 1 || quota > common.MaxWalletQuota ||
		costPerCode < 0 || costPerCode > math.MaxInt64/int64(count) {
		return nil, ErrRedemptionAmountOutOfRange
	}
	var records []Redemption
	err := DB.Transaction(func(tx *gorm.DB) error {
		if siteId > 0 && costPerCode > 0 {
			total := costPerCode * int64(count)
			if err := DeductSiteWallet(tx, siteId, total, WalletLogTypeRedemptionGen, "", "生成兑换码: "+name, userId); err != nil {
				return err
			}
		}
		var err error
		records, err = generateRedemptionsTx(tx, siteId, userId, name, quota, count, expiredTime, costPerCode)
		return err
	})
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(records))
	for i, record := range records {
		keys[i] = record.Key
	}
	return keys, nil
}

func generateRedemptionsTx(tx *gorm.DB, siteID, userID int, name string, quota, count int, expiredTime, costPerCode int64) ([]Redemption, error) {
	now := common.GetTimestamp()
	records := make([]Redemption, count)
	inserts := redemptionSecretDB(tx)
	for i := range records {
		records[i] = Redemption{
			SiteId: siteID, UserId: userID, Name: name, Key: common.GetUUID(),
			Status: common.RedemptionCodeStatusEnabled, Quota: quota, CostAmount: costPerCode,
			CreatedTime: now, ExpiredTime: expiredTime,
		}
		if err := inserts.Create(&records[i]).Error; err != nil {
			return nil, sanitizeDBError(err)
		}
	}
	return records, nil
}

// A historical dashboard edit could restore a refunded code's enabled status.
// Its original wallet ledger entry remains authoritative.
func (r *Redemption) hasProcurementRefund(tx *gorm.DB) (bool, error) {
	if r.SiteId <= 0 || r.CostAmount <= 0 {
		return false, nil
	}
	var count int64
	err := tx.Model(&SiteWalletLog{}).Where("site_id = ? AND type = ? AND related_id = ?",
		r.SiteId, WalletLogTypeRedemptionVoid, "redemption:"+strconv.Itoa(r.Id)).Count(&count).Error
	return count != 0, err
}

// SetRedemptionVoidEligibility annotates a sub-site operator's page in one
// indexed ledger lookup. A previously refunded purchase stays ineligible even
// if an older release mistakenly restored its enabled status.
func SetRedemptionVoidEligibility(ctx context.Context, siteID int, rows []*Redemption) error {
	purchases := make(map[string]*Redemption)
	var keys []string
	for _, r := range rows {
		r.CanVoid = new(bool)
		if r.SiteId != siteID || siteID <= 0 || r.RedeemedTime != 0 || r.UsedUserId != 0 {
			continue
		}
		paid := r.CostAmount > 0
		*r.CanVoid = r.Status == common.RedemptionCodeStatusEnabled || (paid && r.Status == common.RedemptionCodeStatusDisabled)
		if !paid || !*r.CanVoid {
			continue
		}
		key := "redemption:" + strconv.Itoa(r.Id)
		purchases[key] = r
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return nil
	}
	var refunded []string
	if err := DB.WithContext(ctx).Model(&SiteWalletLog{}).Where("site_id = ? AND type = ? AND related_id IN ?", siteID, WalletLogTypeRedemptionVoid, keys).
		Distinct().Pluck("related_id", &refunded).Error; err != nil {
		return err
	}
	for _, key := range refunded {
		if row := purchases[key]; row != nil {
			*row.CanVoid = false
		}
	}
	return nil
}

// VoidRedemption disables an UNUSED redemption code and refunds its cost_amount back to
// the owning sub-site's wallet (flow type=3), atomically. Purchased codes
// paused by an administrator remain refundable until their first void. The scope
// limits the mutation to the operator's site and the refund records the operator.
func VoidRedemption(id int, siteScope int, operatorUserId int) error {
	if id == 0 {
		return errors.New("id 为空")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var r Redemption
		if err := lockForUpdate(tx).First(&r, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errors.New("兑换码不存在")
			}
			return err
		}
		// Ownership: a scoped operator can only touch their own site's codes.
		if siteScope != SiteScopeAll && r.SiteId != siteScope {
			return errors.New("无权操作其他子站的兑换码")
		}
		pausedPurchase := r.Status == common.RedemptionCodeStatusDisabled && r.SiteId > 0 && r.CostAmount > 0
		if (r.Status != common.RedemptionCodeStatusEnabled && !pausedPurchase) || r.RedeemedTime != 0 || r.UsedUserId != 0 {
			return errors.New("只能作废未使用的兑换码")
		}
		refunded, err := r.hasProcurementRefund(tx)
		if err != nil {
			return err
		}
		if refunded {
			return ErrRedemptionAlreadyRefunded
		}
		if !pausedPurchase {
			result := tx.Model(&Redemption{}).
				Where("id = ? AND status = ?", id, common.RedemptionCodeStatusEnabled).
				Update("status", common.RedemptionCodeStatusDisabled)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return errors.New("只能作废未使用的兑换码")
			}
		}
		// Refund the original cost back to the sub-site wallet (原路退).
		if r.SiteId > 0 && r.CostAmount > 0 {
			if err := AddSiteWallet(tx, r.SiteId, r.CostAmount, WalletLogTypeRedemptionVoid,
				"redemption:"+strconv.Itoa(id), "作废兑换码退款: "+r.Name, operatorUserId); err != nil {
				return err
			}
		}
		return nil
	})
}

// RedeemForSite redeems a code while enforcing that the code belongs to the request's
// site. A code generated on site A is invalid on site B (and vice-versa); the error is
// deliberately the same "invalid code" message so existence does not leak across sites.
func RedeemForSite(key string, userId int, siteId int) (quota int, err error) {
	var cacheGeneration string
	if key == "" {
		return 0, errors.New("未提供兑换码")
	}
	if userId == 0 {
		return 0, errors.New("无效的 user id")
	}
	redemption := &Redemption{}
	keyCol := "`key`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		keyCol = `"key"`
	}
	common.RandomSleep()
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(redemptionSecretDB(tx)).Where(keyCol+" = ?", key).First(redemption).Error; err != nil {
			return errors.New("无效的兑换码")
		}
		// Cross-site isolation: the code must belong to the redeeming site.
		if redemption.SiteId != siteId {
			return errors.New("无效的兑换码")
		}
		if redemption.Status != common.RedemptionCodeStatusEnabled || redemption.RedeemedTime != 0 || redemption.UsedUserId != 0 {
			return errors.New("该兑换码已被使用")
		}
		refunded, err := redemption.hasProcurementRefund(tx)
		if err != nil {
			return err
		}
		if refunded {
			return ErrRedemptionAlreadyRefunded
		}
		if redemption.ExpiredTime != 0 && redemption.ExpiredTime < common.GetTimestamp() {
			return errors.New("该兑换码已过期")
		}
		// Compare-and-swap on status: only the transaction
		// that flips enabled -> used may credit quota, so a concurrent redeem of
		// the same code loses here even without a row lock (e.g. on SQLite).
		result := tx.Model(&Redemption{}).
			Where("id = ? AND status = ?", redemption.Id, common.RedemptionCodeStatusEnabled).
			Updates(map[string]interface{}{
				"redeemed_time": common.GetTimestamp(),
				"status":        common.RedemptionCodeStatusUsed,
				"used_user_id":  userId,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errors.New("该兑换码已被使用")
		}
		// Bind the credited account to the same tenant in the wallet UPDATE.
		// The host alone cannot establish which tenant owns a bearer session.
		recipient := tx.Where("COALESCE(site_id, 0) = ?", siteId).Session(&gorm.Session{})
		return creditTopUpQuota(recipient, userId, redemption.Quota, nil, &cacheGeneration)
	})
	if err != nil {
		// Log the specific cause, return a generic error so the
		// reason (invalid / used / expired / cross-site) is not leaked to the client.
		common.SysError("redemption failed: " + err.Error())
		return 0, ErrRedeemFailed
	}
	syncCreditUserQuotaCache(userId, redemption.Quota, "site redemption", cacheGeneration)
	RecordLog(userId, LogTypeTopup, fmt.Sprintf("通过兑换码充值 %s，兑换码ID %d", logger.LogQuota(redemption.Quota), redemption.Id))
	return redemption.Quota, nil
}

// ReconcileResult is one site's wallet reconciliation outcome.
type ReconcileResult struct {
	SiteId      int   `json:"site_id"`
	Balance     int64 `json:"balance"`
	LedgerSum   int64 `json:"ledger_sum"`
	Consistent  bool  `json:"consistent"`
	Discrepancy int64 `json:"discrepancy"` // balance - ledger_sum
}

// ReconcileSiteWallets verifies, for every sub-site, that wallet_balance equals the sum
// of its wallet flow records (every balance change is ledger-backed, so they must match).
// Returns one result per site; callers can alert on any Consistent==false.
func ReconcileSiteWallets() ([]ReconcileResult, error) {
	var sites []Site
	if err := DB.Select("id, wallet_balance").Find(&sites).Error; err != nil {
		return nil, err
	}
	results := make([]ReconcileResult, 0, len(sites))
	for _, s := range sites {
		sum, err := SumSiteWalletLogAmount(s.Id)
		if err != nil {
			return nil, err
		}
		results = append(results, ReconcileResult{
			SiteId:      s.Id,
			Balance:     s.WalletBalance,
			LedgerSum:   sum,
			Consistent:  s.WalletBalance == sum,
			Discrepancy: s.WalletBalance - sum,
		})
	}
	return results, nil
}
