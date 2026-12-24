package desktopbot

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrJournalOnVM means the step journal path is one of the computer's private
// volumes. The journal is server state. It is not part of a virtual-machine
// snapshot and it is not written under /desktops, /home/desktop, /opt, or
// /usr/local.
var ErrJournalOnVM = errors.New("desktop step journal is server state and is not stored on a virtual machine volume")

// ErrStepOutcomeUnknown means the journal holds a step whose side effect may
// already have run but whose result was never committed. The step is not
// replayed: replaying could send a second mail, push, or charge. A caller
// surfaces this as needs-reconciliation, never as a retryable failure.
var ErrStepOutcomeUnknown = errors.New("desktop step outcome is unknown and is not replayed")

// Step is one completed side effect. The fields are the shape of one future
// Temporal step result: step number, tool, idempotency key, result, and
// whether it is done. This commit does not install Temporal.
type Step struct {
	RunID  string
	Number int
	Tool   string
	Key    string
	Result string
	Done   bool
	// Journaled forces the step into the durable journal even when
	// SideEffect(tool, command) is false. A generic bridge such as cap_mcp can
	// dial a side effect the classifier cannot see, so the caller marks it.
	Journaled bool
	// CompatKeys are older keys for the same logical operation. They are read
	// before a new attempt is allowed, but new rows are written only under Key.
	// This lets a deployment move from call-id keys to semantic keys without
	// losing the side effects journaled by interrupted pre-upgrade runs.
	CompatKeys []string
	// Materialized marks a step whose effect lives in the reply that is
	// published, not on the machine. A delivery is the bytes on the person's
	// message: the journal commits when the tool returns, but the file
	// reaches the person only when that reply is published. A committed row
	// must therefore never suppress the body, or a turn continued after a
	// restart replays the old text and drops the bytes (Bot 1, run_a8eac3bb,
	// 2026-12-10: the PDF was never attached and the person was told the
	// task was only half done).
	Materialized bool
}

// ResumePlan is where a crashed round continues.
// Sentence is always empty: resuming does not call send_to_user.
// Display is the person-facing next step. It loses when it conflicts with a
// completed side effect, which is listed in Blocked.
type ResumePlan struct {
	Start    int
	Sentence string
	Display  string
	Blocked  []string
}

// StepKey is the legacy caller-supplied idempotency key. An existing tool
// call id is the key; otherwise the key is run_id plus a step number. New
// desktop machine side effects use SemanticStepKey as their primary key and
// keep this value only as a compatibility alias.
func StepKey(runID, toolCallID string, number int) string {
	if id := strings.TrimSpace(toolCallID); id != "" {
		return id
	}
	runID = strings.TrimSpace(runID)
	if runID != "" && number > 0 {
		return runID + ":" + strconv.Itoa(number)
	}
	return ""
}

// SemanticStepKey is the stable intra-run idempotency key for a desktop
// machine side effect. Unlike a model tool_call_id, it depends on the effect
// and canonical argument payload, so a recovery turn that emits the same
// logical operation with a fresh call id still replays the journaled result.
// The payload is hashed: secrets in arguments never become the key. Keys are
// scoped to one run because a repeated calendar occurrence or a fresh user
// instruction is a distinct logical effect even when its arguments are equal.
func SemanticStepKey(runID, effect, canonicalArgs string) string {
	runID = strings.TrimSpace(runID)
	effect = strings.TrimSpace(effect)
	canonicalArgs = strings.TrimSpace(canonicalArgs)
	if runID == "" || effect == "" || canonicalArgs == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(canonicalArgs))
	return "desktop-step:v1:" + runID + ":" + effect + ":" + hex.EncodeToString(sum[:])
}

// MaterializedEffect reports that the effect of this tool is materialized on
// the reply that gets published rather than committed on the machine. Such a
// step is journaled, so a recovery brief can name what was produced, but a
// committed row never replays it: the reply that carried the effect may
// never have reached the person.
func MaterializedEffect(tool string) bool {
	return EffectName(tool, "") == "deliver"
}

