package guiapp

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// TaskGitStatus describes the live local git + remote PR/MR state of a coding
// task bound to a GitHub/GitLab repository.
type TaskGitStatus struct {
	Connected            bool               `json:"connected"`
	Service              string             `json:"service,omitempty"`
	Origin               string             `json:"origin,omitempty"`
	Repo                 string             `json:"repo,omitempty"`
	Ref                  string             `json:"ref,omitempty"`
	Dir                  string             `json:"dir,omitempty"`
	CommitPolicy         string             `json:"commit_policy,omitempty"`
	IsGitRepo            bool               `json:"is_git_repo"`
	Branch               string             `json:"branch,omitempty"`
	BaseBranch           string             `json:"base_branch,omitempty"`
	DirtyCount           int                `json:"dirty_count"`
	DirtyInDirCount      int                `json:"dirty_in_dir_count"`
	DirtyOutsideDirCount int                `json:"dirty_outside_dir_count"`
	ChangedFiles         []string           `json:"changed_files,omitempty"`
	AheadCount           int                `json:"ahead_count"`
	BehindCount          int                `json:"behind_count"`
	HasUpstream          bool               `json:"has_upstream"`
	OnBaseBranch         bool               `json:"on_base_branch"`
	PR                   *oauth.ForgePRInfo `json:"pr,omitempty"`
	PRError              string             `json:"pr_error,omitempty"`
}

// TaskGitCommitRequest configures a manual or automated task commit.
type TaskGitCommitRequest struct {
	ProjectPath       string `json:"project_path"`
	Message           string `json:"message,omitempty"`
	IncludeOutsideDir bool   `json:"include_outside_dir,omitempty"`
	Push              bool   `json:"push,omitempty"`
	CreatePR          bool   `json:"create_pr,omitempty"`
	Draft             bool   `json:"draft,omitempty"`
	PRTitle           string `json:"pr_title,omitempty"`
	PRBody            string `json:"pr_body,omitempty"`
}

// TaskGitPRRequest configures creating (or returning) a PR/MR.
type TaskGitPRRequest struct {
	ProjectPath string `json:"project_path"`
	Title       string `json:"title,omitempty"`
	Body        string `json:"body,omitempty"`
	Draft       bool   `json:"draft,omitempty"`
}

// TaskGitMergeRequest configures merging a task's PR/MR.
type TaskGitMergeRequest struct {
	ProjectPath    string `json:"project_path"`
	PRNumber       int    `json:"pr_number"`
	Method         string `json:"method,omitempty"` // "squash" | "merge" | "rebase"
	DeleteBranch   bool   `json:"delete_branch,omitempty"`
	MarkReadyFirst bool   `json:"mark_ready_first,omitempty"`
}

// TaskGitActionResult reports the outcome of a commit/push/PR/merge action.
type TaskGitActionResult struct {
	OK        bool               `json:"ok"`
	Skipped   bool               `json:"skipped,omitempty"`
	Committed bool               `json:"committed,omitempty"`
	CommitSHA string             `json:"commit_sha,omitempty"`
	Pushed    bool               `json:"pushed,omitempty"`
	Branch    string             `json:"branch,omitempty"`
	PR        *oauth.ForgePRInfo `json:"pr,omitempty"`
	Merged    bool               `json:"merged,omitempty"`
	Message   string             `json:"message,omitempty"`
	Status    *TaskGitStatus     `json:"status,omitempty"`
}

// SetTaskGitCommitPolicy updates only the commit policy tag of a connected
// coding task without touching repository/branch/subdir bindings.
func (a *App) SetTaskGitCommitPolicy(projectPath, policy string) (CloudGitPublic, error) {
	meta, err := a.GetTaskGit(projectPath)
	if err != nil {
		return CloudGitPublic{}, err
	}
	if !meta.Connected {
		return CloudGitPublic{}, fmt.Errorf("任务尚未关联代码库")
	}
	normalized, err := normalizeTaskGitPolicy(policy)
	if err != nil {
		return CloudGitPublic{}, err
	}
	return a.ConnectTaskGit(projectPath, CloudGitConnect{
		Service:      meta.Service,
		Origin:       meta.Origin,
		Repo:         meta.Repo,
		Ref:          meta.Ref,
		Dir:          meta.Dir,
		CommitPolicy: normalized,
	})
}

