package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminGroupOptionsIncludeRuleSourcesOnlyForUserManagement(t *testing.T) {
	ratios := ratio_setting.GroupRatio2JSONString()
	rules := ratio_setting.GroupGroupRatio2JSONString()
	visibility := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	originalVisibility := visibility.ReadAll()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(rules))
		visibility.Clear()
		visibility.AddAll(originalVisibility)
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"company":{"internal":0.8},"default":{"internal":1}}`))
	visibility.Clear()
	visibility.Set("company", map[string]string{"+:internal": "Extra"})
	visibility.Set("staff", map[string]string{"-:default": ""})
	visibility.Set(" ", map[string]string{})

	for _, tc := range []struct {
		path     string
		expected []string
	}{
		{"/api/group/", []string{"default"}},
		{"/api/group/?scope=users", []string{"default", "company", "staff"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, tc.path, nil)
			GetGroups(ctx)
			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success)
			var names []string
			require.NoError(t, common.Unmarshal(response.Data, &names))
			assert.ElementsMatch(t, tc.expected, names)
		})
	}
}
