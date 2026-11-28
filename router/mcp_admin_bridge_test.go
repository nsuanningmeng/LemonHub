package router

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPAdminGuardRequiresOriginalRouteHandlerAndAdministrativeChain(t *testing.T) {
	for _, tc := range []struct {
		name, requestedPath, registeredPath string
		gate                                gin.HandlerFunc
		catalogRole                         int
		wantOriginalAuth                    bool
	}{
		{"actual admin route", "/api/example/12", "/api/example/:id", middleware.AdminAuth(), common.RoleAdminUser, true},
		{"actual root route", "/api/example/12", "/api/example/:id", middleware.RootAuth(), common.RoleRootUser, true},
		{"root-only entries may require stronger access", "/api/example/12", "/api/example/:id", middleware.AdminAuth(), common.RoleRootUser, true},
		{"unchanged path became user-level", "/api/example/12", "/api/example/:id", middleware.UserAuth(), common.RoleAdminUser, false},
		{"root cannot be catalogued as admin", "/api/example/12", "/api/example/:id", middleware.RootAuth(), common.RoleAdminUser, false},
		{"different registered path", "/api/other", "/api/example/:id", middleware.AdminAuth(), common.RoleAdminUser, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			newMCPAdminBridge(engine)
			reachedBeforeAuth, handlerRan := false, false
			handler := func(c *gin.Context) { handlerRan = true; c.Status(http.StatusOK) }
			engine.GET("/api/example/:id", func(c *gin.Context) { reachedBeforeAuth = true; c.Next() }, tc.gate, handler)
			engine.GET("/api/other", handler)
			r := mcpAdminRoute{Method: http.MethodGet, Path: tc.registeredPath, Handler: handler, MinRole: tc.catalogRole}
			marker := &mcpAdminDispatch{route: r}
			req := httptest.NewRequest(http.MethodGet, tc.requestedPath, nil)
			req = req.WithContext(context.WithValue(req.Context(), mcpAdminDispatchKey{}, marker))
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, tc.wantOriginalAuth, reachedBeforeAuth)
			assert.Equal(t, tc.wantOriginalAuth, marker.matched)
			assert.False(t, handlerRan)
			assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, w.Code)
		})
	}
}

func TestMCPAdminFreezeExcludesMissingOrChangedHandlersAndAmbiguousNames(t *testing.T) {
	engine := gin.New()
	b := newMCPAdminBridge(engine)
	first := func(c *gin.Context) { c.String(http.StatusOK, "one") }
	changed := func(c *gin.Context) { c.String(http.StatusOK, "two") }
	engine.GET("/api/example/", middleware.AdminAuth(), first)
	engine.GET("/api/mcp/private", middleware.AdminAuth(), first)
	valid := mcpAdminRoute{Name: "read", Method: http.MethodGet, Path: "/api/example/", Handler: first, MinRole: common.RoleAdminUser}
	otherHandler := valid
	otherHandler.Name, otherHandler.Handler = "changed", changed
	recursive := valid
	recursive.Name, recursive.Path = "recursive", "/api/mcp/private"
	missing := valid
	missing.Name, missing.Path = "missing", "/api/unregistered"
	duplicate := valid
	duplicate.Name = "duplicate"
	b.freeze([]mcpAdminRoute{valid, otherHandler, recursive, missing, duplicate, duplicate})
	require.Len(t, b.routes, 1)
	assert.Contains(t, b.routes, "read")
}

func TestMCPAdminRoutePathRequiresExactCanonicalNumericBindings(t *testing.T) {
	route := mcpAdminRoute{Path: "/api/example/:id/items/:model_id"}
	path, err := route.requestPath(map[string]string{"id": "7", "model_id": "31"})
	require.NoError(t, err)
	assert.Equal(t, "/api/example/7/items/31", path)
	for name, params := range map[string]map[string]string{
		"empty": {"id": "7"}, "extra": {"id": "7", "model_id": "31", "unknown": "1"},
		"non-canonical": {"id": "07", "model_id": "31"}, "nonpositive": {"id": "0", "model_id": "31"},
		"not one segment": {"id": "7/8", "model_id": "31"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := route.requestPath(params)
			assert.Error(t, err)
		})
	}
}

