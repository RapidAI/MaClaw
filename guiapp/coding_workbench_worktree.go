package guiapp

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// codingWorktreeGitTimeout bounds the repository-mutating git calls behind an
// isolated checkout (worktree add/remove/prune, branch -D). remote.RunGit has
// no deadline, so when a sibling writer holds the shared .git metadata lock —
// or when a large checkout makes `Preparing worktree` genuinely slow — the
// approved plan stalls before its first model call for as long as the lock is
// held. 90s is well above a healthy worktree add on a large repo yet still
// bounded: past it the turn falls back to waiting on the primary directory
// (surfacing waiting_writer) instead of hanging silently.
var codingWorktreeGitTimeout = 90 * time.Second

// runCodingWorkbenchGit runs one repo-mutating git command with a bounded
// context so a held lock or a wedged checkout cannot stall the turn
// indefinitely.
var runCodingWorkbenchGit = func(repoPath string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), codingWorktreeGitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repoPath}, args...)...)
	output, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("git %s timed out after %s", strings.Join(args, " "), codingWorktreeGitTimeout)
	}
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(output)))
	}
	return nil
}

// Worktree modes for pure-coding multi-step execution.
//   - auto: isolate only when a parallel wave needs write-capable steps (default)
//   - always: every non-explore step runs in a git worktree then merges back
//   - off: never use worktrees
const (
	codingWorktreeModeAuto   = "auto"
	codingWorktreeModeAlways = "always"
	codingWorktreeModeOff    = "off"
)

// codingWorkbenchWorktree is one isolated git worktree for a plan step.
type codingWorkbenchWorktree struct {
	GitRoot     string
	Path        string // worktree checkout root
	ProjectPath string // effective project path inside worktree (may equal Path)
	Branch      string
	StepIndex   int
	Label       string
	created     bool
	committed   bool
}

var codingWorkbenchWorktreeMu sync.Mutex

// codingWorkbenchLiveWorktrees records every worktree checkout created by
// createCodingWorkbenchWorktree that has not yet been released by cleanup.
// Membership begins while create still holds codingWorkbenchWorktreeMu — so a
// path is live before the checkout is observable to a concurrent prune — and
// ends in cleanup under the same mutex. pruneCodingWorkbenchWorktrees consults
// this set (under that mutex) so it can never remove a checkout another task
// is still executing in, regardless of which session triggered the prune.
var codingWorkbenchLiveWorktrees sync.Map // normalizeCodingRuntimeRef(path) -> struct{}

func codingWorkbenchMarkLive(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	codingWorkbenchLiveWorktrees.Store(normalizeCodingRuntimeRef(path), struct{}{})
}

func codingWorkbenchMarkDead(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	codingWorkbenchLiveWorktrees.Delete(normalizeCodingRuntimeRef(path))
}

func codingWorkbenchIsLive(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, ok := codingWorkbenchLiveWorktrees.Load(normalizeCodingRuntimeRef(path))
	return ok
}

func normalizeCodingWorktreeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case codingWorktreeModeAlways, "on", "yes", "true":
		return codingWorktreeModeAlways
	case codingWorktreeModeOff, "none", "disable", "disabled", "false":
		return codingWorktreeModeOff
	case codingWorktreeModeAuto, "", "default":
		return codingWorktreeModeAuto
	default:
		return codingWorktreeModeAuto
	}
}

func (h *IMMessageHandler) getStickyCodingWorktreeMode(userID string) string {
	if h == nil {
		return codingWorktreeModeAuto
	}
	mem := h.getStickyCodingWorkbenchMemory(userID)
	return normalizeCodingWorktreeMode(mem.WorktreeMode)
}

func (h *IMMessageHandler) setStickyCodingWorktreeMode(userID, mode string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	mode = normalizeCodingWorktreeMode(mode)
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.WorktreeMode = mode
	})
}

