package model

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupMCPRedemptionTest(t *testing.T) MCPCredential {
	t.Helper()
	owner := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&Redemption{}, &MCPRedemptionReceipt{}))
	payment := operation_setting.GetPaymentSetting()
	old := *payment
	t.Cleanup(func() { *payment = old })
	payment.ComplianceConfirmed = true
	payment.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	grant := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "redemption operator", Scopes: MCPToolScopes{MCPRedemptionCreateScope, MCPRedemptionUpdateScope}}
	issueMCPTestAccess(t, &grant, grant.Scopes)
	return grant
}

func TestMCPRedemptionConcurrentDeliveryAndReplay(t *testing.T) {
	grant := setupMCPRedemptionTest(t)
	ctx := t.Context()
	key := uuid.NewString()
	const count = 4
	type delivery struct {
		batch *MCPRedemptionBatch
		err   error
	}
	deliveries := make(chan delivery, 2)
	for range 2 {
		go func() {
			batch, err := CreateMCPRedemptions(ctx, &grant, key, "survey", 50, count, 0)
			deliveries <- delivery{batch, err}
		}()
	}
	a, b := <-deliveries, <-deliveries
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	assert.NotEqual(t, a.batch.Replayed, b.batch.Replayed)
	require.Equal(t, a.batch.Codes, b.batch.Codes)
	codes := a.batch.Codes
	require.Len(t, codes, count)
	for _, code := range codes {
		assert.NotZero(t, code.ID)
		assert.Len(t, code.Key, 32)
	}
	_, err := CreateMCPRedemptions(ctx, &grant, key, "survey", 500, count, 0)
	require.ErrorIs(t, err, ErrMCPRedemptionConflict)

	other := MCPCredential{OwnerID: grant.OwnerID, OwnerRole: grant.OwnerRole, OwnerAuthVersion: grant.OwnerAuthVersion, Name: "second operator", Scopes: MCPToolScopes{MCPRedemptionCreateScope}}
	issueMCPTestAccess(t, &other, other.Scopes)
	otherBatch, err := CreateMCPRedemptions(ctx, &other, key, "survey", 50, count, 0)
	require.ErrorIs(t, err, ErrMCPRedemptionConflict)
	assert.Nil(t, otherBatch)

	require.NoError(t, DB.Model(&Redemption{}).Where("id = ?", codes[0].ID).Update("status", common.RedemptionCodeStatusUsed).Error)
	require.NoError(t, DB.Model(&Redemption{}).Where("id = ?", codes[1].ID).Update("expired_time", common.GetTimestamp()-1).Error)
	require.NoError(t, DB.Delete(&Redemption{}, codes[2].ID).Error)
	active, err := GetMCPRedemption(ctx, codes[3].ID)
	require.NoError(t, err)
	disable := common.RedemptionCodeStatusDisabled
	disabled, err := UpdateMCPRedemption(ctx, &grant, active.ID, active.Revision, MCPRedemptionPatch{Status: &disable})
	require.NoError(t, err)
	assert.Equal(t, disable, disabled.Status)
	replay, err := CreateMCPRedemptions(ctx, &grant, key, "survey", 50, count, 0)
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	require.Len(t, replay.Codes, count)
	for i, code := range replay.Codes {
		assert.Equal(t, codes[i].ID, code.ID)
		assert.Empty(t, code.Key)
	}
	var issued int64
	require.NoError(t, DB.Unscoped().Model(&Redemption{}).Count(&issued).Error)
	assert.EqualValues(t, count, issued)
	require.NoError(t, RevokeMCPCredential(ctx, grant.OwnerID, grant.ID))
	_, err = CreateMCPRedemptions(ctx, &grant, key, "survey", 50, count, 0)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	// MySQL 5.7 may reuse a deleted final auto-increment ID after restart.
	// Issue a fresh OAuth grant under that ID and retry the old business key.
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("test:recycled_credential_id", func(tx *gorm.DB) {
		if replacement, ok := tx.Statement.Dest.(*MCPCredential); ok {
			replacement.ID = grant.ID
		}
	}))
	replacement := MCPCredential{OwnerID: grant.OwnerID, OwnerRole: grant.OwnerRole, OwnerAuthVersion: grant.OwnerAuthVersion, Name: "reconnected operator", Scopes: grant.Scopes}
	issueMCPTestAccess(t, &replacement, replacement.Scopes)
	require.Equal(t, grant.ID, replacement.ID)
	_, err = CreateMCPRedemptions(ctx, &replacement, key, "survey", 50, count, 0)
	require.ErrorIs(t, err, ErrMCPRedemptionConflict)
}

