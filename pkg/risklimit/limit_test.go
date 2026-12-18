package risklimit

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func redisFixture(t *testing.T, server *miniredis.Miniredis) *redisStore {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1, ReadTimeout: 2 * time.Minute, PoolTimeout: 2 * time.Minute})
	t.Cleanup(func() { _ = client.Close() })
	// The Lua interpreter used by miniredis runs serialized in the Go race
	// detector. Keep the queue timeout separate from the production budget.
	return &redisStore{client: client, timeout: 2 * time.Minute}
}

func TestAccountAdmission(t *testing.T) {
	for _, mode := range []string{"single", "redis"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Date(2026, 6, 1, 23, 59, 59, 0, time.UTC)
			var store coordinator = &memoryStore{accounts: map[account]*state{}, now: func() time.Time { return now }}
			advance := func(d time.Duration) { now = now.Add(d) }
			if mode == "redis" {
				server := miniredis.RunT(t)
				store = redisFixture(t, server)
				server.SetTime(now)
				advance = func(d time.Duration) {
					now = now.Add(d)
					server.SetTime(now)
					server.FastForward(d)
				}
			}
			ctx := t.Context()
			cfg := riskcfg.Limits{Mode: mode, Business: 2, Review: 1, Rate: 10, Burst: 2}
			base := reservation{account: account{site: 1, user: 5}, limits: cfg}
			reserve := func(id string, review bool) (*Lease, error) {
				slot := base
				slot.id, slot.review = id, review
				return acquire(ctx, store, slot)
			}
			request, err := reserve("key-one", false)
			require.NoError(t, err)
			defer request.Release()
			review, err := reserve("key-one", true)
			require.NoError(t, err)
			defer review.Release()

			other := base
			other.id = "key-one"
			other.site = 2
			otherSite, err := acquire(ctx, store, other)
			require.NoError(t, err)
			defer otherSite.Release()
			other.site, other.user = 1, 6
			otherUser, err := acquire(ctx, store, other)
			require.NoError(t, err)
			defer otherUser.Release()

			waiting, err := reserve("key-two", false)
			require.NoError(t, err)
			defer waiting.Release()
			_, err = reserve("key-two", true)
			require.ErrorIs(t, err, ErrConcurrency)
			assert.Equal(t, 1, RetryAfter(err))
			_, err = reserve("key-three", false)
			require.ErrorIs(t, err, ErrConcurrency)
			waiting.Release()
			waiting.Release()
			require.False(t, waiting.Valid(ctx))
			select {
			case <-waiting.Lost():
				t.Fatal("normal release triggered lease loss")
			default:
			}
			_, err = reserve("key-two", false)
			require.ErrorIs(t, err, errUnavailable, "completed request IDs cannot be replayed")
			review.Release()
			// A retry may need a second review without a second ingress token.
			retry, err := reserve("key-one", true)
			require.NoError(t, err)
			review.Release()
			assert.True(t, retry.Valid(ctx))
			retry.Release()

			_, err = reserve("key-three", false)
			require.ErrorIs(t, err, ErrRate)
			assert.Equal(t, 1, RetryAfter(err))
			assert.True(t, request.Valid(ctx))
			s, err := store.apply(ctx, inspect, base)
			require.NoError(t, err)
			assert.Equal(t, usage{Business: 1, Accepted: 2, BusinessLimited: 1, RateLimited: 1}, s)
			base.review = true
			s, err = store.apply(ctx, inspect, base)
			require.NoError(t, err)
			assert.EqualValues(t, 1, s.ReviewLimited)
			assert.Zero(t, s.Review)
			base.review = false

			// Denied, canceled and released requests cannot refund a token.
			advance(99999 * time.Microsecond)
			_, err = reserve("key-four", false)
			require.ErrorIs(t, err, ErrRate)
			advance(time.Microsecond)
			next, err := reserve("key-five", false)
			require.NoError(t, err)
			defer next.Release()
			advance(900 * time.Millisecond)
			s, err = store.apply(ctx, inspect, base)
			require.NoError(t, err)
			assert.Equal(t, usage{Business: 2, Tokens: 2}, s, "midnight only resets counters")
			_, err = reserve("sse-overflow", false)
			require.ErrorIs(t, err, ErrConcurrency)
		})
	}
}

