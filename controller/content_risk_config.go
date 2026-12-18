package controller

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// Keep configuration input out of the request-body audit path. Never echo
// parser errors or database errors, which may contain submitted credentials.
func bindRiskSettings(c *gin.Context, dest any, limit int64) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err != nil || common.Unmarshal(raw, dest) != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return false
	}
	return true
}

func riskSettingsError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrRiskInvalid), errors.Is(err, model.ErrRiskConflict), errors.Is(err, model.ErrRiskKeyChanged), errors.Is(err, model.ErrRiskConfigKey):
		common.ApiError(c, err)
	default:
		common.ApiErrorI18n(c, i18n.MsgOperationFailed)
	}
}

func GetContentRiskConfig(c *gin.Context) {
	if !riskAllowed(c, "policy") {
		common.ApiErrorI18n(c, i18n.MsgAuthInsufficientPrivilege)
		return
	}
	c.Header("Cache-Control", "no-store")
	view, err := model.LoadRiskConfigView(c.Request.Context(), riskSiteID(c))
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func SaveContentRiskConfig(c *gin.Context) {
	if !riskAllowed(c, "policy") {
		common.ApiErrorI18n(c, i18n.MsgAuthInsufficientPrivilege)
		return
	}
	var req struct {
		Action  string         `json:"action"`
		Config  riskcfg.Config `json:"config"`
		Version int64          `json:"version"`
	}
	if !bindRiskSettings(c, &req, 2<<20) {
		return
	}
	if err := model.WriteRiskConfig(c.Request.Context(), riskSiteID(c), c.GetInt("id"), req.Action, req.Config, req.Version); err != nil {
		riskSettingsError(c, err)
		return
	}
	GetContentRiskConfig(c)
}

func SearchRiskAccounts(c *gin.Context) {
	if !riskAllowed(c, "whitelist") && !riskAllowed(c, "policy") {
		common.ApiErrorI18n(c, i18n.MsgAuthInsufficientPrivilege)
		return
	}
	c.Header("Cache-Control", "no-store")
	targets, err := model.SearchRiskAccounts(c.Request.Context(), riskSiteID(c), c.GetInt("role"), c.Query("search"))
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, targets)
}

func ListRiskWhitelist(c *gin.Context) {
	if !riskAllowed(c, "whitelist") {
		common.ApiErrorI18n(c, i18n.MsgAuthInsufficientPrivilege)
		return
	}
	c.Header("Cache-Control", "no-store")
	siteID := riskSiteID(c)
	userID, err := strconv.Atoi(c.DefaultQuery("user_id", "0"))
	if err != nil || userID < 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	p := common.GetPageQuery(c)
	grants, total, err := model.ListRiskWhitelist(c.Request.Context(), siteID, userID, c.Query("username"), c.Query("status"), p.GetStartIdx(), p.GetPageSize())
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"site_id": siteID, "items": grants, "total": total})
}

func SaveRiskWhitelist(c *gin.Context) {
	if !riskAllowed(c, "edit_whitelist") {
		common.ApiErrorI18n(c, i18n.MsgAuthInsufficientPrivilege)
		return
	}
	var change model.RiskWhitelistChange
	if !bindRiskSettings(c, &change, 16<<10) {
		return
	}
	if err := model.ChangeRiskWhitelist(c.Request.Context(), riskSiteID(c), c.GetInt("id"), c.GetInt("role"), change); err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func ListRiskConfigAudit(c *gin.Context) {
	userID, err := strconv.Atoi(c.DefaultQuery("user_id", "0"))
	if err != nil || userID < 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if userID > 0 && !riskAllowed(c, "whitelist") || userID == 0 && !riskAllowed(c, "policy") {
		common.ApiErrorI18n(c, i18n.MsgAuthInsufficientPrivilege)
		return
	}
	c.Header("Cache-Control", "no-store")
	entries, err := model.ListRiskConfigAudit(c.Request.Context(), riskSiteID(c), userID)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, entries)
}

func SetRiskChannels(c *gin.Context) {
	// Channel settings apply across all sites and are restricted to the
	// same principals as sensitive channel edits in the channel router.
	if riskSiteID(c) < 0 || !riskAdminAllowed(c, authz.ChannelWrite) || !riskAdminAllowed(c, authz.ChannelSensitiveWrite) {
		common.ApiErrorI18n(c, i18n.MsgAuthInsufficientPrivilege)
		return
	}
	var change model.RiskChannelChange
	if !bindRiskSettings(c, &change, 64<<10) {
		return
	}
	count, err := model.SetRiskChannels(c.Request.Context(), c.GetInt("id"), change)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"count": count})
}
