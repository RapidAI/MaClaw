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
	"time"
)

// LivePlugin is one running sidecar. It is not registered in tool.Registry.
type LivePlugin struct {
	Name    string
	Root    string
	Tools   []ToolInfo
	UIPort  int
	Grants  []string
	Session *Session
	cmd     *exec.Cmd
	kill    func()
	done    chan struct{}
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
}

// NewGoModuleSupervisor builds a supervisor. trust may be nil for hash-only decisions.
func NewGoModuleSupervisor(trust *TrustStore) *GoModuleSupervisor {
	return &GoModuleSupervisor{
		live:  map[string]*LivePlugin{},
		trust: trust,
	}
}

// SetGoRunner replaces the toolchain. Tests use this to avoid a real go build.
func (s *GoModuleSupervisor) SetGoRunner(r GoRunner) { s.runner = r }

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

// Stop kills one sidecar by plugin name. It does not delete the install directory.
func (s *GoModuleSupervisor) Stop(name string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	lp := s.live[name]
	delete(s.live, name)
	s.mu.Unlock()
	if lp != nil && lp.kill != nil {
		lp.kill()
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

// StopAll kills every sidecar. It does not touch skill or MCP plugins.
func (s *GoModuleSupervisor) StopAll() {
	s.mu.Lock()
	all := make([]*LivePlugin, 0, len(s.live))
	for _, lp := range s.live {
		all = append(all, lp)
	}
	s.live = map[string]*LivePlugin{}
	s.mu.Unlock()
	for _, lp := range all {
		if lp.kill != nil {
			lp.kill()
		}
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
	return s.ensure(ctx, root, scope, false)
}

// Rebuild forces a compile even when the source hash is unchanged.
// Install and upgrade call this.
func (s *GoModuleSupervisor) Rebuild(ctx context.Context, root, scope string) (EnsureResult, error) {
	return s.ensure(ctx, root, scope, true)
}

func (s *GoModuleSupervisor) ensure(ctx context.Context, root, scope string, force bool) (EnsureResult, error) {
	man, err := ParseManifestFile(filepath.Join(root, "plugin.yaml"))
	if err != nil {
		return EnsureResult{Status: StatusBuildFailed}, err
	}
	if man.Type != PluginTypeGoModule {
		return EnsureResult{Status: StatusBuildFailed}, fmt.Errorf("not a go_module")
	}
	if err := RejectUnresolvedSettings(man.Settings); err != nil {
		_ = WriteModuleState(root, ModuleState{Enabled: true, Status: StatusBuildFailed, LastError: err.Error()})
		return EnsureResult{Status: StatusBuildFailed}, err
	}
	hash, err := SourceSHA256(root)
	if err != nil {
		return EnsureResult{}, err
	}
	st, _ := ReadModuleState(root)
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
		return EnsureResult{Status: StatusUntrusted, Action: action}, nil
	}
	if action == ActionCompile {
		st.Status = StatusCompiling
		_ = WriteModuleState(root, st)
		_, err := Compile(ctx, CompileOptions{
			Root:      root,
			Spec:      man.GoModule,
			SDKAPI:    man.SDKAPI,
			Runner:    s.runner,
			HostBuild: s.HostBuild,
			MinHost:   man.MinHostBuild,
			Platforms: man.Platforms,
		})
		if err != nil {
			st.Status = statusFromCompileError(err)
			st.LastError = err.Error()
			_ = WriteModuleState(root, st)
			return EnsureResult{Status: st.Status, Action: ActionCompile}, err
		}
	}
	lp, err := s.spawnBinary(ctx, root, man)
	if err != nil {
		st.Status = StatusUnhealthy
		st.LastError = err.Error()
		_ = WriteModuleState(root, st)
		return EnsureResult{Status: StatusUnhealthy}, err
	}
	st.Status = StatusRunning
	st.LastError = ""
	st.TrustedSourceSHA256 = hash
	_ = WriteModuleState(root, st)
	s.mu.Lock()
	if old := s.live[man.Name]; old != nil && old.kill != nil {
		old.kill()
	}
	s.live[man.Name] = lp
	s.mu.Unlock()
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

func (s *GoModuleSupervisor) spawnBinary(ctx context.Context, root string, man *PluginManifest) (*LivePlugin, error) {
	bin := filepath.Join(root, "bin", SidecarBinaryName())
	var cmd *exec.Cmd
	var stdin io.WriteCloser
	var stdout io.ReadCloser
	var err error
	env := runtimeEnv(man)
	if s.spawn != nil {
		cmd, stdin, stdout, err = s.spawn(ctx, bin, root, env)
	} else {
		cmd = exec.CommandContext(ctx, bin)
		cmd.Dir = root
		cmd.Env = env
		stdin, err = cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdout, err = cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		cmd.Stderr = nil
		err = cmd.Start()
	}
	if err != nil {
		return nil, err
	}
	lp := &LivePlugin{Name: man.Name, Root: root, cmd: cmd}
	lp.done = make(chan struct{})
	var stopOnce sync.Once
	lp.kill = func() {
		stopOnce.Do(func() {
			close(lp.done)
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		})
	}
	lp.Session = NewSession(stdout, stdin, func(reason string) {
		lp.kill()
		_ = WriteModuleState(root, ModuleState{Enabled: true, Status: StatusUnhealthy, LastError: reason})
	}, func(port int) {
		lp.UIPort = port
		s.SetUIPort(man.Name, port)
	})
	listCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := lp.Session.Request(listCtx, ProtocolMessage{ID: "list-1", Method: "list_tools"})
	if err != nil || !resp.OK {
		lp.kill()
		if err == nil {
			err = fmt.Errorf("list_tools not ok")
		}
		return nil, err
	}
	lp.Tools = resp.Tools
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
				ID:     fmt.Sprintf("health-%d", time.Now().UnixNano()),
				Method: "health",
			})
			cancel()
			if err != nil || !resp.OK || resp.Status != "healthy" {
				misses++
				if misses >= maxHealthMisses {
					lp.kill()
					_ = WriteModuleState(lp.Root, ModuleState{Enabled: true, Status: StatusUnhealthy, LastError: "health failed"})
					s.mu.Lock()
					if s.live[lp.Name] == lp {
						delete(s.live, lp.Name)
					}
					s.mu.Unlock()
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
	s.mu.Lock()
	lp := s.live[name]
	s.mu.Unlock()
	if lp == nil || lp.Session == nil {
		return ProtocolMessage{}, fmt.Errorf("plugin %s is not running", name)
	}
	id := fmt.Sprintf("call-%d", time.Now().UnixNano())
	resp, err := lp.Session.Request(ctx, ProtocolMessage{ID: id, Method: "call_tool", Name: tool, Args: args})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			lp.kill()
		}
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
	resp, err := lp.Session.Request(hookCtx, ProtocolMessage{
		ID:     fmt.Sprintf("hook-%d", time.Now().UnixNano()),
		Method: "hook_event",
		Event:  &ev,
	})
	if err != nil {
		return false, err
	}
	return ObserverMutated(resp), nil
}

const (
	healthEvery     = 60 * time.Second
	healthWait      = 2 * time.Second
	maxHealthMisses = 3
	hookEventWait   = 2 * time.Second
	maxToolText     = 256 * 1024
	maxToolError    = 4 * 1024
)

func clipToolText(s string) string {
	if len(s) <= maxToolText {
		return s
	}
	return s[:maxToolText] + "\n…[truncated]"
}

func clipToolError(s string) string {
	if len(s) <= maxToolError {
		return s
	}
	return s[:maxToolError]
}

func runtimeEnv(man *PluginManifest) []string {
	env := []string{"GOMAXPROCS=1"}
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
	if man != nil {
		for k, v := range man.Settings {
			if text, ok := v.(string); ok {
				env = append(env, "MACLAW_PLUGIN_SETTING_"+k+"="+text)
			}
		}
	}
	return env
}

// RuntimeEnvForTest exposes the scrubbed process environment.
func RuntimeEnvForTest(man *PluginManifest) []string { return runtimeEnv(man) }

// AttachSession registers an already-speaking session. Tests use this instead of a binary.
func (s *GoModuleSupervisor) AttachSession(name string, session *Session, tools []ToolInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[name] = &LivePlugin{Name: name, Tools: tools, Session: session}
}

// MarshalTools is a test helper for stable JSON.
func MarshalTools(tools []ToolInfo) string {
	blob, _ := json.Marshal(tools)
	return string(blob)
}
