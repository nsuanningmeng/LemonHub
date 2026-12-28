package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestGroupRenameStaleAccountAndTokenRequests(t *testing.T) {
	require.NoError(t, i18n.Init())
	user := setupTokenAutoGroupsControllerTest(t)
	previous := ratio_setting.GroupRatio2JSONString()
	previousRules := ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previous))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(previousRules))
	})
	// A completed rename also removes vip from the default discount rules.
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"gold":0.3}`))
	require.NoError(t, model.DB.Model(user).UpdateColumn("group", "gold").Error)

	// Dashboard authentication may already have run when the rename commits.
	ctx, _ := newAuthenticatedContext(t, http.MethodPost, "/api/token/", nil, user.Id)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "vip")
	actual, err := getTokenRequestUserGroup(ctx)
	require.NoError(t, err)
	require.Equal(t, "gold", actual)

	// An administrator submitting an old edit form must not undo the change.
	ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/user/", map[string]any{
		"id": user.Id, "username": user.Username, "group": "vip",
	}, user.Id+1)
	ctx.Set("role", common.RoleRootUser)
	UpdateUser(ctx)
	require.False(t, decodeAPIResponse(t, recorder).Success)
	var stored model.User
	require.NoError(t, model.DB.First(&stored, user.Id).Error)
	require.Equal(t, "gold", stored.Group)
	require.Equal(t, user.AuthVersion, stored.AuthVersion)
}
