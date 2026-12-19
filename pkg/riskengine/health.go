package riskengine

import (
	"context"
	"crypto/sha256"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

type nodeStats struct {
	Missing     []string `json:"missing,omitempty"`
	ID          string   `json:"id"`
	Group       string   `json:"group"`
	Model       string   `json:"model"`
	Open        bool     `json:"open"`
	OpenedAt    int64    `json:"opened_at"`
	LastProbe   int64    `json:"last_probe"`
	RecoveredAt int64    `json:"recovered_at"`
	Active      int      `json:"active"`
	Calls       int64    `json:"calls"`
	Errors      int64    `json:"errors"`
	Probes      int64    `json:"probes"`
	RPS         float64  `json:"rps"`
	TPS         float64  `json:"tps"`
	Reason      string   `json:"reason"`
}

type circuit struct {
	paused                                *recovery
	capability                            string
	ctx                                   context.Context
	trip                                  context.CancelFunc
	samples, failures, successes, backoff int
	openedAt, lastProbe, recoveredAt      int64
	reason                                string
}

func (c *circuit) reset() {
	c.ctx, c.trip = context.WithCancel(context.Background())
	c.samples, c.failures, c.successes, c.backoff = 0, 0, 0, 0
	c.openedAt, c.reason = 0, ""
}

type budget struct {
	circuit
	start            time.Time
	calls, tokens    int64
	active, borrowed int
}

func (b *budget) covers(now time.Time, n riskcfg.Node, calls, tokens int64) bool {
	leftCalls, leftTokens := b.remaining(now, n)
	return calls <= leftCalls && tokens <= leftTokens
}

func (b *budget) remaining(now time.Time, n riskcfg.Node) (int64, int64) {
	usedCalls, usedTokens := b.calls, b.tokens
	if b.start.IsZero() || now.Sub(b.start) >= time.Minute {
		usedCalls, usedTokens = 0, 0
	}
	calls, tokens := int64(math.MaxInt64), int64(math.MaxInt64)
	if n.RPM > 0 {
		calls = max(0, int64(n.RPM)-usedCalls)
	}
	if n.TPM > 0 {
		tokens = max(0, int64(n.TPM)-usedTokens)
	}
	return calls, tokens
}

func (b *budget) admit(now time.Time, n riskcfg.Node, cost int64) bool {
	if !b.covers(now, n, 1, cost) {
		return false
	}
	if b.start.IsZero() || now.Sub(b.start) >= time.Minute {
		b.start, b.calls, b.tokens = now, 0, 0
	}
	b.calls++
	b.active++
	b.tokens += cost
	return true
}

type sample struct {
	sec, calls, tokens int64
}

type nodeHealth struct {
	capabilities map[string]*circuit
	circuit
	nodeStats
	usage   [60]sample
	budget  *budget
	touched time.Time
}

type engine struct {
	scheduler
	client   *http.Client
	mu       sync.Mutex
	nodes    map[[32]byte]*nodeHealth
	groups   map[string]*budget
	changed  chan struct{}
	probes   int
	stopping bool
}

func newEngine(client *http.Client) *engine {
	defaults := riskcfg.Default()
	return &engine{
		scheduler: scheduler{queueStats: queueStats{WorkerCapacity: defaults.Workers, QueueCapacity: defaults.Queue, QueueByteCapacity: defaults.QueueBytes}},
		client:    client,
		nodes:     make(map[[32]byte]*nodeHealth),
		groups:    make(map[string]*budget),
		changed:   make(chan struct{}),
	}
}

func (e *engine) stats() []nodeStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	stats := make([]nodeStats, 0, len(e.nodes))
	now := time.Now()
	for _, h := range e.nodes {
		if now.Sub(h.touched) > 10*time.Minute && h.Active == 0 {
			continue
		}
		info := h.nodeStats
		for id, c := range h.capabilities {
			if c.openedAt != 0 {
				info.Missing = append(info.Missing, id)
			}
		}
		slices.Sort(info.Missing)
		c := &h.circuit
		if h.budget.openedAt != 0 {
			c = &h.budget.circuit
		}
		info.OpenedAt = c.openedAt
		info.Open = c.openedAt != 0
		info.Reason = c.reason
		info.LastProbe = max(h.lastProbe, h.budget.lastProbe)
		info.RecoveredAt = max(h.recoveredAt, h.budget.recoveredAt)
		for _, s := range h.usage {
			if now.Unix()-s.sec < 60 {
				info.RPS += float64(s.calls) / 60
				info.TPS += float64(s.tokens) / 60
			}
		}
		stats = append(stats, info)
	}
	slices.SortFunc(stats, func(a, b nodeStats) int { return strings.Compare(a.ID, b.ID) })
	return stats
}

