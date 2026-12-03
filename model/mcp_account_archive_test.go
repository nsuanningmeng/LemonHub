package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPHardDeleteSeversBindingsBeforeAccountIDReuse(t *testing.T) {
	ctx := t.Context()
	operator := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&AuthFlow{}, &UserSession{}, &Token{}, &TwoFA{}, &TwoFABackupCode{}, &PasskeyCredential{}, &ExternalIdentityClaim{}, &UserOAuthBinding{}, &RequestBodyLog{}, &MCPSubscriptionReceipt{}, &MCPSurveyEvidence{}, &MCPAPIKeyCreateReceipt{}, &MCPRedemptionReceipt{}))
	cred := MCPCredential{OwnerID: operator.Id, OwnerRole: operator.Role, OwnerAuthVersion: operator.AuthVersion, Name: "original", Scopes: MCPToolScopes{MCPDashboardAPIScope}}
	require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, cred.Scopes))
	binding := mcpTestBinding(t, &cred)
	code, err := AuthorizeMCPOAuth(ctx, operator.Id, operator.Role, operator.AuthVersion, cred.ID, binding)
	require.NoError(t, err)
	pair, err := ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, binding.ClientID, binding.RedirectURI, binding.Resource)
	require.NoError(t, err)
	_, _, err = ResolveMCPOAuthAccess(ctx, pair.AccessToken, binding.Resource)
	require.NoError(t, err)

	root := User{Username: "survey-root", AffCode: "s-root", Role: common.RoleRootUser, AuthVersion: 1}
	require.NoError(t, DB.Create(&root).Error)
	campaign, err := CreateMCPSurveyCampaign(ctx, root.Id, root.AuthVersion, "leave", "Survey", 25, common.GetTimestamp()+3600)
	require.NoError(t, err)
	grant := MCPCredential{OwnerID: root.Id, OwnerRole: root.Role, OwnerAuthVersion: root.AuthVersion, Name: "grant", Scopes: MCPToolScopes{mcpGrantScope}, SurveyCampaignID: campaign.ID}
	issueMCPTestAccess(t, &grant, grant.Scopes)
	credited := false
	input := []SurveyEvidenceInput{{UserID: operator.Id, SubmissionID: "test-submission", PreviouslyCredited: &credited}}
	require.NoError(t, ImportMCPSurveyEvidence(ctx, campaign.ID, root.Id, root.AuthVersion, input))
	key := uuid.NewString()
	receipt := MCPSubscriptionReceipt{OwnerID: operator.Id, RequestKey: key, UserID: root.Id, Operation: MCPSubscriptionAssign, PlanID: 4, SubscriptionID: 8}
	require.NoError(t, DB.Create(&receipt).Error)
	receipt.OwnerID, receipt.UserID = root.Id, operator.Id
	require.NoError(t, DB.Create(&receipt).Error)
	require.NoError(t, DB.Create(&MCPAPIKeyCreateReceipt{OwnerID: operator.Id, RequestKey: key, TokenID: 22}).Error)
	require.NoError(t, DB.Create(&MCPRedemptionReceipt{OwnerID: operator.Id, RequestKey: key, CredentialID: cred.ID, IssuedIDs: "[3]"}).Error)

	require.NoError(t, HardDeleteUserById(operator.Id))
	replacement := User{Id: operator.Id, Username: "replacement", AffCode: "s-new", Role: operator.Role, AuthVersion: operator.AuthVersion, Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(&replacement).Error)
	_, _, err = ResolveMCPOAuthAccess(ctx, pair.AccessToken, binding.Resource)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	_, err = RefreshMCPOAuth(ctx, pair.RefreshToken, binding.ClientID, binding.Resource)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	require.ErrorIs(t, ValidateMCPBrowserSession(ctx, replacement.Id, replacement.Role, replacement.AuthVersion, binding.SessionID, binding.SessionVersion), ErrMCPCredentialInvalid)
	var count int64
	require.NoError(t, DB.Model(&MCPAPIKeyCreateReceipt{}).Where("owner_id = ?", replacement.Id).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.Model(&MCPRedemptionReceipt{}).Where("owner_id = ? AND credential_id = ? AND issued_ids = ?", replacement.Id, cred.ID, "[3]").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, DB.Model(&MCPSubscriptionReceipt{}).Where("request_key = ? AND archived_at > 0 AND subscription_id = ?", key, 8).Count(&count).Error)
	assert.EqualValues(t, 2, count)

	newGrant := MCPCredential{OwnerID: replacement.Id, OwnerRole: replacement.Role, OwnerAuthVersion: replacement.AuthVersion, Name: "new subscription admin", Scopes: MCPToolScopes{MCPDashboardAPIScope}}
	issueMCPTestAccess(t, &newGrant, newGrant.Scopes)
	_, _, err = ApplyMCPSubscription(ctx, newGrant, MCPSubscriptionAssign, key, root.Id, 4, false)
	require.ErrorIs(t, err, ErrMCPSubscriptionRequestConflict)
	_, _, _, err = GrantMCPSurveyReward(ctx, &grant, replacement.Id, input[0].SubmissionID)
	require.ErrorIs(t, err, ErrSurveyUnavailable)
	require.ErrorIs(t, ImportMCPSurveyEvidence(ctx, campaign.ID, root.Id, root.AuthVersion, input), ErrSurveyConflict)
	require.NoError(t, DB.First(&replacement, replacement.Id).Error)
	assert.Zero(t, replacement.Quota)
}

