package model

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupCapabilityStore(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "capabilities.sqlite")), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(4)
	oldDB, oldDialect := DB, common.MainDatabaseType()
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		DB = oldDB
		common.SetMainDatabaseType(oldDialect)
		require.NoError(t, conn.Close())
	})
	require.NoError(t, db.AutoMigrate(&ChannelCapability{}, &CapabilitySettings{}, &CapabilityProbe{}))
}

func TestCapabilityProbePermissionsAndIdentity(t *testing.T) {
	setupCapabilityStore(t)
	settings, err := GetCapabilitySettings()
	require.NoError(t, err)
	assert.True(t, settings.Enabled)
	assert.False(t, settings.ProbesEnabled)
	profile := ChannelCapability{ChannelID: 12, Identity: "claude", ConfigVersion: 1, ProbeTarget: 4096}
	require.NoError(t, CreateCapability(&profile))
	require.ErrorIs(t, CreateCapability(&ChannelCapability{ChannelID: 12, Identity: "claude"}), ErrCapabilityDuplicate)

	_, err = ReserveCapabilityProbe(profile.ID, "manual", 4096, 1, 3000)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	settings.ProbesEnabled = true
	require.NoError(t, SaveCapabilitySettings(settings))
	_, err = ReserveCapabilityProbe(profile.ID, "manual", 4096, 1, 3000)
	require.ErrorIs(t, err, ErrCapabilityBudget)

	settings.DailyTokens, settings.ChannelDailyTokens = 10000, 8000
	require.NoError(t, SaveCapabilitySettings(settings))
	_, err = ReserveCapabilityProbe(profile.ID, "initial", 4096, 1, 3000)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	_, err = ReserveCapabilityProbe(profile.ID, "manual", 4096, 0, 3000)
	require.ErrorIs(t, err, ErrCapabilityChanged)
	_, err = ReserveCapabilityProbe(profile.ID, "manual", -1, 1, 3000)
	require.ErrorIs(t, err, ErrCapabilityBudget)
	require.NoError(t, UpdateCapability(profile.ID, func(p *ChannelCapability) error {
		p.Locked = true
		return nil
	}))
	_, err = ReserveCapabilityProbe(profile.ID, "manual", 4096, 1, 3000)
	require.ErrorIs(t, err, ErrCapabilityLocked)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{}))
	settings, err = GetCapabilitySettings()
	require.NoError(t, err)
	assert.False(t, settings.Enabled)
	assert.Zero(t, settings.DailyTokens)
	probes, err := RecentCapabilityProbes()
	require.NoError(t, err)
	assert.Empty(t, probes)
}

func TestCapabilityProbeBudgetPersistsAfterDelete(t *testing.T) {
	setupCapabilityStore(t)
	settings := CapabilitySettings{Enabled: true, ProbesEnabled: true, DailyTokens: 10000, ChannelDailyTokens: 6000, CooldownHours: 24}
	require.NoError(t, SaveCapabilitySettings(settings))
	first := ChannelCapability{ChannelID: 12, Identity: "claude", AutoProbe: true}
	require.NoError(t, CreateCapability(&first))
	run, err := ReserveCapabilityProbe(first.ID, "initial", 4800, 0, 3200)
	require.NoError(t, err)
	history, err := RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "running", history[0].Result)
	assert.Equal(t, 3200, history[0].Target)
	_, err = ReserveCapabilityProbe(first.ID, "manual", 1000, 0, 700)
	require.ErrorIs(t, err, ErrCapabilityRunning)
	require.ErrorIs(t, DeleteCapability(first.ID), ErrCapabilityRunning)
	total, byChannel, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.Equal(t, int64(4800), total)
	assert.Equal(t, map[int]int64{12: 4800}, byChannel)

	// A failed request may have cost tokens even if usage never arrived.
	run.Result = "timeout"
	require.NoError(t, FinishCapabilityProbe(run, nil))
	require.NoError(t, DeleteCapability(first.ID))
	recreated := ChannelCapability{ChannelID: 12, Identity: "claude"}
	require.NoError(t, CreateCapability(&recreated))
	_, err = ReserveCapabilityProbe(recreated.ID, "manual", 1000, 0, 700)
	require.ErrorIs(t, err, ErrCapabilityCooldown)

	otherModel := ChannelCapability{ChannelID: 12, Identity: "gpt"}
	require.NoError(t, CreateCapability(&otherModel))
	_, err = ReserveCapabilityProbe(otherModel.ID, "manual", 1201, 0, 900)
	require.ErrorIs(t, err, ErrCapabilityBudget)
	second := ChannelCapability{ChannelID: 14, Identity: "gemini"}
	require.NoError(t, CreateCapability(&second))
	_, err = ReserveCapabilityProbe(second.ID, "manual", 5201, 0, 3800)
	require.ErrorIs(t, err, ErrCapabilityBudget)
	_, err = ReserveCapabilityProbe(second.ID, "manual", 5200, 0, 3800)
	require.NoError(t, err)
	total, byChannel, err = CapabilityUsageToday()
	require.NoError(t, err)
	assert.Equal(t, int64(10000), total)
	assert.Equal(t, map[int]int64{12: 4800, 14: 5200}, byChannel)
	global, channel, err := CapabilityProbeUsage(t.Context(), first.ChannelID)
	require.NoError(t, err)
	assert.Equal(t, total, global)
	assert.Equal(t, byChannel[first.ChannelID], channel)
}

