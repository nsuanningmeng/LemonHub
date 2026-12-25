package model

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func (token Token) cacheMAC() (string, error) {
	key := getTokenCacheKey(token.Key)
	token.Key = ""
	token.RemainQuota, token.UsedQuota, token.AccessedTime = 0, 0, 0
	if token.AllowIps != nil && *token.AllowIps == "" {
		token.AllowIps = nil
	}
	return authCacheMAC(key, struct {
		Token          Token
		AutoGroups     string
		CacheExpiresAt int64
	}{token, token.AutoGroups, token.CacheExpiresAt})
}

func getTokenCacheKey(key string) string {
	return fmt.Sprintf("token:%s", common.GenerateHMAC(key))
}

func getTokenCacheFenceKey(key string) string {
	return fmt.Sprintf("token:fence:%s", common.GenerateHMAC(key))
}

func tokenCacheTTLSeconds() int {
	ttl := common.RedisKeyCacheSeconds()
	if ttl <= 0 {
		return 60
	}
	return ttl
}

// tokenCacheFenceSeconds must outlive a token mutation's database write plus
// any in-flight reader's DB-read-to-cache-init gap. The fence is not deleted
// after commit; it expires naturally so a reader holding a pre-mutation
// snapshot cannot publish it right after the mutation cleared the cache.
// While the fence exists readers simply serve the database without caching.
const tokenCacheFenceSeconds = 10
const tokenCacheSnapshotExpired = -1
const tokenCacheEditRecoveryNeeded = -2
const tokenCacheEditInProgress = -3
const tokenCacheQuotaFenced = -4

// A group rename accepts a fresh snapshot immediately, but a reader
// holding the old group list must not initialize it. Ordinary mutation fences
// (value "1") still reject every snapshot. ARGV[1] is always the token ID.
const tokenGroupFenceLua = `
local function groupFence(group, auto)
  return 'rename:' .. redis.sha1hex(ARGV[1] .. ':' .. #group .. ':' .. group .. auto)
end
local fence = redis.call('GET', KEYS[2])
`

// invalidateTokenCacheForMutation is called before a token metadata mutation
// writes to the database: it raises the fence and drops the cached hash so no
// reader can act on (or re-publish) the pre-mutation state.
func invalidateTokenCacheForMutation(key string) error {
	if !common.RedisEnabled || key == "" {
		return nil
	}
	if err := resolveTaskBillingTokenQuotaFences(key, 0); err != nil {
		return err
	}
	ctx := context.Background()
	// A concurrent two-phase editor owns its fence until its SQL outcome.
	const script = `local guard = redis.call('GET', KEYS[1]) or ''
if string.sub(guard, 1, 5) ~= 'edit:' then redis.call('SET', KEYS[1], '1', 'EX', ARGV[1]) end
return redis.call('DEL', KEYS[2])`
	return common.RDB.Eval(ctx, script, []string{getTokenCacheFenceKey(key), getTokenCacheKey(key)}, tokenCacheFenceSeconds).Err()
}

// The edit marker lasts until the transaction completes. A short TTL alone
// would permit a delayed commit to overwrite a key whose quota was reserved
// from a refilled cache. Only the owning transaction or a reader that has
// subsequently acquired the same SQL row lock may release this marker.
func updateTokenMetadata(ctx context.Context, edit func(*gorm.DB, func(*Token) error) error) error {
	txCtx := ctx
	if common.RedisEnabled {
		var cancel context.CancelFunc
		txCtx, cancel = context.WithTimeout(ctx, time.Duration(tokenCacheFenceSeconds)*time.Second/2)
		defer cancel()
	}
	var fencedKey, marker string
	err := DB.WithContext(txCtx).Transaction(func(tx *gorm.DB) error {
		return edit(tx, func(previous *Token) error {
			if !common.RedisEnabled {
				return nil
			}
			var err error
			marker, err = fenceTokenUpdate(txCtx, previous)
			if err == nil {
				fencedKey = previous.Key
			}
			return err
		})
	})
	// A driver error can precede the server's final commit/rollback outcome.
	// Leave the marker for a new SQL lock holder to recover in that case.
	if fencedKey != "" && err == nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if releaseErr := releaseTokenEditFence(cleanup, fencedKey, marker); releaseErr != nil {
			return ErrTokenUpdateCacheUnconfirmed
		}
	}
	return err
}

