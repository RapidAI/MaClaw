package guiapp

// coding_subagent_spawn.go — Codex-style nested subagents for pure coding workbench.
//
// The root full-environment CodingSubAgent (create-task coding_dev) can spawn
// specialized child agents with a clean context. Children cannot spawn further
// (nest depth hard cap), matching Codex depth control.

import (
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
)

const (
	codingSubAgentSpawnToolName = codingagent.ChildSpawnToolName
	// Root pure-coding turn is depth 0; children are 1. Depth >= max cannot spawn.
	codingSubAgentMaxNestDepth = 1
	// Cap parallel fan-out per spawn call (Codex-style concurrency).
	codingSubAgentMaxParallelSpawn = 3
	// Isolated writers may share one spawn only when write-sets are disjoint.
	codingSubAgentMaxParallelWorkers = 2
)

// codingSubAgentRole is retained as a GUI-facing alias while the canonical
// role vocabulary lives in corelib for TUI and MaClawSrv reuse.
type codingSubAgentRole = codingagent.Role

const (
	codingRoleWorker   = codingagent.RoleWorker   // isolated worktree implementation child
	codingRoleExplorer = codingagent.RoleExplorer // read-only map/search
	codingRoleReviewer = codingagent.RoleReviewer // strict read-only review
	// codingReviewModelRoute marks a read-only child that must keep the
	// review model. The reasoning route must not replace it.
	codingReviewModelRoute = "coding-review"
)

// codingReviewModelForChild, when set, replaces the review-model lookup.
// Tests install it so a child constructor does not need a saved profile.
// It stays nil in production: the spawn path reaches this resolver, and a
// package-level initializer would cycle.
var codingReviewModelForChild func(*IMMessageHandler, string) corelib.MaclawLLMConfig

// codingNestedChildLLMConfig is the model a spawned child runs. Bug-cause
// investigation is a background read-only child, so explorer and reviewer use
// the review model exactly. A worker edits files and keeps the parent's
// coding model. An unusable review pair stays on that coding model.
func codingNestedChildLLMConfig(parentCfg, reviewCfg corelib.MaclawLLMConfig, role codingSubAgentRole) corelib.MaclawLLMConfig {
	if role != codingRoleExplorer && role != codingRoleReviewer {
		return parentCfg
	}
	if strings.TrimSpace(reviewCfg.Model) == "" || strings.TrimSpace(reviewCfg.URL) == "" {
		return parentCfg
	}
	if reviewCfg.RouteSource != mcpCallerModelRoute {
		reviewCfg.RouteSource = codingReviewModelRoute
	}
	reviewCfg.EnablePromptCache = true
	return reviewCfg
}

func codingNestedChildLLMConfigFrom(handler *IMMessageHandler, ownerID string, parentCfg corelib.MaclawLLMConfig, role codingSubAgentRole) (corelib.MaclawLLMConfig, bool) {
	var review corelib.MaclawLLMConfig
	switch {
	case codingReviewModelForChild != nil:
		review = codingReviewModelForChild(handler, ownerID)
	case handler != nil:
		review = handler.codingPlanLLMConfigForSession(ownerID)
	}
	cfg := codingNestedChildLLMConfig(parentCfg, review, role)
	// The lock is the fact that a usable review pair was selected. Route
	// source stays mcp-caller for that pair, and RouteTurn would otherwise
	// attach Hub workload hints after the coding-review check.
	locked := (role == codingRoleExplorer || role == codingRoleReviewer) &&
		strings.TrimSpace(review.Model) != "" && strings.TrimSpace(review.URL) != ""
	return cfg, locked
}

// codingChildReviewContextHeader is the first line of the findings the host
// shows a fresh parent after a read-only child finishes. It is prompt text.
// The bug-fix gate does not treat it as authorization: the model can echo it.
const codingChildReviewContextHeader = codingagent.ChildResultHeader

// codingReviewChildRequiredMessage blocks a root bug-fix turn from filing the
// root cause, or editing an existing file, on the coding model. The
// investigation is the background read-only child.
const codingReviewChildRequiredMessage = "bug-fix edit blocked: bug-cause investigation must run as a background read-only spawn_coding_agent child (explorer or reviewer) on the review model before report_localization or file edits"

// bugInvestigationNeedsReviewChild is true only for a ledger-backed root that
// can admit a background child and is not already the host's child-result
// review. A turn without a runtime attempt has no background handoff, so it
// keeps the ordinary localization gate. childResultReview is the host fact
// that this attempt was started with a parent continuation id.
func bugInvestigationNeedsReviewChild(canSpawn, gateOn, horizon, childResultReview bool, attempt *codingruntime.Attempt, taskText string) bool {
	if !canSpawn || !gateOn || horizon || childResultReview || attempt == nil {
		return false
	}
	return codingTaskNeedsLocalization(taskText)
}

// applyCodingChildResultReview marks a fresh parent attempt that the host
// started with a continuation id. An empty id is a normal root turn.
func applyCodingChildResultReview(sa *CodingSubAgent, continuationAttemptID string) {
	if sa == nil || strings.TrimSpace(continuationAttemptID) == "" {
		return
	}
	sa.childResultReview = true
}

func (c *codingSubAgentCallbacks) bugInvestigationNeedsReviewChild() bool {
	if c == nil || c.subagent == nil {
		return false
	}
	text := ""
	if c.task != nil {
		text = c.task.Title + "\n" + c.task.Description
	}
	return bugInvestigationNeedsReviewChild(c.subagent.canSpawnCodingAgent(), c.codingQualityGateOn(), c.subagent.horizonPosture, c.subagent.childResultReview, c.subagent.runtimeAttempt, text)
}

func (c *remoteCodingCallbacks) bugInvestigationNeedsReviewChild() bool {
	if c == nil || c.agent == nil {
		return false
	}
	review := strings.TrimSpace(c.agent.runtimeParentContinuationAttemptID) != ""
	return bugInvestigationNeedsReviewChild(c.agent.canSpawnRemoteCodingAgent(), c.remoteQualityGateEnabled(), false, review, c.agent.runtimeAttempt, c.task+"\n"+c.taskContext)
}

// localChildToolCategories maps the shared capability classes onto the
// desktop's own tool names. The desktop implements every class, so a
// read-only child here reads, searches, validates and browses like the
// service and the cloud child do.
var localChildToolCategories = map[codingagent.ToolCategory][]string{
	codingagent.CategoryRead:   {"read_file", "list_directory"},
	codingagent.CategorySearch: {"Glob", "ripgrep", codeNavigationToolName, codeSearchToolName, "git_diff"},
	codingagent.CategoryWeb:    {"web_search", "web_fetch"},
	// Reviewer-only: shell validation under the read-only whitelist in
	// codingagent.reviewerShellInvocationAllowed (ToolPolicy.IsToolCallAllowed).
	// The explorer map stays shell-free by design.
	codingagent.CategoryShell: {"bash"},
}

// localChildExtraTools are the desktop-only capabilities a read-only child
// may use on top of the shared classes.
var localChildExtraTools = map[string]bool{
	reportLocalizationToolName:       true,
	"ocr_recognize":                  true,
	"current_datetime":               true,
	"coding_knowledge_search":        true,
	"knowledge_search":               true,
	"knowledge_image_search":         true,
	"memory_search":                  true,
	"data_ontology_readiness":        true,
	"data_ontology_search_terms":     true,
	"data_ontology_get_term":         true,
	"data_ontology_check_answerable": true,
	"data_ontology_ask":              true,
}

