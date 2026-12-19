package controller

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/model"
)

var errCapabilityNoProtocol = errors.New("no successful protocol observation")

// A successful ordinary channel test provides one opportunity, never a
// request body or a billing identity. Rotate eligible profiles so a route
// which can't be probed safely cannot starve its siblings.
type capabilityHealthTargets struct {
	profiles []*model.ChannelCapability
	next     *atomic.Uint64
}

type capabilityProbeJob struct {
	id      int
	version int64
	reason  string
	expires int64
	check   *capabilityHealthEvidence
	learned bool
}

// CPU-heavy preflight and paid dispatch share one slot. The two producers
// (health checks and observation flushes) only offer small, expiring jobs.
type capabilityProbeQueue struct {
	ctx     context.Context
	jobs    chan capabilityProbeJob
	slot    chan struct{}
	done    chan struct{}
	mu      sync.Mutex
	closed  bool
	wg      sync.WaitGroup
	pending map[int]bool
}

func newCapabilityProbeQueue(ctx context.Context) *capabilityProbeQueue {
	q := &capabilityProbeQueue{
		ctx: ctx, jobs: make(chan capabilityProbeJob, 16), slot: make(chan struct{}, 1),
		pending: make(map[int]bool), done: make(chan struct{}),
	}
	go q.run()
	return q
}

func (q *capabilityProbeQueue) close() {
	q.mu.Lock()
	q.closed = true
	close(q.jobs)
	q.mu.Unlock()
	<-q.done
	q.wg.Wait()
}

func (q *capabilityProbeQueue) submit(job capabilityProbeJob) bool {
	if q == nil || !q.mu.TryLock() {
		return false
	}
	defer q.mu.Unlock()
	if q.closed || q.ctx.Err() != nil || q.pending[job.id] || len(q.jobs) == cap(q.jobs) {
		return false
	}
	job.expires = time.Now().Add(5 * time.Minute).Unix()
	q.wg.Add(1)
	q.pending[job.id] = true
	q.jobs <- job
	return true
}

func (q *capabilityProbeQueue) run() {
	defer close(q.done)
	// Back off on disabled, out-of-budget or unsupported routes even when
	// checks are frequent. Only this consumer touches the failure cache.
	type failure struct {
		until, version     int64
		waitingForProtocol bool
	}
	retryAfter := make(map[int]failure)
	var purgeAt int64
	for job := range q.jobs {
		now := time.Now().Unix()
		if now >= purgeAt {
			for id, previous := range retryAfter {
				if previous.until <= now {
					delete(retryAfter, id)
				}
			}
			purgeAt = now + 60
		}
		previous := retryAfter[job.id]
		newEvidence := previous.waitingForProtocol && (job.learned || job.check != nil)
		if q.ctx.Err() == nil && now < job.expires && (newEvidence || job.version != previous.version || now >= previous.until) {
			delete(retryAfter, job.id)
			if _, err := q.schedule(job); err != nil && len(retryAfter) < 1024 {
				retryAfter[job.id] = failure{now + 600, job.version, err == errCapabilityNoProtocol}
			}
		}
		q.mu.Lock()
		delete(q.pending, job.id)
		q.mu.Unlock()
		q.wg.Done()
	}
}

func offerCapabilityHealthCheck(ctx context.Context, channelID int, check *capabilityHealthEvidence) {
	policies := capabilityRuntime.snapshot.Load()
	if policies == nil || check == nil || ctx.Err() != nil {
		return
	}
	event := &check.event
	owner := policies.protocolOwner(channelID, check.model, event.Ingress, event.KeyFingerprint)
	if owner == nil || owner.RouteHash != check.routeHash {
		return
	}
	queueProtocolObservation(owner, event)
	// A failed tool challenge may have fallen back to a successful greeting.
	// Keep its evidence, but do not dispatch another paid test this cycle.
	if check.skipProbe {
		return
	}
	targets := policies.health[channelID]
	if targets == nil {
		return
	}
	// Prefer the tested ingress and credential. A check can only authorize
	// one job and cannot establish support for another model on this channel.
	var selected *model.ChannelCapability
	n := uint64(len(targets.profiles))
	start := targets.next.Add(1) - 1
	for i := uint64(0); i < n; i++ {
		p := targets.profiles[(start+i)%n]
		if p.Model != check.model || p.RouteHash != check.routeHash ||
			p.KeyFingerprint != "" && p.KeyFingerprint != event.KeyFingerprint ||
			p.ProbeStep > 0 && p.ProbeKey != "" && p.ProbeKey != event.KeyFingerprint {
			continue
		}
		if p == owner {
			selected = p
			break
		}
		if selected == nil {
			selected = p
		}
	}
	if selected != nil {
		capabilityRuntime.probes.Load().submit(capabilityProbeJob{id: selected.ID, version: selected.ConfigVersion, reason: "health_check", check: check})
	}
}
