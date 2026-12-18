package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dueChannelToolCheck(t *testing.T) (string, *model.Channel) {
	t.Helper()
	key := toolCompatibilityKey(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	ch := model.Channel{Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(&ch).Error)
	due := time.Now().Add(-time.Minute).Unix()
	saved, err := model.ScheduleChannelToolCheck(t.Context(), ch.Id, 0, due)
	require.NoError(t, err)
	require.True(t, saved)
	ch.NextToolCheckAt = due
	return key, &ch
}

func TestTryChannelToolProbeSelectsOneRoundAcrossModelsAndKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := toolCompatibilityKey(t)
		require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
		ch := model.Channel{Status: common.ChannelStatusEnabled}
		require.NoError(t, model.DB.Create(&ch).Error)
		other := model.Channel{Status: common.ChannelStatusEnabled}
		require.NoError(t, model.DB.Create(&other).Error)
		ctx := t.Context()
		start := time.Now()
		var attempts []string
		detect := func(identity string) func(context.Context) ToolStrategy {
			return func(context.Context) ToolStrategy {
				attempts = append(attempts, identity)
				return ToolUnknown
			}
		}
		TryChannelToolProbe(ctx, ch.Id, 0, key, detect("first"))
		pending, err := model.GetChannelById(ch.Id, false)
		require.NoError(t, err)
		require.GreaterOrEqual(t, pending.NextToolCheckAt, start.Add(5*time.Minute).Unix())
		require.LessOrEqual(t, pending.NextToolCheckAt, start.Add(time.Hour).Unix())
		unrelated, err := model.GetChannelById(other.Id, false)
		require.NoError(t, err)
		assert.Zero(t, unrelated.NextToolCheckAt)

		time.Sleep(time.Until(time.Unix(pending.NextToolCheckAt, 0)) - time.Second)
		TryChannelToolProbe(ctx, ch.Id, pending.NextToolCheckAt, key, detect("early"))
		require.Empty(t, attempts)
		time.Sleep(time.Second)
		TryChannelToolProbe(ctx, ch.Id, pending.NextToolCheckAt, key, detect("due"))
		// Another instance still holds a snapshot from before the attempt.
		TryChannelToolProbe(ctx, ch.Id, pending.NextToolCheckAt, key+"-other", detect("stale"))
		require.Equal(t, []string{"due"}, attempts)

		// An ordinary channel edit must not roll back the shared deadline.
		pending.Name = "renamed"
		require.NoError(t, pending.Save())
		current, err := model.GetChannelById(ch.Id, false)
		require.NoError(t, err)
		time.Sleep(time.Hour - time.Second)
		TryChannelToolProbe(ctx, ch.Id, current.NextToolCheckAt, key+"-other", detect("rotated early"))
		require.Equal(t, []string{"due"}, attempts)
		time.Sleep(time.Second)
		TryChannelToolProbe(ctx, ch.Id, current.NextToolCheckAt, key+"-other", detect("next"))
		assert.Equal(t, []string{"due", "next"}, attempts)
	})
}

func TestTryChannelToolProbeSharesColdClaimWithRealRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key, ch := dueChannelToolCheck(t)
		ctx := t.Context()
		release := make(chan struct{})
		go TryChannelToolProbe(ctx, ch.Id, ch.NextToolCheckAt, key, func(context.Context) ToolStrategy {
			<-release
			return ToolPrompt
		})
		synctest.Wait()
		unexpected := func(context.Context) ToolStrategy {
			t.Error("an active or completed channel probe was repeated")
			return ToolNative
		}
		TryChannelToolProbe(ctx, ch.Id, ch.NextToolCheckAt, key, unexpected)
		result := make(chan ToolStrategy, 1)
		go func() {
			strategy, err := ResolveToolStrategy(ctx, key, unexpected)
			assert.NoError(t, err)
			result <- strategy
		}()
		synctest.Wait()
		assert.Empty(t, result)
		close(release)
		assert.Equal(t, ToolPrompt, <-result)
		TryChannelToolProbe(ctx, ch.Id, ch.NextToolCheckAt, key, unexpected)
		got, err := LookupToolStrategy(ctx, key, 1024)
		require.NoError(t, err)
		assert.Equal(t, ToolPrompt, got)
	})
}

