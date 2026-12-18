package model

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/glebarez/sqlite"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRiskConfigLifecycle(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), newGormConfig(true))
	require.NoError(t, err)
	testRiskConfigLifecycle(t, db, common.DatabaseTypeSQLite)
}

// The optional integration test only creates tables in an empty disposable
// schema. It never connects to the configured application DSN.
func TestRiskConfigMySQLLifecycle(t *testing.T) {
	dsn := os.Getenv("MYSQL_RISK_CONFIG_DSN")
	if dsn == "" {
		t.Skip("set MYSQL_RISK_CONFIG_DSN for an empty lemonhub_risk_config_test_* database")
	}
	cfg, err := mysqldriver.ParseDSN(dsn)
	require.NoError(t, err)
	require.Regexp(t, "^lemonhub_risk_config_test_[a-z0-9_]+$", cfg.DBName)
	db, err := gorm.Open(mysql.Open(dsn), newGormConfig(true))
	require.NoError(t, err)
	var schema string
	require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&schema).Error)
	require.Equal(t, cfg.DBName, schema)
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables)
	testRiskConfigLifecycle(t, db, common.DatabaseTypeMySQL)
	t.Run("isolated primary reads", func(t *testing.T) { testRiskReadPools(t, dsn) })
}

func TestRiskConfigPostgreSQLLifecycle(t *testing.T) {
	dsn := os.Getenv("POSTGRES_RISK_CONFIG_DSN")
	if dsn == "" {
		t.Skip("set POSTGRES_RISK_CONFIG_DSN to a URL for an empty lemonhub_risk_config_test_* database")
	}
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	name := strings.TrimPrefix(u.Path, "/")
	require.Regexp(t, "^lemonhub_risk_config_test_[a-z0-9_]+$", name)
	db, err := gorm.Open(postgres.Open(dsn), newGormConfig(true))
	require.NoError(t, err)
	var schema string
	require.NoError(t, db.Raw("SELECT current_database()").Scan(&schema).Error)
	require.Equal(t, name, schema)
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables)
	testRiskConfigLifecycle(t, db, common.DatabaseTypePostgreSQL)
	t.Run("isolated primary reads", func(t *testing.T) { testRiskReadPools(t, dsn) })
}

