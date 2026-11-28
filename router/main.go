package router

import (
	"net/http"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

func SetRouter(router *gin.Engine, assets WebAssets) {
	SetApiRouter(router)
	consent := router.Group("", middleware.RouteTag("mcp-oauth"), middleware.DisableCache(),
		middleware.MCPHTTPAdmission(4), middleware.MCPOAuthIPRateLimit(), middleware.MCPOAuthTransportGuard())
	registerMCPEndpoint(consent, http.MethodGet, "/mcp-consent", func(c *gin.Context) {
		// The OAuth login, consent API and authorization cookie share one issuer.
		// A node which offloads its UI cannot redirect a pending request to another site.
		if len(assets.AuthIndexPage) == 0 || (!common.IsMasterNode && os.Getenv("FRONTEND_BASE_URL") != "") {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; object-src 'none'; frame-src 'none'; frame-ancestors 'none'; form-action 'self'")
		c.Data(http.StatusOK, "text/html; charset=utf-8", renderIndexHTML(c, assets.AuthIndexPage))
	})
	SetDashboardRouter(router)
	SetRelayRouter(router)
	SetVideoRouter(router)
	frontendBaseUrl := os.Getenv("FRONTEND_BASE_URL")
	if common.IsMasterNode && frontendBaseUrl != "" {
		frontendBaseUrl = ""
		common.SysLog("FRONTEND_BASE_URL is ignored on master node")
	}
	if frontendBaseUrl == "" {
		SetWebRouter(router, assets)
	} else {
		frontendBaseUrl = strings.TrimSuffix(frontendBaseUrl, "/")
		router.NoRoute(func(c *gin.Context) {
			if rejectUnmatchedMCPEndpoint(c) {
				return
			}
			c.Set(middleware.RouteTagKey, "web")
			status := http.StatusMovedPermanently
			if isBrowserLoginPath(c.Request.URL.Path) {
				c.Header("Cache-Control", "no-store")
				c.Header("Referrer-Policy", "no-referrer")
				status = http.StatusFound
			}
			c.Redirect(status, frontendBaseUrl+c.Request.URL.RequestURI())
		})
	}
}

// A malformed request to a reserved protocol endpoint must never fall through
// to dashboard scripts or forward its query string to an external frontend.
func rejectUnmatchedMCPEndpoint(c *gin.Context) bool {
	var allow string
	path := strings.TrimRight(c.Request.URL.Path, "/")
	switch path {
	case "/mcp-consent", "/mcp/oauth/authorize":
		allow = "GET"
	case "/mcp/oauth/token":
		allow = "POST, OPTIONS"
	case "/api/mcp/oauth/preview", "/api/mcp/oauth/consent", "/mcp":
		allow = "POST"
	case "/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server":
		allow = "GET, OPTIONS"
	default:
		if path != "/mcp/oauth" && !strings.HasPrefix(path, "/mcp/oauth/") &&
			path != "/api/mcp" && !strings.HasPrefix(path, "/api/mcp/") &&
			path != "/api/mcp-credentials" && !strings.HasPrefix(path, "/api/mcp-credentials/") {
			return false
		}
	}
	c.Set(middleware.RouteTagKey, "mcp-oauth")
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	if allow == "" {
		c.AbortWithStatus(http.StatusNotFound)
		return true
	}
	c.Header("Allow", allow)
	c.AbortWithStatus(http.StatusMethodNotAllowed)
	return true
}
