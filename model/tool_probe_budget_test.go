package model

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// Give each integration run a private namespace on the existing CI test DB.
// Exercise the lock and migration on actual servers, including MySQL's
// default repeatable-read isolation and PostgreSQL's row locks.
func runSettlementDatabaseMatrix(t *testing.T, test func(*testing.T, *gorm.DB)) {
	t.Helper()
	for _, dialect := range []common.DatabaseType{common.DatabaseTypeMySQL, common.DatabaseTypePostgreSQL} {
		t.Run(string(dialect), func(t *testing.T) {
			var driver gorm.Dialector
			if dialect == common.DatabaseTypeMySQL {
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
			} else {
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(dsn)
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "test_" + common.GetUUID()[:8] + "_"}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			previous, previousType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(dialect)
			initCol()
			t.Cleanup(func() {
				DB = previous
				common.SetMainDatabaseType(previousType)
				initCol()
				assert.NoError(t, sqlDB.Close())
			})
			test(t, db)
		})
	}
}

func setupToolStore(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "tools.sqlite")), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(4)
	oldDB, oldLog := DB, LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	initCol()
	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLog
		common.SetDatabaseTypes(oldMainType, oldLogType)
		initCol()
		require.NoError(t, conn.Close())
	})
}

func TestToolProbeRequiresConsentAndLiveChannel(t *testing.T) {
	setupToolStore(t)
	require.NoError(t, migrateDB())
	assert.False(t, DB.Migrator().HasTable("channel_capabilities"))
	require.NoError(t, DB.Create(&[]Channel{
		{Id: 1, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "fixture"},
		{Id: 2, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusManuallyDisabled, Key: "fixture"},
		{Id: 3, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "fixture", Setting: common.GetPointer(`{"tool_call_compatibility_enabled":false}`)},
		{Id: 4, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "fixture", Setting: common.GetPointer(`{"pass_through_body_enabled":true}`)},
		{Id: 5, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "fixture", Setting: common.GetPointer(`{"tool_call_compatibility_enabled":true}`)},
	}).Error)
	settings, err := GetToolProbeSettings()
	require.NoError(t, err)
	assert.False(t, settings.ProbesEnabled)
	assert.Zero(t, settings.DailyTokens)
	assert.Zero(t, settings.ChannelDailyTokens)
	_, err = ReserveToolProbe(t.Context(), 1, "unconfigured", "chat", 500, 8)
	require.ErrorIs(t, err, ErrToolProbeDisabled)
	settings.Enabled, settings.ProbesEnabled, settings.GeminiOnly = true, true, true
	require.NoError(t, SaveToolProbeSettings(settings))
	_, err = ReserveToolProbe(t.Context(), 1, "unfunded", "chat", 500, 8)
	require.ErrorIs(t, err, ErrToolProbeBudget)
	settings.DailyTokens, settings.ChannelDailyTokens = 5000, 500
	require.NoError(t, SaveToolProbeSettings(settings))
	for _, id := range []int{2, 3, 4, 5, 6} {
		_, err = ReserveToolProbe(t.Context(), id, "ineligible", "chat", 500, 8)
		require.ErrorIs(t, err, ErrToolProbeDisabled, "channel %d", id)
	}
	history, err := RecentToolProbes()
	require.NoError(t, err)
	assert.Empty(t, history)
	settings.GeminiOnly = false
	require.NoError(t, SaveToolProbeSettings(settings))
	probe, err := ReserveToolProbe(t.Context(), 5, "enabled", "chat", 500, 8)
	require.NoError(t, err)
	require.NoError(t, FinishToolProbeBudget(probe, "native", 100))
	settings.ProbesEnabled = false
	require.NoError(t, SaveToolProbeSettings(settings))
	_, err = ReserveToolProbe(t.Context(), 1, "disabled", "chat", 500, 8)
	require.ErrorIs(t, err, ErrToolProbeDisabled)
}

