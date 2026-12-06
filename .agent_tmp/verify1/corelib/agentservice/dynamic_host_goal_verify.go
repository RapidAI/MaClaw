package agentservice

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/goal"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// cloudGoalVerificationTimeout bounds one host-run verification command. It
// is the shared per-command budget, so this host measures a plan exactly the
// way the desktop measures it.
const cloudGoalVerificationTimeout = goal.VerificationCommandTimeout

// cloudGoalVerificationHost measures a cloud goal's declared checks.
//
// The cloud runs commands through its reviewed host shell: the same hard
// blocks every host shell surface applies, plus this host's own workspace and
// capability rules. A command this host refuses is unmeasured, never a
// failure -- "the host will not run it" is not evidence that the work is
// wrong.
type cloudGoalVerificationHost struct {
	callbacks *coreAgentCallbacks
	principal Principal
}

// cloudGoalVerificationHostFor returns the host seam for the goal tool, or
// nil when this host cannot run commands at all. A host with no seam grades
// the goal on the deliverable alone, which is what the cloud did before.
func (c *coreAgentCallbacks) cloudGoalVerificationHostFor() *cloudGoalVerificationHost {
	if c == nil || c.goals == nil || strings.TrimSpace(c.workspace) == "" || !c.canUseLocalBash() {
		return nil
	}
	return &cloudGoalVerificationHost{callbacks: c, principal: c.principal}
}

// RejectVerificationCommand reports why this host will not run a command, or
// "" when it may run.
//
// The planning turn asks before the plan is stored, so a check this host
// would never run never reaches the goal. The model is told at plan time
// and can declare another command.
func (h *cloudGoalVerificationHost) RejectVerificationCommand(command string) string {
	if h == nil || h.callbacks == nil {
		return "宿主不可用"
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return "验证命令为空"
	}
	if rejection, rejected := coretool.RejectShellCommandOutsideHostCapability(command); rejected {
		return rejection
	}
	return ""
}

// RunVerificationCommand runs the declared command and reports what the host
// measured.
//
// The reviewed host shell runs in the session workspace, which is the only
// directory this host binds a goal to. A goal that names another project
// directory is left unmeasured rather than checked in the wrong place.
func (h *cloudGoalVerificationHost) RunVerificationCommand(ctx context.Context, command, workingDir string) (goal.CommandResult, error) {
	if h == nil || h.callbacks == nil {
		return goal.CommandResult{}, fmt.Errorf("宿主不可用")
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return goal.CommandResult{}, fmt.Errorf("空的验证命令")
	}
	if rejection := h.RejectVerificationCommand(command); rejection != "" {
		return goal.CommandResult{Measured: false, Err: "验证命令被安全策略拒绝：" + rejection}, nil
	}
	if dir := strings.TrimSpace(workingDir); dir != "" && !sameCloudWorkspace(dir, h.callbacks.workspace) {
		return goal.CommandResult{Measured: false, Err: "验证命令的项目目录与宿主工作区不一致，未实测"}, nil
	}
	if err := ctx.Err(); err != nil {
		// The host's own budget ran out. That is not the work failing, and
		// the reason has to say so: "cancelled" would blame the wrong thing.
		return goal.CommandResult{Measured: false, Err: "宿主核验时间预算用尽，本条未实测"}, nil
	}
	out, exitCode, ran, err := h.callbacks.ExecuteReviewedHostShellCommand(ctx, h.principal, command, cloudGoalVerificationTimeout)
	switch {
	case err != nil:
		// The host could not run it: a refusal, a timeout, or a missing
		// capability. That is an absence, not a failure.
		return goal.CommandResult{Output: out, Measured: false, Err: err.Error()}, nil
	case !ran:
		return goal.CommandResult{Output: out, Measured: false, Err: "验证命令未能启动"}, nil
	case exitCode == 0:
		return goal.CommandResult{ExitCode: 0, Output: out, Measured: true}, nil
	default:
		return goal.CommandResult{ExitCode: exitCode, Output: out, Measured: true}, nil
	}
}

// sameCloudWorkspace compares two directories the way this host does:
// cleaned, and case-insensitively on Windows.
func sameCloudWorkspace(dir, workspace string) bool {
	a := filepath.Clean(strings.TrimSpace(dir))
	b := filepath.Clean(strings.TrimSpace(workspace))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
