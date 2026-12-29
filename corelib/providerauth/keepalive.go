package providerauth

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"
)

const (
	KeepAliveDefaultInterval     = 2 * time.Minute
	KeepAliveDefaultInitialDelay = 10 * time.Second
	KeepAlivePerItemTimeout      = 30 * time.Second
)

var keepAliveBackoffSteps = []time.Duration{
	2 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
}

// KeepAliveTarget represents one persisted OAuth provider row eligible for
// background keep-alive refresh.
type KeepAliveTarget struct {
	Key        string
	BaseURL    string
	Credential Credential
}

type keepAliveFailure struct {
	fingerprint string
	attempts    int
	retryAt     time.Time
	permanent   bool
	lastErr     string
}

// KeepAliveRunner periodically scans managed OAuth providers and proactively
// refreshes expiring tokens with backoff and permanent-failure suppression.
type KeepAliveRunner struct {
	Name         string
	Interval     time.Duration
	InitialDelay time.Duration
	Guard        *RefreshGuard
	ListTargets  func(ctx context.Context) ([]KeepAliveTarget, error)
	Load         func(ctx context.Context, key string) (*Credential, error)
	Save         func(ctx context.Context, key string, cred Credential) error

	mu       sync.Mutex
	failures map[string]keepAliveFailure
	nowFn    func() time.Time
}

// NewKeepAliveRunner constructs a KeepAliveRunner with safe defaults.
func NewKeepAliveRunner(name string, guard *RefreshGuard) *KeepAliveRunner {
	if guard == nil {
		guard = &RefreshGuard{}
	}
	return &KeepAliveRunner{
		Name:         name,
		Interval:     KeepAliveDefaultInterval,
		InitialDelay: KeepAliveDefaultInitialDelay,
		Guard:        guard,
		failures:     map[string]keepAliveFailure{},
		nowFn:        time.Now,
	}
}

// Start runs the background keep-alive loop until ctx is cancelled.
func (r *KeepAliveRunner) Start(ctx context.Context) {
	if r == nil || r.ListTargets == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	interval := r.Interval
	if interval <= 0 {
		interval = KeepAliveDefaultInterval
	}
	initial := r.InitialDelay
	if initial <= 0 {
		initial = KeepAliveDefaultInitialDelay
	}
	go func() {
		timer := time.NewTimer(initial)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		r.SweepOnce(ctx)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.SweepOnce(ctx)
			}
		}
	}()
}

// SweepOnce runs one synchronous keep-alive pass over all targets.
func (r *KeepAliveRunner) SweepOnce(ctx context.Context) {
	if r == nil || r.ListTargets == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	targets, err := r.ListTargets(ctx)
	if err != nil || len(targets) == 0 {
		return
	}
	now := r.now()
	for _, t := range targets {
		if ctx.Err() != nil {
			return
		}
		cred := t.Credential
		if !cred.HasRefreshMaterial() {
			continue
		}
		fp := cred.RefreshFingerprint()
		if !cred.NeedsRefresh(now) {
			r.clearIfRotated(t.Key, fp)
			continue
		}
		if r.shouldSkip(t.Key, fp, now) {
			continue
		}
		reqCtx, cancel := context.WithTimeout(ctx, KeepAlivePerItemTimeout)
		loadFn := r.Load
		if loadFn == nil {
			captured := cred
			loadFn = func(context.Context, string) (*Credential, error) {
				cp := captured
				return &cp, nil
			}
		}
		_, rotated, refreshErr := r.Guard.EnsureFresh(
			reqCtx,
			t.Key,
			t.BaseURL,
			false,
			"",
			func(c context.Context) (*Credential, error) { return loadFn(c, t.Key) },
			func(c context.Context, updated Credential) error {
				if r.Save == nil {
					return nil
				}
				return r.Save(c, t.Key, updated)
			},
		)
		cancel()
		if refreshErr != nil {
			r.recordFailure(t.Key, fp, refreshErr, r.now())
			log.Printf("[%s] oauth keepalive refresh failed key=%s kind=%s: %v", r.Name, t.Key, cred.AuthKind, refreshErr)
		} else if rotated {
			r.clear(t.Key)
			log.Printf("[%s] oauth keepalive refreshed key=%s kind=%s", r.Name, t.Key, cred.AuthKind)
		}
	}
}

func (r *KeepAliveRunner) now() time.Time {
	if r.nowFn != nil {
		return r.nowFn()
	}
	return time.Now()
}

func (r *KeepAliveRunner) shouldSkip(key, fp string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.failures[key]
	if !ok {
		return false
	}
	if fp != "" && st.fingerprint != fp {
		delete(r.failures, key)
		return false
	}
	if st.permanent {
		return true
	}
	return now.Before(st.retryAt)
}

func (r *KeepAliveRunner) clearIfRotated(key, fp string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st, ok := r.failures[key]; ok && fp != "" && st.fingerprint != fp {
		delete(r.failures, key)
	}
}

func (r *KeepAliveRunner) clear(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.failures, key)
}

func (r *KeepAliveRunner) recordFailure(key, fp string, err error, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failures == nil {
		r.failures = map[string]keepAliveFailure{}
	}
	st := r.failures[key]
	if st.fingerprint != fp {
		st = keepAliveFailure{fingerprint: fp}
	}
	st.attempts++
	st.lastErr = err.Error()
	if isPermanentRefreshError(err) {
		st.permanent = true
	} else {
		idx := st.attempts - 1
		if idx >= len(keepAliveBackoffSteps) {
			idx = len(keepAliveBackoffSteps) - 1
		}
		st.retryAt = now.Add(keepAliveBackoffSteps[idx])
	}
	r.failures[key] = st
}

func isPermanentRefreshError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"invalid_grant",
		"refresh_token is empty",
		"token has been expired or revoked",
		"token revoked",
		"unauthorized_client",
		"http 401",
		"http 403",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}
