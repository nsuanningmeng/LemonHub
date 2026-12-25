package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

type cacheQuotaResult int

var ErrQuotaCacheUnavailable = errors.New("quota cache unavailable")

const (
	cacheQuotaInsufficient cacheQuotaResult = iota
	cacheQuotaOK
	cacheQuotaMiss
	cacheQuotaFenced
)

const userQuotaReserveScript = `
if redis.call('EXISTS', KEYS[2]) == 1 or redis.call('EXISTS', KEYS[3]) == 1 then
  return -2
end
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= tonumber(ARGV[3])
  or redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  return -1
end
local quota = tonumber(redis.call('HGET', KEYS[1], 'Quota'))
if quota == nil or quota < tonumber(ARGV[1]) then
  return 0
end
redis.call('HINCRBY', KEYS[1], 'Quota', -tonumber(ARGV[1]))
return 1`

const userQuotaDeltaScript = `
if redis.call('EXISTS', KEYS[2]) == 1 or redis.call('EXISTS', KEYS[3]) == 1 then
  return -2
end
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or tonumber(redis.call('HGET', KEYS[1], 'CacheSchema') or '0') ~= tonumber(ARGV[3])
  or redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  return -1
end
if ARGV[5] and redis.call('HGET', KEYS[1], 'QuotaGeneration') ~= ARGV[5] then
  return -1
end
local quota = tonumber(redis.call('HGET', KEYS[1], 'Quota'))
local delta = tonumber(ARGV[1])
local maxQuota = tonumber(ARGV[4])
if quota == nil or delta == nil or math.abs(delta) > maxQuota
  or (delta > 0 and quota > maxQuota - delta)
  or (delta < 0 and quota < -maxQuota - delta) then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'Quota', ARGV[1])
return 1`

const tokenQuotaReserveScript = `
if redis.call('EXISTS', KEYS[2]) == 1 then
  return -2
end
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 0
  or redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 0 then
  return -1
end
local remain = tonumber(redis.call('HGET', KEYS[1], 'RemainQuota'))
if remain == nil or remain < tonumber(ARGV[1]) then
  return 0
end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', -tonumber(ARGV[1]))
redis.call('HINCRBY', KEYS[1], 'UsedQuota', tonumber(ARGV[1]))
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[3])
return 1`

const tokenQuotaDeltaScript = `
if redis.call('EXISTS', KEYS[2]) == 1 then
  return -2
end
if tonumber(redis.call('HGET', KEYS[1], 'Id') or '0') ~= tonumber(ARGV[2])
  or redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 0
  or redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 0 then
  return -1
end
if ARGV[5] ~= '' and redis.call('HGET', KEYS[1], 'QuotaGeneration') ~= ARGV[5] then
  return -1
end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', ARGV[1])
redis.call('HINCRBY', KEYS[1], 'UsedQuota', ARGV[4])
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[3])
return 1`

func quotaResultFromLua(result int, err error) (cacheQuotaResult, error) {
	if err != nil {
		return cacheQuotaMiss, err
	}
	switch result {
	case 1:
		return cacheQuotaOK, nil
	case 0:
		return cacheQuotaInsufficient, nil
	case -2:
		return cacheQuotaFenced, nil
	default:
		return cacheQuotaMiss, nil
	}
}

func cacheTryReserveUserQuota(userID int, amount int64) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(context.Background(), userQuotaReserveScript,
		[]string{getUserCacheKey(userID), getUserQuotaUncertaintyKey(userID), getTaskBillingUserQuotaFenceKey(userID)},
		amount, userID, userCacheSchemaVersion).Int()
	return quotaResultFromLua(result, err)
}

func cacheApplyUserQuotaDelta(userID int, delta int64) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(context.Background(), userQuotaDeltaScript,
		[]string{getUserCacheKey(userID), getUserQuotaUncertaintyKey(userID), getTaskBillingUserQuotaFenceKey(userID)},
		delta, userID, userCacheSchemaVersion, common.MaxWalletQuota).Int()
	return quotaResultFromLua(result, err)
}

func getUserQuotaUncertaintyKey(userID int) string {
	return fmt.Sprintf("user_quota_uncertain:%d", userID)
}

