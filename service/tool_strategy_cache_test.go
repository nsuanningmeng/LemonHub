package service

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestToolCompatibilityCacheObservesRemoteChangesAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		now := time.Now().Unix()
		require.NoError(t, model.DB.Create(&model.ToolCompatibility{
			CacheKey: key, Strategy: "native", ExpiresAt: now + 120,
		}).Error)
		got, hit, err := CachedToolStrategy(ctx, key, 1024, nil)
		require.NoError(t, err)
		require.True(t, hit)
		require.Equal(t, ToolNative, got)

		// Simulate a different process learning a prompt fallback.
		require.NoError(t, model.DB.Model(&model.ToolCompatibility{}).Where("cache_key = ?", key).
			Updates(map[string]any{"strategy": "prompt", "expires_at": now + 35}).Error)
		time.Sleep(31 * time.Second)
		got, hit, err = CachedToolStrategy(ctx, key, 1024, nil)
		require.NoError(t, err)
		require.True(t, hit)
		assert.Equal(t, ToolPrompt, got)
		time.Sleep(4 * time.Second)
		_, hit, err = CachedToolStrategy(ctx, key, 1024, nil)
		require.NoError(t, err)
		assert.False(t, hit, "a local hit cannot extend the database expiry")
	})
}

func TestToolCompatibilityLookupCoalescesReadsAndRespectsCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		require.NoError(t, model.DB.Create(&model.ToolCompatibility{
			CacheKey: key, Strategy: "repair", ExpiresAt: time.Now().Add(time.Hour).Unix(),
		}).Error)
		var queries atomic.Int32
		unblock := make(chan struct{})
		require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("block_lookup", func(*gorm.DB) {
			queries.Add(1)
			<-unblock
		}))
		results := make(chan error, 3)
		read := func(ctx context.Context) {
			strategy, hit, err := CachedToolStrategy(ctx, key, 1024, nil)
			if err == nil {
				assert.True(t, hit)
				assert.Equal(t, ToolRepair, strategy)
			}
			results <- err
		}
		go read(ctx)
		synctest.Wait()
		go read(ctx)
		waitCtx, cancel := context.WithCancel(ctx)
		go read(waitCtx)
		synctest.Wait()
		cancel()
		assert.ErrorIs(t, <-results, context.Canceled)
		close(unblock)
		assert.NoError(t, <-results)
		assert.NoError(t, <-results)
		assert.EqualValues(t, 1, queries.Load())
	})
}

func TestToolCompatibilityBackgroundRefreshServesCurrentStrategy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		entry := model.ToolCompatibility{CacheKey: key, Strategy: "native", ExpiresAt: time.Now().Add(30 * time.Minute).Unix()}
		require.NoError(t, model.DB.Create(&entry).Error)
		ready := make(chan struct{})
		release := make(chan struct{})
		var prepared int
		prepare := func() func(context.Context) ToolStrategy {
			prepared++
			return func(ctx context.Context) ToolStrategy {
				close(ready)
				<-release
				assert.NoError(t, ctx.Err(), "the refresh must survive the initiating request")
				return ToolPrompt
			}
		}
		request, cancel := context.WithCancel(ctx)
		strategy, hit, err := CachedToolStrategy(request, key, 1024, prepare)
		cancel()
		require.NoError(t, err)
		require.True(t, hit)
		assert.Equal(t, ToolNative, strategy)
		<-ready
		strategy, hit, err = CachedToolStrategy(ctx, key, 1024, prepare)
		require.NoError(t, err)
		assert.True(t, hit)
		assert.Equal(t, ToolNative, strategy)
		close(release)
		synctest.Wait()

		strategy, hit, err = CachedToolStrategy(ctx, key, 1024, prepare)
		require.NoError(t, err)
		assert.True(t, hit)
		assert.Equal(t, ToolPrompt, strategy)
		assert.Equal(t, 1, prepared)
		persisted, err := model.GetToolCompatibility(ctx, key)
		require.NoError(t, err)
		assert.Equal(t, "prompt", persisted.Strategy)
		assert.Greater(t, persisted.ExpiresAt, entry.ExpiresAt)
	})
}

