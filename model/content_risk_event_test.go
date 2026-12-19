package model

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/glebarez/sqlite"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const evidenceTestKey = "synthetic-test-evidence-key-00000001"

// The optional MySQL/PostgreSQL run must select a dedicated empty schema. Only the
// tables the fixture creates are removed. LOG_DB stays on the original db.
func riskEventFixture(t *testing.T) (riskcfg.Config, riskcfg.Event) {
	t.Helper()
	t.Setenv("CONTENT_RISK_EVIDENCE_KEYS", evidenceTestKey)
	oldDB, oldRedis, oldMain := DB, common.RedisEnabled, common.MainDatabaseType()
	var dialect gorm.Dialector = sqlite.Open(filepath.Join(t.TempDir(), "evidence.db") + "?_pragma=busy_timeout(5000)")
	raw := os.Getenv("MYSQL_RISK_TEST_DSN")
	pg := os.Getenv("POSTGRES_RISK_TEST_DSN")
	safeDB := regexp.MustCompile("^lemonhub_risk_test_[a-z0-9_]+$")
	if pg != "" {
		require.Empty(t, raw)
		config, err := pgx.ParseConfig(pg)
		require.NoError(t, err)
		require.Regexp(t, safeDB, config.Database)
		dialect = postgres.Open(pg)
	}
	if raw != "" {
		config, err := mysqldriver.ParseDSN(raw)
		require.NoError(t, err)
		require.Regexp(t, safeDB, config.DBName)
		config.ParseTime = true
		dialect = gormmysql.Open(config.FormatDSN())
	}
	db, err := gorm.Open(dialect, newGormConfig(false))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		DB, common.RedisEnabled = oldDB, oldRedis
		common.SetMainDatabaseType(oldMain)
		initCol()
		require.NoError(t, sqlDB.Close())
	})
	fixtures := append([]any{&Channel{}, &User{}, &UserSession{}, &Token{}}, RiskConfigTables()...)
	fixtures = append(fixtures, RiskEventTables()...)
	if raw != "" || pg != "" {
		tables, err := db.Migrator().GetTables()
		require.NoError(t, err)
		require.Empty(t, tables, "test schema must be empty")
		t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(fixtures...)) })
		if pg != "" {
			common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
		} else {
			common.SetMainDatabaseType(common.DatabaseTypeMySQL)
		}
		sqlDB.SetMaxOpenConns(6)
	} else {
		common.SetMainDatabaseType(common.DatabaseTypeSQLite)
		sqlDB.SetMaxOpenConns(4)
	}
	initCol()
	DB, common.RedisEnabled = db, false
	require.NoError(t, db.AutoMigrate(fixtures...))
	user := User{Username: "example", Email: "account@example.invalid", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(&user).Error)
	cfg := riskcfg.Default()
	cfg.AutoDisable = true
	cfg.AdminEmail = "risk@example.invalid"
	cfg.MinFreeBytes = 0
	d := cfg.Policies[0].Directions
	d[0].AutoPenalty = true
	d[1].AutoPenalty = true
	e := riskcfg.Event{UserID: user.Id, Username: user.Username, ChannelID: 10, RequestID: "test-1", Mode: cfg.Mode, Policy: cfg.DefaultPolicy, Rules: cfg.Policies[0], Direction: d[0].ID, Result: "block", Details: riskcfg.Result{Result: "block", Hits: []string{d[0].ID}, Penalties: []string{d[0].ID}}}
	return cfg, e
}