var codingSubAgentSpawnRoleTools = map[codingSubAgentRole]map[string]bool{
	codingRoleExplorer: codingagent.ChildToolPolicy(codingRoleExplorer, localChildToolCategories, localChildExtraTools).Allowed,
	codingRoleReviewer: codingagent.ChildToolPolicy(codingRoleReviewer, localChildToolCategories, localChildExtraTools).Allowed,
	// worker: nil map means "all standard coding tools except spawn"
}

func parseCodingSubAgentRole(raw string) (codingSubAgentRole, error) {
	return codingagent.ParseRole(raw)
}

func (s *CodingSubAgent) canSpawnCodingAgent() bool {
	if s == nil || !s.fullEnvironment {
		return false
	}
	if s.nestDepth >= codingSubAgentMaxNestDepth {
		return false
	}
	// Only the full-environment root may spawn. Inspection children stay
	// read-only; local workers run in isolated worktrees and merge back.
	role := s.role
	if role == "" {
		role = codingRoleWorker
	}
	return role == codingRoleWorker
}

func (s *CodingSubAgent) toolAllowedForRole(name string) bool {
	if s == nil {
		return true
	}
	name = canonicalCodingSubAgentToolName(name)
	if name == codingSubAgentSpawnToolName {
		return s.canSpawnCodingAgent()
	}
	role := s.role
	if role == "" || role == codingRoleWorker {
		// Worker uses the full static/dynamic coding surface.
		return true
	}
	allowed, ok := codingSubAgentSpawnRoleTools[role]
	if !ok {
		return false
	}
	return (codingagent.ToolPolicy{Role: role, Allowed: allowed}).Allows(name)
}

// toolCallAllowedForRole is the execution-time companion to
// toolAllowedForRole. Inspection roles may expose observational web_fetch,
// but destination aliases turn that tool into a write and must be rejected
// before the host handler sees them.
func (s *CodingSubAgent) toolCallAllowedForRole(name string, args map[string]interface{}) (bool, string) {
	if s == nil {
		return false, "coding subagent is unavailable"
	}
	name = canonicalCodingSubAgentToolName(name)
	role := s.role
	if role == "" || role == codingRoleWorker {
		if !s.toolAllowedForRole(name) {
			return false, fmt.Sprintf("tool %s is not available for nested role %q", name, s.role)
		}
		return true, ""
	}
	allowed, ok := codingSubAgentSpawnRoleTools[role]
	if !ok {
		return false, fmt.Sprintf("tool %s is not available for nested role %q", name, s.role)
	}
	return (codingagent.ToolPolicy{Role: role, Allowed: allowed, Normalize: canonicalCodingSubAgentToolName}).IsToolCallAllowed(name, args)
}

func buildSpawnCodingAgentToolDefinition() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name": codingSubAgentSpawnToolName,
			"description": "Spawn a nested coding subagent with a clean context (Codex-style). " +
				"Bug root-cause investigation is a background explorer or reviewer child; the host runs that child on the review model. " +
				"Use explorer/reviewer for independent repository inspection, or worker for an isolated implementation child. " +
				"worker and the parent edit with the coding model. " +
				"worker requires files[] (exact write-set) and runs in a git worktree isolate. " +
				"Two local workers may run in parallel only when their files do not overlap; merge stays sequential. " +
				"Remote workers always run sequentially. Children cannot spawn further subagents. " +
				"agents[] max 3; inspection-only batches may run in parallel.",
			"parameters": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"role": map[string]interface{}{
						"type":        "string",
						"description": "Single-agent role: explorer | reviewer | worker (default explorer). Ignored when agents[] is set.",
					},
					"task": map[string]interface{}{
						"type":        "string",
						"description": "Single-agent task description (required unless agents[] is set).",
					},
					"context": map[string]interface{}{
						"type":        "string",
						"description": "Optional extra context for the single agent (paths, constraints, acceptance).",
					},
					"files": map[string]interface{}{
						"type":        "array",
						"description": "Required for worker: exact files or directories this child may change. No wildcards.",
						"items":       map[string]interface{}{"type": "string"},
					},
					"agents": map[string]interface{}{
						"type":        "array",
						"description": "Optional fan-out (max 3). Each item: {role, task, context?, files?}. Two local workers run in parallel only when files do not overlap; remote workers stay sequential.",
						"items": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"role":    map[string]interface{}{"type": "string", "description": "explorer | reviewer | worker"},
								"task":    map[string]interface{}{"type": "string", "description": "What this agent should do"},
								"context": map[string]interface{}{"type": "string", "description": "Optional context"},
								"files":   map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Required for worker"},
							},
							"required": []string{"task"},
						},
					},
				},
			},
		},
	}
}

type codingSpawnSpec struct {
	Role        codingSubAgentRole
	Task        string
	Context     string
	Files       []string
	projectPath string // required isolate root for a worker; empty is fail-closed
}

func codingSpawnStringArg(v interface{}) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case fmt.Stringer:
		return strings.TrimSpace(t.String())
	case float64:
		// JSON numbers sometimes leak through loose tool arg decoding.
		if t == float64(int64(t)) {
			return strings.TrimSpace(fmt.Sprintf("%d", int64(t)))
		}
		return strings.TrimSpace(fmt.Sprintf("%v", t))
	case int:
		return fmt.Sprintf("%d", t)
	case int64:
		return fmt.Sprintf("%d", t)
	case bool:
		return fmt.Sprintf("%v", t)
	default:
		return ""
	}
}

func parseCodingSpawnSpecs(args map[string]interface{}) ([]codingSpawnSpec, error) {
	if args == nil {
		return nil, fmt.Errorf("missing arguments")
	}
	if raw, ok := args["agents"]; ok && raw != nil {
		list, ok := raw.([]interface{})
		if !ok {
			return nil, fmt.Errorf("agents must be an array")
		}
		if len(list) == 0 {
			return nil, fmt.Errorf("agents array is empty")
		}
		if len(list) > codingSubAgentMaxParallelSpawn {
			return nil, fmt.Errorf("too many agents (%d); max parallel is %d", len(list), codingSubAgentMaxParallelSpawn)
		}
		out := make([]codingSpawnSpec, 0, len(list))
		for i, item := range list {
			m, ok := item.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("agents[%d] must be an object", i)
			}
			task := codingSpawnStringArg(m["task"])
			if task == "" {
				return nil, fmt.Errorf("agents[%d].task is required", i)
			}
			role, err := parseCodingSpawnRole(codingSpawnStringArg(m["role"]))
			if err != nil {
				return nil, fmt.Errorf("agents[%d]: %w", i, err)
			}
			files, err := parseCodingSpawnFiles(m["files"])
			if err != nil {
				return nil, fmt.Errorf("agents[%d]: %w", i, err)
			}
			if err := requireWorkerSpawnFiles(role, files); err != nil {
				return nil, fmt.Errorf("agents[%d]: %w", i, err)
			}
			out = append(out, codingSpawnSpec{
				Role:    role,
				Task:    task,
				Context: codingSpawnStringArg(m["context"]),
				Files:   files,
			})
		}
		return out, nil
	}
	task := codingSpawnStringArg(args["task"])
	if task == "" {
		return nil, fmt.Errorf("task is required (or pass agents[])")
	}
	role, err := parseCodingSpawnRole(codingSpawnStringArg(args["role"]))
	if err != nil {
		return nil, err
	}
	files, err := parseCodingSpawnFiles(args["files"])
	if err != nil {
		return nil, err
	}
	if err := requireWorkerSpawnFiles(role, files); err != nil {
		return nil, err
	}
	return []codingSpawnSpec{{
		Role:    role,
		Task:    task,
		Context: codingSpawnStringArg(args["context"]),
		Files:   files,
	}}, nil
}

func parseCodingSpawnRole(raw string) (codingSubAgentRole, error) {
	if strings.TrimSpace(raw) == "" {
		return codingRoleExplorer, nil
	}
	return parseCodingSubAgentRole(raw)
}

