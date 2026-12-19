package service

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityProtocolUsesExactRouteAndActualWire(t *testing.T) {
	now := time.Unix(1800000000, 0)
	p := model.ChannelCapability{ChannelID: 7, Model: "Alias", Protocol: "chat", RouteHash: "route"}
	otherIngress := p
	otherIngress.Protocol = "claude"
	a, b := CapabilityKeyFingerprint("secret-a"), CapabilityKeyFingerprint("secret-b")
	direct := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "responses", KeyFingerprint: a, Source: "relay", At: now.Add(-2 * time.Hour).UnixMilli()}
	health := CapabilityProtocolEvent{Ingress: "claude", UpstreamProtocol: "gemini", KeyFingerprint: a, Source: "health_check", At: now.Add(-time.Hour).UnixMilli()}
	probe := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "responses", KeyFingerprint: b, Source: "probe", At: now.Add(-time.Minute).UnixMilli()}
	blocked := CapabilityProtocolEvent{Ingress: "claude", UpstreamProtocol: "claude", KeyFingerprint: b, Source: "relay", At: now.UnixMilli(), Unsupported: true}
	require.True(t, RecordCapabilityProtocol(&p, direct))
	require.True(t, RecordCapabilityProtocol(&otherIngress, health))
	require.True(t, RecordCapabilityProtocol(&otherIngress, probe))
	require.True(t, RecordCapabilityProtocol(&otherIngress, blocked))
	peers := []model.ChannelCapability{otherIngress, p}
	for _, wrong := range []model.ChannelCapability{
		{ChannelID: 8, Model: "Alias", RouteHash: "route"},
		{ChannelID: 7, Model: "alias", RouteHash: "route"},
		{ChannelID: 7, Model: "Alias", RouteHash: "old"},
	} {
		rejection := direct
		rejection.At, rejection.Unsupported = now.UnixMilli(), true
		require.True(t, RecordCapabilityProtocol(&wrong, rejection))
		peers = append(peers, wrong)
	}
	assert.Equal(t, []CapabilityProtocolEvent{health, direct, probe, blocked}, CapabilityProtocolCandidates(p, peers, now))
	keyed := model.ChannelCapability{ChannelID: 7, Model: "Alias", RouteHash: "route", KeyFingerprint: a}
	assert.Equal(t, []CapabilityProtocolEvent{health, direct}, CapabilityProtocolCandidates(keyed, peers, now))
	assert.False(t, RecordCapabilityProtocol(&keyed, probe))
	assert.NotContains(t, p.ProtocolData, "secret-a")
}

func TestCapabilityProtocolRejectionOutlivesSuccessAndExpiresOnlyOnRecovery(t *testing.T) {
	now := time.Unix(1800000000, 0)
	p := model.ChannelCapability{ChannelID: 3, Model: "m", Protocol: "chat", RouteHash: "route"}
	other := p
	other.Protocol = "responses"
	original := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "responses", Source: "relay", At: now.Add(-time.Minute).UnixMilli()}
	blocked := CapabilityProtocolEvent{Ingress: "responses", UpstreamProtocol: "responses", Source: "probe", At: original.At, Unsupported: true}
	require.True(t, RecordCapabilityProtocol(&p, original))
	require.True(t, RecordCapabilityProtocol(&other, blocked))
	assert.Equal(t, []CapabilityProtocolEvent{blocked}, CapabilityProtocolCandidates(p, []model.ChannelCapability{other}, now))
	assert.Equal(t, []CapabilityProtocolEvent{blocked}, CapabilityProtocolCandidates(other, []model.ChannelCapability{p}, now.Add(90*24*time.Hour)))
	assert.False(t, RecordCapabilityProtocol(&other, original), "success at the same millisecond must not remove a rejection")
	recovered := blocked
	recovered.At, recovered.Unsupported = now.UnixMilli(), false
	require.True(t, RecordCapabilityProtocol(&other, recovered))
	assert.False(t, RecordCapabilityProtocol(&other, blocked), "a delayed rejection cannot reverse a later success")
	assert.Equal(t, []CapabilityProtocolEvent{recovered}, CapabilityProtocolCandidates(p, []model.ChannelCapability{other}, now), "the rejected route cannot reuse the old relay success")
	assert.Empty(t, CapabilityProtocolCandidates(p, []model.ChannelCapability{other}, now.Add(30*24*time.Hour)))
}

