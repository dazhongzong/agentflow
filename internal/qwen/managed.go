package qwen

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/dazhongzong/agentflow/internal/routing"
)

// Managed publishes only warmed workers. Streams remain bound to their
// original process, even if it dies before reporting usage.
type Managed struct {
	current atomic.Pointer[Resident]
	cancel  context.CancelFunc
	done    chan struct{}
}

func (p *Provider) Manage(parent context.Context, id string, log *slog.Logger) (*Managed, error) {
	return p.manage(parent, id, log, p.cuda)
}

// ManageWarm keeps a prewarmed worker even while the router has disabled it.
// Replacement workers must pass the same local inference check before PingContext succeeds.
func (p *Provider) ManageWarm(parent context.Context, id string, log *slog.Logger) (*Managed, error) {
	return p.manage(parent, id, log, true)
}

func (p *Provider) manage(parent context.Context, id string, log *slog.Logger, warm bool) (*Managed, error) {
	ctx, cancel := context.WithCancel(parent)
	m := &Managed{cancel: cancel, done: make(chan struct{})}
	start := func() (*Resident, error) {
		life, stop := context.WithCancel(ctx)
		timer := time.AfterFunc(2*time.Minute, stop)
		w, err := p.Start(life)
		if err == nil && warm {
			_, err = w.Complete(life, model.CompletionRequest{Model: id, Messages: []model.Message{{Role: "user", Content: "Hi"}}})
		}
		if !timer.Stop() && err == nil {
			err = context.DeadlineExceeded
		}
		if err != nil {
			stop()
			if w != nil {
				w.Close()
			}
			return nil, err
		}
		go func() { <-w.exited; stop() }()
		return w, nil
	}
	worker, err := start()
	if err != nil {
		cancel()
		return nil, err
	}
	m.current.Store(worker)
	go func() {
		defer close(m.done)
		for {
			<-worker.exited
			m.current.Store(nil)
			worker.Close()
			if ctx.Err() != nil {
				return
			}
			log.Warn("Qwen worker exited; recovering without replay", "model", id)
			for delay := time.Second; ; delay = min(delay*2, 30*time.Second) {
				select {
				case <-ctx.Done():
					return
				case <-time.After(delay):
				}
				next, err := start()
				if err != nil {
					log.Warn("Qwen restart failed", "model", id)
					continue
				}
				worker = next
				m.current.Store(worker)
				log.Info("Qwen worker ready", "model", id)
				break
			}
		}
	}()
	return m, nil
}

func (m *Managed) Close() { m.cancel(); <-m.done }
func (m *Managed) PingContext(ctx context.Context) error {
	w := m.current.Load()
	if w == nil {
		return routing.ErrUnavailable
	}
	return w.Probe(ctx)
}
func (m *Managed) OpenStream(ctx context.Context, r model.CompletionRequest) (model.Stream, error) {
	w := m.current.Load()
	if w == nil {
		return nil, routing.ErrUnavailable
	}
	return w.OpenStream(ctx, r)
}
func (m *Managed) Complete(ctx context.Context, r model.CompletionRequest) (model.CompletionResponse, error) {
	return complete(ctx, m, r)
}

// Status never starts or probes a process. A cold provider has no persistent
// worker whose health can be asserted between calls.
func (p *Provider) Status() (string, int) { return "cold", len(p.slot) }

func (m *Managed) Status() (string, int) {
	w := m.current.Load()
	if w == nil || w.closed.Load() {
		return "recovering", 0
	}
	if w.busy.Load() {
		return "ready", 1
	}
	return "ready", 0
}