// fenceUserQuotaCacheUncertainty atomically blocks every cache-authoritative
// mutation and removes the possibly tentative balance. It is used only when a
// transaction callback completed but COMMIT's outcome cannot be read back.
func fenceUserQuotaCacheUncertainty(userID int, operation string, expectedOwners ...string) error {
	if !common.RedisEnabled {
		return nil
	}
	expectedOwner := ""
	if len(expectedOwners) > 0 {
		expectedOwner = expectedOwners[0]
	}
	const script = `
local existing = redis.call('GET', KEYS[2])
if existing and (ARGV[3] == '' or existing ~= ARGV[3]) then
  local ttl = redis.call('TTL', KEYS[2])
  if ttl > 0 and ttl < tonumber(ARGV[2]) then
    redis.call('EXPIRE', KEYS[2], ARGV[2])
  end
  redis.call('DEL', KEYS[1])
  return 2
end
redis.call('SET', KEYS[2], ARGV[1], 'EX', ARGV[2])
redis.call('DEL', KEYS[1])
return 1`
	ttl := userCacheTTLSeconds() * 10
	if ttl < 300 {
		ttl = 300
	}
	if err := common.RDB.Eval(context.Background(), script,
		[]string{getUserCacheKey(userID), getUserQuotaUncertaintyKey(userID)}, operation, ttl, expectedOwner).Err(); err != nil {
		common.SysError(fmt.Sprintf("failed to fence uncertain user quota cache: user=%d operation=%s error=%v", userID, operation, err))
		return err
	}
	return nil
}

// fenceUserQuotaCacheUntilReconciled is reserved for a database COMMIT whose
// result is genuinely unknown. Absence of a journal row on one new connection
// cannot prove rollback, so this fence has no time-based automatic release.
func fenceUserQuotaCacheUntilReconciled(userID int, operation string, expectedOwners ...string) error {
	if !common.RedisEnabled {
		return nil
	}
	expectedOwner := operation
	if len(expectedOwners) > 0 {
		expectedOwner = expectedOwners[0]
	}
	const script = `
local existing = redis.call('GET', KEYS[2])
if existing and existing ~= ARGV[1] and existing ~= ARGV[2] then
  redis.call('DEL', KEYS[1])
  return -1
end
redis.call('SET', KEYS[2], ARGV[1])
redis.call('DEL', KEYS[1])
return 1`
	result, err := common.RDB.Eval(context.Background(), script,
		[]string{getUserCacheKey(userID), getUserQuotaUncertaintyKey(userID)}, operation, expectedOwner).Int()
	if err != nil || result != 1 {
		common.SysError(fmt.Sprintf("failed to persistently fence uncertain user quota cache: user=%d operation=%s error=%v",
			userID, operation, err))
		return fmt.Errorf("%w: user %d persistent quota fence ownership mismatch: result=%d: %v",
			ErrQuotaCacheUnavailable, userID, result, err)
	}
	return nil
}

