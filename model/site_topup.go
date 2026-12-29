package model

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// TopUpStatusManualReview marks a PAID order that could not be auto-settled because the
// sub-site agent's procurement wallet was insufficient at callback time (a race after the
// pre-order check). The user has paid the agent, but the platform issues NO quota until an
// admin resolves it — so the platform never advances quota it wasn't paid for, and the
// user's payment is never silently lost (the order is on record for manual handling).
const TopUpStatusManualReview = "manual_review"

// ErrSiteTopUpUnresolved is returned when a sub-site order's owning site / wholesale cost
// cannot be determined at settlement time. Settlement then fails CLOSED (the user is never
// credited for free); the callback is retried so a later attempt can resolve the cost.
var ErrSiteTopUpUnresolved = errors.New("无法确定子站充值成本，结算暂缓")

// errTopUpRaceLost is an internal sentinel: another settlement concurrently claimed the
// order, so this transaction must roll back (undoing any wallet debit) and treat the
// outcome as an idempotent no-op.
var errTopUpRaceLost = errors.New("topup already settled concurrently")

// SiteTopupCostMilli is the agent's procurement cost in 厘 for a recharge of `money` CNY at
// the sub-site discount rate: money × 1000(厘/元) × discountRate / 10000.
func SiteTopupCostMilli(money float64, discountRate int) int64 {
	if money <= 0 || math.IsNaN(money) || math.IsInf(money, 0) || discountRate <= 0 {
		return 0
	}
	cost := decimal.NewFromFloat(money).
		Mul(decimal.NewFromInt(1000)).
		Mul(decimal.NewFromInt(int64(discountRate))).
		Div(decimal.NewFromInt(int64(DiscountRateBase)))
	value, err := common.WalletQuotaFromDecimalStrict(cost)
	if err != nil {
		return 0
	}
	return int64(value)
}

// CompleteEpayTopUp settles a verified, paid epay top-up order exactly once. For a sub-site
// order it credits the user AND debits the agent's procurement wallet (flow type=4) in ONE
// transaction; insufficient wallet parks the order as manual_review (credits nothing).
//
// Idempotency / cross-node safety: the order is claimed via an atomic conditional UPDATE
// (`... WHERE trade_no = ? AND status = 'pending'`). Only the winner's RowsAffected==1; a
// concurrent or duplicate callback either reads a non-pending status up front, or loses the
// claim and rolls back (no double-credit, no double-debit) — this does NOT rely on
// SELECT ... FOR UPDATE (which GORM v2 does not emit via gorm:query_option, and which SQLite
// rejects). A sub-site cost must be positive and fit the exact-integer wallet domain.
func CompleteEpayTopUp(tradeNo string, costMilli int64, operatorUserId int) (finalStatus string, quotaAdded int, err error) {
	return settleEpayTopUp(tradeNo, costMilli, operatorUserId, common.TopUpStatusPending)
}

// RetryManualReviewTopUp only claims a parked order in the settlement transaction.
// Failed attempts must leave the paid order visible for another manual retry.
func RetryManualReviewTopUp(tradeNo string, costMilli int64, operatorUserId int) (finalStatus string, quotaAdded int, err error) {
	if costMilli <= 0 || costMilli > common.MaxWalletQuota {
		return "", 0, ErrSiteTopUpUnresolved
	}
	return settleEpayTopUp(tradeNo, costMilli, operatorUserId, TopUpStatusManualReview)
}

func settleEpayTopUp(tradeNo string, costMilli int64, operatorUserId int, expectedStatus string) (finalStatus string, quotaAdded int, err error) {
	var settledUserId int
	var cacheGeneration string
	err = DB.Transaction(func(tx *gorm.DB) error {
		var topUp TopUp
		// Acquire locks in the same order as manual settlement: order, then site.
		if e := lockForUpdate(tx).Where("trade_no = ?", tradeNo).First(&topUp).Error; e != nil {
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return ErrTopUpNotFound
			}
			return e
		}
		if topUp.Status != expectedStatus {
			if expectedStatus == TopUpStatusManualReview {
				return errors.New("订单不处于待人工处理状态")
			}
			finalStatus = topUp.Status // already settled / parked: idempotent no-op
			return nil
		}

		quota, quotaErr := common.WalletQuotaFromDecimalStrict(
			decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
		)
		if quotaErr != nil || quota <= 0 {
			return ErrInvalidTopUpQuota
		}

		target := common.TopUpStatusSuccess
		if topUp.SiteId > 0 {
			// Fail closed: a sub-site order with no resolvable wholesale cost must NEVER be
			// credited for free (e.g. site cache miss yielding costMilli=0).
			if costMilli <= 0 || costMilli > common.MaxWalletQuota {
				return ErrSiteTopUpUnresolved
			}
			if e := DeductSiteWallet(tx, topUp.SiteId, costMilli, WalletLogTypeTopupDeduct, tradeNo, "用户在线充值扣货款", operatorUserId); e != nil {
				if errors.Is(e, ErrInsufficientWalletBalance) {
					target = TopUpStatusManualReview
				} else {
					return e
				}
			}
		}

		if target == expectedStatus {
			// Still underfunded. Preserve the original manual-review timestamp.
			finalStatus = target
			return nil
		}
		// Losing the conditional claim rolls back any wallet debit.
		claim := tx.Model(&TopUp{}).
			Where("trade_no = ? AND status = ?", tradeNo, expectedStatus).
			Updates(map[string]interface{}{"status": target, "complete_time": common.GetTimestamp()})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			return errTopUpRaceLost
		}

		if target == common.TopUpStatusSuccess {
			if e := creditTopUpQuota(tx, topUp.UserId, quota, nil, &cacheGeneration); e != nil {
				return e
			}
			quotaAdded = quota
			settledUserId = topUp.UserId
		}
		finalStatus = target
		return nil
	})
	if errors.Is(err, errTopUpRaceLost) {
		// The concurrent winner committed; report its terminal status as an idempotent no-op.
		var cur TopUp
		if e := DB.Where("trade_no = ?", tradeNo).First(&cur).Error; e == nil {
			return cur.Status, 0, nil
		}
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	if quotaAdded > 0 && settledUserId > 0 {
		syncCreditUserQuotaCache(settledUserId, quotaAdded, "sub-site epay topup", cacheGeneration)
	}
	return finalStatus, quotaAdded, err
}
