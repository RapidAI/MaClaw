package guiapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

const (
	repoWikiDir          = ".repowiki"
	repoWikiStateFile    = ".repowiki/.state.json"
	repoWikiPollInterval = 10 * time.Minute
)

type RepoWikiPage struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Content string `json:"content,omitempty"`
}

type RepoWikiStatus struct {
	Enabled    bool           `json:"enabled"`
	Generating bool           `json:"generating"`
	Ready      bool           `json:"ready"`
	Pages      []RepoWikiPage `json:"pages"`
	UpdatedAt  string         `json:"updated_at,omitempty"`
	Error      string         `json:"error,omitempty"`
}

type repoWikiRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type repoWikiDiskState struct {
	Version     int    `json:"version"`
	Fingerprint string `json:"fingerprint"`
	UpdatedAt   string `json:"updated_at"`
}

func (a *App) GetRepoWiki(projectPath string) RepoWikiStatus {
	if a == nil {
		return RepoWikiStatus{Error: "AI assistant not initialized"}
	}
	return a.repoWikiStatus(projectPath)
}

func (a *App) RefreshRepoWiki(projectPath string) RepoWikiStatus {
	if a == nil {
		return RepoWikiStatus{Error: "AI assistant not initialized"}
	}
	a.startRepoWikiRun(projectPath, false)
	return a.repoWikiStatus(projectPath)
}

func (a *App) SetRepoWikiEnabled(projectPath string, enabled bool) (RepoWikiStatus, error) {
	if a == nil {
		return RepoWikiStatus{}, fmt.Errorf("AI assistant not initialized")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return RepoWikiStatus{}, fmt.Errorf("project path is required")
	}
	ws, err := a.newRepoWikiWorkspace(projectPath)
	if err != nil {
		return RepoWikiStatus{}, err
	}
	if !enabled {
		a.cancelRepoWikiRun(projectPath)
		if err := ws.removeDir(); err != nil {
			return RepoWikiStatus{}, err
		}
		a.setRepoWikiError(projectPath, "")
		return a.repoWikiStatus(projectPath), nil
	}
	exists, err := ws.dirExists()
	if err != nil {
		return RepoWikiStatus{}, err
	}
	if !exists {
		if err := ws.mkdirDir(); err != nil {
			return RepoWikiStatus{}, err
		}
		if err := ws.writeFile(".repowiki/index.md", []byte(repoWikiPlaceholderIndex())); err != nil {
			return RepoWikiStatus{}, err
		}
	}
	a.setRepoWikiError(projectPath, "")
	a.startRepoWikiRun(projectPath, true)
	return a.repoWikiStatus(projectPath), nil
}

func (a *App) GetRepoWikiPage(projectPath, pagePath string) (RepoWikiPage, error) {
	if a == nil {
		return RepoWikiPage{}, fmt.Errorf("AI assistant not initialized")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	pagePath, err := cleanRepoWikiPagePath(pagePath)
	if err != nil {
		return RepoWikiPage{}, err
	}
	ws, err := a.newRepoWikiWorkspace(projectPath)
	if err != nil {
		return RepoWikiPage{}, err
	}
	exists, err := ws.dirExists()
	if err != nil {
		return RepoWikiPage{}, err
	}
	if !exists {
		return RepoWikiPage{}, fmt.Errorf("Repo Wiki is not enabled")
	}
	data, err := ws.readFile(pagePath, repoWikiMaxPageBytes)
	if err != nil {
		return RepoWikiPage{}, err
	}
	return RepoWikiPage{Path: pagePath, Title: repoWikiPageTitle(pagePath), Content: string(data)}, nil
}

func (a *App) repoWikiStatus(projectPath string) RepoWikiStatus {
	status := RepoWikiStatus{Pages: []RepoWikiPage{}}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		status.Error = "project path is required"
		return status
	}
	ws, err := a.newRepoWikiWorkspace(projectPath)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	exists, err := ws.dirExists()
	if err != nil {
		status.Error = err.Error()
		return status
	}
	if !exists {
		return status
	}
	status.Enabled = true
	status.Generating = a.repoWikiRunActive(projectPath)
	status.Error = a.repoWikiError(projectPath)
	pages, err := ws.listPages()
	if err != nil {
		if status.Error == "" {
			status.Error = err.Error()
		}
		return status
	}
	status.Pages = pages
	status.Ready = len(pages) > 0
	if state, err := ws.readState(); err == nil {
		status.UpdatedAt = state.UpdatedAt
	}
	return status
}

