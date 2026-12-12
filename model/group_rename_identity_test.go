package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRenameGroupIdentitiesPreservesLiveBalancesAndSessions(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	common.SyncFrequency = 60
	user := User{Username: "group-rename", SiteId: 7, Group: "vip", Quota: 120, AuthVersion: 4}
	require.NoError(t, DB.Create(&user).Error)
	token := Token{
		UserId: user.Id, SiteId: 7, Key: "group-rename", Group: "auto",
		AutoGroups: `["svip","\u0076ip","VIP"]`, CrossGroupRetry: true,
		RemainQuota: 70, UsedQuota: 6,
	}
	require.NoError(t, DB.Create(&token).Error)
	direct := Token{UserId: user.Id, Key: "group-rename-direct", Group: "VIP,vip,svip", Status: common.TokenStatusDisabled}
	require.NoError(t, DB.Create(&direct).Error)
	require.NoError(t, populateUserCache(user))
	require.NoError(t, cacheSetTokenForTest(token))
	require.NoError(t, cacheSetTokenForTest(direct))
	key := getTokenCacheKey(token.Key)
	generation, err := common.RDB.HGet(t.Context(), key, "QuotaGeneration").Result()
	require.NoError(t, err)
	userGeneration := captureUserQuotaCacheGeneration(user.Id)
	require.NotEmpty(t, userGeneration)
	// A debit can already be visible in Redis while its database write is pending.
	require.NoError(t, cacheDecrUserQuota(user.Id, 5))
	result, err := cacheTryReserveTokenQuota(token.Id, token.Key, 5)
	require.NoError(t, err)
	require.Equal(t, cacheQuotaOK, result)

	tx := DB.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	refresh, err := renameGroupIdentities(tx, "vip", "黄金")
	require.NoError(t, err)
	before, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, token.AutoGroups, before.AutoGroups)
	require.NoError(t, tx.Commit().Error)
	require.NoError(t, refresh())
	assert.False(t, common.RDB.HExists(t.Context(), key, "CacheMAC").Val(),
		"the old signature must not be attached to changed metadata")
	expires, err := common.RDB.HGet(t.Context(), key, "CacheExpiresAt").Int64()
	require.NoError(t, err)
	assert.Equal(t, before.CacheExpiresAt, expires)

	cached, err := GetUserCache(user.Id)
	require.NoError(t, err)
	assert.Equal(t, "黄金", cached.Group)
	assert.Equal(t, user.AuthVersion, cached.AuthVersion)
	assert.Equal(t, 115, cached.Quota)
	assert.Equal(t, userGeneration, captureUserQuotaCacheGeneration(user.Id))
	cachedToken, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.JSONEq(t, `["svip","黄金","VIP"]`, cachedToken.AutoGroups)
	assert.Equal(t, "auto", cachedToken.Group)
	assert.True(t, cachedToken.CrossGroupRetry)
	assert.Equal(t, 65, cachedToken.RemainQuota)
	assert.Equal(t, 11, cachedToken.UsedQuota)
	assert.Equal(t, generation, common.RDB.HGet(t.Context(), key, "QuotaGeneration").Val())
	rehydrated, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, cachedToken, rehydrated)
	cachedDirect, err := GetTokenByKey(direct.Key, false)
	require.NoError(t, err)
	assert.Equal(t, "VIP,黄金,svip", cachedDirect.Group)
	assert.Equal(t, common.TokenStatusDisabled, cachedDirect.Status)
	assert.Empty(t, cachedDirect.AutoGroups)

	var persisted User
	require.NoError(t, DB.First(&persisted, user.Id).Error)
	assert.Equal(t, "黄金", persisted.Group)
	assert.Equal(t, user.Quota, persisted.Quota)
	assert.Equal(t, user.AuthVersion, persisted.AuthVersion)
	token.AutoGroups = `["svip","黄金","VIP"]`
	direct.Group = "VIP,黄金,svip"
	assert.Equal(t, token, getTokenFromDB(t, token.Id))
	assert.Equal(t, direct, getTokenFromDB(t, direct.Id))
}

