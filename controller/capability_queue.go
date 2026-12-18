package controller

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/model"
)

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
	type failure struct{ until, version int64 }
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
		if q.ctx.Err() == nil && now < job.expires && (job.version != previous.version || now >= previous.until) {
			if _, err := q.schedule(job); err != nil && len(retryAfter) < 1024 {
				retryAfter[job.id] = failure{now + 600, job.version}
			}
		}
		q.mu.Lock()
		delete(q.pending, job.id)
		q.mu.Unlock()
		q.wg.Done()
	}
}

func offerCapabilityHealthCheck(ctx context.Context, channelID int) {
	policies := capabilityRuntime.snapshot.Load()
	if policies == nil || ctx.Err() != nil {
		return
	}
	targets := policies.health[channelID]
	if targets == nil {
		return
	}
	n := uint64(len(targets.profiles))
	p := targets.profiles[(targets.next.Add(1)-1)%n]
	capabilityRuntime.probes.Load().submit(capabilityProbeJob{id: p.ID, version: p.ConfigVersion, reason: "health_check"})
}