// resolveUserQuotaCacheUncertainty elects one resolver, reloads the durable
// balance while all cache-authoritative mutations remain fenced, and only then
// releases the fence. Concurrent resolvers cannot overwrite a newer debit with
// an older database snapshot.
func resolveUserQuotaCacheUncertainty(userID int) error {
	if !common.RedisEnabled {
		return nil
	}
	if err := resolveTaskBillingUserQuotaFences(userID); err != nil {
		return err
	}
	fenceValue, err := common.RDB.Get(context.Background(), getUserQuotaUncertaintyKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: user %d", ErrQuotaCacheUnavailable, userID)
	}
	claimableCommitUnknown := ""
	const subscriptionCommitUnknownPrefix = "subscription_commit_unknown:"
	if strings.HasPrefix(fenceValue, subscriptionCommitUnknownPrefix) {
		tradeNo := strings.TrimPrefix(fenceValue, subscriptionCommitUnknownPrefix)
		committed, resolveErr := resolveSubscriptionBalancePurchaseCommitByTradeNo(tradeNo, userID)
		if resolveErr != nil || !committed {
			return fmt.Errorf("%w: user %d subscription commit is still uncertain", ErrQuotaCacheUnavailable, userID)
		}
		claimableCommitUnknown = fenceValue
	}
	const taskBillingCommitUnknownPrefix = "inflight:task-billing|"
	if strings.HasPrefix(fenceValue, taskBillingCommitUnknownPrefix) {
		committed, resolveErr := resolveTaskBillingUserQuotaFence(fenceValue, userID)
		if resolveErr != nil || !committed {
			return fmt.Errorf("%w: user %d task billing commit is still uncertain", ErrQuotaCacheUnavailable, userID)
		}
		claimableCommitUnknown = fenceValue
	}
	token := "resolving:" + common.GetUUID()
	const claimScript = `
local value = redis.call('GET', KEYS[1])
if not value then return 0 end
if string.sub(value, 1, 9) == 'inflight:' and value ~= ARGV[3] then return -2 end
if string.sub(value, 1, 10) == 'resolving:' then return -1 end
if string.sub(value, 1, 28) == 'subscription_commit_unknown:' and value ~= ARGV[3] then return -3 end
redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
return 1`
	claimed, err := common.RDB.Eval(context.Background(), claimScript,
		[]string{getUserQuotaUncertaintyKey(userID)}, token, 300, claimableCommitUnknown).Int()
	if err != nil {
		return fmt.Errorf("%w: user %d", ErrQuotaCacheUnavailable, userID)
	}
	if claimed == 0 {
		return nil
	}
	if claimed == -2 {
		return fmt.Errorf("%w: user %d quota mutation in progress", ErrQuotaCacheUnavailable, userID)
	}
	if claimed != 1 {
		return fmt.Errorf("%w: user %d reconciliation in progress", ErrQuotaCacheUnavailable, userID)
	}

	restoreFence := func() {
		const script = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
end
return 1`
		ttl := userCacheTTLSeconds() * 10
		if ttl < 300 {
			ttl = 300
		}
		_ = common.RDB.Eval(context.Background(), script,
			[]string{getUserQuotaUncertaintyKey(userID)}, token, "uncertain", ttl).Err()
	}

	var user User
	if err := DB.Where("id = ?", userID).First(&user).Error; err != nil {
		restoreFence()
		return fmt.Errorf("%w: user %d: %v", ErrQuotaCacheUnavailable, userID, err)
	}
	if err := populateUserCacheUnderQuotaFence(user, token); err != nil {
		restoreFence()
		return fmt.Errorf("%w: user %d: %v", ErrQuotaCacheUnavailable, userID, err)
	}
	const releaseScript = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0`
	released, err := common.RDB.Eval(context.Background(), releaseScript,
		[]string{getUserQuotaUncertaintyKey(userID)}, token).Int()
	if err != nil || released != 1 {
		return fmt.Errorf("%w: user %d", ErrQuotaCacheUnavailable, userID)
	}
	return nil
}

func cacheTryReserveTokenQuota(id int, key string, amount int64) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(context.Background(), tokenQuotaReserveScript,
		[]string{getTokenCacheKey(key), getTaskBillingTokenQuotaFenceKey(key)},
		amount, id, common.GetTimestamp()).Int()
	return quotaResultFromLua(result, err)
}

func cacheApplyTokenQuotaDelta(id int, key string, delta int64) (cacheQuotaResult, error) {
	return cacheApplyTokenQuotaDeltaForGeneration(id, key, delta, "")
}

func cacheApplyTokenQuotaDeltaForGeneration(id int, key string, delta int64, generation string) (cacheQuotaResult, error) {
	result, err := common.RDB.Eval(context.Background(), tokenQuotaDeltaScript,
		[]string{getTokenCacheKey(key), getTaskBillingTokenQuotaFenceKey(key)},
		delta, id, common.GetTimestamp(), -delta, generation).Int()
	return quotaResultFromLua(result, err)
}

// ensureUserQuotaCacheAvailable hydrates and validates the complete user hash
// before a business transaction starts. Callers that mutate cache while a DB
// transaction is open can then fail closed on a miss without performing a
// second database read through another connection.
func ensureUserQuotaCacheAvailable(id int) error {
	if !common.RedisEnabled {
		return nil
	}
	if err := resolveUserQuotaCacheUncertainty(id); err != nil {
		return err
	}
	result, err := cacheApplyUserQuotaDelta(id, 0)
	if err == nil && result == cacheQuotaOK {
		return nil
	}
	if err == nil && result == cacheQuotaMiss {
		if common.BatchUpdateEnabled && hasPendingBatchUpdate(BatchUpdateTypeUserQuota, id) {
			return fmt.Errorf("%w: user %d", ErrQuotaCacheUnavailable, id)
		}
		if _, hydrateErr := getUserCache(id); hydrateErr != nil {
			return fmt.Errorf("%w: user %d: %v", ErrQuotaCacheUnavailable, id, hydrateErr)
		}
		result, err = cacheApplyUserQuotaDelta(id, 0)
	}
	if err != nil || result != cacheQuotaOK {
		return fmt.Errorf("%w: user %d", ErrQuotaCacheUnavailable, id)
	}
	return nil
}

