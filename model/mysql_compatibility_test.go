package model

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func setupMySQLCompatibilityDB(t *testing.T, envKey, schemaPrefix string, models ...any) *gorm.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv(envKey))
	if dsn == "" {
		t.Skipf("set %s to an empty %s* database", envKey, schemaPrefix)
	}
	cfg, err := mysqldriver.ParseDSN(dsn)
	require.NoError(t, err)
	require.Regexp(t, "^"+regexp.QuoteMeta(schemaPrefix)+`[a-z0-9_]+$`, cfg.DBName)
	cfg.ParseTime = true
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), newGormConfig(false))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	var selected string
	require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&selected).Error)
	require.Equal(t, cfg.DBName, selected)
	var count int64
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE()").Scan(&count).Error)
	require.Zero(t, count, "refusing to modify a nonempty schema")
	previousDB, previousType, redisEnabled := DB, common.MainDatabaseType(), common.RedisEnabled
	common.RedisEnabled = false
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeMySQL)
	initCol()
	t.Cleanup(func() {
		DB = previousDB
		common.RedisEnabled = redisEnabled
		common.SetMainDatabaseType(previousType)
		initCol()
	})
	require.NoError(t, db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci").AutoMigrate(models...))
	return db
}
