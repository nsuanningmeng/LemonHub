// Package riskengine evaluates gateway content using isolated moderation providers.
// It never sends business requests or changes account or billing state.
package riskengine

import (
	"context"
	"slices"
	"sync"
)

type account struct{ site, user int }
type accountKey struct{}

// WithAccount associates work with the authenticated tenant for scheduling only.
func WithAccount(ctx context.Context, siteID, userID int) context.Context {
	return context.WithValue(ctx, accountKey{}, account{siteID, userID})
}

type queueStats struct {
	Workers           int   `json:"workers"`
	WorkerCapacity    int   `json:"worker_capacity"`
	Queued            int   `json:"queued"`
	QueueCapacity     int   `json:"queue_capacity"`
	QueueBytes        int64 `json:"queue_bytes"`
	QueueByteCapacity int64 `json:"queue_byte_capacity"`
	ActiveBytes       int64 `json:"active_bytes"`
	Processed         int64 `json:"processed"`
	Rejected          int64 `json:"rejected"`
}

type slot struct {
	owner      account
	background bool
	bytes      int64
	ready      chan struct{}
}

type scheduler struct {
	mu sync.Mutex
	queueStats
	active map[account]int
	queue  []*slot
}

// Hand the next reservation to the least represented account, FIFO on ties.
// Keep one worker available for a different account under sustained pressure.
func (s *scheduler) dispatch() {
	for s.Workers < s.WorkerCapacity && len(s.queue) > 0 {
		best := -1
		for i, t := range s.queue {
			n := s.active[t.owner]
			if t.owner != (account{}) && n >= max(1, s.WorkerCapacity-1) {
				continue
			}
			if best == -1 || n < s.active[s.queue[best].owner] {
				best = i
				if n == 0 {
					break
				}
			}
		}
		if best < 0 {
			return
		}
		t := s.queue[best]
		s.queue = slices.Delete(s.queue, best, best+1)
		s.Queued--
		s.QueueBytes -= t.bytes
		s.Workers++
		s.active[t.owner]++
		s.ActiveBytes += t.bytes
		close(t.ready)
	}
}

func (s *scheduler) release(t *slot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if idx := slices.Index(s.queue, t); idx >= 0 {
		s.queue = slices.Delete(s.queue, idx, idx+1)
		s.QueueBytes -= t.bytes
		s.Queued--
		s.Rejected++
	} else {
		s.Workers--
		s.ActiveBytes -= t.bytes
		s.active[t.owner]--
		if s.active[t.owner] == 0 {
			delete(s.active, t.owner)
		}
		s.Processed++
	}
	s.dispatch()
}

func (s *scheduler) reserve(ctx context.Context, size int, workers, capacity int, budget int64, background bool) *slot {
	owner, _ := ctx.Value(accountKey{}).(account)
	t := &slot{owner: owner, background: background, bytes: int64(size), ready: make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		s.active = make(map[account]int)
	}
	s.WorkerCapacity = workers
	s.QueueCapacity = capacity
	s.QueueByteCapacity = budget
	if background && (s.Queued > 0 || s.Workers >= max(1, workers/2)) {
		s.Rejected++
		return nil
	}
	full := s.Queued >= capacity && (s.Workers >= workers || s.active[owner] > 0)
	if full || t.bytes > budget-s.ActiveBytes-s.QueueBytes {
		s.Rejected++
		return nil
	}
	s.queue = append(s.queue, t)
	s.Queued++
	s.QueueBytes += t.bytes
	s.dispatch()
	return t
}

func (s *scheduler) stats() queueStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queueStats
}

// Lend spare foreground workers to a long review. Already queued requests
// have priority. A single account can borrow at most half of all workers and
// the last worker always stays available for a new request. Count temporary
// payload buffers against the same byte budget as active and queued inputs.
func (s *scheduler) borrow(t *slot, want int, size int64) int {
	if want <= 0 || t.background {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Queued > 0 {
		return 0
	}
	n := min(want, s.WorkerCapacity-s.Workers-1, s.WorkerCapacity/2-s.active[t.owner],
		int((s.QueueByteCapacity-s.ActiveBytes-s.QueueBytes)/size))
	if n <= 0 {
		return 0
	}
	s.Workers += n
	s.active[t.owner] += n
	s.ActiveBytes += int64(n) * size
	return n
}

func (s *scheduler) giveBack(t *slot, size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Workers--
	s.active[t.owner]--
	s.ActiveBytes -= size
	s.dispatch()
}
