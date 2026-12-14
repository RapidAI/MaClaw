package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// remote_coding_ready.go — the remote connection readiness gate.
//
// A remote programming task only runs when its SSH connection is really
// usable: the transport answers and the remote shell executes a command. The
// desktop wizard already waited for that before it sent the first message (the
// frontend re-reads the workbench status and only sends once the task is
// armed and does not need a reconnect). The MCP interface dispatched the first
// command as soon as PrepareRemoteCodingEnvironment returned, so a host that
// was still completing its handshake turned the very first turn into
// "SSH 会话还没有连上" and the task died before it started.
//
// The gate makes "the remote connection is ready" an explicit precondition of
// the first command. MCP create, MCP send_command, ACP prepare and the GUI
// reconnect flow all read the same state, so the rule lives in one place.

const (
	// remoteCodingReadyTimeout bounds one readiness wait. It is long enough
	// for a slow host to finish its handshake and hand over the shell, and
	// short enough that an MCP caller does not time out first.
	remoteCodingReadyTimeout = 30 * time.Second
	// remoteCodingReadyPollInterval is the gap between two readiness probes.
	remoteCodingReadyPollInterval = 700 * time.Millisecond
	// remoteCodingReadyCommandTimeout bounds the round trip that proves the
	// remote host still runs commands.
	remoteCodingReadyCommandTimeout = 12 * time.Second
	// remoteCodingReadyProbeMarker is echoed by the shell probe. The remote
	// host answering with it is the proof that the connection works.
	remoteCodingReadyProbeMarker = "maclaw-remote-ready"
	// remoteCodingReadyMaxReconnects bounds how many times one wait may
	// rebuild the session with credentials the caller still holds.
	remoteCodingReadyMaxReconnects = 2
)

var (
	// remoteCodingReadyProbeFunc replaces the real connection probe in tests.
	remoteCodingReadyProbeFunc func(sessionID string) error
	// remoteCodingSessionAliveFunc replaces the session liveness check in tests.
	remoteCodingSessionAliveFunc func(sessionID string) bool
	// remoteCodingTransportLiveFunc replaces the transport probe in tests.
	remoteCodingTransportLiveFunc func(sessionID string) bool
	// remoteCodingReadyEnsureFunc replaces the whole readiness gate in tests.
	remoteCodingReadyEnsureFunc func(a *App, projectPath string, remote *RemoteTarget, timeout time.Duration) error
)

// remoteCodingReadyState is the live readiness of one remote coding task.
type remoteCodingReadyState struct {
	// Ready is true when the remote host answers on the bound session.
	Ready bool
	// Armed is true when the remote coding engine is pending for the owner.
	Armed bool
	// SessionID is the SSH session the task is bound to.
	SessionID string
	// NeedsReconnect is true when the session is gone and has to be rebuilt.
	NeedsReconnect bool
	// Message explains a not-ready state.
	Message string
}

// remoteCodingReadySessionID is the SSH session the owner is bound to. The
// pending template is the live binding; the sticky memory is the durable copy.
func (h *IMMessageHandler) remoteCodingReadySessionID(userID string) string {
	if h == nil {
		return ""
	}
	if raw, ok := h.pendingTemplateRemoteCoding.Load(userID); ok {
		if ctx, ok := raw.(remoteCodingTemplateContext); ok {
			if id := strings.TrimSpace(ctx.SessionID); id != "" {
				return id
			}
		}
	}
	return strings.TrimSpace(h.getStickyCodingWorkbenchMemory(userID).RemoteSessionID)
}

