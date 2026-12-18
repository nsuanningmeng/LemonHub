package riskengine

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifiedPrefixReuseIsBoundToContextAndAuthorization(t *testing.T) {
	const site = 201
	t.Cleanup(func() { Clear(site, "") })
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Nodes[0].Context = 320
	var calls atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		calls.Add(1)
		return 200, omniNegative
	})
	input := strings.Repeat("word ", 400) + "continue"
	scope := func() context.Context { return WithReuse(t.Context(), site, 20, 1, 0, p.ID, 1) }
	ctx := scope()
	out := e.review(ctx, p, cfg, input, nil)
	require.Equal(t, "pass", out.Result)
	full := calls.Swap(0)
	require.Greater(t, full, int32(1))
	assert.Zero(t, Commit(ctx))

	ctx = scope()
	out = e.review(ctx, p, cfg, input, nil)
	assert.Equal(t, "pass", out.Result)
	assert.Zero(t, calls.Swap(0))
	assert.EqualValues(t, full, Commit(ctx))
	for _, score := range out.Scores {
		assert.True(t, score.Cached)
	}

	// A same-length edit in the middle invalidates every downstream shard.
	edited := input[:1000] + "new!" + input[1004:]
	out = e.review(scope(), p, cfg, edited, nil)
	require.Equal(t, "pass", out.Result)
	require.Positive(t, calls.Load())
	require.Less(t, calls.Swap(0), full)
	for _, score := range out.Scores {
		assert.Equal(t, score.End <= 1000, score.Cached)
	}

	for _, other := range []context.Context{
		WithReuse(t.Context(), site+1, 20, 1, 0, p.ID, 1),
		WithReuse(t.Context(), site, 21, 1, 0, p.ID, 1),
		WithReuse(t.Context(), site, 20, 2, 0, p.ID, 1),
		WithReuse(t.Context(), site, 20, 1, 1, p.ID, 1),
		WithReuse(t.Context(), site, 20, 1, 0, p.ID, 2),
	} {
		assert.Equal(t, "pass", e.review(other, p, cfg, input, nil).Result)
		assert.Equal(t, full, calls.Swap(0))
	}
	assert.Equal(t, "pass", e.review(scope(), p, cfg, input[:len(input)-1]+"!", nil).Result)
	assert.Equal(t, full, calls.Swap(0))
	assert.EqualValues(t, full, Clear(site, p.ID))
	assert.Equal(t, "pass", e.review(scope(), p, cfg, input, nil).Result)
	assert.Equal(t, full, calls.Load())
}

func TestFailedDecisionAndInvalidationCannotPublishScores(t *testing.T) {
	const site = 202
	t.Cleanup(func() { Clear(site, "") })
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Nodes[0].Context = 320
	var calls atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		if calls.Add(1) == 2 {
			return 503, ""
		}
		return 200, omniNegative
	})
	input := strings.Repeat("word ", 200)
	scope := func() context.Context { return WithReuse(t.Context(), site, 20, 1, 0, p.ID) }
	ctx := scope()
	assert.Equal(t, "fault", e.review(ctx, p, cfg, input, nil).Result)
	assert.Zero(t, Commit(ctx))
	require.Zero(t, Clear(site, p.ID))
	ctx = scope()
	require.Equal(t, "pass", e.review(ctx, p, cfg, input, nil).Result)
	Clear(site, p.ID)
	assert.Zero(t, Commit(ctx))
	assert.Zero(t, Clear(site, p.ID))
}

func TestShardCacheDoesNotTurnSeparateSignalsIntoConsensus(t *testing.T) {
	cfg, p := fixture("dual", "https://example.invalid")
	cfg.Nodes[0].Context = 320
	var omniCount, jevCount atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		var payload struct{ Input, State string }
		assert.NoError(t, common.DecodeJson(r.Body, &payload))
		if strings.HasSuffix(r.URL.Path, "moderations") {
			omniCount.Add(1)
			if strings.HasPrefix(payload.Input, "first") {
				return 200, omniPositive
			}
			return 200, omniNegative
		}
		jevCount.Add(1)
		if !strings.HasPrefix(payload.State, "first") {
			return 200, jevPositive
		}
		return 200, jevNegative
	})
	out := e.review(t.Context(), p, cfg, "first"+strings.Repeat("word ", 200), nil)
	require.Equal(t, "review", out.Result)
	assert.Empty(t, out.Penalties)
	assert.True(t, omniCount.Load() > 1 && jevCount.Load() > 1)
}