func TestCapabilityProbeCommitPreservesSamplesAndChargesActual(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 5000, ChannelDailyTokens: 5000,
	}))
	profile := ChannelCapability{ChannelID: 15, Identity: "chat", AutoProbe: true, ConfigVersion: 1}
	require.NoError(t, CreateCapability(&profile))
	probe, err := ReserveCapabilityProbe(profile.ID, "initial", 5000, 1, 3700)
	require.NoError(t, err)
	require.NoError(t, UpdateCapability(profile.ID, func(p *ChannelCapability) error {
		p.Samples++
		return nil
	}))
	probe.Tokens, probe.Instruction, probe.Head, probe.Result = 3900, true, true, "passed"
	require.NoError(t, FinishCapabilityProbe(probe, func(p *ChannelCapability) {
		p.VerifiedTokens = probe.Target
	}))
	require.ErrorIs(t, FinishCapabilityProbe(probe, nil), ErrCapabilityChanged)
	loaded, err := GetCapability(profile.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), loaded.Samples)
	assert.Equal(t, int64(1), loaded.ProbeCount)
	assert.Equal(t, int64(3900), loaded.ProbeTokens)
	assert.Equal(t, 3700, loaded.VerifiedTokens)
	assert.Equal(t, "passed", loaded.LastResult)
	assert.Zero(t, loaded.RunningUntil)
	history, err := RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.True(t, history[0].Head)
	assert.True(t, history[0].Instruction)
	assert.Equal(t, 3900, history[0].Tokens)
	assert.Equal(t, 3700, history[0].Target)
	assert.Positive(t, history[0].FinishedAt)

	next, err := ReserveCapabilityProbe(profile.ID, "manual", 1100, 1, 800)
	require.NoError(t, err)
	require.NoError(t, UpdateCapability(profile.ID, func(p *ChannelCapability) error {
		p.AutoProbe = false
		p.ConfigVersion++
		return nil
	}))
	next.Result = "failed"
	require.NoError(t, FinishCapabilityProbe(next, func(p *ChannelCapability) {
		p.VerifiedTokens = 0
	}))
	loaded, err = GetCapability(profile.ID)
	require.NoError(t, err)
	assert.False(t, loaded.AutoProbe)
	assert.Equal(t, 3700, loaded.VerifiedTokens)
	assert.Equal(t, "changed", loaded.LastResult)
	assert.Equal(t, int64(5000), loaded.ProbeTokens)
}

func TestCapabilityProbeExpiredWorkerCannotClearNewLease(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 10000, ChannelDailyTokens: 10000,
	}))
	profile := ChannelCapability{ChannelID: 2, Identity: "chat"}
	require.NoError(t, CreateCapability(&profile))
	old, err := ReserveCapabilityProbe(profile.ID, "manual", 5000, 0, 3700)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&profile).Update("running_until", GetDBTimestamp()-1).Error)
	current, err := ReserveCapabilityProbe(profile.ID, "manual", 5000, 0, 3700)
	require.NoError(t, err)
	old.Tokens = 100
	require.ErrorIs(t, FinishCapabilityProbe(old, nil), ErrCapabilityChanged)
	current.Result = "timeout"
	require.NoError(t, FinishCapabilityProbe(current, nil))
	total, _, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.Equal(t, int64(10000), total)
}

