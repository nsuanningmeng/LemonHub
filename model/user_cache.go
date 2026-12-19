package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

const userCacheSchemaVersion = 3

type UserBase struct {
	Id             int    `json:"id"`
	SiteId         int    `json:"site_id"`
	Group          string `json:"group"`
	Email          string `json:"email"`
	Quota          int    `json:"quota"`
	Status         int    `json:"status"`
	Role           int    `json:"role"`
	Username       string `json:"username"`
	Setting        string `json:"setting"`
	AuthVersion    int64  `json:"-"`
	CacheSchema    int    `json:"-"`
	CacheExpiresAt int64  `json:"-"`
	CacheMAC       string `json:"-"`
}

// cacheMAC signs authorization metadata, including the owning site. Quota is
// updated independently by atomic accounting operations and is not signed.
func (user UserBase) cacheMAC() (string, error) {
	user.Quota = 0
	return authCacheMAC(getUserCacheKey(user.Id), struct {
		User           UserBase
		AuthVersion    int64
		CacheSchema    int
		CacheExpiresAt int64
	}{user, user.AuthVersion, user.CacheSchema, user.CacheExpiresAt})
}

func (user *UserBase) WriteContext(c *gin.Context) {
	common.SetContextKey(c, constant.ContextKeyUserGroup, user.Group)
	common.SetContextKey(c, constant.ContextKeyUserQuota, user.Quota)
	common.SetContextKey(c, constant.ContextKeyUserStatus, user.Status)
	common.SetContextKey(c, constant.ContextKeyUserEmail, user.Email)
	common.SetContextKey(c, constant.ContextKeyUserName, user.Username)
	common.SetContextKey(c, constant.ContextKeyUserSetting, user.GetSetting())
}

func (user *UserBase) GetSetting() dto.UserSetting {
	setting := dto.UserSetting{}
	if user.Setting != "" {
		err := common.Unmarshal([]byte(user.Setting), &setting)
		if err != nil {
			common.SysLog("failed to unmarshal setting: " + err.Error())
		}
	}
	return setting
}

// getUserCacheKey returns the key for user cache
func getUserCacheKey(userId int) string {
	return fmt.Sprintf("user:%d", userId)
}

func userCacheTTLSeconds() int {
	ttl := common.RedisKeyCacheSeconds()
	if ttl <= 0 {
		return 60
	}
	return ttl
}

// invalidateUserCache clears user cache
func invalidateUserCache(userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	return common.RedisDelKey(getUserCacheKey(userId))
}

// InvalidateUserCache clears a user's cached authorization snapshot for callers
// outside the model package.
func InvalidateUserCache(userId int) error {
	return invalidateUserCache(userId)
}

func populateUserCache(user User) error {
	if !common.RedisEnabled {
		return nil
	}
	return writeUserCache(user.ToBaseUser(), true)
}

func populateUserCacheUnderQuotaFence(user User, quotaFenceToken string) error {
	if !common.RedisEnabled {
		return nil
	}
	return writeUserCacheUnderQuotaFence(user.ToBaseUser(), true, quotaFenceToken)
}

func populateUserCacheAfterTaskBillingFences(user User, fenceValues []string) error {
	if !common.RedisEnabled {
		return nil
	}
	return writeUserCacheUnderTaskBillingFences(user.ToBaseUser(), true, fenceValues, true)
}

func populateUserCacheWhileTaskBillingFences(user User, fenceValues []string) error {
	if !common.RedisEnabled {
		return nil
	}
	return writeUserCacheUnderTaskBillingFences(user.ToBaseUser(), true, fenceValues, false)
}

// updateUserCache refreshes non-quota user cache fields.
// Quota is maintained by atomic quota delta paths and must not be overwritten
// by stale user snapshots from profile/settings updates.
func updateUserCache(user User) error {
	if !common.RedisEnabled {
		return nil
	}
	return writeUserCache(user.ToBaseUser(), false)
}

// GetUserCache gets complete user cache from hash
func GetUserCache(userId int) (*UserBase, error) {
	return afterQuotaSettlement(userId, "", func() (*UserBase, error) { return getUserCache(userId) })
}