// A rotated credential or URL creates a fresh circuit, never inheriting an
// outstanding probe from the previous destination. Group quotas survive rotation.
func (e *engine) state(n riskcfg.Node) *nodeHealth {
	key := sha256.Sum256([]byte(strings.Join([]string{n.ID, n.BaseURL, n.Provider, n.Model, n.Group, strings.Join(n.Keys, "\x00")}, "\x00")))
	now := time.Now()
	if h := e.nodes[key]; h != nil {
		h.touched = now
		return h
	}
	if len(e.nodes) >= 512 {
		for k, h := range e.nodes {
			if now.Sub(h.touched) > 10*time.Minute && h.Active == 0 {
				delete(e.nodes, k)
			}
		}
		current := make(map[*budget]bool, len(e.nodes))
		for _, h := range e.nodes {
			current[h.budget] = true
		}
		for k, b := range e.groups {
			if !current[b] && now.Sub(b.start) > 10*time.Minute {
				delete(e.groups, k)
			}
		}
		if len(e.nodes) >= 512 {
			return nil
		}
	}
	group := n.Group
	if group == "" {
		group = "\x00" + n.ID
	}
	b := e.groups[group]
	if b == nil {
		b = &budget{}
		b.reset()
		e.groups[group] = b
	}
	h := &nodeHealth{nodeStats: nodeStats{ID: n.ID, Model: n.Model, Group: n.Group}, budget: b, touched: now}
	h.reset()
	e.nodes[key] = h
	return h
}

func (h *nodeHealth) ready() bool {
	return h != nil && h.openedAt == 0 && h.budget.openedAt == 0
}

// Inactive configurations stop probing without implicitly trusting a node
// that never demonstrated recovery. New demand resumes synthetic probes only.
func (e *engine) resume(n riskcfg.Node, h *nodeHealth, c *circuit, meter omniMeter) {
	if c.paused != nil {
		policy := *c.paused
		// A different site may resume a shared group using its own node.
		policy.meter = meter
		c.paused = nil
		c.backoff = 0
		e.schedule(n, h, c, policy)
	}
}

func selected(p riskcfg.Policy, n riskcfg.Node) bool {
	return n.Enabled && len(n.Keys) > 0 && n.BaseURL != "" && n.Model != "" && slices.Contains(p.Nodes, n.ID)
}

func (e *engine) availability(ctx context.Context, p riskcfg.Policy, cfg riskcfg.Config) (bool, <-chan struct{}) {
	plans, changed := e.routes(ctx, p, cfg, false)
	return len(plans) > 0, changed
}

func (h *nodeHealth) supports(provider string, d riskcfg.Direction) bool {
	if provider == jev {
		c := h.capabilities[d.ID]
		return c == nil || c.openedAt == 0
	}
	for _, id := range d.Categories {
		if c := h.capabilities[id]; c != nil && c.openedAt != 0 {
			return false
		}
	}
	return len(d.Categories) > 0
}

type recovery struct {
	meter                                   omniMeter
	failures, minSamples, successes, probes int
	cooldown                                time.Duration
}

func recoveryPolicy(cfg riskcfg.Config) recovery {
	return recovery{
		failures:   max(cfg.Failures, 1),
		minSamples: max(cfg.MinSamples, 1),
		successes:  max(cfg.Recovery, 1),
		probes:     max(cfg.ProbeConcurrency, 1),
		cooldown:   time.Duration(max(cfg.CooldownSec, 1)) * time.Second,
	}
}

func (e *engine) outcome(n riskcfg.Node, h *nodeHealth, c *circuit, policy recovery, reason string) {
	if c.openedAt != 0 {
		return
	}
	c.samples++
	if reason == "" {
		c.failures = 0
		return
	}
	c.failures++
	if c.failures < policy.failures || c.samples < policy.minSamples {
		return
	}
	c.openedAt, c.reason = time.Now().Unix(), reason
	c.trip()
	close(e.changed)
	e.changed = make(chan struct{})
	e.schedule(n, h, c, policy)
}

// Schedule only synthetic probes. The timer retains no request or customer
// content. Retire inactive configurations after a bounded idle period.
func (e *engine) schedule(n riskcfg.Node, h *nodeHealth, c *circuit, policy recovery) {
	delay := policy.cooldown << min(c.backoff, 5)
	delay += rand.N(delay/4 + 1)
	time.AfterFunc(delay, func() {
		e.mu.Lock()
		if c.openedAt == 0 || e.stopping {
			e.mu.Unlock()
			return
		}
		if time.Since(h.touched) > 10*time.Minute {
			policy.meter = omniMeter{}
			c.paused = &policy
			e.mu.Unlock()
			return
		}
		if e.probes >= policy.probes {
			e.schedule(n, h, c, policy)
			e.mu.Unlock()
			return
		}
		e.probes++
		h.Probes++
		c.lastProbe = time.Now().Unix()
		e.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if policy.meter.record != nil {
			ctx = WithOmniMeter(ctx, policy.meter.site, policy.meter.record)
		}
		err := e.probe(ctx, n, c.capability)
		cancel()

		e.mu.Lock()
		defer e.mu.Unlock()
		e.probes--
		if err != nil {
			c.successes = 0
			c.backoff++
		} else {
			c.successes++
			c.backoff = 0
			if c.successes >= policy.successes {
				c.reset()
				c.recoveredAt = time.Now().Unix()
				return
			}
		}
		e.schedule(n, h, c, policy)
	})
}
