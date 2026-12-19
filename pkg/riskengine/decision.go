package riskengine

import (
	"slices"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

type vote struct {
	hit, block, penalty bool
}

func (v *vote) include(score float64, t riskcfg.Threshold) {
	v.hit = v.hit || score >= t.Review
	v.block = v.block || score >= t.Block
	v.penalty = v.penalty || score >= t.Penalty
}

type paired struct{ omni, jev vote }

func decision(p riskcfg.Policy, reports map[string]providerResult) riskcfg.Result {
	out := riskcfg.Result{Result: "pass", Reason: "complete"}
	directions := make(map[string]riskcfg.Direction)
	for _, d := range p.Directions {
		if d.Enabled {
			directions[d.ID] = d
		}
	}
	votes := make(map[string]map[shard]*paired)
	clipped := false
	var failure string
	for _, provider := range []string{omni, jev} {
		report := reports[provider]
		if report.reason != "" && failure == "" {
			failure = report.reason
		}
		for _, s := range report.scores {
			d, ok := directions[s.Direction]
			if !ok {
				continue
			}
			out.Scores = append(out.Scores, s)
			if provider == omni && s.OmniOmittedBytes > 0 {
				clipped = true
			}
			if votes[d.ID] == nil {
				votes[d.ID] = map[shard]*paired{}
			}
			key := shard{s.Start, s.End}
			v := votes[d.ID][key]
			if v == nil {
				v = &paired{}
				votes[d.ID][key] = v
			}
			if provider == omni {
				v.omni.include(s.Value, d.Omni)
			} else {
				v.jev.include(s.Value, d.Jev)
			}
		}
	}
	for _, d := range p.Directions {
		if !d.Enabled {
			continue
		}
		provider := p.Provider(d)
		omniReport, hasOmni := reports[omni]
		jevReport, hasJev := reports[jev]
		incomplete := len(votes[d.ID]) == 0 ||
			provider != jev && (!hasOmni || omniReport.missing[d.ID]) ||
			provider != omni && (!hasJev || jevReport.missing[d.ID])
		if incomplete {
			out.Missing = append(out.Missing, d.ID)
		}
		hit, block, penalty := false, false, false
		for _, v := range votes[d.ID] {
			hit = hit || v.omni.hit || v.jev.hit
			switch provider {
			case "dual":
				// Require agreement on the very same excerpt; separate peaks on
				// unrelated fragments cannot corroborate one another.
				block = block || v.omni.block && v.jev.block
				penalty = penalty || v.omni.penalty && v.jev.penalty
			case omni:
				block = block || v.omni.block
				penalty = penalty || v.omni.penalty
			case jev:
				block = block || v.jev.block
				penalty = penalty || v.jev.penalty
			}
		}
		if !hit {
			continue
		}
		out.Hits = append(out.Hits, d.ID)
		if out.Direction == "" {
			out.Direction = d.ID
		}
		proxy := provider != jev && (d.Proxy || slices.Contains(d.Categories, "illicit") || slices.Contains(d.Categories, "illicit/violent"))
		if !incomplete && block && !proxy && d.Action == "block" {
			if out.Result != "block" {
				out.Direction = d.ID
			}
			out.Result, out.Reason = "block", "threshold"
			// The omitted middle may contain qualifying context. Independent
			// Jev directions still have their own full evidence.
			if penalty && d.Count && d.AutoPenalty && (!clipped || provider == jev) {
				out.Penalties = append(out.Penalties, d.ID)
			}
		} else if out.Result != "block" {
			out.Result, out.Reason = "review", "review_threshold"
			if proxy {
				out.Reason = "proxy"
			}
			if provider == "dual" && !block {
				out.Reason = "no_consensus"
			}
		}
	}
	if len(out.Missing) > 0 && out.Result != "block" {
		if failure == "" {
			failure = "incomplete_coverage"
		}
		out.Result, out.Reason = "fault", failure
	}
	if clipped && out.Result == "pass" {
		out.Reason = "omni_clipped"
	}
	return out
}