func TestCapabilityProtocolKeepsDirectEvidenceAheadOfProbe(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var p model.ChannelCapability
	direct := CapabilityProtocolEvent{Ingress: "claude", UpstreamProtocol: "chat", Source: "relay", At: now.Add(-29 * 24 * time.Hour).UnixMilli()}
	recent := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "chat", Source: "probe", At: now.UnixMilli()}
	require.True(t, RecordCapabilityProtocol(&p, direct))
	require.True(t, RecordCapabilityProtocol(&p, recent))
	assert.Equal(t, []CapabilityProtocolEvent{direct}, CapabilityProtocolCandidates(p, nil, now))
	assert.Equal(t, []CapabilityProtocolEvent{recent}, CapabilityProtocolCandidates(p, nil, now.Add(24*time.Hour)))
	assert.Empty(t, CapabilityProtocolCandidates(p, nil, now.Add(31*24*time.Hour)))
}

func TestCapabilityProtocolCoalescesOnlyRepeatedSuccesses(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var p model.ChannelCapability
	e := CapabilityProtocolEvent{Ingress: "gemini", UpstreamProtocol: "gemini", Source: "relay", At: now.UnixMilli()}
	require.True(t, RecordCapabilityProtocol(&p, e))
	before := p.ProtocolData
	e.At = now.Add(4 * time.Minute).UnixMilli()
	assert.False(t, RecordCapabilityProtocol(&p, e))
	assert.Equal(t, before, p.ProtocolData)
	e.At = now.Add(5 * time.Minute).UnixMilli()
	assert.True(t, RecordCapabilityProtocol(&p, e))
	e.Unsupported = true
	assert.True(t, RecordCapabilityProtocol(&p, e))
	e.Unsupported = false
	e.At--
	assert.False(t, RecordCapabilityProtocol(&p, e))
	e.At += 2
	assert.True(t, RecordCapabilityProtocol(&p, e))
	assert.Equal(t, []CapabilityProtocolEvent{e}, CapabilityProtocolCandidates(p, nil, now.Add(6*time.Minute)))
}

func TestCapabilityProtocolScopedWritePreservesOtherCredentialRejection(t *testing.T) {
	now := time.Unix(1800000000, 0)
	p := model.ChannelCapability{ChannelID: 3, Model: "alias", RouteHash: "route"}
	peer := p
	a, b := CapabilityKeyFingerprint("first"), CapabilityKeyFingerprint("second")
	old := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "gemini", KeyFingerprint: b, Source: "relay", At: now.Add(-2 * time.Hour).UnixMilli()}
	denied := CapabilityProtocolEvent{Ingress: "gemini", UpstreamProtocol: "gemini", KeyFingerprint: b, Source: "probe", At: now.Add(-time.Hour).UnixMilli(), Unsupported: true}
	fresh := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "gemini", KeyFingerprint: a, Source: "health_check", At: now.UnixMilli()}
	require.True(t, RecordCapabilityProtocol(&peer, old))
	require.True(t, RecordCapabilityProtocol(&p, denied))
	p.KeyFingerprint = a
	require.True(t, RecordCapabilityProtocol(&p, fresh))
	assert.Equal(t, []CapabilityProtocolEvent{fresh}, CapabilityProtocolCandidates(p, []model.ChannelCapability{peer}, now))
	p.KeyFingerprint = ""
	assert.Equal(t, []CapabilityProtocolEvent{fresh, denied}, CapabilityProtocolCandidates(p, []model.ChannelCapability{peer}, now))
}

func TestCapabilityProtocolBatchMergesDeliveriesOnce(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var p model.ChannelCapability
	relay := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "responses", Source: "relay", At: now.Add(-time.Minute).UnixMilli()}
	duplicate := relay
	duplicate.At++
	unsupported := relay
	unsupported.At, unsupported.Source, unsupported.Unsupported = now.Add(-time.Second).UnixMilli(), "probe", true
	other := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "gemini", Source: "health_check", At: now.Add(-2 * time.Hour).UnixMilli()}
	recovered := relay
	recovered.At = now.UnixMilli()
	events := []CapabilityProtocolEvent{relay, duplicate, unsupported, other, duplicate, recovered, unsupported}
	require.True(t, RecordCapabilityProtocols(&p, events))
	assert.Equal(t, []CapabilityProtocolEvent{recovered, other}, CapabilityProtocolCandidates(p, nil, now))
	before := p.ProtocolData
	assert.False(t, RecordCapabilityProtocols(&p, events), "replaying a flush does not require another write")
	assert.Equal(t, before, p.ProtocolData)
}

func TestCapabilityProtocolBatchRetainsNewestQueueWindow(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var p model.ChannelCapability
	events := make([]CapabilityProtocolEvent, 1025)
	events[0] = CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "chat", Source: "relay", At: now.Add(-time.Minute).UnixMilli()}
	events[1] = CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "responses", Source: "relay", At: now.Add(-time.Minute).UnixMilli()}
	events[1024] = CapabilityProtocolEvent{Ingress: "claude", UpstreamProtocol: "gemini", Source: "probe", At: now.UnixMilli(), Unsupported: true}
	require.True(t, RecordCapabilityProtocols(&p, events))
	assert.Equal(t, []CapabilityProtocolEvent{events[1], events[1024]}, CapabilityProtocolCandidates(p, nil, now))
}

