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
		{name: "untrusted plain HTTP", url: "http://site.example/mcp", peer: "192.0.2.4:9000"},
		{name: "only local host and peer", url: "http://localhost:3000/mcp", peer: "127.0.0.1:9000", allowed: true},
		{name: "IPv6 loopback", url: "http://[::1]/mcp", peer: "[::1]:9000", allowed: true},
		{name: "forged localhost Host", url: "http://localhost/mcp", peer: "192.0.2.4:9000"},
		{name: "public host loopback peer", url: "http://site.example/mcp", peer: "127.0.0.1:9000"},
		{name: "local Host behind proxy lacks HTTPS", url: "http://localhost/mcp", peer: "127.0.0.1:9000", headers: http.Header{"X-Forwarded-For": {"192.0.2.4"}}},
		{name: "trusted proxy single HTTPS", proxies: "192.0.2.0/24", url: "http://site.example/mcp", peer: "192.0.2.4:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}, allowed: true},
		{name: "explicit IPv6 proxy", proxies: "fd00::1", url: "http://site.example/mcp", peer: "[fd00::1]:9000", headers: http.Header{"X-Forwarded-Proto": {"https"}}, allowed: true},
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
