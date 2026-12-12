package controller

import (
	"errors"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var mcpUserAdminTools = []mcpTool{
	{Name: "user_list", ReadOnly: true, Description: "List manageable accounts in ascending ID order, including routing group, status, and revision. Use the last returned ID as after_id when has_more is true.",
		Properties: map[string]mcpParam{"after_id": {Type: "integer", Minimum: 0}, "limit": mcpManagementLimit}, Run: mcpListAdminUsers},
	{Name: "user_admin_read", ReadOnly: true, Description: "Read the routing group, account status, site, role and revision of one manageable account by ID.",
		Properties: map[string]mcpParam{"id": mcpManagementID}, Required: []string{"id"}, Run: mcpReadAdminUser},
	{Name: model.MCPUserSetGroup, Description: "Change one account's routing group to an existing group. A change ends previous login sessions. Supply its revision from user_admin_read or user_list.",
		Properties: map[string]mcpParam{"id": mcpManagementID, "group": {Type: "string", MaxLength: 64}, "base_revision": {Type: "string", MaxLength: 64}}, Required: []string{"id", "group", "base_revision"}, Run: mcpChangeUserAccess},
	{Name: model.MCPUserSetStatus, Description: "Enable or disable one account. A change ends previous login sessions. Root accounts cannot be disabled. Supply its revision from user_admin_read or user_list.",
		Properties: map[string]mcpParam{"id": mcpManagementID, "enabled": {Type: "boolean"}, "base_revision": {Type: "string", MaxLength: 64}}, Required: []string{"id", "enabled", "base_revision"}, Run: mcpChangeUserAccess},
}

func mcpListAdminUsers(c *gin.Context, args map[string]any) (any, error) {
	limit := 25
	if n, provided := args["limit"].(int); provided {
		limit = n
	}
	after, _ := args["after_id"].(int)
	return model.ListMCPAdminUsers(c.Request.Context(), c.GetInt("role"), middleware.EffectiveSiteScope(c), after, limit)
}

func mcpReadAdminUser(c *gin.Context, args map[string]any) (any, error) {
	user, err := model.ReadMCPAdminUser(c.Request.Context(), c.GetInt("role"), middleware.EffectiveSiteScope(c), args["id"].(int))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, mcpError("User not found or unavailable.")
	}
	return user, err
}

func mcpChangeUserAccess(c *gin.Context, args map[string]any) (any, error) {
	groupWriteMu.RLock()
	defer groupWriteMu.RUnlock()
	value, _ := c.Get("mcp_credential")
	cred, _ := value.(*model.MCPCredential)
	change := model.MCPUserAccessChange{Group: mcpStringField(args, "group"), BaseRevision: args["base_revision"].(string)}
	if enabled, ok := args["enabled"].(bool); ok {
		change.Enabled = &enabled
	}
	user, err := change.Apply(c.Request.Context(), cred, middleware.EffectiveSiteScope(c), args["id"].(int))
	switch {
	case errors.Is(err, model.ErrMCPCredentialInvalid):
		return nil, mcpError("Authorization is no longer valid.")
	case errors.Is(err, model.ErrMCPRecordChanged):
		return nil, mcpError("User changed. Read the account again before editing.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil, mcpError("User not found or unavailable.")
	case errors.Is(err, model.ErrMCPUserGroup):
		return nil, mcpError("Choose an existing routing group.")
	case errors.Is(err, model.ErrMCPDisableRoot):
		return nil, mcpError("A root account cannot be disabled.")
	case errors.Is(err, model.ErrMCPUserAuthPublish):
		return nil, mcpError("Account change committed. Read the account and retry the same desired state to refresh its authorization cache.")
	}
	return user, err
}
