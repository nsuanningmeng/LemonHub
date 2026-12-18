package model

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Signal once the caller is waiting on its own cancellation channel. This
// keeps the tests deterministic without sleeps or a production test hook.
type waitingRiskReader struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *waitingRiskReader) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestRiskConfigCancelledReaderRejectsSuccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reads := riskReadBatches[int, int]{query: func(context.Context, int) (int, error) {
		cancel()
		return 5, nil
	}}
	got, err := reads.read(ctx, 1)
	require.ErrorIs(t, err, context.Canceled)
	assert.Zero(t, got)
	assert.Empty(t, reads.next)
}

func TestRiskConfigBatchCancellation(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	started := make(chan context.Context, 3)
	release := make(chan struct{})
	reads := riskReadBatches[int, int]{query: func(query context.Context, site int) (int, error) {
		if site == 2 {
			return 9, nil
		}
		started <- query
		select {
		case <-query.Done():
			return 0, query.Err()
		case <-release:
			return 5, nil
		}
	}}
	read := func(parent context.Context) <-chan error {
		c := &waitingRiskReader{Context: parent, waiting: make(chan struct{})}
		result := make(chan error, 1)
		go func() {
			_, err := reads.read(c, 1)
			result <- err
		}()
		select {
		case <-c.waiting:
		case <-ctx.Done():
			t.Fatal("reader never started")
		}
		return result
	}
	first := read(ctx)
	<-started
	other, err := reads.read(ctx, 2)
	require.NoError(t, err)
	assert.Equal(t, 9, other)
	a, cancelA := context.WithCancel(ctx)
	b, cancelB := context.WithCancel(ctx)
	defer cancelA()
	defer cancelB()
	one, two := read(a), read(b)
	release <- struct{}{}
	require.NoError(t, <-first)
	var query context.Context
	select {
	case query = <-started:
	case <-ctx.Done():
		t.Fatal("shared read never started")
	}
	cancelA()
	require.ErrorIs(t, <-one, context.Canceled)
	require.NoError(t, query.Err())
	cancelB()
	require.ErrorIs(t, <-two, context.Canceled)
	require.ErrorIs(t, query.Err(), context.Canceled)
}

func testRiskReadFreshness(t *testing.T, db *gorm.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	channel := Channel{Name: "freshness", Key: "synthetic-freshness"}
	require.NoError(t, db.Create(&channel).Error)
	owner := User{Username: "freshness", SiteId: 52, AffCode: "fresh0"}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&RiskConfigState{SiteID: 52, Version: 4}).Error)
	e := riskcfg.Event{SiteID: 52, UserID: owner.Id, ChannelID: channel.Id, Version: 4, Policy: "default"}
	var calls atomic.Int32
	observed := make(chan chan struct{}, 8)
	// Pause after SQL has taken its snapshot. A grant can commit before the
	// next caller arrives, so attaching it to the first read is unsafe.
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("risk:hold_snapshot", func(tx *gorm.DB) {
		if tx.Statement.Table != "channels" || calls.Add(1) > 2 {
			return
		}
		resume := make(chan struct{})
		observed <- resume
		select {
		case <-resume:
		case <-ctx.Done():
		}
	}))
	defer db.Callback().Query().Remove("risk:hold_snapshot")
	read := func(parent context.Context, event riskcfg.Event, queued bool) <-chan bool {
		c := &waitingRiskReader{Context: parent, waiting: make(chan struct{})}
		result := make(chan bool, 1)
		go func() { result <- RiskDispatchAllowed(c, event, "default") }()
		if queued {
			select {
			case <-c.waiting:
			case <-ctx.Done():
				t.Fatal("caller did not join the pending read")
			}
		}
		return result
	}
	snapshot := func() chan struct{} {
		select {
		case resume := <-observed:
			return resume
		case <-ctx.Done():
			t.Fatal("missing SQL snapshot")
			return nil
		}
	}
	first := read(ctx, e, false)
	resume := snapshot()
	grant := RiskWhitelist{SiteID: e.SiteID, UserID: e.UserID, Version: 1}
	require.NoError(t, db.Create(&grant).Error)
	one := read(ctx, e, true)
	two := read(ctx, e, true)
	close(resume)
	require.True(t, <-first)
	resume = snapshot()
	require.NoError(t, db.Model(&grant).Updates(map[string]any{"version": 2, "revoked": true}).Error)
	e.ExemptionVersion = 2
	after := read(ctx, e, true)
	child, stop := context.WithCancel(ctx)
	abandoned := read(child, e, true)
	stop()
	require.False(t, <-abandoned)
	close(resume)
	assert.False(t, <-one)
	assert.False(t, <-two)
	assert.True(t, <-after)
	assert.EqualValues(t, 3, calls.Load())
}