// applyPreparedUserQuotaCacheDelta mutates an already-hydrated authoritative
// hash without falling back to the database. The boolean tells transaction
// callers whether a Redis compensation is required on rollback.
func applyPreparedUserQuotaCacheDelta(id int, delta int64, generation *string) (bool, error) {
	if !common.RedisEnabled || delta == 0 {
		return false, nil
	}
	*generation = captureUserQuotaCacheGeneration(id)
	result, err := cacheApplyUserQuotaDeltaForGeneration(id, delta, *generation)
	if err != nil || result != cacheQuotaOK {
		return false, fmt.Errorf("%w: user %d", ErrQuotaCacheUnavailable, id)
	}
	return true, nil
}

func compensatePreparedUserQuotaCacheDelta(id int, delta int64, operation string, generation string) {
	if !common.RedisEnabled || delta == 0 {
		return
	}
	result, err := cacheApplyUserQuotaDeltaForGeneration(id, -delta, generation)
	if err != nil || (result != cacheQuotaOK && result != cacheQuotaMiss) {
		common.SysError(fmt.Sprintf("failed to compensate %s user quota cache delta: user=%d delta=%d result=%d error=%v",
			operation, id, delta, result, err))
	}
}

func persistUserQuotaDeltaDirect(id int, delta int) error {
	defer userQuotaWrites.lock(DB, id)()
	return writeUserQuotaDelta(DB, id, delta)
}

func writeUserQuotaDelta(db *gorm.DB, id int, delta int) error {
	if delta > common.MaxWalletQuota || delta < -common.MaxWalletQuota {
		return common.ErrWalletQuotaOutOfRange
	}
	query := db.Model(&User{}).Where("id = ?", id)
	if delta > 0 {
		query = query.Where("quota <= ?", common.MaxWalletQuota-delta)
	} else if delta < 0 {
		query = query.Where("quota >= ?", -common.MaxWalletQuota-delta)
	}
	result := query.Update("quota", gorm.Expr("quota + ?", delta))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		var user User
		if err := db.Select("id").First(&user, id).Error; err != nil {
			return err
		}
		return common.ErrWalletQuotaOutOfRange
	}
	return nil
}

func persistTokenQuotaDelta(id int, delta int) error {
	return writeTokenQuotaDelta(DB, id, delta)
}

func writeTokenQuotaDelta(db *gorm.DB, id int, delta int) error {
	result := db.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota + ?", delta),
			"used_quota":    gorm.Expr("used_quota - ?", delta),
			"accessed_time": common.GetTimestamp(),
		},
	)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// A Redis-backed debit always refers to exactly one wallet or token. Both
// the SQL row and the live cache must have enough quota for a reservation.
type quotaDebit struct {
	userID, tokenID int
	tokenKey        string
	amount          int
	reserve         bool
}

func (d quotaDebit) apply() (bool, error) {
	result, err := guardedQuotaMutation(d.userID, d.tokenKey, d.attempt)
	if err == nil && result == cacheQuotaMiss {
		// No transaction or row lock may be held during hydration. A competing
		// settlement might itself need the same connection or writer lock.
		if d.userID > 0 {
			if hasPendingBatchUpdate(BatchUpdateTypeUserQuota, d.userID) {
				return false, ErrQuotaCacheUnavailable
			}
			_, err = GetUserCache(d.userID)
		} else {
			if hasPendingBatchUpdate(BatchUpdateTypeTokenQuota, d.tokenID) {
				return false, ErrQuotaCacheUnavailable
			}
			_, err = GetTokenByKey(d.tokenKey, true)
		}
		if err != nil {
			return false, ErrQuotaCacheUnavailable
		}
		result, err = guardedQuotaMutation(d.userID, d.tokenKey, d.attempt)
	}
	if errors.Is(err, ErrQuotaCacheUnavailable) {
		if !errors.Is(err, errQuotaMutationPending) {
			common.SysError(fmt.Sprintf("quota debit cache unavailable: user=%d token=%d error=%v", d.userID, d.tokenID, err))
		}
		return false, ErrQuotaCacheUnavailable
	}
	if err != nil {
		return false, err
	}
	if d.reserve && result == cacheQuotaInsufficient {
		return false, nil
	}
	if result != cacheQuotaOK {
		return false, ErrQuotaCacheUnavailable
	}
	return true, nil
}

