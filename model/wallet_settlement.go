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
// Redis debits precede SQL and credits follow a confirmed commit, and a lost
// acknowledgement leaves a fence for reconciliation instead of a second credit.
func SettleWalletAndToken(requestID string, userID, tokenID int, tokenKey string, charge int) error {
	if userID <= 0 || tokenID <= 0 || tokenKey == "" || charge < -common.MaxQuota || charge > common.MaxQuota {
		return errors.New("invalid wallet settlement")
	}
	if charge == 0 {
		return nil
	}
	defer userQuotaWrites.lock(DB, userID)()

	var mutations []*subscriptionBillingCacheMutation
	tokenDeleted := false
	confirmed, committed := true, false
	defer func() {
		if !confirmed {
			common.SysError(fmt.Sprintf("wallet settlement uncertain: request=%s user=%d token=%d charge=%d", requestID, userID, tokenID, charge))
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
		targets := [...]taskBillingCacheMutation{
			{kind: taskBillingCacheUser, userId: userID, delta: -int64(charge)},
			{kind: taskBillingCacheToken, tokenId: tokenID, tokenKey: tokenKey, delta: -int64(charge), tokenUsedDelta: int64(charge)},
		}
		prepared := subscriptionBillingPreparedCaches{}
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
		for _, target := range targets {
			if tokenDeleted && target.kind == taskBillingCacheToken {
				continue
			}
			mutation, err := prepared.begin(target.kind, target.delta, requestID, false)
			if mutation != nil {
				mutations = append(mutations, mutation)
			}
			if err != nil {
				if mutation != nil && mutation.uncertain {
					return errors.Join(ErrWalletSettlementUncertain, err)
				}
				return err
			}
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
	if err := applyWalletSettlement(tx, userID, tokenID, tokenKey, charge, tokenDeleted); err != nil {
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

func applyWalletSettlement(tx *gorm.DB, userID, tokenID int, tokenKey string, charge int, requireDeleted bool) error {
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
