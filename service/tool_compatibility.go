package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"golang.org/x/sync/semaphore"
)

type ToolStrategy string

const (
	ToolNative  ToolStrategy = "native"
	ToolPrompt  ToolStrategy = "prompt"
	ToolRepair  ToolStrategy = "repair"
	ToolUnknown ToolStrategy = "unknown"
)

var ErrToolProbeBusy = errors.New("tool compatibility probes are at capacity")

// ToolKeyFingerprint identifies the credential even when channel keys are
// reordered. Keep the original HMAC challenge for persisted tool strategies.
func ToolKeyFingerprint(key string) string {
	return common.GenerateHMACWithKey([]byte(key), "LemonHub/channel-capability/v1")[:24]
}

type toolProbeCall struct {
	done     chan struct{}
	strategy ToolStrategy
	err      error
	waiters  int
}

type toolProbeGroup struct {
	slots      *semaphore.Weighted
	maxPending int
	maxWaiters int
	maxPerKey  int

	mu      sync.Mutex
	pending map[string]*toolProbeCall
	waiters int
}

var toolProbes = toolProbeGroup{
	slots:      semaphore.NewWeighted(8),
	maxPending: 24, // Eight active keys and sixteen queued.
	maxWaiters: 128,
	maxPerKey:  128,
	pending:    make(map[string]*toolProbeCall),
}

var finishedToolProbes atomic.Uint64

// LookupToolStrategy adapts follow-up history without triggering or waiting for
// detection when no tools are available for the current turn.
func LookupToolStrategy(ctx context.Context, key string, requestBytes int64) (ToolStrategy, error) {
	entry, err := readToolStrategy(ctx, key, requestBytes, true)
	if err != nil || entry.ExpiresAt <= time.Now().Unix() || entry.ProbeID != "" || entry.Strategy == "" {
		return ToolUnknown, err
	}
	return ToolStrategy(entry.Strategy), nil
}

func ResolveToolStrategy(ctx context.Context, key string, detect func(context.Context) ToolStrategy) (ToolStrategy, error) {
	return toolProbes.resolve(ctx, key, detect)
}

func (g *toolProbeGroup) resolve(ctx context.Context, key string, detect func(context.Context) ToolStrategy) (ToolStrategy, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		if ctx.Err() != nil {
			return ToolUnknown, ctx.Err()
		}
		g.mu.Lock()
		if g.pending[key] == nil {
			g.mu.Unlock()
			if result, hit, err := CachedToolStrategy(ctx, key, 0, nil); err != nil || hit {
				return result, err
			}
			// Recheck the group after I/O. Another request may now be probing.
			g.mu.Lock()
		}
		if call := g.pending[key]; call != nil {
			// A single popular model can borrow unused slots. As other
			// models arrive, share new admissions without evicting waiters.
			perKey := min(g.maxPerKey, max(16, g.maxWaiters/len(g.pending)))
			if call.waiters >= perKey || g.waiters >= g.maxWaiters {
				g.mu.Unlock()
				return ToolUnknown, ErrToolProbeBusy
			}
			call.waiters++
			g.waiters++
			g.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-call.done:
			}
			g.mu.Lock()
			call.waiters--
			g.waiters--
			g.mu.Unlock()
			if ctx.Err() != nil {
				return ToolUnknown, ctx.Err()
			}
			if errors.Is(call.err, context.Canceled) || errors.Is(call.err, context.DeadlineExceeded) {
				// The previous leader's request ended. A live waiter can take over.
				continue
			}
			return call.strategy, call.err
		}
		if len(g.pending) >= g.maxPending {
			g.mu.Unlock()
			return ToolUnknown, ErrToolProbeBusy
		}
		call := &toolProbeCall{done: make(chan struct{}), strategy: ToolUnknown}
		g.pending[key] = call
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			delete(g.pending, key)
			close(call.done)
			g.mu.Unlock()
		}()

		// Do not acquire a database lease until there is capacity to probe.
		queueCtx, stopWaiting := context.WithTimeout(ctx, time.Second)
		call.err = g.slots.Acquire(queueCtx, 1)
		stopWaiting()
		if call.err != nil {
			if ctx.Err() == nil {
				call.err = ErrToolProbeBusy
			}
			return ToolUnknown, call.err
		}
		defer g.slots.Release(1)
		call.strategy, call.err = resolveLeasedToolProbe(ctx, key, detect, true)
		return call.strategy, call.err
	}
}

