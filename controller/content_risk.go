package controller

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/riskengine"
	"github.com/QuantumNous/new-api/pkg/riskgate"
	"github.com/QuantumNous/new-api/pkg/risklimit"
	"github.com/QuantumNous/new-api/pkg/riskusage"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
)

func RiskStatus(c *gin.Context) {
	site := riskSiteID(c)
	var permissions []string
	for _, p := range []string{"list", "evidence", "action", "policy", "whitelist", "edit_whitelist", "cleanup"} {
		if riskAllowed(c, p) {
			permissions = append(permissions, p)
		}
	}
	cfg, err := model.GetRiskConfig(c.Request.Context(), site)
	legacyMode := setting.SensitivePromptMode()
	configured := err == nil && cfg.Version > 0 && riskcfg.Validate(cfg) == nil
	var engine any = gin.H{"nodes": []any{}, "workers": 0, "worker_capacity": 0, "queued": 0, "queue_capacity": 0, "queue_bytes": 0, "processed": 0}
	var storage any
	metrics := riskgate.Stats(site)
	// Shared worker pools expose cross-site capacity and endpoint names only to main-site operators.
	if c.GetInt("role") >= common.RoleAdminUser {
		engine = riskengine.Stats(cfg)
		for name, value := range model.RiskPoolStats() {
			metrics[name] = value
		}
		if s, err := model.RiskStorageStats(site); err == nil {
			storage = s
		}
	}
	policies := make([]gin.H, 0, len(cfg.Policies))
	for _, p := range cfg.Policies {
		policies = append(policies, gin.H{"id": p.ID, "name": p.Name})
	}
	common.ApiSuccess(c, gin.H{"policies": policies, "default_policy": cfg.DefaultPolicy, "site_id": site, "permissions": permissions, "enabled": cfg.Enabled || err != nil, "mode": cfg.Mode,
		"version": cfg.Version, "configured": configured, "legacy": legacyMode == "enforce", "legacy_mode": legacyMode, "engine": engine, "engine_visible": c.GetInt("role") >= common.RoleAdminUser,
		"metrics": metrics, "storage": storage})
}
func RiskOmniUsage(c *gin.Context) {
	date := time.Now().UTC()
	if values, present := c.GetQueryArray("date"); present {
		if len(values) != 1 {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		parsed, err := time.Parse(time.DateOnly, values[0])
		if err != nil || parsed.Unix() < 0 || parsed.After(date) {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		date = parsed
	}
	usage, err := riskusage.Daily(c.Request.Context(), riskSiteID(c), date)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, usage)
}

func RiskEvents(c *gin.Context) {
	p := common.GetPageQuery(c)
	if page, err := strconv.Atoi(c.Query("page")); err == nil && page > 0 {
		p.Page = min(page, math.MaxInt/p.GetPageSize())
	}
	items, total, err := model.ListRiskEvents(riskSiteID(c), c.Request.URL.Query(), p.GetStartIdx(), p.GetPageSize())
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": items, "total": total})
}
func RiskEventDetail(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	detail, err := model.RiskEventDetail(riskSiteID(c), id)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	// A list grant covers the decision, not a copy of the policy editor
	// or operator notes embedded in the event and account histories.
	event := detail["event"].(model.RiskEvent)
	if !riskAllowed(c, "policy") {
		rules := riskcfg.Policy{ID: event.Rules.ID, Mode: event.Rules.Mode}
		for _, d := range event.Rules.Directions {
			rules.Directions = append(rules.Directions, riskcfg.Direction{ID: d.ID, Enabled: d.Enabled, Count: d.Count})
		}
		event.Rules = rules
		detail["event"] = event
	}
	canReview := riskAllowed(c, "action")
	if !canReview {
		detail["mail"] = nil
		history := detail["history"].([]model.RiskHistory)
		for i := range history {
			history[i].Note = ""
		}
		account := detail["account"].(model.RiskAccount)
		account.History = nil
		detail["account"] = account
	}
	detail["can_act"] = false
	if canReview && c.GetInt("id") != event.UserID {
		var target model.User
		err := model.DB.WithContext(c.Request.Context()).Select("role").
			Where("id = ? AND site_id = ?", event.UserID, event.SiteID).Take(&target).Error
		detail["can_act"] = err == nil && target.Role < c.GetInt("role")
	}
	common.ApiSuccess(c, detail)
}
func RiskEvidence(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, _ := strconv.Atoi(c.Param("id"))
	site, actor := riskSiteID(c), c.GetInt("id")
	if c.Query("copy") == "1" || c.Query("copy") == "true" {
		raw, err := model.RiskEvidence(site, id, actor, true)
		if err != nil {
			riskSettingsError(c, err)
			return
		}
		common.ApiSuccess(c, string(raw))
		return
	}
	offset, err := strconv.Atoi(c.DefaultQuery("offset", "0"))
	limit, err2 := strconv.Atoi(c.DefaultQuery("limit", "65536"))
	if err != nil || err2 != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	text, next, total, err := model.RiskEvidenceRange(site, id, actor, offset, limit)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"text": text, "next": next, "total": total})
}
func RiskAction(c *gin.Context) {
	var input struct {
		Action string `json:"action"`
		Note   string `json:"note"`
	}
	if !bindRiskSettings(c, &input, 16<<10) {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	site := riskSiteID(c)
	cfg, err := model.GetRiskConfig(c.Request.Context(), site)
	if err == nil {
		err = model.ActOnRiskEvent(site, id, c.GetInt("id"), c.GetInt("role"), input.Action, input.Note, cfg)
	}
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func RiskCleanup(c *gin.Context) {
	site := riskSiteID(c)
	cfg, err := model.GetRiskConfig(c.Request.Context(), site)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Duration(cfg.BackgroundMS)*time.Millisecond)
	defer cancel()
	n, err := model.CleanRiskEvidence(ctx, site, c.GetInt("id"), cfg)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"count": n})
}
func ClearRiskCache(c *gin.Context) {
	var input struct {
		Policy string `json:"policy"`
	}
	if !bindRiskSettings(c, &input, 1024) {
		return
	}
	site := riskSiteID(c)
	cfg, err := model.GetRiskConfig(c.Request.Context(), site)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	if _, ok := cfg.Policy(input.Policy); !ok {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	audit := model.RiskConfigAudit{SiteID: site, ActorID: c.GetInt("id"), Action: "clear_cache", Reason: input.Policy}
	if err := model.DB.WithContext(c.Request.Context()).Create(&audit).Error; err != nil {
		riskSettingsError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"count": riskgate.Clear(site, input.Policy)})
}
func RiskAccount(c *gin.Context) {
	ctx := c.Request.Context()
	site := riskSiteID(c)
	id, _ := strconv.Atoi(c.Param("id"))
	var user model.User
	if id <= 0 || model.DB.WithContext(ctx).Select("id", "group", "role").Where("id = ? AND site_id = ?", id, site).Take(&user).Error != nil {
		common.ApiErrorI18n(c, i18n.MsgUserNotExists)
		return
	}
	cfg, err := model.GetRiskConfig(ctx, site)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	account, err := model.RiskAccountStatus(site, id, cfg)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	limits, source := model.RiskAccountLimits(cfg, id, user.Group)
	usage, err := risklimit.Usage(ctx, site, id, limits)
	if err != nil {
		riskSettingsError(c, err)
		return
	}
	if !riskAllowed(c, "action") {
		account.History = nil
	}
	common.ApiSuccess(c, gin.H{"account": account, "source": source, "limits": limits, "usage": usage})
}

