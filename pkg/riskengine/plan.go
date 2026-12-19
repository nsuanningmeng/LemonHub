package riskengine

import (
	"context"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

type plan struct {
	expected     []string
	provider     string
	turnPolicy   bool
	currentTurn  bool
	omittedBytes int
	directions   []riskcfg.Direction
	nodes        []riskcfg.Node
	questions    map[string]question
	overhead     int
	limit        int
}

// Select only authorized providers with usable capabilities. Keep other
// categories on the same node available if a single category disappeared.
func (e *engine) routes(ctx context.Context, p riskcfg.Policy, cfg riskcfg.Config, immediate bool) ([]plan, <-chan struct{}) {
	meter := meterFrom(ctx)
	e.mu.Lock()
	defer e.mu.Unlock()
	states := make(map[string]*nodeHealth)
	// All credentials in an organization share one pool. Resolve inconsistent
	// limits conservatively, including standby nodes outside this policy.
	groups := make(map[string]riskcfg.Node)
	for _, n := range cfg.Nodes {
		if !n.Enabled || n.Group == "" {
			continue
		}
		limits := groups[n.Group]
		if limits.RPM == 0 || (n.RPM > 0 && n.RPM < limits.RPM) {
			limits.RPM = n.RPM
		}
		if limits.TPM == 0 || (n.TPM > 0 && n.TPM < limits.TPM) {
			limits.TPM = n.TPM
		}
		if limits.Concurrency == 0 || n.Concurrency < limits.Concurrency {
			limits.Concurrency = n.Concurrency
		}
		groups[n.Group] = limits
	}
	plans := []plan{{provider: omni}, {provider: jev}}
	for _, n := range cfg.Nodes {
		if !selected(p, n) {
			continue
		}
		if limits, ok := groups[n.Group]; ok {
			n.RPM, n.TPM, n.Concurrency = limits.RPM, limits.TPM, limits.Concurrency
		}
		h := e.state(n)
		if h != nil {
			e.resume(n, h, &h.circuit, meter)
			e.resume(n, h, &h.budget.circuit, meter)
			for _, c := range h.capabilities {
				e.resume(n, h, c, meter)
			}
		}
		if !h.ready() {
			continue
		}
		// Before asking for an account review lease, exclude exhausted
		// provider pools. The worker rechecks every quota before dispatch.
		if immediate && (h.budget.active >= max(1, n.Concurrency) || !h.budget.covers(time.Now(), n, 1, 1)) {
			continue
		}
		states[n.ID] = h
		for i := range plans {
			if plans[i].provider == n.Provider {
				plans[i].nodes = append(plans[i].nodes, n)
			}
		}
	}
	for _, d := range p.Directions {
		if !d.Enabled {
			continue
		}
		provider := p.Provider(d)
		var can [2]bool
		for i, plan := range plans {
			if provider != plan.provider && provider != "dual" {
				continue
			}
			for _, n := range plan.nodes {
				if states[n.ID].supports(plan.provider, d) {
					can[i] = true
					break
				}
			}
		}
		if provider == "dual" && (!can[0] || !can[1]) {
			continue
		}
		for i, ok := range can {
			if ok {
				plans[i].directions = append(plans[i].directions, d)
			}
		}
	}
	plans = slices.DeleteFunc(plans, func(p plan) bool { return len(p.directions) == 0 })
	for i, p := range plans {
		// Prefer an equivalent node covering every required direction. A
		// partially degraded pool can still produce an independent block.
		var complete []riskcfg.Node
		for _, n := range p.nodes {
			if !slices.ContainsFunc(p.directions, func(d riskcfg.Direction) bool {
				return !states[n.ID].supports(p.provider, d)
			}) {
				complete = append(complete, n)
			}
		}
		if len(complete) > 0 {
			plans[i].nodes = complete
		}
	}
	return plans, e.changed
}

func (e *engine) plans(ctx context.Context, p riskcfg.Policy, cfg riskcfg.Config) []plan {
	plans, _ := e.routes(ctx, p, cfg, false)
	for i := range plans {
		plans[i].turnPolicy = plans[i].provider == omni && p.UsesOmniCurrentTurn()
		plans[i].prepare()
	}
	dual := slices.ContainsFunc(p.Directions, func(d riskcfg.Direction) bool { return d.Enabled && p.Provider(d) == "dual" })
	if dual && len(plans) == 2 && plans[0].limit > 0 && plans[1].limit > 0 {
		// Dual evidence must cover the same text, never different excerpts.
		limit := min(plans[0].limit, plans[1].limit)
		plans[0].limit, plans[1].limit = limit, limit
	}
	return plans
}

func (p *plan) prepare() {
	for _, d := range p.directions {
		if p.provider == jev {
			p.expected = append(p.expected, d.ID)
		} else {
			p.expected = append(p.expected, d.Categories...)
		}
	}
	slices.Sort(p.expected)
	p.expected = slices.Compact(p.expected)
	total := 0
	for _, n := range p.nodes {
		total += max(n.Weight, 1)
	}
	pick := rand.IntN(total)
	for i, n := range p.nodes {
		pick -= max(n.Weight, 1)
		if pick < 0 {
			p.nodes[0], p.nodes[i] = p.nodes[i], p.nodes[0]
			break
		}
	}
	// Fallback is restricted to explicitly selected, equivalent versions.
	model := p.nodes[0].Model
	p.nodes = slices.DeleteFunc(p.nodes, func(n riskcfg.Node) bool { return n.Model != model })
	p.limit = p.nodes[0].Context
	maxBudget := 0
	for _, n := range p.nodes {
		p.limit = min(p.limit, n.Context)
		if n.TPM > 0 {
			maxBudget = max(maxBudget, n.TPM)
		} else {
			maxBudget = max(maxBudget, n.Context)
		}
	}
	if p.turnPolicy {
		// Avoid creating a shard larger than every group's configured
		// budget. Per-dispatch admission checks actual remaining capacity.
		p.limit = min(p.limit, maxBudget)
	}
	if p.provider == jev {
		p.questions = make(map[string]question, len(p.directions))
		for _, d := range p.directions {
			q := question{Type: "noul", Instructions: d.Instructions}
			if d.Positive != "" || d.Negative != "" {
				q.Criteria = map[string]string{"true": d.Positive, "false": d.Negative}
			}
			p.questions[d.ID] = q
		}
		// Do not implicitly opt in to TypeSafe's experimental long context.
		p.limit = min(p.limit, 32000)
	}
	payload, _ := p.payload("")
	p.overhead = len(payload) + 32
	p.limit -= p.overhead
}

func (p plan) payload(input string) ([]byte, error) {
	if p.provider == jev {
		return common.Marshal(jevRequest{p.nodes[0].Model, input, p.questions})
	}
	return common.Marshal(map[string]string{"model": p.nodes[0].Model, "input": input})
}

type shard struct{ start, end int }

// All paths enforce the conservative UTF-8 byte budget. Full-context
// policies also attach the request ending to earlier fragments.
func (p *plan) shards(input string) ([]shard, string) {
	limit := p.limit
	if limit < 1 || len(input) == 0 {
		return nil, "context_limit"
	}
	if p.turnPolicy {
		return p.turnShards(input)
	}
	if len(input) <= limit {
		return []shard{{0, len(input)}}, ""
	}
	if limit < 128 {
		return nil, "context_limit"
	}
	tail := len(input) - min(limit/6, 1024)
	for !utf8.RuneStart(input[tail]) {
		tail++
	}
	suffix := "\n[Request ending]\n" + input[tail:]
	width := limit - len(suffix)
	overlap := min(width/6, 512)
	var parts []shard
	for start := 0; start < len(input); {
		if len(parts) >= 1024 {
			return nil, "shard_limit"
		}
		end := min(start+width, len(input))
		if len(input)-start <= limit {
			end = len(input)
		}
		for end < len(input) && !utf8.RuneStart(input[end]) {
			end--
		}
		parts = append(parts, shard{start, end})
		if end == len(input) {
			break
		}
		start = end - overlap
		for !utf8.RuneStart(input[start]) {
			start--
		}
	}
	return parts, suffix
}

type providerResult struct {
	provider string
	scores   []riskcfg.Score
	missing  map[string]bool
	reason   string
}

func (r *providerResult) markMissing(id string) {
	if r.missing == nil {
		r.missing = make(map[string]bool)
	}
	r.missing[id] = true
}

func (r *providerResult) collect(p plan, n riskcfg.Node, part shard, scores map[string]float64) {
	for _, d := range p.directions {
		categories := d.Categories
		if p.provider == jev {
			categories = []string{d.ID}
		}
		if len(categories) == 0 {
			r.markMissing(d.ID)
		}
		for _, name := range categories {
			value, ok := scores[name]
			if !ok {
				r.markMissing(d.ID)
				continue
			}
			r.scores = append(r.scores, riskcfg.Score{
				Direction: d.ID, Provider: p.provider, Node: n.ID, Model: n.Model,
				Category: name, Value: value, Start: part.start, End: part.end,
				OmniCurrentTurn: p.currentTurn, OmniOmittedBytes: p.omittedBytes,
			})
		}
	}
}

func (e *engine) evaluate(ctx context.Context, t *task, p plan, input string) (r providerResult) {
	r = providerResult{provider: p.provider, missing: map[string]bool{}}
	defer func() {
		if recover() != nil {
			r.reason = "review_panic"
		}
		if r.reason != "" {
			for _, d := range p.directions {
				r.markMissing(d.ID)
			}
		} else if len(r.missing) > 0 {
			r.reason = "missing_score"
		}
	}()
	// Each provider gets its own plan and input. Leave the full gateway
	// snapshot intact for Jev, authorization, adapter rechecks and evidence.
	if p.turnPolicy {
		turn, ok := omniTurn(input)
		if ok && turn != "" {
			input = turn
			p.currentTurn = true
		}
	}
	parts, suffix := p.shards(input)
	if len(parts) == 0 {
		r.reason = suffix
		return
	}
	// Jev emits one score per direction regardless of the number of
	// categories that the same direction uses on Omni.
	count := len(p.directions)
	if p.provider == omni {
		count = 0
		for _, d := range p.directions {
			count += max(len(d.Categories), 1)
		}
	}
	if len(parts)*count > 16384 {
		r.reason = "score_budget"
		return
	}
	reuse := session(ctx)
	choices := reuse.match(ctx, p, input, suffix, parts)
	if p.turnPolicy && len(p.nodes) > 1 {
		parts, choices = e.turnLayout(ctx, p, input, parts, choices, count)
		if len(parts) == 0 {
			r.reason = "group_budget"
			return
		}
	}
	calls, tokens := 0, 0
	for i, part := range parts {
		if choices != nil && choices[i].scores != nil {
			continue
		}
		calls++
		tokens += part.end - part.start + p.overhead
		if part.end < len(input) {
			tokens += len(suffix)
		}
	}
	if !e.fitsBudget(p, calls, tokens) {
		r.reason = "group_budget"
		return
	}

	if reuse != nil && calls < len(parts) {
		reuse.mu.Lock()
		reuse.hits += len(parts) - calls
		reuse.mu.Unlock()
	}

	// Each index owns a disjoint score window. Compact those windows in
	// source order only after the workers stop, including on partial failure.
	// Never retain full provider replies, which can include unrelated fields.
	r.scores = make([]riskcfg.Score, 0, len(parts)*count)
	results := make([]providerResult, len(parts))
	for i := range results {
		results[i].scores = r.scores[i*count : i*count : (i+1)*count]
	}
	r.reason = e.dispatchShards(ctx, t, p, input, suffix, parts, choices, calls, results)
	for i, result := range results {
		for id := range result.missing {
			r.markMissing(id)
		}
		start := len(r.scores)
		r.scores = append(r.scores, result.scores...)
		if choices != nil && choices[i].scores == nil && r.reason == "" && len(r.missing) == 0 {
			// The source window can overlap the compacted destination.
			reuse.stage(choices[i].key, r.scores[start:])
		}
	}
	return
}

// Avoid dispatching a known-incomplete subset when every eligible key
// shares a single remaining quota. Independent fallback groups can still
// split the work. Per-send admission remains authoritative under contention.
func (e *engine) fitsBudget(p plan, calls, tokens int) bool {
	n := p.nodes[0]
	if calls == 0 || n.RPM == 0 && n.TPM == 0 {
		return true
	}
	for _, other := range p.nodes[1:] {
		if n.Group == "" || n.Group != other.Group {
			return true
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	h := e.state(n)
	return h != nil && h.budget.covers(time.Now(), n, int64(calls), int64(tokens))
}

const maxShardLanes = 8

// Reserve only spare capacity. The normal request path still checks the
// current node, group concurrency, RPM and TPM before each individual send.
func (e *engine) borrowLanes(t *task, p plan, calls int) (int, func()) {
	// Charge for the assembled text, JSON escaping and request buffers.
	// Limit extra in-flight payloads per provider to 8 MiB.
	size := int64(p.limit+p.overhead) * 8
	want := min(calls-1, maxShardLanes-1, int((8<<20)/size))
	if p.turnPolicy {
		want = min(want, 4-1) // The request already owns one worker.
	}
	for _, node := range p.nodes {
		want = min(want, node.Concurrency/2-1)
	}
	if want <= 0 || t.slot.background {
		return 0, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	node := p.nodes[0]
	h := e.state(node)
	if !h.ready() {
		return 0, nil
	}
	b := h.budget
	want = min(want, node.Concurrency/2-1-b.borrowed, node.Concurrency-b.active-2)
	lanes := e.scheduler.borrow(t.slot, want, size)
	b.borrowed += lanes
	return lanes, func() {
		e.mu.Lock()
		b.borrowed--
		e.mu.Unlock()
		e.scheduler.giveBack(t.slot, size)
	}
}

func (e *engine) dispatchShards(ctx context.Context, t *task, p plan, input, suffix string, parts []shard, choices []fragment, calls int, results []providerResult) string {
	extra, giveBack := e.borrowLanes(t, p, calls)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var once sync.Once
	var failure string
	stop := func(reason string) {
		once.Do(func() {
			failure = reason
			if extra > 0 && (ctx.Err() == nil || t.denied.Load()) {
				// A failed required shard leaves every direction on this
				// provider incomplete. Notify the decision maker now, even
				// when another transport fails to honor cancellation.
				r := providerResult{provider: p.provider, reason: reason}
				for _, d := range p.directions {
					r.markMissing(d.ID)
				}
				t.done <- completion{providerResult: r, at: time.Now(), failedEarly: true}
			}
			cancel()
		})
	}
	var next, preferred atomic.Int32
	// A short tail can fit a group that lacked budget for a full shard.
	// Keep remote failures excluded while allowing a single pass over the
	// other nodes, starting from the current preference.
	excluded := make([]atomic.Bool, len(p.nodes))
	worker := func(lane int) {
		defer func() {
			if recover() != nil {
				stop("review_panic")
			}
		}()
		for ctx.Err() == nil {
			i := int(next.Add(1)) - 1
			if i >= len(parts) {
				return
			}
			if choices != nil && choices[i].scores != nil {
				results[i].scores = choices[i].scores
				continue
			}
			part := parts[i]
			text := input[part.start:part.end]
			if part.end < len(input) {
				text += suffix
			}
			body, err := p.payload(text)
			if err != nil || len(body) > maxRequestBytes {
				stop("payload_limit")
				return
			}
			reason := "unavailable"
			first := int(preferred.Load())
			for offset := 0; offset < len(p.nodes) && ctx.Err() == nil; offset++ {
				idx := (first + offset) % len(p.nodes)
				if excluded[idx].Load() {
					continue
				}
				n := p.nodes[idx]
				var scores map[string]float64
				scores, reason = e.request(ctx, t, lane, n, text, body, int64(len(text)+p.overhead), p.expected)
				if reason == "" && !hasRequestedScore(p.expected, scores) {
					reason = "missing_score"
				}
				if reason == "" {
					results[i].collect(p, n, part, scores)
					break
				}
				if reason == "authorization_changed" || reason == "review_panic" {
					break
				}
				if reason != "group_budget" && reason != "node_busy" {
					excluded[idx].Store(true)
				}
				preferred.CompareAndSwap(int32(idx), int32((idx+1)%len(p.nodes)))
			}
			if reason != "" {
				stop(reason)
				return
			}
			if lane != 0 && e.scheduler.stats().Queued != 0 {
				return // yield this borrowed worker to a waiting account
			}
		}
	}

	var workers sync.WaitGroup
	for lane := 1; lane <= extra; lane++ {
		workers.Go(func() {
			defer giveBack()
			worker(lane)
		})
	}
	worker(0)
	workers.Wait()
	if failure == "" && ctx.Err() != nil {
		return "cancelled"
	}
	return failure
}
