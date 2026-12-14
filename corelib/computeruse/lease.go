package computeruse

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrLeaseHeld means another live provider already owns this computer's
// input channel. Only one computer-use provider may drive a host at a time:
// two drivers injecting keystrokes and clicks into the same desktop fight
// each other, and the person cannot tell which one moved the mouse.
var ErrLeaseHeld = errors.New("another computer-use provider holds this computer")

// LeaseHeartbeat is how often a holder refreshes the lease file. It is a
// var so a test can shorten it.
var LeaseHeartbeat = 30 * time.Second

// LeaseStaleAfter is how old a heartbeat may be before the lease counts as
// abandoned. The holder refreshes every LeaseHeartbeat, so an old heartbeat
// means the holder is gone: it crashed, or the process froze. Without this a
// recycled pid would keep the desktop locked forever.
const LeaseStaleAfter = 5 * time.Minute

// LeaseState is the record the lease file holds.
type LeaseState struct {
	Provider    string    `json:"provider"`
	PID         int       `json:"pid"`
	StartedAt   time.Time `json:"started_at"`
	HeartbeatAt time.Time `json:"heartbeat_at"`
}

// Lease is one process's claim on the desktop input channel.
type Lease struct {
	path     string
	provider string

	mu       sync.Mutex
	released bool
	// lost is set when another provider took the lease over. The holder
	// must not write its record back over the new one.
	lost bool
	stop chan struct{}
	once sync.Once
}

// AcquireLease claims the lease file for provider.
//
// The claim is host-wide: a second provider is refused while the holder's
// process is alive. A holder that died leaves a stale file, and the next
// caller takes it over instead of locking Computer Use out for good.
func AcquireLease(path, provider string) (*Lease, error) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return nil, errors.New("lease provider is required")
	}
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("lease path is required")
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("computer use lease directory: %w", err)
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			state := LeaseState{
				Provider:    provider,
				PID:         os.Getpid(),
				StartedAt:   time.Now(),
				HeartbeatAt: time.Now(),
			}
			_ = f.Close()
			l := &Lease{path: path, provider: provider, stop: make(chan struct{})}
			if err := l.write(state); err != nil {
				_ = os.Remove(path)
				return nil, err
			}
			go l.heartbeat()
			return l, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("computer use lease: %w", err)
		}
		state, ok := ReadLease(path)
		if ok && state.Provider == provider && state.PID == os.Getpid() {
			// The same provider in the same process already holds it.
			l := &Lease{path: path, provider: provider, stop: make(chan struct{})}
			state.HeartbeatAt = time.Now()
			if err := l.write(state); err != nil {
				return nil, err
			}
			go l.heartbeat()
			return l, nil
		}
		if ok && state.PID > 0 && processAlive(state.PID) && !leaseHeartbeatStale(state) {
			return nil, fmt.Errorf("%w: %s (pid %d)", ErrLeaseHeld, state.Provider, state.PID)
		}
		// The holder is gone, or the file is unreadable. Take it over.
		_ = os.Remove(path)
	}
	return nil, fmt.Errorf("%w: %s", ErrLeaseHeld, path)
}

// leaseHeartbeatStale reports a lease whose holder stopped refreshing it.
func leaseHeartbeatStale(state LeaseState) bool {
	if state.HeartbeatAt.IsZero() {
		return true
	}
	return time.Since(state.HeartbeatAt) > LeaseStaleAfter
}

// ReadLease reads the current holder record. The second result is false
// when there is no readable lease file.
func ReadLease(path string) (LeaseState, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return LeaseState{}, false
	}
	var state LeaseState
	if err := json.Unmarshal(raw, &state); err != nil {
		return LeaseState{}, false
	}
	if strings.TrimSpace(state.Provider) == "" {
		return LeaseState{}, false
	}
	return state, true
}

// Provider names the holder this process claimed the lease as.
func (l *Lease) Provider() string {
	if l == nil {
		return ""
	}
	return l.provider
}

// Lost reports that another provider took the lease over. The lease file
// names the real holder, and this holder must not write over it.
func (l *Lease) Lost() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lost
}

// Release gives the lease back. It is safe to call more than once.
func (l *Lease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.mu.Lock()
		l.released = true
		l.mu.Unlock()
		close(l.stop)
		state, ok := ReadLease(l.path)
		if ok && state.Provider != l.provider {
			// Someone else took it over in the meantime. Leave it alone.
			return
		}
		_ = os.Remove(l.path)
	})
}

func (l *Lease) heartbeat() {
	ticker := time.NewTicker(LeaseHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
			l.mu.Lock()
			released := l.released
			l.mu.Unlock()
			if released {
				return
			}
			state, ok := ReadLease(l.path)
			if ok && (state.Provider != l.provider || state.PID != os.Getpid()) {
				// Another provider holds the lease now. Writing our
				// record back would hide the real holder from it, and
				// both sides would think they own the desktop.
				l.mu.Lock()
				l.lost = true
				l.mu.Unlock()
				return
			}
			if !ok {
				state = LeaseState{Provider: l.provider, PID: os.Getpid(), StartedAt: time.Now()}
			}
			state.Provider = l.provider
			state.PID = os.Getpid()
			state.HeartbeatAt = time.Now()
			_ = l.write(state)
		}
	}
}

// write replaces the lease file through a temporary file so a reader never
// sees a half-written record.
func (l *Lease) write(state LeaseState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("computer use lease: %w", err)
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return fmt.Errorf("computer use lease: %w", err)
	}
	if err := os.Rename(tmp, l.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("computer use lease: %w", err)
	}
	return nil
}