// SideEffect reports whether a retry of this tool must return the recorded
// result instead of running again. A delivery is journaled like a side
// effect but is not replayed: it is materialized on the reply that is
// published (see MaterializedEffect). GUI/browser/file mutations are
// conservatively treated as effects: a click, keypress, page script, app step,
// file write, upload, or publish may already have submitted or changed the
// machine, even when the model meant it as navigation. Pure viewport/focus
// positioning ("navigate", "window") is intentionally NOT journaled: within a
// multi-site or multi-step run (or after crash recovery), returning to a URL
// or window visited earlier must actually switch the browser/window rather
// than replaying an earlier result string while leaving the viewport on
// another site. Shell commands are inverted: only a narrow,
// single-command read-only allowlist may run again; every other shell command
// is journaled because rm, curl | sh, package managers, and application CLIs
// are indistinguishable from inspection at this layer.
func SideEffect(tool, command string) bool {
	switch EffectName(tool, command) {
	case "send_to_user", "email", "delivery", "deliver", "install", "charge", "git push", "docker compose up",
		"click", "type", "press", "task_run", "script", "upload", "publish", "skill_run",
		"batch", "rich_fill", "app_run", "app_open", "computer", "file_write", "file_edit", "clipboard_set":
		return true
	case "bash":
		return !bashReadOnly(command)
	default:
		return false
	}
}

// bashReadOnly is deliberately narrow. It is not a shell parser; any operator,
// redirection, substitution, pipe, or unknown executable makes the command a
// journaled effect. That bias costs an occasional blocked resume after a crash
// during inspection, and prevents a blind duplicate mutation.
func bashReadOnly(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return true
	}
	if strings.ContainsAny(command, "|;&<>`\n") || strings.Contains(command, "$(") {
		return false
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return true
	}
	exe := fields[0]
	if slash := strings.LastIndex(exe, "/"); slash >= 0 {
		exe = exe[slash+1:]
	}
	switch exe {
	case "pwd", "ls", "cat", "head", "tail", "grep", "rg", "stat", "file", "wc", "echo", "printf", "which", "whoami", "hostname", "date", "uname", "df", "du", "free", "ps", "env", "printenv":
		return true
	case "find", "fd":
		for _, arg := range fields[1:] {
			if findMutationFlag(arg) {
				return false
			}
		}
		return true
	case "git":
		if len(fields) < 2 {
			return true
		}
		switch fields[1] {
		case "status", "log", "diff", "show", "rev-parse", "ls-files", "blame", "describe", "rev-list":
			for _, arg := range fields[2:] {
				// git diff --output=<path> writes the diff to a file; a
				// read-only inspection must not mutate the filesystem.
				if strings.HasPrefix(arg, "--output") {
					return false
				}
			}
			return true
		}
		return false
	case "docker":
		if len(fields) < 2 {
			return true
		}
		switch fields[1] {
		case "ps", "images", "inspect", "logs", "stats", "version", "info":
			return true
		}
		return false
	default:
		return false
	}
}

