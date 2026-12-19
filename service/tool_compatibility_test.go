package service

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/semaphore"
	"gorm.io/gorm"
)

func TestToolKeyFingerprintMatchesStoredStrategies(t *testing.T) {
	assert.Equal(t, "a2e994c191ecb4d40f2ac618", ToolKeyFingerprint("example-tool-key"))
}

func toolCompatibilityKey(t *testing.T) string {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previous := model.DB
	model.DB = db
	toolStrategies.Lock()
	toolStrategies.entries.Purge()
	toolStrategies.Unlock()
	t.Cleanup(func() {
		model.DB = previous
		assert.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.ToolCompatibility{}))
	return t.Name()
}

func TestToolCompatibilityConcurrentRequestsShareProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		release := make(chan struct{})
		results := make(chan ToolStrategy, 2)
		go func() {
			got, err := ResolveToolStrategy(context.Background(), key, func(context.Context) ToolStrategy {
				<-release
				return ToolPrompt
			})
			assert.NoError(t, err)
			results <- got
		}()
		synctest.Wait()
		go func() {
			got, err := ResolveToolStrategy(context.Background(), key, func(context.Context) ToolStrategy {
				t.Error("a concurrent request performed a duplicate probe")
				return ToolNative
			})
			assert.NoError(t, err)
			results <- got
		}()
		synctest.Wait()
		assert.Empty(t, results, "both requests must wait for the probe")
		close(release)
		assert.Equal(t, ToolPrompt, <-results)
		assert.Equal(t, ToolPrompt, <-results)
	})
}

func TestToolCompatibilityReusesStrategyUntilMatchingFailure(t *testing.T) {
	key := toolCompatibilityKey(t)
	detections := 0
	detect := func(context.Context) ToolStrategy {
		detections++
		if detections == 1 {
			return ToolNative
		}
		return ToolPrompt
	}
	got, err := ResolveToolStrategy(t.Context(), key, detect)
	require.NoError(t, err)
	require.Equal(t, ToolNative, got)

	require.NoError(t, InvalidateToolStrategy(t.Context(), key, ToolNative))
	got, err = ResolveToolStrategy(t.Context(), key, detect)
	require.NoError(t, err)
	require.Equal(t, ToolPrompt, got)

	// A late error from the original request cannot erase the new result.
	require.NoError(t, InvalidateToolStrategy(t.Context(), key, ToolNative))
	got, err = ResolveToolStrategy(t.Context(), key, detect)
	require.NoError(t, err)
	assert.Equal(t, ToolPrompt, got)
	assert.Equal(t, 2, detections)
}

func TestToolCompatibilityInvalidationSharesCorrectionAndFencesRejectedStrategy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		_, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy { return ToolNative })
		require.NoError(t, err)

		release := make(chan struct{})
		var reads atomic.Int32
		require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("block_invalidation", func(*gorm.DB) {
			reads.Add(1)
			<-release
		}))
		written := make(chan error, 2)
		go func() { written <- InvalidateToolStrategy(ctx, key, ToolNative) }()
		synctest.Wait()
		go func() { written <- InvalidateToolStrategy(ctx, key, ToolNative) }()
		synctest.Wait()
		assert.Len(t, written, 1, "duplicate failure reports must return without queuing")

		// A request arriving during the write must not reuse the hot entry.
		short, cancel := context.WithCancel(ctx)
		lookup := make(chan error, 1)
		go func() {
			_, _, err := CachedToolStrategy(short, key, 1024, nil)
			lookup <- err
		}()
		synctest.Wait()
		cancel()
		assert.ErrorIs(t, <-lookup, context.Canceled)

		var probes atomic.Int32
		results := make(chan ToolStrategy, 2)
		for range 2 {
			go func() {
				got, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy {
					probes.Add(1)
					return ToolPrompt
				})
				assert.NoError(t, err)
				results <- got
			}()
		}
		synctest.Wait()
		assert.Empty(t, results)
		assert.EqualValues(t, 1, reads.Load())
		close(release)
		assert.NoError(t, <-written)
		assert.NoError(t, <-written)
		assert.Equal(t, ToolPrompt, <-results)
		assert.Equal(t, ToolPrompt, <-results)
		assert.EqualValues(t, 1, probes.Load())
	})
}

func TestToolCompatibilityExcessInvalidationsDoNotQueueOrEvictUnrelatedHits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		_, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy { return ToolRepair })
		require.NoError(t, err)
		release := make(chan struct{})
		require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("block_failure_burst", func(*gorm.DB) {
			<-release
		}))
		done := make(chan error, 8)
		for _, other := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
			go func() { done <- InvalidateToolStrategy(ctx, other, ToolNative) }()
		}
		synctest.Wait()
		assert.Empty(t, done)
		assert.NoError(t, InvalidateToolStrategy(ctx, key, ToolNative))
		got, hit, err := CachedToolStrategy(ctx, key, 1024, nil)
		assert.NoError(t, err)
		assert.True(t, hit)
		assert.Equal(t, ToolRepair, got)
		close(release)
		for range 8 {
			assert.NoError(t, <-done)
		}
		require.NoError(t, InvalidateToolStrategy(ctx, key, ToolRepair))
		_, hit, err = CachedToolStrategy(ctx, key, 1024, nil)
		require.NoError(t, err)
		assert.False(t, hit, "completed writes must free capacity for later corrections")
	})
}

