package service

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/samber/hot/pkg/lru"
	"golang.org/x/sync/semaphore"
)

const (
	toolLookupBytes     = 64 << 20
	toolStrategyTTL     = 7 * 24 * time.Hour
	toolRefreshWindow   = time.Hour
	toolRefreshCooldown = 10 * time.Minute
)

// The local cache contains hashed identities only. Limit how long another
// instance's correction can go unnoticed, even for frequently accessed keys.
type toolStrategyRead struct {
	ready chan struct{}
	entry model.ToolCompatibility
	err   error
	retry bool
	until time.Time
}

var toolStrategies = struct {
	sync.Mutex
	entries      *lru.LRUCache[string, *toolStrategyRead]
	invalidating map[string]*toolStrategyRead
	reading      int
	waiting      int
	bytes        int64
}{
	entries:      lru.NewLRUCache[string, *toolStrategyRead](4096),
	invalidating: make(map[string]*toolStrategyRead),
}

func ForgetToolStrategy(key string) {
	toolStrategies.Lock()
	toolStrategies.entries.Delete(key)
	toolStrategies.Unlock()
}

// ForcedToolTrial uses the exact same cache key as the request's observation.
// Never inherit the short route's trial for a long request.
func ForcedToolTrial(ctx context.Context, key string, weight int64) ToolStrategy {
	entry, err := readToolStrategy(ctx, key, weight, false)
	if err != nil {
		return ToolUnknown
	}
	if trial, _ := entry.ForcedToolTrial(time.Now().Unix()); trial != "" {
		return ToolStrategy(trial)
	}
	return ToolUnknown
}

// Concurrent requests for a cold key share one SELECT. A published result
// replaces the read object, so an older in-flight SELECT cannot overwrite it.
func readToolStrategy(ctx context.Context, key string, requestBytes int64, historyOnly bool) (model.ToolCompatibility, error) {
	weight := min(max(requestBytes, 64<<10), toolLookupBytes)
	for {
		if ctx.Err() != nil {
			return model.ToolCompatibility{}, ctx.Err()
		}
		toolStrategies.Lock()
		read, found := toolStrategies.entries.Get(key)
		// A rejected strategy must not be reused while the database write
		// is pending. Share the normal bounded lookup wait and retry below.
		if pending := toolStrategies.invalidating[key]; pending != nil {
			read, found = pending, true
		}
		if found && read.ready == nil && time.Now().Before(read.until) {
			entry := read.entry
			toolStrategies.Unlock()
			return entry, nil
		}
		// Only actual database readers and their followers retain their
		// requests here. Hits above never contend with this budget.
		if weight > toolLookupBytes-toolStrategies.bytes {
			toolStrategies.Unlock()
			return model.ToolCompatibility{}, ErrToolProbeBusy
		}
		if found && read.ready != nil {
			if toolStrategies.waiting >= 128 {
				toolStrategies.Unlock()
				return model.ToolCompatibility{}, ErrToolProbeBusy
			}
			toolStrategies.waiting++
			toolStrategies.bytes += weight
			done := read.ready
			toolStrategies.Unlock()
			select {
			case <-ctx.Done():
			case <-done:
			}
			toolStrategies.Lock()
			toolStrategies.waiting--
			toolStrategies.bytes -= weight
			current, _ := toolStrategies.entries.Peek(key)
			retry := read.retry || read.err == nil && current != read
			entry, err := read.entry, read.err
			toolStrategies.Unlock()
			if ctx.Err() != nil {
				return model.ToolCompatibility{}, ctx.Err()
			}
			if retry {
				continue
			}
			return entry, err
		}
		if toolStrategies.reading >= 16 {
			toolStrategies.Unlock()
			return model.ToolCompatibility{}, ErrToolProbeBusy
		}
		toolStrategies.reading++
		toolStrategies.bytes += weight
		read = &toolStrategyRead{ready: make(chan struct{})}
		toolStrategies.entries.Set(key, read)
		toolStrategies.Unlock()

		queryCtx, cancel := context.WithTimeout(ctx, time.Second)
		entry, err := model.LookupToolCompatibility(queryCtx, key, time.Now().Unix())
		cancel()
		toolStrategies.Lock()
		toolStrategies.reading--
		toolStrategies.bytes -= weight
		close(read.ready)
		read.ready, read.err = nil, err
		// A short-lived request must not cancel a healthy follower. A
		// database timeout, however, is shared to avoid retry cascades.
		read.retry = err != nil && ctx.Err() != nil
		current, _ := toolStrategies.entries.Peek(key)
		if current != read {
			toolStrategies.Unlock()
			continue
		}
		if err != nil {
			toolStrategies.entries.Delete(key)
		} else {
			now := time.Now()
			read.entry = entry
			read.until = now.Add(30 * time.Second)
			if historyOnly {
				// Follow-up results may arrive before a concurrent detector
				// finishes. Share this read but don't cache a transient state.
				read.until = now
			} else if entry.Strategy == "" || entry.ExpiresAt <= now.Unix() {
				// An absent option override is a common result. This short
				// negative entry never suppresses a foreground probe.
				read.until = now.Add(5 * time.Second)
			} else if expiry := time.Unix(entry.ExpiresAt, 0); read.until.After(expiry) {
				read.until = expiry
			}
		}
		toolStrategies.Unlock()
		return entry, err
	}
}

