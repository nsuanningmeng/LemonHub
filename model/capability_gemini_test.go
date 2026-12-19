package model

import (
	"context"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupGeminiCapabilityStore(t *testing.T) ChannelCapability {
	t.Helper()
	setupCapabilityStore(t)
	require.NoError(t, DB.AutoMigrate(&Channel{}))
	t.Cleanup(func() { require.NoError(t, DB.Migrator().DropTable(&Channel{})) })
	base := "https://gemini.invalid"
	channels := []Channel{
		{Id: 1, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled, Key: "key", BaseURL: &base},
		{Id: 2, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusManuallyDisabled},
		{Id: 3, Type: constant.ChannelTypeOpenAI, Name: "Gemini", Status: common.ChannelStatusEnabled},
		{Id: 4, Type: constant.ChannelTypeGemini, Status: common.ChannelStatusEnabled},
	}
	require.NoError(t, DB.Create(&channels).Error)
	return ChannelCapability{
		ChannelID: 1, Identity: "native", Model: "gemini-model", Protocol: "gemini", RouteHash: "route",
		ConfigVersion: 1, ProbeTarget: 8192, InitialProbeMode: "health_check", AutoProbe: true,
	}
}

func TestCapabilityGeminiDiscoveryPreservesManualBindings(t *testing.T) {
	p := setupGeminiCapabilityStore(t)
	channels, err := ListGeminiCapabilityChannels(t.Context(), 0, 1)
	require.NoError(t, err)
	require.Len(t, channels, 1)
	assert.Equal(t, 1, channels[0].Id)
	assert.Equal(t, "key", channels[0].Key)
	assert.Equal(t, "https://gemini.invalid", channels[0].GetBaseURL())
	channels, err = ListGeminiCapabilityChannels(t.Context(), channels[0].Id, 10)
	require.NoError(t, err)
	require.Len(t, channels, 1)
	assert.Equal(t, 4, channels[0].Id)

	manual := ChannelCapability{ChannelID: 4, Identity: "existing", Locked: true, Strategy: "reject", ConfigVersion: 7}
	require.NoError(t, CreateCapability(&manual))
	stale := []ChannelCapability{
		{ChannelID: 2, Identity: "disabled"}, {ChannelID: 3, Identity: "wrong-type"},
		{ChannelID: 4, Identity: manual.Identity, AutoProbe: true},
	}
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), stale))
	settings, err := GetCapabilitySettings()
	require.NoError(t, err)
	assert.Equal(t, DefaultCapabilitySettings(), settings)

	batch := append(stale, p, p)
	errs := make(chan error, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			errs <- EnsureGeminiCapabilities(t.Context(), batch)
		}()
	}
	close(start)
	for range 2 {
		assert.NoError(t, <-errs)
	}
	settings, err = GetCapabilitySettings()
	require.NoError(t, err)
	assert.True(t, settings.Enabled && settings.ProbesEnabled && settings.GeminiOnly)
	require.NotNil(t, settings.GeminiDefaults)
	assert.True(t, *settings.GeminiDefaults)
	assert.EqualValues(t, 65536, settings.DailyTokens)
	assert.EqualValues(t, 16384, settings.ChannelDailyTokens)
	assert.Equal(t, 24, settings.CooldownHours)
	assert.Equal(t, 3, settings.AnomalyThreshold)
	rows, err := ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, manual, rows[1])
	assert.True(t, rows[0].GeminiDefault)
	assert.Equal(t, "native", rows[0].Identity)
	assert.Positive(t, rows[0].ID)
	require.NoError(t, UpdateCapability(rows[0].ID, func(stored *ChannelCapability) error {
		stored.Locked = true
		stored.ConfigVersion++
		return nil
	}))
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), batch))
	registered, err := GeminiCapabilityRegistrations(t.Context(), []int{1})
	require.NoError(t, err)
	require.Len(t, registered, 1)
	assert.Equal(t, rows[0].ID, registered[0].ID)
	assert.Equal(t, p.RouteHash, registered[0].RouteHash)
	assert.EqualValues(t, 2, registered[0].ConfigVersion)
	assert.True(t, registered[0].GeminiDefault)
	assert.False(t, registered[0].DeletedAt.Valid)
}