// The caller holds the token row lock. A precharge may leave a
// conservative debit after an uncertain outcome. Compare decimal strings
// to retain full-width quota counters and preserve any in-flight reservation.
func fenceTokenUpdate(ctx context.Context, previous *Token) (string, error) {
	if previous.Key == "" {
		return "", ErrQuotaCacheUnavailable
	}
	const script = `redis.replicate_commands()
if redis.call('EXISTS', KEYS[1]) == 1 then return '' end
if redis.call('EXISTS', KEYS[3]) == 1 then
  local balance = redis.call('HMGET', KEYS[3], 'Id', 'RemainQuota', 'UsedQuota')
  if balance[1] ~= ARGV[1] or balance[2] ~= ARGV[2] or balance[3] ~= ARGV[3] then return '' end
end
local marker = 'edit:' .. redis.call('TIME')[1] .. ':' .. ARGV[4]
redis.call('SET', KEYS[2], marker)
redis.call('DEL', KEYS[3])
return marker`
	key := previous.Key
	marker, err := common.RDB.Eval(ctx, script, []string{getTaskBillingTokenQuotaFenceKey(key), getTokenCacheFenceKey(key), getTokenCacheKey(key)}, previous.Id, previous.RemainQuota, previous.UsedQuota, common.GetUUID()).Text()
	if err != nil || marker == "" {
		return "", ErrQuotaCacheUnavailable
	}
	return marker, nil
}

// Leave the short fence so readers that already hold a pre-commit SQL
// snapshot cannot publish it. A superseded owner never touches the new hash.
func releaseTokenEditFence(ctx context.Context, key, marker string) error {
	const script = `if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('SET', KEYS[1], '1', 'EX', ARGV[2])
end
return 1`
	return common.RDB.Eval(ctx, script, []string{getTokenCacheFenceKey(key)}, marker, tokenCacheFenceSeconds).Err()
}

// Recover a marker left by a process that stopped before publishing its SQL
// outcome. Take the token writer lock before releasing the exact marker
// observed. Only an existing token whose cache reports a stale edit gets here.
func recoverTokenEditFence(token *Token) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	marker, err := common.RDB.Get(ctx, getTokenCacheFenceKey(token.Key)).Result()
	if err != nil || !strings.HasPrefix(marker, "edit:") {
		return ErrQuotaCacheUnavailable
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := tx.Model(&Token{}).Where("id = ?", token.Id)
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := query.Session(&gorm.Session{}).UpdateColumn("status", gorm.Expr("status")).Error; err != nil {
				return err
			}
		}
		var current Token
		if err := lockForUpdate(query).Select("id", commonKeyCol).Take(&current).Error; err != nil {
			return err
		}
		if current.Key != token.Key {
			return ErrQuotaCacheUnavailable
		}
		return releaseTokenEditFence(ctx, token.Key, marker)
	})
}

// cacheInitToken initializes or repairs signed database metadata under the
// existing mutation/ledger fences. Live quota counters and their generation
// survive repairs: a database snapshot may predate an in-flight debit.
// Negative results reject snapshots during an edit or after a delayed read.
// Zero denotes an ordinary cache fill fence, 1 a new hash, and 2 an existing hash.
func cacheInitToken(token Token, snapshotAt time.Time) (int, error) {
	return cacheInitTokenContext(context.Background(), token, snapshotAt)
}