// CachedToolStrategy returns immediately on a local hit. Only a request with
// callable functions supplies a factory for a detached background probe.
func CachedToolStrategy(ctx context.Context, key string, requestBytes int64, prepare func() func(context.Context) ToolStrategy) (ToolStrategy, bool, error) {
	entry, err := readToolStrategy(ctx, key, requestBytes, false)
	now := time.Now()
	if err != nil || entry.ExpiresAt <= now.Unix() || entry.ProbeID != "" || entry.Strategy == "" {
		return ToolUnknown, false, err
	}
	strategy := ToolStrategy(entry.Strategy)
	if prepare != nil && toolRefreshDue(entry, now) && ctx.Err() == nil {
		refreshToolStrategy(entry, prepare)
	}
	return strategy, true, nil
}

func toolRefreshDue(entry model.ToolCompatibility, now time.Time) bool {
	// An administrator can resume automatic learning from a native override
	// while retaining earlier failures. Only a fallback still needs recovery.
	recovering := entry.DegradedAt > 0 && (entry.Strategy == string(ToolRepair) || entry.Strategy == string(ToolPrompt))
	return entry.ProbeID == "" && entry.Strategy != "" && ToolStrategy(entry.Strategy) != ToolUnknown &&
		entry.ExpiresAt > now.Unix() && !entry.Locked && entry.ContextFloor == 0 &&
		(recovering || entry.ExpiresAt <= now.Add(toolRefreshWindow).Unix()) &&
		entry.RecheckAfter <= now.Unix() && entry.RefreshAfter <= now.Unix()
}

// Background work is opportunistic. Leave at least six probe slots for cold
// requests, never queue, and never hold the live request after preparation.
var toolRefreshSlots = semaphore.NewWeighted(2)

func tryToolRefreshSlots(now time.Time) func() {
	if common.CheckSystemOverload(common.GetSystemStatus(), common.GetPerformanceMonitorConfig(), now) != nil ||
		!toolRefreshSlots.TryAcquire(1) {
		return nil
	}
	if !toolProbes.slots.TryAcquire(1) {
		toolRefreshSlots.Release(1)
		return nil
	}
	return func() {
		toolProbes.slots.Release(1)
		toolRefreshSlots.Release(1)
	}
}

// TryChannelToolProbe selects at most one eligible health check per channel
// per hour. User requests never consult this schedule.
func TryChannelToolProbe(ctx context.Context, channelID int, nextCheckAt int64, key string, detect func(context.Context) ToolStrategy) {
	now := time.Now()
	if ctx.Err() != nil || channelID <= 0 || nextCheckAt > now.Unix() || key == "" || detect == nil {
		return
	}
	release := tryToolRefreshSlots(now)
	if release == nil {
		return
	}
	defer release()

	claimCtx, cancelClaim := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancelClaim()
	// The first check stays ordinary. Spread newly enabled channels across
	// subsequent rounds instead of probing them all on the next batch.
	delay := time.Hour
	if nextCheckAt == 0 {
		delay = 5*time.Minute + rand.N(55*time.Minute)
	}
	// Advance before any strategy lookup or upstream I/O. Concurrent tests
	// with the same snapshot, failed probes and key rotation cannot bypass it.
	claimed, err := model.ScheduleChannelToolCheck(claimCtx, channelID, nextCheckAt, now.Add(delay).Unix())
	if err != nil || !claimed || nextCheckAt == 0 {
		return
	}
	entry, err := model.GetToolCompatibility(claimCtx, key)
	if err != nil {
		return
	}
	var probeID string
	refreshAfter := now.Add(toolRefreshCooldown).Unix()
	if entry.ExpiresAt <= now.Unix() {
		_, probeID, err = model.GetOrClaimToolCompatibility(claimCtx, key, now.Unix(), now.Add(10*time.Second).Unix())
		if err != nil || probeID == "" {
			return
		}
		defer pruneExpiredToolStrategies(ctx)
	} else {
		if !toolRefreshDue(entry, now) {
			return
		}
		claimed, err := model.ClaimToolCompatibilityRefresh(claimCtx, key, entry.Strategy, entry.ExpiresAt, now.Unix(), refreshAfter)
		if err != nil || !claimed {
			return
		}
	}
	cancelClaim()
	defer ForgetToolStrategy(key)

	probeCtx, cancelProbe := context.WithTimeout(ctx, 8*time.Second)
	strategy, err := runToolProbe(probeCtx, detect)
	confirmed := err == nil && probeCtx.Err() == nil && (strategy == ToolNative || strategy == ToolRepair || strategy == ToolPrompt)
	cancelProbe()

	deadline := time.Now().Add(500 * time.Millisecond)
	if confirmed {
		writeCtx, cancel := context.WithDeadline(ctx, deadline)
		defer cancel()
		expiresAt := time.Now().Add(toolStrategyTTL).Unix()
		if probeID == "" {
			_, _ = model.FinishToolCompatibilityRefresh(writeCtx, key, entry.Strategy, entry.ExpiresAt, refreshAfter, string(strategy), expiresAt)
			return
		}
		if model.FinishToolProbe(writeCtx, key, probeID, string(strategy), expiresAt) == nil {
			return
		}
	}
	if probeID != "" {
		// Even a canceled check must let a real request probe immediately.
		// The owner token protects a successor if the earlier write raced us.
		cleanup, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
		defer cancel()
		_ = model.FinishToolProbe(cleanup, key, probeID, "", time.Now().Unix())
	}
}

