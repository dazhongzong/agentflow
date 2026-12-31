package routing

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
)

type Strategy string

const (
	Weighted         Strategy = "weighted"
	LeastInflight    Strategy = "least-inflight"
	defaultCapacity           = 8
	failureThreshold          = 3
	cooldown                  = 10 * time.Second
	probePeriod               = 5 * time.Second
	probeTimeout              = time.Second
)

var ErrUnavailable = errors.New("no model endpoint available")

type Endpoint struct {
	ID       string
	Weight   int
	Capacity int // Zero selects the default.
	Provider model.Provider
	Probe    func(context.Context) error
}

type Pool struct {
	endpoints []Endpoint
	strategy  Strategy
	logger    *slog.Logger

	mu                sync.Mutex
	states            []endpointState
	current, previous *schedule
	initialized       bool // sealed by restore, first request or first publication
}

type endpointState struct {
	inflight int

	disabled   bool
	unhealthy  bool
	lastProbe  time.Time
	failures   int
	openUntil  time.Time
	trial      *lease
	generation uint64
}

func New(endpoints []Endpoint, strategy Strategy, logger *slog.Logger) (*Pool, error) {
	if len(endpoints) == 0 || (strategy != Weighted && strategy != LeastInflight) {
		return nil, errors.New("invalid endpoint pool")
	}
	config := append([]Endpoint(nil), endpoints...)
	ids := make(map[string]bool, len(config))
	for i := range config {
		e := &config[i]
		if e.ID == "" || ids[e.ID] || e.Provider == nil || e.Probe == nil || e.Weight < 1 || e.Weight > 1000 || e.Capacity < 0 {
			return nil, errors.New("invalid endpoint configuration")
		}
		ids[e.ID] = true
		if e.Capacity == 0 {
			e.Capacity = defaultCapacity
		}
	}
	initial := &schedule{version: 1, credits: make([]int64, len(config))}
	for _, e := range config {
		initial.weights = append(initial.weights, e.Weight)
	}
	return &Pool{current: initial, endpoints: config, strategy: strategy, logger: logger, states: make([]endpointState, len(config))}, nil
}

type outcome uint8

const (
	neutral outcome = iota
	success
	failure
)

type lease struct {
	pool       *Pool
	index      int
	generation uint64
	schedule   *schedule
	once       sync.Once
}

func (p *Pool) selectLease(now time.Time, exclude int, v *schedule) *lease {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.initialized = true
	if v == nil {
		v = p.current
	}
	best := -1
	var total int64
	for i := range p.states {
		s := &p.states[i]
		if i == exclude || s.disabled || s.unhealthy || s.inflight >= p.endpoints[i].Capacity || now.Before(s.openUntil) || s.trial != nil {
			continue
		}
		if p.strategy == LeastInflight {
			if best == -1 || s.inflight < p.states[best].inflight {
				best = i
			}
			continue
		}
		weight := int64(v.weights[i])
		total += weight
		v.credits[i] += weight
		if best == -1 || v.credits[i] > v.credits[best] {
			best = i
		}
	}
	if best == -1 {
		return nil
	}
	s := &p.states[best]
	v.credits[best] -= total
	s.inflight++
	l := &lease{schedule: v, pool: p, index: best, generation: s.generation}
	if !s.openUntil.IsZero() {
		s.trial = l
	}
	return l
}

func (l *lease) release(result outcome, now time.Time) {
	l.once.Do(func() {
		p := l.pool
		p.mu.Lock()
		defer p.mu.Unlock()
		s := &p.states[l.index]
		s.inflight--
		// The lease owns the trial slot even if a health transition made its result stale.
		wasTrial := s.trial == l
		if wasTrial {
			s.trial = nil
		}
		if s.generation != l.generation {
			return
		}
		switch result {
		case success:
			s.failures = 0
			if wasTrial {
				s.openUntil = time.Time{}
				s.generation++
			}
		case failure:
			s.failures++
			if wasTrial || s.failures >= failureThreshold {
				s.openUntil = now.Add(cooldown)
				s.generation++
				p.resetCredits(l.index)
			}
		}
	})
}

// Probe runs until ctx is canceled and joins all endpoint workers before returning.
func (p *Pool) Probe(ctx context.Context) {
	p.probe(ctx, probePeriod, probeTimeout)
}

func (p *Pool) probe(ctx context.Context, period, timeout time.Duration) {
	var workers sync.WaitGroup
	for i, e := range p.endpoints {
		workers.Go(func() {
			ticker := time.NewTicker(period)
			defer ticker.Stop()
			for ctx.Err() == nil {
				p.mu.Lock()
				generation := p.states[i].generation
				p.mu.Unlock()

				probe, cancel := context.WithTimeout(ctx, timeout)
				err := e.Probe(probe)
				healthy := err == nil && probe.Err() == nil
				cancel()
				if ctx.Err() != nil {
					return
				}
				p.recordHealth(i, generation, healthy)
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
	}
	workers.Wait()
}

func (p *Pool) recordHealth(i int, generation uint64, healthy bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := &p.states[i]
	if generation != s.generation {
		return
	}
	s.lastProbe = time.Now()
	if s.unhealthy == healthy {
		s.unhealthy = !healthy
		s.generation++
		p.resetCredits(i)
	}
}
