// Package risklimit enforces per-account admission before relay and review.
// Only authenticated site and account IDs and a server-generated request ID
// belong here. Never pass a key, model, IP, or client-supplied ID.
package risklimit

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

var (
	ErrRate        = errors.New("account rate limit reached")
	ErrConcurrency = errors.New("account concurrency limit reached")
	errUnavailable = errors.New("account admission unavailable")
)

// Both exhaustion of an in-flight limit and waiting for one token at >=1/s
// warrant a brief backoff. HTTP Retry-After delta-seconds must be integral.
func RetryAfter(err error) int {
	if errors.Is(err, ErrRate) || errors.Is(err, ErrConcurrency) {
		return 1
	}
	return 0
}

type account struct {
	site, user int
	review     bool
}

type reservation struct {
	account
	id, owner string
	limits    riskcfg.Limits
}

func (r reservation) capacity() int {
	if r.review {
		return r.limits.Review
	}
	return r.limits.Business
}

func (r reservation) ttl() time.Duration {
	if r.review {
		return 3 * time.Second
	}
	return 15 * time.Second
}

type usage struct {
	Business        int64   `json:"business"`
	Review          int64   `json:"review"`
	Tokens          float64 `json:"tokens"`
	Accepted        int64   `json:"accepted"`
	RateLimited     int64   `json:"rate_limited"`
	BusinessLimited int64   `json:"business_limited"`
	ReviewLimited   int64   `json:"review_limited"`
}

type operation string

const (
	take    operation = "take"
	release operation = "release"
	renew   operation = "renew"
	inspect operation = "inspect"

	scale = 1_000_000 // microtokens, refilled using elapsed microseconds
)

type coordinator interface {
	apply(context.Context, operation, reservation) (usage, error)
}

func resolve(limits riskcfg.Limits, review bool) (coordinator, error) {
	switch limits.Mode {
	case "disabled":
		return nil, nil
	case "single", "redis":
		for _, n := range []int{limits.Rate, limits.Burst, limits.Business, limits.Review} {
			if n < 1 || n > 1_000_000 {
				return nil, errUnavailable
			}
		}
		if limits.Mode == "single" {
			return &local, nil
		}
		return redisPool(review)
	default:
		return nil, errUnavailable
	}
}

// A Lease owns one slot until released. The admission context covers only
// acquisition; the caller must defer Release for the full request/decision.
type Lease struct {
	store coordinator
	slot  reservation
	done  chan struct{}
	lost  chan struct{}
	stop  sync.Once
	free  sync.Once
}

func Acquire(ctx context.Context, siteID, userID int, requestID string, limits riskcfg.Limits, review bool) (*Lease, error) {
	store, err := resolve(limits, review)
	if err != nil {
		return nil, err
	}
	slot := reservation{
		account: account{siteID, userID, review},
		id:      requestID,
		limits:  limits,
	}
	return acquire(ctx, store, slot)
}

func acquire(ctx context.Context, store coordinator, slot reservation) (*Lease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if store == nil {
		return &Lease{}, nil
	}
	if slot.site < 0 || slot.user <= 0 || slot.id == "" || len(slot.id) > 128 {
		return nil, errUnavailable
	}
	slot.owner = rand.Text()
	err := confirmOwnership(ctx, store, take, slot)
	if err == nil {
		// A successful reply can race cancellation. Avoid returning a live
		// lease (and starting its heartbeat) to a caller that has timed out.
		err = ctx.Err()
	}
	if err != nil {
		// A dropped reply may have left a slot occupied despite an unconfirmed
		// admission. Try one bounded, nonce-checked release. A failed cleanup
		// still has a TTL and a spent ingress token is never refunded.
		var transport net.Error
		ambiguous := errors.As(err, &transport) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		if (ctx.Err() != nil || ambiguous) && !errors.Is(err, ErrRate) && !errors.Is(err, ErrConcurrency) {
			_, _ = store.apply(context.Background(), release, slot)
		}
		return nil, err
	}
	l := &Lease{store: store, slot: slot, done: make(chan struct{}), lost: make(chan struct{})}
	// Single-process slots live exactly as long as the owning process.
	if slot.limits.Mode == "redis" {
		go l.keepAlive()
	}
	return l, nil
}

// An ambiguous business reply can be reconciled once within the original
// admission deadline. Redis renew checks the nonce, slot, expiry and clock
// atomically. It can never create a missing lease or spend another token.
// A confirmed denial, missing state, review failure or cancellation is final.
func confirmOwnership(ctx context.Context, store coordinator, op operation, slot reservation) error {
	_, err := store.apply(ctx, op, slot)
	if err == nil || slot.review || slot.limits.Mode != "redis" || ctx.Err() != nil {
		return err
	}
	var timeout net.Error
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) &&
		!(errors.As(err, &timeout) && timeout.Timeout()) {
		return err
	}
	if _, checkErr := store.apply(ctx, renew, slot); checkErr != nil {
		return err
	}
	return ctx.Err()
}

func (l *Lease) keepAlive() {
	ticker := time.NewTicker(l.slot.ttl() / 3)
	defer ticker.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-ticker.C:
			if !l.Valid(context.Background()) {
				return
			}
		}
	}
}

// Lost closes on expiry or a failed ownership check. A normal Release
// must not cancel work following a committed decision. A
// review failure must only cancel the review, never the parent request.
func (l *Lease) Lost() <-chan struct{} {
	return l.lost
}

func (l *Lease) finish(lost bool) {
	l.stop.Do(func() {
		if lost {
			close(l.lost)
		}
		close(l.done)
	})
}

// Valid fences a send against expiry, failover, or an unknown write result.
// Never re-create a missing slot or charge the ingress token again.
func (l *Lease) Valid(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	if l.store == nil {
		return true
	}
	select {
	case <-l.done:
		return false
	default:
	}
	if err := confirmOwnership(ctx, l.store, renew, l.slot); err != nil {
		l.finish(true)
		return false
	}
	select {
	case <-l.done:
		return false
	default:
		return ctx.Err() == nil
	}
}

// Release is idempotent. Even a late release can only remove its own slot.
// The rate token is never refunded. Lost Redis replies rely on bounded TTLs.
func (l *Lease) Release() {
	if l == nil || l.store == nil {
		return
	}
	l.free.Do(func() {
		l.finish(false)
		_, _ = l.store.apply(context.Background(), release, l.slot)
	})
}

// Usage returns live slots and tokens, and counters since midnight UTC.
func Usage(ctx context.Context, siteID, userID int, limits riskcfg.Limits) (any, error) {
	var result usage
	for _, review := range []bool{false, true} {
		store, err := resolve(limits, review)
		if err != nil || store == nil {
			return result, err
		}
		s, err := store.apply(ctx, inspect, reservation{
			account: account{siteID, userID, review}, limits: limits,
		})
		if err != nil {
			return nil, err
		}
		if review {
			result.Review, result.ReviewLimited = s.Review, s.ReviewLimited
		} else {
			result = s
		}
	}
	return result, nil
}
