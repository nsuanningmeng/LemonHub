package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mcpEditTestSession(t *testing.T, cred *MCPCredential) (MCPOAuthBinding, MCPManagerSession) {
	t.Helper()
	binding := mcpTestBinding(t, cred)
	return binding, MCPManagerSession{OwnerID: cred.OwnerID, Role: cred.OwnerRole, AuthVersion: cred.OwnerAuthVersion, SessionID: binding.SessionID, SessionVersion: binding.SessionVersion}
}

func TestMCPCredentialEditPreservesTokensAcrossEquivalentScopeSets(t *testing.T) {
	ctx := t.Context()
	owner := setupMCPCredentialTest(t)
	cred := MCPCredential{Name: "operations", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: MCPToolScopes{"user_lookup", "logs_query"}}
	access := issueMCPTestAccess(t, &cred, cred.Scopes)
	binding, manager := mcpEditTestSession(t, &cred)
	reordered := []string{"logs_query", "user_lookup"}
	saved, reconnect, err := UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: binding.CredentialRevision, Scopes: &reordered}, reordered)
	require.NoError(t, err)
	assert.False(t, reconnect)
	assert.Equal(t, binding.CredentialRevision, saved.Revision)
	assert.Equal(t, cred.Scopes, saved.Scopes)
	assert.Empty(t, saved.SecretHash)
	name := "  operations  "
	saved, reconnect, err = UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: saved.Revision, Name: &name, ExpiresAt: &cred.ExpiresAt}, nil)
	require.NoError(t, err)
	assert.False(t, reconnect)
	assert.Equal(t, binding.CredentialRevision, saved.Revision)
	authenticated, _, err := ResolveMCPOAuthAccess(ctx, access, binding.Resource)
	require.NoError(t, err)
	assert.Equal(t, cred.SecretHash, authenticated.SecretHash)

	// Failed multi-field updates must leave both the live grant and its version intact.
	newName := "weekend"
	past := common.GetTimestamp() - 1
	tooLate := past + 91*mcpDaySeconds
	duplicate, disallowed, mixed := []string{"user_lookup", "user_lookup"}, []string{"unavailable"}, []string{MCPDashboardAPIScope, "user_lookup"}
	for _, tc := range []struct {
		scopes    *[]string
		expiresAt *int64
		expected  error
	}{
		{scopes: &duplicate, expected: ErrMCPScopes},
		{scopes: &disallowed, expected: ErrMCPScopes},
		{scopes: &mixed, expected: ErrMCPScopes},
		{expiresAt: &past, expected: ErrMCPExpiry},
		{expiresAt: &tooLate, expected: ErrMCPExpiry},
	} {
		_, _, err = UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: saved.Revision, Name: &newName, Scopes: tc.scopes, ExpiresAt: tc.expiresAt}, []string{"user_lookup", "logs_query", MCPDashboardAPIScope})
		require.ErrorIs(t, err, tc.expected)
	}
	list, err := ListMCPCredentials(ctx, owner.Id)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, cred.Name, list[0].Name)
	assert.Equal(t, binding.CredentialRevision, list[0].Revision)
	_, _, err = ResolveMCPOAuthAccess(ctx, access, binding.Resource)
	require.NoError(t, err)
}

func TestMCPCredentialEditSerializesConcurrentFormsAndRejectsABA(t *testing.T) {
	ctx := t.Context()
	owner := setupMCPCredentialTest(t)
	cred := MCPCredential{Name: "operations", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}}
	require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, cred.Scopes))
	binding, manager := mcpEditTestSession(t, &cred)
	type editResult struct {
		credential *MCPCredential
		err        error
	}
	start := make(chan struct{})
	results := make(chan editResult, 2)
	for _, name := range []string{"east", "west"} {
		go func(name string) {
			<-start
			saved, _, err := UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: binding.CredentialRevision, Name: &name}, nil)
			results <- editResult{saved, err}
		}(name)
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	require.NoError(t, first.err)
	require.ErrorIs(t, second.err, ErrMCPRecordChanged)
	assert.NotEqual(t, binding.CredentialRevision, first.credential.Revision)
	reverted, reconnect, err := UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: first.credential.Revision, Name: &cred.Name}, nil)
	require.NoError(t, err)
	assert.False(t, reconnect)
	assert.Equal(t, cred.Name, reverted.Name)
	assert.NotEqual(t, binding.CredentialRevision, reverted.Revision)
	_, _, err = UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: binding.CredentialRevision, Name: &first.credential.Name}, nil)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
}