// GetTaskGitStatus returns local git working tree status and best-effort
// remote PR/MR state for the task.
func (a *App) GetTaskGitStatus(projectPath string) (TaskGitStatus, error) {
	meta, err := a.GetTaskGit(projectPath)
	if err != nil {
		return TaskGitStatus{}, err
	}
	if !meta.Connected {
		return TaskGitStatus{Connected: false}, nil
	}
	status := inspectLocalTaskGitStatus(projectPath, meta)
	if !status.IsGitRepo || status.Branch == "" || status.OnBaseBranch {
		return status, nil
	}
	if token, _, err := a.taskGitToken(meta); err == nil && strings.TrimSpace(token) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		pr, prErr := findForgePR(ctx, meta, token, status.Branch)
		if prErr != nil {
			status.PRError = prErr.Error()
		} else {
			status.PR = pr
		}
	}
	return status, nil
}

// CommitTaskGit stages changes (scoped to meta.Dir unless IncludeOutsideDir),
// commits them on a task branch, and optionally pushes / opens a PR.
func (a *App) CommitTaskGit(req TaskGitCommitRequest) (TaskGitActionResult, error) {
	meta, err := a.GetTaskGit(req.ProjectPath)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	if !meta.Connected {
		return TaskGitActionResult{}, fmt.Errorf("任务尚未关联代码库")
	}
	repoRoot, err := taskGitRepoRoot(req.ProjectPath)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	res := TaskGitActionResult{OK: true}
	inDir, outsideDir, _ := listTaskGitDirtyFiles(repoRoot, meta.Dir)
	hasCommittable := len(inDir) > 0 || (req.IncludeOutsideDir && len(outsideDir) > 0)
	if !hasCommittable && !req.Push && !req.CreatePR {
		if st, stErr := a.GetTaskGitStatus(req.ProjectPath); stErr == nil {
			res.Status = &st
		}
		res.Branch = currentGitBranch(repoRoot)
		res.Message = buildTaskGitActionSummary(res)
		return res, nil
	}
	branch, _, err := ensureTaskGitWorkingBranch(repoRoot, meta.Ref)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	res.Branch = branch

	// Stage changes.
	if hasCommittable {
		if meta.Dir == "" || req.IncludeOutsideDir {
			if _, err := runPlainGit(repoRoot, "add", "-A"); err != nil {
				return TaskGitActionResult{}, fmt.Errorf("暂存改动失败: %w", err)
			}
		} else {
			if _, err := runPlainGit(repoRoot, "add", "-A", "--", meta.Dir); err != nil {
				return TaskGitActionResult{}, fmt.Errorf("暂存子目录改动失败: %w", err)
			}
		}
		if staged, _ := runPlainGit(repoRoot, "diff", "--cached", "--name-only"); strings.TrimSpace(staged) != "" {
			msg := strings.TrimSpace(req.Message)
			if msg == "" {
				msg = defaultTaskGitCommitMessage(meta.Dir, staged)
			}
			args := []string{"commit", "-m", msg}
			if name, email := a.taskGitAuthor(meta); name != "" && email != "" {
				args = append([]string{"-c", "user.name=" + name, "-c", "user.email=" + email}, args...)
			}
			if _, err := runPlainGit(repoRoot, args...); err != nil {
				return TaskGitActionResult{}, fmt.Errorf("提交失败: %w", err)
			}
			res.Committed = true
			if sha, err := runPlainGit(repoRoot, "rev-parse", "--short", "HEAD"); err == nil {
				res.CommitSHA = strings.TrimSpace(sha)
			}
		}
	}

	if req.Push || req.CreatePR {
		cloneURL, token, tokenEnv, err := a.taskGitRemoteAuth(meta)
		if err != nil {
			return res, err
		}
		if err := pushTaskGitBranch(repoRoot, meta.Service, cloneURL, branch, token, tokenEnv); err != nil {
			return res, err
		}
		res.Pushed = true
		if req.CreatePR {
			base := resolveTaskGitTargetBase(repoRoot, meta.Ref)
			pr, err := ensureForgePR(meta, token, branch, base, req.PRTitle, req.PRBody, req.Draft)
			if err != nil {
				return res, err
			}
			res.PR = pr
		}
	}

	if st, stErr := a.GetTaskGitStatus(req.ProjectPath); stErr == nil {
		res.Status = &st
	}
	res.Message = buildTaskGitActionSummary(res)
	return res, nil
}

