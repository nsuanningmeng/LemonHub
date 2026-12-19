package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/riskengine"
	"github.com/QuantumNous/new-api/pkg/riskusage"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requestOmniUsage(t *testing.T, id, role, site int, query string, status int) *riskusage.Report {
	t.Helper()
	const path = "/api/content-risk/omni-usage"
	app := gin.New()
	app.GET(path, func(c *gin.Context) {
		c.Set("id", id)
		c.Set("role", role)
		c.Set("operator_site_id", site)
	}, RequireRisk("list"), RequireRisk("policy"), RiskOmniUsage)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path+query, nil))
	require.Equal(t, status, w.Code)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	assert.NotContains(t, w.Body.String(), "synthetic-secret-")
	assert.NotRegexp(t, `[a-f0-9]{64}`, w.Body.String(), "full key hashes stay on the server")
	var response struct {
		Success bool              `json:"success"`
		Data    *riskusage.Report `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	require.Equal(t, response.Success, response.Data != nil)
	return response.Data
}

func TestRiskOmniUsageAPIReportsDistinctKeysAndRotatedUsage(t *testing.T) {
	t.Setenv("CONTENT_RISK_CONFIG_KEYS", "synthetic-secret-omni-api-config-key-001")
	db := riskSettingsDB(t)
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.RiskOmniDaily{}))
	require.NoError(t, db.Create(&model.Site{Id: 9, Name: "Tenant"}).Error)
	const first = "synthetic-secret-first-1234"
	const second = "synthetic-secret-second-1234"
	const retired = "synthetic-secret-retired-5678"
	const idle = "synthetic-secret-idle-9012"
	cfg := riskcfg.Default()
	cfg.Nodes[0].Name, cfg.Nodes[0].Enabled = "Primary", true
	cfg.Nodes[0].Keys = []string{first, second, retired}
	cfg.Nodes[1].Enabled, cfg.Nodes[1].Keys = true, []string{"synthetic-secret-jev-7777"}
	backup := cfg.Nodes[0]
	backup.ID, backup.Name, backup.Keys = "backup", "Backup", []string{first}
	cfg.Nodes = append(cfg.Nodes, backup)
	cfg.Policies[0].Nodes = append(cfg.Policies[0].Nodes, backup.ID)
	ctx := t.Context()
	require.NoError(t, model.WriteRiskConfig(ctx, 9, 101, "publish", cfg, 0))

	day := time.Date(2025, 6, 2, 0, 0, 0, 0, time.UTC).Unix()
	firstHash, secondHash := riskengine.OmniKeyHash(9, first), riskengine.OmniKeyHash(9, second)
	retiredHash, idleHash := riskengine.OmniKeyHash(9, retired), riskengine.OmniKeyHash(9, idle)
	for _, row := range []model.RiskOmniDaily{
		{SiteID: 9, Day: day, KeyHash: firstHash, Calls: 2, ReportedCalls: 1, ReportedTokens: 11, FailedCalls: 1, FailedTokens: 99},
		{SiteID: 9, Day: day, KeyHash: secondHash, Calls: 2, EstimatedTokens: 23, UncountedCalls: 1},
		{SiteID: 9, Day: day, KeyHash: retiredHash, Calls: 1, ReportedCalls: 1, ReportedTokens: 7},
		{SiteID: 9, Day: day - 86400, KeyHash: idleHash, Calls: 1, EstimatedTokens: 888},
		{SiteID: 0, Day: day, KeyHash: riskengine.OmniKeyHash(0, first), Calls: 1, EstimatedTokens: 999},
	} {
		require.NoError(t, model.AddRiskOmniDaily(ctx, row))
	}
	// Replace the third slot. Its new key has no usage on the selected day.
	cfg, err := model.GetRiskConfig(ctx, 9)
	require.NoError(t, err)
	cfg.Nodes[0].Keys[2] = idle
	require.NoError(t, model.WriteRiskConfig(ctx, 9, 101, "publish", cfg, 0))

	report := requestOmniUsage(t, 101, common.RoleRootUser, 0, "?site_id=9&date=2025-06-02", http.StatusOK)
	require.NotNil(t, report)
	assert.Equal(t, "2025-06-02", report.Date)
	assert.ElementsMatch(t, []riskusage.KeyUsage{
		{KeyID: firstHash[:16], KeyLabel: "****1234", Active: true, Nodes: []string{"Primary #1", "Backup #1"},
			Counts: riskusage.Counts{Calls: 2, Tokens: 11, ReportedCalls: 1, ReportedTokens: 11, FailedCalls: 1, FailedTokens: 99}},
		{KeyID: secondHash[:16], KeyLabel: "****1234", Active: true, Nodes: []string{"Primary #2"},
			Counts: riskusage.Counts{Calls: 2, Tokens: 23, EstimatedTokens: 23, UncountedCalls: 1}},
		{KeyID: idleHash[:16], KeyLabel: "****9012", Active: true, Nodes: []string{"Primary #3"}},
		{KeyID: retiredHash[:16], KeyLabel: "****", Nodes: []string{},
			Counts: riskusage.Counts{Calls: 1, Tokens: 7, ReportedCalls: 1, ReportedTokens: 7}},
	}, report.Keys)
	assert.Equal(t, riskusage.Counts{Calls: 5, Tokens: 41, ReportedTokens: 18, EstimatedTokens: 23,
		ReportedCalls: 2, FailedCalls: 1, FailedTokens: 99, UncountedCalls: 1}, report.Total)

	main := requestOmniUsage(t, 101, common.RoleRootUser, 0, "?date=2025-06-02", http.StatusOK)
	require.NotNil(t, main)
	require.Len(t, main.Keys, 1)
	assert.NotEqual(t, firstHash[:16], main.Keys[0].KeyID)
	assert.Equal(t, riskusage.Counts{Calls: 1, Tokens: 999, EstimatedTokens: 999}, main.Total)
}

func TestRiskOmniUsageAPIRequiresBothGrantsAndValidScope(t *testing.T) {
	db := riskSettingsDB(t)
	require.NoError(t, db.AutoMigrate(&model.CasbinRule{}, &model.RiskOmniDaily{}))
	list := model.CasbinRule{Ptype: "p", V0: authz.UserSubject(101), V1: authz.ResourceContentRisk, V2: "list", V3: authz.EffectAllow}
	policy := model.CasbinRule{Ptype: "p", V0: list.V0, V1: list.V1, V2: "policy", V3: authz.EffectAllow}
	require.NoError(t, db.Create(&list).Error)
	assert.Nil(t, requestOmniUsage(t, 101, common.RoleAdminUser, 0, "", http.StatusForbidden))
	require.NoError(t, db.Create(&policy).Error)
	before := time.Now().UTC().Format(time.DateOnly)
	today := requestOmniUsage(t, 101, common.RoleAdminUser, 0, "", http.StatusOK)
	require.NotNil(t, today)
	assert.Contains(t, []string{before, time.Now().UTC().Format(time.DateOnly)}, today.Date)
	assert.Equal(t, []riskusage.KeyUsage{}, today.Keys)
	assert.Equal(t, riskusage.Counts{}, today.Total)
	require.NoError(t, db.Model(&list).Update("v3", authz.EffectDeny).Error)
	assert.Nil(t, requestOmniUsage(t, 101, common.RoleAdminUser, 0, "", http.StatusForbidden))
	assert.Nil(t, requestOmniUsage(t, 101, common.RoleCommonUser, 9, "", http.StatusForbidden))
	assert.Nil(t, requestOmniUsage(t, 101, common.RoleSubSiteAdmin, 9, "?site_id=9", http.StatusForbidden))
	assert.Nil(t, requestOmniUsage(t, 101, common.RoleSubSiteAdmin, 9, "?site_id=0", http.StatusForbidden))
	assert.Nil(t, requestOmniUsage(t, 101, common.RoleRootUser, 0, "?site_id=9&site_id=0", http.StatusForbidden))
	for _, query := range []string{"?date=", "?date=2025-02-29", "?date=1969-12-31", "?date=9999-12-31", "?date=2025-06-02&date=2025-06-01"} {
		assert.Nil(t, requestOmniUsage(t, 101, common.RoleRootUser, 0, query, http.StatusOK), query)
	}
}
