package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdminBindSubscriptionUsesRenamedPlanEvenWithStalePlanCache(t *testing.T) {
	truncateTables(t)
	user := createSubscriptionOrderSnapshotTestUser(t, "starter")
	plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
	InvalidateSubscriptionPlanCache(plan.Id)
	t.Cleanup(func() { InvalidateSubscriptionPlanCache(plan.Id) })
	cached, err := GetSubscriptionPlanById(plan.Id)
	require.NoError(t, err)
	require.Equal(t, "snapshot-pro", cached.UpgradeGroup)

	// A concurrent rename may have committed before the cache was invalidated.
	require.NoError(t, DB.Model(plan).UpdateColumn("upgrade_group", "pro-renamed").Error)
	_, err = AdminBindSubscription(user.Id, plan.Id, "test")
	require.NoError(t, err)
	assert.Equal(t, "pro-renamed", subRevertUserGroup(t, user.Id))
}

func TestRenameGroupKeepsSubscriptionExpiryChainAndOrderHistory(t *testing.T) {
	setupGroupRename(t, false)
	require.NoError(t, UpdateOption("GroupRatio", `{"snapshot-pro":1,"starter":1}`))
	plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
	user := createSubscriptionOrderSnapshotTestUser(t, "snapshot-pro")
	// Legacy checkouts compare this timestamp with the time of purchase.
	plan.UpdatedAt = 123
	require.NoError(t, DB.Model(plan).UpdateColumn("updated_at", plan.UpdatedAt).Error)
	order := newSubscriptionOrderSnapshotTestOrder(user.Id, plan.Id, "rename-paid")
	require.NoError(t, order.SetPlanSnapshot(plan))
	order.Status = common.TopUpStatusSuccess
	require.NoError(t, DB.Create(order).Error)
	now := GetDBTimestamp()
	original := UserSubscription{
		UserId: user.Id, PlanId: plan.Id, StartTime: now - 100, EndTime: now - 50,
		UpgradeGroup: "snapshot-pro", PrevUserGroup: "starter", Status: "expired",
		AmountTotal: 50, AmountUsed: 24,
	}
	require.NoError(t, DB.Create(&original).Error)
	renewal := UserSubscription{
		UserId: user.Id, PlanId: plan.Id, StartTime: now - 50, EndTime: now - 1,
		UpgradeGroup: "snapshot-pro", Status: "active",
	}
	require.NoError(t, DB.Create(&renewal).Error)

	InvalidateSubscriptionPlanCache(plan.Id)
	t.Cleanup(func() { InvalidateSubscriptionPlanCache(plan.Id) })
	cached, err := GetSubscriptionPlanById(plan.Id)
	require.NoError(t, err)
	require.Equal(t, "snapshot-pro", cached.UpgradeGroup)
	require.NoError(t, RenameGroup("snapshot-pro", "premium"))
	assert.Equal(t, "premium", subRevertUserGroup(t, user.Id))
	updatedPlan, err := GetSubscriptionPlanById(plan.Id)
	require.NoError(t, err)
	assert.Equal(t, "premium", updatedPlan.UpgradeGroup)
	assert.Equal(t, plan.DowngradeGroup, updatedPlan.DowngradeGroup)
	assert.Equal(t, plan.UpdatedAt, updatedPlan.UpdatedAt)
	var updatedOriginal UserSubscription
	require.NoError(t, DB.First(&updatedOriginal, original.Id).Error)
	original.UpgradeGroup = "premium"
	assert.Equal(t, original, updatedOriginal)
	require.Equal(t, order, GetSubscriptionOrderByTradeNo(order.TradeNo))

	expired, err := ExpireDueSubscriptions(10)
	require.NoError(t, err)
	assert.Equal(t, 1, expired)
	assert.Equal(t, "starter", subRevertUserGroup(t, user.Id))
}

