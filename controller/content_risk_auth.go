package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func riskSiteID(c *gin.Context) int {
	scope := middleware.EffectiveSiteScope(c)
	if scope == model.SiteScopeDenied || c.GetInt("role") < common.RoleAdminUser && scope <= 0 {
		return model.SiteScopeDenied
	}
	values, specified := c.GetQueryArray("site_id")
	if !specified {
		if scope == model.SiteScopeAll {
			return 0
		}
		return scope
	}
	if len(values) != 1 {
		return model.SiteScopeDenied
	}
	site, err := strconv.Atoi(values[0])
	if err != nil || site < 0 || scope != model.SiteScopeAll && site != scope {
		return model.SiteScopeDenied
	}
	return site
}

// A review can disclose customer content or change account eligibility.
// Resolve committed permission overrides before the next local policy sync.
func riskAdminAllowed(c *gin.Context, permission authz.Permission) bool {
	role := c.GetInt("role")
	return (role == common.RoleAdminUser || role == common.RoleRootUser) &&
		authz.CanCurrent(c.Request.Context(), model.DB, c.GetInt("id"), role, permission)
}

func riskAllowed(c *gin.Context, permission string) bool {
	role := c.GetInt("role")
	if c.GetInt("id") <= 0 || riskSiteID(c) < 0 {
		return false
	}
	if role == common.RoleSubSiteAdmin {
		return riskSiteID(c) > 0 && (permission == "list" || permission == "whitelist")
	}
	return riskAdminAllowed(c, authz.Permission{Resource: authz.ResourceContentRisk, Action: permission})
}
func RequireRisk(permission string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !riskAllowed(c, permission) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "Access denied"})
			return
		}
		c.Next()
	}
}
