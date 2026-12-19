package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Shape of a v0.5.33 tool strategy without observation metadata.
type legacyToolCompatibility struct {
	CacheKey     string `gorm:"type:varchar(64);primaryKey"`
	Strategy     string `gorm:"type:varchar(16);not null"`
	ProbeID      string `gorm:"type:varchar(32);not null"`
	ExpiresAt    int64  `gorm:"not null;index"`
	RecheckAfter int64  `gorm:"not null;default:0"`
	RefreshAfter int64  `gorm:"not null;default:0"`
}

func (legacyToolCompatibility) TableName() string { return "tool_compatibilities" }

func TestChannelToolStrategiesKeepOlderLocksAheadOfNewObservations(t *testing.T) {
	setupToolStore(t)
	require.NoError(t, DB.AutoMigrate(&ToolCompatibility{}))
	require.NoError(t, DB.Create(&[]ToolCompatibility{
		{ChannelID: 355, CacheKey: "locked", ObservedAt: 10, Locked: true},
		{ChannelID: 355, CacheKey: "automatic", ObservedAt: 20},
		{ChannelID: 355, CacheKey: "legacy", ObservedAt: 30},
	}).Error)
	require.NoError(t, DB.Model(&ToolCompatibility{}).Where("cache_key = ?", "legacy").UpdateColumn("locked", nil).Error)
	rows, err := ListChannelToolStrategies(t.Context(), 355)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, "locked", rows[0].CacheKey)
	assert.Equal(t, "legacy", rows[1].CacheKey)
	assert.Equal(t, "automatic", rows[2].CacheKey)
}

