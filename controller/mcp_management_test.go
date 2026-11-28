package controller

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMCPPublicSettingsHideCredentialsAndRejectActiveContent(t *testing.T) {
	db, _ := setupSafetyDB(t)
	common.OptionMap = map[string]string{"SystemName": "cached old name", "SMTPPassword": "do-not-expose"}
	require.NoError(t, db.Create(&model.Option{Key: "SystemName", Value: "LemonHub"}).Error)
	c := &gin.Context{Request: httptest.NewRequest("POST", "/mcp", nil)}
	result, err := mcpReadSiteSetting(c, map[string]any{"key": "SystemName"})
	require.NoError(t, err)
	setting := result.(model.MCPPublicSetting)
	assert.Equal(t, "LemonHub", setting.Value)
	assert.NotEmpty(t, setting.Revision)
	result, err = mcpReadSiteSetting(nil, map[string]any{"key": "SMTPPassword"})
	assert.Nil(t, result)
	require.Error(t, err)
	for _, args := range []map[string]any{
		{"key": "SMTPPassword", "value": "unexpected"},
		{"key": "SystemName", "value": "mailer\nsecond line"},
		{"key": "About", "value": "<iframe src='/'>"},
		{"key": "HomePageContent", "value": " \tHt\ntPs://example.test "},
	} {
		_, err = mcpUpdateSiteSetting(nil, args)
		assert.Error(t, err)
	}
	assert.Equal(t, "do-not-expose", common.OptionMap["SMTPPassword"])
}

func TestMCPUsageRejectsUnboundedOrReversedIntervals(t *testing.T) {
	c := &gin.Context{}
	c.Set("role", common.RoleAdminUser)
	_, err := mcpUsageFilter(c, map[string]any{"start": 20, "end": 19})
	require.Error(t, err)
	_, err = mcpUsageFilter(c, map[string]any{"start": 10, "end": 10 + 31*86400 + 1})
	require.Error(t, err)
	filter, err := mcpUsageFilter(c, map[string]any{"start": 10, "end": 10 + 31*86400})
	require.NoError(t, err)
	assert.Equal(t, model.SiteScopeAll, filter.SiteScope)
}

func TestMCPChannelRefreshCooldownPrecedesWriteAndAllowsPriorityPreview(t *testing.T) {
	db := setupManageUserTestDB(t)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	oldEnabled, oldPending, oldReady := common.MemoryCacheEnabled, mcpChannelCachePending, mcpChannelCacheReadyAt
	common.MemoryCacheEnabled, mcpChannelCachePending, mcpChannelCacheReadyAt = true, false, time.Time{}
	t.Cleanup(func() {
		common.MemoryCacheEnabled, mcpChannelCachePending, mcpChannelCacheReadyAt = oldEnabled, oldPending, oldReady
	})
	channels := []model.Channel{{Name: "first"}, {Name: "second"}}
	require.NoError(t, db.Create(&channels).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	routes, err := model.GetMCPChannelRoutes(c.Request.Context(), channels[0].Id)
	require.NoError(t, err)
	update := mcpChannelMutation(mcpUpdateChannel, false)
	c.Set("id", 1)
	_, err = update(c, map[string]any{"id": channels[0].Id, "base_revision": routes.Revision, "name": "published"})
	require.NoError(t, err)
	require.False(t, mcpChannelCacheReadyAt.IsZero())
	// Pin the clock boundary so the assertions do not depend on machine load.
	mcpChannelCacheReadyAt = time.Now().Add(time.Hour)
	c.Set("id", 2)
	routes, err = model.GetMCPChannelRoutes(c.Request.Context(), channels[1].Id)
	require.NoError(t, err)
	change := map[string]any{"id": channels[1].Id, "base_revision": routes.Revision, "name": "pending"}
	_, err = update(c, change)
	require.ErrorContains(t, err, "cooling down")
	var second model.Channel
	require.NoError(t, db.Select("id", "name").Take(&second, channels[1].Id).Error)
	assert.Equal(t, "second", second.Name)
	order, err := model.GetMCPChannelPriorityOrder(c.Request.Context())
	require.NoError(t, err)
	_, err = mcpChannelMutation(mcpReorderChannelPriority, true)(c, map[string]any{
		"id": channels[1].Id, "target_id": channels[0].Id, "position": "before", "revision": order.Revision, "preview": true,
	})
	require.NoError(t, err)
	// A previous failed publication uses the next eligible interval. It must
	// not also commit another channel change and cause a second full refresh.
	mcpChannelCachePending, mcpChannelCacheReadyAt = true, time.Time{}
	_, err = update(c, change)
	require.ErrorContains(t, err, "recovered")
	assert.False(t, mcpChannelCachePending)
	require.NoError(t, db.Select("id", "name").Take(&second, channels[1].Id).Error)
	assert.Equal(t, "second", second.Name)
	mcpChannelCacheReadyAt = time.Time{}
	_, err = update(c, change)
	require.NoError(t, err)
	require.NoError(t, db.Select("id", "name").Take(&second, channels[1].Id).Error)
	assert.Equal(t, "pending", second.Name)
}

func TestMCPRoutingAcceptsNamespacedModelIDsOnly(t *testing.T) {
	names, err := mcpRouteNames(map[string]any{"models": "grok, @cf/team/model:beta"}, "models", 256, 255)
	require.NoError(t, err)
	require.NotNil(t, names)
	assert.Equal(t, "grok,@cf/team/model:beta", *names)
	for _, name := range []string{"", ".", "org//model", "m?n=1", "model#fragment", "model%20alias"} {
		_, err = mcpRouteNames(map[string]any{"models": name}, "models", 256, 255)
		assert.Error(t, err)
	}
}

func TestMCPUsageSummaryAndRankingShareScanBudget(t *testing.T) {
	db := setupManageUserTestDB(t)
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	var calls atomic.Int32
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:hold_mcp_report", func(tx *gorm.DB) {
		if calls.Add(1) <= 2 {
			started <- struct{}{}
			<-release
		}
	}))
	var workers sync.WaitGroup
	t.Cleanup(func() {
		unblock()
		workers.Wait()
		require.NoError(t, db.Callback().Row().Remove("test:hold_mcp_report"))
	})
	run := func(ranking bool) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/mcp", nil)
		c.Set("role", common.RoleAdminUser)
		_, err := mcpUsageReport(c, map[string]any{"start": 1, "end": 2}, ranking)
		return err
	}
	results := make(chan error, 2)
	workers.Go(func() { results <- run(false) })
	workers.Go(func() { results <- run(true) })
	for range 2 {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("both report queries did not reach the log database")
		}
	}
	require.ErrorContains(t, run(true), "busy")
	assert.EqualValues(t, 2, calls.Load())
	unblock()
	require.NoError(t, <-results)
	require.NoError(t, <-results)
	require.NoError(t, run(false))
}
