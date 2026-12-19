package service

import (
	"cmp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// CapabilityProtocolEvent describes one actual upstream exchange. Only a
// CapabilityKeyFingerprint, never the credential, may be passed as the key.
type CapabilityProtocolEvent struct {
	Ingress          string `json:"ingress"`
	UpstreamProtocol string `json:"upstream_protocol"`
	Source           string `json:"source"`
	KeyFingerprint   string `json:"key_fingerprint,omitempty"`
	At               int64  `json:"at"` // Unix milliseconds
	Unsupported      bool   `json:"unsupported,omitempty"`
}

func validCapabilityProtocol(name string) bool {
	switch name {
	case "chat", "responses", "claude", "gemini":
		return true
	}
	return false
}

func (e CapabilityProtocolEvent) valid(profileKey string) bool {
	if e.At <= 0 || !validCapabilityProtocol(e.Ingress) || !validCapabilityProtocol(e.UpstreamProtocol) ||
		(e.Source != "relay" && e.Source != "health_check" && e.Source != "probe") ||
		(profileKey != "" && profileKey != e.KeyFingerprint) {
		return false
	}
	if e.KeyFingerprint == "" {
		return true
	}
	if len(e.KeyFingerprint) != 24 {
		return false
	}
	for _, c := range e.KeyFingerprint {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Distinguish events completed in the same millisecond. Reopening a rejected
// wire requires a strictly later success, not just a different delivery order.
func (e CapabilityProtocolEvent) supersedes(old CapabilityProtocolEvent) bool {
	if e.At != old.At {
		return e.At > old.At
	}
	if e.Unsupported != old.Unsupported {
		return e.Unsupported
	}
	return !e.Unsupported && e.Source != "probe" && old.Source == "probe"
}

func (e CapabilityProtocolEvent) preference() int {
	if e.Unsupported {
		return 2
	}
	if e.Source == "probe" {
		return 1
	}
	return 0
}

// One row per credential and wire. A successful probe can extend the useful
// lifetime of the route without displacing recent direct evidence. Keep the
// last rejection time to invalidate older successes on other ingress profiles.
type capabilityProtocolRecord struct {
	CapabilityProtocolEvent
	DirectAt      int64  `json:"direct_at,omitempty"`
	DirectSource  string `json:"direct_source,omitempty"`
	DirectIngress string `json:"direct_ingress,omitempty"`
	RejectedAt    int64  `json:"rejected_at,omitempty"`
}

const maxCapabilityProtocolRecords = 12

// A caller may narrow a channel-wide profile to one key for a single probe.
// Apply that filter to incoming and returned events, never to stored history:
// otherwise saving one key would erase the rejections for every other key.
func readCapabilityProtocols(data string) []capabilityProtocolRecord {
	var rows []capabilityProtocolRecord
	if data == "" || len(data) > 8192 || common.UnmarshalJsonStr(data, &rows) != nil ||
		len(rows) > maxCapabilityProtocolRecords {
		return nil
	}
	return slices.DeleteFunc(rows, func(row capabilityProtocolRecord) bool {
		if !row.valid("") || row.RejectedAt < 0 || row.RejectedAt > row.At {
			return true
		}
		if row.DirectAt == 0 {
			return row.DirectSource != "" || row.DirectIngress != ""
		}
		return row.DirectAt <= row.RejectedAt || row.DirectAt > row.At || !validCapabilityProtocol(row.DirectIngress) ||
			(row.DirectSource != "relay" && row.DirectSource != "health_check")
	})
}

// RecordCapabilityProtocol updates a caller-owned profile. Delayed callbacks
// cannot reverse fresher evidence. A tie favors an explicit rejection, then
// real traffic over a probe. Duplicate successes do not force a write per call.
func RecordCapabilityProtocol(p *model.ChannelCapability, e CapabilityProtocolEvent) bool {
	return RecordCapabilityProtocols(p, []CapabilityProtocolEvent{e})
}

// RecordCapabilityProtocols applies a bounded queue flush in delivery order,
// decoding and encoding the profile at most once while its row is locked.
func RecordCapabilityProtocols(p *model.ChannelCapability, events []CapabilityProtocolEvent) bool {
	if p == nil || len(events) == 0 {
		return false
	}
	rows := readCapabilityProtocols(p.ProtocolData)
	changed := false
	for _, e := range events[max(0, len(events)-1024):] {
		if !e.valid(p.KeyFingerprint) {
			continue
		}
		index, oldest := -1, 0
		for i := range rows {
			if rows[i].KeyFingerprint == e.KeyFingerprint && rows[i].UpstreamProtocol == e.UpstreamProtocol {
				index = i
				break
			}
			if rows[i].At <= rows[oldest].At {
				oldest = i
			}
		}
		if index < 0 && len(rows) == maxCapabilityProtocolRecords {
			if e.At <= rows[oldest].At {
				continue
			}
			index = oldest
			rows[index] = capabilityProtocolRecord{}
		}
		if index < 0 {
			index = len(rows)
			rows = append(rows, capabilityProtocolRecord{})
		}
		r := &rows[index]
		if !e.supersedes(r.CapabilityProtocolEvent) {
			// A fast synthetic probe can settle before the worker flushes
			// the health check that authorized it. Preserve that direct
			// evidence without moving the latest event backwards.
			if !e.Unsupported && e.Source != "probe" && !r.Unsupported && r.Source == "probe" &&
				e.At > max(r.RejectedAt, r.DirectAt) {
				r.DirectAt, r.DirectIngress, r.DirectSource = e.At, e.Ingress, e.Source
				changed = true
			}
			continue
		}
		if !e.Unsupported && !r.Unsupported && e.Source == r.Source && e.Ingress == r.Ingress && e.At-r.At < (5*time.Minute).Milliseconds() {
			continue
		}
		r.CapabilityProtocolEvent = e
		if e.Unsupported {
			r.RejectedAt = e.At
			r.DirectAt, r.DirectIngress, r.DirectSource = 0, "", ""
		} else if e.Source != "probe" {
			r.DirectAt, r.DirectIngress, r.DirectSource = e.At, e.Ingress, e.Source
		}
		changed = true
	}
	if !changed {
		return false
	}
	slices.SortStableFunc(rows, func(a, b capabilityProtocolRecord) int { return cmp.Compare(b.At, a.At) })
	data, err := common.Marshal(rows)
	if err != nil {
		return false
	}
	p.ProtocolData = string(data)
	return true
}

// CapabilityProtocolCandidates combines the actual wires of the exact route.
// A rejection is durable until a later success on the same key and wire.
// Direct observations and probes expire, in that order of preference.
func CapabilityProtocolCandidates(p model.ChannelCapability, peers []model.ChannelCapability, now time.Time) []CapabilityProtocolEvent {
	type scope struct{ key, wire string }
	merged := make(map[scope]capabilityProtocolRecord)
	at := now.UnixMilli()
	// After this profile's probe was explicitly rejected, another wire's
	// older success must not turn a cooldown expiry into a paid fallback.
	var rejectedAt int64
	for i := -1; i < len(peers); i++ {
		peer := &p
		if i >= 0 {
			peer = &peers[i]
		}
		if peer.ChannelID != p.ChannelID || peer.Model != p.Model || peer.RouteHash != p.RouteHash ||
			(p.KeyFingerprint != "" && peer.KeyFingerprint != "" && peer.KeyFingerprint != p.KeyFingerprint) {
			continue
		}
		for _, row := range readCapabilityProtocols(peer.ProtocolData) {
			if row.At > at || p.KeyFingerprint != "" && row.KeyFingerprint != p.KeyFingerprint ||
				peer.KeyFingerprint != "" && row.KeyFingerprint != peer.KeyFingerprint {
				continue
			}
			if i < 0 && p.LastResult == "protocol_unsupported" {
				rejectedAt = max(rejectedAt, row.RejectedAt)
			}
			id := scope{row.KeyFingerprint, row.UpstreamProtocol}
			best := merged[id]
			if row.supersedes(best.CapabilityProtocolEvent) {
				best.CapabilityProtocolEvent = row.CapabilityProtocolEvent
			}
			best.RejectedAt = max(best.RejectedAt, row.RejectedAt)
			if row.DirectAt > best.DirectAt {
				best.DirectAt, best.DirectIngress, best.DirectSource = row.DirectAt, row.DirectIngress, row.DirectSource
			}
			merged[id] = best
		}
	}
	cutoff := max(now.Add(-30*24*time.Hour).UnixMilli(), rejectedAt)
	var candidates []CapabilityProtocolEvent
	for _, r := range merged {
		e := r.CapabilityProtocolEvent
		if !e.Unsupported && e.At <= cutoff {
			continue
		}
		if !e.Unsupported && r.DirectAt > cutoff && r.DirectAt > r.RejectedAt {
			e.At, e.Ingress, e.Source = r.DirectAt, r.DirectIngress, r.DirectSource
		}
		candidates = append(candidates, e)
	}
	slices.SortFunc(candidates, func(a, b CapabilityProtocolEvent) int {
		return cmp.Or(cmp.Compare(a.preference(), b.preference()), cmp.Compare(b.At, a.At),
			cmp.Compare(a.UpstreamProtocol, b.UpstreamProtocol), cmp.Compare(a.KeyFingerprint, b.KeyFingerprint))
	})
	return candidates
}
