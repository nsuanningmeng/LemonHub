package middleware

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// The listener also serves long-running model streams. Set deadlines only on
// the MCP routes, while the original net/http writer is still available. The
// read deadline must apply even when authentication rejects an unread body.
func MCPHTTPAdmission(maxActive int) gin.HandlerFunc {
	slots := make(chan struct{}, maxActive)
	return func(c *gin.Context) {
		rc := http.NewResponseController(c.Writer)
		now := time.Now()
		_ = rc.SetWriteDeadline(now.Add(55 * time.Second))
		if body := c.Request.Body; body != nil && body != http.NoBody {
			_ = rc.SetReadDeadline(now.Add(15 * time.Second))
			reader := &mcpRequestBody{ReadCloser: body, response: rc}
			c.Request.Body = reader
			// net/http can drain unread HTTP/1 bodies *after* a handler
			// returns. Do not leave a slow rejected upload running there.
			defer func() {
				if c.Request.ProtoMajor == 1 && !reader.complete {
					_ = rc.SetReadDeadline(time.Now())
				}
			}()
		}

		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			writeRateLimited(c, 1)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 50*time.Second)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

type mcpRequestBody struct {
	io.ReadCloser
	response *http.ResponseController
	complete bool
}

func (b *mcpRequestBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF && !b.complete {
		b.complete = true
		// HTTP/1 starts a disconnect watcher at EOF. It must not inherit
		// the upload deadline while a valid tool is still executing.
		_ = b.response.SetReadDeadline(time.Time{})
	}
	return n, err
}

// MCPActiveOwnerLimit bounds active work across credentials for one operator.
// It never queues requests. Only operators currently doing work occupy a map
// entry. The stateless MCP SDK waits for active tool callbacks before its HTTP
// handler returns, including when the caller disconnects.
func MCPActiveOwnerLimit(maxTotal, maxPerOwner int) gin.HandlerFunc {
	var mu sync.Mutex
	active := 0
	owners := make(map[int]int)
	return func(c *gin.Context) {
		owner := c.GetInt("id")
		if owner <= 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		if active >= maxTotal || owners[owner] >= maxPerOwner {
			mu.Unlock()
			writeRateLimited(c, 1)
			return
		}
		active++
		owners[owner]++
		mu.Unlock()
		defer func() {
			mu.Lock()
			active--
			owners[owner]--
			if owners[owner] == 0 {
				delete(owners, owner)
			}
			mu.Unlock()
		}()
		c.Next()
	}
}