func TestToolCompatibilityLegacyObservationsAndManualLock(t *testing.T) {
	setupToolStore(t)
	ctx := t.Context()
	now := time.Now().Unix()
	require.NoError(t, DB.AutoMigrate(&legacyToolCompatibility{}))
	require.NoError(t, DB.Create(&legacyToolCompatibility{CacheKey: "route", Strategy: "native", ExpiresAt: now + 86400}).Error)
	for range 2 {
		require.NoError(t, DB.AutoMigrate(&ToolCompatibility{}))
	}
	target := ToolCompatibility{CacheKey: "route", ChannelID: 355, UpstreamModel: "mapped", UpstreamProtocol: "gemini", Stream: true}
	row, err := GetToolCompatibility(ctx, target.CacheKey)
	require.NoError(t, err)
	require.Equal(t, "native", row.Strategy)
	require.NoError(t, RecordToolObservation(ctx, target, "native", "missing_required", now))
	row, err = GetToolCompatibility(ctx, target.CacheKey)
	require.NoError(t, err)
	assert.Equal(t, "native", row.Strategy)
	assert.Equal(t, 1, row.Failures)
	rows, err := ListChannelToolStrategies(ctx, 355)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "prompt", rows[0].ForcedTrialStrategy)
	assert.Greater(t, rows[0].ForcedTrialUntil, now)
	require.NoError(t, SetChannelToolStrategy(ctx, 355, ToolStrategyEdit{CacheKey: "route", Strategy: "native"}))
	rows, err = ListChannelToolStrategies(ctx, 355)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Empty(t, rows[0].ForcedTrialStrategy)
	assert.Zero(t, rows[0].ForcedTrialUntil)
	require.NoError(t, SetChannelToolStrategy(ctx, 355, ToolStrategyEdit{CacheKey: "route", Strategy: "auto"}))
	require.NoError(t, RecordToolObservation(ctx, target, "native", "", now+1))
	require.NoError(t, RecordToolObservation(ctx, target, "native", "invalid_arguments", now+2))
	row, err = GetToolCompatibility(ctx, target.CacheKey)
	require.NoError(t, err)
	assert.Equal(t, "native", row.Strategy, "a valid native call breaks a streak")
	require.NoError(t, RecordToolObservation(ctx, target, "native", "missing_required", now+3))
	rows, err = ListChannelToolStrategies(ctx, 355)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "prompt", rows[0].Strategy)
	assert.Equal(t, "mapped", rows[0].UpstreamModel)
	assert.Equal(t, "gemini", rows[0].UpstreamProtocol)
	assert.True(t, rows[0].Stream)
	edit := ToolStrategyEdit{CacheKey: "route", Strategy: "reset"}
	require.ErrorIs(t, SetChannelToolStrategy(ctx, 356, edit), gorm.ErrRecordNotFound)
	edit.Strategy = "native"
	require.NoError(t, SetChannelToolStrategy(ctx, 355, edit))
	require.NoError(t, SetChannelToolStrategy(ctx, 355, edit))
	require.NoError(t, RecordToolObservation(ctx, target, "native", "missing_required", now+4))
	row, err = GetToolCompatibility(ctx, target.CacheKey)
	require.NoError(t, err)
	assert.True(t, row.Locked)
	assert.Equal(t, "native", row.Strategy)
	edit.Strategy = "auto"
	require.NoError(t, SetChannelToolStrategy(ctx, 355, edit))
	row, err = GetToolCompatibility(ctx, target.CacheKey)
	require.NoError(t, err)
	assert.False(t, row.Locked)
	assert.Equal(t, "missing_required", row.LastFailure)
	edit.Strategy = "reset"
	require.NoError(t, SetChannelToolStrategy(ctx, 355, edit))
	rows, err = ListChannelToolStrategies(ctx, 355)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestToolCompatibilityRealEvidenceFencesLateBackgroundProbe(t *testing.T) {
	setupToolStore(t)
	require.NoError(t, DB.AutoMigrate(&ToolCompatibility{}))
	now := time.Now().Unix()
	target := ToolCompatibility{CacheKey: "delayed", ChannelID: 355}
	_, lease, err := GetOrClaimToolCompatibility(t.Context(), target.CacheKey, now, now+120)
	require.NoError(t, err)
	require.NotEmpty(t, lease)
	require.NoError(t, RecordToolObservation(t.Context(), target, "unknown", "text_call", now))
	require.Error(t, FinishToolProbe(t.Context(), target.CacheKey, lease, "native", now+86400))
	row, err := GetToolCompatibility(t.Context(), target.CacheKey)
	require.NoError(t, err)
	trial, until := row.ForcedToolTrial(now)
	assert.Equal(t, "repair", trial)
	assert.Equal(t, "unknown", row.Strategy)
	trial, _ = row.ForcedToolTrial(until)
	assert.Empty(t, trial)
	require.NoError(t, RecordToolObservation(t.Context(), target, "unknown", "text_call", now+1))
	row, err = GetToolCompatibility(t.Context(), target.CacheKey)
	require.NoError(t, err)
	assert.Equal(t, "repair", row.Strategy)
	assert.Empty(t, row.ProbeID)
}

func TestToolCompatibilityMissedRecheckKeepsConfirmedDowngrade(t *testing.T) {
	setupToolStore(t)
	now := time.Now().Unix()
	seedToolRefresh(t, ToolCompatibility{CacheKey: "missed", ChannelID: 355, DegradedAt: now - 8*86400, Strategy: "prompt", ExpiresAt: now - 86400})
	require.NoError(t, PruneToolCompatibility(t.Context(), now))
	strategy, owner, err := GetOrClaimToolCompatibility(t.Context(), "missed", now, now+120)
	require.NoError(t, err)
	assert.Equal(t, "prompt", strategy)
	assert.Empty(t, owner)
	row, err := GetToolCompatibility(t.Context(), "missed")
	require.NoError(t, err)
	require.Greater(t, row.ExpiresAt, now)
	claimed, err := ClaimToolCompatibilityRefresh(t.Context(), row.CacheKey, row.Strategy, row.ExpiresAt, now, now+120)
	require.NoError(t, err)
	require.True(t, claimed)
	saved, err := FinishToolCompatibilityRefresh(t.Context(), row.CacheKey, row.Strategy, row.ExpiresAt, now+120, "native", now+7*86400)
	require.NoError(t, err)
	require.True(t, saved)
	row, err = GetToolCompatibility(t.Context(), "missed")
	require.NoError(t, err)
	assert.Equal(t, "prompt", row.Strategy)
	assert.Equal(t, 1, row.Recoveries)
}