func getUserCache(userId int) (*UserBase, error) {
	// Try getting from Redis first
	userCache, err := cacheGetUserBase(userId)
	if err == nil {
		return userCache, nil
	}
	if errors.Is(err, ErrQuotaCacheUnavailable) {
		// A durable commit-unknown owner (for example, a task-billing journal
		// attempt) can be reconciled on the next authenticated read even when no
		// worker remains to retry the original operation. Generic/inflight owners
		// whose outcome is not proven remain fail-closed in the resolver.
		if resolveErr := resolveUserQuotaCacheUncertainty(userId); resolveErr != nil {
			return nil, resolveErr
		}
		userCache, err = cacheGetUserBase(userId)
		if err == nil {
			return userCache, nil
		}
		if errors.Is(err, ErrQuotaCacheUnavailable) {
			return nil, err
		}
	}

	// Redis misses and read failures both fall back to the shared database. A
	// version fence newer than the database is the one exception: allowing that
	// snapshot would re-authorize a user while a restrictive update is pending.
	user, err := GetUserById(userId, false)
	if err != nil {
		return nil, err
	}
	if common.RedisEnabled {
		floor, floorErr := getUserAuthVersionFloor(userId)
		if floorErr == nil && floor > user.AuthVersion {
			return nil, ErrUserAuthCachePending
		}
		if err := populateUserCache(*user); err != nil {
			if errors.Is(err, ErrUserAuthCachePending) || errors.Is(err, ErrQuotaCacheUnavailable) {
				return nil, err
			}
			// Redis is authoritative for spendable quota. Returning the database
			// snapshot after an unverified cache fill could expose a stale-high
			// balance if a quota fence appeared after the database read.
			return nil, fmt.Errorf("%w: failed to populate user %d cache: %v", ErrQuotaCacheUnavailable, userId, err)
		}
		// Hydration preserves an existing live wallet. Return that balance
		// (and recheck the auth/settlement fences) on the first read as well.
		return cacheGetUserBase(userId)
	}
	return user.ToBaseUser(), nil
}

func cacheGetUserBase(userId int) (*UserBase, error) {
	if !common.RedisEnabled {
		return nil, fmt.Errorf("redis is not enabled")
	}
	if err := failIfUserQuotaCacheFenced(userId); err != nil {
		return nil, err
	}
	var userCache UserBase
	// Try getting from Redis first
	err := common.RedisHGetObj(getUserCacheKey(userId), &userCache)
	if err != nil {
		return nil, err
	}
	if err := failIfUserQuotaCacheFenced(userId); err != nil {
		return nil, err
	}
	if userCache.Id != userId || userCache.CacheSchema != userCacheSchemaVersion || userCache.AuthVersion <= 0 {
		return nil, fmt.Errorf("user cache schema is stale")
	}
	mac, err := userCache.cacheMAC()
	if err != nil || !validAuthCacheMAC(mac, userCache.CacheMAC, userCache.CacheExpiresAt) {
		return nil, fmt.Errorf("user cache integrity check failed")
	}
	floor, err := getUserAuthVersionFloor(userId)
	if err != nil {
		return nil, err
	}
	if floor > userCache.AuthVersion {
		return nil, ErrUserAuthCachePending
	}
	// A delayed metadata write can still carry a pre-rename group at the
	// same auth version. Reject the entire signed snapshot if it is stale.
	// GetUserCache rehydrates from SQL while preserving the live wallet.
	if userCache.Group != "" && !ratio_setting.ContainsGroupRatio(userCache.Group) {
		var current User
		if err := DB.Select("id", commonGroupCol, "auth_version").First(&current, userId).Error; err != nil {
			return nil, err
		}
		if current.Group != userCache.Group || current.AuthVersion != userCache.AuthVersion {
			return nil, ErrUserAuthCachePending
		}
	}
	return &userCache, nil
}

func failIfUserQuotaCacheFenced(userId int) error {
	fenced, err := common.RDB.Exists(context.Background(),
		getUserQuotaUncertaintyKey(userId), getTaskBillingUserQuotaFenceKey(userId)).Result()
	if err != nil {
		return fmt.Errorf("%w: user %d", ErrQuotaCacheUnavailable, userId)
	}
	if fenced != 0 {
		return errQuotaMutationPending
	}
	return nil
}