func TestContentRiskEvidenceExactEncryptedAndAudited(t *testing.T) {
	cfg, e := riskEventFixture(t)
	ctx := t.Context()
	raw := bytes.Repeat([]byte("  中文😇\r\n<script>x</script> {\"tool\":\"<a>\"}  "), 7500)
	require.NoError(t, RecordRiskEvent(ctx, &e, raw, cfg))
	events, total, err := ListRiskEvents(0, url.Values{"search": {"example"}, "status": {"confirmed"}}, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, events, 1)
	id := events[0].ID
	assert.EqualValues(t, len(raw), events[0].EvidenceBytes)
	var chunks []riskChunk
	require.NoError(t, DB.Where("event_id = ?", id).Find(&chunks).Error)
	require.Greater(t, len(chunks), 1)
	for _, c := range chunks {
		assert.NotContains(t, string(c.Ciphertext), "<script>")
	}
	_, err = RiskEvidence(99, id, 88, false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = RiskEventDetail(99, id)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	t.Setenv("CONTENT_RISK_EVIDENCE_KEYS", strings.Repeat("z", 32)+","+evidenceTestKey)
	for _, copying := range []bool{false, true} {
		got, err := RiskEvidence(0, id, 88, copying)
		require.NoError(t, err)
		assert.True(t, bytes.Equal(raw, got))
	}
	detail, err := RiskEventDetail(0, id)
	require.NoError(t, err)
	meta, err := common.Marshal(detail)
	require.NoError(t, err)
	assert.NotContains(t, string(meta), "中文")
	history := detail["history"].([]RiskHistory)
	require.Len(t, history, 3)
	assert.Equal(t, "view", history[1].Action)
	assert.Equal(t, "copy", history[2].Action)
	var pages strings.Builder
	for offset := 0; offset < len(raw); {
		page, next, total, err := RiskEvidenceRange(0, id, 88, offset, 65537)
		require.NoError(t, err)
		require.Greater(t, next, offset)
		require.Equal(t, len(raw), total)
		pages.WriteString(page)
		offset = next
	}
	assert.True(t, bytes.Equal(raw, []byte(pages.String())))
	require.NoError(t, DB.Where("event_id = ? AND part = ?", id, 0).Delete(&riskChunk{}).Error)
	got, err := RiskEvidence(0, id, 88, false)
	assert.ErrorIs(t, err, ErrRiskEvidenceUnavailable)
	assert.Empty(t, got)
}

func TestContentRiskCapacityCleanupRetainsConfirmation(t *testing.T) {
	cfg, e := riskEventFixture(t)
	ctx := t.Context()
	raw := []byte("message one")
	require.NoError(t, RecordRiskEvent(ctx, &e, raw, cfg))
	before, err := RiskStorageStats(e.SiteID)
	require.NoError(t, err)
	require.Positive(t, before.UsedBytes)
	cfg.MaxStorageBytes = before.UsedBytes
	e.RequestID = "second"
	require.NoError(t, RecordRiskEvent(ctx, &e, raw, cfg))
	events, _, err := ListRiskEvents(0, nil, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.Equal(t, "missing", events[0].EvidenceStatus)
	assert.Equal(t, "capacity_exceeded", events[0].EvidenceReason)
	assert.Error(t, ActOnRiskEvent(0, events[0].ID, 9, common.RoleAdminUser, "confirm", "", cfg))
	require.NoError(t, DB.Model(&RiskEvent{}).Where("id = ?", events[1].ID).Update("created_at", time.Now().Add(-8*24*time.Hour).Unix()).Error)
	deleted, err := CleanRiskEvidence(ctx, 0, 9, cfg)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	_, err = RiskEvidence(0, events[1].ID, 9, false)
	assert.Error(t, err)
	after, err := RiskStorageStats(e.SiteID)
	require.NoError(t, err)
	assert.Zero(t, after.UsedBytes)
	assert.EqualValues(t, 1, after.MissingCount)
	account, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 1, account.Count)
	e.RequestID = "third"
	require.NoError(t, RecordRiskEvent(ctx, &e, raw, cfg))
	account, err = RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 2, account.Count)
}

func TestContentRiskNonPenaltyDecisionsAndWhitelistReplay(t *testing.T) {
	cfg, e := riskEventFixture(t)
	ctx := t.Context()
	for _, v := range []string{"pass", "observe_hit", "review", "timeout", "late_hit", "fault", "upstream", "account_limit"} {
		cur := e
		cur.RequestID, cur.Result = v, v
		require.NoError(t, RecordRiskEvent(ctx, &cur, []byte("synthetic"), cfg))
	}
	list, total, err := ListRiskEvents(0, nil, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 8, total)
	for _, row := range list {
		assert.Zero(t, row.ConfirmedAt)
		switch row.Result {
		case "pass", "upstream", "account_limit":
			assert.Equal(t, "none", row.EvidenceStatus)
		case "observe_hit":
			assert.Error(t, ActOnRiskEvent(0, row.ID, 9, common.RoleAdminUser, "confirm", "", cfg))
		}
	}
	add := RiskWhitelistChange{UserID: e.UserID, Permanent: true, Reason: "synthetic test"}
	require.NoError(t, ChangeRiskWhitelist(ctx, 0, 9, common.RoleAdminUser, add))
	require.NoError(t, RecordRiskEvent(ctx, &e, []byte("synthetic"), cfg))
	add.Version, add.Revoke = 1, true
	require.NoError(t, ChangeRiskWhitelist(ctx, 0, 9, common.RoleAdminUser, add))
	require.NoError(t, RecordRiskEvent(ctx, &e, []byte("synthetic"), cfg))
	_, total, err = ListRiskEvents(0, nil, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 8, total)
	account, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Zero(t, account.Count)
	e.ExemptionVersion = 2
	e.RequestID = "new"
	require.NoError(t, RecordRiskEvent(ctx, &e, []byte("synthetic"), cfg))
	account, err = RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 1, account.Count)
}

