package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

// User auth cache fencing uses three Redis keys per user: the cached user
// hash, a short-lived pending fence published before a restrictive database
// transaction, and a monotonic committed version floor published after
// commit. Cache writes below either floor are rejected, readers below the
// effective floor fall back to the database, and the pending fence outlives
// every user-hash TTL so a rolled-back transaction heals without allowing a
// stale snapshot to re-authorize the user.

var ErrUserAuthCachePending = errors.New("user authentication state update is pending")

var ErrUserAuthVersionConflict = errors.New("user authentication version update conflicted")

func getUserAuthFenceKey(userId int) string {
	return fmt.Sprintf("auth:user:fence:%d", userId)
}

func getUserAuthVersionKey(userId int) string {
	return fmt.Sprintf("auth:user:version:%d", userId)
}

// A pending fence only covers the interval between publishing the next
// version and the surrounding database transaction reaching a decision. Its
// TTL must outlive every user hash that could have been populated before the
// fence, while still allowing an automatically rolled-back transaction to
// recover without an operator repairing Redis.
func userAuthFenceTTLSeconds() int {
	cacheTTL := userCacheTTLSeconds()
	extra := cacheTTL
	if extra < 60 {
		extra = 60
	}
	return cacheTTL + extra
}

func writeUserCache(user *UserBase, includeQuota bool) error {
	return writeUserCacheUnderQuotaFence(user, includeQuota, "")
}

func writeUserCacheUnderQuotaFence(user *UserBase, includeQuota bool, quotaFenceToken string) error {
	return writeUserCacheWithTaskBillingFences(context.Background(), user, includeQuota, quotaFenceToken, nil)
}

func writeUserCacheUnderTaskBillingFences(
	user *UserBase,
	includeQuota bool,
	fenceValues []string,
	releaseTaskFences bool,
) error {
	return writeUserCacheWithTaskBillingFences(context.Background(), user, includeQuota, "", fenceValues, releaseTaskFences)
}

func writeUserCacheWithTaskBillingFences(
	ctx context.Context,
	user *UserBase,
	includeQuota bool,
	quotaFenceToken string,
	fenceValues []string,
	releaseTaskFences ...bool,
) error {
	if user == nil || user.Id <= 0 || !common.RedisEnabled {
		return nil
	}
	user.CacheSchema = userCacheSchemaVersion
	if user.AuthVersion <= 0 {
		return fmt.Errorf("invalid user auth version")
	}
	includeQuotaArg := "0"
	if includeQuota {
		includeQuotaArg = "1"
	}
	ttl := userCacheTTLSeconds()
	user.CacheExpiresAt = time.Now().Add(time.Duration(ttl) * time.Second).UnixMilli()
	mac, err := user.cacheMAC()
	if err != nil {
		return err
	}
	const script = `
local incoming = tonumber(ARGV[1])
local pending = tonumber(redis.call('GET', KEYS[2]) or '0')
local committed = tonumber(redis.call('GET', KEYS[3]) or '0')
local current = tonumber(redis.call('HGET', KEYS[1], 'AuthVersion') or '0')
local quota_fence = redis.call('GET', KEYS[4])
local task_fence_count = tonumber(ARGV[15])
if ARGV[11] == '1' and quota_fence and quota_fence ~= ARGV[14] then
  return -1
end
if task_fence_count == 0 then
  if redis.call('EXISTS', KEYS[5]) == 1 then
    return -1
  end
else
  if redis.call('SCARD', KEYS[5]) ~= task_fence_count then
    return -1
  end
  for i = 1, task_fence_count do
    if redis.call('SISMEMBER', KEYS[5], ARGV[16 + i]) == 0 then
      return -1
    end
  end
end
if pending > incoming or committed > incoming or current > incoming then
  return 0
end
if committed < incoming then
  redis.call('SET', KEYS[3], ARGV[1])
end
if pending > 0 and pending <= incoming then
  redis.call('DEL', KEYS[2])
end
if ARGV[11] == '0' and redis.call('EXISTS', KEYS[1]) == 0 then
  return 1
end
redis.call('HSET', KEYS[1],
  'Id', ARGV[2], 'Group', ARGV[3], 'Email', ARGV[4],
  'Status', ARGV[5], 'Role', ARGV[6], 'Username', ARGV[7],
  'Setting', ARGV[8], 'SiteId', ARGV[9],
  'AuthVersion', ARGV[1], 'CacheSchema', ARGV[10],
  'CacheExpiresAt', ARGV[18 + task_fence_count], 'CacheMAC', ARGV[19 + task_fence_count])
if ARGV[11] == '1' and redis.call('HEXISTS', KEYS[1], 'Quota') == 0 then
  redis.call('HSET', KEYS[1], 'Quota', ARGV[12])
  redis.call('HSET', KEYS[1], 'QuotaGeneration', ARGV[17 + task_fence_count])
end
redis.call('EXPIRE', KEYS[1], ARGV[13])
if task_fence_count > 0 and ARGV[16] == '1' then
  redis.call('DEL', KEYS[5])
end
return 1`
	releaseTaskFencesArg := "0"
	if len(releaseTaskFences) > 0 && releaseTaskFences[0] {
		releaseTaskFencesArg = "1"
	}
	args := []interface{}{
		user.AuthVersion, user.Id, user.Group, user.Email, user.Status, user.Role,
		user.Username, user.Setting, user.SiteId, user.CacheSchema, includeQuotaArg, user.Quota, ttl, quotaFenceToken,
		len(fenceValues),
		releaseTaskFencesArg,
	}
	for _, fenceValue := range fenceValues {
		args = append(args, fenceValue)
	}
	args = append(args, common.GetUUID(), user.CacheExpiresAt, mac)
	result, err := common.RDB.Eval(ctx, script,
		[]string{
			getUserCacheKey(user.Id), getUserAuthFenceKey(user.Id), getUserAuthVersionKey(user.Id),
			getUserQuotaUncertaintyKey(user.Id), getTaskBillingUserQuotaFenceKey(user.Id),
		}, args...).Int()
	if err != nil {
		return err
	}
	if result == -1 {
		return fmt.Errorf("%w: user %d quota mutation in progress", ErrQuotaCacheUnavailable, user.Id)
	}
	if result == 0 {
		return ErrUserAuthCachePending
	}
	return nil
}

