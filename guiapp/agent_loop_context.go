package guiapp

import (
	"context"
	"log"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// ---------------------------------------------------------------------------
// LoopContext - per-loop mutable state, replacing shared fields on handler
// ---------------------------------------------------------------------------

// LoopContext holds per-loop mutable state, eliminating shared fields on the
// handler. Each agent loop (chat or background) gets its own LoopContext.
type LoopContext struct {
	ID          string   // unique loop identifier (e.g. "chat", "bg-coding-xxx")
	Kind        LoopKind // Chat or Background
	SlotKind    SlotKind // Coding, Scheduled, Auto (Background only)
	Description string   // human-readable task description
	// HostTask marks this turn as one the backend opened for the GUI (a
	// deploy, an ops run). The row belongs to the host, not to the person,
	// so the transcript must not present it as a request.
	HostTask bool
	// HostAuthored marks this turn's row as host-written text (a card
	// action label, a plan-gate command). It is not a request the person
	// typed, so the transcript must not present it as one.
	HostAuthored bool
	// HostOpensOwnTask marks this turn as one that opens a task of its
	// own, so the round it opens does not inherit the request in progress.
	HostOpensOwnTask bool

	mu            sync.RWMutex
	maxIterations int // current max iterations for this loop
	iteration     int // current iteration count
	// iterationExtensions counts in-place refills after the counter runs out.
	// The same loop keeps its tool transcript. A new task is not started.
	iterationExtensions int
	// iterationCeilingRaised is set when this turn grew the ceiling without a
	// refill, such as the chat auto-extend. The next message restores the
	// configured budget.
	iterationCeilingRaised bool
	// computerUseTerminalCeiling is the first iteration that must not start
	// once this loop's computer-use attempt can no longer inject. 0 means
	// no finish ceiling is stored, and also that a finished computer_done
	// noticed at iteration 0 must not start. The value stays for this loop
	// so a later refill cannot move it. The next message clears it.
	computerUseTerminalCeiling int
	status                     LoopState
	userCancelled              bool   // set only for an explicit user stop, before CancelC is closed
	cancelSource               string // first CancelWithSource reason, diagnostic only
	pauseAfterCurrent          bool   // finish the in-flight request or subtask, then stop before the next one
	replanRevision             int64  // increments when live user guidance should interrupt/re-plan
	supplementRevision         int64  // increments when an additive supplement is accepted without cancelling the in-flight operation
	replansSealed              bool   // final response won the accept/commit race; reject later steering
	// workStopVerdict caches the host's verification of this turn's stop
	// request. A stop tool call and the post-turn false-claim guard read the
	// same sentence, and classifying it twice would spend a second model call.
	// The entry is keyed by the text it decided, so steering cannot reuse it.
	workStopVerdict        *workStopVerdict
	currentOperationCancel context.CancelFunc
	currentOperation       *loopReplannableOperation
	cancelHooks            map[uint64]func()
	nextCancelHookID       uint64
	// semanticTurnGeneration distinguishes replacement of an inbound turn from
	// terminal loop cancellation. A supplied LoopContext may be reused before
	// the previous provider callback has returned, while CancelC intentionally
	// remains reusable only for the lifetime of this loop object. Managed
	// surfaces register a durable-revocation fence against this generation; a
	// fresh ingress advances it and runs the prior generation's fences.
	semanticTurnGeneration              uint64
	semanticTurnFences                  map[uint64]func()
	nextSemanticTurnFenceID             uint64
	semanticTurnReplacementCancels      map[uint64]context.CancelFunc
	nextSemanticTurnReplacementCancelID uint64
	backgroundTaskBoundaryExtensionKeys map[string]struct{}
	// codingKnowledgeRecallIDs are coding experiences returned by the main
	// agent's coding_knowledge_search during the current semantic turn. They
	// are provisional usage evidence: only a delegated runtime task can supply
	// the verified outcome that changes confidence.
	codingKnowledgeRecallGeneration uint64
	codingKnowledgeRecallIDs        []string
	// mainAgentCodingEvidence accumulates digested material tool events for a
	// main-agent direct coding turn. It uses its own mutex because the tool
	// dispatch may hash events while the turn mutex is held elsewhere.
	mainAgentCodingMu       sync.Mutex
	mainAgentCodingEvidence *mainAgentCodingEvidenceState
	// Per-turn craft_tool budget state. Kept on LoopContext (never on the
	// shared IMMessageHandler) so concurrent sessions stay isolated.
	craftBudgetMu    sync.Mutex
	craftToolCalls   int
	craftToolElapsed time.Duration
	craftToolStreak  int

	Conversation []interface{}             // this loop's conversation messages
	History      []agent.ConversationEntry // loaded history (for chat loops)

	ContinueC chan int         // receive additional rounds (Background only)
	StatusC   chan StatusEvent // send status events to Chat Loop
	CancelC   chan struct{}    // signal to stop the loop
	DoneC     chan struct{}    // closed when runAgentLoop exits; used to wait for cleanup

	HTTPClient *http.Client // chat or task client
	SessionID  string       // associated remote session (if any)
	JobID      string       // associated trace job
	RunID      string       // associated trace run
	Platform   string       // originating IM platform ("desktop", "weixin_local", etc.)
	// repoMaintCapHit is set when a GitHub repo-maint turn has used its three
	// extra iteration waves. The host treats that as a failed maintenance job.
	repoMaintCapHit bool
	UserID          string    // owning user/session ID (e.g. "desktop-user", "desktop-user:{path}")
	Lang            string    // user language ("zh", "en"); used by i18n.T for progress messages
	// extraEnv holds task-scoped environment variables (e.g. virtual repository
	// variable mappings such as CMAKE_INSTALL_PREFIX) injected into tool
	// execution contexts without mutating process os.Environ.
	extraEnv        map[string]string
	StartedAt       time.Time // when this loop was spawned
	Runtime         RuntimeContext
	// Host is the request-level capability surface supplied through Runtime.Execute.
	// When nil, the loop uses the process GUI host (desktop capture/open).
	Host agentruntime.HostCapabilities
	// RuntimeEventSink is an optional transport-neutral event sink. GUI hosts
	// may install it to receive the same assistant/tool/run event envelope as
	// MaClawSrv; nil preserves the existing Wails/IM callback behavior.
	RuntimeEventSink agentruntime.EventSink
	// Loop-scoped tools unlocked by discover_tool. Not a shared pin.
	discoveredConditionalTools map[string]bool
	// skillPreferenceReleased latches that this turn's forced skill
	// preference was discharged mid-loop: a required market search ran, or a
	// skill tool failed. BuildToolsForModelRequest recomputes the inbound
	// posture every request; without this latch the recompute would silently
	// re-force a preference the loop already resolved.
	skillPreferenceReleased bool
	// grantSurfaceContract records which discovery grants the last surface
	// build admitted (the zero value admits everything). discover_tool must
	// report a grant the contract refuses or holds as such, not promise it
	// for the next request.
	grantSurfaceContract surfaceGrantContract
	// discoveredMCPBinds are installed MCP tools this loop's discover_tool
	// identified. The next legacy model request publishes them as x:mcp
	// grants. They are not host-tool names and are not a shared pin.
	discoveredMCPBinds map[string]discoveredMCPBind
	// unlandedGrantNames records discovered grants absent from the last
	// rendered surface. Contract holds (search/guided/light) explain some;
	// the rest are names a mid-build fence (workflow, expert, group, direct
	// mode, plan phase) removed after the grant landed — discover_tool
	// reports either honestly instead of promising the next request.
	unlandedGrantNames map[string]bool
	// sharedDiscoveryOverlay marks a loop whose shared callbacks project
	// recorded discover_tool grants onto the request surface itself.
	sharedDiscoveryOverlay bool
	// exposedToolNames is the last closed surface rendered for this loop.
	// Discovery status is relative to this set, not the global core catalog.
	exposedToolNames []string
	// discoverToolCalls counts discover_tool invocations on this loop.
	discoverToolCalls int
	// ingressFingerprint is a host-computed digest of the authenticated inbound
	// payload and request-scoped client binding. RequestID only identifies a
	// transport retry inside this exact payload; it must not let a changed body,
	// attachment set, or device tool catalog reuse a prior turn's grants.
	ingressFingerprint string
	// CodingTaskIngressToken is copied from a host-only message field. It is an
	// opaque one-shot capability, not a session/user/runtime identifier.
	CodingTaskIngressToken string
	// semanticInvocation is a host-issued, loop-private identity for the
	// managed semantic surface.  It deliberately does not reuse RequestID,
	// LoopContext.ID, a project path, or a user-controlled task description:
	// those values describe transport/runtime lifetime, not an authorization
	// lineage.  The fields stay private so neither a provider nor the model can
	// select or restore a semantic root by name.
	semanticInvocation semanticLoopInvocationIdentity
	// semanticResidueCandidateNeeds is the capability set of the managed plan
	// published for this loop. Settle copies it onto the desktop conversation
	// residue after the loop returns. It is not a grant and not a route revision.
	semanticResidueCandidateNeeds []tool.CapabilityNeed
	semanticResidueCandidateText  string
	// semanticResidueUsed counts successful invocations in this loop, keyed by
	// capability. semanticResidueRemaining is the session ceiling still
	// available at the start of the loop. LookupFacts says this task already
	// has a host web-lookup result.
	semanticResidueUsed        map[string]int
	semanticResidueRemaining   map[string]int
	semanticResidueLookupFacts bool
	semanticResidueLookupUsed  bool
	// discoveryNamedSkillDoc is a skill body the user named, or a discovery
	// petition loaded. It is instructions. It does not add bash.
	discoveryNamedSkillDoc *NLSkillDefinition
	// semanticSessionCeilingSpent closes this turn. No legacy tool name may run.
	semanticSessionCeilingSpent bool
	// capabilityExtensionReason opens a closed skill-search and craft_tool
	// turn when the managed catalog has no built-in for the request. An empty
	// reason keeps the host rejection. Paths are the unsupported files, if any.
	capabilityExtensionReason string
	capabilityExtensionPaths  []string
	// semanticPriorPlanClosed is the previous turn's ceiling, copied off the
	// residue. It is not inferred from the assistant's wording.
	semanticPriorPlanClosed bool
	// semanticTurnAnswerOnly is a greeting while a desktop task is still open.
	// This turn lists no tools. It does not spend or close that task.
	semanticTurnAnswerOnly bool
	// ComputerUseBlockedForLocalFileWork is a per-turn control-plane fence. It
	// survives tool recovery and dynamic augmentation so a staged attachment
	// cannot accidentally re-enable desktop automation later in the same loop.
	// Explicit @computer / "computer use" requests never set this flag.
	ComputerUseBlockedForLocalFileWork bool
	// autoExtractExpandedText is the host-expanded picker prompt for this
	// leftover turn. HostKeep reads it so truncated=true is visible without
	// feeding the injected body into BM25 ranking.
	autoExtractExpandedText string
	// ComputerUseFresh is this turn's CU gate "new task" bit (not sticky).
	// It must not be stored on the process-global session.
	ComputerUseFresh bool
	// ComputerUseActive is the latched gate decision for this request.
	// The chat main loop keeps it false. A computer helper and the
	// longhorizon gui_executor ring are the loops that may set it.
	ComputerUseActive bool
	// ComputerHelper is the one computer-use helper for this screen.
	// The chat loop that dispatched it stays false.
	ComputerHelper bool
	// ComputerHelperNoted latches the dispatch so prompt rebuilds do not
	// start a second helper.
	ComputerHelperNoted      bool
	ComputerHelperDispatched bool
	ComputerHelperQueued     bool
	ComputerHelperGoal       string
	ComputerHelperLimits     string
	ComputerHelperSuccess    string
	// DesktopMessageHelperOwns is set on the chat loop that dispatched a
	// desktop IM send. That loop must not deliver the same message itself.
	DesktopMessageHelperOwns bool
	// ComputerUseGateSettled is true after the first gateComputerUse for this
	// LoopContext. Prompt rebuilds and tool refresh must not re-run UIC.
	ComputerUseGateSettled bool
	// ComputerUseBegun latches Begin to this RequestID so prompt rebuilds
	// (light→full, post-tool refresh) cannot wipe TaskState.
	ComputerUseBegun bool
	// ComputerUseRoutingText is the same gate input used for tool injection
	// and the Computer Use playbook (not CompactQueryForEmbedding).
	ComputerUseRoutingText string
	// ComputerUseOwner is the SessionKey/UserID used for this turn's CU
	// session and TaskState. Playbook extra must use it, not the process-global
	// activeOwner, so a concurrent tab cannot inject the wrong contract.
	ComputerUseOwner string
	// HorizonRole is set only for LongHorizon inner episodes (cli_executor /
	// gui_executor / browser_executor). Empty means ordinary IM/CU.
	HorizonRole string
	// ResumeWorkingState is a one-shot carrier from AskUser / RecordAudio
	// consume. Ordinary chat and leftover pending maps must not set this.
	// bindLoopResumeWorkingState clears a reused LoopContext leftover.
	ResumeWorkingState *agent.WorkingState
	// SessionFacts is the in-task fact overlay for this agent instance.
	// Continue turns in the same panel reuse it so updated claims win over
	// historical recall still sitting in conversation history.
	SessionFacts *agent.SessionFactOverlay
	// ClientTools and ClientToolContext are immutable per-turn snapshots. They
	// keep dynamically declared device tools out of the global tool registry.
	ClientTools       []agent.ClientToolDefinition
	ClientToolContext *agent.ClientToolContext
	// DeliveryTarget is a copy of the authenticated inbound channel target.
	// Tool parameters and LLM text cannot alter it.
	DeliveryTarget *agent.DeliveryTarget

	// codeSessionID scopes source-preview events emitted by nested coding
	// SubAgents to the same UI code session opened by the workflow runner.
	codeSessionID string
	// queuedGoalTurnHold is the inbound message's park flag. It stays false
	// until schedulePostLoopSideEffects runs and this loop will arm the next
	// goal turn. A return before that leaves the flag false, and the message
	// handler puts the parked continuation back.
	queuedGoalTurnHold *bool

	// SkipNeedsConfirmGate is set only for non-review continuations that have
	// their own interaction state, such as attachment bypasses or ask_user
	// replies. A workflow phase awaiting review overrides this flag so every
	// NeedsConfirm phase still stops for explicit confirmation or supplement.
	//
	// This flag also bypasses the Coding Tool Gate unless the current message
	// has a genuine coding classification. When the message IS a new coding
	// task (intent=coding), the coding gate enforces the three-phase flow
	// regardless of this flag.
	SkipNeedsConfirmGate bool

	// WorkflowAgentLoop is true when this loop was launched by the workflow
	// engine to produce the current phase deliverable. Workflow tool policy must
	// remain active in this case even if the user message was a confirmation that
	// set SkipNeedsConfirmGate.
	WorkflowAgentLoop bool

	// NoWorkflowInterception is the current message's host opt-out. The
	// new-task wizard sets it when the draft is「无」. Semantic planning
	// reads it so a catalog workflow_task cannot HostReject a turn the host
	// already kept in chat. It is per message: a reused LoopContext must
	// take the value from the inbound message, not from the previous turn.
	NoWorkflowInterception bool

	// LLMCaller overrides the scheduler lane for this loop. Desktop chat
	// tasks use chat_task_loop so a later chat turn does not cancel them.
	LLMCaller string
	// ForegroundChatBudget caps a desktop chat turn when set. Zero keeps the
	// normal limit. Desktop chat leaves it zero: a call count is not a stop.
	ForegroundChatBudget int
	// ForegroundToolRounds is cleared with the turn envelope. A call count
	// does not reject a tool or end the turn.
	ForegroundToolRounds int
	// ChatTaskHandoffSent is set once this turn has successfully dispatched or
	// steered. Later work tools, and a second dispatch, stay closed.
	ChatTaskHandoffSent bool
	// ForegroundHandoffNeeded closes the rest of this chat turn. A refused
	// desktop-control call does not set it: the computer-use gate starts the
	// helper, and this chat turn keeps its own tools. resetSemanticTurnLocalState
	// clears it.
	ForegroundHandoffNeeded bool
	// OfferChatTaskDispatch lets this short chat turn hand long work off.
	// It is per message. prepareIMLoopContext clears it, and the entry path
	// sets it again only when this message may dispatch.
	OfferChatTaskDispatch bool
	// DiscoveryCatalogMiss is set when this turn's discovery tools_search
	// needs matched nothing. Fulfillment is search_and_install_skill, then
	// craft_tool. Dispatch and the automatic foreground handoff stay closed
	// for the rest of the turn: a background worker reclassifies from the
	// prompt it is given and would satisfy the request by downloading
	// something else. On 2026-11-05 a generate-a-picture turn did that and
	// the workspace scan then published an unrelated PDF as the artifact.
	DiscoveryCatalogMiss bool
	// discoveryMissExtensionSettled is set once search_and_install_skill
	// installed a skill or craft_tool returned success. Dispatch stays
	// closed either way; the reason tells the model which step is done.
	discoveryMissExtensionSettled bool
	// discoveryBatchPendingSearch counts tools_search calls declared in the
	// current assistant batch that have not executed. Dispatch stays closed
	// until they run. Starting the worker first sets the handoff fence, that
	// fence drops the later search, and a catalog miss is never recorded.
	discoveryBatchPendingSearch int
	// ChatTaskID is set when this loop is itself a background chat task.
	ChatTaskID string
	// sessionRoundEpochAtStart is the session-round epoch this turn observed
	// when it entered. A newer user message bumps the epoch; this turn must
	// not arm a continuation that would resume work the user moved past.
	sessionRoundEpochAtStart uint64
	// WorkLiveAtStart is true when this chat turn opened while a task, a
	// desktop run, or another foreground loop was still going. The stop-claim
	// guard reads it after the reply is written.
	WorkLiveAtStart bool
	// WorkStopRan is set when this turn actually cancelled that work.
	WorkStopRan bool
	// WorkStopIdle is the verified result of that cancel.
	WorkStopIdle bool

	// WorkflowDocBuffer accumulates all non-tool text output across iterations
	// during a V2 workflow agent loop. Used by captureWorkflowDocAfterAgentLoop
	// to capture the complete phase document instead of relying on resp.Text
	// (which only contains the last iteration's text).
	WorkflowDocBuffer strings.Builder

	// WorkflowDocPhase is true when this V2 workflow agent loop is running a
	// phase that requires user confirmation (NeedsConfirm=true). The LLM produces
	// structured output (analysis report, design doc, task list) and the system
	// waits for user review before advancing to the next phase.
	// The phase MAY still use tools (e.g. read_file to parse a disclosure document)
	// but its primary output is a confirmable document, not free-form execution.
	// When false (implementation, verification), the LLM freely uses tools to
	// complete the task without intermediate confirmation.
	WorkflowDocPhase bool

	// WorkflowPhaseID is the active V2 phase ID for protocol-aware cleanup of
	// model output before it reaches workflow persistence or UI.
	WorkflowPhaseID string

	// WorkflowType is the active V2 template type (coding, business_plan, ...).
	// Desktop sends it as X-MaClaw-Workflow-Type when talking to Hub/HubCenter.
	WorkflowType string

	// WorkflowPhaseKind is the normalized V2 phase role (document_planning,
	// execution, review, ...). Desktop prefers this over WorkflowPhaseID for
	// X-MaClaw-Phase-Kind.
	WorkflowPhaseKind string

	// WorkflowID is the durable V2 workflow identity. Coding runtime tasks use
	// it for a stable Workflow/Phase projection; LoopContext.ID is only a
	// per-process execution-loop identity and must never be substituted here.
	WorkflowID string

	// SkipWorkflowDocCapture is set for workflow-launched execution paths whose
	// response is already a terminal execution report rather than a reviewable
	// phase document (e.g. pure-coding workbench turns that already emit a final report).
	SkipWorkflowDocCapture bool

	// WorkflowWrittenFiles tracks files produced during a workflow agent loop,
	// regardless of which tool created them. Sources:
	//   - write_file: file written directly to disk
	//   - send_file / send_to_im: file delivered to user (created via bash/Python/etc)
	// Used by captureWorkflowDocAfterAgentLoop to read the actual document
	// content when the LLM produces output via tools instead of streaming text.
	// Each entry is an absolute file path that was successfully written/delivered.
	WorkflowWrittenFiles []string

	// LansengerGroupPermissions is set only for local Lansenger group messages.
	// It keeps group-originated knowledge and filesystem access scoped all the
	// way through tool selection and execution.
	LansengerGroupPermissions *lansengerGroupPermissionPolicy
	// IsAskUserResponse is true when the current message is a response to a
	// previous ask_user tool question. In this case the user's text is a
	// continuation of an existing task, not a new independent request. The
	// agent loop should skip task-level routing decisions that assume a fresh
	// task (e.g. Skill preference evaluation), because the task context is
	// already established from the previous turn.
	IsAskUserResponse bool

	// CodingAttachments carries user image/file attachments into pure-coding
	// SubAgent turns (create-task coding_dev / remote_coding_dev). Cleared when
	// the template path finishes so follow-up re-arms do not re-send stale media.
	CodingAttachments []agent.MessageAttachment
}

type loopReplannableOperation struct {
	cancel context.CancelFunc
}

// bindLoopResumeWorkingState is the one-shot ResumeWorkingState write.
// A reused LoopContext must not keep a previous turn's workspace.
func bindLoopResumeWorkingState(loopCtx *LoopContext, resume *agent.WorkingState, askUserContext string) {
	if loopCtx == nil {
		return
	}
	if resume != nil && strings.TrimSpace(askUserContext) != "" {
		loopCtx.ResumeWorkingState = agent.CloneWorkingState(resume)
		return
	}
	loopCtx.ResumeWorkingState = nil
}

// NewLoopContext creates a LoopContext for a chat loop.
func (c *LoopContext) noteSemanticResidueUse(capability tool.CapabilityID) {
	if c == nil || strings.TrimSpace(string(capability)) == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.semanticResidueUsed == nil {
		c.semanticResidueUsed = map[string]int{}
	}
	c.semanticResidueUsed[string(capability)]++
	if tool.IsWebLookupCapability(capability) {
		c.semanticResidueLookupUsed = true
	}
}

func (c *LoopContext) semanticResidueUsage() (used map[string]int, lookupUsed bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.semanticResidueUsed) == 0 {
		return nil, c.semanticResidueLookupUsed
	}
	used = make(map[string]int, len(c.semanticResidueUsed))
	for key, value := range c.semanticResidueUsed {
		used[key] = value
	}
	return used, c.semanticResidueLookupUsed
}

