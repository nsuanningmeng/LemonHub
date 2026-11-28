package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func registerMCPRoutes(engine *gin.Engine) {
	// Register before relay/SPA middleware. In particular, an unsupported
	// method must never return the dashboard HTML or a redirect.
	mcp := engine.Group("/mcp", middleware.RouteTag("mcp"), middleware.DisableCache(), middleware.MCPHTTPAdmission(16))
	mcp.Any("", middleware.MCPTransportGuard(), middleware.MCPIPRateLimit(), middleware.MCPAuth(), middleware.MCPOwnerRateLimit(), middleware.MCPActiveOwnerLimit(8, 2), controller.ServeMCP)

	// Reserve separate capacity for operators to revoke an overactive bot.
	// Place the node-level admission checks before the general Redis limiter.
	admin := engine.Group("/api", middleware.RouteTag("mcp-admin"), middleware.DisableCache(), middleware.MCPHTTPAdmission(4),
		middleware.MCPAdminIPRateLimit(), middleware.GlobalAPIRateLimit(), gzip.Gzip(gzip.DefaultCompression), middleware.BodyStorageCleanup())
	adminOwnerRate := middleware.MCPAdminOwnerRateLimit()
	adminActive := middleware.MCPActiveOwnerLimit(4, 2)
	credentials := admin.Group("/mcp-credentials", middleware.AdminAuth(), middleware.MCPBrowserAdminSession(), adminOwnerRate, adminActive)
	credentials.GET("/", controller.ListMCPCredentials)
	credentials.POST("/", middleware.JSONLoginOriginGuard(), middleware.UserCriticalRateLimit("mcp-issue"), controller.CreateMCPCredential)
	credentials.DELETE("/:id", controller.RevokeMCPCredential)

	surveys := admin.Group("/mcp/survey-campaigns", middleware.RootAuth(), middleware.MCPBrowserAdminSession(), adminOwnerRate, adminActive, middleware.JSONLoginOriginGuard(), middleware.UserCriticalRateLimit("mcp-survey"))
	surveys.POST("", controller.CreateMCPSurveyCampaign)
	surveys.POST("/:id/end", controller.EndMCPSurveyCampaign)
	surveys.POST("/:id/evidence", controller.ImportMCPSurveyEvidence)
}