func TestCapabilityGeminiSettingsAndOlderClients(t *testing.T) {
	p := setupGeminiCapabilityStore(t)
	settings := DefaultCapabilitySettings()
	settings.Enabled = false
	require.NoError(t, SaveCapabilitySettings(settings))
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p}))
	rows, err := ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	assert.Empty(t, rows)
	// A saved, pre-upgrade configuration with no discovery switch allows
	// local registration but must never acquire a paid probing budget.
	settings.Enabled = true
	settings.CooldownHours = 137
	require.NoError(t, SaveCapabilitySettings(settings))
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p}))
	stored, err := GetCapabilitySettings()
	require.NoError(t, err)
	assert.Equal(t, settings, stored)
	rows, err = ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	_, err = ReserveCapabilityProbe(rows[0].ID, "health_check", 9000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)

	disabled := false
	settings.GeminiDefaults, settings.GeminiOnly = &disabled, true
	require.NoError(t, SaveCapabilitySettings(settings))
	legacy := DefaultCapabilitySettings()
	legacy.CooldownHours = 48
	require.NoError(t, SaveCapabilitySettingsPatch(legacy, true))
	stored, err = GetCapabilitySettings()
	require.NoError(t, err)
	assert.True(t, stored.GeminiOnly)
	require.NotNil(t, stored.GeminiDefaults)
	assert.False(t, *stored.GeminiDefaults)
	assert.Equal(t, 48, stored.CooldownHours)
	p.ChannelID, p.Identity = 4, "additional"
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p}))
	rows, err = ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 1, rows[0].ChannelID)
}

func TestCapabilityGeminiUpgradeRetainsLegacyProfilesAndSettings(t *testing.T) {
	setupCapabilityStore(t)
	type priorSettings struct {
		ID                 int `gorm:"primaryKey;autoIncrement:false"`
		Enabled            bool
		ProbesEnabled      bool
		DailyTokens        int64
		ChannelDailyTokens int64
		CooldownHours      int
		AnomalyThreshold   int
	}
	type priorProfile struct {
		ID             int    `gorm:"primaryKey"`
		Identity       string `gorm:"column:identity_hash;size:64;uniqueIndex"`
		ChannelID      int    `gorm:"index"`
		ConfigVersion  int64
		VerifiedTokens int
		BehaviorData   string `gorm:"type:text"`
	}
	type priorProbe struct {
		ID             int `gorm:"primaryKey"`
		ProfileID      int `gorm:"index"`
		ChannelID      int
		StartedAt      int64 `gorm:"index"`
		FinishedAt     int64
		Result         string `gorm:"size:32"`
		ReservedTokens int
		Tokens         int
	}
	require.NoError(t, DB.Migrator().DropTable(&ChannelCapability{}, &CapabilitySettings{}, &CapabilityProbe{}))
	settingsTable := DB.NamingStrategy.TableName("CapabilitySettings")
	profilesTable := DB.NamingStrategy.TableName("ChannelCapability")
	probesTable := DB.NamingStrategy.TableName("CapabilityProbe")
	require.NoError(t, DB.Table(settingsTable).AutoMigrate(&priorSettings{}))
	require.NoError(t, DB.Table(profilesTable).AutoMigrate(&priorProfile{}))
	require.NoError(t, DB.Table(probesTable).AutoMigrate(&priorProbe{}))
	require.NoError(t, DB.Table(settingsTable).Create(&priorSettings{ID: 1, Enabled: true, CooldownHours: 41}).Error)
	profile := priorProfile{ChannelID: 31, Identity: "before-upgrade", ConfigVersion: 7, VerifiedTokens: 32000, BehaviorData: "history"}
	require.NoError(t, DB.Table(profilesTable).Create(&profile).Error)
	probe := priorProbe{ProfileID: profile.ID, ChannelID: 31, StartedAt: 1700000100, FinishedAt: 1700000110, Result: "ok", ReservedTokens: 34000, Tokens: 32200}
	require.NoError(t, DB.Table(probesTable).Create(&probe).Error)
	for range 2 {
		require.NoError(t, DB.AutoMigrate(&ChannelCapability{}, &CapabilitySettings{}, &CapabilityProbe{}))
	}
	settings, err := GetCapabilitySettings()
	require.NoError(t, err)
	assert.Equal(t, CapabilitySettings{ID: 1, Enabled: true, CooldownHours: 41}, settings)
	stored, err := GetCapability(profile.ID)
	require.NoError(t, err)
	assert.False(t, stored.GeminiDefault)
	assert.Equal(t, profile.Identity, stored.Identity)
	assert.Equal(t, profile.BehaviorData, stored.BehaviorData)
	assert.Equal(t, profile.ConfigVersion, stored.ConfigVersion)
	assert.Equal(t, profile.VerifiedTokens, stored.VerifiedTokens)
	assert.Empty(t, stored.ProtocolData)
	history, err := RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, probe.ProfileID, history[0].ProfileID)
	assert.Equal(t, probe.Result, history[0].Result)
	assert.Empty(t, history[0].UpstreamProtocol)
	assert.Empty(t, history[0].ProbeIngress)
	assert.Empty(t, history[0].ProtocolSource)
	assert.False(t, history[0].DiagnosticOnly)
	total, usage, err := capabilityUsageToday(DB, probe.FinishedAt)
	require.NoError(t, err)
	assert.EqualValues(t, probe.Tokens, total)
	assert.Equal(t, total, usage[31])
}

