package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func adminMutationError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrMCPRecordChanged) {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "Record changed. Read the current record before retrying."})
		return
	}
	common.ApiError(c, err)
}

const (
	MCPAdminAPIContextKey    = "mcp_admin_api"
	MCPAdminMaxResponseBytes = model.MCPAdminMaxResponseBytes
)

func isMCPAdminOperation(c *gin.Context) bool {
	return common.GetContextKeyInt(c, constant.ContextKeyMCPAdminCredentialID) > 0
}

// Formerly unpaginated dashboard lists retain their native shape. MCP can page
// them explicitly; unpaged requests read one sentinel past the projection cap
// so oversized results fail instead of silently reporting an incomplete list.
func dashboardListQuery(c *gin.Context) *gorm.DB {
	db := model.DB.WithContext(c.Request.Context())
	if !isMCPAdminOperation(c) {
		return db
	}
	if c.Query("p") == "" && c.Query("page_size") == "" {
		return db.Limit(MCPAdminMaxListRows + 1)
	}
	page := common.GetPageQuery(c)
	return db.Offset(page.GetStartIdx()).Limit(page.GetPageSize())
}

const MCPAdminMaxListRows = 500

// MCPAdminAPI is provided by the trusted router. List and Call apply the
// current owner's permissions to the same fixed catalog of reviewed operations.
// Call validates each operation's parameter schema, limits response buffering,
// and returns its approved response fields. No URL or headers are caller inputs.
type MCPAdminAPI interface {
	List(c *gin.Context, filter string, offset, limit int) (MCPAdminOperationPage, error)
	Call(c *gin.Context, operation string, pathParams map[string]string, query url.Values, body []byte, baseRevision string) (MCPAdminAPIResponse, error)
}

type MCPAdminOperation struct {
	Name             string `json:"name"`
	Method           string `json:"method"`
	Path             string `json:"path"`
	Description      string `json:"description,omitempty"`
	RequiresRevision bool   `json:"requires_revision,omitempty"`
}

type MCPAdminOperationPage struct {
	Operations []MCPAdminOperation `json:"operations"`
	HasMore    bool                `json:"has_more"`
}

type MCPAdminAPIResponse struct {
	Status      int
	ContentType string
	Body        []byte
}

