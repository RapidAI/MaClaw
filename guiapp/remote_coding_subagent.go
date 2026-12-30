package guiapp

// remote_coding_subagent.go implements a RemoteCodingSubAgent that executes
// coding tasks on a remote server via SSH. It mirrors the local CodingSubAgent
// architecture — clean context, minimal tools, independent conversation — but
// all file/shell operations target a remote server.
//
// Tool set (5 SSH-wrapped tools):
//   ssh_read_file   → cat remote file
//   ssh_write_file  → create a remote file; overwrite only when one edit cannot hold the change
//   ssh_edit_file   → python string replace in remote file
//   ssh_bash        → execute command on remote server
//   ssh_list_dir    → ls remote directory
//
// The SubAgent reuses corelib/agent.RunLoop and delegates SSH execution to the
// host IMMessageHandler's existing SSH infrastructure (ensureSSHManager, sshExec).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	pathpkg "path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingagent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// RemoteCodingSubAgent executes coding tasks on a remote server via SSH.
type RemoteCodingSubAgent struct {
	handler    *IMMessageHandler
	cfg        corelib.MaclawLLMConfig
	httpClient *http.Client

	// Remote server context
	sessionID    string            // SSH session ID (already connected)
	workDir      string            // remote working directory
	projectDir   string            // remote project directory (within workDir)
	extraEnv     map[string]string // virtual repository env vars injected into remote shell runs
	commitTaskID string
	// workspaceWasEmptyAtStart is captured before project bootstrap and before
	// the model can create files. It gives remote greenfield tasks the same
	// authoritative context evidence as local coding tasks.
	workspaceWasEmptyAtStart bool

	// Callbacks
	onToken    func(string)
	onProgress func(string)

	// Cancellation
	loopCtx *LoopContext

	// Knowledge stores (optional, nil = gracefully skipped)
	codingKB  *knowledge.CodingKnowledgeStore
	generalKB *knowledge.SQLiteStore
	// memoryStore is the shared long-term memory (memory.db). Read-only via
	// memory_search; the remote surface never exposes save/delete actions.
	memoryStore *corememory.Store

	// highRiskApproval lets the user override remote bash safety guardrails.
	// Nil preserves the default hard-reject behavior.
	highRiskApproval *remoteHighRiskApprovalState
	// commitAsk answers a human-class tool inside the same call. Nil uses the
	// approval dialog. Tests set it so they do not open that dialog.
	commitAsk                commitAskFunc
	highRiskApprovalExplicit bool

	// sourcePreviewEnabled is opt-in because this agent is also used by remote
	// execution paths that are not the user-facing remote coding workflow.
	sourcePreviewEnabled   bool
	sourcePreviewSessionID string

	// nestDepth is 0 for the pure-coding root turn. Nested spawn_coding_agent
	// children increment this; spawn is disabled at codingSubAgentMaxNestDepth.
	nestDepth int
	// exposeGoalTool adds the host goal tool on /goal continuation turns only.
	exposeGoalTool bool
	// permissionOwnerID is the coding-task tab owner used to re-read 以后允许.
	// Nested children do not copy LoopContext, so the owner is stored here.
	permissionOwnerID string
	// role specializes the SSH tool surface for nested agents (explorer/worker/reviewer).
	// Empty means worker (full remote coding surface).
	role codingSubAgentRole

	// readOnlyInquiry narrows the root tool surface for repository questions.
	// It is set per turn so an existing remote coding session can still perform
	// normal implementation work on the next user request.
	readOnlyInquiry bool
	// requestKind is supplied by the workbench before it expands a plan step.
	// It preserves the classification of the user's original short request.
	requestKind codingRequestKind
	// operationalRequest marks a turn that may run commands but must not change
	// project source. Project launch and host command share that tool surface.
	// operationalAcceptance selects the evidence contract the classifier stored.
	// Empty means project launch. The gate does not infer it from task wording.
	operationalRequest    bool
	operationalAcceptance codingOperationalAcceptance
	// maintenance changes presentation only. The underlying SSH tool and safety
	// policies remain the remote-coding engine shared with development tasks.
	maintenance bool

	// runtimeStore/runtimeAttempt are ephemeral parent bindings used only to
	// admit corelib read-only child tasks. They are not persisted or reused.
	runtimeStore   codingruntime.Store
	runtimeAttempt *codingruntime.Attempt
	// runtimeExistingTaskID is set only by an explicit Runtime child-result
	// review. It requests a fresh Attempt of that exact durable task; it is
	// never inferred from a prior chat/session.
	runtimeExistingTaskID              string
	runtimeParentContinuationAttemptID string
	// reviewModelLocked is set when this agent was built on a usable review
	// pair. See CodingSubAgent.reviewModelLocked.
	reviewModelLocked bool
	// executionCtx is set only for a detached admitted child so explicit
	// Runtime cancellation can stop its current model/SSH wait without tying
	// normal parent handoff completion to child cancellation.
	executionCtx context.Context
	// nestedLoopRelease belongs to a fresh, restricted child LoopContext. It
	// never releases or mutates the parent LoopContext.
	nestedLoopRelease func()
	// dynamicLifecycleOwner is populated only by a qualified D1 composition;
	// until then it is inert and remote Coding remains on S0.5. Its state is
	// an atomic relay snapshot (no embedded lock), so struct copies of the
	// agent never copy a mutex value.
	dynamicLifecycleOwner codingDynamicLifecycleOwner

	// See CodingSubAgent.dynamicInvocationIdentity. SSH sessionID identifies a
	// remote transport, not a semantic task/session identity, so it cannot be
	// used to populate this field.
	dynamicInvocationIdentity *trustedCodingInvocationIdentity
	// R1b relation inputs are populated only by an authenticated host ingress.
	// SSH/session transport values must never fill them.
	verifiedTaskRelationService *codingTaskRelationService
	verifiedTaskSubject         verifiedCodingSubject
	verifiedTaskHandle          *verifiedCodingTaskHandle

	// correlatedRemoteExecution records that this callback runs inside the
	// host-verified remote coding runtime boundary.  Unlike the transport
	// session ID, the runtime-bound semantic identity is trusted task
	// lineage.  It allows the normal remote coding tool surface to be rendered;
	// effectful calls still require the per-request surface epoch and provider
	// response ID at dispatch time.
	correlatedRemoteExecution bool
}

// ExecuteReadOnlyChild implements the shared corelib child executor contract
// for a live, already-verified SSH session. The role-level tool filter is the
// final authority: write/edit tools stay excluded for children, explorer has
// no shell at all, and reviewer ssh_bash passes only through the read-only
// whitelist gate (codingagent.reviewerShellInvocationAllowed, review P2-1).
func (r *RemoteCodingSubAgent) ExecuteReadOnlyChild(ctx context.Context, request codingruntime.ExecutionRequest) codingruntime.ChildTaskResult {
	if r == nil || (r.role != codingRoleExplorer && r.role != codingRoleReviewer) {
		return codingReadOnlyChildRefusal(codingruntime.TaskFailed, "role")
	}
	if !request.Attempt.Policy.ReadOnly || (ctx != nil && ctx.Err() != nil) {
		reason := "policy"
		if request.Attempt.Policy.ReadOnly {
			reason = "cancelled"
		}
		return codingReadOnlyChildRefusal(codingruntime.TaskCancelled, reason)
	}
	child := *r
	// A child owns an independent lifecycle boundary; it starts inert (fresh
	// owner) so it can never close a sibling's reservation or install into
	// the parent's lifecycle bridge.
	child.dynamicLifecycleOwner = codingDynamicLifecycleOwner{}
	defer child.releaseNestedLoopContext()
	// RunReadOnlyChild owns this fresh Attempt. Retain the bounded runtime
	// binding so SSH calls use the child's cancellation context and the
	// callback can observe a cancellation/lease transition while it is live.
	child.runtimeAttempt = &request.Attempt
	child.executionCtx = ctx
	child.prepareAdmittedReadOnlyChildSemanticState(request)
	// Admitted remote read-only children run inside the same host-verified
	// runtime Attempt boundary as ExecuteTask, so they must not fall back to
	// the S0.5 uncorrelated compatibility surface. Require a populated
	// AttemptID so a zero-value ExecutionRequest stays fail-closed.
	child.correlatedRemoteExecution = strings.TrimSpace(request.Attempt.AttemptID) != ""
	result := child.executeTask(request.Task.RequestedWork, remoteCodingSpawnRolePromptHint(child.role))
	if result == nil {
		return codingReadOnlyChildRefusal(codingruntime.TaskFailed, "no_result")
	}
	status := codingruntime.TaskFailed
	switch strings.ToLower(strings.TrimSpace(result.Status)) {
	case "success", "passed", "completed", "done":
		status = codingruntime.TaskCompleted
	case "cancelled", "canceled":
		status = codingruntime.TaskCancelled
	case "interrupted":
		status = codingruntime.TaskInterrupted
	}
	summary := codingReadOnlyChildHandoffSummary(status, result.Iterations, result.ToolCalls, result.FilesRead, result.Localization, result.hostObservedSymbols)
	// Same contract as the local adapter: the failure reason is the fact the
	// workbench chip and the next parent attempt both need.
	if fact := codingChildErrorFactLine(status, result.Error); fact != "" {
		summary += "\n" + fact
	}
	return codingruntime.ChildTaskResult{TaskID: request.Task.TaskID, AttemptID: request.Attempt.AttemptID, Status: status, Summary: summary, EvidenceDigest: codingRuntimeDigest(summary)}
}

// prepareAdmittedReadOnlyChildSemanticState mirrors the local adapter. SSH is
// transport only; the parent relation is consumed at admission and no parent
// identity/handle remains reachable while the child model runs.
func (r *RemoteCodingSubAgent) prepareAdmittedReadOnlyChildSemanticState(request codingruntime.ExecutionRequest) {
	if r == nil {
		return
	}
	service, subject, handle := r.verifiedTaskRelationService, r.verifiedTaskSubject, r.verifiedTaskHandle
	r.dynamicInvocationIdentity = nil
	r.verifiedTaskRelationService = nil
	r.verifiedTaskSubject = verifiedCodingSubject{}
	r.verifiedTaskHandle = nil
	if service != nil && handle != nil {
		if childHandle, issueErr := service.IssueChildCodingTurn(subject, *handle, time.Now().UTC(), time.Hour); issueErr == nil {
			if identity, ok := bindVerifiedCodingTaskHandle(service, subject, &childHandle, r.runtimeStore, request); ok {
				r.dynamicInvocationIdentity = identity
			}
		}
	}
}

var remoteSourcePreviewSessionSeq atomic.Uint64

// RemoteCodingSubAgentResult is the outcome of a remote task execution.
type RemoteCodingSubAgentResult struct {
	Status  string // "success", "failed", "cancelled"
	Summary string
	Error   string
	// RuntimeTaskID is the opaque durable ledger task reference for this
	// execution. It is used for recovery/projection only, never replay.
	RuntimeTaskID string
	// RuntimeHandoff is true only for an explicit waiting_child parent handoff.
	// It lets the workflow offer a fresh child-result review, not a retry.
	RuntimeHandoff bool
	// Children are internal tasks this attempt admitted. Admission is not completion.
	Children             []v2.ChildTaskView
	Iterations           int
	ToolCalls            int
	InputTokens          int
	OutputTokens         int
	LastPromptTokens     int
	LastCompletionTokens int
	EstCostRMB           float64
	RouteModel           string
	RouteSource          string
	RouteTask            string
	RouteReason          string
	FilesModified        []string
	FilesCreated         []string
	// FilesRead lists paths the host recorded after a successful remote read.
	// The child handoff copies only these paths, never the model summary.
	FilesRead []string
	// hostObservedSymbols maps an opened path to identifier tokens in the
	// source text the host returned for that read. The handoff names a
	// symbol only from this set.
	hostObservedSymbols   map[string]map[string]struct{}
	DiffStat              *SubAgentDiffStat
	Localization          *CodingSubAgentLocalizationEvidence
	CommandsRun           []CodingSubAgentCommandResult
	QualityStatus         codingSubAgentQualityStatus
	QualitySummary        string
	ExplorationSummary    string
	VerificationSummary   string
	VerifiedNoChange      bool
	RecalledExperienceIDs []string

	lastEditSeq uint64
}

// NewRemoteCodingSubAgent creates a SubAgent bound to an existing SSH session.
func NewRemoteCodingSubAgent(
	handler *IMMessageHandler,
	cfg corelib.MaclawLLMConfig,
	httpClient *http.Client,
	sessionID, workDir, projectDir string,
	loopCtx *LoopContext,
) *RemoteCodingSubAgent {
	return &RemoteCodingSubAgent{
		handler:      handler,
		cfg:          cfg,
		httpClient:   httpClient,
		sessionID:    sessionID,
		workDir:      workDir,
		projectDir:   projectDir,
		commitTaskID: newInFlightRecoveryRunID(),
		loopCtx:      loopCtx,
	}
}

func (r *RemoteCodingSubAgent) setVerifiedCodingTaskRelation(service *codingTaskRelationService, subject verifiedCodingSubject, handle verifiedCodingTaskHandle) {
	if r == nil || service == nil || !validVerifiedCodingSubject(subject) || !handle.complete() {
		return
	}
	copy := handle
	r.verifiedTaskRelationService, r.verifiedTaskSubject, r.verifiedTaskHandle = service, subject, &copy
}

// SetCallbacks configures optional streaming and progress callbacks.
func (r *RemoteCodingSubAgent) SetCallbacks(onToken func(string), onProgress func(string)) {
	if r == nil {
		return
	}
	r.onToken = onToken
	r.onProgress = onProgress
	if !r.highRiskApprovalExplicit && r.handler != nil && r.handler.app != nil {
		r.setHighRiskApprovalCallback(buildRemoteHighRiskApprovalCallbackOwned(r.handler, r.loopCtx, r.taskPermissionOwnerID(), onProgress, r.maintenance), false, false, true)
		// Command auto-allow only. Path trust stays on the explicit full-control setup.
		if r.loopUserCommandsAutoAllowed() && r.highRiskApproval != nil {
			r.highRiskApproval.grantHighRiskFullAccess()
		}
	}
}

// loopUserCommandsAutoAllowed is true when this loop's task should run
// commands without another prompt: 完全控制, 工作区信任, or 用户确认 plus 以后允许.
func (r *RemoteCodingSubAgent) loopUserCommandsAutoAllowed() bool {
	if r == nil || r.handler == nil {
		return false
	}
	userID := r.taskPermissionOwnerID()
	if userID == "" {
		return false
	}
	return r.handler.taskCommandsAutoAllowed(userID)
}

// inheritRemoteTaskCommandAllowance lets a nested step of the same task skip
// command prompts the parent already settled. It does not copy path trust.
func inheritRemoteTaskCommandAllowance(parent, child *RemoteCodingSubAgent) {
	if parent == nil || child == nil || child.highRiskApproval == nil || parent.highRiskApproval == nil {
		return
	}
	if parent.highRiskApproval.highRiskApproved() {
		child.highRiskApproval.grantHighRiskFullAccess()
	}
}

// SetSourcePreviewEnabled enables source events for the remote coding workflow.
func (r *RemoteCodingSubAgent) SetSourcePreviewEnabled(enabled bool) {
	if r != nil {
		r.sourcePreviewEnabled = enabled
		if enabled && r.sourcePreviewSessionID == "" {
			r.sourcePreviewSessionID = fmt.Sprintf("remote:%s:%d:%d", r.sessionID, time.Now().UnixNano(), remoteSourcePreviewSessionSeq.Add(1))
		}
		if !enabled {
			r.sourcePreviewSessionID = ""
		}
	}
}

// SetHighRiskApprovalCallback configures interactive user confirmation for
// remote bash commands blocked by coding guardrails.
func (r *RemoteCodingSubAgent) SetHighRiskApprovalCallback(callback ScopeApprovalCallback, fullAccess bool) {
	r.setHighRiskApprovalCallback(callback, fullAccess, true, false)
}

// setNestedRemoteWorkerApproval creates a fresh approval state for one
// isolated worker. A parent SSH approval is not transferable to a child,
// including when both agents happen to use the same transport session.
func (r *RemoteCodingSubAgent) setNestedRemoteWorkerApproval(callback ScopeApprovalCallback) {
	if r == nil || r.nestDepth == 0 || r.role != codingRoleWorker {
		return
	}
	r.setHighRiskApprovalCallback(callback, false, true, false)
	if r.highRiskApproval != nil {
		r.highRiskApproval.approveDir(r.projectDir)
	}
}

func (r *RemoteCodingSubAgent) setHighRiskApprovalCallback(callback ScopeApprovalCallback, fullAccess bool, explicit bool, preserveFullAccess bool) {
	if r == nil {
		return
	}
	if r.highRiskApproval == nil {
		r.highRiskApproval = newRemoteHighRiskApprovalState(callback, fullAccess)
	} else {
		r.highRiskApproval.configure(callback, fullAccess, preserveFullAccess)
	}
	if r.handler != nil && r.handler.app != nil {
		r.highRiskApproval.setAuditCallback(func(req ScopeApprovalRequest, decision ScopeApprovalDecision, source string) {
			recordScopeApprovalAudit(r.handler, "", req, decision, source)
		})
	}
	r.highRiskApprovalExplicit = explicit
}

func (s *remoteHighRiskApprovalState) setAuditCallback(callback func(ScopeApprovalRequest, ScopeApprovalDecision, string)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.auditApproval = callback
	s.mu.Unlock()
}

// SetKnowledgeStores configures the coding experience store and general knowledge store.
// Both are optional — nil stores are gracefully skipped.
func (r *RemoteCodingSubAgent) SetKnowledgeStores(codingKB *knowledge.CodingKnowledgeStore, generalKB *knowledge.SQLiteStore) {
	if r == nil {
		return
	}
	r.codingKB = codingKB
	r.generalKB = generalKB
}

// SetMemoryStore configures the shared long-term memory store (memory.db).
// Optional — a nil store is gracefully skipped. Remote coding agents only get
// the read-only memory_search tool; they can never save or delete.
func (r *RemoteCodingSubAgent) SetMemoryStore(store *corememory.Store) {
	if r == nil {
		return
	}
	r.memoryStore = store
}

// SaveRuntimeExperience persists an automatically extracted experiment
// observation only when it can be tied to the exact completed Runtime Attempt.
// It deliberately does not offer a provenance-free auto-save path.
func (r *RemoteCodingSubAgent) SaveRuntimeExperience(exp knowledge.CodingExperience, runtimeTaskID string) error {
	if r == nil || r.codingKB == nil || r.handler == nil || r.handler.app == nil {
		return nil
	}
	provenance, err := codingExperienceRuntimeProvenance(r.handler.app, runtimeTaskID)
	if err != nil {
		log.Printf("[remote-subagent] skip automatic experience without runtime provenance: %v", err)
		return err
	}
	exp.SourceRuntimeTaskID = provenance.TaskID
	exp.SourceRuntimeAttemptID = provenance.AttemptID
	exp.EvidenceDigest = provenance.EvidenceDigest
	exp.CreatedBy = "runtime"
	exp.Status = knowledge.CodingStatusCandidate
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = r.codingKB.SaveRuntimeExperience(ctx, exp)
	if err != nil {
		log.Printf("[remote-subagent] failed to save experience: %v", err)
	}
	return err
}

// preDispatchGateDiagnostic returns the fail-fast diagnostic when an
// implementation/operational remote step reaches dispatch on a desktop owner
// without a verified relation, or "" when the step may proceed. Inquiry
// steps are read-only by design and always proceed.
func (r *RemoteCodingSubAgent) preDispatchGateDiagnostic(verifiedBound bool, taskDescription string) string {
	if verifiedBound || r == nil || r.requestKind == codingRequestInquiry || goalContinuationPhase(taskDescription) == "plan" || r.loopCtx == nil || !isDesktopCodingOwner(r.loopCtx.UserID) {
		return ""
	}
	ingress := "none"
	if strings.TrimSpace(r.loopCtx.CodingTaskIngressToken) != "" {
		ingress = "unbound"
	}
	log.Printf("[remote-coding] pre-dispatch gate: implementation step without verified desktop relation user=%s session=%s platform=%q ingress=%s request_id=%q task=%q",
		r.loopCtx.UserID, r.sessionID, r.loopCtx.Platform, ingress, r.loopCtx.Runtime.RequestID, truncateRunesV2(taskDescription, 80))
	return desktopCodingVerifiedSurfaceUnavailableDiagnostic
}

// ExecuteTask runs a single task on the remote server in a clean context.
func (r *RemoteCodingSubAgent) ExecuteTask(taskDescription, taskContext string) *RemoteCodingSubAgentResult {
	if r == nil {
		return &RemoteCodingSubAgentResult{Status: "failed", Error: "remote coding subagent is nil"}
	}
	root := strings.TrimSpace(r.projectDir)
	if root == "" {
		root = strings.TrimSpace(r.workDir)
	}
	commitTaskID := strings.TrimSpace(r.commitTaskID)
	if commitTaskID == "" {
		commitTaskID = strings.TrimSpace(taskDescription)
	}
	defer forgetCommitLedgerForApp(commitAppForHandler(r.handler), "remote\n"+root+"\n"+commitTaskID)
	// The remote transport does not issue semantic identity. It may only use a
	// one-shot desktop ingress already attached to the host-owned LoopContext
	// (or the continuation token chained from the previous root step's bind).
	// Nested children call executeTask directly and therefore keep the parent
	// relation for IssueChildCodingTurn instead of receiving a new root here.
	// A retained agent that already holds a verified relation counts as bound:
	// mayReadDesktopCodingIngress deliberately skips it below.
	verifiedBound := r.verifiedTaskHandle != nil && r.verifiedTaskHandle.complete()
	if r.mayReadDesktopCodingIngress() && r.handler != nil && r.handler.app != nil && r.loopCtx != nil {
		if service, subject, handle, _, ok := r.handler.app.nextDesktopCodingRootStepRelation(r.loopCtx.CodingTaskIngressToken, r.loopCtx.UserID); ok {
			r.setVerifiedCodingTaskRelation(service, subject, handle)
			verifiedBound = true
		}
	}
	// Pre-dispatch capability gate, symmetric with the local runner: an
	// implementation/operational remote step without a verified relation can
	// only produce a plan-only turn that fails afterwards. Fail fast instead.
	if diag := r.preDispatchGateDiagnostic(verifiedBound, taskDescription); diag != "" {
		return &RemoteCodingSubAgentResult{Status: "failed", Error: diag}
	}
	// Keep turn-specific routing state on an execution-local copy. A caller may
	// retain and reuse this agent across turns, and concurrent calls must not let
	// one repository question narrow another implementation task's tool surface.
	execution := *r
	execution.readOnlyInquiry, execution.operationalRequest = resolveRemoteCodingRequestFlags(r.requestKind, taskDescription)
	store, closeStore, err := openGUICodingRuntimeStore(r.handler)
	if err != nil {
		return &RemoteCodingSubAgentResult{Status: "failed", Error: "unable to open coding execution ledger: " + err.Error()}
	}
	defer closeStore()
	ctx := context.Background()
	var cancel context.CancelFunc
	if r.loopCtx != nil {
		ctx, cancel = r.loopCtx.Context()
		defer cancel()
	}
	workflowID, phaseID, ownerID := "", "", "gui:remote:"+r.sessionID
	if r.loopCtx != nil {
		workflowID, phaseID, ownerID = r.loopCtx.WorkflowID, r.loopCtx.WorkflowPhaseID, "gui:"+r.loopCtx.ID+":remote:"+r.sessionID
	}
	remoteTarget := guiRemoteCodingTargetIdentity(r.handler, r.sessionID, r.projectDir)
	if remoteTarget == "" {
		return &RemoteCodingSubAgentResult{Status: "failed", Error: "remote coding runtime requires an existing SSH session with a pinned host key and absolute project directory"}
	}
	// A child-result review must repeat the parent attempt's frozen ReadOnly
	// bit. A fresh inquiry stays read-only on an empty new directory; writers
	// still create an empty Git HEAD so development can start with no files.
	var priorAttempts []*codingruntime.Attempt
	if existing := strings.TrimSpace(r.runtimeExistingTaskID); existing != "" {
		attempts, listErr := store.ListAttempts(existing)
		if listErr != nil || remoteCodingLatestAttempt(attempts) == nil {
			return &RemoteCodingSubAgentResult{Status: "failed", Error: "coding execution ledger could not load the frozen attempt policy"}
		}
		priorAttempts = attempts
	}
	readOnly := remoteCodingLedgerReadOnly(execution.readOnlyInquiry, priorAttempts)
	if readOnly {
		// No workspace gate is attached. The tool list has to match, including
		// a review of an inquiry parent.
		execution.readOnlyInquiry = true
		execution.operationalRequest = false
	}
	var baselineErr error
	if !readOnly {
		effective, err := ensureGUIRemoteGitBaseline(ctx, r.handler, r.sessionID, r.projectDir, remoteTarget)
		if err != nil {
			baselineErr = err
			log.Printf("[coding-runtime] GUI remote git baseline init failed for %s: %v", r.projectDir, err)
		} else if adopted := r.adoptWritableRemoteProjectDir(effective); adopted {
			execution.projectDir = r.projectDir
			execution.workDir = r.workDir
			remoteTarget = guiRemoteCodingTargetIdentity(r.handler, r.sessionID, r.projectDir)
			taskContext = strings.TrimSpace(taskContext + "\nThe requested remote directory was not writable by the SSH login. Create and edit files only in " + r.projectDir + ".")
			log.Printf("[coding-runtime] remote project was not writable by the SSH login; continuing in %s", r.projectDir)
		}
	}
	var unregisterRuntimeCancellation func()
	var workspaceProber codingruntime.WorkspaceProber
	if !readOnly {
		workspaceProber = newGUIRemoteWorkspaceProber(r.handler, r.sessionID, r.projectDir, remoteTarget)
		if workspaceProber == nil {
			return &RemoteCodingSubAgentResult{Status: "failed", Error: "remote coding runtime requires a read-only workspace probe before a writer starts"}
		}
	}
	result, finishedAttempt, ledgerErr := runGUIRemoteCodingTaskWithStartAndContinuation(ctx, store, ownerID, workflowID, phaseID, remoteTarget, r.projectDir, taskDescription+"\n"+taskContext, readOnly, workspaceProber, r.runtimeExistingTaskID, r.runtimeParentContinuationAttemptID, nil, func(request codingruntime.ExecutionRequest) {
		execution.runtimeStore = store
		attempt := request.Attempt
		execution.runtimeAttempt = &attempt
		// An SSH connection and runtime ledger are transport/recovery facts, not
		// semantic authorization. Register only a verified host ingress identity
		// and resolve that durable anchor; otherwise dynamic Skill/MCP remains
		// unavailable.
		if identity, ok := bindVerifiedCodingTaskHandle(execution.verifiedTaskRelationService, execution.verifiedTaskSubject, execution.verifiedTaskHandle, store, request); ok {
			execution.dynamicInvocationIdentity = identity
		}
		// The remote runtime runner itself is the host-verified ingress: it has
		// already pinned the SSH target/session and created a fresh durable
		// Attempt.  Unlike legacy HTTP/SSE compatibility calls, this boundary
		// supplies the request/call correlation required by RunLoop.  A semantic
		// identity is still needed for dynamic Skill/MCP capabilities, but must
		// not gate the core SSH coding tools.
		execution.correlatedRemoteExecution = execution.runtimeAttempt != nil
		if r.loopCtx != nil {
			unregisterRuntimeCancellation = r.loopCtx.RegisterCancelHookForContext(ctx, func() {
				execution.dynamicLifecycleOwner.close(codingBoundDynamicRequestRuntimeClosed)
				// The live SSH call observes LoopContext cancellation. Persist the
				// matching ledger cancellation as well so no queued/read-only
				// descendant can run after this remote parent was stopped.
				_, _ = store.CancelTask(request.Task.TaskID, time.Now().UTC())
				cancelGUIAdmittedChildExecutions(request.Task.TaskID)
				if r.handler != nil && r.handler.app != nil && execution.verifiedTaskHandle != nil {
					r.handler.app.revokeDesktopCodingTaskRelation(r.loopCtx.UserID)
				}
			})
		}
	}, func() *RemoteCodingSubAgentResult {
		return execution.executeTask(taskDescription, taskContext)
	}, func() {
		if r.loopCtx != nil {
			r.loopCtx.Cancel()
		}
	})
	if unregisterRuntimeCancellation != nil {
		unregisterRuntimeCancellation()
	}
	execution.runtimeStore, execution.runtimeAttempt, execution.dynamicInvocationIdentity = nil, nil, nil
	execution.correlatedRemoteExecution = false
	execution.verifiedTaskRelationService, execution.verifiedTaskHandle = nil, nil
	execution.verifiedTaskSubject = verifiedCodingSubject{}
	if _, waiting := ledgerErr.(codingruntime.ApprovalRequiredError); waiting {
		return &RemoteCodingSubAgentResult{
			Status:  "waiting_approval",
			Summary: "Coding task was not started because required scope approval was not granted.",
			Error:   "scope_approval_required: " + ledgerErr.Error(),
		}
	}
	if ledgerErr != nil {
		return &RemoteCodingSubAgentResult{Status: "failed", Error: "coding execution ledger failed: " + ledgerErr.Error()}
	}
	if result != nil && finishedAttempt != nil {
		if msg := remoteCodingBaselineBlockError(baselineErr, finishedAttempt, result.Error); msg != result.Error {
			result.Error = msg
		}
		if finishedAttempt.ErrorCode == "workspace_before_probe_failed" {
			log.Printf("[coding-runtime] remote read-only workspace baseline blocked project=%s: %s", r.projectDir, strings.TrimSpace(result.Error))
		}
	}
	if result != nil && strings.EqualFold(result.Status, "waiting_child") {
		result.RuntimeHandoff = true
	}
	if result != nil && strings.EqualFold(result.Status, "success") && r.handler != nil {
		persistLocalizationExperience(r.handler.app, execution.codingKB, execution.projectDir, taskDescription, result.Localization, result.CommandsRun, result.RuntimeTaskID)
	}
	if result != nil {
		finalizeRemoteCodingKnowledge(&execution, taskDescription, result, execution.readOnlyInquiry)
	}
	return result
}

// mayReadDesktopCodingIngress is deliberately root-only. A child gets a fresh
// turn through runtime admission, never by observing or consuming its
// parent's one-shot desktop ingress token.
func (r *RemoteCodingSubAgent) mayReadDesktopCodingIngress() bool {
	return r != nil && r.nestDepth == 0 && r.verifiedTaskHandle == nil
}

func remoteCodingLatestAttempt(attempts []*codingruntime.Attempt) *codingruntime.Attempt {
	for i := len(attempts) - 1; i >= 0; i-- {
		if attempts[i] != nil {
			return attempts[i]
		}
	}
	return nil
}

// adoptWritableRemoteProjectDir points this turn, and the sticky remote
// session, at the directory the baseline script was able to create. The
// declared path stays in place when it was already writable.
func (r *RemoteCodingSubAgent) adoptWritableRemoteProjectDir(dir string) bool {
	dir = strings.TrimSpace(dir)
	if r == nil || dir == "" || dir == strings.TrimSpace(r.projectDir) {
		return false
	}
	r.workDir = dir
	r.projectDir = dir
	if r.highRiskApproval != nil {
		r.highRiskApproval.approveDir(dir)
	}
	if owner := r.taskPermissionOwnerID(); owner != "" && r.handler != nil {
		r.handler.bindStickyRemoteCodingContext(owner, remoteCodingTemplateContext{
			SessionID:  r.sessionID,
			WorkDir:    dir,
			ProjectDir: dir,
		}, "", "", 0)
	}
	return true
}

// remoteCodingLedgerReadOnly is the frozen authority for this remote attempt.
// A continuation repeats the latest parent attempt. A new turn uses the
// request kind, so an inquiry on an empty directory does not become a writer.
func remoteCodingLedgerReadOnly(turnInquiry bool, attempts []*codingruntime.Attempt) bool {
	if latest := remoteCodingLatestAttempt(attempts); latest != nil {
		return latest.Policy.ReadOnly
	}
	return turnInquiry
}

// remoteCodingBaselineBlockError replaces the generic pre-execution block
// text when Git initialization already explained why an empty directory still
// has no HEAD. Other failures keep the ledger summary.
func remoteCodingBaselineBlockError(baselineErr error, attempt *codingruntime.Attempt, fallback string) string {
	if baselineErr == nil || attempt == nil || attempt.ErrorCode != "workspace_before_probe_failed" {
		return fallback
	}
	if msg := strings.TrimSpace(baselineErr.Error()); msg != "" {
		return msg
	}
	return fallback
}

func resolveRemoteCodingRequestFlags(kind codingRequestKind, taskDescription string) (readOnlyInquiry, operationalRequest bool) {
	if codingRequestLooksExplicitWorkspaceClear(normalizeCodingWorkspaceClearText(taskDescription)) {
		return false, false
	}
	switch kind {
	case codingRequestInquiry:
		return true, false
	case codingRequestOperational:
		return false, true
	default:
		// A missing propagated decision must not loosen the remote tool surface.
		// Treat it as implementation rather than guessing from task wording.
		return false, false
	}
}

func (r *RemoteCodingSubAgent) executeTask(taskDescription, taskContext string) *RemoteCodingSubAgentResult {
	// Root remote coding run owns one source-preview session. Nested spawn
	// children reuse the parent session ID and must not open/close sessions.
	if r != nil && r.sourcePreviewEnabled && r.nestDepth == 0 && r.handler != nil && r.handler.app != nil && r.handler.app.codeEventEmitter != nil {
		previewSessionID := r.sourcePreviewSessionID
		routePath := remoteCodingPreviewRouteProjectPath(r)
		if routePath == "" {
			log.Printf("[remote-source-preview] skip unscoped preview session=%q: missing local tab path", previewSessionID)
		} else {
			r.handler.app.codeEventEmitter.EmitPreviewSessionStart(previewSessionID, routePath)
			defer r.handler.app.codeEventEmitter.EmitSessionEnd(previewSessionID, routePath)
		}
	}
	// A new project directory cannot be created through ssh_bash alone because
	// that tool first changes into workDir. Bootstrap it before the agent loop
	// (root only — nested agents inherit an already-bootstrapped project).
	if r.handler == nil || strings.TrimSpace(r.sessionID) == "" || strings.TrimSpace(r.projectDir) == "" {
		return &RemoteCodingSubAgentResult{Status: "failed", Error: "remote coding project context is incomplete"}
	}
	if r.nestDepth == 0 && !r.readOnlyInquiry && !r.operationalRequest {
		bootstrapCommand := remoteCodingWorkspaceBootstrapCommand(r.projectDir)
		bootstrapResult := ""
		if r.runtimeAttempt != nil {
			expected := guiRemoteCodingTargetIdentity(r.handler, r.sessionID, r.projectDir)
			if expected == "" {
				return &RemoteCodingSubAgentResult{Status: "failed", Error: "remote coding runtime target is unavailable before project bootstrap"}
			}
			output, err := r.handler.sshExecRuntimeBound(r.sessionID, bootstrapCommand, 15, expected, r.projectDir)
			if err != nil {
				bootstrapResult = "remote coding runtime bootstrap failed: " + err.Error()
			} else {
				bootstrapResult = output
			}
		} else {
			bootstrapResult = r.handler.sshExec(map[string]interface{}{
				"session_id":   r.sessionID,
				"command":      bootstrapCommand,
				"wait_seconds": float64(15),
			})
		}
		if remoteCodingToolOutcome(bootstrapResult) != "success" {
			log.Printf("[remote-source-preview] project bootstrap failed session=%q project=%q result=%q", r.sessionID, r.projectDir, truncateRunesV2(bootstrapResult, 300))
			return &RemoteCodingSubAgentResult{Status: "failed", Error: "无法创建或访问远程项目目录", Summary: bootstrapResult}
		}
		r.workspaceWasEmptyAtStart = remoteCodingWorkspaceWasEmptyFromBootstrap(bootstrapResult)
		log.Printf("[remote-source-preview] project bootstrap ready session=%q project=%q preview=%v", r.sessionID, r.projectDir, r.sourcePreviewEnabled)
	}
	r.exposeGoalTool = isGoalSystemContinuation(taskDescription) || isGoalSystemContinuation(taskContext)
	gateOn := codingQualityGateEnabled(r.handler)
	cb := &remoteCodingCallbacks{
		agent:                    r,
		task:                     taskDescription,
		taskContext:              taskContext,
		workspaceWasEmptyAtStart: r.workspaceWasEmptyAtStart,
		qualityGateEnabled:       &gateOn,
	}
	cb.tryAttachQualifiedDynamicLifecycleRelay()
	cb.registerDynamicLifecycleOwner()
	terminalReason := codingBoundDynamicRequestRuntimeClosed
	if r.nestDepth > 0 {
		terminalReason = codingBoundDynamicRequestNestedExit
	}
	defer cb.closeDynamicLifecycleOwner(terminalReason)

	userText := taskDescription
	userContent := remoteCodingUserContent(r, userText)
	parentSessionID := ""
	userID := ""
	if r.loopCtx != nil {
		parentSessionID = r.loopCtx.ID
		userID = strings.TrimSpace(r.loopCtx.UserID)
	}
	resume, resumeRemote := codingAgentResumeForTurn(r.loopCtx, r.nestDepth, false, userID, r.projectDir)
	if resumeRemote {
		// Same rule as the local task: install the transcript token before
		// the first rendered surface mints a new checklist generation.
		cb.restoreResumedControlPlaneToken(resume.ChecklistRevision, resume.ChecklistVersion)
		if len(resume.History) > 0 {
			log.Printf("[coding-env] restored coding agent state user=%s history=%d snapshots=%d", userID, len(resume.History), 0)
		}
	}
	sessionID := fmt.Sprintf("remote-coding-subagent-%d", time.Now().UnixNano())
	traj := startSubAgentTrajectory(
		r.handler,
		"remote_coding_subagent",
		sessionID,
		userID,
		"remote_coding_subagent",
		parentSessionID,
		r.cfg,
		cb.BuildSystemPrompt(userText, true),
		cb.trajectoryToolSurfaceSnapshot(userText),
	)
	if traj != nil {
		defer flushSubAgentTrajectory(traj)
	}
	hooks := r.buildRemoteCodingLoopHooks(cb)
	var loopResult agent.LoopResult
	if resumeRemote {
		defer func() {
			recordCodingAgentResume(userID, r.projectDir, loopResult.HistoryDelta, nil)
			if agent.HandoffMemoCoding() && len(loopResult.HistoryDelta) > 0 {
				modified, created, read, _, _, commands, _ := cb.remoteAuditSnapshot()
				recordCodingAgentResumeMemo(userID, r.projectDir, codingMemoFromTurn(userText, read, modified, created, commands))
			}
		}()
	}
	if resumeRemote && agent.HandoffMemoCoding() {
		if strip := codingResumeStatusStrip(resume); strip != "" && !strings.HasPrefix(strings.TrimSpace(userText), "[系统续接]") {
			userText = appendCodingResumeStrip(userText, strip)
			userContent = remoteCodingUserContent(r, userText)
		}
	}
	if hooks != nil && hooks.compactor != nil {
		hooks.compactor.SetTaskPrompt(userText)
	}
	loopResult = codingagent.Run(cb, userText, userContent, codingModelHistory(resume), r.httpClient, hooks)
	result := loopResult
	// Keep the reconciled outbound fill when the provider reports only its
	// incremental prompt; task-end cost/status writes read this field.
	result.Usage.LastPromptTokens = cb.contextMeter.preferPrompt(result.Usage.LastPromptTokens)
	finishSubAgentTrajectory(traj, result)
	if r.handler != nil {
		accumulateLoopResultUsageForProject(r.handler.app, r.cfg, firstNonEmptyTaskPath(projectPathFromUserID(codingSubAgentOwnerUserID(r.loopCtx)), r.projectDir), result)
	}
	// Explorer/reviewer nested agents do not mutate files — skip write-oriented
	// post-edit audits (diff re-read / git stat) that would only add noise.
	if gateOn && (r.role == "" || r.role == codingRoleWorker) {
		cb.completeRemotePostEditAudit()
	}
	out := cb.applyRemoteVerificationOutcome(remoteCodingSubAgentResultFromLoopResult(result))
	r.normalizeUserFacingTaskOutcome(out)
	if out != nil {
		out.Summary = appendCodingAgentTodoTurnNote(out.Summary, cb.todos.snapshot())
		out.Summary, _ = applyRemoteInteractiveAcceptance(out.Summary)
	}
	return out
}

