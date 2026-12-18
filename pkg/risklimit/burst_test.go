package risklimit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Freeze Redis time at the admission barrier. Four gateway coordinators use
// independent connections to the same server. No review or business slot is
// released until every request has an admission result.
func TestFourReplicaBurst(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		burst, business                        int
		health                                 bool
		rateRejected, reviewRejected, admitted int
	}{
		{"healthy", 8, 32, true, 492, 0, 8},
		{"unavailable", 8, 32, false, 492, 0, 8},
		{"unavailable-expanded-burst", 16, 32, false, 484, 0, 16},
		{"review-cap-only", 500, 500, true, 0, 492, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			server := miniredis.RunT(t)
			server.SetTime(time.Now().Truncate(time.Second))
			var gateways [4]*redisStore
			for i := range gateways {
				gateways[i] = redisFixture(t, server)
			}
			cfg := riskcfg.Limits{Mode: "redis", Business: tc.business, Review: 8, Rate: 10, Burst: tc.burst}
			base := reservation{account: account{site: 1, user: 2}, limits: cfg}
			start := make(chan struct{})
			var ready, done sync.WaitGroup
			errs := make([]error, 500)
			for key := range 50 {
				for req := range 10 {
					idx := key*10 + req
					s := gateways[idx%len(gateways)]
					ready.Add(1)
					done.Go(func() {
						r := base
						r.id = fmt.Sprintf("request-%d-%d", key, req)
						r.owner = fmt.Sprintf("lease-%d", idx)
						ready.Done()
						<-start
						_, errs[idx] = s.apply(ctx, take, r)
						if errs[idx] == nil && tc.health {
							r.review = true
							r.owner = fmt.Sprintf("review-%d", idx)
							_, errs[idx] = s.apply(ctx, take, r)
						}
					})
				}
			}
			ready.Wait()
			close(start)
			done.Wait()
			var admitted, rateRejected, reviewRejected int
			for _, err := range errs {
				switch {
				case err == nil:
					admitted++
				case errors.Is(err, ErrRate):
					rateRejected++
				case errors.Is(err, ErrConcurrency):
					reviewRejected++
				default:
					require.NoError(t, err)
				}
			}
			assert.Equal(t, tc.admitted, admitted)
			assert.Equal(t, tc.rateRejected, rateRejected)
			assert.Equal(t, tc.reviewRejected, reviewRejected)
			stats, err := gateways[0].apply(ctx, inspect, base)
			require.NoError(t, err)
			assert.EqualValues(t, tc.burst, stats.Business)
			assert.EqualValues(t, tc.burst, stats.Accepted)
			assert.EqualValues(t, tc.rateRejected, stats.RateLimited)
			assert.Zero(t, stats.Tokens)
			base.review = true
			stats, err = gateways[3].apply(ctx, inspect, base)
			require.NoError(t, err)
			expected := 0
			if tc.health {
				expected = tc.admitted
			}
			assert.EqualValues(t, expected, stats.Review)
			assert.EqualValues(t, tc.reviewRejected, stats.ReviewLimited)
		})
	}
}

// An ambiguous reply cannot authorize a send. Retrying the exact same
// operation at the coordinator must not consume another token.
type lostReply struct {
	redis.Hook
	drop bool
}

func (h *lostReply) BeforeProcess(ctx context.Context, _ redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (h *lostReply) AfterProcess(_ context.Context, cmd redis.Cmder) error {
	if h.drop && cmd.Err() == nil && (cmd.Name() == "evalsha" || cmd.Name() == "eval") {
		h.drop = false
		return context.DeadlineExceeded
	}
	return nil
}

func TestAmbiguousRedisReply(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	now := time.Now().Truncate(time.Second)
	server.SetTime(now)
	store := redisFixture(t, server)
	store.client.AddHook(&lostReply{drop: true})
	r := reservation{account: account{site: 0, user: 42}, id: "request", owner: "one",
		limits: riskcfg.Limits{Mode: "redis", Business: 2, Review: 2, Rate: 1, Burst: 2}}
	_, err := store.apply(ctx, take, r)
	require.ErrorIs(t, err, errUnavailable)
	assert.Zero(t, RetryAfter(err))
	_, err = store.apply(ctx, take, r)
	require.NoError(t, err)
	s, err := store.apply(ctx, inspect, r)
	require.NoError(t, err)
	assert.Equal(t, usage{Business: 1, Accepted: 1, Tokens: 1}, s)
	server.SetTime(now.Add(-time.Second))
	_, err = store.apply(ctx, renew, r)
	require.ErrorIs(t, err, errUnavailable)
	server.SetTime(now)
	_, err = store.apply(ctx, release, r)
	require.NoError(t, err)
	_, err = store.apply(ctx, take, r)
	require.ErrorIs(t, err, errUnavailable)
	s, err = store.apply(ctx, inspect, r)
	require.NoError(t, err)
	assert.Equal(t, usage{Accepted: 1, Tokens: 1}, s)
}

func TestRefillAcrossReplicas(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	start := time.Unix(1782000000, 0)
	server.SetTime(start)
	var gateways [4]*redisStore
	for i := range gateways {
		gateways[i] = redisFixture(t, server)
	}
	r := reservation{
		account: account{site: 6, user: 7},
		limits:  riskcfg.Limits{Mode: "redis", Business: 1, Review: 1, Rate: 10, Burst: 2},
	}
	// Every accepted request releases its slot immediately. Moving to another
	// gateway or waiting just short of a refill must not buy another token.
	for i, step := range []struct {
		us       int64
		gateway  int
		accepted bool
	}{
		{0, 0, true}, {0, 1, true}, {0, 2, false},
		{99999, 3, false}, {100000, 2, true}, {150000, 0, false},
		{200000, 3, true}, {200000, 2, false},
		{1000000, 0, true}, {1000000, 2, true}, {1000000, 1, false},
	} {
		server.SetTime(start.Add(time.Duration(step.us) * time.Microsecond))
		r.id, r.owner = fmt.Sprint("req", i), fmt.Sprint("lease", i)
		_, err := gateways[step.gateway].apply(ctx, take, r)
		if !step.accepted {
			require.ErrorIs(t, err, ErrRate)
			continue
		}
		require.NoError(t, err)
		_, err = gateways[step.gateway].apply(ctx, release, r)
		require.NoError(t, err)
	}
	s, err := gateways[3].apply(ctx, inspect, r)
	require.NoError(t, err)
	assert.Equal(t, usage{Accepted: 6, RateLimited: 5}, s)
}
