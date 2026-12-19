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
	Stream           bool   `json:"stream,omitempty"`
	DurationMS       int    `json:"duration_ms,omitempty"`
}

func validCapabilityProtocol(name string) bool {
	switch name {
	case "chat", "responses", "claude", "gemini":
		return true
	}
	return false
}

func (e CapabilityProtocolEvent) valid(profileKey string) bool {
	if e.At <= 0 || e.DurationMS < 0 || e.DurationMS > 300000 || !validCapabilityProtocol(e.Ingress) || !validCapabilityProtocol(e.UpstreamProtocol) ||
		(e.Source != "relay" && e.Source != "health_check" && e.Source != "probe") ||
		(e.Stream && (e.Source == "probe" || e.Unsupported)) ||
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
		return 3
	}
	if e.Source == "probe" {
		return 2
	}
	if e.Stream {
		return 1
	}
	return 0
}

// One row per credential and wire. Store streamed replies separately: a
// provider accepting streams can still reject the non-streaming probe. The
// embedded event is the newest non-streaming outcome, or a streamed success
// when nothing else is known. Keep direct evidence even after a newer probe.
type capabilityProtocolRecord struct {
	CapabilityProtocolEvent
	DirectAt      int64                    `json:"direct_at,omitempty"`
	DirectSource  string                   `json:"direct_source,omitempty"`
	DirectIngress string                   `json:"direct_ingress,omitempty"`
	RejectedAt    int64                    `json:"rejected_at,omitempty"`
	Streaming     *CapabilityProtocolEvent `json:"streaming,omitempty"`
}

func (r capabilityProtocolRecord) updatedAt() int64 {
	if r.Streaming == nil {
		return r.At
	}
	return max(r.At, r.Streaming.At)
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
		if s := row.Streaming; s != nil && (!s.Stream || !s.valid("") || row.Stream ||
			s.KeyFingerprint != row.KeyFingerprint || s.UpstreamProtocol != row.UpstreamProtocol) {
			return true
		}
		if row.DirectAt == 0 {
			return row.DirectSource != "" || row.DirectIngress != ""
		}
		return row.DirectAt <= row.RejectedAt || row.DirectAt > row.At || !validCapabilityProtocol(row.DirectIngress) ||
			(row.DirectSource != "relay" && row.DirectSource != "health_check")
	})
}

func (e CapabilityProtocolEvent) repeats(old CapabilityProtocolEvent, rejectedAt int64) bool {
	return !e.Unsupported && !old.Unsupported && e.Source == old.Source && e.Ingress == old.Ingress &&
		e.DurationMS <= max(45000, 2*old.DurationMS) && old.At > rejectedAt && e.At-old.At < (5*time.Minute).Milliseconds()
}

func (r *capabilityProtocolRecord) record(e CapabilityProtocolEvent, rejectedAt int64) bool {
	if e.Stream {
		if e.At <= r.RejectedAt {
			return false
		}
		if r.At == 0 || r.Stream {
			if e.At <= r.At || e.repeats(r.CapabilityProtocolEvent, rejectedAt) {
				return false
			}
			r.CapabilityProtocolEvent = e
			return true
		}
		if r.Streaming != nil && (e.At <= r.Streaming.At || e.repeats(*r.Streaming, rejectedAt)) {
			return false
		}
		stream := e
		r.Streaming = &stream
		return true
	}
	if r.Stream {
		previous := r.CapabilityProtocolEvent
		r.Streaming = &previous
	} else if !e.supersedes(r.CapabilityProtocolEvent) {
		// A fast synthetic probe can settle before the worker flushes
		// the health check that authorized it.
		if !e.Unsupported && e.Source != "probe" && !r.Unsupported && r.Source == "probe" &&
			e.At > max(r.RejectedAt, r.DirectAt) {
			r.DirectAt, r.DirectIngress, r.DirectSource = e.At, e.Ingress, e.Source
			return true
		}
		return false
	} else if e.repeats(r.CapabilityProtocolEvent, rejectedAt) {
		return false
	}
	// Short greetings and synthetic controls should not immediately
	// discard the latency of a long completion on this exact route.
	if !e.Unsupported && !r.Unsupported && e.Source != "relay" && e.At-r.At < 86400000 {
		e.DurationMS = max(e.DurationMS, r.DurationMS*3/4)
	}
	r.CapabilityProtocolEvent = e
	if e.Unsupported {
		r.RejectedAt = e.At
		r.DirectAt, r.DirectIngress, r.DirectSource = 0, "", ""
		if r.Streaming != nil && r.Streaming.At <= e.At {
			r.Streaming = nil
		}
	} else if e.Source != "probe" {
		r.DirectAt, r.DirectIngress, r.DirectSource = e.At, e.Ingress, e.Source
	}
	return true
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
	var rejectedAt int64
	for _, r := range rows {
		rejectedAt = max(rejectedAt, r.RejectedAt)
	}
	for _, e := range events[max(0, len(events)-1024):] {
		if !e.valid(p.KeyFingerprint) {
			continue
		}
		index, oldest := -1, -1
		for i := range rows {
			if rows[i].KeyFingerprint == e.KeyFingerprint && rows[i].UpstreamProtocol == e.UpstreamProtocol {
				index = i
				break
			}
			// Do not let unrelated traffic revive a sibling profile's
			// pre-refusal success by evicting a live rejection.
			if !rows[i].Unsupported && (oldest < 0 || rows[i].updatedAt() <= rows[oldest].updatedAt()) {
				oldest = i
			}
		}
		if index < 0 && len(rows) == maxCapabilityProtocolRecords {
			if oldest < 0 || !e.Unsupported && e.At <= rows[oldest].updatedAt() {
				continue
			}
			index = oldest
			rows[index] = capabilityProtocolRecord{}
		}
		if index < 0 {
			index = len(rows)
			rows = append(rows, capabilityProtocolRecord{})
		}
		if rows[index].record(e, rejectedAt) {
			changed = true
			rejectedAt = max(rejectedAt, rows[index].RejectedAt)
		}
	}
	if !changed {
		return false
	}
	slices.SortStableFunc(rows, func(a, b capabilityProtocolRecord) int { return cmp.Compare(b.updatedAt(), a.updatedAt()) })
	data, err := common.Marshal(rows)
	if err != nil {
		return false
	}
	p.ProtocolData = string(data)
	return true
}

