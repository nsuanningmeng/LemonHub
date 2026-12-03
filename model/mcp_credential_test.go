package model

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func setupMCPCredentialTest(t *testing.T) User {
	t.Helper()
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&MCPCredential{}, &MCPSurveyCampaign{}))
	redisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = redisEnabled })
	owner := User{Username: "mcp-owner", Password: "unused", Role: common.RoleAdminUser, AuthVersion: 1}
	require.NoError(t, db.Create(&owner).Error)
	return owner
}

func TestMCPCredentialOwnerScopeAndRevocation(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	credential := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "logs", Scopes: MCPToolScopes{"logs_query"}}
	secret := issueMCPTestAccess(t, &credential, []string{"logs_query", "channels_list"})
	require.NotEmpty(t, secret)
	stored, actor, err := ResolveMCPOAuthAccess(t.Context(), secret, mcpOAuthTestResource)
	require.NoError(t, err)
	assert.Equal(t, owner.Id, actor.Id)
	require.NoError(t, RevalidateMCPCredential(t.Context(), stored))
	assert.True(t, stored.Allows("logs_query"))
	assert.False(t, stored.Allows("channels_list"))
	assert.False(t, stored.Allows("*"))
	assert.NotEqual(t, secret, stored.SecretHash)
	require.Len(t, stored.SecretHash, 64)

	list, err := ListMCPCredentials(t.Context(), owner.Id)
	require.NoError(t, err)
	require.Len(t, list, 1)
	body, err := common.Marshal(list)
	require.NoError(t, err)
	assert.NotContains(t, string(body), stored.SecretHash)
	assert.NotContains(t, string(body), secret)
	assert.Equal(t, MCPToolScopes{"logs_query"}, list[0].Scopes)

	foreign, err := ListMCPCredentials(t.Context(), owner.Id+1)
	require.NoError(t, err)
	assert.Empty(t, foreign)
	require.NoError(t, RevokeMCPCredential(t.Context(), owner.Id+1, credential.ID))
	_, _, err = ResolveMCPOAuthAccess(t.Context(), secret, mcpOAuthTestResource)
	require.NoError(t, err)
	require.NoError(t, RevokeMCPCredential(t.Context(), owner.Id, credential.ID))
	require.ErrorIs(t, RevalidateMCPCredential(t.Context(), stored), ErrMCPCredentialInvalid)
	_, _, err = ResolveMCPOAuthAccess(t.Context(), secret, mcpOAuthTestResource)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	require.NoError(t, RevokeMCPCredential(t.Context(), owner.Id, credential.ID))
}

func TestMCPCredentialExpiredOrChangedAccountCannotAuthenticate(t *testing.T) {
	for _, change := range []string{"expired", "disabled", "role", "version", "pending version", "site", "deleted"} {
		t.Run(change, func(t *testing.T) {
			owner := setupMCPCredentialTest(t)
			credential := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "read", Scopes: MCPToolScopes{"logs_query"}}
			secret := issueMCPTestAccess(t, &credential, []string{"logs_query"})
			var err error
			switch change {
			case "expired":
				err = DB.Model(&credential).Update("expires_at", time.Now().Unix()).Error
			case "disabled":
				err = DB.Model(&owner).Update("status", common.UserStatusDisabled).Error
			case "role":
				err = DB.Model(&owner).Update("role", common.RoleRootUser).Error
			case "version":
				err = DB.Model(&owner).Update("auth_version", 2).Error
			case "pending version":
				useUserCacheMiniRedis(t)
				err = SetUserAuthVersionFence(owner.Id, owner.AuthVersion+1)
			case "site":
				err = DB.Model(&owner).Update("site_id", 9).Error
			case "deleted":
				err = DB.Delete(&owner).Error
			}
			require.NoError(t, err)
			require.ErrorIs(t, RevalidateMCPCredential(t.Context(), &credential), ErrMCPCredentialInvalid)
			_, _, err = ResolveMCPOAuthAccess(t.Context(), secret, mcpOAuthTestResource)
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
		})
	}
}

