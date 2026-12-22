package guiapp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// TaskGitCheckoutRequest describes a GitHub/GitLab repository selected as the
// workspace of a new local coding task.
type TaskGitCheckoutRequest struct {
	Service string `json:"service"`
	Origin  string `json:"origin,omitempty"`
	Repo    string `json:"repo"`
	Ref     string `json:"ref,omitempty"`
	Dir     string `json:"dir,omitempty"`
	// DestDir empty → Option C: shared main repo cache under
	// <dataDir>/<service>/<repoName> + per-task git worktree under
	// <dataDir>/<service>/.worktrees/<repoName>/<shortID>.
	DestDir string `json:"dest_dir,omitempty"`
}

// TaskGitCheckoutResult reports where the task workspace was checked out.
type TaskGitCheckoutResult struct {
	WorkDir     string `json:"work_dir"`
	RepoRoot    string `json:"repo_root"`
	CacheDir    string `json:"cache_dir,omitempty"`
	Branch      string `json:"branch,omitempty"`
	IsWorktree  bool   `json:"is_worktree"`
	ReusedCache bool   `json:"reused_cache"`
	Service     string `json:"service"`
	Origin      string `json:"origin"`
	Repo        string `json:"repo"`
	Ref         string `json:"ref,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Warning     string `json:"warning,omitempty"`
}

// Serialize operations on the same cache directory so two tasks created back
// to back do not race git clone / git worktree add.
var taskGitCacheMu sync.Mutex

// PrepareTaskGitWorkspace checks out a GitHub/GitLab repository for a new
// local coding task and returns the working directory to bind to that task.
func (a *App) PrepareTaskGitWorkspace(req TaskGitCheckoutRequest) (TaskGitCheckoutResult, error) {
	if a == nil {
		return TaskGitCheckoutResult{}, fmt.Errorf("app unavailable")
	}
	if _, err := exec.LookPath("git"); err != nil {
		return TaskGitCheckoutResult{}, fmt.Errorf("未找到 git，请先安装 Git")
	}
	normalized, err := normalizeTaskGitConnect(CloudGitConnect{
		Service: req.Service,
		Origin:  req.Origin,
		Repo:    req.Repo,
		Ref:     req.Ref,
		Dir:     req.Dir,
	})
	if err != nil {
		return TaskGitCheckoutResult{}, err
	}
	cloneURL := strings.TrimRight(normalized.Origin, "/") + "/" + strings.Trim(normalized.Repo, "/") + ".git"
	gitlabCred := a.gitlabCredential()
	token, tokenEnv := a.cloneCredentials(normalized.Service, cloneURL, gitlabCred)
	if err := forgeCloneTokenOK(token); err != nil {
		return TaskGitCheckoutResult{}, err
	}
	return prepareTaskGitWorkspace(a.GetDataDir(), cloneURL, normalized, strings.TrimSpace(req.DestDir), token, tokenEnv)
}

func prepareTaskGitWorkspace(dataDir, cloneURL string, meta CloudGitPublic, destDir, token, tokenEnv string) (TaskGitCheckoutResult, error) {
	res := TaskGitCheckoutResult{
		Service: meta.Service,
		Origin:  meta.Origin,
		Repo:    meta.Repo,
		Ref:     meta.Ref,
		Dir:     meta.Dir,
	}

	taskGitCacheMu.Lock()
	defer taskGitCacheMu.Unlock()

	if destDir != "" {
		repoRoot, reused, branch, warn, err := prepareCustomGitDir(cloneURL, destDir, meta.Ref, meta.Service, token, tokenEnv)
		if err != nil {
			return res, err
		}
		workDir, err := resolveTaskGitSubdir(repoRoot, meta.Dir)
		if err != nil {
			return res, err
		}
		res.RepoRoot = repoRoot
		res.WorkDir = workDir
		res.Branch = branch
		res.ReusedCache = reused
		res.IsWorktree = false
		res.Warning = warn
		return res, nil
	}

	repoName := repoLeafName(meta.Repo)
	if repoName == "" {
		return res, fmt.Errorf("仓库路径无效: %s", meta.Repo)
	}
	cacheKey := resolveTaskGitCacheKey(dataDir, meta.Service, meta.Origin, meta.Repo, cloneURL)
	cacheDir := filepath.Join(dataDir, meta.Service, cacheKey)
	worktreeRoot := filepath.Join(dataDir, meta.Service, ".worktrees", cacheKey)

	reused, warn, err := ensureTaskGitCache(cloneURL, cacheDir, meta.Service, token, tokenEnv)
	if err != nil {
		return res, err
	}
	var shortID, worktreeDir, branch string
	for attempt := 0; attempt < 5; attempt++ {
		shortID = randomTaskGitShortID()
		worktreeDir = filepath.Join(worktreeRoot, shortID)
		branch = "task/" + shortID
		if _, statErr := os.Stat(worktreeDir); os.IsNotExist(statErr) {
			break
		}
	}

	if err := os.MkdirAll(worktreeRoot, 0o755); err != nil {
		return res, fmt.Errorf("创建 worktree 目录失败: %w", err)
	}
	baseRef, err := resolveTaskGitBaseRef(cacheDir, meta.Ref)
	if err != nil {
		return res, err
	}
	if _, err := runForgeGit(cacheDir, meta.Service, cloneURL, token, tokenEnv, 5*time.Minute,
		"worktree", "add", "-b", branch, worktreeDir, baseRef); err != nil {
		return res, fmt.Errorf("创建任务工作区 (git worktree) 失败: %w", err)
	}
	workDir, err := resolveTaskGitSubdir(worktreeDir, meta.Dir)
	if err != nil {
		// Roll back the freshly added worktree and branch so a bad subdir
		// never leaves orphan admin entries or directories behind.
		_, _ = runPlainGit(cacheDir, "worktree", "remove", "--force", worktreeDir)
		_, _ = runPlainGit(cacheDir, "branch", "-D", branch)
		return res, err
	}
	log.Printf("[%s] prepared worktree %s (branch %s from %s) for %s", meta.Service, worktreeDir, branch, baseRef, meta.Repo)
	res.CacheDir = cacheDir
	res.RepoRoot = worktreeDir
	res.WorkDir = workDir
	res.Branch = branch
	res.IsWorktree = true
	res.ReusedCache = reused
	res.Warning = warn
	return res, nil
}

func prepareCustomGitDir(cloneURL, destDir, ref, service, token, tokenEnv string) (repoRoot string, reused bool, branch string, warning string, err error) {
	absDest, absErr := filepath.Abs(destDir)
	if absErr != nil {
		return "", false, "", "", fmt.Errorf("目标目录无效: %w", absErr)
	}
	info, statErr := os.Stat(absDest)
	if statErr != nil && !os.IsNotExist(statErr) {
		return "", false, "", "", fmt.Errorf("无法访问目标目录: %w", statErr)
	}
	if statErr == nil {
		if !info.IsDir() {
			return "", false, "", "", fmt.Errorf("目标路径不是目录: %s", absDest)
		}
		if isGitRepoDir(absDest) {
			if err := verifyGitRemoteMatches(absDest, cloneURL); err != nil {
				return "", false, "", "", err
			}
			reused = true
			if _, fetchErr := runForgeGit(absDest, service, cloneURL, token, tokenEnv, 5*time.Minute, "fetch", "--prune", "origin"); fetchErr != nil {
				warning = fmt.Sprintf("拉取远端更新失败，已继续使用本地仓库: %v", fetchErr)
			}
			if ref != "" {
				if out, err := runPlainGit(absDest, "status", "--porcelain"); err == nil && strings.TrimSpace(out) != "" {
					return "", false, "", "", fmt.Errorf("目标目录有未提交修改，无法切换到分支 %s，请先清理或改选其他目录", ref)
				}
				if err := checkoutGitRef(absDest, ref); err != nil {
					return "", false, "", "", err
				}
			}
			branch = currentGitBranch(absDest)
			return absDest, reused, branch, warning, nil
		}
		entries, readErr := os.ReadDir(absDest)
		if readErr != nil {
			return "", false, "", "", fmt.Errorf("读取目标目录失败: %w", readErr)
		}
		if len(entries) > 0 {
			return "", false, "", "", fmt.Errorf("目标目录非空且不是 Git 仓库: %s，请改选其他目录", absDest)
		}
	}
	if err := os.MkdirAll(filepath.Dir(absDest), 0o755); err != nil {
		return "", false, "", "", fmt.Errorf("创建父目录失败: %w", err)
	}
	if _, err := runForgeGit("", service, cloneURL, token, tokenEnv, 10*time.Minute,
		"clone", "--progress", cloneURL, absDest); err != nil {
		return "", false, "", "", fmt.Errorf("git clone 失败: %w", err)
	}
	if ref != "" {
		if err := checkoutGitRef(absDest, ref); err != nil {
			return "", false, "", "", err
		}
	}
	return absDest, false, currentGitBranch(absDest), "", nil
}

func ensureTaskGitCache(cloneURL, cacheDir, service, token, tokenEnv string) (reused bool, warning string, err error) {
	info, statErr := os.Stat(cacheDir)
	if statErr == nil {
		if !info.IsDir() {
			return false, "", fmt.Errorf("缓存路径不是目录: %s", cacheDir)
		}
		if !isGitRepoDir(cacheDir) {
			entries, readErr := os.ReadDir(cacheDir)
			if readErr != nil {
				return false, "", fmt.Errorf("读取缓存目录失败: %w", readErr)
			}
			if len(entries) > 0 {
				return false, "", fmt.Errorf("缓存目录非空且不是 Git 仓库: %s", cacheDir)
			}
		} else {
			if err := verifyGitRemoteMatches(cacheDir, cloneURL); err != nil {
				return false, "", err
			}
			// Best-effort prune of stale worktree admin metadata before adding a new one.
			_, _ = runPlainGit(cacheDir, "worktree", "prune")
			if _, fetchErr := runForgeGit(cacheDir, service, cloneURL, token, tokenEnv, 5*time.Minute, "fetch", "--prune", "origin"); fetchErr != nil {
				warning = fmt.Sprintf("拉取远端更新失败，已使用本地缓存创建工作区: %v", fetchErr)
			}
			return true, warning, nil
		}
	} else if !os.IsNotExist(statErr) {
		return false, "", fmt.Errorf("无法访问缓存目录: %w", statErr)
	}

	if err := os.MkdirAll(filepath.Dir(cacheDir), 0o755); err != nil {
		return false, "", fmt.Errorf("创建缓存目录失败: %w", err)
	}
	if _, err := runForgeGit("", service, cloneURL, token, tokenEnv, 10*time.Minute,
		"clone", "--progress", cloneURL, cacheDir); err != nil {
		return false, "", fmt.Errorf("git clone 失败: %w", err)
	}
	return false, "", nil
}

func resolveTaskGitBaseRef(cacheDir, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref != "" {
		candidates := []string{"refs/remotes/origin/" + ref, ref, "refs/tags/" + ref}
		for _, cand := range candidates {
			if _, err := runPlainGit(cacheDir, "rev-parse", "--verify", "--quiet", cand); err == nil {
				return cand, nil
			}
		}
		return "", fmt.Errorf("未找到分支或提交: %s", ref)
	}
	if _, err := runPlainGit(cacheDir, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/HEAD"); err == nil {
		return "refs/remotes/origin/HEAD", nil
	}
	if _, err := runPlainGit(cacheDir, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		return "HEAD", nil
	}
	return "", fmt.Errorf("仓库尚未包含任何提交，无法创建工作区")
}

func checkoutGitRef(repoDir, ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	if _, err := runPlainGit(repoDir, "checkout", ref); err == nil {
		return nil
	}
	if _, err := runPlainGit(repoDir, "checkout", "-B", ref, "origin/"+ref); err == nil {
		return nil
	}
	return fmt.Errorf("无法切换到分支或提交: %s", ref)
}

func currentGitBranch(repoDir string) string {
	out, err := runPlainGit(repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func isGitRepoDir(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return true
	}
	return false
}

func verifyGitRemoteMatches(repoDir, expectedCloneURL string) error {
	out, err := runPlainGit(repoDir, "remote", "get-url", "origin")
	if err != nil {
		return fmt.Errorf("本地目录已存在 Git 仓库，但缺少 origin 远端: %s", repoDir)
	}
	actual := normalizeGitRemoteKey(strings.TrimSpace(out))
	expected := normalizeGitRemoteKey(expectedCloneURL)
	if actual == "" || expected == "" || actual != expected {
		return fmt.Errorf("本地目录 %s 绑定的是其他仓库（%s），请选择其他目录", repoDir, strings.TrimSpace(out))
	}
	return nil
}

func normalizeGitRemoteKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.TrimSuffix(raw, "/")
	raw = strings.TrimSuffix(raw, ".git")
	if strings.HasPrefix(raw, "git@") {
		if host, path, ok := strings.Cut(strings.TrimPrefix(raw, "git@"), ":"); ok {
			return strings.ToLower(host) + "/" + strings.ToLower(strings.Trim(path, "/"))
		}
	}
	if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
		return strings.ToLower(parsed.Host) + "/" + strings.ToLower(strings.Trim(parsed.Path, "/"))
	}
	if abs, err := filepath.Abs(raw); err == nil {
		return strings.ToLower(filepath.ToSlash(abs))
	}
	return strings.ToLower(raw)
}

func resolveTaskGitSubdir(repoRoot, subdir string) (string, error) {
	subdir = strings.TrimSpace(subdir)
	if subdir == "" {
		return repoRoot, nil
	}
	cleaned := filepath.Clean(filepath.FromSlash(subdir))
	if filepath.IsAbs(cleaned) || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("子目录路径无效: %s", subdir)
	}
	full := filepath.Join(repoRoot, cleaned)
	info, err := os.Stat(full)
	if err != nil {
		return "", fmt.Errorf("仓库中不存在子目录 %s", subdir)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("子目录路径不是目录: %s", subdir)
	}
	if evalRoot, errRoot := filepath.EvalSymlinks(repoRoot); errRoot == nil {
		if evalFull, errFull := filepath.EvalSymlinks(full); errFull == nil {
			rel, relErr := filepath.Rel(evalRoot, evalFull)
			if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("子目录符号链接指向仓库外部: %s", subdir)
			}
		}
	}
	return full, nil
}

// resolveTaskGitCacheKey reuses the short <repoName> directory when it does
// not exist or already holds the same repository (staying compatible with
// GitHubCloneRepository). When another repository with the same leaf name
// occupies that slot, it falls back to a sanitized <owner>__<repo> key
// (plus host for self-hosted GitLab).
func resolveTaskGitCacheKey(dataDir, service, origin, repo, cloneURL string) string {
	leaf := repoLeafName(repo)
	candidate := filepath.Join(dataDir, service, leaf)
	info, statErr := os.Stat(candidate)
	if os.IsNotExist(statErr) {
		return leaf
	}
	if statErr == nil && info.IsDir() {
		if !isGitRepoDir(candidate) {
			if entries, err := os.ReadDir(candidate); err == nil && len(entries) == 0 {
				return leaf
			}
		} else if verifyGitRemoteMatches(candidate, cloneURL) == nil {
			return leaf
		}
	}
	parts := []string{}
	if service == "gitlab" {
		if host := hostOfOrigin(origin); host != "" && host != "gitlab.com" && host != "www.gitlab.com" {
			parts = append(parts, sanitizeCacheSegment(host))
		}
	}
	for _, seg := range strings.Split(strings.Trim(strings.TrimSpace(repo), "/"), "/") {
		if cleaned := sanitizeCacheSegment(seg); cleaned != "" {
			parts = append(parts, cleaned)
		}
	}
	if len(parts) == 0 {
		return leaf
	}
	return strings.Join(parts, "__")
}

func sanitizeCacheSegment(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSuffix(strings.TrimSpace(s), ".git") {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

func repoLeafName(repo string) string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	repo = strings.TrimSuffix(repo, ".git")
	if repo == "" {
		return ""
	}
	idx := strings.LastIndex(repo, "/")
	name := repo
	if idx >= 0 {
		name = repo[idx+1:]
	}
	if name == "" || name == "." || name == ".." {
		return ""
	}
	return name
}

func randomTaskGitShortID() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(buf[:])
}

func runForgeGit(dir, service, cloneURL, token, tokenEnv string, timeout time.Duration, subArgs ...string) (string, error) {
	args := append(forgeCloneAuthArgs(service, cloneURL, token), subArgs...)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = forgeCloneEnv(os.Environ(), tokenEnv, token)
	out, err := cmd.CombinedOutput()
	redacted := strings.TrimSpace(redactCloneOutput(string(out), token))
	if err != nil {
		if redacted == "" {
			redacted = err.Error()
		}
		return redacted, fmt.Errorf("%s", redacted)
	}
	return redacted, nil
}

func runPlainGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, fmt.Errorf("%s", text)
	}
	return text, nil
}
