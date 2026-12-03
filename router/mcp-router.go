package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func invalidMCPPath(c *gin.Context) { c.AbortWithStatus(http.StatusNotFound) }

// Gin otherwise issues a 307 before middleware and can forward an OAuth
// form (and its credentials) to a URL derived from X-Forwarded-Prefix.
func registerMCPEndpoint(group *gin.RouterGroup, method, path string, handlers ...gin.HandlerFunc) {
	group.Handle(method, path, handlers...)
	group.Handle(method, path+"/", invalidMCPPath)
}

// Existing dashboard clients could follow the automatic slash redirect. Serve
// both variants under the same authentication without resending their bodies.
func registerMCPManagementEndpoint(group *gin.RouterGroup, method, path string, handlers ...gin.HandlerFunc) {
	group.Handle(method, path, handlers...)
	group.Handle(method, path+"/", handlers...)
}

func registerMCPRoutes(engine *gin.Engine) {
	// Register before relay/SPA middleware. In particular, an unsupported
	// method must never return the dashboard HTML or a redirect.
	mcp := engine.Group("/mcp", middleware.RouteTag("mcp"), middleware.DisableCache(), middleware.MCPHTTPAdmission(16))
	mcp.Any("", middleware.MCPTransportGuard(), middleware.MCPIPRateLimit(), middleware.MCPAuth(), middleware.MCPOwnerRateLimit(), middleware.MCPActiveOwnerLimit(8, 2), controller.ServeMCP)
	mcp.Any("/", invalidMCPPath)

	oauth := engine.Group("", middleware.RouteTag("mcp-oauth"), middleware.DisableCache(),
		middleware.MCPHTTPAdmission(8), middleware.MCPOAuthIPRateLimit(), middleware.MCPOAuthTransportGuard())
	registerMCPEndpoint(oauth, http.MethodGet, "/mcp/oauth/authorize", controller.BeginMCPOAuth)
	public := oauth.Group("", func(c *gin.Context) {
		// Public discovery/token endpoints have no ambient authentication. The
		// browser authorization and consent endpoints intentionally do not inherit CORS.
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization, MCP-Protocol-Version")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
		}
	})
	for _, path := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		registerMCPEndpoint(public, http.MethodGet, path, controller.GetMCPOAuthMetadata)
		registerMCPEndpoint(public, http.MethodOptions, path)
	}
	registerMCPEndpoint(public, http.MethodPost, "/mcp/oauth/token", controller.ExchangeMCPOAuth)
	registerMCPEndpoint(public, http.MethodOptions, "/mcp/oauth/token")
	// Beginning or repeatedly previewing a grant must not exhaust the pool
	// an operator needs to revoke an existing connection.
	consent := oauth.Group("/api/mcp/oauth", middleware.RouteTag("mcp-admin"), middleware.AdminAuth(), middleware.MCPBrowserAdminSession(),
		middleware.MCPOAuthOwnerRateLimit(), middleware.MCPActiveOwnerLimit(4, 2))
	registerMCPEndpoint(consent, http.MethodPost, "/preview", controller.DecideMCPOAuthConsent)
	registerMCPEndpoint(consent, http.MethodPost, "/consent", controller.DecideMCPOAuthConsent)

	// Reserve separate capacity for operators to revoke an overactive bot.
	// Place the node-level admission checks before the general Redis limiter.
	admin := engine.Group("/api", middleware.RouteTag("mcp-admin"), middleware.DisableCache(), middleware.MCPHTTPAdmission(4),
		middleware.MCPAdminIPRateLimit(), middleware.GlobalAPIRateLimit(), gzip.Gzip(gzip.DefaultCompression), middleware.BodyStorageCleanup())
	adminOwnerRate := middleware.MCPAdminOwnerRateLimit()
	adminActive := middleware.MCPActiveOwnerLimit(4, 2)
	credentials := admin.Group("/mcp-credentials", middleware.AdminAuth(), middleware.MCPBrowserAdminSession(), adminOwnerRate, adminActive)
	registerMCPManagementEndpoint(credentials, http.MethodGet, "", controller.ListMCPCredentials)
	registerMCPManagementEndpoint(credentials, http.MethodPost, "", middleware.JSONLoginOriginGuard(), middleware.UserCriticalRateLimit("mcp-issue"), controller.CreateMCPCredential)
	registerMCPManagementEndpoint(credentials, http.MethodPatch, "/:id", middleware.JSONLoginOriginGuard(), middleware.UserCriticalRateLimit("mcp-issue"), controller.UpdateMCPCredential)
	registerMCPManagementEndpoint(credentials, http.MethodDelete, "/:id", controller.RevokeMCPCredential)

	surveys := admin.Group("/mcp/survey-campaigns", middleware.RootAuth(), middleware.MCPBrowserAdminSession(), adminOwnerRate, adminActive, middleware.JSONLoginOriginGuard(), middleware.UserCriticalRateLimit("mcp-survey"))
	registerMCPManagementEndpoint(surveys, http.MethodPost, "", controller.CreateMCPSurveyCampaign)
	registerMCPManagementEndpoint(surveys, http.MethodPost, "/:id/end", controller.EndMCPSurveyCampaign)
	registerMCPManagementEndpoint(surveys, http.MethodPost, "/:id/evidence", controller.ImportMCPSurveyEvidence)
}