func TestMCPCredentialEditRejectsRecreatedConnectionAtSameID(t *testing.T) {
	ctx := t.Context()
	owner := setupMCPCredentialTest(t)
	cred := MCPCredential{Name: "operations", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}}
	require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, cred.Scopes))
	binding, manager := mcpEditTestSession(t, &cred)
	require.NoError(t, RevokeMCPCredential(ctx, owner.Id, cred.ID))
	replacement := cred
	replacement.SecretHash = strings.Repeat("a", 64)
	require.NoError(t, DB.Create(&replacement).Error)
	list, err := ListMCPCredentials(ctx, owner.Id)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.NotEqual(t, binding.CredentialRevision, list[0].Revision)
	assert.Empty(t, list[0].SecretHash)
	assert.Equal(t, owner.Role, list[0].OwnerRole)
	assert.Equal(t, owner.AuthVersion, list[0].OwnerAuthVersion)
	js, err := common.Marshal(list)
	require.NoError(t, err)
	assert.NotContains(t, string(js), replacement.SecretHash)
	name := "replacement"
	_, _, err = UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: binding.CredentialRevision, Name: &name}, nil)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	_, err = AuthorizeMCPOAuth(ctx, owner.Id, owner.Role, owner.AuthVersion, cred.ID, binding)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
}

func TestMCPCredentialEditRetainsSurveyCutoffAndRequiresLiveSession(t *testing.T) {
	ctx := t.Context()
	owner := setupMCPCredentialTest(t)
	require.NoError(t, DB.Model(&owner).Update("role", common.RoleRootUser).Error)
	campaign := MCPSurveyCampaign{CampaignKey: "alpha", Title: "Alpha", QuotaUnits: 2, CreatedBy: owner.Id, EndsAt: common.GetTimestamp() + 3600}
	require.NoError(t, DB.Create(&campaign).Error)
	scopes := []string{mcpGrantScope, "user_lookup"}
	cred := MCPCredential{Name: "rewards", OwnerID: owner.Id, OwnerRole: common.RoleRootUser, OwnerAuthVersion: owner.AuthVersion, Scopes: scopes, SurveyCampaignID: campaign.ID}
	require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, scopes))
	binding, manager := mcpEditTestSession(t, &cred)
	require.NoError(t, DB.Model(&campaign).Update("closed_at", common.GetTimestamp()).Error)
	newName := "completed"
	saved, reconnect, err := UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: binding.CredentialRevision, Name: &newName}, nil)
	require.NoError(t, err)
	assert.False(t, reconnect)
	reduced := []string{"user_lookup"}
	_, _, err = UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: saved.Revision, Scopes: &reduced}, scopes)
	require.ErrorIs(t, err, ErrMCPCampaign)
	extended := cred.ExpiresAt + 60
	retained := []string{mcpGrantScope}
	saved, reconnect, err = UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: saved.Revision, Scopes: &retained, ExpiresAt: &extended}, scopes)
	require.NoError(t, err)
	require.True(t, reconnect)
	assert.Equal(t, campaign.ID, saved.SurveyCampaignID)
	assert.Equal(t, campaign.EndsAt, saved.SurveyGrantEndsAt)
	assert.Equal(t, cred.ID, saved.ID)
	var actual MCPCredential
	require.NoError(t, DB.First(&actual, cred.ID).Error)
	assert.Equal(t, cred.SecretHash, actual.SecretHash)

	// A published sign-out must reject an edit even before its SQL revocation commits.
	useUserCacheMiniRedis(t)
	var session UserSession
	require.NoError(t, DB.Where("sid = ?", manager.SessionID).Take(&session).Error)
	require.NoError(t, writeUserSessionDenyFence(&session, UserSessionStatusRevoking, common.GetTimestamp(), "logout"))
	_, _, err = UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: saved.Revision, Name: &cred.Name}, nil)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	list, err := ListMCPCredentials(ctx, owner.Id)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, saved.Revision, list[0].Revision)
	assert.Equal(t, saved.Name, list[0].Name)
}