func TestCapabilityProtocolBoundsCredentialsAndRejectsUntrustedMetadata(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var p model.ChannelCapability
	for _, e := range []CapabilityProtocolEvent{
		{Ingress: "chat", UpstreamProtocol: "chat", Source: "relay", KeyFingerprint: "sk-raw-secret", At: now.UnixMilli()},
		{Ingress: "chat", UpstreamProtocol: "chat", Source: "relay", KeyFingerprint: strings.Repeat("z", 24), At: now.UnixMilli()},
		{Ingress: "chat", UpstreamProtocol: "/v1/chat?key=private", Source: "relay", At: now.UnixMilli()},
		{Ingress: "private@example.com", UpstreamProtocol: "chat", Source: "health_check", At: now.UnixMilli()},
		{Ingress: "chat", UpstreamProtocol: "chat", Source: "guess", At: now.UnixMilli()},
		{Ingress: "chat", UpstreamProtocol: "chat", Source: "probe", At: 0},
	} {
		assert.False(t, RecordCapabilityProtocol(&p, e))
	}
	assert.Empty(t, p.ProtocolData)
	p.ProtocolData = "broken"
	assert.Empty(t, CapabilityProtocolCandidates(p, nil, now))
	p.ProtocolData = `[{"ingress":"chat","upstream_protocol":"claude","source":"probe","at":1800000000000,"direct_at":1799999999000}]`
	assert.Empty(t, CapabilityProtocolCandidates(p, nil, now), "a malformed stored record cannot supply a wire without a valid ingress and source")
	var want []CapabilityProtocolEvent
	for i := 0; i < 13; i++ {
		e := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "claude", Source: "relay", At: now.UnixMilli() - 13 + int64(i), KeyFingerprint: CapabilityKeyFingerprint("credential-" + strconv.Itoa(i))}
		require.True(t, RecordCapabilityProtocol(&p, e))
		want = append([]CapabilityProtocolEvent{e}, want...)
	}
	assert.False(t, RecordCapabilityProtocol(&p, want[12]), "a delayed event must not displace newer credentials")
	assert.Equal(t, want[:12], CapabilityProtocolCandidates(p, nil, now))
}

func TestCapabilityProtocolRefusalRequiresNewEvidenceBeforeSwitch(t *testing.T) {
	now := time.Unix(1800000000, 0)
	p := model.ChannelCapability{ChannelID: 4, Model: "mixed", RouteHash: "same", Protocol: "responses", LastResult: "protocol_unsupported"}
	stale := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "chat", Source: "relay", At: now.Add(-2 * time.Minute).UnixMilli()}
	denied := CapabilityProtocolEvent{Ingress: "responses", UpstreamProtocol: "responses", Source: "probe", At: now.Add(-time.Minute).UnixMilli(), Unsupported: true}
	require.True(t, RecordCapabilityProtocols(&p, []CapabilityProtocolEvent{stale, denied}))
	assert.Equal(t, []CapabilityProtocolEvent{denied}, CapabilityProtocolCandidates(p, nil, now))
	fresh := stale
	fresh.At = now.UnixMilli()
	require.True(t, RecordCapabilityProtocol(&p, fresh), "the first success after refusal cannot be coalesced with the pre-refusal success")
	assert.Equal(t, []CapabilityProtocolEvent{fresh, denied}, CapabilityProtocolCandidates(p, nil, now))
}

func TestCapabilityProtocolBusyKeyPoolCannotResurrectRejectedWire(t *testing.T) {
	now := time.Unix(1800000000, 0)
	p := model.ChannelCapability{ChannelID: 7, Model: "alias", RouteHash: "route", Protocol: "gemini"}
	peer := p
	peer.Protocol = "chat"
	key := CapabilityKeyFingerprint("blocked")
	original := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "gemini", KeyFingerprint: key, Source: "relay", At: now.Add(-2 * time.Hour).UnixMilli()}
	rejection := CapabilityProtocolEvent{Ingress: "gemini", UpstreamProtocol: "gemini", KeyFingerprint: key, Source: "probe", At: now.Add(-time.Hour).UnixMilli(), Unsupported: true}
	require.True(t, RecordCapabilityProtocol(&peer, original))
	require.True(t, RecordCapabilityProtocol(&p, rejection))
	busy := make([]CapabilityProtocolEvent, 12)
	for i := range busy {
		busy[i] = CapabilityProtocolEvent{Ingress: "gemini", UpstreamProtocol: "gemini", KeyFingerprint: CapabilityKeyFingerprint(strconv.Itoa(i)), Source: "relay", At: now.UnixMilli() - int64(i)}
	}
	require.True(t, RecordCapabilityProtocols(&p, busy))
	p.KeyFingerprint = key
	assert.Equal(t, []CapabilityProtocolEvent{rejection}, CapabilityProtocolCandidates(p, []model.ChannelCapability{peer}, now))
}

