package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdminResetPasskeyUsesCurrentRoles(t *testing.T) {
	for _, tc := range []struct {
		name                                               string
		authenticatedRole, currentRole, status, targetRole int
		allowed                                            bool
	}{
		{"admin resets member", common.RoleAdminUser, common.RoleAdminUser, common.UserStatusEnabled, common.RoleCommonUser, true},
		{"root resets admin", common.RoleRootUser, common.RoleRootUser, common.UserStatusEnabled, common.RoleAdminUser, true},
		{"ordinary admin cannot reset peer", common.RoleAdminUser, common.RoleAdminUser, common.UserStatusEnabled, common.RoleAdminUser, false},
		{"ordinary admin cannot reset root", common.RoleAdminUser, common.RoleAdminUser, common.UserStatusEnabled, common.RoleRootUser, false},
		{"administrator has since been demoted", common.RoleRootUser, common.RoleCommonUser, common.UserStatusEnabled, common.RoleAdminUser, false},
		{"administrator has since been disabled", common.RoleRootUser, common.RoleRootUser, common.UserStatusDisabled, common.RoleAdminUser, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupModelSafetyDB(t)
			require.NoError(t, db.AutoMigrate(&PasskeyCredential{}))
			previousRedis := common.RedisEnabled
			common.RedisEnabled = false
			t.Cleanup(func() { common.RedisEnabled = previousRedis })
			actor := User{Username: "actor", Password: "fixture", AffCode: "actor", Role: tc.currentRole, Status: tc.status}
			target := User{Username: "target", Password: "fixture", AffCode: "target", Role: tc.targetRole, AuthVersion: 5}
			require.NoError(t, db.Create(&actor).Error)
			require.NoError(t, db.Create(&target).Error)
			require.NoError(t, db.Create(&PasskeyCredential{UserID: target.Id, CredentialID: "fixture-credential", PublicKey: "fixture-key"}).Error)
			name, err := ResetPasskeyByAdmin(context.Background(), actor.Id, tc.authenticatedRole, target.Id)
			if tc.allowed {
				require.NoError(t, err)
				assert.Equal(t, target.Username, name)
			} else {
				require.ErrorIs(t, err, ErrPasskeyResetForbidden)
				assert.Empty(t, name)
			}
			var count int64
			require.NoError(t, db.Unscoped().Model(&PasskeyCredential{}).Where("user_id = ?", target.Id).Count(&count).Error)
			var stored User
			require.NoError(t, db.First(&stored, target.Id).Error)
			if tc.allowed {
				assert.EqualValues(t, 0, count)
				assert.EqualValues(t, 6, stored.AuthVersion)
			} else {
				assert.EqualValues(t, 1, count)
				assert.EqualValues(t, 5, stored.AuthVersion)
			}
		})
	}
}

func TestAdminResetPasskeyConcurrentPromotionPreservesCredential(t *testing.T) {
	db := setupModelSafetyDB(t)
	var journal string
	require.NoError(t, db.Raw("PRAGMA journal_mode=WAL").Scan(&journal).Error)
	require.Equal(t, "wal", journal)
	require.NoError(t, db.AutoMigrate(&PasskeyCredential{}))
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	actor := User{Username: "actor", Password: "fixture", AffCode: "actor", Role: common.RoleAdminUser}
	target := User{Username: "promoted", Password: "fixture", AffCode: "target", Role: common.RoleCommonUser, AuthVersion: 5}
	require.NoError(t, db.Create(&actor).Error)
	require.NoError(t, db.Create(&target).Error)
	require.NoError(t, db.Create(&PasskeyCredential{UserID: target.Id, CredentialID: "kept", PublicKey: "fixture-key"}).Error)

	// Use a separate connection to commit a promotion immediately after the
	// reset transaction reads the roles. WAL allows that writer to commit.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var didPromote bool
	var promotionErr error
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:promote_during_passkey_reset", func(tx *gorm.DB) {
		if didPromote || tx.Statement.Context != ctx || tx.Statement.Table != "users" {
			return
		}
		didPromote = true
		promotionErr = db.Model(&User{}).Where("id = ?", target.Id).Update("role", common.RoleRootUser).Error
	}))
	_, err := ResetPasskeyByAdmin(ctx, actor.Id, actor.Role, target.Id)
	require.True(t, didPromote)
	require.NoError(t, promotionErr)
	require.Error(t, err)
	var stored User
	require.NoError(t, db.First(&stored, target.Id).Error)
	assert.Equal(t, common.RoleRootUser, stored.Role)
	assert.EqualValues(t, 5, stored.AuthVersion)
	var cred PasskeyCredential
	require.NoError(t, db.Where("user_id = ?", target.Id).First(&cred).Error)
	assert.Equal(t, "kept", cred.CredentialID)
}
