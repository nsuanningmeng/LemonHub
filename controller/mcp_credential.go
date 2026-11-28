package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func validateMCPManager(c *gin.Context) bool {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	err := model.ValidateMCPBrowserSession(ctx, c.GetInt("id"), c.GetInt("role"), c.GetInt64("auth_version"), c.GetString("session_id"), c.GetInt64("session_version"))
	if err == nil {
		return true
	}
	if errors.Is(err, model.ErrMCPCredentialInvalid) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "account authorization has changed"})
	} else {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "authentication unavailable"})
	}
	return false
}

func ListMCPCredentials(c *gin.Context) {
	if !validateMCPManager(c) {
		return
	}
	ownerID, role := c.GetInt("id"), c.GetInt("role")
	credentials, err := model.ListMCPCredentials(c.Request.Context(), ownerID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "could not list MCP credentials"})
		return
	}
	common.ApiSuccess(c, gin.H{"credentials": credentials, "available_tools": MCPAllowedTools(c.Request.Context(), ownerID, role)})
}

func CreateMCPCredential(c *gin.Context) {
	var req struct {
		Name             string   `json:"name"`
		Scopes           []string `json:"scopes"`
		ExpiresAt        int64    `json:"expires_at"`
		SurveyCampaignID int      `json:"survey_campaign_id"`
	}
	// Read the entire bounded document so trailing or oversized data is rejected.
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
	if err != nil || common.UnmarshalUniqueObject(data, &req) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid MCP credential request"})
		return
	}
	if !validateMCPManager(c) {
		return
	}
	ownerID, role := c.GetInt("id"), c.GetInt("role")
	credential := &model.MCPCredential{
		OwnerID:          ownerID,
		OwnerRole:        role,
		OwnerAuthVersion: c.GetInt64("auth_version"),
		Name:             req.Name,
		Scopes:           req.Scopes,
		ExpiresAt:        req.ExpiresAt,
		SurveyCampaignID: req.SurveyCampaignID,
	}
	secret, err := model.IssueMCPCredential(c.Request.Context(), credential, MCPAllowedTools(c.Request.Context(), ownerID, role))
	if err != nil {
		switch {
		case errors.Is(err, model.ErrMCPName), errors.Is(err, model.ErrMCPExpiry), errors.Is(err, model.ErrMCPScopes), errors.Is(err, model.ErrMCPCampaign), errors.Is(err, model.ErrMCPCredentialLimit):
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		case errors.Is(err, model.ErrMCPCredentialInvalid):
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "account authorization has changed"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "could not create MCP credential"})
		}
		return
	}
	recordManageAudit(c, "mcp.credential.issue", map[string]any{"credential_id": credential.ID})
	common.ApiSuccess(c, gin.H{"credential": credential, "secret": secret})
}

func RevokeMCPCredential(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid credential ID"})
		return
	}
	if !validateMCPManager(c) {
		return
	}
	if err := model.RevokeMCPCredential(c.Request.Context(), c.GetInt("id"), id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "could not revoke MCP credential"})
		return
	}
	recordManageAudit(c, "mcp.credential.revoke_request", map[string]any{"credential_id": id})
	common.ApiSuccess(c, nil)
}
