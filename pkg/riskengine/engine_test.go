package riskengine

import (
	"context"
	"io"
	"net/http"
	"net/http/httptrace"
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

type mockTransport func(*http.Request) (int, string)

func (m mockTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	if trace := httptrace.ContextClientTrace(r.Context()); trace != nil && trace.WroteRequest != nil {
		trace.WroteRequest(httptrace.WroteRequestInfo{})
	}
	status, data := m(r)
	return &http.Response{Request: r, Body: io.NopCloser(strings.NewReader(data)), StatusCode: status, Header: make(http.Header)}, nil
}

func testEngine(m mockTransport) *engine {
	return newEngine(&http.Client{Transport: m})
}

func TestIndependentDirectionSurvivesPartialOutage(t *testing.T) {
	for _, status := range []int{429, 503, 529} {
		cfg, p := fixture("split", "https://example.invalid")
		p.Directions = append(p.Directions, cfg.Policies[0].Directions[3])
		e := testEngine(func(r *http.Request) (int, string) {
			if strings.HasSuffix(r.URL.Path, "moderations") {
				return 200, omniPositive
			}
			return status, "node error with private text"
		})
		out := e.review(t.Context(), p, cfg, "example", nil)
		require.Equal(t, "block", out.Result)
		assert.Equal(t, []string{"explicit"}, out.Penalties)
		assert.Equal(t, []string{"intrusion"}, out.Missing)
		assert.NotContains(t, out.Reason, "private text")
	}
}

func TestIndependentBlockCancelsOtherWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("split", "https://example.invalid")
		p.Directions = append(p.Directions, cfg.Policies[0].Directions[3])
		waiting := make(chan struct{})
		stopped := make(chan struct{})
		e := testEngine(func(r *http.Request) (int, string) {
			if strings.HasSuffix(r.URL.Path, "moderations") {
				<-waiting
				return 200, omniPositive
			}
			close(waiting)
			<-r.Context().Done()
			close(stopped)
			return 503, ""
		})
		out := e.review(t.Context(), p, cfg, "example", nil)
		require.Equal(t, "block", out.Result)
		assert.Equal(t, []string{"explicit"}, out.Penalties)
		<-stopped
		synctest.Wait()
		assert.Zero(t, e.scheduler.stats().Workers)
	})
}

func TestSharedDeadlineAndLateResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Nodes[0].TimeoutMS = 9000
		unblock := make(chan struct{})
		e := testEngine(func(r *http.Request) (int, string) {
			<-unblock
			return 200, omniPositive
		})
		late := make(chan riskcfg.Result, 1)
		out := make(chan riskcfg.Result, 1)
		var providerMS atomic.Int64
		ctx := WithLateHit(WithTiming(t.Context(), &providerMS), func(result riskcfg.Result) { late <- result })
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		// Advance fake time to include the cost of preparation.
		<-time.After(250 * time.Millisecond)
		go func() { out <- e.review(ctx, p, cfg, "example", nil) }()
		synctest.Wait()
		<-time.After(2749 * time.Millisecond)
		synctest.Wait()
		assert.Empty(t, out)
		<-time.After(time.Millisecond)
		synctest.Wait()
		require.Len(t, out, 1)
		final := <-out
		assert.Equal(t, "timeout", final.Result)
		assert.EqualValues(t, 2750, providerMS.Load())
		assert.Empty(t, final.Penalties)
		close(unblock)
		synctest.Wait()
		require.Len(t, late, 1)
		evidence := <-late
		assert.Equal(t, "late_hit", evidence.Reason)
		assert.Empty(t, evidence.Penalties)
		assert.Equal(t, []string{"explicit"}, evidence.Hits)
		assert.Zero(t, e.scheduler.stats().Workers)
	})
}

func TestShortNodeTimeoutAndCallerCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Nodes[0].TimeoutMS = 100
		e := testEngine(func(r *http.Request) (int, string) {
			<-r.Context().Done()
			return 503, ""
		})
		out := e.review(t.Context(), p, cfg, "example", nil)
		assert.Equal(t, "fault", out.Result)
		assert.Equal(t, "node_timeout", out.Reason)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		results := make(chan riskcfg.Result, 1)
		go func() { results <- e.review(ctx, p, cfg, "example", nil) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		assert.Equal(t, "cancelled", (<-results).Result)
		assert.Zero(t, e.scheduler.stats().Workers)
	})
}

