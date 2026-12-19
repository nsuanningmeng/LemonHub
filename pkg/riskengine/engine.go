package riskengine

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

type lateKey struct{}

// WithLateHit receives only results already in flight at cancellation. A late
// signal is evidence for manual review, never a change to an earlier decision.
func WithLateHit(ctx context.Context, fn func(riskcfg.Result)) context.Context {
	return context.WithValue(ctx, lateKey{}, fn)
}

func fault(reason string) riskcfg.Result {
	return riskcfg.Result{Result: "fault", Reason: reason}
}

func (e *engine) review(ctx context.Context, p riskcfg.Policy, cfg riskcfg.Config, input string, recheck func(context.Context) bool) (out riskcfg.Result) {
	start := time.Now()
	providerMS, _ := ctx.Value(timingKey{}).(*atomic.Int64)
	if providerMS != nil {
		providerMS.Store(0)
	}
	defer func() {
		if recover() != nil {
			out = fault("review_panic")
		}
		out.DurationMS = time.Since(start).Milliseconds()
	}()
	// An enclosing relay deadline can shorten the review, never extend it.
	budget := cfg.WaitMS
	if cfg.Mode == "observe" {
		budget = cfg.BackgroundMS
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(budget)*time.Millisecond)
	defer cancel()
	if s := session(ctx); s != nil && !s.claim(ctx, p, cfg) {
		ctx = context.WithValue(ctx, reuseContext{}, (*reuseSession)(nil))
	}
	if ctx.Err() == context.Canceled {
		return riskcfg.Result{Result: "cancelled", Reason: "cancelled"}
	}
	if !cfg.Enabled {
		return fault("disabled")
	}
	if int64(len(input)) > cfg.MaxBytes || input == "" {
		return fault("input_limit")
	}
	ready, changed := e.availability(ctx, p, cfg)
	if !ready {
		return fault("unavailable")
	}
	slot := e.scheduler.reserve(ctx, len(input), cfg.Workers, cfg.Queue, cfg.QueueBytes, cfg.Mode == "observe")
	if slot == nil {
		return fault("queue_full")
	}
	defer func() {
		if slot != nil {
			e.scheduler.release(slot)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			if ctx.Err() == context.Canceled {
				return riskcfg.Result{Result: "cancelled", Reason: "cancelled"}
			}
			return fault("queue_timeout")
		case <-changed:
			ready, changed = e.availability(ctx, p, cfg)
			if !ready {
				return fault("circuit_open")
			}
		case <-slot.ready:
			if ctx.Err() == context.Canceled {
				return riskcfg.Result{Result: "cancelled", Reason: "cancelled"}
			}
			if ctx.Err() != nil {
				return fault("queue_timeout")
			}
			if !utf8.ValidString(input) {
				return fault("invalid_input")
			}
			plans := e.plans(ctx, p, cfg)
			if len(plans) == 0 {
				return fault("unavailable")
			}
			t := &task{slot: slot, recheck: recheck, recovery: recoveryPolicy(cfg)}
			t.recovery.meter = meterFrom(ctx)
			reservation := slot
			slot = nil
			out = e.execute(ctx, p, t, plans, input, reservation)
			if providerMS != nil {
				providerMS.Store(t.timing.elapsed())
			}
			if s := session(ctx); s != nil && out.Result == "pass" && len(out.Missing) == 0 {
				s.mu.Lock()
				s.passed = true
				s.mu.Unlock()
			}
			return out
		}
	}
}

type completion struct {
	providerResult
	at          time.Time
	failedEarly bool
}

