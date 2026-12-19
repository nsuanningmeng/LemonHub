package riskengine

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShortNodeDeadlineCannotBecomeValidEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Nodes[0].TimeoutMS = 10
		e := testEngine(func(r *http.Request) (int, string) {
			// A transport can race with cancellation and still return a body.
			<-r.Context().Done()
			return 200, omniPositive
		})
		out := e.review(t.Context(), p, cfg, "sample", nil)
		assert.Equal(t, "fault", out.Result)
		assert.Equal(t, "node_timeout", out.Reason)
		assert.Empty(t, out.Penalties)
		assert.Empty(t, out.Scores)
	})
}

func TestLongerParentCannotExtendConfiguredReviewDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.WaitMS = 50
		e := testEngine(func(r *http.Request) (int, string) {
			<-r.Context().Done()
			return 503, ""
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		out := e.review(ctx, p, cfg, "sample", nil)
		assert.Equal(t, "timeout", out.Result)
		assert.EqualValues(t, cfg.WaitMS, out.DurationMS)
		assert.NoError(t, ctx.Err())
	})
}

func TestRevokedAuthorizationSuppressesPendingShardEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Nodes[0].Context = 320
		first := make(chan struct{})
		var checks, calls atomic.Int32
		e := testEngine(func(r *http.Request) (int, string) {
			if calls.Add(1) == 1 {
				close(first)
			}
			<-r.Context().Done()
			return 200, omniPositive
		})
		late := make(chan riskcfg.Result, 1)
		ctx := WithLateHit(t.Context(), func(out riskcfg.Result) { late <- out })
		out := e.review(ctx, p, cfg, strings.Repeat("word ", 500), func(ctx context.Context) bool {
			if checks.Add(1) == 1 {
				return true
			}
			<-first
			panic("authorization storage unavailable")
		})
		synctest.Wait()
		assert.Equal(t, "fault", out.Result)
		assert.Equal(t, "authorization_changed", out.Reason)
		assert.EqualValues(t, 1, calls.Load())
		assert.Empty(t, out.Penalties)
		assert.Empty(t, late)
		assert.Zero(t, e.scheduler.stats().Workers)
	})
}

func TestReuseSessionCannotPublishAnotherDecisionsFragments(t *testing.T) {
	const site = 314
	defer Clear(site, "")
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Nodes[0].Context = 320
	ctx := WithReuse(t.Context(), site, 7, 1, 0, p.ID)
	var high atomic.Bool
	high.Store(true)
	e := testEngine(func(r *http.Request) (int, string) {
		if high.Load() {
			return 200, omniPositive
		}
		return 200, omniNegative
	})
	input := strings.Repeat("word ", 500)
	require.Equal(t, "block", e.review(ctx, p, cfg, input, nil).Result)
	high.Store(false)
	require.Equal(t, "pass", e.review(ctx, p, cfg, "short", nil).Result)
	Commit(ctx)
	out := e.review(WithReuse(t.Context(), site, 7, 1, 0, p.ID), p, cfg, input, nil)
	assert.Equal(t, "pass", out.Result)
	assert.Empty(t, out.Penalties)
	for _, score := range out.Scores {
		require.False(t, score.Cached)
	}
}

func TestUnselectedNodeCannotSupplyCachedEvidence(t *testing.T) {
	const site = 315
	defer Clear(site, "")
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Nodes[0].Context = 320
	var calls atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		calls.Add(1)
		return 200, omniNegative
	})
	input := strings.Repeat("word ", 500)
	ctx := WithReuse(t.Context(), site, 7, 1, 0, p.ID)
	require.Equal(t, "pass", e.review(ctx, p, cfg, input, nil).Result)
	Commit(ctx)
	original := calls.Swap(0)
	cfg.Nodes[0].ID, p.Nodes[0] = "other", "other"
	out := e.review(WithReuse(t.Context(), site, 7, 1, 0, p.ID), p, cfg, input, nil)
	require.Equal(t, "pass", out.Result)
	assert.Equal(t, original, calls.Load())
	require.NotEmpty(t, out.Scores)
	assert.Equal(t, "other", out.Scores[0].Node)
}

func TestRemainingGroupBudgetCheckedBeforePartialDispatch(t *testing.T) {
	for _, limit := range []string{"rpm", "tpm"} {
		t.Run(limit, func(t *testing.T) {
			cfg, p := fixture("omni", "https://example.invalid")
			cfg.Nodes[0].Context = 320
			var calls atomic.Int32
			e := testEngine(func(r *http.Request) (int, string) {
				calls.Add(1)
				return 200, omniNegative
			})
			input := strings.Repeat("word ", 200)
			plan := e.plans(t.Context(), p, cfg)[0]
			parts, suffix := plan.shards(input)
			total := 0
			for _, part := range parts {
				total += part.end - part.start + plan.overhead
				if part.end < len(input) {
					total += len(suffix)
				}
			}
			if limit == "rpm" {
				cfg.Nodes[0].RPM = len(parts)
			} else {
				cfg.Nodes[0].TPM = total
			}
			require.Equal(t, "pass", e.review(t.Context(), p, cfg, "short", nil).Result)
			calls.Store(0)
			out := e.review(t.Context(), p, cfg, input, nil)
			assert.Equal(t, "fault", out.Result)
			assert.Equal(t, "group_budget", out.Reason)
			assert.Zero(t, calls.Load())
		})
	}
}