// PushTaskGit pushes local commits on the task branch to origin and optionally
// creates or returns the corresponding PR/MR.
func (a *App) PushTaskGit(projectPath string, createPR, draft bool, prTitle, prBody string) (TaskGitActionResult, error) {
	meta, err := a.GetTaskGit(projectPath)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	if !meta.Connected {
		return TaskGitActionResult{}, fmt.Errorf("任务尚未关联代码库")
	}
	repoRoot, err := taskGitRepoRoot(projectPath)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	branch, _, err := ensureTaskGitWorkingBranch(repoRoot, meta.Ref)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	cloneURL, token, tokenEnv, err := a.taskGitRemoteAuth(meta)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	if err := pushTaskGitBranch(repoRoot, meta.Service, cloneURL, branch, token, tokenEnv); err != nil {
		return TaskGitActionResult{}, err
	}
	res := TaskGitActionResult{OK: true, Pushed: true, Branch: branch}
	if createPR {
		base := resolveTaskGitTargetBase(repoRoot, meta.Ref)
		pr, err := ensureForgePR(meta, token, branch, base, prTitle, prBody, draft)
		if err != nil {
			return res, err
		}
		res.PR = pr
	}
	if st, stErr := a.GetTaskGitStatus(projectPath); stErr == nil {
		res.Status = &st
	}
	res.Message = buildTaskGitActionSummary(res)
	return res, nil
}

// CreateTaskGitPR ensures the task branch is pushed and opens a PR/MR (or
// returns the existing open PR/MR).
func (a *App) CreateTaskGitPR(req TaskGitPRRequest) (TaskGitActionResult, error) {
	return a.PushTaskGit(req.ProjectPath, true, req.Draft, req.Title, req.Body)
}

// MarkTaskGitPRReady converts a Draft PR/MR into a ready-for-review PR/MR.
func (a *App) MarkTaskGitPRReady(projectPath string, prNumber int) (TaskGitActionResult, error) {
	meta, err := a.GetTaskGit(projectPath)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	if !meta.Connected {
		return TaskGitActionResult{}, fmt.Errorf("任务尚未关联代码库")
	}
	token, _, err := a.taskGitToken(meta)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var pr *oauth.ForgePRInfo
	if meta.Service == "github" {
		pr, err = oauth.MarkGitHubPRReady(ctx, "", token, meta.Repo, prNumber)
	} else {
		pr, err = oauth.MarkGitLabMRReady(ctx, meta.Origin, token, meta.Repo, prNumber)
	}
	if err != nil {
		return TaskGitActionResult{}, err
	}
	res := TaskGitActionResult{
		OK:      true,
		PR:      pr,
		Message: fmt.Sprintf("PR #%d 已转为 Ready", pr.Number),
	}
	if st, stErr := a.GetTaskGitStatus(projectPath); stErr == nil {
		res.Status = &st
	}
	return res, nil
}