// Only one local caller polls for a result owned by another instance. Its
// deadline also bounds the wait if a different instance dies with the lease.
func resolveLeasedToolProbe(ctx context.Context, key string, detect func(context.Context) ToolStrategy, waitOwner bool) (ToolStrategy, error) {
	for {
		now := time.Now()
		leaseUntil := now.Add(20 * time.Second)
		if deadline, ok := ctx.Deadline(); ok && deadline.After(leaseUntil) {
			leaseUntil = deadline.Add(10 * time.Second)
		}
		cached, probeID, err := model.GetOrClaimToolCompatibility(ctx, key, now.Unix(), leaseUntil.Unix())
		if err != nil {
			return ToolUnknown, err
		}
		if cached != "" {
			// A remote owner finished. Reload the actual expiry on the
			// next read instead of extending its lifetime locally.
			ForgetToolStrategy(key)
			return ToolStrategy(cached), nil
		}
		if probeID == "" {
			if !waitOwner {
				return ToolUnknown, nil
			}
			select {
			case <-ctx.Done():
				return ToolUnknown, ctx.Err()
			case <-time.After(500 * time.Millisecond):
				continue
			}
		}

		strategy, probeErr := runToolProbe(ctx, detect)
		ttl := toolStrategyTTL
		if strategy != ToolNative && strategy != ToolPrompt && strategy != ToolRepair {
			// Avoid repeatedly probing an unavailable provider on every request.
			strategy = ToolUnknown
			ttl = time.Minute
		}
		if ctx.Err() != nil {
			// Release the claim immediately so waiters can take over.
			strategy, ttl = ToolUnknown, 0
		}
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		expiresAt := time.Now().Add(ttl).Unix()
		err = model.FinishToolProbe(writeCtx, key, probeID, string(strategy), expiresAt)
		// A concurrent failure or lock may already have updated the row.
		// Warm the complete entry through the coalesced read path so a
		// later observation can fence even a read still in flight.
		ForgetToolStrategy(key)
		if err == nil && ttl > 0 {
			_, _ = readToolStrategy(writeCtx, key, 0, false)
		}
		cancel()
		if ctx.Err() != nil {
			return ToolUnknown, ctx.Err()
		}
		if err == nil {
			pruneExpiredToolStrategies(ctx)
		}
		return strategy, errors.Join(probeErr, err)
	}
}

// Rotate out stale channel/configuration hashes in bounded batches, even
// when all new strategies come from scheduled channel checks.
func pruneExpiredToolStrategies(ctx context.Context) {
	if ctx.Err() != nil || finishedToolProbes.Add(1)%64 != 0 {
		return
	}
	pruneCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	_ = model.PruneToolCompatibility(pruneCtx, time.Now().Add(-time.Minute).Unix())
}

// Keep the callback synchronous because it may hold the request's adaptor.
// An adaptor panic follows the normal inconclusive-result/lease release path.
func runToolProbe(ctx context.Context, detect func(context.Context) ToolStrategy) (strategy ToolStrategy, err error) {
	defer func() {
		if recover() != nil {
			strategy, err = ToolUnknown, errors.New("tool compatibility probe panicked")
		}
	}()
	return detect(ctx), nil
}

// InvalidateToolStrategy is best effort. A burst of upstream failures must
// neither queue writes nor invalidate a different strategy learned meanwhile.
func InvalidateToolStrategy(ctx context.Context, key string, expected ToolStrategy) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	toolStrategies.Lock()
	if toolStrategies.invalidating[key] != nil || len(toolStrategies.invalidating) >= 8 {
		toolStrategies.Unlock()
		return nil
	}
	pending := &toolStrategyRead{ready: make(chan struct{}), retry: true}
	toolStrategies.invalidating[key] = pending
	// Fence a SELECT already in flight. Later readers share pending even if
	// the cache evicts this key or another probe publishes during the write.
	toolStrategies.entries.Delete(key)
	toolStrategies.Unlock()
	defer func() {
		toolStrategies.Lock()
		toolStrategies.entries.Delete(key)
		delete(toolStrategies.invalidating, key)
		close(pending.ready)
		toolStrategies.Unlock()
	}()

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	now := time.Now()
	return model.InvalidateToolCompatibility(ctx, key, string(expected), now.Unix(), now.Add(time.Minute).Unix())
}

// Only new or conflicting evidence needs storage. Keep this synchronous but
// bounded on the exceptional path so the next turn immediately sees a change.
var toolObservationSlots = semaphore.NewWeighted(4)

func ObserveToolStrategy(target model.ToolCompatibility, expected ToolStrategy, reason string) {
	if target.ChannelID <= 0 || target.CacheKey == "" {
		return
	}
	now := time.Now().Unix()
	toolStrategies.Lock()
	read, found := toolStrategies.entries.Peek(target.CacheKey)
	if found && read.ready == nil && read.entry.ExpiresAt > now {
		entry := read.entry
		if entry.Locked || reason == "" && entry.ChannelID > 0 && entry.Failures == 0 && entry.Strategy != "" && entry.Strategy != "unknown" ||
			reason != "" && entry.Strategy == "prompt" && entry.Failures >= 2 && entry.ObservedAt > now-60 {
			toolStrategies.Unlock()
			return
		}
	}
	toolStrategies.Unlock()
	if !toolObservationSlots.TryAcquire(1) {
		return
	}
	defer toolObservationSlots.Release(1)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if model.RecordToolObservation(ctx, target, string(expected), reason, now) == nil {
		ForgetToolStrategy(target.CacheKey)
	}
}
