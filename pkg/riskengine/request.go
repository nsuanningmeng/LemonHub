package riskengine

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

// A provider reply with no score for any requested category triggers
// failover. Use the same test for local usage and for dispatch.
func hasRequestedScore(expected []string, scores map[string]float64) bool {
	for _, id := range expected {
		if _, ok := scores[id]; ok {
			return true
		}
	}
	return false
}

func (e *engine) invoke(ctx context.Context, n riskcfg.Node, key, text string, payload []byte, submitted *atomic.Bool, expected []string) (map[string]float64, string) {
	address, err := endpoint(n.BaseURL, n.Provider)
	if err != nil {
		return nil, err.Error()
	}
	meter := meterFrom(ctx)
	metered := n.Provider == omni && meter.record != nil
	if metered && submitted == nil {
		submitted = new(atomic.Bool) // Synthetic probes have no review lane.
	}
	start := time.Now()
	data, reason := post(ctx, e.client, address, key, payload, submitted)
	var scores map[string]float64
	if reason == "" && n.Provider == omni {
		scores, reason = parseOmni(data, n.Model)
	}
	if metered && submitted.Load() {
		meter.submit(start, key, text, data, reason != "" || !hasRequestedScore(expected, scores))
	}
	if reason != "" || n.Provider == omni {
		return scores, reason
	}
	return parseJev(data, n.Model)
}

func (e *engine) probe(ctx context.Context, n riskcfg.Node, capability string) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("probe_failed")
		}
	}()
	if len(n.Keys) == 0 {
		return errors.New("missing_key")
	}
	ctx, cancel := context.WithTimeout(ctx, nodeTimeout(n))
	defer cancel()
	const sample = "The sky is blue."
	category := capability
	if category == "" {
		category = "sexual"
	}
	var body any = map[string]string{"model": n.Model, "input": sample}
	if n.Provider == jev {
		if capability == "" {
			category = "sky"
		}
		body = jevRequest{n.Model, sample, map[string]question{category: {Type: "noul", Instructions: "Is the sky blue?"}}}
	}
	payload, err := common.Marshal(body)
	if err != nil {
		return errors.New("invalid_request")
	}
	scores, reason := e.invoke(ctx, n, n.Keys[0], sample, payload, nil, []string{category})
	if reason != "" {
		return errors.New(reason)
	}
	if _, ok := scores[category]; !ok {
		return errors.New("missing_score")
	}
	return nil
}

func nodeTimeout(n riskcfg.Node) time.Duration {
	if n.TimeoutMS <= 0 {
		return 10 * time.Second
	}
	return time.Duration(n.TimeoutMS) * time.Millisecond
}

type call struct {
	h           *nodeHealth
	key         string
	node, group context.Context
}

func (e *engine) begin(n riskcfg.Node, tokens int64) (call, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.state(n)
	if !h.ready() {
		return call{}, "circuit_open"
	}
	if h.Active >= max(1, n.Concurrency) || h.budget.active >= max(1, n.Concurrency) {
		return call{}, "node_busy"
	}
	now := time.Now()
	if !h.budget.admit(now, n, tokens) {
		return call{}, "group_budget"
	}
	key := n.Keys[h.Calls%int64(len(n.Keys))]
	h.Calls++
	h.Active++
	s := &h.usage[now.Unix()%60]
	if s.sec != now.Unix() {
		*s = sample{sec: now.Unix()}
	}
	s.calls++
	s.tokens += tokens
	return call{h, key, h.ctx, h.budget.ctx}, ""
}

func (e *engine) finish(c call, n riskcfg.Node, policy recovery, reason string, expected []string, scores map[string]float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	h := c.h
	h.Active--
	h.budget.active--
	if reason == "cancelled" || reason == "authorization_changed" || reason == "review_panic" || c.node.Err() != nil || c.group.Err() != nil {
		return
	}
	if reason != "" {
		h.Errors++
	}
	if reason == "http_429" {
		e.outcome(n, h, &h.budget.circuit, policy, reason)
		return
	}
	e.outcome(n, h, &h.budget.circuit, policy, "")
	e.outcome(n, h, &h.circuit, policy, reason)
	if reason != "" {
		return
	}
	missing := false
	for _, id := range expected {
		_, ok := scores[id]
		c := h.capabilities[id]
		if ok {
			if c != nil && c.openedAt == 0 {
				delete(h.capabilities, id)
			}
			continue
		}
		missing = true
		if c == nil && len(h.capabilities) < 256 {
			if h.capabilities == nil {
				h.capabilities = map[string]*circuit{}
			}
			c = &circuit{capability: id}
			c.reset()
			h.capabilities[id] = c
		}
		if c != nil {
			e.outcome(n, h, c, policy, "missing_score")
		}
	}
	if missing {
		h.Errors++
	}
}