func TestRenameGroupStaleUserReadUsesOneSignedSnapshot(t *testing.T) {
	db := setupGroupRename(t, false)
	useUserCacheMiniRedis(t)
	common.SyncFrequency = 60
	user := User{Username: "rename-stale-user", SiteId: 7, Group: "vip", Quota: 100, AuthVersion: 2, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, populateUserCache(user))
	require.NoError(t, cacheDecrUserQuota(user.Id, 30))
	require.NoError(t, RenameGroup("vip", "gold"))
	// A same-version write started before the rename and arrived after it.
	require.NoError(t, updateUserCache(user))
	// The database has since moved forward again. Never splice its new group
	// onto an older cached identity, even when its old signature is valid.
	require.NoError(t, db.Model(&user).UpdateColumns(map[string]any{
		"auth_version": 3, "status": common.UserStatusDisabled,
	}).Error)
	cached, err := GetUserCache(user.Id)
	require.NoError(t, err)
	assert.Equal(t, "gold", cached.Group)
	assert.EqualValues(t, 3, cached.AuthVersion)
	assert.Equal(t, common.UserStatusDisabled, cached.Status)
	assert.Equal(t, 70, cached.Quota)
	mac, err := cached.cacheMAC()
	require.NoError(t, err)
	assert.True(t, validAuthCacheMAC(mac, cached.CacheMAC, cached.CacheExpiresAt))
}

func TestRenameGroupRepairsTokenPermissionsOnlyFromDatabase(t *testing.T) {
	truncateTables(t)
	server := useUserCacheMiniRedis(t)
	token := Token{UserId: 1, SiteId: 5, Key: "rename-private-key", Group: "vip", RemainQuota: 100}
	require.NoError(t, DB.Create(&token).Error)
	require.NoError(t, cacheSetTokenForTest(token))
	result, err := cacheTryReserveTokenQuota(token.Id, token.Key, 30)
	require.NoError(t, err)
	require.Equal(t, cacheQuotaOK, result)
	key := getTokenCacheKey(token.Key)
	require.NoError(t, common.RDB.HSet(t.Context(), key, "SiteId", 999, "UnlimitedQuota", "true").Err())
	refresh := commitIdentityRename(t, "vip", "gold")
	require.NoError(t, refresh())
	_, err = cacheGetTokenByKey(token.Key)
	require.Error(t, err)
	repaired, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.Equal(t, token.SiteId, repaired.SiteId)
	assert.False(t, repaired.UnlimitedQuota)
	assert.Equal(t, 70, repaired.RemainQuota)
	assert.Equal(t, "gold", repaired.Group)
	for _, redisKey := range server.Keys() {
		assert.NotContains(t, redisKey, token.Key)
	}
	assert.False(t, common.RDB.HExists(t.Context(), key, "Key").Val())
	assert.NotContains(t, common.RDB.Get(t.Context(), getTokenCacheFenceKey(token.Key)).Val(), token.Key)
}

func commitIdentityRename(t *testing.T, oldName, newName string) func() error {
	t.Helper()
	var refresh func() error
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		var err error
		refresh, err = renameGroupIdentities(tx, oldName, newName)
		return err
	}))
	return refresh
}

func TestDelayedGroupRenameRefreshKeepsNewerKeySelection(t *testing.T) {
	truncateTables(t)
	server := useUserCacheMiniRedis(t)
	token := Token{UserId: 1, Key: "rename-delayed", Group: "auto", AutoGroups: `["vip","default"]`}
	require.NoError(t, DB.Create(&token).Error)
	require.NoError(t, cacheSetTokenForTest(token))
	refresh := commitIdentityRename(t, "vip", "gold")

	// The owner removes the renamed group before the rename's cache write.
	token.AutoGroups = `["default"]`
	require.NoError(t, token.Update())
	server.FastForward(time.Duration(tokenCacheFenceSeconds+1) * time.Second)
	_, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.NoError(t, refresh())
	latest, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.JSONEq(t, `["default"]`, latest.AutoGroups)
}

func TestRenameGroupRejectsStaleColdFillsWithoutBlockingNewGroups(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	stale := Token{UserId: 1, Key: "cold-rename", Group: "auto", AutoGroups: `["vip"]`, RemainQuota: 12}
	require.NoError(t, DB.Create(&stale).Error)
	mutating := Token{UserId: 1, Key: "mutating-rename", Group: "vip"}
	require.NoError(t, DB.Create(&mutating).Error)
	require.NoError(t, invalidateTokenCacheForMutation(mutating.Key))
	editing := Token{UserId: 1, Key: "editing-rename", Group: "vip"}
	require.NoError(t, DB.Create(&editing).Error)
	marker, err := fenceTokenUpdate(t.Context(), &editing)
	require.NoError(t, err)
	snapshot, err := common.RDB.Time(t.Context()).Result()
	require.NoError(t, err)

	refresh := commitIdentityRename(t, "vip", "gold")
	require.NoError(t, refresh())
	code, err := cacheInitToken(stale, snapshot)
	require.NoError(t, err)
	assert.Equal(t, tokenCacheSnapshotExpired, code, "a pre-commit Auto snapshot must not be returned or cached")
	code, err = cacheInitToken(getTokenFromDB(t, mutating.Id), snapshot)
	require.NoError(t, err)
	assert.Zero(t, code, "an ordinary mutation still blocks all snapshots")
	code, err = cacheInitToken(getTokenFromDB(t, editing.Id), snapshot)
	require.NoError(t, err)
	assert.Equal(t, tokenCacheEditInProgress, code)
	assert.Equal(t, marker, common.RDB.Get(t.Context(), getTokenCacheFenceKey(editing.Key)).Val())

	fresh, err := GetTokenByKey(stale.Key, false)
	require.NoError(t, err)
	assert.JSONEq(t, `["gold"]`, fresh.AutoGroups)
	reserved, err := TryReserveTokenQuota(stale.Id, stale.Key, 1, false)
	require.NoError(t, err)
	assert.True(t, reserved, "renamed keys must remain usable immediately")
}

