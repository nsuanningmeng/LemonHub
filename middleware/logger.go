package middleware

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const RouteTagKey = "route_tag"

func RouteTag(tag string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(RouteTagKey, tag)
		c.Next()
	}
}

func SetUpLogger(server *gin.Engine) {
	server.Use(accessLogger(time.Now))
}

func accessLogger(now func() time.Time) gin.HandlerFunc {
	type rejectionWindow struct {
		next       time.Time
		suppressed uint64
	}
	// Keys are HTTP status codes from the bounded range below. All clients on
	// this node share these counters. No state is keyed by an IP, URL or token.
	var mu sync.Mutex
	rejections := make(map[int]rejectionWindow)
	return func(c *gin.Context) {
		start := now()
		c.Next()
		finished := now()
		tag := c.GetString(RouteTagKey)
		if tag == "" {
			tag = "web"
		}
		path := c.FullPath()
		if path == "" {
			path = "<unmatched>"
		}
		status := c.Writer.Status()
		summary := ""
		mcpRoute := path == "/mcp" || tag == "mcp" || tag == "mcp-admin" || tag == "mcp-oauth"
		if mcpRoute && (status >= 400 && status < 500 ||
			status == http.StatusServiceUnavailable && c.Writer.Header().Get("Retry-After") != "") {
			mu.Lock()
			previous := rejections[status]
			if finished.Before(previous.next) {
				previous.suppressed++
				rejections[status] = previous
				mu.Unlock()
				return
			}
			rejections[status] = rejectionWindow{next: finished.Add(5 * time.Second)}
			mu.Unlock()
			if previous.suppressed > 0 {
				summary = fmt.Sprintf(" | suppressed_mcp_%d=%d", status, previous.suppressed)
			}
		}
		var clientIP string
		if mcpRoute {
			clientIP = c.GetString(mcpValidatedClientIPKey)
			if clientIP == "" {
				// An early transport or admission rejection has not validated
				// the proxy headers. Only the direct peer is known here.
				clientIP = c.RemoteIP()
			}
		} else {
			clientIP = c.ClientIP()
		}
		_, _ = fmt.Fprintf(common.LogWriter, "[GIN] %s | %s | %s | %3d | %13v | %15s | %7s %s%s\n",
			finished.Format("2006/01/02 - 15:04:05"), tag, c.GetString(common.RequestIdKey),
			status, finished.Sub(start), clientIP, c.Request.Method, path, summary)
	}
}
