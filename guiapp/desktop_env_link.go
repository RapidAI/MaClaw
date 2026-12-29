package guiapp

import (
	"context"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// edgelinkRunner keeps the reverse tunnel up. Secrets stay in creds and are
// not logged. onChange, when set, is notified whenever the tunnel transitions
// between online and offline so the service can release stale holds after a
// disconnect grace window.
type edgelinkRunner struct {
	creds    edgelink.Credentials
	routes   map[string]string
	onChange func(up bool)
	mu       sync.Mutex
	cancel   context.CancelFunc
	up       bool
}

func newEdgelinkRunner(creds edgelink.Credentials, routes map[string]string) *edgelinkRunner {
	return &edgelinkRunner{creds: creds, routes: routes}
}

func (r *edgelinkRunner) start(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.mu.Unlock()
	go func() {
		_ = edgelink.RunLink(runCtx, r.creds, nil, r.routes, func(up bool, err error) {
			r.mu.Lock()
			prev := r.up
			r.up = up
			cb := r.onChange
			r.mu.Unlock()
			if cb != nil && prev != up {
				cb(up)
			}
			_ = err
		})
	}()
}

func (r *edgelinkRunner) stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	cancel := r.cancel
	r.cancel = nil
	r.up = false
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (r *edgelinkRunner) online() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.up
}
