package risklimit

import (
	"context"
	"io"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

// Run the actual Lua commands, but lose the caller's reply at a precisely
// controlled point after the write. Cleanup must work with a fresh budget.
type interruptedAdmission struct {
	coordinator
	cancel context.CancelFunc
	ops    []operation
}

func (s *interruptedAdmission) apply(ctx context.Context, op operation, r reservation) (usage, error) {
	s.ops = append(s.ops, op)
	u, err := s.coordinator.apply(ctx, op, r)
	if err != nil || op == release {
		return u, err
	}
	if s.cancel != nil {
		s.cancel()
		return u, nil
	}
	return usage{}, io.ErrUnexpectedEOF
}

func TestInterruptedRedisAcquisitionReleasesSlotWithoutRefund(t *testing.T) {
	for _, tc := range []struct {
		name           string
		review, cancel bool
		ops            []operation
	}{
		{"business reply and confirmation lost", false, false, []operation{take, renew, release}},
		{"review reply lost", true, false, []operation{take, release}},
		{"business cancelled at grant", false, true, []operation{take, release}},
		{"review cancelled at grant", true, true, []operation{take, release}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := miniredis.RunT(t)
			server.SetTime(time.Unix(1782000000, 0))
			s := redisFixture(t, server)
			interrupted := &interruptedAdmission{coordinator: s}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				interrupted.cancel = cancel
			}
			r := reservation{account: account{site: 8, user: 4, review: tc.review}, id: "lost",
				limits: riskcfg.Limits{Mode: "redis", Business: 1, Review: 1, Rate: 1, Burst: 2}}
			lease, err := acquire(ctx, interrupted, r)
			require.Error(t, err)
			require.Nil(t, lease)
			require.Zero(t, RetryAfter(err))
			require.Equal(t, tc.ops, interrupted.ops)
			got, err := s.apply(t.Context(), inspect, r)
			require.NoError(t, err)
			if tc.review {
				require.Equal(t, usage{}, got)
			} else {
				require.Equal(t, usage{Accepted: 1, Tokens: 1}, got)
				_, err = acquire(t.Context(), s, r)
				require.ErrorIs(t, err, errUnavailable)
			}
			r.id = "replacement"
			next, err := acquire(t.Context(), s, r)
			require.NoError(t, err)
			next.Release()
		})
	}
}

func TestRedisRenewalDetectsClockRollbackAndIncompleteBucket(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	now := time.Unix(1782000000, 0)
	server.SetTime(now)
	s := redisFixture(t, server)
	r := reservation{account: account{site: 8, user: 4}, id: "live", owner: "owner",
		limits: riskcfg.Limits{Mode: "redis", Business: 2, Review: 1, Rate: 1, Burst: 1}}
	_, err := s.apply(ctx, take, r)
	require.NoError(t, err)
	server.SetTime(now.Add(500 * time.Millisecond))
	_, err = s.apply(ctx, renew, r)
	require.NoError(t, err)
	server.SetTime(now.Add(400 * time.Millisecond))
	_, err = s.apply(ctx, renew, r)
	require.ErrorIs(t, err, errUnavailable)
	server.SetTime(now.Add(time.Second))
	stats, err := s.apply(ctx, inspect, r)
	require.NoError(t, err)
	require.Equal(t, float64(1), stats.Tokens, "renewal must not discard fractional refill")

	const key = "risk:v1:{8:4}:relay:state"
	require.NoError(t, s.client.HDel(ctx, key, "tokens").Err())
	_, err = s.apply(ctx, renew, r)
	require.ErrorIs(t, err, errUnavailable)
	_, err = s.apply(ctx, release, r)
	require.NoError(t, err)
	require.NoError(t, s.client.HDel(ctx, key, "last").Err())
	r.id = "new"
	_, err = s.apply(ctx, take, r)
	require.ErrorIs(t, err, errUnavailable, "partial state cannot grant a fresh bucket")
}

func TestSingleUsageDoesNotRefillLiveBucket(t *testing.T) {
	now := time.Unix(1782000000, 0)
	s := &memoryStore{accounts: make(map[account]*state), now: func() time.Time { return now }}
	r := reservation{account: account{site: 1, user: 2}, id: "first", owner: "first",
		limits: riskcfg.Limits{Mode: "single", Business: 2, Review: 1, Rate: 1, Burst: 1}}
	_, err := s.apply(t.Context(), take, r)
	require.NoError(t, err)
	now = now.Add(100 * time.Millisecond)
	view := r
	view.limits.Rate = 100
	_, err = s.apply(t.Context(), inspect, view)
	require.NoError(t, err)
	r.id = "second"
	_, err = s.apply(t.Context(), take, r)
	require.ErrorIs(t, err, ErrRate)
}

func TestSingleIdleCleanupHonorsReplayWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &memoryStore{accounts: make(map[account]*state), now: time.Now}
		r := reservation{account: account{site: 1, user: 2}, id: "long-stream",
			limits: riskcfg.Limits{Mode: "single", Business: 1, Review: 1, Rate: 1, Burst: 1}}
		lease, err := acquire(t.Context(), s, r)
		require.NoError(t, err)
		time.Sleep(24*time.Hour - time.Second)
		lease.Release()
		time.Sleep(time.Second)
		synctest.Wait()
		_, err = acquire(t.Context(), s, r)
		require.ErrorIs(t, err, errUnavailable)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Empty(t, s.accounts)
	})
}

func TestCloseOnlyClosesDedicatedAdmissionPools(t *testing.T) {
	server := miniredis.RunT(t)
	parent := redis.NewClient(&redis.Options{Addr: server.Addr()})
	old, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = parent, true
	defer func() {
		Close()
		common.RDB, common.RedisEnabled = old, enabled
		_ = parent.Close()
	}()
	business, err := redisPool(false)
	require.NoError(t, err)
	review, err := redisPool(true)
	require.NoError(t, err)
	require.NotSame(t, business.client, review.client)
	require.NoError(t, business.client.Ping(t.Context()).Err())
	require.NoError(t, review.client.Ping(t.Context()).Err())
	Close()
	Close()
	require.Error(t, business.client.Ping(t.Context()).Err())
	require.Error(t, review.client.Ping(t.Context()).Err())
	require.NoError(t, parent.Ping(t.Context()).Err())
}

func TestRedisMissingSlotIndexIsNotAvailableCapacity(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	now := time.Unix(1782000000, 0)
	server.SetTime(now)
	s := redisFixture(t, server)
	r := reservation{account: account{site: 8, user: 4}, id: "owner", owner: "nonce", limits: riskcfg.Limits{Mode: "redis", Business: 1, Review: 1, Rate: 1, Burst: 1}}
	_, err := s.apply(ctx, take, r)
	require.NoError(t, err)
	const index = "risk:v1:{8:4}:relay:slots"
	require.True(t, server.Del(index))
	server.SetTime(now.Add(time.Second))
	replacement := r
	replacement.id, replacement.owner = "replacement", "replacement-nonce"
	_, err = s.apply(ctx, take, replacement)
	require.ErrorIs(t, err, errUnavailable)
	require.Zero(t, RetryAfter(err))
	_, err = s.apply(ctx, release, r)
	require.NoError(t, err)
	_, err = s.apply(ctx, take, replacement)
	require.ErrorIs(t, err, errUnavailable)
	server.SetTime(now.Add(r.ttl()))
	server.FastForward(r.ttl())
	_, err = s.apply(ctx, take, replacement)
	require.NoError(t, err, "the index must heal when all old leases have expired")
	_, err = s.apply(ctx, release, r)
	require.NoError(t, err)
	_, err = s.apply(ctx, renew, replacement)
	require.NoError(t, err)
}

func TestRedisSlotFenceAllowsBoundedStaleCleanup(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	now := time.Unix(1782000000, 0)
	server.SetTime(now)
	s := redisFixture(t, server)
	r := reservation{account: account{site: 8, user: 4, review: true}, owner: "nonce",
		limits: riskcfg.Limits{Mode: "redis", Business: 1, Review: 24, Rate: 1, Burst: 1}}
	for i := range 24 {
		r.id = strconv.Itoa(i)
		_, err := s.apply(ctx, take, r)
		require.NoError(t, err)
	}
	// Crash without releases. The expired members outnumber a cleanup batch.
	server.SetTime(now.Add(r.ttl()))
	server.FastForward(r.ttl())
	for _, id := range []string{"new-1", "new-2"} {
		r.id = id
		_, err := s.apply(ctx, take, r)
		require.NoError(t, err)
		_, err = s.apply(ctx, renew, r)
		require.NoError(t, err)
	}
	stats, err := s.apply(ctx, inspect, r)
	require.NoError(t, err)
	require.Equal(t, usage{Review: 2}, stats)
}
