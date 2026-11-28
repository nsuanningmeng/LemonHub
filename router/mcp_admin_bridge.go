package router

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

var (
	adminRevision       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errMCPAdminDispatch = errors.New("administrative operation unavailable")
	adminBridgeName     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,95}$`)
)

type mcpAdminRoute struct {
	Name, Description, Method, Path string
	MinRole                         int
	Permission                      authz.Permission
	Handler                         gin.HandlerFunc
	RefreshesPricing                bool
	RequiresRevision                bool
	// With no validator, only a request without query parameters or body is allowed.
	Validate func(url.Values, []byte) error
	// Only projected success data may leave the bridge. A nil projector yields a receipt.
	Project func(json.RawMessage) (any, error)
}

type mcpAdminBridge struct {
	engine           *gin.Engine
	routes           map[string]mcpAdminRoute
	ordered          []mcpAdminRoute
	pricingWrite     sync.Mutex
	nextPricingWrite time.Time
}

type mcpAdminDispatchKey struct{}
type mcpAdminDispatch struct {
	route   mcpAdminRoute
	matched bool
}

func newMCPAdminBridge(engine *gin.Engine) *mcpAdminBridge {
	b := &mcpAdminBridge{engine: engine}
	engine.Use(b.guard)
	return b
}

// freeze runs once, after API registration and before serving. A moved or
// renamed handler must be reviewed again even if its old path still exists.
func (b *mcpAdminBridge) freeze(catalog []mcpAdminRoute) {
	registered := make(map[string]uintptr)
	for _, r := range b.engine.Routes() {
		registered[r.Method+" "+r.Path] = reflect.ValueOf(r.HandlerFunc).Pointer()
	}
	b.routes = make(map[string]mcpAdminRoute, len(catalog))
	counts := make(map[string]int)
	for _, r := range catalog {
		counts[r.Name]++
	}
	b.ordered = nil
	for _, r := range catalog {
		if counts[r.Name] != 1 || !adminBridgeName.MatchString(r.Name) || r.Handler == nil ||
			(r.MinRole != common.RoleAdminUser && r.MinRole != common.RoleRootUser) ||
			!strings.HasPrefix(r.Path, "/api/") || strings.HasPrefix(r.Path, "/api/mcp") ||
			strings.ContainsAny(r.Path, "*.%?#\\") || strings.Contains(r.Path, "//") ||
			registered[r.Method+" "+r.Path] != reflect.ValueOf(r.Handler).Pointer() {
			continue
		}
		switch r.Method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			b.routes[r.Name] = r
			b.ordered = append(b.ordered, r)
		}
	}
	sort.Slice(b.ordered, func(i, j int) bool { return b.ordered[i].Name < b.ordered[j].Name })
}

// A typed context marker never crosses the network. Verify the *matched* Gin
// chain before its handlers run, including static-route precedence and NoRoute.
func (b *mcpAdminBridge) guard(c *gin.Context) {
	dispatch, _ := c.Request.Context().Value(mcpAdminDispatchKey{}).(*mcpAdminDispatch)
	if dispatch == nil {
		if c.FullPath() == "/mcp" {
			c.Set(controller.MCPAdminAPIContextKey, b)
		}
		c.Next()
		return
	}
	r := dispatch.route
	if c.Request.Method != r.Method || c.FullPath() != r.Path ||
		r.Handler == nil || c.Handler() == nil || reflect.ValueOf(c.Handler()).Pointer() != reflect.ValueOf(r.Handler).Pointer() {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	handlers := c.HandlerNames()
	admin := runtime.FuncForPC(reflect.ValueOf(middleware.AdminAuth()).Pointer()).Name()
	root := runtime.FuncForPC(reflect.ValueOf(middleware.RootAuth()).Pointer()).Name()
	hasRoot := slices.Contains(handlers, root)
	if (!hasRoot && !slices.Contains(handlers, admin)) || (hasRoot && r.MinRole != common.RoleRootUser) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	dispatch.matched = true
	c.Next()
}

func adminBridgeOwner(c *gin.Context) bool {
	value, _ := c.Get("mcp_credential")
	cred, ok := value.(*model.MCPCredential)
	return ok && cred != nil && len(cred.Scopes) == 1 && cred.Allows(model.MCPDashboardAPIScope) &&
		c.GetInt("id") == cred.OwnerID && c.GetInt("role") == cred.OwnerRole &&
		model.RevalidateMCPCredential(c.Request.Context(), cred) == nil
}

func (r mcpAdminRoute) permitted(c *gin.Context) bool {
	role, id := c.GetInt("role"), c.GetInt("id")
	return role >= r.MinRole && (r.Permission == (authz.Permission{}) ||
		(authz.Can(id, role, r.Permission) && authz.CanCurrent(c.Request.Context(), model.DB, id, role, r.Permission)))
}

func (b *mcpAdminBridge) List(c *gin.Context, filter string, offset, limit int) (controller.MCPAdminOperationPage, error) {
	page := controller.MCPAdminOperationPage{Operations: []controller.MCPAdminOperation{}}
	if offset < 0 || limit < 1 || limit > 100 || len(filter) > 128 || !adminBridgeOwner(c) {
		return page, errMCPAdminDispatch
	}
	filter = strings.ToLower(filter)
	for _, r := range b.ordered {
		if !strings.Contains(strings.ToLower(r.Name+" "+r.Path+" "+r.Description), filter) || !r.permitted(c) {
			continue
		}
		if offset > 0 {
			offset--
			continue
		}
		if len(page.Operations) == limit {
			page.HasMore = true
			break
		}
		page.Operations = append(page.Operations, controller.MCPAdminOperation{Name: r.Name, Method: r.Method, Path: r.Path, Description: r.Description, RequiresRevision: r.RequiresRevision})
	}
	return page, nil
}

func (r mcpAdminRoute) requestPath(params map[string]string) (string, error) {
	parts := strings.Split(r.Path, "/")
	expected := 0
	for i, part := range parts {
		if !strings.HasPrefix(part, ":") {
			continue
		}
		expected++
		value := params[part[1:]]
		id, err := strconv.Atoi(value)
		if err != nil || id <= 0 || strconv.Itoa(id) != value {
			return "", errMCPAdminDispatch
		}
		parts[i] = value
	}
	if len(params) != expected {
		return "", errMCPAdminDispatch
	}
	return strings.Join(parts, "/"), nil
}

func (b *mcpAdminBridge) Call(c *gin.Context, op string, params map[string]string, query url.Values, body []byte, revision string) (controller.MCPAdminAPIResponse, error) {
	r, ok := b.routes[op]
	if !ok || !adminBridgeOwner(c) || !r.permitted(c) {
		return controller.MCPAdminAPIResponse{Status: http.StatusForbidden}, nil
	}
	c.Set("mcp_admin_operation", r.Name)
	if r.RequiresRevision && !adminRevision.MatchString(revision) {
		return controller.MCPAdminAPIResponse{Status: http.StatusPreconditionRequired}, nil
	}
	if !r.RequiresRevision && revision != "" {
		return controller.MCPAdminAPIResponse{Status: http.StatusBadRequest}, nil
	}
	path, err := r.requestPath(params)
	if err != nil {
		return controller.MCPAdminAPIResponse{}, err
	}
	if id, err := strconv.Atoi(params["id"]); err == nil {
		c.Set("mcp_admin_target_id", id)
	}
	if len(query) > 16 || len(query.Encode()) > 4096 || len(body) > 32<<10 {
		return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
	}
	for _, values := range query {
		if len(values) != 1 {
			return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
		}
	}
	if len(body) > 0 {
		var fields map[string]json.RawMessage
		if r.Method == http.MethodGet || r.Method == http.MethodDelete || common.UnmarshalUniqueObject(body, &fields) != nil {
			return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
		}
	}
	if r.Validate == nil {
		if len(query) != 0 || len(body) != 0 {
			return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
		}
	} else if err := r.Validate(query, body); err != nil {
		return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
	}

	ctx := c.Request.Context()
	if r.RequiresRevision {
		ctx = model.WithMCPRecordRevision(ctx, revision)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, path, bytes.NewReader(body))
	if err != nil {
		return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
	}
	req.Host = c.Request.Host
	req.RemoteAddr = net.JoinHostPort(c.ClientIP(), "0")
	req.URL.RawQuery = query.Encode()
	req.RequestURI = req.URL.RequestURI()
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req, err = middleware.WithMCPAdminOperation(c, req, r.Method, r.Path)
	if err != nil {
		return controller.MCPAdminAPIResponse{Status: http.StatusForbidden}, nil
	}
	// Model metadata writes synchronously rebuild the entire node's pricing
	// cache. Share one budget across owners and all three mutations, and do
	// not queue a second rebuild behind a slow one.
	if r.RefreshesPricing {
		if !b.pricingWrite.TryLock() {
			return controller.MCPAdminAPIResponse{Status: http.StatusTooManyRequests}, nil
		}
		defer b.pricingWrite.Unlock()
		now := time.Now()
		if now.Before(b.nextPricingWrite) {
			return controller.MCPAdminAPIResponse{Status: http.StatusTooManyRequests}, nil
		}
		b.nextPricingWrite = now.Add(10 * time.Second)
	}
	dispatch := &mcpAdminDispatch{route: r}
	req = req.WithContext(context.WithValue(req.Context(), mcpAdminDispatchKey{}, dispatch))
	writer := &mcpAdminResponseWriter{header: make(http.Header)}
	b.engine.ServeHTTP(writer, req)
	if !dispatch.matched {
		return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
	}
	return writer.result(r)
}

type mcpAdminResponseWriter struct {
	header  http.Header
	body    bytes.Buffer
	status  int
	invalid bool
}

func (w *mcpAdminResponseWriter) Header() http.Header { return w.header }

func (w *mcpAdminResponseWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	contentType, _, err := mime.ParseMediaType(w.header.Get("Content-Type"))
	w.invalid = w.invalid || w.header.Get("Content-Encoding") != "" || w.header.Get("Content-Disposition") != "" ||
		w.header.Get("Location") != "" || len(w.header.Values("Set-Cookie")) != 0 ||
		(status != http.StatusNoContent && (err != nil || contentType != "application/json"))
}

func (w *mcpAdminResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.status < 200 || w.status >= 300 {
		// Downstream errors may contain private diagnostics. Retain only their status.
		return len(p), nil
	}
	if w.invalid || len(p) > controller.MCPAdminMaxResponseBytes-w.body.Len() {
		w.invalid = true
		return 0, errMCPAdminDispatch
	}
	return w.body.Write(p)
}

// Even JSON-labeled streaming handlers cannot be replayed as successful MCP calls.
func (w *mcpAdminResponseWriter) Flush() { w.invalid = true }

func (w *mcpAdminResponseWriter) CloseNotify() <-chan bool {
	w.invalid = true
	closed := make(chan bool)
	close(closed)
	return closed
}

func (w *mcpAdminResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.invalid = true
	return nil, nil, errMCPAdminDispatch
}

func (w *mcpAdminResponseWriter) result(r mcpAdminRoute) (controller.MCPAdminAPIResponse, error) {
	resp := controller.MCPAdminAPIResponse{Status: w.status}
	switch w.status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests:
		return resp, nil
	case http.StatusNoContent:
		if !w.invalid && w.body.Len() == 0 {
			return resp, nil
		}
		return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
	}
	if w.status < 200 || w.status >= 300 || w.invalid {
		return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
	}
	var envelope map[string]json.RawMessage
	var success bool
	if common.UnmarshalUniqueObject(w.body.Bytes(), &envelope) != nil || common.Unmarshal(envelope["success"], &success) != nil || !success {
		return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
	}
	output := gin.H{"success": true}
	if r.Project != nil {
		data, err := r.Project(envelope["data"])
		if err != nil {
			return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
		}
		output["data"] = data
	}
	encoded, err := common.Marshal(output)
	if err != nil || len(encoded) > controller.MCPAdminMaxResponseBytes {
		return controller.MCPAdminAPIResponse{}, errMCPAdminDispatch
	}
	resp.ContentType, resp.Body = "application/json", encoded
	return resp, nil
}
