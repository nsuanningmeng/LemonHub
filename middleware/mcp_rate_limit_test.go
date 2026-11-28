package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestMCPMinuteBudgetIsSharedAcrossIdentitiesAndRecovers(t *testing.T) {
	now := time.Unix(100, 0)
	window := mcpRateWindow{
		counts: make(map[string]int), events: make([]mcpRateEvent, 3), perKey: 1,
		aggregate: rate.NewLimiter(1, 2), now: func() time.Time { return now },
	}

	assert.Zero(t, window.retryAfter("admin-a"))
	assert.EqualValues(t, 60, window.retryAfter("admin-a"))
	assert.Zero(t, window.retryAfter("admin-b"), "an over-limit identity must not consume another identity's slot")
	assert.EqualValues(t, 1, window.retryAfter("admin-c"), "changing identity must not bypass the node budget")
	now = now.Add(time.Second)
	assert.Zero(t, window.retryAfter("admin-c"))
	now = now.Add(time.Second)
	assert.EqualValues(t, 1, window.retryAfter("admin-d"), "a full window must not evict live entries")
	now = time.Unix(160, 0)
	assert.Zero(t, window.retryAfter("admin-d"))
	assert.Zero(t, window.retryAfter("admin-a"), "expired identities release their budgets")
	assert.EqualValues(t, 60, window.retryAfter("admin-c"), "an unexpired identity is still counted")
}

func TestMCPNodeBudgetPrecedesRedisAndKeepsManagementAvailable(t *testing.T) {
	redisServer, _ := useRateLimitMiniRedis(t)
	t.Setenv("TRUSTED_PROXIES", "none")
	router := gin.New()
	// Zero refill makes the check independent of scheduler or Redis latency.
	machine := mcpRateLimits{namespace: "mcp", perSecond: 0, burst: 1, ipMinute: 10}
	finish := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	router.GET("/machine", machine.ipLimit(), finish)
	router.GET("/manage", MCPAdminIPRateLimit(), finish)

	require.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/machine", "192.0.2.1:1234").Code)
	response := performRateLimitRequest(router, "/machine", "192.0.2.2:1234")
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
	assert.Equal(t, "1", response.Header().Get("Retry-After"))
	assert.False(t, redisServer.Exists(redisIPRateLimitKey("mcp-ip", "192.0.2.2")))
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(router, "/manage", "192.0.2.2:1234").Code)
	assert.True(t, redisServer.Exists(redisIPRateLimitKey("mcp-admin-ip", "192.0.2.2")))
}

func TestMCPIPRateLimitOnlyUsesCanonicalForwardedIdentityFromExplicitProxy(t *testing.T) {
	redisServer, _ := useRateLimitMiniRedis(t)
	for _, tc := range []struct {
		name, proxies, peer, forwarded, expected string
	}{
		{"private address uses socket identity by default", "", "10.0.0.4:100", "203.0.113.44", "10.0.0.4"},
		{"untrusted peer uses socket identity", "10.0.0.4", "192.0.2.7:100", "203.0.113.44", "192.0.2.7"},
		{"universal proxy configuration cannot choose rate or audit identity", "0.0.0.0/0", "192.0.2.7:100", "203.0.113.44", "192.0.2.7"},
		{"explicit proxy resolves canonical client address", "10.0.0.4", "10.0.0.4:100", "::ffff:203.0.113.44", "203.0.113.44"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXIES", tc.proxies)
			router := gin.New()
			require.NoError(t, ConfigureTrustedProxies(router))
			router.GET("/mcp", MCPIPRateLimit(), func(c *gin.Context) {
				c.Header("Audit-Client-IP", c.ClientIP())
				c.Status(http.StatusNoContent)
			})
			key := redisIPRateLimitKey("mcp-ip", tc.expected)
			require.NoError(t, redisServer.Set(key, "240"))
			redisServer.SetTTL(key, time.Minute)
			req := httptest.NewRequest("GET", "/mcp", nil)
			req.RemoteAddr = tc.peer
			req.Header.Set("X-Forwarded-For", tc.forwarded)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, req)
			assert.Equal(t, http.StatusTooManyRequests, recorder.Code)
			if tc.expected != "203.0.113.44" {
				redisServer.Del(key)
				req.Header.Set("X-Forwarded-For", tc.forwarded)
				recorder = httptest.NewRecorder()
				router.ServeHTTP(recorder, req)
				assert.Equal(t, tc.expected, recorder.Header().Get("Audit-Client-IP"))
			}
		})
	}
}

func TestMCPOwnerRateLimitsShareRedisAcrossNodesAndFailClosed(t *testing.T) {
	useRateLimitMiniRedis(t)
	limits := mcpRateLimits{namespace: "mcp", perSecond: 1, burst: 1, ownerMinute: 1}
	var nodes []*gin.Engine
	for range 2 {
		router := gin.New()
		router.GET("/mcp", func(c *gin.Context) { c.Set("id", 31) }, limits.ownerLimit(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
		nodes = append(nodes, router)
	}
	assert.Equal(t, http.StatusNoContent, performRateLimitRequest(nodes[0], "/mcp", "192.0.2.1:1").Code)
	assert.Equal(t, http.StatusTooManyRequests, performRateLimitRequest(nodes[1], "/mcp", "192.0.2.2:1").Code)

	common.RDB = nil
	router := gin.New()
	router.GET("/mcp", MCPIPRateLimit(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	response := performRateLimitRequest(router, "/mcp", "192.0.2.3:1")
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Equal(t, "1", response.Header().Get("Retry-After"))
}

func TestMCPAmbiguousForwardedAddressIsRejectedBeforeRedis(t *testing.T) {
	server, _ := useRateLimitMiniRedis(t)
	t.Setenv("TRUSTED_PROXIES", "10.0.0.4")
	router := gin.New()
	require.NoError(t, ConfigureTrustedProxies(router))
	router.GET("/mcp", MCPIPRateLimit(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, fields := range [][]string{{"198.51.100.11", "198.51.100.12"}, {strings.Repeat("127.0.0.1,", 205)}} {
		req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
		req.RemoteAddr = "10.0.0.4:123"
		for _, field := range fields {
			req.Header.Add("X-Forwarded-For", field)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		assert.Equal(t, http.StatusBadRequest, response.Code)
	}
	assert.Empty(t, server.Keys(), "ambiguous chains must not create shared counters")
}
