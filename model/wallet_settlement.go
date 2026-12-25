package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// ErrWalletSettlementUncertain prevents replay of a possibly committed delta.
var ErrWalletSettlementUncertain = errors.New("wallet settlement requires reconciliation")

// SettleWalletAndToken applies the same signed charge to both balances. The
// caller owns the one-shot request lifecycle. As with subscription settlement,
// Redis debits precede SQL commit and credits follow confirmation. A lost
// acknowledgement leaves a fence for reconciliation instead of a second credit.
func SettleWalletAndToken(requestID string, userID, tokenID int, tokenKey string, charge int) error {
	return settleDirectCharge(requestID, userID, tokenID, tokenKey, 0, charge)
}

// SettleDirectSubscriptionCharge pairs an extra fee or realtime debit with
// its token. Normal request settlement must use the pre-consumption receipt.
func SettleDirectSubscriptionCharge(requestID string, userID, tokenID int, tokenKey string, subscriptionID, charge int) error {
	if subscriptionID <= 0 || charge < 0 {
		return errors.New("invalid direct subscription charge")
	}
	return settleDirectCharge(requestID, userID, tokenID, tokenKey, subscriptionID, charge)
}

func settleDirectCharge(requestID string, userID, tokenID int, tokenKey string, subscriptionID, charge int) error {
	if userID <= 0 || tokenID <= 0 || tokenKey == "" || charge < -common.MaxQuota || charge > common.MaxQuota {
		return errors.New("invalid wallet settlement")
	}
	if charge == 0 {
		return nil
	}
	defer userQuotaWrites.lock(DB, userID)()

	var mutations []*subscriptionBillingCacheMutation
	var targets []taskBillingCacheMutation
	var prepared subscriptionBillingPreparedCaches
	tokenDeleted := false
	confirmed, committed := true, false
	defer func() {
		if !confirmed {
			common.SysError(fmt.Sprintf("direct settlement uncertain: request=%s user=%d token=%d subscription=%d charge=%d", requestID, userID, tokenID, subscriptionID, charge))
			return
		}
		for _, mutation := range mutations {
			mutation.finish(committed)
		}
	}()
	if common.RedisEnabled {
		if requestID == "" {
			requestID = common.GetUUID()
		}
		// Acquire Redis owners in the same order as task and subscription
		// settlements so neither can hold one owner while waiting on the other.
		targets = []taskBillingCacheMutation{
			{kind: taskBillingCacheUser, userId: userID, delta: -int64(charge)},
			{kind: taskBillingCacheToken, tokenId: tokenID, tokenKey: tokenKey, delta: -int64(charge), tokenUsedDelta: int64(charge)},
		}
		if subscriptionID > 0 {
			// Subscription usage lives only in SQL. Do not debit the wallet cache.
			targets = targets[1:]
		}
		prepared = subscriptionBillingPreparedCaches{}
		for _, target := range targets {
			t, err := prepareSubscriptionBillingCacheTarget(target, requestID)
			if err != nil {
				if target.kind == taskBillingCacheToken {
					// Deletion evicts the token mirror. A terminal adjustment
					// may touch only that same, still deleted SQL row.
					var deleted Token
					if DB.Unscoped().Select("id").Where("id = ? AND user_id = ? AND deleted_at IS NOT NULL", tokenID, userID).First(&deleted).Error == nil {
						tokenDeleted = true
						continue
					}
				}
				return err
			}
			prepared[target.kind] = subscriptionBillingPreparedCache{target: t}
		}
	}

	tx := DB.Session(&gorm.Session{SkipDefaultTransaction: true}).Begin()
	if tx.Error != nil {
		return tx.Error
	}
	confirmed = false
	defer func() {
		if !confirmed {
			tx.Rollback()
		}
	}()
	// Stage the SQL writes before publishing any owner. Recovery takes the
	// same row lock, so it cannot pass a paused writer and publish a balance
	// that predates a late commit. A rejected Redis debit rolls back both rows.
	err := applyDirectCharge(tx, userID, tokenID, tokenKey, subscriptionID, charge, tokenDeleted)
	if err == nil {
		for _, target := range targets {
			if tokenDeleted && target.kind == taskBillingCacheToken {
				continue
			}
			var mutation *subscriptionBillingCacheMutation
			mutation, err = prepared.begin(target.kind, target.delta, requestID, false)
			if mutation != nil {
				mutations = append(mutations, mutation)
			}
			if err != nil {
				if mutation != nil && mutation.uncertain {
					err = errors.Join(ErrWalletSettlementUncertain, err)
				}
				break
			}
		}
	}
	if err != nil {
		if rollbackErr := tx.Rollback().Error; rollbackErr != nil {
			return errors.Join(ErrWalletSettlementUncertain, err, rollbackErr)
		}
		confirmed = true
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return errors.Join(ErrWalletSettlementUncertain, err)
	}
	confirmed, committed = true, true
	return nil
}

func applyDirectCharge(tx *gorm.DB, userID, tokenID int, tokenKey string, subscriptionID, charge int, requireDeleted bool) error {
	// Take the token before the wallet, matching the other billing transactions.
	// A revoked token still owns its pre-consume. Update only its counters,
	// never its deletion marker, status, owner or credentials.
	// SQLite needs a writer reservation before reading balances. Otherwise
	// another writer can invalidate the deferred transaction's read snapshot.
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if err := tx.Unscoped().Model(&Token{}).Where("id = ? AND user_id = ?", tokenID, userID).
			UpdateColumn("status", gorm.Expr("status")).Error; err != nil {
			return err
		}
	}
	// Use the same subscription -> token lock order as receipt settlement.
	if subscriptionID > 0 {
		if err := postConsumeUserSubscriptionDeltaTx(tx, subscriptionID, userID, int64(charge)); err != nil {
			return err
		}
	}
	var token Token
	if err := lockForUpdate(tx.Unscoped()).Select("id", "site_id", "key", "remain_quota", "used_quota", "deleted_at").Where("id = ? AND user_id = ?", tokenID, userID).First(&token).Error; err != nil {
		return err
	}
	if token.Key != tokenKey || (requireDeleted && !token.DeletedAt.Valid) {
		return errors.New("wallet settlement token mismatch")
	}
	if err := validateSubscriptionTokenDelta(token, charge); err != nil {
		return err
	}
	update := tx.Unscoped().Model(&Token{}).Where("id = ?", tokenID).Updates(map[string]any{
		"remain_quota": token.RemainQuota - charge, "used_quota": token.UsedQuota + charge, "accessed_time": common.GetTimestamp(),
	})
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	if subscriptionID > 0 {
		var owner User
		return tx.Select("id").Where("id = ? AND site_id = ?", userID, token.SiteId).First(&owner).Error
	}
	wallet := tx.Model(&User{}).Where("id = ? AND site_id = ?", userID, token.SiteId)
	if charge < 0 {
		wallet = wallet.Where("quota <= ?", common.MaxWalletQuota+charge)
	} else {
		wallet = wallet.Where("quota >= ?", -common.MaxWalletQuota+charge)
	}
	update = wallet.Update("quota", gorm.Expr("quota - ?", charge))
	if update.Error != nil {
		return update.Error
	}
	if update.RowsAffected != 1 {
		return errors.New("wallet settlement account or balance mismatch")
	}
	return nil
}
