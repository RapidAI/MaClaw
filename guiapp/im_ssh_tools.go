package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent/sshtool"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// ---------------------------------------------------------------------------
// SSH tool implementations for GUI IM handler.
// SSH sessions are registered as background tasks (SlotKindSSH) so the user
// can monitor them in the GUI "任务后台" panel without direct interaction.
// ---------------------------------------------------------------------------

// sshSessionAlive reports whether the given SSH session is still usable.
func (h *IMMessageHandler) sshSessionAlive(sessionID string) bool {
	if h == nil {
		return false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	mgr := h.ensureSSHManager()
	if mgr == nil {
		return false
	}
	status, ok := mgr.GetSessionStatus(sessionID)
	if !ok {
		return false
	}
	return sshSessionStatusUsable(status)
}

// sshExecRuntimeBound is the narrow SSH execution path for a frozen remote
// coding Runtime target. Unlike sshExec it deliberately never reconnects,
// starts a background task, or substitutes another session. A Runtime attempt
// must be interrupted and reviewed when its verified session disappears.
//
// expectedIdentity includes host, user, port, workdir and the configured
// host-key pin. Callers construct commands only from frozen task values; this
// helper is not a general-purpose SSH tool surface.
func (h *IMMessageHandler) sshExecRuntimeBound(sessionID, command string, waitSeconds int, expectedIdentity, workDir string) (string, error) {
	return h.sshExecRuntimeBoundContext(context.Background(), sessionID, command, waitSeconds, expectedIdentity, workDir)
}

// sshExecRuntimeBoundContext preserves the frozen-session/no-reconnect
// contract while allowing a runtime child to stop waiting promptly. It does
// not send an interrupt to the shared SSH session: cancellation only prevents
// this caller from accepting further output or issuing another tool call.
//
// codingStaticRemoteExecFenceVersion pins the cancellation-fence semantics
// shared by this caller and the exec-channel assembler (corelib/remote
// RunSSHCommand): a cancelled or timed-out exec returns no partial output as
// a complete result. The hermetic conformance suite
// (coding_static_remote_exec_conformance_test.go) pins its own version
// constant against this one.
const codingStaticRemoteExecFenceVersion = "coding-remote-exec-v1"

func (h *IMMessageHandler) sshExecRuntimeBoundContext(ctx context.Context, sessionID, command string, waitSeconds int, expectedIdentity, workDir string) (string, error) {
	if h == nil {
		return "", fmt.Errorf("remote coding runtime handler is unavailable")
	}
	sessionID, command = strings.TrimSpace(sessionID), strings.TrimSpace(command)
	if sessionID == "" || command == "" || strings.TrimSpace(expectedIdentity) == "" || strings.TrimSpace(workDir) == "" {
		return "", fmt.Errorf("remote coding runtime binding is incomplete")
	}
	mgr := h.ensureSSHManager()
	if mgr == nil {
		return "", fmt.Errorf("remote coding runtime session manager is unavailable")
	}
	session, ok := mgr.Get(sessionID)
	if !ok || !guiRuntimeSSHSessionAlive(session) || guiRemoteCodingTargetIdentity(h, sessionID, workDir) != expectedIdentity {
		return "", fmt.Errorf("verified remote coding session is unavailable; no reconnect was attempted")
	}
	before := session.LineCount()
	if err := mgr.WriteInput(sessionID, command); err != nil {
		return "", fmt.Errorf("submit remote coding command: %w", err)
	}
	if waitSeconds <= 0 {
		waitSeconds = 15
	}
	if waitSeconds > 600 {
		waitSeconds = 600
	}
	lines, _ := mgr.WaitForOutputContext(ctx, sessionID, before, time.Duration(waitSeconds)*time.Second)
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Keep the capture intact. A head/tail byte cut here destroyed the middle
	// before the tool-result projector could preview or spill it, and it could
	// split a UTF-8 rune. Terminal noise is removed so the preview budget is
	// spent on the command output.
	output := remote.StripLeadingCommandEcho(remote.CompactPtyOutput(strings.Join(lines, "\n")), command)
	if strings.TrimSpace(output) == "" {
		return "", fmt.Errorf("remote coding command returned no output")
	}
	return output, nil
}

// sshExecChannelContext runs one command on its own non-PTY exec channel of
// the verified session's pooled connection. It is the transport for parallel
// isolated remote writers: concurrent children must never share the
// interactive PTY scrollback, so their commands, isolate merges and cleanups
// each get a dedicated channel with isolated stdout/stderr and exit status.
//
// The binding contract matches sshExecRuntimeBoundContext: the session must be
// alive and still match the frozen remote coding target; no reconnect, no
// background-task upgrade and no session substitution are ever attempted.
func (h *IMMessageHandler) sshExecChannelResult(ctx context.Context, sessionID, command string, waitSeconds int, expectedIdentity, workDir string) (remote.SSHExecResult, error) {
	if h == nil {
		return remote.SSHExecResult{}, fmt.Errorf("remote coding runtime handler is unavailable")
	}
	sessionID, command = strings.TrimSpace(sessionID), strings.TrimSpace(command)
	if sessionID == "" || command == "" || strings.TrimSpace(expectedIdentity) == "" || strings.TrimSpace(workDir) == "" {
		return remote.SSHExecResult{}, fmt.Errorf("remote coding runtime binding is incomplete")
	}
	mgr := h.ensureSSHManager()
	if mgr == nil {
		return remote.SSHExecResult{}, fmt.Errorf("remote coding runtime session manager is unavailable")
	}
	session, ok := mgr.Get(sessionID)
	if !ok || !guiRuntimeSSHSessionAlive(session) || guiRemoteCodingTargetIdentity(h, sessionID, workDir) != expectedIdentity {
		return remote.SSHExecResult{}, fmt.Errorf("verified remote coding session is unavailable; no reconnect was attempted")
	}
	if waitSeconds <= 0 {
		waitSeconds = 15
	}
	if waitSeconds > 600 {
		waitSeconds = 600
	}
	return mgr.ExecCommandChannel(ctx, sessionID, command, time.Duration(waitSeconds)*time.Second)
}

func (h *IMMessageHandler) sshExecChannelContext(ctx context.Context, sessionID, command string, waitSeconds int, expectedIdentity, workDir string) (string, error) {
	result, err := h.sshExecChannelResult(ctx, sessionID, command, waitSeconds, expectedIdentity, workDir)
	if err != nil {
		return "", err
	}
	output := result.Stdout
	if trimmed := strings.TrimSpace(result.Stderr); trimmed != "" {
		output = strings.TrimRight(output, "\n") + "\n[stderr] " + trimmed
	}
	// Exec-channel stdout is not a PTY echo. Compact controls only; the
	// caller projects or spills the full capture.
	output = remote.CompactPtyOutput(output)
	if strings.TrimSpace(output) == "" {
		return "", fmt.Errorf("remote coding command returned no output (exit %d)", result.ExitCode)
	}
	return output, nil
}

// runRemoteSetupCommand runs one workspace-setup script on a dedicated exec
// channel of an existing SSH connection. Setup is not interactive input: the
// shared login PTY echoes the script into the result stream, keeps options
// such as set -e, and has no process exit status. A failing git command typed
// there exits the verified session.
func (h *IMMessageHandler) runRemoteSetupCommand(ctx context.Context, sessionID, command string, timeout time.Duration) (remote.SSHExecResult, error) {
	if h == nil {
		return remote.SSHExecResult{}, fmt.Errorf("remote setup handler is unavailable")
	}
	sessionID, command = strings.TrimSpace(sessionID), strings.TrimSpace(command)
	if sessionID == "" || command == "" {
		return remote.SSHExecResult{}, fmt.Errorf("remote setup binding is incomplete")
	}
	mgr := h.ensureSSHManager()
	if mgr == nil {
		return remote.SSHExecResult{}, fmt.Errorf("remote setup session manager is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return mgr.ExecCommandChannel(ctx, sessionID, command, timeout)
}

func formatRemoteSetupFailure(result remote.SSHExecResult) string {
	text := codingruntime.RemoteFailureLine(result.Stderr)
	if text == "" {
		text = codingruntime.RemoteFailureLine(result.Stdout)
	}
	if text == "" {
		return fmt.Sprintf("exit %d", result.ExitCode)
	}
	if result.ExitCode != 0 {
		return fmt.Sprintf("exit %d: %s", result.ExitCode, text)
	}
	return text
}

// sshSessionStatusUsable is deliberately stricter than "record exists": a
// retained terminal session cannot accept plan execution and must be recovered.
func sshSessionStatusUsable(status remote.SessionStatus) bool {
	return status.IsOpen()
}

// ensureSSHManager lazily initialises the SSH session manager (thread-safe).
func (h *IMMessageHandler) ensureSSHManager() *remote.SSHSessionManager {
	if h == nil {
		return nil
	}
	h.sshMgrOnce.Do(func() {
		if h.sshMgr == nil {
			h.sshMgr = remote.NewSSHSessionManager(nil)
		}
		if h.bgTaskMgr == nil {
			h.bgTaskMgr = remote.NewSSHBackgroundTaskManager(h.sshMgr)
			// Layer 1: 持久化任务注册表到磁盘。
			// 进程重启后自动恢复 active 状态的任务。
			if h.app != nil {
				persistDir := h.app.GetDataDir()
				if persistDir != "" {
					h.bgTaskMgr.SetMirrorDir(filepath.Join(persistDir, "ssh_bg_task_mirrors"))
					h.bgTaskMgr.SetPersistDir(persistDir)
				}
			}
		}

		// When an SSH session exits (abnormal disconnect, remote close, etc.)
		// automatically mark the corresponding background loop as completed.
		h.sshMgr.SetOnUpdate(func(sessionID string) {
			if h.bgManager == nil {
				return
			}
			// Check if the session has terminated.
			status, ok := h.sshMgr.GetSessionStatus(sessionID)
			if ok && (status == remote.SessionExited || status == remote.SessionError) {
				h.completeSSHBackgroundLoop(sessionID)
			}
			h.bgManager.NotifyChange()
		})
	})
	return h.sshMgr
}

// toolSSH is the unified SSH tool entry point, dispatching by action.
// sshToolDeps builds the shared-core dependency set for one GUI SSH tool
// call. GUI-specific wiring is injected through the callbacks: background
// loop registration, mirror watchers and panel refresh events. The action
// implementations themselves live in corelib/agent/sshtool and are shared
// with MaClawSrv and the TUI.
func (h *IMMessageHandler) sshToolDeps(ownerID string, ownerPresent bool) sshtool.SSHToolDeps {
	return sshtool.SSHToolDeps{
		Manager:       h.ensureSSHManager(),
		BGTaskMgr:     h.ensureSSHBGTaskMgr(),
		PolicyOwnerID: ownerID,
		OwnerPresent:  ownerPresent,
		HostLoader:    h.loadSSHHosts,
		OnConnected: func(session *remote.SSHManagedSession, cfg remote.SSHHostConfig) {
			h.registerSSHBackgroundLoop(session, cfg)
		},
		OnClosed:        h.completeSSHBackgroundLoop,
		OnExecIteration: h.bumpSSHLoopIteration,
		OnBackgroundTaskSubmitted: func(taskID, owner string) {
			h.emitAppEvent("background-loops-changed")
			h.startSSHBackgroundTaskMirrorWatcher(taskID, owner)
		},
		OnTasksChanged: func() { h.emitAppEvent("background-loops-changed") },
		OnTaskTerminal: func() { h.emitAppEvent("background-loops-changed") },
	}
}

// ensureSSHBGTaskMgr lazily creates the background task manager with the
// GUI mirror/persist directories, mirroring the original exec_background
// lazy init.
func (h *IMMessageHandler) ensureSSHBGTaskMgr() *remote.SSHBackgroundTaskManager {
	if h.bgTaskMgr == nil {
		h.bgTaskMgr = remote.NewSSHBackgroundTaskManager(h.ensureSSHManager())
		if h.app != nil {
			if persistDir := h.app.GetDataDir(); persistDir != "" {
				h.bgTaskMgr.SetMirrorDir(filepath.Join(persistDir, "ssh_bg_task_mirrors"))
				h.bgTaskMgr.SetPersistDir(persistDir)
			}
		}
	}
	return h.bgTaskMgr
}

func (h *IMMessageHandler) toolSSH(args map[string]interface{}) string {
	actionText, _ := args["action"].(string)
	action := classifySSHToolAction(actionText)
	switch action {
	case sshToolActionConnect:
		return h.sshConnect(args)
	case sshToolActionExec:
		return h.sshExec(args)
	case sshToolActionExecBackground:
		return h.sshExecBackground(args)
	case sshToolActionCheckTask:
		return h.sshCheckTask(args)
	case sshToolActionWaitTask:
		return h.sshWaitTask(args)
	case sshToolActionListTasks:
		return h.sshListTasks(args)
	case sshToolActionKillTask:
		return h.sshKillTask(args)
	case sshToolActionSudoPrepare:
		return h.sshSudoPrepare(args)
	case sshToolActionUpload:
		return h.sshUpload(args)
	case sshToolActionDownload:
		return h.sshDownload(args)
	case sshToolActionList:
		return h.sshList(args)
	case sshToolActionClose:
		return h.sshClose(args)
	case sshToolActionCloseAll:
		return h.sshCloseAll(args)
	default:
		return fmt.Sprintf("未知 SSH 操作: %s（支持: connect/exec/exec_background/check_task/wait_task/list_tasks/kill_task/sudo_prepare/upload/download/list/close/close_all）", action)
	}
}

func (h *IMMessageHandler) sshConnect(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHConnect(h.sshToolDeps(ownerID, ownerPresent), args)
}

// findRunningSSHSession admits the session this owner, endpoint, and
// host-key policy already has. An open PTY wins. A terminal session still
// in the manager is that same id when nothing open matches. It does not dial.
func (h *IMMessageHandler) findRunningSSHSession(mgr interface {
	List() []*remote.SSHManagedSession
}, hostID, label, ownerID, requestedPin string, capture bool) *remote.SSHManagedSession {
	if mgr == nil {
		return nil
	}
	return remote.SelectReusableSSHSession(mgr.List(), hostID, label, ownerID, requestedPin, capture)
}


// sshBoundSituationSessionIDs lists up to three live session ids this
// principal would bind. The situation prompt and the catalog read the same
// set: a dead session, an unowned session, and another conversation's
// session are not named as this turn's SSH session.
func sshBoundSituationSessionIDs(sessions []*remote.SSHManagedSession, principalID string, alive func(*remote.SSHManagedSession) bool) []string {
	return sshSituationSessionIDs(sshSessionsBoundToPrincipal(sessions, principalID, alive), principalID)
}

// sshSituationSessionIDs lists up to three session ids opened by principalID.
// The situation prompt uses this list, so another conversation's session
// must not appear as this turn's SSH session.
func sshSituationSessionIDs(sessions []*remote.SSHManagedSession, principalID string) []string {
	var ids []string
	for _, session := range sessions {
		if session == nil || !remote.SSHSessionOwnerMatches(session.OwnerID, principalID) {
			continue
		}
		if len(ids) >= 3 {
			break
		}
		ids = append(ids, session.ID)
	}
	return ids
}

// sshSessionStatusOpen is the in-memory lifecycle of a session this principal
// still holds. Busy and waiting_input are the same PTY: the shell is draining
// output or sitting at a prompt. Only a terminal status releases it.
func sshSessionStatusOpen(status remote.SessionStatus) bool {
	return status.IsOpen()
}

// sshSessionLocallyOpen reports that the process still has a non-terminal PTY
// for this session. It does not send a keepalive.
func sshSessionLocallyOpen(session *remote.SSHManagedSession) bool {
	if session == nil || session.PTY() == nil {
		return false
	}
	return sshSessionStatusOpen(remote.SessionStatus(session.GetSummary().Status))
}

// sshAliveCacheTTL bounds how often a catalog question re-probes one PTY.
// TransportFailed waits up to five seconds, and one plan asks several times.
// An unfinished wait is remembered as still open. A keepalive that finished
// with a transport error is remembered as dead. A terminal status is checked
// before the cache, so an exited session is dropped immediately. The verdict
// is stored on the handle: reconnect replaces it and the new PTY is probed
// on its own, and a closed PTY does not stay reachable from a process map.
const sshAliveCacheTTL = 3 * time.Second

func cachedSSHSessionAlive(handle *remote.SSHPTYSession) (bool, bool) {
	if handle == nil {
		return false, false
	}
	alive, ok := handle.TransportVerdict(sshAliveCacheTTL)
	if !ok {
		return false, false
	}
	// The open answer was cached while the request was still in flight.
	// If that same keepalive has since finished with a transport error,
	// keeping the open answer publishes exec for the rest of this window.
	if alive && handle.ObservedTransportFailure() {
		rememberSSHSessionAlive(handle, false)
		return false, true
	}
	return alive, true
}

func rememberSSHSessionAlive(handle *remote.SSHPTYSession, alive bool) {
	if handle == nil {
		return
	}
	handle.RememberTransportVerdict(alive)
}

// sshSituationSessionAlive is the prompt view of a session. It uses the
// in-memory status, a transport error this handle has already recorded, and
// the catalog's recent verdict. It does not start a keepalive. With no
// verdict yet, a locally open handle stays in the prompt.
func sshSituationSessionAlive(session *remote.SSHManagedSession) bool {
	if !sshSessionLocallyOpen(session) {
		return false
	}
	handle := session.PTY()
	if handle == nil {
		return false
	}
	if handle.ObservedTransportFailure() {
		rememberSSHSessionAlive(handle, false)
		return false
	}
	if alive, ok := cachedSSHSessionAlive(handle); ok {
		return alive
	}
	return true
}

func sshSessionReusable(session *remote.SSHManagedSession, hostID, label, ownerID string) bool {
	return remote.SelectReusableSSHSession([]*remote.SSHManagedSession{session}, hostID, label, ownerID, "", false) != nil
}

func sshMissingRuntimeOwnerReason(hasOwner bool, ownerID string) string {
	if hasOwner && strings.TrimSpace(ownerID) == "" {
		return "ssh failed: runtime owner is missing; isolated runtime will not fall back to desktop loop"
	}
	return ""
}

// sshForeignSessionReason rejects use of a session this principal did not
// open. A call that does not carry a principal keeps the previous behavior.
// A missing session is left for the caller to report.
func sshForeignSessionReason(h *IMMessageHandler, sessionID, ownerID string, hasOwner bool) string {
	if !hasOwner || h == nil || h.sshMgr == nil || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	session, ok := h.sshMgr.Get(sessionID)
	if !ok || session == nil || remote.SSHSessionOwnerMatches(session.OwnerID, ownerID) {
		return ""
	}
	return "SSH 会话不属于当前对话。请 connect 建立本对话自己的会话。"
}

func (h *IMMessageHandler) sshExec(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHExec(h.sshToolDeps(ownerID, ownerPresent), args)
}

// sshExecBackground runs a long-running command in the background via nohup.
func (h *IMMessageHandler) sshExecBackground(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHExecBackground(h.sshToolDeps(ownerID, ownerPresent), args)
}

func (h *IMMessageHandler) startSSHBackgroundTaskMirrorWatcher(taskID, ownerID string) {
	if h == nil || h.bgTaskMgr == nil {
		return
	}
	taskID = strings.TrimSpace(taskID)
	ownerID = strings.TrimSpace(ownerID)
	if taskID == "" {
		return
	}
	if !h.registerSSHBackgroundTaskMirrorWatcher(taskID) {
		return
	}
	go func() {
		defer h.unregisterSSHBackgroundTaskMirrorWatcher(taskID)
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		deadline := time.Now().Add(12 * time.Hour)
		for {
			select {
			case <-timer.C:
				status, err := h.bgTaskMgr.CheckTaskForOwner(taskID, 200, ownerID)
				if err != nil {
					return
				}
				if status == nil || !normalizeRuntimeTaskStatus(status.Status).IsActive() {
					h.emitAppEvent("background-loops-changed")
					return
				}
				if time.Now().After(deadline) {
					return
				}
				timer.Reset(30 * time.Second)
			}
		}
	}()
}

func (h *IMMessageHandler) registerSSHBackgroundTaskMirrorWatcher(taskID string) bool {
	if h == nil {
		return false
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return false
	}
	h.sshMirrorWatchMu.Lock()
	defer h.sshMirrorWatchMu.Unlock()
	if h.sshMirrorWatch == nil {
		h.sshMirrorWatch = make(map[string]struct{})
	}
	if _, ok := h.sshMirrorWatch[taskID]; ok {
		return false
	}
	h.sshMirrorWatch[taskID] = struct{}{}
	return true
}

func (h *IMMessageHandler) unregisterSSHBackgroundTaskMirrorWatcher(taskID string) {
	if h == nil {
		return
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return
	}
	h.sshMirrorWatchMu.Lock()
	delete(h.sshMirrorWatch, taskID)
	h.sshMirrorWatchMu.Unlock()
}

// sshCheckTask checks the status and latest log output of a background task.
func (h *IMMessageHandler) sshCheckTask(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHCheckTask(h.sshToolDeps(ownerID, ownerPresent), args)
}

// sshWaitTask polls a background task until it reaches a terminal state or timeout.
func (h *IMMessageHandler) sshWaitTask(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHWaitTask(h.sshToolDeps(ownerID, ownerPresent), args)
}

func waitSSHBackgroundTask(bgTaskMgr *remote.SSHBackgroundTaskManager, args map[string]interface{}, noManagerMsg, missingTaskMsg string, onStatusChange func()) string {
	return waitSSHBackgroundTaskForOwner(bgTaskMgr, args, "", noManagerMsg, missingTaskMsg, onStatusChange)
}

func waitSSHBackgroundTaskForOwner(bgTaskMgr *remote.SSHBackgroundTaskManager, args map[string]interface{}, ownerID, noManagerMsg, missingTaskMsg string, onStatusChange func()) string {
	if bgTaskMgr == nil {
		return noManagerMsg
	}
	taskID, _ := args["task_id"].(string)
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return missingTaskMsg
	}
	if err := authorizeSSHBackgroundTaskOwner(bgTaskMgr, taskID, ownerID); err != nil {
		return fmt.Sprintf("wait_task failed: %v", err)
	}
	tailLines := boundedIntArg(args, "tail_lines", 50, 1, 1000)
	timeout := boundedIntArg(args, "timeout", 60, 5, 600)
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	for checks := 1; ; checks++ {
		result, err := bgTaskMgr.CheckTaskForOwner(taskID, tailLines, ownerID)
		if err != nil {
			return fmt.Sprintf("wait_task failed: %v%s", err, sshBackgroundTaskSnapshotForOwner(bgTaskMgr, taskID, ownerID))
		}
		if result == nil {
			return "wait_task failed: empty task status"
		}
		formatted := formatSSHBackgroundTaskStatus(result)
		if !normalizeRuntimeTaskStatus(result.Status).IsActive() {
			if onStatusChange != nil {
				onStatusChange()
			}
			return fmt.Sprintf("wait_task reached terminal status %q after %d check(s).\n\n%s", result.Status, checks, formatted)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Sprintf("wait_task timed out after %ds; task is still active.\n\n%s", timeout, formatted)
		}
		sleepFor := 5 * time.Second
		if remaining < sleepFor {
			sleepFor = remaining
		}
		time.Sleep(sleepFor)
	}
}

func sshBackgroundTaskSnapshot(bgTaskMgr *remote.SSHBackgroundTaskManager, taskID string) string {
	return sshBackgroundTaskSnapshotForOwner(bgTaskMgr, taskID, "")
}

func sshBackgroundTaskSnapshotForOwner(bgTaskMgr *remote.SSHBackgroundTaskManager, taskID, ownerID string) string {
	if bgTaskMgr == nil {
		return ""
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ""
	}
	if err := bgTaskMgr.AuthorizeTaskOwner(taskID, ownerID); err != nil {
		return ""
	}
	for _, t := range bgTaskMgr.ListTasks() {
		if strings.TrimSpace(t.TaskID) != taskID {
			continue
		}
		elapsed := time.Since(t.StartedAt).Round(time.Second)
		return fmt.Sprintf("\n\n--- last known task snapshot ---\ntask_id: %s\nstatus: %s\npid: %s\nelapsed: %s\ncommand: %s%s",
			t.TaskID, t.Status, t.PID, elapsed, truncateRunesMiddle(t.Command, 1200, 1200), sshBackgroundTaskMirrorSnapshot(t.MirrorFile))
	}
	return "\n\n--- last known task snapshot ---\nnot found in SSH background task registry"
}

func sshBackgroundTaskMirrorSnapshot(mirrorFile string) string {
	mirrorFile = strings.TrimSpace(mirrorFile)
	if mirrorFile == "" {
		return ""
	}
	data, err := os.ReadFile(mirrorFile)
	if err != nil || len(data) == 0 {
		return fmt.Sprintf("\nlocal_mirror: %s", mirrorFile)
	}
	// Keep the mirrored log intact. The tool-result projector spills anything
	// past the terminal budget; cutting head/tail here dropped the middle.
	return fmt.Sprintf("\nlocal_mirror: %s\n\n--- last local mirror ---\n%s", mirrorFile, string(data))
}

func authorizeSSHBackgroundTaskOwner(bgTaskMgr *remote.SSHBackgroundTaskManager, taskID, ownerID string) error {
	return bgTaskMgr.AuthorizeTaskOwner(taskID, ownerID)
}

func boundedIntArg(args map[string]interface{}, key string, defaultValue, minValue, maxValue int) int {
	value := defaultValue
	switch raw := args[key].(type) {
	case int:
		value = raw
	case int64:
		value = int(raw)
	case float64:
		value = int(raw)
	case float32:
		value = int(raw)
	case json.Number:
		if n, err := raw.Int64(); err == nil {
			value = int(n)
		}
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			value = n
		}
	}
	if value <= 0 {
		value = defaultValue
	}
	if value > maxValue {
		return maxValue
	}
	if value < minValue {
		return minValue
	}
	return value
}

func formatSSHBackgroundTaskStatus(result *remote.BackgroundTaskStatus) string {
	if result == nil {
		return ""
	}
	statusEmoji := "[running]"
	switch normalizeRuntimeTaskStatus(result.Status) {
	case runtimeTaskStatusCompleted:
		statusEmoji = "[completed]"
	case runtimeTaskStatusFailed:
		statusEmoji = "[failed]"
	case runtimeTaskStatusKilled:
		statusEmoji = "[killed]"
	case runtimeTaskStatusUnknown:
		statusEmoji = "[unknown]"
	}

	logTail := result.LogTail
	if logTail == "" {
		logTail = "(no log output)"
	}

	exitCode := "unknown"
	if result.ExitCodeKnown {
		exitCode = fmt.Sprintf("%d", result.ExitCode)
	}
	return fmt.Sprintf("%s task %s\ncommand: %s\nstatus: %s\nexit_code: %s\nprocess_alive: %v\nelapsed: %s\nlocal_mirror: %s\n\n--- latest log ---\n%s",
		statusEmoji, result.TaskID, result.Command, result.Status,
		exitCode, result.IsAlive, result.Elapsed, result.MirrorFile, logTail)
}

func truncateRunesMiddle(s string, prefixRunes, suffixRunes int) string {
	runes := []rune(s)
	if prefixRunes < 0 {
		prefixRunes = 0
	}
	if suffixRunes < 0 {
		suffixRunes = 0
	}
	if len(runes) <= prefixRunes+suffixRunes {
		return s
	}
	return string(runes[:prefixRunes]) + "\n... (truncated) ...\n" + string(runes[len(runes)-suffixRunes:])
}

// sshListTasks lists all background tasks.
func (h *IMMessageHandler) sshListTasks(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHListTasks(h.sshToolDeps(ownerID, ownerPresent))
}

// sshKillTask terminates a background task.
func (h *IMMessageHandler) sshKillTask(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHKillTask(h.sshToolDeps(ownerID, ownerPresent), args)
}

// sshSudoPrepare 预先获取 sudo token，使后续后台任务可以使用 sudo。
func (h *IMMessageHandler) sshSudoPrepare(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHSudoPrepare(h.sshToolDeps(ownerID, ownerPresent), args)
}

// sshUpload uploads a local file/directory to the remote server via SFTP.
func (h *IMMessageHandler) sshUpload(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHUpload(h.sshToolDeps(ownerID, ownerPresent), args)
}

// sshDownload downloads a remote file/directory to local via SFTP.
func (h *IMMessageHandler) sshDownload(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHDownload(h.sshToolDeps(ownerID, ownerPresent), args)
}

func (h *IMMessageHandler) sshList(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHList(h.sshToolDeps(ownerID, ownerPresent))
}

func (h *IMMessageHandler) sshClose(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHClose(h.sshToolDeps(ownerID, ownerPresent), args)
}

// sshCloseAll closes all running SSH sessions.
func (h *IMMessageHandler) sshCloseAll(args map[string]interface{}) string {
	ownerID, ownerPresent := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	return sshtool.SSHCloseAll(h.sshToolDeps(ownerID, ownerPresent))
}

// ---------------------------------------------------------------------------
// Background loop integration helpers
// ---------------------------------------------------------------------------

// registerSSHBackgroundLoop creates a BackgroundLoopManager entry for an SSH
// session so it appears in the GUI "任务后台" panel.
func (h *IMMessageHandler) registerSSHBackgroundLoop(session *remote.SSHManagedSession, cfg remote.SSHHostConfig) {
	if h == nil || h.bgManager == nil || session == nil || session.ID == "" {
		return
	}
	for _, ctx := range h.bgManager.List() {
		if ctx.SlotKind == SlotKindSSH && ctx.SessionID == session.ID {
			ctx.SetLoopState(LoopStateRunning)
			h.bgManager.NotifyChange()
			return
		}
	}
	desc := fmt.Sprintf("SSH: %s", cfg.SSHHostID())
	if cfg.Label != "" {
		desc = fmt.Sprintf("SSH: %s (%s)", cfg.SSHHostID(), cfg.Label)
	}

	ctx := h.bgManager.Spawn(SlotKindSSH, "", desc, 0, nil)
	if ctx != nil {
		ctx.SessionID = session.ID
		ctx.SetLoopState(LoopStateRunning)
	}
}

// completeSSHBackgroundLoop marks the background loop as completed when the
// SSH session is closed or disconnected.
func (h *IMMessageHandler) completeSSHBackgroundLoop(sessionID string) {
	if h.bgManager == nil {
		return
	}
	for _, ctx := range h.bgManager.List() {
		if ctx.SlotKind == SlotKindSSH && ctx.SessionID == sessionID {
			h.bgManager.Complete(ctx.ID)
			return
		}
	}
}

// bumpSSHLoopIteration increments the iteration counter of the background
// loop associated with the given SSH session, giving the user a sense of
// activity in the "任务后台" panel.
func (h *IMMessageHandler) bumpSSHLoopIteration(sessionID string) {
	if h.bgManager == nil {
		return
	}
	for _, ctx := range h.bgManager.List() {
		if ctx.SlotKind == SlotKindSSH && ctx.SessionID == sessionID {
			ctx.IncrementIteration()
			h.bgManager.NotifyChange()
			return
		}
	}
}

// ---------------------------------------------------------------------------
// Config helpers
// ---------------------------------------------------------------------------

// resolveSSHHostByLabel looks up a pre-configured SSH host by label.
func (h *IMMessageHandler) resolveSSHHostByLabel(label string) *corelib.SSHHostEntry {
	if entry, ok := ephemeralSSHHost(label); ok {
		return &entry
	}
	hosts := h.loadSSHHosts()
	label = strings.ToLower(strings.TrimSpace(label))
	for i := range hosts {
		if strings.ToLower(hosts[i].Label) == label {
			return &hosts[i]
		}
	}
	// Fuzzy fallback: label contains keyword.
	for i := range hosts {
		if strings.Contains(strings.ToLower(hosts[i].Label), label) {
			return &hosts[i]
		}
	}
	return nil
}

func (h *IMMessageHandler) loadSSHHosts() []corelib.SSHHostEntry {
	cfg, err := h.loadConfig()
	if err != nil {
		return nil
	}
	return cfg.SSHHosts
}

// sshStrArg extracts a string from an args map (SSH-tool-specific helper).
// sshToolPort reads the endpoint port from a tool argument. JSON objects
// decode numbers as float64, and some callers pass json.Number, int, or a
// decimal string. Missing those forms made the admission key port 22 while
// the debug session was on the requested port, so connect dialed again.
func sshToolPort(args map[string]interface{}) int {
	if args == nil {
		return 0
	}
	var n int
	switch v := args["port"].(type) {
	case float64:
		n = int(v)
	case float32:
		n = int(v)
	case int:
		n = v
	case int32:
		n = int(v)
	case int64:
		n = int(v)
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return 0
		}
		n = int(parsed)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0
		}
		n = parsed
	default:
		return 0
	}
	if n <= 0 || n >= 65536 {
		return 0
	}
	return n
}