func TestToolCompatibilityRepeatedFailuresDoNotProbeEveryRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		detections := 0
		detect := func(context.Context) ToolStrategy {
			detections++
			return ToolNative
		}
		// A provider passes the synthetic probe but ignores required calls.
		for _, want := range []int{1, 2, 2} {
			strategy, err := ResolveToolStrategy(ctx, key, detect)
			require.NoError(t, err)
			require.Equal(t, ToolNative, strategy)
			assert.Equal(t, want, detections)
			require.NoError(t, InvalidateToolStrategy(ctx, key, strategy))
		}
		// Repeated failures must not postpone recovery indefinitely.
		time.Sleep(time.Minute)
		strategy, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy { return ToolPrompt })
		require.NoError(t, err)
		assert.Equal(t, ToolPrompt, strategy)
	})
}

func TestToolCompatibilityHistoryOnlyUsesCompletedFreshProbe(t *testing.T) {
	key := toolCompatibilityKey(t)
	ctx := t.Context()
	got, err := LookupToolStrategy(ctx, key, 1024)
	require.NoError(t, err)
	assert.Equal(t, ToolUnknown, got)

	now := time.Now().Unix()
	_, probeID, err := model.GetOrClaimToolCompatibility(ctx, key, now, now+20)
	require.NoError(t, err)
	require.NotEmpty(t, probeID, "history lookup must leave detection to a request with tools")
	got, err = LookupToolStrategy(ctx, key, 1024)
	require.NoError(t, err)
	assert.Equal(t, ToolUnknown, got)

	require.NoError(t, model.FinishToolProbe(ctx, key, probeID, string(ToolPrompt), now+60))
	got, err = LookupToolStrategy(ctx, key, 1024)
	require.NoError(t, err)
	assert.Equal(t, ToolPrompt, got)

	require.NoError(t, model.DB.Model(&model.ToolCompatibility{}).Where("cache_key = ?", key).Update("expires_at", now-1).Error)
	got, err = LookupToolStrategy(ctx, key, 1024)
	require.NoError(t, err)
	assert.Equal(t, ToolUnknown, got)
}

func TestToolCompatibilityClaimExpiresAndRejectsStaleOwner(t *testing.T) {
	key := toolCompatibilityKey(t)
	ctx := t.Context()
	now := time.Now().Unix()
	_, first, err := model.GetOrClaimToolCompatibility(ctx, key, now, now+20)
	require.NoError(t, err)
	require.NotEmpty(t, first)

	// Another instance must wait while the lease is valid.
	cached, other, err := model.GetOrClaimToolCompatibility(ctx, key, now+1, now+21)
	require.NoError(t, err)
	assert.Empty(t, cached)
	assert.Empty(t, other)

	_, successor, err := model.GetOrClaimToolCompatibility(ctx, key, now+20, now+40)
	require.NoError(t, err)
	require.NotEmpty(t, successor)
	require.NoError(t, model.FinishToolProbe(ctx, key, successor, string(ToolRepair), now+60))
	assert.Error(t, model.FinishToolProbe(ctx, key, first, string(ToolNative), now+60))

	got, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy {
		t.Fatal("a persisted strategy should skip the upstream probe")
		return ToolUnknown
	})
	require.NoError(t, err)
	assert.Equal(t, ToolRepair, got)
}

func TestToolCompatibilityCancelledProbeReleasesClaim(t *testing.T) {
	key := toolCompatibilityKey(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy {
		cancel()
		return ToolUnknown
	})
	require.ErrorIs(t, err, context.Canceled)

	now := time.Now().Unix()
	cached, probeID, err := model.GetOrClaimToolCompatibility(t.Context(), key, now, now+20)
	require.NoError(t, err)
	assert.Empty(t, cached)
	assert.NotEmpty(t, probeID)
}

func TestToolCompatibilityInconclusiveProbeOnlyBrieflyCached(t *testing.T) {
	key := toolCompatibilityKey(t)
	ctx := t.Context()
	_, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy { return ToolUnknown })
	require.NoError(t, err)
	now := time.Now().Unix()
	cached, _, err := model.GetOrClaimToolCompatibility(ctx, key, now, now+20)
	require.NoError(t, err)
	assert.Equal(t, string(ToolUnknown), cached)

	_, probeID, err := model.GetOrClaimToolCompatibility(ctx, key, now+120, now+140)
	require.NoError(t, err)
	assert.NotEmpty(t, probeID)
}

