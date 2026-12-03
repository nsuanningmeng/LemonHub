package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func validateMCPManager(c *gin.Context) bool {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	err := model.ValidateMCPBrowserSession(ctx, c.GetInt("id"), c.GetInt("role"), c.GetInt64("auth_version"), c.GetString("session_id"), c.GetInt64("session_version"))
	if err == nil {
		return true
	}
	c.Abort()
	if errors.Is(err, model.ErrMCPCredentialInvalid) {
		writeMCPManagementError(c, http.StatusForbidden, i18n.MsgMCPAuthorizationChanged)
	} else {
		writeMCPManagementError(c, http.StatusServiceUnavailable, i18n.MsgMCPAuthenticationUnavailable)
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
		writeMCPManagementError(c, http.StatusInternalServerError, i18n.MsgMCPCredentialListFailed)
		return
	}
	authVersion := c.GetInt64("auth_version")
	for i := range credentials {
		if credentials[i].OwnerRole != role || credentials[i].OwnerAuthVersion != authVersion {
			credentials[i].Revision = ""
		}
	}
	data := gin.H{"credentials": credentials, "available_tools": MCPAllowedTools(c.Request.Context(), ownerID, role)}
	if config, ok := common.GetMCPOAuthConfig(); ok {
		data["oauth_client_id"] = config.ClientID
		data["oauth_resource"] = config.Issuer + "/mcp"
	}
	common.ApiSuccess(c, data)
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
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgInvalidParams)
		return
	}
	if !validateMCPManager(c) {
		return
	}
	if _, ok := common.GetMCPOAuthConfig(); !ok {
		writeMCPManagementError(c, http.StatusServiceUnavailable, i18n.MsgMCPOAuthNotConfigured)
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
	available := MCPAllowedTools(c.Request.Context(), ownerID, role)
	if role == common.RoleRootUser && req.SurveyCampaignID > 0 && slices.Contains(req.Scopes, mcpSurveyGrant.Name) {
		// Issuance validates the campaign under the same transaction as the credential.
		available = append(available, mcpSurveyGrant.Name)
	}
	err = model.CreateMCPOAuthDelegation(c.Request.Context(), credential, available)
	if err != nil {
		writeMCPCredentialError(c, err, i18n.MsgMCPCredentialCreateFailed)
		return
	}
	recordManageAudit(c, "mcp.credential.issue", map[string]any{"credential_id": credential.ID})
	common.ApiSuccess(c, gin.H{"credential": credential})
}

func UpdateMCPCredential(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgInvalidId)
		return
	}
	var fields map[string]json.RawMessage
	body, valid := readMCPOAuthBody(c, "application/json", 16<<10)
	if !valid || common.UnmarshalUniqueObject(body, &fields) != nil {
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgInvalidParams)
		return
	}
	for key, value := range fields {
		if (key != "base_revision" && key != "name" && key != "scopes" && key != "expires_at") || common.GetJsonType(value) == "null" {
			writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgInvalidParams)
			return
		}
	}
	var edit model.MCPCredentialEdit
	if common.Unmarshal(body, &edit) != nil {
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgInvalidParams)
		return
	}
	if !validateMCPManager(c) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	manager := model.MCPManagerSession{OwnerID: c.GetInt("id"), Role: c.GetInt("role"), AuthVersion: c.GetInt64("auth_version"),
		SessionID: c.GetString("session_id"), SessionVersion: c.GetInt64("session_version")}
	var available []string
	if edit.Scopes != nil {
		available = MCPAllowedTools(ctx, manager.OwnerID, manager.Role)
		if manager.Role == common.RoleRootUser {
			// The model admits the activity tool only on its original bound delegation.
			available = append(available, mcpSurveyGrant.Name)
		}
	}
	credential, reauthorize, err := model.UpdateMCPOAuthDelegation(ctx, manager, id, edit, available)
	if err != nil {
		writeMCPCredentialError(c, err, i18n.MsgMCPCredentialUpdateFailed)
		return
	}
	recordManageAudit(c, "mcp.credential.update", map[string]any{"credential_id": id, "reauthorization_required": reauthorize})
	common.ApiSuccess(c, gin.H{"credential": credential, "reauthorization_required": reauthorize})
}

func writeMCPCredentialError(c *gin.Context, err error, fallback string) {
	switch {
	case errors.Is(err, model.ErrMCPCredentialEdit):
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgInvalidParams)
	case errors.Is(err, model.ErrMCPRecordChanged):
		writeMCPManagementError(c, http.StatusConflict, i18n.MsgMCPCredentialChanged)
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeMCPManagementError(c, http.StatusNotFound, i18n.MsgNotFound)
	case errors.Is(err, model.ErrMCPName):
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgMCPCredentialName)
	case errors.Is(err, model.ErrMCPExpiry):
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgMCPCredentialExpiry)
	case errors.Is(err, model.ErrMCPScopes):
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgMCPCredentialScopes)
	case errors.Is(err, model.ErrMCPCampaign):
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgMCPCredentialCampaign)
	case errors.Is(err, model.ErrMCPCredentialLimit):
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgMCPCredentialLimit)
	case errors.Is(err, model.ErrMCPCredentialInvalid):
		writeMCPManagementError(c, http.StatusForbidden, i18n.MsgMCPAuthorizationChanged)
	default:
		writeMCPManagementError(c, http.StatusInternalServerError, fallback)
	}
}

func RevokeMCPCredential(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		writeMCPManagementError(c, http.StatusBadRequest, i18n.MsgInvalidId)
		return
	}
	if !validateMCPManager(c) {
		return
	}
	if err := model.RevokeMCPCredential(c.Request.Context(), c.GetInt("id"), id); err != nil {
		writeMCPManagementError(c, http.StatusInternalServerError, i18n.MsgMCPCredentialRevokeFailed)
		return
	}
	recordManageAudit(c, "mcp.credential.revoke_request", map[string]any{"credential_id": id})
	common.ApiSuccess(c, nil)
}
