package service

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Build distinct requests for one rule set. The first failures alternate
// actors so the tests can distinguish replay and actor diversity separately.
func behaviorEvidence(at int64, cohort string, tokens, count, failures int) []BehaviorSample {
	samples := make([]BehaviorSample, count)
	for i := range samples {
		samples[i] = BehaviorSample{
			Fingerprint: cohort, Tokens: tokens, At: at, Actor: fmt.Sprintf("secret-user-%d", i%2),
			Duplicate: fmt.Sprintf("secret-request-%d-%d-%d", at, tokens, i),
		}
		if i < failures {
			samples[i].Failure = "json"
		}
	}
	return samples
}

func TestCapabilityBehaviorRequiresComparableEvidence(t *testing.T) {
	now := common.GetTimestamp()
	for _, tc := range []struct {
		name                                                   string
		shortSamples, shortFailures, longSamples, longFailures int
		threshold                                              int
		otherRules, oneActor                                   bool
		wantState                                              string
		wantTarget                                             int
	}{
		{name: "short floor", shortSamples: 9, longSamples: 8, longFailures: 8, wantState: "insufficient"},
		{name: "short unreliable", shortSamples: 10, shortFailures: 2, longSamples: 8, longFailures: 8, wantState: "insufficient"},
		{name: "different instructions", shortSamples: 10, longSamples: 8, longFailures: 8, otherRules: true, wantState: "insufficient"},
		{name: "long floor", shortSamples: 10, longSamples: 7, longFailures: 7, wantState: "insufficient"},
		{name: "isolated error", shortSamples: 10, longSamples: 8, longFailures: 1, wantState: "stable"},
		{name: "single actor", shortSamples: 10, longSamples: 8, longFailures: 8, oneActor: true, wantState: "suspect"},
		{name: "settings threshold", shortSamples: 10, longSamples: 8, longFailures: 4, threshold: 5, wantState: "suspect"},
		{name: "relative drop too small", shortSamples: 10, longSamples: 12, longFailures: 3, wantState: "suspect"},
		{name: "confirmed", shortSamples: 10, shortFailures: 1, longSamples: 8, longFailures: 3, wantState: "degraded", wantTarget: 16384},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := model.ChannelCapability{VerifiedTokens: 128000, State: "normal", Strategy: "monitor"}
			short := behaviorEvidence(now, "prompt A", 500, tc.shortSamples, tc.shortFailures)
			long := behaviorEvidence(now, "prompt A", 16384, tc.longSamples, tc.longFailures)
			for i := range long {
				if tc.otherRules {
					long[i].Fingerprint = "prompt B"
				}
				if tc.oneActor {
					long[i].Actor = "solo"
				}
			}
			target := LearnCapabilityBehavior(&p, append(short, long...), max(3, tc.threshold), now)
			summary := CapabilityBehaviorSummary(&p)
			assert.Equal(t, tc.wantState, summary.State)
			assert.Equal(t, tc.wantTarget, target)
			assert.Equal(t, tc.shortSamples+tc.longSamples, summary.Samples)
			assert.Equal(t, tc.shortFailures+tc.longFailures, summary.Failures)
			if tc.wantState == "insufficient" {
				assert.Zero(t, summary.BaselineSamples)
				assert.Zero(t, summary.LongSamples)
			}
			assert.Equal(t, 128000, p.VerifiedTokens)
			assert.Equal(t, "normal", p.State)
			assert.Equal(t, "monitor", p.Strategy)
			assert.Zero(t, p.ProbeTokens)
		})
	}
}

