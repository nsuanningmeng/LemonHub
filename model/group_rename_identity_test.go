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

	cached, err := GetUserCache(user.Id)
	require.NoError(t, err)
	assert.Equal(t, "黄金", cached.Group)
	assert.Equal(t, user.AuthVersion, cached.AuthVersion)
	assert.Equal(t, 115, cached.Quota)
	cachedToken, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.JSONEq(t, `["svip","黄金","VIP"]`, cachedToken.AutoGroups)
	assert.Equal(t, "auto", cachedToken.Group)
	assert.True(t, cachedToken.CrossGroupRetry)
	assert.Equal(t, 65, cachedToken.RemainQuota)
	assert.Equal(t, 11, cachedToken.UsedQuota)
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

func commitIdentityRename(t *testing.T) func() error {
	t.Helper()
	var refresh func() error
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		var err error
		refresh, err = renameGroupIdentities(tx, "vip", "gold")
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
	refresh := commitIdentityRename(t)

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

	refresh := commitIdentityRename(t)
	require.NoError(t, refresh())
	code, err := cacheInitToken(stale)
	require.NoError(t, err)
	assert.Zero(t, code, "a pre-commit Auto snapshot must not fill a cold cache")
	code, err = cacheInitToken(getTokenFromDB(t, mutating.Id))
	require.NoError(t, err)
	assert.Zero(t, code, "an ordinary mutation still blocks all snapshots")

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
	refresh := commitIdentityRename(t)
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
