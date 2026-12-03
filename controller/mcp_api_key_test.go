package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPAPIKeySettingsPreserveRestrictionsAndRejectInvalidValues(t *testing.T) {
	tkn := model.Token{Name: "existing", Group: "auto", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 138, ModelLimitsEnabled: true, ModelLimits: "model-a"}
	columns, err := mcpAPIKeyEdits(map[string]any{"name": "renamed"})(&tkn, "default")
	require.NoError(t, err)
	assert.Equal(t, []string{"name"}, columns)
	assert.Equal(t, 138, tkn.RemainQuota)
	assert.Equal(t, "model-a", tkn.ModelLimits)
	for _, test := range []struct {
		label    string
		settings map[string]any
	}{
		{"name only spaces", map[string]any{"name": "  "}}, {"foreign group", map[string]any{"group": "unassigned-only"}},
		{"ip list", map[string]any{"allow_ips": "10.1.2.3\ninvalid"}}, {"ambiguous quota", map[string]any{"unlimited_quota": true, "remain_quota": 4}},
		{"expired", map[string]any{"expired_time": 1, "enabled": true}}, {"empty models", map[string]any{"model_limits": "model-a,"}}, {"no patch", map[string]any{"id": 1}},
	} {
		t.Run(test.label, func(t *testing.T) {
			copy := tkn
			_, err := mcpAPIKeyEdits(test.settings)(&copy, "default")
			require.Error(t, err)
		})
	}
	_, err = mcpAPIKeyEdits(map[string]any{"remain_quota": 0, "allow_ips": "192.0.2.0/24\n2001:db8::1", "model_limits": ""})(&tkn, "default")
	require.NoError(t, err)
	assert.False(t, tkn.UnlimitedQuota)
	assert.Zero(t, tkn.RemainQuota)
	assert.False(t, tkn.ModelLimitsEnabled)
	assert.Equal(t, []string{"192.0.2.0/24", "2001:db8::1"}, tkn.GetIpLimits())
}

func TestDashboardKeyEditsPreserveCommittedUsageAndRejectStaleQuota(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	tok := seedToken(t, db, 1, "dashboard", "test-native-token")
	initial := 100
	require.NoError(t, db.Model(tok).Updates(map[string]any{"remain_quota": 60, "unlimited_quota": false, "group": "auto"}).Error)
	args := map[string]any{"id": tok.Id, "name": "new name", "group": "auto", "expired_time": -1, "remain_quota": initial, "unlimited_quota": false, "expected_remain_quota": initial}
	c, w := newAuthenticatedContext(t, "PUT", "/api/token/", args, 1)
	UpdateToken(c)
	res := decodeAPIResponse(t, w)
	require.True(t, res.Success, res.Message)
	require.NoError(t, db.First(tok, tok.Id).Error)
	assert.Equal(t, 60, tok.RemainQuota)
	assert.Equal(t, "new name", tok.Name)
	args["remain_quota"] = 88
	args["name"] = "stale"
	c, w = newAuthenticatedContext(t, "PUT", "/api/token/", args, 1)
	UpdateToken(c)
	res = decodeAPIResponse(t, w)
	assert.False(t, res.Success)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, i18n.MsgTokenQuotaConflict, res.Code)
	require.NoError(t, db.First(tok, tok.Id).Error)
	assert.Equal(t, 60, tok.RemainQuota)
	assert.Equal(t, "new name", tok.Name)
	args["expected_remain_quota"] = 60
	c, w = newAuthenticatedContext(t, "PUT", "/api/token/", args, 1)
	UpdateToken(c)
	res = decodeAPIResponse(t, w)
	require.True(t, res.Success, res.Message)
	require.NoError(t, db.First(tok, tok.Id).Error)
	assert.Equal(t, 88, tok.RemainQuota)

	// A key with unlimited quota may spend below zero while its settings
	// form is open. Switching to finite quota must check that old balance.
	require.NoError(t, db.Model(tok).Updates(map[string]any{"remain_quota": -25, "unlimited_quota": true}).Error)
	args["expected_remain_quota"], args["remain_quota"] = 0, 0
	c, w = newAuthenticatedContext(t, "PUT", "/api/token/", args, 1)
	UpdateToken(c)
	res = decodeAPIResponse(t, w)
	require.False(t, res.Success)
	assert.Equal(t, i18n.MsgTokenQuotaConflict, res.Code)
	require.NoError(t, db.First(tok, tok.Id).Error)
	assert.True(t, tok.UnlimitedQuota)
	assert.Equal(t, -25, tok.RemainQuota)
	args["expected_remain_quota"] = -25
	c, w = newAuthenticatedContext(t, "PUT", "/api/token/", args, 1)
	UpdateToken(c)
	res = decodeAPIResponse(t, w)
	require.True(t, res.Success, res.Message)
	require.NoError(t, db.First(tok, tok.Id).Error)
	assert.False(t, tok.UnlimitedQuota)
	assert.Zero(t, tok.RemainQuota)
}
