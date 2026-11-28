package model

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPSubscriptionReceiptsPreserveEntitlementsAndSubsequentUsage(t *testing.T) {
	// Separate SQLite connections share this file, including the unique request
	// claim when two deliveries overlap.
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&MCPCredential{}, &MCPSubscriptionReceipt{}, &SubscriptionPlan{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}))
	owner := createMCPSurveyRoot(t)
	target := createSubscriptionOrderSnapshotTestUser(t, "starter")
	plan := createSubscriptionOrderSnapshotTestPlan(t, 0)
	cred := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "operator", Scopes: MCPToolScopes{MCPDashboardAPIScope}}
	_, err := IssueMCPCredential(t.Context(), &cred, []string{MCPDashboardAPIScope})
	require.NoError(t, err)
	assignKey, resetKey := uuid.NewString(), uuid.NewString()
	type delivery struct {
		receipt *MCPSubscriptionReceipt
		replay  bool
		err     error
	}
	deliveries := make(chan delivery, 2)
	for range 2 {
		go func() {
			receipt, replay, err := ApplyMCPSubscription(t.Context(), cred, MCPSubscriptionAssign, assignKey, target.Id, plan.Id, false)
			deliveries <- delivery{receipt, replay, err}
		}()
	}
	a, b := <-deliveries, <-deliveries
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	require.NotZero(t, a.receipt.SubscriptionID)
	assert.NotEqual(t, a.replay, b.replay)
	assert.Equal(t, a.receipt, b.receipt)
	var subscriptions int64
	require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ?", target.Id).Count(&subscriptions).Error)
	assert.EqualValues(t, 1, subscriptions)
	var sub UserSubscription
	require.NoError(t, db.First(&sub, a.receipt.SubscriptionID).Error)
	assert.Equal(t, target.Group, sub.PrevUserGroup)
	require.NoError(t, db.First(target, target.Id).Error)
	assert.Equal(t, plan.UpgradeGroup, target.Group)

	for _, changed := range []struct {
		op         string
		user, plan int
	}{
		{MCPSubscriptionReset, target.Id, plan.Id}, {MCPSubscriptionAssign, owner.Id, plan.Id}, {MCPSubscriptionAssign, target.Id, plan.Id + 1},
	} {
		_, _, err = ApplyMCPSubscription(t.Context(), cred, changed.op, assignKey, changed.user, changed.plan, false)
		require.ErrorIs(t, err, ErrMCPSubscriptionRequestConflict)
	}
	require.NoError(t, db.Model(&sub).Update("amount_used", 13).Error)
	billing := SubscriptionPreConsumeRecord{RequestId: "pending-before-reset", UserId: target.Id, UserSubscriptionId: sub.Id, PreConsumed: 3, Status: "consumed"}
	require.NoError(t, db.Create(&billing).Error)
	_, _, err = ApplyMCPSubscription(t.Context(), cred, MCPSubscriptionReset, resetKey, target.Id, plan.Id, false)
	require.ErrorIs(t, err, ErrSubscriptionBillingPending)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 13, sub.AmountUsed)
	require.NoError(t, db.Model(&billing).Update("status", "settled").Error)
	first, replay, err := ApplyMCPSubscription(t.Context(), cred, MCPSubscriptionReset, resetKey, target.Id, plan.Id, false)
	require.NoError(t, err)
	assert.False(t, replay)
	assert.Equal(t, 1, first.ResetResult().ResetCount)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
	require.NoError(t, db.Model(&sub).Update("amount_used", 19).Error)
	_, _, err = ApplyMCPSubscription(t.Context(), cred, MCPSubscriptionReset, resetKey, target.Id, plan.Id, true)
	require.ErrorIs(t, err, ErrMCPSubscriptionRequestConflict)

	require.NoError(t, RevokeMCPCredential(t.Context(), owner.Id, cred.ID))
	_, _, err = ApplyMCPSubscription(t.Context(), cred, MCPSubscriptionReset, resetKey, target.Id, plan.Id, false)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	replacement := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "replacement", Scopes: MCPToolScopes{MCPDashboardAPIScope}}
	_, err = IssueMCPCredential(t.Context(), &replacement, []string{MCPDashboardAPIScope})
	require.NoError(t, err)
	repeated, replay, err := ApplyMCPSubscription(t.Context(), replacement, MCPSubscriptionReset, resetKey, target.Id, plan.Id, false)
	require.NoError(t, err)
	assert.True(t, replay)
	assert.Equal(t, first.ResetResult(), repeated.ResetResult())
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 19, sub.AmountUsed)
}