func NewLoopContext(id string, maxIter int, httpClient *http.Client) *LoopContext {
	return &LoopContext{
		ID:            id,
		Kind:          LoopKindChat,
		maxIterations: maxIter,
		status:        LoopStateRunning,
		CancelC:       make(chan struct{}),
		DoneC:         make(chan struct{}),
		HTTPClient:    httpClient,
		StartedAt:     time.Now(),
	}
}

// NewBackgroundLoopContext creates a LoopContext for a background loop.
// parentCtx is an optional external cancellation context (e.g. scheduler
// timeout). When parentCtx is cancelled, the loop's CancelC is automatically
// closed. Pass nil if no external cancellation is needed.
func NewBackgroundLoopContext(id string, slotKind SlotKind, description string,
	maxIter int, httpClient *http.Client, statusC chan StatusEvent) *LoopContext {
	ctx := &LoopContext{
		ID:            id,
		Kind:          LoopKindBackground,
		SlotKind:      slotKind,
		Description:   description,
		maxIterations: maxIter,
		status:        LoopStateRunning,
		ContinueC:     make(chan int, 1),
		StatusC:       statusC,
		CancelC:       make(chan struct{}),
		DoneC:         make(chan struct{}),
		HTTPClient:    httpClient,
		StartedAt:     time.Now(),
	}
	return ctx
}

