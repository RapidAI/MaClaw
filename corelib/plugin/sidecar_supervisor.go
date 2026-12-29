package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

var protoSeq atomic.Uint64

// nextProtoID is unique per process. UnixNano can repeat for concurrent
// callers, and a repeated id kills the whole session.
func nextProtoID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), protoSeq.Add(1))
}

// LivePlugin is one running sidecar. It is not registered in tool.Registry.
// Hooks is the manifest subscription list. Observer events go only to a
// healthy plugin that named that event.
type LivePlugin struct {
	Name     string
	Root     string
	Tools    []ToolInfo
	Commands []CommandInfo
	Hooks    []string
	// UIPort is written by the protocol read loop and read by LiveProcess.
	// Both sides use the supervisor mutex.
	UIPort      int
	toolTimeout time.Duration
	Grants      []string
	Session     *Session
	cmd         *exec.Cmd
	kill        func()
	done        chan struct{}
	// exited closes after cmd.Wait returns so a caller replacing or removing
	// the tree can wait for the executable lock to be released.
	exited chan struct{}
	// scope is the install scope used to restart this root after a crash.
	scope string
	// published closes after the plugin is in the live map. The exit watcher
	// waits for it so a crash during list_tools is not restarted.
	published chan struct{}
	// stopReason is written under s.mu before done is closed.
	stopReason string

	progressMu sync.Mutex
	progress   map[string]func(text string, percent int)
}

// GoModuleSupervisor starts go_module sidecars. It never calls plugin.Bootstrap.
type GoModuleSupervisor struct {
	mu    sync.Mutex
	live  map[string]*LivePlugin
	trust *TrustStore
	// HostBuild is the GUI monotonic build number. Zero skips the min_host check.
	HostBuild int
	runner    GoRunner
	spawn     func(ctx context.Context, bin, dir string, env []string) (*exec.Cmd, io.WriteCloser, io.ReadCloser, error)
	// crashes records automatic restart times. crashHold latches after the
	// window limit until the user enables or rebuilds. suppress blocks a
	// restart that would undo Stop.
	crashes   map[string][]time.Time
	crashHold map[string]bool
	suppress  map[string]bool
	clock     func() time.Time
	// syncMu serializes project switches. projectRoot is the install root
	// of the one project currently loaded, not a scan of every project.
	syncMu      sync.Mutex
	projectSet  bool
	projectRoot string
	// uiPortNotify reloads the preview. A positive port is a loopback mount.
	// Port 0 means the page is gone. It is not called with s.mu held.
	uiPortNotify func(name, scope string, port int)
	hostServices HostServiceCallbacks
}

// NewGoModuleSupervisor builds a supervisor. trust may be nil for hash-only decisions.
func NewGoModuleSupervisor(trust *TrustStore) *GoModuleSupervisor {
	return &GoModuleSupervisor{
		live:  map[string]*LivePlugin{},
		trust: trust,
	}
}

// SetGoRunner replaces the toolchain. Tests use this to avoid a real go build.
func (s *GoModuleSupervisor) SetGoRunner(r GoRunner) {
	s.mu.Lock()
	s.runner = r
	s.mu.Unlock()
}

func (s *GoModuleSupervisor) goRunner() GoRunner {
	s.mu.Lock()
	r := s.runner
	s.mu.Unlock()
	return r
}

// Running reports whether a plugin process is tracked.
func (s *GoModuleSupervisor) Running(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.live[name]
	return ok
}

// LiveTool is one tool a running sidecar listed, in plugin-id order.
type LiveTool struct {
	PluginID string
	Tool     ToolInfo
}

// LiveTools lists every tool on every running sidecar. Plugin ids are sorted
// so a catalog rebuild does not reshuffle the model prompt.
func (s *GoModuleSupervisor) LiveTools() []LiveTool {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.live))
	for name := range s.live {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]LiveTool, 0)
	for _, name := range names {
		lp := s.live[name]
		if lp == nil {
			continue
		}
		for _, tool := range lp.Tools {
			out = append(out, LiveTool{PluginID: name, Tool: tool})
		}
	}
	return out
}

// Tools returns the last list_tools result for a running plugin.
func (s *GoModuleSupervisor) Tools(name string) []ToolInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	lp := s.live[name]
	if lp == nil {
		return nil
	}
	return append([]ToolInfo(nil), lp.Tools...)
}

// stopLiveForReplace removes and stops a live sidecar before a rebuild
// replaces its binary. Waiting for exit releases the executable lock on
// Windows so the compile does not fail with a sharing violation.
func (s *GoModuleSupervisor) stopLiveForReplace(name string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	lp := s.live[name]
	if lp != nil {
		delete(s.live, name)
	}
	s.mu.Unlock()
	if lp == nil {
		return
	}
	notePluginStop(lp)
	if lp.kill != nil {
		lp.kill()
	}
	s.dropUIPreview(lp.Name, lp.scope)
	s.waitExited(lp, 3*time.Second)
}