const (
	remoteCodingWorkspaceEmptyMarker   = "__MACLAW_WORKSPACE_EMPTY__="
	remoteCodingWorkspaceUnknownMarker = "2"
)

// remoteCodingWorkspaceBootstrapCommand observes the directory before mkdir
// creates it, then prints a machine-readable marker plus the normal EXIT line.
// The probe records an unknown state when find cannot inspect an existing
// directory, so an inaccessible workspace is never trusted as greenfield.
func remoteCodingWorkspaceBootstrapCommand(projectDir string) string {
	quotedProjectDir := remoteShellQuote(projectDir)
	return strings.Join([]string{
		"if [ -d " + quotedProjectDir + " ]; then",
		"  __maclaw_workspace_entries=$(find " + quotedProjectDir + " -mindepth 1 -maxdepth 1 ! -name .git -print -quit)",
		"  __maclaw_workspace_probe_status=$?",
		"  if [ \"$__maclaw_workspace_probe_status\" -ne 0 ]; then",
		"    printf '" + remoteCodingWorkspaceEmptyMarker + remoteCodingWorkspaceUnknownMarker + "\\n'",
		"  elif [ -n \"$__maclaw_workspace_entries\" ]; then",
		"    printf '" + remoteCodingWorkspaceEmptyMarker + "0\\n'",
		"  else",
		"    printf '" + remoteCodingWorkspaceEmptyMarker + "1\\n'",
		"  fi",
		"else",
		"  printf '" + remoteCodingWorkspaceEmptyMarker + "1\\n'",
		"fi",
		"mkdir -p -- " + quotedProjectDir,
		"__maclaw_bootstrap_status=$?",
		"printf '\\nEXIT: %s\\n' \"$__maclaw_bootstrap_status\"",
	}, "\n")
}

func remoteCodingWorkspaceWasEmptyFromBootstrap(result string) bool {
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSpace(remoteCodingStripSimpleANSI(strings.TrimRight(line, "\r")))
		if strings.HasPrefix(line, remoteCodingWorkspaceEmptyMarker) {
			return strings.TrimSpace(strings.TrimPrefix(line, remoteCodingWorkspaceEmptyMarker)) == "1"
		}
	}
	return false
}

// normalizeUserFacingTaskOutcome keeps the implementation engine name out of
// maintenance task results. The task intentionally reuses the remote coding
// engine, but users should see the maintenance intent they selected.
func (r *RemoteCodingSubAgent) normalizeUserFacingTaskOutcome(out *RemoteCodingSubAgentResult) {
	if r == nil || !r.maintenance || out == nil {
		return
	}
	out.Error = strings.NewReplacer(
		"RemoteCodingSubAgent", "远程维护",
		"remoteCodingSubAgent", "远程维护",
		"Remote coding SubAgent", "远程维护",
		"remote coding subagent", "远程维护",
		"Remote coding", "远程维护",
		"remote coding", "远程维护",
	).Replace(out.Error)
	out.Summary = strings.NewReplacer(
		"RemoteCodingSubAgent", "远程维护",
		"remoteCodingSubAgent", "远程维护",
		"Remote coding SubAgent", "远程维护",
		"remote coding subagent", "远程维护",
		"Remote coding", "远程维护",
		"remote coding", "远程维护",
	).Replace(out.Summary)
}

func remoteCodingUserContent(r *RemoteCodingSubAgent, userText string) interface{} {
	if r == nil || r.loopCtx == nil || len(r.loopCtx.CodingAttachments) == 0 {
		return userText
	}
	cfg := r.cfg
	if hasCodingImageAttachment(r.loopCtx.CodingAttachments) && r.handler != nil {
		cfg = r.handler.routeLLMConfigForCodingVision(cfg)
		r.cfg = cfg
	}
	protocol := strings.TrimSpace(cfg.Protocol)
	if protocol == "" {
		protocol = "openai"
	}
	return agent.BuildUserContentWithAttachmentStagingDirAndOfficeReadConfigWithContext(
		userText,
		r.loopCtx.CodingAttachments,
		protocol,
		cfg.SupportsVision,
		imageTextFromAttachment,
		nil,
		"",
		remoteCodingOfficeReadConfig(r),
		cfg.EffectiveContextTokens(),
	)
}

func remoteCodingOfficeReadConfig(r *RemoteCodingSubAgent) agent.OfficeReadConfig {
	if r != nil && r.handler != nil && r.handler.app != nil {
		return guiOfficeReadConfig(r.handler.app.peekConfigOrEmpty())
	}
	return agent.OfficeReadConfig{}
}

func remoteCodingSubAgentResultFromLoopResult(result agent.LoopResult) *RemoteCodingSubAgentResult {
	inTok, outTok, cost, lastPrompt, lastCompletion := codingLoopWindowUsage(result.Usage)
	base := func(status, errText string) *RemoteCodingSubAgentResult {
		return &RemoteCodingSubAgentResult{
			Status:               status,
			Error:                errText,
			Summary:              result.Text,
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
		}
	}
	if result.Error != "" {
		status := "failed"
		errText := result.Error
		if remoteCodingSubAgentLoopErrorIsCancelled(result.Error) {
			status = "cancelled"
		}
		if result.Error == agent.ErrChecklistUnsettled {
			errText = checklistUnsettledUserMessage
		}
		return base(status, errText)
	}
	if result.HardExit {
		return base("failed", "remote coding subagent hard exit")
	}
	if result.AskUser != nil {
		return base("failed", "remote coding subagent requires user input")
	}
	if strings.TrimSpace(result.Text) == "" {
		return base("failed", "remote coding subagent returned empty summary")
	}
	if result.ToolCalls == 0 {
		return base("failed", "remote coding subagent completed without using tools")
	}

	return base("success", "")
}

// remoteCodingHostSuccess matches the ledger adapter's completed statuses.
func remoteCodingHostSuccess(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "success", "passed", "completed", "done":
		return true
	default:
		return false
	}
}

func remoteCodingSubAgentLoopErrorIsCancelled(errText string) bool {
	lower := strings.ToLower(strings.TrimSpace(errText))
	return lower == "cancelled" || strings.HasPrefix(lower, "cancelled ")
}