func TestRenameGroupDoesNotLetStaleTaskReconciliationRestoreOldGroup(t *testing.T) {
	truncateTables(t)
	useUserCacheMiniRedis(t)
	before := Token{UserId: 1, Key: "rename-task", Group: "vip"}
	require.NoError(t, DB.Create(&before).Error)
	require.NoError(t, cacheSetTokenForTest(before))
	refresh := commitIdentityRename(t, "vip", "gold")
	require.NoError(t, refresh())

	attempt := []string{"pending-task"}
	key := getTaskBillingTokenQuotaFenceKey(before.Key)
	require.NoError(t, common.RDB.SAdd(t.Context(), key, attempt[0]).Err())
	_, err := populateTokenCacheAfterTaskBillingFences(before, attempt)
	require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	_, err = cacheGetTokenByKey(before.Key)
	assert.ErrorIs(t, err, ErrQuotaCacheUnavailable, "stale reconciliation cannot clear a billing fence")
	_, err = populateTokenCacheAfterTaskBillingFences(getTokenFromDB(t, before.Id), attempt)
	require.NoError(t, err)
	cached, err := cacheGetTokenByKey(before.Key)
	require.NoError(t, err)
	assert.Equal(t, "gold", cached.Group)
}

func TestRenameGroupAgainBeforeFirstSignedRepair(t *testing.T) {
	truncateTables(t)
	server := useUserCacheMiniRedis(t)
	common.SyncFrequency = 60
	token := Token{UserId: 1, Key: "rename-twice", Group: "vip", RemainQuota: 10}
	require.NoError(t, DB.Create(&token).Error)
	require.NoError(t, cacheSetTokenForTest(token))
	result, err := cacheTryReserveTokenQuota(token.Id, token.Key, 2)
	require.NoError(t, err)
	require.Equal(t, cacheQuotaOK, result)
	refresh := commitIdentityRename(t, "vip", "gold")
	require.NoError(t, refresh())
	// The first rename marker expires while the unrepaired hash still holds
	// a pending debit. A reader takes a snapshot just before a second rename.
	server.FastForward((tokenCacheFenceSeconds + 1) * time.Second)
	snapshot, err := common.RDB.Time(t.Context()).Result()
	require.NoError(t, err)
	stale := getTokenFromDB(t, token.Id)
	refresh = commitIdentityRename(t, "gold", "platinum")
	require.NoError(t, refresh())
	code, err := cacheInitToken(stale, snapshot)
	require.NoError(t, err)
	assert.Equal(t, tokenCacheSnapshotExpired, code)
	current, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.Equal(t, "platinum", current.Group)
	assert.Equal(t, 8, current.RemainQuota)
}

func TestRenameGroupIdentityConflictRollsBackEarlierUpdates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		group    string
		auto     string
		conflict bool
	}{
		{"direct destination", "default,gold", "", true},
		{"auto destination", "auto", `["vip","gold"]`, true},
		{"malformed snapshot", "auto", `["vip"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncateTables(t)
			user := User{Username: "rename-rollback", Group: "vip"}
			require.NoError(t, DB.Create(&user).Error)
			require.NoError(t, DB.Create(&Token{Key: "rename-rollback", Group: tc.group, AutoGroups: tc.auto}).Error)
			err := DB.Transaction(func(tx *gorm.DB) error {
				_, err := renameGroupIdentities(tx, "vip", "gold")
				return err
			})
			require.Error(t, err)
			if tc.conflict {
				assert.ErrorIs(t, err, ErrGroupNameConflict)
			}
			var after User
			require.NoError(t, DB.First(&after, user.Id).Error)
			assert.Equal(t, "vip", after.Group)
		})
	}
}
