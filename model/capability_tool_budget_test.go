package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestToolAndContextProbesShareAdmissionAndSpend(t *testing.T) {
	setupCapabilityStore(t)
	checkSharedProbeLedger(t)
}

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
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "cap_" + common.GetUUID()[:8] + "_"}})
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

func TestCapabilitySharedLedgerUpgrade(t *testing.T) {
	runSettlementDatabaseMatrix(t, func(t *testing.T, db *gorm.DB) {
		type priorProfile struct {
			ID             int    `gorm:"primaryKey"`
			Identity       string `gorm:"column:identity_hash;size:64;uniqueIndex"`
			Strategy       string `gorm:"size:16"`
			VerifiedTokens int
			GeminiDefault  bool
			ProbeTarget    int
		}
		table := db.NamingStrategy.TableName("ChannelCapability")
		require.NoError(t, db.Table(table).AutoMigrate(&priorProfile{}))
		t.Cleanup(func() {
			assert.NoError(t, db.Migrator().DropTable(&Channel{}, &CapabilityProbe{}, &ChannelCapability{}, &CapabilitySettings{}, &ToolCompatibility{}))
		})
		rows := []priorProfile{
			{Identity: "manual", Strategy: "monitor", VerifiedTokens: 8192, ProbeTarget: 8192},
			{Identity: "automatic", Strategy: "monitor", GeminiDefault: true, ProbeTarget: 8192},
		}
		require.NoError(t, db.Table(table).Create(&rows).Error)
		for range 2 {
			require.NoError(t, db.AutoMigrate(&ChannelCapability{}, &CapabilitySettings{}, &CapabilityProbe{}, &ToolCompatibility{}))
		}
		manual, err := GetCapability(rows[0].ID)
		require.NoError(t, err)
		assert.Equal(t, "monitor", manual.Strategy)
		assert.Equal(t, 8192, manual.VerifiedTokens)
		assert.Zero(t, manual.Quality)
		automatic, err := GetCapability(rows[1].ID)
		require.NoError(t, err)
		assert.Equal(t, "auto", automatic.Strategy)
		assert.Greater(t, automatic.ProbeTarget, 8192)
		checkSharedProbeLedger(t)
	})
}

func checkSharedProbeLedger(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&Channel{}))
	for _, id := range []int{5, 6, 7} {
		ch := Channel{Id: id, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "fixture"}
		if id == 7 {
			ch.Setting = common.GetPointer(`{"tool_call_compatibility_enabled":false}`)
		}
		require.NoError(t, DB.Create(&ch).Error)
	}
	settings := CapabilitySettings{Enabled: true, ProbesEnabled: true, DailyTokens: 3000, ChannelDailyTokens: 2500, CooldownHours: 24}
	require.NoError(t, SaveCapabilitySettings(settings))
	_, disabled := ReserveToolProbe(t.Context(), 7, "disabled", "chat", 1000, 8)
	require.ErrorIs(t, disabled, ErrCapabilityDisabled)
	p := ChannelCapability{ChannelID: 5, Identity: "peer", Protocol: "chat", ProbeTarget: 2000}
	require.NoError(t, CreateCapability(&p))
	start := make(chan struct{})
	type outcome struct {
		probe CapabilityProbe
		err   error
	}
	result := make(chan outcome, 2)
	go func() {
		<-start
		v, err := ReserveToolProbe(t.Context(), 5, "one", "chat", 1000, 8)
		result <- outcome{v, err}
	}()
	go func() {
		<-start
		v, err := ReserveCapabilityProbe(p.ID, "manual", 1300, 0, 1024)
		result <- outcome{v, err}
	}()
	close(start)
	first, second := <-result, <-result
	if first.err != nil {
		first, second = second, first
	}
	require.NoError(t, first.err)
	require.ErrorIs(t, second.err, ErrCapabilityRunning)
	if first.probe.Reason == "tool" {
		require.NoError(t, FinishToolProbeBudget(first.probe, "native", 0))
		require.ErrorIs(t, FinishToolProbeBudget(first.probe, "native", 1), ErrCapabilityChanged)
		_, err := ReserveToolProbe(t.Context(), 5, "one", "chat", 1000, 8)
		require.ErrorIs(t, err, ErrCapabilityCooldown)
	} else {
		first.probe.Result = "timeout"
		require.NoError(t, FinishCapabilityProbe(first.probe, nil))
	}
	_, err := ReserveToolProbe(t.Context(), 5, "two", "chat", 1600, 8)
	require.ErrorIs(t, err, ErrCapabilityBudget)
	_, err = ReserveToolProbe(t.Context(), 6, "three", "chat", 2200, 8)
	require.ErrorIs(t, err, ErrCapabilityBudget)
	total, byChannel, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.EqualValues(t, first.probe.ReservedTokens, total)
	assert.Equal(t, total, byChannel[5])
	settings.ProbesEnabled = false
	require.NoError(t, SaveCapabilitySettings(settings))
	_, err = ReserveToolProbe(t.Context(), 6, "four", "chat", 128, 8)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
}

func TestToolProbeCircuitBreaksOnlyForAffectedTarget(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, DB.AutoMigrate(&Channel{}))
	require.NoError(t, DB.Create(&Channel{Id: 5, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "fixture"}).Error)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{Enabled: true, ProbesEnabled: true, DailyTokens: 30000, ChannelDailyTokens: 20000, CooldownHours: 1}))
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
		var latest CapabilityProbe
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
			require.ErrorIs(t, err, ErrCapabilityCooldown)
			require.NoError(t, DB.Model(&CapabilityProbe{}).Where("channel_id = ? AND upstream_hash = ?", 5, latest.UpstreamHash).UpdateColumn("started_at", gorm.Expr("started_at - ?", 7*86400)).Error)
			probe, err = ReserveToolProbe(t.Context(), 5, tc.key, "gemini", 1024, 8)
		}
		require.NoError(t, err)
		require.NoError(t, FinishToolProbeBudget(probe, "native", 110))
	}
}