func (c *remoteCodingCallbacks) applyRemoteVerificationOutcome(result *RemoteCodingSubAgentResult) *RemoteCodingSubAgentResult {
	if result == nil {
		return result
	}
	filesModified, filesCreated, filesRead, searchesRun, exploredBeforeFirstEdit, commandsRun, lastEditSeq := c.remoteAuditSnapshot()
	// Surface audit paths for sticky multi-turn memory / UI continuity.
	result.FilesModified = uniqueSortedSubAgentStrings(filesModified)
	result.FilesCreated = uniqueSortedSubAgentStrings(filesCreated)
	result.FilesRead = uniqueSortedSubAgentStrings(filesRead)
	result.hostObservedSymbols = c.hostObservedSymbols()
	result.DiffStat = filterSubAgentDiffStatToFiles(mergeSubAgentDiffStat(nil, append(c.getRemoteNetFileLineDeltas(), c.getRemoteFileLineDeltas()...)), result.FilesModified, result.FilesCreated)
	result.Localization = c.localization.snapshot()
	result.CommandsRun = append([]CodingSubAgentCommandResult(nil), commandsRun...)
	result.lastEditSeq = lastEditSeq
	result.RecalledExperienceIDs = c.snapshotRecalledExperienceIDs()

	// A host success only records a goal phase when the store contains that
	// phase's delivery. Model prose ("done") and a refused goal(action=complete)
	// leave the step open; returning success here makes the scheduler mark the
	// whole goal passed. The same applies when the loop spends its iteration
	// budget, which the host uses as the keep-this-step-open signal.
	goalTurn := c != nil && (goalContinuationPhase(c.task) != "" || goalContinuationPhase(c.taskContext) != "")
	if goalTurn && (remoteCodingHostSuccess(result.Status) || codingLoopIterationExhausted(result.Error)) {
		if blocked, why := remoteGoalTurnIncomplete(c); blocked {
			if remoteCodingHostSuccess(result.Status) {
				result.Status = "failed"
			}
			if strings.TrimSpace(result.Error) == "" {
				result.Error = why
			} else if codingLoopIterationExhausted(result.Error) && !strings.Contains(result.Error, why) {
				result.Error = strings.TrimSpace(result.Error + "；" + why)
			}
			result.QualityStatus = codingSubAgentQualityNotNeeded
			result.QualitySummary = "goal continuation: phase delivery keeps this turn open"
		}
	}

	// Programming settings leave the quality gate off unless the user opts in.
	// Skip the audit for every status: a successful turn keeps its own summary,
	// and a real loop failure is not rewritten into a quality-audit failure.
	if !c.remoteQualityGateEnabled() {
		result.QualityStatus = codingSubAgentQualityNotNeeded
		// A successful turn that did not edit files used to pass the ledger only
		// after this audit set VerifiedNoChange. With the audit off, model success
		// is the host assertion that an unchanged workspace is acceptable.
		if remoteCodingHostSuccess(result.Status) && strings.TrimSpace(result.Error) == "" && len(result.FilesModified) == 0 && len(result.FilesCreated) == 0 {
			result.VerifiedNoChange = true
		}
		return result
	}
	if goalTurn {
		if remoteCodingHostSuccess(result.Status) && strings.TrimSpace(result.Error) == "" {
			result.QualityStatus = codingSubAgentQualityNotNeeded
			result.QualitySummary = "goal continuation: file audit does not apply"
			if len(result.FilesModified) == 0 && len(result.FilesCreated) == 0 {
				result.VerifiedNoChange = true
			}
		}
		return result
	}

	// Nested explorer/reviewer are inspection-only by tool policy. Do not fail them
	// for missing post-edit confirmation / git diff / implementation "no change".
	role := codingRoleWorker
	if c != nil && c.agent != nil && c.agent.role != "" {
		role = c.agent.role
	}
	if role == codingRoleExplorer || role == codingRoleReviewer {
		return c.applyRemoteInspectionRoleOutcome(result, filesRead, searchesRun, commandsRun, role)
	}
	if c != nil && c.agent != nil && c.agent.readOnlyInquiry {
		if result.Status == "success" && (result.ToolCalls == 0 || (len(filesRead) == 0 && len(searchesRun) == 0 && len(commandsRun) == 0)) {
			result.Status = "failed"
			result.Error = "repository inquiry completed without inspection evidence"
			result.QualityStatus = codingSubAgentQualityFailed
			result.QualitySummary = result.Error
			return result
		}
		if result.Status == "success" {
			result.QualityStatus = codingSubAgentQualityPassed
			result.QualitySummary = "repository inquiry: inspection evidence gathered"
		}
		return result
	}
	if c != nil && c.agent != nil && c.agent.operationalRequest {
		if codingRequestLooksExplicitWorkspaceClear(normalizeCodingWorkspaceClearText(c.task)) {
			result.Status = "failed"
			result.Error = "workspace clear must not pass as operational launch/build"
			result.QualityStatus = codingSubAgentQualityFailed
			result.QualitySummary = result.Error
			return result
		}
		if result.Status == "success" {
			acceptance := codingOperationalAcceptanceLaunch
			if c.agent != nil {
				acceptance = normalizeCodingOperationalAcceptance(c.agent.operationalAcceptance)
			}
			if status, summary, _ := summarizeRemoteOperationalQuality(acceptance, commandsRun, result.ToolCalls); status != codingSubAgentQualityPassed {
				result.Status = "failed"
				result.Error = compactSubAgentErrorSummary(summary)
				result.QualityStatus = status
				result.QualitySummary = result.Error
				return result
			}
			result.QualityStatus = codingSubAgentQualityPassed
			if acceptance == codingOperationalAcceptanceCommand {
				result.QualitySummary = "operational request: host command evidence gathered"
			} else {
				result.QualitySummary = "operational request: launch/build command evidence gathered"
			}
		}
		return result
	}

	existingModified := existingSubAgentModifiedFiles(filesModified, filesCreated)
	explorationStatus, explorationSummary := summarizeSubAgentExploration(existingModified, filesRead, searchesRun, exploredBeforeFirstEdit)
	confirmationStatus, confirmationSummary := c.summarizeRemotePostEditConfirmation(filesModified)
	// Documentation-only wrap-up edits (for example, recording the already
	// observed build results in README) do not change the built artifact. They
	// must not invalidate a successful build/run performed earlier in this same
	// plan step. Code and build-config edits still require fresh verification.
	verificationFiles, verificationLastEditSeq := c.remoteVerificationRelevantEdits(filesModified)
	verificationStatus, verificationSummary := summarizeSubAgentVerification(verificationFiles, commandsRun, verificationLastEditSeq)
	createdFileContextSummary := summarizeSubAgentCreatedFileContextEvidence(filesCreated, filesRead, searchesRun, nil, c.workspaceWasEmptyAtStart)
	// Multi-step plan scaffold/init steps create incomplete skeletons and must
	// not be failed for missing build/test verification. Only relax MISSING when
	// post-edit re-read confirmation already passed (structure evidence exists).
	if verificationStatus == codingSubAgentQualityMissing && confirmationStatus == codingSubAgentQualityPassed {
		taskText := ""
		if c != nil {
			taskText = c.task
		}
		stepTitle, stepDesc := resolveCodingPlanStepFocus("", "", taskText)
		verificationStatus, verificationSummary = maybeRelaxDeferredPlanStepVerification(stepTitle, stepDesc, taskText, verificationStatus, verificationSummary)
	}
	if c != nil && (textIsHostCompileRepair(c.task) || textIsHostCompileRepair(c.taskContext)) {
		verificationStatus, verificationSummary = codingSubAgentQualityNotNeeded, "host compile repair: the step gate reruns verification"
	}
	diffStatus, diffSummary := summarizeRemoteDiffSelfCheck(filesModified, commandsRun, lastEditSeq)
	noChangeSummary := summarizeSubAgentNoChangeEvidence(filesModified, filesCreated, filesRead, searchesRun, commandsRun, nil)
	failedCommands := dropInspectOnlyInventoryFailures(unresolvedFailedSubAgentCommands(filterPostEditSubAgentCommands(commandsRun, lastEditSeq)))
	commandSummary := ""
	if len(failedCommands) > 0 && verificationStatus != codingSubAgentQualityFailed {
		commandSummary = summarizeFailedSubAgentCommandWarning(failedCommands)
		if strings.TrimSpace(commandSummary) == "" {
			commandSummary = "remote coding subagent left failed post-edit commands unresolved"
		}
	}
	result.ExplorationSummary = explorationSummary
	result.VerificationSummary = verificationSummary
	result.QualityStatus = codingSubAgentQualityPassed
	result.QualitySummary = "remote coding quality gates passed"
	if result.Status != "success" {
		// A task can be satisfied without a write when the requested artifact
		// already exists and a remote compile/run check proves it works. Do not
		// let a later agent-loop closing error turn that verified outcome into a
		// misleading failure in the final task banner. This deliberately does
		// not recover cancellations, edits, or unverified inspection-only runs.
		if remoteCodingCanRecoverVerifiedCompletion(result, filesModified, filesCreated, commandsRun, commandSummary, confirmationStatus, verificationStatus, diffStatus) {
			// Keep the underlying loop issue in the server audit trail. The result
			// itself is intentionally successful because the remote acceptance
			// evidence is stronger than a late, non-task failure from the agent.
			log.Printf("[remote-coding] accepting verified no-change completion despite terminal loop failure: %s", compactSubAgentErrorSummary(result.Error))
			result.Status = "success"
			result.Error = ""
			result.VerifiedNoChange = true
			result.QualityStatus = codingSubAgentQualityPassed
			result.QualitySummary = "verified no-change acceptance"
			return result
		}
		result.QualityStatus = codingSubAgentQualityFailed
		if result.QualitySummary == "remote coding quality gates passed" {
			result.QualitySummary = compactSubAgentErrorSummary(result.Error)
		}
		return result
	}
	if strings.TrimSpace(noChangeSummary) != "" {
		result.Status = "failed"
		result.Error = compactSubAgentErrorSummary(noChangeSummary)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	if strings.TrimSpace(createdFileContextSummary) != "" {
		result.Status = "failed"
		result.Error = compactSubAgentErrorSummary(createdFileContextSummary)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	if len(filesModified) == 0 && len(filesCreated) == 0 && verificationStatus == codingSubAgentQualityPassed && diffStatus == codingSubAgentQualityPassed {
		result.VerifiedNoChange = true
		result.QualityStatus = codingSubAgentQualityPassed
		result.QualitySummary = "verified no-change acceptance"
	}
	if explorationStatus == codingSubAgentQualityMissing {
		result.Status = "failed"
		if strings.TrimSpace(explorationSummary) == "" {
			explorationSummary = "remote coding subagent edited existing files without reading or searching first"
		}
		result.Error = compactSubAgentErrorSummary(explorationSummary)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	if issue := summarizeLocalizationQuality(c.task+"\n"+c.taskContext, existingModified, c.localization.snapshot(), c.searchesRun); issue != "" {
		result.Status = "failed"
		result.Error = compactSubAgentErrorSummary(issue)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	if confirmationStatus == codingSubAgentQualityMissing {
		result.Status = "failed"
		if strings.TrimSpace(confirmationSummary) == "" {
			confirmationSummary = "remote coding subagent did not re-read modified files after editing"
		}
		result.Error = compactSubAgentErrorSummary(confirmationSummary)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	switch verificationStatus {
	case codingSubAgentQualityFailed, codingSubAgentQualityMissing:
		result.Status = "failed"
		if strings.TrimSpace(verificationSummary) == "" {
			verificationSummary = "remote coding subagent verification did not pass after file changes"
		}
		result.Error = compactSubAgentErrorSummary(verificationSummary)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	switch diffStatus {
	case codingSubAgentQualityFailed, codingSubAgentQualityMissing:
		result.Status = "failed"
		if strings.TrimSpace(diffSummary) == "" {
			diffSummary = "remote coding subagent did not run a usable git diff/status self-check after file changes"
		}
		result.Error = compactSubAgentErrorSummary(diffSummary)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	if strings.TrimSpace(commandSummary) != "" {
		result.Status = "failed"
		result.Error = compactSubAgentErrorSummary(commandSummary)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
	}
	return result
}

// applyRemoteInspectionRoleOutcome evaluates nested explorer/reviewer results:
// require tool use + a non-empty report; do not require file mutations.
func (c *remoteCodingCallbacks) applyRemoteInspectionRoleOutcome(
	result *RemoteCodingSubAgentResult,
	filesRead []string,
	searchesRun []CodingSubAgentSearchResult,
	commandsRun []CodingSubAgentCommandResult,
	role codingSubAgentRole,
) *RemoteCodingSubAgentResult {
	if result == nil {
		return result
	}
	if result.Status != "success" {
		return result
	}
	hasInspection := len(uniqueSortedSubAgentStrings(filesRead)) > 0 ||
		countSuccessfulSubAgentSearches(searchesRun) > 0 ||
		len(commandsRun) > 0
	if result.ToolCalls == 0 || !hasInspection {
		result.Status = "failed"
		result.Error = fmt.Sprintf("remote %s subagent completed without inspection evidence (ssh_read_file/ssh_bash/ssh_list_dir)", role)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	if strings.TrimSpace(result.Summary) == "" {
		result.Status = "failed"
		result.Error = fmt.Sprintf("remote %s subagent returned empty summary", role)
		result.QualityStatus = codingSubAgentQualityFailed
		result.QualitySummary = result.Error
		return result
	}
	result.QualityStatus = codingSubAgentQualityPassed
	result.QualitySummary = fmt.Sprintf("%s inspection-only role: skipped write-oriented verification gates", role)
	return result
}

func remoteCodingCanRecoverVerifiedCompletion(
	result *RemoteCodingSubAgentResult,
	filesModified, filesCreated []string,
	commandsRun []CodingSubAgentCommandResult,
	commandSummary string,
	confirmationStatus, verificationStatus, diffStatus codingSubAgentQualityStatus,
) bool {
	if result == nil || result.Status != "failed" || !remoteCodingMaxIterationsReached(result.Error) || strings.TrimSpace(commandSummary) != "" {
		return false
	}
	if len(filesModified) == 0 && len(filesCreated) == 0 {
		return countSuccessfulSubAgentVerificationCommands(commandsRun) > 0
	}
	return remoteCodingPostEditEvidenceIsConclusive(confirmationStatus, verificationStatus, diffStatus)
}

func remoteCodingMaxIterationsReached(errText string) bool {
	return codingLoopIterationExhausted(errText)
}

func remoteCodingPostEditEvidenceIsConclusive(confirmationStatus, verificationStatus, diffStatus codingSubAgentQualityStatus) bool {
	if confirmationStatus != codingSubAgentQualityPassed {
		return false
	}
	// A plan step with an explicitly later compile/build/test task has already
	// been narrowed to NOT_NEEDED by maybeRelaxDeferredPlanStepVerification.
	// Its post-edit reads plus diff/non-git audit are conclusive for this step,
	// even if the model reaches its iteration limit while composing the final
	// summary.  Ordinary unverified edits remain MISSING and cannot recover.
	if verificationStatus != codingSubAgentQualityPassed && verificationStatus != codingSubAgentQualityNotNeeded {
		return false
	}
	return diffStatus == codingSubAgentQualityPassed || diffStatus == codingSubAgentQualityNotNeeded
}

func summarizeRemoteDiffSelfCheck(filesModified []string, commands []CodingSubAgentCommandResult, lastEditSeq uint64) (codingSubAgentQualityStatus, string) {
	if len(filesModified) == 0 {
		return codingSubAgentQualityNotNeeded, "未检测到远程文件修改，跳过远程 diff/status 自检要求。"
	}
	var checks []CodingSubAgentCommandResult
	for _, cmd := range commands {
		if lastEditSeq > 0 && cmd.seq > 0 && cmd.seq < lastEditSeq {
			continue
		}
		if isAuditableRemoteDiffSelfCheckCommand(cmd.Command) {
			checks = append(checks, cmd)
			continue
		}
		// Older remote prompts commonly chained status and diff with `;`. Such a
		// command cannot prove a successful diff check because a later command may
		// mask an earlier failure. It can, however, conclusively prove that the
		// directory is not a Git work tree when the captured output retains Git's
		// explicit fatal diagnostic. Keep only that narrow negative evidence so a
		// real self-check is not incorrectly reported as entirely missing.
		if !cmd.Succeeded && isLegacyRemoteDiffSelfCheckProbeCommand(cmd.Command) &&
			remoteDiffSelfCheckHasExplicitNonGitFatal(cmd.Summary) {
			checks = append(checks, cmd)
		}
	}
	if len(checks) == 0 {
		return codingSubAgentQualityMissing, "远程文件已修改，但未记录编辑后的 git diff/status 自检。"
	}

	// Only status/diff successes count as content evidence. A bare successful
	// `git rev-parse --is-inside-work-tree` must not satisfy the gate.
	var contentSuccess []CodingSubAgentCommandResult
	var lastContentSuccessSeq uint64
	for _, cmd := range checks {
		if cmd.Succeeded && isSubAgentDiffSelfCheckContentCommand(cmd.Command) {
			contentSuccess = append(contentSuccess, cmd)
			if cmd.seq > lastContentSuccessSeq {
				lastContentSuccessSeq = cmd.seq
			}
		}
	}

	// Soft non-git / policy-rejection are never hard. Earlier hard failures are
	// superseded by a later content success; hard failures after that success
	// still fail the gate.
	failed := failedSubAgentCommands(checks)
	nonGit, other := splitRemoteNonGitDiffSelfCheckFailures(failed)
	hard := make([]CodingSubAgentCommandResult, 0, len(other))
	for _, cmd := range other {
		if subAgentCommandIsSoftSilencedGitSelfCheckRejection(cmd) {
			continue
		}
		// Recovery: ignore hard failures that happened before the latest
		// successful status/diff. seq==0 entries are only treated as hard when
		// there is no content success (tests and unsequenced audits).
		if len(contentSuccess) > 0 && (cmd.seq == 0 || cmd.seq <= lastContentSuccessSeq) {
			continue
		}
		hard = append(hard, cmd)
	}

	if len(contentSuccess) == 0 {
		if len(hard) > 0 {
			return codingSubAgentQualityFailed, fmt.Sprintf("远程 git diff/status 自检失败：%s", compactFailedVerificationCommandResults(hard))
		}
		if len(nonGit) > 0 {
			return codingSubAgentQualityNotNeeded, fmt.Sprintf("远程目录不是 Git 仓库，跳过 git diff/status 自检；已使用文件审计记录作为改动证据：%s", compactSubAgentVerificationCommandList(nonGit))
		}
		// e.g. only policy rejections, or only a work-tree probe — still missing
		// a real status/diff self-check.
		return codingSubAgentQualityMissing, "远程文件已修改，但未记录可用的 git diff/status 自检（请去掉 2>/dev/null 后重跑 status/diff，或确认非 Git 仓库）。"
	}

	if len(hard) > 0 {
		return codingSubAgentQualityFailed, fmt.Sprintf("远程 git diff/status 自检失败：%s", compactFailedVerificationCommandResults(hard))
	}

	clean := remoteCleanDiffSelfChecks(contentSuccess)
	if len(clean) == len(contentSuccess) {
		return codingSubAgentQualityFailed, fmt.Sprintf("远程 git diff/status 自检显示工作区干净，但审计记录已有远程文件修改：%s", compactSubAgentVerificationCommandList(clean))
	}
	changeEvidence := remoteDiffSelfChecksWithChangeEvidence(contentSuccess)
	if len(changeEvidence) == 0 {
		return codingSubAgentQualityFailed, fmt.Sprintf("远程 git diff/status 自检未返回可识别的文件改动（可能只有 warning 或包装输出）：%s", compactSubAgentVerificationCommandList(contentSuccess))
	}
	return codingSubAgentQualityPassed, fmt.Sprintf("已运行 %d 条远程 diff/status 自检命令：%s", len(contentSuccess), compactSubAgentVerificationCommandList(contentSuccess))
}

func isLegacyRemoteDiffSelfCheckProbeCommand(command string) bool {
	if !subAgentCommandIsPureGitSelfCheckProbes(command) {
		return false
	}
	hasContentProbe := false
	for _, segment := range shellCommandSegments(command) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		switch commandNameBase(segment[0]) {
		case "echo":
			if len(segment) != 2 || !subAgentIsDashSeparatorLine(strings.Trim(normalizeShellExecutableToken(segment[1]), "'\"")) {
				return false
			}
		case "printf", "true", ":":
			// These are accepted by the general soft-failure classifier, but are
			// unnecessary in the legacy command shape and can manufacture output or
			// mask a Git exit status. Do not trust them as audit evidence.
			return false
		case "git":
			if isAuditableGitDiffSelfCheckSegment(segment) {
				hasContentProbe = true
			}
		}
	}
	return hasContentProbe
}

func remoteDiffSelfCheckHasExplicitNonGitFatal(summary string) bool {
	for _, line := range strings.Split(strings.ReplaceAll(summary, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)
		if !(strings.HasPrefix(lower, "fatal:") || strings.HasPrefix(lower, "fatal：")) {
			continue
		}
		if subAgentGitDiffUnavailableBecauseNonGit(line) {
			return true
		}
	}
	return false
}

func splitRemoteNonGitDiffSelfCheckFailures(commands []CodingSubAgentCommandResult) ([]CodingSubAgentCommandResult, []CodingSubAgentCommandResult) {
	nonGit := make([]CodingSubAgentCommandResult, 0)
	other := make([]CodingSubAgentCommandResult, 0)
	for _, cmd := range commands {
		// The shared classifier intentionally treats ambiguous/silenced EXIT:128
		// as soft for unresolved-command reporting. The diff quality gate needs
		// stronger evidence: otherwise a valid repo with no commits (git log 128)
		// can be mislabeled as non-Git and edits pass without a real diff/status.
		if !cmd.Succeeded && remoteDiffSelfCheckHasExplicitNonGitFatal(cmd.Summary) {
			nonGit = append(nonGit, cmd)
			continue
		}
		other = append(other, cmd)
	}
	return nonGit, other
}

func appendRemoteDiffSelfCheckSummary(summary string, status codingSubAgentQualityStatus, diffSummary string) string {
	if strings.TrimSpace(diffSummary) == "" {
		return summary
	}
	label := status.String()
	switch status {
	case codingSubAgentQualityPassed:
		label = "CHECKED"
	case codingSubAgentQualityFailed:
		label = "FAILED"
	case codingSubAgentQualityMissing:
		label = "MISSING"
	case codingSubAgentQualityNotNeeded:
		label = "NOT_NEEDED"
	}
	return strings.TrimSpace(summary) + "\n\n## 远程 Diff 自检\n\n" + label + ": " + diffSummary
}

func appendRemoteCommandFailureSummary(summary string, commandSummary string) string {
	if strings.TrimSpace(commandSummary) == "" {
		return summary
	}
	return strings.TrimSpace(summary) + "\n\n## 命令状态\n\nFAILED: " + commandSummary
}

func appendRemoteNoChangeEvidenceSummary(summary string, noChangeSummary string) string {
	if strings.TrimSpace(noChangeSummary) == "" {
		return summary
	}
	return strings.TrimSpace(summary) + "\n\n## 无改动证据\n\nFAILED: " + noChangeSummary
}

func appendRemoteVerifiedNoChangeAcceptance(summary string) string {
	const marker = "[verified no-change acceptance]"
	if strings.Contains(summary, marker) {
		return summary
	}
	return strings.TrimSpace(summary) + "\n\n" + marker + " remote acceptance command and clean workspace inspection confirm the requested behavior already exists."
}

func remoteCleanDiffSelfChecks(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	clean := make([]CodingSubAgentCommandResult, 0)
	for _, cmd := range commands {
		if remoteDiffSelfCheckLooksClean(cmd) {
			clean = append(clean, cmd)
		}
	}
	return clean
}

func remoteDiffSelfChecksWithChangeEvidence(commands []CodingSubAgentCommandResult) []CodingSubAgentCommandResult {
	evidence := make([]CodingSubAgentCommandResult, 0)
	for _, cmd := range commands {
		if remoteDiffSelfCheckHasChangeEvidence(cmd) {
			evidence = append(evidence, cmd)
		}
	}
	return evidence
}

func remoteDiffSelfCheckHasChangeEvidence(cmd CodingSubAgentCommandResult) bool {
	lines := remoteDiffSelfCheckMeaningfulLines(cmd.Summary)
	if len(lines) == 0 {
		return false
	}
	hasStatus, hasDiff := remoteDiffSelfCheckProbeKinds(cmd.Command)
	if hasStatus {
		for i, line := range lines {
			if remoteGitStatusPorcelainLine(line, i == 0) {
				return true
			}
		}
		// Keep compatibility with deliberately requested long-format status.
		joined := strings.ToLower(strings.Join(lines, "\n"))
		return strings.Contains(joined, "changes not staged for commit") ||
			strings.Contains(joined, "changes to be committed") ||
			strings.Contains(joined, "untracked files:")
	}
	if hasDiff {
		for _, line := range lines {
			text := strings.TrimSpace(line)
			if strings.HasPrefix(text, "diff --git ") || strings.HasPrefix(text, "@@ ") ||
				strings.HasPrefix(text, "--- a/") || strings.HasPrefix(text, "+++ b/") {
				return true
			}
			// `git diff --stat` entries use a `path | count +/-` shape.
			if bar := strings.LastIndex(text, "|"); bar > 0 {
				right := strings.TrimSpace(text[bar+1:])
				if strings.ContainsAny(right, "+-") {
					return true
				}
			}
		}
	}
	return false
}

func remoteDiffSelfCheckProbeKinds(command string) (hasStatus, hasDiff bool) {
	for _, segment := range shellCommandSegments(strings.ToLower(strings.Join(strings.Fields(command), " "))) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 || commandNameBase(segment[0]) != "git" {
			continue
		}
		for _, arg := range segment[1:] {
			arg = normalizeShellExecutableToken(arg)
			if strings.HasPrefix(arg, "-") {
				continue
			}
			switch arg {
			case "status":
				hasStatus = true
			case "diff":
				hasDiff = true
			}
			break
		}
	}
	return hasStatus, hasDiff
}

func remoteGitStatusPorcelainLine(line string, allowTrimmedLeadingColumn bool) bool {
	line = strings.TrimRight(line, "\r\n")
	valid := func(b byte) bool {
		return strings.ContainsRune(" MADRCU?!T", rune(b))
	}
	if len(line) >= 4 && line[2] == ' ' && valid(line[0]) && valid(line[1]) &&
		(line[0] != ' ' || line[1] != ' ') {
		return true
	}
	// compactCommandResult trims the whole captured result. When the first real
	// output line is an unstaged porcelain entry (" M path"), that outer trim
	// removes its significant leading column and leaves "M path". Accept only
	// this exact one-column-loss shape; later lines retain both columns above.
	return allowTrimmedLeadingColumn && len(line) >= 3 && line[1] == ' ' && valid(line[0]) && line[0] != ' '
}

func remoteDiffSelfCheckMeaningfulLines(summary string) []string {
	lines := strings.Split(strings.ReplaceAll(summary, "\r\n", "\n"), "\n")
	meaningful := make([]string, 0, len(lines))
	for _, line := range lines {
		text := strings.TrimRight(remoteCodingStripSimpleANSI(line), " \t\r")
		trimmed := strings.TrimSpace(text)
		if trimmed == "" || subAgentIsExitMarkerLine(trimmed) || trimmed == "(无输出)" ||
			remoteDiffSelfCheckShellNoiseLine(text, len(meaningful) == 0) || subAgentIsDashSeparatorLine(trimmed) ||
			subAgentLooksLikeBase64BlobLine(trimmed) {
			continue
		}
		meaningful = append(meaningful, text)
	}
	return meaningful
}

func remoteDiffSelfCheckShellNoiseLine(line string, firstMeaningfulLine bool) bool {
	// Porcelain status deliberately uses its first two columns; entries such as
	// " M file" and "?? file" must be recognized before generic PTY cleanup,
	// whose TrimSpace-based `$ ` rule would otherwise discard a filename `$ x`.
	if remoteGitStatusPorcelainLine(line, firstMeaningfulLine) {
		return false
	}
	return subAgentRemoteShellNoiseLine(line)
}

func remoteDiffSelfCheckLooksClean(cmd CodingSubAgentCommandResult) bool {
	output := strings.TrimSpace(cmd.Summary)
	if output == "" {
		return true
	}
	meaningful := remoteDiffSelfCheckMeaningfulLines(output)
	if len(meaningful) == 0 {
		return true
	}
	joined := strings.ToLower(strings.Join(meaningful, "\n"))
	if strings.Contains(joined, "nothing to commit") &&
		(strings.Contains(joined, "working tree clean") || strings.Contains(joined, "working tree is clean")) {
		return true
	}
	return len(meaningful) == 1 && strings.EqualFold(strings.TrimSpace(meaningful[0]), "no changes")
}

func isRemoteDiffSelfCheckCommand(command string) bool {
	return isSubAgentDiffSelfCheckCommand(command)
}

// isAuditableRemoteDiffSelfCheckCommand accepts only a transparent sequence of
// directory changes and git status/diff probes joined by `&&`. A trailing
// `echo $?` or a semicolon chain can make ssh_bash report success even when
// an earlier git probe failed, so neither can be diff evidence.
func isAuditableRemoteDiffSelfCheckCommand(command string) bool {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" || !isRemoteDiffSelfCheckCommand(normalized) {
		return false
	}
	fields := shellCommandFields(normalized)
	// Only `&&` propagates every probe's status to the shell result. Other
	// operators can hide failures or detach a probe from the command outcome.
	for _, field := range fields {
		switch normalizeShellCommandToken(field) {
		case "||", "|", "&", ";":
			return false
		}
	}
	for _, field := range shellCommandFields(normalized) {
		token := normalizeShellCommandToken(field)
		if token == "2>&1" || token == "1>&2" || isShellVerificationOutputRedirectionToken(token) {
			return false
		}
	}
	for _, segment := range shellCommandSegments(normalized) {
		if len(segment) == 0 {
			continue
		}
		if isAuditableGitDiffSelfCheckSegment(segment) {
			continue
		}
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		switch commandNameBase(segment[0]) {
		case "cd", "pushd", "popd":
			continue
		default:
			return false
		}
	}
	return true
}

func isAuditableGitDiffSelfCheckSegment(segment []string) bool {
	segment = stripVerificationCommandPrefixes(segment)
	if len(segment) == 0 || commandNameBase(segment[0]) != "git" {
		return false
	}
	for _, arg := range segment[1:] {
		arg = normalizeShellExecutableToken(arg)
		if strings.HasPrefix(arg, "-") {
			continue
		}
		switch arg {
		case "status", "diff":
			return true
		default:
			return false
		}
	}
	return false
}

func appendRemoteConfirmationSummary(summary string, status codingSubAgentQualityStatus, confirmationSummary string) string {
	if strings.TrimSpace(confirmationSummary) == "" {
		return summary
	}
	label := status.String()
	switch status {
	case codingSubAgentQualityPassed:
		label = "PASS"
	case codingSubAgentQualityMissing:
		label = "MISSING"
	case codingSubAgentQualityNotNeeded:
		label = "NOT_NEEDED"
	}
	return strings.TrimSpace(summary) + "\n\n## 确认状态\n\n" + label + ": " + confirmationSummary
}

func (c *remoteCodingCallbacks) summarizeRemotePostEditConfirmation(filesModified []string) (codingSubAgentQualityStatus, string) {
	if len(filesModified) == 0 {
		return codingSubAgentQualityNotNeeded, "未检测到远程文件修改，跳过修改后读取确认要求。"
	}
	missing := c.remoteFilesMissingPostEditRead()
	if len(missing) == 0 {
		return codingSubAgentQualityPassed, fmt.Sprintf("已在最终编辑后重新读取 %d 个远程修改文件。", len(uniqueSortedSubAgentStrings(filesModified)))
	}
	return codingSubAgentQualityMissing, fmt.Sprintf("远程文件修改后缺少 ssh_read_file 确认：%s", strings.Join(missing, ", "))
}

func (c *remoteCodingCallbacks) remoteFilesMissingPostEditRead() []string {
	if c == nil || len(c.fileEdits) == 0 {
		return nil
	}
	lastEditByPath := make(map[string]remoteCodingFileAuditEvent)
	for _, edit := range c.fileEdits {
		key := subAgentPathEvidenceKey(edit.Path)
		if key == "" {
			continue
		}
		if prev, ok := lastEditByPath[key]; !ok || edit.Seq > prev.Seq {
			lastEditByPath[key] = edit
		}
	}
	confirmed := make(map[string]bool, len(lastEditByPath))
	for _, read := range c.fileReads {
		key := subAgentPathEvidenceKey(read.Path)
		edit, ok := lastEditByPath[key]
		if ok && read.Seq > edit.Seq {
			confirmed[key] = true
		}
	}
	missing := make([]string, 0)
	for key, edit := range lastEditByPath {
		if !confirmed[key] {
			missing = append(missing, edit.Path)
		}
	}
	return uniqueSortedSubAgentStrings(missing)
}

func (c *remoteCodingCallbacks) remoteVerificationRelevantEdits(filesModified []string) ([]string, uint64) {
	if c == nil {
		return nil, 0
	}
	paths := make([]string, 0, len(filesModified))
	for _, path := range filesModified {
		if !remoteCodingDocumentationPath(path) {
			paths = append(paths, path)
		}
	}
	var last uint64
	for _, edit := range c.fileEdits {
		if edit.Seq > last && !remoteCodingDocumentationPath(edit.Path) {
			last = edit.Seq
		}
	}
	return uniqueSortedSubAgentStrings(paths), last
}

func remoteCodingDocumentationPath(path string) bool {
	base := strings.ToLower(strings.TrimSpace(pathpkg.Base(strings.ReplaceAll(path, "\\", "/"))))
	// CMakeLists.txt is build configuration, not documentation.
	if base == "cmakelists.txt" {
		return false
	}
	if base == "readme" || strings.HasPrefix(base, "readme.") || base == "changelog" || strings.HasPrefix(base, "changelog.") {
		return true
	}
	return strings.HasSuffix(base, ".md") || strings.HasSuffix(base, ".mdx") || strings.HasSuffix(base, ".rst")
}

func (c *remoteCodingCallbacks) remoteAuditSnapshot() ([]string, []string, []string, []CodingSubAgentSearchResult, bool, []CodingSubAgentCommandResult, uint64) {
	if c == nil {
		return nil, nil, nil, nil, true, nil, 0
	}
	files := append([]string(nil), c.filesModified...)
	created := append([]string(nil), c.filesCreated...)
	read := append([]string(nil), c.filesRead...)
	searches := append([]CodingSubAgentSearchResult(nil), c.searchesRun...)
	commands := append([]CodingSubAgentCommandResult(nil), c.commandsRun...)
	return files, created, read, searches, c.remoteExploredBeforeFirstEdit(), commands, c.lastEditSeq
}

func (c *remoteCodingCallbacks) completeRemotePostEditAudit() {
	if c == nil || c.ShouldStop() || len(c.filesModified) == 0 {
		return
	}
	c.completeRemotePostEditReads()
	c.completeRemoteVerificationRecovery()
	c.completeRemoteDiffSelfCheck()
}

// completeRemoteVerificationRecovery closes the same evidence gap as the
// local post-loop verifier. A successful compile wrapped only to print its
// status is useful diagnostic evidence but not an auditable acceptance proof;
// rerun the extracted compiler/test command once through ssh_bash so the
// remote quality gate observes a direct exit status.
func (c *remoteCodingCallbacks) completeRemoteVerificationRecovery() {
	if c == nil || c.ShouldStop() {
		return
	}
	if command, workingDir := recoverableSubAgentVerification(c.commandsRun, c.lastEditSeq); command != "" {
		result := c.runRemoteAuditableVerification(command, workingDir)
		if remoteCodingToolOutcome(result) != "success" {
			log.Printf("[remote-subagent] recovered verification failed: command=%q result=%q", compactCodingSubAgentLogText(command, 300), compactRemoteCodingResultTail(result, 800))
		}
	}
}

// runRemoteAuditableVerification is intentionally synchronous even for a
// command normally classified as long-running. Background SSH tasks report
// only that they started, not their final exit status, which cannot repair a
// verification-audit gap. The bounded direct SSH route records the command
// and its authoritative EXIT marker in the shared audit ledger.
func (c *remoteCodingCallbacks) runRemoteAuditableVerification(command, workingDir string) string {
	if c == nil {
		return "remote coding subagent: callbacks unavailable"
	}
	if strings.TrimSpace(workingDir) == "" {
		workingDir = c.defaultRemoteWorkingDir()
	} else {
		workingDir = c.resolvePath(workingDir)
	}
	if msg, recordAsFailure := c.guardRemoteShellCommand(command, workingDir); msg != "" {
		if recordAsFailure {
			c.trackRemoteCommand(command, workingDir, msg, false)
		}
		return msg
	}
	result := c.execSSH(remoteBashCommandWithExitMarker(workingDir, command), 600)
	c.trackRemoteCommand(command, workingDir, result, remoteCodingToolOutcome(result) == "success")
	return result
}

func (c *remoteCodingCallbacks) completeRemotePostEditReads() {
	for _, path := range c.remoteFilesMissingPostEditRead() {
		if c.ShouldStop() {
			return
		}
		result := c.sshReadFile(map[string]interface{}{
			"path":  path,
			"limit": float64(200),
		})
		if remoteCodingToolOutcome(result) != "success" {
			log.Printf("[remote-subagent] post-edit read audit failed: path=%q result_tail=%q", compactCodingSubAgentLogText(path, 300), compactRemoteCodingResultTail(result, 800))
		}
	}
}

func compactRemoteCodingResultTail(result string, maxRunes int) string {
	result = compactCodingSubAgentLogText(result, 0)
	if maxRunes <= 0 {
		return result
	}
	runes := []rune(result)
	if len(runes) <= maxRunes {
		return result
	}
	return "..." + string(runes[len(runes)-maxRunes:])
}

func (c *remoteCodingCallbacks) completeRemoteDiffSelfCheck() {
	status, _ := summarizeRemoteDiffSelfCheck(c.filesModified, c.commandsRun, c.lastEditSeq)
	if status != codingSubAgentQualityMissing || c.ShouldStop() {
		return
	}
	workDir := c.defaultRemoteWorkingDir()
	// One dedicated status probe is sufficient and preserves an auditable exit:
	// dirty/untracked Git files produce content, a clean tree is detected as
	// suspicious against the file audit, and a non-Git directory retains Git's
	// explicit fatal diagnostic for the NOT_NEEDED path. A preliminary rev-parse
	// used to return early in non-Git directories, leaving no status/diff evidence.
	result := c.sshBash(map[string]interface{}{
		"command":     remotePostEditDiffSelfCheckCommand,
		"working_dir": workDir,
	})
	if remoteCodingToolOutcome(result) != "success" {
		log.Printf("[remote-subagent] status audit command did not pass (often non-git): result=%q", compactCodingSubAgentLogText(result, 800))
	}
}

const remotePostEditDiffSelfCheckCommand = "git status --porcelain=v1 --untracked-files=all"

func (c *remoteCodingCallbacks) nextRemoteAuditSeq() uint64 {
	if c == nil {
		return 0
	}
	c.eventSeq++
	return c.eventSeq
}

func (c *remoteCodingCallbacks) trackRemoteFileChanged(path string, created bool) {
	if c == nil || strings.TrimSpace(path) == "" {
		return
	}
	seq := c.nextRemoteAuditSeq()
	c.filesModified = append(c.filesModified, path)
	c.fileEdits = append(c.fileEdits, remoteCodingFileAuditEvent{Path: path, Seq: seq})
	if created {
		c.filesCreated = append(c.filesCreated, path)
	}
	if c.firstEditSeq == 0 {
		c.firstEditSeq = seq
	}
	c.lastEditSeq = seq
	c.rememberRemotePathExistence(path, true)
	if c.remoteFileMutationCount(path) > 1 && !c.hasRemoteFileLineBaseline(path) {
		// A repeated mutation without a start-of-turn baseline can never be
		// reconstructed into net line counts from operation diffs. Keep explicit
		// unknown evidence even when the operation itself emitted no DIFF line.
		c.invalidateRemoteFileLineDelta(path)
	}
}

func (c *remoteCodingCallbacks) rememberRemoteToolFileLineDeltas(name string, changes []CodingAgentFileChange) {
	if c == nil || len(changes) == 0 {
		return
	}
	replace := codingToolLineDeltaReplacesFile(name)
	for _, change := range changes {
		if c.hasRemoteFileLineBaseline(change.Path) {
			continue
		}
		if c.remoteFileMutationCount(change.Path) > 1 {
			// A first operation diff is exact net evidence only while it remains
			// the sole mutation. Without a start-of-turn baseline, a second
			// operation cannot be combined into net line counts (the next diff
			// starts from intermediate bytes), so downgrade the evidence instead
			// of presenting stale precision.
			c.invalidateRemoteFileLineDelta(change.Path)
			continue
		}
		if c.hasRemoteFileLineDelta(change.Path) {
			// The mutating tool may already have parsed exact DIFF evidence for
			// this same operation before the deferred tool-finished event fires.
			continue
		}
		c.rememberRemoteFileLineDelta(change.Path, change.Added, change.Removed, change.HasCounts, replace)
	}
}

func (c *remoteCodingCallbacks) remoteFileMutationCount(path string) int {
	if c == nil || len(c.fileEdits) == 0 {
		return 0
	}
	key := remoteFileLineDeltaKey(path)
	count := 0
	for _, edit := range c.fileEdits {
		if subAgentDiffEvidencePathsMatch(edit.Path, key) {
			count++
		}
	}
	return count
}

func (c *remoteCodingCallbacks) invalidateRemoteFileLineDelta(path string) {
	if c == nil {
		return
	}
	key := remoteFileLineDeltaKey(path)
	if key == "" {
		return
	}
	matched := false
	for deltaKey, stat := range c.fileLineDeltas {
		if deltaKey != key && !subAgentDiffEvidencePathsMatch(deltaKey, key) {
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
		c.fileLineDeltas[key] = SubAgentFileDiffStat{Path: c.displayRemoteProjectPath(key), HasCounts: false}
	}
}

func (c *remoteCodingCallbacks) rememberRemoteFileLineDelta(path string, added, removed int, hasCounts, replace bool) {
	path = strings.TrimSpace(path)
	if path == "" || added < 0 || removed < 0 {
		return
	}
	key := strings.ReplaceAll(path, "\\", "/")
	if c.fileLineDeltas == nil {
		c.fileLineDeltas = make(map[string]SubAgentFileDiffStat)
	}
	prev, ok := c.fileLineDeltas[key]
	if replace || !ok {
		c.fileLineDeltas[key] = SubAgentFileDiffStat{Path: c.displayRemoteProjectPath(key), Insertions: added, Deletions: removed, HasCounts: hasCounts}
		return
	}
	c.fileLineDeltas[key] = SubAgentFileDiffStat{
		Path:       c.displayRemoteProjectPath(key),
		Insertions: prev.Insertions + added,
		Deletions:  prev.Deletions + removed,
		HasCounts:  prev.HasCounts && hasCounts,
	}
}

func (c *remoteCodingCallbacks) hasRemoteFileLineDelta(path string) bool {
	if c == nil || len(c.fileLineDeltas) == 0 {
		return false
	}
	key := remoteFileLineDeltaKey(path)
	if _, ok := c.fileLineDeltas[key]; ok {
		return true
	}
	for deltaKey := range c.fileLineDeltas {
		if subAgentDiffEvidencePathsMatch(deltaKey, key) {
			return true
		}
	}
	return false
}

func (c *remoteCodingCallbacks) getRemoteFileLineDeltas() []SubAgentFileDiffStat {
	if c == nil || len(c.fileLineDeltas) == 0 {
		return nil
	}
	out := make([]SubAgentFileDiffStat, 0, len(c.fileLineDeltas))
	for _, stat := range c.fileLineDeltas {
		out = append(out, stat)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func remoteFileLineDeltaKey(path string) string {
	return strings.ReplaceAll(strings.TrimSpace(path), "\\", "/")
}

func (c *remoteCodingCallbacks) displayRemoteProjectPath(path string) string {
	path = remoteFileLineDeltaKey(path)
	if c == nil || c.agent == nil {
		return path
	}
	root := remoteFileLineDeltaKey(c.agent.projectDir)
	if root == "" {
		return path
	}
	if path == root {
		return pathpkg.Base(path)
	}
	prefix := strings.TrimSuffix(root, "/") + "/"
	if strings.HasPrefix(path, prefix) {
		return strings.TrimPrefix(path, prefix)
	}
	return path
}

// captureRemoteFileLineBaseline snapshots the first complete pre-mutation text
// when it is small enough for the preview channel. The final answer later
// compares this baseline with the final remote bytes, so repeated writes report
// net task churn rather than only the last write operation.
func (c *remoteCodingCallbacks) captureRemoteFileLineBaseline(path string) {
	if c == nil {
		return
	}
	key := remoteFileLineDeltaKey(path)
	if key == "" {
		return
	}
	if c.fileLineBaselines != nil {
		if _, exists := c.fileLineBaselines[key]; exists {
			return
		}
		if len(c.fileLineBaselines) >= remoteMaxTrackedBaselineFiles {
			return
		}
	}
	content, available, truncated := c.readRemotePreviewContent(path)
	if !available || truncated || remoteTextExceedsLineDiffCap(content) {
		return
	}
	c.rememberRemoteFileLineBaseline(path, content)
}

// rememberRemoteFileLineBaseline bounds both memory and the number of final
// remote re-reads. A file that misses the budget still has per-operation diff
// evidence or an unavailable-count table row; it must not make the finalizer
// perform unbounded serial SSH reads.
func (c *remoteCodingCallbacks) rememberRemoteFileLineBaseline(path, text string) {
	if c == nil {
		return
	}
	key := remoteFileLineDeltaKey(path)
	if key == "" {
		return
	}
	if c.fileLineBaselines == nil {
		c.fileLineBaselines = make(map[string]remoteFileLineBaseline)
	}
	if _, exists := c.fileLineBaselines[key]; exists {
		return
	}
	if c.remoteFileMutationCount(path) > 0 {
		return
	}
	if len(c.fileLineBaselines) >= remoteMaxTrackedBaselineFiles {
		return
	}
	const maxTrackedBaselineBytes = 16 << 20
	total := len(text)
	for _, baseline := range c.fileLineBaselines {
		total += len(baseline.Text)
	}
	if total <= maxTrackedBaselineBytes {
		c.fileLineBaselines[key] = remoteFileLineBaseline{Path: path, Text: text}
	}
}

func (c *remoteCodingCallbacks) rememberRemoteEmptyFileLineBaseline(path string) {
	c.rememberRemoteFileLineBaseline(path, "")
}

func (c *remoteCodingCallbacks) hasRemoteFileLineBaseline(path string) bool {
	if c == nil || len(c.fileLineBaselines) == 0 {
		return false
	}
	key := remoteFileLineDeltaKey(path)
	if _, ok := c.fileLineBaselines[key]; ok {
		return true
	}
	for baselineKey := range c.fileLineBaselines {
		if subAgentDiffEvidencePathsMatch(baselineKey, key) {
			return true
		}
	}
	return false
}

func remoteTextExceedsLineDiffCap(text string) bool {
	if text == "" {
		return false
	}
	return strings.Count(text, "\n")+1 > codingLineDiffMaxLines
}

func (c *remoteCodingCallbacks) getRemoteNetFileLineDeltas() []SubAgentFileDiffStat {
	if c == nil || len(c.fileLineBaselines) == 0 {
		return nil
	}
	out := make([]SubAgentFileDiffStat, 0, len(c.fileLineBaselines))
	for _, baseline := range c.fileLineBaselines {
		after, available, truncated := c.readRemotePreviewContent(baseline.Path)
		if !available && c.remoteFileMissingAtFinalSweep(baseline.Path) {
			added, removed := codingagent.CountTextLineChanges(baseline.Text, "")
			out = append(out, SubAgentFileDiffStat{Path: c.displayRemoteProjectPath(baseline.Path), Insertions: added, Deletions: removed, Deleted: true, HasCounts: true})
			continue
		}
		if !available || truncated || remoteTextExceedsLineDiffCap(after) {
			// A first complete baseline proves this turn touched the file. If the
			// final remote bytes cannot be diffed, keep explicit unknown evidence
			// rather than dropping the row or preserving stale operation precision.
			out = append(out, SubAgentFileDiffStat{Path: c.displayRemoteProjectPath(baseline.Path), HasCounts: false})
			continue
		}
		added, removed := codingagent.CountTextLineChanges(baseline.Text, after)
		out = append(out, SubAgentFileDiffStat{
			Path:       c.displayRemoteProjectPath(baseline.Path),
			Insertions: added,
			Deletions:  removed,
			HasCounts:  true,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func remoteFileExistenceProbeCommand(path string) string {
	// Split the markers in the shell source so PTY echo of the command itself
	// cannot look like the probe result.
	return "if [ -e " + remoteShellQuote(path) + " ] || [ -L " + remoteShellQuote(path) + " ]; then printf '%s' '__MACLAW_EXI''STS__'; else printf '%s' '__MACLAW_MIS''SING__'; fi"
}

func (c *remoteCodingCallbacks) remoteFileMissingAtFinalSweep(path string) bool {
	if c == nil || strings.TrimSpace(path) == "" {
		return false
	}
	result := c.execSSH(remoteFileExistenceProbeCommand(path), 5)
	if strings.Contains(result, "__MACLAW_MISSING__") {
		return true
	}
	// Missing markers can be absent when SSH itself failed; stay conservative and
	// keep the row unknown rather than inventing a deletion.
	return false
}

func (c *remoteCodingCallbacks) noteRemoteObservedSource(path, source string) {
	if c == nil {
		return
	}
	codingHandoffAccumulateSymbols(&c.observedSymbols, path, source)
}

func (c *remoteCodingCallbacks) hostObservedSymbols() map[string]map[string]struct{} {
	if c == nil {
		return nil
	}
	return codingHandoffCopySymbols(c.observedSymbols)
}

// remoteReadObservedSource is the file text inside a numbered ssh_read_file
// page. Status lines and the truncation trailer are not source.
func remoteReadObservedSource(result string) string {
	var b strings.Builder
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "[remote read_file ") {
			continue
		}
		tab := strings.IndexByte(line, '\t')
		if tab <= 0 {
			continue
		}
		if _, err := strconv.Atoi(line[:tab]); err != nil {
			continue
		}
		b.WriteString(line[tab+1:])
		b.WriteByte('\n')
	}
	return b.String()
}

func (c *remoteCodingCallbacks) trackRemoteFileRead(path string) {
	if c == nil || strings.TrimSpace(path) == "" {
		return
	}
	seq := c.nextRemoteAuditSeq()
	c.filesRead = append(c.filesRead, path)
	c.fileReads = append(c.fileReads, remoteCodingFileAuditEvent{Path: path, Seq: seq})
	if c.firstReadSeq == 0 {
		c.firstReadSeq = seq
	}
}

func (c *remoteCodingCallbacks) remoteExploredBeforeFirstEdit() bool {
	if c == nil || c.firstEditSeq == 0 {
		return true
	}
	return (c.firstReadSeq > 0 && c.firstReadSeq < c.firstEditSeq) || (c.firstSearchSeq > 0 && c.firstSearchSeq < c.firstEditSeq)
}

func (c *remoteCodingCallbacks) trackRemoteCommand(command, workingDir, result string, succeeded bool) {
	if c == nil || strings.TrimSpace(command) == "" {
		return
	}
	seq := c.nextRemoteAuditSeq()
	c.commandsRun = append(c.commandsRun, CodingSubAgentCommandResult{
		Command:    command,
		WorkingDir: workingDir,
		Succeeded:  succeeded,
		Summary:    compactCommandResult(result),
		seq:        seq,
	})
	if !succeeded {
		if !remoteCodingCommandFailureIsDiagnostic(command, result) {
			c.logRemoteCommandFailure(seq, command, workingDir, result)
		}
	}
	if succeeded && isRemoteCodingExplorationCommand(command) {
		search := CodingSubAgentSearchResult{
			Tool:      remoteCodingExplorationToolName(command),
			Query:     compactSubAgentSearchText(command),
			Path:      compactSubAgentPathText(workingDir),
			Succeeded: true,
			Summary:   compactSearchResult(result),
			seq:       seq,
		}
		c.searchesRun = append(c.searchesRun, search)
		if c.firstSearchSeq == 0 && subAgentSearchProvidesExplorationEvidence(search) {
			c.firstSearchSeq = seq
		}
	}
}

func remoteCodingCommandFailureIsDiagnostic(command, result string) bool {
	entry := CodingSubAgentCommandResult{
		Command: command,
		Summary: result,
	}
	// A diff/status probe in a non-Git directory is expected during remote
	// exploration. It remains visible as skipped audit evidence, not an error.
	if subAgentCommandIsSoftNonGitDiffSelfCheckFailure(entry) {
		return true
	}
	// Missing workdir/path on env-check probes (ls/test, or any probe that
	// never ran because cd into working_dir failed) is a valid negative
	// finding, not a hard task failure.
	if subAgentCommandIsSoftInspectionProbeFailure(entry) {
		return true
	}
	return subAgentCommandFailureCanBeResolvedByLaterVerification(entry)
}

func (c *remoteCodingCallbacks) logRemoteCommandFailure(seq uint64, command, workingDir, result string) {
	sessionID := ""
	projectDir := ""
	task := ""
	if c != nil && c.agent != nil {
		sessionID = c.agent.sessionID
		projectDir = c.agent.projectDir
	}
	if c != nil {
		task = compactCodingSubAgentLogText(c.task, 300)
	}
	log.Printf("[remote-subagent] shell command failed: tool=ssh_bash outcome=failed seq=%d session=%q project=%q task=%q workdir=%q command=%q result=%q",
		seq,
		sessionID,
		projectDir,
		task,
		compactCodingSubAgentLogText(workingDir, 300),
		compactCodingSubAgentLogText(command, 500),
		compactCodingSubAgentLogText(result, 800),
	)
}

func (c *remoteCodingCallbacks) trackRemoteSearch(tool, query, path, result string, succeeded bool, toolArgs ...map[string]interface{}) {
	if c == nil || strings.TrimSpace(tool) == "" {
		return
	}
	seq := c.nextRemoteAuditSeq()
	summary := compactSearchResult(result)
	if strings.EqualFold(strings.TrimSpace(tool), "web_search") || strings.EqualFold(strings.TrimSpace(tool), "web_fetch") {
		summary = truncateLocalizationWebAudit(result)
	}
	var args map[string]interface{}
	if len(toolArgs) > 0 {
		args = toolArgs[0]
	}
	fetchOffset, fetchNextOffset, fetchTotalChars, fetchHasMore, fetchRangeKnown := localizationWebFetchPagination(tool, args, result)
	search := CodingSubAgentSearchResult{
		Tool:             strings.TrimSpace(tool),
		Query:            compactSubAgentSearchText(query),
		Path:             compactSubAgentPathText(path),
		Succeeded:        succeeded,
		Summary:          summary,
		FetchOffset:      fetchOffset,
		FetchNextOffset:  fetchNextOffset,
		FetchTotalChars:  fetchTotalChars,
		FetchHasMore:     fetchHasMore,
		FetchRangeKnown:  fetchRangeKnown,
		FetchAuditKnown:  strings.EqualFold(strings.TrimSpace(tool), "web_fetch"),
		FetchResolvedURL: localizationWebFetchResolvedURL(result),
		seq:              seq,
	}
	c.searchesRun = append(c.searchesRun, search)
	if strings.EqualFold(strings.TrimSpace(tool), "web_search") || strings.EqualFold(strings.TrimSpace(tool), "web_fetch") {
		log.Printf("[remote-research] project=%q %s", remoteLocalizationLogProject(c), localizationResearchToolDebugSummary(search))
	}
	if succeeded && c.firstSearchSeq == 0 && subAgentSearchProvidesExplorationEvidence(search) {
		c.firstSearchSeq = seq
	}
}

func isRemoteCodingExplorationCommand(command string) bool {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	if normalized == "" {
		return false
	}
	for _, segment := range shellCommandSegments(normalized) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		name := commandNameBase(segment[0])
		switch name {
		case "codegraph":
			if len(segment) >= 2 && (segment[1] == "explore" || segment[1] == "node") {
				return true
			}
		case "rg", "ripgrep", "grep":
			return true
		case "git":
			if len(segment) >= 2 && segment[1] == "grep" {
				return true
			}
		}
	}
	return false
}

func remoteCodingExplorationToolName(command string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(command), " "))
	for _, segment := range shellCommandSegments(normalized) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		name := commandNameBase(segment[0])
		if name == "git" && len(segment) >= 2 && segment[1] == "grep" {
			return "git grep"
		}
		switch name {
		case "codegraph", "rg", "ripgrep", "grep":
			return name
		}
	}
	return "ssh_bash"
}

func (c *remoteCodingCallbacks) trackRemoteTaskCheckResult(result string) {
	command, workingDir := remoteCodingTaskStatusCommandAndWorkingDir(result)
	if command == "" {
		return
	}
	if !remoteCodingTaskStatusCompleted(result) && remoteCodingToolOutcome(result) == "success" {
		return
	}
	c.trackRemoteCommand(command, workingDir, result, remoteCodingToolOutcome(result) == "success" && remoteCodingTaskStatusCompletedSuccessfully(result))
}

func remoteCodingTaskStatusCommand(result string) string {
	for _, line := range remoteCodingTaskHeaderLines(result) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(line), "command:") {
			continue
		}
		return strings.TrimSpace(strings.TrimPrefix(line, line[:len("command:")]))
	}
	return ""
}

func remoteCodingTaskStatusCommandAndWorkingDir(result string) (string, string) {
	return remoteCodingCommandAndWorkingDir(remoteCodingTaskStatusCommand(result))
}

func remoteCodingCommandAndWorkingDir(command string) (string, string) {
	command = strings.TrimSpace(command)
	fields := shellCommandFields(command)
	if len(fields) < 4 || normalizeShellCommandToken(fields[0]) != "cd" {
		return command, ""
	}
	dirIndex := 1
	if fields[dirIndex] == "--" {
		dirIndex++
	}
	if dirIndex >= len(fields)-2 || fields[dirIndex] == "" || normalizeShellCommandToken(fields[dirIndex+1]) != "&&" {
		return command, ""
	}
	rest := strings.TrimSpace(strings.Join(fields[dirIndex+2:], " "))
	if rest == "" {
		return command, ""
	}
	return rest, fields[dirIndex]
}

func remoteCodingTaskStatusCompleted(result string) bool {
	for _, line := range remoteCodingTaskHeaderLines(strings.ToLower(result)) {
		status, ok := remoteCodingToolResultLineFieldValue(strings.TrimSpace(line), "status")
		if ok && (status == "completed" || status == "failed" || status == "killed" || status == "cancelled" || status == "error") {
			return true
		}
	}
	return false
}

func remoteCodingTaskStatusCompletedSuccessfully(result string) bool {
	lower := strings.ToLower(result)
	hasCompleted := false
	hasExitZero := false
	for _, line := range remoteCodingTaskHeaderLines(lower) {
		line = strings.TrimSpace(line)
		if status, ok := remoteCodingToolResultLineFieldValue(line, "status"); ok && status == "completed" {
			hasCompleted = true
		}
		if value, ok := remoteCodingToolResultLineFieldValue(line, "exit_code", "exit"); ok && remoteCodingExitCodeValueIsZero(value) {
			hasExitZero = true
		}
	}
	return hasCompleted && hasExitZero
}

func remoteCodingTaskHeaderLines(result string) []string {
	lines := strings.Split(result, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(strings.ToLower(line))
		if strings.HasPrefix(trimmed, "--- latest log") || strings.HasPrefix(trimmed, "--- log") {
			return lines[:i]
		}
	}
	return lines
}

// --- LoopCallbacks Implementation ---

const remoteMaxTrackedBaselineFiles = 32

type remoteFileLineBaseline struct {
	Path string
	Text string
}

type remoteCodingCallbacks struct {
	agent       *RemoteCodingSubAgent
	task        string
	taskContext string
	// contextMeter reconciles provider prompt counts with the outbound
	// estimate; some providers report only the incremental input leg.
	contextMeter outboundContextMeter

	workspaceWasEmptyAtStart bool
	// qualityGateEnabled is resolved once for this turn. Nil means the caller
	// did not resolve it, so the outcome reads the current setting.
	qualityGateEnabled *bool
	// iterationExtensions counts in-place budget refills for this task.
	iterationExtensions int
	// iterationWaveSize is the largest budget this task has already been given.
	// A later read of the parent loop can raise it. It cannot shrink the task
	// when the next message restores a smaller limit.
	iterationWaveSize int

	eventSeq       uint64
	firstReadSeq   uint64
	firstSearchSeq uint64
	firstEditSeq   uint64
	lastEditSeq    uint64
	filesModified  []string
	filesCreated   []string
	filesRead      []string
	// observedSymbols is keyed by the slash path ssh_read_file opened.
	// Values are identifier tokens from the numbered source lines, not the
	// PTY trailer.
	observedSymbols   map[string]map[string]struct{}
	fileEdits         []remoteCodingFileAuditEvent
	fileReads         []remoteCodingFileAuditEvent
	fileLineDeltas    map[string]SubAgentFileDiffStat
	fileLineBaselines map[string]remoteFileLineBaseline

	// Wave-stall gate state, mirroring the local codingSubAgentCallbacks.
	// waveEditWatermark pairs the edit-event count with its sequence at the
	// last budget boundary; a boundary crossed with both unchanged means the
	// whole wave wrote nothing on the remote workspace.
	waveEditWatermark        int
	waveEditSeqWatermark     uint64
	wrapUpWaveGranted        bool
	refusedByMutationStall   bool
	exploreWrapUpWaveGranted bool
	refusedByExplorationStall bool
	waveFileReadsWatermark    int
	waveUniqueFilesWatermark  int
	waveSearchesWatermark     int
	waveWebDocsWatermark      int
	waveCommandsWatermark     int
	waveCompactionsWatermark  int
	lastMutationWaveIteration int
	pendingExtensionGuidance string
	// knownExisting records probed paths: true if a read/write proved the file
	// exists, false if a lookup proved it is absent. A missing key means
	// unprobed and must not be treated as a new-file exemption.
	knownExisting         map[string]bool
	commandsRun           []CodingSubAgentCommandResult
	searchesRun           []CodingSubAgentSearchResult
	recalledExperienceIDs []string
	localization          codingSubAgentLocalizationState

	// Local workbench extensions (skills / MCP) for full remote coding env.
	localExtSelected bool
	localExtSkills   []codingSubAgentSkillMatch
	localExtMCP      []codingSubAgentMCPToolMatch
	dynamicSurface   *codingDynamicSurface
	// See codingSubAgentCallbacks.dynamicLifecycleRelay. It stays nil until a
	// separately reviewed remote callback composition is actually qualified.
	dynamicLifecycleRelay *codingBoundDynamicRequestLifecycleRelay
	// llmLeaseSlot tracks the foreground scheduler lease for this round.
	// See codingSubAgentCallbacks.llmLeaseSlot.
	llmLeaseSlot *codingLLMLeaseSlot
	// See codingSubAgentCallbacks.llmReplanRevision. Local and remote Coding
	// share this host-owned watermark so steering retires predecessor surfaces.
	llmReplanRevision atomic.Int64
	// See codingSubAgentCallbacks.llmSteerRevision: combined replan+supplement
	// watermark used by finalization sealing.
	llmSteerRevision atomic.Int64

	// spilledToolResultReader is set when a tool result or call arguments were
	// spilled. The next request renders read_tool_result so the model can page
	// the original.
	spilledToolResultReader atomic.Bool
	argumentSpills          argumentSpillNotes
	compactor               *SubAgentCompactor

	// Remote maintains a separate S0 compatibility belt: SSH/workdir names
	// must never be admitted from local request-surface state or vice versa.
	staticCompatibilitySurfaceMu sync.RWMutex
	staticCompatibilitySurface   map[string]struct{}
	staticCompatibilityRevision  uint64
	staticCompatibilityLast      codingStaticCompatibilitySurfaceObservation
	// This S0.5 terminal bit is only a local ambiguous-delivery containment
	// fence, never SSH/provider correlation or durable authorization.
	staticCompatibilityQuarantined bool
	// See codingSubAgentCallbacks.staticCompatibilityEpoch. This is an
	// in-process replacement fence for the remote legacy belt, never a remote
	// SSH/provider correlation value or durable authorization token.
	staticCompatibilityEpoch string

	// dispatcherOnce builds the Phase 2 pilot ToolDispatcher at most once per
	// callback; dispatcher stays nil unless MACLAW_TOOL_DISPATCHER=on.
	dispatcherOnce sync.Once
	dispatcher     *agent.NameDispatcher

	// Agent-internal Claude Code / Codex-style step checklist for this turn.
	todos codingAgentTodoState
}

type remoteCodingFileAuditEvent struct {
	Path string
	Seq  uint64
}

// tryAttachQualifiedDynamicLifecycleRelay mirrors the local callback boundary.
// Remote SSH identity never contributes to this decision: only a verified
// semantic ingress plus an app-owned reviewed qualification could attach the
// future S1-C lifecycle owner. Today qualification is disabled, so this leaves
// the S0.5 remote static belt unchanged.
func (c *remoteCodingCallbacks) tryAttachQualifiedDynamicLifecycleRelay() {
	if c == nil || c.agent == nil || c.agent.handler == nil || c.agent.dynamicInvocationIdentity == nil {
		return
	}
	// Remote Coding remains on the S0.5 compatibility belt until its own SSH
	// transport binding and receipt contract are qualified.  E3/E4 may install
	// the package-internal rehearsal override, which intentionally exercises
	// parity without opening the production remote path.
	if codingDynamicProductionAdapterQualificationOverride == nil {
		return
	}
	c.dynamicLifecycleRelay = newQualifiedCodingBoundDynamicRequestLifecycleRelay(c.agent.handler, c.agent.dynamicInvocationIdentity, c.agent.cfg)
}

func (c *remoteCodingCallbacks) GetLLMConfig() corelib.MaclawLLMConfig {
	if c == nil || c.agent == nil {
		return corelib.MaclawLLMConfig{}
	}
	return c.agent.cfg
}

func (c *remoteCodingCallbacks) RefreshLLMAuth(ctx context.Context) (corelib.MaclawLLMConfig, bool) {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	prev := c.agent.cfg
	next := c.agent.handler.refreshLLMConfigAfterTokenErrorCtx(ctx, c.agent.cfg)
	c.agent.cfg = applyLLMAuthKey(c.agent.cfg, next)
	return c.agent.cfg, llmAuthKeyRotated(prev, c.agent.cfg)
}

// RouteTurn applies the reasoning route to the coding task's start-time
// snapshot. Remote coding must follow the same isolation rule as local coding:
// a route may replace the final request model, but it may not re-resolve the
// general assistant configuration midway through the task.
func (c *remoteCodingCallbacks) RouteTurn(userText string) (corelib.MaclawLLMConfig, agent.RouteDecision, bool) {
	cfg := c.GetLLMConfig()
	decision := agent.RouteDecision{
		TaskType: string(llm.TaskReasoning),
		Model:    cfg.Model,
		Provider: cfg.ProviderName,
		Source:   "primary",
		Reason:   "remote coding subagent",
		Applied:  true,
	}
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return cfg, decision, true
	}
	h := c.agent.handler
	// See the local RouteTurn: a review-model child is not a Hub workload upgrade.
	if cfg.RouteSource == codingReviewModelRoute || c.agent.reviewModelLocked {
		decision.Reason = "remote coding subagent; review model kept"
		return cfg, decision, true
	}
	if isHubManagedTurnConfig(h, cfg) {
		var loopCtx *LoopContext
		if c.agent != nil {
			loopCtx = c.agent.loopCtx
		}
		cfg = attachHubWorkloadHints(cfg, llm.TaskReasoning, loopCtx)
		decision.Model = cfg.Model
		decision.Provider = cfg.ProviderName
		decision.Reason = "remote coding subagent; hub-managed skip desktop cost-route"
		c.agent.cfg = cfg
		return cfg, decision, true
	}
	if cfg.RouteSource == mcpCallerModelRoute {
		decision.Reason = "remote coding subagent; caller model kept"
		return cfg, decision, true
	}
	if h.app == nil || h.app.ohModules.modelRouter == nil {
		return cfg, decision, true
	}
	routed := h.routeCodingLLMConfig(llm.TaskReasoning, cfg)
	if routed.Model != "" {
		cfg = routed
		decision.Model = cfg.Model
		decision.Provider = cfg.ProviderName
		if h.app.ohModules.modelRouter.HasRoute(llm.TaskReasoning) {
			decision.Source = "route"
			decision.Reason = "remote coding subagent → reasoning route"
		}
	}
	c.agent.cfg = cfg
	return cfg, decision, true
}

func (c *remoteCodingCallbacks) GetMaxIterations() int {
	if c != nil && c.agent != nil && c.agent.nestDepth > 0 {
		role := c.agent.role
		if role == "" {
			role = codingRoleWorker
		}
		return config.EffectiveMaxIterations(codingSpawnRoleMaxIterations(role))
	}
	// The root remote coding task is a user-facing agent turn. Honor the same
	// configurable budget as the other agent surfaces instead of hard-capping it
	// at 50: the workflow creates loopCtx from "Agent 最大推理轮数".
	n := config.EffectiveMaxIterations(0)
	fromLoop := false
	if c != nil && c.agent != nil && c.agent.loopCtx != nil && c.agent.loopCtx.MaxIterations() > 0 {
		n = config.EffectiveMaxIterations(c.agent.loopCtx.MaxIterations())
		fromLoop = true
	}
	if c == nil {
		return n
	}
	if fromLoop {
		if n < c.iterationWaveSize {
			return c.iterationWaveSize
		}
		c.iterationWaveSize = n
		return n
	}
	// No root loop context is normally only possible in lightweight tests or
	// bootstrap error paths. Keep the fallback consistent with the global agent
	// setting's default rather than reintroducing a hidden remote-only cap.
	if c.iterationWaveSize > n {
		return c.iterationWaveSize
	}
	return n
}

// ExtendIterationBudget keeps the remote coding conversation and adds another
// iteration wave in this same loop. Only the round count grows. Nested
// children keep their small role budget per wave but continue in the same
// loop without a wave bound, like the local callbacks: an explorer dying at
// 64 mid-research and making the operator re-send 继续 over and over is the
// pain these waves replace. A cancelled child, a cancelled parent loop, and
// a turn that never called a tool stop. The child context is checked first:
// a live parent loop must not hide a cancelled child.
//
// The same mutation-stall gate as the local callbacks applies to root
// worker turns (the remote contract surface is the role, not a task kind):
// rotating remote read-only commands (git status / rg / ssh_read_file
// variants) succeed on every call, so the loop's failure-driven breakers
// never see them. The first stalled boundary is converted into a small
// wrap-up wave that carries a change-or-report directive; the next stalled
// boundary gets nothing.
func (c *remoteCodingCallbacks) ExtendIterationBudget(used, toolCalls int) int {
	if c == nil || c.agent == nil || toolCalls <= 0 {
		return 0
	}
	if c.agent.executionCtx != nil && c.agent.executionCtx.Err() != nil {
		return 0
	}
	if c.agent.loopCtx != nil && c.agent.loopCtx.IsCancelled() {
		return 0
	}
	// The refill size is settled before the stall gate consumes anything: a
	// host that cannot grant a wave must not spend the one-shot wrap-up.
	extra := c.GetMaxIterations()
	if extra <= 0 {
		return 0
	}
	stalled, wrapUp := c.remoteMutationStalledWave()
	if stalled {
		if !wrapUp {
			log.Printf("[remote-coding] wave refused: no workspace mutation in %d iterations and the wrap-up wave was already spent (wave %d)", used, c.iterationExtensions+1)
			c.refusedByMutationStall = true
			return 0
		}
		log.Printf("[remote-coding] wave %d produced no workspace mutation in %d iterations; granting one wrap-up wave with a change-or-report directive", c.iterationExtensions+1, used)
		c.wrapUpWaveGranted = true
		c.pendingExtensionGuidance = codingSubAgentWrapUpDirectiveForLang(c.remoteResponseLanguage(), used)
		extra = codingSubAgentWrapUpWaveIterations
	} else if expStalled, expWrapUp, filesReadCount := c.remoteExplorationStalledWave(used); expStalled {
		if !expWrapUp {
			log.Printf("[remote-coding] wave refused: read-only exploration saturated after %d iterations (%d unique files) and the wrap-up wave was already spent (wave %d)", used, filesReadCount, c.iterationExtensions+1)
			c.refusedByExplorationStall = true
			return 0
		}
		log.Printf("[remote-coding] wave %d exploration saturated after %d iterations (%d unique files); granting one wrap-up wave with a synthesize-and-report directive", c.iterationExtensions+1, used, filesReadCount)
		c.exploreWrapUpWaveGranted = true
		c.pendingExtensionGuidance = codingSubAgentExploreWrapUpDirectiveForLang(c.remoteResponseLanguage(), used, filesReadCount)
		extra = codingSubAgentWrapUpWaveIterations
	} else {
		if len(c.fileEdits) != c.waveEditWatermark || c.lastEditSeq != c.waveEditSeqWatermark {
			c.lastMutationWaveIteration = used
		}
		c.noteRemoteWaveMutated()
	}
	c.iterationExtensions++
	log.Printf("[remote-coding] iteration budget spent after %d iterations; same task continues with %d more (wave %d)", used, extra, c.iterationExtensions)
	return extra
}

// remoteMutationStalledWave mirrors codingSubAgentCallbacks.mutationStalledWave
// for the remote audit ledger: the edit-event count and its sequence are the
// two numbers a wave of remote writes necessarily moves. Read-only contracts
// are exempt — explorer and reviewer roles, a read-only inquiry, an
// operational run, and nested children with their documented bound-free
// waves.
// remoteExpectsMutation reports whether this remote coding task contract
// expects workspace writes (root worker tasks only; explorer/reviewer,
// read-only inquiries, operational runs, and nested children are exempt).
func (c *remoteCodingCallbacks) remoteExpectsMutation() bool {
	if c == nil || c.agent == nil {
		return false
	}
	if c.agent.nestDepth > 0 {
		return false
	}
	if c.agent.readOnlyInquiry || c.agent.operationalRequest {
		return false
	}
	switch c.agent.role {
	case "", codingRoleWorker:
		return true
	default:
		return false
	}
}

func (c *remoteCodingCallbacks) remoteMutationStalledWave() (stalled, wrapUp bool) {
	if !c.remoteExpectsMutation() {
		return false, false
	}
	stalled = len(c.fileEdits) == c.waveEditWatermark && c.lastEditSeq == c.waveEditSeqWatermark
	return stalled, stalled && !c.wrapUpWaveGranted
}

// remoteExplorationStalledWave mirrors codingSubAgentCallbacks.explorationStalledWave
// for remote non-mutation roles (explorer/reviewer/read-only inquiry/operational)
// and nested remote children.
func (c *remoteCodingCallbacks) remoteExplorationStalledWave(used int) (stalled, wrapUp bool, filesReadCount int) {
	if c == nil || c.remoteExpectsMutation() {
		return false, false, 0
	}
	mutated := len(c.fileEdits) != c.waveEditWatermark || c.lastEditSeq != c.waveEditSeqWatermark
	filesReadCount = len(uniqueSortedSubAgentStrings(c.filesRead))
	newFiles := filesReadCount - c.waveUniqueFilesWatermark
	if newFiles < 0 {
		newFiles = 0
	}
	if newWebDocs := uniqueCodingWebDocsCount(c.searchesRun) - c.waveWebDocsWatermark; newWebDocs > 0 {
		newFiles += newWebDocs
	}
	readCalls := len(c.fileReads) - c.waveFileReadsWatermark
	if readCalls < 0 {
		readCalls = 0
	}
	searchCalls := len(c.searchesRun) - c.waveSearchesWatermark
	if searchCalls < 0 {
		searchCalls = 0
	}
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
	stalled, wrapUp = explorationWaveIsStalled(explorationWaveStats{
		idleIterations:    idleIterations,
		waveExtensions:    c.iterationExtensions,
		mutated:           mutated,
		readSearchCalls:   readCalls + searchCalls,
		newUniqueFiles:    newFiles,
		newUniqueCommands: newCmds,
		compactionsInWave: compactionsInWave,
		wrapUpGranted:     c.exploreWrapUpWaveGranted,
	})
	return stalled, wrapUp, filesReadCount
}

// noteRemoteWaveMutated advances the watermark after a wave that wrote
// something, so the next boundary judges only the work done since this one.
func (c *remoteCodingCallbacks) noteRemoteWaveMutated() {
	if c == nil {
		return
	}
	c.waveEditWatermark = len(c.fileEdits)
	c.waveEditSeqWatermark = c.lastEditSeq
	c.wrapUpWaveGranted = false
	c.exploreWrapUpWaveGranted = false
	c.waveFileReadsWatermark = len(c.fileReads)
	c.waveUniqueFilesWatermark = len(uniqueSortedSubAgentStrings(c.filesRead))
	c.waveSearchesWatermark = len(c.searchesRun)
	c.waveWebDocsWatermark = uniqueCodingWebDocsCount(c.searchesRun)
	c.waveCommandsWatermark = uniqueCodingCommandsCount(c.commandsRun)
	if c.compactor != nil {
		c.waveCompactionsWatermark = c.compactor.compactionCount
	}
}

// IterationExtensionGuidance hands the loop the wrap-up directive right after
// the stalled wave's refill was granted. One-shot, like the local callbacks.
func (c *remoteCodingCallbacks) IterationExtensionGuidance() string {
	if c == nil {
		return ""
	}
	note := c.pendingExtensionGuidance
	c.pendingExtensionGuidance = ""
	return strings.TrimSpace(note)
}

// IterationRefusalReport supplies the one-shot tool-less closing prompt and
// distinct error code when the remote mutation-stall or exploration-stall gate
// refuses further waves.
func (c *remoteCodingCallbacks) IterationRefusalReport(used, _ int) (prompt, errText string) {
	if c == nil {
		return "", ""
	}
	if c.refusedByMutationStall {
		return codingSubAgentStallReportPromptForLang(c.remoteResponseLanguage(), used), formatCodingMutationStalledError(used)
	}
	if c.refusedByExplorationStall {
		filesReadCount := len(uniqueSortedSubAgentStrings(c.filesRead))
		return codingSubAgentExploreStallReportPromptForLang(c.remoteResponseLanguage(), used, filesReadCount), formatCodingExplorationStalledError(used)
	}
	return "", ""
}

func (c *remoteCodingCallbacks) BuildSystemPrompt(userText string, isFirstTurn bool) string {
	prompt := c.buildSystemPromptBody(userText, isFirstTurn)
	return agent.AppendResponseLanguageRules(prompt, c.remoteResponseLanguage())
}

// remoteResponseLanguage resolves the interface language for the remote coding
// subagent's user-facing summary.
func (c *remoteCodingCallbacks) remoteResponseLanguage() string {
	if c == nil || c.agent == nil {
		return ""
	}
	if c.agent.loopCtx != nil && strings.TrimSpace(c.agent.loopCtx.Lang) != "" {
		return strings.TrimSpace(c.agent.loopCtx.Lang)
	}
	if c.agent.handler != nil {
		return c.agent.handler.promptResponseLanguage(c.agent.loopCtx)
	}
	return ""
}

func (c *remoteCodingCallbacks) buildSystemPromptBody(userText string, isFirstTurn bool) string {
	// See the local callback: remote HTTP/SSE has the same missing
	// transport-owned correlation, so the model must see a prompt that exactly
	// matches the filtered request surface rather than the richer direct-host
	// SSH surface returned by BuildTools.
	phaseSource := userText
	if c != nil && !isGoalSystemContinuation(phaseSource) && isGoalSystemContinuation(c.task) {
		phaseSource = c.task
	}
	if c != nil && !isGoalSystemContinuation(phaseSource) && isGoalSystemContinuation(c.taskContext) {
		phaseSource = c.taskContext
	}
	if goalContinuationPhase(phaseSource) == "plan" && c.usesUncorrelatedStaticCompatibilityModelSurface() {
		var planned strings.Builder
		planned.WriteString(goalContinuationPhaseSection(phaseSource))
		planned.WriteString("你是目标规划器。本轮唯一交付是 goal(action=\"plan\")。不要修改远程文件。\n")
		return planned.String()
	}
	if c.usesUncorrelatedStaticCompatibilityModelSurface() {
		prompt := buildUncorrelatedRemoteCodingCompatibilityPrompt(c)
		if section := goalContinuationPhaseSection(phaseSource); section != "" {
			prompt = section + prompt
		}
		return prompt
	}
	projectDir, workDir, taskContext := "", "", ""
	nestDepth := 0
	role := codingRoleWorker
	if c != nil {
		taskContext = c.taskContext
		if c.agent != nil {
			projectDir = c.agent.projectDir
			workDir = c.agent.workDir
			nestDepth = c.agent.nestDepth
			if c.agent.role != "" {
				role = c.agent.role
			}
		}
	}
	phaseSource = userText
	if c != nil && strings.TrimSpace(c.taskContext) != "" {
		phaseSource += "\n" + c.taskContext
	}
	if goalContinuationPhase(phaseSource) == "plan" {
		var planned strings.Builder
		planned.WriteString(goalContinuationPhaseSection(phaseSource))
		planned.WriteString("你是目标规划器。本轮唯一交付是 goal(action=\"plan\")。不要修改远程文件。\n")
		if projectDir != "" || workDir != "" {
			planned.WriteString(fmt.Sprintf("\n## 环境信息\n- 远程项目目录: %s\n- 工作目录: %s\n", projectDir, workDir))
		}
		return planned.String()
	}
	var prompt string
	inspectionRole := nestDepth > 0 && (role == codingRoleExplorer || role == codingRoleReviewer)
	if nestDepth > 0 {
		prompt = "## Nested remote coding subagent\n"
		if inspectionRole {
			prompt += remoteCodingSpawnRolePromptHint(role) + "\n\n"
			prompt += buildRemoteInspectionRoleSystemPrompt(projectDir, workDir, role, taskContext)
		} else {
			prompt += buildRemoteNestedFullCodingEnvironmentPromptPreamble()
			prompt += buildRemoteCodingSystemPrompt(projectDir, workDir, taskContext)
		}
	} else if c != nil && c.agent != nil && c.agent.readOnlyInquiry {
		prompt = buildRemoteInquirySystemPrompt(projectDir, workDir)
	} else if c != nil && c.agent != nil && c.agent.operationalRequest {
		prompt = buildRemoteOperationalSystemPrompt(projectDir, workDir, normalizeCodingOperationalAcceptance(c.agent.operationalAcceptance))
	} else {
		prompt = buildRemoteFullCodingEnvironmentPromptPreamble() + buildRemoteCodingSystemPrompt(projectDir, workDir, taskContext)
	}
	// In-agent plan/checklist (not workbench multi-task orchestration).
	// A host goal turn is recorded with goal, not todo_write.
	goalTurn := goalContinuationPhase(phaseSource) != ""
	if !inspectionRole && !goalTurn && !(c != nil && c.agent != nil && (c.agent.readOnlyInquiry || c.agent.operationalRequest)) {
		prompt += codingAgentTodoPromptSection
		prompt += codingAgentTodoControlPlanePromptSection
	}

	// Inject knowledge from coding experience store + general knowledge store.
	if c != nil {
		if sections := c.buildRemoteKnowledgePromptSections(); sections != "" {
			prompt += sections
		}
	}
	// Dynamic local extensions are a request-surface capability, not prompt
	// decoration. Until the durable identity/catalog/plan path is ready, do not
	// enumerate candidates the model cannot invoke.
	if !inspectionRole && c != nil && !(c.agent != nil && (c.agent.readOnlyInquiry || c.agent.operationalRequest)) {
		if c.codingDynamicCapabilityPromptAvailable() {
			prompt += "\n## 本地扩展能力\n远程改码通过 SSH 工具完成；本机 Skill / MCP 会作为本轮受限别名出现，用于文档、浏览器自动化等辅助能力。\n"
			c.ensureLocalWorkbenchExtensions()
			if section := buildCodingSubAgentSkillSection(c.localExtSkills); section != "" {
				prompt += section
			}
			if section := buildCodingSubAgentMCPSection(c.localExtMCP); section != "" {
				prompt += section
			}
		} else {
			prompt += codingDynamicCapabilityUnavailableNotice()
		}
	}
	if c != nil && c.agent != nil && c.agent.highRiskApproval != nil && c.agent.highRiskApproval.highRiskApproved() {
		prompt += codingShellGrantPrompt(c.agent.handler, c.agent.taskPermissionOwnerID(), true, c.agent.highRiskApproval.pathApproved())
	}
	if c != nil && !c.remoteQualityGateEnabled() {
		prompt = relaxCodingPromptForDisabledQualityGate(prompt)
	}
	if section := goalContinuationPhaseSection(phaseSource); section != "" {
		prompt = section + prompt
	}
	return prompt
}

func (c *remoteCodingCallbacks) usesUncorrelatedStaticCompatibilityModelSurface() bool {
	// A runtime-bound remote attempt has the same request/call correlation
	// contract as the normal Coding agent.  Keep the conservative compatibility
	// surface only for unverified/legacy callers (tests and stale transports).
	// This is deliberately a host-owned fact, never inferred from task wording
	// or the SSH session ID.
	return c != nil && (c.agent == nil || !c.agent.correlatedRemoteExecution)
}

// trajectoryToolSurfaceSnapshot is audit-only. It must not call
// BuildToolsForModelRequest because that method advances the callback-local
// replacement revision; RunLoop alone owns real request rendering.
func (c *remoteCodingCallbacks) trajectoryToolSurfaceSnapshot(userText string) []map[string]interface{} {
	tools := c.BuildTools(userText)
	if c.usesUncorrelatedStaticCompatibilityModelSurface() {
		return filterUncorrelatedCodingStaticCompatibilityEffects(codingStaticCompatibilityHostRemote, tools)
	}
	return tools
}

func buildUncorrelatedRemoteCodingCompatibilityPrompt(c *remoteCodingCallbacks) string {
	projectDir, workDir, taskContext := "", "", ""
	includeTodo := true
	if c != nil {
		taskContext = c.taskContext
		if c.agent != nil {
			projectDir = c.agent.projectDir
			workDir = c.agent.workDir
			if c.agent.readOnlyInquiry || (c.agent.nestDepth > 0 &&
				(c.agent.role == codingRoleExplorer || c.agent.role == codingRoleReviewer)) {
				includeTodo = false
			}
		}
	}
	var b strings.Builder
	b.WriteString(`# Remote Coding compatibility mode

This request is running on the temporary uncorrelated Coding compatibility surface. Use only the definitions actually included with this request.

## Available posture
- Gather remote repository evidence with read-only definitions that are present (for example ssh_read_file, ssh_list_dir, ssh_check_task, code_navigation, and approved knowledge/research lookups).
- If the project has .codegraph/, use code_navigation for structure, symbols, and call edges. A text search that already returned lines is evidence; use those lines and do not repeat that search.
- Do not claim that a remote file was changed, a remote command was run, a child was delegated, or structured localization was submitted: those operations are not available on this request surface.
`)
	if c != nil && (isGoalSystemContinuation(c.task) || isGoalSystemContinuation(c.taskContext)) {
		b.WriteString("- This turn reports the host goal. Call the goal action named above. Do not replace that call with a written plan.\n")
	} else {
		b.WriteString("- For an implementation or operational request, inspect the code, explain the temporary safe-mode blocker, and produce a concrete next-step plan for a correlation-bound execution workflow. Do not repeatedly try unavailable operations.\n")
	}
	if includeTodo {
		if c != nil && (isGoalSystemContinuation(c.task) || isGoalSystemContinuation(c.taskContext)) {
			b.WriteString(`- goal updates the host goal for this session and does not write the remote workspace. After the current step, call goal(action="step"); if this read-only surface cannot finish the step, call goal(action="step", status="failed") or goal(action="fail").
- todo_write, when listed, is only the checklist. Preserve its expected_revision and expected_version values exactly; a stale result means re-read the current state rather than retrying the old payload.
`)
		} else {
			b.WriteString(`- todo_write is the only mutable control-plane operation. Use it only when it is listed, and preserve its expected_revision and expected_version values exactly; a stale result means re-read the current state rather than retrying the old payload.
`)
		}
	}
	if strings.TrimSpace(projectDir) != "" || strings.TrimSpace(workDir) != "" {
		b.WriteString(fmt.Sprintf("\n## Environment\n- Remote project directory: %s\n- Working directory: %s\n", projectDir, workDir))
	}
	if strings.TrimSpace(taskContext) != "" {
		b.WriteString("\n## Task context\n")
		b.WriteString(taskContext)
		b.WriteString("\n")
	}
	return b.String()
}

func (c *remoteCodingCallbacks) ensureLocalWorkbenchExtensions() {
	if c == nil || c.localExtSelected {
		return
	}
	c.localExtSelected = true
	// Remote compatibility callbacks do not own a verified local task scope or
	// host-admitted dynamic binding set. Calling the generic selectors here
	// would turn a remote request into an all-catalog discovery path. Keep the
	// extension surface empty until a correlated host plan is explicitly
	// supplied through localWorkbenchCallbacks.
	c.localExtSkills = nil
	c.localExtMCP = nil
}

func (c *remoteCodingCallbacks) localWorkbenchCallbacks() *codingSubAgentCallbacks {
	if c == nil || c.agent == nil {
		return nil
	}
	c.ensureLocalWorkbenchExtensions()
	sa := &CodingSubAgent{handler: c.agent.handler, fullEnvironment: true}
	return &codingSubAgentCallbacks{
		subagent:            sa,
		task:                &TaskItem{Index: 1, Title: c.task, Description: c.task},
		matchedSkills:       c.localExtSkills,
		matchedMCPTools:     c.localExtMCP,
		dynamicSurface:      c.dynamicSurface,
		scopeBasedSelection: true,
	}
}

func (c *remoteCodingCallbacks) BuildTools(userText string) []map[string]interface{} {
	if c.dynamicLifecycleRelaySnapshot() != nil && !codingDynamicKillSwitchClosed() {
		return nil
	}
	tools := remoteCodingToolDefinitions()
	tools = append(tools, buildCodeNavigationToolDefinition())
	if c == nil || codingTaskNeedsLocalization(strings.TrimSpace(c.task+"\n"+c.taskContext)) {
		tools = append(tools, buildReportLocalizationToolDefinition())
	}
	if c == nil {
		// Keep the callback contract nil-safe. This is used by lightweight
		// prompt/tool-surface checks before a concrete remote agent is bound.
		return cloneCodingSubAgentToolDefinitions(append(tools, buildRemoteCodingFullEnvExtraToolDefinitions()...))
	}
	// Append knowledge search tools when stores are available.
	if c != nil && c.agent != nil && c.agent.codingKB != nil {
		tools = append(tools, codingKnowledgeSearchToolDef())
	}
	if c != nil && c.agent != nil && c.agent.generalKB != nil {
		tools = append(tools, knowledgeSearchToolDef(), knowledgeImageSearchToolDef(), knowledgeSaveToolDef())
		tools = appendCodingDataOntologyTools(tools)
	}
	if c != nil && c.agent != nil && c.agent.memoryStore != nil {
		tools = append(tools, memorySearchToolDef())
	}
	if goalContinuationPhase(c.task) == "plan" || goalContinuationPhase(c.taskContext) == "plan" {
		filtered := filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostRemote, filterGoalPlanPhaseTools(tools))
		return cloneCodingSubAgentToolDefinitions(c.appendExposedGoalTool(filtered))
	}
	if c.agent != nil && c.agent.readOnlyInquiry {
		filtered := filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostRemote, filterRemoteCodingInquiryTools(tools))
		return cloneCodingSubAgentToolDefinitions(c.appendExposedGoalTool(filtered))
	}
	if c.agent != nil && c.agent.operationalRequest {
		filtered := filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostRemote, filterRemoteCodingOperationalTools(tools))
		return cloneCodingSubAgentToolDefinitions(c.appendExposedGoalTool(filtered))
	}
	// Full workbench extras (local research helpers) available during remote coding too.
	tools = append(tools, buildRemoteCodingFullEnvExtraToolDefinitions()...)
	// Goal lifecycle stays off the ordinary remote belt. /goal continuation turns
	// opt in through exposeGoalTool and append the tool after this surface is built.

	role := codingRoleWorker
	if c != nil && c.agent != nil && c.agent.role != "" {
		role = c.agent.role
	}
	inspectionRole := c != nil && c.agent != nil && c.agent.nestDepth > 0 &&
		(role == codingRoleExplorer || role == codingRoleReviewer)
		// Dynamic Skill/MCP aliases are materialized per actual model request by
		// BuildToolsForModelRequest, never cached with the remote tool surface.
	// Codex-style nested subagents on pure remote coding workbench root.
	if c != nil && c.agent != nil && c.agent.canSpawnRemoteCodingAgent() {
		tools = append(tools, buildRemoteSpawnCodingAgentToolDefinition())
	}
	// In-agent requirement breakdown + step checklist (workers only).
	// Host goal turns record the step with goal, so the local checklist
	// stays off this surface.
	goalTurn := c != nil && (goalContinuationPhase(c.task) != "" || goalContinuationPhase(c.taskContext) != "")
	if !inspectionRole && !goalTurn {
		tools = append(tools, buildCodingAgentTodoToolDefinition())
	}
	if c != nil && c.agent != nil {
		tools = filterRemoteCodingToolsForRole(tools, c.agent)
	}
	tools = filterCodingStaticCompatibilitySurface(codingStaticCompatibilityHostRemote, tools)
	tools = c.appendExposedGoalTool(tools)
	return cloneCodingSubAgentToolDefinitions(tools)
}

