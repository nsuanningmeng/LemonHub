package controller

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateUserGroupRuleSources(t *testing.T) {
	require.NoError(t, i18n.Init())
	user := setupTokenAutoGroupsControllerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSession{}, &model.Log{}))
	ratios := ratio_setting.GroupRatio2JSONString()
	rules := ratio_setting.GroupGroupRatio2JSONString()
	visibility := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	original := visibility.ReadAll()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(rules))
		visibility.Clear()
		visibility.AddAll(original)
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"premium":2}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"company":{"internal":0.8}}`))
	visibility.Clear()
	visibility.Set("staff", map[string]string{"+:support": "Extra"})
	visibility.Set(" ", map[string]string{})
	visibility.Set(strings.Repeat("分", 65), map[string]string{})

	for _, tc := range []struct {
		name, group  string
		role         int
		mcp, allowed bool
	}{
		{"discount source", "company", common.RoleAdminUser, false, true},
		{"visibility source", "staff", common.RoleAdminUser, false, true},
		{"priced group", "premium", common.RoleAdminUser, false, true},
		{"discount target", "internal", common.RoleAdminUser, false, false},
		{"visibility target", "support", common.RoleAdminUser, false, false},
		{"unknown", "absent", common.RoleAdminUser, false, false},
		{"too long for user column", strings.Repeat("分", 65), common.RoleAdminUser, false, false},
		{"empty", "", common.RoleAdminUser, false, false},
		{"blank source", " ", common.RoleAdminUser, false, false},
		{"equal role", "company", common.RoleCommonUser, false, false},
		{"MCP source", "company", common.RoleAdminUser, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before, after model.User
			require.NoError(t, model.DB.First(&before, user.Id).Error)
			ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/", map[string]any{
				"id": user.Id, "username": user.Username, "group": tc.group,
			}, 1)
			ctx.Set("role", tc.role)
			if tc.mcp {
				common.SetContextKey(ctx, constant.ContextKeyMCPAdminCredentialID, 1)
			}
			UpdateUser(ctx)
			response := decodeAPIResponse(t, recorder)
			assert.Equal(t, tc.allowed, response.Success, response.Message)
			require.NoError(t, model.DB.First(&after, user.Id).Error)
			if tc.allowed {
				assert.Equal(t, tc.group, after.Group)
				assert.Greater(t, after.AuthVersion, before.AuthVersion)
			} else {
				assert.Equal(t, before.Group, after.Group)
				assert.Equal(t, before.AuthVersion, after.AuthVersion)
			}
		})
	}
}