// BindParentContext attaches an external context.Context as a cancellation
// parent. When parentCtx is cancelled (e.g. scheduler timeout, shutdown),
// the loop's CancelC is automatically closed. This is the standard
// context composition pattern — child inherits parent's cancellation.
//
// Must be called before runAgentLoop starts. The internal goroutine exits
// when either parentCtx is cancelled OR DoneC is closed (loop finishes),
// whichever comes first — no goroutine leak.
func (c *LoopContext) BindParentContext(parentCtx context.Context) {
	if parentCtx == nil {
		return
	}
	source := "parent-context"
	if labeled, ok := parentCtx.Value(loopCancelSourceKey{}).(string); ok && strings.TrimSpace(labeled) != "" {
		source = strings.TrimSpace(labeled)
	}
	go func() {
		select {
		case <-parentCtx.Done():
			c.CancelWithSource(source)
		case <-c.DoneC:
			// loop finished normally; goroutine exits cleanly
		}
	}()
}

// loopCancelSourceKey labels an external cancellation context so
// BindParentContext records which transport ended the turn instead of a
// generic "parent-context".
type loopCancelSourceKey struct{}

func withLoopCancelSource(ctx context.Context, source string) context.Context {
	if ctx == nil || strings.TrimSpace(source) == "" {
		return ctx
	}
	return context.WithValue(ctx, loopCancelSourceKey{}, strings.TrimSpace(source))
}

