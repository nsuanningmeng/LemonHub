package riskengine

import (
	"context"
	"crypto/sha256"
	"slices"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

type reuseScope struct {
	site, user                int
	policy                    string
	version, exemption, epoch int64
}

type shardKey struct {
	final       bool
	currentTurn bool
	reuseScope
	provider, model     string
	part                shard
	prefix, tail, rules [sha256.Size]byte
}

type cachedShard struct {
	scores  []riskcfg.Score
	expires time.Time
}

type reuseContext struct{}
type reuseSession struct {
	mu         sync.Mutex
	scope      reuseScope
	generation int64
	staged     map[shardKey][]riskcfg.Score
	hits       int
	passed     bool
	claimed    bool
}

var fragments = struct {
	sync.Mutex
	entries    map[shardKey]cachedShard
	generation int64
	weight     int
}{entries: map[shardKey]cachedShard{}}

// WithReuse stages candidate fragments locally. Neither observations nor
// requests with coverage gaps should opt into reuse.
func WithReuse(ctx context.Context, site, user int, version, exemption int64, policy string, epoch ...int64) context.Context {
	scope := reuseScope{site: site, user: user, version: version, exemption: exemption, policy: policy}
	if len(epoch) > 0 {
		scope.epoch = epoch[0]
	}
	fragments.Lock()
	gen := fragments.generation
	fragments.Unlock()
	return context.WithValue(ctx, reuseContext{}, &reuseSession{scope: scope, generation: gen, staged: make(map[shardKey][]riskcfg.Score)})
}

func session(ctx context.Context) *reuseSession {
	s, _ := ctx.Value(reuseContext{}).(*reuseSession)
	return s
}

// A session belongs to one decision. A misused or concurrently shared
// context must never let a later pass publish an earlier review's fragments.
func (s *reuseSession) claim(ctx context.Context, p riskcfg.Policy, cfg riskcfg.Config) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, hasOwner := ctx.Value(accountKey{}).(account)
	if s.claimed || cfg.Mode != "block" || !cfg.Enabled || s.scope.policy != p.ID ||
		cfg.Version != 0 && cfg.Version != s.scope.version ||
		hasOwner && (owner.site != s.scope.site || owner.user != s.scope.user) {
		s.staged = nil
		s.passed = false
		return false
	}
	s.claimed = true
	return true
}

// Commit is called only after a full pass and the gateway's final independent
// checks of policy, account authorization and exemption version.
func Commit(ctx context.Context) int {
	s := session(ctx)
	if s == nil || ctx.Err() != nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.passed || s.staged == nil {
		return 0
	}
	s.passed = false
	fragments.Lock()
	defer fragments.Unlock()
	if s.generation != fragments.generation {
		return 0
	}
	expires := time.Now().Add(2 * time.Minute)
	for key, scores := range s.staged {
		if len(scores) == 0 || len(scores) > 128 {
			continue
		}
		for len(fragments.entries) >= 8192 || fragments.weight+len(scores) > 32768 {
			for k, old := range fragments.entries {
				delete(fragments.entries, k)
				fragments.weight -= len(old.scores)
				break
			}
		}
		fragments.weight += len(scores) - len(fragments.entries[key].scores)
		fragments.entries[key] = cachedShard{scores: scores, expires: expires}
	}
	s.staged = nil
	return s.hits
}

// Clear fences outstanding writes in addition to evicting cached scores.
func Clear(site int, policy string) int {
	fragments.Lock()
	defer fragments.Unlock()
	fragments.generation++
	count := 0
	for k, v := range fragments.entries {
		if k.site == site && (policy == "" || policy == k.policy) {
			delete(fragments.entries, k)
			fragments.weight -= len(v.scores)
			count++
		}
	}
	return count
}

type fragment struct {
	key    shardKey
	scores []riskcfg.Score
}

// A cached shard must be a complete, ordered pass from one currently
// eligible node. Any mismatched, partial or non-finite entry is a miss.
func (p plan) verifiedPass(part shard, scores []riskcfg.Score) bool {
	if len(scores) == 0 || !slices.ContainsFunc(p.nodes, func(n riskcfg.Node) bool {
		return n.ID == scores[0].Node
	}) {
		return false
	}
	i := 0
	for _, d := range p.directions {
		categories, threshold := d.Categories, d.Omni.Review
		if p.provider == jev {
			categories, threshold = []string{d.ID}, d.Jev.Review
		}
		for _, name := range categories {
			if i >= len(scores) {
				return false
			}
			s := scores[i]
			if s.Node != scores[0].Node || s.Model != p.nodes[0].Model || s.Provider != p.provider ||
				s.OmniCurrentTurn != p.currentTurn || s.OmniOmittedBytes != p.omittedBytes ||
				s.Direction != d.ID || s.Category != name || s.Start != part.start || s.End != part.end ||
				!validScore(&s.Value) || s.Value >= threshold {
				return false
			}
			i++
		}
	}
	return i == len(scores)
}

// A historical edit invalidates the edited shard and every dependent shard.
// The exact final intent is hashed separately because it is added to earlier
// fragments. The hash advances once over the input; no plaintext is retained.
func (s *reuseSession) match(ctx context.Context, p plan, input, suffix string, parts []shard) []fragment {
	// Tool iterations can change the gateway snapshot without changing a
	// single byte submitted to Omni. Reuse that exact input after a full pass.
	if s == nil || len(parts) < 2 && !p.currentTurn {
		return nil
	}
	encoded, err := common.Marshal(p.directions)
	if err != nil {
		return nil
	}
	key := shardKey{reuseScope: s.scope, provider: p.provider, model: p.nodes[0].Model,
		currentTurn: p.currentTurn, rules: sha256.Sum256(encoded), tail: sha256.Sum256([]byte(suffix))}
	choices := make([]fragment, len(parts))
	prefix := sha256.New()
	previous := 0
	for i, part := range parts {
		if ctx.Err() != nil {
			return nil
		}
		prefix.Write(common.StringToByteSlice(input[previous:part.end]))
		previous = part.end
		key.part = part
		key.final = part.end == len(input)
		prefix.Sum(key.prefix[:0])
		choices[i].key = key
		fragments.Lock()
		entry := fragments.entries[key]
		fragments.Unlock()
		if !time.Now().Before(entry.expires) || !p.verifiedPass(part, entry.scores) {
			continue
		}
		choices[i].scores = slices.Clone(entry.scores)
		for j := range choices[i].scores {
			choices[i].scores[j].Cached = true
		}
	}
	// A clear during the hash scan invalidates already-read fragments too.
	fragments.Lock()
	current := s.generation == fragments.generation
	fragments.Unlock()
	if !current {
		return nil
	}
	return choices
}

func (s *reuseSession) stage(key shardKey, scores []riskcfg.Score) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.staged != nil {
		s.staged[key] = slices.Clone(scores)
	}
}