// MergeTaskGitPR merges the task's PR/MR using the requested method and
// refreshes origin refs in the local repository best-effort.
func (a *App) MergeTaskGitPR(req TaskGitMergeRequest) (TaskGitActionResult, error) {
	meta, err := a.GetTaskGit(req.ProjectPath)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	if !meta.Connected {
		return TaskGitActionResult{}, fmt.Errorf("任务尚未关联代码库")
	}
	if req.PRNumber <= 0 {
		return TaskGitActionResult{}, fmt.Errorf("缺少 PR 编号")
	}
	cloneURL, token, tokenEnv, err := a.taskGitRemoteAuth(meta)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if req.MarkReadyFirst {
		if meta.Service == "github" {
			if _, err := oauth.MarkGitHubPRReady(ctx, "", token, meta.Repo, req.PRNumber); err != nil {
				return TaskGitActionResult{}, err
			}
		} else {
			if _, err := oauth.MarkGitLabMRReady(ctx, meta.Origin, token, meta.Repo, req.PRNumber); err != nil {
				return TaskGitActionResult{}, err
			}
		}
	}
	headBranch := ""
	if repoRoot, rErr := taskGitRepoRoot(req.ProjectPath); rErr == nil {
		b := currentGitBranch(repoRoot)
		resolvedBase := resolveTaskGitTargetBase(repoRoot, meta.Ref)
		if b != "" && !isLikelyBaseBranch(b, meta.Ref, resolvedBase) {
			headBranch = b
		}
	}
	mergeReq := oauth.ForgePRMergeRequest{
		Number:       req.PRNumber,
		Method:       req.Method,
		DeleteBranch: req.DeleteBranch,
		HeadBranch:   headBranch,
	}
	var merged *oauth.ForgePRMergeResult
	if meta.Service == "github" {
		merged, err = oauth.MergeGitHubPR(ctx, "", token, meta.Repo, mergeReq)
	} else {
		merged, err = oauth.MergeGitLabMR(ctx, meta.Origin, token, meta.Repo, mergeReq)
	}
	if err != nil {
		return TaskGitActionResult{}, err
	}
	if merged != nil && merged.Merged {
		if repoRoot, rErr := taskGitRepoRoot(req.ProjectPath); rErr == nil {
			_, _ = runForgeGit(repoRoot, meta.Service, cloneURL, token, tokenEnv, 30*time.Second, "fetch", "--prune", "origin")
		}
	}
	res := TaskGitActionResult{
		OK:      true,
		Merged:  merged != nil && merged.Merged,
		Message: fmt.Sprintf("PR #%d 已合并", req.PRNumber),
	}
	if merged != nil && merged.SHA != "" {
		res.CommitSHA = merged.SHA
	}
	if st, stErr := a.GetTaskGitStatus(req.ProjectPath); stErr == nil {
		res.Status = &st
	}
	return res, nil
}

var taskGitAutoSyncMu sync.Map

// maybeAutoSyncTaskGit runs RunTaskGitPolicySync asynchronously when the task
// is bound to a repository and its policy is auto_draft_pr or auto_pr. Manual
// policy and unconnected tasks return immediately without spawning a goroutine.
func (a *App) maybeAutoSyncTaskGit(projectPath, summary string) {
	if a == nil {
		return
	}
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return
	}
	meta, err := a.GetTaskGit(projectPath)
	if err != nil || !meta.Connected {
		return
	}
	policy, err := normalizeTaskGitPolicy(meta.CommitPolicy)
	if err != nil || policy == TaskGitPolicyManual {
		return
	}
	if _, loaded := taskGitAutoSyncMu.LoadOrStore(projectPath, struct{}{}); loaded {
		return
	}
	go func() {
		defer taskGitAutoSyncMu.Delete(projectPath)
		res, syncErr := a.RunTaskGitPolicySync(projectPath, summary)
		payload := map[string]any{
			"project_path": projectPath,
			"ok":           syncErr == nil,
		}
		if res.Message != "" {
			payload["message"] = res.Message
		}
		if syncErr != nil {
			payload["error"] = syncErr.Error()
		}
		if a.ctx != nil {
			a.emitEvent("task_git_status_changed", payload)
		}
	}()
}