func refreshToolStrategy(entry model.ToolCompatibility, prepare func() func(context.Context) ToolStrategy) {
	now := time.Now()
	release := tryToolRefreshSlots(now)
	if release == nil {
		return
	}

	// Coalesce refresh attempts locally before building any headers. The
	// conditional database claim coordinates other gateway instances.
	toolStrategies.Lock()
	read, ok := toolStrategies.entries.Peek(entry.CacheKey)
	if !ok || read.ready != nil || read.entry != entry {
		toolStrategies.Unlock()
		release()
		return
	}
	refreshAfter := now.Add(toolRefreshCooldown).Unix()
	read.entry.RefreshAfter = refreshAfter
	toolStrategies.Unlock()

	// A broken adaptor must not fail a real request or leak either slot.
	defer func() {
		if recover() != nil {
			release()
		}
	}()
	detect := prepare()
	if detect == nil {
		release()
		return
	}
	go func() {
		defer release()
		defer func() {
			if recover() != nil {
				common.SysError("tool compatibility refresh failed")
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 190*time.Second)
		defer cancel()
		claimed, err := model.ClaimToolCompatibilityRefresh(ctx, entry.CacheKey, entry.Strategy, entry.ExpiresAt, now.Unix(), refreshAfter)
		if err != nil || !claimed {
			return
		}
		strategy, err := runToolProbe(ctx, detect)
		if err != nil || ctx.Err() != nil || strategy != ToolNative && strategy != ToolRepair && strategy != ToolPrompt {
			// Keep the previous strategy and original expiry on transient failures.
			return
		}
		saved, _ := model.FinishToolCompatibilityRefresh(ctx, entry.CacheKey, entry.Strategy, entry.ExpiresAt, refreshAfter, string(strategy), time.Now().Add(toolStrategyTTL).Unix())
		if saved {
			ForgetToolStrategy(entry.CacheKey)
		}
	}()
}

// ResolveBackgroundToolStrategy shares the normal per-key lease and concurrency
// limits. Only the caller's wait is canceled on timeout. The detector must be
// detached synchronously, before the relay can reuse its request or adaptor.
func ResolveBackgroundToolStrategy(ctx context.Context, key string, prepare func() func(context.Context) ToolStrategy) (ToolStrategy, error) {
	if ctx.Err() != nil {
		return ToolUnknown, nil
	}
	g := &toolProbes
	g.mu.Lock()
	call := g.pending[key]
	if call == nil {
		if len(g.pending) >= g.maxPending {
			g.mu.Unlock()
			return ToolUnknown, ErrToolProbeBusy
		}
		release := tryToolRefreshSlots(time.Now())
		if release == nil {
			g.mu.Unlock()
			return ToolUnknown, ErrToolProbeBusy
		}
		call = &toolProbeCall{done: make(chan struct{}), strategy: ToolUnknown}
		g.pending[key] = call
		g.mu.Unlock()
		startDetachedToolProbe(key, call, prepare, release)
	} else {
		perKey := min(g.maxPerKey, max(16, g.maxWaiters/len(g.pending)))
		if call.waiters >= perKey || g.waiters >= g.maxWaiters {
			g.mu.Unlock()
			return ToolUnknown, ErrToolProbeBusy
		}
		call.waiters++
		g.waiters++
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			call.waiters--
			g.waiters--
			g.mu.Unlock()
		}()
	}
	select {
	case <-ctx.Done():
		return ToolUnknown, nil
	case <-call.done:
		return call.strategy, call.err
	}
}

func startDetachedToolProbe(key string, call *toolProbeCall, prepare func() func(context.Context) ToolStrategy, release func()) {
	finish := func() {
		toolProbes.mu.Lock()
		delete(toolProbes.pending, key)
		close(call.done)
		toolProbes.mu.Unlock()
		release()
	}
	defer func() {
		if recover() != nil {
			finish()
		}
	}()
	detect := prepare()
	if detect == nil {
		finish()
		return
	}
	go func() {
		defer finish()
		defer func() {
			if recover() != nil {
				common.SysError("background tool probe failed")
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 190*time.Second)
		defer cancel()
		call.strategy, call.err = resolveLeasedToolProbe(ctx, key, detect, false)
	}()
}

// A lock also forbids automatic prompt verification after a 400/422.
func ToolStrategyLocked(ctx context.Context, key string, weight int64) bool {
	entry, err := readToolStrategy(ctx, key, weight, false)
	return err != nil || entry.Locked
}
