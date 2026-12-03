package router

import (
	"bytes"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

const (
	mcpTestClientID = "operations-bot"
	mcpTestCallback = "https://client.example/connect/callback"
)

func configureMCPOAuth(t *testing.T, issuer string) {
	t.Helper()
	previousSecret, previousSecure, previousTrusted := common.SessionSecret, common.SessionCookieSecure, common.SessionCookieTrustedURLs
	common.SessionSecret = "mcp-oauth-integration-test-session-secret"
	common.SessionCookieSecure = true
	common.SessionCookieTrustedURLs = []string{issuer}
	t.Cleanup(func() {
		common.SessionSecret, common.SessionCookieSecure, common.SessionCookieTrustedURLs = previousSecret, previousSecure, previousTrusted
	})
	t.Setenv("MCP_OAUTH_ISSUER", issuer)
	t.Setenv("MCP_OAUTH_CLIENT_ID", mcpTestClientID)
	t.Setenv("MCP_OAUTH_REDIRECT_URI", mcpTestCallback)
	t.Setenv("MCP_OAUTH_CLIENT_SECRET", "")
}

func exchangeMCPTestDelegation(t *testing.T, credential *model.MCPCredential, owner model.User, issuer string) *model.MCPOAuthTokenPair {
	t.Helper()
	login, err := service.CreateLoginSession(owner.Id, "password", "127.0.0.1", "operator browser")
	require.NoError(t, err)
	identity, err := service.ParseAccessToken(login.AccessToken)
	require.NoError(t, err)
	verifier := oauth2.GenerateVerifier()
	binding := model.MCPOAuthBinding{
		ClientID: mcpTestClientID, RedirectURI: mcpTestCallback,
		Resource: issuer + "/mcp", CodeChallenge: oauth2.S256ChallengeFromVerifier(verifier),
		SessionID: identity.SessionID, SessionVersion: identity.SessionVersion,
		CredentialRevision: credential.Revision,
		ConsentRequest:     oauth2.GenerateVerifier(), ConsentExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
	}
	code, err := model.AuthorizeMCPOAuth(t.Context(), owner.Id, owner.Role, owner.AuthVersion, credential.ID, binding)
	require.NoError(t, err)
	pair, err := model.ExchangeMCPOAuthCode(t.Context(), code, verifier, binding.ClientID, binding.RedirectURI, binding.Resource)
	require.NoError(t, err)
	return pair
}

type mcpBrowserFlow struct {
	handle string
	cookie *http.Cookie
}

func beginMCPBrowserGrant(t *testing.T, engine *gin.Engine, authorizeURL string) mcpBrowserFlow {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, authorizeURL, nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	consent, err := req.URL.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, req.URL.Host, consent.Host)
	require.Equal(t, "/mcp-consent", consent.Path)
	require.NotEmpty(t, consent.Query().Get("request"))
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.True(t, cookies[0].Secure)
	assert.True(t, cookies[0].HttpOnly)
	assert.Equal(t, "/", cookies[0].Path)
	assert.Empty(t, cookies[0].Domain)
	assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
	return mcpBrowserFlow{consent.Query().Get("request"), cookies[0]}
}

