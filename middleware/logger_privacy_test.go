package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestAccessLoggerRedactsRequestSecrets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var logs bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultWriter
	gin.DefaultWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = previousWriter
		common.LogWriterMu.Unlock()
	})

	server := gin.New()
	SetUpLogger(server)
	server.GET("/privacy-check", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	server.GET("/oauth/telegram/bind/:flow_token", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(
		http.MethodGet,
		"/privacy-check?private_key=private-query-secret&code=oauth-code&sign=webhook-signature",
		nil,
	)
	server.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusNoContent, recorder.Code)
	assert.Contains(t, logs.String(), "GET /privacy-check")
	assert.NotContains(t, logs.String(), "private-query-secret")
	assert.NotContains(t, logs.String(), "oauth-code")
	assert.NotContains(t, logs.String(), "webhook-signature")
	assert.NotContains(t, logs.String(), "private_key=")

	telegramRecorder := httptest.NewRecorder()
	telegramRequest := httptest.NewRequest(
		http.MethodGet,
		"/oauth/telegram/bind/private-flow-token?hash=telegram-callback-hash",
		nil,
	)
	server.ServeHTTP(telegramRecorder, telegramRequest)

	assert.Equal(t, http.StatusNoContent, telegramRecorder.Code)
	assert.Contains(t, logs.String(), "GET /oauth/telegram/bind/:flow_token")
	assert.NotContains(t, logs.String(), "private-flow-token")
	assert.NotContains(t, logs.String(), "telegram-callback-hash")
}

func TestMCPRejectedAccessLogsSummarizeOnlyRepeatedRejections(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var logs bytes.Buffer
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultWriter
	gin.DefaultWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultWriter = previousWriter
		common.LogWriterMu.Unlock()
	})

	now := time.Unix(100, 0)
	var status int
	server := gin.New()
	server.Use(accessLogger(func() time.Time { return now }))
	respond := func(c *gin.Context) { c.Status(status) }
	server.POST("/mcp", respond)
	server.POST("/ordinary", respond)
	request := func(code int, path string) {
		status = code
		req := httptest.NewRequest(http.MethodPost, path+"?private=hidden-query", nil)
		req.Header.Set("Authorization", "Bearer hidden-token")
		if path == "/mcp" {
			req.RemoteAddr = "127.0.0.1:8888"
			req.Header.Set("X-Forwarded-For", "192.0.2.99")
		}
		server.ServeHTTP(httptest.NewRecorder(), req)
	}
	request(401, "/mcp")
	request(401, "/mcp")
	request(401, "/mcp")
	request(429, "/mcp")
	request(200, "/mcp")
	request(200, "/mcp")
	request(401, "/ordinary")
	request(401, "/ordinary")
	request(503, "/mcp")
	request(503, "/mcp")
	assert.Equal(t, 3, strings.Count(logs.String(), "| 401 |"))
	assert.Equal(t, 1, strings.Count(logs.String(), "| 429 |"))
	assert.Equal(t, 2, strings.Count(logs.String(), "| 200 |"))
	assert.Equal(t, 2, strings.Count(logs.String(), "| 503 |"))

	now = now.Add(time.Minute)
	request(401, "/mcp")
	assert.Equal(t, 4, strings.Count(logs.String(), "| 401 |"))
	assert.Contains(t, logs.String(), "POST /mcp | suppressed_mcp_401=2")
	assert.NotContains(t, logs.String(), "hidden-token")
	assert.NotContains(t, logs.String(), "hidden-query")
	assert.NotContains(t, logs.String(), "192.0.2.99")
	assert.Contains(t, logs.String(), "127.0.0.1")
}