func TestMCPCredentialCannotDelegateUnavailableToolsOrUnboundSurvey(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	const read = "logs_query"
	tools := []string{read, mcpGrantScope}
	credential := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "ops"}
	for _, scopes := range []MCPToolScopes{nil, {"*"}, {read, read}, {"unavailable"}} {
		credential.Scopes = scopes
		err := CreateMCPOAuthDelegation(t.Context(), &credential, tools)
		require.ErrorIs(t, err, ErrMCPScopes)
	}
	credential.Scopes = MCPToolScopes{mcpGrantScope}
	credential.SurveyCampaignID = 1
	err := CreateMCPOAuthDelegation(t.Context(), &credential, tools)
	require.ErrorIs(t, err, ErrMCPCampaign)

	require.NoError(t, DB.Model(&owner).Update("role", common.RoleRootUser).Error)
	credential.OwnerRole = common.RoleRootUser
	err = CreateMCPOAuthDelegation(t.Context(), &credential, tools)
	require.ErrorIs(t, err, ErrMCPCampaign)
	campaign := MCPSurveyCampaign{CampaignKey: "alpha", Title: "Alpha", QuotaUnits: 2, CreatedBy: owner.Id, EndsAt: common.GetTimestamp() + 3600}
	require.NoError(t, DB.Create(&campaign).Error)
	credential.SurveyCampaignID = 0
	err = CreateMCPOAuthDelegation(t.Context(), &credential, tools)
	require.ErrorIs(t, err, ErrMCPCampaign)
	credential.SurveyCampaignID = campaign.ID
	secret := issueMCPTestAccess(t, &credential, tools)
	stored, _, err := ResolveMCPOAuthAccess(t.Context(), secret, mcpOAuthTestResource)
	require.NoError(t, err)
	assert.Equal(t, campaign.ID, stored.SurveyCampaignID)
}

func TestMCPSecretNeverReachesPATRelayKeyQueriesOrCache(t *testing.T) {
	db := setupModelSafetyDB(t)
	redis := useUserCacheMiniRedis(t)
	var queries int
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:count_misplaced_auth_queries", func(*gorm.DB) { queries++ }))
	commands := redis.CommandCount()

	fake := "mcp_" + strings.Repeat("x", 48)
	for _, input := range []string{fake, "sk-" + fake, "Bearer " + fake, "BEARER " + fake} {
		user, err := ValidateAccessToken(input)
		require.NoError(t, err)
		assert.Nil(t, user)
		_, err = ValidateUserToken(input)
		require.ErrorIs(t, err, ErrTokenInvalid)
		for _, fromDB := range []bool{false, true} {
			_, err = GetTokenByKey(input, fromDB)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		}
		_, err = cacheGetTokenByKey(input)
		require.ErrorIs(t, err, ErrTokenInvalid)
		found, total, err := SearchUserTokens(1, "", input, 0, 10)
		require.NoError(t, err)
		assert.Empty(t, found)
		assert.Zero(t, total)
	}
	assert.Zero(t, queries)
	assert.Equal(t, commands, redis.CommandCount())
}

func TestMCPDashboardScopeIsExclusiveAtIssueAndUse(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	tools := []string{MCPDashboardAPIScope, "logs_query"}
	credential := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "legacy", Scopes: tools}
	err := CreateMCPOAuthDelegation(t.Context(), &credential, tools)
	require.ErrorIs(t, err, ErrMCPScopes)
	credential.Scopes = MCPToolScopes{MCPDashboardAPIScope}
	secret := issueMCPTestAccess(t, &credential, tools)
	current, err := MCPDashboardOwner(t.Context(), &credential)
	require.NoError(t, err)
	assert.Equal(t, owner.Id, current.Id)
	foreign := credential
	foreign.OwnerID++
	_, err = MCPDashboardOwner(t.Context(), &foreign)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	require.NoError(t, DB.Model(&credential).Update("scopes", MCPToolScopes(tools)).Error)
	_, _, err = ResolveMCPOAuthAccess(t.Context(), secret, mcpOAuthTestResource)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	_, err = MCPDashboardOwner(t.Context(), &credential)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
}

func TestDashboardPATLookupAndRotationDoNotTraceSecretsInDebugMode(t *testing.T) {
	db := setupModelSafetyDB(t)
	user := &User{Username: "pat-owner", Password: "unused", AffCode: "pat-owner"}
	require.NoError(t, db.Create(user).Error)
	oldDebug := common.DebugEnabled
	common.DebugEnabled = true
	t.Cleanup(func() { common.DebugEnabled = oldDebug })
	var output bytes.Buffer
	DB = db.Session(&gorm.Session{Logger: newGormLogger(&output).LogMode(gormlogger.Info)})
	require.NoError(t, DB.Exec("SELECT ?", "trace-control").Error)
	require.Contains(t, output.String(), "trace-control")
	output.Reset()
	const fakePAT = "Unit_Test_Only_PAT_42"
	require.NoError(t, UpdateUserAccessToken(user.Id, fakePAT))
	alreadyIssued, err := DashboardPATExists(t.Context(), fakePAT)
	require.NoError(t, err)
	assert.True(t, alreadyIssued)
	found, err := ValidateAccessToken(fakePAT)
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, user.Id, found.Id)
	assert.NotContains(t, output.String(), fakePAT)
}