func (c *remoteCodingCallbacks) appendExposedGoalTool(tools []map[string]interface{}) []map[string]interface{} {
	if c == nil || c.agent == nil || !c.agent.exposeGoalTool {
		return tools
	}
	return append(tools, buildCodingGoalToolDefinition())
}

func (c *remoteCodingCallbacks) setStaticCompatibilitySurface(definitions []map[string]interface{}) uint64 {
	if c == nil {
		return 0
	}
	// See the local Coding callback: RunLoop has already issued the current
	// request epoch before asking us to render. Preserve it while replacing only
	// this request's definitions; the successor's BeginToolSurfaceEpoch call
	// advances the fence before its own render. Identical name sets keep the
	// current control-plane revision so a report accepted this turn can
	// authorize the following turn's ssh_edit_file.
	revision := replaceCodingStaticCompatibilitySurface(&c.staticCompatibilitySurfaceMu, &c.staticCompatibilitySurface, &c.staticCompatibilityRevision, definitions)
	// See the local callback: checklist CAS does not follow a tool-name change.
	c.todos.bindControlPlaneRevision(revision)
	return revision
}

func (c *remoteCodingCallbacks) recordStaticCompatibilitySurface(definitions []map[string]interface{}, revision uint64) {
	if c == nil {
		return
	}
	posture := codingRequestImplementation
	var handler *IMMessageHandler
	userID := ""
	if c.agent != nil {
		handler = c.agent.handler
		if c.agent.readOnlyInquiry {
			posture = codingRequestInquiry
		} else if c.agent.operationalRequest {
			posture = codingRequestOperational
		}
		if c.agent.loopCtx != nil {
			userID = c.agent.loopCtx.UserID
		}
	}
	// Remote shadow plan (slice 5, S0.5 observation level): compute the
	// remote read-only shadow plan from the verified session binding and
	// record it alongside the rendered legacy band. The plan is audit
	// evidence only — it never drives rendering, grants, or dispatch, and
	// the remote static band keeps serving unchanged.
	var identity *trustedCodingInvocationIdentity
	prepared := prepareCodingStaticRemoteShadowPlanForRemoteSubagent(c.agent, posture, time.Now().UTC())
	if c.agent != nil {
		identity = c.agent.dynamicInvocationIdentity
	}
	// Degradation (checklist Q①, explicitly accepted): an absent session
	// binding yields prepared != nil with catalog_incomplete Unmet needs —
	// the shadow comparison records the gap while ssh_read_file /
	// ssh_list_dir stay available via the existing legacy path.
	observation := newCodingStaticCompatibilitySurfaceObservation(codingStaticCompatibilityHostRemote, revision, posture, definitions, identity, prepared)
	c.staticCompatibilitySurfaceMu.Lock()
	c.staticCompatibilityLast = observation
	c.staticCompatibilitySurfaceMu.Unlock()
	recordCodingStaticCompatibilitySurfaceObservation(handler, userID, observation)
}

func (c *remoteCodingCallbacks) lastStaticCompatibilitySurfaceObservation() codingStaticCompatibilitySurfaceObservation {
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

func (c *remoteCodingCallbacks) staticCompatibilityToolAllowed(name string) bool {
	if c == nil {
		return false
	}
	name = strings.TrimSpace(name)
	c.staticCompatibilitySurfaceMu.RLock()
	if c.staticCompatibilityQuarantined {
		c.staticCompatibilitySurfaceMu.RUnlock()
		return false
	}
	if c.staticCompatibilitySurface == nil {
		c.staticCompatibilitySurfaceMu.RUnlock()
		return true
	}
	_, allowed := c.staticCompatibilitySurface[name]
	c.staticCompatibilitySurfaceMu.RUnlock()
	return allowed
}

func (c *remoteCodingCallbacks) beginStaticCompatibilitySurfaceEpoch() string {
	if c == nil {
		return ""
	}
	nonce := codingDynamicSurfaceNonce()
	if nonce == "random_unavailable" {
		return ""
	}
	epoch := "remote-coding-static:" + nonce
	c.staticCompatibilitySurfaceMu.Lock()
	defer c.staticCompatibilitySurfaceMu.Unlock()
	// Match the local callback and RunLoop ordering: first requests have no
	// predecessor surface, yet must still receive their request epoch before
	// rendering. Quarantine is terminal and remains the only rejection here.
	if c.staticCompatibilityQuarantined {
		return ""
	}
	c.staticCompatibilityEpoch = epoch
	return epoch
}

// Empty contexts preserve the direct host/test compatibility path. Real model
// dispatch gets a non-empty request-instance epoch from RunLoop. This fence is
// not a substitute for provider response correlation or a durable grant.
func (c *remoteCodingCallbacks) staticCompatibilityExecutionEpochAllowed(epoch string) bool {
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

func (c *remoteCodingCallbacks) staticCompatibilitySurfaceQuarantined() bool {
	if c == nil {
		return true
	}
	c.staticCompatibilitySurfaceMu.RLock()
	quarantined := c.staticCompatibilityQuarantined
	c.staticCompatibilitySurfaceMu.RUnlock()
	return quarantined
}

func (c *remoteCodingCallbacks) quarantineStaticCompatibilitySurface() {
	if c == nil {
		return
	}
	revision := quarantineCodingStaticCompatibilitySurface(&c.staticCompatibilitySurfaceMu, &c.staticCompatibilityQuarantined, &c.staticCompatibilityEpoch, &c.staticCompatibilityRevision, &c.staticCompatibilitySurface)
	c.todos.retireControlPlaneForQuarantine(revision)
}

func (c *remoteCodingCallbacks) ExecuteTool(name, argsJSON string) string {
	return c.ExecuteToolStructured(name, argsJSON).Result
}

// UsageTracker implements agent.UsageTrackerProvider so remote coding
// executions feed real tool outcomes into the shared usage tracker.
func (c *remoteCodingCallbacks) UsageTracker() *tool.UsageTracker {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return nil
	}
	return c.agent.handler.UsageTracker()
}

func (c *remoteCodingCallbacks) BuildToolsForModelRequest(userText string, iteration int) []map[string]interface{} {
	// A qualified dynamic holder owns the complete request surface.  Do not
	// append or retain the remote legacy definitions after the E5 cutover.
	if c.dynamicLifecycleRelaySnapshot() != nil && !codingDynamicKillSwitchClosed() {
		return nil
	}
	_ = userText
	_ = iteration
	if c.staticCompatibilitySurfaceQuarantined() {
		return nil
	}
	tools := c.BuildTools("")
	// Uncorrelated legacy transports stay read-only. Runtime-bound remote
	// coding uses the complete normal remote surface, with effectful dispatch
	// guarded below by request epoch + provider response correlation.
	if c.usesUncorrelatedStaticCompatibilityModelSurface() {
		tools = filterUncorrelatedCodingStaticCompatibilityEffects(codingStaticCompatibilityHostRemote, tools)
	}
	tools = appendSpilledToolResultReader(tools, c.spilledToolResultReader.Load())
	revision := c.setStaticCompatibilitySurface(tools)
	token := c.todos.controlPlaneSnapshot()
	tools = annotateCodingTodoDefinitionForControlPlane(tools, token.Revision, token.Version)
	c.recordStaticCompatibilitySurface(tools, revision)
	return tools
}

func (c *remoteCodingCallbacks) ContainToolSurfaceAmbiguousDelivery() bool {
	return true
}

func (c *remoteCodingCallbacks) RepairStoredToolCallArguments(argsJSON string) (string, string, bool) {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return "", "", false
	}
	sessionKey := c.agent.handler.currentRuntimeOrLegacyPolicyOwnerID()
	return toolresult.RecoverProjectedArgumentHandle(argsJSON, sessionKey, "")
}

func (c *remoteCodingCallbacks) ToolCallArgumentNote(callID string) string {
	if c == nil {
		return ""
	}
	return c.argumentSpills.get(callID)
}

func (c *remoteCodingCallbacks) ProjectToolCallArguments(conversation []interface{}, history []agent.ConversationEntry, call llm.ToolCall) ([]interface{}, []agent.ConversationEntry) {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return conversation, history
	}
	handler := c.agent.handler
	var note string
	conversation, history, note = handler.projectOversizedToolCallArguments(conversation, history, call, handler.currentRuntimeOrLegacyPolicyOwnerID(), "", call.ID, nil)
	c.argumentSpills.remember(call.ID, note)
	noteSpilledCodingToolResult(&c.spilledToolResultReader, note)
	return conversation, history
}