// Stop kills one sidecar by plugin name. It does not delete the install directory.
func (s *GoModuleSupervisor) Stop(name string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	lp := s.live[name]
	delete(s.live, name)
	s.noteSuppressLocked(name)
	s.mu.Unlock()
	notePluginStop(lp)
	if lp != nil && lp.kill != nil {
		lp.kill()
	}
	if lp != nil {
		s.dropUIPreview(lp.Name, lp.scope)
		s.notifyLifecycle(lp.Name)
	}
}

// StopScoped kills one sidecar only when it belongs to scope. A project
// plugin shadowing a same-named user plugin must not be stopped when the
// hidden user row is disabled or removed.
func (s *GoModuleSupervisor) StopScoped(name, scope string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	lp := s.live[name]
	if lp != nil && strings.TrimSpace(scope) != "" && lp.scope != scope {
		s.mu.Unlock()
		return
	}
	if lp != nil {
		delete(s.live, name)
		s.noteSuppressLocked(name)
	}
	s.mu.Unlock()
	if lp == nil {
		return
	}
	notePluginStop(lp)
	if lp.kill != nil {
		lp.kill()
	}
	s.dropUIPreview(lp.Name, lp.scope)
	s.notifyLifecycle(lp.Name)
	s.waitExited(lp, 3*time.Second)
}

func (s *GoModuleSupervisor) waitExited(lp *LivePlugin, timeout time.Duration) {
	if lp == nil || lp.exited == nil {
		return
	}
	select {
	case <-lp.exited:
	case <-time.After(timeout):
	}
}

// SetUIPort records a loopback port from an accepted ui_ready.
// A port outside 1..65535 is ignored. A stopped plugin is not in the map.
func (s *GoModuleSupervisor) SetUIPort(name string, port int) {
	if s == nil || port < 1 || port > 65535 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if lp := s.live[name]; lp != nil {
		lp.UIPort = port
	}
}

// SetUIPortNotify registers the preview refresh. A nil function disables it.
// The callback receives the mounted port, or 0 when that page should drop.
func (s *GoModuleSupervisor) SetUIPortNotify(fn func(name, scope string, port int)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.uiPortNotify = fn
	s.mu.Unlock()
}

// noteUIPort stores the port on the process that announced it.
// SetUIPort writes whoever is already in the live map. During startup that
// is still the previous process, so a new sidecar must not use it.
// A port that arrives before publish is delivered by ensure once this
// process is the live one. Crash restart has no other preview event.
func (s *GoModuleSupervisor) noteUIPort(lp *LivePlugin, port int) {
	if s == nil || lp == nil || port < 1 || port > 65535 {
		return
	}
	s.mu.Lock()
	if lp.UIPort == port {
		s.mu.Unlock()
		return
	}
	lp.UIPort = port
	live := s.live[lp.Name] == lp
	s.mu.Unlock()
	if live {
		s.deliverUIPort(lp, port)
	}
}

// deliverUIPort runs the preview callback when port is still this live
// process's port. The check drops a stale notify after a newer ui_ready.
func (s *GoModuleSupervisor) deliverUIPort(lp *LivePlugin, port int) {
	if s == nil || lp == nil || port < 1 || port > 65535 {
		return
	}
	s.mu.Lock()
	fn := s.uiPortNotify
	match := s.live[lp.Name] == lp && lp.UIPort == port
	name, scope := lp.Name, lp.scope
	s.mu.Unlock()
	if match && fn != nil {
		fn(name, scope, port)
	}
}

// retireUnhealthy stops lp. This pointer is the process that failed, so it is
// killed even when a replacement already owns the name. Only the process that
// is still live leaves the running set, records unhealthy, and drops its page.
func (s *GoModuleSupervisor) retireUnhealthy(lp *LivePlugin, reason string) {
	if s == nil || lp == nil {
		return
	}
	s.mu.Lock()
	lp.stopReason = reason
	owned := s.live[lp.Name] == lp
	if owned {
		delete(s.live, lp.Name)
		// Record the state while still holding the lock so a caller that
		// observes Running()==false also reads the final state.
		st, _ := ReadModuleState(lp.Root)
		st.Enabled = true
		st.Status = StatusUnhealthy
		st.LastError = reason
		_ = WriteModuleState(lp.Root, st)
	}
	// Close done before releasing the lock. ensure checks the same
	// condition under this lock, so it cannot publish a process that
	// this call has already decided to stop.
	if lp.kill != nil {
		lp.kill()
	}
	s.mu.Unlock()
	if !owned {
		return
	}
	s.dropUIPreview(lp.Name, lp.scope)
	s.notifyLifecycle(lp.Name)
}

// dropUIPreview tells the host to reload and drop the mounted page.
func (s *GoModuleSupervisor) dropUIPreview(name, scope string) {
	if s == nil || name == "" {
		return
	}
	s.mu.Lock()
	fn := s.uiPortNotify
	s.mu.Unlock()
	if fn != nil {
		fn(name, scope, 0)
	}
}

