package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPBrowserAdminSessionRequiresLiveMainSiteDashboardIdentity(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name      string
		role      int
		status    int
		site      int
		knownSite bool
		session   bool
		want      int
	}{
		{"admin", common.RoleAdminUser, common.UserStatusEnabled, 0, true, true, http.StatusNoContent},
		{"root", common.RoleRootUser, common.UserStatusEnabled, 0, true, true, http.StatusNoContent},
		{"pat", common.RoleRootUser, common.UserStatusEnabled, 0, true, false, http.StatusForbidden},
		{"site", common.RoleRootUser, common.UserStatusEnabled, 7, true, true, http.StatusForbidden},
		{"unknown site", common.RoleRootUser, common.UserStatusEnabled, 0, false, true, http.StatusForbidden},
		{"ordinary user", common.RoleCommonUser, common.UserStatusEnabled, 0, true, true, http.StatusForbidden},
		{"disabled", common.RoleRootUser, common.UserStatusDisabled, 0, true, true, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.GET("/", func(c *gin.Context) {
				c.Set("id", 1)
				c.Set("role", tc.role)
				common.SetContextKey(c, constant.ContextKeyUserStatus, tc.status)
				if tc.knownSite {
					c.Set("operator_site_id", tc.site)
				}
				if tc.session {
					c.Set("session_id", "live-session")
					c.Set("auth_version", int64(1))
					c.Set("session_version", int64(1))
				}
			}, MCPBrowserAdminSession(), func(c *gin.Context) {
				c.Status(http.StatusNoContent)
			})
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
			assert.Equal(t, tc.want, w.Code)
		})
	}
}

func configureTestMCPOAuth(t *testing.T) common.MCPOAuthConfig {
	t.Helper()
	prevSecure, prevTrusted, prevSecret := common.SessionCookieSecure, common.SessionCookieTrustedURLs, common.SessionSecret
	common.SessionCookieSecure = true
	common.SessionCookieTrustedURLs = []string{"https://issuer.example"}
	common.SessionSecret = strings.Repeat("x", 32)
	t.Cleanup(func() {
		common.SessionCookieSecure, common.SessionCookieTrustedURLs, common.SessionSecret = prevSecure, prevTrusted, prevSecret
	})
	t.Setenv("MCP_OAUTH_ISSUER", "https://issuer.example")
	t.Setenv("MCP_OAUTH_CLIENT_ID", "operations")
	t.Setenv("MCP_OAUTH_REDIRECT_URI", "https://client.example/callback")
	t.Setenv("MCP_OAUTH_CLIENT_SECRET", "")
	cfg, ok := common.GetMCPOAuthConfig()
	require.True(t, ok)
	return cfg
}

func TestMCPAuthRejectsOtherCredentialSources(t *testing.T) {
	cfg := configureTestMCPOAuth(t)
	challenge := `Bearer resource_metadata="https://issuer.example/.well-known/oauth-protected-resource/mcp", scope="mcp"`
	engine := gin.New()
	engine.POST("/mcp", MCPAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, header := range [][]string{nil, {"a-dashboard-pat"}, {"Bearer an-llm-api-key"}, {"Bearer mcp_" + strings.Repeat("x", 48)}, {"Bearer mcp_rt_" + strings.Repeat("x", 48)}, {"Basic mcp_key"}, {"Bearer a", "Bearer b"}} {
		req := httptest.NewRequest(http.MethodPost, cfg.Issuer+"/mcp?access_token=query-token", nil)
		req.AddCookie(&http.Cookie{Name: "session", Value: "dashboard-session"})
		req.Header.Set("X-Api-Key", "relay-key")
		for _, value := range header {
			req.Header.Add("Authorization", value)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		expected := challenge
		if len(header) > 0 {
			expected += `, error="invalid_token"`
		}
		assert.Equal(t, expected, w.Header().Get("WWW-Authenticate"))
		assert.NotContains(t, w.Body.String(), "query-token")
	}
}

func TestMCPMainSiteCredentialsCannotBeUsedOnResolvedSubsite(t *testing.T) {
	require.NoError(t, i18n.Init())
	for name, guard := range map[string]gin.HandlerFunc{"management": MCPBrowserAdminSession(), "tools": MCPAuth()} {
		t.Run(name, func(t *testing.T) {
			engine := gin.New()
			engine.POST("/", func(c *gin.Context) {
				c.Set("id", 1)
				c.Set("role", common.RoleRootUser)
				common.SetContextKey(c, constant.ContextKeyUserStatus, common.UserStatusEnabled)
				common.SetContextKey(c, constant.ContextKeySiteId, 15)
				c.Set("operator_site_id", 0)
				c.Set("session_id", "live-session")
				c.Set("auth_version", int64(1))
				c.Set("session_version", int64(1))
			}, guard, func(c *gin.Context) { c.Status(http.StatusNoContent) })
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
			assert.Equal(t, http.StatusForbidden, w.Code)
		})
	}
}

func TestMCPBearerDeniedByDashboardAndRelayAuthentication(t *testing.T) {
	fake := "mcp_at_" + strings.Repeat("x", 48)
	for _, tc := range []struct {
		name   string
		guard  gin.HandlerFunc
		path   string
		header string
		value  string
	}{
		{"dashboard", AdminAuth(), "/admin", "Authorization", "Bearer " + fake},
		{"optional dashboard", TryUserAuth(), "/optional", "Authorization", "Bearer " + fake},
		{"mixed dashboard relay", TokenOrUserAuth(), "/mixed", "Authorization", "Bearer " + fake},
		{"readonly relay", TokenAuthReadOnly(), "/logs", "Authorization", "Bearer " + fake},
		{"relay", TokenAuth(), "/relay", "Authorization", "Bearer " + fake},
		{"anthropic", TokenAuth(), "/v1/messages", "X-Api-Key", fake},
		{"gemini", TokenAuth(), "/v1beta/models", "X-Goog-Api-Key", fake},
		{"websocket", TokenAuth(), "/realtime", "Sec-WebSocket-Protocol", "realtime, openai-insecure-api-key." + fake},
		{"midjourney", TokenAuth(), "/mj", "mj-api-secret", fake},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.GET(tc.path, tc.guard, func(c *gin.Context) { c.Status(http.StatusNoContent) })
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set(tc.header, tc.value)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusUnauthorized, w.Code)
			assert.NotContains(t, w.Body.String(), fake)
		})
	}
}