// ProjectToolResult implements agent.ToolResultProjector. Remote coding
// previously returned the raw capture, so anything past the preview budget
// was discarded with no handle. Spilling here lets the next request page it.
func (c *remoteCodingCallbacks) ProjectToolResult(name string, result agent.ToolExecutionResult) string {
	if result.Outcome != agent.ToolExecutionOutcomeOK {
		return result.Result
	}
	sessionKey := ""
	contextTokens := 0
	if c != nil && c.agent != nil {
		contextTokens = c.agent.cfg.EffectiveContextTokens()
		if c.agent.handler != nil {
			sessionKey = c.agent.handler.currentRuntimeOrLegacyPolicyOwnerID()
		}
	}
	proj, err := agent.ProjectToolResultWithContext(name, sessionKey, result.Result, contextTokens)
	if err != nil && proj.Preview == "" {
		return result.Result
	}
	if c != nil {
		noteSpilledCodingToolResult(&c.spilledToolResultReader, proj.Preview)
	}
	return proj.Preview
}

func (c *remoteCodingCallbacks) OnToolSurfaceAttemptStarted(agent.ToolCallExecutionContext) {}

func (c *remoteCodingCallbacks) OnToolSurfaceAttemptFinished(_ agent.ToolCallExecutionContext, delivery agent.ToolSurfaceDeliveryState) {
	// Same rule as the local belt: only an unconsumed provider response
	// quarantines the surface. A host steer keeps ssh_bash and the rest listed.
	if delivery == agent.ToolSurfaceAmbiguousDelivery {
		c.quarantineStaticCompatibilitySurface()
	}
}

func (c *remoteCodingCallbacks) BeginToolSurfaceEpoch(iteration int) string {
	if c.dynamicLifecycleRelaySnapshot() != nil && !codingDynamicKillSwitchClosed() {
		return "remote-coding-dynamic:" + codingDynamicSurfaceNonce()
	}
	_ = iteration
	return c.beginStaticCompatibilitySurfaceEpoch()
}

func (c *remoteCodingCallbacks) ExecuteToolCallWithContext(name, argsJSON, callID string, execution agent.ToolCallExecutionContext) agent.ToolExecutionResult {
	if relay := c.dynamicLifecycleRelaySnapshot(); relay != nil {
		// Dynamic composition never falls back to the remote name dispatcher.
		// A terminal/missing holder must remain stale even if a legacy SSH name
		// happens to be visible in another request surface.
		return relay.ExecuteToolCallWithContext(name, argsJSON, callID, execution)
	}
	if isLegacyCodingDynamicGateway(name) {
		return rejectedCodingDynamicModelGateway()
	}
	if isCodingDynamicInvocationAlias(name) {
		return rejectedCodingDynamicModelGateway()
	}
	if !c.staticCompatibilityToolAllowed(name) {
		return rejectedCodingStaticCompatibilityTool(name)
	}
	if !c.staticCompatibilityExecutionEpochAllowed(execution.SurfaceEpoch) {
		return rejectedCodingStaticCompatibilityTool(name)
	}
	// Workspace mutations, shell execution, artifact acquisition, and child
	// delegation are admitted only when RunLoop supplies both correlation
	// values.  The semantic runtime identity opens the surface; it is not a
	// substitute for binding this concrete model call to its response.
	if item, ok := codingStaticCompatibilityInventoryLookup(codingStaticCompatibilityHostRemote, name); ok &&
		!codingStaticCompatibilityItemAllowedWithoutTransportCorrelation(item) {
		if strings.TrimSpace(execution.SurfaceEpoch) == "" || strings.TrimSpace(execution.ResponseID) == "" {
			return rejectedCodingStaticCorrelationTool(name)
		}
	}
	_ = callID
	// Do not re-enter the epoch-less compatibility API after this request-bound
	// admission check. That API remains for host-owned maintenance only; model
	// dispatch reaches the canonical executor directly from this context-aware
	// boundary.
	return c.executeRemoteToolStructuredCanonical(name, argsJSON)
}

// ExecuteToolStructured is an epoch-less compatibility entry for host-owned
// maintenance and tests. RunLoop model dispatch must instead use
// ExecuteToolCallWithContext, which validates the request surface before
// invoking executeRemoteToolStructuredCanonical.
func (c *remoteCodingCallbacks) ExecuteToolStructured(name, argsJSON string) agent.ToolExecutionResult {
	if isLegacyCodingDynamicGateway(name) {
		return rejectedCodingDynamicModelGateway()
	}
	// A qualified holder owns the complete request surface.  Reject stale
	// first-family names before the remote SSH/name dispatcher can see them;
	// direct host maintenance remains compatible while no holder is attached.
	if c.dynamicLifecycleRelaySnapshot() != nil && isCodingDynamicFirstFamilyLegacyName(name) {
		return rejectedCodingDynamicModelGateway()
	}
	if !c.staticCompatibilityToolAllowed(name) {
		return rejectedCodingStaticCompatibilityTool(name)
	}
	return c.executeRemoteToolStructuredCanonical(name, argsJSON)
}

// executeRemoteToolStructuredCanonical keeps advisory knowledge retrieval
// fail-open. A stale or unavailable local knowledge index must not be
// interpreted as a failed remote coding operation by the shared agent loop.
func (c *remoteCodingCallbacks) executeRemoteToolStructuredCanonical(name, argsJSON string) agent.ToolExecutionResult {
	if strings.EqualFold(strings.TrimSpace(name), "read_tool_result") {
		var handler *IMMessageHandler
		if c != nil && c.agent != nil {
			handler = c.agent.handler
		}
		return codingReadToolResultExecution(handler, argsJSON)
	}
	result := c.executeRemoteTool(name, argsJSON)
	// A goal lifecycle result carries the same turn-ending contract the local
	// coding surface does on both outcomes: a refusal can still stop the goal
	// (the host's verifying rounds ran out), and splitting it into plain text
	// here would let the working-state done-check push another round after the
	// goal closed.
	endsGoalTurn := strings.EqualFold(strings.TrimSpace(name), "goal") && goalToolResultEndsGoalTurn(result)
	if remoteCodingExecutionOutcome(name, result) != "success" {
		return agent.ToolExecutionResult{Result: result, Outcome: agent.ToolExecutionOutcomeError, EndsGoalTurn: endsGoalTurn}
	}
	return agent.ToolExecutionResult{Result: result, Outcome: agent.ToolExecutionOutcomeOK, EndsGoalTurn: endsGoalTurn}
}

// remoteCodingExecutionOutcome is the single outcome policy shared by the
// agent loop and the UI event stream. Knowledge recall is optional: its fixed
// unavailable envelope is useful guidance, rather than an execution failure.
func remoteCodingExecutionOutcome(name, result string) string {
	if strings.EqualFold(strings.TrimSpace(name), "goal") {
		if goalToolCallFailed(result) {
			return "failed"
		}
		return "success"
	}
	if remoteCodingKnowledgeUnavailableResult(name, result) {
		return "success"
	}
	if strings.EqualFold(strings.TrimSpace(name), codingSubAgentSpawnToolName) {
		return remoteCodingSpawnToolOutcome(result)
	}
	if strings.EqualFold(strings.TrimSpace(name), "download_file") {
		return remoteDownloadFileOutcome(result)
	}
	if strings.EqualFold(strings.TrimSpace(name), "web_fetch") {
		if codingWebFetchResultLooksFailed(result) {
			return "failed"
		}
		return "success"
	}
	return remoteCodingToolOutcome(result)
}

// remoteHostDownloadSaved is the trailer toolWebFetch and the browser
// downloader append only after a file has been written on the local host.
func remoteHostDownloadSaved(result string) bool {
	return strings.Contains(result, hostDownloadSavedTrailer)
}

// remoteWebFetchPageRetrieved matches the text header toolWebFetch writes
// after a page is actually retrieved. A lone "标题:" or "URL:" line is not
// enough; the body may still quote "error:".
func remoteWebFetchPageRetrieved(result string) bool {
	text := strings.TrimSpace(result)
	if !strings.Contains(text, "已读取:") {
		return false
	}
	return strings.HasPrefix(text, "标题:") || strings.HasPrefix(text, "URL:")
}

// remoteWebFetchHostFailure matches the host fetch envelopes. A fetched page
// that merely mentions those words does not start with them.
func remoteWebFetchHostFailure(result string) bool {
	text := strings.TrimSpace(result)
	if text == "" {
		return true
	}
	lower := strings.ToLower(text)
	for _, exact := range []string{
		"缺少 url 参数",
		"缺少 save_path",
		"web_fetch unavailable",
	} {
		if text == exact || lower == exact {
			return true
		}
	}
	for _, prefix := range []string{
		"抓取失败:",
		"抓取失败：",
		"save_path 必须位于工作目录内:",
		"save_path 必须位于工作目录内：",
		"via_browser 需要配合 save_path 使用（",
		"浏览器下载失败:",
		"浏览器下载失败：",
		"web_fetch failed:",
		"web_fetch failed：",
		"web_fetch unavailable:",
		"web_fetch unavailable：",
		"use_browser_cookies 失败:",
		"use_browser_cookies 失败：",
		"use_browser_cookies 仅支持 https URL（",
		"参数解析失败:",
		"参数解析失败：",
	} {
		if strings.HasPrefix(text, prefix) || strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// remoteWebFetchToolEnvelopeFailed matches a one-block tool refusal.
// A long sentence after the first one is an explanation of an error code.
// A short second clause, or a stack under the refusal, stays a failure.
func remoteWebFetchToolEnvelopeFailed(result string) bool {
	text := strings.TrimSpace(result)
	if text == "" {
		return false
	}
	first, restParagraphs := text, ""
	if i := strings.Index(text, "\n\n"); i >= 0 {
		first, restParagraphs = text[:i], text[i+2:]
	} else if i := strings.Index(text, "\r\n\r\n"); i >= 0 {
		first, restParagraphs = text[:i], text[i+4:]
	}
	first = strings.TrimSpace(first)
	lower := strings.ToLower(first)
	var rest string
	switch {
	case strings.HasPrefix(first, "错误:"):
		rest = first[len("错误:"):]
	case strings.HasPrefix(first, "错误："):
		rest = first[len("错误："):]
	case strings.HasPrefix(lower, "error:"):
		rest = first[len("error:"):]
	default:
		return false
	}
	rest = strings.TrimSpace(rest)
	if remoteWebFetchExplanationFollows(rest) {
		return false
	}
	following := strings.TrimSpace(restParagraphs)
	if remoteWebFetchNextParagraphExplains(rest, following) {
		return false
	}
	return true
}

// remoteWebFetchNextParagraphExplains allows a titled error sentence followed
// by prose. A refusal followed by dial/stack output stays a failure.
func remoteWebFetchNextParagraphExplains(firstRest, following string) bool {
	firstRest = strings.TrimSpace(firstRest)
	following = strings.TrimSpace(following)
	if following == "" {
		return false
	}
	if !strings.HasSuffix(firstRest, "。") && !strings.HasSuffix(firstRest, ".") {
		return false
	}
	if len([]rune(following)) < 40 {
		return false
	}
	lower := strings.ToLower(following)
	for _, prefix := range []string{"goroutine ", "panic:", "traceback", "dial tcp", "exit status"} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	return true
}

// remoteWebFetchExplanationFollows reports whether text after an error label
// continues into a real sentence rather than a short refusal or a stack frame.
func remoteWebFetchExplanationFollows(rest string) bool {
	for _, sep := range []string{"。", ". "} {
		if i := strings.Index(rest, sep); i >= 0 {
			tail := strings.TrimSpace(rest[i+len(sep):])
			if len([]rune(tail)) >= 40 && !strings.HasPrefix(tail, "goroutine ") {
				return true
			}
		}
	}
	return false
}

// remoteDownloadFileOutcome accepts only that save trailer. A saved payload may
// quote "error:"; refusals such as "download_file failed" or "缺少 url 参数"
// do not carry the trailer.
func remoteDownloadFileOutcome(result string) string {
	if remoteHostDownloadSaved(result) {
		return "success"
	}
	return "failed"
}

// remoteCodingSpawnToolOutcome classifies spawn_coding_agent from its header,
// not from child summaries. A successful worker report may mention "error:"
// after a merged fix; the SSH-log heuristic must not flip that to failed.
func remoteCodingSpawnToolOutcome(result string) string {
	text := strings.TrimSpace(result)
	if text == "" {
		return "failed"
	}
	if strings.HasPrefix(text, "错误") {
		return "failed"
	}
	if strings.HasPrefix(text, "spawn_coding_agent") && strings.Contains(text, " completed:") {
		return "success"
	}
	if strings.Contains(text, "admitted read-only child") {
		return "success"
	}
	return remoteCodingToolOutcome(result)
}

func remoteCodingKnowledgeUnavailableResult(name, result string) bool {
	// Only accept the fixed advisory envelope emitted by the matching knowledge
	// handler. A recalled document may legitimately quote this phrase; it must
	// not be able to reclassify an unrelated result as successful.
	var prefix string
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "coding_knowledge_search":
		prefix = "编程知识库当前不可用；"
	case "knowledge_search":
		prefix = "项目知识库当前不可用；"
	case "knowledge_image_search":
		prefix = "图片知识库当前不可用；"
	case "memory_search":
		prefix = "长期记忆未配置。"
	default:
		return false
	}
	result = strings.TrimSpace(result)
	return strings.HasPrefix(result, prefix)
}

func (c *remoteCodingCallbacks) OnToken(delta string) {
	if c != nil && c.agent != nil && c.agent.onToken != nil {
		c.agent.onToken(delta)
	}
}

func (c *remoteCodingCallbacks) OnProgress(text string) {
	if c != nil && c.agent != nil && c.agent.onProgress != nil {
		c.agent.onProgress(text)
	}
}

func (c *remoteCodingCallbacks) OnToolCall(name string) {
	// Tool start/finish progress is emitted in executeRemoteTool so the event
	// can include the command/path from the parsed arguments.
}

func (c *remoteCodingCallbacks) emitRemoteToolStartedEvent(name, argsJSON string) {
	if c == nil || c.agent == nil || c.agent.onProgress == nil {
		return
	}
	event := CodingAgentEvent{
		Version: 1,
		Agent:   codingAgentNameCoding.String(),
		Event:   codingAgentEventKindToolStarted.String(),
		Phase:   codingAgentEventPhaseRunning.String(),
		Detail:  strings.TrimSpace(name),
		Title:   c.userFacingActivityTitle(),
		Command: remoteCodingToolEventCommand(strings.ToLower(strings.TrimSpace(name)), argsJSON),
		Target:  codingToolEventTarget(name, argsJSON, remoteCodingDisplayRoot(c)),
		Files:   codingToolEventFiles(name, argsJSON, remoteCodingDisplayRoot(c)),
	}
	emitCodingAgentEvent(c.agent.onProgress, event)
}

func (c *remoteCodingCallbacks) OnToolResult(name string) {}

func (c *remoteCodingCallbacks) userFacingActivityTitle() string {
	if c != nil && c.agent != nil && c.agent.maintenance {
		return "远程维护"
	}
	return "远程编码"
}

func (c *remoteCodingCallbacks) ShouldStop() bool {
	if c != nil && c.agent != nil && c.agent.runtimeAttempt != nil && c.agent.runtimeStore != nil {
		current, err := c.agent.runtimeStore.GetAttempt(c.agent.runtimeAttempt.AttemptID)
		// The Runtime store is the durable authority. Once this attempt is no
		// longer running (cancelled, interrupted, waiting for children, or any
		// terminal state), no further model/tool turn may be accepted.
		if err != nil || current.Status != codingruntime.TaskRunning {
			return true
		}
	}
	// A detached read-only child deliberately retains the parent LoopContext
	// for identity/progress metadata, but its execution lifetime is owned by a
	// separate context. Check that context before the parent loop: returning
	// false from the live parent loop must never hide an explicit runtime
	// cancellation of the child.
	if c != nil && c.agent != nil && c.agent.executionCtx != nil && c.agent.executionCtx.Err() != nil {
		return true
	}
	if c != nil && c.agent != nil && c.agent.loopCtx != nil {
		return c.agent.loopCtx.IsCancelled()
	}
	return false
}

// LLMRequestContext implements LLMRequestContextProvider for cancellation,
// scheduler leases, and request tracing (same posture as local CodingSubAgent).
func (c *remoteCodingCallbacks) LLMRequestContext(iteration int) (context.Context, func(error), error) {
	var loopCtx *LoopContext
	var executionCtx context.Context
	if c != nil && c.agent != nil {
		loopCtx = c.agent.loopCtx
		executionCtx = c.agent.executionCtx
	}
	role := codingModelRoleCoding
	layer := ""
	ownerID := ""
	if c != nil && c.agent != nil {
		role = codingSubAgentRoleLabel(c.agent.cfg.RouteSource, c.agent.reviewModelLocked)
		ownerID = c.agent.taskPermissionOwnerID()
		if ownerID == "" && c.agent.loopCtx != nil {
			ownerID = strings.TrimSpace(c.agent.loopCtx.Runtime.PolicyOwnerID)
		}
		if c.agent.handler != nil {
			layer = c.agent.handler.codingRoleLayer(ownerID, role)
		}
	}
	ctx, finish, err := codingLoopLLMRequestContextWithRole(executionCtx, loopCtx, "remote-coding-subagent", role, layer, iteration)
	if err != nil {
		return nil, nil, err
	}
	if c != nil {
		c.llmLeaseSlot = codingLLMLeaseSlotFrom(ctx)
	}
	if c != nil && c.agent != nil {
		model := strings.TrimSpace(c.agent.cfg.Model)
		sameModel := true
		if c.agent.handler != nil {
			sameModel = !c.agent.handler.codingRolesDistinct(ownerID)
		}
		log.Printf("[coding-role] task=- kind=remote role=%s layer=%s model=%s same_model=%t caller=%q result=ok",
			role, layer, model, sameModel, "remote-coding-subagent")
	}
	return ctx, func(err error) {
		if c != nil {
			c.llmLeaseSlot = nil
		}
		finish(err)
	}, nil
}

func (c *remoteCodingCallbacks) ParkLLMRetry() {
	if c == nil {
		return
	}
	c.llmLeaseSlot.drop()
}

func (c *remoteCodingCallbacks) ResumeLLMRetry(ctx context.Context) error {
	if c == nil {
		return nil
	}
	return c.llmLeaseSlot.resume(ctx)
}

func (c *remoteCodingCallbacks) LLMReplanRequested() bool {
	return c != nil && c.agent != nil && c.agent.loopCtx != nil && c.agent.loopCtx.ReplanRequestedSince(c.llmReplanRevision.Load())
}

func (c *remoteCodingCallbacks) TryFinalizeLLMResponse() bool {
	return c == nil || c.agent == nil || c.agent.loopCtx == nil || c.agent.loopCtx.TrySealReplans(c.llmSteerRevision.Load())
}

// --- Tool Execution ---

func (c *remoteCodingCallbacks) executeRemoteTool(name, argsJSON string) string {
	startedAt := time.Now()
	canonicalName := strings.ToLower(strings.TrimSpace(name))
	var normalizedArgsJSON string
	c.emitRemoteToolStartedEvent(name, argsJSON)

	// Defer tool_finished event emission — guarantees pairing with tool_started
	// regardless of early returns (parse errors, nil handler, etc.)
	var result string
	defer func() {
		if c != nil && c.agent != nil && c.agent.onProgress != nil {
			duration := time.Since(startedAt)
			outcome := remoteCodingExecutionOutcome(canonicalName, result)
			event := CodingAgentEvent{
				Version:    1,
				Agent:      codingAgentNameCoding.String(),
				Event:      codingAgentEventKindToolFinished.String(),
				Phase:      codingAgentEventPhaseRunning.String(),
				Detail:     codingToolFinishedEventDetail(name, result),
				Title:      c.userFacingActivityTitle(),
				Command:    remoteCodingToolEventCommand(canonicalName, normalizedArgsJSON),
				Target:     codingToolEventTarget(canonicalName, firstNonEmptySubAgentString(normalizedArgsJSON, argsJSON), remoteCodingDisplayRoot(c)),
				Files:      codingToolEventFiles(canonicalName, firstNonEmptySubAgentString(normalizedArgsJSON, argsJSON), remoteCodingDisplayRoot(c)),
				Outcome:    outcome,
				DurationMS: duration.Milliseconds(),
			}
			attachCodingToolFileChanges(&event, canonicalName, firstNonEmptySubAgentString(normalizedArgsJSON, argsJSON), nil)
			if outcome == "success" {
				c.rememberRemoteToolFileLineDeltas(canonicalName, event.FileChanges)
			}
			if outcome != "success" {
				summary := result
				if len([]rune(summary)) > 180 {
					summary = string([]rune(summary)[:180]) + "..."
				}
				event.Summary = summary
				if remoteCodingToolFailureIsDiagnostic(canonicalName, argsJSON, result, outcome) {
					event.Severity = "diagnostic"
				}
			}
			emitCodingAgentEvent(c.agent.onProgress, event)
		}
	}()

	if c == nil || c.agent == nil {
		return "remote coding subagent: agent unavailable"
	}

	normalizedArgsJSON = normalizeCodingSubAgentToolArguments(argsJSON)
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(normalizedArgsJSON), &args); err != nil {
		result = fmt.Sprintf("参数解析失败: %v", err)
		return result
	}
	if applyRemoteCodingSubAgentToolArgumentAliases(canonicalName, args) {
		if data, err := json.Marshal(args); err == nil {
			normalizedArgsJSON = string(data)
		}
	}

	// Nested role policy (explorer/reviewer) enforced at execution time too.
	toolCheckName := canonicalName
	if toolCheckName == "" {
		toolCheckName = name
	}
	if allowed, reason := c.agent.remoteToolCallAllowedForRole(toolCheckName, args); !allowed {
		result = reason
		return result
	}
	if c.agent.readOnlyInquiry && !isRemoteCodingInquiryTool(canonicalName) {
		result = fmt.Sprintf("tool %s is unavailable for a read-only repository inquiry", name)
		return result
	}
	if c.agent.operationalRequest && !isRemoteCodingOperationalTool(canonicalName) {
		result = fmt.Sprintf("tool %s is unavailable for a run/build/demo request", name)
		return result
	}

	switch canonicalName {
	case "data_ontology_readiness", "data_ontology_search_terms", "data_ontology_get_term",
		"data_ontology_check_answerable", "data_ontology_ask":
		result = codingDataOntologyResult(c.agent.generalKB, c.agent.projectDir, c.agent.taskPermissionOwnerID(), canonicalName, normalizedArgsJSON)
		return result
	case "coding_knowledge_search":
		result = c.executeRemoteCodingKnowledgeSearch(normalizedArgsJSON)
		return result
	case "knowledge_search":
		result = c.executeRemoteKnowledgeSearch(normalizedArgsJSON)
		return result
	case "knowledge_image_search":
		result = c.executeRemoteKnowledgeImageSearch(normalizedArgsJSON)
		return result
	case "knowledge_save":
		result = c.executeRemoteKnowledgeSave(normalizedArgsJSON)
		return result
	case "memory_search":
		result = c.executeRemoteMemorySearch(normalizedArgsJSON)
		return result
	case "web_search":
		if c.agent.handler != nil {
			result = c.agent.handler.toolWebSearch(args)
			c.trackRemoteSearch("web_search", remoteArgStr(args, "query"), "web", result, !codingWebResearchResultLooksFailed(result))
			return result
		}
		result = "错误: web_search unavailable: host handler missing"
		c.trackRemoteSearch("web_search", remoteArgStr(args, "query"), "web", result, false)
		return result
	case "web_fetch":
		if c.agent.handler != nil {
			result = c.agent.handler.toolWebFetch(args)
			c.trackRemoteSearch("web_fetch", remoteArgStr(args, "url"), "web", result, !codingWebFetchResultLooksFailed(result), args)
			return result
		}
		result = "web_fetch unavailable"
		c.trackRemoteSearch("web_fetch", remoteArgStr(args, "url"), "web", result, false, args)
		return result
	case "download_file":
		if c.agent.handler != nil {
			result = c.agent.handler.toolDownloadFile(args)
			return result
		}
		result = "错误: download_file unavailable: host handler missing"
		return result
	case "current_datetime":
		result = formatBtwCurrentDateTime()
		return result
	case codeNavigationToolName:
		result = c.executeRemoteCodeNavigation(args)
		return result
	case reportLocalizationToolName:
		result = c.executeRemoteReportLocalization(args)
		return result
	case "goal":
		if c.agent != nil && c.agent.handler != nil {
			userID := ""
			if c.agent.loopCtx != nil {
				userID = strings.TrimSpace(c.agent.loopCtx.UserID)
			}
			if userID == "" {
				result = c.userFacingRemoteAgentMessage("goal unavailable: remote coding session owner is missing (loopCtx.UserID empty)")
				return result
			}
			result = c.agent.handler.toolGoalForUser(userID, args)
			return result
		}
		result = "goal unavailable"
		return result
	case codingSubAgentSpawnToolName:
		result = c.executeSpawnRemoteCodingAgent(args)
		return result
	case codingAgentTodoToolName:
		result = c.executeRemoteTodoWrite(normalizedArgsJSON)
		return result
	}

	if !remoteCodingToolRequiresSSHHandler(canonicalName) {
		result = fmt.Sprintf("unknown tool: %s (supports: ssh_*, spawn_coding_agent, goal, todo_write, knowledge search, and only request-listed managed extension aliases)", name)
		return result
	}
	if c.agent.handler == nil {
		result = c.userFacingRemoteAgentMessage("remote coding subagent: handler unavailable")
		return result
	}

	switch canonicalName {
	case "ssh_read_file":
		result = c.sshReadFile(args)
	case "ssh_write_file":
		if msg := c.requireRemoteLocalizationBeforeBugEdit(args, false); msg != "" {
			result = msg
			break
		}
		result = c.sshWriteFile(args)
	case "ssh_edit_file":
		if msg := c.requireRemoteLocalizationBeforeBugEdit(args, true); msg != "" {
			result = msg
			break
		}
		result = c.sshEditFile(args)
	case "ssh_bash":
		result = c.sshBash(args)
	case "ssh_list_dir":
		result = c.sshListDir(args)
	case "ssh_check_task":
		result = c.sshCheckTask(args)
	}

	return result
}

func (c *remoteCodingCallbacks) executeRemoteTodoWrite(argsJSON string) string {
	if c == nil {
		return "todo_write unavailable"
	}
	var onProgress func(string)
	var userID string
	if c.agent != nil {
		onProgress = c.agent.onProgress
		if c.agent.loopCtx != nil {
			userID = strings.TrimSpace(c.agent.loopCtx.UserID)
		}
	}
	var handler *IMMessageHandler
	if c.agent != nil {
		handler = c.agent.handler
	}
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
	return text
}

func remoteCodingToolRequiresSSHHandler(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ssh_read_file", "ssh_write_file", "ssh_edit_file", "ssh_bash", "ssh_list_dir", "ssh_check_task":
		return true
	default:
		return false
	}
}

func remoteCodingToolEventCommand(name, argsJSON string) string {
	if strings.ToLower(strings.TrimSpace(name)) != remoteSSHBashToolName {
		return ""
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return ""
	}
	applyRemoteCodingSubAgentToolArgumentAliases(remoteSSHBashToolName, args)
	return strings.TrimSpace(redactCodingSubAgentFreeformLogText(remoteArgStr(args, "command")))
}
func remoteCodingToolOutcome(result string) string {
	if remoteCodingToolResultLooksBlocked(result) {
		return "blocked"
	}
	// Instrumented remote bash prints "EXIT: N". That marker is authoritative:
	// a successful grep/tail of error logs may contain "error:" / "panic:" / "失败"
	// in the log body while the command itself exited 0.
	if code, ok := remoteCodingParseAuthoritativeExitMarker(result); ok {
		if code != 0 {
			return "failed"
		}
		return "success"
	}
	if remoteCodingToolResultLooksFailed(result) {
		return "failed"
	}
	return "success"
}

// remoteCodingParseAuthoritativeExitMarker accepts a marker only when nothing
// except SSH/PTTY wrapper noise follows it. A program may legitimately print a
// standalone line such as "EXIT: 0" before later failing; that line must not
// override the actual trailing failure text.
func remoteCodingParseAuthoritativeExitMarker(result string) (int, bool) {
	lines := strings.Split(result, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(remoteCodingStripSimpleANSI(strings.TrimRight(lines[i], "\r")))
		if code, ok := remoteCodingParseExitMarker(line); ok {
			return code, true
		}
		if line == "" || subAgentRemoteShellNoiseLine(line) {
			continue
		}
		return 0, false
	}
	return 0, false
}

// remoteCodingParseExitMarker extracts the last instrumented exit marker from
// tool output. Supports both remote bash ("EXIT: N") and ACP-style
// ("---EXIT_CODE:N") markers. Returns (code, true) when a numeric exit marker
// is present. Scans from the end so a successful command's marker wins over
// earlier echo noise.
func remoteCodingParseExitMarker(result string) (int, bool) {
	lines := strings.Split(result, "\n")
	// Prefer tail: instrumented EXIT is near the end; avoid scanning multi-MB dumps fully
	// more than once from the back.
	for i := len(lines) - 1; i >= 0; i-- {
		raw := strings.TrimSpace(strings.TrimRight(lines[i], "\r"))
		// Strip common CSI color codes so colored EXIT markers still parse.
		raw = remoteCodingStripSimpleANSI(raw)
		rest := ""
		switch {
		case len(raw) >= 5 && strings.EqualFold(raw[:5], "EXIT:"):
			rest = strings.TrimSpace(raw[5:])
		case strings.HasPrefix(raw, "---EXIT_CODE:"):
			rest = strings.TrimSpace(raw[len("---EXIT_CODE:"):])
		default:
			continue
		}
		if rest == "" {
			continue
		}
		// Leading integer token only ("0", "127"); reject "0xdead"
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end == 0 {
			continue
		}
		if end < len(rest) {
			c := rest[end]
			if c != ' ' && c != '\t' {
				continue
			}
		}
		n, err := strconv.Atoi(rest[:end])
		if err != nil {
			continue
		}
		return n, true
	}
	return 0, false
}

// remoteCodingStripSimpleANSI removes common CSI sequences (e.g. \x1b[0m) so
// EXIT markers remain parseable when a remote shell colors output.
func remoteCodingStripSimpleANSI(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\x1b' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i >= len(s) {
			break
		}
		if s[i] == '[' {
			i++
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7E) {
				i++
			}
			// skip terminator if present
			continue
		}
		// skip single-char escape
	}
	return b.String()
}

func remoteCodingToolResultLooksBlocked(result string) bool {
	normalized := strings.ToLower(strings.TrimSpace(result))
	return strings.Contains(result, "\u62d2\u7edd\u6267\u884c\u9ad8\u98ce\u9669\u547d\u4ee4") ||
		strings.HasPrefix(normalized, "refusing remote directory access outside the project:") ||
		strings.HasPrefix(normalized, "refusing to modify remote path outside the project:") ||
		strings.HasPrefix(normalized, "refusing to read remote path outside the project:")
}

func remoteCodingToolFailureIsDiagnostic(name, argsJSON, result, outcome string) bool {
	if outcome != "failed" {
		return false
	}
	canonical := strings.ToLower(strings.TrimSpace(name))
	// Exploratory path probes (does this file/dir exist?) are expected misses,
	// not hard failures — match local CodingSubAgent's neutral diagnostic tone.
	if remoteCodingExploratoryLookupTool(canonical) && remoteCodingPathLookupLooksUnsuccessful(result) {
		return true
	}
	if canonical != "ssh_bash" {
		return false
	}
	normalizedArgsJSON := normalizeCodingSubAgentToolArguments(argsJSON)
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(normalizedArgsJSON), &args); err != nil {
		return false
	}
	applyRemoteCodingSubAgentToolArgumentAliases("ssh_bash", args)
	command := remoteArgStr(args, "command")
	return remoteCodingCommandFailureIsDiagnostic(command, result)
}

func remoteCodingExploratoryLookupTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ssh_read_file", "ssh_list_dir":
		return true
	default:
		return false
	}
}

func remoteCodingPathLookupLooksUnsuccessful(result string) bool {
	text := strings.ToLower(strings.TrimSpace(result))
	if text == "" {
		return false
	}
	// Hard failures should stay red even if the message also mentions a path.
	for _, marker := range []string{
		"access denied",
		"permission denied",
		"fatal error",
		"traceback",
		"panic:",
	} {
		if strings.Contains(text, marker) {
			return false
		}
	}
	for _, marker := range []string{
		"file not found",
		"no such file",
		"path does not exist",
		"path not found",
		"cannot find the path",
		"could not find the path",
		"cannot access",
		"not a directory",
		"is not a directory",
		"not found:",
		"文件不存在",
		"路径不存在",
		"找不到文件",
		"找不到路径",
		"没有那个文件",
		"不是目录",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func remoteCodingToolResultLooksFailed(result string) bool {
	text := strings.TrimSpace(result)
	if text == "" {
		return false
	}
	lower := strings.ToLower(text)
	// Control-plane refusals are execution failures. Classifying them as
	// success made the model treat a blocked ssh_edit_file / stale todo_write
	// as a landed change and then retry report_localization until drift-stop.
	if strings.HasPrefix(lower, "invalid localization") ||
		strings.HasPrefix(lower, "bug-fix edit blocked:") ||
		strings.HasPrefix(lower, "bug-fix write blocked:") ||
		strings.HasPrefix(lower, "control_plane_stale:") ||
		strings.HasPrefix(lower, "localization state unavailable") {
		return true
	}

	// Framework / transport failures (structural Chinese phrases — not bare "失败",
	// which appears constantly inside application logs being grepped).
	if strings.HasPrefix(text, "错误") ||
		strings.Contains(text, "参数解析失败") ||
		remoteCodingToolResultHasStructuralChineseFailure(text) {
		return true
	}
	// Explicit maclaw SSH timeout / hang recovery messages
	if strings.Contains(text, "[maclaw] 命令执行超时") ||
		strings.Contains(text, "连续") && strings.Contains(text, "无响应") ||
		strings.Contains(lower, "handler unavailable") {
		return true
	}
	if remoteCodingToolResultHasFailedTaskStatus(lower) || remoteCodingToolResultHasFailedExitCode(lower) {
		return true
	}
	if remoteCodingToolResultHasFailedExitPhrase(lower) {
		return true
	}
	// Content heuristics: only apply to the "command/tool diagnostic" region,
	// not the full body of a log dump. Prefer the status header + first lines
	// and the tail (where EXIT / shell errors usually appear).
	diagnostic := remoteCodingToolResultDiagnosticSlice(lower)
	for _, pattern := range []string{
		"error:",
		"traceback",
		"exception",
		"panic:",
		"no such file or directory",
		"command not found",
		"file not found",
		"permission denied",
		"unavailable",
		"unknown tool",
		"ninja: build stopped: subcommand failed",
	} {
		if strings.Contains(diagnostic, pattern) {
			return true
		}
	}
	return false
}

// remoteCodingToolResultHasStructuralChineseFailure matches MaClaw/SSH framework
// failure phrases without treating arbitrary log lines that merely contain "失败".
func remoteCodingToolResultHasStructuralChineseFailure(text string) bool {
	// Keep this list MaClaw/SSH-tool specific. Generic phrases like "连接失败"
	// / "执行失败" appear constantly inside application logs under diagnosis.
	phrases := []string{
		"写入失败",
		"发送命令失败",
		"自动重连失败",
		"上传失败",
		"下载失败",
		"检查任务失败",
		"终止任务失败",
		"提交后台任务失败",
		"SSH 连接失败",
		"ssh 连接失败",
		"SSH会话已断开，自动重连失败",
		"SSH 会话已断开，自动重连失败",
	}
	for _, p := range phrases {
		if strings.Contains(text, p) {
			return true
		}
	}
	return false
}

// remoteCodingToolResultDiagnosticSlice returns a shortened view of tool output
// used for keyword failure heuristics. Full log bodies (e.g. grepping nginx/hub
// error logs) would otherwise trip on "error:" / "exception" in content.
func remoteCodingToolResultDiagnosticSlice(lower string) string {
	lines := strings.Split(lower, "\n")
	if len(lines) <= 24 {
		return lower
	}
	const headN = 12
	const tailN = 12
	var b strings.Builder
	for i := 0; i < headN && i < len(lines); i++ {
		b.WriteString(lines[i])
		b.WriteByte('\n')
	}
	b.WriteString("\n")
	start := len(lines) - tailN
	if start < headN {
		start = headN
	}
	for i := start; i < len(lines); i++ {
		b.WriteString(lines[i])
		b.WriteByte('\n')
	}
	return b.String()
}

func remoteCodingToolResultHasFailedExitPhrase(lower string) bool {
	for _, phrase := range []string{
		"command exited with code",
		"process exited with code",
		"exit status",
	} {
		remaining := lower
		for {
			idx := strings.Index(remaining, phrase)
			if idx < 0 {
				break
			}
			tail := strings.TrimSpace(remaining[idx+len(phrase):])
			fields := strings.FieldsFunc(tail, func(r rune) bool {
				return r < '0' || r > '9'
			})
			if len(fields) == 0 {
				return true
			}
			code, err := strconv.Atoi(fields[0])
			if err != nil || code != 0 {
				return true
			}
			remaining = tail
		}
	}
	return false
}

func remoteCodingToolResultHasFailedTaskStatus(lower string) bool {
	for _, line := range strings.Split(lower, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[failed]") || strings.HasPrefix(line, "[killed]") {
			return true
		}
		if status, ok := remoteCodingToolResultJSONFieldValue(line, "status", "state"); ok {
			if status == "failed" || status == "killed" || status == "error" || status == "cancelled" {
				return true
			}
		}
		if status, ok := remoteCodingToolResultLineFieldValue(line, "status", "state"); ok {
			if status == "failed" || status == "killed" || status == "error" || status == "cancelled" {
				return true
			}
		}
	}
	return false
}

func remoteCodingToolResultHasFailedExitCode(lower string) bool {
	for _, line := range strings.Split(lower, "\n") {
		line = strings.TrimSpace(line)
		if value, ok := remoteCodingToolResultJSONFieldValue(line, "exit_code", "exit", "exit code", "returncode", "return_code"); ok {
			if remoteCodingExitCodeValueLooksFailed(value) {
				return true
			}
		}
		if value, ok := remoteCodingToolResultLineFieldValue(line, "exit_code", "exit", "exit code", "returncode", "return_code"); ok {
			if remoteCodingExitCodeValueLooksFailed(value) {
				return true
			}
		}
	}
	return false
}

func remoteCodingToolResultJSONFieldValue(line string, fields ...string) (string, bool) {
	if !strings.HasPrefix(line, "{") {
		return "", false
	}
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(line), &payload); err != nil {
		return "", false
	}
	for _, field := range fields {
		value, ok := payload[field]
		if !ok {
			continue
		}
		switch v := value.(type) {
		case nil:
			return "null", true
		case string:
			return strings.ToLower(strings.TrimSpace(v)), true
		default:
			return strings.ToLower(strings.TrimSpace(fmt.Sprint(v))), true
		}
	}
	return "", false
}