func cacheInitTokenContext(ctx context.Context, token Token, snapshotAt time.Time) (int, error) {
	if !common.RedisEnabled {
		return 0, nil
	}
	allowIps := ""
	if token.AllowIps != nil {
		allowIps = *token.AllowIps
	}
	cacheKey := getTokenCacheKey(token.Key)
	var existing Token
	readErr := common.RedisHGetObj(cacheKey, &existing)
	if readErr != nil {
		existing.CacheMAC, _ = common.RDB.HGet(context.Background(), cacheKey, "CacheMAC").Result()
	}
	existing.Key = token.Key
	existingMAC, macErr := existing.cacheMAC()
	repair := readErr != nil || macErr != nil || !validAuthCacheMAC(existingMAC, existing.CacheMAC, existing.CacheExpiresAt)
	token.CacheExpiresAt = time.Now().Add(time.Duration(tokenCacheTTLSeconds()) * time.Second).UnixMilli()
	mac, err := token.cacheMAC()
	if err != nil {
		return 0, err
	}
	const script = `
redis.replicate_commands()
local now = redis.call('TIME')
local snapshot_age = tonumber(now[1]) * 1000000 + tonumber(now[2]) - tonumber(ARGV[24])
if snapshot_age < 0 or snapshot_age >= tonumber(ARGV[25]) then return -1 end
` + tokenGroupFenceLua + `
if fence and fence ~= groupFence(ARGV[12], ARGV[14]) then
  -- Zero lets GetTokenByKey serve the SQL snapshot without caching it.
  -- A pre-rename group is stale for both uses.
  if string.sub(fence, 1, 7) == 'rename:' then return -1 end
  local since = tonumber(string.match(fence, '^edit:(%d+):') or '')
  if since then
    local age = (tonumber(now[1]) - since) * 1000000
    if age < 0 or age >= tonumber(ARGV[25]) then return -2 end
    return -3
  end
  return 0
end
if redis.call('EXISTS', KEYS[3]) == 1 then return -4 end
local exists = redis.call('EXISTS', KEYS[1])
if exists == 1 and (ARGV[22] ~= 'true' or (redis.call('HGET', KEYS[1], 'CacheMAC') or '') ~= ARGV[23]) then
  redis.call('EXPIRE', KEYS[1], ARGV[17])
  return 2
end
redis.call('HDEL', KEYS[1], 'DeletedAt')
redis.call('HSET', KEYS[1],
  'Id', ARGV[1], 'UserId', ARGV[2], 'Status', ARGV[3], 'Name', ARGV[4],
  'CreatedTime', ARGV[5], 'ExpiredTime', ARGV[7],
  'UnlimitedQuota', ARGV[8], 'ModelLimitsEnabled', ARGV[9], 'ModelLimits', ARGV[10],
  'AllowIps', ARGV[11], 'Group', ARGV[12], 'CrossGroupRetry', ARGV[13],
  'AutoGroups', ARGV[14], 'SiteId', ARGV[19], 'CacheExpiresAt', ARGV[20], 'CacheMAC', ARGV[21])
redis.call('HSETNX', KEYS[1], 'AccessedTime', ARGV[6])
redis.call('HSETNX', KEYS[1], 'RemainQuota', ARGV[15])
redis.call('HSETNX', KEYS[1], 'UsedQuota', ARGV[16])
redis.call('HSETNX', KEYS[1], 'QuotaGeneration', ARGV[18])
redis.call('EXPIRE', KEYS[1], ARGV[17])
if exists == 1 then return 2 end
return 1`

	return common.RDB.Eval(ctx, script, []string{
		cacheKey, getTokenCacheFenceKey(token.Key), getTaskBillingTokenQuotaFenceKey(token.Key),
	},
		token.Id, token.UserId, token.Status, token.Name,
		token.CreatedTime, token.AccessedTime, token.ExpiredTime,
		strconv.FormatBool(token.UnlimitedQuota), strconv.FormatBool(token.ModelLimitsEnabled),
		token.ModelLimits, allowIps, token.Group, strconv.FormatBool(token.CrossGroupRetry),
		token.AutoGroups, token.RemainQuota, token.UsedQuota,
		tokenCacheTTLSeconds(), common.GetUUID(), token.SiteId, token.CacheExpiresAt, mac, strconv.FormatBool(repair), existing.CacheMAC,
		snapshotAt.UnixMicro(), tokenCacheFenceSeconds*1000000,
	).Int()
}

// populateTokenCacheAfterTaskBillingFences publishes one fresh database
// snapshot and releases exactly the task-billing attempts that authorized it.
// The membership check, hash write, and set deletion are one Redis operation,
// so a concurrently arriving unknown attempt either wins before this script
// (and blocks it) or wins afterwards (and removes the just-written hash).
func populateTokenCacheAfterTaskBillingFences(token Token, fenceValues []string) (bool, error) {
	return populateTokenCacheWithTaskBillingFences(context.Background(), token, fenceValues, releaseQuotaFences)
}

func populateTokenCacheWhileTaskBillingFences(token Token, fenceValues []string) (bool, error) {
	return populateTokenCacheWithTaskBillingFences(context.Background(), token, fenceValues, keepQuotaFences)
}

