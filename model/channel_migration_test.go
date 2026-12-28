package model

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestExistingSQLiteChannelGroupKeepsSchemaAndTriggers(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })

	type legacyChannel struct {
		Channel
		Group string `gorm:"type:varchar(64);default:'default'"`
	}
	require.NoError(t, db.Table("channels").AutoMigrate(&legacyChannel{}))
	require.NoError(t, db.Exec("CREATE INDEX ix_customer_routing ON channels(status, name)").Error)
	require.NoError(t, db.Exec("CREATE TABLE group_history (value TEXT)").Error)
	require.NoError(t, db.Exec("CREATE TRIGGER remember_group AFTER UPDATE OF `group` ON channels BEGIN INSERT INTO group_history VALUES (NEW.`group`); END").Error)
	channel := Channel{Key: "legacy", Name: "old-route", Group: strings.Repeat("档,", 2050) + "末"}
	require.NoError(t, db.Create(&channel).Error)
	var original string
	require.NoError(t, db.Raw("SELECT sql FROM sqlite_master WHERE type='table' AND name='channels'").Row().Scan(&original))
	for range 2 {
		require.NoError(t, migrateChannelTable(db))
	}
	var upgraded string
	require.NoError(t, db.Raw("SELECT sql FROM sqlite_master WHERE type='table' AND name='channels'").Row().Scan(&upgraded))
	assert.Equal(t, original, upgraded)
	assert.True(t, db.Migrator().HasIndex(&Channel{}, "ix_customer_routing"))
	var preserved Channel
	require.NoError(t, db.First(&preserved, channel.Id).Error)
	assert.Equal(t, channel.Key, preserved.Key)
	assert.Equal(t, channel.Group, preserved.Group)
	groups := strings.Repeat("group-a,", 12) + "other"
	require.NoError(t, db.Model(&preserved).Update("group", groups).Error)
	var saved string
	require.NoError(t, db.Raw("SELECT value FROM group_history").Row().Scan(&saved))
	assert.Equal(t, groups, saved)
}
