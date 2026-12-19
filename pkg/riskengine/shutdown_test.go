package riskengine

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/require"
)

func TestShutdownWaitsForLateEvidenceHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.WaitMS = 100
		respond := make(chan struct{})
		e := testEngine(func(*http.Request) (int, string) {
			<-respond
			return http.StatusOK, omniPositive
		})
		// Pause the late callback just before it would enqueue its evidence.
		late := make(chan riskcfg.Result, 1)
		handoff := make(chan struct{})
		ctx := WithLateHit(t.Context(), func(r riskcfg.Result) {
			late <- r
			<-handoff
		})
		out := e.review(ctx, p, cfg, "fixture", nil)
		close(respond)
		synctest.Wait()
		stop, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		err := e.stopAndWait(stop)
		cancel()
		close(handoff)
		synctest.Wait()
		require.Equal(t, "timeout", out.Result)
		require.Len(t, late, 1)
		require.Equal(t, "late_hit", (<-late).Reason)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		finish, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		require.NoError(t, e.stopAndWait(finish))
	})
}