func TestCapabilityBudgetResetsAtUTCMidnight(t *testing.T) {
	setupCapabilityStore(t)
	midnight := int64(86400 * 20000)
	require.NoError(t, DB.Create(&[]CapabilityProbe{
		{ChannelID: 2, StartedAt: midnight - 1, ReservedTokens: 6000},
		{ChannelID: 2, StartedAt: midnight, ReservedTokens: 2000},
		{ChannelID: 2, StartedAt: midnight + 1, ReservedTokens: 3000, Tokens: 3200, FinishedAt: midnight + 5},
	}).Error)
	total, byChannel, err := capabilityUsageToday(DB, midnight+10)
	require.NoError(t, err)
	assert.Equal(t, int64(5200), total)
	assert.Equal(t, map[int]int64{2: 5200}, byChannel)
}

func TestCapabilityProbeConcurrentReservations(t *testing.T) {
	for _, tc := range []struct {
		name            string
		peer            ChannelCapability
		global, channel int64
		wantErr         error
	}{
		{"same profile", ChannelCapability{}, 10000, 10000, ErrCapabilityRunning},
		{"same channel", ChannelCapability{ChannelID: 1, Identity: "two"}, 10000, 5000, ErrCapabilityBudget},
		{"global", ChannelCapability{ChannelID: 2, Identity: "two"}, 5000, 5000, ErrCapabilityBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupCapabilityStore(t)
			require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
				Enabled: true, ProbesEnabled: true, DailyTokens: tc.global, ChannelDailyTokens: tc.channel,
			}))
			first := ChannelCapability{ChannelID: 1, Identity: "one"}
			require.NoError(t, CreateCapability(&first))
			peerID := first.ID
			if tc.peer.ChannelID != 0 {
				require.NoError(t, CreateCapability(&tc.peer))
				peerID = tc.peer.ID
			}
			start := make(chan struct{})
			errs := make(chan error, 2)
			for _, id := range []int{first.ID, peerID} {
				go func() {
					<-start
					_, err := ReserveCapabilityProbe(id, "manual", 3000, 0, 2100)
					errs <- err
				}()
			}
			close(start)
			a, b := <-errs, <-errs
			if a != nil {
				a, b = b, a
			}
			require.NoError(t, a)
			require.ErrorIs(t, b, tc.wantErr)
			total, _, err := CapabilityUsageToday()
			require.NoError(t, err)
			assert.EqualValues(t, 3000, total)
			history, err := RecentCapabilityProbes()
			require.NoError(t, err)
			require.Len(t, history, 1)
		})
	}
}

func TestCapabilityConcurrentObservationsSurviveProfileEdit(t *testing.T) {
	setupCapabilityStore(t)
	profile := ChannelCapability{ChannelID: 1, Identity: "one", ConfigVersion: 1}
	require.NoError(t, CreateCapability(&profile))
	edits := []func(*ChannelCapability) error{
		func(p *ChannelCapability) error {
			p.Samples++
			return nil
		},
		func(p *ChannelCapability) error {
			p.ConfigVersion++
			p.Strategy = "monitor"
			return nil
		},
		func(p *ChannelCapability) error {
			p.Samples++
			p.Anomalies++
			return nil
		},
	}
	start := make(chan struct{})
	results := make(chan error, len(edits))
	for _, edit := range edits {
		go func() {
			<-start
			results <- UpdateCapability(profile.ID, edit)
		}()
	}
	close(start)
	for range edits {
		assert.NoError(t, <-results)
	}
	loaded, err := GetCapability(profile.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), loaded.ConfigVersion)
	assert.Equal(t, "monitor", loaded.Strategy)
	assert.Equal(t, int64(2), loaded.Samples)
	assert.Equal(t, int64(1), loaded.Anomalies)
}

