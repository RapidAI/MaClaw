package sshtool

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// ownerScope resolves the owner scope for one tool call. An explicitly
// scoped but empty owner means an isolated runtime: fail closed rather than
// fall back to ownerless access. An unscoped empty owner is the legacy
// single-owner mode; ownerless sessions and tasks exact-match each other.
func ownerScope(deps SSHToolDeps) (string, error) {
	if deps.OwnerPresent && strings.TrimSpace(deps.PolicyOwnerID) == "" {
		return "", fmt.Errorf("ssh failed: runtime owner is missing; isolated runtime will not fall back to desktop loop")
	}
	return deps.PolicyOwnerID, nil
}

// foreignSessionReason rejects use of a session this owner did not open.
// Ownerless legacy calls skip the check; a missing session is left for the
// caller to report.
func foreignSessionReason(mgr *remote.SSHSessionManager, sessionID, ownerID string) string {
	if mgr == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(ownerID) == "" {
		return ""
	}
	session, ok := mgr.Get(sessionID)
	if !ok || session == nil || remote.SSHSessionOwnerMatches(session.OwnerID, ownerID) {
		return ""
	}
	return "SSH 会话不属于当前对话。请 connect 建立本对话自己的会话。"
}

// SSHWaitTask blocks until a background task reaches a terminal status or
// the timeout elapses, polling check_task at a fixed interval.
func SSHWaitTask(deps SSHToolDeps, args map[string]interface{}) string {
	bgTaskMgr := deps.BGTaskMgr
	if bgTaskMgr == nil {
		return "error: no SSH background task manager"
	}
	ownerID, scopeErr := ownerScope(deps)
	if scopeErr != nil {
		return scopeErr.Error()
	}
	taskID, _ := args["task_id"].(string)
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "error: wait_task requires task_id"
	}
	if err := bgTaskMgr.AuthorizeTaskOwner(taskID, ownerID); err != nil {
		return fmt.Sprintf("wait_task failed: %v", err)
	}
	tailLines := boundedIntArg(args, "tail_lines", 50, 1, 1000)
	timeout := boundedIntArg(args, "timeout", 60, 5, 600)
	deadline := time.Now().Add(time.Duration(timeout) * time.Second)
	for checks := 1; ; checks++ {
		result, err := bgTaskMgr.CheckTaskForOwner(taskID, tailLines, ownerID)
		if err != nil {
			return fmt.Sprintf("wait_task failed: %v%s", err, sshBackgroundTaskSnapshot(bgTaskMgr, taskID, ownerID))
		}
		if result == nil {
			return "wait_task failed: empty task status"
		}
		formatted := formatSSHBackgroundTaskStatus(result)
		// Only truly terminal states end the wait: "unknown" means the remote
		// check itself failed (transient SSH trouble) while the process may still
		// be running. Exiting there would defeat the blocking wait.
		if result.Status.IsCompleted() || result.Status.IsFailed() || result.Status.IsKilled() {
			if deps.OnTaskTerminal != nil {
				deps.OnTaskTerminal()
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

func sshBackgroundTaskSnapshot(bgTaskMgr *remote.SSHBackgroundTaskManager, taskID, ownerID string) string {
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

func formatSSHBackgroundTaskStatus(result *remote.BackgroundTaskStatus) string {
	if result == nil {
		return ""
	}
	statusEmoji := "[running]"
	switch {
	case result.Status.IsActive():
		statusEmoji = "[running]"
	case strings.EqualFold(result.Status.String(), "completed"):
		statusEmoji = "[completed]"
	case strings.EqualFold(result.Status.String(), "failed"):
		statusEmoji = "[failed]"
	case strings.EqualFold(result.Status.String(), "killed"):
		statusEmoji = "[killed]"
	default:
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
