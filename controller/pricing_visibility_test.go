package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPricingFiltersPrivateGroupsWithoutChangingSharedCache(t *testing.T) {
	previousExport := common.DataExportEnabled
	common.DataExportEnabled = false
	t.Cleanup(func() { common.DataExportEnabled = previousExport })
	db := setupPerfMetricsControllerTest(t)
	require.NoError(t, db.Create(&[]model.Ability{
		{Model: "shared", Group: "Gemini", ChannelId: 1, Enabled: true},
		{Model: "shared", Group: "private", ChannelId: 1, Enabled: true},
		{Model: "internal", Group: "private", ChannelId: 1, Enabled: true},
		{Model: "global", Group: "all", ChannelId: 1, Enabled: true},
		{Model: "global", Group: "private", ChannelId: 1, Enabled: true},
	}).Error)
	var response struct {
		Data   []model.Pricing    `json:"data"`
		Ratios map[string]float64 `json:"group_ratio"`
	}
	requestPerfMetrics(t, "/api/pricing", 0, GetPricing, &response)
	public := pricingByModelName(response.Data)
	assert.NotContains(t, public, "internal")
	assert.NotContains(t, response.Ratios, "private")
	assert.Equal(t, []string{"Gemini"}, public["shared"].EnableGroup)
	assert.Equal(t, []string{"all"}, public["global"].EnableGroup)
	assert.ElementsMatch(t, []string{"Gemini", "private"}, pricingByModelName(model.GetPricing())["shared"].EnableGroup)
}

func TestPricingCatalogOmitsUnavailableFallbackForEachViewer(t *testing.T) {
	db := setupPerfMetricsControllerTest(t)
	withSelfUseModeDisabled(t)
	withTieredBillingConfig(t, map[string]string{"tier": "tiered_expr"}, map[string]string{"tier": `tier("base", p)`})
	ratios, prices := ratio_setting.ModelRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(ratios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"free":0,"configured":37.5}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"fixed":0.01}`))
	for _, name := range []string{"unknown", "free", "configured", "fixed", "tier"} {
		require.NoError(t, db.Create(&model.Ability{Model: name, Group: "default", ChannelId: 1, Enabled: true}).Error)
	}
	user := &model.User{Username: "accept-unpriced", Group: "default", Setting: `{"accept_unset_model_ratio_model":true}`}
	require.NoError(t, db.Create(user).Error)
	catalog := func(path string, id int) map[string]model.Pricing {
		var response struct {
			Data []model.Pricing `json:"data"`
		}
		requestPerfMetrics(t, path, id, GetPricing, &response)
		return pricingByModelName(response.Data)
	}
	const path = "/api/pricing?available_only=true"
	public := catalog(path, 0)
	require.NotContains(t, public, "unknown")
	for _, name := range []string{"free", "configured", "fixed", "tier"} {
		require.Contains(t, public, name)
	}
	require.Equal(t, 37.5, public["configured"].ModelRatio)
	require.Contains(t, catalog(path, user.Id), "unknown")
	require.NotContains(t, catalog(path, 0), "unknown")
	// Management and sync clients still need all unconfigured names.
	require.Contains(t, catalog("/api/pricing", 0), "unknown")
	withSelfUseModeEnabled(t)
	require.Contains(t, catalog(path, 0), "unknown")
}
