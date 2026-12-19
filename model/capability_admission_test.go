package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityProbeConcurrentUpstreamReservationsAndSettlement(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 100000, ChannelDailyTokens: 50000, CooldownHours: 24,
	}))
	profiles := []ChannelCapability{
		{ChannelID: 5, Model: "alias", Identity: "chat", Protocol: "chat", UpstreamModel: "m", RouteHash: "r", AutoProbe: true, ProbeTarget: 8192},
		{ChannelID: 5, Model: "m", Identity: "responses", Protocol: "responses", UpstreamModel: "m-thinking-8192", RouteHash: "r", AutoProbe: true, ProbeTarget: 8192},
	}
	require.NoError(t, DB.Create(&profiles).Error)
	const key = "abcdef0123456789abcdef01"
	type result struct {
		probe CapabilityProbe
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, p := range profiles {
		go func() {
			<-start
			probe, err := ReserveCapabilityProbeWithProtocol(t.Context(), p.ID, "initial", 10000, 0, 8192,
				"", CapabilityProbeRoute{Protocol: "chat", Ingress: "chat", Source: "relay", KeyFingerprint: key, UpstreamModel: "m", DiagnosticOnly: p.Protocol != "chat"})
			results <- result{probe, err}
		}()
	}
	close(start)
	winner, other := <-results, <-results
	if winner.err != nil {
		winner, other = other, winner
	}
	require.NoError(t, winner.err)
	require.ErrorIs(t, other.err, ErrCapabilityRunning)
	peer := profiles[0]
	if peer.ID == winner.probe.ProfileID {
		peer = profiles[1]
	}
	// A manual request cannot start another upstream job in parallel,
	// even if it specifies a different sample size.
	_, err := ReserveCapabilityProbeWithProtocol(t.Context(), peer.ID, "manual", 5200, 0, 4096,
		"", CapabilityProbeRoute{Protocol: "chat", Ingress: "chat", Source: "relay", KeyFingerprint: key, UpstreamModel: "m"})
	require.ErrorIs(t, err, ErrCapabilityRunning)
	winner.probe.Result = "timeout"
	settle := make(chan struct{})
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			<-settle
			errs <- FinishCapabilityProbe(winner.probe, nil)
		}()
	}
	close(settle)
	a, b := <-errs, <-errs
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.ErrorIs(t, b, ErrCapabilityChanged)
	stored, err := GetCapability(winner.probe.ProfileID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, stored.ProbeCount)
	assert.EqualValues(t, 10000, stored.ProbeTokens)
	_, err = ReserveCapabilityProbeWithProtocol(t.Context(), peer.ID, "initial", 10000, 0, 8192,
		"", CapabilityProbeRoute{Protocol: "chat", Ingress: "chat", Source: "relay", KeyFingerprint: key, UpstreamModel: "m"})
	require.ErrorIs(t, err, ErrCapabilityCooldown)
	total, usage, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.EqualValues(t, 10000, total)
	assert.Equal(t, total, usage[5])
	history, err := RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "timeout", history[0].Result)
	encoded, err := common.Marshal(history)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), key)
	assert.NotContains(t, string(encoded), history[0].UpstreamHash)
	// An explicit manual probe on the other profile is allowed once the
	// lease is settled. The original profile still observes its cooldown.
	_, err = ReserveCapabilityProbeWithProtocol(t.Context(), peer.ID, "manual", 10000, 0, 8192,
		"", CapabilityProbeRoute{Protocol: "chat", Ingress: "chat", Source: "relay", KeyFingerprint: key, UpstreamModel: "m"})
	require.NoError(t, err)
}

func TestCapabilityUpstreamCooldownScopesAutomaticSamples(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 100000, ChannelDailyTokens: 50000, CooldownHours: 24,
	}))
	const key = "abcdef0123456789abcdef01"
	p := ChannelCapability{ChannelID: 5, Identity: "chat", Protocol: "chat", UpstreamModel: "m", RouteHash: "r", ProbeTarget: 8192}
	require.NoError(t, CreateCapability(&p))
	first, err := ReserveCapabilityProbeWithProtocol(t.Context(), p.ID, "manual", 10000, 0, 8192, "", CapabilityProbeRoute{Protocol: "chat", Ingress: "chat", Source: "relay", KeyFingerprint: key, UpstreamModel: "m"})
	require.NoError(t, err)
	first.Result, first.Tokens = "ok", 9000
	require.NoError(t, FinishCapabilityProbe(first, nil))
	for _, tc := range []struct {
		binding, protocol, key string
		target                 int
	}{
		{"same", "chat", key, 8192},
		{"other size", "chat", key, 4096},
		{"other protocol", "responses", key, 8192},
		{"other credential", "chat", "0123456789abcdef01234567", 8192},
	} {
		peer := ChannelCapability{ChannelID: 5, Identity: tc.binding, Protocol: "responses", UpstreamModel: "m", RouteHash: "r", AutoProbe: true, ProbeTarget: tc.target}
		require.NoError(t, CreateCapability(&peer))
		probe, err := ReserveCapabilityProbeWithProtocol(t.Context(), peer.ID, "initial", 10000, 0, tc.target, "", CapabilityProbeRoute{Protocol: tc.protocol, Ingress: "responses", Source: "relay", KeyFingerprint: tc.key})
		if tc.binding == "same" {
			require.ErrorIs(t, err, ErrCapabilityCooldown)
			continue
		}
		require.NoError(t, err, tc.binding)
		probe.Result = "ok"
		require.NoError(t, FinishCapabilityProbe(probe, nil))
	}
}