func TestCapabilityProtocolKeepsDelayedHealthEvidenceAheadOfFastProbe(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var p model.ChannelCapability
	health := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "gemini", Source: "health_check", At: now.Add(-time.Second).UnixMilli()}
	probe := CapabilityProtocolEvent{Ingress: "gemini", UpstreamProtocol: "gemini", Source: "probe", At: now.UnixMilli()}
	require.True(t, RecordCapabilityProtocol(&p, probe))
	require.True(t, RecordCapabilityProtocol(&p, health), "a fast probe can settle before the successful channel check is flushed")
	assert.Equal(t, []CapabilityProtocolEvent{health}, CapabilityProtocolCandidates(p, nil, now))
	assert.False(t, RecordCapabilityProtocol(&p, health))
}

func TestCapabilityProtocolStreamCannotReopenRejectedNonStreamProbe(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, same := range []bool{true, false} {
		t.Run(map[bool]string{true: "same profile", false: "sibling profile"}[same], func(t *testing.T) {
			p := model.ChannelCapability{ChannelID: 4, Model: "m", RouteHash: "route", Protocol: "gemini", LastResult: "protocol_unsupported"}
			other := p
			other.Protocol = "chat"
			denied := CapabilityProtocolEvent{Ingress: "gemini", UpstreamProtocol: "gemini", Source: "probe", At: now.Add(-time.Minute).UnixMilli(), Unsupported: true}
			stream := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "gemini", Source: "relay", At: now.UnixMilli(), Stream: true}
			require.True(t, RecordCapabilityProtocol(&p, denied))
			dst := &other
			if same {
				dst = &p
			}
			require.True(t, RecordCapabilityProtocol(dst, stream))
			assert.Equal(t, stream, RecordedHealthIngresses(*dst, now)[1])
			assert.Empty(t, RecordedHealthIngresses(*dst, now)[0])
			peers := []model.ChannelCapability{other}
			assert.Equal(t, []CapabilityProtocolEvent{denied}, CapabilityProtocolCandidates(p, peers, now))
			check := stream
			check.Stream, check.Source, check.At = false, "health_check", stream.At-1
			require.True(t, RecordCapabilityProtocol(&p, check))
			assert.Equal(t, []CapabilityProtocolEvent{check}, CapabilityProtocolCandidates(p, peers, now))
		})
	}
}

func TestCapabilityProtocolStreamFallbackOutlivesOlderDirectSuccess(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var p model.ChannelCapability
	stream := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "responses", Source: "relay", At: now.UnixMilli(), Stream: true}
	require.True(t, RecordCapabilityProtocol(&p, stream))
	assert.Equal(t, []CapabilityProtocolEvent{stream}, CapabilityProtocolCandidates(p, nil, now))
	direct := stream
	direct.Stream, direct.At = false, now.Add(-29*24*time.Hour).UnixMilli()
	require.True(t, RecordCapabilityProtocol(&p, direct))
	assert.Equal(t, []CapabilityProtocolEvent{direct}, CapabilityProtocolCandidates(p, nil, now))
	assert.Equal(t, []CapabilityProtocolEvent{stream}, CapabilityProtocolCandidates(p, nil, now.Add(24*time.Hour)))
}

func TestCapabilityHealthIngressKeepsIndependentTransportEvidence(t *testing.T) {
	now := time.Unix(1800000000, 0)
	stream := CapabilityProtocolEvent{Ingress: "claude", UpstreamProtocol: "gemini", Source: "relay", At: now.Add(-time.Hour).UnixMilli(), Stream: true}
	direct := CapabilityProtocolEvent{Ingress: "chat", UpstreamProtocol: "gemini", Source: "health_check", At: now.UnixMilli()}
	for _, pair := range [][2]CapabilityProtocolEvent{{stream, direct}, {direct, stream}} {
		var p model.ChannelCapability
		for _, e := range pair {
			require.True(t, RecordCapabilityProtocol(&p, e))
		}
		assert.Equal(t, [2]CapabilityProtocolEvent{direct, stream}, RecordedHealthIngresses(p, now))
		assert.Empty(t, RecordedHealthIngresses(p, now.Add(31*24*time.Hour)))
	}
}
