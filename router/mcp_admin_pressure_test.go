package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPPricingRebuildPressureRejectsBeforeMutating(t *testing.T) {
	dest := setupLoginOriginRouter(t)
	configureMCPOAuth(t, "https://main.example")
	require.NoError(t, model.DB.AutoMigrate(&model.AuthFlow{}, &model.MCPCredential{}, &model.Model{}, &model.Vendor{}, &model.Channel{}, &model.Ability{}))
	admin := model.User{Username: "catalog-pressure", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "pressure"}
	require.NoError(t, model.DB.Create(&admin).Error)
	scopes := model.MCPToolScopes{model.MCPDashboardAPIScope}
	credential := &model.MCPCredential{Name: "catalog", OwnerID: admin.Id, OwnerRole: admin.Role, OwnerAuthVersion: 1, Scopes: scopes}
	require.NoError(t, model.CreateMCPOAuthDelegation(t.Context(), credential, scopes))
	access := exchangeMCPTestDelegation(t, credential, admin, "https://main.example").AccessToken
	source := gin.New()
	var actor *gin.Context
	source.POST("/mcp", middleware.MCPAuth(), func(c *gin.Context) { actor = c.Copy(); c.Status(http.StatusNoContent) })
	req := httptest.NewRequest(http.MethodPost, "https://main.example/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	w := httptest.NewRecorder()
	source.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)
	b := mcpAdminBridge{engine: dest}
	b.freeze(mcpAdminCatalog)
	body := []byte(`{"model_name":"created-once","status":1,"sync_official":0}`)
	b.pricingWrite.Lock()
	busy, err := b.Call(actor, "model_catalog_create", nil, nil, body, "")
	b.pricingWrite.Unlock()
	require.NoError(t, err)
	assert.Equal(t, http.StatusTooManyRequests, busy.Status)
	var count int64
	require.NoError(t, model.DB.Model(&model.Model{}).Count(&count).Error)
	require.Zero(t, count)
	created, err := b.Call(actor, "model_catalog_create", nil, nil, body, "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, created.Status)
	cooldown, err := b.Call(actor, "model_catalog_create", nil, nil, []byte(`{"model_name":"too-soon","status":1,"sync_official":0}`), "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusTooManyRequests, cooldown.Status)
	require.NoError(t, model.DB.Model(&model.Model{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}