// MaxIterations returns the current max iterations (thread-safe).
func (c *LoopContext) MaxIterations() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.maxIterations
}

// SetMaxIterations sets the max iterations (thread-safe).
func (c *LoopContext) SetMaxIterations(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxIterations = n
}

// AddMaxIterations atomically adds n to max iterations.
func (c *LoopContext) AddMaxIterations(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.maxIterations += n
}

// extendedIterationCeiling is the limit last raised inside this loop.
// A later refresh must not clamp it back down to the original budget.
func (c *LoopContext) extendedIterationCeiling() (int, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.iterationExtensions <= 0 || c.maxIterations <= 0 {
		return 0, false
	}
	return c.maxIterations, true
}

// setCodeSessionID publishes the preview session for this coding turn.
// The next message clears it. Readers in the running loop take the same lock.
func (c *LoopContext) setCodeSessionID(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.codeSessionID = id
	c.mu.Unlock()
}

// codeSessionIDValue is the preview session for this coding turn.
func (c *LoopContext) codeSessionIDValue() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.codeSessionID
}

// codingSessionOpen reports the preview session for the coding turn that is
// on this loop. The workbench sets it before the task runs and the next
// message clears it.
func (c *LoopContext) codingSessionOpen() bool {
	return strings.TrimSpace(c.codeSessionIDValue()) != ""
}

// claimIterationExtension allows one more wave of iterations in this loop.
// A turn that never called a tool, a light lookup, and a cancelled turn stop.
// An ordinary chat stops after the session wave cap. An unfinished coding
// task stays in this loop and only grows its round count.
func (c *LoopContext) claimIterationExtension(toolCalls int) bool {
	return c.claimIterationExtensionForOpenTask(toolCalls, false)
}

// releaseTurnIterationExtension drops a previous turn's refill. The counter
// and the raised ceiling belong to that turn. A reused loop must not keep
// them, or the next message inherits a spent cap or an unfinished coding
// session's open budget. codeSessionID is the preview session for one
// coding turn; the workbench sets it again after this reset.
func (c *LoopContext) releaseTurnIterationExtension(configuredMax int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	raised := c.iterationExtensions > 0 || c.iterationCeilingRaised
	c.iterationExtensions = 0
	c.iterationCeilingRaised = false
	c.computerUseTerminalCeiling = 0
	c.codeSessionID = ""
	if raised && configuredMax > 0 && c.maxIterations != configuredMax {
		c.maxIterations = configuredMax
	}
	c.mu.Unlock()
	// Reset per-turn craft_tool budget outside c.mu so lock ordering stays
	// flat and reused chat LoopContexts never inherit a spent budget.
	c.resetCraftToolBudget()
}

// turnIterationCeiling is the limit set for this turn, such as set_max_iterations.
func (c *LoopContext) turnIterationCeiling() (int, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.iterationCeilingRaised || c.maxIterations <= 0 {
		return 0, false
	}
	return c.maxIterations, true
}

// raiseIterationCeiling stores a limit that belongs to this turn. The next
// message restores the configured budget.
func (c *LoopContext) raiseIterationCeiling(n int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.maxIterations = n
	c.iterationCeilingRaised = true
	c.mu.Unlock()
}

// dropRaisedIterationCeiling clears an auto-extend mark. A computer-use
// attempt that can no longer inject replaces that mark with its own finish
// ceiling. Leaving the mark set stops the next round as soon as the counter
// passes the finish limit, before those rounds run.
func (c *LoopContext) dropRaisedIterationCeiling() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.iterationCeilingRaised = false
	c.mu.Unlock()
}