func TestRiskPolicy(c *gin.Context) {
	var input struct {
		Config riskcfg.Config `json:"config"`
		Input  string         `json:"input"`
		Policy string         `json:"policy"`
		Node   string         `json:"node"`
	}
	if !bindRiskSettings(c, &input, 4<<20) {
		return
	}
	cfg := input.Config
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	ctx = riskgate.WithOmniUsage(ctx, riskSiteID(c))
	if err := model.RestoreRiskKeys(ctx, riskSiteID(c), &cfg); err != nil {
		riskSettingsError(c, err)
		return
	}
	if input.Node != "" {
		for _, n := range cfg.Nodes {
			if n.ID == input.Node {
				// Even a draft/disabled node must satisfy the same endpoint
				// and credential checks before a probe may be sent.
				if err := riskcfg.ValidateNode(n); err != nil {
					common.ApiError(c, err)
					return
				}
				if err := riskengine.Probe(ctx, n); err != nil {
					common.ApiError(c, err)
					return
				}
				common.ApiSuccess(c, nil)
				return
			}
		}
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	cfg.Enabled = true
	if err := riskcfg.Validate(cfg); err != nil {
		common.ApiError(c, err)
		return
	}
	policy, ok := cfg.Policy(input.Policy)
	if !ok || input.Input == "" {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	ctx, stop := context.WithTimeout(ctx, time.Duration(cfg.WaitMS)*time.Millisecond)
	defer stop()
	common.ApiSuccess(c, riskengine.Review(ctx, policy, cfg, input.Input, nil))
}