func TestCapabilityProbeRechecksPassiveEvidenceBeforeSpending(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 50000, ChannelDailyTokens: 50000,
	}))
	p := ChannelCapability{
		ChannelID: 12, Identity: "pending", AutoProbe: true, ConfigVersion: 5, ProbeTarget: 16384,
		State: "pending", LastResult: "ok", LastAnomalyAt: GetDBTimestamp(), SuspectTokens: 8192,
	}
	require.NoError(t, CreateCapability(&p))
	// Passive evidence can change during preflight without a version bump.
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		current.SuspectTokens = 4096
		return nil
	}))
	_, err := ReserveCapabilityProbe(p.ID, "anomaly", 10000, p.ConfigVersion, 8192)
	require.ErrorIs(t, err, ErrCapabilityChanged)
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		current.State, current.SuspectTokens = "normal", 0
		return nil
	}))
	_, err = ReserveCapabilityProbe(p.ID, "anomaly", 5000, p.ConfigVersion, 4096)
	require.ErrorIs(t, err, ErrCapabilityChanged)
	_, err = ReserveCapabilityProbe(p.ID, "recovery", 5000, p.ConfigVersion, 4096)
	require.ErrorIs(t, err, ErrCapabilityChanged)
	total, _, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.Zero(t, total)
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		current.State, current.FailedTokens = "recovery", 4096
		current.LastObservedAt = p.LastAnomalyAt
		current.VerifiedTokens = 2048
		return nil
	}))
	probe, err := ReserveCapabilityProbe(p.ID, "recovery", 5000, p.ConfigVersion, 4096)
	require.NoError(t, err)
	probe.Result = "timeout"
	require.NoError(t, FinishCapabilityProbe(probe, nil))
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		// An unrelated short success does not establish recovery.
		current.LastObservedAt = current.LastProbeAt + 1
		return nil
	}))
	_, err = ReserveCapabilityProbe(p.ID, "recovery", 5000, p.ConfigVersion, 4096)
	require.ErrorIs(t, err, ErrCapabilityChanged)
}

func TestCapabilityPendingAnomalyCannotReplayAfterTimeout(t *testing.T) {
	setupCapabilityStore(t)
	settings := CapabilitySettings{Enabled: true, ProbesEnabled: true, DailyTokens: 50000, ChannelDailyTokens: 50000}
	require.NoError(t, SaveCapabilitySettings(settings))
	p := ChannelCapability{
		ChannelID: 12, Identity: "pending", AutoProbe: true, ProbeTarget: 16384,
		State: "pending", LastResult: "ok", LastAnomalyAt: GetDBTimestamp(), SuspectTokens: 8192,
	}
	require.NoError(t, CreateCapability(&p))
	probe, err := ReserveCapabilityProbe(p.ID, "anomaly", 10000, 0, 8192)
	require.NoError(t, err)
	probe.Result = "timeout"
	require.NoError(t, FinishCapabilityProbe(probe, nil))
	current, err := GetCapability(p.ID)
	require.NoError(t, err)
	assert.Empty(t, current.AutomaticProbeReason(settings, current.LastProbeAt+3600, true))
	_, err = ReserveCapabilityProbe(p.ID, "anomaly", 10000, 0, 8192)
	require.ErrorIs(t, err, ErrCapabilityChanged)
	current.FailedTokens = 8192
	assert.Empty(t, current.AutomaticProbeReason(settings, current.LastProbeAt+3600, true))
	current.LastAnomalyAt = current.LastProbeAt + 1
	assert.Equal(t, "anomaly", current.AutomaticProbeReason(settings, current.LastProbeAt+3600, false))
}