// shouldUseCodingWorktree decides whether a plan step should run in isolation.
// explore-only steps never need write isolation; implement/fix steps may.
//
// waveSize is the TaskRunner's actual concurrent wave size for this invocation
// (1 = alone, >1 = true parallel). Prefer this over dependsOn heuristics.
// maxParallel remains a cap hint when waveSize is 0 (unknown/legacy callers).
func shouldUseCodingWorktree(mode string, planned bool, title, description string, maxParallel, waveSize int, dependsOn []int) bool {
	mode = normalizeCodingWorktreeMode(mode)
	if mode == codingWorktreeModeOff {
		return false
	}
	// Explore/read-only steps stay on the main tree (cheap, no merge risk).
	if isCodingPlanExploreOnlyStep(title, description) {
		return false
	}
	if mode == codingWorktreeModeAlways {
		return true // isolate every write step
	}
	// auto: only when this step actually shares a parallel wave with others.
	if !planned {
		return false
	}
	if waveSize > 1 {
		return true
	}
	if waveSize == 1 {
		return false // runner says alone
	}
	// Legacy fallback when WaveSize not set: independent + MaxParallel>1.
	if maxParallel <= 1 {
		return false
	}
	return len(dependsOn) == 0
}

func isCodingPlanExploreOnlyStep(title, description string) bool {
	title = strings.ToLower(strings.TrimSpace(title))
	desc := strings.ToLower(strings.TrimSpace(description))
	if i := strings.Index(desc, "\n\n## overall request"); i >= 0 {
		desc = strings.TrimSpace(desc[:i])
	}
	blob := title + " " + desc
	// Write / verify keywords win: an "inspect then implement" step is not
	// explore-only. Chinese false friends (编译器/构建工具) are handled in
	// codingPlanKeywordMatch so env preflight text is not misclassified.
	for _, kw := range []string{
		"implement", "实现", "编码", "fix", "修复", "write", "edit",
		"verify", "test", "build", "验证", "测试", "构建", "编译", "验收",
	} {
		if codingPlanKeywordMatch(blob, kw) {
			return false
		}
	}
	for _, kw := range []string{
		"explor", "探查", "定位", "map ", "read", "阅读", "survey",
		"了解", "分析现状", "inspect", "locate",
		// Prefer check/preflight phrases over bare "环境"/"目录" (too broad).
		"检查", "check ", "preflight", "workdir", "work dir",
		"环境检查", "目录检查", "工具版本", "tool version", "toolchain",
		"远端环境", "远程环境", "remote env",
	} {
		if codingPlanKeywordMatch(blob, kw) {
			return true
		}
	}
	return false
}

// codingPlanFalseFriendSuffix maps write/build keywords to suffixes that form
// a longer non-action compound (e.g. 编译+器 → 编译器, 构建+工具 → 构建工具).
var codingPlanFalseFriendSuffix = map[string]string{
	"编译": "器",
	"构建": "工具",
}

// codingPlanKeywordMatch is like strings.Contains but skips Chinese false
// friends that would hard-block env-check steps (编译器 / 构建工具).
func codingPlanKeywordMatch(blob, kw string) bool {
	if kw == "" || blob == "" {
		return false
	}
	suffix, hasFalseFriend := codingPlanFalseFriendSuffix[kw]
	if !hasFalseFriend {
		return strings.Contains(blob, kw)
	}
	start := 0
	for {
		i := strings.Index(blob[start:], kw)
		if i < 0 {
			return false
		}
		i += start
		if strings.HasPrefix(blob[i+len(kw):], suffix) {
			start = i + len(kw)
			continue
		}
		return true
	}
}