func TestToolCompatibilityRefreshFailureKeepsExpiryAndBacksOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		entry := model.ToolCompatibility{CacheKey: key, Strategy: "repair", ExpiresAt: time.Now().Add(3 * time.Minute).Unix()}
		require.NoError(t, model.DB.Create(&entry).Error)
		var probes atomic.Int32
		prepare := func() func(context.Context) ToolStrategy {
			return func(context.Context) ToolStrategy {
				probes.Add(1)
				return ToolUnknown
			}
		}
		got, hit, err := CachedToolStrategy(ctx, key, 1024, prepare)
		require.NoError(t, err)
		assert.True(t, hit)
		assert.Equal(t, ToolRepair, got)
		synctest.Wait()
		// An instance without local memory must respect the shared cooldown.
		time.Sleep(time.Minute)
		got, hit, err = CachedToolStrategy(ctx, key, 1024, prepare)
		require.NoError(t, err)
		assert.True(t, hit)
		assert.Equal(t, ToolRepair, got)
		synctest.Wait()
		assert.EqualValues(t, 1, probes.Load())
		persisted, err := model.GetToolCompatibility(ctx, key)
		require.NoError(t, err)
		assert.Equal(t, entry.ExpiresAt, persisted.ExpiresAt)
		time.Sleep(2 * time.Minute)
		got, err = ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy { return ToolNative })
		require.NoError(t, err)
		assert.Equal(t, ToolNative, got, "refresh failure cannot delay reliable detection at expiry")
	})
}

func TestToolCompatibilityBusyRefreshDoesNotQueueOrBlockColdDetection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		expiry := time.Now().Add(5 * time.Minute).Unix()
		entries := []model.ToolCompatibility{
			{CacheKey: key + "-one", Strategy: "prompt", ExpiresAt: expiry},
			{CacheKey: key + "-two", Strategy: "repair", ExpiresAt: expiry},
			{CacheKey: key + "-overflow", Strategy: "native", ExpiresAt: expiry},
		}
		require.NoError(t, model.DB.Create(&entries).Error)
		release := make(chan struct{})
		var started atomic.Int32
		prepare := func() func(context.Context) ToolStrategy {
			return func(ctx context.Context) ToolStrategy {
				started.Add(1)
				<-release
				return ToolNative
			}
		}
		for _, entry := range entries {
			got, hit, err := CachedToolStrategy(ctx, entry.CacheKey, 1024, prepare)
			require.NoError(t, err)
			assert.True(t, hit)
			assert.Equal(t, ToolStrategy(entry.Strategy), got)
			synctest.Wait()
		}
		got, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy { return ToolRepair })
		require.NoError(t, err)
		assert.Equal(t, ToolRepair, got)
		close(release)
		synctest.Wait()
		assert.EqualValues(t, 2, started.Load(), "excess refreshes are skipped instead of queued")
	})
}

func TestToolCompatibilityLookupShortLeaderDeadlineDoesNotCancelFollowers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		require.NoError(t, model.DB.Create(&model.ToolCompatibility{
			CacheKey: key, Strategy: "prompt", ExpiresAt: time.Now().Add(12 * time.Hour).Unix(),
		}).Error)
		var reads atomic.Int32
		require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("timeout_first_read", func(db *gorm.DB) {
			if reads.Add(1) == 1 {
				<-db.Statement.Context.Done()
				db.AddError(db.Statement.Context.Err())
			}
		}))
		short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		leader := make(chan error, 1)
		go func() {
			_, _, err := CachedToolStrategy(short, key, 1024, nil)
			leader <- err
		}()
		synctest.Wait()
		got, hit, err := CachedToolStrategy(ctx, key, 1024, nil)
		assert.ErrorIs(t, <-leader, context.DeadlineExceeded)
		require.NoError(t, err)
		assert.True(t, hit)
		assert.Equal(t, ToolPrompt, got)
		assert.EqualValues(t, 2, reads.Load())
	})
}

func TestToolCompatibilityLargeHistoryLookupCannotBlockCachedStrategies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ctx := t.Context()
		got, err := ResolveToolStrategy(ctx, key, func(context.Context) ToolStrategy { return ToolNative })
		require.NoError(t, err)
		require.Equal(t, ToolNative, got)
		release := make(chan struct{})
		require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("block_history", func(*gorm.DB) {
			<-release
		}))
		done := make(chan error, 1)
		go func() {
			_, err := LookupToolStrategy(ctx, key+"-other", 72<<20)
			done <- err
		}()
		synctest.Wait()
		_, err = LookupToolStrategy(ctx, key+"-overflow", 1024)
		assert.ErrorIs(t, err, ErrToolProbeBusy)
		got, hit, err := CachedToolStrategy(ctx, key, 1024, nil)
		require.NoError(t, err)
		assert.True(t, hit)
		assert.Equal(t, ToolNative, got)
		close(release)
		require.NoError(t, <-done)
		_, err = LookupToolStrategy(ctx, key+"-overflow", 1024)
		assert.NoError(t, err)
	})
}

