package riskengine

import (
	"context"
	"slices"
	"time"
	"unicode/utf8"
)

const (
	turnMaxChars     = 262144
	turnShardChars   = 12000
	turnOverlapChars = 128
)

type turnBudget struct{ calls, tokens int64 }

// Snapshot distinct groups in dispatch order. Individual sends must still
// acquire admission, since other requests may consume this capacity.
func (e *engine) turnBudgets(p plan) []turnBudget {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	seen := make(map[*budget]bool, len(p.nodes))
	var groups []turnBudget
	for _, n := range p.nodes {
		h := e.state(n)
		if !h.ready() || seen[h.budget] {
			continue
		}
		seen[h.budget] = true
		rpm, tpm := h.budget.remaining(now, n)
		groups = append(groups, turnBudget{rpm, tpm})
	}
	return groups
}

func (p plan) turnFits(groups []turnBudget, parts []shard, choices []fragment) bool {
	left := slices.Clone(groups)
	first := 0
	for i, part := range parts {
		if choices != nil && choices[i].scores != nil {
			continue
		}
		cost := int64(part.end - part.start + p.overhead)
		found := false
		for range left {
			group := &left[first]
			if group.calls > 0 && cost <= group.tokens {
				group.calls--
				group.tokens -= cost
				found = true
				break
			}
			first = (first + 1) % len(left)
		}
		if !found {
			return false
		}
	}
	return true
}

// Use a single stable fallback size instead of moving boundaries whenever
// another request spends a group's TPM. Only subdivide uncached ranges, so
// a cached prefix or a clipped middle never needs to be sent again.
func (e *engine) turnLayout(ctx context.Context, p plan, input string, parts []shard, choices []fragment, count int) ([]shard, []fragment) {
	groups := e.turnBudgets(p)
	fits := p.turnFits(groups, parts, choices)
	width := min(8192, (p.limit+p.overhead)/2) - p.overhead
	if width >= 1024 && (!fits || choices != nil) {
		smaller := p
		smaller.limit = width
		var alt []shard
		for i, part := range parts {
			if part.end-part.start <= width || choices != nil && choices[i].scores != nil {
				alt = append(alt, part)
				continue
			}
			sub, _ := smaller.turnShards(input[part.start:part.end])
			if len(sub) == 0 {
				// Never drop a range if the alternative cannot be built.
				alt = nil
				break
			}
			for _, span := range sub {
				alt = append(alt, shard{part.start + span.start, part.start + span.end})
			}
		}
		if len(alt) > len(parts) && len(alt) <= 1024 && len(alt)*count <= 16384 {
			cached := session(ctx).match(ctx, p, input, "", alt)
			// A full cached fallback remains reusable after the minute resets.
			allCached := cached != nil && !slices.ContainsFunc(cached, func(f fragment) bool { return f.scores == nil })
			if allCached || !fits && p.turnFits(groups, alt, cached) {
				return alt, cached
			}
		}
	}
	if !fits {
		return nil, nil
	}
	return parts, choices
}

// Keep the ends as separate ranges. Joining them could fabricate a request
// across the missing middle and would break the evidence byte offsets.
func (p *plan) turnShards(input string) ([]shard, string) {
	p.omittedBytes = 0
	if len(input) <= p.limit && len(input) <= turnShardChars {
		return []shard{{0, len(input)}}, ""
	}
	if p.limit < 128 {
		return nil, "context_limit"
	}
	sections := []shard{{0, len(input)}}
	if len(input) > turnMaxChars {
		// Walk only the retained characters, even for a very large input.
		head, tail := 0, len(input)
		for i := 0; i < turnMaxChars/2 && head < tail; i++ {
			_, first := utf8.DecodeRuneInString(input[head:tail])
			head += first
			_, last := utf8.DecodeLastRuneInString(input[head:tail])
			tail -= last
		}
		if head < tail {
			p.omittedBytes = tail - head
			sections = []shard{{0, head}, {tail, len(input)}}
		}
	}
	var parts []shard
	for _, section := range sections {
		for start := section.start; start < section.end; {
			if len(parts) >= 1024 {
				return nil, "shard_limit"
			}
			end, chars := start, 0
			for end < section.end && chars < turnShardChars {
				_, width := utf8.DecodeRuneInString(input[end:section.end])
				if end+width-start > p.limit {
					break
				}
				end += width
				chars++
			}
			parts = append(parts, shard{start, end})
			if end == section.end {
				break
			}
			// Small byte budgets can hold fewer than 128 characters. Bound
			// the overlap to maintain forward progress in that case.
			start = end
			for range min(turnOverlapChars, chars/6) {
				_, width := utf8.DecodeLastRuneInString(input[:start])
				start -= width
			}
		}
	}
	return parts, ""
}