func parseCodingSpawnFiles(raw interface{}) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	switch typed := raw.(type) {
	case []interface{}:
		out := make([]string, 0, len(typed))
		for i, item := range typed {
			path := codingSpawnStringArg(item)
			if path == "" {
				return nil, fmt.Errorf("files[%d] must be a non-empty path", i)
			}
			out = append(out, path)
		}
		return out, nil
	case []string:
		out := make([]string, 0, len(typed))
		for i, item := range typed {
			path := strings.TrimSpace(item)
			if path == "" {
				return nil, fmt.Errorf("files[%d] must be a non-empty path", i)
			}
			out = append(out, path)
		}
		return out, nil
	case string:
		path := strings.TrimSpace(typed)
		if path == "" {
			return nil, nil
		}
		return []string{path}, nil
	default:
		return nil, fmt.Errorf("files must be an array of paths")
	}
}

func requireWorkerSpawnFiles(role codingSubAgentRole, files []string) error {
	if role != codingRoleWorker {
		return nil
	}
	if len(files) == 0 {
		return fmt.Errorf("worker requires files write-set")
	}
	return nil
}

func codingSpawnHasWorker(specs []codingSpawnSpec) bool {
	for _, spec := range specs {
		if spec.Role == codingRoleWorker {
			return true
		}
	}
	return false
}

// shouldParallelizeCodingSpawn may parallelize only inspection children. Their
// corelib admission policy is read-only, so they cannot write the workspace.
func shouldParallelizeCodingSpawn(specs []codingSpawnSpec) bool {
	if len(specs) <= 1 {
		return false
	}
	for _, s := range specs {
		if s.Role != codingRoleExplorer && s.Role != codingRoleReviewer {
			return false
		}
	}
	return true
}

func codingSpawnRoleMaxIterations(role codingSubAgentRole) int {
	switch role {
	// The explorer's brief sends it to the web for third-party facts
	// (codingSpawnRolePromptHint), and a fetched page pages in ~16KB windows.
	// A genuine research pass needs headroom past the local-code budget: the
	// 2026-12-18 porting explorer died at 40 ("max iterations reached")
	// mid-research with unique-arg calls the drift detector rightly let
	// through. 64 keeps the nested-cost guard while absorbing one
	// fetch-paging detour. Reviewers stay read-mostly local checks.
	case codingRoleExplorer:
		return 64
	case codingRoleReviewer:
		return 50
	default:
		return codingSubAgentPerTaskMaxIterations
	}
}

func codingSpawnRolePromptHint(role codingSubAgentRole) string {
	switch role {
	case codingRoleExplorer:
		return "你是只读探索子代理（explorer）：结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node）。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。禁止写文件或改仓库。遇到陌生概念、精确报错、第三方依赖/API/协议或版本兼容性问题时，必须用 web_search 搜索并优先核对官方来源，不能凭记忆猜测。完成后给出结构化发现（关键路径、符号、外部来源、风险点）。"
	case codingRoleReviewer:
		return "你是审查/验证子代理（reviewer）：可读代码、跑 shell 检查与 git_diff，禁止 write/edit 改文件。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。涉及陌生或版本敏感的第三方事实时，必须用 web_search 核对；完成后给出问题清单、外部来源、验证结果与建议。"
	default:
		return "你是实现子代理（worker）：在隔离 git worktree 中完成指定实现/修复，只改声明过的 files，改完后自行验证。你不能再 spawn 更深层子代理。"
	}
}

func isolatedWorkerWriteSets(projectPath string, specs []codingSpawnSpec) ([]codingruntime.WriteSet, error) {
	scope := codingruntime.WriteScope{Mode: "local", ProjectRef: projectPath}
	out := make([]codingruntime.WriteSet, 0, len(specs))
	for i, spec := range specs {
		if spec.Role != codingRoleWorker {
			continue
		}
		set, err := codingruntime.NormalizeWriteSet(scope, spec.Files)
		if err != nil {
			return nil, fmt.Errorf("agent[%d]: %w", i, err)
		}
		if set.Unknown || len(set.Claims) == 0 {
			return nil, fmt.Errorf("agent[%d]: worker requires a concrete files write-set", i)
		}
		out = append(out, set)
	}
	return out, nil
}

func allCodingSpawnWorkers(specs []codingSpawnSpec) bool {
	if len(specs) == 0 {
		return false
	}
	for _, spec := range specs {
		if spec.Role != codingRoleWorker {
			return false
		}
	}
	return true
}

func canParallelizeIsolatedWriteSets(sets []codingruntime.WriteSet) bool {
	if len(sets) != codingSubAgentMaxParallelWorkers {
		return false
	}
	return !codingruntime.CanAdmitParallelWriters(sets[0], sets[1], true, true, true).Conflicts
}

func canParallelizeIsolatedWorkers(projectPath string, specs []codingSpawnSpec) bool {
	if len(specs) != codingSubAgentMaxParallelWorkers || !allCodingSpawnWorkers(specs) {
		return false
	}
	sets, err := isolatedWorkerWriteSets(projectPath, specs)
	if err != nil {
		return false
	}
	return canParallelizeIsolatedWriteSets(sets)
}

func validateIsolatedWorkerSpecs(projectPath string, specs []codingSpawnSpec) error {
	_, err := isolatedWorkerWriteSets(projectPath, specs)
	return err
}

func newCodingSpawnProgress(onProgress func(string)) (progress, child func(string)) {
	var mu sync.Mutex
	progress = func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		emitCodingSubAgentProgress(onProgress, msg)
	}
	child = func(text string) {
		if onProgress == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		onProgress(text)
	}
	return progress, child
}

func attachSpawnChildError(existing, extra string) string {
	extra = strings.TrimSpace(extra)
	if extra == "" {
		return existing
	}
	if strings.TrimSpace(existing) == "" {
		return extra
	}
	return compactSubAgentErrorSummary(existing) + "; " + extra
}

func codingSpawnWorkerIsolatePath(spec codingSpawnSpec) (string, error) {
	if spec.Role != codingRoleWorker {
		return strings.TrimSpace(spec.projectPath), nil
	}
	projectPath := strings.TrimSpace(spec.projectPath)
	if projectPath == "" {
		return "", fmt.Errorf("worker spawn requires an isolated workspace")
	}
	return projectPath, nil
}

func codingSpawnLocalPathsEqual(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if left == "" || right == "" {
		return false
	}
	absLeft, errLeft := filepath.Abs(left)
	absRight, errRight := filepath.Abs(right)
	if errLeft != nil || errRight != nil {
		return filepath.Clean(left) == filepath.Clean(right)
	}
	return filepath.Clean(absLeft) == filepath.Clean(absRight)
}

// codingSpawnRunNestedAgent is the worker body. Tests replace it so a
// deferred-checkout spawn can be exercised without a model call. Nil runs
// the real nested agent. The default is not an initializer: that reference
// cycles back through the spawn tool.
var codingSpawnRunNestedAgent func(parent *CodingSubAgent, spec codingSpawnSpec, parentCB *codingSubAgentCallbacks, onProgress func(string)) *CodingSubAgentResult

func codingSpawnInvokeNestedAgent(parent *CodingSubAgent, spec codingSpawnSpec, parentCB *codingSubAgentCallbacks, onProgress func(string)) *CodingSubAgentResult {
	if codingSpawnRunNestedAgent != nil {
		return codingSpawnRunNestedAgent(parent, spec, parentCB, onProgress)
	}
	return parent.runNestedCodingAgent(spec, parentCB, onProgress)
}

