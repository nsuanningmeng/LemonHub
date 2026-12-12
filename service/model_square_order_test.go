package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestModelSquareOrderScopesUsageAndPins(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	const key = operation_setting.ModelSquareOrderKey
	prevDB, prevExport, prevOptions, prevCache := model.DB, common.DataExportEnabled, common.OptionMap, modelUsageCache
	t.Cleanup(func() {
		model.DB, common.DataExportEnabled, common.OptionMap, modelUsageCache = prevDB, prevExport, prevOptions, prevCache
		require.NoError(t, sqlDB.Close())
	})
	model.DB, common.DataExportEnabled, common.OptionMap, modelUsageCache = db, true, map[string]string{}, map[modelUsageKey]modelUsageCacheItem{}
	require.NoError(t, db.AutoMigrate(&model.Site{}, &model.User{}, &model.QuotaData{}, &model.Option{}))
	require.NoError(t, db.Create(&[]model.User{{Id: 1, Username: "main", AffCode: "main"}, {Id: 2, Username: "other", AffCode: "other", SiteId: 9}}).Error)
	hourAgo := time.Now().Add(-time.Hour).Unix()
	require.NoError(t, db.Create(&model.Site{Id: 9, CreatedTime: hourAgo - 1}).Error)
	require.NoError(t, db.Create(&[]model.QuotaData{
		{UserID: 1, ModelName: "beta", CreatedAt: hourAgo, Count: 2, TokenUsed: 50},
		{UserID: 1, ModelName: "beta", CreatedAt: hourAgo - 3600, Count: 4, TokenUsed: 150},
		{UserID: 1, ModelName: "gamma", CreatedAt: hourAgo, Count: 3, TokenUsed: 500},
		{UserID: 1, ModelName: "alpha", CreatedAt: hourAgo, Count: 3},
		{UserID: 1, ModelName: "private", CreatedAt: hourAgo, Count: 30, TokenUsed: 900},
		{UserID: 1, ModelName: "old", CreatedAt: hourAgo - 10*86400, Count: 80, TokenUsed: 900},
		{UserID: 2, ModelName: "before-site", CreatedAt: hourAgo - 3600, Count: 80, TokenUsed: 9000},
		{UserID: 2, ModelName: "alpha", CreatedAt: hourAgo, Count: 50, TokenUsed: 2000},
	}).Error)
	pricing := []model.Pricing{{ModelName: "alpha"}, {ModelName: "beta"}, {ModelName: "gamma"}, {ModelName: "old"}}
	assert.Empty(t, BuildModelSquareOrder(0, pricing).Recommended)
	saved := `{"sort_mode":"mixed","sort_metric":"requests","sort_days":7,"sort_models":["private","gamma"]}`
	require.NoError(t, model.UpdateOption(key, saved))
	for _, invalid := range []string{`{}`, `{"sort_mode":"usage","sort_metric":"tokens","sort_days":365,"sort_models":[]}`, `{"sort_mode":"mixed","sort_metric":"tokens","sort_days":7,"sort_models":["beta","beta"]}`} {
		require.Error(t, model.UpdateOption(key, invalid))
	}
	var option model.Option
	require.NoError(t, db.First(&option).Error)
	assert.Equal(t, saved, option.Value)
	result, err := common.Marshal(BuildModelSquareOrder(0, pricing))
	require.NoError(t, err)
	assert.JSONEq(t, `{"recommended":["gamma","beta","alpha"],"requests":["beta","alpha","gamma"],"tokens":["gamma","beta"]}`, string(result))
	assert.Equal(t, []string{"alpha"}, BuildModelSquareOrder(9, append(pricing, model.Pricing{ModelName: "before-site"})).Tokens)
	require.NoError(t, model.UpdateOption(key, `{"sort_mode":"usage","sort_metric":"tokens","sort_days":30,"sort_models":[]}`))
	assert.Equal(t, []string{"old", "gamma", "beta"}, BuildModelSquareOrder(0, pricing).Recommended)
	common.DataExportEnabled = false
	assert.Empty(t, BuildModelSquareOrder(0, pricing).Recommended)
}
