package model

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRewardActivityBatchAckDeletesOnePagePerStatementAndPreservesUndeliveredRows(t *testing.T) {
	setupRewardActivityEventTestDB(t)
	// Use overlapping IDs so that routing a log acknowledgement to the main
	// store (or vice versa) would delete another event.
	events := make([]RewardActivityEvent, 102)
	for i := range events {
		events[i] = RewardActivityEvent{Id: int64(i + 1), Kind: "usage", UserID: i + 1, OccurredAt: 123, Confirmed: true}
	}
	require.NoError(t, LOG_DB.CreateInBatches(&events, 50).Error)
	require.NoError(t, DB.Create(&events[0]).Error)
	require.NoError(t, DB.Create(&events[101]).Error)
	items := []PendingRewardActivityEvent{{Source: RewardActivitySourceMain, Event: events[101]}}
	for _, event := range events[:101] {
		items = append(items, PendingRewardActivityEvent{Source: RewardActivitySourceLog, Event: event})
	}

	var deleted []int64
	require.NoError(t, LOG_DB.Callback().Delete().After("gorm:delete").Register("test:ack-count", func(tx *gorm.DB) {
		deleted = append(deleted, tx.RowsAffected)
	}))
	require.NoError(t, ackRewardActivityEvents(context.Background(), items))
	assert.Equal(t, []int64{100, 1}, deleted)
	var mainRows, logRows []RewardActivityEvent
	require.NoError(t, DB.Find(&mainRows).Error)
	require.NoError(t, LOG_DB.Find(&logRows).Error)
	assert.Equal(t, events[:1], mainRows)
	assert.Equal(t, events[101:], logRows)
}

func TestRewardActivityBatchAckRequiresEachExactIdentityAndConfirmation(t *testing.T) {
	setupRewardActivityEventTestDB(t)
	events := []RewardActivityEvent{
		{Id: 1, Kind: "usage", UserID: 12, OccurredAt: 100, Confirmed: true},
		{Id: 2, Kind: "topup", UserID: 12, OccurredAt: 100, Confirmed: true},
		{Id: 3, Kind: "usage", UserID: 13, OccurredAt: 100, Confirmed: true},
		{Id: 4, Kind: "usage", UserID: 12, OccurredAt: 101, Confirmed: true},
		{Id: 5, Kind: "usage", UserID: 12, OccurredAt: 100, Confirmed: false},
	}
	require.NoError(t, DB.Create(&events).Error)
	// Include two valid deliveries. Each stale field also appears in a valid
	// delivery, so checking the individual columns independently is unsafe.
	var items []PendingRewardActivityEvent
	for _, event := range events {
		stale := events[0]
		stale.Id = event.Id
		items = append(items, PendingRewardActivityEvent{Source: RewardActivitySourceMain, Event: stale})
	}
	other := RewardActivityEvent{Id: 6, Kind: "topup", UserID: 13, OccurredAt: 101, Confirmed: true}
	require.NoError(t, DB.Create(&other).Error)
	items = append(items, PendingRewardActivityEvent{Source: RewardActivitySourceMain, Event: other})
	require.NoError(t, ackRewardActivityEvents(context.Background(), items))
	require.NoError(t, ackRewardActivityEvents(context.Background(), items))
	var preserved []RewardActivityEvent
	require.NoError(t, DB.Order("id").Find(&preserved).Error)
	assert.Equal(t, events[1:], preserved)
}

func TestRewardActivityBatchAckRejectsInvalidItemsBeforeDeleting(t *testing.T) {
	setupRewardActivityEventTestDB(t)
	event := RewardActivityEvent{Kind: "usage", UserID: 12, OccurredAt: 100, Confirmed: true}
	require.NoError(t, DB.Create(&event).Error)
	valid := PendingRewardActivityEvent{Source: RewardActivitySourceMain, Event: event}
	common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
	for _, invalid := range []PendingRewardActivityEvent{
		{Source: "invalid", Event: event},
		{Source: RewardActivitySourceMain, Event: RewardActivityEvent{Confirmed: true}},
		{Source: RewardActivitySourceMain, Event: RewardActivityEvent{Id: event.Id}},
		{Source: RewardActivitySourceLog, Event: event},
	} {
		require.Error(t, ackRewardActivityEvents(context.Background(), []PendingRewardActivityEvent{valid, invalid}))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, ackRewardActivityEvents(ctx, []PendingRewardActivityEvent{valid}), context.Canceled)
	var retained RewardActivityEvent
	require.NoError(t, DB.First(&retained, event.Id).Error)
	assert.Equal(t, event, retained)
}

func TestRewardActivityBatchAckRetriesAcrossIndependentStoreCommits(t *testing.T) {
	setupRewardActivityEventTestDB(t)
	ctx := context.Background()
	event := RewardActivityEvent{Id: 1, Kind: "usage", UserID: 12, OccurredAt: 100, Confirmed: true}
	require.NoError(t, DB.Create(&event).Error)
	require.NoError(t, LOG_DB.Create(&event).Error)
	items, err := ListPendingRewardActivityEvents(ctx, 10)
	require.NoError(t, err)
	require.Len(t, items, 2)

	failure := errors.New("log acknowledgement unavailable")
	const callback = "test:ack-failure"
	require.NoError(t, LOG_DB.Callback().Delete().Before("gorm:delete").Register(callback, func(tx *gorm.DB) {
		tx.AddError(failure)
	}))
	require.ErrorIs(t, ackRewardActivityEvents(ctx, items), failure)
	waiting, err := ListPendingRewardActivityEvents(ctx, 10)
	require.NoError(t, err)
	assert.Equal(t, []PendingRewardActivityEvent{{Source: RewardActivitySourceLog, Event: event}}, waiting)

	require.NoError(t, LOG_DB.Callback().Delete().Remove(callback))
	require.NoError(t, ackRewardActivityEvents(ctx, items))
	waiting, err = ListPendingRewardActivityEvents(ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, waiting)
}