var adminOperationName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,95}$`)
var adminParamName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
var adminPathValue = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

var mcpDashboardAdminTool = mcpTool{
	Name:        "dashboard_admin_api",
	Description: "List vetted dashboard operations available to this credential, or call one by its exact operation name. path_params and query are JSON object strings of parameter names to single string values. body is an optional JSON object string. Supply only documented parameters for the selected operation.",
	Properties: map[string]mcpParam{
		"action":        {Type: "string", Enum: []string{"list", "call"}},
		"filter":        {Type: "string", MaxLength: 64, Description: "Operation name substring for list"},
		"offset":        {Type: "integer", Minimum: 0, Maximum: 10000, Description: "First index for list (default 0)"},
		"limit":         {Type: "integer", Minimum: 1, Maximum: 50, Description: "Maximum list results (default 25)"},
		"operation":     {Type: "string", MaxLength: 96, Description: "Exact operation name from list"},
		"base_revision": {Type: "string", MaxLength: 64, Description: "For operations marked requires_revision, supply the revision returned by reading this specific record."},
		"path_params":   {Type: "string", MaxLength: 2048, Description: "JSON object string, e.g. {\"id\":\"42\"}"},
		"query":         {Type: "string", MaxLength: 4096, Description: "JSON object string, e.g. {\"page_size\":\"20\"}"},
		"body":          {Type: "string", MaxLength: mcpMaxBodyBytes, Description: "JSON object string containing only operation-specific fields"},
	},
	Required: []string{"action"},
	Run:      runMCPAdminAPI,
}

func mcpNamedParams(args map[string]any, key string, path bool) (map[string]string, error) {
	params := make(map[string]string)
	v, present := args[key]
	if !present {
		return params, nil
	}
	raw, ok := v.(string)
	var fields map[string]json.RawMessage
	if !ok || common.UnmarshalUniqueObject([]byte(raw), &fields) != nil || len(fields) > 20 {
		return nil, mcpError("Expected a small JSON object of named string parameters.")
	}
	for name, data := range fields {
		var s string
		if !adminParamName.MatchString(name) || common.GetJsonType(data) != "string" || common.Unmarshal(data, &s) != nil ||
			len(s) > 1024 || strings.IndexFunc(s, unicode.IsControl) >= 0 || (path && !adminPathValue.MatchString(s)) {
			return nil, mcpError("Invalid named parameter.")
		}
		params[name] = s
	}
	return params, nil
}

func runMCPAdminAPI(c *gin.Context, args map[string]any) (any, error) {
	value, _ := c.Get(MCPAdminAPIContextKey)
	bridge, ok := value.(MCPAdminAPI)
	if !ok {
		return nil, mcpError("Dashboard operations are unavailable.")
	}
	if err := c.Request.Context().Err(); err != nil {
		return nil, err
	}
	switch args["action"] {
	case "list":
		for _, key := range []string{"operation", "body", "path_params", "query", "base_revision"} {
			if _, ok := args[key]; ok {
				return nil, mcpError("Call parameters cannot be used with list.")
			}
		}
		filter, _ := args["filter"].(string)
		offset, _ := args["offset"].(int)
		limit, _ := args["limit"].(int)
		if limit == 0 {
			limit = 25
		}
		if strings.IndexFunc(filter, unicode.IsControl) >= 0 || offset < 0 || offset > 10000 || limit < 1 || limit > 50 {
			return nil, mcpError("Invalid operation list filters.")
		}
		page, err := bridge.List(c, filter, offset, limit)
		if err != nil {
			return nil, mcpError("The administrative operation list is unavailable.")
		}
		if len(page.Operations) > limit {
			return nil, mcpError("The operation list exceeds the requested limit.")
		}
		encoded, err := common.Marshal(page)
		if err != nil || len(encoded) > MCPAdminMaxResponseBytes {
			return nil, mcpError("The operation list is too large. Request fewer operations.")
		}
		return page, nil
	case "call":
		for _, key := range []string{"filter", "offset", "limit"} {
			if _, ok := args[key]; ok {
				return nil, mcpError("List parameters cannot be used with call.")
			}
		}
	default:
		return nil, mcpError("Unknown administrative action.")
	}
	op, _ := args["operation"].(string)
	if !adminOperationName.MatchString(op) {
		return nil, mcpError("An exact operation name from list is required.")
	}
	path, err := mcpNamedParams(args, "path_params", true)
	if err != nil {
		return nil, err
	}
	query, err := mcpNamedParams(args, "query", false)
	if err != nil {
		return nil, err
	}
	values := url.Values{}
	for k, v := range query {
		values.Set(k, v)
	}
	var body []byte
	if v, present := args["body"]; present {
		input, ok := v.(string)
		var fields map[string]json.RawMessage
		if !ok || len(input) > mcpMaxBodyBytes || common.UnmarshalUniqueObject([]byte(input), &fields) != nil {
			return nil, mcpError("Expected one bounded JSON object as the request body.")
		}
		body = []byte(input)
	}
	revision, _ := args["base_revision"].(string)
	resp, err := bridge.Call(c, op, path, values, body, revision)
	if err != nil {
		return nil, mcpError("The administrative operation could not be confirmed. Review the current state before retrying.")
	}
	switch resp.Status {
	case http.StatusForbidden, http.StatusUnauthorized:
		return nil, mcpError("The administrative operation is not authorized.")
	case http.StatusNotFound:
		return nil, mcpError("The administrative operation or resource is unavailable.")
	case http.StatusPreconditionRequired:
		return nil, mcpError("Read this record and supply its base_revision. No change was applied.")
	case http.StatusConflict:
		if op == "user_subscription_assign" || op == "user_subscription_reset" {
			return nil, mcpError("The request key conflicts with an earlier command or billing is pending. Check the subscription history and reuse the original key and arguments for any retry.")
		}
		return nil, mcpError("The resource changed. Read its current state.")
	case http.StatusTooManyRequests:
		return nil, mcpError("The administrative operation is rate limited.")
	case http.StatusNoContent:
		if len(resp.Body) == 0 {
			return gin.H{"success": true}, nil
		}
		return nil, mcpError("Invalid dashboard result. Verify the operation state before retrying.")
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return nil, mcpError("The dashboard rejected the administrative operation.")
	}
	media, _, err := mime.ParseMediaType(resp.ContentType)
	if err != nil || media != "application/json" || len(resp.Body) > MCPAdminMaxResponseBytes {
		return nil, mcpError("The dashboard result cannot be returned. Verify the operation state before retrying.")
	}
	var fields map[string]json.RawMessage
	if common.UnmarshalUniqueObject(resp.Body, &fields) != nil || !bytes.Equal(fields["success"], []byte("true")) {
		// Upstream message strings can contain echoed inputs, credentials or DB
		// details. The HTTP status alone also misses HTTP-200 business failures.
		return nil, mcpError("The dashboard did not confirm success. Check the operation state before retrying.")
	}
	return gin.H{"success": true, "data": fields["data"]}, nil
}
