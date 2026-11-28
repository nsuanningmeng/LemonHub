package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func CreateMCPSurveyCampaign(c *gin.Context) {
	var input struct {
		CampaignKey string `json:"campaign_key"`
		Title       string `json:"title"`
		QuotaUnits  int    `json:"quota_units"`
		EndsAt      int64  `json:"ends_at"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10))
	if err != nil || common.UnmarshalUniqueObject(body, &input) != nil {
		writeMCPManagementError(c, http.StatusOK, i18n.MsgMCPSurveyInvalid)
		return
	}
	if input.EndsAt <= 0 {
		writeMCPManagementError(c, http.StatusOK, i18n.MsgMCPSurveyDeadlineRequired)
		return
	}
	if !validateMCPManager(c) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	campaign, err := model.CreateMCPSurveyCampaign(ctx, c.GetInt("id"), c.GetInt64("auth_version"), input.CampaignKey, input.Title, input.QuotaUnits, input.EndsAt)
	if err != nil {
		surveyAdminError(c, err)
		return
	}
	recordManageAudit(c, "mcp.survey.campaign", map[string]any{"campaign_id": campaign.ID, "quota_units": campaign.QuotaUnits, "ends_at": campaign.EndsAt})
	common.ApiSuccess(c, campaign)
}

func EndMCPSurveyCampaign(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		writeMCPManagementError(c, http.StatusOK, i18n.MsgInvalidId)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10))
	if err != nil || common.UnmarshalUniqueObject(body, &struct{}{}) != nil {
		writeMCPManagementError(c, http.StatusOK, i18n.MsgInvalidParams)
		return
	}
	if !validateMCPManager(c) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	if err := model.EndMCPSurveyCampaign(ctx, c.GetInt("id"), c.GetInt64("auth_version"), id); err != nil {
		surveyAdminError(c, err)
		return
	}
	recordManageAudit(c, "mcp.survey.end", map[string]any{"campaign_id": id})
	common.ApiSuccess(c, gin.H{"campaign_id": id})
}

func ImportMCPSurveyEvidence(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		writeMCPManagementError(c, http.StatusOK, i18n.MsgInvalidId)
		return
	}
	var input struct {
		Entries []model.SurveyEvidenceInput `json:"entries"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	if err != nil || common.UnmarshalUniqueObject(body, &input) != nil {
		writeMCPManagementError(c, http.StatusOK, i18n.MsgMCPSurveyInvalid)
		return
	}
	if !validateMCPManager(c) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	if err := model.ImportMCPSurveyEvidence(ctx, id, c.GetInt("id"), c.GetInt64("auth_version"), input.Entries); err != nil {
		surveyAdminError(c, err)
		return
	}
	recordManageAudit(c, "mcp.survey.evidence_import", map[string]any{"campaign_id": id, "entries": len(input.Entries)})
	common.ApiSuccess(c, gin.H{"campaign_id": id, "entries": len(input.Entries)})
}

func surveyAdminError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrMCPCredentialInvalid):
		writeMCPManagementError(c, http.StatusForbidden, i18n.MsgForbidden)
	case errors.Is(err, model.ErrSurveyConflict):
		writeMCPManagementError(c, http.StatusOK, i18n.MsgMCPSurveyConflict)
	case errors.Is(err, model.ErrSurveyInvalid):
		writeMCPManagementError(c, http.StatusOK, i18n.MsgMCPSurveyInvalid)
	case errors.Is(err, model.ErrSurveyUnavailable):
		writeMCPManagementError(c, http.StatusOK, i18n.MsgMCPSurveyInactive)
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, model.ErrRewardUserUnavailable):
		writeMCPManagementError(c, http.StatusOK, i18n.MsgMCPSurveyUnavailable)
	default:
		writeMCPManagementError(c, http.StatusOK, i18n.MsgOperationFailed)
	}
}

func writeMCPManagementError(c *gin.Context, status int, key string) {
	// Authentication and database failures must not trigger another user lookup.
	lang := i18n.ParseAcceptLanguage(c.GetHeader("Accept-Language"))
	c.JSON(status, gin.H{"success": false, "code": key, "message": i18n.Translate(lang, key)})
}

func GrantMCPSurveyReward(c *gin.Context, args map[string]any) (any, error) {
	value, _ := c.Get("mcp_credential")
	credential, _ := value.(*model.MCPCredential)
	userID, userOK := args["user_id"].(int)
	submissionID, submissionOK := args["submission_id"].(string)
	if !credential.Allows("survey_reward_grant") || credential.SurveyCampaignID <= 0 || credential.OwnerRole != common.RoleRootUser ||
		c.GetInt("id") != credential.OwnerID ||
		!userOK || !submissionOK || len(args) != 2 {
		return nil, mcpError("Verified survey reward unavailable")
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	receipt, units, credited, err := model.GrantMCPSurveyReward(ctx, credential, userID, submissionID)
	if err != nil {
		if errors.Is(err, model.ErrSurveyUnavailable) {
			return nil, mcpError("Verified survey reward unavailable")
		}
		return nil, err
	}
	if credited {
		model.RecordLog(userID, model.LogTypeSystem, fmt.Sprintf("问卷奖励（活动 #%d，凭据记录 #%d），获得额度 %s", receipt.CampaignID, receipt.ID, logger.LogQuota(units)))
	}
	return gin.H{"receipt_id": receipt.ID, "campaign_id": receipt.CampaignID, "user_id": receipt.UserID, "status": receipt.Status, "campaign_quota_units": units}, nil
}
