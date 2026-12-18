package riskengine

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/risklimit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var burstUser atomic.Int64

// Use one shared, in-process account coordinator so every goroutine, including
// the token bucket and the four engines, runs on the same virtual clock. The
// Redis Lua barrier with four independent connections is tested in risklimit.
func TestFrozenBurstDecisions(t *testing.T) {
	for _, mode := range []string{"distinct", "identical", "pass_first", "pass_last", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg, policy := fixture("omni", "https://example.invalid")
				cfg.Limits.Mode = "single"
				cfg.Nodes[0].TimeoutMS = 9000
				user := int(burstUser.Add(1))
				type pending chan string
				entered := make(chan pending, 500)
				late := make(chan riskcfg.Result, 500)
				var engines [4]*engine
				for i := range engines {
					engines[i] = testEngine(func(_ *http.Request) (int, string) {
						release := make(pending, 1)
						entered <- release
						return 200, <-release
					})
				}
				start := make(chan struct{})
				var denied, inReview, sent, blocked, timedOut atomic.Int64
				for key := range 50 {
					for request := range 10 {
						go func() {
							<-start
							id := fmt.Sprintf("server-%d-%d", key, request)
							ctx := WithAccount(t.Context(), 0, user)
							business, err := risklimit.Acquire(ctx, 0, user, id, cfg.Limits, false)
							if err != nil {
								assert.ErrorIs(t, err, risklimit.ErrRate)
								denied.Add(1)
								return
							}
							defer business.Release()
							slot, err := risklimit.Acquire(ctx, 0, user, id, cfg.Limits, true)
							if !assert.NoError(t, err) {
								return
							}
							inReview.Add(1)
							input := id
							if mode == "identical" {
								input = "same"
							}
							ctx = WithLateHit(ctx, func(hit riskcfg.Result) { late <- hit })
							deadline, cancel := context.WithTimeout(ctx, 3*time.Second)
							defer cancel()
							result := engines[(key*10+request)%4].review(deadline, policy, cfg, input, nil)
							inReview.Add(-1)
							slot.Release()
							switch result.Result {
							case "block":
								blocked.Add(1)
							case "timeout", "pass":
								if result.Result == "timeout" {
									timedOut.Add(1)
									assert.Empty(t, result.Penalties)
								}
								if assert.True(t, business.Valid(ctx)) {
									sent.Add(1)
								}
							default:
								t.Errorf("unexpected %s: %s", result.Result, result.Reason)
							}
						}()
					}
				}
				close(start)
				synctest.Wait()
				assert.EqualValues(t, 492, denied.Load())
				assert.EqualValues(t, 8, inReview.Load())
				assert.Zero(t, sent.Load())
				reviews := make([]pending, 0, len(entered))
				for len(entered) > 0 {
					reviews = append(reviews, <-entered)
				}
				assert.Len(t, reviews, 8)
				if mode == "deadline" {
					time.Sleep(2999 * time.Millisecond)
					synctest.Wait()
					assert.Zero(t, sent.Load())
					time.Sleep(time.Millisecond)
					synctest.Wait()
					assert.EqualValues(t, 8, timedOut.Load())
					assert.EqualValues(t, 8, sent.Load())
				}
				for index, release := range reviews {
					if mode == "pass_first" && index == 0 || mode == "pass_last" && index == 7 {
						release <- omniNegative
					} else {
						release <- omniPositive
					}
					synctest.Wait()
					if mode == "pass_first" {
						assert.EqualValues(t, 1, sent.Load())
					}
					if mode == "pass_last" && index < 7 {
						assert.Zero(t, sent.Load())
					}
				}
				assert.Zero(t, inReview.Load())
				assert.EqualValues(t, 492, denied.Load())
				switch mode {
				case "pass_first", "pass_last":
					assert.EqualValues(t, 1, sent.Load())
					assert.EqualValues(t, 7, blocked.Load())
				case "deadline":
					assert.EqualValues(t, 8, sent.Load())
					assert.Zero(t, blocked.Load())
					require.Len(t, late, 8)
					for len(late) > 0 {
						assert.Empty(t, (<-late).Penalties)
					}
				default:
					assert.EqualValues(t, 8, blocked.Load())
					assert.Zero(t, sent.Load())
				}
			})
		})
	}
}