func TestCapabilityBehaviorRearmsOnlyAfterRecovery(t *testing.T) {
	now := common.GetTimestamp()
	p := model.ChannelCapability{}
	short := behaviorEvidence(now-3, "same", 8191, 10, 1)
	long := behaviorEvidence(now-3, "same", 32768, 8, 3)
	require.Equal(t, 32768, LearnCapabilityBehavior(&p, append(short, long...), 3, now))
	// Reloading a profile or finishing a paid probe alone cannot retrigger.
	p = model.ChannelCapability{BehaviorData: p.BehaviorData, LastProbeAt: now - 2}
	require.Zero(t, LearnCapabilityBehavior(&p, behaviorEvidence(now-2, "same", 33000, 1, 1), 3, now))
	summary := CapabilityBehaviorSummary(&p)
	assert.Equal(t, "degraded", summary.State)
	assert.Equal(t, 32768, summary.SuspectTokens)
	assert.Equal(t, 90.0, summary.BaselineRate)
	assert.Equal(t, 55.6, summary.LongRate)
	assert.Equal(t, 10, summary.BaselineSamples)
	assert.Equal(t, 9, summary.LongSamples)

	require.Zero(t, LearnCapabilityBehavior(&p, behaviorEvidence(now-1, "same", 33000, 20, 0), 3, now))
	assert.Equal(t, "stable", CapabilityBehaviorSummary(&p).State)
	assert.Equal(t, 32768, LearnCapabilityBehavior(&p, behaviorEvidence(now, "same", 33000, 12, 12), 3, now))
}

func TestCapabilityBehaviorReplayExpiryAndPrivateData(t *testing.T) {
	now := common.GetTimestamp()
	item := BehaviorSample{At: now, Actor: "secret-user", Fingerprint: "private-prompt", Duplicate: "private-response", Tokens: 8192, Failure: "forbidden"}
	p := model.ChannelCapability{}
	require.Zero(t, LearnCapabilityBehavior(&p, []BehaviorSample{item, item}, 3, now))
	foreign := item
	foreign.Fingerprint = "different-prompt"
	foreign.Failure = "language"
	invalid := item
	invalid.Failure = "raw-error"
	require.Zero(t, LearnCapabilityBehavior(&p, []BehaviorSample{
		item, foreign, invalid, {At: now, Skipped: true},
	}, 3, now))
	summary := CapabilityBehaviorSummary(&p)
	assert.Equal(t, now, summary.LastObservedAt)
	assert.Equal(t, 2, summary.Samples)
	assert.Equal(t, 2, summary.Failures)
	assert.Equal(t, 2, summary.Duplicates)
	assert.Equal(t, 2, summary.Skipped)
	assert.Equal(t, map[string]int{"forbidden": 1, "language": 1}, summary.Reasons)
	require.Len(t, summary.Bands, 6)
	assert.Equal(t, BehaviorBand{MinTokens: 8192, Samples: 2, Failures: 2}, summary.Bands[1])
	for _, id := range []string{item.Actor, item.Fingerprint, item.Duplicate, invalid.Failure} {
		assert.NotContains(t, p.BehaviorData, id)
	}

	old := now - 7*86400
	stale := model.ChannelCapability{}
	samples := append(behaviorEvidence(old, "same", 1000, 10, 0), behaviorEvidence(old, "same", 65000, 8, 8)...)
	LearnCapabilityBehavior(&stale, samples, 3, old)
	// No later traffic is needed to age out scores in the administrator UI.
	expired := CapabilityBehaviorSummary(&stale)
	assert.Equal(t, "insufficient", expired.State)
	assert.Zero(t, expired.Samples)
	assert.Zero(t, expired.LastObservedAt)
}

func TestCapabilityBehaviorRetainsEstablishedCohortsWithinTextBudget(t *testing.T) {
	now := common.GetTimestamp()
	var batch []BehaviorSample
	for _, cohort := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight"} {
		for day := range 7 {
			for _, tokens := range []int{400, 8192, 16384, 32768, 65536, 131072} {
				batch = append(batch, behaviorEvidence(now-int64(day)*86400, cohort, tokens, 2, 1)...)
			}
		}
	}
	p := model.ChannelCapability{}
	LearnCapabilityBehavior(&p, batch, 3, now)
	LearnCapabilityBehavior(&p, behaviorEvidence(now, "ninth", 500, 1, 1), 3, now)
	require.NotEmpty(t, p.BehaviorData)
	assert.LessOrEqual(t, len(p.BehaviorData), 65535)
	summary := CapabilityBehaviorSummary(&p)
	assert.Equal(t, len(batch), summary.Samples)
	assert.Equal(t, len(batch)/2, summary.Failures)
	assert.Equal(t, 1, summary.Skipped)
}