func testRiskConfigLifecycle(t *testing.T, db *gorm.DB, dialect common.DatabaseType) {
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	oldDB, oldType, oldCache := DB, common.MainDatabaseType(), common.MemoryCacheEnabled
	DB = db
	common.SetMainDatabaseType(dialect)
	initCol()
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		riskLimitsCache.Delete(riskSnapshotKey{db, 0})
		riskPolicyCache.Delete(riskSnapshotKey{db, 0})
		DB = oldDB
		common.SetMainDatabaseType(oldType)
		initCol()
		common.MemoryCacheEnabled = oldCache
		require.NoError(t, sqlDB.Close())
	})
	ctx := context.Background()
	t.Setenv("CONTENT_RISK_CONFIG_KEYS", "12345678901234567890123456789012")
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &User{}, &Token{}, &UserSession{}, &Site{}))
	require.NoError(t, db.AutoMigrate(append(RiskConfigTables(), RiskEventTables()...)...))
	require.NoError(t, db.AutoMigrate(append(RiskConfigTables(), RiskEventTables()...)...))
	account := User{Username: "normal", Role: common.RoleCommonUser, AffCode: "test01"}
	require.NoError(t, db.Create(&account).Error)
	peer := User{Username: "normal", SiteId: 11, Role: common.RoleCommonUser, AffCode: "test02"}
	require.NoError(t, db.Create(&peer).Error)
	t.Run("already started SQL cannot authorize newer requests", func(t *testing.T) { testRiskReadFreshness(t, db) })

	t.Run("event storage and confirmation survive duplicate delivery", func(t *testing.T) {
		t.Setenv("CONTENT_RISK_EVIDENCE_KEYS", "synthetic-config-test-evidence-key")
		cfg := riskcfg.Default()
		cfg.MinFreeBytes = 0
		body := []byte("  evidence 消息 ✅\n")
		e := riskcfg.Event{UserID: account.Id, RequestID: "synthetic", Mode: "block", Result: "block", Rules: cfg.Policies[0], Details: riskcfg.Result{Hits: []string{"explicit"}}}
		require.NoError(t, RecordRiskEvent(ctx, &e, body, cfg))
		require.NoError(t, RecordRiskEvent(ctx, &e, body, cfg))
		rows, total, err := ListRiskEvents(0, url.Values{"result": {"block"}}, 0, 10)
		require.NoError(t, err)
		require.EqualValues(t, 1, total)
		require.Len(t, rows, 1)
		raw, err := RiskEvidence(0, rows[0].ID, 123, false)
		require.NoError(t, err)
		assert.Equal(t, body, raw)
		require.NoError(t, ActOnRiskEvent(0, rows[0].ID, 123, common.RoleRootUser, "confirm", "checked", cfg))
		status, err := RiskAccountStatus(0, account.Id, cfg)
		require.NoError(t, err)
		assert.Equal(t, 1, status.Count)
		require.NoError(t, ActOnRiskEvent(0, rows[0].ID, 123, common.RoleRootUser, "false_positive", "corrected", cfg))
		status, err = RiskAccountStatus(0, account.Id, cfg)
		require.NoError(t, err)
		assert.Zero(t, status.Count)
	})

	t.Run("cache invalidation is durable per site and policy", func(t *testing.T) {
		require.NoError(t, db.Create(&RiskConfigAudit{SiteID: 0, Action: "clear_cache", Reason: "one", ActorID: 123}).Error)
		one, err := RiskCacheEpoch(ctx, 0, "one")
		require.NoError(t, err)
		assert.Positive(t, one)
		two, err := RiskCacheEpoch(ctx, 0, "two")
		require.NoError(t, err)
		assert.Zero(t, two)
		require.NoError(t, db.Create(&RiskConfigAudit{SiteID: 0, Action: "clear_cache", ActorID: 123}).Error)
		all, err := RiskCacheEpoch(ctx, 0, "two")
		require.NoError(t, err)
		assert.Greater(t, all, one)
		other, err := RiskCacheEpoch(ctx, 11, "one")
		require.NoError(t, err)
		assert.Zero(t, other)
	})

	t.Run("new channels opt in and legacy channels require explicit migration", func(t *testing.T) {
		legacy := Channel{Name: "legacy", Key: "channel"}
		require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Create(&legacy).Error)
		disabled := false
		channels := []Channel{{Name: "new", Key: "sample"}, {Name: "off", Key: "sample2", ContentRiskEnabled: &disabled}}
		require.NoError(t, BatchInsertChannels(channels))
		for i, want := range []bool{true, false} {
			enabled, _, err := RiskChannel(ctx, 0, channels[i].Id)
			require.NoError(t, err)
			assert.Equal(t, want, enabled)
		}
		enabled, _, err := RiskChannel(ctx, 0, legacy.Id)
		require.NoError(t, err)
		assert.False(t, enabled)
		view, err := LoadRiskConfigView(ctx, 0)
		require.NoError(t, err)
		assert.EqualValues(t, 1, view.LegacyChannels)
		enabled = true
		count, err := SetRiskChannels(ctx, 123, RiskChannelChange{Legacy: true, Enabled: &enabled})
		require.NoError(t, err)
		assert.EqualValues(t, 1, count)
		enabled, _, err = RiskChannel(ctx, 0, legacy.Id)
		require.NoError(t, err)
		assert.True(t, enabled)
		edit := Channel{Id: legacy.Id, Name: "edited"}
		require.NoError(t, edit.Update())
		require.NotNil(t, edit.ContentRiskEnabled)
		assert.True(t, *edit.ContentRiskEnabled)
		edit = Channel{Id: legacy.Id, ContentRiskEnabled: &disabled}
		require.NoError(t, edit.Update())
		enabled, _, err = RiskChannel(ctx, 0, legacy.Id)
		require.NoError(t, err)
		assert.False(t, enabled)
	})

	t.Run("draft and masked node secrets are bound to the original endpoint", func(t *testing.T) {
		cfg := riskcfg.Default()
		cfg.Nodes[0].Enabled = true
		cfg.Nodes[0].Keys = []string{"synthetic-node-key-1234"}
		require.NoError(t, WriteRiskConfig(ctx, 0, 123, "draft", cfg, 0))
		view, err := LoadRiskConfigView(ctx, 0)
		require.NoError(t, err)
		require.NotNil(t, view.Draft)
		assert.Equal(t, []string{"****1234"}, view.Draft.Nodes[0].Keys)
		assert.Empty(t, view.Config.Nodes[0].Keys)
		assert.EqualValues(t, 0, view.Config.Version)
		sample := *view.Draft
		require.NoError(t, RestoreRiskKeys(ctx, 0, &sample))
		assert.Equal(t, cfg.Nodes[0].Keys, sample.Nodes[0].Keys)
		bad := ScrubRiskKeys(sample)
		bad.Nodes[0].Keys = append(bad.Nodes[0].Keys, "****abcd")
		require.ErrorIs(t, RestoreRiskKeys(ctx, 0, &bad), ErrRiskKeyChanged)
		assert.Equal(t, []string{"****1234", "****abcd"}, bad.Nodes[0].Keys)
		assert.Equal(t, "****", maskedRiskKey("密钥"))
		assert.Equal(t, "****四五六七", maskedRiskKey("一二三四五六七"))
		view.Draft.Nodes[0].BaseURL = "https://different.invalid"
		assert.ErrorIs(t, RestoreRiskKeys(ctx, 0, view.Draft), ErrRiskKeyChanged)
		raw, err := common.Marshal(view)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "synthetic-node-key")
		var row RiskConfigState
		require.NoError(t, db.First(&row).Error)
		assert.NotContains(t, string(row.Draft), "synthetic-node-key")
		assert.ErrorIs(t, WriteRiskConfig(ctx, 0, 123, "publish", cfg, 0), ErrRiskInvalid)
	})

	t.Run("published limits remain mandatory through rollback and review key loss", func(t *testing.T) {
		cfg := riskcfg.Default()
		cfg.Nodes[0].Enabled = true
		cfg.Nodes[0].Keys = []string{"synthetic-node-key-1234"}
		cfg.Nodes[1].Enabled = true
		cfg.Nodes[1].Keys = []string{"other-node-key-5678"}
		cfg.Limits.Mode = "redis"
		cfg.Groups["team"] = riskcfg.Limits{Mode: "redis", Business: 9, Review: 4, Rate: 5, Burst: 1}
		cfg.Users["42"] = riskcfg.Limits{Mode: "redis", Business: 25, Review: 8, Rate: 10, Burst: 2}
		require.NoError(t, WriteRiskConfig(ctx, 0, 123, "preview", cfg, 0))
		require.NoError(t, WriteRiskConfig(ctx, 0, 123, "publish", cfg, 0))
		require.ErrorIs(t, WriteRiskConfig(ctx, 0, 123, "publish", cfg, 0), ErrRiskConflict)
		published, err := GetRiskConfig(ctx, 0)
		require.NoError(t, err)
		assert.EqualValues(t, 1, published.Version)
		published.Nodes[0].Keys[0] = "changed"
		published.Policies[0].Directions[0].Categories[0] = "changed"
		published.Users["42"] = riskcfg.Limits{}
		next, err := GetRiskConfig(ctx, 0)
		require.NoError(t, err)
		assert.Equal(t, cfg.Nodes, next.Nodes)
		assert.Equal(t, cfg.Policies, next.Policies)
		assert.Equal(t, cfg.Users, next.Users)
		limits, source, err := GetRiskLimits(ctx, 0, 42, "team")
		require.NoError(t, err)
		assert.Equal(t, "user", source)
		assert.Equal(t, cfg.Users["42"], limits)
		adminLimit, adminSource := RiskAccountLimits(next, 42, "team")
		assert.Equal(t, limits, adminLimit)
		assert.Equal(t, source, adminSource)
		limits, source, err = GetRiskLimits(ctx, 0, 2, "team")
		require.NoError(t, err)
		assert.Equal(t, "group", source)
		assert.Equal(t, cfg.Groups["team"], limits)
		limits, source, err = GetRiskLimits(ctx, 11, 42, "team")
		require.NoError(t, err)
		assert.Equal(t, "site", source)
		assert.Equal(t, "disabled", limits.Mode)
		next.Limits.Business = 99
		require.NoError(t, WriteRiskConfig(ctx, 0, 123, "publish", ScrubRiskKeys(next), 0))
		limits, _, err = GetRiskLimits(ctx, 0, 2, "default")
		require.NoError(t, err)
		assert.Equal(t, 99, limits.Business)
		stale := ScrubRiskKeys(next)
		require.ErrorIs(t, RestoreRiskKeys(ctx, 0, &stale), ErrRiskConflict)
		require.ErrorIs(t, WriteRiskConfig(ctx, 0, 123, "rollback", riskcfg.Config{}, 1), ErrRiskConflict)
		require.NoError(t, WriteRiskConfig(ctx, 0, 123, "rollback", riskcfg.Config{Version: 2}, 1))
		view, err := LoadRiskConfigView(ctx, 0)
		require.NoError(t, err)
		require.Len(t, view.Versions, 3)
		assert.EqualValues(t, 3, view.Config.Version)
		assert.Nil(t, view.Draft)
		warm, err := GetRiskConfig(ctx, 0)
		require.NoError(t, err)
		assert.Equal(t, view.Config.Version, warm.Version)
		t.Setenv("CONTENT_RISK_CONFIG_KEYS", "a-different-secret-32-bytes-long")
		_, err = GetRiskConfig(ctx, 0)
		assert.ErrorIs(t, err, ErrRiskConfigKey)
		limits, source, err = GetRiskLimits(ctx, 0, 2, "default")
		require.NoError(t, err)
		assert.Equal(t, "site", source)
		assert.Equal(t, cfg.Limits, limits)
		t.Setenv("CONTENT_RISK_CONFIG_KEYS", "a-different-secret-32-bytes-long,12345678901234567890123456789012")
		recovered, err := GetRiskConfig(ctx, 0)
		require.NoError(t, err)
		assert.Equal(t, cfg.Nodes, recovered.Nodes)
	})

	t.Run("site and role checks guard grants and versions outlive revocation", func(t *testing.T) {
		change := RiskWhitelistChange{UserID: account.Id, Permanent: true, Reason: "support review"}
		assert.Error(t, ChangeRiskWhitelist(ctx, 11, 123, common.RoleRootUser, change))
		assert.Error(t, ChangeRiskWhitelist(ctx, 0, 123, common.RoleCommonUser, change))
		require.NoError(t, ChangeRiskWhitelist(ctx, 0, 123, common.RoleAdminUser, change))
		active, version, err := GetRiskExemption(ctx, 0, account.Id)
		require.NoError(t, err)
		assert.True(t, active)
		assert.EqualValues(t, 1, version)
		assert.ErrorIs(t, ChangeRiskWhitelist(ctx, 0, 123, common.RoleAdminUser, change), ErrRiskConflict)
		active, _, err = GetRiskExemption(ctx, 11, peer.Id)
		require.NoError(t, err)
		assert.False(t, active)
		require.NoError(t, db.Model(&account).Update("username", "renamed").Error)
		grants, total, err := ListRiskWhitelist(ctx, 0, 0, "renamed", "active", 0, 10)
		require.NoError(t, err)
		assert.EqualValues(t, 1, total)
		require.Len(t, grants, 1)
		assert.Equal(t, "renamed", grants[0].Username)
		change.Version = version
		change.Permanent = false
		change.ExpiresAt = time.Now().Unix() + 3600
		require.NoError(t, ChangeRiskWhitelist(ctx, 0, 123, common.RoleAdminUser, change))
		now := time.Now().Unix()
		require.NoError(t, db.Model(&RiskWhitelist{}).Where("user_id = ?", account.Id).Update("expires_at", now).Error)
		active, version, err = GetRiskExemption(ctx, 0, account.Id)
		require.NoError(t, err)
		assert.False(t, active)
		assert.EqualValues(t, 2, version)
		change.Version = version
		change.Revoke = true
		require.NoError(t, ChangeRiskWhitelist(ctx, 0, 123, common.RoleAdminUser, change))
		active, version, err = GetRiskExemption(ctx, 0, account.Id)
		require.NoError(t, err)
		assert.False(t, active)
		assert.EqualValues(t, 3, version)
		change.Version = version
		change.Revoke = false
		change.Permanent = true
		change.ExpiresAt = 0
		require.NoError(t, ChangeRiskWhitelist(ctx, 0, 123, common.RoleAdminUser, change))
		active, version, err = GetRiskExemption(ctx, 0, account.Id)
		require.NoError(t, err)
		assert.True(t, active)
		assert.EqualValues(t, 4, version)
		audits, err := ListRiskConfigAudit(ctx, 0, account.Id)
		require.NoError(t, err)
		require.Len(t, audits, 4)
		assert.Equal(t, "revoke", audits[1].Action)
		assert.Equal(t, "renew", audits[2].Action)
		assert.Equal(t, 123, audits[2].ActorID)
		require.NoError(t, db.Model(&account).Update("site_id", 12).Error)
		active, _, err = GetRiskExemption(ctx, 0, account.Id)
		require.NoError(t, err)
		assert.False(t, active, "a departed account cannot use its old site grant")
		active, _, err = GetRiskExemption(ctx, 12, account.Id)
		require.NoError(t, err)
		assert.False(t, active, "a new site must grant its own exemption")
	})

	t.Run("dispatch rechecks the grant publication and channel before each shard", func(t *testing.T) {
		channel := Channel{Name: "dispatch", Key: "synthetic-channel"}
		require.NoError(t, db.Create(&channel).Error)
		cfg := riskcfg.Default()
		cfg.Version = 5
		published, err := sealRiskSettings(peer.SiteId, cfg, false)
		require.NoError(t, err)
		state := RiskConfigState{SiteID: peer.SiteId, Version: cfg.Version, Published: published}
		require.NoError(t, db.Create(&state).Error)
		event := riskcfg.Event{SiteID: peer.SiteId, UserID: peer.Id, ChannelID: channel.Id, Version: state.Version, Policy: "default"}
		route, err := ReadRiskRoute(ctx, event)
		require.NoError(t, err)
		defer riskPolicyCache.Delete(riskSnapshotKey{db, peer.SiteId})
		resolved, err := route.Config(ctx)
		require.NoError(t, err)
		assert.Equal(t, cfg.Version, resolved.Version)
		allowed := func() bool { return RiskDispatchAllowed(ctx, event, "default") }
		require.True(t, allowed())
		other := event
		other.UserID = account.Id
		assert.False(t, route.Applies(other, "default"))
		assert.False(t, RiskDispatchAllowed(ctx, other, "default"), "site must belong to the authenticated account")
		other = event
		other.ChannelID++
		assert.False(t, route.Applies(other, "default"))

		change := RiskWhitelistChange{UserID: peer.Id, Permanent: true, Reason: "dispatch test"}
		require.NoError(t, ChangeRiskWhitelist(ctx, peer.SiteId, 123, common.RoleRootUser, change))
		assert.False(t, allowed(), "grant added during dispatch")
		event.ExemptionVersion = 1
		assert.False(t, allowed(), "active grant even with a matching version")
		change.Version, change.Revoke = 1, true
		require.NoError(t, ChangeRiskWhitelist(ctx, peer.SiteId, 123, common.RoleRootUser, change))
		assert.False(t, allowed(), "revocation must not revive an older request")
		event.ExemptionVersion = 2
		require.True(t, allowed())

		require.NoError(t, db.Model(&state).Update("version", 6).Error)
		assert.False(t, allowed(), "stale publication may point at a former endpoint")
		event.Version = 6
		require.True(t, allowed())
		require.NoError(t, db.Model(&channel).Update("content_risk_policy", "explicit").Error)
		assert.False(t, allowed(), "channel changed policy")
		event.Policy = "explicit"
		require.True(t, allowed())
		require.NoError(t, db.Model(&channel).Update("content_risk_enabled", false).Error)
		assert.False(t, allowed(), "channel opted out")
		require.NoError(t, db.Delete(&state).Error)
		_, _, err = GetRiskLimits(ctx, peer.SiteId, peer.Id, "")
		assert.ErrorIs(t, err, ErrRiskConflict, "a missing record cannot reset known admission limits")
		key := riskSnapshotKey{db, peer.SiteId}
		require.ErrorIs(t, storeRiskSnapshot(&riskLimitsCache, key, 4, riskLimitsSnapshot{version: 4}), ErrRiskConflict)
		assert.EqualValues(t, 5, cachedRiskVersion(key))
	})

	t.Run("playground session must remain valid independently of account status", func(t *testing.T) {
		session := UserSession{SID: "session-risk-test", Version: 3, UserID: peer.Id, UserAuthVersion: peer.AuthVersion,
			Status: UserSessionStatusActive, ExpiresAt: time.Now().Unix() + 3600}
		require.NoError(t, db.Create(&session).Error)
		check := func(want bool, site, id int, version int64, sid string, sessionVersion int64) {
			t.Helper()
			ok, err := RelaySessionAuthorized(ctx, site, id, version, sid, sessionVersion)
			require.NoError(t, err)
			assert.Equal(t, want, ok)
		}
		check(true, peer.SiteId, peer.Id, peer.AuthVersion, session.SID, 3)
		check(false, 0, peer.Id, peer.AuthVersion, session.SID, 3)
		check(false, peer.SiteId, peer.Id, peer.AuthVersion, strings.ToUpper(session.SID), 3)
		check(false, peer.SiteId, peer.Id, peer.AuthVersion, session.SID, 2)
		check(false, peer.SiteId, peer.Id, peer.AuthVersion+1, session.SID, 3)
		check(false, account.SiteId, account.Id, account.AuthVersion, session.SID, 3)
		require.NoError(t, db.Model(&session).Update("revoked_at", time.Now().Unix()).Error)
		check(false, peer.SiteId, peer.Id, peer.AuthVersion, session.SID, 3)
	})

	t.Run("relay rechecks account and token binding after pre-consume", func(t *testing.T) {
		user := User{SiteId: peer.SiteId, Username: "relay", Email: "relay@example.invalid", AffCode: "test03", AuthVersion: 7}
		require.NoError(t, db.Create(&user).Error)
		token := Token{SiteId: user.SiteId, UserId: user.Id, Key: "synthetic-relay-key", RemainQuota: 0}
		require.NoError(t, db.Create(&token).Error)
		exact, err := GetTokenByKey(token.Key, true)
		require.NoError(t, err)
		require.Equal(t, token.Id, exact.Id)
		_, err = GetTokenByKey(strings.ToUpper(token.Key), true)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		check := func(want bool, site, owner, id int, version int64, key string) {
			t.Helper()
			ok, err := RelayAuthorized(ctx, site, owner, id, version, key)
			require.NoError(t, err)
			assert.Equal(t, want, ok)
		}
		check(true, user.SiteId, user.Id, token.Id, 7, token.Key)
		check(false, user.SiteId, user.Id, 0, 7, "")
		check(false, user.SiteId, user.Id, token.Id, 0, token.Key)
		check(false, 0, user.Id, token.Id, 7, token.Key)
		check(false, user.SiteId, peer.Id, token.Id, peer.AuthVersion, token.Key)
		check(false, user.SiteId, user.Id, token.Id, 7, "prior-key")
		require.NoError(t, db.Model(&user).Update("auth_version", 8).Error)
		check(false, user.SiteId, user.Id, token.Id, 7, token.Key)
		check(false, user.SiteId, user.Id, 0, 7, "")
		check(true, user.SiteId, user.Id, token.Id, 8, token.Key)
		require.NoError(t, db.Model(&token).Update("expired_time", time.Now().Unix()-1).Error)
		check(false, user.SiteId, user.Id, token.Id, 8, token.Key)
		require.NoError(t, db.Model(&token).Updates(map[string]any{"expired_time": -1, "status": common.TokenStatusDisabled}).Error)
		check(false, user.SiteId, user.Id, token.Id, 8, token.Key)
		require.NoError(t, db.Model(&token).Update("status", common.TokenStatusEnabled).Error)
		require.NoError(t, db.Model(&user).Update("status", common.UserStatusDisabled).Error)
		check(false, user.SiteId, user.Id, token.Id, 8, token.Key)
		check(false, user.SiteId, user.Id, 0, 8, "")
	})
}