func TestMCPOrphanUpgradeKeepsRestorableOwnershipAndPaymentHistory(t *testing.T) {
	active := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&MCPAPIKeyCreateReceipt{}, &MCPSurveyEvidence{}, &MCPSubscriptionReceipt{}, &mcpAccountArchiveMigration{}))
	soft := User{Username: "restorable", AffCode: "restore", Status: common.UserStatusEnabled}
	require.NoError(t, DB.Create(&soft).Error)
	require.NoError(t, DB.Delete(&soft).Error)
	missing := soft.Id + 100
	key := uuid.NewString()
	for _, id := range []int{active.Id, soft.Id, missing} {
		require.NoError(t, DB.Create(&MCPAPIKeyCreateReceipt{OwnerID: id, RequestKey: key, TokenID: id}).Error)
		require.NoError(t, DB.Create(&MCPSubscriptionReceipt{OwnerID: id, UserID: active.Id, RequestKey: key, PlanID: 4, SubscriptionID: 73}).Error)
	}
	event := MCPSurveyEvidence{CampaignID: 5, UserID: missing, Status: SurveyRewardCredited, SettledBy: active.Id, SettledAt: 63}
	require.NoError(t, DB.Create(&event).Error)
	require.NoError(t, archiveMCPOrphanAccounts(DB))
	var count int64
	require.NoError(t, DB.Model(&MCPAPIKeyCreateReceipt{}).Where("owner_id IN ?", []int{active.Id, soft.Id}).Count(&count).Error)
	assert.EqualValues(t, 2, count)
	require.NoError(t, DB.Model(&MCPAPIKeyCreateReceipt{}).Where("owner_id = ?", missing).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.Model(&MCPSubscriptionReceipt{}).Where("subscription_id = ? AND archived_at > 0", 73).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, DB.Model(&MCPSubscriptionReceipt{}).Where("owner_id IN ? AND archived_at = 0", []int{active.Id, soft.Id}).Count(&count).Error)
	assert.EqualValues(t, 2, count)
	require.NoError(t, DB.First(&event, event.ID).Error)
	assert.Positive(t, event.ArchivedAt)
	assert.Equal(t, SurveyRewardCredited, event.Status)
	assert.EqualValues(t, 63, event.SettledAt)
	// Later normal startups only read the migration marker; account deletion
	// maintains the invariant transactionally after this upgrade.
	require.NoError(t, archiveMCPOrphanAccounts(DB))
	var after MCPSurveyEvidence
	require.NoError(t, DB.First(&after, event.ID).Error)
	assert.Equal(t, event, after)
}
