package plugin

import (
	"context"
	"errors"
	"log"
	"os/exec"
	"time"
)

const (
	// crashRestartLimit is the most automatic restarts allowed inside one window.
	crashRestartLimit = 3
	// crashRestartWindow bounds that count. A later crash outside the window
	// may restart again, unless a previous refusal latched the plugin.
	crashRestartWindow = 10 * time.Minute
	pluginCrashedError = "plugin crashed"
)

// watchProcess collects an unexpected sidecar exit and restarts it.
// Tests that spawn a nil command are not watched. Health failures, protocol
// kills, call timeouts, Stop, and StopAll close done before the process
// exits, so those deaths do not restart.
func (s *GoModuleSupervisor) watchProcess(lp *LivePlugin) {
	if s == nil || lp == nil || lp.cmd == nil || lp.cmd.Process == nil {
		return
	}
	lp.published = make(chan struct{})
	go func() {
		pid := lp.cmd.Process.Pid
		waitErr := lp.cmd.Wait()
		if lp.exited != nil {
			close(lp.exited)
		}
		notePluginPhase(pluginLog{root: lp.Root, scope: lp.scope, name: lp.Name}, "exit", "exited", 0, pid, exitCodeOf(waitErr))
		select {
		case <-lp.done:
			return
		default:
		}
		select {
		case <-lp.done:
			return
		case <-lp.published:
			s.onProcessExit(lp)
		}
	}()
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func (s *GoModuleSupervisor) markPublished(lp *LivePlugin) {
	if lp == nil || lp.published == nil {
		return
	}
	close(lp.published)
}

// onProcessExit restarts a sidecar that exited while the host still held it.
// The fourth crash inside the window stays unhealthy until Ensure or Rebuild.
func (s *GoModuleSupervisor) onProcessExit(lp *LivePlugin) {
	if s == nil || lp == nil {
		return
	}
	s.mu.Lock()
	if stopped(lp) || s.live[lp.Name] != lp || s.suppress[lp.Name] || s.crashHold[lp.Name] {
		s.mu.Unlock()
		return
	}
	delete(s.live, lp.Name)
	allow := s.takeCrashRestartLocked(lp.Name)
	root := lp.Root
	scope := lp.scope
	port := lp.UIPort
	s.mu.Unlock()
	if lp.kill != nil {
		lp.kill()
	}
	if !allow {
		s.holdCrashed(root, lp.Name, scope)
		return
	}
	log.Printf("WARN: go_module %q crashed; restarting", lp.Name)
	// The dead page comes down before the new process is published.
	// A plugin without a port does not notify. The new process delivers
	// its own port after it is live.
	if port >= 1 && port <= 65535 {
		s.dropUIPreview(lp.Name, scope)
	}
	if _, err := s.ensure(context.Background(), root, scope, false, false); err != nil {
		s.notifyLifecycle(lp.Name)
	}
}

func stopped(lp *LivePlugin) bool {
	if lp == nil || lp.done == nil {
		return false
	}
	select {
	case <-lp.done:
		return true
	default:
		return false
	}
}

func (s *GoModuleSupervisor) holdCrashed(root, name, scope string) {
	st, _ := ReadModuleState(root)
	st.Enabled = true
	st.Status = StatusUnhealthy
	st.LastError = pluginCrashedError
	_ = WriteModuleState(root, st)
	log.Printf("WARN: go_module %q stayed unhealthy after %d crashes in %s", name, crashRestartLimit, crashRestartWindow)
	s.dropUIPreview(name, scope)
	s.notifyLifecycle(name)
}

// takeCrashRestartLocked records one automatic restart.
// Three restarts inside 10 minutes are allowed. The next crash latches
// unhealthy until the user enables or rebuilds the plugin. Crashes older
// than the window do not count, and a latch does not expire on its own.
func (s *GoModuleSupervisor) takeCrashRestartLocked(name string) bool {
	if s.crashHold[name] {
		return false
	}
	now := s.clockNow()
	cutoff := now.Add(-crashRestartWindow)
	kept := make([]time.Time, 0, len(s.crashes[name]))
	for _, ts := range s.crashes[name] {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= crashRestartLimit {
		if s.crashHold == nil {
			s.crashHold = map[string]bool{}
		}
		s.crashHold[name] = true
		s.crashes[name] = kept
		return false
	}
	if s.crashes == nil {
		s.crashes = map[string][]time.Time{}
	}
	s.crashes[name] = append(kept, now)
	return true
}

func (s *GoModuleSupervisor) clockNow() time.Time {
	if s != nil && s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

func (s *GoModuleSupervisor) clearCrashRecovery(name string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.crashes, name)
	delete(s.crashHold, name)
	delete(s.suppress, name)
}

func (s *GoModuleSupervisor) restartSuppressed(name string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.suppress[name]
}

func (s *GoModuleSupervisor) noteSuppressLocked(name string) {
	if s == nil || name == "" {
		return
	}
	if s.suppress == nil {
		s.suppress = map[string]bool{}
	}
	s.suppress[name] = true
}