// Stage the debit under the same writer lock used to recover a settlement.
// A recovery can then only publish the balance before this Lua command or
// after its SQL outcome. Redis still has the final veto before COMMIT.
func (d quotaDebit) attempt() (result cacheQuotaResult, err error) {
	if d.userID > 0 {
		if err := resolveUserQuotaCacheUncertainty(d.userID); err != nil {
			return cacheQuotaFenced, err
		}
		defer userQuotaWrites.lock(DB, d.userID)()
	} else {
		if d.tokenID <= 0 || d.tokenKey == "" {
			return cacheQuotaFenced, ErrQuotaCacheUnavailable
		}
		if err := resolveTaskBillingTokenQuotaFences(d.tokenKey, d.tokenID); err != nil {
			return cacheQuotaFenced, err
		}
	}

	tx := DB.Session(&gorm.Session{SkipDefaultTransaction: true}).Begin()
	if tx.Error != nil {
		return cacheQuotaFenced, tx.Error
	}
	commitAttempted := false
	defer func() {
		if commitAttempted {
			return
		}
		if rollbackErr := tx.Rollback().Error; rollbackErr != nil {
			err = errors.Join(err, rollbackErr)
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if invalidateErr := d.invalidate(context.Background()); invalidateErr != nil {
				common.SysError(fmt.Sprintf("failed to invalidate missing quota row: user=%d token=%d error=%v", d.userID, d.tokenID, invalidateErr))
			}
		}
	}()
	ok, err := d.stage(tx)
	if err != nil || !ok {
		return cacheQuotaInsufficient, err
	}

	switch {
	case d.userID > 0 && d.reserve:
		result, err = cacheTryReserveUserQuota(d.userID, int64(d.amount))
	case d.userID > 0:
		result, err = cacheApplyUserQuotaDelta(d.userID, -int64(d.amount))
	case d.reserve:
		result, err = cacheTryReserveTokenQuota(d.tokenID, d.tokenKey, int64(d.amount))
	default:
		result, err = cacheApplyTokenQuotaDelta(d.tokenID, d.tokenKey, -int64(d.amount))
	}
	if err != nil || result != cacheQuotaOK {
		// Only a confirmed rollback and an explicit no-write Redis response
		// may lead to another attempt. A lost Lua reply cannot be replayed.
		if err != nil {
			err = errors.Join(ErrQuotaCacheUnavailable, err)
		}
		return result, err
	}
	err = tx.Commit().Error
	commitAttempted = true
	if err != nil {
		// A lost COMMIT reply may precede the database's final decision.
		// Do not immediately evict the conservative Redis debit.
		d.reconcileUnknownCommit()
		return cacheQuotaFenced, err
	}
	return cacheQuotaOK, nil
}

func (d quotaDebit) stage(tx *gorm.DB) (bool, error) {
	if d.userID > 0 {
		if !d.reserve {
			return true, writeUserQuotaDelta(tx, d.userID, -d.amount)
		}
		ok, err := reserveUserQuotaDB(tx, d.userID, d.amount)
		if !ok && err == nil {
			err = tx.Select("id").First(&User{}, d.userID).Error
		}
		return ok, err
	}
	if !d.reserve {
		return true, writeTokenQuotaDelta(tx, d.tokenID, -d.amount)
	}
	ok, err := reserveTokenQuotaDB(tx, d.tokenID, d.amount)
	if !ok && err == nil {
		err = tx.Select("id").First(&Token{}, d.tokenID).Error
	}
	return ok, err
}

