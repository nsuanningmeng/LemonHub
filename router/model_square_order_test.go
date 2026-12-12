package router

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelSquareOrderPreviewRequiresRootAndKeepsUsagePrivate(t *testing.T) {
	engine, member := setupModelPerformanceRouter(t)
	previousExport := common.DataExportEnabled
	common.DataExportEnabled = true
	t.Cleanup(func() { common.DataExportEnabled = previousExport })
	for _, tc := range []struct {
		name string
		role int
	}{
		{"site-admin", common.RoleSubSiteAdmin},
		{"main-admin", common.RoleAdminUser},
		{"root", common.RoleRootUser},
	} {
		user := &model.User{Username: tc.name, Role: tc.role, Status: common.UserStatusEnabled, Group: "public", AffCode: tc.name, AuthVersion: 1}
		user.SetAccessToken(tc.name + "-pat")
		require.NoError(t, model.DB.Create(user).Error)
	}
	require.NoError(t, model.DB.AutoMigrate(&model.QuotaData{}))
	const shared, hidden = "router-performance-model", "private-model"
	require.NoError(t, model.DB.Create(&model.Ability{Model: hidden, Group: "private", ChannelId: 1, Enabled: true}).Error)
	hourAgo := time.Now().Add(-time.Hour).Unix()
	require.NoError(t, model.DB.Create(&[]model.QuotaData{
		{UserID: member.Id, ModelName: shared, Count: 7, TokenUsed: 123, CreatedAt: hourAgo},
		{UserID: member.Id, ModelName: hidden, Count: 9, TokenUsed: 456, CreatedAt: hourAgo},
	}).Error)

	const preview = "/api/option/model_square_order"
	get := func(path, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		return res
	}
	for _, tc := range []struct {
		key, query string
		status     int
	}{
		{"", "", http.StatusUnauthorized},
		{member.GetAccessToken(), "", http.StatusForbidden},
		{"site-admin-pat", "", http.StatusForbidden},
		{"main-admin-pat", "?days=invalid", http.StatusForbidden},
		{"root-pat", "?days=invalid", http.StatusBadRequest},
		{"root-pat", "?days=2", http.StatusBadRequest},
	} {
		res := get(preview+tc.query, tc.key)
		assert.Equal(t, tc.status, res.Code, res.Body.String())
		assert.NotContains(t, res.Body.String(), hidden)
	}
	res := get(preview+"?days=7", "root-pat")
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.Contains(t, res.Header().Get("Cache-Control"), "no-store")
	var response struct {
		Data struct {
			Models []model.ModelUsageTotal `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(res.Body.Bytes(), &response))
	assert.ElementsMatch(t, []model.ModelUsageTotal{
		{ModelName: shared, Requests: 7, Tokens: 123},
		{ModelName: hidden, Requests: 9, Tokens: 456},
	}, response.Data.Models)

	// A warm preview cache must not expose names from private groups or counts.
	res = get("/api/pricing", "")
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	assert.NotContains(t, res.Body.String(), hidden)
	var public struct {
		Order map[string]any `json:"model_order"`
	}
	require.NoError(t, common.Unmarshal(res.Body.Bytes(), &public))
	assert.Equal(t, map[string]any{
		"recommended": []any{},
		"requests":    []any{shared},
		"tokens":      []any{shared},
	}, public.Order)
}
