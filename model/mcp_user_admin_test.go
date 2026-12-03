package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMCPUserAccessChangesRevokeOldSessionsAndPreserveWallet(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	cred := MCPCredential{Name: "operator", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: MCPToolScopes{MCPUserSetGroup, MCPUserSetStatus}}
	issueMCPTestAccess(t, &cred, cred.Scopes)
	useUserCacheMiniRedis(t)
	target := User{Username: "mcp-member", AffCode: "member", Role: common.RoleCommonUser, Group: "default", SiteId: 7,
		Status: common.UserStatusEnabled, AuthVersion: 1, Quota: 100, Remark: "private administrative note"}
	require.NoError(t, DB.Create(&target).Error)
	require.NoError(t, populateUserCache(target))
	// A pending wallet deduction can make the cache differ from the database.
	require.NoError(t, common.RDB.HSet(t.Context(), getUserCacheKey(target.Id), "Quota", 37).Err())
	session := UserSession{SID: uuid.NewString(), UserID: target.Id, UserAuthVersion: 1, Status: UserSessionStatusActive, Version: 1, LoginMethod: "password", ExpiresAt: common.GetTimestamp() + 7200}
	require.NoError(t, DB.Create(&session).Error)

	initial, err := ReadMCPAdminUser(t.Context(), owner.Role, 7, target.Id)
	require.NoError(t, err)
	vip, disabled := "vip", false
	group := MCPUserAccessChange{Group: &vip, BaseRevision: initial.Revision}
	_, err = group.Apply(t.Context(), &cred, 0, target.Id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	updated, err := group.Apply(t.Context(), &cred, 7, target.Id)
	require.NoError(t, err)
	require.NotEqual(t, initial.Revision, updated.Revision)
	require.Equal(t, vip, updated.Group)
	cache, err := cacheGetUserBase(target.Id)
	require.NoError(t, err)
	assert.Equal(t, vip, cache.Group)
	assert.EqualValues(t, 2, cache.AuthVersion)
	assert.Equal(t, 37, cache.Quota)
	require.NoError(t, DB.First(&session, "sid = ?", session.SID).Error)
	assert.Equal(t, UserSessionStatusRevoked, session.Status)

	toggle := MCPUserAccessChange{Enabled: &disabled, BaseRevision: initial.Revision}
	_, err = toggle.Apply(t.Context(), &cred, 7, target.Id)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	toggle.BaseRevision = updated.Revision
	suspended, err := toggle.Apply(t.Context(), &cred, 7, target.Id)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusDisabled, suspended.Status)
	toggle.BaseRevision = suspended.Revision
	again, err := toggle.Apply(t.Context(), &cred, 7, target.Id)
	require.NoError(t, err)
	assert.Equal(t, suspended.Revision, again.Revision)
	require.NoError(t, DB.First(&target, target.Id).Error)
	assert.EqualValues(t, 3, target.AuthVersion)
	assert.Equal(t, 100, target.Quota)
	assert.Equal(t, "private administrative note", target.Remark)
	cache, err = cacheGetUserBase(target.Id)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusDisabled, cache.Status)
	assert.Equal(t, 37, cache.Quota)

	// An oversized historic setting must not prevent an operator changing
	// access or permit the old signed cache snapshot after the change.
	require.NoError(t, DB.Model(&target).UpdateColumn("setting", strings.Repeat("x", MCPAdminMaxResponseBytes+1)).Error)
	enable := true
	toggle.Enabled = &enable
	restored, err := toggle.Apply(t.Context(), &cred, 7, target.Id)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusEnabled, restored.Status)
	require.EqualValues(t, 4, restored.AuthVersion)
	floor, err := getUserAuthVersionFloor(target.Id)
	require.NoError(t, err)
	assert.Equal(t, restored.AuthVersion, floor)
	_, err = cacheGetUserBase(target.Id)
	require.ErrorIs(t, err, ErrUserAuthCachePending)
	hydrated, err := GetUserCache(target.Id)
	require.NoError(t, err)
	assert.Equal(t, restored.Status, hydrated.Status)
	assert.Equal(t, 37, hydrated.Quota, "the first request after hydration must see the live wallet")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, publishUserAuthCache(DB.WithContext(cancelled), target.Id), context.Canceled)
	require.NoError(t, RevokeMCPCredential(t.Context(), owner.Id, cred.ID))
	_, err = toggle.Apply(t.Context(), &cred, 7, target.Id)
	assert.ErrorIs(t, err, ErrMCPCredentialInvalid)
}

