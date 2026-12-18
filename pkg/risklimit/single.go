package risklimit

import (
	"context"
	"sync"
	"time"
)

// This store is only selected by the explicit single-process setting. It
// is never a fallback when a shared coordinator is unreachable.
var local = memoryStore{accounts: make(map[account]*state), now: time.Now}

type memoryStore struct {
	mu       sync.Mutex
	accounts map[account]*state
	now      func() time.Time
}

type state struct {
	owners           map[string]string
	recent, previous map[string]bool
	day              int64
	stats            usage
	last             time.Time
	tokens           int64
	retire           time.Time
}

// Two rotating generations fence completed ingress requests for at
// least one lease lifetime, without a timer or goroutine per request.
func (m *memoryStore) rotate(s *state, lifetime time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.previous, s.recent = s.recent, nil
	if len(s.previous) > 0 {
		time.AfterFunc(lifetime, func() { m.rotate(s, lifetime) })
	}
}

// Expire idle accounts after both the refill horizon and the UTC day of
// their counters. A single timer per account avoids scanning the whole map.
func (m *memoryStore) expire(a account) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.accounts[a]
	now := m.now()
	// A stream can live past the retirement horizon. Keep its completed
	// request ID fenced through the normal replay window after release.
	if len(s.owners) == 0 && len(s.recent) == 0 && len(s.previous) == 0 && !now.Before(s.retire) {
		delete(m.accounts, a)
		return
	}
	time.AfterFunc(max(time.Minute, s.retire.Sub(now)), func() { m.expire(a) })
}

func (m *memoryStore) apply(ctx context.Context, op operation, r reservation) (usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return usage{}, err
	}

	now := m.now()
	day := now.Unix() / 86400
	capacity := int64(r.limits.Burst) * scale
	rate := int64(r.limits.Rate)
	s := m.accounts[r.account]
	if s == nil {
		if op == inspect {
			return usage{Tokens: float64(r.limits.Burst)}, nil
		}
		if op != take {
			return usage{}, errUnavailable
		}
		s = &state{owners: make(map[string]string), last: now, tokens: capacity}
		m.accounts[r.account] = s
		a := r.account
		time.AfterFunc(24*time.Hour, func() { m.expire(a) })
	}
	if op == release || op == renew {
		if s.owners[r.id] != r.owner {
			return usage{}, errUnavailable
		}
		if op == release {
			delete(s.owners, r.id)
			if !r.review {
				if s.recent == nil {
					if s.previous == nil {
						lifetime := r.ttl()
						time.AfterFunc(lifetime, func() { m.rotate(s, lifetime) })
					}
					s.recent = make(map[string]bool)
				}
				s.recent[r.id] = true
			}
		}
		return usage{}, nil
	}

	if op == inspect {
		// Project a snapshot without applying the viewer's rate or burst
		// to the live account. The maps are read-only below for inspect.
		snapshot := *s
		s = &snapshot
	}
	if day != s.day {
		s.day, s.stats = day, usage{}
	}
	if now.After(s.last) {
		elapsed := now.Sub(s.last).Microseconds()
		// Cap elapsed time before multiplication to avoid overflow on idle accounts.
		s.tokens += min(elapsed, capacity/rate+1) * rate
		s.last = s.last.Add(time.Duration(elapsed) * time.Microsecond)
	}
	s.tokens = min(capacity, s.tokens)
	if op == inspect {
		result := s.stats
		result.Tokens = float64(s.tokens) / scale
		if r.review {
			result.Review = int64(len(s.owners))
		} else {
			result.Business = int64(len(s.owners))
		}
		return result, nil
	}

	if s.recent[r.id] || s.previous[r.id] {
		return usage{}, errUnavailable
	}
	if owner, exists := s.owners[r.id]; exists {
		if owner != r.owner {
			return usage{}, errUnavailable
		}
		return usage{}, nil
	}
	s.retire = now.Add(max(24*time.Hour, time.Duration(capacity/rate+1)*time.Microsecond))
	if len(s.owners) >= r.capacity() {
		if r.review {
			s.stats.ReviewLimited++
		} else {
			s.stats.BusinessLimited++
		}
		return usage{}, ErrConcurrency
	}
	if !r.review {
		if s.tokens < scale {
			s.stats.RateLimited++
			return usage{}, ErrRate
		}
		s.tokens -= scale
		s.stats.Accepted++
	}
	s.owners[r.id] = r.owner
	return usage{}, nil
}