func TestHealthyGroupRemainsUsableWhenPeerOpens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Failures, cfg.MinSamples = 1, 1
		cfg.Nodes[0].Group = cfg.Nodes[1].Group
		e := testEngine(func(r *http.Request) (int, string) { return 429, "" })
		out := e.review(t.Context(), p, cfg, "example", nil)
		assert.Equal(t, "fault", out.Result)
		assert.Equal(t, "http_429", out.Reason)
		p.Mode = jev
		ready, _ := e.availability(t.Context(), p, cfg)
		assert.False(t, ready)
		cfg.Nodes[1].Group = "independent"
		ready, _ = e.availability(t.Context(), p, cfg)
		assert.True(t, ready)
	})
}

func TestBreakerInterruptsWaitingRequestsAndRecoversBySyntheticProbes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Failures, cfg.MinSamples, cfg.CooldownSec, cfg.Recovery = 1, 1, 1, 2
		var attempts, probes atomic.Int32
		e := testEngine(func(r *http.Request) (int, string) {
			var payload map[string]string
			assert.NoError(t, common.DecodeJson(r.Body, &payload))
			if payload["input"] == "The sky is blue." {
				if probes.Add(1) == 1 {
					return 503, ""
				}
				return 200, omniNegative
			}
			switch attempts.Add(1) {
			case 1:
				<-r.Context().Done()
				return 503, ""
			case 2:
				return 503, ""
			default:
				return 200, omniNegative
			}
		})
		waiter := make(chan riskcfg.Result, 1)
		go func() { waiter <- e.review(t.Context(), p, cfg, "synthetic user data", nil) }()
		synctest.Wait()
		out := e.review(t.Context(), p, cfg, "trigger", nil)
		require.Equal(t, "fault", out.Result)
		synctest.Wait()
		require.Len(t, waiter, 1)
		assert.Equal(t, "circuit_open", (<-waiter).Reason)
		assert.Equal(t, "unavailable", e.review(t.Context(), p, cfg, "rejected", nil).Reason)
		assert.EqualValues(t, 2, attempts.Load())
		assert.Zero(t, e.scheduler.stats().Workers)
		<-time.After(1500 * time.Millisecond)
		synctest.Wait()
		require.EqualValues(t, 1, probes.Load())
		ready, _ := e.availability(t.Context(), p, cfg)
		assert.False(t, ready)
		<-time.After(4 * time.Second)
		synctest.Wait()
		ready, _ = e.availability(t.Context(), p, cfg)
		require.True(t, ready)
		require.EqualValues(t, 3, probes.Load())
		out = e.review(t.Context(), p, cfg, "after recovery", nil)
		assert.Equal(t, "pass", out.Result)
		assert.EqualValues(t, 3, attempts.Load())
	})
}

func TestWaitingBytesAndTenantIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Workers, cfg.Queue, cfg.QueueBytes = 2, 2, 10
		release := make(chan struct{})
		e := testEngine(func(r *http.Request) (int, string) {
			var body map[string]string
			assert.NoError(t, common.DecodeJson(r.Body, &body))
			if body["input"] != "B" {
				<-release
			}
			return 200, omniNegative
		})
		tenantA := WithAccount(t.Context(), 1, 10)
		tenantB := WithAccount(t.Context(), 1, 11)
		done := make(chan riskcfg.Result, 2)
		for range 2 {
			go func() { done <- e.review(tenantA, p, cfg, "AAAA", nil) }()
		}
		synctest.Wait()
		status := e.scheduler.stats()
		assert.Equal(t, 1, status.Workers)
		assert.Equal(t, 1, status.Queued)
		assert.EqualValues(t, 4, status.QueueBytes)
		assert.Equal(t, "queue_full", e.review(tenantA, p, cfg, "AAA", nil).Reason)
		assert.Equal(t, "pass", e.review(tenantB, p, cfg, "B", nil).Result)
		close(release)
		synctest.Wait()
		require.Len(t, done, 2)
		for range 2 {
			assert.Equal(t, "pass", (<-done).Result)
		}
		assert.Zero(t, e.scheduler.stats().ActiveBytes)
		assert.Zero(t, e.scheduler.stats().QueueBytes)
	})
}