func TestCapabilityBehaviorReservationRequiresNewConsentAndEvidence(t *testing.T) {
	setupCapabilityStore(t)
	settings := DefaultCapabilitySettings()
	settings.ProbesEnabled = true
	settings.DailyTokens, settings.ChannelDailyTokens = 30000, 15000
	require.NoError(t, SaveCapabilitySettings(settings))
	now := GetDBTimestamp()
	profile := ChannelCapability{ChannelID: 4, Identity: "behavior", ConfigVersion: 1,
		AutoProbe: true, BehaviorMode: "auto", ProbeTarget: 16384, BehaviorPendingAt: now, BehaviorTarget: 8192}
	require.NoError(t, CreateCapability(&profile))
	_, err := ReserveCapabilityProbe(profile.ID, "behavior", 12000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled, "initial/capacity consent does not authorize behavior rechecks")
	require.NoError(t, UpdateCapability(profile.ID, func(p *ChannelCapability) error {
		p.AutoProbe, p.BehaviorRetest = false, true
		return nil
	}))
	_, err = ReserveCapabilityProbe(profile.ID, "behavior", 12000, 1, 10240)
	require.ErrorIs(t, err, ErrCapabilityDisabled, "only the disputed band is eligible")
	_, err = ReserveCapabilityProbe(profile.ID, "behavior", 16000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityBudget)
	total, _, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.Zero(t, total)
	probe, err := ReserveCapabilityProbe(profile.ID, "behavior", 12000, 1, 8192)
	require.NoError(t, err)
	assert.Equal(t, "behavior", probe.Reason)
	assert.Equal(t, 8192, probe.Target)
	saved, err := GetCapability(profile.ID)
	require.NoError(t, err)
	assert.Zero(t, saved.BehaviorTarget, "reservation consumes the pending alert")
	assert.Zero(t, saved.BehaviorPendingAt)
	assert.False(t, saved.CanRetestBehavior(now+86400))
}