func TestToolProbeStopsWhenGlobalPassthroughIsEnabled(t *testing.T) {
	setupToolStore(t)
	settings := model_setting.GetGlobalSettings()
	previous := settings.PassThroughRequestEnabled
	settings.PassThroughRequestEnabled = false
	t.Cleanup(func() { settings.PassThroughRequestEnabled = previous })
	require.NoError(t, DB.AutoMigrate(&Channel{}, &ToolCompatibility{}, &ToolProbeSettings{}, &ToolProbe{}))
	require.NoError(t, DB.Create(&Channel{Id: 5, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "fixture"}).Error)
	require.NoError(t, SaveToolProbeSettings(ToolProbeSettings{Enabled: true, ProbesEnabled: true, DailyTokens: 5000, ChannelDailyTokens: 5000, CooldownHours: 1}))
	owner := ToolCompatibility{CacheKey: "original", ChannelID: 5, ProbeID: "claim"}
	require.NoError(t, DB.Create(&owner).Error)
	probe, err := ReserveToolProbe(t.Context(), 5, owner.CacheKey, "gemini", 2048, 180)
	require.NoError(t, err)
	require.True(t, CanContinueToolProbe(t.Context(), probe, owner))
	settings.PassThroughRequestEnabled = true
	assert.False(t, CanContinueToolProbe(t.Context(), probe, owner))
	require.NoError(t, FinishToolProbeBudget(probe, "unknown", 128))
	_, err = ReserveToolProbe(t.Context(), 5, "detached", "gemini", 2048, 180)
	require.ErrorIs(t, err, ErrToolProbeDisabled)
}

func TestToolProbeLedgerUpgrade(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		setupToolStore(t)
		checkToolProbeLedgerUpgrade(t, DB)
	})
	runSettlementDatabaseMatrix(t, checkToolProbeLedgerUpgrade)
}

func checkToolProbeLedgerUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	type priorSettings struct {
		ID                                 int `gorm:"primaryKey;autoIncrement:false"`
		Enabled, ProbesEnabled, GeminiOnly bool
		GeminiDefaults                     *bool
		DailyTokens, ChannelDailyTokens    int64
		CooldownHours, AnomalyThreshold    int
	}
	type priorProbe struct {
		ID                     int `gorm:"primaryKey"`
		ProfileID              int `gorm:"index"`
		ChannelID              int
		Reason                 string `gorm:"size:24"`
		Result                 string `gorm:"size:32"`
		Tokens, ReservedTokens int
		StartedAt              int64 `gorm:"index"`
		FinishedAt             int64
	}
	type retiredProfile struct {
		ID             int `gorm:"primaryKey"`
		VerifiedTokens int
	}
	settingsTable := db.NamingStrategy.TableName("CapabilitySettings")
	probesTable := db.NamingStrategy.TableName("CapabilityProbe")
	profilesTable := db.NamingStrategy.TableName("ChannelCapability")
	require.NoError(t, db.Table(settingsTable).AutoMigrate(&priorSettings{}))
	require.NoError(t, db.Table(probesTable).AutoMigrate(&priorProbe{}))
	require.NoError(t, db.Table(profilesTable).AutoMigrate(&retiredProfile{}))
	t.Cleanup(func() {
		assert.NoError(t, db.Migrator().DropTable(&Channel{}, &ToolProbeSettings{}, &ToolProbe{}, profilesTable))
	})
	profile := retiredProfile{ID: 11, VerifiedTokens: 8192}
	require.NoError(t, db.Table(profilesTable).Create(&profile).Error)
	saved := priorSettings{
		ID: 1, Enabled: false, ProbesEnabled: true, GeminiOnly: true, GeminiDefaults: common.GetPointer(false),
		DailyTokens: 3000, ChannelDailyTokens: 2500, CooldownHours: 41, AnomalyThreshold: 5,
	}
	require.NoError(t, db.Table(settingsTable).Create(&saved).Error)
	now := GetDBTimestamp()
	legacy := []priorProbe{
		{ChannelID: 5, Reason: "tool", StartedAt: now, FinishedAt: now, Result: "native", Tokens: 400, ReservedTokens: 1000},
		{ChannelID: 5, ProfileID: 11, Reason: "manual", StartedAt: now, FinishedAt: now, Result: "timeout", ReservedTokens: 600},
		{ChannelID: 6, ProfileID: 23, Reason: "initial", StartedAt: now, FinishedAt: now, Result: "ok", Tokens: 300, ReservedTokens: 800},
	}
	require.NoError(t, db.Table(probesTable).Create(&legacy).Error)
	for range 2 {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			require.NoError(t, migrateDB())
		} else {
			// The shared CI databases use private table prefixes.
			require.NoError(t, db.AutoMigrate(&Channel{}, &ToolProbeSettings{}, &ToolProbe{}))
		}
	}
	settings, err := GetToolProbeSettings()
	require.NoError(t, err)
	assert.Equal(t, ToolProbeSettings{ID: 1, Enabled: false, ProbesEnabled: true, GeminiOnly: true, DailyTokens: 3000, ChannelDailyTokens: 2500, CooldownHours: 41}, settings)
	var retained retiredProfile
	require.NoError(t, db.Table(profilesTable).First(&retained, profile.ID).Error)
	assert.Equal(t, profile, retained)
	for _, id := range []int{5, 6} {
		require.NoError(t, db.Create(&Channel{Id: id, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "fixture"}).Error)
	}
	_, err = ReserveToolProbe(t.Context(), 5, "disabled", "chat", 1000, 8)
	require.ErrorIs(t, err, ErrToolProbeDisabled)
	before := settings
	settings.Enabled = true
	require.NoError(t, ReplaceToolProbeSettings(t.Context(), before, settings))
	stale := before
	stale.GeminiOnly = false
	require.ErrorIs(t, ReplaceToolProbeSettings(t.Context(), before, stale), ErrToolProbeChanged)
	var after priorSettings
	require.NoError(t, db.Table(settingsTable).First(&after, 1).Error)
	saved.Enabled = true
	assert.Equal(t, saved, after)
	history, err := RecentToolProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "native", history[0].Result)
	assert.Equal(t, 400, history[0].Tokens)
	total, byChannel, err := ToolProbeUsageToday()
	require.NoError(t, err)
	assert.EqualValues(t, 1300, total)
	assert.Equal(t, map[int]int64{5: 1000, 6: 300}, byChannel)
	_, err = ReserveToolProbe(t.Context(), 5, "channel", "chat", 1501, 8)
	require.ErrorIs(t, err, ErrToolProbeBudget)
	_, err = ReserveToolProbe(t.Context(), 6, "global", "chat", 1701, 8)
	require.ErrorIs(t, err, ErrToolProbeBudget)
	// Two distinct targets on the same channel share one lease. Missing
	// usage keeps the reservation, even after a duplicate completion.
	probe, key := raceToolProbeReservations(t, 5, 5, ErrToolProbeRunning)
	require.NoError(t, FinishToolProbeBudget(probe, "timeout", 0))
	require.ErrorIs(t, FinishToolProbeBudget(probe, "native", 100), ErrToolProbeChanged)
	_, err = ReserveToolProbe(t.Context(), 5, key, "chat", 750, 8)
	require.ErrorIs(t, err, ErrToolProbeCooldown)
	total, byChannel, err = ToolProbeUsageToday()
	require.NoError(t, err)
	assert.EqualValues(t, 2050, total)
	assert.Equal(t, map[int]int64{5: 1750, 6: 300}, byChannel)

	// Both channels have room for 750 tokens, but only 950 remain globally.
	probe, _ = raceToolProbeReservations(t, 5, 6, ErrToolProbeBudget)
	require.NoError(t, FinishToolProbeBudget(probe, "native", 100))
	total, byChannel, err = ToolProbeUsageToday()
	require.NoError(t, err)
	assert.EqualValues(t, 2150, total)
	want := map[int]int64{5: 1750, 6: 300}
	want[probe.ChannelID] += 100
	assert.Equal(t, want, byChannel)
}