// codingSpawnSharedCheckout reports that this parent is already the private
// checkout of a deferred parallel turn. A second worktree cannot be created
// inside that directory.
func codingSpawnSharedCheckout(parentProject string) bool {
	turn := codingParallelTurnForExec(parentProject)
	return turn != nil && turn.deferred && turn.wt != nil
}

// codingSpawnIsolateAllowed rejects a worker whose isolate is the parent's
// own directory, except when that directory is the deferred checkout. The
// turn merge is what lands those bytes on the user's tree.
func codingSpawnIsolateAllowed(parentProject, isolate string) bool {
	if !codingSpawnLocalPathsEqual(isolate, parentProject) {
		return true
	}
	return codingSpawnSharedCheckout(parentProject)
}

func isolatedWorkerShouldKeepWorktree(wt *codingWorkbenchWorktree, res *CodingSubAgentResult) bool {
	if res != nil && (len(res.FilesModified) > 0 || len(res.FilesCreated) > 0) {
		return true
	}
	dirty, probed := wt.hasLocalChanges()
	if !probed {
		return true
	}
	return dirty
}

func validateRemoteIsolatedWorkerSpecs(projectDir string, specs []codingSpawnSpec) error {
	if err := validateIsolatedWorkerSpecs(projectDir, specs); err != nil {
		return err
	}
	for i, spec := range specs {
		if spec.Role != codingRoleWorker {
			continue
		}
		if err := validateRemoteIsolateWriteClaims(spec.Files); err != nil {
			return fmt.Errorf("agent[%d]: %w", i, err)
		}
	}
	return nil
}

func codingSpawnBatchHeader(label string, count, passed, failed int, mode string) string {
	if failed > 0 {
		return fmt.Sprintf("错误: %s 有子代理失败 passed=%d failed=%d mode=%s\n", label, passed, failed, mode)
	}
	return fmt.Sprintf("%s completed: %d agent(s) mode=%s\n", label, count, mode)
}

// codingSpawnRemoteFailure prefixes a remote spawn error so
// remoteCodingToolOutcome classifies it as failed. Local spawn already
// returns codingToolOutcomeFailed; remote only has the result string.
func codingSpawnRemoteFailure(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return "错误: spawn_coding_agent failed"
	}
	if strings.HasPrefix(msg, "错误") {
		return msg
	}
	return "错误: " + msg
}

// codingSpawnTaskTitle is the child executor's task title. The description
// still carries the task. A recovery marker on the title tells the child to
// go find the rest of an assignment it already has.
func codingSpawnTaskTitle(role codingSubAgentRole, task string) string {
	return fmt.Sprintf("[%s] %s", role, codingPromptChannelText(task, 80))
}

func appendCodingSpawnChildReport(b *strings.Builder, idx int, role codingSubAgentRole, task, status string, iterations, toolCalls int, mergeNote, summary, errText string, modified, created []string) {
	if b == nil {
		return
	}
	b.WriteString(fmt.Sprintf("\n### agent[%d] role=%s task=%q\n", idx, role, codingPromptChannelText(task, 120)))
	b.WriteString(fmt.Sprintf("status=%s iterations=%d tools=%d\n", status, iterations, toolCalls))
	if mergeNote != "" {
		b.WriteString("merge: ")
		b.WriteString(mergeNote)
		b.WriteString("\n")
	}
	if summary = codingPromptChannelText(summary, codingSubAgentModelSummaryMaxRunes); summary != "" {
		b.WriteString("summary:\n")
		b.WriteString(summary)
		b.WriteString("\n")
	}
	if errText != "" {
		b.WriteString("error: ")
		b.WriteString(compactSubAgentErrorSummary(errText))
		b.WriteString("\n")
	}
	if len(modified) > 0 {
		b.WriteString("files_modified: ")
		b.WriteString(strings.Join(modified, ", "))
		b.WriteString("\n")
	}
	if len(created) > 0 {
		b.WriteString("files_created: ")
		b.WriteString(strings.Join(created, ", "))
		b.WriteString("\n")
	}
}

func markLocalInspectionSpawnWriteFailure(role codingSubAgentRole, res *CodingSubAgentResult) {
	if res == nil || role == codingRoleWorker {
		return
	}
	if len(res.FilesModified) == 0 && len(res.FilesCreated) == 0 {
		return
	}
	res.Status = TaskExecFailed
	msg := "inspection child reported workspace writes"
	if strings.TrimSpace(res.Error) == "" {
		res.Error = msg
		return
	}
	res.Error = compactSubAgentErrorSummary(res.Error) + "; " + msg
}

func markRemoteInspectionSpawnWriteFailure(role codingSubAgentRole, res *RemoteCodingSubAgentResult) {
	if res == nil || role == codingRoleWorker {
		return
	}
	if len(res.FilesModified) == 0 && len(res.FilesCreated) == 0 {
		return
	}
	res.Status = "failed"
	msg := "inspection child reported workspace writes"
	if strings.TrimSpace(res.Error) == "" {
		res.Error = msg
		return
	}
	res.Error = compactSubAgentErrorSummary(res.Error) + "; " + msg
}

func (c *codingSubAgentCallbacks) executeIsolatedWorkerSpawn(specs []codingSpawnSpec) codingToolExecutionResult {
	if c == nil || c.subagent == nil {
		return codingToolExecutionResult{Text: "coding subagent is unavailable", Outcome: codingToolOutcomeFailed}
	}
	parent := c.subagent
	sets, err := isolatedWorkerWriteSets(parent.projectPath, specs)
	if err != nil {
		return codingToolExecutionResult{Text: "spawn_coding_agent: " + err.Error(), Outcome: codingToolOutcomeFailed}
	}
	// Two workers can share a private worktree only when each has its own
	// checkout. A deferred turn has one checkout, so those workers take the
	// sequential path and the snapshot fence below.
	sharedCheckout := codingSpawnSharedCheckout(parent.projectPath)
	if !sharedCheckout && allCodingSpawnWorkers(specs) && canParallelizeIsolatedWriteSets(sets) {
		return c.executeParallelIsolatedWorkerSpawn(specs)
	}

	progress, childProgress := newCodingSpawnProgress(parent.onProgress)
	launch := "sequential isolated worker"
	if sharedCheckout {
		launch = "sequential shared checkout"
	}
	progress(fmt.Sprintf("spawn_coding_agent: launching %d nested agent(s) (%s)", len(specs), launch))
	var body strings.Builder
	passed := 0
	for i, spec := range specs {
		if parent.loopCtx != nil && parent.loopCtx.IsCancelled() {
			appendCodingSpawnChildReport(&body, i, spec.Role, spec.Task, string(TaskExecFailed), 0, 0, "", "", "coding subagent cancelled before nested agent start", nil, nil)
			continue
		}
		progress(fmt.Sprintf("nested agent [%d/%d] role=%s starting", i+1, len(specs), spec.Role))
		res, mergeNote, err := c.runIsolatedOrInspectionSpawn(spec, i, childProgress)
		if res == nil {
			res = &CodingSubAgentResult{Status: TaskExecFailed, Error: "nested coding agent returned nil"}
		}
		if err != nil {
			res.Status = TaskExecFailed
			res.Error = attachSpawnChildError(res.Error, err.Error())
		}
		markLocalInspectionSpawnWriteFailure(spec.Role, res)
		if res.Status == TaskExecPassed {
			passed++
		}
		progress(fmt.Sprintf("nested agent [%d/%d] role=%s finished status=%s", i+1, len(specs), spec.Role, res.Status))
		appendCodingSpawnChildReport(&body, i, spec.Role, spec.Task, string(res.Status), res.Iterations, res.ToolCalls, mergeNote, res.Summary, res.Error, res.FilesModified, res.FilesCreated)
	}
	failed := len(specs) - passed
	out := strings.TrimSpace(codingSpawnBatchHeader("spawn_coding_agent", len(specs), passed, failed, "sequential") + body.String() + fmt.Sprintf("\npassed=%d failed=%d\n", passed, failed))
	if failed > 0 {
		return codingToolExecutionResult{Text: out, Outcome: codingToolOutcomeFailed}
	}
	return codingToolExecutionResult{Text: out, Outcome: codingToolOutcomeSuccess}
}

