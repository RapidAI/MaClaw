package guiapp

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/memory"
)

const (
	taskGitServiceTagPrefix = "task_git_service:"
	taskGitOriginTagPrefix  = "task_git_origin:"
	taskGitRepoTagPrefix    = "task_git_repo:"
	taskGitRefTagPrefix     = "task_git_ref:"
	taskGitDirTagPrefix     = "task_git_dir:"
	taskGitPolicyTagPrefix  = "task_git_policy:"

	TaskGitPolicyManual      = "manual"
	TaskGitPolicyAutoDraftPR = "auto_draft_pr"
	TaskGitPolicyAutoPR      = "auto_pr"
)

var taskGitTagPrefixes = []string{
	taskGitServiceTagPrefix,
	taskGitOriginTagPrefix,
	taskGitRepoTagPrefix,
	taskGitRefTagPrefix,
	taskGitDirTagPrefix,
	taskGitPolicyTagPrefix,
}

var taskGitFlush = func(store *memory.Store) error { return store.Flush() }

// ConnectTaskGit binds a GitHub/GitLab repository to a local or SSH coding
// task. Only non-secret association metadata is stored on the task.
func (a *App) ConnectTaskGit(projectPath string, body CloudGitConnect) (CloudGitPublic, error) {
	if a == nil {
		return CloudGitPublic{}, fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return CloudGitPublic{}, fmt.Errorf("project path is required")
	}

	remoteCodingTaskMu.Lock()
	defer remoteCodingTaskMu.Unlock()
	// DeleteTask publishes its tombstone under the same per-task lifecycle lock
	// before dropping the record. Holding it through the artifact write ensures
	// a completed delete can never be followed by an artifact resurrection,
	// without blocking unrelated tasks' directory operations.
	lifecycle := taskLifecycleLock(projectPath)
	if lifecycle == nil {
		return CloudGitPublic{}, fmt.Errorf("project path is required")
	}
	defer lifecycle()
	if a.projectTaskDeleting(projectPath) {
		return CloudGitPublic{}, fmt.Errorf("task is deleting")
	}

	runtimeState, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtimeState == nil || runtimeState.Store == nil {
		return CloudGitPublic{}, fmt.Errorf("memory store unavailable")
	}
	store := runtimeState.Store
	pi := store.ProjectIndex()
	if pi == nil {
		return CloudGitPublic{}, fmt.Errorf("project index unavailable")
	}
	rec := taskGitProjectRecord(pi, projectPath)
	if rec == nil {
		return CloudGitPublic{}, fmt.Errorf("task not found: %s", projectPath)
	}
	projectPath = rec.ProjectPath
	if codingModeForProjectRecord(*rec) == "" {
		return CloudGitPublic{}, fmt.Errorf("not a local or remote coding task")
	}

	switch strings.ToLower(strings.TrimSpace(body.Source)) {
	case "", "account", "credential":
	default:
		return CloudGitPublic{}, fmt.Errorf("不支持的凭据来源")
	}
	view, err := normalizeTaskGitConnect(body)
	if err != nil {
		return CloudGitPublic{}, err
	}
	previous := taskGitViewFromTags(rec.Tags)
	if view.Ref == "" && previous.Connected && previous.Service == view.Service && previous.Origin == view.Origin && previous.Repo == view.Repo {
		view.Ref = previous.Ref
	}
	if strings.TrimSpace(body.CommitPolicy) == "" && previous.Connected && previous.CommitPolicy != "" {
		view.CommitPolicy = previous.CommitPolicy
	}
	if view.CommitPolicy == "" {
		view.CommitPolicy = TaskGitPolicyAutoDraftPR
	}
	gitTags := []string{
		taskGitServiceTagPrefix + view.Service,
		taskGitOriginTagPrefix + view.Origin,
		taskGitRepoTagPrefix + view.Repo,
		taskGitPolicyTagPrefix + view.CommitPolicy,
	}
	if view.Ref != "" {
		gitTags = append(gitTags, taskGitRefTagPrefix+view.Ref)
	}
	// An empty directory clears a previous subdirectory. Ref stays when the
	// same repository is saved without one; the directory does not.
	if view.Dir != "" {
		gitTags = append(gitTags, taskGitDirTagPrefix+view.Dir)
	}

	identityPath := taskArtifactIdentityPath(projectPath, rec.Tags)
	identity := []string{taskLegacyManualTag, taskLegacyRecentTag, identityPath}
	updatedTags := append([]string(nil), identity...)
	seen := map[string]struct{}{identity[0]: {}, identity[1]: {}, identity[2]: {}}
	for _, tag := range rec.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || taskGitTag(tag) || (!shouldKeepTaskTagOnRemoteMetaUpdate(tag) && !isRemoteCodingMetaTag(tag)) {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		updatedTags = append(updatedTags, tag)
	}
	for _, tag := range gitTags {
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		updatedTags = append(updatedTags, tag)
	}

	taskFile := filepath.Join(projectPath, "task.md")
	content := ""
	data, readErr := os.ReadFile(taskFile)
	if readErr == nil {
		content = string(data)
	} else if !os.IsNotExist(readErr) {
		return CloudGitPublic{}, fmt.Errorf("read task.md: %w", readErr)
	}
	if strings.TrimSpace(content) == "" {
		title := strings.TrimSpace(rec.Name)
		if title == "" {
			title = "coding task"
		}
		content = fmt.Sprintf("# %s\n\nCreated from task management.\n", title)
		if err := atomicWriteFile(taskFile, []byte(content)); err != nil {
			return CloudGitPublic{}, fmt.Errorf("create task.md: %w", err)
		}
	}
	title := strings.TrimSpace(rec.Name)
	if title == "" {
		title = "coding task"
	}
	previousEntry, hadPreviousEntry := taskGitArtifactEntry(store, identity)
	result, err := store.UpsertTaskArtifact(memory.TaskArtifactUpsertOptions{
		Title:               title,
		Content:             content,
		Tags:                updatedTags,
		IdentityTagCount:    3,
		SourceType:          "manual",
		SourceURL:           taskFile,
		DisableContentDedup: true,
		MergeExistingTags: func(existing, desired []string) []string {
			return mergeTagsReplacePrefixed(existing, desired, taskGitTagPrefixes)
		},
	})
	if err != nil {
		return CloudGitPublic{}, err
	}
	if err := taskGitFlush(store); err != nil {
		var rollbackErr error
		if hadPreviousEntry {
			rollbackErr = store.RestoreTaskArtifactEntry(previousEntry)
		} else if result.EntryID != "" {
			rollbackErr = store.DeleteEntryForHost(result.EntryID)
		}
		if rollbackErr != nil {
			log.Printf("[task_git] rollback repository binding failed: %v", rollbackErr)
		} else {
			rollbackTags := make([]string, 0, len(taskGitTagPrefixes))
			for _, tag := range previousEntry.Tags {
				if taskGitTag(tag) {
					rollbackTags = append(rollbackTags, tag)
				}
			}
			pi.ReplacePrefixedTags(projectPath, taskGitTagPrefixes, taskGitProjectTags(rec.Tags, rollbackTags))
			if flushErr := taskGitFlush(store); flushErr != nil {
				log.Printf("[task_git] flush repository binding rollback failed: %v", flushErr)
			}
		}
		return CloudGitPublic{}, fmt.Errorf("persist task repository: %w", err)
	}
	pi.ReplacePrefixedTags(projectPath, taskGitTagPrefixes, taskGitProjectTags(rec.Tags, gitTags))
	a.emitProjectIndexChanged(projectPath)
	return view, nil
}

