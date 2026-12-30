package guiapp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

var (
	recentTaskForkMu   sync.Mutex
	remoteCodingTaskMu sync.Mutex
	// expertTaskMu makes the expert source tag an idempotency key even when two
	// launchers request the same expert at the same time.
	expertTaskMu       sync.Mutex
	assistantTabTaskMu sync.Mutex
	// taskAsyncFlushWG tracks fire-and-forget task flush goroutines so tests
	// can drain them before stopping the memory store and removing temporary
	// config directories (Windows TempDir cleanup fails on in-flight writes).
	taskAsyncFlushWG sync.WaitGroup
	// taskLifecycleLocks serializes task deletion against durable task-state
	// writers per normalized project path. A global directory lock would make
	// one task's binding I/O block every other task's directory operations.
	taskLifecycleLocks keyedMutexTable
)

const (
	taskManagementTag        = "task_management"
	taskUserCreatedTag       = "task_user_created"
	taskUserSavedTag         = "task_user_saved"
	taskForkedTag            = "forked_task"
	taskLegacyManualTag      = "manual_task"
	taskLegacyRecentTag      = "recent_task"
	taskSourceTagPrefix      = "source:"
	taskSavedConversationTag = "saved_conversation"
	// taskSourceExpertPrefix marks a durable task-management entry that opens a
	// named AI expert rather than a generic project conversation.
	taskSourceExpertPrefix = taskSourceTagPrefix + "expert:"
	// taskSourceAssistantTabPrefix marks a durable task-management entry created
	// for a secondary assistant tab (VE, group discussion, ACP, etc.). The
	// suffix is a stable hash of the tab identity, never user-provided text.
	taskSourceAssistantTabPrefix = taskSourceTagPrefix + "assistant_tab:"
	// assistantTabACPType is the tabType used for VS Code Mode B connections.
	assistantTabACPType = "acp"
	// assistantTabVEType is a digital-employee chat. It stays a VE tab and must
	// not become a local chat row in the task list.
	assistantTabVEType = "ve"
	// assistantTabACPIdentity is the stable ACP tab identity. Session ids change
	// on every VS Code reconnect; hashing those created a new vs-code-acp-*
	// sidebar row each time the GUI restarted.
	assistantTabACPIdentity = "acp"
	// assistantTabACPDismissSentinel is a durable ProjectIndex hidden pref. A
	// user who deleted the VS Code / ACP sidebar row must not see it come back
	// from EnsureAssistantTabTask or leftover-directory recovery.
	assistantTabACPDismissSentinel = "assistant-tab:acp"
	// taskCodingDevTag marks tasks created with the "programming / coding" option.
	// Used by the GUI to open the task in coding-agent mode.
	taskCodingDevTag = "coding_dev"
	// taskRemoteCodingDevTag marks pure remote (SSH) coding environments.
	taskRemoteCodingDevTag     = "remote_coding_dev"
	taskRemoteHostTagPrefix    = "remote_host:"
	taskRemoteUserTagPrefix    = "remote_user:"
	taskRemotePortTagPrefix    = "remote_port:"
	taskRemoteWorkDirTagPrefix = "remote_workdir:"
	// taskSourceCodingWorkflowTag marks remote/local tasks created from the multi-phase coding workflow form.
	taskSourceCodingWorkflowTag = taskSourceTagPrefix + "coding_workflow"
	// taskSourceRemoteOpsDiagnosisTag marks a task that was launched from the
	// incident-diagnosis entry point. Its first SSH turn is forced read-only.
	taskSourceRemoteOpsDiagnosisTag = taskSourceTagPrefix + "remote_ops_diagnosis"
)

// NormalizeCreateTaskMode maps free-form mode strings from the UI/API to a
// canonical create-task mode. Empty / unknown values mean ordinary chat task.
func NormalizeCreateTaskMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "coding_dev", "coding", "programming", "code":
		return taskCodingDevTag
	case "remote_coding_dev", "remote_coding", "remote_programming", "remote_code":
		return taskRemoteCodingDevTag
	default:
		return ""
	}
}

// normalizeCloudWorkspaceTaskMode is the identity mode stored on a cloud
// workspace task row. Cloud is a mutually exclusive environment: coding_dev
// and remote_coding_dev belong to local/SSH rows and must not share this
// identity, or the sidebar stacks 纯编程/远程编程 onto 云端工作区.
func normalizeCloudWorkspaceTaskMode(mode string) string {
	_ = mode
	return ""
}

func cloudWorkspaceIdentityDropPrefixes() []string {
	return []string{
		taskCodingDevTag,
		taskRemoteCodingDevTag,
		taskRemoteHostTagPrefix,
		taskRemoteUserTagPrefix,
		taskRemotePortTagPrefix,
		taskRemoteWorkDirTagPrefix,
	}
}

func isCloudWorkspaceIdentityOverlapTag(tag string) bool {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return false
	}
	if tag == taskCodingDevTag || tag == taskRemoteCodingDevTag {
		return true
	}
	return isRemoteCodingMetaTag(tag)
}

func cloudWorkspaceTagsHaveEnvironmentOverlap(tags []string) bool {
	for _, tag := range tags {
		if isCloudWorkspaceIdentityOverlapTag(tag) {
			return true
		}
	}
	return false
}

func scrubCloudWorkspaceIdentityTags(tags []string) []string {
	if len(tags) == 0 {
		return tags
	}
	out := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || isCloudWorkspaceIdentityOverlapTag(tag) {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	return out
}

// codingModeForProjectRecord is the durable workbench kind for a task row.
// A cloud workspace is its own environment: leftover coding/remote tags must
// not arm SSH or present as 纯编程 on that row.
func codingModeForProjectRecord(rec memory.ProjectRecord) string {
	if primaryCloudWorkspaceID(rec) != "" {
		return ""
	}
	if projectRecordHasTag(rec, taskRemoteCodingDevTag) {
		return taskRemoteCodingDevTag
	}
	if projectRecordHasTag(rec, taskCodingDevTag) {
		return taskCodingDevTag
	}
	return ""
}

func normalizeProjectSessionPath(projectPath string) string {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return ""
	}
	if strings.HasPrefix(projectPath, "/") {
		return path.Clean(projectPath)
	}
	cleaned := filepath.Clean(projectPath)
	if strings.HasSuffix(cleaned, string(filepath.Separator)+".") {
		cleaned = filepath.Clean(cleaned[:len(cleaned)-2])
	}
	if len(cleaned) >= 2 && cleaned[1] == ':' {
		cleaned = strings.ToUpper(cleaned[:1]) + cleaned[1:]
	}
	return cleaned
}

func projectSessionOwnerID(projectPath string) string {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return desktopUserID
	}
	return fmt.Sprintf("desktop-user:%s", projectPath)
}

func projectPathFromSessionOwnerID(ownerID string) string {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" || ownerID == desktopUserID || !strings.HasPrefix(ownerID, desktopUserID+":") {
		return ""
	}
	rest := strings.TrimPrefix(ownerID, desktopUserID+":")
	// An expert id is not a directory. A task of that expert appends
	// ":task:<path>", and that path is the directory the live row belongs to.
	// Dropping it makes every running book invisible to the task list, so the
	// list keeps whatever snapshot the previous book left behind.
	if strings.HasPrefix(rest, "expert:") {
		return projectPathFromExpertTaskUserID(ownerID)
	}
	if strings.HasPrefix(rest, "acp:") || strings.HasPrefix(rest, "task:") {
		return ""
	}
	// A background chat task runs as desktop-user:<project>:task:<id>. The
	// worker must stay in that project. Windows paths use a colon only for the
	// drive letter, so ":task:" is the delimiter.
	if cut := strings.LastIndex(rest, ":task:"); cut >= 0 {
		rest = rest[:cut]
	}
	return normalizeProjectSessionPath(rest)
}

// ProjectSearchResult is the frontend-facing search result type.
// Exported as a Wails binding return type.
type ProjectSearchResult struct {
	ID          string `json:"id"`           // ProjectPath as stable ID
	Name        string `json:"name"`         // Human-readable project name
	ProjectPath string `json:"project_path"` // Canonical absolute path
	WorkingDir  string `json:"working_dir,omitempty"`
	// ExecutionDir is the directory tools actually run in for a managed task
	// (the working_dir tag, else the workspace/ sandbox). Empty when execution
	// happens in the project path itself, and for cloud workspace rows.
	ExecutionDir    string                  `json:"execution_dir,omitempty"`
	WorkflowType    string                  `json:"workflow_type"` // e.g. "coding", "product_design"
	ActiveWorkflow  *ProjectWorkflowState   `json:"active_workflow,omitempty"`
	Preview         string                  `json:"preview"`       // Short content preview (~150 chars)
	Tags            []string                `json:"tags"`          // Union of all entry tags
	CreatedAt       string                  `json:"created_at"`    // RFC3339 task creation timestamp
	LastActivity    string                  `json:"last_activity"` // RFC3339 formatted timestamp
	EntryCount      int                     `json:"entry_count"`   // Number of memory entries
	HasOutput       bool                    `json:"has_output"`    // Whether the task has tangible output
	Pinned          bool                    `json:"pinned"`        // Whether the task is pinned to top
	Archived        bool                    `json:"archived"`      // Whether the task is archived
	SourceURLs      []string                `json:"source_urls,omitempty"`
	RecentArtifacts []ProjectSearchArtifact `json:"recent_artifacts,omitempty"`
	Git             *CloudGitPublic         `json:"git,omitempty"`
	// CopyNotice is set when a copy succeeded but part of it did not. Empty
	// on every other task result. "files_unavailable" means a read-only share
	// became a local task and the conversation was copied, but the files were not.
	CopyNotice string `json:"copy_notice,omitempty"`
}

type ProjectConversationHistoryItem struct {
	Role             string `json:"role"`
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content,omitempty"`
	// TerminalClass is the loop stop code, such as no_progress. It is not the sentence.
	TerminalClass string `json:"terminal_class,omitempty"`
	// CancelSource is the loop cancellation origin for an abandoned turn.
	CancelSource string `json:"cancel_source,omitempty"`
	// ResultStatus is the display outcome of that turn: incomplete or completed.
	ResultStatus string `json:"result_status,omitempty"`
	// LocalFilePaths are files this turn delivered on this machine, such as a
	// generated document. A remote controller uses them as fetch_file handles;
	// they are not readable paths on any other machine.
	LocalFilePaths []string `json:"local_file_paths,omitempty"`
	// planningEcho is a tool turn whose content only repeats reasoning.
	// Visible history can omit it. The desktop payload does not include it.
	planningEcho bool `json:"-"`
	// hostContinuation is a loop hint stored as a user row. It stays inside
	// the person turn and is not shown as something the person typed.
	hostContinuation bool `json:"-"`
	// ToolCalls are the calls an assistant row issued, as stored. Remote
	// control sends them so the controller can list one row per call; chat
	// surfaces leave them out.
	ToolCalls interface{} `json:"tool_calls,omitempty"`
	// ToolName / ToolOutcome / FailureKind label one `tool` row so the
	// controller can show which call finished and whether it failed.
	ToolName    string `json:"tool_name,omitempty"`
	ToolOutcome string `json:"tool_outcome,omitempty"`
	FailureKind string `json:"failure_kind,omitempty"`
	// HostTask marks a user row the host opened as a task of its own (a
	// deploy, an ops run). The controlling desktop reads it to end the
	// request in progress instead of presenting the row as a request.
	HostTask bool `json:"host_task,omitempty"`
	// HostInitiated marks a row the reader did not type in this composer:
	// a remote round, a mirror round (MCP, ACP), a host continuation. It
	// says who did NOT type it, not whose words these are.
	HostInitiated bool `json:"host_initiated,omitempty"`
	// HostAuthored marks a row whose words are the host's (a card action
	// label, a machine payload). It is never the goal of a round.
	HostAuthored bool `json:"host_authored,omitempty"`
	// HostOpensOwnTask marks a row that opens a task of its own, so the
	// request in progress ends there.
	HostOpensOwnTask bool `json:"host_opens_own_task,omitempty"`
	// Kind is the panel's own row kind: a guide injection, a goal checklist,
	// a /btw side query, a task card. The words in those rows are the
	// host's, so they are never the goal of the round they land in. The
	// panel keeps a few of them when it persists its transcript, so a
	// mirrored transcript has to carry the kind with the row.
	Kind string `json:"kind,omitempty"`
}

// ProjectWorkflowState is a compact workflow snapshot attached to a
// task-management artifact. Active snapshots can be continued with ProjectPath;
// terminal snapshots preserve the outcome of recent work.
type ProjectWorkflowState struct {
	ID            string `json:"id,omitempty"`
	Type          string `json:"type,omitempty"`
	Phase         string `json:"phase,omitempty"`
	Status        string `json:"status,omitempty"`
	ProjectPath   string `json:"project_path,omitempty"`
	PendingReview bool   `json:"pending_review,omitempty"`
	// UpdatedAt is the time this outcome was recorded. The task list uses it
	// to keep the newer of a ledger row and an unfinished slot. It is not a
	// client field.
	UpdatedAt time.Time `json:"-"`
	// RuntimeLive is set on a ledger row the user can still see moving or
	// still has to approve. A queued row is shown as running and is not live.
	// It is not a client field.
	RuntimeLive bool `json:"-"`
}

// ProjectSearchArtifact is the small source-backed artifact summary attached
// to task search results. Full content stays in SourceURL-backed refs.
// Downloadable is true only for an absolute regular file the phone can fetch.
type ProjectSearchArtifact struct {
	Title        string `json:"title,omitempty"`
	SourceType   string `json:"source_type,omitempty"`
	SourceURL    string `json:"source_url,omitempty"`
	SourceHint   string `json:"source_hint,omitempty"`
	Preview      string `json:"preview,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	Downloadable bool   `json:"downloadable"`
}

// ProjectSceneDetail exposes the scene/task navigation data for one project.
// It is intentionally compact: sources are pointers for drill-down, not bodies.
type ProjectSceneDetail struct {
	ProjectPath     string                  `json:"project_path"`
	Name            string                  `json:"name,omitempty"`
	ActiveWorkflow  *ProjectWorkflowState   `json:"active_workflow,omitempty"`
	WorkflowTypes   []string                `json:"workflow_types,omitempty"`
	Tags            []string                `json:"tags,omitempty"`
	SourceURLs      []string                `json:"source_urls,omitempty"`
	RecentArtifacts []ProjectSearchArtifact `json:"recent_artifacts,omitempty"`
	EntryCount      int                     `json:"entry_count"`
	LastActivity    string                  `json:"last_activity,omitempty"`
	Preview         string                  `json:"preview,omitempty"`
}

// GetProjectScene returns source-backed navigation details for one project.
// This is a Wails binding for task detail and evidence drill-down UIs.
func (a *App) GetProjectScene(projectPath string) (*ProjectSceneDetail, error) {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return nil, fmt.Errorf("projectPath is required")
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return nil, fmt.Errorf("memory store not initialized")
	}

	scene, ok := a.sceneRecordForProjectPath(projectPath, projectSceneMap(a.sceneIndexForTaskList(100)))
	liveOwners := taskListLiveOwners()
	if !ok {
		return &ProjectSceneDetail{ProjectPath: projectPath, Name: stripTaskDirTimestampSuffix(lastPathComponent(projectPath)), ActiveWorkflow: liveRunningTaskWorkflow(projectPath, a.activeWorkflowForRecentTaskPath(projectPath), liveOwners)}, nil
	}
	detail := projectSceneDetailFromRecord(scene)
	detail.ActiveWorkflow = liveRunningTaskWorkflow(projectPath, a.activeWorkflowForRecentTaskPath(projectPath), liveOwners)
	return detail, nil
}

// SearchProjects searches the project index for projects matching the query.
// Returns up to `limit` results sorted by relevance (or recency if query is empty).
// This is a Wails binding method called from the frontend search box.
func (a *App) SearchProjects(query string, limit int) []ProjectSearchResult {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return nil
	}

	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return nil
	}

	if limit <= 0 {
		limit = 10
	}
	// Digital-employee chats and ACP mirrors are dropped below. Read past the
	// caller's limit first so those rows cannot push a real project out of the
	// window.
	fetchLimit := limit
	if limit <= maxTaskSearchLimit/2 {
		fetchLimit = limit * 2
	}

	var records []memory.ProjectRecord
	if query == "" {
		records = pi.ListRecent(fetchLimit)
	} else {
		records = pi.Search(query, fetchLimit)
	}
	records = collapseRecentTaskForkRecords(records)

	// Reuse the DirtyGen+TTL cached scene index; SearchProjects runs on every
	// search-box keystroke and SceneIndex otherwise copies and sorts all memory
	// entries per call.
	scenesByPath := projectSceneMap(a.sceneIndexForTaskList(fetchLimit))
	// Same status pass as SearchTasks / list_tasks. One workflow load for the
	// widened window: a per-row store read would run twice as often now that
	// omitted digital-employee rows are read past.
	statusSource := a.collectTaskListStatusSource(records, func(rec memory.ProjectRecord) bool {
		return !omittedFromTaskSidebar(rec)
	})

	results := make([]ProjectSearchResult, 0, len(records))
	for _, rec := range records {
		if omittedFromTaskSidebar(rec) {
			continue
		}
		result := a.projectRecordToSearchResult(pi, rec)
		if scene, ok := a.sceneRecordForProjectPath(rec.ProjectPath, scenesByPath); ok {
			enrichProjectSearchResultWithScene(&result, scene)
		}
		a.applyTaskListStatusSource(&result, projectWorkflowProjectPathForRecord(rec), statusSource)
		results = append(results, result)
		if len(results) == limit {
			break
		}
	}

	return results
}

// sceneIndexForTaskList returns the memory scene index, cached by the store's
// dirty generation. SearchTasks runs on every sidebar refresh (and refresh
// bursts are common during cloud restore), while BuildSceneIndex iterates
// every memory entry — caching turns repeat refreshes into a map lookup.
func (a *App) sceneIndexForTaskList(limit int) []memory.SceneRecord {
	ms := a.memoryStore
	if ms == nil {
		return nil
	}
	genBefore := ms.DirtyGen()
	a.sceneIndexCacheMu.Lock()
	defer a.sceneIndexCacheMu.Unlock()
	// TTL backstop: DirtyGen covers the known mutation paths, but a bounded
	// cache age guarantees any missed mutation path self-heals.
	if a.sceneIndexCacheGen == genBefore && a.sceneIndexCacheLimit >= limit && a.sceneIndexCache != nil && time.Since(a.sceneIndexCacheAt) < sceneIndexCacheTTL {
		out := a.sceneIndexCache
		if len(out) > limit {
			out = out[:limit]
		}
		return out
	}
	scenes := ms.SceneIndex(limit)
	if scenes == nil {
		// Normalize so a fresh install (zero project scenes) caches too —
		// otherwise the nil-cache guard rebuilds on every sidebar refresh.
		scenes = []memory.SceneRecord{}
	}
	// A save racing the rebuild leaves the snapshot older than the generation
	// it would be cached under; skip caching in that case so the next call
	// rebuilds instead of serving a stale index indefinitely.
	if ms.DirtyGen() == genBefore {
		a.sceneIndexCacheGen = genBefore
		a.sceneIndexCacheLimit = limit
		a.sceneIndexCache = scenes
		a.sceneIndexCacheAt = time.Now()
	}
	return scenes
}

// v2WorkflowStatesByOwner preloads every persisted V2 workflow state keyed by
// owner ID. SearchTasks otherwise pays one SQLite round-trip per listed task
// in activeWorkflowForProject; workflow rows are few, so one batch is cheaper.
func (a *App) v2WorkflowStatesByOwner() map[string]*v2.WorkflowState {
	if a.workflowV2 == nil || a.workflowV2.store == nil {
		return nil
	}
	if batchStore, ok := a.workflowV2.store.(interface {
		LoadAll() (map[string]*v2.WorkflowState, error)
	}); ok {
		states, err := batchStore.LoadAll()
		if err != nil {
			return nil
		}
		return states
	}
	ids, err := a.workflowV2.store.ListAllUserIDs()
	if err != nil {
		return nil
	}
	states := make(map[string]*v2.WorkflowState, len(ids))
	for _, id := range ids {
		if state, err := a.workflowV2.store.Load(id); err == nil && state != nil {
			states[id] = state
		}
	}
	return states
}

// sceneIndexCacheTTL bounds how long a generation-keyed scene index may be
// served before it is rebuilt even without an observed mutation.
const sceneIndexCacheTTL = 60 * time.Second

// ListTasks returns the user-visible task management list. Unlike SearchProjects,
// this intentionally excludes automatic project/memory sediment and fork rows.
// Remote list_tasks calls this, so the phone list and the sidebar share
// collectTaskListStatusSource instead of attaching status a second time.
func (a *App) ListTasks(limit int) []ProjectSearchResult {
	return a.SearchTasks("", limit)
}

// SearchTasks searches only explicit task-management records.
func (a *App) SearchTasks(query string, limit int) []ProjectSearchResult {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return nil
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return nil
	}
	if limit <= 0 {
		limit = 50
	}
	searchLimit := taskSearchLimit(limit)
	var records []memory.ProjectRecord
	var shareRecords []memory.ProjectRecord
	if strings.TrimSpace(query) == "" {
		// Filter before limiting so recent automatic memory entries cannot crowd
		// explicit tasks out of the sidebar while keeping the list work bounded.
		records = pi.ListRecentMatching(searchLimit, isTaskManagementRecord)
		// Hub cloud workspaces are 1:1 durable task identities. Recency windows
		// must not hide an older workspace just because newer local chats filled
		// the sidebar quota. Search queries stay filtered: do not inject every
		// cloud row into an unrelated lookup.
		//
		// ListAllMatching includes hidden/archived rows (restore identity).
		// Merging those into the sidebar lets collapse pick a hidden leftover
		// over the visible row, then the hidden filter drops the winner.
		// When the recency window was not full, every visible task-management
		// row is already present; skip the extra index scan. When it is full,
		// the same scan also sees an older sibling that shares a working
		// directory with a row still inside the window.
		if len(records) >= searchLimit {
			shareRecords = pi.ListAllMatching(isTaskManagementRecord)
			cloud := make([]memory.ProjectRecord, 0)
			for _, rec := range shareRecords {
				if localCloudWorkspaceID(rec) != "" {
					cloud = append(cloud, rec)
				}
			}
			records = mergeProjectRecordsByPath(records, visibleProjectRecords(pi, cloud))
		}
	} else {
		records = pi.SearchMatching(query, searchLimit, isTaskManagementRecord)
		// Hits are a subset. A sibling that does not match the query still
		// shares the directory, so a coding hit has to be counted against
		// every task, not just this page. Non-coding searches skip the scan.
		if len(records) >= searchLimit || recordsContainCodingRuntimeRef(records) {
			shareRecords = pi.ListAllMatching(isTaskManagementRecord)
		}
	}
	if shareRecords == nil {
		shareRecords = records
	}
	// ProjectIndex stores user renames separately from the extracted record
	// name. Copy that display name into the temporary records before cloud
	// deduplication; otherwise a renamed workspace task still looks like the
	// generic placeholder and may lose to the legacy row.
	for i := range records {
		if custom := strings.TrimSpace(pi.CustomName(records[i].ProjectPath)); custom != "" {
			records[i].Name = custom
		}
	}
	// A cloud workspace is a 1:1 durable task identity. Older versions could
	// leave a generic "新建云端工作区任务" row alongside the later renamed row
	// for the same workspace. Collapse those rows before applying the visible
	// limit so the sidebar never shows the same cloud task twice.
	records = collapseDuplicateCloudWorkspaceRecords(records)
	scenesByPath := projectSceneMap(a.sceneIndexForTaskList(searchLimit * 2))
	// Phone list_tasks is ListTasks, which is this pass. Collect the status
	// inputs once so both surfaces apply the same V2, ledger, workbench,
	// slot, and live-owner facts.
	statusSource := a.collectTaskListStatusSource(shareRecords, func(rec memory.ProjectRecord) bool {
		return taskListShareInclude(pi, rec)
	})
	results := make([]ProjectSearchResult, 0, len(records))
	for _, rec := range records {
		if !isTaskManagementRecord(rec) {
			continue
		}
		if pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) {
			continue
		}
		if omittedFromTaskSidebar(rec) {
			continue
		}
		result := a.projectRecordToSearchResult(pi, rec)
		if localCloudWorkspaceID(rec) != "" || cloudWorkspaceIDFromPathString(result.WorkingDir) != "" {
			result.Tags = scrubCloudWorkspaceIdentityTags(result.Tags)
		}
		if scene, ok := a.sceneRecordForProjectPath(rec.ProjectPath, scenesByPath); ok {
			enrichProjectSearchResultWithScene(&result, scene)
		}
		a.applyTaskListStatusSource(&result, projectWorkflowProjectPathForRecord(rec), statusSource)
		results = append(results, result)
	}
	if strings.TrimSpace(query) == "" {
		return capTaskSearchResultsKeepingCloudWorkspaces(sortTaskSearchResultsByRunRecency(results), limit)
	}
	if len(results) > limit {
		return results[:limit]
	}
	return results
}

func visibleProjectRecords(pi *memory.ProjectIndex, records []memory.ProjectRecord) []memory.ProjectRecord {
	if pi == nil || len(records) == 0 {
		return records
	}
	out := make([]memory.ProjectRecord, 0, len(records))
	for _, rec := range records {
		if pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) {
			continue
		}
		if omittedFromTaskSidebar(rec) {
			continue
		}
		out = append(out, rec)
	}
	return out
}

const maxTaskSearchLimit = 2000

// taskSearchLimit broadens the index query enough to survive filtering and
// cloud-workspace deduplication without allowing a caller-controlled integer
// overflow (the result is also used for the scene-index lookup below).
func taskSearchLimit(limit int) int {
	if limit <= 0 {
		limit = 50
	}
	if limit < 13 { // preserve the historical minimum of 50 after multiplying
		return 50
	}
	if limit > maxTaskSearchLimit/4 {
		return maxTaskSearchLimit
	}
	return limit * 4
}

// collapseDuplicateCloudWorkspaceRecords keeps at most one task record for
// each cloud workspace ID. Prefer a meaningful user-facing name over the
// generic creator title; otherwise keep the most recently active record.
// Non-cloud task records are left untouched.
func collapseDuplicateCloudWorkspaceRecords(records []memory.ProjectRecord) []memory.ProjectRecord {
	if len(records) <= 1 {
		return records
	}
	byWorkspace := make(map[string]int)
	meaningfulWorkspace := make(map[string]bool)
	for _, rec := range records {
		if cloudWorkspaceTaskNameScore(rec.Name) == 0 {
			continue
		}
		if id := primaryCloudWorkspaceID(rec); id != "" {
			meaningfulWorkspace[id] = true
		}
	}
	out := make([]memory.ProjectRecord, 0, len(records))
	for _, rec := range records {
		workspaceID := primaryCloudWorkspaceID(rec)
		if workspaceID == "" {
			out = append(out, rec)
			continue
		}
		// An explicit copy is a second chat on the same workspace, not a
		// leftover duplicate of the canonical row.
		if projectRecordHasTag(rec, taskCopyTag) {
			out = append(out, rec)
			continue
		}
		if cloudWorkspaceTaskNameScore(rec.Name) == 0 {
			// A legacy row can contain tags from several workspaces. Its
			// working_dir (and therefore primary ID) identifies the row it
			// actually represents; a named row for an unrelated accumulated tag
			// must not make this fallback disappear.
			if meaningfulWorkspace[workspaceID] {
				continue
			}
		}
		if idx, ok := byWorkspace[workspaceID]; ok {
			if preferCloudWorkspaceTaskRecord(rec, out[idx]) {
				out[idx] = rec
			}
			continue
		}
		byWorkspace[workspaceID] = len(out)
		out = append(out, rec)
	}
	return out
}

func mergeProjectRecordsByPath(base, extra []memory.ProjectRecord) []memory.ProjectRecord {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base)+len(extra))
	out := make([]memory.ProjectRecord, 0, len(base)+len(extra))
	for _, rec := range base {
		path := normalizeProjectSessionPath(rec.ProjectPath)
		if path == "" {
			out = append(out, rec)
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, rec)
	}
	for _, rec := range extra {
		path := normalizeProjectSessionPath(rec.ProjectPath)
		if path == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, rec)
	}
	return out
}

func taskSearchResultIsCloudWorkspace(result ProjectSearchResult) bool {
	return localCloudWorkspaceID(memory.ProjectRecord{
		ProjectPath: result.ProjectPath,
		Tags:        result.Tags,
	}) != "" || cloudWorkspaceIDFromPathString(result.WorkingDir) != ""
}

// capTaskSearchResultsKeepingCloudWorkspaces keeps Hub workspace rows visible
// when the recency window is full of newer local tasks. Cloud rows still share
// the caller's limit; extras drop local chats first.
func capTaskSearchResultsKeepingCloudWorkspaces(results []ProjectSearchResult, limit int) []ProjectSearchResult {
	if limit <= 0 || len(results) <= limit {
		return results
	}
	cloudIdx := make([]int, 0, len(results))
	otherIdx := make([]int, 0, len(results))
	for i, result := range results {
		if taskSearchResultIsCloudWorkspace(result) {
			cloudIdx = append(cloudIdx, i)
		} else {
			otherIdx = append(otherIdx, i)
		}
	}
	if len(cloudIdx) >= limit {
		cloudIdx = cloudIdx[:limit]
		otherIdx = otherIdx[:0]
	} else if remain := limit - len(cloudIdx); remain < len(otherIdx) {
		otherIdx = otherIdx[:remain]
	}
	keep := make([]bool, len(results))
	for _, i := range cloudIdx {
		keep[i] = true
	}
	for _, i := range otherIdx {
		keep[i] = true
	}
	out := make([]ProjectSearchResult, 0, limit)
	for i, result := range results {
		if keep[i] {
			out = append(out, result)
		}
	}
	return out
}

func cloudWorkspaceIDsFromTags(tags []string) []string {
	seen := map[string]bool{}
	ids := make([]string, 0, 1)
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if !strings.HasPrefix(tag, cloudWorkspaceTagPrefix) {
			continue
		}
		id := strings.TrimSpace(strings.TrimPrefix(tag, cloudWorkspaceTagPrefix))
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

func cloudWorkspaceTaskNameScore(name string) int {
	name = strings.TrimSpace(strings.ToLower(name))
	if name == "" || name == "新建云端工作区任务" || name == "新建雲端工作區任務" || name == "new cloud workspace task" {
		return 0
	}
	return 1
}

// primaryCloudWorkspaceID handles legacy rows whose tag union accidentally
// accumulated several workspace IDs. The working_dir tag is authoritative for
// that row; project path is next. A remote SSH coding task without a cloud
// cache path must not inherit a stray cloud_workspace: tag, or collapse would
// hide the real Hub workspace behind that SSH row.
func primaryCloudWorkspaceID(rec memory.ProjectRecord) string {
	workingDir := recentTaskWorkingDirFromTags(rec.Tags)
	if id := cloudWorkspaceIDFromPathString(workingDir); id != "" {
		return id
	}
	if id := cloudWorkspaceIDFromPathString(rec.ProjectPath); id != "" {
		return id
	}
	if projectRecordHasTag(rec, taskRemoteCodingDevTag) {
		return ""
	}
	return cloudWorkspaceIDFromTags(rec.Tags)
}

func cloudWorkspacePathParts(pathValue string) (prefix, tenant, id string, ok bool) {
	normalized := strings.ReplaceAll(strings.TrimSpace(pathValue), "\\", "/")
	marker := "/cloud-workspaces/"
	idx := strings.Index(strings.ToLower(normalized), marker)
	if idx < 0 {
		return "", "", "", false
	}
	parts := strings.Split(strings.Trim(normalized[idx+len(marker):], "/"), "/")
	if len(parts) < 2 {
		return "", "", "", false
	}
	tenant, id = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if tenant == "" || id == "" {
		return "", "", "", false
	}
	return normalized[:idx+len(marker)], tenant, id, true
}

func cloudWorkspaceIDFromPathString(pathValue string) string {
	_, _, id, ok := cloudWorkspacePathParts(pathValue)
	if !ok {
		return ""
	}
	return id
}

func cloudWorkspaceReadOnlyCacheParts(pathValue string) (prefix string, parts []string, ok bool) {
	normalized := strings.ReplaceAll(strings.TrimSpace(pathValue), "\\", "/")
	marker := "/cloud-workspaces-readonly/"
	idx := strings.Index(strings.ToLower(normalized), marker)
	if idx < 0 {
		return "", nil, false
	}
	rest := strings.Trim(normalized[idx+len(marker):], "/")
	if rest == "" {
		return "", nil, false
	}
	return normalized[:idx+len(marker)], strings.Split(rest, "/"), true
}

func cloudWorkspaceIDFromReadOnlyCachePath(pathValue string) string {
	_, parts, ok := cloudWorkspaceReadOnlyCacheParts(pathValue)
	if !ok || len(parts) < 2 || !validCloudWorkspaceCacheID(parts[1]) {
		return ""
	}
	return parts[1]
}

// cloudWorkspaceReadOnlyInstanceDir is the hydrated read-only cache root:
// .../cloud-workspaces-readonly/{tenant}/{workspace}/{instance}.
func cloudWorkspaceReadOnlyInstanceDir(pathValue string) string {
	prefix, parts, ok := cloudWorkspaceReadOnlyCacheParts(pathValue)
	if !ok || len(parts) < 3 {
		return ""
	}
	if !validCloudWorkspaceCacheID(parts[0]) || !validCloudWorkspaceCacheID(parts[1]) || !validCloudWorkspaceCacheID(parts[2]) {
		return ""
	}
	return normalizeProjectSessionPath(filepath.FromSlash(prefix + parts[0] + "/" + parts[1] + "/" + parts[2]))
}

// explicitCloudWorkspaceListingDir is set when the caller already named a cloud
// cache root. Nested folders and task project paths stay on the canonical
// writer resolution so a task browser does not shrink to one subdirectory.
func explicitCloudWorkspaceListingDir(pathValue string) (string, bool) {
	pathValue = normalizeProjectSessionPath(pathValue)
	if pathValue == "" {
		return "", false
	}
	if root := cloudWorkspaceCacheRootFromPath(pathValue); root != "" && root == pathValue {
		return pathValue, true
	}
	if root := cloudWorkspaceReadOnlyInstanceDir(pathValue); root != "" && root == pathValue {
		return pathValue, true
	}
	return "", false
}

func cloudWorkspaceCacheRootFromPath(pathValue string) string {
	prefix, tenant, id, ok := cloudWorkspacePathParts(pathValue)
	if !ok {
		return ""
	}
	return normalizeProjectSessionPath(filepath.FromSlash(prefix + tenant + "/" + id))
}

func preferCloudWorkspaceTaskRecord(candidate, current memory.ProjectRecord) bool {
	if candidateScore, currentScore := cloudWorkspaceTaskNameScore(candidate.Name), cloudWorkspaceTaskNameScore(current.Name); candidateScore != currentScore {
		return candidateScore > currentScore
	}
	return candidate.LastActivity.After(current.LastActivity)
}

func collapseRecentTaskForkRecords(records []memory.ProjectRecord) []memory.ProjectRecord {
	if len(records) <= 1 {
		return records
	}
	bySource := make(map[string]memory.ProjectRecord, len(records))
	order := make([]string, 0, len(records))
	for _, rec := range records {
		key := recentTaskLineageKey(rec)
		if key == "" {
			key = normalizeRecentTaskPathKey(rec.ProjectPath)
		}
		if key == "" {
			key = rec.ProjectPath
		}
		current, exists := bySource[key]
		if !exists {
			bySource[key] = rec
			order = append(order, key)
			continue
		}
		if preferRecentTaskRecord(rec, current) {
			bySource[key] = rec
		}
	}
	out := make([]memory.ProjectRecord, 0, len(order))
	for _, key := range order {
		out = append(out, bySource[key])
	}
	return out
}

func recentTaskLineageKey(rec memory.ProjectRecord) string {
	if !projectRecordHasTag(rec, taskForkedTag) {
		return normalizeRecentTaskPathKey(rec.ProjectPath)
	}
	for _, tag := range rec.Tags {
		if strings.HasPrefix(tag, taskSourceTagPrefix) {
			return normalizeRecentTaskPathKey(strings.TrimPrefix(tag, taskSourceTagPrefix))
		}
	}
	return normalizeRecentTaskPathKey(rec.ProjectPath)
}

func preferRecentTaskRecord(candidate, current memory.ProjectRecord) bool {
	candidateFork := projectRecordHasTag(candidate, taskForkedTag)
	currentFork := projectRecordHasTag(current, taskForkedTag)
	if candidateFork != currentFork {
		return candidateFork
	}
	return candidate.LastActivity.After(current.LastActivity)
}

func (a *App) projectRecordToSearchResult(pi *memory.ProjectIndex, rec memory.ProjectRecord) ProjectSearchResult {
	r := ProjectSearchResult{
		ID:           rec.ProjectPath,
		Name:         rec.Name,
		ProjectPath:  rec.ProjectPath,
		WorkingDir:   recentTaskWorkingDirFromTags(rec.Tags),
		WorkflowType: rec.WorkflowType,
		Preview:      rec.Preview,
		Tags:         rec.Tags,
		CreatedAt:    rec.CreatedAt.Format(time.RFC3339),
		LastActivity: rec.LastActivity.Format(time.RFC3339),
		EntryCount:   rec.EntryCount,
		HasOutput:    rec.HasOutput,
		Pinned:       pi.IsPinned(rec.ProjectPath),
		Archived:     pi.IsArchived(rec.ProjectPath),
	}

	// Generate a human-readable name when the index couldn't extract one.
	// Priority: user custom name > extracted name > preview-based summary > directory name.
	if custom := pi.CustomName(rec.ProjectPath); custom != "" {
		r.Name = custom
	} else if r.Name == "" {
		r.Name = deriveTaskName(rec)
	}
	r.ExecutionDir = a.managedTaskExecutionDirForDisplay(rec.ProjectPath)
	if codingModeForProjectRecord(rec) != "" {
		if git := taskGitViewFromTags(rec.Tags); git.Connected {
			r.Git = &git
		}
	}
	return r
}

func projectSceneMap(scenes []memory.SceneRecord) map[string]memory.SceneRecord {
	if len(scenes) == 0 {
		return nil
	}
	byPath := make(map[string]memory.SceneRecord, len(scenes))
	for _, scene := range scenes {
		if scene.ProjectPath == "" {
			continue
		}
		byPath[scene.ProjectPath] = scene
	}
	return byPath
}

func mergeProjectSceneRecords(targetPath string, primary, secondary memory.SceneRecord) memory.SceneRecord {
	merged := primary
	merged.ProjectPath = targetPath
	if strings.TrimSpace(merged.Name) == "" {
		merged.Name = secondary.Name
	}
	if merged.EntryCount < secondary.EntryCount {
		merged.EntryCount = secondary.EntryCount
	}
	if merged.LastActivity.Before(secondary.LastActivity) {
		merged.LastActivity = secondary.LastActivity
	}
	if strings.TrimSpace(merged.Preview) == "" {
		merged.Preview = secondary.Preview
	}

	appendUniqueStrings := func(dst []string, src []string) []string {
		seen := make(map[string]struct{}, len(dst))
		for _, item := range dst {
			seen[item] = struct{}{}
		}
		for _, item := range src {
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			dst = append(dst, item)
		}
		return dst
	}
	merged.WorkflowTypes = appendUniqueStrings(append([]string(nil), merged.WorkflowTypes...), secondary.WorkflowTypes)
	merged.Tags = appendUniqueStrings(append([]string(nil), merged.Tags...), secondary.Tags)
	merged.SourceURLs = appendUniqueStrings(append([]string(nil), merged.SourceURLs...), secondary.SourceURLs)

	seenArtifacts := make(map[string]struct{}, len(merged.RecentArtifacts))
	artifactKey := func(artifact memory.SceneArtifact) string {
		return strings.TrimSpace(artifact.SourceURL) + "\x00" + strings.TrimSpace(artifact.Title)
	}
	artifacts := append([]memory.SceneArtifact(nil), merged.RecentArtifacts...)
	for _, artifact := range artifacts {
		seenArtifacts[artifactKey(artifact)] = struct{}{}
	}
	for _, artifact := range secondary.RecentArtifacts {
		key := artifactKey(artifact)
		if _, ok := seenArtifacts[key]; ok {
			continue
		}
		seenArtifacts[key] = struct{}{}
		artifacts = append(artifacts, artifact)
	}
	sort.SliceStable(artifacts, func(i, j int) bool {
		return artifacts[i].UpdatedAt.After(artifacts[j].UpdatedAt)
	})
	if len(artifacts) > 5 {
		artifacts = artifacts[:5]
	}
	merged.RecentArtifacts = artifacts
	return merged
}

func (a *App) sceneRecordForProjectPath(projectPath string, scenesByPath map[string]memory.SceneRecord) (memory.SceneRecord, bool) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" || len(scenesByPath) == 0 {
		return memory.SceneRecord{}, false
	}
	taskScene, hasTaskScene := scenesByPath[projectPath]
	executionProjectPath := a.recentTaskExecutionProjectPath(projectPath)
	if executionProjectPath == "" || executionProjectPath == projectPath {
		if hasTaskScene {
			return taskScene, true
		}
		return memory.SceneRecord{}, false
	}
	executionScene, hasExecutionScene := scenesByPath[executionProjectPath]
	switch {
	case hasExecutionScene && hasTaskScene:
		return mergeProjectSceneRecords(projectPath, executionScene, taskScene), true
	case hasExecutionScene:
		executionScene.ProjectPath = projectPath
		return executionScene, true
	case hasTaskScene:
		taskScene.ProjectPath = projectPath
		return taskScene, true
	default:
		return memory.SceneRecord{}, false
	}
}

func projectSceneDetailFromRecord(scene memory.SceneRecord) *ProjectSceneDetail {
	detail := &ProjectSceneDetail{
		ProjectPath:   scene.ProjectPath,
		Name:          scene.Name,
		WorkflowTypes: append([]string(nil), scene.WorkflowTypes...),
		Tags:          append([]string(nil), scene.Tags...),
		SourceURLs:    append([]string(nil), scene.SourceURLs...),
		EntryCount:    scene.EntryCount,
		Preview:       scene.Preview,
	}
	if !scene.LastActivity.IsZero() {
		detail.LastActivity = scene.LastActivity.Format(time.RFC3339)
	}
	for _, artifact := range scene.RecentArtifacts {
		item := projectSearchArtifactFromScene(artifact)
		detail.RecentArtifacts = append(detail.RecentArtifacts, item)
	}
	return detail
}

func enrichProjectSearchResultWithScene(result *ProjectSearchResult, scene memory.SceneRecord) {
	if result == nil || scene.ProjectPath == "" {
		return
	}
	result.SourceURLs = append([]string(nil), scene.SourceURLs...)
	for _, artifact := range scene.RecentArtifacts {
		item := projectSearchArtifactFromScene(artifact)
		result.RecentArtifacts = append(result.RecentArtifacts, item)
	}
}

// CreateRecentTask creates a lightweight standalone task record so it appears
// in task management immediately and after restart.
func (a *App) CreateRecentTask(name string) ProjectSearchResult {
	return a.CreateRecentTaskWithWorkingDir(name, "")
}

// CreateTask creates a user-visible task-management record.
func (a *App) CreateTask(name, workingDir string) ProjectSearchResult {
	return a.CreateTaskWithMode(name, workingDir, "")
}

// CreateTaskWithMode creates a user-visible task-management record with an
// optional execution mode. mode="coding_dev" / "remote_coding_dev" (or aliases)
// tags the task for coding-agent routing when the GUI reopens it.
func (a *App) CreateTaskWithMode(name, workingDir, mode string) ProjectSearchResult {
	return a.createTaskWithModeWithTags(name, workingDir, mode)
}

func (a *App) createTaskWithModeWithTags(name, workingDir, mode string, extraTags ...string) ProjectSearchResult {
	result := a.createTaskWithMode(name, workingDir, mode, false, extraTags...)
	if result.ProjectPath != "" {
		a.scheduleTaskTitleSummarization(result.ProjectPath, taskNameForCreate(name, false))
	}
	return result
}

// createTaskWithMode keeps a non-empty explicit title when keepExplicit is set.
// Automatic callers still drop generic phrases such as "继续" or "ok".
func (a *App) createTaskWithMode(name, workingDir, mode string, keepExplicit bool, extraTags ...string) ProjectSearchResult {
	taskName := taskNameForCreate(name, keepExplicit)
	if taskName == "" {
		return ProjectSearchResult{}
	}
	tags := []string{taskManagementTag, taskUserCreatedTag}
	normalized := NormalizeCreateTaskMode(mode)
	if normalized != "" {
		tags = append(tags, normalized)
	}
	for _, rawTag := range extraTags {
		if tag := strings.TrimSpace(rawTag); tag != "" {
			tags = append(tags, tag)
		}
	}
	normalizedWorkingDir := normalizeRecentTaskWorkingDir(workingDir)
	// Local coding tasks inherit the current working directory. Users treat the
	// top-bar directory as the programming workspace; a hidden task sandbox
	// would make the two paths diverge.
	if normalizedWorkingDir == "" && normalized == taskCodingDevTag {
		normalizedWorkingDir = a.currentTaskManagementWorkingDir()
	}
	return a.createTaskRecordWithWorkingDir(taskName, "", tags, normalizedWorkingDir, false)
}

// CreateExpertTask creates (or returns) the durable task-management entry for
// an AI expert. Expert tabs are otherwise lightweight conversations, but an
// explicit record lets the task sidebar reopen the expert after a restart.
//
// expertName is the persona label passed by the launcher. It is not stored as
// the task title. The id remains the stable routing key, so renaming an expert
// never breaks an existing task.
func (a *App) CreateExpertTask(expertID, expertName string) ProjectSearchResult {
	result, _ := a.createExpertTask(expertID, expertName, "")
	return result
}

func (a *App) createExpertTask(expertID, expertName, workingDir string) (ProjectSearchResult, error) {
	expertID = strings.TrimSpace(expertID)
	workingDir = normalizeRecentTaskWorkingDir(workingDir)
	if expertID == "" || !expertIDPattern.MatchString(expertID) {
		return ProjectSearchResult{}, nil
	}
	if pluginAuthorWorkRootRefused(expertID, workingDir) {
		return ProjectSearchResult{}, errPluginAuthorWorkRoot
	}

	// Keep the lookup and creation in one critical section. Expert launch can be
	// requested by multiple UI entry points, so a lookup-only dedupe leaves a
	// window where two task folders could be created for one expert.
	// The working-directory write is deferred until after the lock: it flushes
	// the index, and doing that while the mutex is held stalls every other launch.
	result, retargetPath := func() (ProjectSearchResult, string) {
		expertTaskMu.Lock()
		defer expertTaskMu.Unlock()
		return a.lookupOrCreateExpertTask(expertID, expertName, workingDir)
	}()
	if retargetPath != "" {
		if err := a.persistTaskWorkingDir(retargetPath, workingDir); err != nil {
			log.Printf("[project_search] expert task working dir update failed expert=%s err=%v", expertID, err)
			return ProjectSearchResult{}, err
		}
		// The lookup result was built before the tag write, so its directory
		// fields still name the previous folder.
		result.WorkingDir = workingDir
		result.ExecutionDir = workingDir
	}
	return result, nil
}

// lookupOrCreateExpertTask runs while expertTaskMu is held.
// The second return is an existing task path whose working directory should be
// updated after the lock is released. A new record already stores workingDir.
func (a *App) lookupOrCreateExpertTask(expertID, expertName, workingDir string) (ProjectSearchResult, string) {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ProjectSearchResult{}, ""
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ProjectSearchResult{}, ""
	}

	sourceTag := taskSourceExpertPrefix + expertID
	// Every expert can own several task records: each wizard launch allocates a
	// new one with its own conversation, so resuming the expert (without a new
	// launch) must open the newest visible task. A hidden entry represents a
	// user-removed task and must not be resurrected; opening the expert again
	// starts a fresh visible task just like other task launchers do.
	if rec, ok := a.newestVisibleExpertTask(pi, sourceTag); ok {
		retarget := ""
		if workingDir != "" && a.recentTaskWorkingDir(rec.ProjectPath) != workingDir {
			retarget = rec.ProjectPath
		}
		return a.projectRecordToSearchResult(pi, rec), retarget
	}

	return a.insertExpertTaskRecord(expertID, expertName, workingDir), ""
}

// createFreshExpertTask always allocates a new task for an expert launch.
// The agent loop belongs to that task's own session, so creating a task never
// cancels a turn that is still running. The expert tab file is one visible
// transcript: unless keepExpertSession is set, the task being left is archived
// and the tab file is cleared so the new task opens empty. The flag only
// preserves that visible transcript for a scheduled launch.
//
// taskName is the first instruction, named the same way as any other task.
// An empty value stays unnamed until that instruction arrives; the expert's
// display name is not a task title.
func (a *App) createFreshExpertTask(expertID, expertName, workingDir, taskName string, keepExpertSession bool) (ProjectSearchResult, error) {
	expertID = strings.TrimSpace(expertID)
	if expertID == "" || !expertIDPattern.MatchString(expertID) {
		return ProjectSearchResult{}, fmt.Errorf("invalid expert id")
	}
	if pluginAuthorWorkRootRefused(expertID, workingDir) {
		return ProjectSearchResult{}, errPluginAuthorWorkRoot
	}
	expertTaskMu.Lock()
	previous := ""
	if a.memoryStore != nil {
		if pi := a.memoryStore.ProjectIndex(); pi != nil {
			if rec, ok := a.newestVisibleExpertTask(pi, taskSourceExpertPrefix+expertID); ok {
				previous = rec.ProjectPath
			}
		}
	}
	result := a.insertExpertTaskRecordWithTitle(expertID, workingDir, taskName)
	expertTaskMu.Unlock()
	if strings.TrimSpace(result.ProjectPath) == "" {
		return ProjectSearchResult{}, fmt.Errorf("expert task creation failed")
	}
	// A scheduled launch keeps the visible transcript until its open path runs.
	// The previous task's agent session is a different key and is not touched.
	if keepExpertSession {
		return result, nil
	}
	// Archive the visible tab, then clear that file only. Do not cancel a loop
	// or wipe a session: the previous task keeps running on its own key.
	// The archive is saved after the clear so an empty expert file with the
	// same project path cannot outrank it.
	conversation, createdAt := a.readExpertConversation(expertID)
	a.archiveExpertSessionMemory(expertID, previous)
	a.clearExpertTabTranscript(expertID)
	a.saveExpertTaskArchive(previous, conversation, createdAt)
	return result, nil
}

// createFreshLatexExpertTask is the LaTeX paper entry point. Each wizard
// launch is a new paper, so it uses the same fresh-task contract as every
// other expert.
func (a *App) createFreshLatexExpertTask(expertName, workingDir string, keepExpertSession bool) (ProjectSearchResult, error) {
	return a.createFreshExpertTask(builtinLatexExpertID, expertName, workingDir, "", keepExpertSession)
}

func (a *App) readExpertConversation(expertID string) ([]interface{}, string) {
	if a == nil {
		return nil, ""
	}
	session, err := a.ensureProjectTabSessionPersist().LoadSession(expertTabSessionID(expertID))
	if err != nil {
		log.Printf("[expert] read transcript for archive expert=%q: %v", expertID, err)
		return nil, ""
	}
	if session == nil || !sessionSnapshotHasUserTurn(session.Conversation) {
		return nil, ""
	}
	return append([]interface{}(nil), session.Conversation...), session.CreatedAt
}

// archiveExpertSessionMemory copies the live expert conversation into the task
// session that owned it. The old task then opens with its prior context intact
// even though the shared expert session moves on to the new task.
func (a *App) archiveExpertSessionMemory(expertID, projectPath string) {
	if a == nil || strings.TrimSpace(projectPath) == "" {
		return
	}
	handler := a.imHandler
	if hub := a.hubClient(); hub != nil {
		if live := hub.currentIMHandler(); live != nil {
			handler = live
		}
	}
	if handler == nil || handler.memory == nil {
		return
	}
	entries := handler.memory.Load(expertSessionUserID(expertID))
	if len(entries) == 0 {
		return
	}
	handler.memory.Save(projectSessionOwnerID(normalizeProjectSessionPath(projectPath)), append([]agent.ConversationEntry(nil), entries...))
}

// adoptSharedExpertMemory moves a pre-task expert transcript onto the task
// that already owned it. Sessions created before per-task keys kept the
// conversation on the expert id. A new task must not receive that transcript,
// and a loop still publishing on the expert id must not be rehomed: its final
// save would land on the key it captured at start.
func (a *App) adoptSharedExpertMemory(handler *IMMessageHandler, expertID, projectPath string) {
	if a == nil || handler == nil || handler.memory == nil {
		return
	}
	expertID = strings.TrimSpace(expertID)
	projectPath = normalizeProjectSessionPath(projectPath)
	taskKey := expertTaskSessionUserID(expertID, projectPath)
	shared := expertSessionUserID(expertID)
	if expertID == "" || projectPath == "" || taskKey == "" || taskKey == shared {
		return
	}
	if len(handler.memory.Load(taskKey)) > 0 {
		return
	}
	if ctx := handler.getSessionLoopCtx(shared); ctx != nil && !ctx.IsCancelled() {
		return
	}
	value, ok := a.expertSessionTaskPaths.Load(shared)
	if !ok {
		return
	}
	bound, _ := value.(string)
	bound = normalizeProjectSessionPath(bound)
	if bound == "" || !sameNormalizedPath(bound, projectPath) {
		return
	}
	entries := handler.memory.Load(shared)
	if len(entries) == 0 {
		return
	}
	handler.memory.Save(taskKey, append([]agent.ConversationEntry(nil), entries...))
	handler.memory.Clear(shared)
	log.Printf("[expert] adopted shared session onto task expert=%s project=%q", expertID, projectPath)
}

// saveExpertTaskArchive stores an expert transcript on the task it belongs to.
// LoadProjectConversationHistory recovers it by project path.
func (a *App) saveExpertTaskArchive(projectPath string, conversation []interface{}, createdAt string) {
	if a == nil || !sessionSnapshotHasUserTurn(conversation) {
		return
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return
	}
	if strings.TrimSpace(createdAt) == "" {
		createdAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := a.ensureProjectTabSessionPersist().SaveSession(&TabSessionData{
		TabID:        expertTaskArchiveTabID(projectPath),
		ProjectPath:  projectPath,
		Conversation: conversation,
		CreatedAt:    createdAt,
	}); err != nil {
		log.Printf("[expert] archive transcript project=%q err=%v", projectPath, err)
	}
}

func expertTaskArchiveTabID(projectPath string) string {
	return expertTaskArchiveTabIDWithPrefix(projectPath, "expert-task-")
}

// legacyLatexPaperArchiveTabID is the archive id written before expert task
// archiving was generalized. Existing LaTeX papers keep their transcripts, and
// the merge below still has to recognize that tab as the archive itself.
func legacyLatexPaperArchiveTabID(projectPath string) string {
	return expertTaskArchiveTabIDWithPrefix(projectPath, "latex-paper-")
}

func expertTaskArchiveTabIDWithPrefix(projectPath, prefix string) string {
	base := filepath.Base(normalizeProjectSessionPath(projectPath))
	base = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', ' ':
			return '-'
		default:
			return r
		}
	}, base)
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = "task"
	}
	return prefix + base
}

func conversationMessageRole(raw interface{}) string {
	if msg, ok := raw.(map[string]interface{}); ok {
		role, _ := msg["role"].(string)
		return strings.ToLower(strings.TrimSpace(role))
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return ""
	}
	var entry struct {
		Role string `json:"role"`
	}
	if json.Unmarshal(data, &entry) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(entry.Role))
}

func sessionSnapshotHasUserTurn(conversation []interface{}) bool {
	for _, raw := range conversation {
		if conversationMessageRole(raw) == "user" {
			return true
		}
	}
	return false
}

// clearExpertTabTranscript empties the visible expert tab file. It does not
// cancel an agent loop or clear session memory. Creating a task uses this so
// the new view starts empty while any other task of the same expert keeps
// running. The tab working directory is cleared with the file: the next send
// would otherwise restore it onto the new task.
func (a *App) clearExpertTabTranscript(expertID string) bool {
	if a == nil {
		return false
	}
	expertID = strings.TrimSpace(expertID)
	if expertID == "" {
		return false
	}
	tabID := expertTabSessionID(expertID)
	persist := a.ensureProjectTabSessionPersist()
	if err := persist.ClearSessionConversation(tabID); err != nil {
		log.Printf("[expert] clear transcript expert=%q: %v", expertID, err)
	}
	if session, err := persist.LoadSession(tabID); err == nil && session != nil {
		changed := false
		if strings.TrimSpace(session.ProjectPath) != "" {
			session.ProjectPath = ""
			changed = true
		}
		if strings.TrimSpace(session.WorkingDir) != "" {
			session.WorkingDir = ""
			changed = true
		}
		if changed {
			if err := persist.SaveSession(session); err != nil {
				log.Printf("[expert] detach session path expert=%q: %v", expertID, err)
			}
		}
	}
	a.tabWorkingDirOverrides.Delete(tabID)
	return true
}

// resetExpertConversation drops the shared expert transcript and cancels the
// session that has no task path. Delete, hide and archive of the task that
// owned that session use this. A per-task session is cancelled by
// cancelProjectTaskLoop, which knows the path being removed.
func (a *App) resetExpertConversation(expertID string) {
	if !a.clearExpertTabTranscript(expertID) {
		return
	}
	expertID = strings.TrimSpace(expertID)
	owner := expertSessionUserID(expertID)
	a.assistantSessionWorkingDirs.Delete(owner)
	a.expertSessionTaskPaths.Delete(owner)
	var handler *IMMessageHandler
	if hub := a.hubClient(); hub != nil {
		handler = hub.currentIMHandler()
	}
	if handler == nil {
		handler = a.imHandler
	}
	if handler == nil || handler.memory == nil {
		return
	}
	_, _ = handler.CancelSessionForUser(owner)
	handler.memory.Clear(owner)
	handler.clearPerUserSessionState(owner)
}

// AbandonUnopenedFreshLatexTask removes a LaTeX paper whose template was never
// opened. Creating the record already archived and cleared the shared expert
// transcript; if the document step fails, that clear must not stick and the
// empty row must not become the live paper.
func (a *App) AbandonUnopenedFreshLatexTask(projectPath string) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("project path is required")
	}
	previous, keepLiveSession, err := a.claimUnopenedFreshLatexTask(projectPath)
	if err != nil {
		return err
	}
	// The row never took the session. Leave the paper that still owns it alone.
	if keepLiveSession {
		return a.removeFreshLatexTaskRecord(projectPath)
	}
	a.restoreExpertConversationFrom(builtinLatexExpertID, previous)
	owner := expertSessionUserID(builtinLatexExpertID)
	tabID := expertTabSessionID(builtinLatexExpertID)
	a.assistantSessionWorkingDirs.Delete(owner)
	a.tabWorkingDirOverrides.Delete(tabID)
	// The abandoned paper's workspace must not survive on the reused tab.
	a.clearPersistedTabWorkingDir(tabID)
	a.expertSessionTaskPaths.Delete(owner)
	if previous != "" {
		a.bindExpertTaskWorkspace(owner, tabID, previous)
	}
	if err := a.removeFreshLatexTaskRecord(projectPath); err != nil {
		return err
	}
	return nil
}

func (a *App) claimUnopenedFreshLatexTask(projectPath string) (string, bool, error) {
	expertTaskMu.Lock()
	defer expertTaskMu.Unlock()
	tasks := a.orderedVisibleExpertTasks(builtinLatexExpertID)
	if len(tasks) == 0 || normalizeProjectSessionPath(tasks[0].ProjectPath) != projectPath {
		return "", false, fmt.Errorf("latex task is no longer the unopened paper")
	}
	// A paper the user is already talking in owns the expert transcript.
	// Only the just-created row, whose open never finished, has an empty one.
	// A scheduled row can also be newest while the previous paper's transcript
	// is still the live session. That row does not own the turn.
	if session, err := a.ensureProjectTabSessionPersist().LoadSession(expertTabSessionID(builtinLatexExpertID)); err == nil && session != nil && sessionSnapshotHasUserTurn(session.Conversation) {
		pinned := normalizeProjectSessionPath(session.ProjectPath)
		if pinned != "" && pinned != projectPath {
			return "", true, nil
		}
		return "", false, fmt.Errorf("latex expert transcript is already in use")
	}
	if len(tasks) < 2 {
		return "", false, nil
	}
	return normalizeProjectSessionPath(tasks[1].ProjectPath), false, nil
}

func (a *App) orderedVisibleExpertTasks(expertID string) []memory.ProjectRecord {
	if a == nil || a.memoryStore == nil {
		return nil
	}
	expertID = strings.TrimSpace(expertID)
	if expertID == "" {
		return nil
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return nil
	}
	sourceTag := taskSourceExpertPrefix + expertID
	var found []memory.ProjectRecord
	for _, rec := range pi.ListAllMatching(func(candidate memory.ProjectRecord) bool {
		return projectRecordHasTag(candidate, taskManagementTag) && projectRecordHasTag(candidate, sourceTag)
	}) {
		if pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) {
			continue
		}
		found = append(found, rec)
	}
	sort.Slice(found, func(i, j int) bool {
		return latexExpertRecordIsNewer(found[i], found[j])
	})
	return found
}

// restoreExpertConversationFrom promotes an archived task transcript back onto
// the shared expert session. It is used when the task that owned the live
// session is removed and another task of the same expert takes over.
func (a *App) restoreExpertConversationFrom(expertID, projectPath string) {
	projectPath = normalizeProjectSessionPath(projectPath)
	expertID = strings.TrimSpace(expertID)
	if a == nil || projectPath == "" || expertID == "" {
		return
	}
	persist := a.ensureProjectTabSessionPersist()
	archived, err := persist.LoadLatestSessionForProject(projectPath)
	if err != nil || archived == nil || !sessionSnapshotHasUserTurn(archived.Conversation) {
		return
	}
	tabID := expertTabSessionID(expertID)
	current, err := persist.LoadSession(tabID)
	if err != nil {
		log.Printf("[expert] restore transcript expert=%q: %v", expertID, err)
		return
	}
	if current != nil && sessionSnapshotHasUserTurn(current.Conversation) {
		return
	}
	createdAt := archived.CreatedAt
	if current != nil && strings.TrimSpace(current.CreatedAt) != "" {
		createdAt = current.CreatedAt
	}
	conversation := append([]interface{}(nil), archived.Conversation...)
	if err := persist.SaveSession(&TabSessionData{
		TabID:        tabID,
		ProjectPath:  "",
		Conversation: conversation,
		CreatedAt:    createdAt,
	}); err != nil {
		log.Printf("[expert] restore transcript expert=%q project=%q err=%v", expertID, projectPath, err)
		return
	}
	a.restoreExpertMemory(expertID, projectPath, conversation)
}

func (a *App) restoreExpertMemory(expertID, projectPath string, conversation []interface{}) {
	if a == nil {
		return
	}
	var handler *IMMessageHandler
	if hub := a.hubClient(); hub != nil {
		handler = hub.currentIMHandler()
	}
	if handler == nil {
		handler = a.imHandler
	}
	if handler == nil || handler.memory == nil {
		return
	}
	// The task's project memory is the authoritative agent context: it keeps
	// tool calls and may be newer than the UI snapshot. Fall back to the tab
	// snapshot when the task never stored its own project session.
	entries := handler.memory.Load(projectSessionOwnerID(normalizeProjectSessionPath(projectPath)))
	if len(entries) == 0 {
		entries = conversationEntriesFromTabSnapshot(conversation)
	}
	if len(entries) == 0 {
		return
	}
	owner := expertSessionUserID(expertID)
	handler.memory.Save(owner, entries)
}

// restoreProjectAgentSession installs this task's transcript into the agent
// session the turn will load. The view already reads that transcript when the
// in-memory session is empty. The turn has to read it too, or "继续" is classified
// as a new task on top of a conversation the user can see.
//
// A session that already has turns is left alone: it keeps tool calls and may
// be newer than the tab snapshot. The snapshot is only the fallback.
func (a *App) restoreProjectAgentSession(handler *IMMessageHandler, userID, projectPath string) {
	userID = strings.TrimSpace(userID)
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || handler == nil || handler.memory == nil || userID == "" || userID == desktopUserID || projectPath == "" {
		return
	}
	if conversationEntriesHaveTurns(handler.memory.Load(userID)) {
		return
	}
	projectOwner := projectSessionOwnerID(projectPath)
	if projectOwner != userID {
		if entries := handler.memory.Load(projectOwner); conversationEntriesHaveTurns(entries) {
			handler.memory.Save(userID, append([]agent.ConversationEntry(nil), entries...))
			log.Printf("[AI assistant] restored project session from task memory user=%s project=%q turns=%d", userID, projectPath, len(entries))
			return
		}
	}
	entries := conversationEntriesFromTabSnapshot(a.projectTranscriptSnapshot(projectPath))
	if !conversationEntriesHaveTurns(entries) {
		// A coding task keeps its transcript in the coding-agent resume state,
		// not in the chat memory or the tab snapshot: the workbench runs the
		// turns, the tab only shows them. Without this fallback a "继续" on a
		// coding task was refused with "没有找到这个任务之前的对话" even though
		// the task had 41 recorded turns (BR-20261120-BD8D23C968F7).
		entries = codingAgentResumeHistoryForProject(projectPath)
	}
	if !conversationEntriesHaveTurns(entries) {
		return
	}
	handler.memory.Save(userID, entries)
	log.Printf("[AI assistant] restored project session from tab transcript user=%s project=%q turns=%d", userID, projectPath, len(entries))
}

// codingAgentResumeHistoryForProject returns the transcript the coding
// workbench recorded for this task, as chat entries. Empty when the task
// never ran a coding turn or the record belongs to another project.
//
// The file belongs to the project, not to the session that pressed 继续.
// An ACP session id does not name that file; loading by the session id
// reads a different record and can treat another conversation in the same
// tree as this task's history.
func codingAgentResumeHistoryForProject(projectPath string) []agent.ConversationEntry {
	owner := projectSessionOwnerID(projectPath)
	if owner == "" || owner == desktopUserID {
		return nil
	}
	resume := loadCodingAgentResume(owner, projectPath)
	return chatEntriesFromCodingResume(resume.History)
}

// chatEntriesFromCodingResume keeps the turns a chat continuation can send.
// The coding record is the executor's loop. Reasoning traces and tool rows
// steer that loop; they are not chat turns. The chat loop forwards
// reasoning_content and tool_calls as stored, and a coding tool such as
// code_navigation is not in the chat tool list. Restoring those rows would
// make the next chat request unsendable. The visible user and assistant
// text is the task the continuation has to continue.
func chatEntriesFromCodingResume(history []agent.ConversationEntry) []agent.ConversationEntry {
	if len(history) == 0 {
		return nil
	}
	out := make([]agent.ConversationEntry, 0, len(history))
	for _, entry := range history {
		role := strings.ToLower(strings.TrimSpace(entry.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		text := strings.TrimSpace(stringifyProjectConversationContent(entry.Content))
		if text == "" {
			text = chatTextFromCodingToolCalls(entry.ToolCalls)
		}
		if text == "" {
			continue
		}
		out = append(out, agent.ConversationEntry{Role: role, Content: text})
	}
	if !conversationEntriesHaveTurns(out) {
		return nil
	}
	return out
}

// chatTextFromCodingToolCalls keeps a closed assistant row whose only record
// is the tool it already ran. Dropping that row makes a task whose transcript
// never grew a prose answer look like it has no history. The chat session
// gets the tool name, not the call payload: a coding tool is not in the chat
// tool list, so the call itself cannot be replayed.
func chatTextFromCodingToolCalls(raw interface{}) string {
	names := toolCallNames(raw)
	if len(names) == 0 {
		return ""
	}
	return "已调用 " + strings.Join(names, "、")
}

func projectContinuationHistoryMissing(req AIAssistantSendRequest, handler *IMMessageHandler, userID, projectPath string) bool {
	if strings.TrimSpace(projectPath) == "" || strings.TrimSpace(userID) == "" || userID == desktopUserID {
		return false
	}
	if req.StartNewTask || strings.TrimSpace(req.ResumeSlotID) != "" || strings.TrimSpace(req.DismissSlotID) != "" ||
		strings.TrimSpace(req.ResumeSessionID) != "" || strings.TrimSpace(req.DismissRecoverableSessionID) != "" {
		return false
	}
	// The workbench, the coding-exec button, and ACP/MCP all treat a cue as
	// "continue this task". The guard has to use that same cue. A chat-only
	// peel let "继续执行" and a wrapped "继续" through with no transcript.
	// A clicked action sets UIAction, including that continue button. Other
	// actions (confirm, cancel, workflow choice) are not continue cues and
	// stay out of this guard.
	if !projectContinuationCue(req.Text) {
		return false
	}
	if handler != nil && handler.memory != nil && handler.memory.GetUnfinishedSlot(userID) != nil {
		return false
	}
	return handler == nil || handler.memory == nil || !conversationEntriesHaveTurns(handler.memory.Load(userID))
}

// projectContinuationCue is a turn that continues the current task and names
// no new work. Desktop chat, the "继续执行" button, ACP, and MCP all have to
// fail closed on that turn when this task has no recoverable history.
func projectContinuationCue(text string) bool {
	if codingWorkbenchContinueCue(text) {
		return true
	}
	// MCP and ACP wrap the user's line. The workbench cue already unwraps the
	// ACP workspace contract; MCP uses its own preamble.
	if inner := mcpInnerUserRequest(text); inner != strings.TrimSpace(text) && codingWorkbenchContinueCue(inner) {
		return true
	}
	wording := continuationTitleText(text)
	return wording != "" && continuationCueOnly(wording)
}

// mcpInnerUserRequest is the User request body of an MCP task preamble.
// A bare continue inside that preamble is still a continue.
func mcpInnerUserRequest(userText string) string {
	trimmed := strings.TrimSpace(userText)
	const marker = "User request:"
	if !strings.HasPrefix(trimmed, "[MCP task]") {
		return trimmed
	}
	idx := strings.Index(trimmed, marker)
	if idx < 0 {
		return trimmed
	}
	inner := strings.TrimSpace(trimmed[idx+len(marker):])
	if inner == "" {
		return trimmed
	}
	return inner
}

func projectContinuationHistoryMissingResponse(req AIAssistantSendRequest, userID string) *IMAgentResponse {
	return &IMAgentResponse{
		RequestID:      strings.TrimSpace(req.RequestID),
		SessionKey:     strings.TrimSpace(userID),
		ResponseSource: "project_continuation_history_missing",
		Text: pickUI(req.Lang,
			"I could not find this task's earlier conversation, so I cannot tell what to continue. Please describe the task you want to continue.",
			"没有找到这个任务之前的对话，无法确定要继续什么。请补充要继续的任务内容。",
			"沒有找到這個任務之前的對話，無法確定要繼續什麼。請補充要繼續的任務內容。"),
	}
}

func (a *App) projectTranscriptSnapshot(projectPath string) []interface{} {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return nil
	}
	return transcriptForTabSession(a.ensureProjectTabSessionPersist(), projectPath)
}

// transcriptForTabSession is the task's durable transcript: the hot tail plus
// turns folded into the view archive. An explicit clear stays empty. A hot
// tail that no longer contains the user message still keeps that message.
func transcriptForTabSession(persist *ProjectTabSessionPersist, projectPath string) []interface{} {
	projectPath = normalizeProjectSessionPath(projectPath)
	if persist == nil || projectPath == "" {
		return nil
	}
	session, err := persist.LoadLatestSessionForProject(projectPath)
	if err != nil || session == nil {
		return nil
	}
	conversation := append([]interface{}(nil), session.Conversation...)
	if tabID := strings.TrimSpace(session.TabID); tabID != "" {
		if archive, archiveErr := persist.LoadConversationViewArchive(tabID); archiveErr == nil && len(archive) > 0 {
			if session.ConversationClearedAt == 0 || tabConversationPassesClearFence(session, archive) {
				conversation = mergeConversationSnapshots(archive, conversation)
			}
		}
	}
	if !sessionSnapshotHasUserTurn(conversation) {
		return nil
	}
	return conversation
}

func conversationEntriesFromTabSnapshot(conversation []interface{}) []agent.ConversationEntry {
	if len(conversation) == 0 {
		return nil
	}
	entries := make([]agent.ConversationEntry, 0, len(conversation))
	for _, raw := range conversation {
		data, err := json.Marshal(raw)
		if err != nil {
			continue
		}
		var entry agent.ConversationEntry
		if json.Unmarshal(data, &entry) != nil {
			continue
		}
		// The panel stores the host marks with the row in camelCase; the
		// wire spells them in snake_case. Both spellings decode.
		var camel struct {
			HostInitiated    bool `json:"hostInitiated"`
			HostAuthored     bool `json:"hostAuthored"`
			HostOpensOwnTask bool `json:"hostOpensOwnTask"`
		}
		if json.Unmarshal(data, &camel) == nil {
			entry.HostInitiated = entry.HostInitiated || camel.HostInitiated
			entry.HostAuthored = entry.HostAuthored || camel.HostAuthored
			entry.HostOpensOwnTask = entry.HostOpensOwnTask || camel.HostOpensOwnTask
		}
		role := strings.ToLower(strings.TrimSpace(entry.Role))
		switch role {
		case "user", "assistant", "system", "tool":
		default:
			continue
		}
		if strings.TrimSpace(stringifyProjectConversationContent(entry.Content)) == "" &&
			strings.TrimSpace(entry.ReasoningContent) == "" && entry.ToolCalls == nil {
			continue
		}
		entry.Role = role
		entries = append(entries, entry)
	}
	return entries
}

func (a *App) removeFreshLatexTaskRecord(projectPath string) error {
	// The new row was flushed asynchronously. Wait until that copy is on disk,
	// then delete and flush again so a late write cannot resurrect it.
	taskAsyncFlushWG.Wait()
	expertTaskMu.Lock()
	tasks := a.orderedVisibleExpertTasks(builtinLatexExpertID)
	if len(tasks) == 0 || normalizeProjectSessionPath(tasks[0].ProjectPath) != projectPath {
		expertTaskMu.Unlock()
		return fmt.Errorf("latex task is no longer the unopened paper")
	}
	expertTaskMu.Unlock()
	a.ensureMemoryStore()
	if a.memoryStore != nil {
		if _, err := a.memoryStore.DeleteProjectEntries(projectPath); err != nil {
			return err
		}
		if err := a.memoryStore.Flush(); err != nil {
			log.Printf("[latex] flush abandoned paper deletion project=%q err=%v", projectPath, err)
		}
	}
	if _, err := a.ensureProjectTabSessionPersist().DeleteProjectSessions(projectPath); err != nil {
		log.Printf("[latex] drop abandoned paper sessions project=%q err=%v", projectPath, err)
	}
	if a.isManagedRecentTaskWorkspacePath(projectPath) {
		if err := os.RemoveAll(projectPath); err != nil {
			return err
		}
	}
	a.emitProjectIndexChanged(projectPath)
	a.emitProjectTaskDeleted(projectPath)
	return nil
}

// newestVisibleExpertTask returns the resumable expert row: the newest visible
// task, so a later wizard launch stays the live session. A copy is used only
// when no canonical row remains.
func (a *App) newestVisibleExpertTask(pi *memory.ProjectIndex, sourceTag string) (memory.ProjectRecord, bool) {
	if a == nil || pi == nil {
		return memory.ProjectRecord{}, false
	}
	var best memory.ProjectRecord
	found := false
	var copyFallback memory.ProjectRecord
	haveCopy := false
	for _, rec := range pi.ListAllMatching(func(candidate memory.ProjectRecord) bool {
		return projectRecordHasTag(candidate, taskManagementTag) && projectRecordHasTag(candidate, sourceTag)
	}) {
		if pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) {
			continue
		}
		// A copy must not replace the expert row the launcher resumes.
		// Fall back to it only when no canonical row remains.
		if projectRecordHasTag(rec, taskCopyTag) {
			if !haveCopy || latexExpertRecordIsNewer(rec, copyFallback) {
				copyFallback = rec
				haveCopy = true
			}
			continue
		}
		if !found || latexExpertRecordIsNewer(rec, best) {
			best = rec
			found = true
		}
	}
	if found {
		return best, true
	}
	if haveCopy {
		return copyFallback, true
	}
	return memory.ProjectRecord{}, false
}

// isLiveExpertTaskPath reports whether projectPath is the newest visible task
// of expertID. That row owns the shared expert session; older rows keep their
// own archived transcript.
func (a *App) isLiveExpertTaskPath(projectPath, expertID string) bool {
	projectPath = normalizeProjectSessionPath(projectPath)
	expertID = strings.TrimSpace(expertID)
	if a == nil || projectPath == "" || expertID == "" || a.memoryStore == nil {
		return false
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return false
	}
	rec, ok := a.newestVisibleExpertTask(pi, taskSourceExpertPrefix+expertID)
	return ok && normalizeProjectSessionPath(rec.ProjectPath) == projectPath
}

// nextVisibleExpertTaskPath returns the newest visible task of expertID other
// than exclude. Canonical rows win; a copy is only used when no canonical row
// remains, mirroring newestVisibleExpertTask.
func (a *App) nextVisibleExpertTaskPath(exclude, expertID string) string {
	exclude = normalizeProjectSessionPath(exclude)
	copyFallback := ""
	for _, rec := range a.orderedVisibleExpertTasks(expertID) {
		path := normalizeProjectSessionPath(rec.ProjectPath)
		if path == "" || path == exclude {
			continue
		}
		if projectRecordHasTag(rec, taskCopyTag) {
			if copyFallback == "" {
				copyFallback = path
			}
			continue
		}
		return path
	}
	return copyFallback
}

func latexExpertRecordIsNewer(candidate, current memory.ProjectRecord) bool {
	if candidate.CreatedAt.After(current.CreatedAt) {
		return true
	}
	if current.CreatedAt.After(candidate.CreatedAt) {
		return false
	}
	return expertTaskPathSeq(candidate.ProjectPath) > expertTaskPathSeq(current.ProjectPath)
}

func expertTaskPathSeq(path string) int64 {
	base := filepath.Base(strings.TrimSpace(path))
	i := strings.LastIndex(base, "-")
	if i < 0 || i+1 >= len(base) {
		return 0
	}
	n, err := strconv.ParseInt(base[i+1:], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func (a *App) insertExpertTaskRecord(expertID, expertName, workingDir string) ProjectSearchResult {
	return a.insertExpertTaskRecordWithTitle(expertID, workingDir, "")
}

// insertExpertTaskRecordWithTitle records one task for an expert. taskName is
// the first instruction and becomes the sidebar title through the same
// recentTaskDisplayTitle path as every other task. The expert display name is
// not a title: several tasks of one expert would otherwise be identical.
// A launcher that has not seen an instruction yet leaves the name empty; the
// first command fills it in.
func (a *App) insertExpertTaskRecordWithTitle(expertID, workingDir, taskName string) ProjectSearchResult {
	title := strings.TrimSpace(taskName)
	shown := recentTaskDisplayTitle(title)
	// The body repeats the title so the sidebar preview matches the name.
	// Without an instruction the file stays metadata: source/created lines and
	// the working-directory line are title noise, so they cannot become the
	// shared name of every such task. The generic task template is not used
	// here because its sentence would be that shared name.
	content := fmt.Sprintf("source: expert-task\ncreated: expert %s\n", expertID)
	if shown != "" {
		content = "# " + shown + "\n\n" + shown + "\n"
	}
	if pluginAuthorWorkRootRefused(expertID, workingDir) {
		return ProjectSearchResult{}
	}
	sourceTag := taskSourceExpertPrefix + expertID
	tags := []string{
		taskManagementTag,
		taskUserCreatedTag,
		sourceTag,
	}
	if strings.TrimSpace(expertID) == builtinPluginAuthorExpertID {
		tags = append(tags, taskCodingDevTag)
	}
	return a.createTaskRecordWithWorkingDir(title, content, tags, workingDir, false)
}

// errPluginAuthorWorkRoot is the refusal for the builtin plugin-author expert
// when the directory is missing or is a managed task folder.
var errPluginAuthorWorkRoot = errors.New("plugin author requires an absolute working directory outside data/tasks")

// pluginAuthorWorkRootRefused reports that this launch must not create or
// reopen a plugin-author task. Other experts are never refused here.
func pluginAuthorWorkRootRefused(expertID, workingDir string) bool {
	if strings.TrimSpace(expertID) != builtinPluginAuthorExpertID {
		return false
	}
	dir := normalizeRecentTaskWorkingDir(workingDir)
	return dir == "" || looksLikeManagedTaskIdentity(dir)
}

// EnsureAssistantTabTask creates (or returns) the task-management entry for a
// non-main AI assistant tab. It is deliberately the backend authority for this
// invariant so every UI entry point can use the same idempotent registration.
//
// If projectPath already identifies a visible task, that task is reused for
// ordinary project/coding tabs. Group discussions keep their own durable
// sidebar entry. A digital-employee chat does not: opening or messaging a VE
// must not mint a same-named local chat task. ACP connections are not a
// task-list identity either: the editor cwd is not reused, and after the user
// deletes the VS Code / ACP row this method returns empty so a reconnect
// cannot resurrect it.
func (a *App) EnsureAssistantTabTask(tabType, tabIdentity, title, projectPath string) ProjectSearchResult {
	tabType = strings.ToLower(strings.TrimSpace(tabType))
	tabIdentity = canonicalAssistantTabIdentity(tabType, tabIdentity)
	if tabType == "" || tabIdentity == "" || tabType == assistantTabVEType {
		return ProjectSearchResult{}
	}
	for _, r := range tabType {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' && r != '_' {
			return ProjectSearchResult{}
		}
	}

	projectPath = normalizeProjectSessionPath(projectPath)
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ProjectSearchResult{}
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ProjectSearchResult{}
	}
	if assistantTabTypeDismissed(pi, tabType) {
		return ProjectSearchResult{}
	}
	if tabType != assistantTabACPType && projectPath != "" {
		if rec := pi.Get(projectPath); rec != nil && isTaskManagementRecord(*rec) && !pi.IsHidden(projectPath) && !pi.IsArchived(projectPath) {
			return a.projectRecordToSearchResult(pi, *rec)
		}
	}

	// One lock covers lookup and creation, preventing duplicate records when
	// simultaneous UI events ask to open the same secondary assistant tab.
	assistantTabTaskMu.Lock()
	defer assistantTabTaskMu.Unlock()
	if assistantTabTypeDismissed(pi, tabType) {
		return ProjectSearchResult{}
	}
	sourceTag := assistantTabSourceTag(tabType, tabIdentity)
	for _, rec := range pi.ListAllMatching(func(candidate memory.ProjectRecord) bool {
		return projectRecordHasTag(candidate, taskManagementTag) && isAssistantTabSourceTagMatch(candidate.Tags, tabType, sourceTag)
	}) {
		if pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) {
			continue
		}
		return a.projectRecordToSearchResult(pi, rec)
	}

	title = normalizeRecentTaskName(title)
	if title == "" {
		title = "AI assistant"
	}
	// Do not persist the raw external tab identity in task.md: it may originate
	// from a remote client and the durable source tag above already provides the
	// opaque idempotency key we need.
	content := fmt.Sprintf("# %s\n\nSecondary AI assistant tab.\nType: %s", recentTaskDisplayTitle(title), tabType)
	return a.createTaskRecordWithWorkingDir(title, content, []string{
		taskManagementTag,
		taskUserCreatedTag,
		sourceTag,
	}, "", false)
}

func canonicalAssistantTabIdentity(tabType, tabIdentity string) string {
	tabIdentity = strings.TrimSpace(tabIdentity)
	if tabType == assistantTabACPType {
		return assistantTabACPIdentity
	}
	return tabIdentity
}

func assistantTabSourceTag(tabType, tabIdentity string) string {
	tabIdentity = canonicalAssistantTabIdentity(tabType, tabIdentity)
	digest := sha256.Sum256([]byte(tabType + "\x00" + tabIdentity))
	return fmt.Sprintf("%s%s:%x", taskSourceAssistantTabPrefix, tabType, digest[:12])
}

func assistantTabTypeFromTags(tags []string) string {
	prefix := taskSourceAssistantTabPrefix
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if !strings.HasPrefix(tag, prefix) {
			continue
		}
		rest := strings.TrimPrefix(tag, prefix)
		if i := strings.IndexByte(rest, ':'); i > 0 {
			return strings.ToLower(strings.TrimSpace(rest[:i]))
		}
	}
	return ""
}

func isAssistantTabSourceTagMatch(tags []string, tabType, sourceTag string) bool {
	if projectRecordHasTag(memory.ProjectRecord{Tags: tags}, sourceTag) {
		return true
	}
	// Pre-stable ACP rows hashed a per-session id. Treat any assistant_tab:acp:*
	// tag as the same sidebar identity so a reconnect reuses (or honors delete
	// of) the existing VS Code / ACP row instead of minting another clone.
	if tabType == assistantTabACPType {
		return assistantTabTypeFromTags(tags) == assistantTabACPType
	}
	return false
}

func assistantTabDismissSentinel(tabType string) string {
	if tabType == assistantTabACPType {
		return assistantTabACPDismissSentinel
	}
	return ""
}

func assistantTabTypeDismissed(pi *memory.ProjectIndex, tabType string) bool {
	if pi == nil {
		return false
	}
	sentinel := assistantTabDismissSentinel(tabType)
	return sentinel != "" && pi.IsHidden(sentinel)
}

func (a *App) dismissAssistantTabType(tabType string) {
	sentinel := assistantTabDismissSentinel(tabType)
	if sentinel == "" {
		return
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return
	}
	pi.SetHidden(sentinel, true)
}

func isAutoACPAssistantTabDirName(projectPath string) bool {
	return strings.EqualFold(stripTaskDirTimestampSuffix(lastPathComponent(projectPath)), "vs-code-acp")
}

func isAutoACPAssistantTabContent(content string) bool {
	lower := strings.ToLower(content)
	if !strings.Contains(lower, "secondary ai assistant tab.") {
		return false
	}
	for _, line := range strings.Split(lower, "\n") {
		if strings.TrimSpace(line) == "type: acp" {
			return true
		}
	}
	return false
}

func isAutoACPAssistantTabTask(projectPath, content string) bool {
	if strings.TrimSpace(content) != "" {
		return isAutoACPAssistantTabContent(content)
	}
	return isAutoACPAssistantTabDirName(projectPath)
}

func isAutoACPAssistantTabRecord(rec memory.ProjectRecord) bool {
	if assistantTabTypeFromTags(rec.Tags) == assistantTabACPType {
		return true
	}
	if !isAutoACPAssistantTabDirName(rec.ProjectPath) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(rec.Name), "VS Code / ACP")
}

func isVEAssistantTabContent(content string) bool {
	lower := strings.ToLower(content)
	if !strings.Contains(lower, "secondary ai assistant tab.") {
		return false
	}
	for _, line := range strings.Split(lower, "\n") {
		if strings.TrimSpace(line) == "type: ve" {
			return true
		}
	}
	return false
}

func isVEAssistantTabRecord(rec memory.ProjectRecord) bool {
	return assistantTabTypeFromTags(rec.Tags) == assistantTabVEType
}

// omittedFromTaskSidebar reports rows that must not appear as local tasks:
// VS Code / ACP mirrors and digital-employee chats.
func omittedFromTaskSidebar(rec memory.ProjectRecord) bool {
	return isAutoACPAssistantTabRecord(rec) || isVEAssistantTabRecord(rec)
}

// reconcileDismissedACPAssistantTabTasks drops leftover VS Code / ACP rows so a
// later GUI start cannot list a clone that was never dismissed by DeleteTask.
func (a *App) reconcileDismissedACPAssistantTabTasks() {
	if a == nil || a.memoryStore == nil {
		return
	}
	a.purgeAutoACPAssistantTabTasks("")
}

// sanitizeTaskMetadataTagValue strips characters that break multi-line or
// control-bearing tag values. Colons are kept: remote_* tags are parsed via
// fixed prefixes (TrimPrefix), so IPv6 hosts and Windows-style paths remain valid.
func sanitizeTaskMetadataTagValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = strings.ReplaceAll(value, "\n", " ")
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		return r
	}, value)
	return strings.TrimSpace(value)
}

// normalizeSSHHostInput trims/sanitizes host and unwraps [IPv6] bracket form
// so tags and SSH connect share the same host string.
func normalizeSSHHostInput(host string) string {
	host = sanitizeTaskMetadataTagValue(host)
	if len(host) >= 2 && host[0] == '[' && host[len(host)-1] == ']' {
		return strings.TrimSpace(host[1 : len(host)-1])
	}
	return host
}

// looksLikeAbsoluteProjectPathTag reports local absolute paths used as task-dir
// identity tags (not remote_host:/remote_workdir: meta).
func looksLikeAbsoluteProjectPathTag(tag string) bool {
	tag = strings.TrimSpace(tag)
	if tag == "" || isRemoteCodingMetaTag(tag) {
		return false
	}
	if strings.HasPrefix(tag, "/") {
		return true
	}
	// Windows drive path: D:\… or D:/…
	if len(tag) >= 3 && tag[1] == ':' && (tag[2] == '\\' || tag[2] == '/') {
		return true
	}
	return false
}

// shouldKeepTaskTagOnRemoteMetaUpdate limits which project-index tags are copied
// onto the task artifact during SSH meta edit. Index tags are a union across
// entries; copying everything would pollute the task row with sediment/output tags.
func shouldKeepTaskTagOnRemoteMetaUpdate(tag string) bool {
	tag = strings.TrimSpace(tag)
	if tag == "" || isRemoteCodingMetaTag(tag) {
		return false
	}
	switch tag {
	case taskLegacyManualTag, taskLegacyRecentTag,
		taskManagementTag, taskUserCreatedTag, taskUserSavedTag,
		taskRemoteCodingDevTag, taskCodingDevTag, taskSavedConversationTag:
		return true
	}
	if strings.HasPrefix(tag, recentTaskWorkingDirTagPrefix) ||
		strings.HasPrefix(tag, taskSourceTagPrefix) || taskGitTag(tag) {
		return true
	}
	return looksLikeAbsoluteProjectPathTag(tag)
}

// RemoteCodingTaskMeta is non-sensitive SSH metadata for a remote pure-coding task.
// Password is never stored or returned.
type RemoteCodingTaskMeta struct {
	Host    string `json:"host"`
	User    string `json:"user"`
	Port    int    `json:"port"`
	WorkDir string `json:"work_dir"`
}

// GetRemoteCodingTaskMeta returns host/user/port/workdir tags for a remote coding task.
func (a *App) GetRemoteCodingTaskMeta(projectPath string) (RemoteCodingTaskMeta, error) {
	meta := RemoteCodingTaskMeta{Port: 22}
	if a == nil {
		return meta, fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return meta, fmt.Errorf("project path is required")
	}
	a.ensureMemoryStore()
	host, user, workDir, port := a.remoteCodingMetaFromTaskTags(projectPath)
	// Sticky fallback only when index tags are entirely missing (e.g. race before
	// index rebuild). Use existing hub only — do not cold-init for a read.
	if host == "" && user == "" && workDir == "" {
		if hub := a.hubClient(); hub != nil {
			if handler := hub.ensureIMHandler(); handler != nil {
				mem := handler.getStickyCodingWorkbenchMemory(projectSessionOwnerID(projectPath))
				host = strings.TrimSpace(mem.RemoteHost)
				user = strings.TrimSpace(mem.RemoteUser)
				workDir = strings.TrimSpace(mem.RemoteWorkDir)
				if workDir == "" {
					workDir = strings.TrimSpace(mem.RemoteProjectDir)
				}
				if port <= 0 && mem.RemotePort > 0 {
					port = mem.RemotePort
				}
			}
		}
	}
	if port <= 0 {
		port = 22
	}
	meta.Host = host
	meta.User = user
	meta.Port = port
	meta.WorkDir = workDir
	return meta, nil
}

// remoteCodingMetaTagPrefixes are SSH metadata tags that must be replaced (not
// unioned) when updating a remote coding task.
var remoteCodingMetaTagPrefixes = []string{
	taskRemoteHostTagPrefix,
	taskRemoteUserTagPrefix,
	taskRemotePortTagPrefix,
	taskRemoteWorkDirTagPrefix,
}

func isRemoteCodingMetaTag(tag string) bool {
	for _, p := range remoteCodingMetaTagPrefixes {
		if p != "" && strings.HasPrefix(tag, p) {
			return true
		}
	}
	return false
}

func buildRemoteCodingMetaTags(host, user, workDir string, port int) []string {
	if port <= 0 || port >= 65536 {
		port = 22
	}
	return []string{
		taskRemoteHostTagPrefix + host,
		taskRemoteUserTagPrefix + user,
		fmt.Sprintf("%s%d", taskRemotePortTagPrefix, port),
		taskRemoteWorkDirTagPrefix + workDir,
	}
}

// taskArtifactIdentityPath picks the exact path tag form stored on the record
// so Upsert identity tags match the original createTaskRecord tags even when
// callers pass a slash-normalized project path.
func taskArtifactIdentityPath(projectPath string, tags []string) string {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return projectPath
	}
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if !looksLikeAbsoluteProjectPathTag(tag) {
			continue
		}
		if normalizeProjectSessionPath(tag) == projectPath {
			return tag
		}
	}
	return projectPath
}

// mergeTagsReplacePrefixed returns desired tags first, then any existing tags
// that are not already present and do not match dropPrefixes. Used so remote
// meta keys (remote_host:/remote_workdir:…) are replaced instead of unioned —
// default mergeTags would keep both and alphabetical order can surface stale values.
func mergeTagsReplacePrefixed(existing, desired []string, dropPrefixes []string) []string {
	isDropped := func(tag string) bool {
		for _, p := range dropPrefixes {
			if p != "" && strings.HasPrefix(tag, p) {
				return true
			}
		}
		return false
	}
	out := make([]string, 0, len(desired)+len(existing))
	seen := make(map[string]struct{}, len(desired)+len(existing))
	for _, t := range desired {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	for _, t := range existing {
		t = strings.TrimSpace(t)
		if t == "" || isDropped(t) {
			continue
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

// upsertWorkingDirectoryContentLine updates or appends "Working directory: …"
// without wiping the rest of task.md / artifact content.
func upsertWorkingDirectoryContentLine(content, workDir string) string {
	return upsertLabeledContentLine(content, "Working directory:", workDir)
}

// upsertRemoteWorkDirContentLine updates or appends "Remote work directory: …"
// without wiping the rest of task.md / artifact content.
func upsertRemoteWorkDirContentLine(content, workDir string) string {
	return upsertLabeledContentLine(content, "Remote work directory:", workDir)
}

func upsertLabeledContentLine(content, prefix, workDir string) string {
	workDir = strings.TrimSpace(workDir)
	prefix = strings.TrimSpace(prefix)
	if content == "" {
		if workDir == "" {
			return ""
		}
		return prefix + " " + workDir + "\n"
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			lines[i] = prefix + " " + workDir
			return strings.Join(lines, "\n")
		}
	}
	trimmed := strings.TrimRight(content, "\n")
	return trimmed + "\n\n" + prefix + " " + workDir + "\n"
}

// UpdateRemoteCodingTaskMeta updates non-sensitive SSH metadata tags on a remote
// coding task. Password is never persisted; use TestRemoteSSHConnection / PrepareRemoteCodingEnvironment.
func (a *App) UpdateRemoteCodingTaskMeta(projectPath, sshHost, sshUser, workDir string, sshPort int) error {
	// Coordinate direct metadata edits with create/reuse so a task cannot be
	// retargeted while another request is resolving the same remote project.
	remoteCodingTaskMu.Lock()
	defer remoteCodingTaskMu.Unlock()
	projectPath = normalizeProjectSessionPath(projectPath)
	if existing := a.FindRemoteCodingTaskByMeta(sshHost, sshUser, workDir); strings.TrimSpace(existing.ProjectPath) != "" && normalizeProjectSessionPath(existing.ProjectPath) != projectPath {
		return fmt.Errorf("remote project is already assigned to task: %s", existing.ProjectPath)
	}
	return a.updateRemoteCodingTaskMeta(projectPath, sshHost, sshUser, workDir, sshPort)
}

func (a *App) updateRemoteCodingTaskMeta(projectPath, sshHost, sshUser, workDir string, sshPort int, extraTags ...string) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("project path is required")
	}
	host := normalizeSSHHostInput(sshHost)
	user := sanitizeTaskMetadataTagValue(sshUser)
	// Workdir keeps path separators and colons; strip control/newlines only.
	remoteWorkDir := sanitizeTaskMetadataTagValue(workDir)
	if host == "" || user == "" || remoteWorkDir == "" {
		return fmt.Errorf("主机、用户名和远程工作目录均为必填")
	}
	if sshPort <= 0 || sshPort >= 65536 {
		sshPort = 22
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return fmt.Errorf("memory store unavailable")
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return fmt.Errorf("project index unavailable")
	}
	rec := pi.Get(projectPath)
	if rec == nil {
		return fmt.Errorf("task not found: %s", projectPath)
	}
	if codingModeForProjectRecord(*rec) != taskRemoteCodingDevTag {
		return fmt.Errorf("not a remote coding task")
	}

	// Identity must match createTaskRecordWithWorkingDir: manual + recent + taskDir.
	// Prefer the exact path tag form already on the record (slash variants).
	identityPath := taskArtifactIdentityPath(projectPath, rec.Tags)
	identity := []string{taskLegacyManualTag, taskLegacyRecentTag, identityPath}
	newRemoteTags := buildRemoteCodingMetaTags(host, user, remoteWorkDir, sshPort)
	updatedTags := append([]string(nil), identity...)
	seen := map[string]struct{}{identity[0]: {}, identity[1]: {}, identity[2]: {}}
	hasExtraVRepoID := false
	hasExtraVRepoMappingID := false
	for _, tag := range extraTags {
		t := strings.TrimSpace(tag)
		if strings.HasPrefix(t, "vrepo_id:") {
			hasExtraVRepoID = true
		} else if strings.HasPrefix(t, "vrepo_mapping_id:") {
			hasExtraVRepoMappingID = true
		}
	}
	for _, tag := range rec.Tags {
		tag = strings.TrimSpace(tag)
		if !shouldKeepTaskTagOnRemoteMetaUpdate(tag) {
			continue
		}
		if hasExtraVRepoID && strings.HasPrefix(tag, "vrepo_id:") {
			continue
		}
		if hasExtraVRepoMappingID && strings.HasPrefix(tag, "vrepo_mapping_id:") {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		updatedTags = append(updatedTags, tag)
	}
	if _, ok := seen[taskRemoteCodingDevTag]; !ok {
		updatedTags = append(updatedTags, taskRemoteCodingDevTag)
		seen[taskRemoteCodingDevTag] = struct{}{}
	}
	for _, tag := range extraTags {
		tag = strings.TrimSpace(tag)
		if tag == "" || !shouldKeepTaskTagOnRemoteMetaUpdate(tag) {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		updatedTags = append(updatedTags, tag)
	}
	for _, t := range newRemoteTags {
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		updatedTags = append(updatedTags, t)
	}

	// Preserve existing task.md body; only refresh the remote workdir line.
	taskFile := filepath.Join(projectPath, "task.md")
	content := ""
	if data, err := os.ReadFile(taskFile); err == nil {
		content = string(data)
	}
	if strings.TrimSpace(content) == "" {
		title := strings.TrimSpace(rec.Name)
		if title == "" {
			title = "remote coding task"
		}
		content = fmt.Sprintf("# %s\n\nCreated from task management.\n", title)
	}
	content = upsertRemoteWorkDirContentLine(content, remoteWorkDir)
	sourceURL := taskFile
	if _, err := os.Stat(sourceURL); err != nil {
		sourceURL = projectPath
	}
	title := strings.TrimSpace(rec.Name)
	if title == "" {
		title = "remote coding task"
	}
	_, err := a.memoryStore.UpsertTaskArtifact(memory.TaskArtifactUpsertOptions{
		Title:            title,
		Content:          content,
		Tags:             updatedTags,
		IdentityTagCount: 3,
		SourceURL:        sourceURL,
		SourceType:       "manual",
		MergeExistingTags: func(existing, desired []string) []string {
			// Desired tags already contain the preserved task-origin tags plus any
			// supplied origin marker (for example remote_ops_diagnosis). Keep the
			// desired set authoritative while only replacing remote meta prefixes.
			return mergeTagsReplacePrefixed(existing, desired, remoteCodingMetaTagPrefixes)
		},
	})
	if err != nil {
		return err
	}
	// Persist task.md only after the memory index accepted the update, so a
	// failed Upsert cannot leave disk ahead of the task record.
	if err := os.WriteFile(taskFile, []byte(content), 0o644); err != nil {
		log.Printf("[project_search] UpdateRemoteCodingTaskMeta write task.md failed: %v", err)
	}
	flushErr := a.memoryStore.Flush()
	// ProjectIndex.IndexEntry only merge-appends tags, and store updates rebuild it
	// asynchronously. Apply the complete task tag set now so an immediate reopen
	// sees both updated SSH metadata and any added diagnosis-origin marker.
	pi.ReplacePrefixedTags(projectPath, remoteCodingMetaTagPrefixes, updatedTags)
	a.emitProjectIndexChanged(projectPath)
	// Best-effort sticky mirror for open sessions — do not cold-init hub for a
	// metadata edit when no assistant session is loaded. Drop RemoteSessionID
	// when coordinates change so reconnect uses the new host/user/port/workdir.
	if hubClient := a.hubClient(); hubClient != nil {
		if handler := hubClient.ensureIMHandler(); handler != nil {
			userID := projectSessionOwnerID(projectPath)
			handler.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
				if mem.Kind != "" && mem.Kind != "remote" {
					return
				}
				// Invalidate live SSH session only when known sticky coords change.
				if sid := strings.TrimSpace(mem.RemoteSessionID); sid != "" {
					if (mem.RemoteHost != "" && mem.RemoteHost != host) ||
						(mem.RemoteUser != "" && mem.RemoteUser != user) ||
						(mem.RemotePort > 0 && mem.RemotePort != sshPort) ||
						(mem.RemoteWorkDir != "" && mem.RemoteWorkDir != remoteWorkDir) {
						mem.RemoteSessionID = ""
					}
				}
				mem.Kind = "remote"
				mem.RemoteHost = host
				mem.RemoteUser = user
				mem.RemotePort = sshPort
				mem.RemoteWorkDir = remoteWorkDir
				mem.RemoteProjectDir = remoteWorkDir
			})
		}
	}
	return flushErr
}

// TestRemoteSSHConnection verifies SSH credentials and that workDir exists on the host.
// Password is used only for this call and is not persisted.
// Returns a short success message or an error.
func (a *App) TestRemoteSSHConnection(sshHost, sshUser, sshPassword, workDir string, sshPort int) (string, error) {
	if a == nil {
		return "", fmt.Errorf("app unavailable")
	}
	host := normalizeSSHHostInput(sshHost)
	user := sanitizeTaskMetadataTagValue(sshUser)
	password := strings.TrimSpace(sshPassword)
	remoteWorkDir := sanitizeTaskMetadataTagValue(workDir)
	if host == "" || user == "" || password == "" {
		return "", fmt.Errorf("主机、用户名和密码均为必填")
	}
	if sshPort <= 0 || sshPort >= 65536 {
		sshPort = 22
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return "", fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return "", fmt.Errorf("message handler unavailable")
	}
	if handler.ensureSSHManager() == nil {
		return "", fmt.Errorf("SSH 会话管理器不可用")
	}
	sessionID, failReason := handler.findOrCreateSSHSessionWithAuth(user, host, sshPort, password, "", "")
	if sessionID == "" {
		return "", errors.New(sshConnectFailureMessage(user, host, sshPort, failReason))
	}
	// Optional workdir existence check (non-fatal for empty workDir).
	if remoteWorkDir != "" {
		cmd := fmt.Sprintf(
			`if [ -d %s ]; then echo __MACLAW_DIR_OK__; elif [ -e %s ]; then echo __MACLAW_NOT_DIR__; else echo __MACLAW_DIR_MISS__; fi`,
			remoteShellQuote(remoteWorkDir), remoteShellQuote(remoteWorkDir),
		)
		out := strings.TrimSpace(handler.sshExec(map[string]interface{}{
			"session_id":   sessionID,
			"command":      cmd,
			"wait_seconds": float64(15),
		}))
		if strings.Contains(out, "__MACLAW_DIR_MISS__") {
			return "", fmt.Errorf("SSH 已连通，但工作目录不存在: %s", remoteWorkDir)
		}
		if strings.Contains(out, "__MACLAW_NOT_DIR__") {
			return "", fmt.Errorf("SSH 已连通，但路径不是目录: %s", remoteWorkDir)
		}
		if !strings.Contains(out, "__MACLAW_DIR_OK__") {
			// Soft-warn: connection works but dir check inconclusive.
			return fmt.Sprintf("SSH 已连通 %s@%s:%d（工作目录检查未确认）", user, host, sshPort), nil
		}
	}
	return fmt.Sprintf("SSH 连接成功：%s@%s:%d", user, host, sshPort), nil
}

// normalizeRemoteWorkDirKey normalizes remote workdirs for equality checks.
func normalizeRemoteWorkDirKey(workDir string) string {
	workDir = sanitizeTaskMetadataTagValue(workDir)
	if workDir == "" {
		return ""
	}
	// Remote workdirs are POSIX paths. Normalize redundant separators and dot
	// segments so /srv/app, /srv//app/, and /srv/app/./ cannot create separate
	// task records for one remote project. Keep relative paths intact rather
	// than applying filepath.Clean, which would use the desktop OS semantics.
	if strings.HasPrefix(workDir, "/") {
		workDir = path.Clean(workDir)
		if workDir == "." {
			return "/"
		}
		return workDir
	}
	// A legacy Windows-style remote path is normalized conservatively: only
	// trailing separators are irrelevant to the task identity.
	workDir = strings.TrimRight(workDir, "/\\")
	return workDir
}

// FindRemoteCodingTaskByMeta returns the most recent active remote_coding_dev
// task whose non-secret SSH tags match host+user+workdir. Port is ignored for
// matching so reconnects after port changes still merge. Empty result if none.
func (a *App) FindRemoteCodingTaskByMeta(sshHost, sshUser, workDir string) ProjectSearchResult {
	if a == nil {
		return ProjectSearchResult{}
	}
	host := normalizeSSHHostInput(sshHost)
	user := sanitizeTaskMetadataTagValue(sshUser)
	wantWD := normalizeRemoteWorkDirKey(workDir)
	if host == "" || user == "" || wantWD == "" {
		return ProjectSearchResult{}
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ProjectSearchResult{}
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ProjectSearchResult{}
	}
	// Hidden and archived records are closed tasks. In particular, older builds
	// implemented Remove as HideTask, so ignoring those records lets a shortcut
	// start a fresh task instead of reopening a closed one.
	// NOTE: the predicate runs under the index read lock, so it must not call
	// pi.IsHidden/IsArchived (a pending writer would deadlock the nested
	// RLock). Filter visibility after the locked scan instead.
	records := pi.ListAllMatching(func(rec memory.ProjectRecord) bool {
		return projectRecordHasTagLike(rec.Tags, taskRemoteCodingDevTag) &&
			remoteCodingMetaMatchesTags(rec.Tags, host, user, wantWD)
	})
	for _, rec := range records {
		if pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) {
			continue
		}
		return a.projectRecordToSearchResult(pi, rec)
	}
	return ProjectSearchResult{}
}

func remoteCodingMetaMatchesTags(tags []string, wantHost, wantUser, wantWorkDir string) bool {
	var host, user, workDir string
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		switch {
		case strings.HasPrefix(tag, taskRemoteHostTagPrefix):
			host = strings.TrimSpace(strings.TrimPrefix(tag, taskRemoteHostTagPrefix))
		case strings.HasPrefix(tag, taskRemoteUserTagPrefix):
			user = strings.TrimSpace(strings.TrimPrefix(tag, taskRemoteUserTagPrefix))
		case strings.HasPrefix(tag, taskRemoteWorkDirTagPrefix):
			workDir = strings.TrimSpace(strings.TrimPrefix(tag, taskRemoteWorkDirTagPrefix))
		}
	}
	return strings.EqualFold(normalizeSSHHostInput(host), wantHost) &&
		// SSH usernames are case-sensitive on Unix-like servers. Treating them
		// case-insensitively can merge distinct accounts with different project
		// permissions into one task/tab.
		sanitizeTaskMetadataTagValue(user) == wantUser &&
		normalizeRemoteWorkDirKey(workDir) == wantWorkDir
}

// projectRecordHasTagLike reports whether tags contain exact tag (trimmed).
func projectRecordHasTagLike(tags []string, want string) bool {
	want = strings.TrimSpace(want)
	for _, tag := range tags {
		if strings.TrimSpace(tag) == want {
			return true
		}
	}
	return false
}

// CreateRemoteCodingTask creates a remote-coding task record with non-sensitive
// SSH metadata tags (host/user/port/workdir). The password is never persisted;
// call PrepareRemoteCodingEnvironment to connect and arm one-shot execution.
// Note: keep this signature fixed-arity — Wails cannot bind variadic methods.
func (a *App) CreateRemoteCodingTask(name, sshHost, sshUser, workDir string, sshPort int) ProjectSearchResult {
	return a.createRemoteCodingTaskWithTags(name, sshHost, sshUser, workDir, sshPort)
}

// CreateRemoteOpsDiagnosisTask creates the same SSH-backed task record as
// remote coding, while retaining its incident-diagnosis origin for auditing.
func (a *App) CreateRemoteOpsDiagnosisTask(name, sshHost, sshUser, workDir string, sshPort int) ProjectSearchResult {
	return a.createRemoteCodingTaskWithTags(name, sshHost, sshUser, workDir, sshPort, taskSourceRemoteOpsDiagnosisTag)
}

// findOrCreateRemoteCodingTask returns one task record per SSH target. The
// caller must hold remoteCodingTaskMu. The boolean reports whether the record
// was reused, which keeps protocol clients from doing an unlocked preflight
// lookup just to produce UI feedback.
func (a *App) findOrCreateRemoteCodingTask(name, sshHost, sshUser, workDir string, sshPort int, extraTags ...string) (ProjectSearchResult, bool) {
	return a.findOrCreateRemoteCodingTaskKeepingName(name, sshHost, sshUser, workDir, sshPort, false, extraTags...)
}

// findOrCreateRemoteCodingTaskKeepingName is findOrCreateRemoteCodingTask.
// keepExplicit retains a short user-typed title such as "继续". The caller
// must hold remoteCodingTaskMu.
func (a *App) findOrCreateRemoteCodingTaskKeepingName(name, sshHost, sshUser, workDir string, sshPort int, keepExplicit bool, extraTags ...string) (ProjectSearchResult, bool) {
	taskName := taskNameForCreate(name, keepExplicit)
	if taskName == "" {
		return ProjectSearchResult{}, false
	}
	host := normalizeSSHHostInput(sshHost)
	user := sanitizeTaskMetadataTagValue(sshUser)
	remoteWorkDir := sanitizeTaskMetadataTagValue(workDir)
	if host == "" || user == "" || remoteWorkDir == "" {
		return ProjectSearchResult{}, false
	}
	if sshPort <= 0 || sshPort >= 65536 {
		sshPort = 22
	}

	if existing := a.FindRemoteCodingTaskByMeta(host, user, remoteWorkDir); strings.TrimSpace(existing.ProjectPath) != "" {
		if err := a.updateRemoteCodingTaskMeta(existing.ProjectPath, host, user, remoteWorkDir, sshPort, extraTags...); err != nil {
			log.Printf("[remote-coding-task] refresh existing task metadata failed project=%s: %v", existing.ProjectPath, err)
		}
		return existing, true
	}

	tags := []string{
		taskManagementTag,
		taskUserCreatedTag,
		taskRemoteCodingDevTag,
	}
	tags = append(tags, buildRemoteCodingMetaTags(host, user, remoteWorkDir, sshPort)...)
	for _, t := range extraTags {
		t = strings.TrimSpace(t)
		if t != "" {
			tags = append(tags, t)
		}
	}
	return a.createTaskRecordWithWorkingDir(taskName, "", tags, "", false), false
}

// reconcileRemoteCodingTask keeps a workflow's preferred task when it can be
// safely retargeted, but always favors a task that already owns the requested
// SSH target. The caller must hold remoteCodingTaskMu.
func (a *App) reconcileRemoteCodingTask(preferredProjectPath, name, sshHost, sshUser, workDir string, sshPort int, extraTags ...string) (ProjectSearchResult, bool) {
	host := normalizeSSHHostInput(sshHost)
	user := sanitizeTaskMetadataTagValue(sshUser)
	remoteWorkDir := sanitizeTaskMetadataTagValue(workDir)
	if host == "" || user == "" || remoteWorkDir == "" {
		return ProjectSearchResult{}, false
	}
	if sshPort <= 0 || sshPort >= 65536 {
		sshPort = 22
	}

	// Check the destination before retargeting the preferred record. Otherwise
	// changing workflow A to an already-owned target B would leave A and B with
	// identical remote metadata.
	if target := a.FindRemoteCodingTaskByMeta(host, user, remoteWorkDir); strings.TrimSpace(target.ProjectPath) != "" {
		if err := a.updateRemoteCodingTaskMeta(target.ProjectPath, host, user, remoteWorkDir, sshPort, extraTags...); err != nil {
			log.Printf("[remote-coding-task] refresh target task metadata failed project=%s: %v", target.ProjectPath, err)
		}
		return target, true
	}

	preferredProjectPath = normalizeProjectSessionPath(preferredProjectPath)
	if preferredProjectPath != "" {
		if err := a.updateRemoteCodingTaskMeta(preferredProjectPath, host, user, remoteWorkDir, sshPort, extraTags...); err == nil {
			return ProjectSearchResult{ID: preferredProjectPath, ProjectPath: preferredProjectPath}, false
		}
	}
	return a.findOrCreateRemoteCodingTask(name, host, user, remoteWorkDir, sshPort, extraTags...)
}

// createRemoteCodingTaskWithTags is the internal variadic form; extraTags may
// include origin markers such as source:coding_workflow.
func (a *App) createRemoteCodingTaskWithTags(name, sshHost, sshUser, workDir string, sshPort int, extraTags ...string) ProjectSearchResult {
	return a.createRemoteCodingTaskWithTagsKeepingName(name, sshHost, sshUser, workDir, sshPort, false, extraTags...)
}

func (a *App) createRemoteCodingTaskWithTagsKeepingName(name, sshHost, sshUser, workDir string, sshPort int, keepExplicit bool, extraTags ...string) ProjectSearchResult {
	// Keep lookup + metadata refresh/create as one critical section. This helper
	// is shared by desktop, workflow, Hub, and virtual-repository entry points,
	// so guarding only the public Wails method would still leave duplicate paths.
	remoteCodingTaskMu.Lock()
	defer remoteCodingTaskMu.Unlock()
	task, _ := a.findOrCreateRemoteCodingTaskKeepingName(name, sshHost, sshUser, workDir, sshPort, keepExplicit, extraTags...)
	return task
}

// CreateRecentTaskWithWorkingDir creates a standalone task record with an
// optional execution working directory.
func (a *App) CreateRecentTaskWithWorkingDir(name, workingDir string) ProjectSearchResult {
	return a.CreateTaskWithMode(name, workingDir, "")
}

// PrepareLocalCodingEnvironment arms a one-shot local CodingSubAgent execution
// for the task project session. The next AI message on that project session
// runs pure-coding SubAgent execution (with source preview file events).
// executionDir is the directory tools should operate in; when empty, the
// current working directory (top-bar / task working dir) is used.
func (a *App) PrepareLocalCodingEnvironment(projectPath, executionDir string) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("project path is required")
	}
	execDir := normalizeRecentTaskWorkingDir(executionDir)
	if execDir == "" || isLocalCodingIdentityOrSandbox(projectPath, execDir) {
		execDir = a.codingWorkbenchLocalExecDirOrDesktop(projectPath)
	}
	if execDir == "" {
		return fmt.Errorf("working directory is unavailable")
	}

	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return fmt.Errorf("message handler unavailable")
	}

	userID := projectSessionOwnerID(projectPath)
	handler.pendingTemplateRemoteCoding.Delete(userID)
	handler.pendingV2SubAgentExecution.Store(userID, true)
	handler.pendingTemplateCodingProjectPath.Store(userID, execDir)
	handler.workflowAgentLoopMarker.Store(userID, true)
	// Create-task pure coding: default workspace trust (path and shell auto-allow).
	// Does not persist subagent_full_access to config.
	handler.setStickyCodingSessionPermissionMode(userID, "workspace", "local", execDir)
	// If input-box already has global full control, upgrade sticky to full.
	handler.syncStickyCodingFullAccessFromGlobal(userID, "local", execDir, a.isSubAgentFullAccessGranted())
	log.Printf("[local-coding-env] prepared project=%s execDir=%s session_full_access=true", projectPath, execDir)
	return nil
}

// PrepareRemoteCodingEnvironment connects to the remote host over SSH and arms
// a one-shot RemoteCodingSubAgent execution for the given task project path.
// The next AI assistant message on that project session will run remote coding
// with the right-hand source preview enabled (pure remote coding workbench).
// A successful non-diagnosis connect also stores the password in the OS keyring
// so the next reopen can reconnect without asking again. Diagnosis passwords
// are not stored.
func (a *App) PrepareRemoteCodingEnvironment(projectPath, sshHost, sshUser, sshPassword, workDir string, sshPort int) error {
	return a.prepareRemoteCodingEnvironment(projectPath, sshHost, sshUser, sshPassword, workDir, sshPort, "")
}

// PrepareRemoteOpsDiagnosisEnvironment connects and arms a remote incident
// investigation. The initial prompt is forced to an inquiry so a classifier
// outage cannot grant write-capable tooling or bootstrap a directory.
func (a *App) PrepareRemoteOpsDiagnosisEnvironment(projectPath, sshHost, sshUser, sshPassword, workDir string, sshPort int) error {
	return a.prepareRemoteCodingEnvironmentWithRequestKind(projectPath, sshHost, sshUser, sshPassword, workDir, sshPort, "", codingRequestInquiry)
}

func (a *App) prepareRemoteCodingEnvironment(projectPath, sshHost, sshUser, sshPassword, workDir string, sshPort int, hostKeyFingerprint string) error {
	return a.prepareRemoteCodingEnvironmentWithRequestKind(projectPath, sshHost, sshUser, sshPassword, workDir, sshPort, hostKeyFingerprint, "")
}

func (a *App) prepareRemoteCodingEnvironmentWithRequestKind(projectPath, sshHost, sshUser, sshPassword, workDir string, sshPort int, hostKeyFingerprint string, requestKind codingRequestKind) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("project path is required")
	}
	host := normalizeSSHHostInput(sshHost)
	user := sanitizeTaskMetadataTagValue(sshUser)
	password := strings.TrimSpace(sshPassword)
	remoteWorkDir := sanitizeTaskMetadataTagValue(workDir)
	if host == "" || user == "" || password == "" || remoteWorkDir == "" {
		return fmt.Errorf("主机、用户名、密码和远程工作目录均为必填")
	}
	if sshPort <= 0 || sshPort >= 65536 {
		sshPort = 22
	}

	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return fmt.Errorf("message handler unavailable")
	}
	if handler.ensureSSHManager() == nil {
		return fmt.Errorf("SSH 会话管理器不可用")
	}

	sessionID, failReason := handler.findOrCreateSSHSessionWithPinnedAuth(user, host, sshPort, password, "", "", strings.TrimSpace(hostKeyFingerprint))
	if sessionID == "" {
		return errors.New(sshConnectFailureMessage(user, host, sshPort, failReason))
	}

	userID := projectSessionOwnerID(projectPath)
	handler.pendingTemplateCodingProjectPath.Delete(userID)
	handler.pendingV2SubAgentExecution.Store(userID, true)
	handler.pendingTemplateRemoteCoding.Store(userID, remoteCodingTemplateContext{
		SessionID:           sessionID,
		WorkDir:             remoteWorkDir,
		ProjectDir:          remoteWorkDir,
		RequestKind:         requestKind,
		Maintenance:         requestKind == codingRequestInquiry,
		ForceInitialInquiry: requestKind == codingRequestInquiry,
	})
	handler.workflowAgentLoopMarker.Store(userID, true)
	// Same default workspace posture as local pure coding.
	handler.setStickyCodingSessionPermissionMode(userID, "workspace", "remote", remoteWorkDir)
	handler.syncStickyCodingFullAccessFromGlobal(userID, "remote", remoteWorkDir, a.isSubAgentFullAccessGranted())
	handler.bindStickyRemoteCodingContext(userID, remoteCodingTemplateContext{
		SessionID:   sessionID,
		WorkDir:     remoteWorkDir,
		ProjectDir:  remoteWorkDir,
		RequestKind: requestKind,
		Maintenance: requestKind == codingRequestInquiry,
	}, host, user, sshPort)
	// Remember the password that just authenticated. Diagnosis stays explicit.
	// A keyring failure must not undo a live SSH session.
	if shouldRememberRemoteSSHPassword(requestKind) {
		if err := rememberRemoteSSHPassword(host, user, password, sshPort); err != nil {
			log.Printf("[remote-coding-env] remember ssh password failed host=%s user=%s: %v", host, user, err)
		}
	}
	log.Printf("[remote-coding-env] prepared project=%s session=%s host=%s@%s:%d workdir=%s session_full_access=true", projectPath, sessionID, user, host, sshPort, remoteWorkDir)
	return nil
}

// CodingWorkbenchStatus describes pure-coding workbench arm/reconnect state for a task tab.
type CodingWorkbenchStatus struct {
	Kind                  string `json:"kind"` // "local" | "remote" | ""
	Armed                 bool   `json:"armed"`
	NeedsReconnect        bool   `json:"needs_reconnect"`
	TurnCount             int    `json:"turn_count"`
	SessionFullAccess     bool   `json:"session_full_access"`
	SessionHighRiskAccess bool   `json:"session_high_risk_access"`
	// PermissionMode is the effective input tier: request, workspace, or full.
	// The command-grant hint needs it from the same snapshot as SessionHighRiskAccess.
	PermissionMode string `json:"permission_mode"`
	SessionPlan    string `json:"session_plan,omitempty"`
	// ExecutionPlan is the latest multi-step auto plan (markdown T1/T2…).
	ExecutionPlan string `json:"execution_plan,omitempty"`
	// RequirementRestatement is the host-owned paraphrase of the current ask.
	RequirementRestatement string `json:"requirement_restatement,omitempty"`
	// PlanMode: auto | approve | off
	PlanMode string `json:"plan_mode,omitempty"`
	// PendingApproval is true when a multi-step plan awaits /plan approve.
	PendingApproval bool `json:"pending_approval,omitempty"`
	// PlanDialogue is true while the coding agent is still shaping a plan
	// with the user and must not change files.
	PlanDialogue bool `json:"plan_dialogue,omitempty"`
	// StepStatuses is live Todo status for the active plan.
	StepStatuses []codingWorkbenchStepStatus `json:"step_statuses,omitempty"`
	// ExecutionStatus and Stop are the same projection MCP get_task returns.
	ExecutionStatus string       `json:"execution_status,omitempty"`
	Stop            *mcpStopView `json:"stop,omitempty"`
	// StepsRevision matches the live event's steps_revision. A status read
	// that started from an older snapshot must not repaint the gate.
	StepsRevision int64 `json:"steps_revision,omitempty"`
	// ProjectInstructions sources (AGENTS.md etc.).
	ProjectInstructionSources []string `json:"project_instruction_sources,omitempty"`
	// CheckpointLabel is the last saved checkpoint name.
	CheckpointLabel string `json:"checkpoint_label,omitempty"`
	// Session token/cost observability.
	SessionInputTokens   int     `json:"session_input_tokens,omitempty"`
	SessionOutputTokens  int     `json:"session_output_tokens,omitempty"`
	SessionEstCostRMB    float64 `json:"session_est_cost_rmb,omitempty"`
	LastTurnInputTokens  int     `json:"last_turn_input_tokens,omitempty"`
	LastTurnOutputTokens int     `json:"last_turn_output_tokens,omitempty"`
	LastTurnEstCostRMB   float64 `json:"last_turn_est_cost_rmb,omitempty"`
	// ReviewEntries are the latest review-ledger cards for the UI (§14.6);
	// unresolved issues carry unresolved=true and render as 未处理.
	ReviewEntries []codingReviewCardView `json:"review_entries,omitempty"`
	// ReviewSummary is the ledger-derived metrics incl. provider token/cost
	// totals split by reviewer role (§14.8).
	ReviewSummary *codingagent.ReviewLedgerSummary `json:"review_summary,omitempty"`
	// ContextUsedTokens is the live context-window fill: the last request's
	// input size. 0 means no prompt has been recorded; the session input
	// total is a lifetime sum and is not a fill level.
	ContextUsedTokens int `json:"context_used_tokens,omitempty"`
	// ContextMaxTokens is the resolved context-window cap for the session's
	// effective coding model (route/task context_length first, then the
	// provider model's effective window). 0 means unknown.
	ContextMaxTokens int `json:"context_max_tokens,omitempty"`
	// BackgroundVerify holds last async /bg test result summary.
	BackgroundVerify string `json:"background_verify,omitempty"`
	// WorktreeMode: auto | always | off
	WorktreeMode string `json:"worktree_mode,omitempty"`
	// WorktreeNotes recent isolation/merge lines.
	WorktreeNotes []string `json:"worktree_notes,omitempty"`
	// ConflictCount is number of kept isolation trees after failed merges.
	ConflictCount int `json:"conflict_count,omitempty"`
	// Conflicts brief list for UI (id + step + path).
	Conflicts []codingWorkbenchConflict `json:"conflicts,omitempty"`
	// ConflictActiveID / ConflictSelected / ConflictFocusFile restore conflict panel UI.
	ConflictActiveID  string   `json:"conflict_active_id,omitempty"`
	ConflictSelected  []string `json:"conflict_selected,omitempty"`
	ConflictFocusFile string   `json:"conflict_focus_file,omitempty"`
	// ConflictLog recent adopt/keep/base/discard lines for UI/slash.
	ConflictLog []string `json:"conflict_log,omitempty"`
	// Last model route for pure-coding observability.
	RouteModel  string `json:"route_model,omitempty"`
	RouteSource string `json:"route_source,omitempty"`
	RouteTask   string `json:"route_task,omitempty"`
	RouteReason string `json:"route_reason,omitempty"`
	// RoutePref: auto | primary | reasoning | vision
	RoutePref string `json:"route_pref,omitempty"`
	// RouteCapabilities maps each route pref to ModelRouter availability / model.
	RouteCapabilities []codingRouteCapability `json:"route_capabilities,omitempty"`
	// CheckpointFiles are paths recorded at the last checkpoint (for UI).
	CheckpointFiles []string `json:"checkpoint_files,omitempty"`
	// CheckpointSnapshots is count of restorable file content snapshots.
	CheckpointSnapshots int `json:"checkpoint_snapshots,omitempty"`
	// CheckpointHistory is current + prior checkpoints (current first).
	CheckpointHistory []codingCheckpointListEntry `json:"checkpoint_history,omitempty"`
	// HooksActive is true when .maclaw/hooks.json defines at least one command.
	HooksActive bool `json:"hooks_active,omitempty"`
	// HooksPhases lists lifecycle phases that have commands (pre_step, post_turn, …).
	HooksPhases []string `json:"hooks_phases,omitempty"`
	// HooksCommandCount is total non-empty hook commands across phases.
	HooksCommandCount int `json:"hooks_command_count,omitempty"`
	// HooksFailOnError mirrors hooks.json fail_on_error.
	HooksFailOnError bool   `json:"hooks_fail_on_error,omitempty"`
	LastSummary      string `json:"last_summary,omitempty"`
	RemoteHost       string `json:"remote_host,omitempty"`
	RemoteUser       string `json:"remote_user,omitempty"`
	RemotePort       int    `json:"remote_port,omitempty"`
	RemoteWorkDir    string `json:"remote_work_dir,omitempty"`
	// RemoteSafety is retained by the task's durable origin tag so reconnects
	// preserve the incident diagnosis's evidence-only first turn.
	RemoteSafety    string `json:"remote_safety,omitempty"`
	RemoteSessionID string `json:"remote_session_id,omitempty"`
	Message         string `json:"message,omitempty"`
}

func (a *App) remoteCodingMetaFromTaskTags(projectPath string) (host, user, workDir string, port int) {
	// Do not cold-init the memory store here: status/reconnect prefill can call
	// this on every tab focus. Callers that need index tags (Ensure) already
	// ensure the store before classification.
	if a == nil || a.memoryStore == nil {
		return "", "", "", 0
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return "", "", "", 0
	}
	rec := pi.Get(projectPath)
	if rec == nil {
		return "", "", "", 0
	}
	port = 22
	for _, tag := range rec.Tags {
		tag = strings.TrimSpace(tag)
		switch {
		case strings.HasPrefix(tag, taskRemoteHostTagPrefix):
			host = strings.TrimSpace(strings.TrimPrefix(tag, taskRemoteHostTagPrefix))
		case strings.HasPrefix(tag, taskRemoteUserTagPrefix):
			user = strings.TrimSpace(strings.TrimPrefix(tag, taskRemoteUserTagPrefix))
		case strings.HasPrefix(tag, taskRemoteWorkDirTagPrefix):
			// workdir tags are sanitized (colons→_); store best-effort display value.
			workDir = strings.TrimSpace(strings.TrimPrefix(tag, taskRemoteWorkDirTagPrefix))
		case strings.HasPrefix(tag, taskRemotePortTagPrefix):
			if p, err := strconv.Atoi(strings.TrimPrefix(tag, taskRemotePortTagPrefix)); err == nil && p > 0 && p < 65536 {
				port = p
			}
		}
	}
	return host, user, workDir, port
}

func (a *App) codingWorkbenchStatusFromHandler(projectPath string, handler *IMMessageHandler) CodingWorkbenchStatus {
	st := CodingWorkbenchStatus{}
	if handler == nil {
		st.Message = "message handler unavailable"
		return st
	}
	userID := projectSessionOwnerID(projectPath)
	// Read live in-memory sticky only. Do NOT force-flush debounced step-status
	// writes on every status poll — that defeats coalescing during multi-step runs.
	// Durability is covered by the 450ms debounce timer and shutdown flush.
	mem := handler.getStickyCodingWorkbenchMemory(userID)
	st.Kind = strings.TrimSpace(mem.Kind)
	st.TurnCount = mem.TurnCount
	st.SessionFullAccess = mem.SessionFullAccess
	st.SessionHighRiskAccess = mem.SessionHighRiskAccess
	globalFull := handler.app != nil && handler.app.isSubAgentFullAccessGranted()
	st.PermissionMode = handler.codingWorkbenchPermissionMode(userID, globalFull)
	st.SessionPlan = strings.TrimSpace(mem.SessionPlan)
	st.ExecutionPlan = strings.TrimSpace(mem.ExecutionPlan)
	st.RequirementRestatement = strings.TrimSpace(mem.RequirementRestatement)
	st.PlanMode = normalizeCodingPlanMode(mem.PlanMode)
	st.PendingApproval = handler.codingPlanHasPendingApproval(userID, mem)
	st.PlanDialogue = mem.PlanDialogue
	if len(mem.StepStatuses) > 0 {
		// Project notes at the exit boundary, like the live event does: a legacy
		// row must not hand the checklist a report body.
		st.StepStatuses = codingDisplayedRoundSteps(codingWorkbenchStepsSnapshot(mem.StepStatuses), mem.DisplayedStepRound)
		st.ExecutionStatus, st.Stop = mcpExecutionFromWorkbench(st.StepStatuses)
	}
	st.StepsRevision = mem.StepsEmitSeq
	if len(mem.ProjectInstructionSources) > 0 {
		st.ProjectInstructionSources = append([]string(nil), mem.ProjectInstructionSources...)
	}
	st.CheckpointLabel = strings.TrimSpace(mem.CheckpointLabel)
	st.SessionInputTokens = mem.SessionInputTokens
	st.SessionOutputTokens = mem.SessionOutputTokens
	st.SessionEstCostRMB = mem.SessionEstCostRMB
	st.LastTurnInputTokens = mem.LastTurnInputTokens
	st.LastTurnOutputTokens = mem.LastTurnOutputTokens
	st.LastTurnEstCostRMB = mem.LastTurnEstCostRMB
	if entries := decodeCodingReviewLedger(mem.ReviewLedgerJSON); len(entries) > 0 {
		st.ReviewEntries = buildCodingReviewCards(entries, 5)
		summary := codingagent.SummarizeReviewLedger(entries)
		st.ReviewSummary = &summary
	}
	// Context usage is one request's prompt size. The session input total is a
	// lifetime sum and must not stand in: after a restore with no live prompt
	// it paints "used" far above the window (BR-20261122-4FFF37BF12F7).
	st.ContextUsedTokens = mem.LastTurnInputTokens
	if st.ContextUsedTokens < 0 {
		st.ContextUsedTokens = 0
	}
	st.ContextMaxTokens = handler.codingContextWindowTokens(userID)
	st.BackgroundVerify = strings.TrimSpace(mem.BackgroundVerifySummary)
	st.WorktreeMode = normalizeCodingWorktreeMode(mem.WorktreeMode)
	if len(mem.WorktreeNotes) > 0 {
		st.WorktreeNotes = append([]string(nil), mem.WorktreeNotes...)
	}
	// Drop local conflict records whose worktree dirs vanished (cheap Stat).
	// Throttled: status polls often; Ensure/List still force full prune.
	// Remote isolate probe is deferred to Ensure / List (needs live SSH).
	if len(mem.WorktreeConflicts) > 0 {
		if n := handler.pruneDeadStickyCodingConflictsThrottled(userID, false, stickyConflictPruneStatusInterval); n > 0 {
			mem = handler.getStickyCodingWorkbenchMemory(userID)
		}
	}
	if n := len(mem.WorktreeConflicts); n > 0 {
		st.ConflictCount = n
		st.Conflicts = append([]codingWorkbenchConflict(nil), mem.WorktreeConflicts...)
	}
	st.ConflictActiveID = strings.TrimSpace(mem.ConflictActiveID)
	if len(mem.ConflictSelected) > 0 {
		st.ConflictSelected = append([]string(nil), mem.ConflictSelected...)
	}
	st.ConflictFocusFile = strings.TrimSpace(mem.ConflictFocusFile)
	if len(mem.ConflictLog) > 0 {
		st.ConflictLog = append([]string(nil), mem.ConflictLog...)
	}
	// Drop stale active id if conflict list no longer contains it (response + sticky).
	if st.ConflictActiveID != "" {
		found := false
		for _, c := range st.Conflicts {
			if c.ID == st.ConflictActiveID {
				found = true
				break
			}
		}
		if !found {
			st.ConflictActiveID = ""
			st.ConflictSelected = nil
			st.ConflictFocusFile = ""
			handler.setStickyCodingConflictUIState(userID, "", "", nil)
		} else if len(st.ConflictSelected) > 0 {
			// Filter multi-select to paths still present on the active conflict.
			var remain []string
			for _, c := range st.Conflicts {
				if c.ID == st.ConflictActiveID {
					remain = c.Files
					break
				}
			}
			if len(remain) > 0 {
				keep := map[string]struct{}{}
				for _, f := range remain {
					keep[filepath.ToSlash(strings.TrimSpace(f))] = struct{}{}
				}
				filtered := st.ConflictSelected[:0]
				for _, s := range st.ConflictSelected {
					if _, ok := keep[s]; ok {
						filtered = append(filtered, s)
					}
				}
				if len(filtered) != len(st.ConflictSelected) {
					st.ConflictSelected = append([]string(nil), filtered...)
					handler.setStickyCodingConflictUIState(userID, st.ConflictActiveID, st.ConflictFocusFile, st.ConflictSelected)
				}
			}
		}
	}
	st.RouteModel = strings.TrimSpace(mem.LastRouteModel)
	st.RouteSource = strings.TrimSpace(mem.LastRouteSource)
	st.RouteTask = strings.TrimSpace(mem.LastRouteTask)
	st.RouteReason = strings.TrimSpace(mem.LastRouteReason)
	st.RoutePref = normalizeCodingRoutePref(mem.RoutePref)
	if caps := handler.codingRouteCapabilities(userID); len(caps) > 0 {
		st.RouteCapabilities = caps
	}
	// Checkpoint list from the same sticky snapshot already loaded (one parse).
	if cur, hasCur, histRaw := stickyCodingCheckpointsFromMem(mem); hasCur || len(histRaw) > 0 {
		var hist []codingCheckpointListEntry
		if hasCur {
			hist = append(hist, codingCheckpointToListEntry(cur, true))
			if st.CheckpointLabel == "" {
				st.CheckpointLabel = cur.Label
			}
			if len(cur.Files) > 0 {
				st.CheckpointFiles = append([]string(nil), cur.Files...)
			}
			st.CheckpointSnapshots = codingCheckpointSnapshotCount(cur)
		}
		for i := len(histRaw) - 1; i >= 0; i-- {
			hist = append(hist, codingCheckpointToListEntry(histRaw[i], false))
		}
		st.CheckpointHistory = hist
	}
	// Project-local lifecycle hooks (.maclaw/hooks.json) — single load + one summary pass.
	hooks := loadCodingWorkbenchHooks(projectPath)
	if phases, n := codingWorkbenchHooksSummary(hooks); n > 0 {
		st.HooksActive = true
		st.HooksPhases = phases
		st.HooksCommandCount = n
		st.HooksFailOnError = hooks.FailOnError
	}
	st.LastSummary = strings.TrimSpace(mem.LastSummary)
	st.RemoteHost = strings.TrimSpace(mem.RemoteHost)
	st.RemoteUser = strings.TrimSpace(mem.RemoteUser)
	st.RemotePort = mem.RemotePort
	st.RemoteWorkDir = strings.TrimSpace(mem.RemoteWorkDir)
	if st.RemoteWorkDir == "" {
		st.RemoteWorkDir = strings.TrimSpace(mem.RemoteProjectDir)
	}
	st.RemoteSessionID = strings.TrimSpace(mem.RemoteSessionID)

	// Task tags are the durable pure-coding marker (history list restore).
	// When a record exists without coding tags, force Kind empty even if sticky
	// still claims local/remote (sticky pollution guard).
	// Use an already-open store only; status polls must not cold-init memory
	// (ensureMemoryStore -> LoadConfig can re-enter path-bound locks).
	if a != nil && a.memoryStore != nil {
		if pi := a.memoryStore.ProjectIndex(); pi != nil {
			if rec := pi.Get(projectPath); rec != nil {
				if projectRecordHasTag(*rec, taskSourceRemoteOpsDiagnosisTag) {
					st.RemoteSafety = "diagnosis"
				}
				switch codingModeForProjectRecord(*rec) {
				case taskRemoteCodingDevTag:
					st.Kind = "remote"
				case taskCodingDevTag:
					st.Kind = "local"
				default:
					st.Kind = ""
				}
			}
		}
	}

	// Fill non-secret remote meta from task tags when sticky is incomplete.
	if st.Kind == "remote" || st.Kind == "" {
		th, tu, tw, tp := a.remoteCodingMetaFromTaskTags(projectPath)
		if st.RemoteHost == "" {
			st.RemoteHost = th
		}
		if st.RemoteUser == "" {
			st.RemoteUser = tu
		}
		if st.RemoteWorkDir == "" {
			st.RemoteWorkDir = tw
		}
		if st.RemotePort <= 0 {
			st.RemotePort = tp
		}
	}

	switch st.Kind {
	case "remote":
		st.Armed = handler.hasPendingTemplateSubAgentExecution(userID)
		if _, ok := handler.pendingTemplateRemoteCoding.Load(userID); ok {
			st.Armed = true
		}
		sessionID := st.RemoteSessionID
		alive := sessionID != "" && handler.sshSessionAlive(sessionID)
		if !alive {
			st.Armed = false
			st.NeedsReconnect = true
			if sessionID == "" {
				st.Message = "SSH session not connected; reconnect required"
			} else {
				st.Message = "SSH session expired; reconnect required"
			}
		}
	case "local":
		st.Armed = handler.hasPendingTemplateSubAgentExecution(userID)
		if _, ok := handler.pendingTemplateCodingProjectPath.Load(userID); ok {
			st.Armed = true
		}
	}
	return st
}

// GetCodingWorkbenchStatus returns arm/reconnect state for a pure coding task without changing it.
func (a *App) GetCodingWorkbenchStatus(projectPath string) CodingWorkbenchStatus {
	st := CodingWorkbenchStatus{}
	if a == nil {
		st.Message = "app unavailable"
		return st
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		st.Message = "project path is required"
		return st
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		st.Message = "AI assistant not initialized"
		return st
	}
	handler := hubClient.ensureIMHandler()
	return a.codingWorkbenchStatusFromHandler(projectPath, handler)
}

// EnsureCodingWorkbenchArmed reloads sticky coding memory and re-arms local/remote
// SubAgent routing when the user reopens a pure coding task (after restart or
// tab close). For remote tasks, SSH session must still be alive; otherwise the
// status reports NeedsReconnect so the UI can collect a password and call
// PrepareRemoteCodingEnvironment.
func (a *App) EnsureCodingWorkbenchArmed(projectPath string) (CodingWorkbenchStatus, error) {
	st := CodingWorkbenchStatus{}
	if a == nil {
		return st, fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return st, fmt.Errorf("project path is required")
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return st, fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return st, fmt.Errorf("message handler unavailable")
	}

	userID := projectSessionOwnerID(projectPath)

	// Classification policy for history restore:
	// 1) When a project index record exists, task tags are authoritative
	//    (prevents sticky kind pollution from arming ordinary chat tasks).
	// 2) When the index misses (async flush lag), sticky kind is a soft fallback.
	kind := ""
	taskTitle := ""
	foundRecord := false
	// Port is taken only from a port tag. remoteCodingMetaFromTaskTags
	// defaults a missing tag to 22, and persisting that default would
	// overwrite a host whose real port is not 22.
	portFromTag := 0
	a.ensureMemoryStore()
	if a.memoryStore != nil {
		if pi := a.memoryStore.ProjectIndex(); pi != nil {
			if rec := pi.Get(projectPath); rec != nil {
				foundRecord = true
				taskTitle = strings.TrimSpace(rec.Name)
				switch codingModeForProjectRecord(*rec) {
				case taskRemoteCodingDevTag:
					kind = "remote"
				case taskCodingDevTag:
					kind = "local"
				}
				for _, tag := range rec.Tags {
					tag = strings.TrimSpace(tag)
					if !strings.HasPrefix(tag, taskRemotePortTagPrefix) {
						continue
					}
					if p, err := strconv.Atoi(strings.TrimPrefix(tag, taskRemotePortTagPrefix)); err == nil && p > 0 && p < 65536 {
						portFromTag = p
					}
				}
			}
		}
	}
	var mem stickyCodingWorkbenchMemory
	if !foundRecord {
		// Index missed: cold-load sticky memory as soft fallback.
		mem = handler.getStickyCodingWorkbenchMemory(userID)
		kind = strings.TrimSpace(mem.Kind)
	}

	// Not a pure coding workbench: do not arm CodingSubAgent (avoids hijacking
	// ordinary chat tasks opened from the history list). Clear any leftover
	// sticky/pending coding bindings from prior pollution or mis-classification
	// and return immediately without loading full workbench status/config.
	if kind != "local" && kind != "remote" {
		handler.clearStickyCodingEnvironment(userID)
		st.Kind = ""
		st.Armed = false
		st.NeedsReconnect = false
		st.Message = "not a pure coding workbench task"
		return st, nil
	}

	if foundRecord {
		// Pure coding task confirmed: force disk cold-load into the in-memory map.
		mem = handler.getStickyCodingWorkbenchMemory(userID)
	}

	// Compaction/restart recovery: seed session plan from last request or task
	// title when empty so multi-turn continuity still has an overall goal.
	if strings.TrimSpace(mem.SessionPlan) == "" {
		seed := strings.TrimSpace(mem.LastUserText)
		if seed == "" {
			seed = taskTitle
		}
		if seed != "" && !codingSessionContextLooksGeneric(seed) {
			handler.setStickyCodingSessionPlan(userID, seed)
			mem = handler.getStickyCodingWorkbenchMemory(userID)
		}
	}

	// Persist kind + remote meta into the live sticky record. Merge under the
	// per-user lock. Replacing the whole snapshot taken at function entry
	// clobbers a session id that PrepareRemoteCodingEnvironment just bound.
	th, tu, tw := "", "", ""
	if kind == "remote" {
		th, tu, tw, _ = a.remoteCodingMetaFromTaskTags(projectPath)
	}
	routePref := ""
	if strings.TrimSpace(mem.RoutePref) == "" {
		if cfg, err := a.LoadConfig(); err == nil {
			if raw := strings.TrimSpace(cfg.CodingRoutePref); raw != "" {
				routePref = normalizeCodingRoutePref(raw)
			}
		}
	}
	stickyDirty := mem.Kind != kind || routePref != ""
	if kind == "remote" {
		if strings.TrimSpace(mem.RemoteHost) == "" && th != "" {
			stickyDirty = true
		}
		if strings.TrimSpace(mem.RemoteUser) == "" && tu != "" {
			stickyDirty = true
		}
		if strings.TrimSpace(mem.RemoteWorkDir) == "" && tw != "" {
			stickyDirty = true
		}
		if mem.RemotePort <= 0 && portFromTag > 0 {
			stickyDirty = true
		}
	}
	if stickyDirty {
		handler.updateStickyCodingWorkbenchMemory(userID, func(live *stickyCodingWorkbenchMemory) {
			live.Kind = kind
			if kind == "remote" {
				if strings.TrimSpace(live.RemoteHost) == "" && th != "" {
					live.RemoteHost = th
				}
				if strings.TrimSpace(live.RemoteUser) == "" && tu != "" {
					live.RemoteUser = tu
				}
				if strings.TrimSpace(live.RemoteWorkDir) == "" && tw != "" {
					live.RemoteWorkDir = tw
					if strings.TrimSpace(live.RemoteProjectDir) == "" {
						live.RemoteProjectDir = tw
					}
				}
				if live.RemotePort <= 0 && portFromTag > 0 {
					live.RemotePort = portFromTag
				}
			}
			if strings.TrimSpace(live.RoutePref) == "" && routePref != "" {
				live.RoutePref = routePref
			}
		})
	}
	// Arming reads the live binding. The snapshot from function entry does
	// not include a session id stored while this call was classifying.
	mem = handler.getStickyCodingWorkbenchMemory(userID)

	switch kind {
	case "remote":
		sessionID := strings.TrimSpace(mem.RemoteSessionID)
		workDir := strings.TrimSpace(mem.RemoteWorkDir)
		projectDir := strings.TrimSpace(mem.RemoteProjectDir)
		if workDir == "" {
			workDir = projectDir
		}
		if projectDir == "" {
			projectDir = workDir
		}
		if sessionID == "" || (handler.ensureSSHManager() != nil && !handler.sshSessionAlive(sessionID)) {
			log.Printf("[coding-env] ensure armed: remote reconnect required project=%s session=%q", projectPath, sessionID)
			st = a.codingWorkbenchStatusFromHandler(projectPath, handler)
			st.Kind = "remote"
			st.Armed = false
			st.NeedsReconnect = true
			if st.Message == "" {
				st.Message = "SSH session not connected; reconnect required"
			}
			return st, nil
		}
		if workDir == "" {
			st = a.codingWorkbenchStatusFromHandler(projectPath, handler)
			st.Kind = "remote"
			st.NeedsReconnect = true
			st.Message = "remote work directory missing; reconnect required"
			return st, nil
		}
		remoteCtx := remoteCodingTemplateContext{
			SessionID:   sessionID,
			WorkDir:     workDir,
			ProjectDir:  projectDir,
			Maintenance: st.RemoteSafety == "diagnosis",
		}
		// A diagnosis task can be restored before its first turn is sent. Preserve
		// the evidence-only first-turn lock through restart/reopen; once a turn is
		// recorded, regular explicit follow-ups use normal remote coding routing.
		if st.RemoteSafety == "diagnosis" && mem.TurnCount == 0 {
			remoteCtx.ForceInitialInquiry = true
		}
		handler.rearmStickyRemoteCodingEnvironment(userID, remoteCtx)
		// Do not re-seed path trust when the user explicitly chose "请求授权".
		if !mem.SessionFullAccess && !stickyCodingPermissionIsRequest(mem.SessionPermissionMode) {
			handler.setStickyCodingSessionPermissionMode(userID, "workspace", "remote", projectDir)
		}
		// Align sticky with input-box global full control when already granted
		// (no-op when session mode is explicit request).
		handler.syncStickyCodingFullAccessFromGlobal(userID, "remote", projectDir, a.isSubAgentFullAccessGranted())
		// Drop remote isolate records whose dirs no longer exist on the host.
		// Run off the task-switch hot path in production so SSH probes cannot
		// stall switching to a remote coding task.
		if len(mem.WorktreeConflicts) > 0 {
			pruneRemoteConflicts := func() {
				if n := handler.pruneDeadStickyCodingConflicts(userID, true); n > 0 {
					log.Printf("[coding-env] ensure armed: pruned %d dead isolation conflicts project=%s", n, projectPath)
				}
			}
			if testing.Testing() {
				pruneRemoteConflicts()
			} else {
				go pruneRemoteConflicts()
			}
		}
		log.Printf("[coding-env] ensure armed remote project=%s session=%s turns=%d plan=%q",
			projectPath, sessionID, mem.TurnCount, truncateRunesV2(mem.SessionPlan, 60))
		st = a.codingWorkbenchStatusFromHandler(projectPath, handler)
		st.Kind = "remote"
		st.Armed = true
		st.NeedsReconnect = false
		return st, nil
	case "local":
		execDir := a.codingWorkbenchLocalExecDirOrDesktop(projectPath)
		handler.rearmStickyLocalCodingEnvironment(userID, execDir)
		if !mem.SessionFullAccess && !stickyCodingPermissionIsRequest(mem.SessionPermissionMode) {
			handler.setStickyCodingSessionPermissionMode(userID, "workspace", "local", execDir)
		}
		handler.syncStickyCodingFullAccessFromGlobal(userID, "local", execDir, a.isSubAgentFullAccessGranted())
		if n := handler.pruneDeadStickyCodingConflicts(userID, false); n > 0 {
			log.Printf("[coding-env] ensure armed: pruned %d dead isolation conflicts project=%s", n, projectPath)
		}
		// Re-open an existing pure-coding task: refill tabs from files a previous
		// turn created or modified. Do not walk the tree, and do not open the pane.
		mem = handler.getStickyCodingWorkbenchMemory(userID)
		stickyFiles := uniqueSortedSubAgentStrings(append(append([]string{}, mem.FilesModified...), mem.FilesCreated...))
		// Sticky-only on arm, emitted as reads. End-of-turn force-open also
		// refuses a directory scan. A history refill must not pop the pane.
		if len(stickyFiles) > 0 {
			// Route with tab projectPath (managed task dir), read files from execDir.
			// Emit asynchronously in production so reading source files from disk
			// does not delay returning the armed status during task switch.
			emitPreview := func() {
				emitCodingWorkbenchSourcePreview(
					a,
					codingWorkbenchPreviewRestoreSessionID(userID),
					execDir,
					nil,
					nil,
					stickyFiles,
					false, // allowScan: never walk the tree on tab focus
					false, // forceOpen: do not hijack an active coding-workbench session
					projectPath,
				)
			}
			if testing.Testing() {
				emitPreview()
			} else {
				go emitPreview()
			}
		}
		log.Printf("[coding-env] ensure armed local project=%s execDir=%s turns=%d plan=%q",
			projectPath, execDir, mem.TurnCount, truncateRunesV2(mem.SessionPlan, 60))
		st = a.codingWorkbenchStatusFromHandler(projectPath, handler)
		st.Kind = "local"
		st.Armed = true
		st.NeedsReconnect = false
		return st, nil
	default:
		return a.codingWorkbenchStatusFromHandler(projectPath, handler), nil
	}
}

// GetCodingWorkbenchPermission returns the effective permission tier for a pure
// coding task tab: "request" | "workspace" | "full".
func (a *App) GetCodingWorkbenchPermission(projectPath string) string {
	if a == nil {
		return "request"
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return "request"
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return "request"
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return "request"
	}
	return handler.codingWorkbenchPermissionMode(projectSessionOwnerID(projectPath), a.isSubAgentFullAccessGranted())
}

// SetCodingWorkbenchPermission sets the pure-coding permission tier for a task.
// Modes: "request" (interactive), "workspace" (session path trust), "full" (global full access).
func (a *App) SetCodingWorkbenchPermission(projectPath, mode string) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("project path is required")
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "request", "workspace", "full", "ask":
	default:
		return fmt.Errorf("unknown permission mode %q (want request|workspace|full)", mode)
	}
	if mode == "ask" {
		mode = "request"
	}

	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return fmt.Errorf("message handler unavailable")
	}
	userID := projectSessionOwnerID(projectPath)

	// Permission UI must not overwrite sticky ProjectPath (often the execution
	// workspace dir for local pure coding). Empty projectPath keeps existing value.
	switch mode {
	case "full":
		// Path + high-risk session trust (one sticky write), and persist global full-access.
		handler.setStickyCodingSessionPermissionMode(userID, "full", "", "")
		a.persistSubAgentFullAccess()
	case "workspace":
		// Path trust. Repeat workspace writes keep 以后允许; leaving 完全控制 drops it.
		if a.isSubAgentFullAccessGranted() {
			if err := a.clearSubAgentFullAccess(); err != nil {
				log.Printf("[coding-env] clear global full access failed: %v", err)
			}
		}
		handler.setStickyCodingSessionPermissionMode(userID, "workspace", "", "")
	case "request":
		if a.isSubAgentFullAccessGranted() {
			if err := a.clearSubAgentFullAccess(); err != nil {
				log.Printf("[coding-env] clear global full access failed: %v", err)
			}
		}
		// Explicit request mode so Ensure does not re-seed workspace path trust.
		handler.setStickyCodingSessionPermissionMode(userID, "request", "", "")
	}
	return nil
}

// SetCodingWorkbenchSessionPlan updates the durable multi-turn plan/goal for a
// pure coding task. Empty plan clears the stored goal.
func (a *App) SetCodingWorkbenchSessionPlan(projectPath, plan string) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("project path is required")
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return fmt.Errorf("message handler unavailable")
	}
	userID := projectSessionOwnerID(projectPath)
	handler.setStickyCodingSessionPlan(userID, plan)
	return nil
}

// GetCodingWorkbenchPlanMode returns auto | approve | off for a pure-coding task.
func (a *App) GetCodingWorkbenchPlanMode(projectPath string) string {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil || handler == nil {
		return codingPlanModeAuto
	}
	return handler.getStickyCodingPlanMode(userID)
}

// SetCodingWorkbenchPlanMode sets multi-step plan policy: auto | approve | off.
func (a *App) SetCodingWorkbenchPlanMode(projectPath, mode string) error {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return err
	}
	handler.setStickyCodingPlanMode(userID, mode)
	return nil
}

// ApproveCodingWorkbenchPlan promotes a pending multi-step plan for the next
// coding turn. Prefer sending `/plan approve` in the chat (executes immediately).
// This binding only marks the plan approved so the next message can pick it up.
func (a *App) ApproveCodingWorkbenchPlan(projectPath string) error {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return err
	}
	if _, ok := handler.promotePendingToApprovedCodingPlan(userID); !ok {
		return fmt.Errorf("no pending plan to approve")
	}
	return nil
}

// RejectCodingWorkbenchPlan clears a pending multi-step plan.
func (a *App) RejectCodingWorkbenchPlan(projectPath string) error {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return err
	}
	handler.exitCodingPlanDialogue(userID, true)
	return nil
}

// codingWorkbenchPendingPlanDTO is UI-safe pending plan payload.
type codingWorkbenchPendingPlanDTO struct {
	UserText  string `json:"user_text,omitempty"`
	Markdown  string `json:"markdown,omitempty"`
	StepCount int    `json:"step_count,omitempty"`
	CreatedAt int64  `json:"created_at,omitempty"`
}

// GetCodingWorkbenchPendingPlan returns the awaiting-approval multi-step plan.
func (a *App) GetCodingWorkbenchPendingPlan(projectPath string) (codingWorkbenchPendingPlanDTO, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return codingWorkbenchPendingPlanDTO{}, err
	}
	pending, ok := handler.loadStickyPendingCodingPlan(userID)
	if !ok {
		return codingWorkbenchPendingPlanDTO{}, fmt.Errorf("no pending plan")
	}
	return codingWorkbenchPendingPlanDTO{
		UserText:  pending.UserText,
		Markdown:  pending.Markdown,
		StepCount: len(pending.Tasks),
		CreatedAt: pending.CreatedAt,
	}, nil
}

// UpdateCodingWorkbenchPendingPlan rewrites the pending plan from edited markdown.
// Does not execute; user still needs /plan approve (or UI Approve).
func (a *App) UpdateCodingWorkbenchPendingPlan(projectPath, markdown string) (codingWorkbenchPendingPlanDTO, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return codingWorkbenchPendingPlanDTO{}, err
	}
	updated, err := handler.replaceStickyPendingCodingPlanMarkdown(userID, markdown)
	if err != nil {
		return codingWorkbenchPendingPlanDTO{}, err
	}
	return codingWorkbenchPendingPlanDTO{
		UserText:  updated.UserText,
		Markdown:  updated.Markdown,
		StepCount: len(updated.Tasks),
		CreatedAt: updated.CreatedAt,
	}, nil
}

// SaveCodingWorkbenchCheckpoint stores a pure-coding session checkpoint.
func (a *App) SaveCodingWorkbenchCheckpoint(projectPath, label string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	cp := handler.saveStickyCodingCheckpoint(userID, label)
	return cp.Label, nil
}

// RestoreCodingWorkbenchCheckpoint restores session/execution plan from the last checkpoint.
// When restoreFiles is true, also writes back snapshotted text file content.
func (a *App) RestoreCodingWorkbenchCheckpoint(projectPath string) (string, error) {
	return a.RestoreCodingWorkbenchCheckpointEx(projectPath, false)
}

// RestoreCodingWorkbenchCheckpointEx restores plan, and optionally file snapshots.
func (a *App) RestoreCodingWorkbenchCheckpointEx(projectPath string, restoreFiles bool) (string, error) {
	return a.RestoreCodingWorkbenchCheckpointByLabel(projectPath, "", restoreFiles)
}

// RestoreCodingWorkbenchCheckpointByLabel restores a named checkpoint (or current when label empty).
func (a *App) RestoreCodingWorkbenchCheckpointByLabel(projectPath, label string, restoreFiles bool) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	cp, ok := handler.restoreStickyCodingCheckpointByLabel(userID, label, false)
	if !ok {
		if strings.TrimSpace(label) != "" {
			return "", fmt.Errorf("checkpoint not found: %s", label)
		}
		return "", fmt.Errorf("no checkpoint to restore")
	}
	if !restoreFiles {
		return cp.Label, nil
	}
	restored, skipped, ferr := handler.applyCodingCheckpointFileSnapshots(userID, cp, nil)
	if ferr != nil {
		return "", fmt.Errorf("plan restored (%s); files: %w", cp.Label, ferr)
	}
	return fmt.Sprintf("%s (files restored=%d skipped=%d)", cp.Label, restored, skipped), nil
}

// ListCodingWorkbenchCheckpoints returns current + history checkpoint summaries.
func (a *App) ListCodingWorkbenchCheckpoints(projectPath string) []codingCheckpointListEntry {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return nil
	}
	return handler.listStickyCodingCheckpoints(userID)
}

// KeepMainCodingWorkbenchConflict keeps main-tree versions for selected conflict files.
// filesCSV empty means keep main for all (discard isolation).
func (a *App) KeepMainCodingWorkbenchConflict(projectPath, conflictID, filesCSV string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	var files []string
	for _, f := range strings.Split(filesCSV, ",") {
		f = strings.TrimSpace(f)
		if f != "" {
			files = append(files, f)
		}
	}
	return handler.keepMainCodingConflictFiles(userID, conflictID, files)
}

// AdoptBaseCodingWorkbenchConflict writes merge-base content for selected files onto main.
// filesCSV empty means all remaining conflict files.
func (a *App) AdoptBaseCodingWorkbenchConflict(projectPath, conflictID, filesCSV string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	var files []string
	for _, f := range strings.Split(filesCSV, ",") {
		f = strings.TrimSpace(f)
		if f != "" {
			files = append(files, f)
		}
	}
	return handler.adoptBaseCodingConflictFiles(userID, conflictID, files)
}

// codingConflictResolveCSV splits optional comma-separated paths.
func codingConflictResolveCSV(filesCSV string) []string {
	var files []string
	for _, f := range strings.Split(filesCSV, ",") {
		f = strings.TrimSpace(f)
		if f != "" {
			files = append(files, f)
		}
	}
	return files
}

// ResolveCodingWorkbenchConflict applies a batch resolve action to a conflict.
// action: "adopt" | "keep" | "base" — filesCSV empty means all remaining files.
func (a *App) ResolveCodingWorkbenchConflict(projectPath, conflictID, action, filesCSV string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	files := codingConflictResolveCSV(filesCSV)
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "adopt", "theirs":
		if len(files) == 0 {
			return handler.adoptCodingWorkbenchConflict(userID, conflictID)
		}
		return handler.adoptCodingWorkbenchConflictFiles(userID, conflictID, files)
	case "keep", "main", "ours":
		return handler.keepMainCodingConflictFiles(userID, conflictID, files)
	case "base", "adopt-base", "take-base":
		return handler.adoptBaseCodingConflictFiles(userID, conflictID, files)
	default:
		return "", fmt.Errorf("unknown resolve action %q (use adopt|keep|base)", action)
	}
}

// mapConflictPreviewSideToAction maps preview pane side → resolve action.
func mapConflictPreviewSideToAction(side string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(side)) {
	case "main", "ours", "keep":
		return "keep", nil
	case "theirs", "isolate", "worktree", "wt", "adopt":
		return "adopt", nil
	case "base", "adopt-base", "take-base":
		return "base", nil
	default:
		return "", fmt.Errorf("unknown preview side %q (use main|theirs|base)", side)
	}
}

// ApplyCodingWorkbenchConflictPreviewSide writes the previewed side for one file
// onto the main tree: main→keep, theirs→adopt, base→adopt-base.
func (a *App) ApplyCodingWorkbenchConflictPreviewSide(projectPath, conflictID, relPath, side string) (string, error) {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" {
		return "", fmt.Errorf("file path required")
	}
	action, err := mapConflictPreviewSideToAction(side)
	if err != nil {
		return "", err
	}
	return a.ResolveCodingWorkbenchConflict(projectPath, conflictID, action, relPath)
}

// WriteCodingWorkbenchConflictFileContent writes edited text to the main tree for one
// conflict path and removes it from remaining conflict files (manual merge).
func (a *App) WriteCodingWorkbenchConflictFileContent(projectPath, conflictID, relPath, content string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	return handler.writeCodingConflictFileContent(userID, conflictID, relPath, content)
}

// GetCodingWorkbenchRouteMap returns ModelRouter capability table for pure-coding UI/settings.
// projectPath may be empty — then capabilities come from the global App ModelRouter.
func (a *App) GetCodingWorkbenchRouteMap(projectPath string) []codingRouteCapability {
	if strings.TrimSpace(projectPath) != "" {
		handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
		if err == nil && handler != nil {
			return handler.codingRouteCapabilities(userID)
		}
	}
	// Settings panel / no active task: still resolve against live App router.
	h := &IMMessageHandler{app: a}
	return h.codingRouteCapabilities("")
}

// PruneCodingWorkbenchCheckpoints drops non-current checkpoint sidecars for the task user.
func (a *App) PruneCodingWorkbenchCheckpoints(projectPath string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	userN, orphanN := handler.pruneStickyCodingCheckpointSidecars(userID)
	st := collectCodingCheckpointSidecarStats(userID, "")
	if cp, ok := handler.loadStickyCodingCheckpoint(userID); ok {
		st = collectCodingCheckpointSidecarStats(userID, cp.Label)
	}
	return fmt.Sprintf("pruned user=%d orphan=%d · %s", userN, orphanN, formatCodingCheckpointSidecarStatsLine(st)), nil
}

// GetCodingWorkbenchCheckpointSidecarStats returns disk usage of checkpoint sidecars.
// projectPath may be empty for global-only stats.
func (a *App) GetCodingWorkbenchCheckpointSidecarStats(projectPath string) codingCheckpointSidecarStats {
	userID := ""
	keep := ""
	if strings.TrimSpace(projectPath) != "" {
		if handler, uid, err := a.codingWorkbenchHandlerForProject(projectPath); err == nil && handler != nil {
			userID = uid
			if cp, ok := handler.loadStickyCodingCheckpoint(userID); ok {
				keep = cp.Label
			}
		}
	}
	return collectCodingCheckpointSidecarStats(userID, keep)
}

// SetCodingWorkbenchConflictUIState remembers active conflict + multi-select for the task tab.
func (a *App) SetCodingWorkbenchConflictUIState(projectPath, activeID, focusFile, selectedCSV string) error {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return err
	}
	handler.setStickyCodingConflictUIState(userID, activeID, focusFile, codingConflictResolveCSV(selectedCSV))
	return nil
}

// GetCodingWorkbenchConflictFilePreview returns a longer content peek for one conflict file side.
// side: main | theirs | base
func (a *App) GetCodingWorkbenchConflictFilePreview(projectPath, conflictID, relPath, side string) (codingConflictFilePreview, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return codingConflictFilePreview{}, err
	}
	return handler.getCodingConflictFilePreview(userID, conflictID, relPath, side, codingConflictPreviewMaxBytes)
}

// GetCodingWorkbenchConflictFileTriple returns main/theirs/base peeks for side-by-side UI.
func (a *App) GetCodingWorkbenchConflictFileTriple(projectPath, conflictID, relPath string) (codingConflictFileTriple, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return codingConflictFileTriple{}, err
	}
	return handler.getCodingConflictFileTriple(userID, conflictID, relPath, codingConflictPreviewMaxBytes)
}

// ClearCodingWorkbenchConflictLog clears the conflict resolve audit trail.
func (a *App) ClearCodingWorkbenchConflictLog(projectPath string) error {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return err
	}
	handler.clearStickyCodingConflictLog(userID)
	return nil
}

// ExportCodingWorkbenchConflictLog exports the audit trail as markdown and folds
// a summary into worktree notes. Returns the markdown body.
func (a *App) ExportCodingWorkbenchConflictLog(projectPath string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	md, n := handler.exportStickyCodingConflictLog(userID)
	if n == 0 {
		return "", fmt.Errorf("no conflict log entries")
	}
	return md, nil
}

// OpenCodingWorkbenchConflictFile opens main or isolate-side file in the OS default app / explorer.
// side: "main" | "theirs" (default main).
func (a *App) OpenCodingWorkbenchConflictFile(projectPath, conflictID, relPath, side string) error {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return err
	}
	c, ok := handler.findStickyCodingConflict(userID, conflictID)
	if !ok {
		return fmt.Errorf("conflict not found: %s", conflictID)
	}
	relPath = filepath.ToSlash(strings.TrimSpace(strings.TrimPrefix(relPath, "./")))
	if relPath == "" || strings.Contains(relPath, "..") {
		return fmt.Errorf("invalid file path")
	}
	side = strings.ToLower(strings.TrimSpace(side))
	var root string
	switch side {
	case "theirs", "isolate", "worktree", "wt":
		root = strings.TrimSpace(c.Path)
	default:
		root = resolveConflictGitRoot(c, userID, handler)
		if root == "" {
			root = strings.TrimSpace(c.MainProject)
		}
		if root == "" {
			root = strings.TrimSpace(handler.getStickyCodingWorkbenchMemory(userID).ProjectPath)
		}
	}
	if root == "" {
		return fmt.Errorf("cannot resolve root for side %q", side)
	}
	abs := filepath.Clean(filepath.Join(root, filepath.FromSlash(relPath)))
	if !isPathInsideRoot(root, abs) {
		return fmt.Errorf("path escapes conflict root")
	}
	if _, err := os.Stat(abs); err != nil {
		return fmt.Errorf("file not found: %s", relPath)
	}
	return a.OpenFileOrShowInFolder(abs)
}

// RunCodingWorkbenchBackgroundVerify starts async /bg test for the pure-coding task.
func (a *App) RunCodingWorkbenchBackgroundVerify(projectPath string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	return handler.startCodingWorkbenchBackgroundVerify(userID, a.codingWorkbenchLocalExecDirOrDesktop(projectPath))
}

// GetCodingWorkbenchWorktreeMode returns auto | always | off.
func (a *App) GetCodingWorkbenchWorktreeMode(projectPath string) string {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil || handler == nil {
		return codingWorktreeModeAuto
	}
	return handler.getStickyCodingWorktreeMode(userID)
}

// SetCodingWorkbenchWorktreeMode sets git worktree isolation policy.
func (a *App) SetCodingWorkbenchWorktreeMode(projectPath, mode string) error {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return err
	}
	handler.setStickyCodingWorktreeMode(userID, mode)
	return nil
}

// GetCodingWorkbenchRoutePref returns auto | primary | reasoning | vision.
func (a *App) GetCodingWorkbenchRoutePref(projectPath string) string {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil || handler == nil {
		return codingRoutePrefAuto
	}
	return handler.getStickyCodingRoutePref(userID)
}

// SetCodingWorkbenchRoutePref sets pure-coding model preference.
// When CodingRoutePrefMirror is enabled in AppConfig, also updates the global
// default so new sessions inherit the last session choice.
func (a *App) SetCodingWorkbenchRoutePref(projectPath, pref string) error {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return err
	}
	pref = normalizeCodingRoutePref(pref)
	handler.setStickyCodingRoutePref(userID, pref)
	// Optional reverse sync: session → global default.
	// Avoid PatchConfigFields when unchanged (prevents extra disk + router churn).
	if cfg, lerr := a.LoadConfig(); lerr == nil && cfg.CodingRoutePrefMirror {
		if normalizeCodingRoutePref(cfg.CodingRoutePref) != pref {
			if _, perr := a.PatchConfigFields(map[string]interface{}{
				"coding_route_pref": pref,
			}); perr != nil {
				log.Printf("[coding-env] mirror route pref to config: %v", perr)
			}
		}
	}
	return nil
}

// ListCodingWorkbenchConflicts returns kept isolation conflicts for UI.
// Prunes dead local worktrees and (when SSH is live) dead remote isolates.
func (a *App) ListCodingWorkbenchConflicts(projectPath string) []codingWorkbenchConflict {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil || handler == nil {
		return nil
	}
	// probeRemote=true: drop vanished remote isolate dirs when session alive.
	_ = handler.pruneDeadStickyCodingConflicts(userID, true)
	return handler.listStickyCodingConflicts(userID)
}

// GetCodingWorkbenchConflictDiffs returns per-file main vs isolate previews.
func (a *App) GetCodingWorkbenchConflictDiffs(projectPath, conflictID string) []codingConflictFileDiff {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil || handler == nil {
		return nil
	}
	diffs, _, derr := handler.getCodingConflictFileDiffs(userID, conflictID, 30)
	if derr != nil {
		return nil
	}
	return diffs
}

// AdoptCodingWorkbenchConflict adopts all or selected files from a conflict.
// filesCSV is comma-separated relative paths; empty means all files.
func (a *App) AdoptCodingWorkbenchConflict(projectPath, conflictID, filesCSV string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	var files []string
	for _, f := range strings.Split(filesCSV, ",") {
		f = strings.TrimSpace(f)
		if f != "" {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return handler.adoptCodingWorkbenchConflict(userID, conflictID)
	}
	return handler.adoptCodingWorkbenchConflictFiles(userID, conflictID, files)
}

// DiscardCodingWorkbenchConflict drops a kept isolation conflict.
func (a *App) DiscardCodingWorkbenchConflict(projectPath, conflictID string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	return handler.discardCodingWorkbenchConflict(userID, conflictID)
}

// DiscardAllCodingWorkbenchConflicts drops every kept isolation conflict for the task.
func (a *App) DiscardAllCodingWorkbenchConflicts(projectPath string) (string, error) {
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil {
		return "", err
	}
	return handler.discardAllStickyCodingConflicts(userID)
}

// codingWorkbenchHandlerForProject returns the IM handler + session owner for a task path.
func (a *App) codingWorkbenchHandlerForProject(projectPath string) (*IMMessageHandler, string, error) {
	if a == nil {
		return nil, "", fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return nil, "", fmt.Errorf("project path is required")
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return nil, "", fmt.Errorf("AI assistant not initialized")
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return nil, "", fmt.Errorf("message handler unavailable")
	}
	return handler, projectSessionOwnerID(projectPath), nil
}

// SaveCurrentChatAsTask saves the current main assistant conversation as a
// task-management entry that can be reopened in a project tab later.
func (a *App) SaveCurrentChatAsTask(name string) ProjectSearchResult {
	taskName := normalizeRecentTaskName(name)
	if taskName == "" {
		taskName = a.SuggestCurrentTaskName()
	}
	if taskName == "" {
		taskName = "Saved task"
	}
	content := fmt.Sprintf("# %s\n\nSaved from current main assistant conversation.\nSaved at: %s", recentTaskDisplayTitle(taskName), time.Now().Format(time.RFC3339))
	workingDir := a.currentTaskManagementWorkingDir()
	created := a.createTaskRecordWithWorkingDir(taskName, content, []string{taskManagementTag, taskUserSavedTag, taskSavedConversationTag}, workingDir, false)
	if created.ProjectPath == "" {
		return created
	}
	// The default name is the first user message (SuggestCurrentTaskName); let
	// the async pass condense it when it is still a raw command.
	a.scheduleTaskTitleSummarization(created.ProjectPath, taskName)
	a.saveCurrentConversationForTask(created.ProjectPath, workingDir)
	return created
}

func (a *App) saveCurrentConversationForTask(taskProjectPath, executionProjectPath string) {
	taskProjectPath = normalizeProjectSessionPath(taskProjectPath)
	executionProjectPath = normalizeProjectSessionPath(executionProjectPath)
	if taskProjectPath == "" {
		return
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil || handler.memory == nil {
		return
	}
	sourceEntries := handler.memory.Load(desktopUserID)
	if len(sourceEntries) == 0 {
		return
	}
	handler.memory.Save(projectSessionOwnerID(taskProjectPath), sourceEntries)
	log.Printf("[project_search] SaveCurrentChatAsTask copied entries=%d task=%q execution_project=%q", len(sourceEntries), taskProjectPath, executionProjectPath)
}

// SuggestCurrentTaskName derives a short default name from the current main
// assistant conversation. The frontend lets the user edit this before saving.
func (a *App) SuggestCurrentTaskName() string {
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return "Saved task"
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil || handler.memory == nil {
		return "Saved task"
	}
	entries := handler.memory.Load(desktopUserID)
	for _, entry := range entries {
		role := strings.TrimSpace(strings.ToLower(entry.Role))
		if role != "user" {
			continue
		}
		content := stringifyProjectConversationContent(entry.Content)
		if content == "" {
			continue
		}
		return recentTaskDisplayTitle(content)
	}
	return "Saved task"
}

// ResumeTask keeps a task-management named API for callers that should not
// depend on the older project-search terminology.
func (a *App) ResumeTask(taskPath string) string {
	if id := a.lookupCloudWorkspaceIDForProject(taskPath); id != "" {
		if err := a.prepareCloudWorkspaceForResume(taskPath, id); err != nil {
			log.Printf("[cloud_workspace] ResumeTask prepare failed path=%q id=%s err=%v", taskPath, id, err)
			// A read-only share still opens. The conversation is local; the
			// files stay on the reader cache. Failing closed here is what left
			// the row click on a dialog instead of the task.
			if !a.taskOpensAsCloudReadShare(taskPath, id) && !cloudWorkspaceErrIsShareReadOnly(err) {
				return ""
			}
		}
	}
	return a.ResumeProject(taskPath)
}

// prepareCloudWorkspaceForResume mounts the workspace for a task-list open.
// Readers use the read-only cache. A writer lease denied because the share is
// read-only is recorded on the task and retried as a reader, instead of
// surfacing the denial as a dialog.
func (a *App) prepareCloudWorkspaceForResume(taskPath, workspaceID string) error {
	if a.taskOpensAsCloudReadShare(taskPath, workspaceID) {
		_, err := a.PrepareCloudWorkspaceReadOnly(workspaceID)
		return err
	}
	if _, err := a.PrepareCloudWorkspace(workspaceID); err != nil {
		if !cloudWorkspaceErrIsShareReadOnly(err) {
			return err
		}
		a.markCloudWorkspaceTaskReadShareByPath(taskPath, workspaceID)
		_, roErr := a.PrepareCloudWorkspaceReadOnly(workspaceID)
		return roErr
	}
	return nil
}

func (a *App) currentTaskManagementWorkingDir() string {
	if a == nil {
		return ""
	}
	if workflowDir := normalizeRecentTaskWorkingDir(a.GetWorkflowWorkingDir()); workflowDir != "" {
		return workflowDir
	}
	// Prefer an explicit top-bar working_directory when the user customized it.
	// If still on the system default workspace, fall back to CurrentProject so
	// Projects-list users keep a meaningful task working dir without having set
	// working_directory. Agent/workflow "项目路径" still uses EffectiveWorkingDirForOwner.
	desktopDir := normalizeRecentTaskWorkingDir(a.EffectiveDesktopWorkingDir())
	defaultWS := normalizeRecentTaskWorkingDir(corelib.WorkspaceDir())
	if desktopDir != "" && !strings.EqualFold(desktopDir, defaultWS) {
		return desktopDir
	}
	if projectPath := normalizeRecentTaskWorkingDir(a.GetCurrentProjectPath()); projectPath != "" {
		return projectPath
	}
	return desktopDir
}

// ForkRecentTask returns the independent task/session for a managed task. The
// first open creates that session; later opens of the same source return the
// same visible fork instead of creating duplicate task rows.
func (a *App) ForkRecentTask(sourceProjectPath string) ProjectSearchResult {
	started := time.Now()
	sourceProjectPath = strings.TrimSpace(sourceProjectPath)
	if sourceProjectPath == "" {
		return ProjectSearchResult{}
	}

	result := func() ProjectSearchResult {
		recentTaskForkMu.Lock()
		defer recentTaskForkMu.Unlock()
		lockStarted := time.Now()
		log.Printf("[project_search] ForkRecentTask requested source=%q", sourceProjectPath)

		a.ensureMemoryStore()
		if a.memoryStore == nil {
			log.Printf("[project_search] ForkRecentTask skipped source=%q reason=memory_store_unavailable elapsed=%s", sourceProjectPath, time.Since(started).Round(time.Millisecond))
			return ProjectSearchResult{}
		}
		if pi := a.memoryStore.ProjectIndex(); pi != nil {
			if rec := pi.Get(sourceProjectPath); rec != nil && strings.TrimSpace(rec.ProjectPath) != "" {
				sourceProjectPath = rec.ProjectPath
			}
		}
		pi := a.memoryStore.ProjectIndex()
		if pi != nil && (pi.IsHidden(sourceProjectPath) || pi.IsArchived(sourceProjectPath)) {
			log.Printf("[project_search] ForkRecentTask skipped source=%q reason=closed_task elapsed=%s", sourceProjectPath, time.Since(started).Round(time.Millisecond))
			return ProjectSearchResult{}
		}
		if pi != nil {
			if rec := pi.Get(sourceProjectPath); rec != nil && projectRecordHasTag(*rec, taskForkedTag) {
				a.ensureRecentTaskWorkspace(rec.ProjectPath, rec.Name)
				log.Printf("[project_search] ForkRecentTask reuse existing fork source=%q fork=%q reason=source_is_fork elapsed=%s", sourceProjectPath, rec.ProjectPath, time.Since(started).Round(time.Millisecond))
				return a.projectRecordToSearchResult(pi, *rec)
			}
			if existing := findVisibleForkForSource(pi, sourceProjectPath); existing != nil {
				a.ensureRecentTaskWorkspace(existing.ProjectPath, existing.Name)
				log.Printf("[project_search] ForkRecentTask reuse existing fork source=%q fork=%q elapsed=%s", sourceProjectPath, existing.ProjectPath, time.Since(started).Round(time.Millisecond))
				return a.projectRecordToSearchResult(pi, *existing)
			}
		}

		taskName := ""
		if pi != nil {
			taskName = pi.GetDisplayName(sourceProjectPath)
		}
		if taskName == "" {
			taskName = stripTaskDirTimestampSuffix(lastPathComponent(sourceProjectPath))
		}
		taskName = normalizeRecentTaskName(taskName)
		if taskName == "" {
			taskName = "Forked task"
		}

		workingDir := a.recentTaskWorkingDir(sourceProjectPath)
		content := fmt.Sprintf("# %s\n\nOpened from task management.\nSource task: %s\nFork ID: %d", taskName, sourceProjectPath, time.Now().UnixNano())
		created := a.createTaskRecordWithWorkingDir(taskName, content, []string{taskForkedTag, taskSourceTagPrefix + sourceProjectPath}, workingDir, false)
		if created.ProjectPath == "" {
			log.Printf("[project_search] ForkRecentTask create failed source=%q elapsed=%s", sourceProjectPath, time.Since(started).Round(time.Millisecond))
			return created
		}
		copyStarted := time.Now()
		func(source, target string) {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[project_search] ForkRecentTask sync copy panic source=%q fork=%q panic=%v elapsed=%s", source, target, r, time.Since(copyStarted).Round(time.Millisecond))
				}
			}()
			a.copyProjectConversation(source, target)
			log.Printf("[project_search] ForkRecentTask sync copy complete source=%q fork=%q elapsed=%s", source, target, time.Since(copyStarted).Round(time.Millisecond))
		}(sourceProjectPath, created.ProjectPath)
		a.emitProjectIndexChanged(sourceProjectPath)
		a.emitProjectIndexChanged(created.ProjectPath)
		log.Printf("[project_search] ForkRecentTask created independent fork source=%q fork=%q critical_elapsed=%s lock_elapsed=%s", sourceProjectPath, created.ProjectPath, time.Since(started).Round(time.Millisecond), time.Since(lockStarted).Round(time.Millisecond))
		return created
	}()
	return result
}

func findVisibleForkForSource(pi *memory.ProjectIndex, sourceProjectPath string) *memory.ProjectRecord {
	if pi == nil || strings.TrimSpace(sourceProjectPath) == "" {
		return nil
	}
	sourceKey := normalizeRecentTaskPathKey(sourceProjectPath)
	for _, rec := range pi.ListRecent(1000) {
		if rec.ProjectPath == sourceProjectPath {
			continue
		}
		if !projectRecordHasTag(rec, taskForkedTag) {
			continue
		}
		if pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) {
			continue
		}
		for _, tag := range rec.Tags {
			if strings.HasPrefix(tag, taskSourceTagPrefix) && normalizeRecentTaskPathKey(strings.TrimPrefix(tag, taskSourceTagPrefix)) == sourceKey {
				clone := rec
				return &clone
			}
		}
	}
	return nil
}

const recentTaskWorkingDirTagPrefix = "working_dir:"

func normalizeRecentTaskWorkingDir(workingDir string) string {
	workingDir = strings.TrimSpace(workingDir)
	if workingDir == "" {
		return ""
	}
	normalized, _, err := normalizeWorkflowProjectPath(workingDir)
	if err != nil {
		log.Printf("[project_search] invalid task working directory %q: %v", workingDir, err)
		return ""
	}
	if !filepath.IsAbs(normalized) {
		log.Printf("[project_search] invalid task working directory %q: path must be absolute", workingDir)
		return ""
	}
	return normalizeProjectSessionPath(normalized)
}

func recentTaskWorkingDirTag(workingDir string) string {
	workingDir = normalizeRecentTaskWorkingDir(workingDir)
	if workingDir == "" {
		return ""
	}
	return recentTaskWorkingDirTagPrefix + workingDir
}

func recentTaskWorkingDirFromTags(tags []string) string {
	for _, tag := range tags {
		if value := strings.TrimSpace(strings.TrimPrefix(tag, recentTaskWorkingDirTagPrefix)); value != tag {
			return normalizeRecentTaskWorkingDir(value)
		}
	}
	return ""
}

func (a *App) recentTaskWorkingDir(projectPath string) string {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return ""
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ""
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ""
	}
	rec := pi.Get(projectPath)
	if rec == nil {
		return ""
	}
	return recentTaskWorkingDirFromTags(rec.Tags)
}

// codingTaskTaggedWorkRoot is the local coding workspace stored on the task
// record. Empty until a working_dir tag exists, and never a task sandbox.
func (a *App) codingTaskTaggedWorkRoot(projectPath string) string {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" || !looksLikeManagedTaskIdentity(projectPath) {
		return ""
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ""
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ""
	}
	rec := pi.Get(projectPath)
	if rec == nil || codingModeForProjectRecord(*rec) != taskCodingDevTag {
		return ""
	}
	wd := normalizeProjectSessionPath(recentTaskWorkingDirFromTags(rec.Tags))
	if wd == "" || isLocalCodingIdentityOrSandbox(projectPath, wd) {
		return ""
	}
	return wd
}

// codingWorkbenchLocalExecDir is the live work root for a local coding tab.
//
// Path model:
//   - identity  = managed task dir (~/.maclaw/data/tasks/...) — tab, conversation, event routing
//   - work root = EffectiveWorkingDirForOwner                 — tools, preview, agent cwd
//
// These are not interchangeable. recentTaskExecutionProjectPath may fall back
// to taskDir/workspace for ordinary-task isolation; that sandbox is never the
// coding work root. The top-bar current working directory is.
func isLocalCodingIdentityOrSandbox(identity, dir string) bool {
	identity = normalizeProjectSessionPath(identity)
	dir = normalizeProjectSessionPath(dir)
	if identity == "" || dir == "" {
		return false
	}
	if dir == identity || dir == filepath.Join(identity, "workspace") {
		return true
	}
	// A managed task folder is identity, not a project. Paths under
	// …/data/tasks/<slug> (conversation, workspace/src, …) are not a work root.
	if !looksLikeManagedTaskIdentity(identity) {
		return false
	}
	rel, err := filepath.Rel(identity, dir)
	if err != nil || rel == "." {
		return err == nil
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func looksLikeManagedTaskIdentity(identity string) bool {
	n := filepath.ToSlash(strings.ToLower(normalizeProjectSessionPath(identity)))
	return strings.Contains(n, "/data/tasks/")
}

func (a *App) liveWorkingDirForCodingOwner(ownerID string) string {
	if a == nil {
		return ""
	}
	ownerID = strings.TrimSpace(ownerID)
	dir := a.EffectiveWorkingDirForOwner(ownerID)
	identity := projectPathFromSessionOwnerID(ownerID)
	if isLocalCodingIdentityOrSandbox(identity, dir) {
		// A checkout that fell back into the task folder is not a work root.
		// The directory named on the task stays that directory. Only a coding
		// task that never named one inherits the desktop directory.
		if tagged := a.codingTaskTaggedWorkRoot(identity); tagged != "" {
			dir = tagged
		} else {
			dir = a.EffectiveDesktopWorkingDir()
		}
	}
	if isLocalCodingIdentityOrSandbox(identity, dir) {
		return ""
	}
	return dir
}

func (a *App) codingWorkbenchLocalExecDir(projectPath string) string {
	if a == nil {
		return ""
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return ""
	}
	return a.liveWorkingDirForCodingOwner(projectSessionOwnerID(projectPath))
}

func (a *App) codingWorkbenchLocalExecDirOrDesktop(projectPath string) string {
	if dir := a.codingWorkbenchLocalExecDir(projectPath); dir != "" {
		return dir
	}
	if a == nil {
		return ""
	}
	dir := normalizeProjectSessionPath(a.EffectiveDesktopWorkingDir())
	if isLocalCodingIdentityOrSandbox(normalizeProjectSessionPath(projectPath), dir) {
		return ""
	}
	return dir
}

// syncCodingWorkbenchWorkingDir keeps an armed local coding session on the
// same directory the user just chose in the top-bar picker.
func (a *App) syncCodingWorkbenchWorkingDir(projectPath, newDir string) {
	if a == nil {
		return
	}
	mode, _, _ := a.projectTabIndexCodingMetadata(projectPath)
	if mode != taskCodingDevTag {
		return
	}
	newDir = normalizeProjectSessionPath(newDir)
	if newDir == "" || isLocalCodingIdentityOrSandbox(projectPath, newDir) {
		return
	}
	handler, userID, err := a.codingWorkbenchHandlerForProject(projectPath)
	if err != nil || handler == nil {
		return
	}
	if existing, ok := handler.pendingTemplateCodingProjectPath.Load(userID); ok {
		if p, _ := existing.(string); normalizeProjectSessionPath(p) == newDir {
			mem := handler.getStickyCodingWorkbenchMemory(userID)
			if mem.Kind == "local" && normalizeProjectSessionPath(mem.ProjectPath) == newDir {
				return
			}
		}
	}
	handler.rearmStickyLocalCodingEnvironment(userID, newDir)
}

// managedTaskExecutionDirForDisplay is the directory tools actually run in
// for a managed task record: the persistent working_dir tag, else the
// workspace/ sandbox beside the task metadata. Local coding workbenches keep
// their own exec-dir resolution (tagged work root or the desktop default),
// and non-managed records execute in their project path, so both return "".
func (a *App) managedTaskExecutionDirForDisplay(projectPath string) string {
	if a == nil || !a.isManagedRecentTaskWorkspacePath(projectPath) {
		return ""
	}
	if a.projectPathIsLocalCodingWorkbench(projectPath) {
		return ""
	}
	return a.recentTaskExecutionProjectPath(projectPath)
}

func (a *App) recentTaskExecutionProjectPath(projectPath string) string {
	projectPath = normalizeProjectSessionPath(projectPath)
	// Tab-local overrides are resolved by EffectiveWorkingDirForOwner. This task
	// metadata helper must never leak a directory between independent tabs.
	// Priority 1: persistent workingDir tag from memory store.
	if workingDir := a.recentTaskWorkingDir(projectPath); workingDir != "" {
		return workingDir
	}
	// Priority 3: for managed task directories, use workspace/ subdirectory
	// to isolate tool outputs from task metadata (task.md, conversation).
	// No custom working_dir here (priority 2 already returned if set).
	// Read path stays pure: the workspace dir is created at task creation and
	// on task open/resume; listing tasks must not pay per-record disk syscalls.
	if a.isManagedRecentTaskWorkspacePath(projectPath) {
		return filepath.Join(projectPath, "workspace")
	}
	return projectPath
}

func (a *App) ensureRecentTaskExecutionWorkingDir(taskProjectPath, executionProjectPath string) error {
	taskProjectPath = normalizeProjectSessionPath(taskProjectPath)
	executionProjectPath, created, err := ensureAbsoluteDirectoryPath(executionProjectPath, "task working directory")
	if err != nil {
		return err
	}
	if taskProjectPath == "" || executionProjectPath == "" || taskProjectPath == executionProjectPath {
		return nil
	}
	if created {
		log.Printf("[project_search] created task working directory task=%q working_dir=%q", taskProjectPath, executionProjectPath)
	}
	return nil
}

func projectRecordHasTag(rec memory.ProjectRecord, target string) bool {
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	for _, tag := range rec.Tags {
		if strings.TrimSpace(tag) == target {
			return true
		}
	}
	return false
}

func isTaskManagementRecord(rec memory.ProjectRecord) bool {
	if projectRecordHasTag(rec, taskForkedTag) {
		return false
	}
	if projectRecordHasTag(rec, taskManagementTag) ||
		projectRecordHasTag(rec, taskUserCreatedTag) ||
		projectRecordHasTag(rec, taskUserSavedTag) {
		return true
	}
	// Backward-compatible display for tasks the user explicitly created before
	// task-management tags existed.
	return projectRecordHasTag(rec, taskLegacyManualTag) && projectRecordHasTag(rec, taskLegacyRecentTag)
}

// recoverManagedTaskRecordsFromDisk rebuilds sidebar task rows from
// ~/.maclaw/data/tasks directories that still have task.md but are missing
// from the memory ProjectIndex. Hide/archive prefs and fork workspaces stay
// excluded. Returns the number of records written.
func (a *App) recoverManagedTaskRecordsFromDisk() int {
	if a == nil {
		return 0
	}
	// Snapshot the store once under its mutex: a data-dir switch can otherwise
	// nil the field during the slow per-directory recovery loop.
	a.memoryStoreMu.Lock()
	store := a.memoryStore
	a.memoryStoreMu.Unlock()
	if store == nil {
		return 0
	}
	pi := store.ProjectIndex()
	var restoreOnChanged func(string)
	if pi != nil {
		restoreOnChanged = pi.OnChanged
		pi.OnChanged = nil
		defer func() { pi.OnChanged = restoreOnChanged }()
	}

	tasksRoot := filepath.Join(a.GetDataDir(), "tasks")
	entries, err := os.ReadDir(tasksRoot)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("[project_search] recover managed tasks: read %s: %v", tasksRoot, err)
		}
		return 0
	}
	recovered := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		taskDir := normalizeProjectSessionPath(filepath.Join(tasksRoot, entry.Name()))
		if a.recoverOneManagedTaskFromDisk(store, pi, taskDir) {
			recovered++
		}
	}
	if recovered == 0 {
		return 0
	}
	if err := store.Flush(); err != nil {
		log.Printf("[project_search] recover managed tasks flush failed: %v", err)
	}
	a.emitProjectIndexChanged("")
	return recovered
}

func (a *App) recoverOneManagedTaskFromDisk(store *memory.Store, pi *memory.ProjectIndex, taskDir string) bool {
	if !a.isManagedRecentTaskWorkspacePath(taskDir) {
		return false
	}
	if pi != nil {
		if pi.IsHidden(taskDir) || pi.IsArchived(taskDir) {
			return false
		}
		if rec := pi.Get(taskDir); rec != nil && isTaskManagementRecord(*rec) && rec.HasOutput {
			return false
		}
	}
	taskFile := filepath.Join(taskDir, "task.md")
	contentBytes, err := os.ReadFile(taskFile)
	if err != nil {
		return false
	}
	content := string(contentBytes)
	if strings.TrimSpace(content) == "" || isRecoveredForkedTaskContent(content) {
		return false
	}
	// VS Code / ACP rows are session-cloned leftovers. Recovering them after
	// DeleteTask is what made the sidebar task reappear on every GUI restart.
	// Digital-employee chats are not local tasks; recovering their task.md
	// would put a same-named local chat back on the sidebar.
	if isAutoACPAssistantTabTask(taskDir, content) || isVEAssistantTabContent(content) {
		return false
	}
	title, extraTags := inferRecoveredTaskMetadata(taskDir, content)
	if title == "" {
		title = stripTaskDirTimestampSuffix(lastPathComponent(taskDir))
	}
	tags := append([]string{taskLegacyManualTag, taskLegacyRecentTag, taskDir}, extraTags...)
	createdAt, updatedAt := recoveredTaskTimes(content, taskFile)
	result, upsertErr := store.UpsertTaskArtifact(memory.TaskArtifactUpsertOptions{
		Title:            title,
		Content:          content,
		Tags:             tags,
		IdentityTagCount: 3,
		SourceURL:        taskFile,
		SourceType:       "manual",
		CreatedAt:        createdAt,
		UpdatedAt:        updatedAt,
		MergeExistingTags: func(existing, desired []string) []string {
			return mergeRecoveredTaskTags(existing, desired)
		},
	})
	if upsertErr != nil {
		log.Printf("[project_search] recover managed task failed project=%q err=%v", taskDir, upsertErr)
		return false
	}
	return result.Created || result.Updated
}

// repairMergedTaskIdentityEntries undoes compressor/semantic-dedup merges that
// unioned many managed task identities into one task_artifact entry. Such a
// merged entry carries dozens of task-dir tags but backs only ONE sidebar
// record, hiding every other absorbed task — and because it matches every
// managed task's identity upsert, disk recovery keeps rewriting it instead of
// recreating per-task entries. Strip the absorbed task-dir tags so each
// managed task can recover its own identity entry; the entry keeps the task
// its SourceURL points to (fallback: first managed-dir tag, matching
// inferProjectPath's first-path-tag rule).
// repairMergedTaskIdentityEntriesHook 是给测试留的口子。
//
// 它落在「判空之后、真正读库之前」那一步。换数据目录那条路（retire 旧库）
// 正好在这两步之间把 a.memoryStore 置 nil —— 原来那份代码读两遍字段，
// 第二遍拿到 nil，整个进程崩在 nil 解引用上。测试用这个口子把那一刻钉住。
var repairMergedTaskIdentityEntriesHook = func() {}

func (a *App) repairMergedTaskIdentityEntries(store *memory.Store) int {
	// store 由调用方传进来，**不从 a.memoryStore 上读**。
	//
	// 读字段是有竞态的：换数据目录那条路会把 a.memoryStore 置 nil（retire
	// 旧库），而这里原来读了两遍字段 —— 判空那遍还是非 nil，真正 List 的
	// 那遍已经被置 nil，于是 nil 解引用整个进程崩掉（guiapp/app.go 的
	// ensureMemoryStore：解锁之后、repair 之前正好是那个窗口）。
	if a == nil || store == nil {
		return 0
	}
	tasksRoot := normalizeProjectSessionPath(filepath.Join(a.GetDataDir(), "tasks"))
	if tasksRoot == "" {
		return 0
	}
	managedDirFromTag := func(tag string) string {
		p := normalizeProjectSessionPath(tag)
		if p != "" && p != tasksRoot && strings.HasPrefix(p, tasksRoot+string(filepath.Separator)) {
			return p
		}
		return ""
	}
	ownDirFromSourceURL := func(sourceURL string) string {
		p := normalizeProjectSessionPath(filepath.Dir(strings.TrimSpace(sourceURL)))
		if p != "" && p != tasksRoot && strings.HasPrefix(p, tasksRoot+string(filepath.Separator)) {
			return p
		}
		return ""
	}
	repaired := 0
	repairMergedTaskIdentityEntriesHook()
	for _, entry := range store.List(memory.CategoryTaskArtifact, "") {
		if !memory.IsDurableTaskManagementEntry(&entry) {
			continue
		}
		ownDir := ownDirFromSourceURL(entry.SourceURL)
		var managedDirs []string
		for _, tag := range entry.Tags {
			if dir := managedDirFromTag(tag); dir != "" {
				managedDirs = append(managedDirs, dir)
			}
		}
		if len(managedDirs) < 2 {
			continue
		}
		if ownDir == "" {
			ownDir = managedDirs[0]
		}
		keep := make([]string, 0, len(entry.Tags))
		for _, tag := range entry.Tags {
			if dir := managedDirFromTag(tag); dir != "" && dir != ownDir {
				continue
			}
			keep = append(keep, tag)
		}
		updated := entry
		updated.Tags = keep
		updated.UpdatedAt = time.Now()
		if err := store.UpdateEntriesByID([]memory.Entry{updated}); err != nil {
			log.Printf("[project_search] repair merged task entry %s: %v", entry.ID, err)
			continue
		}
		log.Printf("[project_search] repair merged task entry %s: kept %s, released %d absorbed task dirs", entry.ID, ownDir, len(managedDirs)-1)
		repaired++
	}
	return repaired
}

func mergeRecoveredTaskTags(existing, desired []string) []string {
	out := append([]string{}, desired...)
	seen := make(map[string]bool, len(desired)+len(existing))
	for _, tag := range out {
		seen[tag] = true
	}
	for _, tag := range existing {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] || tag == taskForkedTag {
			continue
		}
		if isRemoteCodingMetaTag(tag) || shouldKeepTaskTagOnRemoteMetaUpdate(tag) || taskGitTag(tag) {
			out = append(out, tag)
			seen[tag] = true
		}
	}
	return out
}

func isRecoveredForkedTaskContent(content string) bool {
	hasForkID := false
	hasSource := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Fork ID:") {
			hasForkID = true
		}
		if strings.HasPrefix(line, "Source task:") {
			hasSource = true
		}
		if hasForkID && hasSource {
			return true
		}
	}
	return false
}

func recoveredTaskCreatedAt(content, taskFile string) time.Time {
	created, _ := recoveredTaskTimes(content, taskFile)
	return created
}

func recoveredTaskTimes(content, taskFile string) (created, updated time.Time) {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		value, ok := strings.CutPrefix(line, "Task ID:")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || n <= 0 {
			continue
		}
		parsed := time.Unix(0, n)
		if parsed.After(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)) && parsed.Before(time.Now().Add(24*time.Hour)) {
			created = parsed
			break
		}
	}
	updated = created
	if info, err := os.Stat(taskFile); err == nil && !info.ModTime().IsZero() {
		modTime := info.ModTime()
		if created.IsZero() {
			created = modTime
		}
		if updated.IsZero() || modTime.After(updated) {
			updated = modTime
		}
	}
	return created, updated
}

func inferRecoveredTaskMetadata(taskDir, content string) (string, []string) {
	title := recoveredTaskTitle(taskDir, content)
	tags := []string{taskManagementTag, taskUserCreatedTag}
	if expertID := recoveredExpertIDFromTaskContent(content); expertID != "" {
		tags = append(tags, taskSourceExpertPrefix+expertID)
	}
	workbench := loadRecoveredCodingWorkbench(taskDir)
	workingDir := recoveredWorkingDirFromTaskContent(content)
	if workingDir == "" && workbench.kind == "local" {
		workingDir = workbench.projectPath
	}
	if tag := recentTaskWorkingDirTag(workingDir); tag != "" {
		tags = append(tags, tag)
	}
	switch recoveredCodingMode(taskDir, workbench.kind) {
	case taskRemoteCodingDevTag:
		tags = append(tags, taskRemoteCodingDevTag)
	case taskCodingDevTag:
		tags = append(tags, taskCodingDevTag)
	}
	return title, tags
}

func recoveredTaskTitle(taskDir, content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			if title := normalizeRecentTaskName(strings.TrimSpace(strings.TrimPrefix(line, "# "))); title != "" {
				return title
			}
			break
		}
	}
	name := stripTaskDirTimestampSuffix(lastPathComponent(taskDir))
	return normalizeRecentTaskName(name)
}

// stripTaskDirTimestampSuffix removes the "-<UnixNano>" suffix that task
// directories get at creation time (tasks/<slug>-<UnixNano>).
func stripTaskDirTimestampSuffix(name string) string {
	if i := strings.LastIndex(name, "-"); i > 0 {
		suffix := name[i+1:]
		if len(suffix) >= 10 && isAllDecimalDigits(suffix) {
			return name[:i]
		}
	}
	return name
}

func recoveredExpertIDFromTaskContent(content string) string {
	const marker = "working with expert:"
	lower := strings.ToLower(content)
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(content[idx+len(marker):])
	rest = strings.TrimRight(rest, ".\n\r\t ")
	if i := strings.IndexAny(rest, " \t\r\n"); i >= 0 {
		rest = rest[:i]
	}
	rest = strings.TrimSpace(rest)
	if !expertIDPattern.MatchString(rest) {
		return ""
	}
	return rest
}

func recoveredWorkingDirFromTaskContent(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, "Working directory:"); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

type recoveredCodingWorkbench struct {
	kind        string
	projectPath string
}

func loadRecoveredCodingWorkbench(taskDir string) recoveredCodingWorkbench {
	data, err := os.ReadFile(filepath.Join(taskDir, stickyCodingMemoryFileName))
	if err != nil {
		return recoveredCodingWorkbench{}
	}
	var meta struct {
		Kind        string `json:"kind"`
		ProjectPath string `json:"project_path"`
	}
	if json.Unmarshal(data, &meta) != nil {
		return recoveredCodingWorkbench{}
	}
	return recoveredCodingWorkbench{
		kind:        strings.ToLower(strings.TrimSpace(meta.Kind)),
		projectPath: strings.TrimSpace(meta.ProjectPath),
	}
}

func recoveredCodingMode(taskDir, workbenchKind string) string {
	switch workbenchKind {
	case "remote":
		return taskRemoteCodingDevTag
	case "local":
		return taskCodingDevTag
	}
	name := lastPathComponent(taskDir)
	switch {
	case strings.Contains(name, "远程编程"):
		return taskRemoteCodingDevTag
	case strings.Contains(name, "本地编程"):
		return taskCodingDevTag
	default:
		return ""
	}
}

func isAllDecimalDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func projectWorkflowProjectPathForRecord(rec memory.ProjectRecord) string {
	if !projectRecordHasTag(rec, taskForkedTag) {
		return rec.ProjectPath
	}
	for _, tag := range rec.Tags {
		if strings.HasPrefix(tag, taskSourceTagPrefix) {
			if source := strings.TrimSpace(strings.TrimPrefix(tag, taskSourceTagPrefix)); source != "" {
				return source
			}
		}
	}
	return rec.ProjectPath
}

func (a *App) activeWorkflowForRecentTaskPath(projectPath string) *ProjectWorkflowState {
	if a == nil {
		return nil
	}
	if a.memoryStore != nil {
		if pi := a.memoryStore.ProjectIndex(); pi != nil {
			if rec := pi.Get(projectPath); rec != nil {
				return a.activeWorkflowForProject(projectWorkflowProjectPathForRecord(*rec))
			}
		}
	}
	return a.activeWorkflowForProject(projectPath)
}

func (a *App) activeWorkflowForProject(projectPath string) *ProjectWorkflowState {
	return a.activeWorkflowForProjectFromCache(projectPath, nil)
}

// activeWorkflowForProjectFromCache behaves like activeWorkflowForProject but,
// when v2Cache is non-nil, resolves V2 workflow states from the preloaded map
// instead of hitting the store once per record.
func (a *App) activeWorkflowForProjectFromCache(projectPath string, v2Cache map[string]*v2.WorkflowState) *ProjectWorkflowState {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return nil
	}
	if state := a.workflowSnapshotForPath(projectPath, v2Cache); state != nil {
		return state
	}
	if executionProjectPath := a.recentTaskExecutionProjectPath(projectPath); executionProjectPath != "" && executionProjectPath != projectPath {
		return a.workflowSnapshotForExecutionPath(executionProjectPath, v2Cache)
	}
	return nil
}

// workflowSnapshotForPath loads the workflow stored for this path's own session.
func (a *App) workflowSnapshotForPath(projectPath string, v2Cache map[string]*v2.WorkflowState) *ProjectWorkflowState {
	if a == nil {
		return nil
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return nil
	}
	ownerID := projectSessionOwnerID(projectPath)
	var terminalV2 *ProjectWorkflowState
	var v2State *v2.WorkflowState
	if v2Cache != nil {
		v2State = v2Cache[ownerID]
	} else if a.workflowV2 != nil && a.workflowV2.store != nil {
		// The task list is a recent-work snapshot, so terminal V2 workflows
		// belong here too. GetActive intentionally hides them from runtime
		// routing, whereas the store keeps the latest state for this task.
		if state, err := a.workflowV2.store.Load(ownerID); err == nil {
			v2State = state
		}
	}
	if v2State != nil {
		snapshot := projectWorkflowStateFromV2(v2State)
		if v2State.Status == v2.StatusActive {
			return snapshot
		}
		terminalV2 = snapshot
	}
	if a.workflowEngine != nil {
		if state := a.workflowEngine.GetActiveWorkflow(ownerID); state != nil {
			return &ProjectWorkflowState{
				ID:            state.ID,
				Type:          string(state.Type),
				Phase:         state.CurrentPhase,
				Status:        string(state.Status),
				ProjectPath:   strings.TrimSpace(state.ProjectPath),
				PendingReview: strings.TrimSpace(state.PendingReviewPhaseID) != "",
			}
		}
	}
	return terminalV2
}

// workflowSnapshotForExecutionPath loads a workflow stored on a working
// directory. An empty project path is filled with that directory so callers
// can see where the snapshot came from.
func (a *App) workflowSnapshotForExecutionPath(executionProjectPath string, v2Cache map[string]*v2.WorkflowState) *ProjectWorkflowState {
	state := a.workflowSnapshotForPath(executionProjectPath, v2Cache)
	if state != nil && strings.TrimSpace(state.ProjectPath) == "" {
		state.ProjectPath = executionProjectPath
	}
	return state
}

// applyTaskListStatusOne gives one task row the same status the task list
// shows. Live owners are process-wide. Share counts are not: a directory
// used by two visible tasks is shared only when both rows are counted.
// Counting the opened row alone makes that directory look unique, so an idle
// get_task inherits the sibling's ledger run while the list does not.
func (a *App) applyTaskListStatusOne(result *ProjectSearchResult) {
	if a == nil || result == nil {
		return
	}
	rec, ok := a.taskRecordForStatus(result.ProjectPath)
	if !ok {
		return
	}
	shareRecords := []memory.ProjectRecord{rec}
	include := func(memory.ProjectRecord) bool { return true }
	if pi := a.taskIndexForStatus(); pi != nil && codingRuntimeRefForTaskTags(rec.Tags) != "" {
		shareRecords = pi.ListAllMatching(isTaskManagementRecord)
		include = func(row memory.ProjectRecord) bool {
			return taskListShareInclude(pi, row)
		}
	}
	source := a.collectTaskListStatusSource(shareRecords, include)
	a.applyTaskListStatusSource(result, projectWorkflowProjectPathForRecord(rec), source)
}

// taskIndexForStatus is the index SearchTasks counts shares against.
func (a *App) taskIndexForStatus() *memory.ProjectIndex {
	if a == nil || a.memoryStore == nil {
		return nil
	}
	return a.memoryStore.ProjectIndex()
}

// taskListShareInclude is the SearchTasks share filter: hidden, archived,
// sidebar-omitted, and cloud rows do not make a local directory look shared.
func taskListShareInclude(pi *memory.ProjectIndex, rec memory.ProjectRecord) bool {
	if !isTaskManagementRecord(rec) || pi == nil || pi.IsHidden(rec.ProjectPath) || pi.IsArchived(rec.ProjectPath) || omittedFromTaskSidebar(rec) {
		return false
	}
	return localCloudWorkspaceID(rec) == ""
}

// taskRecordForStatus loads the index record whose path matches (or shares a
// session with) the task row, the same lookup the list applies status to.
func (a *App) taskRecordForStatus(projectPath string) (memory.ProjectRecord, bool) {
	path := normalizeProjectSessionPath(projectPath)
	if a == nil || path == "" || a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return memory.ProjectRecord{}, false
	}
	rec := a.memoryStore.ProjectIndex().Get(path)
	if rec == nil {
		return memory.ProjectRecord{}, false
	}
	return *rec, true
}

// taskListStatusSource is one pass of the facts applyTaskListWorkflow reads.
// SearchTasks (the desktop sidebar and ListTasks) and the phone list_tasks
// entry collect it once, then apply it to every row. SearchProjects uses the
// same collector so a project search cannot grow a second status recipe.
type taskListStatusSource struct {
	v2      map[string]*v2.WorkflowState
	active  map[string]string
	updated map[string]time.Time
	shared  map[string]struct{}
	live    map[string]struct{}
	// runDone is each task's last finished foreground run; now is one clock
	// read per pass so every live row in the same list carries the same
	// "activity now" stamp. Both feed bumpTaskRowRunRecency.
	runDone map[string]time.Time
	now     time.Time
}

// collectTaskListStatusSource loads V2 snapshots, the coding ledger, shared
// working directories, and live session owners. include decides which records
// count as sharing a directory; display filtering stays with the caller.
// An empty record set skips the V2 load. The ledger read still runs, because
// a quiet refresh is what records a dead lease.
func (a *App) collectTaskListStatusSource(shareRecords []memory.ProjectRecord, include func(memory.ProjectRecord) bool) taskListStatusSource {
	if a == nil {
		return taskListStatusSource{}
	}
	var v2States map[string]*v2.WorkflowState
	if len(shareRecords) > 0 {
		v2States = a.v2WorkflowStatesByOwner()
	}
	active, updated := a.activeCodingRuntimeStatusesByRef()
	return taskListStatusSource{
		v2:      v2States,
		active:  active,
		updated: updated,
		shared:  codingRuntimeRefShareCounts(shareRecords, include),
		live:    taskListLiveOwners(),
		runDone: taskListRunDoneTimes(),
		now:     time.Now(),
	}
}

// applyTaskListStatusSource writes one row from a collected status pass.
func (a *App) applyTaskListStatusSource(result *ProjectSearchResult, workflowPath string, source taskListStatusSource) {
	a.applyTaskListWorkflow(result, workflowPath, source.v2, source.active, source.updated, source.shared, source.live)
	bumpTaskRowRunRecency(result, source.runDone, source.live, source.now)
}

// applyTaskListWorkflow attaches one task's status. The task's own snapshot
// stays with it even when its project path is the shared working directory.
// A snapshot or ledger row found only on that directory is kept for the tasks
// whose sessions are executing there.
func (a *App) applyTaskListWorkflow(result *ProjectSearchResult, workflowPath string, v2Cache map[string]*v2.WorkflowState, activeByRef map[string]string, ledgerUpdated map[string]time.Time, shared map[string]struct{}, liveOwners map[string]struct{}) {
	if a == nil || result == nil {
		return
	}
	state := a.workflowSnapshotForPath(workflowPath, v2Cache)
	if state == nil {
		if executionProjectPath := a.recentTaskExecutionProjectPath(workflowPath); executionProjectPath != "" && executionProjectPath != normalizeProjectSessionPath(workflowPath) && taskMayUseSharedDirectoryStatus(result.ProjectPath, executionProjectPath, shared, liveOwners) {
			state = a.workflowSnapshotForExecutionPath(executionProjectPath, v2Cache)
		}
	}
	result.ActiveWorkflow = state
	if runtimeState := codingLedgerStatusForTask(result.ProjectPath, result.Tags, activeByRef, ledgerUpdated, shared, liveOwners); ledgerReplacesWorkflowSnapshot(result.ActiveWorkflow, runtimeState) {
		result.ActiveWorkflow = runtimeState
	}
	// A coding workbench turn that ended without a ledger row or a V2 workflow
	// still has an outcome: the workbench memory records it. A failed turn must
	// reach the row as failed, not fall through to the has_output fallback that
	// files the task as completed. A live or waiting snapshot cannot be
	// replaced, so nothing is read for it.
	if !projectWorkflowSnapshotActive(result.ActiveWorkflow) {
		if outcome := a.stickyCodingTurnOutcomeForTask(result.ProjectPath, result.Tags); workbenchOutcomeSupersedes(outcome, result.ActiveWorkflow) {
			result.ActiveWorkflow = outcome
		}
	}
	// A dated ledger or snapshot is the outcome only while nothing newer
	// is waiting. An undated ledger still wins over a snapshot that is not
	// live: callers that pass a status without a time are stating that
	// outcome directly. A later interrupt that never wrote its own ledger
	// row keeps the row recoverable. A phase named "execution" does not make
	// a paused attempt live, so this comparison still runs for it.
	if !projectWorkflowSnapshotActive(result.ActiveWorkflow) {
		if memory := a.currentConversationMemory(); memory != nil {
			if slot := memory.GetUnfinishedSlot(projectSessionOwnerID(result.ProjectPath)); unfinishedSlotSupersedes(slot, result.ActiveWorkflow) && unfinishedSlotKeepsTaskInterrupted(slot) {
				result.ActiveWorkflow = &ProjectWorkflowState{
					ID: slot.SlotID, Type: "agent_recovery", Phase: "interrupted",
					Status:      "interrupted",
					ProjectPath: result.ProjectPath,
					UpdatedAt:   slot.UpdatedAt,
				}
			}
		}
	}
	// A paused, interrupted, or finished row is the attempt that already
	// ended, not the run in front of the user. When this task's own session has
	// a foreground agent loop right now (a coding run, a goal wave, or a
	// session-round continuation), the row is in progress. The sidebar used to
	// learn that only from the visible tab, so switching away dropped the live
	// signal and the row fell back to the old status while the work kept
	// running.
	result.ActiveWorkflow = liveRunningTaskWorkflow(result.ProjectPath, result.ActiveWorkflow, liveOwners)
	if id := cloudWorkspaceIDFromSearchResult(result); id != "" {
		rememberCloudWorkspaceLocalRun(id, result.ActiveWorkflow)
		result.ActiveWorkflow = overlayRemoteCloudWorkspaceRunStatus(id, result.ActiveWorkflow)
	}
}

// bumpTaskRowRunRecency moves the row's displayed time up to its last run.
// The sidebar sorts and labels every row by `last_activity`, but the index
// stamp behind it only advances when a memory entry is written for the
// project — a turn that is still running, or a run whose facts live outside
// the memory store, left the row parked at its creation-era time while
// brand-new tasks floated above it. The run facts close that gap, and only
// upward: a run in flight counts as activity now; a finished run counts at
// its completion clock (the foreground loop's own last-done time, else the
// newest dated snapshot/ledger/outcome the status pass already attached);
// an older run never pulls the row back.
func bumpTaskRowRunRecency(result *ProjectSearchResult, runDone map[string]time.Time, liveOwners map[string]struct{}, now time.Time) {
	if result == nil || now.IsZero() {
		return
	}
	var recency time.Time
	if taskSessionIsExecuting(result.ProjectPath, liveOwners) {
		recency = now
	}
	if done, ok := runDone[normalizeRecentTaskPathKey(result.ProjectPath)]; ok && done.After(recency) {
		recency = done
	}
	if state := result.ActiveWorkflow; state != nil && state.UpdatedAt.After(recency) {
		recency = state.UpdatedAt
	}
	if recency.IsZero() {
		return
	}
	current := time.Time{}
	if stamp := strings.TrimSpace(result.LastActivity); stamp != "" {
		parsed, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			return
		}
		current = parsed
	}
	if recency.After(current) {
		result.LastActivity = recency.Format(time.RFC3339)
	}
}

// sortTaskSearchResultsByRunRecency orders the list newest-run first — the
// same rule the sidebar applies to every row. The index hands records out in
// memory-write order, and bumpTaskRowRunRecency may have moved a row's
// displayed run time past its neighbours; the cap below keeps the FRONT of
// the list, so it must judge recency by the run time, not the memory-write
// clock, or a small limit still hides the most active task. Unparseable
// stamps sort as the oldest.
func sortTaskSearchResultsByRunRecency(results []ProjectSearchResult) []ProjectSearchResult {
	if len(results) <= 1 {
		return results
	}
	rows := make([]struct {
		result ProjectSearchResult
		at     time.Time
	}, len(results))
	for i := range results {
		rows[i].result = results[i]
		if parsed, err := time.Parse(time.RFC3339, results[i].LastActivity); err == nil {
			rows[i].at = parsed
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return rows[i].at.After(rows[j].at)
	})
	for i := range rows {
		results[i] = rows[i].result
	}
	return results
}

// liveRunningTaskWorkflow reports a task that is executing right now as
// running, even when the snapshot still carries the status of the attempt that
// ended. Every task-list surface (row, counts, evidence panel) reads the same
// rule, so they cannot disagree about the same run.
func liveRunningTaskWorkflow(projectPath string, state *ProjectWorkflowState, liveOwners map[string]struct{}) *ProjectWorkflowState {
	if !taskSessionIsExecuting(projectPath, liveOwners) || !liveRunReplacesSnapshot(state) {
		return state
	}
	running := &ProjectWorkflowState{
		Status:      string(codingruntime.TaskRunning),
		ProjectPath: projectPath,
	}
	if state != nil {
		running.ID = state.ID
		// The task's type does not change between attempts; the phase does, so
		// it is left off rather than claiming the ended attempt's phase.
		running.Type = state.Type
	}
	return running
}

// liveRunReplacesSnapshot reports whether the run in front of the user is the
// newer answer than this snapshot. Two snapshots stand: one that asks the user
// for a decision right now (the live run is parked on that gate), and one that
// already reports progress (it carries the phase detail a bare running status
// would lose). Everything else — the stopped attempt's pause or interrupt, a
// finished, failed, or cancelled outcome, or no snapshot at all — belongs to an
// earlier attempt, so the row shows the live run.
func liveRunReplacesSnapshot(state *ProjectWorkflowState) bool {
	if state == nil {
		return true
	}
	return !taskListSnapshotAwaitsUser(state) && !taskListSnapshotReportsProgress(state)
}

// taskListSnapshotAwaitsUser reports a snapshot that asks the user to confirm
// or approve something now, which is a current request the live run is parked
// on. A flag left behind by an attempt that already ended — paused,
// interrupted, suspended, finished, failed, or cancelled — is not a current
// request: the live run already continued that attempt.
func taskListSnapshotAwaitsUser(state *ProjectWorkflowState) bool {
	if state == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(state.Status)) {
	case "interrupted", "suspended",
		"completed", "complete", "success", "succeeded", "done", "passed",
		"failed", "failure", "error", "blocked", "cancelled", "canceled":
		return false
	case "paused", "pause":
		// A stopped attempt is not a current request. A scope-approval pause
		// is: the live run is parked on that decision and must stay visible.
		return state.PendingReview
	}
	if state.PendingReview {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(state.Status)) {
	case "waiting_review", "waiting_approval", "review", "awaiting_review", "awaiting_approval", "pending_review":
		return true
	}
	return false
}

// taskListSnapshotReportsProgress reports a snapshot that already says the task
// is executing. Its status decides before its phase name: a paused or
// interrupted attempt may still name an execution step, and that attempt is not
// progress.
func taskListSnapshotReportsProgress(state *ProjectWorkflowState) bool {
	if state == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(state.Status)) {
	case "", "pending", "paused", "pause", "interrupted", "suspended":
		return false
	}
	return projectWorkflowSnapshotActive(state)
}

// projectWorkflowSnapshotActive reports a workflow the task list should keep
// ahead of the coding-runtime ledger. A finished, failed, or cancelled status
// is not live, even when its phase name contains "execute" or "active".
// Paused and interrupted stay on the keyword check so a phase that is still
// in progress is not replaced by an older ledger row.
func projectWorkflowSnapshotActive(state *ProjectWorkflowState) bool {
	if state == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(state.Status)) {
	case "completed", "complete", "success", "succeeded", "done", "passed",
		"failed", "failure", "error", "blocked",
		"cancelled", "canceled":
		return false
	}
	raw := strings.ToLower(strings.TrimSpace(state.Status) + " " + strings.TrimSpace(state.Phase))
	for _, keyword := range []string{"running", "execut", "active", "processing"} {
		if strings.Contains(raw, keyword) {
			return true
		}
	}
	return false
}

// normalizeCodingRuntimeRef folds a coding runtime project_ref for map
// lookups: local dirs differ in drive-letter case and slash style between
// the ledger row and the task tag.
func normalizeCodingRuntimeRef(ref string) string {
	ref = strings.TrimSpace(ref)
	ref = strings.ReplaceAll(ref, `\`, "/")
	ref = strings.TrimRight(ref, "/")
	return strings.ToLower(ref)
}

// codingRuntimeRefForTaskTags resolves the coding runtime ledger key for a
// task row: remote coding tasks key by remote workdir, local coding tasks by
// their working directory. Rows without a coding mode tag never match a
// runtime row, so ordinary chat tasks are unaffected. Remote wins over local
// because remote task rows may also carry legacy local coding tags.
func codingRuntimeRefForTaskTags(tags []string) string {
	isRemote := false
	isCoding := false
	remoteWorkDir := ""
	localWorkDir := ""
	for _, tag := range tags {
		switch {
		case tag == "remote_coding_dev":
			isRemote = true
		case tag == "coding_dev":
			isCoding = true
		case strings.HasPrefix(tag, taskRemoteWorkDirTagPrefix):
			if workDir := strings.TrimSpace(strings.TrimPrefix(tag, taskRemoteWorkDirTagPrefix)); workDir != "" && remoteWorkDir == "" {
				remoteWorkDir = workDir
			}
		case strings.HasPrefix(tag, recentTaskWorkingDirTagPrefix):
			if workDir := strings.TrimSpace(strings.TrimPrefix(tag, recentTaskWorkingDirTagPrefix)); workDir != "" && localWorkDir == "" {
				localWorkDir = workDir
			}
		}
	}
	if isRemote && remoteWorkDir != "" {
		return remoteWorkDir
	}
	if isCoding && localWorkDir != "" {
		return localWorkDir
	}
	return ""
}

// activeCodingRuntimeStatusesByRef loads the coding runtime status the task
// list should merge, keyed by normalized project_ref. A newest failure is
// included: the registry only records that a file exists, and the list would
// otherwise show that as completed. An already-open store is reused. When the
// ledger file already exists, the first task-list refresh opens it, so a
// failed turn stays failed after a restart. SearchTasks does not create the
// database: an app that has never run coding work keeps an empty sidebar.
// The read ranks a dead lease at its end. ExpireLeases runs only when this
// read saw one, so a quiet refresh does not take a second turn on the ledger's
// single connection. A GUI that stays up still records the corpse, and that
// row no longer outranks a later failure.
func (a *App) activeCodingRuntimeStatusesByRef() (map[string]string, map[string]time.Time) {
	if a == nil {
		return nil, nil
	}
	store := a.openExistingCodingRuntimeStore()
	if store == nil {
		return nil, nil
	}
	now := time.Now().UTC()
	byRef, updated, stale, err := store.ReadTaskListUpdated(now)
	if err != nil {
		log.Printf("[task-search] coding runtime status load failed: %v", err)
		return nil, nil
	}
	if stale {
		if expired, expireErr := store.ExpireLeases(now); expireErr != nil {
			log.Printf("[coding-runtime] expire stale leases failed: %v", expireErr)
		} else if len(expired) > 0 {
			log.Printf("[coding-runtime] marked %d stale attempt(s) interrupted; recovery requires read-only probe", len(expired))
		}
	}
	out := make(map[string]string, len(byRef))
	times := make(map[string]time.Time, len(byRef))
	for ref, status := range byRef {
		key := normalizeCodingRuntimeRef(ref)
		out[key] = status
		if updated != nil {
			times[key] = updated[ref]
		}
	}
	return out, times
}

// recordsContainCodingRuntimeRef reports that a search page includes a coding
// task. Those rows need the full task index to see a sibling outside the page.
func recordsContainCodingRuntimeRef(records []memory.ProjectRecord) bool {
	for i := range records {
		if codingRuntimeRefForTaskTags(records[i].Tags) != "" {
			return true
		}
	}
	return false
}

// codingRuntimeRefShareCounts returns working directories used by at least
// two visible coding rows. Unique directories are omitted so later checks
// stay a map lookup.
func codingRuntimeRefShareCounts(records []memory.ProjectRecord, include func(memory.ProjectRecord) bool) map[string]struct{} {
	seen := make(map[string]struct{})
	shared := make(map[string]struct{})
	for i := range records {
		if include != nil && !include(records[i]) {
			continue
		}
		ref := normalizeCodingRuntimeRef(codingRuntimeRefForTaskTags(records[i].Tags))
		if ref == "" {
			continue
		}
		if _, ok := seen[ref]; ok {
			shared[ref] = struct{}{}
			continue
		}
		seen[ref] = struct{}{}
	}
	return shared
}

// taskListLiveOwners lists the task directories whose own session has a
// foreground agent loop right now (a coding run, a goal wave, or a
// session-round continuation). The shared-directory merge and the
// stale-snapshot check read the same set, so the row, the counts, and the
// evidence panel always agree about which run is live.
func taskListLiveOwners() map[string]struct{} {
	foregroundAgentOwners.mu.Lock()
	defer foregroundAgentOwners.mu.Unlock()
	if len(foregroundAgentOwners.counts) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(foregroundAgentOwners.counts))
	for owner, count := range foregroundAgentOwners.counts {
		if count <= 0 {
			continue
		}
		key := normalizeRecentTaskPathKey(projectPathFromSessionOwnerID(owner))
		if key == "" {
			continue
		}
		out[key] = struct{}{}
	}
	return out
}

// taskListRunDoneTimes maps each task directory to when its foreground loop
// last finished (an assistant turn, a coding run, a goal wave). The index's
// LastActivity only advances when a memory entry is written for the project,
// so a task whose runs never land an entry — remote deployments, tool-only
// sessions — kept its creation-era stamp and sank below brand-new tasks even
// while it was the most active thing on the machine. The run clock closes
// that gap: the row's displayed time becomes the last run, not the last
// memory write.
func taskListRunDoneTimes() map[string]time.Time {
	foregroundAgentOwners.mu.Lock()
	defer foregroundAgentOwners.mu.Unlock()
	if len(foregroundAgentOwners.lastDoneNs) == 0 {
		return nil
	}
	out := make(map[string]time.Time, len(foregroundAgentOwners.lastDoneNs))
	for owner, doneNs := range foregroundAgentOwners.lastDoneNs {
		if doneNs <= 0 {
			continue
		}
		key := normalizeRecentTaskPathKey(projectPathFromSessionOwnerID(owner))
		if key == "" {
			continue
		}
		done := time.Unix(0, doneNs)
		if prev, ok := out[key]; ok && prev.After(done) {
			continue
		}
		out[key] = done
	}
	return out
}

// taskSessionIsExecuting reports that this task's own session is executing.
// An empty owner set means no task session is executing.
func taskSessionIsExecuting(projectPath string, owners map[string]struct{}) bool {
	if len(owners) == 0 {
		return false
	}
	_, ok := owners[normalizeRecentTaskPathKey(projectPath)]
	return ok
}

// taskMayUseSharedDirectoryStatus reports whether a directory-level snapshot
// or ledger row may be copied onto this task. A directory used by one task
// keeps the previous behavior. A shared directory contributes only to the
// tasks that are executing.
func taskMayUseSharedDirectoryStatus(projectPath, directory string, shared map[string]struct{}, owners map[string]struct{}) bool {
	ref := normalizeCodingRuntimeRef(directory)
	if ref == "" {
		return false
	}
	if _, ok := shared[ref]; !ok {
		return true
	}
	return taskSessionIsExecuting(projectPath, owners)
}

// codingLedgerStatusForTask returns the directory ledger status for one task.
// Several tasks may share a directory and edit different parts, so that
// status is applied only to the tasks whose own session is executing. Every
// other task keeps the workflow snapshot it already has.
func codingLedgerStatusForTask(projectPath string, tags []string, activeByRef map[string]string, ledgerUpdated map[string]time.Time, shared map[string]struct{}, owners map[string]struct{}) *ProjectWorkflowState {
	ref := normalizeCodingRuntimeRef(codingRuntimeRefForTaskTags(tags))
	if ref == "" || len(activeByRef) == 0 {
		return nil
	}
	if _, ok := shared[ref]; ok && !taskSessionIsExecuting(projectPath, owners) {
		return nil
	}
	state := activeCodingRuntimeWorkflowForTags(tags, activeByRef)
	if state != nil && ledgerUpdated != nil {
		state.UpdatedAt = ledgerUpdated[ref]
	}
	return state
}

// ledgerReplacesWorkflowSnapshot reports that the coding ledger is the row.
// A workflow that is actually running keeps its phase. A paused or
// interrupted snapshot looks running when its phase id contains "execute";
// that attempt has stopped, so only a later ledger row replaces it. A live
// ledger row replaces every snapshot that is not actually running: its clock
// is the attempt start, and a dead lease is already ranked interrupted.
func ledgerReplacesWorkflowSnapshot(snapshot, ledger *ProjectWorkflowState) bool {
	if ledger == nil {
		return false
	}
	if snapshot == nil {
		return true
	}
	if projectWorkflowSnapshotActive(snapshot) && !pausedOrInterruptedWorkflow(snapshot) {
		return false
	}
	if ledger.RuntimeLive {
		return true
	}
	if projectWorkflowSnapshotActive(snapshot) && pausedOrInterruptedWorkflow(snapshot) {
		if ledger.UpdatedAt.IsZero() || snapshot.UpdatedAt.IsZero() {
			return false
		}
		return ledger.UpdatedAt.After(snapshot.UpdatedAt)
	}
	return !terminalWorkflowIsNewer(snapshot, ledger)
}

// stickyCodingTurnOutcomeForTask projects the coding workbench's last turn
// outcome into a task-row status. A pure coding workbench turn often enters no
// runtime ledger and never creates a V2 workflow, so a failed turn would
// otherwise leave the row with no durable fact and the list would show the
// task as completed from its has_output fallback. Only coding rows read this:
// an ordinary chat task must not inherit an outcome from a workbench memory
// that merely shares the session.
func (a *App) stickyCodingTurnOutcomeForTask(projectPath string, tags []string) *ProjectWorkflowState {
	if a == nil || codingRuntimeRefForTaskTags(tags) == "" {
		return nil
	}
	ownerID := projectSessionOwnerID(projectPath)
	var mem stickyCodingWorkbenchMemory
	if h := a.imHandler; h != nil {
		mem = h.getStickyCodingWorkbenchMemory(ownerID)
	} else if loaded, found, _ := loadStickyCodingWorkbenchMemoryFromDisk(ownerID); found {
		mem = loaded
	}
	outcome := strings.ToLower(strings.TrimSpace(mem.LastOutcome))
	status := outcome
	pendingReview := false
	switch outcome {
	case "completed", "failed", "interrupted", "cancelled", "canceled":
	case "waiting_approval", "needs_confirmation", "paused", "pause":
		// A turn parked on scope approval is a pause, not a finished write
		// and not a child-review handoff. PendingReview keeps the live run
		// from replacing it; approval resumes the same attempt.
		status = "paused"
		pendingReview = true
	default:
		return nil
	}
	if mem.LastOutcomeAtUnix <= 0 {
		return nil
	}
	return &ProjectWorkflowState{
		Status:        status,
		PendingReview: pendingReview,
		ProjectPath:   projectPath,
		UpdatedAt:     time.Unix(mem.LastOutcomeAtUnix, 0),
	}
}

// workbenchOutcomeSupersedes reports that the workbench turn outcome is the
// newer fact for the row. A live or awaiting-user snapshot is the current
// truth and stays; an undated outcome says nothing about recency and never
// replaces anything. The outcome is written at turn end, which is at or after
// the last ledger or snapshot write of that same turn, so an exact tie goes to
// the outcome — otherwise a step that finished in the same second could keep
// a failed turn looking completed.
func workbenchOutcomeSupersedes(outcome, state *ProjectWorkflowState) bool {
	if outcome == nil || outcome.UpdatedAt.IsZero() {
		return false
	}
	if state == nil {
		return true
	}
	if projectWorkflowSnapshotActive(state) {
		return false
	}
	if state.UpdatedAt.IsZero() {
		return true
	}
	return !outcome.UpdatedAt.Before(state.UpdatedAt)
}

func pausedOrInterruptedWorkflow(state *ProjectWorkflowState) bool {
	if state == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(state.Status)) {
	case "paused", "pause", "interrupted", "suspended":
		return true
	default:
		return false
	}
}

// terminalWorkflowIsNewer reports that candidate was stored after base.
// An outcome with no time does not outrank one that has a time, and two
// undated outcomes are not ordered.
func terminalWorkflowIsNewer(candidate, base *ProjectWorkflowState) bool {
	if candidate == nil || base == nil || candidate.UpdatedAt.IsZero() || base.UpdatedAt.IsZero() {
		return false
	}
	return candidate.UpdatedAt.After(base.UpdatedAt)
}

// unfinishedSlotKeepsTaskInterrupted reports a recovery slot the task list
// should still show as interrupted. A resume that just bound is not finished:
// the loop may not be marked running yet, and a pause in that gap does not
// settle the slot. An older resume is a continuation that already ended, so
// painting it as interrupted leaves a finished task on 已中断. A coding-runtime
// review and an unreviewed external send stay interrupted either way.
func unfinishedSlotKeepsTaskInterrupted(slot *agent.UnfinishedTaskSlot) bool {
	if slot == nil || slot.Status == agent.UnfinishedTaskSlotStatusCompleted {
		return false
	}
	if slot.Status != agent.UnfinishedTaskSlotStatusResumed || resumedSlotNeedsReview(slot) {
		return true
	}
	return slot.BoundAt.IsZero() || time.Since(slot.BoundAt) < resumedSlotSettleGrace
}

// unfinishedSlotSupersedes reports that the recovery slot is the later fact.
// No workflow yet means the slot is the row. An undated workflow stays: the
// caller named that outcome without a clock. A dated workflow stays when it
// is newer than the slot, so a finished run is not put back to 待处理.
func unfinishedSlotSupersedes(slot *agent.UnfinishedTaskSlot, state *ProjectWorkflowState) bool {
	if slot == nil {
		return false
	}
	if state == nil {
		return true
	}
	if state.UpdatedAt.IsZero() || slot.UpdatedAt.IsZero() {
		return false
	}
	return slot.UpdatedAt.After(state.UpdatedAt)
}

// activeCodingRuntimeWorkflowForTags merges the durable coding runtime ledger
// into a task row's status snapshot. Pure coding runs (local and remote) never
// create a workflow snapshot, so without this merge an in-progress run is
// filed as completed (has_output stays true from earlier runs).
func activeCodingRuntimeWorkflowForTags(tags []string, activeByRef map[string]string) *ProjectWorkflowState {
	ref := codingRuntimeRefForTaskTags(tags)
	if ref == "" || len(activeByRef) == 0 {
		return nil
	}
	status, ok := activeByRef[normalizeCodingRuntimeRef(ref)]
	if !ok {
		return nil
	}
	switch codingruntime.TaskStatus(status) {
	case codingruntime.TaskRunning, codingruntime.TaskWaitingChild:
		return &ProjectWorkflowState{Status: string(codingruntime.TaskRunning), RuntimeLive: true}
	case codingruntime.TaskQueued:
		// Shown as running, but a row that never started is not a live run.
		return &ProjectWorkflowState{Status: string(codingruntime.TaskRunning)}
	case codingruntime.TaskCompleted:
		// A finished write that an older ledger still marks non-terminal is
		// projected here so the task list can show 已完成.
		return &ProjectWorkflowState{Status: string(codingruntime.TaskCompleted)}
	case codingruntime.TaskWaitingApproval:
		// Scope approval parks the task. It is a pause the user can resume,
		// not a child review and not a finished write.
		return &ProjectWorkflowState{Status: "paused", PendingReview: true, RuntimeLive: true}
	case codingruntime.TaskFailed:
		// The ledger outcome is the task outcome. A later has_output check must
		// not turn this into a completed row.
		return &ProjectWorkflowState{Status: string(codingruntime.TaskFailed)}
	case codingruntime.TaskBlocked:
		// A gate block is not something the user can confirm. Surface it as a
		// failure. "failed" (not "blocked") matches the header and the sidebar
		// danger tone without the header's broader "blocked" substring.
		return &ProjectWorkflowState{Status: string(codingruntime.TaskFailed)}
	case codingruntime.TaskInterrupted:
		return &ProjectWorkflowState{Status: string(codingruntime.TaskInterrupted), PendingReview: true}
	default:
		return nil
	}
}

func projectWorkflowStateFromV2(state *v2.WorkflowState) *ProjectWorkflowState {
	if state == nil {
		return nil
	}
	phaseID := ""
	if phase := state.ActivePhase(); phase != nil {
		phaseID = phase.ID
	} else if len(state.Phases) > 0 && state.Status != v2.StatusActive {
		// Terminal workflows advance beyond their final phase, so ActivePhase is
		// nil. Preserve that last phase as useful context in the recent task list.
		phaseID = state.Phases[len(state.Phases)-1].ID
	}
	status := string(state.Status)
	// A workflow that was active when the app closed is suspended on the next
	// startup: nothing is executing until the user resumes it, so the task list
	// must not count it as in progress.
	if state.Status == v2.StatusActive && state.Suspended {
		status = string(codingruntime.TaskInterrupted)
	}
	return &ProjectWorkflowState{
		ID:          state.ID,
		Type:        state.Type,
		ProjectPath: state.ProjectPath,
		Phase:       phaseID,
		Status:      status,
		UpdatedAt:   state.UpdatedAt,
		// A cancelled workflow can retain its phase's waiting-confirm status in
		// storage. Terminal status takes precedence over a stale review marker.
		// A suspended workflow cannot present its confirm until the user resumes
		// it, so a phase frozen at waiting-confirm must not invite a review.
		PendingReview: state.Status == v2.StatusActive && !state.Suspended && state.IsWaitingConfirm(),
	}
}

func normalizeRecentTaskPathKey(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
}

func isManagedPathWithRoots(projectPath, dataTaskRoot, defaultTaskRoot string) bool {
	pathKey := normalizeRecentTaskPathKey(projectPath)
	if pathKey == "" {
		return false
	}
	if dataTaskRoot != "" && (pathKey == dataTaskRoot || strings.HasPrefix(pathKey, dataTaskRoot+"/")) {
		return true
	}
	return defaultTaskRoot != "" && (pathKey == defaultTaskRoot || strings.HasPrefix(pathKey, defaultTaskRoot+"/"))
}

func (a *App) isManagedRecentTaskWorkspacePath(projectPath string) bool {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return false
	}
	dataTaskRoot := normalizeRecentTaskPathKey(filepath.Join(a.GetDataDir(), "tasks"))
	defaultTaskRoot := normalizeRecentTaskPathKey(filepath.Join(corelib.MaclawDefaultBaseDir(), "data", "tasks"))
	return isManagedPathWithRoots(projectPath, dataTaskRoot, defaultTaskRoot)
}

const managedTaskDeletingDirName = ".deleting"

// removeManagedDirFast removes an app-owned task directory without blocking
// DeleteTask on recursive filesystem traversal (which can take seconds or
// minutes on Windows for large workspaces). It atomically renames the directory
// into a sibling ".deleting" staging folder so the original path disappears
// immediately for os.Stat/retire checks, then removes the staged copy in the
// background. Falls back to synchronous os.RemoveAll on rename failure or
// under Go tests (so t.TempDir cleanup never races a background remover).
func (a *App) removeManagedDirFast(dir string) error {
	return removeManagedDirWithStaging(dir, !testing.Testing())
}

func removeManagedDirWithStaging(dir string, async bool) error {
	dir = normalizeProjectSessionPath(dir)
	if dir == "" {
		return nil
	}
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !async {
		return os.RemoveAll(dir)
	}
	parent := filepath.Dir(dir)
	if parent == "" || parent == "." || parent == dir {
		return os.RemoveAll(dir)
	}
	trashRoot := filepath.Join(parent, managedTaskDeletingDirName)
	if err := os.MkdirAll(trashRoot, 0o755); err != nil {
		return os.RemoveAll(dir)
	}
	trashPath := filepath.Join(trashRoot, fmt.Sprintf("%s-%d", filepath.Base(dir), time.Now().UnixNano()))
	if err := os.Rename(dir, trashPath); err != nil {
		// Remove empty staging folder we may have just created so failed
		// renames do not leak an empty ".deleting" directory.
		_ = os.Remove(trashRoot)
		return os.RemoveAll(dir)
	}
	go func(target, root string) {
		if err := os.RemoveAll(target); err != nil {
			log.Printf("[project_search] async remove staged task dir failed path=%q err=%v", target, err)
		}
		_ = os.Remove(root)
	}(trashPath, trashRoot)
	return nil
}

// removeManagedTaskDir deletes a synthetic task directory. When another task
// still executes inside it (a copy of an unconfigured task uses workspace/),
// only the task metadata is removed and that shared directory is left in place.
func (a *App) removeManagedTaskDir(projectPath string) error {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return nil
	}
	activeDirs := a.activeTaskExecDirs(projectPath)
	if !anyDirWithin(projectPath, activeDirs) {
		return a.removeManagedDirFast(projectPath)
	}
	entries, err := os.ReadDir(projectPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var errs []error
	for _, entry := range entries {
		if entry.Name() == managedTaskDeletingDirName {
			// Avoid nesting ".deleting/.deleting" on leftover staging folders.
			if err := os.RemoveAll(filepath.Join(projectPath, entry.Name())); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		entryPath := normalizeProjectSessionPath(filepath.Join(projectPath, entry.Name()))
		if anyDirWithin(entryPath, activeDirs) {
			continue
		}
		if err := a.removeManagedDirFast(entryPath); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// managedTaskRootContaining returns the tasks/<slug> directory that holds dir.
// A path outside the managed task roots returns empty.
func (a *App) managedTaskRootContaining(dir string) string {
	dir = normalizeProjectSessionPath(dir)
	if a == nil || dir == "" {
		return ""
	}
	roots := []string{
		normalizeProjectSessionPath(filepath.Join(a.GetDataDir(), "tasks")),
		normalizeProjectSessionPath(filepath.Join(corelib.MaclawDefaultBaseDir(), "data", "tasks")),
	}
	dirKey := normalizeRecentTaskPathKey(dir)
	for _, root := range roots {
		rootKey := normalizeRecentTaskPathKey(root)
		if root == "" || rootKey == "" || dirKey == rootKey || !strings.HasPrefix(dirKey, rootKey+"/") {
			continue
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel == "." || rel == "" || rel == ".." || strings.HasPrefix(rel, "../") {
			continue
		}
		slug, _, _ := strings.Cut(rel, "/")
		if slug == "" || slug == "." || slug == ".." {
			continue
		}
		return normalizeProjectSessionPath(filepath.Join(root, slug))
	}
	return ""
}

// removeOrphanManagedTaskDir deletes the leftover tasks/<slug>-<id> folder of
// an unconfigured task after its copy was the last user of workspace/. A
// directory the user picked, including one that happens to sit under the
// tasks folder, is left alone.
func (a *App) removeOrphanManagedTaskDir(dir string) error {
	root := a.managedTaskRootContaining(dir)
	if root == "" || !a.isManagedRecentTaskWorkspacePath(root) {
		return nil
	}
	if !looksLikeManagedTaskDirName(lastPathComponent(root)) {
		return nil
	}
	sandbox := normalizeProjectSessionPath(filepath.Join(root, "workspace"))
	if !pathWithinDir(sandbox, dir) {
		return nil
	}
	if _, err := os.Stat(filepath.Join(root, "task.md")); err == nil || !os.IsNotExist(err) {
		return nil
	}
	if a.memoryStore != nil {
		if pi := a.memoryStore.ProjectIndex(); pi != nil && pi.Get(root) != nil {
			return nil
		}
	}
	if a.anotherTaskExecutesWithin(root, "") {
		return nil
	}
	return a.removeManagedDirFast(root)
}

// looksLikeManagedTaskDirName reports the tasks/<slug>-<unixnano> layout used
// when a task record is created. Short numeric suffixes such as a year are
// not enough: those folders can be a directory the user chose.
func looksLikeManagedTaskDirName(name string) bool {
	name = strings.TrimSpace(name)
	i := strings.LastIndex(name, "-")
	if i <= 0 {
		return false
	}
	suffix := name[i+1:]
	if len(suffix) < 16 {
		return false
	}
	return isAllDecimalDigits(suffix)
}

func (a *App) taskDirEntryStillInUse(projectPath, name string) bool {
	return a.anotherTaskExecutesWithin(filepath.Join(projectPath, name), projectPath)
}

// activeTaskExecDirs collects normalized execution directories for all live
// (non-archived) tasks except exceptPath in a single ProjectIndex pass,
// avoiding repeated pi.Get lock acquisitions inside loops.
func (a *App) activeTaskExecDirs(exceptPath string) []string {
	exceptPath = normalizeProjectSessionPath(exceptPath)
	if a == nil || a.memoryStore == nil {
		return nil
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return nil
	}
	records := pi.ListAllMatching(func(memory.ProjectRecord) bool { return true })
	// Hoist root computation out of the loop to avoid repeated GetDataDir /
	// filepath.Clean allocations across every task record.
	dataTaskRoot := normalizeRecentTaskPathKey(filepath.Join(a.GetDataDir(), "tasks"))
	defaultTaskRoot := normalizeRecentTaskPathKey(filepath.Join(corelib.MaclawDefaultBaseDir(), "data", "tasks"))
	dirs := make([]string, 0, len(records))
	for _, rec := range records {
		path := normalizeProjectSessionPath(rec.ProjectPath)
		if path == "" || path == exceptPath || pi.IsArchived(path) {
			continue
		}
		execDir := recentTaskWorkingDirFromTags(rec.Tags)
		if execDir == "" && isManagedPathWithRoots(path, dataTaskRoot, defaultTaskRoot) && codingModeForProjectRecord(rec) != taskCodingDevTag {
			execDir = filepath.Join(path, "workspace")
		}
		execDir = normalizeProjectSessionPath(execDir)
		if execDir != "" {
			dirs = append(dirs, execDir)
		}
	}
	return dirs
}

func anyDirWithin(dir string, candidates []string) bool {
	for _, candidate := range candidates {
		if pathWithinDir(dir, candidate) {
			return true
		}
	}
	return false
}

// anotherTaskExecutesWithin reports whether a task other than exceptPath runs
// in dir or in a directory inside it.
func (a *App) anotherTaskExecutesWithin(dir, exceptPath string) bool {
	dir = normalizeProjectSessionPath(dir)
	if a == nil || dir == "" {
		return false
	}
	return anyDirWithin(dir, a.activeTaskExecDirs(exceptPath))
}

func (a *App) ensureRecentTaskWorkspace(projectPath, taskName string) bool {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" || !a.isManagedRecentTaskWorkspacePath(projectPath) {
		return false
	}
	if info, err := os.Stat(projectPath); err == nil && info.IsDir() {
		return true
	}
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		log.Printf("[project_search] repair managed task workspace failed project=%q err=%v", projectPath, err)
		return false
	}
	name := normalizeRecentTaskName(taskName)
	if name == "" {
		name = stripTaskDirTimestampSuffix(lastPathComponent(projectPath))
	}
	taskFile := filepath.Join(projectPath, "task.md")
	if _, err := os.Stat(taskFile); os.IsNotExist(err) {
		content := fmt.Sprintf("# %s\n\nRecovered task workspace.\nProject path: %s\n", name, projectPath)
		if writeErr := os.WriteFile(taskFile, []byte(content), 0o644); writeErr != nil {
			log.Printf("[project_search] repair managed task task.md failed project=%q err=%v", projectPath, writeErr)
		}
	}
	log.Printf("[project_search] repaired managed task workspace project=%q", projectPath)
	return true
}

func (a *App) createTaskRecord(taskName, taskContent string, extraTags []string, flushSync ...bool) ProjectSearchResult {
	return a.createTaskRecordWithWorkingDir(taskName, taskContent, extraTags, "", flushSync...)
}

func (a *App) createTaskRecordWithWorkingDir(taskName, taskContent string, extraTags []string, workingDir string, flushSync ...bool) ProjectSearchResult {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ProjectSearchResult{}
	}

	displayTitle := recentTaskDisplayTitle(taskName)
	now := time.Now()
	taskDir := filepath.Join(a.GetDataDir(), "tasks", fmt.Sprintf("%s-%d", recentTaskSlug(displayTitle), now.UnixNano()))
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		log.Printf("[project_search] CreateRecentTask mkdir failed: %v", err)
		return ProjectSearchResult{}
	}
	// Prepare workspace/ at create-time so the path bar shows a real execution
	// directory immediately (and default sandbox is self-explanatory when empty).
	if err := ensureManagedTaskWorkspaceDir(taskDir, displayTitle, workingDir); err != nil {
		log.Printf("[project_search] CreateRecentTask workspace prepare failed task=%q err=%v", taskDir, err)
	}
	taskFile := filepath.Join(taskDir, "task.md")
	if strings.TrimSpace(taskContent) == "" {
		taskContent = fmt.Sprintf("# %s\n\n%s\n\nCreated from task management.\nTask ID: %d", displayTitle, taskName, now.UnixNano())
	}
	if workingDir != "" && !strings.Contains(taskContent, "\nWorking directory:") {
		taskContent += "\nWorking directory: " + workingDir
	}
	if err := os.WriteFile(taskFile, []byte(taskContent), 0o644); err != nil {
		log.Printf("[project_search] CreateRecentTask write task file failed: %v", err)
		return ProjectSearchResult{}
	}
	tags := append([]string{taskLegacyManualTag, taskLegacyRecentTag, taskDir}, extraTags...)
	if workingDir != "" {
		tags = append(tags, recentTaskWorkingDirTag(workingDir))
	}

	_, err := a.memoryStore.UpsertTaskArtifact(memory.TaskArtifactUpsertOptions{
		Title:            displayTitle,
		Content:          taskContent,
		Tags:             tags,
		IdentityTagCount: 3,
		SourceURL:        taskFile,
		SourceType:       "manual",
	})
	if err != nil {
		log.Printf("[project_search] CreateRecentTask save failed: %v", err)
		return ProjectSearchResult{}
	}
	a.triggerMemoryPipelineSoon(45 * time.Second)
	shouldFlushSync := true
	if len(flushSync) > 0 {
		shouldFlushSync = flushSync[0]
	}
	if shouldFlushSync {
		if err := a.memoryStore.Flush(); err != nil {
			log.Printf("[project_search] CreateRecentTask flush failed: %v", err)
		}
	} else {
		store := a.memoryStore
		taskAsyncFlushWG.Add(1)
		go func(projectPath string) {
			defer taskAsyncFlushWG.Done()
			started := time.Now()
			if err := store.Flush(); err != nil {
				log.Printf("[project_search] async task flush failed project=%q err=%v elapsed=%s", projectPath, err, time.Since(started).Round(time.Millisecond))
				return
			}
			log.Printf("[project_search] async task flush complete project=%q elapsed=%s", projectPath, time.Since(started).Round(time.Millisecond))
		}(taskDir)
	}
	a.emitProjectIndexChanged(taskDir)

	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ProjectSearchResult{ID: taskDir, Name: displayTitle, ProjectPath: taskDir, WorkingDir: workingDir, CreatedAt: now.Format(time.RFC3339), LastActivity: now.Format(time.RFC3339), EntryCount: 1, HasOutput: true}
	}
	if rec := pi.Get(taskDir); rec != nil {
		return a.projectRecordToSearchResult(pi, *rec)
	}
	return ProjectSearchResult{ID: taskDir, Name: displayTitle, ProjectPath: taskDir, WorkingDir: workingDir, CreatedAt: now.Format(time.RFC3339), LastActivity: now.Format(time.RFC3339), EntryCount: 1, HasOutput: true}
}

// copyProjectConversation forks a task's transcript onto the copy. The
// project-scoped conversation memory is the primary source; when it is empty
// (expert tasks keep their chat under the shared expert session), the latest
// persisted tab transcript is copied instead so the copy opens with the same
// visible history the source would show.
func (a *App) copyProjectConversation(sourceProjectPath, targetProjectPath string) bool {
	started := time.Now()
	copied := false
	if mem := a.ensureTaskConversationMemory(); mem != nil {
		if sourceEntries, sourceOwner := a.taskCopyConversationEntries(sourceProjectPath, mem); len(sourceEntries) > 0 {
			targetUserID := projectSessionOwnerID(targetProjectPath)
			mem.Save(targetUserID, append([]agent.ConversationEntry(nil), sourceEntries...))
			log.Printf("[project_search] task copy copied entries=%d source_user=%q target_user=%q elapsed=%s", len(sourceEntries), sourceOwner, targetUserID, time.Since(started).Round(time.Millisecond))
			copied = true
		}
	}
	if a.copyProjectConversationSnapshot(sourceProjectPath, targetProjectPath) {
		return true
	}
	if copied {
		// The live memory has the visible turn window; the tab archive keeps
		// the older turns the copy can still scroll back to.
		a.copyProjectConversationArchive(sourceProjectPath, targetProjectPath)
		return true
	}
	log.Printf("[project_search] task copy skipped source=%q target=%q reason=no_conversation elapsed=%s", sourceProjectPath, targetProjectPath, time.Since(started).Round(time.Millisecond))
	return false
}

// taskCopyConversationEntries reads a task transcript from the owner that
// actually holds it. The live task of an expert keeps its chat in the shared
// expert session; the task's project memory can lag behind as an archive, so
// blindly copying the project owner would fork a stale conversation.
func (a *App) taskCopyConversationEntries(projectPath string, mem *agent.ConversationMemory) ([]agent.ConversationEntry, string) {
	if mem == nil {
		return nil, ""
	}
	if !a.projectHasTaskCopyTag(projectPath) {
		if expertID := a.expertIDForTaskPath(projectPath); expertID != "" && a.isLiveExpertTaskPath(projectPath, expertID) {
			owner := expertSessionUserID(expertID)
			if entries := mem.Load(owner); len(entries) > 0 {
				return entries, owner
			}
		}
	}
	owner := projectSessionOwnerID(projectPath)
	return mem.Load(owner), owner
}

// ensureTaskConversationMemory resolves the shared conversation store without
// requiring a fully connected Hub client. Copying must still work while the
// Hub is reconnecting or when only the desktop handler exists.
func (a *App) ensureTaskConversationMemory() *agent.ConversationMemory {
	if a == nil {
		return nil
	}
	if hub := a.hubClient(); hub != nil {
		if handler := hub.currentIMHandler(); handler != nil && handler.memory != nil {
			return handler.memory
		}
	}
	if a.imHandler != nil && a.imHandler.memory != nil {
		return a.imHandler.memory
	}
	return a.ensureConversationMemory()
}

// copyProjectConversationSnapshot saves the source task's newest persisted
// transcript under the copy's project path. LoadProjectConversationHistory
// uses that snapshot as its fallback, so the forked chat is visible even when
// the live session belonged to a shared expert owner.
func (a *App) copyProjectConversationSnapshot(sourceProjectPath, targetProjectPath string) bool {
	persist := a.ensureProjectTabSessionPersist()
	if persist == nil {
		return false
	}
	session, err := persist.LoadLatestSessionForProject(sourceProjectPath)
	if err != nil || session == nil || !sessionSnapshotHasUserTurn(session.Conversation) {
		return false
	}
	copied := &TabSessionData{
		TabID:        taskCopyArchiveTabID(targetProjectPath),
		ProjectPath:  normalizeProjectSessionPath(targetProjectPath),
		Conversation: append([]interface{}(nil), session.Conversation...),
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if err := persist.SaveSession(copied); err != nil {
		log.Printf("[project_search] task copy snapshot failed source=%q target=%q err=%v", sourceProjectPath, targetProjectPath, err)
		return false
	}
	a.stageTaskCopyArchive(persist, session, targetProjectPath)
	log.Printf("[project_search] task copy snapshot source=%q target=%q messages=%d", sourceProjectPath, targetProjectPath, len(copied.Conversation))
	return true
}

// copyProjectConversationArchive stages the source tab's scroll-back turns
// under the copy. CreateProjectTabSession moves them onto the copy's real tab
// id, which is only known once the frontend opens it.
func (a *App) copyProjectConversationArchive(sourceProjectPath, targetProjectPath string) bool {
	persist := a.ensureProjectTabSessionPersist()
	if persist == nil {
		return false
	}
	session, err := persist.LoadLatestSessionForProject(sourceProjectPath)
	if err != nil || session == nil {
		return false
	}
	return a.stageTaskCopyArchive(persist, session, targetProjectPath)
}

// stageTaskCopyArchive copies the source tab's scroll-back turns under the
// copy's synthetic transcript id. The copy's real tab id is not known until
// the frontend opens it.
func (a *App) stageTaskCopyArchive(persist *ProjectTabSessionPersist, source *TabSessionData, targetProjectPath string) bool {
	if persist == nil || source == nil || strings.TrimSpace(source.TabID) == "" {
		return false
	}
	archive, err := persist.LoadConversationViewArchive(source.TabID)
	if err != nil || len(archive) == 0 {
		return false
	}
	if err := persist.SaveConversationViewArchive(taskCopyArchiveTabID(targetProjectPath), archive); err != nil {
		log.Printf("[project_search] task copy archive failed source=%q target=%q err=%v", source.TabID, targetProjectPath, err)
		return false
	}
	return true
}

// projectHasStagedTaskTranscript reports whether this project is a fork whose
// source transcript DuplicateTask/ForkRecentTask staged under a synthetic tab.
func (a *App) projectHasStagedTaskTranscript(projectPath string) bool {
	if a == nil || a.memoryStore == nil {
		return false
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return false
	}
	rec := pi.Get(normalizeProjectSessionPath(projectPath))
	if rec == nil {
		return false
	}
	return projectRecordHasTag(*rec, taskCopyTag) || projectRecordHasTag(*rec, taskForkedTag)
}

// stagedTaskTranscriptForNewTab returns the staged fork transcript when the
// fork's first tab is created. Without this seed the empty tab session (newest
// for the project path) would hide the copied conversation from history
// restore, and its archive would start empty.
func (a *App) stagedTaskTranscriptForNewTab(persist *ProjectTabSessionPersist, projectPath string) *TabSessionData {
	if a == nil || persist == nil {
		return nil
	}
	session, err := persist.LoadSession(taskCopyArchiveTabID(projectPath))
	if err != nil || session == nil {
		return nil
	}
	if normalizeProjectSessionPath(session.ProjectPath) != normalizeProjectSessionPath(projectPath) {
		return nil
	}
	return session
}

// stagedCodingTranscript is the visual copy staged for a forked task: the
// scroll-back archive plus the hot tail. Conversation memory is not a
// substitute; it only has concatenated reasoning.
func (a *App) stagedCodingTranscript(persist *ProjectTabSessionPersist, projectPath string) []interface{} {
	if a == nil || persist == nil || !a.projectHasStagedTaskTranscript(projectPath) {
		return nil
	}
	seed := a.stagedTaskTranscriptForNewTab(persist, projectPath)
	var hot []interface{}
	if seed != nil {
		hot = seed.Conversation
	}
	archive, err := persist.LoadConversationViewArchive(taskCopyArchiveTabID(projectPath))
	if err != nil || len(archive) == 0 {
		return hot
	}
	if len(hot) == 0 {
		return archive
	}
	return mergeConversationSnapshots(archive, hot)
}

// restoreStagedCodingProcessRows puts the copied task's tool rows back onto
// a tab session that lost them. The staged transcript is the visual copy.
// Turns added after the copy stay. An empty conversation is a clear and is
// left empty, including its scroll-back archive.
func (a *App) restoreStagedCodingProcessRows(persist *ProjectTabSessionPersist, session *TabSessionData, projectPath string) bool {
	if a == nil || persist == nil || session == nil || len(session.Conversation) == 0 {
		return false
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		projectPath = normalizeProjectSessionPath(session.ProjectPath)
	}
	full := a.stagedCodingTranscript(persist, projectPath)
	if len(full) == 0 {
		return false
	}
	next, restored := preserveCodingProcessRows(full, session.Conversation)
	if restored {
		session.Conversation = next
	}
	// The archive write stands on its own. Returning it as a session change
	// would rewrite the hot tail and bump its activity time.
	a.healTabCodingProcessArchive(persist, session.TabID, full)
	return restored
}

// healTabCodingProcessArchive fills tool rows on the scroll-back turns.
// The staged snapshot keeps its own archive and is not rewritten here.
func (a *App) healTabCodingProcessArchive(persist *ProjectTabSessionPersist, tabID string, stored []interface{}) bool {
	tabID = strings.TrimSpace(tabID)
	if persist == nil || tabID == "" || len(stored) == 0 || strings.HasPrefix(tabID, "task-copy-") {
		return false
	}
	archive, err := persist.LoadConversationViewArchive(tabID)
	if err != nil || len(archive) == 0 {
		return false
	}
	next, restored := preserveCodingProcessRows(stored, archive)
	if !restored {
		return false
	}
	if err := persist.SaveConversationViewArchive(tabID, next); err != nil {
		log.Printf("[coding-process] restore archived rows tab=%s err=%v", tabID, err)
		return false
	}
	return true
}

// taskCopyArchiveTabID is the staged transcript id for a forked task.
func taskCopyArchiveTabID(projectPath string) string {
	return expertTaskArchiveTabIDWithPrefix(projectPath, "task-copy-")
}

func stringifyProjectConversationContent(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case []byte:
		return strings.TrimSpace(string(v))
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return strings.TrimSpace(fmt.Sprint(v))
		}
		return strings.TrimSpace(string(data))
	}
}

// loadProjectTabSnapshotHistory loads the panel's own transcript for a
// project: the most recently active persisted tab session, folded to the hot
// window when it grew past it.
//
// This is the view the person had on that desktop. It is the only source that
// holds the host's mirror rounds (〔MCP〕 / 〔ACP〕) as they were read there —
// the model-side memory stores the wrapped prompt instead, and never the
// display row.
func (a *App) loadProjectTabSnapshotHistory(projectPath string) []ProjectConversationHistoryItem {
	persist := a.ensureProjectTabSessionPersist()
	if persist == nil {
		return nil
	}
	session, err := persist.LoadLatestSessionForProject(projectPath)
	if err != nil {
		log.Printf("[project_search] load persisted conversation failed project=%q err=%v", projectPath, err)
		return nil
	}
	if session == nil {
		return nil
	}
	if tabID := strings.TrimSpace(session.TabID); tabID != "" && len(session.Conversation) > conversationViewHotMessages {
		hot := foldProjectTabConversationWindow(persist, tabID, session.Conversation)
		if len(hot) < len(session.Conversation) {
			session.Conversation = hot
			if err := persist.SaveSession(session); err != nil {
				log.Printf("[project_search] window conversation project=%q err=%v", projectPath, err)
			}
		}
	}
	persisted := projectConversationHistoryFromTabSession(session.Conversation)
	if !projectConversationHistoryHasTurns(persisted) {
		return nil
	}
	return persisted
}

// LoadProjectConversationHistory returns the visible conversation history for a
// project-scoped task session. This is used by the frontend when reopening a
// managed task fork so the chat transcript can be restored from the backend
// conversation memory that ForkRecentTask already copied.
func (a *App) LoadProjectConversationHistory(projectPath string) []ProjectConversationHistoryItem {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return []ProjectConversationHistoryItem{}
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	var handler *IMMessageHandler
	if hubClient != nil {
		handler = hubClient.ensureIMHandler()
	}
	loadMemory := func(key string) []agent.ConversationEntry {
		if handler == nil || handler.memory == nil || strings.TrimSpace(key) == "" {
			return nil
		}
		return handler.memory.Load(key)
	}
	entries := loadMemory(projectSessionOwnerID(projectPath))
	// An expert task's live transcript is stored on its own session key.
	// Older archives still live on the project-path owner and stay the
	// fallback when the task key has no turns yet.
	if expertID := a.expertIDForTaskPath(projectPath); expertID != "" {
		if taskEntries := loadMemory(expertTaskSessionUserID(expertID, projectPath)); conversationEntriesHaveTurns(taskEntries) {
			entries = taskEntries
		}
	}
	items := make([]ProjectConversationHistoryItem, 0, len(entries))
	for _, entry := range entries {
		role := strings.TrimSpace(strings.ToLower(entry.Role))
		switch role {
		case "user", "assistant", "system", "error":
		default:
			continue
		}
		content := stringifyProjectConversationContent(entry.Content)
		reasoning := strings.TrimSpace(entry.ReasoningContent)
		if content == "" && reasoning == "" && len(entry.LocalFilePaths) == 0 {
			continue
		}
		items = append(items, withConversationHistoryOutcome(ProjectConversationHistoryItem{
			Role:             role,
			Content:          content,
			ReasoningContent: reasoning,
			CancelSource:     strings.TrimSpace(entry.CancelSource),
			LocalFilePaths:   append([]string{}, entry.LocalFilePaths...),
			planningEcho:     agent.AssistantPlanningEcho(content, reasoning, entry.FinishReason, entry.ToolCalls),
			hostContinuation: entry.HostContinuation,
			HostTask:         entry.HostTask,
			// A host row that loses its marks becomes a request again: it
			// would be shown as the goal of the round that follows.
			HostInitiated:    entry.HostInitiated,
			HostAuthored:     entry.HostAuthored,
			HostOpensOwnTask: entry.HostOpensOwnTask,
		}, entry.TerminalClass, ""))
	}
	items = visibleProjectConversationHistory(items)
	if projectConversationHistoryHasTurns(items) {
		return items
	}

	if pending := peekCloudWorkspacePendingSession(projectPath); pending != nil {
		pendingItems := projectConversationHistoryFromTabSession(pending.Conversation)
		if projectConversationHistoryHasTurns(pendingItems) {
			return pendingItems
		}
	}

	// The tab session is the durable transcript snapshot. In particular, a task
	// reopened after a process restart can have an empty in-memory project
	// session while its last tab's conversation is intact on disk. Prefer the
	// live project memory when it has actual turns, then fall back to that
	// snapshot so task-list history opens do not render the welcome page.
	persist := a.ensureProjectTabSessionPersist()
	if persisted := a.loadProjectTabSnapshotHistory(projectPath); projectConversationHistoryHasTurns(persisted) {
		return persisted
	}
	if snap := loadCloudWorkspaceRestoreSnapshot(persist, projectPath, ""); snap != nil {
		if persisted := projectConversationHistoryFromTabSession(snap.Conversation); projectConversationHistoryHasTurns(persisted) {
			return persisted
		}
	}
	// A restored task may have been materialized from entitlement metadata
	// without pulling sidecars. Fetch the cloud transcript lazily when the task
	// is actually opened, avoiding unnecessary network calls for every row.
	if workspaceID := a.lookupCloudWorkspaceIDForProject(projectPath); workspaceID != "" {
		a.refreshCloudWorkspaceSessionSidecar(workspaceID, projectPath)
		if snap := loadCloudWorkspaceRestoreSnapshot(persist, projectPath, ""); snap != nil {
			if persisted := projectConversationHistoryFromTabSession(snap.Conversation); projectConversationHistoryHasTurns(persisted) {
				return persisted
			}
		}
	}
	return items
}

func conversationEntriesHaveTurns(entries []agent.ConversationEntry) bool {
	for _, entry := range entries {
		role := strings.ToLower(strings.TrimSpace(entry.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		if stringifyProjectConversationContent(entry.Content) != "" || strings.TrimSpace(entry.ReasoningContent) != "" {
			return true
		}
	}
	return false
}

func projectConversationHistoryHasTurns(items []ProjectConversationHistoryItem) bool {
	for _, item := range items {
		if item.Role == "user" || item.Role == "assistant" {
			return true
		}
	}
	return false
}

func projectConversationHistoryFromTabSession(conversation []interface{}) []ProjectConversationHistoryItem {
	items := make([]ProjectConversationHistoryItem, 0, len(conversation))
	for _, raw := range conversation {
		// Tab snapshots are JSON and normally decode as map[string]interface{}.
		// Re-marshal here also accepts any future typed message value without
		// coupling the backend persistence layer to frontend message structs.
		data, err := json.Marshal(raw)
		if err != nil {
			continue
		}
		var entry struct {
			Role              string      `json:"role"`
			Content           interface{} `json:"content"`
			ReasoningContent  interface{} `json:"reasoning_content"`
			Reasoning         interface{} `json:"reasoning"`
			TerminalClass     string      `json:"terminal_class"`
			CancelSource      string      `json:"cancel_source"`
			CancelSourceCamel string      `json:"cancelSource"`
			ResultStatus      string      `json:"result_status"`
			ResultStatusCamel string      `json:"resultStatus"`
			FinishReason      string      `json:"finish_reason"`
			FinishReasonCamel string      `json:"finishReason"`
			ToolCalls         interface{} `json:"tool_calls"`
			ToolCallsCamel    interface{} `json:"toolCalls"`
			HostContinuation  bool        `json:"host_continuation"`
			HostTask          bool        `json:"host_task"`
			HostTaskCamel     bool        `json:"hostTask"`
			// The panel stores the host marks with the row (camelCase); the
			// remote wire spells them in snake_case. Both spellings decode.
			HostInitiated         bool     `json:"host_initiated"`
			HostInitiatedCamel    bool     `json:"hostInitiated"`
			HostAuthored          bool     `json:"host_authored"`
			HostAuthoredCamel     bool     `json:"hostAuthored"`
			HostOpensOwnTask      bool     `json:"host_opens_own_task"`
			HostOpensOwnTaskCamel bool     `json:"hostOpensOwnTask"`
			LocalFilePath         string   `json:"localFilePath"`
			LocalFilePathAlt      string   `json:"local_file_path"`
			LocalFilePaths        []string `json:"localFilePaths"`
			LocalFilePathsAlt     []string `json:"local_file_paths"`
			// Kind is the panel's own row kind. The panel keeps a few host
			// rows when it persists its transcript, so the kind has to
			// ride along or a mirrored transcript reads them as requests.
			Kind string `json:"kind"`
		}
		if json.Unmarshal(data, &entry) != nil {
			continue
		}
		role := strings.TrimSpace(strings.ToLower(entry.Role))
		switch role {
		case "user", "assistant", "system", "error":
		default:
			continue
		}
		content := stringifyProjectConversationContent(entry.Content)
		reasoning := stringifyProjectConversationContent(entry.ReasoningContent)
		if reasoning == "" {
			reasoning = stringifyProjectConversationContent(entry.Reasoning)
		}
		localPaths := dedupePaths(append(append(append([]string{},
			entry.LocalFilePaths...), entry.LocalFilePathsAlt...),
			entry.LocalFilePath, entry.LocalFilePathAlt))
		if content == "" && reasoning == "" && len(localPaths) == 0 {
			continue
		}
		status := entry.ResultStatus
		if strings.TrimSpace(status) == "" {
			status = entry.ResultStatusCamel
		}
		finish := entry.FinishReason
		if strings.TrimSpace(finish) == "" {
			finish = entry.FinishReasonCamel
		}
		cancelSource := strings.TrimSpace(entry.CancelSource)
		if cancelSource == "" {
			cancelSource = strings.TrimSpace(entry.CancelSourceCamel)
		}
		calls := entry.ToolCalls
		if calls == nil {
			calls = entry.ToolCallsCamel
		}
		items = append(items, withConversationHistoryOutcome(ProjectConversationHistoryItem{
			Role:             role,
			Content:          content,
			ReasoningContent: reasoning,
			CancelSource:     cancelSource,
			LocalFilePaths:   localPaths,
			planningEcho:     agent.AssistantPlanningEcho(content, reasoning, finish, calls),
			hostContinuation: entry.HostContinuation,
			HostTask:         entry.HostTask || entry.HostTaskCamel,
			// A host row that loses its marks becomes a request again: it
			// would be shown as the goal of the round that follows.
			HostInitiated:    entry.HostInitiated || entry.HostInitiatedCamel,
			HostAuthored:     entry.HostAuthored || entry.HostAuthoredCamel,
			HostOpensOwnTask: entry.HostOpensOwnTask || entry.HostOpensOwnTaskCamel,
			Kind:             entry.Kind,
		}, entry.TerminalClass, status))
	}
	return visibleProjectConversationHistory(items)
}

// visibleProjectConversationHistory drops a tool turn whose content only
// repeats its thinking, when that person turn also has a real reply. A loop
// hint stored as a user row stays inside that turn and is not shown. The
// stored memory keeps both for the model. A closing answer that repeats its
// thinking and did not call a tool stays: the loop returns that text. A
// planning line that is the only assistant stays, or the turn would vanish.
// A class that lived only on a hidden line moves onto a kept reply that has
// no outcome of its own.
func visibleProjectConversationHistory(items []ProjectConversationHistoryItem) []ProjectConversationHistoryItem {
	if len(items) == 0 {
		return items
	}
	drop := map[int]struct{}{}
	inheritClass := map[int]string{}
	inheritStatus := map[int]string{}
	inheritCancelSource := map[int]string{}
	for i := range items {
		if items[i].hostContinuation {
			drop[i] = struct{}{}
		}
	}
	spanStart := 0
	flush := func(end int) {
		visibleHistoryOmitReasoningEcho(items, spanStart, end, drop, inheritClass, inheritStatus, inheritCancelSource)
	}
	for i := range items {
		if personHistoryTurn(items[i]) && i > spanStart {
			flush(i)
			spanStart = i
		}
	}
	flush(len(items))
	if len(drop) == 0 && len(inheritClass) == 0 && len(inheritStatus) == 0 && len(inheritCancelSource) == 0 {
		return items
	}
	out := make([]ProjectConversationHistoryItem, 0, len(items)-len(drop))
	for i, item := range items {
		if _, skip := drop[i]; skip {
			continue
		}
		if class, ok := inheritClass[i]; ok {
			item.TerminalClass = class
		}
		if status, ok := inheritStatus[i]; ok {
			item.ResultStatus = status
		}
		if source, ok := inheritCancelSource[i]; ok {
			item.CancelSource = source
		}
		out = append(out, item)
	}
	return out
}

func visibleHistoryOmitReasoningEcho(items []ProjectConversationHistoryItem, start, end int, drop map[int]struct{}, inheritClass, inheritStatus, inheritCancelSource map[int]string) {
	if start < 0 {
		start = 0
	}
	if end > len(items) {
		end = len(items)
	}
	body := start
	if start < end && personHistoryTurn(items[start]) {
		body = start + 1
	}
	if body >= end {
		return
	}
	classes := map[string]struct{}{}
	statuses := map[string]struct{}{}
	sources := map[string]struct{}{}
	hasRealReply := false
	var echoes []int
	var assistants []int
	for i := body; i < end; i++ {
		item := items[i]
		if !strings.EqualFold(strings.TrimSpace(item.Role), "assistant") {
			continue
		}
		assistants = append(assistants, i)
		if item.planningEcho {
			echoes = append(echoes, i)
		} else if strings.TrimSpace(item.Content) != "" {
			hasRealReply = true
		}
		if class := strings.TrimSpace(item.TerminalClass); class != "" {
			classes[class] = struct{}{}
		}
		if status := strings.TrimSpace(item.ResultStatus); status != "" {
			statuses[status] = struct{}{}
		}
		if source := strings.TrimSpace(item.CancelSource); source != "" {
			sources[source] = struct{}{}
		}
	}
	if !hasRealReply || len(echoes) == 0 {
		return
	}
	for _, i := range echoes {
		drop[i] = struct{}{}
	}
	class, oneClass := soleHistoryKey(classes)
	status := ""
	if oneClass {
		status = "incomplete"
	} else if len(classes) == 0 {
		status, _ = soleHistoryKey(statuses)
	}
	source, _ := soleHistoryKey(sources)
	if class == "" && status == "" && source == "" {
		return
	}
	for _, i := range assistants {
		if _, skipped := drop[i]; skipped {
			continue
		}
		if class != "" && strings.TrimSpace(items[i].TerminalClass) == "" {
			inheritClass[i] = class
		}
		if status != "" && strings.TrimSpace(items[i].ResultStatus) == "" {
			inheritStatus[i] = status
		}
		if source != "" && strings.TrimSpace(items[i].CancelSource) == "" {
			inheritCancelSource[i] = source
		}
	}
}

func personHistoryTurn(item ProjectConversationHistoryItem) bool {
	return strings.EqualFold(strings.TrimSpace(item.Role), "user") && !item.hostContinuation
}

func soleHistoryKey(set map[string]struct{}) (string, bool) {
	if len(set) != 1 {
		return "", false
	}
	for key := range set {
		return key, true
	}
	return "", false
}

// withConversationHistoryOutcome copies a loop terminal class onto the
// history item the desktop reopens. A class code becomes result_status
// incomplete. A stored incomplete or completed status is kept. Sentences
// and other strings are not outcomes.
func withConversationHistoryOutcome(item ProjectConversationHistoryItem, terminalClass, resultStatus string) ProjectConversationHistoryItem {
	class := strings.TrimSpace(terminalClass)
	if !agent.IsTerminalClassCode(class) {
		class = ""
	}
	status := strings.TrimSpace(resultStatus)
	switch status {
	case "incomplete", "completed":
	default:
		status = ""
	}
	if status == "" && class != "" {
		status = "incomplete"
	}
	item.TerminalClass = class
	item.ResultStatus = status
	return item
}

func (a *App) emitProjectIndexChanged(projectPath string) {
	if a.ctx == nil {
		return
	}
	a.emitEvent(EventProjectIndexChanged, projectPath)
	a.emitEvent(EventTasksChanged, nil)
}

func (a *App) emitProjectTaskClosed(projectPath string) {
	if a.ctx == nil {
		return
	}
	a.emitEvent(EventProjectTaskClosed, projectPath)
}

func (a *App) emitProjectTaskDeleted(projectPath string) {
	if a.ctx == nil {
		return
	}
	a.emitEvent(EventProjectTaskDeleted, projectPath)
}

// emitProjectTaskHistoryUpdated tells the UI that projectPath's durable
// transcript was replaced from outside its tab. A blank tab adopts the new
// history; a tab that already shows turns keeps them.
func (a *App) emitProjectTaskHistoryUpdated(projectPath string) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a.ctx == nil || projectPath == "" {
		return
	}
	a.emitEvent(EventProjectTaskHistoryUpdated, projectPath)
}

func (a *App) emitExpertTaskDeleted(expertID string) {
	expertID = strings.TrimSpace(expertID)
	if a.ctx == nil || expertID == "" {
		return
	}
	a.emitEvent(EventExpertTaskDeleted, expertID)
}

func (a *App) emitExpertTaskRetired(expertID string) {
	expertID = strings.TrimSpace(expertID)
	if a.ctx == nil || expertID == "" {
		return
	}
	a.emitEvent(EventExpertTaskRetired, expertID)
}

func (a *App) cancelProjectTaskLoop(projectPath string) {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	ownerID := projectSessionOwnerID(projectPath)
	// Closing, hiding, deleting or archiving a project all pass through this
	// helper. Revoke the semantic Coding task relation before the asynchronous
	// loop cancellation so a queued runtime attempt cannot bind after the task
	// lifecycle has closed.
	a.revokeDesktopCodingTaskRelation(ownerID)
	if a.localMCPManager != nil {
		a.localMCPManager.StopOwner(ownerID)
	}
	// Hide/delete must not cold-start Hub just to look for a loop. If the
	// assistant is not already running, there is no live task loop to cancel.
	handler := a.imHandler
	if handler == nil {
		if hub := a.hubClient(); hub != nil {
			handler = hub.currentIMHandler()
		}
	}
	cancelled := cancelProjectTaskLoopForHandler(handler, projectPath)
	if expertID := a.expertIDForTaskPath(projectPath); expertID != "" {
		taskUser := expertTaskSessionUserID(expertID, projectPath)
		if taskUser != "" && taskUser != ownerID && cancelPublishedSessionAsync(handler, taskUser) {
			cancelled = true
		}
	}
	if cancelled {
		log.Printf("[project_search] cancel project task loop requested project=%q", projectPath)
	} else {
		log.Printf("[project_search] cancel project task loop skipped project=%q reason=no_active_loop", projectPath)
	}
}

// cancelPublishedSessionAsync stops the loop published on userID without
// waiting for it to unwind. Hide, delete and archive use it for the expert
// task session, which is not the project-path owner id.
func cancelPublishedSessionAsync(handler *IMMessageHandler, userID string) bool {
	userID = strings.TrimSpace(userID)
	if handler == nil || userID == "" {
		return false
	}
	ctx := handler.getSessionLoopCtx(userID)
	if ctx == nil || ctx.IsCancelled() {
		return false
	}
	go func() {
		taskText, err := handler.CancelSessionForUser(userID)
		if err != nil {
			log.Printf("[project_search] cancel session failed user=%q err=%v", userID, err)
			return
		}
		log.Printf("[project_search] cancel session done user=%q task=%q", userID, truncateForLog(taskText, 120))
	}()
	return true
}

func cancelProjectTaskLoopForHandler(handler *IMMessageHandler, projectPath string) bool {
	projectPath = strings.TrimSpace(projectPath)
	if handler == nil || projectPath == "" {
		return false
	}
	userID := projectSessionOwnerID(projectPath)
	if !handler.hasActiveLoopForUser(userID) {
		return false
	}
	go func() {
		taskText, err := handler.CancelSessionForUser(userID)
		if err != nil {
			log.Printf("[project_search] cancel project task loop failed user=%q err=%v", userID, err)
			return
		}
		log.Printf("[project_search] cancel project task loop done user=%q task=%q", userID, truncateForLog(taskText, 120))
	}()
	return true
}

// ForkConversationToProject copies the current local tab's conversation history
// into a new project-scoped session. This enables the "fork current chat" feature:
// the user's existing conversation becomes the starting context for the new project tab.
//
// This is a Wails binding method called from the frontend after CreateRecentTask.
func (a *App) ForkConversationToProject(projectPath string) {
	if projectPath == "" {
		return
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return
	}

	// Load current local tab conversation.
	sourceEntries := handler.memory.Load(desktopUserID)
	if len(sourceEntries) == 0 {
		return
	}

	// Save to the project-scoped session.
	targetUserID := projectSessionOwnerID(projectPath)
	handler.memory.Save(targetUserID, sourceEntries)
	log.Printf("[project_search] ForkConversationToProject: copied %d entries from %s to %s",
		len(sourceEntries), desktopUserID, targetUserID)
}

func normalizeRecentTaskName(name string) string {
	return taskNameForCreate(name, false)
}

// taskNameForCreate collapses whitespace and caps length. keepExplicit retains
// a short user-typed title ("继续", "ok") that automatic naming would discard.
func taskNameForCreate(name string, keepExplicit bool) string {
	normalized := strings.Join(strings.Fields(name), " ")
	if isGenericSedimentRequest(normalized) && !keepExplicit {
		return ""
	}
	runes := []rune(normalized)
	if len(runes) > 120 {
		normalized = string(runes[:120])
	}
	return strings.TrimSpace(normalized)
}

// recentTaskDisplayTitle extracts a short display title from a multi-line task command.
// Uses the first non-empty line of the user-authored text, truncated to 80
// rune for sidebar display. Host-appended attachment sections are never a
// title; an attachment-only command uses the shared attachment label.
func recentTaskDisplayTitle(fullCommand string) string {
	authored, host := splitUserRequestHostSections(fullCommand)
	if authored == "" && host != "" {
		return truncateUserRequestDisplay(fullCommand, 80)
	}
	for _, line := range strings.Split(authored, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			runes := []rune(trimmed)
			if len(runes) > 80 {
				return string(runes[:80]) + "…"
			}
			return trimmed
		}
	}
	return fullCommand
}

// recentTaskSlug builds a filesystem-safe directory slug from a task title.
// Keeps ASCII letters/digits and Unicode letters/numbers (so Chinese titles stay
// recognizable). Maps whitespace/punctuation to '-' and strips Windows-invalid
// path characters. Caps length by runes (not bytes) so CJK is not over-truncated.
func recentTaskSlug(name string) string {
	const maxRunes = 40
	var b strings.Builder
	lastWasSeparator := false
	runeCount := 0
	for _, r := range strings.TrimSpace(name) {
		// Normalize ASCII case only; keep CJK and other letters as-is.
		if r >= 'A' && r <= 'Z' {
			r = r - 'A' + 'a'
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', unicode.IsLetter(r), unicode.IsNumber(r):
			// Reject Windows-illegal filename characters even if classified oddly.
			if r == '<' || r == '>' || r == ':' || r == '"' || r == '/' || r == '\\' || r == '|' || r == '?' || r == '*' {
				if b.Len() > 0 && !lastWasSeparator {
					b.WriteByte('-')
					lastWasSeparator = true
				}
				continue
			}
			b.WriteRune(r)
			runeCount++
			lastWasSeparator = false
		case r == '-' || r == '_':
			if b.Len() > 0 && !lastWasSeparator {
				b.WriteRune(r)
				lastWasSeparator = true
			}
		case b.Len() > 0 && !lastWasSeparator:
			b.WriteByte('-')
			lastWasSeparator = true
		}
		if runeCount >= maxRunes {
			break
		}
	}
	slug := strings.Trim(b.String(), "-_")
	if slug == "" {
		return "task"
	}
	// Windows device names cannot be directory names (CON, PRN, AUX, NUL, COMn, LPTn).
	if isWindowsReservedDeviceName(slug) {
		return slug + "-task"
	}
	return slug
}

func isWindowsReservedDeviceName(name string) bool {
	base := strings.ToUpper(strings.TrimSpace(name))
	// Allow "com1-foo" style; only exact reserved tokens (optionally with extension).
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

// ensureManagedTaskWorkspaceDir creates taskDir/workspace and, when no custom
// working directory was chosen, seeds a short README so the empty sandbox is
// obvious in Explorer and to the agent.
func ensureManagedTaskWorkspaceDir(taskDir, displayTitle, customWorkingDir string) error {
	wsDir := filepath.Join(taskDir, "workspace")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		return err
	}
	if strings.TrimSpace(customWorkingDir) != "" {
		return nil
	}
	readme := filepath.Join(wsDir, "README.md")
	if _, err := os.Stat(readme); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	title := strings.TrimSpace(displayTitle)
	if title == "" {
		title = "task"
	}
	content := fmt.Sprintf(`# %s — 任务工作区

这是托管任务的**默认执行目录**（空沙箱）。

- 工具相对路径、本目录下的搜索都只看到这里的内容。
- 若要处理本机已有项目/标书材料，请在创建任务时选择「任务目录」，或使用**绝对路径**调用 office(read_document) 等工具。
- 任务元数据在上一级目录的 task.md。

Task folder: %s
`, title, taskDir)
	return os.WriteFile(readme, []byte(content), 0o644)
}

// ResumeProject switches the current context to the specified project.
// It clears the current conversation and cancels any active workflow,
// preparing a clean slate for the target project.
//
// The next prompt writes a catalog pointer via appendProactiveRecall
// (CatalogOnly). Warehouse project_knowledge / task_artifact stay in tools.
//
// Returns a human-readable summary for the frontend to display.
func (a *App) ResumeProject(projectPath string) string {
	if projectPath == "" {
		return ""
	}

	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return "记忆系统未初始化"
	}

	userID := desktopUserID

	// 0. Update config.CurrentProject so that GetCurrentProjectPath() returns
	//    the target project. Without this, all downstream consumers
	//    (appendProactiveRecall catalog, workflow adapter, tool
	//    execution, etc.) would still resolve to the OLD project path,
	//    causing cross-project context contamination.
	//
	// switchCurrentProjectByPath calls PatchConfigFields, which already emits
	// "config-changed" when a.ctx != nil. Avoid emitting a duplicate event that
	// re-triggers every frontend config listener on each task switch.
	_ = a.switchCurrentProjectByPath(projectPath)

	// 1. Cancel any active V2 workflow (user is switching projects).
	if a.workflowV2 != nil {
		if state := a.workflowV2.machine.GetActive(userID); state != nil {
			a.workflowV2.machine.Cancel(userID)
		}
	}

	// 2. Clear conversation memory AND per-user session state (drift detector,
	//    orchestrator, steering context, etc.). This mirrors what /new does.
	//    We do this on the backend so the frontend's subsequent clearHistory()
	//    is a no-op (idempotent Clear on already-empty memory).
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient != nil {
		handler := hubClient.ensureIMHandler()
		if handler != nil {
			handler.memory.Clear(userID)
			handler.clearPerUserSessionState(userID)
		}
	}

	// 3. Resolve project name for the display message.
	//    GetDisplayName returns the custom name if the user renamed the task,
	//    otherwise the auto-generated name from entry content.
	pi := a.memoryStore.ProjectIndex()
	var projectName string
	if pi != nil {
		projectName = pi.GetDisplayName(projectPath)
	}
	if projectName == "" {
		projectName = stripTaskDirTimestampSuffix(lastPathComponent(projectPath))
	}

	log.Printf("[project_search] ResumeProject: path=%q, name=%q", projectPath, projectName)

	// Note: the frontend also calls clearHistory() which invokes
	// ClearAIAssistantHistory. That's a second Clear on already-empty memory —
	// idempotent, no harm done.

	msg := "已切换到任务：" + projectName
	// Only show the path line if it looks like a real user project path.
	// Suppress for:
	//   - Inferred paths like "\path.dirname" from tag fragments
	//   - Synthetic standalone task paths under {dataDir}/tasks/ (hash-based,
	//     meaningless to the user)
	showPath := memory.LooksLikeFilePath(projectPath)
	if showPath {
		dataDir := a.GetDataDir()
		if dataDir != "" && strings.HasPrefix(strings.ToLower(filepath.Clean(projectPath)), strings.ToLower(filepath.Clean(dataDir))) {
			showPath = false
		}
	}
	if showPath {
		msg += "\n" + projectPath
	}
	return msg
}

// RenameTask sets a user-defined display name for a task-management item.
// Pass empty name to revert to the auto-generated name.
// This is a Wails binding method called from the frontend inline editor.
func (a *App) RenameTask(projectPath, newName string) string {
	projectPath = normalizeProjectSessionPath(projectPath)
	newName = strings.TrimSpace(newName)
	if projectPath == "" {
		return ""
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ""
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ""
	}
	pi.SetCustomName(projectPath, newName)
	displayName := pi.GetDisplayName(projectPath)
	if workspaceID := a.lookupCloudWorkspaceIDForProject(projectPath); workspaceID != "" {
		// Only the row being renamed may change the cached workspace title.
		// A copy shares the workspace id, so writing its name here retitles
		// the original task and, while the lease is held, the Hub task too.
		if result, ok := lookupCloudWorkspaceTask(workspaceID); ok && normalizeProjectSessionPath(result.ProjectPath) == projectPath {
			result.Name = displayName
			rememberCloudWorkspaceTask(workspaceID, result)
		}
		if _, writable := heldWritableCloudWorkspacePath(workspaceID); writable && !a.projectHasTaskCopyTag(projectPath) {
			a.flushCloudWorkspaceTaskSidecarBestEffort(workspaceID)
		}
	}
	a.emitEvent(EventProjectTaskRenamed, map[string]string{
		"project_path": projectPath,
		"name":         displayName,
	})
	a.emitProjectIndexChanged(projectPath)
	return displayName
}

// PinTask pins or unpins a task-management item.
// Pinned tasks appear at the top of the list.
func (a *App) PinTask(projectPath string, pinned bool) {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return
	}
	pi.SetPinned(projectPath, pinned)
}

// HideTask removes a task from task management (soft delete).
// The underlying memory entries are preserved — only the list visibility is affected.
// Cloud workspaces stay on Hub: this path is the failed-create rollback so a retry
// can bind a replacement task to the same workspace. User-facing sidebar delete
// goes through DeleteTask, which also soft-deletes the workspace.
func (a *App) HideTask(projectPath string) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		log.Printf("[project_search] HideTask skipped reason=empty_path")
		return
	}
	log.Printf("[project_search] HideTask requested path=%q", projectPath)
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		log.Printf("[project_search] HideTask skipped path=%q reason=memory_store_unavailable", projectPath)
		return
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		log.Printf("[project_search] HideTask skipped path=%q reason=project_index_unavailable", projectPath)
		return
	}
	// A hidden expert task must not keep owning the shared expert session.
	// Resolve the plan before the row becomes invisible.
	expertID, nextExpertTaskPath, liveExpertTask := a.expertTaskRetirement(projectPath)
	// A copy shares the workspace with its source. Tombstone and release the
	// lease only when this row is the last visible one, so hiding the copy
	// cannot unmount the original.
	a.releaseCloudWorkspaceIfLastRow(projectPath)
	pi.SetHidden(projectPath, true)
	// Soft-hide would leave ResumeCloudWorkspaceTask pointing at this path
	// (the task dir still exists). Drop the 1:1 bind so a later open can create a replacement.
	forgetCloudWorkspaceTaskByPath(projectPath)
	log.Printf("[project_search] HideTask hidden path=%q", projectPath)
	a.cancelProjectTaskLoop(projectPath)
	if liveExpertTask {
		// The hidden task is no longer reachable; keep its conversation on its
		// own project session, then hand the shared session to the next task.
		a.archiveExpertSessionMemory(expertID, projectPath)
		a.retireExpertTaskSession(expertID, nextExpertTaskPath)
	}
	a.emitProjectIndexChanged(projectPath)
	// The deleted signal must precede the close signal: it tells the frontend
	// to remove transient tab/history state without recreating an archived
	// backend session through its ordinary close handler.
	a.emitProjectTaskDeleted(projectPath)
	a.emitProjectTaskClosed(projectPath)
}

// deleteTaskDurableStarted runs after DeleteTask has released
// tabWorkingDirMu and before session rows, memory, and the task directory
// are removed. Tests block here to prove other directory calls are not
// stuck behind that cleanup.
var deleteTaskDurableStarted func()

func taskLifecycleLock(projectPath string) func() {
	key := normalizeRecentTaskPathKey(projectPath)
	if key == "" {
		return nil
	}
	return taskLifecycleLocks.lock(key)
}

// tabConversationLock returns the stripe that serializes one tab's durable
// conversation read-modify-write. Callers hold tabWorkingDirMu (shared RLock
// for ordinary saves, exclusive Lock for lifecycle operations).
func (a *App) tabConversationLock(tabID string) *sync.Mutex {
	tabID = strings.TrimSpace(tabID)
	var h uint32 = 2166136261
	for i := 0; i < len(tabID); i++ {
		h ^= uint32(tabID[i])
		h *= 16777619
	}
	return &a.tabConversationLocks[h%uint32(len(a.tabConversationLocks))]
}

func (a *App) noteProjectTaskDeleting(projectPath string) {
	if a == nil {
		return
	}
	key := normalizeRecentTaskPathKey(projectPath)
	if key == "" {
		return
	}
	a.deletingProjectTasks.Store(key, struct{}{})
}

func (a *App) projectTaskDeleting(projectPath string) bool {
	if a == nil {
		return false
	}
	key := normalizeRecentTaskPathKey(projectPath)
	if key == "" {
		return false
	}
	_, ok := a.deletingProjectTasks.Load(key)
	return ok
}

func (a *App) noteDeletingProjectTab(tabID string) {
	if a == nil {
		return
	}
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return
	}
	a.deletingProjectTabs.Store(tabID, struct{}{})
}

func (a *App) projectTabDeleting(tabID string) bool {
	if a == nil {
		return false
	}
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return false
	}
	_, ok := a.deletingProjectTabs.Load(tabID)
	return ok
}

func (a *App) clearDeletingProjectTab(tabID string) {
	if a == nil {
		return
	}
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return
	}
	a.deletingProjectTabs.Delete(tabID)
}

// deleteTaskBeforeExpertTabRelease runs after the expert session file has been
// removed and before the shared expert tab id is cleared. Tests flush here to
// prove that flush cannot recreate the file.
var deleteTaskBeforeExpertTabRelease func()

// DeleteTask permanently removes a task and all state scoped to it. Unlike
// HideTask (used for recoverable rollback), this makes a later launch through
// onboarding or a shortcut a genuinely new task. Cloud workspaces stay on Hub
// until the user deletes the workspace itself from the management dialog.
func (a *App) DeleteTask(projectPath string) error {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("project path is required")
	}
	// 排队中的合成路径没有落盘目录（P2-1）：删除它只会取消排队，绝不能
	// 把相对路径当真实项目目录去清理。
	if bubaoQueuePathIsQueued(projectPath) {
		if a != nil {
			a.bubaoQueueCancelQueuedView(projectPath)
		}
		return nil
	}
	log.Printf("[project_search] DeleteTask requested path=%q", projectPath)
	// A copy of an unconfigured task executes in the source workspace/, which
	// lives outside the copy's own task directory. Remember it so the last
	// remaining user can remove that leftover folder.
	sharedExecDir := normalizeProjectSessionPath(a.recentTaskWorkingDir(projectPath))
	if sharedExecDir == "" {
		sharedExecDir = normalizeProjectSessionPath(a.managedTaskExecutionDirForDisplay(projectPath))
	}
	a.releaseCloudWorkspaceIfLastRow(projectPath)
	forgetCloudWorkspaceTaskByPath(projectPath)
	// Expert tasks keep their agent session under "desktop-user:expert:<id>"
	// rather than the task's project path. Resolve the retirement plan BEFORE
	// the record is deleted below, so the expert session can be purged too.
	// Several tasks of one expert share the expert tab, but only the newest
	// visible row owns its conversation; deleting an older task leaves the
	// live session alone.
	expertID, nextExpertTaskPath, liveExpertTask := a.expertTaskRetirement(projectPath)
	assistantTabType := a.assistantTabTypeForTaskPath(projectPath)
	ownerID := projectSessionOwnerID(projectPath)
	taskExpertUser := ""
	if taskExpertID := a.expertIDForTaskPath(projectPath); taskExpertID != "" {
		taskExpertUser = expertTaskSessionUserID(taskExpertID, projectPath)
	}

	// The tombstone is the only lifecycle work that has to precede the waits.
	// CancelSessionForUser blocks until the turn unwinds, and the memory rescan
	// plus the task-directory removal are the multi-minute part. Neither may
	// sit on tabWorkingDirMu: every other task's open, save, and directory read
	// queues behind that lock. The per-task lock serializes this tombstone with
	// durable task-state writers for the same path without blocking other tasks.
	func() {
		lifecycle := taskLifecycleLock(projectPath)
		if lifecycle != nil {
			defer lifecycle()
		}
		a.tabWorkingDirMu.Lock()
		defer a.tabWorkingDirMu.Unlock()
		a.noteProjectTaskDeleting(projectPath)
		// The expert tab file carries no project path. Note its id before the
		// cancel wait, or a flush during that wait writes the deleted transcript
		// back after DeleteSession.
		if liveExpertTask && expertID != "" {
			a.noteDeletingProjectTab(expertTabSessionID(expertID))
		}
	}()

	// Dismiss before dropping the record so a concurrent EnsureAssistantTabTask
	// cannot mint a replacement VS Code / ACP row in the gap.
	if assistantTabType == assistantTabACPType {
		a.dismissAssistantTabType(assistantTabACPType)
	}
	var errs []error
	// Stop anything that could write task state back while it is removed.
	// This wait stays off tabWorkingDirMu; a stuck turn must not freeze
	// every other tab's directory read.
	a.cancelProjectTaskLoop(projectPath)
	handler := a.imHandler
	if handler == nil {
		if hub := a.hubClient(); hub != nil {
			handler = hub.currentIMHandler()
		}
	}
	if handler != nil {
		_, _ = handler.CancelSessionForUser(ownerID)
		if handler.memory != nil {
			handler.memory.Clear(ownerID)
		}
		handler.clearPerUserSessionState(ownerID)
		handler.clearCodingWorkflowRemoteCreds(ownerID)
		// Adapters retain project-scoped document bridge state independently of
		// the workflow store, so a deleted task must not keep one alive.
		handler.workflowV2Adapters.Delete(ownerID)
		// Stop this task's own expert session. Another task of the same expert
		// has a different key and keeps running.
		if taskExpertID := a.expertIDForTaskPath(projectPath); taskExpertID != "" {
			taskUser := expertTaskSessionUserID(taskExpertID, projectPath)
			if taskUser != "" && taskUser != ownerID {
				_, _ = handler.CancelSessionForUser(taskUser)
				if handler.memory != nil {
					handler.memory.Clear(taskUser)
				}
				handler.clearPerUserSessionState(taskUser)
			}
		}
	}
	// The project owner is also the key for frozen prompt snapshots, event
	// routing, and other process-local state. Clear it even if the IM handler
	// has not been initialized, so a newly-created task at the same path cannot
	// inherit a deleted task's transient context.
	if handler != nil {
		handler.frozenMemorySnapshots.Delete(ownerID)
		handler.snapshotInitialized.Delete(ownerID)
		handler.snapshotWarmInflight.Delete(ownerID)
		handler.snapshotEpoch.Delete(ownerID)
	}
	// clearPerUserSessionState only cancels workflows and is unavailable when
	// the message handler has not been initialized. Delete the durable workflow
	// state here as well: a removed task must not leave a terminal workflow row
	// that can surface in a later task list or shortcut launch.
	if a.workflowEngine != nil {
		if err := a.workflowEngine.CancelWorkflow(ownerID); err != nil {
			errs = append(errs, fmt.Errorf("delete task legacy workflow: %w", err))
		}
	}
	if a.workflowV2 != nil && a.workflowV2.machine != nil {
		if err := a.workflowV2.machine.DeleteState(ownerID); err != nil {
			errs = append(errs, fmt.Errorf("delete task workflow: %w", err))
		}
	}
	// Expert task sessions live outside the project-path cleanup above: the
	// conversation memory is keyed by the expert owner id and the tab session
	// file carries no project path. Without this, recreating the expert would
	// resurrect the deleted task's memory.
	expertOwner := ""
	if liveExpertTask {
		expertOwner = expertSessionUserID(expertID)
		if handler != nil {
			_, _ = handler.CancelSessionForUser(expertOwner)
			if handler.memory != nil {
				handler.memory.Clear(expertOwner)
			}
			handler.clearPerUserSessionState(expertOwner)
			handler.clearCodingWorkflowRemoteCreds(expertOwner)
			handler.workflowV2Adapters.Delete(expertOwner)
			handler.frozenMemorySnapshots.Delete(expertOwner)
			handler.snapshotInitialized.Delete(expertOwner)
			handler.snapshotWarmInflight.Delete(expertOwner)
			handler.snapshotEpoch.Delete(expertOwner)
		}
		if a.workflowV2 != nil && a.workflowV2.machine != nil {
			if err := a.workflowV2.machine.DeleteState(expertOwner); err != nil {
				errs = append(errs, fmt.Errorf("delete expert task workflow: %w", err))
			}
		}
	}
	// Map updates are the critical section. A picker that was queued behind
	// the tombstone lock observes the delete and must not publish a directory
	// for this task. The session file and the task directory come next,
	// outside the lock.
	a.tabWorkingDirMu.Lock()
	if liveExpertTask {
		a.sessionEventScopeIDs.Delete(expertOwner)
		a.assistantSessionWorkingDirs.Delete(expertOwner)
		a.tabWorkingDirOverrides.Delete(expertTabSessionID(expertID))
		a.expertSessionTaskPaths.Delete(expertOwner)
		a.expertTabSessionOwners.Delete(expertTabSessionID(expertID))
	}
	if taskExpertUser != "" {
		a.sessionEventScopeIDs.Delete(taskExpertUser)
		a.assistantSessionWorkingDirs.Delete(taskExpertUser)
		a.expertSessionTaskPaths.Delete(taskExpertUser)
	}
	a.sessionEventScopeIDs.Delete(ownerID)
	a.assistantSessionWorkingDirs.Delete(ownerID)
	a.tabProjectPaths.Range(func(tabID, value any) bool {
		path, _ := value.(string)
		if normalizeProjectSessionPath(path) != projectPath {
			return true
		}
		if id, _ := tabID.(string); id != "" {
			a.noteDeletingProjectTab(id)
			a.expertTabSessionOwners.Delete(id)
		}
		a.tabProjectPaths.Delete(tabID)
		a.tabWorkingDirOverrides.Delete(tabID)
		return true
	})
	removedOwners := map[string]struct{}{ownerID: {}, expertOwner: {}, taskExpertUser: {}}
	a.expertTabSessionOwners.Range(func(key, value any) bool {
		owner, _ := value.(string)
		if _, removed := removedOwners[owner]; removed {
			if tabID, _ := key.(string); tabID != "" {
				a.expertTabSessionOwners.Delete(tabID)
			}
		}
		return true
	})
	a.tabWorkingDirMu.Unlock()
	if deleteTaskDurableStarted != nil {
		deleteTaskDurableStarted()
	}
	if liveExpertTask {
		if err := a.ensureProjectTabSessionPersist().DeleteSession(expertTabSessionID(expertID)); err != nil {
			errs = append(errs, fmt.Errorf("delete expert tab session: %w", err))
		}
		// The next task of this expert becomes the live one. Put its archived
		// transcript back on the shared session so opening it is not blank.
		if nextExpertTaskPath != "" {
			a.restoreExpertConversationFrom(expertID, nextExpertTaskPath)
		}
	}

	a.ensureMemoryStore()
	if a.memoryStore != nil {
		// Drop the sidebar row before the entry delete. The rescan is
		// asynchronous; ForgetProject keeps that rescan from putting the row
		// back, so this call does not wait for it.
		if pi := a.memoryStore.ProjectIndex(); pi != nil {
			pi.ForgetProject(projectPath)
			pi.ClearTaskPrefs(projectPath)
		}
		if _, err := a.memoryStore.DeleteProjectEntriesUnwaited(projectPath); err != nil {
			errs = append(errs, fmt.Errorf("delete task memory: %w", err))
		}
	}
	// Session files go next. Close and save can run during this window; the
	// project-path and tab-id tombstones are what keep them from writing the
	// deleted task back.
	if _, err := a.ensureProjectTabSessionPersist().DeleteProjectSessions(projectPath); err != nil {
		errs = append(errs, err)
	}
	// Synthetic task directories are app-owned state. Never delete a user
	// project or a remote working directory. A copy of an unconfigured task
	// keeps using this task's workspace/ folder, so that directory stays.
	if a.isManagedRecentTaskWorkspacePath(projectPath) {
		root := normalizeRecentTaskPathKey(filepath.Join(a.GetDataDir(), "tasks"))
		key := normalizeRecentTaskPathKey(projectPath)
		if root != "" && strings.HasPrefix(key, root+"/") {
			if err := a.removeManagedTaskDir(projectPath); err != nil {
				errs = append(errs, fmt.Errorf("delete task workspace: %w", err))
			}
		}
	}
	// 任务没了 → 它的画像退休：结论汇总进桌面主档案，本体回收（§19.120）。
	//
	// **只在任务目录真的不在了才做**：目录还在（用户项目、复制出来的任务）
	// 的话，同一个工作目录的任务是同一个身份，画像留着。
	//
	// **退休失败不把删除变成失败**：任务已经删掉了，画像退休失败只记日志
	// —— 启动时的扫描会把它再收一次（孤儿还在那儿）。
	if _, statErr := os.Stat(projectPath); statErr != nil {
		if err := a.retireTaskUserModel(ownerID); err != nil {
			log.Printf("[project_search] retire task user model failed owner=%q: %v", ownerID, err)
		}
	}
	// The shared sandbox is not inside this task directory. Once no record and
	// no other task still use the managed folder that contains it, remove it.
	if sharedExecDir != "" && !pathWithinDir(projectPath, sharedExecDir) {
		if err := a.removeOrphanManagedTaskDir(sharedExecDir); err != nil {
			errs = append(errs, fmt.Errorf("delete shared task workspace: %w", err))
		}
	}
	if assistantTabType == assistantTabACPType {
		a.purgeAutoACPAssistantTabTasks(projectPath)
	}
	a.emitProjectIndexChanged(projectPath)
	// Match HideTask's ordering: the deleted signal must precede the close
	// signal so AI panel listeners discard the project's tabs and local caches
	// instead of persisting an archived session for a permanently removed task.
	a.emitProjectTaskDeleted(projectPath)
	// Expert history is not path-keyed; tell the UI to drop expert tab caches
	// too. Only the task that owned the live session may close that tab: an
	// older task is just its own project transcript. When another task took
	// over the shared session, use the retire signal so the frontend does not
	// clear the promoted conversation from the backend session.
	if liveExpertTask {
		if nextExpertTaskPath != "" {
			a.emitExpertTaskRetired(expertID)
		} else {
			a.emitExpertTaskDeleted(expertID)
		}
	}
	a.emitProjectTaskClosed(projectPath)
	if deleteTaskBeforeExpertTabRelease != nil {
		deleteTaskBeforeExpertTabRelease()
	}
	// The next task of this expert reuses the same tab id. Clear it only after
	// the deleted transcript is gone, so a flush in this window cannot recreate
	// that file, and a flush after return still can.
	if liveExpertTask && expertID != "" {
		a.clearDeletingProjectTab(expertTabSessionID(expertID))
	}
	return errors.Join(errs...)
}

// assistantTabTypeForTaskPath returns the secondary-tab type (e.g. "acp") when
// the task was created by EnsureAssistantTabTask, else "".
func (a *App) assistantTabTypeForTaskPath(projectPath string) string {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ""
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ""
	}
	rec := pi.Get(projectPath)
	if rec != nil {
		if tabType := assistantTabTypeFromTags(rec.Tags); tabType != "" {
			return tabType
		}
		if isAutoACPAssistantTabRecord(*rec) {
			return assistantTabACPType
		}
	}
	taskFile := filepath.Join(projectPath, "task.md")
	content, err := os.ReadFile(taskFile)
	if err == nil && isAutoACPAssistantTabContent(string(content)) {
		return assistantTabACPType
	}
	if (err != nil || strings.TrimSpace(string(content)) == "") && isAutoACPAssistantTabDirName(projectPath) {
		return assistantTabACPType
	}
	return ""
}

// purgeAutoACPAssistantTabTasks removes leftover VS Code / ACP clones so a
// later GUI restart cannot recover a deleted sidebar row from disk or from a
// compressor-merged identity entry that still carries another vs-code-acp dir.
func (a *App) purgeAutoACPAssistantTabTasks(alreadyDeleted string) {
	if a == nil {
		return
	}
	alreadyDeleted = normalizeProjectSessionPath(alreadyDeleted)
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return
	}
	pi := a.memoryStore.ProjectIndex()
	seen := map[string]bool{}
	if alreadyDeleted != "" {
		seen[alreadyDeleted] = true
	}
	var purged []string
	purgePath := func(path string) {
		path = normalizeProjectSessionPath(path)
		if path == "" || seen[path] {
			return
		}
		seen[path] = true
		_, _ = a.memoryStore.DeleteProjectEntries(path)
		if pi != nil {
			pi.ClearTaskPrefs(path)
		}
		if a.isManagedRecentTaskWorkspacePath(path) {
			_ = os.RemoveAll(path)
		}
		_, _ = a.ensureProjectTabSessionPersist().DeleteProjectSessions(path)
		purged = append(purged, path)
	}
	if pi != nil {
		for _, rec := range pi.ListAllMatching(func(candidate memory.ProjectRecord) bool {
			return isAutoACPAssistantTabRecord(candidate)
		}) {
			purgePath(rec.ProjectPath)
		}
	}
	tasksRoot := filepath.Join(a.GetDataDir(), "tasks")
	if entries, err := os.ReadDir(tasksRoot); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || entry.Name() == managedTaskDeletingDirName {
				continue
			}
			taskDir := normalizeProjectSessionPath(filepath.Join(tasksRoot, entry.Name()))
			if seen[taskDir] || !isAutoACPAssistantTabDirName(taskDir) {
				continue
			}
			content, readErr := os.ReadFile(filepath.Join(taskDir, "task.md"))
			if readErr != nil && !os.IsNotExist(readErr) {
				continue
			}
			if len(content) > 0 && !isAutoACPAssistantTabTask(taskDir, string(content)) {
				continue
			}
			purgePath(taskDir)
		}
	}
	for _, path := range purged {
		a.emitProjectTaskDeleted(path)
		a.emitProjectTaskClosed(path)
	}
}

// expertIDForTaskPath returns the expert id when the task record at
// projectPath is an expert task (tagged with taskSourceExpertPrefix), else "".
func (a *App) expertIDForTaskPath(projectPath string) string {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ""
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ""
	}
	rec := pi.Get(projectPath)
	if rec == nil {
		return ""
	}
	for _, tag := range rec.Tags {
		tag = strings.TrimSpace(tag)
		if strings.HasPrefix(tag, taskSourceExpertPrefix) {
			return strings.TrimSpace(strings.TrimPrefix(tag, taskSourceExpertPrefix))
		}
	}
	return ""
}

// switchCurrentProjectByPath updates config.CurrentProject to match the
// given project path. If the path matches an existing ProjectConfig entry,
// that entry's ID becomes CurrentProject. If no match is found (e.g. the
// project was discovered from memory but not in the config list), the
// config is not modified — GetCurrentProjectPath() will fall back to the
// first project in the list, which is acceptable.
//
// Returns the updated config on success (for event emission), or nil if
// no change was needed or an error occurred.
//
// This patches only current_project so concurrent config changes are preserved.
func (a *App) switchCurrentProjectByPath(projectPath string) *corelib.AppConfig {
	if projectPath == "" {
		return nil
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		log.Printf("[project_search] switchCurrentProjectByPath: LoadConfig failed: %v", err)
		return nil
	}

	cleanTarget := filepath.Clean(projectPath)
	for _, p := range cfg.Projects {
		if strings.EqualFold(filepath.Clean(p.Path), cleanTarget) {
			if cfg.CurrentProject == p.Id {
				return nil // already current, no-op
			}
			patched, err := a.PatchConfigFields(map[string]interface{}{"current_project": p.Id})
			if err != nil {
				log.Printf("[project_search] switchCurrentProjectByPath: PatchConfigFields failed: %v", err)
				return nil
			}
			log.Printf("[project_search] switchCurrentProjectByPath: switched to project %q (id=%s)", p.Name, p.Id)
			return &patched
		}
	}
	log.Printf("[project_search] switchCurrentProjectByPath: no matching project config for path %q", projectPath)
	return nil
}

// lastPathComponent returns the last directory component of a path.
func lastPathComponent(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			if i < len(p)-1 {
				return p[i+1:]
			}
		}
	}
	return p
}

// ---------------------------------------------------------------------------
// ArchiveProject triggers the full archive flow for a project:
//  1. Collect project entries from memory
//  2. LLM summarize into experience
//  3. Save experience as globally-recallable project_knowledge
//  4. Mark project as archived in ProjectIndex
//
// This is a Wails binding method called from the frontend context menu.
func (a *App) ArchiveProject(projectPath string) (*ArchiveResult, error) {
	if projectPath == "" {
		return nil, fmt.Errorf("project path is required")
	}

	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return nil, fmt.Errorf("记忆系统未初始化")
	}

	pi := a.memoryStore.ProjectIndex()

	// Several tasks of one expert share one expert tab. Archiving the task
	// that owns the live session must retire that session, exactly like
	// deleting it; an older task is just a project row. Resolve this before
	// ArchiveService marks the row archived.
	expertID, nextExpertTaskPath, liveExpertTask := a.expertTaskRetirement(projectPath)
	if liveExpertTask {
		// Keep the archived task's conversation on its own project session
		// before the shared expert session moves on to the next task.
		a.archiveExpertSessionMemory(expertID, projectPath)
	}

	// Get the LLM caller from the IMMessageHandler (may be nil if not ready).
	var llmCaller archiveLLMCaller
	handler := a.ensureLocalIMHandler()
	if handler != nil {
		llmCaller = handler
	}

	svc := NewArchiveService(a.memoryStore, llmCaller, pi)
	result, err := svc.Archive(context.Background(), ArchiveRequest{
		ProjectPath: projectPath,
	})
	if err != nil {
		return nil, err
	}

	// Flush memory store to persist the archived state and experience entry.
	if flushErr := a.memoryStore.Flush(); flushErr != nil {
		log.Printf("[ArchiveProject] flush failed: %v", flushErr)
	}

	log.Printf("[ArchiveProject] path=%q archived=%v experience=%v",
		projectPath, result.Archived, result.ExperienceExtracted)
	a.emitProjectIndexChanged(projectPath)
	if result.Archived {
		a.cancelProjectTaskLoop(projectPath)
		a.emitProjectTaskClosed(projectPath)
		log.Printf("[ArchiveProject] emitted task close path=%q", projectPath)
		if liveExpertTask {
			a.retireExpertTaskSession(expertID, nextExpertTaskPath)
		}
	}

	return result, nil
}

// retireExpertTaskSession closes the shared expert session that belonged to a
// task the user removed, archived or hid, and promotes the next task of the
// same expert, if any. The task's own transcript was archived before this
// call, so the shared session must not keep pointing at a row that can no
// longer be continued.
//
// resetExpertConversation cancels the running turn and waits for it to unwind
// (up to 30s). That wait must never happen while tabWorkingDirMu is held: a
// stuck turn would block every tab's directory read/write for the whole
// timeout. Only the short session-file and map updates below hold the lock.
func (a *App) retireExpertTaskSession(expertID, nextProjectPath string) {
	if a == nil {
		return
	}
	expertID = strings.TrimSpace(expertID)
	if expertID == "" {
		return
	}
	// Cancels the turn and clears the transcript outside the directory lock.
	a.resetExpertConversation(expertID)
	a.tabWorkingDirMu.Lock()
	if nextProjectPath != "" {
		a.restoreExpertConversationFrom(expertID, nextProjectPath)
	}
	a.sessionEventScopeIDs.Delete(expertSessionUserID(expertID))
	a.tabWorkingDirMu.Unlock()
	if nextProjectPath == "" {
		// No task takes over. The session is genuinely empty, so the frontend
		// may drop its caches and the backend files stay cleared.
		a.emitExpertTaskDeleted(expertID)
		return
	}
	// The removed task no longer owns the expert tab. Drop the open tab and
	// its UI cache without clearing the backend session: the promoted task's
	// conversation now lives there.
	a.emitExpertTaskRetired(expertID)
}

// expertTaskRetirement resolves how a task leaving the list must affect the
// shared expert session. A copy never owns it, and an older task of an expert
// needs no session work. Only the live (newest visible) task returns live=true,
// together with the task that should take over the session.
func (a *App) expertTaskRetirement(projectPath string) (expertID, nextProjectPath string, live bool) {
	if a == nil || a.projectHasTaskCopyTag(projectPath) {
		return "", "", false
	}
	expertID = a.expertIDForTaskPath(projectPath)
	if expertID == "" || !a.isLiveExpertTaskPath(projectPath, expertID) {
		return "", "", false
	}
	return expertID, a.nextVisibleExpertTaskPath(projectPath, expertID), true
}

// GetArchivedExperience retrieves the archived experience summary for a project.
// Returns the experience text if found, or an empty string if no archived
// experience exists for the given project path.
// This is a Wails binding method called from the frontend read-only panel.
func (a *App) GetArchivedExperience(projectPath string) (string, error) {
	if projectPath == "" {
		return "", fmt.Errorf("project path is required")
	}

	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return "", fmt.Errorf("记忆系统未初始化")
	}

	// Search for the archived_experience entry matching this project path.
	a.memoryStore.RLock()
	defer a.memoryStore.RUnlock()

	normalizedPath := strings.ToLower(strings.ReplaceAll(projectPath, "\\", "/"))

	for _, e := range a.memoryStore.Entries() {
		cat := memory.MapToCanonical(e.Category)
		if cat != memory.CategoryProjectKnowledge {
			continue
		}
		// Check for "archived_experience" tag + matching project path in tags.
		hasArchiveTag := false
		hasPathTag := false
		for _, tag := range e.Tags {
			if tag == "archived_experience" {
				hasArchiveTag = true
			}
			normalizedTag := strings.ToLower(strings.ReplaceAll(tag, "\\", "/"))
			if normalizedTag == normalizedPath {
				hasPathTag = true
			}
		}
		if hasArchiveTag && hasPathTag {
			return e.Content, nil
		}
	}

	return "", nil
}

// ---------------------------------------------------------------------------
// Project Tab Session Wails Bindings
// ---------------------------------------------------------------------------

// CreateProjectTabSession creates a new project tab session entry in the index
// and returns a short open notice. The frontend ignores this string; warehouse
// recall for the resume card is LoadProjectContext, not this binding.
func (a *App) CreateProjectTabSession(tabID, projectPath string) string {
	tabID = strings.TrimSpace(tabID)
	rawProjectPath := strings.TrimSpace(projectPath)
	projectPath = normalizeProjectSessionPath(projectPath)
	if tabID == "" || projectPath == "" {
		return ""
	}
	if rawProjectPath != projectPath {
		log.Printf("[CreateProjectTabSession] normalized project path tab=%q raw=%q normalized=%q", tabID, rawProjectPath, projectPath)
	}
	if a.projectTabDeleting(tabID) || a.projectTaskDeleting(projectPath) || a.isProjectTaskClosed(projectPath) {
		log.Printf("[CreateProjectTabSession] skipped closed task tab=%q project=%q", tabID, projectPath)
		return ""
	}
	// Session creation, close, deletion and directory updates mutate the same
	// session file and runtime maps. Keep them as one lifecycle transaction.
	a.tabWorkingDirMu.Lock()
	defer a.tabWorkingDirMu.Unlock()
	// DeleteTask releases the lock before the session file is gone. A create
	// that queued behind the tombstone must not write that file back.
	if a.projectTabDeleting(tabID) || a.projectTaskDeleting(projectPath) {
		log.Printf("[CreateProjectTabSession] skipped deleting task tab=%q project=%q", tabID, projectPath)
		return ""
	}
	persist := a.ensureProjectTabSessionPersist()

	// Cache the tabID → projectPath mapping in memory for fast lookup.
	a.tabProjectPaths.Store(tabID, projectPath)
	projectName := a.projectTabDisplayName(projectPath)
	a.ensureRecentTaskWorkspace(projectPath, projectName)

	// Check if session already exists on disk — read lightweight metadata first
	// so reopening an existing tab does not load & reconstruct its entire
	// conversation just to discard it.
	existingMeta, err := persist.LoadSessionMeta(tabID)
	if err == nil && existingMeta != nil {
		needsSnapshotAdopt := hasCloudWorkspaceSessionSnapshot(persist, projectPath, tabID)
		var aligned bool
		if needsSnapshotAdopt {
			existing, loadErr := persist.LoadSession(tabID)
			if loadErr == nil && existing != nil {
				adopted := adoptCloudWorkspaceSessionSnapshot(persist, existing, projectPath)
				seeded := a.seedCloudWorkspaceTabWorkingDir(existing, projectPath)
				aligned = a.alignCodingSessionWorkingDir(existing, projectPath)
				if seeded || adopted || aligned {
					if saveErr := persist.SaveSession(existing); saveErr != nil {
						log.Printf("[CreateProjectTabSession] restore sidecar session failed: %v", saveErr)
						return ""
					}
				}
				existingMeta.WorkingDir = existing.WorkingDir
				dropCloudWorkspaceRestoreSnapshot(persist, tabID, projectPath)
			}
		} else {
			seeded := a.seedCloudWorkspaceTabWorkingDir(existingMeta, projectPath)
			// A coding task's working_dir tag is the execution directory. The
			// session file is a cache of that tag; a stale cache is rewritten
			// before it is published. A chat session keeps its own directory.
			aligned = a.alignCodingSessionWorkingDir(existingMeta, projectPath)
			if seeded || aligned {
				if saveErr := persist.UpdateSessionWorkingDir(tabID, existingMeta.WorkingDir); saveErr != nil {
					log.Printf("[CreateProjectTabSession] update session working dir failed: %v", saveErr)
					return ""
				}
			}
		}
		if aligned {
			// The in-memory override is the same cache. Drop it so the bind
			// publishes the directory just written to the session file.
			a.tabWorkingDirOverrides.Delete(tabID)
		}
		a.bindAssistantTabWorkingDirWithMetaLocked(tabID, projectSessionOwnerID(projectPath), existingMeta)
		a.upsertProjectTabIndexEntry(persist, tabID, projectPath, time.Now())
		return fmt.Sprintf("已恢复项目会话：%s", projectName)
	}

	// Create or un-archive single session entry in the index without rewriting all rows.
	now := time.Now()
	agentMode, remoteHost, remoteSafety := a.projectTabIndexCodingMetadata(projectPath)
	if err := persist.UpsertIndexEntry(TabIndexEntry{
		ID:           tabID,
		Type:         "project",
		Title:        projectName,
		ProjectPath:  projectPath,
		AgentMode:    agentMode,
		RemoteHost:   remoteHost,
		RemoteSafety: remoteSafety,
		LastActiveAt: now.Unix(),
		Archived:     false,
	}); err != nil {
		log.Printf("[CreateProjectTabSession] UpsertIndexEntry failed: %v", err)
	}

	// An existing session returned above owns its private override. For this new
	// session, seed the tab from the task's configured working directory rather
	// than falling back to the main assistant workspace. A coding tab with no
	// stored directory inherits the current working directory and binds it, so
	// identity (task dir) cannot become a hidden work root.
	workingDir := a.recentTaskWorkingDir(projectPath)
	if workingDir == "" && agentMode == taskCodingDevTag {
		// Bind only. Live exec follows EffectiveWorkingDirForOwner; do not Flush
		// the project index while tabWorkingDirMu is held.
		workingDir = a.currentTaskManagementWorkingDir()
	}
	if cloudDir := a.cloudWorkspaceExecutionDir(projectPath); cloudDir != "" && (workingDir == "" || !cloudWorkspacePathInsideRoot(cloudDir, workingDir)) {
		workingDir = cloudDir
	}
	session := &TabSessionData{
		TabID:        tabID,
		ProjectPath:  projectPath,
		WorkingDir:   workingDir,
		Conversation: []interface{}{},
		ScrollTop:    0,
		InputText:    "",
		CreatedAt:    now.UTC().Format(time.RFC3339),
		LastActiveAt: now.UTC().Format(time.RFC3339),
	}
	// This tab is a new view of the same task. Start it from the transcript
	// the task already has, including turns folded out of the hot tail, so
	// the empty file cannot become the latest session. An explicit clear
	// stays empty.
	if prior, priorErr := persist.LoadLatestSessionForProject(projectPath); priorErr == nil && prior != nil && prior.ConversationClearedAt == 0 {
		if conversation := transcriptForTabSession(persist, projectPath); len(conversation) > 0 {
			session.Conversation = conversation
		}
		if archive, archiveErr := persist.LoadConversationViewArchive(prior.TabID); archiveErr == nil && len(archive) > 0 {
			if saveErr := persist.SaveConversationViewArchive(tabID, archive); saveErr != nil {
				log.Printf("[CreateProjectTabSession] copy transcript archive tab=%s project=%q err=%v", tabID, projectPath, saveErr)
			}
		}
	}
	adoptCloudWorkspaceSessionSnapshot(persist, session, projectPath)
	// A forked task's first tab starts empty. Seed it from the transcript the
	// fork staged, otherwise this newer empty session hides the copied history
	// from restore and the scroll-back archive starts empty.
	if a.projectHasStagedTaskTranscript(projectPath) {
		if seed := a.stagedTaskTranscriptForNewTab(persist, projectPath); seed != nil && sessionSnapshotHasUserTurn(seed.Conversation) {
			session.Conversation = append([]interface{}(nil), seed.Conversation...)
		}
		if archive, archiveErr := persist.LoadConversationViewArchive(taskCopyArchiveTabID(projectPath)); archiveErr == nil && len(archive) > 0 {
			if saveErr := persist.SaveConversationViewArchive(tabID, archive); saveErr != nil {
				log.Printf("[CreateProjectTabSession] copy archive tab=%s project=%q err=%v", tabID, projectPath, saveErr)
			}
		}
	}
	if err := persist.SaveSession(session); err != nil {
		log.Printf("[CreateProjectTabSession] SaveSession failed: %v", err)
		return ""
	}
	dropCloudWorkspaceRestoreSnapshot(persist, tabID, projectPath)
	// Publish the task-provided directory only after it is durable, so the
	// ProjectDirBar and the first assistant message resolve the same directory.
	a.bindAssistantTabWorkingDirWithMetaLocked(tabID, projectSessionOwnerID(projectPath), session)

	return fmt.Sprintf("已打开项目：%s\n%s\n\n请问需要我做什么？", projectName, projectPath)
}

func (a *App) projectTabDisplayName(projectPath string) string {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return "Task"
	}
	a.ensureMemoryStore()
	if a.memoryStore != nil {
		if pi := a.memoryStore.ProjectIndex(); pi != nil {
			if name := strings.TrimSpace(pi.GetDisplayName(projectPath)); name != "" {
				return normalizeRecentTaskName(name)
			}
		}
	}
	if name := normalizeRecentTaskName(stripTaskDirTimestampSuffix(lastPathComponent(projectPath))); name != "" {
		return name
	}
	return "Task"
}

func (a *App) upsertProjectTabIndexEntry(persist *ProjectTabSessionPersist, tabID, projectPath string, now time.Time) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if persist == nil || strings.TrimSpace(tabID) == "" || projectPath == "" {
		return
	}
	projectName := a.projectTabDisplayName(projectPath)
	agentMode, remoteHost, remoteSafety := a.projectTabIndexCodingMetadata(projectPath)
	if err := persist.UpsertIndexEntry(TabIndexEntry{
		ID:           tabID,
		Type:         "project",
		Title:        projectName,
		ProjectPath:  projectPath,
		AgentMode:    agentMode,
		RemoteHost:   remoteHost,
		RemoteSafety: remoteSafety,
		LastActiveAt: now.Unix(),
		Archived:     false,
	}); err != nil {
		log.Printf("[CreateProjectTabSession] UpsertIndexEntry failed: %v", err)
	}
}

// projectTabIndexCodingMetadata returns presentation metadata for a persisted
// tab. The task record remains authoritative; the index only prevents a
// restored remote diagnosis tab from briefly behaving like ordinary chat while
// its first status refresh is still in flight.
func (a *App) projectTabIndexCodingMetadata(projectPath string) (agentMode, remoteHost, remoteSafety string) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return "", "", ""
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return "", "", ""
	}
	rec := a.memoryStore.ProjectIndex().Get(projectPath)
	if rec == nil {
		return "", "", ""
	}
	switch codingModeForProjectRecord(*rec) {
	case taskRemoteCodingDevTag:
		remoteHost, _, _, _ = a.remoteCodingMetaFromTaskTags(projectPath)
		if projectRecordHasTag(*rec, taskSourceRemoteOpsDiagnosisTag) {
			remoteSafety = "diagnosis"
		}
		return taskRemoteCodingDevTag, remoteHost, remoteSafety
	case taskCodingDevTag:
		return taskCodingDevTag, "", ""
	default:
		return "", "", ""
	}
}

// lookupProjectCodingMode reads the open project index without initializing it.
// found is false when the store or the row is not visible yet. An ordinary
// chat row is found with an empty mode; that is not the same as a missing row.
func (a *App) lookupProjectCodingMode(projectPath string) (mode string, found bool) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return "", false
	}
	// Read the already-open store only. The send path must not call
	// ensureMemoryStore — that takes memoryStoreMu and can init on a miss.
	a.memoryStoreMu.Lock()
	ms := a.memoryStore
	a.memoryStoreMu.Unlock()
	if ms == nil || ms.ProjectIndex() == nil {
		return "", false
	}
	rec := ms.ProjectIndex().Get(projectPath)
	if rec == nil {
		return "", false
	}
	return codingModeForProjectRecord(*rec), true
}

func (a *App) projectRecordCodingMode(projectPath string) string {
	mode, found := a.lookupProjectCodingMode(projectPath)
	if !found {
		return ""
	}
	return mode
}

func (a *App) projectPathIsCodingWorkbench(projectPath string) bool {
	return a.projectRecordCodingMode(projectPath) != ""
}

func (a *App) projectPathIsLocalCodingWorkbench(projectPath string) bool {
	return a.projectRecordCodingMode(projectPath) == taskCodingDevTag
}

func (a *App) isDesktopCodingWorkbenchSession(userID, projectPath string) bool {
	if a == nil {
		return false
	}
	// An expert task can live in a coding project directory. That tag is the
	// programming tab. The expert is a workbench only when its own session is.
	if expertIDFromUserID(userID) != "" {
		return a.imHandler != nil && a.imHandler.isPureCodingWorkbenchSession(userID)
	}
	if a.imHandler != nil && a.imHandler.isPureCodingWorkbenchSession(userID) {
		return true
	}
	return a.projectPathIsCodingWorkbench(projectPath)
}

// buildProjectTabContextMessage writes a catalog pointer for a project tab:
// titles and source paths only. Warehouse bodies stay in tools.
func (a *App) buildProjectTabContextMessage(projectPath string) string {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ""
	}

	projectName := stripTaskDirTimestampSuffix(lastPathComponent(projectPath))

	contextPath := a.recentTaskExecutionProjectPath(projectPath)
	if contextPath == "" {
		contextPath = projectPath
	}
	contextData := a.memoryStore.ProjectContextForHost(contextPath, 1)
	artifacts := contextData.TaskArtifacts
	knowledge := contextData.ProjectKnowledge

	// Merge and deduplicate by ID.
	seen := make(map[string]bool, len(artifacts)+len(knowledge))
	var entries []memory.Entry
	for _, e := range artifacts {
		if !seen[e.ID] {
			seen[e.ID] = true
			entries = append(entries, e)
		}
	}
	for _, e := range knowledge {
		if !seen[e.ID] {
			seen[e.ID] = true
			entries = append(entries, e)
		}
	}

	if len(entries) == 0 {
		return ""
	}

	scene := contextData.Scene

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("项目：%s\n路径：%s\n\n", projectName, projectPath))

	// --- Section: Recent Progress (from task_artifact entries) ---
	if len(artifacts) > 0 {
		sb.WriteString("**最近进展：**\n")
		limit := 5
		if len(artifacts) < limit {
			limit = len(artifacts)
		}
		for i := 0; i < limit; i++ {
			e := artifacts[i]
			label := projectTabCatalogLabel(e.Title, e.SourceURL)
			if label == "" {
				continue
			}
			sb.WriteString(fmt.Sprintf("- %s\n", label))
		}
		sb.WriteString("\n")
	}

	// --- Section: Key Artifact Paths ---
	artifactPaths := projectTabExtractPaths(entries)
	artifactPaths = projectTabAppendUniquePaths(artifactPaths, scene.SourceURLs)
	if len(artifactPaths) > 0 {
		sb.WriteString("**关键产出物：**\n")
		limit := 8
		if len(artifactPaths) < limit {
			limit = len(artifactPaths)
		}
		for i := 0; i < limit; i++ {
			sb.WriteString(fmt.Sprintf("- `%s`\n", artifactPaths[i]))
		}
		sb.WriteString("\n")
	}

	// --- Section: Recent Artifact Sources ---
	if len(scene.RecentArtifacts) > 0 {
		sb.WriteString("**最近产物来源：**\n")
		limit := 5
		if len(scene.RecentArtifacts) < limit {
			limit = len(scene.RecentArtifacts)
		}
		for i := 0; i < limit; i++ {
			artifact := scene.RecentArtifacts[i]
			label := projectTabCatalogLabel(artifact.Title, artifact.SourceURL)
			if label == "" {
				continue
			}
			if artifact.SourceURL != "" {
				sb.WriteString(fmt.Sprintf("- %s (%s)\n", label, projectTabSourceRefHint(artifact.SourceURL)))
			} else {
				sb.WriteString(fmt.Sprintf("- %s\n", label))
			}
		}
		sb.WriteString("\n")
	}

	// --- Section: Project Knowledge ---
	if len(knowledge) > 0 {
		sb.WriteString("**项目知识：**\n")
		limit := 3
		if len(knowledge) < limit {
			limit = len(knowledge)
		}
		for i := 0; i < limit; i++ {
			e := knowledge[i]
			label := projectTabCatalogLabel(e.Title, e.SourceURL)
			if label == "" {
				continue
			}
			sb.WriteString(fmt.Sprintf("- %s\n", label))
		}
		sb.WriteString("\n")
	}

	sb.WriteString("请问需要我继续做什么？")
	return sb.String()
}

func projectTabCatalogLabel(title, sourceURL string) string {
	if label := strings.TrimSpace(title); label != "" {
		return label
	}
	return strings.TrimSpace(sourceURL)
}

// projectTabExtractPaths extracts file paths from entry SourceURL fields and tags.
func projectTabExtractPaths(entries []memory.Entry) []string {
	seen := make(map[string]bool)
	var paths []string

	for _, e := range entries {
		// Check SourceURL first (most reliable source of artifact paths).
		if e.SourceURL != "" && looksLikeFilePathForContext(e.SourceURL) {
			if !seen[e.SourceURL] {
				seen[e.SourceURL] = true
				paths = append(paths, e.SourceURL)
			}
		}
		// Check tags for file paths (excluding the project path itself).
		for _, tag := range e.Tags {
			if looksLikeFilePathForContext(tag) && !seen[tag] {
				// Skip tags that are just the project root path.
				if strings.Contains(tag, ".") || strings.Count(tag, string([]rune{filepath.Separator})) > 3 {
					seen[tag] = true
					paths = append(paths, tag)
				}
			}
		}
	}

	return paths
}

func projectSearchArtifactFromScene(artifact memory.SceneArtifact) ProjectSearchArtifact {
	item := ProjectSearchArtifact{
		Title:        artifact.Title,
		SourceType:   artifact.SourceType,
		SourceURL:    artifact.SourceURL,
		SourceHint:   projectTabSourceHint(artifact.SourceURL),
		Preview:      artifact.Preview,
		Downloadable: projectArtifactDownloadable(artifact.SourceURL),
	}
	if !artifact.UpdatedAt.IsZero() {
		item.UpdatedAt = artifact.UpdatedAt.Format(time.RFC3339)
	}
	return item
}

// projectArtifactDownloadable is the phone download gate: an absolute path to
// a regular file. Directories, relative refs, and missing paths stay listed
// as sources but must not grow a download button.
func projectArtifactDownloadable(sourceURL string) bool {
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" || !filepath.IsAbs(sourceURL) {
		return false
	}
	if strings.HasSuffix(sourceURL, "/") || strings.HasSuffix(sourceURL, `\`) {
		return false
	}
	info, err := os.Lstat(sourceURL)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return false
	}
	return true
}

func projectTabSourceHint(sourceURL string) string {
	if sourceURL != "" && memory.LooksLikeFilePath(sourceURL) {
		return "full: read_file"
	}
	return ""
}

func projectTabSourceRefHint(sourceURL string) string {
	if sourceURL == "" {
		return ""
	}
	hint := projectTabSourceHint(sourceURL)
	if hint != "" {
		return fmt.Sprintf("`%s`; %s", sourceURL, hint)
	}
	return fmt.Sprintf("`%s`", sourceURL)
}

func projectTabAppendUniquePaths(paths []string, candidates []string) []string {
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		seen[path] = true
	}
	for _, candidate := range candidates {
		if candidate == "" || !looksLikeFilePathForContext(candidate) || seen[candidate] {
			continue
		}
		seen[candidate] = true
		paths = append(paths, candidate)
	}
	return paths
}

// CloseProjectTabSession persists the current session state for a project tab
// and updates the index. Called when the user closes a Project Tab.
// Marks the tab as archived so it won't be restored on next startup.
// This is a Wails binding method.
func (a *App) CloseProjectTabSession(tabID string) {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return
	}
	// The runtime-only owner binding dies with the tab. It is keyed by tab id
	// and never reused after close, so leaving it would retain every closed
	// tab's task session for the process lifetime.
	a.expertTabSessionOwners.Delete(tabID)
	// Serialize lifecycle cleanup with SetTabWorkingDir. A late directory-picker
	// completion must not publish a live owner override after this tab closed.
	// Release the lock before cancelling loops or releasing cloud workspace
	// mounts (network I/O) so closing task A cannot stall CreateProjectTabSession
	// for task B.
	var projectPath string
	var cloudReleasePath string
	shouldFinish := func() bool {
		a.tabWorkingDirMu.Lock()
		defer a.tabWorkingDirMu.Unlock()
		if a.projectTabDeleting(tabID) {
			log.Printf("[CloseProjectTabSession] skipped deleting task tab=%s", tabID)
			a.tabProjectPaths.Delete(tabID)
			a.tabWorkingDirOverrides.Delete(tabID)
			return false
		}

		persist := a.ensureProjectTabSessionPersist()
		if cached, ok := a.tabProjectPaths.Load(tabID); ok {
			projectPath, _ = cached.(string)
		}
		if a.projectTaskDeleting(projectPath) {
			log.Printf("[CloseProjectTabSession] skipped deleting task tab=%s project=%q", tabID, projectPath)
			a.tabProjectPaths.Delete(tabID)
			a.tabWorkingDirOverrides.Delete(tabID)
			return false
		}

		// Mark the tab as archived in the index with a single-row UPDATE instead
		// of rewriting the entire tab_index table.
		entryPath, found, deleting, err := persist.ArchiveIndexEntryIf(tabID, time.Now().Unix(), func(storedPath string) bool {
			return !a.projectTaskDeleting(projectPath) && !a.projectTaskDeleting(storedPath)
		})
		if err != nil {
			log.Printf("[CloseProjectTabSession] ArchiveIndexEntryIf failed: %v", err)
		} else {
			if strings.TrimSpace(projectPath) == "" {
				projectPath = entryPath
			}
			if deleting {
				// The index write would put an archived row back over the delete
				// that is still removing this task's sessions.
				log.Printf("[CloseProjectTabSession] skipped deleting task tab=%s project=%q", tabID, projectPath)
				a.tabProjectPaths.Delete(tabID)
				a.tabWorkingDirOverrides.Delete(tabID)
				return false
			}
			log.Printf("[CloseProjectTabSession] tab=%s archived found=%v project=%q", tabID, found, projectPath)
		}

		if strings.TrimSpace(projectPath) == "" {
			if session, err := persist.LoadSessionMeta(tabID); err == nil && session != nil {
				projectPath = session.ProjectPath
			} else if err != nil {
				log.Printf("[CloseProjectTabSession] LoadSessionMeta failed tab=%s err=%v", tabID, err)
			}
		}

		a.tabProjectPaths.Delete(tabID)
		a.tabWorkingDirOverrides.Delete(tabID)
		if path := normalizeProjectSessionPath(projectPath); path != "" {
			a.assistantSessionWorkingDirs.Delete(projectSessionOwnerID(path))
			if id := a.lookupCloudWorkspaceIDForProject(path); id != "" && !a.anotherOpenTabUsesCloudWorkspace(id, path) {
				cloudReleasePath = path
			}
		}
		return true
	}()
	if !shouldFinish {
		return
	}

	if strings.TrimSpace(projectPath) != "" {
		// Clean up working directory override — prevents stale overrides from
		// leaking into future sessions that reuse the same projectPath.
		a.cancelProjectTaskLoop(projectPath)
		// A copy shares the source cache. Cancelling that directory would stop
		// the original task when this copy's tab closes.
		if workingDir := a.recentTaskWorkingDir(projectPath); workingDir != "" && !strings.EqualFold(workingDir, projectPath) && !a.anotherVisibleTaskUsesWorkingDir(projectPath, workingDir) {
			a.cancelProjectTaskLoop(workingDir)
		}
	}
	log.Printf("[CloseProjectTabSession] tab=%s closed project=%q", tabID, projectPath)
	if cloudReleasePath != "" {
		a.releaseCloudWorkspaceForProjectPath(cloudReleasePath)
	}
}

// anotherVisibleTaskUsesWorkingDir is true when a different visible task still
// runs in workingDir. Closing either the source or a copy must not cancel that
// shared directory.
func (a *App) anotherVisibleTaskUsesWorkingDir(projectPath, workingDir string) bool {
	workingDir = normalizeProjectSessionPath(workingDir)
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || workingDir == "" || a.memoryStore == nil {
		return false
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return false
	}
	for _, rec := range pi.ListAllMatching(func(candidate memory.ProjectRecord) bool {
		return true
	}) {
		path := normalizeProjectSessionPath(rec.ProjectPath)
		if path == "" || path == projectPath || pi.IsHidden(path) || pi.IsArchived(path) {
			continue
		}
		// A task with no working_dir tag still runs in its workspace/ sandbox.
		// A copy of that task stores the same path explicitly.
		execDir := a.recentTaskWorkingDir(path)
		if execDir == "" {
			execDir = a.managedTaskExecutionDirForDisplay(path)
		}
		if path == workingDir || normalizeProjectSessionPath(execDir) == workingDir {
			return true
		}
	}
	return false
}

// CloseAssistantTabSession releases the runtime-only directory binding for any
// non-main assistant tab. Project tabs additionally archive their entry through
// CloseProjectTabSession; expert tabs have no project index entry, but still
// need this cleanup so a closed expert cannot keep a private tool directory
// alive until the process exits.
func (a *App) CloseAssistantTabSession(tabID string) {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return
	}
	if strings.HasPrefix(tabID, "expert-") {
		a.tabWorkingDirMu.Lock()
		defer a.tabWorkingDirMu.Unlock()
		ownerID, _ := a.assistantOwnerForTab(tabID)
		a.expertTabSessionOwners.Delete(tabID)
		if ownerID != "" {
			a.assistantSessionWorkingDirs.Delete(ownerID)
		}
		a.tabWorkingDirOverrides.Delete(tabID)
		return
	}
	a.CloseProjectTabSession(tabID)
}

// SetTabWorkingDir changes the effective working directory for exactly one AI
// assistant tab. Empty tabID means the main assistant and updates its desktop
// default. Any other supported tab receives a private override; without one,
// it dynamically follows the main assistant directory.
func (a *App) SetTabWorkingDir(tabID, newDir string) error {
	newDir = strings.TrimSpace(newDir)
	if newDir == "" {
		return fmt.Errorf("directory path is empty")
	}
	newDir = filepath.Clean(newDir)

	// Validate: must be an absolute path.
	if !filepath.IsAbs(newDir) {
		return fmt.Errorf("directory path must be absolute: %s", newDir)
	}

	tabID = strings.TrimSpace(tabID)

	// Local Tab: update global config.
	if tabID == "" {
		if err := os.MkdirAll(newDir, 0o755); err != nil {
			log.Printf("[SetTabWorkingDir] local tab mkdir %q failed: %v", newDir, err)
			return fmt.Errorf("cannot create directory %s: %w", newDir, err)
		}
		corelib.SetWorkspaceDir(newDir)
		_, _ = a.PatchConfigFields(map[string]interface{}{"working_directory": newDir})
		a.syncActiveWorkflowWorkingDir(desktopUserID, newDir)
		log.Printf("[SetTabWorkingDir] local tab working dir updated to %q", newDir)
		return nil
	}

	a.tabWorkingDirMu.Lock()
	ownerID, projectPath := a.assistantOwnerForTab(tabID)
	if a.projectTabDeleting(tabID) || a.projectTaskDeleting(projectPath) {
		a.tabWorkingDirMu.Unlock()
		log.Printf("[SetTabWorkingDir] tab=%s project=%q rejected: task is deleting", tabID, projectPath)
		return fmt.Errorf("task is deleting")
	}
	if ownerID == "" {
		a.tabWorkingDirMu.Unlock()
		// A tab whose session binding is not registered yet (freshly opened or
		// restored task) lands here. Log it: the chip swallows the error and a
		// silent rejection looks like "the switch did not take".
		log.Printf("[SetTabWorkingDir] tab=%s has no associated assistant session; dir=%q rejected", tabID, newDir)
		return fmt.Errorf("tab %s has no associated assistant session", tabID)
	}
	if a.projectPathIsLocalCodingWorkbench(projectPath) && isLocalCodingIdentityOrSandbox(projectPath, newDir) {
		replacement := normalizeProjectSessionPath(a.EffectiveDesktopWorkingDir())
		if replacement == "" || isLocalCodingIdentityOrSandbox(projectPath, replacement) {
			a.tabWorkingDirMu.Unlock()
			log.Printf("[SetTabWorkingDir] tab=%s project=%q dir=%q rejected: coding work root cannot be the task identity directory", tabID, projectPath, newDir)
			return fmt.Errorf("coding work root cannot be the task identity directory")
		}
		newDir = replacement
	}
	if cloudDir := a.cloudWorkspaceExecutionDir(projectPath); cloudDir != "" {
		cleaned := normalizeProjectSessionPath(newDir)
		if !cloudWorkspacePathInsideRoot(cloudDir, cleaned) {
			newDir = cloudDir
		} else {
			newDir = cleaned
		}
	}
	if err := os.MkdirAll(newDir, 0o755); err != nil {
		a.tabWorkingDirMu.Unlock()
		log.Printf("[SetTabWorkingDir] tab=%s mkdir %q failed: %v", tabID, newDir, err)
		return fmt.Errorf("cannot create directory %s: %w", newDir, err)
	}
	// The expert tab is shared. A directory that belongs to another task of
	// this expert must update the chip only. Writing it onto the session that
	// last sent would move that task's tools into the new task's workspace.
	if expertID := expertIDFromUserID(ownerID); expertID != "" {
		ownerPath := projectPathFromExpertTaskUserID(ownerID)
		if ownerPath != "" && a.dirBelongsToOtherExpertTask(expertID, ownerPath, newDir) {
			if err := a.persistAssistantTabWorkingDir(tabID, "", newDir); err != nil {
				a.tabWorkingDirMu.Unlock()
				return err
			}
			a.tabWorkingDirOverrides.Store(tabID, newDir)
			a.tabWorkingDirMu.Unlock()
			log.Printf("[SetTabWorkingDir] expert tab dir left the previous task in place tab=%s owner=%q dir=%q", tabID, ownerID, newDir)
			return nil
		}
	}
	// The session file is a cache of the task's working_dir tag. Write the cache
	// first. A failure here has not touched the task record, so the previous
	// directory stays in effect. The tag is written only after the cache lands,
	// and it is flushed after this lock is released.
	previousTag := ""
	if projectPath != "" && a.projectPathIsLocalCodingWorkbench(projectPath) {
		previousTag = normalizeProjectSessionPath(a.recentTaskWorkingDir(projectPath))
	}
	previousSession := normalizeProjectSessionPath(a.assistantTabWorkingDir(tabID))
	if err := a.persistAssistantTabWorkingDir(tabID, projectPath, newDir); err != nil {
		a.tabWorkingDirMu.Unlock()
		log.Printf("[SetTabWorkingDir] tab=%s persist dir=%q failed: %v", tabID, newDir, err)
		return err
	}
	if projectPath != "" && a.projectPathIsLocalCodingWorkbench(projectPath) {
		if err := a.writeTaskWorkingDir(projectPath, newDir); err != nil {
			if restoreErr := a.persistAssistantTabWorkingDir(tabID, projectPath, previousSession); restoreErr != nil {
				log.Printf("[SetTabWorkingDir] restore session tab=%s dir=%q err=%v", tabID, previousSession, restoreErr)
			}
			a.tabWorkingDirMu.Unlock()
			log.Printf("[SetTabWorkingDir] persist task working dir tab=%s project=%q err=%v", tabID, projectPath, err)
			return err
		}
	}
	// Tools resolve by owner while the UI and persistence resolve by tab ID, so
	// publish both mappings as soon as the durable update has succeeded.
	a.tabWorkingDirOverrides.Store(tabID, newDir)
	a.assistantSessionWorkingDirs.Store(ownerID, newDir)
	a.syncActiveWorkflowWorkingDir(ownerID, newDir)
	a.tabWorkingDirMu.Unlock()
	if projectPath != "" && a.projectPathIsLocalCodingWorkbench(projectPath) {
		// Flush outside the tab lock. A failed flush rolls the record and the
		// cache back so the error still means the previous directory.
		if err := a.flushTaskWorkingDir(); err != nil {
			a.tabWorkingDirMu.Lock()
			if previousTag != "" {
				if restoreErr := a.writeTaskWorkingDir(projectPath, previousTag); restoreErr != nil {
					log.Printf("[SetTabWorkingDir] restore task dir tab=%s project=%q err=%v", tabID, projectPath, restoreErr)
				}
			}
			if restoreErr := a.persistAssistantTabWorkingDir(tabID, projectPath, previousSession); restoreErr != nil {
				log.Printf("[SetTabWorkingDir] restore session tab=%s dir=%q err=%v", tabID, previousSession, restoreErr)
			} else if previousSession != "" {
				a.tabWorkingDirOverrides.Store(tabID, previousSession)
				a.assistantSessionWorkingDirs.Store(ownerID, previousSession)
				a.syncActiveWorkflowWorkingDir(ownerID, previousSession)
			} else {
				a.tabWorkingDirOverrides.Delete(tabID)
				a.assistantSessionWorkingDirs.Delete(ownerID)
			}
			a.tabWorkingDirMu.Unlock()
			_ = a.flushTaskWorkingDir()
			log.Printf("[SetTabWorkingDir] flush task working dir tab=%s project=%q err=%v", tabID, projectPath, err)
			return err
		}
	} else if projectPath != "" {
		if err := a.persistTaskWorkingDir(projectPath, newDir); err != nil {
			log.Printf("[SetTabWorkingDir] persist task working dir tab=%s project=%q err=%v", tabID, projectPath, err)
		}
	}
	if projectPath != "" {
		a.syncCodingWorkbenchWorkingDir(projectPath, newDir)
	}
	log.Printf("[SetTabWorkingDir] tab=%s owner=%q dir=%q", tabID, ownerID, newDir)
	return nil
}

func (a *App) expertTaskDirMatches(projectPath, dir string) bool {
	dir = normalizeProjectSessionPath(dir)
	projectPath = normalizeProjectSessionPath(projectPath)
	if dir == "" || projectPath == "" {
		return false
	}
	if sameNormalizedPath(dir, projectPath) {
		return true
	}
	return sameNormalizedPath(dir, a.recentTaskExecutionProjectPath(projectPath))
}

// dirBelongsToOtherExpertTask reports that dir is the workspace of a different
// task of expertID. A custom folder the user picked for the current task does
// not match any task record and returns false.
func (a *App) dirBelongsToOtherExpertTask(expertID, ownerPath, dir string) bool {
	expertID = strings.TrimSpace(expertID)
	ownerPath = normalizeProjectSessionPath(ownerPath)
	if a == nil || expertID == "" || normalizeProjectSessionPath(dir) == "" {
		return false
	}
	if a.expertTaskDirMatches(ownerPath, dir) {
		return false
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return false
	}
	for _, rec := range a.memoryStore.ProjectIndex().ListAllMatching(func(rec memory.ProjectRecord) bool {
		return projectRecordHasTag(rec, taskSourceExpertPrefix+expertID)
	}) {
		path := normalizeProjectSessionPath(rec.ProjectPath)
		if path == "" || sameNormalizedPath(path, ownerPath) {
			continue
		}
		if a.expertTaskDirMatches(path, dir) {
			return true
		}
	}
	return false
}

// sessionOwnerForProjectPath is the agent session that owns this task.
// The key is the task record. The working directory and the expert the task
// calls are not part of it, so several tasks can share a directory or an
// expert without sharing a session.
func (a *App) sessionOwnerForProjectPath(projectPath string) string {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return ""
	}
	return projectSessionOwnerID(projectPath)
}

func (a *App) explicitTaskCopy(projectPath string) bool {
	a.ensureMemoryStore()
	if a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return false
	}
	rec := a.memoryStore.ProjectIndex().Get(normalizeProjectSessionPath(projectPath))
	return rec != nil && projectRecordHasTag(*rec, taskCopyTag)
}

// assistantOwnerForTab resolves the runtime owner and optional task path for a
// directory-bearing tab. An expert tab uses the task session bound by the
// latest send, so the directory chip reaches that task rather than the shared
// expert id. A project tab opened for an older expert task uses that task's
// session, so the chip and a later send reach the turn that is still running.
func (a *App) assistantOwnerForTab(tabID string) (ownerID, projectPath string) {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return desktopUserID, ""
	}
	if strings.HasPrefix(tabID, "expert-") {
		expertID := strings.TrimSpace(strings.TrimPrefix(tabID, "expert-"))
		if expertIDPattern.MatchString(expertID) {
			if owner, ok := a.expertTabSessionOwners.Load(tabID); ok {
				if ownerID, _ = owner.(string); expertIDFromUserID(ownerID) == expertID {
					return ownerID, projectPathFromExpertTaskUserID(ownerID)
				}
			}
			return expertSessionUserID(expertID), ""
		}
	}
	if cached, ok := a.tabProjectPaths.Load(tabID); ok {
		projectPath, _ = cached.(string)
		projectPath = normalizeProjectSessionPath(projectPath)
		if projectPath != "" {
			return a.sessionOwnerForProjectPath(projectPath), projectPath
		}
	}
	// Restored project tabs are created from the persisted index and do not call
	// CreateProjectTabSession again. Resolve their owner from the session file so
	// GetTabWorkingDir and a direct send restore the private directory before
	// any tab-local cache has been populated in this process. An archived session
	// is closed, however, and must not accept a late picker completion.
	persist := a.ensureProjectTabSessionPersist()
	entry, indexErr := persist.LoadIndexEntry(tabID)
	if indexErr != nil || entry == nil || entry.Archived {
		return "", ""
	}
	projectPath = normalizeProjectSessionPath(entry.ProjectPath)
	if projectPath == "" {
		if session, err := persist.LoadSessionMeta(tabID); err == nil && session != nil {
			projectPath = normalizeProjectSessionPath(session.ProjectPath)
		}
	}
	if projectPath != "" {
		a.tabProjectPaths.Store(tabID, projectPath)
		return a.sessionOwnerForProjectPath(projectPath), projectPath
	}
	return "", ""
}

func projectTabIndexContainsActiveID(index *TabIndex, tabID string) bool {
	if index == nil {
		return false
	}
	for _, entry := range index.Tabs {
		if entry.ID == tabID {
			return !entry.Archived
		}
	}
	return false
}

// assistantTabWorkingDir returns an explicit tab override. Empty is
// significant: the tab has not been customized and must follow the main tab.
func (a *App) assistantTabWorkingDir(tabID string) string {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return ""
	}
	if value, ok := a.tabWorkingDirOverrides.Load(tabID); ok {
		if dir, ok := value.(string); ok {
			return normalizeProjectSessionPath(dir)
		}
	}
	session, err := a.ensureProjectTabSessionPersist().LoadSessionMeta(tabID)
	if err != nil || session == nil {
		return ""
	}
	dir := normalizeProjectSessionPath(session.WorkingDir)
	projectPath := normalizeProjectSessionPath(session.ProjectPath)
	if projectPath != "" && a.projectPathIsLocalCodingWorkbench(projectPath) && isLocalCodingIdentityOrSandbox(projectPath, dir) {
		return ""
	}
	return dir
}

func (a *App) persistAssistantTabWorkingDir(tabID, projectPath, dir string) error {
	tabID = strings.TrimSpace(tabID)
	projectPath = normalizeProjectSessionPath(projectPath)
	if a.projectTabDeleting(tabID) || a.projectTaskDeleting(projectPath) {
		return fmt.Errorf("task is deleting")
	}
	persist := a.ensureProjectTabSessionPersist()
	session, err := persist.LoadSessionMeta(tabID)
	if err != nil {
		return fmt.Errorf("load tab working directory: %w", err)
	}
	dir = normalizeProjectSessionPath(dir)
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath != "" && a.projectPathIsLocalCodingWorkbench(projectPath) && isLocalCodingIdentityOrSandbox(projectPath, dir) {
		dir = ""
	}
	if session != nil {
		if a.projectTabDeleting(tabID) || a.projectTaskDeleting(projectPath) || a.projectTaskDeleting(session.ProjectPath) {
			return fmt.Errorf("task is deleting")
		}
		if err := persist.UpdateSessionWorkingDir(tabID, dir); err != nil {
			return fmt.Errorf("save tab working directory: %w", err)
		}
		return nil
	}
	session = &TabSessionData{TabID: tabID, CreatedAt: time.Now().UTC().Format(time.RFC3339), WorkingDir: dir}
	// The shared expert file must stay unbound. A path on that file makes
	// an empty snapshot look like the paper's newest transcript.
	if !strings.HasPrefix(tabID, "expert-") {
		session.ProjectPath = projectPath
	}
	if a.projectTabDeleting(tabID) || a.projectTaskDeleting(projectPath) || a.projectTaskDeleting(session.ProjectPath) {
		return fmt.Errorf("task is deleting")
	}
	if err := persist.SaveSession(session); err != nil {
		return fmt.Errorf("save tab working directory: %w", err)
	}
	return nil
}

// resolveLatexExpertProjectPath returns the durable task directory for the
// built-in LaTeX paper expert. A restored tab can send with an empty project
// path; other experts are left unchanged so they do not gain a task folder
// just because a message omitted the path.
func (a *App) resolveLatexExpertProjectPath(expertID string) string {
	if a == nil || strings.TrimSpace(expertID) != builtinLatexExpertID {
		return ""
	}
	created := a.CreateExpertTask(expertID, "")
	return normalizeProjectSessionPath(created.ProjectPath)
}

// applyExpertTabWorkingDir copies the shared expert tab's directory onto this
// task only when that directory already belongs to it. The tab is one file for
// every task of the expert, so a directory left by the previous task must not
// become this task's workspace. A follow-up send on a task that already claimed
// its binding still picks up a directory the user chose from the chip.
func (a *App) applyExpertTabWorkingDir(tabID, userID, projectPath string) {
	if a == nil {
		return
	}
	tabID = strings.TrimSpace(tabID)
	userID = strings.TrimSpace(userID)
	projectPath = normalizeProjectSessionPath(projectPath)
	if tabID == "" || userID == "" || projectPath == "" {
		return
	}
	if claimed, ok := a.expertSessionTaskPaths.Load(userID); ok {
		bound, _ := claimed.(string)
		owner, ownerOK := a.expertTabSessionOwners.Load(tabID)
		currentOwner, _ := owner.(string)
		// The chip writes the shared tab. Copy it only while this task is the
		// one that last owned the tab. Another task's send publishes its own
		// directory there, and a later send of this task must keep its binding.
		if ownerOK && currentOwner == userID && sameNormalizedPath(bound, projectPath) {
			tabDir := normalizeProjectSessionPath(a.assistantTabWorkingDir(tabID))
			// An empty tab is a new task clearing the shared chip. Copying that
			// empties this task's tools directory. A directory recorded for
			// another task of this expert was published on the same chip.
			if tabDir == "" || a.dirBelongsToOtherExpertTask(expertIDFromUserID(userID), projectPath, tabDir) {
				return
			}
			a.bindAssistantTabWorkingDir(tabID, userID)
			return
		}
	}
	tabDir := normalizeProjectSessionPath(a.assistantTabWorkingDir(tabID))
	if tabDir == "" {
		return
	}
	own := normalizeProjectSessionPath(a.recentTaskWorkingDir(projectPath))
	if own == "" {
		own = normalizeProjectSessionPath(a.recentTaskExecutionProjectPath(projectPath))
	}
	if own != "" && sameNormalizedPath(tabDir, own) {
		a.bindAssistantTabWorkingDir(tabID, userID)
	}
}

// publishExpertOwnerDirToTab makes the shared expert tab show this task's
// directory. Switching back to a task must not leave the chip on the other
// task's folder, and must not change the directory the tools are already using.
func (a *App) publishExpertOwnerDirToTab(tabID, userID, projectPath string) {
	if a == nil {
		return
	}
	a.tabWorkingDirMu.Lock()
	defer a.tabWorkingDirMu.Unlock()
	a.publishExpertOwnerDirToTabLocked(tabID, userID, projectPath)
}

func (a *App) publishExpertOwnerDirToTabLocked(tabID, userID, projectPath string) {
	tabID = strings.TrimSpace(tabID)
	dir := normalizeProjectSessionPath(a.BoundWorkingDirForOwner(userID))
	if tabID == "" || dir == "" || sameNormalizedPath(a.assistantTabWorkingDir(tabID), dir) {
		return
	}
	if err := a.persistAssistantTabWorkingDir(tabID, projectPath, dir); err != nil {
		log.Printf("[expert] publish task workspace tab=%s dir=%q err=%v", tabID, dir, err)
		return
	}
	a.tabWorkingDirOverrides.Store(tabID, dir)
}

// bindExpertTaskWorkspace points an expert session at the task workspace that
// holds its files. Expert owners do not encode a project path, so without this
// their tools inherit the desktop directory while the preview reads the task
// workspace. A directory the user already chose for this expert is left alone.
// The process default (~/.maclaw/workspace when nothing is configured) is not
// that choice: an explicit task directory replaces it.
func (a *App) bindExpertTaskWorkspace(userID, tabID, projectPath string) {
	if a == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	projectPath = normalizeProjectSessionPath(projectPath)
	if userID == "" || projectPath == "" || expertIDFromUserID(userID) == "" {
		return
	}
	explicit := normalizeProjectSessionPath(a.recentTaskWorkingDir(projectPath))
	if a.expertWorkingDirShouldStay(userID, explicit) {
		a.expertSessionTaskPaths.Store(userID, projectPath)
		a.publishExpertOwnerDirToTab(tabID, userID, projectPath)
		return
	}
	dir := explicit
	if dir == "" {
		dir = normalizeProjectSessionPath(a.recentTaskExecutionProjectPath(projectPath))
	}
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("[expert] task workspace mkdir owner=%s dir=%q err=%v", userID, dir, err)
		return
	}
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		// The directory chip reloads this stable id. An unbound call would
		// leave the old default on that file, and the next reload would put
		// the session back there.
		tabID = expertTabSessionID(expertIDFromUserID(userID))
	}
	a.tabWorkingDirMu.Lock()
	defer a.tabWorkingDirMu.Unlock()
	if a.expertWorkingDirShouldStay(userID, explicit) {
		a.expertSessionTaskPaths.Store(userID, projectPath)
		a.publishExpertOwnerDirToTabLocked(tabID, userID, projectPath)
		return
	}
	previous := normalizeProjectSessionPath(a.BoundWorkingDirForOwner(userID))
	if tabID != "" {
		if err := a.persistAssistantTabWorkingDir(tabID, projectPath, dir); err != nil {
			log.Printf("[expert] task workspace persist tab=%s dir=%q err=%v", tabID, dir, err)
		} else {
			a.tabWorkingDirOverrides.Store(tabID, dir)
		}
	}
	a.assistantSessionWorkingDirs.Store(userID, dir)
	a.expertSessionTaskPaths.Store(userID, projectPath)
	if previous != "" && previous != dir {
		log.Printf("[expert] task workspace replaces process default owner=%s from=%q to=%q", userID, previous, dir)
	}
}

// expertWorkingDirShouldStay reports that this expert already has a directory
// the user chose. The process default is not a per-task choice: a tagged
// working directory replaces it, and a task with no tag uses its own workspace.
func (a *App) expertWorkingDirShouldStay(userID, explicit string) bool {
	current := normalizeProjectSessionPath(a.BoundWorkingDirForOwner(userID))
	if current == "" {
		return false
	}
	if sameNormalizedPath(current, explicit) {
		return true
	}
	return !isProcessDefaultWorkspacePath(current)
}

// liveExpertTaskPath is the newest visible task for an expert. A send that
// omitted the task path still executes in that task's directory.
func (a *App) liveExpertTaskPath(expertID string) string {
	expertID = strings.TrimSpace(expertID)
	if a == nil || expertID == "" {
		return ""
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return ""
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return ""
	}
	rec, ok := a.newestVisibleExpertTask(pi, taskSourceExpertPrefix+expertID)
	if !ok {
		return ""
	}
	return normalizeProjectSessionPath(rec.ProjectPath)
}

// releaseStaleExpertTaskWorkspace drops a working-directory binding that
// belongs to another task of the same expert. It is needed when a scheduled
// launch allocates a new task while the previous turn still owns the shared
// session (KeepExpertSession): no creation-time reset runs, so the persisted
// tab directory and the runtime owner cache would otherwise follow the new
// task. An explicitly chosen directory that is not the old task's own
// workspace is kept.
func (a *App) releaseStaleExpertTaskWorkspace(userID, projectPath, tabID string) {
	if a == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	projectPath = normalizeProjectSessionPath(projectPath)
	if userID == "" || projectPath == "" || expertIDFromUserID(userID) == "" {
		return
	}
	value, ok := a.expertSessionTaskPaths.Load(userID)
	if !ok {
		return
	}
	boundPath, _ := value.(string)
	boundPath = normalizeProjectSessionPath(boundPath)
	if boundPath == "" || sameNormalizedPath(boundPath, projectPath) {
		return
	}
	currentDir := normalizeProjectSessionPath(a.BoundWorkingDirForOwner(userID))
	oldTaskDir := normalizeProjectSessionPath(a.recentTaskExecutionProjectPath(boundPath))
	if currentDir != "" && oldTaskDir != "" && !sameNormalizedPath(currentDir, oldTaskDir) {
		// The session was pointed somewhere other than the old task's own
		// workspace, which is a user choice. Keep it and record the new task.
		a.expertSessionTaskPaths.Store(userID, projectPath)
		return
	}
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		tabID = expertTabSessionID(expertIDFromUserID(userID))
	}
	a.tabWorkingDirMu.Lock()
	a.assistantSessionWorkingDirs.Delete(userID)
	if tabID != "" {
		a.tabWorkingDirOverrides.Delete(tabID)
		a.clearPersistedTabWorkingDir(tabID)
	}
	a.expertSessionTaskPaths.Delete(userID)
	a.tabWorkingDirMu.Unlock()
	log.Printf("[expert] released stale task workspace owner=%q from=%q to=%q", userID, boundPath, projectPath)
}

// clearPersistedTabWorkingDir removes a tab session's saved working directory
// so the next bindAssistantTabWorkingDir cannot restore it.
func (a *App) clearPersistedTabWorkingDir(tabID string) {
	tabID = strings.TrimSpace(tabID)
	if a == nil || tabID == "" {
		return
	}
	persist := a.ensureProjectTabSessionPersist()
	session, err := persist.LoadSessionMeta(tabID)
	if err != nil || session == nil || strings.TrimSpace(session.WorkingDir) == "" {
		return
	}
	if err := persist.UpdateSessionWorkingDir(tabID, ""); err != nil {
		log.Printf("[expert] clear tab working dir tab=%s: %v", tabID, err)
	}
}

// bindAssistantTabWorkingDir restores the tab override before a turn starts.
// It is idempotent and may safely run before every dispatch.
func (a *App) bindAssistantTabWorkingDir(tabID, ownerID string) {
	_ = a.bindAssistantTabWorkingDirAndGetOverride(tabID, ownerID)
}

func (a *App) bindAssistantTabWorkingDirAndGetOverride(tabID, ownerID string) string {
	tabID = strings.TrimSpace(tabID)
	ownerID = strings.TrimSpace(ownerID)
	if tabID == "" || ownerID == "" {
		return ""
	}
	a.tabWorkingDirMu.Lock()
	defer a.tabWorkingDirMu.Unlock()
	return a.bindAssistantTabWorkingDirWithMetaLocked(tabID, ownerID, nil)
}

// rewriteCodingSessionCacheLocked stores the coding task's working_dir tag
// into the session file. Callers hold tabWorkingDirMu. A missing file is left
// for CreateProjectTabSession to seed. A save error is logged: the in-memory
// bind still names the record.
func (a *App) rewriteCodingSessionCacheLocked(tabID, dir string) {
	if a == nil {
		return
	}
	tabID = strings.TrimSpace(tabID)
	dir = normalizeProjectSessionPath(dir)
	if tabID == "" || dir == "" {
		return
	}
	persist := a.ensureProjectTabSessionPersist()
	session, err := persist.LoadSessionMeta(tabID)
	if err != nil || session == nil {
		if err != nil {
			log.Printf("[bindAssistantTabWorkingDir] load session meta tab=%s err=%v", tabID, err)
		}
		return
	}
	if normalizeProjectSessionPath(session.WorkingDir) == dir {
		return
	}
	if err := persist.UpdateSessionWorkingDir(tabID, dir); err != nil {
		log.Printf("[bindAssistantTabWorkingDir] repair session tab=%s dir=%q err=%v", tabID, dir, err)
	}
}

// bindAssistantTabWorkingDirLocked is bindAssistantTabWorkingDir's internal
// form for callers that already hold tabWorkingDirMu.
func (a *App) bindAssistantTabWorkingDirLocked(tabID, ownerID string) {
	_ = a.bindAssistantTabWorkingDirWithMetaLocked(tabID, ownerID, nil)
}

func (a *App) bindAssistantTabWorkingDirWithMetaLocked(tabID, ownerID string, loadedMeta *TabSessionData) string {
	if a.projectTabDeleting(tabID) {
		return ""
	}
	var dir string
	if loadedMeta != nil {
		if value, ok := a.tabWorkingDirOverrides.Load(tabID); ok {
			if cached, ok := value.(string); ok {
				dir = normalizeProjectSessionPath(cached)
			}
		} else {
			metaDir := normalizeProjectSessionPath(loadedMeta.WorkingDir)
			metaProjectPath := normalizeProjectSessionPath(loadedMeta.ProjectPath)
			if metaProjectPath == "" || !a.projectPathIsLocalCodingWorkbench(metaProjectPath) || !isLocalCodingIdentityOrSandbox(metaProjectPath, metaDir) {
				dir = metaDir
			}
		}
	} else {
		dir = a.assistantTabWorkingDir(tabID)
	}
	projectPath := projectPathFromSessionOwnerID(ownerID)
	if a.projectTaskDeleting(projectPath) {
		return ""
	}
	if cached, ok := a.tabProjectPaths.Load(tabID); ok {
		if path, _ := cached.(string); a.projectTaskDeleting(path) {
			return ""
		}
	}
	if cloudDir := a.cloudWorkspaceExecutionDir(projectPath); cloudDir != "" {
		if dir == "" || !cloudWorkspacePathInsideRoot(cloudDir, dir) {
			dir = cloudDir
		}
	}
	// The working_dir tag is the coding task's execution directory. The
	// session file and the in-memory override are copies of it. GetTabWorkingDir
	// calls this on every chip refresh, and a restored tab does not pass
	// through CreateProjectTabSession, so this publish rewrites the file
	// before the owner bind. Horizon and in-flight stamps read that bind.
	// An expert keeps the directory its chip chose.
	if expertIDFromUserID(ownerID) == "" {
		if tagged := a.codingTaskTaggedWorkRoot(projectPath); tagged != "" {
			dir = tagged
			if loadedMeta == nil || normalizeProjectSessionPath(loadedMeta.WorkingDir) != tagged {
				a.rewriteCodingSessionCacheLocked(tabID, tagged)
			}
		}
	}
	if dir != "" {
		a.tabWorkingDirOverrides.Store(tabID, dir)
		a.assistantSessionWorkingDirs.Store(ownerID, dir)
		return dir
	}
	// No override means dynamic inheritance, so never leave a stale owner value.
	a.assistantSessionWorkingDirs.Delete(ownerID)
	return ""
}

// syncActiveWorkflowWorkingDir updates the ProjectPath of an active workflow for
// ownerID so workflow phase prompts match the top-bar / tool working directory.
// No-op when there is no active workflow for that owner.
// Emits at most one workflow:workdir_set event per call.
func (a *App) syncActiveWorkflowWorkingDir(ownerID, dir string) {
	if a == nil {
		return
	}
	ownerID = strings.TrimSpace(ownerID)
	dir = normalizeProjectSessionPath(dir)
	if ownerID == "" || dir == "" {
		return
	}

	updated := false
	now := time.Now()

	if a.workflowV2 != nil && a.workflowV2.machine != nil {
		if state := a.workflowV2.machine.GetActive(ownerID); state != nil {
			if normalizeProjectSessionPath(state.ProjectPath) != dir {
				state.ProjectPath = dir
				state.UpdatedAt = now
				updated = true
				if a.workflowV2.store != nil {
					if err := a.workflowV2.store.Save(state); err != nil {
						log.Printf("[syncActiveWorkflowWorkingDir] persist v2 project path owner=%s dir=%q err=%v", ownerID, dir, err)
					}
				}
			}
		}
	}
	if a.workflowEngine != nil {
		if state := a.workflowEngine.GetActiveWorkflow(ownerID); state != nil {
			if normalizeProjectSessionPath(state.ProjectPath) != dir {
				state.ProjectPath = dir
				state.UpdatedAt = now
				updated = true
			}
		}
		// Keep adapter cache in sync without double-emitting workflow:workdir_set.
		if adapter, ok := a.workflowEngine.GetCallbacks().(*GUIWorkflowAdapter); ok && adapter != nil {
			if normalizeProjectSessionPath(adapter.GetWorkingDir()) != dir {
				if updated {
					adapter.setWorkingDirCache(dir)
				} else {
					adapter.SetWorkingDir(ownerID, dir)
				}
			}
		}
	}

	if updated && a.ctx != nil {
		a.emitEvent("workflow:workdir_set", map[string]string{
			"user_id": ownerID,
			"path":    dir,
		})
	}
}

// BoundWorkingDirForOwner returns the working directory bound to this owner,
// or empty if none is set. It does not fall back to the process workspace.
func (a *App) BoundWorkingDirForOwner(ownerID string) string {
	if isACPAssistantSessionUserID(ownerID) && a != nil {
		if dir, ok := a.acpSessionWorkingDirs.Load(ownerID); ok {
			if workingDir, ok := dir.(string); ok && strings.TrimSpace(workingDir) != "" {
				return normalizeProjectSessionPath(workingDir)
			}
		}
	}
	if a != nil {
		if value, ok := a.assistantSessionWorkingDirs.Load(strings.TrimSpace(ownerID)); ok {
			if dir, ok := value.(string); ok && strings.TrimSpace(dir) != "" {
				return normalizeProjectSessionPath(dir)
			}
		}
	}
	return ""
}

// EffectiveWorkingDirForOwner returns the directory tools, prompts, workflows
// and the ProjectDirBar share for one runtime conversation owner. A configured
// tab override wins; a local coding task without an override uses its
// working_dir tag; a project-session owner otherwise stays in the project
// named by its owner id; an unconfigured managed task runs in its workspace
// sandbox; every other unconfigured owner follows the main tab.
//
// A directory another live session already holds is not this session's tree.
// The claimed directory stays on the task record; execution uses a private
// checkout until that earlier session leaves.
func (a *App) EffectiveWorkingDirForOwner(ownerID string) string {
	if dir, active, blocked := a.repoMaintGuardForOwner(ownerID); active {
		if blocked {
			return ""
		}
		return dir
	}
	projectPath := projectPathFromSessionOwnerID(ownerID)
	return a.exclusiveWorkRoot(projectPath, a.effectiveWorkingDirUnisolated(ownerID))
}

// BoundProjectDirForOwner returns the local project directory explicitly bound
// to this runtime conversation owner (via repo-maint guard, cloud mount, tab
// override, working_dir tag, or project-session owner id), run through the
// exclusive work-root policy. It returns empty when no project directory is
// bound and never falls back to the managed workspace/ sandbox or the global
// EffectiveWorkspaceDir().
func (a *App) BoundProjectDirForOwner(ownerID string) string {
	if dir, active, blocked := a.repoMaintGuardForOwner(ownerID); active {
		if blocked {
			return ""
		}
		return dir
	}
	projectPath := projectPathFromSessionOwnerID(ownerID)
	dir := a.boundProjectDirUnisolated(ownerID)
	if dir == "" {
		return ""
	}
	return a.exclusiveWorkRoot(projectPath, dir)
}

func (a *App) boundProjectDirUnisolated(ownerID string) string {
	projectPath := projectPathFromSessionOwnerID(ownerID)
	cloudDir := ""
	if a != nil && projectPath != "" {
		cloudDir = a.cloudWorkspaceExecutionDir(projectPath)
	}
	if dir := a.BoundWorkingDirForOwner(ownerID); dir != "" {
		if cloudDir != "" && !cloudWorkspacePathInsideRoot(cloudDir, dir) {
			return cloudDir
		}
		// The working_dir tag is the task's execution directory. The owner
		// bind is a cache of that tag, or the inherited directory when the
		// task never named one. A cache must not replace the named directory.
		if tagged := a.codingTaskTaggedWorkRoot(projectPath); tagged != "" {
			return tagged
		}
		return dir
	}
	if cloudDir != "" {
		return cloudDir
	}
	if projectPath != "" && !looksLikeManagedTaskIdentity(projectPath) {
		return projectPath
	}
	if wd := a.codingTaskTaggedWorkRoot(projectPath); wd != "" {
		return wd
	}
	return ""
}

func (a *App) effectiveWorkingDirUnisolated(ownerID string) string {
	if dir := a.boundProjectDirUnisolated(ownerID); dir != "" {
		return dir
	}
	projectPath := projectPathFromSessionOwnerID(ownerID)
	if execDir := a.managedTaskExecutionDirForDisplay(projectPath); execDir != "" {
		// An unconfigured managed task executes in its workspace/ sandbox
		// (see im_tools_local.go), never the desktop default. Return the same
		// directory so the tab chip, header and prompts agree with execution.
		return execDir
	}
	return normalizeProjectSessionPath(corelib.EffectiveWorkspaceDir())
}

// EffectiveDesktopWorkingDir is the local-tab working directory shown in
// ProjectDirBar and used as tool cwd when the session owner has no project path.
func (a *App) EffectiveDesktopWorkingDir() string {
	return a.EffectiveWorkingDirForOwner(desktopUserID)
}

// GetTabWorkingDir returns the current effective working directory for a tab.
// Returns the directory path and whether it is a system default (not user-specified).
// This is a Wails binding method.
func (a *App) GetTabWorkingDir(tabID string) map[string]interface{} {
	tabID = strings.TrimSpace(tabID)

	var dir string
	isDefault := true

	if tabID == "" {
		// Local Tab: use global EffectiveWorkspaceDir.
		dir = a.EffectiveDesktopWorkingDir()
		// Normalize both sides so Windows drive-letter casing does not flip the badge.
		isDefault = normalizeProjectSessionPath(dir) == normalizeProjectSessionPath(corelib.WorkspaceDir())
	} else {
		ownerID, _ := a.assistantOwnerForTab(tabID)
		if ownerID != "" {
			if taskPath := projectPathFromExpertTaskUserID(ownerID); taskPath != "" {
				// Reading the chip must not copy the shared tab onto this task.
				// The tab can hold another task's directory, or be empty after
				// a new task cleared it. Either one would move or drop the
				// directory this task's tools are already using.
				a.applyExpertTabWorkingDir(tabID, ownerID, taskPath)
				if tabDir := normalizeProjectSessionPath(a.assistantTabWorkingDir(tabID)); tabDir != "" {
					dir = tabDir
					isDefault = false
				} else {
					dir = a.EffectiveWorkingDirForOwner(ownerID)
					isDefault = true
				}
			} else {
				boundDir := a.bindAssistantTabWorkingDirAndGetOverride(tabID, ownerID)
				dir = a.EffectiveWorkingDirForOwner(ownerID)
				isDefault = boundDir == ""
			}
		}
	}

	if dir == "" {
		dir = a.EffectiveDesktopWorkingDir()
	}

	return map[string]interface{}{
		"path":       dir,
		"is_default": isDefault,
	}
}

// alignCodingSessionWorkingDir copies the coding task's working_dir tag onto
// the session cache. A chat or expert record has no coding tag, so its
// session directory stays where the tab left it.
func (a *App) alignCodingSessionWorkingDir(session *TabSessionData, projectPath string) bool {
	if a == nil || session == nil {
		return false
	}
	dir := normalizeProjectSessionPath(a.codingTaskTaggedWorkRoot(projectPath))
	if dir == "" || normalizeProjectSessionPath(session.WorkingDir) == dir {
		return false
	}
	session.WorkingDir = dir
	return true
}

// projectTurnExecutionDir is the directory a project-tab turn prepares.
// A local coding task uses the directory on its record. A session cache does
// not replace that directory. Chat and expert turns keep the cache, then the
// record, and still give a shared tree to the earlier live session.
func (a *App) projectTurnExecutionDir(userID, projectPath, expertID string) string {
	if strings.TrimSpace(expertID) == builtinPluginAuthorExpertID {
		if a == nil {
			return ""
		}
		return a.liveWorkingDirForCodingOwner(userID)
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if strings.TrimSpace(expertID) == "" && a.projectPathIsLocalCodingWorkbench(projectPath) {
		return a.EffectiveWorkingDirForOwner(userID)
	}
	executionProjectPath := a.BoundWorkingDirForOwner(userID)
	if strings.TrimSpace(expertID) != "" && isProcessDefaultWorkspacePath(executionProjectPath) {
		executionProjectPath = ""
	}
	if strings.TrimSpace(executionProjectPath) == "" {
		executionProjectPath = a.recentTaskExecutionProjectPath(projectPath)
	}
	if strings.TrimSpace(executionProjectPath) == "" {
		return a.EffectiveWorkingDirForOwner(userID)
	}
	return a.exclusiveWorkRoot(projectPath, executionProjectPath)
}

// persistTaskWorkingDir updates the persistent workingDir tag for a task.
func (a *App) persistTaskWorkingDir(projectPath, newDir string) error {
	if err := a.writeTaskWorkingDir(projectPath, newDir); err != nil {
		return err
	}
	return a.flushTaskWorkingDir()
}

func (a *App) flushTaskWorkingDir() error {
	if a == nil || a.memoryStore == nil {
		return fmt.Errorf("memory store unavailable")
	}
	return a.memoryStore.Flush()
}

// writeTaskWorkingDir stores the execution directory on the task artifact.
// The project index is only a projection of that artifact: ReplacePrefixedTags
// alone is wiped by the next index rebuild. The task.md line is the same
// directory, so recovery names it too. Caller flushes.
func (a *App) writeTaskWorkingDir(projectPath, newDir string) error {
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return fmt.Errorf("memory store unavailable")
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return fmt.Errorf("project index unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	rec := pi.Get(projectPath)
	if rec == nil {
		return fmt.Errorf("project record not found for %s", projectPath)
	}
	newDir = normalizeRecentTaskWorkingDir(newDir)
	if newDir == "" {
		return fmt.Errorf("invalid working directory")
	}
	if a.projectPathIsLocalCodingWorkbench(projectPath) && isLocalCodingIdentityOrSandbox(projectPath, newDir) {
		return fmt.Errorf("coding work root cannot be the task identity directory")
	}
	newTag := recentTaskWorkingDirTag(newDir)
	if newTag == "" {
		return fmt.Errorf("invalid working directory %s", newDir)
	}
	taskFile := filepath.Join(projectPath, "task.md")
	content := ""
	if data, err := os.ReadFile(taskFile); err == nil {
		content = string(data)
	}
	title := strings.TrimSpace(rec.Name)
	fileDir := workingDirectoryContentLine(content)
	if strings.TrimSpace(content) == "" {
		if title == "" {
			title = "task"
		}
		content = fmt.Sprintf("# %s\n\nCreated from task management.\n", title)
	}
	content = upsertWorkingDirectoryContentLine(content, newDir)
	existing := a.taskArtifactForProject(projectPath)
	if a.recentTaskWorkingDir(projectPath) == newDir && taskArtifactHasWorkingDir(existing, newDir) && fileDir == newDir {
		return nil
	}
	identity := taskArtifactIdentityTags(existing.Tags, projectPath)
	desired := append(append([]string{}, identity...), newTag)
	if title == "" {
		title = strings.TrimSpace(existing.Title)
	}
	if _, err := a.memoryStore.UpsertTaskArtifact(memory.TaskArtifactUpsertOptions{
		Title:            title,
		Content:          content,
		Tags:             desired,
		IdentityTagCount: len(identity),
		SourceURL:        taskFile,
		SourceType:       "manual",
		MergeExistingTags: func(existingTags, desiredTags []string) []string {
			return mergeTagsReplacePrefixed(existingTags, desiredTags, []string{recentTaskWorkingDirTagPrefix})
		},
	}); err != nil {
		return err
	}
	// The artifact accepted the directory. A file error is logged: the record
	// is the authority, and the line is rewritten on the next change.
	if err := os.WriteFile(taskFile, []byte(content), 0o644); err != nil {
		log.Printf("[project_search] working directory task.md write failed project=%q err=%v", projectPath, err)
	}
	// IndexEntry only merge-appends tags. Replace the prefix so a reader does
	// not keep the previous directory until the scheduled rebuild lands.
	pi.ReplacePrefixedTags(projectPath, []string{recentTaskWorkingDirTagPrefix}, []string{newTag})
	a.emitProjectIndexChanged(projectPath)
	return nil
}

func (a *App) taskArtifactForProject(projectPath string) memory.Entry {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || a.memoryStore == nil || projectPath == "" {
		return memory.Entry{}
	}
	var fallback memory.Entry
	for _, entry := range a.memoryStore.List(memory.CategoryTaskArtifact, "") {
		if !entryHasAllTaskIdentity(entry.Tags, projectPath) {
			continue
		}
		source := strings.TrimSpace(entry.SourceURL)
		if strings.EqualFold(filepath.Base(source), "task.md") && normalizeProjectSessionPath(filepath.Dir(source)) == projectPath {
			return entry
		}
		if fallback.ID == "" {
			fallback = entry
		}
	}
	return fallback
}

func entryHasAllTaskIdentity(tags []string, projectPath string) bool {
	hasManual := false
	hasRecent := false
	hasPath := false
	for _, tag := range tags {
		switch strings.TrimSpace(tag) {
		case taskLegacyManualTag:
			hasManual = true
		case taskLegacyRecentTag:
			hasRecent = true
		default:
			if normalizeProjectSessionPath(tag) == projectPath {
				hasPath = true
			}
		}
	}
	return hasManual && hasRecent && hasPath
}

func taskArtifactIdentityTags(existing []string, projectPath string) []string {
	if len(existing) >= 3 && existing[0] == taskLegacyManualTag && existing[1] == taskLegacyRecentTag && normalizeProjectSessionPath(existing[2]) == projectPath {
		return append([]string{}, existing[:3]...)
	}
	return []string{taskLegacyManualTag, taskLegacyRecentTag, projectPath}
}

func taskArtifactHasWorkingDir(entry memory.Entry, dir string) bool {
	if strings.TrimSpace(entry.ID) == "" {
		return false
	}
	return normalizeProjectSessionPath(recentTaskWorkingDirFromTags(entry.Tags)) == normalizeProjectSessionPath(dir)
}

func workingDirectoryContentLine(content string) string {
	for _, line := range strings.Split(content, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "Working directory:"); ok {
			return normalizeRecentTaskWorkingDir(strings.TrimSpace(value))
		}
	}
	return ""
}

// resolveProjectPathForTab resolves the project path backing a project tab:
// in-memory cache first, then the tab session file, then the persisted tab
// index. If all lookups fail but the frontend provided a hint, the mapping is
// self-healed and cached. Returns "" when nothing resolves.
func (a *App) resolveProjectPathForTab(tabID, projectPathHint string) string {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return ""
	}
	projectPathHint = normalizeProjectSessionPath(projectPathHint)

	var projectPath string
	if cached, ok := a.tabProjectPaths.Load(tabID); ok {
		projectPath = normalizeProjectSessionPath(cached.(string))
	}

	if projectPath == "" {
		persist := a.ensureProjectTabSessionPersist()
		session, err := persist.LoadSessionMeta(tabID)
		if err == nil && session != nil {
			projectPath = normalizeProjectSessionPath(session.ProjectPath)
		}

		if projectPath == "" {
			// Fallback: look up single row from index.
			if entry, err := persist.LoadIndexEntry(tabID); err == nil && entry != nil {
				projectPath = normalizeProjectSessionPath(entry.ProjectPath)
			}
		}

		// Populate cache for future calls.
		if projectPath != "" {
			a.tabProjectPaths.Store(tabID, projectPath)
		}
	}

	// Self-healing: if all lookups failed but the frontend provided a hint,
	// use it and register the mapping so future calls succeed without the hint.
	if projectPath == "" && projectPathHint != "" {
		projectPath = projectPathHint
		a.tabProjectPaths.Store(tabID, projectPath)
		log.Printf("[resolveProjectPathForTab] self-healed tab %s → %s (from hint)", tabID, projectPath)
	}
	return projectPath
}

// SendMessageForTab routes a message to the project-specific session identified
// by tabID. It delegates to the existing SendAIAssistantMessage with the
// project_path from the tab's session, enabling per-project isolation.
//
// projectPathHint is an optional fallback: if the tab session hasn't been
// registered yet (race between CreateProjectTabSession and this call), the
// hint allows self-healing — the mapping is established on-the-fly and cached
// for future calls.
//
// This is a Wails binding method.
func (a *App) SendMessageForTab(tabID, text, projectPathHint string) (*IMAgentResponse, error) {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return nil, fmt.Errorf("tabID is required")
	}
	trimmedText := strings.TrimSpace(text)
	if trimmedText == "" {
		return nil, fmt.Errorf("message text is required")
	}
	rawProjectPathHint := strings.TrimSpace(projectPathHint)
	projectPathHint = normalizeProjectSessionPath(projectPathHint)
	if rawProjectPathHint != "" && rawProjectPathHint != projectPathHint {
		log.Printf("[SendMessageForTab] normalized hint tab=%q raw=%q normalized=%q", tabID, rawProjectPathHint, projectPathHint)
	}
	log.Printf("[SendMessageForTab] send requested tab=%q hint=%q text_len=%d", tabID, projectPathHint, len(trimmedText))

	// Look up the project path — first from in-memory cache, then fall back to disk.
	projectPath := a.resolveProjectPathForTab(tabID, projectPathHint)

	if projectPath == "" {
		log.Printf("[SendMessageForTab] send rejected tab=%q reason=no_project_path", tabID)
		return nil, fmt.Errorf("no project path found for tab %s", tabID)
	}
	if a.isProjectTaskClosed(projectPath) {
		log.Printf("[SendMessageForTab] send rejected tab=%q project=%q reason=closed_task", tabID, projectPath)
		a.cancelProjectTaskLoop(projectPath)
		return nil, fmt.Errorf("project task is closed: %s", projectPath)
	}
	// Bind the tab before resolving the execution directory. This preserves a
	// tab-local override even when multiple tabs share the same task path.
	a.bindAssistantTabWorkingDir(tabID, projectSessionOwnerID(projectPath))
	executionProjectPath := a.EffectiveWorkingDirForOwner(projectSessionOwnerID(projectPath))
	log.Printf("[SendMessageForTab] route tab=%q project=%q execution_project=%q text_len=%d", tabID, projectPath, executionProjectPath, len(trimmedText))

	// Delegate to the existing SendAIAssistantMessage with project_path set.
	// This auto-synthesizes per-project userID (desktop-user:{projectPath})
	// and all downstream components isolate by userID.
	return a.SendAIAssistantMessage(AIAssistantSendRequest{
		Text:         text,
		ProjectPath:  projectPath,
		EventScopeID: tabID,
	})
}

func (a *App) isProjectTaskClosed(projectPath string) bool {
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return false
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil {
		return false
	}
	pi := a.memoryStore.ProjectIndex()
	if pi == nil {
		return false
	}
	if rec := pi.Get(projectPath); rec != nil && strings.TrimSpace(rec.ProjectPath) != "" {
		projectPath = rec.ProjectPath
	}
	return pi.IsHidden(projectPath) || pi.IsArchived(projectPath)
}

// maxRestoredTabs is the maximum number of project tabs restored on startup.
// Only the most recently active tabs are returned to prevent tab bar overflow.
const maxRestoredTabs = 5

// LoadProjectTabIndex returns the saved tab index for frontend restoration
// on app startup. Returns at most maxRestoredTabs non-archived entries,
// in their persisted creation order. Activity timestamps are retained for
// cleanup only and must never change the order shown in the tab bar.
// This is a Wails binding method.
func (a *App) LoadProjectTabIndex() []TabIndexEntry {
	persist := a.ensureProjectTabSessionPersist()
	index, err := persist.LoadIndex()
	if err != nil {
		log.Printf("[LoadProjectTabIndex] LoadIndex failed: %v", err)
		return []TabIndexEntry{}
	}
	if index == nil || len(index.Tabs) == 0 {
		return []TabIndexEntry{}
	}

	// Filter non-archived entries while retaining the persisted index order.
	var active []TabIndexEntry
	var projectIndex *memory.ProjectIndex
	a.ensureMemoryStore()
	if a.memoryStore != nil {
		projectIndex = a.memoryStore.ProjectIndex()
	}
	for _, entry := range index.Tabs {
		if entry.Archived {
			continue
		}
		if entry.ProjectPath != "" {
			entry.Title = a.projectTabDisplayName(entry.ProjectPath)
			entry.AgentMode, entry.RemoteHost, entry.RemoteSafety = a.projectTabIndexCodingMetadata(entry.ProjectPath)
		}
		if projectIndex != nil && entry.ProjectPath != "" {
			if projectIndex.IsHidden(entry.ProjectPath) || projectIndex.IsArchived(entry.ProjectPath) {
				log.Printf("[LoadProjectTabIndex] skip closed task tab=%q project=%q", entry.ID, entry.ProjectPath)
				continue
			}
			if rec := projectIndex.Get(entry.ProjectPath); rec != nil && omittedFromTaskSidebar(*rec) {
				log.Printf("[LoadProjectTabIndex] skip assistant tab=%q project=%q", entry.ID, entry.ProjectPath)
				continue
			} else if rec == nil && isAutoACPAssistantTabDirName(entry.ProjectPath) {
				log.Printf("[LoadProjectTabIndex] skip leftover ACP tab=%q project=%q", entry.ID, entry.ProjectPath)
				continue
			}
		}
		active = append(active, entry)
	}
	if len(active) == 0 {
		return []TabIndexEntry{}
	}

	// Return at most maxRestoredTabs.
	if len(active) > maxRestoredTabs {
		active = active[:maxRestoredTabs]
	}
	return active
}

// SaveProjectTabConversation persists the conversation history for a project tab
// to the backend session file. Called from frontend on debounced history changes.
// Pass an empty slice to clear persisted conversation.
// This is a Wails binding method.
func (a *App) SaveProjectTabConversation(tabID string, conversation []interface{}) {
	if _, err := a.saveProjectTabConversationResult(tabID, conversation, nil); err != nil {
		log.Printf("[SaveProjectTabConversation] tab=%s err=%v", strings.TrimSpace(tabID), err)
	}
}

func projectPathFromConversation(conversation []interface{}) string {
	for _, raw := range conversation {
		data, err := json.Marshal(raw)
		if err != nil {
			continue
		}
		var entry struct {
			SessionKey string `json:"sessionKey"`
		}
		if json.Unmarshal(data, &entry) != nil {
			continue
		}
		if path := projectPathFromSessionOwnerID(entry.SessionKey); path != "" {
			return path
		}
	}
	return ""
}

func mergeConversationWithExpertArchive(persist *ProjectTabSessionPersist, tabID, projectPath string, conversation []interface{}, clearedAt int64) []interface{} {
	if persist == nil || strings.HasPrefix(strings.TrimSpace(tabID), "expert-") {
		return conversation
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return conversation
	}
	archiveID := expertTaskArchiveTabID(projectPath)
	legacyID := legacyLatexPaperArchiveTabID(projectPath)
	if strings.TrimSpace(tabID) == archiveID || strings.TrimSpace(tabID) == legacyID {
		return conversation
	}
	candidates := []string{archiveID}
	if legacyID != archiveID {
		candidates = append(candidates, legacyID)
	}
	paths, pathsErr := persist.SessionProjectPaths(candidates)
	if pathsErr != nil {
		return conversation
	}
	var archived *TabSessionData
	for _, candidate := range candidates {
		path, exists := paths[candidate]
		if !exists || normalizeProjectSessionPath(path) != projectPath {
			continue
		}
		loaded, err := persist.LoadSession(candidate)
		if err != nil || loaded == nil || normalizeProjectSessionPath(loaded.ProjectPath) != projectPath {
			continue
		}
		archived = loaded
		archiveID = candidate
		break
	}
	if archived == nil {
		return conversation
	}
	olderArchive, archiveErr := persist.LoadConversationViewArchive(archiveID)
	if archiveErr != nil {
		olderArchive = nil
	}
	older := mergeConversationSnapshots(olderArchive, archived.Conversation)
	if !sessionSnapshotHasUserTurn(older) {
		return conversation
	}
	if clearedAt > 0 && !tabConversationPassesClearFence(&TabSessionData{ConversationClearedAt: clearedAt}, older) {
		return conversation
	}
	return mergeConversationSnapshots(older, conversation)
}

// foldProjectTabConversationWindow moves turns that sit above the hot tail
// into the tab archive. The session file keeps the tail the view restores.
// Archive is written before the caller stores the tail, so a failed session
// write still leaves the older turns on disk.
func foldProjectTabConversationWindow(persist *ProjectTabSessionPersist, tabID string, conversation []interface{}) []interface{} {
	if persist == nil {
		return conversation
	}
	archive, err := persist.LoadConversationViewArchive(tabID)
	if err != nil {
		log.Printf("[conversation-view] read archive tab=%s err=%v", tabID, err)
		archive = nil
	}
	full := mergeConversationSnapshots(archive, conversation)
	hot, earlier := splitConversationViewAny(full)
	// A compacted row (terminal answer only) must not overwrite the fuller
	// archived body: keep the archived copy on the archive side so the
	// detail view can expand the turn later.
	earlier = preserveFullArchivedBodies(archive, earlier)
	earlier = capConversationViewArchive(earlier)
	if sameConversationViewIDs(archive, earlier) {
		return hot
	}
	if err := persist.SaveConversationViewArchive(tabID, earlier); err != nil {
		log.Printf("[conversation-view] write archive tab=%s err=%v", tabID, err)
		return full
	}
	return hot
}

func mergeConversationSnapshots(older, newer []interface{}) []interface{} {
	newerIDs := map[string]struct{}{}
	newerLoose := map[string]struct{}{}
	for _, raw := range newer {
		if id := conversationMessageID(raw); id != "" {
			newerIDs[id] = struct{}{}
		}
		if key := conversationLooseKey(raw); key != "" {
			newerLoose[key] = struct{}{}
		}
	}
	// The newer snapshot replaces the same id, but a restored projection
	// drops codingTimeline. The process list still belongs to that turn.
	timelines := map[string]interface{}{}
	merged := make([]interface{}, 0, len(older)+len(newer))
	for _, raw := range older {
		// Same words with different ids are different turns. Only an id-less
		// copy is folded into a message the UI already has.
		if id := conversationMessageID(raw); id != "" {
			if _, ok := newerIDs[id]; ok {
				if _, recorded := timelines[id]; !recorded {
					if timeline := codingTimelineValue(raw); timeline != nil {
						timelines[id] = timeline
					}
				}
				continue
			}
			merged = append(merged, raw)
			continue
		}
		if key := conversationLooseKey(raw); key != "" {
			if _, ok := newerLoose[key]; ok {
				continue
			}
		}
		merged = append(merged, raw)
	}
	merged = append(merged, newer...)
	if len(timelines) == 0 {
		return merged
	}
	for i, raw := range merged {
		id := conversationMessageID(raw)
		if id == "" || codingTimelineValue(raw) != nil {
			continue
		}
		timeline, ok := timelines[id]
		if !ok {
			continue
		}
		merged[i] = messageWithCodingTimeline(raw, timeline)
	}
	return merged
}

func conversationMessageID(raw interface{}) string {
	if msg, ok := raw.(map[string]interface{}); ok {
		id, _ := msg["id"].(string)
		return strings.TrimSpace(id)
	}
	entry, ok := conversationMessageFields(raw)
	if !ok {
		return ""
	}
	return strings.TrimSpace(entry.ID)
}

func conversationLooseKey(raw interface{}) string {
	entry, ok := conversationMessageFields(raw)
	if !ok || entry.Role == "" || len(entry.Content) == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(entry.Role)) + ":" + string(entry.Content)
}

func conversationMessageFields(raw interface{}) (struct {
	ID      string          `json:"id"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}, bool) {
	var entry struct {
		ID      string          `json:"id"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return entry, false
	}
	if json.Unmarshal(data, &entry) != nil {
		return entry, false
	}
	return entry, true
}

// codingTurn is one user or assistant message used to line a lossy snapshot
// up with the transcript that still has the process list.
type codingTurn struct {
	index   int
	role    string
	content string
	raw     interface{}
}

// preserveCodingProcessRows copies codingTimeline onto incoming messages that
// lost it. The same message id is the same turn. A restored-* id is the
// memory projection of a turn, matched by role and text. The match has to
// consume every incoming turn or reach the end of the stored transcript, so
// a shared opening line is not the same turn. Any other id is a different
// turn, even when the words match. An incoming process list is kept as the
// newer one.
func preserveCodingProcessRows(stored, incoming []interface{}) ([]interface{}, bool) {
	if len(stored) == 0 || len(incoming) == 0 || !conversationHasCodingTimeline(stored) {
		return incoming, false
	}
	out := append([]interface{}(nil), incoming...)
	changed := false
	byID := make(map[string]interface{}, len(stored))
	for _, raw := range stored {
		id := conversationMessageID(raw)
		if id == "" || isRestoredConversationID(id) {
			continue
		}
		if _, exists := byID[id]; !exists {
			byID[id] = raw
		}
	}
	for i, raw := range out {
		id := conversationMessageID(raw)
		if id == "" || isRestoredConversationID(id) || codingTimelineValue(raw) != nil {
			continue
		}
		prev, ok := byID[id]
		if !ok {
			continue
		}
		timeline := codingTimelineValue(prev)
		if timeline == nil {
			continue
		}
		out[i] = messageWithCodingTimeline(raw, timeline)
		changed = true
	}
	storedTurns := codingTurns(stored)
	incomingTurns := codingTurns(out)
	offset, count := alignCodingTurns(storedTurns, incomingTurns)
	for i := 0; i < count; i++ {
		inc := incomingTurns[i]
		if codingTimelineValue(out[inc.index]) != nil {
			continue
		}
		id := conversationMessageID(out[inc.index])
		if id != "" && !isRestoredConversationID(id) {
			continue
		}
		timeline := codingTimelineValue(storedTurns[offset+i].raw)
		if timeline == nil {
			continue
		}
		out[inc.index] = messageWithCodingTimeline(out[inc.index], timeline)
		changed = true
	}
	if !changed {
		return incoming, false
	}
	return out, true
}

func isRestoredConversationID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), "restored-")
}

func codingTurns(conversation []interface{}) []codingTurn {
	turns := make([]codingTurn, 0, len(conversation))
	for i, raw := range conversation {
		role, content, ok := conversationRoleAndContent(raw)
		if !ok || (role != "user" && role != "assistant") {
			continue
		}
		turns = append(turns, codingTurn{index: i, role: role, content: content, raw: raw})
	}
	return turns
}

// alignCodingTurns lines incoming up with stored. A run counts only when it
// uses every incoming turn or reaches the end of stored. The longest run
// wins, then the rightmost start. One repeated line that matches more than
// one stored turn stays unmatched: either process list could be the wrong one.
func alignCodingTurns(stored, incoming []codingTurn) (offset, count int) {
	if len(stored) == 0 || len(incoming) == 0 {
		return 0, 0
	}
	bestOff, bestN, ties := 0, 0, 0
	for start := 0; start < len(stored); start++ {
		n := 0
		for n < len(incoming) && start+n < len(stored) &&
			stored[start+n].role == incoming[n].role &&
			stored[start+n].content == incoming[n].content {
			n++
		}
		if n == 0 || (n != len(incoming) && start+n != len(stored)) {
			continue
		}
		if n > bestN {
			bestOff, bestN, ties = start, n, 1
			continue
		}
		if n == bestN {
			ties++
			if start > bestOff {
				bestOff = start
			}
		}
	}
	if bestN == 0 || (bestN == 1 && ties > 1) {
		return 0, 0
	}
	return bestOff, bestN
}

func conversationHasCodingTimeline(conversation []interface{}) bool {
	for _, raw := range conversation {
		if codingTimelineValue(raw) != nil {
			return true
		}
	}
	return false
}

func conversationRoleAndContent(raw interface{}) (role, content string, ok bool) {
	if msg, isMap := raw.(map[string]interface{}); isMap {
		role, _ = msg["role"].(string)
		role = strings.ToLower(strings.TrimSpace(role))
		if role == "" {
			return "", "", false
		}
		// The map already holds the fields. Marshaling the whole message
		// would copy its process list on every snapshot save.
		return role, strings.TrimSpace(stringifyProjectConversationContent(msg["content"])), true
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return "", "", false
	}
	var entry struct {
		Role    string      `json:"role"`
		Content interface{} `json:"content"`
	}
	if json.Unmarshal(data, &entry) != nil {
		return "", "", false
	}
	role = strings.ToLower(strings.TrimSpace(entry.Role))
	content = strings.TrimSpace(stringifyProjectConversationContent(entry.Content))
	if role == "" {
		return "", "", false
	}
	return role, content, true
}

func codingTimelineValue(raw interface{}) interface{} {
	if msg, ok := raw.(map[string]interface{}); ok {
		return nonEmptyCodingTimeline(msg["codingTimeline"])
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var entry struct {
		CodingTimeline json.RawMessage `json:"codingTimeline"`
	}
	if json.Unmarshal(data, &entry) != nil || strings.TrimSpace(string(entry.CodingTimeline)) == "" {
		return nil
	}
	var decoded interface{}
	if json.Unmarshal(entry.CodingTimeline, &decoded) != nil {
		return nil
	}
	return nonEmptyCodingTimeline(decoded)
}

func nonEmptyCodingTimeline(value interface{}) interface{} {
	switch timeline := value.(type) {
	case nil:
		return nil
	case []interface{}:
		if len(timeline) == 0 {
			return nil
		}
		return timeline
	default:
		data, err := json.Marshal(timeline)
		if err != nil {
			return nil
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" || trimmed == "null" || trimmed == "[]" {
			return nil
		}
		var decoded interface{}
		if json.Unmarshal(data, &decoded) != nil {
			return nil
		}
		items, ok := decoded.([]interface{})
		if !ok || len(items) == 0 {
			return nil
		}
		return items
	}
}

func messageWithCodingTimeline(raw, timeline interface{}) interface{} {
	cloned := cloneJSONValue(timeline)
	switch msg := raw.(type) {
	case map[string]interface{}:
		next := make(map[string]interface{}, len(msg)+1)
		for key, value := range msg {
			next[key] = value
		}
		next["codingTimeline"] = cloned
		return next
	default:
		data, err := json.Marshal(raw)
		if err != nil {
			return raw
		}
		var generic map[string]interface{}
		if json.Unmarshal(data, &generic) != nil {
			return raw
		}
		generic["codingTimeline"] = cloned
		return generic
	}
}

func cloneJSONValue(value interface{}) interface{} {
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var cloned interface{}
	if json.Unmarshal(data, &cloned) != nil {
		return value
	}
	return cloned
}

func conversationTimestampNumber(value interface{}) int64 {
	switch typed := value.(type) {
	case float64:
		return int64(typed)
	case float32:
		return int64(typed)
	case int:
		return int64(typed)
	case int32:
		return int64(typed)
	case int64:
		return typed
	case uint:
		return int64(typed)
	case uint32:
		return int64(typed)
	case uint64:
		return int64(typed)
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			return parsed
		}
		if parsed, err := typed.Float64(); err == nil {
			return int64(parsed)
		}
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64); err == nil {
			return parsed
		}
	}
	return 0
}

func conversationMessageTimestamp(raw interface{}) int64 {
	if msg, ok := raw.(map[string]interface{}); ok {
		return conversationTimestampNumber(msg["timestamp"])
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return 0
	}
	var entry struct {
		Timestamp interface{} `json:"timestamp"`
	}
	if json.Unmarshal(data, &entry) != nil {
		return 0
	}
	return conversationTimestampNumber(entry.Timestamp)
}

// tabConversationPassesClearFence rejects snapshots created before the most
// recent clear. Browser save calls are asynchronous, so a request dispatched
// before a clear can otherwise arrive afterwards and revive old history.
func tabConversationPassesClearFence(session *TabSessionData, conversation []interface{}) bool {
	if session == nil || session.ConversationClearedAt <= 0 {
		return true
	}
	var newest int64
	for _, raw := range conversation {
		if timestamp := conversationMessageTimestamp(raw); timestamp > newest {
			newest = timestamp
		}
	}
	// Legacy/invalid snapshots cannot prove they were created after a clear;
	// retaining the empty conversation is safer than restoring stale history.
	return newest >= session.ConversationClearedAt
}

// LoadProjectTabConversation loads persisted conversation history for a tab
// from the backend session file. Returns nil if no data exists.
// This is a Wails binding method.
func (a *App) LoadProjectTabConversation(tabID string) []interface{} {
	tabID = strings.TrimSpace(tabID)
	if tabID == "" {
		return nil
	}
	persist := a.ensureProjectTabSessionPersist()
	session, err := persist.LoadSession(tabID)
	if err != nil || session == nil || len(session.Conversation) == 0 {
		return nil
	}
	// Ordinary transcripts stay off the session lifecycle lock. Only a copied
	// or forked task can still be missing its process list, and that repair
	// writes the same file a debounced snapshot replaces. Opening the memory
	// store is startup's job. A nil store reports no staged transcript, so
	// this load returns the file as stored and a later open can still repair it.
	if !a.projectHasStagedTaskTranscript(session.ProjectPath) {
		// A short transcript is returned as stored. Folding a longer one writes
		// the session file, so it takes the shared lifecycle lock and this tab's
		// stripe rather than blocking unrelated tabs.
		if len(session.Conversation) <= conversationViewHotMessages {
			return session.Conversation
		}
		a.tabWorkingDirMu.RLock()
		tabLock := a.tabConversationLock(tabID)
		tabLock.Lock()
		defer func() {
			tabLock.Unlock()
			a.tabWorkingDirMu.RUnlock()
		}()
		return a.finishProjectTabConversationLoad(persist, tabID, session, false)
	}
	a.tabWorkingDirMu.RLock()
	tabLock := a.tabConversationLock(tabID)
	tabLock.Lock()
	defer func() {
		tabLock.Unlock()
		a.tabWorkingDirMu.RUnlock()
	}()
	session, err = persist.LoadSession(tabID)
	if err != nil || session == nil || len(session.Conversation) == 0 {
		return nil
	}
	healed := a.restoreStagedCodingProcessRows(persist, session, session.ProjectPath)
	return a.finishProjectTabConversationLoad(persist, tabID, session, healed)
}

func (a *App) finishProjectTabConversationLoad(persist *ProjectTabSessionPersist, tabID string, session *TabSessionData, healed bool) []interface{} {
	if session != nil && (a.projectTabDeleting(tabID) || a.projectTaskDeleting(session.ProjectPath)) {
		return session.Conversation
	}
	if len(session.Conversation) <= conversationViewHotMessages {
		if healed {
			if err := persist.SaveSession(session); err != nil {
				log.Printf("[LoadProjectTabConversation] restore coding process rows tab=%s err=%v", tabID, err)
			}
		}
		return session.Conversation
	}
	hot := foldProjectTabConversationWindow(persist, tabID, session.Conversation)
	if len(hot) == 0 {
		return nil
	}
	session.Conversation = hot
	if err := persist.SaveSession(session); err != nil {
		log.Printf("[LoadProjectTabConversation] window tab=%s err=%v", tabID, err)
	}
	return hot
}

// LoadProjectTabConversationArchive returns earlier turns for a project or
// expert tab. The live view does not mount these until the user asks.
func (a *App) LoadProjectTabConversationArchive(tabID string) []interface{} {
	tabID = strings.TrimSpace(tabID)
	if a == nil || tabID == "" {
		return []interface{}{}
	}
	messages, err := a.ensureProjectTabSessionPersist().LoadConversationViewArchive(tabID)
	if err != nil || len(messages) == 0 {
		return []interface{}{}
	}
	return messages
}

// ---------------------------------------------------------------------------

// ensureProjectTabSessionPersist returns the shared ProjectTabSessionPersist
// instance from the App struct, lazily initializing it if nil.
func (a *App) ensureProjectTabSessionPersist() *ProjectTabSessionPersist {
	a.projectTabSessionPersistMu.Lock()
	defer a.projectTabSessionPersistMu.Unlock()
	if a.projectTabSessionPersist == nil {
		a.projectTabSessionPersist = NewProjectTabSessionPersistForBaseDir(a.getMaclawBaseDir())
	}
	return a.projectTabSessionPersist
}

// deriveTaskName generates a human-readable task name from a ProjectRecord
// when extractTitle couldn't find a good name from entry content.
// Uses preview text + workflow type + directory name as fallback layers.
func deriveTaskName(rec memory.ProjectRecord) string {
	// Layer 1: use preview if it's meaningful (not just a path or metadata).
	if rec.Preview != "" && !memory.LooksLikeFilePath(rec.Preview) {
		// Truncate to a reasonable display length.
		name := rec.Preview
		if runes := []rune(name); len(runes) > 40 {
			name = string(runes[:40]) + "..."
		}
		return name
	}

	// Layer 2: workflow type + directory name (e.g. "编码: steave2").
	dir := stripTaskDirTimestampSuffix(lastPathComponent(rec.ProjectPath))
	if rec.WorkflowType != "" {
		label := workflowTypeLabel(rec.WorkflowType)
		if label != "" {
			return label + ": " + dir
		}
	}

	// Layer 3: bare directory name.
	return dir
}

// workflowTypeLabel returns a short Chinese label for a workflow type.
func workflowTypeLabel(wfType string) string {
	switch normalizeWorkflowType(wfType) {
	case v2.WorkflowCoding:
		return "编码"
	case v2.WorkflowProductDesign:
		return "产品设计"
	case v2.WorkflowPresentationDesign:
		return "PPT 设计"
	case v2.WorkflowInnovation:
		return "创新"
	case v2.WorkflowBusinessPlan:
		return "商业计划"
	case v2.WorkflowTesting:
		return "测试"
	case v2.WorkflowLiteratureReview:
		return "文献综述"
	case v2.WorkflowResearchReport:
		return "研究报告"
	case v2.WorkflowExperimentDesign:
		return "实验设计"
	case v2.WorkflowGrantProposal:
		return "基金申请"
	case v2.WorkflowPaperWriting:
		return "论文写作"
	case v2.WorkflowProjectProposal:
		return "项目提案"
	case v2.WorkflowEventPlanning:
		return "活动策划"
	case v2.WorkflowCompetitiveAnalysis:
		return "竞品分析"
	case v2.WorkflowBidResponse:
		return "招投标"
	case v2.WorkflowBidReview:
		return "标书检查"
	case v2.WorkflowContractReview:
		return "合同审查"
	case v2.WorkflowDueDiligence:
		return "尽职调查"
	case v2.WorkflowComplianceAudit:
		return "合规审计"
	case v2.WorkflowPatentAnalysis:
		return "专利分析"
	case v2.WorkflowPatentApplication:
		return "中国专利申请"
	case v2.WorkflowUSPatentApplication:
		return "美国专利申请"
	case v2.WorkflowGaokaoApplication:
		return "高考志愿填报"
	case v2.WorkflowPaperReproduction:
		return "论文复现"
	case v2.WorkflowMaintenance:
		return "运维"
	case v2.WorkflowChangjiangScholar:
		return "长江学者申报"
	case v2.WorkflowChangjiangScholarReview:
		return "长江学者评审"
	case v2.WorkflowNSFCDistinguishedYouth:
		return "杰青"
	case v2.WorkflowNSFCExcellentYouth:
		return "优青"
	case v2.WorkflowNSFCYouth:
		return "青基"
	case v2.WorkflowNSFCGeneral:
		return "面上"
	case v2.WorkflowNSFCKey:
		return "重点"
	default:
		return wfType
	}
}
