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
	secret, err := IssueMCPCredential(t.Context(), &credential, []string{"logs_query", "channels_list"})
	require.NoError(t, err)
	require.NotEmpty(t, secret)
	stored, actor, err := ResolveMCPCredential(t.Context(), secret)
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
	_, _, err = ResolveMCPCredential(t.Context(), secret)
	require.NoError(t, err)
	require.NoError(t, RevokeMCPCredential(t.Context(), owner.Id, credential.ID))
	require.ErrorIs(t, RevalidateMCPCredential(t.Context(), stored), ErrMCPCredentialInvalid)
	_, _, err = ResolveMCPCredential(t.Context(), secret)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	require.NoError(t, RevokeMCPCredential(t.Context(), owner.Id, credential.ID))
}

func TestMCPCredentialExpiredOrChangedAccountCannotAuthenticate(t *testing.T) {
	for _, change := range []string{"expired", "disabled", "role", "version", "pending version", "site", "deleted"} {
		t.Run(change, func(t *testing.T) {
			owner := setupMCPCredentialTest(t)
			credential := MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Name: "read", Scopes: MCPToolScopes{"logs_query"}}
			secret, err := IssueMCPCredential(t.Context(), &credential, []string{"logs_query"})
			require.NoError(t, err)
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
			_, _, err = ResolveMCPCredential(t.Context(), secret)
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
		_, err := IssueMCPCredential(t.Context(), &credential, tools)
		require.ErrorIs(t, err, ErrMCPScopes)
	}
	credential.Scopes = MCPToolScopes{mcpGrantScope}
	credential.SurveyCampaignID = 1
	_, err := IssueMCPCredential(t.Context(), &credential, tools)
	require.ErrorIs(t, err, ErrMCPCampaign)

	require.NoError(t, DB.Model(&owner).Update("role", common.RoleRootUser).Error)
	credential.OwnerRole = common.RoleRootUser
	_, err = IssueMCPCredential(t.Context(), &credential, tools)
	require.ErrorIs(t, err, ErrMCPCampaign)
	campaign := MCPSurveyCampaign{CampaignKey: "alpha", Title: "Alpha", QuotaUnits: 2, CreatedBy: owner.Id, EndsAt: common.GetTimestamp() + 3600}
	require.NoError(t, DB.Create(&campaign).Error)
	credential.SurveyCampaignID = 0
	_, err = IssueMCPCredential(t.Context(), &credential, tools)
	require.ErrorIs(t, err, ErrMCPCampaign)
	credential.SurveyCampaignID = campaign.ID
	secret, err := IssueMCPCredential(t.Context(), &credential, tools)
	require.NoError(t, err)
	stored, _, err := ResolveMCPCredential(t.Context(), secret)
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
	_, err := IssueMCPCredential(t.Context(), &credential, tools)
	require.ErrorIs(t, err, ErrMCPScopes)
	credential.Scopes = MCPToolScopes{MCPDashboardAPIScope}
	secret, err := IssueMCPCredential(t.Context(), &credential, tools)
	require.NoError(t, err)
	current, err := MCPDashboardOwner(t.Context(), credential.ID, owner.Id)
	require.NoError(t, err)
	assert.Equal(t, owner.Id, current.Id)
	_, err = MCPDashboardOwner(t.Context(), credential.ID, owner.Id+1)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	require.NoError(t, DB.Model(&credential).Update("scopes", MCPToolScopes(tools)).Error)
	_, _, err = ResolveMCPCredential(t.Context(), secret)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	_, err = MCPDashboardOwner(t.Context(), credential.ID, owner.Id)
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
