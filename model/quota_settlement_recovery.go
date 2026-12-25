package model

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Both signed cache publishers compare the complete owner set in Lua.
// Recovery additionally requires the previous hash to still be absent.
type quotaFenceAction string

const (
	keepQuotaFences    quotaFenceAction = "keep"
	releaseQuotaFences quotaFenceAction = "release"
	recoverQuotaFences quotaFenceAction = "recover"
)

// Take a fresh snapshot only after the prior writer has committed or
// rolled back. SQLite needs a writer reservation instead of FOR UPDATE.
func takeLockedQuotaSnapshot(query *gorm.DB, row any) error {
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if err := query.Session(&gorm.Session{}).UpdateColumn("status", gorm.Expr("status")).Error; err != nil {
			return err
		}
	}
	return lockForUpdate(query).Take(row).Error
}

// Ordinary misses need the same ordering as settlement recovery. Otherwise
// an expiring hash could be filled from an older SQL snapshot between a
// precharge's Redis debit and its COMMIT. Hold the lock through publication.
// This transaction never persists a change, including SQLite's reservation.
func withLockedQuotaSnapshot(query *gorm.DB, row any, publish func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx := query.WithContext(ctx).Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer tx.Rollback()
	if err := takeLockedQuotaSnapshot(tx, row); err != nil {
		return err
	}
	return publish(ctx)
}

// recoverExpiredSettlement only replaces an expired mirror. A live one may
// still contain unconfirmed debits. Legacy owners carry no reliable start
// time or amount, so neither age nor a receipt can authorize a delta.
//
// Every settlement installs its owner under the balance writer lock. Taking
// that lock on a fresh transaction waits for a lost COMMIT to actually finish.
// The publisher changes the generation and releases exactly the observed set
// atomically, so even a delayed finalizer cannot credit the new balance.
func recoverExpiredSettlement(userID int, tokenKey, fenceKey string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	owners, err := common.RDB.SMembers(ctx, fenceKey).Result()
	if err != nil {
		return ErrQuotaCacheUnavailable
	}
	if len(owners) == 0 {
		return nil // the peer finished; restart the guarded read
	}
	if len(owners) > 65 {
		return errQuotaMutationPending
	}
	for _, owner := range owners {
		payload, ok := strings.CutPrefix(owner, subscriptionBillingFencePrefix)
		requestID, attempt, found := strings.Cut(payload, "|")
		if !ok || !found || requestID == "" || len(attempt) != 32 {
			return errQuotaMutationPending
		}
		if _, err := hex.DecodeString(attempt); err != nil {
			return errQuotaMutationPending
		}
	}

	kind, id := taskBillingCacheUser, userID
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if userID > 0 {
			query := tx.Model(&User{}).Where("id = ?", userID)
			var user User
			if err := takeLockedQuotaSnapshot(query.Omit("password", "access_token"), &user); err != nil {
				return err
			}
			if hasPendingBatchUpdate(BatchUpdateTypeUserQuota, userID) {
				return ErrQuotaCacheUnavailable
			}
			return writeUserCacheWithTaskBillingFences(ctx, user.ToBaseUser(), true, "", owners, recoverQuotaFences)
		}
		// Never log a token key. Verify it byte-for-byte even under a
		// case-insensitive database collation.
		kind = taskBillingCacheToken
		var token Token
		query := tx.Session(&gorm.Session{Logger: logger.Discard}).Model(&Token{}).Where(commonKeyCol+" = ?", tokenKey)
		if err := takeLockedQuotaSnapshot(query, &token); err != nil {
			return err
		}
		id = token.Id
		if token.Key != tokenKey || hasPendingBatchUpdate(BatchUpdateTypeTokenQuota, id) {
			return ErrQuotaCacheUnavailable
		}
		_, err := populateTokenCacheWithTaskBillingFences(ctx, token, owners, recoverQuotaFences)
		return err
	})
	if err != nil {
		return errQuotaMutationPending
	}
	common.SysLog(fmt.Sprintf("recovered expired settlement cache: target=%s id=%d owners=%d", kind, id, len(owners)))
	return nil
}

// A lost COMMIT may still be running. Wait for its row lock and invalidate
// while we still own that lock so a newer debit cannot lose its live hash.
func (d quotaDebit) reconcileUnknownCommit() {
	var err error
	if d.userID > 0 {
		query := DB.Model(&User{}).Where("id = ?", d.userID).Omit("password", "access_token")
		err = withLockedQuotaSnapshot(query, &User{}, d.invalidate)
	} else {
		query := DB.Model(&Token{}).Where("id = ?", d.tokenID)
		err = withLockedQuotaSnapshot(query, &Token{}, d.invalidate)
	}
	if err == nil {
		return
	}

	// SQL is unavailable or the original writer is still active. Leave
	// the live debit intact and let the next locked read resolve it. Do
	// not join an unrelated task's owner set or replace another barrier.
	keys := []string{getTaskBillingUserQuotaFenceKey(d.userID), getUserQuotaUncertaintyKey(d.userID)}
	if d.userID == 0 {
		keys = []string{getTaskBillingTokenQuotaFenceKey(d.tokenKey), getTokenCacheFenceKey(d.tokenKey)}
	}
	const mark = `
if redis.call('EXISTS', KEYS[1], KEYS[2]) > 0 then return 0 end
return redis.call('SADD', KEYS[1], ARGV[1])`
	owner := subscriptionBillingFencePrefix + "precharge|" + common.GetUUID()
	if markErr := common.RDB.Eval(context.Background(), mark, keys, owner).Err(); markErr != nil {
		common.SysError(fmt.Sprintf("failed to fence uncertain precharge: user=%d token=%d error=%v", d.userID, d.tokenID, markErr))
	}
}

// Never resolve a peer's fence here. The caller may hold the only SQL
// connection, and that peer owns both its marker and its current hash.
func (d quotaDebit) invalidate(ctx context.Context) error {
	keys := []string{getUserCacheKey(d.userID), getUserQuotaUncertaintyKey(d.userID), getTaskBillingUserQuotaFenceKey(d.userID)}
	marker, ttl := "user_quota_persist_error", max(300, userCacheTTLSeconds()*10)
	if d.userID == 0 {
		keys = []string{getTokenCacheKey(d.tokenKey), getTokenCacheFenceKey(d.tokenKey), getTaskBillingTokenQuotaFenceKey(d.tokenKey)}
		marker, ttl = "1", tokenCacheFenceSeconds
	}
	const invalidate = `
if redis.call('EXISTS', KEYS[2], KEYS[3]) > 0 then return 0 end
redis.call('SET', KEYS[2], ARGV[1], 'EX', ARGV[2])
return redis.call('DEL', KEYS[1])`
	return common.RDB.Eval(ctx, invalidate, keys, marker, ttl).Err()
}
