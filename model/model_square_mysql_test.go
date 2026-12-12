package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMySQLModelSquareExactNames(t *testing.T) {
	db := setupMySQLCompatibilityDB(t, "MYSQL_MODEL_SQUARE_TEST_DSN", "lemonhub_model_square_test_", &User{}, &QuotaData{}, &Ability{})
	require.NoError(t, db.Create(&User{Id: 1, Username: "main"}).Error)
	t.Run("legacy GBK columns", func(t *testing.T) {
		require.NoError(t, db.Exec("ALTER TABLE abilities CONVERT TO CHARACTER SET gbk COLLATE gbk_chinese_ci").Error)
		require.NoError(t, db.Exec("ALTER TABLE quota_data CONVERT TO CHARACTER SET gbk COLLATE gbk_chinese_ci").Error)
		require.NoError(t, db.Create(&Ability{ChannelId: 9, Enabled: true, Group: "中文", Model: "模型"}).Error)
		assert.True(t, isChannelEnabledForGroupModelDB("中文", "模型", 9))
		delta := &QuotaData{UserID: 1, Username: "用户", UseGroup: "中文", NodeName: "节点", ModelName: "模型", CreatedAt: 200, Count: 1, TokenUsed: 5}
		for range 2 {
			require.NoError(t, applyQuotaDataSnapshot(db, map[string]*QuotaData{"single": delta}))
		}
		var count int64
		require.NoError(t, db.Model(&QuotaData{}).Where("created_at = ?", 200).Count(&count).Error)
		require.Equal(t, int64(1), count)
		rows, err := GetModelUsageTotals(0, 190, 210)
		require.NoError(t, err)
		assert.Equal(t, []ModelUsageTotal{{"模型", 2, 10}}, rows)
	})
	require.NoError(t, db.Exec("ALTER TABLE abilities CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci").Error)
	require.NoError(t, db.Exec("ALTER TABLE quota_data CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci").Error)
	// The writer must keep the same dimension boundaries as the reader,
	// including when updating an existing row in the same hour.
	for _, delta := range []QuotaData{
		{UserID: 1, ModelName: "model", CreatedAt: 100, Count: 1, TokenUsed: 2},
		{UserID: 1, ModelName: "Model", CreatedAt: 100, Count: 1, TokenUsed: 1},
		{UserID: 1, ModelName: "módel", CreatedAt: 100, Count: 3, TokenUsed: 4},
		{UserID: 1, ModelName: "Model", CreatedAt: 100, Count: 1, TokenUsed: 2},
	} {
		require.NoError(t, applyQuotaDataSnapshot(db, map[string]*QuotaData{"single": &delta}))
	}
	var stored int64
	require.NoError(t, db.Model(&QuotaData{}).Where("created_at = ?", 100).Count(&stored).Error)
	require.Equal(t, int64(3), stored)
	rows, err := GetModelUsageTotals(0, 90, 110)
	require.NoError(t, err)
	assert.ElementsMatch(t, []ModelUsageTotal{{"model", 1, 2}, {"Model", 2, 3}, {"módel", 3, 4}}, rows)
	require.NoError(t, db.Create(&Ability{ChannelId: 3, Enabled: true, Group: "Private", Model: "Model"}).Error)
	for _, tc := range []struct {
		group, name string
		want        bool
	}{
		{"private", "Model", false}, {"Private", "model", false}, {"Private", "Módel", false}, {"Private", "Model", true},
	} {
		configured, err := IsModelConfiguredForGroups([]string{"default", tc.group}, tc.name)
		require.NoError(t, err)
		assert.Equal(t, tc.want, configured, "group %q, model %q", tc.group, tc.name)
		assert.Equal(t, tc.want, isChannelEnabledForGroupModelDB(tc.group, tc.name, 3))
		q, err := getChannelQuery(tc.group, tc.name, 0)
		require.NoError(t, err)
		var selected []Ability
		require.NoError(t, q.Find(&selected).Error)
		assert.Equal(t, tc.want, len(selected) == 1)
		_, err = getPriority(tc.group, tc.name, 1)
		assert.Equal(t, tc.want, err == nil)
	}
}