func TestCapabilityPolicyRefreshAndObservationCancellation(t *testing.T) {
	setupCapabilityStore(t)
	profile := ChannelCapability{ChannelID: 10, Identity: "bound", Reminder: "Use concise answers",
		BehaviorData: "private history", State: "normal", VerifiedTokens: 8192, ConfigVersion: 3}
	require.NoError(t, CreateCapability(&profile))
	policies, err := ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Empty(t, policies[0].BehaviorData)
	assert.Equal(t, profile.Reminder, policies[0].Reminder)
	assert.Equal(t, profile.VerifiedTokens, policies[0].VerifiedTokens)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = UpdateCapabilityContext(ctx, profile.ID, func(p *ChannelCapability) error {
		p.Samples++
		p.BehaviorData = "incomplete batch"
		cancel()
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	_, err = ListCapabilityPolicies(ctx)
	require.ErrorIs(t, err, context.Canceled)
	_, err = ReserveCapabilityProbeForKey(ctx, profile.ID, "manual", 4096, 3, 3000, "")
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, UpdateCapabilityContext(t.Context(), profile.ID, func(p *ChannelCapability) error {
		p.Samples++
		return nil
	}))
	saved, err := GetCapabilityContext(t.Context(), profile.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, saved.Samples)
	assert.Equal(t, profile.BehaviorData, saved.BehaviorData)
	assert.Equal(t, profile.Reminder, saved.Reminder)

	// Explicitly clearing the history on a rule change must work even when
	// ordinary observations omit both unchanged large values.
	require.NoError(t, UpdateCapability(profile.ID, func(p *ChannelCapability) error {
		p.Reminder, p.BehaviorData = "", ""
		return nil
	}))
	saved, err = GetCapability(profile.ID)
	require.NoError(t, err)
	assert.Empty(t, saved.Reminder)
	assert.Empty(t, saved.BehaviorData)
}

func TestCapabilityPolicyChannelsReadCompleteSelectedRoutes(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, DB.AutoMigrate(&Channel{}))
	t.Cleanup(func() { require.NoError(t, DB.Migrator().DropTable(&Channel{})) })
	base, override := "https://upstream.invalid", `{"temperature":0}`
	matching := Channel{Name: "match", Key: "fixture-key", Models: "m", BaseURL: &base, ParamOverride: &override}
	require.NoError(t, DB.Create(&matching).Error)
	require.NoError(t, DB.Create(&Channel{Name: "unrelated", Key: "other"}).Error)
	channels, err := CapabilityPolicyChannels(t.Context(), []int{matching.Id})
	require.NoError(t, err)
	require.Len(t, channels, 1)
	assert.Equal(t, matching.Key, channels[0].Key)
	assert.Equal(t, matching.BaseURL, channels[0].BaseURL)
	assert.Equal(t, matching.ParamOverride, channels[0].ParamOverride)
	empty, err := CapabilityPolicyChannels(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestCapabilityInitialProbeChecksCurrentModeAndMeasurements(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 40000, ChannelDailyTokens: 30000,
	}))
	p := ChannelCapability{ChannelID: 7, Identity: "health", ProbeTarget: 8192, ConfigVersion: 1, AutoProbe: true, InitialProbeMode: "health_check"}
	require.NoError(t, CreateCapability(&p))
	_, err := ReserveCapabilityProbe(p.ID, "initial", 11000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	probe, err := ReserveCapabilityProbe(p.ID, "health_check", 11000, 1, 8192)
	require.NoError(t, err)
	probe.Result = "ok"
	require.NoError(t, FinishCapabilityProbe(probe, func(profile *ChannelCapability) {
		profile.VerifiedTokens = probe.Target
	}))
	// A second scheduler may have done its preflight before the first
	// result committed. Even a zero cooldown must not fund a second run.
	_, err = ReserveCapabilityProbe(p.ID, "health_check", 11000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityChanged)
	require.NoError(t, UpdateCapability(p.ID, func(profile *ChannelCapability) error {
		profile.LastResult = ""
		profile.InitialProbeMode = ""
		return nil
	}))
	_, err = ReserveCapabilityProbe(p.ID, "initial", 11000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityChanged, "verified capacity alone suffices to rule out first-run probing")
	_, err = ReserveCapabilityProbe(p.ID, "health_check", 11000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityDisabled)
	total, channel, err := CapabilityProbeUsage(t.Context(), p.ChannelID)
	require.NoError(t, err)
	assert.EqualValues(t, 11000, total)
	assert.Equal(t, total, channel)
}

func TestCapabilityReservationRejectsReplacedBehaviorKey(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 40000, ChannelDailyTokens: 30000,
	}))
	p := ChannelCapability{ChannelID: 3, Identity: "rotating", ConfigVersion: 1, ProbeTarget: 16384,
		BehaviorMode: "auto", BehaviorRetest: true, BehaviorKey: "current-key-fingerprint",
		BehaviorTarget: 8192, BehaviorPendingAt: GetDBTimestamp()}
	require.NoError(t, CreateCapability(&p))
	_, err := ReserveCapabilityProbeForKey(t.Context(), p.ID, "behavior", 11000, 1, 8192, "stale-key-fingerprint")
	require.ErrorIs(t, err, ErrCapabilityChanged)
	_, err = ReserveCapabilityProbe(p.ID, "behavior", 11000, 1, 8192)
	require.ErrorIs(t, err, ErrCapabilityChanged, "an unpinned worker cannot claim keyed evidence")
	probe, err := ReserveCapabilityProbeForKey(t.Context(), p.ID, "behavior", 11000, 1, 8192, p.BehaviorKey)
	require.NoError(t, err)
	assert.Equal(t, 8192, probe.Target)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	probe.Result, probe.Tokens = "ok", 8500
	require.ErrorIs(t, FinishCapabilityProbeContext(ctx, probe, nil), context.Canceled)
	total, _, err := CapabilityProbeUsage(t.Context(), p.ChannelID)
	require.NoError(t, err)
	assert.EqualValues(t, 11000, total, "a canceled settlement cannot free an outstanding reservation")
	require.NoError(t, FinishCapabilityProbeContext(t.Context(), probe, nil))
	total, _, err = CapabilityProbeUsage(t.Context(), p.ChannelID)
	require.NoError(t, err)
	assert.EqualValues(t, 8500, total)
}
