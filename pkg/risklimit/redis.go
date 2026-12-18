package risklimit

import (
	"context"
	"crypto/tls"
	_ "embed"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

//go:embed admission.lua
var script string

var admission = redis.NewScript(script)

type redisStore struct {
	client         *redis.Client
	timeout        time.Duration
	releaseTimeout time.Duration
}

var pools struct {
	sync.Mutex
	parent   *redis.Client
	business *redisStore
	review   *redisStore
}

// Close releases the dedicated admission pools after HTTP handlers and
// review workers have drained. The application owns the parent Redis client.
func Close() {
	pools.Lock()
	defer pools.Unlock()
	if pools.parent != nil {
		_ = pools.business.client.Close()
		_ = pools.review.client.Close()
		pools.parent, pools.business, pools.review = nil, nil, nil
	}
}

// Use dedicated pools so waiting for a review lease cannot occupy a
// connection needed for business admission, authentication or billing.
func redisPool(review bool) (*redisStore, error) {
	if !common.RedisEnabled || common.RDB == nil {
		return nil, errUnavailable
	}
	pools.Lock()
	defer pools.Unlock()
	if pools.parent != common.RDB {
		if pools.parent != nil {
			_ = pools.business.client.Close()
			_ = pools.review.client.Close()
		}
		pools.parent = common.RDB
		pools.business = newRedisStore(common.RDB, 200*time.Millisecond)
		pools.review = newRedisStore(common.RDB, 100*time.Millisecond)
	}
	if review {
		return pools.review, nil
	}
	return pools.business, nil
}

func newRedisStore(parent *redis.Client, timeout time.Duration) *redisStore {
	options := *parent.Options()
	options.MaxRetries = -1
	options.PoolTimeout = timeout
	options.ReadTimeout = timeout
	options.WriteTimeout = timeout
	options.MinIdleConns = 0
	// The go-redis v8 default TLS dialer ignores the caller's deadline.
	dialer := &net.Dialer{Timeout: timeout}
	options.Dialer = dialer.DialContext
	if options.TLSConfig != nil {
		options.Dialer = (&tls.Dialer{NetDialer: dialer, Config: options.TLSConfig}).DialContext
	}
	return &redisStore{client: redis.NewClient(&options), timeout: timeout, releaseTimeout: 25 * time.Millisecond}
}

func (s *redisStore) apply(ctx context.Context, op operation, r reservation) (usage, error) {
	timeout := s.timeout
	if op == release && s.releaseTimeout > 0 {
		timeout = min(timeout, s.releaseTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	prefix := fmt.Sprintf("risk:v1:{%d:%d}:", r.site, r.user)
	if r.review {
		prefix += "review:"
	} else {
		prefix += "relay:"
	}
	keys := []string{prefix + "slots", prefix + "state", prefix + "owner:" + r.id}
	rate := r.limits.Rate
	if r.review {
		rate = 0 // Review slots never spend an ingress token.
	}
	values, err := admission.Run(ctx, s.client, keys, string(op), r.id, r.owner, r.capacity(),
		rate, r.limits.Burst, r.ttl().Milliseconds()).Int64Slice()
	if err != nil {
		return usage{}, fmt.Errorf("%w: %w", errUnavailable, err)
	}
	if len(values) == 0 {
		return usage{}, errUnavailable
	}
	switch values[0] {
	case 1:
		return usage{}, ErrRate
	case 2:
		return usage{}, ErrConcurrency
	case 0:
		if op != inspect && len(values) == 1 {
			return usage{}, nil
		}
		if op == inspect && len(values) == 6 {
			if r.review {
				return usage{Review: values[1], ReviewLimited: values[5]}, nil
			}
			return usage{
				Business: values[1], Tokens: float64(values[2]) / scale, Accepted: values[3],
				RateLimited: values[4], BusinessLimited: values[5],
			}, nil
		}
	}
	return usage{}, errUnavailable
}