// RunTaskGitPolicySync applies the task's configured commit policy after an
// agent turn finishes. Manual policy is a safe no-op.
func (a *App) RunTaskGitPolicySync(projectPath, summary string) (TaskGitActionResult, error) {
	meta, err := a.GetTaskGit(projectPath)
	if err != nil {
		return TaskGitActionResult{}, err
	}
	if !meta.Connected {
		return TaskGitActionResult{OK: true, Skipped: true}, nil
	}
	policy, err := normalizeTaskGitPolicy(meta.CommitPolicy)
	if err != nil {
		policy = TaskGitPolicyAutoDraftPR
	}
	if policy == TaskGitPolicyManual {
		return TaskGitActionResult{OK: true, Skipped: true, Message: "manual policy"}, nil
	}
	st := inspectLocalTaskGitStatus(projectPath, meta)
	if !st.IsGitRepo || (st.DirtyInDirCount == 0 && st.AheadCount == 0) {
		return TaskGitActionResult{OK: true, Skipped: true, Status: &st}, nil
	}
	draft := policy == TaskGitPolicyAutoDraftPR
	msg := strings.TrimSpace(summary)
	prTitle := firstLineTruncated(msg, 120)
	prBody := ""
	if msg != "" && msg != prTitle {
		prBody = msg
	}
	return a.CommitTaskGit(TaskGitCommitRequest{
		ProjectPath: projectPath,
		Message:     msg,
		Push:        true,
		CreatePR:    true,
		Draft:       draft,
		PRTitle:     prTitle,
		PRBody:      prBody,
	})
}

func firstLineTruncated(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

// --- helpers ---

func inspectLocalTaskGitStatus(projectPath string, meta CloudGitPublic) TaskGitStatus {
	status := TaskGitStatus{
		Connected:    meta.Connected,
		Service:      meta.Service,
		Origin:       meta.Origin,
		Repo:         meta.Repo,
		Ref:          meta.Ref,
		Dir:          meta.Dir,
		CommitPolicy: meta.CommitPolicy,
	}
	if status.CommitPolicy == "" {
		status.CommitPolicy = TaskGitPolicyAutoDraftPR
	}
	repoRoot, err := taskGitRepoRoot(projectPath)
	if err != nil {
		return status
	}
	status.IsGitRepo = true
	status.Branch = currentGitBranch(repoRoot)
	status.BaseBranch = resolveTaskGitTargetBase(repoRoot, meta.Ref)
	status.OnBaseBranch = status.Branch != "" && isLikelyBaseBranch(status.Branch, meta.Ref, status.BaseBranch)

	inDir, outsideDir, all := listTaskGitDirtyFiles(repoRoot, meta.Dir)
	status.DirtyInDirCount = len(inDir)
	status.DirtyOutsideDirCount = len(outsideDir)
	status.DirtyCount = len(all)
	if len(all) > 50 {
		status.ChangedFiles = all[:50]
	} else {
		status.ChangedFiles = all
	}

	ahead, behind, hasUpstream := gitAheadBehind(repoRoot, status.BaseBranch)
	status.AheadCount = ahead
	status.BehindCount = behind
	status.HasUpstream = hasUpstream
	return status
}

func taskGitRepoRoot(projectPath string) (string, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return "", fmt.Errorf("未找到 git，请先安装 Git")
	}
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return "", fmt.Errorf("缺少任务目录")
	}
	out, err := runPlainGit(projectPath, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("当前任务目录不是 Git 仓库")
	}
	return filepath.Clean(strings.TrimSpace(out)), nil
}