func (c *LoopContext) claimIterationExtensionForOpenTask(toolCalls int, codingStillOpen bool) bool {
	if c == nil || toolCalls <= 0 || c.IsCancelled() || c.Runtime.Execution.IsLight() {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !codingStillOpen && strings.TrimSpace(c.codeSessionID) != "" {
		codingStillOpen = true
	}
	// An open coding task keeps this conversation. Stopping here used to end
	// the agent and wait for another user message, which starts a new agent
	// and redoes finished steps. The round count is the only thing that
	// grows. Chat still stops at the session wave cap. Cancel, an explicit
	// stop, and a compaction that can no longer shrink the prompt end the
	// turn. A run of unique tool arguments does not.
	if !codingStillOpen && c.iterationExtensions >= sessionRoundContinuationMaxWaves {
		return false
	}
	c.iterationExtensions++
	return true
}

func (c *LoopContext) MarkBackgroundTaskBoundaryExtended(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := strings.Split(key, ",")
	if c.backgroundTaskBoundaryExtensionKeys == nil {
		c.backgroundTaskBoundaryExtensionKeys = make(map[string]struct{}, len(keys))
	}
	hasNewKey := false
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if _, exists := c.backgroundTaskBoundaryExtensionKeys[k]; !exists {
			hasNewKey = true
		}
	}
	if !hasNewKey {
		return false
	}
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k != "" {
			c.backgroundTaskBoundaryExtensionKeys[k] = struct{}{}
		}
	}
	return true
}

// Iteration returns the current iteration count (thread-safe).
func (c *LoopContext) Iteration() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.iteration
}

// SetIteration sets the current iteration count (thread-safe).
func (c *LoopContext) SetIteration(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.iteration = n
}

// IncrementIteration atomically increments the iteration counter by 1.
func (c *LoopContext) IncrementIteration() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.iteration++
	return c.iteration
}

func (c *LoopContext) RequestReplan() int64 {
	revision, _ := c.TryRequestReplan(nil)
	return revision
}

// TryRequestReplan atomically queues steering and advances the replan revision.
// enqueue runs while the final-response gate is held, so an accepted guide can
// never lose a race to final response commit.
func (c *LoopContext) TryRequestReplan(enqueue func()) (int64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	if c.replansSealed || c.isCancelledLocked() || c.isDoneLocked() {
		c.mu.Unlock()
		return c.replanRevision, false
	}
	if enqueue != nil {
		enqueue()
	}
	c.replanRevision++
	cancel := c.currentOperationCancel
	revision := c.replanRevision
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return revision, true
}

// TryAcceptSupplement atomically queues an additive supplement (a continuation
// or extra requirement for the running task) without cancelling the in-flight
// model or tool operation. enqueue runs while the final-response gate is held,
// so an accepted supplement can never lose a race to final-response commit.
// TransformConversation delivers it at the next conversation boundary, and
// TrySealReplans refuses a final response until it has been incorporated.
func (c *LoopContext) TryAcceptSupplement(enqueue func()) (int64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	if c.replansSealed || c.isCancelledLocked() || c.isDoneLocked() {
		c.mu.Unlock()
		return c.supplementRevision, false
	}
	if enqueue != nil {
		enqueue()
	}
	c.supplementRevision++
	revision := c.supplementRevision
	c.mu.Unlock()
	return revision, true
}

// TrySealReplans atomically commits a final-response boundary. It succeeds
// only when TransformConversation has incorporated every accepted steering
// input (interruptive replans and additive supplements alike). Callers pass
// the SteerRevision snapshot taken before draining pending injections.
func (c *LoopContext) TrySealReplans(processedRevision int64) bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.replanRevision+c.supplementRevision > processedRevision {
		return false
	}
	c.replansSealed = true
	return true
}

func (c *LoopContext) AcceptingReplans() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return !c.replansSealed && !c.isCancelledLocked() && !c.isDoneLocked()
}

func (c *LoopContext) ReplanRevision() int64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.replanRevision
}

// SteerSnapshot returns both steering watermarks under one lock so the
// interruptive and combined revisions cannot disagree when a replan arrives
// between two separate reads. Hosts snapshot before draining pending
// injections and store both values; finalization seals against the combined
// watermark alone.
func (c *LoopContext) SteerSnapshot() (replanRevision, steerRevision int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.replanRevision, c.replanRevision + c.supplementRevision
}

// SteerRevision returns the combined revision of every steering input
// (interruptive replan + additive supplement) accepted for this loop. Hosts
// snapshot it before draining pending injections; finalization can seal only
// after every accepted input has been incorporated.
func (c *LoopContext) SteerRevision() int64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.replanRevision + c.supplementRevision
}

// SupplementRevision returns the number of additive supplements accepted for
// this loop. Interruptive replans use ReplanRevision.
func (c *LoopContext) SupplementRevision() int64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.supplementRevision
}

func (c *LoopContext) BeginReplannableOperation(parent context.Context) (context.Context, context.CancelFunc, int64) {
	if c == nil {
		if parent == nil {
			parent = context.Background()
		}
		ctx, cancel := context.WithCancel(parent)
		return ctx, cancel, 0
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	op := &loopReplannableOperation{cancel: cancel}
	c.mu.Lock()
	c.currentOperationCancel = cancel
	c.currentOperation = op
	revision := c.replanRevision
	c.mu.Unlock()
	go func() {
		select {
		case <-c.CancelC:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() { c.endReplannableOperation(op) }, revision
}

func (c *LoopContext) endReplannableOperation(op *loopReplannableOperation) {
	if c == nil || op == nil {
		return
	}
	op.cancel()
	c.mu.Lock()
	if c.currentOperation == op {
		c.currentOperationCancel = nil
		c.currentOperation = nil
	}
	c.mu.Unlock()
}

func (c *LoopContext) ReplanRequestedSince(revision int64) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.replanRevision > revision
}

// State returns the current status string (thread-safe).
func (c *LoopContext) State() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status.String()
}

// LoopState returns the current typed loop state (thread-safe).
func (c *LoopContext) LoopState() LoopState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status
}

// SetState sets the status string (thread-safe).
func (c *LoopContext) SetState(s string) {
	c.SetLoopState(normalizeLoopState(s))
}

// SetLoopState sets the typed loop state (thread-safe).
func (c *LoopContext) SetLoopState(s LoopState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = normalizeLoopState(s.String())
}

// MarkUserCancel records an explicit user stop. Call it before Cancel so the
// loop can tell a stop button from shutdown, timeout, or turn replacement.
func (c *LoopContext) MarkUserCancel() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.userCancelled = true
	c.mu.Unlock()
}

// UserCancelled reports whether this loop was stopped by the user.
func (c *LoopContext) UserCancelled() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.userCancelled
}

// RequestPauseAfterCurrent asks the loop to finish the request or subtask
// already in progress, then stop before the next one. It does not cancel the
// in-flight model call or a small task that has already started.
func (c *LoopContext) RequestPauseAfterCurrent() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.pauseAfterCurrent = true
	c.mu.Unlock()
}

// PauseAfterCurrentRequested reports a pending pause without consuming it.
func (c *LoopContext) PauseAfterCurrentRequested() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.pauseAfterCurrent
}

// ConsumePauseAfterCurrent reports and clears a pending pause.
func (c *LoopContext) ConsumePauseAfterCurrent() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.pauseAfterCurrent {
		return false
	}
	c.pauseAfterCurrent = false
	return true
}

// Cancel signals the loop to stop.
func (c *LoopContext) Cancel() {
	c.CancelWithSource("unspecified")
}