func applyUserQuotaDelta(id int, delta int, forceDB bool) error {
	if delta > common.MaxWalletQuota || delta < -common.MaxWalletQuota {
		return common.ErrWalletQuotaOutOfRange
	}
	if delta == 0 {
		return nil
	}
	// db is retained on the public API for compatibility. Balance deltas are now
	// always durable before return, so both modes intentionally share this path.
	_ = forceDB
	persist := persistUserQuotaDeltaDirect
	if delta > 0 {
		// Credits/refunds are DB-first. Exposing a cache-only credit before its
		// durable write would allow spend from money that may never commit. Once
		// the DB succeeds, cache sync is only an availability optimization: failure
		// leaves a stale-low balance and must not make callers retry the credit.
		generation := captureUserQuotaCacheGeneration(id)
		if err := persist(id, delta); err != nil {
			return err
		}
		if !common.RedisEnabled {
			return nil
		}
		result, cacheErr := guardedQuotaMutation(id, "", func() (cacheQuotaResult, error) {
			return cacheApplyUserQuotaDeltaForGeneration(id, int64(delta), generation)
		})
		if cacheErr == nil && (result == cacheQuotaOK || result == cacheQuotaMiss) {
			return nil
		}
		common.SysLog(fmt.Sprintf("failed to sync committed user quota credit: user=%d delta=%d result=%d error=%v", id, delta, result, cacheErr))
		if errors.Is(cacheErr, errQuotaMutationPending) {
			// Lua confirmed no credit was applied. Leave the stale-low cache
			// and its owner's generation intact until it is safe to refresh.
			return nil
		}
		if fenceErr := fenceUserQuotaCacheUncertainty(id, "user_quota_credit_sync_error"); fenceErr != nil {
			common.SysError(fmt.Sprintf("failed to fence user quota after credit cache sync error: user=%d error=%v", id, fenceErr))
		}
		return nil
	}

	if !common.RedisEnabled {
		return persist(id, delta)
	}
	_, err := (quotaDebit{userID: id, amount: -delta}).apply()
	return err
}

// applyTokenQuotaDelta is the token counterpart of applyUserQuotaDelta. It
// updates both RemainQuota and UsedQuota atomically in the live token hash.
func applyTokenQuotaDelta(id int, key string, delta int) error {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		generation := captureQuotaCacheGeneration(getTokenCacheKey(key), "RemainQuota", id, false)
		if err := persistTokenQuotaDelta(id, delta); err != nil {
			return err
		}
		if !common.RedisEnabled || generation == "" {
			return nil
		}
		result, cacheErr := guardedQuotaMutation(0, key, func() (cacheQuotaResult, error) {
			return cacheApplyTokenQuotaDeltaForGeneration(id, key, int64(delta), generation)
		})
		if cacheErr == nil && (result == cacheQuotaOK || result == cacheQuotaMiss) {
			return nil
		}
		common.SysLog(fmt.Sprintf("failed to sync committed token quota credit: token=%d delta=%d result=%d error=%v", id, delta, result, cacheErr))
		if errors.Is(cacheErr, errQuotaMutationPending) {
			// Lua confirmed no credit was applied. Leave the stale-low cache
			// and its owner's generation intact until it is safe to refresh.
			return nil
		}
		if fenceErr := invalidateTokenCacheForMutation(key); fenceErr != nil {
			common.SysError(fmt.Sprintf("failed to fence token after credit cache sync error: token=%d error=%v", id, fenceErr))
		}
		return nil
	}
	if !common.RedisEnabled {
		return persistTokenQuotaDelta(id, delta)
	}
	_, err := (quotaDebit{tokenID: id, tokenKey: key, amount: -delta}).apply()
	return err
}

func reserveUserQuotaDB(db *gorm.DB, id int, quota int) (bool, error) {
	result := db.Model(&User{}).
		Where("id = ? AND quota >= ?", id, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	return result.RowsAffected == 1, result.Error
}

func reserveTokenQuotaDB(db *gorm.DB, id int, quota int) (bool, error) {
	result := db.Model(&Token{}).
		Where("id = ? AND remain_quota >= ?", id, quota).
		Updates(map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota - ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"accessed_time": common.GetTimestamp(),
		})
	return result.RowsAffected == 1, result.Error
}

// TryReserveUserQuota atomically checks and deducts a user's wallet quota.
// Redis is authoritative whenever enabled; failures fail closed because a
// surviving stale hash must never be bypassed by a database-only debit.
func TryReserveUserQuota(id int, quota int) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota 不能为负数！")
	}
	if quota == 0 {
		return true, nil
	}
	if !common.RedisEnabled {
		return reserveUserQuotaDB(DB, id, quota)
	}
	return (quotaDebit{userID: id, amount: quota, reserve: true}).apply()
}

// TryReserveTokenQuota atomically checks and deducts a token quota. Unlimited
// tokens skip the balance check but still update remain/used accounting.
func TryReserveTokenQuota(id int, key string, quota int, unlimited bool) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota 不能为负数！")
	}
	if quota == 0 {
		return true, nil
	}
	if unlimited {
		err := DecreaseTokenQuota(id, key, quota)
		return err == nil, err
	}
	if !common.RedisEnabled {
		return reserveTokenQuotaDB(DB, id, quota)
	}
	return (quotaDebit{tokenID: id, tokenKey: key, amount: quota, reserve: true}).apply()
}
