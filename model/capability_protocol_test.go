package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityProtocolEvidenceIsPrivateAndFollowsRoute(t *testing.T) {
	setupCapabilityStore(t)
	p := ChannelCapability{ChannelID: 4, Identity: "original", Model: "m", UpstreamModel: "upstream", Protocol: "chat", RouteHash: "a", ConfigVersion: 1}
	require.NoError(t, common.UnmarshalJsonStr(`{"protocol_data":"injected","ProtocolData":"spoofed"}`, &p))
	require.NoError(t, CreateCapability(&p))
	const data = `[{"ingress":"chat","upstream_protocol":"responses","source":"relay","at":1700000000000}]`
	require.NoError(t, UpdateCapabilityContext(t.Context(), p.ID, func(current *ChannelCapability) error {
		assert.Empty(t, current.ProtocolData)
		current.ProtocolData = data
		return nil
	}))
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		assert.Equal(t, p.ConfigVersion, current.ConfigVersion)
		current.ConfigVersion++
		current.Strategy = "reject"
		return nil
	}))
	require.NoError(t, UpdateCapabilityContext(t.Context(), p.ID, func(current *ChannelCapability) error {
		current.Samples++
		current.BehaviorData = "private behavior"
		return nil
	}))
	rows, err := ListCapabilityPolicies(t.Context())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, data, rows[0].ProtocolData)
	assert.EqualValues(t, 2, rows[0].ConfigVersion)
	encoded, err := common.Marshal(rows[0])
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "protocol_data")
	assert.NotContains(t, string(encoded), "responses")

	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		current.RouteHash = "b"
		current.ConfigVersion++
		return nil
	}))
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		assert.Empty(t, current.ProtocolData)
		current.ProtocolData = data
		return nil
	}))
	require.NoError(t, UpdateCapability(p.ID, func(current *ChannelCapability) error {
		current.UpstreamModel = "different-alias-target"
		current.ConfigVersion++
		return nil
	}))
	stored, err := GetCapability(p.ID)
	require.NoError(t, err)
	assert.Empty(t, stored.ProtocolData)
}