func populateTokenCacheWithTaskBillingFences(ctx context.Context, token Token, fenceValues []string, action quotaFenceAction) (bool, error) {
	if !common.RedisEnabled || token.Key == "" || len(fenceValues) == 0 {
		return false, nil
	}
	allowIps := ""
	if token.AllowIps != nil {
		allowIps = *token.AllowIps
	}
	token.CacheExpiresAt = time.Now().Add(time.Duration(tokenCacheTTLSeconds()) * time.Second).UnixMilli()
	mac, err := token.cacheMAC()
	if err != nil {
		return false, err
	}
	const script = tokenGroupFenceLua + `
if fence and fence ~= groupFence(ARGV[12], ARGV[14]) then
  return -1
end
if redis.call('SCARD', KEYS[3]) ~= tonumber(ARGV[18]) then
  return 0
end
for i = 1, tonumber(ARGV[18]) do
  if redis.call('SISMEMBER', KEYS[3], ARGV[19 + i]) == 0 then
    return 0
  end
end
if ARGV[19] == 'recover' and (fence or redis.call('EXISTS', KEYS[1]) == 1) then
  return 0
end
if ARGV[19] == 'keep'
  and redis.call('EXISTS', KEYS[1]) == 1
  and redis.call('HEXISTS', KEYS[1], 'Id') == 1
  and redis.call('HEXISTS', KEYS[1], 'RemainQuota') == 1
  and redis.call('HEXISTS', KEYS[1], 'UsedQuota') == 1 then
  redis.call('EXPIRE', KEYS[1], ARGV[17])
  return 2
end
redis.call('HDEL', KEYS[1], 'DeletedAt')
redis.call('HSET', KEYS[1],
  'Id', ARGV[1], 'UserId', ARGV[2], 'Status', ARGV[3], 'Name', ARGV[4],
  'CreatedTime', ARGV[5], 'AccessedTime', ARGV[6], 'ExpiredTime', ARGV[7],
  'UnlimitedQuota', ARGV[8], 'ModelLimitsEnabled', ARGV[9], 'ModelLimits', ARGV[10],
  'AllowIps', ARGV[11], 'Group', ARGV[12], 'CrossGroupRetry', ARGV[13],
  'AutoGroups', ARGV[14], 'RemainQuota', ARGV[15], 'UsedQuota', ARGV[16],
  'QuotaGeneration', ARGV[20 + tonumber(ARGV[18])],
  'SiteId', ARGV[21 + tonumber(ARGV[18])],
  'CacheExpiresAt', ARGV[22 + tonumber(ARGV[18])], 'CacheMAC', ARGV[23 + tonumber(ARGV[18])])
redis.call('EXPIRE', KEYS[1], ARGV[17])
if ARGV[19] == 'release' or ARGV[19] == 'recover' then
  redis.call('DEL', KEYS[3])
end
return 1`
	args := []interface{}{
		token.Id, token.UserId, token.Status, token.Name,
		token.CreatedTime, token.AccessedTime, token.ExpiredTime,
		strconv.FormatBool(token.UnlimitedQuota), strconv.FormatBool(token.ModelLimitsEnabled),
		token.ModelLimits, allowIps, token.Group, strconv.FormatBool(token.CrossGroupRetry),
		token.AutoGroups, token.RemainQuota, token.UsedQuota,
		tokenCacheTTLSeconds(), len(fenceValues), string(action),
	}
	for _, fenceValue := range fenceValues {
		args = append(args, fenceValue)
	}
	args = append(args, common.GetUUID(), token.SiteId, token.CacheExpiresAt, mac)
	result, err := common.RDB.Eval(ctx, script, []string{
		getTokenCacheKey(token.Key), getTokenCacheFenceKey(token.Key), getTaskBillingTokenQuotaFenceKey(token.Key),
	}, args...).Int()
	if err != nil {
		return false, err
	}
	if result != 1 && result != 2 {
		return false, fmt.Errorf("%w: token %d task billing reconciliation changed", ErrQuotaCacheUnavailable, token.Id)
	}
	return true, nil
}

// cacheGetTokenByKey 从缓存读取 token；不完整的哈希（如仅有配额字段）会被拒绝。
func cacheGetTokenByKey(key string) (*Token, error) {
	if ContainsMCPAuthSecret(key) {
		return nil, ErrTokenInvalid
	}
	if !common.RedisEnabled {
		return nil, fmt.Errorf("redis is not enabled")
	}
	if err := failIfTaskBillingTokenQuotaFenced(key); err != nil {
		return nil, err
	}
	var token Token
	if err := common.RedisHGetObj(getTokenCacheKey(key), &token); err != nil {
		return nil, err
	}
	if err := failIfTaskBillingTokenQuotaFenced(key); err != nil {
		return nil, err
	}
	if token.Id <= 0 {
		return nil, fmt.Errorf("token cache is incomplete")
	}
	token.Key = key
	mac, err := token.cacheMAC()
	if err != nil || !validAuthCacheMAC(mac, token.CacheMAC, token.CacheExpiresAt) {
		return nil, fmt.Errorf("token cache integrity check failed")
	}
	return &token, nil
}

func failIfTaskBillingTokenQuotaFenced(key string) error {
	if !common.RedisEnabled || key == "" {
		return nil
	}
	fenced, err := common.RDB.Exists(context.Background(), getTaskBillingTokenQuotaFenceKey(key)).Result()
	if err != nil {
		return fmt.Errorf("%w: token quota fence read failed", ErrQuotaCacheUnavailable)
	}
	if fenced != 0 {
		return errQuotaMutationPending
	}
	return nil
}