func (c *codingSubAgentCallbacks) executeParallelIsolatedWorkerSpawn(specs []codingSpawnSpec) codingToolExecutionResult {
	if c == nil || c.subagent == nil {
		return codingToolExecutionResult{Text: "coding subagent is unavailable", Outcome: codingToolOutcomeFailed}
	}
	parent := c.subagent
	if codingSpawnSharedCheckout(parent.projectPath) {
		return c.executeIsolatedWorkerSpawn(specs)
	}
	progress, childProgress := newCodingSpawnProgress(parent.onProgress)

	type workerItem struct {
		spec      codingSpawnSpec
		wt        *codingWorkbenchWorktree
		result    *CodingSubAgentResult
		mergeNote string
	}
	items := make([]workerItem, len(specs))
	created := make([]*codingWorkbenchWorktree, 0, len(specs))
	for i, spec := range specs {
		items[i].spec = spec
		wt, err := createCodingWorkbenchWorktree(parent.projectPath, i+1, "spawn-worker")
		if err != nil {
			cleanupCodingWorkbenchWorktrees(created, false)
			return codingToolExecutionResult{Text: "spawn_coding_agent: create isolated worktree: " + err.Error(), Outcome: codingToolOutcomeFailed}
		}
		if wt == nil {
			cleanupCodingWorkbenchWorktrees(created, false)
			return codingToolExecutionResult{Text: "spawn_coding_agent: worker spawn requires a git repository with at least one commit", Outcome: codingToolOutcomeFailed}
		}
		if strings.TrimSpace(wt.ProjectPath) == "" {
			wt.cleanup(false)
			cleanupCodingWorkbenchWorktrees(created, false)
			return codingToolExecutionResult{Text: "spawn_coding_agent: worker spawn requires an isolated workspace", Outcome: codingToolOutcomeFailed}
		}
		items[i].wt = wt
		items[i].spec.projectPath = wt.ProjectPath
		created = append(created, wt)
	}

	progress(fmt.Sprintf("spawn_coding_agent: launching %d nested agent(s) (parallel isolated worker)", len(specs)))
	var wg sync.WaitGroup
	for i := range items {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if parent.loopCtx != nil && parent.loopCtx.IsCancelled() {
				items[i].result = &CodingSubAgentResult{Status: TaskExecFailed, Error: "coding subagent cancelled before nested agent start"}
				return
			}
			progress(fmt.Sprintf("nested agent [%d/%d] role=%s starting", i+1, len(items), items[i].spec.Role))
			items[i].result = parent.runNestedCodingAgent(items[i].spec, c, childProgress)
			status := "unknown"
			if items[i].result != nil {
				status = string(items[i].result.Status)
			}
			progress(fmt.Sprintf("nested agent [%d/%d] role=%s finished status=%s", i+1, len(items), items[i].spec.Role, status))
		}(i)
	}
	wg.Wait()

	mergeBlocked := false
	var body strings.Builder
	passed := 0
	for i := range items {
		res := items[i].result
		if res == nil {
			res = &CodingSubAgentResult{Status: TaskExecFailed, Error: "nested coding agent returned nil"}
			items[i].result = res
		}
		if items[i].wt != nil {
			if res.Status != TaskExecPassed || mergeBlocked {
				keep := isolatedWorkerShouldKeepWorktree(items[i].wt, res)
				if mergeBlocked && res.Status == TaskExecPassed {
					res.Status = TaskExecFailed
					res.Error = attachSpawnChildError(res.Error, "merge skipped after earlier isolated-worker merge failure")
					keep = true
				}
				items[i].wt.cleanup(keep)
			} else if merged, note, err := items[i].wt.mergeBack(parent.projectPath, items[i].spec.Files); err != nil {
				items[i].mergeNote = note
				res.Status = TaskExecFailed
				res.Error = attachSpawnChildError(res.Error, err.Error())
				items[i].wt.cleanup(true)
				mergeBlocked = true
			} else {
				items[i].mergeNote = note
				items[i].wt.cleanup(false)
				if res.FilesModified != nil {
					res.FilesModified = remapWorktreePaths(res.FilesModified, items[i].spec.projectPath, parent.projectPath)
				}
				if res.FilesCreated != nil {
					res.FilesCreated = remapWorktreePaths(res.FilesCreated, items[i].spec.projectPath, parent.projectPath)
				}
				res.DiffStat = remapWorktreeDiffStat(res.DiffStat, items[i].spec.projectPath, parent.projectPath)
				c.mergeSpawnedFileAudit(res.FilesModified, res.FilesCreated)
				if !merged && strings.TrimSpace(items[i].mergeNote) == "" {
					items[i].mergeNote = "worktree produced no mergeable file changes"
				}
			}
		}
		if res.Status == TaskExecPassed {
			passed++
		}
		appendCodingSpawnChildReport(&body, i, items[i].spec.Role, items[i].spec.Task, string(res.Status), res.Iterations, res.ToolCalls, items[i].mergeNote, res.Summary, res.Error, res.FilesModified, res.FilesCreated)
	}
	failed := len(items) - passed
	out := strings.TrimSpace(codingSpawnBatchHeader("spawn_coding_agent", len(items), passed, failed, "parallel") + body.String() + fmt.Sprintf("\npassed=%d failed=%d\n", passed, failed))
	if failed > 0 {
		return codingToolExecutionResult{Text: out, Outcome: codingToolOutcomeFailed}
	}
	return codingToolExecutionResult{Text: out, Outcome: codingToolOutcomeSuccess}
}

func cleanupCodingWorkbenchWorktrees(trees []*codingWorkbenchWorktree, keep bool) {
	for _, wt := range trees {
		if wt != nil {
			wt.cleanup(keep)
		}
	}
}

func (c *codingSubAgentCallbacks) runIsolatedOrInspectionSpawn(spec codingSpawnSpec, index int, onProgress func(string)) (*CodingSubAgentResult, string, error) {
	parent := c.subagent
	if spec.Role != codingRoleWorker {
		return parent.runNestedCodingAgent(spec, c, onProgress), "", nil
	}
	if codingSpawnSharedCheckout(parent.projectPath) {
		return c.runSharedCheckoutWorker(spec, onProgress)
	}
	wt, err := createCodingWorkbenchWorktree(parent.projectPath, index+1, "spawn-worker")
	if err != nil {
		return nil, "", fmt.Errorf("create isolated worktree: %w", err)
	}
	if wt == nil {
		return nil, "", fmt.Errorf("worker spawn requires a git repository with at least one commit")
	}
	if strings.TrimSpace(wt.ProjectPath) == "" {
		wt.cleanup(false)
		return nil, "", fmt.Errorf("worker spawn requires an isolated workspace")
	}
	spec.projectPath = wt.ProjectPath
	result := parent.runNestedCodingAgent(spec, c, onProgress)
	if result == nil {
		wt.cleanup(isolatedWorkerShouldKeepWorktree(wt, nil))
		return nil, "", fmt.Errorf("nested coding agent returned nil")
	}
	if result.Status != TaskExecPassed {
		wt.cleanup(isolatedWorkerShouldKeepWorktree(wt, result))
		return result, "", nil
	}
	merged, mergeNote, mergeErr := wt.mergeBack(parent.projectPath, spec.Files)
	if mergeErr != nil {
		wt.cleanup(true)
		return result, mergeNote, mergeErr
	}
	wt.cleanup(false)
	if result.FilesModified != nil {
		result.FilesModified = remapWorktreePaths(result.FilesModified, spec.projectPath, parent.projectPath)
	}
	if result.FilesCreated != nil {
		result.FilesCreated = remapWorktreePaths(result.FilesCreated, spec.projectPath, parent.projectPath)
	}
	result.DiffStat = remapWorktreeDiffStat(result.DiffStat, spec.projectPath, parent.projectPath)
	c.mergeSpawnedFileAudit(result.FilesModified, result.FilesCreated)
	if !merged && strings.TrimSpace(mergeNote) == "" {
		mergeNote = "worktree produced no mergeable file changes"
	}
	return result, mergeNote, nil
}