func (a *App) startRepoWikiRun(projectPath string, force bool) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" || a == nil {
		return
	}
	a.repoWikiMu.Lock()
	if a.repoWikiRuns == nil {
		a.repoWikiRuns = make(map[string]*repoWikiRun)
	}
	if _, ok := a.repoWikiRuns[projectPath]; ok {
		a.repoWikiMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &repoWikiRun{cancel: cancel, done: make(chan struct{})}
	a.repoWikiRuns[projectPath] = run
	a.repoWikiMu.Unlock()
	go func() {
		defer close(run.done)
		defer func() {
			a.repoWikiMu.Lock()
			if a.repoWikiRuns[projectPath] == run {
				delete(a.repoWikiRuns, projectPath)
			}
			a.repoWikiMu.Unlock()
			cancel()
			a.emitEvent("repo-wiki:status", map[string]string{"project_path": projectPath})
		}()
		if err := a.runRepoWikiGeneration(ctx, projectPath, force); err != nil && ctx.Err() == nil {
			a.setRepoWikiError(projectPath, err.Error())
			log.Printf("[repo-wiki] generation failed project=%q err=%v", projectPath, err)
		}
	}()
}

func (a *App) cancelRepoWikiRun(projectPath string) {
	a.repoWikiMu.Lock()
	run := a.repoWikiRuns[projectPath]
	a.repoWikiMu.Unlock()
	if run != nil {
		run.cancel()
		<-run.done
	}
}

func (a *App) repoWikiRunActive(projectPath string) bool {
	a.repoWikiMu.Lock()
	defer a.repoWikiMu.Unlock()
	_, ok := a.repoWikiRuns[projectPath]
	return ok
}

func (a *App) setRepoWikiError(projectPath, message string) {
	a.repoWikiMu.Lock()
	defer a.repoWikiMu.Unlock()
	if a.repoWikiErrors == nil {
		a.repoWikiErrors = make(map[string]string)
	}
	if strings.TrimSpace(message) == "" {
		delete(a.repoWikiErrors, projectPath)
		return
	}
	a.repoWikiErrors[projectPath] = message
}

func (a *App) repoWikiError(projectPath string) string {
	a.repoWikiMu.Lock()
	defer a.repoWikiMu.Unlock()
	return a.repoWikiErrors[projectPath]
}

func (a *App) runRepoWikiGeneration(ctx context.Context, projectPath string, force bool) error {
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if !a.waitForForegroundAgentIdle(waitCtx, "repo-wiki", "") {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("timed out waiting for foreground agent idle")
	}
	ws, err := a.newRepoWikiWorkspace(projectPath)
	if err != nil {
		return err
	}
	exists, err := ws.dirExists()
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	snapshot, err := a.scanRepoWikiSnapshot(ctx, projectPath, ws)
	if err != nil {
		return err
	}
	fingerprint := repoWikiSnapshotFingerprint(snapshot)
	if state, readErr := ws.readState(); readErr == nil && !force && state.Fingerprint == fingerprint {
		return nil
	}
	pages, err := a.generateRepoWikiPages(ctx, projectPath, snapshot)
	if err != nil {
		return err
	}
	for _, page := range pages {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		exists, err := ws.dirExists()
		if err != nil {
			return err
		}
		if !exists {
			return nil
		}
		if err := ws.writeFile(page.Path, []byte(page.Content)); err != nil {
			return err
		}
	}
	state := repoWikiDiskState{Version: 1, Fingerprint: fingerprint, UpdatedAt: time.Now().UTC().Format(time.RFC3339)}
	raw, _ := json.Marshal(state)
	if err := ws.writeFile(repoWikiStateFile, raw); err != nil {
		return err
	}
	a.setRepoWikiError(projectPath, "")
	return nil
}