func TestContentRiskHistoricalWindowBoundaryAndExpiry(t *testing.T) {
	first := riskConfirmation{ConfirmedAt: 100, WindowHours: 24, HighAt: 3, WatchMinutes: 30, HighMinutes: 1440}
	second, third := first, first
	second.ConfirmedAt += 1
	third.ConfirmedAt += 86400
	var account RiskAccount
	account.recalculate([]riskConfirmation{first, second, third}, third.ConfirmedAt)
	assert.Equal(t, "watch", account.Level, "left window boundary is excluded")
	account.refreshLevel(third.ConfirmedAt + 1800)
	assert.Equal(t, "normal", account.Level)
	third.ConfirmedAt--
	account.recalculate([]riskConfirmation{first, second, third}, third.ConfirmedAt)
	assert.Equal(t, "high", account.Level)
	account.refreshLevel(third.ConfirmedAt + 86400)
	assert.Equal(t, "normal", account.Level)
	account.recalculate([]riskConfirmation{first, second}, third.ConfirmedAt)
	assert.Equal(t, "normal", account.Level, "a later correction cannot restart a 30-minute period")
	account.recalculate([]riskConfirmation{first, first, first}, 100)
	assert.Equal(t, "high", account.Level)
}

func TestContentRiskConcurrentThresholdAndStaleUnban(t *testing.T) {
	cfg, e := riskEventFixture(t)
	ctx := t.Context()
	errs := make(chan error, 12)
	var group sync.WaitGroup
	for i := 0; i < 12; i++ {
		cur := e
		cur.RequestID = fmt.Sprintf("event-%d", i%6)
		group.Go(func() { errs <- RecordRiskEvent(ctx, &cur, []byte("synthetic"), cfg) })
	}
	group.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	a, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 6, a.Count)
	assert.Positive(t, a.DisabledEventID)
	var user User
	require.NoError(t, DB.First(&user, e.UserID).Error)
	assert.Equal(t, common.UserStatusDisabled, user.Status)
	assert.EqualValues(t, 2, user.AuthVersion)
	var mailCount int64
	require.NoError(t, DB.Model(&riskMail{}).Count(&mailCount).Error)
	assert.EqualValues(t, 2, mailCount)
	_, err = BumpUserAuthVersion(e.UserID)
	require.NoError(t, err)
	assert.ErrorIs(t, ActOnRiskEvent(0, a.DisabledEventID, 9, common.RoleAdminUser, "unban", "security change", cfg), ErrRiskConflict)
	require.NoError(t, DB.First(&user, e.UserID).Error)
	assert.Equal(t, common.UserStatusDisabled, user.Status)
}

