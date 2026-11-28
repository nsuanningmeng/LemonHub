package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPBearerTransportSecurity(t *testing.T) {
	tests := []struct {
		name, proxies, url, peer string
		headers                  http.Header
		allowed                  bool
	}{
		{name: "TLS directly", url: "https://site.example/mcp", peer: "192.0.2.4:9000", allowed: true},
		{name: "unlisted HTTPS backhaul", url: "https://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}},
		{name: "unlisted standardized forwarding over TLS", url: "https://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"Forwarded": {"proto=http"}}},
		{name: "unlisted CDN over TLS", url: "https://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"CF-Connecting-IP": {"192.0.2.20"}}},
		{name: "untrusted plain HTTP", url: "http://site.example/mcp", peer: "192.0.2.4:9000"},
		{name: "plaintext loopback", url: "http://localhost:3000/mcp", peer: "127.0.0.1:9000"},
		{name: "plaintext IPv6 loopback", url: "http://[::1]/mcp", peer: "[::1]:9000"},
		{name: "forged localhost Host", url: "http://localhost/mcp", peer: "192.0.2.4:9000"},
		{name: "public host loopback peer", url: "http://site.example/mcp", peer: "127.0.0.1:9000"},
		{name: "local Host behind proxy lacks HTTPS", url: "http://localhost/mcp", peer: "127.0.0.1:9000", headers: http.Header{"X-Forwarded-For": {"192.0.2.4"}}},
		{name: "trusted proxy single HTTPS", proxies: "192.0.2.0/24", url: "http://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}, allowed: true},
		{name: "explicit IPv6 proxy", proxies: "fd00::1", url: "http://site.example/mcp", peer: "[fd00::1]:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}, allowed: true},
		{name: "universal IPv4 trust", proxies: "0.0.0.0/0", url: "http://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}},
		{name: "universal IPv6 trust on TLS", proxies: "::/0", url: "https://site.example/mcp", peer: "[2001:db8::1]:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}},
		{name: "universal mapped IPv4 trust", proxies: "::ffff:0:0/96", url: "http://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}},
		{name: "private network default not trusted for TLS", proxies: "", url: "http://site.example/mcp", peer: "10.0.0.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}},
		{name: "no proxies", proxies: "none", url: "http://site.example/mcp", peer: "127.0.0.1:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}},
		{name: "proxy spoof via client IP", proxies: "192.0.2.0/24", url: "http://site.example/mcp", peer: "203.0.113.4:9000", headers: http.Header{"X-Forwarded-For": {"192.0.2.4"}, "X-Forwarded-Proto": {"https"}}},
		{name: "duplicate proto", proxies: "192.0.2.0/24", url: "http://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https", "https"}}},
		{name: "list proto", proxies: "192.0.2.0/24", url: "http://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https,http"}}},
		{name: "explicit HTTP", proxies: "192.0.2.0/24", url: "http://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"http"}}},
		{name: "invalid proxy config fails closed", proxies: "192.0.2.4,bad", url: "http://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXIES", tc.proxies)
			engine := gin.New()
			engine.POST("/mcp", MCPTransportGuard(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
			req := httptest.NewRequest(http.MethodPost, tc.url, nil)
			req.RemoteAddr = tc.peer
			req.Header.Set("Content-Type", "application/json")
			for k, vs := range tc.headers {
				for _, v := range vs {
					req.Header.Add(k, v)
				}
			}
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if tc.allowed {
				require.Equal(t, http.StatusNoContent, w.Code)
			} else {
				require.Equal(t, http.StatusForbidden, w.Code)
			}
			assert.Empty(t, w.Header().Get("Location"))
		})
	}
}

func TestMCPTransportRejectsOversizedRequestsBeforeAuthentication(t *testing.T) {
	engine := gin.New()
	engine.POST("/mcp", MCPTransportGuard(), func(c *gin.Context) { t.Fatal("request reached authentication") })
	for _, tc := range []struct {
		name, header string
		length       int64
		want         int
	}{
		{"declared oversized body", "", common.MCPMaxRequestBodyBytes + 1, http.StatusRequestEntityTooLarge},
		{"oversized protocol metadata", strings.Repeat("a", 4097), -1, http.StatusRequestHeaderFieldsTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "https://site.example/mcp", nil)
			req.ContentLength = tc.length
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", tc.header)
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			assert.Equal(t, tc.want, recorder.Code)
		})
	}
}

func TestMCPOAuthTransportRequiresTheRegisteredHTTPSOrigin(t *testing.T) {
	cfg := configureTestMCPOAuth(t)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })
	t.Setenv("TRUSTED_PROXIES", "192.0.2.4")
	engine := gin.New()
	engine.POST("/mcp/oauth/token", MCPOAuthIPRateLimit(), MCPOAuthTransportGuard(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, tc := range []struct {
		name, endpoint, peer, proto, forwardedHost string
		want                                       int
	}{
		{"issuer", cfg.Issuer, "192.0.2.5:1234", "", "", http.StatusNoContent},
		{"canonical port", "https://ISSUER.example:443", "192.0.2.5:1234", "", "", http.StatusNoContent},
		{"different port", "https://issuer.example:8443", "192.0.2.5:1234", "", "", http.StatusForbidden},
		{"alias", "https://alias.example", "192.0.2.5:1234", "", "issuer.example", http.StatusForbidden},
		{"TLS proxy", "http://issuer.example", "192.0.2.4:1234", "https", "", http.StatusNoContent},
		{"backend TLS with insecure external hop", cfg.Issuer, "192.0.2.4:1234", "http", "", http.StatusForbidden},
		{"backend TLS missing external protocol", cfg.Issuer, "192.0.2.4:1234", "", "", http.StatusForbidden},
		{"TLS on both hops", cfg.Issuer, "192.0.2.4:1234", "https", "", http.StatusNoContent},
		{"untrusted TLS proxy", "http://issuer.example", "192.0.2.5:1234", "https", "", http.StatusForbidden},
		{"plaintext", "http://issuer.example", "127.0.0.1:1234", "", "", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.endpoint+"/mcp/oauth/token", nil)
			req.RemoteAddr = tc.peer
			if tc.proto != "" {
				req.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			if tc.forwardedHost != "" {
				req.Header.Set("X-Forwarded-Host", tc.forwardedHost)
			}
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, tc.want, w.Code)
			assert.Equal(t, "no-referrer", w.Header().Get("Referrer-Policy"))
			assert.Equal(t, "DENY", w.Header().Get("X-Frame-Options"))
		})
	}
	for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
		req := httptest.NewRequest(http.MethodPost, cfg.Issuer+"/mcp/oauth/token", nil)
		req.RemoteAddr = "192.0.2.5:1234"
		req.Header.Set(header, "192.0.2.9")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusForbidden, w.Code, "the IP limiter discards untrusted %s before the transport check", header)
	}
	t.Setenv("MCP_OAUTH_REDIRECT_URI", "")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, cfg.Issuer+"/mcp/oauth/token", nil))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Empty(t, w.Header().Get("Location"))
}