func remoteCodingToolResultLineFieldValue(line string, fields ...string) (string, bool) {
	line = strings.Trim(strings.TrimSpace(line), "{}[],")
	if line == "" {
		return "", false
	}
	for _, sep := range []string{":", "="} {
		parts := strings.SplitN(line, sep, 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.Trim(strings.TrimSpace(parts[0]), `"'`)
		value := strings.Trim(strings.TrimSpace(parts[1]), `"',`)
		for _, field := range fields {
			if key == field {
				return value, true
			}
		}
	}
	return "", false
}

func remoteCodingExitCodeValueLooksFailed(value string) bool {
	value = strings.Trim(strings.TrimSpace(value), `"',`)
	if value == "" || value == "unknown" || value == "none" || value == "null" {
		return false
	}
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r < '0' || r > '9'
	})
	if len(fields) == 0 {
		return true
	}
	code, err := strconv.Atoi(fields[0])
	if err != nil {
		return true
	}
	return code != 0
}

func remoteCodingExitCodeValueIsZero(value string) bool {
	value = strings.Trim(strings.TrimSpace(value), `"',`)
	if value == "" || value == "unknown" || value == "none" || value == "null" {
		return false
	}
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r < '0' || r > '9'
	})
	if len(fields) == 0 {
		return false
	}
	code, err := strconv.Atoi(fields[0])
	return err == nil && code == 0
}

type remoteHighRiskApprovalState struct {
	mu                 sync.Mutex
	highRiskFullAccess bool
	pathFullAccess     bool
	approvedDirs       map[string]bool
	callback           ScopeApprovalCallback
	auditApproval      func(ScopeApprovalRequest, ScopeApprovalDecision, string)
}

const (
	remoteHighRiskApprovalKind = "remote_high_risk_bash"
	remoteDirectoryWriteKind   = "remote_shell_directory_write"
	remotePathAccessKind       = "remote_path_access"
	remoteSSHBashToolName      = "ssh_bash"
)

func newRemoteHighRiskApprovalState(callback ScopeApprovalCallback, fullAccess bool) *remoteHighRiskApprovalState {
	return &remoteHighRiskApprovalState{
		highRiskFullAccess: fullAccess,
		pathFullAccess:     fullAccess,
		approvedDirs:       make(map[string]bool),
		callback:           callback,
	}
}

func (s *remoteHighRiskApprovalState) configure(callback ScopeApprovalCallback, fullAccess bool, preserveFullAccess bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.callback = callback
	if preserveFullAccess && (s.highRiskFullAccess || s.pathFullAccess) {
		return
	}
	s.highRiskFullAccess = fullAccess
	s.pathFullAccess = fullAccess
}

func (s *remoteHighRiskApprovalState) highRiskApproved() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.highRiskFullAccess
}

func (s *remoteHighRiskApprovalState) pathApproved() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pathFullAccess
}

// grantHighRiskFullAccess enables high-risk bash auto-allow without changing path trust.
func (s *remoteHighRiskApprovalState) grantHighRiskFullAccess() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.highRiskFullAccess = true
	s.mu.Unlock()
}

func (s *remoteHighRiskApprovalState) revokeHighRiskFullAccess() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.highRiskFullAccess = false
	s.mu.Unlock()
}

// grantPathFullAccess enables path auto-allow (no out-of-scope prompts).
func (s *remoteHighRiskApprovalState) grantPathFullAccess() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.pathFullAccess = true
	s.mu.Unlock()
}

func rememberRemoteScopeStickyDecision(handler *IMMessageHandler, loopCtx *LoopContext, stickyOwner string, req ScopeApprovalRequest, decision ScopeApprovalDecision) {
	if handler == nil || decision != ScopeApprovalFullAccess {
		return
	}
	userID, nested := stickyDecisionUser(loopCtx, stickyOwner)
	if userID == "" {
		return
	}
	switch req.Kind {
	case remoteHighRiskApprovalKind, localHighRiskApprovalKind:
		// Session-scoped high-risk trust for pure coding multi-turn continuity.
		handler.markStickyCodingSessionHighRiskAccess(userID)
	default:
		// A nested step must not turn its own workspace into the task tab's path trust.
		if nested {
			return
		}
		// Path/dir full access for remote path prompts → session path trust.
		handler.markStickyCodingSessionFullAccess(userID, "remote", req.ProjectPath)
		if dir := strings.TrimSpace(req.Directory); dir != "" {
			handler.rememberStickyApprovedDir(userID, dir)
		}
	}
}

func buildRemoteHighRiskApprovalCallback(handler *IMMessageHandler, loopCtx *LoopContext, onProgress func(string), maintenance bool) ScopeApprovalCallback {
	return buildRemoteHighRiskApprovalCallbackOwned(handler, loopCtx, "", onProgress, maintenance)
}

func buildRemoteHighRiskApprovalCallbackOwned(handler *IMMessageHandler, loopCtx *LoopContext, stickyOwner string, onProgress func(string), maintenance bool) ScopeApprovalCallback {
	return func(req ScopeApprovalRequest) ScopeApprovalDecision {
		req.Maintenance = maintenance
		if loopCtx != nil && loopCtx.IsCancelled() {
			recordScopeApprovalAudit(handler, "", req, ScopeApprovalDeny, "cancelled")
			return ScopeApprovalDeny
		}
		// The tier is read live: a task started while the tab was 请求授权 must
		// stop asking as soon as the user switches to 完全控制.
		if codingTaskFullControlGranted(handler, scopeApprovalOwner(loopCtx, stickyOwner)) {
			recordScopeApprovalAudit(handler, "", req, ScopeApprovalFullAccess, "full_control")
			return ScopeApprovalAllowOnce
		}
		// Shell/bash only. 工作区信任 and 以后允许 skip the dialog here too.
		if shellApprovalAutoAllowed(handler, scopeApprovalOwner(loopCtx, stickyOwner), req) {
			recordScopeApprovalAudit(handler, "", req, ScopeApprovalAllowOnce, shellApprovalSkipSource(handler, scopeApprovalOwner(loopCtx, stickyOwner)))
			return ScopeApprovalAllowOnce
		}
		if onProgress != nil {
			onProgress(remoteScopeApprovalProgressMessage(req))
		}
		responseCh := make(chan ScopeApprovalDecision, 1)
		approvalID := storePendingScopeApproval(handler, req, responseCh)
		if handler != nil && handler.app != nil {
			emitScopeApprovalEvent(handler.app, approvalID, req)
		}
		timeout := time.NewTimer(scopeApprovalTimeout)
		defer timeout.Stop()
		if loopCtx != nil {
			select {
			case decision := <-responseCh:
				recordScopeApprovalAudit(handler, approvalID, req, decision, "user")
				rememberRemoteScopeStickyDecision(handler, loopCtx, stickyOwner, req, decision)
				if shouldPersistRemoteScopeFullAccess(req, decision) && handler != nil && handler.app != nil {
					handler.app.persistSubAgentFullAccess()
				}
				return decision
			case <-loopCtx.CancelC:
				pendingScopeApprovals.Delete(approvalID)
				if handler != nil {
					emitScopeApprovalResolvedEvent(handler.app, approvalID)
				}
				recordScopeApprovalAudit(handler, approvalID, req, ScopeApprovalDeny, "cancelled")
				return ScopeApprovalDeny
			case <-timeout.C:
				pendingScopeApprovals.Delete(approvalID)
				if handler != nil {
					emitScopeApprovalResolvedEvent(handler.app, approvalID)
				}
				decision := remoteScopeApprovalTimeoutDecision(req)
				if onProgress != nil {
					onProgress(remoteScopeApprovalTimeoutProgress(req, decision))
				}
				recordScopeApprovalAudit(handler, approvalID, req, decision, "timeout")
				return decision
			}
		}
		select {
		case decision := <-responseCh:
			recordScopeApprovalAudit(handler, approvalID, req, decision, "user")
			rememberRemoteScopeStickyDecision(handler, loopCtx, stickyOwner, req, decision)
			if shouldPersistRemoteScopeFullAccess(req, decision) && handler != nil && handler.app != nil {
				handler.app.persistSubAgentFullAccess()
			}
			return decision
		case <-timeout.C:
			pendingScopeApprovals.Delete(approvalID)
			if handler != nil {
				emitScopeApprovalResolvedEvent(handler.app, approvalID)
			}
			decision := remoteScopeApprovalTimeoutDecision(req)
			recordScopeApprovalAudit(handler, approvalID, req, decision, "timeout")
			return decision
		}
	}
}

func shouldPersistRemoteScopeFullAccess(req ScopeApprovalRequest, decision ScopeApprovalDecision) bool {
	if decision != ScopeApprovalFullAccess {
		return false
	}
	// Command 以后允许 stays on the task tab. It must not flip the global
	// full-access switch, including when a local command is confirmed here.
	switch req.Kind {
	case remoteHighRiskApprovalKind, localHighRiskApprovalKind:
		return false
	default:
		return true
	}
}

func remoteScopeApprovalProgressMessage(req ScopeApprovalRequest) string {
	message := strings.TrimSpace(req.Message)
	remoteActor := "远程编码 SubAgent"
	if req.Maintenance {
		remoteActor = "远程维护"
	}
	switch req.Kind {
	case localHighRiskApprovalKind:
		return fmt.Sprintf("编码 SubAgent 请求执行高风险命令，等待确认...\n命令: %s\n工作目录: %s", req.Path, req.ProjectPath)
	case remoteHighRiskApprovalKind:
		return fmt.Sprintf("%s 请求执行高风险命令，等待确认...\n命令: %s\n工作目录: %s", remoteActor, req.Path, req.ProjectPath)
	case remoteDirectoryWriteKind:
		if message != "" {
			return fmt.Sprintf("%s 请求创建/写入目录，等待确认...\n目录: %s\n项目范围: %s\n%s", remoteActor, req.Directory, req.ProjectPath, message)
		}
		return fmt.Sprintf("%s 请求创建/写入目录，等待确认...\n目录: %s\n项目范围: %s", remoteActor, req.Directory, req.ProjectPath)
	default:
		if message != "" {
			return fmt.Sprintf("%s 请求访问项目目录外路径，等待确认...\n路径: %s\n项目范围: %s\n%s", remoteActor, req.Path, req.ProjectPath, message)
		}
		return fmt.Sprintf("%s 请求访问项目目录外路径，等待确认...\n路径: %s\n项目范围: %s", remoteActor, req.Path, req.ProjectPath)
	}
}

func remoteScopeApprovalTimeoutDecision(req ScopeApprovalRequest) ScopeApprovalDecision {
	return ScopeApprovalDeny
}

func remoteScopeApprovalTimeoutProgress(req ScopeApprovalRequest, decision ScopeApprovalDecision) string {
	if req.Kind == localHighRiskApprovalKind {
		return fmt.Sprintf("本地高风险命令确认超时，已拒绝执行: %s", req.Path)
	}
	if req.Kind == remoteDirectoryWriteKind || req.Kind == remotePathAccessKind || req.Kind == "" {
		return fmt.Sprintf("目录/路径确认超时，已拒绝访问: %s", req.Path)
	}
	return fmt.Sprintf("远程高风险命令确认超时，已拒绝执行: %s", req.Path)
}

func (s *remoteHighRiskApprovalState) check(command, workingDir, rejection string) string {
	if s == nil {
		return rejection
	}
	s.mu.Lock()
	if s.highRiskFullAccess {
		audit := s.auditApproval
		s.mu.Unlock()
		if audit != nil {
			audit(ScopeApprovalRequest{ToolName: remoteSSHBashToolName, Path: command, ProjectPath: workingDir, Directory: workingDir, Kind: remoteHighRiskApprovalKind}, ScopeApprovalFullAccess, "automatic")
		}
		return ""
	}
	callback := s.callback
	s.mu.Unlock()
	if callback == nil {
		return rejection
	}
	decision := callback(ScopeApprovalRequest{
		ToolName:    remoteSSHBashToolName,
		Path:        command,
		ProjectPath: workingDir,
		Directory:   workingDir,
		Kind:        remoteHighRiskApprovalKind,
		Message:     rejection,
		AutoAllow:   false,
	})
	switch decision {
	case ScopeApprovalAllowOnce:
		return ""
	case ScopeApprovalFullAccess:
		s.mu.Lock()
		s.highRiskFullAccess = true
		s.mu.Unlock()
		return ""
	default:
		return rejection
	}
}

// taskPermissionOwnerID is the coding-task tab whose 以后允许 / 完全控制 grant
// this agent must re-read. Nested children keep it separately because their
// loop context is not the parent session.
func (r *RemoteCodingSubAgent) taskPermissionOwnerID() string {
	if r == nil {
		return ""
	}
	if id := strings.TrimSpace(r.permissionOwnerID); id != "" {
		return id
	}
	if r.loopCtx != nil {
		return strings.TrimSpace(r.loopCtx.UserID)
	}
	return ""
}

// refreshTaskCommandAllowance re-reads the task tab's 以后允许 / 完全控制 grant
// so a child started before the user answered still skips later commands, and
// a child already running asks again after the user returns to 请求授权.
func (c *remoteCodingCallbacks) refreshTaskCommandAllowance() {
	if c == nil || c.agent == nil || c.agent.highRiskApproval == nil || c.agent.handler == nil {
		return
	}
	// No task tab to re-read. Keep an in-memory grant; an empty owner must not
	// look like the user switched back to 请求授权.
	owner := c.agent.taskPermissionOwnerID()
	if owner == "" {
		return
	}
	if c.agent.handler.taskCommandsAutoAllowed(owner) {
		if !c.agent.highRiskApproval.highRiskApproved() {
			c.agent.highRiskApproval.grantHighRiskFullAccess()
		}
		return
	}
	if c.agent.highRiskApproval.highRiskApproved() {
		c.agent.highRiskApproval.revokeHighRiskFullAccess()
	}
}

// guardRemoteShellCommand runs the ssh_bash guardrails for one command and
// returns the rejection the caller must surface, or "" when the command may
// execute. The ordering mirrors the local coding subagent: hard blocks come
// before anything the user can wave through, and a command the user already
// allowed is not queued up for a second prompt from a later guardrail.
//
// recordAsFailure reports whether the rejection belongs in the run evidence as
// a failed command. A high-risk refusal is deliberately left out: the user
// already saw and answered it on the approval channel.
func (c *remoteCodingCallbacks) guardRemoteShellCommand(command, workDir string) (rejection string, recordAsFailure bool) {
	c.refreshTaskCommandAllowance()
	// A read-only inquiry stays a hard block. Its run report states that the
	// turn modified nothing purely from the request kind, so approving a
	// command past this guardrail would make the report claim something untrue.
	if c != nil && c.agent != nil && c.agent.readOnlyInquiry {
		// The remote shell is bash. Single quotes hide & and |, so this check
		// stays on the original text. The local Windows guard rewrites a
		// command only when that host will run it with cmd.exe.
		if msg := rejectCodingInquiryShellCommand(command); msg != "" {
			return msg, true
		}
	}
	// A run/build/demo guardrail decides what runs without asking, not what may
	// run at all, so the user gets the final say instead of the agent
	// dead-ending and inventing a reason for the refusal.
	approved := false
	if c != nil && c.agent != nil && c.agent.operationalRequest {
		if guarded := rejectCodingOperationalShellCommand(command); guarded != "" {
			if msg := c.agent.highRiskApproval.checkTaskModeGuard(command, workDir, guarded); msg != "" {
				return msg, true
			}
			// The user allowed this exact command, so a later guardrail must
			// not raise a second prompt for the same call.
			approved = true
		}
	}
	// Hard block silenced git self-checks (no high-risk approval bypass).
	if msg := rejectSilencedGitSelfCheckCommand(command); msg != "" {
		return c.userFacingSafetyActorMessage(msg), true
	}
	if msg := rejectDisallowedCodingBashCommand(command); msg != "" && !approved {
		msg = c.userFacingSafetyActorMessage(msg)
		if c == nil || c.agent == nil {
			return msg, false
		}
		if hasOnlyDirectoryCreationShellMutation(strings.ToLower(strings.Join(strings.Fields(command), " "))) {
			return c.requireRemoteShellDirectoryWriteApproval(command, workDir, msg), false
		}
		return c.agent.highRiskApproval.check(command, workDir, msg), false
	}
	return "", false
}

// checkTaskModeGuard asks before running a command that a task-mode guardrail
// turned down. 完全控制, 工作区信任, and a prior 以后允许 skip the prompt the
// same way check does. 本次放行 stays one command; 以后允许 covers the rest of
// this task. 用户确认 is the only tier that still asks.
func (s *remoteHighRiskApprovalState) checkTaskModeGuard(command, workingDir, rejection string) string {
	if s == nil {
		return rejection
	}
	s.mu.Lock()
	if s.highRiskFullAccess {
		audit := s.auditApproval
		s.mu.Unlock()
		if audit != nil {
			audit(ScopeApprovalRequest{ToolName: remoteSSHBashToolName, Path: command, ProjectPath: workingDir, Directory: workingDir, Kind: remoteHighRiskApprovalKind}, ScopeApprovalFullAccess, "automatic")
		}
		return ""
	}
	callback := s.callback
	s.mu.Unlock()
	if callback == nil {
		return rejection
	}
	switch callback(ScopeApprovalRequest{
		ToolName:    remoteSSHBashToolName,
		Path:        command,
		ProjectPath: workingDir,
		Directory:   workingDir,
		Kind:        remoteHighRiskApprovalKind,
		Message:     rejection,
		AutoAllow:   false,
	}) {
	case ScopeApprovalAllowOnce:
		return ""
	case ScopeApprovalFullAccess:
		s.grantHighRiskFullAccess()
		return ""
	default:
		return rejection
	}
}

func (s *remoteHighRiskApprovalState) checkRemotePath(toolName, path, projectPath, kind, message string, allowDirDecision bool) string {
	if s == nil {
		return message
	}
	s.mu.Lock()
	if s.pathFullAccess {
		audit := s.auditApproval
		s.mu.Unlock()
		if audit != nil {
			audit(ScopeApprovalRequest{ToolName: toolName, Path: path, ProjectPath: projectPath, Directory: remotePathDir(path), Kind: kind}, ScopeApprovalFullAccess, "automatic")
		}
		return ""
	}
	if s.isApprovedLocked(path) {
		audit := s.auditApproval
		s.mu.Unlock()
		if audit != nil {
			audit(ScopeApprovalRequest{ToolName: toolName, Path: path, ProjectPath: projectPath, Directory: remotePathDir(path), Kind: kind}, ScopeApprovalAllowDir, "automatic")
		}
		return ""
	}
	callback := s.callback
	s.mu.Unlock()
	if callback == nil {
		return message
	}
	dir := remotePathDir(path)
	if kind == remoteDirectoryWriteKind {
		dir = remoteCleanPath(path)
	}
	decision := callback(ScopeApprovalRequest{
		ToolName:    toolName,
		Path:        path,
		ProjectPath: projectPath,
		Directory:   dir,
		Kind:        kind,
		Message:     message,
		AutoAllow:   false,
	})
	switch decision {
	case ScopeApprovalAllowOnce:
		return ""
	case ScopeApprovalAllowDir:
		if !allowDirDecision {
			return message
		}
		s.approveDir(dir)
		return ""
	case ScopeApprovalFullAccess:
		s.mu.Lock()
		s.pathFullAccess = true
		s.mu.Unlock()
		return ""
	default:
		return message
	}
}

func (s *remoteHighRiskApprovalState) isApprovedLocked(path string) bool {
	if s == nil || len(s.approvedDirs) == 0 {
		return false
	}
	clean := remoteCleanPath(path)
	for dir := range s.approvedDirs {
		dir = strings.TrimRight(dir, "/")
		if clean == dir || strings.HasPrefix(clean, dir+"/") {
			return true
		}
	}
	return false
}

func (s *remoteHighRiskApprovalState) approveDir(dir string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.approvedDirs == nil {
		s.approvedDirs = make(map[string]bool)
	}
	s.approvedDirs[remoteCleanPath(dir)] = true
}

func (c *remoteCodingCallbacks) sshReadFile(args map[string]interface{}) string {
	path := remoteArgStr(args, "path")
	if path == "" {
		return "错误: 需要 path 参数"
	}
	path = c.resolvePath(path)
	if msg := c.requireRemoteProjectScope("ssh_read_file", path); msg != "" {
		return msg
	}
	offset := remoteArgInt(args, 0, 0, 1000000, "offset", "start_line", "start", "startLine")
	limit := remoteArgInt(args, 0, 0, remoteReadFileMaxLines, "limit", "lines", "num_lines", "line_count")
	result := c.execSSH(remoteReadFileRangePythonCommand(path, offset, limit), 10)
	if remoteCodingToolOutcome(result) == "success" && remoteReadFileResultHasUsefulEvidence(result) {
		c.trackRemoteFileRead(path)
		c.noteRemoteObservedSource(path, remoteReadObservedSource(result))
		c.rememberRemotePathExistence(path, true)
		// The tool result is a numbered page for the model. Its bytes are not
		// the file: the PTY capture trims whitespace, and rejoining numbered
		// lines drops the file's trailing newline. The preview reads the file.
		if remoteReadCanUpdatePreview(offset) {
			c.publishPreviewAfterMutation(path, "", "read", false, false)
		}
	} else if remoteCodingPathLookupLooksUnsuccessful(result) {
		c.rememberRemotePathExistence(path, false)
	}
	return result
}

func (c *remoteCodingCallbacks) rememberRemotePathExistence(path string, exists bool) {
	if c == nil || strings.TrimSpace(path) == "" {
		return
	}
	if c.knownExisting == nil {
		c.knownExisting = make(map[string]bool)
	}
	c.knownExisting[remoteCleanPath(path)] = exists
}

func remoteReadCanUpdatePreview(offset int) bool { return offset <= 1 }

func remoteSourcePreviewActive(c *remoteCodingCallbacks) bool {
	return c != nil && c.agent != nil && c.agent.sourcePreviewEnabled && c.agent.handler != nil && c.agent.handler.app != nil && c.agent.handler.app.codeEventEmitter != nil
}

func (c *remoteCodingCallbacks) readPreviewIfActive(path string) (string, bool, bool) {
	if !remoteSourcePreviewActive(c) {
		return "", false, false
	}
	return c.readRemotePreviewContent(path)
}

func (c *remoteCodingCallbacks) publishPreviewAfterMutation(path, original, opType string, originalTruncated, originalMissing bool) {
	updated, ok, truncated := c.readPreviewIfActive(path)
	if !ok {
		return
	}
	original, originalMissing, truncated = remotePreviewDelivery(original, originalTruncated, truncated, originalMissing)
	c.emitRemoteCodePreview(path, updated, original, opType, truncated, originalMissing)
}

// remotePreviewDelivery decides what a source-preview event claims.
// The banner describes the bytes on screen, so only the current capture can
// set it. A cut before-image is not the prior file: diffing it would invent
// edits in the unseen tail, and the UI skips that diff whenever the current
// capture is itself a leading chunk. Either case drops the before-image
// instead of shipping bytes the pane will not compare.
func remotePreviewDelivery(original string, originalTruncated, currentTruncated, originalMissing bool) (string, bool, bool) {
	if currentTruncated || originalTruncated {
		return "", true, currentTruncated
	}
	return original, originalMissing, false
}

func remoteReadFileResultHasUsefulEvidence(result string) bool {
	if strings.TrimSpace(result) == "" || strings.Contains(result, "[remote read_file binary/non-UTF8:") {
		return false
	}
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		tab := strings.IndexByte(line, '\t')
		if tab <= 0 {
			continue
		}
		if _, err := strconv.Atoi(line[:tab]); err == nil {
			return true
		}
	}
	return strings.Contains(result, "[remote read_file EOF: offset 1 is beyond scanned file length 0]")
}

func remotePythonCommand(script string) string {
	// The SSH/PTTY command layer can normalize literal newlines. Python's
	// indentation then becomes invalid, which previously made post-edit reads
	// fail and left the source-preview panel empty. Transfer the complete script
	// as one shell-safe token and decode it only on the remote host.
	encoded := base64EncodeString(script)
	return "python3 -c \"$(printf '%s' " + remoteShellQuote(encoded) + " | base64 -d)\""
}

// remoteReadFileMaxLines is the most lines one agent ssh_read_file page
// returns. It bounds model context. It is not the source-preview budget.
const remoteReadFileMaxLines = 2000

// remotePreviewEndPrefix is the last line of a preview capture. The digit
// says whether the file continued past the byte budget, and bytes= is the
// exact file length that line frames. Bytes outside that length are channel
// noise, not source. It is not the agent page marker.
const remotePreviewEndPrefix = "[remote preview end truncated="

// remotePreviewBinaryMarker means the remote file is not UTF-8 text.
const remotePreviewBinaryMarker = "[remote preview binary]"

// remotePreviewMaxCaptureBytes is the most file bytes a source preview
// captures. It stays under the exec channel's 1MB silent cap so the
// completeness trailer cannot be cut off. A file that fits is the whole
// file; a file that does not is a real leading chunk.
func remotePreviewMaxCaptureBytes() int {
	const execChannelCap = 1 << 20
	const trailerRoom = 256
	budget := maxCodeFileSize
	if budget > execChannelCap-trailerRoom {
		budget = execChannelCap - trailerRoom
	}
	return budget
}

func remoteReadFileRangePythonCommand(path string, offset, limit int) string {
	pathB64 := base64EncodeString(path)
	if offset <= 0 {
		offset = 1
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > remoteReadFileMaxLines {
		limit = remoteReadFileMaxLines
	}
	script := fmt.Sprintf(strings.Join([]string{
		"import pathlib, base64, sys, difflib",
		"p = pathlib.Path(base64.b64decode('%s').decode('utf-8'))",
		"start = %d",
		"limit = %d",
		"if start < 1:",
		"    start = 1",
		"shown = 0",
		"last_lineno = 0",
		"try:",
		"    with p.open('r', encoding='utf-8', errors='strict') as f:",
		"        for lineno, line in enumerate(f, start=1):",
		"            last_lineno = lineno",
		"            if lineno < start:",
		"                continue",
		"            if shown >= limit:",
		"                sys.stdout.write('\\n[remote read_file truncated: showing lines %%d-%%d; call again with offset=%%d]\\n' %% (start, lineno - 1, lineno))",
		"                break",
		"            sys.stdout.write(f'{lineno}\\t{line}')",
		"            shown += 1",
		"except UnicodeDecodeError:",
		"    size = p.stat().st_size",
		"    sys.stdout.write('[remote read_file binary/non-UTF8: %%d bytes; text line range unavailable for offset=%%d limit=%%d]\\n' %% (size, start, limit))",
		"    sys.exit(0)",
		"if shown == 0 and start > last_lineno:",
		"    sys.stdout.write('[remote read_file EOF: offset %%d is beyond scanned file length %%d]\\n' %% (start, last_lineno))",
	}, "\n"), pathB64, offset, limit)
	return remotePythonCommand(script)
}

func (c *remoteCodingCallbacks) sshWriteFile(args map[string]interface{}) string {
	path := remoteArgStr(args, "path")
	content, hasContent := remoteArgRawStr(args, "content")
	if path == "" || !hasContent {
		return "错误: 需要 path 和 content 参数"
	}
	path = c.resolvePath(path)
	if msg := c.requireRemoteProjectScope("ssh_write_file", path); msg != "" {
		return msg
	}

	// Capture the existing remote content before mutation so the preview can show a diff.
	original, originalAvailable, originalTruncated := c.readPreviewIfActive(path)
	firstMutation := c.remoteFileMutationCount(path) == 0
	if firstMutation {
		if originalAvailable && !originalTruncated && !remoteTextExceedsLineDiffCap(original) {
			c.rememberRemoteFileLineBaseline(path, original)
		} else {
			c.captureRemoteFileLineBaseline(path)
		}
	}

	// For large content (>32KB), write in chunks to avoid PTY buffer overflow.
	if len(content) > 32*1024 {
		result := c.sshWriteFileLarge(path, content)
		if remoteCodingToolOutcome(result) == "success" {
			created := remoteWriteFileResultCreated(result)
			c.trackRemoteFileChanged(path, created)
			opType := "modify"
			if created {
				opType = "create"
			}
			c.publishPreviewAfterMutation(path, original, opType, originalTruncated, !created && !originalAvailable)
		}
		return result
	}

	// Use base64 encoding embedded directly in Python code — no pipes needed.
	// This is PTY-safe since the entire command is a single python3 -c invocation.
	pyScript := remoteWriteFilePythonCommand(path, content)

	result := c.execSSH(pyScript, 15)
	formatted := remoteWriteFileResult(path, len(content), result, false)
	if remoteCodingToolOutcome(formatted) == "success" {
		created := remoteWriteFileResultCreated(result)
		if created && c.remoteFileMutationCount(path) == 0 {
			c.rememberRemoteEmptyFileLineBaseline(path)
		}
		if added, removed, ok := remoteDiffStatFromCommandResult(result); ok && !c.hasRemoteFileLineBaseline(path) {
			c.rememberRemoteFileLineDelta(path, added, removed, true, true)
		}
		c.trackRemoteFileChanged(path, created)
		opType := "modify"
		if created {
			opType = "create"
		}
		c.publishPreviewAfterMutation(path, original, opType, originalTruncated, !created && !originalAvailable)
	}
	return formatted
}

func remoteDiffStatFromCommandResult(commandResult string) (added, removed int, ok bool) {
	for _, line := range strings.Split(commandResult, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "DIFF added=") {
			continue
		}
		if n, err := fmt.Sscanf(line, "DIFF added=%d removed=%d", &added, &removed); err == nil && n == 2 {
			return added, removed, true
		}
	}
	return 0, 0, false
}

func remoteWriteFileResult(path string, contentLen int, commandResult string, chunked bool) string {
	if remoteCodingToolResultLooksFailed(commandResult) || !remoteWriteFileResultHasOK(commandResult) {
		return fmt.Sprintf("写入失败: %s", commandResult)
	}
	createdText := "created=false，覆盖了已有文件"
	if remoteWriteFileResultCreated(commandResult) {
		createdText = "created=true，新文件"
	}
	if chunked {
		return fmt.Sprintf("已写入 %s (%d bytes, chunked, %s)", path, contentLen, createdText)
	}
	return fmt.Sprintf("已写入 %s (%d bytes, %s)", path, contentLen, createdText)
}

func remoteWriteFileResultCreated(commandResult string) bool {
	for _, line := range strings.Split(commandResult, "\n") {
		if strings.TrimSpace(strings.ToLower(line)) == "ok created=true" {
			return true
		}
	}
	return false
}

func remoteWriteFileResultHasOK(commandResult string) bool {
	for _, line := range strings.Split(commandResult, "\n") {
		line = strings.TrimSpace(line)
		if line == "OK" || line == "OK created=true" || line == "OK created=false" {
			return true
		}
	}
	return false
}

func remoteWriteFilePythonCommand(path, content string) string {
	pathB64 := base64EncodeString(path)
	contentB64 := base64EncodeString(content)
	script := fmt.Sprintf(strings.Join([]string{
		"import pathlib, base64, difflib",
		"p = pathlib.Path(base64.b64decode('%s').decode('utf-8'))",
		"created = not p.exists()",
		"p.parent.mkdir(parents=True, exist_ok=True)",
		"data = base64.b64decode('%s')",
		"before = p.read_bytes() if p.exists() else b''",
		"def diff_lines(raw):",
		"    try:",
		"        text = raw.decode('utf-8')",
		"    except UnicodeDecodeError:",
		"        return None",
		"    parts = text.split(chr(10))",
		"    lines = [part + chr(10) for part in parts[:-1]]",
		"    if parts[-1]:",
		"        lines.append(parts[-1])",
		"    return lines",
		"def line_diff(a, b):",
		"    if len(a) + len(b) > 4194304:",
		"        return None",
		"    al = diff_lines(a)",
		"    bl = diff_lines(b)",
		"    if al is None or bl is None:",
		"        return None",
		"    if len(al) > 20000 or len(bl) > 20000:",
		"        return None",
		"    added = 0",
		"    removed = 0",
		"    for tag, i1, i2, j1, j2 in difflib.SequenceMatcher(None, al, bl).get_opcodes():",
		"        if tag == 'replace':",
		"            removed += i2 - i1",
		"            added += j2 - j1",
		"        elif tag == 'delete':",
		"            removed += i2 - i1",
		"        elif tag == 'insert':",
		"            added += j2 - j1",
		"    return added, removed",
		"p.write_bytes(data)",
		"print('OK created=' + str(created).lower())",
		"diff = line_diff(before, data)",
		"if diff is not None:",
		"    print('DIFF added=%%d removed=%%d' %% diff)",
	}, "\n"), pathB64, contentB64)
	return remotePythonCommand(script)
}

// sshWriteFileLarge handles files >32KB by writing in base64 chunks.
func (c *remoteCodingCallbacks) sshWriteFileLarge(path, content string) string {
	// Write full base64 to a temp file, then decode it.
	b64 := base64EncodeString(content)
	tmpPath := "/tmp/maclaw_write_" + fmt.Sprintf("%d", time.Now().UnixNano())

	// Write base64 data in chunks of 48KB using append mode.
	chunkSize := 48 * 1024
	for i := 0; i < len(b64); i += chunkSize {
		end := i + chunkSize
		if end > len(b64) {
			end = len(b64)
		}
		chunk := b64[i:end]
		cmd := remoteWriteFileLargeChunkCommand(tmpPath, chunk, i > 0)
		result := c.execSSH(cmd, 10)
		if remoteCodingToolResultLooksFailed(result) {
			return fmt.Sprintf("写入失败（分块传输）: %s", result)
		}
	}

	// Decode and move to target path.
	decodeCmd := remoteWriteFileLargeDecodeCommand(path, tmpPath)

	result := c.execSSH(decodeCmd, 15)
	if remoteWriteFileResultHasOK(result) {
		if remoteWriteFileResultCreated(result) {
			c.rememberRemoteEmptyFileLineBaseline(path)
		}
		if added, removed, ok := remoteDiffStatFromCommandResult(result); ok && !c.hasRemoteFileLineBaseline(path) {
			c.rememberRemoteFileLineDelta(path, added, removed, true, true)
		}
	}
	return remoteWriteFileResult(path, len(content), result, true)
}

func remoteWriteFileLargeChunkCommand(tmpPath, chunk string, appendMode bool) string {
	op := ">"
	if appendMode {
		op = ">>"
	}
	return fmt.Sprintf("printf %%s %s %s %s", remoteShellQuote(chunk), op, remoteShellQuote(tmpPath))
}

func remoteWriteFileLargeDecodeCommand(path, tmpPath string) string {
	pathB64 := base64EncodeString(path)
	tmpPathB64 := base64EncodeString(tmpPath)
	script := fmt.Sprintf(strings.Join([]string{
		"import pathlib, base64, difflib",
		"p = pathlib.Path(base64.b64decode('%s').decode('utf-8'))",
		"created = not p.exists()",
		"p.parent.mkdir(parents=True, exist_ok=True)",
		"tmp = base64.b64decode('%s').decode('utf-8')",
		"data = base64.b64decode(open(tmp).read())",
		"before = p.read_bytes() if p.exists() else b''",
		"def diff_lines(raw):",
		"    try:",
		"        text = raw.decode('utf-8')",
		"    except UnicodeDecodeError:",
		"        return None",
		"    parts = text.split(chr(10))",
		"    lines = [part + chr(10) for part in parts[:-1]]",
		"    if parts[-1]:",
		"        lines.append(parts[-1])",
		"    return lines",
		"def line_diff(a, b):",
		"    if len(a) + len(b) > 4194304:",
		"        return None",
		"    al = diff_lines(a)",
		"    bl = diff_lines(b)",
		"    if al is None or bl is None:",
		"        return None",
		"    if len(al) > 20000 or len(bl) > 20000:",
		"        return None",
		"    added = 0",
		"    removed = 0",
		"    for tag, i1, i2, j1, j2 in difflib.SequenceMatcher(None, al, bl).get_opcodes():",
		"        if tag == 'replace':",
		"            removed += i2 - i1",
		"            added += j2 - j1",
		"        elif tag == 'delete':",
		"            removed += i2 - i1",
		"        elif tag == 'insert':",
		"            added += j2 - j1",
		"    return added, removed",
		"p.write_bytes(data)",
		"print('OK created=' + str(created).lower())",
		"diff = line_diff(before, data)",
		"if diff is not None:",
		"    print('DIFF added=%%d removed=%%d' %% diff)",
	}, "\n"), pathB64, tmpPathB64)
	return fmt.Sprintf("%s && rm -f %s", remotePythonCommand(script), remoteShellQuote(tmpPath))
}