// createCodingWorkbenchWorktree creates a detached branch worktree under the
// system temp dir (maclaw-coding-worktrees). Returns nil,nil when the project
// is not a usable git repo (caller should fall back to main path).
func createCodingWorkbenchWorktree(projectPath string, stepIndex int, label string) (*codingWorkbenchWorktree, error) {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return nil, fmt.Errorf("empty project path")
	}
	abs, err := filepath.Abs(projectPath)
	if err != nil {
		return nil, err
	}
	// Refuse to create worktrees inside another worktree path (nested isolation).
	if strings.Contains(filepath.ToSlash(abs), "maclaw-coding-worktrees") {
		return nil, fmt.Errorf("refusing nested coding worktree under %s", abs)
	}
	gitRoot, ok := remote.DetectGitWorkspaceRoot(abs)
	if !ok {
		return nil, nil // not a git repo
	}
	if !remote.GitRepoHasCommits(gitRoot) {
		return nil, nil
	}

	label = remote.SanitizeWorkspaceName(label)
	if label == "" {
		label = fmt.Sprintf("t%d", stepIndex)
	}
	id := fmt.Sprintf("%d-%d-%s", stepIndex, time.Now().UnixNano()%1e9, label)
	if len(id) > 48 {
		id = id[:48]
	}
	branch := "maclaw/coding-" + id
	rootDir := filepath.Join(os.TempDir(), "maclaw-coding-worktrees")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir worktree root: %w", err)
	}
	wtPath := filepath.Join(rootDir, remote.SanitizeWorkspaceName(id))

	codingWorkbenchWorktreeMu.Lock()
	defer codingWorkbenchWorktreeMu.Unlock()

	_ = os.RemoveAll(wtPath)
	// Best-effort: drop leftover branch from a previous crash with same id (rare).
	_ = runCodingWorkbenchGit(gitRoot, "branch", "-D", branch)
	// Prune stale worktree metadata so "already registered" cannot block add.
	_ = runCodingWorkbenchGit(gitRoot, "worktree", "prune")

	discardPartial := func() {
		// A killed add can leave a half-filled directory registered with git.
		// Remove the directory, drop the registration, and drop the branch
		// before any retry or before returning the error.
		_ = os.RemoveAll(wtPath)
		_ = runCodingWorkbenchGit(gitRoot, "worktree", "prune")
		_ = runCodingWorkbenchGit(gitRoot, "branch", "-D", branch)
	}
	if err := runCodingWorkbenchGit(gitRoot, "worktree", "add", "-b", branch, wtPath, "HEAD"); err != nil {
		// One retry after force-remove path + prune (Windows file lock races).
		discardPartial()
		if err2 := runCodingWorkbenchGit(gitRoot, "worktree", "add", "-b", branch, wtPath, "HEAD"); err2 != nil {
			discardPartial()
			return nil, fmt.Errorf("git worktree add: %w", err2)
		}
	}

	// Map project subpath if user opened a subdirectory of the repo.
	prepared := wtPath
	if rel, relErr := filepath.Rel(gitRoot, abs); relErr == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		prepared = filepath.Join(wtPath, rel)
		if err := os.MkdirAll(prepared, 0o755); err != nil {
			_ = runCodingWorkbenchGit(gitRoot, "worktree", "remove", "--force", wtPath)
			_ = os.RemoveAll(wtPath)
			_ = runCodingWorkbenchGit(gitRoot, "branch", "-D", branch)
			return nil, err
		}
	}

	// Mark the checkout live before the create mutex releases so a concurrent
	// prune can never observe the worktree entry on disk without also seeing
	// it in codingWorkbenchLiveWorktrees.
	codingWorkbenchMarkLive(wtPath)
	log.Printf("[coding-worktree] created step=%d branch=%s path=%s", stepIndex, branch, prepared)
	return &codingWorkbenchWorktree{
		GitRoot:     gitRoot,
		Path:        wtPath,
		ProjectPath: prepared,
		Branch:      branch,
		StepIndex:   stepIndex,
		Label:       label,
		created:     true,
	}, nil
}

func (w *codingWorkbenchWorktree) hasLocalChanges() (dirty bool, ok bool) {
	if w == nil || !w.created {
		return false, true
	}
	if w.committed {
		return true, true
	}
	if strings.TrimSpace(w.Path) == "" {
		return false, false
	}
	status, err := remote.RunGitOutput(w.Path, "status", "--porcelain")
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(status) != "", true
}