func TestCapabilityRebindDuringProbePreservesNewRouteEligibility(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 50000, ChannelDailyTokens: 50000, CooldownHours: 24,
	}))
	p := ChannelCapability{ChannelID: 12, Identity: "rebind", AutoProbe: true, RouteHash: "old"}
	require.NoError(t, CreateCapability(&p))
	probe, err := ReserveCapabilityProbe(p.ID, "initial", 10000, 0, 8192)
	require.NoError(t, err)
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		current.RouteHash, current.LastResult = "new", ""
		current.ConfigVersion++
		return nil
	}))
	probe.Result, probe.Tokens = "ok", 8800
	require.NoError(t, FinishCapabilityProbe(probe, func(current *ChannelCapability) {
		current.VerifiedTokens = probe.Target
	}))
	stored, err := GetCapability(p.ID)
	require.NoError(t, err)
	assert.True(t, stored.NeedsInitialProbe())
	assert.Empty(t, stored.LastResult)
	assert.Zero(t, stored.VerifiedTokens)
	assert.EqualValues(t, 8800, stored.ProbeTokens)
	history, err := RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, "changed", history[0].Result)
	_, err = ReserveCapabilityProbe(p.ID, "initial", 10000, stored.ConfigVersion, 8192)
	require.ErrorIs(t, err, ErrCapabilityCooldown)
}

func TestCapabilityOrphanedFirstProbeCannotSpendAgainAutomatically(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 50000, ChannelDailyTokens: 50000,
	}))
	p := ChannelCapability{ChannelID: 12, Identity: "orphan", RouteHash: "old", AutoProbe: true, InitialProbeMode: "health_check"}
	require.NoError(t, CreateCapability(&p))
	first, err := ReserveCapabilityProbe(p.ID, "health_check", 10000, 0, 8192)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&p).Update("running_until", GetDBTimestamp()-1).Error)
	stored, err := GetCapability(p.ID)
	require.NoError(t, err)
	assert.False(t, stored.NeedsInitialProbe())
	_, err = ReserveCapabilityProbe(p.ID, "health_check", 10000, 0, 8192)
	require.ErrorIs(t, err, ErrCapabilityChanged)
	manual, err := ReserveCapabilityProbe(p.ID, "manual", 6000, 0, 4096)
	require.NoError(t, err)
	require.ErrorIs(t, FinishCapabilityProbe(first, nil), ErrCapabilityChanged)
	require.NoError(t, DB.Model(&p).Update("running_until", GetDBTimestamp()-1).Error)
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		current.RouteHash = "new"
		current.ConfigVersion++
		return nil
	}))
	_, err = ReserveCapabilityProbe(p.ID, "health_check", 10000, 1, 8192)
	require.NoError(t, err)
	require.ErrorIs(t, FinishCapabilityProbe(manual, nil), ErrCapabilityChanged)
	total, _, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.EqualValues(t, 26000, total)
}

func TestCapabilityKnownUpstreamSkipsAutomaticSiblingButAllowsDispute(t *testing.T) {
	setupCapabilityStore(t)
	require.NoError(t, SaveCapabilitySettings(CapabilitySettings{
		Enabled: true, ProbesEnabled: true, DailyTokens: 65536, ChannelDailyTokens: 32768, CooldownHours: 24,
	}))
	p := ChannelCapability{ChannelID: 5, Identity: "native", Protocol: "gemini", UpstreamModel: "m", RouteHash: "route", AutoProbe: true, ProbeTarget: 8192}
	require.NoError(t, CreateCapability(&p))
	route := CapabilityProbeRoute{Protocol: "gemini", Ingress: "gemini", Source: "relay", KeyFingerprint: "credential", UpstreamModel: "m"}
	probe, err := ReserveCapabilityProbeWithProtocol(t.Context(), p.ID, "initial", 12000, 0, 8192, "", route)
	require.NoError(t, err)
	probe.Result = "ok"
	require.NoError(t, FinishCapabilityProbe(probe, nil))
	past := GetDBTimestamp() - 2*86400
	require.NoError(t, DB.Model(&probe).Updates(map[string]any{"started_at": past, "finished_at": past + 1}).Error)
	other := ChannelCapability{ChannelID: 5, Identity: "conversion", Protocol: "chat", UpstreamModel: "m", RouteHash: "route", AutoProbe: true, ProbeTarget: 8192}
	require.NoError(t, CreateCapability(&other))
	route.Ingress = "chat"
	_, err = ReserveCapabilityProbeWithProtocol(t.Context(), other.ID, "initial", 12000, 0, 8192, "", route)
	require.ErrorIs(t, err, ErrCapabilityCooldown, "same resolved upstream already passed this sample")
	now := GetDBTimestamp()
	require.NoError(t, UpdateCapability(other.ID, func(profile *ChannelCapability) error {
		profile.State, profile.LastAnomalyAt, profile.SuspectTokens = "pending", now, 8192
		return nil
	}))
	_, err = ReserveCapabilityProbeWithProtocol(t.Context(), other.ID, "anomaly", 12000, 0, 8192, "", route)
	require.NoError(t, err, "fresh conflicting evidence should allow an authorized retest")
}

