package model

import (
	"errors"
	"math"
	"slices"
)

// ChannelSelection carries the attempts for this request and group. A failed
// affinity hit was outside normal priority selection and did not use up a tier.
type ChannelSelection struct {
	Retry    int
	Tried    map[int]bool
	Affinity bool
}

type channelCandidate struct {
	id       int
	priority int64
	weight   uint64
}

// pick consumes a private slice ordered by descending priority. Both storage
// paths apply path/model constraints before selecting a tier and drawing weights.
func (selection ChannelSelection) pick(candidates []channelCandidate, draw func(uint64) uint64) (int, error) {
	retry := selection.Retry
	if selection.Affinity {
		candidates = slices.DeleteFunc(candidates, func(c channelCandidate) bool { return selection.Tried[c.id] })
		retry = 0
	} else if retry > 0 && len(selection.Tried) > 0 {
		// Auto-disable can remove whole tiers between attempts. Only skip
		// priorities which still exist in this snapshot.
		triedPriorities := make(map[int64]bool)
		for _, c := range candidates {
			if selection.Tried[c.id] {
				triedPriorities[c.priority] = true
			}
		}
		retry = min(retry, len(triedPriorities))
	}
	if len(candidates) == 0 {
		return 0, nil
	}

	for {
		end := 1
		for end < len(candidates) && candidates[end].priority == candidates[0].priority {
			end++
		}
		// Preserve normal retries at the last tier, including single-channel
		// pools where the next request may use a different key.
		if retry <= 0 || end == len(candidates) {
			candidates = candidates[:end]
			break
		}
		candidates = candidates[end:]
		retry--
	}

	if len(candidates) == 1 {
		return candidates[0].id, nil
	}

	var total uint64
	for _, c := range candidates {
		if c.weight > math.MaxUint64-total {
			return 0, errors.New("channel weight total exceeds supported range")
		}
		total += c.weight
	}
	if total == 0 {
		return candidates[draw(uint64(len(candidates)))].id, nil
	}
	ticket := draw(total)
	for _, c := range candidates {
		if ticket < c.weight {
			return c.id, nil
		}
		ticket -= c.weight
	}
	return 0, errors.New("invalid channel weight draw")
}