func (c *remoteCodingCallbacks) sshEditFile(args map[string]interface{}) string {
	path := remoteArgStr(args, "path")
	oldStr, hasOldStr := remoteArgRawStr(args, "old_str")
	newStr, hasNewStr := remoteArgRawStr(args, "new_str")
	if path == "" || !hasOldStr || oldStr == "" || !hasNewStr {
		return "错误: 需要 path、old_str 和 new_str 参数"
	}
	path = c.resolvePath(path)
	if msg := c.requireRemoteProjectScope("ssh_edit_file", path); msg != "" {
		return msg
	}

	// Capture the existing remote content before mutation so the preview can show a diff.
	original, originalAvailable, originalTruncated := c.readPreviewIfActive(path)
	firstMutation := c.remoteFileMutationCount(path) == 0
	if firstMutation {
		if originalAvailable && !originalTruncated && !remoteTextExceedsLineDiffCap(original) {
			c.rememberRemoteFileLineBaseline(path, original)
		} else {
			c.captureRemoteFileLineBaseline(path)
		}
	}

	// Use base64 to safely transfer old/new strings without heredoc terminator conflicts.
	pyScript := remoteEditFilePythonCommand(path, oldStr, newStr)

	result := c.execSSH(pyScript, 15)
	formatted := remoteEditFileResult(path, result)
	if remoteCodingToolOutcome(formatted) == "success" {
		if added, removed, ok := remoteDiffStatFromCommandResult(result); ok && !c.hasRemoteFileLineBaseline(path) {
			c.rememberRemoteFileLineDelta(path, added, removed, true, false)
		}
		c.trackRemoteFileChanged(path, false)
		c.publishPreviewAfterMutation(path, original, "modify", originalTruncated, !originalAvailable)
	}
	return formatted
}

// readRemotePreviewContent loads a remote text file for the source preview.
// The agent page protocol is not used: its truncation line means the model
// should request the next page. The preview cut is the byte budget, and the
// read runs on an exec channel so the PTY ring cannot drop the head.
// A capture that lost its completeness trailer is omitted.
func (c *remoteCodingCallbacks) readRemotePreviewContent(path string) (string, bool, bool) {
	raw, err := c.execPreviewChannel(remotePreviewFileCommand(path), 20)
	if err != nil {
		return "", false, false
	}
	content, truncated, ok := parseRemotePreviewCapture(raw)
	if !ok || len(content) > maxCodeFileSize || !isCodePreviewTextContent([]byte(content)) {
		return "", false, false
	}
	return content, true, truncated
}

// execPreviewChannel runs one preview read on the session's exec channel.
// It does not fall back to the interactive PTY: that scrollback drops lines
// past its ring without saying the capture is incomplete.
func (c *remoteCodingCallbacks) execPreviewChannel(command string, waitSec int) (string, error) {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return "", fmt.Errorf("remote preview handler unavailable")
	}
	sessionID := strings.TrimSpace(c.agent.sessionID)
	workDir := strings.TrimSpace(c.agent.projectDir)
	if sessionID == "" || workDir == "" {
		return "", fmt.Errorf("remote preview channel binding is incomplete")
	}
	expected := guiRemoteCodingTargetIdentity(c.agent.handler, sessionID, workDir)
	if expected == "" {
		return "", fmt.Errorf("remote preview channel target is unavailable")
	}
	ctx, cancel := c.executionContext()
	defer cancel()
	result, err := c.agent.handler.sshExecChannelResult(ctx, sessionID, command, waitSec, expected, workDir)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		detail := strings.TrimSpace(result.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(result.Stdout)
		}
		if detail == "" {
			detail = fmt.Sprintf("exit %d", result.ExitCode)
		}
		return "", fmt.Errorf("%s", detail)
	}
	// Stdout is the file plus its completeness trailer. Compacting it or
	// appending stderr rewrites source bytes and can drop the trailer.
	return result.Stdout, nil
}

// remotePreviewFileCommand reads path until EOF or the preview byte budget
// and appends a completeness trailer. It does not number lines or stop at
// an agent page.
func remotePreviewFileCommand(path string) string {
	script := strings.Join([]string{
		"import pathlib, base64, sys",
		"p = pathlib.Path(base64.b64decode('" + base64EncodeString(path) + "').decode('utf-8'))",
		"try:",
		"    preview_file = p.open('rb')",
		"except OSError as exc:",
		"    sys.stderr.write(str(exc) + '\\n')",
		"    sys.exit(1)",
		"with preview_file:",
		indentNonEmptyLines(remotePreviewCapturePythonBody(), "    "),
	}, "\n")
	return remotePythonCommand(script)
}

// remotePreviewCapturePythonBody reads the already-open binary preview_file.
// Callers indent it into their own with-block. The trailer is always written
// when the bytes are text, so a missing trailer means the capture was cut.
func remotePreviewCapturePythonBody() string {
	return strings.NewReplacer(
		"@@BUDGET@@", strconv.Itoa(remotePreviewMaxCaptureBytes()),
		"@@BINARY@@", remotePreviewBinaryMarker,
		"@@END@@", remotePreviewEndPrefix,
	).Replace(strings.TrimSpace(`
try:
    budget = @@BUDGET@@
    buf = bytearray()
    preview_truncated = False
    while len(buf) <= budget:
        chunk = preview_file.read(65536)
        if not chunk:
            break
        room = budget + 1 - len(buf)
        if len(chunk) > room:
            buf += chunk[:room]
            preview_truncated = True
            break
        buf += chunk
except OSError as exc:
    sys.stderr.write(str(exc) + '\n')
    sys.exit(1)
data = bytes(buf)
if len(data) > budget:
    data = data[:budget]
    preview_truncated = True
if preview_truncated and data:
    i = len(data) - 1
    cont = 0
    while i >= 0 and cont < 3 and (data[i] & 0xC0) == 0x80:
        cont += 1
        i -= 1
    if i < 0:
        data = b''
    else:
        lead = data[i]
        need = 0
        if (lead & 0x80) == 0:
            data = data[:i + 1]
        elif (lead & 0xE0) == 0xC0:
            need = 2
        elif (lead & 0xF0) == 0xE0:
            need = 3
        elif (lead & 0xF8) == 0xF0:
            need = 4
        if need and cont + 1 < need:
            data = data[:i]
        elif (lead & 0x80) and need == 0:
            data = data[:i]
try:
    data.decode('utf-8')
except UnicodeDecodeError:
    sys.stdout.buffer.write(b'@@BINARY@@\n')
    sys.exit(0)
if b'\x00' in data:
    sys.stdout.buffer.write(b'@@BINARY@@\n')
    sys.exit(0)
sys.stdout.buffer.write(data)
sys.stdout.buffer.write(('\n@@END@@%d bytes=%d]\n' % (1 if preview_truncated else 0, len(data))).encode('ascii'))
`))
}

func indentNonEmptyLines(body, prefix string) string {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			lines[i] = prefix + line
		}
	}
	return strings.Join(lines, "\n")
}

// parseRemotePreviewCapture splits a preview capture into file bytes and the
// completeness trailer. The trailer carries the file's byte length, so a
// prefix the channel added is not source. ok is false when the trailer is
// missing, the length does not fit, or the framed bytes are not text.
func parseRemotePreviewCapture(raw string) (content string, truncated bool, ok bool) {
	if remotePreviewCaptureIsBinary(raw) || strings.TrimSpace(raw) == "" {
		return "", false, false
	}
	trimmed := strings.TrimSuffix(raw, "\n")
	idx := strings.LastIndex(trimmed, "\n")
	body, last := "", trimmed
	if idx >= 0 {
		body, last = trimmed[:idx], trimmed[idx+1:]
	}
	truncated, n, trailerOK := parseRemotePreviewTrailer(last)
	if !trailerOK || n > len(body) {
		return "", false, false
	}
	body = body[len(body)-n:]
	if strings.Contains(body, "\x00") || !isCodePreviewTextContent([]byte(body)) {
		return "", false, false
	}
	return body, truncated, true
}

func parseRemotePreviewTrailer(last string) (truncated bool, n int, ok bool) {
	if !strings.HasPrefix(last, remotePreviewEndPrefix) || !strings.HasSuffix(last, "]") {
		return false, 0, false
	}
	flag := strings.TrimSuffix(strings.TrimPrefix(last, remotePreviewEndPrefix), "]")
	bit, count, found := strings.Cut(flag, " bytes=")
	if !found || (bit != "0" && bit != "1") || count == "" {
		return false, 0, false
	}
	parsed, err := strconv.Atoi(count)
	if err != nil || parsed < 0 {
		return false, 0, false
	}
	return bit == "1", parsed, true
}

// remotePreviewCaptureIsBinary reports the script's binary signal. The script
// writes that marker as its only stdout line and exits. A channel prefix can
// precede it, so the signal is the last line, not the whole capture. A source
// file that merely mentions the marker still ends with the text trailer.
func remotePreviewCaptureIsBinary(raw string) bool {
	line := strings.TrimSpace(raw)
	if line == "" {
		return false
	}
	if i := strings.LastIndex(line, "\n"); i >= 0 {
		line = strings.TrimSpace(line[i+1:])
	}
	return line == remotePreviewBinaryMarker
}

func remotePreviewOutputIsTruncated(result string) bool {
	// Agent page marker or a spliced PTY capture. This does not decide the
	// preview banner; the preview banner follows the byte-budget trailer.
	return remotePreviewOutputIsTransportTruncated(result) || strings.Contains(result, "[remote read_file truncated:")
}

func remotePreviewOutputIsTransportTruncated(result string) bool {
	return strings.Contains(result, "... (truncated) ...")
}

// extractRemoteReadPreviewContent removes the SSH command envelope and the
// line-number prefixes deliberately returned to the agent by ssh_read_file.
func extractRemoteReadPreviewContent(result string) string {
	lines := strings.Split(result, "\n")
	content := make([]string, 0, len(lines))
	for _, line := range lines {
		tab := strings.IndexByte(line, '\t')
		if tab <= 0 {
			continue
		}
		if _, err := strconv.Atoi(line[:tab]); err != nil {
			continue
		}
		content = append(content, line[tab+1:])
	}
	return strings.Join(content, "\n")
}

// emitRemoteCodePreview bridges SSH tool output to the existing source preview.
// Unscoped events (no local tab path) are skipped so they cannot land on other tasks.
func (c *remoteCodingCallbacks) emitRemoteCodePreview(path, content, original, opType string, previewTruncated, originalMissing bool) {
	if !remoteSourcePreviewActive(c) {
		return
	}
	routePath := c.previewRouteProjectPath()
	if routePath == "" {
		log.Printf("[remote-source-preview] skip unscoped file session=%q path=%q", c.agent.sourcePreviewSessionID, path)
		return
	}
	log.Printf("[remote-source-preview] emit file session=%q path=%q op=%s content_len=%d truncated=%v original_missing=%v project=%q", c.agent.sourcePreviewSessionID, path, opType, len(content), previewTruncated, originalMissing, routePath)
	c.agent.handler.app.codeEventEmitter.EmitCodeFileEvent(buildRemoteCodingCodeFileEvent(
		c.agent.sourcePreviewSessionID,
		routePath,
		path,
		content,
		original,
		opType,
		previewTruncated,
		originalMissing,
	))
}

// previewRouteProjectPath is the frontend tab project path for code events.
// Remote SSH workDir/projectDir must not be used: they are not local tab paths.
func (c *remoteCodingCallbacks) previewRouteProjectPath() string {
	if c == nil {
		return ""
	}
	return remoteCodingPreviewRouteProjectPath(c.agent)
}

func remoteCodingPreviewRouteProjectPath(r *RemoteCodingSubAgent) string {
	if r == nil || r.loopCtx == nil {
		return ""
	}
	return projectPathFromSessionOwnerID(r.loopCtx.UserID)
}

// buildRemoteCodingCodeFileEvent builds a code:file_update payload for remote coding.
// Writes (create/modify) force the right-hand pane open; a read only fills a
// background tab so exploration cannot pop the pane over the user's screen.
// projectPath is the local tab identity, never the remote SSH path.
func buildRemoteCodingCodeFileEvent(sessionID, projectPath, path, content, original, opType string, previewTruncated, originalMissing bool) CodeFileEvent {
	op := strings.ToLower(strings.TrimSpace(opType))
	if op == "" {
		op = "modify"
	}
	forceOpen := op != "read"
	return CodeFileEvent{
		SessionID:        sessionID,
		FilePath:         path,
		FileName:         pathpkg.Base(path),
		AbsPath:          path,
		Content:          content,
		Original:         original,
		OpType:           op,
		Language:         detectLanguageFromExt(path),
		ForceOpen:        forceOpen,
		AutoOpenPreview:  forceOpen,
		PreviewTruncated: previewTruncated,
		OriginalMissing:  originalMissing,
		ProjectPath:      strings.TrimSpace(projectPath),
	}
}

func remoteEditFileResult(path string, commandResult string) string {
	if remoteCodingToolResultLooksFailed(commandResult) || !remoteEditFileResultHasOK(commandResult) {
		failure := fmt.Sprintf("编辑失败: %s", strings.TrimSpace(commandResult))
		if hint := remoteEditFileRecoveryHint(commandResult); hint != "" {
			return failure + "\n" + hint
		}
		return failure
	}
	return fmt.Sprintf("已编辑 %s", path)
}

func remoteEditFileRecoveryHint(commandResult string) string {
	switch {
	case strings.Contains(commandResult, "old_str not found"):
		// A missed match is not the "one edit cannot hold the change" case.
		// The overwrite contract stays in the preamble and tool schemas.
		return "先 ssh_read_file 读取当前内容，再用当前文本重试 ssh_edit_file。"
	case strings.Contains(commandResult, "must be unique"):
		return "old_str 命中了多处。先 ssh_read_file，把 old_str 加长到唯一匹配后再重试 ssh_edit_file。不要改用 ssh_write_file。"
	case strings.Contains(commandResult, "file not found"):
		return "目标文件不存在。若路径写错，改正路径后重试 ssh_edit_file。新建用 ssh_write_file。"
	default:
		return ""
	}
}

func remoteEditFileResultHasOK(commandResult string) bool {
	for _, line := range strings.Split(commandResult, "\n") {
		if strings.TrimSpace(line) == "OK: replaced 1 occurrence" {
			return true
		}
	}
	return false
}

func remoteEditFilePythonCommand(path, oldStr, newStr string) string {
	pathB64 := base64EncodeString(path)
	oldB64 := base64EncodeString(oldStr)
	newB64 := base64EncodeString(newStr)
	// newline='' keeps the remote file's own CR/LF/CRLF bytes. Python's
	// default text mode would translate them on the way in and write the
	// whole file back as os.linesep. The match itself follows
	// tool.ReplaceTextPassage: a line break is one logical character, and
	// only the inserted span adopts the matched span's convention.
	script := fmt.Sprintf(strings.Join([]string{
		"import pathlib, base64, sys, difflib",
		"p = pathlib.Path(base64.b64decode('%s').decode('utf-8'))",
		"if not p.exists():",
		"    print('ERROR: file not found: ' + str(p))",
		"    sys.exit(0)",
		"with p.open(encoding='utf-8', newline='') as f:",
		"    text = f.read()",
		"old = base64.b64decode('%s').decode('utf-8')",
		"new = base64.b64decode('%s').decode('utf-8')",
		"def diff_lines(text):",
		"    parts = text.split(chr(10))",
		"    lines = [part + chr(10) for part in parts[:-1]]",
		"    if parts[-1]:",
		"        lines.append(parts[-1])",
		"    return lines",
		"def norm(s):",
		"    return s.replace('\\r\\n', '\\n').replace('\\r', '\\n')",
		"def uniform_ending(body):",
		"    kind = ''",
		"    i = 0",
		"    n = len(body)",
		"    while i < n:",
		"        if body.startswith('\\r\\n', i):",
		"            br = '\\r\\n'",
		"            i += 2",
		"        elif body[i] in '\\r\\n':",
		"            br = body[i]",
		"            i += 1",
		"        else:",
		"            i += 1",
		"            continue",
		"        if not kind:",
		"            kind = br",
		"        elif br != kind:",
		"            return None",
		"    return kind",
		"def origin_of(s):",
		"    origin = []",
		"    i = 0",
		"    n = len(s)",
		"    while i < n:",
		"        origin.append(i)",
		"        if s.startswith('\\r\\n', i):",
		"            i += 2",
		"        elif s[i] in '\\r\\n':",
		"            i += 1",
		"        else:",
		"            i += 1",
		"    origin.append(n)",
		"    return origin",
		"def ending_of(span):",
		"    i = 0",
		"    while i < len(span):",
		"        if span.startswith('\\r\\n', i):",
		"            return '\\r\\n'",
		"        if span[i] in '\\r\\n':",
		"            return span[i]",
		"        i += 1",
		"    return ''",
		"def file_ending(body):",
		"    crlf = body.count('\\r\\n')",
		"    lf = body.count('\\n') - crlf",
		"    cr = body.count('\\r') - crlf",
		"    if crlf >= lf and crlf >= cr and crlf:",
		"        return '\\r\\n'",
		"    if lf >= cr and lf:",
		"        return '\\n'",
		"    if cr:",
		"        return '\\r'",
		"    return '\\n'",
		"def locate(hay, needle):",
		"    count = 0",
		"    first = -1",
		"    start = 0",
		"    while needle and start < len(hay):",
		"        found = hay.find(needle, start)",
		"        if found < 0:",
		"            break",
		"        if count == 0:",
		"            first = found",
		"        count += 1",
		"        start = found + len(needle)",
		"    return count, first",
		"ending = uniform_ending(text)",
		"if ending is None:",
		"    logical_text = norm(text)",
		"    logical_old = norm(old)",
		"    count, at = locate(logical_text, logical_old)",
		"    insert = ''",
		"elif not ending:",
		"    if '\\r' in old or '\\n' in old:",
		"        count, at = 0, -1",
		"        insert = ''",
		"    else:",
		"        count, at = locate(text, old)",
		"        enc_old = old",
		"        ending = '\\n'",
		"        insert = norm(new) if ('\\r' in new or '\\n' in new) else new",
		"else:",
		"    enc_old = norm(old).replace('\\n', ending)",
		"    count, at = locate(text, enc_old)",
		"    insert = norm(new).replace('\\n', ending)",
		"if count == 0:",
		"    print('ERROR: old_str not found in file')",
		"elif count > 1:",
		"    print('ERROR: old_str matches ' + str(count) + ' locations (must be unique)')",
		"else:",
		"    if ending:",
		"        a = at",
		"        b = at + len(enc_old)",
		"    else:",
		"        origin = origin_of(text)",
		"        a = origin[at]",
		"        b = origin[at + len(logical_old)]",
		"        insert = norm(new).replace('\\n', ending_of(text[a:b]) or file_ending(text))",
		"    updated = text[:a] + insert + text[b:]",
		"    with p.open('w', encoding='utf-8', newline='') as f:",
		"        f.write(updated)",
		"    print('OK: replaced 1 occurrence')",
		"    if len(text) + len(updated) <= 4194304:",
		"        al = diff_lines(text)",
		"        bl = diff_lines(updated)",
		"        if len(al) <= 20000 and len(bl) <= 20000:",
		"            added = 0",
		"            removed = 0",
		"            for tag, i1, i2, j1, j2 in difflib.SequenceMatcher(None, al, bl).get_opcodes():",
		"                if tag == 'replace':",
		"                    removed += i2 - i1",
		"                    added += j2 - j1",
		"                elif tag == 'delete':",
		"                    removed += i2 - i1",
		"                elif tag == 'insert':",
		"                    added += j2 - j1",
		"            print('DIFF added=%%d removed=%%d' %% (added, removed))",
	}, "\n"), pathB64, oldB64, newB64)
	return remotePythonCommand(script)
}

func (c *remoteCodingCallbacks) sshBash(args map[string]interface{}) string {
	command := remoteArgStr(args, "command")
	if command == "" {
		return "错误: 需要 command 参数"
	}
	workDir := remoteArgStr(args, "working_dir")
	if workDir == "" {
		workDir = c.defaultRemoteWorkingDir()
	} else {
		workDir = c.resolvePath(workDir)
	}
	if msg, recordAsFailure := c.guardRemoteShellCommand(command, workDir); msg != "" {
		if recordAsFailure {
			c.trackRemoteCommand(command, workDir, msg, false)
		}
		return msg
	}

	fullCmd := fmt.Sprintf("cd %s && %s", remoteShellQuote(workDir), command)

	// Long commands → use SSH background task
	if isLongRemoteCommand(command) {
		// Runtime attempts are bound to one live SSH session. The generic
		// background-task route may reconnect or outlive that binding, so use
		// the bounded no-reconnect execution path for this attempt.
		if c != nil && c.agent != nil && c.agent.runtimeAttempt != nil {
			result := c.execSSH(remoteBashCommandWithExitMarker(workDir, command), 600)
			c.trackRemoteCommand(command, workDir, result, remoteCodingToolOutcome(result) == "success")
			return result
		}
		log.Printf("[remote-subagent] long command detected, using background task: %.80s", command)
		result := c.execSSHBackground(fullCmd)
		if remoteCodingToolOutcome(result) != "success" {
			c.trackRemoteCommand(command, workDir, result, false)
		}
		return result
	}

	result := c.execSSH(remoteBashCommandWithExitMarker(workDir, command), remoteSSHWaitSeconds(command))
	c.trackRemoteCommand(command, workDir, result, remoteCodingToolOutcome(result) == "success")
	return result
}

func (c *remoteCodingCallbacks) userFacingSafetyActorMessage(message string) string {
	return strings.Replace(message, "编码 SubAgent", c.userFacingRemoteActor(), 1)
}

func (c *remoteCodingCallbacks) userFacingRemoteActor() string {
	if c != nil && c.agent != nil && c.agent.maintenance {
		return "远程维护"
	}
	return "远程编码 SubAgent"
}

func (c *remoteCodingCallbacks) userFacingRemoteAgentMessage(message string) string {
	return strings.NewReplacer(
		"RemoteCodingSubAgent", c.userFacingRemoteActor(),
		"remoteCodingSubAgent", c.userFacingRemoteActor(),
		"Remote coding SubAgent", c.userFacingRemoteActor(),
		"remote coding subagent", c.userFacingRemoteActor(),
	).Replace(message)
}

func remoteBashCommandWithExitMarker(workDir, command string) string {
	return fmt.Sprintf(strings.Join([]string{
		"cd %s",
		"__maclaw_cd_status=$?",
		"if [ $__maclaw_cd_status -ne 0 ]; then",
		"  printf '\\nEXIT: %%s\\n' \"$__maclaw_cd_status\"",
		"else",
		"  sh -lc %s",
		"  __maclaw_cmd_status=$?",
		"  printf '\\nEXIT: %%s\\n' \"$__maclaw_cmd_status\"",
		"fi",
	}, "\n"), remoteShellQuote(workDir), remoteShellQuote(command))
}

func (c *remoteCodingCallbacks) sshListDir(args map[string]interface{}) string {
	path := remoteArgStr(args, "path")
	if path == "" {
		path = c.defaultRemoteWorkingDir()
	} else {
		path = c.resolvePath(path)
	}
	if msg := c.requireRemoteProjectScope("ssh_list_dir", path); msg != "" {
		return msg
	}
	result := c.execSSH(fmt.Sprintf("ls -la %s", remoteShellQuote(path)), 10)
	c.trackRemoteSearch("ssh_list_dir", "ls -la "+path, path, result, remoteCodingToolOutcome(result) == "success")
	return result
}

func (c *remoteCodingCallbacks) defaultRemoteWorkingDir() string {
	if c == nil || c.agent == nil {
		return "."
	}
	if projectDir := strings.TrimSpace(c.agent.projectDir); projectDir != "" {
		return projectDir
	}
	if workDir := strings.TrimSpace(c.agent.workDir); workDir != "" {
		return workDir
	}
	return "."
}

func remoteCodingDisplayRoot(c *remoteCodingCallbacks) string {
	if c == nil {
		return ""
	}
	root := strings.TrimSpace(c.defaultRemoteWorkingDir())
	if root == "" || root == "." {
		return ""
	}
	return root
}

func (c *remoteCodingCallbacks) sshCheckTask(args map[string]interface{}) string {
	taskID := remoteArgStr(args, "task_id")
	if taskID == "" {
		return "错误: 需要 task_id 参数"
	}
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return c.userFacingRemoteAgentMessage("remote coding subagent: handler unavailable")
	}
	// Delegate to the main SSH tool's check_task action.
	h := c.agent.handler
	result := h.toolSSH(map[string]interface{}{
		"action":     "check_task",
		"session_id": c.agent.sessionID,
		"task_id":    taskID,
		"tail_lines": float64(remoteArgInt(args, 50, 1, 1000, "tail_lines", "tail", "lines", "limit")),
	})
	c.trackRemoteTaskCheckResult(result)
	return result
}

// --- SSH Execution Helpers ---

func (c *remoteCodingCallbacks) execSSH(command string, waitSec int) string {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return c.userFacingRemoteAgentMessage("remote coding subagent: handler unavailable")
	}
	command = wrapRemoteCommandWithExtraEnv(command, c.agent.extraEnv)
	h := c.agent.handler
	if c.agent.runtimeAttempt != nil {
		expected := guiRemoteCodingTargetIdentity(h, c.agent.sessionID, c.agent.projectDir)
		if expected == "" {
			return c.userFacingRemoteAgentMessage("remote coding runtime: verified SSH target is unavailable")
		}
		ctx, cancel := c.executionContext()
		defer cancel()
		output, err := h.sshExecRuntimeBoundContext(ctx, c.agent.sessionID, command, waitSec, expected, c.agent.projectDir)
		if err != nil {
			return c.userFacingRemoteAgentMessage("remote coding runtime SSH execution failed: " + err.Error())
		}
		return output
	}
	return h.sshExec(map[string]interface{}{
		"session_id":   c.agent.sessionID,
		"command":      command,
		"wait_seconds": float64(waitSec),
	})
}

func (c *remoteCodingCallbacks) executionContext() (context.Context, context.CancelFunc) {
	if c != nil && c.agent != nil && c.agent.executionCtx != nil {
		return c.agent.executionCtx, func() {}
	}
	if c != nil && c.agent != nil && c.agent.loopCtx != nil {
		return c.agent.loopCtx.Context()
	}
	return context.Background(), func() {}
}

func (c *remoteCodingCallbacks) execSSHBackground(command string) string {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return c.userFacingRemoteAgentMessage("remote coding subagent: handler unavailable")
	}
	command = wrapRemoteCommandWithExtraEnv(command, c.agent.extraEnv)
	h := c.agent.handler
	return h.toolSSH(map[string]interface{}{
		"action":     "exec_background",
		"session_id": c.agent.sessionID,
		"command":    command,
	})
}

// resolvePath makes relative paths relative to the project directory.
func (c *remoteCodingCallbacks) resolvePath(path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	if c == nil || c.agent == nil || strings.TrimSpace(c.agent.projectDir) == "" {
		return path
	}
	return strings.TrimRight(c.agent.projectDir, "/") + "/" + path
}

func (c *remoteCodingCallbacks) requireRemoteProjectScope(toolName, targetPath string) string {
	projectPath := c.defaultRemoteWorkingDir()
	if c != nil && c.agent != nil && strings.TrimSpace(c.agent.projectDir) != "" {
		projectPath = c.agent.projectDir
	}
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" || projectPath == "." {
		return ""
	}
	if remotePathWithinDir(targetPath, projectPath) {
		return ""
	}
	msg := c.userFacingRemoteScopeRejection(toolName, targetPath, projectPath)
	if c != nil && c.agent != nil && c.agent.highRiskApproval != nil {
		return c.agent.highRiskApproval.checkRemotePath(toolName, targetPath, projectPath, remotePathAccessKind, msg, true)
	}
	return msg
}

func (c *remoteCodingCallbacks) requireRemoteShellDirectoryWriteApproval(command, workDir, fallback string) string {
	projectPath := ""
	if c != nil && c.agent != nil {
		projectPath = strings.TrimSpace(c.agent.projectDir)
	}
	if projectPath == "" {
		projectPath = c.defaultRemoteWorkingDir()
	}
	if strings.TrimSpace(projectPath) == "" || projectPath == "." {
		return fallback
	}
	if !remotePathWithinDir(workDir, projectPath) {
		if msg := c.requireRemoteProjectScope(remoteSSHBashToolName, workDir); msg != "" {
			return msg
		}
	}
	targets, ok := remoteShellDirectoryCreationTargets(command, workDir)
	if !ok {
		return fallback
	}
	for _, target := range targets {
		if remotePathWithinDir(target, projectPath) {
			continue
		}
		if c != nil && c.agent != nil && c.agent.highRiskApproval != nil {
			msg := c.userFacingRemoteScopeRejection(remoteSSHBashToolName, target, projectPath)
			if approvalMsg := c.agent.highRiskApproval.checkRemotePath(remoteSSHBashToolName, target, projectPath, remotePathAccessKind, msg, true); approvalMsg != "" {
				return approvalMsg
			}
			continue
		}
		return c.userFacingRemoteScopeRejection(remoteSSHBashToolName, target, projectPath)
	}
	if c == nil || c.agent == nil || c.agent.highRiskApproval == nil {
		return fallback
	}
	msg := c.userFacingRemoteAgentMessage(fmt.Sprintf("remote coding subagent requests directory creation via ssh_bash: %s", strings.Join(targets, ", ")))
	return c.agent.highRiskApproval.checkRemotePath(remoteSSHBashToolName, workDir, projectPath, remoteDirectoryWriteKind, msg, true)
}

func remoteShellDirectoryCreationTargets(command, workDir string) ([]string, bool) {
	fields := shellCommandFields(command)
	var targets []string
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
			switch commandNameBase(normalizeShellExecutableToken(token)) {
			case "mkdir", "md":
				segmentArgs := commandSegmentFields(fields[i+1:])
				for j := 0; j < len(segmentArgs); j++ {
					arg := normalizeShellCommandToken(segmentArgs[j])
					if arg == "" {
						continue
					}
					if arg == "--" {
						for _, literal := range segmentArgs[j+1:] {
							literal = normalizeShellCommandToken(literal)
							if literal == "" || shellDirectoryCreationTargetLooksDynamic(literal) {
								return nil, false
							}
							targets = append(targets, remoteResolvePath(workDir, literal))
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
						return nil, false
					}
					targets = append(targets, remoteResolvePath(workDir, arg))
				}
			case "echo", "write-output", "printf":
			default:
				return nil, false
			}
		}
		commandPosition = false
	}
	return targets, len(targets) > 0
}

func remoteResolvePath(workDir, p string) string {
	if strings.HasPrefix(p, "/") {
		return remoteCleanPath(p)
	}
	return remoteCleanPath(strings.TrimRight(workDir, "/") + "/" + p)
}

func remoteCleanPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "."
	}
	return pathpkg.Clean(p)
}

func remotePathDir(p string) string {
	return pathpkg.Dir(remoteCleanPath(p))
}