func TestToolCompatibilityManualUnlockKeepsRecoveryInterval(t *testing.T) {
	setupToolStore(t)
	now := time.Now().Unix()
	seedToolRefresh(t, ToolCompatibility{
		CacheKey: "recheck", ChannelID: 355, Strategy: "prompt", ExpiresAt: now + 7*86400,
		DegradedAt: now - 86400, Recoveries: 1, RecheckAfter: now + 86400,
	})
	for _, mode := range []string{"prompt", "auto"} {
		require.NoError(t, SetChannelToolStrategy(t.Context(), 355, ToolStrategyEdit{CacheKey: "recheck", Strategy: mode}))
	}
	row, err := GetToolCompatibility(t.Context(), "recheck")
	require.NoError(t, err)
	require.False(t, row.Locked)
	require.Equal(t, 1, row.Recoveries)
	claimed, err := ClaimToolCompatibilityRefresh(t.Context(), row.CacheKey, row.Strategy, row.ExpiresAt, now+60, now+120)
	require.NoError(t, err)
	assert.False(t, claimed, "a lock cycle cannot authorize two recovery checks on the same day")
}

func TestToolObservationDoesNotRestoreNativeDuringRecoveryGrace(t *testing.T) {
	setupToolStore(t)
	now := time.Now().Unix()
	seedToolRefresh(t, ToolCompatibility{
		CacheKey: "awaiting", ChannelID: 355, Strategy: "repair", ExpiresAt: now - 10, DegradedAt: now - 7*86400, Recoveries: 1,
	})
	// A turn sent with no usable cache lookup falls back to native.
	target := ToolCompatibility{CacheKey: "awaiting", ChannelID: 355}
	require.NoError(t, RecordToolObservation(t.Context(), target, "unknown", "", now))
	row, err := GetToolCompatibility(t.Context(), target.CacheKey)
	require.NoError(t, err)
	assert.Equal(t, "repair", row.Strategy)
	assert.Equal(t, 1, row.Recoveries)
}

func TestToolCompatibilityRetiredDowngradeStartsFresh(t *testing.T) {
	setupToolStore(t)
	now := time.Now().Unix()
	seedToolRefresh(t, ToolCompatibility{
		CacheKey: "retired", ChannelID: 355, Strategy: "prompt", ExpiresAt: now - 31*86400, DegradedAt: now - 38*86400, Recoveries: 1,
	})
	_, probeID, err := GetOrClaimToolCompatibility(t.Context(), "retired", now, now+120)
	require.NoError(t, err)
	require.NotEmpty(t, probeID)
	require.NoError(t, FinishToolProbe(t.Context(), "retired", probeID, "native", now+7*86400))
	seedToolRefresh(t, ToolCompatibility{
		CacheKey: "long", ChannelID: 355, Strategy: "repair", ExpiresAt: now - 1, DegradedAt: now - 7*86400, ContextFloor: 8192,
	})
	require.NoError(t, RecordToolObservation(t.Context(), ToolCompatibility{CacheKey: "long", ChannelID: 355, ContextFloor: 8192}, "native", "", now))
	for _, key := range []string{"retired", "long"} {
		entry, err := GetToolCompatibility(t.Context(), key)
		require.NoError(t, err)
		assert.Equal(t, "native", entry.Strategy)
		assert.Zero(t, entry.DegradedAt, key)
		assert.Zero(t, entry.Recoveries, key)
	}
}