// LiveProcess reports a running sidecar. ok is false when the name is not live.
func (s *GoModuleSupervisor) LiveProcess(name string) (pid int, toolCount int, uiPort int, ok bool) {
	if s == nil {
		return 0, 0, 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lp := s.live[name]
	if lp == nil {
		return 0, 0, 0, false
	}
	if lp.cmd != nil && lp.cmd.Process != nil {
		pid = lp.cmd.Process.Pid
	}
	return pid, len(lp.Tools), lp.UIPort, true
}

// StopScope kills live sidecars of one scope. The other scope keeps running.
// An empty scope does nothing, so a project switch cannot wipe user plugins.
// The returned plugins were removed from the live map. SyncInstalled uses
// that list to refresh again after the new project has started.
func (s *GoModuleSupervisor) StopScope(scope string) []*LivePlugin {
	if s == nil {
		return nil
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return nil
	}
	s.mu.Lock()
	stopped := make([]*LivePlugin, 0)
	for name, lp := range s.live {
		if lp == nil || lp.scope != scope {
			continue
		}
		stopped = append(stopped, lp)
		delete(s.live, name)
		s.noteSuppressLocked(name)
	}
	s.mu.Unlock()
	for _, lp := range stopped {
		notePluginStop(lp)
		if lp.kill != nil {
			lp.kill()
		}
		// The exit watcher sees suppress and does not drop the page.
		s.dropUIPreview(lp.Name, lp.scope)
		s.notifyLifecycle(lp.Name)
	}
	return stopped
}

// SyncInstalled loads enabled, trusted plugins for the user root and at most
// one project root. A repeat with the same project root does not restart.
// Switching projects stops the previous project sidecars and leaves a live
// user sidecar in place. A user plugin shadowed by the current project is
// not started. Other project directories are not scanned.
func (s *GoModuleSupervisor) SyncInstalled(ctx context.Context, userRoot, projectRoot string) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot != "" {
		projectRoot = filepath.Clean(projectRoot)
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.projectSet && s.projectRoot == projectRoot {
		return
	}
	s.projectSet = true
	s.projectRoot = projectRoot
	stopped := s.StopScope(string(ScopeProject))
	for _, row := range ScanInstalled(userRoot, projectRoot, s.trust) {
		if row.Shadowed || !row.Enabled {
			continue
		}
		if row.Scope == string(ScopeUser) {
			if _, _, _, ok := s.LiveProcess(row.Name); ok {
				continue
			}
		}
		_, _ = s.Ensure(ctx, row.Root, row.Scope)
	}
	// Those drops ran before the plugins above were started. A list read
	// in that gap would stick: a plugin with no page never notifies again.
	if len(stopped) > 0 {
		s.dropUIPreview(stopped[0].Name, stopped[0].scope)
	}
}

// ReleaseInstalled stops every sidecar and forgets which project was loaded.
// The next SyncInstalled follows the hash rule again. Install directories
// stay on disk. Skill and MCP plugins are not touched.
func (s *GoModuleSupervisor) ReleaseInstalled() {
	if s == nil {
		return
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.projectSet = false
	s.projectRoot = ""
	s.mu.Lock()
	type liveRef struct{ name, scope string }
	refs := make([]liveRef, 0, len(s.live))
	for _, lp := range s.live {
		if lp != nil {
			refs = append(refs, liveRef{name: lp.Name, scope: lp.scope})
		}
	}
	s.mu.Unlock()
	s.StopAll()
	// ReleaseInstalled is a feature-level stop: clear every mounted preview.
	for _, ref := range refs {
		s.dropUIPreview(ref.name, ref.scope)
	}
}

// StopAll kills every sidecar. It does not touch skill or MCP plugins.
func (s *GoModuleSupervisor) StopAll() {
	s.mu.Lock()
	all := make([]*LivePlugin, 0, len(s.live))
	for name, lp := range s.live {
		all = append(all, lp)
		s.noteSuppressLocked(name)
	}
	s.live = map[string]*LivePlugin{}
	s.mu.Unlock()
	for _, lp := range all {
		notePluginStop(lp)
		if lp.kill != nil {
			lp.kill()
		}
		s.notifyLifecycle(lp.Name)
	}
}

// EnsureResult is the startup outcome for one install directory.
type EnsureResult struct {
	Status string
	Tools  []ToolInfo
	Action string
}

// Ensure starts or compiles one install root.
// When the source hash and binary hash still match, go build is not called.
func (s *GoModuleSupervisor) Ensure(ctx context.Context, root, scope string) (EnsureResult, error) {
	return s.ensure(ctx, root, scope, false, true)
}

// Rebuild forces a compile even when the source hash is unchanged.
// Install and upgrade call this.
func (s *GoModuleSupervisor) Rebuild(ctx context.Context, root, scope string) (EnsureResult, error) {
	return s.ensure(ctx, root, scope, true, true)
}

func (s *GoModuleSupervisor) ensure(ctx context.Context, root, scope string, force, resetCrashes bool) (EnsureResult, error) {
	man, err := ParseManifestFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		return EnsureResult{Status: StatusBuildFailed}, err
	}
	if man.Type != PluginTypeGoModule {
		return EnsureResult{Status: StatusBuildFailed}, fmt.Errorf("not a go_module")
	}
	if resetCrashes {
		s.clearCrashRecovery(man.Name)
	} else if s.restartSuppressed(man.Name) {
		return EnsureResult{Status: StatusUnhealthy}, nil
	}
	st, _ := ReadModuleState(root)
	if err := RejectUnresolvedSettings(man.Settings); err != nil {
		// Keep install channel, approved permissions, and the enabled bit.
		// Replacing the whole state would erase catalog metadata and enable
		// a plugin the person had disabled.
		st.Status = StatusBuildFailed
		st.LastError = err.Error()
		_ = WriteModuleState(root, st)
		return EnsureResult{Status: StatusBuildFailed}, err
	}
	hash, err := SourceSHA256(root)
	if err != nil {
		return EnsureResult{}, err
	}
	if !st.Enabled {
		st.Status = StatusDisabled
		_ = WriteModuleState(root, st)
		return EnsureResult{Status: StatusDisabled, Action: StatusDisabled}, nil
	}
	trusted := ""
	if s.trust != nil && s.trust.GoModuleTrusted(scope, man.Name, hash) {
		trusted = hash
	}
	rec, _ := ReadBuildRecord(root)
	bin := filepath.Join(root, "bin", SidecarBinaryName())
	binHash := ""
	binExists := false
	if sum, err := FileSHA256(bin); err == nil {
		binExists = true
		binHash = sum
	}
	action := DecideLaunch(LaunchInput{
		Enabled:      true,
		TrustedHash:  trusted,
		SourceHash:   hash,
		Record:       rec,
		BinaryExists: binExists,
		BinaryHash:   binHash,
		ForceCompile: force,
	})
	if action == StatusUntrusted {
		st.Status = StatusUntrusted
		_ = WriteModuleState(root, st)
		notePluginPhase(pluginLog{root: root, scope: scope, name: man.Name}, "trust", StatusUntrusted, 0, 0, 0)
		return EnsureResult{Status: StatusUntrusted, Action: action}, nil
	}
	notePluginPhase(pluginLog{root: root, scope: scope, name: man.Name}, "trust", "ok", 0, 0, 0)
	if action == ActionCompile {
		// A running sidecar holds bin/plugin(.exe) open on Windows. Stop it
		// and wait for exit before Compile renames the executable aside.
		s.stopLiveForReplace(man.Name)
		st.Status = StatusCompiling
		_ = WriteModuleState(root, st)
		_, err := Compile(ctx, CompileOptions{
			Root:      root,
			Spec:      man.GoModule,
			SDKAPI:    man.SDKAPI,
			Runner:    s.goRunner(),
			HostBuild: s.HostBuild,
			MinHost:   man.MinHostBuild,
			Platforms: man.Platforms,
			Scope:     scope,
			Name:      man.Name,
		})
		if err != nil {
			st.Status = statusFromCompileError(err)
			st.LastError = err.Error()
			_ = WriteModuleState(root, st)
			return EnsureResult{Status: st.Status, Action: ActionCompile}, err
		}
	}
	if action != ActionCompile {
		s.stopLiveForReplace(man.Name)
	}
	lp, err := s.spawnBinary(ctx, root, scope, man)
	if err != nil {
		st.Status = StatusUnhealthy
		st.LastError = err.Error()
		_ = WriteModuleState(root, st)
		s.dropUIPreview(man.Name, scope)
		return EnsureResult{Status: StatusUnhealthy}, err
	}
	st.Status = StatusRunning
	st.LastError = ""
	st.TrustedSourceSHA256 = hash
	_ = WriteModuleState(root, st)
	if s.trust != nil {
		lp.Grants = s.trust.AdvancedGrants(scope, man.Name, hash)
	}
	s.mu.Lock()
	// retireUnhealthy takes this lock before it closes done, so a protocol
	// death cannot land between this check and the insert.
	if stopped(lp) {
		reason := lp.stopReason
		s.mu.Unlock()
		if strings.TrimSpace(reason) == "" {
			reason = "plugin stopped before it was ready"
		}
		st.Status = StatusUnhealthy
		st.LastError = reason
		_ = WriteModuleState(root, st)
		s.dropUIPreview(man.Name, scope)
		return EnsureResult{Status: StatusUnhealthy}, errors.New(reason)
	}
	if old := s.live[man.Name]; old != nil && old.kill != nil {
		old.kill()
	}
	s.live[man.Name] = lp
	port := lp.UIPort
	s.mu.Unlock()
	s.markPublished(lp)
	// ui_ready is handled before list_tools returns, so the port is already
	// stored and this process was not live yet. Deliver it after publish.
	s.deliverUIPort(lp, port)
	s.notifyLifecycle(man.Name)
	return EnsureResult{Status: StatusRunning, Tools: lp.Tools, Action: action}, nil
}

func statusFromCompileError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "toolchain_missing"):
		return StatusToolchainMissing
	case strings.Contains(msg, "unsupported_platform"):
		return StatusUnsupportedPlatform
	case strings.Contains(msg, "host_too_old"):
		return StatusHostTooOld
	default:
		return StatusBuildFailed
	}
}

