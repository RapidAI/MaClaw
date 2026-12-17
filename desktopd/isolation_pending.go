package desktopd

import (
	"context"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// preseedIsolationPending fills the pending set with every running container
// before the legacy listener can be closed by an early success. Each sweep
// path clears its own name only after the container is verified complete.
// A failed docker ps keeps the set uncertain: the legacy listener then stays
// open until a later sweep lists all three classes successfully.
func (s *Service) preseedIsolationPending(ctx context.Context) int {
	if s == nil || !s.userIsolation() {
		return 0
	}
	queries := []struct {
		filter string
		prefix string
	}{
		{"name=^maclaw-desktop-", "maclaw-desktop-"},
		{"name=^" + workspacePrefix, workspacePrefix},
		{"name=^maclaw-redroid-", "maclaw-redroid-"},
	}
	seeded := 0
	uncertain := false
	for _, q := range queries {
		out, err := s.docker(ctx, "ps", "--filter", q.filter, "--format", "{{.Names}}")
		if err != nil {
			log.Printf("[desktopd] isolation preseed %s: %v", q.filter, err)
			uncertain = true
			continue
		}
		for _, line := range strings.Split(out, "\n") {
			name := strings.TrimPrefix(strings.TrimSpace(line), "/")
			if name == "" || !strings.HasPrefix(name, q.prefix) {
				continue
			}
			s.noteIsolationPendingReason(name, true, "migrating")
			seeded++
		}
	}
	s.isolationMu.Lock()
	s.isolationPreseedUncertain = uncertain
	proxy := s.isolationProxy
	legacy := s.isolationLegacyAddr
	s.isolationMu.Unlock()
	s.syncLegacyListener(proxy, legacy)
	log.Printf("[desktopd] isolation preseed pending=%d uncertain=%t", seeded, uncertain)
	return seeded
}

// startIsolationSweep runs the sweep in the background so the HTTP API and
// /v1/health stay reachable while containers move. It is single-flight: a
// second call while one sweep is active is a no-op.
func (s *Service) startIsolationSweep(ctx context.Context) {
	if s == nil || !s.userIsolation() {
		return
	}
	s.isolationMu.Lock()
	if s.isolationSweepActive {
		s.isolationMu.Unlock()
		return
	}
	s.isolationSweepActive = true
	done := make(chan struct{})
	s.isolationSweepDone = done
	s.isolationMu.Unlock()
	go func() {
		if ctx == nil {
			ctx = context.Background()
		}
		s.sweepIsolation(ctx)
		s.isolationMu.Lock()
		s.isolationSweepActive = false
		proxy := s.isolationProxy
		legacy := s.isolationLegacyAddr
		s.isolationMu.Unlock()
		s.syncLegacyListener(proxy, legacy)
		log.Printf("[desktopd] isolation sweep done pending=%d", s.pendingCount())
		// Clear the done channel only after all cleanup is complete, then
		// close it. A waiter that reads nil after this point sees finished
		// state; a waiter on the old channel wakes on close.
		s.isolationMu.Lock()
		if s.isolationSweepDone == done {
			s.isolationSweepDone = nil
		}
		s.isolationMu.Unlock()
		close(done)
	}()
}

// WaitIsolationSweep blocks until the current background sweep finishes.
// It returns immediately when none is running.
func (s *Service) WaitIsolationSweep() {
	if s == nil {
		return
	}
	for {
		s.isolationMu.Lock()
		done := s.isolationSweepDone
		s.isolationMu.Unlock()
		if done == nil {
			return
		}
		<-done
	}
}

func (s *Service) pendingCount() int {
	if s == nil {
		return 0
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	return len(s.isolationPending)
}

func (s *Service) pendingNames() []string {
	if s == nil {
		return nil
	}
	s.isolationMu.Lock()
	defer s.isolationMu.Unlock()
	names := make([]string, 0, len(s.isolationPending))
	for name := range s.isolationPending {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// startIsolationPendingRetry runs the low-frequency pending retry worker.
// The reconciler repairs veths and firewall rules; this worker re-runs the
// full move for a name that is still pending (for example a phone whose
// proxy write failed). It is single-flight and backs off per container.
func (s *Service) startIsolationPendingRetry(ctx context.Context, interval time.Duration) {
	if s == nil || !s.userIsolation() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = 60 * time.Second
	}
	go func() {
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if s.pendingCount() > 0 {
					s.retryIsolationPending(ctx)
				}
				timer.Reset(interval)
			}
		}
	}()
}

func isolationPendingRetryDelay(attempt int) time.Duration {
	delay := 30 * time.Second
	for i := 1; i < attempt && delay < 5*time.Minute; i++ {
		delay *= 2
	}
	if delay > 5*time.Minute {
		return 5 * time.Minute
	}
	return delay
}

// retryIsolationPending runs one retry pass. Each pending name is retried
// only when its backoff expired. A successful move clears the name (and the
// listener closes through noteIsolationPending). A failure keeps the name,
// records its reason, and doubles the next delay up to five minutes.
func (s *Service) retryIsolationPending(ctx context.Context) {
	if s == nil || !s.userIsolation() {
		return
	}
	s.isolationMu.Lock()
	if s.isolationRetryActive || s.isolationSweepActive || len(s.isolationPending) == 0 {
		s.isolationMu.Unlock()
		return
	}
	s.isolationRetryActive = true
	names := make([]string, 0, len(s.isolationPending))
	for name := range s.isolationPending {
		names = append(names, name)
	}
	s.isolationMu.Unlock()
	defer func() {
		s.isolationMu.Lock()
		s.isolationRetryActive = false
		s.isolationMu.Unlock()
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	sort.Strings(names)
	for _, name := range names {
		if ctx.Err() != nil {
			return
		}
		s.isolationMu.Lock()
		next := s.isolationRetryNext[name]
		s.isolationMu.Unlock()
		// Read the clock per name: an earlier redroid wait can take minutes,
		// and a time captured before the loop would keep a due backoff skipped.
		if !next.IsZero() && time.Now().Before(next) {
			continue
		}
		ok := s.retryOneIsolationPending(ctx, name)
		s.isolationMu.Lock()
		if ok {
			delete(s.isolationRetryNext, name)
			delete(s.isolationRetryAttempt, name)
			s.isolationMu.Unlock()
			continue
		}
		if s.isolationRetryAttempt == nil {
			s.isolationRetryAttempt = map[string]int{}
		}
		if s.isolationRetryNext == nil {
			s.isolationRetryNext = map[string]time.Time{}
		}
		s.isolationRetryAttempt[name]++
		s.isolationRetryNext[name] = time.Now().Add(isolationPendingRetryDelay(s.isolationRetryAttempt[name]))
		s.isolationMu.Unlock()
	}
}

func (s *Service) retryOneIsolationPending(ctx context.Context, name string) bool {
	if !s.isolationContains(name) {
		return true
	}
	switch {
	case strings.HasPrefix(name, "maclaw-desktop-"):
		return s.retryPendingDesktop(ctx, name)
	case strings.HasPrefix(name, workspacePrefix):
		return s.retryPendingWorkspace(ctx, name)
	case strings.HasPrefix(name, "maclaw-redroid-"):
		return s.retryPendingRedroid(ctx, name)
	default:
		return false
	}
}

// isolationRowByName picks the row whose name matches exactly. The docker
// name filter is a regex over the container name; older Docker releases
// only match the "/name" form, so the retry queries use a prefix pattern and
// select the exact row here instead of relying on the "$" anchor.
func isolationRowByName(rows [][]string, name string) []string {
	for _, row := range rows {
		if len(row) > 0 && row[0] == name {
			return row
		}
	}
	return nil
}

func (s *Service) retryPendingDesktop(ctx context.Context, name string) bool {
	text, err := s.docker(ctx, "ps", "--filter", "name=^"+name, "--format", isolationDesktopPSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation pending retry %s: %v", name, err)
		return false
	}
	fields := isolationRowByName(isolationPSRows(text), name)
	if len(fields) < 7 {
		// Stopped or removed: not a running pending member.
		s.noteIsolationPending(name, false)
		return true
	}
	spec := Spec{
		TenantID: labelValue(fields[1]),
		UserID:   labelValue(fields[2]),
		Memory:   labelValue(fields[3]),
		CPUs:     labelValue(fields[4]),
		ShmSize:  labelValue(fields[5]),
		Image:    labelValue(fields[6]),
	}
	_ = s.withUserContext(ctx, spec.TenantID, spec.UserID, func() error {
		s.sweepRecreateRunningDesktop(ctx, name, spec)
		return nil
	})
	return !s.isolationContains(name)
}

func (s *Service) retryPendingWorkspace(ctx context.Context, name string) bool {
	text, err := s.docker(ctx, "ps", "--filter", "name=^"+name, "--format", isolationWorkspacePSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation pending retry %s: %v", name, err)
		return false
	}
	fields := isolationRowByName(isolationPSRows(text), name)
	if len(fields) < 4 {
		s.noteIsolationPending(name, false)
		return true
	}
	spec := Spec{
		TenantID: labelValue(fields[1]),
		UserID:   labelValue(fields[2]),
		Image:    labelValue(fields[3]),
		Memory:   desktop.DefaultMemory,
		CPUs:     desktop.DefaultCPUs,
		ShmSize:  desktop.DefaultShmSize,
	}
	_ = s.withUserContext(ctx, spec.TenantID, spec.UserID, func() error {
		if _, err := s.ensureWorkspace(ctx, spec); err != nil {
			log.Printf("[desktopd] isolation pending retry %s: %v", name, err)
			s.noteIsolationPendingReason(name, true, "recreate failed")
		}
		return nil
	})
	return !s.isolationContains(name)
}

func (s *Service) retryPendingRedroid(ctx context.Context, name string) bool {
	text, err := s.docker(ctx, "ps", "-a", "--filter", "name=^"+name, "--format", isolationRedroidPSFormat)
	if err != nil {
		log.Printf("[desktopd] isolation pending retry %s: %v", name, err)
		return false
	}
	fields := isolationRowByName(isolationPSRows(text), name)
	if len(fields) < 5 {
		s.noteIsolationPending(name, false)
		return true
	}
	state := strings.ToLower(strings.TrimSpace(fields[1]))
	if state == "removing" || state == "dead" {
		// Not a running member and not usable: keep it out of pending so the
		// legacy listener is not held open forever.
		s.noteIsolationPending(name, false)
		return true
	}
	tenant, user := labelValue(fields[2]), labelValue(fields[3])
	adbPort := labelValue(fields[4])
	var kind desktop.RedroidDeviceKind
	var orient desktop.RedroidOrientation
	if len(fields) > 5 {
		kind = desktop.RedroidDeviceKind(labelValue(fields[5]))
	}
	if len(fields) > 6 {
		orient = desktop.RedroidOrientation(labelValue(fields[6]))
	}
	bind := ""
	if parsed, err := s.publishBind(); err == nil {
		bind = parsed
	}
	_, gateway := s.isolationGateways()
	running := state == "running"
	_ = s.withUserContext(ctx, tenant, user, func() error {
		err := s.placeRunningRedroid(ctx, name, adbPort, bind, IsolationBridgeRedroid, gateway, true, running, kind, orient)
		if err != nil {
			log.Printf("[desktopd] isolation pending retry %s: %v", name, err)
		}
		return nil
	})
	return !s.isolationContains(name)
}

// ensureLinuxIsolationLocked pins a desktop or workspace veth right after
// its container is created or started. The pending set is cleared only when
// the container is on exactly the desktops bridge and the lock succeeded.
func (s *Service) ensureLinuxIsolationLocked(ctx context.Context, name string, networks []string, label string) {
	if s == nil || !s.userIsolation() || name == "" {
		return
	}
	if len(networks) > 0 && !networkExact(networks, IsolationBridgeDesktops) {
		s.noteIsolationPendingReason(name, true, "not on maclaw-desktops")
		return
	}
	if err := s.lockBridgeVethSource(ctx, name, IsolationBridgeDesktops, IsolationDevDesktops); err != nil {
		log.Printf("%s source lock %s: %v", label, name, err)
		s.noteIsolationPendingReason(name, true, "veth lock failed")
		return
	}
	s.noteIsolationPending(name, false)
}