// CancelSource reports the reason recorded for the first cancellation. It is
// "" until Cancel or CancelWithSource closes CancelC. Diagnostics only.
func (c *LoopContext) CancelSource() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cancelSource
}

// CancelWithSource signals the loop to stop and records why. Before this,
// every cancel (stop button, remote control stop_task, an MCP request context
// ending, shutdown) logged nothing and looked identical to an upstream model
// failure. The calling stack is logged once, on the transition itself.
func (c *LoopContext) CancelWithSource(source string) {
	if c == nil {
		return
	}
	source = strings.TrimSpace(source)
	if source == "" {
		source = "unspecified"
	}
	c.mu.Lock()
	// Compatibility/test-created LoopContexts may omit CancelC.  Treat that as
	// an uninitialised cancellation signal, not as a nil channel to close: the
	// latter panics while c.mu is held and can deadlock deferred hook cleanup.
	if c.CancelC == nil {
		c.CancelC = make(chan struct{})
	}
	select {
	case <-c.CancelC:
		// already closed
		c.mu.Unlock()
		return
	default:
		close(c.CancelC)
	}
	if c.cancelSource == "" {
		c.cancelSource = source
	}
	loopID, userID, platform, kind := c.ID, c.UserID, c.Platform, c.Kind
	done := false
	select {
	case <-c.DoneC:
		done = true
	default:
	}
	hooks := make([]func(), 0, len(c.cancelHooks))
	for _, hook := range c.cancelHooks {
		hooks = append(hooks, hook)
	}
	// A completed coding attempt unregisters itself. Retaining callbacks after
	// cancellation would only keep host/store references alive while this loop
	// unwinds.
	c.cancelHooks = nil
	// The terminal state is now fully published while the lock is held.  An
	// unregister closure that races with hook execution must observe this
	// closed channel and become a no-op rather than waiting for c.mu.
	c.mu.Unlock()
	if !done {
		log.Printf("[loop-cancel] loop=%q kind=%v platform=%q user=%q source=%s\n%s", loopID, kind, platform, userID, source, loopCancelCallerStack())
	}
	// Hooks persist the durable cancellation boundary (for example a coding
	// runtime task). Run them after releasing the loop lock: SQLite can block
	// briefly, and hook code must never re-enter LoopContext while it is held.
	for _, hook := range hooks {
		if hook != nil {
			hook()
		}
	}
}

// loopCancelCallerStack captures the short call path that cancelled a loop.
// Without it a silent Cancel() cannot be attributed to a stop button, a Hub
// remote-control op, an MCP request ending, or shutdown.
func loopCancelCallerStack() string {
	pcs := make([]uintptr, 16)
	n := runtime.Callers(2, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	var b strings.Builder
	shown := 0
	for {
		frame, more := frames.Next()
		if strings.HasPrefix(frame.Function, "runtime.") ||
			strings.HasSuffix(frame.Function, "(*LoopContext).Cancel") ||
			strings.HasSuffix(frame.Function, "(*LoopContext).CancelWithSource") {
			if !more {
				break
			}
			continue
		}
		b.WriteString("	at ")
		b.WriteString(frame.Function)
		b.WriteString(" (")
		b.WriteString(frame.File)
		b.WriteString(":")
		b.WriteString(strconv.Itoa(frame.Line))
		b.WriteString(")\n")
		shown++
		if !more || shown >= 6 {
			break
		}
	}
	return b.String()
}

// RegisterCancelHook binds a short, host-owned cleanup action to this loop's
// explicit cancellation boundary. It is used for durable runtime cancellation
// in addition to the normal in-process CancelC signal. The returned function
// unregisters the hook once the operation reaches its own terminal state.
func (c *LoopContext) RegisterCancelHook(hook func()) func() {
	if c == nil || hook == nil {
		return func() {}
	}
	c.mu.Lock()
	if c.isCancelledLocked() {
		c.mu.Unlock()
		hook()
		return func() {}
	}
	c.nextCancelHookID++
	id := c.nextCancelHookID
	if c.cancelHooks == nil {
		c.cancelHooks = make(map[uint64]func())
	}
	c.cancelHooks[id] = hook
	c.mu.Unlock()
	return func() {
		// Cancel clears the entire hook set before invoking callbacks.  A
		// terminal cleanup may race with (or be reached re-entrantly from) a
		// cancellation callback; once the signal is closed there is nothing
		// left to unregister, and taking c.mu here can deadlock that cleanup.
		select {
		case <-c.CancelC:
			return
		default:
		}
		c.mu.Lock()
		delete(c.cancelHooks, id)
		c.mu.Unlock()
	}
}

// RegisterCancelHookForContext additionally removes the hook when ctx ends.
// It is appropriate for an individual runtime Attempt: a regular operation
// completion must not leave a stale hook that cancels a later task in the
// same user loop.
func (c *LoopContext) RegisterCancelHookForContext(ctx context.Context, hook func()) func() {
	unregister := c.RegisterCancelHook(hook)
	if ctx == nil {
		return unregister
	}
	go func() {
		<-ctx.Done()
		unregister()
	}()
	return unregister
}

// ReplaceSemanticTurn discards the private semantic identity for a fresh
// inbound request and durably fences every surface published for the prior
// request. This is deliberately separate from Cancel: a caller may reuse a
// LoopContext, so closing CancelC would permanently poison the replacement.
//
// Fences run after releasing c.mu because they may synchronously persist route
// cancellation in SQLite. They are best-effort only in the sense that a
// failure is reported by the fence owner; authority is never transferred to
// the new turn while a prior fence is pending.
func (c *LoopContext) ReplaceSemanticTurn() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.semanticTurnGeneration++
	// Provisional knowledge-recall evidence belongs to the prior turn. Drop it
	// now instead of waiting for the next note to notice the generation change.
	c.codingKnowledgeRecallGeneration = c.semanticTurnGeneration
	c.codingKnowledgeRecallIDs = nil
	fences := make([]func(), 0, len(c.semanticTurnFences))
	for _, fence := range c.semanticTurnFences {
		fences = append(fences, fence)
	}
	c.semanticTurnFences = nil
	replacementCancels := make([]context.CancelFunc, 0, len(c.semanticTurnReplacementCancels))
	for _, cancel := range c.semanticTurnReplacementCancels {
		replacementCancels = append(replacementCancels, cancel)
	}
	c.semanticTurnReplacementCancels = nil
	c.semanticInvocation = semanticLoopInvocationIdentity{}
	c.mu.Unlock()
	// Stop in-flight planning/catalog work before revoking any published
	// surface. CancelC is deliberately not involved: it belongs to the reusable
	// loop object and would also poison the fresh replacement turn.
	for _, cancel := range replacementCancels {
		if cancel != nil {
			cancel()
		}
	}
	for _, fence := range fences {
		if fence != nil {
			fence()
		}
	}
}

// RegisterSemanticTurnReplacementCancel associates request-local planning
// with exactly one inbound generation. A replacement stops this work even
// though the LoopContext itself remains usable. If it already lost the race,
// the cancel runs immediately and the caller must fail the stale request
// closed rather than publishing a model-visible surface.
func (c *LoopContext) RegisterSemanticTurnReplacementCancel(generation uint64, cancel context.CancelFunc) (func(), bool) {
	if c == nil || cancel == nil {
		return func() {}, c != nil
	}
	c.mu.Lock()
	if c.semanticTurnGeneration != generation {
		c.mu.Unlock()
		cancel()
		return func() {}, false
	}
	c.nextSemanticTurnReplacementCancelID++
	id := c.nextSemanticTurnReplacementCancelID
	if c.semanticTurnReplacementCancels == nil {
		c.semanticTurnReplacementCancels = make(map[uint64]context.CancelFunc)
	}
	c.semanticTurnReplacementCancels[id] = cancel
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.semanticTurnReplacementCancels, id)
		c.mu.Unlock()
	}, true
}

