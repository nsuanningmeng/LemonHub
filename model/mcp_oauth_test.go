package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const mcpOAuthTestResource = "https://site.example/mcp"
const mcpOAuthTestVerifier = "xwMnUODLM3uvoNIStUjzUTineVCBPNHrICjV221yN08"

func mcpTestBinding(t *testing.T, cred *MCPCredential) MCPOAuthBinding {
	t.Helper()
	issuer := strings.TrimSuffix(mcpOAuthTestResource, "/mcp")
	t.Setenv("MCP_OAUTH_ISSUER", issuer)
	t.Setenv("MCP_OAUTH_CLIENT_ID", "bot")
	t.Setenv("MCP_OAUTH_REDIRECT_URI", "https://bot.example/callback")
	t.Setenv("MCP_OAUTH_CLIENT_SECRET", "")
	trusted, secure, secret := common.SessionCookieTrustedURLs, common.SessionCookieSecure, common.SessionSecret
	t.Cleanup(func() {
		common.SessionCookieTrustedURLs, common.SessionCookieSecure, common.SessionSecret = trusted, secure, secret
	})
	common.SessionCookieTrustedURLs, common.SessionCookieSecure, common.SessionSecret = []string{issuer}, true, strings.Repeat("k", 48)
	sum := sha256.Sum256([]byte(mcpOAuthTestVerifier))
	var nonce [32]byte
	rand.Read(nonce[:])
	s := UserSession{SID: uuid.NewString(), UserID: cred.OwnerID, Version: 1, UserAuthVersion: cred.OwnerAuthVersion, Status: UserSessionStatusActive, LoginMethod: "password", ExpiresAt: common.GetTimestamp() + 3600}
	require.NoError(t, DB.AutoMigrate(&UserSession{}, &AuthFlow{}))
	require.NoError(t, DB.Create(&s).Error)
	list, err := ListMCPCredentials(t.Context(), cred.OwnerID)
	require.NoError(t, err)
	var revision string
	for _, row := range list {
		if row.ID == cred.ID {
			revision = row.Revision
			break
		}
	}
	require.NotEmpty(t, revision)
	return MCPOAuthBinding{ClientID: "bot", RedirectURI: "https://bot.example/callback", Resource: mcpOAuthTestResource,
		CredentialRevision: revision, CodeChallenge: base64.RawURLEncoding.EncodeToString(sum[:]), SessionID: s.SID, SessionVersion: s.Version, ConsentRequest: base64.RawURLEncoding.EncodeToString(nonce[:]), ConsentExpiresAt: common.GetTimestamp() + 600}
}

func issueMCPTestAccess(t *testing.T, cred *MCPCredential, scopes []string) string {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, CreateMCPOAuthDelegation(ctx, cred, scopes))
	binding := mcpTestBinding(t, cred)
	code, err := AuthorizeMCPOAuth(ctx, cred.OwnerID, cred.OwnerRole, cred.OwnerAuthVersion, cred.ID, binding)
	require.NoError(t, err)
	pair, err := ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, binding.ClientID, binding.RedirectURI, binding.Resource)
	require.NoError(t, err)
	resolved, _, err := ResolveMCPOAuthAccess(ctx, pair.AccessToken, binding.Resource)
	require.NoError(t, err)
	*cred = *resolved
	return pair.AccessToken
}