func getUserAuthVersionFloor(userId int) (int64, error) {
	return getUserAuthVersionFloorContext(context.Background(), userId)
}

func getUserAuthVersionFloorContext(ctx context.Context, userId int) (int64, error) {
	if !common.RedisEnabled {
		return 0, nil
	}
	values, err := common.RDB.MGet(ctx, getUserAuthFenceKey(userId), getUserAuthVersionKey(userId)).Result()
	if err != nil {
		return 0, err
	}
	var floor int64
	for _, value := range values {
		if value == nil {
			continue
		}
		parsed, err := strconv.ParseInt(fmt.Sprint(value), 10, 64)
		if err != nil {
			return 0, err
		}
		if parsed > floor {
			floor = parsed
		}
	}
	return floor, nil
}

// SetUserAuthVersionFence publishes a fail-closed version before a restrictive
// database update. Pending fences expire only after every pre-existing user
// hash must have expired; a committed update is promoted separately to a
// permanent monotonic version floor.
func SetUserAuthVersionFence(userId int, authVersion int64) error {
	return setUserAuthVersionFence(context.Background(), userId, authVersion)
}

func setUserAuthVersionFence(ctx context.Context, userId int, authVersion int64) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 || authVersion <= 0 {
		return fmt.Errorf("invalid user auth fence")
	}
	const script = `
local current = tonumber(redis.call('GET', KEYS[1]) or '0')
local incoming = tonumber(ARGV[1])
if current < incoming then
  redis.call('SET', KEYS[1], ARGV[1], 'EX', ARGV[2])
elseif current == incoming then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
elseif redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
return 1`
	return common.RDB.Eval(ctx, script, []string{getUserAuthFenceKey(userId)}, authVersion, userAuthFenceTTLSeconds()).Err()
}

// publishCommittedUserAuthVersion records the durable lower bound used to
// reject an arbitrarily delayed cache fill after a committed security change.
// It also removes this transaction's now-obsolete pending fence.
func publishCommittedUserAuthVersion(userId int, authVersion int64) error {
	return publishCommittedUserAuthVersionContext(context.Background(), userId, authVersion)
}