func (a *App) generateRepoWikiPages(ctx context.Context, projectPath string, snapshot repoWikiSnapshot) ([]RepoWikiPage, error) {
	fallback := fallbackRepoWikiPages(snapshot)
	cfg := a.repoWikiLLMConfig(projectPath)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return fallback, nil
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return fallback, nil
	}
	system := strings.TrimSpace(repoWikiGenerationSystemPrompt)
	messages := []interface{}{
		map[string]string{"role": "system", "content": system},
		map[string]string{"role": "user", "content": string(payload)},
	}
	ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "repowiki-background"})
	callCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	resp, err := doSimpleLLMRequestWithOptions(callCtx, cfg, messages, nil, 120*time.Second, simpleLLMRequestOptions{AwaitResponse: true})
	if err != nil {
		log.Printf("[repo-wiki] model generation unavailable, using structural fallback project=%q err=%v", projectPath, err)
		return fallback, nil
	}
	pages, parseErr := parseRepoWikiPages(resp.Content)
	if parseErr != nil || len(pages) == 0 {
		log.Printf("[repo-wiki] model output invalid, using structural fallback project=%q err=%v", projectPath, parseErr)
		return fallback, nil
	}
	return mergeRepoWikiPages(fallback, pages), nil
}

func (a *App) repoWikiLLMConfig(projectPath string) corelib.MaclawLLMConfig {
	if a.imHandler != nil {
		if cfg := a.imHandler.codingLightweightConfigForSession(projectSessionOwnerID(projectPath)); strings.TrimSpace(cfg.URL) != "" && strings.TrimSpace(cfg.Model) != "" {
			return cfg
		}
		return a.imHandler.getMaclawLLMConfig()
	}
	return corelib.MaclawLLMConfig{}
}

func cleanRepoWikiPagePath(value string) (string, error) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	value = strings.TrimPrefix(value, "./")
	if !strings.HasPrefix(value, repoWikiDir+"/") {
		return "", fmt.Errorf("path must be inside .repowiki")
	}
	rel := strings.TrimPrefix(value, repoWikiDir+"/")
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, ":") {
		return "", fmt.Errorf("invalid Repo Wiki page path")
	}
	rel = path.Clean(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/") || !strings.HasSuffix(strings.ToLower(rel), ".md") {
		return "", fmt.Errorf("invalid Repo Wiki page path")
	}
	return repoWikiDir + "/" + rel, nil
}

func repoWikiPageTitle(pagePath string) string {
	switch path.Base(pagePath) {
	case "index.md":
		return "项目介绍"
	case "architecture.md":
		return "技术架构"
	case "modules.md":
		return "模块介绍"
	case "files.md":
		return "代码文件"
	case "api.md":
		return "功能与 API"
	default:
		return strings.TrimSuffix(path.Base(pagePath), ".md")
	}
}

func repoWikiSnapshotFingerprint(snapshot repoWikiSnapshot) string {
	files := append([]repoWikiSnapshotFile(nil), snapshot.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	h := sha256.New()
	_, _ = h.Write([]byte(snapshot.RootName))
	for _, file := range files {
		_, _ = fmt.Fprintf(h, "\n%s\x00%d\x00%d\x00", file.Path, file.Size, file.ModifiedAt)
		_, _ = h.Write([]byte(file.Content))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func repoWikiPlaceholderIndex() string {
	return "# Repo Wiki\n\nRepo Wiki 已开启，正在后台生成项目文档。\n\n- [技术架构](architecture.md)\n- [模块介绍](modules.md)\n- [代码文件](files.md)\n- [功能与 API](api.md)\n"
}

const repoWikiGenerationSystemPrompt = `你是仓库文档生成器。根据提供的有界仓库快照生成准确、可导航的 Markdown Repo Wiki。
只输出 JSON 对象，不要代码围栏或解释。格式：{"pages":[{"path":"index.md","title":"项目介绍","content":"# ..."}]}。
必须生成且仅生成以下路径：index.md、architecture.md、modules.md、files.md、api.md。
内容要求：
1. index.md 包含项目介绍和目录；目录使用相对 Markdown 链接指向另外四页。
2. architecture.md 说明主要技术栈、分层、关键组件及数据/控制流。
3. modules.md 按职责划分模块，说明模块职责、关键目录和模块间关系。
4. files.md 列出各模块的代表性代码文件，并链接到相关模块说明。
5. api.md 整理快照中能证实的内部/外部 API、命令、事件或接口；无法证实时明确说明，不要编造。
6. 页面之间使用相对链接，例如 [模块介绍](modules.md)；页内目录使用标题锚点。
7. 使用仓库主要语言，中文仓库优先中文。只陈述快照中有证据的内容，避免堆砌空话。
8. 每页控制在 12KB 以内。`