// RejectUnresolvedSettings fails closed when a go_module setting still
// contains an unsubstituted ${VAR}. Other plugin types keep the old
// ResolveEnvVars behavior.
func RejectUnresolvedSettings(settings map[string]interface{}) error {
	var walk func(any) error
	walk = func(v any) error {
		switch val := v.(type) {
		case string:
			if strings.Contains(val, "${") {
				return fmt.Errorf("build_failed: unresolved setting %q", val)
			}
		case map[string]interface{}:
			for _, child := range val {
				if err := walk(child); err != nil {
					return err
				}
			}
		case []interface{}:
			for _, child := range val {
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(settings)
}

func (s *GoModuleSupervisor) spawnBinary(ctx context.Context, root, scope string, man *PluginManifest) (*LivePlugin, error) {
	bin := filepath.Join(root, "bin", SidecarBinaryName())
	var cmd *exec.Cmd
	var stdin io.WriteCloser
	var stdout io.ReadCloser
	var stderr io.ReadCloser
	var err error
	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	effectiveSettings, _ := ResolveEffectiveSettings(root, man)
	env := runtimeEnvWithSettings(man, dataDir, effectiveSettings)
	if s.spawn != nil {
		cmd, stdin, stdout, err = s.spawn(ctx, bin, dataDir, env)
	} else {
		// Sidecar lifetime is managed by lp.kill(), not the startup ctx.
		cmd = exec.Command(bin)
		cmd.Dir = dataDir
		cmd.Env = env
		coretool.PrepareCommandForTreeKill(cmd)
		cmd.Cancel = func() error {
			coretool.TerminateCommandTree(cmd)
			return nil
		}
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdout, err = cmd.StdoutPipe()
		if err != nil {
			_ = stdin.Close()
			return nil, err
		}
		stderr, err = cmd.StderrPipe()
		if err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, err
		}
		if err = cmd.Start(); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			_ = stderr.Close()
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	timeoutSec := 0
	if man != nil && man.GoModule != nil {
		timeoutSec = man.GoModule.ToolTimeoutSec
	}
	lp := &LivePlugin{
		Name:        man.Name,
		Root:        root,
		scope:       scope,
		cmd:         cmd,
		exited:      make(chan struct{}),
		toolTimeout: CallToolTimeout(timeoutSec),
		progress:    map[string]func(text string, percent int){},
	}
	if cmd == nil || cmd.Process == nil {
		// A test seam may not start a real process; nothing will ever wait on it.
		close(lp.exited)
	}
	if man != nil && man.GoModule != nil {
		lp.Hooks = append([]string(nil), man.GoModule.Hooks...)
	}
	lp.done = make(chan struct{})
	var stopOnce sync.Once
	lp.kill = func() {
		stopOnce.Do(func() {
			close(lp.done)
			if cmd != nil && cmd.Process != nil {
				// Stop the whole tree, not just the direct child. A helper
				// process left behind keeps files locked and can survive stop.
				coretool.TerminateCommandTree(cmd)
			}
		})
	}
	s.watchProcess(lp)
	plog := pluginLog{root: root, scope: scope, name: man.Name}
	if cmd != nil && cmd.Process != nil {
		notePluginPhase(plog, "start", "running", 0, cmd.Process.Pid, 0)
	}
	if stderr != nil {
		go copyPluginStderr(plog, stderr)
	}
	// A protocol failure is not a crash. retire closes done before the process
	// dies, so the exit watcher does not restart it. Stdout EOF uses an empty
	// reason and does not run this callback. A published process also leaves
	// the live map, so its tools and page are not kept.
	lp.Session = NewSession(stdout, stdin, func(reason string) {
		plog.protocol(reason)
		s.retireUnhealthy(lp, reason)
	}, func(port int) {
		s.noteUIPort(lp, port)
	}, func(reason string) {
		// A refused ui_ready is a protocol error. The tool process keeps running.
		plog.protocol(reason)
	})
	lp.Session.SetHostCallHandler(func(_ context.Context, req ProtocolMessage) ProtocolMessage {
		return s.handleHostCall(lp, req)
	})
	lp.Session.SetProgressHandler(func(callID, text string, percent int) {
		lp.progressMu.Lock()
		cb := lp.progress[callID]
		lp.progressMu.Unlock()
		if cb != nil {
			cb(text, percent)
		}
	})
	listCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := lp.Session.Request(listCtx, ProtocolMessage{ID: "list-1", Method: "list_tools"})
	if err != nil || !resp.OK {
		lp.kill()
		s.waitExited(lp, 3*time.Second)
		if err == nil {
			err = fmt.Errorf("list_tools not ok")
		}
		return nil, err
	}
	lp.Tools = resp.Tools
	lp.Commands = resp.Commands
	pid := 0
	if cmd != nil && cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	notePluginPhase(plog, "ready", "running", 0, pid, 0)
	go s.healthLoop(lp)
	return lp, nil
}

func (s *GoModuleSupervisor) healthLoop(lp *LivePlugin) {
	ticker := time.NewTicker(healthEvery)
	defer ticker.Stop()
	misses := 0
	for {
		select {
		case <-lp.done:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), healthWait)
			resp, err := lp.Session.Request(ctx, ProtocolMessage{
				ID:     nextProtoID("health"),
				Method: "health",
			})
			cancel()
			if err != nil || !resp.OK || resp.Status != "healthy" {
				misses++
				if misses >= maxHealthMisses {
					// Health failure stops the process. It is not a crash, and
					// kill closes done before the process exits so it is not restarted.
					// This is the only health log line. Successful checks stay quiet.
					pluginLog{root: lp.Root, scope: lp.scope, name: lp.Name}.protocol("health failed")
					s.retireUnhealthy(lp, "health failed")
					return
				}
				continue
			}
			misses = 0
		}
	}
}

// CallTool sends call_tool. A parsed ok:false is returned as a finished message, not an error,
// so the caller can record plugin_tool_error instead of an unknown in-flight call.
func (s *GoModuleSupervisor) CallTool(ctx context.Context, name, tool string, args map[string]any) (ProtocolMessage, error) {
	return s.CallToolWithOptions(ctx, name, tool, args, CallToolOptions{})
}

// CallToolWithOptions sends call_tool with optional session metadata, live progress callback,
// and cooperative cancel_call on caller cancellation.
func (s *GoModuleSupervisor) CallToolWithOptions(ctx context.Context, name, tool string, args map[string]any, opt CallToolOptions) (ProtocolMessage, error) {
	s.mu.Lock()
	lp := s.live[name]
	s.mu.Unlock()
	if lp == nil || lp.Session == nil {
		return ProtocolMessage{}, fmt.Errorf("plugin %s is not running", name)
	}
	id := nextProtoID("call")
	if opt.OnProgress != nil {
		lp.progressMu.Lock()
		if lp.progress == nil {
			lp.progress = map[string]func(text string, percent int){}
		}
		lp.progress[id] = opt.OnProgress
		lp.progressMu.Unlock()
		defer func() {
			lp.progressMu.Lock()
			delete(lp.progress, id)
			lp.progressMu.Unlock()
		}()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx := ctx
	var cancel context.CancelFunc
	if lp.toolTimeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, lp.toolTimeout)
		defer cancel()
	}
	started := time.Now()
	resp, err := lp.Session.Request(callCtx, ProtocolMessage{
		ID:        id,
		Method:    "call_tool",
		Name:      tool,
		Args:      args,
		SessionID: opt.SessionID,
		Workspace: opt.Workspace,
	})
	status := "ok"
	if err != nil {
		status = "error"
		if errors.Is(err, context.Canceled) {
			status = "canceled"
			// Cooperative cancel keeps the sidecar healthy and running.
			cancelCtx, cancelDone := context.WithTimeout(context.Background(), 500*time.Millisecond)
			_, _ = lp.Session.Request(cancelCtx, ProtocolMessage{ID: nextProtoID("cancel"), Method: "cancel_call", CallID: id})
			cancelDone()
		} else if errors.Is(err, context.DeadlineExceeded) {
			status = "timeout"
			cancelCtx, cancelDone := context.WithTimeout(context.Background(), 300*time.Millisecond)
			_, _ = lp.Session.Request(cancelCtx, ProtocolMessage{ID: nextProtoID("cancel"), Method: "cancel_call", CallID: id})
			cancelDone()
			// A call timeout retires the hung sidecar. It does not count as a crash.
			s.retireUnhealthy(lp, callTimedOutError)
		}
	} else if !resp.OK {
		status = "error"
	}
	// phase=call records the outcome only. Arguments and result text stay out of the log.
	notePluginPhase(pluginLog{root: lp.Root, scope: lp.scope, name: lp.Name}, "call", status, time.Since(started).Milliseconds(), 0, 0)
	if err != nil {
		return ProtocolMessage{}, err
	}
	resp.Text = clipToolText(resp.Text)
	resp.Error = clipToolError(resp.Error)
	return resp, nil
}