func publishCommittedUserAuthVersionContext(ctx context.Context, userId int, authVersion int64) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 || authVersion <= 0 {
		return fmt.Errorf("invalid committed user auth version")
	}
	const script = `
local incoming = tonumber(ARGV[1])
local committed = tonumber(redis.call('GET', KEYS[1]) or '0')
local pending = tonumber(redis.call('GET', KEYS[2]) or '0')
if committed < incoming then
  redis.call('SET', KEYS[1], ARGV[1])
end
if pending > 0 and pending <= incoming then
  redis.call('DEL', KEYS[2])
end
return 1`
	return common.RDB.Eval(ctx, script,
		[]string{getUserAuthVersionKey(userId), getUserAuthFenceKey(userId)}, authVersion,
	).Err()
}

// IncrementUserAuthVersionWithTx locks the user, publishes the next deny
// fence, then persists the version in the caller's transaction. Unscoped is
// intentional so the same fail-closed path also covers hard deletion of an
// already soft-deleted user.
func IncrementUserAuthVersionWithTx(tx *gorm.DB, userId int) (int64, error) {
	if tx == nil || userId <= 0 {
		return 0, fmt.Errorf("invalid user auth version update")
	}
	for range 3 {
		var user User
		if err := lockForUpdate(tx.Unscoped()).Select("id", "auth_version").Where("id = ?", userId).First(&user).Error; err != nil {
			return 0, err
		}
		current := user.AuthVersion
		if current < 1 {
			current = 1
		}
		next := current + 1
		if err := setUserAuthVersionFence(tx.Statement.Context, userId, next); err != nil {
			return 0, err
		}
		result := tx.Unscoped().Model(&User{}).
			Where("id = ? AND auth_version = ?", userId, user.AuthVersion).
			Update("auth_version", next)
		if result.Error != nil {
			return 0, result.Error
		}
		if result.RowsAffected == 1 {
			return next, nil
		}
	}
	return 0, ErrUserAuthVersionConflict
}

// BumpUserAuthVersion is the transaction-owning variant used by password,
// role, status and security-factor changes outside another transaction.
func BumpUserAuthVersion(userId int) (int64, error) {
	var next int64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		next, err = IncrementUserAuthVersionWithTx(tx, userId)
		return err
	}); err != nil {
		return 0, err
	}
	if err := PublishUserAuthCache(userId); err != nil {
		return next, err
	}
	return next, nil
}

// PublishUserAuthCache signs current database metadata without changing quota.
func PublishUserAuthCache(userId int) error {
	return publishUserAuthCache(DB, userId)
}

func publishUserAuthCache(db *gorm.DB, userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 {
		return fmt.Errorf("invalid user id")
	}
	// Select the fields signed by UserBase. The independently maintained
	// quota and unrelated profile data are not needed for a metadata refresh.
	ctx := db.Statement.Context
	query := db.Model(&User{}).Select("id", "site_id", "username", "group", "email", "setting", "role", "status", "auth_version").
		Where("id = ?", userId).Session(&gorm.Session{})
	var current User
	if err := query.First(&current).Error; err != nil {
		return err
	}
	// Same-version profile/group changes can race. Re-read after publishing
	// so a delayed writer repairs newer metadata that it may have replaced.
	for range 3 {
		if err := writeUserCacheWithTaskBillingFences(ctx, current.ToBaseUser(), false, "", nil); err != nil {
			return err
		}
		var verified User
		if err := query.First(&verified).Error; err != nil {
			return err
		}
		if *current.ToBaseUser() == *verified.ToBaseUser() {
			return nil
		}
		current = verified
	}
	if err := writeUserCacheWithTaskBillingFences(ctx, current.ToBaseUser(), false, "", nil); err != nil {
		return err
	}
	return fmt.Errorf("user metadata changed repeatedly during cache refresh")
}

// InitializeUserAuthVersions must run after AutoMigrate when upgrading an
// existing database. It is idempotent and portable across all supported DBs.
func InitializeUserAuthVersions() error {
	return DB.Model(&User{}).Where("auth_version IS NULL OR auth_version < ?", 1).Update("auth_version", 1).Error
}