func TestMCPAdminResponsesReturnOnlyExplicitSuccessFields(t *testing.T) {
	result := func(project func(json.RawMessage) (any, error)) controller.MCPAdminAPIResponse {
		w := &mcpAdminResponseWriter{header: make(http.Header)}
		w.header.Set("Content-Type", "application/json; charset=utf-8")
		w.header.Set("X-Internal-Diagnostics", "private")
		_, err := w.Write([]byte(`{"success":true,"data":{"public":"shared","internal":"private"},"message":"private","diagnostic":"private"}`))
		require.NoError(t, err)
		response, err := w.result(mcpAdminRoute{Project: project})
		require.NoError(t, err)
		return response
	}
	assert.JSONEq(t, `{"success":true}`, string(result(nil).Body))
	projected := result(func(raw json.RawMessage) (any, error) {
		var allowed struct {
			Public string `json:"public"`
		}
		err := common.Unmarshal(raw, &allowed)
		return allowed, err
	})
	assert.JSONEq(t, `{"success":true,"data":{"public":"shared"}}`, string(projected.Body))
}

func TestMCPAdminResponsesDiscardUnsupportedDeliveryAndSensitiveErrors(t *testing.T) {
	for _, tc := range []struct {
		name, header, value, body string
		status                    int
		flush                     bool
	}{
		{"attachment", "Content-Disposition", "attachment; filename=export.json", `{"success":true}`, 200, false},
		{"redirect", "Location", "/login", `{"success":true}`, 302, false},
		{"response cookie", "Set-Cookie", "session=private", `{"success":true}`, 200, false},
		{"compressed", "Content-Encoding", "gzip", `{"success":true}`, 200, false},
		{"binary", "Content-Type", "application/octet-stream", "private", 200, false},
		{"stream", "", "", `{"success":true}`, 200, true},
		{"too large", "", "", strings.Repeat("x", controller.MCPAdminMaxResponseBytes+1), 200, false},
		{"application error", "", "", `{"success":false,"message":"private"}`, 200, false},
		{"server error", "", "", `{"success":false,"message":"private"}`, 500, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &mcpAdminResponseWriter{header: make(http.Header)}
			w.header.Set("Content-Type", "application/json")
			if tc.header != "" {
				w.header.Set(tc.header, tc.value)
			}
			w.WriteHeader(tc.status)
			if tc.flush {
				w.Flush()
			}
			_, _ = w.Write([]byte(tc.body))
			response, err := w.result(mcpAdminRoute{Project: func(json.RawMessage) (any, error) { return nil, errors.New("unexpected projection") }})
			assert.ErrorIs(t, err, errMCPAdminDispatch)
			assert.Empty(t, response.Body)
		})
	}
}

func TestMCPAdminCatalogMatchesCurrentGuardedDashboard(t *testing.T) {
	engine := gin.New()
	bridge := newMCPAdminBridge(engine)
	// Stop after the bridge has inspected the complete matched handler chain.
	// Discovering which operations exist must never execute dashboard handlers.
	engine.Use(func(c *gin.Context) { c.AbortWithStatus(http.StatusNoContent) })
	SetApiRouter(engine)
	bridge.freeze(mcpAdminCatalog)
	require.NotEmpty(t, bridge.ordered)
	require.Len(t, bridge.ordered, len(mcpAdminCatalog))
	for _, route := range bridge.ordered {
		t.Run(route.Name, func(t *testing.T) {
			params := make(map[string]string)
			for _, part := range strings.Split(route.Path, "/") {
				if strings.HasPrefix(part, ":") {
					params[part[1:]] = "7"
				}
			}
			path, err := route.requestPath(params)
			require.NoError(t, err)
			marker := &mcpAdminDispatch{route: route}
			ctx := context.WithValue(context.Background(), mcpAdminDispatchKey{}, marker)
			request := httptest.NewRequest(route.Method, path, nil).WithContext(ctx)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, request)
			assert.True(t, marker.matched)
			assert.Equal(t, http.StatusNoContent, w.Code)
		})
	}
}

func TestMCPAdminResponseStopsGinStreamsBeforeReadingAnEvent(t *testing.T) {
	writer := &mcpAdminResponseWriter{header: make(http.Header)}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/example", nil)
	sent := false
	c.Stream(func(_ io.Writer) bool { sent = true; return false })
	assert.False(t, sent)
	_, err := writer.result(mcpAdminRoute{})
	assert.ErrorIs(t, err, errMCPAdminDispatch)
}