func TestRenameGroupUpdatesDowngradeAndPreviousGroup(t *testing.T) {
	setupGroupRename(t, false)
	require.NoError(t, UpdateOption("GroupRatio", `{"snapshot-basic":1,"snapshot-pro":1}`))
	plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
	pending := newSubscriptionOrderSnapshotTestOrder(1, plan.Id, "rename-unrelated")
	before := *plan
	before.Title = "snapshot-basic"
	before.DowngradeGroup = "snapshot-basic-extra"
	require.NoError(t, pending.SetPlanSnapshot(&before))
	require.NoError(t, DB.Create(pending).Error)
	sub := UserSubscription{
		PlanId: plan.Id, Status: "active", UpgradeGroup: "snapshot-pro",
		DowngradeGroup: "snapshot-basic", PrevUserGroup: "snapshot-basic",
	}
	require.NoError(t, DB.Create(&sub).Error)
	require.NoError(t, RenameGroup("snapshot-basic", "standard"))
	var changed UserSubscription
	require.NoError(t, DB.First(&changed, sub.Id).Error)
	assert.Equal(t, "standard", changed.DowngradeGroup)
	assert.Equal(t, "standard", changed.PrevUserGroup)
	assert.Equal(t, sub.UpgradeGroup, changed.UpgradeGroup)
	var updatedPlan SubscriptionPlan
	require.NoError(t, DB.First(&updatedPlan, plan.Id).Error)
	assert.Equal(t, "standard", updatedPlan.DowngradeGroup)
	assert.Equal(t, pending, GetSubscriptionOrderByTradeNo(pending.TradeNo))
}

func TestRenameGroupRejectsPendingOrderReferencingEitherName(t *testing.T) {
	for _, tc := range []struct{ oldName, newName string }{
		{"snapshot-pro", "new-pro"},
		{"standard", "snapshot-basic"},
	} {
		t.Run(tc.oldName, func(t *testing.T) {
			setupGroupRename(t, false)
			require.NoError(t, UpdateOption("GroupRatio", `{"snapshot-pro":1,"standard":1}`))
			user := createSubscriptionOrderSnapshotTestUser(t, "starter")
			plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
			order := newSubscriptionOrderSnapshotTestOrder(user.Id, plan.Id, "rename-pending")
			require.NoError(t, order.InsertWithPlanSnapshot(plan))
			require.NoError(t, DB.Model(plan).UpdateColumns(map[string]any{
				"upgrade_group": tc.oldName, "downgrade_group": "",
			}).Error)

			require.ErrorIs(t, RenameGroup(tc.oldName, tc.newName), ErrGroupPendingOrder)
			var rolledBack SubscriptionPlan
			require.NoError(t, DB.First(&rolledBack, plan.Id).Error)
			assert.Equal(t, tc.oldName, rolledBack.UpgradeGroup)
			assert.Equal(t, order, GetSubscriptionOrderByTradeNo(order.TradeNo))
		})
	}
}

func TestRenameGroupRejectsExistingSubscriptionTargets(t *testing.T) {
	setupGroupRename(t, false)
	plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
	require.ErrorIs(t, RenameGroup("vip", plan.DowngradeGroup), ErrGroupNameConflict)

	for _, status := range []string{"active", "expired"} {
		baseline := "starter-" + status
		sub := UserSubscription{PlanId: plan.Id, Status: status, UpgradeGroup: plan.UpgradeGroup, PrevUserGroup: baseline}
		require.NoError(t, DB.Create(&sub).Error)
		require.ErrorIs(t, RenameGroup("vip", baseline), ErrGroupNameConflict)
	}
}

func TestRenameGroupRejectsInvalidRelatedPendingOrder(t *testing.T) {
	for _, tc := range []struct {
		name, snapshot, currentGroup string
	}{
		{"truncated", `{"version":`, "vip"},
		{"missing fields", `null`, "vip"},
		{"plan changed since checkout", `{"version":0,"downgrade_group":"vip"}`, "starter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupGroupRename(t, false)
			plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
			require.NoError(t, db.Model(plan).UpdateColumn("upgrade_group", tc.currentGroup).Error)
			order := newSubscriptionOrderSnapshotTestOrder(1, plan.Id, "bad-snapshot")
			order.PlanSnapshot = tc.snapshot
			require.NoError(t, db.Create(order).Error)

			require.ErrorIs(t, RenameGroup("vip", "gold"), ErrSubscriptionOrderPlanSnapshot)
			var stored SubscriptionPlan
			require.NoError(t, db.First(&stored, plan.Id).Error)
			assert.Equal(t, tc.currentGroup, stored.UpgradeGroup)
			assert.Equal(t, order, GetSubscriptionOrderByTradeNo(order.TradeNo))
			assert.JSONEq(t, `{"default":1,"vip":0.8,"svip":0.3}`, requireOptionValue(t, db, "GroupRatio"))
		})
	}
}

