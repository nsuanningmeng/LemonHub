package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPricingFiltersEveryGroupWithoutMutatingSharedModels(t *testing.T) {
	pricing := []model.Pricing{
		{ModelName: "mixed", EnableGroup: []string{"private", "default", "vip"}},
		{ModelName: "hidden", EnableGroup: []string{"private"}},
		{ModelName: "global", EnableGroup: []string{"all", "private"}},
	}
	public := filterPricingByUsableGroups(pricing, map[string]string{"default": "Default", "vip": "VIP"})
	require.Len(t, public, 2)
	assert.Equal(t, "mixed", public[0].ModelName)
	assert.Equal(t, []string{"default", "vip"}, public[0].EnableGroup)
	assert.Equal(t, "global", public[1].ModelName)
	assert.Equal(t, []string{"all"}, public[1].EnableGroup)

	private := filterPricingByUsableGroups(pricing, map[string]string{"private": "Private"})
	require.Len(t, private, 3)
	assert.Equal(t, []string{"private"}, private[0].EnableGroup)
	assert.Equal(t, []string{"default", "vip"}, public[0].EnableGroup)
	assert.Equal(t, []string{"private", "default", "vip"}, pricing[0].EnableGroup)
	assert.Empty(t, filterPricingByUsableGroups(pricing, nil))
}
