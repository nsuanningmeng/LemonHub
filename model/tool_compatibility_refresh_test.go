package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedToolRefresh(t *testing.T, entry ToolCompatibility) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&ToolCompatibility{}))
	require.NoError(t, DB.Create(&entry).Error)
	t.Cleanup(func() {
		assert.NoError(t, DB.Where("cache_key = ?", entry.CacheKey).Delete(&ToolCompatibility{}).Error)
	})
}

func TestToolCompatibilityRefreshClaimsOnceAndKeepsServing(t *testing.T) {
	ctx := t.Context()
	now := time.Now().Unix()
	expiry := now + 600
	seedToolRefresh(t, ToolCompatibility{CacheKey: "shared", Strategy: "native", ExpiresAt: expiry})

	type claim struct {
		token int64
		won   bool
		err   error
	}
	start := make(chan struct{})
	results := make(chan claim, 2)
	for _, token := range []int64{now + 90, now + 120} {
		go func() {
			<-start
			won, err := ClaimToolCompatibilityRefresh(ctx, "shared", "native", expiry, now, token)
			results <- claim{token, won, err}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	require.NoError(t, winner.err)
	require.NoError(t, loser.err)
	require.NotEqual(t, winner.won, loser.won)
	if !winner.won {
		winner, loser = loser, winner
	}

	// A request arriving during background I/O serves the prior result.
	strategy, owner, err := GetOrClaimToolCompatibility(ctx, "shared", now, now+20)
	require.NoError(t, err)
	assert.Equal(t, "native", strategy)
	assert.Empty(t, owner)

	saved, err := FinishToolCompatibilityRefresh(ctx, "shared", "native", expiry, loser.token, "repair", expiry+60)
	require.NoError(t, err)
	assert.False(t, saved)
	saved, err = FinishToolCompatibilityRefresh(ctx, "shared", "native", expiry, winner.token, "prompt", expiry+60)
	require.NoError(t, err)
	require.True(t, saved)
	entry, err := GetToolCompatibility(ctx, "shared")
	require.NoError(t, err)
	assert.Equal(t, ToolCompatibility{CacheKey: "shared", Strategy: "prompt", ExpiresAt: expiry + 60}, entry)
}

func TestToolCompatibilityRefreshRespectsSnapshotAndCooldown(t *testing.T) {
	ctx := t.Context()
	now := time.Now().Unix()
	expiry := now + 600
	seedToolRefresh(t, ToolCompatibility{CacheKey: "current", Strategy: "native", ExpiresAt: expiry, RecheckAfter: now - 60})

	for _, tc := range []struct {
		strategy string
		expiry   int64
		at       int64
		token    int64
	}{
		{"prompt", expiry, now, now + 90},       // replaced strategy
		{"native", expiry - 1, now, now + 90},   // stale expiry
		{"native", expiry, expiry, expiry + 90}, // no longer fresh
		{"native", expiry, now, now},            // empty lease
		{"native", expiry, now - 61, now + 90},  // foreground cooldown
	} {
		won, err := ClaimToolCompatibilityRefresh(ctx, "current", tc.strategy, tc.expiry, tc.at, tc.token)
		require.NoError(t, err)
		assert.False(t, won, "%+v", tc)
	}

	// An inconclusive refresh leaves the old TTL and the cooldown intact.
	won, err := ClaimToolCompatibilityRefresh(ctx, "current", "native", expiry, now-60, now)
	require.NoError(t, err)
	require.True(t, won)
	won, err = ClaimToolCompatibilityRefresh(ctx, "current", "native", expiry, now-1, now+90)
	require.NoError(t, err)
	assert.False(t, won)
	saved, err := FinishToolCompatibilityRefresh(ctx, "current", "native", expiry, now, "repair", expiry+60)
	require.NoError(t, err)
	assert.False(t, saved)
	won, err = ClaimToolCompatibilityRefresh(ctx, "current", "native", expiry, now, now+90)
	require.NoError(t, err)
	assert.True(t, won)
}

func TestToolCompatibilityRefreshCannotUndoForegroundFailure(t *testing.T) {
	ctx := t.Context()
	now := time.Now().Unix()
	expiry, token := now+600, now+120
	seedToolRefresh(t, ToolCompatibility{CacheKey: "failed", Strategy: "native", ExpiresAt: expiry})
	won, err := ClaimToolCompatibilityRefresh(ctx, "failed", "native", expiry, now, token)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, InvalidateToolCompatibility(ctx, "failed", "native", now, now+60))
	failed, err := GetToolCompatibility(ctx, "failed")
	require.NoError(t, err)
	assert.Zero(t, failed.RefreshAfter)
	assert.Equal(t, now, failed.ExpiresAt)

	_, foreground, err := GetOrClaimToolCompatibility(ctx, "failed", now, now+20)
	require.NoError(t, err)
	require.NotEmpty(t, foreground)
	require.NoError(t, FinishToolProbe(ctx, "failed", foreground, "native", expiry))
	saved, err := FinishToolCompatibilityRefresh(ctx, "failed", "native", expiry, token, "prompt", expiry+60)
	require.NoError(t, err)
	assert.False(t, saved)
	current, err := GetToolCompatibility(ctx, "failed")
	require.NoError(t, err)
	assert.Equal(t, "native", current.Strategy)
	assert.Equal(t, now+60, current.RecheckAfter)
	assert.Zero(t, current.RefreshAfter)
}

func TestToolCompatibilityRefreshYieldsToExpiryAndForegroundClaim(t *testing.T) {
	ctx := t.Context()
	now := time.Now().Unix()
	seedToolRefresh(t, ToolCompatibility{CacheKey: "expired", Strategy: "native", ExpiresAt: now, RefreshAfter: now + 90})
	saved, err := FinishToolCompatibilityRefresh(ctx, "expired", "native", now, now+90, "prompt", now+600)
	require.NoError(t, err)
	assert.False(t, saved)
	_, id, err := GetOrClaimToolCompatibility(ctx, "expired", now, now+20)
	require.NoError(t, err)
	require.NotEmpty(t, id)
	claim, err := GetToolCompatibility(ctx, "expired")
	require.NoError(t, err)
	assert.Equal(t, id, claim.ProbeID)
	assert.Zero(t, claim.RefreshAfter)
	won, err := ClaimToolCompatibilityRefresh(ctx, "expired", claim.Strategy, claim.ExpiresAt, now, now+120)
	require.NoError(t, err)
	assert.False(t, won)
}

func TestToolCompatibilityRefreshRacingFailureCannotExtendBrokenStrategy(t *testing.T) {
	ctx := t.Context()
	now := time.Now().Unix()
	expiry, token := now+600, now+120
	seedToolRefresh(t, ToolCompatibility{CacheKey: "renewing", Strategy: "native", ExpiresAt: expiry, RefreshAfter: token})

	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		_, err := FinishToolCompatibilityRefresh(ctx, "renewing", "native", expiry, token, "native", expiry+600)
		results <- err
	}()
	go func() {
		<-start
		results <- InvalidateToolCompatibility(ctx, "renewing", "native", now, now+60)
	}()
	close(start)
	first, second := <-results, <-results
	require.NoError(t, first)
	require.NoError(t, second)
	entry, err := GetToolCompatibility(ctx, "renewing")
	require.NoError(t, err)
	assert.Equal(t, now, entry.ExpiresAt)
	assert.Equal(t, now+60, entry.RecheckAfter)
	assert.Zero(t, entry.RefreshAfter)
}