func listTaskGitDirtyFiles(repoRoot, subdir string) (inDir, outsideDir, all []string) {
	out, err := runPlainGit(repoRoot, "status", "--porcelain", "-uall")
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, nil, nil
	}
	cleanSub := ""
	if strings.TrimSpace(subdir) != "" {
		cleanSub = strings.Trim(filepath.ToSlash(strings.TrimSpace(subdir)), "/")
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if len(line) < 4 {
			continue
		}
		path := strings.TrimSpace(line[3:])
		if idx := strings.Index(path, " -> "); idx >= 0 {
			path = strings.TrimSpace(path[idx+4:])
		}
		path = strings.Trim(path, `"`)
		path = filepath.ToSlash(path)
		if path == "" {
			continue
		}
		all = append(all, path)
		if cleanSub == "" || path == cleanSub || strings.HasPrefix(path, cleanSub+"/") {
			inDir = append(inDir, path)
		} else {
			outsideDir = append(outsideDir, path)
		}
	}
	return inDir, outsideDir, all
}

func gitAheadBehind(repoRoot, baseBranch string) (ahead, behind int, hasUpstream bool) {
	if _, err := runPlainGit(repoRoot, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		hasUpstream = true
		if out, err := runPlainGit(repoRoot, "rev-list", "--left-right", "--count", "@{u}...HEAD"); err == nil {
			fields := strings.Fields(strings.TrimSpace(out))
			if len(fields) == 2 {
				behind, _ = strconv.Atoi(fields[0])
				ahead, _ = strconv.Atoi(fields[1])
				return ahead, behind, true
			}
		}
	}
	// No upstream yet: count commits ahead of base branch if available.
	target := strings.TrimSpace(baseBranch)
	for _, ref := range []string{"origin/" + target, target} {
		if ref == "" || ref == "origin/" {
			continue
		}
		if out, err := runPlainGit(repoRoot, "rev-list", "--count", ref+"..HEAD"); err == nil {
			ahead, _ = strconv.Atoi(strings.TrimSpace(out))
			return ahead, 0, false
		}
	}
	return 0, 0, false
}

func resolveTaskGitTargetBase(repoRoot, configuredRef string) string {
	ref := strings.TrimSpace(configuredRef)
	if ref != "" {
		return ref
	}
	if out, err := runPlainGit(repoRoot, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		trimmed := strings.TrimPrefix(strings.TrimSpace(out), "origin/")
		if trimmed != "" {
			return trimmed
		}
	}
	for _, cand := range []string{"main", "master"} {
		if _, err := runPlainGit(repoRoot, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+cand); err == nil {
			return cand
		}
		if _, err := runPlainGit(repoRoot, "rev-parse", "--verify", "--quiet", "refs/heads/"+cand); err == nil {
			return cand
		}
	}
	return "main"
}

func isLikelyBaseBranch(branch, configuredRef, resolvedBase string) bool {
	b := strings.TrimSpace(branch)
	if b == "" || b == "HEAD" {
		return true
	}
	if configuredRef != "" && b == strings.TrimSpace(configuredRef) {
		return true
	}
	if resolvedBase != "" && b == strings.TrimSpace(resolvedBase) {
		return true
	}
	return b == "main" || b == "master"
}

func ensureTaskGitWorkingBranch(repoRoot, configuredRef string) (branch string, created bool, err error) {
	branch = currentGitBranch(repoRoot)
	resolvedBase := resolveTaskGitTargetBase(repoRoot, configuredRef)
	if branch != "" && !isLikelyBaseBranch(branch, configuredRef, resolvedBase) {
		return branch, false, nil
	}
	newBranch := "task/" + randomTaskGitShortID()
	if _, err := runPlainGit(repoRoot, "checkout", "-b", newBranch); err != nil {
		return "", false, fmt.Errorf("创建任务分支 %s 失败: %w", newBranch, err)
	}
	return newBranch, true, nil
}

