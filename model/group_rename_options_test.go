package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenamedGroupOptionsMovesBothAxesAndKeepsAccessAndPricing(t *testing.T) {
	values := map[string]string{
		"GroupRatio":                 `{"vip":0.0001,"svip":0.5,"VIP":1}`,
		"TopupGroupRatio":            `{"vip":1.2,"svip":1.4}`,
		"UserUsableGroups":           `{"vip":"vip","svip":"vip plan"}`,
		"AutoGroups":                 `["svip","vip","VIP","default"]`,
		"ModelRequestRateLimitGroup": `{"vip":[100,50],"VIP":[75,10]}`,
		"GroupGroupRatio":            `{"vip":{"vip":0.1,"svip":0.2},"svip":{"vip":0.3}}`,
		groupSpecialUsableOption:     `{"vip":{"+:vip":"vip","-:svip":""},"default":{"-:vip":""},"other":{"vip":"vip"}}`,
	}
	updates, err := renamedGroupOptions(values, "vip", "黄金")
	require.NoError(t, err)
	require.Len(t, updates, 7)
	assert.JSONEq(t, `{"黄金":0.0001,"svip":0.5,"VIP":1}`, updates["GroupRatio"])
	assert.JSONEq(t, `{"黄金":1.2,"svip":1.4}`, updates["TopupGroupRatio"])
	assert.JSONEq(t, `{"黄金":"vip","svip":"vip plan"}`, updates["UserUsableGroups"])
	assert.JSONEq(t, `["svip","黄金","VIP","default"]`, updates["AutoGroups"])
	assert.JSONEq(t, `{"黄金":[100,50],"VIP":[75,10]}`, updates["ModelRequestRateLimitGroup"])
	assert.JSONEq(t, `{"黄金":{"黄金":0.1,"svip":0.2},"svip":{"黄金":0.3}}`, updates["GroupGroupRatio"])
	assert.JSONEq(t, `{"黄金":{"+:黄金":"vip","-:svip":""},"default":{"-:黄金":""},"other":{"黄金":"vip"}}`, updates[groupSpecialUsableOption])
}

func TestRenamedGroupOptionsPreservesPricingRowOrderAndEscapedDisplayText(t *testing.T) {
	updates, err := renamedGroupOptions(map[string]string{
		"GroupRatio":       `  {"zzz":1, "\u0076ip":1.2300, "aaa":0.75}`,
		"UserUsableGroups": `{"zzz":"vip","vip":"quoted \"vip\"","aaa":"\u0076ip"}`,
		"TopupGroupRatio":  `{"zzz":1,"vip":0.9,"aaa":2}`,
	}, "vip", `a"b\c`)
	require.NoError(t, err)
	assert.Equal(t, `  {"zzz":1, "a\"b\\c":1.2300, "aaa":0.75}`, updates["GroupRatio"])
	assert.Equal(t, `{"zzz":"vip","a\"b\\c":"quoted \"vip\"","aaa":"\u0076ip"}`, updates["UserUsableGroups"])
	assert.Equal(t, `{"zzz":1,"a\"b\\c":0.9,"aaa":2}`, updates["TopupGroupRatio"])
}

func TestRenamedGroupOptionsDoesNotIntroduceMissingOverrides(t *testing.T) {
	updates, err := renamedGroupOptions(map[string]string{
		"GroupRatio":             `{"vip":1}`,
		"AutoGroups":             `["svip","default"]`,
		"UserUsableGroups":       `{"other":"vip"}`,
		"GroupGroupRatio":        `{"svip":{"VIP":0.1}}`,
		groupSpecialUsableOption: `{"default":{"+:svip":"vip"}}`,
	}, "vip", "gold")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"GroupRatio": `{"gold":1}`}, updates)
}

func TestRenamedGroupOptionsRejectsDestinationInAnyExistingRule(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"GroupRatio", `{"vip":1,"gold":2}`},
		{"TopupGroupRatio", `{"gold":1}`},
		{"UserUsableGroups", `{"gold":"legacy"}`},
		{"AutoGroups", `["vip","gold"]`},
		{"ModelRequestRateLimitGroup", `{"gold":[10,5]}`},
		{"GroupGroupRatio", `{"gold":{"vip":1}}`},
		{"GroupGroupRatio", `{"vip":{"gold":1}}`},
		{groupSpecialUsableOption, `{"default":{"-:gold":""}}`},
		{groupSpecialUsableOption, `{"default":{"+:gold":"legacy"}}`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			values := map[string]string{"GroupRatio": `{"vip":1}`}
			values[tc.key] = tc.value
			updates, err := renamedGroupOptions(values, "vip", "gold")
			assert.ErrorIs(t, err, ErrGroupNameConflict)
			assert.Nil(t, updates)
		})
	}
}

func TestRenamedGroupOptionsRequiresValidSnapshotAndExistingSource(t *testing.T) {
	_, err := renamedGroupOptions(map[string]string{"GroupRatio": `{"default":1}`}, "vip", "gold")
	assert.ErrorIs(t, err, ErrGroupNotFound)

	updates, err := renamedGroupOptions(map[string]string{
		"GroupRatio": `{"vip":1}`, "GroupGroupRatio": `{"other":{"vip":"invalid"}}`,
	}, "vip", "gold")
	assert.Error(t, err)
	assert.Nil(t, updates)
}