// GetTaskGit returns the non-secret repository association for a coding task.
func (a *App) GetTaskGit(projectPath string) (CloudGitPublic, error) {
	if a == nil {
		return CloudGitPublic{}, fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return CloudGitPublic{}, fmt.Errorf("project path is required")
	}
	remoteCodingTaskMu.Lock()
	defer remoteCodingTaskMu.Unlock()
	runtimeState, release := a.acquireSharedMemoryRuntime()
	defer release()
	if runtimeState == nil || runtimeState.Store == nil {
		return CloudGitPublic{}, fmt.Errorf("memory store unavailable")
	}
	pi := runtimeState.Store.ProjectIndex()
	if pi == nil {
		return CloudGitPublic{}, fmt.Errorf("project index unavailable")
	}
	rec := taskGitProjectRecord(pi, projectPath)
	if rec == nil {
		return CloudGitPublic{}, fmt.Errorf("task not found: %s", projectPath)
	}
	if codingModeForProjectRecord(*rec) == "" {
		return CloudGitPublic{}, fmt.Errorf("not a local or remote coding task")
	}
	return taskGitViewFromTags(rec.Tags), nil
}

func taskGitProjectRecord(pi *memory.ProjectIndex, projectPath string) *memory.ProjectRecord {
	if pi == nil {
		return nil
	}
	if rec := pi.Get(projectPath); rec != nil {
		return rec
	}
	if runtime.GOOS != "windows" {
		return nil
	}
	matches := pi.ListAllMatching(func(rec memory.ProjectRecord) bool {
		return strings.EqualFold(rec.ProjectPath, projectPath)
	})
	if len(matches) == 0 {
		return nil
	}
	return &matches[0]
}

