package controller

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	mcpRedemptionName   = mcpParam{Type: "string", MaxLength: 20, Description: "Printable redemption code label, up to 20 characters."}
	mcpRedemptionAmount = mcpParam{Type: "integer", Minimum: 1, Maximum: common.MaxWalletQuota, Description: "Face value per code in raw wallet quota units."}
	mcpRedemptionExpiry = mcpParam{Type: "integer", Minimum: 0, Maximum: common.MaxWalletQuota, Description: "Expiry as Unix seconds. Zero means no expiry."}
)

var mcpRedemptionTools = []mcpTool{
	{
		Name:        model.MCPRedemptionCreateScope,
		Description: "Issue main-site redemption codes. Keep their bearer keys private. Retry the same operation with its original request key; only the issuing delegation can recover still-usable codes.",
		Properties: map[string]mcpParam{
			"request_key": {Type: "string", MaxLength: 36, Description: "A unique canonical lowercase UUID for this issuance. Reuse only to retry the same request."},
			"name":        mcpRedemptionName, "quota_units": mcpRedemptionAmount, "expired_time": mcpRedemptionExpiry,
			"count": {Type: "integer", Minimum: 1, Maximum: model.MaxRedemptionBatchSize, Description: "Number of codes to issue. Defaults to 1."},
		},
		Required: []string{"request_key", "name", "quota_units"}, Run: mcpCreateRedemptions,
	},
	{
		Name: model.MCPRedemptionReadScope, ReadOnly: true,
		Description: "Read main-site redemption metadata and edit revisions by ID, or list in ascending ID order. When has_more is true, supply the last returned ID as after_id. Status is 1 for enabled, 2 for disabled or 3 for redeemed.",
		Properties:  map[string]mcpParam{"id": mcpManagementID, "after_id": {Type: "integer", Minimum: 0}, "limit": mcpManagementLimit}, Run: mcpReadRedemption,
	},
	{
		Name:        model.MCPRedemptionUpdateScope,
		Description: "Edit an unused main-site redemption code. Supply the latest revision from redemption_read and the fields to change.",
		Properties: map[string]mcpParam{
			"id": mcpManagementID, "base_revision": {Type: "string", MaxLength: 64},
			"name": mcpRedemptionName, "quota_units": mcpRedemptionAmount, "expired_time": mcpRedemptionExpiry,
			"status": {Type: "integer", Minimum: common.RedemptionCodeStatusEnabled, Maximum: common.RedemptionCodeStatusDisabled, Description: "Set 1 to enable or 2 to disable an unused code."},
		}, Required: []string{"id", "base_revision"}, Run: mcpUpdateRedemption,
	},
}

func mcpRedemptionError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, model.ErrMCPRedemptionInput), errors.Is(err, model.ErrMCPRedemptionConflict),
		errors.Is(err, model.ErrMCPRedemptionUsed), errors.Is(err, model.ErrMCPRedemptionCompliance), errors.Is(err, model.ErrMCPRecordChanged):
		return mcpError(err.Error())
	case errors.Is(err, model.ErrMCPCredentialInvalid):
		return mcpError("Authorization is no longer valid.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return mcpError("Main-site redemption code not found.")
	default:
		return err
	}
}

func mcpCreateRedemptions(c *gin.Context, args map[string]any) (any, error) {
	value, _ := c.Get("mcp_credential")
	grant, _ := value.(*model.MCPCredential)
	count, ok := args["count"].(int)
	if !ok {
		count = 1
	}
	expiry, _ := args["expired_time"].(int)
	result, err := model.CreateMCPRedemptions(c.Request.Context(), grant, args["request_key"].(string), args["name"].(string), args["quota_units"].(int), count, int64(expiry))
	return result, mcpRedemptionError(err)
}

func mcpReadRedemption(c *gin.Context, args map[string]any) (any, error) {
	if id, ok := args["id"].(int); ok {
		if len(args) != 1 {
			return nil, mcpError("Supply either id or pagination arguments.")
		}
		result, err := model.GetMCPRedemption(c.Request.Context(), id)
		return result, mcpRedemptionError(err)
	}
	limit, ok := args["limit"].(int)
	if !ok {
		limit = 25
	}
	afterID, _ := args["after_id"].(int)
	page, err := model.ListMCPRedemptions(c.Request.Context(), afterID, limit)
	return page, mcpRedemptionError(err)
}

func mcpUpdateRedemption(c *gin.Context, args map[string]any) (any, error) {
	value, _ := c.Get("mcp_credential")
	grant, _ := value.(*model.MCPCredential)
	patch := model.MCPRedemptionPatch{Name: mcpStringField(args, "name")}
	if quota, ok := args["quota_units"].(int); ok {
		patch.QuotaUnits = &quota
	}
	if status, ok := args["status"].(int); ok {
		patch.Status = &status
	}
	if expiry, ok := args["expired_time"].(int); ok {
		patch.ExpiredTime = &expiry
	}
	result, err := model.UpdateMCPRedemption(c.Request.Context(), grant, args["id"].(int), args["base_revision"].(string), patch)
	return result, mcpRedemptionError(err)
}