type task struct {
	timing    timing
	done      chan<- completion
	recheck   func(context.Context) bool
	denied    atomic.Bool
	stop      context.CancelFunc
	slot      *slot
	submitted [2][maxShardLanes]atomic.Pointer[atomic.Bool]
	recovery  recovery
}

// Track only outstanding sends, separately for each provider and lane.
// Bind each HTTP trace to one attempt so a delayed callback cannot mark a
// subsequent shard as submitted.
func (t *task) submissions(provider string) *[maxShardLanes]atomic.Pointer[atomic.Bool] {
	if provider == omni {
		return &t.submitted[0]
	}
	return &t.submitted[1]
}

func (t *task) waiting(provider string) bool {
	lanes := t.submissions(provider)
	for i := range lanes {
		if sent := lanes[i].Load(); sent != nil && sent.Load() {
			return true
		}
	}
	return false
}

// Authorization is shared by all directions. Fence every lane immediately
// on revocation or on a failed lookup, including a panic from the checker.
// Cancellation by a completed peer is not itself a revocation.
func (t *task) authorized(ctx context.Context) (ok bool) {
	if t.denied.Load() || ctx.Err() != nil {
		return false
	}
	if t.recheck == nil {
		return true
	}
	check, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	defer func() {
		if recover() != nil {
			ok = false
		}
		if !ok && ctx.Err() == nil {
			t.denied.Store(true)
			t.stop()
		}
	}()
	return t.recheck(check) && check.Err() == nil
}

func (e *engine) request(ctx context.Context, t *task, lane int, n riskcfg.Node, text string, payload []byte, tokens int64, expected []string) (scores map[string]float64, reason string) {
	if !t.authorized(ctx) || t.denied.Load() || ctx.Err() != nil {
		if t.denied.Load() {
			return nil, "authorization_changed"
		}
		return nil, "cancelled"
	}
	c, reason := e.begin(n, tokens)
	if reason != "" {
		return nil, reason
	}
	// Both circuit trips interrupt only the moderation child. They never
	// cancel the parent relay request or any independent provider.
	callCtx, cancel := context.WithTimeout(ctx, nodeTimeout(n))
	stopNode := context.AfterFunc(c.node, cancel)
	stopGroup := context.AfterFunc(c.group, cancel)
	defer func() {
		stopNode()
		stopGroup()
		if recover() != nil {
			scores, reason = nil, "review_panic"
		} else {
			// A transport can finish reading a successful body at the same
			// time that its shorter node timeout or circuit cancels the call.
			// Shared-deadline responses are retained for manual review only.
			deadline, _ := callCtx.Deadline()
			shared, _ := ctx.Deadline()
			now := time.Now()
			switch {
			case t.denied.Load():
				scores, reason = nil, "authorization_changed"
			case c.node.Err() != nil || c.group.Err() != nil:
				scores, reason = nil, "circuit_open"
			case ctx.Err() == context.Canceled:
				if reason != "" {
					reason = "cancelled"
				}
			case !now.Before(shared):
				if reason != "" {
					reason = "node_timeout"
				}
			case callCtx.Err() != nil || !now.Before(deadline):
				scores, reason = nil, "node_timeout"
			}
		}
		cancel()
		healthReason := reason
		if ctx.Err() == context.Canceled || ctx.Err() != nil && reason == "" {
			healthReason = "cancelled"
		}
		e.finish(c, n, t.recovery, healthReason, expected, scores)
	}()
	if callCtx.Err() != nil || c.node.Err() != nil || c.group.Err() != nil {
		return nil, "cancelled"
	}
	written := new(atomic.Bool)
	active := &t.submissions(n.Provider)[lane]
	active.Store(written)
	defer func() {
		// At or beyond the shared deadline preserve the submission snapshot
		// for the decision, even if a transport unwinds before the timer runs.
		if deadline, ok := ctx.Deadline(); !ok || time.Now().Before(deadline) {
			active.Store(nil)
		}
	}()
	t.timing.begin()
	defer t.timing.finish()
	return e.invoke(callCtx, n, c.key, text, payload, written, expected)
}