// HookEvent sends an observer event. Mutation fields on the response are ignored.
// The returned bool is true when a mutation was discarded.
func (s *GoModuleSupervisor) HookEvent(ctx context.Context, name string, ev HookEvent) (bool, error) {
	s.mu.Lock()
	lp := s.live[name]
	s.mu.Unlock()
	if lp == nil || lp.Session == nil {
		return false, fmt.Errorf("plugin %s is not running", name)
	}
	hookCtx, cancel := context.WithTimeout(ctx, hookEventWait)
	defer cancel()
	started := time.Now()
	resp, err := lp.Session.Request(hookCtx, ProtocolMessage{
		ID:     nextProtoID("hook"),
		Method: "hook_event",
		Event:  &ev,
	})
	status := "ok"
	if err != nil {
		status = "error"
	}
	// phase=hook records the outcome only. The event carries no argument text.
	notePluginPhase(pluginLog{root: lp.Root, scope: lp.scope, name: lp.Name}, "hook", status, time.Since(started).Milliseconds(), 0, 0)
	if err != nil {
		return false, err
	}
	return ObserverMutated(resp), nil
}

const (
	healthEvery       = 60 * time.Second
	healthWait        = 2 * time.Second
	maxHealthMisses   = 3
	hookEventWait     = 2 * time.Second
	callTimedOutError = "call timed out"
	maxToolText       = 256 * 1024
	maxToolError      = 4 * 1024
)