func TestEmptyAppliedTypesCannotStandInForTextCoverage(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	e := testEngine(func(r *http.Request) (int, string) {
		return 200, strings.Replace(omniPositive, `["text"]`, "[]", 1)
	})
	out := e.review(t.Context(), p, cfg, "sample", nil)
	assert.Equal(t, "fault", out.Result)
	assert.Empty(t, out.Penalties)
	assert.Equal(t, []string{"explicit"}, out.Missing)
}

func TestPartialShardScoresOnlySupportCompleteDirections(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Nodes[0].Context = 320
	p.Directions = append(p.Directions, cfg.Policies[0].Directions[2])
	p.Directions[1].AutoPenalty = true
	var calls atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		if calls.Add(1) == 2 {
			return 200, omniNegative
		}
		return 200, `{"model":"omni-moderation-latest","results":[{"category_scores":{"sexual":0.999,"sexual/minors":0.999}}]}`
	})
	out := e.review(t.Context(), p, cfg, strings.Repeat("word ", 500), nil)
	require.Equal(t, "block", out.Result)
	assert.Equal(t, []string{"minor"}, out.Missing)
	assert.Equal(t, []string{"explicit"}, out.Penalties)
	assert.Equal(t, []string{"explicit", "minor"}, out.Hits)
	assert.Len(t, out.Scores, 2*int(calls.Load())-1)
}

func TestBudgetAvailabilityRecoversAndDoesNotDoubleCountKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Nodes[0].Keys = []string{"one", "two"}
		cfg.Nodes[0].RPM = 1
		e := testEngine(func(r *http.Request) (int, string) { return 200, omniNegative })
		require.Equal(t, "pass", e.review(t.Context(), p, cfg, "sample", nil).Result)
		plans, _ := e.routes(t.Context(), p, cfg, true)
		assert.Empty(t, plans)
		time.Sleep(time.Minute)
		plans, _ = e.routes(t.Context(), p, cfg, true)
		require.Len(t, plans, 1)
		assert.Equal(t, "pass", e.review(t.Context(), p, cfg, "sample", nil).Result)
	})
}

func TestJevShardReusePreservesEveryDirectionAfterCompaction(t *testing.T) {
	const site = 316
	defer Clear(site, "")
	cfg, p := fixture("jev", "https://example.invalid")
	p.Directions = append(p.Directions, cfg.Policies[0].Directions[1])
	// Omni mappings do not change the number of Jev answers per direction.
	p.Directions[0].Categories = []string{"sexual", "violence"}
	cfg.Nodes[1].Context = 1600
	var calls atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		calls.Add(1)
		return 200, `{"model":"jev-1.16.0","answers":{"explicit":{"noul":0.01},"roleplay":{"noul":0.02}}}`
	})
	input := strings.Repeat("word ", 800)
	ctx := WithReuse(t.Context(), site, 7, 1, 0, p.ID)
	fresh := e.review(ctx, p, cfg, input, nil)
	require.Equal(t, "pass", fresh.Result, fresh.Reason)
	require.Greater(t, calls.Load(), int32(1))
	Commit(ctx)
	calls.Store(0)
	out := e.review(WithReuse(t.Context(), site, 7, 1, 0, p.ID), p, cfg, input, nil)
	require.Equal(t, "pass", out.Result)
	assert.Zero(t, calls.Load())
	require.Len(t, out.Scores, len(fresh.Scores))
	for i := range out.Scores {
		assert.True(t, out.Scores[i].Cached)
		out.Scores[i].Cached = false
		require.Equal(t, fresh.Scores[i], out.Scores[i])
	}
}

func TestMalformedCachedShardIsRecheckedInsteadOfPassing(t *testing.T) {
	const site = 317
	defer Clear(site, "")
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Nodes[0].Context = 320
	var calls atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		calls.Add(1)
		return 200, omniNegative
	})
	input := strings.Repeat("word ", 100)
	ctx := WithReuse(t.Context(), site, 7, 1, 0, p.ID)
	out := e.review(ctx, p, cfg, input, nil)
	require.Equal(t, "pass", out.Result)
	require.Greater(t, calls.Load(), int32(1))
	Commit(ctx)
	fragments.Lock()
	for key, entry := range fragments.entries {
		if key.site == site && key.part.start == 0 {
			entry.scores[0].Direction = "unrelated"
			break
		}
	}
	fragments.Unlock()
	calls.Store(0)
	again := e.review(WithReuse(t.Context(), site, 7, 1, 0, p.ID), p, cfg, input, nil)
	require.Equal(t, "pass", again.Result)
	assert.EqualValues(t, 1, calls.Load())
	assert.Len(t, again.Scores, len(out.Scores))
	assert.Zero(t, again.Scores[0].Start)
}

func TestDisabledReviewDoesNotDispatchEvenWithSavedCredentials(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Enabled = false
	var calls atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		calls.Add(1)
		return 200, omniPositive
	})
	out := e.review(t.Context(), p, cfg, "sample", nil)
	assert.Equal(t, "disabled", out.Reason)
	assert.Empty(t, out.Penalties)
	assert.Zero(t, calls.Load())
	assert.Zero(t, e.scheduler.stats().Processed)
}