func TestMCPOAuthSQLiteUpgradeKeepsLegacyDelegationsAndUniqueTokenDigests(t *testing.T) {
	db := setupModelSafetyDB(t)
	const legacy = "CREATE TABLE mcp_credentials (" +
		"id integer PRIMARY KEY, owner_id integer NOT NULL, name varchar(80) NOT NULL, scopes text NOT NULL, " +
		"survey_campaign_id integer NOT NULL, survey_grant_ends_at bigint, created_at integer, expires_at bigint NOT NULL, " +
		"secret_hash char(64) UNIQUE NOT NULL, owner_role integer NOT NULL, owner_auth_version bigint NOT NULL)"
	require.NoError(t, db.Exec(legacy).Error)
	now := common.GetTimestamp()
	for _, name := range []string{"ops-a", "ops-b"} {
		require.NoError(t, db.Exec("INSERT INTO mcp_credentials (owner_id,name,scopes,survey_campaign_id,expires_at,secret_hash,owner_role,owner_auth_version) VALUES (?,?,?,?,?,?,?,?)",
			1, name, `["logs_query"]`, 0, now+600, mcpOAuthDigest(name), common.RoleAdminUser, 1).Error)
	}
	for range 2 {
		require.NoError(t, prepareMCPOAuthSQLiteColumns(db))
		require.NoError(t, db.AutoMigrate(&MCPCredential{}))
		require.NoError(t, retireLegacyMCPSecrets(db))
	}
	// This reproduces the v0.5.22 database contract following an executable
	// rollback, which checks the old digest and expiration independently.
	for _, name := range []string{"ops-a", "ops-b"} {
		var accepted int64
		require.NoError(t, db.Model(&MCPCredential{}).Where("secret_hash = ? AND expires_at > ?", mcpOAuthDigest(name), now).Count(&accepted).Error)
		assert.Zero(t, accepted)
	}
	rows, err := ListMCPCredentials(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "ops-b", rows[0].Name)
	assert.Equal(t, MCPToolScopes{"logs_query"}, rows[0].Scopes)
	assert.False(t, rows[0].OAuthEnabled)
	assert.False(t, rows[1].OAuthEnabled)
	for _, column := range []string{"oauth_access_hash", "oauth_family_hash", "oauth_code_hash"} {
		t.Run(column, func(t *testing.T) {
			digest := mcpOAuthDigest("duplicate")
			require.NoError(t, db.Model(&rows[0]).UpdateColumn(column, digest).Error)
			require.Error(t, db.Model(&rows[1]).UpdateColumn(column, digest).Error)
		})
	}
}

func TestMCPOAuthSQLiteUpgradeKeepsAnActiveConnectionEditable(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	ctx := t.Context()
	cred := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "live", Scopes: MCPToolScopes{"usage_logs"}}
	access := issueMCPTestAccess(t, &cred, cred.Scopes)
	binding := mcpTestBinding(t, &cred)
	manager := MCPManagerSession{OwnerID: owner.Id, Role: owner.Role, AuthVersion: owner.AuthVersion, SessionID: binding.SessionID, SessionVersion: binding.SessionVersion}
	// The previous OAuth schema already stored live tokens but had no edit generation.
	require.NoError(t, DB.Exec("ALTER TABLE mcp_credentials DROP COLUMN edit_version").Error)
	name := "renamed"
	for pass := range 2 {
		require.NoError(t, prepareMCPOAuthSQLiteColumns(DB))
		require.NoError(t, DB.AutoMigrate(&MCPCredential{}))
		require.NoError(t, retireLegacyMCPSecrets(DB))
		rows, err := ListMCPCredentials(ctx, owner.Id)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.NotEmpty(t, rows[0].Revision)
		resolved, _, err := ResolveMCPOAuthAccess(ctx, access, mcpOAuthTestResource)
		require.NoError(t, err)
		require.Equal(t, cred.ID, resolved.ID)
		if pass == 0 {
			updated, reauthorize, err := UpdateMCPOAuthDelegation(ctx, manager, cred.ID, MCPCredentialEdit{BaseRevision: rows[0].Revision, Name: &name}, nil)
			require.NoError(t, err)
			require.False(t, reauthorize)
			assert.Equal(t, cred.ID, updated.ID)
		} else {
			assert.Equal(t, name, rows[0].Name)
			assert.Equal(t, cred.Scopes, rows[0].Scopes)
		}
	}
}