func clipUTF8Bytes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func clipToolText(s string) string {
	if len(s) <= maxToolText {
		return s
	}
	return clipUTF8Bytes(s, maxToolText) + "\n…[truncated]"
}

func clipToolError(s string) string {
	return clipUTF8Bytes(s, maxToolError)
}

func runtimeEnv(man *PluginManifest) []string {
	return runtimeEnvWithSettings(man, "", nil)
}

func runtimeEnvWithData(man *PluginManifest, dataDir string) []string {
	return runtimeEnvWithSettings(man, dataDir, nil)
}

func runtimeEnvWithSettings(man *PluginManifest, dataDir string, effective map[string]string) []string {
	env := []string{"GOMAXPROCS=1"}
	if dataDir != "" {
		env = append(env, "MACLAW_PLUGIN_DATA="+dataDir)
	}
	if p := os.Getenv("PATH"); p != "" {
		env = append(env, "PATH="+p)
	}
	if os.PathSeparator == '\\' {
		for _, k := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP", "COMSPEC"} {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	merged := map[string]string{}
	if man != nil {
		for _, f := range man.SettingsSchema {
			if safeSettingEnvKey(f.Key) && f.Default != "" {
				merged[f.Key] = f.Default
			}
		}
		for k, v := range man.Settings {
			if !safeSettingEnvKey(k) {
				continue
			}
			if text, ok := stringifySettingValue(v); ok && !strings.ContainsRune(text, '\x00') {
				merged[k] = text
			}
		}
	}
	for k, v := range effective {
		if safeSettingEnvKey(k) && !strings.ContainsRune(v, '\x00') {
			merged[k] = v
		}
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, "MACLAW_PLUGIN_SETTING_"+k+"="+merged[k])
	}
	return env
}

func safeSettingEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
		default:
			return false
		}
	}
	return true
}

// RuntimeEnvForTest exposes the scrubbed process environment.
func RuntimeEnvForTest(man *PluginManifest) []string { return runtimeEnv(man) }

// AttachSession registers an already-speaking session. Tests use this instead of a binary.
func (s *GoModuleSupervisor) AttachSession(name string, session *Session, tools []ToolInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[name] = &LivePlugin{Name: name, Tools: tools, Session: session}
}

// SetGrants replaces the advanced grants of one live plugin.
func (s *GoModuleSupervisor) SetGrants(name string, grants []string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lp := s.live[name]
	if lp == nil {
		return
	}
	lp.Grants = append([]string(nil), grants...)
}

// Grants returns a copy of one live plugin's advanced grants.
func (s *GoModuleSupervisor) Grants(name string) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lp := s.live[name]
	if lp == nil {
		return nil
	}
	return append([]string(nil), lp.Grants...)
}

// HasGrant reports whether the live plugin was granted this advanced name.
func (s *GoModuleSupervisor) HasGrant(name, grant string) bool {
	return containsGrant(s.Grants(name), grant)
}

// SetObserverHooks records the manifest hook names for one live plugin.
// AttachSession does not carry them; Ensure copies them from plugin.yaml.
func (s *GoModuleSupervisor) SetObserverHooks(name string, hooks []string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lp := s.live[name]
	if lp == nil {
		return
	}
	lp.Hooks = append([]string(nil), hooks...)
}