func pushTaskGitBranch(repoRoot, service, cloneURL, branch, token, tokenEnv string) error {
	if _, err := runForgeGit(repoRoot, service, cloneURL, token, tokenEnv, 5*time.Minute,
		"push", "-u", "origin", branch); err != nil {
		return fmt.Errorf("推送分支 %s 失败: %w", branch, err)
	}
	return nil
}

func (a *App) taskGitRemoteAuth(meta CloudGitPublic) (cloneURL, token, tokenEnv string, err error) {
	cloneURL = strings.TrimRight(meta.Origin, "/") + "/" + strings.Trim(meta.Repo, "/") + ".git"
	token, tokenEnv = a.cloneCredentials(meta.Service, cloneURL, a.gitlabCredential())
	if err := forgeCloneTokenOK(token); err != nil {
		return "", "", "", err
	}
	return cloneURL, token, tokenEnv, nil
}

func (a *App) taskGitToken(meta CloudGitPublic) (token, tokenEnv string, err error) {
	_, token, tokenEnv, err = a.taskGitRemoteAuth(meta)
	return token, tokenEnv, err
}

func (a *App) taskGitAuthor(meta CloudGitPublic) (name, email string) {
	if meta.Service == "github" {
		if acc, err := a.CloudAgentGitHubAccount(); err == nil && acc.Connected {
			return acc.Name, acc.Email
		}
	} else if meta.Service == "gitlab" {
		if acc, err := a.CloudAgentGitLabAccount(); err == nil && acc.Connected {
			return acc.Name, acc.Email
		}
	}
	return "", ""
}

func findForgePR(ctx context.Context, meta CloudGitPublic, token, branch string) (*oauth.ForgePRInfo, error) {
	if meta.Service == "github" {
		return oauth.FindGitHubPRByHead(ctx, "", token, meta.Repo, branch)
	}
	return oauth.FindGitLabMRByHead(ctx, meta.Origin, token, meta.Repo, branch)
}

func ensureForgePR(meta CloudGitPublic, token, headBranch, baseBranch, title, body string, draft bool) (*oauth.ForgePRInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	existing, err := findForgePR(ctx, meta, token, headBranch)
	if err == nil && existing != nil && existing.State == "open" {
		return existing, nil
	}
	prTitle := strings.TrimSpace(title)
	if prTitle == "" {
		prTitle = fmt.Sprintf("Task changes (%s)", headBranch)
	}
	createReq := oauth.ForgePRCreateRequest{
		Title: prTitle,
		Body:  strings.TrimSpace(body),
		Head:  headBranch,
		Base:  baseBranch,
		Draft: draft,
	}
	if meta.Service == "github" {
		return oauth.CreateGitHubPR(ctx, "", token, meta.Repo, createReq)
	}
	return oauth.CreateGitLabMR(ctx, meta.Origin, token, meta.Repo, createReq)
}

func defaultTaskGitCommitMessage(subdir, staged string) string {
	lines := strings.Split(strings.TrimSpace(staged), "\n")
	count := len(lines)
	if subdir != "" {
		return fmt.Sprintf("chore(%s): update %d file(s)", subdir, count)
	}
	return fmt.Sprintf("chore: update %d file(s)", count)
}

func buildTaskGitActionSummary(res TaskGitActionResult) string {
	parts := []string{}
	if res.Committed {
		if res.CommitSHA != "" {
			parts = append(parts, "已提交 "+res.CommitSHA)
		} else {
			parts = append(parts, "已提交")
		}
	}
	if res.Pushed {
		parts = append(parts, "已推送 "+res.Branch)
	}
	if res.PR != nil {
		if res.PR.Draft {
			parts = append(parts, fmt.Sprintf("Draft PR #%d", res.PR.Number))
		} else {
			parts = append(parts, fmt.Sprintf("PR #%d", res.PR.Number))
		}
	}
	if len(parts) == 0 {
		return "无新增改动"
	}
	return strings.Join(parts, " · ")
}
