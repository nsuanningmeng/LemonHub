package risklimit

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/require"
)

func TestRedisBusinessReplyRecoveryOnlyProvesExistingOwnership(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	server.SetTime(time.Now().Truncate(time.Second))
	store := redisFixture(t, server)
	loser := &lostReply{drop: true}
	store.client.AddHook(loser)
	r := reservation{account: account{site: 9, user: 42}, id: "ingress",
		limits: riskcfg.Limits{Mode: "redis", Business: 1, Review: 1, Rate: 1, Burst: 2}}
	l, err := acquire(ctx, store, r)
	require.NoError(t, err)
	defer l.Release()
	loser.drop = true
	require.True(t, l.Valid(ctx))
	stats, err := store.apply(ctx, inspect, r)
	require.NoError(t, err)
	require.Equal(t, usage{Business: 1, Tokens: 1, Accepted: 1}, stats)

	// A lost reply to a refusal cannot be inferred to be a grant, and
	// reconciling it must not retry take, increment counters or return 429.
	r.id = "other"
	loser.drop = true
	_, err = acquire(ctx, store, r)
	require.ErrorIs(t, err, errUnavailable)
	stats, err = store.apply(ctx, inspect, r)
	require.NoError(t, err)
	require.Equal(t, usage{Business: 1, Tokens: 1, Accepted: 1, BusinessLimited: 1}, stats)
	l.Release()
	loser.drop = true
	require.ErrorIs(t, confirmOwnership(ctx, store, renew, l.slot), errUnavailable)
	stats, err = store.apply(ctx, inspect, r)
	require.NoError(t, err)
	require.Zero(t, stats.Business)
}

type lostOperation struct {
	err error
	ops []operation
}

func (p *lostOperation) apply(_ context.Context, op operation, _ reservation) (usage, error) {
	p.ops = append(p.ops, op)
	return usage{}, p.err
}

func TestBusinessOwnershipConfirmationBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name           string
		err            error
		review, cancel bool
		expect         []operation
	}{
		{"timeout", fmt.Errorf("%w: %w", errUnavailable, context.DeadlineExceeded), false, false, []operation{take, renew}},
		{"disconnected", io.EOF, false, false, []operation{take, renew}},
		{"cancelled", context.DeadlineExceeded, false, true, []operation{take}},
		{"review", context.DeadlineExceeded, true, false, []operation{take}},
		{"denied", ErrRate, false, false, []operation{take}},
		{"unknown owner", errUnavailable, false, false, []operation{take}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			store := &lostOperation{err: tc.err}
			r := reservation{account: account{review: tc.review}, limits: riskcfg.Limits{Mode: "redis"}}
			require.ErrorIs(t, confirmOwnership(ctx, store, take, r), tc.err)
			require.Equal(t, tc.expect, store.ops)
		})
	}
}