// remoteCodingSessionAlive reports whether the SSH session is still open.
func (h *IMMessageHandler) remoteCodingSessionAlive(sessionID string) bool {
	if h == nil {
		return false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	if remoteCodingSessionAliveFunc != nil {
		return remoteCodingSessionAliveFunc(sessionID)
	}
	return h.sshSessionAlive(sessionID)
}

// remoteCodingTransportLive proves the SSH transport still answers. A managed
// session can outlive its connection, and its status still says "running"
// until the exit loop notices. The keepalive is the cheap, positive answer:
// it does not write to the login PTY, so it cannot disturb the agent.
func (h *IMMessageHandler) remoteCodingTransportLive(sessionID string) bool {
	if h == nil {
		return false
	}
	if remoteCodingTransportLiveFunc != nil {
		return remoteCodingTransportLiveFunc(sessionID)
	}
	mgr := h.ensureSSHManager()
	if mgr == nil {
		return false
	}
	session, ok := mgr.Get(sessionID)
	if !ok {
		return false
	}
	handle := session.PTY()
	if handle == nil {
		return false
	}
	return handle.TransportLive()
}

// remoteCodingCommandReady proves the remote host still runs commands on
// this session. The probe uses a dedicated exec channel, so it never writes
// to the shared login PTY and cannot disturb the agent's scrollback. The
// answer is the command's own stdout, so the terminal echo of a PTY probe can
// never be mistaken for a working connection.
func (h *IMMessageHandler) remoteCodingCommandReady(sessionID string) error {
	if h == nil {
		return errors.New("消息处理器不可用")
	}
	if remoteCodingReadyProbeFunc != nil {
		return remoteCodingReadyProbeFunc(sessionID)
	}
	mgr := h.ensureSSHManager()
	if mgr == nil {
		return errors.New("SSH 会话管理器不可用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteCodingReadyCommandTimeout)
	defer cancel()
	result, err := mgr.ExecCommandChannel(ctx, sessionID, "echo "+remoteCodingReadyProbeMarker, remoteCodingReadyCommandTimeout)
	if err != nil {
		return fmt.Errorf("远程主机没有响应命令：%w", err)
	}
	if !strings.Contains(result.Stdout, remoteCodingReadyProbeMarker) {
		return fmt.Errorf("远程主机没有回显探针命令（退出码 %d）", result.ExitCode)
	}
	return nil
}

// remoteCodingReadyState reads the live readiness of one remote coding task.
func (h *IMMessageHandler) remoteCodingReadyState(userID string) remoteCodingReadyState {
	state := remoteCodingReadyState{}
	if h == nil {
		state.Message = "消息处理器不可用"
		return state
	}
	state.Armed = h.hasPendingTemplateSubAgentExecution(userID)
	state.SessionID = h.remoteCodingReadySessionID(userID)
	if state.SessionID == "" {
		state.NeedsReconnect = true
		state.Message = "SSH 会话还没有建立"
		return state
	}
	if !h.remoteCodingSessionAlive(state.SessionID) {
		state.NeedsReconnect = true
		state.Message = "SSH 会话已经断开"
		return state
	}
	if !h.remoteCodingTransportLive(state.SessionID) {
		state.NeedsReconnect = true
		state.Message = "SSH 连接没有响应"
		return state
	}
	state.Ready = true
	return state
}

// rearmRemoteCodingEngine re-arms the pending remote coding template from the
// durable sticky binding. A task whose engine was dropped between the task
// creation and its first message is armed again instead of being told to
// reconnect.
func (h *IMMessageHandler) rearmRemoteCodingEngine(userID string) bool {
	if h == nil {
		return false
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	if strings.TrimSpace(mem.Kind) != "remote" {
		return false
	}
	sessionID := strings.TrimSpace(mem.RemoteSessionID)
	workDir := strings.TrimSpace(mem.RemoteWorkDir)
	projectDir := strings.TrimSpace(mem.RemoteProjectDir)
	if workDir == "" {
		workDir = projectDir
	}
	if projectDir == "" {
		projectDir = workDir
	}
	if sessionID == "" || workDir == "" {
		return false
	}
	if !h.remoteCodingSessionAlive(sessionID) {
		return false
	}
	h.rearmStickyRemoteCodingEnvironment(userID, remoteCodingTemplateContext{
		SessionID:  sessionID,
		WorkDir:    workDir,
		ProjectDir: projectDir,
	})
	return h.hasPendingTemplateSubAgentExecution(userID)
}

// waitRemoteCodingReadyWithRebuild waits for the remote connection of an
// owner to become usable. rebuild is called when the session is gone; it may
// be nil, in which case a dead session ends the wait immediately instead of
// burning the whole budget on a connection that cannot come back.
func (h *IMMessageHandler) waitRemoteCodingReadyWithRebuild(userID string, rebuild func() error, timeout time.Duration) error {
	if h == nil {
		return errors.New("消息处理器不可用")
	}
	if timeout <= 0 {
		timeout = remoteCodingReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	rebuilds := 0
	reason := ""
	state := h.remoteCodingReadyState(userID)
	for {
		if state.Ready {
			// The transport answers. The remote host still has to run the
			// first command, so the probe runs before the task starts.
			if err := h.remoteCodingCommandReady(state.SessionID); err != nil {
				// The session is alive but the host does not run commands
				// yet. Waiting is the fix: the host may still be handing
				// over its shell.
				reason = "远程主机没有响应命令：" + err.Error()
				state.Ready = false
				state.NeedsReconnect = false
			} else {
				return nil
			}
		} else if trimmed := strings.TrimSpace(state.Message); trimmed != "" {
			reason = trimmed
		}
		if !time.Now().Before(deadline) {
			break
		}
		if state.NeedsReconnect {
			if rebuild == nil || rebuilds >= remoteCodingReadyMaxReconnects {
				// Nothing in this call can bring the session back. A caller
				// that holds the credentials already had its rebuilds; a
				// caller without them has to reconnect the host itself.
				break
			}
			rebuilds++
			if err := rebuild(); err != nil {
				log.Printf("[remote-coding-ready] rebuild failed user=%s err=%v", userID, err)
			}
		}
		time.Sleep(remoteCodingReadyPollInterval)
		state = h.remoteCodingReadyState(userID)
	}
	if strings.TrimSpace(reason) == "" {
		reason = "远程连接没有就绪"
	}
	return fmt.Errorf("远程连接未就绪，任务没有开始：%s", reason)
}

// ensureRemoteCodingReady makes sure the remote connection of a task is
// usable before its first command is sent. When the caller still holds the
// credentials, a session that never came up is rebuilt instead of leaving the
// task half-armed.
func (a *App) ensureRemoteCodingReady(projectPath string, remote *RemoteTarget, timeout time.Duration) error {
	if remoteCodingReadyEnsureFunc != nil {
		return remoteCodingReadyEnsureFunc(a, projectPath, remote, timeout)
	}
	if a == nil {
		return errors.New("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return errors.New("project path is required")
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return errors.New("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return errors.New("message handler unavailable")
	}
	userID := projectSessionOwnerID(projectPath)
	var rebuild func() error
	if remote != nil && strings.TrimSpace(remote.Password) != "" {
		rebuild = func() error {
			log.Printf("[remote-coding-ready] rebuilding remote connection project=%s host=%s", projectPath, remote.Host)
			return a.PrepareRemoteCodingEnvironment(projectPath, remote.Host, remote.User, remote.Password, remote.WorkDir, remote.Port)
		}
	}
	return handler.waitRemoteCodingReadyWithRebuild(userID, rebuild, timeout)
}