// runSharedCheckoutWorker edits the deferred turn's checkout in place.
// mergeBack cannot land onto that dirty tree, and a nested worktree is
// refused. The turn's own merge writes the user's directory. Every path the
// worker touches is rolled back when the run fails or leaves the declared set.
func (c *codingSubAgentCallbacks) runSharedCheckoutWorker(spec codingSpawnSpec, onProgress func(string)) (*CodingSubAgentResult, string, error) {
	parent := c.subagent
	spec.projectPath = parent.projectPath
	snap, err := codingSpawnSnapshotCheckout(spec.projectPath)
	if err != nil {
		return &CodingSubAgentResult{Status: TaskExecFailed}, "", fmt.Errorf("snapshot shared checkout: %w", err)
	}
	log.Printf("[coding-subagent-spawn] shared checkout worker project=%s", spec.projectPath)
	result := codingSpawnInvokeNestedAgent(parent, spec, c, onProgress)
	if result == nil {
		if rbErr := snap.rollback(); rbErr != nil {
			return &CodingSubAgentResult{Status: TaskExecFailed}, "", fmt.Errorf("nested coding agent returned nil; rollback: %w", rbErr)
		}
		return &CodingSubAgentResult{Status: TaskExecFailed}, "", fmt.Errorf("nested coding agent returned nil")
	}
	changed, diffErr := snap.changedPaths()
	if diffErr != nil {
		rbErr := snap.rollback()
		if rbErr != nil {
			diffErr = fmt.Errorf("%w; rollback: %v", diffErr, rbErr)
		}
		return result, "", fmt.Errorf("shared checkout diff: %w", diffErr)
	}
	if result.Status != TaskExecPassed {
		if rbErr := snap.rollback(); rbErr != nil {
			result.Error = attachSpawnChildError(result.Error, rbErr.Error())
		}
		return result, "", nil
	}
	// The worker is pointed at the project directory. That may be a
	// subdirectory of the checkout, so git's repo-relative names have to be
	// expressed from there before they are compared with the declared list.
	scoped, scopeErr := codingSpawnProjectPaths(snap.gitRoot, spec.projectPath, changed)
	if scopeErr != nil {
		if rbErr := snap.rollback(); rbErr != nil {
			return result, "", fmt.Errorf("%w; rollback: %v", scopeErr, rbErr)
		}
		return result, "", scopeErr
	}
	if err := validateCodingWorkbenchChangedFiles(spec.projectPath, scoped, spec.Files); err != nil {
		if rbErr := snap.rollback(); rbErr != nil {
			return result, "", fmt.Errorf("%w; rollback: %v", err, rbErr)
		}
		return result, "", err
	}
	c.mergeSpawnedFileAudit(result.FilesModified, result.FilesCreated)
	note := "edits kept on the shared checkout"
	if len(changed) == 0 {
		note = "shared checkout had no worker file changes"
	}
	return result, note, nil
}

func (c *codingSubAgentCallbacks) executeSpawnCodingAgent(args map[string]interface{}) codingToolExecutionResult {
	if c == nil || c.subagent == nil {
		return codingToolExecutionResult{Text: "coding subagent is unavailable", Outcome: codingToolOutcomeFailed}
	}
	parent := c.subagent
	if !parent.canSpawnCodingAgent() {
		return codingToolExecutionResult{
			Text:    fmt.Sprintf("%s unavailable: only full coding workbench root can spawn (depth=%d full_env=%v role=%q)", codingSubAgentSpawnToolName, parent.nestDepth, parent.fullEnvironment, parent.role),
			Outcome: codingToolOutcomeBlocked,
		}
	}
	specs, err := parseCodingSpawnSpecs(args)
	if err != nil {
		return codingToolExecutionResult{Text: "spawn_coding_agent: " + err.Error(), Outcome: codingToolOutcomeFailed}
	}
	if parent.loopCtx != nil && parent.loopCtx.IsCancelled() {
		return codingToolExecutionResult{Text: "coding subagent cancelled before spawn", Outcome: codingToolOutcomeFailed}
	}
	if parent.runtimeAttempt != nil && parent.runtimeStore != nil {
		current, getErr := parent.runtimeStore.GetAttempt(parent.runtimeAttempt.AttemptID)
		if getErr != nil || current.Status != codingruntime.TaskRunning {
			return codingToolExecutionResult{Text: "spawn_coding_agent: runtime parent attempt is no longer running", Outcome: codingToolOutcomeFailed}
		}
	}
	// Isolated workers stay in-process: the parent waits, keeps its lease, and
	// merges the worktree before returning. Inspection children with a Runtime
	// Attempt still use durable Ledger admission.
	if c.bugInvestigationNeedsReviewChild() && codingSpawnHasWorker(specs) {
		return codingToolExecutionResult{Text: "spawn_coding_agent: " + codingReviewChildRequiredMessage, Outcome: codingToolOutcomeBlocked}
	}
	if codingSpawnHasWorker(specs) {
		return c.executeIsolatedWorkerSpawn(specs)
	}
	if parent.runtimeAttempt != nil {
		return c.executeLedgerReadOnlySpawn(specs)
	}

	progress, childProgress := newCodingSpawnProgress(parent.onProgress)
	parallel := shouldParallelizeCodingSpawn(specs)
	mode := "sequential"
	if parallel {
		mode = "parallel"
	}
	progress(fmt.Sprintf("spawn_coding_agent: launching %d nested agent(s) (%s)", len(specs), mode))

	type spawnOutcome struct {
		idx    int
		spec   codingSpawnSpec
		result *CodingSubAgentResult
	}
	outcomes := make([]spawnOutcome, len(specs))
	runOne := func(i int, spec codingSpawnSpec) {
		if parent.loopCtx != nil && parent.loopCtx.IsCancelled() {
			outcomes[i] = spawnOutcome{
				idx:  i,
				spec: spec,
				result: &CodingSubAgentResult{
					Status: TaskExecFailed,
					Error:  "coding subagent cancelled before nested agent start",
				},
			}
			return
		}
		progress(fmt.Sprintf("nested agent [%d/%d] role=%s starting", i+1, len(specs), spec.Role))
		res := parent.runNestedCodingAgent(spec, c, childProgress)
		outcomes[i] = spawnOutcome{idx: i, spec: spec, result: res}
		status := "unknown"
		if res != nil {
			status = string(res.Status)
		}
		progress(fmt.Sprintf("nested agent [%d/%d] role=%s finished status=%s", i+1, len(specs), spec.Role, status))
	}

	if parallel {
		var wg sync.WaitGroup
		for i, spec := range specs {
			wg.Add(1)
			go func(i int, spec codingSpawnSpec) {
				defer wg.Done()
				runOne(i, spec)
			}(i, spec)
		}
		wg.Wait()
	} else {
		for i, spec := range specs {
			runOne(i, spec)
		}
	}

	// Only pass the bounded child reports to the parent. Inspection children are
	// not allowed to produce file audits and their full transcript stays out of
	// the parent conversation.
	var body strings.Builder
	passed := 0
	for _, o := range outcomes {
		res := o.result
		if res == nil {
			appendCodingSpawnChildReport(&body, o.idx, o.spec.Role, o.spec.Task, string(TaskExecFailed), 0, 0, "", "", "nil result", nil, nil)
			continue
		}
		markLocalInspectionSpawnWriteFailure(o.spec.Role, res)
		if res.Status == TaskExecPassed {
			passed++
		}
		appendCodingSpawnChildReport(&body, o.idx, o.spec.Role, o.spec.Task, string(res.Status), res.Iterations, res.ToolCalls, "", res.Summary, res.Error, res.FilesModified, res.FilesCreated)
	}
	failed := len(outcomes) - passed
	out := strings.TrimSpace(codingSpawnBatchHeader("spawn_coding_agent", len(outcomes), passed, failed, mode) + body.String() + fmt.Sprintf("\npassed=%d failed=%d\n", passed, failed))
	if failed > 0 {
		return codingToolExecutionResult{Text: out, Outcome: codingToolOutcomeFailed}
	}
	return codingToolExecutionResult{Text: out, Outcome: codingToolOutcomeSuccess}
}

