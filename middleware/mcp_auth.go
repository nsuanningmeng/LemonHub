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

// MCPAuth accepts short-lived OAuth access tokens scoped to the canonical MCP
// resource. Access tokens, codes and refresh tokens are never dashboard sessions.
func MCPAuth() gin.HandlerFunc {
	proxies := mcpTrustedProxies()
	return func(c *gin.Context) {
		cfg, ok := mcpOAuthRequestConfig(c, proxies)
		if !ok {
			return
		}
		headers := c.Request.Header.Values("Authorization")
		var secret string
		// Bound tokenization before splitting a caller-controlled header.
		if len(headers) == 1 && len(headers[0]) <= 128 {
			parts := strings.Fields(headers[0])
			if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				secret = parts[1]
			}
		}
		lookup, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		credential, user, err := model.ResolveMCPOAuthAccess(lookup, secret, cfg.Issuer+"/mcp")
		cancel()
		if errors.Is(err, model.ErrMCPCredentialInvalid) {
			challenge := `Bearer resource_metadata="` + cfg.Issuer + `/.well-known/oauth-protected-resource/mcp", scope="mcp"`
			if len(headers) == 0 {
				c.Header("WWW-Authenticate", challenge)
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
			c.Header("WWW-Authenticate", challenge+`, error="invalid_token"`)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid_token"})
			return
		}
		if err != nil {
			c.Header("Retry-After", "1")
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "authentication_unavailable"})
			return
		}
		c.Set("id", user.Id)
		c.Set("username", user.Username)
		c.Set("role", user.Role)
		c.Set("operator_site_id", user.SiteId)
		c.Set("mcp_credential", credential)
		// The SDK's loopback guard may see a public Host behind our local TLS
		// proxy. It was verified against the registered OAuth issuer above.
		c.Set("mcp_trusted_proxy_host", true)
		if credential.IsDashboardAPI() {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), mcpAdminPrincipalKey{}, credential))
		}
		c.Next()
	}
}

type mcpAdminPrincipalKey struct{}
type mcpAdminOperationKey struct{}

type mcpAdminOperation struct {
	credential                 *model.MCPCredential
	method, route, path, query string
}

// WithMCPAdminOperation binds a reviewed operation to the authenticated MCP
// caller. Only the in-process dispatcher may construct a delegated request.
func WithMCPAdminOperation(from *gin.Context, req *http.Request, method, registeredPath string) (*http.Request, error) {
	if from == nil || from.Request == nil || req == nil || req.URL == nil || req.Method != method || !strings.HasPrefix(registeredPath, "/api/") {
		return nil, model.ErrMCPCredentialInvalid
	}
	principal, _ := from.Request.Context().Value(mcpAdminPrincipalKey{}).(*model.MCPCredential)
	if !principal.IsDashboardAPI() || principal.OwnerID != from.GetInt("id") || principal.OwnerRole != from.GetInt("role") ||
		from.Request.Context().Value(mcpAdminOperationKey{}) != nil || req.Context().Value(mcpAdminOperationKey{}) != nil {
		return nil, model.ErrMCPCredentialInvalid
	}
	if len(req.Header.Values("Authorization")) != 0 || len(req.Header.Values("Cookie")) != 0 || len(req.Header.Values("X-Security-Proof")) != 0 {
		return nil, model.ErrMCPCredentialInvalid
	}
	value, _ := from.Get("mcp_credential")
	credential, _ := value.(*model.MCPCredential)
	if credential != principal {
		return nil, model.ErrMCPCredentialInvalid
	}
	if err := model.RevalidateMCPCredential(from.Request.Context(), credential); err != nil {
		return nil, err
	}
	op := mcpAdminOperation{credential: principal, method: method, route: registeredPath, path: req.URL.EscapedPath(), query: req.URL.RawQuery}
	return req.WithContext(context.WithValue(req.Context(), mcpAdminOperationKey{}, op)), nil
}

// Called only by role-gated dashboard authentication. A marker is never a
// fallback for another route, HTTP method, session proof, or caller-supplied identity.
func authenticateMCPAdminOperation(c *gin.Context, op mcpAdminOperation, minRole int) (*model.UserBase, service.AuthIdentity, bool, error) {
	if minRole < common.RoleAdminUser || c.Request.Method != op.method || c.FullPath() != op.route || c.Request.URL.EscapedPath() != op.path || c.Request.URL.RawQuery != op.query ||
		GetRequestSiteId(c) != 0 || len(c.Request.Header.Values("Authorization")) != 0 || len(c.Request.Header.Values("Cookie")) != 0 || len(c.Request.Header.Values("X-Security-Proof")) != 0 {
		return nil, service.AuthIdentity{}, false, service.ErrAuthTokenInvalid
	}
	user, err := model.MCPDashboardOwner(c.Request.Context(), op.credential)
	if errors.Is(err, model.ErrMCPCredentialInvalid) {
		return nil, service.AuthIdentity{}, false, service.ErrAuthTokenInvalid
	}
	if err != nil {
		return nil, service.AuthIdentity{}, false, err
	}
	if user.Role != op.credential.OwnerRole || user.AuthVersion != op.credential.OwnerAuthVersion {
		return nil, service.AuthIdentity{}, false, service.ErrAuthTokenInvalid
	}
	common.SetContextKey(c, constant.ContextKeyMCPAdminCredentialID, op.credential.ID)
	c.Set("mcp_credential", op.credential)
	return user, service.AuthIdentity{UserID: user.Id, UserAuthVersion: user.AuthVersion}, false, nil
}