// SemanticTurnContext is a request context for work that must not survive a
// fresh ingress replacement. It composes terminal loop cancellation with the
// generation-specific replacement fence; callers must use the returned cleanup
// after their request-bound classification, catalog, or planning work ends.
func (c *LoopContext) SemanticTurnContext(generation uint64) (context.Context, func(), bool) {
	if c == nil {
		ctx, cancel := context.WithCancel(context.Background())
		return ctx, cancel, generation == 0
	}
	base, cancelBase := c.Context()
	ctx, cancelReplacement := context.WithCancel(base)
	remove, current := c.RegisterSemanticTurnReplacementCancel(generation, cancelReplacement)
	cleanup := func() {
		remove()
		cancelReplacement()
		cancelBase()
	}
	if !current {
		cleanup()
	}
	return ctx, cleanup, current
}

// SemanticTurnCurrent reports whether a host-captured generation still owns
// this reusable LoopContext. Generation zero is the initial, valid generation
// of a newly created LoopContext; only a nil context has no host turn.
func (c *LoopContext) SemanticTurnCurrent(generation uint64) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.semanticTurnGeneration == generation
}

// SemanticTurnGeneration returns the host-private replacement generation for
// the current inbound turn. It is not a transport, runtime, or model-visible
// identity and must never be used in an InvocationScope or host-call key.
func (c *LoopContext) SemanticTurnGeneration() uint64 {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.semanticTurnGeneration
}

const maxCodingKnowledgeRecallIDsPerTurn = 64

// noteCodingKnowledgeRecallIDs records experiences returned by the main
// agent's coding knowledge search. generation is the turn generation captured
// when the tool call started: a late result from a replaced turn is dropped
// instead of contaminating the new turn.
func (c *LoopContext) noteCodingKnowledgeRecallIDs(generation uint64, ids []string) {
	if c == nil || len(ids) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.semanticTurnGeneration {
		return
	}
	if c.codingKnowledgeRecallGeneration != c.semanticTurnGeneration {
		c.codingKnowledgeRecallGeneration = c.semanticTurnGeneration
		c.codingKnowledgeRecallIDs = nil
	}
	c.codingKnowledgeRecallIDs = appendUniqueExperienceIDs(c.codingKnowledgeRecallIDs, ids)
	if len(c.codingKnowledgeRecallIDs) > maxCodingKnowledgeRecallIDsPerTurn {
		c.codingKnowledgeRecallIDs = c.codingKnowledgeRecallIDs[len(c.codingKnowledgeRecallIDs)-maxCodingKnowledgeRecallIDsPerTurn:]
	}
}

// snapshotCodingKnowledgeRecallIDs returns a copy for observation/tests. It
// does not consume the evidence, so a later delegation in the same turn can
// still record it.
func (c *LoopContext) snapshotCodingKnowledgeRecallIDs() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.codingKnowledgeRecallGeneration != c.semanticTurnGeneration {
		return nil
	}
	return append([]string(nil), c.codingKnowledgeRecallIDs...)
}

// takeCodingKnowledgeRecallIDs consumes the current turn's evidence. The
// delegated runtime task is the only verified outcome, so consuming on record
// prevents a later delegation from double-counting the same search result.
func (c *LoopContext) takeCodingKnowledgeRecallIDs() []string {
	if c == nil {
		return nil
	}
	return c.takeCodingKnowledgeRecallIDsForGeneration(c.SemanticTurnGeneration())
}

// takeCodingKnowledgeRecallIDsForGeneration consumes evidence only when the
// delegation still belongs to the generation that started it. A result that
// arrives after the turn was replaced must not touch the new turn's IDs.
func (c *LoopContext) takeCodingKnowledgeRecallIDsForGeneration(generation uint64) []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.semanticTurnGeneration {
		return nil
	}
	if c.codingKnowledgeRecallGeneration != c.semanticTurnGeneration {
		c.codingKnowledgeRecallGeneration = c.semanticTurnGeneration
		c.codingKnowledgeRecallIDs = nil
		return nil
	}
	ids := append([]string(nil), c.codingKnowledgeRecallIDs...)
	c.codingKnowledgeRecallIDs = nil
	return ids
}

// RegisterSemanticTurnFence associates durable authority cleanup with exactly
// one inbound generation. If the request was already replaced while a surface
// was being planned/published, the fence runs immediately and registration
// fails; the caller must fail the stale surface closed rather than returning
// definitions for it.
func (c *LoopContext) RegisterSemanticTurnFence(generation uint64, fence func()) (func(), bool) {
	if c == nil || fence == nil {
		return func() {}, c != nil
	}
	c.mu.Lock()
	if c.semanticTurnGeneration != generation {
		c.mu.Unlock()
		fence()
		return func() {}, false
	}
	c.nextSemanticTurnFenceID++
	id := c.nextSemanticTurnFenceID
	if c.semanticTurnFences == nil {
		c.semanticTurnFences = make(map[uint64]func())
	}
	c.semanticTurnFences[id] = fence
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.semanticTurnFences, id)
		c.mu.Unlock()
	}, true
}

// isCancelledLocked reports cancellation while c.mu is held. Cancel closes
// CancelC under the same mutex, making cancellation and steer acceptance one
// atomic decision instead of a check-then-enqueue race.
func (c *LoopContext) isCancelledLocked() bool {
	select {
	case <-c.CancelC:
		return true
	default:
		return false
	}
}

// isDoneLocked reports loop exit while c.mu is held. A loop that returned
// normally or failed is neither cancelled nor necessarily sealed, yet it has
// no consumer left: accepting steering into it would strand the injection.
func (c *LoopContext) isDoneLocked() bool {
	if c.DoneC == nil {
		return false
	}
	select {
	case <-c.DoneC:
		return true
	default:
		return false
	}
}

// IsCancelled returns true if the loop has been cancelled.
func (c *LoopContext) IsCancelled() bool {
	if c == nil || c.CancelC == nil {
		return false
	}
	select {
	case <-c.CancelC:
		return true
	default:
		return false
	}
}

// IsDone reports whether runAgentLoop has exited. A normally finished or failed
// loop is not cancelled, but its recovery marker is no longer owned by live work.
func (c *LoopContext) IsDone() bool {
	if c == nil || c.DoneC == nil {
		return false
	}
	select {
	case <-c.DoneC:
		return true
	default:
		return false
	}
}

// Context returns a context.Context that is cancelled when CancelC is closed.
// This allows passing cancellation into HTTP requests and other context-aware APIs.
// The returned cancel func MUST be called when the context is no longer needed
// to avoid goroutine leaks.
// SetExtraEnv stores a defensive copy of task-scoped environment variables on
// the loop so all contexts derived from c.Context() carry them into tool runs.
func (c *LoopContext) SetExtraEnv(env map[string]string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(env) == 0 {
		c.extraEnv = nil
		return
	}
	cloned := make(map[string]string, len(env))
	for k, v := range env {
		cloned[k] = v
	}
	c.extraEnv = cloned
}

