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

func TestMCPAuthRejectsOtherCredentialSources(t *testing.T) {
	engine := gin.New()
	engine.POST("/mcp", MCPAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, header := range [][]string{nil, {"a-dashboard-pat"}, {"Bearer an-llm-api-key"}, {"Basic mcp_key"}, {"Bearer a", "Bearer b"}} {
		req := httptest.NewRequest(http.MethodPost, "/mcp?access_token=query-token", nil)
		req.AddCookie(&http.Cookie{Name: "session", Value: "dashboard-session"})
		req.Header.Set("X-Api-Key", "relay-key")
		for _, value := range header {
			req.Header.Add("Authorization", value)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.NotEmpty(t, w.Header().Get("WWW-Authenticate"))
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
	fake := "mcp_" + strings.Repeat("x", 48)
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