// findMutationFlag reports one find/fd argument that writes or executes.
// Prefix matching matters: clap-style short flags attach their value
// (fd . -xrm is -x rm) and long flags take an equals sign (--exec=rm), so an
// exact-token scan would miss both forms. -xdev is the exception: it is GNU
// find's read-only mount-boundary flag, not fd's exec switch.
func findMutationFlag(arg string) bool {
	if arg == "-xdev" {
		return false
	}
	for _, prefix := range []string{"-delete", "-exec", "-ok", "-fls", "-fprintf", "-x", "-X", "--exec"} {
		if strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}

// EffectName is the tool stored on the step row.
func EffectName(tool, command string) string {
	folded := strings.ToLower(strings.TrimSpace(tool))
	switch folded {
	case "send_to_user":
		return "send_to_user"
	case "email", "mailbox", "mailbox_send", "mailbox_delete":
		return "email"
	case "delivery":
		return "delivery"
	case "install":
		return "install"
	case "charge", "payment", "pay", "扣款":
		return "charge"
	case "git push":
		return "git push"
	case "docker compose up", "docker-compose up":
		return "docker compose up"
	case "bash":
		if hasGitPush(command) {
			return "git push"
		}
		if hasComposeUp(command) {
			return "docker compose up"
		}
		return "bash"
	default:
		if hasGitPush(tool) || hasGitPush(command) {
			return "git push"
		}
		if hasComposeUp(tool) || hasComposeUp(command) {
			return "docker compose up"
		}
		return folded
	}
}

// ResumeFrom is the step after the last completed one. No completed step
// starts at 1. A failed step is not completed, so it can be tried again.
func ResumeFrom(steps []Step) int {
	maxDone := 0
	for _, step := range steps {
		if step.Done && step.Number > maxDone {
			maxDone = step.Number
		}
	}
	if maxDone == 0 {
		return 1
	}
	return maxDone + 1
}

// ResumeExecution starts after the last completed step. The progress file
// still supplies the person-facing line. A line that would repeat a completed
// send or deploy is blocked, and the plan never carries a sentence to send.
func ResumeExecution(fileText string, copy Sections, steps []Step) ResumePlan {
	plan := ResumePlan{
		Start:    ResumeFrom(steps),
		Sentence: "",
		Display:  ResumeFromNextStep(fileText, copy),
	}
	progress := fileText + "\n" + plan.Display
	seen := map[string]struct{}{}
	for _, step := range steps {
		// A materialized effect is never blocked here: the reply that
		// carried it may never have been published, so the continuation has
		// to deliver again rather than treat the file as done.
		if !step.Done || strings.TrimSpace(step.Key) == "" || !SideEffect(step.Tool, "") || MaterializedEffect(step.Tool) {
			continue
		}
		if !ProgressRepeatsDone(progress, step.Tool) {
			continue
		}
		if _, ok := seen[step.Key]; ok {
			continue
		}
		seen[step.Key] = struct{}{}
		plan.Blocked = append(plan.Blocked, step.Key)
	}
	plan.Sentence = ""
	return plan
}

// ProgressRepeatsDone reports that the progress line would do a side effect
// that the step record already completed. The step record wins.
func ProgressRepeatsDone(progress, tool string) bool {
	folded := strings.ToLower(progress)
	switch EffectName(tool, "") {
	case "email":
		return strings.Contains(folded, "email") || strings.Contains(folded, "mailbox") || strings.Contains(progress, "邮件")
	case "git push":
		return strings.Contains(folded, "git push") || strings.Contains(progress, "推送")
	case "docker compose up":
		return strings.Contains(folded, "compose") || strings.Contains(progress, "部署")
	case "install":
		return strings.Contains(progress, "安装") || strings.Contains(progress, "部署")
	case "charge":
		return strings.Contains(folded, "pay") || strings.Contains(folded, "charge") || strings.Contains(progress, "扣")
	case "send_to_user", "delivery":
		return strings.Contains(folded, "send") || strings.Contains(progress, "发送") || strings.Contains(progress, "投递")
	default:
		return false
	}
}

// JournalOnVM reports that path sits on a computer volume. A service database
// on one Hub disk is not such a path. A local sqlite file is not a cluster.
func JournalOnVM(path string) bool {
	slash := strings.ToLower(filepath.ToSlash(path))
	if slash == "" {
		return false
	}
	for _, volume := range []string{"/desktops/", "/home/desktop/", "/opt/", "/usr/local/"} {
		if strings.Contains(slash, volume) {
			return true
		}
	}
	return false
}

// TemporalThisCommit reports that this commit does not install the Temporal
// Go SDK, vendor a server, or start one. Cross-server resume in this commit
// is another process opening the same service database.
func TemporalThisCommit() bool { return false }