func TestMCPOAuthRotationAndCodeReplay(t *testing.T) {
	for _, replay := range []string{"code", "oldest refresh"} {
		t.Run(replay, func(t *testing.T) {
			ctx := t.Context()
			user := setupMCPCredentialTest(t)
			cred := MCPCredential{Name: "ops", OwnerID: user.Id, OwnerRole: user.Role, OwnerAuthVersion: user.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}}
			require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, cred.Scopes))
			binding := mcpTestBinding(t, &cred)
			code, err := AuthorizeMCPOAuth(ctx, user.Id, user.Role, user.AuthVersion, cred.ID, binding)
			require.NoError(t, err)
			for _, inputs := range []struct{ verifier, client, redirect, resource string }{
				{strings.Repeat("b", 43), binding.ClientID, binding.RedirectURI, binding.Resource},
				{mcpOAuthTestVerifier, "BOT", binding.RedirectURI, binding.Resource},
				{mcpOAuthTestVerifier, binding.ClientID, binding.RedirectURI + "/", binding.Resource},
				{mcpOAuthTestVerifier, binding.ClientID, binding.RedirectURI, binding.Resource + "/"},
			} {
				_, err := ExchangeMCPOAuthCode(ctx, code, inputs.verifier, inputs.client, inputs.redirect, inputs.resource)
				require.ErrorIs(t, err, ErrMCPCredentialInvalid)
			}
			first, err := ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, binding.ClientID, binding.RedirectURI, binding.Resource)
			require.NoError(t, err)
			require.EqualValues(t, 900, first.ExpiresIn)
			principal, _, err := ResolveMCPOAuthAccess(ctx, first.AccessToken, binding.Resource)
			require.NoError(t, err)
			require.NoError(t, RevalidateMCPCredential(ctx, principal))
			for _, wrong := range []string{code, first.RefreshToken, "mcp_" + strings.Repeat("x", 48)} {
				_, _, err = ResolveMCPOAuthAccess(ctx, wrong, binding.Resource)
				require.ErrorIs(t, err, ErrMCPCredentialInvalid)
			}
			_, _, err = ResolveMCPOAuthAccess(ctx, first.AccessToken, binding.Resource+"/")
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
			_, err = RefreshMCPOAuth(ctx, first.RefreshToken, "foreign", binding.Resource)
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
			// The known family handle is not enough to revoke the connection.
			pieces := strings.Split(first.RefreshToken, ".")
			pieces[1] = strings.Repeat("a", 48)
			_, err = RefreshMCPOAuth(ctx, strings.Join(pieces, "."), binding.ClientID, binding.Resource)
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
			second, err := RefreshMCPOAuth(ctx, first.RefreshToken, binding.ClientID, binding.Resource)
			require.NoError(t, err)
			require.ErrorIs(t, RevalidateMCPCredential(ctx, principal), ErrMCPCredentialInvalid)
			third, err := RefreshMCPOAuth(ctx, second.RefreshToken, binding.ClientID, binding.Resource)
			require.NoError(t, err)
			if replay == "code" {
				_, err = ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, binding.ClientID, binding.RedirectURI, binding.Resource)
			} else {
				_, err = RefreshMCPOAuth(ctx, first.RefreshToken, binding.ClientID, binding.Resource)
			}
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
			_, _, err = ResolveMCPOAuthAccess(ctx, third.AccessToken, binding.Resource)
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
			_, err = RefreshMCPOAuth(ctx, third.RefreshToken, binding.ClientID, binding.Resource)
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
		})
	}
}

func TestMCPOAuthConsentRequiresLiveBrowserAndOwner(t *testing.T) {
	user := setupMCPCredentialTest(t)
	ctx := t.Context()
	cred := MCPCredential{Name: "ops", OwnerID: user.Id, OwnerRole: user.Role, OwnerAuthVersion: user.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}}
	require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, cred.Scopes))
	binding := mcpTestBinding(t, &cred)
	_, err := AuthorizeMCPOAuth(ctx, user.Id+1, user.Role, user.AuthVersion, cred.ID, binding)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	require.NoError(t, DB.Model(&UserSession{}).Where("sid = ?", binding.SessionID).Update("status", UserSessionStatusRevoked).Error)
	_, err = AuthorizeMCPOAuth(ctx, user.Id, user.Role, user.AuthVersion, cred.ID, binding)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	binding = mcpTestBinding(t, &cred)
	useUserCacheMiniRedis(t)
	var signingOut UserSession
	require.NoError(t, DB.Where("sid = ?", binding.SessionID).Take(&signingOut).Error)
	require.NoError(t, writeUserSessionDenyFence(&signingOut, UserSessionStatusRevoking, common.GetTimestamp(), "logout"))
	require.ErrorIs(t, ValidateMCPBrowserSession(ctx, user.Id, user.Role, user.AuthVersion, binding.SessionID, binding.SessionVersion), ErrMCPCredentialInvalid)
	_, err = AuthorizeMCPOAuth(ctx, user.Id, user.Role, user.AuthVersion, cred.ID, binding)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	binding = mcpTestBinding(t, &cred)
	require.NoError(t, DB.Model(&cred).Update("oauth_enabled", nil).Error)
	_, err = AuthorizeMCPOAuth(ctx, user.Id, user.Role, user.AuthVersion, cred.ID, binding)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
}