func (c *codingSubAgentCallbacks) executeLedgerReadOnlySpawn(specs []codingSpawnSpec) codingToolExecutionResult {
	if c == nil || c.subagent == nil || c.subagent.runtimeAttempt == nil || c.subagent.runtimeStore == nil {
		return codingToolExecutionResult{Text: "runtime child admission is unavailable", Outcome: codingToolOutcomeFailed}
	}
	if codingSpawnHasWorker(specs) {
		return codingToolExecutionResult{Text: "spawn_coding_agent: inspection ledger admission cannot run worker children", Outcome: codingToolOutcomeFailed}
	}
	parent := c.subagent
	policy := codingruntime.PolicySnapshot{
		Digest:      codingRuntimeDigest(parent.projectPath + "\nreadonly-child"),
		ProjectRoot: parent.projectPath,
		Mode:        "local",
		ReadOnly:    true,
	}
	childSpecs := make([]codingruntime.ChildTaskSpec, 0, len(specs))
	for _, spec := range specs {
		childSpecs = append(childSpecs, codingruntime.ChildTaskSpec{Name: string(spec.Role), RequestedWork: spec.Task, ProjectRef: parent.projectPath, Mode: "local"})
	}
	service := codingruntime.ChildTaskService{Store: parent.runtimeStore}
	handles, err := service.AdmitReadOnlyChildren(parent.runtimeAttempt.AttemptID, parent.runtimeAttempt.LeaseOwner, childSpecs, policy)
	if err != nil {
		return codingToolExecutionResult{Text: "spawn_coding_agent: runtime admission failed: " + err.Error(), Outcome: codingToolOutcomeFailed}
	}
	// Admission is the completion boundary for the parent tool call. Child
	// execution happens independently, and only its bounded ledger result is
	// available to a later parent Attempt. Do not wait here: waiting would keep
	// the old parent loop alive and collapse the durable handoff back into an
	// in-process nested conversation.
	store := parent.runtimeStore
	parentTaskID := parent.runtimeAttempt.TaskID
	ownerID := parent.taskPermissionOwnerID()
	// The workbench subagent chip enumerates this task's children; record the
	// ledger parent on the sticky workbench memory for the binding to read.
	if parent.handler != nil {
		parent.handler.noteStickyCodingRuntimeTask(ownerID, parentTaskID)
	}
	resumeTarget := trustedLoopDeliveryTarget(parent.loopCtx)
	progress := parent.onProgress
	for i, handle := range handles {
		spec := specs[i]
		child := parent.newReadOnlyNestedCodingAgent(spec, c)
		// Key the child's chip trail (steps/files) by its ledger task id.
		// ExecuteReadOnlyChild copies the agent, so the run carries it.
		child.ledgerChildID = handle.TaskID
		// The child reads the parent's checkout after the parent turn returns.
		// That checkout is removed at the end of a clean merge, so keep it
		// until this child returns.
		done := codingParallelTrackExec(parent.projectPath)
		go func(handle codingruntime.ChildTaskHandle, child *CodingSubAgent, done func()) {
			defer done()
			runAdmittedLocalReadOnlyChild(store, parentTaskID, handle, policy, child, progress, ownerID, resumeTarget)
		}(handle, child, done)
	}
	return codingToolExecutionResult{Text: formatAdmittedReadOnlyChildHandles(handles), Outcome: codingToolOutcomeSuccess}
}

// runAdmittedLocalReadOnlyChild is intentionally detached from the parent
// LoopContext. A parent loop ends immediately after admission; binding child
// execution to that stack would turn normal handoff into an accidental cancel.
// Explicit cancellation/recovery remains ledger-driven and starts a new
// Attempt rather than replaying this child.
func runAdmittedLocalReadOnlyChild(store codingruntime.Store, parentTaskID string, handle codingruntime.ChildTaskHandle, policy codingruntime.PolicySnapshot, child *CodingSubAgent, onProgress func(string), resumeOwnerID string, resumeTarget *agent.DeliveryTarget) {
	if store == nil || child == nil {
		return
	}
	ctx, release := guiAdmittedChildExecutions.Begin(parentTaskID, handle.TaskID)
	defer release()
	if onProgress != nil {
		emitCodingSubAgentProgress(onProgress, fmt.Sprintf("read-only child admitted: %s (%s)", handle.TaskID, handle.Name))
	}
	service := codingruntime.ChildTaskService{Store: store}
	runner := codingruntime.Runner{Store: store, LeaseOwner: "gui:child:" + handle.TaskID, LeaseDuration: 15 * time.Minute}
	outcome := <-service.StartReadOnlyChild(ctx, runner, handle.TaskID, policy, child)
	if onProgress != nil {
		if outcome.Err != nil {
			emitCodingSubAgentProgress(onProgress, fmt.Sprintf("read-only child %s failed: %s", handle.TaskID, compactSubAgentErrorSummary(outcome.Err.Error())))
		} else {
			status := codingruntime.TaskFailed
			if outcome.Attempt != nil {
				status = outcome.Attempt.Status
			}
			emitCodingSubAgentProgress(onProgress, fmt.Sprintf("read-only child %s completed: %s", handle.TaskID, status))
		}
	}
	publishMCPChildOutcome(child.handler, handle, outcome, store)
	// Once this child's bounded result is durable, the last-finishing sibling
	// continues the parent's main task automatically — no manual review action.
	autoResumeCodingChildReviewIfReady(child.handler, resumeOwnerID, parentTaskID, resumeTarget)
}

func formatAdmittedReadOnlyChildHandles(handles []codingruntime.ChildTaskHandle) string {
	lines := make([]string, 0, len(handles)+1)
	lines = append(lines, "spawn_coding_agent admitted read-only child task(s); parent attempt released its lease:")
	for _, handle := range handles {
		lines = append(lines, fmt.Sprintf("- task_id=%s name=%s status=%s", handle.TaskID, handle.Name, handle.Status))
		pub := codingChildPublicStatus(handle.Status)
		if pub == mcpStatusCompleted {
			pub = "admitted"
		}
		lines = append(lines, fmt.Sprintf("child_task_id=%s parent_task_id=%s name=%s status=%s", handle.TaskID, handle.ParentTaskID, handle.Name, pub))
	}
	lines = append(lines, "Child results will be persisted as bounded summaries/evidence digests; a fresh parent attempt must explicitly review them.")
	return strings.Join(lines, "\n")
}

