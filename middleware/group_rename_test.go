package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRenameGroupRejectsMixedNodePolicy(t *testing.T) {
	setupDashboardAuthMiddlewareTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}))
	user := createMiddlewarePATUser(t, "group-owner", "unused-pat")
	require.NoError(t, model.DB.Model(user).UpdateColumn("group", "gold").Error)
	key := &model.Token{UserId: user.Id, Key: "renamedgroupowner", Group: "default",
		Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, model.DB.Create(key).Error)
	previous := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":0.3}`))
	router := gin.New()
	router.GET("/models", TokenAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	request := func() int {
		req := httptest.NewRequest(http.MethodGet, "/models", nil)
		req.Header.Set("Authorization", "Bearer sk-"+key.Key)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		return resp.Code
	}

	// Unpriced legacy account groups are supported. When the name is
	// registered in shared storage, wait for this node's special rules.
	require.Equal(t, http.StatusNoContent, request())
	opt := model.Option{Key: "GroupRatio", Value: `{"default":1,"gold":0.3}`}
	require.NoError(t, model.DB.Create(&opt).Error)
	require.Equal(t, http.StatusServiceUnavailable, request())
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(opt.Value))
	require.Equal(t, http.StatusNoContent, request())
}
