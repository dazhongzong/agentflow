package routing

import (
	"context"
	"errors"
)

// CheckAvailability probes the resident worker before returning it to rotation.
// When retiring a member, require at least one other ready destination.
func (p *Pool) CheckAvailability(ctx context.Context, id string, enable bool) error {
	snap := p.Snapshot()
	for i, x := range snap.Instances {
		if (enable && x.ID == id) || (!enable && x.ID != id && x.Healthy && !x.Open && !x.HalfOpen && !x.Trial) {
			if p.endpoints[i].Probe(ctx) == nil && ctx.Err() == nil {
				return nil
			}
		}
	}
	return errors.New("no ready destination")
}

// SetAvailability gates new leases without disrupting an existing stream.
// Background probe successes cannot clear an administrative stop.
func (p *Pool) SetAvailability(id string, enabled bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, e := range p.endpoints {
		if e.ID == id {
			s := &p.states[i]
			if s.disabled == enabled {
				s.disabled = !enabled
				p.resetCredits(i)
			}
			return enabled || s.inflight == 0
		}
	}
	return false
}