func TestRedisLeaseExpiryAndLateRelease(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	now := time.Now().Truncate(time.Second)
	server.SetTime(now)
	first, second := redisFixture(t, server), redisFixture(t, server)
	old := reservation{
		account: account{site: 3, user: 4, review: true}, id: "same-request", owner: "old-lease",
		limits: riskcfg.Limits{Mode: "redis", Business: 1, Review: 1, Rate: 1, Burst: 1},
	}
	_, err := first.apply(ctx, take, old)
	require.NoError(t, err)
	_, err = second.apply(ctx, take, old)
	require.NoError(t, err, "replaying a known operation must be idempotent")
	replacement := old
	replacement.owner = "new-lease"
	_, err = second.apply(ctx, take, replacement)
	require.ErrorIs(t, err, errUnavailable)
	// Simulate a crash, with no release or renewal.
	server.SetTime(now.Add(old.ttl()))
	server.FastForward(old.ttl())
	_, err = first.apply(ctx, renew, old)
	require.ErrorIs(t, err, errUnavailable)
	_, err = second.apply(ctx, take, replacement)
	require.NoError(t, err)
	_, err = first.apply(ctx, release, old)
	require.NoError(t, err)
	_, err = second.apply(ctx, renew, replacement)
	require.NoError(t, err)

	// Loss of all keys after failover must invalidate existing leases.
	server.FlushAll()
	_, err = second.apply(ctx, renew, replacement)
	require.ErrorIs(t, err, errUnavailable)
}

func TestRedisReviewOutageDoesNotReleaseBusiness(t *testing.T) {
	server := miniredis.RunT(t)
	ctx := t.Context()
	relay, review := redisFixture(t, server), redisFixture(t, server)
	r := reservation{
		account: account{site: 0, user: 4}, id: "req",
		limits: riskcfg.Limits{Mode: "redis", Business: 1, Review: 1, Rate: 1, Burst: 1},
	}
	b, err := acquire(ctx, relay, r)
	require.NoError(t, err)
	defer b.Release()
	r.review = true
	a, err := acquire(ctx, review, r)
	require.NoError(t, err)
	defer a.Release()
	require.NoError(t, review.client.Close())
	assert.False(t, a.Valid(ctx))
	select {
	case <-a.Lost():
	default:
		t.Fatal("lost review did not notify its waiter")
	}
	require.True(t, b.Valid(ctx))
	r.id = "another"
	_, err = acquire(ctx, review, r)
	require.ErrorIs(t, err, errUnavailable)
	assert.Zero(t, RetryAfter(err))
	r.review = false
	_, err = acquire(ctx, relay, r)
	require.ErrorIs(t, err, ErrConcurrency)
	server.SetError("READONLY promoted replica is not writable")
	assert.False(t, b.Valid(ctx))
	server.SetError("")
	assert.False(t, b.Valid(ctx), "reconnection must not revive a lost lease")
}

func TestAdmissionRequiresExplicitModes(t *testing.T) {
	ctx := t.Context()
	limits := riskcfg.Limits{}
	_, err := Acquire(ctx, 0, 4, "missing-mode", limits, false)
	require.ErrorIs(t, err, errUnavailable, "malformed admission state must not grant access")
	limits.Mode = "disabled"
	disabled, err := Acquire(ctx, 0, 0, "", limits, false)
	require.NoError(t, err)
	assert.True(t, disabled.Valid(ctx))
	disabled.Release()

	limits.Mode = "redis"
	limits.Business, limits.Review, limits.Rate, limits.Burst = 32, 8, 10, 8
	old := common.RedisEnabled
	t.Cleanup(func() { common.RedisEnabled = old })
	common.RedisEnabled = false
	_, err = Acquire(ctx, 7, 4, "req", limits, false)
	require.ErrorIs(t, err, errUnavailable)
	_, err = Acquire(ctx, 7, 4, "req", limits, true)
	require.ErrorIs(t, err, errUnavailable)
	limits.Mode = "single"
	requestID := common.NewRequestId()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = Acquire(canceled, 7, 4, requestID, limits, false)
	require.ErrorIs(t, err, context.Canceled)
	valid, err := Acquire(ctx, 7, 4, requestID, limits, false)
	require.NoError(t, err)
	defer valid.Release()
	u, err := Usage(ctx, 7, 4, limits)
	require.NoError(t, err)
	assert.EqualValues(t, 1, u.(usage).Business)
}

// A deterministic coordinator with the same external lease lifetime. The
// simulated stream runs across several TTLs, then renewal stops succeeding.
type expiringCoordinator struct {
	mu      sync.Mutex
	expiry  time.Time
	offline bool
}

func (s *expiringCoordinator) setOffline(offline bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.offline = offline
}

func (s *expiringCoordinator) apply(_ context.Context, op operation, r reservation) (usage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.offline || op == renew && !time.Now().Before(s.expiry) {
		return usage{}, errUnavailable
	}
	s.expiry = time.Now().Add(r.ttl())
	return usage{}, nil
}

func TestLeaseRenewalThroughLongStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &expiringCoordinator{}
		r := reservation{account: account{site: 1, user: 2}, id: "sse", limits: riskcfg.Limits{Mode: "redis"}}
		lease, err := acquire(t.Context(), store, r)
		require.NoError(t, err)
		defer lease.Release()
		synctest.Wait()
		// Virtual time jumps only when all in-bubble goroutines are blocked.
		<-time.After(3 * r.ttl())
		synctest.Wait()
		require.True(t, lease.Valid(t.Context()))
		store.setOffline(true)
		<-lease.Lost()
		store.setOffline(false)
		assert.False(t, lease.Valid(t.Context()))
	})
}
