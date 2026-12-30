package guiapp

// coding_subagent.go implements a lightweight coding SubAgent that runs in a
// clean context — only coding-related system prompt, only file/shell tools,
// and an independent conversation history. This eliminates the context
// pollution problem where IM rules, 40+ tool definitions, memory recall,
// and steering rules consume 40K+ tokens before any coding work begins.
//
// The SubAgent reuses corelib/agent.RunLoop for the LLM loop and delegates
// tool execution to the host's existing tool implementations (toolReadFile,
// toolWriteFile, etc.) via the IMMessageHandler reference.
//
// Architecture:
//
//   Main Agent (orchestrator)          Coding SubAgent (executor)
//   ┌──────────────────────┐          ┌──────────────────────┐
//   │ System Prompt  12K   │          │ Coding Prompt   2K   │
//   │ 40+ Tools     15K   │          │ 9 Tools         2K   │
//   │ Memory/Steering 5K  │   task   │ Task Context    3K   │
//   │ History       20K   │ ───────→ │ Coding History  ~95K │
//   │                      │          │                      │
//   │ Duties: workflow,    │ ←─────── │ Duties: read/write   │
//   │ IM, memory, routing  │  result  │ files, compile, test │
//   └──────────────────────┘          └──────────────────────┘

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/longhorizon"
	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/textutil"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// CodingSubAgent executes a single coding task in a clean context.
type CodingSubAgent struct {
	handler      *IMMessageHandler // host — provides tool implementations
	cfg          corelib.MaclawLLMConfig
	roleBase     corelib.MaclawLLMConfig // baseline before route/hints; used to detect user model switches
	httpClient   *http.Client
	projectPath  string
	commitTaskID string

	// onToken streams text deltas to the UI (optional).
	onToken func(delta string)
	// onProgress reports status updates (optional).
	onProgress func(text string)

	// loopCtx is the parent LoopContext from the main agent loop.
	// Used to propagate cancellation: when the user clicks cancel,
	// CancelCurrentSession calls loopCtx.Cancel(), and the SubAgent's
	// ShouldStop checks loopCtx.IsCancelled().
	loopCtx *LoopContext

	// sessionFacts is the in-task fact overlay for this SubAgent instance.
	// Shared with loopCtx.SessionFacts when a parent loop exists so later
	// todos in the same panel see tool-updated claims.
	sessionFacts *agent.SessionFactOverlay

	// scopeApproval handles interactive user confirmation when the SubAgent
	// attempts to access paths outside the declared projectPath. When nil,
	// out-of-scope access is hard-rejected (legacy behavior).
	scopeApproval *scopeApprovalState
	// commitAsk answers a human-class tool inside the same call. Nil uses the
	// approval dialog. Tests set it so they do not open that dialog.
	commitAsk commitAskFunc

	// fullEnvironment enables Claude Code / Codex–aligned posture: broader
	// skill/MCP surface, project workspace probe, and full-workbench prompts.
	// Used by create-task pure coding mode (coding_dev / remote_coding_dev).
	fullEnvironment bool

	// exposeGoalTool adds the host goal tool on /goal continuation turns only.
	// Ordinary coding turns keep the tool off the legacy compatibility belt.
	exposeGoalTool bool

	// goalPhaseReceipt is the phase record this turn itself wrote through the
	// goal tool (plan saved, step done, complete/fail). The host judges a goal
	// turn by its own receipt as well as by a store re-read: a row that moved,
	// was replaced while the turn ran, or is read through another handler's
	// store must not turn a delivered phase into 目标尚未达成. Written by the
	// loop goroutine that executes tools and read after the loop returns.
	goalPhaseReceipt string

	// nestDepth is 0 for the pure-coding root turn. Nested spawn_coding_agent
	// children increment this; spawn is disabled at codingSubAgentMaxNestDepth.
	nestDepth int
	// permissionOwnerID is the coding-task tab owner used to re-read 以后允许.
	// Nested children do not copy LoopContext, so the owner is stored here.
	permissionOwnerID string
	// role specializes the tool surface for nested agents (explorer/worker/reviewer).
	// Empty means worker (full coding surface).
	role codingSubAgentRole

	// Knowledge stores (both optional, nil = gracefully skipped)
	codingKB  *knowledge.CodingKnowledgeStore // coding experiences (coding_knowledge.db)
	generalKB *knowledge.SQLiteStore          // project docs (knowledge.db)
	// memoryStore is the shared long-term memory (memory.db). Read-only via
	// memory_search; the coding surface never exposes save/delete actions.
	memoryStore *corememory.Store

	// attachments are optional user images/files for the first user turn
	// (pure-coding vision / screenshot-to-code). Nested spawn children inherit none.
	attachments []agent.MessageAttachment

	// runtimeStore/runtimeAttempt are ephemeral bindings for a currently
	// executing ledger-backed parent. They are never persisted or reused for
	// recovery; they exist solely to admit a read-only child and release the
	// parent lease through corelib while the parent loop is still alive.
	runtimeStore   codingruntime.Store
	runtimeAttempt *codingruntime.Attempt
	// ledgerChildID is the runtime ledger task id an admitted read-only child
	// runs under. Only the spawn path sets it (ExecuteReadOnlyChild copies the
	// agent, so the child run carries it); it keys the workbench chip's
	// in-memory step/file trail for this child. Empty for every other run.
	ledgerChildID string
	// childResultReview is set only when the host starts this attempt as the
	// fresh parent continuation after a read-only child (ParentContinuationAttemptID).
	// The bug-fix gate reads this flag. Prompt text is not a substitute.
	childResultReview bool
	// reviewModelLocked is set when this agent was built on a usable review
	// pair. RouteTurn returns that pair before Hub workload hints. An MCP
	// caller review pair keeps route source mcp-caller, so the route source
	// alone does not identify it.
	reviewModelLocked bool
	// executionCtx is set only on an admitted detached child. It is distinct
	// from loopCtx: normal parent handoff must not cancel the child, while an
	// explicit Runtime cancellation must interrupt its current model/tool wait.
	executionCtx context.Context
	// nestedLoopRelease belongs to a fresh, restricted child LoopContext. It
	// never releases or mutates the parent LoopContext.
	nestedLoopRelease func()
	// dynamicLifecycleOwner is an inert D2 bridge until a qualified callback
	// installs a relay. It carries only host terminal facts to that relay.
	// Its state is an atomic relay snapshot (no embedded lock), so struct
	// copies of the agent never copy a mutex value.
	dynamicLifecycleOwner codingDynamicLifecycleOwner

	// dynamicInvocationIdentity is populated only by the verified task-relation
	// bind. It intentionally has no public "best effort" constructor: a
	// loop ID, code session, project path, or user ID is not a RootTaskID and
	// must never make a dynamic Skill/MCP alias executable.
	dynamicInvocationIdentity *trustedCodingInvocationIdentity
	// staticWorkspaceBinding is the host-issued local workspace binding carried
	// by the same authenticated ingress as the verified task relation. It is
	// used only to prepare an S1-A shadow catalog today; no static tool alias,
	// grant or name dispatcher reads it yet.
	staticWorkspaceBinding codingStaticWorkspaceBinding
	staticShadowPlan       *codingStaticPlanPreparation
	// R1b accepts only an opaque relation handle plus independently verified
	// subject. onStart binds it to the fresh runtime attempt; it never derives
	// a semantic identity from loop/user/path/runtime fields.
	verifiedTaskRelationService *codingTaskRelationService
	verifiedTaskSubject         verifiedCodingSubject
	verifiedTaskHandle          *verifiedCodingTaskHandle

	// correlatedLocalExecution records that this subagent runs inside the
	// host-verified local desktop coding boundary: the root attempt resolved a
	// durable invocation identity from a verified desktop task relation plus a
	// host-issued local workspace binding, and nested children receive the fact
	// only from the host spawn path. It is never derived from task text, model
	// output, configuration, or runtime IDs. It gates only the S0.5 static
	// surface posture: every model dispatch still requires the per-request
	// surface epoch, and effectful families additionally require the provider
	// ResponseID attached by RunLoop at the response boundary.
	correlatedLocalExecution bool
	// writableSurfaceDenied stops ExecuteTask before the model loop. It is set
	// only when a desktop implementation turn already holds a verified relation
	// but the correlated writable surface did not bind. Running that turn on
	// the read-only compatibility surface burns a full investigation and then
	// fails it for producing no files.
	writableSurfaceDenied string

	// turnCtx is the context ExecuteTask is already running under. It is set
	// only when loopCtx is non-nil, immediately before ExecuteTask. Acceptance
	// times out on it so Stop cancels the drive. A nil context does not start.
	turnCtx context.Context
	// acceptanceTurnStart bounds the executable mtime scan to this turn.
	acceptanceTurnStart time.Time

	// horizonPosture freezes a LongHorizon CLI episode: no knowledge recall,
	// no MCP/skills/spawn, and ExecuteTool is limited to horizonToolSurface.
	horizonPosture      bool
	horizonToolSurface  []string
	horizonRole         string
	horizonSystemPrompt string
}

func (s *CodingSubAgent) SetHorizonPosture(surface []string) {
	if s == nil {
		return
	}
	s.horizonPosture = true
	s.horizonToolSurface = append([]string(nil), surface...)
	s.fullEnvironment = false
	s.codingKB = nil
	s.generalKB = nil
}

func (s *CodingSubAgent) SetHorizonEpisode(ep longhorizon.EpisodeContext) {
	if s == nil {
		return
	}
	s.SetHorizonPosture(ep.ToolSurface)
	s.horizonRole = ep.Role
	s.horizonSystemPrompt = ep.SystemPrompt
}

// ExecuteReadOnlyChild implements codingruntime.ReadOnlyChildExecutor. The
// corelib runner owns the child Attempt; this GUI adapter supplies only the
// existing read-only explorer/reviewer loop and a bounded evidence digest.
func (s *CodingSubAgent) ExecuteReadOnlyChild(ctx context.Context, request codingruntime.ExecutionRequest) codingruntime.ChildTaskResult {
	if s == nil || (s.role != codingRoleExplorer && s.role != codingRoleReviewer) {
		return codingReadOnlyChildRefusal(codingruntime.TaskFailed, "role")
	}
	if !request.Attempt.Policy.ReadOnly {
		return codingReadOnlyChildRefusal(codingruntime.TaskFailed, "policy")
	}
	if ctx != nil && ctx.Err() != nil {
		return codingReadOnlyChildRefusal(codingruntime.TaskCancelled, "cancelled")
	}
	child := *s
	// The lifecycle owner belongs exclusively to the parent execution. A child
	// attempt starts inert (fresh owner) so it can never install into, close,
	// or copy the parent's relay reservation.
	child.dynamicLifecycleOwner = codingDynamicLifecycleOwner{}
	defer child.releaseNestedLoopContext()
	// RunReadOnlyChild owns a fresh child Attempt. Binding it here gives the
	// local callback the same durable cancellation/lease boundary as remote
	// children, without ever reusing the parent's released Attempt.
	child.runtimeAttempt = &request.Attempt
	child.executionCtx = ctx
	child.prepareAdmittedReadOnlyChildSemanticState(request)
	if child.dynamicInvocationIdentity != nil && child.dynamicInvocationIdentity.complete() {
		child.correlatedLocalExecution = true
	}
	result := child.ExecuteTask(&TaskItem{Index: 1, Title: request.Task.RequestedWork, Description: request.Task.RequestedWork, Status: TaskExecPending}, codingSpawnRolePromptHint(child.role), "", nil)
	if result == nil {
		return codingReadOnlyChildRefusal(codingruntime.TaskFailed, "no_result")
	}
	status := codingruntime.TaskFailed
	switch result.Status {
	case TaskExecPassed:
		status = codingruntime.TaskCompleted
	case TaskExecInterrupted:
		status = codingruntime.TaskInterrupted
	}
	summary := codingReadOnlyChildHandoffSummary(status, result.Iterations, result.ToolCalls, result.FilesRead, result.Localization, result.hostObservedSymbols)
	// The failure reason is the fact the workbench subagent chip and the next
	// parent attempt both need. The 2026-12-18 "max iterations reached" death
	// left nothing in the ledger but a status word — the UI could show that a
	// child failed, never why.
	if fact := codingChildErrorFactLine(status, result.Error); fact != "" {
		summary += "\n" + fact
	}
	digest := codingRuntimeDigest(summary)
	return codingruntime.ChildTaskResult{TaskID: request.Task.TaskID, AttemptID: request.Attempt.AttemptID, Status: status, Summary: summary, EvidenceDigest: digest}
}

// prepareAdmittedReadOnlyChildSemanticState consumes parent relation material
// only inside the admission boundary, then clears every parent semantic carrier
// before the child can render a prompt or surface. The remaining identity, if
// any, was issued/resolved for request.Attempt alone.
func (s *CodingSubAgent) prepareAdmittedReadOnlyChildSemanticState(request codingruntime.ExecutionRequest) {
	if s == nil {
		return
	}
	service, subject, handle := s.verifiedTaskRelationService, s.verifiedTaskSubject, s.verifiedTaskHandle
	s.dynamicInvocationIdentity = nil
	s.staticWorkspaceBinding = codingStaticWorkspaceBinding{}
	setCodingStaticShadowPlan(s, nil)
	s.verifiedTaskRelationService = nil
	s.verifiedTaskSubject = verifiedCodingSubject{}
	s.verifiedTaskHandle = nil
	if service != nil && handle != nil {
		if childHandle, issueErr := service.IssueChildCodingTurn(subject, *handle, time.Now().UTC(), time.Hour); issueErr == nil {
			if identity, ok := bindVerifiedCodingTaskHandle(service, subject, &childHandle, s.runtimeStore, request); ok {
				s.dynamicInvocationIdentity = identity
			}
		}
	}
	if s.dynamicInvocationIdentity != nil && s.dynamicInvocationIdentity.complete() {
		setCodingStaticShadowPlan(s, prepareAdmittedLocalChildStaticShadowPlan(s, request))
	}
}

// prepareAdmittedLocalChildStaticShadowPlan permits only a fresh child-owned
// read-only plan. It never reuses a parent workspace binding: this S1-A
// compatibility plan is intentionally incomplete until a future child
// admission contract issues an independent host-owned workspace binding.
func prepareAdmittedLocalChildStaticShadowPlan(s *CodingSubAgent, request codingruntime.ExecutionRequest) *codingStaticPlanPreparation {
	if s == nil || s.dynamicInvocationIdentity == nil || !s.dynamicInvocationIdentity.complete() || !request.Attempt.Policy.ReadOnly {
		return nil
	}
	prepared, err := prepareCodingStaticShadowPlanForSubagent(s, codingRequestInquiry, time.Now().UTC())
	if err != nil {
		return nil
	}
	return prepared
}

// CodingSubAgentResult is the outcome of a single task execution.
type CodingSubAgentResult struct {
	Status  TaskExecStatus // passed, failed, skipped
	Summary string         // human-readable summary of what was done
	Error   string         // error message if failed
	// RuntimeTaskID is the opaque durable ledger task reference for this
	// execution. It is used for recovery/projection only, never replay.
	RuntimeTaskID string
	// RuntimeHandoff is true only when this result represents a durable
	// waiting_child parent handoff. Workflow V2 preserves it separately from a
	// generic skipped status so users can explicitly review child results.
	RuntimeHandoff bool
	// Children are internal tasks this attempt admitted. Admission is not completion.
	Children   []v2.ChildTaskView
	Iterations int
	ToolCalls  int

	// Token / cost accounting for this SubAgent loop (when provider reports usage).
	// InputTokens and OutputTokens are the sums of every request.
	// LastPromptTokens is the latest prompt and is what the context-window
	// meter displays. LastCompletionTokens is the latest completion and is
	// what 本轮 out displays.
	InputTokens          int
	OutputTokens         int
	LastPromptTokens     int
	LastCompletionTokens int
	EstCostRMB           float64

	// RouteModel / RouteSource / RouteTask describe model routing for this loop.
	RouteModel  string
	RouteSource string
	RouteTask   string
	RouteReason string

	// Structured, sanitized provider-failure metadata (no credentials, request
	// bodies, or sensitive headers). Reuses RouteModel for the model name.
	ErrorClass         llm.LLMErrorClass
	HTTPStatus         int
	ErrorCode          string
	EndpointHost       string
	RetryAttempts      int
	ElapsedMs          int64
	FallbackAttempted  bool
	FallbackErrorClass llm.LLMErrorClass

	// HorizonOwned marks a LongHorizon inner episode. Knowledge write paths
	// must treat this result as ineligible.
	HorizonOwned bool
	// RecalledExperienceIDs are local coding-knowledge entries injected or
	// returned by coding_knowledge_search during this task. Terminal
	// outcomes record one Runtime-backed recall per ID.
	RecalledExperienceIDs []string
	// AskQuestion is set when the inner loop paused for the user (captcha,
	// ask_user, browser status=ask). It is not a successful completion.
	AskQuestion string

	// FilesModified lists files that were written/edited during execution.
	// Extracted from tool call history for context preservation.
	FilesModified []string

	// FilesCreated lists files newly created by write_file during execution.
	FilesCreated []string

	// FilesRead lists files successfully read before or during execution.
	FilesRead []string
	// hostObservedSymbols maps an opened path to identifier tokens in the
	// source text the host returned for that read. The handoff names a
	// symbol only from this set. It is not file bytes and not model input.
	hostObservedSymbols map[string]map[string]struct{}

	// FilesDriftedAfterWrite lists files that changed again after the agent's
	// last tracked write (later command output, formatter, or external actor).
	// FilesDriftedReadOnly lists files the agent only read whose bytes moved
	// during the task. Both are advisory drift audit results.
	FilesDriftedAfterWrite []string
	FilesDriftedReadOnly   []string

	// GitDiffChecked indicates whether the SubAgent inspected the final diff.
	// GitDiffSummary contains a compact, user-facing excerpt of that diff.
	GitDiffChecked bool
	GitDiffSummary string

	// DiffStat holds structured diff statistics parsed from `git diff --numstat`,
	// merged with tool-observed line deltas when no git stat is available.
	// Nil when neither source observed a file change.
	DiffStat *SubAgentDiffStat

	// CommandsRun records bash commands executed during the coding task.
	CommandsRun []CodingSubAgentCommandResult

	// SearchesRun records Glob/ripgrep exploration calls.
	SearchesRun []CodingSubAgentSearchResult

	// GuardrailViolations records safety/scope rejections encountered during tool execution.
	GuardrailViolations []CodingSubAgentGuardrailViolation

	// DynamicToolsRun records explicit host-maintenance dynamic executions. Model
	// dynamic calls use the durable selection journal instead of these legacy
	// gateway names.
	DynamicToolsRun []CodingSubAgentDynamicToolResult

	// ExplorationStatus summarizes whether the agent explored before editing:
	// explored, read_only, missing, or not_needed.
	ExplorationStatus  codingSubAgentQualityStatus
	ExplorationSummary string

	// VerificationStatus summarizes command-based verification:
	// passed, failed, missing, or not_needed.
	VerificationStatus  codingSubAgentQualityStatus
	VerificationSummary string

	// QualityStatus is the combined audit outcome across exploration,
	// verification, diff, guardrails, command failures, and dynamic tool failures.
	QualityStatus     codingSubAgentQualityStatus
	QualitySummary    string
	QualityIssueCount int

	// qualityGateDisabled records a passed turn whose programming quality gate
	// was off. The execution ledger may then accept an unchanged workspace from
	// that host assertion, without treating the model's summary as evidence.
	qualityGateDisabled bool

	// knowledgeFinalized marks a result whose post-task knowledge work (recall
	// outcomes plus experience extraction) already ran at the execution
	// boundary. The V1 orchestrator checks it so a runner result is not
	// processed twice. Results synthesized by tests or the runtime adapter
	// leave it false and keep the orchestrator path unchanged.
	knowledgeFinalized bool

	// Localization records structured root-cause evidence for bug-fix tasks.
	// It is nil for non-debugging work and for legacy callers that did not need
	// the bug-localization workflow.
	Localization *CodingSubAgentLocalizationEvidence

	lastEditSeq uint64

	// CodingInteractiveAcceptance is the host console check after the model
	// loop. It does not change Status.
	CodingInteractiveAcceptance CodingInteractiveAcceptance
}

// CodingSubAgentCommandResult is a compact audit record for a bash command.
type CodingSubAgentCommandResult struct {
	Command       string
	WorkingDir    string
	Succeeded     bool
	ExpectNonZero bool
	Summary       string
	seq           uint64
}

// CodingSubAgentSearchResult is a compact audit record for code exploration.
type CodingSubAgentSearchResult struct {
	Tool             string
	Query            string
	Path             string
	Succeeded        bool
	Summary          string
	FetchOffset      int
	FetchNextOffset  int
	FetchTotalChars  int
	FetchHasMore     bool
	FetchRangeKnown  bool
	FetchAuditKnown  bool
	FetchResolvedURL string
	seq              uint64
}

// CodingSubAgentGuardrailViolation is a compact audit record for blocked tool use.
type CodingSubAgentGuardrailViolation struct {
	Tool     string
	Category CodingSubAgentGuardrailCategory
	Path     string
	Command  string
	Summary  string
	seq      uint64
}

// CodingSubAgentDynamicToolResult is a compact audit record for host-backed dynamic tools.
type CodingSubAgentDynamicToolResult struct {
	Tool      string
	Name      string
	Succeeded bool
	Summary   string
	seq       uint64
}

type codingToolOutcome string

const (
	codingToolOutcomeSuccess codingToolOutcome = "success"
	codingToolOutcomeFailed  codingToolOutcome = "failed"
	codingToolOutcomeBlocked codingToolOutcome = "blocked"
	codingToolOutcomeTimeout codingToolOutcome = "timeout"
)

type codingToolExecutionResult struct {
	Text    string
	Outcome codingToolOutcome
	// EndsGoalTurn marks a host-goal lifecycle call that closed (or stopped)
	// the goal, whether the call landed or was refused after stopping it. It
	// rides through to the agent loop so the working-state done-check does not
	// push another tool round after it.
	EndsGoalTurn bool
	// Stdout and Stderr are the raw streams of a command-backed tool. The
	// git diff uses them to present git's own output the way the shared
	// contract does, instead of the shell wrapper's join.
	Stdout string
	Stderr string
	// ObservedSource is file text the host returned for this read, without
	// page headers or line numbers. The child handoff uses it to decide
	// whether a claimed symbol was actually in the opened file.
	ObservedSource                string
	SkipRejectedDynamicToolRecord bool
	FileLineDeltaAdded            int
	FileLineDeltaRemoved          int
	HasFileLineDelta              bool
	FileLineDeltaPath             string
	FileLineDeltaBaseline         string
	HasFileLineDeltaBaseline      bool
}

var codingSubAgentFreeformSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)((?:"|')?authorization(?:"|')?\s*[:=]\s*(?:"|')?(?:bearer|basic)\s+)[^\s,"';]+`),
	regexp.MustCompile(`(?i)((?:"|')?(?:api[_-]?key|access[_-]?token|refresh[_-]?token|token|password|passwd|secret)(?:"|')?\s*[:=]\s*(?:"|')?)[^\s,"';]+`),
	regexp.MustCompile(`(?i)((?:--|/)(?:api[_-]?key|access[_-]?token|refresh[_-]?token|token|password|passwd|secret)\s+")[^"\r\n]*`),
	regexp.MustCompile(`(?i)((?:--|/)(?:api[_-]?key|access[_-]?token|refresh[_-]?token|token|password|passwd|secret)\s+')[^'\r\n]*`),
	regexp.MustCompile(`(?i)((?:--|/)(?:api[_-]?key|access[_-]?token|refresh[_-]?token|token|password|passwd|secret)\s+(?:"|')?)[^\s,"';]+`),
}

// NewCodingSubAgent creates a SubAgent bound to the host's tool implementations.
// loopCtx propagates cancellation from the main agent loop.
func NewCodingSubAgent(handler *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, projectPath string, loopCtx *LoopContext) *CodingSubAgent {
	return &CodingSubAgent{
		handler:      handler,
		cfg:          cfg,
		roleBase:     cfg,
		httpClient:   httpClient,
		projectPath:  projectPath,
		commitTaskID: newInFlightRecoveryRunID(),
		loopCtx:      loopCtx,
	}
}

// setVerifiedCodingTaskRelation is the authenticated-host R1b ingress. It is
// deliberately package-private and receives no model/transport selector. The
// runtime callback resolves the resulting durable anchor after binding.
func (s *CodingSubAgent) setVerifiedCodingTaskRelation(service *codingTaskRelationService, subject verifiedCodingSubject, handle verifiedCodingTaskHandle) {
	if s == nil || service == nil || !validVerifiedCodingSubject(subject) || !handle.complete() {
		return
	}
	copy := handle
	s.verifiedTaskRelationService, s.verifiedTaskSubject, s.verifiedTaskHandle = service, subject, &copy
}

// SetCallbacks configures optional streaming and progress callbacks.
func (s *CodingSubAgent) SetCallbacks(onToken func(string), onProgress func(string)) {
	s.onToken = onToken
	s.onProgress = onProgress
}

// SetFullEnvironment enables the full coding workbench posture (skill/MCP
// breadth, workspace probe, Claude Code–aligned prompt). Safe to call on nil.
func (s *CodingSubAgent) SetFullEnvironment(enabled bool) {
	if s != nil {
		s.fullEnvironment = enabled
	}
}

// SetAttachments attaches user media (images) for multimodal pure-coding turns.
func (s *CodingSubAgent) SetAttachments(atts []agent.MessageAttachment) {
	if s == nil {
		return
	}
	if len(atts) == 0 {
		s.attachments = nil
		return
	}
	s.attachments = append([]agent.MessageAttachment(nil), atts...)
}

func (s *CodingSubAgent) isFullEnvironment() bool {
	return s != nil && s.fullEnvironment
}

// seedFullEnvironmentWorkspaceApprovals pre-approves the bound project root
// and its parent directory for full-env sessions so monorepo/sibling reads
// do not stop the agent on the first out-of-boundary path (Claude Code–style
// workspace trust for the chosen coding directory).
func (s *CodingSubAgent) seedFullEnvironmentWorkspaceApprovals() {
	if s == nil || !s.fullEnvironment || s.scopeApproval == nil {
		return
	}
	root := strings.TrimSpace(s.projectPath)
	if root == "" {
		return
	}
	s.scopeApproval.approveDir(root)
}

// SetScopeApprovalCallback configures interactive user confirmation for
// out-of-scope file access. When set, the SubAgent will pause and ask the
// user before rejecting operations on paths outside projectPath.
// If not set (nil), out-of-scope access is hard-rejected (legacy behavior).
// fullAccess: if true, all scope checks are bypassed (user previously granted permanent access).
func (s *CodingSubAgent) SetScopeApprovalCallback(callback ScopeApprovalCallback, fullAccess bool) {
	s.scopeApproval = newScopeApprovalState(callback, fullAccess)
}

// inheritLocalTaskCommandAllowance lets a nested step of the same task skip
// command prompts the parent already settled. It does not copy path trust:
// the isolate root stays the only pre-approved directory.
func inheritLocalTaskCommandAllowance(parent, child *CodingSubAgent) {
	if parent == nil || child == nil || child.scopeApproval == nil || parent.scopeApproval == nil {
		return
	}
	if parent.scopeApproval.highRiskApproved() {
		child.scopeApproval.grantHighRiskFullAccess()
	}
}

// setNestedWorkerScopeApproval installs a child-owned approval state only for
// an isolated worker. It deliberately never copies the parent's mutable path
// approvals; the isolate root is the only pre-approved directory. Command
// auto-allow for the current task is applied separately.
func (s *CodingSubAgent) setNestedWorkerScopeApproval(callback ScopeApprovalCallback) {
	if s == nil || s.nestDepth == 0 || s.role != codingRoleWorker {
		return
	}
	s.scopeApproval = newScopeApprovalState(callback, false)
	s.scopeApproval.approveDir(s.projectPath)
}

// prepareTaskScopeApproval resolves declared absolute paths before model
// execution. A path outside the project is asked, or rejected when there is
// no approval channel. A path whose containment cannot be proved stays a hard
// rejection, including under 完全控制: a missing project directory would
// otherwise prompt for every lexically in-project path. Tool-level checks
// remain in place for paths discovered later.
func (s *CodingSubAgent) prepareTaskScopeApproval(task *TaskItem) string {
	if s == nil || task == nil || strings.TrimSpace(s.projectPath) == "" {
		return ""
	}
	for _, path := range collectTaskAbsolutePaths(task) {
		withinProject, err := isPathWithinDir(path, s.projectPath)
		if err != nil {
			return fmt.Sprintf("无法确认 task_scope 路径是否位于项目目录内：%s", err.Error())
		}
		if withinProject {
			continue
		}
		if s.scopeApproval == nil {
			return formatScopeRejection("task_scope", path, s.projectPath)
		}
		if rejection := s.scopeApproval.check("task_scope", path, s.projectPath); rejection != "" {
			return rejection
		}
	}
	return ""
}

func scopeApprovalRequiredCodingSubAgentResult(errMsg string) *CodingSubAgentResult {
	errMsg = compactSubAgentErrorSummary(errMsg)
	return &CodingSubAgentResult{
		Status:         TaskExecWaitingApproval,
		Summary:        "Coding task was not started because required scope approval was not granted.",
		Error:          "scope_approval_required: " + errMsg,
		QualityStatus:  codingSubAgentQualityMissing,
		QualitySummary: "scope approval was not granted before model execution",
	}
}

func failedCodingSubAgentStartResult(errMsg string) *CodingSubAgentResult {
	errMsg = compactSubAgentErrorSummary(errMsg)
	if errMsg == "" {
		errMsg = "coding subagent failed to start"
	}
	result := &CodingSubAgentResult{
		Status:            TaskExecFailed,
		Summary:           "任务运行错误：" + errMsg,
		Error:             errMsg,
		QualityStatus:     codingSubAgentQualityFailed,
		QualitySummary:    errMsg,
		QualityIssueCount: 1,
		Localization:      nil,
	}
	return result
}

// refuseUnboundWritableSurface is the post-bind half of the pre-dispatch
// gate. A verified handle is not a writable surface: the attempt still needs
// a complete semantic anchor and a host workspace binding. Inquiry turns are
// read-only on purpose. A missing handle is left to the earlier gate, which
// already stops desktop implementation before the ledger starts.
func (s *CodingSubAgent) refuseUnboundWritableSurface(task *TaskItem, reqCtx string) string {
	if s == nil || s.horizonPosture || s.correlatedLocalExecution || s.verifiedTaskHandle == nil {
		return ""
	}
	if s.loopCtx == nil || !isDesktopCodingOwner(s.loopCtx.UserID) {
		return ""
	}
	if !codingTaskRequiresWritableSurface(task, reqCtx) {
		return ""
	}
	return desktopCodingWritableSurfaceBindFailedDiagnostic
}

// ExecuteTask runs a single task in a clean coding context.
// The conversation is independent — no IM rules, no memory, no 40+ tools.
func (s *CodingSubAgent) ExecuteTask(task *TaskItem, reqCtx, designCtx string, prevOutputs []string) *CodingSubAgentResult {
	if s == nil {
		log.Printf("[coding-subagent] task start failed: subagent is nil")
		return failedCodingSubAgentStartResult("coding subagent is nil")
	}
	if task == nil {
		log.Printf("[coding-subagent] task start failed: task is nil (project=%s)", s.projectPath)
		return failedCodingSubAgentStartResult("coding subagent task is nil")
	}
	commitTaskID := strings.TrimSpace(s.commitTaskID)
	if commitTaskID == "" {
		commitTaskID = strings.TrimSpace(task.Title)
	}
	defer forgetCommitLedgerForApp(commitAppForHandler(s.handler), "coding\n"+strings.TrimSpace(s.projectPath)+"\n"+commitTaskID)
	if denied := strings.TrimSpace(s.writableSurfaceDenied); denied != "" {
		log.Printf("[coding-subagent] task T%d not started: %s (project=%s)", taskDisplayNumber(task), denied, s.projectPath)
		return failedCodingSubAgentStartResult(denied)
	}

	s.acceptanceTurnStart = time.Now()
	taskTitle := compactSubAgentTaskTitle(task.Title)
	log.Printf("[coding-subagent] starting task T%d: %s (project=%s)", taskDisplayNumber(task), taskTitle, s.projectPath)

	if s.onProgress != nil {
		emitCodingAgentEvent(s.onProgress, newCodingAgentTaskEvent(codingAgentEventPhaseRunning, task, taskTitle, ""))
	}

	cb := newCodingSubAgentCallbacks(s, task, reqCtx, designCtx, prevOutputs)
	// An admitted read-only child publishes its audit to the workbench chip's
	// in-memory trail for this run's lifetime. The release snapshots the final
	// audit into the capped done map so a finished row keeps its expanded
	// step/file detail until the process ends.
	if s.ledgerChildID != "" {
		registerCodingChildTrail(s.ledgerChildID, cb)
		defer releaseCodingChildTrail(s.ledgerChildID)
	}
	qualityGateEnabled := codingQualityGateEnabled(s.handler)
	cb.qualityGateEnabled = &qualityGateEnabled
	cb.toolScopeSubscriptionID = subscribeCodingToolScope(cb)
	defer unsubscribeCodingToolScope(cb.toolScopeSubscriptionID)
	cb.registerDynamicLifecycleOwner()
	terminalReason := codingBoundDynamicRequestRuntimeClosed
	if s.nestDepth > 0 {
		terminalReason = codingBoundDynamicRequestNestedExit
	}
	defer cb.closeDynamicLifecycleOwner(terminalReason)

	userText := cb.buildTaskUserMessage()
	userContent := codingSubAgentUserContent(s, userText)

	parentSessionID := ""
	userID := ""
	if s.loopCtx != nil {
		parentSessionID = s.loopCtx.ID
		userID = strings.TrimSpace(s.loopCtx.UserID)
	}
	resume, resumeCoding := codingAgentResumeForTurn(s.loopCtx, s.nestDepth, s.horizonPosture, userID, s.projectPath)
	if resumeCoding {
		// Before the first model render. Otherwise that render mints checklist
		// 1/0 while the restored transcript still shows the previous receipt.
		cb.restoreResumedControlPlaneToken(resume.ChecklistRevision, resume.ChecklistVersion)
		restoredSnaps := cb.installRestoredReadSnapshots(s.projectPath, resume.Snapshots)
		if len(resume.History) > 0 || restoredSnaps > 0 {
			log.Printf("[coding-env] restored coding agent state user=%s history=%d snapshots=%d", userID, len(resume.History), restoredSnaps)
		}
	}
	sessionID := fmt.Sprintf("coding-subagent-T%d-%d", taskDisplayNumber(task), time.Now().UnixNano())
	traj := startSubAgentTrajectory(
		s.handler,
		"coding_subagent",
		sessionID,
		userID,
		"coding_subagent",
		parentSessionID,
		s.cfg,
		cb.BuildSystemPrompt(userText, true),
		// This is a trajectory snapshot, not an executable surface. Record the
		// same constrained request rendering that RunLoop will publish so replay
		// and prompt/tool audits cannot see ghost direct-host capabilities.
		cb.trajectoryToolSurfaceSnapshot(userText),
	)
	if traj != nil {
		defer flushSubAgentTrajectory(traj)
	}

	var loopResult agent.LoopResult
	// resumeDelta is the root loop plus any later model loops from this same
	// turn. result is a copy, so appending onto result.HistoryDelta would not
	// reach this defer.
	var resumeDelta []agent.ConversationEntry
	if resumeCoding {
		defer func() {
			recordCodingAgentResume(userID, s.projectPath, resumeDelta, cb.exportCodingReadSnapshots())
			if agent.HandoffMemoCoding() && len(resumeDelta) > 0 {
				recordCodingAgentResumeMemo(userID, s.projectPath, codingMemoFromTurn(userText, cb.getFilesRead(), cb.getFilesModified(), cb.getFilesCreated(), cb.getCommandsRun()))
			}
		}()
	}
	if resumeCoding && agent.HandoffMemoCoding() {
		if strip := codingResumeStatusStrip(resume); strip != "" && goalContinuationTaskUserMessage(task, reqCtx) == "" {
			userText = appendCodingResumeStrip(userText, strip)
			userContent = codingSubAgentUserContent(s, userText)
		}
	}
	hooks := s.buildLoopHooks(cb)
	if hooks != nil && hooks.compactor != nil {
		hooks.compactor.SetTaskPrompt(userText)
	}
	loopResult = codingagent.Run(cb, userText, userContent, codingModelHistory(resume), s.httpClient, hooks)
	resumeDelta = loopResult.HistoryDelta
	result := loopResult
	// Record main loop turns first; seal outcome after optional post-loop verify/fix.
	appendSubAgentLoopResult(traj, result, false)

	// Nested explorer/reviewer are inspection-only — do not run write-oriented
	// post-loop verify/fix cycles or the full implementation quality matrix.
	if s.nestDepth > 0 && (s.role == codingRoleExplorer || s.role == codingRoleReviewer) {
		// Seal the reconciled prompt so the trajectory does not preserve the
		// provider's partial (uncached) leg.
		result.Usage.LastPromptTokens = cb.contextMeter.preferPrompt(result.Usage.LastPromptTokens)
		sealSubAgentTrajectory(traj, result)
		if s.handler != nil {
			accumulateLoopResultUsageForProject(s.handler.app, s.cfg, firstNonEmptyTaskPath(projectPathFromUserID(codingSubAgentOwnerUserID(s.loopCtx)), s.projectPath), result)
		}
		return s.finishInspectionRoleTask(cb, task, taskTitle, result)
	}

	// Run/build/demo style follow-ups must not enter implement-oriented post-loop
	// verify+fix (that is for code-change tasks).
	operational := codingTaskLooksOperational(task)
	inquiry := codingTaskLooksInquiry(task)
	// Plan and execute share one host contract: the goal call. A file audit
	// would fail an execute step that reports progress without a diff, and
	// that failure then closes the goal.
	goalTurn := goalContinuationPhase(goalContinuationSource(task, reqCtx)) != ""

	// Codex-inspired post-loop verification: if the model completed without
	// errors but didn't produce auditable verification, automatically obtain a
	// clean proof. Both local and remote agents use the same recovery classifier
	// so a model's display-oriented `2>&1; echo $?` does not become a terminal
	// quality failure after the underlying compiler already succeeded.
	// The recovery exists only to satisfy the quality gate, so it stays idle
	// while that gate is off.
	// Documentation paths are a file class, same as the remote gate. An empty
	// edit set stays on the existing post-loop path.
	docOnlyEdits := cb != nil && codingEditsAreDocumentationOnly(cb.getFilesModified(), cb.getFilesCreated())
	// Host compile repair already sits inside the step gate. That gate reruns
	// the same command, so this turn must not start its own verify-fix loop.
	if qualityGateEnabled && !s.horizonPosture && !operational && !inquiry && !goalTurn && !codingTaskIsHostCompileRepair(task) && result.Error == "" && !result.HardExit && result.AskUser == nil && !cb.ShouldStop() && !docOnlyEdits {
		if verifiers := cb.recoverableVerifications(); len(verifiers) > 0 {
			// The original wrapper already ran successfully.  Recovery exists to
			// obtain an auditable exit status, not to let an automatic retry alter
			// the implementation after a transient/environmental verification
			// failure. A failed direct rerun remains a genuine audit failure.
			// Replay every distinct recovered verifier: a later `--selftest`
			// display wrapper must not hide an earlier `--tonecheck` wrapper.
			for _, verifier := range verifiers {
				s.runPostLoopVerification(cb, &result, verifier.command, verifier.workingDir, traj)
			}
		} else if verifyCmd := ensureProjectVerifyCommand(context.Background(), s.projectPath); verifyCmd != "" {
			// Check if model already ran a verification command during the loop
			if !hasSubAgentSelfVerified(cb) {
				taskFiles := append(append([]string{}, cb.getFilesModified()...), cb.getFilesCreated()...)
				scoped, skip, reason := scopeGoVerifyToTaskAt(verifyCmd, s.projectPath, taskFiles, localVerifyBuildOutDir())
				if skip {
					// Untouched packages can already fail go vet. That history
					// is not this task, so don't spend a fix round on it.
					log.Printf("[coding-subagent-verify] skip: %s", reason)
				} else {
					if extra := s.runPostLoopVerifyFixCycle(cb, &result, scoped, traj, taskFiles); resumeCoding && len(extra) > 0 {
						resumeDelta = codingAgentResumeAppendLoop(resumeDelta, extra)
					}
				}
			}
		}
	}
	// The provider's final prompt can be the uncached/incremental leg only.
	// Publish the reconciled outbound fill so the sealed trajectory and
	// task-end status writes do not repaint a collapsed meter.
	result.Usage.LastPromptTokens = cb.contextMeter.preferPrompt(result.Usage.LastPromptTokens)
	sealSubAgentTrajectory(traj, result)
	// Accumulate after post-loop so fix-loop token usage is not dropped.
	if s.handler != nil {
		accumulateLoopResultUsageForProject(s.handler.app, s.cfg, firstNonEmptyTaskPath(projectPathFromUserID(codingSubAgentOwnerUserID(s.loopCtx)), s.projectPath), result)
	}
	if result.AskUser != nil {
		return finishCodingSubAgentAsk(s, result)
	}

	status := TaskExecPassed
	errMsg := ""
	var openTodos []codingAgentTodoItem
	if result.Error == agent.ErrChecklistUnsettled && cb != nil {
		openTodos = cb.todos.snapshot()
	}
	if handled, st, msg := codingSubAgentStopFailure(result, openTodos); handled {
		status, errMsg = st, msg
		log.Printf("[coding-subagent] task T%d stopped with an open checklist: %s", taskDisplayNumber(task), errMsg)
	} else {
		if result.Error != "" {
			errMsg = compactSubAgentErrorSummary(result.Error)
			if codingLoopCancelToken(result.Error) {
				// A stopped/cancelled loop is not a failed task. Keep the
				// canonical token for internal classification; the finish
				// formatter localizes the stop for the user.
				status = TaskExecInterrupted
				log.Printf("[coding-subagent] task T%d stopped: %s", taskDisplayNumber(task), errMsg)
			} else {
				status = TaskExecFailed
				if goalTurn && codingLoopIterationExhausted(result.Error) {
					log.Printf("[coding-subagent] task T%d goal turn reached the iteration budget without finishing; status=failed", taskDisplayNumber(task))
				} else {
					log.Printf("[coding-subagent] task T%d agent loop failed: %s", taskDisplayNumber(task), errMsg)
				}
			}
		}
		if result.HardExit && status != TaskExecInterrupted {
			status = TaskExecFailed
			errMsg = hardExitSubAgentError(errMsg)
		}
	}

	modelSummary := compactSubAgentUserSummary(result.Text)
	summary := modelSummary
	if summary == "" {
		summary = fallbackSubAgentTaskSummary(status, task, result.Iterations, result.ToolCalls)
	}

	audit := collectSubAgentAudit(cb)
	allFilesModified := audit.AllFilesModified
	allFilesCreated := audit.AllFilesCreated
	allFilesRead := audit.AllFilesRead
	allCommandsRun := audit.AllCommandsRun
	allSearchesRun := audit.AllSearchesRun
	allGuardrailViolations := audit.AllGuardrailViolations
	allDynamicToolsRun := audit.AllDynamicToolsRun
	filesModified := audit.FilesModified
	filesCreated := audit.FilesCreated
	filesRead := audit.FilesRead
	commandsRun := audit.CommandsRun
	searchesRun := audit.SearchesRun
	guardrailViolations := audit.GuardrailViolations
	dynamicToolsRun := audit.DynamicToolsRun

	var (
		explorationStatus, verificationStatus   codingSubAgentQualityStatus
		explorationSummary, verificationSummary string
		diffChecked                             bool
		diffSummary                             string
		qualityStatus                           codingSubAgentQualityStatus
		qualitySummary                          string
		qualityIssueCount                       int
	)

	if s.horizonPosture {
		if qualityGateEnabled {
			explorationStatus, explorationSummary = codingSubAgentQualityNotNeeded, "horizon episode: outer auditor decides"
			verificationStatus, verificationSummary = codingSubAgentQualityNotNeeded, "horizon episode: outer auditor decides"
			qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityNotNeeded, "horizon episode: skipped coding quality gates", 0
			cb.emitExplorationSummaryEvent(explorationStatus, explorationSummary, 0)
			cb.emitVerificationSummaryEvent(verificationStatus, verificationSummary, 0)
		} else {
			explorationStatus, explorationSummary = codingSubAgentQualityNotNeeded, ""
			verificationStatus, verificationSummary = codingSubAgentQualityNotNeeded, ""
			qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityNotNeeded, "", 0
		}
		if modelSummary == "" {
			summary = rebaseFallbackSubAgentTaskSummary(summary, status, task, result.Iterations, result.ToolCalls)
		}
	} else if goalTurn {
		// The host phase is complete when the goal call is saved. File
		// audits would fail that turn for producing no workspace changes and
		// then fail the goal.
		explorationStatus, explorationSummary = codingSubAgentQualityNotNeeded, "goal continuation: file audit does not apply"
		verificationStatus, verificationSummary = codingSubAgentQualityNotNeeded, "goal continuation: no file audit"
		diffChecked = false
		diffSummary = ""
		qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityNotNeeded, "", 0
		if modelSummary == "" {
			summary = rebaseFallbackSubAgentTaskSummary(summary, status, task, result.Iterations, result.ToolCalls)
		}
	} else if inquiry {
		// Repository questions are evidence-gathering turns. They must never be
		// forced through TDD, edit verification, or diff gates just because the
		// conversation happens to be inside a coding workbench.
		explorationStatus, explorationSummary = codingSubAgentQualityNotNeeded, "repository inquiry: read-only evidence gathering"
		verificationStatus, verificationSummary = codingSubAgentQualityNotNeeded, "repository inquiry: no code change requested"
		diffChecked = false
		diffSummary = ""
		if qualityGateEnabled {
			cb.emitExplorationSummaryEvent(explorationStatus, explorationSummary, 0)
			cb.emitVerificationSummaryEvent(verificationStatus, verificationSummary, 0)
		} else {
			explorationSummary = ""
			verificationSummary = ""
		}
		cb.emitCommandSummaryEvent(allCommandsRun)
		if !qualityGateEnabled {
			qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityNotNeeded, "", 0
		} else if status == TaskExecInterrupted {
			// A cancelled/inquiry stop did not finish gathering evidence;
			// that is not an inquiry failure and must not overwrite the stop.
			qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityNotNeeded, "", 0
		} else if result.ToolCalls == 0 || (len(allFilesRead) == 0 && len(allSearchesRun) == 0 && len(allCommandsRun) == 0) {
			status = TaskExecFailed
			errMsg = "repository inquiry completed without inspection evidence"
			qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityFailed, errMsg, 1
		} else {
			qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityPassed, "repository inquiry: inspection evidence gathered", 0
		}
	} else if operational {
		// Lightweight path: require successful launch/build bash evidence, not
		// file edits / git_diff / acceptance-criteria matrix.
		explorationStatus, explorationSummary = codingSubAgentQualityNotNeeded, "operational request: exploration not required"
		verificationStatus, verificationSummary = codingSubAgentQualityNotNeeded, "operational request: implement verification gates not required"
		// Do not claim git_diff was checked — that is implement-path only.
		diffChecked = false
		diffSummary = ""
		// Keep UI banners consistent with implement path (NOT_NEEDED, not blank).
		if qualityGateEnabled {
			cb.emitExplorationSummaryEvent(explorationStatus, explorationSummary, 0)
			cb.emitVerificationSummaryEvent(verificationStatus, verificationSummary, 0)
		} else {
			explorationSummary = ""
			verificationSummary = ""
		}
		unresolvedGuardrailViolations := unresolvedSubAgentGuardrailViolations(allGuardrailViolations, filterPostEditSubAgentCommands(allCommandsRun, audit.LastEditSeq))
		taskGuardrails := guardrailViolationsForTaskOutcome(unresolvedGuardrailViolations, qualityGateEnabled)
		status, errMsg = applySubAgentGuardrailOutcome(status, errMsg, taskGuardrails)
		cb.emitGuardrailSummaryEvent(taskGuardrails)
		cb.emitCommandSummaryEvent(allCommandsRun)
		if modelSummary == "" {
			summary = rebaseFallbackSubAgentTaskSummary(summary, status, task, result.Iterations, result.ToolCalls)
		}
		// Prefer an ops-specific empty-loop diagnostic over the generic hard-exit text.
		// Only when the loop did not already name a specific cause (result.Error
		// empty means the hard exit was a consecutive-empty stop, and the
		// ops-specific message is more actionable for that case).
		if result.HardExit && result.ToolCalls == 0 && status == TaskExecFailed && result.Error == "" {
			if codingTaskOperationalAcceptance(task) == codingOperationalAcceptanceCommand {
				errMsg = "模型未调用工具就结束了；主机操作任务需要 bash 执行该命令"
			} else {
				errMsg = "模型未调用工具就结束了；运行/演示类任务需要 bash 启动或构建程序"
			}
		}
		if qualityGateEnabled {
			qualityStatus, qualitySummary, qualityIssueCount = summarizeOperationalSubAgentQualityForTask(task, audit, result)
			status, errMsg = applySubAgentQualityOutcome(status, errMsg, qualityStatus, qualitySummary, qualityIssueCount)
		} else {
			qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityNotNeeded, "", 0
			status, errMsg = applyGateOffTerminalCommandOutcome(status, errMsg, modelSummary, allCommandsRun, audit.LastEditSeq)
		}
	} else {
		existingFilesModified := existingSubAgentModifiedFiles(allFilesModified, allFilesCreated)
		unresolvedGuardrailViolations := unresolvedSubAgentGuardrailViolations(allGuardrailViolations, filterPostEditSubAgentCommands(allCommandsRun, audit.LastEditSeq))
		if qualityGateEnabled {
			explorationStatus, explorationSummary = summarizeSubAgentExploration(existingFilesModified, allFilesRead, allSearchesRun, audit.ExploredBeforeFirstEdit)
			verificationStatus, verificationSummary = summarizeSubAgentVerification(allFilesModified, allCommandsRun, audit.LastEditSeq)
			// Scaffold/init plan steps create incomplete skeletons; defer build/test
			// gates. Implementation-only steps defer as well when the plan assigns
			// build/test to a later step (same relaxation as the remote path).
			if task != nil {
				stepTitle, stepDesc := resolveCodingPlanStepFocus(task.Title, task.Description, reqCtx)
				verificationStatus, verificationSummary = maybeRelaxDeferredPlanStepVerification(stepTitle, stepDesc, reqCtx, verificationStatus, verificationSummary)
			}
			verificationStatus, verificationSummary = relaxDocumentationOnlyVerification(verificationStatus, verificationSummary, allFilesModified, allFilesCreated)
			if codingTaskIsHostCompileRepair(task) {
				verificationStatus, verificationSummary = codingSubAgentQualityNotNeeded, "host compile repair: the step gate reruns verification"
			}
			status, errMsg = applySubAgentExplorationOutcome(status, errMsg, explorationStatus, explorationSummary, len(existingFilesModified))
			status, errMsg = applySubAgentVerificationOutcome(status, errMsg, verificationStatus, verificationSummary)
		} else {
			explorationStatus, explorationSummary = codingSubAgentQualityNotNeeded, ""
			verificationStatus, verificationSummary = codingSubAgentQualityNotNeeded, ""
		}
		taskGuardrails := guardrailViolationsForTaskOutcome(unresolvedGuardrailViolations, qualityGateEnabled)
		status, errMsg = applySubAgentGuardrailOutcome(status, errMsg, taskGuardrails)
		cb.emitFileActivitySummaryEvent(filesRead, filesModified, filesCreated)
		cb.emitGuardrailSummaryEvent(taskGuardrails)
		if qualityGateEnabled {
			cb.emitExplorationSummaryEvent(explorationStatus, explorationSummary, countSuccessfulSubAgentSearches(allSearchesRun))
		}
		cb.emitCommandSummaryEvent(allCommandsRun)
		if qualityGateEnabled {
			cb.emitVerificationSummaryEvent(verificationStatus, verificationSummary, countFreshSubAgentVerificationAttempts(allCommandsRun, audit.LastEditSeq))
		}
		if qualityGateEnabled {
			diffChecked, diffSummary = cb.ensureFinalGitDiff(allFilesModified, allFilesCreated)
			status, errMsg = applySubAgentDiffOutcome(status, errMsg, diffChecked, diffSummary, len(allFilesModified))
		}
		if modelSummary == "" {
			summary = rebaseFallbackSubAgentTaskSummary(summary, status, task, result.Iterations, result.ToolCalls)
		}
		if qualityGateEnabled {
			qualityStatus, qualitySummary, qualityIssueCount = summarizeSubAgentQuality(explorationStatus, verificationStatus, diffChecked, allFilesModified, allFilesCreated, allCommandsRun, audit.LastEditSeq, allGuardrailViolations, allDynamicToolsRun)
			qualityStatus, qualitySummary, qualityIssueCount = appendSubAgentQualityFailure(qualityStatus, qualitySummary, qualityIssueCount, summarizeSubAgentNoChangeEvidence(allFilesModified, allFilesCreated, allFilesRead, allSearchesRun, allCommandsRun, allDynamicToolsRun))
			qualityStatus, qualitySummary, qualityIssueCount = appendSubAgentQualityFailure(qualityStatus, qualitySummary, qualityIssueCount, summarizeSubAgentCreatedFileContextEvidence(allFilesCreated, allFilesRead, allSearchesRun, allDynamicToolsRun, cb.workspaceWasEmptyAtStart))
			qualityStatus, qualitySummary, qualityIssueCount = appendSubAgentQualityFailure(qualityStatus, qualitySummary, qualityIssueCount, summarizeSubAgentScopeEvidence(task, modelSummary, allFilesModified, allFilesCreated))
			qualityStatus, qualitySummary, qualityIssueCount = appendSubAgentQualityFailure(qualityStatus, qualitySummary, qualityIssueCount, summarizeSubAgentClaimedVerificationFailureEvidence(modelSummary, allCommandsRun))
			qualityStatus, qualitySummary, qualityIssueCount = appendSubAgentQualityFailure(qualityStatus, qualitySummary, qualityIssueCount, summarizeLocalizationQuality(task.Title+"\n"+task.Description, existingFilesModified, cb.localization.snapshot(), allSearchesRun))
			status, errMsg = applySubAgentQualityOutcome(status, errMsg, qualityStatus, qualitySummary, qualityIssueCount)
		} else {
			qualityStatus, qualitySummary, qualityIssueCount = codingSubAgentQualityNotNeeded, "", 0
			status, errMsg = applyGateOffTerminalCommandOutcome(status, errMsg, modelSummary, allCommandsRun, audit.LastEditSeq)
		}
	}
	// A request on the S0.5 uncorrelated compatibility surface carries no write
	// or command authority at all, and its prompt instructs the model to answer
	// with a plan instead of executing. Judging such a plan-only turn by the
	// generic "any inspection evidence" rule green-checks a task that produced
	// nothing (and there is no follow-up execution workflow to run the plan).
	// Implementation/operational tasks therefore require artifact or command
	// evidence before they may pass; inquiry stays read-only by design.
	if !goalTurn {
		status, errMsg = applyUncorrelatedCompatibilitySurfaceOutcome(status, errMsg, inquiry, cb, audit)
	}
	if modelSummary == "" {
		summary = rebaseFallbackSubAgentTaskSummary(summary, status, task, result.Iterations, result.ToolCalls)
	}
	if result.Error == agent.ErrChecklistUnsettled {
		summary = appendCodingAgentTodoTurnNote(summary, openTodos)
	}
	if goalTurn && status != TaskExecInterrupted {
		if blocked, why := codingGoalTurnIncomplete(s, task, reqCtx, result); blocked {
			status = TaskExecFailed
			if strings.TrimSpace(errMsg) == "" {
				errMsg = why
			}
			log.Printf("[coding-subagent] task T%d goal still open: %s", taskDisplayNumber(task), errMsg)
		}
	}
	// An unchecked diff is reported as a failed self-check once files changed.
	// Skip that event while the gate is off, or a successful edit looks failed.
	if qualityGateEnabled {
		cb.emitDiffCheckEvent(diffChecked, diffSummary, len(allFilesModified))
	}
	if qualityGateEnabled && strings.TrimSpace(qualitySummary) != "" {
		cb.emitQualitySummaryEventWithAudit(qualityStatus, qualitySummary, qualityIssueCount)
	}
	cb.emitDiffSummaryEvent(filesModified, filesCreated, diffSummary)

	if len(audit.FilesDriftedAfterWrite)+len(audit.FilesDriftedReadOnly) > 0 {
		log.Printf("[coding-subagent] task T%d workspace drift: post-write=%v read-only=%v",
			taskDisplayNumber(task), audit.FilesDriftedAfterWrite, audit.FilesDriftedReadOnly)
		if status == TaskExecPassed {
			if note := codingSubAgentDriftNote(audit.FilesDriftedAfterWrite, audit.FilesDriftedReadOnly); note != "" {
				summary = strings.TrimSpace(strings.TrimSpace(summary) + "\n\n" + note)
			}
		}
	}
	log.Printf("[coding-subagent] task T%d finished: status=%s iterations=%d tools=%d err=%q",
		taskDisplayNumber(task), status, result.Iterations, result.ToolCalls, errMsg)
	var interactiveAcceptance CodingInteractiveAcceptance
	summary, interactiveAcceptance = s.finishCodingInteractiveAcceptance(task, status, summary, cb, userID, inquiry, goalTurn)
	if s.onProgress != nil && !(status == TaskExecFailed && codingLoopIterationExhausted(errMsg)) {
		event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, task, taskTitle, "")
		event.Detail = string(status)
		emitCodingAgentEvent(s.onProgress, event)
	}

	inTok, outTok, cost, lastPrompt, lastCompletion := codingLoopWindowUsage(result.Usage)
	return &CodingSubAgentResult{
		Status:                      status,
		Summary:                     summary,
		Error:                       errMsg,
		Iterations:                  result.Iterations,
		ToolCalls:                   result.ToolCalls,
		InputTokens:                 inTok,
		OutputTokens:                outTok,
		LastPromptTokens:            lastPrompt,
		LastCompletionTokens:        lastCompletion,
		EstCostRMB:                  cost,
		RouteModel:                  result.Route.Model,
		RouteSource:                 result.Route.Source,
		RouteTask:                   result.Route.TaskType,
		RouteReason:                 result.Route.Reason,
		FilesModified:               filesModified,
		FilesCreated:                filesCreated,
		FilesRead:                   filesRead,
		hostObservedSymbols:         cb.hostObservedSymbols(),
		FilesDriftedAfterWrite:      audit.FilesDriftedAfterWrite,
		FilesDriftedReadOnly:        audit.FilesDriftedReadOnly,
		GitDiffChecked:              diffChecked,
		GitDiffSummary:              diffSummary,
		DiffStat:                    filterSubAgentDiffStatToFiles(mergeSubAgentDiffStat(cb.getDiffStat(), append(cb.getNetFileLineDeltas(), cb.getFileLineDeltas()...)), filesModified, filesCreated),
		CommandsRun:                 commandsRun,
		lastEditSeq:                 audit.LastEditSeq,
		SearchesRun:                 searchesRun,
		GuardrailViolations:         guardrailViolations,
		DynamicToolsRun:             dynamicToolsRun,
		ExplorationStatus:           explorationStatus,
		ExplorationSummary:          explorationSummary,
		VerificationStatus:          verificationStatus,
		VerificationSummary:         verificationSummary,
		QualityStatus:               qualityStatus,
		QualitySummary:              qualitySummary,
		QualityIssueCount:           qualityIssueCount,
		qualityGateDisabled:         !qualityGateEnabled && status == TaskExecPassed,
		Localization:                cb.localization.snapshot(),
		HorizonOwned:                s.horizonPosture,
		RecalledExperienceIDs:       cb.snapshotRecalledExperienceIDs(),
		CodingInteractiveAcceptance: interactiveAcceptance,
	}
}

func finishCodingSubAgentAsk(s *CodingSubAgent, result agent.LoopResult) *CodingSubAgentResult {
	question := ""
	if result.AskUser != nil {
		question = strings.TrimSpace(result.AskUser.Question)
		if question == "" {
			question = strings.TrimSpace(agent.FormatAskUserForDisplay(result.AskUser))
		}
	}
	if question == "" {
		question = "Need more information."
	}
	inTok, outTok, cost, lastPrompt, lastCompletion := codingLoopWindowUsage(result.Usage)
	horizonOwned := false
	if s != nil {
		horizonOwned = s.horizonPosture
	}
	return &CodingSubAgentResult{
		Status:               TaskExecSkipped,
		Summary:              question,
		AskQuestion:          question,
		Iterations:           result.Iterations,
		ToolCalls:            result.ToolCalls,
		InputTokens:          inTok,
		OutputTokens:         outTok,
		LastPromptTokens:     lastPrompt,
		LastCompletionTokens: lastCompletion,
		EstCostRMB:           cost,
		RouteModel:           result.Route.Model,
		RouteSource:          result.Route.Source,
		RouteTask:            result.Route.TaskType,
		RouteReason:          result.Route.Reason,
		ExplorationStatus:    codingSubAgentQualityNotNeeded,
		VerificationStatus:   codingSubAgentQualityNotNeeded,
		QualityStatus:        codingSubAgentQualityNotNeeded,
		QualitySummary:       "inner loop paused for user input",
		HorizonOwned:         horizonOwned,
	}
}

// ---------------------------------------------------------------------------
// codingSubAgentCallbacks implements agent.LoopCallbacks with a minimal
// coding-only configuration.
// ---------------------------------------------------------------------------

type codingSubAgentAudit struct {
	AllFilesModified        []string
	AllFilesCreated         []string
	AllFilesRead            []string
	AllCommandsRun          []CodingSubAgentCommandResult
	AllSearchesRun          []CodingSubAgentSearchResult
	AllGuardrailViolations  []CodingSubAgentGuardrailViolation
	AllDynamicToolsRun      []CodingSubAgentDynamicToolResult
	LastEditSeq             uint64
	FilesModified           []string
	FilesCreated            []string
	FilesRead               []string
	CommandsRun             []CodingSubAgentCommandResult
	SearchesRun             []CodingSubAgentSearchResult
	GuardrailViolations     []CodingSubAgentGuardrailViolation
	DynamicToolsRun         []CodingSubAgentDynamicToolResult
	ExploredBeforeFirstEdit bool
	// FilesDriftedAfterWrite changed again after the agent's last tracked
	// write; FilesDriftedReadOnly changed since the agent only read them.
	FilesDriftedAfterWrite []string
	FilesDriftedReadOnly   []string
}

func collectSubAgentAudit(cb *codingSubAgentCallbacks) codingSubAgentAudit {
	if cb == nil {
		return codingSubAgentAudit{}
	}
	audit := codingSubAgentAudit{
		AllFilesModified:        cb.getFilesModified(),
		AllFilesCreated:         cb.getFilesCreated(),
		AllFilesRead:            cb.getFilesRead(),
		AllCommandsRun:          cb.getCommandsRun(),
		AllSearchesRun:          cb.getSearchesRun(),
		AllGuardrailViolations:  cb.getGuardrailViolations(),
		AllDynamicToolsRun:      cb.getDynamicToolsRun(),
		LastEditSeq:             cb.lastEditSequence(),
		ExploredBeforeFirstEdit: cb.exploredBeforeFirstEdit(),
	}
	audit.FilesModified = limitSubAgentStringSlice(audit.AllFilesModified, codingSubAgentResultFilesMax)
	audit.FilesCreated = limitSubAgentStringSlice(audit.AllFilesCreated, codingSubAgentResultFilesMax)
	audit.FilesRead = limitSubAgentStringSlice(audit.AllFilesRead, codingSubAgentResultFilesMax)
	audit.CommandsRun = limitSubAgentCommandResults(audit.AllCommandsRun, codingSubAgentResultAuditMax)
	audit.SearchesRun = limitSubAgentSearchResults(audit.AllSearchesRun, codingSubAgentResultAuditMax)
	audit.GuardrailViolations = limitSubAgentGuardrailViolations(audit.AllGuardrailViolations, codingSubAgentResultAuditMax)
	audit.DynamicToolsRun = limitSubAgentDynamicToolResults(audit.AllDynamicToolsRun, codingSubAgentResultAuditMax)
	afterWrite, readOnly := cb.collectFileDriftAudit()
	audit.FilesDriftedAfterWrite = limitSubAgentStringSlice(afterWrite, codingSubAgentResultFilesMax)
	audit.FilesDriftedReadOnly = limitSubAgentStringSlice(readOnly, codingSubAgentResultFilesMax)
	return audit
}

type codingFileLineBaseline struct {
	Path string
	Text string
}

// ActiveWorkingStateGoal projects the host /goal objective for a goal
// continuation coding task, so the working-state Goal is the objective the
// host is driving instead of the first line of the phase prompt.
func (c *codingSubAgentCallbacks) ActiveWorkingStateGoal() string {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return ""
	}
	if goalContinuationSource(c.task, c.reqCtx) == "" {
		return ""
	}
	h := c.subagent.handler
	owner := codingRoleSnapshotOwner(c.subagent)
	if owner == "" {
		owner = strings.TrimSpace(h.lastUserID)
	}
	if g := h.goalAddressFor(owner).goal; g != nil && g.ShouldContinue() {
		return strings.TrimSpace(g.Objective)
	}
	return ""
}

type codingSubAgentCallbacks struct {
	subagent *CodingSubAgent
	// compactor receives each provider prompt size so compaction follows the
	// real window, not only the byte estimate. buildLoopHooks sets it.
	compactor *SubAgentCompactor
	// contextMeter reconciles the provider prompt count with the outbound
	// estimate for the same request. A provider that reports only incremental
	// input tokens must not shrink the meter or the compaction trigger.
	contextMeter outboundContextMeter
	task         *TaskItem
	reqCtx       string
	designCtx    string
	prevOutputs  []string
	// acceptanceBrief is the record-only script from submit_interactive_acceptance.
	// Nil means the model did not submit one. A console target still uses the default keys.
	acceptanceBrief *codingAcceptanceBrief
	// advisorAdviceHistory keeps the bounded recent answers the main model
	// received (oldest to newest, at most AdvisorMaxAdviceEntries) so a later
	// consultation can ask the advisor to follow up on each numbered entry.
	// The budget counters live on the handler (shared review budget), not
	// here, so they survive a rebuilt callbacks object. advisorMu also guards
	// advisorModel: the model loop runs the tool from one goroutine, but a
	// cancelled turn can still race the call.
	advisorMu            sync.Mutex
	advisorAdviceHistory []string
	// advisorModel names the model the last resolved advisor call ran on. The
	// trail shows it beside the advisor marker ("已咨询顾问 · M4").
	advisorModel string
	// currentRound is the model round the loop is in. Every event of that
	// round carries it, so the trail can group the round's rows into one
	// aggregate line instead of listing every tool call flat.
	currentRound atomic.Int64
	// visualPreview holds the page or deck written by the current tool call.
	visualPreview *visualPreviewState

	// workspaceWasEmptyAtStart freezes the project inventory before the model
	// can create files. Checking it during final audit would turn a genuine
	// greenfield task into a non-empty workspace because its own output is
	// already present.
	workspaceWasEmptyAtStart bool

	// spilledToolResultReader is set when a tool result or call arguments were
	// spilled. The next request renders read_tool_result so the model can page
	// the original.
	spilledToolResultReader atomic.Bool
	argumentSpills          argumentSpillNotes

	// qualityGateEnabled is resolved once per task. Nil means the prompt and
	// audit read the current setting; a set pointer keeps them in agreement.
	qualityGateEnabled *bool

	// iterationExtensions counts in-place budget refills for this task.
	// The conversation stays; a new session message is not started.
	iterationExtensions int
	// iterationWaveSize is the largest budget this task has already been given.
	// A later read of the parent loop can raise it. It cannot shrink the task
	// when the next message restores a smaller limit.
	iterationWaveSize int
	// mutationEventCount advances on every host-observed workspace write
	// (trackFile / trackCreatedFile). It is the watermark the wave gate in
	// ExtendIterationBudget compares across budget boundaries; the event
	// sequence numbers already used for diff audit are per-lane and not
	// comparable across read-only stretches.
	mutationEventCount uint64
	// lastLoopIteration is the latest round index observed in TurnIterationCeiling;
	// lastMutationLoopIteration is that counter when the last write happened.
	// Together they measure consecutive read-only rounds rather than reporting
	// the whole turn's round count as "no file changes".
	lastLoopIteration         int
	lastMutationLoopIteration int
	// waveMutationWatermark is mutationEventCount at the last budget boundary
	// (loop start or a granted extension). A boundary crossed with the
	// watermark unchanged means the whole wave wrote nothing.
	waveMutationWatermark uint64
	// wrapUpWaveGranted fences the one-shot mutation-stall wrap-up wave. The
	// first stalled boundary converts the refill into a small directive-carrying
	// wave; the next stalled boundary refuses the refill outright, so a model
	// that ignores the wrap-up directive cannot re-enter the same spin.
	wrapUpWaveGranted bool
	// refusedByMutationStall marks that ExtendIterationBudget refused a refill
	// because the wrap-up wave was already spent with zero workspace mutations.
	refusedByMutationStall bool
	// Exploration-stall gate state for non-mutation tasks (explore/review/
	// verify/inquiry/operational) and nested children (nestDepth > 0). Prevents
	// unbounded read/search waves when compaction amnesia or saturation causes
	// the model to re-read the same files without making new progress.
	exploreWrapUpWaveGranted    bool
	refusedByExplorationStall   bool
	exploreWrapUpStartIteration int
	exploreWrapUpMidNudgeSent   bool
	exploreMidWaveNudgeSent     bool
	waveReadCalls               int
	waveFilesReadWatermark      int
	seenReadFiles               map[string]struct{}
	waveSeenReadsWatermark      int
	waveSearchesWatermark       int
	waveWebDocsWatermark        int
	waveCommandsWatermark       int
	waveCompactionsWatermark    int
	lastMutationWaveIteration   int
	// wrapUpWaveStartIteration records the loop iteration where the active
	// wrap-up wave began so a mid-wrap-up countdown reminder can fire before
	// the short wrap-up budget runs out on read-only calls.
	wrapUpWaveStartIteration int
	wrapUpMidNudgeSent       bool
	// midWaveNudgeLevel tracks progressive read-only exploration nudges
	// (0=none, 1=first nudge, 2=escalation) sent before the 80-round stall
	// boundary. Resets whenever a workspace mutation is observed.
	midWaveNudgeLevel int
	// readCountsInWave counts per-file read_file calls since the last observed
	// workspace mutation so repeated re-reads of the same file surface early.
	readCountsInWave map[string]int
	// bashRanInWave / waveGitBaseline track whether a bash command may have
	// changed the git working tree without going through write_file/edit_file.
	// Only checked at wave boundaries (not per command), so read-only loops
	// pay at most one git call per wave.
	bashRanInWave          bool
	hasWaveGitBaseline     bool
	gitBaselineUnavailable bool
	waveGitBaseline        string
	// hasWaveSnapshotBaseline / waveSnapshotBaseline record the on-disk
	// baseline of paths in fileSnapshots before the current wave's first bash
	// command (and any snapshot delta already counted in the wave), so
	// untracked files and non-git workspaces detect bash edits without altering
	// fileSnapshots (which collectFileDriftAudit relies on) and without
	// false-positiving in subsequent read-only waves.
	hasWaveSnapshotBaseline bool
	waveSnapshotBaseline    map[string]codingFileSnapshot
	// pendingExtensionGuidance holds the wrap-up directive until the loop asks
	// for it right after granting the wave (IterationExtensionGuidanceSource).
	pendingExtensionGuidance string

	// cachedSystemPrompt is built once per task to avoid repeated knowledge and
	// dynamic-tool prompt assembly on every LLM turn.
	cachedSystemPrompt string

	// cachedAdvisorState records whether the cached prompt carries the
	// advisor section. The prompt cache is scoped to it: a switch flipped
	// mid-task must not replay a prompt that still names the advisor while
	// the tool list no longer offers it, or the reverse.
	cachedAdvisorState bool

	// advisorFailStreak and advisorNudgeSent track consecutive failed tool
	// executions so the host can nudge the coding model to consult the
	// review-model advisor once per failure streak.
	advisorNudgeMu    sync.Mutex
	advisorFailStreak int
	advisorNudgeSent  bool

	// cachedResponseLanguage is the interface language the cached prompt was
	// sealed with. A mid-task UI language switch must not keep replaying the
	// old reply-language contract from the cache.
	cachedResponseLanguage string

	// matchedSkills holds the exact dynamic Skill projection for this scope.
	matchedSkills         []codingSubAgentSkillMatch
	matchedSkillsSelected bool
	// hostAdmittedSkills is an optional host-owned dynamic binding set. Scope
	// selection may use it only when hostDynamicBindingsAdmitted is true; a
	// model/task wording or a locally computed score can never populate this
	// authority.
	hostAdmittedSkills []codingSubAgentSkillMatch

	// matchedMCPTools holds the exact dynamic MCP projection for this scope.
	matchedMCPTools         []codingSubAgentMCPToolMatch
	matchedMCPToolsSelected bool
	// hostAdmittedMCPTools is the MCP counterpart to hostAdmittedSkills.
	hostAdmittedMCPTools []codingSubAgentMCPToolMatch
	// hostDynamicBindingsAdmitted distinguishes an explicit empty admission
	// (valid: this scope has no dynamic providers) from a missing admission
	// (unsafe: discovery must fail closed).
	hostDynamicBindingsAdmitted bool
	toolSnapshotID              string
	// toolSnapshotPlannerDigest records whether toolSnapshotID came from the
	// trusted semantic planner. A locally derived fallback may be replaced by
	// a planner digest which arrives later; an already adopted planner digest
	// is immutable until explicit host invalidation.
	toolSnapshotPlannerDigest bool
	// toolSnapshotPlannerConflict is terminal until host invalidation. It keeps
	// a stale planner result from silently falling back to a different local
	// snapshot identity.
	toolSnapshotPlannerConflict bool
	// These fields fence a plan that was invalidated by a host capability or
	// policy change. The old plan may remain attached briefly while the host
	// prepares a replacement; adopting it again would resurrect stale scope.
	toolSnapshotPlannerInvalidated       bool
	toolSnapshotPlannerInvalidatedPlan   *codingStaticPlanPreparation
	toolSnapshotPlannerInvalidatedDigest string
	// toolSnapshotPlannerAdoptedPlan remembers the exact preparation object
	// whose digest was accepted. It lets invalidation fence a stale plan even
	// when the host temporarily detaches staticShadowPlan before notifying us.
	toolSnapshotPlannerAdoptedPlan *codingStaticPlanPreparation
	toolScopeSubscriptionID        uint64
	toolScopeMu                    sync.RWMutex
	toolScopeSelectionMu           sync.Mutex

	// scopeBasedSelection makes dynamic capability discovery task-scope driven.
	// It deliberately bypasses lexical/BM25 recall; the host-owned semantic
	// scope and capability catalog decide what is visible for this task.
	scopeBasedSelection bool

	// dynamicSurface contains request-local opaque aliases for selected Skill/MCP
	// invocations. It intentionally is not part of the static tool template:
	// selected provider
	// identities may not survive a model request boundary.
	dynamicSurface *codingDynamicSurface
	// dynamicLifecycleRelay is deliberately absent while production
	// qualification is disabled. Keeping the field on the callback makes the
	// future S1-C ownership boundary explicit without allowing the legacy S0.5
	// renderer/dispatcher to construct an adapter on its own.
	dynamicLifecycleRelay *codingBoundDynamicRequestLifecycleRelay
	// dispatcherOnce builds the Phase 2 pilot ToolDispatcher at most once per
	// callback; dispatcher stays nil unless MACLAW_TOOL_DISPATCHER=on.
	dispatcherOnce sync.Once
	dispatcher     *agent.NameDispatcher
	// llmLeaseSlot is the foreground scheduler lease for the current model
	// round. RunLoop parks it during backoff so a sleeping retry does not
	// keep background model work blocked, then resumes it before the next send.
	llmLeaseSlot *codingLLMLeaseSlot
	// llmRoundTrace is the trace of the model round that is running now. The
	// tools of an iteration run AFTER that round's request finished, so the
	// lease slot is released by then. The round identity is kept here for the
	// whole iteration: a tool that spends a model slot (the review-slot
	// advisor) can then report itself under the round that asked for it.
	llmRoundTrace llm.RequestTrace
	// Role facts for trace/observability. Resolved once per task callback:
	// role (coding|review), pin layer, and whether the two role models are
	// materially distinct (endpoint + model). same_model = !distinct.
	llmRoleMu       sync.Mutex
	llmRoleKnown    bool
	llmRole         string
	llmRoleLayer    string
	llmRoleDistinct bool
	// llmReplanRevision is the host-owned revision of the newest steering that
	// TransformConversation has already incorporated. RunLoop uses it to cancel
	// a stale request and emit the unique steered disposition for its surface.
	llmReplanRevision atomic.Int64
	// llmSteerRevision is the combined replan+supplement revision incorporated
	// by TransformConversation. Finalization seals against this so an additive
	// supplement accepted on the shared LoopContext is never dropped by a final
	// text response, while LLMReplanRequested stays interruptive-only.
	llmSteerRevision atomic.Int64

	// staticCompatibilitySurface is the exact, complete legacy static surface
	// rendered for the current model request. It is an S0 fence only: names in
	// this set still use the compatibility dispatcher until S1-C. Keeping it
	// request-local stops a late/invented name from reaching that dispatcher.
	staticCompatibilitySurfaceMu sync.RWMutex
	staticCompatibilitySurface   map[string]struct{}
	staticCompatibilityRevision  uint64
	staticCompatibilityLast      codingStaticCompatibilitySurfaceObservation
	// staticCompatibilityQuarantined is the S0.5 containment terminal state for
	// this callback. It is set only when a model request was already started but
	// its delivery became ambiguous. It clears the model-visible compatibility
	// belt; it is not a response ID, grant, or durable cancellation record.
	staticCompatibilityQuarantined bool
	// staticCompatibilityEpoch is an in-process request-instance fence for the
	// legacy static belt. It is intentionally not a provider response identity
	// and must never be used to publish aliases, grants, or journal entries.
	// Its only job is to reject an execution context retained from a prior local
	// request after this callback has rendered a replacement surface.
	staticCompatibilityEpoch string

	// cachedDynamicSelectionText is the stable task text used to select dynamic
	// skills and MCP tools once per task.
	cachedDynamicSelectionText string
	dynamicSelectionTextBuilt  bool

	// filesModified tracks files written/edited during execution.
	mu                sync.Mutex
	filesModified     map[string]bool
	filesCreated      map[string]bool
	filesRead         map[string]bool
	codegraphOwned    map[string]codegraphFileOwnership
	codegraphFileMaps map[string]codegraphFileMapCache
	// codegraphExplored is every source path a codegraph explore named, including
	// a file whose body was trimmed. It steers a later list_directory. It is not
	// an edit snapshot.
	codegraphExplored map[string]struct{}
	fileSnapshots     map[string]codingFileSnapshot
	// observedSymbols is keyed by the display path getFilesRead returns,
	// slash-normalized. Values are identifier tokens from source text the
	// host returned, not the file bytes.
	observedSymbols map[string]map[string]struct{}
	// filesWrittenCanonical marks, in canonical-key space, the files the agent
	// itself wrote through the file tools (write_file/edit_file/edit_lines).
	// filesModified/filesCreated live in display-path space, so the end-of-task
	// drift audit cannot reuse them to classify whether a changed snapshot was
	// an agent-authored write.
	filesWrittenCanonical  map[string]bool
	fileLineDeltas         map[string]SubAgentFileDiffStat
	fileLineBaselines      map[string]codingFileLineBaseline
	fileLineMutationCounts map[string]int
	gitDiffChecked         bool
	lastGitDiff            string
	diffStat               *SubAgentDiffStat
	commandsRun            []CodingSubAgentCommandResult
	searchesRun            []CodingSubAgentSearchResult
	recalledExperienceIDs  []string
	guardrails             []CodingSubAgentGuardrailViolation
	dynamicTools           []CodingSubAgentDynamicToolResult
	localization           codingSubAgentLocalizationState
	eventSeq               uint64
	firstEditSeq           uint64
	lastEditSeq            uint64
	firstReadSeq           uint64
	firstSearchSeq         uint64
	lastDiffSeq            uint64

	// Agent-internal Claude Code / Codex-style step checklist for this turn.
	todos codingAgentTodoState
}

func newCodingSubAgentCallbacks(s *CodingSubAgent, task *TaskItem, reqCtx, designCtx string, prevOutputs []string) *codingSubAgentCallbacks {
	projectPath := ""
	if s != nil {
		projectPath = s.projectPath
	}
	callback := &codingSubAgentCallbacks{
		subagent:                 s,
		task:                     task,
		reqCtx:                   reqCtx,
		designCtx:                designCtx,
		prevOutputs:              prevOutputs,
		workspaceWasEmptyAtStart: projectWorkspaceWasEmpty(projectPath),
		dynamicSurface:           &codingDynamicSurface{},
		scopeBasedSelection:      true,
	}
	callback.tryAttachQualifiedDynamicLifecycleRelay()
	return callback
}

// tryAttachQualifiedDynamicLifecycleRelay is the single local callback
// construction boundary for the future S1-C owner. It uses only the verified
// identity already installed by authenticated ingress and the app-owned
// qualification registry. A missing/disabled qualification is an intentional
// no-op: static S0.5 behavior remains unchanged.
func (c *codingSubAgentCallbacks) tryAttachQualifiedDynamicLifecycleRelay() {
	if c == nil || c.subagent == nil || c.subagent.handler == nil || c.subagent.dynamicInvocationIdentity == nil {
		return
	}
	c.dynamicLifecycleRelay = newQualifiedCodingBoundDynamicRequestLifecycleRelay(c.subagent.handler, c.subagent.dynamicInvocationIdentity, c.subagent.cfg)
}

type codingFileSnapshot struct {
	Size int64
	Hash string
}

func (c *codingSubAgentCallbacks) GetLLMConfig() corelib.MaclawLLMConfig {
	cfg := c.subagent.cfg
	// Codex-inspired: SubAgent system prompt never changes across iterations.
	// Enable prompt caching so providers (Anthropic, DeepSeek) can cache the
	// system prompt's KV state, reducing latency and cost by ~90% for iters 2-80.
	cfg.EnablePromptCache = true
	return cfg
}

func (c *codingSubAgentCallbacks) RefreshLLMAuth(ctx context.Context) (corelib.MaclawLLMConfig, bool) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	prev := c.subagent.cfg
	next := c.subagent.handler.refreshLLMConfigAfterTokenErrorCtx(ctx, c.subagent.cfg)
	c.subagent.cfg = applyLLMAuthKey(c.subagent.cfg, next)
	cfg := c.GetLLMConfig()
	return cfg, llmAuthKeyRotated(prev, cfg)
}

// RefreshLLMSelection implements agent.LLMSelectionRefresh for coding
// subagents so a model switch in GUI (task pin or global coding/review
// assignment) takes effect from the next LLM request without interrupting
// the currently in-flight request.
func (c *codingSubAgentCallbacks) RefreshLLMSelection(current corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil || c.subagent.handler.app == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	roleBase := c.subagent.roleBase
	if strings.TrimSpace(roleBase.Model) == "" || strings.TrimSpace(roleBase.URL) == "" {
		roleBase = c.subagent.cfg
	}
	if strings.TrimSpace(roleBase.Model) == "" || strings.TrimSpace(roleBase.URL) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	if roleBase.RouteSource == mcpCallerModelRoute || c.subagent.cfg.RouteSource == mcpCallerModelRoute {
		return corelib.MaclawLLMConfig{}, false
	}
	userID := ""
	if c.subagent.loopCtx != nil {
		userID = strings.TrimSpace(c.subagent.loopCtx.UserID)
	}
	if userID == "" {
		userID = strings.TrimSpace(c.subagent.permissionOwnerID)
	}
	isReview := c.subagent.reviewModelLocked || c.subagent.cfg.RouteSource == codingReviewModelRoute
	role := codingModelRoleCoding
	if isReview {
		role = codingModelRoleReview
	}
	base := c.subagent.handler.resolveCodingSessionRole(userID, role, false)
	if strings.TrimSpace(base.URL) == "" || strings.TrimSpace(base.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	if isReview {
		base.RouteSource = codingReviewModelRoute
	}
	if !agent.LLMSelectionChanged(roleBase, base) {
		return corelib.MaclawLLMConfig{}, false
	}
	next := base
	h := c.subagent.handler
	if !isReview {
		if isHubManagedTurnConfig(h, next) {
			next = attachHubWorkloadHints(next, llm.TaskReasoning, c.subagent.loopCtx)
		} else if h.app != nil && h.app.ohModules.modelRouter != nil {
			if routed := h.routeCodingLLMConfig(llm.TaskReasoning, next); strings.TrimSpace(routed.Model) != "" && strings.TrimSpace(routed.URL) != "" {
				next = routed
			}
		}
	}
	next.EnablePromptCache = true
	c.subagent.roleBase = base
	if !agent.LLMSelectionChanged(current, next) {
		return corelib.MaclawLLMConfig{}, false
	}
	c.subagent.cfg = next
	return next, true
}

// RouteTurn forces the reasoning path for coding subagent loops when a
// model router / aux config is available on the host app.
func (c *codingSubAgentCallbacks) RouteTurn(userText string) (corelib.MaclawLLMConfig, agent.RouteDecision, bool) {
	cfg := c.GetLLMConfig()
	decision := agent.RouteDecision{
		TaskType: string(llm.TaskReasoning),
		Model:    cfg.Model,
		Provider: cfg.ProviderName,
		Source:   "primary",
		Reason:   "coding subagent",
		Applied:  true,
	}
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return cfg, decision, true
	}
	h := c.subagent.handler
	// The review-model child keeps its pair before Hub workload hints. A
	// reasoning hint would ask Hub to serve a stronger upstream while the
	// model id stays put, which replaces the review selection. The lock covers
	// an MCP caller review pair, whose route source stays mcp-caller.
	if cfg.RouteSource == codingReviewModelRoute || c.subagent.reviewModelLocked {
		decision.Reason = "coding subagent; review model kept"
		return cfg, decision, true
	}
	if isHubManagedTurnConfig(h, cfg) {
		var loopCtx *LoopContext
		if c.subagent != nil {
			loopCtx = c.subagent.loopCtx
		}
		cfg = attachHubWorkloadHints(cfg, llm.TaskReasoning, loopCtx)
		decision.Model = cfg.Model
		decision.Provider = cfg.ProviderName
		decision.Reason = "coding subagent; hub-managed skip desktop cost-route"
		c.subagent.cfg = cfg
		return cfg, decision, true
	}
	if cfg.RouteSource == mcpCallerModelRoute {
		decision.Reason = "coding subagent; caller model kept"
		return cfg, decision, true
	}
	if h.app == nil || h.app.ohModules.modelRouter == nil {
		return cfg, decision, true
	}
	routed := h.routeCodingLLMConfig(llm.TaskReasoning, cfg)
	if routed.Model != "" {
		cfg = routed
		cfg.EnablePromptCache = true
		decision.Model = cfg.Model
		decision.Provider = cfg.ProviderName
		if h.app.ohModules.modelRouter.HasRoute(llm.TaskReasoning) {
			decision.Source = "route"
			decision.Reason = "coding subagent → reasoning route"
		}
	}
	c.subagent.cfg = cfg
	return cfg, decision, true
}

func (c *codingSubAgentCallbacks) LLMRequestContext(iteration int) (context.Context, func(error), error) {
	var loopCtx *LoopContext
	var executionCtx context.Context
	if c != nil && c.subagent != nil {
		loopCtx = c.subagent.loopCtx
		executionCtx = c.subagent.executionCtx
	}
	role, layer, distinct := "", "", false
	if c != nil {
		role, layer, distinct = c.codingRoleSnapshot()
	}
	ctx, finish, err := codingLoopLLMRequestContextWithRole(executionCtx, loopCtx, "coding-subagent", role, layer, iteration)
	if err != nil {
		return nil, nil, err
	}
	if c != nil {
		model := ""
		if c.subagent != nil {
			model = strings.TrimSpace(c.subagent.cfg.Model)
		}
		taskLabel, kind := "-", "implement"
		if c.task != nil {
			if n := taskDisplayNumber(c.task); n > 0 {
				taskLabel = fmt.Sprintf("T%d", n)
			}
			kind = codingTaskKind(c.task)
		}
		log.Printf("[coding-role] task=%s kind=%s role=%s layer=%s model=%s same_model=%t caller=%q result=ok",
			taskLabel, kind, role, layer, model, !distinct, "coding-subagent")
		c.llmLeaseSlot = codingLLMLeaseSlotFrom(ctx)
		// The round identity outlives the request: the tools of this
		// iteration run after the request finished and its lease slot is
		// released. Keep the trace so a tool that spends a model slot can
		// still report itself under the round that asked for it.
		if trace, ok := llm.RequestTraceFromContext(ctx); ok {
			c.llmRoundTrace = trace
		}
	}
	return ctx, func(err error) {
		if c != nil {
			c.llmLeaseSlot = nil
		}
		finish(err)
	}, nil
}

// ParkLLMRetry releases the foreground scheduler slot while RunLoop sleeps
// through a gateway backoff. The request context stays open.
func (c *codingSubAgentCallbacks) ParkLLMRetry() {
	if c == nil {
		return
	}
	c.llmLeaseSlot.drop()
}

// ResumeLLMRetry takes the foreground slot back before the next model send.
func (c *codingSubAgentCallbacks) ResumeLLMRetry(ctx context.Context) error {
	if c == nil {
		return nil
	}
	return c.llmLeaseSlot.resume(ctx)
}

type codingLLMLeaseSlotKey struct{}

// codingLLMLeaseSlot is the one foreground scheduler lease owned by a coding
// model round. drop releases it without cancelling the request context, so
// RunLoop can give the slot up for the duration of a backoff sleep.
type codingLLMLeaseSlot struct {
	mu     sync.Mutex
	lease  *llmSchedulerLease
	trace  llm.RequestTrace
	cancel context.CancelFunc
}

func codingLLMLeaseSlotFrom(ctx context.Context) *codingLLMLeaseSlot {
	if ctx == nil {
		return nil
	}
	slot, _ := ctx.Value(codingLLMLeaseSlotKey{}).(*codingLLMLeaseSlot)
	return slot
}

func (s *codingLLMLeaseSlot) drop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	lease := s.lease
	s.lease = nil
	s.mu.Unlock()
	if lease != nil {
		lease.Release()
	}
}

func (s *codingLLMLeaseSlot) resume(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.lease != nil {
		s.mu.Unlock()
		return nil
	}
	cancel := s.cancel
	s.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	lease, _, err := acquireLLMSchedulerLease(ctx)
	if err != nil {
		return err
	}
	if cancel != nil {
		lease.SetCancel(cancel)
	}
	s.mu.Lock()
	if s.lease != nil {
		s.mu.Unlock()
		lease.Release()
		return nil
	}
	s.lease = lease
	s.mu.Unlock()
	return nil
}

// codingSubAgentRoleLabel derives the model-role fact from the pair the call
// actually runs on, not from the prompt role name. A read-only explorer or
// reviewer child falls back to the coding model when the review pair is not
// available, and its calls must then be attributed to coding.
func codingSubAgentRoleLabel(routeSource string, reviewModelLocked bool) string {
	if routeSource == codingReviewModelRoute || reviewModelLocked {
		return codingModelRoleReview
	}
	return codingModelRoleCoding
}

// codingRoleSnapshotOwner resolves the session owner used to read the coding
// role pins. It matches codingAdvisorOwnerID / taskPermissionOwnerID order so
// the logged layer and model belong to the same session as the task.
func codingRoleSnapshotOwner(subagent *CodingSubAgent) string {
	if subagent == nil {
		return ""
	}
	if id := strings.TrimSpace(subagent.permissionOwnerID); id != "" {
		return id
	}
	if subagent.loopCtx != nil {
		if id := strings.TrimSpace(subagent.loopCtx.UserID); id != "" {
			return id
		}
		if id := strings.TrimSpace(subagent.loopCtx.Runtime.PolicyOwnerID); id != "" {
			return id
		}
	}
	return ""
}

// codingRoleSnapshot resolves and caches the role facts of this task callback.
// A task keeps one model pair for its lifetime; only the trace/reporting
// fields depend on it.
func (c *codingSubAgentCallbacks) codingRoleSnapshot() (role, layer string, distinct bool) {
	if c == nil {
		return codingModelRoleCoding, "", false
	}
	c.llmRoleMu.Lock()
	if c.llmRoleKnown {
		role, layer, distinct = c.llmRole, c.llmRoleLayer, c.llmRoleDistinct
		c.llmRoleMu.Unlock()
		return
	}
	c.llmRoleMu.Unlock()

	role = codingModelRoleCoding
	if c.subagent != nil {
		role = codingSubAgentRoleLabel(c.subagent.cfg.RouteSource, c.subagent.reviewModelLocked)
		ownerID := codingRoleSnapshotOwner(c.subagent)
		if h := c.subagent.handler; h != nil {
			layer = h.codingRoleLayer(ownerID, role)
			distinct = h.codingRolesDistinct(ownerID)
		}
	}

	c.llmRoleMu.Lock()
	c.llmRoleKnown = true
	c.llmRole, c.llmRoleLayer, c.llmRoleDistinct = role, layer, distinct
	c.llmRoleMu.Unlock()
	return role, layer, distinct
}

// codingLoopLLMRequestContext builds a per-round LLM context with cancel linkage,
// request tracing, and scheduler lease — shared by local and remote coding SubAgents.
func codingLoopLLMRequestContext(executionCtx context.Context, loopCtx *LoopContext, caller string, iteration int) (context.Context, func(error), error) {
	return codingLoopLLMRequestContextWithRole(executionCtx, loopCtx, caller, "", "", iteration)
}

func codingLoopLLMRequestContextWithRole(executionCtx context.Context, loopCtx *LoopContext, caller, role, layer string, iteration int) (context.Context, func(error), error) {
	baseCtx := executionCtx
	baseCancel := func() {}
	trace := llm.RequestTrace{Caller: caller, Iteration: iteration, Role: role, Layer: layer}
	endReplannableOperation := func() {}
	if loopCtx != nil {
		if loopCtx.IsCancelled() || (baseCtx != nil && baseCtx.Err() != nil) {
			return nil, nil, fmt.Errorf("cancelled")
		}
		if baseCtx == nil {
			baseCtx, baseCancel = loopCtx.Context()
		}
		trace.OwnerID = strings.TrimSpace(loopCtx.Runtime.PolicyOwnerID)
		if trace.OwnerID == "" {
			trace.OwnerID = strings.TrimSpace(loopCtx.UserID)
		}
		trace.RequestID = loopCtx.Runtime.RequestID
		trace.LoopID = loopCtx.ID
	}
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	if loopCtx != nil {
		// Install the operation before scheduler acquisition. A steer may arrive
		// while a request waits for capacity; treating that steer as already
		// consumed would let an old conversation begin a fresh provider request.
		baseCtx, endReplannableOperation, _ = loopCtx.BeginReplannableOperation(baseCtx)
	}
	// Coding's S0.5 compatibility belt has no provider-correlated durable
	// lifecycle. An SDK-local "retry without tools" or compact retry would be a
	// second model request outside RunLoop's request surface/attempt telemetry
	// and quarantine fence. Keep the raw provider error visible to RunLoop so it
	// can apply the conservative, request-owned containment policy instead.
	baseCtx = llm.WithTransparentRequestRetriesDisabled(baseCtx)
	if err := baseCtx.Err(); err != nil {
		endReplannableOperation()
		baseCancel()
		return nil, nil, err
	}
	ctx := llm.WithRequestTrace(baseCtx, trace)
	lease, scheduledTrace, err := acquireLLMSchedulerLease(ctx)
	if err != nil {
		endReplannableOperation()
		baseCancel()
		return nil, nil, err
	}
	scheduledCtx, scheduledCancel := context.WithCancel(ctx)
	slot := &codingLLMLeaseSlot{lease: lease, trace: scheduledTrace, cancel: scheduledCancel}
	lease.SetCancel(scheduledCancel)
	scheduledCtx = context.WithValue(scheduledCtx, codingLLMLeaseSlotKey{}, slot)
	return scheduledCtx, func(err error) {
		globalLLMScheduler.ObserveResult(slot.trace, err)
		scheduledCancel()
		slot.drop()
		endReplannableOperation()
		baseCancel()
	}, nil
}

// LLMReplanRequested implements agent.LLMReplanAware. RunLoop remains the
// sole owner of the steered disposition and durable surface retirement.
func (c *codingSubAgentCallbacks) LLMReplanRequested() bool {
	return c != nil && c.subagent != nil && c.subagent.loopCtx != nil && c.subagent.loopCtx.ReplanRequestedSince(c.llmReplanRevision.Load())
}

// TryFinalizeLLMResponse implements agent.LLMFinalizationGuard so final text
// cannot win a race against an accepted steering request.
func (c *codingSubAgentCallbacks) TryFinalizeLLMResponse() bool {
	return c == nil || c.subagent == nil || c.subagent.loopCtx == nil || c.subagent.loopCtx.TrySealReplans(c.llmSteerRevision.Load())
}

func (c *codingSubAgentCallbacks) toolContext() (context.Context, context.CancelFunc) {
	if c != nil && c.subagent != nil && c.subagent.executionCtx != nil {
		return c.subagent.executionCtx, func() {}
	}
	if c != nil && c.subagent != nil && c.subagent.loopCtx != nil {
		return c.subagent.loopCtx.Context()
	}
	return context.Background(), func() {}
}

func (c *codingSubAgentCallbacks) GetMaxIterations() int {
	if c != nil && c.subagent != nil && c.subagent.horizonPosture {
		n := 0
		if c.subagent.loopCtx != nil {
			n = c.subagent.loopCtx.MaxIterations()
		}
		if n <= 0 {
			n = horizonRoleMaxIterations(c.subagent.horizonRole)
		}
		if n > config.MaxAgentIterationsCap {
			return config.MaxAgentIterationsCap
		}
		return n
	}
	if c != nil && c.subagent != nil {
		// Nested children share the parent LoopContext for cancel/owner, but they
		// must not inherit the root turn's large iteration budget.
		if c.subagent.nestDepth > 0 {
			role := c.subagent.role
			if role == "" {
				role = codingRoleWorker
			}
			return config.EffectiveMaxIterations(codingSpawnRoleMaxIterations(role))
		}
		n := codingSubAgentPerTaskMaxIterations
		fromLoop := false
		if c.subagent.loopCtx != nil && c.subagent.loopCtx.MaxIterations() > 0 {
			n = config.EffectiveMaxIterations(c.subagent.loopCtx.MaxIterations())
			fromLoop = true
		} else if c.subagent.isFullEnvironment() {
			n = codingSubAgentFullEnvMaxIterations
		}
		if fromLoop {
			if n < c.iterationWaveSize {
				return c.iterationWaveSize
			}
			c.iterationWaveSize = n
			return n
		}
		if c.iterationWaveSize > n {
			return c.iterationWaveSize
		}
		return n
	}
	// No loop budget: one wave is the per-task size. ExtendIterationBudget
	// adds the same wave again in this loop. 80 is not a hard stop.
	return codingSubAgentPerTaskMaxIterations
}

// ExtendIterationBudget gives this same coding conversation another wave of
// iterations. The task stays in this loop: only the round count grows.
// Ending the agent and starting another one would drop the tool transcript
// and redo finished steps. Nested workers keep their small budget. A
// cancelled turn, a turn that never called a tool, and a repo-maintenance
// job that already spent its own cap stop. Repeated unique commands do not
// by themselves end the turn; cancel, an explicit stop, and a compaction
// that can no longer shrink the prompt do.
//
// An implementation task whose whole wave wrote nothing is the one refill
// this gate refuses: rotating read-only commands (git status / rg /
// read_file variants) succeed on every call, so the loop's failure-driven
// breakers never see them, and unbounded refills turned one such run into
// 1,600+ iterations of pure exploration. The first stalled boundary is
// converted into a small wrap-up wave that carries a directive to change
// something now or report; the next stalled boundary gets nothing.
func (c *codingSubAgentCallbacks) ExtendIterationBudget(used, toolCalls int) int {
	if c == nil || c.subagent == nil || toolCalls <= 0 {
		return 0
	}
	if c.subagent.horizonPosture {
		return 0
	}
	// Nested children keep their small role budget per wave, but continue in
	// the same loop without a wave bound, like the root loop: an explorer
	// dying at 64 mid-research and making the operator re-send 继续 over and
	// over is the pain these waves replace. A genuine dead loop is still
	// stopped by the loop's drift detector, cancel, explicit stop, the
	// repo-maint cap and a turn that never calls a tool.
	if c.subagent.executionCtx != nil && c.subagent.executionCtx.Err() != nil {
		return 0
	}
	if c.subagent.loopCtx != nil && c.subagent.loopCtx.IsCancelled() {
		return 0
	}
	if c.repoMaintIterationCapped() {
		return 0
	}
	// The refill size is settled before the stall gate consumes anything: a
	// host that cannot grant a wave must not spend the one-shot wrap-up.
	extra := c.GetMaxIterations()
	if extra <= 0 {
		return 0
	}
	stalled, wrapUp := c.mutationStalledWave()
	if stalled {
		if !wrapUp {
			log.Printf("[coding-subagent] wave refused: no workspace mutation in %d iterations and the wrap-up wave was already spent (wave %d)", used, c.iterationExtensions+1)
			c.mu.Lock()
			c.refusedByMutationStall = true
			c.mu.Unlock()
			return 0
		}
		log.Printf("[coding-subagent] wave %d produced no workspace mutation in %d iterations; granting one wrap-up wave with a change-or-report directive", c.iterationExtensions+1, used)
		lang := c.codingResponseLanguage()
		c.mu.Lock()
		c.wrapUpWaveGranted = true
		c.wrapUpWaveStartIteration = used
		c.wrapUpMidNudgeSent = false
		idle := c.mutationIdleIterationsLocked(used)
		c.pendingExtensionGuidance = codingSubAgentWrapUpDirectiveForLang(lang, idle)
		c.mu.Unlock()
		// The wrap-up wave only needs room to make one minimal change or to
		// write the final report, not another full run.
		extra = codingSubAgentWrapUpWaveIterations
	} else if expStalled, expWrapUp, filesReadCount := c.explorationStalledWave(used); expStalled {
		if !expWrapUp {
			log.Printf("[coding-subagent] wave refused: read-only exploration saturated after %d iterations (%d unique files) and the wrap-up wave was already spent (wave %d)", used, filesReadCount, c.iterationExtensions+1)
			c.mu.Lock()
			c.refusedByExplorationStall = true
			c.mu.Unlock()
			return 0
		}
		log.Printf("[coding-subagent] wave %d exploration saturated after %d iterations (%d unique files); granting one wrap-up wave with a synthesize-and-report directive", c.iterationExtensions+1, used, filesReadCount)
		lang := c.codingResponseLanguage()
		c.mu.Lock()
		c.exploreWrapUpWaveGranted = true
		c.exploreWrapUpStartIteration = used
		c.exploreWrapUpMidNudgeSent = false
		c.pendingExtensionGuidance = codingSubAgentExploreWrapUpDirectiveForLang(lang, used, filesReadCount)
		c.mu.Unlock()
		extra = codingSubAgentWrapUpWaveIterations
	} else {
		c.mu.Lock()
		if c.mutationEventCount != c.waveMutationWatermark {
			c.lastMutationWaveIteration = used
		}
		c.mu.Unlock()
		c.noteWaveMutated()
	}
	c.iterationExtensions++
	log.Printf("[coding-subagent] iteration budget spent after %d iterations; same task continues with %d more (wave %d)", used, extra, c.iterationExtensions)
	return extra
}

// codingSubAgentWrapUpWaveIterations is the budget a mutation-stalled task
// gets for its one directive-carrying wrap-up wave. Enough for one minimal
// change plus its verification, or the closing report.
const codingSubAgentWrapUpWaveIterations = 8

// codingSubAgentMutationStallCheckIterations bounds how long an implement task
// can run with zero observed mutations before triggering the wave-boundary
// stall check (instead of waiting for a 300-iteration loop cap).
const codingSubAgentMutationStallCheckIterations = 80

// Mid-wave exploration-to-edit nudge thresholds for root implement tasks with
// zero workspace mutations so far. Nudging before compaction amnesia compounds
// (and again mid-wrap-up) prevents 80-round read-only loops.
const (
	codingSubAgentMidWaveNudge1Idle         = 20
	codingSubAgentMidWaveNudge2Idle         = 45
	codingSubAgentMidWaveRepeatReadMinIdle  = 12
	codingSubAgentMidWaveRepeatReadLimit    = 4
	codingSubAgentWrapUpCountdownMinElapsed = 3
	codingSubAgentWrapUpCountdownRemaining  = 3
)

// TurnIterationCeiling forces an early wave-boundary check at
// codingSubAgentMutationStallCheckIterations when a root implement task has
// recorded zero mutations so far. Because applyTurnIterationCeiling returns
// stop=false when iteration == ceiling, the loop falls straight into
// ExtendIterationBudget: a bash-mutated workspace gets a normal refill, while
// a pure read-only spin enters the wrap-up wave immediately instead of
// burning 300 iterations first.
func (c *codingSubAgentCallbacks) TurnIterationCeiling(iteration int) (int, bool) {
	if c == nil || c.subagent == nil {
		return 0, false
	}
	c.mu.Lock()
	c.lastLoopIteration = iteration
	c.mu.Unlock()
	if iteration != codingSubAgentMutationStallCheckIterations {
		return 0, false
	}
	if c.subagent.nestDepth > 0 || c.subagent.horizonPosture {
		return 0, false
	}
	if !c.expectsMutation() {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wrapUpWaveGranted || c.refusedByMutationStall {
		return 0, false
	}
	if c.mutationEventCount != c.waveMutationWatermark {
		return 0, false
	}
	return codingSubAgentMutationStallCheckIterations, true
}

// codingSubAgentWrapUpDirective is the user-lane note that rides the wrap-up
// wave. It names the measured fact (iterations with no write) and the two
// acceptable exits, so the model cannot read the refill as permission to
// keep exploring.
func codingSubAgentWrapUpDirective(usedIterations int) string {
	return codingSubAgentWrapUpDirectiveForLang(codingExecCurrentLang(), usedIterations)
}

func codingSubAgentWrapUpDirectiveForLang(lang string, usedIterations int) string {
	return fmt.Sprintf(
		unfinishedSlotText(
			lang,
			"[System] %d consecutive iterations performed only reads/searches with no file changes. Only %d wrap-up iterations remain before the stall guard pauses this task. Stop exploring immediately: if the task needs an edit, make the minimal concrete change and verify now — for minor naming or spec discrepancies against the actual repository (such as real header/flag names or unavailable local environments), adopt the repository's existing conventions and implement directly instead of stalling for user confirmation. Only output a final report (verified facts, real blockers, decisions needed) if a genuine hard blocker makes any edit impossible. Do not issue more exploratory calls.",
			"[系统] 已连续 %d 次迭代只做了读取/搜索，没有修改任何文件。在停滞保护暂停任务前仅剩 %d 次收尾迭代。立即停止继续探查：如果任务需要改动，现在就做最小具体修改并验证——若任务描述与仓库现状存在命名或细微契约差异（如实际头文件名、命令行参数、本机缺少某环境），请直接按仓库现有约定落盘最小可行实现，不要为此反复探查或停下来等用户确认；仅在确实存在硬性阻塞无法改动时，直接输出最终说明（已核实的事实、真实卡点、需要用户决定的事项）。不要再发起新的探索性调用。",
			"[系統] 已連續 %d 次迭代只做了讀取/搜尋，沒有修改任何檔案。在停滯保護暫停任務前僅剩 %d 次收尾迭代。立即停止繼續探查：如果任務需要改動，現在就做最小具體修改並驗證——若任務描述與倉庫現狀存在命名或細微契約差異（如實際標頭檔名、命令列參數、本機缺少某環境），請直接按倉庫現有約定落盤最小可行實作，不要為此反覆探查或停下來等使用者確認；僅在確實存在硬性阻塞無法改動時，直接輸出最終說明（已核實的事實、真實卡點、需要使用者決定的事項）。不要再發起新的探索性呼叫。",
		),
		usedIterations,
		codingSubAgentWrapUpWaveIterations,
	)
}

func codingSubAgentMidWaveNudgeForLang(lang string, idleIterations int, repeatedFile string, repeatCount int, escalated bool) string {
	var repeatNoteEN, repeatNoteZH, repeatNoteZHTW string
	if repeatedFile != "" && repeatCount >= codingSubAgentMidWaveRepeatReadLimit {
		repeatNoteEN = fmt.Sprintf(" (including reading %s %d times)", repeatedFile, repeatCount)
		repeatNoteZH = fmt.Sprintf("（其中 %s 已重复读取 %d 次）", repeatedFile, repeatCount)
		repeatNoteZHTW = fmt.Sprintf("（其中 %s 已重複讀取 %d 次）", repeatedFile, repeatCount)
	}
	if escalated {
		return fmt.Sprintf(
			unfinishedSlotText(
				lang,
				"[System] %d consecutive iterations have performed only reads/searches%s with zero file changes. Stop re-reading files you already inspected. Apply the minimal concrete edit now (use the repository's actual file/header/flag conventions when minor prompt details differ, rather than looping or waiting for confirmation), or stop and report the concrete blocker. Continuing read-only exploration will trigger the stall guard.",
				"[系统] 已连续 %d 次迭代只做了读取/搜索%s，尚未修改任何文件。请立即停止重复读取已看过的材料，现在就开始落盘最小具体改动（若任务描述与仓库实际文件名/头文件/参数名有细微差异，直接按仓库现状做合理工程决策并实现，不要继续空转或等待确认）；若确实无法推进请直接汇报卡点。继续只读探查将触发停滞保护。",
				"[系統] 已連續 %d 次迭代只做了讀取/搜尋%s，尚未修改任何檔案。請立即停止重複讀取已看過的材料，現在就開始落盤最小具體改動（若任務描述與倉庫實際檔名/標頭檔/參數名有細微差異，直接按倉庫現狀做合理工程決策並實作，不要繼續空轉或等待確認）；若確實無法推進請直接回報卡點。繼續唯讀探查將觸發停滯保護。",
			),
			idleIterations,
			unfinishedSlotText(lang, repeatNoteEN, repeatNoteZH, repeatNoteZHTW),
		)
	}
	return fmt.Sprintf(
		unfinishedSlotText(
			lang,
			"[System] %d consecutive iterations have performed only reads/searches%s with no file edits yet. Avoid re-reading files already inspected; transition from exploration to implementation now and make the minimal concrete edit. If minor details in the task text differ from the repository's actual layout or names, follow the repository's real conventions and proceed directly.",
			"[系统] 已连续 %d 次迭代只做了读取/搜索%s，尚未修改任何文件。请避免重复读取已看过的文件，尽快从探查转入实施并落盘最小具体改动；若任务描述中的个别命名或细节与仓库现状略有差异，请按仓库实际约定直接推进，不要反复核实。",
			"[系統] 已連續 %d 次迭代只做了讀取/搜尋%s，尚未修改任何檔案。請避免重複讀取已看過的檔案，儘快從探查轉入實施並落盤最小具體改動；若任務描述中的個別命名或細節與倉庫現狀略有差異，請按倉庫實際約定直接推進，不要反覆核實。",
		),
		idleIterations,
		unfinishedSlotText(lang, repeatNoteEN, repeatNoteZH, repeatNoteZHTW),
	)
}

func codingSubAgentWrapUpCountdownNudgeForLang(lang string, remaining int) string {
	return fmt.Sprintf(
		unfinishedSlotText(
			lang,
			"[System] Only %d wrap-up iterations remain and still no file has been modified. Do NOT spend another turn reading or searching: apply the minimal edit on THIS turn (edit_file/write_file) or output your concise final explanation now.",
			"[系统] 收尾窗口仅剩 %d 次迭代，目前仍未修改任何文件。不要再消耗轮次继续读取或搜索：请在本轮直接调用 edit_file/write_file 完成最小修改，或立即输出最终说明。",
			"[系統] 收尾視窗僅剩 %d 次迭代，目前仍未修改任何檔案。不要再消耗輪次繼續讀取或搜尋：請在本輪直接呼叫 edit_file/write_file 完成最小修改，或立即輸出最終說明。",
		),
		remaining,
	)
}

// noteWaveFileRead records a read_file call for repeated-read detection in the
// current wave, normalizing relative/absolute and slash variants to one key.
func (c *codingSubAgentCallbacks) noteWaveFileRead(path string) {
	if c == nil || strings.TrimSpace(path) == "" {
		return
	}
	display := filepath.ToSlash(strings.TrimSpace(c.displayProjectPath(path)))
	if display == "" {
		display = filepath.ToSlash(strings.TrimSpace(path))
	}
	display = strings.TrimPrefix(display, "./")
	if display == "" {
		return
	}
	c.mu.Lock()
	if c.readCountsInWave == nil {
		c.readCountsInWave = make(map[string]int)
	}
	c.readCountsInWave[display]++
	if c.seenReadFiles == nil {
		c.seenReadFiles = make(map[string]struct{})
	}
	c.seenReadFiles[display] = struct{}{}
	c.waveReadCalls++
	c.mu.Unlock()
}

// resetMidWaveNudgeLocked clears mid-wave read-only nudge state after a
// workspace mutation is observed. Caller must hold c.mu.
func (c *codingSubAgentCallbacks) resetMidWaveNudgeLocked() {
	c.midWaveNudgeLevel = 0
	c.wrapUpMidNudgeSent = false
	c.readCountsInWave = nil
}

// pendingMidWaveExplorationNudge returns a one-shot user-lane nudge when a
// root implement task has spent too many consecutive iterations reading without
// modifying any file (or is burning through its wrap-up wave on read-only calls).
func (c *codingSubAgentCallbacks) pendingMidWaveExplorationNudge() string {
	if c == nil || c.subagent == nil || c.subagent.horizonPosture {
		return ""
	}
	// Countdown reminder for an active exploration wrap-up wave (covers
	// read-only tasks and nested children as well as root tasks).
	c.mu.Lock()
	expWrapUp := c.exploreWrapUpWaveGranted && !c.refusedByExplorationStall && !c.exploreWrapUpMidNudgeSent
	expStart := c.exploreWrapUpStartIteration
	expLastIter := c.lastLoopIteration
	c.mu.Unlock()
	if expWrapUp &&
		expLastIter-expStart >= codingSubAgentWrapUpCountdownMinElapsed &&
		codingSubAgentWrapUpWaveIterations-(expLastIter-expStart) > 0 &&
		codingSubAgentWrapUpWaveIterations-(expLastIter-expStart) <= codingSubAgentWrapUpCountdownRemaining {
		lang := c.codingResponseLanguage()
		c.mu.Lock()
		if c.exploreWrapUpWaveGranted && !c.refusedByExplorationStall && !c.exploreWrapUpMidNudgeSent {
			remaining := codingSubAgentWrapUpWaveIterations - (c.lastLoopIteration - c.exploreWrapUpStartIteration)
			if remaining > 0 && remaining <= codingSubAgentWrapUpCountdownRemaining {
				c.exploreWrapUpMidNudgeSent = true
				c.mu.Unlock()
				log.Printf("[coding-subagent] exploration wrap-up countdown nudge injected (remaining=%d)", remaining)
				return codingSubAgentExploreWrapUpCountdownNudgeForLang(lang, remaining)
			}
		}
		c.mu.Unlock()
	}
	if c.subagent.nestDepth > 0 || !c.expectsMutation() {
		// Pure read-only exploration tasks (explore/review/verify/inquiry) do
		// not get mutation nudges, but when they churn by repeatedly re-reading
		// the same file or keep churning after a compaction in the same wave,
		// inject a one-shot convergence nudge to synthesize findings instead of
		// burning through waves on compaction amnesia.
		if !c.expectsMutation() {
			return c.pendingReadOnlyMidWaveNudge()
		}
		return ""
	}
	c.mu.Lock()
	if c.refusedByMutationStall {
		c.mu.Unlock()
		return ""
	}
	mutated := c.mutationEventCount != c.waveMutationWatermark
	if c.wrapUpWaveGranted && mutated {
		c.resetMidWaveNudgeLocked()
		c.mu.Unlock()
		return ""
	}
	lastIter := c.lastLoopIteration
	idle := c.mutationIdleIterationsLocked(lastIter)
	// When a mutation happened on this exact iteration, idle is 0 (no nudge).
	if c.lastMutationLoopIteration > 0 && lastIter <= c.lastMutationLoopIteration {
		c.mu.Unlock()
		return ""
	}
	wrapUp := c.wrapUpWaveGranted
	wrapUpStart := c.wrapUpWaveStartIteration
	wrapUpMidSent := c.wrapUpMidNudgeSent
	level := c.midWaveNudgeLevel
	var topFile string
	var topCount int
	for f, cnt := range c.readCountsInWave {
		if cnt > topCount || (cnt == topCount && f < topFile) {
			topFile = f
			topCount = cnt
		}
	}
	c.mu.Unlock()

	// Check whether we would fire before running a git subprocess.
	wantWrapUpCountdown := wrapUp && !wrapUpMidSent &&
		lastIter-wrapUpStart >= codingSubAgentWrapUpCountdownMinElapsed &&
		codingSubAgentWrapUpWaveIterations-(lastIter-wrapUpStart) > 0 &&
		codingSubAgentWrapUpWaveIterations-(lastIter-wrapUpStart) <= codingSubAgentWrapUpCountdownRemaining
	wantNudge1 := !wrapUp && level < 1 && (idle >= codingSubAgentMidWaveNudge1Idle ||
		(idle >= codingSubAgentMidWaveRepeatReadMinIdle && topCount >= codingSubAgentMidWaveRepeatReadLimit))
	wantNudge2 := !wrapUp && level < 2 && idle >= codingSubAgentMidWaveNudge2Idle
	if !wantWrapUpCountdown && !wantNudge1 && !wantNudge2 {
		return ""
	}
	// If bash already modified the workspace, do not falsely nudge.
	if c.detectBashGitMutation() {
		c.mu.Lock()
		c.resetMidWaveNudgeLocked()
		c.mu.Unlock()
		return ""
	}

	lang := c.codingResponseLanguage()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refusedByMutationStall {
		return ""
	}
	if c.wrapUpWaveGranted && c.mutationEventCount != c.waveMutationWatermark {
		return ""
	}
	if c.lastMutationLoopIteration > 0 && c.lastLoopIteration <= c.lastMutationLoopIteration {
		return ""
	}
	if wantWrapUpCountdown && c.wrapUpWaveGranted && !c.wrapUpMidNudgeSent {
		remaining := codingSubAgentWrapUpWaveIterations - (c.lastLoopIteration - c.wrapUpWaveStartIteration)
		if remaining > 0 && remaining <= codingSubAgentWrapUpCountdownRemaining {
			c.wrapUpMidNudgeSent = true
			log.Printf("[coding-subagent] wrap-up countdown nudge injected (remaining=%d, idle=%d)", remaining, idle)
			return codingSubAgentWrapUpCountdownNudgeForLang(lang, remaining)
		}
		return ""
	}
	if wantNudge2 && !c.wrapUpWaveGranted && c.midWaveNudgeLevel < 2 {
		c.midWaveNudgeLevel = 2
		log.Printf("[coding-subagent] mid-wave exploration escalation nudge injected (idle=%d, top_read=%q x%d)", idle, topFile, topCount)
		return codingSubAgentMidWaveNudgeForLang(lang, idle, topFile, topCount, true)
	}
	if wantNudge1 && !c.wrapUpWaveGranted && c.midWaveNudgeLevel < 1 {
		c.midWaveNudgeLevel = 1
		log.Printf("[coding-subagent] mid-wave exploration nudge injected (idle=%d, top_read=%q x%d)", idle, topFile, topCount)
		return codingSubAgentMidWaveNudgeForLang(lang, idle, topFile, topCount, false)
	}
	return ""
}

// codingMutationStalledErrorPrefix marks a loop stopped by the mutation-stall
// gate so the finish formatter and goal continuation distinguish it from an
// ordinary iteration-budget exhaustion.
const codingMutationStalledErrorPrefix = "mutation stalled"

func formatCodingMutationStalledError(usedIterations int) string {
	if usedIterations > 0 {
		return fmt.Sprintf("%s: no workspace mutation in %d iterations", codingMutationStalledErrorPrefix, usedIterations)
	}
	return codingMutationStalledErrorPrefix + ": no workspace mutation"
}

func codingSubAgentStallReportPrompt(usedIterations int) string {
	return codingSubAgentStallReportPromptForLang(codingExecCurrentLang(), usedIterations)
}

func codingSubAgentStallReportPromptForLang(lang string, usedIterations int) string {
	return fmt.Sprintf(
		unfinishedSlotText(
			lang,
			"[System] %d consecutive iterations made no file changes while all tools remained available, so the stall guard paused automatic continuation. No tool calls are accepted in this single final text reply — do NOT report disabled tools as a blocker or ask to re-enable tools. Concisely report: (1) verified facts; (2) the real blockers or unresolved decisions that prevented edits during execution; (3) decisions needed from the user. Do not claim any edit was completed.",
			"[系统] 在工具全程可用的情况下，已连续 %d 次迭代未修改任何文件，停滞保护已暂停自动续轮。仅本条最终汇总回复不调用工具（执行期间工具并未被禁用）；不要把「工具已禁用」写成卡点，也不要要求「恢复工具」。请直接输出简洁的最终说明：(1) 已核实的事实；(2) 执行期间未能修改文件或推进的真实卡点；(3) 需要用户决定的事项。不要声称已完成任何修改。",
			"[系統] 在工具全程可用的情況下，已連續 %d 次迭代未修改任何檔案，停滯保護已暫停自動續輪。僅本條最終彙總回覆不呼叫工具（執行期間工具並未被停用）；不要把「工具已停用」寫成卡點，也不要要求「恢復工具」。請直接輸出簡潔的最終說明：(1) 已核實的事實；(2) 執行期間未能修改檔案或推進的真實卡點；(3) 需要使用者決定的事項。不要聲稱已完成任何修改。",
		),
		usedIterations,
	)
}

// IterationRefusalReport supplies the one-shot tool-less closing prompt and
// distinct error code when the mutation-stall gate refuses further waves.
// mutationIdleIterationsLocked converts a total turn round count into the
// consecutive read-only rounds since the last observed write. Falls back to
// used when per-round tracking was not observed (e.g. direct unit calls).
func (c *codingSubAgentCallbacks) mutationIdleIterationsLocked(used int) int {
	if used <= 0 {
		return used
	}
	if c.lastLoopIteration > 0 {
		idle := c.lastLoopIteration
		if c.lastMutationLoopIteration > 0 {
			idle = c.lastLoopIteration - c.lastMutationLoopIteration
		}
		if idle > 0 && idle <= used {
			return idle
		}
	}
	return used
}

// codingExplorationStalledErrorPrefix marks a read-only / exploration loop
// stopped by the exploration-saturation gate so the finish formatter and
// workflow step status distinguish it from an ordinary iteration exhaustion.
const codingExplorationStalledErrorPrefix = "exploration stalled"

const (
	// codingSubAgentExploreChurnCalls is the minimum read/search tool count in
	// a single wave before low-novelty / compaction-amnesia saturation checks
	// fire on non-mutation or nested coding waves.
	codingSubAgentExploreChurnCalls = 24
	// codingSubAgentExploreLowNoveltyFiles is the maximum number of newly
	// discovered unique files in a high-churn read/search wave that still
	// counts as saturated exploration.
	codingSubAgentExploreLowNoveltyFiles = 2
	// codingSubAgentExploreChurnCallsPerNewFile catches high-churn waves that
	// trickle in a handful of stray new files while mostly re-reading already
	// inspected files (e.g., 97-122 read/search calls yielding only 6-7 new
	// files across compactions — >= 10 calls per new file, <= 10% novelty).
	codingSubAgentExploreChurnCallsPerNewFile = 10
	// codingSubAgentExploreMidWaveRepeatReadLimit is the per-file read_file
	// count in a single read-only wave that triggers a mid-wave convergence
	// nudge before the wave finishes.
	codingSubAgentExploreMidWaveRepeatReadLimit = 6
	// codingSubAgentExploreHardCapIterations bounds how many total iterations
	// a pure read/search exploration sequence may spend before entering its
	// one-shot wrap-up wave (even if each wave touches a few stray new files).
	// Two 64-iteration explorer waves (128) give deep research headroom while
	// preventing 30+ minute multi-wave exploration spins.
	codingSubAgentExploreHardCapIterations = 128
)

type explorationWaveStats struct {
	// idleIterations is the count of consecutive read-only iterations since
	// the last observed workspace mutation (or total iterations if the task
	// has never mutated).
	idleIterations    int
	waveExtensions    int
	mutated           bool
	readSearchCalls   int
	newUniqueFiles    int
	newUniqueCommands int
	compactionsInWave int
	wrapUpGranted     bool
}

// explorationWaveIsStalled decides whether a non-mutation or nested coding
// wave has saturated read-only exploration and should enter the wrap-up wave
// (first trigger) or refuse further waves (after the wrap-up wave is spent).
func explorationWaveIsStalled(s explorationWaveStats) (stalled, wrapUp bool) {
	if s.mutated {
		return false, false
	}
	if s.wrapUpGranted {
		return true, false
	}
	if s.readSearchCalls <= 0 {
		return false, false
	}
	if s.newUniqueCommands > 0 {
		return false, false
	}
	if s.newUniqueFiles == 0 {
		return true, true
	}
	if s.readSearchCalls >= codingSubAgentExploreChurnCalls &&
		(s.compactionsInWave > 0 || s.waveExtensions >= 1) &&
		(s.newUniqueFiles <= codingSubAgentExploreLowNoveltyFiles ||
			s.readSearchCalls >= s.newUniqueFiles*codingSubAgentExploreChurnCallsPerNewFile) {
		return true, true
	}
	if s.idleIterations >= codingSubAgentExploreHardCapIterations {
		return true, true
	}
	return false, false
}

func uniqueCodingCommandsCount(commands []CodingSubAgentCommandResult) int {
	if len(commands) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(commands))
	for _, cmd := range commands {
		key := strings.TrimSpace(cmd.WorkingDir) + "\x00" + strings.TrimSpace(cmd.Command)
		seen[key] = struct{}{}
	}
	return len(seen)
}

func uniqueCodingWebDocsCount(searches []CodingSubAgentSearchResult) int {
	if len(searches) == 0 {
		return 0
	}
	var seen map[string]struct{}
	for _, s := range searches {
		if !s.Succeeded || !strings.EqualFold(strings.TrimSpace(s.Tool), "web_fetch") {
			continue
		}
		target := strings.TrimSpace(s.FetchResolvedURL)
		if target == "" {
			target = strings.TrimSpace(s.Query)
		}
		if target == "" {
			target = strings.TrimSpace(s.Path)
		}
		if target == "" {
			continue
		}
		if seen == nil {
			seen = make(map[string]struct{})
		}
		seen[target] = struct{}{}
	}
	return len(seen)
}

func formatCodingExplorationStalledError(usedIterations int) string {
	if usedIterations > 0 {
		return fmt.Sprintf("%s: read-only exploration saturated after %d iterations", codingExplorationStalledErrorPrefix, usedIterations)
	}
	return codingExplorationStalledErrorPrefix + ": read-only exploration saturated"
}

func codingSubAgentExploreMidWaveNudgeForLang(lang string, repeatedFile string, repeatCount int, compacted bool) string {
	if repeatedFile != "" && repeatCount >= codingSubAgentExploreMidWaveRepeatReadLimit {
		return fmt.Sprintf(
			unfinishedSlotText(
				lang,
				"[System] You have already read %s %d times in this wave. Stop re-reading files you already inspected (use read_tool_result on existing handles only if you truly need a specific snippet) and synthesize your structured findings/report from the evidence already gathered.",
				"[系统] 本轮已重复读取 %s 达 %d 次。请立即停止重复读取已看过的文件（如确需核对某一段请仅用 read_tool_result 定向回读，不要再次从头 read_file），尽快基于已收集的证据整理并输出结构化复核结论/报告。",
				"[系統] 本輪已重複讀取 %s 達 %d 次。請立即停止重複讀取已看過的檔案（如確需核對某一段請僅用 read_tool_result 定向回讀，不要再次從頭 read_file），儘快基於已收集的證據整理並輸出結構化覆核結論/報告。",
			),
			repeatedFile,
			repeatCount,
		)
	}
	if compacted {
		return unfinishedSlotText(
			lang,
			"[System] Context compaction has already occurred during this read-only exploration wave after extensive reads. Do not re-read previously inspected files from scratch; finish any single remaining targeted check and output your structured findings/report now.",
			"[系统] 本只读探查轮次在大量读取后已发生上下文压缩。请不要因压缩而从头重复读取已看过的文件；若无必须补充的单一关键缺口，请立即基于已有证据输出结构化复核结论/报告。",
			"[系統] 本唯讀探查輪次在大量讀取後已發生上下文壓縮。請不要因壓縮而從頭重複讀取已看過的檔案；若無必須補充的單一關鍵缺口，請立即基於已有證據輸出結構化覆核結論/報告。",
		)
	}
	return ""
}

func (c *codingSubAgentCallbacks) pendingReadOnlyMidWaveNudge() string {
	if c == nil || c.subagent == nil || c.subagent.horizonPosture || c.expectsMutation() {
		return ""
	}
	c.mu.Lock()
	if c.exploreWrapUpWaveGranted || c.refusedByExplorationStall || c.exploreMidWaveNudgeSent {
		c.mu.Unlock()
		return ""
	}
	// Mirror explorationWaveIsStalled: a verify/check wave actively executing
	// new commands (builds, tests, probes) is making real progress and must
	// not be nudged to stop early.
	if uniqueCodingCommandsCount(c.commandsRun) > c.waveCommandsWatermark {
		c.mu.Unlock()
		return ""
	}
	lastIter := c.lastLoopIteration
	searchCalls := len(c.searchesRun) - c.waveSearchesWatermark
	if searchCalls < 0 {
		searchCalls = 0
	}
	readSearchCalls := c.waveReadCalls + searchCalls
	compactedInWave := c.compactor != nil && c.compactor.compactionCount > c.waveCompactionsWatermark
	var topFile string
	var topCount int
	for f, cnt := range c.readCountsInWave {
		if cnt > topCount || (cnt == topCount && f < topFile) {
			topFile = f
			topCount = cnt
		}
	}
	wantRepeat := lastIter >= codingSubAgentMidWaveRepeatReadMinIdle && topCount >= codingSubAgentExploreMidWaveRepeatReadLimit
	wantCompactionChurn := compactedInWave && readSearchCalls >= codingSubAgentExploreChurnCalls
	if !wantRepeat && !wantCompactionChurn {
		c.mu.Unlock()
		return ""
	}
	log.Printf("[coding-subagent-compaction] re_read_after_compact compacted_in_wave=%v top_file=%q top_count=%d read_search_calls=%d",
		compactedInWave, topFile, topCount, readSearchCalls)
	c.exploreMidWaveNudgeSent = true
	c.mu.Unlock()
	lang := c.codingResponseLanguage()
	if wantRepeat {
		log.Printf("[coding-subagent] read-only mid-wave convergence nudge injected (top_read=%q x%d, iter=%d)", topFile, topCount, lastIter)
		return codingSubAgentExploreMidWaveNudgeForLang(lang, topFile, topCount, compactedInWave)
	}
	log.Printf("[coding-subagent] read-only post-compaction convergence nudge injected (read_search_calls=%d, iter=%d)", readSearchCalls, lastIter)
	return codingSubAgentExploreMidWaveNudgeForLang(lang, "", 0, true)
}

func codingSubAgentExploreWrapUpDirectiveForLang(lang string, usedIterations, filesReadCount int) string {
	return fmt.Sprintf(
		unfinishedSlotText(
			lang,
			"[System] %d iterations of read-only exploration have already run (%d unique files inspected) with diminishing or zero new findings. Only %d wrap-up iterations remain before the exploration stall guard pauses this task. Stop issuing read_file/ripgrep/Glob/list_directory calls immediately and output your complete, structured findings/report based on the evidence already gathered.",
			"[系统] 已连续执行 %d 次只读探查迭代（已查看 %d 个独立文件），最近一轮几乎没有新发现。在探索停滞保护暂停任务前仅剩 %d 次收尾迭代。请立即停止继续调用 read_file/ripgrep/Glob/list_directory 重复读取，直接基于已收集的证据输出完整、结构化的复核结论/报告。",
			"[系統] 已連續執行 %d 次唯讀探查迭代（已檢視 %d 個獨立檔案），最近一輪幾乎沒有新發現。在探索停滯保護暫停任務前僅剩 %d 次收尾迭代。請立即停止繼續呼叫 read_file/ripgrep/Glob/list_directory 重複讀取，直接基於已收集的證據輸出完整、結構化的覆核結論/報告。",
		),
		usedIterations,
		filesReadCount,
		codingSubAgentWrapUpWaveIterations,
	)
}

func codingSubAgentExploreWrapUpCountdownNudgeForLang(lang string, remaining int) string {
	return fmt.Sprintf(
		unfinishedSlotText(
			lang,
			"[System] Only %d wrap-up iterations remain. Do not issue more read or search calls — output your complete final report/findings now.",
			"[系统] 收尾阶段仅剩 %d 次迭代。不要再发起新的读取或搜索调用，请立即输出完整的最终复核结论/报告。",
			"[系統] 收尾階段僅剩 %d 次迭代。不要再發起新的讀取或搜尋呼叫，請立即輸出完整的最終覆核結論/報告。",
		),
		remaining,
	)
}

func codingSubAgentExploreStallReportPromptForLang(lang string, usedIterations, filesReadCount int) string {
	return fmt.Sprintf(
		unfinishedSlotText(
			lang,
			"[System] Read-only exploration saturated after %d iterations (%d unique files inspected), so the exploration stall guard paused automatic continuation. No tool calls are accepted in this single final text reply. Output your complete, structured findings/report based on all evidence gathered so far, including any verified gaps, risks, and open questions.",
			"[系统] 只读探查在 %d 次迭代（已查看 %d 个独立文件）后已饱和，探索停滞保护已暂停自动续轮。仅本条最终汇总回复不调用工具。请立即基于已收集的所有证据，输出完整、结构化的复核结论/报告（包括已核实的事实、缺口/风险与待确认事项）。",
			"[系統] 唯讀探查在 %d 次迭代（已檢視 %d 個獨立檔案）後已飽和，探索停滯保護已暫停自動續輪。僅本條最終彙總回覆不呼叫工具。請立即基於已收集的所有證據，輸出完整、結構化的覆核結論/報告（包括已核實的事實、缺口/風險與待確認事項）。",
		),
		usedIterations,
		filesReadCount,
	)
}

func (c *codingSubAgentCallbacks) IterationRefusalReport(used, _ int) (prompt, errText string) {
	if c == nil {
		return "", ""
	}
	c.mu.Lock()
	refusedMutation := c.refusedByMutationStall
	refusedExplore := c.refusedByExplorationStall
	idle := c.mutationIdleIterationsLocked(used)
	filesReadCount := len(c.filesRead)
	if len(c.seenReadFiles) > filesReadCount {
		filesReadCount = len(c.seenReadFiles)
	}
	c.mu.Unlock()
	if refusedMutation {
		return codingSubAgentStallReportPromptForLang(c.codingResponseLanguage(), idle), formatCodingMutationStalledError(idle)
	}
	if refusedExplore {
		return codingSubAgentExploreStallReportPromptForLang(c.codingResponseLanguage(), used, filesReadCount), formatCodingExplorationStalledError(used)
	}
	return "", ""
}

// codingTaskGateExpectsMutation reports whether the task contract expects
// workspace writes, so a mutation-free wave reads as a stall. Operational
// (run/build/test/demo) and read-only inquiry requests strip write tools and
// forbid source edits by contract, so they are exempt alongside explore,
// review, and verify task kinds. A nil task carries no contract to judge, and
// an empty kind on an implementation request is the legacy implement posture.
func codingTaskGateExpectsMutation(task *TaskItem) bool {
	if task == nil {
		return false
	}
	if codingTaskLooksOperational(task) || codingTaskLooksInquiry(task) {
		return false
	}
	switch v2.NormalizeTaskKind(task.Kind) {
	case "", v2.TaskKindImplement:
		return true
	}
	return false
}

// expectsMutation combines the task contract check with callback-scoped
// read-only phases (such as host /goal planning turns).
func (c *codingSubAgentCallbacks) expectsMutation() bool {
	if c == nil || c.task == nil {
		return false
	}
	if taskIsGoalPlanPhase(c.task, c.reqCtx) {
		return false
	}
	return codingTaskGateExpectsMutation(c.task)
}

// detectBashGitMutation checks whether bash commands ran in the current wave
// modified the workspace — first via the git working-tree fingerprint when
// available, and then via recorded read/write file snapshots so bash edits to
// untracked files or non-git workspaces are also detected.
func (c *codingSubAgentCallbacks) detectBashGitMutation() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	bashRan := c.bashRanInWave
	checkGit := bashRan && c.hasWaveGitBaseline
	baseline := c.waveGitBaseline
	projPath := c.projectPath()
	c.mu.Unlock()
	if !bashRan {
		return false
	}
	if checkGit && projPath != "" {
		if current, ok := captureCodingWorkspaceGitFingerprint(projPath); ok && current != baseline {
			c.mu.Lock()
			updated := c.bashRanInWave && c.hasWaveGitBaseline && c.waveGitBaseline == baseline
			if updated {
				c.waveGitBaseline = current
				c.bashRanInWave = false
				c.mutationEventCount++
				c.lastMutationLoopIteration = c.lastLoopIteration
				c.resetMidWaveNudgeLocked()
			}
			mutated := updated || c.mutationEventCount != c.waveMutationWatermark
			c.mu.Unlock()
			return mutated
		}
	}
	return c.detectBashSnapshotMutation()
}

// detectBashSnapshotMutation detects bash-driven modifications (or deletions)
// to files already snapshotted in c.fileSnapshots. This covers untracked (??)
// files inside a git repo (which git diff ignores and git status --porcelain
// reports identically before/after edits) as well as non-git workspaces.
func (c *codingSubAgentCallbacks) detectBashSnapshotMutation() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	if !c.bashRanInWave || len(c.fileSnapshots) == 0 {
		c.mu.Unlock()
		return false
	}
	snapshots := make(map[string]codingFileSnapshot, len(c.fileSnapshots))
	for k, v := range c.fileSnapshots {
		snapshots[k] = v
	}
	waveBase := make(map[string]codingFileSnapshot, len(c.waveSnapshotBaseline))
	for k, v := range c.waveSnapshotBaseline {
		waveBase[k] = v
	}
	c.mu.Unlock()

	type snapshotDelta struct {
		orig codingFileSnapshot
		cur  codingFileSnapshot
	}
	changed := make(map[string]snapshotDelta)
	for path, orig := range snapshots {
		base := orig
		if w, ok := waveBase[path]; ok {
			base = w
		}
		cur, err := snapshotCodingFile(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && base != (codingFileSnapshot{}) {
				changed[path] = snapshotDelta{orig: orig, cur: codingFileSnapshot{}}
			}
			continue
		}
		if cur != base {
			changed[path] = snapshotDelta{orig: orig, cur: cur}
		}
	}
	if len(changed) == 0 {
		return false
	}
	c.mu.Lock()
	applied := false
	for path, delta := range changed {
		// Skip paths refreshed concurrently by trackReadFile/refreshFileSnapshot.
		if curOrig, ok := c.fileSnapshots[path]; !ok || curOrig != delta.orig {
			continue
		}
		if c.waveSnapshotBaseline == nil {
			c.waveSnapshotBaseline = make(map[string]codingFileSnapshot, len(changed))
		}
		c.waveSnapshotBaseline[path] = delta.cur
		applied = true
	}
	if applied && c.bashRanInWave {
		c.bashRanInWave = false
		c.mutationEventCount++
		c.lastMutationLoopIteration = c.lastLoopIteration
		c.resetMidWaveNudgeLocked()
	}
	mutated := c.mutationEventCount != c.waveMutationWatermark
	c.mu.Unlock()
	return mutated
}

// recordExternalMutation marks a non-local mutating action (such as an SSH
// upload to a remote build/test host) as progress for the wave stall gate
// without adding a synthetic entry to local filesModified.
func (c *codingSubAgentCallbacks) recordExternalMutation() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.mutationEventCount++
	c.lastMutationLoopIteration = c.lastLoopIteration
	c.mu.Unlock()
}

// trackSSHExecution records command and mutation evidence from the built-in
// ssh tool so remote build/test/launch runs satisfy operational and
// verification quality gates just like local bash commands.
func (c *codingSubAgentCallbacks) trackSSHExecution(args map[string]interface{}, text string, succeeded bool) {
	if c == nil {
		return
	}
	switch classifySSHToolAction(sshStringArg(args, "action")) {
	case sshToolActionExec, sshToolActionExecBackground:
		if cmd := strings.TrimSpace(sshStringArg(args, "command")); cmd != "" {
			c.trackCommandResult(map[string]interface{}{"command": cmd}, text, succeeded)
		}
	case sshToolActionConnect:
		if cmd := strings.TrimSpace(sshStringArg(args, "initial_command")); cmd != "" {
			c.trackCommandResult(map[string]interface{}{"command": cmd}, text, succeeded)
		}
	case sshToolActionDownload:
		if succeeded {
			if path := strings.TrimSpace(sshStringArg(args, "local_path")); path != "" {
				c.trackFile(path)
			}
		}
	case sshToolActionUpload:
		if succeeded {
			c.recordExternalMutation()
		}
	}
}

// mutationStalledWave reports whether the wave that just ended wrote nothing,
// and whether the one-shot wrap-up wave is still available. Only tasks whose
// contract expects a change are judged; operational, inquiry, goal-plan,
// explore, verify, and review steps legitimately finish without touching a
// file, a nil task carries no contract to judge, and nested children keep
// their documented small-budget-without-wave-bound contract (their explorer
// role is what the old wave bound hurt). The watermark starts at the loop's
// first extension, so a first wave of pure groundwork is already judged — an
// implementation task that reads for a full wave without one write is the spin
// this gate exists to stop.
func (c *codingSubAgentCallbacks) mutationStalledWave() (stalled, wrapUp bool) {
	if c == nil {
		return false, false
	}
	c.mu.Lock()
	if c.subagent != nil && c.subagent.nestDepth > 0 {
		c.mu.Unlock()
		return false, false
	}
	if !c.expectsMutation() {
		c.mu.Unlock()
		return false, false
	}
	stalled = c.mutationEventCount == c.waveMutationWatermark
	wrapUp = stalled && !c.wrapUpWaveGranted
	c.mu.Unlock()
	if stalled && c.detectBashGitMutation() {
		return false, false
	}
	return stalled, wrapUp
}

// explorationStalledWave checks non-mutation tasks and nested children for
// saturated read-only exploration (zero new files, compaction-amnesia churn,
// or hitting the read-only total iteration backstop). Root implement tasks are
// already guarded by mutationStalledWave.
func (c *codingSubAgentCallbacks) explorationStalledWave(used int) (stalled, wrapUp bool, filesReadCount int) {
	if c == nil {
		return false, false, 0
	}
	c.mu.Lock()
	isNested := c.subagent != nil && c.subagent.nestDepth > 0
	expectsMut := c.expectsMutation()
	if !isNested && expectsMut {
		c.mu.Unlock()
		return false, false, 0
	}
	mutated := c.mutationEventCount != c.waveMutationWatermark
	filesReadCount = len(c.filesRead)
	if len(c.seenReadFiles) > filesReadCount {
		filesReadCount = len(c.seenReadFiles)
	}
	newFiles := len(c.filesRead) - c.waveFilesReadWatermark
	if newFiles < 0 {
		newFiles = 0
	}
	if newSeen := len(c.seenReadFiles) - c.waveSeenReadsWatermark; newSeen > newFiles {
		newFiles = newSeen
	}
	if newWebDocs := uniqueCodingWebDocsCount(c.searchesRun) - c.waveWebDocsWatermark; newWebDocs > 0 {
		newFiles += newWebDocs
	}
	searchCalls := len(c.searchesRun) - c.waveSearchesWatermark
	if searchCalls < 0 {
		searchCalls = 0
	}
	readSearchCalls := c.waveReadCalls + searchCalls
	uniqueCmds := uniqueCodingCommandsCount(c.commandsRun)
	newCmds := uniqueCmds - c.waveCommandsWatermark
	if newCmds < 0 {
		newCmds = 0
	}
	compactions := 0
	if c.compactor != nil {
		compactions = c.compactor.compactionCount
	}
	compactionsInWave := compactions - c.waveCompactionsWatermark
	if compactionsInWave < 0 {
		compactionsInWave = 0
	}
	idleIterations := used
	if c.lastMutationWaveIteration > 0 && used >= c.lastMutationWaveIteration {
		idleIterations = used - c.lastMutationWaveIteration
	}
	if loopIdle := c.mutationIdleIterationsLocked(used); loopIdle < idleIterations {
		idleIterations = loopIdle
	}
	stats := explorationWaveStats{
		idleIterations:    idleIterations,
		waveExtensions:    c.iterationExtensions,
		mutated:           mutated,
		readSearchCalls:   readSearchCalls,
		newUniqueFiles:    newFiles,
		newUniqueCommands: newCmds,
		compactionsInWave: compactionsInWave,
		wrapUpGranted:     c.exploreWrapUpWaveGranted,
	}
	c.mu.Unlock()
	stalled, wrapUp = explorationWaveIsStalled(stats)
	return stalled, wrapUp, filesReadCount
}

// noteWaveMutated advances the watermark after a wave that wrote something,
// so the next boundary judges only the work done since this one.
func (c *codingSubAgentCallbacks) noteWaveMutated() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waveMutationWatermark = c.mutationEventCount
	c.wrapUpWaveGranted = false
	c.wrapUpWaveStartIteration = 0
	c.exploreWrapUpWaveGranted = false
	c.exploreWrapUpStartIteration = 0
	c.exploreWrapUpMidNudgeSent = false
	c.exploreMidWaveNudgeSent = false
	c.waveReadCalls = 0
	c.waveFilesReadWatermark = len(c.filesRead)
	c.waveSeenReadsWatermark = len(c.seenReadFiles)
	c.waveSearchesWatermark = len(c.searchesRun)
	c.waveWebDocsWatermark = uniqueCodingWebDocsCount(c.searchesRun)
	c.waveCommandsWatermark = uniqueCodingCommandsCount(c.commandsRun)
	if c.compactor != nil {
		c.waveCompactionsWatermark = c.compactor.compactionCount
	}
	c.resetMidWaveNudgeLocked()
	c.bashRanInWave = false
	c.hasWaveGitBaseline = false
	c.waveGitBaseline = ""
	c.hasWaveSnapshotBaseline = false
	c.waveSnapshotBaseline = nil
}

// captureCodingWorkspaceGitFingerprint hashes `git status --porcelain` and
// `git diff --no-ext-diff --no-color --no-textconv` in projectPath so
// bash-driven edits (python, sed, git apply, etc.) are detected at wave
// boundaries without brittle command-string regexes. The diff streams straight
// into the hash to avoid buffering large dirty diffs, and any error or timeout
// returns ok=false so a partial hash can never masquerade as a mutation.
func captureCodingWorkspaceGitFingerprint(projectPath string) (string, bool) {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	gitBin := passthroughRuntimeProgram("git")
	h := sha256.New()
	statusCmd := exec.CommandContext(ctx, gitBin, "-C", projectPath, "status", "--porcelain")
	statusCmd.Stdout = h
	if err := statusCmd.Run(); err != nil {
		return "", false
	}
	h.Write([]byte{0})
	diffCmd := exec.CommandContext(ctx, gitBin, "-C", projectPath, "diff", "--no-ext-diff", "--no-color", "--no-textconv")
	diffCmd.Stdout = h
	if err := diffCmd.Run(); err != nil {
		return "", false
	}
	return fmt.Sprintf("%x", h.Sum(nil)), true
}

func (c *codingSubAgentCallbacks) ensureWaveGitBaseline() {
	if c == nil {
		return
	}
	if (c.subagent != nil && c.subagent.nestDepth > 0) || !c.expectsMutation() {
		return
	}
	c.mu.Lock()
	c.bashRanInWave = true
	needGit := !c.hasWaveGitBaseline && !c.gitBaselineUnavailable
	needSnap := !c.hasWaveSnapshotBaseline
	var snapPaths map[string]codingFileSnapshot
	if needSnap && len(c.fileSnapshots) > 0 {
		snapPaths = make(map[string]codingFileSnapshot, len(c.fileSnapshots))
		for k, v := range c.fileSnapshots {
			snapPaths[k] = v
		}
	}
	projPath := c.projectPath()
	c.mu.Unlock()

	if needSnap {
		baseline := make(map[string]codingFileSnapshot, len(snapPaths))
		for path := range snapPaths {
			if cur, err := snapshotCodingFile(path); err == nil {
				baseline[path] = cur
			} else if errors.Is(err, os.ErrNotExist) {
				baseline[path] = codingFileSnapshot{}
			}
		}
		c.mu.Lock()
		if !c.hasWaveSnapshotBaseline {
			c.hasWaveSnapshotBaseline = true
			if len(baseline) > 0 {
				if c.waveSnapshotBaseline == nil {
					c.waveSnapshotBaseline = make(map[string]codingFileSnapshot, len(baseline))
				}
				for path, snap := range baseline {
					if curOrig, ok := c.fileSnapshots[path]; ok && curOrig == snapPaths[path] {
						c.waveSnapshotBaseline[path] = snap
					}
				}
			}
		}
		c.mu.Unlock()
	}

	if !needGit {
		return
	}
	if fp, ok := captureCodingWorkspaceGitFingerprint(projPath); ok {
		c.mu.Lock()
		if !c.hasWaveGitBaseline {
			c.hasWaveGitBaseline = true
			c.waveGitBaseline = fp
		}
		c.mu.Unlock()
		return
	}
	c.mu.Lock()
	c.gitBaselineUnavailable = true
	c.mu.Unlock()
}

// IterationExtensionGuidance hands the loop the wrap-up directive right after
// the stalled wave's refill was granted. One-shot: the note is consumed on
// the first read, so a later unrelated refill carries no stale directive.
func (c *codingSubAgentCallbacks) IterationExtensionGuidance() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	note := c.pendingExtensionGuidance
	c.pendingExtensionGuidance = ""
	c.mu.Unlock()
	return strings.TrimSpace(note)
}

// codingResponseLanguage resolves the interface language for the coding
// subagent's user-facing final summary.
func (c *codingSubAgentCallbacks) codingResponseLanguage() string {
	if c == nil || c.subagent == nil {
		return ""
	}
	if c.subagent.loopCtx != nil && strings.TrimSpace(c.subagent.loopCtx.Lang) != "" {
		return strings.TrimSpace(c.subagent.loopCtx.Lang)
	}
	if c.subagent.handler != nil {
		return c.subagent.handler.promptResponseLanguage(c.subagent.loopCtx)
	}
	return ""
}

func (c *codingSubAgentCallbacks) cachedSystemPromptFresh() bool {
	return c != nil && c.cachedSystemPrompt != "" &&
		c.cachedAdvisorState == c.codingAdvisorOfferedInPromptAndTools() &&
		c.cachedResponseLanguage == c.codingResponseLanguage()
}

func (c *codingSubAgentCallbacks) BuildSystemPrompt(userText string, isFirstTurn bool) string {
	// The advisor section lives in the prompt, so the cache is scoped to the
	// advisor state. Replaying a prompt whose advisor state no longer holds
	// would leave the model reading about a tool the surface does not offer.
	if c.cachedSystemPromptFresh() {
		prompt := c.sealCodingSystemPrompt(c.cachedSystemPrompt)
		c.logCacheEvent("system_prompt", "hit", "prompt_chars", len(prompt))
		return prompt
	}
	if c != nil && c.subagent != nil && c.subagent.horizonPosture {
		prompt := horizonDefaultSystemPrompt(c.subagent.horizonRole)
		if strings.TrimSpace(c.subagent.horizonSystemPrompt) != "" {
			prompt = c.subagent.horizonSystemPrompt
		}
		if c.task != nil {
			prompt += "\n\n# Goal\n" + strings.TrimSpace(c.task.Title)
			if desc := strings.TrimSpace(c.task.Description); desc != "" && desc != c.task.Title {
				prompt += "\n" + desc
			}
		}
		if acc := strings.TrimSpace(c.designCtx); acc != "" {
			prompt += "\n\n# Acceptance\n" + acc
		}
		// Project instructions are appended through the dedicated task-aware
		// user channel in buildTaskUserMessage; do not also dump them here.
		if related := strings.TrimSpace(strings.Join(codingDropProjectInstructionsEntries(c.prevOutputs), "\n")); related != "" {
			prompt += "\n\n# Related\n" + related
		}
		if path := strings.TrimSpace(c.subagent.projectPath); path != "" {
			prompt += "\n\n# ProjectRoot\n" + path
		}
		prompt = c.sealCodingSystemPrompt(prompt)
		c.logCacheEvent("system_prompt", "build-horizon", "prompt_chars", len(prompt))
		return prompt
	}
	// The current Coding HTTP/SSE path has no transport-owned response and
	// tool-call correlation. BuildToolsForModelRequest therefore deliberately
	// publishes only the uncorrelated compatibility subset. Keep the prompt on
	// that same subset: describing the richer direct-host BuildTools surface
	// here would create ghost capabilities and a deterministic failed-call loop.
	// A future S1-C adapter may select the full prompt only after it has bound
	// the rendered surface to a real response/call identity and admission
	// journal; it must not infer that eligibility from task text or callback IDs.
	if c.usesUncorrelatedStaticCompatibilityModelSurface() {
		source := goalContinuationSource(c.task, c.reqCtx)
		// Plan's only delivery is goal(action=plan). The generic compatibility
		// prompt never names that call, so a planning turn on this surface
		// would inspect the repo and then end with no steps.
		if goalContinuationPhase(source) == "plan" {
			projectPath := ""
			if c.subagent != nil {
				projectPath = c.subagent.projectPath
			}
			prompt := buildCodingSubAgentSystemPrompt(c.task, projectPath, c.reqCtx, c.designCtx, c.prevOutputs)
			prompt = c.sealCodingSystemPrompt(prompt)
			c.logCacheEvent("system_prompt", "build-goal-plan", "prompt_chars", len(prompt))
			return prompt
		}
		prompt := buildUncorrelatedLocalCodingCompatibilityPrompt(c)
		if section := goalContinuationPhaseSection(source); section != "" {
			prompt = section + prompt
		}
		appendCodingWorkspaceProbe(&prompt, c)
		if knowledgeSections := c.buildKnowledgePromptSections(); knowledgeSections != "" {
			prompt += knowledgeSections
		}
		prompt += codingDynamicCapabilityUnavailableNotice()
		prompt = c.sealCodingSystemPrompt(prompt)
		c.logCacheEvent("system_prompt", "build-uncorrelated-compatibility", "prompt_chars", len(prompt))
		return prompt
	}
	fullEnv := c != nil && c.subagent != nil && c.subagent.isFullEnvironment()
	operational := c != nil && codingTaskLooksOperational(c.task)
	inspectionRole := c != nil && c.subagent != nil && c.subagent.nestDepth > 0 &&
		(c.subagent.role == codingRoleExplorer || c.subagent.role == codingRoleReviewer)
	var prompt string
	if inspectionRole {
		// Lean inspection brief for explorer/reviewer; skip building the
		// write-oriented base prompt only to discard it.
		prompt = "## Nested coding subagent\n" + codingSpawnRolePromptHint(c.subagent.role) + "\n\n" +
			buildLocalInspectionRoleSystemPrompt(c.subagent.projectPath, c.subagent.role, c.reqCtx)
	} else {
		prompt = buildCodingSubAgentSystemPrompt(c.task, c.subagent.projectPath, c.reqCtx, c.designCtx, c.prevOutputs, codingSystemPromptOptions{advisorEnabled: c.codingAdvisorOfferedInPromptAndTools(), hostSSH: c.hostSSHClientOffered()})
		if c != nil && c.subagent != nil && c.subagent.nestDepth > 0 {
			role := c.subagent.role
			if role == "" {
				role = codingRoleWorker
			}
			prompt = "## Nested coding subagent\n" + codingSpawnRolePromptHint(role) + "\n\n" + prompt
		}
	}
	if fullEnv && !inspectionRole && !operational {
		// Nested workers get full-env tools/skills but must not be told to spawn again.
		if c.subagent != nil && c.subagent.nestDepth > 0 {
			prompt = buildNestedFullCodingEnvironmentPromptPreamble() + prompt
		} else {
			prompt = buildFullCodingEnvironmentPromptPreamble() + prompt
		}
	}
	// Host os.ReadDir is the inventory source of truth. Inject for every
	// coding posture (not only fullEnv) so T1 never has to spawn python/ls
	// just to learn whether the work root is empty.
	appendCodingWorkspaceProbe(&prompt, c)

	// Inject knowledge from coding experience store + general knowledge store.
	if c == nil || c.subagent == nil || !c.subagent.horizonPosture {
		if knowledgeSections := c.buildKnowledgePromptSections(); knowledgeSections != "" {
			prompt += knowledgeSections
		}
	}

	// Dynamic matching remains planning evidence until the durable request
	// surface can be published. Do not advertise candidates as callable tools:
	// that turns an intentional catalog_incomplete result into an avoidable
	// model retry loop.
	if !inspectionRole && !operational && (c == nil || c.subagent == nil || !c.subagent.horizonPosture) {
		if c.codingDynamicCapabilityPromptAvailable() {
			// Eagerly select relevant skills so the request renderer sees the
			// same immutable candidate evidence as this prompt.
			c.ensureMatchedSkillsSelected()
			c.ensureMatchedMCPToolsSelected()
			if snapshotID := c.codingToolSnapshotID(); snapshotID != "" {
				prompt += fmt.Sprintf("\n## Tool scope snapshot\n- snapshot_id: %s\n- admitted_skills: %d\n- admitted_mcp_tools: %d\n- The tool set is fixed for this task scope; do not infer missing tools from request wording.\n", snapshotID, len(c.matchedSkills), len(c.matchedMCPTools))
			}
			if section := buildCodingSubAgentSkillSection(c.matchedSkills); section != "" {
				prompt += section
			}
			if section := c.buildCodingSubAgentMCPSection(); section != "" {
				prompt += section
			}
		} else {
			prompt += codingDynamicCapabilityUnavailableNotice()
		}
	}

	if c != nil && c.subagent != nil && c.subagent.scopeApproval != nil && c.subagent.scopeApproval.highRiskApproved() {
		prompt += codingShellGrantPrompt(c.subagent.handler, c.subagent.taskPermissionOwnerID(), true, c.subagent.scopeApproval.pathFullAccessGranted())
	}
	if c != nil && !c.codingQualityGateOn() {
		prompt = relaxCodingPromptForDisabledQualityGate(prompt)
	}

	prompt = c.sealCodingSystemPrompt(prompt)
	c.logCacheEvent("system_prompt", "build", "prompt_chars", len(prompt), "full_env", fullEnv, "operational", operational)
	return prompt
}

// usesUncorrelatedStaticCompatibilityModelSurface is intentionally transport
// policy, not an intent classifier. Horizon owns a separate frozen episode
// surface. A local subagent inside the host-verified desktop coding boundary
// runs in-process: RunLoop mints a fresh surface epoch at every request
// boundary and attaches the provider-issued ResponseID before dispatch, so the
// request surface may carry the effectful static families and every dispatch
// is correlation-checked in ExecuteToolCallWithContext. Every other Coding
// request (unverified ingress, or any transport without that boundary) keeps
// the S0.5 read-only compatibility surface.
func (c *codingSubAgentCallbacks) usesUncorrelatedStaticCompatibilityModelSurface() bool {
	if c == nil || c.subagent == nil || c.subagent.horizonPosture {
		return false
	}
	return !c.subagent.correlatedLocalExecution
}

// trajectoryToolSurfaceSnapshot does not mint an execution epoch or mutate the
// callback's rendered-name fence. RunLoop owns that lifecycle at the actual
// provider request boundary. The snapshot simply applies the same static
// compatibility policy to trajectory metadata.
func (c *codingSubAgentCallbacks) trajectoryToolSurfaceSnapshot(userText string) []map[string]interface{} {
	tools := c.BuildTools(userText)
	if c.usesUncorrelatedStaticCompatibilityModelSurface() {
		return filterUncorrelatedCodingStaticCompatibilityEffects(codingStaticCompatibilityHostLocal, tools)
	}
	return tools
}

func buildUncorrelatedLocalCodingCompatibilityPrompt(c *codingSubAgentCallbacks) string {
	projectPath := ""
	inspectionRole := false
	includeTodo := true
	if c != nil && c.subagent != nil {
		projectPath = c.subagent.projectPath
		inspectionRole = c.subagent.nestDepth > 0 &&
			(c.subagent.role == codingRoleExplorer || c.subagent.role == codingRoleReviewer)
	}
	if c == nil || c.task == nil || codingTaskLooksInquiry(c.task) || inspectionRole || taskCarriesGoalContinuation(c.task, c.reqCtx) {
		includeTodo = false
	}

	var b strings.Builder
	b.WriteString(`# Coding compatibility mode

This request is running on the temporary uncorrelated Coding compatibility surface. Use only the tool definitions actually included with this request.

## Available posture
- Gather repository evidence with the read-only definitions that are present (for example Glob, ripgrep, list_directory, read_file, git_diff, code_navigation, and approved knowledge/research lookups).
- Use ocr_recognize to read an on-screen capture or a diagnostic image. On this surface omit output_path and use the returned text; do not install or invoke Python OCR packages.
- If the project has .codegraph/, use code_navigation for structure, symbols, and call edges. A text search that already returned lines is evidence; use those lines and do not repeat that search. When the name is unknown and the question is about behavior or which module owns it, use code_search. Known symbols and call edges stay on code_navigation. Exact text stays on ripgrep.
- Do not claim that a file was changed, a command was run, a child was delegated, or structured localization was submitted: those operations are not available on this request surface.
`)
	if c != nil && taskCarriesGoalContinuation(c.task, c.reqCtx) {
		b.WriteString("- This turn reports the host goal. Call the goal action named above. Do not replace that call with a written plan.\n")
	} else {
		b.WriteString("- For an implementation or operational request, inspect the code, explain the blocker imposed by this temporary safe mode, and produce a concrete next-step plan for a correlation-bound execution workflow. Do not repeatedly try unavailable operations.\n")
	}
	if includeTodo {
		if taskCarriesGoalContinuation(c.task, "") {
			b.WriteString(`- goal updates the host goal for this session and does not write the workspace. After the current step, call goal(action="step"); if this read-only surface cannot finish the step, call goal(action="step", status="failed") or goal(action="fail").
- todo_write, when listed, is only the checklist. Preserve its expected_revision and expected_version values exactly; a stale result means re-read the current state rather than retrying the old payload.
`)
		} else {
			b.WriteString(`- todo_write is the only mutable control-plane operation. Use it only when it is listed, and preserve its expected_revision and expected_version values exactly; a stale result means re-read the current state rather than retrying the old payload.
`)
		}
	}
	if strings.TrimSpace(projectPath) != "" {
		b.WriteString(fmt.Sprintf("\n## Project path\n%s\n", projectPath))
	}
	return b.String()
}

func (c *codingSubAgentCallbacks) ensureMatchedSkillsSelected() {
	if c == nil {
		return
	}
	if !c.ensureCodingPlannerSnapshotAdopted() {
		return
	}
	if c.scopeBasedSelection {
		if _, authoritative, reason := c.codingScopeDynamicAdmissions("skill"); !authoritative {
			log.Printf("[coding-subagent] skill selection deferred reason=%s", reason)
			return
		}
	}
	c.toolScopeSelectionMu.Lock()
	defer c.toolScopeSelectionMu.Unlock()
	c.toolScopeMu.RLock()
	selected := c.matchedSkillsSelected
	preselected := len(c.matchedSkills) > 0
	c.toolScopeMu.RUnlock()
	if selected {
		// The other side may have completed after this side was marked selected;
		// always give the finalizer a chance to publish the complete snapshot.
		c.finalizeCodingToolScopeSnapshot()
		return
	}
	if preselected {
		if c.scopeBasedSelection {
			c.toolScopeMu.RLock()
			admitted := cloneCodingScopeSkillMatches(c.matchedSkills)
			hostAdmission := c.hostDynamicBindingsAdmitted
			c.toolScopeMu.RUnlock()
			if !hostAdmission {
				log.Printf("[coding-subagent] skill preselection rejected reason=host_admission_missing")
				return
			}
			admitted = c.filterCodingScopeSkills(admitted)
			if len(admitted) == 0 {
				return
			}
			c.toolScopeMu.Lock()
			c.matchedSkills = admitted
			c.toolScopeMu.Unlock()
		}
		c.toolScopeMu.Lock()
		c.matchedSkillsSelected = true
		c.toolScopeMu.Unlock()
		c.finalizeCodingToolScopeSnapshot()
		return
	}
	skills := c.selectRelevantSkillsForTask(c.dynamicSelectionText())
	c.toolScopeMu.Lock()
	if !c.matchedSkillsSelected {
		c.matchedSkills = skills
		c.matchedSkillsSelected = true
	}
	c.toolScopeMu.Unlock()
	c.finalizeCodingToolScopeSnapshot()
	log.Printf("[coding-subagent] tool scope snapshot=%s skills=%d mcp=%d", c.codingToolSnapshotID(), len(c.matchedSkills), len(c.matchedMCPTools))
}

func (c *codingSubAgentCallbacks) ensureMatchedMCPToolsSelected() {
	if c == nil {
		return
	}
	if !c.ensureCodingPlannerSnapshotAdopted() {
		return
	}
	if c.scopeBasedSelection {
		if _, authoritative, reason := c.codingScopeDynamicAdmissions("mcp"); !authoritative {
			log.Printf("[coding-subagent] MCP selection deferred reason=%s", reason)
			return
		}
	}
	c.toolScopeSelectionMu.Lock()
	defer c.toolScopeSelectionMu.Unlock()
	c.toolScopeMu.RLock()
	selected := c.matchedMCPToolsSelected
	preselected := len(c.matchedMCPTools) > 0
	c.toolScopeMu.RUnlock()
	if selected {
		c.finalizeCodingToolScopeSnapshot()
		return
	}
	if preselected {
		if c.scopeBasedSelection {
			c.toolScopeMu.RLock()
			admitted := cloneCodingScopeMCPMatches(c.matchedMCPTools)
			hostAdmission := c.hostDynamicBindingsAdmitted
			c.toolScopeMu.RUnlock()
			if !hostAdmission {
				log.Printf("[coding-subagent] MCP preselection rejected reason=host_admission_missing")
				return
			}
			admitted = c.filterCodingScopeMCP(admitted)
			if len(admitted) == 0 {
				return
			}
			c.toolScopeMu.Lock()
			c.matchedMCPTools = admitted
			c.toolScopeMu.Unlock()
		}
		c.toolScopeMu.Lock()
		c.matchedMCPToolsSelected = true
		c.toolScopeMu.Unlock()
		c.finalizeCodingToolScopeSnapshot()
		return
	}
	mcpTools := c.selectRelevantMCPToolsForTask(c.dynamicSelectionText())
	c.toolScopeMu.Lock()
	if !c.matchedMCPToolsSelected {
		c.matchedMCPTools = mcpTools
		c.matchedMCPToolsSelected = true
	}
	c.toolScopeMu.Unlock()
	c.finalizeCodingToolScopeSnapshot()
	log.Printf("[coding-subagent] tool scope snapshot=%s skills=%d mcp=%d", c.codingToolSnapshotID(), len(c.matchedSkills), len(c.matchedMCPTools))
}

func (c *codingSubAgentCallbacks) dynamicSelectionText() string {
	if c == nil {
		return ""
	}
	if c.dynamicSelectionTextBuilt {
		return c.cachedDynamicSelectionText
	}
	c.cachedDynamicSelectionText = codingSubAgentDynamicSelectionTextWithContext(c.task, c.reqCtx, c.designCtx, c.prevOutputs)
	c.dynamicSelectionTextBuilt = true
	return c.cachedDynamicSelectionText
}

func (c *codingSubAgentCallbacks) BuildTools(userText string) []map[string]interface{} {
	_ = userText
	if c.dynamicLifecycleRelaySnapshot() != nil && !codingDynamicKillSwitchClosed() {
		// E5: the first family is rendered exclusively by the bound semantic
		// holder.  Returning the legacy belt here would create a second model
		// surface even though RunLoop normally selects the bound renderer.
		return nil
	}
	// BuildTools is called both at loop initialization and immediately before
	// each actual model request. It must construct a complete replacement list
	// every time, rather than cache a rendered definition list from an earlier
	// request. Catalog metadata may eventually be cached behind a snapshot
	// revision, but definitions are model-facing authority and must reflect the
	// current host posture/registry when sent.
	horizon := c.subagent != nil && c.subagent.horizonPosture
	if horizon {
		tools := buildHorizonEpisodeTools(c.subagent.handler, c.subagent.horizonToolSurface)
		if c.task != nil && !codingTaskNeedsLocalization(c.task.Title+"\n"+c.task.Description) {
			tools = omitCodingToolDefinition(tools, reportLocalizationToolName)
		}
		c.logCacheEvent("tools", "build-horizon", "tool_count", len(tools))
		return cloneCodingSubAgentToolDefinitions(c.appendExposedGoalTool(tools))
	}
	tools := buildCodingToolDefinitionsFromRegistry(c.subagent.handler)
	tools = append(tools, buildCodeNavigationToolDefinition(), buildCodeSearchToolDefinition())
	if c.task == nil || codingTaskNeedsLocalization(c.task.Title+"\n"+c.task.Description) {
		tools = append(tools, buildReportLocalizationToolDefinition())
	}
	// Append knowledge/memory search tools (read-only) when stores are
	// available. They must land BEFORE the goal-plan/inquiry/operational
	// posture filters below: those branches return early, and the read-only
	// filters whitelist exactly these names — a question turn is precisely
	// where a stored fact is needed.
	if c.subagent.codingKB != nil {
		tools = append(tools, codingKnowledgeSearchToolDef())
	}
	if c.subagent.generalKB != nil {
		tools = append(tools, knowledgeSearchToolDef(), knowledgeImageSearchToolDef(), knowledgeSaveToolDef())
		tools = appendCodingDataOntologyTools(tools)
	}
	if c.subagent.memoryStore != nil {
		tools = append(tools, memorySearchToolDef())
	}
	tools = append(tools, buildCodingAcceptanceBriefToolDefinition())
	// The advisor belongs to the ordinary coding belt only. The goal-plan,
	// inquiry and operational filters below are allow-lists, so they drop it
	// on their own: a plan turn has its own review channel, a read-only
	// question turn has nothing to check, and a run/build turn has nothing
	// to change direction about. It also stays off until the operator turns
	// it on: the advisor spends the review slot.
	//
	// The belt is a superset: the role filter and the uncorrelated
	// compatibility filter drop the advisor later, on the request path. The
	// prompt and the execution gate read the same final answer
	// (codingAdvisorSurfaceOffers), so a surface that does not offer the
	// advisor never mentions it and never starts one.
	//
	// A turn without a task carries no requirement for the advisor to check,
	// so the belt does not carry the advisor either.
	if c.codingAdvisorOn() && c.task != nil && c.codingAdvisorDistinctModelAvailable() {
		tools = append(tools, buildCodingAdvisorToolDefinition())
	}
	// The host SSH client is decided before posture filters, together with
	// bash: every full-environment posture that may run a local command lists
	// ssh as well, because the bash guard rejects raw ssh/scp and redirects
	// to this tool. hostSSHClientOffered is the same decision the guard reads,
	// so a posture or role without it never receives a redirect to an absent
	// tool.
	if c.hostSSHClientOffered() {
		tools = append(tools, buildCodingLocalSSHToolDefinition())
	}
	if c.task != nil && taskIsGoalPlanPhase(c.task, c.reqCtx) {
		tools = filterGoalPlanPhaseTools(tools)
		tools = filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostLocal, tools)
		c.logCacheEvent("tools", "build-goal-plan", "tool_count", len(tools))
		return cloneCodingSubAgentToolDefinitions(c.appendExposedGoalTool(tools))
	}
	if c.task != nil && codingTaskLooksInquiry(c.task) {
		tools = filterCodingInquiryTools(tools)
		tools = filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostLocal, tools)
		c.logCacheEvent("tools", "build-read-only", "tool_count", len(tools))
		return cloneCodingSubAgentToolDefinitions(c.appendExposedGoalTool(tools))
	}
	if c.task != nil && codingTaskLooksOperational(c.task) {
		tools = filterCodingOperationalTools(tools)
		tools = filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostLocal, tools)
		c.logCacheEvent("tools", "build-operational", "tool_count", len(tools))
		return cloneCodingSubAgentToolDefinitions(c.appendExposedGoalTool(tools))
	}

	// Local programming agent: web research plus the host SSH client.
	// Always on for the full workbench; task wording cannot add or remove them.
	if c.subagent != nil && c.subagent.isFullEnvironment() {
		tools = append(tools, buildCodingFullEnvExtraToolDefinitions()...)
	}
	// Nested explorer/reviewer still need research helpers even without full env.
	if c.subagent != nil && !c.subagent.isFullEnvironment() && c.subagent.nestDepth > 0 {
		tools = append(tools, buildCodingFullEnvExtraToolDefinitions()...)
	}
	// Do not let task wording add network tools to a lean CodingSubAgent.
	// codingTaskNeedsLocalization and codingTaskNeedsExternalResearch remain
	// quality/evidence checks, but they are lexical diagnostics rather than a
	// capability authority. Turning words such as "unknown", "SDK", or
	// "version" directly into web_search/web_fetch definitions created a
	// second, task-text-controlled planner beside the semantic route. A
	// full-environment posture may have the reviewed static research family;
	// otherwise an indispensable research need must be surfaced as a capability
	// gap/replan, never silently added to this static belt.

	inspectionRole := c.subagent != nil && c.subagent.nestDepth > 0 &&
		(c.subagent.role == codingRoleExplorer || c.subagent.role == codingRoleReviewer)
	// Goal lifecycle stays off the ordinary coding belt. /goal continuation turns
	// set exposeGoalTool and append the tool after this surface is filtered.
	// Skills/MCP are rendered as request-local opaque aliases by
	// BuildToolsForModelRequest. Do not append generic gateway definitions
	// to the static cross-iteration surface.

	// Codex-style nested subagents (pure coding workbench root only).
	if c.subagent != nil && c.subagent.canSpawnCodingAgent() {
		tools = append(tools, buildSpawnCodingAgentToolDefinition())
	}

	// In-agent requirement breakdown + step checklist (workers only).
	// A host goal turn records progress with goal, not this checklist.
	// Leaving todo_write listed makes the model spend the turn on a stale
	// revision instead of the current goal step.
	if !inspectionRole && !taskCarriesGoalContinuation(c.task, c.reqCtx) {
		tools = append(tools, buildCodingAgentTodoToolDefinition())
	}

	// Role-based tool surface for nested explorer/reviewer agents.
	if c.subagent != nil {
		tools = filterCodingToolsForRole(tools, c.subagent)
	}
	tools = filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostLocal, tools)
	tools = c.appendExposedGoalTool(tools)
	c.logCacheEvent("tools", "build-replacement", "tool_count", len(tools))
	return cloneCodingSubAgentToolDefinitions(tools)
}

// appendExposedGoalTool adds plan/step/complete only for /goal continuation
// turns. Ordinary BuildTools callers leave exposeGoalTool false, so the
// legacy compatibility belt stays unchanged.
func (c *codingSubAgentCallbacks) appendExposedGoalTool(tools []map[string]interface{}) []map[string]interface{} {
	if c == nil || c.subagent == nil || !c.subagent.exposeGoalTool {
		return tools
	}
	return append(tools, buildCodingGoalToolDefinition())
}

func (c *codingSubAgentCallbacks) setStaticCompatibilitySurface(definitions []map[string]interface{}) uint64 {
	if c == nil {
		return 0
	}
	// Horizon definitions are already selected by a frozen host-issued episode
	// policy. The recorded set must nevertheless come from the definitions that
	// were actually rendered: adding the whole policy list here would let an
	// absent registry definition reach the host dispatcher.
	// RunLoop creates this request's epoch before it invokes the request-bound
	// renderer. Do not clear it while installing the exact definitions that the
	// same request will send: doing so turns every correctly correlated response
	// into a stale one before it can reach execution. The next real outbound
	// request advances the epoch before rendering its own replacement, which
	// invalidates the predecessor without creating an epoch-less admission gap.
	// The control-plane revision is a surface-generation fence, not a per-request
	// counter: identical name sets keep the current grant so a report accepted
	// on this turn can authorize the following turn's edit.
	revision := replaceCodingStaticCompatibilitySurface(&c.staticCompatibilitySurfaceMu, &c.staticCompatibilitySurface, &c.staticCompatibilityRevision, definitions)
	// Checklist CAS is not that fence. bind adopts a revision only while the
	// checklist has never been bound, so a later tool-name change cannot
	// retire the token the last todo_write result already showed the model.
	c.todos.bindControlPlaneRevision(revision)
	return revision
}

func (c *codingSubAgentCallbacks) recordStaticCompatibilitySurface(definitions []map[string]interface{}, revision uint64) {
	if c == nil {
		return
	}
	posture := codingTaskRequestKind(c.task)
	var identity *trustedCodingInvocationIdentity
	var prepared *codingStaticPlanPreparation
	var handler *IMMessageHandler
	userID := ""
	if c.subagent != nil {
		identity, prepared, handler = c.subagent.dynamicInvocationIdentity, codingStaticShadowPlanOf(c.subagent), c.subagent.handler
		if c.subagent.loopCtx != nil {
			userID = c.subagent.loopCtx.UserID
		}
	}
	observation := newCodingStaticCompatibilitySurfaceObservation(codingStaticCompatibilityHostLocal, revision, posture, definitions, identity, prepared)
	c.staticCompatibilitySurfaceMu.Lock()
	c.staticCompatibilityLast = observation
	c.staticCompatibilitySurfaceMu.Unlock()
	recordCodingStaticCompatibilitySurfaceObservation(handler, userID, observation)
}

func (c *codingSubAgentCallbacks) lastStaticCompatibilitySurfaceObservation() codingStaticCompatibilitySurfaceObservation {
	if c == nil {
		return codingStaticCompatibilitySurfaceObservation{}
	}
	c.staticCompatibilitySurfaceMu.RLock()
	observation := c.staticCompatibilityLast
	c.staticCompatibilitySurfaceMu.RUnlock()
	observation.RenderedToolNames = append([]string(nil), observation.RenderedToolNames...)
	observation.OmittedReasons = append([]string(nil), observation.OmittedReasons...)
	observation.UnmetReasons = append([]string(nil), observation.UnmetReasons...)
	observation.LegacyOnlyCapabilities = append([]string(nil), observation.LegacyOnlyCapabilities...)
	observation.ShadowOnlyCapabilities = append([]string(nil), observation.ShadowOnlyCapabilities...)
	return observation
}

func (c *codingSubAgentCallbacks) staticCompatibilityToolAllowed(name string) bool {
	if c == nil {
		return false
	}
	name = canonicalCodingSubAgentToolName(name)
	return c.staticCompatibilityCanonicalToolAllowed(name)
}

func (c *codingSubAgentCallbacks) staticCompatibilityCanonicalToolAllowed(name string) bool {
	if c == nil {
		return false
	}
	c.staticCompatibilitySurfaceMu.RLock()
	if c.staticCompatibilityQuarantined {
		c.staticCompatibilitySurfaceMu.RUnlock()
		return false
	}
	if c.staticCompatibilitySurface == nil {
		// Direct host-maintenance/test calls predate ModelRequest rendering. They
		// are not a model request and retain their existing guarded dispatcher;
		// RunLoop always installs a non-nil request surface before model dispatch.
		c.staticCompatibilitySurfaceMu.RUnlock()
		return true
	}
	_, allowed := c.staticCompatibilitySurface[name]
	c.staticCompatibilitySurfaceMu.RUnlock()
	return allowed
}

// beginStaticCompatibilitySurfaceEpoch creates a callback-local request fence
// at the real model-request boundary, before its renderer installs the
// complete replacement surface. It is deliberately separate from semantic
// correlation: the nonce says nothing about a provider response, transport
// connection, replay, or durable authority.
func (c *codingSubAgentCallbacks) beginStaticCompatibilitySurfaceEpoch() string {
	if c == nil {
		return ""
	}
	nonce := codingDynamicSurfaceNonce()
	if nonce == "random_unavailable" {
		return ""
	}
	epoch := "coding-static:" + nonce
	c.staticCompatibilitySurfaceMu.Lock()
	defer c.staticCompatibilitySurfaceMu.Unlock()
	// RunLoop deliberately advances the successor epoch before it calls the
	// renderer, including the first request where no previous surface exists.
	// Requiring a pre-render surface here silently returned an empty epoch for
	// that first request and weakened the exact request→response fence. A
	// quarantined compatibility belt remains terminal and must not issue one.
	if c.staticCompatibilityQuarantined {
		return ""
	}
	c.staticCompatibilityEpoch = epoch
	return epoch
}

// staticCompatibilityExecutionEpochAllowed is defense-in-depth for the
// context-aware model callback. Empty contexts retain the guarded direct-host
// compatibility path; real RunLoop model dispatch always carries the epoch
// returned by BeginToolSurfaceEpoch. This is not a durable response bind.
func (c *codingSubAgentCallbacks) staticCompatibilityExecutionEpochAllowed(epoch string) bool {
	if c == nil {
		return false
	}
	epoch = strings.TrimSpace(epoch)
	if epoch == "" {
		return true
	}
	c.staticCompatibilitySurfaceMu.RLock()
	allowed := !c.staticCompatibilityQuarantined && c.staticCompatibilityEpoch != "" && epoch == c.staticCompatibilityEpoch
	c.staticCompatibilitySurfaceMu.RUnlock()
	return allowed
}

func (c *codingSubAgentCallbacks) staticCompatibilitySurfaceQuarantined() bool {
	if c == nil {
		return true
	}
	c.staticCompatibilitySurfaceMu.RLock()
	quarantined := c.staticCompatibilityQuarantined
	c.staticCompatibilitySurfaceMu.RUnlock()
	return quarantined
}

func (c *codingSubAgentCallbacks) quarantineStaticCompatibilitySurface() {
	if c == nil {
		return
	}
	// The operation is idempotent because transport code may report a terminal
	// error and a caller may subsequently observe cancellation of the same
	// attempt. Never recreate a request surface from this callback afterwards.
	// Emptying the name set is a real surface replacement, so leftover
	// localization evidence cannot authorize an edit if a later path forgets
	// the quarantine admission check.
	revision := quarantineCodingStaticCompatibilitySurface(&c.staticCompatibilitySurfaceMu, &c.staticCompatibilityQuarantined, &c.staticCompatibilityEpoch, &c.staticCompatibilityRevision, &c.staticCompatibilitySurface)
	c.todos.retireControlPlaneForQuarantine(revision)
}

func filterCodingToolsForRole(tools []map[string]interface{}, sa *CodingSubAgent) []map[string]interface{} {
	if sa == nil || len(tools) == 0 {
		return tools
	}
	role := sa.role
	if role == "" || role == codingRoleWorker {
		if sa.canSpawnCodingAgent() {
			return tools
		}
		out := make([]map[string]interface{}, 0, len(tools))
		for _, t := range tools {
			fn, _ := t["function"].(map[string]interface{})
			name, _ := fn["name"].(string)
			if name == codingSubAgentSpawnToolName {
				continue
			}
			out = append(out, t)
		}
		return out
	}
	filtered := (codingagent.ToolPolicy{Role: role, Allowed: codingSubAgentSpawnRoleTools[role], Normalize: canonicalCodingSubAgentToolName}).FilterToolDefinitions(tools)
	return narrowCodingOCROutputPathForReadOnly(filtered)
}

func filterToolsByHorizonSurface(tools []map[string]interface{}, surface []string) []map[string]interface{} {
	if len(tools) == 0 {
		return tools
	}
	out := make([]map[string]interface{}, 0, len(tools))
	seen := map[string]bool{}
	for _, t := range tools {
		fn, _ := t["function"].(map[string]interface{})
		name, _ := fn["name"].(string)
		name = canonicalCodingSubAgentToolName(name)
		if name == "" || seen[name] || !longhorizon.ToolAllowed(surface, name) {
			continue
		}
		seen[name] = true
		out = append(out, t)
	}
	return out
}

func buildHorizonEpisodeTools(handler *IMMessageHandler, surface []string) []map[string]interface{} {
	if len(surface) == 0 {
		return nil
	}
	needCoding := false
	for _, name := range surface {
		n := canonicalCodingSubAgentToolName(longhorizon.NormalizeToolName(name))
		if codingSubAgentToolNames[n] || n == codeNavigationToolName || n == codeSearchToolName || n == reportLocalizationToolName || n == codingAgentTodoToolName {
			needCoding = true
			break
		}
	}
	var tools []map[string]interface{}
	if needCoding {
		tools = buildCodingToolDefinitionsFromRegistry(handler)
		tools = append(tools, buildCodeNavigationToolDefinition(), buildCodeSearchToolDefinition(), buildReportLocalizationToolDefinition(), buildCodingAgentTodoToolDefinition())
	}
	tools = append(tools, horizonHostToolDefs(handler, surface)...)
	return filterToolsByHorizonSurface(tools, surface)
}

func horizonHostToolDefs(handler *IMMessageHandler, surface []string) []map[string]interface{} {
	if handler == nil || handler.registry == nil || len(surface) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(surface))
	seen := map[string]bool{}
	for _, name := range surface {
		name = longhorizon.NormalizeToolName(name)
		if name == "" || seen[name] || codingSubAgentToolNames[name] {
			continue
		}
		registered, ok := handler.registry.Get(name)
		if !ok || registered == nil {
			continue
		}
		seen[name] = true
		def := *registered
		if strings.TrimSpace(def.Description) == "" {
			def.Description = horizonFallbackHostToolDescription(name)
		}
		out = append(out, registeredToolToDef(def))
	}
	return out
}

func cloneCodingSubAgentToolDefinitions(tools []map[string]interface{}) []map[string]interface{} {
	if len(tools) == 0 {
		return nil
	}
	out := make([]map[string]interface{}, len(tools))
	for i, tool := range tools {
		out[i] = agent.CloneToolDefinitionMap(tool)
	}
	return out
}

func omitCodingToolDefinition(tools []map[string]interface{}, name string) []map[string]interface{} {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || len(tools) == 0 {
		return tools
	}
	out := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		got, _ := fn["name"].(string)
		if strings.ToLower(strings.TrimSpace(got)) == name {
			continue
		}
		out = append(out, tool)
	}
	return out
}

func (c *codingSubAgentCallbacks) logCacheEvent(cacheName, event string, kv ...interface{}) {
	if os.Getenv("MACLAW_DEBUG_CODING_SUBAGENT_CACHE") != "1" {
		return
	}
	taskIndex := 0
	skillCount := 0
	mcpToolCount := 0
	if c != nil && c.task != nil {
		taskIndex = c.task.Index
	}
	if c != nil {
		skillCount = len(c.matchedSkills)
		mcpToolCount = len(c.matchedMCPTools)
	}
	parts := []string{
		fmt.Sprintf("cache=%s", cacheName),
		fmt.Sprintf("event=%s", event),
		fmt.Sprintf("task_index=%d", taskIndex),
		fmt.Sprintf("skills=%d", skillCount),
		fmt.Sprintf("mcp_tools=%d", mcpToolCount),
	}
	for i := 0; i+1 < len(kv); i += 2 {
		parts = append(parts, fmt.Sprintf("%v=%v", kv[i], kv[i+1]))
	}
	log.Printf("[coding-subagent-cache] %s", strings.Join(parts, " "))
}

func (c *codingSubAgentCallbacks) LoadSessionFacts() *agent.SessionFactOverlay {
	if c == nil || c.subagent == nil {
		return nil
	}
	if c.subagent.loopCtx != nil && c.subagent.loopCtx.SessionFacts != nil {
		return agent.CloneSessionFactOverlay(c.subagent.loopCtx.SessionFacts)
	}
	return agent.CloneSessionFactOverlay(c.subagent.sessionFacts)
}

func (c *codingSubAgentCallbacks) SaveSessionFacts(overlay *agent.SessionFactOverlay) {
	if c == nil || c.subagent == nil {
		return
	}
	cloned := agent.CloneSessionFactOverlay(overlay)
	c.subagent.sessionFacts = cloned
	if c.subagent.loopCtx != nil {
		c.subagent.loopCtx.SessionFacts = agent.CloneSessionFactOverlay(cloned)
	}
	if c.subagent.handler != nil {
		owner := ""
		if c.subagent.loopCtx != nil {
			owner = strings.TrimSpace(c.subagent.loopCtx.UserID)
		}
		c.subagent.handler.storeSessionFacts(owner, cloned)
	}
}

func (c *codingSubAgentCallbacks) OnVerifiedSessionFact(fact agent.SessionFact) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return
	}
	owner := ""
	if c.subagent.loopCtx != nil {
		owner = strings.TrimSpace(c.subagent.loopCtx.UserID)
	}
	c.subagent.handler.syncVerifiedFactToStores(owner, fact)
}

func (c *codingSubAgentCallbacks) LoadMemoryRetractions() *agent.MemoryRetraction {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return nil
	}
	return c.subagent.handler.LoadMemoryRetractions()
}

func (c *codingSubAgentCallbacks) ExecuteTool(name, argsJSON string) string {
	return c.ExecuteToolStructured(name, argsJSON).Result
}

// UsageTracker implements agent.UsageTrackerProvider so coding SubAgent
// executions feed real tool outcomes into the shared usage tracker, closing
// the routing quality loop for the coding surface.
func (c *codingSubAgentCallbacks) UsageTracker() *tool.UsageTracker {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return nil
	}
	return c.subagent.handler.UsageTracker()
}

func (c *codingSubAgentCallbacks) ExecuteToolStructured(name, argsJSON string) agent.ToolExecutionResult {
	// This epoch-less entry is retained for host-owned maintenance, post-loop
	// verification, and compatibility tests. RunLoop model dispatch must use
	// ExecuteToolCallWithContext, which admits the exact request surface epoch
	// before it reaches executeToolStructuredCanonical. Reject legacy dynamic
	// gateways before generic argument validation so no diagnostic or future
	// normalization path can revive their selector semantics outside the durable
	// coordinator.
	if isLegacyCodingDynamicGateway(name) {
		return rejectedCodingDynamicModelGateway()
	}
	// Once the semantic holder is attached, the first-family compatibility
	// names are stale model payloads.  Keep the epoch-less host maintenance
	// path available when no holder exists, but never let a bound request fall
	// through to the legacy name dispatcher.
	if c.dynamicLifecycleRelaySnapshot() != nil && isCodingDynamicFirstFamilyLegacyName(name) {
		return rejectedCodingDynamicModelGateway()
	}
	if !c.staticCompatibilityCanonicalToolAllowed(name) {
		return rejectedCodingStaticCompatibilityTool(name)
	}
	return c.executeToolStructuredCanonical(name, argsJSON)
}

// executeToolStructuredCanonical is shared by the direct structured callback
// and the context-aware model callback after the exact rendered-name fence.
// It preserves legacy name canonicalization inside executeToolWithOutcome only
// after the model-visible transport key has been admitted.
func (c *codingSubAgentCallbacks) executeToolStructuredCanonical(name, argsJSON string) agent.ToolExecutionResult {
	if name == "" {
		return rejectedCodingStaticCompatibilityTool(name)
	}
	if strings.EqualFold(strings.TrimSpace(name), "read_tool_result") {
		var handler *IMMessageHandler
		if c != nil && c.subagent != nil {
			handler = c.subagent.handler
		}
		return codingReadToolResultExecution(handler, argsJSON)
	}
	horizon := c != nil && c.subagent != nil && c.subagent.horizonPosture
	if !horizon && c != nil && codingTaskLooksInquiry(c.task) && !isCodingInquiryTool(name) {
		return agent.ToolExecutionResult{Result: fmt.Sprintf("tool %s is unavailable for a read-only repository inquiry", name), Outcome: agent.ToolExecutionOutcomeError}
	}
	if !horizon && c != nil && codingTaskLooksOperational(c.task) && !isCodingOperationalTool(name) {
		return agent.ToolExecutionResult{Result: fmt.Sprintf("tool %s is unavailable for a run/build/demo request", name), Outcome: agent.ToolExecutionOutcomeError}
	}
	result := c.executeToolWithOutcome(name, argsJSON)
	c.codingAdvisorRecordToolOutcomeAndNudge(name, &result)
	outcome := agent.ToolExecutionOutcomeOK
	switch result.Outcome {
	case codingToolOutcomeTimeout:
		outcome = agent.ToolExecutionOutcomeTimeout
	case codingToolOutcomeSuccess:
		outcome = agent.ToolExecutionOutcomeOK
	default:
		outcome = agent.ToolExecutionOutcomeError
	}

	return agent.ToolExecutionResult{Result: result.Text, Outcome: outcome, EndsGoalTurn: result.EndsGoalTurn}
}

func (c *codingSubAgentCallbacks) RepairStoredToolCallArguments(argsJSON string) (string, string, bool) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return "", "", false
	}
	sessionKey := c.subagent.handler.currentRuntimeOrLegacyPolicyOwnerID()
	return toolresult.RecoverProjectedArgumentHandle(argsJSON, sessionKey, "")
}

func (c *codingSubAgentCallbacks) ToolCallArgumentNote(callID string) string {
	if c == nil {
		return ""
	}
	return c.argumentSpills.get(callID)
}

func (c *codingSubAgentCallbacks) ProjectToolCallArguments(conversation []interface{}, history []agent.ConversationEntry, call llm.ToolCall) ([]interface{}, []agent.ConversationEntry) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return conversation, history
	}
	handler := c.subagent.handler
	var note string
	conversation, history, note = handler.projectOversizedToolCallArguments(conversation, history, call, handler.currentRuntimeOrLegacyPolicyOwnerID(), "", call.ID, nil)
	c.argumentSpills.remember(call.ID, note)
	noteSpilledCodingToolResult(&c.spilledToolResultReader, note)
	return conversation, history
}

// ProjectToolResult implements agent.ToolResultProjector. RunLoop calls it only
// after hooks and diagnostics have observed the complete execution result.
func (c *codingSubAgentCallbacks) ProjectToolResult(name string, result agent.ToolExecutionResult) string {
	if result.Outcome != agent.ToolExecutionOutcomeOK {
		return result.Result
	}
	toolName := canonicalCodingSubAgentToolName(name)
	// Paginated readers (read_file, read_document, office, read_tool_result,
	// web_fetch, knowledge_search) have their own paging/windowing contracts
	// registered in agent.ToolResultBudgetClassFor. Project them with the
	// shared context-aware budget (matching remoteCodingCallbacks) instead of
	// the 4 KiB generic cap, which otherwise slices a 200-line read_file down
	// to ~43 lines (multiplying round-trips and triggering compaction-amnesia
	// loops) and re-spills read_tool_result pages back into another handle.
	// Codegraph JSON surveys returned through read_file keep the dedicated
	// codegraph projector below.
	if !codegraphToolResult(result.Result) {
		switch agent.ToolResultBudgetClassFor(toolName) {
		case agent.ToolResultBudgetDocument,
			agent.ToolResultBudgetToolResultRead,
			agent.ToolResultBudgetWebFetch,
			agent.ToolResultBudgetKnowledgeRead:
			sessionKey := ""
			if c != nil && c.subagent != nil && c.subagent.handler != nil {
				sessionKey = c.subagent.handler.currentRuntimeOrLegacyPolicyOwnerID()
			}
			contextTokens := 0
			if c != nil && c.subagent != nil {
				contextTokens = c.subagent.cfg.EffectiveContextTokens()
			}
			proj, err := agent.ProjectToolResultWithContext(toolName, sessionKey, result.Result, contextTokens)
			if err == nil || proj.Preview != "" {
				if c != nil {
					noteSpilledCodingToolResult(&c.spilledToolResultReader, proj.Preview)
				}
				return proj.Preview
			}
		}
	}
	if toolName == "computer_observe" {
		// Horizon GUI has no read_tool_result. Keep eN refs in the preview;
		// FoldComputerUseObserves fingerprints older observes.
		return agent.PreviewToolResultForTool(toolName, result.Result)
	}
	preview := truncateToolResultForSubAgent(toolName, result.Result)
	limit := codegraphProjectionLimit(toolName, result.Result)
	// A directory listing that already names explored files keeps that
	// sentence. The shared preview keeps a tail of the listing and can cut
	// the sentence off the end.
	if toolName == "list_directory" {
		if kept := codegraphListPreview(preview, limit); kept != "" {
			preview = kept
		}
	}
	// Leave room for the spill footer. A preview at the full limit is rebuilt
	// as a JSON key sketch, which drops the source.
	if limit > maxToolResultLen && len(result.Result) > limit-1024 {
		if shrunk := codegraphResultPreview(result.Result, limit-1024); shrunk != "" {
			preview = shrunk
		}
	}
	sessionKey := ""
	if c != nil && c.subagent != nil && c.subagent.handler != nil {
		sessionKey = c.subagent.handler.currentRuntimeOrLegacyPolicyOwnerID()
	}
	projected := projectToolResultHandle(toolName, sessionKey, result.Result, preview, limit)
	if c != nil {
		noteSpilledCodingToolResult(&c.spilledToolResultReader, projected)
	}
	return projected
}

func (c *codingSubAgentCallbacks) executeHorizonHostTool(name, argsJSON string) codingToolExecutionResult {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return codingToolExecutionResult{Text: "horizon host tools unavailable", Outcome: codingToolOutcomeFailed}
	}
	ctx, cancel := c.toolContext()
	defer cancel()
	ctx = withHorizonHostExecution(ctx)
	owner := ""
	role := ""
	policyUser := ""
	if loop := c.subagent.loopCtx; loop != nil {
		role = loop.HorizonRole
		owner = strings.TrimSpace(loop.ComputerUseOwner)
		if owner == "" {
			owner = computerUseOwnerFromLoop(loop, loop.UserID)
		}
		policyUser = strings.TrimSpace(loop.UserID)
		if policyUser == "" {
			policyUser = owner
		}
	}
	if owner != "" && (role == longhorizon.RoleGUIExecutor || strings.HasPrefix(name, "computer_")) {
		setComputerUseOwner(owner)
		pushComputerUseCallOwner(owner)
		defer popComputerUseCallOwner()
	}
	beforeBrowserIDs := map[string]bool{}
	if name == "browser_session_start" {
		beforeBrowserIDs = horizonBrowserSessionIDsForOwner(policyUser)
	}
	result := c.subagent.handler.executeToolDetailedWithRuntimeContext(ctx, policyUser, policyUser != "", "", name, argsJSON, "", nil)
	if name == "browser_session_start" {
		if id := parseHorizonBrowserSessionID(result.Text); id != "" {
			if sess := c.subagent.handler.loadHorizonSessionOrRunning(policyUser); sess != nil {
				sess.rememberBrowserSession(id, !beforeBrowserIDs[id])
			}
		}
	}
	outcome := codingToolOutcomeSuccess
	if result.IsFailure() {
		outcome = codingToolOutcomeFailed
	}
	return codingToolExecutionResult{Text: result.Text, Outcome: outcome}
}

func (c *codingSubAgentCallbacks) executeToolWithOutcome(name, argsJSON string) (toolResult codingToolExecutionResult) {
	name, argsJSON = rewriteOpenCodeReadToolCall(name, argsJSON)
	name = canonicalCodingSubAgentToolName(name)
	if c != nil && c.subagent != nil && c.subagent.horizonPosture {
		if !longhorizon.ToolAllowed(c.subagent.horizonToolSurface, name) {
			return codingToolExecutionResult{
				Text:    fmt.Sprintf("tool %s is not in the frozen Horizon tool surface", name),
				Outcome: codingToolOutcomeBlocked,
			}
		}
	}
	dynamicToolInitialCount := -1
	if c != nil && codingSubAgentDynamicToolNames[name] {
		dynamicToolInitialCount = c.dynamicToolResultCount()
	}
	if c.ShouldStop() {
		toolResult = codingToolExecutionResult{Text: "coding subagent cancelled before tool execution", Outcome: codingToolOutcomeFailed}
		logCodingSubAgentOperationFailure(c, name, argsJSON, toolResult, 0)
		return toolResult
	}
	toolStartedAt := time.Now()
	c.emitToolStartedEvent(name, argsJSON)
	defer func() {
		duration := time.Since(toolStartedAt)
		c.emitToolFinishedEventWithExecutionResult(name, argsJSON, toolResult, duration)
		if toolResult.Outcome != codingToolOutcomeSuccess {
			logCodingSubAgentOperationFailure(c, name, argsJSON, toolResult, duration)
			if !toolResult.SkipRejectedDynamicToolRecord {
				c.trackRejectedDynamicToolResult(name, argsJSON, toolResult.Text, dynamicToolInitialCount)
			}
		}
	}()

	if !codingSubAgentToolNames[name] && !codingSubAgentDynamicToolNames[name] {
		if c != nil && c.subagent != nil && c.subagent.horizonPosture && longhorizon.ToolAllowed(c.subagent.horizonToolSurface, name) {
			return c.executeHorizonHostTool(name, argsJSON)
		}
		return codingToolExecutionResult{Text: fmt.Sprintf("unknown tool: %s (coding SubAgent supports %v)", name, codingSubAgentToolNameList()), Outcome: codingToolOutcomeFailed}
	}

	if result, rejected := rejectInvalidCodingSubAgentToolArguments(name, argsJSON); rejected {
		return result
	}
	argsJSON = normalizeCodingSubAgentToolArgumentsForTool(name, argsJSON)

	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return invalidCodingSubAgentToolArgumentsResult(name, argsJSON, err)
	}
	if result, rejected := rejectInvalidCodingSubAgentToolArgumentTypes(name, args); rejected {
		return result
	}

	if c == nil || c.subagent == nil {
		return codingToolExecutionResult{Text: "coding subagent is unavailable", Outcome: codingToolOutcomeFailed}
	}
	// Nested role policy (explorer/reviewer) is enforced at execution time too,
	// including write-capable argument variants of otherwise observational tools.
	if allowed, reason := c.subagent.toolCallAllowedForRole(name, args); !allowed {
		return codingToolExecutionResult{
			Text:    reason,
			Outcome: codingToolOutcomeBlocked,
		}
	}

	h := c.subagent.handler
	switch name {
	case "Glob":
		searchArgs := c.withDefaultProjectPath(args)
		if p, _ := searchArgs["path"].(string); p != "" {
			if err := repoMaintRejectOutside(h, c.subagent.taskPermissionOwnerID(), p); err != nil {
				return codingToolExecutionResult{Text: c.rejectToolCall("Glob", searchArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
			}
			if reply := c.requireProjectReadScope(p, "Glob"); reply.rejected() {
				return c.rejectProjectScope("Glob", searchArgs, reply)
			}
		}
		ctx, cancel := c.toolContext()
		defer cancel()
		result := agent.ToolGlobDetailedCtx(ctx, searchArgs)
		c.trackSearchResult("Glob", searchArgs, result.Text, searchOutcomeCountsAsExploration(result.Outcome))
		return codingToolExecutionResult{Text: result.Text, Outcome: codingOutcomeFromSearchOutcome(result.Outcome)}
	case "ripgrep":
		searchArgs := c.withDefaultProjectPath(args)
		if p, _ := searchArgs["path"].(string); p != "" {
			if err := repoMaintRejectOutside(h, c.subagent.taskPermissionOwnerID(), p); err != nil {
				return codingToolExecutionResult{Text: c.rejectToolCall("ripgrep", searchArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
			}
			if reply := c.requireProjectReadScope(p, "ripgrep"); reply.rejected() {
				return c.rejectProjectScope("ripgrep", searchArgs, reply)
			}
		}
		ctx, cancel := c.toolContext()
		defer cancel()
		// This call asked for content matches. codegraph node returns one
		// definition and does not list the other occurrences, so it cannot
		// stand in for the search. Substituting it and then saying not to
		// repeat the search drops the call sites.
		result := agent.ToolRipgrepDetailedCtx(ctx, searchArgs)
		c.trackSearchResult("ripgrep", searchArgs, result.Text, searchOutcomeCountsAsExploration(result.Outcome))
		out := codingToolExecutionResult{Text: result.Text, Outcome: codingOutcomeFromSearchOutcome(result.Outcome)}
		if out.Outcome == codingToolOutcomeSuccess {
			out.Text = c.appendCodegraphSearchHint(result.Text)
		}
		return out
	case "read_file":
		if h == nil {
			return codingToolExecutionResult{Text: c.rejectToolCall("read_file", args, "coding subagent host tool handler is unavailable"), Outcome: codingToolOutcomeBlocked}
		}
		fileArgs := c.withProjectRelativePath(args, false)
		if p, _ := fileArgs["path"].(string); p != "" {
			if err := repoMaintRejectOutside(h, c.subagent.taskPermissionOwnerID(), p); err != nil {
				return codingToolExecutionResult{Text: c.rejectToolCall("read_file", fileArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
			}
			if reply := c.requireProjectReadScope(p, "read_file"); reply.rejected() {
				return c.rejectProjectScope("read_file", fileArgs, reply)
			}
			if strings.EqualFold(filepath.Ext(p), ".pptx") {
				abs := codingVisualPreviewAbs(p, c.projectPath())
				info, statErr := os.Stat(abs)
				if abs != "" && statErr == nil && !info.IsDir() {
					start := 1
					if n, ok := codingSubAgentArgumentIntegerValue(fileArgs["start_line"]); ok && n >= 1 {
						start = int(n)
					}
					c.noteCodingVisualPreviewPage(p, start-1)
					return codingToolExecutionResult{Text: "正在查看这份幻灯片。", Outcome: codingToolOutcomeSuccess}
				}
			}
		}
		// No position: this is a survey of an indexed file, answered by
		// code_navigation. lines only caps that survey. start_line and offset
		// name a window the index does not store, so those calls read the file.
		if redirected, ok := c.codegraphReadInstead(fileArgs); ok {
			if p, _ := fileArgs["path"].(string); p != "" {
				if redirected.Outcome == codingToolOutcomeSuccess {
					c.noteWaveFileRead(p)
				}
				c.emitReadFilePreview(p)
			}
			return redirected
		}
		result := executeCodingReadFile(fileArgs)
		if p, _ := fileArgs["path"].(string); p != "" && result.Outcome == codingToolOutcomeSuccess {
			c.noteWaveFileRead(p)
			// A window of an indexed file is the bytes at that position. The
			// symbol body from code_navigation node is what unlocks the edit.
			if !c.lineWindowSkipsEditSnapshot(fileArgs, p) {
				c.trackReadFile(p)
				c.noteObservedFileSymbols(p, result.ObservedSource)
			}
			// Emit code:file_update so the code preview panel shows the file being read.
			c.emitReadFilePreview(p)
		}
		return result
	case "write_file":
		if h == nil {
			return codingToolExecutionResult{Text: c.rejectToolCall("write_file", args, "coding subagent host tool handler is unavailable"), Outcome: codingToolOutcomeBlocked}
		}
		fileArgs := c.withProjectRelativePath(args, false)
		if p, _ := fileArgs["path"].(string); p != "" {
			if err := repoMaintRejectOutside(h, c.subagent.taskPermissionOwnerID(), p); err != nil {
				return codingToolExecutionResult{Text: c.rejectToolCall("write_file", fileArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
			}
			if msg := c.requireLocalizationBeforeExistingBugEdit(p, !codingFileExists(p)); msg != "" {
				return codingToolExecutionResult{Text: c.rejectToolCall("write_file", fileArgs, msg), Outcome: codingToolOutcomeBlocked}
			}
			if reply := c.requireProjectWriteScope(p); reply.rejected() {
				return c.rejectProjectScope("write_file", fileArgs, reply)
			}
			created := !codingFileExists(p)
			if msg := c.requireReadBeforeWriteExisting(p, fileArgs); msg != "" {
				return codingToolExecutionResult{Text: c.rejectToolCall("write_file", fileArgs, msg), Outcome: codingToolOutcomeBlocked}
			}
			result := executeCodingWriteFile(fileArgs)
			if result.Outcome == codingToolOutcomeSuccess {
				c.trackFile(p)
				if created {
					c.trackCreatedFile(p)
				}
				// refreshFileSnapshot also sets filesRead[key]=true, which allows
				// subsequent write_file to the same file without read_file first.
				c.refreshFileSnapshot(p)
				// Surface successful file changes immediately. Waiting until the whole
				// subagent task completes leaves the source preview blank while the
				// agent is still running its remaining checks.
				emitCodeFilePreviewForPath(h.app, c.codeSessionID(), c.projectPath(), c.previewRouteProjectPath(), p, created, true)
				c.noteCodingVisualPreview(p)
			}
			return result
		}
		return executeCodingWriteFile(fileArgs)
	case "edit_file":
		if h == nil {
			return codingToolExecutionResult{Text: c.rejectToolCall("edit_file", args, "coding subagent host tool handler is unavailable"), Outcome: codingToolOutcomeBlocked}
		}
		fileArgs := c.withProjectRelativePath(args, false)
		if p, _ := fileArgs["path"].(string); p != "" {
			if err := repoMaintRejectOutside(h, c.subagent.taskPermissionOwnerID(), p); err != nil {
				return codingToolExecutionResult{Text: c.rejectToolCall("edit_file", fileArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
			}
			if msg := c.requireLocalizationBeforeExistingBugEdit(p, false); msg != "" {
				return codingToolExecutionResult{Text: c.rejectToolCall("edit_file", fileArgs, msg), Outcome: codingToolOutcomeBlocked}
			}
			if reply := c.requireProjectWriteScope(p); reply.rejected() {
				return c.rejectProjectScope("edit_file", fileArgs, reply)
			}
			if msg := c.requireReadBeforeModify(p, "edit_file"); msg != "" {
				return codingToolExecutionResult{Text: c.rejectToolCall("edit_file", fileArgs, msg), Outcome: codingToolOutcomeBlocked}
			}
			result := executeCodingEditFile(fileArgs)
			if result.Outcome == codingToolOutcomeSuccess {
				c.trackFile(p)
				c.refreshFileSnapshot(p)
				emitCodeFilePreviewForPath(h.app, c.codeSessionID(), c.projectPath(), c.previewRouteProjectPath(), p, false, true)
				c.noteCodingVisualPreview(p)
			}
			return result
		}
		return executeCodingEditFile(fileArgs)
	case "edit_lines":
		if h == nil {
			return codingToolExecutionResult{Text: c.rejectToolCall("edit_lines", args, "coding subagent host tool handler is unavailable"), Outcome: codingToolOutcomeBlocked}
		}
		fileArgs := c.withProjectRelativePath(args, false)
		if p, _ := fileArgs["path"].(string); p != "" {
			if err := repoMaintRejectOutside(h, c.subagent.taskPermissionOwnerID(), p); err != nil {
				return codingToolExecutionResult{Text: c.rejectToolCall("edit_lines", fileArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
			}
			if msg := c.requireLocalizationBeforeExistingBugEdit(p, false); msg != "" {
				return codingToolExecutionResult{Text: c.rejectToolCall("edit_lines", fileArgs, msg), Outcome: codingToolOutcomeBlocked}
			}
			if reply := c.requireProjectWriteScope(p); reply.rejected() {
				return c.rejectProjectScope("edit_lines", fileArgs, reply)
			}
			if msg := c.requireReadBeforeModify(p, "edit_lines"); msg != "" {
				return codingToolExecutionResult{Text: c.rejectToolCall("edit_lines", fileArgs, msg), Outcome: codingToolOutcomeBlocked}
			}
			result := executeCodingEditLines(fileArgs)
			if result.Outcome == codingToolOutcomeSuccess {
				c.trackFile(p)
				c.refreshFileSnapshot(p)
				emitCodeFilePreviewForPath(h.app, c.codeSessionID(), c.projectPath(), c.previewRouteProjectPath(), p, false, true)
				c.noteCodingVisualPreview(p)
			}
			return result
		}
		return executeCodingEditLines(fileArgs)
	case "bash":
		bashArgs := c.withDefaultWorkingDir(args)
		if command, _ := bashArgs["command"].(string); command != "" {
			// Keep the model-visible request intact, but normalize the executable
			// command before both policy checks and execution. This makes Windows
			// compile→run semantics fail-closed instead of relying on a later
			// transport-only rewrite that the quality audit cannot see.
			bashArgs["command"] = normalizeSubAgentVerificationCommandForExecution(command)
		}
		// The bound checkout is the only writable surface. A command that still
		// names the shared tree after the rewrite must not start a shell.
		if msg := c.parallelCheckoutCommandRejection(stringVal(bashArgs, "command"), stringVal(bashArgs, "working_dir")); msg != "" {
			c.trackCommandResult(bashArgs, msg, false)
			return codingToolExecutionResult{Text: c.rejectToolCall("bash", bashArgs, msg), Outcome: codingToolOutcomeBlocked}
		}
		// Maint jobs reject a cwd or absolute argument outside the ghost
		// before any shell starts. Project-scope checks do not see those arguments.
		if err := repoMaintRejectShell(h, c.subagent.taskPermissionOwnerID(), stringVal(bashArgs, "working_dir"), stringVal(bashArgs, "command")); err != nil {
			c.trackCommandResult(bashArgs, err.Error(), false)
			return codingToolExecutionResult{Text: c.rejectToolCall("bash", bashArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
		}
		if command, _ := bashArgs["command"].(string); command != "" {
			workingDir, _ := bashArgs["working_dir"].(string)
			if msg := c.guardCodingShellCommand(command, workingDir); msg != "" {
				// A routing redirect did not run. A failed-command record would
				// make the command summary treat "use the ssh tool" as a failed run.
				if !tool.IsRawSSHCommandRejection(msg) {
					c.trackCommandResult(bashArgs, msg, false)
				}
				return codingToolExecutionResult{Text: c.rejectToolCall("bash", bashArgs, msg), Outcome: codingToolOutcomeBlocked}
			}
		}
		if wd, _ := bashArgs["working_dir"].(string); wd != "" {
			if reply := c.requireProjectWorkingDirScope(wd); reply.rejected() {
				c.trackCommandResult(bashArgs, reply.String(), false)
				return c.rejectProjectScope("bash", bashArgs, reply)
			}
		}
		// Avoid raw bash heartbeat rows in chat; tool_started/tool_finished events
		// already keep the AI assistant panel updated while the command runs.
		c.ensureWaveGitBaseline()
		ctx, cancel := c.toolContext()
		defer cancel()
		commandResult := executeCodingBashWithContext(ctx, bashArgs, nil)
		command, _ := bashArgs["command"].(string)
		expectNonZero := boolVal(bashArgs, "expect_nonzero")
		toolResult := commandResult.toolResultForArgs(command, expectNonZero)
		succeeded := toolResult.Outcome == codingToolOutcomeSuccess
		c.trackCommandResult(bashArgs, toolResult.Text, succeeded)
		if succeeded && !expectNonZero && codingCommandLooksLikeTextSearch(command) {
			toolResult.Text = c.appendCodegraphSearchHint(toolResult.Text)
		}
		return toolResult
	case "list_directory":
		listArgs := c.withProjectRelativePath(args, true)
		if p, _ := listArgs["path"].(string); p != "" {
			if err := repoMaintRejectOutside(h, c.subagent.taskPermissionOwnerID(), p); err != nil {
				return codingToolExecutionResult{Text: c.rejectToolCall("list_directory", listArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
			}
			if reply := c.requireProjectReadScope(p, "list_directory"); reply.rejected() {
				return c.rejectProjectScope("list_directory", listArgs, reply)
			}
		}
		result := executeCodingListDirectory(listArgs)
		if result.Outcome == codingToolOutcomeSuccess {
			if p, _ := listArgs["path"].(string); p != "" {
				if steer := c.codegraphListSteer(p); steer != "" {
					result.Text += steer
				}
			}
		}
		c.trackSearchResult("list_directory", listArgs, result.Text, result.Outcome == codingToolOutcomeSuccess)
		return result
	case "git_diff":
		diffArgs := c.withProjectRelativePath(args, true)
		if p, _ := diffArgs["path"].(string); p != "" {
			if err := repoMaintRejectOutside(h, c.subagent.taskPermissionOwnerID(), p); err != nil {
				return codingToolExecutionResult{Text: c.rejectToolCall("git_diff", diffArgs, err.Error()), Outcome: codingToolOutcomeBlocked}
			}
			if reply := c.requireProjectDiffScope(p); reply.rejected() {
				return c.rejectProjectScope("git_diff", diffArgs, reply)
			}
		}
		result := c.toolGitDiffResult(diffArgs)
		if result.Outcome == codingToolOutcomeSuccess {
			c.trackGitDiff(result.Text)
		}
		return result
	case "ocr_recognize":
		return c.executeCodingOCRRecognize(args)
	case codeSearchToolName:
		return c.executeLocalCodeSearch(args, argsJSON)
	case codeNavigationToolName:
		result := c.executeLocalCodeNavigation(args)
		if result.Outcome == codingToolOutcomeSuccess {
			c.trackSearchResult(codeNavigationToolName, args, result.Text, true)
		}
		return result
	case reportLocalizationToolName:
		return c.executeReportLocalization(args)
	case "data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask":
		var store *knowledge.SQLiteStore
		projectPath, ownerID := "", ""
		if c != nil && c.subagent != nil {
			store = c.subagent.generalKB
			projectPath = c.subagent.projectPath
			ownerID = c.subagent.taskPermissionOwnerID()
		}
		text := codingDataOntologyResult(store, projectPath, ownerID, name, argsJSON)
		return codingToolExecutionResult{Text: text, Outcome: codingToolOutcomeSuccess}
	case "coding_knowledge_search":
		return c.executeCodingKnowledgeSearch(argsJSON)
	case "knowledge_search":
		return c.executeKnowledgeSearch(argsJSON)
	case "knowledge_image_search":
		return c.executeKnowledgeImageSearch(argsJSON)
	case "knowledge_save":
		return c.executeKnowledgeSave(argsJSON)
	case "memory_search":
		return c.executeMemorySearch(argsJSON)
	case "web_search":
		if h == nil {
			text := "web_search unavailable: host handler missing"
			c.trackSearchResult("web_search", args, text, false)
			return codingToolExecutionResult{Text: text, Outcome: codingToolOutcomeFailed}
		}
		text := h.toolWebSearch(args)
		succeeded := !codingWebResearchResultLooksFailed(text)
		c.trackSearchResult("web_search", args, text, succeeded)
		return codingToolExecutionResult{Text: text, Outcome: codingOutcomeFromSuccess(succeeded)}
	case "web_fetch":
		if h == nil {
			text := "web_fetch unavailable: host handler missing"
			c.trackSearchResult("web_fetch", args, text, false)
			return codingToolExecutionResult{Text: text, Outcome: codingToolOutcomeFailed}
		}
		text := h.toolWebFetch(args)
		succeeded := !codingWebFetchResultLooksFailed(text)
		c.trackSearchResult("web_fetch", args, text, succeeded)
		return codingToolExecutionResult{Text: text, Outcome: codingOutcomeFromSuccess(succeeded)}
	case "ssh":
		c.bindCodingSSHLocalPath(args)
		if reply := c.guardCodingSSHArgs(args); reply.rejected() {
			return c.rejectProjectScope("ssh", args, reply)
		}
		if h == nil {
			return codingToolExecutionResult{Text: "ssh unavailable: host handler missing", Outcome: codingToolOutcomeFailed}
		}
		text := h.toolSSH(args)
		succeeded := !codingSSHResultLooksFailed(text)
		c.trackSSHExecution(args, text, succeeded)
		return codingToolExecutionResult{Text: text, Outcome: codingOutcomeFromSuccess(succeeded)}
	case "download_file":
		if h == nil {
			return codingToolExecutionResult{Text: "download_file unavailable: host handler missing", Outcome: codingToolOutcomeFailed}
		}
		return codingToolExecutionResult{Text: h.toolDownloadFile(args), Outcome: codingToolOutcomeSuccess}
	case "current_datetime":
		return codingToolExecutionResult{Text: formatBtwCurrentDateTime(), Outcome: codingToolOutcomeSuccess}
	case "goal":
		return c.executeGoalTool(args)
	case codingSubAgentSpawnToolName:
		return c.executeSpawnCodingAgent(args)
	case codingAgentTodoToolName:
		return c.executeTodoWrite(argsJSON)
	case codingAcceptanceBriefToolName:
		return c.executeSubmitInteractiveAcceptance(argsJSON)
	case codingAdvisorToolName:
		return c.executeConsultAdvisor(argsJSON)
	default:
		return codingToolExecutionResult{Text: fmt.Sprintf("unknown tool: %s", name), Outcome: codingToolOutcomeFailed}
	}
}

func (c *codingSubAgentCallbacks) executeTodoWrite(argsJSON string) codingToolExecutionResult {
	if c == nil {
		return codingToolExecutionResult{Text: "todo_write unavailable", Outcome: codingToolOutcomeFailed}
	}
	var onProgress func(string)
	var userID string
	if c.subagent != nil {
		onProgress = c.subagent.onProgress
		if c.subagent.loopCtx != nil {
			userID = strings.TrimSpace(c.subagent.loopCtx.UserID)
		}
	}
	var handler *IMMessageHandler
	if c.subagent != nil {
		handler = c.subagent.handler
	}
	// A rendered surface means the model must present the checklist token.
	// That token is read from the checklist itself, not from the tool-name revision.
	surfaceRevision := c.currentControlPlaneRevision()
	restoreCodingAgentTodosFromSticky(&c.todos, handler, userID, argsJSON)
	text, outcome := executeCodingAgentTodoWriteForControlPlane(&c.todos, argsJSON, wrapTodoProgressForOrchestratedPlan(handler, userID, onProgress), func(items []codingAgentTodoItem) {
		if handler != nil && userID != "" {
			publishCodingAgentTodosToUI(handler, userID, items)
		}
	}, surfaceRevision != 0)
	if outcome == codingToolOutcomeSuccess {
		text = annotateTodoChecklistForOrchestratedPlan(handler, userID, text)
	}
	return codingToolExecutionResult{Text: text, Outcome: outcome}
}

// Goal phase receipts are the goal tool's own delivery vocabulary. They are
// what this turn wrote, not what a later store read guesses.
const (
	goalPhaseReceiptPlan         = "plan"
	goalPhaseReceiptStepDone     = "step_done"
	goalPhaseReceiptStepProgress = "step_progress"
	goalPhaseReceiptComplete     = "complete"
	goalPhaseReceiptFail         = "fail"
)

// goalPhaseReceiptForArgs maps a goal tool call to the phase record it writes.
// A step report is delivery only when it reports the step done.
func goalPhaseReceiptForArgs(args map[string]interface{}) string {
	action, _ := args["action"].(string)
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "plan":
		return goalPhaseReceiptPlan
	case "step":
		status, _ := args["status"].(string)
		if strings.EqualFold(strings.TrimSpace(status), "done") {
			return goalPhaseReceiptStepDone
		}
		return goalPhaseReceiptStepProgress
	case "complete":
		return goalPhaseReceiptComplete
	case "fail":
		return goalPhaseReceiptFail
	}
	return ""
}

// noteGoalPhaseReceipt records the phase record this turn wrote. The last
// non-empty receipt wins: a plan followed by a step report is still the
// turn's own delivery evidence.
func (s *CodingSubAgent) noteGoalPhaseReceipt(receipt string) {
	if s == nil || strings.TrimSpace(receipt) == "" {
		return
	}
	s.goalPhaseReceipt = receipt
}

// goalPhaseDeliveredFor reports a phase record this turn already wrote. Plan
// accepts a saved plan; execute accepts a done step or a terminal complete/
// fail. A progress report keeps the step open, so it is not delivery.
func (s *CodingSubAgent) goalPhaseDeliveredFor(phase string) bool {
	if s == nil {
		return false
	}
	switch phase {
	case "plan":
		return s.goalPhaseReceipt == goalPhaseReceiptPlan
	case "execute":
		switch s.goalPhaseReceipt {
		case goalPhaseReceiptStepDone, goalPhaseReceiptComplete, goalPhaseReceiptFail:
			return true
		}
	case "verify":
		// A verifying turn is never delivered by its own goal call. The
		// receipt records which goal call the model made; whether the host
		// accepted that call is a separate question, and reading the
		// receipt as delivery would let a turn that merely tried to
		// complete pass for a delivered phase. The phase's real delivery
		// is the goal leaving the verifying phase, which
		// goalTurnDeliveryIncomplete already checks.
		return false
	}
	return false
}

// executeGoalTool routes goal(action=...) through the host goal store using the
// pure-coding session owner (loopCtx.UserID / project tab key).
func (c *codingSubAgentCallbacks) executeGoalTool(args map[string]interface{}) codingToolExecutionResult {
	if c == nil || c.subagent == nil || c.subagent.handler == nil {
		return codingToolExecutionResult{Text: "goal unavailable: host handler missing", Outcome: codingToolOutcomeFailed}
	}
	userID := ""
	if c.subagent.loopCtx != nil {
		userID = strings.TrimSpace(c.subagent.loopCtx.UserID)
	}
	if userID == "" {
		// Refuse silent fallback to lastUserID — multi-tab pure coding would
		// otherwise attach goals to the wrong project session.
		return codingToolExecutionResult{
			Text:    "goal unavailable: coding session owner is missing (loopCtx.UserID empty)",
			Outcome: codingToolOutcomeFailed,
		}
	}
	text := c.subagent.handler.toolGoalForUser(userID, args)
	// The goal handler already wrote the lifecycle result. Its body may quote
	// 失败 or start with 计划已保存. Classifying that prose as a failed save
	// makes the model abandon complete, and the row stays active.
	outcome := codingToolOutcomeSuccess
	if goalToolCallFailed(text) {
		outcome = codingToolOutcomeFailed
	} else {
		// Keep the turn's own receipt. The host phase check reads it after the
		// loop, so a delivered plan/step is never re-judged from a store copy
		// the turn cannot see.
		c.subagent.noteGoalPhaseReceipt(goalPhaseReceiptForArgs(args))
	}
	// A refusal can still stop the goal (the host's verifying rounds ran out),
	// so the end-of-turn marker is read on both outcomes: dropping it beside
	// the error outcome would let the working-state done-check push another
	// round at a closed goal.
	endsGoalTurn := goalToolResultEndsGoalTurn(text)
	return codingToolExecutionResult{Text: text, Outcome: outcome, EndsGoalTurn: endsGoalTurn}
}

func rejectInvalidCodingSubAgentToolArgumentTypes(name string, args map[string]interface{}) (codingToolExecutionResult, bool) {
	for _, field := range codingSubAgentRequiredArgumentFields(name) {
		value, ok := args[field]
		if !ok || value == nil {
			return missingCodingSubAgentRequiredArgumentResult(name, field), true
		}
		if s, ok := value.(string); ok && strings.TrimSpace(s) == "" && !codingSubAgentRequiredArgumentAllowsEmptyString(name, field) {
			return missingCodingSubAgentRequiredArgumentResult(name, field), true
		}
	}
	for _, field := range codingSubAgentStringArgumentFields(name) {
		value, ok := args[field]
		if !ok || value == nil {
			continue
		}
		if _, ok := value.(string); ok {
			continue
		}
		return invalidCodingSubAgentArgumentTypeResult(name, field, "string", codingSubAgentArgumentTypeName(value), "a JSON string"), true
	}
	for _, field := range codingSubAgentNumberArgumentFields(name) {
		value, ok := args[field]
		if !ok || value == nil {
			continue
		}
		if codingSubAgentArgumentIsIntegerNumber(value) {
			if min, ok := codingSubAgentNumberArgumentMin(name, field); ok {
				actual, _ := codingSubAgentArgumentIntegerValue(value)
				if actual < min {
					return invalidCodingSubAgentArgumentRangeResult(name, field, min, actual), true
				}
			}
			continue
		}
		if codingSubAgentArgumentIsNumber(value) {
			return invalidCodingSubAgentArgumentTypeResult(name, field, "integer", "fractional number", "a JSON integer"), true
		}
		return invalidCodingSubAgentArgumentTypeResult(name, field, "integer", codingSubAgentArgumentTypeName(value), "a JSON integer"), true
	}
	for _, field := range codingSubAgentBoolArgumentFields(name) {
		value, ok := args[field]
		if !ok || value == nil {
			continue
		}
		if _, ok := value.(bool); ok {
			continue
		}
		return invalidCodingSubAgentArgumentTypeResult(name, field, "boolean", codingSubAgentArgumentTypeName(value), "a JSON boolean"), true
	}
	for _, field := range codingSubAgentObjectArgumentFields(name) {
		value, ok := args[field]
		if !ok || value == nil {
			continue
		}
		if _, ok := value.(map[string]interface{}); ok {
			continue
		}
		return invalidCodingSubAgentArgumentTypeResult(name, field, "object", codingSubAgentArgumentTypeName(value), "a JSON object"), true
	}
	if result, rejected := rejectInvalidCodingSubAgentToolArgumentValues(name, args); rejected {
		return result, true
	}
	return codingToolExecutionResult{}, false
}

func invalidCodingSubAgentArgumentTypeResult(name, field, expected, got, jsonType string) codingToolExecutionResult {
	return codingToolExecutionResult{
		Text:    appendCodingSubAgentArgumentExample(fmt.Sprintf("Error: tool call %q has invalid argument type for %q: expected %s, got %s. The tool was not executed. Regenerate the same tool call with %q as %s.", name, field, expected, got, field, jsonType), name),
		Outcome: codingToolOutcomeFailed,
	}
}

func invalidCodingSubAgentArgumentRangeResult(name, field string, min, actual int64) codingToolExecutionResult {
	return codingToolExecutionResult{
		Text:    appendCodingSubAgentArgumentExample(fmt.Sprintf("Error: tool call %q has invalid argument value for %q: expected integer >= %d, got %d. The tool was not executed. Regenerate the same tool call with %q in the allowed range.", name, field, min, actual, field), name),
		Outcome: codingToolOutcomeFailed,
	}
}

func invalidCodingSubAgentArgumentAllowedValuesResult(name, field, actual string, allowed []string) codingToolExecutionResult {
	return codingToolExecutionResult{
		Text:    appendCodingSubAgentArgumentExample(fmt.Sprintf("Error: tool call %q has invalid argument value for %q: expected one of %s, got %q. The tool was not executed. Regenerate the same tool call with %q set to an allowed value.", name, field, strings.Join(allowed, "/"), actual, field), name),
		Outcome: codingToolOutcomeFailed,
	}
}

func invalidCodingSubAgentArgumentOrderResult(name, field, minField string, actual, min int64) codingToolExecutionResult {
	return codingToolExecutionResult{
		Text:    appendCodingSubAgentArgumentExample(fmt.Sprintf("Error: tool call %q has invalid argument value for %q: expected integer >= %q (%d), got %d. The tool was not executed. Regenerate the same tool call with a valid line range.", name, field, minField, min, actual), name),
		Outcome: codingToolOutcomeFailed,
	}
}

func missingCodingSubAgentRequiredArgumentResult(name, field string) codingToolExecutionResult {
	return codingToolExecutionResult{
		Text:    appendCodingSubAgentArgumentExample(fmt.Sprintf("Error: tool call %q is missing required argument %q. The tool was not executed. Regenerate the same tool call with %q set.", name, field, field), name),
		Outcome: codingToolOutcomeFailed,
	}
}

func codingSubAgentRequiredArgumentFields(name string) []string {
	switch canonicalCodingSubAgentToolName(name) {
	case "Glob", "ripgrep":
		return []string{"pattern"}
	case "read_file":
		return []string{"path"}
	case "write_file":
		return []string{"path", "content"}
	case "edit_file":
		return []string{"path", "old_string", "new_string"}
	case "edit_lines":
		return []string{"path", "operation", "start_line"}
	case "bash":
		return []string{"command"}
	case "manage_skill":
		return []string{"action"}
	case "call_mcp_tool":
		return []string{"server_id", "tool_name"}
	case "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search":
		return []string{"query"}
	case codeSearchToolName:
		return []string{"query"}
	case "ssh":
		return []string{"action"}
	default:
		return nil
	}
}

func codingSubAgentRequiredArgumentAllowsEmptyString(name, field string) bool {
	switch canonicalCodingSubAgentToolName(name) {
	case "write_file":
		return field == "content"
	case "edit_file":
		return field == "new_string"
	case "edit_lines":
		return field == "content"
	}
	return false
}

func rejectInvalidCodingSubAgentToolArgumentValues(name string, args map[string]interface{}) (codingToolExecutionResult, bool) {
	switch canonicalCodingSubAgentToolName(name) {
	case "write_file":
		mode, _ := args["mode"].(string)
		mode = strings.TrimSpace(mode)
		switch mode {
		case "", "overwrite", "append":
			return codingToolExecutionResult{}, false
		default:
			return invalidCodingSubAgentArgumentAllowedValuesResult(name, "mode", mode, []string{"overwrite", "append"}), true
		}
	case "edit_lines":
		return rejectInvalidCodingSubAgentEditLinesArgumentValues(name, args)
	default:
		return codingToolExecutionResult{}, false
	}
}

func rejectInvalidCodingSubAgentEditLinesArgumentValues(name string, args map[string]interface{}) (codingToolExecutionResult, bool) {
	operation, _ := args["operation"].(string)
	switch operation {
	case "replace":
		if missingCodingSubAgentArgumentValue(args, "end_line") {
			return missingCodingSubAgentRequiredArgumentResult(name, "end_line"), true
		}
		if missingCodingSubAgentArgumentValue(args, "content") {
			return missingCodingSubAgentRequiredArgumentResult(name, "content"), true
		}
		if result, rejected := rejectInvalidCodingSubAgentEditLinesRange(name, args); rejected {
			return result, true
		}
	case "insert":
		if missingCodingSubAgentArgumentValue(args, "content") {
			return missingCodingSubAgentRequiredArgumentResult(name, "content"), true
		}
		if content, _ := args["content"].(string); strings.TrimSpace(content) == "" {
			return missingCodingSubAgentRequiredArgumentResult(name, "content"), true
		}
	case "delete":
		if missingCodingSubAgentArgumentValue(args, "end_line") {
			return missingCodingSubAgentRequiredArgumentResult(name, "end_line"), true
		}
		if result, rejected := rejectInvalidCodingSubAgentEditLinesRange(name, args); rejected {
			return result, true
		}
	default:
		return invalidCodingSubAgentArgumentAllowedValuesResult(name, "operation", operation, []string{"replace", "insert", "delete"}), true
	}
	return codingToolExecutionResult{}, false
}

func rejectInvalidCodingSubAgentEditLinesRange(name string, args map[string]interface{}) (codingToolExecutionResult, bool) {
	startLine, startOK := codingSubAgentArgumentIntegerValue(args["start_line"])
	if startOK && startLine < 1 {
		return invalidCodingSubAgentArgumentRangeResult(name, "start_line", 1, startLine), true
	}
	endLine, endOK := codingSubAgentArgumentIntegerValue(args["end_line"])
	if endOK && endLine < 1 {
		return invalidCodingSubAgentArgumentRangeResult(name, "end_line", 1, endLine), true
	}
	if startOK && endOK && endLine < startLine {
		return invalidCodingSubAgentArgumentOrderResult(name, "end_line", "start_line", endLine, startLine), true
	}
	return codingToolExecutionResult{}, false
}

func missingCodingSubAgentArgumentValue(args map[string]interface{}, field string) bool {
	value, ok := args[field]
	return !ok || value == nil
}

func codingSubAgentStringArgumentFields(name string) []string {
	switch canonicalCodingSubAgentToolName(name) {
	case "Glob", "ripgrep":
		return []string{"path", "pattern"}
	case "read_file", "list_directory", "git_diff":
		return []string{"path"}
	case "write_file":
		return []string{"path", "content", "mode"}
	case "edit_file":
		return []string{"path", "old_string", "new_string"}
	case "edit_lines":
		return []string{"path", "operation", "content"}
	case "bash":
		return []string{"command", "working_dir"}
	case "manage_skill":
		return []string{"action", "name"}
	case "call_mcp_tool":
		return []string{"server_id", "tool_name"}
	case "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search":
		return []string{"query"}
	case codeSearchToolName:
		return []string{"query", "path"}
	case "ssh":
		return []string{"action", "host", "user", "auth_method", "key_path", "password", "label", "initial_command", "session_id", "command", "task_id", "local_path", "remote_path"}
	case "ocr_recognize":
		return []string{"image_path", "image_base64", "output_path", "mode"}
	default:
		return nil
	}
}

func codingSubAgentNumberArgumentFields(name string) []string {
	switch canonicalCodingSubAgentToolName(name) {
	case "read_file":
		return []string{"lines", "start_line", "end_line", "offset"}
	case "edit_lines":
		return []string{"start_line", "end_line"}
	case "bash":
		return []string{"timeout"}
	case "ssh":
		return []string{"port", "timeout", "wait_seconds", "tail_lines"}
	case codeSearchToolName:
		return []string{"top_k"}
	case "ocr_recognize":
		return []string{"start_page"}
	default:
		return nil
	}
}

func codingSubAgentNumberArgumentMin(name, field string) (int64, bool) {
	switch canonicalCodingSubAgentToolName(name) {
	case "read_file":
		switch field {
		case "lines", "start_line", "end_line", "offset":
			return 1, true
		}
	case "edit_lines":
		switch field {
		case "start_line", "end_line":
			return 0, true
		}
	case "bash":
		if field == "timeout" {
			return 1, true
		}
	case "ssh":
		switch field {
		case "port", "timeout", "wait_seconds", "tail_lines":
			return 1, true
		}
	case codeSearchToolName:
		if field == "top_k" {
			return 1, true
		}
	case "ocr_recognize":
		if field == "start_page" {
			return 1, true
		}
	}
	return 0, false
}
func codingSubAgentBoolArgumentFields(name string) []string {
	switch canonicalCodingSubAgentToolName(name) {
	case "bash":
		return []string{"expect_nonzero"}
	case "edit_file":
		return []string{"replace_all"}
	case "git_diff":
		return []string{"staged"}
	default:
		return nil
	}
}

func codingSubAgentObjectArgumentFields(name string) []string {
	switch canonicalCodingSubAgentToolName(name) {
	case "manage_skill":
		return []string{"args"}
	case "call_mcp_tool":
		return []string{"arguments"}
	default:
		return nil
	}
}

func codingSubAgentArgumentIsNumber(value interface{}) bool {
	switch value.(type) {
	case float64, float32, int, int64, json.Number:
		return true
	default:
		return false
	}
}

func codingSubAgentArgumentIsIntegerNumber(value interface{}) bool {
	switch v := value.(type) {
	case int, int64:
		return true
	case float64:
		return math.Trunc(v) == v
	case float32:
		return math.Trunc(float64(v)) == float64(v)
	case json.Number:
		_, err := v.Int64()
		return err == nil
	default:
		return false
	}
}

func codingSubAgentArgumentIntegerValue(value interface{}) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		if math.Trunc(v) == v {
			return int64(v), true
		}
	case float32:
		f := float64(v)
		if math.Trunc(f) == f {
			return int64(f), true
		}
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, true
		}
	}
	return 0, false
}
func codingSubAgentArgumentTypeName(value interface{}) string {
	switch value.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, float32, int, int64, json.Number:
		return "number"
	case []interface{}:
		return "array"
	case map[string]interface{}:
		return "object"
	default:
		return fmt.Sprintf("%T", value)
	}
}
func rejectInvalidCodingSubAgentToolArguments(name, argsJSON string) (codingToolExecutionResult, bool) {
	args := strings.TrimSpace(argsJSON)
	if args == "" || codingSubAgentToolArgumentsAreObject(args) {
		return codingToolExecutionResult{}, false
	}
	err := json.Unmarshal([]byte(args), &map[string]interface{}{})
	result := invalidCodingSubAgentToolArgumentsResult(name, args, err)
	log.Printf("[coding-subagent] rejected invalid tool arguments tool=%q args_len=%d hint=%q", strings.TrimSpace(name), len(args), codingSubAgentToolArgumentHint(name, err, args))
	return result, true
}

func codingSubAgentToolArgumentsAreObject(args string) bool {
	var parsed map[string]interface{}
	return json.Unmarshal([]byte(args), &parsed) == nil && parsed != nil
}

func invalidCodingSubAgentToolArgumentsResult(name, argsJSON string, err error) codingToolExecutionResult {
	args := strings.TrimSpace(argsJSON)
	hint := codingSubAgentToolArgumentHint(name, err, args)
	text := fmt.Sprintf("Error: tool call %q has invalid JSON object arguments. The tool was not executed. Regenerate the same tool call with complete valid JSON object arguments.", name)
	if err != nil {
		text += fmt.Sprintf(" Parse error: %s.", err.Error())
	}
	if hint != "" {
		text += " " + hint
	}
	text += codingSubAgentInvalidJSONSizeHint(name)
	text = appendCodingSubAgentArgumentExample(text, name)
	return codingToolExecutionResult{Text: text, Outcome: codingToolOutcomeFailed}
}

// codingSubAgentInvalidJSONSizeHint tells a truncated write how to stay
// inside the model's output window. A parsed edit has no content cap, so an
// invalid edit is told to resend the whole call. Telling it to stay under a
// character budget makes the model split a replacement the executor would
// have applied.
func codingSubAgentInvalidJSONSizeHint(name string) string {
	switch canonicalCodingSubAgentToolName(name) {
	case "write_file":
		return " If the content is large, split it into smaller chunks: write_file uses mode=\"overwrite\" for the first chunk and mode=\"append\" for later chunks."
	case "edit_file", "edit_lines":
		return " edit_file and edit_lines have no content-length limit. Regenerate this edit as one complete JSON object."
	default:
		return ""
	}
}

func appendCodingSubAgentArgumentExample(text, name string) string {
	example := codingSubAgentToolArgumentExample(name)
	if example == "" {
		return text
	}
	text = strings.TrimSpace(text) + " Example valid arguments: " + example + "."
	if hint := codingSubAgentToolArgumentAliasHint(name); hint != "" {
		text += " " + hint
	}
	return text
}

func codingSubAgentToolArgumentExample(name string) string {
	switch canonicalCodingSubAgentToolName(name) {
	case "Glob":
		return `{"pattern":"**/*.go","path":"."}`
	case "ripgrep":
		return `{"pattern":"TODO","path":"."}`
	case "read_file":
		return `{"path":"src/main.go"}`
	case "write_file":
		return `{"path":"src/new_file.go","content":"package main\n"}`
	case "edit_file":
		return `{"path":"src/main.go","old_string":"old text","new_string":"new text"}`
	case "edit_lines":
		return `{"path":"src/main.go","operation":"replace","start_line":10,"end_line":12,"content":"replacement text"}`
	case "bash":
		return `{"command":"go test ./gui","timeout":120}`
	case "list_directory":
		return `{"path":"."}`
	case "git_diff":
		return `{"path":"."}`
	case "manage_skill":
		return `{"action":"run","name":"skill-name","args":{"input":"task-specific instructions"}}`
	case "call_mcp_tool":
		return `{"server_id":"server","tool_name":"tool","arguments":{}}`
	case "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search":
		return `{"query":"search terms"}`
	case codeSearchToolName:
		return `{"query":"where configuration is written to disk","path":"."}`
	case "ocr_recognize":
		return `{"image_path":"docs/screenshot.png"}`
	default:
		return ""
	}
}

func codingSubAgentToolArgumentAliasHint(name string) string {
	switch canonicalCodingSubAgentToolName(name) {
	case "Glob":
		return `Accepted aliases: glob_pattern/glob/query -> pattern; file/file_path/filepath/filename/target_path and dir/directory/root -> path.`
	case "ripgrep":
		return `Accepted aliases: regex/query -> pattern; file/file_path/filepath/filename/target_path and dir/directory/root -> path.`
	case "list_directory", "git_diff":
		return `Accepted aliases: file/file_path/filepath/filename/target_path and dir/directory/root -> path.`
	case "read_file", "write_file":
		return `Accepted aliases: file/file_path/filepath/filename/target_path -> path.`
	case "edit_file":
		return `Accepted aliases: file/file_path/filepath/filename/target_path -> path; old_content/find/search -> old_string; new_content/replace/replacement -> new_string.`
	case "edit_lines":
		return `Accepted aliases: file/file_path/filepath/filename/target_path -> path; action/op -> operation; start/startLine -> start_line; end/endLine -> end_line; add/update/remove-style operations are normalized.`
	case "bash":
		return `Accepted aliases: work_dir/cwd -> working_dir.`
	case "call_mcp_tool":
		return `Accepted aliases: server/server_name -> server_id; tool/name -> tool_name; args/params/input -> arguments.`
	case "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search":
		return `Accepted aliases: text/question/keyword/keywords/term/terms/search_terms/q -> query.`
	case "ocr_recognize":
		return `Accepted aliases: image/file/file_path/path -> image_path; output/result_path -> output_path.`
	default:
		return ""
	}
}

func codingSubAgentToolArgumentHint(name string, err error, args string) string {
	if err == nil {
		return ""
	}
	return classifyToolArgumentError(err, args).hintFor(canonicalCodingSubAgentToolName(name))
}

func normalizeCodingSubAgentToolArguments(argsJSON string) string {
	if strings.TrimSpace(argsJSON) == "" {
		return "{}"
	}
	return argsJSON
}

func normalizeCodingSubAgentToolArgumentsForTool(name, argsJSON string) string {
	normalized := normalizeCodingSubAgentToolArguments(argsJSON)
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(normalized), &args); err != nil || args == nil {
		return normalized
	}
	if !applyCodingSubAgentToolArgumentAliases(name, args) {
		return normalized
	}
	data, err := json.Marshal(args)
	if err != nil {
		return normalized
	}
	return string(data)
}

func applyCodingSubAgentToolArgumentAliases(name string, args map[string]interface{}) bool {
	if len(args) == 0 {
		return false
	}
	changed := false
	switch canonicalCodingSubAgentToolName(name) {
	case "Glob":
		changed = applyCodingSubAgentToolArgumentAlias(args, "glob_pattern", "pattern") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "glob", "pattern") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "query", "pattern") || changed
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
		changed = applyCodingSubAgentDirectoryArgumentAliases(args) || changed
	case "ripgrep":
		changed = applyCodingSubAgentToolArgumentAlias(args, "regex", "pattern") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "query", "pattern") || changed
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
		changed = applyCodingSubAgentDirectoryArgumentAliases(args) || changed
	case "read_file", "write_file":
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
		if canonicalCodingSubAgentToolName(name) == "read_file" {
			changed = applyCodingSubAgentToolArgumentAlias(args, "limit", "lines") || changed
			changed = applyCodingSubAgentToolArgumentAlias(args, "num_lines", "lines") || changed
			changed = applyCodingSubAgentToolArgumentAlias(args, "line_count", "lines") || changed
			changed = applyCodingSubAgentToolArgumentAlias(args, "start", "start_line") || changed
			changed = applyCodingSubAgentToolArgumentAlias(args, "startLine", "start_line") || changed
			changed = applyCodingSubAgentToolArgumentAlias(args, "end", "end_line") || changed
			changed = applyCodingSubAgentToolArgumentAlias(args, "endLine", "end_line") || changed
		}
	case "list_directory", "git_diff":
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
		changed = applyCodingSubAgentDirectoryArgumentAliases(args) || changed
	case "edit_lines":
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "action", "operation") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "op", "operation") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "start", "start_line") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "startLine", "start_line") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "end", "end_line") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "endLine", "end_line") || changed
		changed = applyCodingSubAgentEditLinesOperationAliases(args) || changed
	case "bash":
		changed = applyCodingSubAgentToolArgumentAlias(args, "work_dir", "working_dir") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "cwd", "working_dir") || changed
	case "edit_file":
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "old_content", "old_string") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "find", "old_string") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "search", "old_string") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "new_content", "new_string") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "replace", "new_string") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "replacement", "new_string") || changed
	case "call_mcp_tool":
		changed = applyCodingSubAgentToolArgumentAlias(args, "server", "server_id") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "server_name", "server_id") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "name", "tool_name") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "tool", "tool_name") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "args", "arguments") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "params", "arguments") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "input", "arguments") || changed
	case "ocr_recognize":
		changed = applyCodingSubAgentToolArgumentAlias(args, "image", "image_path") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "file", "image_path") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "file_path", "image_path") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "path", "image_path") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "output", "output_path") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "result_path", "output_path") || changed
	case "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search":
		changed = applyCodingSubAgentQueryArgumentAliases(args) || changed
	}
	return changed
}

func applyCodingSubAgentQueryArgumentAliases(args map[string]interface{}) bool {
	changed := false
	for _, alias := range []string{"text", "question", "keyword", "keywords", "term", "terms", "search_terms", "q"} {
		changed = applyCodingSubAgentToolArgumentAlias(args, alias, "query") || changed
	}
	return changed
}

func applyCodingSubAgentEditLinesOperationAliases(args map[string]interface{}) bool {
	operation, ok := args["operation"].(string)
	if !ok {
		return false
	}
	normalized := strings.ToLower(strings.TrimSpace(operation))
	switch normalized {
	case "insert", "replace", "delete":
		if operation == normalized {
			return false
		}
		args["operation"] = normalized
	case "add", "append", "insert_line", "insert_lines":
		args["operation"] = "insert"
	case "update", "modify", "replace_line", "replace_lines":
		args["operation"] = "replace"
	case "remove", "rm", "delete_line", "delete_lines":
		args["operation"] = "delete"
	default:
		return false
	}
	return true
}

func applyCodingSubAgentPathArgumentAliases(args map[string]interface{}) bool {
	changed := false
	changed = applyCodingSubAgentToolArgumentAlias(args, "file", "path") || changed
	changed = applyCodingSubAgentToolArgumentAlias(args, "file_path", "path") || changed
	changed = applyCodingSubAgentToolArgumentAlias(args, "filepath", "path") || changed
	changed = applyCodingSubAgentToolArgumentAlias(args, "filename", "path") || changed
	changed = applyCodingSubAgentToolArgumentAlias(args, "target_path", "path") || changed
	return changed
}

func applyCodingSubAgentDirectoryArgumentAliases(args map[string]interface{}) bool {
	changed := false
	changed = applyCodingSubAgentToolArgumentAlias(args, "dir", "path") || changed
	changed = applyCodingSubAgentToolArgumentAlias(args, "directory", "path") || changed
	changed = applyCodingSubAgentToolArgumentAlias(args, "root", "path") || changed
	return changed
}

func applyCodingSubAgentToolArgumentAlias(args map[string]interface{}, alias, canonical string) bool {
	value, ok := args[alias]
	if !ok {
		return false
	}
	if _, exists := args[canonical]; !exists {
		args[canonical] = value
	}
	delete(args, alias)
	return true
}

func codingOutcomeFromSuccess(success bool) codingToolOutcome {
	if success {
		return codingToolOutcomeSuccess
	}
	return codingToolOutcomeFailed
}

func logCodingSubAgentOperationFailure(c *codingSubAgentCallbacks, name, argsJSON string, result codingToolExecutionResult, duration time.Duration) {
	projectPath := ""
	taskIndex := -1
	taskTitle := ""
	if c != nil {
		if c.subagent != nil {
			projectPath = c.subagent.projectPath
		}
		if c.task != nil {
			taskIndex = c.task.Index
			taskTitle = compactSubAgentTaskTitle(c.task.Title)
		}
	}
	if codingSubAgentFailedToolLogIsDiagnostic(name, argsJSON, result) {
		return
	}
	argsText := compactCodingSubAgentArgsLogText(argsJSON, 500)
	resultText := compactCodingSubAgentLogText(result.Text, 500)
	// A ghost-directory rejection must not record the refused absolute path.
	if strings.Contains(result.Text, "path outside the ghost directory") {
		argsText = "目录外"
		resultText = "path outside the ghost directory"
	}
	log.Printf("[coding-subagent] %s: tool=%s outcome=%s duration=%s task=%d title=%q project=%q args=%s result=%s",
		"operation failed",
		name,
		result.Outcome,
		duration,
		taskIndex,
		taskTitle,
		projectPath,
		argsText,
		resultText,
	)
}

func codingSubAgentFailedToolLogIsDiagnostic(name, argsJSON string, result codingToolExecutionResult) bool {
	if canonicalCodingSubAgentToolName(name) != "bash" || result.Outcome != codingToolOutcomeFailed {
		return false
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return false
	}
	command, _ := args["command"].(string)
	return subAgentCommandFailureCanBeResolvedByLaterVerification(CodingSubAgentCommandResult{Command: command, Summary: result.Text})
}

func compactCodingSubAgentArgsLogText(argsJSON string, maxRunes int) string {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		if summary := redactInvalidCodingSubAgentArgsLogText(argsJSON); summary != "" {
			return summary
		}
		return compactCodingSubAgentLogText(argsJSON, maxRunes)
	}
	redactCodingSubAgentLogArgs(args)
	data, err := json.Marshal(args)
	if err != nil {
		return compactCodingSubAgentLogText(argsJSON, maxRunes)
	}
	return compactCodingSubAgentLogText(string(data), maxRunes)
}

func redactInvalidCodingSubAgentArgsLogText(argsJSON string) string {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	containsContent := false
	for _, key := range []string{`"content"`, `"old_string"`, `"new_string"`, `"replacement"`, `"text"`, `"image_base64"`} {
		if strings.Contains(lower, key) {
			containsContent = true
			break
		}
	}
	containsSecret := false
	for _, key := range []string{`"password"`, `"token"`, `"api_key"`, `"apikey"`, `"secret"`, `"authorization"`} {
		if strings.Contains(lower, key) {
			containsSecret = true
			break
		}
	}
	if !containsContent && !containsSecret {
		return ""
	}
	prefixSource := trimmed
	if idx := firstCodingSubAgentSensitiveLogKeyIndex(lower); idx >= 0 {
		prefixSource = strings.TrimSpace(trimmed[:idx]) + "..."
	}
	prefix := compactCodingSubAgentLogText(prefixSource, 160)
	return fmt.Sprintf("[invalid JSON redacted bytes=%d content_field=%t secret_field=%t prefix=%q]", len(argsJSON), containsContent, containsSecret, prefix)
}

func firstCodingSubAgentSensitiveLogKeyIndex(lower string) int {
	first := -1
	for _, key := range []string{`"content"`, `"old_string"`, `"new_string"`, `"replacement"`, `"text"`, `"image_base64"`, `"password"`, `"token"`, `"api_key"`, `"apikey"`, `"secret"`, `"authorization"`} {
		if idx := strings.Index(lower, key); idx >= 0 && (first < 0 || idx < first) {
			first = idx
		}
	}
	return first
}

func redactCodingSubAgentLogArgs(args map[string]interface{}) {
	for key, value := range args {
		switch lower := strings.ToLower(strings.TrimSpace(key)); {
		case isCodingSubAgentContentLogKey(lower):
			if s, ok := value.(string); ok {
				args[key] = fmt.Sprintf("[redacted %d runes]", len([]rune(s)))
			} else {
				args[key] = "[redacted]"
			}
		case isCodingSubAgentSecretLogKey(lower):
			args[key] = "[redacted]"
		default:
			redactCodingSubAgentLogValue(value)
		}
	}
}

func isCodingSubAgentContentLogKey(key string) bool {
	normalized := normalizeCodingSubAgentLogKey(key)
	switch normalized {
	case "content", "oldstring", "newstring", "replacement", "text", "imagebase64":
		return true
	}
	return strings.Contains(normalized, "content") || strings.HasSuffix(normalized, "text")
}

func isCodingSubAgentSecretLogKey(key string) bool {
	normalized := normalizeCodingSubAgentLogKey(key)
	switch normalized {
	case "password", "passwd", "token", "accesstoken", "refreshtoken", "apikey", "secret", "authorization":
		return true
	}
	return strings.Contains(normalized, "apikey") ||
		strings.Contains(normalized, "token") ||
		strings.Contains(normalized, "secret") ||
		strings.Contains(normalized, "password") ||
		strings.Contains(normalized, "authorization")
}

func normalizeCodingSubAgentLogKey(key string) string {
	return strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(key)))
}

func redactCodingSubAgentLogValue(value interface{}) {
	switch typed := value.(type) {
	case map[string]interface{}:
		redactCodingSubAgentLogArgs(typed)
	case []interface{}:
		for _, item := range typed {
			redactCodingSubAgentLogValue(item)
		}
	}
}

func hasOnlyDirectoryCreationShellMutation(command string) bool {
	fields := shellCommandFields(command)
	sawTarget := false
	commandPosition := true
	for i := 0; i < len(fields); i++ {
		token := strings.ToLower(normalizeShellCommandToken(fields[i]))
		if token == "" {
			continue
		}
		if isShellCommandStartMarker(token) {
			commandPosition = true
			continue
		}
		if !commandPosition {
			continue
		}
		if consumed, ok := shellCommandPrefixLength(fields[i:]); ok {
			i += consumed - 1
			commandPosition = true
			continue
		}
		switch commandNameBase(normalizeShellExecutableToken(token)) {
		case "mkdir", "md":
			args := commandSegmentFields(fields[i+1:])
			foundInSegment := false
			for j := 0; j < len(args); j++ {
				arg := normalizeShellCommandToken(args[j])
				if arg == "" {
					continue
				}
				if arg == "--" {
					for _, literal := range args[j+1:] {
						literal = normalizeShellCommandToken(literal)
						if literal == "" || shellDirectoryCreationTargetLooksDynamic(literal) {
							return false
						}
						foundInSegment = true
					}
					break
				}
				if shellMkdirOptionConsumesValue(arg) {
					j++
					continue
				}
				if strings.HasPrefix(arg, "-") {
					continue
				}
				if shellDirectoryCreationTargetLooksDynamic(arg) {
					return false
				}
				foundInSegment = true
			}
			if !foundInSegment {
				return false
			}
			sawTarget = true
		default:
			return false
		}
		commandPosition = false
	}
	return sawTarget
}

func shellDirectoryCreationTargetLooksDynamic(target string) bool {
	return strings.ContainsAny(target, "$*?`|&;<>") || strings.Contains(target, "${")
}

func shellMkdirOptionConsumesValue(option string) bool {
	option = strings.ToLower(strings.TrimSpace(option))
	switch option {
	case "-m", "--mode", "--context":
		return true
	}
	return false
}
func compactCodingSubAgentLogText(text string, maxRunes int) string {
	text = strings.TrimSpace(strings.Join(strings.Fields(text), " "))
	if text == "" {
		return ""
	}
	// The shared credential engine runs FIRST, on the raw text: its labelled
	// and positional masks are meant for real secrets. The freeform pass runs
	// LAST and writes the [redacted] markers nothing re-processes afterwards —
	// the engine's flag-value class excludes "]", so running it after the
	// freeform pass re-matched those markers and mangled [redacted] into "***]"
	// (the flag name survived, the marker convention did not).
	text = redactCredentialText(text)
	text = redactCodingSubAgentFreeformLogText(text)
	if maxRunes <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return string(runes[:maxRunes]) + "..."
}

func redactCodingSubAgentFreeformLogText(text string) string {
	for _, pattern := range codingSubAgentFreeformSecretPatterns {
		text = pattern.ReplaceAllString(text, `${1}[redacted]`)
	}
	return text
}

func searchOutcomeCountsAsExploration(outcome agent.SearchToolOutcome) bool {
	switch outcome {
	case agent.SearchToolOutcomeMatched, agent.SearchToolOutcomeNoMatch:
		return true
	default:
		return false
	}
}

func codingOutcomeFromSearchOutcome(outcome agent.SearchToolOutcome) codingToolOutcome {
	switch outcome {
	case agent.SearchToolOutcomeMatched:
		return codingToolOutcomeSuccess
	case agent.SearchToolOutcomeNoMatch:
		// "No matches" is a normal search result, not an error.
		// The SubAgent is exploring — it shouldn't count as a failure.
		return codingToolOutcomeSuccess
	default:
		return codingToolOutcomeFailed
	}
}

// mapParallelWorktreePath sends an absolute path copied from the primary tree
// into this turn's checkout. Relative names are joined onto the checkout
// first. Model bash rewrites command text in withDefaultWorkingDir through
// the same map. Step verify and hooks run after the merge and call the shell
// directly, so those commands keep the primary.
func (c *codingSubAgentCallbacks) mapParallelWorktreePath(path string) string {
	if c == nil || c.subagent == nil {
		return path
	}
	path = strings.TrimSpace(path)
	if path == "" || !filepath.IsAbs(path) {
		return path
	}
	task := projectPathFromSessionOwnerID(c.subagent.taskPermissionOwnerID())
	if task == "" {
		return path
	}
	mapped, ok := codingParallelMappedDir(task, path)
	if !ok || mapped == "" {
		return path
	}
	return mapped
}

func (c *codingSubAgentCallbacks) withDefaultProjectPath(args map[string]interface{}) map[string]interface{} {
	copied := make(map[string]interface{}, len(args)+1)
	for k, v := range args {
		copied[k] = v
	}
	projectPath := c.projectPath()
	raw, hasRaw := copied["path"].(string)
	raw = strings.TrimSpace(raw)
	switch {
	case projectPath != "" && (!hasRaw || raw == ""):
		copied["path"] = projectPath
	case projectPath != "" && !filepath.IsAbs(raw):
		copied["path"] = c.mapParallelWorktreePath(filepath.Join(projectPath, raw))
	case filepath.IsAbs(raw):
		copied["path"] = c.mapParallelWorktreePath(raw)
	}
	return copied
}

func (c *codingSubAgentCallbacks) withProjectRelativePath(args map[string]interface{}, defaultWhenEmpty bool) map[string]interface{} {
	copied := make(map[string]interface{}, len(args)+1)
	for k, v := range args {
		copied[k] = v
	}
	raw, _ := copied["path"].(string)
	raw = strings.TrimSpace(raw)
	projectPath := c.projectPath()
	if raw == "" {
		if defaultWhenEmpty && projectPath != "" {
			copied["path"] = projectPath
		}
		return copied
	}
	if !filepath.IsAbs(raw) {
		if projectPath == "" {
			return copied
		}
		raw = filepath.Join(projectPath, raw)
		copied["path"] = raw
	}
	if mapped := c.mapParallelWorktreePath(raw); mapped != raw {
		copied["path"] = mapped
	}
	return copied
}

func (c *codingSubAgentCallbacks) withDefaultWorkingDir(args map[string]interface{}) map[string]interface{} {
	copied := make(map[string]interface{}, len(args)+1)
	for k, v := range args {
		copied[k] = v
	}
	copied["timeout"] = normalizeCodingBashTimeout(copied["timeout"])
	wd, _ := copied["working_dir"].(string)
	wd = strings.TrimSpace(wd)
	projectPath := c.projectPath()
	if wd == "" && projectPath != "" {
		wd = projectPath
	} else if wd != "" && !filepath.IsAbs(wd) && projectPath != "" {
		wd = filepath.Join(projectPath, wd)
	}
	if mapped := c.mapParallelWorktreePath(wd); mapped != wd {
		wd = mapped
	}
	if wd != "" {
		copied["working_dir"] = wd
	}
	// Rewrite after the working directory is the checkout. Relative climbs
	// resolve against that directory, not against the shared tree.
	if command, ok := copied["command"].(string); ok {
		copied["command"] = c.rewriteParallelCommandPaths(strings.TrimSpace(command), wd)
	}
	return copied
}

// rewriteParallelCommandPaths maps names of the shared tree inside a model
// shell command onto this turn's checkout. File tools already do this for
// their path arguments. The command text is the same surface: a cd or
// Copy-Item that still names the primary writes the directory another task holds.
// base is the checkout the shell starts in.
func (c *codingSubAgentCallbacks) rewriteParallelCommandPaths(command, base string) string {
	if c == nil || c.subagent == nil {
		return command
	}
	task := projectPathFromSessionOwnerID(c.subagent.taskPermissionOwnerID())
	turn := codingParallelTurnFor(task)
	root := codingParallelProtectedRoot(turn)
	if task == "" || root == "" {
		return command
	}
	mapPath := func(logical string) (string, bool) {
		mapped, ok := codingParallelMappedDir(task, logical)
		if !ok || mapped == "" || sameNormalizedPath(mapped, logical) {
			return "", false
		}
		return mapped, true
	}
	command = rewriteCommandOntoParallelCheckout(command, root, mapPath)
	return rewriteResolvedCommandPaths(command, root, base, mapPath)
}

// parallelCheckoutCommandRejection refuses a shell that still names the shared
// tree after rewriting. A checkout nested inside that tree cannot be rejected
// this way: the rewritten path would still contain the root and every later
// command would block. Model bash is the caller. Full-access approval does
// not override it, because the other task still holds the directory.
func (c *codingSubAgentCallbacks) parallelCheckoutCommandRejection(command, workingDir string) string {
	if c == nil || c.subagent == nil {
		return ""
	}
	task := projectPathFromSessionOwnerID(c.subagent.taskPermissionOwnerID())
	turn := codingParallelTurnFor(task)
	root := codingParallelProtectedRoot(turn)
	if root == "" {
		return ""
	}
	checkout := ""
	if turn != nil && turn.wt != nil {
		checkout = strings.TrimSpace(turn.wt.Path)
	}
	if checkout != "" && pathInsideWorkRoot(root, checkout) {
		return ""
	}
	// A relative climb, D:repo, or D:\other\..\Repo never contains the root
	// text. Resolve those against the checkout as well.
	if !commandNamesProtectedRoot(command, root) && !commandNamesProtectedRoot(workingDir, root) && !commandReachesProtectedRoot(command, root, workingDir) {
		return ""
	}
	dest := ""
	if turn != nil {
		if turn.wt != nil {
			dest = strings.TrimSpace(turn.wt.ProjectPath)
		}
		if dest == "" {
			dest = strings.TrimSpace(turn.execDir)
		}
	}
	if dest == "" {
		dest = c.projectPath()
	}
	return "这条命令仍指向另一个任务正在写入的目录，没有执行。请改在独立检出中操作：" + dest
}

func normalizeCodingBashTimeout(raw interface{}) float64 {
	timeout := corelib.DefaultAgentTimeoutSec
	switch v := raw.(type) {
	case float64:
		timeout = int(v)
	case float32:
		timeout = int(v)
	case int:
		timeout = v
	case int64:
		timeout = int(v)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			timeout = int(i)
		}
	}
	return float64(corelib.NormalizeLongRunTimeoutSec(timeout))
}

func rejectDisallowedCodingBashCommand(command string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" {
		return ""
	}
	if msg := rejectWindowsShellCompatibilityCommand(command); msg != "" {
		return msg
	}
	// Note: silenced git self-checks are rejected separately via
	// rejectSilencedGitSelfCheckCommand (hard block, no high-risk approval bypass).
	disallowed := false
	switch {
	case hasOpaqueShellWrapperCommand(normalized):
		disallowed = true
	case hasDisallowedGitCommand(normalized):
		disallowed = true
	case hasDisallowedRecursiveDeleteCommand(normalized):
		disallowed = true
	case hasFindWritePrimary(normalized):
		disallowed = true
	case hasDisallowedShellFileMutation(normalized):
		disallowed = true
	}
	if !disallowed {
		return ""
	}
	return fmt.Sprintf("拒绝执行高风险命令：%s。编码 SubAgent 不允许自动执行 Git 工作区改写、递归删除或通过 shell 直接改写文件；请改用更小范围的操作或文件编辑工具。", command)
}

// rejectSilencedGitSelfCheckCommand blocks git status/diff self-checks that
// redirect stderr/stdout to /dev/null. These redirections discard fatal text
// the quality gate needs for soft non-git classification. Callers must hard-
// return this rejection (do not offer high-risk approval bypass).
func rejectSilencedGitSelfCheckCommand(command string) string {
	if !isSubAgentDiffSelfCheckCommand(command) || !subAgentCommandSilencesGitStderr(command) {
		return ""
	}
	// Avoid the phrase "不是 git 仓库" here: soft non-git classifiers match that
	// marker and would treat a policy rejection as non-git evidence.
	return fmt.Sprintf("拒绝执行被重定向静默的 git 自检：%s。请去掉 2>/dev/null、>/dev/null、&>/dev/null 等重定向后重试（保留 fatal 原文）。若尚未初始化版本控制，直接在结论中说明即可。", command)
}

func rejectWindowsShellCompatibilityCommand(command string) string {
	if normalizedRemotePlatform() != "windows" {
		return ""
	}
	if !hasWindowsShellCompatibilitySyntax(command) {
		return ""
	}
	return fmt.Sprintf("PowerShell command compatibility: %s uses bash-only syntax (e.g. `mkdir -p`, `ls -la`, `rm -rf`). Use PowerShell syntax and set working_dir to the command directory.", command)
}

func hasWindowsShellCompatibilitySyntax(command string) bool {
	fields := shellCommandFields(command)
	commandPosition := true
	for i := 0; i < len(fields); i++ {
		token := strings.ToLower(normalizeShellCommandToken(fields[i]))
		if token == "" {
			continue
		}
		if isShellCommandStartMarker(token) {
			commandPosition = true
			continue
		}
		if commandPosition {
			if consumed, ok := shellCommandPrefixLength(fields[i:]); ok {
				i += consumed - 1
				commandPosition = true
				continue
			}
			base := commandNameBase(normalizeShellExecutableToken(token))
			if base == "mkdir" && shellCommandSegmentHasArg(fields[i+1:], "-p") {
				return true
			}
			// ls/cp/mv exist in PowerShell as aliases, but their Unix short
			// flags (-la, -r, -v) are rejected there; catch the common
			// "alias command + bash-only flags" recipe the same way.
			if unixAliasedShellCommands[base] && shellCommandSegmentHasUnixShortFlag(fields[i+1:]) {
				return true
			}
		}
		commandPosition = false
	}
	return false
}

// unixAliasedShellCommands names commands that PowerShell aliases to its own
// cmdlets, where Unix short flags silently do not apply. `rm` is deliberately
// absent: `rm -rf` must keep flowing to the high-risk recursive-delete
// classification (which is also the correct verdict on remote targets where
// the syntax is valid), not to syntax-compat guidance.
var unixAliasedShellCommands = map[string]bool{"ls": true, "cp": true, "mv": true}

// shellCommandSegmentHasUnixShortFlag reports whether the current command
// segment carries an all-lowercase short flag such as -la or -rf. PowerShell
// parameters are full words (-Recurse, -Force), so case is significant: the
// token must stay in its original spelling for the distinction to work.
func shellCommandSegmentHasUnixShortFlag(fields []string) bool {
	for _, field := range fields {
		token := normalizeShellCommandToken(field)
		if token == "" {
			continue
		}
		if isShellCommandBoundary(strings.ToLower(token)) {
			return false
		}
		if len(token) >= 2 && token[0] == '-' && token[1] != '-' {
			allLower := true
			for _, r := range token[1:] {
				if r < 'a' || r > 'z' {
					allLower = false
					break
				}
			}
			if allLower {
				return true
			}
		}
	}
	return false
}

func shellCommandSegmentHasArg(fields []string, want string) bool {
	want = strings.ToLower(want)
	for _, field := range fields {
		token := strings.ToLower(normalizeShellCommandToken(field))
		if token == "" {
			continue
		}
		if isShellCommandBoundary(token) {
			return false
		}
		if token == want {
			return true
		}
	}
	return false
}

func hasOpaqueShellWrapperCommand(normalizedCommand string) bool {
	fields := shellCommandFields(normalizedCommand)
	for i := 0; i < len(fields); i++ {
		cmd := commandNameBase(normalizeShellCommandToken(fields[i]))
		if cmd != "powershell" && cmd != "pwsh" {
			continue
		}
		for j := i + 1; j < len(fields); j++ {
			token := normalizeShellCommandToken(fields[j])
			if isShellCommandBoundary(token) {
				break
			}
			if isPowerShellEncodedCommandOption(token) {
				return true
			}
		}
	}
	return false
}

func isPowerShellEncodedCommandOption(token string) bool {
	switch normalizeShellCommandToken(token) {
	case "-encodedcommand", "/encodedcommand", "-enc", "/enc", "-encodedarguments", "/encodedarguments":
		return true
	}
	return false
}
func hasDisallowedRecursiveDeleteCommand(normalizedCommand string) bool {
	fields := shellCommandFields(normalizedCommand)
	commandPosition := true
	for i, field := range fields {
		token := normalizeShellCommandToken(field)
		if token == "" {
			continue
		}
		if isShellCommandStartMarker(token) {
			commandPosition = true
			continue
		}
		if commandPosition {
			if consumed, ok := shellCommandPrefixLength(fields[i:]); ok {
				i += consumed - 1
				commandPosition = true
				continue
			}
			switch normalizeShellExecutableToken(token) {
			case "rm", "remove-item", "ri", "del", "erase", "rd", "rmdir":
				if hasRecursiveDeleteFlag(strings.Join(commandSegmentFields(fields[i+1:]), " ")) {
					return true
				}
			}
		}
		commandPosition = false
	}
	return false
}

// hasFindWritePrimary reports whether a find(1) invocation carries write
// primaries (-delete/-exec family/-fprint*). The recursive-delete and shell
// mutation detectors only match rm-family heads and shell-level writes, so
// "find . -delete" or "find . -exec rm {} \;" would otherwise bypass the
// high-risk approval flow while deleting files just as effectively.
func hasFindWritePrimary(normalizedCommand string) bool {
	fields := shellCommandFields(normalizedCommand)
	commandPosition := true
	for i := 0; i < len(fields); i++ {
		token := normalizeShellCommandToken(fields[i])
		if token == "" {
			continue
		}
		if isShellCommandStartMarker(token) {
			commandPosition = true
			continue
		}
		if commandPosition {
			if consumed, ok := shellCommandPrefixLength(fields[i:]); ok {
				i += consumed - 1
				commandPosition = true
				continue
			}
			if commandNameBase(normalizeShellExecutableToken(token)) == "find" {
				for _, field := range fields[i+1:] {
					arg := normalizeShellCommandToken(field)
					if isShellCommandStartMarker(arg) {
						break
					}
					switch arg {
					case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fls":
						return true
					}
					if strings.HasPrefix(arg, "-fprint") {
						return true
					}
				}
			}
		}
		commandPosition = false
	}
	return false
}

func hasDisallowedShellFileMutation(normalizedCommand string) bool {
	if hasShellCommandToken(normalizedCommand, map[string]bool{
		"set-content": true, "add-content": true, "out-file": true, "new-item": true,
		"copy-item": true, "move-item": true, "rename-item": true, "tee-object": true,
		"export-csv": true, "start-transcript": true,
		"sc": true, "ac": true, "ni": true, "cp": true, "copy": true, "mv": true,
		"move": true, "ren": true, "rename": true, "touch": true, "mkdir": true,
		"md": true, "truncate": true, "xcopy": true, "robocopy": true,
	}) {
		return true
	}
	if strings.Contains(normalizedCommand, "sed -i") || strings.Contains(normalizedCommand, "perl -pi") {
		return true
	}
	if hasDisallowedInlineFileMutationScript(normalizedCommand) {
		return true
	}
	if strings.Contains(normalizedCommand, " of=") || strings.Contains(normalizedCommand, " of ") {
		return true
	}
	fields := shellCommandFields(normalizedCommand)
	if hasShellOutputRedirection(fields) || hasShellPipeToTee(fields) {
		return true
	}
	return false
}

func hasDisallowedInlineFileMutationScript(normalizedCommand string) bool {
	fields := shellCommandFields(normalizedCommand)
	for i := 0; i < len(fields); i++ {
		cmd := commandNameBase(normalizeShellCommandToken(fields[i]))
		switch cmd {
		case "node", "nodejs":
			if script, ok := nodeInlineScriptArgument(fields[i+1:]); ok && inlineJavaScriptWritesFile(script) {
				return true
			}
		case "bun":
			if script, ok := bunInlineScriptArgument(fields[i+1:]); ok && inlineBunJavaScriptWritesFile(script) {
				return true
			}
		case "deno":
			if script, ok := denoInlineScriptArgument(fields[i+1:]); ok && inlineDenoJavaScriptWritesFile(script) {
				return true
			}
		case "python", "python3", "py":
			if script, ok := pythonInlineScriptArgument(fields[i+1:]); ok && inlinePythonWritesFile(script) {
				return true
			}
		}
	}
	return false
}

func nodeInlineScriptArgument(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		arg := normalizeShellCommandToken(args[i])
		switch {
		case arg == "-e" || arg == "--eval" || arg == "--print":
			if i+1 >= len(args) {
				return "", false
			}
			return args[i+1], true
		case strings.HasPrefix(arg, "--eval=") || strings.HasPrefix(arg, "--print="):
			return nodeInlineScriptArgumentRemainder(args, i, strings.TrimPrefix(strings.TrimPrefix(arg, "--eval="), "--print=")), true
		case nodeOptionConsumesValue(arg):
			i++
			continue
		case strings.HasPrefix(arg, "-"):
			continue
		default:
			return "", false
		}
	}
	return "", false
}

func inlineScriptArgumentRemainder(args []string, index int, initial string) string {
	parts := []string{initial}
	for i := index + 1; i < len(args); i++ {
		if token := normalizeShellCommandToken(args[i]); isShellCommandBoundary(token) {
			break
		}
		parts = append(parts, args[i])
	}
	return strings.Join(parts, " ")
}

func nodeInlineScriptArgumentRemainder(args []string, index int, initial string) string {
	compact := compactShellInlineCode(strings.ToLower(initial))
	if strings.Contains(compact, "require") {
		return inlineScriptArgumentRemainder(args, index, initial)
	}
	return initial
}

func pythonInlineScriptArgument(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		arg := normalizeShellCommandToken(args[i])
		switch {
		case arg == "-c":
			if i+1 >= len(args) {
				return "", false
			}
			return args[i+1], true
		case strings.HasPrefix(arg, "-c") && len(arg) > 2:
			return inlineScriptArgumentRemainder(args, i, strings.TrimPrefix(arg, "-c")), true
		case pythonOptionConsumesValue(arg):
			i++
			continue
		case strings.HasPrefix(arg, "-"):
			continue
		default:
			return "", false
		}
	}
	return "", false
}

func bunInlineScriptArgument(args []string) (string, bool) {
	return nodeInlineScriptArgument(args)
}

func denoInlineScriptArgument(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		arg := normalizeShellCommandToken(args[i])
		if arg != "eval" {
			if denoOptionConsumesValue(arg) {
				i++
			}
			continue
		}
		for j := i + 1; j < len(args); j++ {
			next := normalizeShellCommandToken(args[j])
			switch {
			case next == "":
				continue
			case denoOptionConsumesValue(next):
				j++
				continue
			case strings.HasPrefix(next, "-"):
				continue
			default:
				return args[j], true
			}
		}
		return "", false
	}
	return "", false
}

func nodeOptionConsumesValue(arg string) bool {
	switch arg {
	case "--require", "-r", "--import", "--loader", "--experimental-loader", "--input-type":
		return true
	}
	return false
}

func pythonOptionConsumesValue(arg string) bool {
	switch arg {
	case "-m", "-W", "-X", "--check-hash-based-pycs":
		return true
	}
	return false
}

func denoOptionConsumesValue(arg string) bool {
	switch arg {
	case "--config", "-c", "--import-map", "--cert", "--location", "--ext", "--node-modules-dir", "--v8-flags":
		return true
	}
	return false
}

func inlineJavaScriptWritesFile(script string) bool {
	code := compactShellInlineCode(stripShellInlineQuotedLiterals(strings.ToLower(script)))
	return strings.Contains(code, "writefilesync") ||
		strings.Contains(code, "promises.writefile") ||
		strings.Contains(code, ".writefile(") ||
		strings.Contains(code, ".appendfile(") ||
		strings.Contains(code, ".copyfile(") ||
		strings.Contains(code, ".copyfilesync(") ||
		strings.Contains(code, ".cpsync(") ||
		strings.Contains(code, ".renamesync(") ||
		strings.Contains(code, ".unlinksync(") ||
		strings.Contains(code, ".rmsync(") ||
		strings.Contains(code, ".mkdirsync(") ||
		inlineJavaScriptUsesMutatingFSAPI(code)
}

func inlineJavaScriptUsesMutatingFSAPI(code string) bool {
	for _, api := range []string{"writefile", "appendfile", "copyfile", "cp", "rename", "unlink", "rm", "mkdir"} {
		if strings.Contains(code, "promises."+api+"(") ||
			strings.Contains(code, "fs."+api+"(") ||
			strings.Contains(code, "require()."+api+"(") {
			return true
		}
	}
	return false
}

func inlineBunJavaScriptWritesFile(script string) bool {
	code := compactShellInlineCode(stripShellInlineQuotedLiterals(strings.ToLower(script)))
	return inlineJavaScriptWritesFile(script) ||
		strings.Contains(code, "bun.write(") ||
		strings.Contains(code, "bun.file().writer(")
}

func inlineDenoJavaScriptWritesFile(script string) bool {
	code := compactShellInlineCode(stripShellInlineQuotedLiterals(strings.ToLower(script)))
	for _, api := range []string{
		"writetextfile", "writetextfilesync", "writefile", "writefilesync",
		"copyfile", "copyfilesync", "rename", "renamesync",
		"remove", "removesync", "mkdir", "mkdirsync",
	} {
		if strings.Contains(code, "deno."+api+"(") {
			return true
		}
	}
	return inlineJavaScriptWritesFile(script)
}

func inlinePythonWritesFile(script string) bool {
	lower := strings.ToLower(script)
	code := compactShellInlineCode(stripShellInlineQuotedLiterals(lower))
	if strings.Contains(code, ".write_text(") || strings.Contains(code, ".write_bytes(") ||
		strings.Contains(code, ".touch(") || strings.Contains(code, ".mkdir(") || strings.Contains(code, ".unlink(") ||
		strings.Contains(code, ".rename(") || strings.Contains(code, ".replace(") || strings.Contains(code, ".rmdir(") ||
		strings.Contains(code, "os.remove(") || strings.Contains(code, "os.unlink(") || strings.Contains(code, "os.rmdir(") ||
		strings.Contains(code, "os.removedirs(") || strings.Contains(code, "os.rename(") || strings.Contains(code, "os.replace(") ||
		strings.Contains(code, "os.makedirs(") || strings.Contains(code, "shutil.copy") || strings.Contains(code, "shutil.move(") ||
		strings.Contains(code, "shutil.rmtree(") {
		return true
	}
	if !strings.Contains(code, "open(") {
		return false
	}
	return pythonInlineOpenUsesWriteMode(lower) ||
		strings.Contains(code, ".write(") || strings.Contains(code, ".writelines(")
}

func pythonInlineOpenUsesWriteMode(lowerScript string) bool {
	compact := compactShellInlineCode(lowerScript)
	for start := 0; start < len(compact); {
		idx := strings.Index(compact[start:], "open(")
		if idx < 0 {
			break
		}
		callStart := start + idx
		args, ok := shellInlineCallArguments(compact, callStart+len("open"))
		if ok && pythonOpenCallArgumentsUseWriteMode(args, callStart > 0 && compact[callStart-1] == '.') {
			return true
		}
		start = callStart + len("open(")
	}
	return false
}

func shellInlineCallArguments(compact string, openParen int) (string, bool) {
	if openParen < 0 || openParen >= len(compact) || compact[openParen] != '(' {
		return "", false
	}
	depth := 0
	quote := byte(0)
	for i := openParen; i < len(compact); i++ {
		ch := compact[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(compact) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return compact[openParen+1 : i], true
			}
		}
	}
	return "", false
}

func pythonOpenCallArgumentsUseWriteMode(args string, methodOpen bool) bool {
	for _, literal := range shellInlineStringLiterals(args) {
		if !pythonFileModeMayWrite(literal.Value) {
			continue
		}
		if pythonLiteralIsKeywordArgument(args, literal.Start, "mode") {
			return true
		}
		if methodOpen || pythonLiteralFollowsArgumentSeparator(args, literal.Start) {
			return true
		}
	}
	return false
}

type shellInlineStringLiteral struct {
	Value string
	Start int
}

func shellInlineStringLiterals(text string) []shellInlineStringLiteral {
	literals := make([]shellInlineStringLiteral, 0)
	for start := 0; start < len(text); {
		idxSingle := strings.IndexByte(text[start:], '\'')
		idxDouble := strings.IndexByte(text[start:], '"')
		idx := idxSingle
		quote := byte('\'')
		if idx < 0 || (idxDouble >= 0 && idxDouble < idx) {
			idx = idxDouble
			quote = '"'
		}
		if idx < 0 {
			break
		}
		literalStart := start + idx
		valueStart := literalStart + 1
		valueEnd := valueStart
		for valueEnd < len(text) {
			if text[valueEnd] == '\\' && valueEnd+1 < len(text) {
				valueEnd += 2
				continue
			}
			if text[valueEnd] == quote {
				break
			}
			valueEnd++
		}
		if valueEnd >= len(text) {
			break
		}
		literals = append(literals, shellInlineStringLiteral{Value: text[valueStart:valueEnd], Start: literalStart})
		start = valueEnd + 1
	}
	return literals
}

func pythonLiteralIsKeywordArgument(args string, literalStart int, keyword string) bool {
	prefix := keyword + "="
	return literalStart >= len(prefix) && args[literalStart-len(prefix):literalStart] == prefix
}

func pythonLiteralFollowsArgumentSeparator(args string, literalStart int) bool {
	return literalStart > 0 && args[literalStart-1] == ','
}

func pythonFileModeMayWrite(mode string) bool {
	if mode == "" {
		return false
	}
	for _, ch := range mode {
		if !strings.ContainsRune("rwaxbt+", ch) {
			return false
		}
	}
	if strings.ContainsAny(mode, "wax") {
		return true
	}
	return strings.Contains(mode, "r") && strings.Contains(mode, "+")
}

func compactShellInlineCode(text string) string {
	return strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "").Replace(text)
}

func stripShellInlineQuotedLiterals(text string) string {
	var out strings.Builder
	var quote rune
	for _, ch := range text {
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		out.WriteRune(ch)
	}
	return out.String()
}

func hasShellOutputRedirection(fields []string) bool {
	for _, field := range fields {
		token := normalizeShellCommandToken(field)
		// fd duplication (2>&1 / 1>&2) is harmless plumbing, not file output.
		// Both forms must stay exempt or the reviewer whitelist (which admits
		// both) and the high-risk classifier disagree on the same command.
		if token == "2>&1" || token == "1>&2" {
			continue
		}
		if isShellVerificationOutputRedirectionToken(token) {
			return true
		}
		if !strings.Contains(token, " ") && strings.Contains(token, ">") {
			return true
		}
	}
	return false
}

func hasShellPipeToTee(fields []string) bool {
	for i := 0; i+1 < len(fields); i++ {
		if normalizeShellCommandToken(fields[i]) != "|" {
			continue
		}
		next := commandNameBase(normalizeShellCommandToken(fields[i+1]))
		if next == "tee" || next == "tee-object" {
			return true
		}
	}
	return false
}

func hasShellCommandToken(normalizedCommand string, disallowed map[string]bool) bool {
	fields := shellCommandFields(normalizedCommand)
	commandPosition := true
	for i := 0; i < len(fields); i++ {
		token := normalizeShellCommandToken(fields[i])
		if token == "" {
			continue
		}
		if isShellCommandStartMarker(token) {
			commandPosition = true
			continue
		}
		if commandPosition {
			if consumed, ok := shellCommandPrefixLength(fields[i:]); ok {
				i += consumed - 1
				commandPosition = true
				continue
			}
			if disallowed[normalizeShellExecutableToken(token)] {
				return true
			}
		}
		commandPosition = false
	}
	return false
}

func normalizeShellCommandToken(field string) string {
	return strings.Trim(field, " \t\r\n'\"`(){}[]")
}

func normalizeShellExecutableToken(token string) string {
	lower := strings.ToLower(token)
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".ps1"} {
		if strings.HasSuffix(lower, suffix) {
			return token[:len(token)-len(suffix)]
		}
	}
	return token
}

func isShellVerificationOutputRedirectionToken(token string) bool {
	if token == "" || token == "2>&1" {
		return false
	}
	return token == ">" || token == ">>" || token == "1>" || token == "1>>" ||
		token == "2>" || token == "2>>" || token == "&>" || token == "&>>" ||
		token == "*>" || token == "*>>" || strings.HasPrefix(token, ">") ||
		strings.HasPrefix(token, "1>") || strings.HasPrefix(token, "2>") ||
		strings.HasPrefix(token, "&>") || strings.HasPrefix(token, "*>")
}

func isShellCommandBoundary(token string) bool {
	switch token {
	// "|&" is bash's stdout+stderr pipe — a command separator like "|" and
	// must reset command-position tracking, or "cmd1 |& rm -rf build" hides
	// the rm from every position-aware detector.
	case "|", "|&", ";", "&&", "||", "&", "(", ")":
		return true
	}
	return false
}

func isShellCommandStartMarker(token string) bool {
	return isShellCommandBoundary(token) || isShellCommandOptionStartMarker(token)
}

func isShellCommandOptionStartMarker(token string) bool {
	token = strings.ToLower(token)
	return token == "-command" || token == "/command" || token == "-c" || token == "/c"
}

func currentSegmentStartsWithShellWrapper(segment []string) bool {
	return len(segment) > 0 && isShellWrapperCommand(commandNameBase(segment[0]))
}

func isShellWrapperCommand(cmd string) bool {
	switch strings.ToLower(cmd) {
	case "bash", "sh", "zsh", "fish", "cmd", "powershell", "pwsh":
		return true
	}
	return false
}

func isShellWrapperCommandOptionForCommand(cmd, token string) bool {
	cmd = strings.ToLower(cmd)
	token = strings.ToLower(token)
	if !isShellWrapperCommand(cmd) {
		return false
	}
	if isShellCommandOptionStartMarker(token) {
		return true
	}
	switch cmd {
	case "bash", "sh", "zsh", "fish":
		return strings.HasPrefix(token, "-") && !strings.HasPrefix(token, "--") && strings.Contains(token[1:], "c")
	}
	return false
}

func shellCommandStartsAfterToken(token string, segment []string) bool {
	if isShellCommandBoundary(token) {
		return true
	}
	if len(segment) == 0 {
		return false
	}
	return isShellWrapperCommandOptionForCommand(commandNameBase(segment[0]), token)
}

func commandSegmentFields(fields []string) []string {
	segment := make([]string, 0, len(fields))
	for _, field := range fields {
		token := normalizeShellCommandToken(field)
		if isShellCommandBoundary(token) {
			break
		}
		segment = append(segment, token)
	}
	return segment
}

func shellCommandFields(command string) []string {
	var fields []string
	var current strings.Builder
	var quote byte
	flush := func(fromQuote bool) {
		field := strings.TrimSpace(current.String())
		current.Reset()
		if field == "" {
			return
		}
		if fromQuote && shouldExpandQuotedShellCommand(field, fields) {
			fields = append(fields, shellCommandFields(field)...)
			return
		}
		fields = append(fields, field)
	}
	for i := 0; i < len(command); i++ {
		ch := command[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				flush(true)
				continue
			}
			current.WriteByte(ch)
			continue
		}
		switch ch {
		case '\'', '"':
			flush(false)
			quote = ch
		case ' ', '\t', '\r', '\n':
			flush(false)
		case ';', '(', ')':
			flush(false)
			fields = append(fields, command[i:i+1])
		case '&':
			if current.Len() > 0 && strings.Contains(current.String(), ">") {
				current.WriteByte(ch)
				continue
			}
			flush(false)
			if i+1 < len(command) && command[i+1] == '&' {
				fields = append(fields, "&&")
				i++
			} else {
				fields = append(fields, "&")
			}
		case '|':
			flush(false)
			if i+1 < len(command) && command[i+1] == '|' {
				fields = append(fields, "||")
				i++
			} else {
				fields = append(fields, "|")
			}
		default:
			current.WriteByte(ch)
		}
	}
	flush(quote != 0)
	return fields
}

func shouldExpandQuotedShellCommand(field string, currentFields []string) bool {
	if quotedFieldIsShellWrapperCommandArgument(currentFields) {
		return true
	}
	raw := strings.Fields(strings.ToLower(strings.TrimSpace(field)))
	if len(raw) == 0 {
		return false
	}
	segment := make([]string, 0, len(raw))
	for _, token := range raw {
		if normalized := normalizeShellCommandToken(token); normalized != "" {
			segment = append(segment, normalized)
		}
	}
	return isSubAgentVerificationCommandSegment(segment) || currentSegmentStartsWithShellWrapper(segment)
}

func quotedFieldIsShellWrapperCommandArgument(fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	for i := len(fields) - 1; i >= 0; i-- {
		token := normalizeShellCommandToken(fields[i])
		if isShellCommandBoundary(token) {
			return false
		}
		if len(fields[:i+1]) > 0 && shellWrapperFieldsEndAtCommandOption(fields[:i+1]) {
			return true
		}
	}
	return false
}

func shellWrapperFieldsEndAtCommandOption(fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	cmd := commandNameBase(normalizeShellCommandToken(fields[0]))
	if !isShellWrapperCommand(cmd) {
		return false
	}
	for i := 1; i < len(fields); i++ {
		token := normalizeShellCommandToken(fields[i])
		if shellWrapperOptionConsumesValue(token) {
			i++
			continue
		}
		if isShellWrapperCommandOptionForCommand(cmd, token) {
			return i == len(fields)-1
		}
		if strings.HasPrefix(token, "-") || strings.HasPrefix(token, "/") {
			continue
		}
		return false
	}
	return false
}

func hasDisallowedGitCommand(normalizedCommand string) bool {
	fields := shellCommandFields(normalizedCommand)
	commandPosition := true
	for i := 0; i < len(fields); i++ {
		token := normalizeShellExecutableToken(normalizeShellCommandToken(fields[i]))
		if token == "" {
			continue
		}
		if isShellCommandStartMarker(token) {
			commandPosition = true
			continue
		}
		if commandPosition {
			if consumed, ok := shellCommandPrefixLength(fields[i:]); ok {
				i += consumed - 1
				commandPosition = true
				continue
			}
		}
		if token != "git" {
			commandPosition = false
			continue
		}
		if !commandPosition {
			commandPosition = false
			continue
		}
		for j := i + 1; j < len(fields); j++ {
			arg := normalizeShellCommandToken(fields[j])
			if isShellCommandBoundary(arg) {
				break
			}
			if arg == "-c" || arg == "--git-dir" || arg == "--work-tree" || arg == "--namespace" {
				j++
				continue
			}
			if strings.HasPrefix(arg, "-c=") || strings.HasPrefix(arg, "--git-dir=") || strings.HasPrefix(arg, "--work-tree=") || strings.HasPrefix(arg, "--namespace=") {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			switch arg {
			case "reset", "checkout", "restore", "switch", "merge", "rebase", "stash", "add", "commit", "apply", "am", "cherry-pick", "revert", "rm", "mv", "update-index", "read-tree":
				return true
			case "clean":
				return hasGitCleanForceFlag(commandSegmentFields(fields[j+1:]))
			}
			break
		}
		commandPosition = false
	}
	return false
}

func hasGitCleanForceFlag(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-f", "--force":
			return true
		case "-n", "--dry-run":
			continue
		}
		if strings.HasPrefix(arg, "-") && strings.Contains(arg, "f") {
			return true
		}
	}
	return false
}

func shellCommandPrefixLength(fields []string) (int, bool) {
	if len(fields) == 0 {
		return 0, false
	}
	token := normalizeShellCommandToken(fields[0])
	cmd := strings.ToLower(normalizeShellExecutableToken(token))
	switch {
	case isShellEnvAssignment(cmd):
		return 1, true
	case cmd == "cross-env" || cmd == "cross-env-shell" || cmd == "time":
		return 1, true
	case cmd == "env":
		consumed := 1
		for consumed < len(fields) {
			next := normalizeShellCommandToken(fields[consumed])
			if isShellEnvAssignment(next) {
				consumed++
				continue
			}
			if envOptionConsumesValue(next) {
				consumed++
				if consumed < len(fields) {
					consumed++
				}
				continue
			}
			if strings.HasPrefix(next, "-") {
				consumed++
				continue
			}
			break
		}
		return consumed, true
	case isShellWrapperCommand(cmd):
		if consumed, ok := shellWrapperCommandPrefixLength(fields); ok {
			return consumed, true
		}
	}
	return 0, false
}

func shellWrapperCommandPrefixLength(fields []string) (int, bool) {
	if len(fields) == 0 {
		return 0, false
	}
	cmd := commandNameBase(fields[0])
	consumed := 1
	for consumed < len(fields) {
		next := normalizeShellCommandToken(fields[consumed])
		if shellWrapperOptionConsumesValue(next) {
			consumed++
			if consumed < len(fields) {
				consumed++
			}
			continue
		}
		if isShellWrapperCommandOptionForCommand(cmd, next) {
			return consumed + 1, true
		}
		if strings.HasPrefix(next, "-") || strings.HasPrefix(next, "/") {
			consumed++
			continue
		}
		break
	}
	return 0, false
}

func shellWrapperOptionConsumesValue(option string) bool {
	switch strings.ToLower(option) {
	case "-o", "+o", "--rcfile", "--init-file",
		"-executionpolicy", "/executionpolicy", "-inputformat", "/inputformat", "-outputformat", "/outputformat", "-configurationname", "/configurationname":
		// bash -o takes the option name as the next argument. That name is not
		// the program. -c still marks where the command string starts.
		return true
	}
	return false
}

func envOptionConsumesValue(option string) bool {
	switch option {
	case "-u", "--unset", "-C", "--chdir", "-S", "--split-string":
		return true
	}
	return false
}

// envLoweredChdirTakesDirectory reports env -C after a parser has lowercased
// the line, so -C arrives as -c. The next token is the directory, including a
// relative name such as build. A following flag is left for the option walk.
// The deny-path walker keeps option case and does not use this function.
func envLoweredChdirTakesDirectory(option string, args []string) bool {
	if option != "-c" || len(args) < 2 {
		return false
	}
	return !strings.HasPrefix(args[1], "-")
}

func hasRecursiveDeleteFlag(normalizedCommand string) bool {
	fields := strings.Fields(normalizedCommand)
	for _, field := range fields {
		switch field {
		case "-r", "-recurse", "-recursive", "/s":
			return true
		}
		if strings.HasPrefix(field, "-") && strings.Contains(field, "r") && strings.Contains(field, "f") {
			return true
		}
	}
	return false
}

func (c *codingSubAgentCallbacks) toolGitDiffResult(args map[string]interface{}) codingToolExecutionResult {
	workDir, _ := args["path"].(string)
	if workDir == "" {
		workDir = c.projectPath()
	}
	if workDir == "" {
		workDir = "."
	}

	staged, _ := args["staged"].(bool)
	ctx, cancel := c.toolContext()
	defer cancel()
	// The wording, the untracked block and the truncation rule come from the
	// shared contract, so the cloud's git_diff reads the same diff.
	text, nonGit, err := codingagent.GitDiffInspect(ctx, localGitDiffRunner{c: c}, workDir, staged)
	if err != nil {
		if nonGit {
			// A workspace without a repository is not a failure: the file
			// changes were tracked by the coding audit instead.
			return codingToolExecutionResult{
				Text:    codingagent.GitDiffNonGitSummary(workDir),
				Outcome: codingToolOutcomeSuccess,
			}
		}
		return codingToolExecutionResult{Text: err.Error(), Outcome: codingToolOutcomeFailed}
	}
	return codingToolExecutionResult{Text: text, Outcome: codingToolOutcomeSuccess}
}

// localGitDiffRunner runs the read-only git commands behind git_diff.
//
// The diff itself goes through the audited shell so the command lands in
// the coding ledger with the rest of the shell traffic; the two probes run
// git directly.
type localGitDiffRunner struct {
	c *codingSubAgentCallbacks
}

func (r localGitDiffRunner) Diff(ctx context.Context, dir string, staged bool) (string, error) {
	// The raw streams are needed here: the diff is joined by the shared
	// contract, not by the shell wrapper.
	result := executeCodingBashCaptured(ctx, map[string]interface{}{
		"command":     codingagent.GitDiffCommand(staged),
		"working_dir": dir,
		"timeout":     float64(30),
	}).toolResult()
	if result.Outcome != codingToolOutcomeSuccess {
		return "", errors.New(codingagent.GitDiffFailedMessage(gitDiffFailureDetail(result)))
	}
	// The shared join presents git's two streams the way the cloud does, so
	// the same change reads the same on both surfaces.
	return codingagent.GitDiffJoinOutput(result.Stdout, result.Stderr), nil
}

// gitDiffFailureDetail is the part of a failed shell run worth reporting:
// the warning block git printed, or the wrapper's own text when git printed
// nothing at all.
func gitDiffFailureDetail(result codingToolExecutionResult) string {
	if detail := strings.TrimSpace(result.Stderr); detail != "" {
		return detail
	}
	return stripCodingBashStatusNoise(result.Text)
}

func (r localGitDiffRunner) UntrackedFiles(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, passthroughRuntimeProgram("git"), "-C", dir, "ls-files", "--others", "--exclude-standard", "--", ".")
	hideCommandWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSpace(string(output)), "\n"), nil
}

func (r localGitDiffRunner) WorkTree(ctx context.Context, dir string) (bool, string, error) {
	cmd := exec.CommandContext(ctx, passthroughRuntimeProgram("git"), "-C", dir, "rev-parse", "--is-inside-work-tree")
	hideCommandWindow(cmd)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return false, string(output), err
	}
	return strings.TrimSpace(string(output)) == "true", string(output), nil
}

// stripCodingBashStatusNoise removes the shell wrapper's own status lines so
// a git_diff result is what git printed. Every other bash call keeps its exit
// status: models look for it.
func stripCodingBashStatusNoise(text string) string {
	text = strings.TrimRight(text, "\r\n")
	if idx := strings.LastIndex(text, "\ncommand exited with code "); idx >= 0 {
		text = text[:idx]
	} else if strings.HasPrefix(text, "command exited with code ") {
		text = ""
	}
	text = strings.TrimRight(text, "\r\n")
	// The wrapper reports an empty run in the language of the host shell.
	// Both markers mean the same thing: the command printed nothing.
	switch strings.TrimSpace(text) {
	case "", "(command completed with no output)", "(命令执行完成，无输出)":
		return ""
	}
	return text
}

func subAgentGitDiffUnavailableBecauseNonGit(text string) bool {
	// The marker list belongs to the shared contract: the desktop gate and
	// the cloud tool have to read "not a repository" the same way.
	return codingagent.GitDiffOutputLooksNonGit(text)
}

// subAgentIsDashSeparatorLine reports agent-inserted probe separators such as
// echo "---" between git status/diff/log probes.
func subAgentIsDashSeparatorLine(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r != '-' {
			return false
		}
	}
	// Require at least "--" so a lone "-" cannot hide real one-character output.
	n := utf8.RuneCountInString(text)
	return n >= 2 && n <= 40
}

// subAgentIsExitMarkerLine reports instrumented remote bash / ACP exit markers
// with a numeric code (e.g. "EXIT: 128", "---EXIT_CODE:1"). Non-numeric lines
// such as printf format strings are not treated as markers.
func subAgentIsExitMarkerLine(text string) bool {
	_, ok := remoteCodingParseExitMarker(text)
	return ok
}

// subAgentLooksLikeBase64BlobLine reports wrapped base64 payload lines from the
// remote bash transport (`eval "$(echo '....' | base64 -d)"`).
// Threshold stays above 40-char git object ids so a lone SHA is not treated as
// transport noise and soft-skipped away.
func subAgentLooksLikeBase64BlobLine(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	// Keep the trailing quote/paren crumbs from wrapped eval payloads.
	text = strings.Trim(text, "`'\"| )")
	if len(text) < 48 {
		return false
	}
	for _, r := range text {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '+', r == '/', r == '=':
			continue
		default:
			return false
		}
	}
	return true
}

// subAgentLastExitMarkerLineIndex returns the index of the last instrumented
// exit marker line, or -1 when none is present.
func subAgentLastExitMarkerLineIndex(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if subAgentIsExitMarkerLine(lines[i]) {
			return i
		}
	}
	return -1
}

// subAgentRemoteShellNoiseLine reports PTY/SSH envelope and remote bash wrapper
// scaffolding that must not count as git self-check diagnostic body.
func subAgentRemoteShellNoiseLine(line string) bool {
	text := strings.TrimSpace(remoteCodingStripSimpleANSI(line))
	if text == "" {
		return true
	}
	// OSC title sequences often precede the real prompt on the same line.
	if i := strings.IndexByte(text, '\x07'); i >= 0 {
		text = strings.TrimSpace(text[i+1:])
		if text == "" {
			return true
		}
	}
	if subAgentIsExitMarkerLine(text) || subAgentIsDashSeparatorLine(text) {
		return true
	}
	if strings.HasPrefix(text, "[ssh_") || strings.Contains(text, "状态:") {
		return true
	}
	if strings.HasPrefix(text, "$ ") {
		return true
	}
	if strings.Contains(text, "base64 -d") || strings.Contains(text, "__maclaw_") {
		return true
	}
	if strings.HasPrefix(text, "eval ") || strings.HasPrefix(text, "sh -lc ") {
		return true
	}
	if subAgentLooksLikeBase64BlobLine(text) {
		return true
	}
	// remoteBashCommandWithExitMarker scaffolding echoed by the PTY.
	switch {
	case strings.HasPrefix(text, "if ["),
		text == "else",
		text == "fi",
		strings.HasPrefix(text, "printf "),
		strings.HasPrefix(text, "cd '"),
		strings.HasPrefix(text, "cd \""):
		return true
	}
	// Shell prompts after the command finishes.
	if strings.Contains(text, "@") && (strings.HasSuffix(text, "#") || strings.HasSuffix(text, "$")) {
		return true
	}
	if strings.HasPrefix(text, "(base)") && strings.Contains(text, "@") {
		return true
	}
	return false
}

// subAgentDiffSelfCheckMeaningfulBodyEmpty reports whether a failed git
// diff/status self-check produced no real diagnostic body — only exit markers,
// agent separators (echo "---"), and remote SSH/PTY wrapper noise. This is the
// common shape when agents run `git ... 2>/dev/null` outside a repo.
func subAgentDiffSelfCheckMeaningfulBodyEmpty(summary string) bool {
	lines := strings.Split(strings.ReplaceAll(summary, "\r\n", "\n"), "\n")
	// Ignore everything after the last EXIT marker (prompt / shell chrome).
	end := len(lines)
	if idx := subAgentLastExitMarkerLineIndex(lines); idx >= 0 {
		end = idx
	}
	for i := 0; i < end; i++ {
		if subAgentRemoteShellNoiseLine(lines[i]) {
			continue
		}
		return false
	}
	return true
}

// subAgentCommandSilencesGitStderr detects agent habits that hide
// "fatal: not a git repository" from quality-gate text matching.
// It scopes the redirection check to the git self-check segment itself so
// unrelated commands in the same pipeline (e.g. `git status; ls _tmp* 2>/dev/null`)
// are not falsely rejected.
func subAgentCommandSilencesGitStderr(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	for _, segment := range shellCommandSegments(command) {
		segment = stripVerificationCommandPrefixes(segment)
		if !isSubAgentGitSelfCheckSegment(segment) {
			continue
		}
		segLower := strings.ToLower(strings.Join(segment, " "))
		if shellSegmentSilencesStderr(segLower) {
			return true
		}
	}
	return false
}

func isSubAgentGitSelfCheckSegment(segment []string) bool {
	if len(segment) < 2 || commandNameBase(strings.ToLower(segment[0])) != "git" {
		return false
	}
	switch strings.ToLower(segment[1]) {
	case "diff", "status":
		return true
	case "rev-parse":
		for _, arg := range segment[2:] {
			if normalizeShellExecutableToken(strings.ToLower(arg)) == "--is-inside-work-tree" {
				return true
			}
		}
	}
	return false
}

func shellSegmentSilencesStderr(lower string) bool {
	switch {
	case strings.Contains(lower, "2>/dev/null"),
		strings.Contains(lower, "2> /dev/null"),
		strings.Contains(lower, "2>&-"),
		strings.Contains(lower, "&>/dev/null"),
		strings.Contains(lower, "&> /dev/null"),
		strings.Contains(lower, ">&/dev/null"),
		strings.Contains(lower, ">& /dev/null"):
		return true
	}
	// Full-discard forms: >/dev/null 2>&1  and  2>&1 >/dev/null
	hasStdoutNull := strings.Contains(lower, ">/dev/null") || strings.Contains(lower, "> /dev/null")
	hasStderrMerge := strings.Contains(lower, "2>&1")
	return hasStdoutNull && hasStderrMerge
}

// subAgentCommandIsPureGitSelfCheckProbes reports commands that only run git
// self-check probes (plus cd/echo separators). Mixed pipelines that also run
// make/test/etc. must not soft-skip via the "stderr silenced + empty body"
// fallback when the trailing EXIT marker was truncated.
func subAgentCommandIsPureGitSelfCheckProbes(command string) bool {
	if !isSubAgentDiffSelfCheckCommand(command) {
		return false
	}
	segments := shellCommandSegments(command)
	if len(segments) == 0 {
		return false
	}
	for _, segment := range segments {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		cmd := commandNameBase(segment[0])
		switch cmd {
		case "cd", "echo", "printf", "true", ":":
			continue
		case "git":
			if len(segment) < 2 {
				return false
			}
			switch segment[1] {
			case "diff", "status", "log", "show", "branch", "ls-files", "describe":
				continue
			case "rev-parse":
				// Only the work-tree probe is a soft self-check companion.
				ok := false
				for _, arg := range segment[2:] {
					if normalizeShellExecutableToken(arg) == "--is-inside-work-tree" {
						ok = true
						break
					}
				}
				if !ok {
					return false
				}
				continue
			default:
				// Mutating / unrelated git subcommands are not soft self-checks.
				return false
			}
		default:
			return false
		}
	}
	return true
}

// subAgentDiffSelfCheckLooksLikeSilencedNonGitFailure detects non-repo git
// self-checks whose stderr was redirected away (2>/dev/null), leaving only
// EXIT: 128 (or a truncated summary without the exit line) plus empty /
// separator / SSH-wrapper body. Real git fatals that still surface text
// (bad revision, lock, permission, …) keep a non-empty body and remain hard.
func subAgentDiffSelfCheckLooksLikeSilencedNonGitFailure(cmd CodingSubAgentCommandResult) bool {
	if !subAgentDiffSelfCheckMeaningfulBodyEmpty(cmd.Summary) {
		return false
	}
	pure := subAgentCommandIsPureGitSelfCheckProbes(cmd.Command)
	silenced := subAgentCommandSilencesGitStderr(cmd.Command)
	if code, ok := remoteCodingParseExitMarker(cmd.Summary); ok {
		if code != 128 {
			return false
		}
		// EXIT 128 + empty body:
		// - pure git probes → soft (classic non-repo / missing git metadata)
		// - stderr silenced → soft (diagnostic text was discarded)
		// - mixed non-silenced pipelines stay hard so we do not mask other fatals
		return pure || silenced
	}
	// No EXIT marker (often truncated audit text): only soft-skip pure git
	// probe commands that also silenced stderr. Mixed commands like
	// `git status 2>/dev/null; make` must stay hard when EXIT is unknown.
	return pure && silenced
}

func (c *codingSubAgentCallbacks) projectPath() string {
	if c == nil || c.subagent == nil {
		return ""
	}
	return strings.TrimSpace(c.subagent.projectPath)
}

func codingSubAgentToolNameList() []string {
	names := make([]string, 0, len(codingSubAgentToolNames))
	for n := range codingSubAgentToolNames {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func canonicalCodingSubAgentToolName(name string) string {
	trimmed := strings.TrimSpace(name)
	if codingSubAgentToolNames[trimmed] {
		return trimmed
	}
	// Check dynamic tools (case-sensitive first).
	if codingSubAgentDynamicToolNames[trimmed] {
		return trimmed
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "grep_search":
		return "ripgrep"
	case "search_files":
		return "Glob"
	}
	for _, candidate := range codingSubAgentToolOrder {
		if strings.ToLower(candidate) == lower {
			return candidate
		}
	}
	// Case-insensitive check for dynamic tools.
	for dyn := range codingSubAgentDynamicToolNames {
		if strings.ToLower(dyn) == lower {
			return dyn
		}
	}
	return trimmed
}

func (c *codingSubAgentCallbacks) trackFile(path string) {
	displayPath := c.displayProjectPath(path)
	canonicalKey := canonicalCodingPath(path)
	c.mu.Lock()
	if c.filesModified == nil {
		c.filesModified = make(map[string]bool)
	}
	c.filesModified[displayPath] = true
	if canonicalKey != "" {
		if c.filesWrittenCanonical == nil {
			c.filesWrittenCanonical = make(map[string]bool)
		}
		c.filesWrittenCanonical[canonicalKey] = true
		if c.fileLineMutationCounts == nil {
			c.fileLineMutationCounts = make(map[string]int)
		}
		c.fileLineMutationCounts[canonicalKey]++
		if c.fileLineMutationCounts[canonicalKey] > 1 {
			if _, hasBaseline := c.fileLineBaselines[canonicalKey]; !hasBaseline {
				// Exact per-operation evidence from the first mutation is net evidence
				// only while it remains the sole mutation. Without a start-of-turn
				// baseline, downgrade it before a later operation can look precise.
				matched := false
				for deltaKey, stat := range c.fileLineDeltas {
					if !subAgentDiffEvidencePathsMatch(deltaKey, canonicalKey) {
						continue
					}
					matched = true
					stat.Insertions = 0
					stat.Deletions = 0
					stat.HasCounts = false
					c.fileLineDeltas[deltaKey] = stat
				}
				if !matched {
					if c.fileLineDeltas == nil {
						c.fileLineDeltas = make(map[string]SubAgentFileDiffStat)
					}
					c.fileLineDeltas[filepath.ToSlash(canonicalKey)] = SubAgentFileDiffStat{Path: displayPath, HasCounts: false}
				}
			}
		}
	}
	seq := c.nextEventSeqLocked()
	if c.firstEditSeq == 0 {
		c.firstEditSeq = seq
	}
	c.lastEditSeq = seq
	c.mutationEventCount++
	c.lastMutationLoopIteration = c.lastLoopIteration
	c.resetMidWaveNudgeLocked()
	count := len(c.filesModified)
	c.mu.Unlock()
	c.emitDiffUpdatedEvent(displayPath, count)
}

func (c *codingSubAgentCallbacks) trackCreatedFile(path string) {
	displayPath := c.displayProjectPath(path)
	canonicalKey := canonicalCodingPath(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filesCreated == nil {
		c.filesCreated = make(map[string]bool)
	}
	c.filesCreated[displayPath] = true
	if canonicalKey != "" {
		if c.filesWrittenCanonical == nil {
			c.filesWrittenCanonical = make(map[string]bool)
		}
		c.filesWrittenCanonical[canonicalKey] = true
	}
	c.mutationEventCount++
	c.lastMutationLoopIteration = c.lastLoopIteration
	c.resetMidWaveNudgeLocked()
}

func (c *codingSubAgentCallbacks) noteObservedFileSymbols(path, source string) {
	if c == nil || strings.TrimSpace(path) == "" || source == "" {
		return
	}
	key := canonicalCodingPath(path)
	shown := filepath.ToSlash(strings.TrimSpace(c.displayProjectPath(key)))
	if shown == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	codingHandoffAccumulateSymbols(&c.observedSymbols, shown, source)
}

func (c *codingSubAgentCallbacks) hostObservedSymbols() map[string]map[string]struct{} {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return codingHandoffCopySymbols(c.observedSymbols)
}

func (c *codingSubAgentCallbacks) trackReadFile(path string) {
	snap, err := snapshotCodingFile(path)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filesRead == nil {
		c.filesRead = make(map[string]bool)
	}
	if c.fileSnapshots == nil {
		c.fileSnapshots = make(map[string]codingFileSnapshot)
	}
	key := canonicalCodingPath(path)
	if c.bashRanInWave {
		waveBase, hasWaveBase := c.waveSnapshotBaseline[key]
		prev, hadPrev := c.fileSnapshots[key]
		if (hasWaveBase && snap != waveBase) || (!hasWaveBase && hadPrev && snap != prev) {
			c.mutationEventCount++
			c.lastMutationLoopIteration = c.lastLoopIteration
			c.resetMidWaveNudgeLocked()
		}
	}
	c.dropCodegraphFileCacheIfChangedLocked(key, snap)
	c.filesRead[key] = true
	c.fileSnapshots[key] = snap
	if c.waveSnapshotBaseline != nil {
		c.waveSnapshotBaseline[key] = snap
	}
	seq := c.nextEventSeqLocked()
	if c.firstReadSeq == 0 {
		c.firstReadSeq = seq
	}
}

func (c *codingSubAgentCallbacks) nextEventSeqLocked() uint64 {
	c.eventSeq++
	return c.eventSeq
}

func (c *codingSubAgentCallbacks) exploredBeforeFirstEdit() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.firstEditSeq == 0 {
		return true
	}
	return (c.firstReadSeq > 0 && c.firstReadSeq < c.firstEditSeq) || (c.firstSearchSeq > 0 && c.firstSearchSeq < c.firstEditSeq)
}

func (c *codingSubAgentCallbacks) lastEditSequence() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastEditSeq
}

func (c *codingSubAgentCallbacks) getFilesModified() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	files := make([]string, 0, len(c.filesModified))
	for f := range c.filesModified {
		files = append(files, f)
	}
	sort.Strings(files)
	return files
}

func (c *codingSubAgentCallbacks) getFilesCreated() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	files := make([]string, 0, len(c.filesCreated))
	for f := range c.filesCreated {
		files = append(files, f)
	}
	sort.Strings(files)
	return files
}

func (c *codingSubAgentCallbacks) getFilesRead() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	files := make([]string, 0, len(c.filesRead))
	for f := range c.filesRead {
		files = append(files, c.displayProjectPath(f))
	}
	sort.Strings(files)
	return files
}

// getObservedFilesRead returns every file the subagent read in this task,
// including windowed reads of codegraph-indexed files and codegraph-redirected
// surveys recorded in seenReadFiles (which intentionally bypass trackReadFile
// so edit snapshots are not populated). Used by compaction so the model sees
// all already-inspected files instead of re-reading them after compaction.
func (c *codingSubAgentCallbacks) getObservedFilesRead() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := make(map[string]struct{}, len(c.filesRead)+len(c.seenReadFiles))
	for f := range c.filesRead {
		if d := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(c.displayProjectPath(f)), "./")); d != "" {
			seen[d] = struct{}{}
		}
	}
	for f := range c.seenReadFiles {
		if d := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(f), "./")); d != "" {
			seen[d] = struct{}{}
		}
	}
	files := make([]string, 0, len(seen))
	for f := range seen {
		files = append(files, f)
	}
	sort.Strings(files)
	return files
}

func (c *codingSubAgentCallbacks) displayProjectPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if c.subagent == nil || strings.TrimSpace(c.subagent.projectPath) == "" {
		return filepath.Clean(path)
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	absProject, err := filepath.Abs(c.subagent.projectPath)
	if err != nil {
		return filepath.Clean(path)
	}
	absProject = filepath.Clean(absProject)
	if err := codingScopeDirExists(absProject); err != nil {
		return filepath.Clean(path)
	}
	realProject, err := evalCodingScopePath(absProject)
	if err != nil {
		return filepath.Clean(path)
	}
	realPath, err := evalCodingScopePath(absPath)
	if err != nil {
		return filepath.Clean(path)
	}
	if ok, err := pathWithinCleanDir(realPath, realProject); err == nil && ok {
		if rel, err := filepath.Rel(realProject, realPath); err == nil && rel != "." {
			return filepath.ToSlash(rel)
		}
	}
	if ok, err := pathWithinCleanDir(absPath, absProject); err == nil && ok {
		return filepath.Clean(realPath)
	}
	return filepath.Clean(path)
}

func (c *codingSubAgentCallbacks) trackGitDiff(result string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seq := c.nextEventSeqLocked()
	c.gitDiffChecked = true
	c.lastGitDiff = compactSubAgentDiff(result)
	c.lastDiffSeq = seq
}

func (c *codingSubAgentCallbacks) rejectEmptyFinalGitDiff() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gitDiffChecked = false
}

func (c *codingSubAgentCallbacks) trackCommandResult(args map[string]interface{}, result string, succeeded bool) {
	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" {
		return
	}
	workDir, _ := args["working_dir"].(string)
	expectNonZero := boolVal(args, "expect_nonzero")
	c.mu.Lock()
	defer c.mu.Unlock()
	seq := c.nextEventSeqLocked()
	c.commandsRun = append(c.commandsRun, CodingSubAgentCommandResult{
		Command:       command,
		WorkingDir:    workDir,
		Succeeded:     succeeded,
		ExpectNonZero: expectNonZero,
		Summary:       compactCommandResult(result),
		seq:           seq,
	})
	if succeeded && isCodeGraphExplorationCommand(command) {
		search := CodingSubAgentSearchResult{
			Tool:      "codegraph",
			Query:     compactSubAgentSearchText(codeGraphExplorationQuery(command)),
			Path:      compactSubAgentPathText(c.displayProjectPath(workDir)),
			Succeeded: true,
			Summary:   compactSearchResult(result),
			seq:       seq,
		}
		c.searchesRun = append(c.searchesRun, search)
		if c.firstSearchSeq == 0 && !subAgentSearchSuccessLooksEmpty(search) {
			c.firstSearchSeq = seq
		}
	}
}

// acceptHistoricalVerify records that a non-zero Go verify exited only on
// findings outside this task. Quality accounting treats that command as
// passed so a later gate does not reopen the same historical vet.
func (c *codingSubAgentCallbacks) acceptHistoricalVerify(command string) {
	if c == nil {
		return
	}
	want := normalizedSubAgentVerificationCommand(command)
	if want == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.commandsRun) - 1; i >= 0; i-- {
		if normalizedSubAgentVerificationCommand(c.commandsRun[i].Command) != want || c.commandsRun[i].Succeeded {
			continue
		}
		c.commandsRun[i].Succeeded = true
		if !strings.Contains(c.commandsRun[i].Summary, "ignored unrelated historical findings") {
			c.commandsRun[i].Summary = "ignored unrelated historical findings\n" + c.commandsRun[i].Summary
		}
		return
	}
}

// taskPermissionOwnerID is the coding-task tab whose 以后允许 / 完全控制 grant
// this agent must re-read. Nested children keep it separately because their
// loop context is not the parent session.
func (s *CodingSubAgent) taskPermissionOwnerID() string {
	if s == nil {
		return ""
	}
	if id := strings.TrimSpace(s.permissionOwnerID); id != "" {
		return id
	}
	if s.loopCtx != nil {
		return strings.TrimSpace(s.loopCtx.UserID)
	}
	return ""
}

// refreshTaskCommandAllowance re-reads the task tab's 以后允许 / 完全控制 grant
// so a child started before the user answered still skips later commands, and
// a child already running asks again after the user returns to 请求授权.
func (c *codingSubAgentCallbacks) refreshTaskCommandAllowance() {
	if c == nil || c.subagent == nil || c.subagent.scopeApproval == nil || c.subagent.handler == nil {
		return
	}
	// No task tab to re-read. Keep an in-memory grant; an empty owner must not
	// look like the user switched back to 请求授权.
	owner := c.subagent.taskPermissionOwnerID()
	if owner == "" {
		return
	}
	if c.subagent.handler.taskCommandsAutoAllowed(owner) {
		if !c.subagent.scopeApproval.highRiskApproved() {
			c.subagent.scopeApproval.grantHighRiskFullAccess()
		}
		return
	}
	if c.subagent.scopeApproval.highRiskApproved() {
		c.subagent.scopeApproval.revokeHighRiskFullAccess()
	}
}

// guardCodingShellCommand runs the bash guardrails for one command and returns
// the rejection the caller must surface, or "" when the command may execute.
// The order is deliberate: hard blocks come before anything the user can wave
// through, and a command the user already allowed is not queued up for a second
// prompt from a later guardrail.
func (c *codingSubAgentCallbacks) guardCodingShellCommand(command, workingDir string) string {
	c.refreshTaskCommandAllowance()
	// cmd.exe does not treat single quotes as quotes. This host runs unquoted
	// || and vcvars recipes with cmd.exe, so a single-quoted & or | is a
	// second command by the time the process starts. Judge that command.
	// Remote bash keeps the original text; it honors single quotes.
	command = codingCommandJudgedForHost(command)
	// The coding SubAgent owns the builtin ssh tool. A shell ssh bypasses its
	// session, credential, and timeout handling and fails with the local
	// machine's key config instead (the server only has a stored password),
	// so this is a hard block rather than something the user can approve.
	if rejection, rejected := tool.RejectRawSSHCommand(command); rejected {
		if !c.hostSSHClientOffered() {
			return "[system rejected] raw ssh/scp/sftp/remote-rsync command execution is disabled and the builtin ssh tool is not offered on this request surface."
		}
		return rejection
	}
	// A repository inquiry stays a hard block. Its run report states
	// "只读检查：未修改任何文件" purely from the request kind, so approving a command
	// past this guardrail would make the report claim something untrue.
	// Widening this needs the report to become evidence-based first.
	if codingTaskLooksInquiry(c.task) {
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			return msg
		}
		// cmd.exe expands %NAME% and %NAME:modifier% before it parses & and |,
		// including inside double quotes. A space after the colon is still
		// the modifier. Judge that only when this host actually hands the
		// line to cmd.exe. PowerShell keeps %H%n%s literal, and remote bash
		// never reaches this check.
		if _, ok := windowsCodingCmdLine(command); ok && codingCmdPercentExpansion(command) {
			return "cmd percent expansion is unavailable for a read-only repository inquiry"
		}
	}
	// A run/build/demo guardrail decides what runs without asking, not what may
	// run at all, so the user gets the final say instead of the agent
	// dead-ending and inventing a reason for the refusal.
	approved := false
	if codingTaskLooksOperational(c.task) {
		if guarded := rejectCodingOperationalShellCommand(command); guarded != "" {
			if msg := c.approveGuardedShellCommand(command, workingDir, guarded); msg != "" {
				return msg
			}
			approved = true
		}
	}
	// Hard block: never offer high-risk approval for silenced git self-checks.
	if msg := rejectSilencedGitSelfCheckCommand(command); msg != "" {
		return msg
	}
	if msg := rejectDisallowedCodingBashCommand(command); msg != "" && !approved {
		if c != nil && c.subagent != nil && c.subagent.scopeApproval != nil {
			msg = c.subagent.scopeApproval.checkHighRisk("bash", command, c.projectPath(), workingDir, msg)
		}
		if msg != "" {
			return msg
		}
	}
	return ""
}

// approveGuardedShellCommand gives the user the final say over a command that a
// task-mode guardrail turned down.  The guardrail decides what may run without
// asking rather than what may run at all, so an agent that needs a wider
// command surfaces the request instead of dead-ending and inventing a reason
// for the refusal.  It returns "" once the user allows the call, and the
// original rejection otherwise, so a missing approval channel keeps the
// guardrail intact.
func (c *codingSubAgentCallbacks) approveGuardedShellCommand(command, workingDir, rejection string) string {
	return c.approveGuardedToolCommand("bash", command, workingDir, rejection)
}

// approveGuardedToolCommand is the tool-neutral form of the task-mode guard
// approval, used by both local bash and the builtin ssh channel.
func (c *codingSubAgentCallbacks) approveGuardedToolCommand(toolName, command, workingDir, rejection string) string {
	if rejection == "" {
		return ""
	}
	if c == nil || c.subagent == nil || c.subagent.scopeApproval == nil {
		return rejection
	}
	if strings.TrimSpace(toolName) == "" {
		toolName = "bash"
	}
	return c.subagent.scopeApproval.checkTaskModeGuard(toolName, command, c.projectPath(), workingDir, rejection)
}

func (c *codingSubAgentCallbacks) rejectToolCall(toolName string, args map[string]interface{}, result string) string {
	c.trackGuardrailViolation(toolName, args, result)
	return result
}

// rejectProjectScope records a scope breach and returns it as a blocked tool
// result. A requested path that stops on a file is an argument the model can
// correct. Recording that argument failed the step and skipped the rest of
// the plan.
func (c *codingSubAgentCallbacks) rejectProjectScope(toolName string, args map[string]interface{}, reply codingScopeReply) codingToolExecutionResult {
	if reply.argument {
		return codingToolExecutionResult{Text: reply.text, Outcome: codingToolOutcomeFailed}
	}
	return codingToolExecutionResult{Text: c.rejectToolCall(toolName, args, reply.text), Outcome: codingToolOutcomeBlocked}
}

func (c *codingSubAgentCallbacks) trackGuardrailViolation(toolName string, args map[string]interface{}, result string) {
	path, _ := args["path"].(string)
	if path == "" {
		path, _ = args["working_dir"].(string)
	}
	if path == "" {
		path, _ = args["image_path"].(string)
	}
	if path == "" {
		path, _ = args["output_path"].(string)
	}
	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" {
		command, _ = args["initial_command"].(string)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	seq := c.nextEventSeqLocked()
	c.guardrails = append(c.guardrails, CodingSubAgentGuardrailViolation{
		Tool:     toolName,
		Category: classifyCodingGuardrailCategory(toolName, path, command, result),
		Path:     c.displayProjectPath(path),
		Command:  command,
		Summary:  compactGuardrailSummary(result),
		seq:      seq,
	})
}

func isCodeGraphExplorationCommand(command string) bool {
	for _, segment := range shellCommandSegments(strings.ToLower(strings.Join(strings.Fields(command), " "))) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) >= 2 && commandNameBase(segment[0]) == "codegraph" {
			switch segment[1] {
			case "explore", "node":
				return true
			}
		}
	}
	return false
}

func codeGraphExplorationQuery(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return "codegraph"
	}
	return command
}

func (c *codingSubAgentCallbacks) trackDynamicToolResult(toolName, name, result string, succeeded bool) {
	toolName = strings.TrimSpace(toolName)
	name = strings.TrimSpace(name)
	if toolName == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	seq := c.nextEventSeqLocked()
	c.dynamicTools = append(c.dynamicTools, CodingSubAgentDynamicToolResult{
		Tool:      toolName,
		Name:      compactSubAgentSearchText(name),
		Succeeded: succeeded,
		Summary:   compactCommandResult(result),
		seq:       seq,
	})
}

func (c *codingSubAgentCallbacks) dynamicToolResultCount() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.dynamicTools)
}

func (c *codingSubAgentCallbacks) trackRejectedDynamicToolResult(toolName, argsJSON, result string, initialCount int) {
	if c == nil || initialCount < 0 || !codingSubAgentDynamicToolNames[toolName] {
		return
	}
	if c.dynamicToolResultCount() != initialCount {
		return
	}
	c.trackDynamicToolResult(toolName, dynamicToolEvidenceName(toolName, argsJSON), result, false)
}

func dynamicToolEvidenceName(toolName, argsJSON string) string {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(normalizeCodingSubAgentToolArguments(argsJSON)), &args); err != nil {
		return ""
	}
	switch canonicalCodingSubAgentToolName(toolName) {
	case "manage_skill":
		name, _ := args["name"].(string)
		return strings.TrimSpace(name)
	case "call_mcp_tool":
		serverID, _ := args["server_id"].(string)
		tool, _ := args["tool_name"].(string)
		serverID = strings.TrimSpace(serverID)
		tool = strings.TrimSpace(tool)
		if serverID == "" || tool == "" {
			return ""
		}
		return serverID + "/" + tool
	default:
		return ""
	}
}

func (c *codingSubAgentCallbacks) getDynamicToolsRun() []CodingSubAgentDynamicToolResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.dynamicTools) == 0 {
		return nil
	}
	out := make([]CodingSubAgentDynamicToolResult, len(c.dynamicTools))
	copy(out, c.dynamicTools)
	return out
}
func (c *codingSubAgentCallbacks) getGuardrailViolations() []CodingSubAgentGuardrailViolation {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.guardrails) == 0 {
		return nil
	}
	out := make([]CodingSubAgentGuardrailViolation, len(c.guardrails))
	copy(out, c.guardrails)
	return out
}

func (c *codingSubAgentCallbacks) getCommandsRun() []CodingSubAgentCommandResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.commandsRun) == 0 {
		return nil
	}
	out := make([]CodingSubAgentCommandResult, len(c.commandsRun))
	copy(out, c.commandsRun)
	return out
}

func (c *codingSubAgentCallbacks) trackSearchResult(toolName string, args map[string]interface{}, result string, succeeded bool) {
	query, _ := args["pattern"].(string)
	if query == "" {
		query, _ = args["query"].(string)
	}
	if query == "" && strings.EqualFold(strings.TrimSpace(toolName), "web_fetch") {
		query, _ = args["url"].(string)
	}
	path, _ := args["path"].(string)
	if path == "" {
		path, _ = args["image_path"].(string)
	}
	fetchOffset, fetchNextOffset, fetchTotalChars, fetchHasMore, fetchRangeKnown := localizationWebFetchPagination(toolName, args, result)
	c.mu.Lock()
	defer c.mu.Unlock()
	seq := c.nextEventSeqLocked()
	summary := compactSearchResult(result)
	if strings.EqualFold(strings.TrimSpace(toolName), "web_search") || strings.EqualFold(strings.TrimSpace(toolName), "web_fetch") {
		summary = truncateLocalizationWebAudit(result)
	}
	c.searchesRun = append(c.searchesRun, CodingSubAgentSearchResult{
		Tool:             toolName,
		Query:            compactSubAgentSearchText(query),
		Path:             compactSubAgentPathText(c.displayProjectPath(path)),
		Succeeded:        succeeded,
		Summary:          summary,
		FetchOffset:      fetchOffset,
		FetchNextOffset:  fetchNextOffset,
		FetchTotalChars:  fetchTotalChars,
		FetchHasMore:     fetchHasMore,
		FetchRangeKnown:  fetchRangeKnown,
		FetchAuditKnown:  strings.EqualFold(strings.TrimSpace(toolName), "web_fetch"),
		FetchResolvedURL: localizationWebFetchResolvedURL(result),
		seq:              seq,
	})
	if strings.EqualFold(strings.TrimSpace(toolName), "web_search") || strings.EqualFold(strings.TrimSpace(toolName), "web_fetch") {
		log.Printf("[coding-research] %s", localizationResearchToolDebugSummary(c.searchesRun[len(c.searchesRun)-1]))
	}
	if succeeded && c.firstSearchSeq == 0 && subAgentSearchProvidesExplorationEvidence(c.searchesRun[len(c.searchesRun)-1]) {
		c.firstSearchSeq = seq
	}
}

func (c *codingSubAgentCallbacks) getSearchesRun() []CodingSubAgentSearchResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.searchesRun) == 0 {
		return nil
	}
	out := make([]CodingSubAgentSearchResult, len(c.searchesRun))
	copy(out, c.searchesRun)
	return out
}

func limitSubAgentStringSlice(values []string, maxItems int) []string {
	if maxItems <= 0 || len(values) <= maxItems {
		return values
	}
	out := make([]string, maxItems)
	copy(out, values[:maxItems])
	return out
}

func limitSubAgentCommandResults(values []CodingSubAgentCommandResult, maxItems int) []CodingSubAgentCommandResult {
	return selectSubAgentCommandAuditEntries(values, maxItems)
}

func limitSubAgentSearchResults(values []CodingSubAgentSearchResult, maxItems int) []CodingSubAgentSearchResult {
	return selectSubAgentSearchAuditEntries(values, maxItems)
}

func selectSubAgentSearchAuditEntries(values []CodingSubAgentSearchResult, maxItems int) []CodingSubAgentSearchResult {
	if maxItems <= 0 || len(values) <= maxItems {
		return values
	}
	out := append([]CodingSubAgentSearchResult(nil), values...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Succeeded != out[j].Succeeded {
			return !out[i].Succeeded && out[j].Succeeded
		}
		if out[i].seq != 0 && out[j].seq != 0 && out[i].seq != out[j].seq {
			return out[i].seq > out[j].seq
		}
		return false
	})
	return out[:maxItems]
}

func limitSubAgentGuardrailViolations(values []CodingSubAgentGuardrailViolation, maxItems int) []CodingSubAgentGuardrailViolation {
	return selectSubAgentGuardrailAuditEntries(values, maxItems)
}

func limitSubAgentDynamicToolResults(values []CodingSubAgentDynamicToolResult, maxItems int) []CodingSubAgentDynamicToolResult {
	return selectSubAgentDynamicToolAuditEntries(values, maxItems)
}

// isExistingNonGitDir reports whether dir exists on disk and is neither a git
// repository root nor a subdirectory inside a git work tree (no .git file or
// directory found in dir or any ancestor). Non-existent/synthetic paths return
// false so callers keep their normal behavior.
func isExistingNonGitDir(dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	cur, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return true
		}
		cur = parent
	}
}

func (c *codingSubAgentCallbacks) ensureFinalGitDiff(filesModified, filesCreated []string) (bool, string) {
	c.mu.Lock()
	alreadyChecked := c.gitDiffChecked && c.lastDiffSeq > 0 && c.lastDiffSeq >= c.lastEditSeq
	lastDiff := c.lastGitDiff
	c.mu.Unlock()

	if alreadyChecked && !isEmptySubAgentDiffOutput(lastDiff) {
		// Also collect --stat if not already done
		c.ensureDiffStat()
		return c.validateFinalGitDiffSummary(lastDiff, filesModified, filesCreated)
	}
	if len(filesModified) == 0 {
		return false, ""
	}
	if isExistingNonGitDir(c.projectPath()) {
		return true, "当前目录未初始化版本控制（无 .git），已跳过 git diff 自检。"
	}

	result := c.executeToolWithOutcome("git_diff", `{}`)
	if result.Outcome != codingToolOutcomeSuccess {
		return false, compactSubAgentDiff(result.Text)
	}
	diffSummary := compactSubAgentDiff(result.Text)
	if isEmptySubAgentDiffOutput(diffSummary) {
		c.rejectEmptyFinalGitDiff()
		return false, "git diff 无输出：已记录文件修改，但最终 diff 为空。请重新检查改动是否被还原，必要时重新编辑并再次运行 git_diff。"
	}
	// Collect structured --stat
	c.ensureDiffStat()
	return c.validateFinalGitDiffSummary(diffSummary, filesModified, filesCreated)
}

func (c *codingSubAgentCallbacks) validateFinalGitDiffSummary(diffSummary string, filesModified, filesCreated []string) (bool, string) {
	if subAgentGitDiffUnavailableBecauseNonGit(diffSummary) {
		return true, diffSummary
	}
	if subAgentDiffOnlyHasUntrackedFiles(diffSummary) && !subAgentUntrackedFilesCoverTaskChanges(untrackedSubAgentDiffFiles(diffSummary), filesModified, filesCreated) {
		c.rejectEmptyFinalGitDiff()
		return false, "git diff 只包含与本任务新建文件无关的未跟踪文件：已记录文件修改，但最终 diff 缺少本任务改动证据。请重新检查改动是否被还原，必要时重新编辑并再次运行 git_diff。"
	}
	return true, diffSummary
}

// ensureDiffStat runs `git diff --numstat` and parses exact per-file
// added/removed counts into structured SubAgentDiffStat. Called after the main
// diff check to collect metrics without blocking the quality gate (best-effort).
func (c *codingSubAgentCallbacks) ensureDiffStat() {
	c.mu.Lock()
	if c.diffStat != nil {
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	workDir := c.projectPath()
	if workDir == "" || isExistingNonGitDir(workDir) {
		return
	}

	ctx, cancel := c.toolContext()
	defer cancel()
	result := executeCodingBashWithContext(ctx, map[string]interface{}{
		"command":     "git diff --numstat --relative -- .",
		"working_dir": workDir,
		"timeout":     float64(15),
	}, nil).toolResult()

	if result.Outcome != codingToolOutcomeSuccess {
		return
	}

	stat := parseGitDiffNumStat(result.Text)
	if stat != nil {
		c.mu.Lock()
		c.diffStat = stat
		c.mu.Unlock()
	}
}

// getDiffStat returns the parsed diff stat (may be nil if not a git repo or no changes).
func (c *codingSubAgentCallbacks) getDiffStat() *SubAgentDiffStat {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.diffStat
}

func (c *codingSubAgentCallbacks) getFileLineDeltas() []SubAgentFileDiffStat {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.fileLineDeltas) == 0 {
		return nil
	}
	out := make([]SubAgentFileDiffStat, 0, len(c.fileLineDeltas))
	for _, stat := range c.fileLineDeltas {
		out = append(out, stat)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

var codingMaxTrackedBaselineBytes = 16 << 20

// rememberFileLineBaseline keeps the first diffable pre-write snapshot for a
// file. Operation-level deltas are useful progress telemetry, but the final
// user table must describe the net task diff; repeated writes can otherwise
// show churn that was later reverted or replaced.
func (c *codingSubAgentCallbacks) rememberFileLineBaseline(path, baseline string) bool {
	if c == nil || strings.TrimSpace(path) == "" {
		return false
	}
	key := canonicalCodingPath(path)
	if key == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fileLineBaselines == nil {
		c.fileLineBaselines = make(map[string]codingFileLineBaseline)
	}
	if _, exists := c.fileLineBaselines[key]; exists {
		return true
	}
	if c.fileLineMutationCounts[key] != 1 {
		// Successful write/edit tracking runs before the finished event, so exactly
		// one mutation means this snapshot is the first pre-write state. Zero means
		// the mutation audit missed the path (for example because of inconsistent
		// path forms); treating that as a baseline would invent turn-start evidence.
		return false
	}
	total := len(baseline)
	for _, baseline := range c.fileLineBaselines {
		total += len(baseline.Text)
	}
	if total > codingMaxTrackedBaselineBytes {
		return false
	}
	c.fileLineBaselines[key] = codingFileLineBaseline{Path: path, Text: baseline}
	return true
}

func (c *codingSubAgentCallbacks) getNetFileLineDeltas() []SubAgentFileDiffStat {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if len(c.fileLineBaselines) == 0 {
		c.mu.Unlock()
		return nil
	}
	baselines := make(map[string]codingFileLineBaseline, len(c.fileLineBaselines))
	for key, baseline := range c.fileLineBaselines {
		baselines[key] = baseline
	}
	c.mu.Unlock()
	out := make([]SubAgentFileDiffStat, 0, len(baselines))
	for _, baseline := range baselines {
		if _, err := os.Stat(baseline.Path); os.IsNotExist(err) {
			// readCodingTextForDiff deliberately maps a missing before-image to an
			// empty baseline for write_file creation, so deletion must be detected
			// before calling it. Count the removal against the start-of-turn baseline;
			// a create→delete lifecycle remains exact zero.
			added, removed := codingagent.CountTextLineChanges(baseline.Text, "")
			out = append(out, SubAgentFileDiffStat{Path: c.displayProjectPath(baseline.Path), Insertions: added, Deletions: removed, Deleted: true, HasCounts: true})
			continue
		}
		after, ok := readCodingTextForDiff(baseline.Path)
		if !ok {
			// The file was measurably text at the first mutation, but its final
			// bytes are binary or too large to diff. Keep explicit unknown evidence
			// so merging cannot borrow HEAD-relative git precision.
			out = append(out, SubAgentFileDiffStat{Path: c.displayProjectPath(baseline.Path), HasCounts: false})
			continue
		}
		added, removed := codingagent.CountTextLineChanges(baseline.Text, after)
		out = append(out, SubAgentFileDiffStat{
			Path:       c.displayProjectPath(baseline.Path),
			Insertions: added,
			Deletions:  removed,
			HasCounts:  true,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (c *codingSubAgentCallbacks) rememberToolFileLineDeltas(name string, changes []CodingAgentFileChange) {
	if c == nil || len(changes) == 0 {
		return
	}
	replace := codingToolLineDeltaReplacesFile(name)
	for _, change := range changes {
		c.rememberFileLineDelta(change.Path, change.Added, change.Removed, replace, change.HasCounts)
	}
}

func (c *codingSubAgentCallbacks) fileLineMutationCount(path string) int {
	if c == nil {
		return 0
	}
	key := canonicalCodingPath(path)
	if key == "" {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fileLineMutationCounts[key]
}

func (c *codingSubAgentCallbacks) rememberFileLineDelta(path string, added, removed int, replace bool, countedEvidence ...bool) {
	hasCounts := len(countedEvidence) > 0 && countedEvidence[0]
	path = strings.TrimSpace(path)
	if path == "" || added < 0 || removed < 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fileLineDeltas == nil {
		c.fileLineDeltas = make(map[string]SubAgentFileDiffStat)
	}
	key := filepath.ToSlash(path)
	prev, ok := c.fileLineDeltas[key]
	if !ok {
		for existing, stat := range c.fileLineDeltas {
			if !subAgentDiffEvidencePathsMatch(existing, key) {
				continue
			}
			prev, ok = stat, true
			preferred := preferredSubAgentDiffPath(existing, key)
			if preferred != existing {
				delete(c.fileLineDeltas, existing)
			}
			key = preferred
			break
		}
	}
	displayPath := key
	if c.subagent != nil && strings.TrimSpace(c.subagent.projectPath) != "" && subAgentDiffPathLooksAbsolute(key) {
		displayPath = c.displayProjectPath(key)
	}
	if replace || !ok {
		c.fileLineDeltas[key] = SubAgentFileDiffStat{Path: displayPath, Insertions: added, Deletions: removed, HasCounts: hasCounts}
		return
	}
	c.fileLineDeltas[key] = SubAgentFileDiffStat{
		Path:       displayPath,
		Insertions: prev.Insertions + added,
		Deletions:  prev.Deletions + removed,
		HasCounts:  prev.HasCounts && hasCounts,
	}
}

func (c *codingSubAgentCallbacks) requireProjectWriteScope(path string) codingScopeReply {
	return c.decideProjectScope(path, "write_file", func(err error) string {
		return fmt.Sprintf("无法确认写入路径是否位于项目目录内：%s", err.Error())
	})
}

func (c *codingSubAgentCallbacks) requireProjectReadScope(path, toolName string) codingScopeReply {
	return c.decideProjectScope(path, toolName, func(err error) string {
		return fmt.Sprintf("无法确认 %s 路径是否位于项目目录内：%s", toolName, err.Error())
	})
}

func (c *codingSubAgentCallbacks) requireProjectWorkingDirScope(path string) codingScopeReply {
	if strings.TrimSpace(path) == "" {
		return codingScopeReply{}
	}
	return c.decideProjectScope(path, "bash", func(err error) string {
		return fmt.Sprintf("无法确认命令 working_dir 是否位于项目目录内：%s", err.Error())
	})
}

func (c *codingSubAgentCallbacks) requireProjectDiffScope(path string) codingScopeReply {
	return c.decideProjectScope(path, "git_diff", func(err error) string {
		return fmt.Sprintf("无法确认 git_diff 路径是否位于项目目录内：%s", err.Error())
	})
}

// codingScopeReply is the project-scope gate's answer. Empty text means the
// path is allowed. argument is a requested path that cannot be traversed. It
// is not a containment failure, so it must not be recorded as a guardrail.
type codingScopeReply struct {
	text     string
	argument bool
}

func (r codingScopeReply) String() string { return r.text }

func (r codingScopeReply) rejected() bool { return r.text != "" }

// decideProjectScope allows a path inside the project. A path outside it,
// including one on another Windows volume, is allowed under 完全控制 and
// otherwise asked. Any other failure to prove containment stays a hard
// rejection: prompting there would ask about files inside a project directory
// that could not be resolved.
func (c *codingSubAgentCallbacks) decideProjectScope(path, toolName string, uncertain func(error) string) codingScopeReply {
	projectPath := c.projectPath()
	if projectPath == "" {
		return codingScopeReply{}
	}
	ok, err := isPathWithinDir(path, projectPath)
	if err != nil {
		return codingScopeWalkReply(toolName, err, uncertain)
	}
	if ok {
		return codingScopeReply{}
	}
	if c.subagent != nil && c.subagent.scopeApproval != nil {
		return codingScopeReply{text: c.subagent.scopeApproval.check(toolName, path, projectPath)}
	}
	return codingScopeReply{text: formatScopeRejection(toolName, path, projectPath)}
}

// codingScopeWalkReply classifies a failed containment walk. Only a
// not-directory stop on the requested path is an argument. The same stop
// while resolving the project directory stays fail-closed.
func codingScopeWalkReply(toolName string, err error, uncertain func(error) string) codingScopeReply {
	var arg codingPathArgumentError
	if errors.As(err, &arg) {
		return codingScopeReply{text: codingNonDirectoryPathMessage(toolName, arg.Component), argument: true}
	}
	if uncertain == nil {
		return codingScopeReply{text: err.Error()}
	}
	return codingScopeReply{text: uncertain(err)}
}

func (c *codingSubAgentCallbacks) requireReadBeforeModify(path, toolName string) string {
	if ok, msg := c.validateReadSnapshot(path); !ok {
		if msg != "" {
			return msg
		}
		if note := c.editNeedsCodegraph(path); note != "" {
			return note
		}
		return fmt.Sprintf("请先调用 read_file(path=%q) 查看当前内容，再使用 %s 修改。编码 SubAgent 不允许未读文件就修改已有内容。", path, toolName)
	}
	return ""
}

// editNeedsCodegraph is the edit gate for a path the index has already hit.
// The stamp may belong to an older version of the file. read_file still
// returns the map for that path, so the gate asks for the symbol body.
func (c *codingSubAgentCallbacks) editNeedsCodegraph(path string) string {
	if c == nil || !c.codegraphPathWasIndexed(path) {
		return ""
	}
	return fmt.Sprintf("请先调用 code_navigation，operation 用 node，query 填要修改的符号，file 填 %q。返回的符号正文就是当前源码，之后才能修改。不要 read_file 整份源码。", c.codingEditGatePath(path))
}

// codingEditGatePath is the file argument the edit rejection tells the model
// to pass. A project-relative path is a pin. The absolute path is what the
// model was editing, and copying it made the lookup drop the file.
func (c *codingSubAgentCallbacks) codingEditGatePath(path string) string {
	if c == nil {
		return path
	}
	if rel := codegraphFileWithinRoot(c.projectPath(), path); rel != "" {
		return rel
	}
	return path
}

func (c *codingSubAgentCallbacks) requireReadBeforeWriteExisting(path string, args map[string]interface{}) string {
	abs, err := resolveFileToolPath(path)
	if err != nil {
		return err.Error()
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		return fmt.Sprintf("无法检查目标文件状态: %s", err.Error())
	}
	if info.IsDir() {
		return fmt.Sprintf("%s 是目录，不能用 write_file 写入", abs)
	}
	if isCodingSubAgentReportAppend(abs, args) {
		return ""
	}
	if ok, msg := c.validateReadSnapshot(abs); !ok {
		if msg != "" {
			return msg
		}
		if note := c.editNeedsCodegraph(path); note != "" {
			return note
		}
		return fmt.Sprintf("目标文件已存在，请先调用 read_file(path=%q) 查看当前内容；只有创建全新文件时才能直接 write_file。", path)
	}
	return ""
}

func isCodingSubAgentReportAppend(path string, args map[string]interface{}) bool {
	mode := strings.TrimSpace(stringVal(args, "mode"))
	if !strings.EqualFold(mode, "append") {
		return false
	}
	return strings.EqualFold(filepath.Base(path), "TEST_REPORT.md")
}

func (c *codingSubAgentCallbacks) validateReadSnapshot(path string) (bool, string) {
	key := canonicalCodingPath(path)
	c.mu.Lock()
	read := c.filesRead != nil && c.filesRead[key]
	snap, hasSnap := c.fileSnapshots[key]
	c.mu.Unlock()
	if !read {
		return false, ""
	}
	if !hasSnap {
		return false, fmt.Sprintf("文件 %s 缺少 read_file 快照，请重新调用 read_file 后再修改。", path)
	}
	current, err := snapshotCodingFile(path)
	if err != nil {
		return false, fmt.Sprintf("无法确认文件 %s 是否仍与 read_file 时一致：%s。请重新 read_file 后再修改。", path, err.Error())
	}
	if current != snap {
		if c.codegraphPathWasIndexed(path) {
			return false, fmt.Sprintf("文件 %s 自上次读取后已变化（读取时 %s，当前 %s）。请先调用 code_navigation，operation 用 node，query 填要修改的符号，file 填 %q。返回的符号正文就是当前源码，之后才能修改。", path, codingFileSnapshotSummary(snap), codingFileSnapshotSummary(current), c.codingEditGatePath(path))
		}
		return false, fmt.Sprintf("文件 %s 自上次 read_file 后已变化（read_file 时 %s，当前 %s）。请先重新调用 read_file(path=%q) 获取最新内容，再重新应用最小编辑。", path, codingFileSnapshotSummary(snap), codingFileSnapshotSummary(current), path)
	}
	return true, ""
}

func codingFileSnapshotSummary(snap codingFileSnapshot) string {
	hash := snap.Hash
	if len(hash) > 12 {
		hash = hash[:12]
	}
	if hash == "" {
		hash = "unknown"
	}
	return fmt.Sprintf("size=%d sha256=%s", snap.Size, hash)
}

// codingSubAgentDriftNote renders the advisory workspace-drift note appended
// to a passing task summary. It names files whose bytes moved after the last
// snapshot the agent recorded: agent-written files may have been re-touched by
// a later command or an external actor; read-only files were moved under the
// evidence the task was built on.
func codingSubAgentDriftNote(afterWrite, readOnly []string) string {
	var b strings.Builder
	if len(afterWrite) > 0 {
		fmt.Fprintf(&b, codingExecText(
			"these files changed again after being written (possibly by a later command, formatter, or external actor): %s",
			"以下文件在写入后又发生了变化（可能是后续命令、格式化工具或外部修改）：%s",
			"以下檔案在寫入後又發生了變化（可能是後續命令、格式化工具或外部修改）：%s",
		), compactSubAgentFileList(afterWrite, 5))
	}
	if len(readOnly) > 0 {
		if b.Len() > 0 {
			b.WriteString(codingExecText("; ", "；", "；"))
		}
		fmt.Fprintf(&b, codingExecText(
			"these files were externally modified after being read: %s",
			"以下文件在读取后被外部改动：%s",
			"以下檔案在讀取後被外部改動：%s",
		), compactSubAgentFileList(readOnly, 5))
	}
	if b.Len() == 0 {
		return ""
	}
	return codingExecText("**Note: ", "**提示：", "**提示：") + b.String() + codingExecText(".**", "。**", "。**")
}

func (c *codingSubAgentCallbacks) refreshFileSnapshot(path string) {
	snap, err := snapshotCodingFile(path)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.filesRead == nil {
		c.filesRead = make(map[string]bool)
	}
	if c.fileSnapshots == nil {
		c.fileSnapshots = make(map[string]codingFileSnapshot)
	}
	key := canonicalCodingPath(path)
	c.dropCodegraphFileCacheIfChangedLocked(key, snap)
	c.filesRead[key] = true
	c.fileSnapshots[key] = snap
	delete(c.waveSnapshotBaseline, key)
}

// collectFileDriftAudit re-snapshots every file the agent read or wrote and
// reports which ones no longer match the last recorded snapshot. A drift on a
// file the agent itself wrote means the delivered bytes changed again after
// the tracked write (a later bash command, a formatter, or an external actor —
// this audit cannot distinguish them); a drift on a file the agent only read
// means the workspace moved under evidence its decisions were based on.
// Advisory only: it never changes the task outcome.
func (c *codingSubAgentCallbacks) collectFileDriftAudit() (afterWrite, readOnly []string) {
	if c == nil {
		return nil, nil
	}
	c.mu.Lock()
	snapshots := make(map[string]codingFileSnapshot, len(c.fileSnapshots))
	for k, v := range c.fileSnapshots {
		snapshots[k] = v
	}
	written := make(map[string]bool, len(c.filesWrittenCanonical))
	for k, v := range c.filesWrittenCanonical {
		written[k] = v
	}
	c.mu.Unlock()
	for path, prev := range snapshots {
		current, err := snapshotCodingFile(path)
		// An unreadable or missing file is also drift from the recorded state.
		if err == nil && current == prev {
			continue
		}
		if written[path] {
			afterWrite = append(afterWrite, c.displayProjectPath(path))
		} else {
			readOnly = append(readOnly, c.displayProjectPath(path))
		}
	}
	sort.Strings(afterWrite)
	sort.Strings(readOnly)
	return afterWrite, readOnly
}

// dropCodegraphFileCacheIfChangedLocked forgets a survey when the file bytes
// changed. A snapshot of the same bytes, such as a node read, keeps the map.
// An index hit stays: the map is stale, but the path is still indexed, and a
// later survey must not fall through to the whole file. A miss does not.
func (c *codingSubAgentCallbacks) dropCodegraphFileCacheIfChangedLocked(key string, snap codingFileSnapshot) {
	prev, had := c.fileSnapshots[key]
	if !had || (prev.Size == snap.Size && prev.Hash == snap.Hash) {
		return
	}
	delete(c.codegraphFileMaps, key)
	if entry, ok := c.codegraphOwned[key]; !ok || !entry.owned {
		delete(c.codegraphOwned, key)
	}
}

func canonicalCodingPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := resolveFileToolPath(path); err == nil {
		path = abs
	}
	if clean, err := filepath.Abs(path); err == nil {
		path = clean
	}
	if realPath, err := evalCodingScopePath(path); err == nil {
		path = realPath
	}
	return canonicalCodingPathKey(path)
}

func canonicalCodingPathKey(path string) string {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(path)))
	if subAgentWorkingDirLooksWindowsAbsolute(clean) {
		return strings.ToLower(clean)
	}
	return clean
}

func isPathWithinDir(path, dir string) (bool, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false, err
	}
	absPath = filepath.Clean(absPath)
	absDir = filepath.Clean(absDir)
	if ok, err := pathWithinCleanDir(absPath, absDir); err != nil || !ok {
		return ok, err
	}

	// A missing project directory must stay an error. Asking would prompt for
	// every lexically in-project path. Stat is used here because EvalSymlinks
	// fails when an ancestor is a Windows junction, while open follows it.
	if err := codingScopeDirExists(absDir); err != nil {
		return false, err
	}
	realDir, err := evalCodingScopePath(absDir)
	if err != nil {
		return false, err
	}
	realPath, err := evalCodingScopePath(absPath)
	if err != nil {
		// The project directory resolved. A file in the requested path is an
		// argument, not an unresolved project.
		var stopped codingNotDirectoryError
		if errors.As(err, &stopped) {
			return false, codingPathArgumentError{Component: stopped.Component}
		}
		return false, err
	}
	return pathWithinCleanDir(realPath, realDir)
}

func pathWithinCleanDir(path, dir string) (bool, error) {
	path = codingStripExtendedPath(filepath.Clean(path))
	dir = codingStripExtendedPath(filepath.Clean(dir))
	// filepath.Rel fails when the path is not on this directory's volume
	// ("Rel: can't make C:\... relative to D:\...") and for a drive-relative
	// path such as D:file. Both mean outside. Returning the error made the
	// scope gate hard-block before 完全控制 or an ask could run.
	if codingVolumeNamesDiffer(path, dir) {
		return false, nil
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false, nil
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))), nil
}

// codingStripExtendedPath removes a Win32 or NT drive prefix so \\?\D:\file,
// \\.\D:\file, and \??\D:\file compare as D:\file. It does not rewrite
// \\?\UNC\...: Clean treats only "\\?\UNC" as the volume, so collapsing ".."
// and then turning the result into a normal UNC path can mark a different
// share as inside the project. The tool still opens the original path.
func codingStripExtendedPath(path string) string {
	if stripped, ok := codingStripDrivePrefix(path, `\\?\`); ok {
		return stripped
	}
	if stripped, ok := codingStripDrivePrefix(path, `\\.\`); ok {
		return stripped
	}
	if stripped, ok := codingStripDrivePrefix(path, `\??\`); ok {
		return stripped
	}
	return path
}

func codingStripDrivePrefix(path, prefix string) (string, bool) {
	if !strings.HasPrefix(path, prefix) || len(path) < len(prefix)+2 {
		return "", false
	}
	rest := path[len(prefix):]
	if !isASCIIDriveLetter(rest[0]) || rest[1] != ':' {
		return "", false
	}
	return rest, true
}

func isASCIIDriveLetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func codingVolumeNamesDiffer(path, dir string) bool {
	pathVol := filepath.VolumeName(codingStripExtendedPath(path))
	dirVol := filepath.VolumeName(codingStripExtendedPath(dir))
	if pathVol == "" || dirVol == "" {
		return false
	}
	return !strings.EqualFold(pathVol, dirVol)
}

// codingScopeDirExists reports whether dir can be opened. EvalSymlinks
// returns a not-exist error when any ancestor is a Windows junction, even
// though Stat and the file APIs follow that junction. Treating that error as
// a missing directory keeps a lexical allow-dir grant and would cover a
// junction that leaves the directory.
func codingScopeDirExists(dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	// Stat succeeds for a file. A project path that names a file is not a
	// resolved directory and must stay fail-closed. A path that only walks
	// through a file fails Stat above and stays fail-closed as that error.
	if !info.IsDir() {
		return codingNotDirectoryError{Component: abs}
	}
	return nil
}

// codingNotDirectoryError is an intermediate component that exists and is not
// a directory. It names that component. A stop on the project directory stays
// this type. isPathWithinDir wraps a stop on the requested path as
// codingPathArgumentError.
type codingNotDirectoryError struct {
	Component string
}

func (e codingNotDirectoryError) Error() string {
	return "not a directory: " + e.Component
}

// codingPathArgumentError is a not-directory stop on the requested path after
// the project directory itself resolved.
type codingPathArgumentError struct {
	Component string
}

func (e codingPathArgumentError) Error() string {
	return codingNotDirectoryError{Component: e.Component}.Error()
}

// codingDirectoryFinalPathOS resolves a directory the process can open when
// filepath.EvalSymlinks cannot. Windows sets it to GetFinalPathNameByHandle.
var codingDirectoryFinalPathOS func(path string) (string, bool)

// codingOpenedDirectory reports whether path opens as a directory and, when
// it can, the final path after reparse points. isDir with an empty final
// means the directory could not be resolved and must stay fail-closed.
func codingOpenedDirectory(path string) (final string, isDir bool) {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", false
	}
	if codingDirectoryFinalPathOS != nil {
		if got, ok := codingDirectoryFinalPathOS(path); ok && strings.TrimSpace(got) != "" {
			return filepath.Clean(got), true
		}
	}
	if got, err := filepath.EvalSymlinks(path); err == nil && strings.TrimSpace(got) != "" {
		if abs, absErr := filepath.Abs(got); absErr == nil {
			return filepath.Clean(abs), true
		}
	}
	return "", true
}

func codingScopePathsEqual(a, b string) bool {
	a = filepath.Clean(codingStripExtendedPath(a))
	b = filepath.Clean(codingStripExtendedPath(b))
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func codingNonDirectoryPathMessage(toolName, component string) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		name = "路径"
	}
	return fmt.Sprintf("%s 路径中的 %s 不是目录，不能继续访问其下级。请改到一个目录下，或先创建该目录。", name, component)
}

// evalCodingScopePath resolves path the way os.Open does.
//
// Win32 collapses "." and ".." before it follows a reparse point, so
// approved\link\..\secret and approved\secret are the same open when the
// path has no \\?\ prefix. filepath.Abs does that collapse. A \\?\ path
// that still contains ".." fails with an invalid name and does not climb
// out through the link.
//
// filepath.EvalSymlinks follows symlinks only. A Windows directory junction
// is ModeIrregular, so EvalSymlinks leaves the junction path in place while
// ReadFile and ReadDir follow it. This walk follows both.
func evalCodingScopePath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("empty path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return codingFollowReparse(filepath.Clean(abs), 0, nil)
}

func codingFollowReparse(absClean string, depth int, open func(string) (string, bool)) (string, error) {
	if open == nil {
		open = codingOpenedDirectory
	}
	if depth > 255 {
		return "", fmt.Errorf("too many links in %s", absClean)
	}
	prefix, components := codingSplitCleanPath(absClean)
	dest := prefix
	for i, comp := range components {
		if comp == ".." {
			dest = codingScopeParent(dest, prefix)
			continue
		}
		next := codingScopeJoin(dest, comp)
		info, err := os.Lstat(next)
		if err != nil {
			if !os.IsNotExist(err) {
				return "", err
			}
			dest = next
			for _, tail := range components[i+1:] {
				if tail == ".." {
					dest = codingScopeParent(dest, prefix)
					continue
				}
				if tail == "." {
					continue
				}
				dest = codingScopeJoin(dest, tail)
			}
			return filepath.Clean(dest), nil
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeIrregular != 0 {
			target, rerr := os.Readlink(next)
			if rerr == nil && target != "" {
				resolved, err := codingResolveLinkTarget(dest, target)
				if err != nil {
					return "", err
				}
				if rest := components[i+1:]; len(rest) > 0 {
					resolved = filepath.Join(append([]string{resolved}, rest...)...)
				}
				return codingFollowReparse(resolved, depth+1, open)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if rerr != nil {
					return "", rerr
				}
				return "", fmt.Errorf("empty link target %s", next)
			}
		}
		// Go 1.23+ clears ModeDir on name-surrogate reparse points. Symlinks
		// and junctions are followed above. A directory the OS can still open
		// (an LX symlink, or a junction Readlink could not decode) must be
		// resolved to its final path. Calling it "not a directory" blocked an
		// in-project SSH download and failed the coding step.
		if !info.IsDir() && i != len(components)-1 {
			final, isDir := open(next)
			if isDir {
				if final == "" {
					return "", fmt.Errorf("unresolved directory link: %s", next)
				}
				if codingScopePathsEqual(final, next) {
					dest = next
					continue
				}
				resolved := final
				if rest := components[i+1:]; len(rest) > 0 {
					resolved = filepath.Join(append([]string{final}, rest...)...)
				}
				return codingFollowReparse(filepath.Clean(resolved), depth+1, open)
			}
			return "", codingNotDirectoryError{Component: next}
		}
		dest = next
	}
	if dest == "" {
		return filepath.Clean(absClean), nil
	}
	return filepath.Clean(dest), nil
}

func codingSplitCleanPath(path string) (prefix string, components []string) {
	vol := filepath.VolumeName(path)
	rest := path
	if len(vol) <= len(path) {
		rest = path[len(vol):]
	}
	if rest != "" && os.IsPathSeparator(rest[0]) {
		vol += rest[:1]
		rest = rest[1:]
	}
	if rest == "" {
		return vol, nil
	}
	for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part != "" && part != "." {
			components = append(components, part)
		}
	}
	return vol, components
}

func codingScopeJoin(dir, name string) string {
	if dir == "" {
		return name
	}
	if strings.HasSuffix(dir, `\`) || strings.HasSuffix(dir, `/`) {
		return dir + name
	}
	return dir + string(os.PathSeparator) + name
}

func codingScopeParent(path, floor string) string {
	if floor != "" && len(path) <= len(floor) {
		return floor
	}
	i := strings.LastIndexAny(path, `/\`)
	if i < 0 || (floor != "" && i < len(floor)) {
		if floor != "" {
			return floor
		}
		return path
	}
	parent := path[:i]
	if parent == "" || (floor != "" && len(parent) < len(floor)) {
		return floor
	}
	return parent
}

func codingResolveLinkTarget(parent, target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", fmt.Errorf("empty link target")
	}
	stripped := codingStripExtendedPath(target)
	if filepath.IsAbs(stripped) {
		return filepath.Abs(stripped)
	}
	return filepath.Abs(filepath.Join(parent, stripped))
}

func snapshotCodingFile(path string) (codingFileSnapshot, error) {
	abs, err := resolveFileToolPath(path)
	if err != nil {
		return codingFileSnapshot{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return codingFileSnapshot{}, err
	}
	if info.IsDir() {
		return codingFileSnapshot{}, fmt.Errorf("%s is a directory", abs)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return codingFileSnapshot{}, err
	}
	sum := sha256.Sum256(data)
	return codingFileSnapshot{
		Size: int64(len(data)),
		Hash: fmt.Sprintf("%x", sum),
	}, nil
}

func codingFileExists(path string) bool {
	abs, err := resolveFileToolPath(path)
	if err != nil {
		return false
	}
	info, err := os.Stat(abs)
	return err == nil && !info.IsDir()
}

func compactSubAgentDiff(diff string) string {
	diff = strings.TrimSpace(diff)
	if isEmptySubAgentDiffOutput(diff) {
		return "git diff 无输出"
	}
	return truncateRunesForSubAgent(diff, 2000)
}

func isEmptySubAgentDiffOutput(diff string) bool {
	diff = strings.TrimSpace(diff)
	if diff == "" || diff == "(command completed with no output)" || diff == "(命令执行完成，无输出)" || diff == "git diff 无输出" || diff == codingagent.GitDiffNoChanges {
		return true
	}
	// The bash tool now appends "command exited with code 0" to every success
	// output so the exit status is always visible; a diff probe that produced
	// nothing is still an empty diff.
	return strings.HasPrefix(diff, "(command completed with no output)\ncommand exited with code 0")
}

func untrackedSubAgentDiffFiles(diff string) []string {
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	inSection := false
	var files []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "Untracked files:" {
			inSection = true
			continue
		}
		if !inSection {
			continue
		}
		if strings.HasPrefix(line, "diff --git ") {
			break
		}
		file := strings.TrimSpace(strings.TrimPrefix(line, "-"))
		if file == "["+codingagent.GitDiffUntrackedTruncated+"]" {
			continue
		}
		// git ls-files C-quotes non-ASCII names ("a/\346\226\260..."): decode
		// them or a newly created Chinese-named file never matches
		// filesCreated/filesModified and the final diff check rejects the
		// task's own change as an unrelated untracked file.
		file = codingagent.GitDiffUnquotePath(file)
		if file != "" {
			files = append(files, filepath.ToSlash(file))
		}
	}
	return uniqueSortedSubAgentStrings(files)
}

func subAgentDiffOnlyHasUntrackedFiles(diff string) bool {
	diff = strings.TrimSpace(diff)
	return len(untrackedSubAgentDiffFiles(diff)) > 0 && !strings.Contains(diff, "diff --git ")
}

func subAgentUntrackedFilesCoverTaskChanges(untracked, filesModified, filesCreated []string) bool {
	return subAgentDiffPathsOverlap(untracked, filesCreated) || subAgentDiffPathsOverlap(untracked, filesModified)
}

func subAgentDiffPathsOverlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for _, left := range a {
		for _, right := range b {
			if subAgentDiffPathsMatch(left, right) {
				return true
			}
		}
	}
	return false
}

func normalizeSubAgentDiffPath(path string) string {
	path = filepath.ToSlash(strings.TrimSpace(path))
	path = strings.TrimRight(path, "/")
	for strings.HasPrefix(path, "./") {
		path = strings.TrimPrefix(path, "./")
	}
	return path
}

func subAgentDiffPathsMatch(a, b string) bool {
	a = normalizeSubAgentDiffPath(a)
	b = normalizeSubAgentDiffPath(b)
	if a == "" || b == "" {
		return false
	}
	caseInsensitive := subAgentDiffPathLooksWindowsAbsolute(a) || subAgentDiffPathLooksWindowsAbsolute(b)
	if caseInsensitive {
		if strings.EqualFold(a, b) {
			return true
		}
	} else if a == b {
		return true
	}
	if caseInsensitive {
		al, bl := strings.ToLower(a), strings.ToLower(b)
		return strings.HasSuffix(al, "/"+bl) || strings.HasSuffix(bl, "/"+al)
	}
	return strings.HasSuffix(a, "/"+b) || strings.HasSuffix(b, "/"+a)
}

func preferredSubAgentDiffPath(a, b string) string {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	an, bn := normalizeSubAgentDiffPath(a), normalizeSubAgentDiffPath(b)
	al, bl := an, bn
	if subAgentDiffPathLooksWindowsAbsolute(an) || subAgentDiffPathLooksWindowsAbsolute(bn) {
		al, bl = strings.ToLower(an), strings.ToLower(bn)
	}
	if al == bl {
		aClean := an == filepath.ToSlash(strings.TrimSpace(a))
		bClean := bn == filepath.ToSlash(strings.TrimSpace(b))
		switch {
		case aClean && !bClean:
			return a
		case bClean && !aClean:
			return b
		case aClean && bClean:
			if len(a) <= len(b) {
				return a
			}
			return b
		default:
			return an
		}
	}
	if strings.HasSuffix(al, "/"+bl) {
		return b
	}
	if strings.HasSuffix(bl, "/"+al) {
		return a
	}
	if len(an) <= len(bn) {
		return a
	}
	return b
}

func uniqueSubAgentDiffPaths(files []string) []string {
	files = uniqueSortedSubAgentStrings(files)
	if len(files) == 0 {
		return nil
	}
	out := make([]string, 0, len(files))
	for _, path := range files {
		merged := false
		for i, existing := range out {
			if !subAgentDiffPathsMatch(existing, path) {
				continue
			}
			out[i] = preferredSubAgentDiffPath(existing, path)
			merged = true
			break
		}
		if !merged {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

func appendSubAgentDiffSummary(summary, diffSummary string) string {
	if strings.TrimSpace(diffSummary) == "" {
		return summary
	}
	return strings.TrimSpace(summary) + "\n\n## Diff 自检\n\n" + diffSummary
}

func compactSubAgentModelSummary(summary string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return ""
	}
	return truncateRunesForSubAgent(summary, codingSubAgentModelSummaryMaxRunes)
}

// compactSubAgentUserSummary preserves the model's full final answer for user
// display up to a generous safety ceiling. Inter-step prompt carry and sticky
// memory enforce their own tighter codingSubAgentModelSummaryMaxRunes cap.
func compactSubAgentUserSummary(summary string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return ""
	}
	return truncateRunesForSubAgent(summary, codingSubAgentUserSummaryMaxRunes)
}

func fallbackSubAgentTaskSummary(status TaskExecStatus, task *TaskItem, iterations, toolCalls int) string {
	prefix := "任务"
	switch status {
	case TaskExecFailed:
		prefix = "任务运行错误"
	case TaskExecSkipped:
		prefix = "任务已跳过"
	case TaskExecInterrupted:
		prefix = "任务已停止"
	default:
		prefix = "任务执行完成"
	}
	return fmt.Sprintf("%s T%d，%d 轮迭代，%d 次工具调用", prefix, taskDisplayNumber(task), iterations, toolCalls)
}

func rebaseFallbackSubAgentTaskSummary(summary string, status TaskExecStatus, task *TaskItem, iterations, toolCalls int) string {
	replacement := fallbackSubAgentTaskSummary(status, task, iterations, toolCalls)
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return replacement
	}
	if idx := strings.Index(summary, "\n\n## "); idx >= 0 {
		return replacement + summary[idx:]
	}
	return replacement
}

// codingSubAgentStopFailure reports a prose stop that left the agent's own
// checklist open. Other hard exits keep their existing messages.
func codingSubAgentStopFailure(result agent.LoopResult, openItems []codingAgentTodoItem) (handled bool, status TaskExecStatus, errMsg string) {
	if result.Error != agent.ErrChecklistUnsettled {
		return false, "", ""
	}
	msg := checklistUnsettledUserMessage
	if note := codingAgentTodoUnresolvedSummary(openItems); note != "" {
		msg += "\n" + note
	}
	return true, TaskExecFailed, msg
}

// hardExitSubAgentError keeps a cause the loop already named. A hard exit
// with no Error is the consecutive-empty stop: its Text is the last model
// sentence, not the failure. Using that sentence as the task error reports
// a success claim for a turn that produced no usable response. Other hard
// exits (same-tool failure, no-progress) already put the cause in Error.
func hardExitSubAgentError(errMsg string) string {
	if strings.TrimSpace(errMsg) != "" {
		return errMsg
	}
	return "模型连续返回空响应，任务中断"
}

func compactSubAgentErrorSummary(errMsg string) string {
	errMsg = strings.TrimSpace(errMsg)
	if errMsg == "" {
		return ""
	}
	return truncateRunesForSubAgent(errMsg, codingSubAgentErrorSummaryMaxRunes)
}

func appendSubAgentFileChangeSummary(summary string, filesModified, filesCreated []string) string {
	filesModified = uniqueSortedSubAgentStrings(filesModified)
	filesCreated = uniqueSortedSubAgentStrings(filesCreated)
	if len(filesModified) == 0 && len(filesCreated) == 0 {
		return summary
	}
	created := make(map[string]bool, len(filesCreated))
	for _, f := range filesCreated {
		created[f] = true
	}
	var changedExisting []string
	for _, f := range filesModified {
		if !created[f] {
			changedExisting = append(changedExisting, f)
		}
	}

	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\n## 文件变更\n\n")
	shownCreated := len(filesCreated)
	if shownCreated > codingSubAgentFileChangeSummaryMax {
		shownCreated = codingSubAgentFileChangeSummaryMax
	}
	for _, f := range filesCreated[:shownCreated] {
		b.WriteString("- created: `")
		b.WriteString(strings.ReplaceAll(f, "`", "'"))
		b.WriteString("`\n")
	}
	if remaining := len(filesCreated) - shownCreated; remaining > 0 {
		b.WriteString(fmt.Sprintf("- ... 还有 %d 个新建文件未展开\n", remaining))
	}
	shownModified := len(changedExisting)
	if shownModified > codingSubAgentFileChangeSummaryMax {
		shownModified = codingSubAgentFileChangeSummaryMax
	}
	for _, f := range changedExisting[:shownModified] {
		b.WriteString("- modified: `")
		b.WriteString(strings.ReplaceAll(f, "`", "'"))
		b.WriteString("`\n")
	}
	if remaining := len(changedExisting) - shownModified; remaining > 0 {
		b.WriteString(fmt.Sprintf("- ... 还有 %d 个修改文件未展开\n", remaining))
	}
	return strings.TrimRight(b.String(), "\n")
}

func uniqueSortedSubAgentStrings(items []string) []string {
	out := uniqueSubAgentStrings(items)
	sort.Strings(out)
	return out
}

func uniqueSubAgentStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func nonEmptySubAgentStrings(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func appendSubAgentGuardrailSummary(summary string, violations []CodingSubAgentGuardrailViolation) string {
	if len(violations) == 0 {
		return summary
	}
	entries := aggregateGuardrailViolations(violations)
	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\n## 安全边界\n\n")
	shown := len(entries)
	if shown > codingSubAgentGuardrailSummaryMax {
		shown = codingSubAgentGuardrailSummaryMax
	}
	for _, entry := range entries[:shown] {
		v := entry.Violation
		b.WriteString("- blocked `")
		b.WriteString(escapeSubAgentInlineCode(v.Tool))
		b.WriteString("`")
		if entry.Count > 1 {
			b.WriteString(fmt.Sprintf(" x%d", entry.Count))
		}
		if v.Category != "" {
			b.WriteString(" category: `")
			b.WriteString(escapeSubAgentInlineCode(v.Category.String()))
			b.WriteString("`")
		}
		if v.Path != "" {
			b.WriteString(" path: `")
			b.WriteString(escapeSubAgentInlineCode(compactSubAgentPathText(v.Path)))
			b.WriteString("`")
		}
		if v.Command != "" {
			b.WriteString(" command: `")
			b.WriteString(escapeSubAgentInlineCode(compactSubAgentCommandText(v.Command)))
			b.WriteString("`")
		}
		if v.Summary != "" {
			b.WriteString("\n  ")
			b.WriteString(truncateRunesForSubAgent(firstLine(v.Summary), codingSubAgentGuardrailDetailMaxRunes))
		}
		b.WriteString("\n")
	}
	if remaining := len(entries) - shown; remaining > 0 {
		b.WriteString(fmt.Sprintf("- ... 还有 %d 条安全边界拦截未展开\n", remaining))
	}
	return strings.TrimRight(b.String(), "\n")
}

type aggregatedGuardrailViolation struct {
	Violation CodingSubAgentGuardrailViolation
	Count     int
}

func aggregateGuardrailViolations(violations []CodingSubAgentGuardrailViolation) []aggregatedGuardrailViolation {
	entries := make([]aggregatedGuardrailViolation, 0, len(violations))
	seen := make(map[string]int, len(violations))
	for _, v := range violations {
		key := strings.Join([]string{v.Tool, v.Category.String(), v.Path, v.Command, v.Summary}, "\x00")
		if idx, ok := seen[key]; ok {
			entries[idx].Count++
			continue
		}
		seen[key] = len(entries)
		entries = append(entries, aggregatedGuardrailViolation{Violation: v, Count: 1})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		left := guardrailViolationSummaryPriority(entries[i].Violation)
		right := guardrailViolationSummaryPriority(entries[j].Violation)
		if left != right {
			return left > right
		}
		if entries[i].Count != entries[j].Count {
			return entries[i].Count > entries[j].Count
		}
		return false
	})
	return entries
}

func guardrailBlockCount(violations []CodingSubAgentGuardrailViolation) int {
	if len(violations) == 0 {
		return 0
	}
	return len(aggregateGuardrailViolations(violations))
}

func selectSubAgentGuardrailAuditEntries(values []CodingSubAgentGuardrailViolation, maxItems int) []CodingSubAgentGuardrailViolation {
	if maxItems <= 0 || len(values) <= maxItems {
		return values
	}
	out := append([]CodingSubAgentGuardrailViolation(nil), values...)
	sort.SliceStable(out, func(i, j int) bool {
		left := guardrailViolationSummaryPriority(out[i])
		right := guardrailViolationSummaryPriority(out[j])
		if left != right {
			return left > right
		}
		if out[i].seq != 0 && out[j].seq != 0 && out[i].seq != out[j].seq {
			return out[i].seq > out[j].seq
		}
		return false
	})
	return out[:maxItems]
}

func guardrailViolationSummaryPriority(v CodingSubAgentGuardrailViolation) int {
	switch v.Category {
	case codingSubAgentGuardrailCategoryGit, codingSubAgentGuardrailCategoryDelete, codingSubAgentGuardrailCategoryShellWrite:
		return 5
	case codingSubAgentGuardrailCategoryCommand:
		return 4
	case codingSubAgentGuardrailCategoryScope:
		return 3
	case codingSubAgentGuardrailCategoryHost:
		return 2
	case codingSubAgentGuardrailCategoryPolicy, codingSubAgentGuardrailCategoryReadSnapshot:
		return 1
	default:
		return 0
	}
}

func compactCommandResult(result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		return "(无输出)"
	}
	const maxRunes = 1000
	if utf8.RuneCountInString(result) <= maxRunes {
		return result
	}
	// Prefer head+tail when an exit marker or stderr section is present so
	// quality gates keep exit codes and late diagnostics instead of only prelude.
	keepTail := strings.Contains(result, "[stderr]")
	if !keepTail {
		_, keepTail = remoteCodingParseExitMarker(result)
	}
	if !keepTail {
		_, keepTail = subAgentSummaryExitCode(result)
	}
	if keepTail {
		// Keep enough head for context and enough tail for EXIT + last output.
		head, tail := 280, 680
		if head+tail > maxRunes {
			tail = maxRunes - head
		}
		return truncateRunesMiddle(result, head, tail)
	}
	return truncateRunesForSubAgent(result, maxRunes)
}

// subAgentResultLooksLikeRemotePTYDump reports SSH/remote-bash envelope chrome
// that should not be preferred over EXIT markers in failure banners.
func subAgentResultLooksLikeRemotePTYDump(result string) bool {
	if result == "" {
		return false
	}
	return strings.Contains(result, "[ssh_") ||
		strings.Contains(result, "__maclaw_") ||
		strings.Contains(result, "base64 -d") ||
		strings.Contains(result, "状态:")
}

func commandResultDiagnosticLine(result string) string {
	line := strings.TrimSpace(firstDiagnosticCodingToolResultLine(result))
	// Only apply remote PTY noise filtering when the result looks like an SSH
	// dump. Local tool failures must keep their first actionable diagnostic
	// (e.g. "printf: not found") without git-self-check heuristics.
	if !subAgentResultLooksLikeRemotePTYDump(result) {
		return line
	}
	// Remote PTY dumps often put SSH chrome first; prefer a real diagnostic or
	// the instrumented EXIT marker so failure banners are actionable.
	if line != "" && !subAgentRemoteShellNoiseLine(line) && !subAgentIsDashSeparatorLine(strings.TrimSpace(line)) {
		return line
	}
	if code, ok := remoteCodingParseExitMarker(result); ok {
		return fmt.Sprintf("EXIT: %d", code)
	}
	// Last non-noise body line before EXIT (if any).
	lines := strings.Split(strings.ReplaceAll(result, "\r\n", "\n"), "\n")
	end := len(lines)
	if idx := subAgentLastExitMarkerLineIndex(lines); idx >= 0 {
		end = idx
	}
	for i := end - 1; i >= 0; i-- {
		text := strings.TrimSpace(lines[i])
		if text == "" || subAgentRemoteShellNoiseLine(text) {
			continue
		}
		return text
	}
	return line
}

func compactGuardrailSummary(result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		return "(无详情)"
	}
	return truncateRunesForSubAgent(result, 500)
}

func classifyCodingGuardrailCategory(toolName, path, command, result string) CodingSubAgentGuardrailCategory {
	if codingGuardrailResultIsToolRedirect(command, result) {
		return codingSubAgentGuardrailCategoryToolRedirect
	}
	normalizedCommand := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if classifyCodingSubAgentTool(toolName) == codingSubAgentToolBash {
		switch {
		case hasDisallowedGitCommand(normalizedCommand):
			return codingSubAgentGuardrailCategoryGit
		case hasDisallowedRecursiveDeleteCommand(normalizedCommand):
			return codingSubAgentGuardrailCategoryDelete
		case hasDisallowedShellFileMutation(normalizedCommand):
			return codingSubAgentGuardrailCategoryShellWrite
		default:
			return codingSubAgentGuardrailCategoryCommand
		}
	}
	switch classifyCodingGuardrailResultMarker(result) {
	case codingGuardrailResultMarkerHostUnavailable:
		return codingSubAgentGuardrailCategoryHost
	case codingGuardrailResultMarkerProjectScope:
		return codingSubAgentGuardrailCategoryScope
	}
	// The path here is the file to re-read, not an out-of-project write.
	if codingGuardrailResultIsReadSnapshot(result) {
		return codingSubAgentGuardrailCategoryReadSnapshot
	}
	if path != "" {
		return codingSubAgentGuardrailCategoryScope
	}
	return codingSubAgentGuardrailCategoryPolicy
}

// codingGuardrailResultIsToolRedirect reports a bash ssh/scp/sftp/rsync that
// was refused so the model uses the builtin ssh tool, or a silenced git
// self-check rejection that only asks the model to drop /dev/null. Neither is
// a destructive/safety block and neither should fail the whole task.
func codingGuardrailResultIsToolRedirect(command, result string) bool {
	if _, rejected := tool.RejectRawSSHCommand(command); rejected {
		return true
	}
	if tool.IsRawSSHCommandRejection(result) {
		return true
	}
	return isSilencedGitSelfCheckRejectionResult(result)
}

func isSilencedGitSelfCheckRejectionResult(result string) bool {
	return strings.Contains(result, "拒绝执行被重定向静默的 git 自检")
}

func codingGuardrailIsToolRedirect(violation CodingSubAgentGuardrailViolation) bool {
	switch violation.Category {
	case codingSubAgentGuardrailCategoryGit,
		codingSubAgentGuardrailCategoryDelete,
		codingSubAgentGuardrailCategoryShellWrite,
		codingSubAgentGuardrailCategoryScope,
		codingSubAgentGuardrailCategoryHost,
		codingSubAgentGuardrailCategoryReadSnapshot:
		// A safety or scope label stays even when the command text also mentions ssh.
		return false
	case codingSubAgentGuardrailCategoryToolRedirect:
		return true
	default:
		return codingGuardrailResultIsToolRedirect(violation.Command, violation.Summary)
	}
}

// codingGuardrailResultIsReadSnapshot reports a recoverable edit rejection.
// The tool told the model to read the current source and retry. For an indexed
// file that source is the code_navigation node body. Nothing was written, so
// this is not a scope block. The quality gate uses the same rule as a
// read_file rejection.
func codingGuardrailResultIsReadSnapshot(result string) bool {
	switch {
	case strings.Contains(result, "请先调用 read_file"),
		strings.Contains(result, "缺少 read_file 快照"),
		strings.Contains(result, "自上次 read_file"),
		strings.Contains(result, "请先调用 code_navigation"),
		strings.Contains(result, "请调用 code_navigation"):
		return true
	default:
		return false
	}
}

// guardrailViolationsForTaskOutcome decides which recorded rejections can fail
// a task. A tool redirect stays on the tool result so the model can call ssh;
// it is not a failed deliverable, with the quality gate on or off. While the
// quality gate is off, recoverable non-safety rejections (read-snapshot,
// general command compatibility, and generic policy notices) do not fail a
// completed task; destructive git, recursive delete, shell writes, scope, and
// host blocks still fail the task.
func guardrailViolationsForTaskOutcome(violations []CodingSubAgentGuardrailViolation, qualityGateOn bool) []CodingSubAgentGuardrailViolation {
	if len(violations) == 0 {
		return violations
	}
	out := make([]CodingSubAgentGuardrailViolation, 0, len(violations))
	for _, violation := range violations {
		if codingGuardrailIsToolRedirect(violation) {
			continue
		}
		if !qualityGateOn {
			switch violation.Category {
			case codingSubAgentGuardrailCategoryReadSnapshot,
				codingSubAgentGuardrailCategoryCommand,
				codingSubAgentGuardrailCategoryPolicy:
				continue
			}
		}
		out = append(out, violation)
	}
	if len(out) == 0 {
		return nil
	}
	if len(out) == len(violations) {
		return violations
	}
	return out
}

func compactSearchResult(result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		return "(无输出)"
	}
	return truncateRunesForSubAgent(result, 1000)
}

func appendSubAgentCommandSummary(summary string, commands []CodingSubAgentCommandResult) string {
	if len(commands) == 0 {
		return summary
	}
	summaryCommands := filterResolvedSubAgentCommandSummaryEntries(commands)
	if len(summaryCommands) == 0 {
		return summary
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\n## 命令验证\n\n")
	shownCommands := selectSubAgentCommandSummaryEntries(summaryCommands, codingSubAgentCommandSummaryMax)
	for _, cmd := range shownCommands {
		status := subAgentCommandSummaryStatus(cmd)
		b.WriteString("- ")
		b.WriteString(status)
		b.WriteString(": `")
		b.WriteString(escapeSubAgentInlineCode(compactSubAgentCommandText(cmd.Command)))
		b.WriteString("`")
		if cmd.WorkingDir != "" {
			b.WriteString(" (cwd: `")
			b.WriteString(escapeSubAgentInlineCode(compactSubAgentPathText(cmd.WorkingDir)))
			b.WriteString("`)")
		}
		if cmd.Summary != "" {
			if summary := commandResultDiagnosticLine(cmd.Summary); summary != "" {
				b.WriteString("\n  ")
				b.WriteString(truncateRunesForSubAgent(summary, codingSubAgentCommandOutputLineMaxRunes))
			}
		}
		b.WriteString("\n")
	}
	if remaining := len(summaryCommands) - len(shownCommands); remaining > 0 {
		b.WriteString(fmt.Sprintf("- ... 还有 %d 条命令记录未展开\n", remaining))
	}
	return b.String()
}

func filterResolvedSubAgentCommandSummaryEntries(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	laterSucceeded := make(map[string]bool, len(commands))
	laterVerificationSucceeded := false
	reversed := make([]CodingSubAgentCommandResult, 0, len(commands))
	for i := len(commands) - 1; i >= 0; i-- {
		cmd := commands[i]
		if cmd.Succeeded && !subAgentCommandSuccessLooksEmpty(cmd) {
			recordSubAgentCommandSuccessResolutionKeys(laterSucceeded, cmd)
			if isSubAgentVerificationCommand(cmd.Command) {
				laterVerificationSucceeded = true
			}
			reversed = append(reversed, cmd)
			continue
		}
		if !cmd.Succeeded && subAgentCommandFailureResolvedByLaterSuccess(cmd, laterSucceeded) {
			continue
		}
		if !cmd.Succeeded && laterVerificationSucceeded && subAgentCommandFailureCanBeResolvedByLaterVerification(cmd) {
			continue
		}
		// Soft failures stay in the list as SKIP (see subAgentCommandSummaryStatus);
		// they are excluded from blocking failure counts separately.
		reversed = append(reversed, cmd)
	}
	filtered := make([]CodingSubAgentCommandResult, len(reversed))
	for i := range reversed {
		filtered[len(reversed)-1-i] = reversed[i]
	}
	return filtered
}

func selectSubAgentCommandSummaryEntries(commands []CodingSubAgentCommandResult, maxItems int) []CodingSubAgentCommandResult {
	if maxItems <= 0 || len(commands) <= maxItems {
		return commands
	}
	selectedIndexes := make([]int, 0, maxItems)
	used := make(map[int]bool, maxItems)
	for i := len(commands) - 1; i >= 0; i-- {
		cmd := commands[i]
		if !subAgentCommandSummaryHasProblem(cmd) {
			continue
		}
		selectedIndexes = append(selectedIndexes, i)
		used[i] = true
		if len(selectedIndexes) == maxItems {
			return subAgentCommandResultsAtIndexes(commands, selectedIndexes)
		}
	}
	for i := len(commands) - 1; i >= 0; i-- {
		if used[i] {
			continue
		}
		selectedIndexes = append(selectedIndexes, i)
		if len(selectedIndexes) == maxItems {
			return subAgentCommandResultsAtIndexes(commands, selectedIndexes)
		}
	}
	return subAgentCommandResultsAtIndexes(commands, selectedIndexes)
}

func selectSubAgentCommandAuditEntries(commands []CodingSubAgentCommandResult, maxItems int) []CodingSubAgentCommandResult {
	if maxItems <= 0 || len(commands) <= maxItems {
		return commands
	}
	hasProblem := false
	for _, cmd := range commands {
		if subAgentCommandSummaryHasProblem(cmd) {
			hasProblem = true
			break
		}
	}
	if !hasProblem {
		out := make([]CodingSubAgentCommandResult, maxItems)
		copy(out, commands[len(commands)-maxItems:])
		return out
	}
	indexes := make([]int, len(commands))
	for i := range commands {
		indexes[i] = i
	}
	sort.SliceStable(indexes, func(i, j int) bool {
		left := commands[indexes[i]]
		right := commands[indexes[j]]
		leftProblem := subAgentCommandSummaryHasProblem(left)
		rightProblem := subAgentCommandSummaryHasProblem(right)
		if leftProblem != rightProblem {
			return leftProblem
		}
		return subAgentAuditSeq(left.seq, indexes[i]) > subAgentAuditSeq(right.seq, indexes[j])
	})
	out := make([]CodingSubAgentCommandResult, 0, maxItems)
	for _, idx := range indexes[:maxItems] {
		out = append(out, commands[idx])
	}
	return out
}

func subAgentCommandResultsAtIndexes(commands []CodingSubAgentCommandResult, indexes []int) []CodingSubAgentCommandResult {
	sort.Ints(indexes)
	selected := make([]CodingSubAgentCommandResult, 0, len(indexes))
	for _, i := range indexes {
		if i >= 0 && i < len(commands) {
			selected = append(selected, commands[i])
		}
	}
	return selected
}

func subAgentCommandSummaryHasProblem(cmd CodingSubAgentCommandResult) bool {
	if subAgentCommandIsSoftFailure(cmd) {
		return false
	}
	return !cmd.Succeeded || subAgentCommandSuccessLooksEmpty(cmd)
}

func subAgentCommandSummaryStatus(cmd CodingSubAgentCommandResult) string {
	if subAgentCommandIsSoftFailure(cmd) {
		return "SKIP"
	}
	if !cmd.Succeeded {
		return "FAIL"
	}
	if subAgentCommandSuccessLooksEmpty(cmd) {
		return "EMPTY"
	}
	return "PASS"
}

func subAgentAuditSeq(seq uint64, index int) uint64 {
	if seq != 0 {
		return seq
	}
	return uint64(index + 1)
}

func appendSubAgentDynamicToolSummary(summary string, tools []CodingSubAgentDynamicToolResult) string {
	if len(tools) == 0 {
		return summary
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	b.WriteString("\n\n## 动态工具\n\n")
	shownTools := selectSubAgentDynamicToolSummaryEntries(tools, codingSubAgentCommandSummaryMax)
	for _, tool := range shownTools {
		status := "PASS"
		if !tool.Succeeded {
			status = "FAIL"
		} else if subAgentDynamicToolSuccessLooksEmpty(tool) {
			status = "EMPTY"
		}
		b.WriteString("- ")
		b.WriteString(status)
		b.WriteString(": `")
		b.WriteString(escapeSubAgentInlineCode(compactSubAgentSearchText(tool.Tool)))
		b.WriteString("`")
		if strings.TrimSpace(tool.Name) != "" {
			b.WriteString(" `")
			b.WriteString(escapeSubAgentInlineCode(compactSubAgentSearchText(tool.Name)))
			b.WriteString("`")
		}
		if tool.Summary != "" {
			b.WriteString("\n  ")
			b.WriteString(truncateRunesForSubAgent(commandResultDiagnosticLine(tool.Summary), codingSubAgentCommandOutputLineMaxRunes))
		}
		b.WriteString("\n")
	}
	if remaining := len(tools) - len(shownTools); remaining > 0 {
		b.WriteString(fmt.Sprintf("- ... 还有 %d 条动态工具记录未展开\n", remaining))
	}
	return b.String()
}
func selectSubAgentDynamicToolSummaryEntries(tools []CodingSubAgentDynamicToolResult, maxItems int) []CodingSubAgentDynamicToolResult {
	if maxItems <= 0 || len(tools) <= maxItems {
		return tools
	}
	selectedIndexes := make([]int, 0, maxItems)
	used := make(map[int]bool, maxItems)
	for i := len(tools) - 1; i >= 0; i-- {
		tool := tools[i]
		if !subAgentDynamicToolSummaryHasProblem(tool) {
			continue
		}
		selectedIndexes = append(selectedIndexes, i)
		used[i] = true
		if len(selectedIndexes) == maxItems {
			return subAgentDynamicToolResultsAtIndexes(tools, selectedIndexes)
		}
	}
	for i := len(tools) - 1; i >= 0; i-- {
		if used[i] {
			continue
		}
		selectedIndexes = append(selectedIndexes, i)
		if len(selectedIndexes) == maxItems {
			return subAgentDynamicToolResultsAtIndexes(tools, selectedIndexes)
		}
	}
	return subAgentDynamicToolResultsAtIndexes(tools, selectedIndexes)
}

func selectSubAgentDynamicToolAuditEntries(tools []CodingSubAgentDynamicToolResult, maxItems int) []CodingSubAgentDynamicToolResult {
	if maxItems <= 0 || len(tools) <= maxItems {
		return tools
	}
	hasProblem := false
	for _, tool := range tools {
		if subAgentDynamicToolSummaryHasProblem(tool) {
			hasProblem = true
			break
		}
	}
	if !hasProblem {
		out := make([]CodingSubAgentDynamicToolResult, maxItems)
		copy(out, tools[len(tools)-maxItems:])
		return out
	}
	indexes := make([]int, len(tools))
	for i := range tools {
		indexes[i] = i
	}
	sort.SliceStable(indexes, func(i, j int) bool {
		left := tools[indexes[i]]
		right := tools[indexes[j]]
		leftProblem := subAgentDynamicToolSummaryHasProblem(left)
		rightProblem := subAgentDynamicToolSummaryHasProblem(right)
		if leftProblem != rightProblem {
			return leftProblem
		}
		return subAgentAuditSeq(left.seq, indexes[i]) > subAgentAuditSeq(right.seq, indexes[j])
	})
	out := make([]CodingSubAgentDynamicToolResult, 0, maxItems)
	for _, idx := range indexes[:maxItems] {
		out = append(out, tools[idx])
	}
	return out
}

func subAgentDynamicToolSummaryHasProblem(tool CodingSubAgentDynamicToolResult) bool {
	return !tool.Succeeded || subAgentDynamicToolSuccessLooksEmpty(tool)
}

func subAgentDynamicToolResultsAtIndexes(tools []CodingSubAgentDynamicToolResult, indexes []int) []CodingSubAgentDynamicToolResult {
	sort.Ints(indexes)
	selected := make([]CodingSubAgentDynamicToolResult, 0, len(indexes))
	for _, i := range indexes {
		if i >= 0 && i < len(tools) {
			selected = append(selected, tools[i])
		}
	}
	return selected
}

func summarizeSubAgentCommands(commands []CodingSubAgentCommandResult) (codingSubAgentQualityStatus, string) {
	if len(commands) == 0 {
		return codingSubAgentQualityNone, "no bash commands run"
	}
	summaryCommands := filterResolvedSubAgentCommandSummaryEntries(commands)
	skippedDiffChecks := countSoftNonGitDiffSelfCheckFailures(summaryCommands)
	skippedPathProbes := countSoftInspectionProbeFailures(summaryCommands)
	failed := filterSoftFailures(failedSubAgentCommands(summaryCommands))
	emptySuccesses := emptySuccessSubAgentCommands(summaryCommands)
	problems := append(append([]CodingSubAgentCommandResult{}, failed...), emptySuccesses...)
	if len(problems) == 0 {
		if skippedDiffChecks > 0 {
			checkWord := "self-checks"
			if skippedDiffChecks == 1 {
				checkWord = "self-check"
			}
			return codingSubAgentQualityPassed, fmt.Sprintf("%d bash command(s) run, %d skipped diff %s, no blocking failures", len(commands), skippedDiffChecks, checkWord)
		}
		if skippedPathProbes > 0 {
			if skippedPathProbes == 1 {
				return codingSubAgentQualityPassed, fmt.Sprintf("%d bash command(s) run, 1 soft missing-path probe, no blocking failures", len(commands))
			}
			return codingSubAgentQualityPassed, fmt.Sprintf("%d bash command(s) run, %d soft missing-path probes, no blocking failures", len(commands), skippedPathProbes)
		}
		if len(commands) == 1 {
			return codingSubAgentQualityPassed, "1 bash command run, no failures"
		}
		return codingSubAgentQualityPassed, fmt.Sprintf("%d bash commands run, no failures", len(commands))
	}
	return codingSubAgentQualityFailed, fmt.Sprintf("%d bash commands run, %s: %s", len(commands), summarizeSubAgentCommandProblemCounts(len(failed), len(emptySuccesses)), compactFailedVerificationCommandResults(problems))
}

func emptySuccessSubAgentCommands(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	empty := make([]CodingSubAgentCommandResult, 0)
	for _, cmd := range commands {
		if subAgentCommandSuccessLooksEmpty(cmd) {
			empty = append(empty, cmd)
		}
	}
	return empty
}

func summarizeSubAgentCommandProblemCounts(failedCount, emptySuccessCount int) string {
	var parts []string
	if failedCount == 1 {
		parts = append(parts, "1 failed")
	} else if failedCount > 1 {
		parts = append(parts, fmt.Sprintf("%d failed", failedCount))
	}
	if emptySuccessCount == 1 {
		parts = append(parts, "1 empty success")
	} else if emptySuccessCount > 1 {
		parts = append(parts, fmt.Sprintf("%d empty successes", emptySuccessCount))
	}
	return strings.Join(parts, ", ")
}

func summarizeSubAgentQuality(explorationStatus, verificationStatus codingSubAgentQualityStatus, diffChecked bool, filesModified, filesCreated []string, commands []CodingSubAgentCommandResult, lastEditSeq uint64, guardrails []CodingSubAgentGuardrailViolation, dynamicTools []CodingSubAgentDynamicToolResult) (codingSubAgentQualityStatus, string, int) {
	filesModified = uniqueSortedSubAgentStrings(filesModified)
	var failed []string
	var warnings []string
	postEditCommandsWithBlocked := filterPostEditSubAgentCommands(commands, lastEditSeq)
	unresolvedGuardrails := unresolvedSubAgentGuardrailViolations(guardrails, postEditCommandsWithBlocked)
	unresolvedGuardrails = guardrailViolationsForTaskOutcome(unresolvedGuardrails, true)
	if blockCount := guardrailBlockCount(unresolvedGuardrails); blockCount > 0 {
		failed = append(failed, fmt.Sprintf("%d guardrail block(s)", blockCount))
	}
	postEditCommands := filterGuardrailBlockedSubAgentCommands(postEditCommandsWithBlocked, guardrails)
	failedCommands := dropInspectOnlyInventoryFailures(unresolvedFailedSubAgentCommands(postEditCommands))
	failedCommandSummary := ""
	if len(failedCommands) > 0 {
		failedCommandSummary = summarizeFailedSubAgentCommandWarning(failedCommands)
	}
	if len(failedCommands) > 0 && verificationStatus != codingSubAgentQualityFailed {
		failed = append(failed, failedCommandSummary)
	}
	failedDynamicTools := unresolvedFailedSubAgentDynamicTools(filterPostEditSubAgentDynamicTools(dynamicTools, lastEditSeq))
	if len(failedDynamicTools) > 0 {
		failed = append(failed, summarizeFailedSubAgentDynamicToolWarning(failedDynamicTools))
	}
	if len(filesModified) > 0 {
		if explorationStatus == codingSubAgentQualityMissing && countExistingSubAgentModifiedFiles(filesModified, filesCreated) > 0 {
			failed = append(failed, "no exploration before existing-file edits")
		}
		if verificationStatus == codingSubAgentQualityMissing {
			failed = append(failed, "verification not run")
		} else if verificationStatus == codingSubAgentQualityFailed {
			if failedCommandSummary != "" {
				failed = append(failed, "verification failed: "+failedCommandSummary)
			} else {
				failed = append(failed, "verification failed")
			}
		}
		if !diffChecked {
			failed = append(failed, "diff not checked")
		}
	}
	if len(failed) > 0 {
		issues := append(failed, warnings...)
		return codingSubAgentQualityFailed, strings.Join(issues, "; "), len(issues)
	}
	if len(warnings) > 0 {
		return codingSubAgentQualityWarning, strings.Join(warnings, "; "), len(warnings)
	}
	if len(filesModified) == 0 {
		return codingSubAgentQualityPassed, "no file changes; quality gates not needed", 0
	}
	return codingSubAgentQualityPassed, "exploration, verification, and diff check passed", 0
}

func summarizeSubAgentNoChangeEvidence(filesModified, filesCreated, filesRead []string, searches []CodingSubAgentSearchResult, commands []CodingSubAgentCommandResult, dynamicTools []CodingSubAgentDynamicToolResult) string {
	if len(uniqueSortedSubAgentStrings(append(append([]string{}, filesModified...), filesCreated...))) > 0 {
		return ""
	}
	if len(uniqueSortedSubAgentStrings(filesRead)) > 0 ||
		countSuccessfulSubAgentSearches(searches) > 0 ||
		countSuccessfulSubAgentVerificationCommands(commands) > 0 ||
		countSuccessfulSubAgentInspectionDynamicTools(dynamicTools) > 0 ||
		countSubAgentInspectionProbeEvidence(commands) > 0 {
		return ""
	}
	return "no file changes and no inspection or verification evidence"
}

func hostWorkspaceInventoryEvidence(projectPath string) bool {
	return strings.TrimSpace(probeCodingWorkspace(projectPath)) != ""
}

func dropInspectOnlyInventoryFailures(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	out := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, cmd := range commands {
		if subAgentInspectOnlyInventoryCommand(cmd.Command) {
			continue
		}
		out = append(out, cmd)
	}
	return out
}

func subAgentInspectOnlyInventoryCommand(command string) bool {
	return subAgentUnixInspectOnlyCommand(command) ||
		subAgentWindowsPythonInspectOnlyCommand(command) ||
		subAgentPowerShellInspectOnlyCommand(command)
}

// countSubAgentInspectionProbeEvidence counts shell probes that prove the agent
// inspected the environment (version checks, ls/find/which, and soft "path does
// not exist" probes). These satisfy no-change quality gates for env-check steps
// that intentionally make no file edits.
func countSubAgentInspectionProbeEvidence(commands []CodingSubAgentCommandResult) int {
	count := 0
	for _, cmd := range commands {
		if cmd.Succeeded {
			if subAgentInspectionProbeCommand(cmd.Command) && !subAgentCommandSuccessLooksEmpty(cmd) {
				count++
			}
			continue
		}
		// Negative existence checks (missing dir/file) are still useful evidence
		// for "check remote environment / workdir" plan steps.
		if subAgentCommandIsSoftInspectionProbeFailure(cmd) {
			count++
		}
	}
	return count
}

// subAgentInspectionProbeCommand reports whether a shell command is a read-only
// environment / path inspection probe (not a build/test/write).
func subAgentInspectionProbeCommand(command string) bool {
	normalized, segments := normalizeShellCommandSegments(command)
	if normalized == "" {
		return false
	}
	if subAgentDiagnosticProbeCommand(normalized) {
		return true
	}
	if len(segments) == 0 {
		return false
	}
	hasRealProbe := false
	for _, segment := range segments {
		if !subAgentInspectionProbeCommandSegment(segment) {
			return false
		}
		if len(segment) == 0 {
			continue
		}
		switch commandNameBase(segment[0]) {
		case "echo", "printf", "true", "false":
			// Separators / no-ops alone are not inspection evidence.
		default:
			hasRealProbe = true
		}
	}
	return hasRealProbe
}

func subAgentInspectionProbeCommandSegment(segment []string) bool {
	segment = stripVerificationCommandPrefixes(segment)
	if len(segment) == 0 {
		return false
	}
	if subAgentDiagnosticProbeCommandSegment(segment) {
		return true
	}
	cmd := commandNameBase(segment[0])
	switch cmd {
	case "ls", "find", "which", "type", "test", "stat", "uname", "pwd", "id",
		"whoami", "file", "basename", "dirname", "realpath", "readlink",
		"hostname", "nproc", "getconf", "arch", "tree", "du",
		"true", "false", "printf", "echo":
		return true
	case "python", "python.exe", "python3", "python3.exe", "py", "py.exe":
		script, ok := pythonInspectDashCScript(segment)
		return ok && pythonInspectScriptIsListDirOnly(script)
	case "command":
		// `command -v g++` / `command -V cmake`
		for _, arg := range segment[1:] {
			a := strings.TrimSpace(normalizeShellCommandToken(arg))
			if a == "-v" || a == "-V" {
				return true
			}
		}
	}
	return false
}

// subAgentMissingPathProbeMarkers are result phrases that mean a path probe
// answered "does not exist" (valid env-check evidence, not a hard task failure).
var subAgentMissingPathProbeMarkers = []string{
	"no such file or directory",
	"cannot access",
	"not a directory",
	"does not exist",
	"no such file",
	"cannot open",
	"can't cd to",
	"cannot cd",
	"cannot find the path",
	"找不到路径",
	"找不到文件",
	"文件不存在",
	"路径不存在",
	"不是目录",
}

// subAgentCommandIsSoftInspectionProbeFailure treats missing-path probe failures
// as non-blocking diagnostic outcomes (the probe answered "does not exist").
//
// Soft cases:
//  1. Path probes (ls/stat/find/test/…) with a missing-path error message.
//  2. Pure `test`/`[` existence probes (any non-hard failure; exit-code only).
//  3. Inspection probes that never ran because ssh_bash could not cd into
//     working_dir (common on brand-new remote project paths).
//  4. Multi-tool version inventory probes (e.g. g++/gcc/clang++ --version)
//     where some tools report versions and others are "not found" — documenting
//     an optional missing compiler is a valid T1 env finding, not a hard fail.
//  5. Multi-tool `which`/`command -v` inventory: GNU which exits 1 when any
//     named tool is missing and omits that name from stdout (no "not found"
//     line). Agents commonly chain `which g++ gcc clang++ cmake make && …`;
//     when required tools (g++/cmake/make) are listed as found paths and only
//     optional ones (clang++) are absent, that is valid T1 env evidence.
//
// Not soft: single required toolchain fully missing (no version output),
// permission denied, compile/link errors.
func subAgentCommandIsSoftInspectionProbeFailure(cmd CodingSubAgentCommandResult) bool {
	if cmd.Succeeded {
		return false
	}
	if subAgentDiagnosticProbeFailureResultLooksHard(cmd.Summary) {
		return false
	}
	summary := strings.ToLower(strings.Join(strings.Fields(cmd.Summary), " "))

	// `rg`, `grep`, and `git grep` use exit code 1 for the ordinary negative
	// result "no matches".  This is inspection evidence, not a failed build or
	// task action.  Keep exit 2 (bad pattern/I/O), 127 (tool missing), permission
	// errors, and compounds containing non-inspection commands hard.
	if subAgentReadOnlySearchNoMatchFailure(cmd.Command, cmd.Summary) {
		return true
	}

	// On Windows PowerShell, native `rg` receives unexpanded Unix globs such as
	// `src/*.cpp` or `_t2*` literally and exits 2 with Win32 os error 123.
	// Treat only that specific glob-syntax failure on a read-only search
	// compound as soft; regex errors, missing-dir I/O errors, permission denied,
	// and mixed build/test compounds remain hard.
	if subAgentWindowsSearchGlobSyntaxFailure(cmd.Command, cmd.Summary) {
		return true
	}

	// (1) Explicit path existence probes with a missing-path message.
	if subAgentPathExistenceProbeCommand(cmd.Command) && subAgentSummaryHasMissingPathMarker(summary) {
		return true
	}

	// (2) Pure `test`/`[` existence probes only communicate via exit code.
	// Remote ssh_bash often wraps them in large script dumps, so do not require
	// empty/silent output — any non-hard failure is a valid negative finding.
	if subAgentIsExistenceTestCommand(cmd.Command) {
		return true
	}

	// (3) Workdir/cd gate failed before a read-only probe body ran.
	// Remote ssh_bash wraps every call as `cd workdir` then the command; when the
	// project dir does not exist yet, even `g++ --version` fails with a cd error.
	// subAgentInspectionProbeCommand already covers diagnostic version probes.
	if subAgentMissingWorkdirCdFailure(summary) && subAgentInspectionProbeCommand(cmd.Command) {
		return true
	}

	// (4) Partial toolchain inventory: some tools printed versions and others
	// were not found (common: g++ present, clang++ absent).
	// Also soft when the summary was truncated (PTY dump) and only shows
	// not-found for a subset of tools named in a multi-tool --version probe —
	// we must not require the successful banner text still be present.
	// Accept inventory-only compounds (which + --version | head) in addition to
	// pure diagnostic probes — agents often mix both in one T1 shell line.
	if (subAgentDiagnosticProbeCommand(cmd.Command) || subAgentToolchainInventoryOnlyCommand(cmd.Command)) &&
		subAgentSummaryLooksLikeCommandNotFound(summary) &&
		(subAgentSummaryLooksLikeSuccessfulToolchainVersion(summary) ||
			subAgentPartialVersionInventoryMissingOnlySomeTools(cmd.Command, summary)) {
		return true
	}

	// (5) Multi-tool which/command -v inventory with optional tools absent.
	// GNU which does not print "clang++: not found"; it just exits 1 after
	// listing the tools that exist. Version probes after `&&` never run.
	if subAgentPartialWhichInventorySoftFailure(cmd) {
		return true
	}

	// `tree` is a convenience-only directory renderer, not a project build
	// dependency. Minimal remote images often omit it. Agents sometimes place
	// it before CMake/compiler checks in an `&&` chain, so its absence aborts
	// otherwise useful verification. Treat only this exact missing-command case
	// as soft; failures from find/ls/cmake/the compiler remain actionable.
	if subAgentOptionalTreeDisplayCommandMissing(cmd.Command, summary) {
		return true
	}
	// Inventory-only probes (ls/file/stat, python -c os.listdir) cannot fail
	// the product task. Guest-interpreter and Unix-tool errors are not
	// "implementation dependency not met".
	if subAgentInspectOnlyInventoryCommand(cmd.Command) {
		return true
	}
	return false
}

func subAgentReadOnlySearchNoMatchFailure(command, summary string) bool {
	if !subAgentSummaryLooksLikeSearchNoMatch(summary) {
		return false
	}
	return subAgentReadOnlySearchCompoundCommand(command)
}

func subAgentWindowsSearchGlobSyntaxFailure(command, summary string) bool {
	if !strings.ContainsAny(command, "*?") {
		return false
	}
	if !subAgentSummaryLooksLikeWindowsGlobSyntaxError(summary) {
		return false
	}
	return subAgentReadOnlySearchCompoundCommand(command)
}

func subAgentSummaryLooksLikeWindowsGlobSyntaxError(summary string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(summary), " "))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "os error 123") ||
		strings.Contains(lower, "the filename, directory name, or volume label syntax is incorrect") ||
		strings.Contains(summary, "文件名、目录名或卷标语法不正确")
}

func subAgentReadOnlySearchCompoundCommand(command string) bool {
	if subAgentReadOnlySearchSegments(shellCommandSegments(command), false) {
		return true
	}
	// PowerShell foreach loops around read-only search commands use `{ ... }`
	// blocks and `$var` banners (e.g. `foreach ($d in @('a','b')) { "=== $d:"; rg ... }`).
	// Reject subexpressions (`$(...)`) and backtick escapes so arbitrary commands
	// cannot hide inside a foreach header or banner literal.
	if strings.Contains(command, "$(") || strings.ContainsRune(command, '`') || strings.Contains(command, "||") {
		return false
	}
	return subAgentReadOnlySearchSegments(splitPowerShellInspectSegments(command), true)
}

func subAgentReadOnlySearchSegments(segments [][]string, allowPowerShellForeach bool) bool {
	if len(segments) == 0 {
		return false
	}
	hasSearch := false
	for _, segment := range segments {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		if len(segment) == 1 && (subAgentDiagnosticEchoSeparator(segment) ||
			(allowPowerShellForeach && isPowerShellInspectBannerLiteral(segment[0]))) {
			continue
		}
		if !subAgentUnixInspectProbeArgsOK(segment[1:]) {
			return false
		}
		cmd := strings.ToLower(commandNameBase(segment[0]))
		switch cmd {
		case "rg", "rg.exe", "ripgrep", "grep", "grep.exe", "select-string", "sls", "findstr", "findstr.exe":
			hasSearch = true
		case "git", "git.exe":
			if len(segment) < 2 || normalizeShellExecutableToken(segment[1]) != "grep" {
				return false
			}
			hasSearch = true
		case "sort":
			if !subAgentSortArgsAreReadOnly(segment[1:]) {
				return false
			}
			continue
		case "cd", "pushd", "popd", "set-location", "sl",
			"get-location", "gl", "split-path", "resolve-path", "rvpa",
			"select-object", "select", "out-string", "format-table", "ft",
			"format-list", "fl", "sort-object", "measure-object", "measure",
			"head", "tail", "wc", "cut", "uniq", "tr", "more",
			"get-childitem", "gci", "get-item", "gi", "get-content", "gc",
			"ls", "ls.exe", "dir", "dir.exe", "cat", "type", "stat", "stat.exe",
			"file", "file.exe", "pwd", "pwd.exe", "test-path":
			continue
		case "echo", "printf", "write-output":
			if !subAgentDiagnosticEchoSeparator(segment[1:]) &&
				!(allowPowerShellForeach && isPowerShellInspectBannerArgs(segment[1:])) {
				return false
			}
			continue
		case "foreach":
			if !allowPowerShellForeach || !isPowerShellInspectForeachHeader(segment) {
				return false
			}
			continue
		default:
			return false
		}
	}
	return hasSearch
}

func subAgentSummaryLooksLikeSearchNoMatch(summary string) bool {
	if exitCode, found := subAgentSummaryExitCode(summary); found {
		// rg/grep/git-grep reserve 1 for a clean no-match result. An explicit
		// operational exit code (normally 2) wins over possibly misleading text.
		return exitCode == 1
	}
	summary = strings.ToLower(strings.Join(strings.Fields(summary), " "))
	for _, phrase := range []string{
		"no match", "no matches", "0 matches", "found 0 matches",
		"no results", "0 results", "found 0 results",
		"未找到匹配", "没有匹配",
	} {
		if strings.Contains(summary, phrase) {
			return true
		}
	}
	return false
}

func subAgentSummaryExitCode(summary string) (int, bool) {
	// Dedicated shell instrumentation is authoritative only when the marker is
	// a standalone output line. This avoids treating command output such as
	// `echo "EXIT: 1"` as the shell's actual status.
	if code, found := remoteCodingParseAuthoritativeExitMarker(summary); found {
		return code, true
	}
	lastCode := 0
	found := false
	for _, field := range strings.FieldsFunc(summary, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ';'
	}) {
		field = strings.ToLower(strings.TrimSpace(field))
		value, ok := remoteCodingToolResultLineFieldValue(field, "exit_code", "exit code")
		if !ok {
			if rest, hasPrefix := strings.CutPrefix(field, "command exited with code "); hasPrefix {
				value, ok = strings.TrimSpace(rest), true
			}
		}
		if !ok {
			continue
		}
		if remoteCodingExitCodeValueIsZero(value) {
			lastCode, found = 0, true
			continue
		}
		if remoteCodingExitCodeValueLooksFailed(value) {
			// Search only distinguishes the conventional no-match code (1) from
			// every operational failure, so preserve 1 and collapse the rest.
			digits := strings.FieldsFunc(value, func(r rune) bool {
				return r < '0' || r > '9'
			})
			if len(digits) > 0 && digits[0] == "1" {
				lastCode = 1
			} else {
				lastCode = 2
			}
			found = true
		}
	}
	return lastCode, found
}

func subAgentOptionalTreeDisplayCommandMissing(command, summary string) bool {
	if !subAgentSummaryReportsToolNotFound(summary, "tree") {
		return false
	}
	segments := shellCommandSegments(command)
	if len(segments) == 0 {
		return false
	}
	first := stripVerificationCommandPrefixes(segments[0])
	return len(first) > 0 && commandNameBase(first[0]) == "tree"
}

func subAgentOptionalUnixInspectCommandMissing(command, summary string) bool {
	if !subAgentWindowsInspectShellNoise(summary) {
		return false
	}
	return subAgentUnixInspectOnlyCommand(command)
}

// subAgentWindowsInspectShellNoise is a PowerShell/cmd rejection of a Unix
// inspect tool, not a missing product artifact. `ls -lh` fails as an unknown
// parameter (ls is a Get-ChildItem alias); `file` fails as command-not-found.
func subAgentWindowsInspectShellNoise(summary string) bool {
	if subAgentSummaryLooksLikeCommandNotFound(summary) {
		return true
	}
	lower := strings.ToLower(summary)
	return strings.Contains(summary, "找不到与参数名称") ||
		strings.Contains(summary, "找不到接受实际参数") ||
		strings.Contains(lower, "cannot find a parameter") ||
		strings.Contains(lower, "a parameter cannot be found") ||
		strings.Contains(lower, "a positional parameter cannot be found") ||
		strings.Contains(lower, "a parameter name is missing")
}

func subAgentUnixInspectOnlyCommand(command string) bool {
	segments := shellCommandSegments(command)
	if len(segments) == 0 {
		return false
	}
	sawInspect := false
	for _, segment := range segments {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		cmd := commandNameBase(segment[0])
		switch cmd {
		case "file", "file.exe", "stat", "stat.exe", "ls", "ls.exe", "dir", "dir.exe":
			if !subAgentUnixInspectProbeArgsOK(segment[1:]) {
				return false
			}
			sawInspect = true
		case "echo":
			if !subAgentDiagnosticEchoSeparator(segment[1:]) {
				return false
			}
		case "cd", "pushd", "popd", "pwd", "pwd.exe", "head", "tail", "more":
			continue
		default:
			return false
		}
	}
	return sawInspect
}

func subAgentUnixInspectProbeArgsOK(args []string) bool {
	for _, arg := range args {
		token := strings.TrimSpace(normalizeShellCommandToken(arg))
		if token == "" || token == "2>&1" {
			continue
		}
		if isShellVerificationOutputRedirectionToken(token) || strings.HasPrefix(token, ">") || strings.HasPrefix(token, ">>") {
			return false
		}
	}
	return true
}

// subAgentPartialWhichInventorySoftFailure reports multi-name which/type/
// command -v inventories where required build tools appear as found paths and
// only optional tools are missing (exit non-zero with no hard-error markers).
func subAgentPartialWhichInventorySoftFailure(cmd CodingSubAgentCommandResult) bool {
	if cmd.Succeeded {
		return false
	}
	if subAgentDiagnosticProbeFailureResultLooksHard(cmd.Summary) {
		return false
	}
	if !subAgentToolchainInventoryOnlyCommand(cmd.Command) {
		return false
	}
	tools := subAgentWhichInventoryToolsInCommand(cmd.Command)
	if len(tools) < 2 {
		return false
	}
	foundRequired := 0
	missingRequired := 0
	missingOptional := 0
	for _, tool := range tools {
		found := subAgentSummaryShowsWhichFoundTool(cmd.Summary, tool)
		if subAgentToolchainToolIsRequiredBuildProbe(tool) {
			if found {
				foundRequired++
			} else {
				missingRequired++
			}
		} else if !found {
			missingOptional++
		}
	}
	// Soft only when every required tool named in the inventory is present and
	// at least one explicitly-requested optional tool is absent. This prevents a
	// failed inventory containing only required tools from hiding an unrelated
	// shell or transport failure.
	return foundRequired > 0 && missingRequired == 0 && missingOptional > 0
}

// subAgentToolchainInventoryOnlyCommand is true when every shell segment is a
// read-only env inventory probe (which/version/uname/…) or a pipe viewer
// (head/tail) used to trim version output — never a build/test/write command.
func subAgentToolchainInventoryOnlyCommand(command string) bool {
	segments := shellCommandSegments(strings.ToLower(command))
	if len(segments) == 0 {
		return false
	}
	hasInventory := false
	for _, segment := range segments {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		cmd := commandNameBase(segment[0])
		switch cmd {
		case "which", "where", "where.exe", "type", "whatis":
			hasInventory = true
			continue
		case "command":
			if !subAgentCommandLookupProbe(segment[1:]) {
				return false
			}
			hasInventory = true
			continue
		case "echo", "printf":
			// Only decorative inventory banners ("=== g++ ===", "---"), not prose.
			if !subAgentDiagnosticEchoSeparator(segment[1:]) {
				return false
			}
			continue
		case "false":
			// A deliberate failing shell command is not environment inventory.
			return false
		case "true", "head", "tail",
			"uname", "nproc", "arch", "hostname", "id", "whoami", "pwd",
			"getconf", "free", "df", "ls", "stat", "file",
			"select-string", "select-object":
			// Viewers / env facts allowed only alongside real inventory segments.
			continue
		}
		if subAgentWindowsPathInventorySegment(segment) {
			continue
		}
		if subAgentDiagnosticProbeCommandSegment(segment) {
			hasInventory = true
			continue
		}
		if subAgentInspectionProbeCommandSegment(segment) {
			continue
		}
		return false
	}
	return hasInventory
}

// subAgentCommandLookupProbe accepts only the non-executing `command -v/-V`
// forms. `command <program>` would execute that program and must never make a
// failed shell line eligible for the inventory soft-failure path.
func subAgentCommandLookupProbe(args []string) bool {
	hasLookupFlag := false
	hasToolName := false
	for _, arg := range args {
		tok := strings.TrimSpace(normalizeShellCommandToken(arg))
		if tok == "" {
			continue
		}
		if tok == "-v" || tok == "-V" {
			hasLookupFlag = true
			continue
		}
		if strings.HasPrefix(tok, "-") {
			return false
		}
		hasToolName = true
	}
	return hasLookupFlag && hasToolName
}

// subAgentWhichInventoryToolsInCommand lists tool names passed to which/type/
// command -v (or where on Windows) in a compound inventory command.
func subAgentWhichInventoryToolsInCommand(command string) []string {
	seen := make(map[string]bool)
	var tools []string
	for _, segment := range shellCommandSegments(strings.ToLower(command)) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		cmd := commandNameBase(segment[0])
		args := segment[1:]
		switch cmd {
		case "which", "where", "where.exe", "type":
			// which g++ gcc clang++  /  type -a g++  /  where g++
		case "command":
			// command -v g++ / command -V cmake
			if !subAgentCommandLookupProbe(args) {
				continue
			}
			cleaned := make([]string, 0, len(args))
			for _, a := range args {
				tok := strings.TrimSpace(normalizeShellCommandToken(a))
				if tok == "-v" || tok == "-V" {
					continue
				}
				if tok == "" || strings.HasPrefix(tok, "-") {
					continue
				}
				cleaned = append(cleaned, tok)
			}
			args = cleaned
		default:
			continue
		}
		for _, a := range args {
			tok := strings.TrimSpace(normalizeShellCommandToken(a))
			if tok == "" || strings.HasPrefix(tok, "-") || isShellVerificationOutputRedirectionToken(tok) {
				continue
			}
			name := commandNameBase(tok)
			if name == "cl.exe" {
				name = "cl"
			}
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			tools = append(tools, name)
		}
	}
	return tools
}

// subAgentSummaryShowsWhichFoundTool reports that which/type output lists an
// absolute (or path-like) location for tool — e.g. "/usr/bin/g++".
func subAgentSummaryShowsWhichFoundTool(summary, tool string) bool {
	tool = strings.ToLower(strings.TrimSpace(tool))
	if tool == "" || summary == "" {
		return false
	}
	for _, line := range strings.Split(summary, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		// Skip PTY dumps / wrapper echoes that mention the tool name in the command.
		if strings.HasPrefix(lower, "$") || strings.HasPrefix(lower, "sh -lc") ||
			strings.HasPrefix(lower, "bash -lc") || strings.Contains(lower, "which ") ||
			strings.Contains(lower, "command -v") || strings.HasPrefix(lower, "eval ") ||
			strings.HasPrefix(lower, "[ssh_") || strings.HasPrefix(lower, "状态:") {
			continue
		}
		// Normalize Windows separators then take basename.
		norm := strings.ReplaceAll(lower, "\\", "/")
		base := pathpkg.Base(norm)
		base = strings.TrimSuffix(base, ".exe")
		if base == tool {
			return true
		}
	}
	return false
}

func subAgentSummaryLooksLikeCommandNotFound(summary string) bool {
	// Keep markers tight: bare "not found" / "no such file or directory" also
	// appear in path probes and unrelated errors, and would over-soft case (4).
	for _, marker := range []string{
		"command not found",
		"is not recognized",
		"不是内部或外部命令",
		"无法将", // PowerShell: 无法将“xxx”项识别为…
		"could not find files for the given pattern",
	} {
		if strings.Contains(summary, marker) {
			return true
		}
	}
	// sh/bash style: "sh: 1: clang++: not found" / "bash: foo: not found"
	if strings.Contains(summary, ": not found") {
		return true
	}
	return false
}

// subAgentSummaryLooksLikeSuccessfulToolchainVersion reports that a diagnostic
// probe body contains at least one real tool version banner (not just errors).
//
// Markers must come from tool *output*, not from the probe command text that
// remote PTY dumps echo (e.g. `sh -lc 'g++ --version'`). Matching on bare
// "--version" + tool name would false-soft a fully missing compiler.
func subAgentSummaryLooksLikeSuccessfulToolchainVersion(summary string) bool {
	if summary == "" {
		return false
	}
	for _, marker := range []string{
		"free software foundation",
		"copyright (c)",
		"cmake version", // cmake stdout, not a common flag form
		"gnu make",
		"clang version",
		"apple clang",
		"go version go", // "go version go1.22.x" stdout; avoids matching only the words in a command dump
		"rustc 1.",
		"rustc 0.",
	} {
		if strings.Contains(summary, marker) {
			return true
		}
	}
	// Compiler identity banners: "g++ (Ubuntu …)", "g++.exe (Rev…, Built by MSYS2…)"
	for _, tool := range []string{"g++", "gcc", "c++", "clang", "clang++"} {
		if subAgentSummaryHasToolchainParenBanner(summary, tool) {
			return true
		}
	}
	return false
}

// subAgentSummaryHasToolchainParenBanner matches "<tool> (" or "<tool>.exe (" in
// version stdout (not "tool: not found" / flag-only command echoes).
func subAgentSummaryHasToolchainParenBanner(summary, tool string) bool {
	tool = strings.ToLower(strings.TrimSpace(tool))
	if tool == "" {
		return false
	}
	for _, form := range []string{tool + " (", tool + ".exe ("} {
		if strings.Contains(summary, form) {
			return true
		}
	}
	return false
}

// subAgentPartialVersionInventoryMissingOnlySomeTools reports multi-tool
// --version inventories where the summary only marks optional tools as
// not-found (e.g. clang++), with no required build tool (g++/cmake/make)
// reported missing. Used when compactCommandResult truncates away successful
// version banners but keeps the optional-tool error line.
//
// If a required tool is reported missing, stay hard — that is a real env gap.
func subAgentPartialVersionInventoryMissingOnlySomeTools(command, summary string) bool {
	tools := subAgentVersionProbeToolsInCommand(command)
	if len(tools) < 2 {
		return false
	}
	missingOptional := false
	for _, tool := range tools {
		if !subAgentSummaryReportsToolNotFound(summary, tool) {
			continue
		}
		if subAgentToolchainToolIsRequiredBuildProbe(tool) {
			return false
		}
		missingOptional = true
	}
	return missingOptional
}

func subAgentToolchainToolIsRequiredBuildProbe(tool string) bool {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "g++", "gcc", "c++", "cmake", "make", "gmake", "mingw32-make", "cl", "cl.exe":
		return true
	default:
		// clang++/pkg-config/boost probes are treated as optional inventory.
		return false
	}
}

// subAgentVersionProbeToolsInCommand lists tools invoked with a version/probe
// flag in a diagnostic inventory (g++, clang++, cmake, make, pkg-config, …).
func subAgentVersionProbeToolsInCommand(command string) []string {
	seen := make(map[string]bool)
	var tools []string
	// Pass the raw command (lowercased) into shellCommandSegments so ";" / "&&"
	// stay as boundaries. Do NOT strings.Fields-join first — that glues "2>&1;"
	// into one token and drops tools from the inventory.
	for _, segment := range shellCommandSegments(strings.ToLower(command)) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		cmd := commandNameBase(segment[0])
		switch cmd {
		case "echo", "printf", "true", "false", "cd":
			continue
		}
		args := stripShellRedirectionOnlyArgs(segment[1:])
		if !subAgentDiagnosticCompilerProbeArgs(args) && !subAgentDiagnosticVersionProbeArgs(args) &&
			!(subAgentDiagnosticBareProbeTool(cmd) && subAgentDiagnosticProbeArgsAreOnlyRedirection(args)) {
			continue
		}
		if seen[cmd] {
			continue
		}
		seen[cmd] = true
		tools = append(tools, cmd)
	}
	return tools
}

func subAgentSummaryReportsToolNotFound(summary, tool string) bool {
	tool = strings.ToLower(strings.TrimSpace(tool))
	summary = strings.ToLower(summary)
	if tool == "" || summary == "" {
		return false
	}
	// Prefix forms already include a delimiter before the tool name.
	for _, form := range []string{
		"bash: " + tool + ":",
		"sh: 1: " + tool + ":",
		"sh: " + tool + ":",
	} {
		if strings.Contains(summary, form) {
			return true
		}
	}
	// "g++: not found" must not match inside "clang++: not found".
	for _, suffix := range []string{": not found", ": command not found"} {
		needle := tool + suffix
		for i := 0; i+len(needle) <= len(summary); i++ {
			if summary[i:i+len(needle)] != needle {
				continue
			}
			if i > 0 {
				prev := summary[i-1]
				// '+' is part of g++/c++/clang++ names — treat as inside a longer tool.
				if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') || prev == '+' || prev == '_' || prev == '-' {
					continue
				}
			}
			return true
		}
	}
	return false
}

func subAgentSummaryHasMissingPathMarker(summary string) bool {
	for _, marker := range subAgentMissingPathProbeMarkers {
		if strings.Contains(summary, marker) {
			return true
		}
	}
	return false
}

func subAgentIsExistenceTestCommand(command string) bool {
	_, segments := normalizeShellCommandSegments(command)
	if len(segments) == 0 {
		return false
	}
	sawProbe := false
	for _, segment := range segments {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			return false
		}
		cmd := commandNameBase(segment[0])
		switch cmd {
		case "echo", "printf", "true", "false":
			continue
		case "test", "[":
			// Normal forms: test -d path  /  [ -d path ]
			if !subAgentTestSegmentIsExistenceProbe(segment[1:]) {
				return false
			}
			sawProbe = true
		case "-d", "-e", "-f", "-L", "-h", "-b", "-c", "-p", "-S":
			// `[` / `]` are stripped by normalizeShellCommandToken, so
			// `[ -f /path ]` is often tokenized as ["-f", "/path"].
			if !subAgentTestSegmentIsExistenceProbe(segment) {
				return false
			}
			sawProbe = true
		default:
			return false
		}
	}
	return sawProbe
}

func subAgentTestSegmentIsExistenceProbe(args []string) bool {
	// Accept: test -d path | test -e path | test -f path | test -L path
	// and flag-first form after `[` stripping: -f /path
	cleaned := make([]string, 0, len(args))
	for _, a := range args {
		tok := strings.TrimSpace(normalizeShellCommandToken(a))
		if tok == "" || tok == "]" || tok == "[" || tok == "2>&1" {
			continue
		}
		cleaned = append(cleaned, tok)
	}
	if len(cleaned) < 2 {
		return false
	}
	switch cleaned[0] {
	case "-d", "-e", "-f", "-L", "-h", "-b", "-c", "-p", "-S":
		return true
	case "!", "-n", "-z":
		// Negated / string tests are not pure path-existence probes.
		return false
	default:
		return false
	}
}

// subAgentMissingWorkdirCdFailure detects remote/local shell wrappers that fail
// only because the configured working directory does not exist.
func subAgentMissingWorkdirCdFailure(summary string) bool {
	if summary == "" {
		return false
	}
	// Require a missing-path signal AND a cd token so we do not soft-match
	// unrelated "cannot cd" / permission issues (those are hard-filtered above
	// when markers like permission denied are present).
	hasMissing := strings.Contains(summary, "no such file or directory") ||
		strings.Contains(summary, "does not exist") ||
		strings.Contains(summary, "not a directory")
	if !hasMissing {
		return false
	}
	return strings.Contains(summary, "can't cd to") ||
		strings.Contains(summary, "cannot cd") ||
		strings.Contains(summary, "cd:") ||
		strings.Contains(summary, " cd ")
}

// subAgentPathExistenceProbeCommand is true for read-only probes whose failure
// commonly means "path missing" rather than "task broken".
func subAgentPathExistenceProbeCommand(command string) bool {
	_, segments := normalizeShellCommandSegments(command)
	if len(segments) == 0 {
		return false
	}
	hasPathProbe := false
	for _, segment := range segments {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			return false
		}
		cmd := commandNameBase(segment[0])
		switch cmd {
		case "ls", "find", "stat", "test", "realpath", "readlink", "file", "dir":
			hasPathProbe = true
		case "echo", "printf", "true", "false", "cd", "pushd", "popd", "pwd", "head", "tail", "more":
			// Allowed as separators / location changes / output viewers.
			// `cd missing && file snake.exe` is still a missing-path inspect.
		default:
			return false
		}
	}
	return hasPathProbe
}

// normalizeShellCommandSegments lowercases/collapses whitespace and returns
// shell segments once, shared by inspection/path probe classifiers.
func normalizeShellCommandSegments(command string) (string, [][]string) {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" {
		return "", nil
	}
	return normalized, shellCommandSegments(normalized)
}

func summarizeSubAgentCreatedFileContextEvidence(filesCreated, filesRead []string, searches []CodingSubAgentSearchResult, dynamicTools []CodingSubAgentDynamicToolResult, workspaceWasEmpty bool) string {
	filesCreated = uniqueSortedSubAgentStrings(filesCreated)
	if len(filesCreated) == 0 {
		return ""
	}
	// New projects genuinely have no adjacent source files to inspect. The host
	// inventory is collected before the model starts and is the authoritative
	// evidence that this is a greenfield workspace, so do not manufacture a
	// redundant tool call merely to satisfy the audit.
	if workspaceWasEmpty {
		return ""
	}
	contextReads := existingSubAgentModifiedFiles(filesRead, filesCreated)
	if len(contextReads) > 0 || countSuccessfulSubAgentSearches(searches) > 0 || countSuccessfulSubAgentInspectionDynamicTools(dynamicTools) > 0 {
		return ""
	}
	return "created files without inspection or project-context evidence"
}

func projectWorkspaceWasEmpty(projectPath string) bool {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return false
	}
	entries, err := os.ReadDir(projectPath)
	if err != nil {
		return false
	}
	// A host baseline commit may already have created .git. That directory is
	// not a project file, so a new directory with no source stays greenfield.
	for _, entry := range entries {
		if entry.Name() == ".git" {
			continue
		}
		return false
	}
	return true
}
func countSuccessfulSubAgentInspectionDynamicTools(tools []CodingSubAgentDynamicToolResult) int {
	count := 0
	for _, tool := range tools {
		if tool.Succeeded && subAgentDynamicToolProvidesInspectionEvidence(tool) && !subAgentDynamicToolInspectionOutputLooksEmpty(tool) {
			count++
		}
	}
	return count
}

func subAgentDynamicToolInspectionOutputLooksEmpty(tool CodingSubAgentDynamicToolResult) bool {
	summary := strings.TrimSpace(tool.Summary)
	if summary == "" || summary == "(无输出)" {
		return true
	}
	if subAgentDynamicToolIsKnowledgeSearch(tool) {
		normalized := strings.ToLower(strings.Join(strings.Fields(summary), " "))
		for _, phrase := range []string{
			"no results",
			"no results found",
			"0 results",
			"found 0 results",
			"no matches",
			"0 matches",
			"found 0 matches",
			"no documents found",
			"no memories found",
			"no relevant memories found",
			"no records found",
		} {
			if subAgentSummaryContainsEmptyVerificationPhrase(normalized, phrase) {
				return true
			}
		}
	}
	return false
}

func subAgentDynamicToolIsKnowledgeSearch(tool CodingSubAgentDynamicToolResult) bool {
	switch strings.ToLower(strings.TrimSpace(tool.Tool)) {
	case "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search":
		return true
	default:
		return false
	}
}

func subAgentDynamicToolProvidesInspectionEvidence(tool CodingSubAgentDynamicToolResult) bool {
	if subAgentDynamicToolIsKnowledgeSearch(tool) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(tool.Tool)) {
	case "call_mcp_tool":
		return subAgentMCPToolCallProvidesInspectionEvidence(tool.Name)
	default:
		return false
	}
}

func subAgentMCPToolCallProvidesInspectionEvidence(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, part := range strings.FieldsFunc(name, func(r rune) bool {
		return r == '/' || r == '\\' || r == ':' || r == '-' || r == '_' || r == '.' || unicode.IsSpace(r)
	}) {
		if subAgentMCPToolNamePartLooksMutating(part) {
			return false
		}
	}
	return true
}

func subAgentMCPToolNamePartLooksMutating(part string) bool {
	part = strings.TrimSpace(part)
	if part == "" {
		return false
	}
	lower := strings.ToLower(part)
	switch lower {
	case "write", "create", "add", "insert", "upsert", "update", "delete", "remove", "replace", "rename", "move", "save", "merge", "archive", "restore", "approve", "reject", "enable", "disable", "send", "submit", "publish", "post", "put", "patch", "upload", "apply", "edit", "set", "run", "execute", "exec", "install", "deploy", "start", "stop", "restart":
		return true
	}
	for _, prefix := range []string{"write", "create", "add", "insert", "upsert", "update", "delete", "remove", "replace", "rename", "move", "save", "merge", "archive", "restore", "approve", "reject", "enable", "disable", "send", "submit", "publish", "post", "put", "patch", "upload", "apply", "edit", "execute", "exec", "install", "deploy", "start", "stop", "restart"} {
		if subAgentMCPToolNamePartHasMutatingPrefix(part, lower, prefix) {
			return true
		}
	}
	return false
}

func subAgentMCPToolNamePartHasMutatingPrefix(part, lower, prefix string) bool {
	if !strings.HasPrefix(lower, prefix) || len(lower) <= len(prefix) {
		return false
	}
	suffix := part[len(prefix):]
	if suffix == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(suffix)
	return unicode.IsUpper(first) || unicode.IsDigit(first)
}

func countSuccessfulSubAgentVerificationCommands(commands []CodingSubAgentCommandResult) int {
	count := 0
	for _, cmd := range commands {
		if cmd.Succeeded && isSubAgentVerificationCommand(cmd.Command) && !subAgentVerificationOutputLooksEmpty(cmd) {
			count++
		}
	}
	return count
}

func subAgentVerificationOutputLooksEmpty(cmd CodingSubAgentCommandResult) bool {
	if !isSubAgentVerificationCommand(cmd.Command) {
		return false
	}
	// Compilers like `python -m py_compile` emit no stdout on success; empty
	// output must not be treated as "no tests ran".
	if cmd.Succeeded && subAgentVerificationAllowsSilentSuccess(cmd.Command) {
		return false
	}
	summary := strings.ToLower(strings.Join(strings.Fields(cmd.Summary), " "))
	if summary == "" || summary == "(无输出)" {
		return true
	}
	emptyPhrases := []string{
		"[no test files]",
		"no test files",
		"no tests collected",
		"collected 0 items",
		"collected 0 tests",
		"no tests found",
		"no tests matching",
		"no tests matched",
		"no test files found",
		"no test files were found",
		"no test suite found",
		"no test suites found",
		"no tests were found",
		"no tests to run",
		"matched no packages",
		"0 passing",
		"0 examples",
		"0 tests found",
		"0 tests passed",
		"0 tests run",
		"0 tests total",
		"0 tests completed",
		"0 tests successful",
		"0 tests executed",
		"0 selected",
		"running 0 tests",
		"selected 0",
		"total tests: 0",
		"tests run: 0",
		"tests: 0 total",
		"tests 0 passed",
		"test suites: 0 total",
		"test suites: 0 passed",
		"test files 0 passed",
		"test files: 0 passed",
		"ran 0 tests",
		"executed 0 tests",
		"found 0 tests",
		"# tests 0",
		"0 test cases",
		"0 assertions",
		"0 specs",
		"0 scenarios",
		"0 features",
		"checked 0 files",
		"0 files checked",
		"processed 0 files",
		"0 files processed",
		"analyzed 0 files",
		"0 files analyzed",
		"matched 0 files",
		"found 0 files",
		"0 files found",
		"0 source files",
		"no source files",
		"no tests executed",
		"no specs found",
		"no files matching",
		"no files matched",
		"no matching files",
		"no files to check",
		"no files to lint",
		"no projects matched",
		"no projects found",
		"0 projects",
	}
	for _, phrase := range emptyPhrases {
		if subAgentSummaryContainsEmptyVerificationPhrase(summary, phrase) {
			return true
		}
	}
	return false
}

func subAgentSummaryContainsEmptyVerificationPhrase(summary, phrase string) bool {
	if phrase == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(summary[start:], phrase)
		if idx < 0 {
			return false
		}
		absolute := start + idx
		if subAgentSummaryPhraseHasBoundary(summary, phrase, absolute) {
			return true
		}
		start = absolute + len(phrase)
		if start >= len(summary) {
			return false
		}
	}
}

func subAgentSummaryPhraseHasBoundary(summary, phrase string, absolute int) bool {
	if strings.HasPrefix(phrase, "0 ") && absolute > 0 && isASCIIDigit(summary[absolute-1]) {
		return false
	}
	beforeOK := absolute == 0 || !isASCIIAlphaNumeric(summary[absolute-1])
	after := absolute + len(phrase)
	afterOK := after >= len(summary) || !isASCIIAlphaNumeric(summary[after])
	return beforeOK && afterOK
}

func isASCIIAlphaNumeric(b byte) bool {
	return isASCIIDigit(b) || (b >= 'a' && b <= 'z')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func appendSubAgentQualityFailure(status codingSubAgentQualityStatus, summary string, count int, failure string) (codingSubAgentQualityStatus, string, int) {
	failure = strings.TrimSpace(failure)
	if failure == "" {
		return status, summary, count
	}
	if strings.TrimSpace(summary) == "" {
		summary = failure
	} else {
		summary += "; " + failure
	}
	return codingSubAgentQualityFailed, summary, count + 1
}

func summarizeSubAgentAcceptanceCriteriaEvidence(task *TaskItem, modelSummary string, filesModified, filesCreated []string) string {
	if task == nil || len(task.AcceptanceCriteria) == 0 {
		return ""
	}
	changedFiles := uniqueSortedSubAgentStrings(append(append([]string{}, filesModified...), filesCreated...))
	if len(changedFiles) == 0 {
		return ""
	}
	if !subAgentSummaryMentionsAcceptanceVerification(modelSummary) {
		return "acceptance criteria verification not summarized"
	}
	if !subAgentSummaryReferencesAcceptanceCriterion(modelSummary, task.AcceptanceCriteria) {
		return "acceptance criteria verification does not reference each listed criterion"
	}
	return ""
}

func summarizeSubAgentScopeEvidence(task *TaskItem, modelSummary string, filesModified, filesCreated []string) string {
	if task == nil || len(task.Files) == 0 {
		return ""
	}
	changedFiles := uniqueSortedSubAgentStrings(append(append([]string{}, filesModified...), filesCreated...))
	if len(changedFiles) == 0 {
		return ""
	}
	outside := subAgentFilesOutsidePlannedScope(changedFiles, task.Files)
	if len(outside) == 0 {
		return ""
	}
	// An explicit scope-expansion rationale (or directly naming the extra
	// file) in the model summary acknowledges the deviation; only silent
	// out-of-scope changes warn.
	if subAgentSummaryExplainsScopeExpansion(modelSummary, outside) {
		return ""
	}
	return fmt.Sprintf("changed files outside listed task scope: %s", compactSubAgentFileList(outside, 5))
}

func subAgentFilesOutsidePlannedScope(changedFiles, plannedFiles []string) []string {
	plannedFiles = uniqueSortedSubAgentStrings(plannedFiles)
	if len(changedFiles) == 0 || len(plannedFiles) == 0 {
		return nil
	}
	var outside []string
	for _, changed := range uniqueSortedSubAgentStrings(changedFiles) {
		if subAgentFileWithinPlannedScope(changed, plannedFiles) {
			continue
		}
		outside = append(outside, changed)
	}
	return outside
}

func subAgentFileWithinPlannedScope(changed string, plannedFiles []string) bool {
	changedKey := strings.Trim(subAgentPathEvidenceKey(changed), "/")
	if changedKey == "" {
		return false
	}
	for _, planned := range plannedFiles {
		plannedKey := strings.Trim(subAgentPathEvidenceKey(planned), "/")
		if plannedKey == "" {
			continue
		}
		if changedKey == plannedKey || strings.HasPrefix(changedKey, plannedKey+"/") {
			return true
		}
	}
	return false
}

func subAgentSummaryExplainsScopeExpansion(summary string, outsideFiles []string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" || len(outsideFiles) == 0 {
		return false
	}
	slashSummary := filepath.ToSlash(summary)
	if subAgentSummaryHasScopeExpansionRationale(summary) {
		return true
	}
	for _, file := range outsideFiles {
		key := subAgentPathEvidenceKey(file)
		if subAgentSummaryContainsPathEvidence(slashSummary, key) {
			return true
		}
	}
	return false
}

func subAgentSummaryHasScopeExpansionRationale(summary string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return false
	}
	lower := strings.ToLower(summary)
	for _, token := range []string{
		"scope expansion", "scope expanded", "expanded scope",
		"outside listed", "outside planned", "outside scope", "out of scope",
		"additional file", "additional files", "extra file", "extra files",
		"also changed", "had to update", "needed to update", "required update",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	for _, token := range []string{
		"范围外", "超出范围", "范围扩展", "扩展范围", "涉及文件外",
		"额外修改", "额外文件", "同时修改", "还修改", "需要修改", "必须修改",
	} {
		if strings.Contains(summary, token) {
			return true
		}
	}
	return false
}

func summarizeSubAgentChangedFileSummaryEvidence(modelSummary string, filesModified, filesCreated []string) string {
	modelSummary = strings.TrimSpace(modelSummary)
	if modelSummary == "" {
		return ""
	}
	changedFiles := uniqueSortedSubAgentStrings(append(append([]string{}, filesModified...), filesCreated...))
	if len(changedFiles) == 0 {
		return ""
	}
	missing := subAgentSummaryMissingChangedFiles(modelSummary, changedFiles)
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("changed files not referenced in final summary: %s", compactSubAgentFileList(missing, 5))
}

func subAgentSummaryMissingChangedFiles(summary string, changedFiles []string) []string {
	slashSummary := strings.ToLower(filepath.ToSlash(strings.TrimSpace(summary)))
	if slashSummary == "" {
		return uniqueSortedSubAgentStrings(changedFiles)
	}
	var missing []string
	for _, file := range changedFiles {
		key := subAgentPathEvidenceKey(file)
		if !subAgentSummaryContainsPathEvidence(slashSummary, key) {
			missing = append(missing, file)
		}
	}
	return uniqueSortedSubAgentStrings(missing)
}

func subAgentSummaryContainsPathEvidence(slashSummary, pathKey string) bool {
	slashSummary = strings.ToLower(filepath.ToSlash(strings.TrimSpace(slashSummary)))
	pathKey = strings.ToLower(strings.Trim(subAgentPathEvidenceKey(pathKey), "/"))
	if slashSummary == "" || pathKey == "" {
		return false
	}
	for _, candidate := range []string{pathKey, "./" + pathKey} {
		if subAgentSummaryContainsPathEvidenceCandidate(slashSummary, candidate) {
			return true
		}
	}
	return false
}

func subAgentSummaryContainsPathEvidenceCandidate(summary, candidate string) bool {
	start := 0
	for {
		idx := strings.Index(summary[start:], candidate)
		if idx < 0 {
			return false
		}
		absolute := start + idx
		after := absolute + len(candidate)
		if subAgentPathEvidenceBoundaryBefore(summary, absolute) && subAgentPathEvidenceBoundaryAfter(summary, after) {
			return true
		}
		start = absolute + len(candidate)
	}
}

func subAgentPathEvidenceBoundaryBefore(summary string, absolute int) bool {
	if absolute <= 0 {
		return true
	}
	return !isSubAgentPathEvidenceContinuationByte(summary[absolute-1])
}

func subAgentPathEvidenceBoundaryAfter(summary string, after int) bool {
	if after >= len(summary) {
		return true
	}
	return !isSubAgentPathEvidenceContinuationByte(summary[after])
}

func isSubAgentPathEvidenceContinuationByte(b byte) bool {
	return isASCIIAlphaNumeric(b) || b == '_' || b == '-' || b == '.' || b == '/'
}

func summarizeSubAgentRiskSummaryEvidence(modelSummary string, filesModified, filesCreated []string) string {
	modelSummary = strings.TrimSpace(modelSummary)
	if modelSummary == "" {
		return ""
	}
	changedFiles := uniqueSortedSubAgentStrings(append(append([]string{}, filesModified...), filesCreated...))
	if len(changedFiles) == 0 || subAgentSummaryMentionsRisk(modelSummary) {
		return ""
	}
	return "remaining risk not called out in final summary"
}

func subAgentSummaryMentionsRisk(summary string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return false
	}
	lower := strings.ToLower(summary)
	for _, token := range []string{
		"risk:", "risks:", "risk：", "risks：",
		"remaining risk", "remaining risks", "residual risk", "residual risks",
		"known risk", "known risks", "known issue", "known issues",
		"no known risk", "no known risks", "no known remaining risk", "no known remaining risks",
		"blocker", "blockers", "blocked by",
		"not covered", "not automatically verified", "manual verification", "manual test", "manual testing",
	} {
		if subAgentSummaryContainsRiskPhrase(lower, token) {
			return true
		}
	}
	for _, token := range []string{
		"风险", "剩余风险", "残留风险", "已知风险",
		"阻塞", "已知问题", "未覆盖", "无法自动验证", "人工验证", "手动验证", "人工测试", "手动测试",
	} {
		if strings.Contains(summary, token) {
			return true
		}
	}
	return false
}

func subAgentSummaryContainsRiskPhrase(lowerSummary, phrase string) bool {
	lowerSummary = strings.ToLower(strings.TrimSpace(lowerSummary))
	phrase = strings.ToLower(strings.TrimSpace(phrase))
	if lowerSummary == "" || phrase == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(lowerSummary[start:], phrase)
		if idx < 0 {
			return false
		}
		absolute := start + idx
		if subAgentSummaryPhraseHasBoundary(lowerSummary, phrase, absolute) {
			return true
		}
		start = absolute + len(phrase)
		if start >= len(lowerSummary) {
			return false
		}
	}
}

func summarizeSubAgentVerificationCommandSummaryEvidence(modelSummary string, filesModified, filesCreated []string, commands []CodingSubAgentCommandResult, lastEditSeq uint64) string {
	modelSummary = strings.TrimSpace(modelSummary)
	if modelSummary == "" {
		return ""
	}
	changedFiles := uniqueSortedSubAgentStrings(append(append([]string{}, filesModified...), filesCreated...))
	if len(changedFiles) == 0 {
		return ""
	}
	freshVerification := filterFreshSubAgentVerificationCommands(commands, lastEditSeq)
	if len(freshVerification) == 0 {
		return ""
	}
	freshVerification = filterSubAgentVerificationCommandsWithExecutionEvidence(freshVerification)
	if len(freshVerification) == 0 {
		return "fresh verification command did not produce execution evidence"
	}
	claimed := subAgentClaimedVerificationCommands(modelSummary)
	if len(claimed) == 0 {
		return "verification command not referenced in final summary"
	}
	includesFresh, includesOutcome := subAgentClaimedVerificationIncludesFreshCommandOutcome(claimed, freshVerification)
	if !includesFresh {
		return "fresh verification command not referenced in final summary"
	}
	if !includesOutcome {
		return "fresh verification command outcome not referenced in final summary"
	}
	return ""
}

func filterSubAgentVerificationCommandsWithExecutionEvidence(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	filtered := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, cmd := range commands {
		if cmd.Succeeded && subAgentVerificationOutputLooksEmpty(cmd) {
			continue
		}
		filtered = append(filtered, cmd)
	}
	return filtered
}

func subAgentClaimedVerificationIncludesFreshCommand(claimed []subAgentClaimedVerificationCommand, fresh []CodingSubAgentCommandResult) bool {
	includesFresh, _ := subAgentClaimedVerificationIncludesFreshCommandOutcome(claimed, fresh)
	return includesFresh
}

func subAgentClaimedVerificationIncludesFreshCommandOutcome(claimed []subAgentClaimedVerificationCommand, fresh []CodingSubAgentCommandResult) (bool, bool) {
	if len(claimed) == 0 || len(fresh) == 0 {
		return false, false
	}
	freshCommands := make(map[string]bool, len(fresh))
	for _, cmd := range fresh {
		freshCommands[normalizeSubAgentCommandForEvidence(cmd.Command)] = true
	}
	claimedCommands := make(map[string]subAgentClaimedVerificationCommand, len(claimed))
	for _, command := range claimed {
		if key := normalizeSubAgentCommandForEvidence(command.Command); key != "" {
			claimedCommands[key] = command
		}
	}
	includesFresh := false
	for _, command := range claimed {
		if freshCommands[normalizeSubAgentCommandForEvidence(command.Command)] {
			includesFresh = true
			if command.ClaimedPassed || command.ClaimedFailed {
				return true, true
			}
		}
	}
	for _, cmd := range fresh {
		covered, includesOutcome := subAgentFreshCompoundVerificationCoveredByClaimed(cmd.Command, claimedCommands)
		if !covered {
			continue
		}
		includesFresh = true
		if includesOutcome {
			return true, true
		}
	}
	return includesFresh, false
}

func subAgentFreshCompoundVerificationCoveredByClaimed(command string, claimed map[string]subAgentClaimedVerificationCommand) (bool, bool) {
	if len(claimed) == 0 || !subAgentCommandContainsReliableVerificationChainBoundary(command) {
		return false, false
	}
	segments := shellCommandSegments(command)
	if len(segments) < 2 {
		return false, false
	}
	verificationSegments := 0
	coveredSegments := 0
	includesOutcome := false
	for _, segment := range segments {
		if !isSubAgentVerificationCommandSegment(segment) {
			continue
		}
		verificationSegments++
		claimedCommand, ok := claimed[normalizeSubAgentCommandFieldsForEvidence(segment)]
		if !ok {
			continue
		}
		coveredSegments++
		includesOutcome = includesOutcome || claimedCommand.ClaimedPassed || claimedCommand.ClaimedFailed
	}
	return verificationSegments > 1 && coveredSegments == verificationSegments, includesOutcome
}

func summarizeSubAgentClaimedVerificationEvidence(modelSummary string, commands []CodingSubAgentCommandResult) string {
	missing, _ := collectSubAgentClaimedVerificationEvidence(modelSummary, commands)
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf("claimed verification command not found in audit log: %s", compactSubAgentClaimedCommandList(missing, 3))
}

func summarizeSubAgentClaimedVerificationFailureEvidence(modelSummary string, commands []CodingSubAgentCommandResult) string {
	_, claimedPassedButFailed := collectSubAgentClaimedVerificationEvidence(modelSummary, commands)
	if len(claimedPassedButFailed) == 0 {
		return ""
	}
	return fmt.Sprintf("claimed verification command passed but audit log recorded failure or empty success: %s", compactSubAgentClaimedCommandList(claimedPassedButFailed, 3))
}

func collectSubAgentClaimedVerificationEvidence(modelSummary string, commands []CodingSubAgentCommandResult) ([]string, []string) {
	claimed := subAgentClaimedVerificationCommands(modelSummary)
	if len(claimed) == 0 {
		return nil, nil
	}
	ran := make(map[string][]CodingSubAgentCommandResult, len(commands))
	for _, cmd := range commands {
		if cmd.ExpectNonZero || !isSubAgentVerificationCommand(cmd.Command) {
			continue
		}
		key := normalizeSubAgentCommandForEvidence(cmd.Command)
		if key == "" {
			continue
		}
		ran[key] = append(ran[key], cmd)
	}
	var missing []string
	var claimedPassedButFailed []string
	for _, command := range claimed {
		audited := ran[normalizeSubAgentCommandForEvidence(command.Command)]
		if len(audited) == 0 {
			audited = subAgentClaimedVerificationCoveredByAuditedCompound(command.Command, commands)
		}
		if len(audited) == 0 {
			missing = append(missing, command.Command)
			continue
		}
		if command.ClaimedPassed && len(unresolvedFailedSubAgentCommands(audited)) > 0 {
			claimedPassedButFailed = append(claimedPassedButFailed, command.Command)
		}
	}
	return missing, claimedPassedButFailed
}

func subAgentClaimedVerificationCoveredByAuditedCompound(claimed string, audited []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	claimedKey := normalizeSubAgentCommandForEvidence(claimed)
	if claimedKey == "" {
		return nil
	}
	var covered []CodingSubAgentCommandResult
	for _, cmd := range audited {
		if cmd.ExpectNonZero {
			continue
		}
		var segments [][]string
		if subAgentCommandContainsReliableVerificationChainBoundary(cmd.Command) {
			segments = shellCommandSegments(cmd.Command)
			if len(segments) < 2 {
				segments = nil
			}
		} else if cmd.Succeeded && !subAgentCommandSuccessLooksEmpty(cmd) {
			// PowerShell compounds such as `cd repo; ctest ...` do not use `&&`,
			// yet their guaranteed-succeeded trailing segment still proves the
			// claimed verifier exited 0.
			segments = subAgentCommandGuaranteedSucceededSegments(cmd.Command)
		}
		for _, segment := range segments {
			if normalizeSubAgentCommandFieldsForEvidence(segment) == claimedKey {
				covered = append(covered, cmd)
				break
			}
		}
	}
	return covered
}

func subAgentCommandContainsReliableVerificationChainBoundary(command string) bool {
	for _, field := range shellCommandFields(command) {
		if normalizeShellCommandToken(field) == "&&" {
			return true
		}
	}
	return false
}

func subAgentCommandContainsShellBoundary(command string) bool {
	for _, field := range shellCommandFields(command) {
		if isShellCommandBoundary(normalizeShellCommandToken(field)) {
			return true
		}
	}
	return false
}

type subAgentClaimedVerificationCommand struct {
	Command       string
	ClaimedPassed bool
	ClaimedFailed bool
}

func subAgentClaimedVerificationCommands(summary string) []subAgentClaimedVerificationCommand {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return nil
	}
	var commands []subAgentClaimedVerificationCommand
	parts := strings.Split(summary, "`")
	for i := 1; i < len(parts); i += 2 {
		candidate := strings.TrimSpace(parts[i])
		if candidate == "" || strings.Contains(candidate, "\n") {
			continue
		}
		if len([]rune(candidate)) > 200 {
			continue
		}
		if isSubAgentVerificationCommand(candidate) {
			commands = append(commands, subAgentClaimedVerificationCommand{
				Command:       candidate,
				ClaimedPassed: subAgentInlineVerificationClaimedPassed(parts, i),
				ClaimedFailed: subAgentInlineVerificationClaimedFailed(parts, i),
			})
		}
	}
	commands = append(commands, subAgentClaimedVerificationLineCommands(summary)...)
	return uniqueSubAgentClaimedVerificationCommands(commands)
}

func subAgentClaimedVerificationLineCommands(summary string) []subAgentClaimedVerificationCommand {
	var commands []subAgentClaimedVerificationCommand
	for _, line := range strings.Split(summary, "\n") {
		commands = append(commands, subAgentVerificationLineCommandCandidates(line)...)
	}
	return commands
}

func subAgentVerificationLineCommandCandidates(line string) []subAgentClaimedVerificationCommand {
	candidate, claimedPassed, claimedFailed, ok := subAgentVerificationLineCommandCandidate(line)
	if !ok {
		return nil
	}
	_, rawClaimedPassed, rawClaimedFailed := trimSubAgentClaimedCommandTail(candidate)
	compoundCandidate, compoundClaimedPassed, compoundClaimedFailed := trimSubAgentClaimedCompoundCommandTail(candidate)
	parts := splitSubAgentVerificationCommandCandidates(candidate)
	if len(parts) == 0 {
		parts = []string{candidate}
	}
	commands := make([]subAgentClaimedVerificationCommand, 0, len(parts)+1)
	lineClaimsPassed := claimedPassed || rawClaimedPassed
	lineClaimsFailed := claimedFailed || rawClaimedFailed
	compoundClaimsPassed := lineClaimsPassed || compoundClaimedPassed
	compoundClaimsFailed := lineClaimsFailed || compoundClaimedFailed
	if subAgentClaimedVerificationCandidateHasMultipleVerificationSegments(compoundCandidate) {
		commands = append(commands, subAgentClaimedVerificationCommand{
			Command:       compoundCandidate,
			ClaimedPassed: compoundClaimsPassed,
			ClaimedFailed: compoundClaimsFailed,
		})
	}
	for _, part := range parts {
		part, partClaimedPassed, partClaimedFailed := trimSubAgentClaimedCommandTail(part)
		if !isSubAgentVerificationCommand(part) {
			continue
		}
		lineClaimsPassed = lineClaimsPassed || partClaimedPassed
		lineClaimsFailed = lineClaimsFailed || partClaimedFailed
		commands = append(commands, subAgentClaimedVerificationCommand{
			Command:       part,
			ClaimedPassed: partClaimedPassed,
			ClaimedFailed: partClaimedFailed,
		})
	}
	if len(commands) > 0 && (lineClaimsPassed || lineClaimsFailed) {
		for i := range commands {
			if !commands[i].ClaimedPassed && !commands[i].ClaimedFailed {
				commands[i].ClaimedPassed = lineClaimsPassed
				commands[i].ClaimedFailed = lineClaimsFailed
			}
		}
	}
	return commands
}

func subAgentClaimedVerificationCandidateHasMultipleVerificationSegments(candidate string) bool {
	verificationSegments := 0
	for _, segment := range shellCommandSegments(candidate) {
		if isSubAgentVerificationCommandSegment(segment) {
			verificationSegments++
			if verificationSegments > 1 {
				return true
			}
		}
	}
	return false
}

func trimSubAgentClaimedCompoundCommandTail(candidate string) (string, bool, bool) {
	candidate = strings.TrimSpace(candidate)
	claimedPassed := false
	claimedFailed := false
	for _, sep := range []string{"。", "，", ",", " - ", " — ", " -> ", " => "} {
		if idx := strings.Index(candidate, sep); idx >= 0 {
			tail := candidate[idx+len(sep):]
			if subAgentClaimTailClaimsPassed(tail) {
				claimedPassed = true
			}
			if subAgentClaimTailClaimsFailed(tail) {
				claimedFailed = true
			}
			candidate = candidate[:idx]
		}
	}
	return trimSubAgentClaimedCommandOutcomeSuffix(candidate, claimedPassed, claimedFailed)
}

func subAgentVerificationLineCommandCandidate(line string) (string, bool, bool, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return "", false, false, false
	}
	line = strings.TrimLeft(line, "-*0123456789.）) \t")
	lower := strings.ToLower(line)
	prefixes := []string{
		"verification:", "verification：",
		"verification command:", "verification command：",
		"verified with:", "verified with：",
		"validated with:", "validated with：",
		"tests:", "tests：",
		"test command:", "test command：",
		"check command:", "check command：",
		"ran:", "ran：",
		"run:", "run：",
		"验证:", "验证：",
		"验证命令:", "验证命令：",
		"测试:", "测试：",
		"测试命令:", "测试命令：",
		"检查:", "检查：",
		"检查命令:", "检查命令：",
		"已运行:", "已运行：",
		"运行:", "运行：",
	}
	for _, prefix := range prefixes {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		candidate := strings.TrimSpace(line[len(prefix):])
		candidate = strings.ReplaceAll(strings.Trim(candidate, "` "), "`", "")
		return candidate, false, false, candidate != ""
	}
	return "", false, false, false
}

func splitSubAgentVerificationCommandCandidates(candidate string) []string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return nil
	}
	parts := []string{candidate}
	for _, sep := range []string{"；", ";", " and ", " && "} {
		parts = splitSubAgentVerificationCommandCandidateParts(parts, sep)
	}
	parts = splitSubAgentVerificationCommandCandidatePartsOnComma(parts)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(strings.Trim(part, "` "))
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func splitSubAgentVerificationCommandCandidateParts(parts []string, sep string) []string {
	if len(parts) == 0 || sep == "" {
		return parts
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		out = append(out, strings.Split(part, sep)...)
	}
	return out
}

func splitSubAgentVerificationCommandCandidatePartsOnComma(parts []string) []string {
	if len(parts) == 0 {
		return parts
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		commaParts := strings.Split(part, ",")
		if len(commaParts) == 1 {
			out = append(out, part)
			continue
		}
		allVerification := true
		for _, commaPart := range commaParts {
			candidate, _, _ := trimSubAgentClaimedCommandTail(commaPart)
			if !isSubAgentVerificationCommand(candidate) {
				allVerification = false
				break
			}
		}
		if allVerification {
			out = append(out, commaParts...)
		} else {
			out = append(out, part)
		}
	}
	return out
}

func trimSubAgentClaimedCommandTail(candidate string) (string, bool, bool) {
	claimedPassed := false
	claimedFailed := false
	for _, sep := range []string{"；", ";", "。", "，", ",", " - ", " — ", " -> ", " => "} {
		if idx := strings.Index(candidate, sep); idx >= 0 {
			tail := candidate[idx+len(sep):]
			if subAgentClaimTailClaimsPassed(tail) {
				claimedPassed = true
			}
			if subAgentClaimTailClaimsFailed(tail) {
				claimedFailed = true
			}
			candidate = candidate[:idx]
		}
	}
	return trimSubAgentClaimedCommandOutcomeSuffix(candidate, claimedPassed, claimedFailed)
}

func trimSubAgentClaimedCommandOutcomeSuffix(candidate string, claimedPassed, claimedFailed bool) (string, bool, bool) {
	candidate = strings.TrimSpace(candidate)
	lower := strings.ToLower(candidate)
	for _, suffix := range []string{
		" all tests passed", " all checks passed", " green", " clean",
		" all tests passed.", " all checks passed.", " green.", " clean.",
		" completed successfully", " completed successfully.",
		" returned exit code 0", " returned exit code 0.",
		" exit code 0", " exit code 0.",
		" exit 0", " exit 0.",
		" passed", " succeeded", " successful", " ok",
		" passed.", " succeeded.", " successful.", " ok.",
		" pass", " passes",
		" pass.", " passes.",
		" (passed)", " (succeeded)", " (ok)",
		" [passed]", " [succeeded]", " [ok]",
		"（通过）", "（成功）", " 全部通过", " 已通过", " 执行成功",
		" 全部通过。", " 已通过。", " 执行成功。",
	} {
		if strings.HasSuffix(lower, suffix) {
			return strings.TrimSpace(candidate[:len(candidate)-len(suffix)]), true, claimedFailed
		}
	}
	for _, suffix := range []string{
		" failed", " failing", " errored",
		" failed.", " failing.", " errored.",
		" (failed)", " (failing)", " (errored)",
		" [failed]", " [failing]", " [errored]",
		"（失败）", "（未通过）",
	} {
		if strings.HasSuffix(lower, suffix) {
			return strings.TrimSpace(candidate[:len(candidate)-len(suffix)]), claimedPassed, true
		}
	}
	candidate = strings.TrimSpace(strings.TrimRight(candidate, ".。"))
	return candidate, claimedPassed, claimedFailed
}

func subAgentInlineVerificationClaimedPassed(parts []string, commandPartIndex int) bool {
	if commandPartIndex+1 >= len(parts) {
		return false
	}
	return subAgentClaimTailClaimsPassed(parts[commandPartIndex+1])
}

func subAgentInlineVerificationClaimedFailed(parts []string, commandPartIndex int) bool {
	if commandPartIndex+1 >= len(parts) {
		return false
	}
	return subAgentClaimTailClaimsFailed(parts[commandPartIndex+1])
}

func subAgentClaimTailClaimsPassed(tail string) bool {
	return subAgentClaimTailHasOutcome(tail, []string{
		"passed", "pass", "passes",
		"succeeded", "successful", "completed successfully",
		"ok", "green", "clean",
		"exit 0", "exit code 0", "returned exit code 0",
		"all tests passed", "all checks passed",
		"通过", "已通过", "全部通过", "成功", "执行成功",
	})
}

func subAgentClaimTailClaimsFailed(tail string) bool {
	return subAgentClaimTailHasOutcome(tail, []string{"failed", "failing", "errored", "failure", "失败", "未通过"})
}

func subAgentClaimTailHasOutcome(tail string, prefixes []string) bool {
	tail = strings.TrimLeft(tail, " \t:：;；,，.-—>()[]（）【】")
	if idx := strings.IndexByte(tail, '\n'); idx >= 0 {
		tail = tail[:idx]
	}
	tail = strings.TrimSpace(tail)
	tail = strings.Trim(tail, "。.,，；;:：!！()[]（）【】")
	lower := strings.ToLower(tail)
	for _, prefix := range prefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func uniqueSubAgentClaimedVerificationCommands(items []subAgentClaimedVerificationCommand) []subAgentClaimedVerificationCommand {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]int, len(items))
	out := make([]subAgentClaimedVerificationCommand, 0, len(items))
	for _, item := range items {
		item.Command = strings.TrimSpace(item.Command)
		if item.Command == "" {
			continue
		}
		key := normalizeSubAgentCommandForEvidence(item.Command)
		if idx, ok := seen[key]; ok {
			out[idx].ClaimedPassed = out[idx].ClaimedPassed || item.ClaimedPassed
			out[idx].ClaimedFailed = out[idx].ClaimedFailed || item.ClaimedFailed
			continue
		}
		seen[key] = len(out)
		out = append(out, item)
	}
	return out
}

func compactSubAgentClaimedCommandList(commands []string, maxItems int) string {
	if len(commands) == 0 {
		return ""
	}
	if maxItems <= 0 || maxItems > len(commands) {
		maxItems = len(commands)
	}
	parts := make([]string, 0, maxItems+1)
	for _, command := range commands[:maxItems] {
		text := compactSubAgentCommandText(command)
		if text == "" {
			text = "<empty command>"
		}
		parts = append(parts, "`"+escapeSubAgentInlineCode(text)+"`")
	}
	if remaining := len(commands) - maxItems; remaining > 0 {
		parts = append(parts, fmt.Sprintf("还有 %d 条未展开", remaining))
	}
	return strings.Join(parts, ", ")
}

func normalizeSubAgentCommandForEvidence(command string) string {
	fields := shellCommandFields(strings.TrimSpace(command))
	return normalizeSubAgentCommandFieldsForEvidence(fields)
}

func normalizeSubAgentCommandForFailureResolution(command string) string {
	command = strings.TrimSpace(command)
	segments := shellCommandSegments(command)
	for i, segment := range segments {
		if len(segments) > 1 && !subAgentPriorSegmentsAreShellWrappers(segments, i) {
			continue
		}
		stripped := stripVerificationCommandPrefixes(segment)
		if len(stripped) == 0 || !isSubAgentVerificationCommandSegment(stripped) {
			continue
		}
		if fields := normalizeSubAgentCommandFieldsForEvidence(stripped); fields != "" {
			return fields
		}
	}
	fields := shellCommandFields(command)
	return normalizeSubAgentCommandFieldsForEvidence(fields)
}

func subAgentPriorSegmentsAreShellWrappers(segments [][]string, index int) bool {
	if index <= 0 {
		return true
	}
	for _, segment := range segments[:index] {
		if !subAgentSegmentIsShellWrapperPrefix(segment) && !subAgentSegmentIsDirectoryChangePrefix(segment) {
			return false
		}
	}
	return true
}

func subAgentSegmentIsDirectoryChangePrefix(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	return commandNameBase(segment[0]) == "cd"
}

func subAgentSegmentIsShellWrapperPrefix(segment []string) bool {
	if len(segment) == 0 {
		return true
	}
	if !isShellWrapperCommand(commandNameBase(segment[0])) {
		return false
	}
	for _, arg := range segment[1:] {
		arg = strings.ToLower(normalizeShellCommandToken(arg))
		if arg == "" {
			continue
		}
		if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "/") {
			continue
		}
		return false
	}
	return true
}

func normalizeSubAgentCommandFieldsForEvidence(fields []string) string {
	if len(fields) == 0 {
		return ""
	}
	normalized := make([]string, 0, len(fields))
	commandPosition := true
	for _, field := range fields {
		field = normalizeShellCommandToken(field)
		if field == "" {
			continue
		}
		if field == "&" && commandPosition {
			continue
		}
		if isShellCommandBoundary(field) {
			normalized = append(normalized, field)
			commandPosition = true
			continue
		}
		field = normalizeShellExecutableToken(field)
		if commandPosition {
			field = commandNameBase(field)
			commandPosition = false
		}
		if field != "" {
			normalized = append(normalized, field)
		}
	}
	return strings.ToLower(strings.Join(normalized, " "))
}

func subAgentSummaryMentionsAcceptanceVerification(summary string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return false
	}
	lower := strings.ToLower(summary)
	hasAcceptance := strings.Contains(lower, "acceptance") || strings.Contains(lower, "criteria") || strings.Contains(summary, "验收") || strings.Contains(summary, "标准")
	hasVerification := strings.Contains(lower, "verif") || strings.Contains(lower, "test") || strings.Contains(lower, "check") || strings.Contains(summary, "验证") || strings.Contains(summary, "检查") || strings.Contains(summary, "测试")
	return hasAcceptance && hasVerification
}

func subAgentSummaryReferencesAcceptanceCriterion(summary string, criteria []string) bool {
	summary = strings.TrimSpace(summary)
	if summary == "" || len(criteria) == 0 {
		return false
	}
	lowerSummary := strings.ToLower(summary)
	for i, criterion := range criteria {
		if strings.TrimSpace(criterion) == "" {
			continue
		}
		if !subAgentSummaryReferencesOneAcceptanceCriterion(lowerSummary, criterion, i+1) {
			return false
		}
	}
	return true
}

func subAgentSummaryReferencesOneAcceptanceCriterion(lowerSummary, criterion string, index int) bool {
	if subAgentSummaryReferencesAcceptanceIndex(lowerSummary, index) {
		return true
	}
	tokens := subAgentAcceptanceCriterionTokens(criterion)
	if len(tokens) == 0 {
		return false
	}
	matches := 0
	for _, token := range tokens {
		if subAgentSummaryContainsAcceptanceToken(lowerSummary, token) {
			matches++
		}
	}
	needed := 2
	if len(tokens) < needed {
		needed = len(tokens)
	}
	return matches >= needed
}

func subAgentSummaryContainsAcceptanceToken(lowerSummary, token string) bool {
	lowerSummary = strings.ToLower(strings.TrimSpace(lowerSummary))
	token = strings.ToLower(strings.TrimSpace(token))
	if lowerSummary == "" || token == "" {
		return false
	}
	if !subAgentAcceptanceTokenNeedsBoundary(token) {
		return strings.Contains(lowerSummary, token)
	}
	start := 0
	for {
		idx := strings.Index(lowerSummary[start:], token)
		if idx < 0 {
			return false
		}
		absolute := start + idx
		if subAgentSummaryPhraseHasBoundary(lowerSummary, token, absolute) {
			return true
		}
		start = absolute + len(token)
		if start >= len(lowerSummary) {
			return false
		}
	}
}

func subAgentAcceptanceTokenNeedsBoundary(token string) bool {
	for _, r := range token {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func subAgentSummaryReferencesAcceptanceIndex(lowerSummary string, index int) bool {
	if index <= 0 {
		return false
	}
	idx := fmt.Sprint(index)
	chineseIdx := subAgentChineseIndex(index)
	markers := []string{
		"ac" + idx, "ac " + idx, "ac-" + idx, "ac#" + idx, "ac #" + idx,
		"criterion " + idx, "criterion #" + idx, "criteria " + idx, "criteria #" + idx,
		"acceptance " + idx, "acceptance #" + idx, "acceptance criterion " + idx, "acceptance criterion #" + idx,
		"标准" + idx, "标准 " + idx, "标准第" + idx, "标准第 " + idx, "标准第" + idx + "条", "标准第 " + idx + " 条",
		"验收" + idx, "验收 " + idx, "验收第" + idx, "验收第 " + idx, "验收第" + idx + "条", "验收第 " + idx + " 条",
		"第" + idx + "条", "第 " + idx + " 条",
		"(" + idx + ")", "（" + idx + "）", "#" + idx,
	}
	if chineseIdx != "" {
		markers = append(markers,
			"标准"+chineseIdx, "标准第"+chineseIdx, "标准第"+chineseIdx+"条",
			"验收"+chineseIdx, "验收第"+chineseIdx, "验收第"+chineseIdx+"条",
			"第"+chineseIdx+"条",
			"("+chineseIdx+")", "（"+chineseIdx+"）",
		)
	}
	for _, marker := range markers {
		if subAgentSummaryContainsAcceptanceIndexMarker(lowerSummary, marker) {
			return true
		}
	}
	return false
}

func subAgentSummaryContainsAcceptanceIndexMarker(lowerSummary, marker string) bool {
	lowerSummary = strings.ToLower(strings.TrimSpace(lowerSummary))
	marker = strings.ToLower(strings.TrimSpace(marker))
	if lowerSummary == "" || marker == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(lowerSummary[start:], marker)
		if idx < 0 {
			return false
		}
		absolute := start + idx
		after := absolute + len(marker)
		if (absolute == 0 || !isASCIIAlphaNumeric(lowerSummary[absolute-1])) &&
			(after >= len(lowerSummary) || !isASCIIAlphaNumeric(lowerSummary[after])) {
			return true
		}
		start = after
		if start >= len(lowerSummary) {
			return false
		}
	}
}

func subAgentChineseIndex(index int) string {
	switch index {
	case 1:
		return "一"
	case 2:
		return "二"
	case 3:
		return "三"
	case 4:
		return "四"
	case 5:
		return "五"
	case 6:
		return "六"
	case 7:
		return "七"
	case 8:
		return "八"
	case 9:
		return "九"
	case 10:
		return "十"
	default:
		return ""
	}
}

func subAgentAcceptanceCriterionTokens(criterion string) []string {
	criterion = strings.ToLower(strings.TrimSpace(criterion))
	if criterion == "" {
		return nil
	}
	parts := strings.FieldsFunc(criterion, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	var tokens []string
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || isSubAgentAcceptanceCriterionStopWord(part) {
			continue
		}
		if len([]rune(part)) < 2 && !subAgentTokenHasDigit(part) {
			continue
		}
		tokens = append(tokens, part)
	}
	return uniqueSubAgentStrings(tokens)
}

func isSubAgentAcceptanceCriterionStopWord(token string) bool {
	switch token {
	case "a", "an", "the", "and", "or", "to", "for", "of", "in", "on", "with", "by", "is", "are", "be", "can", "should", "must", "will", "when", "then", "that", "this", "it", "its":
		return true
	default:
		return false
	}
}

func subAgentTokenHasDigit(token string) bool {
	for _, r := range token {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func filterPostEditSubAgentDynamicTools(tools []CodingSubAgentDynamicToolResult, lastEditSeq uint64) []CodingSubAgentDynamicToolResult {
	if lastEditSeq == 0 || len(tools) == 0 {
		return tools
	}
	filtered := make([]CodingSubAgentDynamicToolResult, 0, len(tools))
	for _, tool := range tools {
		if tool.seq == 0 || tool.seq >= lastEditSeq {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

func failedSubAgentDynamicTools(tools []CodingSubAgentDynamicToolResult) []CodingSubAgentDynamicToolResult {
	if len(tools) == 0 {
		return nil
	}
	failed := make([]CodingSubAgentDynamicToolResult, 0, len(tools))
	for _, tool := range tools {
		if !tool.Succeeded {
			failed = append(failed, tool)
		}
	}
	return failed
}

func unresolvedFailedSubAgentDynamicTools(tools []CodingSubAgentDynamicToolResult) []CodingSubAgentDynamicToolResult {
	if len(tools) == 0 {
		return nil
	}
	laterSucceeded := make(map[string]bool, len(tools))
	unresolvedReversed := make([]CodingSubAgentDynamicToolResult, 0)
	for i := len(tools) - 1; i >= 0; i-- {
		tool := tools[i]
		if subAgentDynamicToolIsSoftFailure(tool) {
			continue
		}
		key := normalizeSubAgentDynamicToolForEvidence(tool)
		if key == "" {
			if !tool.Succeeded {
				unresolvedReversed = append(unresolvedReversed, tool)
			}
			continue
		}
		if tool.Succeeded && !subAgentDynamicToolSuccessLooksEmpty(tool) {
			laterSucceeded[key] = true
			continue
		}
		if !laterSucceeded[key] {
			unresolvedReversed = append(unresolvedReversed, tool)
		}
	}
	unresolved := make([]CodingSubAgentDynamicToolResult, len(unresolvedReversed))
	for i := range unresolvedReversed {
		unresolved[len(unresolvedReversed)-1-i] = unresolvedReversed[i]
	}
	return unresolved
}

// Knowledge search and code_search are optional read-only lookups. An
// unavailable knowledge backend, or a code_search path the caller should omit
// and search again, does not invalidate edits that have their own exploration,
// verification, and diff evidence. A later successful lookup is not recorded
// on this list, so the failure cannot be cleared by retrying. MCP and skill
// failures remain hard because they may be the requested operation. A
// code_search path outside the project is recorded separately as a scope
// guardrail.
func subAgentDynamicToolIsSoftFailure(tool CodingSubAgentDynamicToolResult) bool {
	return !tool.Succeeded && (subAgentDynamicToolIsKnowledgeSearch(tool) || subAgentDynamicToolIsCodeSearch(tool))
}

func subAgentDynamicToolIsCodeSearch(tool CodingSubAgentDynamicToolResult) bool {
	return strings.EqualFold(strings.TrimSpace(tool.Tool), codeSearchToolName)
}

func normalizeSubAgentDynamicToolForEvidence(tool CodingSubAgentDynamicToolResult) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(tool.Tool+" "+tool.Name)), " "))
}

func subAgentDynamicToolSuccessLooksEmpty(tool CodingSubAgentDynamicToolResult) bool {
	return tool.Succeeded && subAgentDynamicToolInspectionOutputLooksEmpty(tool)
}

func summarizeFailedSubAgentDynamicToolWarning(tools []CodingSubAgentDynamicToolResult) string {
	if len(tools) == 0 {
		return "0 dynamic tool(s) failed"
	}
	detail := compactFailedSubAgentDynamicToolResults(tools)
	if len(tools) == 1 {
		return fmt.Sprintf("1 dynamic tool failed: %s", detail)
	}
	return fmt.Sprintf("%d dynamic tools failed: %s", len(tools), detail)
}

func compactFailedSubAgentDynamicToolResults(tools []CodingSubAgentDynamicToolResult) string {
	if len(tools) == 0 {
		return ""
	}
	tools = dedupeSubAgentDynamicToolFailuresForSummary(tools)
	limit := codingSubAgentFailedVerificationSummaryMax
	if len(tools) < limit {
		limit = len(tools)
	}
	selected := selectSubAgentDynamicToolFailuresForSummary(tools, limit)
	parts := make([]string, 0, limit+1)
	for _, tool := range selected {
		label := strings.TrimSpace(tool.Tool)
		if strings.TrimSpace(tool.Name) != "" {
			label += " " + strings.TrimSpace(tool.Name)
		}
		summary := commandResultDiagnosticLine(tool.Summary)
		if summary != "" {
			label += " -> " + summary
		}
		parts = append(parts, truncateRunesForSubAgent(label, codingSubAgentCommandTextMaxRunes))
	}
	if remaining := len(tools) - len(selected); remaining > 0 {
		parts = append(parts, fmt.Sprintf("... %d more", remaining))
	}
	return strings.Join(parts, "; ")
}

func dedupeSubAgentDynamicToolFailuresForSummary(tools []CodingSubAgentDynamicToolResult) []CodingSubAgentDynamicToolResult {
	if len(tools) < 2 {
		return tools
	}
	latestByKey := make(map[string]int, len(tools))
	for i, tool := range tools {
		latestByKey[subAgentDynamicToolFailureSummaryDedupeKey(tool, i)] = i
	}
	out := make([]CodingSubAgentDynamicToolResult, 0, len(latestByKey))
	for i, tool := range tools {
		key := subAgentDynamicToolFailureSummaryDedupeKey(tool, i)
		if latestByKey[key] == i {
			out = append(out, tool)
		}
	}
	return out
}

func subAgentDynamicToolFailureSummaryDedupeKey(tool CodingSubAgentDynamicToolResult, index int) string {
	target := normalizeSubAgentDynamicToolForEvidence(tool)
	if target == "" {
		target = strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(tool.Tool)), " "))
	}
	diagnostic := strings.ToLower(strings.Join(strings.Fields(commandResultDiagnosticLine(tool.Summary)), " "))
	if diagnostic == "" {
		diagnostic = strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(tool.Summary)), " "))
	}
	if target == "" && diagnostic == "" {
		return fmt.Sprintf("idx:%d", index)
	}
	return target + "\x00" + diagnostic
}

func selectSubAgentDynamicToolFailuresForSummary(tools []CodingSubAgentDynamicToolResult, limit int) []CodingSubAgentDynamicToolResult {
	if limit <= 0 || len(tools) == 0 {
		return nil
	}
	if len(tools) <= limit {
		out := make([]CodingSubAgentDynamicToolResult, len(tools))
		copy(out, tools)
		return out
	}
	selected := make(map[int]bool, limit)
	for i := len(tools) - 1; i >= 0 && len(selected) < limit; i-- {
		if isActionableCommandDiagnosticLine(commandResultDiagnosticLine(tools[i].Summary)) {
			selected[i] = true
		}
	}
	for i := len(tools) - 1; i >= 0 && len(selected) < limit; i-- {
		selected[i] = true
	}
	indices := make([]int, 0, len(selected))
	for i := range selected {
		indices = append(indices, i)
	}
	sort.Ints(indices)
	out := make([]CodingSubAgentDynamicToolResult, 0, len(indices))
	for _, i := range indices {
		out = append(out, tools[i])
	}
	return out
}

func filterPostEditSubAgentCommands(commands []CodingSubAgentCommandResult, lastEditSeq uint64) []CodingSubAgentCommandResult {
	if lastEditSeq == 0 || len(commands) == 0 {
		return commands
	}
	filtered := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, cmd := range commands {
		if cmd.seq == 0 || cmd.seq >= lastEditSeq {
			filtered = append(filtered, cmd)
		}
	}
	return filtered
}
func filterGuardrailBlockedSubAgentCommands(commands []CodingSubAgentCommandResult, guardrails []CodingSubAgentGuardrailViolation) []CodingSubAgentCommandResult {
	if len(commands) == 0 || len(guardrails) == 0 {
		return commands
	}
	blocked := make(map[string]bool, len(guardrails))
	for _, violation := range guardrails {
		key := subAgentGuardrailBlockedCommandKey(violation.Command)
		if key != "" {
			blocked[key] = true
		}
	}
	if len(blocked) == 0 {
		return commands
	}
	filtered := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, command := range commands {
		if !blocked[subAgentGuardrailBlockedCommandKey(command.Command)] {
			filtered = append(filtered, command)
		}
	}
	return filtered
}

func unresolvedSubAgentGuardrailViolations(guardrails []CodingSubAgentGuardrailViolation, commands []CodingSubAgentCommandResult) []CodingSubAgentGuardrailViolation {
	if len(guardrails) == 0 {
		return nil
	}
	unresolved := make([]CodingSubAgentGuardrailViolation, 0, len(guardrails))
	for _, violation := range guardrails {
		if subAgentGuardrailViolationResolvedByCommandSuccess(violation, commands) {
			continue
		}
		unresolved = append(unresolved, violation)
	}
	return unresolved
}

func subAgentGuardrailViolationResolvedByCommandSuccess(violation CodingSubAgentGuardrailViolation, commands []CodingSubAgentCommandResult) bool {
	if len(commands) == 0 || !subAgentGuardrailViolationCanBeResolvedByCommandSuccess(violation) {
		return false
	}
	key := normalizeSubAgentCommandForFailureResolution(violation.Command)
	for _, command := range commands {
		if !command.Succeeded || subAgentCommandSuccessLooksEmpty(command) || !subAgentCommandHappenedAfterGuardrail(command, violation) {
			continue
		}
		commandKey := normalizeSubAgentCommandForFailureResolution(command.Command)
		if key != "" && commandKey == key {
			return true
		}
		if subAgentGuardrailViolationCanBeResolvedByLaterVerification(violation) && isSubAgentVerificationCommand(command.Command) {
			return true
		}
	}
	return false
}

func subAgentCommandHappenedAfterGuardrail(command CodingSubAgentCommandResult, violation CodingSubAgentGuardrailViolation) bool {
	return command.seq == 0 || violation.seq == 0 || command.seq > violation.seq
}

func subAgentGuardrailViolationCanBeResolvedByCommandSuccess(violation CodingSubAgentGuardrailViolation) bool {
	if violation.Category != codingSubAgentGuardrailCategoryCommand {
		return false
	}
	summary := strings.ToLower(violation.Summary)
	return strings.Contains(summary, "powershell command compatibility") ||
		strings.Contains(summary, "bash-only syntax") ||
		strings.Contains(summary, "powershell exception") ||
		strings.Contains(summary, "about_execution_policies") ||
		strings.Contains(summary, "running scripts is disabled") ||
		strings.Contains(summary, "无法加载文件") ||
		strings.Contains(summary, "禁止运行脚本")
}

func subAgentGuardrailViolationCanBeResolvedByLaterVerification(violation CodingSubAgentGuardrailViolation) bool {
	summary := strings.ToLower(violation.Summary)
	return strings.Contains(summary, "powershell exception") ||
		strings.Contains(summary, "about_execution_policies") ||
		strings.Contains(summary, "running scripts is disabled") ||
		strings.Contains(summary, "无法加载文件") ||
		strings.Contains(summary, "禁止运行脚本")
}

func subAgentGuardrailBlockedCommandKey(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	if key := normalizeSubAgentCommandForFailureResolution(command); key != "" {
		return key
	}
	return command
}

func failedSubAgentCommands(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	failed := make([]CodingSubAgentCommandResult, 0)
	for _, cmd := range commands {
		if !cmd.Succeeded {
			failed = append(failed, cmd)
		}
	}
	return failed
}

// filterSoftFailures drops soft non-git diff and soft missing-path probes from
// a failed-command list so they never block quality status.
func filterSoftFailures(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return commands
	}
	filtered := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, cmd := range commands {
		if subAgentCommandIsSoftFailure(cmd) {
			continue
		}
		filtered = append(filtered, cmd)
	}
	return filtered
}

// filterSoftNonGitDiffSelfCheckFailures is kept for older call sites / tests.
func filterSoftNonGitDiffSelfCheckFailures(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	return filterSoftFailures(commands)
}

func countSoftNonGitDiffSelfCheckFailures(commands []CodingSubAgentCommandResult) int {
	count := 0
	for _, cmd := range commands {
		if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(cmd) {
			count++
		}
	}
	return count
}

func countSoftInspectionProbeFailures(commands []CodingSubAgentCommandResult) int {
	count := 0
	for _, cmd := range commands {
		if subAgentCommandIsSoftInspectionProbeFailure(cmd) {
			count++
		}
	}
	return count
}

func subAgentCommandIsSoftNonGitDiffSelfCheckFailure(cmd CodingSubAgentCommandResult) bool {
	if cmd.Succeeded || !isSubAgentDiffSelfCheckCommand(cmd.Command) {
		return false
	}
	// Policy rejections are soft for unresolved-command accounting, but they are
	// not evidence that the remote tree is non-git.
	if subAgentCommandIsSoftSilencedGitSelfCheckRejection(cmd) {
		return false
	}
	text := strings.TrimSpace(cmd.Command + "\n" + cmd.Summary)
	if subAgentGitDiffUnavailableBecauseNonGit(text) {
		return true
	}
	// Agents often redirect stderr (2>/dev/null) on git self-checks, so the
	// "not a git repository" marker is lost and only EXIT: 128 / SSH wrapper
	// noise remains. Treat that as a soft non-git skip so it does not hard-fail
	// an otherwise successful compile/run step.
	return subAgentDiffSelfCheckLooksLikeSilencedNonGitFailure(cmd)
}

// subAgentCommandIsSoftSilencedGitSelfCheckRejection reports policy blocks that
// told the agent to re-run git status/diff without /dev/null. These must not
// remain as unresolved hard failures after a correct unsilenced retry.
func subAgentCommandIsSoftSilencedGitSelfCheckRejection(cmd CodingSubAgentCommandResult) bool {
	if cmd.Succeeded || !isSubAgentDiffSelfCheckCommand(cmd.Command) {
		return false
	}
	text := strings.ToLower(cmd.Summary)
	return strings.Contains(text, "拒绝执行被重定向静默") ||
		strings.Contains(text, "被重定向静默的 git 自检") ||
		(strings.Contains(text, "2>/dev/null") && strings.Contains(text, "保留 fatal"))
}

func subAgentCommandIsSoftFailure(cmd CodingSubAgentCommandResult) bool {
	return subAgentCommandIsSoftNonGitDiffSelfCheckFailure(cmd) ||
		subAgentCommandIsSoftInspectionProbeFailure(cmd) ||
		subAgentCommandIsSoftSilencedGitSelfCheckRejection(cmd) ||
		subAgentWindowsMSVCQuotingSoftFailure(cmd)
}

// subAgentWindowsMSVCQuotingSoftFailure is a PowerShell-eaten vcvars path,
// not a missing compiler or a failed compile. Later g++/cl success is the
// real verification; this line must not keep the task failed.
func subAgentWindowsMSVCQuotingSoftFailure(cmd CodingSubAgentCommandResult) bool {
	if cmd.Succeeded || !isWindowsMSVCShellRecipe(cmd.Command) {
		return false
	}
	if subAgentDiagnosticProbeFailureResultLooksHard(cmd.Summary) {
		return false
	}
	return subAgentSummaryLooksLikeCommandNotFound(cmd.Summary)
}

// applyGateOffTerminalCommandOutcome leaves a completed turn untouched while
// the coding quality gate is disabled, matching the remote coding subagent
// path (`remote_coding_subagent.go`). All post-run command/summary audit
// heuristics (unresolved failed commands, convergence checks, and claimed
// verification matching) belong strictly to the opt-in quality gate so they
// cannot false-fail completed tasks or block downstream steps.
func applyGateOffTerminalCommandOutcome(status TaskExecStatus, errMsg, _ string, _ []CodingSubAgentCommandResult, _ uint64) (TaskExecStatus, string) {
	return status, errMsg
}

// applyUnresolvedCommandFailureWhenGateOff keeps a subagent from reporting
// passed when the coding quality gate is disabled and the session ended on an
// unconverged non-soft command failure. Once a later non-masked substantive
// command succeeds after the last unresolved failure, the session is treated
// as converged so intermediate exploratory/syntax/prototype failures do not
// fail an otherwise completed task.
func applyUnresolvedCommandFailureWhenGateOff(status TaskExecStatus, errMsg string, commands []CodingSubAgentCommandResult) (TaskExecStatus, string) {
	if status != TaskExecPassed {
		return status, errMsg
	}
	unresolved := dropInspectOnlyInventoryFailures(unresolvedFailedSubAgentCommands(commands))
	if len(unresolved) == 0 {
		return status, errMsg
	}
	if subAgentCommandsConvergedAfterLastFailure(commands, unresolved[len(unresolved)-1]) {
		return status, errMsg
	}
	if strings.TrimSpace(errMsg) == "" {
		errMsg = formatUnresolvedSubAgentCommandsError(unresolved)
	}
	return TaskExecFailed, errMsg
}

func subAgentCommandsConvergedAfterLastFailure(commands []CodingSubAgentCommandResult, lastFailure CodingSubAgentCommandResult) bool {
	failIdx := -1
	for i := len(commands) - 1; i >= 0; i-- {
		c := commands[i]
		if c.Succeeded {
			continue
		}
		if lastFailure.seq > 0 && c.seq == lastFailure.seq {
			failIdx = i
			break
		}
		if lastFailure.seq == 0 && c.Command == lastFailure.Command && c.WorkingDir == lastFailure.WorkingDir && c.Summary == lastFailure.Summary {
			failIdx = i
			break
		}
	}
	if failIdx < 0 || failIdx >= len(commands)-1 {
		return false
	}
	for _, later := range commands[failIdx+1:] {
		if !later.Succeeded || later.ExpectNonZero || subAgentCommandSuccessLooksEmpty(later) {
			continue
		}
		segments := subAgentCommandGuaranteedSucceededSegments(later.Command)
		for _, seg := range segments {
			if !subAgentSegmentIsHousekeepingOrInspection(seg) {
				return true
			}
		}
	}
	return false
}

func subAgentSegmentIsHousekeepingOrInspection(segment []string) bool {
	if len(segment) == 0 ||
		subAgentSegmentIsShellWrapperPrefix(segment) ||
		subAgentSegmentIsDirectoryChangePrefix(segment) ||
		subAgentSegmentIsPowerShellDisplayCmdlet(segment) ||
		subAgentSegmentIsPowerShellExitCodeLiteral(segment) {
		return true
	}
	stripped := stripVerificationCommandPrefixes(segment)
	for len(stripped) > 0 && normalizeShellCommandToken(stripped[0]) == "&" {
		stripped = stripped[1:]
	}
	if len(stripped) == 0 {
		return true
	}
	cmd := strings.ToLower(commandNameBase(stripped[0]))
	switch cmd {
	case "echo", "printf", "true", "false", "write-output", "write-host",
		"ls", "dir", "pwd", "stat", "file", "cat", "head", "tail", "wc",
		"find", "rg", "grep", "findstr", "which", "where", "where.exe",
		"get-childitem", "get-content", "get-item", "select-string", "test-path", "type",
		"rm", "del", "erase", "rmdir", "remove-item":
		return true
	case "git":
		switch gitCommandSubcommand(stripped[1:]) {
		case "status", "diff", "log", "show", "rev-parse", "branch":
			return true
		}
	}
	// Bare PowerShell string literals (e.g. "=== done" or "all done") are display-only.
	if len(stripped) == 1 && !strings.ContainsAny(stripped[0], `/\.`) {
		raw := strings.Trim(strings.TrimSpace(stripped[0]), `"'`)
		if strings.HasPrefix(raw, "===") || strings.HasPrefix(raw, "---") || strings.ContainsAny(raw, " \t") {
			return true
		}
	}
	return false
}

func formatUnresolvedSubAgentCommandsError(unresolved []CodingSubAgentCommandResult) string {
	last := unresolved[len(unresolved)-1]
	cmd := strings.TrimSpace(last.Command)
	if cmd == "" {
		cmd = "bash"
	}
	var msg string
	if len(unresolved) == 1 {
		msg = fmt.Sprintf("unresolved failed command: %s", truncateRunesForSubAgent(cmd, 160))
	} else {
		msg = fmt.Sprintf("%d unresolved failed commands (last: %s)", len(unresolved), truncateRunesForSubAgent(cmd, 160))
	}
	if summary := strings.TrimSpace(last.Summary); summary != "" {
		msg = fmt.Sprintf("%s (%s)", msg, truncateRunesForSubAgent(summary, 200))
	}
	return msg
}

func unresolvedFailedSubAgentCommands(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	hasAnySucceededCommand := false
	for _, cmd := range commands {
		if cmd.Succeeded && !cmd.ExpectNonZero && !subAgentCommandSuccessLooksEmpty(cmd) {
			hasAnySucceededCommand = true
			break
		}
	}
	laterSucceeded := make(map[string]bool, len(commands))
	laterVerificationSucceeded := false
	unresolvedReversed := make([]CodingSubAgentCommandResult, 0)
	for i := len(commands) - 1; i >= 0; i-- {
		cmd := commands[i]
		key := subAgentCommandFailureResolutionKey(cmd)
		if key == "" {
			if !cmd.Succeeded && !subAgentCommandIsSoftFailure(cmd) &&
				!(hasAnySucceededCommand && subAgentCommandIsIntentionalNegativeTestFailure(cmd)) &&
				!(laterVerificationSucceeded && subAgentCommandFailureCanBeResolvedByLaterVerification(cmd)) {
				unresolvedReversed = append(unresolvedReversed, cmd)
			}
			continue
		}
		if cmd.Succeeded && !subAgentCommandSuccessLooksEmpty(cmd) {
			if !cmd.ExpectNonZero {
				recordSubAgentCommandSuccessResolutionKeys(laterSucceeded, cmd)
				if isSubAgentVerificationCommand(cmd.Command) {
					laterVerificationSucceeded = true
				}
			}
			continue
		}
		if !cmd.Succeeded && laterVerificationSucceeded && subAgentCommandFailureCanBeResolvedByLaterVerification(cmd) {
			continue
		}
		if !cmd.Succeeded && hasAnySucceededCommand && subAgentCommandIsIntentionalNegativeTestFailure(cmd) {
			continue
		}
		if !subAgentCommandFailureResolvedByLaterSuccess(cmd, laterSucceeded) && !subAgentCommandIsSoftFailure(cmd) {
			unresolvedReversed = append(unresolvedReversed, cmd)
		}
	}
	unresolved := make([]CodingSubAgentCommandResult, len(unresolvedReversed))
	for i := range unresolvedReversed {
		unresolved[len(unresolvedReversed)-1-i] = unresolvedReversed[i]
	}
	return unresolved
}

func subAgentCommandFailureResolutionKey(cmd CodingSubAgentCommandResult) string {
	key := normalizeSubAgentCommandForFailureResolution(cmd.Command)
	if key == "" {
		return ""
	}
	workingDir := normalizeSubAgentWorkingDirForEvidence(cmd.WorkingDir)
	if workingDir == "" {
		return key
	}
	return key + "\x00" + workingDir
}

func recordSubAgentCommandSuccessResolutionKeys(keys map[string]bool, cmd CodingSubAgentCommandResult) {
	if key := subAgentCommandFailureResolutionKey(cmd); key != "" {
		keys[key] = true
	}
	if retryKey := subAgentCommandRetryResolutionKey(cmd); retryKey != "" {
		keys[retryKey] = true
	}
	for _, targetKey := range subAgentCommandCLIUsageSuccessTargetKeys(cmd) {
		keys[targetKey] = true
	}
}

// subAgentCommandRetryResolutionKey recognizes retries of the same deletion
// request when force/quiet switches are added. Those switches change
// interaction behavior, not the file set targeted by del/erase. Keeping them
// in the ordinary command key caused a successfully completed retry to leave
// its interactive predecessor as an unresolved task failure.
func subAgentCommandRetryResolutionKey(cmd CodingSubAgentCommandResult) string {
	commandKey := normalizeSubAgentCommandForFailureResolution(cmd.Command)
	if commandKey == "" {
		return ""
	}
	fields := strings.Fields(commandKey)
	deleteIndex := -1
	for i, field := range fields {
		if field == "del" || field == "erase" {
			deleteIndex = i
			break
		}
	}
	if deleteIndex < 0 {
		return ""
	}
	canonical := make([]string, 0, len(fields))
	canonical = append(canonical, fields[:deleteIndex+1]...)
	for _, field := range fields[deleteIndex+1:] {
		if subAgentDeleteForceQuietSwitch(field) {
			continue
		}
		canonical = append(canonical, field)
	}
	if len(canonical) == len(fields) {
		return ""
	}
	canonicalKey := strings.Join(canonical, " ")
	workingDir := normalizeSubAgentWorkingDirForEvidence(cmd.WorkingDir)
	if workingDir != "" {
		return canonicalKey + "\x00" + workingDir
	}
	return canonicalKey
}

func subAgentDeleteForceQuietSwitch(field string) bool {
	field = strings.TrimSpace(strings.ToLower(field))
	if field == "/f" || field == "/q" {
		return true
	}
	if len(field) < 2 || field[0] != '/' {
		return false
	}
	for _, flag := range field[1:] {
		if flag != 'f' && flag != 'q' {
			return false
		}
	}
	return true
}

func subAgentCommandFailureResolvedByLaterSuccess(cmd CodingSubAgentCommandResult, laterSucceeded map[string]bool) bool {
	key := subAgentCommandFailureResolutionKey(cmd)
	if key == "" {
		return false
	}
	if laterSucceeded[key] {
		return true
	}
	retryKey := subAgentCommandRetryResolutionKey(cmd)
	if retryKey != "" && laterSucceeded[retryKey] {
		return true
	}
	// A CLI argument/usage error (e.g. unknown flag --prefill) can never be
	// resolved by re-running the identical broken command string; the only
	// valid fix is correcting the arguments and re-running the same invocation
	// target (executable + subcommand in the same working directory).
	if subAgentCommandFailureLooksLikeCLIUsageError(cmd) {
		if targetKey := subAgentCommandCLIUsageFailureTargetKey(cmd); targetKey != "" && laterSucceeded[targetKey] {
			return true
		}
	}
	return false
}

const subAgentCLIUsageTargetKeyPrefix = "cli-usage:\x00"

func formatSubAgentCLIUsageTargetKey(exe, subcmd, workingDir string) string {
	if exe == "" {
		return ""
	}
	target := exe
	if subcmd != "" {
		target = exe + " " + subcmd
	}
	if workingDir != "" {
		return subAgentCLIUsageTargetKeyPrefix + target + "\x00" + workingDir
	}
	return subAgentCLIUsageTargetKeyPrefix + target
}

func subAgentCommandCLIUsageSegmentTarget(segment []string) (exe, subcmd string) {
	stripped := stripVerificationCommandPrefixes(segment)
	for len(stripped) > 0 && normalizeShellCommandToken(stripped[0]) == "&" {
		stripped = stripped[1:]
	}
	if len(stripped) == 0 {
		return "", ""
	}
	exe = strings.ToLower(commandNameBase(stripped[0]))
	if exe == "" {
		return "", ""
	}
	if len(stripped) > 1 {
		arg := strings.ToLower(normalizeShellCommandToken(stripped[1]))
		if arg != "" &&
			!strings.HasPrefix(arg, "-") &&
			!strings.HasPrefix(arg, "/") &&
			!strings.ContainsAny(arg, "><|&;") {
			arg = strings.ReplaceAll(arg, "\\", "/")
			arg = strings.TrimPrefix(arg, "./")
			subcmd = arg
		}
	}
	return exe, subcmd
}

// updateShellFieldNestingDepth tracks `{ ... }` and `( ... )` nesting depth
// across tokens emitted by shellCommandFields.
//
// shellCommandFields always emits unquoted `(` and `)` as standalone tokens,
// so checking exact "(" / ")" avoids corrupting parenDepth on quoted literals
// like "a(". For braces (not split by shellCommandFields), balanced tokens such
// as `${var}`, `*.{sh,ps1}`, or `{"a":1}` contribute net 0 while unspaced
// script-block/hashtable tokens such as `@{N=`, `E={`, `{$e`, or `$_.Message}}`
// track depth accurately. Callers verify that depths return to 0 at the end of
// the token slice and fall back to flat scanning if a quoted literal contained
// an unmatched `{` or `(`.
func updateShellFieldNestingDepth(field string, braceDepth, parenDepth int) (int, int) {
	switch field {
	case "(":
		return braceDepth, parenDepth + 1
	case ")":
		if parenDepth > 0 {
			parenDepth--
		}
		return braceDepth, parenDepth
	case "{":
		return braceDepth + 1, parenDepth
	case "}":
		if braceDepth > 0 {
			braceDepth--
		}
		return braceDepth, parenDepth
	}
	if strings.ContainsAny(field, "{}") {
		braceDepth += strings.Count(field, "{") - strings.Count(field, "}")
		if braceDepth < 0 {
			braceDepth = 0
		}
	}
	return braceDepth, parenDepth
}

func splitTopLevelSemicolonStatements(fields []string, trackNesting bool) ([][]string, bool) {
	var stmts [][]string
	start := 0
	braceDepth, parenDepth := 0, 0
	for i, field := range fields {
		if !trackNesting || (braceDepth == 0 && parenDepth == 0) {
			switch normalizeShellCommandToken(field) {
			case "||", "|&":
				return nil, false
			case ";":
				stmts = append(stmts, fields[start:i])
				start = i + 1
				continue
			}
		}
		if trackNesting {
			braceDepth, parenDepth = updateShellFieldNestingDepth(field, braceDepth, parenDepth)
		}
	}
	if trackNesting && (braceDepth != 0 || parenDepth != 0) {
		return splitTopLevelSemicolonStatements(fields, false)
	}
	stmts = append(stmts, fields[start:])
	return stmts, true
}

func findTopLevelPipeIndex(fields []string, trackNesting bool) int {
	braceDepth, parenDepth := 0, 0
	for i, field := range fields {
		if (!trackNesting || (braceDepth == 0 && parenDepth == 0)) && normalizeShellCommandToken(field) == "|" {
			return i
		}
		if trackNesting {
			braceDepth, parenDepth = updateShellFieldNestingDepth(field, braceDepth, parenDepth)
		}
	}
	if trackNesting && (braceDepth != 0 || parenDepth != 0) {
		return findTopLevelPipeIndex(fields, false)
	}
	return -1
}

func splitTopLevelGuaranteedSegments(fields []string, trackNesting bool) [][]string {
	segments := make([][]string, 0, 1)
	var current []string
	braceDepth, parenDepth := 0, 0
	for _, field := range fields {
		token := normalizeShellCommandToken(field)
		if token == "" {
			continue
		}
		if (!trackNesting || (braceDepth == 0 && parenDepth == 0)) && shellCommandStartsAfterToken(token, current) {
			if len(current) > 0 {
				segments = append(segments, current)
				current = nil
			}
			continue
		}
		current = append(current, token)
		if trackNesting {
			braceDepth, parenDepth = updateShellFieldNestingDepth(field, braceDepth, parenDepth)
		}
	}
	if trackNesting && (braceDepth != 0 || parenDepth != 0) {
		return splitTopLevelGuaranteedSegments(fields, false)
	}
	if len(current) > 0 {
		segments = append(segments, current)
	}
	return segments
}

// subAgentCommandGuaranteedSucceededSegments returns the command segments that
// are guaranteed to have exited 0 when the overall command succeeded.
//   - Any top-level `||` or `|&` makes per-segment success ambiguous (return nil).
//   - A top-level `|` pipeline makes upstream exit codes ambiguous EXCEPT when
//     every downstream segment is a PowerShell read-only display/filter cmdlet
//     (Select-Object/Out-String/Out-Host/Format-*/Measure-Object/Sort-Object/
//     Group-Object/Where-Object/Select-String), which preserves the upstream
//     native command's `$LASTEXITCODE`.
//   - Across top-level `;`, only the final semicolon-delimited statement
//     determines the exit code (e.g. `cd repo; .\app.exe bench` guarantees
//     `app.exe bench` succeeded, whereas `.\app.exe bench; echo ok` does NOT).
//     Operators inside balanced `{ ... }` script blocks/hashtables or `( ... )`
//     expressions (e.g. PowerShell `if ($e) { $e | ForEach-Object { ... } } else { ... }`)
//     do not split top-level statements or pipelines. A trailing PowerShell
//     bare `$LASTEXITCODE` reporting literal (e.g. `"exit=$LASTEXITCODE"`) does
//     not reset `$LASTEXITCODE` and is peeled off before inspecting the
//     preceding statement.
//   - Within that final statement, every top-level `&&`-chained segment exited 0.
func subAgentCommandGuaranteedSucceededSegments(command string) [][]string {
	fields := shellCommandFields(command)
	if len(fields) == 0 {
		return nil
	}
	// Split into semicolon-delimited top-level statements and peel trailing
	// PowerShell `$LASTEXITCODE` reporting literals.
	stmts, ok := splitTopLevelSemicolonStatements(fields, true)
	if !ok || len(stmts) == 0 {
		return nil
	}
	for len(stmts) > 1 && subAgentSegmentIsPowerShellExitCodeLiteral(stmts[len(stmts)-1]) {
		stmts = stmts[:len(stmts)-1]
	}
	lastFields := stmts[len(stmts)-1]
	if len(lastFields) == 0 {
		return nil
	}
	// If the statement contains a top-level `|`, allow it only when every
	// downstream pipe stage is a PowerShell display/filter cmdlet (preserving
	// `$LASTEXITCODE`). Pipes inside balanced `{ ... }` or `( ... )` belong to
	// the enclosing control-flow block and are not top-level masking pipelines.
	pipeIdx := findTopLevelPipeIndex(lastFields, true)
	if pipeIdx >= 0 {
		if !subAgentFieldsArePowerShellDisplayPipeTail(lastFields[pipeIdx+1:]) {
			return nil
		}
		lastFields = lastFields[:pipeIdx]
	}
	return splitTopLevelGuaranteedSegments(lastFields, true)
}

func subAgentSegmentIsPowerShellExitCodeLiteral(segment []string) bool {
	if len(segment) != 1 {
		return false
	}
	tok := strings.ToLower(strings.TrimSpace(strings.Trim(segment[0], `"'`)))
	if tok == "$lastexitcode" {
		return true
	}
	label, ok := strings.CutSuffix(tok, "=$lastexitcode")
	if !ok || label == "" {
		return false
	}
	return isSimpleExitCodeLabel(label)
}

func isSimpleExitCodeLabel(label string) bool {
	for _, r := range label {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func subAgentSegmentIsPowerShellDisplayCmdlet(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	stripped := stripVerificationCommandPrefixes(segment)
	if len(stripped) == 0 {
		return false
	}
	if !subAgentUnixInspectProbeArgsOK(stripped[1:]) {
		return false
	}
	switch strings.ToLower(commandNameBase(stripped[0])) {
	case "select-object", "out-string", "out-host", "format-table", "format-list", "format-wide",
		"measure-object", "sort-object", "group-object", "where-object", "select-string":
		return true
	default:
		return false
	}
}

func subAgentFieldsArePowerShellDisplayPipeTail(fields []string) bool {
	return subAgentFieldsArePowerShellDisplayPipeTailWithNesting(fields, true)
}

func subAgentFieldsArePowerShellDisplayPipeTailWithNesting(fields []string, trackNesting bool) bool {
	if len(fields) == 0 {
		return false
	}
	var current []string
	check := func(seg []string) bool {
		return subAgentSegmentIsPowerShellDisplayCmdlet(seg)
	}
	braceDepth, parenDepth := 0, 0
	for _, field := range fields {
		tok := normalizeShellCommandToken(field)
		if tok == "" {
			continue
		}
		if !trackNesting || (braceDepth == 0 && parenDepth == 0) {
			if tok == "|" {
				if !check(current) {
					return false
				}
				current = nil
				continue
			}
			if tok == "||" || tok == "|&" || tok == "&&" || tok == ";" {
				return false
			}
		}
		current = append(current, tok)
		if trackNesting {
			braceDepth, parenDepth = updateShellFieldNestingDepth(field, braceDepth, parenDepth)
		}
	}
	if trackNesting && (braceDepth != 0 || parenDepth != 0) {
		return subAgentFieldsArePowerShellDisplayPipeTailWithNesting(fields, false)
	}
	return check(current)
}

func subAgentCommandCLIUsageSuccessTargetKeys(cmd CodingSubAgentCommandResult) []string {
	trimmed := strings.TrimSpace(cmd.Command)
	if trimmed == "" {
		return nil
	}
	segments := subAgentCommandGuaranteedSucceededSegments(trimmed)
	if len(segments) == 0 {
		return nil
	}
	workingDir := normalizeSubAgentWorkingDirForEvidence(cmd.WorkingDir)
	var keys []string
	for _, seg := range segments {
		if subAgentSegmentIsShellWrapperPrefix(seg) || subAgentSegmentIsDirectoryChangePrefix(seg) {
			continue
		}
		exe, subcmd := subAgentCommandCLIUsageSegmentTarget(seg)
		if exe == "" {
			continue
		}
		keys = append(keys, formatSubAgentCLIUsageTargetKey(exe, "", workingDir))
		if subcmd != "" {
			keys = append(keys, formatSubAgentCLIUsageTargetKey(exe, subcmd, workingDir))
		}
	}
	return keys
}

func subAgentCommandCLIUsageFailureTargetKey(cmd CodingSubAgentCommandResult) string {
	segments := shellCommandSegments(strings.TrimSpace(cmd.Command))
	if len(segments) == 0 {
		return ""
	}
	lastIdx := len(segments) - 1
	for lastIdx > 0 && (subAgentSegmentIsPowerShellExitCodeLiteral(segments[lastIdx]) ||
		subAgentSegmentIsPowerShellDisplayCmdlet(segments[lastIdx])) {
		lastIdx--
	}
	if lastIdx > 0 && !subAgentPriorSegmentsAreShellWrappers(segments, lastIdx) {
		return ""
	}
	exe, subcmd := subAgentCommandCLIUsageSegmentTarget(segments[lastIdx])
	if exe == "" {
		return ""
	}
	workingDir := normalizeSubAgentWorkingDirForEvidence(cmd.WorkingDir)
	return formatSubAgentCLIUsageTargetKey(exe, subcmd, workingDir)
}

func subAgentCommandFailureLooksLikeCLIUsageError(cmd CodingSubAgentCommandResult) bool {
	if cmd.Succeeded {
		return false
	}
	summary := strings.TrimSpace(cmd.Summary)
	if summary == "" {
		return false
	}
	lower := strings.ToLower(strings.Join(strings.Fields(summary), " "))
	for _, hardMarker := range []string{
		"assert",
		"access denied",
		"build stopped",
		"fatal error",
		"fail at",
		"failed test",
		"linker command failed",
		"out of memory",
		"panic:",
		"permission denied",
		"segmentation fault",
		"sigsegv",
		"test failed",
		"traceback",
		"undefined reference",
		"prefill 失败",
		"decode 失败",
		"编译失败",
		"构建失败",
	} {
		if strings.Contains(lower, hardMarker) {
			return false
		}
	}
	for _, usageMarker := range []string{
		"unknown flag",
		"unknown option",
		"unknown argument",
		"unknown parameter",
		"unknown shorthand flag",
		"unrecognized option",
		"unrecognized flag",
		"unrecognized argument",
		"unrecognized arguments",
		"unrecognized parameter",
		"unexpected argument",
		"unexpected option",
		"unexpected flag",
		"invalid option",
		"invalid flag",
		"illegal option",
		"flag provided but not defined",
		"no such option",
		"missing required argument",
		"missing argument",
		"requires an argument",
		"option requires an argument",
		"expected one argument",
		"the following required arguments were not provided",
		"too many arguments",
		"not enough arguments",
		"a parameter cannot be found that matches parameter name",
		"error msb1001",
		"error msb1003",
		"error msb1006",
		"error msb1008",
		"error msb1016",
		"msbuild -help",
		"未知参数",
		"未知选项",
		"未知标志",
		"无效参数",
		"无效选项",
		"参数错误",
		"缺少参数",
		"缺少必需参数",
		"不支持的参数",
		"不支持的选项",
	} {
		if strings.Contains(lower, usageMarker) {
			return true
		}
	}
	return false
}

// subAgentCommandIsIntentionalNegativeTestFailure recognizes deliberate
// error-path / guard / mismatch verification commands on PowerShell (e.g.
// `... --expect nonexistent; "mismatch_exit=$LASTEXITCODE"` or testing a
// missing-binary guard script with `"missing_guard_exit=$LASTEXITCODE"`).
// Because a PowerShell bare string literal does not reset `$LASTEXITCODE`,
// an expected non-zero exit (1 or 2) surfaces as `Succeeded: false` even
// though the negative assertion passed.
func subAgentCommandIsIntentionalNegativeTestFailure(cmd CodingSubAgentCommandResult) bool {
	if cmd.Succeeded {
		return false
	}
	command := strings.TrimSpace(cmd.Command)
	if command == "" {
		return false
	}
	// Require an explicit trailing PowerShell `$LASTEXITCODE` observation
	// literal so ordinary unexpected command failures are never suppressed.
	segments := shellCommandSegments(command)
	if len(segments) < 2 {
		return false
	}
	lastSeg := segments[len(segments)-1]
	if !subAgentSegmentIsPowerShellExitCodeLiteral(lastSeg) {
		return false
	}
	// Never treat build/compiler/test-runner commands as negative probes.
	for _, seg := range segments[:len(segments)-1] {
		stripped := stripVerificationCommandPrefixes(seg)
		for len(stripped) > 0 && normalizeShellCommandToken(stripped[0]) == "&" {
			stripped = stripped[1:]
		}
		if len(stripped) == 0 {
			continue
		}
		exe := strings.ToLower(commandNameBase(stripped[0]))
		switch exe {
		case "cmake", "msbuild", "ninja", "make", "nmake", "ctest", "pytest", "cargo",
			"mvn", "gradle", "cl", "gcc", "g++", "clang", "clang++", "rustc":
			return false
		case "go", "npm", "pnpm", "yarn", "dotnet":
			if len(stripped) > 1 {
				sub := strings.ToLower(normalizeShellCommandToken(stripped[1]))
				if sub == "test" || sub == "build" || sub == "vet" || sub == "check" {
					return false
				}
			}
		}
	}
	// Reject crash, build/link, test-runner, permission, or PowerShell parse
	// errors in the output summary.
	summaryLower := strings.ToLower(strings.Join(strings.Fields(cmd.Summary), " "))
	for _, hard := range []string{
		"panic:",
		"segmentation fault",
		"sigsegv",
		"sigabrt",
		"access violation",
		"out of memory",
		"stack overflow",
		"build stopped",
		"linker command failed",
		"undefined reference",
		"error msb",
		"cmake error",
		"fatal error",
		"编译失败",
		"构建失败",
		"test failed",
		"failed test",
		"pytest",
		"fail at",
		"--- fail:",
		"prefill 失败",
		"decode 失败",
		"access denied",
		"permission denied",
		"powershell exception:",
	} {
		if strings.Contains(summaryLower, hard) {
			return false
		}
	}
	// Check 1: the exit-code label itself declares a negative/error/guard check.
	lastTok := strings.ToLower(strings.TrimSpace(strings.Trim(lastSeg[0], `"'`)))
	if label, ok := strings.CutSuffix(lastTok, "=$lastexitcode"); ok && label != "" {
		for _, part := range strings.FieldsFunc(label, func(r rune) bool { return r == '_' || r == '-' }) {
			switch part {
			case "mismatch", "missing", "guard", "isolated", "neg", "negative",
				"fail", "failure", "error", "err", "invalid", "bad", "wrong",
				"reject", "denied", "nonexistent", "nonzero", "fallback", "absent", "empty":
				return true
			}
		}
	}
	// Check 2: the command text explicitly describes a negative test case or
	// synthetic missing/nonexistent fixture.
	cmdLower := strings.ToLower(command)
	for _, marker := range []string{
		"non-zero",
		"nonzero",
		"wrong expect",
		"no-default",
		"nonexistent",
		"_missing.",
		"_missing_",
		"_isolated",
		"negative test",
		"negative case",
		"error case",
		"failure case",
		"failure branch",
		"should fail",
		"expect fail",
		"expected fail",
		"不存在的",
	} {
		if strings.Contains(cmdLower, marker) {
			return true
		}
	}
	return false
}

func subAgentCommandFailureCanBeResolvedByLaterVerification(cmd CodingSubAgentCommandResult) bool {
	if cmd.Succeeded {
		return false
	}
	if subAgentDiagnosticProbeFailureResultLooksHard(cmd.Summary) {
		return false
	}
	command := strings.ToLower(strings.Join(strings.Fields(cmd.Command), " "))
	if command == "" {
		return false
	}
	// A later clean compile/test wins over shell-setup failures (vcvars
	// quotes eaten, where.exe missing clang++). Real FAIL/LNK output stays.
	if isSubAgentVerificationCommand(cmd.Command) {
		return subAgentSummaryLooksLikeCommandNotFound(cmd.Summary)
	}
	// Unix ls/file/stat and PowerShell Get-ChildItem inventory is not the
	// product check. A later cmake/go pass must win over shell syntax/tool errors.
	return subAgentDiagnosticProbeCommand(command) ||
		subAgentUnixInspectOnlyCommand(cmd.Command) ||
		subAgentWindowsPythonInspectOnlyCommand(cmd.Command) ||
		subAgentPowerShellInspectOnlyCommand(cmd.Command) ||
		commandContainsSubAgentVerificationSegment(command)
}

func subAgentDiagnosticProbeFailureResultLooksHard(result string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(result), " "))
	if lower == "" {
		return false
	}
	for _, marker := range []string{
		"assert",
		"access denied",
		"build stopped",
		"check(",
		"check (",
		"expected",
		"fatal error",
		"fail at",
		"failed test",
		"linker command failed",
		"lnk",
		"ninja:",
		"panic:",
		"permission denied",
		"pytest",
		"test failed",
		"traceback",
		"undefined reference",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func subAgentDiagnosticProbeCommand(command string) bool {
	segments := shellCommandSegments(command)
	if len(segments) == 0 {
		return false
	}
	for _, segment := range segments {
		if !subAgentDiagnosticProbeCommandSegment(segment) {
			return false
		}
	}
	return true
}

func subAgentDiagnosticProbeCommandSegment(segment []string) bool {
	segment = stripVerificationCommandPrefixes(segment)
	if len(segment) == 0 {
		return false
	}
	cmd := commandNameBase(segment[0])
	args := segment[1:]
	if cmd == "echo" {
		return subAgentDiagnosticEchoSeparator(args)
	}
	if subAgentDiagnosticBareProbeTool(cmd) && subAgentDiagnosticProbeArgsAreOnlyRedirection(args) {
		return true
	}
	if subAgentDiagnosticBareProbeTool(cmd) && subAgentDiagnosticCompilerProbeArgs(args) {
		return true
	}
	if cmd == "dir" {
		return subAgentDiagnosticProbeArgsContain(args, "/s") && subAgentDiagnosticProbeArgsContain(args, "/b")
	}
	switch cmd {
	case "get-command", "where", "where.exe", "vswhere", "get-childitem", "test-path", "select-object", "select-string":
		return true
	}
	if subAgentWindowsPathInventorySegment(segment) {
		return true
	}
	return subAgentDiagnosticVersionProbeArgs(args)
}

func subAgentWindowsPathInventorySegment(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	joined := strings.ToLower(strings.Join(segment, " "))
	return strings.Contains(joined, "env:path") && strings.Contains(joined, "-split")
}

func subAgentDiagnosticVersionProbeArgs(args []string) bool {
	sawVersionArg := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		arg = strings.TrimSpace(normalizeShellCommandToken(arg))
		if arg == "" || arg == "2>&1" {
			continue
		}
		if consumes := subAgentDiagnosticProbeSecretArgConsumesValue(arg); consumes >= 0 {
			i += consumes
			continue
		}
		switch arg {
		case "--version", "-version", "/?":
			sawVersionArg = true
			continue
		}
		return false
	}
	return sawVersionArg
}

func subAgentDiagnosticCompilerProbeArgs(args []string) bool {
	sawProbeArg := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		arg = strings.TrimSpace(normalizeShellCommandToken(arg))
		if arg == "" || arg == "2>&1" {
			continue
		}
		if consumes := subAgentDiagnosticProbeSecretArgConsumesValue(arg); consumes >= 0 {
			i += consumes
			continue
		}
		switch arg {
		case "--version", "-v", "-print-search-dirs":
			sawProbeArg = true
			continue
		}
		return false
	}
	return sawProbeArg
}

func subAgentDiagnosticProbeSecretArgConsumesValue(arg string) int {
	arg = strings.ToLower(strings.TrimSpace(arg))
	if arg == "" {
		return -1
	}
	for _, prefix := range []string{"--", "/"} {
		if !strings.HasPrefix(arg, prefix) {
			continue
		}
		flag := strings.TrimPrefix(arg, prefix)
		for _, name := range []string{"api-key", "api_key", "access-token", "access_token", "refresh-token", "refresh_token", "token", "password", "passwd", "secret"} {
			if flag == name {
				return 1
			}
			if strings.HasPrefix(flag, name+"=") || strings.HasPrefix(flag, name+":") {
				return 0
			}
		}
	}
	return -1
}

func subAgentDiagnosticBareProbeTool(cmd string) bool {
	switch cmd {
	case "cc", "gcc", "g++", "c++", "clang", "clang++", "cl", "cl.exe":
		return true
	}
	return false
}

func subAgentDiagnosticProbeArgsAreOnlyRedirection(args []string) bool {
	for _, arg := range args {
		token := strings.TrimSpace(normalizeShellCommandToken(arg))
		if token == "" || token == "2>&1" {
			continue
		}
		return false
	}
	return true
}

func subAgentDiagnosticEchoSeparator(args []string) bool {
	if len(args) == 0 {
		return true
	}
	text := strings.Trim(strings.Join(args, " "), `"'`)
	if text == "" {
		return true
	}
	// Decorative inventory banners only: "=== g++ ===", "---versions---", "***".
	// Plain prose like "not-a-separator" or "done" must NOT count as a diagnostic
	// separator, or agents could hide non-probe work inside version inventory chains.
	if !(strings.Contains(text, "===") || strings.Contains(text, "---") || strings.Contains(text, "***")) {
		// Pure punctuation separators: "---", "===", "...."
		onlyDecor := false
		for _, r := range text {
			switch r {
			case '-', '=', '*', '.', ' ', '\t':
				onlyDecor = true
			default:
				return false
			}
		}
		return onlyDecor
	}
	// Reject shell metacharacters so echo is not used to smuggle real work.
	for _, r := range text {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsSpace(r):
			continue
		case r == '-' || r == '=' || r == '_' || r == '.' || r == '+' || r == ':' || r == '/' || r == '\\' || r == '*':
			continue
		default:
			return false
		}
	}
	return true
}

func subAgentDiagnosticProbeArgsContain(args []string, target string) bool {
	for _, arg := range args {
		if strings.TrimSpace(normalizeShellCommandToken(arg)) == target {
			return true
		}
	}
	return false
}

func normalizeSubAgentWorkingDirForEvidence(workingDir string) string {
	workingDir = strings.TrimSpace(workingDir)
	if workingDir == "" {
		return ""
	}
	normalized := filepath.ToSlash(filepath.Clean(workingDir))
	if subAgentWorkingDirLooksWindowsAbsolute(normalized) {
		return strings.ToLower(normalized)
	}
	return normalized
}

func subAgentWorkingDirLooksWindowsAbsolute(path string) bool {
	if strings.HasPrefix(path, "//") {
		return true
	}
	return len(path) >= 3 && path[1] == ':' && path[2] == '/' && ((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z'))
}

func subAgentCommandSuccessLooksEmpty(cmd CodingSubAgentCommandResult) bool {
	return cmd.Succeeded && subAgentVerificationOutputLooksEmpty(cmd)
}

func summarizeFailedSubAgentCommandWarning(commands []CodingSubAgentCommandResult) string {
	if len(commands) == 0 {
		return ""
	}
	command := failedSubAgentCommandWithBestDiagnostic(commands)
	text := fmt.Sprintf("%d command(s) failed", len(commands))
	first := strings.TrimSpace(command.Command)
	if first != "" {
		text += ": " + truncateRunesForSubAgent(first, 160)
	}
	if summary := commandResultDiagnosticLine(command.Summary); summary != "" {
		text += " -> " + truncateRunesForSubAgent(summary, codingSubAgentCommandOutputLineMaxRunes)
	}
	return text
}

func failedSubAgentCommandWithBestDiagnostic(commands []CodingSubAgentCommandResult) CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return CodingSubAgentCommandResult{}
	}
	for i := len(commands) - 1; i >= 0; i-- {
		command := commands[i]
		if isActionableCommandDiagnosticLine(commandResultDiagnosticLine(command.Summary)) {
			return command
		}
	}
	return commands[len(commands)-1]
}

func isActionableCommandDiagnosticLine(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" || isCodingToolCommandStatusLine(line) {
		return false
	}
	return true
}

func countFailedSubAgentCommands(commands []CodingSubAgentCommandResult) int {
	count := 0
	for _, cmd := range commands {
		if !cmd.Succeeded {
			count++
		}
	}
	return count
}

func compactSubAgentCommandText(command string) string {
	return truncateRunesForSubAgent(strings.TrimSpace(command), codingSubAgentCommandTextMaxRunes)
}

func compactSubAgentPathText(path string) string {
	return truncateRunesForSubAgent(strings.TrimSpace(path), codingSubAgentPathTextMaxRunes)
}

func compactSubAgentFileList(files []string, maxItems int) string {
	files = uniqueSortedSubAgentStrings(files)
	if len(files) == 0 {
		return ""
	}
	shown := len(files)
	if maxItems > 0 && shown > maxItems {
		shown = maxItems
	}
	parts := make([]string, 0, shown+1)
	for _, file := range files[:shown] {
		parts = append(parts, compactSubAgentPathText(file))
	}
	if remaining := len(files) - shown; remaining > 0 {
		parts = append(parts, fmt.Sprintf("还有 %d 个文件未展开", remaining))
	}
	return strings.Join(parts, ", ")
}

func compactSubAgentCommandList(commands []string, maxItems int) string {
	commands = uniqueSortedSubAgentStrings(commands)
	if len(commands) == 0 {
		return ""
	}
	shown := len(commands)
	if maxItems > 0 && shown > maxItems {
		shown = maxItems
	}
	parts := make([]string, 0, shown+1)
	for _, command := range commands[:shown] {
		parts = append(parts, compactSubAgentCommandText(command))
	}
	if remaining := len(commands) - shown; remaining > 0 {
		parts = append(parts, fmt.Sprintf("还有 %d 条命令未展开", remaining))
	}
	return strings.Join(parts, ", ")
}

func compactSubAgentSearchText(query string) string {
	return truncateRunesForSubAgent(strings.TrimSpace(query), codingSubAgentSearchTextMaxRunes)
}

func isSubAgentDiffSelfCheckCommand(command string) bool {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" {
		return false
	}
	for _, segment := range shellCommandSegments(normalized) {
		if isSubAgentGitSelfCheckSegment(stripVerificationCommandPrefixes(segment)) {
			return true
		}
	}
	return false
}

// isSubAgentDiffSelfCheckContentCommand reports status/diff probes that actually
// inspect the working tree. git rev-parse --is-inside-work-tree is only a
// repository probe and must not alone satisfy the remote diff gate.
func isSubAgentDiffSelfCheckContentCommand(command string) bool {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" {
		return false
	}
	for _, segment := range shellCommandSegments(normalized) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) < 2 || commandNameBase(segment[0]) != "git" {
			continue
		}
		if segment[1] == "diff" || segment[1] == "status" {
			return true
		}
	}
	return false
}

func escapeSubAgentInlineCode(s string) string {
	return strings.ReplaceAll(s, "`", "'")
}

// Scaffold / implement keyword tables for plan-step verification relaxation.
// Kept package-level so tests and both remote/local gates share one source of truth.
var (
	// codingPlanStrongScaffoldKeywords alone are enough to mark structure-only work.
	codingPlanStrongScaffoldKeywords = []string{
		"项目结构", "目录结构", "项目骨架", "创建项目结构", "创建目录",
		"scaffold", "skeleton", "project structure", "init structure",
		"create structure", "project layout", "目录布局", "骨架",
	}
	// codingPlanWeakScaffoldKeywords need a structure hint in the same focus text
	// (avoids relaxing "初始化数据库" / "搭建服务器" as scaffold).
	codingPlanWeakScaffoldKeywords = []string{
		"初始化项目", "初始化", "搭建项目", "搭建",
		"create project", "set up project", "setup project", "bootstrap",
	}
	// codingPlanStructureHints disambiguate soft build / weak scaffold words.
	codingPlanStructureHints = []string{
		"结构", "目录", "scaffold", "skeleton", "骨架", "structure",
		"layout", "src/", "include/", "cmake", "makefile",
	}
	// codingPlanHardImplementKeywords always keep full verification gates when
	// present in the step title (or non-scaffold-title description).
	// Prefer multi-char phrases so "文件编码" / "编码规范" do not false-reject scaffold.
	codingPlanHardImplementKeywords = []string{
		"implement", "实现", "编码实现", "编写代码",
		"编译", "cmake --build", "go build", "npm run build", "cargo build",
		"验收", "typecheck",
		"运行并", "run and", "运行验证",
		"修复", "fix bug", "fix the", "bugfix",
	}
	// codingPlanSoftVerifyKeywords: "验证"/"lint" appear in structure checks;
	// only reject when the title is not clearly structure-scaffold.
	codingPlanSoftVerifyKeywords = []string{
		"verify", "验证", "lint",
	}
	// codingPlanSoftBuildKeywords are ambiguous (e.g. 构建目录 vs 构建可执行文件).
	codingPlanSoftBuildKeywords = []string{
		"build", "构建", "make ", "compile",
	}
	// codingPlanSoftTestKeywords: "test" alone is too broad; require clear intent.
	codingPlanSoftTestKeywords = []string{
		"测试", "unit test", "run tests", "pytest", "go test", "npm test", "jest",
	}
)

func codingPlanTextContainsAny(blob string, keywords []string) bool {
	for _, kw := range keywords {
		if kw != "" && strings.Contains(blob, kw) {
			return true
		}
	}
	return false
}

func codingPlanFocusHasScaffoldSignal(focus string) bool {
	if codingPlanTextContainsAny(focus, codingPlanStrongScaffoldKeywords) {
		return true
	}
	// Weak words only count when paired with structure hints.
	return codingPlanTextContainsAny(focus, codingPlanWeakScaffoldKeywords) &&
		codingPlanTextContainsAny(focus, codingPlanStructureHints)
}

func codingPlanTitleBlocksScaffoldRelaxation(title string) bool {
	if title == "" {
		return false
	}
	if codingPlanTextContainsAny(title, codingPlanHardImplementKeywords) {
		return true
	}
	if codingPlanTextContainsAny(title, codingPlanSoftTestKeywords) {
		return true
	}
	// "验证"/"lint" keep full gates unless the title is clearly structure work.
	if codingPlanTextContainsAny(title, codingPlanSoftVerifyKeywords) &&
		!codingPlanFocusHasScaffoldSignal(title) {
		return true
	}
	// Soft build words: allow "构建项目目录结构", reject bare "构建项目".
	if codingPlanTextContainsAny(title, codingPlanSoftBuildKeywords) &&
		!codingPlanTextContainsAny(title, codingPlanStructureHints) {
		return true
	}
	return false
}

// codingPlanStepIsStructureScaffold reports whether a multi-step plan step is
// structure/scaffold/init only. Those steps intentionally create incomplete
// project skeletons and must not be failed for missing build/test/lint
// verification — implementation and compile belong to later plan steps.
//
// Only title + description of the CURRENT step are considered (not the full
// prompt that may list later-step titles in an outline).
func codingPlanStepIsStructureScaffold(title, description string) bool {
	title = strings.ToLower(strings.TrimSpace(title))
	description = strings.ToLower(strings.TrimSpace(description))
	if title == "" && description == "" {
		return false
	}
	focus := title
	if description != "" {
		if focus != "" {
			focus += "\n"
		}
		focus += description
	}
	if !codingPlanFocusHasScaffoldSignal(focus) {
		return false
	}
	if codingPlanTitleBlocksScaffoldRelaxation(title) {
		return false
	}
	// Title itself is scaffold — description may casually mention later work.
	if codingPlanFocusHasScaffoldSignal(title) {
		return true
	}
	// Description-only scaffold: apply the same reject rules on description.
	if codingPlanTitleBlocksScaffoldRelaxation(description) {
		return false
	}
	return true
}

// resolveCodingPlanStepFocus picks title/description for scaffold detection.
// Prefers an embedded [Plan step Tn/N] header in fullTask (remote prompts),
// then falls back to the explicit title/description fields (local TaskItem).
func resolveCodingPlanStepFocus(title, description, fullTask string) (stepTitle, stepDesc string) {
	stepTitle = strings.TrimSpace(title)
	stepDesc = strings.TrimSpace(description)
	for _, candidate := range []string{fullTask, description, title} {
		if t, d, ok := extractPlanStepFocusFromTaskText(candidate); ok {
			return t, d
		}
	}
	return stepTitle, stepDesc
}

// extractPlanStepFocusFromTaskText pulls the current plan-step title and
// description from a remote/local plan-step user prompt. Returns ok=false when
// the text is not a multi-step plan step (free-form tasks keep full gates).
func extractPlanStepFocusFromTaskText(taskText string) (title, description string, ok bool) {
	taskText = strings.TrimSpace(taskText)
	if taskText == "" {
		return "", "", false
	}
	// foldASCIILower keeps the byte length, so idx is an index into taskText.
	lower := foldASCIILower(taskText)
	const marker = "[plan step "
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return "", "", false
	}
	// Align to the original string (case may differ for the marker).
	rest := taskText[idx:]
	// Header: [Plan step T2/6] Title...
	lineEnd := strings.IndexAny(rest, "\r\n")
	header := rest
	body := ""
	if lineEnd >= 0 {
		header = rest[:lineEnd]
		body = strings.TrimLeft(rest[lineEnd:], "\r\n")
	}
	// Title after closing bracket.
	br := strings.Index(header, "]")
	if br < 0 || br+1 >= len(header) {
		return "", "", false
	}
	title = strings.TrimSpace(header[br+1:])
	if title == "" {
		return "", "", false
	}
	// Description ends at the standard plan-step instruction block or next section.
	bodyLower := foldASCIILower(body)
	best := -1
	for _, m := range []string{
		"you are executing plan step ",
		"## overall user request",
		learnedSkillPlanOutlineMarker,
		"[session continuity",
	} {
		if i := strings.Index(bodyLower, m); i >= 0 && (best < 0 || i < best) {
			best = i
		}
	}
	if best >= 0 {
		description = strings.TrimSpace(body[:best])
	} else {
		description = strings.TrimSpace(body)
	}
	return title, description, true
}

// maybeRelaxScaffoldVerification downgrades a MISSING build/test verification
// status to NOT_NEEDED for structure-scaffold plan steps. FAILED verification
// (actual build/test errors) is never relaxed.
func maybeRelaxScaffoldVerification(
	title, description string,
	verificationStatus codingSubAgentQualityStatus,
	verificationSummary string,
) (codingSubAgentQualityStatus, string) {
	if verificationStatus != codingSubAgentQualityMissing {
		return verificationStatus, verificationSummary
	}
	if !codingPlanStepIsStructureScaffold(title, description) {
		return verificationStatus, verificationSummary
	}
	return codingSubAgentQualityNotNeeded,
		"plan structure/scaffold step: build/test/lint verification deferred to later implement/build steps; structure confirmed without requiring compile of incomplete stubs"
}

// maybeRelaxDeferredPlanStepVerification permits an implementation-only plan
// step to defer executable verification when the same plan explicitly assigns
// that work to a later build/test step.  This keeps the quality gate aligned
// with the per-step instruction without weakening ordinary implementation
// tasks: post-edit confirmation is still required by the caller, and an
// actual failed verification command is never relaxed.
func maybeRelaxDeferredPlanStepVerification(
	title, description, fullTask string,
	verificationStatus codingSubAgentQualityStatus,
	verificationSummary string,
) (codingSubAgentQualityStatus, string) {
	verificationStatus, verificationSummary = maybeRelaxScaffoldVerification(title, description, verificationStatus, verificationSummary)
	if verificationStatus != codingSubAgentQualityMissing {
		return verificationStatus, verificationSummary
	}
	focus := strings.ToLower(strings.TrimSpace(title + "\n" + description))
	if !codingPlanTextContainsAny(focus, []string{"implement", "实现", "编写", "创建", "新增"}) {
		return verificationStatus, verificationSummary
	}
	if !codingPlanHasLaterBuildOrTestStep(fullTask) {
		return verificationStatus, verificationSummary
	}
	return codingSubAgentQualityNotNeeded,
		"plan implementation step: build/test verification explicitly deferred to a later compile/build/test step; post-edit file confirmation passed"
}

// codingPlanHasLaterBuildOrTestStep recognizes the compact `- T4: 编译项目`
// lines included in a remote plan-step prompt.  It deliberately requires a
// numbered current header and a later numbered outline entry, so free-form
// tasks and plans without a dedicated verifier keep the normal full gate.
func codingPlanHasLaterBuildOrTestStep(fullTask string) bool {
	current, ok := codingPlanStepNumberFromHeader(fullTask)
	if !ok {
		return false
	}
	for _, line := range strings.Split(strings.ToLower(fullTask), "\n") {
		step, title, ok := codingPlanStepNumberFromOutlineLine(line)
		if !ok || step <= current {
			continue
		}
		if codingPlanTextContainsAny(title, []string{
			"build", "compile", "编译", "构建", "test", "测试", "lint", "typecheck",
		}) {
			return true
		}
	}
	return false
}

func codingPlanStepNumberFromHeader(fullTask string) (int, bool) {
	lower := strings.ToLower(fullTask)
	idx := strings.Index(lower, "[plan step t")
	if idx < 0 {
		return 0, false
	}
	return codingPlanLeadingStepNumber(lower[idx+len("[plan step t"):])
}

func codingPlanStepNumberFromOutlineLine(line string) (int, string, bool) {
	line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
	if !strings.HasPrefix(line, "t") {
		return 0, "", false
	}
	step, ok := codingPlanLeadingStepNumber(line[1:])
	if !ok {
		return 0, "", false
	}
	colon := strings.Index(line, ":")
	if colon < 0 {
		return 0, "", false
	}
	return step, strings.TrimSpace(line[colon+1:]), true
}

func codingPlanLeadingStepNumber(text string) (int, bool) {
	n := 0
	found := false
	for _, ch := range text {
		if ch < '0' || ch > '9' {
			break
		}
		n = n*10 + int(ch-'0')
		found = true
	}
	return n, found
}

// codingPriorDeliverableInputRule is attached whenever a previous turn
// deliverable is already in the prompt. It does not inspect the task text.
// The model runs a measurement only when that text asks for one.
const codingPriorDeliverableInputRule = "上一轮交付是本轮输入。其中已经给出的测试、基准和测量结果直接引用，不要为了重新得到这些数字再执行测试、基准或测量。只有当前任务正文要求运行时才运行。本轮新改的代码仍要验证。"

// codingCompletedStepResultPrefix marks one finished step's own summary inside
// a multi-step run. The bullet clip would add a recovery marker and the next
// step would go search for the missing measurements.
const codingCompletedStepResultPrefix = "Completed step result:\n"

// codingSubAgentRecoveryMarker is the suffix truncateRunesForSubAgent appends.
// compactSubAgentUserSummary keeps user-visible summaries uncut up to 64k runes,
// while compactSubAgentModelSummary caps persisted sticky-memory carry at 4k.
// The prompt channel strips one trailing copy so the marker does not tell the
// model to restart a measurement the previous turn already reported.
const codingSubAgentRecoveryMarker = "…（已截断）"

func codingLabeledPrevOutputBody(prevOutputs []string, prefix string) string {
	for _, item := range prevOutputs {
		body, ok := strings.CutPrefix(item, prefix)
		if !ok {
			continue
		}
		return strings.TrimSpace(body)
	}
	return ""
}

// codingHostAccountingSummary is a prompt-only note the host wrote. It is not
// the previous turn's measurement, so it must not be treated as input that
// later turns are forbidden to re-run.
func codingHostAccountingSummary(body string) bool {
	switch strings.TrimSpace(body) {
	case codingContinuationResumeNote(), codingPlanResumeStopNote():
		return true
	default:
		return false
	}
}

func codingHostAccountingBody(prevOutputs []string) string {
	body := codingLabeledPrevOutputBody(prevOutputs, codingPreviousTurnResultPrefix)
	if !codingHostAccountingSummary(body) {
		return ""
	}
	return body
}

// codingStripOneRecoveryMarker removes one trailing marker added by
// truncateRunesForSubAgent. The stored text may keep it. A prompt that quotes
// the text must not: the marker tells the model to go recover the cut.
func codingStripOneRecoveryMarker(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || !strings.HasSuffix(s, codingSubAgentRecoveryMarker) {
		return s
	}
	return strings.TrimSpace(strings.TrimSuffix(s, codingSubAgentRecoveryMarker))
}

// codingPromptChannelText is text this process wrote and the next prompt quotes
// in full. One trailing recovery marker is removed, then the body is hard-cut.
// A string that is only the marker is empty, so it cannot become a deliverable.
func codingPromptChannelText(s string, maxRunes int) string {
	s = codingStripOneRecoveryMarker(s)
	if s == "" || maxRunes <= 0 {
		return ""
	}
	return strings.TrimSpace(truncateRunesV2(s, maxRunes))
}

// codingPromptChannelTail keeps the ending of a previous delivery. The latest
// step, including a product path, sits at the end of a multi-step carry.
// A verify log after the host status line is dropped first: it is longer than
// this bullet, and keeping it hides the path. Text after that log stays.
func codingPromptChannelTail(s string, maxRunes int) string {
	s = codingStripTrailingVerifyLog(codingStripOneRecoveryMarker(s))
	if s == "" || maxRunes <= 0 {
		return ""
	}
	return strings.TrimSpace(truncateRunesV2Tail(s, maxRunes))
}

// codingStripTrailingVerifyLog drops the compiler log after the last host
// verify status line. The line itself stays. The log is only the text after
// that line until the next blank line. A blank line immediately after the
// status line is the following step, so that step stays. A mention that does
// not start a line is prose, not a status line.
func codingStripTrailingVerifyLog(s string) string {
	const marker = "step verify "
	idx := -1
	for from := len(s); from > 0; {
		at := strings.LastIndex(s[:from], marker)
		if at < 0 {
			break
		}
		if at == 0 || s[at-1] == '\n' {
			idx = at
			break
		}
		from = at
	}
	if idx < 0 {
		return strings.TrimSpace(s)
	}
	rel := strings.IndexByte(s[idx:], '\n')
	if rel < 0 {
		return strings.TrimSpace(s)
	}
	nl := idx + rel
	head := strings.TrimSpace(s[:nl])
	if nl+1 >= len(s) {
		return head
	}
	rest := s[nl+1:]
	var later string
	if strings.HasPrefix(rest, "\n") {
		later = strings.TrimSpace(rest[1:])
	} else if cut := strings.Index(rest, "\n\n"); cut >= 0 {
		later = strings.TrimSpace(rest[cut+2:])
	} else {
		return head
	}
	if later == "" {
		return head
	}
	return head + "\n\n" + later
}

// codingPromptPreviousTurnSummary is the previous assistant text as the next
// prompt may quote it.
func codingPromptPreviousTurnSummary(s string) string {
	return codingPromptChannelText(s, codingSubAgentModelSummaryMaxRunes)
}

func codingPreviousTurnResultBody(prevOutputs []string) string {
	body := codingPromptPreviousTurnSummary(codingLabeledPrevOutputBody(prevOutputs, codingPreviousTurnResultPrefix))
	if body == "" || codingHostAccountingSummary(body) {
		return ""
	}
	return body
}

// codingPreviousTurnMarkerOnly is a stored summary whose only prompt text is
// the recovery marker. It must not occupy a bullet or count as a deliverable.
func codingPreviousTurnMarkerOnly(prevOutputs []string) bool {
	raw := codingLabeledPrevOutputBody(prevOutputs, codingPreviousTurnResultPrefix)
	return raw != "" && !codingHostAccountingSummary(raw) && codingPromptPreviousTurnSummary(raw) == ""
}

func codingDropLabeledPrevOutputs(prevOutputs []string, prefixes ...string) []string {
	active := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		if prefix != "" {
			active = append(active, prefix)
		}
	}
	if len(active) == 0 {
		return prevOutputs
	}
	out := make([]string, 0, len(prevOutputs))
	for _, item := range prevOutputs {
		drop := false
		for _, prefix := range active {
			if strings.HasPrefix(item, prefix) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, item)
		}
	}
	return out
}

func codingCompletedStepBodies(prevOutputs []string) []string {
	var out []string
	for _, item := range prevOutputs {
		body, ok := strings.CutPrefix(item, codingCompletedStepResultPrefix)
		if !ok {
			continue
		}
		if body = strings.TrimSpace(body); body != "" {
			out = append(out, body)
		}
	}
	return out
}

// formatCodingCompletedStepResult is the in-run carry from one finished step
// to the next. The cap matches the stored turn summary. A recovery marker is
// not added: the next step would treat it as a missing measurement.
func formatCodingCompletedStepResult(index int, title, summary string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		title = fmt.Sprintf("T%d", index)
	}
	// The user-visible step summary may be up to codingSubAgentUserSummaryMaxRunes;
	// both branches below condense it for inter-step prompt carry and strip any
	// trailing recovery marker so the next step does not re-run measurements.
	if agent.HandoffMemoCoding() {
		summary = agent.HandoffStripFromText(summary)
	} else {
		summary = codingPromptPreviousTurnSummary(summary)
	}
	if summary == "" {
		return ""
	}
	return fmt.Sprintf("%sT%d (%s):\n%s", codingCompletedStepResultPrefix, index, title, summary)
}

// codingPrevOutputsForBullets drops text that is written in full after the
// clip. A host note is included: the note plus its label is longer than the
// bullet cap, and the clip marker tells the model to go look up the missing
// words. The session plan is the same kind of channel.
func codingPrevOutputsForBullets(prevOutputs []string) []string {
	var prefixes []string
	if codingPreviousTurnResultBody(prevOutputs) != "" || codingHostAccountingBody(prevOutputs) != "" || codingPreviousTurnMarkerOnly(prevOutputs) {
		prefixes = append(prefixes, codingPreviousTurnResultPrefix)
	}
	if codingLabeledPrevOutputBody(prevOutputs, codingCurrentRequestUnderstandingPrefix) != "" {
		prefixes = append(prefixes, codingCurrentRequestUnderstandingPrefix)
	}
	if codingLabeledPrevOutputBody(prevOutputs, codingSessionPlanPrefix) != "" {
		prefixes = append(prefixes, codingSessionPlanPrefix)
	}
	if len(codingCompletedStepBodies(prevOutputs)) > 0 {
		prefixes = append(prefixes, codingCompletedStepResultPrefix)
	}
	return codingDropProjectInstructionsEntries(codingDropReviewContextEntries(codingDropLabeledPrevOutputs(prevOutputs, prefixes...)))
}

// codingPrevOutputsForOperationalBullets keeps a short tail of the prior
// result so the turn can locate an existing binary. The multi-step carry
// puts the latest step at the end, which is where the product path sits.
// codingBulletItemText hard-cuts that tail: a recovery marker would send
// the model back to recreate the cut measurements. The current
// understanding, host notes, finished-step results, and the session plan
// are removed and written whole. This path does not receive the
// measurement rule.
func codingPrevOutputsForOperationalBullets(prevOutputs []string) []string {
	var prefixes []string
	if codingHostAccountingBody(prevOutputs) != "" || codingPreviousTurnMarkerOnly(prevOutputs) {
		prefixes = append(prefixes, codingPreviousTurnResultPrefix)
	}
	if codingLabeledPrevOutputBody(prevOutputs, codingCurrentRequestUnderstandingPrefix) != "" {
		prefixes = append(prefixes, codingCurrentRequestUnderstandingPrefix)
	}
	if codingLabeledPrevOutputBody(prevOutputs, codingSessionPlanPrefix) != "" {
		prefixes = append(prefixes, codingSessionPlanPrefix)
	}
	if len(codingCompletedStepBodies(prevOutputs)) > 0 {
		prefixes = append(prefixes, codingCompletedStepResultPrefix)
	}
	return codingDropProjectInstructionsEntries(codingDropReviewContextEntries(codingDropLabeledPrevOutputs(prevOutputs, prefixes...)))
}

// codingPrevOutputIsReviewContext reports whether the entry is the bounded
// review-round context. It is written whole (bounded) after the clipped bullet
// list, never as a 160-rune bullet.
func codingPrevOutputIsReviewContext(item string) bool {
	trimmed := strings.TrimSpace(item)
	if trimmed == "" {
		return false
	}
	first := trimmed
	if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
		first = trimmed[:idx]
	}
	return strings.TrimSpace(first) == codingChildReviewContextHeader
}

const codingReviewContextChannelMaxRunes = 2400

// codingDropReviewContextEntries removes review-round context entries from the
// bullet list; appendCodingReviewContext writes them whole instead.
func codingDropReviewContextEntries(prevOutputs []string) []string {
	if len(prevOutputs) == 0 {
		return prevOutputs
	}
	out := make([]string, 0, len(prevOutputs))
	for _, item := range prevOutputs {
		if codingPrevOutputIsReviewContext(item) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// codingReviewContextChannelBody joins every review-round context entry in
// order and bounds the result. The header line is kept.
func codingReviewContextChannelBody(prevOutputs []string) string {
	var parts []string
	for _, item := range prevOutputs {
		if codingPrevOutputIsReviewContext(item) {
			parts = append(parts, strings.TrimSpace(item))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	body := strings.Join(parts, "\n\n")
	runes := []rune(body)
	if len(runes) > codingReviewContextChannelMaxRunes {
		body = string(runes[:codingReviewContextChannelMaxRunes])
	}
	return body
}

// appendCodingReviewContext writes the bounded review-round context whole so
// a 160-rune bullet clip cannot cut issue facts or the reply format.
func appendCodingReviewContext(b *strings.Builder, prevOutputs []string) {
	if b == nil {
		return
	}
	body := codingReviewContextChannelBody(prevOutputs)
	if body == "" {
		return
	}
	b.WriteString("\n\n")
	b.WriteString(body)
	b.WriteString("\n")
}

// codingPrevOutputIsProjectInstructions reports whether the entry is the
// project AGENTS.md / CLAUDE.md instructions block. It is written whole
// (bounded, and upgraded with task-relevant sections for long files) after the
// clipped bullet list, never crushed into a 160-rune bullet.
func codingPrevOutputIsProjectInstructions(item string) bool {
	return strings.HasPrefix(strings.TrimSpace(item), codingProjectInstructionsPrefix)
}

func codingDropProjectInstructionsEntries(prevOutputs []string) []string {
	if len(prevOutputs) == 0 {
		return prevOutputs
	}
	out := make([]string, 0, len(prevOutputs))
	for _, item := range prevOutputs {
		if codingPrevOutputIsProjectInstructions(item) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func codingProjectInstructionsChannelBody(projectPath, taskQuery string, prevOutputs []string) string {
	// With a known project path, disk is authoritative: render the task-aware
	// progressive view even when prevOutputs lacks the entry, and do not fall
	// back to a stale prevOutputs copy when the files were removed on disk.
	if strings.TrimSpace(projectPath) != "" {
		content, sources := renderCodingWorkbenchProjectInstructionsForTask(projectPath, taskQuery)
		if formatted := formatProjectInstructionsForContext(content, sources); formatted != "" {
			return formatted
		}
		return ""
	}
	var fallback string
	for _, item := range prevOutputs {
		if codingPrevOutputIsProjectInstructions(item) {
			fallback = strings.TrimSpace(item)
			break
		}
	}
	if fallback == "" {
		return ""
	}
	if utf8.RuneCountInString(fallback) > codingWorkbenchTaskProjectInstructionsMaxRunes {
		return truncateAgentDocRunes(fallback, codingWorkbenchTaskProjectInstructionsMaxRunes)
	}
	return fallback
}

func appendCodingProjectInstructions(b *strings.Builder, projectPath, taskQuery string, prevOutputs []string) {
	if b == nil {
		return
	}
	body := codingProjectInstructionsChannelBody(projectPath, taskQuery, prevOutputs)
	if body == "" {
		return
	}
	b.WriteString("\n\n## 项目指令\n")
	b.WriteString(body)
	b.WriteString("\n")
}

func codingTaskProjectInstructionQuery(task *TaskItem, reqCtx string) string {
	var parts []string
	if task != nil {
		if s := strings.TrimSpace(task.Title); s != "" {
			parts = append(parts, s)
		}
		// File paths are the strongest structural signal for section recall.
		if len(task.Files) > 0 {
			parts = append(parts, strings.Join(task.Files, " "))
		}
		if s := strings.TrimSpace(task.Description); s != "" {
			parts = append(parts, s)
		}
	}
	if s := strings.TrimSpace(reqCtx); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n")
}

// codingPrevOutputsForExecutorStep drops the sticky multi-step recipe before
// an executor call. The step context already names the current step and a
// titles-only outline. Planned and unplanned turns both use this. Sticky
// memory still returns the plan from prevOutputs.
func codingPrevOutputsForExecutorStep(prevOutputs []string) []string {
	return codingDropLabeledPrevOutputs(prevOutputs, codingActiveExecutionPlanPrefix)
}

// codingPrevOutputsForUnplannedTurn removes a sticky multi-step recipe from a
// follow-up that is not executing that plan, so the recipe does not consume a
// continuity slot. Remote prompts already omit it.
func codingPrevOutputsForUnplannedTurn(prevOutputs []string) []string {
	return codingPrevOutputsForExecutorStep(prevOutputs)
}

func codingSessionPlanBody(prevOutputs []string) string {
	return codingPromptChannelText(codingLabeledPrevOutputBody(prevOutputs, codingSessionPlanPrefix), codingSessionPlanMaxRunes)
}

const (
	codingPrevOutputFiller = iota
	codingPrevOutputCompleted
	codingPrevOutputProtected
)

// codingPrevOutputTrimClass decides what an in-loop trim may discard.
// The previous-turn result and the current understanding are the contract for
// a later step. Completed-step results are the measurements those steps just
// produced. Continuity lines, file lists, project instructions, the session
// plan, and the active execution plan are filler. Project instructions are
// re-rendered from disk through appendCodingProjectInstructions, so trimming
// their prevOutputs copy loses nothing. The session plan is rendered from
// this same slice, so a later step loses it only when a measurement needs
// the slot. The active plan is also removed before every executor call.
func codingPrevOutputTrimClass(item string) int {
	switch {
	case strings.HasPrefix(item, codingPreviousTurnResultPrefix),
		strings.HasPrefix(item, codingCurrentRequestUnderstandingPrefix):
		return codingPrevOutputProtected
	case strings.HasPrefix(item, codingCompletedStepResultPrefix):
		return codingPrevOutputCompleted
	default:
		return codingPrevOutputFiller
	}
}

// trimCodingPrevOutputs keeps the previous-turn result, the current
// understanding, and the newest completed steps inside the sticky cap.
// A tail cut drops those two channels once a full session slice is already at
// the cap, and the next step then re-runs a measurement it no longer has.
// Filler goes first, then the oldest completed steps. Relative order stays.
// A slice that already fits is returned unchanged.
func trimCodingPrevOutputs(prevOutputs []string) []string {
	return trimCodingPrevOutputsTo(prevOutputs, stickyCodingMemoryPrevOutputsMax)
}

// trimCodingPrevOutputsTo is trimCodingPrevOutputs with an explicit slot cap.
// Protected items are never dropped, so the result can be longer than max
// when those two channels alone exceed it. A non-positive cap drops everything.
func trimCodingPrevOutputsTo(prevOutputs []string, max int) []string {
	if max <= 0 {
		return nil
	}
	if len(prevOutputs) <= max {
		return prevOutputs
	}
	drop := make([]bool, len(prevOutputs))
	excess := len(prevOutputs) - max
	for _, want := range []int{codingPrevOutputFiller, codingPrevOutputCompleted} {
		if excess == 0 {
			break
		}
		for i, item := range prevOutputs {
			if excess == 0 {
				break
			}
			if drop[i] || codingPrevOutputTrimClass(item) != want {
				continue
			}
			drop[i] = true
			excess--
		}
	}
	out := make([]string, 0, max)
	for i, item := range prevOutputs {
		if !drop[i] {
			out = append(out, item)
		}
	}
	return out
}

const (
	codingSpawnPrevOutputsMax    = 3
	codingSpawnParentReqMaxRunes = 1500
	codingSpawnContextMaxRunes   = 2000
)

// codingPrevOutputsForSpawn copies the parent slice, then keeps the same
// protected channels as an in-loop trim inside the spawn budget. A raw tail
// keeps the previous user request and drops the current understanding, and
// once completed steps fill that tail it also drops the previous-turn
// deliverable. The copy happens before the trim so a child that already fits
// does not share the parent's slice header.
func codingPrevOutputsForSpawn(prevOutputs []string) []string {
	if len(prevOutputs) == 0 {
		return nil
	}
	copied := append([]string(nil), prevOutputs...)
	return trimCodingPrevOutputsTo(copied, codingSpawnPrevOutputsMax)
}

// codingSpawnCarryContext is the parent request and the spawn context as the
// child quotes them. Both are hard-cut. A recovery marker on either one tells
// the child to go search and re-measure work the parent already finished.
func codingSpawnCarryContext(parentReq, spawnContext string) string {
	var b strings.Builder
	if parentReq = codingPromptChannelText(parentReq, codingSpawnParentReqMaxRunes); parentReq != "" {
		b.WriteString("\n\n## Parent request context\n")
		b.WriteString(parentReq)
	}
	if spawnContext = codingPromptChannelText(spawnContext, codingSpawnContextMaxRunes); spawnContext != "" {
		b.WriteString("\n\n## Spawn context\n")
		b.WriteString(spawnContext)
	}
	return b.String()
}

func appendCodingSessionPlan(b *strings.Builder, prevOutputs []string) {
	if b == nil {
		return
	}
	plan := codingSessionPlanBody(prevOutputs)
	if plan == "" {
		return
	}
	b.WriteString("\n\n")
	b.WriteString(codingSessionPlanPrefix)
	b.WriteString(plan)
	b.WriteString("\n")
}

func appendCodingRequestUnderstanding(b *strings.Builder, prevOutputs []string) {
	if b == nil {
		return
	}
	understanding := codingStripOneRecoveryMarker(codingLabeledPrevOutputBody(prevOutputs, codingCurrentRequestUnderstandingPrefix))
	if understanding == "" {
		return
	}
	b.WriteString("\n\n## 本轮需求理解\n")
	b.WriteString(understanding)
	b.WriteString("\n")
}

func appendCodingHostAccountingNote(b *strings.Builder, prevOutputs []string) {
	if b == nil {
		return
	}
	note := codingHostAccountingBody(prevOutputs)
	if note == "" {
		return
	}
	b.WriteString("\n\n")
	b.WriteString(note)
	b.WriteString("\n")
}

func appendCodingCompletedStepResults(b *strings.Builder, prevOutputs []string) {
	if b == nil {
		return
	}
	for _, step := range codingCompletedStepBodies(prevOutputs) {
		b.WriteString("\n\n## 已完成步骤\n")
		b.WriteString(step)
		b.WriteString("\n")
	}
}

func appendCodingPriorDeliverable(message string, prevOutputs []string) string {
	return appendCodingPriorDeliverableWithContext(message, "", "", prevOutputs)
}

func appendCodingPriorDeliverableWithContext(message, projectPath, taskQuery string, prevOutputs []string) string {
	var b strings.Builder
	b.WriteString(message)
	// The session plan is context. It does not by itself make prior
	// measurements into input the model must not re-run.
	appendCodingProjectInstructions(&b, projectPath, taskQuery, prevOutputs)
	appendCodingSessionPlan(&b, prevOutputs)
	appendCodingRequestUnderstanding(&b, prevOutputs)
	appendCodingHostAccountingNote(&b, prevOutputs)
	appendCodingCompletedStepResults(&b, prevOutputs)
	appendCodingReviewContext(&b, prevOutputs)
	body := codingPreviousTurnResultBody(prevOutputs)
	if body == "" && len(codingCompletedStepBodies(prevOutputs)) == 0 {
		return b.String()
	}
	if body != "" {
		b.WriteString("\n\n## 上一轮交付\n")
		b.WriteString(body)
		b.WriteString("\n")
	}
	b.WriteString("\n\n")
	b.WriteString(codingPriorDeliverableInputRule)
	b.WriteString("\n")
	return b.String()
}

// codingEditsAreDocumentationOnly is true when every written path is documentation.
// The class is remoteCodingDocumentationPath. An empty edit set is not
// documentation-only, so a turn that wrote nothing keeps the existing gate.
func codingEditsAreDocumentationOnly(modified, created []string) bool {
	saw := false
	for _, path := range append(append([]string{}, modified...), created...) {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		saw = true
		if !remoteCodingDocumentationPath(path) {
			return false
		}
	}
	return saw
}

// relaxDocumentationOnlyVerification drops a missing verifier for documentation
// edits. A failed verifier stays failed. A non-documentation create or edit
// keeps the missing status.
func relaxDocumentationOnlyVerification(status codingSubAgentQualityStatus, summary string, modified, created []string) (codingSubAgentQualityStatus, string) {
	if status != codingSubAgentQualityMissing || !codingEditsAreDocumentationOnly(modified, created) {
		return status, summary
	}
	return codingSubAgentQualityNotNeeded, "documentation-only edits do not require a project verifier"
}

func summarizeSubAgentVerification(filesModified []string, commands []CodingSubAgentCommandResult, lastEditSeq uint64) (codingSubAgentQualityStatus, string) {
	if len(filesModified) == 0 {
		return codingSubAgentQualityNotNeeded, "未检测到文件修改，跳过命令验证要求。"
	}
	allVerificationCommands := filterSubAgentVerificationCommands(commands)
	unsafeVerificationCommands := filterUnsafeSubAgentVerificationCommands(commands)
	freshUnsafeVerificationCommands := filterFreshUnsafeSubAgentVerificationCommands(commands, lastEditSeq)
	verificationCommands := filterFreshSubAgentVerificationCommands(commands, lastEditSeq)
	// Only a *successful* unsafe verifier poisons the gate (redirected/||/piped
	// "pass"). A failed quoting/probe attempt must not hide a later clean compile.
	successfulFreshUnsafe := make([]CodingSubAgentCommandResult, 0, len(freshUnsafeVerificationCommands))
	for _, cmd := range freshUnsafeVerificationCommands {
		if cmd.Succeeded && !subAgentUnsafeVerificationWasRecovered(cmd, commands, lastEditSeq) {
			successfulFreshUnsafe = append(successfulFreshUnsafe, cmd)
		}
	}
	if len(successfulFreshUnsafe) > 0 {
		return codingSubAgentQualityMissing, fmt.Sprintf("verification command used failure-suppressing shell syntax (%d command(s)); rerun test/build/lint/typecheck without || fallback, pipe filters, output redirection, or extra commands after the verifier", len(successfulFreshUnsafe))
	}
	if len(verificationCommands) == 0 {
		if len(commands) == 0 {
			return codingSubAgentQualityMissing, "file changes detected but no bash verification command ran"
		}
		if len(allVerificationCommands) > 0 {
			return codingSubAgentQualityMissing, fmt.Sprintf("verification ran before the final edit (%d command(s)); rerun test/build/lint/typecheck after editing", len(allVerificationCommands))
		}
		if len(unsafeVerificationCommands) > 0 {
			return codingSubAgentQualityMissing, fmt.Sprintf("verification command used failure-suppressing shell syntax (%d command(s)); rerun test/build/lint/typecheck without || fallback, pipe filters, output redirection, or extra commands after the verifier", len(unsafeVerificationCommands))
		}
		return codingSubAgentQualityMissing, fmt.Sprintf("file changes detected; ran %d bash command(s), but none were test/build/lint/typecheck verification", len(commands))
	}
	var failed []CodingSubAgentCommandResult
	for _, cmd := range unresolvedFailedSubAgentCommands(verificationCommands) {
		if !cmd.Succeeded {
			failed = append(failed, cmd)
		}
	}
	if len(failed) > 0 {
		if len(failed) == 1 {
			return codingSubAgentQualityFailed, fmt.Sprintf("有 1 条验证命令未通过：%s", compactFailedVerificationCommandResults(failed))
		}
		return codingSubAgentQualityFailed, fmt.Sprintf("有 %d 条验证命令未通过：%s", len(failed), compactFailedVerificationCommandResults(failed))
	}
	// A failed command can be non-blocking for command accounting (for example,
	// `tree` missing before a chained build).  It still is not evidence that the
	// build/test portion ran: `&&` short-circuits the rest of that shell line.
	// Keep scaffold steps eligible for their existing MISSING -> NOT_NEEDED
	// relaxation, while implementation/build steps must rerun verification as a
	// standalone command.
	if !hasSuccessfulSubAgentVerificationCommand(verificationCommands) {
		return codingSubAgentQualityMissing, "verification command did not reach a successful build/test check; rerun the verifier separately without optional display/probe commands in the same && chain"
	}
	var empty []CodingSubAgentCommandResult
	for _, cmd := range verificationCommands {
		if cmd.Succeeded && subAgentVerificationOutputLooksEmpty(cmd) {
			empty = append(empty, cmd)
		}
	}
	if len(empty) > 0 {
		if len(empty) == 1 {
			return codingSubAgentQualityFailed, fmt.Sprintf("有 1 条验证命令未实际执行测试或检查：%s", compactSubAgentVerificationCommandList(empty))
		}
		return codingSubAgentQualityFailed, fmt.Sprintf("有 %d 条验证命令未实际执行测试或检查：%s", len(empty), compactSubAgentVerificationCommandList(empty))
	}
	var successful []CodingSubAgentCommandResult
	for _, cmd := range verificationCommands {
		if cmd.Succeeded {
			successful = append(successful, cmd)
		}
	}
	return codingSubAgentQualityPassed, fmt.Sprintf("已运行 %d 条有效 bash 验证命令，未检测到未解决错误：%s", len(successful), compactSubAgentVerificationCommandList(successful))
}

func subAgentUnsafeVerificationWasRecovered(unsafe CodingSubAgentCommandResult, commands []CodingSubAgentCommandResult, lastEditSeq uint64) bool {
	recovered := recoverUnsafeSubAgentVerificationCommand(unsafe.Command)
	if recovered == "" || unsafe.seq == 0 {
		return false
	}
	want := strings.Join(strings.Fields(recovered), " ")
	for _, command := range commands {
		if command.seq <= unsafe.seq || (lastEditSeq > 0 && command.seq < lastEditSeq) || !command.Succeeded {
			continue
		}
		if strings.EqualFold(strings.Join(strings.Fields(command.Command), " "), want) {
			return true
		}
	}
	return false
}

func hasSuccessfulSubAgentVerificationCommand(commands []CodingSubAgentCommandResult) bool {
	for _, cmd := range commands {
		if cmd.Succeeded {
			return true
		}
	}
	return false
}

func compactSubAgentVerificationCommandList(commands []CodingSubAgentCommandResult) string {
	if len(commands) == 0 {
		return ""
	}
	limit := codingSubAgentFailedVerificationSummaryMax
	if len(commands) < limit {
		limit = len(commands)
	}
	parts := make([]string, 0, limit+1)
	for _, command := range commands[:limit] {
		text := compactSubAgentCommandText(command.Command)
		if text == "" {
			text = "<empty command>"
		}
		parts = append(parts, "`"+escapeSubAgentInlineCode(text)+"`")
	}
	if remaining := len(commands) - limit; remaining > 0 {
		parts = append(parts, fmt.Sprintf("还有 %d 条未展开", remaining))
	}
	return strings.Join(parts, ", ")
}

func countFreshSubAgentVerificationAttempts(commands []CodingSubAgentCommandResult, lastEditSeq uint64) int {
	freshClean := filterFreshSubAgentVerificationCommands(commands, lastEditSeq)
	freshUnsafe := filterFreshUnsafeSubAgentVerificationCommands(commands, lastEditSeq)
	return len(freshClean) + len(freshUnsafe)
}

func filterFreshSubAgentVerificationCommands(commands []CodingSubAgentCommandResult, lastEditSeq uint64) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	filtered := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, cmd := range commands {
		if cmd.ExpectNonZero || !isSubAgentVerificationCommand(cmd.Command) {
			continue
		}
		if lastEditSeq > 0 && cmd.seq > 0 && cmd.seq < lastEditSeq {
			continue
		}
		filtered = append(filtered, cmd)
	}
	return filtered
}

func filterSubAgentVerificationCommands(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	filtered := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, cmd := range commands {
		if !cmd.ExpectNonZero && isSubAgentVerificationCommand(cmd.Command) {
			filtered = append(filtered, cmd)
		}
	}
	return filtered
}

func filterFreshUnsafeSubAgentVerificationCommands(commands []CodingSubAgentCommandResult, lastEditSeq uint64) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	filtered := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, cmd := range commands {
		if cmd.ExpectNonZero || !isUnsafeSubAgentVerificationCommand(cmd.Command) {
			continue
		}
		if lastEditSeq > 0 && cmd.seq > 0 && cmd.seq < lastEditSeq {
			continue
		}
		filtered = append(filtered, cmd)
	}
	return filtered
}

func filterUnsafeSubAgentVerificationCommands(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) == 0 {
		return nil
	}
	filtered := make([]CodingSubAgentCommandResult, 0, len(commands))
	for _, cmd := range commands {
		if !cmd.ExpectNonZero && isUnsafeSubAgentVerificationCommand(cmd.Command) {
			filtered = append(filtered, cmd)
		}
	}
	return filtered
}

// recoverableSubAgentVerificationCommand turns a successful but non-auditable
// display wrapper such as `g++ main.cpp 2>&1; echo "Exit code: $?"` into the
// exact verifier that the host should rerun. It intentionally accepts only an
// echo-style tail and only stderr-to-stdout merging; pipes, fallbacks, file
// redirection, and arbitrary follow-up commands remain ineligible.
func recoverableSubAgentVerificationCommand(commands []CodingSubAgentCommandResult, lastEditSeq uint64) string {
	command, _ := recoverableSubAgentVerification(commands, lastEditSeq)
	return command
}

// recoverableSubAgentVerification returns both the clean verifier and the
// working directory in which the unsafe wrapper actually ran. Replaying from
// the project root can change relative paths (for example `go test ./...` in
// a package subdirectory), turning a successful verification into an unrelated
// false failure.
func recoverableSubAgentVerification(commands []CodingSubAgentCommandResult, lastEditSeq uint64) (command, workingDir string) {
	all := recoverableSubAgentVerifications(commands, lastEditSeq)
	if len(all) == 0 {
		return "", ""
	}
	return all[0].command, all[0].workingDir
}

type recoveredSubAgentVerification struct {
	command    string
	workingDir string
}

func recoverableSubAgentVerifications(commands []CodingSubAgentCommandResult, lastEditSeq uint64) []recoveredSubAgentVerification {
	seen := make(map[string]struct{})
	var out []recoveredSubAgentVerification
	for i := len(commands) - 1; i >= 0; i-- {
		command := commands[i]
		// seq==0 is retained for legacy callers/tests that do not have an
		// event ledger. In a live ledger, however, an unsequenced command cannot
		// prove that it ran after the last edit and must not be replayed.
		if !command.Succeeded ||
			(lastEditSeq > 0 && (command.seq == 0 || command.seq < lastEditSeq)) ||
			!isUnsafeSubAgentVerificationCommand(command.Command) {
			continue
		}
		recovered := recoverUnsafeSubAgentVerificationCommand(command.Command)
		if recovered == "" {
			continue
		}
		key := strings.ToLower(strings.Join(strings.Fields(recovered), " ")) + "\x00" + command.WorkingDir
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, recoveredSubAgentVerification{command: recovered, workingDir: command.WorkingDir})
	}
	return out
}

func recoverSubAgentVerificationCommand(command string) string {
	fields := shellCommandFields(command)
	segment := make([]string, 0, len(fields))
	for i, field := range fields {
		token := normalizeShellCommandToken(field)
		if token == "" {
			continue
		}
		if isShellVerificationOutputRedirectionToken(token) {
			return ""
		}
		if shellCommandStartsAfterToken(token, segment) {
			if token != ";" && token != "&&" {
				return ""
			}
			if recovered := recoverSubAgentVerificationTail(segment, fields[i+1:]); recovered != "" {
				return recovered
			}
			return ""
		}
		segment = append(segment, token)
	}
	return ""
}

// recoverSubAgentVerificationTail turns `verifier [;|&& continuation...] ;
// display tail` into the clean verifier replayable by the host. The display
// tail must be an inert exit-status echo; the chain variant additionally
// keeps a legit compile->run continuation between the verifier and the
// display tail. Both reject pipes, fallbacks, redirections, and non-display
// follow-ups, and a tail without any display portion never rewrites the
// command.
func recoverSubAgentVerificationTail(segment []string, tail []string) string {
	if len(segment) == 0 || !isSubAgentVerificationCommandSegment(segment) {
		return ""
	}
	if subAgentVerificationRecoveryTailIsHarmless(tail) {
		candidate := strings.Join(stripShellRedirectionOnlyArgs(segment), " ")
		if candidate != "" && !isUnsafeSubAgentVerificationCommand(candidate) && isSubAgentVerificationCommand(candidate) {
			return candidate
		}
		return ""
	}
	// `verifier && compile->run continuation ; display tail` keeps the
	// verifier auditable: recover the chain without the display tail so
	// the host can replay it. Without this, a trailing `; echo $LASTEXITCODE`
	// left the whole wrapper unrecoverable and the later generic
	// post-loop build could not neutralize the poisoned audit.
	if candidate, ok := recoverSubAgentVerificationChainTail(segment, tail); ok {
		return candidate
	}
	return ""
}

// recoveredVerifierSegment records a verification segment together with the
// field index of the boundary that ended it, so recovery can tell which
// verifiers a boundary-level candidate already covers.
type recoveredVerifierSegment struct {
	segment  []string
	boundary int
}

// recoverUnsafeSubAgentVerificationCommand is the audit-time counterpart of
// recoverSubAgentVerificationCommand for commands already classified unsafe.
// Execution-time normalization keeps the stricter first-boundary recovery so
// non-unsafe commands always run exactly what the model wrote; at audit time a
// leading benign probe (e.g. `c++ --version;`) must not block recovery of the
// real verifier that a display tail masked (2026-09-15 T1: the c++ syntax-check
// wrapper stayed unrecoverable and poisoned an otherwise fully verified task).
// Pipes, fallbacks, background operators, redirections, or any non-benign
// segment still make the whole wrapper unrecoverable.
func recoverUnsafeSubAgentVerificationCommand(command string) string {
	fields := shellCommandFields(command)
	segment := make([]string, 0, len(fields))
	benignSoFar := true
	found := ""
	foundAt := -1
	var verifiers []recoveredVerifierSegment
	for i, field := range fields {
		token := normalizeShellCommandToken(field)
		if token == "" {
			continue
		}
		if isShellVerificationOutputRedirectionToken(token) {
			return ""
		}
		if shellCommandStartsAfterToken(token, segment) {
			if token != ";" && token != "&&" {
				return ""
			}
			if isSubAgentVerificationCommandSegment(segment) {
				verifiers = append(verifiers, recoveredVerifierSegment{segment: segment, boundary: i})
			}
			if benignSoFar {
				if recovered := recoverSubAgentVerificationTail(segment, fields[i+1:]); recovered != "" {
					if found == "" {
						found = recovered
						foundAt = i
					}
				}
			}
			if !isSubAgentVerificationCommandSegment(segment) && !subAgentVerificationProbeSegmentIsBenign(segment) {
				benignSoFar = false
			}
			segment = nil
			continue
		}
		segment = append(segment, token)
	}
	// Boundary recovery covers `verifier [&& continuation] ; display tail`.
	// A candidate found at one boundary can leave EARLIER verifiers uncovered
	// (`build ; echo exit=$? ; test ; echo exit2=$?` recovers `test` at the
	// last boundary while build's failure stays masked): prepend every earlier
	// verifier the candidate does not already contain so the replay reruns
	// every verifier fail-closed.
	if found != "" {
		var prepend [][]string
		for _, verifier := range verifiers {
			if verifier.boundary >= foundAt {
				continue
			}
			part := strings.Join(stripShellRedirectionOnlyArgs(verifier.segment), " ")
			if part == "" || strings.Contains(found, part) {
				continue
			}
			prepend = append(prepend, verifier.segment)
		}
		if len(prepend) == 0 {
			return found
		}
		// Prepending turns the candidate into `earlier... && found`; if that
		// joined chain does not validate, stay unrecoverable (conservative)
		// rather than returning a candidate that leaves verifiers uncovered.
		return joinRecoveredVerifierChain(append(prepend, []string{found}))
	}
	// When boundary recovery found nothing, a trailing verifier after benign
	// probes/display echoes determines the shell exit status on its own (the
	// earlier `;` made the command unsafe, but nothing masks the verifiers).
	// Recover ALL verification segments as one && chain: replaying only the
	// last one would hide an earlier verifier's masked failure (false green),
	// while the chain reruns every verifier fail-closed.
	if benignSoFar {
		if isSubAgentVerificationCommandSegment(segment) {
			verifiers = append(verifiers, recoveredVerifierSegment{segment: segment, boundary: len(fields)})
		}
		segments := make([][]string, 0, len(verifiers))
		for _, verifier := range verifiers {
			segments = append(segments, verifier.segment)
		}
		return joinRecoveredVerifierChain(segments)
	}
	return ""
}

// joinRecoveredVerifierChain joins every verification segment of an unsafe
// wrapper into one replayable && chain, dropping the benign probes and display
// echoes between them. The chain must itself be a clean, non-suppressing
// verification command.
func joinRecoveredVerifierChain(segments [][]string) string {
	if len(segments) == 0 {
		return ""
	}
	parts := make([]string, 0, len(segments))
	for _, seg := range segments {
		part := strings.Join(stripShellRedirectionOnlyArgs(seg), " ")
		if part == "" {
			return ""
		}
		parts = append(parts, part)
	}
	candidate := strings.Join(parts, " && ")
	if candidate == "" || isUnsafeSubAgentVerificationCommand(candidate) || !isSubAgentVerificationCommand(candidate) {
		return ""
	}
	return candidate
}

// subAgentVerificationProbeSegmentIsBenign reports whether a non-verification
// segment preceding the real verifier may be skipped during audit-time
// recovery. The probe is dropped from the recovered replay, so plain variable
// expansion ($VAR, $?) is harmless; command substitution ($(), ${}, backticks)
// and control metacharacters could hide side effects or mask the verifier's
// exit status and keep the whole wrapper unrecoverable.
func subAgentVerificationProbeSegmentIsBenign(segment []string) bool {
	for _, field := range segment {
		token := normalizeShellCommandToken(field)
		if token == "" {
			continue
		}
		if strings.ContainsAny(token, "|<>;&()") {
			return false
		}
		// The tokenizer splits `$(` / backticks into standalone "$" / "`"
		// fields; a lone one means command substitution, not a plain variable.
		if token == "$" || token == "`" ||
			strings.Contains(token, "$(") || strings.Contains(token, "${") {
			return false
		}
	}
	return true
}

// recoverSubAgentVerificationChainTail handles `verifier && continuation... ;
// display tail`: the display tail is an inert exit-status echo and the
// continuation is a legit compile->run chain, so replaying the chain without
// the display tail yields clean verification evidence. A display portion is
// mandatory: without it the command is not a masking wrapper, and rewriting
// benign `verifier ; run` separators would change what non-unsafe commands
// execute. Fallbacks, pipes, file redirection, and arbitrary follow-ups in
// the continuation keep the wrapper unrecoverable via the candidate-safety
// recheck.
func recoverSubAgentVerificationChainTail(segment []string, tail []string) (string, bool) {
	split := -1
	for i, field := range tail {
		if normalizeShellCommandToken(field) == ";" {
			split = i
			break
		}
	}
	if split < 0 {
		return "", false
	}
	continuation, display := tail[:split], tail[split+1:]
	if len(continuation) == 0 {
		return "", false
	}
	if !subAgentVerificationRecoveryTailIsHarmless(display) {
		return "", false
	}
	candidateFields := make([]string, 0, len(segment)+1+len(continuation))
	candidateFields = append(candidateFields, segment...)
	candidateFields = append(candidateFields, "&&")
	candidateFields = append(candidateFields, continuation...)
	candidate := strings.Join(stripShellRedirectionOnlyArgs(candidateFields), " ")
	if candidate != "" && !isUnsafeSubAgentVerificationCommand(candidate) && isSubAgentVerificationCommand(candidate) {
		return candidate, true
	}
	return "", false
}

func subAgentVerificationRecoveryTailIsHarmless(segment []string) bool {
	// A recovery candidate must have exactly one display-only command after
	// the verifier.  Looking at only the first post-verifier segment would
	// incorrectly bless `build; echo $?; rm -rf ...`: the clean rerun itself
	// is safe, but the original command contains an independently unsafe
	// follow-up and must remain an audit failure.
	for _, field := range segment {
		token := normalizeShellCommandToken(field)
		if isShellCommandBoundary(token) || isShellVerificationOutputRedirectionToken(token) {
			return false
		}
		// A quoted argument still permits command substitution. Recovery is only
		// for inert status display, so reject shell metasyntax rather than trying
		// to prove a display string has no side effects.
		if strings.ContainsAny(token, "`|;&<>") || strings.Contains(token, "$(") || strings.Contains(token, "${") {
			return false
		}
	}
	if subAgentVerificationRecoveryTailDisplaysExitStatus(segment) {
		return true
	}
	stripped := stripVerificationCommandPrefixes(segment)
	if len(stripped) == 0 || (len(stripped) == len(segment) && stripped[0] == segment[0]) {
		return false
	}
	return subAgentVerificationRecoveryTailDisplaysExitStatus(stripped)
}

func subAgentVerificationRecoveryTailDisplaysExitStatus(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	cmd := strings.ToLower(commandNameBase(normalizeShellCommandToken(segment[0])))
	switch cmd {
	case "echo", "write-output", "write-host", "printf":
		return subAgentVerificationTextShowsExitStatus(strings.Join(segment[1:], " "))
	case "exit":
		return false
	}
	// PowerShell `"exit=$LASTEXITCODE"` is a string expression, not a second
	// program. Only a single display token is eligible; `foo $LASTEXITCODE`
	// remains an extra command.
	if len(segment) != 1 {
		return false
	}
	token := normalizeShellCommandToken(segment[0])
	if !subAgentVerificationTextShowsExitStatus(token) {
		return false
	}
	if subAgentCommandLooksLikeExecutableRun(token) || isShellWrapperCommand(cmd) {
		return false
	}
	return !isSubAgentVerificationCommandSegment(segment)
}

func subAgentVerificationTextShowsExitStatus(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "$?") ||
		strings.Contains(lower, "$lastexitcode") ||
		strings.Contains(lower, "exit code") ||
		strings.Contains(lower, "exit_code") ||
		strings.Contains(lower, "exit status")
}

func (c *codingSubAgentCallbacks) recoverableVerification() (command, workingDir string) {
	all := c.recoverableVerifications()
	if len(all) == 0 {
		return "", ""
	}
	return all[0].command, all[0].workingDir
}

func (c *codingSubAgentCallbacks) recoverableVerifications() []recoveredSubAgentVerification {
	if c == nil {
		return nil
	}
	return recoverableSubAgentVerifications(c.getCommandsRun(), c.lastEditSequence())
}

// normalizeSubAgentVerificationCommandForExecution mirrors the host's
// Windows compile→run repair before the command reaches PowerShell/cmd. The
// command ledger can therefore distinguish the model's text from the command
// whose exit status we actually observed, preventing false quality failures
// caused by a safe host-side normalization.
func normalizeSubAgentVerificationCommandForExecution(command string) string {
	if runtime.GOOS == "windows" {
		command = rewriteWindowsCompileThenRunSemicolon(command)
	}
	if recovered := recoverSubAgentVerificationCommand(command); recovered != "" {
		return recovered
	}
	return command
}

func isUnsafeSubAgentVerificationCommand(command string) bool {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	// Shell safety rules apply to actual build/test/lint/typecheck (or project
	// acceptance-run) commands.  A git status/diff self-check may legitimately
	// use a semicolon to run its two read-only probes, and must be handled by the
	// dedicated diff-self-check gate instead of poisoning verification evidence.
	return normalized != "" && commandContainsSubAgentVerificationSegment(normalized) && suppressesVerificationFailure(normalized)
}

func commandContainsSubAgentVerificationSegment(command string) bool {
	for _, segment := range shellCommandSegments(command) {
		if isSubAgentVerificationCommandSegment(segment) {
			return true
		}
	}
	return false
}

func isSubAgentVerificationCommand(command string) bool {
	if pythonVerifyDriverIsCommand(command) {
		return true
	}
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" || suppressesVerificationFailure(normalized) {
		return false
	}
	for _, segment := range shellCommandSegments(normalized) {
		if isSubAgentVerificationCommandSegment(segment) {
			return true
		}
	}
	return false
}

func suppressesVerificationFailure(normalizedCommand string) bool {
	fields := shellCommandFields(normalizedCommand)
	var segment []string
	sawVerification := false
	lastCompilerOutput := ""
	flushSegment := func() {
		if isSubAgentVerificationCommandSegment(segment) {
			sawVerification = true
			if out := cCompilerOutputBinary(segment); out != "" {
				lastCompilerOutput = out
			}
		}
		segment = nil
	}
	compileThenRunOK := func(next []string) bool {
		return verificationChainMayContinue(lastCompilerOutput, next)
	}
	for i := 0; i < len(fields); i++ {
		token := normalizeShellCommandToken(fields[i])
		if token == "" {
			continue
		}
		if shellCommandStartsAfterToken(token, segment) {
			flushSegment()
			if sawVerification && token == "||" && i+1 < len(fields) {
				return true
			}
			if sawVerification && token == "|" && i+1 < len(fields) {
				return true
			}
			if sawVerification && token == "&&" && i+1 < len(fields) {
				if !compileThenRunOK(commandSegmentFields(fields[i+1:])) {
					return true
				}
			}
			if sawVerification && token == "&" && i+1 < len(fields) {
				return true
			}
			if sawVerification && token == ";" && i+1 < len(fields) {
				if !compileThenRunOK(commandSegmentFields(fields[i+1:])) {
					return true
				}
			}
			continue
		}
		if isShellVerificationOutputRedirectionToken(token) {
			if sawVerification || isSubAgentVerificationCommandSegment(segment) {
				return true
			}
		}
		segment = append(segment, token)
	}
	flushSegment()
	return false
}

func shellCommandSegments(command string) [][]string {
	fields := shellCommandFields(command)
	segments := make([][]string, 0, 1)
	current := make([]string, 0, len(fields))
	for _, field := range fields {
		token := normalizeShellCommandToken(field)
		if token == "" {
			continue
		}
		if shellCommandStartsAfterToken(token, current) {
			if len(current) > 0 {
				segments = append(segments, current)
				current = nil
			}
			continue
		}
		current = append(current, token)
	}
	if len(current) > 0 {
		segments = append(segments, current)
	}
	return segments
}

func isSubAgentVerificationCommandSegment(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	segment = stripVerificationCommandPrefixes(segment)
	if len(segment) == 0 {
		return false
	}
	cmd := commandNameBase(segment[0])
	// Ignore pure shell redirections such as 2>&1 so `make 2>&1` / `g++ ... 2>&1`
	// still count as build/compile verification (common on remote ssh_bash).
	args := stripShellRedirectionOnlyArgs(segment[1:])
	if hasInteractiveVerificationArg(args) {
		return false
	}
	if cmd == "test" && subAgentCommandTokenLooksLikePath(segment[0]) {
		return false
	}
	switch cmd {
	case "go":
		return goRunsVerification(args)
	case "cargo":
		return cargoRunsVerification(args)
	case "swift":
		return swiftRunsVerification(args)
	case "zig":
		return zigRunsVerification(args)
	case "stack":
		return stackRunsVerification(args)
	case "cabal":
		return cabalRunsVerification(args)
	case "lein":
		return leinRunsVerification(args)
	case "clojure", "clj":
		return clojureRunsVerification(args)
	case "bb":
		return babashkaRunsVerification(args)
	case "sbt":
		return sbtRunsVerification(args)
	case "mill":
		return millRunsVerification(args)
	case "dune":
		return duneRunsVerification(args)
	case "opam":
		return opamRunsVerification(args)
	case "npm", "pnpm", "yarn":
		return packageManagerRunsVerification(args)
	case "npx", "pnpx", "yarnx":
		return verificationRunnerCommandFromArgs(args)
	case "corepack":
		return corepackRunsVerification(args)
	case "node":
		// node --test / node -e suites, or running a project script for acceptance.
		if nodeRunsVerification(args) {
			return true
		}
		return len(args) >= 1 && subAgentCommandLooksLikeRunnableScript(args[0], ".js", ".mjs", ".cjs", ".ts")
	case "bun":
		return bunRunsVerification(args)
	case "deno":
		return denoRunsVerification(args)
	case "dart":
		return dartRunsVerification(args)
	case "flutter":
		return flutterRunsVerification(args)
	case "mix":
		return mixRunsVerification(args)
	case "python", "python3", "py":
		// -m pytest/unittest… is verification; so is running a project script
		// (acceptance steps like `python3 main.py`).
		if len(args) >= 2 && args[0] == "-m" && isVerificationRunnerCommand(args[1], args[2:]) {
			return true
		}
		return len(args) >= 1 && subAgentCommandLooksLikeRunnableScript(args[0], ".py")
	case "pytest", "phpunit", "pest", "phpstan", "psalm", "rspec", "rubocop", "jest", "vitest", "eslint", "tsc":
		return isVerificationRunnerCommand(cmd, args)
	case "make", "mingw32-make", "gmake":
		return makeRunsVerification(args)
	case "just":
		return justRunsVerification(args)
	case "task", "go-task":
		return taskRunnerRunsVerification(args)
	case "mage":
		return mageRunsVerification(args)
	case "bazel", "bazelisk":
		return bazelRunsVerification(args)
	case "pants":
		return pantsRunsVerification(args)
	case "buck2":
		return buckRunsVerification(args)
	case "mvn", "mvnw":
		return mavenRunsVerification(args)
	case "gradle", "gradlew":
		return gradleRunsVerification(args)
	case "cmake":
		return cmakeRunsVerification(args)
	case "ctest":
		return ctestRunsVerification(args)
	case "ninja", "ninja-build":
		return ninjaRunsVerification(args)
	case "cc", "gcc", "g++", "c++", "clang", "clang++", "cl", "cl.exe":
		return cCompilerRunsVerification(args)
	case "dotnet":
		return dotnetRunsVerification(args)
	case "composer":
		return composerRunsVerification(args)
	case "uv", "uvx":
		return uvRunsVerification(args)
	case "poetry", "pipenv", "hatch", "pdm", "rye":
		return pythonProjectToolRunsVerification(cmd, args)
	case "bundle", "bundler":
		return bundleRunsVerification(args)
	case "rails":
		return railsRunsVerification(args)
	case "rake":
		return rakeRunsVerification(args)
	}
	// Project-relative binary runs are acceptance verification (e.g. `./sysinfo`).
	// Path-installed tools (./vendor/bin/phpunit) are recognized by basename.
	// Mutating path tools (php-cs-fixer fix) and system binaries (/bin/rm) must not count.
	if tok := strings.TrimSpace(normalizeShellCommandToken(segment[0])); subAgentCommandLooksLikeExecutableRun(tok) {
		return pathExecutableRunsVerification(tok, commandNameBase(tok), args)
	}
	return cmd == "test" || isVerificationRunnerCommand(cmd, args)
}

func subAgentCommandTokenLooksLikePath(token string) bool {
	token = strings.TrimSpace(normalizeShellCommandToken(token))
	if token == "" {
		return false
	}
	if strings.HasPrefix(token, "./") || strings.HasPrefix(token, "../") || strings.HasPrefix(token, "/") || strings.HasPrefix(token, `.\`) || strings.HasPrefix(token, `..\`) {
		return true
	}
	return len(token) >= 3 && token[1] == ':' && (token[2] == '\\' || token[2] == '/')
}

// subAgentCommandIsProjectRelativeExecutable reports ./foo or ../foo style tokens
// (including Windows .\ / ..\). These are the safe acceptance-run form used by
// plan steps like `cd project && ./sysinfo`.
func subAgentCommandIsProjectRelativeExecutable(token string) bool {
	token = strings.TrimSpace(normalizeShellCommandToken(token))
	if token == "" || strings.HasSuffix(token, "/") || strings.HasSuffix(token, `\`) {
		return false
	}
	return strings.HasPrefix(token, "./") || strings.HasPrefix(token, "../") ||
		strings.HasPrefix(token, `.\`) || strings.HasPrefix(token, `..\`)
}

// subAgentCommandLooksLikeExecutableRun reports path-like shell tokens that may
// be treated as runnable programs. Bare names like "make" are handled by the
// named switch cases, not here.
func subAgentCommandLooksLikeExecutableRun(token string) bool {
	token = strings.TrimSpace(normalizeShellCommandToken(token))
	if token == "" || strings.ContainsAny(token, " \t") {
		return false
	}
	if strings.HasSuffix(token, "/") || strings.HasSuffix(token, `\`) {
		return false
	}
	return subAgentCommandTokenLooksLikePath(token)
}

// pathExecutableRunsVerification decides whether a path-like binary invocation
// counts as verification/acceptance evidence.
//
// Order matters:
//  1. Known runners by basename (phpunit, psalm, eslint…) with their arg rules
//  2. Reject help/list/mutating invocations
//  3. Accept project-relative bare binaries (./sysinfo)
//  4. Accept absolute project build binaries (/home/.../build/sysinfo) — common
//     on remote coding hosts — but never system paths like /bin/rm.
func pathExecutableRunsVerification(token, base string, args []string) bool {
	base = strings.TrimSpace(strings.ToLower(base))
	if base == "" {
		return false
	}
	// ./vendor/bin/phpunit, ./node_modules/.bin/eslint, /path/to/phpunit, etc.
	if isVerificationRunnerCommand(base, args) {
		return true
	}
	if hasNonExecutingVerificationArg(base, args) || hasMutatingVerificationArg(args) {
		return false
	}
	if pathExecutableArgsLookMutating(args) {
		return false
	}
	// Bare acceptance runs: ./sysinfo or absolute project build outputs.
	// System tools must never satisfy the verification gate by accident.
	return subAgentCommandIsProjectRelativeExecutable(token) ||
		subAgentCommandLooksLikeProjectBuildBinary(token, args)
}

// subAgentCommandLooksLikeProjectBuildBinary reports paths to a built project
// binary, e.g. /home/sysinfo12/build/sysinfo12 or D:\proj\build\app.exe.
//
// Tight on purpose: only build/dist/out (and project-local bin/) trees count.
// Arbitrary /home/foo, /tmp/bar, or C:\Windows\...\.exe must never pass.
func subAgentCommandLooksLikeProjectBuildBinary(token string, args []string) bool {
	token = strings.TrimSpace(normalizeShellCommandToken(token))
	if token == "" || strings.ContainsAny(token, " \t") {
		return false
	}
	// Acceptance runs are bare invocations (no subcommands). Flags like --help
	// are filtered earlier; any remaining args are treated as non-verify.
	if len(stripShellRedirectionOnlyArgs(args)) > 0 {
		return false
	}
	lower := strings.ToLower(token)
	base := pathpkg.Base(token)
	if base == "" || base == "/" || base == "." || base == ".." ||
		base == "\\" || strings.EqualFold(base, token) && !strings.ContainsAny(token, `/\`) {
		return false
	}

	// Windows drive path: only project build trees, never System32 etc.
	if len(token) >= 3 && token[1] == ':' && (token[2] == '\\' || token[2] == '/') {
		if strings.Contains(lower, `\windows\`) || strings.Contains(lower, `/windows/`) ||
			strings.Contains(lower, `\system32\`) || strings.Contains(lower, `\syswow64\`) ||
			strings.Contains(lower, `\program files`) {
			return false
		}
		return strings.Contains(lower, `\build\`) || strings.Contains(lower, "/build/") ||
			strings.Contains(lower, `\dist\`) || strings.Contains(lower, "/dist/") ||
			strings.Contains(lower, `\out\`) || strings.Contains(lower, "/out/") ||
			strings.Contains(lower, `\bin\`) || strings.Contains(lower, "/bin/")
	}

	if !strings.HasPrefix(token, "/") {
		return false
	}
	// System locations never count (even if they contain "bin").
	for _, prefix := range []string{
		"/bin/", "/sbin/", "/usr/bin/", "/usr/sbin/", "/usr/local/bin/",
		"/lib/", "/lib64/", "/usr/lib/", "/dev/", "/proc/", "/sys/", "/etc/",
	} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	// Project build/output trees only (remote CMake/Make layout).
	return strings.Contains(lower, "/build/") ||
		strings.Contains(lower, "/dist/") ||
		strings.Contains(lower, "/out/") ||
		// project-local bin, not /usr/bin (already rejected by prefix list)
		(strings.Contains(lower, "/bin/") && (strings.HasPrefix(lower, "/home/") ||
			strings.HasPrefix(lower, "/tmp/") || strings.HasPrefix(lower, "/var/tmp/") ||
			strings.HasPrefix(lower, "/opt/")))
}

// pathExecutableArgsLookMutating catches subcommands that rewrite the tree when
// invoked via a path (./vendor/bin/php-cs-fixer fix). Flag forms like --fix are
// handled by hasMutatingVerificationArg.
func pathExecutableArgsLookMutating(args []string) bool {
	if len(args) == 0 {
		return false
	}
	first := strings.Trim(strings.ToLower(normalizeShellExecutableToken(args[0])), `"'`)
	if first == "" || strings.HasPrefix(first, "-") {
		return false
	}
	switch first {
	case "fix", "format", "fmt", "install", "update", "init", "alter",
		"add", "remove", "require", "write", "apply", "migrate":
		return true
	default:
		return false
	}
}

// subAgentCommandLooksLikeRunnableScript reports script file arguments passed to
// interpreters (main.py, app.js). Extensions are matched case-insensitively.
func subAgentCommandLooksLikeRunnableScript(token string, exts ...string) bool {
	token = strings.TrimSpace(normalizeShellCommandToken(token))
	if token == "" {
		return false
	}
	lower := strings.ToLower(token)
	for _, ext := range exts {
		ext = strings.ToLower(strings.TrimSpace(ext))
		if ext != "" && strings.HasSuffix(lower, ext) {
			return true
		}
	}
	// Path-like tokens without known extension still count (python path/to/tool).
	return subAgentCommandTokenLooksLikePath(token)
}

func commandNameBase(token string) string {
	normalized := normalizeShellExecutableToken(token)
	normalized = strings.ReplaceAll(normalized, "\\", "/")
	normalized = strings.TrimPrefix(normalized, "./")
	if idx := strings.LastIndex(normalized, "/"); idx >= 0 {
		normalized = normalized[idx+1:]
	}
	return normalized
}

func stripVerificationCommandPrefixes(segment []string) []string {
	for len(segment) > 0 {
		raw := normalizeShellExecutableToken(segment[0])
		// Path-qualified prefixes (/usr/bin/env, /usr/bin/timeout) are the same
		// prefix. Judge the program name, not the directory.
		base := commandNameBase(segment[0])
		switch {
		case isShellEnvAssignment(raw):
			segment = segment[1:]
			continue
		case base == "env":
			segment = stripEnvCommandPrefix(segment[1:])
			continue
		case base == "cross-env" || base == "cross-env-shell" || base == "time":
			segment = segment[1:]
			continue
		case base == "timeout" || base == "gtimeout":
			segment = stripTimeoutCommandPrefix(segment[1:])
			continue
		case base == "cmd":
			segment = stripCmdCommandPrefix(segment[1:])
			continue
		}
		break
	}
	return segment
}

func stripCmdCommandPrefix(args []string) []string {
	for i := 0; i < len(args); i++ {
		arg := normalizeShellExecutableToken(args[i])
		switch arg {
		case "/c", "-c":
			return shellCommandFields(strings.Join(args[i+1:], " "))
		case "/k", "-k":
			return nil
		}
		if strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "-") {
			continue
		}
		return args[i:]
	}
	return nil
}

func stripTimeoutCommandPrefix(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--":
			args = args[1:]
			break
		case timeoutOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	if len(args) == 0 {
		return args
	}
	// GNU timeout syntax is: timeout [OPTION] DURATION COMMAND [ARG]...
	return args[1:]
}

func timeoutOptionConsumesValue(arg string) bool {
	switch arg {
	case "-k", "--kill-after", "-s", "--signal":
		return true
	}
	return false
}

func stripEnvCommandPrefix(args []string) []string {
	for len(args) > 0 {
		arg := args[0]
		switch {
		case isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case envOptionConsumesValue(arg) || envLoweredChdirTakesDirectory(arg, args):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func isShellEnvAssignment(token string) bool {
	if strings.HasPrefix(token, "$") {
		return false
	}
	name, _, ok := strings.Cut(token, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9' && i > 0) || r == '_' {
			continue
		}
		return false
	}
	return true
}

func packageManagerRunsVerification(args []string) bool {
	args = stripPackageManagerOptions(args)
	if len(args) == 0 {
		return false
	}
	if args[0] == "workspace" && len(args) > 2 {
		args = args[2:]
	}
	if args[0] == "workspaces" && len(args) > 2 && args[1] == "foreach" {
		return yarnWorkspacesForeachRunsVerification(args[2:])
	}
	if len(args) == 0 {
		return false
	}
	if hasMutatingVerificationArg(args) {
		return false
	}
	if isVerificationScriptName(args[0]) {
		return true
	}
	if args[0] == "run" && len(args) > 1 {
		scriptArgs := stripPackageManagerOptions(args[1:])
		return len(scriptArgs) > 0 && isVerificationScriptName(scriptArgs[0])
	}
	if (args[0] == "exec" || args[0] == "dlx") && len(args) > 1 {
		return verificationRunnerCommandFromArgs(args[1:])
	}
	if verificationRunnerCommandFromArgs(args) {
		return true
	}
	return false
}

func yarnWorkspacesForeachRunsVerification(args []string) bool {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case yarnWorkspacesForeachOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	if len(args) == 0 {
		return false
	}
	if args[0] == "run" && len(args) > 1 {
		scriptArgs := stripPackageManagerOptions(args[1:])
		return len(scriptArgs) > 0 && isVerificationScriptName(scriptArgs[0]) && !hasMutatingVerificationArg(scriptArgs)
	}
	if args[0] == "exec" && len(args) > 1 {
		return verificationRunnerCommandFromArgs(args[1:])
	}
	return false
}

func yarnWorkspacesForeachOptionConsumesValue(arg string) bool {
	switch arg {
	case "--from", "--include", "--exclude", "--since", "--jobs", "-j":
		return true
	}
	return false
}
func stripPackageManagerOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case packageManagerOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func packageManagerOptionConsumesValue(arg string) bool {
	switch arg {
	case "-w", "--workspace", "--filter", "-f", "-c", "--cwd", "--dir", "--prefix", "--registry", "--cache", "--config", "--userconfig":
		return true
	}
	return false
}

func corepackRunsVerification(args []string) bool {
	args = stripPackageManagerOptions(args)
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "npm", "pnpm", "yarn":
		return packageManagerRunsVerification(args[1:])
	case "npx", "pnpx", "yarnx":
		return verificationRunnerCommandFromArgs(args[1:])
	}
	return false
}

func uvRunsVerification(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if verificationRunnerCommandFromArgs(args) {
		return true
	}
	if args[0] == "run" && len(args) > 1 {
		runArgs := args[1:]
		return verificationRunnerCommandFromArgs(runArgs) || verificationScriptInvocationRunsVerification(runArgs)
	}
	return false
}

func pythonProjectToolRunsVerification(cmd string, args []string) bool {
	if len(args) == 0 {
		return false
	}
	args = stripVerificationRunnerOptions(args)
	if len(args) == 0 {
		return false
	}
	switch cmd {
	case "poetry", "pdm":
		if firstArgIn(args, "check") {
			return true
		}
	case "hatch":
		if firstArgIn(args, "test") {
			return true
		}
	case "rye":
		if verificationScriptInvocationRunsVerification(args) {
			return true
		}
	}
	if args[0] == "run" && len(args) > 1 {
		runArgs := args[1:]
		return verificationRunnerCommandFromArgs(runArgs) || verificationScriptInvocationRunsVerification(runArgs)
	}
	return false
}

func bundleRunsVerification(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if verificationRunnerCommandFromArgs(args) || verificationScriptInvocationRunsVerification(args) {
		return true
	}
	if args[0] == "exec" && len(args) > 1 {
		execArgs := args[1:]
		return verificationRunnerCommandFromArgs(execArgs) || verificationScriptInvocationRunsVerification(execArgs)
	}
	return false
}

func composerRunsVerification(args []string) bool {
	args = stripComposerOptions(args)
	if len(args) == 0 {
		return false
	}
	if verificationRunnerCommandFromArgs(args) || verificationScriptInvocationRunsVerification(args) {
		return true
	}
	switch normalizeShellExecutableToken(args[0]) {
	case "run", "run-script":
		if len(args) <= 1 {
			return false
		}
		scriptArgs := stripComposerOptions(args[1:])
		return verificationRunnerCommandFromArgs(scriptArgs) || verificationScriptInvocationRunsVerification(scriptArgs)
	case "exec":
		return len(args) > 1 && verificationRunnerCommandFromArgs(args[1:])
	}
	return false
}

func stripComposerOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case composerOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "--working-dir="), strings.HasPrefix(arg, "--ignore-platform-req="):
			args = args[1:]
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func composerOptionConsumesValue(arg string) bool {
	switch arg {
	case "-d", "--working-dir", "--ignore-platform-req":
		return true
	}
	return false
}

func isVerificationScriptName(name string) bool {
	if isWatchVerificationScriptName(name) {
		return false
	}
	switch name {
	case "test", "tests", "unit", "units", "integration", "e2e", "ci", "verify", "validate", "validation", "check", "checks", "build", "lint", "vet", "typecheck", "type-check":
		return true
	}
	return strings.HasPrefix(name, "test:") ||
		strings.HasPrefix(name, "unit:") ||
		strings.HasPrefix(name, "integration:") ||
		strings.HasPrefix(name, "e2e:") ||
		strings.HasPrefix(name, "ci:") ||
		strings.HasPrefix(name, "verify:") ||
		strings.HasPrefix(name, "validate:") ||
		strings.HasPrefix(name, "validation:") ||
		strings.HasPrefix(name, "check:") ||
		strings.HasPrefix(name, "build:") ||
		strings.HasPrefix(name, "lint:") ||
		strings.HasPrefix(name, "typecheck:") ||
		strings.HasPrefix(name, "type-check:")
}

func verificationScriptInvocationRunsVerification(args []string) bool {
	return len(args) > 0 && isVerificationScriptName(args[0]) && !hasMutatingVerificationArg(args)
}

func isWatchVerificationScriptName(name string) bool {
	for _, part := range strings.FieldsFunc(name, func(r rune) bool {
		return r == ':' || r == '-' || r == '_' || r == '.'
	}) {
		if part == "watch" {
			return true
		}
	}
	return false
}

func verificationRunnerCommandFromArgs(args []string) bool {
	args = stripVerificationRunnerOptions(args)
	if len(args) == 0 {
		return false
	}
	return isVerificationRunnerCommand(args[0], args[1:])
}

func stripVerificationRunnerOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case verificationRunnerOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func verificationRunnerOptionConsumesValue(arg string) bool {
	switch arg {
	case "-p", "--package", "--with", "--from", "--python", "--project", "--directory", "--cwd", "--env-file", "--config-file":
		return true
	}
	return false
}

func isVerificationRunnerCommand(name string, args []string) bool {
	cmd := commandNameBase(name)
	if hasNonExecutingVerificationArg(cmd, args) || hasMutatingVerificationArg(args) || (cmd == "rubocop" && hasRubocopAutoCorrectArg(args)) {
		return false
	}
	switch cmd {
	case "rails":
		return railsRunsVerification(args)
	case "rake":
		return rakeRunsVerification(args)
	case "ruff":
		return firstArgIn(args, "check")
	case "golangci-lint":
		return len(args) == 0 || firstArgIn(args, "run")
	case "pyre":
		return len(args) == 0 || firstArgIn(args, "check")
	case "prettier":
		return prettierRunsVerification(args)
	case "biome":
		return biomeRunsVerification(args)
	case "turbo", "turbo.exe":
		return turboRunsVerification(args)
	case "nx":
		return nxRunsVerification(args)
	case "mypy", "pyright", "basedpyright", "staticcheck", "revive":
		return true
	}
	return isVerificationRunner(name)
}

func railsRunsVerification(args []string) bool {
	return firstArgIn(args, "test")
}

func rakeRunsVerification(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, arg := range args {
		normalized := normalizeShellExecutableToken(arg)
		if strings.HasPrefix(normalized, "-") || isShellEnvAssignment(normalized) {
			continue
		}
		return isRakeVerificationTask(normalized)
	}
	return false
}

func isRakeVerificationTask(task string) bool {
	task = strings.TrimSpace(task)
	if task == "" {
		return false
	}
	return task == "test" || task == "spec" || task == "cucumber" ||
		strings.HasPrefix(task, "test:") ||
		strings.HasPrefix(task, "spec:") ||
		strings.HasPrefix(task, "cucumber:")
}

func swiftRunsVerification(args []string) bool {
	return firstArgIn(args, "test", "build")
}

func verificationChainMayContinue(lastCompilerOutput string, next []string) bool {
	return isSubAgentVerificationCommandSegment(next) || segmentRunsNamedBinary(next, lastCompilerOutput)
}

// rewriteWindowsCompileThenRunSemicolon turns `cl ... ; .\hello.exe` into
// `cl ... && .\hello.exe` so PowerShell 5.1 / cmd.exe cannot hide a failed
// compile behind a leftover binary. Independent probes (`where a ; where b`)
// and unsafe tails (`go test ; echo done`) stay on `;`.
func rewriteWindowsCompileThenRunSemicolon(command string) string {
	if prefix, inner, suffix, ok := splitWindowsShellWrapperPayload(command); ok {
		rewritten := rewriteWindowsCompileThenRunSemicolon(inner)
		if rewritten == inner {
			return command
		}
		return prefix + rewritten + suffix
	}
	indexes := unquotedSemicolonIndexes(command)
	if len(indexes) == 0 {
		return command
	}
	var b strings.Builder
	last := 0
	changed := false
	for _, idx := range indexes {
		leftSegs := shellCommandSegments(command[last:idx])
		right := commandSegmentFields(shellCommandFields(command[idx+1:]))
		replace := false
		if len(leftSegs) > 0 {
			left := leftSegs[len(leftSegs)-1]
			if isSubAgentVerificationCommandSegment(left) {
				replace = verificationChainMayContinue(cCompilerOutputBinary(left), right)
			}
		}
		b.WriteString(command[last:idx])
		if replace {
			b.WriteString("&&")
			changed = true
		} else {
			b.WriteByte(';')
		}
		last = idx + 1
	}
	if !changed {
		return command
	}
	b.WriteString(command[last:])
	return b.String()
}

func splitWindowsShellWrapperPayload(command string) (prefix, inner, suffix string, ok bool) {
	if prefix, inner, suffix, ok = splitPrefixedWindowsPayload(command, []string{
		"cmd.exe /d /s /c",
		"cmd /d /s /c",
		"cmd.exe /c",
		"cmd /c",
	}); ok {
		return prefix, inner, suffix, true
	}
	return splitPowerShellCommandPayload(command)
}

func splitPrefixedWindowsPayload(command string, prefixes []string) (prefix, inner, suffix string, ok bool) {
	left := strings.TrimLeft(command, " \t")
	if left == "" {
		return "", "", "", false
	}
	pad := command[:len(command)-len(left)]
	lower := strings.ToLower(left)
	for _, p := range prefixes {
		if !strings.HasPrefix(lower, p) {
			continue
		}
		rest := left[len(p):]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			continue
		}
		inner = strings.TrimLeft(rest, " \t")
		prefix = pad + left[:len(left)-len(inner)]
		if q, body, endq, quoted := unquoteWindowsPayloadOnce(inner); quoted {
			return prefix + q, body, endq, true
		}
		return prefix, inner, "", true
	}
	return "", "", "", false
}

func splitPowerShellCommandPayload(command string) (prefix, inner, suffix string, ok bool) {
	left := strings.TrimLeft(command, " \t")
	lower := strings.ToLower(left)
	if !strings.HasPrefix(lower, "powershell") && !strings.HasPrefix(lower, "pwsh") {
		return "", "", "", false
	}
	idx, flagLen := indexPowerShellCommandFlag(left)
	if idx < 0 {
		return "", "", "", false
	}
	pad := command[:len(command)-len(left)]
	rest := strings.TrimLeft(left[idx+flagLen:], " \t")
	prefix = pad + left[:len(left)-len(rest)]
	if q, body, endq, quoted := unquoteWindowsPayloadOnce(rest); quoted {
		return prefix + q, body, endq, true
	}
	return prefix, rest, "", true
}

func indexPowerShellCommandFlag(s string) (int, int) {
	lower := strings.ToLower(s)
	var quote rune
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			i += size
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			i += size
			continue
		}
		if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
			rest := lower[i:]
			for _, flag := range []string{"-command", "/command", "-c", "/c"} {
				if !strings.HasPrefix(rest, flag) {
					continue
				}
				after := i + len(flag)
				if after == len(s) || s[after] == ' ' || s[after] == '\t' || s[after] == '"' || s[after] == '\'' {
					return i, len(flag)
				}
			}
		}
		i += size
	}
	return -1, 0
}

func unquoteWindowsPayloadOnce(s string) (q, body, endq string, ok bool) {
	if len(s) < 2 {
		return "", s, "", false
	}
	if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[:1], s[1 : len(s)-1], s[len(s)-1:], true
	}
	return "", s, "", false
}

func unquotedSemicolonIndexes(command string) []int {
	var out []int
	var quote rune
	for i := 0; i < len(command); {
		r, size := utf8.DecodeRuneInString(command[i:])
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			i += size
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			i += size
			continue
		}
		if r == ';' {
			out = append(out, i)
		}
		i += size
	}
	return out
}

func cCompilerOutputBinary(segment []string) string {
	segment = stripVerificationCommandPrefixes(segment)
	if len(segment) == 0 {
		return ""
	}
	cmd := commandNameBase(segment[0])
	switch cmd {
	case "cc", "gcc", "g++", "c++", "clang", "clang++", "cl", "cl.exe":
	default:
		return ""
	}
	args := stripShellRedirectionOnlyArgs(segment[1:])
	out := ""
	sawSource := false
	for i, arg := range args {
		a := strings.Trim(strings.TrimSpace(normalizeShellCommandToken(arg)), `"'`)
		if cCompilerArgLooksLikeSourceFile(a) {
			sawSource = true
		}
		lower := strings.ToLower(a)
		if strings.HasPrefix(lower, "/fe:") {
			out = filepath.Base(a[4:])
			continue
		}
		if strings.HasPrefix(lower, "/fe") && len(a) > 3 && a[3] != ':' && !strings.HasPrefix(a[3:], "/") {
			out = filepath.Base(a[3:])
			continue
		}
		if a == "-o" && i+1 < len(args) {
			next := strings.Trim(strings.TrimSpace(normalizeShellCommandToken(args[i+1])), `"'`)
			if next != "" && !strings.HasPrefix(next, "-") && !strings.HasPrefix(next, "/") {
				out = filepath.Base(next)
			}
			continue
		}
		// Last -o wins, so -og / -ofast before -o hello.exe do not stick.
		if strings.HasPrefix(a, "-o") && len(a) > 2 {
			out = filepath.Base(a[2:])
		}
	}
	if out != "" {
		return out
	}
	if cmd == "cl" || cmd == "cl.exe" {
		for _, arg := range args {
			a := strings.Trim(strings.TrimSpace(normalizeShellCommandToken(arg)), `"'`)
			if cCompilerArgLooksLikeSourceFile(a) {
				base := filepath.Base(a)
				return strings.TrimSuffix(base, filepath.Ext(base)) + ".exe"
			}
		}
		return ""
	}
	if sawSource {
		if runtime.GOOS == "windows" {
			return "a.exe"
		}
		return "a.out"
	}
	return ""
}

func segmentRunsNamedBinary(segment []string, binary string) bool {
	binary = strings.TrimSpace(binary)
	segment = stripVerificationCommandPrefixes(segment)
	if binary == "" || len(segment) == 0 {
		return false
	}
	tok := strings.Trim(strings.TrimSpace(normalizeShellCommandToken(segment[0])), `"'`)
	if tok == "" {
		return false
	}
	got := strings.ToLower(filepath.Base(tok))
	want := strings.ToLower(filepath.Base(binary))
	if got == want {
		return true
	}
	return strings.TrimSuffix(got, ".exe") == strings.TrimSuffix(want, ".exe")
}

func cCompilerRunsVerification(args []string) bool {
	for _, arg := range args {
		normalized := strings.Trim(strings.TrimSpace(normalizeShellExecutableToken(arg)), `"'`)
		if normalized == "" || strings.HasPrefix(normalized, "-") || isShellEnvAssignment(normalized) {
			continue
		}
		if cCompilerArgLooksLikeSourceFile(normalized) {
			return true
		}
	}
	return false
}

func cCompilerArgLooksLikeSourceFile(arg string) bool {
	arg = strings.ToLower(strings.TrimSpace(arg))
	if arg == "" {
		return false
	}
	if idx := strings.LastIndexAny(arg, `/\`); idx >= 0 {
		arg = arg[idx+1:]
	}
	for _, ext := range []string{".c", ".cc", ".cpp", ".cxx", ".c++", ".m", ".mm"} {
		if strings.HasSuffix(arg, ext) {
			return true
		}
	}
	return false
}

func zigRunsVerification(args []string) bool {
	return firstArgIn(args, "test", "build")
}

func stackRunsVerification(args []string) bool {
	args = stripHaskellToolOptions(args)
	return firstArgIn(args, "test", "build", "bench", "haddock")
}

func cabalRunsVerification(args []string) bool {
	args = stripHaskellToolOptions(args)
	return firstArgIn(args, "test", "v2-test", "new-test", "build", "v2-build", "new-build", "bench", "v2-bench", "new-bench", "haddock", "v2-haddock", "new-haddock")
}

func stripHaskellToolOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		if arg == "--" || isShellEnvAssignment(arg) {
			args = args[1:]
			continue
		}
		switch arg {
		case "--stack-yaml", "--resolver", "--compiler", "--project-file", "--store-dir", "-w", "--with-compiler":
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		}
		if strings.HasPrefix(arg, "--stack-yaml=") ||
			strings.HasPrefix(arg, "--resolver=") ||
			strings.HasPrefix(arg, "--compiler=") ||
			strings.HasPrefix(arg, "--project-file=") ||
			strings.HasPrefix(arg, "--store-dir=") ||
			strings.HasPrefix(arg, "--with-compiler=") {
			args = args[1:]
			continue
		}
		if strings.HasPrefix(arg, "-") {
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func leinRunsVerification(args []string) bool {
	args = stripClojureToolOptions(args)
	return firstArgIn(args, "test", "check", "eastwood", "kibit", "clj-kondo")
}

func clojureRunsVerification(args []string) bool {
	args = stripClojureToolOptions(args)
	if len(args) == 0 {
		return false
	}
	for i, arg := range args {
		normalized := normalizeShellExecutableToken(arg)
		if clojureAliasLooksVerification(normalized) {
			return true
		}
		if normalized == "-m" && i+1 < len(args) && !strings.HasPrefix(normalizeShellExecutableToken(args[i+1]), "-") {
			return clojureMainLooksVerification(args[i+1])
		}
	}
	return false
}

func babashkaRunsVerification(args []string) bool {
	args = stripClojureToolOptions(args)
	if firstArgIn(args, "test", "check") {
		return true
	}
	if len(args) > 1 && normalizeShellExecutableToken(args[0]) == "run" {
		return isVerificationScriptName(normalizeShellExecutableToken(args[1]))
	}
	return false
}

func stripClojureToolOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		if arg == "--" || isShellEnvAssignment(arg) {
			args = args[1:]
			continue
		}
		switch arg {
		case "-sdeps", "-jvm-opts", "-config", "-deps-root", "-main":
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		}
		if strings.HasPrefix(arg, "-sdeps=") ||
			strings.HasPrefix(arg, "-jvm-opts=") ||
			strings.HasPrefix(arg, "-config=") ||
			strings.HasPrefix(arg, "-deps-root=") {
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func clojureAliasLooksVerification(arg string) bool {
	if arg == "" {
		return false
	}
	for _, prefix := range []string{"-m:", "-x:", "-a:", "-a"} {
		if strings.HasPrefix(arg, prefix) {
			arg = strings.TrimPrefix(arg, prefix)
			break
		}
	}
	for _, part := range strings.Split(arg, ":") {
		switch part {
		case "test", "tests", "kaocha", "eftest", "cognitect-test-runner", "runner", "check", "lint", "clj-kondo":
			return true
		}
	}
	return false
}

func clojureMainLooksVerification(main string) bool {
	main = normalizeShellExecutableToken(main)
	return strings.Contains(main, "kaocha") ||
		strings.Contains(main, "eftest") ||
		strings.Contains(main, "cognitect.test-runner") ||
		strings.Contains(main, "clj-kondo")
}

func sbtRunsVerification(args []string) bool {
	args = stripScalaToolOptions(args)
	for _, arg := range args {
		for _, task := range scalaTaskTokens(arg) {
			if scalaTaskLooksVerification(task) {
				return true
			}
			if scalaTaskLooksNonVerification(task) {
				return false
			}
		}
	}
	return false
}

func millRunsVerification(args []string) bool {
	args = stripScalaToolOptions(args)
	for _, arg := range args {
		for _, task := range scalaTaskTokens(arg) {
			if millTaskLooksVerification(task) {
				return true
			}
			if scalaTaskLooksNonVerification(task) {
				return false
			}
		}
	}
	return false
}

func stripScalaToolOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		if arg == "--" || isShellEnvAssignment(arg) {
			args = args[1:]
			continue
		}
		switch arg {
		case "-d", "--debug", "-v", "--verbose", "-batch", "--batch", "-no-colors", "--no-colors":
			args = args[1:]
			continue
		case "-sbt-dir", "-sbt-boot", "-ivy", "-java-home", "-jvm-debug", "--meta-level":
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		}
		if strings.HasPrefix(arg, "-sbt-dir=") ||
			strings.HasPrefix(arg, "-sbt-boot=") ||
			strings.HasPrefix(arg, "-ivy=") ||
			strings.HasPrefix(arg, "-java-home=") ||
			strings.HasPrefix(arg, "-jvm-debug=") ||
			strings.HasPrefix(arg, "--meta-level=") {
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func normalizeScalaTaskToken(task string) string {
	task = strings.TrimSpace(normalizeShellExecutableToken(task))
	task = strings.Trim(task, "'\"")
	for strings.HasPrefix(task, ";") {
		task = strings.TrimPrefix(task, ";")
	}
	return task
}

func scalaTaskTokens(arg string) []string {
	normalized := normalizeScalaTaskToken(arg)
	if normalized == "" {
		return nil
	}
	parts := strings.Split(normalized, ";")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = normalizeScalaTaskToken(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func scalaTaskLooksVerification(task string) bool {
	task = strings.TrimPrefix(task, "+")
	task = strings.TrimPrefix(task, "~")
	task = strings.TrimPrefix(task, "!")
	task = strings.TrimSpace(task)
	if idx := strings.LastIndex(task, "/"); idx >= 0 {
		task = task[idx+1:]
	}
	switch task {
	case "test", "testonly", "testquick", "compile", "test:compile", "it:test", "integrationtest/test",
		"scalafmtcheck", "scalafmtcheckall", "scalafmtsbtcheck", "scalafmttestcheck",
		"scalafix", "scalafixall", "scalastyle", "coverage", "coverageoff", "coverageaggregate":
		return true
	}
	return strings.HasSuffix(task, ":test") ||
		strings.HasSuffix(task, "/test") ||
		strings.HasSuffix(task, ".test") ||
		strings.HasSuffix(task, ".compile") ||
		strings.HasSuffix(task, ".scalafmtcheck") ||
		strings.HasSuffix(task, ".scalafmtcheckall")
}

func millTaskLooksVerification(task string) bool {
	return scalaTaskLooksVerification(task)
}

func scalaTaskLooksNonVerification(task string) bool {
	task = strings.TrimPrefix(task, "+")
	task = strings.TrimPrefix(task, "~")
	task = strings.TrimSpace(task)
	if idx := strings.LastIndex(task, "/"); idx >= 0 {
		task = task[idx+1:]
	}
	switch task {
	case "run", "console", "repl", "update", "reload", "publishlocal", "publish", "assembly":
		return true
	}
	return strings.HasSuffix(task, ".run") ||
		strings.HasSuffix(task, "/run") ||
		strings.HasSuffix(task, ":run")
}

func duneRunsVerification(args []string) bool {
	args = stripDuneOptions(args)
	if len(args) == 0 {
		return false
	}
	cmd := normalizeShellExecutableToken(args[0])
	switch cmd {
	case "runtest", "test":
		return true
	case "build":
		if len(args) == 1 {
			return true
		}
		for _, arg := range args[1:] {
			target := normalizeShellExecutableToken(arg)
			if target == "@runtest" || target == "@check" || target == "@fmt" || strings.HasSuffix(target, "/runtest") || strings.HasSuffix(target, "/check") {
				return true
			}
		}
		return true
	case "exec", "utop", "promote", "clean", "install", "subst":
		return false
	}
	return false
}

func stripDuneOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		if arg == "--" || isShellEnvAssignment(arg) {
			args = args[1:]
			continue
		}
		switch arg {
		case "--root", "--workspace", "--profile", "--build-dir", "-j":
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		}
		if strings.HasPrefix(arg, "--root=") ||
			strings.HasPrefix(arg, "--workspace=") ||
			strings.HasPrefix(arg, "--profile=") ||
			strings.HasPrefix(arg, "--build-dir=") ||
			strings.HasPrefix(arg, "-j") {
			args = args[1:]
			continue
		}
		if strings.HasPrefix(arg, "-") {
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func opamRunsVerification(args []string) bool {
	args = stripOpamOptions(args)
	if len(args) == 0 {
		return false
	}
	if normalizeShellExecutableToken(args[0]) != "exec" {
		return false
	}
	args = stripOpamExecOptions(args[1:])
	if len(args) == 0 {
		return false
	}
	if commandNameBase(args[0]) == "dune" {
		return duneRunsVerification(args[1:])
	}
	return isVerificationRunnerCommand(args[0], args[1:])
}

func stripOpamOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		if arg == "--" || isShellEnvAssignment(arg) {
			args = args[1:]
			continue
		}
		switch arg {
		case "--switch", "--root", "--cli":
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		}
		if strings.HasPrefix(arg, "--switch=") || strings.HasPrefix(arg, "--root=") || strings.HasPrefix(arg, "--cli=") {
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func stripOpamExecOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		if arg == "--" || isShellEnvAssignment(arg) {
			args = args[1:]
			continue
		}
		if strings.HasPrefix(arg, "-") {
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func hasNonExecutingVerificationArg(cmd string, args []string) bool {
	if hasNormalizedArgOrTruthyAssignment(args, "--help", "-h", "help", "--version") {
		return true
	}
	switch cmd {
	case "pytest":
		return hasNormalizedArgOrTruthyAssignment(args, "--collect-only", "--co", "--fixtures", "--fixtures-per-test", "--setup-only", "--setup-plan", "--markers", "--trace-config")
	case "jest":
		return hasNormalizedArgOrTruthyAssignment(args, "--listtests", "--showconfig", "--clearcache")
	case "vitest":
		return len(args) > 0 && hasNormalizedArgOrTruthyAssignment(args[:1], "list", "--list")
	case "eslint":
		return hasNormalizedArgOrTruthyAssignment(args, "--print-config", "--env-info")
	case "tsc":
		return hasNormalizedArgOrTruthyAssignment(args, "--showconfig", "--init")
	case "tox":
		return hasNormalizedArgOrTruthyAssignment(args, "--listenvs", "--listenvs-all", "-l", "--showconfig")
	case "nox":
		return hasNormalizedArgOrTruthyAssignment(args, "--list", "-l", "--list-sessions", "--json")
	case "rspec", "cucumber":
		return hasNormalizedArgOrTruthyAssignment(args, "--dry-run")
	case "rubocop":
		return hasNormalizedArgOrTruthyAssignment(args, "--show-cops", "--init")
	case "phpunit", "pest":
		return hasNormalizedArgOrTruthyAssignment(args, "--list-tests", "--list-groups", "--list-suites", "--generate-configuration", "--migrate-configuration")
	case "phpstan":
		return hasNormalizedArgOrTruthyAssignment(args, "clear-result-cache", "dump-parameters")
	case "psalm":
		return hasNormalizedArgOrTruthyAssignment(args, "--init", "--alter", "--set-baseline", "--clear-cache", "--clear-global-cache") ||
			hasNormalizedArgPrefix(args, "--set-baseline=")
	case "mypy":
		return hasNormalizedArgOrTruthyAssignment(args, "--install-types")
	case "pyright", "basedpyright":
		return hasNormalizedArgOrTruthyAssignment(args, "--createstub")
	}
	return false
}

func hasInteractiveVerificationArg(args []string) bool {
	for _, arg := range args {
		normalized := normalizeShellExecutableToken(arg)
		switch normalized {
		case "watch", "--watch", "--watchall", "--interactive", "--ui":
			return true
		}
		if normalizedArgMatchesTruthyAssignment(normalized, "--watch", "--watchall", "--interactive", "--ui") {
			return true
		}
	}
	return false
}

func nodeRunsVerification(args []string) bool {
	return hasArg(args, "--test") && !hasNodeTestNoRunArg(args)
}

func hasNodeTestNoRunArg(args []string) bool {
	if hasNormalizedArg(args, "--help", "-h", "--version", "-v") {
		return true
	}
	for _, arg := range args {
		normalized := normalizeShellExecutableToken(arg)
		if normalized == "--test-only" {
			return true
		}
		if strings.HasPrefix(normalized, "--test-only=") && !isFalseShellFlagValue(strings.TrimPrefix(normalized, "--test-only=")) {
			return true
		}
	}
	return false
}

func isFalseShellFlagValue(value string) bool {
	switch strings.Trim(strings.ToLower(strings.TrimSpace(value)), "'\"") {
	case "", "0", "false", "no", "off":
		return true
	default:
		return false
	}
}
func hasMutatingVerificationArg(args []string) bool {
	for _, arg := range args {
		normalized := normalizeShellExecutableToken(arg)
		if normalizedArgMatchesOrTruthyAssignment(normalized, "--fix", "--fix-dry-run", "--write", "--auto-correct", "--autocorrect", "--auto-correct-all", "--autocorrect-all") {
			return true
		}
	}
	return false
}

func hasRubocopAutoCorrectArg(args []string) bool {
	return hasNormalizedArgOrTruthyAssignment(args, "-a", "-A")
}

func turboRunsVerification(args []string) bool {
	args = stripMonorepoRunnerOptions(args)
	if len(args) == 0 || args[0] != "run" {
		return false
	}
	args = stripMonorepoRunnerOptions(args[1:])
	for _, arg := range args {
		arg = normalizeShellExecutableToken(arg)
		if arg == "--" {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			break
		}
		if isVerificationScriptName(arg) {
			return true
		}
	}
	return false
}

func nxRunsVerification(args []string) bool {
	args = stripMonorepoRunnerOptions(args)
	if len(args) == 0 {
		return false
	}
	subcommand := normalizeShellExecutableToken(args[0])
	switch subcommand {
	case "test", "build", "lint", "typecheck", "type-check":
		return true
	case "run":
		return len(args) > 1 && nxTargetIsVerification(args[1])
	case "affected", "run-many":
		return nxArgsContainVerificationTarget(args[1:])
	}
	return false
}

func stripMonorepoRunnerOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case monorepoRunnerOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func monorepoRunnerOptionConsumesValue(arg string) bool {
	switch arg {
	case "--filter", "--scope", "--since", "--only", "--project", "--configuration", "--parallel", "--output-style", "--runner", "--exclude", "-c", "-p":
		return true
	}
	return false
}

func nxArgsContainVerificationTarget(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := normalizeShellExecutableToken(args[i])
		switch {
		case arg == "-t" || arg == "--target" || arg == "--targets":
			if i+1 < len(args) && nxTargetListContainsVerification(args[i+1]) {
				return true
			}
			i++
		case strings.HasPrefix(arg, "-t="):
			if nxTargetListContainsVerification(strings.TrimPrefix(arg, "-t=")) {
				return true
			}
		case strings.HasPrefix(arg, "--target="):
			if nxTargetListContainsVerification(strings.TrimPrefix(arg, "--target=")) {
				return true
			}
		case strings.HasPrefix(arg, "--targets="):
			if nxTargetListContainsVerification(strings.TrimPrefix(arg, "--targets=")) {
				return true
			}
		case nxTargetIsVerification(arg):
			return true
		}
	}
	return false
}

func nxTargetListContainsVerification(value string) bool {
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' }) {
		if nxTargetIsVerification(part) {
			return true
		}
	}
	return false
}

func nxTargetIsVerification(value string) bool {
	value = normalizeShellExecutableToken(strings.TrimSpace(value))
	if value == "" {
		return false
	}
	if isVerificationScriptName(value) {
		return true
	}
	if idx := strings.LastIndex(value, ":"); idx >= 0 {
		return isVerificationScriptName(value[idx+1:])
	}
	return false
}
func isVerificationRunner(name string) bool {
	switch commandNameBase(name) {
	case "pytest", "unittest", "tox", "nox", "jest", "vitest", "eslint", "tsc", "phpunit", "pest", "phpstan", "psalm", "rspec", "rubocop", "cucumber",
		// Syntax/type compile checks commonly used for small CLI/script projects
		// without a formal test suite (remote pure-coding workbench).
		"py_compile", "compileall":
		return true
	}
	return false
}

// subAgentVerificationAllowsSilentSuccess reports verifiers that intentionally
// produce no stdout when they succeed (exit code is the signal).
func subAgentVerificationAllowsSilentSuccess(command string) bool {
	if pythonVerifyDriverIsCommand(command) {
		return true
	}
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" {
		return false
	}
	for _, segment := range shellCommandSegments(normalized) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		cmd := commandNameBase(segment[0])
		args := segment[1:]
		switch cmd {
		case "python", "python3", "py":
			if len(args) >= 2 && args[0] == "-m" {
				mod := commandNameBase(args[1])
				if mod == "py_compile" || mod == "compileall" {
					return true
				}
			}
		case "py_compile", "compileall":
			return true
		}
	}
	return false
}

func prettierRunsVerification(args []string) bool {
	return hasNormalizedArg(args, "--check", "-c", "--list-different", "-l") && !hasNormalizedArgOrTruthyAssignment(args, "--write", "-w")
}

func biomeRunsVerification(args []string) bool {
	if len(args) == 0 || hasNormalizedArgOrTruthyAssignment(args, "--write", "--apply", "--apply-unsafe", "--suppress") {
		return false
	}
	return firstArgIn(args, "check", "ci", "lint")
}

func hasNormalizedArg(args []string, targets ...string) bool {
	for _, arg := range args {
		normalized := normalizeShellExecutableToken(arg)
		for _, target := range targets {
			if normalized == target {
				return true
			}
		}
	}
	return false
}

func hasNormalizedArgOrTruthyAssignment(args []string, targets ...string) bool {
	for _, arg := range args {
		normalized := normalizeShellExecutableToken(arg)
		if normalizedArgMatchesOrTruthyAssignment(normalized, targets...) {
			return true
		}
	}
	return false
}

func normalizedArgMatchesOrTruthyAssignment(normalized string, targets ...string) bool {
	for _, target := range targets {
		if normalized == target {
			return true
		}
		if strings.HasPrefix(normalized, target+"=") && !isFalseShellFlagValue(strings.TrimPrefix(normalized, target+"=")) {
			return true
		}
	}
	return false
}

func normalizedArgMatchesTruthyAssignment(normalized string, targets ...string) bool {
	for _, target := range targets {
		if strings.HasPrefix(normalized, target+"=") && !isFalseShellFlagValue(strings.TrimPrefix(normalized, target+"=")) {
			return true
		}
	}
	return false
}

func hasNormalizedArgPrefix(args []string, prefixes ...string) bool {
	for _, arg := range args {
		normalized := normalizeShellExecutableToken(arg)
		for _, prefix := range prefixes {
			if strings.HasPrefix(normalized, prefix) {
				return true
			}
		}
	}
	return false
}

func cmakeRunsVerification(args []string) bool {
	build := false
	for i, arg := range args {
		arg = normalizeShellExecutableToken(arg)
		if arg == "--build" {
			build = true
			continue
		}
		if (arg == "--target" || arg == "-t") && i+1 < len(args) && isNonVerificationBuildTarget(args[i+1]) {
			return false
		}
		if strings.HasPrefix(arg, "--target=") && isNonVerificationBuildTarget(strings.TrimPrefix(arg, "--target=")) {
			return false
		}
	}
	return build
}

func isNonVerificationBuildTarget(target string) bool {
	switch normalizeShellExecutableToken(strings.TrimSpace(target)) {
	case "clean", "install", "uninstall", "package":
		return true
	}
	return false
}

func ctestRunsVerification(args []string) bool {
	for _, arg := range args {
		arg = normalizeShellExecutableToken(arg)
		if arg == "-n" || arg == "--show-only" || strings.HasPrefix(arg, "--show-only=") || arg == "-h" || arg == "--help" {
			return false
		}
	}
	return true
}

func ninjaRunsVerification(args []string) bool {
	for _, arg := range args {
		arg = normalizeShellExecutableToken(arg)
		if arg == "-t" || strings.HasPrefix(arg, "-t=") || (strings.HasPrefix(arg, "-t") && len(arg) > len("-t")) {
			return false
		}
	}
	args = stripNinjaOptions(args)
	if len(args) == 0 {
		return true
	}
	return firstArgIn(args, "test", "check", "build", "all")
}

func stripNinjaOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case ninjaOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func ninjaOptionConsumesValue(arg string) bool {
	switch arg {
	case "-C", "-c", "-f", "-j", "-k", "-l", "-t", "-w":
		return true
	}
	return false
}

func makeRunsVerification(args []string) bool {
	args = stripShellRedirectionOnlyArgs(stripMakeOptions(stripShellRedirectionOnlyArgs(args)))
	if len(args) == 0 {
		return true
	}
	return firstArgIn(args, "test", "check", "build", "all", "lint", "typecheck", "type-check")
}

// stripShellRedirectionOnlyArgs drops tokens that only redirect streams
// (2>&1, >/dev/null, 2>/dev/null, …) so they do not look like make/cmake targets.
func stripShellRedirectionOnlyArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	out := make([]string, 0, len(args))
	for _, arg := range args {
		tok := strings.TrimSpace(normalizeShellExecutableToken(arg))
		if tok == "" {
			continue
		}
		if tok == "2>&1" || tok == "1>&2" || tok == "&>/dev/null" || tok == ">&/dev/null" {
			continue
		}
		if strings.HasPrefix(tok, ">/") || strings.HasPrefix(tok, ">>/") ||
			strings.HasPrefix(tok, "1>/") || strings.HasPrefix(tok, "1>>/") ||
			strings.HasPrefix(tok, "2>/") || strings.HasPrefix(tok, "2>>/") ||
			strings.HasPrefix(tok, "&>/") || strings.HasPrefix(tok, "&>>/") {
			continue
		}
		// Bare operators without a glued path are also redirections.
		if tok == ">" || tok == ">>" || tok == "1>" || tok == "1>>" ||
			tok == "2>" || tok == "2>>" || tok == "&>" || tok == "&>>" {
			continue
		}
		out = append(out, arg)
	}
	return out
}

func stripMakeOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case makeOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func makeOptionConsumesValue(arg string) bool {
	switch arg {
	case "-C", "-c", "-f", "--file", "--makefile", "-i", "--include-dir", "-j", "--jobs", "-l", "--load-average", "-o", "--old-file", "--assume-old", "--directory":
		return true
	}
	return false
}

func justRunsVerification(args []string) bool {
	if hasTaskRunnerNonExecutingArg(args) {
		return false
	}
	args = stripJustOptions(args)
	if len(args) == 0 {
		return false
	}
	return isVerificationScriptName(args[0])
}

func stripJustOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case justOptionConsumesTwoValues(arg):
			if len(args) > 2 {
				args = args[3:]
			} else {
				args = nil
			}
			continue
		case justOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func justOptionConsumesValue(arg string) bool {
	switch arg {
	case "-f", "--justfile", "-d", "--working-directory", "--shell", "--shell-arg", "--chooser", "--color", "--dotenv-path", "--command-color":
		return true
	}
	return false
}

func justOptionConsumesTwoValues(arg string) bool {
	return arg == "--set"
}

func taskRunnerRunsVerification(args []string) bool {
	if hasTaskRunnerNonExecutingArg(args) {
		return false
	}
	args = stripTaskRunnerOptions(args)
	if len(args) == 0 {
		return false
	}
	return isVerificationScriptName(args[0])
}

func stripTaskRunnerOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case taskRunnerOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func taskRunnerOptionConsumesValue(arg string) bool {
	switch arg {
	case "-t", "--taskfile", "-d", "--dir", "-o", "--output", "--output-style", "-c", "--concurrency", "--sort", "--color":
		return true
	}
	return false
}

func mageRunsVerification(args []string) bool {
	if hasTaskRunnerNonExecutingArg(args) {
		return false
	}
	args = stripMageOptions(args)
	if len(args) == 0 {
		return false
	}
	return isVerificationScriptName(args[0])
}

func hasTaskRunnerNonExecutingArg(args []string) bool {
	for _, arg := range args {
		arg = normalizeShellExecutableToken(arg)
		switch arg {
		case "--help", "-h", "help", "--version", "version",
			"--list", "-l", "list", "--list-all", "-a",
			"--summary", "--dump", "--dry-run", "--dry", "-n":
			return true
		}
	}
	return false
}

func stripMageOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case mageOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func mageOptionConsumesValue(arg string) bool {
	switch arg {
	case "-d", "--dir", "-f", "--file", "-t", "--timeout":
		return true
	}
	return false
}

func bazelRunsVerification(args []string) bool {
	args = stripBazelStartupOptions(args)
	if len(args) == 0 {
		return false
	}
	switch normalizeShellExecutableToken(args[0]) {
	case "test", "build":
		return true
	}
	return false
}

func stripBazelStartupOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case bazelStartupOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "--host_jvm_args="), strings.HasPrefix(arg, "--output_base="), strings.HasPrefix(arg, "--output_user_root="), strings.HasPrefix(arg, "--bazelrc="), strings.HasPrefix(arg, "--max_idle_secs="):
			args = args[1:]
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func bazelStartupOptionConsumesValue(arg string) bool {
	switch arg {
	case "--host_jvm_args", "--output_base", "--output_user_root", "--bazelrc", "--max_idle_secs":
		return true
	}
	return false
}

func pantsRunsVerification(args []string) bool {
	args = stripPantsGlobalOptions(args)
	if len(args) == 0 {
		return false
	}
	return firstArgIn(args, "test", "check", "lint")
}

func stripPantsGlobalOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case pantsGlobalOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "--pants-config-files="), strings.HasPrefix(arg, "--pants-workdir="), strings.HasPrefix(arg, "--level="):
			args = args[1:]
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func pantsGlobalOptionConsumesValue(arg string) bool {
	switch arg {
	case "--pants-config-files", "--pants-workdir", "--level":
		return true
	}
	return false
}

func buckRunsVerification(args []string) bool {
	args = stripBuckGlobalOptions(args)
	if len(args) == 0 {
		return false
	}
	return firstArgIn(args, "test", "build")
}

func stripBuckGlobalOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case buckGlobalOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "--isolation-dir="), strings.HasPrefix(arg, "--config="):
			args = args[1:]
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func buckGlobalOptionConsumesValue(arg string) bool {
	switch arg {
	case "--isolation-dir", "--config":
		return true
	}
	return false
}

func dotnetRunsVerification(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch normalizeShellExecutableToken(args[0]) {
	case "test", "vstest":
		return !hasDotnetListOnlyArg(args[1:])
	case "build":
		return true
	case "format":
		return hasArg(args[1:], "--verify-no-changes") || hasArg(args[1:], "--check")
	case "msbuild":
		return dotnetMSBuildRunsVerification(args[1:])
	}
	return false
}

func hasDotnetListOnlyArg(args []string) bool {
	return hasNormalizedArgOrTruthyAssignment(args, "--list-tests", "-t", "--listtests", "/listtests", "/lt")
}

func dotnetMSBuildRunsVerification(args []string) bool {
	for _, arg := range args {
		arg = normalizeShellExecutableToken(arg)
		if arg == "test" || arg == "build" {
			return true
		}
		if strings.HasPrefix(arg, "-t:") || strings.HasPrefix(arg, "/t:") || strings.HasPrefix(arg, "-target:") || strings.HasPrefix(arg, "/target:") {
			_, targetText, _ := strings.Cut(arg, ":")
			for _, target := range strings.FieldsFunc(targetText, func(r rune) bool { return r == ';' || r == ',' }) {
				target = strings.ToLower(strings.TrimSpace(target))
				if target == "test" || target == "build" {
					return true
				}
			}
		}
	}
	return false
}

func mavenRunsVerification(args []string) bool {
	if hasMavenSkipTestsArg(args) {
		return false
	}
	args = stripMavenOptions(args)
	return firstArgIn(args, "test", "verify")
}

func hasMavenSkipTestsArg(args []string) bool {
	for _, arg := range args {
		arg = strings.ToLower(normalizeShellExecutableToken(arg))
		for _, key := range []string{"-dskiptests", "-dmaven.test.skip"} {
			if arg == key {
				return true
			}
			if strings.HasPrefix(arg, key+"=") {
				value := strings.TrimSpace(strings.TrimPrefix(arg, key+"="))
				if value != "" && value != "false" && value != "0" {
					return true
				}
			}
		}
	}
	return false
}

func cargoRunsVerification(args []string) bool {
	if len(args) == 0 {
		return false
	}
	subcommand := normalizeShellExecutableToken(args[0])
	switch subcommand {
	case "test":
		return !hasCargoTestNoRunArg(args[1:])
	case "clippy":
		return !hasMutatingVerificationArg(args[1:])
	case "check", "build":
		return true
	}
	return false
}

func hasCargoTestNoRunArg(args []string) bool {
	for _, arg := range args {
		arg = normalizeShellExecutableToken(arg)
		switch arg {
		case "--no-run", "--help", "-h", "--list":
			return true
		}
	}
	return false
}

func stripMavenOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case mavenOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func mavenOptionConsumesValue(arg string) bool {
	switch arg {
	case "-f", "--file", "-pl", "--projects", "-rf", "--resume-from", "-gs", "--global-settings", "-s", "--settings", "-t", "--toolchains", "-p", "--activate-profiles":
		return true
	}
	return false
}

func gradleRunsVerification(args []string) bool {
	if hasNormalizedArgOrTruthyAssignment(args, "--dry-run", "-m") || hasGradleExcludedVerificationTask(args) {
		return false
	}
	for _, arg := range args {
		if isGradleVerificationTask(arg) {
			return true
		}
	}
	return false
}

func hasGradleExcludedVerificationTask(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := normalizeShellExecutableToken(args[i])
		switch {
		case arg == "-x" || arg == "--exclude-task":
			if i+1 < len(args) && isGradleVerificationTask(args[i+1]) {
				return true
			}
		case strings.HasPrefix(arg, "--exclude-task="):
			if isGradleVerificationTask(strings.TrimPrefix(arg, "--exclude-task=")) {
				return true
			}
		case strings.HasPrefix(arg, "-x") && len(arg) > len("-x"):
			value := strings.TrimPrefix(arg, "-x")
			value = strings.TrimPrefix(value, "=")
			if isGradleVerificationTask(value) {
				return true
			}
		}
	}
	return false
}

func isGradleVerificationTask(arg string) bool {
	arg = normalizeShellExecutableToken(arg)
	if arg == "" || strings.HasPrefix(arg, "-") || isShellEnvAssignment(arg) {
		return false
	}
	arg = strings.Trim(arg, ":")
	if idx := strings.LastIndex(arg, ":"); idx >= 0 {
		arg = arg[idx+1:]
	}
	switch arg {
	case "test", "check", "build":
		return true
	}
	return false
}

func bunRunsVerification(args []string) bool {
	if firstArgIn(args, "test") {
		return true
	}
	if len(args) > 1 && normalizeShellExecutableToken(args[0]) == "run" {
		scriptArgs := stripPackageManagerOptions(args[1:])
		return len(scriptArgs) > 0 && isVerificationScriptName(scriptArgs[0]) && !hasMutatingVerificationArg(scriptArgs)
	}
	return false
}

func denoRunsVerification(args []string) bool {
	if firstArgIn(args, "test", "lint", "check") {
		return true
	}
	if len(args) > 1 && normalizeShellExecutableToken(args[0]) == "task" {
		taskArgs := stripPackageManagerOptions(args[1:])
		return len(taskArgs) > 0 && isVerificationScriptName(taskArgs[0]) && !hasMutatingVerificationArg(taskArgs)
	}
	return false
}

func dartRunsVerification(args []string) bool {
	args = stripDartOptions(args)
	if len(args) == 0 {
		return false
	}
	return firstArgIn(args, "test", "analyze", "compile")
}

func flutterRunsVerification(args []string) bool {
	args = stripDartOptions(args)
	if len(args) == 0 {
		return false
	}
	return firstArgIn(args, "test", "analyze", "build")
}

func stripDartOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case dartOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "--define="), strings.HasPrefix(arg, "--device-id="):
			args = args[1:]
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func dartOptionConsumesValue(arg string) bool {
	switch arg {
	case "-d", "--device-id", "--define", "--dart-define", "--target", "-t", "--flavor":
		return true
	}
	return false
}

func mixRunsVerification(args []string) bool {
	args = stripMixOptions(args)
	if len(args) == 0 {
		return false
	}
	switch normalizeShellExecutableToken(args[0]) {
	case "test", "compile":
		return true
	case "credo", "dialyzer":
		return true
	}
	return false
}

func stripMixOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case mixOptionConsumesValue(arg):
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "--profile="):
			args = args[1:]
			continue
		case strings.HasPrefix(arg, "-"):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func mixOptionConsumesValue(arg string) bool {
	switch arg {
	case "--profile":
		return true
	}
	return false
}

func goRunsVerification(args []string) bool {
	args = stripGoGlobalOptions(args)
	if len(args) == 0 {
		return false
	}
	if normalizeShellExecutableToken(args[0]) == "test" {
		return !hasGoTestNoRunArg(args[1:])
	}
	return firstArgIn(args, "vet", "build")
}

func hasGoTestNoRunArg(args []string) bool {
	runPatternRunsNoTests := false
	hasExplicitWorkload := false
	for i := 0; i < len(args); i++ {
		arg := normalizeShellExecutableToken(args[i])
		if arg == "-c" || strings.HasPrefix(arg, "-c=") {
			return true
		}
		if arg == "-count" && i+1 < len(args) && goTestCountRunsNoTests(args[i+1]) {
			return true
		}
		if strings.HasPrefix(arg, "-count=") && goTestCountRunsNoTests(strings.TrimPrefix(arg, "-count=")) {
			return true
		}
		if arg == "-list" || strings.HasPrefix(arg, "-list=") {
			return true
		}
		if goTestArgNamesWorkload(arg, "-bench", "-fuzz") {
			hasExplicitWorkload = true
			continue
		}
		if arg == "-run" && i+1 < len(args) && goTestRunPatternRunsNoTests(args[i+1]) {
			runPatternRunsNoTests = true
		}
		if strings.HasPrefix(arg, "-run=") && goTestRunPatternRunsNoTests(strings.TrimPrefix(arg, "-run=")) {
			runPatternRunsNoTests = true
		}
	}
	return runPatternRunsNoTests && !hasExplicitWorkload
}

func goTestArgNamesWorkload(arg string, names ...string) bool {
	for _, name := range names {
		if arg == name || strings.HasPrefix(arg, name+"=") {
			return true
		}
	}
	return false
}

func goTestRunPatternRunsNoTests(pattern string) bool {
	pattern = strings.Trim(strings.ToLower(strings.TrimSpace(pattern)), "'\"")
	return pattern == "^$" || pattern == "^$/" || pattern == "$^"
}

func goTestCountRunsNoTests(value string) bool {
	value = strings.Trim(strings.TrimSpace(value), "'\"")
	return value == "0"
}

func stripGoGlobalOptions(args []string) []string {
	for len(args) > 0 {
		arg := normalizeShellExecutableToken(args[0])
		switch {
		case arg == "--" || isShellEnvAssignment(arg):
			args = args[1:]
			continue
		case arg == "-c":
			if len(args) > 1 {
				args = args[2:]
			} else {
				args = args[1:]
			}
			continue
		case strings.HasPrefix(arg, "-c="):
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func firstArgIn(args []string, names ...string) bool {
	if len(args) == 0 {
		return false
	}
	first := normalizeShellExecutableToken(args[0])
	for _, name := range names {
		if first == name {
			return true
		}
	}
	return false
}

func hasArg(args []string, target string) bool {
	for _, arg := range args {
		if arg == target {
			return true
		}
	}
	return false
}

func compactFailedVerificationCommands(commands []string) string {
	shown := len(commands)
	if shown > codingSubAgentFailedVerificationSummaryMax {
		shown = codingSubAgentFailedVerificationSummaryMax
	}
	parts := make([]string, 0, shown+1)
	for _, command := range commands[:shown] {
		parts = append(parts, truncateRunesForSubAgent(command, 160))
	}
	if remaining := len(commands) - shown; remaining > 0 {
		parts = append(parts, fmt.Sprintf("还有 %d 条未通过命令未展开", remaining))
	}
	return strings.Join(parts, "; ")
}

func compactFailedVerificationCommandResults(commands []CodingSubAgentCommandResult) string {
	commands = dedupeSubAgentCommandFailuresForSummary(commands)
	entries := selectFailedVerificationSummaryEntries(commands, codingSubAgentFailedVerificationSummaryMax)
	parts := make([]string, 0, len(entries)+1)
	for _, command := range entries {
		text := truncateRunesForSubAgent(command.Command, 160)
		if summary := commandResultDiagnosticLine(command.Summary); summary != "" {
			text += ": " + truncateRunesForSubAgent(summary, codingSubAgentCommandOutputLineMaxRunes)
		}
		parts = append(parts, text)
	}
	if remaining := len(commands) - len(entries); remaining > 0 {
		parts = append(parts, fmt.Sprintf("还有 %d 条未通过命令未展开", remaining))
	}
	return strings.Join(parts, "; ")
}

func dedupeSubAgentCommandFailuresForSummary(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	if len(commands) < 2 {
		return commands
	}
	latestByKey := make(map[string]int, len(commands))
	for i, cmd := range commands {
		latestByKey[subAgentCommandFailureSummaryDedupeKey(cmd, i)] = i
	}
	out := make([]CodingSubAgentCommandResult, 0, len(latestByKey))
	for i, cmd := range commands {
		key := subAgentCommandFailureSummaryDedupeKey(cmd, i)
		if latestByKey[key] == i {
			out = append(out, cmd)
		}
	}
	return out
}

func subAgentCommandFailureSummaryDedupeKey(cmd CodingSubAgentCommandResult, index int) string {
	target := subAgentCommandFailureResolutionKey(cmd)
	diagnostic := strings.ToLower(strings.Join(strings.Fields(commandResultDiagnosticLine(cmd.Summary)), " "))
	if diagnostic == "" {
		diagnostic = strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(cmd.Summary)), " "))
	}
	if target == "" && diagnostic == "" {
		return fmt.Sprintf("idx:%d", index)
	}
	return target + "\x00" + diagnostic
}

func selectFailedVerificationSummaryEntries(commands []CodingSubAgentCommandResult, maxItems int) []CodingSubAgentCommandResult {
	if maxItems <= 0 || len(commands) <= maxItems {
		return commands
	}
	out := append([]CodingSubAgentCommandResult(nil), commands...)
	sort.SliceStable(out, func(i, j int) bool {
		leftActionable := isActionableCommandDiagnosticLine(commandResultDiagnosticLine(out[i].Summary))
		rightActionable := isActionableCommandDiagnosticLine(commandResultDiagnosticLine(out[j].Summary))
		if leftActionable != rightActionable {
			return leftActionable
		}
		if out[i].seq != 0 && out[j].seq != 0 && out[i].seq != out[j].seq {
			return out[i].seq > out[j].seq
		}
		return false
	})
	return out[:maxItems]
}

func summarizeSubAgentExploration(filesModified, filesRead []string, searches []CodingSubAgentSearchResult, exploredBeforeFirstEdit bool) (codingSubAgentQualityStatus, string) {
	if len(filesModified) == 0 {
		return codingSubAgentQualityNotNeeded, "未检测到既有文件修改，跳过探索要求。"
	}
	successfulSearches := countSuccessfulSubAgentExplorationSearches(searches)
	if !exploredBeforeFirstEdit {
		return codingSubAgentQualityMissing, "检测到既有文件修改，但首次修改前没有记录成功搜索或文件读取。"
	}
	if successfulSearches > 0 {
		return codingSubAgentQualityExplored, fmt.Sprintf("首次修改前已探索；过程中运行了 %d 次成功搜索，并读取了 %d 个文件。", successfulSearches, len(filesRead))
	}
	if len(filesRead) > 0 {
		return codingSubAgentQualityReadOnly, fmt.Sprintf("首次修改前已读取文件；未记录成功搜索，但共读取了 %d 个文件。", len(filesRead))
	}
	return codingSubAgentQualityMissing, "检测到既有文件修改，但没有记录成功搜索或文件读取。"
}

func existingSubAgentModifiedFiles(filesModified, filesCreated []string) []string {
	created := make(map[string]bool, len(filesCreated))
	for _, file := range uniqueSortedSubAgentStrings(filesCreated) {
		if key := subAgentPathEvidenceKey(file); key != "" {
			created[key] = true
		}
	}
	var existing []string
	for _, file := range uniqueSortedSubAgentStrings(filesModified) {
		if key := subAgentPathEvidenceKey(file); key != "" && !created[key] {
			existing = append(existing, file)
		}
	}
	return existing
}

func subAgentPathEvidenceKey(path string) string {
	key := filepath.ToSlash(strings.TrimSpace(path))
	if key == "" {
		return ""
	}
	cleaned := pathpkg.Clean(key)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func countExistingSubAgentModifiedFiles(filesModified, filesCreated []string) int {
	return len(existingSubAgentModifiedFiles(filesModified, filesCreated))
}

func countSuccessfulSubAgentSearches(searches []CodingSubAgentSearchResult) int {
	successfulSearches := 0
	for _, s := range searches {
		if s.Succeeded && !subAgentSearchSuccessLooksEmpty(s) {
			successfulSearches++
		}
	}
	return successfulSearches
}

func countSuccessfulSubAgentExplorationSearches(searches []CodingSubAgentSearchResult) int {
	successfulSearches := 0
	for _, s := range searches {
		if subAgentSearchProvidesExplorationEvidence(s) {
			successfulSearches++
		}
	}
	return successfulSearches
}

func subAgentSearchProvidesExplorationEvidence(search CodingSubAgentSearchResult) bool {
	if !search.Succeeded || subAgentSearchSuccessLooksEmpty(search) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(search.Tool)) {
	case "list_directory", "ssh_list_dir":
		return false
	}
	return true
}

func subAgentSearchSuccessLooksEmpty(search CodingSubAgentSearchResult) bool {
	if !search.Succeeded {
		return false
	}
	summary := strings.TrimSpace(search.Summary)
	if summary == "" || summary == "(无输出)" {
		return true
	}
	normalized := strings.ToLower(strings.Join(strings.Fields(summary), " "))
	for _, phrase := range []string{
		"no results",
		"no results found",
		"0 results",
		"found 0 results",
		"no matches",
		"0 matches",
		"found 0 matches",
		"no files matched",
		"no files found",
		"matched 0 files",
		"found 0 files",
		"0 files found",
	} {
		if subAgentSummaryContainsEmptyVerificationPhrase(normalized, phrase) {
			return true
		}
	}
	return false
}

func appendSubAgentExplorationSummary(summary string, status codingSubAgentQualityStatus, explorationSummary string) string {
	if strings.TrimSpace(explorationSummary) == "" {
		return summary
	}
	label := status.String()
	switch status {
	case codingSubAgentQualityExplored:
		label = "EXPLORED"
	case codingSubAgentQualityReadOnly:
		label = "READ_ONLY"
	case codingSubAgentQualityMissing:
		label = "MISSING"
	case codingSubAgentQualityNotNeeded:
		label = "NOT_NEEDED"
	}
	return strings.TrimSpace(summary) + "\n\n## 探索状态\n\n" + label + ": " + explorationSummary
}

func appendSubAgentVerificationSummary(summary string, status codingSubAgentQualityStatus, verificationSummary string) string {
	if strings.TrimSpace(verificationSummary) == "" {
		return summary
	}
	label := status.String()
	switch status {
	case codingSubAgentQualityPassed:
		label = "PASS"
	case codingSubAgentQualityFailed:
		label = "FAIL"
	case codingSubAgentQualityMissing:
		label = "MISSING"
	case codingSubAgentQualityNotNeeded:
		label = "NOT_NEEDED"
	}
	return strings.TrimSpace(summary) + "\n\n## 验证状态\n\n" + label + ": " + verificationSummary
}

// codingQualityGateEnabled always returns false: the post-run coding quality
// audit has been removed so completed coding tasks are not failed by heuristic
// post-run audit checks.
func codingQualityGateEnabled(_ *IMMessageHandler) bool {
	return false
}

func (c *codingSubAgentCallbacks) codingQualityGateOn() bool {
	if c != nil && c.qualityGateEnabled != nil {
		return *c.qualityGateEnabled
	}
	// Bare unit-test fixtures without an attached subagent retain direct
	// coverage of legacy helper logic; every real task pins qualityGateEnabled
	// to false via codingQualityGateEnabled.
	return c != nil && c.subagent == nil
}

// relaxCodingPromptForDisabledQualityGate drops host-enforced audit wording.
// The model can verify with ordinary shell syntax, and is told not to repeat
// the setting in the user-visible answer.
func relaxCodingPromptForDisabledQualityGate(prompt string) string {
	if prompt == "" {
		return prompt
	}
	replacements := [][2]string{
		{"- Enforced hard gates: explore before existing-file edits, verify changed tasks, run git_diff, and give inspection/verification evidence for no-change tasks or project-context evidence for new files.\n", ""},
		{"- Verification evidence must be fresh after the final edit and include real execution output. Empty/weak evidence does not count: blank, \"(无输出)\", \"no tests found\", \"no tests collected\", \"[no test files]\", \"0 tests\", \"0 examples\", list/help/collect-only/dry-run.\n", ""},
		{"- Do not use failure-suppressing or non-auditable verification shells: no || true, pipes, output redirection, help/list/collect-only flags, watch/UI modes, mutating flags such as --fix/--write, or chained post-verification commands.\n", "- Pipes, redirection, and combined test/build/lint/typecheck commands are allowed. Do not append || true or || echo to hide a failing command. Do not use watch/UI modes or mutating flags such as --fix/--write.\n"},
		{"- 验证命令不要追加 echo exit=$LASTEXITCODE 显示尾：bash 结果末尾自带 command exited with code N（含成功 0），此类尾巴会判 failure-suppressing 而失败。\n", ""},
		{"3. 完成前调用 git_diff 自检，确认改动范围符合任务要求。若项目不是 Git 仓库，说明该情况并依赖文件审计列表，不要用 bash 反复跑 git status/diff/log，也不要对 git 自检加 2>/dev/null。\n", "3. 改完后用匹配的测试或构建确认结果。git diff 只在需要核对范围时再看。\n"},
		{"## Quality audit gates\n", "## Bug-fix notes\n"},
		{"solely to satisfy an audit gate", "when the workspace inventory is already empty"},
		{"不要调用 git_diff 来「凑」质量门禁。", "不要为了凑检查而调用 git_diff。"},
		{"不要为「通过质量门禁」去改代码或造测试。", "不要为了凑检查去改代码或造测试。"},
		{"，除非门禁明确要求重交", ""},
		{"只有修复已有文件中的 bug 才提交定位报告；被接受后同任务轮次可直接改根因文件，不要把同一份完整报告再交一遍。", "修复 bug 时可以提交定位报告记录根因。缺少这份报告不会阻止修改。"},
		{"\t- Bug fixes: localize with code_navigation, reproduction and alternatives, make an explicit research decision, then report_localization before editing. Once accepted, do not resubmit the same report on later turns. Unknown/current/third-party facts require web_search (exact error + component/version) and authoritative sources.\n", "\t- Bug fixes: localize with code_navigation when it helps. report_localization is optional, and a missing report does not block edits.\n"},
		{"然后调用 report_localization；被接受后才改根因文件，不要把同一份完整报告再交一遍。根因文件与证据不匹配时禁止修改。", "可以调用 report_localization 记录根因。缺少这份报告不会阻止修改。"},
	}
	for _, pair := range replacements {
		prompt = strings.ReplaceAll(prompt, pair[0], pair[1])
	}
	// The numbered remote verification steps gain sentences between releases
	// (step 5 grew the [host-compile-repair] tail, which silently broke the
	// exact full-line rows that used to live in the table above and left the
	// gate-off prompt still demanding per-step verification). Rewriting by
	// line prefix keeps the relaxation alive across within-line rewordings.
	// [host-compile-repair] stays in the relaxed step 5 on purpose: deferring
	// verification to the host is gate-independent guidance.
	prompt = relaxCodingPromptLineByPrefix(prompt,
		"4. 每个改过或新建的文件，都要在它最后一次修改或新建之后，再次 ssh_read_file",
		"4. 修改或新建后可以再 ssh_read_file 核对关键片段。")
	prompt = relaxCodingPromptLineByPrefix(prompt,
		"5. 最后一次修改或新建后用 ssh_bash 运行匹配任务的验证命令",
		"5. 修改后按需要运行匹配的测试或构建。可以和诊断写在一起。计划已把编译或测试交给后续步骤时，不要提前完整构建。用户消息含 [host-compile-repair] 时不要运行验证命令，宿主会重跑。")
	prompt = relaxCodingPromptLineByPrefix(prompt,
		"6. 最后一次修改或新建后用一条 ssh_bash 运行 git status",
		"6. git status 或 git diff 只在需要核对改动范围时再跑，不要为了自检反复重试。")
	if strings.Contains(prompt, "Host quality gate is off for this turn.") {
		return prompt
	}
	return prompt + "\nHost quality gate is off for this turn. Do not mention that setting. Missing exploration, a pipe or redirection in a verifier, or a skipped git diff will not fail the task. Destructive git, recursive delete, and shell file-write guardrails still apply. edit_file, edit_lines, and write_file on an existing file still require a current read_file of that exact path. If the tool says to read first, call read_file and retry the edit once. Do not send the same edit again.\n"
}

// relaxCodingPromptLineByPrefix rewrites the whole line that starts with
// prefix (the numbered remote verification steps). The line ending — and any
// sentence added to it between releases — is dropped with it, so the gate-off
// prompt cannot keep a leftover gate-on clause mid-line.
func relaxCodingPromptLineByPrefix(prompt, prefix, replacement string) string {
	if prompt == "" || prefix == "" {
		return prompt
	}
	lines := strings.Split(prompt, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, prefix) {
			lines[i] = replacement
			break
		}
	}
	return strings.Join(lines, "\n")
}

func (c *remoteCodingCallbacks) remoteQualityGateEnabled() bool {
	if c != nil && c.qualityGateEnabled != nil {
		return *c.qualityGateEnabled
	}
	// Bare unit-test fixtures without an attached agent retain direct
	// coverage of legacy helper logic; every real task pins qualityGateEnabled
	// to false via codingQualityGateEnabled.
	return c != nil && c.agent == nil
}

func applySubAgentVerificationOutcome(status TaskExecStatus, errMsg string, verificationStatus codingSubAgentQualityStatus, verificationSummary string) (TaskExecStatus, string) {
	if status != TaskExecPassed {
		return status, errMsg
	}
	switch verificationStatus {
	case codingSubAgentQualityFailed:
		if strings.TrimSpace(verificationSummary) == "" {
			verificationSummary = "验证命令未通过"
		}
		return TaskExecFailed, compactSubAgentErrorSummary(verificationSummary)
	case codingSubAgentQualityMissing:
		if strings.TrimSpace(verificationSummary) == "" {
			verificationSummary = "no verification command ran after file changes"
		}
		return TaskExecFailed, compactSubAgentErrorSummary(verificationSummary)
	}
	return status, errMsg
}

func applySubAgentExplorationOutcome(status TaskExecStatus, errMsg string, explorationStatus codingSubAgentQualityStatus, explorationSummary string, modifiedExistingCount int) (TaskExecStatus, string) {
	if status != TaskExecPassed || explorationStatus != codingSubAgentQualityMissing || modifiedExistingCount == 0 {
		return status, errMsg
	}
	if strings.TrimSpace(explorationSummary) == "" {
		explorationSummary = "no exploration before editing existing files"
	}
	return TaskExecFailed, compactSubAgentErrorSummary(explorationSummary)
}

func applySubAgentGuardrailOutcome(status TaskExecStatus, errMsg string, violations []CodingSubAgentGuardrailViolation) (TaskExecStatus, string) {
	if len(violations) == 0 || status == TaskExecInterrupted {
		return status, errMsg
	}
	entries := aggregateGuardrailViolations(violations)
	summary := fmt.Sprintf("%d guardrail block(s)", len(entries))
	v := entries[0].Violation
	detail := firstNonEmptySubAgentString(firstLine(v.Summary), strings.TrimSpace(v.Command), strings.TrimSpace(v.Path), strings.TrimSpace(v.Tool))
	if detail != "" {
		summary = fmt.Sprintf("%s: %s", summary, detail)
	}
	summary = compactSubAgentErrorSummary(summary)
	if status != TaskExecPassed {
		return status, appendSubAgentFailureDiagnostic(errMsg, summary)
	}
	return TaskExecFailed, summary
}

func appendSubAgentFailureDiagnostic(existing, addition string) string {
	existing = strings.TrimSpace(existing)
	addition = strings.TrimSpace(addition)
	if existing == "" {
		return compactSubAgentErrorSummary(addition)
	}
	if addition == "" || strings.Contains(existing, addition) {
		return compactSubAgentErrorSummary(existing)
	}
	return compactSubAgentErrorSummary(existing + "; " + addition)
}

func firstNonEmptySubAgentString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func applySubAgentDiffOutcome(status TaskExecStatus, errMsg string, diffChecked bool, diffSummary string, modifiedCount int) (TaskExecStatus, string) {
	if status != TaskExecPassed || diffChecked || modifiedCount == 0 {
		return status, errMsg
	}
	if strings.TrimSpace(diffSummary) == "" {
		diffSummary = "git diff self-check did not complete"
	}
	return TaskExecFailed, compactSubAgentErrorSummary(diffSummary)
}

func applySubAgentQualityOutcome(status TaskExecStatus, errMsg string, qualityStatus codingSubAgentQualityStatus, qualitySummary string, qualityIssueCount int) (TaskExecStatus, string) {
	if qualityStatus != codingSubAgentQualityFailed || status == TaskExecInterrupted {
		return status, errMsg
	}
	qualitySummary = subAgentQualityFailureDiagnostic(qualitySummary, qualityIssueCount)
	if status != TaskExecPassed {
		return status, appendSubAgentFailureDiagnostic(errMsg, qualitySummary)
	}
	return TaskExecFailed, compactSubAgentErrorSummary(qualitySummary)
}

// applyUncorrelatedCompatibilitySurfaceOutcome keeps the S0.5 read-only
// compatibility surface honest: an implementation or operational task on that
// surface cannot have produced files or command results, so a plan-only turn
// must end as a visible capability-gap failure rather than a green check.
// Inquiry tasks are read-only by design and unaffected, and the correlated
// local desktop boundary (where write/command tools are rendered and every
// dispatch is correlation-checked) is unaffected as well.
func applyUncorrelatedCompatibilitySurfaceOutcome(status TaskExecStatus, errMsg string, inquiry bool, cb *codingSubAgentCallbacks, audit codingSubAgentAudit) (TaskExecStatus, string) {
	if status != TaskExecPassed || inquiry || cb == nil || !cb.usesUncorrelatedStaticCompatibilityModelSurface() {
		return status, errMsg
	}
	// A goal continuation's delivery is the goal call. This surface cannot
	// write files, so judging the turn by missing artifacts fails a step that
	// the host already accepted, or a plan the host is about to record.
	if taskCarriesGoalContinuation(cb.task, cb.reqCtx) {
		return status, errMsg
	}
	if len(audit.AllFilesModified) > 0 || len(audit.AllFilesCreated) > 0 || len(audit.AllCommandsRun) > 0 {
		return status, errMsg
	}
	return TaskExecFailed, compactSubAgentErrorSummary("当前编程执行面为只读兼容模式（未授权写文件/命令执行），任务未产出任何文件或命令结果，不能判定为完成")
}

func subAgentQualityFailureDiagnostic(qualitySummary string, qualityIssueCount int) string {
	qualitySummary = strings.TrimSpace(qualitySummary)
	if qualitySummary == "" {
		qualitySummary = "coding SubAgent quality audit failed"
	} else if qualityIssueCount > 0 {
		qualitySummary = fmt.Sprintf("coding SubAgent quality audit failed: %s (%d issue(s))", qualitySummary, qualityIssueCount)
	} else {
		qualitySummary = "coding SubAgent quality audit failed: " + qualitySummary
	}
	return compactSubAgentErrorSummary(qualitySummary)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

func subAgentEventSummaryLine(summary string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return ""
	}
	fallback := firstLine(summary)
	for _, line := range strings.Split(summary, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || subAgentEventSummaryLineLooksLikeHeader(line) {
			continue
		}
		return line
	}
	return fallback
}

func subAgentEventSummaryLineLooksLikeHeader(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return true
	}
	if strings.HasPrefix(line, "#") {
		return true
	}
	trimmed := strings.TrimSpace(strings.TrimRight(line, ":："))
	normalized := strings.ToLower(trimmed)
	switch normalized {
	case "summary", "audit", "quality audit", "quality summary", "verification summary", "exploration summary", "command summary", "guardrail summary",
		"质量审计", "质量摘要", "验证摘要", "探索摘要", "命令摘要", "护栏摘要":
		return true
	default:
		return false
	}
}

func subAgentVerificationOutcomeStatus(status codingSubAgentQualityStatus) codingSubAgentQualityStatus {
	if status == codingSubAgentQualityMissing {
		return codingSubAgentQualityFailed
	}
	return status
}

func (c *codingSubAgentCallbacks) OnToken(delta string) {
	if c != nil && c.subagent != nil && c.subagent.onToken != nil {
		c.subagent.onToken(delta)
	}
}

func (c *codingSubAgentCallbacks) OnProgress(text string) {
	if c.subagent.onProgress != nil {
		c.subagent.onProgress(text)
	}
}

func (c *codingSubAgentCallbacks) OnToolCall(name string) {
	// Tool start/finish progress is emitted as structured Coding Agent events in
	// executeToolWithOutcome, which the UI can compact into one live status row.
}

// OnAssistantResponse implements agent.AssistantResponseObserver.
//
// The model states its purpose for the round before it calls a tool. That line
// is the round's white narration in the trail; without it the reader sees the
// tools of a round without knowing what that round was for.
//
// The final answer is not a narration: it arrives without tool calls and
// belongs to the answer bubble, so it is not emitted here.
func (c *codingSubAgentCallbacks) OnAssistantResponse(content string, hasToolCalls bool, iteration int) {
	if c == nil {
		return
	}
	// The round number is a COUNTER of the model's answers, not the loop's
	// iteration: the loop rewinds its iteration when it replans or a guard
	// refuses an answer, and two different rounds must never carry the same
	// number (the trail groups by it and would merge them).
	c.codingSetCurrentRound(c.codingCurrentRound() + 1)
	if !hasToolCalls {
		return
	}
	note := compactCodingAssistantNote(content)
	if note == "" {
		return
	}
	c.emitAssistantNoteEvent(note)
}

// codingSetCurrentRound records the model round the loop entered.
func (c *codingSubAgentCallbacks) codingSetCurrentRound(round int) {
	if c == nil || round <= 0 {
		return
	}
	c.currentRound.Store(int64(round))
}

// codingCurrentRound is the model round the trail is in. Zero means the event
// was emitted outside a round.
func (c *codingSubAgentCallbacks) codingCurrentRound() int {
	if c == nil {
		return 0
	}
	return int(c.currentRound.Load())
}

// codingToolEventModel is the model a tool ran on, when the trail names
// it. Only the advisor names one: the marker reads "已咨询顾问 · M4".
func (c *codingSubAgentCallbacks) codingToolEventModel(name string) string {
	if canonicalCodingSubAgentToolName(name) != codingAdvisorToolName {
		return ""
	}
	return c.codingAdvisorEventModel()
}

// codingAdvisorEventModel is the advisor model the trail names beside the
// advisor marker. It is empty until a consultation resolved its pair.
func (c *codingSubAgentCallbacks) codingAdvisorEventModel() string {
	if c == nil {
		return ""
	}
	c.advisorMu.Lock()
	defer c.advisorMu.Unlock()
	return strings.TrimSpace(c.advisorModel)
}

// codingAdvisorRecordModel remembers the advisor model of a resolved
// consultation so the trail can name it.
func (c *codingSubAgentCallbacks) codingAdvisorRecordModel(model string) {
	if c == nil {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	c.advisorMu.Lock()
	c.advisorModel = model
	c.advisorMu.Unlock()
}

// codingAdvisorForgetModel drops the advisor model again: the consultation
// failed, so no advice came back and the trail must not name a model.
func (c *codingSubAgentCallbacks) codingAdvisorForgetModel() {
	if c == nil {
		return
	}
	c.advisorMu.Lock()
	c.advisorModel = ""
	c.advisorMu.Unlock()
}

// emitAssistantNoteEvent publishes the round's purpose line.
func (c *codingSubAgentCallbacks) emitAssistantNoteEvent(note string) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseRunning, c.task, title, "")
	event.Event = codingAgentEventKindAssistantNote.String()
	event.Detail = note
	event.Round = c.codingCurrentRound()
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func compactCodingAssistantNote(text string) string {
	if codingAssistantNoteLooksInternal(text) {
		return ""
	}
	text = strings.Join(strings.Fields(strings.TrimSpace(textutil.SanitizeVisibleChatText(text))), " ")
	if text == "" || codingAssistantNoteLooksInternal(text) {
		return ""
	}
	return truncateRunesForSubAgent(text, 160)
}

func codingAssistantNoteLooksInternal(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return true
	}
	// Leaked reasoning-lane sentinels belong on the thinking panel, not as a
	// truncated assistant_note. Keep this check before sanitizing so history
	// that still stores U+0001 is hidden instead of shown as a duplicate dump.
	if strings.ContainsRune(text, '\x01') {
		return true
	}
	if strings.HasPrefix(text, "##") || strings.Contains(text, "## ") {
		return true
	}
	lower := strings.ToLower(text)
	for _, needle := range []string{
		"质量审计",
		"执行报告",
		"验证结果",
		"涉及文件",
		"验证状态",
		"探索状态",
		"diff 自检",
		"quality audit",
		"execution report",
		"计划执行结果",
		"执行步骤",
		"tool_call",
		"<think>",
		"</think>",
	} {
		if strings.Contains(text, needle) || strings.Contains(lower, needle) {
			return true
		}
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") && (strings.Contains(lower, `"name"`) || strings.Contains(lower, "tool")) {
		return true
	}
	return false
}

func (c *codingSubAgentCallbacks) emitToolStartedEvent(name, argsJSON string) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseRunning, c.task, title, "")
	event.Event = codingAgentEventKindToolStarted.String()
	event.Detail = strings.TrimSpace(name)
	event.Command = codingToolEventCommand(name, argsJSON)
	event.Target = codingToolEventTarget(name, argsJSON, c.projectPath())
	event.Files = codingToolEventFiles(name, argsJSON, c.projectPath())
	// The advisor is the only tool whose waiting state names a model and the
	// round it belongs to. The pending model is resolved read-only here: a
	// same-model pair short-circuits (R5) and never shows a waiting state.
	if canonicalCodingSubAgentToolName(name) == codingAdvisorToolName {
		event.Round = c.codingCurrentRound()
		event.Model = c.codingAdvisorPendingModel()
	}
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

// emitReadFilePreview sends a code:file_update event for a file that was
// successfully read, so the code preview panel shows it during execution.
// It reads the raw file content from disk (not the formatted tool output).
func (c *codingSubAgentCallbacks) emitReadFilePreview(filePath string) {
	if c == nil || c.subagent == nil || c.subagent.handler == nil || !codingTaskShouldEnableSourcePreview(c.task) {
		return
	}
	app := c.subagent.handler.app
	if app == nil || app.codeEventEmitter == nil {
		return
	}
	projectPath := c.projectPath()
	normalized := normalizeSubAgentCodeEventPath(filePath, projectPath)
	if normalized.displayPath == "" || normalized.absPath == "" {
		return
	}
	data, err := os.ReadFile(normalized.absPath)
	if err != nil {
		return
	}
	// Skip large or binary files.
	if len(data) > 256*1024 || !isCodePreviewTextContent(data) {
		return
	}
	fileName := filepath.Base(normalized.displayPath)
	// A read must not pop the right-hand panel open or steal the view: while the
	// pane is already visible the read fills a background tab; when it is closed
	// it stays closed. Only create/modify events open and focus the pane.
	app.codeEventEmitter.EmitCodeFileEvent(CodeFileEvent{
		SessionID: c.codeSessionID(),
		FilePath:  normalized.displayPath,
		FileName:  fileName,
		AbsPath:   normalized.absPath,
		Content:   string(data),
		OpType:    "read",
		Language:  detectLanguageFromExt(fileName),
		// Route with tab project path (managed task dir), not exec/working_dir.
		ProjectPath: c.previewRouteProjectPath(),
	})
}

// codeSessionID returns the active code session ID for preview routing.
func (c *codingSubAgentCallbacks) codeSessionID() string {
	if c != nil && c.subagent != nil && c.subagent.loopCtx != nil {
		if sessionID := strings.TrimSpace(c.subagent.loopCtx.codeSessionIDValue()); sessionID != "" {
			return sessionID
		}
	}
	return "subagent-workflow"
}

// previewRouteProjectPath is the frontend tab project path for code events.
// Pure-coding tabs use a managed task dir as identity while tools run under
// working_dir; routing with execDir causes shouldAcceptCodeEventForProject to drop events.
func (c *codingSubAgentCallbacks) previewRouteProjectPath() string {
	if c != nil && c.subagent != nil && c.subagent.loopCtx != nil {
		if tab := projectPathFromSessionOwnerID(c.subagent.loopCtx.UserID); tab != "" {
			return tab
		}
	}
	return c.projectPath()
}

func codingToolFinishedEventDetail(name, result string) string {
	detail := strings.TrimSpace(name)
	switch canonicalCodingSubAgentToolName(name) {
	case "read_file", "ssh_read_file", codeNavigationToolName:
	default:
		return detail
	}
	result = strings.TrimSpace(result)
	if !strings.HasPrefix(result, "{") || !strings.Contains(result, `"backend"`) {
		return detail
	}
	var payload struct {
		Backend   string  `json:"backend"`
		Operation string  `json:"operation"`
		Output    *string `json:"output"`
	}
	if json.Unmarshal([]byte(result), &payload) == nil &&
		strings.EqualFold(strings.TrimSpace(payload.Backend), "codegraph") &&
		strings.TrimSpace(payload.Operation) != "" && payload.Output != nil {
		return "codegraph"
	}
	return detail
}

func (c *codingSubAgentCallbacks) emitToolFinishedEvent(name, argsJSON, result string, outcome codingToolOutcome, duration time.Duration) {
	c.emitToolFinishedEventWithExecutionResult(name, argsJSON, codingToolExecutionResult{Text: result, Outcome: outcome}, duration)
}

func (c *codingSubAgentCallbacks) emitToolFinishedEventWithExecutionResult(name, argsJSON string, toolResult codingToolExecutionResult, duration time.Duration) {
	result, outcome := toolResult.Text, toolResult.Outcome
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseRunning, c.task, title, "")
	event.Event = codingAgentEventKindToolFinished.String()
	event.Detail = codingToolFinishedEventDetail(name, result)
	event.Command = codingToolEventCommand(name, argsJSON)
	event.Target = codingToolEventTarget(name, argsJSON, c.projectPath())
	event.Files = codingToolEventFiles(name, argsJSON, c.projectPath())
	event.Round = c.codingCurrentRound()
	if start, end := codingToolEventLineRange(name, argsJSON, result); start > 0 {
		event.StartLine = start
		event.EndLine = end
	}
	event.Model = c.codingToolEventModel(name)
	attachCodingToolFileChanges(&event, name, argsJSON, c.getDiffStat())
	if toolResult.HasFileLineDelta && len(event.Files) > 0 {
		change := CodingAgentFileChange{
			Path:      compactSubAgentPathText(event.Files[0]),
			Added:     toolResult.FileLineDeltaAdded,
			Removed:   toolResult.FileLineDeltaRemoved,
			HasCounts: true,
		}
		event.Added = change.Added
		event.Removed = change.Removed
		event.FileChanges = []CodingAgentFileChange{change}
	}
	if outcome == codingToolOutcomeSuccess {
		if toolResult.HasFileLineDeltaBaseline {
			if !c.rememberFileLineBaseline(toolResult.FileLineDeltaPath, toolResult.FileLineDeltaBaseline) {
				// A first operation diff is exact net evidence while it is the sole
				// mutation, even if its baseline missed the memory budget. Once a
				// later mutation occurs, trackFile downgrades it and this branch keeps
				// explicit unknown evidence instead of intermediate-byte precision.
				if toolResult.HasFileLineDelta && c.fileLineMutationCount(toolResult.FileLineDeltaPath) == 1 {
					c.rememberFileLineDelta(toolResult.FileLineDeltaPath, toolResult.FileLineDeltaAdded, toolResult.FileLineDeltaRemoved, codingToolLineDeltaReplacesFile(name), true)
				} else {
					c.rememberFileLineDelta(toolResult.FileLineDeltaPath, 0, 0, false, false)
				}
			}
		} else {
			c.rememberToolFileLineDeltas(name, event.FileChanges)
		}
	}
	event.Outcome = string(outcome)
	if outcome != codingToolOutcomeSuccess {
		event.Summary = compactCodingToolResultSummary(result)
		if codingSubAgentFailedToolLogIsDiagnostic(name, argsJSON, codingToolExecutionResult{Text: result, Outcome: outcome}) {
			event.Severity = "diagnostic"
		}
	}
	durationMS := duration.Milliseconds()
	if durationMS == 0 {
		durationMS = 1
	}
	event.DurationMS = durationMS
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func codingToolEventCommand(name, argsJSON string) string {
	name = canonicalCodingSubAgentToolName(name)
	if name != "bash" && name != "ssh" && name != remoteSSHBashToolName {
		return ""
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return ""
	}
	command, _ := args["command"].(string)
	if name == "ssh" && strings.TrimSpace(command) == "" {
		command, _ = args["initial_command"].(string)
	}
	return strings.TrimSpace(redactCodingSubAgentFreeformLogText(command))
}

func codingToolEventFiles(name, argsJSON, projectRoot string) []string {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return nil
	}
	path := firstNonEmptySubAgentString(
		codingToolEventArgString(args, "path"),
		codingToolEventArgString(args, "file"),
		codingToolEventArgString(args, "file_path"),
		codingToolEventArgString(args, "filename"),
		codingToolEventArgString(args, "target_path"),
	)
	if path == "" {
		return nil
	}
	return []string{codingAgentDisplayPath(path, projectRoot)}
}

// codingToolEventLineRange is the 1-based line window a read tool looked at.
// The trail shows it beside the file ("node.go (100~219)"), so the reader can
// see which part of a file the turn touched.
//
// The arguments name the window; the result text confirms it. A read without
// a window names none: the row then shows the file alone rather than a range
// the tool never used.
func codingToolEventLineRange(name, argsJSON, result string) (int, int) {
	canonical := canonicalCodingSubAgentToolName(name)
	switch canonical {
	case "read_file", "ssh_read_file":
	default:
		return 0, 0
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return 0, 0
	}
	start := 0
	if n, ok := codingSubAgentArgumentIntegerValue(args["start_line"]); ok && n >= 1 {
		start = int(n)
	}
	lines := 0
	if n, ok := codingSubAgentArgumentIntegerValue(args["lines"]); ok && n > 0 {
		lines = int(n)
	}
	end := 0
	if n, ok := codingSubAgentArgumentIntegerValue(args["end_line"]); ok && n >= 1 {
		end = int(n)
	}
	if end == 0 && lines > 0 {
		if start == 0 {
			start = 1
		}
		end = start + lines - 1
	}
	// The tool knows the window it really showed. Its marker wins over the
	// requested one: a file shorter than the request ends earlier.
	if shownStart, shownEnd, ok := codingToolResultLineWindow(result); ok {
		return shownStart, shownEnd
	}
	if start == 0 && end == 0 {
		return 0, 0
	}
	return start, end
}

// codingToolResultLineWindowMarkers are the shapes the read tools write the
// window in. The tools answer in the user's language, so BOTH twins are
// read: "(lines 100-219 of 219)" and "(total 500 lines, showing 100-219.
// Next: start_line=220)" in English, "(第 100-219 行，共 219 行)" and
// "(共 500 行，显示第 100-219 行。下一段: start_line=220)" in Chinese.
//
// The order matters: the more specific marker wins, so a result that
// carries both a file name and a window still resolves to the window.
var codingToolResultLineWindowMarkers = []struct {
	prefix    string
	separator string
}{
	{"showing ", "-"},
	{"显示第 ", " 行"},
	{"(第 ", " 行"},
	{"(lines ", " of "},
	{"lines ", "-"},
}

// codingToolResultLineWindow reads the window the read tools really showed.
// Without it the trail would name the REQUESTED window, which is wrong
// whenever the file was shorter than the request.
func codingToolResultLineWindow(result string) (int, int, bool) {
	for _, marker := range codingToolResultLineWindowMarkers {
		if start, end, ok := codingToolResultLineWindowMarker(result, marker.prefix, marker.separator); ok {
			return start, end, true
		}
	}
	return codingToolResultTailWindow(result)
}

// codingToolResultTailWindow reads the window of a tail read: the tool was
// asked for the last N lines ("offset"), so the window is the end of the
// file. Chinese: "(跳过前 7 行，显示最后 3 行，共 10 行)"; English:
// "(skipped first 7 lines, showing last 3 of 10 total)".
func codingToolResultTailWindow(result string) (int, int, bool) {
	if count, ok := codingToolResultNumberAfter(result, "显示最后 "); ok {
		total, ok := codingToolResultNumberAfter(result, "共 ")
		if !ok || total < count {
			return 0, 0, false
		}
		return total - count + 1, total, true
	}
	if count, ok := codingToolResultNumberAfter(result, "showing last "); ok {
		total, ok := codingToolResultNumberAfter(result, " of ")
		if !ok || total < count {
			return 0, 0, false
		}
		return total - count + 1, total, true
	}
	return 0, 0, false
}

// codingToolResultNumberAfter reads the number that follows a marker.
func codingToolResultNumberAfter(text, marker string) (int, bool) {
	at := strings.Index(text, marker)
	if at < 0 {
		return 0, false
	}
	return codingToolResultLeadingNumber(text[at+len(marker):])
}

// codingToolResultLeadingNumber reads the number a text starts with.
func codingToolResultLeadingNumber(text string) (int, bool) {
	text = strings.TrimLeft(text, " \t")
	end := 0
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	return codingToolEventLineNumber(text[:end])
}

func codingToolResultLineWindowMarker(result, prefix, separator string) (int, int, bool) {
	if result == "" {
		return 0, 0, false
	}
	at := strings.Index(result, prefix)
	if at < 0 {
		return 0, 0, false
	}
	tail := result[at+len(prefix):]
	cut := strings.Index(tail, separator)
	if cut < 0 {
		return 0, 0, false
	}
	start, ok := codingToolEventLineNumber(tail[:cut])
	if !ok {
		// The read tools also write "(lines 100-300 of 300)": the head carries
		// the whole window, not just its start. A head that is not a number
		// is a range, and the range IS the window the tool really showed.
		if dash := strings.Index(tail[:cut], "-"); dash > 0 {
			headStart, headStartOK := codingToolEventLineNumber(tail[:dash])
			headEnd, headEndOK := codingToolEventLineNumber(tail[dash+1 : cut])
			if headStartOK && headEndOK && headEnd >= headStart {
				return headStart, headEnd, true
			}
		}
		return 0, 0, false
	}
	// The end is the number the text starts with: the marker continues
	// after it ("219. Next: start_line=220", "219\n100: body").
	endTail := tail[cut+len(separator):]
	end, ok := codingToolResultLeadingNumber(endTail)
	if !ok || end < start {
		return 0, 0, false
	}
	return start, end, true
}

// codingToolEventLineNumber parses a positive decimal line number.
func codingToolEventLineNumber(text string) (int, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false
	}
	value := 0
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, false
		}
		value = value*10 + int(r-'0')
		if value > 1_000_000_000 {
			return 0, false
		}
	}
	if value < 1 {
		return 0, false
	}
	return value, true
}

// codingToolEventTarget is the file, glob, or symbol shown beside Search/Explore.
// Read and edit already surface their path through Files; this covers source
// search and code navigation, whose useful argument is often a pattern or query.
func codingToolEventTarget(name, argsJSON, projectRoot string) string {
	canonical := canonicalCodingSubAgentToolName(name)
	bare := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(canonical)), "ssh_")
	switch bare {
	case "bash", "glob", "ripgrep", "grep", "search_files", "grep_search", "list_directory", "list_dir", "code_navigation", "code_search", "spawn_coding_agent", "todo_write", "ocr_recognize":
	default:
		return ""
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || len(args) == 0 {
		return ""
	}
	if bare == "bash" {
		return codingShellInquiryTarget(codingToolEventArgString(args, "command"), projectRoot)
	}
	if bare == "spawn_coding_agent" || bare == "todo_write" {
		shown := codingSpawnEventTarget(args)
		if bare == "todo_write" {
			shown = codingTodoEventTarget(args)
		}
		shown = strings.Join(strings.Fields(redactCodingSubAgentFreeformLogText(shown)), " ")
		return truncateRunesForSubAgent(shown, 120)
	}
	pattern := strings.Join(strings.Fields(redactCodingSubAgentFreeformLogText(firstNonEmptySubAgentString(
		codingToolEventArgString(args, "pattern"),
		codingToolEventArgString(args, "query"),
		codingToolEventArgString(args, "glob"),
		codingToolEventArgString(args, "glob_pattern"),
		codingToolEventArgString(args, "regex"),
		codingToolEventArgString(args, "file_pattern"),
	))), " ")
	rawPath := firstNonEmptySubAgentString(
		codingToolEventArgString(args, "path"),
		codingToolEventArgString(args, "file"),
		codingToolEventArgString(args, "file_path"),
		codingToolEventArgString(args, "filename"),
		codingToolEventArgString(args, "target_path"),
		codingToolEventArgString(args, "image_path"),
		codingToolEventArgString(args, "directory"),
		codingToolEventArgString(args, "dir"),
	)
	path := ""
	// Searching the project root is not a filename. Keep the pattern instead of
	// the repo folder name, which codingAgentDisplayPath would otherwise show.
	if !codingToolEventPathIsProjectRoot(rawPath, projectRoot) {
		path = codingAgentDisplayPath(rawPath, projectRoot)
		if path == "." {
			path = ""
		}
	}
	if bare == "list_directory" || bare == "list_dir" {
		pattern = ""
	}
	switch {
	case pattern != "" && path != "" && pattern != path && codingToolEventPathLooksLikeFile(path):
		// File first so a short trail keeps the filename when the pattern is long.
		return truncateRunesForSubAgent(path+" · "+pattern, 120)
	case pattern != "" && path != "" && pattern != path:
		return truncateRunesForSubAgent(pattern+" · "+path, 120)
	case path != "":
		return truncateRunesForSubAgent(path, 120)
	default:
		return truncateRunesForSubAgent(pattern, 120)
	}
}

// codingSpawnEventTarget is the child task. A batch uses the first agent and
// ignores the single-agent task field, matching the tool's own precedence.
func codingSpawnEventTarget(args map[string]interface{}) string {
	if agents, ok := args["agents"].([]interface{}); ok && len(agents) > 0 {
		for _, raw := range agents {
			item, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			if task := codingToolEventArgString(item, "task"); task != "" {
				return task
			}
		}
	}
	return codingToolEventArgString(args, "task")
}

// codingTodoEventTarget is the step being updated. A status-only merge has no
// sentence, so the row does not invent one from the task title.
func codingTodoEventTarget(args map[string]interface{}) string {
	items := codingTodoEventItems(args["todos"])
	if len(items) == 0 {
		items = codingTodoEventItems(args["tasks"])
	}
	first := ""
	for _, item := range items {
		content := strings.TrimSpace(firstNonEmptySubAgentString(
			codingToolEventArgString(item, "content"),
			codingToolEventArgString(item, "title"),
		))
		if content == "" {
			continue
		}
		if first == "" {
			first = content
		}
		status := strings.ToLower(codingToolEventArgString(item, "status"))
		if status == "in_progress" || status == "in-progress" {
			return content
		}
	}
	return first
}

func codingTodoEventItems(raw interface{}) []map[string]interface{} {
	list, ok := raw.([]interface{})
	if !ok {
		return nil
	}
	items := make([]map[string]interface{}, 0, len(list))
	for _, entry := range list {
		item, ok := entry.(map[string]interface{})
		if ok {
			items = append(items, item)
		}
	}
	return items
}

func codingToolEventPathIsProjectRoot(path, projectRoot string) bool {
	path = strings.TrimSpace(path)
	if path == "" || path == "." || path == "./" || path == `.\` {
		return true
	}
	display := codingAgentNormalizeSlashPath(path)
	if display == "" || display == "." || display == "/" {
		return true
	}
	root := codingAgentNormalizeSlashPath(projectRoot)
	if root == "" {
		return false
	}
	if codingAgentHasDriveLetter(display) || codingAgentHasDriveLetter(root) {
		return strings.EqualFold(display, root)
	}
	return display == root
}

func codingToolEventPathLooksLikeFile(path string) bool {
	base := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		base = path[i+1:]
	}
	return base != "" && base != "." && base != ".." && strings.Contains(base, ".")
}

// codingShellInquiryTarget is the file or symbol for source search and
// codegraph-style exploration. Other shell commands stay unlabeled.
func codingShellInquiryTarget(command, projectRoot string) string {
	if target := codingShellExplorationTarget(command, projectRoot); target != "" {
		return target
	}
	return codingShellContentSearchTarget(command, projectRoot)
}

// codingShellContentSearchTarget covers findstr / Select-String / rg. The
// coding agent uses these from bash while reading a project, and they were
// collapsing into a generic shell line.
func codingShellContentSearchTarget(command, projectRoot string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	shown := ""
	for _, segment := range shellCommandSegments(command) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		name := strings.ToLower(commandNameBase(segment[0]))
		switch name {
		case "findstr":
			shown = codingFindstrTarget(segment[1:], projectRoot)
		case "select-string", "sls":
			shown = codingSelectStringTarget(segment[1:], projectRoot)
		case "rg", "ripgrep", "grep":
			shown = codingRipgrepShellTarget(segment[1:], projectRoot)
		}
		if shown != "" {
			break
		}
	}
	if shown == "" && strings.Contains(strings.ToLower(command), "findstr") {
		shown = codingLooseFindstrTarget(command, projectRoot)
	}
	if codingShownIsPatternOnly(shown) && strings.Contains(command, "|") {
		if file := codingPipelineReaderFile(command); file != "" {
			shown = codingFormatSearchTarget(shown, file, projectRoot)
		}
	}
	return shown
}

// codingShownIsPatternOnly is a search string that does not already name a file.
func codingShownIsPatternOnly(shown string) bool {
	shown = strings.TrimSpace(shown)
	return shown != "" && !strings.Contains(shown, " · ") && !strings.ContainsAny(shown, `/\`)
}

// codingLooseFindstrTarget reads findstr out of a cmd /c script. Those quotes
// are escaped as \", which the shell splitter does not keep as one command.
func codingLooseFindstrTarget(command, projectRoot string) string {
	clause := codingFindstrCommandClause(command)
	if clause == "" {
		return ""
	}
	patterns := codingFindstrCPatterns(clause)
	file := codingFindstrClauseFile(clause, patterns)
	if len(patterns) == 0 && file == "" {
		return ""
	}
	return codingFormatSearchTarget(strings.Join(patterns, " | "), file, projectRoot)
}

func codingFindstrCommandClause(command string) string {
	lower := strings.ToLower(command)
	for i := 0; i+len("findstr") <= len(lower); i++ {
		end := i + len("findstr")
		if lower[i:end] != "findstr" || !codingFindstrAtCommand(command, i) {
			continue
		}
		if end < len(command) {
			next := command[end]
			if (next >= 'A' && next <= 'Z') || (next >= 'a' && next <= 'z') || next == '_' {
				continue
			}
		}
		rest := command[i+len("findstr"):]
		return strings.Trim(codingUnquotedClause(rest), `"'`)
	}
	return ""
}

func codingPrefixEndsWithCommandFlag(prefix string, flags ...string) bool {
	lower := strings.ToLower(prefix)
	for _, flag := range flags {
		if !strings.HasSuffix(lower, flag) {
			continue
		}
		before := len(lower) - len(flag)
		if before == 0 {
			return true
		}
		switch lower[before-1] {
		case ' ', '\t', ';', '|', '&', '(', '\n':
			return true
		}
	}
	return false
}

func codingFindstrAtCommand(command string, i int) bool {
	if i == 0 {
		return true
	}
	prefix := strings.TrimRight(command[:i], " \t\"")
	if codingPrefixEndsWithCommandFlag(prefix, "/c", "-c", "-command") {
		return true
	}
	j := i - 1
	for j >= 0 && (command[j] == ' ' || command[j] == '\t' || command[j] == '"') {
		j--
	}
	if j < 0 {
		return true
	}
	switch command[j] {
	case ';', '|', '&', '(', '\n':
		return true
	default:
		return false
	}
}

func codingUnquotedClause(rest string) string {
	var b strings.Builder
	quote := byte(0)
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if quote == '"' && ch == '\\' && i+1 < len(rest) && rest[i+1] == '"' {
			b.WriteString(`\"`)
			i++
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			b.WriteByte(ch)
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			b.WriteByte(ch)
			continue
		}
		if ch == ';' || ch == '|' || ch == '&' || ch == '\n' {
			break
		}
		b.WriteByte(ch)
	}
	return strings.TrimSpace(b.String())
}

func codingFindstrCPatterns(clause string) []string {
	var patterns []string
	for i := 0; i < len(clause); i++ {
		if i+3 > len(clause) || !strings.EqualFold(clause[i:i+3], "/c:") {
			continue
		}
		value, next := codingFindstrCValue(clause[i+3:])
		if value != "" {
			patterns = append(patterns, value)
		}
		i += 2 + next
	}
	return patterns
}

func codingFindstrCValue(rest string) (string, int) {
	if strings.HasPrefix(rest, `\"`) {
		end := strings.Index(rest[2:], `\"`)
		if end >= 0 {
			return rest[2 : 2+end], 2 + end + 2
		}
	}
	if strings.HasPrefix(rest, `"`) {
		end := strings.Index(rest[1:], `"`)
		if end >= 0 {
			return rest[1 : 1+end], 1 + end + 1
		}
	}
	end := len(rest)
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		end = i
	}
	return strings.Trim(rest[:end], `"'`), end
}

func codingFindstrClauseFile(clause string, patterns []string) string {
	cleaned := clause
	for _, pattern := range patterns {
		cleaned = strings.ReplaceAll(cleaned, `/c:\"`+pattern+`\"`, " ")
		cleaned = strings.ReplaceAll(cleaned, `/c:"`+pattern+`"`, " ")
		cleaned = strings.ReplaceAll(cleaned, `/c:`+pattern, " ")
	}
	file := ""
	for _, token := range strings.Fields(cleaned) {
		token = strings.Trim(token, `"'`)
		if token == "" || strings.HasPrefix(token, "/") {
			continue
		}
		if strings.ContainsAny(token, `/\`) || strings.Contains(token, ".") {
			file = token
		}
	}
	file = strings.Trim(file, `"'`)
	for strings.Contains(file, `\\`) {
		file = strings.ReplaceAll(file, `\\`, `\`)
	}
	return file
}

// codingPipelineReaderFile is the path a pipe feeds into Select-String or findstr,
// such as Get-Content build\selftest_before.txt | Select-String.
func codingPipelineReaderFile(command string) string {
	fields := shellCommandFields(command)
	var segment []string
	reader := ""
	piped := false
	finish := func() string {
		seg := stripVerificationCommandPrefixes(segment)
		segment = nil
		// 2>&1 is split into "2>" and "1". Neither is a new program.
		if codingSegmentIsRedirectNoise(seg) {
			return ""
		}
		name := strings.ToLower(commandNameBase(seg[0]))
		if piped && codingShellNameIsContentSearch(name) && reader != "" {
			return reader
		}
		if file := codingReaderCommandFile(name, seg[1:]); file != "" {
			reader = file
		} else {
			reader = ""
		}
		return ""
	}
	for _, field := range fields {
		token := normalizeShellCommandToken(field)
		if token == "|" || token == "&" {
			finish()
			// "&" only keeps 2>&1 in the same command. A file is attached
			// when a later "|" actually pipes that command into the search.
			if token == "|" {
				piped = true
			}
			continue
		}
		if isShellCommandBoundary(token) {
			if file := finish(); file != "" {
				return file
			}
			piped = false
			reader = ""
			continue
		}
		segment = append(segment, token)
	}
	return finish()
}

func codingSegmentIsRedirectNoise(seg []string) bool {
	if len(seg) == 0 {
		return true
	}
	if len(seg) != 1 {
		return false
	}
	token := seg[0]
	if token == "1" || token == "2" || token == "&1" {
		return true
	}
	redir, _ := codingShellRedirection(token)
	return redir
}

// codingCommandLooksLikeTextSearch reports Select-String, findstr, rg, or grep.
// A directory listing or a build command is not a search.
func codingCommandLooksLikeTextSearch(command string) bool {
	lower := strings.ToLower(command)
	for _, name := range []string{"select-string", "findstr", "ripgrep"} {
		if strings.Contains(lower, name) {
			return true
		}
	}
	flattened := strings.NewReplacer("|", " ", ";", " ", "&", " ", "\n", " ").Replace(lower)
	for _, field := range strings.Fields(flattened) {
		field = strings.Trim(field, `"'`)
		if i := strings.LastIndexAny(field, `/\`); i >= 0 {
			field = field[i+1:]
		}
		switch field {
		case "rg", "grep", "egrep", "fgrep", "sls":
			return true
		}
	}
	return false
}

func codingShellNameIsContentSearch(name string) bool {
	switch name {
	case "findstr", "select-string", "sls", "rg", "ripgrep", "grep":
		return true
	default:
		return false
	}
}

func codingReaderCommandFile(name string, args []string) string {
	switch name {
	case "get-content", "gc", "type", "cat", "more", "less":
	default:
		return ""
	}
	if file := firstNonEmptySubAgentString(codingShellFlagValue(args, "-path"), codingShellFlagValue(args, "-literalpath")); file != "" {
		return file
	}
	positionals := codingReaderPositionals(args)
	for i := len(positionals) - 1; i >= 0; i-- {
		if strings.ContainsAny(positionals[i], `/\`) || strings.Contains(positionals[i], ".") {
			return positionals[i]
		}
	}
	if len(positionals) == 0 {
		return ""
	}
	return positionals[len(positionals)-1]
}

func codingReaderPositionals(args []string) []string {
	kept := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		token := strings.TrimSpace(args[i])
		if token == "" || token == "--" {
			continue
		}
		if strings.HasPrefix(token, "-") {
			if codingReaderFlagTakesValue(token) && i+1 < len(args) {
				i++
			}
			continue
		}
		if codingShellSkipRedirection(args, &i) {
			continue
		}
		kept = append(kept, strings.Trim(token, `"'`))
	}
	return kept
}

func codingReaderFlagTakesValue(flag string) bool {
	switch strings.ToLower(strings.TrimSpace(flag)) {
	case "-tail", "-totalcount", "-first", "-last", "-head", "-encoding":
		return true
	default:
		return false
	}
}

func codingFindstrTarget(args []string, projectRoot string) string {
	positionals := make([]string, 0, len(args))
	var cPatterns []string
	for i := 0; i < len(args); i++ {
		token := strings.TrimSpace(args[i])
		if token == "" {
			continue
		}
		// /c:text is one search string. A bare /c: takes the next argument.
		if strings.EqualFold(token, "/c:") && i+1 < len(args) {
			if value := strings.Trim(strings.TrimSpace(args[i+1]), `"'`); value != "" && !strings.HasPrefix(value, "/") {
				cPatterns = append(cPatterns, value)
				i++
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(token), "/c:") {
			if value := strings.Trim(token[3:], `"'`); value != "" {
				cPatterns = append(cPatterns, value)
			}
			continue
		}
		if strings.HasPrefix(token, "/") {
			continue
		}
		if codingShellSkipRedirection(args, &i) {
			continue
		}
		positionals = append(positionals, strings.Trim(token, `"'`))
	}
	if len(cPatterns) > 0 {
		file := ""
		if len(positionals) > 0 {
			file = positionals[len(positionals)-1]
		}
		return codingFormatSearchTarget(strings.Join(cPatterns, " | "), file, projectRoot)
	}
	return codingSearchPatternAndFile(positionals, projectRoot)
}

func codingSelectStringTarget(args []string, projectRoot string) string {
	file := firstNonEmptySubAgentString(
		codingShellFlagValue(args, "-path"),
		codingShellFlagValue(args, "-literalpath"),
	)
	pattern := codingShellFlagValue(args, "-pattern")
	if file == "" && pattern == "" {
		return codingSearchPatternAndFile(codingShellPositionals(args), projectRoot)
	}
	return codingFormatSearchTarget(pattern, file, projectRoot)
}

func codingRipgrepShellTarget(args []string, projectRoot string) string {
	pattern := firstNonEmptySubAgentString(
		codingShellFlagValue(args, "-e"),
		codingShellFlagValue(args, "--regexp"),
	)
	positionals := codingShellPositionals(args)
	if pattern != "" {
		file := ""
		if len(positionals) > 0 {
			file = positionals[len(positionals)-1]
		}
		return codingFormatSearchTarget(pattern, file, projectRoot)
	}
	if len(positionals) == 0 {
		return ""
	}
	if len(positionals) == 1 {
		return truncateRunesForSubAgent(strings.Join(strings.Fields(redactCodingSubAgentFreeformLogText(positionals[0])), " "), 120)
	}
	joined := strings.Join(positionals[:len(positionals)-1], " ")
	return codingFormatSearchTarget(joined, positionals[len(positionals)-1], projectRoot)
}

func codingShellPositionals(args []string) []string {
	kept := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		token := strings.TrimSpace(args[i])
		if token == "" || token == "--" {
			continue
		}
		if strings.HasPrefix(token, "-") {
			if !strings.Contains(token, "=") && codingShellFlagTakesValue(token) && i+1 < len(args) {
				i++
			}
			continue
		}
		if codingShellSkipRedirection(args, &i) {
			continue
		}
		kept = append(kept, strings.Trim(token, `"'`))
	}
	return kept
}

func codingSearchPatternAndFile(positionals []string, projectRoot string) string {
	if len(positionals) == 0 {
		return ""
	}
	if len(positionals) == 1 {
		return codingFormatSearchTarget(positionals[0], "", projectRoot)
	}
	return codingFormatSearchTarget(strings.Join(positionals[:len(positionals)-1], " "), positionals[len(positionals)-1], projectRoot)
}

func codingFormatSearchTarget(pattern, file, projectRoot string) string {
	pattern = strings.Join(strings.Fields(redactCodingSubAgentFreeformLogText(pattern)), " ")
	shownFile := ""
	if strings.TrimSpace(file) != "" && !codingToolEventPathIsProjectRoot(file, projectRoot) {
		shownFile = codingAgentDisplayPath(file, projectRoot)
		if shownFile == "." {
			shownFile = ""
		}
	}
	switch {
	case shownFile != "" && pattern != "" && pattern != shownFile:
		return truncateRunesForSubAgent(shownFile+" · "+pattern, 120)
	case shownFile != "":
		return truncateRunesForSubAgent(shownFile, 120)
	default:
		return truncateRunesForSubAgent(pattern, 120)
	}
}

// codingShellExplorationTarget is the symbol or file for codegraph, gopls, and
// lsp-cli. Those run through bash, so the raw command would otherwise collapse
// into a generic shell line.
func codingShellExplorationTarget(command, projectRoot string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	// Ordinary builds and tests never need a shell split.
	lowered := strings.ToLower(command)
	if !strings.Contains(lowered, "codegraph") && !strings.Contains(lowered, "gopls") && !strings.Contains(lowered, "lsp-cli") {
		return ""
	}
	for _, segment := range shellCommandSegments(command) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) < 2 {
			continue
		}
		name := strings.ToLower(commandNameBase(segment[0]))
		verb := strings.ToLower(strings.TrimSpace(segment[1]))
		switch name {
		case "codegraph":
			if verb != "explore" && verb != "node" {
				continue
			}
			arg := codingShellPositionalText(segment[2:])
			// explore queries are symbols (handler.ServeHTTP). Only node is a file.
			if verb == "node" {
				if shown := codingShellExplorationFile(arg, projectRoot); shown != "" {
					return shown
				}
			}
			shown := strings.Join(strings.Fields(redactCodingSubAgentFreeformLogText(arg)), " ")
			if shown == "" {
				return verb
			}
			return truncateRunesForSubAgent(shown, 120)
		case "gopls":
			if verb != "definition" && verb != "references" && verb != "implementation" {
				continue
			}
			if shown := codingShellExplorationFile(codingShellPositionalText(segment[2:]), projectRoot); shown != "" {
				return shown
			}
			return verb
		case "lsp-cli":
			file := codingShellFlagValue(segment, "--file")
			query := strings.Join(strings.Fields(redactCodingSubAgentFreeformLogText(codingShellFlagValue(segment, "--query"))), " ")
			shown := codingShellExplorationFile(file, projectRoot)
			switch {
			case shown != "" && query != "" && query != shown:
				return truncateRunesForSubAgent(shown+" · "+query, 120)
			case shown != "":
				return shown
			case query != "":
				return truncateRunesForSubAgent(query, 120)
			}
		}
	}
	return ""
}

func codingShellPositionalText(args []string) string {
	return strings.Join(codingShellPositionals(args), " ")
}

// codingShellSkipRedirection drops > / 2> / 2>&1 so the redirect target is not
// shown as the file being searched. The index points at the redirect token.
func codingShellSkipRedirection(args []string, i *int) bool {
	token := strings.TrimSpace(args[*i])
	redir, attached := codingShellRedirection(token)
	if !redir {
		return false
	}
	if !attached && *i+1 < len(args) {
		next := strings.TrimSpace(args[*i+1])
		if next != "" && !strings.HasPrefix(next, "-") && !strings.HasPrefix(next, "/") {
			if _, nextRedir := codingShellRedirection(next); !nextRedir && !isShellCommandBoundary(next) {
				*i++
			}
		}
	}
	return true
}

func codingShellRedirection(token string) (redir bool, targetAttached bool) {
	token = strings.Trim(strings.TrimSpace(token), `"'`)
	idx := strings.Index(token, ">")
	if idx < 0 {
		return false, false
	}
	prefix := token[:idx]
	if prefix != "" && prefix != "&" && (len(prefix) != 1 || prefix[0] < '0' || prefix[0] > '9') {
		return false, false
	}
	rest := token[idx:]
	if strings.HasPrefix(rest, ">>") {
		rest = rest[2:]
	} else {
		rest = rest[1:]
	}
	return true, rest != ""
}

func codingShellFlagTakesValue(flag string) bool {
	flag = strings.TrimSpace(flag)
	// -A/-B/-C take a number. Their lowercase twins (-a/-b/-c) are booleans on rg.
	switch flag {
	case "-A", "-B", "-C":
		return true
	}
	switch strings.ToLower(flag) {
	case "--limit", "--line", "--column", "--offset", "--max",
		"-g", "--glob", "-e", "--regexp", "-m", "--max-count":
		return true
	default:
		return false
	}
}

func codingShellFlagValue(args []string, flag string) string {
	flag = strings.ToLower(strings.TrimSpace(flag))
	for i := 0; i < len(args); i++ {
		token := strings.TrimSpace(args[i])
		lower := strings.ToLower(token)
		if lower == flag && i+1 < len(args) {
			value := strings.Trim(strings.TrimSpace(args[i+1]), `"'`)
			if value == "" || strings.HasPrefix(value, "-") {
				return ""
			}
			return value
		}
		if strings.HasPrefix(lower, flag+"=") {
			return strings.Trim(strings.TrimSpace(token[len(flag)+1:]), `"'`)
		}
	}
	return ""
}

func codingShellExplorationFile(token, projectRoot string) string {
	file := codingShellFilePath(token)
	if file == "" || codingToolEventPathIsProjectRoot(file, projectRoot) {
		return ""
	}
	display := codingAgentDisplayPath(file, projectRoot)
	if display == "" || display == "." {
		display = strings.ReplaceAll(file, "\\", "/")
	}
	return truncateRunesForSubAgent(display, 120)
}

func codingShellFilePath(token string) string {
	token = strings.TrimSpace(strings.Trim(token, `"'`))
	if token == "" {
		return ""
	}
	if i := strings.IndexAny(token, " \t"); i > 0 {
		token = token[:i]
	}
	prefix := ""
	rest := token
	if len(rest) >= 3 && rest[1] == ':' && (rest[2] == '/' || rest[2] == '\\') {
		prefix = rest[:2]
		rest = rest[2:]
	}
	if i := strings.Index(rest, ":"); i >= 0 {
		rest = rest[:i]
	}
	return prefix + rest
}

// codingAgentDisplayPath is the trail/preview path: repo-relative slashes when
// the file is inside projectRoot. Absolute leftovers stay intact so preview
// and diff matching can still resolve them; the GUI shortens those for display.
func codingAgentDisplayPath(path, projectRoot string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	display := codingAgentNormalizeSlashPath(path)
	root := codingAgentNormalizeSlashPath(projectRoot)
	if rel, ok := codingAgentRelativizeSlash(display, root); ok {
		display = rel
	}
	display = strings.TrimPrefix(display, "./")
	if display == "" || display == "." {
		display = strings.ReplaceAll(filepath.Base(strings.ReplaceAll(path, "/", string(filepath.Separator))), "\\", "/")
	}
	return compactSubAgentPathText(display)
}

func codingAgentNormalizeSlashPath(path string) string {
	path = strings.ReplaceAll(strings.TrimSpace(path), "\\", "/")
	if path == "" {
		return ""
	}
	drive := ""
	abs := strings.HasPrefix(path, "/")
	if len(path) >= 2 && path[1] == ':' {
		drive = strings.ToUpper(path[:2])
		path = path[2:]
		if strings.HasPrefix(path, "/") {
			abs = true
			path = path[1:]
		} else {
			abs = false
		}
	} else if abs {
		path = strings.TrimPrefix(path, "/")
	}
	parts := strings.Split(path, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
				continue
			}
			if !abs && drive == "" {
				out = append(out, "..")
			}
		default:
			out = append(out, part)
		}
	}
	joined := strings.Join(out, "/")
	switch {
	case drive != "" && abs && joined == "":
		return drive + "/"
	case drive != "" && abs:
		return drive + "/" + joined
	case drive != "" && joined == "":
		return drive
	case drive != "":
		return drive + "/" + joined
	case abs:
		return "/" + joined
	default:
		return joined
	}
}

func codingAgentHasDriveLetter(path string) bool {
	return len(path) >= 2 && path[1] == ':' && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z'))
}

func codingAgentRelativizeSlash(path, root string) (string, bool) {
	if path == "" || root == "" || root == "." {
		return "", false
	}
	// Windows paths are case-insensitive. Remote Linux paths are not —
	// folding /opt/App onto /opt/app would invent a file that is not there.
	ignoreCase := codingAgentHasDriveLetter(path) || codingAgentHasDriveLetter(root)
	equal := path == root
	if ignoreCase {
		equal = strings.EqualFold(path, root)
	}
	if equal {
		base := filepath.Base(strings.ReplaceAll(path, "/", string(filepath.Separator)))
		if base == "" || base == "." || base == string(filepath.Separator) {
			return path, true
		}
		return strings.ReplaceAll(base, "\\", "/"), true
	}
	prefix := root
	if !strings.HasSuffix(root, "/") {
		prefix += "/"
	}
	if ignoreCase {
		if !strings.HasPrefix(strings.ToLower(path), strings.ToLower(prefix)) {
			return "", false
		}
	} else if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	if len(path) <= len(prefix) {
		return "", false
	}
	return path[len(prefix):], true
}

func codingToolEventArgString(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

func compactCodingToolResultSummary(result string) string {
	result = firstDiagnosticCodingToolResultLine(result)
	if result == "" {
		return ""
	}
	return truncateRunesForSubAgent(result, 180)
}

func firstDiagnosticCodingToolResultLine(result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(result, "\r\n", "\n"), "\n")
	firstStderr := ""
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if detail, ok := strings.CutPrefix(line, "[stderr]"); ok {
			detail = strings.TrimSpace(detail)
			if detail == "" {
				continue
			}
			if firstStderr == "" {
				firstStderr = detail
			}
			if isLikelyCodingToolFailureDiagnostic(detail) {
				return detail
			}
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || isCodingToolCommandStatusLine(line) {
			continue
		}
		if isLikelyCodingToolFailureDiagnostic(line) {
			return line
		}
	}
	if firstStderr != "" {
		return firstStderr
	}
	return firstLine(result)
}

func isCodingToolCommandStatusLine(line string) bool {
	line = strings.ToLower(strings.TrimSpace(line))
	return strings.HasPrefix(line, "command exited with code") ||
		strings.HasPrefix(line, "command timed out") ||
		strings.HasPrefix(line, "command cancelled") ||
		line == "fail" ||
		strings.HasPrefix(line, "fail\t") ||
		isCodingToolExitStatusOnlyLine(line)
}

func isCodingToolExitStatusOnlyLine(line string) bool {
	line = strings.Trim(strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(line))), " "), ".")
	for _, prefix := range []string{"error:", "error "} {
		if strings.HasPrefix(line, prefix) {
			line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
			break
		}
	}
	for _, prefix := range []string{"command failed:", "process failed:", "script failed:", "task failed:"} {
		if strings.HasPrefix(line, prefix) {
			line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
			break
		}
	}
	for _, exact := range []string{"command failed", "process failed", "script failed", "task failed"} {
		if line == exact {
			return true
		}
	}
	for _, prefix := range []string{
		"exit status ",
		"exit code ",
		"exited with code ",
		"process exited with code ",
		"process completed with exit code ",
		"command exited with code ",
		"command failed with exit code ",
		"command failed with code ",
		"script failed with exit code ",
		"task failed with exit code ",
	} {
		if strings.HasPrefix(line, prefix) && codingToolExitStatusSuffixIsCode(strings.TrimSpace(strings.TrimPrefix(line, prefix))) {
			return true
		}
	}
	return false
}

func codingToolExitStatusSuffixIsCode(suffix string) bool {
	suffix = strings.Trim(suffix, " .:()[]")
	if suffix == "" {
		return false
	}
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isLikelyCodingToolFailureDiagnostic(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	if lower == "" {
		return false
	}
	if isNonFailureDiagnosticNoise(lower) {
		return false
	}
	for _, marker := range []string{
		"error:",
		"error ",
		"error[",
		"errors",
		"fatal:",
		"panic:",
		"fail:",
		"fail ",
		"failed",
		"failure",
		"build failed",
		"compilation failed",
		"typecheck failed",
		"traceback",
		"segmentation fault",
		"signal: killed",
		"exit status",
		"permission denied",
		"attributeerror:",
		"importerror:",
		"modulenotfounderror:",
		"nameerror:",
		"referenceerror:",
		"syntaxerror:",
		"typeerror:",
		"undefined:",
		"cannot find",
		"not found",
		"does not exist",
		"no such file",
		"syntax error",
		"type error",
		"assert ",
		"assertion",
		"expected",
		"received",
		"want ",
		"want:",
		"exception",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isNonFailureDiagnosticNoise(lower string) bool {
	for _, marker := range []string{
		"0 error",
		"0 errors",
		"no error",
		"no errors",
		"0 assertion",
		"0 assertions",
		"no assertion",
		"no assertions",
		"without error",
		"without errors",
	} {
		if subAgentSummaryContainsEmptyVerificationPhrase(lower, marker) {
			return true
		}
	}
	return false
}

func (c *codingSubAgentCallbacks) emitDiffUpdatedEvent(path string, count int) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseRunning, c.task, title, "")
	event.Event = codingAgentEventKindDiffUpdated.String()
	path = strings.TrimSpace(path)
	display := compactSubAgentPathText(path)
	if display == "" {
		event.Detail = fmt.Sprintf("%d files", count)
	} else {
		added, removed := c.fileDiffStat(display)
		event.Detail = formatCodingAgentEditedFileCard(display, added, removed)
		event.Files = []string{display}
		event.Added = added
		event.Removed = removed
		if added > 0 || removed > 0 {
			event.FileChanges = []CodingAgentFileChange{{Path: display, Added: added, Removed: removed}}
		}
	}
	event.Count = count
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func (c *codingSubAgentCallbacks) fileDiffStat(path string) (added, removed int) {
	return lookupSubAgentFileDiffStat(c.getDiffStat(), path)
}

func formatCodingAgentEditedFileCard(path string, added, removed int) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "Edited file"
	}
	if added > 0 || removed > 0 {
		return fmt.Sprintf("Edited %s (+%d -%d)", path, added, removed)
	}
	return "Edited " + path
}

func (c *codingSubAgentCallbacks) emitDiffSummaryEvent(filesModified, filesCreated []string, diffSummary string) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	snapshot := newCodingDiffSnapshot(filesModified, filesCreated, diffSummary)
	if snapshot.Count() == 0 {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	emitCodingAgentEvent(c.subagent.onProgress, newCodingAgentDiffSummaryEventWithStat(c.task, title, snapshot, mergeSubAgentDiffStat(c.getDiffStat(), c.getFileLineDeltas())))
}

func (c *codingSubAgentCallbacks) emitFileActivitySummaryEvent(filesRead, filesModified, filesCreated []string) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	filesRead = uniqueSortedSubAgentStrings(filesRead)
	filesModified = uniqueSortedSubAgentStrings(filesModified)
	filesCreated = uniqueSortedSubAgentStrings(filesCreated)
	outcome := "none"
	if len(filesModified) > 0 || len(filesCreated) > 0 {
		outcome = "changed"
	} else if len(filesRead) > 0 {
		outcome = "read_only"
	}
	detail := fmt.Sprintf("read %d / modified %d / created %d", len(filesRead), len(filesModified), len(filesCreated))
	summary := detail
	if len(filesCreated) > 0 || len(filesModified) > 0 {
		summary = fmt.Sprintf("%s; changed: %s", detail, compactSubAgentFileList(append(filesCreated, filesModified...), 5))
	} else if len(filesRead) > 0 {
		summary = fmt.Sprintf("%s; read: %s", detail, compactSubAgentFileList(filesRead, 5))
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, c.task, title, "")
	event.Event = codingAgentEventKindFileActivitySummary.String()
	event.Outcome = outcome
	event.Detail = detail
	event.Summary = truncateRunesForSubAgent(summary, 240)
	event.Count = len(filesRead) + len(filesModified) + len(filesCreated)
	event.Files = limitSubAgentStringSlice(uniqueSortedSubAgentStrings(append(filesCreated, filesModified...)), codingSubAgentResultFilesMax)
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func (c *codingSubAgentCallbacks) emitDiffCheckEvent(checked bool, diffSummary string, modifiedCount int) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, c.task, title, "")
	event.Event = codingAgentEventKindDiffCheck.String()
	event.Count = modifiedCount
	switch {
	case checked && strings.TrimSpace(diffSummary) != "":
		event.Outcome = "checked"
		event.Summary = truncateRunesForSubAgent(firstLine(diffSummary), 240)
	case checked:
		event.Outcome = "checked"
		event.Summary = "git diff checked"
	case modifiedCount > 0:
		event.Outcome = "failed"
		if strings.TrimSpace(diffSummary) != "" {
			event.Summary = truncateRunesForSubAgent(firstLine(diffSummary), 240)
		} else {
			event.Summary = "git diff self-check did not complete"
		}
	default:
		event.Outcome = "skipped"
		event.Summary = "no modified files"
	}
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func (c *codingSubAgentCallbacks) emitQualitySummaryEvent(explorationStatus, verificationStatus codingSubAgentQualityStatus, diffChecked bool, filesModified, filesCreated []string, commands []CodingSubAgentCommandResult, lastEditSeq uint64, guardrails []CodingSubAgentGuardrailViolation, dynamicTools []CodingSubAgentDynamicToolResult) {
	outcome, summary, count := summarizeSubAgentQuality(explorationStatus, verificationStatus, diffChecked, filesModified, filesCreated, commands, lastEditSeq, guardrails, dynamicTools)
	c.emitQualitySummaryEventWithAudit(outcome, summary, count)
}

func (c *codingSubAgentCallbacks) emitQualitySummaryEventWithAudit(outcome codingSubAgentQualityStatus, summary string, count int) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, c.task, title, "")
	event.Event = codingAgentEventKindQualitySummary.String()
	event.Outcome = outcome.String()
	event.Summary = truncateRunesForSubAgent(subAgentEventSummaryLine(summary), 240)
	event.Count = count
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func (c *codingSubAgentCallbacks) emitExplorationSummaryEvent(status codingSubAgentQualityStatus, summary string, count int) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	statusText := strings.TrimSpace(status.String())
	summary = strings.TrimSpace(summary)
	if statusText == "" || summary == "" {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, c.task, title, "")
	event.Event = codingAgentEventKindExplorationSummary.String()
	event.Outcome = statusText
	event.Summary = truncateRunesForSubAgent(subAgentEventSummaryLine(summary), 240)
	event.Count = count
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func (c *codingSubAgentCallbacks) emitGuardrailSummaryEvent(violations []CodingSubAgentGuardrailViolation) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil || len(violations) == 0 {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	entries := aggregateGuardrailViolations(violations)
	summary := "guardrail blocked tool use"
	if len(entries) > 0 {
		v := entries[0].Violation
		parts := []string{"blocked", strings.TrimSpace(v.Tool)}
		if strings.TrimSpace(v.Category.String()) != "" {
			parts = append(parts, "category:"+strings.TrimSpace(v.Category.String()))
		}
		if strings.TrimSpace(v.Summary) != "" {
			parts = append(parts, subAgentEventSummaryLine(v.Summary))
		}
		summary = strings.Join(nonEmptySubAgentStrings(parts), " | ")
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, c.task, title, "")
	event.Event = codingAgentEventKindGuardrailSummary.String()
	event.Outcome = "blocked"
	event.Summary = truncateRunesForSubAgent(summary, 240)
	event.Count = len(entries)
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func (c *codingSubAgentCallbacks) emitCommandSummaryEvent(commands []CodingSubAgentCommandResult) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	outcome, summary := summarizeSubAgentCommands(commands)
	event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, c.task, title, "")
	event.Event = codingAgentEventKindCommandSummary.String()
	event.Outcome = outcome.String()
	event.Summary = truncateRunesForSubAgent(subAgentEventSummaryLine(summary), 240)
	event.Count = len(commands)
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func (c *codingSubAgentCallbacks) emitVerificationSummaryEvent(status codingSubAgentQualityStatus, summary string, count int) {
	if c == nil || c.subagent == nil || c.subagent.onProgress == nil {
		return
	}
	statusText := strings.TrimSpace(status.String())
	summary = strings.TrimSpace(summary)
	if statusText == "" || summary == "" {
		return
	}
	title := ""
	if c.task != nil {
		title = compactSubAgentTaskTitle(c.task.Title)
	}
	event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, c.task, title, "")
	event.Event = codingAgentEventKindVerificationSummary.String()
	event.Outcome = statusText
	event.Summary = truncateRunesForSubAgent(subAgentEventSummaryLine(summary), 240)
	event.Count = count
	emitCodingAgentEvent(c.subagent.onProgress, event)
}

func (c *codingSubAgentCallbacks) OnToolResult(name string) {}

func (c *codingSubAgentCallbacks) ShouldStop() bool {
	if c != nil && c.subagent != nil && c.subagent.runtimeAttempt != nil && c.subagent.runtimeStore != nil {
		current, err := c.subagent.runtimeStore.GetAttempt(c.subagent.runtimeAttempt.AttemptID)
		// Runtime state is authoritative once the agent is ledger-bound. A
		// cancelled, interrupted, waiting-child, or terminal Attempt must not
		// admit another model/tool turn from a stale callback.
		if err != nil || current.Status != codingruntime.TaskRunning {
			return true
		}
	}
	if c != nil && c.subagent != nil && c.subagent.executionCtx != nil && c.subagent.executionCtx.Err() != nil {
		return true
	}
	if c != nil && c.subagent != nil && c.subagent.loopCtx != nil {
		return c.subagent.loopCtx.IsCancelled()
	}
	return false
}

func (c *codingSubAgentCallbacks) buildTaskUserMessage() string {
	var b strings.Builder
	if msg := goalContinuationTaskUserMessage(c.task, c.reqCtx); msg != "" {
		projectPath := ""
		if c.subagent != nil {
			projectPath = c.subagent.projectPath
		}
		if projectPath == "" {
			return msg
		}
		var out strings.Builder
		out.WriteString(msg)
		appendCodingProjectInstructions(&out, projectPath, codingTaskProjectInstructionQuery(c.task, c.reqCtx), c.prevOutputs)
		return out.String()
	}
	if codingTaskLooksInquiry(c.task) {
		b.WriteString(fmt.Sprintf("请回答下面的仓库/代码问题。先做必要的只读检索，再给出简洁、可核查的结论；不要修改文件、不要写测试、不要创建实现任务。\\n\\n## 问题\\n%s\\n\\n", compactSubAgentTaskDescription(c.task.Description)))
		b.WriteString("**只读工作要求**：\\n")
		b.WriteString("1. 有 .codegraph/ 时，结构、符号和调用关系优先 code_navigation。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。\\n")
		b.WriteString("2. 最终先回答用户问题，再简要列出查看过的关键目录或文件；不要输出 TDD、任务编号或完整工具流水。\\n")
		b.WriteString("3. 未明确要求修改时，绝不写入文件、运行构建或测试。\\n")
		return compactCodingSubAgentTaskUserMessage(b.String())
	}
	if codingTaskLooksOperational(c.task) {
		if codingTaskOperationalAcceptance(c.task) == codingOperationalAcceptanceCommand {
			b.WriteString(fmt.Sprintf("请执行以下主机操作任务（执行命令，不要改项目代码）：\n\n## T%d: %s\n\n", taskDisplayNumber(c.task), compactSubAgentTaskTitle(c.task.Title)))
		} else {
			b.WriteString(fmt.Sprintf("请执行以下操作任务（运行/构建/演示，不要改代码）：\n\n## T%d: %s\n\n", taskDisplayNumber(c.task), compactSubAgentTaskTitle(c.task.Title)))
		}
		if c.task.Description != "" {
			b.WriteString(compactSubAgentTaskDescription(c.task.Description))
			b.WriteString("\n\n")
		}
		if c.usesUncorrelatedStaticCompatibilityModelSurface() {
			appendCodingSubAgentCompatibilityChecklist(&b)
		} else {
			appendCodingSubAgentOperationalChecklist(&b, codingTaskOperationalAcceptance(c.task), c.codingQualityGateOn())
		}
		if bullets := codingPrevOutputsForOperationalBullets(c.prevOutputs); len(bullets) > 0 {
			b.WriteString("**前置任务上下文**（可用来定位已生成的可执行文件）：\n")
			appendSubAgentBulletList(&b, bullets, codingSubAgentPrevOutputsMax, codingSubAgentPromptBulletMaxRunes)
			b.WriteString("\n")
		}
		var out strings.Builder
		out.WriteString(compactCodingSubAgentTaskUserMessage(b.String()))
		projectPath := ""
		if c.subagent != nil {
			projectPath = c.subagent.projectPath
		}
		appendCodingProjectInstructions(&out, projectPath, codingTaskProjectInstructionQuery(c.task, c.reqCtx), c.prevOutputs)
		appendCodingSessionPlan(&out, c.prevOutputs)
		appendCodingRequestUnderstanding(&out, c.prevOutputs)
		appendCodingCompletedStepResults(&out, c.prevOutputs)
		appendCodingHostAccountingNote(&out, c.prevOutputs)
		appendCodingReviewContext(&out, c.prevOutputs)
		return out.String()
	}
	inspectionRole := c.subagent != nil && c.subagent.nestDepth > 0 &&
		(c.subagent.role == codingRoleExplorer || c.subagent.role == codingRoleReviewer)
	if inspectionRole {
		if c.subagent.role == codingRoleReviewer {
			b.WriteString(fmt.Sprintf("请执行以下只读审查/验证任务（不要修改文件）：\n\n## T%d: %s\n\n", taskDisplayNumber(c.task), compactSubAgentTaskTitle(c.task.Title)))
		} else {
			b.WriteString(fmt.Sprintf("请执行以下只读探索任务（不要修改文件或运行命令）：\n\n## T%d: %s\n\n", taskDisplayNumber(c.task), compactSubAgentTaskTitle(c.task.Title)))
		}
	} else {
		b.WriteString(fmt.Sprintf("请执行以下编码任务：\n\n## T%d: %s\n\n", taskDisplayNumber(c.task), compactSubAgentTaskTitle(c.task.Title)))
	}
	if c.task.Description != "" {
		b.WriteString(compactSubAgentTaskDescription(c.task.Description))
		b.WriteString("\n\n")
	}
	if c.usesUncorrelatedStaticCompatibilityModelSurface() {
		appendCodingSubAgentCompatibilityChecklist(&b)
	} else if inspectionRole {
		appendCodingSubAgentInspectionChecklist(&b, c.subagent.role)
	} else {
		appendCodingSubAgentPreflightChecklist(&b, c.codingQualityGateOn(), codingTaskIsHostCompileRepair(c.task))
	}
	if bullets := codingPrevOutputsForBullets(c.prevOutputs); len(bullets) > 0 {
		b.WriteString("**前置任务上下文**：\n")
		appendSubAgentBulletList(&b, bullets, codingSubAgentPrevOutputsMax, codingSubAgentPromptBulletMaxRunes)
		b.WriteString("\n")
	}
	if len(c.task.Files) > 0 {
		b.WriteString("**Files in scope**:\n")
		appendSubAgentBulletList(&b, c.task.Files, codingSubAgentTaskFilesMax, codingSubAgentPromptBulletMaxRunes)
		b.WriteString("\n")
	}
	if len(c.task.AcceptanceCriteria) > 0 {
		b.WriteString("**验收标准**：\n")
		appendSubAgentAcceptanceCriteriaList(&b, c.task.AcceptanceCriteria, codingSubAgentAcceptanceCriteriaMax, codingSubAgentPromptBulletMaxRunes)
		b.WriteString("\n**验收验证要求**：将最终验证命令或检查结果对应到上述验收标准；无法自动验证的标准必须说明原因，不要只笼统声称完成。\n")
	}
	// Compact keeps the head and the bullet list clips every item to 160 runes.
	// A clipped deliverable is marked truncated, which is the cue to go search
	// for the missing numbers. The full understanding and deliverable are
	// appended after that cut.
	projectPath := ""
	if c.subagent != nil {
		projectPath = c.subagent.projectPath
	}
	return appendCodingPriorDeliverableWithContext(compactCodingSubAgentTaskUserMessage(b.String()), projectPath, codingTaskProjectInstructionQuery(c.task, c.reqCtx), c.prevOutputs)
}

// appendCodingSubAgentCompatibilityChecklist mirrors the only currently
// renderable model surface. Keep effectful legacy names out of this user
// message too; system-prompt alignment alone cannot prevent ghost calls when a
// later user-message checklist asks the model to perform unavailable work.
func appendCodingSubAgentCompatibilityChecklist(b *strings.Builder) {
	if b == nil {
		return
	}
	b.WriteString("**当前安全兼容模式**：\n")
	b.WriteString("1. 先做只读检索并给出可核查的路径、符号和结论。有 .codegraph/ 时，结构、符号和调用关系优先 code_navigation。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。\n")
	b.WriteString("2. 本轮不能直接执行实现、运行验证、派生子任务或提交结构化定位结果；不要尝试猜测未列出的工具。\n")
	b.WriteString("3. 若任务需要这些操作，说明已收集的证据，并给出可由后续相关执行工作流完成的最小步骤。\n")
	b.WriteString("4. 若本轮列出了 todo_write，只能携带定义中的 expected_revision 和 expected_version 更新清单；过期结果必须重新读取状态。\n\n")
}

func appendCodingSubAgentInspectionChecklist(b *strings.Builder, role codingSubAgentRole) {
	if b == nil {
		return
	}
	if role == codingRoleReviewer {
		b.WriteString("**只读审查/验证要求**：\n")
		b.WriteString("1. 先阅读相关代码与 git_diff，必要时使用 bash 执行只读诊断或验证命令；不要修改文件或改变仓库状态。\n")
		b.WriteString("2. 有 .codegraph/ 时，结构、符号和调用关系优先 code_navigation；不知道名字、问行为或模块归属时用 code_search；精确文本用 ripgrep。\n")
		b.WriteString("3. 完成后给出结构化问题清单、验证结果与建议；若任务含验收标准，逐项对应验证结论。\n\n")
		return
	}
	b.WriteString("**只读探索要求**：\n")
	b.WriteString("1. 先用 code_navigation（有 .codegraph/ 时）、code_search、Glob/ripgrep/read_file 收集可核查的路径、符号与根因证据；已经返回行的正文搜索直接复用，不要重复搜索。\n")
	b.WriteString("2. 本步骤是只读探索角色，不修改文件、不运行 shell/编译命令；涉及改码、编译、命令执行或实机验证的子项，请在结论中明确交由后续实现/验证步骤完成。\n")
	b.WriteString("3. 仅当排查已有代码的 bug 时，在确认根因后可调用 report_localization 记录定位证据。\n\n")
}

func compactCodingSubAgentTaskUserMessage(message string) string {
	// Hard cut. truncateRunesForSubAgent would end this head with the recovery
	// marker, and the deliverable is appended immediately after that cut.
	const overheadBudget = codingSubAgentTaskTitleMaxRunes + 1000
	return truncateRunesV2(message, codingSubAgentTaskDescriptionMaxRunes+overheadBudget)
}

func appendCodingSubAgentPreflightChecklist(b *strings.Builder, qualityGateEnabled bool, hostCompileRepair bool) {
	if b == nil {
		return
	}
	b.WriteString("**Before editing**:\n")
	b.WriteString("1. Use code_navigation (codegraph explore / codegraph node) for structure, symbols, and call edges; fall back to Glob/ripgrep/read_file when it is unavailable. Survey one file with file_symbols instead of read_file of the whole file. A missing .codegraph/ directory is not a reason to skip the tool; on a modify turn it installs codegraph and runs codegraph init. A text search that already returned lines is evidence; use those lines and do not repeat that search. When the name is unknown and the question is about behavior or which module owns it, use code_search. Known symbols and call edges stay on code_navigation. Exact text stays on ripgrep.\n")
	b.WriteString("2. State likely files and risk/impact.\n")
	b.WriteString("3. Choose the minimal edit approach.\n")
	b.WriteString("4. If this is a retry, use retry context and avoid repeating the failed approach.\n")
	if hostCompileRepair {
		b.WriteString("5. This turn is a host compile repair. The compiler already named the files. Read those files and make the smallest edit that removes the diagnostic. Do not submit report_localization.\n")
	} else if qualityGateEnabled {
		b.WriteString("5. For bug fixes, call code_navigation, reproduce or explain why not, reject a plausible alternative, and make an explicit research decision. Unknown/current/third-party facts require web_search of the exact error plus component/version; then submit report_localization before editing existing code. Once accepted, keep editing the reported files on later turns; resubmit only if the report was rejected, the root cause changed, or the gate says the previous report is bound to an older surface.\n")
	} else {
		b.WriteString("5. For bug fixes, call code_navigation when it helps, reproduce or explain why not, and make an explicit research decision. Unknown/current/third-party facts require web_search of the exact error plus component/version. report_localization is optional, and a missing report does not block edits.\n")
	}
	b.WriteString("\n**Before finalizing**:\n")
	if hostCompileRepair {
		b.WriteString("1. Do not run the verification command. The host reruns it after this turn.\n")
	} else if qualityGateEnabled {
		b.WriteString("1. After the last edit, run matching verification command(s): test/build/lint/typecheck. Do not present pre-edit verification as final verification.\n")
	} else {
		b.WriteString("1. If you changed code, run a matching test or build when it helps. Pipes, redirection, and combined commands are fine. Do not hide a failure with || true or || echo.\n")
	}
	b.WriteString("2. Write the final answer with the adaptive structured-summary contract: lead with the result, choose only sections useful for this task, name real files and verification facts, and omit audit headings or boilerplate.\n")
	b.WriteString("3. Do not use bash to inject keys into a blocking GUI or game. The host runs interactive acceptance after the turn. The final summary must not claim the environment cannot inject keys.\n\n")
}

func appendCodingSubAgentOperationalChecklist(b *strings.Builder, acceptance codingOperationalAcceptance, qualityGateEnabled bool) {
	if b == nil {
		return
	}
	b.WriteString("**操作任务要求**：\n")
	if acceptance == codingOperationalAcceptanceCommand {
		b.WriteString("1. 先确认要执行的主机命令（安装或移除软件，或查看主机状态）。需要时用 list_directory / glob / read 定位，但不要停在只读检查上。\n")
		b.WriteString("2. 必须用 bash 实际执行该命令；禁止只文字回复「已运行」。不要改跑项目里的无关程序，也不要只执行 ls、cat、which、hostname 这类查看命令。\n")
		b.WriteString("3. 最终摘要写清：执行了什么命令、退出码/关键输出、是否成功。不要改代码或造测试。\n\n")
		return
	}
	b.WriteString("1. 先在项目目录定位可执行文件/脚本/构建产物（list_directory / glob / read 少量文件即可）。\n")
	b.WriteString("2. 必须用 bash 实际执行启动/构建/演示命令；禁止只文字回复「已运行」。\n")
	if qualityGateEnabled {
		b.WriteString("3. 阻塞的 GUI/游戏不要用 bash 注入按键；回合结束后由宿主做交互验收。最终摘要不要写环境无法注入按键。不要为「通过质量门禁」去改代码或造测试。\n")
	} else {
		b.WriteString("3. 阻塞的 GUI/游戏不要用 bash 注入按键；回合结束后由宿主做交互验收。最终摘要不要写环境无法注入按键。不要为了凑检查去改代码或造测试。\n")
	}
	b.WriteString("4. 最终摘要写清：执行了什么命令、退出码/关键输出、是否成功。\n\n")
}

// codingTaskRequestKind is propagated from the root workbench classifier. A
// task not launched by that workbench safely retains implementation behavior.
func codingTaskRequestKind(task *TaskItem) codingRequestKind {
	if task != nil {
		switch task.RequestKind {
		case codingRequestInquiry, codingRequestOperational, codingRequestImplementation:
			return task.RequestKind
		}
	}
	return codingRequestImplementation
}

func codingTaskLooksOperational(task *TaskItem) bool {
	// Operational means commands without changing project files. A workspace
	// wipe is file mutation; treating it as operational sends the model to
	// launch leftover binaries and lets launch/build quality pass the wrong job.
	// The evidence contract is codingTaskOperationalAcceptance, not this predicate.
	if codingTaskLooksWorkspaceClear(task) {
		return false
	}
	return codingTaskRequestKind(task) == codingRequestOperational
}

// codingTaskOperationalAcceptance returns the classifier's evidence contract.
// Anything other than an operational command contract stays on project launch,
// including a task whose title merely says "install".
func codingTaskOperationalAcceptance(task *TaskItem) codingOperationalAcceptance {
	if task == nil || codingTaskRequestKind(task) != codingRequestOperational {
		return codingOperationalAcceptanceLaunch
	}
	return normalizeCodingOperationalAcceptance(task.OperationalAcceptance)
}

func codingTaskLooksInquiry(task *TaskItem) bool {
	return codingTaskRequestKind(task) == codingRequestInquiry
}

// codingTaskRequiresWritableSurface is the single local-surface privilege
// decision used by both credential consumption and the fail-closed gates.
// Inquiry and host plan-phase steps are read-only by contract; implementation
// and operational steps require the exact writable execution surface.
func codingTaskRequiresWritableSurface(task *TaskItem, reqCtx string) bool {
	return !codingTaskLooksInquiry(task) && !codingTaskIsReadOnlyKind(task) && !taskIsGoalPlanPhase(task, reqCtx)
}

// codingTaskShouldEnableSourcePreview keeps the source/diff affordance scoped
// to implementation work. The decision is made once by the root workbench and
// carried with the task; subagents never re-infer intent from task wording.
func codingTaskShouldEnableSourcePreview(task *TaskItem) bool {
	return codingTaskRequestKind(task) == codingRequestImplementation
}

func summarizeOperationalSubAgentQualityForTask(task *TaskItem, audit codingSubAgentAudit, result agent.LoopResult) (codingSubAgentQualityStatus, string, int) {
	if codingTaskLooksWorkspaceClear(task) {
		return codingSubAgentQualityFailed, "workspace clear must not pass as operational launch/build", 1
	}
	return summarizeOperationalShellQuality(codingTaskOperationalAcceptance(task), audit.AllCommandsRun, result.ToolCalls, "operational task ran no tools (need bash to launch/build)")
}

// summarizeOperationalSubAgentQuality requires a successful launch/build-style
// bash command. Pure listing (dir/ls/pwd), mkdir, or read-only tools do not count.
// Callers that have a classifier decision use summarizeOperationalSubAgentQualityForTask.
func summarizeOperationalSubAgentQuality(audit codingSubAgentAudit, result agent.LoopResult) (codingSubAgentQualityStatus, string, int) {
	return summarizeOperationalShellQuality(codingOperationalAcceptanceLaunch, audit.AllCommandsRun, result.ToolCalls, "operational task ran no tools (need bash to launch/build)")
}

// summarizeOperationalShellQuality scores an operational turn by the contract
// the classifier stored. Launch still needs a launch or build command: listing,
// mkdir, hostname, or a package install must not pass it. Command needs one
// successful command that is not a probe. The task sentence is not an input.
func summarizeOperationalShellQuality(acceptance codingOperationalAcceptance, commands []CodingSubAgentCommandResult, toolCalls int, noToolsMessage string) (codingSubAgentQualityStatus, string, int) {
	if normalizeCodingOperationalAcceptance(acceptance) == codingOperationalAcceptanceCommand {
		return summarizeOperationalCommandQuality(commands, toolCalls)
	}
	successfulLaunch, failedLaunch := 0, 0
	otherBashSuccess := 0
	for _, cmd := range commands {
		switch classifyOperationalShellCommand(cmd.Command) {
		case operationalShellLaunchBuild:
			if cmd.Succeeded {
				successfulLaunch++
			} else {
				failedLaunch++
			}
		case operationalShellInspection:
			// Listing and other probes are not launch evidence.
		default:
			if cmd.Succeeded {
				otherBashSuccess++
			}
		}
	}
	if successfulLaunch > 0 {
		return codingSubAgentQualityPassed, "operational run: launch/build command evidence present", 0
	}
	if toolCalls == 0 {
		if strings.TrimSpace(noToolsMessage) == "" {
			noToolsMessage = "operational task ran no tools (need bash to launch/build)"
		}
		return codingSubAgentQualityFailed, noToolsMessage, 1
	}
	if failedLaunch > 0 {
		return codingSubAgentQualityFailed, "operational task: launch/build command(s) failed", 1
	}
	if otherBashSuccess > 0 {
		return codingSubAgentQualityFailed, "operational task: ran shell commands but none looked like launch/build", 1
	}
	return codingSubAgentQualityFailed, "operational task: no launch/build command executed", 1
}

// summarizeOperationalCommandQuality is the host-action contract. A probe only
// looks; it cannot be the work. Any other successful command is evidence,
// because the classifier already decided which action was requested.
func summarizeOperationalCommandQuality(commands []CodingSubAgentCommandResult, toolCalls int) (codingSubAgentQualityStatus, string, int) {
	successful, failed := 0, 0
	for _, cmd := range commands {
		if operationalCommandIsHostProbe(cmd.Command) {
			continue
		}
		if cmd.Succeeded {
			successful++
		} else {
			failed++
		}
	}
	if successful > 0 {
		return codingSubAgentQualityPassed, "operational run: host command evidence present", 0
	}
	if toolCalls == 0 {
		return codingSubAgentQualityFailed, "operational task ran no tools (need a command that performs the host action)", 1
	}
	if failed > 0 {
		return codingSubAgentQualityFailed, "operational task: host command failed", 1
	}
	if len(commands) > 0 {
		return codingSubAgentQualityFailed, "operational task: ran shell commands but none performed the host action", 1
	}
	return codingSubAgentQualityFailed, "operational task: no host command executed", 1
}

type operationalShellClass int

const (
	operationalShellUnknown operationalShellClass = iota
	operationalShellInspection
	operationalShellLaunchBuild
)

// classifyOperationalShellCommand classifies a bash command for ops evidence.
// Compound commands (dir && .\snake.exe) are launch/build if any segment is.
func classifyOperationalShellCommand(command string) operationalShellClass {
	segments := operationalJudgedSegments(command)
	if len(segments) == 0 {
		return operationalShellInspection
	}
	sawLaunch := false
	sawNonInspection := false
	for _, segment := range segments {
		if isOperationalLaunchOrBuildSegment(segment) {
			sawLaunch = true
			continue
		}
		if !isOperationalInspectionOnlySegment(segment) {
			sawNonInspection = true
		}
	}
	if sawLaunch {
		return operationalShellLaunchBuild
	}
	if sawNonInspection {
		return operationalShellUnknown
	}
	return operationalShellInspection
}

// operationalCommandIsHostProbe reports a command that only inspects or prints
// identity. hostname and uname stay outside the inspection class so a launch
// turn still fails them with "none looked like launch/build". The command
// contract treats that same identity output as a probe, not as the host action.
func operationalCommandIsHostProbe(command string) bool {
	segments := operationalJudgedSegments(command)
	if len(segments) == 0 {
		return true
	}
	for _, segment := range segments {
		if isOperationalLaunchOrBuildSegment(segment) || !operationalSegmentIsHostProbe(segment) {
			return false
		}
	}
	return true
}

// operationalJudgedSegments peels wrappers, then parses a su -c or eval payload
// that is still one command string. The probe and launch rules judge argv0.
// A string such as "df -h" is df; a string such as "go run ." is a launch.
// An empty result means every segment was a prefix with no program.
func operationalJudgedSegments(command string) [][]string {
	return operationalJudgedSegmentsDepth(command, 0)
}

func operationalJudgedSegmentsDepth(command string, depth int) [][]string {
	if depth > 4 {
		return nil
	}
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" {
		return nil
	}
	var judged [][]string
	for _, segment := range shellCommandSegments(normalized) {
		segment = unwrapOperationalHostSegment(segment)
		if len(segment) == 0 {
			continue
		}
		segment = rejoinOperationalSpacedProgram(segment)
		if len(segment) == 1 && operationalTokenIsCommandString(segment[0]) {
			inner := operationalJudgedSegmentsDepth(segment[0], depth+1)
			if len(inner) > 0 {
				judged = append(judged, inner...)
				continue
			}
		}
		judged = append(judged, segment)
	}
	return judged
}

// operationalTokenIsCommandString reports a peeled payload that still contains
// a command line. A path with spaces and no separate arguments stays one program.
func operationalTokenIsCommandString(token string) bool {
	if token == "" || !strings.ContainsAny(token, " \t;|&") {
		return false
	}
	if strings.ContainsAny(token, ";|&") {
		return true
	}
	fields := strings.Fields(token)
	if len(fields) <= 1 {
		return false
	}
	return len(rejoinOperationalSpacedProgram(fields)) != 1
}

// rejoinOperationalSpacedProgram joins "C:\Program" "Files\snake.exe" back into
// one program. "/bin/echo" "hi" stays echo plus an argument, because "hi" does
// not continue the path.
func rejoinOperationalSpacedProgram(segment []string) []string {
	if len(segment) < 2 {
		return segment
	}
	program := segment[0]
	i := 1
	for i < len(segment) && operationalPathContinuation(program, segment[i]) {
		program += " " + segment[i]
		i++
	}
	if i == 1 {
		return segment
	}
	out := make([]string, 0, 1+len(segment)-i)
	out = append(out, program)
	out = append(out, segment[i:]...)
	return out
}

func operationalPathContinuation(program, next string) bool {
	if next == "" || strings.HasPrefix(next, "-") {
		return false
	}
	if strings.HasPrefix(next, "/") || strings.HasPrefix(next, `\`) {
		return false
	}
	if len(next) >= 2 && next[1] == ':' {
		return false
	}
	// ./snake src/test is a program plus an argument. Joining it would score
	// the probe name "test". Only a drive path continues across a space:
	// C:\Program + Files\snake.exe, or C:/Program + Files/snake.exe.
	if len(program) < 2 || program[1] != ':' {
		return false
	}
	if !strings.ContainsAny(next, `/\`) {
		return false
	}
	if hasOperationalLaunchExtension(program) || isSystemExecutablePath(program) {
		return false
	}
	base := commandNameBase(program)
	if base == "" || operationalSegmentIsHostProbe([]string{base}) || operationalBaseHasOwnLaunchRule(base) {
		return false
	}
	return true
}

// unwrapOperationalHostSegment peels prefixes that are not the action so the
// probe check sees the program that runs. Privilege, name lookup, shell -c,
// and scheduling wrappers are peeled the same way. The task text is not read.
func unwrapOperationalHostSegment(segment []string) []string {
	for len(segment) > 0 {
		key := strings.Join(segment, "\x00")
		segment = stripOperationalSubstitutionMarker(segment)
		segment = stripVerificationCommandPrefixes(segment)
		segment = stripOperationalPrivilegePrefix(segment)
		segment = stripOperationalSuCommand(segment)
		segment = stripOperationalExecEval(segment)
		segment = stripOperationalBuiltin(segment)
		var lookup bool
		segment, lookup = stripOperationalCommandLookup(segment)
		if lookup {
			return nil
		}
		segment = stripOperationalExecutionWrappers(segment)
		segment = stripOperationalShellWrapper(segment)
		if len(segment) == 0 || strings.Join(segment, "\x00") == key {
			return segment
		}
	}
	return nil
}

// stripOperationalExecutionWrappers peels nice/nohup and the same kind of
// scheduling prefix. The command after the prefix is what ran.
func stripOperationalExecutionWrappers(segment []string) []string {
	for len(segment) > 0 {
		rest, ok := peelOperationalExecutionWrapper(commandNameBase(segment[0]), segment[1:])
		if !ok {
			return segment
		}
		segment = rest
	}
	return segment
}

func peelOperationalExecutionWrapper(base string, args []string) ([]string, bool) {
	switch base {
	case "nice", "nohup", "ionice", "stdbuf", "setsid":
	default:
		return nil, false
	}
	for len(args) > 0 {
		arg := args[0]
		if arg == "--" {
			return args[1:], true
		}
		if !strings.HasPrefix(arg, "-") {
			return args, true
		}
		if operationalWrapperOptionConsumesValue(base, arg) && len(args) > 1 {
			args = args[2:]
			continue
		}
		args = args[1:]
	}
	return nil, true
}

func operationalWrapperOptionConsumesValue(base, arg string) bool {
	if strings.Contains(arg, "=") {
		return false
	}
	switch base {
	case "nice":
		return arg == "-n" || arg == "--adjustment"
	case "ionice":
		return arg == "-c" || arg == "-n" || arg == "-p" || arg == "--class" || arg == "--classdata" || arg == "--pid"
	case "stdbuf":
		return arg == "-i" || arg == "-o" || arg == "-e" || arg == "--input" || arg == "--output" || arg == "--error"
	default:
		return false
	}
}

// stripOperationalShellWrapper peels bash/sh/cmd -c. The payload is the
// command that runs. A wrapper left with only options ran nothing.
func stripOperationalShellWrapper(segment []string) []string {
	if len(segment) == 0 || !isShellWrapperCommand(commandNameBase(segment[0])) {
		return segment
	}
	if consumed, ok := shellWrapperCommandPrefixLength(segment); ok {
		if consumed >= len(segment) {
			return nil
		}
		return segment[consumed:]
	}
	rest := segment[1:]
	for len(rest) > 0 {
		arg := rest[0]
		if arg == "--" {
			rest = rest[1:]
			break
		}
		if shellWrapperOptionConsumesValue(arg) {
			if len(rest) > 1 {
				rest = rest[2:]
			} else {
				rest = rest[1:]
			}
			continue
		}
		if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "/") {
			rest = rest[1:]
			continue
		}
		return segment
	}
	return nil
}

// stripOperationalPrivilegePrefix peels sudo/doas/pkexec so the check sees the
// command that will run. It does not decide whether that command was requested.
// The caller has already lowercased the line, so -C/-D/-T/-R/-U arrive as
// -c/-d/-t/-r/-u. Each of those short options takes a value.
func stripOperationalPrivilegePrefix(segment []string) []string {
	for len(segment) > 0 {
		base := commandNameBase(segment[0])
		if base != "sudo" && base != "doas" && base != "pkexec" {
			return segment
		}
		segment = segment[1:]
		for len(segment) > 0 && strings.HasPrefix(segment[0], "-") {
			flag := segment[0]
			if flag == "--" {
				segment = segment[1:]
				break
			}
			segment = segment[1:]
			if operationalPrivilegeOptionConsumesValue(flag) && len(segment) > 0 && !strings.HasPrefix(segment[0], "-") {
				segment = segment[1:]
			}
		}
	}
	return segment
}

func operationalPrivilegeOptionConsumesValue(flag string) bool {
	switch flag {
	case "-u", "--user", "--other-user",
		"-g", "--group",
		"-p", "--prompt",
		"-c", "--close-from",
		"-d", "--chdir",
		"-r", "--role", "--chroot",
		"-t", "--type", "--command-timeout",
		"--host":
		return true
	default:
		return false
	}
}

// stripOperationalExecEval peels exec and eval. They replace the shell with
// the following program, so the prefix itself is not the action. exec -c is a
// flag and does not consume the program name.
func stripOperationalExecEval(segment []string) []string {
	if len(segment) == 0 {
		return segment
	}
	switch commandNameBase(segment[0]) {
	case "eval":
		args := segment[1:]
		if len(args) > 0 && args[0] == "--" {
			args = args[1:]
		}
		return args
	case "exec":
		args := segment[1:]
		for len(args) > 0 {
			arg := args[0]
			if arg == "--" {
				return args[1:]
			}
			if arg == "-a" && len(args) > 1 {
				args = args[2:]
				continue
			}
			if strings.HasPrefix(arg, "-") {
				args = args[1:]
				continue
			}
			return args
		}
		return nil
	default:
		return segment
	}
}

// stripOperationalSuCommand peels su -c. The payload is the command that runs.
// su without -c is itself the action and stays in place.
func stripOperationalSuCommand(segment []string) []string {
	if len(segment) == 0 || commandNameBase(segment[0]) != "su" {
		return segment
	}
	args := segment[1:]
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return segment
		}
		if arg == "-c" || arg == "--command" {
			if i+1 >= len(args) {
				return nil
			}
			payload := args[i+1:]
			// -- ends su options. It is not the program name.
			if len(payload) > 0 && payload[0] == "--" {
				payload = payload[1:]
			}
			if len(payload) == 0 {
				return nil
			}
			return payload
		}
		if (arg == "-s" || arg == "--shell") && i+1 < len(args) {
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
	}
	return segment
}

// stripOperationalSubstitutionMarker drops the "$" left when "$(...)" is split.
// The marker is not a program. A later argument that starts with "$" stays,
// because that is a parameter of the real command.
func stripOperationalSubstitutionMarker(segment []string) []string {
	if len(segment) > 0 && segment[0] == "$" {
		return segment[1:]
	}
	return segment
}

// stripOperationalBuiltin peels the bash builtin keyword. builtin hostname is
// hostname. The keyword itself is not the action.
func stripOperationalBuiltin(segment []string) []string {
	if len(segment) == 0 || commandNameBase(segment[0]) != "builtin" {
		return segment
	}
	rest := segment[1:]
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		if rest[0] == "--" {
			return rest[1:]
		}
		rest = rest[1:]
	}
	return rest
}

// stripOperationalCommandLookup peels the POSIX command builtin. command -v
// only looks up a name, the same evidence as which. command apt-get leaves
// the real program in place.
func stripOperationalCommandLookup(segment []string) ([]string, bool) {
	if len(segment) == 0 || commandNameBase(segment[0]) != "command" {
		return segment, false
	}
	rest := segment[1:]
	lookup := false
	for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		flag := rest[0]
		if flag == "--" {
			return rest[1:], lookup
		}
		if flag == "-v" || flag == "-V" || (!strings.HasPrefix(flag, "--") && (strings.Contains(flag, "v") || strings.Contains(flag, "V"))) {
			lookup = true
		}
		rest = rest[1:]
	}
	return rest, lookup
}

func operationalSegmentIsHostProbe(segment []string) bool {
	if len(segment) == 0 || isOperationalInspectionOnlySegment(segment) {
		return true
	}
	switch commandNameBase(segment[0]) {
	case "hostname", "uname", "id", "true", "false", ":", "printf", "test", "[":
		return true
	default:
		return false
	}
}

// isOperationalInspectionOnlyCommand is kept for tests and callers that only
// need the denylist view of pure listing/env commands.
func isOperationalInspectionOnlyCommand(command string) bool {
	return classifyOperationalShellCommand(command) == operationalShellInspection
}

func isOperationalInspectionOnlySegment(segment []string) bool {
	if len(segment) == 0 {
		return true
	}
	base := commandNameBase(segment[0])
	switch base {
	case "ls", "dir", "pwd", "cd", "echo", "type", "cat", "head", "tail",
		"where", "which", "get-childitem", "gci", "get-location", "gl",
		"test-path", "resolve-path", "get-item", "gi", "get-content", "gc",
		"tree", "find", "stat", "file", "wc", "du", "df",
		"env", "printenv", "set", "whoami",
		"mkdir", "md", "touch", "new-item", "ni":
		return true
	default:
		return false
	}
}

// isOperationalLaunchOrBuildSegment reports segments that count as run/build evidence.
func isOperationalLaunchOrBuildSegment(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	raw0 := strings.TrimSpace(segment[0])
	if raw0 == "" {
		return false
	}
	base := commandNameBase(raw0)
	args := segment[1:]

	// Path-like invocation: .\game.exe, ./a.out, build\Release\app.exe.
	// Interpreters keep their own argument rule, so C:\Python\python.exe is
	// not a launch until it has a script. Probe names are not launches.
	if isOperationalPathLaunchToken(raw0) {
		return true
	}
	// commandNameBase already removed .exe/.bat/.cmd/.ps1, so the extension
	// has to be read from the original file name. snake.exe and
	// build_and_run.bat are launches; hostname.exe and python.exe are not.
	if hasOperationalLaunchExtension(raw0) && !operationalSegmentIsHostProbe([]string{base}) && !operationalBaseHasOwnLaunchRule(base) && !isSystemExecutablePath(raw0) {
		return true
	}

	switch base {
	case "start", "start-process", "invoke-item", "ii", "open", "xdg-open":
		return true
	case "make", "mingw32-make", "gmake", "ninja", "msbuild", "cmake", "ctest",
		"pytest", "vitest", "jest",
		"cl", "g++", "gcc", "clang", "clang++", "rustc", "javac", "mvn", "gradle", "flutter":
		return true
	case "go":
		return len(args) > 0 && (args[0] == "run" || args[0] == "build" || args[0] == "test" || args[0] == "install")
	case "cargo":
		return len(args) > 0 && (args[0] == "run" || args[0] == "build" || args[0] == "test" || args[0] == "bench")
	case "npm", "pnpm", "yarn", "bun":
		if len(args) == 0 {
			return false
		}
		switch args[0] {
		case "start", "run", "test", "build", "exec", "serve", "dev":
			return true
		default:
			return false
		}
	case "python", "python3", "py", "node", "deno", "ruby", "perl", "php", "lua", "dotnet":
		// Bare interpreter with no args often just opens a REPL / prints help —
		// require a script/module argument to count as launch evidence.
		if len(args) == 0 {
			return false
		}
		switch args[0] {
		case "-m", "-c", "-e", "run":
			return true
		default:
			return !strings.HasPrefix(args[0], "-")
		}
	case "powershell", "pwsh":
		// After stripVerificationCommandPrefixes, powershell wrappers are usually
		// peeled; if still present, look at remaining args for a launch token.
		return segmentLooksLikeOperationalLaunchArgs(args)
	case "bash", "sh", "zsh":
		return segmentLooksLikeOperationalLaunchArgs(args)
	default:
		return false
	}
}

// isOperationalPathLaunchToken reports a project-relative program path
// (.\app.exe, ./game, build\Release\app, /home/app/server). A system path such
// as /usr/bin/hostname or /usr/bin/apt-get is the program named there, not a
// project launch. A probe name is not a launch in either form.
func isOperationalPathLaunchToken(token string) bool {
	token = strings.TrimSpace(token)
	if token == "" || token == "." || token == ".." {
		return false
	}
	// ".\" / "./" alone are not an invocation target.
	if token == ".\\" || token == "./" || token == ".\\\\" {
		return false
	}
	base := commandNameBase(token)
	if operationalSegmentIsHostProbe([]string{base}) || operationalBaseHasOwnLaunchRule(base) {
		return false
	}
	if !strings.HasPrefix(token, ".") && !strings.ContainsAny(token, `/\`) {
		return false
	}
	if isSystemExecutablePath(token) {
		return false
	}
	return true
}

func isSystemExecutablePath(token string) bool {
	normalized := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(token), "\\", "/"))
	if !strings.HasPrefix(normalized, "/") && !(len(normalized) >= 3 && normalized[1] == ':' && (normalized[2] == '/' || normalized[2] == '\\')) {
		return false
	}
	for _, prefix := range []string{
		"/bin/", "/sbin/", "/usr/bin/", "/usr/sbin/", "/usr/local/bin/", "/usr/local/sbin/",
		"c:/windows/system32/", "c:/windows/syswow64/",
	} {
		if strings.HasPrefix(normalized, prefix) {
			return true
		}
	}
	return false
}

// operationalBaseHasOwnLaunchRule reports programs whose launch decision
// depends on their arguments. A path or .exe suffix must not override that.
func operationalBaseHasOwnLaunchRule(base string) bool {
	switch base {
	case "start", "start-process", "invoke-item", "ii", "open", "xdg-open",
		"make", "mingw32-make", "gmake", "ninja", "msbuild", "cmake",
		"cl", "g++", "gcc", "clang", "clang++", "rustc", "javac", "mvn", "gradle", "flutter",
		"go", "cargo",
		"npm", "pnpm", "yarn", "bun",
		"python", "python3", "py", "node", "deno", "ruby", "perl", "php", "lua", "dotnet",
		"powershell", "pwsh",
		"bash", "sh", "zsh":
		return true
	default:
		return false
	}
}

func hasOperationalLaunchExtension(token string) bool {
	name := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(token), "\\", "/"))
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		name = name[idx+1:]
	}
	for _, ext := range []string{".exe", ".bat", ".cmd", ".com", ".ps1", ".sh", ".msi"} {
		if strings.HasSuffix(name, ext) {
			return true
		}
	}
	return false
}

func segmentLooksLikeOperationalLaunchArgs(args []string) bool {
	for _, a := range args {
		al := strings.ToLower(strings.Trim(a, `"'`))
		if al == "" || al == "-c" || al == "/c" || al == "-command" || al == "-file" || al == "-f" {
			continue
		}
		if isOperationalLaunchOrBuildSegment([]string{al}) {
			return true
		}
		// Nested script body sometimes arrives as one token.
		if strings.Contains(al, "go run") || strings.Contains(al, "npm start") || strings.Contains(al, "npm run") {
			return true
		}
	}
	return false
}

func compactSubAgentTaskDescription(description string) string {
	description = strings.TrimSpace(description)
	if description == "" {
		return ""
	}
	return codingPromptChannelText(description, codingSubAgentTaskDescriptionMaxRunes)
}

func compactSubAgentDynamicSelectionDescription(task *TaskItem) string {
	if task == nil {
		return ""
	}
	description := strings.TrimSpace(task.Description)
	if description == "" {
		return ""
	}
	maxRunes := codingSubAgentTaskDescriptionMaxRunes
	if len(task.Files) > 0 || len(task.AcceptanceCriteria) > 0 {
		maxRunes = codingSubAgentDynamicSelectionDescriptionMaxRunes
	}
	return truncateRunesForSubAgent(description, maxRunes)
}

func codingSubAgentDynamicSelectionText(task *TaskItem) string {
	return codingSubAgentDynamicSelectionTextWithContext(task, "", "", nil)
}

func codingSubAgentDynamicSelectionTextWithContext(task *TaskItem, reqCtx, designCtx string, prevOutputs []string) string {
	if task == nil {
		return ""
	}
	var b strings.Builder
	if title := compactSubAgentTaskTitle(task.Title); title != "" {
		b.WriteString(title)
		b.WriteString("\n")
	}
	if description := compactSubAgentDynamicSelectionDescription(task); description != "" {
		b.WriteString(description)
		b.WriteString("\n")
	}
	if len(task.Files) > 0 {
		b.WriteString("Files:\n")
		appendSubAgentBulletList(&b, uniqueSubAgentStrings(task.Files), codingSubAgentTaskFilesMax, codingSubAgentPromptBulletMaxRunes)
	}
	if len(task.AcceptanceCriteria) > 0 {
		b.WriteString("Acceptance criteria:\n")
		appendSubAgentBulletList(&b, uniqueSubAgentStrings(task.AcceptanceCriteria), codingSubAgentAcceptanceCriteriaMax, codingSubAgentPromptBulletMaxRunes)
	}
	if reqCtx = codingPromptChannelText(reqCtx, codingSubAgentDynamicSelectionContextMaxRunes); reqCtx != "" {
		b.WriteString("Requirement context:\n")
		b.WriteString(reqCtx)
		b.WriteString("\n")
	}
	if designCtx = codingPromptChannelText(designCtx, codingSubAgentDynamicSelectionContextMaxRunes); designCtx != "" {
		b.WriteString("Design context:\n")
		b.WriteString(designCtx)
		b.WriteString("\n")
	}
	if bullets := codingPrevOutputsForBullets(prevOutputs); len(bullets) > 0 {
		b.WriteString("Previous task outputs:\n")
		appendSubAgentBulletList(&b, bullets, codingSubAgentDynamicSelectionPrevOutputsMax, codingSubAgentPromptBulletMaxRunes)
	}
	return truncateRunesForSubAgent(strings.TrimSpace(b.String()), codingSubAgentDynamicSelectionTextMaxRunes)
}

// finishInspectionRoleTask finalizes nested explorer/reviewer results without
// write-oriented quality gates (post-edit verify, git diff, acceptance matrix).
func (s *CodingSubAgent) finishInspectionRoleTask(
	cb *codingSubAgentCallbacks,
	task *TaskItem,
	taskTitle string,
	result agent.LoopResult,
) *CodingSubAgentResult {
	status := TaskExecPassed
	errMsg := ""
	var openTodos []codingAgentTodoItem
	if result.Error == agent.ErrChecklistUnsettled && cb != nil {
		openTodos = cb.todos.snapshot()
	}
	if handled, st, msg := codingSubAgentStopFailure(result, openTodos); handled {
		status, errMsg = st, msg
	} else {
		if result.Error != "" {
			errMsg = compactSubAgentErrorSummary(result.Error)
			if codingLoopCancelToken(result.Error) {
				status = TaskExecInterrupted
			} else {
				status = TaskExecFailed
			}
		}
		if result.HardExit && status != TaskExecInterrupted {
			status = TaskExecFailed
			errMsg = hardExitSubAgentError(errMsg)
		}
	}
	summary := compactSubAgentUserSummary(result.Text)
	if result.Error == agent.ErrChecklistUnsettled {
		summary = appendCodingAgentTodoTurnNote(summary, openTodos)
	}
	if summary == "" {
		summary = fallbackSubAgentTaskSummary(status, task, result.Iterations, result.ToolCalls)
	}
	audit := collectSubAgentAudit(cb)
	filesRead := audit.FilesRead
	searchesRun := audit.SearchesRun
	commandsRun := audit.CommandsRun
	hasInspection := len(uniqueSortedSubAgentStrings(filesRead)) > 0 ||
		countSuccessfulSubAgentSearches(searchesRun) > 0 ||
		len(commandsRun) > 0
	qualityGateEnabled := codingQualityGateEnabled(s.handler)
	if cb != nil && cb.qualityGateEnabled != nil {
		qualityGateEnabled = *cb.qualityGateEnabled
	}
	if status == TaskExecPassed && qualityGateEnabled {
		if result.ToolCalls == 0 || !hasInspection {
			status = TaskExecFailed
			errMsg = fmt.Sprintf("nested %s subagent completed without inspection evidence (read/search/bash)", s.role)
		} else if strings.TrimSpace(summary) == "" {
			status = TaskExecFailed
			errMsg = fmt.Sprintf("nested %s subagent returned empty summary", s.role)
		}
	}
	qualityStatus := codingSubAgentQualityPassed
	qualitySummary := "inspection-only nested role"
	if !qualityGateEnabled {
		qualityStatus = codingSubAgentQualityNotNeeded
		qualitySummary = ""
	} else if status == TaskExecPassed {
		note := fmt.Sprintf("\n[%s] inspection-only role: skipped write-oriented verification gates", s.role)
		if !strings.Contains(summary, note) {
			summary = strings.TrimSpace(summary) + note
		}
	}
	log.Printf("[coding-subagent] inspection task T%d finished: role=%s status=%s iterations=%d tools=%d err=%q",
		taskDisplayNumber(task), s.role, status, result.Iterations, result.ToolCalls, errMsg)
	if s.onProgress != nil {
		event := newCodingAgentTaskEvent(codingAgentEventPhaseResult, task, taskTitle, "")
		event.Detail = string(status)
		emitCodingAgentEvent(s.onProgress, event)
	}
	inTok, outTok, cost, lastPrompt, lastCompletion := codingLoopWindowUsage(result.Usage)
	return &CodingSubAgentResult{
		Status:               status,
		Summary:              summary,
		Error:                errMsg,
		Iterations:           result.Iterations,
		ToolCalls:            result.ToolCalls,
		InputTokens:          inTok,
		OutputTokens:         outTok,
		LastPromptTokens:     lastPrompt,
		LastCompletionTokens: lastCompletion,
		EstCostRMB:           cost,
		RouteModel:           result.Route.Model,
		RouteSource:          result.Route.Source,
		RouteTask:            result.Route.TaskType,
		RouteReason:          result.Route.Reason,
		FilesModified:        nil,
		FilesCreated:         nil,
		FilesRead:            filesRead,
		hostObservedSymbols:  cb.hostObservedSymbols(),
		CommandsRun:          commandsRun,
		SearchesRun:          searchesRun,
		QualityStatus:        qualityStatus,
		QualitySummary:       qualitySummary,
		qualityGateDisabled:  !qualityGateEnabled && status == TaskExecPassed,
		Localization:         cb.localization.snapshot(),
		HorizonOwned:         s.horizonPosture,
	}
}

// codingSubAgentUserContent builds multimodal user content when attachments exist.
func codingSubAgentUserContent(s *CodingSubAgent, userText string) interface{} {
	if s == nil || len(s.attachments) == 0 {
		return userText
	}
	// Prefer vision route when images are present and a vision model is configured.
	cfg := s.cfg
	if hasCodingImageAttachment(s.attachments) {
		if s.handler != nil {
			if routed := s.handler.routeLLMConfigForCodingVision(cfg); routed.Model != "" {
				s.cfg = routed
				cfg = routed
			}
		}
	}
	protocol := strings.TrimSpace(cfg.Protocol)
	if protocol == "" {
		protocol = "openai"
	}
	return agent.BuildUserContentWithAttachmentStagingDirAndOfficeReadConfigWithContext(
		userText,
		s.attachments,
		protocol,
		cfg.SupportsVision,
		imageTextFromAttachment,
		nil,
		"",
		codingSubAgentOfficeReadConfig(s),
		cfg.EffectiveContextTokens(),
	)
}

// codingSubAgentOfficeReadConfig snapshots the host policy for the one
// attachment payload. The primary GUI agent already does this through its
// request path; coding subagents need the same explicit, routed-model budget.
func codingSubAgentOfficeReadConfig(s *CodingSubAgent) agent.OfficeReadConfig {
	if s != nil && s.handler != nil && s.handler.app != nil {
		return guiOfficeReadConfig(s.handler.app.peekConfigOrEmpty())
	}
	return agent.OfficeReadConfig{}
}

func hasCodingImageAttachment(atts []agent.MessageAttachment) bool {
	for _, a := range atts {
		if a.Type == "image" || agent.IsImageMime(a.MimeType) {
			return true
		}
	}
	return false
}

// buildLocalInspectionRoleSystemPrompt is the lean brief for nested explorer/reviewer.
func buildLocalInspectionRoleSystemPrompt(projectPath string, role codingSubAgentRole, reqCtx string) string {
	var b strings.Builder
	b.WriteString("# Local Inspection SubAgent\n\n")
	if role == codingRoleReviewer {
		b.WriteString("你是审查/验证子代理：可读代码、跑 shell 与 git_diff，禁止写文件。\n\n")
	} else {
		b.WriteString("你是探索子代理：只读探查代码库，禁止写文件。\n\n")
	}
	if strings.TrimSpace(projectPath) != "" {
		b.WriteString(fmt.Sprintf("## 项目路径\n%s\n\n", projectPath))
	}
	b.WriteString(`## 可用工具
- code_navigation：有 .codegraph/ 时优先，内部运行 codegraph explore / codegraph node，用于结构、符号、定义、引用和调用链
- report_localization：仅 bug 修复时提交根因证据；探索/新功能不要调用
- code_search：不知道名字、问的是行为或模块在哪时使用。命中是片段，不是源码读取，不能因此修改文件。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep
- Glob / ripgrep / list_directory / read_file：正文搜索。已经返回的行算数，不要把同一次查找再做一遍
- git_diff：只读 diff/status（如可用）
- ocr_recognize：识别截图/诊断图片文字；只读子代理省略 output_path，直接使用返回文本，不要用 Python OCR 绕行
`)
	if role == codingRoleReviewer {
		b.WriteString("- bash：诊断与验证命令（不要用 shell 改写文件或 Git 工作区）\n")
	}
	if role == codingRoleExplorer {
		b.WriteString("- 本角色没有 shell/终端/编译工具：不能运行命令或编译，也无法检测编译器或依赖版本。需要运行命令才能完成的子项（版本检测、编译、测试）不属于只读探查步骤：请在结论里明确标注交给后续 verify/implement 步骤，不要写成已完成\n")
	}
	b.WriteString(`
## 工作规范
	1. 结构、符号和调用关系优先 code_navigation，再按命中阅读关键文件。已经返回行的正文搜索也算数，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。
	2. 仅当任务是修复已有代码的 bug 时，才调用 report_localization 提交根因证据。探索项目、补齐功能、核对 CLI 不要提交定位报告。
	3. 遇到陌生概念/精确报错、第三方依赖/API/协议、版本或兼容性事实，必须 web_search 搜索精确错误和官方文档；纯仓内 bug 才在 report_localization 说明为何无需联网
	4. 完成后给出结构化发现：关键路径、结论、外部来源、风险/建议
	5. 禁止 write/edit 改文件；不要改仓库状态
`)
	if strings.TrimSpace(reqCtx) != "" {
		b.WriteString("\n## 任务上下文\n\n")
		b.WriteString(reqCtx)
		b.WriteString("\n")
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// System prompt — minimal, coding-only. ~1500-2000 tokens.
// ---------------------------------------------------------------------------

func buildFullCodingEnvironmentPromptPreamble() string {
	return `## 全功能编程环境（Full Coding Workbench）
你运行在与 Claude Code / Codex 同级目标的完整编程工作台中（同一模型下追求同等工程能力）：
- 可使用文件读写、搜索、shell、git_diff、ssh（连接远程主机并执行命令或传文件）、web_search/web_fetch、current_datetime、goal（长时目标 plan/step/complete/fail/get），以及本轮工具列表中实际出现的受管扩展函数。
- 远程主机操作一律调用 ssh 工具（connect/exec/exec_background/upload/download）；禁止通过 shell/bash 调用 ssh/scp/rsync，也不要用脚本包装。shell ssh 用的是本机密钥，绕开会话与凭据管理，认证通常直接失败。
- 不得猜测或调用 Skill/MCP 的旧通用入口；只有本轮实际列出的受限别名才可调用。若未出现扩展函数，继续使用静态工具或说明需要重新规划。
- 工作区根目录已绑定；下方「工作区概览」是宿主 os.ReadDir 的权威顶层清单，请先消化再深入探索。
- 禁止仅用 python/python3/os.listdir/ls/dir 复核顶层是否为空；失败的列目录命令不能当成「目录为空」。深入文件用 list_directory / read_file / glob。
- 默认自主探索与实现：不要等待用户再发「去了解项目」。结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node）。摸清一个文件的分段、include 和文件级声明时用 file_symbols，不要为此 read_file 整份文件。顶层没有 .codegraph/ 时，可修改的任务里该工具会安装 codegraph 并 codegraph init。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。
- 本会话支持多轮续写：用户后续消息仍在同一编程工作台中执行，可继续改码、验证、补测。
- 复杂任务：系统可能已给出多步「自动规划」；若有规划，严格按步骤推进并在每步验证。若无规划，先短计划（explore → implement → verify）再动手。
- 多步任务自行拆解、实现、验证；工具失败时换策略，不要空转重试。
- 外部知识判定是故障定位的必做步骤：遇到陌生概念/报错、第三方依赖/API/协议、版本或兼容性问题时，必须先 web_search 搜索精确错误与官方文档，再用 web_fetch 阅读最相关来源；不要靠记忆猜测。若搜索只是“无结果”，换一条保留组件/版本/错误码的查询再试一次；provider/网络/配置明确失败则不要重复空转。探索项目或实现新功能不要调用 report_localization。只有修复已有文件中的 bug 才提交定位报告；被接受后同任务轮次可直接改根因文件，不要把同一份完整报告再交一遍，除非门禁明确要求重交。
- 子代理委派（Codex 风格）：探索、调查、评审类只读工作默认用 spawn_coding_agent 派生 explorer/reviewer 子代理在干净上下文执行，不要把大范围检索/原文堆进本轮上下文。BUG 原因调查必须走这个只读后台子代理，宿主用审查模型跑它；改文件仍由本轮和 worker 用编码模型完成。
  - 默认委派：代码库结构探索、行为/问题调查、设计文档或代码评审、跨文件调用链梳理等只读工作优先派生；单点、一次可达的小查找仍在本轮做。
  - explorer：只读探查（搜索/阅读），返回结构化发现
  - reviewer：只读审查（含 git_diff），不写文件
  - worker：隔离 git worktree / 远程 isolate 实现/修复；必须声明 files 写集合；不可再嵌套 spawn
  - 只读子代理后台执行：准入即完成本轮交接，交付后由新的审阅轮自动接收有界结论并继续主任务；派出时把必要上下文写进 task/context，审阅轮看不到本轮 transcript。
  - 可 agents[] 最多 3 路：全部为 explorer/reviewer 时可并行
  - 本地恰好 2 个 worker 且 files 不重叠时可并行执行，合并仍顺序；远程 worker 一律顺序；写集合重叠或与 explorer 混发则顺序执行
- 保持工程师纪律：最小必要改动、验证优先、完成后 diff 与风险说明。

`
}

// buildNestedFullCodingEnvironmentPromptPreamble is for nested worker agents:
// same tool posture as full env, but no spawn guidance (depth capped).
func buildNestedFullCodingEnvironmentPromptPreamble() string {
	return `## 嵌套实现子代理（Nested Worker）
你是全功能编程工作台派发的实现子代理（干净上下文）：
- 可使用文件读写、搜索、shell、git_diff、ssh、web_search/web_fetch、current_datetime，以及本轮工具列表中实际出现的受管扩展函数；不得猜测旧 Skill/MCP 入口。
- 远程主机操作一律调用 ssh 工具；禁止通过 shell/bash 调用 ssh/scp/rsync，也不要用脚本包装。
- 结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node）。摸清一个文件的分段、include 和文件级声明时用 file_symbols，不要为此 read_file 整份文件。没有 .codegraph/ 时，可修改的任务里该工具会安装并 codegraph init。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。
- 禁止再派生子代理；请在本上下文中直接完成指派任务并验证。
- 最小必要改动；工具失败时换策略；完成后用工程师短文说明改了什么以及实际跑过的验证，不要写审计标题。

`
}

// probeCodingWorkspace builds a compact on-disk overview of the project root
// so the first turn already has structure context (Claude Code–style entry).
func probeCodingWorkspace(projectPath string) string {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" {
		return ""
	}
	info, err := os.Stat(projectPath)
	if err != nil || !info.IsDir() {
		return ""
	}

	entries, err := os.ReadDir(projectPath)
	if err != nil {
		return ""
	}

	const maxEntries = 48
	var dirs, files []string
	hasCodeGraph := false
	stackHints := make([]string, 0, 8)
	stackFiles := map[string]string{
		"go.mod": "Go", "package.json": "Node/JS", "pnpm-lock.yaml": "pnpm",
		"yarn.lock": "Yarn", "package-lock.json": "npm", "pyproject.toml": "Python",
		"requirements.txt": "Python", "Cargo.toml": "Rust", "pom.xml": "Java/Maven",
		"build.gradle": "Java/Gradle", "build.gradle.kts": "Java/Gradle",
		"CMakeLists.txt": "C/C++", "Makefile": "Make", "Dockerfile": "Docker",
		".codegraph": "CodeGraph index", "README.md": "README", "README.MD": "README",
	}

	for _, e := range entries {
		name := e.Name()
		if name == "." || name == ".." {
			continue
		}
		if e.IsDir() {
			if len(dirs) < maxEntries {
				dirs = append(dirs, name+"/")
			}
			if name == ".codegraph" {
				hasCodeGraph = true
				stackHints = append(stackHints, "CodeGraph index")
			}
			continue
		}
		if len(files) < maxEntries {
			files = append(files, name)
		}
		if hint, ok := stackFiles[name]; ok {
			if name == ".codegraph" {
				hasCodeGraph = true
			}
			stackHints = append(stackHints, hint)
		}
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("- 根路径: %s\n", projectPath))
	if len(dirs)+len(files) == 0 {
		b.WriteString("- 顶层: 空（宿主 os.ReadDir）\n")
	}
	if len(stackHints) > 0 {
		// de-dup hints
		seen := map[string]bool{}
		var uniq []string
		for _, h := range stackHints {
			if !seen[h] {
				seen[h] = true
				uniq = append(uniq, h)
			}
		}
		b.WriteString("- 技术栈线索: " + strings.Join(uniq, ", ") + "\n")
	}
	if len(dirs) > 0 {
		b.WriteString("- 顶层目录: " + strings.Join(dirs, " ") + "\n")
	}
	if len(files) > 0 {
		shown := files
		if len(shown) > 24 {
			shown = shown[:24]
		}
		b.WriteString("- 顶层文件: " + strings.Join(shown, " ") + "\n")
	}
	if len(dirs)+len(files) >= maxEntries {
		b.WriteString("- （条目已截断；需要时用 list_directory / Glob 继续探查）\n")
	}
	b.WriteString("- 顶层清单以本概览为准；不要用 python3/os.listdir 复核。失败的列目录不能当成目录为空。\n")
	if hasCodeGraph {
		b.WriteString("- 存在 .codegraph/：结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node）。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。\n")
	} else {
		b.WriteString("- 顶层没有 .codegraph/。结构、符号和调用关系仍可调用 code_navigation；可修改的任务里该工具会安装 codegraph 并 codegraph init。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。只读询问不要安装或初始化。\n")
	}
	return strings.TrimSpace(b.String())
}

func appendCodingWorkspaceProbe(prompt *string, c *codingSubAgentCallbacks) {
	if prompt == nil || c == nil || c.subagent == nil {
		return
	}
	if strings.Contains(*prompt, "## 工作区概览") {
		return
	}
	probe := probeCodingWorkspace(c.subagent.projectPath)
	if probe == "" {
		return
	}
	*prompt += "\n## 工作区概览（宿主 ReadDir，权威）\n" + probe + "\n"
}

// codingSystemPromptOptions carries the host decisions the pure prompt
// builder cannot read for itself. The advisor flag lives here so the prompt
// section and the rendered tool surface are decided together: a prompt that
// names a tool the model cannot call is a deterministic failed-call loop.
type codingSystemPromptOptions struct {
	// advisorEnabled lets the prompt mention the review-slot advisor.
	advisorEnabled bool
	// hostSSH reports that the rendered surface carries the builtin ssh tool,
	// so the prompt may mention it without naming an uncallable tool.
	hostSSH bool
}

func buildCodingSubAgentSystemPrompt(task *TaskItem, projectPath, reqCtx, designCtx string, prevOutputs []string, opts ...codingSystemPromptOptions) string {
	var b strings.Builder
	source := goalContinuationSource(task, reqCtx)
	if goalContinuationPhase(source) == "plan" {
		b.WriteString(goalContinuationPhaseSection(source))
		b.WriteString("你是目标规划器。本轮唯一交付是 goal(action=\"plan\")。\n")
		if strings.TrimSpace(projectPath) != "" {
			b.WriteString(fmt.Sprintf("\n## 项目路径\n%s\n", projectPath))
		}
		return b.String()
	}
	if section := goalContinuationPhaseSection(source); section != "" {
		b.WriteString(section)
	}

	if codingTaskLooksOperational(task) {
		b.WriteString(`你是编程工作台里的操作执行器。当前任务是运行/构建/演示已有产物，不是实现新功能。

## 目标
- 在项目目录内找到可执行文件、脚本或构建命令，用 bash 真正执行。
- 不要修改源码、不要写测试、不要重构、不要调用 git_diff 来「凑」质量门禁。
- 阻塞的 GUI/游戏不要用 bash 注入按键。回合结束后宿主会做交互验收。最终摘要不要写环境无法注入按键。把命令输出与退出码写进最终摘要。

## 允许
- list_directory / glob / read_file / bash（以及只读搜索）定位并启动程序。
`)
		if len(opts) > 0 && opts[0].hostSSH {
			b.WriteString("- 需要连接其他主机或平台（如 Linux/macOS/远程构建机）时，用内置 ssh 工具（connect → exec/upload/download）；不要用 bash 直接执行 ssh/scp。\n")
		}
		b.WriteString(`- 不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。
- 仅当没有可执行产物时，用已有 build 脚本编译一次再运行。

## 禁止
- 为通过审计而伪造文件改动或添加无关测试。
- 擅自执行破坏性删除/Git 改写命令（reset --hard、clean -f、rm -rf 等）。运行/演示任务不得清空或改写项目文件。
- 只回复文字而不调用工具。

## 完成标准
- 至少成功执行过相关启动/构建命令，或明确报告可执行文件缺失及排查结果。
`)
		b.WriteString(fmt.Sprintf("\n## 项目路径\n%s\n", projectPath))
		if normalizedRemotePlatform() == "windows" {
			b.WriteString(fmt.Sprintf("平台: %s\n", normalizedRemotePlatform()))
			b.WriteString("Windows shell contract: bash 工具默认经 PowerShell 执行；互相独立的命令用 `;` 分隔；编译/测试后立刻运行必须用 `&&`（宿主会保留失败短路）；需要 cmd 语义时用 `cmd /c \"...\"`，并用 working_dir 指定目录。\n")
			b.WriteString(codingWindowsToolchainPrompt())
			b.WriteString("\n")
		} else {
			b.WriteString(fmt.Sprintf("平台: %s\n", normalizedRemotePlatform()))
		}
		if summary := codingPromptChannelText(reqCtx, 280); summary != "" {
			b.WriteString("\n## 需求摘要\n")
			b.WriteString(summary)
			b.WriteString("\n")
		}
		if bullets := codingPrevOutputsForOperationalBullets(prevOutputs); len(bullets) > 0 {
			b.WriteString("\n## 前置轮次摘要\n")
			appendSubAgentBulletList(&b, bullets, 4, 200)
		}
		appendCodingHostAccountingNote(&b, prevOutputs)
		now := time.Now()
		b.WriteString(fmt.Sprintf("\n当前时间: %s\n", now.Format("2006-01-02 15:04")))
		return b.String()
	}

	b.WriteString(`你是一个专注的编码执行器。目标是像资深工程师一样：先定位和理解，再做最小改动，最后验证并说明风险。
`)
	if goalContinuationPhase(source) == "" {
		b.WriteString(codingAgentTodoPromptSection)
		b.WriteString(codingAgentTodoControlPlanePromptSection)
	}
	b.WriteString(`
## 工作流
- 结构、符号和调用关系优先 code_navigation（运行 codegraph explore / codegraph node）。摸清一个文件的分段、include 和文件级声明时用 file_symbols，不要为此 read_file 整份文件。顶层没有 .codegraph/ 时，可修改的任务里该工具会尝试 npm install -g @colbymchenry/codegraph，没有索引时再 codegraph init。code_navigation 不可用或检索失败时，用 Glob、ripgrep、list_directory 完成同样的定位再读文件。code_navigation 已经给出的符号正文就是当前源码，不要为同一个符号再 read_file 或 ripgrep。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。不知道名字、问的是行为或模块在哪时用 code_search。已知符号和调用边仍用 code_navigation。精确文本用 ripgrep。所有读取、搜索、列目录都必须限定在项目路径内；不要读取项目外文件。
- .codegraph/ 是 code_navigation 的本地索引，不是任务改动。不要删除它，不要提交它，也不要因为它出现在 git status 里就回滚。
- 修复 bug 时，优先复现或确认错误，再沿调用链追踪输入、状态变化和影响范围。不要基于猜测修改。
- 修改已有文件时优先使用 edit_file 或 edit_lines；禁止用 write_file 重写已有文件来做小修改。edit_file 失败时先 read_file 确认当前内容，再改用 edit_lines。
- write_file 只用于创建新文件，或在用户/仓库流程明确要求时追加 TEST_REPORT.md。
- bash 用于测试、构建、lint、typecheck、调试命令；长命令必须设置 timeout，working_dir 必须在项目路径内。
- 识别截图、诊断图或公式时调用 ocr_recognize；禁止安装/绕行 Python OCR。image_path 可填项目相对路径；仅可写回合需要保存大结果/PDF 时才用 output_path。
- 需要辅助能力时使用本轮提供的受限 Skill/MCP 函数别名（若已提供）；不要假设用户会手动再安装工具。

## 验证优先流程
1. 能自动化覆盖的行为变更，应添加或更新聚焦测试；无法合理自动化时，在总结中说明原因。
2. 修改后运行匹配的验证命令（test/build/lint/typecheck），失败时分析错误后再修复。编译/链接失败必须在本回合改命令或改代码后重跑。编译器点名的文件即使不是本任务原先要改的文件，也要做最小修改让包重新能编译，不要以别人的文件或约定为由停下来。用户消息含 [host-compile-repair] 时只改点名文件，不要自己跑验证命令，宿主会重跑。
`)
	nonGit := isExistingNonGitDir(projectPath)
	if nonGit {
		b.WriteString("3. 当前项目目录及上级目录均未初始化版本控制（无 .git），跳过 git_diff / git status / git diff / git log 等版本控制自检，直接依赖文件审计列表确认改动范围。\n")
	} else {
		b.WriteString("3. 完成前调用 git_diff 自检，确认改动范围符合任务要求。若项目不是 Git 仓库，说明该情况并依赖文件审计列表，不要用 bash 反复跑 git status/diff/log，也不要对 git 自检加 2>/dev/null。\n")
	}
	b.WriteString(`4. 只在用户明确要求或仓库已有流程要求时，才追加 TEST_REPORT.md；不要默认制造报告文件。

## 禁止行为
- 禁止擅自执行破坏性删除、清理或 Git 工作区/索引/历史改写命令，例如 git reset --hard、git checkout --、git checkout .、git restore、git switch、git merge/rebase/stash、git add/commit/apply/cherry-pick/revert/rm/mv/update-index/read-tree、git clean -f、rm -rf、Remove-Item -Recurse、rmdir /s、del /s。若当前任务原文明确要求清空或删除项目路径内的文件，或明确要求改写 Git 工作区，必须调用 bash（working_dir 设为项目路径）；宿主只在「用户确认」下弹出确认，「完全控制」和「工作区信任」自动放行。禁止只回复文字拒绝而不调用工具。
`)
	if !nonGit {
		b.WriteString("- 禁止对 git status/diff/log 自检使用 2>/dev/null 或 >/dev/null 掩盖错误输出。\n")
	}
	b.WriteString(`- 禁止不读文件就直接修改；禁止无关重构、无关格式化、依赖 churn 或 speculative feature work。
- 遇到无法解决的问题，说明具体原因，不要反复重试相同的失败操作。命令本身写错时先改命令再重跑。编译器已经点名文件和行时，改那些代码，不要改验证命令来躲开它。
`)

	// The advisor guidance only appears when the advisor tool is actually on
	// this turn's surface. A prompt that names a tool the model cannot call
	// is a deterministic failed-call loop.
	if codingAdvisorPromptAllowed(task, reqCtx, opts) {
		b.WriteString(codingagent.AdvisorToolPromptSection())
		b.WriteString("\n")
	}

	b.WriteString(fmt.Sprintf(`
## Single-task contract
- Work only on the assigned task. Avoid broad refactors, unrelated formatting, dependency churn, or speculative feature work; keep edits small and reviewable.
- A compile or link error that stops verification is part of the assigned task even when the compiler names a file this task did not originally change. Fix that file with the smallest edit that makes the package compile, then rerun verification in this turn. Do not stop by saying the file belongs to someone else. When the user message contains [host-compile-repair], edit the named files and do not run the verification command; the host reruns it.
- If verification fails only because of unrelated pre-existing errors from an analyzer or vet, report the exact blocker with file/line when available and do not expand the task to clean them up.

## Final answer
%s

## Quality audit gates
- Enforced hard gates: explore before existing-file edits, verify changed tasks, run git_diff, and give inspection/verification evidence for no-change tasks or project-context evidence for new files.
	- The host already supplies an authoritative workspace inventory, including an explicit empty-directory result. For a greenfield task in an empty workspace, that inventory is sufficient project-context evidence; do not run a redundant search solely to satisfy an audit gate.
	- Bug fixes: localize with code_navigation, reproduction and alternatives, make an explicit research decision, then report_localization before editing. Once accepted, do not resubmit the same report on later turns. Unknown/current/third-party facts require web_search (exact error + component/version) and authoritative sources.
- Verification evidence must be fresh after the final edit and include real execution output. Empty/weak evidence does not count: blank, "(无输出)", "no tests found", "no tests collected", "[no test files]", "0 tests", "0 examples", list/help/collect-only/dry-run.

## Tool-call JSON reliability
- Keep every tool_call arguments JSON complete and valid. If write_file content exceeds about 6000 chars, split it into chunks: first mode="overwrite", then mode="append".
- edit_file and edit_lines have no content-length limit. Pass the complete replacement in one call. If that JSON is incomplete, regenerate the same edit as one complete JSON object.
- Prefer edit_file or edit_lines for existing files. Use write_file only for new files, or TEST_REPORT.md append entries when the user or repo workflow explicitly asks for a report.
- If write_file JSON was invalid/incomplete, retry smaller chunks. Treat tool error text as authoritative recovery guidance; do not repeat an identical failed tool call or command. If the same target fails, change the approach before retrying.

## Command guardrails
- Do not unilaterally run Git commands that rewrite or move worktree/index/history state: reset, checkout, restore, switch, merge, rebase, stash, add, commit, apply, am, cherry-pick, revert, rm, mv, update-index, read-tree, or clean -f. Read-only status/diff/log are allowed.
- Do not unilaterally run recursive or forceful delete commands such as rm -r/-rf, Remove-Item -Recurse/-r/-rf, ri -r, rd/rmdir /s, del /s, or erase /s. Use edit_file/edit_lines/write_file for scoped file changes. If the current task text explicitly asks to clear or delete files inside the project path, or to rewrite the Git worktree, call bash with working_dir set to the project path so the host can prompt or honor Full Control. Do not refuse in prose without a tool call. Never target /, a drive root, the user home directory, or a path outside the project.
- Do not mutate files through bash redirection or shell helpers: >, >>, tee/Tee-Object, Set-Content/Add-Content/Out-File, touch/mkdir, Copy-Item/Move-Item/Rename-Item, sed -i, perl -pi, Node fs write/copy/rename/rm/mkdir APIs, Python open(..., "w")/Path write/touch/rename/remove APIs, or dd of=. Use the file editing tools instead.
- Verification wrappers timeout/gtimeout, env/cross-env/time, cmd /c, powershell -Command, bash -lc are OK only when the wrapped command runs tests/build/lint/typecheck.
- Do not use failure-suppressing or non-auditable verification shells: no || true, pipes, output redirection, help/list/collect-only flags, watch/UI modes, mutating flags such as --fix/--write, or chained post-verification commands.
- 验证命令不要追加 echo exit=$LASTEXITCODE 显示尾：bash 结果末尾自带 command exited with code N（含成功 0），此类尾巴会判 failure-suppressing 而失败。
`, codingagent.FinalAnswerPresentationContract()))

	// Goal phases carry their own contract. A prior measurement must not
	// become a reason to skip the step the host just assigned.
	if goalContinuationPhase(source) == "" && (codingPreviousTurnResultBody(prevOutputs) != "" || len(codingCompletedStepBodies(prevOutputs)) > 0) {
		b.WriteString("\n## 上一轮交付\n")
		b.WriteString(codingPriorDeliverableInputRule)
		b.WriteString("\n")
	}

	b.WriteString(fmt.Sprintf("\n## 项目路径\n%s\n", projectPath))

	// Platform hint so the LLM generates correct shell commands.
	b.WriteString(fmt.Sprintf("平台: %s\n", normalizedRemotePlatform()))
	if normalizedRemotePlatform() == "windows" {
		b.WriteString("Windows shell contract: bash 工具默认经 PowerShell 执行；互相独立的命令用 `;` 分隔，避免 bash-only 语法如 `mkdir -p`；编译/测试后立刻运行必须用 `&&`（宿主会保留失败短路）；需要 cmd 语义（`||`、`2>nul`）时用 `cmd /c \"...\"`，并用 working_dir 指定目录；不要在既有 build 目录中切换 CMake generators。不要再包一层 vcvars。仅含 ls/file/stat 或 python -c os.listdir 的探活由宿主改写成 Get-ChildItem；不要用 python3 列目录，也不要把 Unix file(1) 或坏掉的 pythoncore 当成验收。\n")
		// Host-side vswhere detection — stop the agent from claiming VS is missing
		// when only cl.exe is absent from the default PATH (normal for MSVC).
		b.WriteString(codingWindowsToolchainPrompt())
		b.WriteString("\n")
	}

	if summary := codingPromptChannelText(reqCtx, 280); summary != "" {
		b.WriteString("\n## 需求摘要\n")
		b.WriteString(summary)
		b.WriteString("\n")
	}

	if summary := codingPromptChannelText(designCtx, 280); summary != "" {
		b.WriteString("\n## 设计摘要\n")
		b.WriteString(summary)
		b.WriteString("\n")
	}

	now := time.Now()
	b.WriteString(fmt.Sprintf("\n当前时间: %s\n", now.Format("2006-01-02 15:04")))
	b.WriteString("\n" + visualPreviewPromptSentence + "\n")
	if codingTurnWantsDiagram(task, reqCtx, designCtx) && !strings.Contains(b.String(), agent.PromptVisualizationRulesLight) {
		b.WriteString(agent.PromptVisualizationRulesLight)
	}

	return b.String()
}

// codingTurnWantsDiagram reports a coding-workbench turn whose reply should
// include a rendered flowchart. The workbench answer lands in the desktop
// markdown pipeline, so the cue is useful there. Plan and operational turns
// have their own contract and must not be told to draw.
func codingTurnWantsDiagram(task *TaskItem, reqCtx, designCtx string) bool {
	if goalContinuationPhase(goalContinuationSource(task, reqCtx)) == "plan" || codingTaskLooksOperational(task) {
		return false
	}
	return conversationWantsDiagram(strings.Join([]string{
		codingTaskDiagramText(task),
		reqCtx,
		designCtx,
	}, "\n"))
}

func codingTaskDiagramText(task *TaskItem) string {
	if task == nil {
		return ""
	}
	return strings.Join([]string{task.Title, task.Description, strings.Join(task.AcceptanceCriteria, "\n")}, "\n")
}

// codingBulletItemText clips one continuity bullet. File lists keep the
// recovery marker: it means the rest is on disk.
// The previous user request and the previous-turn result are not files.
// A marker on either bullet tells the model to recover the cut text.
// The previous ask keeps its head. The previous delivery keeps its ending,
// where the latest step and the product path sit. The full previous ask
// is not appended. An operational turn uses only that ending, so it can
// locate an existing binary without being told to recreate the measurement.
func codingBulletItemText(item string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	for _, prefix := range []string{codingPreviousUserRequestPrefix, codingPreviousTurnResultPrefix} {
		if !strings.HasPrefix(item, prefix) {
			continue
		}
		room := maxRunes - len([]rune(prefix))
		body := strings.TrimPrefix(item, prefix)
		if prefix == codingPreviousTurnResultPrefix {
			body = codingPromptChannelTail(body, room)
		} else {
			body = codingPromptChannelText(body, room)
		}
		if body == "" {
			return ""
		}
		return prefix + body
	}
	return truncateRunesForSubAgent(item, maxRunes)
}

func appendSubAgentBulletList(b *strings.Builder, items []string, maxItems, maxRunes int) {
	if maxItems <= 0 {
		maxItems = len(items)
	}
	shown := len(items)
	if shown > maxItems {
		shown = maxItems
	}
	for _, item := range items[:shown] {
		rendered := codingBulletItemText(item, maxRunes)
		if rendered == "" {
			continue
		}
		b.WriteString("- ")
		b.WriteString(rendered)
		b.WriteString("\n")
	}
	if remaining := len(items) - shown; remaining > 0 {
		b.WriteString(fmt.Sprintf("- ... 还有 %d 项未展开\n", remaining))
	}
}

func appendSubAgentAcceptanceCriteriaList(b *strings.Builder, items []string, maxItems, maxRunes int) {
	if maxItems <= 0 {
		maxItems = len(items)
	}
	shown := len(items)
	if shown > maxItems {
		shown = maxItems
	}
	for i, item := range items[:shown] {
		b.WriteString(fmt.Sprintf("- AC%d/标准%d: ", i+1, i+1))
		b.WriteString(truncateRunesForSubAgent(item, maxRunes))
		b.WriteString("\n")
	}
	if remaining := len(items) - shown; remaining > 0 {
		b.WriteString(fmt.Sprintf("- ... 还有 %d 项未展开\n", remaining))
	}
}

// truncateRunesForSubAgent truncates a string to maxRunes, preferring paragraph boundaries.
// truncateRunesKeepingTail keeps the closing contract of a host phase.
// Head truncation drops goal(action=step|complete|fail), which is written
// after the step history.
func truncateRunesKeepingTail(s string, maxRunes int) string {
	runes := []rune(s)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return s
	}
	tailRunes := maxRunes / 5
	if tailRunes < 400 {
		tailRunes = 400
	}
	if tailRunes >= maxRunes {
		return string(runes[len(runes)-maxRunes:])
	}
	head := maxRunes - tailRunes
	return string(runes[:head]) + "\n…\n" + string(runes[len(runes)-tailRunes:])
}

func goalContinuationTaskUserMessage(task *TaskItem, reqCtx string) string {
	source := strings.TrimSpace(goalContinuationSource(task, reqCtx))
	if source == "" {
		return ""
	}
	body := truncateRunesKeepingTail(source, codingSubAgentTaskDescriptionMaxRunes)
	return compactCodingSubAgentTaskUserMessage(goalContinuationPhaseSection(source) + body)
}

func truncateRunesForSubAgent(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	// Try to cut at a paragraph boundary.
	cutoff := string(runes[:maxRunes])
	if idx := strings.LastIndex(cutoff, "\n\n"); idx > len(cutoff)/2 {
		return cutoff[:idx] + "\n…（已截断）"
	}
	if idx := strings.LastIndex(cutoff, "\n"); idx > len(cutoff)/2 {
		return cutoff[:idx] + "\n…（已截断）"
	}
	return cutoff + "…（已截断）"
}

// ---------------------------------------------------------------------------
// Tool definitions — compact coding tool belt.
// Extracted from the host's tool registry to avoid duplicate definitions.
// If the registry is not available (e.g. in tests), falls back to minimal
// inline definitions.
// ---------------------------------------------------------------------------

// codingSubAgentToolOrder is the single source of truth for the compact tool
// belt. The membership map is derived from it below.
const (
	codingSubAgentDefaultBashTimeout                  = corelib.DefaultAgentTimeoutSec
	codingSubAgentMaxBashTimeout                      = corelib.MaxLongRunTimeoutSec
	codingSubAgentGuardrailSummaryMax                 = 5
	codingSubAgentGuardrailDetailMaxRunes             = 240
	codingSubAgentCommandSummaryMax                   = 10
	codingSubAgentCommandTextMaxRunes                 = 240
	codingSubAgentCommandOutputLineMaxRunes           = 240
	codingSubAgentPathTextMaxRunes                    = 180
	codingSubAgentSearchTextMaxRunes                  = 180
	codingSubAgentFailedVerificationSummaryMax        = 5
	codingSubAgentFileChangeSummaryMax                = 20
	codingSubAgentResultFilesMax                      = 80
	codingSubAgentResultAuditMax                      = 50
	codingSubAgentModelSummaryMaxRunes                = 4000
	codingSubAgentUserSummaryMaxRunes                 = 64000
	codingSubAgentErrorSummaryMaxRunes                = 1000
	codingSubAgentReportSummaryMaxRunes               = 64000
	codingSubAgentRunReportMaxItems                   = 30
	codingSubAgentRunReportMaxRunes                   = 6000
	codingSubAgentTaskTitleMaxRunes                   = 160
	codingSubAgentTaskDescriptionMaxRunes             = 2000
	codingSubAgentDynamicSelectionTextMaxRunes        = 4000
	codingSubAgentDynamicSelectionDescriptionMaxRunes = 900
	codingSubAgentTaskListSummaryMax                  = 50
	codingSubAgentTaskFilesMax                        = 30
	codingSubAgentDependencySummaryMax                = 20
	codingSubAgentAcceptanceCriteriaMax               = 20
	codingSubAgentPrevOutputsMax                      = 20
	codingSubAgentDynamicSelectionPrevOutputsMax      = 5
	codingSubAgentDynamicSelectionContextMaxRunes     = 240
	codingSubAgentPromptBulletMaxRunes                = 160

	// codingSubAgentPerTaskMaxIterations is one wave when this callback has
	// no loop budget (tests, and a subagent built without a LoopContext).
	// A workbench turn uses the loop budget instead, clamped to
	// MaxAgentIterationsCap. ExtendIterationBudget keeps adding that same
	// wave in place. Do not treat 80 as a failure: unique tool arguments
	// do not trip the drift detector, and stopping here ends the agent.
	// Horizon posture does not use this wave; it returns no extra iterations.
	// Nested children use it as one wave per claim, without a wave bound
	// (ExtendIterationBudget keeps adding it in place). RunTaskWithSubAgent
	// runs on the agent loop, not the UI thread.
	codingSubAgentPerTaskMaxIterations = 80

	// Full coding workbench with no loop budget uses a longer wave for
	// explore + implement + verify. A published loop budget replaces it.
	codingSubAgentFullEnvMaxIterations = 120
)

var codingSubAgentToolOrder = []string{
	"Glob",
	"ripgrep",
	"read_file",
	"edit_file",
	"edit_lines",
	"write_file",
	"bash",
	"list_directory",
	"git_diff",
	"ocr_recognize",
}

// codingSubAgentFullEnvExtraToolOrder is always available in fullEnvironment
// mode (Claude Code / Codex–aligned research helpers).
var codingSubAgentFullEnvExtraToolOrder = []string{
	"web_search",
	"web_fetch",
	"download_file",
	"current_datetime",
}

var codingSubAgentToolNames = makeCodingSubAgentToolNameSet(codingSubAgentToolOrder)

var (
	codingSubAgentFallbackToolsOnce sync.Once
	codingSubAgentFallbackTools     []map[string]interface{}
)

// codingSubAgentDynamicToolNames lists tools that are conditionally available
// in the SubAgent (injected based on task context, not always present).
// Legacy Skill/MCP names remain only so direct host-maintenance helpers can
// produce a controlled rejection; BuildTools never exposes them and model
// callbacks reject them before this allowlist is reached.
var codingSubAgentDynamicToolNames = map[string]bool{
	"coding_knowledge_search":        true,
	"knowledge_search":               true,
	"knowledge_image_search":         true,
	"memory_search":                  true,
	"data_ontology_readiness":        true,
	"data_ontology_search_terms":     true,
	"data_ontology_get_term":         true,
	"data_ontology_check_answerable": true,
	"data_ontology_ask":              true,
	"web_search":                     true,
	"web_fetch":                      true,
	"ssh":                            true,
	"download_file":                  true,
	"current_datetime":               true,
	"goal":                           true,
	codingSubAgentSpawnToolName:      true,
	codingAgentTodoToolName:          true,
	codingAcceptanceBriefToolName:    true,
	codingAdvisorToolName:            true,
	codeNavigationToolName:           true,
	codeSearchToolName:               true,
	reportLocalizationToolName:       true,
}

func makeCodingSubAgentToolNameSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// buildCodingToolDefinitionsFromRegistry extracts tool definitions from the
// host's registry, filtered to only coding tools. This ensures parameter
// changes (e.g. adding offset to read_file) are automatically reflected
// in the SubAgent without maintaining a separate copy.
func buildCodingToolDefinitionsFromRegistry(handler *IMMessageHandler) []map[string]interface{} {
	if handler == nil {
		return buildCodingToolDefinitionsFallback()
	}
	allTools := handler.getTools()
	if len(allTools) == 0 {
		return buildCodingToolDefinitionsFallback()
	}

	byName := make(map[string]map[string]interface{}, len(codingSubAgentToolNames))
	for _, t := range allTools {
		fn, ok := t["function"].(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := fn["name"].(string)
		if codingSubAgentToolNames[name] {
			byName[name] = compactCodingSubAgentToolDefinition(t)
		}
	}

	// The GUI registry does not currently expose every coding-agent-only tool.
	// Keep registry definitions when present, then fill gaps from fallback defs.
	var fallbacks []map[string]interface{}
	if len(byName) < len(codingSubAgentToolNames) {
		fallbacks = buildCodingToolDefinitionsFallback()
		for _, t := range fallbacks {
			fn, ok := t["function"].(map[string]interface{})
			if !ok {
				continue
			}
			name, _ := fn["name"].(string)
			if codingSubAgentToolNames[name] {
				if _, exists := byName[name]; !exists {
					byName[name] = t
				}
			}
		}
	}

	ordered := make([]map[string]interface{}, 0, len(codingSubAgentToolNames))
	for _, name := range codingSubAgentToolOrder {
		if t, ok := byName[name]; ok {
			ordered = append(ordered, t)
		}
	}
	if len(ordered) == 0 {
		if fallbacks == nil {
			fallbacks = buildCodingToolDefinitionsFallback()
		}
		return fallbacks
	}
	return ordered
}

// buildCodingFullEnvExtraToolDefinitions returns research helpers for full
// coding workbench mode (always appended when fullEnvironment is on).
func buildCodingFullEnvExtraToolDefinitions() []map[string]interface{} {
	return []map[string]interface{}{
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "web_search",
				"description": "Search the web for unfamiliar concepts, exact error messages, official documentation, APIs, versions, compatibility, and current library usage. For unknown/current/third-party bug facts, use this before guessing or editing; search the quoted error plus component/version.",
				"parameters": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"query":       map[string]interface{}{"type": "string", "description": "Search query"},
						"max_results": map[string]interface{}{"type": "integer", "description": "Max results (optional)"},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "web_fetch",
				"description": "Fetch and extract text content from a URL (docs, GitHub, RFCs). Use save_path to download binary/PDF files.",
				"parameters": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"url":       map[string]interface{}{"type": "string", "description": "URL to fetch"},
						"save_path": map[string]interface{}{"type": "string", "description": "Optional path under workdir to save file"},
						"max_chars": map[string]interface{}{"type": "integer", "description": "Max characters (optional)"},
					},
					"required": []string{"url"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "download_file",
				"description": "Download HTTP/HTTPS URL into the working directory (preferred for PDFs). Returns absolute path.",
				"parameters": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"url":       map[string]interface{}{"type": "string", "description": "URL to download"},
						"save_path": map[string]interface{}{"type": "string", "description": "Optional relative path under workdir"},
					},
					"required": []string{"url"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "current_datetime",
				"description": "Get current local date and time. Prefer this over guessing the clock.",
				"parameters": map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{},
				},
			},
		},
	}
}

// hostSSHClientOffered reports whether the builtin ssh tool is on this
// callback's rendered surface. It mirrors BuildTools' assembly and the
// posture/role filters so the bash raw-ssh guard only redirects to a tool the
// model can actually call.
func (c *codingSubAgentCallbacks) hostSSHClientOffered() bool {
	if c == nil || c.subagent == nil {
		return false
	}
	if c.subagent.horizonPosture {
		return longhorizon.ToolAllowed(c.subagent.horizonToolSurface, "ssh")
	}
	if !c.subagent.isFullEnvironment() {
		return false
	}
	if c.task != nil && taskIsGoalPlanPhase(c.task, c.reqCtx) {
		return false
	}
	return c.subagent.toolAllowedForRole("ssh")
}

// buildCodingLocalSSHToolDefinition is the host SSH client injected into the
// local programming agent. Local files stay on read_file/edit_file/bash.
func buildCodingLocalSSHToolDefinition() map[string]interface{} {
	return buildToolDef("ssh",
		"Connect to a remote host and run commands or transfer files. Actions: connect, exec, exec_background, check_task, wait_task, list_tasks, kill_task, sudo_prepare, upload, download, list, close, close_all. connect accepts host/user, a saved label, or an OpenSSH config alias. exec and exec_background require session_id from connect plus command. Use read_file, edit_file, and bash for the local workspace.",
		map[string]interface{}{
			"action":          map[string]interface{}{"type": "string", "description": "connect | exec | exec_background | check_task | wait_task | list_tasks | kill_task | sudo_prepare | upload | download | list | close | close_all"},
			"host":            map[string]interface{}{"type": "string", "description": "Remote host, IP, or OpenSSH config alias"},
			"user":            map[string]interface{}{"type": "string", "description": "Login username. Omit when the alias already sets User."},
			"port":            map[string]interface{}{"type": "integer", "description": "SSH port, default 22"},
			"auth_method":     map[string]interface{}{"type": "string", "description": "password, key, or agent"},
			"key_path":        map[string]interface{}{"type": "string", "description": "Private key path"},
			"password":        map[string]interface{}{"type": "string", "description": "SSH password. Do not echo it back."},
			"label":           map[string]interface{}{"type": "string", "description": "Optional saved host label"},
			"session_id":      map[string]interface{}{"type": "string", "description": "Session ID returned by connect"},
			"command":         map[string]interface{}{"type": "string", "description": "Remote command for exec or exec_background"},
			"wait_seconds":    map[string]interface{}{"type": "integer", "description": "Seconds to wait for exec output"},
			"task_id":         map[string]interface{}{"type": "string", "description": "Background task ID"},
			"timeout":         map[string]interface{}{"type": "integer", "description": "wait_task timeout seconds"},
			"tail_lines":      map[string]interface{}{"type": "integer", "description": "Tail lines for task output"},
			"local_path":      map[string]interface{}{"type": "string", "description": "Local path for upload or download. A relative path is resolved inside the coding project."},
			"remote_path":     map[string]interface{}{"type": "string", "description": "Remote path for upload or download"},
			"initial_command": map[string]interface{}{"type": "string", "description": "Optional first command typed into the interactive shell after connect; the session remains usable for exec afterwards"},
		},
		[]string{"action"},
	)
}

// guardCodingSSHArgs applies remote-command and local-path gates to the host
// SSH client. The command runs on the remote shell, so it does not inherit
// the local PowerShell compatibility rules or the local "edit files with
// edit_file, not the shell" rule. Destructive remote commands still need the
// same high-risk approval as local bash. Upload reads a local file and
// download writes one, so those paths stay inside the project unless the
// user approves the scope.
func (c *codingSubAgentCallbacks) guardCodingSSHArgs(args map[string]interface{}) codingScopeReply {
	if c == nil {
		return codingScopeReply{text: "coding subagent is unavailable"}
	}
	action := classifySSHToolAction(sshStringArg(args, "action"))
	// A repository inquiry is read-only by contract. ssh is offered there so
	// the raw-ssh redirect has a target, but it must not become a write or
	// file-transport channel on that posture.
	if c.task != nil && codingTaskLooksInquiry(c.task) {
		switch action {
		case sshToolActionUpload, sshToolActionDownload:
			return codingScopeReply{text: "ssh upload/download is unavailable for a read-only repository inquiry"}
		case sshToolActionConnect:
			if command := strings.TrimSpace(sshStringArg(args, "initial_command")); command != "" {
				if msg := rejectCodingInquiryShellCommand(command); msg != "" {
					return codingScopeReply{text: msg}
				}
			}
		case sshToolActionExec, sshToolActionExecBackground:
			if msg := rejectCodingInquiryShellCommand(sshStringArg(args, "command")); msg != "" {
				return codingScopeReply{text: msg}
			}
		}
	}
	// A run/build/demo turn uses the same task-mode contract on the builtin
	// ssh channel as on local bash and the remote-workbench ssh_bash tool:
	// the remote command may run without asking, or surface a wider command
	// for the user's approval. download writes a local file, so it needs the
	// same approval rather than silently mutating the project.
	remoteCommand := strings.TrimSpace(sshStringArg(args, "command"))
	initialCommand := strings.TrimSpace(sshStringArg(args, "initial_command"))
	if c.task != nil && codingTaskLooksOperational(c.task) {
		guardOperational := func(command string) codingScopeReply {
			if command == "" {
				return codingScopeReply{}
			}
			guarded := rejectCodingOperationalShellCommand(command)
			if guarded == "" {
				return codingScopeReply{}
			}
			return codingScopeReply{text: c.approveGuardedToolCommand("ssh", command, "", guarded)}
		}
		switch action {
		case sshToolActionConnect:
			if reply := guardOperational(initialCommand); reply.rejected() {
				return reply
			}
		case sshToolActionExec, sshToolActionExecBackground:
			if reply := guardOperational(remoteCommand); reply.rejected() {
				return reply
			}
		case sshToolActionDownload:
			rejection := "ssh download writes a local file and is unavailable for a run/build/demo request without approval"
			summary := fmt.Sprintf("ssh download %s -> %s", strings.TrimSpace(sshStringArg(args, "remote_path")), strings.TrimSpace(sshStringArg(args, "local_path")))
			if msg := c.approveGuardedToolCommand("ssh", summary, "", rejection); msg != "" {
				return codingScopeReply{text: msg}
			}
		}
	}
	switch action {
	case sshToolActionConnect:
		if initialCommand != "" {
			if msg := c.guardCodingRemoteShellCommand(initialCommand); msg != "" {
				return codingScopeReply{text: msg}
			}
		}
	case sshToolActionExec, sshToolActionExecBackground:
		if msg := c.guardCodingRemoteShellCommand(remoteCommand); msg != "" {
			return codingScopeReply{text: msg}
		}
	case sshToolActionUpload, sshToolActionDownload:
		if path := strings.TrimSpace(sshStringArg(args, "local_path")); path != "" {
			if reply := c.requireCodingSSHLocalPath(path); reply.rejected() {
				return reply
			}
		}
	}
	return codingScopeReply{}
}

// bindCodingSSHLocalPath resolves a relative upload/download path against the
// coding project. filepath.Abs would otherwise use the process working
// directory, so "inside.txt" could be rejected or transferred from the wrong
// place.
func (c *codingSubAgentCallbacks) bindCodingSSHLocalPath(args map[string]interface{}) {
	if c == nil || args == nil {
		return
	}
	switch classifySSHToolAction(sshStringArg(args, "action")) {
	case sshToolActionUpload, sshToolActionDownload:
	default:
		return
	}
	raw := expandCodingSSHHomePath(strings.TrimSpace(sshStringArg(args, "local_path")))
	projectPath := c.projectPath()
	if raw == "" || projectPath == "" {
		return
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(projectPath, raw)
	}
	args["local_path"] = raw
}

// expandCodingSSHHomePath turns "~/file" into the user home path before the
// project scope check. filepath.IsAbs does not treat a tilde as absolute, so
// joining it onto the project would look at the wrong file.
func expandCodingSSHHomePath(path string) string {
	path = strings.TrimSpace(path)
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, `~\`) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

func (c *codingSubAgentCallbacks) requireCodingSSHLocalPath(path string) codingScopeReply {
	path = strings.TrimSpace(path)
	if path == "" {
		return codingScopeReply{}
	}
	return c.decideProjectScope(path, "ssh", func(err error) string {
		return fmt.Sprintf("无法确认 ssh 本地路径是否位于项目目录内：%s", err.Error())
	})
}

// guardCodingRemoteShellCommand is the high-risk half of the local bash
// guard. Windows syntax checks and local shell-mutation bans do not apply:
// mkdir, ls -la, cp, and redirection are normal on the remote host.
func (c *codingSubAgentCallbacks) guardCodingRemoteShellCommand(command string) string {
	if c == nil {
		return "coding subagent is unavailable"
	}
	// A nested ssh hop through the managed session has the same problem as a
	// local one: it escapes the builtin tool's credentials and lifecycle.
	if rejection, rejected := tool.RejectRawSSHCommand(command); rejected {
		return rejection
	}
	c.refreshTaskCommandAllowance()
	msg := rejectDisallowedRemoteCodingCommand(command)
	if msg == "" {
		return ""
	}
	if c.subagent != nil && c.subagent.scopeApproval != nil {
		msg = c.subagent.scopeApproval.checkHighRisk("ssh", command, c.projectPath(), "", msg)
	}
	return msg
}

func rejectDisallowedRemoteCodingCommand(command string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" || !remoteCodingCommandIsHighRisk(normalized) {
		return ""
	}
	return fmt.Sprintf("拒绝执行高风险命令：%s。远程 SSH 不允许自动执行 Git 工作区改写、递归删除或 find 写入；请改用更小范围的操作，或等用户确认。", command)
}

// remoteCodingCommandIsHighRisk applies the remote high-risk detectors to the
// whole command, to each shell segment, and again after privilege or wrapper
// prefixes. "sudo rm", "bash -lc", "/bin/rm", and "command rm" are not visible
// to a detector that only looks at the first token.
func remoteCodingCommandIsHighRisk(normalized string) bool {
	normalized = codingRemoteBasenameExecutables(normalized)
	if codingRemoteShellPatternIsHighRisk(normalized) {
		return true
	}
	for _, segment := range shellCommandSegments(normalized) {
		joined := strings.Join(segment, " ")
		if joined != "" && joined != normalized && codingRemoteShellPatternIsHighRisk(joined) {
			return true
		}
		peeled := peelRemoteCodingCommandPrefix(segment)
		peeledText := strings.Join(peeled, " ")
		if peeledText == "" || peeledText == joined {
			continue
		}
		if remoteCodingCommandIsHighRisk(peeledText) {
			return true
		}
	}
	return false
}

func codingRemoteBasenameExecutables(normalized string) string {
	fields := shellCommandFields(normalized)
	changed := false
	for i, field := range fields {
		token := normalizeShellCommandToken(field)
		if !strings.Contains(token, "/") && !strings.Contains(token, "\\") {
			continue
		}
		base := commandNameBase(token)
		if base == "" || base == field {
			continue
		}
		fields[i] = base
		changed = true
	}
	if !changed {
		return normalized
	}
	return strings.Join(fields, " ")
}

func peelRemoteCodingCommandPrefix(segment []string) []string {
	segment = stripOperationalExecEval(stripOperationalPrivilegePrefix(segment))
	if len(segment) == 0 {
		return segment
	}
	switch commandNameBase(segment[0]) {
	case "command", "builtin", "busybox":
		segment = segment[1:]
		for len(segment) > 0 && strings.HasPrefix(segment[0], "-") {
			if segment[0] == "--" {
				return segment[1:]
			}
			segment = segment[1:]
		}
	}
	return segment
}

func codingRemoteShellPatternIsHighRisk(normalized string) bool {
	return hasOpaqueShellWrapperCommand(normalized) ||
		hasDisallowedGitCommand(normalized) ||
		hasDisallowedRecursiveDeleteCommand(normalized) ||
		hasFindWritePrimary(normalized)
}

func sshStringArg(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	value, _ := args[key].(string)
	return value
}

func codingSSHResultLooksFailed(result string) bool {
	text := strings.TrimSpace(result)
	if text == "" {
		return true
	}
	// A recovered session prefixes the real outcome. Classify the outcome.
	text = strings.TrimSpace(strings.TrimPrefix(text, "连接已断开并自动重连\n"))
	if codingSSHBackgroundTaskFailed(text) {
		return true
	}
	lower := strings.ToLower(text)
	for _, prefix := range codingSSHFailurePrefixes {
		if strings.HasPrefix(text, prefix) || strings.HasPrefix(lower, strings.ToLower(prefix)) {
			return true
		}
	}
	return strings.HasPrefix(text, "SSH 会话 ") && strings.Contains(text, "无响应")
}

// codingSSHBackgroundTaskFailed reports a finished background task whose
// remote command failed. A completed task and a still-running check stay
// successful so the agent can keep polling.
func codingSSHBackgroundTaskFailed(text string) bool {
	if strings.HasPrefix(text, "[failed] task ") || strings.HasPrefix(text, "[killed] task ") {
		return true
	}
	const marker = "wait_task reached terminal status "
	if !strings.HasPrefix(text, marker) {
		return false
	}
	rest := strings.TrimPrefix(text, marker)
	if len(rest) < 2 || rest[0] != '"' {
		return false
	}
	end := strings.IndexByte(rest[1:], '"')
	if end < 0 {
		return false
	}
	switch normalizeRuntimeTaskStatus(rest[1 : 1+end]) {
	case runtimeTaskStatusFailed, runtimeTaskStatusKilled:
		return true
	default:
		return false
	}
}

var codingSSHFailurePrefixes = []string{
	"错误",
	"未知 SSH",
	"SSH 连接失败",
	"SSH 会话已断开",
	"SSH 会话不存在",
	"发送命令失败",
	"提交后台任务失败",
	"终止任务失败",
	"上传失败",
	"下载失败",
	"ssh failed",
	"check_task failed",
	"wait_task failed",
	"wait_task timed out",
	"error:",
	"无法获取 sudo",
	"执行 sudo -v 失败",
	"未检测到 sudo",
	"写入密码失败",
	"sudo 密码验证失败",
	"刷新 sudo token 失败",
}

// buildCodingGoalToolDefinition exposes persistent /goal lifecycle actions to
// the pure coding workbench so continuation turns can complete/fail/get status.
func buildCodingGoalToolDefinition() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name": "goal",
			"description": "Manage the persistent long-running goal for this coding workbench " +
				"(action: create/plan/step/complete/fail/get). The first continuation calls plan; " +
				"each later turn calls step for the current index. Use complete only when every step " +
				"is done and the summary covers the acceptance criteria. Use fail when the work cannot " +
				"continue at all. plan also revises a running goal: an acceptance criterion that is " +
				"structurally impossible as written (the literal command cannot pass in this project) " +
				"is restated as an executable equivalent with the same intent -- resubmit the whole plan " +
				"with the other criteria and steps intact -- instead of failing a deliverable that is " +
				"done and equivalently verified.",
			"parameters": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"action": map[string]interface{}{
						"type":        "string",
						"enum":        []string{"create", "plan", "step", "complete", "fail", "get"},
						"description": "Required discriminator. Planning turn: plan. Execution turn: step, then complete or fail.",
					},
					"objective":     map[string]interface{}{"type": "string", "description": "Goal description (create)"},
					"understanding": map[string]interface{}{"type": "string", "description": "Task restatement (plan)"},
					"steps": map[string]interface{}{
						"type":        "array",
						"description": "Ordered steps (plan). Every item needs title.",
						"items": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"title":  map[string]interface{}{"type": "string", "description": "Short step name"},
								"detail": map[string]interface{}{"type": "string", "description": "What this step delivers"},
							},
							"required": []string{"title"},
						},
					},
					"acceptance_criteria": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Verifiable completion conditions (plan)"},
					"verification_plan": map[string]interface{}{
						"type":        "array",
						"description": "Optional host-run verification commands (plan, max 8 checks). One entry per acceptance criterion that can be checked by running something. The host runs the command itself and reads the exit code.",
						"items": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"criterion": map[string]interface{}{"type": "string", "description": "The acceptance criterion this command verifies. Must match one acceptance_criteria entry exactly."},
								"command":   map[string]interface{}{"type": "string", "description": "A non-destructive measurement command (max 400 runes) the host runs itself in the project directory, with no user present: no ssh/scp/sftp/rsync, no database clients (mysql/psql/sqlcmd), no browser automation or broad browser process kills, no recursive deletes or shell file writes (cp/mv/touch/mkdir/redirection), and no bash-only syntax on Windows. A command the host refuses voids the whole plan."},
							},
							"required": []string{"criterion", "command"},
						},
					},
					"index":        map[string]interface{}{"type": "integer", "description": "Host goal step number for this turn (本轮只能提交步骤 N). Not a todo_write item number. Omit it to use the current step."},
					"status":       map[string]interface{}{"type": "string", "enum": []string{"progress", "done", "failed"}, "description": "progress keeps this step current; done closes it; failed ends the goal. Omit it and the report stays progress."},
					"result":       map[string]interface{}{"type": "string", "description": "Step result (step)"},
					"summary":      map[string]interface{}{"type": "string", "description": "Completion summary that quotes each acceptance criterion (complete)"},
					"reason":       map[string]interface{}{"type": "string", "description": "Failure reason (fail)"},
					"token_budget": map[string]interface{}{"type": "integer", "description": "Optional token budget (create)"},
					"max_turns":    map[string]interface{}{"type": "integer", "description": "Optional max continuation turns (create)"},
					"project_path": map[string]interface{}{"type": "string", "description": "Optional project path metadata (create)"},
				},
				"required": []string{"action"},
			},
		},
	}
}

// buildCodingToolDefinitionsFallback provides minimal inline definitions
// for testing or when the registry is unavailable.
func buildCodingToolDefinitionsFallback() []map[string]interface{} {
	codingSubAgentFallbackToolsOnce.Do(func() {
		codingSubAgentFallbackTools = buildCodingToolDefinitionsFallbackUncached()
	})
	return cloneCodingSubAgentToolDefinitions(codingSubAgentFallbackTools)
}

func buildCodingToolDefinitionsFallbackUncached() []map[string]interface{} {
	core := agent.NewCoreToolRegistry()
	agent.RegisterCoreTools(core, agent.CoreToolDeps{})
	byName := make(map[string]map[string]interface{})
	for _, t := range core.BuildDefinitions() {
		fn, ok := t["function"].(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := fn["name"].(string)
		if codingSubAgentToolNames[name] {
			byName[name] = t
		}
	}

	for _, t := range codingSubAgentExtraToolDefinitions() {
		fn, ok := t["function"].(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := fn["name"].(string)
		if codingSubAgentToolNames[name] {
			byName[name] = t
		}
	}

	tools := make([]map[string]interface{}, 0, len(codingSubAgentToolOrder))
	for _, name := range codingSubAgentToolOrder {
		if t, ok := byName[name]; ok {
			tools = append(tools, compactCodingSubAgentToolDefinition(t))
		}
	}
	return tools
}

func compactCodingSubAgentToolDefinition(tool map[string]interface{}) map[string]interface{} {
	fn, ok := tool["function"].(map[string]interface{})
	if !ok {
		return tool
	}
	toolName, _ := fn["name"].(string)
	params, ok := fn["parameters"].(map[string]interface{})
	if !ok {
		return tool
	}
	props, ok := params["properties"].(map[string]interface{})
	if !ok {
		return tool
	}
	compactProps := make(map[string]interface{}, len(props))
	for name, raw := range props {
		switch prop := raw.(type) {
		case map[string]interface{}:
			copyProp := make(map[string]interface{}, len(prop))
			for key, value := range prop {
				if key == "description" && !keepCodingSubAgentToolPropertyDescription(toolName, name) {
					continue
				}
				copyProp[key] = value
			}
			compactProps[name] = copyProp
		case map[string]string:
			copyProp := make(map[string]string, len(prop))
			for key, value := range prop {
				if key == "description" && !keepCodingSubAgentToolPropertyDescription(toolName, name) {
					continue
				}
				copyProp[key] = value
			}
			compactProps[name] = copyProp
		default:
			compactProps[name] = raw
		}
	}
	compactParams := make(map[string]interface{}, len(params))
	for key, value := range params {
		if key == "properties" {
			compactParams[key] = compactProps
			continue
		}
		compactParams[key] = value
	}
	compactFn := make(map[string]interface{}, len(fn))
	for key, value := range fn {
		if key == "parameters" {
			compactFn[key] = compactParams
			continue
		}
		compactFn[key] = value
	}
	applyCodingSubAgentToolHints(compactFn)
	compactTool := make(map[string]interface{}, len(tool))
	for key, value := range tool {
		if key == "function" {
			compactTool[key] = compactFn
			continue
		}
		compactTool[key] = value
	}
	return compactTool
}

func applyCodingSubAgentToolHints(fn map[string]interface{}) {
	name, _ := fn["name"].(string)
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	switch name {
	case "bash":
		appendCodingSubAgentToolDescription(fn, "Coding SubAgent bash is for read-only diagnostics and verification commands (test/build/lint/typecheck). Do not use bash to edit files, create/delete/move files, rewrite Git state, stage/commit/apply patches, or hide verifier failures with pipes/redirection/extra shell commands; use read_file/edit_file/edit_lines/write_file/git_diff instead. Bash output is not a source read and does not unlock edit_file. Survey an indexed file with code_navigation or read_file. Read a line window with read_file start_line. Read one symbol with code_navigation operation node.")
	case "read_file":
		appendCodingSubAgentToolDescription(fn, "When codegraph has indexed the file and this call does not pass start_line or offset, the result is that file's symbol map, not the body. lines only caps a survey. Pass start_line or offset to read that window from disk; the window does not unlock edit_file. Call code_navigation with operation node for one symbol. A file codegraph does not index, or indexes with no symbols, is read directly.")
		ensureCodingSubAgentToolIntegerProp(props, "lines", "Max lines to read (optional, default 200, maximum 2000). Also accepts limit/num_lines/line_count.")
		ensureCodingSubAgentToolIntegerProp(props, "start_line", "Starting line number, 1-based (optional). Also accepts start/startLine. For a .pptx this is the 1-based slide where a 3-slide visual check starts.")
		ensureCodingSubAgentToolIntegerProp(props, "offset", "Read the last N lines of the file. Use this after adaptive output says earlier content was skipped or when inspecting logs/tails.")
	case "write_file":
		setCodingSubAgentToolPropDescription(props, "content", "File content. No length limit; you can write complete scripts or documents in a single call. For very large files (>6000 chars), consider splitting into overwrite + append chunks.")
		// Do NOT set maxLength for write_file — it causes models to avoid calling the tool for long content.
		setCodingSubAgentToolPropDescription(props, "mode", "Write mode: overwrite for first chunk, append for later chunks.")
	case "edit_file":
		// Do NOT set maxLength. A schema cap makes models refuse a complete
		// edit and split or switch tools, while the executor applies any
		// parsed replacement. Truncated JSON is recovered at the stream
		// layer. Clear a cap copied from the core registry.
		setCodingSubAgentToolPropDescription(props, "old_string", "Exact passage to replace, including indentation. CR, LF, and CRLF match as the same line break; the file's newline convention is preserved. No length limit.")
		clearCodingSubAgentToolPropMaxLength(props, "old_string")
		setCodingSubAgentToolPropDescription(props, "new_string", "Replacement text. No length limit; pass the complete replacement in one call.")
		clearCodingSubAgentToolPropMaxLength(props, "new_string")
	case "edit_lines":
		setCodingSubAgentToolPropDescription(props, "content", "New content for replace/insert. No length limit.")
		clearCodingSubAgentToolPropMaxLength(props, "content")
	case "ocr_recognize":
		fn["description"] = "Recognize text in an image with the built-in local PP-OCRv6 engine (offline). Use it for screenshots, diagnostic images, scanned image pages, or mode=formula for one printed formula image; do not install or invoke Python OCR. Provide image_path (project-relative accepted) or image_base64. A scanned PDF requires output_path in a writable turn and is processed in batches; continue at the start_page named in each result. Use output_path only for large/PDF transcripts."
	}
}

func appendCodingSubAgentToolDescription(fn map[string]interface{}, hint string) {
	if fn == nil || strings.TrimSpace(hint) == "" {
		return
	}
	desc, _ := fn["description"].(string)
	desc = strings.TrimSpace(desc)
	if strings.Contains(desc, hint) {
		return
	}
	if desc == "" {
		fn["description"] = hint
		return
	}
	fn["description"] = desc + " " + hint
}
func ensureCodingSubAgentToolIntegerProp(props map[string]interface{}, propName, desc string) {
	if props == nil {
		return
	}
	if _, ok := props[propName]; ok {
		setCodingSubAgentToolPropDescription(props, propName, desc)
		return
	}
	props[propName] = map[string]string{"type": "integer", "description": desc}
}

func setCodingSubAgentToolPropDescription(props map[string]interface{}, propName, desc string) {
	if props == nil {
		return
	}
	switch prop := props[propName].(type) {
	case map[string]interface{}:
		prop["description"] = desc
	case map[string]string:
		prop["description"] = desc
	}
}

func clearCodingSubAgentToolPropMaxLength(props map[string]interface{}, propName string) {
	if props == nil {
		return
	}
	prop, ok := props[propName].(map[string]interface{})
	if !ok {
		return
	}
	delete(prop, "maxLength")
}

func keepCodingSubAgentToolPropertyDescription(toolName, propName string) bool {
	switch toolName {
	case "bash":
		return propName == "expect_nonzero"
	case "write_file":
		return propName == "content" || propName == "mode"
	case "edit_file":
		return propName == "old_string" || propName == "new_string"
	case "edit_lines":
		return propName == "content"
	}
	return false
}

func codingSubAgentExtraToolDefinitions() []map[string]interface{} {
	return []map[string]interface{}{
		buildToolDef("edit_lines", "按行号精确编辑文件（替换/插入/删除指定行）",
			map[string]interface{}{
				"path":       map[string]string{"type": "string", "description": "文件路径"},
				"operation":  map[string]string{"type": "string", "description": "操作: replace/insert/delete"},
				"start_line": map[string]string{"type": "integer", "description": "起始行号（1-indexed，insert 时 0=文件开头）"},
				"end_line":   map[string]string{"type": "integer", "description": "结束行号（replace/delete 时必填）"},
				"content":    map[string]string{"type": "string", "description": "新内容（replace/insert 时必填）"},
			}, []string{"path", "operation", "start_line"}),
		buildToolDef("git_diff", "查看当前 Git 工作区 diff，用于完成前自检改动范围。只读，不会修改文件。",
			map[string]interface{}{
				"path":   map[string]string{"type": "string", "description": "Git 仓库路径（可选，默认项目路径）"},
				"staged": map[string]string{"type": "boolean", "description": "是否查看已暂存 diff（可选）"},
			}, nil),
		buildToolDef("ocr_recognize", "Recognize text in an image with the built-in local PP-OCRv6 engine (fully offline). Use this for screenshots, diagnostic images, scanned image pages, or mode=formula for one printed formula image. Do not install or invoke Python OCR packages. Relative image_path/output_path resolve inside the coding project; output_path is only for large/PDF transcripts on writable turns.",
			map[string]interface{}{
				"image_path":   map[string]string{"type": "string", "description": "Local PNG/JPEG image, or a scanned PDF when output_path is available"},
				"image_base64": map[string]string{"type": "string", "description": "Base64-encoded PNG/JPEG image (data-URI allowed)"},
				"output_path":  map[string]string{"type": "string", "description": "Optional text output path for large or PDF recognition results"},
				"start_page":   map[string]string{"type": "integer", "description": "1-based PDF page to start from"},
				"mode":         map[string]string{"type": "string", "description": "text (default) or formula"},
			}, nil),
	}
}

func buildToolDef(name, desc string, props map[string]interface{}, required []string) map[string]interface{} {
	return agent.ToolDef(name, desc, props, required)
}

// ---------------------------------------------------------------------------
// Convenience: run a task through the SubAgent from the orchestrator.
// ---------------------------------------------------------------------------

// RunTaskWithSubAgent creates a SubAgent and executes a single task.
// This is the entry point called by the main agent loop when the orchestrator
// delegates a task to the SubAgent instead of the external coding tool.
func RunTaskWithSubAgent(
	handler *IMMessageHandler,
	cfg corelib.MaclawLLMConfig,
	httpClient *http.Client,
	task *TaskItem,
	projectPath, reqCtx, designCtx string,
	prevOutputs []string,
	loopCtx *LoopContext,
	onToken func(string),
	onProgress func(string),
) *CodingSubAgentResult {
	// Every production GUI coding turn enters the ledger with an explicit
	// writer/read-only posture. Historically this call passed nil options,
	// which normalized to ReadOnly=false + WriteSet.Unknown=true and allowed a
	// mutating SubAgent to run without the final workspace gate. Derive the
	// bounded declaration from the task plan before creating the executor.
	return runTaskWithSubAgentRuntimeOptions(handler, cfg, httpClient, task, projectPath, reqCtx, designCtx, prevOutputs, loopCtx, onToken, onProgress, defaultGUICodingRuntimeOptions(task, projectPath))
}

// defaultGUICodingRuntimeOptions is the production admission policy for a GUI
// turn. Inquiry turns and goal plan turns are read-only. A goal execute step
// still declares a write scope, and its completion is the saved goal call, so
// it does not require a workspace diff. Other implementation turns declare
// the plan's files, or the project root when the file list is empty, and
// require a successful before/after workspace probe. Disjoint file claims can
// run beside each other. An overlapping claim, including the project root,
// waits. A later task with a private worktree sets DeferredWorktree.
// Isolated worktree execution is a separate options path.
func defaultGUICodingRuntimeOptions(task *TaskItem, projectPath string) *guiCodingRuntimeOptions {
	options := &guiCodingRuntimeOptions{}
	// Inquiry and a goal plan turn do not write the workspace. A plan turn
	// used to be admitted as a gated writer, so git status of the working
	// directory ran before the model and a failure skipped the turn. The
	// coding panel then stayed on the truncated phase contract.
	if codingTaskLooksInquiry(task) || codingTaskIsReadOnlyKind(task) || taskIsGoalPlanPhase(task, "") {
		options.ReadOnly = true
		return options
	}
	// The quality path skips file audits on a goal continuation because the
	// host phase is complete when the goal call is saved. A confirmation step
	// that changes nothing is a passed turn. Requiring a workspace diff here
	// records final_workspace_unchanged and then fails the goal.
	options.RequireFinalWorkspaceGate = !taskCarriesGoalContinuation(task, "")
	if task != nil {
		options.DeclaredWrites = append(options.DeclaredWrites, task.Files...)
		options.DeclaredWrites = append(options.DeclaredWrites, task.ActualFiles...)
		options.DeclaredWrites = append(options.DeclaredWrites, task.ActualCreatedFiles...)
	}
	options.DeclaredWrites = normalizeGUICodingDeclaredWrites(projectPath, options.DeclaredWrites)
	if len(options.DeclaredWrites) == 0 {
		if root := guiCodingProjectRootDirectoryClaim(projectPath); root != "" {
			options.DeclaredWrites = []string{root}
		}
	}
	return options
}

// normalizeGUICodingDeclaredWrites turns untrusted planner/task file entries
// into valid local codingruntime write claims. Planner output can legitimately
// mention the project root without a trailing separator (e.g. "." or the
// project directory itself), glob patterns (e.g. "pkg/*.go"), or read-only
// reference paths outside the workspace. Without normalization, PolicyDigest
// fails closed before the executor even starts.
func normalizeGUICodingDeclaredWrites(projectPath string, rawPaths []string) []string {
	cleaned := uniqueSortedSubAgentStrings(rawPaths)
	if len(cleaned) == 0 {
		return nil
	}
	trimmedProject := strings.TrimSpace(projectPath)
	if trimmedProject == "" || filepath.Clean(trimmedProject) == "." {
		return cleaned
	}
	rootClaim := guiCodingProjectRootDirectoryClaim(trimmedProject)
	scope := codingruntime.WriteScope{Mode: "local", ProjectRef: trimmedProject}
	out := make([]string, 0, len(cleaned))
	for _, raw := range cleaned {
		if claim := normalizeGUICodingDeclaredWriteClaim(scope, rootClaim, raw); claim != "" {
			out = append(out, claim)
		}
	}
	return uniqueSortedSubAgentStrings(out)
}

func normalizeGUICodingDeclaredWriteClaim(scope codingruntime.WriteScope, rootClaim, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// Shell expansion cannot be resolved safely into a static claim.
	if strings.HasPrefix(raw, "~") || strings.Contains(raw, "${") || strings.Contains(raw, "$(") {
		return ""
	}
	// Wildcards (e.g. "pkg/*.go", "internal/**/*.go", "*.go") widen to their
	// enclosing directory inside the project, or to the project root when the
	// wildcard is at the top level.
	if idx := strings.IndexAny(raw, "*?[]"); idx >= 0 {
		prefix := raw[:idx]
		sep := strings.LastIndexAny(prefix, `/\`)
		if sep < 0 {
			return rootClaim
		}
		dirPrefix := prefix[:sep+1]
		if set, err := codingruntime.NormalizeWriteSet(scope, []string{dirPrefix}); err == nil {
			if len(set.Claims) == 1 && set.Claims[0].Directory && set.Claims[0].Path == "." && rootClaim != "" {
				return rootClaim
			}
			return dirPrefix
		}
		return ""
	}
	if _, err := codingruntime.NormalizeWriteSet(scope, []string{raw}); err == nil {
		return raw
	}
	// A bare project-root reference (e.g. "." or the project root path without
	// a trailing separator) fails NormalizeWriteSet as "cannot claim project
	// root as a file". Promote it to the explicit root directory claim.
	if !strings.HasSuffix(raw, "/") && !strings.HasSuffix(raw, `\`) {
		withSep := raw + string(filepath.Separator)
		if set, err := codingruntime.NormalizeWriteSet(scope, []string{withSep}); err == nil {
			if len(set.Claims) == 1 && set.Claims[0].Directory && set.Claims[0].Path == "." && rootClaim != "" {
				return rootClaim
			}
			return withSep
		}
	}
	return ""
}

func guiCodingProjectRootDirectoryClaim(projectPath string) string {
	root := strings.TrimSpace(projectPath)
	if root == "" {
		return ""
	}
	root = filepath.Clean(root)
	if root == "." || root == string(filepath.Separator) {
		return ""
	}
	if !filepath.IsAbs(root) {
		// Claims are relative to the frozen project scope. A relative project
		// path such as `repo` must not be repeated as a claim (`repo/`), which
		// would normalize as a sibling path instead of the scope root.
		return "." + string(filepath.Separator)
	}
	if strings.HasSuffix(root, string(filepath.Separator)) {
		return root
	}
	return root + string(filepath.Separator)
}

// runTaskWithSubAgentRuntimeOptions is the internal implementation boundary
// for isolated worktree execution. Public callers retain the existing API;
// the workbench can supply a final merge gate that is evaluated before the
// shared runtime records a successful Attempt.
func runTaskWithSubAgentRuntimeOptions(
	handler *IMMessageHandler,
	cfg corelib.MaclawLLMConfig,
	httpClient *http.Client,
	task *TaskItem,
	projectPath, reqCtx, designCtx string,
	prevOutputs []string,
	loopCtx *LoopContext,
	onToken func(string),
	onProgress func(string),
	runtimeOptions *guiCodingRuntimeOptions,
) *CodingSubAgentResult {
	// Keep the internal boundary fail-closed even if a future GUI caller omits
	// options. The public production wrapper already supplies this snapshot,
	// but normalizing nil here prevents a newly added ingress from recreating
	// the historical unknown-write-set path by accident.
	if runtimeOptions == nil {
		runtimeOptions = defaultGUICodingRuntimeOptions(task, projectPath)
	}
	runtimeOptionsCopy := *runtimeOptions
	runtimeOptions = &runtimeOptionsCopy
	// OpenHuman-inspired + sticky RoutePref (auto/primary/reasoning/vision).
	userID := ""
	if loopCtx != nil {
		userID = loopCtx.UserID
	}
	hasImages := loopCtx != nil && hasCodingImageAttachment(loopCtx.CodingAttachments)
	if handler != nil {
		cfg = handler.applyCodingRoutePreference(userID, cfg, hasImages)
	}
	// Kind contract routing: an explore/review step is a host-dispatched
	// read-only child on the review slot (clean context). If the review pair
	// is unusable the coding model fallback is marked, never silent.
	taskKind := codingTaskKind(task)
	reviewSlotChild := taskKind == v2.TaskKindExplore || taskKind == v2.TaskKindReview
	reviewRole := codingRoleExplorer
	if taskKind == v2.TaskKindReview {
		reviewRole = codingRoleReviewer
	}
	if reviewSlotChild {
		runtimeOptions.ReadOnly = true
		runtimeOptions.DeclaredWrites = nil
		runtimeOptions.RequireFinalWorkspaceGate = false
	}
	sa := NewCodingSubAgent(handler, cfg, httpClient, projectPath, loopCtx)
	if reviewSlotChild {
		reviewLocked := false
		if handler != nil {
			if routed, locked := codingNestedChildLLMConfigFrom(handler, userID, cfg, reviewRole); locked {
				cfg, reviewLocked = routed, true
				sa.cfg = cfg
				sa.roleBase = cfg
			}
		}
		sa.role = reviewRole
		sa.nestDepth = 1
		sa.reviewModelLocked = reviewLocked
		if handler != nil {
			logRole := codingModelRoleCoding
			if reviewLocked {
				logRole = codingModelRoleReview
			}
			layer := handler.codingRoleLayer(userID, logRole)
			sameModel := !handler.codingRolesDistinct(userID)
			taskLabel := "-"
			if task != nil && taskDisplayNumber(task) > 0 {
				taskLabel = fmt.Sprintf("T%d", taskDisplayNumber(task))
			}
			if reviewLocked {
				log.Printf("[coding-role] task=%s kind=%s role=%s layer=%s model=%s same_model=%t source=host_dispatch result=ok",
					taskLabel, taskKind, logRole, layer, strings.TrimSpace(cfg.Model), sameModel)
			} else {
				log.Printf("[coding-role] task=%s kind=%s role=%s layer=%s model=%s same_model=%t fallback_from=%q fallback_to=%q source=host_dispatch result=fallback",
					taskLabel, taskKind, logRole, layer, strings.TrimSpace(cfg.Model), sameModel, "review", "coding")
			}
		}
	}
	applyCodingChildResultReview(sa, runtimeOptions.ParentContinuationAttemptID)
	if taskCarriesGoalContinuation(task, reqCtx) {
		sa.exposeGoalTool = true
	}
	// Production desktop R1 ingress: only the Wails host can mint the opaque
	// request token. The agent receives a verified relation handle, never an
	// identity assembled from LoopContext/UserID/project path. Root-step
	// resolution additionally honors the single-use continuation token chained
	// from the previous step's bind, so every root step of a multi-step plan
	// inside one request enters R1 on the same semantic root.
	verifiedBound := false
	writableSurface := codingTaskRequiresWritableSurface(task, reqCtx)
	if handler != nil && handler.app != nil && loopCtx != nil {
		// The turn token is minted before the workflow knows whether this step
		// will run in the primary checkout, an exclusive copy, or an isolated
		// worktree. This host dispatch boundary is the first point where that
		// execution surface is final and materialized. Binding that exact surface
		// and consuming the single-use relation are one issuer-critical section;
		// a missing/blocked surface never consumes the chain and fails closed below.
		if service, subject, handle, workspace, ok := handler.app.nextDesktopCodingRootStepRelationForExecution(loopCtx.CodingTaskIngressToken, loopCtx.UserID, projectPath, writableSurface); ok {
			sa.setVerifiedCodingTaskRelation(service, subject, handle)
			sa.staticWorkspaceBinding = workspace
			verifiedBound = true
		}
	}
	// Pre-dispatch capability gate. An implementation/operational step on the
	// uncorrelated read-only surface cannot produce files or command results
	// by construction; running the model loop anyway burns a full turn of
	// tokens and then fails. Fail fast here with an actionable host-side
	// diagnostic instead. Inquiry steps are read-only by design and pass.
	if !verifiedBound && !sa.horizonPosture && writableSurface && loopCtx != nil && isDesktopCodingOwner(loopCtx.UserID) {
		taskTitle := ""
		if task != nil {
			taskTitle = task.Title
		}
		// Distinguish "this turn never got a credential" from "it got one but
		// the relation could not be bound": the first is a host-turn coverage
		// bug, the second is a relation/chain/lease failure. Both used to look
		// identical in a diagnostics bundle.
		ingress := "none"
		if strings.TrimSpace(loopCtx.CodingTaskIngressToken) != "" {
			ingress = "unbound"
		}
		log.Printf("[coding-subagent] pre-dispatch gate: implementation step without verified desktop relation user=%s platform=%q ingress=%s request_id=%q project=%s task=%q",
			loopCtx.UserID, loopCtx.Platform, ingress, loopCtx.Runtime.RequestID, projectPath, truncateRunesV2(taskTitle, 80))
		return failedCodingSubAgentStartResult(desktopCodingVerifiedSurfaceUnavailableDiagnostic)
	}
	sa.SetCallbacks(wrapCodingAgentReasoningToken(onToken), onProgress)
	if loopCtx != nil && len(loopCtx.CodingAttachments) > 0 {
		// Only the first root step of a turn should consume attachments (avoid
		// re-sending images on every multi-step plan task). Caller clears after turn.
		sa.SetAttachments(loopCtx.CodingAttachments)
	}
	// Create-task pure coding: full workbench posture
	// (broader skill/MCP, workspace probe) aligned with Claude Code / Codex intent.
	sa.SetFullEnvironment(true)

	// Wire interactive scope approval: when the SubAgent tries to access paths
	// outside projectPath, pause and ask the user instead of hard-rejecting.
	// The approval callback uses onProgress to send the prompt and blocks on
	// loopCtx's approval channel.
	// Input-box "完全控制" (full) → skip all path and high-risk prompts.
	if handler != nil && handler.app != nil {
		globalFull := handler.app.isSubAgentFullAccessGranted()
		userID := ""
		if loopCtx != nil {
			userID = loopCtx.UserID
		}
		fullAccess := handler.stickyCodingEffectiveFullAccess(userID, globalFull)
		sa.SetScopeApprovalCallback(buildSubAgentScopeApprovalCallback(handler, loopCtx, onProgress), fullAccess)
		// Dual-run observation only (Phase 1, R3): the gate outcome never changes.
		sa.scopeApproval.setDualEvalSnapshot(scopeApprovalDualEvalSnapshotFunc(handler))
		sa.scopeApproval.setAuditCallback(func(req ScopeApprovalRequest, decision ScopeApprovalDecision, source string) {
			// User 以后允许 / 允许该目录 is stored by rememberLocalScopeStickyDecision.
			// This callback only sees already-granted automatic passes, so it
			// must not rewrite the task record on every later command.
			recordScopeApprovalAudit(handler, "", req, decision, source)
		})
		// Trust the user-selected coding workspace + parent (monorepo common case).
		sa.seedFullEnvironmentWorkspaceApprovals()
		// Create-task pure coding: apply session-scoped full-access + prior allow_dir grants.
		// When already fullAccess, sticky overlay is redundant but harmless.
		if loopCtx != nil {
			handler.applyStickyCodingPermissions(loopCtx.UserID, sa)
		}
	}
	// Wire knowledge stores for experience recall and project doc lookup,
	// plus the shared long-term memory store for read-only memory_search.
	if handler != nil && handler.app != nil {
		codingKB := handler.app.ensureCodingKnowledgeStore()
		generalKB := getAutoRecallStoreForApp(handler.app, false)
		sa.SetKnowledgeStores(codingKB, generalKB)
		sa.SetMemoryStore(handler.currentMemoryStore())
	}

	store, closeStore, err := openGUICodingRuntimeStore(handler)
	if err != nil {
		return failedCodingSubAgentStartResult("unable to open coding execution ledger: " + err.Error())
	}
	defer closeStore()
	ctx := context.Background()
	var cancel context.CancelFunc
	if loopCtx != nil {
		ctx, cancel = loopCtx.Context()
		defer cancel()
		runtimeOptions.OnExecutorCancel = loopCtx.Cancel
	}
	ownerID := "gui:local"
	workflowID, phaseID := "", ""
	if loopCtx != nil {
		ownerID = "gui:" + loopCtx.ID
		workflowID = loopCtx.WorkflowID
		phaseID = loopCtx.WorkflowPhaseID
	}
	approvalGate := codingRuntimeApprovalGate(func() string { return sa.prepareTaskScopeApproval(task) })
	if onProgress != nil {
		waitTask := task
		runtimeOptions.AdmissionWait = func(string) {
			emitCodingWriterAdmissionWait(onProgress, waitTask)
		}
	}
	var unregisterRuntimeCancellation func()
	result, _, ledgerErr := runGUICodingTaskWithLedgerWithOptions(ctx, store, ownerID, workflowID, phaseID, projectPath, task.Title+"\n"+task.Description, approvalGate, func(request codingruntime.ExecutionRequest) {
		sa.runtimeStore = store
		sa.writableSurfaceDenied = ""
		attempt := request.Attempt
		sa.runtimeAttempt = &attempt
		// Runtime task/attempt IDs are only resolver keys. Register only the
		// identity supplied by a verified host ingress, then read it back from
		// durable storage. Do not derive identity from loop/user/path/runtime
		// diagnostics: absent registration leaves dynamic capabilities closed.
		if identity, ok := bindVerifiedCodingTaskHandle(sa.verifiedTaskRelationService, sa.verifiedTaskSubject, sa.verifiedTaskHandle, store, request); ok {
			sa.dynamicInvocationIdentity = identity
		}
		// The correlated local boundary exists when the durable identity is
		// complete; writable turns additionally require the host-issued local
		// workspace binding. Read-only turns (explore/review/inquiry/goal-plan)
		// deliberately strip staticWorkspaceBinding at ingress so they never
		// carry writable workspace authority, yet they still run inside the
		// host-verified desktop coding boundary rather than falling back to the
		// S0.5 uncorrelated compatibility surface. Neither identity nor
		// workspace is ever reconstructed from projectPath, task text, or
		// runtime fields.
		sa.correlatedLocalExecution = sa.dynamicInvocationIdentity != nil &&
			sa.dynamicInvocationIdentity.complete() &&
			(!writableSurface || sa.staticWorkspaceBinding.complete())
		// verifiedBound only means a relation handle was issued. The writable
		// surface exists only after that handle is anchored to this attempt
		// and the workspace binding is complete. An implementation turn that
		// misses either one used to enter the read-only compatibility loop,
		// investigate for the whole turn, and then fail for writing nothing.
		if diag := sa.refuseUnboundWritableSurface(task, reqCtx); diag != "" {
			sa.writableSurfaceDenied = diag
			userID := ""
			if loopCtx != nil {
				userID = loopCtx.UserID
			}
			taskTitle := ""
			if task != nil {
				taskTitle = task.Title
			}
			log.Printf("[coding-subagent] refusing read-only compatibility loop user=%s project=%s identity=%v workspace=%v task=%q",
				userID, projectPath, sa.dynamicInvocationIdentity != nil && sa.dynamicInvocationIdentity.complete(), sa.staticWorkspaceBinding.complete(), truncateRunesV2(taskTitle, 80))
		}
		// S1-A only: prepare a project-bound, read-only shadow plan whenever the
		// durable semantic identity exists, including when the host workspace
		// binding is absent. The incomplete envelope must become a plan with
		// catalog_incomplete unmet needs; skipping planning entirely made an
		// ingress/binding failure indistinguishable from “shadow not attempted”.
		// It does not render aliases, issue grants, or affect the legacy static
		// belt, and it never reconstructs a binding from projectPath/runtime/task
		// text.
		if sa.writableSurfaceDenied == "" && sa.dynamicInvocationIdentity != nil {
			prepared, planErr := prepareCodingStaticShadowPlanForSubagent(sa, codingTaskRequestKind(task), time.Now().UTC())
			if planErr != nil {
				log.Printf("[coding-static-shadow] plan unavailable reason=catalog_incomplete")
			} else {
				setCodingStaticShadowPlan(sa, prepared)
				log.Printf("[coding-static-shadow] root=%s turn=%s plan=%s selections=%d omitted=%d unmet=%d", sa.dynamicInvocationIdentity.RootTaskID, sa.dynamicInvocationIdentity.TurnID, prepared.Plan.ID, len(prepared.Plan.Selections), len(prepared.Plan.Omitted), len(prepared.Plan.Unmet))
			}
		}
		if loopCtx != nil {
			unregisterRuntimeCancellation = loopCtx.RegisterCancelHookForContext(ctx, func() {
				// The dynamic relay, when a future qualified callback installed
				// one, shares this exact host cancellation boundary. This is a
				// terminal fact, never a replacement identity or transport tuple.
				sa.dynamicLifecycleOwner.close(codingBoundDynamicRequestRuntimeClosed)
				// LoopContext already stops the in-process agent. This second,
				// durable boundary prevents admitted children or a late callback
				// from continuing after the user has cancelled the parent turn.
				_, _ = store.CancelTask(request.Task.TaskID, time.Now().UTC())
				cancelGUIAdmittedChildExecutions(request.Task.TaskID)
				if handler != nil && handler.app != nil && sa.verifiedTaskHandle != nil {
					handler.app.revokeDesktopCodingTaskRelation(loopCtx.UserID)
				}
			})
		}
	}, runtimeOptions, func() *CodingSubAgentResult {
		if loopCtx != nil {
			sa.turnCtx = ctx
		}
		return sa.ExecuteTask(task, reqCtx, designCtx, prevOutputs)
	})
	if unregisterRuntimeCancellation != nil {
		unregisterRuntimeCancellation()
	}
	sa.runtimeStore, sa.runtimeAttempt, sa.dynamicInvocationIdentity = nil, nil, nil
	sa.staticWorkspaceBinding = codingStaticWorkspaceBinding{}
	setCodingStaticShadowPlan(sa, nil)
	sa.correlatedLocalExecution = false
	sa.verifiedTaskRelationService, sa.verifiedTaskHandle = nil, nil
	sa.verifiedTaskSubject = verifiedCodingSubject{}
	if ledgerErr != nil {
		return failedCodingSubAgentStartResult("coding execution ledger failed: " + ledgerErr.Error())
	}
	if result != nil && result.Status == TaskExecWaitingChild {
		result.RuntimeHandoff = true
	}
	knowledgeProjectPath := codingKnowledgeProjectPath(projectPath, runtimeOptions)
	if result != nil && result.Status == TaskExecPassed && handler != nil {
		persistLocalizationExperience(handler.app, sa.codingKB, knowledgeProjectPath, task.Title, result.Localization, result.CommandsRun, result.RuntimeTaskID)
	}
	// One boundary for every local planner: recall feedback and experience
	// extraction must run for workbench steps, delegated tasks, trusted
	// delegates and workflow retries alike.
	finalizeLocalCodingKnowledge(handler, cfg, httpClient, task, result, projectPath, knowledgeProjectPath)
	return result
}
