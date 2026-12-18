package riskengine

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The benchmark checks the exact cl100k_base token count of this fixture.
// A serial 762-call review at 8 ms per shard would exceed the 3 s deadline.
func TestBoundedMillionTokenReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const site = 212
		defer Clear(site, "")
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Nodes[0].Concurrency = 64
		input := strings.Repeat(" code", 1_000_000)
		var calls, checks, active, peak atomic.Int32
		e := testEngine(func(r *http.Request) (int, string) {
			calls.Add(1)
			n := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
			}
			time.Sleep(7 * time.Millisecond)
			return http.StatusOK, omniNegative
		})
		ctx := WithAccount(t.Context(), site, 1)
		run := func(input string) (riskcfg.Result, int) {
			child := WithReuse(ctx, site, 1, 1, 0, p.ID)
			out := e.review(child, p, cfg, input, func(ctx context.Context) bool {
				checks.Add(1)
				time.Sleep(time.Millisecond)
				return ctx.Err() == nil
			})
			return out, Commit(child)
		}
		out, reused := run(input)
		require.Equal(t, "pass", out.Result, out.Reason)
		assert.Zero(t, reused)
		assert.EqualValues(t, maxShardLanes, peak.Load())
		assert.EqualValues(t, 762, calls.Load())
		assert.Equal(t, calls.Load(), checks.Load())
		assert.Less(t, out.DurationMS, int64(2000))
		require.Len(t, out.Scores, int(calls.Load()))
		end := 0
		for _, score := range out.Scores {
			require.LessOrEqual(t, score.Start, end)
			require.Greater(t, score.End, end)
			end = score.End
		}
		assert.Equal(t, len(input), end)
		calls.Store(0)
		checks.Store(0)
		out, reused = run(input + strings.Repeat(" code", 100))
		require.Equal(t, "pass", out.Result, out.Reason)
		assert.Equal(t, 761, reused)
		assert.EqualValues(t, 1, calls.Load())
		assert.Equal(t, calls.Load(), checks.Load())
		assert.False(t, out.Scores[len(out.Scores)-1].Cached)
		assert.Zero(t, e.scheduler.stats().Workers)
		assert.Zero(t, e.scheduler.stats().ActiveBytes)
	})
}

func TestParallelShardOrderAndTenantHeadroom(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Workers = 6
		cfg.Nodes[0].Context = 320
		first, others := make(chan struct{}), make(chan struct{})
		var finished atomic.Int32
		e := testEngine(func(r *http.Request) (int, string) {
			var payload map[string]string
			assert.NoError(t, common.DecodeJson(r.Body, &payload))
			if payload["input"] == "peer" {
				return 200, omniNegative
			}
			if strings.HasPrefix(payload["input"], "first") {
				<-first
				return 200, omniPositive
			}
			<-others
			finished.Add(1)
			return 200, omniNegative
		})
		input := "first" + strings.Repeat("word ", 800)
		done := make(chan riskcfg.Result, 1)
		go func() { done <- e.review(WithAccount(t.Context(), 1, 10), p, cfg, input, nil) }()
		synctest.Wait()
		status := e.scheduler.stats()
		assert.Equal(t, cfg.Workers/2, status.Workers)
		assert.Greater(t, status.ActiveBytes, int64(len(input)))
		assert.Equal(t, "pass", e.review(WithAccount(t.Context(), 1, 11), p, cfg, "peer", nil).Result)
		close(others)
		synctest.Wait()
		assert.Empty(t, done)
		assert.Greater(t, finished.Load(), int32(1))
		close(first)
		synctest.Wait()
		out := <-done
		require.Equal(t, "block", out.Result, out.Reason)
		assert.Equal(t, []string{"explicit"}, out.Penalties)
		require.Len(t, out.Scores, int(finished.Load())+1)
		assert.Zero(t, out.Scores[0].Start)
		assert.Equal(t, .999, out.Scores[0].Value)
		for i := 1; i < len(out.Scores); i++ {
			assert.Greater(t, out.Scores[i].Start, out.Scores[i-1].Start)
			assert.Equal(t, .001, out.Scores[i].Value)
		}
		status = e.scheduler.stats()
		assert.Zero(t, status.Workers)
		assert.Zero(t, status.ActiveBytes)
		assert.EqualValues(t, 2, status.Processed)
	})
}