// Add atomic quota operations using hash fields.
// 通过守卫式 Lua 脚本执行：哈希不存在时直接跳过（下次读取会从数据库水合），
// 不会像裸 HINCRBY 那样创建只含 Quota 字段的残缺哈希。
func cacheIncrUserQuota(userId int, delta int64) error {
	if !common.RedisEnabled {
		return nil
	}
	result, err := cacheApplyUserQuotaDelta(userId, delta)
	if err != nil {
		return err
	}
	if result == cacheQuotaFenced {
		return fmt.Errorf("%w: user %d", ErrQuotaCacheUnavailable, userId)
	}
	return nil
}

func cacheDecrUserQuota(userId int, delta int64) error {
	return cacheIncrUserQuota(userId, -delta)
}

// syncCreditUserQuotaCache 在授信事务（充值/兑换等）提交后同步把增量补进缓存
// 余额。预扣以缓存值为准（存在期间），授信不能绕过它，否则新到账的额度在
// 缓存过期前不可用；缓存未命中无需处理，下次读取会从已提交的数据库余额水合。
func syncCreditUserQuotaCache(userId int, quota int, operation string, generation string) {
	if quota <= 0 {
		return
	}
	// A concurrent settlement may temporarily fence a committed top-up.
	// Retry only a confirmed rejection, against the original generation.
	_, err := guardedQuotaMutation(userId, "", func() (cacheQuotaResult, error) {
		return cacheApplyUserQuotaDeltaForGeneration(userId, int64(quota), generation)
	})
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to sync %s credit to user %d quota cache: %s", operation, userId, err.Error()))
	}
}

// captureUserQuotaCacheGeneration identifies the live balance before a DB-first
// credit. A hash hydrated after the commit already includes that credit, so only
// this generation may receive the subsequent delta. Missing/unavailable caches
// may temporarily stay stale-low; they must never receive an unproven credit.
func captureUserQuotaCacheGeneration(userId int) string {
	return captureQuotaCacheGeneration(getUserCacheKey(userId), "Quota", userId)
}

func captureQuotaCacheGeneration(cacheKey string, quotaField string, id int) string {
	if !common.RedisEnabled {
		return ""
	}
	const script = `
if redis.call('HGET', KEYS[1], 'Id') ~= ARGV[1]
  or redis.call('HEXISTS', KEYS[1], ARGV[3]) == 0 then
  return ''
end
redis.call('HSETNX', KEYS[1], 'QuotaGeneration', ARGV[2])
return redis.call('HGET', KEYS[1], 'QuotaGeneration')`
	generation, err := common.RDB.Eval(context.Background(), script,
		[]string{cacheKey}, id, common.GetUUID(), quotaField).Text()
	if err != nil {
		return ""
	}
	return generation
}

func cacheApplyUserQuotaDeltaForGeneration(userId int, quota int64, generation string) (cacheQuotaResult, error) {
	if !common.RedisEnabled || generation == "" {
		return cacheQuotaMiss, nil
	}
	result, err := common.RDB.Eval(context.Background(), userQuotaDeltaScript,
		[]string{getUserCacheKey(userId), getUserQuotaUncertaintyKey(userId), getTaskBillingUserQuotaFenceKey(userId)},
		quota, userId, userCacheSchemaVersion, common.MaxWalletQuota, generation).Int()
	return quotaResultFromLua(result, err)
}

// Helper functions to get individual fields if needed
func getUserGroupCache(userId int) (string, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return "", err
	}
	return cache.Group, nil
}

func getUserQuotaCache(userId int) (int, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return 0, err
	}
	return cache.Quota, nil
}

func getUserNameCache(userId int) (string, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return "", err
	}
	return cache.Username, nil
}

func getUserSettingCache(userId int) (dto.UserSetting, error) {
	cache, err := GetUserCache(userId)
	if err != nil {
		return dto.UserSetting{}, err
	}
	return cache.GetSetting(), nil
}

// RefreshUserGroupCache publishes current signed metadata after a group change.
func RefreshUserGroupCache(userId int) error {
	return PublishUserAuthCache(userId)
}

// GetUserLanguage returns the user's language preference from cache
// Uses the existing GetUserCache mechanism for efficiency
func GetUserLanguage(userId int) string {
	userCache, err := GetUserCache(userId)
	if err != nil {
		return ""
	}
	return userCache.GetSetting().Language
}
