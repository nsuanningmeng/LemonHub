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
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10))
	if err != nil || common.UnmarshalUniqueObject(body, &input) != nil {
		common.ApiErrorMsg(c, "Invalid survey campaign")
		return
	}
	if !validateMCPManager(c) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	campaign, err := model.CreateMCPSurveyCampaign(ctx, c.GetInt("id"), c.GetInt64("auth_version"), input.CampaignKey, input.Title, input.QuotaUnits)
	if err != nil {
		surveyAdminError(c, err)
		return
	}
	recordManageAudit(c, "mcp.survey.campaign", map[string]any{"campaign_id": campaign.ID, "quota_units": campaign.QuotaUnits})
	common.ApiSuccess(c, campaign)
}

func ImportMCPSurveyEvidence(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "Invalid survey campaign ID")
		return
	}
	var input struct {
		Entries []model.SurveyEvidenceInput `json:"entries"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	if err != nil || common.UnmarshalUniqueObject(body, &input) != nil {
		common.ApiErrorMsg(c, "Invalid survey evidence batch")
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
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "account authorization has changed"})
	case errors.Is(err, model.ErrSurveyConflict), errors.Is(err, model.ErrSurveyInvalid):
		common.ApiError(c, err)
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, model.ErrRewardUserUnavailable):
		common.ApiErrorMsg(c, "Survey campaign or eligible account unavailable")
	default:
		common.ApiErrorMsg(c, "Survey operation could not be completed")
	}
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
