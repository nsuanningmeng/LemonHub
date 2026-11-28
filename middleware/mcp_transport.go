package middleware

import (
	"mime"
	"net"
	"net/http"
	"net/url"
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
	var trustedTLSProxies []*net.IPNet
	if raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); raw != "" {
		// Invalid configuration cannot enable forwarding (the main server also
		// rejects invalid TRUSTED_PROXIES during startup).
		trustedTLSProxies, _ = trustedProxyNetworks(raw)
	}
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
		if !mcpSecureTransport(c.Request, trustedTLSProxies) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		// A TLS reverse proxy may connect to a loopback listener while
		// preserving the public Host. Only an explicitly configured HTTPS
		// origin can authorize this host for the SDK loopback check.
		for _, trusted := range common.SessionCookieTrustedURLs {
			u, err := url.Parse(trusted)
			if err == nil && u.Scheme == "https" {
				hostOrigin, err := common.NormalizeOrigin("https://" + c.Request.Host)
				if err == nil && hostOrigin == trusted {
					c.Set("mcp_trusted_proxy_host", true)
					break
				}
			}
		}
		c.Next()
	}
}

// Accept forwarded HTTPS only from the actual TCP peer, matching a startup
// snapshot of the explicitly configured proxy networks. ClientIP may contain a
// forwarded address and must never establish transport security.
func mcpSecureTransport(req *http.Request, proxies []*net.IPNet) bool {
	if req.TLS != nil {
		return true
	}
	addr, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return false
	}
	peer := net.ParseIP(addr)
	if peer == nil {
		return false
	}
	proto := req.Header.Values("X-Forwarded-Proto")
	if len(proto) != 0 {
		return len(proto) == 1 && strings.EqualFold(proto[0], "https") &&
			slices.ContainsFunc(proxies, func(n *net.IPNet) bool { return n.Contains(peer) })
	}
	if !peer.IsLoopback() {
		return false
	}
	// Local development only, never a declared forwarded HTTP request.
	for _, key := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Real-Ip"} {
		if len(req.Header.Values(key)) != 0 {
			return false
		}
	}
	host := req.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}
