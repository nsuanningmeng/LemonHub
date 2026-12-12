package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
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
