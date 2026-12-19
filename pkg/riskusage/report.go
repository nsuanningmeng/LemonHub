package riskusage

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/riskengine"
)

// Counts represents this site's submissions. A failed HTTP send can still
// consume upstream quota, but its estimated size is never treated as usage.
type Counts struct {
	Tokens          int64 `json:"tokens"`
	ReportedTokens  int64 `json:"reported_tokens"`
	EstimatedTokens int64 `json:"estimated_tokens"`
	Calls           int64 `json:"calls"`
	ReportedCalls   int64 `json:"reported_calls"`
	FailedCalls     int64 `json:"failed_calls"`
	FailedTokens    int64 `json:"failed_tokens"`
	UncountedCalls  int64 `json:"uncounted_calls"`
}

func addCount(a, b int64) int64 {
	return a + min(math.MaxInt64-a, b)
}

func (c *Counts) add(r model.RiskOmniDaily) {
	c.ReportedTokens = addCount(c.ReportedTokens, r.ReportedTokens)
	c.EstimatedTokens = addCount(c.EstimatedTokens, r.EstimatedTokens)
	c.Tokens = addCount(c.ReportedTokens, c.EstimatedTokens)
	c.Calls = addCount(c.Calls, r.Calls)
	c.ReportedCalls = addCount(c.ReportedCalls, r.ReportedCalls)
	c.FailedCalls = addCount(c.FailedCalls, r.FailedCalls)
	c.FailedTokens = addCount(c.FailedTokens, r.FailedTokens)
	c.UncountedCalls = addCount(c.UncountedCalls, r.UncountedCalls)
}

type KeyUsage struct {
	Counts
	KeyID    string   `json:"key_id"`
	KeyLabel string   `json:"key_label"`
	Nodes    []string `json:"nodes"`
	Active   bool     `json:"active"`
}

type Report struct {
	Date  string     `json:"date"`
	Keys  []KeyUsage `json:"keys"`
	Total Counts     `json:"total"`
}

func Daily(ctx context.Context, site int, date time.Time) (Report, error) {
	day := date.UTC().Truncate(24 * time.Hour)
	cfg, err := model.GetRiskConfig(ctx, site)
	if err != nil {
		return Report{}, err
	}
	rows, err := model.ListRiskOmniDaily(ctx, site, day.Unix())
	if err != nil {
		return Report{}, err
	}
	r := localReport(site, cfg, rows)
	r.Date = day.Format(time.DateOnly)
	return r, nil
}

func localReport(site int, cfg riskcfg.Config, rows []model.RiskOmniDaily) Report {
	r := Report{Keys: []KeyUsage{}}
	indices := map[string]int{}
	// Index by full site-specific digest, never the key suffix or slot
	// position. This also preserves rotated-out keys in historical totals.
	ensure := func(hash string) *KeyUsage {
		if i, exists := indices[hash]; exists {
			return &r.Keys[i]
		}
		indices[hash] = len(r.Keys)
		r.Keys = append(r.Keys, KeyUsage{KeyID: hash[:16], KeyLabel: "****", Nodes: []string{}})
		return &r.Keys[len(r.Keys)-1]
	}
	masked := model.ScrubRiskKeys(cfg)
	for i, n := range cfg.Nodes {
		if n.Provider != "omni" {
			continue
		}
		for j, key := range n.Keys {
			if key == "" {
				continue
			}
			item := ensure(riskengine.OmniKeyHash(site, key))
			item.Active = item.Active || n.Enabled
			label := masked.Nodes[i].Keys[j]
			if len(label) == 8 && strings.Trim(label[4:], "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") == "" {
				item.KeyLabel = label
			}
			item.Nodes = append(item.Nodes, fmt.Sprintf("%s #%d", n.Name, j+1))
		}
	}
	for _, row := range rows {
		if len(row.KeyHash) != 64 || row.SiteID != site {
			continue
		}
		ensure(row.KeyHash).Counts.add(row)
		r.Total.add(row)
	}
	return r
}
