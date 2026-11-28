package model

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMCPSubscriptionCancellationPreservesUnsettledBilling(t *testing.T) {
	setupRewardTestDB(t)
	require.NoError(t, DB.AutoMigrate(&UserSubscription{}, &SubscriptionPreConsumeRecord{}))
	sub := UserSubscription{UserId: 21, PlanId: 2, Status: "active", AmountTotal: 100, AmountUsed: 10}
	require.NoError(t, DB.Create(&sub).Error)
	receipt := SubscriptionPreConsumeRecord{RequestId: "pending-refund", UserId: sub.UserId, UserSubscriptionId: sub.Id, PreConsumed: 10, Status: "consumed"}
	require.NoError(t, DB.Create(&receipt).Error)

	revision, err := MCPRecordRevision(&sub)
	require.NoError(t, err)
	// PrevUserGroup is deliberately hidden in the projection and can affect
	// the downgrade. Its change must invalidate the previous read as well.
	require.NoError(t, DB.Model(&sub).UpdateColumn("prev_user_group", "original").Error)
	_, err = AdminInvalidateUserSubscriptionContext(WithMCPRecordRevision(context.Background(), revision), sub.Id)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	require.Equal(t, "active", sub.Status)

	_, err = AdminDeleteUserSubscription(sub.Id)
	require.ErrorIs(t, err, ErrSubscriptionBillingPending)
	revision, err = MCPRecordRevision(&sub)
	require.NoError(t, err)
	_, err = AdminInvalidateUserSubscriptionContext(WithMCPRecordRevision(context.Background(), revision), sub.Id)
	require.NoError(t, err)
	require.NoError(t, RefundSubscriptionPreConsume(receipt.RequestId))
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Equal(t, "cancelled", sub.Status)
	assert.Zero(t, sub.AmountUsed)
	require.NoError(t, DB.First(&receipt, receipt.Id).Error)
	require.Equal(t, "refunded", receipt.Status)

	require.NoError(t, DB.Model(&receipt).Update("reconciliation_required", true).Error)
	_, err = AdminDeleteUserSubscription(sub.Id)
	require.ErrorIs(t, err, ErrSubscriptionBillingPending)
	require.NoError(t, DB.Model(&receipt).Update("reconciliation_required", false).Error)
	_, err = AdminDeleteUserSubscription(sub.Id)
	require.NoError(t, err)
	var remaining int64
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Count(&remaining).Error)
	assert.Zero(t, remaining)
}

func TestMCPSubscriptionCancellationPreservesGroupOnUncertainOrCompletedDowngrade(t *testing.T) {
	setupRewardTestDB(t)
	require.NoError(t, DB.AutoMigrate(&UserSubscription{}))
	user := User{Username: "group-member", Group: "premium", AffCode: "group-member"}
	require.NoError(t, DB.Create(&user).Error)
	sub := UserSubscription{UserId: user.Id, Status: "active", UpgradeGroup: "premium", PrevUserGroup: "basic"}
	require.NoError(t, DB.Create(&sub).Error)
	other := UserSubscription{UserId: user.Id, Status: "active", UpgradeGroup: "premium", EndTime: common.GetTimestamp() + 3600}
	require.NoError(t, DB.Create(&other).Error)
	failure := errors.New("active subscription lookup unavailable")
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register("test:reject_active_subscription_lookup", func(tx *gorm.DB) {
		if loaded, ok := tx.Statement.Dest.(*UserSubscription); ok && loaded.Id == other.Id {
			tx.AddError(failure)
		}
	}))
	revision, err := MCPRecordRevision(&sub)
	require.NoError(t, err)
	_, err = AdminInvalidateUserSubscriptionContext(WithMCPRecordRevision(t.Context(), revision), sub.Id)
	require.ErrorIs(t, err, failure)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Equal(t, "active", sub.Status)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.Equal(t, "premium", user.Group)
	require.NoError(t, DB.Callback().Query().Remove("test:reject_active_subscription_lookup"))
	require.NoError(t, DB.Delete(&other).Error)

	require.NoError(t, DB.Model(&sub).Updates(map[string]any{"status": "cancelled", "end_time": 77}).Error)
	require.NoError(t, DB.Model(&user).Update("group", "manual-assignment").Error)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	revision, err = MCPRecordRevision(&sub)
	require.NoError(t, err)
	_, err = AdminInvalidateUserSubscriptionContext(WithMCPRecordRevision(t.Context(), revision), sub.Id)
	require.NoError(t, err)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 77, sub.EndTime)
	require.NoError(t, DB.First(&user, user.Id).Error)
	assert.Equal(t, "manual-assignment", user.Group)
}

func TestMCPSubscriptionReadsRejectUnrepresentableLegacyText(t *testing.T) {
	setupRewardTestDB(t)
	require.NoError(t, DB.AutoMigrate(&SubscriptionPlan{}, &UserSubscription{}))
	plan := SubscriptionPlan{Title: "Monthly", Enabled: true}
	sub := UserSubscription{UserId: 21, PlanId: 1, Status: "active"}
	require.NoError(t, DB.Create(&plan).Error)
	require.NoError(t, DB.Create(&sub).Error)
	storedPlan, err := readMCPSubscriptionPlan(DB, plan.Id)
	require.NoError(t, err)
	revision, err := MCPRecordRevision(storedPlan)
	require.NoError(t, err)
	// SQLite accepts arbitrarily large VARCHAR values, and TEXT length stops
	// at NUL on some functions. Refuse the whole edit if any field is unsafe.
	bad := "first" + string(rune(0)) + strings.Repeat("x", 1025)
	require.NoError(t, DB.Model(&plan).UpdateColumn("subtitle", bad).Error)
	_, err = ListAdminSubscriptionPlans(DB, true)
	require.Error(t, err)
	err = UpdateAdminSubscriptionPlan(WithMCPRecordRevision(t.Context(), revision), plan.Id, map[string]any{"enabled": false})
	require.Error(t, err)
	var stored SubscriptionPlan
	require.NoError(t, DB.First(&stored, plan.Id).Error)
	assert.True(t, stored.Enabled)
	assert.Equal(t, bad, stored.Subtitle)

	revision, err = MCPRecordRevision(&sub)
	require.NoError(t, err)
	invalid := string([]byte{0xff, 0xfe})
	require.NoError(t, DB.Model(&sub).UpdateColumn("prev_user_group", invalid).Error)
	_, err = ListUserSubscriptions(DB, sub.UserId, true)
	require.Error(t, err)
	_, err = AdminInvalidateUserSubscriptionContext(WithMCPRecordRevision(t.Context(), revision), sub.Id)
	require.Error(t, err)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Equal(t, "active", sub.Status)
	assert.Equal(t, invalid, sub.PrevUserGroup)
}