func TestCapabilityGeminiProbeAdmissionUsesLiveChannel(t *testing.T) {
	p := setupGeminiCapabilityStore(t)
	converted := p
	converted.Protocol, converted.Identity = "chat", "converted"
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p, converted}))
	rows, err := ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 2)
	p, converted = rows[1], rows[0]
	other := ChannelCapability{ChannelID: 3, Identity: "manual", GeminiChannel: true}
	require.NoError(t, CreateCapability(&other))
	_, err = ReserveCapabilityProbe(other.ID, "manual", 9000, 0, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	_, err = ReserveCapabilityProbe(converted.ID, "health_check", 9000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	_, err = ReserveCapabilityProbe(p.ID, "anomaly", 9000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)

	settings, err := GetCapabilitySettings()
	require.NoError(t, err)
	settings.GeminiOnly = false
	require.NoError(t, SaveCapabilitySettings(settings))
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 1).Update("status", common.ChannelStatusAutoDisabled).Error)
	_, err = ReserveCapabilityProbe(p.ID, "health_check", 9000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 1).
		Updates(map[string]any{"type": constant.ChannelTypeOpenAI, "status": common.ChannelStatusEnabled}).Error)
	_, err = ReserveCapabilityProbe(p.ID, "manual", 9000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	total, _, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.Zero(t, total)
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 1).Update("type", constant.ChannelTypeGemini).Error)
	probe, err := ReserveCapabilityProbe(p.ID, "health_check", 9000, 1, 8192)
	require.NoError(t, err)
	probe.Result, probe.Tokens = "ok", 6000
	require.NoError(t, FinishCapabilityProbe(probe, nil))
	_, err = ReserveCapabilityProbe(converted.ID, "manual", 9000, 1, 8192)
	require.NoError(t, err)
}

