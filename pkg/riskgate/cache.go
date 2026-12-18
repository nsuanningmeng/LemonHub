package riskgate

import (
	"crypto/sha256"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskengine"
)

// Only complete passes are reusable. A version identifies an immutable
// publication including models, category mappings and all node assignments.
type cacheKey struct {
	site, user                int
	policy                    string
	version, exemption, epoch int64
	digest                    [sha256.Size]byte
}
type passCache struct {
	sync.Mutex
	entries map[cacheKey]time.Time
}

var decisions = passCache{entries: map[cacheKey]time.Time{}}

func (p *passCache) hit(k cacheKey) bool {
	p.Lock()
	defer p.Unlock()
	return time.Now().Before(p.entries[k])
}
func (p *passCache) save(k cacheKey) {
	p.Lock()
	defer p.Unlock()
	if len(p.entries) >= 4096 {
		for old := range p.entries {
			delete(p.entries, old)
			break
		}
	}
	p.entries[k] = time.Now().Add(2 * time.Minute)
}
func (p *passCache) size(site int) int {
	p.Lock()
	defer p.Unlock()
	count := 0
	now := time.Now()
	for k, t := range p.entries {
		if !t.After(now) {
			delete(p.entries, k)
		} else if k.site == site {
			count++
		}
	}
	return count
}
func Clear(site int, policy string) int {
	decisions.Lock()
	defer decisions.Unlock()
	count := riskengine.Clear(site, policy)
	for k := range decisions.entries {
		if k.site == site && (policy == "" || k.policy == policy) {
			delete(decisions.entries, k)
			count++
		}
	}
	return count
}
