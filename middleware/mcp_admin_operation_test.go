package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPAdminDelegationRequiresALiveRouteBoundPrincipal(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupDashboardAuthMiddlewareTest(t)
	cfg := configureTestMCPOAuth(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MCPCredential{}, &model.AuthFlow{}))
	admin := &model.User{Username: "delegate", Password: "unused", Role: common.RoleAdminUser, AuthVersion: 1}
	require.NoError(t, model.DB.Create(admin).Error)
	credential := &model.MCPCredential{Name: "operations", OwnerID: admin.Id, OwnerRole: admin.Role, OwnerAuthVersion: admin.AuthVersion, Scopes: model.MCPToolScopes{model.MCPDashboardAPIScope}}
	require.NoError(t, model.CreateMCPOAuthDelegation(t.Context(), credential, []string{model.MCPDashboardAPIScope}))
	session := &model.UserSession{SID: "dashboard-session", UserID: admin.Id, UserAuthVersion: admin.AuthVersion, Version: 1, Status: model.UserSessionStatusActive, ExpiresAt: common.GetTimestamp() + 3600}
	require.NoError(t, model.DB.Create(session).Error)
	binding := model.MCPOAuthBinding{
		ClientID: cfg.ClientID, RedirectURI: cfg.RedirectURI, Resource: cfg.Issuer + "/mcp",
		CredentialRevision: credential.Revision,
		CodeChallenge:      "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM",
		SessionID:          session.SID, SessionVersion: session.Version,
		ConsentRequest: strings.Repeat("A", 43), ConsentExpiresAt: common.GetTimestamp() + 600,
	}
	code, err := model.AuthorizeMCPOAuth(t.Context(), admin.Id, admin.Role, admin.AuthVersion, credential.ID, binding)
	require.NoError(t, err)
	pair, err := model.ExchangeMCPOAuthCode(t.Context(), code, "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk", cfg.ClientID, cfg.RedirectURI, binding.Resource)
	require.NoError(t, err)

	source := gin.New()
	var from *gin.Context
	source.GET("/mcp", MCPAuth(), func(c *gin.Context) { from = c.Copy(); c.Status(http.StatusNoContent) })
	w := httptest.NewRecorder()
	raw := httptest.NewRequest(http.MethodGet, binding.Resource, nil)
	raw.Header.Set("Authorization", "Bearer "+pair.AccessToken)
	source.ServeHTTP(w, raw)
	require.Equal(t, http.StatusNoContent, w.Code)
	require.NotNil(t, from)

	dest := gin.New()
	success := func(c *gin.Context) {
		assert.Equal(t, admin.Id, c.GetInt("id"))
		assert.Equal(t, admin.Role, c.GetInt("role"))
		assert.Equal(t, credential.ID, c.GetInt("mcp_admin_credential_id"))
		_, hasSession := GetSessionAuthIdentity(c)
		assert.False(t, hasSession)
		assert.False(t, c.GetBool("use_access_token"))
		c.Status(http.StatusNoContent)
	}
	dest.GET("/api/item/:id", AdminAuth(), success)
	dest.DELETE("/api/item/:id", AdminAuth(), success)
	dest.GET("/api/other/:id", AdminAuth(), success)
	dest.GET("/api/root", RootAuth(), success)
	dest.GET("/api/self", UserAuth(), success)
	dest.GET("/api/credential", AdminAuth(), MCPBrowserAdminSession(), success)

	// Setting public Gin keys or HTTP headers cannot mint the private authority.
	forged := from.Copy()
	forged.Request = httptest.NewRequest(http.MethodGet, "/mcp", nil)
	_, err = WithMCPAdminOperation(forged, httptest.NewRequest(http.MethodGet, "/api/item/1", nil), http.MethodGet, "/api/item/:id")
	require.Error(t, err)
	spoof := httptest.NewRequest(http.MethodGet, "/api/item/1", nil)
	spoof.Header.Set("X-LemonHub-Admin-Token", "arbitrary")
	spoof.Header.Set("X-MCP-Credential-ID", "1")
	spoof = spoof.WithContext(context.WithValue(spoof.Context(), "mcp_admin_credential_id", credential.ID))
	w = httptest.NewRecorder()
	dest.ServeHTTP(w, spoof)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	for _, tc := range []struct {
		name, path, registered string
		mutate                 func(*http.Request)
		status                 int
	}{
		{"exact", "/api/item/1", "/api/item/:id", nil, http.StatusNoContent},
		{"another template", "/api/item/1", "/api/other/:id", nil, http.StatusUnauthorized},
		{"another method", "/api/item/1", "/api/item/:id", func(r *http.Request) { r.Method = http.MethodDelete }, http.StatusUnauthorized},
		{"another resource", "/api/item/1", "/api/item/:id", func(r *http.Request) { r.URL.Path = "/api/item/2" }, http.StatusUnauthorized},
		{"another query", "/api/item/1", "/api/item/:id", func(r *http.Request) { r.URL.RawQuery = "include=private" }, http.StatusUnauthorized},
		{"foreign bearer", "/api/item/1", "/api/item/:id", func(r *http.Request) { r.Header.Set("Authorization", "Bearer another-user") }, http.StatusUnauthorized},
		{"root role required", "/api/root", "/api/root", nil, http.StatusForbidden},
		{"user auth", "/api/self", "/api/self", nil, http.StatusUnauthorized},
		{"browser auth", "/api/credential", "/api/credential", nil, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := WithMCPAdminOperation(from, httptest.NewRequest(http.MethodGet, tc.path, nil), http.MethodGet, tc.registered)
			require.NoError(t, err)
			if tc.mutate != nil {
				tc.mutate(req)
			}
			recorder := httptest.NewRecorder()
			dest.ServeHTTP(recorder, req)
			assert.Equal(t, tc.status, recorder.Code)
		})
	}

	queued, err := WithMCPAdminOperation(from, httptest.NewRequest(http.MethodGet, "/api/item/1", nil), http.MethodGet, "/api/item/:id")
	require.NoError(t, err)
	// Rotation supersedes the original bearer even though the delegation still exists.
	rotated, err := model.RefreshMCPOAuth(t.Context(), pair.RefreshToken, cfg.ClientID, binding.Resource)
	require.NoError(t, err)
	w = httptest.NewRecorder()
	dest.ServeHTTP(w, queued)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	_, err = WithMCPAdminOperation(from, httptest.NewRequest(http.MethodGet, "/api/item/1", nil), http.MethodGet, "/api/item/:id")
	require.Error(t, err)

	raw.Header.Set("Authorization", "Bearer "+rotated.AccessToken)
	w = httptest.NewRecorder()
	source.ServeHTTP(w, raw)
	require.Equal(t, http.StatusNoContent, w.Code)
	queued, err = WithMCPAdminOperation(from, httptest.NewRequest(http.MethodGet, "/api/item/1", nil), http.MethodGet, "/api/item/:id")
	require.NoError(t, err)
	require.NoError(t, model.RevokeMCPCredential(t.Context(), admin.Id, credential.ID))
	w = httptest.NewRecorder()
	dest.ServeHTTP(w, queued)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