func TestCapabilityBehaviorThresholdCrossingPinsTheMatchedKey(t *testing.T) {
	now := common.GetTimestamp()
	const matchedKey = "dd8d30655e5ecda47fb91a90"
	const unrelatedKey = "88abcde57b5ecda47fb91222"
	first := append(behaviorEvidence(now-30, "matched", 2000, 10, 0), behaviorEvidence(now-30, "matched", 65900, 3, 3)...)
	for i := range first {
		first[i].KeyFingerprint = matchedKey
	}
	p := model.ChannelCapability{}
	require.Zero(t, LearnCapabilityBehavior(&p, first, 3, now))
	rest := behaviorEvidence(now, "matched", 65900, 5, 0)
	for i := range rest {
		rest[i].KeyFingerprint = matchedKey
	}
	other := behaviorEvidence(now, "unrelated", 32000, 1, 1)
	other[0].KeyFingerprint = unrelatedKey
	// The eighth long sample is a success, with all three failures in a
	// previous batch. Another key also produced an unrelated violation.
	require.Equal(t, 65536, LearnCapabilityBehavior(&p, append(rest, other...), 3, now))
	assert.Equal(t, matchedKey, p.BehaviorKey)
	assert.NotContains(t, p.BehaviorData, matchedKey)
	assert.NotContains(t, p.BehaviorData, unrelatedKey)
	assert.Equal(t, 8, CapabilityBehaviorSummary(&p).LongSamples)

	// The same observations cannot schedule a second paid request when
	// a probe has run more recently than all matched failures.
	p = model.ChannelCapability{LastProbeAt: now - 10}
	require.Zero(t, LearnCapabilityBehavior(&p, first, 3, now))
	assert.Zero(t, LearnCapabilityBehavior(&p, rest, 3, now))
	assert.Empty(t, p.BehaviorKey)
}

func TestCapabilityBehaviorPendingRetestRequiresOriginalCohort(t *testing.T) {
	now := common.GetTimestamp()
	p := model.ChannelCapability{}
	first := append(behaviorEvidence(now, "group A", 3000, 10, 0), behaviorEvidence(now, "group A", 16400, 8, 3)...)
	require.Equal(t, 16384, LearnCapabilityBehavior(&p, first, 3, now))
	require.True(t, CapabilityBehaviorSummary(&p).PendingMatch)
	second := append(behaviorEvidence(now, "group B", 3000, 10, 0), behaviorEvidence(now, "group B", 16400, 8, 8)...)
	require.Zero(t, LearnCapabilityBehavior(&p, second, 3, now))
	summary := CapabilityBehaviorSummary(&p)
	assert.Equal(t, "degraded", summary.State)
	assert.Equal(t, 16384, summary.SuspectTokens)
	assert.False(t, summary.PendingMatch, "the new worst pair cannot justify a probe pinned to the previous key")

	p = model.ChannelCapability{}
	old := now - 3*86400
	prior := append(behaviorEvidence(old, "group A", 3000, 10, 0), behaviorEvidence(old, "group A", 16400, 8, 3)...)
	require.Equal(t, 16384, LearnCapabilityBehavior(&p, prior, 3, old))
	summary = CapabilityBehaviorSummary(&p)
	assert.Equal(t, "degraded", summary.State, "old scores remain visible for seven UTC days")
	assert.False(t, summary.PendingMatch, "old scores cannot authorize a pending probe after two days")
}