func TestContentRiskReviewDecisionsAndCorrection(t *testing.T) {
	cfg, e := riskEventFixture(t)
	ctx := t.Context()
	e.Result, e.Details.Result = "review", "review"
	e.Details.Penalties = nil
	raw := []byte("context")
	var ids []int
	var originalUntil int64
	for _, name := range []string{"one", "two", "three"} {
		e.RequestID = name
		require.NoError(t, RecordRiskEvent(ctx, &e, raw, cfg))
		events, _, err := ListRiskEvents(0, url.Values{"search": {name}}, 0, 1)
		require.NoError(t, err)
		require.Len(t, events, 1)
		row := events[0]
		assert.Equal(t, "pending", row.Status)
		assert.Error(t, ActOnRiskEvent(0, row.ID, 9, common.RoleCommonUser, "confirm", "", cfg))
		assert.Error(t, ActOnRiskEvent(10, row.ID, 9, common.RoleRootUser, "confirm", "", cfg))
		require.NoError(t, ActOnRiskEvent(0, row.ID, 9, common.RoleAdminUser, "confirm", "reviewed", cfg))
		require.NoError(t, ActOnRiskEvent(0, row.ID, 9, common.RoleAdminUser, "confirm", "duplicate", cfg))
		ids = append(ids, row.ID)
		a, err := RiskAccountStatus(0, e.UserID, cfg)
		require.NoError(t, err)
		assert.Equal(t, len(ids), a.Count)
		if len(ids) == 2 {
			originalUntil = a.LevelUntil
		}
		if len(ids) == 3 {
			assert.Equal(t, "high", a.Level)
		}
	}
	cfg.WatchMinutes = 300
	require.NoError(t, ActOnRiskEvent(0, ids[2], 9, common.RoleAdminUser, "false_positive", "new information", cfg))
	a, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 2, a.Count)
	assert.Equal(t, "watch", a.Level)
	assert.Equal(t, originalUntil, a.LevelUntil)
	for _, id := range ids[:2] {
		require.NoError(t, ActOnRiskEvent(0, id, 9, common.RoleAdminUser, "revoke", "withdraw", cfg))
		assert.Error(t, ActOnRiskEvent(0, id, 9, common.RoleAdminUser, "confirm", "stale", cfg))
	}
	a, err = RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Zero(t, a.Count)
	assert.Equal(t, "normal", a.Level)
}

func TestContentRiskNoPenaltyWithoutCompleteAuthorization(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.DisableAt = 1
	cases := []struct {
		name   string
		change func(*riskcfg.Event)
	}{
		{"missing_direction", func(item *riskcfg.Event) { item.Details.Missing = []string{"another_direction"} }},
		{"proxy", func(item *riskcfg.Event) { item.Rules.Directions[0].Proxy = true }},
		{"penalty_disabled", func(item *riskcfg.Event) { item.Rules.Directions[0].AutoPenalty = false }},
		{"low_confidence", func(item *riskcfg.Event) { item.Details.Penalties = nil }},
		{"old_policy", func(item *riskcfg.Event) { item.Version = 123 }},
	}
	for _, tc := range cases {
		current := e
		current.RequestID = tc.name
		current.Rules.Directions = append([]riskcfg.Direction(nil), e.Rules.Directions...)
		tc.change(&current)
		require.NoError(t, RecordRiskEvent(t.Context(), &current, []byte("sample"), cfg))
		a, err := RiskAccountStatus(0, e.UserID, cfg)
		require.NoError(t, err)
		assert.Zero(t, a.Count, tc.name)
		assert.Zero(t, a.DisabledEventID, tc.name)
	}
	cfg.MinFreeBytes = 1 << 62
	require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("sample"), cfg))
	rows, _, err := ListRiskEvents(0, url.Values{"search": {e.RequestID}}, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "disk_low", rows[0].EvidenceReason)
	assert.Zero(t, rows[0].ConfirmedAt)
}

func TestContentRiskExemptRolesAndDirectionThreshold(t *testing.T) {
	cfg, e := riskEventFixture(t)
	e.Rules.Directions[0].DisableAt = 1
	require.NoError(t, DB.Model(&User{}).Where("id = ?", e.UserID).Update("role", common.RoleRootUser).Error)
	require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("sample"), cfg))
	a, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 1, a.Count)
	assert.Zero(t, a.DisabledEventID)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", e.UserID).Update("role", common.RoleCommonUser).Error)
	e.RequestID = "second"
	require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("sample"), cfg))
	a, err = RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 2, a.Count)
	assert.Positive(t, a.DisabledEventID)
}