func TestColdToolProbeOutlivesForegroundWaitWithoutDuplicate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		ready := make(chan struct{})
		var prepared atomic.Int32
		prepare := func() func(context.Context) ToolStrategy {
			prepared.Add(1)
			return func(ctx context.Context) ToolStrategy {
				select {
				case <-ready:
					return ToolNative
				case <-ctx.Done():
					return ToolUnknown
				}
			}
		}
		for range 2 {
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			strategy, err := ResolveBackgroundToolStrategy(ctx, key, prepare)
			cancel()
			require.NoError(t, err)
			assert.Equal(t, ToolUnknown, strategy)
		}
		close(ready)
		synctest.Wait()
		assert.EqualValues(t, 1, prepared.Load())
		got, hit, err := CachedToolStrategy(t.Context(), key, 1024, nil)
		require.NoError(t, err)
		require.True(t, hit)
		assert.Equal(t, ToolNative, got)
	})
}

func TestToolCompatibilityRecoveryRequiresSeparatedSuccesses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		target := model.ToolCompatibility{CacheKey: key, ChannelID: 355, UpstreamProtocol: "chat"}
		for range 2 {
			ObserveToolStrategy(target, ToolNative, "missing_required")
		}
		var probes int
		prepare := func() func(context.Context) ToolStrategy {
			return func(context.Context) ToolStrategy { probes++; return ToolNative }
		}
		for _, want := range []ToolStrategy{ToolPrompt, ToolPrompt, ToolNative} {
			strategy, hit, err := CachedToolStrategy(t.Context(), key, 1024, prepare)
			require.NoError(t, err)
			require.True(t, hit)
			require.Equal(t, ToolPrompt, strategy)
			synctest.Wait()
			actual, err := model.GetToolCompatibility(t.Context(), key)
			require.NoError(t, err)
			assert.Equal(t, string(want), actual.Strategy)
			time.Sleep(24*time.Hour + time.Second)
		}
		assert.Equal(t, 2, probes)
	})
}

func TestToolCompatibilityMissedRecheckWithoutDetector(t *testing.T) {
	key := toolCompatibilityKey(t)
	now := time.Now().Unix()
	require.NoError(t, model.DB.Create(&[]model.ToolCompatibility{
		{CacheKey: key, ChannelID: 355, Strategy: "prompt", ExpiresAt: now - 60, DegradedAt: now - 8*86400, Recoveries: 1},
		{CacheKey: key + "-long", ChannelID: 355, Strategy: "prompt", ExpiresAt: now - 60, DegradedAt: now - 8*86400, ContextFloor: 8192},
		{CacheKey: key + "-retired", ChannelID: 355, Strategy: "repair", ExpiresAt: now - 31*86400, DegradedAt: now - 38*86400},
	}).Error)
	// History and long-context requests can look up a base route without
	// preparing any detector. An overdue recheck must still honor the downgrade.
	got, hit, err := CachedToolStrategy(t.Context(), key, 1024, nil)
	require.NoError(t, err)
	assert.True(t, hit)
	assert.Equal(t, ToolPrompt, got)
	row, err := model.GetToolCompatibility(t.Context(), key)
	require.NoError(t, err)
	assert.Greater(t, row.ExpiresAt, now)
	assert.Equal(t, 1, row.Recoveries)
	for _, expired := range []string{key + "-long", key + "-retired"} {
		_, hit, err := CachedToolStrategy(t.Context(), expired, 1024, nil)
		require.NoError(t, err)
		assert.False(t, hit)
	}
}

func TestToolCompatibilityNativeOverrideDoesNotContinuouslyProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		now := time.Now().Unix()
		require.NoError(t, model.DB.Create(&model.ToolCompatibility{
			CacheKey: key, ChannelID: 355, Strategy: "repair", ExpiresAt: now + 7*86400, DegradedAt: now - 2*86400,
		}).Error)
		for _, strategy := range []string{"native", "auto"} {
			require.NoError(t, model.SetChannelToolStrategy(t.Context(), 355, model.ToolStrategyEdit{CacheKey: key, Strategy: strategy}))
		}
		var probes int
		for range 2 {
			got, hit, err := CachedToolStrategy(t.Context(), key, 1024, func() func(context.Context) ToolStrategy {
				return func(context.Context) ToolStrategy { probes++; return ToolNative }
			})
			require.NoError(t, err)
			require.True(t, hit)
			require.Equal(t, ToolNative, got)
			synctest.Wait()
		}
		assert.Zero(t, probes, "the native override is already active and does not need recovery checks")
	})
}