func TestMCPOAuthApprovalRequiresCurrentDelegationRevision(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	ctx := t.Context()
	cred := MCPCredential{Name: "support", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}}
	existingAccess := issueMCPTestAccess(t, &cred, cred.Scopes)
	prompt := mcpTestBinding(t, &cred)
	for _, revision := range []string{"", strings.Repeat("x", 64)} {
		attempt := prompt
		attempt.CredentialRevision = revision
		code, err := AuthorizeMCPOAuth(ctx, owner.Id, owner.Role, owner.AuthVersion, cred.ID, attempt)
		require.ErrorIs(t, err, ErrMCPRecordChanged)
		assert.Empty(t, code)
	}
	// A failed consent must not replace the existing OAuth connection.
	_, _, err := ResolveMCPOAuthAccess(ctx, existingAccess, prompt.Resource)
	require.NoError(t, err)

	expanded := MCPToolScopes{"user_lookup", "redemption_create"}
	require.NoError(t, DB.Model(&cred).Update("scopes", expanded).Error)
	code, err := AuthorizeMCPOAuth(ctx, owner.Id, owner.Role, owner.AuthVersion, cred.ID, prompt)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	assert.Empty(t, code)
	// Rereading the current grant allows the browser to confirm its new tool
	// set using the same pending consent request.
	list, err := ListMCPCredentials(ctx, owner.Id)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.NotEqual(t, prompt.CredentialRevision, list[0].Revision)
	prompt.CredentialRevision = list[0].Revision
	code, err = AuthorizeMCPOAuth(ctx, owner.Id, owner.Role, owner.AuthVersion, cred.ID, prompt)
	require.NoError(t, err)
	pair, err := ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, prompt.ClientID, prompt.RedirectURI, prompt.Resource)
	require.NoError(t, err)
	resolved, _, err := ResolveMCPOAuthAccess(ctx, pair.AccessToken, prompt.Resource)
	require.NoError(t, err)
	assert.Equal(t, expanded, resolved.Scopes)
}

func TestMCPOAuthTokenAndDelegationExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		user := setupMCPCredentialTest(t)
		ctx := t.Context()
		cred := MCPCredential{Name: "ops", OwnerID: user.Id, OwnerRole: user.Role, OwnerAuthVersion: user.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}, ExpiresAt: common.GetTimestamp() + 1800}
		require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, cred.Scopes))
		binding := mcpTestBinding(t, &cred)
		code, err := AuthorizeMCPOAuth(ctx, user.Id, user.Role, user.AuthVersion, cred.ID, binding)
		require.NoError(t, err)
		time.Sleep(5 * time.Minute)
		_, err = ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, binding.ClientID, binding.RedirectURI, binding.Resource)
		require.ErrorIs(t, err, ErrMCPCredentialInvalid)
		binding = mcpTestBinding(t, &cred)
		code, err = AuthorizeMCPOAuth(ctx, user.Id, user.Role, user.AuthVersion, cred.ID, binding)
		require.NoError(t, err)
		first, err := ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, binding.ClientID, binding.RedirectURI, binding.Resource)
		require.NoError(t, err)
		time.Sleep(15 * time.Minute)
		_, _, err = ResolveMCPOAuthAccess(ctx, first.AccessToken, binding.Resource)
		require.ErrorIs(t, err, ErrMCPCredentialInvalid)
		pair, err := RefreshMCPOAuth(ctx, first.RefreshToken, binding.ClientID, binding.Resource)
		require.NoError(t, err)
		assert.EqualValues(t, 600, pair.ExpiresIn)
		_, _, err = ResolveMCPOAuthAccess(ctx, pair.AccessToken, binding.Resource)
		require.NoError(t, err)
		time.Sleep(10 * time.Minute)
		_, _, err = ResolveMCPOAuthAccess(ctx, pair.AccessToken, binding.Resource)
		require.ErrorIs(t, err, ErrMCPCredentialInvalid)
		_, err = RefreshMCPOAuth(ctx, pair.RefreshToken, binding.ClientID, binding.Resource)
		require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	})
}

func TestMCPOAuthChangedClientRegistrationRequiresConsent(t *testing.T) {
	user := setupMCPCredentialTest(t)
	ctx := t.Context()
	cred := MCPCredential{Name: "ops", OwnerID: user.Id, OwnerRole: user.Role, OwnerAuthVersion: user.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}}
	require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, cred.Scopes))
	b := mcpTestBinding(t, &cred)
	code, err := AuthorizeMCPOAuth(ctx, user.Id, user.Role, user.AuthVersion, cred.ID, b)
	require.NoError(t, err)
	pair, err := ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, b.ClientID, b.RedirectURI, b.Resource)
	require.NoError(t, err)
	principal, _, err := ResolveMCPOAuthAccess(ctx, pair.AccessToken, b.Resource)
	require.NoError(t, err)
	for _, changed := range []struct{ name, value string }{
		{"MCP_OAUTH_CLIENT_ID", "successor"},
		{"MCP_OAUTH_REDIRECT_URI", b.RedirectURI + "/new"},
		{"MCP_OAUTH_CLIENT_SECRET", strings.Repeat("a", 48)},
	} {
		t.Run(changed.name, func(t *testing.T) {
			t.Setenv(changed.name, changed.value)
			cfg, ok := common.GetMCPOAuthConfig()
			require.True(t, ok)
			_, _, err := ResolveMCPOAuthAccess(ctx, pair.AccessToken, b.Resource)
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
			require.ErrorIs(t, RevalidateMCPCredential(ctx, principal), ErrMCPCredentialInvalid)
			_, err = RefreshMCPOAuth(ctx, pair.RefreshToken, cfg.ClientID, b.Resource)
			require.ErrorIs(t, err, ErrMCPCredentialInvalid)
		})
	}
}

