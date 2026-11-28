package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Keep requests inside business handlers using channels, so the saturation
// and recovery checks do not depend on client or database timing.
func TestMCPConcurrentAdmissionAndOperatorRecovery(t *testing.T) {
	engine := gin.New()
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	cleanup := make(chan struct{})
	defer close(cleanup)
	done := make(chan int, 4)
	owner := func(c *gin.Context) {
		id, _ := strconv.Atoi(c.GetHeader("Owner"))
		c.Set("id", id)
		c.Next()
	}
	work := func(c *gin.Context) {
		if c.GetHeader("Hold") != "" {
			entered <- struct{}{}
			select {
			case <-release:
			case <-cleanup:
			}
		}
		c.Status(http.StatusNoContent)
	}
	engine.POST("/mcp", MCPHTTPAdmission(4), owner, MCPActiveOwnerLimit(3, 2), work)
	// Production registers a separate shared group for the credential and
	// campaign APIs so operator recovery retains its own available slots.
	engine.DELETE("/api/mcp-credentials/:id", MCPHTTPAdmission(1), owner, MCPActiveOwnerLimit(1, 1), work)
	request := func(id, method, path, hold string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Owner", id)
		req.Header.Set("Hold", hold)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	for _, id := range []string{"1", "1"} {
		go func() { done <- request(id, "POST", "/mcp", "yes").Code }()
		<-entered
	}
	busy := request("1", "POST", "/mcp", "")
	require.Equal(t, http.StatusTooManyRequests, busy.Code)
	assert.Equal(t, "1", busy.Header().Get("Retry-After"))
	go func() { done <- request("2", "POST", "/mcp", "yes").Code }()
	<-entered
	assert.Equal(t, http.StatusTooManyRequests, request("3", "POST", "/mcp", "").Code)
	assert.Equal(t, http.StatusNoContent, request("1", "DELETE", "/api/mcp-credentials/1", "").Code)
	close(release)
	for range 3 {
		require.Equal(t, http.StatusNoContent, <-done)
	}
	assert.Equal(t, http.StatusNoContent, request("1", "POST", "/mcp", "").Code)
}

type mcpDeadlineWriter struct {
	*httptest.ResponseRecorder
	read, write time.Time
}

func (w *mcpDeadlineWriter) SetReadDeadline(t time.Time) error  { w.read = t; return nil }
func (w *mcpDeadlineWriter) SetWriteDeadline(t time.Time) error { w.write = t; return nil }

func TestMCPHTTPAdmissionBoundsUnauthenticatedWorkAndBodyDrain(t *testing.T) {
	engine := gin.New()
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	defer func() { close(release); <-done }()
	engine.POST("/mcp", MCPHTTPAdmission(1), func(c *gin.Context) {
		if c.GetHeader("Hold") != "" {
			close(entered)
			<-release
		}
		c.Status(http.StatusUnauthorized)
	})
	go func() {
		defer close(done)
		req := httptest.NewRequest("POST", "/mcp", nil)
		req.Header.Set("Hold", "1")
		engine.ServeHTTP(httptest.NewRecorder(), req)
	}()
	<-entered
	w := &mcpDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	engine.ServeHTTP(w, httptest.NewRequest("POST", "/mcp", strings.NewReader("pending body")))
	require.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "1", w.Header().Get("Retry-After"))
	require.False(t, w.read.IsZero(), "keep-alive cleanup must still have a deadline")
	assert.False(t, w.read.After(time.Now()), "a rejected HTTP/1 upload must not wait for its client")
	assert.False(t, w.write.IsZero(), "the final net/http flush is bounded")
}

func TestMCPUploadDeadlineEndsAtEOF(t *testing.T) {
	engine := gin.New()
	engine.POST("/mcp", MCPHTTPAdmission(1), func(c *gin.Context) {
		_, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		c.Status(http.StatusNoContent)
	})
	w := &mcpDeadlineWriter{ResponseRecorder: httptest.NewRecorder()}
	engine.ServeHTTP(w, httptest.NewRequest("POST", "/mcp", strings.NewReader("complete")))
	require.Equal(t, http.StatusNoContent, w.Code)
	assert.True(t, w.read.IsZero(), "an upload already at EOF must not time out a running tool")
	assert.False(t, w.write.IsZero())
}