// mergeBack commits worktree changes (if any) and integrates into the main tree.
// It requires a clean primary checkout and uses a controlled cherry-pick so Git
// remains the only conflict-resolution authority.
func (w *codingWorkbenchWorktree) mergeBack(mainProjectPath string, declaredWrites ...[]string) (merged bool, summary string, err error) {
	if w == nil || !w.created {
		return false, "", nil
	}
	codingWorkbenchWorktreeMu.Lock()
	defer codingWorkbenchWorktreeMu.Unlock()

	// Stage + commit in worktree if dirty. Retain an already committed rejected
	// worktree so it can be explicitly inspected or retried later.
	status, stErr := remote.RunGitOutput(w.Path, "status", "--porcelain")
	if stErr != nil {
		return false, "", fmt.Errorf("worktree status: %w", stErr)
	}
	if strings.TrimSpace(status) == "" && !w.committed {
		return false, "worktree clean (no file changes to merge)", nil
	}
	if !w.committed {
		_ = remote.RunGit(w.Path, "add", "-A")
		msg := fmt.Sprintf("coding workbench T%d: %s", w.StepIndex, strings.TrimSpace(w.Label))
		if strings.TrimSpace(w.Label) == "" {
			msg = fmt.Sprintf("coding workbench T%d", w.StepIndex)
		}
		if err := remote.RunGit(w.Path, "commit", "-m", msg, "--no-verify"); err != nil {
			status2, _ := remote.RunGitOutput(w.Path, "status", "--porcelain")
			if strings.TrimSpace(status2) == "" {
				return false, "worktree changes not commit-able (ignored?)", nil
			}
			return false, "", fmt.Errorf("worktree commit: %w", err)
		}
		w.committed = true
	}
	hash, _ := remote.RunGitOutput(w.Path, "rev-parse", "--short", "HEAD")
	hash = strings.TrimSpace(hash)

	mainRoot := w.GitRoot
	if mainProjectPath != "" {
		if root, ok := remote.DetectGitWorkspaceRoot(mainProjectPath); ok {
			mainRoot = root
		}
	}

	// Changed files in the worktree tip commit (vs parent).
	filesOut, filesErr := remote.RunGitOutput(w.Path, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD")
	if filesErr != nil || strings.TrimSpace(filesOut) == "" {
		// Fallback: all non-clean paths before commit already staged — use show.
		filesOut, _ = remote.RunGitOutput(w.Path, "show", "--pretty=format:", "--name-only", "HEAD")
	}
	var changed []string
	for _, line := range strings.Split(filesOut, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			changed = append(changed, line)
		}
	}
	if len(changed) == 0 {
		return false, "worktree commit had no file list", nil
	}
	if len(declaredWrites) > 0 {
		if err := validateCodingWorkbenchChangedFiles(w.GitRoot, changed, declaredWrites[0]); err != nil {
			return false, "", err
		}
	}

	mainStatus, _ := remote.RunGitOutput(mainRoot, "status", "--porcelain")
	mainClean := strings.TrimSpace(mainStatus) == ""
	if !mainClean {
		return false, "", fmt.Errorf("primary workspace is dirty; refusing worktree merge")
	}
	if err := remote.RunGit(mainRoot, "cherry-pick", "--allow-empty", w.Branch); err != nil {
		_ = remote.RunGit(mainRoot, "cherry-pick", "--abort")
		return false, "", fmt.Errorf("controlled worktree cherry-pick failed: %w", err)
	}
	return true, fmt.Sprintf("merged worktree T%d (%s) via controlled cherry-pick %s (%d files)", w.StepIndex, w.Branch, hash, len(changed)), nil
}