func TestCapabilityLegacyManagedHealthProbeRequiresNewDemand(t *testing.T) {
	setupCapabilityStore(t)
	managed := ChannelCapability{ChannelID: 7, Identity: "managed", Protocol: "gemini", Strategy: "monitor", GeminiDefault: true,
		InitialProbeMode: "health_check", AutoProbe: true, ProbeTarget: 8192, VerifiedTokens: 8192, ObservedTokens: 22000, LastResult: "ok"}
	manual := managed
	manual.GeminiDefault, manual.Identity = false, "manual"
	require.NoError(t, CreateCapability(&managed))
	require.NoError(t, CreateCapability(&manual))
	for _, row := range []ChannelCapability{managed, manual} {
		saved, err := GetCapability(row.ID)
		require.NoError(t, err)
		assert.False(t, saved.NeedsHealthProbe(GetDBTimestamp()), "old traffic cannot authorize bulk retesting")
		saved.DemandTokens = 11007
		assert.Equal(t, row.GeminiDefault, saved.NeedsHealthProbe(GetDBTimestamp()))
		assert.Zero(t, saved.ReliableTokens, "do not attribute legacy observations to a guessed wire")
		if row.GeminiDefault {
			assert.Greater(t, saved.CapabilityProbeTarget("health_check"), saved.VerifiedTokens)
		} else {
			assert.Equal(t, row.ProbeTarget, saved.ProbeTarget)
			assert.Equal(t, "monitor", saved.Strategy)
		}
	}
}

func TestAutomaticCapabilityGrowthRequiresExactRecentControl(t *testing.T) {
	setupCapabilityStore(t)
	settings := CapabilitySettings{Enabled: true, ProbesEnabled: true, DailyTokens: 15000, ChannelDailyTokens: 15000, CooldownHours: 24}
	require.NoError(t, SaveCapabilitySettings(settings))
	p := ChannelCapability{Identity: "control", ChannelID: 7, Model: "alias", UpstreamModel: "mapped", RouteHash: "route", Protocol: "gemini", ConfigVersion: 3, AutoProbe: true, InitialProbeMode: "health_check", ProbeTarget: 11264}
	require.NoError(t, CreateCapability(&p))
	route := CapabilityProbeRoute{Protocol: "gemini", Ingress: "gemini", Source: "health_check", UpstreamModel: "mapped", KeyFingerprint: "key1", ControlTokens: 900}
	first, err := ReserveCapabilityProbeWithProtocol(t.Context(), p.ID, "health_check", 11400, 3, 8192, "", route)
	require.NoError(t, err)
	first.Result, first.Instruction, first.Head, first.Middle, first.Tail = "ok", true, true, true, true
	require.NoError(t, FinishCapabilityProbe(first, func(current *ChannelCapability) {
		current.State, current.ProbeProtocol, current.ProbeStep, current.ReliableTokens, current.DemandTokens = "normal", "gemini", 11264, 8192, 11000
	}))
	// Only the larger sample would fit today. Without an exact control the
	// complete pair must remain budgeted and no reservation may be made.
	for _, tc := range []struct {
		name, key, upstream string
		days                int64
		version             int64
		diagnostic          bool
	}{
		{"different credential", "key2", "mapped", 2, 3, false},
		{"different resolved model", "key1", "other", 2, 3, false},
		{"expired", "key1", "mapped", 31, 3, false},
		{"superseded version", "key1", "mapped", 2, 4, false},
		{"previous diagnostic", "key1", "mapped", 2, 3, true},
		{"same path", "key1", "mapped", 2, 3, false},
	} {
		past := GetDBTimestamp() - tc.days*86400
		require.NoError(t, DB.Model(&first).Updates(map[string]any{"started_at": past, "finished_at": past + 1, "diagnostic_only": tc.diagnostic}).Error)
		require.NoError(t, DB.Model(&p).Updates(map[string]any{"last_probe_at": past, "config_version": tc.version}).Error)
		route.KeyFingerprint, route.UpstreamModel = tc.key, tc.upstream
		_, err = ReserveCapabilityProbeWithProtocol(t.Context(), p.ID, "health_check", 15400, tc.version, 11264, "", route)
		if tc.name != "same path" {
			require.ErrorIs(t, err, ErrCapabilityBudget, tc.name)
			continue
		}
		require.NoError(t, err)
	}
	total, usage, err := CapabilityUsageToday()
	require.NoError(t, err)
	assert.EqualValues(t, 14500, total)
	assert.Equal(t, total, usage[p.ChannelID])
}