func mcpOAuthConsentRequest(t *testing.T, engine *gin.Engine, target, origin, token string, cookie *http.Cookie, data map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := common.Marshal(data)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.Header.Set("Authorization", "Bearer "+token)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func approveMCPBrowserGrant(t *testing.T, engine *gin.Engine, authorizeURL, login string, credentialID int) *url.URL {
	t.Helper()
	authURL, err := url.Parse(authorizeURL)
	require.NoError(t, err)
	issuer := authURL.Scheme + "://" + authURL.Host
	flow := beginMCPBrowserGrant(t, engine, authorizeURL)
	params := map[string]any{"request": flow.handle}
	preview := mcpOAuthConsentRequest(t, engine, issuer+"/api/mcp/oauth/preview", issuer, login, flow.cookie, params)
	require.Equal(t, http.StatusOK, preview.Code)
	var display struct {
		Success bool
		Data    map[string]string
	}
	require.NoError(t, common.Unmarshal(preview.Body.Bytes(), &display))
	require.True(t, display.Success)
	assert.Equal(t, mcpTestClientID, display.Data["client_id"])
	assert.Equal(t, mcpTestCallback, display.Data["redirect_uri"])
	assert.Equal(t, issuer+"/mcp", display.Data["resource"])
	assert.Equal(t, "mcp", display.Data["scope"])

	params["credential_id"], params["approve"] = credentialID, true
	params["credential_revision"] = browserMCPGrantRevision(t, engine, issuer, login, credentialID)
	result := mcpOAuthConsentRequest(t, engine, issuer+"/api/mcp/oauth/consent", issuer, login, flow.cookie, params)
	require.Equal(t, http.StatusOK, result.Code)
	var approval struct {
		Success bool
		Data    struct {
			RedirectURI string `json:"redirect_uri"`
		}
	}
	require.NoError(t, common.Unmarshal(result.Body.Bytes(), &approval))
	require.True(t, approval.Success)
	// A stale tab retaining the original cookie cannot replace the pending
	// code. The SDK must still be able to exchange the original code.
	duplicate := mcpOAuthConsentRequest(t, engine, issuer+"/api/mcp/oauth/consent", issuer, login, flow.cookie, params)
	require.Equal(t, http.StatusForbidden, duplicate.Code)
	callback, err := url.Parse(approval.Data.RedirectURI)
	require.NoError(t, err)
	assert.Equal(t, mcpTestCallback, callback.Scheme+"://"+callback.Host+callback.Path)
	assert.Equal(t, issuer, callback.Query().Get("iss"))
	assert.Equal(t, authURL.Query().Get("state"), callback.Query().Get("state"))
	require.NotEmpty(t, callback.Query().Get("code"))
	assert.False(t, callback.Query().Has("access_token"))
	assert.False(t, callback.Query().Has("refresh_token"))
	return callback
}

func TestMCPOAuthRefreshRotationAndLegacyAccess(t *testing.T) {
	const issuer = "https://main.example"
	engine := setupLoginOriginRouter(t)
	configureMCPOAuth(t, issuer)
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}, &model.MCPCredential{}))
	owner := model.User{Username: "oauth-admin", AffCode: "oauth-owner", Status: common.UserStatusEnabled, Role: common.RoleAdminUser, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&owner).Error)
	cred := model.MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: 1, Name: "ops", Scopes: model.MCPToolScopes{"channel_list"}}
	require.NoError(t, model.CreateMCPOAuthDelegation(t.Context(), &cred, cred.Scopes))
	pair := exchangeMCPTestDelegation(t, &cred, owner, issuer)
	refresh := func(token, clientID, resource, scope string) *httptest.ResponseRecorder {
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {clientID}}
		if resource != "" {
			form.Set("resource", resource)
		}
		if scope != "" {
			form.Set("scope", scope)
		}
		req := httptest.NewRequest(http.MethodPost, issuer+"/mcp/oauth/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	for _, tc := range []struct {
		clientID, resource, scope string
		status                    int
		protocolError             string
	}{
		{"other-client", issuer + "/mcp", "mcp", http.StatusUnauthorized, "invalid_client"},
		{mcpTestClientID, issuer + "/api", "mcp", http.StatusBadRequest, "invalid_target"},
		{mcpTestClientID, issuer + "/mcp", "mcp admin", http.StatusBadRequest, "invalid_scope"},
	} {
		response := refresh(pair.RefreshToken, tc.clientID, tc.resource, tc.scope)
		require.Equal(t, tc.status, response.Code)
		var failure map[string]string
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &failure))
		assert.Equal(t, tc.protocolError, failure["error"])
	}
	// General-purpose OAuth clients typically omit resource on refresh.
	response := refresh(pair.RefreshToken, mcpTestClientID, "", "")
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Header().Get("Cache-Control"), "no-store")
	var rotated struct {
		Access    string `json:"access_token"`
		Refresh   string `json:"refresh_token"`
		Type      string `json:"token_type"`
		ExpiresIn int64  `json:"expires_in"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &rotated))
	require.NotEmpty(t, rotated.Access)
	require.NotEmpty(t, rotated.Refresh)
	assert.Equal(t, "Bearer", rotated.Type)
	assert.Positive(t, rotated.ExpiresIn)
	assert.NotEqual(t, pair.RefreshToken, rotated.Refresh)
	assert.NotEqual(t, pair.AccessToken, rotated.Access)
	list := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, issuer+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	require.Equal(t, http.StatusOK, list(rotated.Access).Code)
	require.Equal(t, http.StatusBadRequest, refresh(pair.RefreshToken, mcpTestClientID, "", "").Code)
	require.Equal(t, http.StatusUnauthorized, list(rotated.Access).Code)
	require.Equal(t, http.StatusBadRequest, refresh(rotated.Refresh, mcpTestClientID, "", "").Code)

	legacySecret := "mcp_" + strings.Repeat("A", 48)
	legacy := model.MCPCredential{
		OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: 1, Name: "previous release", Scopes: cred.Scopes,
		SecretHash: hex.EncodeToString(common.Sha256Raw([]byte(legacySecret))), ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	require.NoError(t, model.DB.Create(&legacy).Error)
	rejection := list(legacySecret)
	assert.Equal(t, http.StatusUnauthorized, rejection.Code)
	assert.Contains(t, rejection.Header().Get("WWW-Authenticate"), issuer+"/.well-known/oauth-protected-resource/mcp")
}

func TestMCPOAuthConsentRequiresSameBrowserOperatorAndOwnedDelegation(t *testing.T) {
	const issuer = "https://main.example"
	engine := setupLoginOriginRouter(t)
	configureMCPOAuth(t, issuer)
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}, &model.MCPCredential{}))
	operator := model.User{Username: "owner", AffCode: "owner", Status: common.UserStatusEnabled, Role: common.RoleAdminUser, AuthVersion: 1}
	other := model.User{Username: "another-operator", AffCode: "other", Status: common.UserStatusEnabled, Role: common.RoleRootUser, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&operator).Error)
	require.NoError(t, model.DB.Create(&other).Error)
	login, err := service.CreateLoginSession(operator.Id, "password", "127.0.0.1", "operator browser")
	require.NoError(t, err)
	otherLogin, err := service.CreateLoginSession(other.Id, "password", "127.0.0.1", "other browser")
	require.NoError(t, err)
	credential := model.MCPCredential{OwnerID: operator.Id, OwnerRole: operator.Role, OwnerAuthVersion: 1, Name: "logs", Scopes: model.MCPToolScopes{"usage_logs"}}
	require.NoError(t, model.CreateMCPOAuthDelegation(t.Context(), &credential, credential.Scopes))
	form := url.Values{
		"client_id": {mcpTestClientID}, "redirect_uri": {mcpTestCallback}, "response_type": {"code"},
		"scope": {"mcp"}, "resource": {issuer + "/mcp"}, "state": {"client-request"},
		"code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(oauth2.GenerateVerifier())},
	}
	flow := beginMCPBrowserGrant(t, engine, issuer+"/mcp/oauth/authorize?"+form.Encode())
	target := issuer + "/api/mcp/oauth/consent"
	approve := map[string]any{"request": flow.handle, "credential_id": credential.ID, "approve": true,
		"credential_revision": browserMCPGrantRevision(t, engine, issuer, login.AccessToken, credential.ID)}
	for _, rejected := range []struct {
		name, origin, login string
		cookie              *http.Cookie
		status              int
	}{
		{"foreign origin", "https://separate.example", login.AccessToken, flow.cookie, http.StatusForbidden},
		{"missing browser transaction", issuer, login.AccessToken, nil, http.StatusBadRequest},
		{"other operator's delegation", issuer, otherLogin.AccessToken, flow.cookie, http.StatusForbidden},
	} {
		t.Run(rejected.name, func(t *testing.T) {
			rec := mcpOAuthConsentRequest(t, engine, target, rejected.origin, rejected.login, rejected.cookie, approve)
			require.Equal(t, rejected.status, rec.Code)
			assert.NotContains(t, rec.Body.String(), "redirect_uri")
		})
	}

	denied := mcpOAuthConsentRequest(t, engine, target, issuer, login.AccessToken, flow.cookie, map[string]any{"request": flow.handle, "approve": false})
	require.Equal(t, http.StatusOK, denied.Code)
	var refusal struct {
		Success bool
		Data    struct {
			RedirectURI string `json:"redirect_uri"`
		}
	}
	require.NoError(t, common.Unmarshal(denied.Body.Bytes(), &refusal))
	require.True(t, refusal.Success)
	callback, err := url.Parse(refusal.Data.RedirectURI)
	require.NoError(t, err)
	assert.Equal(t, "access_denied", callback.Query().Get("error"))
	assert.Equal(t, form.Get("state"), callback.Query().Get("state"))
	assert.Equal(t, issuer, callback.Query().Get("iss"))
	assert.Empty(t, callback.Query().Get("code"))
	cookies := denied.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Negative(t, cookies[0].MaxAge)
	replayed := mcpOAuthConsentRequest(t, engine, target, issuer, login.AccessToken, flow.cookie, approve)
	assert.Equal(t, http.StatusForbidden, replayed.Code)
	assert.NotContains(t, replayed.Body.String(), "redirect_uri")
}

func TestMCPOAuthConsentPageStaysOnTheIssuer(t *testing.T) {
	const issuer = "https://main.example"
	configureMCPOAuth(t, issuer)
	t.Setenv("TRUSTED_PROXIES", "192.0.2.4")
	previousMaster, previousRedis := common.IsMasterNode, common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.IsMasterNode, common.RedisEnabled = previousMaster, previousRedis })
	for _, tc := range []struct {
		name, frontend string
		master         bool
		want           int
	}{
		{"embedded dashboard", "", true, http.StatusOK},
		{"external dashboard", "https://separate.example", false, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FRONTEND_BASE_URL", tc.frontend)
			common.IsMasterNode = tc.master
			engine := gin.New()
			SetRouter(engine, WebAssets{
				IndexPage:     []byte(`<!doctype html><script src="/analytics.js"></script><div id="root"></div>`),
				AuthIndexPage: []byte(`<!doctype html><div id="root"></div>`),
			})
			request := func(target string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
				return rec
			}
			page := request(issuer + "/mcp-consent?request=pending")
			require.Equal(t, tc.want, page.Code)
			assert.Empty(t, page.Header().Get("Location"))
			assert.Contains(t, page.Header().Get("Cache-Control"), "no-store")
			assert.Equal(t, "no-referrer", page.Header().Get("Referrer-Policy"))
			if tc.master {
				assert.Contains(t, page.Header().Get("Content-Type"), "text/html")
				assert.Contains(t, page.Body.String(), `<div id="root">`)
				assert.NotContains(t, page.Body.String(), "analytics.js")
				assert.Contains(t, page.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'")
			}
			wrongHost := request("https://subsite.example/mcp-consent?request=pending")
			assert.Equal(t, http.StatusForbidden, wrongHost.Code)
			assert.Empty(t, wrongHost.Header().Get("Location"))
			wrongMethod := request(issuer + "/mcp/oauth/token?code=placeholder")
			assert.Equal(t, http.StatusMethodNotAllowed, wrongMethod.Code)
			assert.Empty(t, wrongMethod.Header().Get("Location"))
			assert.Contains(t, wrongMethod.Header().Get("Cache-Control"), "no-store")
			assert.NotContains(t, wrongMethod.Body.String(), "placeholder")
			for _, path := range []string{"/mcp/oauth/unknown", "/mcp/other", "/mcp-consent/other", "/MCP/other", "/api//mcp-credentials/other", "/mcp/../other",
				"/.well-known/oauth-protected-resource/other", "/.well-known/oauth-authorization-server/other"} {
				unknown := request(issuer + path + "?code=placeholder")
				assert.Equal(t, http.StatusNotFound, unknown.Code, path)
				assert.Empty(t, unknown.Header().Get("Location"), path)
				assert.Contains(t, unknown.Header().Get("Cache-Control"), "no-store", path)
				assert.NotContains(t, unknown.Body.String(), "/analytics.js", path)
			}
			// The login provider callback namespace still belongs to the dashboard.
			for _, path := range []string{"/oauth/authorize?code=login", "/oauth?code=login", "/sign-in?redirect=%2Fmcp-consent", "/otp", "/user/reset?token=reset"} {
				callback := request(issuer + path)
				assert.Equal(t, "no-store", callback.Header().Get("Cache-Control"))
				assert.Equal(t, "no-referrer", callback.Header().Get("Referrer-Policy"))
				if tc.master {
					assert.Equal(t, http.StatusOK, callback.Code)
					assert.NotContains(t, callback.Body.String(), "analytics.js")
					assert.Contains(t, callback.Body.String(), `id="root"`)
				} else {
					assert.Equal(t, http.StatusFound, callback.Code)
					assert.Equal(t, tc.frontend+path, callback.Header().Get("Location"))
				}
			}
			noncanonical := httptest.NewRequest(http.MethodPost, issuer+"/mcp/oauth/token/", strings.NewReader("code=pending"))
			noncanonical.RemoteAddr = "192.0.2.4:1234"
			noncanonical.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			noncanonical.Header.Set("X-Forwarded-Proto", "https")
			noncanonical.Header.Set("X-Forwarded-Prefix", "/dashboard")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, noncanonical)
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.Empty(t, rec.Header().Get("Location"))
			assert.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		})
	}
}
