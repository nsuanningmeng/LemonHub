package middleware

import (
	"mime"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// MCP is a machine-to-machine bearer-token endpoint. A browser Origin may
// only match an explicitly configured origin, never an arbitrary Host or
// Forwarded header. No CORS or cookie-based authentication is installed.
func MCPTransportGuard() gin.HandlerFunc {
	trustedTLSProxies := mcpTrustedProxies()
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		if c.Request.Method != http.MethodPost {
			c.Header("Allow", http.MethodPost)
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		if c.Request.URL.RawQuery != "" {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if c.Request.ContentLength > common.MCPMaxRequestBodyBytes {
			c.AbortWithStatus(http.StatusRequestEntityTooLarge)
			return
		}
		// Bound protocol metadata before MIME/origin parsing or SDK dispatch.
		// Accept permits multiple field lines. The remaining fields are singletons.
		size := len(c.Request.Host)
		for _, key := range []string{"Accept", "Content-Type", "Content-Encoding", "Origin", "Sec-Fetch-Site", "Mcp-Protocol-Version", "Mcp-Session-Id", "Mcp-Method", "Mcp-Name"} {
			values := c.Request.Header.Values(key)
			if key != "Accept" && len(values) > 1 {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			for _, value := range values {
				size += len(key) + len(value)
				if size > 4096 {
					c.AbortWithStatus(http.StatusRequestHeaderFieldsTooLarge)
					return
				}
			}
		}
		if origins := c.Request.Header.Values("Origin"); len(origins) > 0 {
			origin, err := common.NormalizeOrigin(origins[0])
			if len(origins) != 1 || err != nil || !slices.Contains(common.SessionCookieTrustedURLs, origin) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
		}
		if c.GetHeader("Sec-Fetch-Site") == "cross-site" {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		media, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if len(c.Request.Header.Values("Content-Type")) != 1 || err != nil || media != "application/json" ||
			(c.GetHeader("Content-Encoding") != "" && !strings.EqualFold(c.GetHeader("Content-Encoding"), "identity")) {
			c.AbortWithStatus(http.StatusUnsupportedMediaType)
			return
		}
		if !mcpSecureTransport(c, trustedTLSProxies) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
	}
}

type mcpProxyPolicy struct {
	networks []*net.IPNet
	invalid  bool
}

func mcpTrustedProxies() mcpProxyPolicy {
	raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES"))
	if raw == "" {
		return mcpProxyPolicy{}
	}
	networks, err := trustedProxyNetworks(raw)
	if err != nil {
		return mcpProxyPolicy{invalid: true}
	}
	// Accepting an entire address family makes the caller its own TLS proxy
	// and gives it control of the IP used for throttling and the audit log.
	for _, network := range networks {
		ones, _ := network.Mask.Size()
		if ones == 0 || (network.Contains(net.IPv4zero) && network.Contains(net.IPv4bcast)) {
			return mcpProxyPolicy{invalid: true}
		}
	}
	return mcpProxyPolicy{networks: networks}
}

func (policy mcpProxyPolicy) trusts(peer net.IP) bool {
	return slices.ContainsFunc(policy.networks, func(network *net.IPNet) bool { return network.Contains(peer) })
}

// MCPOAuthTransportGuard applies to metadata, authorization, consent and token
// endpoints. Cross-site top-level navigation is normal for OAuth authorization.
// The consent handler additionally requires an explicit same-origin approval.
func MCPOAuthTransportGuard() gin.HandlerFunc {
	proxies := mcpTrustedProxies()
	return func(c *gin.Context) {
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Content-Security-Policy", "frame-ancestors 'none'")
		if _, ok := mcpOAuthRequestConfig(c, proxies); ok {
			c.Next()
		}
	}
}

// Bind the displayed authorization server, the metadata and the resource
// audience to the configured public origin. A request Host or a forwarded
// header alone must never select an issuer.
func mcpOAuthRequestConfig(c *gin.Context, proxies mcpProxyPolicy) (common.MCPOAuthConfig, bool) {
	var unavailable common.MCPOAuthConfig
	if GetRequestSiteId(c) != 0 {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "main_site_required"})
		return unavailable, false
	}
	cfg, ok := common.GetMCPOAuthConfig()
	if !ok {
		c.Header("Retry-After", "60")
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
		return unavailable, false
	}
	req := c.Request
	if len(req.Host) > 512 || strings.HasSuffix(req.Host, ":") || strings.ContainsAny(req.Host, "/?#@\\ ") ||
		!mcpSecureTransport(c, proxies) {
		c.AbortWithStatus(http.StatusForbidden)
		return unavailable, false
	}
	origin, err := common.NormalizeOrigin("https://" + req.Host)
	if err != nil || origin != cfg.Issuer {
		c.AbortWithStatus(http.StatusForbidden)
		return unavailable, false
	}
	return cfg, true
}

// Accept forwarded HTTPS only from the actual TCP peer, matching a startup
// snapshot of the explicitly configured proxy networks. ClientIP may contain a
// forwarded address and must never establish transport security.
func mcpSecureTransport(c *gin.Context, proxies mcpProxyPolicy) bool {
	if proxies.invalid {
		return false
	}
	req := c.Request
	proto := req.Header.Values("X-Forwarded-Proto")
	if len(proto) > 1 || len(proto) == 1 && !strings.EqualFold(proto[0], "https") {
		return false
	}
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return false
	}
	peer := net.ParseIP(host)
	if peer == nil {
		return false
	}
	if proxies.trusts(peer) {
		// The backend TLS connection authenticates only this hop. Require the
		// trusted proxy to confirm HTTPS on the client-facing hop as well.
		return len(proto) == 1
	}
	// Backhaul TLS alone does not establish the visitor's protocol. A direct
	// TLS client has no proxy claims; forwarding must come from a listed peer.
	if req.TLS == nil || c.GetBool(mcpDiscardedForwardingKey) {
		return false
	}
	for key := range req.Header {
		if strings.HasPrefix(key, "X-Forwarded-") || key == "Forwarded" || key == "X-Real-Ip" ||
			key == "Cf-Connecting-Ip" || key == "Cf-Visitor" || key == "True-Client-Ip" {
			return false
		}
	}
	return true
}