func (e *engine) execute(ctx context.Context, p riskcfg.Policy, t *task, plans []plan, input string, reservation *slot) (out riskcfg.Result) {
	work, cancel := context.WithCancel(ctx)
	t.stop = cancel
	pending := len(plans)
	// A provider may announce a definitive failure before sibling HTTP
	// calls have finished unwinding. Only final completions free the input.
	done := make(chan completion, 2*pending)
	t.done = done
	reports := make(map[string]providerResult, pending)
	deadline, _ := ctx.Deadline()
	for _, plan := range plans {
		go func() {
			r := e.evaluate(work, t, plan, input)
			done <- completion{providerResult: r, at: time.Now()}
		}()
	}
	defer func() {
		cancel()
		if t.denied.Load() {
			// A failed authorization check fences all arms, even if a
			// different provider completed while cancellation propagated.
			out = fault("authorization_changed")
		}
		if pending == 0 {
			e.scheduler.release(reservation)
			return
		}
		callback, _ := ctx.Value(lateKey{}).(func(riskcfg.Result))
		// A late hit can enqueue evidence after the last HTTP call returns.
		// Keep the reservation until that callback hands off its write so
		// shutdown cannot finish draining the database workers too early.
		go func() {
			defer func() { recover() }()
			defer e.scheduler.release(reservation)
			for pending > 0 {
				c := <-done
				if !c.failedEarly {
					pending--
					reports[c.provider] = c.providerResult
				}
			}
			if callback != nil && !t.denied.Load() && out.Reason != "authorization_changed" && (out.Result == "timeout" || out.Result == "fault") {
				late := decision(p, reports)
				if len(late.Hits) > len(out.Hits) {
					late.Result, late.Reason, late.Penalties = "review", "late_hit", nil
					callback(late)
				}
			}
		}()
	}()
	for pending > 0 {
		var c completion
		select {
		case c = <-done:
		case <-ctx.Done():
			// A result completed before the deadline wins over a simultaneous
			// timer wake-up. Later completions may only go to manual review.
			select {
			case c = <-done:
			default:
				return onDeadline(ctx, t, p, reports)
			}
		}
		if ctx.Err() == context.Canceled {
			if !c.failedEarly {
				pending--
			}
			return riskcfg.Result{Result: "cancelled", Reason: "cancelled"}
		}
		if !c.at.Before(deadline) {
			done <- c
			return onDeadline(ctx, t, p, reports)
		}
		if !c.failedEarly {
			pending--
		}
		reports[c.provider] = c.providerResult
		out = decision(p, reports)
		if out.Result == "block" && pending > 0 {
			// Include evidence already available from the other provider without
			// waiting for unrelated work once a block is certain.
			select {
			case peer := <-done:
				if !peer.failedEarly {
					pending--
				}
				if peer.at.Before(deadline) {
					reports[peer.provider] = peer.providerResult
					out = decision(p, reports)
				}
			default:
			}
		}
		if out.Result == "block" || len(reports) == len(plans) || t.denied.Load() {
			return out
		}
		if c.reason != "" {
			// When every remaining direction required both providers, an
			// unsuccessful arm ends the wait immediately.
			viable := false
			for _, peer := range plans {
				if peer.provider == c.provider {
					continue
				}
				for _, d := range peer.directions {
					if p.Provider(d) != "dual" || !c.missing[d.ID] {
						viable = true
						break
					}
				}
			}
			if !viable {
				return out
			}
		}
	}
	return out
}

func onDeadline(ctx context.Context, t *task, p riskcfg.Policy, reports map[string]providerResult) riskcfg.Result {
	if ctx.Err() == context.Canceled {
		return riskcfg.Result{Result: "cancelled", Reason: "cancelled"}
	}
	out := decision(p, reports)
	_, omniDone := reports[omni]
	_, jevDone := reports[jev]
	if (!omniDone && t.waiting(omni)) || (!jevDone && t.waiting(jev)) {
		out.Result, out.Reason = "timeout", "review_deadline"
	} else {
		out.Result, out.Reason = "fault", "not_submitted"
	}
	return out
}

type timingKey struct{}

// WithTiming reports the wall-clock interval from first provider dispatch to
// last completion or decision, including failover and time between shards.
// Concurrent providers overlap and are not double-counted.
func WithTiming(ctx context.Context, providerMS *atomic.Int64) context.Context {
	return context.WithValue(ctx, timingKey{}, providerMS)
}

type timing struct {
	mu         sync.Mutex
	start, end time.Time
	active     int
}

func (t *timing) begin() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.start.IsZero() {
		t.start = time.Now()
	}
	t.active++
}

func (t *timing) finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.active--
	t.end = time.Now()
}

func (t *timing) elapsed() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.start.IsZero() {
		return 0
	}
	if t.active > 0 {
		return time.Since(t.start).Milliseconds()
	}
	return t.end.Sub(t.start).Milliseconds()
}
