package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/sync/singleflight"
)

// Set only for an explicit preflight rejection, never for an unknown Redis
// acknowledgement or an unresolved SQL outcome.
var errQuotaMutationPending = fmt.Errorf("%w: quota settlement in progress", ErrQuotaCacheUnavailable)

// Preserve the balance while a debit waits for its SQL row lock, then again
// while the owner is settling. Never change signed metadata or owner expiry.
const settlementBalanceTTLLua = `
redis.replicate_commands()
local function keepBalanceAlive(key)
  local ttl = redis.call('PTTL', key)
  if ttl >= 0 and ttl < 10000 then redis.call('PEXPIRE', key, 10000) end
end
`

// Task operations refresh balances from SQL, while response settlements
// preserve the live hash and apply only their own deltas. They cannot share
// a fence. A known peer may finish during a short backoff. Never replay a
// command after an unknown acknowledgement, or release an existing owner.
func registerBillingFence(key, owner, cacheKey, generation string) (bool, error) {
	keys := []string{key}
	allowed, peer := "inflight:task-billing-operation|", subscriptionBillingFencePrefix
	if cacheKey != "" {
		keys = append(keys, cacheKey)
		allowed, peer = peer, allowed
	}
	const register = settlementBalanceTTLLua + `
-- Apply the cap only to additions. Existing tasks must be able to resume
-- even in a legacy set of 65 owners, subject to the same peer checks.
local count = redis.call('SCARD', KEYS[1])
if count > 65 or (count >= 64 and redis.call('SISMEMBER', KEYS[1], ARGV[1]) == 0) then return -1 end
for _, member in ipairs(redis.call('SMEMBERS', KEYS[1])) do
  if string.sub(member, 1, string.len(ARGV[3])) ~= ARGV[3] then
    if string.sub(member, 1, string.len(ARGV[4])) == ARGV[4] then return -2 end
    return -1
  end
end
if KEYS[2] then
  if redis.call('HGET', KEYS[2], 'QuotaGeneration') ~= ARGV[2] then return 0 end
  keepBalanceAlive(KEYS[2])
end
return redis.call('SADD', KEYS[1], ARGV[1])`
	deadline := time.Now().Add(100 * time.Millisecond)
	for delay := time.Millisecond; ; delay *= 2 {
		added, err := common.RDB.Eval(context.Background(), register, keys, owner, generation, allowed, peer).Int()
		if err != nil {
			return false, err
		}
		if added >= 0 {
			return added == 1, nil
		}
		if added != -2 || delay > 32*time.Millisecond || time.Until(deadline) < delay {
			return false, errQuotaMutationPending
		}
		time.Sleep(delay)
	}
}

// Wait for live settlements. A missing balance hash is eligible for locked
// recovery only when all owners are response settlements. Previous releases
// admitted a 65th owner; keep that boundary readable during upgrades.
const quotaSettlementState = `
if redis.call('EXISTS', KEYS[3]) == 1 then return -1 end
local count = redis.call('SCARD', KEYS[1])
if count == 0 then return 0 end
if count > 65 then return -1 end
for _, owner in ipairs(redis.call('SMEMBERS', KEYS[1])) do
  if string.sub(owner, 1, string.len(ARGV[1])) ~= ARGV[1] then return -1 end
end
if redis.call('EXISTS', KEYS[2]) == 0 then return 2 end
return 1`

// Share only the locked refresh, never the caller's read or debit.
var settlementRecoveries singleflight.Group

// Retry the entire guarded read, discarding any snapshot taken across a
// settlement. The uncontended path adds no Redis commands, deadlines or sleeps.
func afterQuotaSettlement[T any](userID int, tokenKey string, read func() (T, error)) (T, error) {
	value, err := read()
	if !errors.Is(err, errQuotaMutationPending) || !common.RedisEnabled {
		return value, err
	}
	var keys []string
	if userID > 0 {
		keys = []string{getTaskBillingUserQuotaFenceKey(userID), getUserCacheKey(userID), getUserQuotaUncertaintyKey(userID)}
	} else if tokenKey != "" {
		keys = []string{getTaskBillingTokenQuotaFenceKey(tokenKey), getTokenCacheKey(tokenKey), getTokenCacheFenceKey(tokenKey)}
	} else {
		return value, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	for i := 0; i <= 6; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return value, err
			case <-time.After(time.Millisecond << (i - 1)):
			}
		}
		state, readErr := common.RDB.Eval(ctx, quotaSettlementState, keys, subscriptionBillingFencePrefix).Int()
		if readErr != nil || state < 0 {
			return value, err
		}
		if state == 2 {
			_, recoverErr, _ := settlementRecoveries.Do(keys[0], func() (any, error) {
				return nil, recoverExpiredSettlement(userID, tokenKey, keys[0])
			})
			if recoverErr != nil {
				// Another node may have won publication. The 100ms wait
				// budget can have expired while waiting for the SQL lock.
				checkCtx, stop := context.WithTimeout(context.Background(), time.Second)
				remaining, checkErr := common.RDB.Exists(checkCtx, keys[0], keys[2]).Result()
				stop()
				if checkErr != nil || remaining != 0 {
					return value, recoverErr
				}
			}
			return read()
		}
		if state == 0 {
			value, err = read()
			if !errors.Is(err, errQuotaMutationPending) {
				return value, err
			}
		}
	}
	return value, err
}

// The quota Lua scripts return -2 before their first write. A caller that
// staged SQL first must confirm rollback before returning this rejection.
func guardedQuotaMutation(userID int, tokenKey string, mutate func() (cacheQuotaResult, error)) (cacheQuotaResult, error) {
	return afterQuotaSettlement(userID, tokenKey, func() (cacheQuotaResult, error) {
		result, err := mutate()
		if err == nil && result == cacheQuotaFenced {
			return result, errQuotaMutationPending
		}
		return result, err
	})
}