// validateCodingWorkbenchChangedFiles binds actual Git output to the write-set
// frozen in the Runtime Attempt. A worktree that modifies an undeclared path
// may not enter the primary checkout.
func validateCodingWorkbenchChangedFiles(projectRoot string, changed, declared []string) error {
	scope := codingruntime.WriteScope{Mode: "local", ProjectRef: projectRoot}
	set, err := codingruntime.NormalizeWriteSet(scope, declared)
	if err != nil || set.Unknown {
		return fmt.Errorf("worktree changed files cannot be checked against declared write set")
	}
	for _, path := range changed {
		candidate, err := codingruntime.NormalizeWriteSet(scope, []string{path})
		if err != nil || len(candidate.Claims) != 1 {
			return fmt.Errorf("worktree changed file %q is invalid", path)
		}
		allowed := false
		for _, claim := range set.Claims {
			if codingWorkbenchWriteClaimContains(claim, candidate.Claims[0]) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("worktree changed undeclared path %q", candidate.Claims[0].Path)
		}
	}
	return nil
}

func codingWorkbenchWriteClaimContains(declared, changed codingruntime.WriteClaim) bool {
	if strings.EqualFold(declared.Path, changed.Path) {
		return true
	}
	if !declared.Directory {
		return false
	}
	base := strings.Trim(strings.ReplaceAll(declared.Path, "\\", "/"), "/")
	path := strings.Trim(strings.ReplaceAll(changed.Path, "\\", "/"), "/")
	if base == "" || base == "." {
		return path != "" && path != "."
	}
	return strings.HasPrefix(strings.ToLower(path), strings.ToLower(base)+"/")
}

// cleanup removes the worktree and branch. Safe to call multiple times.
// If keepOnDisk is true, only detaches registration (for conflict inspection).
func (w *codingWorkbenchWorktree) cleanup(keepOnDisk bool) {
	if w == nil || !w.created {
		return
	}
	codingWorkbenchWorktreeMu.Lock()
	defer codingWorkbenchWorktreeMu.Unlock()
	if keepOnDisk {
		log.Printf("[coding-worktree] keep on disk for inspection: %s branch=%s", w.Path, w.Branch)
		w.created = false
		return
	}
	if w.GitRoot != "" && w.Path != "" {
		_ = remote.RunGit(w.GitRoot, "worktree", "remove", "--force", w.Path)
		_ = os.RemoveAll(w.Path)
		if w.Branch != "" {
			_ = remote.RunGit(w.GitRoot, "branch", "-D", w.Branch)
		}
		_ = remote.RunGit(w.GitRoot, "worktree", "prune")
		codingWorkbenchMarkDead(w.Path)
	}
	w.created = false
	log.Printf("[coding-worktree] cleaned step=%d branch=%s", w.StepIndex, w.Branch)
}

// remapWorktreePaths rewrites absolute paths under worktree root to main project paths.
func remapWorktreePaths(paths []string, worktreeProject, mainProject string) []string {
	if len(paths) == 0 {
		return paths
	}
	worktreeProject = filepath.Clean(worktreeProject)
	mainProject = filepath.Clean(mainProject)
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if rel, err := filepath.Rel(worktreeProject, clean); err == nil && !strings.HasPrefix(rel, "..") {
			out = append(out, filepath.Join(mainProject, rel))
			continue
		}
		// Also try worktree root vs project subpath.
		out = append(out, p)
	}
	return uniqueSortedSubAgentStrings(out)
}

// remapWorktreeDiffStat rewrites per-file diff paths along with the audit
// lists so the final structured table does not expose the temporary worktree.
func remapWorktreeDiffStat(stat *SubAgentDiffStat, worktreeProject, mainProject string) *SubAgentDiffStat {
	if stat == nil || len(stat.FileStats) == 0 {
		return stat
	}
	out := *stat
	out.FileStats = make([]SubAgentFileDiffStat, 0, len(stat.FileStats))
	for _, file := range stat.FileStats {
		paths := remapWorktreePaths([]string{file.Path}, worktreeProject, mainProject)
		if len(paths) > 0 {
			file.Path = paths[0]
		}
		out.FileStats = append(out.FileStats, file)
	}
	return &out
}