func taskGitArtifactEntry(store *memory.Store, identity []string) (memory.Entry, bool) {
	if store == nil || len(identity) == 0 {
		return memory.Entry{}, false
	}
	for _, entry := range store.List(memory.CategoryTaskArtifact, "") {
		if !taskGitEntryHasTags(entry, identity) {
			continue
		}
		return entry, true
	}
	return memory.Entry{}, false
}

func taskGitEntryHasTags(entry memory.Entry, tags []string) bool {
	for _, wanted := range tags {
		matched := false
		for _, tag := range entry.Tags {
			if tag == wanted {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func normalizeTaskGitConnect(body CloudGitConnect) (CloudGitPublic, error) {
	service := strings.ToLower(strings.TrimSpace(body.Service))
	if service != "github" && service != "gitlab" {
		return CloudGitPublic{}, fmt.Errorf("代码平台只支持 GitHub 或 GitLab")
	}
	origin := strings.TrimSpace(body.Origin)
	if origin == "" {
		if service == "github" {
			origin = "https://github.com"
		} else {
			origin = "https://gitlab.com"
		}
	}
	if !accountHTTPSRootOrigin(origin) {
		return CloudGitPublic{}, fmt.Errorf("站点地址必须是 HTTPS 站点根地址")
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed == nil {
		return CloudGitPublic{}, fmt.Errorf("站点地址无效")
	}
	origin = strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
	if service == "github" {
		host := hostOfOrigin(origin)
		if host != "github.com" && host != "www.github.com" {
			return CloudGitPublic{}, fmt.Errorf("GitHub 仓库地址必须属于 github.com")
		}
		origin = "https://github.com"
	} else if host := hostOfOrigin(origin); host == "github.com" || host == "www.github.com" {
		return CloudGitPublic{}, fmt.Errorf("GitLab 站点地址不能是 github.com")
	}
	dir, err := normalizeTaskGitDir(body.Dir)
	if err != nil {
		return CloudGitPublic{}, err
	}

	repo := strings.Trim(strings.TrimSpace(body.Repo), "/")
	repo = strings.TrimSuffix(repo, ".git")
	repo = strings.Trim(repo, "/")
	parts := strings.Split(repo, "/")
	if len(parts) < 2 || (service == "github" && len(parts) != 2) {
		return CloudGitPublic{}, fmt.Errorf("仓库路径格式应为 owner/repo 或 group/subgroup/repo")
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return CloudGitPublic{}, fmt.Errorf("仓库路径无效")
		}
		for _, r := range part {
			if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`\\?#@:%`, r) {
				return CloudGitPublic{}, fmt.Errorf("仓库路径无效")
			}
		}
	}
	if len([]rune(repo)) > 255 {
		return CloudGitPublic{}, fmt.Errorf("仓库路径过长")
	}

	ref := strings.TrimSpace(body.Ref)
	if ref != "" && !validTaskGitRef(ref) {
		return CloudGitPublic{}, fmt.Errorf("分支或标签无效")
	}

	policy, err := normalizeTaskGitPolicy(body.CommitPolicy)
	if err != nil {
		return CloudGitPublic{}, err
	}

	return CloudGitPublic{
		Connected:    true,
		Service:      service,
		Origin:       origin,
		Repo:         repo,
		Ref:          ref,
		Dir:          dir,
		CommitPolicy: policy,
	}, nil
}

// normalizeTaskGitPolicy validates the 3-tier task commit policy. An empty
// value defaults to auto_draft_pr.
func normalizeTaskGitPolicy(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", TaskGitPolicyAutoDraftPR:
		return TaskGitPolicyAutoDraftPR, nil
	case TaskGitPolicyManual:
		return TaskGitPolicyManual, nil
	case TaskGitPolicyAutoPR:
		return TaskGitPolicyAutoPR, nil
	default:
		return "", fmt.Errorf("不支持的提交策略: %s", raw)
	}
}

// normalizeTaskGitDir accepts a repository-relative subdirectory and returns
// "" for the repository root. Leading "./" and slashes are the root, not a
// directory. ".." and absolute paths are rejected.
func normalizeTaskGitDir(raw string) (string, error) {
	dir := strings.TrimSpace(raw)
	if dir == "" {
		return "", nil
	}
	dir = strings.ReplaceAll(dir, "\\", "/")
	for strings.HasPrefix(dir, "./") {
		dir = strings.TrimPrefix(dir, "./")
	}
	dir = strings.Trim(dir, "/")
	if dir == "" || dir == "." {
		return "", nil
	}
	if len([]rune(dir)) > 200 {
		return "", fmt.Errorf("子目录路径过长")
	}
	if strings.Contains(dir, ":") {
		return "", fmt.Errorf("子目录必须是仓库内的相对路径")
	}
	for _, part := range strings.Split(dir, "/") {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("子目录路径无效")
		}
		for _, r := range part {
			if unicode.IsControl(r) {
				return "", fmt.Errorf("子目录路径无效")
			}
		}
	}
	return dir, nil
}

func validTaskGitRef(ref string) bool {
	if ref == "" || ref == "@" || len([]rune(ref)) > 255 || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") ||
		strings.HasSuffix(ref, ".") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.Contains(ref, "//") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	for _, r := range ref {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("~^:?*[\\", r) {
			return false
		}
	}
	return true
}

func taskGitViewFromTags(tags []string) CloudGitPublic {
	view := CloudGitPublic{}
	for _, tag := range tags {
		switch {
		case strings.HasPrefix(tag, taskGitServiceTagPrefix):
			view.Service = strings.TrimPrefix(tag, taskGitServiceTagPrefix)
		case strings.HasPrefix(tag, taskGitOriginTagPrefix):
			view.Origin = strings.TrimPrefix(tag, taskGitOriginTagPrefix)
		case strings.HasPrefix(tag, taskGitRepoTagPrefix):
			view.Repo = strings.TrimPrefix(tag, taskGitRepoTagPrefix)
		case strings.HasPrefix(tag, taskGitRefTagPrefix):
			view.Ref = strings.TrimPrefix(tag, taskGitRefTagPrefix)
		case strings.HasPrefix(tag, taskGitDirTagPrefix):
			view.Dir = strings.TrimPrefix(tag, taskGitDirTagPrefix)
		case strings.HasPrefix(tag, taskGitPolicyTagPrefix):
			view.CommitPolicy = strings.TrimPrefix(tag, taskGitPolicyTagPrefix)
		}
	}
	if view.Service == "" || view.Repo == "" {
		return CloudGitPublic{}
	}
	// A bad subdirectory must not hide the repository itself.
	normalized, err := normalizeTaskGitConnect(CloudGitConnect{
		Service:      view.Service,
		Origin:       view.Origin,
		Repo:         view.Repo,
		Ref:          view.Ref,
		Dir:          view.Dir,
		CommitPolicy: view.CommitPolicy,
	})
	if err != nil && view.Dir != "" {
		view.Dir = ""
		normalized, err = normalizeTaskGitConnect(CloudGitConnect{
			Service:      view.Service,
			Origin:       view.Origin,
			Repo:         view.Repo,
			Ref:          view.Ref,
			CommitPolicy: view.CommitPolicy,
		})
	}
	if err != nil {
		return CloudGitPublic{}
	}
	return normalized
}

func taskGitTag(tag string) bool {
	for _, prefix := range taskGitTagPrefixes {
		if strings.HasPrefix(tag, prefix) {
			return true
		}
	}
	return false
}

// Task artifacts exclude project-only sediment, but derived index rebuilds must
// not drop those tags from the project on either commit or rollback.
func taskGitProjectTags(existing, gitTags []string) []string {
	tags := make([]string, 0, len(existing)+len(gitTags))
	seen := make(map[string]struct{}, len(existing)+len(gitTags))
	for _, tag := range existing {
		tag = strings.TrimSpace(tag)
		if tag == "" || taskGitTag(tag) {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		tags = append(tags, tag)
	}
	for _, tag := range gitTags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		tags = append(tags, tag)
	}
	return tags
}
