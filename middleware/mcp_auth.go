package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// MCPBrowserAdminSession follows dashboard authentication on the credential and
// survey management routes. Site lookup failures must not fall back to main site.
func MCPBrowserAdminSession() gin.HandlerFunc {
	return func(c *gin.Context) {
		identity, session := GetSessionAuthIdentity(c)
		site, found := c.Get("operator_site_id")
		role := c.GetInt("role")
		if !session || identity.UserID != c.GetInt("id") || !found || site != 0 || GetRequestSiteId(c) != 0 ||
			(role != common.RoleAdminUser && role != common.RoleRootUser) ||
			common.GetContextKeyInt(c, constant.ContextKeyUserStatus) != common.UserStatusEnabled {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"success": false, "code": i18n.MsgMCPAdminSessionRequired,
				"message": i18n.Translate(i18n.ParseAcceptLanguage(c.GetHeader("Accept-Language")), i18n.MsgMCPAdminSessionRequired),
			})
			return
		}
		c.Next()
	}
}

// MCPAuth accepts only dedicated MCP credentials. It does not grant a dashboard
// session or reuse the relay API key authentication path.
func MCPAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if GetRequestSiteId(c) != 0 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "main_site_required"})
			return
		}
		headers := c.Request.Header.Values("Authorization")
		var secret string
		// Generated bearer credentials are 52 ASCII bytes. Bound tokenization
		// before splitting a caller-controlled header into whitespace fields.
		if len(headers) == 1 && len(headers[0]) <= 128 {
			parts := strings.Fields(headers[0])
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				secret = parts[1]
			}
		}
		lookup, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		credential, user, err := model.ResolveMCPCredential(lookup, secret)
		cancel()
		if errors.Is(err, model.ErrMCPCredentialInvalid) {
			c.Header("WWW-Authenticate", `Bearer realm="MCP"`)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid_token"})
			return
		}
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "authentication_unavailable"})
			return
		}
		c.Set("id", user.Id)
		c.Set("username", user.Username)
		c.Set("role", user.Role)
		c.Set("operator_site_id", user.SiteId)
		c.Set("mcp_credential", credential)
		if credential.IsDashboardAPI() {
			principal := mcpAdminPrincipal{credentialID: credential.ID, ownerID: user.Id, role: user.Role, authVersion: user.AuthVersion}
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), mcpAdminPrincipalKey{}, principal))
		}
		c.Next()
	}
}

type mcpAdminPrincipalKey struct{}
type mcpAdminOperationKey struct{}

type mcpAdminPrincipal struct {
	credentialID, ownerID, role int
	authVersion                 int64
}

type mcpAdminOperation struct {
	mcpAdminPrincipal
	method, route, path, query string
}

// WithMCPAdminOperation binds a reviewed operation to the authenticated MCP
// caller. Only the in-process dispatcher may construct a delegated request.
func WithMCPAdminOperation(from *gin.Context, req *http.Request, method, registeredPath string) (*http.Request, error) {
	if from == nil || from.Request == nil || req == nil || req.URL == nil || req.Method != method || !strings.HasPrefix(registeredPath, "/api/") {
		return nil, model.ErrMCPCredentialInvalid
	}
	principal, ok := from.Request.Context().Value(mcpAdminPrincipalKey{}).(mcpAdminPrincipal)
	if !ok || principal.ownerID != from.GetInt("id") || principal.role != from.GetInt("role") ||
		from.Request.Context().Value(mcpAdminOperationKey{}) != nil || req.Context().Value(mcpAdminOperationKey{}) != nil {
		return nil, model.ErrMCPCredentialInvalid
	}
	if len(req.Header.Values("Authorization")) != 0 || len(req.Header.Values("Cookie")) != 0 || len(req.Header.Values("X-Security-Proof")) != 0 {
		return nil, model.ErrMCPCredentialInvalid
	}
	value, _ := from.Get("mcp_credential")
	credential, _ := value.(*model.MCPCredential)
	if !credential.IsDashboardAPI() || credential.ID != principal.credentialID || credential.OwnerID != principal.ownerID {
		return nil, model.ErrMCPCredentialInvalid
	}
	if err := model.RevalidateMCPCredential(from.Request.Context(), credential); err != nil {
		return nil, err
	}
	op := mcpAdminOperation{mcpAdminPrincipal: principal, method: method, route: registeredPath, path: req.URL.EscapedPath(), query: req.URL.RawQuery}
	return req.WithContext(context.WithValue(req.Context(), mcpAdminOperationKey{}, op)), nil
}

// Called only by role-gated dashboard authentication. A marker is never a
// fallback for another route, HTTP method, session proof, or caller-supplied identity.
func authenticateMCPAdminOperation(c *gin.Context, op mcpAdminOperation, minRole int) (*model.UserBase, service.AuthIdentity, bool, error) {
	if minRole < common.RoleAdminUser || c.Request.Method != op.method || c.FullPath() != op.route || c.Request.URL.EscapedPath() != op.path || c.Request.URL.RawQuery != op.query ||
		GetRequestSiteId(c) != 0 || len(c.Request.Header.Values("Authorization")) != 0 || len(c.Request.Header.Values("Cookie")) != 0 || len(c.Request.Header.Values("X-Security-Proof")) != 0 {
		return nil, service.AuthIdentity{}, false, service.ErrAuthTokenInvalid
	}
	user, err := model.MCPDashboardOwner(c.Request.Context(), op.credentialID, op.ownerID)
	if errors.Is(err, model.ErrMCPCredentialInvalid) {
		return nil, service.AuthIdentity{}, false, service.ErrAuthTokenInvalid
	}
	if err != nil {
		return nil, service.AuthIdentity{}, false, err
	}
	if user.Role != op.role || user.AuthVersion != op.authVersion {
		return nil, service.AuthIdentity{}, false, service.ErrAuthTokenInvalid
	}
	common.SetContextKey(c, constant.ContextKeyMCPAdminCredentialID, op.credentialID)
	return user, service.AuthIdentity{UserID: user.Id, UserAuthVersion: user.AuthVersion}, false, nil
}