func TestTryChannelToolProbeFailureLeavesFirstRequestEligible(t *testing.T) {
	for _, tc := range []string{"unknown", "panic", "canceled", "timeout"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				key, ch := dueChannelToolCheck(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				called := false
				TryChannelToolProbe(ctx, ch.Id, ch.NextToolCheckAt, key, func(probe context.Context) ToolStrategy {
					called = true
					switch tc {
					case "panic":
						panic("broken adaptor")
					case "canceled":
						cancel()
						return ToolPrompt
					case "timeout":
						<-probe.Done()
						return ToolPrompt
					}
					return ToolUnknown
				})
				require.True(t, called)
				row, err := model.GetToolCompatibility(t.Context(), key)
				require.NoError(t, err)
				assert.Empty(t, row.ProbeID)
				assert.Empty(t, row.Strategy)
				assert.LessOrEqual(t, row.ExpiresAt, time.Now().Unix())
				TryChannelToolProbe(t.Context(), ch.Id, ch.NextToolCheckAt, key, func(context.Context) ToolStrategy {
					t.Error("repeated channel check retried an inconclusive probe without backing off")
					return ToolNative
				})
				got, err := ResolveToolStrategy(t.Context(), key, func(context.Context) ToolStrategy { return ToolRepair })
				require.NoError(t, err)
				assert.Equal(t, ToolRepair, got)
			})
		})
	}
}

func TestTryChannelToolProbeRefreshUpdatesOnlyConfirmedStrategies(t *testing.T) {
	for _, result := range []ToolStrategy{ToolUnknown, ToolPrompt} {
		t.Run(string(result), func(t *testing.T) {
			key, ch := dueChannelToolCheck(t)
			ctx := t.Context()
			expiry := time.Now().Add(30 * time.Minute).Unix()
			require.NoError(t, model.DB.Create(&model.ToolCompatibility{
				CacheKey: key, Strategy: "native", ExpiresAt: expiry,
			}).Error)
			got, hit, err := CachedToolStrategy(ctx, key, 1024, nil)
			require.NoError(t, err)
			require.True(t, hit)
			require.Equal(t, ToolNative, got)
			TryChannelToolProbe(ctx, ch.Id, ch.NextToolCheckAt, key, func(context.Context) ToolStrategy { return result })
			row, err := model.GetToolCompatibility(ctx, key)
			require.NoError(t, err)
			got, hit, err = CachedToolStrategy(ctx, key, 1024, nil)
			require.NoError(t, err)
			require.True(t, hit)
			if result == ToolUnknown {
				assert.Equal(t, ToolNative, got)
				assert.Equal(t, expiry, row.ExpiresAt)
				assert.Greater(t, row.RefreshAfter, time.Now().Unix())
			} else {
				assert.Equal(t, ToolPrompt, got)
				assert.Greater(t, row.ExpiresAt, expiry)
			}
		})
	}
}

func TestTryChannelToolProbeSkipsWhenRefreshOrProbeSlotsAreBusy(t *testing.T) {
	key, ch := dueChannelToolCheck(t)
	ctx := t.Context()
	unexpected := func(context.Context) ToolStrategy {
		t.Error("channel checks must not compete for busy probe slots")
		return ToolNative
	}
	require.True(t, toolRefreshSlots.TryAcquire(2))
	TryChannelToolProbe(ctx, ch.Id, ch.NextToolCheckAt, key, unexpected)
	toolRefreshSlots.Release(2)
	require.True(t, toolProbes.slots.TryAcquire(8))
	TryChannelToolProbe(ctx, ch.Id, ch.NextToolCheckAt, key, unexpected)
	toolProbes.slots.Release(8)
	row, err := model.GetToolCompatibility(ctx, key)
	require.NoError(t, err)
	assert.Empty(t, row.CacheKey)
	TryChannelToolProbe(ctx, ch.Id, ch.NextToolCheckAt, key, func(context.Context) ToolStrategy { return ToolRepair })
	got, err := LookupToolStrategy(ctx, key, 1024)
	require.NoError(t, err)
	assert.Equal(t, ToolRepair, got)
}
