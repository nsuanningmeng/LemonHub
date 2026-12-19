package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Set only for an explicit preflight rejection, never for an unknown Redis
// acknowledgement. SQL writes and generation capture stay outside retries.
var errQuotaMutationPending = fmt.Errorf("%w: quota settlement in progress", ErrQuotaCacheUnavailable)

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
	const register = `
redis.replicate_commands()
if redis.call('SCARD', KEYS[1]) > 64 then return -1 end
for _, member in ipairs(redis.call('SMEMBERS', KEYS[1])) do
  if string.sub(member, 1, string.len(ARGV[3])) ~= ARGV[3] then
    if string.sub(member, 1, string.len(ARGV[4])) == ARGV[4] then return -2 end
    return -1
  end
end
if KEYS[2] then
  if redis.call('HGET', KEYS[2], 'QuotaGeneration') ~= ARGV[2] then return 0 end
  local ttl = redis.call('PTTL', KEYS[2])
  if ttl >= 0 and ttl < 10000 then redis.call('PEXPIRE', KEYS[2], 10000) end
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

// Ordinary spending waits only for the live, additive settlement owners.
// A missing marker means its owner already finished. Never clear a marker,
// reload from SQL, or wait on unrelated task or commit-uncertainty owners.
const quotaSettlementState = `
if KEYS[2] and redis.call('EXISTS', KEYS[2]) == 1 then return -1 end
local count = redis.call('SCARD', KEYS[1])
if count == 0 then return 0 end
if count > 64 then return -1 end
for _, owner in ipairs(redis.call('SMEMBERS', KEYS[1])) do
  if string.sub(owner, 1, string.len(ARGV[1])) ~= ARGV[1] then return -1 end
end
return 1`

// Retry the entire guarded read, discarding any snapshot taken across a
// settlement. The uncontended path adds no Redis commands, deadlines or sleeps.
func afterQuotaSettlement[T any](userID int, tokenKey string, read func() (T, error)) (T, error) {
	value, err := read()
	if !errors.Is(err, errQuotaMutationPending) || !common.RedisEnabled {
		return value, err
	}
	var keys []string
	if userID > 0 {
		keys = []string{getTaskBillingUserQuotaFenceKey(userID), getUserQuotaUncertaintyKey(userID)}
	} else if tokenKey != "" {
		keys = []string{getTaskBillingTokenQuotaFenceKey(tokenKey)}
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
		if state == 0 {
			value, err = read()
			if !errors.Is(err, errQuotaMutationPending) {
				return value, err
			}
		}
	}
	return value, err
}

// The quota Lua scripts return -2 before their first write. No retry is
// permitted after any Redis error, a database write, or an uncertain command.
func guardedQuotaMutation(userID int, tokenKey string, mutate func() (cacheQuotaResult, error)) (cacheQuotaResult, error) {
	return afterQuotaSettlement(userID, tokenKey, func() (cacheQuotaResult, error) {
		result, err := mutate()
		if err == nil && result == cacheQuotaFenced {
			return result, errQuotaMutationPending
		}
		return result, err
	})
}

func debitUserQuotaCache(id, amount int, reserve bool) (cacheQuotaResult, error) {
	return guardedQuotaMutation(id, "", func() (cacheQuotaResult, error) {
		if err := resolveUserQuotaCacheUncertainty(id); err != nil {
			return cacheQuotaFenced, err
		}
		if reserve {
			return cacheTryReserveUserQuota(id, int64(amount))
		}
		return cacheApplyUserQuotaDelta(id, -int64(amount))
	})
}

func debitTokenQuotaCache(id int, key string, amount int, reserve bool) (cacheQuotaResult, error) {
	return guardedQuotaMutation(0, key, func() (cacheQuotaResult, error) {
		if err := resolveTaskBillingTokenQuotaFences(key, id); err != nil {
			return cacheQuotaFenced, err
		}
		if reserve {
			return cacheTryReserveTokenQuota(id, key, int64(amount))
		}
		return cacheApplyTokenQuotaDelta(id, key, -int64(amount))
	})
}
