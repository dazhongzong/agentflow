package routing

import (
	"errors"
	"time"
)

// Only weights and smooth weighted round-robin credits are versioned.
// Slot and breaker ownership stay with the pool for its entire lifetime.
type schedule struct {
	version int64
	weights []int
	credits []int64
	refs    int
}

func (p *Pool) pin() *schedule {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.initialized = true
	p.current.refs++
	return p.current
}
func (p *Pool) unpin(s *schedule) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s.refs--
	if s == p.previous && s.refs == 0 {
		p.previous = nil
	}
}

func (p *Pool) Apply(version int64, weights map[string]int) error {
	return p.install(version, weights, false)
}

// Initialize restores the persisted schedule once, before the first request.
// Apply remains strictly increasing, including when the database is at v1.
func (p *Pool) Initialize(version int64, weights map[string]int) error {
	return p.install(version, weights, true)
}

func (p *Pool) install(version int64, weights map[string]int, initial bool) error {
	if version < 1 || p.strategy != Weighted || len(weights) != len(p.endpoints) {
		return errors.New("invalid routing configuration")
	}
	next := &schedule{version: version, credits: make([]int64, len(weights))}
	for _, e := range p.endpoints {
		w := weights[e.ID]
		if w < 1 || w > 1000 {
			return errors.New("invalid weight")
		}
		next.weights = append(next.weights, w)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if initial && p.initialized || !initial && version <= p.current.version || p.previous != nil {
		return errors.New("stale or draining configuration")
	}
	p.initialized = true
	if p.current.refs > 0 {
		p.previous = p.current
	}
	p.current = next
	return nil
}
func (p *Pool) acquire(now time.Time, exclude int) *lease { return p.selectLease(now, exclude, nil) }

// Caller holds the pool lock. Health transitions invalidate every live
// schedule's credit for this endpoint, regardless of the reporting lease.
func (p *Pool) resetCredits(i int) {
	p.current.credits[i] = 0
	if p.previous != nil {
		p.previous.credits[i] = 0
	}
}