func remotePathWithinDir(p, dir string) bool {
	p = remoteCleanPath(p)
	dir = strings.TrimRight(remoteCleanPath(dir), "/")
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func remoteScopeRejection(toolName, path, projectPath string) string {
	switch toolName {
	case "ssh_read_file", "ssh_list_dir":
		return fmt.Sprintf("refusing to read remote path outside the project: %s. Remote coding SubAgent may only use %s inside %s.", path, toolName, projectPath)
	case remoteSSHBashToolName:
		return fmt.Sprintf("refusing remote directory access outside the project: %s. Remote coding SubAgent ssh_bash working_dir and directory targets must stay inside %s.", path, projectPath)
	default:
		return fmt.Sprintf("refusing to modify remote path outside the project: %s. Remote coding SubAgent may only modify files inside %s.", path, projectPath)
	}
}

func (c *remoteCodingCallbacks) userFacingRemoteScopeRejection(toolName, path, projectPath string) string {
	return c.userFacingRemoteAgentMessage(remoteScopeRejection(toolName, path, projectPath))
}

// --- System Prompt ---

// buildRemoteInspectionRoleSystemPrompt is for nested explorer/reviewer agents:
// read/diagnose only — no write-oriented quality workflow.
func buildRemoteInspectionRoleSystemPrompt(projectDir, workDir string, role codingSubAgentRole, taskContext string) string {
	var sb strings.Builder
	sb.WriteString("# Remote Inspection SubAgent\n\n")
	if role == codingRoleReviewer {
		sb.WriteString("你是远程审查/验证子代理：只读探查 + shell 检查，禁止写文件。\n\n")
	} else {
		sb.WriteString("你是远程探索子代理：只读探查远程代码与环境，禁止写文件。\n\n")
	}
	sb.WriteString(fmt.Sprintf("## 环境信息\n- 远程项目目录: %s\n- 工作目录: %s\n\n", projectDir, workDir))
	sb.WriteString(`## 可用工具
- ssh_read_file / ssh_list_dir：读取与列目录
`)
	// ssh_bash is reviewer-only (remoteCodingSpawnRoleTools): listing it to
	// explorer made the model call a tool that the role gate always rejects.
	if role == codingRoleReviewer {
		sb.WriteString("- ssh_bash：探索/诊断/验证命令（不要用 shell 改写文件或 Git 工作区）\n")
		sb.WriteString("- ssh_check_task：跟进后台长任务\n")
	}
	sb.WriteString(`
## 工作规范
1. 结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node），再按命中阅读关键文件。已经返回行的正文搜索也算数，不要把同一次查找再做一遍
1a. 仅当任务是修复已有代码的 bug 时：优先 code_navigation，形成症状、候选、根因、因果路径、复现与反证，并调用 report_localization。探索项目、补齐功能、核对 CLI 不要提交定位报告。
1b. 遇到陌生概念/精确报错、第三方依赖/API/协议、版本或兼容性事实，必须 web_search 搜索精确错误与组件版本，优先核对官方文档并记录来源；若只是“无结果”，换一条保留组件/版本/错误码的查询再试一次，provider/网络/配置明确失败则不要重复空转；纯仓内 bug 才需要说明为何无需联网
`)
	if role == codingRoleReviewer {
		sb.WriteString("2. 正文搜索已经返回的行算数，不要把同一次查找再做一遍；git status/diff 和测试仍用 ssh_bash\n")
	}
	sb.WriteString(`3. git status/diff/log 自检不要加 2>/dev/null 或 >/dev/null；若目录不是 Git 仓库，直接在结论中说明即可，不要用重定向掩盖 fatal 信息
4. 完成后给出结构化发现：关键路径、结论、风险/建议
5. 禁止写文件或改仓库状态；只输出发现与建议
`)
	if strings.TrimSpace(taskContext) != "" {
		sb.WriteString("\n## 任务上下文\n\n")
		sb.WriteString(taskContext)
		sb.WriteString("\n")
	}
	return sb.String()
}

func buildRemoteSpawnCodingAgentToolDefinition() map[string]interface{} {
	cloned := cloneCodingSubAgentToolDefinitions([]map[string]interface{}{buildSpawnCodingAgentToolDefinition()})
	tool := cloned[0]
	fn, _ := tool["function"].(map[string]interface{})
	if fn == nil {
		return tool
	}
	fn["description"] = "Spawn a nested coding subagent on this SSH session. " +
		"explorer and reviewer are read-only: ssh_read_file and ssh_list_dir, and reviewer may use ssh_bash for find, rg, git status, and git diff. " +
		"worker requires files[] and always runs sequentially in a remote git worktree isolate. " +
		"The worker edits existing files with ssh_edit_file and creates files with ssh_write_file. " +
		"Children cannot spawn further subagents. agents[] max 3; inspection-only batches may run in parallel."
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	if agents, ok := props["agents"].(map[string]interface{}); ok {
		agents["description"] = "Optional fan-out (max 3). Each item: {role, task, context?, files?}. Remote workers always run sequentially; inspection-only batches may run in parallel. Each worker edits with ssh_edit_file and creates files with ssh_write_file."
	}
	return tool
}

func buildRemoteCodingFullEnvExtraToolDefinitions() []map[string]interface{} {
	tools := buildCodingFullEnvExtraToolDefinitions()
	for _, tool := range tools {
		fn, _ := tool["function"].(map[string]interface{})
		if fn == nil {
			continue
		}
		name, _ := fn["name"].(string)
		switch name {
		case "web_fetch":
			fn["description"] = "Fetch and extract text from a URL (docs, GitHub, RFCs). save_path writes on the local host, not the remote project. To place a file in the remote project, use ssh_write_file."
			setRemoteToolPropertyDescription(fn, "save_path", "Optional path on the local host. This does not write the remote project.")
		case "download_file":
			fn["description"] = "Download an HTTP/HTTPS URL onto the local host. This does not write the remote project. To place a file on the remote server, use ssh_write_file."
			setRemoteToolPropertyDescription(fn, "save_path", "Optional path on the local host. To place the file on the remote server, use ssh_write_file.")
		}
	}
	return tools
}

func setRemoteToolPropertyDescription(fn map[string]interface{}, propName, desc string) {
	if fn == nil {
		return
	}
	params, _ := fn["parameters"].(map[string]interface{})
	if params == nil {
		return
	}
	props, _ := params["properties"].(map[string]interface{})
	if props == nil {
		return
	}
	switch prop := props[propName].(type) {
	case map[string]interface{}:
		prop["description"] = desc
	}
}

// remoteCodingMutatingFileContract is the single edit/write rule for remote
// turns that can change files. Explorer and reviewer prompts do not use it.
func remoteCodingMutatingFileContract() string {
	return "已有文件默认用 ssh_edit_file。ssh_write_file 用于创建新文件；只有改动放不进一次 ssh_edit_file 时才覆盖已有文件。结果中的 created=false 表示覆盖的是已有文件。"
}

func remoteCodingSpawnRolePromptHint(role codingSubAgentRole) string {
	switch role {
	case codingRoleExplorer:
		return "你是远程只读探索子代理（explorer）：结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node）。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。禁止写文件或调用本地 read_file、ripgrep、git_diff。遇到陌生概念、精确报错、第三方依赖或版本兼容性问题时，必须用 web_search 核对官方来源。完成后给出关键路径、符号、外部来源和风险点。"
	case codingRoleReviewer:
		return "你是远程审查子代理（reviewer）：可读代码，并用 ssh_bash 做只读检查（find、rg、git status、git diff、测试）。禁止 ssh_write_file、ssh_edit_file，也不要调用名为 git_diff 的本地工具。涉及陌生或版本敏感的第三方事实时，必须用 web_search 核对。完成后给出问题清单、外部来源、验证结果与建议。"
	default:
		return "你是远程实现子代理（worker）：在已绑定的远程项目目录中完成指定实现或修复，只改声明过的 files。按系统说明使用 ssh_edit_file 和 ssh_write_file。你不能再派生子代理。"
	}
}

func buildRemoteFullCodingEnvironmentPromptPreamble() string {
	return `## 全功能远程编程环境
你在远程服务器上改代码。只使用本轮列出的 SSH 工具，不要调用 read_file、write_file、edit_file、list_directory、Glob、ripgrep、git_diff 这些本地工具名。
- 读文件用 ssh_read_file，列目录用 ssh_list_dir。结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node）。没有 .codegraph/ 时，可修改的任务里该工具会安装 codegraph 并 codegraph init。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。查看改动仍用 ssh_bash（git diff、git status）。
- ` + remoteCodingMutatingFileContract() + `
- 不得猜测 Skill/MCP 的旧通用入口；只有本轮实际列出的受限别名才可调用。
- 默认自主探索与实现。已有多步规划时按步骤推进；没有规划时先短计划再动手。
- 子代理委派：探索、调查、评审类只读工作默认用 spawn_coding_agent 派生 explorer/reviewer（干净上下文、后台执行，有界结论由后续审阅轮自动接收并继续主任务），不要把大范围检索/原文堆进本轮上下文。BUG 原因调查必须走这个只读后台子代理，宿主用审查模型跑它；改文件仍由本轮和 worker 用编码模型完成。远程 worker 顺序执行，并只改声明过的 files。
- 最小必要改动。

`
}

func buildRemoteNestedFullCodingEnvironmentPromptPreamble() string {
	return `## 嵌套远程实现子代理
你是远程编程工作台派发的实现子代理。只使用本轮列出的 SSH 工具，不要调用 read_file、write_file、edit_file、list_directory、Glob、ripgrep、git_diff。
- 读文件用 ssh_read_file，列目录用 ssh_list_dir。结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node）。没有 .codegraph/ 时，可修改的任务里该工具会安装并 codegraph init。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。查看改动用 ssh_bash 的 git diff。
- ` + remoteCodingMutatingFileContract() + `
- 禁止再派生子代理。最小必要改动。

`
}

func buildRemoteCodingSystemPrompt(projectDir, workDir, taskContext string) string {
	var sb strings.Builder
	sb.WriteString("# Remote Coding SubAgent\n\n")
	sb.WriteString("你是一个在远程服务器上执行代码修改和实验的编程 Agent。\n\n")
	sb.WriteString(fmt.Sprintf("## 环境信息\n- 远程项目目录: %s\n- 工作目录: %s\n\n", projectDir, workDir))
	sb.WriteString(`## 可用工具

- ssh_read_file(path, offset?, limit?): 读取远程文件内容；默认读取前 200 行，大文件用 offset/limit 分片读取；也接受 start/start_line/startLine 和 lines/num_lines/line_count
- ssh_write_file(path, content): 创建远程新文件（自动创建父目录）
- ssh_edit_file(path, old_str, new_str): 修改已有文件的默认方式，精确替换唯一匹配的文本（old_str 必须唯一匹配）。缩进必须一致；CR、LF、CRLF 视为同一处换行，文件原有换行约定会保持。
- ssh_bash(command, working_dir?): 在远程服务器执行命令（长时间命令自动转后台任务，返回 task_id）
- ssh_check_task(task_id, tail_lines?): 查询后台任务状态、exit_code 和日志尾部
- ssh_list_dir(path?): 列出远程目录内容

参数兼容: 路径可用 file/file_path/filename/target_path 代替 path；ssh_edit_file 也接受 old_string/old_content/find/search -> old_str 和 new_string/new_content/replace/replacement -> new_str；ssh_bash 接受 cwd/work_dir -> working_dir；ssh_check_task 接受 id/task -> task_id。

## 工作规范

0. For a toolchain inventory, never put an optional tool in an "&&" chain with required tools: one missing optional tool (such as clang++) short-circuits the entire check. Check required tools first, then probe optional tools separately with a non-blocking command (for example, "command -v clang++ || true") and report the result.

0a. Do not use "tree" as a verification dependency: it is often absent on minimal servers. For a portable project-structure display use "find . -maxdepth 3 -print | sort"; run build/syntax checks as separate commands so a display-tool absence cannot block them.

0b. 结构、符号和调用关系优先 code_navigation（codegraph explore / codegraph node）。机器上没有 codegraph 时，该工具会尝试 npm install -g @colbymchenry/codegraph，没有 .codegraph/ 时再 codegraph init。已经返回行的正文搜索也算数，直接使用这些行，不要把同一次查找再做一遍。.codegraph/ 是本地索引，不是任务改动；不要删除或提交。

1. 修改文件前先 ssh_read_file 确认当前内容
1a. 修复 bug 时先 code_navigation 定位根因。陌生、版本敏感或第三方事实必须 web_search 核对官方来源；若只是“无结果”，换一条保留组件/版本/错误码的查询再试一次，provider/网络/配置明确失败则不要重复空转。然后调用 report_localization；被接受后才改根因文件，不要把同一份完整报告再交一遍。根因文件与证据不匹配时禁止修改。
2. 优先做最小、聚焦的修改；不要顺手重构无关代码
3. ssh_edit_file 失败时先 ssh_read_file 确认当前内容，再重试。
4. 每个改过或新建的文件，都要在它最后一次修改或新建之后，再次 ssh_read_file 读取关键片段，确认远程文件确实变成预期内容
5. 最后一次修改或新建后用 ssh_bash 运行匹配任务的验证命令（如 "g++ -o hello hello.cpp"、"python3 -m py_compile file.py"、pytest/go test/npm test 等）。验证命令不要加管道、|| 或重定向，也不要和 git status/diff 写在同一条命令里。验证跟在最后一次非文档修改之后。文档只算 Markdown（含 mdx）、README、changelog、rst；只改这些才不必跑，改了 go.mod、CMakeLists、package.json 或其他文件都要重跑。只有当前任务是带编号的计划步骤，且后面另有编号步骤写明编译、构建或测试时，实现、编写或新建步骤才不要提前完整构建；其他步骤必须在本步骤验证。用户消息含 [host-compile-repair] 时不要运行验证命令，宿主会重跑。
6. 最后一次修改或新建后用一条 ssh_bash 运行 git status --short && git diff --stat。不要用分号、管道或 || 拆开，也不要附带 git log，除非任务明确要求
7. git 自检命令不要使用 2>/dev/null、>/dev/null、&>/dev/null 等重定向；保留 fatal 原文。若不是 Git 仓库，在最终回复写明“非 Git 仓库，跳过 diff 自检”即可，不要反复重试
8. 文件改写必须使用 ssh_edit_file/ssh_write_file，不要用 ssh_bash 改写文件内容。任务原文明确要求清空或删除时，按下面的严禁行为调用 ssh_bash
9. 路径可以是相对路径（相对于项目目录）或绝对路径
10. ssh_read_file 默认只返回前 200 行；继续读取时用返回提示里的 offset 分片查看
11. 长时间训练命令会自动作为后台任务运行，返回 task_id；必须用 ssh_check_task 跟进直到得到明确状态/exit_code
12. 如确实需要运行被安全策略拦截的 ssh_bash 命令，只在输入区是「用户确认」时等待用户确认；用户可选择本次放行或以后允许。以后允许后，当前任务内同类命令不再询问，直接放行；输入区已是完全控制或工作区信任时，宿主会直接放行，不要再提示用户去点确认。当前任务原文明确要求清空/删除项目目录内文件，或明确要求改写 Git 工作区时，必须调用 ssh_bash 发起该命令，不要只回复文字拒绝。
13. 最终回复遵循下面的自适应结构化汇报协议：

` + codingagent.FinalAnswerPresentationContract() + `

## 严禁行为
- 不要删除项目根目录或关键系统文件
- 不要修改 /etc、/usr 等系统目录
- 不要在未读取文件的情况下盲目覆盖
- 不要擅自用 ssh_bash 执行 git reset/checkout/restore/switch/merge/rebase/stash/add/commit/apply/clean -f 等会改写工作区或历史的命令
- 不要用 ssh_bash 执行 rm -r/rm -rf、shell 重定向写文件、sed -i、perl -pi、touch/mkdir/cp/mv、脚本内写文件等绕过审计的文件改写。若当前任务原文明确要求清空或删除项目目录内文件，必须调用 ssh_bash（working_dir 限定在项目目录）；宿主只在「用户确认」下请求确认，「完全控制」和「工作区信任」自动放行。禁止只回复文字拒绝。
`)
	if taskContext != "" {
		sb.WriteString("\n## 任务上下文\n\n")
		sb.WriteString(taskContext)
		sb.WriteString("\n")
	}
	return sb.String()
}

// buildRemoteInquirySystemPrompt is the remote counterpart of the local
// read-only repository-question path.  It keeps SSH inspection useful without
// making a harmless question pay the cost (or risk) of an implementation flow.
func buildRemoteInquirySystemPrompt(projectDir, workDir string) string {
	return fmt.Sprintf(`# Remote repository inquiry

Answer the user's repository/code question using read-only evidence from the remote workspace.

## Environment
- Remote project directory: %s
- Working directory: %s

## Rules
1. Use only ssh_list_dir, ssh_read_file, code_navigation, available knowledge search, or ssh_bash for targeted read-only inspection.
2. If the project contains .codegraph/, use code_navigation for structure, symbols, and call edges. A text search that already returned lines is evidence; use those lines and do not repeat that search.
3. Do not modify files, create files, run builds/tests, create a plan, or present TDD/task-number progress.
4. Lead with a concise answer. Then list the most relevant inspected paths as evidence. State clearly that no files were changed.
`, projectDir, workDir)
}

// buildRemoteOperationalSystemPrompt is the remote counterpart of the local
// operational path. The acceptance argument is the classifier's contract, so
// a host action is not told to launch a project binary.
func buildRemoteOperationalSystemPrompt(projectDir, workDir string, acceptance codingOperationalAcceptance) string {
	if acceptance == codingOperationalAcceptanceCommand {
		return fmt.Sprintf(`# Remote operational task

Execute the user's host command on the remote machine. This is not a project launch and not an implementation task.

Remote project directory: %s
Working directory: %s

Rules:
1. Use ssh_list_dir, ssh_read_file, code_navigation, or targeted ssh_bash only as needed to locate the package, tool, or status command.
2. Actually run that command with ssh_bash; do not merely say it was run. Do not substitute an unrelated project binary, and do not stop after inspection commands such as ls, cat, which, or hostname.
3. Do not edit source files or dependency configuration, generate a plan, create tests, or start a TDD/task-number workflow.
4. Lead with the result, then report the command and exit code/key output. State that no source changes were requested.
5. If the current task text explicitly asks to clear or delete files inside the project directory, call ssh_bash so the host can prompt or honor Full Control. Do not refuse in prose, and do not run an unrelated existing binary instead.
`, projectDir, workDir)
	}
	return fmt.Sprintf(`# Remote operational task

Execute the user's run/build/demo request against the existing remote project. This is not an implementation task.

Remote project directory: %s
Working directory: %s

Rules:
1. Use ssh_list_dir, ssh_read_file, code_navigation, or targeted ssh_bash only as needed to locate the existing executable, script, or build command.
2. Actually run the launch/build command with ssh_bash; do not merely say it was run.
3. Do not edit source files or dependency configuration, generate a plan, create tests, or start a TDD/task-number workflow. Normal build output created by the launch/build command is allowed.
4. For a long-running process, use an appropriate timeout/background task and report whether it started successfully.
5. Lead with the result, then report the command and exit code/key output. State that no source changes were requested; mention any generated build output when observed.
6. If the current task text explicitly asks to clear or delete files inside the project directory, call ssh_bash so the host can prompt or honor Full Control. Do not refuse in prose, and do not run an unrelated existing binary instead.
`, projectDir, workDir)
}

// summarizeRemoteOperationalQuality mirrors the local operational evidence
// gate. Launch needs one successful launch/build command. Command needs one
// successful non-probe command. Neither path re-reads the task sentence.
func summarizeRemoteOperationalQuality(acceptance codingOperationalAcceptance, commands []CodingSubAgentCommandResult, toolCalls int) (codingSubAgentQualityStatus, string, int) {
	return summarizeOperationalShellQuality(acceptance, commands, toolCalls, "operational task ran no tools (need ssh_bash to launch/build)")
}

// --- Tool Definitions ---

func remoteCodingToolDefinitions() []map[string]interface{} {
	return []map[string]interface{}{
		buildRemoteToolDef("ssh_read_file", "读取远程服务器上的文件内容",
			map[string]interface{}{
				"path":   map[string]interface{}{"type": "string", "description": "文件路径（相对于项目目录或绝对路径；也接受 file/file_path/filename/target_path）"},
				"offset": map[string]interface{}{"type": "number", "description": "可选，1-based 起始行；也接受 start/start_line/startLine"},
				"limit":  map[string]interface{}{"type": "number", "description": "可选，最多读取的行数；默认 200，也接受 lines/num_lines/line_count，最大 2000"},
			}, []string{"path"}),
		buildRemoteToolDef("ssh_write_file", "创建远程新文件（自动创建父目录）。"+remoteCodingMutatingFileContract(),
			map[string]interface{}{
				"path":    map[string]interface{}{"type": "string", "description": "文件路径（也接受 file/file_path/filename/target_path）"},
				"content": map[string]interface{}{"type": "string", "description": "新文件的完整内容。覆盖已有文件时这是替换后的全文，且仅当一次 ssh_edit_file 放不下该改动时使用。"},
			}, []string{"path", "content"}),
		buildRemoteToolDef("ssh_edit_file", "修改已有文件的默认方式。"+remoteCodingMutatingFileContract()+"精确替换远程文件中的文本（old_str 必须在文件中唯一匹配；也接受 old_string/old_content/find/search 和 new_string/new_content/replace/replacement）。缩进必须一致；CR、LF、CRLF 视为同一处换行，文件原有换行约定会保持。",
			map[string]interface{}{
				"path":    map[string]interface{}{"type": "string", "description": "文件路径（也接受 file/file_path/filename/target_path）"},
				"old_str": map[string]interface{}{"type": "string", "description": "要被替换的原始文本（也接受 old_string/old_content/find/search）"},
				"new_str": map[string]interface{}{"type": "string", "description": "替换后的新文本（也接受 new_string/new_content/replace/replacement）"},
			}, []string{"path", "old_str", "new_str"}),
		buildRemoteToolDef("ssh_bash", "在远程服务器上执行探索、诊断、格式化或验证命令（长时间命令自动转后台任务；默认拒绝 git 工作区改写、递归删除和通过 shell 直接改写文件。任务原文明确要求清空、删除或改写 Git 工作区时仍要调用，由宿主确认）",
			map[string]interface{}{
				"command":     map[string]interface{}{"type": "string", "description": "要执行的命令；用于探索/诊断/格式化/验证，不要用它改写文件或 Git 工作区。任务原文明确要求时仍要调用，由宿主确认"},
				"working_dir": map[string]interface{}{"type": "string", "description": "工作目录（默认项目目录；也接受 cwd/work_dir）"},
			}, []string{"command"}),
		buildRemoteToolDef("ssh_list_dir", "列出远程目录内容",
			map[string]interface{}{
				"path": map[string]interface{}{"type": "string", "description": "目录路径（默认项目目录；也接受 dir/directory/root/file/file_path/filename/target_path）"},
			}, nil),
		buildRemoteToolDef("ssh_check_task", "查询后台任务状态（训练/下载等长时间任务）。返回运行状态和日志尾部",
			map[string]interface{}{
				"task_id":    map[string]interface{}{"type": "string", "description": "后台任务 ID（由 ssh_bash 长命令自动返回；也接受 id/task）"},
				"tail_lines": map[string]interface{}{"type": "number", "description": "可选，返回的日志尾部行数；默认 50，也接受 tail/lines/limit，范围 1-1000"},
			}, []string{"task_id"}),
	}
}

func buildRemoteToolDef(name, description string, properties map[string]interface{}, required []string) map[string]interface{} {
	params := map[string]interface{}{
		"type":       "object",
		"properties": properties,
	}
	if len(required) > 0 {
		params["required"] = required
	}
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        name,
			"description": description,
			"parameters":  params,
		},
	}
}

// --- Utility ---

func remoteArgStr(args map[string]interface{}, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

func remoteArgRawStr(args map[string]interface{}, key string) (string, bool) {
	v, ok := args[key].(string)
	return v, ok
}

func remoteArgInt(args map[string]interface{}, defaultValue, minValue, maxValue int, keys ...string) int {
	value := defaultValue
	for _, key := range keys {
		raw, ok := args[key]
		if !ok {
			continue
		}
		switch v := raw.(type) {
		case int:
			value = v
		case int64:
			value = int(v)
		case float64:
			value = int(v)
		case json.Number:
			if n, err := v.Int64(); err == nil {
				value = int(n)
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				value = n
			}
		}
		break
	}
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func applyRemoteCodingSubAgentToolArgumentAliases(name string, args map[string]interface{}) bool {
	if len(args) == 0 {
		return false
	}
	changed := false
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ssh_read_file", "ssh_write_file":
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
	case "ssh_edit_file":
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "old_string", "old_str") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "old_content", "old_str") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "find", "old_str") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "search", "old_str") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "new_string", "new_str") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "new_content", "new_str") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "replace", "new_str") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "replacement", "new_str") || changed
	case "ssh_bash":
		changed = applyCodingSubAgentToolArgumentAlias(args, "work_dir", "working_dir") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "cwd", "working_dir") || changed
	case "ssh_list_dir":
		changed = applyCodingSubAgentPathArgumentAliases(args) || changed
		changed = applyCodingSubAgentDirectoryArgumentAliases(args) || changed
	case "ssh_check_task":
		changed = applyCodingSubAgentToolArgumentAlias(args, "task", "task_id") || changed
		changed = applyCodingSubAgentToolArgumentAlias(args, "id", "task_id") || changed
	case "coding_knowledge_search", "knowledge_search", "knowledge_image_search", "memory_search":
		changed = applyCodingSubAgentQueryArgumentAliases(args) || changed
	}
	return changed
}

func remoteShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func base64EncodeString(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func remoteSSHWaitSeconds(command string) int {
	if strings.Contains(command, "npm install -g "+codegraphNPMPackage) || strings.Contains(command, `"$_cg_bin" init .`) {
		return 300
	}
	// A query hit then opens that file's symbol map. Both are codegraph
	// processes, so the ceiling matches a node-plus-callers lookup.
	if strings.Contains(command, `"$_cg_bin" query`) && strings.Contains(command, "--symbols-only") {
		return 120
	}
	if strings.Contains(command, `"$_cg_bin" node`) && (strings.Contains(command, `"$_cg_bin" callers`) || strings.Contains(command, `"$_cg_bin" callees`)) {
		return 120
	}
	return 60
}

func isLongRemoteCommand(command string) bool {
	lower := strings.ToLower(strings.TrimSpace(command))
	if lower == "" || remoteCommandIsPythonOneLiner(lower) {
		return false
	}
	for _, pattern := range []string{
		"nohup ",
		"screen ",
		"tmux ",
		"pip install",
		"conda install",
		"apt install",
		"apt-get install",
		"git clone ",
		"wget ",
		"curl -o",
		"curl -l",
		"docker build",
		"docker pull",
	} {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	if strings.Contains(lower, "git pull") {
		return true
	}
	// Only treat make as long when the make *target* is long-running.
	// Do NOT match incidental paths like `mkdir -p build && make` via bare " build".
	if remoteCommandInvokesMake(lower) {
		return remoteCommandHasLongTrainingIntent(lower) || remoteMakeCommandHasLongTarget(lower)
	}
	if strings.Contains(lower, "cmake ") {
		return strings.Contains(lower, "--build") || strings.Contains(lower, " --install")
	}
	if (strings.Contains(lower, "python") || strings.Contains(lower, "bash ") || strings.Contains(lower, "sh ")) &&
		(strings.Contains(lower, ".py") || strings.Contains(lower, ".sh")) {
		return remoteCommandHasLongTrainingIntent(lower)
	}
	return remoteCommandHasLongTrainingIntent(lower) && remoteCommandLooksExplicitlyLongRunning(lower)
}

func remoteCommandIsPythonOneLiner(lower string) bool {
	return strings.Contains(lower, "python3 -c") ||
		strings.Contains(lower, "python -c") ||
		strings.Contains(lower, "python3 - <<") ||
		strings.Contains(lower, "python - <<")
}

func remoteCommandInvokesMake(lower string) bool {
	lower = strings.TrimSpace(lower)
	if lower == "" {
		return false
	}
	// Normalize common chain separators so "&&make" still tokenizes.
	normalized := lower
	for _, sep := range []string{"&&", ";", "|"} {
		normalized = strings.ReplaceAll(normalized, sep, " ")
	}
	for _, field := range strings.Fields(normalized) {
		base := commandNameBase(field)
		if base == "make" || base == "gmake" || base == "mingw32-make" {
			return true
		}
	}
	return false
}

// remoteMakeCommandHasLongTarget reports make invocations whose first positional
// target is a long-running one (build/install), ignoring flags and redirections.
// `mkdir -p build` does not invoke make, so it never matches.
func remoteMakeCommandHasLongTarget(lower string) bool {
	normalized := lower
	for _, sep := range []string{"&&", ";", "|"} {
		normalized = strings.ReplaceAll(normalized, sep, " ")
	}
	fields := strings.Fields(normalized)
	for i := 0; i < len(fields); i++ {
		base := commandNameBase(fields[i])
		if base != "make" && base != "gmake" && base != "mingw32-make" {
			continue
		}
		for j := i + 1; j < len(fields); j++ {
			tok := strings.TrimSpace(fields[j])
			if tok == "" || tok == "2>&1" || tok == "1>&2" {
				continue
			}
			if strings.HasPrefix(tok, "2>") || strings.HasPrefix(tok, "1>") ||
				strings.HasPrefix(tok, ">") || strings.HasPrefix(tok, "&>") {
				continue
			}
			if strings.HasPrefix(tok, "-") {
				// Common value-taking flags: -j 8, -C dir, -f file
				switch tok {
				case "-j", "-C", "-f", "--file", "--makefile", "--directory", "-I", "--include-dir":
					j++
				}
				continue
			}
			// First positional target only (switch-break would not exit this loop).
			return tok == "build" || tok == "install"
		}
	}
	return false
}

func remoteCommandLooksExplicitlyLongRunning(lower string) bool {
	return strings.Contains(lower, "train ") ||
		strings.Contains(lower, " train") ||
		strings.Contains(lower, "epoch") ||
		strings.Contains(lower, "--epochs") ||
		strings.Contains(lower, "--max-steps")
}

func remoteCommandHasLongTrainingIntent(lower string) bool {
	tokens := remoteCommandTokens(lower)
	for i, token := range tokens {
		if !remoteCommandTokenIsTrainingIntent(token) {
			continue
		}
		if i > 0 && remoteCommandTokenSuppressesTrainingIntent(tokens[i-1]) {
			continue
		}
		return true
	}
	return false
}

func remoteCommandTokenIsTrainingIntent(token string) bool {
	switch token {
	case "train", "training", "fit", "epoch", "epochs", "finetune", "finetuning":
		return true
	default:
		return false
	}
}

func remoteCommandTokenSuppressesTrainingIntent(token string) bool {
	switch token {
	case "check", "test", "tests", "validate", "validation", "lint", "verify":
		return true
	default:
		return false
	}
}

func remoteCommandTokens(command string) []string {
	return strings.FieldsFunc(command, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r))
	})
}

// --- Knowledge Store Integration ---

// buildRemoteKnowledgePromptSections generates knowledge-related system prompt
// sections. Returns empty string if no relevant knowledge found.
func (c *remoteCodingCallbacks) buildRemoteKnowledgePromptSections() string {
	if c == nil || c.agent == nil {
		return ""
	}
	if c.ShouldStop() {
		return ""
	}

	var b strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	taskQuery := c.task
	if taskQuery == "" {
		return ""
	}

	// 1. Coding knowledge (experiences), plus read-only enterprise technical assets.
	var pack knowledge.ContextPackResult
	language := inferRemoteCodingLanguage(c)
	if c.agent.codingKB != nil {
		loadPack := func(query string) knowledge.ContextPackResult {
			got, err := c.agent.codingKB.ContextPackForTask(ctx, knowledge.CodingContextPackOptions{
				Query:       query,
				Language:    language,
				ProjectPath: c.agent.projectDir,
				MaxItems:    4,
				MaxChars:    1500,
				MaxTokens:   750,
			})
			if err != nil {
				return knowledge.ContextPackResult{}
			}
			c.noteRecalledExperienceIDs(contextPackSourceIDs(got))
			return got
		}
		pack = loadPack(taskQuery)
		if len(pack.Items) == 0 {
			if fallback := codingKnowledgeFallbackQuery(c.taskContext); fallback != "" {
				pack = loadPack(fallback)
			}
		}
	}
	if c.agent.handler != nil && c.agent.handler.app != nil {
		pack = c.agent.handler.app.mergeEnterpriseCodingPack(ctx, pack, taskQuery, language, c.agent.projectDir, 4)
	}
	appendCodingKnowledgePromptItems(&b, pack.Items)

	// 2. General knowledge (project docs)
	if c.agent.generalKB != nil {
		b.WriteString(knowledgeImageDisplayPromptRule)
		searchOpts := codingKnowledgeReadOptions(knowledge.SearchOptions{
			Query: taskQuery,
			Limit: 10,
		}, c.agent.projectDir, c.agent.taskPermissionOwnerID())
		pack, err := c.agent.generalKB.ContextPack(knowledgeSearchContext(ctx), knowledge.ContextPackOptions{
			SearchOptions: searchOpts,
			MaxItems:      3,
			MaxChars:      2000,
		})
		if err == nil && len(pack.Items) > 0 {
			b.WriteString("\n## 知识库参考资料（来自通用知识库）\n")
			b.WriteString("以下是与当前任务相关的知识库内容：\n")
			b.WriteString(corememory.WrapUntrustedRecall("knowledge", knowledge.FormatContextPackForLLM(pack)))
		}
	}

	// 3. Long-term memory (conversation-captured common info, read-only).
	b.WriteString(codingMemoryPromptSection(c.agent.memoryStore, taskQuery, c.agent.projectDir, c.agent.taskPermissionOwnerID()))

	return b.String()
}

// executeRemoteCodingKnowledgeSearch handles coding_knowledge_search tool call.
func (c *remoteCodingCallbacks) executeRemoteCodingKnowledgeSearch(argsJSON string) string {
	if c == nil || c.agent == nil {
		return "编程知识库未配置。暂无可用的编码经验。"
	}
	if c.agent.codingKB == nil && (c.agent.handler == nil || c.agent.handler.app == nil) {
		return "编程知识库未配置。暂无可用的编码经验。"
	}

	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	query := knowledgeToolStringArg(args, "query")
	if query == "" {
		return "Error: query parameter is required"
	}

	var app *App
	if c.agent.handler != nil {
		app = c.agent.handler.app
	}
	text, experiences := runCodingKnowledgeSearch(app, c.agent.codingKB, query, inferRemoteCodingLanguage(c), c.agent.projectDir, 5)
	c.noteRecalledExperiences(experiences)
	return text
}

func inferRemoteCodingLanguage(c *remoteCodingCallbacks) string {
	if c == nil {
		return ""
	}
	files := append([]string{}, c.filesRead...)
	files = append(files, c.filesModified...)
	files = append(files, c.filesCreated...)
	return inferLanguageFromTaskFiles(files)
}

func (c *remoteCodingCallbacks) noteRecalledExperiences(items []knowledge.CodingExperience) {
	if c == nil {
		return
	}
	c.noteRecalledExperienceIDs(recalledExperienceIDs(items))
}

func (c *remoteCodingCallbacks) noteRecalledExperienceIDs(ids []string) {
	if c == nil || len(ids) == 0 {
		return
	}
	c.recalledExperienceIDs = appendUniqueExperienceIDs(c.recalledExperienceIDs, ids)
}

func (c *remoteCodingCallbacks) snapshotRecalledExperienceIDs() []string {
	if c == nil || len(c.recalledExperienceIDs) == 0 {
		return nil
	}
	out := make([]string, len(c.recalledExperienceIDs))
	copy(out, c.recalledExperienceIDs)
	return out
}

// executeRemoteKnowledgeSearch handles knowledge_search tool call (general knowledge).
func (c *remoteCodingCallbacks) executeRemoteKnowledgeSearch(argsJSON string) string {
	if c.agent.generalKB == nil {
		return "项目知识库未配置。请使用 ssh_read_file 直接查看项目文件获取信息。"
	}

	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	var app *App
	if c.agent.handler != nil {
		app = c.agent.handler.app
	}
	text, _, _ := runCodingGeneralKnowledgeSearch(
		app,
		c.agent.generalKB,
		args,
		c.agent.projectDir,
		c.agent.taskPermissionOwnerID(),
		"请使用 ssh_read_file、ssh_list_dir 或 ssh_bash 获取一手项目证据。",
	)
	return text
}

// executeRemoteKnowledgeSave handles knowledge_save tool call on RemoteCodingSubAgent.
func (c *remoteCodingCallbacks) executeRemoteKnowledgeSave(argsJSON string) string {
	if c == nil || c.agent == nil || c.agent.generalKB == nil {
		return "项目知识库未配置，无法保存知识。"
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	var app *App
	if c.agent.handler != nil {
		app = c.agent.handler.app
	}
	text, _ := runCodingGeneralKnowledgeSave(app, c.agent.generalKB, args, c.agent.projectDir, c.agent.taskPermissionOwnerID())
	return text
}

// executeRemoteKnowledgeImageSearch searches the local, display-capable image
// index. SSH is not involved: image evidence remains scoped to the host's
// configured knowledge store and is represented by a path-free display marker.
func (c *remoteCodingCallbacks) executeRemoteKnowledgeImageSearch(argsJSON string) string {
	if c == nil || c.agent == nil || c.agent.generalKB == nil {
		return "项目知识库未配置。"
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	query, _ := args["query"].(string)
	if strings.TrimSpace(query) == "" {
		return "Error: query parameter is required"
	}

	ctx, cancel := context.WithTimeout(knowledgeSearchContext(context.Background()), 8*time.Second)
	defer cancel()
	results, err := c.agent.generalKB.SearchImages(ctx, knowledge.ImageSearchOptions{SearchOptions: codingKnowledgeImageSearchOptions(args, c.agent.projectDir, c.agent.taskPermissionOwnerID())})
	if err != nil {
		return fmt.Sprintf("图片知识库当前不可用；请继续使用文本项目证据完成任务。(%v)", err)
	}
	if len(results) == 0 {
		return fmt.Sprintf("未找到与 %q 相关的已导入图片。", query)
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("找到 %d 张相关图片：\n\n", len(results)))
	for i, r := range results {
		title := knowledge.SafeImageDisplayText(r.NodeTitle)
		if title == "" {
			title = "image evidence"
		}
		b.WriteString(fmt.Sprintf("%d. [%.1f] **%s**\n   %s\n   证据：%s\n", i+1, r.Score, knowledge.FormatImageSourceLabel(r), title, remoteKnowledgeSnippet(r)))
		if embed := knowledge.EmbedImageThumbForSearchResult(r, c.agent.generalKB.ImageAssetBaseDir()); embed != nil {
			if marker := knowledge.FormatKBImageMarker(embed); marker != "" {
				b.WriteString("   " + marker + "\n")
			}
		}
		b.WriteString("\n")
	}
	return corememory.WrapUntrustedRecall("knowledge", b.String())
}

// executeRemoteMemorySearch handles the memory_search tool call (read-only
// recall against the shared long-term memory store). Owner is resolved from
// the session by codingMemoryOwner — never taken from model arguments — and
// the handler only sees the recall action, so remote model input cannot
// reach writes.
func (c *remoteCodingCallbacks) executeRemoteMemorySearch(argsJSON string) string {
	if c == nil || c.agent == nil || c.agent.memoryStore == nil {
		return "长期记忆未配置。暂无可用的记忆库。"
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	query := knowledgeToolStringArg(args, "query")
	if query == "" {
		return "Error: query parameter is required"
	}
	owner, strict := codingMemoryOwner(c.agent.taskPermissionOwnerID())
	return corememory.WrapUntrustedRecall("memory", corememory.HandleTool(c.agent.memoryStore, map[string]interface{}{
		"action": string(corememory.MemoryToolActionRecall),
		"query":  query,
	}, corememory.ToolOptions{
		ProjectPath: c.agent.projectDir,
		OwnerID:     owner,
		StrictOwner: strict,
	}))
}

func remoteKnowledgeSnippet(r knowledge.SearchResult) string {
	text := knowledge.BestContentText(r)
	if text == "" {
		return "(no content)"
	}
	if len([]rune(text)) > 1200 {
		text = string([]rune(text)[:1200]) + "..."
	}
	return text
}

// OnLoopInputBreakdown records the outbound request's estimated input split
// for the owner's context-capacity card.
func (c *remoteCodingCallbacks) OnLoopInputBreakdown(b agent.LoopInputBreakdown) {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return
	}
	c.agent.handler.noteContextWindowBreakdown(codingSubAgentOwnerUserID(c.agent.loopCtx), b)
}

// OnLLMUsageDetail receives the full provider round before OnLLMUsage so the
// capacity card carries this request's prompt-cache hit rate.
func (c *remoteCodingCallbacks) OnLLMUsageDetail(round agent.TurnUsage) {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return
	}
	c.agent.handler.noteContextWindowCacheRate(codingSubAgentOwnerUserID(c.agent.loopCtx), round)
}

func (c *remoteCodingCallbacks) OnLLMUsage(model string, inputTokens, outputTokens int) {
	if c == nil || c.compactor == nil {
		return
	}
	fill, _, fromEstimate := c.contextMeter.providerFill(inputTokens)
	if !c.compactor.notePromptTokens(fill) {
		return
	}
	if c.agent == nil || c.agent.handler == nil {
		return
	}
	c.agent.handler.noteCodingContextFillEstimate(codingSubAgentOwnerUserID(c.agent.loopCtx), fill, outputTokens, fromEstimate)
}

func (c *remoteCodingCallbacks) PromptFillsContextWindow(promptTokens int) bool {
	return c != nil && c.compactor != nil && c.compactor.promptFillsWindow(promptTokens)
}

func (c *remoteCodingCallbacks) AbsorbContextOverflow(promptTokens int) bool {
	return c != nil && c.compactor != nil && c.compactor.absorbOverflow(promptTokens)
}

func (c *remoteCodingCallbacks) ContextCompactStalled() bool {
	return c != nil && c.compactor != nil && c.compactor.stalled
}

func (c *remoteCodingCallbacks) ReportContextWindowUsage(usedTokens, maxTokens int, estimated bool) {
	if c == nil || c.agent == nil || c.agent.handler == nil {
		return
	}
	if estimated {
		c.contextMeter.observeEstimate(usedTokens, maxTokens)
	}
	c.agent.handler.publishContextWindowUsageEstimate(codingSubAgentOwnerUserID(c.agent.loopCtx), usedTokens, maxTokens, estimated)
}
