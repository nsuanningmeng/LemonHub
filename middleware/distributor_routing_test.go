package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDistributorDistinguishesMissingAndUnavailableModels(t *testing.T) {
	setupDashboardAuthMiddlewareTest(t)
	require.NoError(t, i18n.Init())
	prev := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = prev })
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
	require.NoError(t, model.DB.Create(&[]model.Ability{
		{ChannelId: 1, Group: "other", Model: "private"},
		{ChannelId: 2, Group: "backup", Model: "disabled"},
		{ChannelId: 3, Group: "default", Model: "gpt-4-gizmo-*"},
	}).Error)
	groups := []string{"default", "backup"}
	router := gin.New()
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroupList, groups)
	}, Distribute(), func(c *gin.Context) { t.Error("unexpected relay") })
	request := func(name string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+name+`"}`))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	for _, tc := range []struct {
		model  string
		status int
	}{
		{"missing", 404}, {"private", 404}, {"disabled", 503}, {"gpt-4-gizmo-example", 503},
	} {
		response := request(tc.model)
		assert.Equal(t, tc.status, response.Code, tc.model)
		assert.Contains(t, response.Body.String(), "model_not_found")
		assert.NotContains(t, response.Body.String(), "other")
	}
	require.NoError(t, model.DB.Migrator().DropTable(&model.Ability{}))
	for _, g := range [][]string{groups, {"default"}} {
		groups = g
		response := request("missing")
		assert.Equal(t, http.StatusServiceUnavailable, response.Code)
		assert.NotContains(t, response.Body.String(), "abilities")
		assert.NotContains(t, response.Body.String(), "no such table")
	}
}
