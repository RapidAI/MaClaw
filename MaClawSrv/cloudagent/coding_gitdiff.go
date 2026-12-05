package cloudagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingagent"
)

// The cloud git_diff tool.
//
// The desktop coding agent has a git_diff tool for the final self-check
// ("完成前自检改动范围"); the cloud agent had none. It could only reach a
// diff through the model-facing bash tool, which the read-only child
// vocabulary never allows and which a reviewer child cannot use at all.
//
// The tool is read-only by construction: the argv is fixed here, the path is
// resolved inside the jail, and nothing on this path can stage, commit or
// write. The wording, the untracked block and the truncation rule come from
// the shared contract, so the same change reads the same on both surfaces.

const (
	// cloudGitDiffTimeout bounds one diff. The desktop uses 30s for the
	// same tool.
	cloudGitDiffTimeout = 30 * time.Second
	// cloudGitDiffCaptureLimit bounds what one diff may buffer. It sits one
	// byte above the shared output cap, so the shared truncation marker
	// still describes exactly what the caller sees while the server never
	// holds a whole diff in memory.
	cloudGitDiffCaptureLimit = codingagent.GitDiffOutputCap + 1
	// cloudGitProbeCaptureLimit bounds the small work-tree probe.
	cloudGitProbeCaptureLimit = 4096
	// cloudGitUntrackedCaptureLimit bounds the untracked file list. The
	// desktop list is unbounded; the cloud caps it so a checkout with tens
	// of thousands of new files cannot eat the server's memory.
	cloudGitUntrackedCaptureLimit = 256 << 10
)

// execGitDiff answers "what changed in the work tree".
func (rt *Runtime) execGitDiff(ctx context.Context, root, argsJSON string) (string, bool) {
	var body struct {
		Path   string `json:"path"`
		Staged bool   `json:"staged"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &body); err != nil {
		return "参数无效", true
	}
	// An empty path or "." is the root itself; resolveInJail refuses both by
	// design, so the listing rule applies here too.
	dir, err := cloudListTarget(root, body.Path)
	if err != nil {
		return err.Error(), true
	}
	text, nonGit, err := codingagent.GitDiffInspect(ctx, cloudGitDiffRunner{}, dir, body.Staged)
	if err != nil {
		if nonGit {
			// A workspace without a repository is not a failure: there was
			// simply nothing to diff.
			return codingagent.GitDiffNonGitSummary(cloudGitDiffLabel(body.Path)), false
		}
		return err.Error(), true
	}
	return codingagent.GitDiffTruncateIfLarge(text), false
}

// cloudGitDiffLabel names the target in the answer without leaking the
// server's directory layout.
func cloudGitDiffLabel(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "." {
		return "the workspace root"
	}
	return raw
}

// cloudGitDiffRunner runs the read-only git commands behind git_diff.
//
// The argv is fixed here, so no model input reaches git: the only variable
// is the jail-resolved directory the process runs in.
type cloudGitDiffRunner struct{}

func (cloudGitDiffRunner) Diff(ctx context.Context, dir string, staged bool) (string, error) {
	// --no-ext-diff and --no-textconv keep a repository-authored diff driver
	// or textconv filter from running code while the cloud inspects a clone
	// it did not write. The desktop runs in the user's own checkout and keeps
	// its plain command.
	args := []string{"-c", noHooks, "-c", "core.pager=cat", "diff", "--no-ext-diff", "--no-textconv", "--", "."}
	if staged {
		args = []string{"-c", noHooks, "-c", "core.pager=cat", "diff", "--no-ext-diff", "--no-textconv", "--staged", "--", "."}
	}
	result := runCloudGitCapture(ctx, dir, cloudGitDiffCaptureLimit, args...)
	if result.err != nil {
		return "", errors.New(codingagent.GitDiffFailedMessage(cloudGitFailureDetail(result.stderr, result.err)))
	}
	return codingagent.GitDiffJoinOutput(result.stdout, result.stderr), nil
}

// cloudGitFailureDetail is what a failed git command reports: the warning
// block git printed, or the command's own error when it printed nothing.
func cloudGitFailureDetail(stderr string, err error) string {
	if detail := strings.TrimSpace(stderr); detail != "" {
		return detail
	}
	if err != nil {
		return strings.TrimSpace(err.Error())
	}
	return ""
}

func (cloudGitDiffRunner) UntrackedFiles(ctx context.Context, dir string) ([]string, error) {
	result := runCloudGitCapture(ctx, dir, cloudGitUntrackedCaptureLimit,
		"-c", noHooks, "ls-files", "--others", "--exclude-standard", "--", ".")
	if result.err != nil {
		return nil, fmt.Errorf("git ls-files 失败：%v %s", result.err, strings.TrimSpace(result.stderr))
	}
	files := strings.Split(strings.TrimSpace(result.stdout), "\n")
	if result.truncated {
		// The list was cut short. Say so, instead of letting a reader take
		// it for the whole list.
		files = append(files, codingagent.GitDiffUntrackedTruncated)
	}
	return files, nil
}

func (cloudGitDiffRunner) WorkTree(ctx context.Context, dir string) (bool, string, error) {
	result := runCloudGitCapture(ctx, dir, cloudGitProbeCaptureLimit,
		"-c", noHooks, "rev-parse", "--is-inside-work-tree")
	if result.err != nil {
		return false, strings.TrimSpace(result.stderr), result.err
	}
	return strings.TrimSpace(result.stdout) == "true", result.stdout, nil
}

// runCloudGitCapture runs one read-only git command and keeps stdout and
// stderr apart: the diff body is git's stdout, a warning stays a warning.
// The desktop shell wrapper presents the two the same way.
//
// limit bounds each buffered stream. The bytes past it are read and
// discarded, so git never blocks on a full buffer and never sees a broken
// pipe.
func runCloudGitCapture(ctx context.Context, dir string, limit int, args ...string) gitCommandResult {
	return gitCommand(ctx, gitCommandSpec{
		dir:      dir,
		env:      gitEnv(nil),
		timeout:  cloudGitDiffTimeout,
		separate: true,
		treeKill: true,
		limit:    limit,
	}, args...)
}