func (c *LoopContext) getExtraEnv() map[string]string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.extraEnv) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(c.extraEnv))
	for k, v := range c.extraEnv {
		cloned[k] = v
	}
	return cloned
}

func (c *LoopContext) Context() (context.Context, context.CancelFunc) {
	base := withCodingExtraEnv(context.Background(), c.getExtraEnv())
	ctx, cancel := context.WithCancel(base)
	if c == nil || c.CancelC == nil {
		return ctx, cancel
	}
	select {
	case <-c.CancelC:
		cancel()
		return ctx, cancel
	default:
	}
	cancelCh := c.CancelC
	go func() {
		select {
		case <-cancelCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func (c *LoopContext) rememberDiscoveredConditionalTool(name string) bool {
	name = strings.TrimSpace(name)
	if c == nil || name == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.discoveredConditionalTools == nil {
		c.discoveredConditionalTools = make(map[string]bool)
	}
	c.discoveredConditionalTools[name] = true
	return true
}

func (c *LoopContext) rememberDiscoveredMCPBind(serverID, toolName string) bool {
	serverID = strings.TrimSpace(serverID)
	toolName = strings.TrimSpace(toolName)
	if c == nil || serverID == "" || toolName == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.discoveredMCPBinds == nil {
		c.discoveredMCPBinds = make(map[string]discoveredMCPBind)
	}
	c.discoveredMCPBinds[discoveredMCPBindKey(serverID, toolName)] = discoveredMCPBind{ServerID: serverID, ToolName: toolName}
	return true
}

func (c *LoopContext) clearDiscoveredMCPBinds() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.discoveredMCPBinds = nil
}

// forgetDiscoveredMCPBinds drops specific binds. The caller decides which
// keys share an address that is already published; this only mutates the map.
func (c *LoopContext) forgetDiscoveredMCPBinds(keys map[string]bool) {
	if c == nil || len(keys) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range keys {
		delete(c.discoveredMCPBinds, key)
	}
}

func (c *LoopContext) discoveredMCPBindList() []discoveredMCPBind {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.discoveredMCPBinds) == 0 {
		return nil
	}
	out := make([]discoveredMCPBind, 0, len(c.discoveredMCPBinds))
	for _, bind := range c.discoveredMCPBinds {
		out = append(out, bind)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ServerID != out[j].ServerID {
			return out[i].ServerID < out[j].ServerID
		}
		return out[i].ToolName < out[j].ToolName
	})
	return out
}

func (c *LoopContext) setExposedToolNames(names []string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.exposedToolNames = append([]string(nil), names...)
	if len(c.discoveredConditionalTools) == 0 {
		c.unlandedGrantNames = nil
		return
	}
	exposed := make(map[string]bool, len(c.exposedToolNames))
	for _, name := range c.exposedToolNames {
		exposed[name] = true
	}
	unlanded := make(map[string]bool)
	for name := range c.discoveredConditionalTools {
		if name != "" && !exposed[name] {
			unlanded[name] = true
		}
	}
	if len(unlanded) == 0 {
		unlanded = nil
	}
	c.unlandedGrantNames = unlanded
}

// surfaceGrantSnapshot is every input discover_tool's status report needs,
// read under one lock: reading the contract, recorded grants, rendered
// names, and the unlanded ledger through four accessors could interleave a
// publish between reads and print a torn status (e.g. a contract that says
// hold next to a ledger that already landed).
type surfaceGrantSnapshot struct {
	contract surfaceGrantContract
	recorded map[string]bool
	exposed  map[string]bool
	unlanded map[string]bool
}

func (c *LoopContext) surfaceGrantSnapshot() surfaceGrantSnapshot {
	snap := surfaceGrantSnapshot{}
	if c == nil {
		return snap
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	snap.contract = c.grantSurfaceContract
	if len(c.discoveredConditionalTools) > 0 {
		snap.recorded = make(map[string]bool, len(c.discoveredConditionalTools))
		for name := range c.discoveredConditionalTools {
			if name != "" {
				snap.recorded[name] = true
			}
		}
	}
	for _, name := range c.exposedToolNames {
		if name != "" {
			if snap.exposed == nil {
				snap.exposed = make(map[string]bool, len(c.exposedToolNames))
			}
			snap.exposed[name] = true
		}
	}
	if len(c.unlandedGrantNames) > 0 {
		snap.unlanded = make(map[string]bool, len(c.unlandedGrantNames))
		for name := range c.unlandedGrantNames {
			snap.unlanded[name] = true
		}
	}
	return snap
}

func (c *LoopContext) exposedToolNameSet() map[string]bool {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.exposedToolNames) == 0 {
		return nil
	}
	out := make(map[string]bool, len(c.exposedToolNames))
	for _, name := range c.exposedToolNames {
		if name != "" {
			out[name] = true
		}
	}
	return out
}

func (c *LoopContext) noteDiscoverToolCall() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.discoverToolCalls++
	return c.discoverToolCalls
}

func (c *LoopContext) discoveredConditionalToolNameSet() map[string]bool {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.discoveredConditionalTools) == 0 {
		return nil
	}
	out := make(map[string]bool, len(c.discoveredConditionalTools))
	for name := range c.discoveredConditionalTools {
		if name != "" {
			out[name] = true
		}
	}
	return out
}

// noteSkillPreferenceReleased discharges this turn's forced skill
// preference. Callers mirror processSkillPreferenceToolExecutions: a required
// market-search call, or a failed run_skill/get_skill_run/
// search_and_install_skill.
func (c *LoopContext) noteSkillPreferenceReleased() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.skillPreferenceReleased = true
	c.mu.Unlock()
}

func (c *LoopContext) skillPreferenceWasReleased() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.skillPreferenceReleased
}

func (c *LoopContext) noteSharedDiscoveryOverlay() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.sharedDiscoveryOverlay = true
	c.mu.Unlock()
}

func (c *LoopContext) sharedDiscoveryOverlayEnabled() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.sharedDiscoveryOverlay
}

func (c *LoopContext) noteSurfaceGrantContract(contract surfaceGrantContract) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.grantSurfaceContract = contract
	c.mu.Unlock()
}

func (c *LoopContext) discoveredConditionalToolNames() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.discoveredConditionalTools) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.discoveredConditionalTools))
	for name := range c.discoveredConditionalTools {
		if name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// Done marks the loop as finished. Must be called exactly once when
// runAgentLoop exits.
func (c *LoopContext) Done() {
	select {
	case <-c.DoneC:
	default:
		close(c.DoneC)
	}
}

// ---------------------------------------------------------------------------
// StatusEvent - background to chat loop events
// ---------------------------------------------------------------------------

// StatusEventType enumerates the kinds of events a background loop can emit.
type StatusEventType int

const (
	StatusEventSessionCompleted StatusEventType = iota
	StatusEventSessionFailed
	StatusEventApproachingLimit
	StatusEventStopped
	StatusEventProgress
)

// StatusEvent is pushed from a background loop (or SessionMonitor) to the
// chat loop to inform it about state changes.
type StatusEvent struct {
	Type      StatusEventType
	LoopID    string            // which background loop
	SessionID string            // related coding session (if any)
	Message   string            // human-readable description
	Remaining int               // remaining iterations (for ApproachingLimit)
	Extra     map[string]string // optional key-value metadata (e.g. screenshot)
}
