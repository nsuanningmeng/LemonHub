package model

import (
	"context"
	"errors"
	"sync"
	"time"
)

// A caller must never receive a snapshot taken before it joined. Each map
// entry represents a running read. Only callers waiting for the NEXT read
// share a batch. When the key becomes idle, nothing is retained.
type riskReadBatches[K comparable, V any] struct {
	query func(context.Context, K) (V, error)
	mu    sync.Mutex
	next  map[K]*pendingRiskRead[V]
}

type pendingRiskRead[V any] struct {
	waiters int
	latest  time.Time
	cancel  context.CancelFunc
	done    chan struct{}
	value   V
	err     error
}

func (g *riskReadBatches[K, V]) direct(ctx context.Context, key K) (V, error) {
	value, err := g.query(ctx, key)
	// A driver or post-query hook can finish successfully after cancellation.
	if cause := ctx.Err(); cause != nil {
		var zero V
		return zero, cause
	}
	return value, err
}

func (g *riskReadBatches[K, V]) read(ctx context.Context, key K) (V, error) {
	var zero V
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	g.mu.Lock()
	b, busy := g.next[key]
	if !busy {
		// Bound coordination memory even with many distinct users. Overflow
		// uses an independent, fresh read on the same limited SQL pool.
		if len(g.next) >= 128 {
			g.mu.Unlock()
			return g.direct(ctx, key)
		}
		if g.next == nil {
			g.next = make(map[K]*pendingRiskRead[V])
		}
		g.next[key] = nil
		g.mu.Unlock()
		defer g.advance(key)
		return g.direct(ctx, key)
	}

	deadline, _ := ctx.Deadline()
	if b == nil {
		b = &pendingRiskRead[V]{done: make(chan struct{}), latest: deadline}
		g.next[key] = b
	} else if deadline.IsZero() || !b.latest.IsZero() && deadline.After(b.latest) {
		b.latest = deadline
	}
	b.waiters++
	g.mu.Unlock()

	select {
	case <-ctx.Done():
		var cancel context.CancelFunc
		g.mu.Lock()
		b.waiters--
		if b.waiters == 0 {
			cancel = b.cancel
			if cancel == nil {
				// Still queued. Keep the active key but discard this batch.
				g.next[key] = nil
			}
		}
		g.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return zero, ctx.Err()
	case <-b.done:
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return b.value, b.err
	}
}

func (g *riskReadBatches[K, V]) advance(key K) {
	g.mu.Lock()
	b := g.next[key]
	if b == nil {
		delete(g.next, key)
		g.mu.Unlock()
		return
	}
	// Detach under the lock before starting SQL. A caller arriving from this
	// point forward will wait for another read, even if this one is slow.
	g.next[key] = nil
	var ctx context.Context
	if b.latest.IsZero() {
		ctx, b.cancel = context.WithCancel(context.Background())
	} else {
		ctx, b.cancel = context.WithDeadline(context.Background(), b.latest)
	}
	g.mu.Unlock()

	// The previous caller can now return immediately. No request owns the
	// shared query or extends another caller's individual time budget.
	go func() {
		defer g.advance(key)
		defer close(b.done)
		defer b.cancel()
		defer func() {
			if recover() != nil {
				b.err = errors.New("content risk lookup failed")
			}
		}()
		b.value, b.err = g.query(ctx, key)
	}()
}