func TestCapabilityGeminiHealthCheckHonorsManualKeyRestrictions(t *testing.T) {
	p := setupGeminiCapabilityStore(t)
	otherModel, otherChannel := p, p
	otherModel.Identity, otherModel.Model = "different-case", "Gemini-model"
	otherChannel.Identity, otherChannel.ChannelID = "other-channel", 4
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p, otherModel, otherChannel}))
	rows, err := ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 3)
	otherChannel, otherModel, p = rows[0], rows[1], rows[2]
	keyed := ChannelCapability{ChannelID: p.ChannelID, Model: p.Model, Protocol: "chat", Identity: "manual-key", KeyFingerprint: "particular-key"}
	require.NoError(t, CreateCapability(&keyed))
	_, err = ReserveCapabilityProbe(p.ID, "health_check", 8192, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	require.NoError(t, DB.Model(&keyed).UpdateColumn("gemini_default", nil).Error)
	_, err = ReserveCapabilityProbe(p.ID, "health_check", 8192, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	require.NoError(t, DeleteCapability(keyed.ID))
	_, err = ReserveCapabilityProbe(p.ID, "health_check", 8192, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	total, _, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.Zero(t, total)
	_, err = ReserveCapabilityProbe(otherModel.ID, "health_check", 8192, 1, 8192)
	require.NoError(t, err)
	_, err = ReserveCapabilityProbe(otherChannel.ID, "health_check", 8192, 1, 8192)
	require.NoError(t, err)
	_, err = ReserveCapabilityProbe(p.ID, "manual", 8192, 1, 8192)
	require.NoError(t, err)
}

func TestCapabilityGeminiDeletionSurvivesDiscoveryAndManualRecreation(t *testing.T) {
	p := setupGeminiCapabilityStore(t)
	p.BehaviorData, p.Reminder = "sensitive history", "private instruction"
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p}))
	rows, err := ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	initialID := rows[0].ID
	probe, err := ReserveCapabilityProbe(initialID, "health_check", 9000, 1, 8192)
	require.NoError(t, err)
	probe.Result = "timeout"
	require.NoError(t, FinishCapabilityProbe(probe, nil))
	require.NoError(t, DeleteCapability(initialID))
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p}))
	rows, err = ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	assert.Empty(t, rows)
	histories, err := CapabilityHistories(t.Context(), []int{initialID})
	require.NoError(t, err)
	assert.Empty(t, histories)
	_, err = GetCapability(initialID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	called := false
	err = UpdateCapability(initialID, func(_ *ChannelCapability) error {
		called = true
		return nil
	})
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.False(t, called)
	_, err = ReserveCapabilityProbe(initialID, "manual", 9000, 1, 8192)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	registered, err := GeminiCapabilityRegistrations(t.Context(), []int{1})
	require.NoError(t, err)
	require.Len(t, registered, 1)
	assert.True(t, registered[0].DeletedAt.Valid)
	assert.Equal(t, p.Identity, registered[0].Identity)
	assert.Equal(t, p.Model, registered[0].Model)
	assert.True(t, registered[0].GeminiDefault)
	var marker ChannelCapability
	require.NoError(t, DB.Unscoped().First(&marker, initialID).Error)
	assert.Empty(t, marker.Reminder)
	assert.Empty(t, marker.BehaviorData)
	require.NoError(t, CreateCapability(&p))
	assert.NotEqual(t, initialID, p.ID)
	_, err = ReserveCapabilityProbe(p.ID, "manual", 9000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityCooldown)
	require.NoError(t, DeleteCapability(p.ID))
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p}))
	registered, err = GeminiCapabilityRegistrations(t.Context(), []int{p.ChannelID})
	require.NoError(t, err)
	require.Len(t, registered, 1)
	assert.True(t, registered[0].DeletedAt.Valid)
	assert.Equal(t, p.Model, registered[0].Model)
	assert.False(t, registered[0].GeminiDefault)
	rows, err = ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	assert.Empty(t, rows)
	total, _, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.EqualValues(t, 9000, total)
}

func TestCapabilityGeminiRegistrationLimitExcludesManualAndDeleted(t *testing.T) {
	p := setupGeminiCapabilityStore(t)
	seed := make([]ChannelCapability, MaxGeminiDefaultProfiles-1)
	for i := range seed {
		seed[i] = ChannelCapability{Identity: strconv.Itoa(i), ChannelID: 4, GeminiDefault: true}
	}
	require.NoError(t, DB.Select("identity_hash", "channel_id", "gemini_default").CreateInBatches(&seed, 200).Error)
	manual := ChannelCapability{Identity: "manual", ChannelID: 4}
	require.NoError(t, CreateCapability(&manual))
	next := p
	next.Identity = "next"
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p, next}))
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{next}))
	require.NoError(t, CreateCapability(&ChannelCapability{Identity: "manual-at-limit", ChannelID: 4}))
	rows, err := GeminiCapabilityRegistrations(t.Context(), []int{1})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, p.Identity, rows[0].Identity)
	require.NoError(t, DeleteCapability(rows[0].ID))
	require.NoError(t, EnsureGeminiCapabilities(t.Context(), []ChannelCapability{p, next}))
	rows, err = GeminiCapabilityRegistrations(t.Context(), []int{1})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	active := []string{}
	for _, row := range rows {
		if !row.DeletedAt.Valid {
			active = append(active, row.Identity)
		}
	}
	assert.Equal(t, []string{next.Identity}, active)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, EnsureGeminiCapabilities(ctx, []ChannelCapability{next}), context.Canceled)
}