func TestMissingCategoryDoesNotDisableHealthyCategory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.Failures, cfg.MinSamples, cfg.CooldownSec, cfg.Recovery = 1, 1, 1, 1
		p.Directions = append(p.Directions, cfg.Policies[0].Directions[2])
		var calls atomic.Int32
		e := testEngine(func(r *http.Request) (int, string) {
			if calls.Add(1) > 2 {
				return 200, `{"model":"omni-moderation-latest","results":[{"category_scores":{"sexual":0,"sexual/minors":0}}]}`
			}
			return 200, omniPositive
		})
		out := e.review(t.Context(), p, cfg, "example", nil)
		require.Equal(t, "block", out.Result)
		assert.Equal(t, []string{"minor"}, out.Missing)
		assert.Equal(t, []string{"explicit"}, out.Penalties)
		minor := p
		minor.Directions = p.Directions[1:]
		assert.Equal(t, "unavailable", e.review(t.Context(), minor, cfg, "example", nil).Reason)
		assert.Equal(t, "block", e.review(t.Context(), p, cfg, "example", nil).Result)
		assert.EqualValues(t, 2, calls.Load())
		<-time.After(2 * time.Second)
		synctest.Wait()
		assert.Equal(t, "pass", e.review(t.Context(), p, cfg, "example", nil).Result)
	})
}

func TestProviderFailoverStaysOnExplicitEquivalentNodes(t *testing.T) {
	cfg, p := fixture("omni", "https://primary.invalid")
	backup := cfg.Nodes[0]
	backup.ID, backup.BaseURL = "backup", "https://backup.invalid"
	cfg.Nodes = append(cfg.Nodes, backup)
	p.Nodes = append(p.Nodes, "backup")
	var calls []string
	e := testEngine(func(r *http.Request) (int, string) {
		calls = append(calls, r.URL.Host)
		if len(calls) == 1 {
			return 503, ""
		}
		return 200, omniNegative
	})
	assert.Equal(t, "pass", e.review(t.Context(), p, cfg, "example", nil).Result)
	assert.ElementsMatch(t, []string{"primary.invalid", "backup.invalid"}, calls)
	calls = nil
	p.Nodes = []string{"omni"}
	assert.Equal(t, "fault", e.review(t.Context(), p, cfg, "example", nil).Result)
	assert.Equal(t, []string{"primary.invalid"}, calls)
}

func TestCredentialPoolSharesOneRequestBudget(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Nodes[0].Keys = []string{"first", "second"}
	cfg.Nodes[0].RPM = 2
	var auth []string
	e := testEngine(func(r *http.Request) (int, string) {
		auth = append(auth, r.Header.Get("Authorization"))
		return 200, omniNegative
	})
	for range 2 {
		require.Equal(t, "pass", e.review(t.Context(), p, cfg, "example", nil).Result)
	}
	out := e.review(t.Context(), p, cfg, "example", nil)
	assert.Equal(t, "fault", out.Result)
	assert.Equal(t, "group_budget", out.Reason)
	assert.Equal(t, []string{"Bearer first", "Bearer second"}, auth)
}

func TestCompletedShardCannotTurnUnsubmittedRemainderIntoTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.WaitMS = 100
		cfg.Nodes[0].Context = 320
		var calls, checks atomic.Int32
		e := testEngine(func(r *http.Request) (int, string) {
			calls.Add(1)
			return http.StatusOK, omniNegative
		})
		out := e.review(t.Context(), p, cfg, strings.Repeat("word ", 100), func(ctx context.Context) bool {
			if checks.Add(1) == 1 {
				return true
			}
			<-ctx.Done()
			return false
		})
		assert.EqualValues(t, 1, calls.Load())
		assert.Equal(t, "fault", out.Result)
		assert.Empty(t, out.Penalties)
	})
}