func raceToolProbeReservations(t *testing.T, left, right int, rejected error) (ToolProbe, string) {
	t.Helper()
	start := make(chan struct{})
	type outcome struct {
		key   string
		probe ToolProbe
		err   error
	}
	results := make(chan outcome, 2)
	for i, id := range []int{left, right} {
		go func() {
			key := fmt.Sprintf("pair-%d-%d-route-%d", left, right, i)
			<-start
			probe, err := ReserveToolProbe(t.Context(), id, key, "chat", 750, 8)
			results <- outcome{key, probe, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	require.NoError(t, first.err)
	require.ErrorIs(t, second.err, rejected)
	return first.probe, first.key
}

func TestToolProbeBudgetResetsAtUTCMidnightWithoutReleasingActiveLease(t *testing.T) {
	setupToolStore(t)
	require.NoError(t, DB.AutoMigrate(&ToolProbe{}))
	midnight := int64(86400 * 20000)
	require.NoError(t, DB.Create(&[]ToolProbe{
		{ChannelID: 2, Reason: "tool", StartedAt: midnight - 1, ReservedTokens: 6000},
		{ChannelID: 3, Reason: "tool", StartedAt: midnight, ReservedTokens: 2000},
		{ChannelID: 4, Reason: "tool", StartedAt: midnight + 1, ReservedTokens: 3000, Tokens: 3200, FinishedAt: midnight + 5},
	}).Error)
	total, byChannel, err := toolProbeUsageToday(DB, midnight+10)
	require.NoError(t, err)
	assert.Equal(t, int64(5200), total)
	assert.Equal(t, map[int]int64{3: 2000, 4: 3200}, byChannel)
	require.ErrorIs(t, checkToolProbeConcurrency(DB, midnight+10, 2), ErrToolProbeRunning)
	require.NoError(t, checkToolProbeConcurrency(DB, midnight+700, 2))
}

func TestToolProbeCircuitBreaksOnlyForAffectedTarget(t *testing.T) {
	setupToolStore(t)
	require.NoError(t, DB.AutoMigrate(&Channel{}, &ToolProbeSettings{}, &ToolProbe{}))
	require.NoError(t, DB.Create(&Channel{Id: 5, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "fixture"}).Error)
	require.NoError(t, SaveToolProbeSettings(ToolProbeSettings{Enabled: true, ProbesEnabled: true, DailyTokens: 30000, ChannelDailyTokens: 20000, CooldownHours: 1}))
	now := GetDBTimestamp()
	for _, tc := range []struct {
		key     string
		results []string
		blocked bool
	}{
		{"overrun", []string{"output_overrun"}, true},
		{"outage", []string{"timeout", "unknown", "timeout"}, true},
		{"intermittent", []string{"timeout", "native", "timeout"}, false},
	} {
		var latest ToolProbe
		for i, result := range tc.results {
			probe, err := ReserveToolProbe(t.Context(), 5, tc.key, "gemini", 1024, 8)
			require.NoError(t, err)
			require.NoError(t, FinishToolProbeBudget(probe, result, 100))
			start := now - int64(len(tc.results)-i)*7200
			require.NoError(t, DB.Model(&probe).Updates(map[string]any{"started_at": start, "finished_at": start + 1}).Error)
			latest = probe
		}
		probe, err := ReserveToolProbe(t.Context(), 5, tc.key, "gemini", 1024, 8)
		if tc.blocked {
			require.ErrorIs(t, err, ErrToolProbeCooldown)
			require.NoError(t, DB.Model(&ToolProbe{}).Where("channel_id = ? AND upstream_hash = ?", 5, latest.UpstreamHash).UpdateColumn("started_at", gorm.Expr("started_at - ?", 7*86400)).Error)
			probe, err = ReserveToolProbe(t.Context(), 5, tc.key, "gemini", 1024, 8)
		}
		require.NoError(t, err)
		require.NoError(t, FinishToolProbeBudget(probe, "native", 110))
	}
}