// CapabilityProtocolCandidates combines the actual wires of the exact route.
// A rejection is durable until a later non-streaming success on that key
// and wire. Prefer non-streaming traffic, then streams, then probes.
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
			if !row.Stream && row.supersedes(best.CapabilityProtocolEvent) {
				if !row.Unsupported && !best.Unsupported && row.At-best.At < 86400000 {
					// The authorizing health check may still be waiting to flush.
					row.DurationMS = max(row.DurationMS, best.DurationMS)
				}
				best.CapabilityProtocolEvent = row.CapabilityProtocolEvent
			}
			stream := row.Streaming
			if row.Stream {
				stream = &row.CapabilityProtocolEvent
			}
			if stream != nil && stream.At <= at && (best.Streaming == nil || stream.At > best.Streaming.At) {
				best.Streaming = stream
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
		switch {
		case e.Unsupported:
			// A streaming success cannot establish non-stream support.
		case r.DirectAt > cutoff && r.DirectAt > r.RejectedAt:
			e.At, e.Ingress, e.Source = r.DirectAt, r.DirectIngress, r.DirectSource
		case r.Streaming != nil && r.Streaming.At > max(cutoff, r.RejectedAt):
			e = *r.Streaming
		case e.At == 0 || e.At <= cutoff:
			continue
		}
		candidates = append(candidates, e)
	}
	slices.SortFunc(candidates, func(a, b CapabilityProtocolEvent) int {
		return cmp.Or(cmp.Compare(a.preference(), b.preference()), cmp.Compare(b.At, a.At),
			cmp.Compare(a.UpstreamProtocol, b.UpstreamProtocol), cmp.Compare(a.KeyFingerprint, b.KeyFingerprint))
	})
	return candidates
}

// RecordedHealthIngresses keeps recent ingress evidence for each transport
// mode. A successful conversion only establishes its client-facing ingress.
func RecordedHealthIngresses(p model.ChannelCapability, now time.Time) [2]CapabilityProtocolEvent {
	var best [2]CapabilityProtocolEvent
	cutoff := now.Add(-30 * 24 * time.Hour).UnixMilli()
	for _, r := range readCapabilityProtocols(p.ProtocolData) {
		if r.KeyFingerprint != "" {
			continue
		}
		if !r.Unsupported && r.DirectAt > max(r.RejectedAt, cutoff, best[0].At) && r.DirectAt <= now.UnixMilli() {
			e := r.CapabilityProtocolEvent
			e.At, e.Source, e.Ingress = r.DirectAt, r.DirectSource, r.DirectIngress
			best[0] = e
		}
		stream := r.Streaming
		if r.Stream {
			stream = &r.CapabilityProtocolEvent
		}
		if stream != nil && stream.At > max(r.RejectedAt, cutoff, best[1].At) && stream.At <= now.UnixMilli() {
			best[1] = *stream
		}
	}
	return best
}