// listCodingWorkbenchWorktrees lists maclaw coding worktrees for a git root.
func listCodingWorkbenchWorktrees(projectPath string) (string, error) {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return "", fmt.Errorf("empty project path")
	}
	gitRoot, ok := remote.DetectGitWorkspaceRoot(projectPath)
	if !ok {
		return "Not a git repository — worktrees unavailable.", nil
	}
	out, err := remote.RunGitOutput(gitRoot, "worktree", "list", "--porcelain")
	if err != nil {
		// fallback plain list
		out, err = remote.RunGitOutput(gitRoot, "worktree", "list")
		if err != nil {
			return "", err
		}
	}
	var b strings.Builder
	b.WriteString("## Git worktrees\n\n")
	b.WriteString("```\n")
	b.WriteString(out)
	b.WriteString("\n```\n")
	// Highlight maclaw coding worktrees under temp.
	tmpRoot := filepath.Join(os.TempDir(), "maclaw-coding-worktrees")
	b.WriteString("\nCoding worktree root: `")
	b.WriteString(tmpRoot)
	b.WriteString("`\n")
	return b.String(), nil
}

// pruneCodingWorkbenchWorktrees removes orphaned maclaw/coding-* worktrees.
func pruneCodingWorkbenchWorktrees(projectPath string) (string, error) {
	projectPath = strings.TrimSpace(projectPath)
	gitRoot, ok := remote.DetectGitWorkspaceRoot(projectPath)
	if !ok {
		return "Not a git repository.", nil
	}
	codingWorkbenchWorktreeMu.Lock()
	defer codingWorkbenchWorktreeMu.Unlock()

	list, err := remote.RunGitOutput(gitRoot, "worktree", "list", "--porcelain")
	if err != nil {
		_ = remote.RunGit(gitRoot, "worktree", "prune")
		return "worktree prune requested (list failed).", nil
	}
	// Parse porcelain for worktree paths with maclaw/coding- branches.
	var removed []string
	var curPath, curBranch string
	flush := func() {
		if curPath == "" {
			return
		}
		isCoding := strings.Contains(curBranch, "maclaw/coding-") ||
			strings.Contains(filepath.ToSlash(curPath), "maclaw-coding-worktrees")
		if isCoding && codingWorkbenchIsLive(curPath) {
			// The checkout is still owned by a create→cleanup lifetime that has
			// not ended. Removing it mid-run orphans the guardrail's working
			// dir and blocks every subsequent tool call, so leave the entry
			// (and its branch) intact even when a different session's reset is
			// what triggered this prune.
			log.Printf("[coding-worktree] prune skips live checkout: %s", curPath)
		} else if isCoding {
			_ = remote.RunGit(gitRoot, "worktree", "remove", "--force", curPath)
			_ = os.RemoveAll(curPath)
			if curBranch != "" {
				br := strings.TrimPrefix(curBranch, "refs/heads/")
				_ = remote.RunGit(gitRoot, "branch", "-D", br)
			}
			removed = append(removed, curPath)
		}
		curPath, curBranch = "", ""
	}
	for _, line := range strings.Split(list, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			flush()
			curPath = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		} else if strings.HasPrefix(line, "branch ") {
			curBranch = strings.TrimSpace(strings.TrimPrefix(line, "branch "))
		}
	}
	flush()
	_ = remote.RunGit(gitRoot, "worktree", "prune")
	if len(removed) == 0 {
		return "No maclaw coding worktrees to prune.", nil
	}
	return "Pruned coding worktrees:\n- " + strings.Join(removed, "\n- "), nil
}

func (h *IMMessageHandler) rememberCodingWorktree(userID string, wt *codingWorkbenchWorktree, note string) {
	if h == nil || wt == nil || userID == "" {
		return
	}
	entry := fmt.Sprintf("T%d %s → %s", wt.StepIndex, wt.Branch, wt.Path)
	if note != "" {
		entry = entry + " (" + note + ")"
	}
	h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
		mem.WorktreeNotes = append(mem.WorktreeNotes, entry)
		if len(mem.WorktreeNotes) > 12 {
			mem.WorktreeNotes = mem.WorktreeNotes[len(mem.WorktreeNotes)-12:]
		}
	})
}