func (parent *CodingSubAgent) newReadOnlyNestedCodingAgent(spec codingSpawnSpec, parentCB *codingSubAgentCallbacks) *CodingSubAgent {
	childExecution := newCodingChildExecutionContext(parent.loopCtx, parent.httpClient, true)
	childCfg, reviewLocked := codingNestedChildLLMConfigFrom(parent.handler, parent.taskPermissionOwnerID(), parent.cfg, spec.Role)
	child := NewCodingSubAgent(parent.handler, childCfg, parent.httpClient, parent.projectPath, childExecution.loopCtx)
	child.reviewModelLocked = reviewLocked
	child.nestedLoopRelease = childExecution.release
	// Child execution needs a fresh trusted turn anchor. Do not copy the
	// parent's identity here: child runtime admission must resolve its own
	// durable attempt mapping, otherwise a stale parent identity could cross an
	// explicit child/review boundary.
	child.nestDepth, child.role = parent.nestDepth+1, spec.Role
	child.permissionOwnerID = parent.taskPermissionOwnerID()
	// The spawn itself was admitted under the parent's host-verified boundary,
	// so the child inherits only the provenance flag — never the parent's
	// identity, relation handle, workspace binding, or grants.
	child.correlatedLocalExecution = parent.correlatedLocalExecution
	// The detached child receives its own Attempt in ExecuteReadOnlyChild; the
	// shared Store is only for observing that fresh Attempt's cancellation.
	child.runtimeStore = parent.runtimeStore
	child.codingKB, child.generalKB = parent.codingKB, parent.generalKB
	child.memoryStore = parent.memoryStore
	// The actual prompt stays host-local; corelib stores only ChildTaskSpec.
	// Progress is explicitly passed and has no authority over the child scope.
	child.SetCallbacks(nil, parent.onProgress)
	return child
}

func (c *codingSubAgentCallbacks) mergeSpawnedFileAudit(modified, created []string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filesModified == nil {
		c.filesModified = make(map[string]bool)
	}
	if c.filesCreated == nil {
		c.filesCreated = make(map[string]bool)
	}
	for _, p := range modified {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		c.filesModified[c.displayProjectPath(p)] = true
	}
	for _, p := range created {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		c.filesCreated[c.displayProjectPath(p)] = true
	}
}

// installNestedLocalCommandApproval gives a synchronous nested step a command
// prompt that stores 以后允许 on the task tab. Inspection steps get the same
// command grant without a worker isolate. Path prompts stay closed.
func installNestedLocalCommandApproval(child *CodingSubAgent, onProgress func(string)) {
	if child == nil {
		return
	}
	callback := nestedTaskCommandApprovalCallback(child.handler, child.loopCtx, child.taskPermissionOwnerID(), onProgress, false, false)
	if child.role == codingRoleWorker {
		child.setNestedWorkerScopeApproval(callback)
		return
	}
	if child.scopeApproval == nil {
		child.scopeApproval = newScopeApprovalState(callback, false)
	}
}

func (parent *CodingSubAgent) runNestedCodingAgent(spec codingSpawnSpec, parentCB *codingSubAgentCallbacks, onProgress func(string)) *CodingSubAgentResult {
	if parent == nil {
		return &CodingSubAgentResult{Status: TaskExecFailed, Error: "parent coding subagent is nil"}
	}
	// A synchronous nested execution replaces the parent's live model turn.
	// If a future qualified S1-C relay owns a reservation, retire it before the
	// child receives its fresh runtime attempt. This does not transfer identity
	// or create a new relay; the child resolves its own verified ingress later.
	parent.closeCodingSubAgentDynamicLifecycle(codingBoundDynamicRequestNestedExit)
	projectPath := strings.TrimSpace(spec.projectPath)
	if spec.Role == codingRoleWorker {
		isolate, err := codingSpawnWorkerIsolatePath(spec)
		if err != nil {
			return &CodingSubAgentResult{Status: TaskExecFailed, Error: err.Error()}
		}
		if !codingSpawnIsolateAllowed(parent.projectPath, isolate) {
			return &CodingSubAgentResult{Status: TaskExecFailed, Error: "worker isolate must not be the primary project"}
		}
		projectPath = isolate
	} else if projectPath == "" {
		projectPath = parent.projectPath
	}
	childExecution := newCodingChildExecutionContext(parent.loopCtx, parent.httpClient, false)
	childCfg, reviewLocked := codingNestedChildLLMConfigFrom(parent.handler, parent.taskPermissionOwnerID(), parent.cfg, spec.Role)
	child := NewCodingSubAgent(parent.handler, childCfg, parent.httpClient, projectPath, childExecution.loopCtx)
	child.reviewModelLocked = reviewLocked
	defer childExecution.release()
	// See newReadOnlyNestedCodingAgent: identity is resolved only after the
	// child has its own ledger Attempt and anchor registration.
	child.nestDepth = parent.nestDepth + 1
	child.role = spec.Role
	child.permissionOwnerID = parent.taskPermissionOwnerID()
	// The spawn itself was admitted under the parent's boundary, so the child
	// inherits only the host provenance fact — never the parent's identity,
	// relation handle, surface, or grants. A child with its own ledger attempt
	// still re-resolves its own verified identity.
	child.correlatedLocalExecution = parent.correlatedLocalExecution
	if spec.Role == codingRoleWorker {
		child.SetFullEnvironment(true)
	}
	// Inspection children stay lean and role-filtered. Workers write only inside
	// an isolated worktree supplied by the parent spawn path.
	// Progress only — avoid flooding parent stream with child token deltas.
	// onProgress is expected to be concurrency-safe when parallel explorers run.
	if onProgress == nil {
		onProgress = parent.onProgress
	}
	installNestedLocalCommandApproval(child, onProgress)
	child.SetCallbacks(nil, onProgress)
	inheritLocalTaskCommandAllowance(parent, child)
	child.codingKB = parent.codingKB
	child.generalKB = parent.generalKB
	child.memoryStore = parent.memoryStore

	taskTitle := codingSpawnTaskTitle(spec.Role, spec.Task)
	task := &TaskItem{
		Index:       1,
		Title:       taskTitle,
		Description: spec.Task,
		Files:       append([]string(nil), spec.Files...),
		Status:      TaskExecPending,
	}

	reqCtx := codingSpawnRolePromptHint(spec.Role)
	parentReq := ""
	if parentCB != nil {
		parentReq = parentCB.reqCtx
	}
	reqCtx += codingSpawnCarryContext(parentReq, spec.Context)
	if spec.Role == codingRoleWorker && len(spec.Files) > 0 {
		reqCtx += "\n\n## Declared write-set\n" + strings.Join(spec.Files, "\n")
	}
	designCtx := ""
	if parentCB != nil {
		designCtx = parentCB.designCtx
	}
	var prev []string
	if parentCB != nil && len(parentCB.prevOutputs) > 0 {
		prev = codingPrevOutputsForSpawn(parentCB.prevOutputs)
	}

	log.Printf("[coding-subagent-spawn] start role=%s depth=%d task=%q project=%s",
		spec.Role, child.nestDepth, truncateRunesForSubAgent(spec.Task, 80), projectPath)
	result := child.ExecuteTask(task, reqCtx, designCtx, prev)
	if result == nil {
		return &CodingSubAgentResult{Status: TaskExecFailed, Error: "nested coding agent returned nil"}
	}
	log.Printf("[coding-subagent-spawn] done role=%s status=%s iters=%d tools=%d err=%q",
		spec.Role, result.Status, result.Iterations, result.ToolCalls, compactSubAgentErrorSummary(result.Error))
	return result
}
