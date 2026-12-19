package riskgate

import (
	"sort"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

type latency struct {
	values [2048]int64
	count  int
}

func (l *latency) add(ms int64) {
	l.values[l.count%len(l.values)] = ms
	l.count++
}
func (l *latency) report(out map[string]int64, prefix string) {
	samples := append([]int64(nil), l.values[:min(l.count, len(l.values))]...)
	if len(samples) == 0 {
		return
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	for name, p := range map[string]int{"p50": 50, "p95": 95, "p99": 99} {
		out[prefix+"_"+name] = samples[(len(samples)*p-1)/100]
	}
}

type minute struct{ second, count int64 }
type measurements struct {
	bucket                                  int64
	sampled                                 map[limitSample]bool
	mu                                      sync.Mutex
	counts                                  map[string]int64
	faults                                  [60]minute
	wait, background                        latency
	provider, gateway, firstToken, business latency
}

var sites sync.Map

func metrics(site int) *measurements {
	existing, ok := sites.Load(site)
	if !ok {
		existing, _ = sites.LoadOrStore(site, &measurements{counts: make(map[string]int64)})
	}
	return existing.(*measurements)
}
func (m *measurements) inc(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[name]++
	if name == "fault" {
		now := time.Now().Unix()
		f := &m.faults[now%60]
		if f.second != now {
			*f = minute{second: now}
		}
		f.count++
	}
}
func (m *measurements) timing(ms int64, bg bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bg {
		m.background.add(ms)
	} else {
		m.wait.add(ms)
	}
}

// Measure input selection before overlap, retries or shard reuse. A provider
// can be cancelled by an independent block, so absent scores are not savings.
func (m *measurements) omniSelection(sourceBytes int, result riskcfg.Result) {
	if len(result.Missing) != 0 || (result.Result != "pass" && result.Result != "review" && result.Result != "block") {
		return
	}
	var selected, omitted int
	counter := "omni_full_fallback"
	for _, s := range result.Scores {
		if s.Provider != "omni" {
			continue
		}
		selected = max(selected, s.End)
		omitted = max(omitted, s.OmniOmittedBytes)
		if s.OmniCurrentTurn {
			counter = "omni_current_turn"
		}
	}
	if selected == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[counter]++
	if omitted > 0 {
		m.counts["omni_clipped"]++
	}
	m.counts["omni_source_bytes"] += int64(sourceBytes)
	m.counts["omni_selected_bytes"] += int64(selected - omitted)
}

func Stats(site int) map[string]int64 {
	m := metrics(site)
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]int64)
	for k, v := range m.counts {
		out[k] = v
	}
	now := time.Now().Unix()
	for _, f := range m.faults {
		if now-f.second < 60 {
			out["fault_last_minute"] += f.count
		}
	}
	m.wait.report(out, "wait")
	m.background.report(out, "background")
	m.provider.report(out, "provider")
	m.gateway.report(out, "gateway")
	m.business.report(out, "business")
	m.firstToken.report(out, "first_token")
	out["cache_entries"] = int64(decisions.size(site))
	return out
}