func TestMCPAdminUserPagesMatchTargetBoundaries(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	first := User{Username: "first", AffCode: "a", Role: common.RoleCommonUser, SiteId: 1}
	second := User{Username: "second", AffCode: "b", Role: common.RoleSubSiteAdmin, SiteId: 2}
	root := User{Username: "root", AffCode: "c", Role: common.RoleRootUser}
	for _, user := range []*User{&first, &second, &root} {
		require.NoError(t, DB.Create(user).Error)
	}
	ctx := t.Context()
	page, err := ListMCPAdminUsers(ctx, owner.Role, SiteScopeAll, 0, 1)
	require.NoError(t, err)
	require.Len(t, page.Users, 1)
	require.True(t, page.HasMore)
	assert.Equal(t, first.Id, page.Users[0].ID)
	detail, err := ReadMCPAdminUser(ctx, owner.Role, SiteScopeAll, first.Id)
	require.NoError(t, err)
	assert.Equal(t, page.Users[0].Revision, detail.Revision)
	page, err = ListMCPAdminUsers(ctx, owner.Role, SiteScopeAll, first.Id, 1)
	require.NoError(t, err)
	require.Len(t, page.Users, 1)
	require.False(t, page.HasMore)
	assert.Equal(t, second.Id, page.Users[0].ID)
	_, err = ReadMCPAdminUser(ctx, owner.Role, SiteScopeAll, root.Id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, DB.Model(&second).UpdateColumn("display_name", strings.Repeat("p", 4096)).Error)
	_, err = ListMCPAdminUsers(ctx, owner.Role, SiteScopeAll, first.Id, 1)
	require.Error(t, err)
	principal := MCPCredential{Name: "root-operator", OwnerID: root.Id, OwnerRole: root.Role, OwnerAuthVersion: root.AuthVersion, Scopes: MCPToolScopes{MCPUserSetStatus}}
	issueMCPTestAccess(t, &principal, principal.Scopes)
	rootView, err := ReadMCPAdminUser(ctx, root.Role, 0, root.Id)
	require.NoError(t, err)
	disable := false
	_, err = (MCPUserAccessChange{Enabled: &disable, BaseRevision: rootView.Revision}).Apply(ctx, &principal, 0, root.Id)
	require.ErrorIs(t, err, ErrMCPDisableRoot)
	require.NoError(t, DB.First(&root, root.Id).Error)
	assert.Equal(t, common.UserStatusEnabled, root.Status)
}

func TestMCPUserDisableKeepsAuthFloorDuringWalletSettlement(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	cred := MCPCredential{Name: "account access", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: MCPToolScopes{MCPUserSetStatus}}
	issueMCPTestAccess(t, &cred, cred.Scopes)
	server := useUserCacheMiniRedis(t)
	target := User{Username: "settling-member", AffCode: "settling", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, DB.Create(&target).Error)
	require.NoError(t, populateUserCache(target))
	view, err := ReadMCPAdminUser(t.Context(), owner.Role, 0, target.Id)
	require.NoError(t, err)
	walletFence := getTaskBillingUserQuotaFenceKey(target.Id)
	require.NoError(t, common.RDB.SAdd(t.Context(), walletFence, "settlement").Err())
	disable := false
	_, err = (MCPUserAccessChange{Enabled: &disable, BaseRevision: view.Revision}).Apply(t.Context(), &cred, 0, target.Id)
	require.ErrorIs(t, err, ErrMCPUserAuthPublish)
	var current User
	require.NoError(t, DB.First(&current, target.Id).Error)
	assert.Equal(t, common.UserStatusDisabled, current.Status)
	server.FastForward(time.Duration(userAuthFenceTTLSeconds()+1) * time.Second)
	require.NoError(t, common.RDB.Del(t.Context(), walletFence).Err())
	require.ErrorIs(t, writeUserCache(target.ToBaseUser(), false), ErrUserAuthCachePending)
	floor, err := getUserAuthVersionFloor(target.Id)
	require.NoError(t, err)
	assert.Equal(t, current.AuthVersion, floor)
}