func TestMCPOAuthConcurrentRefreshRevokesWinningFamily(t *testing.T) {
	user := setupMCPCredentialTest(t)
	ctx := t.Context()
	cred := MCPCredential{Name: "ops", OwnerID: user.Id, OwnerRole: user.Role, OwnerAuthVersion: user.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}}
	require.NoError(t, CreateMCPOAuthDelegation(ctx, &cred, cred.Scopes))
	b := mcpTestBinding(t, &cred)
	code, err := AuthorizeMCPOAuth(ctx, user.Id, user.Role, user.AuthVersion, cred.ID, b)
	require.NoError(t, err)
	first, err := ExchangeMCPOAuthCode(ctx, code, mcpOAuthTestVerifier, b.ClientID, b.RedirectURI, b.Resource)
	require.NoError(t, err)
	type delivery struct {
		pair *MCPOAuthTokenPair
		err  error
	}
	done := make(chan delivery, 2)
	for range 2 {
		go func() {
			pair, err := RefreshMCPOAuth(ctx, first.RefreshToken, b.ClientID, b.Resource)
			done <- delivery{pair, err}
		}()
	}
	a, bResult := <-done, <-done
	if a.err != nil {
		a, bResult = bResult, a
	}
	require.NoError(t, a.err)
	require.NotNil(t, a.pair)
	require.ErrorIs(t, bResult.err, ErrMCPCredentialInvalid)
	_, _, err = ResolveMCPOAuthAccess(ctx, a.pair.AccessToken, b.Resource)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	_, err = RefreshMCPOAuth(ctx, a.pair.RefreshToken, b.ClientID, b.Resource)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
}

func TestMCPOAuthDeadlineWhileCheckingOwner(t *testing.T) {
	for _, operation := range []string{"authenticate", "revalidate"} {
		t.Run(operation, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				user := setupMCPCredentialTest(t)
				ctx := t.Context()
				cred := MCPCredential{Name: "ops", OwnerID: user.Id, OwnerRole: user.Role, OwnerAuthVersion: user.AuthVersion, Scopes: MCPToolScopes{"user_lookup"}}
				token := issueMCPTestAccess(t, &cred, cred.Scopes)
				time.Sleep(time.Until(time.Unix(cred.OAuthAccessExpiresAt-1, 0)))
				require.NoError(t, DB.Callback().Query().After("gorm:query").Register("test:mcp_slow_owner_lookup", func(tx *gorm.DB) {
					if tx.Statement.Table == "users" {
						time.Sleep(time.Second)
					}
				}))
				if operation == "authenticate" {
					_, _, err := ResolveMCPOAuthAccess(ctx, token, mcpOAuthTestResource)
					require.ErrorIs(t, err, ErrMCPCredentialInvalid)
				} else {
					require.ErrorIs(t, RevalidateMCPCredential(ctx, &cred), ErrMCPCredentialInvalid)
				}
			})
		})
	}
}

func TestMCPOAuthRevocationDuringDashboardLookup(t *testing.T) {
	user := setupMCPCredentialTest(t)
	ctx := t.Context()
	cred := MCPCredential{Name: "ops", OwnerID: user.Id, OwnerRole: user.Role, OwnerAuthVersion: user.AuthVersion, Scopes: MCPToolScopes{MCPDashboardAPIScope}}
	issueMCPTestAccess(t, &cred, cred.Scopes)
	var revoked bool
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register("test:mcp_revoke_during_owner_lookup", func(tx *gorm.DB) {
		if !revoked && tx.Statement.Table == "users" {
			revoked = true
			tx.AddError(RevokeMCPCredential(ctx, user.Id, cred.ID))
		}
	}))
	owner, err := MCPDashboardOwner(ctx, &cred)
	require.True(t, revoked)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)
	require.Nil(t, owner)
}
