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
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

const (
	repoWikiDir              = ".repowiki"
	repoWikiStateFile        = ".repowiki/.state.json"
	repoWikiMaintenanceDelay = 45 * time.Second
)

var repoWikiMaintenanceAfterWait = func(delay time.Duration, callback func()) {
	time.Sleep(delay)
	callback()
}

var repoWikiWaitForForegroundIdle = (*App).waitForForegroundAgentIdle

// repoWikiForegroundBusy is the non-blocking half of the idle wait. The
// generation slot must be released before the blocking wait, or one coding
// turn pins every repository's wiki run.
var repoWikiForegroundBusy = func(a *App) bool {
	if a == nil {
		return false
	}
	if a.activeForegroundAgentLoopsForWait("") != 0 {
		return true
	}
	return foregroundAgentQuietUntil("").After(time.Now())
}
var repoWikiEnableMu sync.Mutex

type RepoWikiPage struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	Content   string `json:"content,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type RepoWikiStatus struct {
	Enabled    bool           `json:"enabled"`
	Generating bool           `json:"generating"`
	Ready      bool           `json:"ready"`
	Pages      []RepoWikiPage `json:"pages"`
	UpdatedAt  string         `json:"updated_at,omitempty"`
	Error      string         `json:"error,omitempty"`
	// Revision orders commits. A read taken before a later commit must lose
	// even when its response arrives afterwards. Zero is omitted so an old
	// payload stays unordered.
	Revision uint64 `json:"revision,omitempty"`
}

type repoWikiRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type repoWikiPendingRun struct {
	force bool
}

type repoWikiMaintenanceWaiter struct {
	_ byte
}

type repoWikiDiskState struct {
	Version         int    `json:"version"`
	Fingerprint     string `json:"fingerprint"`
	TreeFingerprint string `json:"tree_fingerprint,omitempty"`
	Generator       string `json:"generator,omitempty"`
	UpdatedAt       string `json:"updated_at"`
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

func repoWikiGeneratedFilePath(filePath string) bool {
	value := strings.TrimSpace(strings.ReplaceAll(filePath, "\\", "/"))
	for strings.HasPrefix(value, "./") {
		value = strings.TrimPrefix(value, "./")
	}
	value = strings.TrimPrefix(value, "/")
	return strings.HasPrefix(strings.ToLower(value), repoWikiDir+"/")
}

// ScheduleRepoWikiMaintenance coalesces code-change notifications per project.
func (a *App) ScheduleRepoWikiMaintenance(projectPath string) {
	if a == nil {
		return
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return
	}
	a.repoWikiMu.Lock()
	if a.repoWikiMaintenanceSleeping == nil {
		a.repoWikiMaintenanceSleeping = make(map[string]*repoWikiMaintenanceWaiter)
	}
	if _, sleeping := a.repoWikiMaintenanceSleeping[projectPath]; sleeping {
		a.repoWikiMu.Unlock()
		return
	}
	waiter := &repoWikiMaintenanceWaiter{}
	a.repoWikiMaintenanceSleeping[projectPath] = waiter
	a.repoWikiMu.Unlock()
	go func() {
		repoWikiMaintenanceAfterWait(repoWikiMaintenanceDelay, func() {
			a.repoWikiMu.Lock()
			defer a.repoWikiMu.Unlock()
			if a.repoWikiMaintenanceSleeping[projectPath] != waiter {
				return
			}
			delete(a.repoWikiMaintenanceSleeping, projectPath)
			startRepoWikiRunLocked(a, projectPath, false)
		})
	}()
}

func (a *App) SetRepoWikiEnabled(projectPath string, enabled bool) (RepoWikiStatus, error) {
	if a == nil {
		return RepoWikiStatus{}, fmt.Errorf("AI assistant not initialized")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return RepoWikiStatus{}, fmt.Errorf("project path is required")
	}
	repoWikiEnableMu.Lock()
	defer repoWikiEnableMu.Unlock()
	ws, err := a.newRepoWikiWorkspace(projectPath)
	if err != nil {
		return RepoWikiStatus{}, err
	}
	if !enabled {
		a.cancelRepoWikiRun(projectPath)
		exists, err := ws.dirExists()
		if err != nil {
			return RepoWikiStatus{}, err
		}
		if exists {
			if err := ws.removeDir(); err != nil {
				return RepoWikiStatus{}, err
			}
		}
		a.setRepoWikiError(projectPath, "")
		// Bump only after the directory is gone. A status read taken while the
		// run was still stopping observed the old tree and must lose.
		a.bumpRepoWikiRevision(projectPath)
		return a.repoWikiStatus(projectPath), nil
	}
	status, startGeneration, err := a.prepareRepoWikiEnable(projectPath, ws)
	if err != nil || !startGeneration {
		return status, err
	}
	// The run publishes its own result. Reading the live status here can
	// already contain that result's error, and the client treats any error
	// on this response as an enable failure.
	return a.admitRepoWikiEnable(projectPath, status), nil
}

// admitRepoWikiEnable starts generation and returns the snapshot taken at
// admission. Generating follows the run that is now in the map. Error stays
// empty: a failure the run records is a later revision, not this response.
func (a *App) admitRepoWikiEnable(projectPath string, status RepoWikiStatus) RepoWikiStatus {
	projectPath = normalizeProjectSessionPath(projectPath)
	a.startRepoWikiRun(projectPath, true)
	status.Generating = a.repoWikiRunActive(projectPath)
	status.Error = ""
	return status
}

// repoWikiWritePlaceholder writes one page that is not already on disk.
// Tests replace it to fail after the directory exists.
var repoWikiWritePlaceholder = func(ws *repoWikiWorkspace, page RepoWikiPage) error {
	return ws.writeFile(page.Path, []byte(page.Content))
}

func installRepoWikiPlaceholders(ws *repoWikiWorkspace) error {
	for _, page := range repoWikiPlaceholderPages() {
		if _, err := ws.readFile(page.Path, 64); err != nil {
			if !repoWikiMissingError(err) {
				return err
			}
			if err := repoWikiWritePlaceholder(ws, page); err != nil {
				return err
			}
		}
	}
	return nil
}

// repoWikiDirectoryExists is the enable-time check. Tests replace it to
// simulate a directory appearing after this check and before mkdir.
var repoWikiDirectoryExists = func(ws *repoWikiWorkspace) (bool, error) {
	return ws.dirExists()
}

// prepareRepoWikiEnable creates .repowiki when it is missing and fills pages
// that are not there yet. A directory this call created is removed when a
// later step fails. A directory that was already present stays, and the
// returned status is the live wiki with a nil error so the caller can publish it.
func (a *App) prepareRepoWikiEnable(projectPath string, ws *repoWikiWorkspace) (RepoWikiStatus, bool, error) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" || ws == nil {
		return RepoWikiStatus{}, false, fmt.Errorf("project path is required")
	}
	exists, err := repoWikiDirectoryExists(ws)
	if err != nil {
		return RepoWikiStatus{}, false, err
	}
	created := false
	if !exists {
		// mkdir itself decides. A directory that appeared after the check, or
		// a mkdir that only found one, must not be recorded as ours.
		created, err = ws.mkdirDir()
		if err != nil {
			// A lost response can follow a successful remote mkdir. Re-read the
			// directory authority instead of reporting failure while it is enabled.
			appeared, checkErr := ws.dirExists()
			if checkErr != nil || !appeared {
				return RepoWikiStatus{}, false, err
			}
			created = false
		}
	}
	if err := installRepoWikiPlaceholders(ws); err != nil {
		status, undoErr := a.undoRepoWikiEnable(projectPath, ws, created, err)
		return status, false, undoErr
	}
	a.setRepoWikiError(projectPath, "")
	a.bumpRepoWikiRevision(projectPath)
	return a.repoWikiStatusFromWorkspace(projectPath, ws), true, nil
}

func (a *App) undoRepoWikiEnable(projectPath string, ws *repoWikiWorkspace, created bool, cause error) (RepoWikiStatus, error) {
	if created {
		if err := ws.removeCreatedDir(); err != nil {
			log.Printf("[repo-wiki] rollback failed project=%q err=%v", projectPath, err)
		} else {
			return RepoWikiStatus{}, cause
		}
	}
	a.setRepoWikiError(projectPath, cause.Error())
	a.bumpRepoWikiRevision(projectPath)
	status := a.repoWikiStatusFromWorkspace(projectPath, ws)
	if status.Error == "" {
		status.Error = cause.Error()
	}
	return status, nil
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
	return readRepoWikiPage(ws, pagePath)
}

// readRepoWikiPage reads past the cap, including any removable navigation
// prefix, then drops a trailing partial rune. A raw cut at 512KB can land
// inside a multibyte character on a page the user edited.
func readRepoWikiPage(ws *repoWikiWorkspace, pagePath string) (RepoWikiPage, error) {
	navigation := repoWikiPageNavigation(pagePath)
	prefixLimit := len(navigation) + len("\uFEFF") + repoWikiNavigationPrefixSlack
	if crlfNavigation := strings.ReplaceAll(navigation, "\n", "\r\n"); len(crlfNavigation) > prefixLimit {
		prefixLimit = len(crlfNavigation)
	}
	data, err := ws.readFile(pagePath, repoWikiMaxPageBytes+prefixLimit+1)
	if err != nil {
		return RepoWikiPage{}, err
	}
	content := repoWikiStripPageNavigation(string(data), navigation)
	bodyLimit := repoWikiMaxPageBytes - len(navigation)
	truncated := len(content) > bodyLimit
	if truncated {
		content = repoWikiTruncateUTF8(content, bodyLimit)
	}
	content = navigation + content
	return RepoWikiPage{Path: pagePath, Title: repoWikiPageTitle(pagePath), Content: content, Truncated: truncated}, nil
}

func (a *App) repoWikiStatus(projectPath string) RepoWikiStatus {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return RepoWikiStatus{Pages: []RepoWikiPage{}, Error: "project path is required"}
	}
	ws, err := a.newRepoWikiWorkspace(projectPath)
	if err != nil {
		return RepoWikiStatus{Pages: []RepoWikiPage{}, Error: err.Error(), Revision: a.repoWikiRevision(projectPath)}
	}
	return a.repoWikiStatusFromWorkspace(projectPath, ws)
}

func (a *App) repoWikiStatusFromWorkspace(projectPath string, ws *repoWikiWorkspace) RepoWikiStatus {
	// The directory read and the revision are not one atomic snapshot. If a
	// commit lands in between, retry so a pre-delete body cannot wear the
	// post-delete revision.
	projectPath = normalizeProjectSessionPath(projectPath)
	var status RepoWikiStatus
	firstRevision := a.repoWikiRevision(projectPath)
	for attempt := 0; attempt < 4; attempt++ {
		before := a.repoWikiRevision(projectPath)
		status = a.repoWikiWorkspaceStatus(projectPath, ws)
		after := a.repoWikiRevision(projectPath)
		if before == after {
			status.Revision = after
			return status
		}
	}
	// Never label a body observed across a commit as the newest snapshot.
	// The older revision lets the frontend's ordering fence reject it.
	status.Revision = firstRevision
	status.Error = "Repo Wiki 状态正在更新，请重试"
	return status
}

func (a *App) repoWikiWorkspaceStatus(projectPath string, ws *repoWikiWorkspace) RepoWikiStatus {
	status := RepoWikiStatus{Pages: []RepoWikiPage{}}
	projectPath = normalizeProjectSessionPath(projectPath)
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
	startRepoWikiRunLocked(a, projectPath, force)
	a.repoWikiMu.Unlock()
}

func startRepoWikiRunLocked(a *App, projectPath string, force bool) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" || a == nil {
		return
	}
	if a.repoWikiRuns == nil {
		a.repoWikiRuns = make(map[string]*repoWikiRun)
	}
	if _, ok := a.repoWikiRuns[projectPath]; ok {
		if a.repoWikiPending == nil {
			a.repoWikiPending = make(map[string]repoWikiPendingRun)
		}
		pending := a.repoWikiPending[projectPath]
		pending.force = pending.force || force
		a.repoWikiPending[projectPath] = pending
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &repoWikiRun{cancel: cancel, done: make(chan struct{})}
	a.repoWikiRuns[projectPath] = run
	go func() {
		defer close(run.done)
		defer func() {
			a.repoWikiMu.Lock()
			if a.repoWikiRuns[projectPath] == run {
				delete(a.repoWikiRuns, projectPath)
			}
			pending, rerun := a.repoWikiPending[projectPath]
			delete(a.repoWikiPending, projectPath)
			revision := uint64(0)
			cancelled := ctx.Err() != nil
			if !cancelled {
				if a.repoWikiRevisions == nil {
					a.repoWikiRevisions = make(map[string]uint64)
				}
				a.repoWikiRevisions[projectPath]++
				revision = a.repoWikiRevisions[projectPath]
			}
			a.repoWikiMu.Unlock()
			// Disable owns the next status. Emitting here would publish the
			// directory that disable is about to remove.
			if !cancelled {
				a.emitEvent("repo-wiki:status", map[string]string{"project_path": projectPath})
			}
			cancel()
			a.repoWikiMu.Lock()
			if !cancelled && rerun && a.repoWikiRevisions[projectPath] == revision {
				startRepoWikiRunLocked(a, projectPath, pending.force)
			}
			a.repoWikiMu.Unlock()
		}()
		if err := a.runRepoWikiGeneration(ctx, projectPath, force); err != nil && ctx.Err() == nil {
			a.setRepoWikiError(projectPath, err.Error())
			log.Printf("[repo-wiki] generation failed project=%q err=%v", projectPath, err)
		}
	}()
}

func (a *App) repoWikiGenerationGate() chan struct{} {
	a.repoWikiMu.Lock()
	defer a.repoWikiMu.Unlock()
	if a.repoWikiGate == nil {
		a.repoWikiGate = make(chan struct{}, 1)
	}
	return a.repoWikiGate
}

func (a *App) cancelRepoWikiRun(projectPath string) {
	a.repoWikiMu.Lock()
	run := a.repoWikiRuns[projectPath]
	delete(a.repoWikiPending, projectPath)
	delete(a.repoWikiMaintenanceSleeping, projectPath)
	if a.repoWikiRevisions == nil {
		a.repoWikiRevisions = make(map[string]uint64)
	}
	a.repoWikiRevisions[projectPath]++
	if run != nil {
		run.cancel()
	}
	a.repoWikiMu.Unlock()
	if run != nil {
		<-run.done
	}
}

func (a *App) bumpRepoWikiRevision(projectPath string) uint64 {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" || a == nil {
		return 0
	}
	a.repoWikiMu.Lock()
	defer a.repoWikiMu.Unlock()
	if a.repoWikiRevisions == nil {
		a.repoWikiRevisions = make(map[string]uint64)
	}
	a.repoWikiRevisions[projectPath]++
	return a.repoWikiRevisions[projectPath]
}

func (a *App) repoWikiRevision(projectPath string) uint64 {
	if a == nil {
		return 0
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	a.repoWikiMu.Lock()
	defer a.repoWikiMu.Unlock()
	return a.repoWikiRevisions[projectPath]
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

type repoWikiFileBackup struct {
	path    string
	data    []byte
	existed bool
}

func replaceRepoWikiFiles(ctx context.Context, ws *repoWikiWorkspace, files []RepoWikiPage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	backups := make([]repoWikiFileBackup, 0, len(files))
	for _, file := range files {
		data, err := ws.readFile(file.Path, repoWikiMaxPageBytes+1)
		if err != nil {
			if repoWikiMissingError(err) {
				backups = append(backups, repoWikiFileBackup{path: file.Path})
				continue
			}
			return err
		}
		if len(data) > repoWikiMaxPageBytes {
			return fmt.Errorf("Repo Wiki 页面过大，无法安全更新: %s", file.Path)
		}
		backups = append(backups, repoWikiFileBackup{path: file.Path, data: data, existed: true})
	}
	attempted := make([]repoWikiFileBackup, 0, len(backups))
	for i, file := range files {
		if err := ctx.Err(); err != nil {
			return rollbackRepoWikiFiles(ctx, ws, attempted, err)
		}
		attempted = append(attempted, backups[i])
		if err := ws.writeFile(file.Path, []byte(file.Content)); err != nil {
			return rollbackRepoWikiFiles(ctx, ws, attempted, err)
		}
	}
	return nil
}

func rollbackRepoWikiFiles(ctx context.Context, ws *repoWikiWorkspace, attempted []repoWikiFileBackup, cause error) error {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	rollbackWS := *ws
	rollbackWS.ctx = rollbackCtx
	var failures []string
	for i := len(attempted) - 1; i >= 0; i-- {
		backup := attempted[i]
		var err error
		if backup.existed {
			err = rollbackWS.writeFile(backup.path, backup.data)
		} else {
			err = rollbackWS.removeFile(backup.path)
			if repoWikiMissingError(err) {
				err = nil
			}
		}
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", backup.path, err))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%w; Repo Wiki 回滚失败: %s", cause, strings.Join(failures, "; "))
	}
	return cause
}

func (a *App) runRepoWikiGeneration(ctx context.Context, projectPath string, force bool) error {
	// Resolve remote workspaces only after the foreground is idle: opening an
	// SSH session or probing a cloud instance is real work, not local bookkeeping.
	if !repoWikiWaitForForegroundIdle(a, ctx, "repo-wiki", "") {
		return ctx.Err()
	}
	ws, err := a.newRepoWikiWorkspaceContext(ctx, projectPath)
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
	gate := a.repoWikiGenerationGate()
	// The slot covers the walk. Waiting for a coding turn stays outside it.
	held := false
	defer func() {
		if held {
			<-gate
		}
	}()
	for {
		select {
		case gate <- struct{}{}:
			held = true
		case <-ctx.Done():
			return ctx.Err()
		}
		if !repoWikiForegroundBusy(a) {
			break
		}
		<-gate
		held = false
		if !repoWikiWaitForForegroundIdle(a, ctx, "repo-wiki", "") {
			return ctx.Err()
		}
	}
	exists, err = ws.dirExists()
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	var snapshot repoWikiSnapshot
	if ws.kind == "local" {
		snapshot, err = scanLocalRepoWikiMetadata(ctx, ws.root)
	} else {
		snapshot, err = a.scanRepoWikiSnapshot(ctx, projectPath, ws, false)
	}
	if err != nil {
		return err
	}
	treeFP := repoWikiTreeFingerprint(snapshot)
	state, stateErr := ws.readState()
	priorError := a.repoWikiError(projectPath)
	modelReady := repoWikiModelConfigured(a.repoWikiLLMConfig(projectPath))
	now := time.Now()
	if repoWikiSnapshotIsCurrent(ws, state, stateErr, treeFP, "", force, priorError, modelReady, now) {
		return nil
	}
	if ws.kind == "local" {
		if err := readLocalRepoWikiBodies(ctx, ws.root, &snapshot); err != nil {
			return err
		}
	} else {
		snapshot, err = a.scanRepoWikiSnapshot(ctx, projectPath, ws, true)
		if err != nil {
			return err
		}
	}
	treeFP = repoWikiTreeFingerprint(snapshot)
	fingerprint := repoWikiSnapshotFingerprint(snapshot)
	if repoWikiSnapshotIsCurrent(ws, state, stateErr, "", fingerprint, force, priorError, modelReady, now) {
		a.backfillRepoWikiTreeFingerprint(projectPath, ws, state, stateErr, treeFP)
		return nil
	}
	pages, kind, err := a.generateRepoWikiPages(ctx, projectPath, snapshot)
	if err != nil {
		return err
	}
	state = repoWikiDiskState{Version: 1, Fingerprint: fingerprint, TreeFingerprint: treeFP, Generator: kind, UpdatedAt: repoWikiStamp(time.Now())}
	raw, _ := json.Marshal(state)
	files := append(append([]RepoWikiPage(nil), pages...), RepoWikiPage{Path: repoWikiStateFile, Content: string(raw)})
	if err := replaceRepoWikiFiles(ctx, ws, files); err != nil {
		return err
	}
	a.setRepoWikiError(projectPath, "")
	return nil
}

func (a *App) generateRepoWikiPages(ctx context.Context, projectPath string, snapshot repoWikiSnapshot) ([]RepoWikiPage, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	fallback := fallbackRepoWikiPages(snapshot)
	cfg := a.repoWikiLLMConfig(projectPath)
	if !repoWikiModelConfigured(cfg) {
		return fallback, repoWikiGeneratorStructural, nil
	}
	payload, err := repoWikiModelPayload(snapshot)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return fallback, repoWikiGeneratorFallback, nil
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
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		log.Printf("[repo-wiki] model generation unavailable, using structural fallback project=%q err=%v", projectPath, err)
		return fallback, repoWikiGeneratorFallback, nil
	}
	pages, parseErr := parseRepoWikiPages(resp.Content)
	if parseErr != nil || len(pages) == 0 {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		log.Printf("[repo-wiki] model output invalid, using structural fallback project=%q err=%v", projectPath, parseErr)
		return fallback, repoWikiGeneratorFallback, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	return mergeRepoWikiPages(fallback, pages), repoWikiGeneratorModel, nil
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

const (
	repoWikiGeneratorModel      = "model"
	repoWikiGeneratorFallback   = "fallback"
	repoWikiGeneratorStructural = "structural"
	repoWikiFallbackRetryAfter  = 15 * time.Minute
)

func repoWikiModelConfigured(cfg corelib.MaclawLLMConfig) bool {
	return strings.TrimSpace(cfg.URL) != "" && strings.TrimSpace(cfg.Model) != ""
}

func repoWikiStateMatches(state repoWikiDiskState, readErr error, treeFP, fullFP string, force bool, priorError string, modelReady bool, now time.Time) bool {
	if force || strings.TrimSpace(priorError) != "" || readErr != nil || repoWikiFallbackRetryDue(state, modelReady, now) {
		return false
	}
	if treeFP != "" && state.TreeFingerprint != "" && state.TreeFingerprint == treeFP {
		return true
	}
	return fullFP != "" && state.Fingerprint == fullFP
}

// The source fingerprint does not cover .repowiki itself. A matching tree
// still needs every required page on disk, or a deleted page would never
// be written again.
func repoWikiSnapshotIsCurrent(ws *repoWikiWorkspace, state repoWikiDiskState, stateErr error, treeFP, fullFP string, force bool, priorError string, modelReady bool, now time.Time) bool {
	if !repoWikiStateMatches(state, stateErr, treeFP, fullFP, force, priorError, modelReady, now) {
		return false
	}
	return repoWikiPagesReady(ws)
}

func repoWikiPagesReady(ws *repoWikiWorkspace) bool {
	if ws == nil {
		return false
	}
	pages, err := ws.listPages()
	if err != nil {
		return false
	}
	have := make(map[string]bool, len(pages))
	for _, page := range pages {
		have[path.Base(page.Path)] = true
	}
	for _, name := range repoWikiRequiredPages {
		if !have[name] {
			return false
		}
	}
	return true
}

// Snapshot stamps keep fractional seconds. Two completions in the same
// second must not look unchanged to the open preview. time.Parse with the
// RFC3339 layout still accepts these stamps, so the cooldown below does too.
func repoWikiStamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// A transient model failure, or pages written when no model was configured,
// used to stamp the tree fingerprint and then never try again. Retry only
// after the cooldown, and only when a model is configured. Pages that never
// recorded a generator stay as they are.
func repoWikiFallbackRetryDue(state repoWikiDiskState, modelReady bool, now time.Time) bool {
	if !modelReady || (state.Generator != repoWikiGeneratorFallback && state.Generator != repoWikiGeneratorStructural) {
		return false
	}
	updated, err := time.Parse(time.RFC3339, strings.TrimSpace(state.UpdatedAt))
	if err != nil {
		return true
	}
	return now.Sub(updated) >= repoWikiFallbackRetryAfter
}

func (a *App) backfillRepoWikiTreeFingerprint(projectPath string, ws *repoWikiWorkspace, state repoWikiDiskState, stateErr error, treeFP string) {
	if stateErr != nil || treeFP == "" || state.TreeFingerprint != "" {
		return
	}
	state.TreeFingerprint = treeFP
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	if err := ws.writeFile(repoWikiStateFile, raw); err != nil {
		log.Printf("[repo-wiki] tree fingerprint backfill failed project=%q err=%v", projectPath, err)
	}
}

func repoWikiSnapshotFingerprint(snapshot repoWikiSnapshot) string {
	files := append([]repoWikiSnapshotFile(nil), snapshot.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	h := sha256.New()
	// Coverage is part of the snapshot the pages describe. A sample that
	// stops being truncated must not reuse pages that still say it is incomplete.
	_, _ = fmt.Fprintf(h, "%s\x00%t", snapshot.RootName, snapshot.Truncated)
	for _, file := range files {
		_, _ = fmt.Fprintf(h, "\n%s\x00%d\x00%d\x00", file.Path, file.Size, file.ModifiedAt)
		_, _ = h.Write([]byte(file.Content))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func repoWikiTreeFingerprint(snapshot repoWikiSnapshot) string {
	files := append([]repoWikiSnapshotFile(nil), snapshot.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%t", snapshot.RootName, snapshot.Truncated)
	for _, file := range files {
		_, _ = fmt.Fprintf(h, "\n%s\x00%d\x00%d", file.Path, file.Size, file.ModifiedAt)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func repoWikiPlaceholderIndex() string {
	return "# Repo Wiki\n\nRepo Wiki 已开启，正在后台生成项目文档。\n\n- [技术架构](architecture.md)\n- [模块介绍](modules.md)\n- [代码文件](files.md)\n- [功能与 API](api.md)\n"
}

func repoWikiPlaceholderPages() []RepoWikiPage {
	stub := func(name, title string) RepoWikiPage {
		pagePath := repoWikiDir + "/" + name
		return RepoWikiPage{
			Path:    pagePath,
			Title:   title,
			Content: repoWikiWithPageNavigation(pagePath, "# "+title+"\n\n正在根据仓库生成这一页。\n\n- [项目介绍](index.md)\n"),
		}
	}
	return []RepoWikiPage{
		{Path: repoWikiDir + "/index.md", Title: "项目介绍", Content: repoWikiPlaceholderIndex()},
		stub("architecture.md", "技术架构"),
		stub("modules.md", "模块介绍"),
		stub("files.md", "代码文件"),
		stub("api.md", "功能与 API"),
	}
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
7. 使用仓库主要语言，中文仓库优先中文。只陈述快照中有证据的内容，避免堆砌空话。files 已按重要性排序，正文只附在最相关的文件上。truncated 为 true 时不要把样本说成完整清单。
8. 每页控制在 12KB 以内。返回首页和上一页的导航由宿主统一添加，无需自行生成。`