func TestContentRiskTelemetryRetentionProtectsAuditsAndOtherSites(t *testing.T) {
	cfg, e := riskEventFixture(t)
	ctx := t.Context()
	old := time.Now().Add(-8 * 24 * time.Hour).Unix()
	for _, result := range []string{"pass", "fault", "timeout", "observe", "upstream", "cancelled", "block", "review"} {
		cur := e
		cur.Result, cur.RequestID, cur.Details = result, result, riskcfg.Result{}
		var raw []byte
		if result == "review" || result == "block" {
			raw = []byte("synthetic")
		}
		require.NoError(t, RecordRiskEvent(ctx, &cur, raw, cfg))
	}
	var annotated RiskEvent
	require.NoError(t, DB.Where("request_id = ?", "observe").Take(&annotated).Error)
	require.NoError(t, ActOnRiskEvent(0, annotated.ID, 9, common.RoleAdminUser, "note", "requires investigation", cfg))
	require.NoError(t, DB.Model(&RiskEvent{}).Where("site_id = ?", 0).Update("created_at", old).Error)
	require.NoError(t, DB.Model(&RiskEvent{}).Where("request_id = ?", "cancelled").Update("site_id", 42).Error)
	e.RequestID, e.Result = "new", "pass"
	require.NoError(t, RecordRiskEvent(ctx, &e, nil, cfg))
	require.NoError(t, expireRiskTelemetry(ctx, 0))
	var retained []string
	require.NoError(t, DB.Model(&RiskEvent{}).Pluck("request_id", &retained).Error)
	assert.ElementsMatch(t, []string{"observe", "upstream", "cancelled", "block", "review", "new"}, retained)
}

func TestContentRiskHighWaterCleanupProtectsPendingEvidence(t *testing.T) {
	cfg, e := riskEventFixture(t)
	raw := []byte("synthetic")
	review := e
	review.RequestID, review.Result = "pending", "review"
	require.NoError(t, RecordRiskEvent(t.Context(), &review, raw, cfg))
	first, err := RiskStorageStats(0)
	require.NoError(t, err)
	cfg.MaxStorageBytes = 2 * first.UsedBytes
	require.NoError(t, RecordRiskEvent(t.Context(), &e, raw, cfg))
	n, err := CleanRiskEvidence(t.Context(), 0, 9, cfg)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	var rows []RiskEvent
	require.NoError(t, DB.Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, "saved", rows[0].EvidenceStatus)
	assert.Equal(t, "expired", rows[1].EvidenceStatus)
	after, err := RiskStorageStats(0)
	require.NoError(t, err)
	assert.Equal(t, first.UsedBytes, after.UsedBytes)
}

func TestContentRiskRestartRecoveryRejectsStalePolicy(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.Version, e.Version = 1, 1
	current := cfg
	current.Version = 2
	published, err := sealRiskSettings(0, current, false)
	require.NoError(t, err)
	require.NoError(t, DB.Create(&RiskConfigState{SiteID: 0, Version: 2, Published: published}).Error)
	require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("synthetic"), cfg))
	var stored RiskEvent
	require.NoError(t, DB.Where("request_id = ?", e.RequestID).Take(&stored).Error)
	assert.Equal(t, "pending", stored.Status)
	assert.False(t, stored.AutoPending)
	require.NoError(t, DB.Model(&stored).Update("auto_pending", true).Error)
	cfg.Version = 2
	require.NoError(t, RunRiskJobs(t.Context(), 0, cfg))
	account, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Zero(t, account.Count)
	assert.Zero(t, account.DisabledEventID)
}

func TestContentRiskFailedChunkRollsBackAndRecordsDiagnostic(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.DisableAt = 1
	e.Result = "late_hit"
	meta := e
	meta.Result, meta.Details, meta.SentAt = "timeout", riskcfg.Result{Result: "timeout"}, 321
	require.NoError(t, RecordRiskEvent(t.Context(), &meta, nil, cfg))
	// Fail the second part after the transaction has reserved capacity and
	// written a complete first part. The release record must still survive.
	err := DB.Callback().Create().Before("gorm:create").Register("test:fail_chunk", func(tx *gorm.DB) {
		if chunk, ok := tx.Statement.Dest.(*riskChunk); ok && chunk.Part == 1 {
			tx.AddError(gorm.ErrInvalidData)
		}
	})
	require.NoError(t, err)
	require.ErrorIs(t, RecordRiskEvent(t.Context(), &e, bytes.Repeat([]byte("x"), riskChunkSize+1), cfg), gorm.ErrInvalidData)
	row := storedRiskEvent(t, e.RequestID)
	assert.Equal(t, meta.SentAt, row.SentAt)
	assert.Equal(t, "missing", row.EvidenceStatus)
	assert.Equal(t, "storage_failed", row.EvidenceReason)
	assert.False(t, row.AutoPending)
	stats, err := RiskStorageStats(0)
	require.NoError(t, err)
	assert.Zero(t, stats.UsedBytes)
	assert.EqualValues(t, 1, stats.MissingCount)
	var count int64
	require.NoError(t, DB.Model(&riskChunk{}).Count(&count).Error)
	assert.Zero(t, count)
}
