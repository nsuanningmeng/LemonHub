package service

import (
	"encoding/hex"
	"math"
	"slices"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// BehaviorSample contains HMACs and a single enumerated outcome. Raw prompt,
// response and user identifiers never enter the history or the dashboard.
type BehaviorSample struct {
	Fingerprint    string
	KeyFingerprint string
	Failure        string
	Wire           string
	Actor          string
	Duplicate      string
	Tokens         int
	At             int64
	Skipped        bool
	Stream         bool
}

type BehaviorBand struct {
	MinTokens int `json:"min_tokens"`
	Samples   int `json:"samples"`
	Failures  int `json:"failures"`
}

type BehaviorSummary struct {
	PendingMatch    bool           `json:"-"`
	State           string         `json:"state"`
	Samples         int            `json:"samples"`
	Failures        int            `json:"failures"`
	Skipped         int            `json:"skipped"`
	Duplicates      int            `json:"duplicates"`
	LastObservedAt  int64          `json:"last_observed_at"`
	SuspectTokens   int            `json:"suspect_tokens"`
	BaselineSamples int            `json:"baseline_samples"`
	LongSamples     int            `json:"long_samples"`
	BaselineRate    float64        `json:"baseline_rate"`
	LongRate        float64        `json:"long_rate"`
	Reasons         map[string]int `json:"reasons"`
	Bands           []BehaviorBand `json:"bands"`
}

var behaviorSizes = [...]int{0, 8192, 16384, 32768, 65536, 131072}
var behaviorFailures = [...]string{"json", "required", "forbidden", "language", "tool", "prefix_loss"}

// Only eight active rule sets, seven UTC days and 384 recent replay IDs are
// retained. These fixed bounds fit a MySQL TEXT even with every bucket active.
// Counting overflow as skipped avoids evicting an established baseline when
// a client produces a new prompt on every request.
type behaviorHistory struct {
	behaviorMetrics
	Recent []behaviorReplay `json:"r,omitempty"`
}

// A list of profiles may contain hundreds of replay IDs per row. The admin
// dashboard and retest eligibility checks need only the aggregate fields.
type behaviorMetrics struct {
	Threshold  int                       `json:"t"`
	Groups     map[string]*behaviorGroup `json:"g"`
	Other      []behaviorOther           `json:"o,omitempty"`
	AlertGroup string                    `json:"a,omitempty"`
	AlertBand  int                       `json:"b,omitempty"`
}

type behaviorOther struct {
	At         int64 `json:"t"`
	Skipped    int   `json:"s,omitempty"`
	Duplicates int   `json:"d,omitempty"`
}

type behaviorReplay struct {
	Day int64  `json:"d"`
	ID  string `json:"i"`
}

type behaviorGroup struct {
	Days []behaviorDay `json:"d"`
}

type behaviorDay struct {
	Day     int64                              `json:"d"`
	Bands   [len(behaviorSizes)]behaviorCounts `json:"b"`
	Reasons [len(behaviorFailures)]int         `json:"r"`
}

type behaviorCounts struct {
	Samples       int   `json:"s,omitempty"`
	Failures      int   `json:"f,omitempty"`
	LastFailureAt int64 `json:"t,omitempty"`
	// A single HMAC, or "*" once at least two different actors failed.
	Actor string `json:"a,omitempty"`
}

func (b *behaviorCounts) addActor(actor string) {
	if b.Actor == "" {
		b.Actor = actor
	} else if actor != "" && b.Actor != actor {
		b.Actor = "*"
	}
}

func readBehaviorHistory(p *model.ChannelCapability, now int64, includeReplays bool) behaviorHistory {
	var h behaviorHistory
	var dst any = &h.behaviorMetrics
	if includeReplays {
		dst = &h
	}
	if p == nil || p.BehaviorData == "" || len(p.BehaviorData) > 65535 ||
		common.UnmarshalJsonStr(p.BehaviorData, dst) != nil || len(h.Groups) > 8 || h.Groups == nil {
		return behaviorHistory{behaviorMetrics: behaviorMetrics{Groups: make(map[string]*behaviorGroup)}}
	}
	today := now / 86400
	oldest := today - 6
	for key, group := range h.Groups {
		if group != nil {
			group.Days = slices.DeleteFunc(group.Days, func(d behaviorDay) bool { return d.Day < oldest || d.Day > today })
		}
		if group == nil || len(group.Days) == 0 {
			delete(h.Groups, key)
		}
	}
	// Short traffic alone cannot keep the alert for a vanished long band
	// alive indefinitely. Conversely, one good request does not rearm it.
	group := h.Groups[h.AlertGroup]
	if group == nil || h.AlertBand < 1 || h.AlertBand >= len(behaviorSizes) ||
		!slices.ContainsFunc(group.Days, func(d behaviorDay) bool { return d.Bands[h.AlertBand].Samples > 0 }) {
		h.AlertGroup, h.AlertBand = "", 0
	}
	h.Other = slices.DeleteFunc(h.Other, func(d behaviorOther) bool { return d.At/86400 < oldest || d.At > now })
	h.Recent = slices.DeleteFunc(h.Recent, func(d behaviorReplay) bool { return d.Day < oldest || d.Day > today })
	return h
}

// LearnCapabilityBehavior is called under the same profile transaction as
// token telemetry. It reports one candidate for a separately budgeted retest.
// Even a strong signal cannot change a routing or protection limit here.
func LearnCapabilityBehavior(p *model.ChannelCapability, samples []BehaviorSample, threshold int, now int64) int {
	if p == nil || len(samples) == 0 {
		return 0
	}
	h := readBehaviorHistory(p, now, true)
	h.Threshold = max(3, threshold)
	seen := make(map[string]bool, len(h.Recent))
	for _, id := range h.Recent {
		seen[id.ID] = true
	}
	fresh := make(map[string]BehaviorSample)
	for _, sample := range samples {
		day := sample.At / 86400
		if sample.At <= 0 || sample.At > now || day < now/86400-6 {
			continue
		}
		i := slices.IndexFunc(h.Other, func(d behaviorOther) bool { return d.At/86400 == day })
		if i < 0 {
			i = len(h.Other)
			h.Other = append(h.Other, behaviorOther{})
		}
		counts := &h.Other[i]
		counts.At = max(counts.At, sample.At)
		reason := slices.Index(behaviorFailures[:], sample.Failure)
		if sample.Skipped || sample.Fingerprint == "" || sample.Duplicate == "" || sample.Actor == "" ||
			sample.Tokens <= 0 || (sample.Failure != "" && reason < 0) {
			counts.Skipped++
			continue
		}
		// Fixed-width domain-separated identifiers keep both memory and stored
		// data bounded even if another extractor supplies longer opaque IDs.
		key := common.GenerateHMAC("behavior/group/" + sample.Fingerprint)[:32]
		replay := common.GenerateHMAC("behavior/replay/" + key + "/" + sample.Duplicate)[:24]
		if seen[replay] {
			counts.Duplicates++
			continue
		}
		if sample.Failure == "prefix_loss" {
			learnRecallLoss(p, sample, now)
		}
		group := h.Groups[key]
		if group == nil {
			if len(h.Groups) >= 8 {
				counts.Skipped++
				continue
			}
			group = &behaviorGroup{}
			h.Groups[key] = group
		}
		seen[replay] = true
		h.Recent = append(h.Recent, behaviorReplay{Day: day, ID: replay})
		d := slices.IndexFunc(group.Days, func(d behaviorDay) bool { return d.Day == day })
		if d < 0 {
			d = len(group.Days)
			group.Days = append(group.Days, behaviorDay{Day: day})
		}
		row := &group.Days[d]
		band := sort.Search(len(behaviorSizes), func(i int) bool { return behaviorSizes[i] > sample.Tokens }) - 1
		b := &row.Bands[band]
		if b.Samples >= math.MaxInt32 {
			counts.Skipped++
			continue
		}
		b.Samples++
		if sample.At >= now-86400 && sample.At > p.LastProbeAt {
			fresh[key] = sample
		}
		if reason >= 0 {
			b.Failures++
			b.addActor(common.GenerateHMAC("behavior/actor/" + sample.Actor)[:16])
			b.LastFailureAt = max(b.LastFailureAt, sample.At)
			row.Reasons[reason]++
		}
	}
	if len(h.Recent) > 384 {
		h.Recent = h.Recent[len(h.Recent)-384:]
	}
	// The final sample needed for confidence can itself be a pass. Require
	// a recent failure from that same band, even across different flushes.
	summary, pair := h.assess()
	evidence, observed := fresh[pair.group]
	key := evidence.KeyFingerprint
	target := 0
	if summary.State == "degraded" && h.AlertGroup == "" && observed &&
		pair.lastFailure >= now-86400 && pair.lastFailure > p.LastProbeAt {
		_, keyErr := hex.DecodeString(key)
		if key == "" || len(key) == 24 && keyErr == nil {
			h.AlertGroup, h.AlertBand = pair.group, pair.band
			target = summary.SuspectTokens
		}
	}
	data, err := common.Marshal(h)
	if err != nil || len(data) > 65535 {
		return 0
	}
	p.BehaviorData = string(data)
	if target > 0 {
		p.BehaviorKey = key
		if !p.Locked {
			p.DeclineTokens, p.DeclineUntil, p.DeclineKey, p.DeclineStream = target, now+7*86400, key, evidence.Stream
		}
	} else if !p.Locked && h.AlertGroup == "" {
		p.DeclineTokens, p.DeclineUntil, p.DeclineKey, p.DeclineStream = 0, 0, "", false
	}
	return target
}

func CapabilityBehaviorSummary(p *model.ChannelCapability) BehaviorSummary {
	now := common.GetTimestamp()
	h := readBehaviorHistory(p, now, false)
	summary, pair := h.assess()
	// A queued probe belongs to the original rule set and credential. A
	// later violation in the same length band on another key cannot renew it.
	summary.PendingMatch = summary.State == "degraded" &&
		pair.group == h.AlertGroup && pair.band == h.AlertBand &&
		pair.lastFailure > p.LastProbeAt && pair.lastFailure >= now-48*3600 && pair.lastFailure <= now
	return summary
}

type behaviorPair struct {
	group       string
	band        int
	lastFailure int64
}

// Totals are descriptive only. Select the largest drop within the most
// concerning state from matched short/long pairs. Never pool distinct rules,
// credentials or routes into a baseline.
func (h *behaviorHistory) assess() (BehaviorSummary, behaviorPair) {
	out := BehaviorSummary{State: "insufficient", Reasons: make(map[string]int), Bands: make([]BehaviorBand, len(behaviorSizes))}
	for i, start := range behaviorSizes {
		out.Bands[i].MinTokens = start
	}
	for _, d := range h.Other {
		out.Skipped += d.Skipped
		out.Duplicates += d.Duplicates
		out.LastObservedAt = max(out.LastObservedAt, d.At)
	}
	best, worstDrop := 0, 0.0
	var selected behaviorPair
	for key, group := range h.Groups {
		var totals [len(behaviorSizes)]behaviorCounts
		for _, row := range group.Days {
			for i, n := range row.Reasons {
				if n > 0 {
					out.Reasons[behaviorFailures[i]] += n
				}
			}
			for i, c := range row.Bands {
				totals[i].Samples += c.Samples
				totals[i].Failures += c.Failures
				totals[i].LastFailureAt = max(totals[i].LastFailureAt, c.LastFailureAt)
				totals[i].addActor(c.Actor)
				out.Bands[i].Samples += c.Samples
				out.Bands[i].Failures += c.Failures
				out.Samples += c.Samples
				out.Failures += c.Failures
			}
		}
		base := totals[0]
		if base.Samples < 10 || base.Failures*10 > base.Samples {
			continue
		}
		shortRate := 100 * float64(base.Samples-base.Failures) / float64(base.Samples)
		for i := 1; i < len(totals); i++ {
			long := totals[i]
			if long.Samples < 8 {
				continue
			}
			longRate := 100 * float64(long.Samples-long.Failures) / float64(long.Samples)
			drop := shortRate - longRate
			// A borderline reading or a missing baseline cannot rearm an alert.
			if key == h.AlertGroup && i == h.AlertBand && longRate >= 85 && drop <= 10 {
				h.AlertGroup, h.AlertBand = "", 0
			}
			rank := 1
			if drop >= 15 && long.Failures >= 2 {
				rank = 2
			}
			if drop >= 25 && drop*10 >= shortRate*3 && long.Failures >= max(3, h.Threshold) && long.Actor == "*" {
				rank = 3
			}
			if rank < best || rank == best && drop < worstDrop {
				continue
			}
			// A deterministic tie-break keeps the selected key stable and
			// favors the least expensive probe when two bands tie.
			if rank == best && drop == worstDrop && (i > selected.band || i == selected.band && key >= selected.group) {
				continue
			}
			best, worstDrop = rank, drop
			selected = behaviorPair{group: key, band: i, lastFailure: long.LastFailureAt}
			out.State = [...]string{"insufficient", "stable", "suspect", "degraded"}[rank]
			out.BaselineSamples, out.LongSamples = base.Samples, long.Samples
			out.BaselineRate = math.Round(shortRate*10) / 10
			out.LongRate = math.Round(longRate*10) / 10
			if rank >= 2 {
				out.SuspectTokens = behaviorSizes[i]
			}
		}
	}
	return out, selected
}
