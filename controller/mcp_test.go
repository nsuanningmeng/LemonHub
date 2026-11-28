package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestMCPRefusesAmbiguousRPCBeforeSDKDispatch(t *testing.T) {
	handler := gin.New()
	handler.POST("/mcp", func(c *gin.Context) { c.Set("mcp_credential", &model.MCPCredential{}) }, ServeMCP)
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, 400},
		{"trailing document", `{"jsonrpc":"2.0","id":1,"method":"ping"} {}`, 400},
		{"duplicate method", `{"jsonrpc":"2.0","id":1,"method":"ping","method":"ping"}`, 400},
		{"duplicate nested argument", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ticket_list","arguments":{"page":1,"page":2}}}`, 400},
		{"case-alias", `{"jsonrpc":"2.0","id":1,"method":"ping","Method":"ping"}`, 400},
		{"tool call without ID", `{"jsonrpc":"2.0","method":"tools/call"}`, 400},
		{"tool call null ID", `{"jsonrpc":"2.0","id":null,"method":"tools/call"}`, 400},
		{"oversized", strings.Repeat(" ", mcpMaxBodyBytes+1), 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(tc.body))
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			assert.Equal(t, tc.status, res.Code)
		})
	}
}