func TestRenameGroupIgnoresInvalidUnrelatedOrderAndPreservesLegacyCheckout(t *testing.T) {
	db := setupGroupRename(t, false)
	require.NoError(t, db.AutoMigrate(&TopUp{}, &RewardActivityEvent{}))
	other := createSubscriptionOrderSnapshotTestPlan(t, 0)
	unrelated := newSubscriptionOrderSnapshotTestOrder(1, other.Id, "unrelated-snapshot")
	unrelated.PlanSnapshot = "{"
	require.NoError(t, db.Create(unrelated).Error)

	plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
	user := createSubscriptionOrderSnapshotTestUser(t, "starter")
	legacy := newSubscriptionOrderSnapshotTestOrder(user.Id, plan.Id, "legacy")
	require.NoError(t, db.Model(plan).UpdateColumns(map[string]any{
		"upgrade_group": "vip", "updated_at": legacy.CreateTime - 1,
	}).Error)
	require.NoError(t, db.Create(legacy).Error)

	require.NoError(t, RenameGroup("vip", "gold"))
	assert.Equal(t, unrelated, GetSubscriptionOrderByTradeNo(unrelated.TradeNo))
	assert.Equal(t, legacy, GetSubscriptionOrderByTradeNo(legacy.TradeNo))
	require.NoError(t, CompleteSubscriptionOrder(legacy.TradeNo, "", PaymentProviderEpay, "alipay"))
	assert.Equal(t, "gold", subRevertUserGroup(t, user.Id))
}

func TestRenameGroupRollsBackConcurrentSubscriptionRevert(t *testing.T) {
	db := setupGroupRename(t, false)
	user := createSubscriptionOrderSnapshotTestUser(t, "premium")
	sub := UserSubscription{
		UserId: user.Id, PlanId: 1, Status: "active", UpgradeGroup: "premium",
		PrevUserGroup: "vip", EndTime: GetDBTimestamp() - 1,
	}
	require.NoError(t, db.Create(&sub).Error)

	// SQLite has a single writer. Simulate the state visible after an admin
	// deletion restores the old group between the user and subscription scans.
	reverted := false
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:delete-before-rename", func(query *gorm.DB) {
		if reverted || query.Statement.Table != "user_subscriptions" {
			return
		}
		reverted = true
		tx := query.Session(&gorm.Session{NewDB: true})
		if _, err := downgradeUserGroupForSubscriptionTx(tx, &sub, common.GetTimestamp()); err != nil {
			query.AddError(err)
			return
		}
		query.AddError(tx.Delete(&sub).Error)
	}))
	require.ErrorIs(t, RenameGroup("vip", "gold"), ErrGroupInUse)
	require.True(t, reverted)
	assert.Equal(t, "premium", subRevertUserGroup(t, user.Id))
	assert.JSONEq(t, `{"default":1,"vip":0.8,"svip":0.3}`, requireOptionValue(t, db, "GroupRatio"))

	expired, err := ExpireDueSubscriptions(10)
	require.NoError(t, err)
	require.Equal(t, 1, expired)
	require.Equal(t, "vip", subRevertUserGroup(t, user.Id))
	require.NoError(t, RenameGroup("vip", "gold"))
	assert.Equal(t, "gold", subRevertUserGroup(t, user.Id))
}

func TestRenameGroupRollsBackConcurrentRenewalInheritingOldGroup(t *testing.T) {
	db := setupGroupRename(t, false)
	plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
	user := createSubscriptionOrderSnapshotTestUser(t, plan.UpgradeGroup)
	sub := UserSubscription{
		UserId: user.Id, PlanId: plan.Id, Status: "active", UpgradeGroup: plan.UpgradeGroup,
		PrevUserGroup: "vip", EndTime: GetDBTimestamp() + 60,
	}
	require.NoError(t, db.Create(&sub).Error)

	// A renewal holding the user lock can commit after the last subscription
	// batch has been read. It inherits the still-unchanged baseline.
	inserted := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:renew-before-rename", func(query *gorm.DB) {
		if inserted || query.Statement.Table != "user_subscriptions" {
			return
		}
		inserted = true
		tx := query.Session(&gorm.Session{NewDB: true})
		_, err := CreateUserSubscriptionFromPlanTx(tx, user.Id, plan, "order")
		query.AddError(err)
	}))
	require.ErrorIs(t, RenameGroup("vip", "gold"), ErrGroupInUse)
	require.True(t, inserted)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.Equal(t, "vip", sub.PrevUserGroup)
	require.NoError(t, RenameGroup("vip", "gold"))
	renewal, err := CreateUserSubscriptionFromPlanTx(db, user.Id, plan, "order")
	require.NoError(t, err)
	assert.Equal(t, "gold", renewal.PrevUserGroup)
}