func TestCapabilityProtocolPeersIsolateChannelsNamesAndBindings(t *testing.T) {
	setupCapabilityStore(t)
	profiles := []ChannelCapability{
		{ChannelID: 1, Model: "m", RouteHash: "route", Identity: "base", Protocol: "chat", ProtocolData: `[{"ingress":"chat","upstream_protocol":"responses","source":"relay","at":1700000000000}]`},
		{ChannelID: 1, Model: "m", RouteHash: "route", Identity: "keyed", Protocol: "responses", KeyFingerprint: "0123456789abcdef01234567", ProtocolData: `[{"ingress":"responses","upstream_protocol":"responses","source":"relay","key_fingerprint":"0123456789abcdef01234567","at":1700000000001}]`},
		{ChannelID: 1, Model: "M", RouteHash: "route", Identity: "different-name"},
		{ChannelID: 1, Model: "m", RouteHash: "previous", Identity: "old-route"},
		{ChannelID: 2, Model: "m", RouteHash: "route", Identity: "other-channel"},
		{ChannelID: 1, Model: "m", RouteHash: "route", Identity: "deleted"},
	}
	require.NoError(t, DB.Create(&profiles).Error)
	require.NoError(t, DeleteCapability(profiles[5].ID))
	rows, err := CapabilityProtocolPeers(t.Context(), 1, "m", "route")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for i, peer := range rows {
		assert.Equal(t, profiles[i].ID, peer.ID)
		assert.Equal(t, profiles[i].KeyFingerprint, peer.KeyFingerprint)
		assert.Equal(t, profiles[i].Protocol, peer.Protocol)
		assert.Equal(t, profiles[i].ProtocolData, peer.ProtocolData)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = CapabilityProtocolPeers(ctx, 1, "m", "route")
	require.ErrorIs(t, err, context.Canceled)
}

func TestCapabilityProtocolDiagnosticRetainsHistoryAndCooldown(t *testing.T) {
	setupCapabilityStore(t)
	settings := CapabilitySettings{Enabled: true, ProbesEnabled: true, DailyTokens: 20000, ChannelDailyTokens: 20000, CooldownHours: 24}
	require.NoError(t, SaveCapabilitySettings(settings))
	profile := ChannelCapability{
		ChannelID: 7, Identity: "route", Protocol: "claude", ConfigVersion: 2, AutoProbe: true,
		ProbeTarget: 8192, InitialProbeMode: "health_check",
		ProtocolData: `[{"ingress":"chat","upstream_protocol":"responses","source":"relay","at":1700000000000}]`,
	}
	require.NoError(t, CreateCapability(&profile))
	probe, err := ReserveCapabilityProbeWithProtocol(t.Context(), profile.ID, "health_check", 9000, 2, 8192, "", CapabilityProbeRoute{Protocol: "responses", Ingress: "chat", Source: "relay", DiagnosticOnly: true})
	require.NoError(t, err)
	history, err := RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	assert.Equal(t, probe, history[0])
	assert.Equal(t, "responses", probe.UpstreamProtocol)
	assert.Equal(t, "chat", probe.ProbeIngress)
	assert.Equal(t, "relay", probe.ProtocolSource)
	assert.True(t, probe.DiagnosticOnly)

	// Settlement updates the outcome, never the protocol decision already
	// made at admission. Missing usage keeps the conservative reservation.
	probe.UpstreamProtocol, probe.ProbeIngress, probe.ProtocolSource, probe.DiagnosticOnly = "", "", "", false
	probe.Result = "protocol_unsupported"
	const rejected = `[{"ingress":"chat","upstream_protocol":"responses","source":"probe","at":1700000000100,"unsupported":true}]`
	require.NoError(t, FinishCapabilityProbe(probe, func(p *ChannelCapability) {
		assert.Equal(t, profile.ProtocolData, p.ProtocolData)
		p.ProtocolData = rejected
	}))
	history, err = RecentCapabilityProbes()
	require.NoError(t, err)
	require.Len(t, history, 1)
	raw, err := common.Marshal(history[0])
	require.NoError(t, err)
	var entry map[string]any
	require.NoError(t, common.Unmarshal(raw, &entry))
	assert.Equal(t, "responses", entry["upstream_protocol"])
	assert.Equal(t, "chat", entry["probe_ingress"])
	assert.Equal(t, "relay", entry["protocol_source"])
	assert.Equal(t, true, entry["diagnostic_only"])
	assert.Equal(t, "protocol_unsupported", entry["result"])
	current, err := GetCapability(profile.ID)
	require.NoError(t, err)
	assert.True(t, current.NeedsInitialProbe())
	assert.EqualValues(t, 9000, current.ProbeTokens)
	assert.Equal(t, rejected, current.ProtocolData)
	assert.Equal(t, profile.ConfigVersion, current.ConfigVersion)
	_, err = ReserveCapabilityProbe(profile.ID, "health_check", 9000, 2, 8192)
	require.ErrorIs(t, err, ErrCapabilityCooldown)
	settings.CooldownHours = 0
	require.NoError(t, SaveCapabilitySettings(settings))
	retry, err := ReserveCapabilityProbeWithProtocol(t.Context(), profile.ID, "health_check", 9000, 2, 8192, "", CapabilityProbeRoute{Protocol: "claude", Ingress: "claude", Source: "health_check"})
	require.NoError(t, err)
	retry.Result = "ok"
	require.NoError(t, FinishCapabilityProbe(retry, func(p *ChannelCapability) {
		p.VerifiedTokens = retry.Target
	}))
	_, err = ReserveCapabilityProbe(profile.ID, "health_check", 1024, 2, 1024)
	require.ErrorIs(t, err, ErrCapabilityChanged)
}