func TestShardFailureCancelsSiblingsWithoutWaitingForTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Nodes[0].Context = 320
		waiting, failure := make(chan struct{}), make(chan struct{})
		var calls atomic.Int32
		e := testEngine(func(r *http.Request) (int, string) {
			if calls.Add(1) == 1 {
				<-failure
				return 503, ""
			}
			<-r.Context().Done()
			<-waiting
			return 200, omniPositive
		})
		done, late := make(chan riskcfg.Result, 1), make(chan riskcfg.Result, 1)
		ctx := WithReuse(t.Context(), 213, 1, 1, 0, p.ID)
		ctx = WithLateHit(ctx, func(out riskcfg.Result) { late <- out })
		go func() { done <- e.review(ctx, p, cfg, strings.Repeat("word ", 800), nil) }()
		synctest.Wait()
		assert.EqualValues(t, 4, calls.Load())
		close(failure)
		synctest.Wait()
		require.Len(t, done, 1)
		out := <-done
		assert.Equal(t, "fault", out.Result)
		assert.Equal(t, "http_503", out.Reason)
		assert.Empty(t, out.Penalties)
		assert.Positive(t, e.scheduler.stats().Workers)
		assert.Zero(t, Commit(ctx))
		close(waiting)
		synctest.Wait()
		require.Len(t, late, 1)
		evidence := <-late
		assert.Equal(t, "late_hit", evidence.Reason)
		assert.Empty(t, evidence.Penalties)
		assert.EqualValues(t, 4, calls.Load())
		assert.Zero(t, e.scheduler.stats().Workers)
		assert.Zero(t, e.scheduler.stats().ActiveBytes)
		assert.Zero(t, Clear(213, p.ID))
	})
}

func TestParallelDeadlineAndCancellation(t *testing.T) {
	for _, scenario := range []string{"deadline", "cancelled", "byte_budget", "observe", "shared_group"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg, p := fixture("omni", "https://example.invalid")
				cfg.WaitMS = 100
				cfg.Nodes[0].Context = 320
				input := strings.Repeat("word ", 800)
				lanes := 4
				switch scenario {
				case "byte_budget":
					cfg.QueueBytes = int64(len(input))
					lanes = 1
				case "observe":
					cfg.Mode = "observe"
					cfg.BackgroundMS = cfg.WaitMS
					lanes = 1
				case "shared_group":
					cfg.Nodes[1].Group = cfg.Nodes[0].Group
					cfg.Nodes[1].Concurrency = 4
					lanes = 2
				}
				var calls atomic.Int32
				e := testEngine(func(r *http.Request) (int, string) {
					calls.Add(1)
					<-r.Context().Done()
					return 503, ""
				})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan riskcfg.Result, 1)
				go func() { done <- e.review(ctx, p, cfg, input, nil) }()
				synctest.Wait()
				assert.EqualValues(t, lanes, calls.Load())
				assert.Equal(t, lanes, e.scheduler.stats().Workers)
				if scenario == "cancelled" {
					cancel()
				} else {
					time.Sleep(100 * time.Millisecond)
				}
				synctest.Wait()
				require.Len(t, done, 1)
				out := <-done
				if scenario == "cancelled" {
					assert.Equal(t, "cancelled", out.Result)
				} else {
					assert.Equal(t, "timeout", out.Result, out.Reason)
				}
				assert.Empty(t, out.Penalties)
				assert.Zero(t, e.scheduler.stats().Workers)
				assert.Zero(t, e.scheduler.stats().ActiveBytes)
				assert.EqualValues(t, lanes, calls.Load())
			})
		})
	}
}
