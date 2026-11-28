package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mcpAdminFixtureBridge struct {
	list func(*gin.Context, string, int, int) (MCPAdminOperationPage, error)
	call func(*gin.Context, string, map[string]string, url.Values, []byte) (MCPAdminAPIResponse, error)
}

func (b mcpAdminFixtureBridge) List(c *gin.Context, f string, off, n int) (MCPAdminOperationPage, error) {
	return b.list(c, f, off, n)
}

func (b mcpAdminFixtureBridge) Call(c *gin.Context, op string, p map[string]string, q url.Values, body []byte, revision string) (MCPAdminAPIResponse, error) {
	return b.call(c, op, p, q, body)
}

func TestMCPAdminListAndCallUseOnlyReviewedBridge(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	c.Set(MCPAdminAPIContextKey, mcpAdminFixtureBridge{
		list: func(_ *gin.Context, filter string, offset, limit int) (MCPAdminOperationPage, error) {
			assert.Equal(t, "vendor", filter)
			assert.Equal(t, 5, offset)
			assert.Equal(t, 2, limit)
			return MCPAdminOperationPage{Operations: []MCPAdminOperation{{Name: "vendor_lookup"}}, HasMore: true}, nil
		},
		call: func(_ *gin.Context, op string, p map[string]string, q url.Values, body []byte) (MCPAdminAPIResponse, error) {
			assert.Equal(t, "vendor_lookup", op)
			assert.Equal(t, map[string]string{"id": "42"}, p)
			assert.Equal(t, url.Values{"tag": {"qa & support"}}, q)
			assert.JSONEq(t, `{"active":true}`, string(body))
			return MCPAdminAPIResponse{Status: http.StatusOK, ContentType: "application/json; charset=utf-8", Body: []byte(`{"success":true,"message":"private","data":{"id":42},"internal":"private"}`)}, nil
		},
	})
	got, err := runMCPAdminAPI(c, map[string]any{"action": "list", "filter": "vendor", "offset": 5, "limit": 2})
	require.NoError(t, err)
	assert.True(t, got.(MCPAdminOperationPage).HasMore)
	got, err = runMCPAdminAPI(c, map[string]any{
		"action": "call", "operation": "vendor_lookup", "path_params": `{"id":"42"}`,
		"query": `{"tag":"qa & support"}`, "body": `{"active":true}`,
	})
	require.NoError(t, err)
	encoded, err := common.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, `{"success":true,"data":{"id":42}}`, string(encoded))
}

func TestMCPAdminRejectsInvalidParametersBeforeDispatch(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	// Neither callback should run for any of these invalid requests.
	c.Set(MCPAdminAPIContextKey, mcpAdminFixtureBridge{})
	for _, tc := range []struct{ key, val string }{
		{"operation", "/api/vendor"}, {"path_params", `{"id":"a/b"}`}, {"path_params", `{"id":1}`},
		{"query", `{"sort":"a","Sort":"b"}`}, {"query", `{"id":null}`}, {"query", `{"bad\nkey":"yes"}`},
		{"body", `null`}, {"body", `[]`}, {"body", `{} {}`}, {"body", `{"a":{"id":1,"Id":2}}`},
		{"body", strings.Repeat(" ", mcpMaxBodyBytes) + `{}`},
	} {
		req := map[string]any{"action": "call", "operation": "vendor_lookup", tc.key: tc.val}
		_, err := runMCPAdminAPI(c, req)
		require.Error(t, err, "should reject %s", tc.key)
	}
	_, err := runMCPAdminAPI(c, map[string]any{"action": "list", "body": "{}"})
	require.Error(t, err)
	ctx, cancel := context.WithCancel(c.Request.Context())
	cancel()
	c.Request = c.Request.WithContext(ctx)
	_, err = runMCPAdminAPI(c, map[string]any{"action": "list"})
	require.ErrorIs(t, err, context.Canceled)
}

func TestMCPAdminRedactsFailuresAndBoundsResponses(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	for _, tc := range []struct {
		status      int
		media, body string
		dispatchErr error
	}{
		{200, "application/json", `{"success":false,"message":"private detail"}`, nil},
		{200, "application/json", `{"data":"private detail"}`, nil},
		{200, "application/json", `{"success":true,"Success":false}`, nil},
		{200, "application/json", strings.Repeat(" ", MCPAdminMaxResponseBytes) + `{"success":true}`, nil},
		{200, "text/html", "private detail", nil}, {403, "text/plain", "private detail", nil},
		{500, "text/plain", "private detail", nil}, {0, "", "", errors.New("private detail")},
	} {
		c.Set(MCPAdminAPIContextKey, mcpAdminFixtureBridge{call: func(_ *gin.Context, _ string, _ map[string]string, _ url.Values, _ []byte) (MCPAdminAPIResponse, error) {
			return MCPAdminAPIResponse{Status: tc.status, ContentType: tc.media, Body: []byte(tc.body)}, tc.dispatchErr
		}})
		got, err := runMCPAdminAPI(c, map[string]any{"action": "call", "operation": "vendor_lookup"})
		require.Error(t, err)
		assert.Nil(t, got)
		assert.NotContains(t, err.Error(), "private detail")
	}
}