func sshStrArg(args map[string]interface{}, key string) string {
	s, _ := args[key].(string)
	return s
}

// needsBase64Wrapping returns true if a command contains characters that are
// likely to cause shell escaping issues when sent through a PTY. When true,
// sshExec wraps the command in a base64-decoded eval to bypass escaping entirely.
//
// After JSON deserialization, the command is a plain Go string with actual
// characters. The heuristic detects scenarios that break PTY passthrough:
// - Both single AND double quotes (nesting makes quoting impossible)
// - Multi-line command with quotes (PTY sends line-by-line, shell may partially execute)
// - Backticks (command substitution, interacts with PTY echo)
func needsBase64Wrapping(command string) bool {
	hasSingle := strings.Contains(command, "'")
	hasDouble := strings.Contains(command, "\"")

	// Both quote types present — high risk of nesting issues in PTY.
	if hasSingle && hasDouble {
		return true
	}

	// Multi-line command (>2 lines) with any quotes — PTY sends each line
	// followed by \n which the shell interprets as "execute". Multi-line
	// commands with quotes often break when split across PTY line boundaries.
	if strings.Count(command, "\n") > 2 && (hasSingle || hasDouble) {
		return true
	}

	// Backticks — command substitution that interacts poorly with PTY echo mode.
	if strings.Contains(command, "`") && (hasSingle || hasDouble) {
		return true
	}

	return false
}