// HealthyObservers lists running plugins that subscribed to event.
// A plugin with no session, or one whose process was already stopped, is
// omitted. Ids are in byte order.
func (s *GoModuleSupervisor) HealthyObservers(event string) []string {
	if s == nil {
		return nil
	}
	event = strings.TrimSpace(event)
	if event == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0)
	for name, lp := range s.live {
		if lp == nil || lp.Session == nil || !containsHook(lp.Hooks, event) {
			continue
		}
		if lp.done != nil {
			select {
			case <-lp.done:
				continue
			default:
			}
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func containsHook(hooks []string, event string) bool {
	for _, name := range hooks {
		if strings.TrimSpace(name) == event {
			return true
		}
	}
	return false
}

// GrantHolders lists live plugin ids that hold grant, in byte order.
func (s *GoModuleSupervisor) GrantHolders(grant string) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0)
	for name, lp := range s.live {
		if lp != nil && containsGrant(lp.Grants, grant) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func containsGrant(grants []string, grant string) bool {
	grant = strings.TrimSpace(grant)
	for _, name := range grants {
		if name == grant {
			return true
		}
	}
	return false
}

// grantedRequest sends a mutation only when the grant is present.
// A missing grant does not touch the session. A timeout does not kill the process.
func (s *GoModuleSupervisor) grantedRequest(ctx context.Context, name, grant string, msg ProtocolMessage) (ProtocolMessage, bool, error) {
	s.mu.Lock()
	lp := s.live[name]
	var allowed bool
	var session *Session
	if lp != nil {
		allowed = containsGrant(lp.Grants, grant)
		session = lp.Session
	}
	s.mu.Unlock()
	if !allowed {
		return ProtocolMessage{}, false, nil
	}
	if session == nil {
		return ProtocolMessage{}, true, fmt.Errorf("plugin %s is not running", name)
	}
	msg.ID = nextProtoID("grant")
	if msg.Event == nil {
		// The SDK reads the tool name from Event, not from Name.
		switch msg.Method {
		case "hook_decide", "hook_rewrite_args":
			msg.Event = &HookEvent{Name: "pre_tool_call", Phase: "pre", Tool: msg.Name}
		case "hook_rewrite_result":
			msg.Event = &HookEvent{Name: "post_tool_call", Phase: "post", Tool: msg.Name, Outcome: "ok"}
		}
	}
	hookCtx, cancel := context.WithTimeout(ctx, hookEventWait)
	defer cancel()
	resp, err := session.Request(hookCtx, msg)
	return resp, true, err
}

// Decide asks one tool.deny holder. A missing grant does not send hook_decide.
// An ok:false, malformed, timed-out, or crashed response does not deny.
func (s *GoModuleSupervisor) Decide(ctx context.Context, name, toolName string, args map[string]any) (bool, error) {
	out, err := s.DecideFull(ctx, name, toolName, args)
	if err != nil {
		return false, err
	}
	return out.Action == "deny", nil
}

// RewriteArgs asks one tool.rewrite_args holder. A missing grant returns no args.
// An ok:false response keeps the caller's original arguments.
func (s *GoModuleSupervisor) RewriteArgs(ctx context.Context, name, toolName string, args map[string]any) (map[string]any, error) {
	resp, ok, err := s.grantedRequest(ctx, name, "tool.rewrite_args", ProtocolMessage{
		Method: "hook_rewrite_args", Name: toolName, Args: args,
	})
	if !ok || err != nil || !resp.OK || resp.Args == nil {
		return nil, err
	}
	return resp.Args, nil
}

// RewriteResult asks one tool.rewrite_result holder. The text is capped.
// An ok:false response keeps the original result text.
func (s *GoModuleSupervisor) RewriteResult(ctx context.Context, name, toolName, text string) (string, error) {
	out, err := s.RewriteResultFull(ctx, name, toolName, text)
	if err != nil {
		return "", err
	}
	return out.Text, nil
}

// PromptAppend asks one prompt.append holder. Oversize or ok:false is skipped.
func (s *GoModuleSupervisor) PromptAppend(ctx context.Context, name string) (string, error) {
	resp, ok, err := s.grantedRequest(ctx, name, "prompt.append", ProtocolMessage{Method: "prompt_append"})
	if !ok || err != nil || !resp.OK {
		return "", err
	}
	if len(resp.Text) > 4*1024 {
		return "", fmt.Errorf("prompt_append exceeds 4KiB")
	}
	return resp.Text, nil
}

// SessionContext asks one session.context holder. Oversize or ok:false is skipped.
func (s *GoModuleSupervisor) SessionContext(ctx context.Context, name string) (string, error) {
	resp, ok, err := s.grantedRequest(ctx, name, "session.context", ProtocolMessage{Method: "session_context"})
	if !ok || err != nil || !resp.OK {
		return "", err
	}
	if len(resp.Text) > 2*1024 {
		return "", fmt.Errorf("session_context exceeds 2KiB")
	}
	return resp.Text, nil
}

// MarshalTools is a test helper for stable JSON.
func MarshalTools(tools []ToolInfo) string {
	blob, _ := json.Marshal(tools)
	return string(blob)
}