func TestMCPRedemptionUpdatesPreserveFundsAndTenantBoundaries(t *testing.T) {
	grant := setupMCPRedemptionTest(t)
	ctx := t.Context()
	expiry := common.GetTimestamp() + 3600
	code := Redemption{Key: common.GetUUID(), Name: "survey", Quota: 12, ExpiredTime: expiry}
	require.NoError(t, DB.Create(&code).Error)
	row, err := GetMCPRedemption(ctx, code.Id)
	require.NoError(t, err)
	metadata, err := common.Marshal(row)
	require.NoError(t, err)
	assert.NotContains(t, string(metadata), code.Key)
	assert.NotContains(t, string(metadata), `"key"`)
	amount, noExpiry := 25, 0
	updated, err := UpdateMCPRedemption(ctx, &grant, code.Id, row.Revision, MCPRedemptionPatch{QuotaUnits: &amount, ExpiredTime: &noExpiry})
	require.NoError(t, err)
	assert.NotEqual(t, row.Revision, updated.Revision)
	assert.Equal(t, 25, updated.QuotaUnits)
	assert.Zero(t, updated.ExpiredTime)
	assert.Equal(t, row.Name, updated.Name)
	_, err = UpdateMCPRedemption(ctx, &grant, code.Id, row.Revision, MCPRedemptionPatch{QuotaUnits: &amount})
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	// A redemption completed between the read and the edit must remain spent.
	recipient := createReserveTestUser(t, 1)
	credited, err := RedeemForSite(code.Key, recipient.Id, 0)
	require.NoError(t, err)
	assert.Equal(t, amount, credited)
	assert.Equal(t, amount+1, getUserQuotaFromDB(t, recipient.Id))
	enable := common.RedemptionCodeStatusEnabled
	_, err = UpdateMCPRedemption(ctx, &grant, code.Id, updated.Revision, MCPRedemptionPatch{Status: &enable})
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	spent, err := GetMCPRedemption(ctx, code.Id)
	require.NoError(t, err)
	_, err = UpdateMCPRedemption(ctx, &grant, code.Id, spent.Revision, MCPRedemptionPatch{Status: &enable})
	require.ErrorIs(t, err, ErrMCPRedemptionUsed)
	require.NoError(t, DB.First(&code, code.Id).Error)
	assert.Equal(t, common.RedemptionCodeStatusUsed, code.Status)
	assert.Equal(t, recipient.Id, code.UsedUserId)
	assert.NotZero(t, code.RedeemedTime)
	_, err = RedeemForSite(code.Key, recipient.Id, 0)
	require.ErrorIs(t, err, ErrRedeemFailed)
	assert.Equal(t, amount+1, getUserQuotaFromDB(t, recipient.Id))

	for _, code := range []Redemption{
		{SiteId: 42, Key: common.GetUUID(), Name: "tenant"},
		{CostAmount: 15, Key: common.GetUUID(), Name: "procured"},
	} {
		require.NoError(t, DB.Create(&code).Error)
		_, err = GetMCPRedemption(ctx, code.Id)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = UpdateMCPRedemption(ctx, &grant, code.Id, spent.Revision, MCPRedemptionPatch{Status: &enable})
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
}

func TestMCPRedemptionRejectsInvalidFinancialInputsAndInactiveCompliance(t *testing.T) {
	grant := setupMCPRedemptionTest(t)
	ctx := t.Context()
	for _, args := range []struct {
		name         string
		quota, count int
		expiry       int64
	}{
		{"", 1, 1, 0}, {"control\nlabel", 1, 1, 0}, {"survey", 0, 1, 0}, {"survey", common.MaxWalletQuota + 1, 1, 0},
		{"survey", 1, 0, 0}, {"survey", 1, 101, 0}, {"survey", 1, 1, 1}, {"survey", 1, 1, common.MaxWalletQuota + 1},
	} {
		_, err := CreateMCPRedemptions(ctx, &grant, uuid.NewString(), args.name, args.quota, args.count, args.expiry)
		require.ErrorIs(t, err, ErrMCPRedemptionInput)
	}
	payment := operation_setting.GetPaymentSetting()
	payment.ComplianceConfirmed = false
	key := uuid.NewString()
	_, err := CreateMCPRedemptions(ctx, &grant, key, "survey", 1, 1, 0)
	require.ErrorIs(t, err, ErrMCPRedemptionCompliance)
	var minted, receipts int64
	require.NoError(t, DB.Model(&Redemption{}).Count(&minted).Error)
	require.NoError(t, DB.Model(&MCPRedemptionReceipt{}).Count(&receipts).Error)
	assert.Zero(t, minted)
	assert.Zero(t, receipts)
	payment.ComplianceConfirmed = true
	recovered, err := CreateMCPRedemptions(ctx, &grant, key, "survey", 1, 1, 0)
	require.NoError(t, err)
	assert.False(t, recovered.Replayed)
}

func TestMCPRedemptionPagesHaveStableCursorAndNoKeys(t *testing.T) {
	setupMCPRedemptionTest(t)
	ctx := t.Context()
	codes := []Redemption{
		{Name: "first", Key: common.GetUUID()},
		{Name: "tenant", SiteId: 77, Key: common.GetUUID()},
		{Name: "second", Key: common.GetUUID()},
		{Name: "deleted", Key: common.GetUUID()},
		{Name: "third", Key: common.GetUUID()},
	}
	for i := range codes {
		require.NoError(t, DB.Create(&codes[i]).Error)
	}
	require.NoError(t, DB.Delete(&codes[3]).Error)
	first, err := ListMCPRedemptions(ctx, 0, 2)
	require.NoError(t, err)
	require.True(t, first.HasMore)
	require.Len(t, first.Codes, 2)
	assert.Equal(t, codes[0].Id, first.Codes[0].ID)
	assert.Equal(t, codes[2].Id, first.Codes[1].ID)
	last, err := ListMCPRedemptions(ctx, first.Codes[1].ID, 2)
	require.NoError(t, err)
	assert.False(t, last.HasMore)
	require.Len(t, last.Codes, 1)
	individual, err := GetMCPRedemption(ctx, codes[4].Id)
	require.NoError(t, err)
	assert.Equal(t, *individual, last.Codes[0])
	data, err := common.Marshal(first)
	require.NoError(t, err)
	assert.NotContains(t, string(data), `"key"`)
	assert.NotContains(t, string(data), codes[0].Key)
}

func TestMCPRedemptionReceiptFailureRollsBackWholeBatch(t *testing.T) {
	grant := setupMCPRedemptionTest(t)
	ctx := t.Context()
	key := uuid.NewString()
	injected := errors.New("receipt write failed")
	enabled := true
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:fail_redemption_receipt", func(tx *gorm.DB) {
		if enabled && tx.Statement.Table == "mcp_redemption_receipts" {
			tx.AddError(injected)
		}
	}))
	_, err := CreateMCPRedemptions(ctx, &grant, key, "survey", 75, 3, 0)
	require.ErrorIs(t, err, injected)
	var records, receipts int64
	require.NoError(t, DB.Model(&Redemption{}).Count(&records).Error)
	require.NoError(t, DB.Model(&MCPRedemptionReceipt{}).Count(&receipts).Error)
	assert.Zero(t, records)
	assert.Zero(t, receipts)
	enabled = false
	result, err := CreateMCPRedemptions(ctx, &grant, key, "survey", 75, 3, 0)
	require.NoError(t, err)
	assert.False(t, result.Replayed)
	assert.Len(t, result.Codes, 3)
}
