package middleware

import (
	"context"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

type mcpRateLimits struct {
	namespace                               string
	perSecond, burst, ipMinute, ownerMinute int
}

const mcpValidatedClientIPKey = "mcp_validated_client_ip"
const mcpDiscardedForwardingKey = "mcp_discarded_forwarding"

var (
	mcpBotRates   = mcpRateLimits{namespace: "mcp", perSecond: 20, burst: 32, ipMinute: 240, ownerMinute: 120}
	mcpAdminRates = mcpRateLimits{namespace: "mcp-admin", perSecond: 4, burst: 8, ipMinute: 120, ownerMinute: 60}
	mcpOAuthRates = mcpRateLimits{namespace: "mcp-oauth", perSecond: 8, burst: 16, ipMinute: 120, ownerMinute: 60}
)

type mcpRateEvent struct {
	at  time.Time
	key string
}

// Only admitted requests occupy the ring. Rotating IPs cannot create more
// entries than a single node can admit in a minute, even with Redis offline.
type mcpRateWindow struct {
	mu        sync.Mutex
	counts    map[string]int
	events    []mcpRateEvent
	head      int
	size      int
	perKey    int
	aggregate *rate.Limiter
	now       func() time.Time
}

func (w *mcpRateWindow) retryAfter(key string) int64 {
	w.mu.Lock()
	defer w.mu.Unlock()

	now := w.now()
	cutoff := now.Add(-time.Minute)
	for w.size > 0 {
		event := w.events[w.head]
		if event.at.After(cutoff) {
			break
		}
		w.counts[event.key]--
		if w.counts[event.key] == 0 {
			delete(w.counts, event.key)
		}
		w.events[w.head] = mcpRateEvent{}
		w.head = (w.head + 1) % len(w.events)
		w.size--
	}
	if w.counts[key] >= w.perKey {
		return 60
	}
	if w.size == len(w.events) || (w.aggregate != nil && !w.aggregate.AllowN(now, 1)) {
		return 1
	}

	w.counts[key]++
	w.events[(w.head+w.size)%len(w.events)] = mcpRateEvent{at: now, key: key}
	w.size++
	return 0
}

// The management API has an independent budget so that a busy machine
// connection cannot prevent an operator from revoking it.
func MCPIPRateLimit() gin.HandlerFunc         { return mcpBotRates.ipLimit() }
func MCPOwnerRateLimit() gin.HandlerFunc      { return mcpBotRates.ownerLimit() }
func MCPAdminIPRateLimit() gin.HandlerFunc    { return mcpAdminRates.ipLimit() }
func MCPAdminOwnerRateLimit() gin.HandlerFunc { return mcpAdminRates.ownerLimit() }
func MCPOAuthIPRateLimit() gin.HandlerFunc    { return mcpOAuthRates.ipLimit() }
func MCPOAuthOwnerRateLimit() gin.HandlerFunc { return mcpOAuthRates.ownerLimit() }

// Count by canonical IP, honoring forwarded addresses only from a proxy that
// the operator explicitly configured. The site-wide compatibility defaults
// trust whole private networks, which is too broad for this privileged API.
func (limits mcpRateLimits) ipLimit() gin.HandlerFunc {
	trusted := mcpTrustedProxies()
	return limits.middleware(limits.ipMinute, rate.NewLimiter(rate.Limit(limits.perSecond), limits.burst), func(c *gin.Context) (string, int) {
		peer, err := netip.ParseAddr(c.RemoteIP())
		if err != nil {
			return "", http.StatusBadRequest
		}
		ip := peer
		if trusted.trusts(peer.AsSlice()) {
			forwarded := c.Request.Header.Values("X-Forwarded-For")
			realIP := c.Request.Header.Values("X-Real-IP")
			if len(forwarded) > 1 || len(realIP) > 1 || len(c.GetHeader("X-Forwarded-For")) > 2048 || len(c.GetHeader("X-Real-IP")) > 128 {
				// Gin reads only the first field line. A proxy-appended second
				// field must never leave a caller-provided first field authoritative.
				c.Request.Header.Del("X-Forwarded-For")
				c.Request.Header.Del("X-Real-IP")
				return "", http.StatusBadRequest
			}
			ip, err = netip.ParseAddr(c.ClientIP())
			if err != nil {
				return "", http.StatusBadRequest
			}
		} else {
			// Downstream Gin audit handlers use ClientIP as well. Prevent its
			// broader default private-network trust from changing attribution.
			if len(c.Request.Header.Values("X-Forwarded-For")) != 0 || len(c.Request.Header.Values("X-Real-IP")) != 0 {
				c.Set(mcpDiscardedForwardingKey, true)
			}
			c.Request.Header.Del("X-Forwarded-For")
			c.Request.Header.Del("X-Real-Ip")
		}
		clientIP := ip.WithZone("").Unmap().String()
		c.Set(mcpValidatedClientIPKey, clientIP)
		return redisIPRateLimitKey(limits.namespace+"-ip", clientIP), 0
	})
}

func (limits mcpRateLimits) ownerLimit() gin.HandlerFunc {
	return limits.middleware(limits.ownerMinute, nil, func(c *gin.Context) (string, int) {
		if id := c.GetInt("id"); id > 0 {
			return redisUserRateLimitKey(limits.namespace+"-owner", id), 0
		}
		return "", http.StatusUnauthorized
	})
}

func (limits mcpRateLimits) middleware(perKey int, aggregate *rate.Limiter, keyFor func(*gin.Context) (string, int)) gin.HandlerFunc {
	window := &mcpRateWindow{
		counts: make(map[string]int), perKey: perKey, aggregate: aggregate, now: time.Now,
		events: make([]mcpRateEvent, limits.perSecond*60+limits.burst),
	}
	shared := common.RedisEnabled
	errorLog := rate.NewLimiter(rate.Every(30*time.Second), 1)
	return func(c *gin.Context) {
		key, status := keyFor(c)
		if status != 0 {
			c.AbortWithStatus(status)
			return
		}
		if delay := window.retryAfter(key); delay > 0 {
			writeRateLimited(c, delay)
			return
		}
		if !shared {
			return
		}

		// Bound the wait for Redis before authentication or tool execution.
		ctx, cancel := context.WithTimeout(c.Request.Context(), time.Second)
		allowed, _, ttl, err := redisFixedWindowTake(ctx, key, perKey, 60)
		cancel()
		if err != nil {
			if errorLog.Allow() {
				logger.LogError(c.Request.Context(), "MCP rate limiter could not reach the shared counter")
			}
			c.Header("Retry-After", "1")
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if !allowed {
			writeRateLimited(c, max(1, ttl))
		}
	}
}