func limitedToolProbes() *toolProbeGroup {
	return &toolProbeGroup{
		slots:      semaphore.NewWeighted(1),
		maxPending: 2,
		maxWaiters: 1,
		maxPerKey:  1,
		pending:    make(map[string]*toolProbeCall),
	}
}

func TestToolCompatibilityQueueSaturationPreservesWarmResults(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		g := limitedToolProbes()
		ctx := context.Background()
		_, err := g.resolve(ctx, "warm", func(context.Context) ToolStrategy { return ToolRepair })
		require.NoError(t, err)
		unexpected := func(context.Context) ToolStrategy {
			t.Error("unexpected upstream probe")
			return ToolNative
		}

		release := make(chan struct{})
		leader := make(chan error, 1)
		defer func() {
			close(release)
			assert.NoError(t, <-leader)
		}()
		go func() {
			_, err := g.resolve(ctx, key, func(context.Context) ToolStrategy {
				<-release
				return ToolPrompt
			})
			leader <- err
		}()
		synctest.Wait()

		queued := make(chan error, 1)
		go func() {
			_, err := g.resolve(ctx, "queued", unexpected)
			queued <- err
		}()
		synctest.Wait()
		assert.Empty(t, queued)
		_, err = g.resolve(ctx, "overflow", unexpected)
		assert.ErrorIs(t, err, ErrToolProbeBusy)
		got, err := g.resolve(ctx, "warm", unexpected)
		require.NoError(t, err)
		assert.Equal(t, ToolRepair, got)

		// The virtual clock advances to the queue deadline. No database
		// lease should have been acquired for a probe that never ran.
		assert.ErrorIs(t, <-queued, ErrToolProbeBusy)
		entry, err := model.GetToolCompatibility(ctx, "queued")
		require.NoError(t, err)
		assert.Empty(t, entry.CacheKey)
	})
}

func TestToolCompatibilityCancelledFollowerAndProbePanicReleaseCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		g := limitedToolProbes()
		ctx := context.Background()
		release := make(chan struct{})
		results := make(chan error, 2)
		go func() {
			_, err := g.resolve(ctx, key, func(context.Context) ToolStrategy {
				<-release
				panic("private upstream details")
			})
			results <- err
		}()
		synctest.Wait()
		follow := func(ctx context.Context) {
			_, err := g.resolve(ctx, key, func(context.Context) ToolStrategy {
				t.Error("duplicate probe")
				return ToolNative
			})
			results <- err
		}
		waitCtx, cancel := context.WithCancel(ctx)
		go follow(waitCtx)
		synctest.Wait()
		follow(ctx)
		assert.ErrorIs(t, <-results, ErrToolProbeBusy)
		cancel()
		assert.ErrorIs(t, <-results, context.Canceled)

		go follow(ctx)
		synctest.Wait()
		assert.Empty(t, results)
		close(release)
		for range 2 {
			err := <-results
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "private")
			assert.NotErrorIs(t, err, ErrToolProbeBusy)
		}
		entry, err := model.GetToolCompatibility(ctx, key)
		require.NoError(t, err)
		assert.Empty(t, entry.ProbeID)
		assert.Equal(t, string(ToolUnknown), entry.Strategy)
		got, err := g.resolve(ctx, "next", func(context.Context) ToolStrategy { return ToolNative })
		require.NoError(t, err)
		assert.Equal(t, ToolNative, got)
	})
}

func TestToolCompatibilityRemoteProbeWaitHasDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := context.Background()
		now := time.Now().Unix()
		_, owner, err := model.GetOrClaimToolCompatibility(ctx, key, now, now+60)
		require.NoError(t, err)
		_, err = ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy {
			t.Error("overwrote an active remote probe")
			return ToolNative
		})
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		require.NoError(t, model.FinishToolProbe(ctx, key, owner, string(ToolPrompt), now+120))
	})
}

func TestToolCompatibilityCleanupKeepsLiveLeasesAndResults(t *testing.T) {
	toolCompatibilityKey(t)
	ctx := t.Context()
	now := time.Now().Unix()
	entries := []model.ToolCompatibility{
		{CacheKey: "expired", Strategy: string(ToolNative), ExpiresAt: now - 120},
		{CacheKey: "abandoned", ProbeID: "abandoned", ExpiresAt: now - 90},
		{CacheKey: "known", Strategy: string(ToolRepair), ExpiresAt: now + 90},
		{CacheKey: "working", ProbeID: "active", ExpiresAt: now + 20},
	}
	require.NoError(t, model.DB.Create(&entries).Error)
	require.NoError(t, model.PruneToolCompatibility(ctx, now-60))
	var retained []model.ToolCompatibility
	require.NoError(t, model.DB.Find(&retained).Error)
	assert.ElementsMatch(t, entries[2:], retained)
}
