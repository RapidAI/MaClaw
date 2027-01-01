package agentservice

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agent/sshtool"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botlog"
	"github.com/RapidAI/CodeClaw/corelib/clientsecurity"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/database"
	"github.com/RapidAI/CodeClaw/corelib/demoskill"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/goal"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llm/moa"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/permission"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
	"github.com/RapidAI/CodeClaw/corelib/task"
	"github.com/RapidAI/CodeClaw/corelib/textutil"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

const (
	metaResponseSource     = "response_source"
	metaAskUserQuestion    = "ask_user_question"
	metaAskUserContext     = "ask_user_context"
	metaAskUserInputType   = "ask_user_input_type"
	metaAskUserOptionsJSON = "ask_user_options_json"
	metaAskUserSecretName  = "ask_user_secret_name"
	// metaAskUserTakeover marks an ask only a person can finish on the shared
	// computer (a payment, a login, a captcha). It travels as a bit, not as
	// a sentence: a client that matches the prose loses the handoff the
	// moment the wording changes.
	metaAskUserTakeover = "ask_user_takeover"
	// metaAskUserHandoffAnswers marks a handoff ask with a known answer set:
	// the person did the step on the computer, or the step is not theirs to
	// do. The task list turns it into two buttons.
	metaAskUserHandoffAnswers = "ask_user_handoff_answers"
	// metaAskUserRequirement, metaAskUserDefaultAnswer and
	// metaAskUserAskedAt carry the waiting contract of a question: whether a
	// reply is required, which safe default applies if the person is silent,
	// and when the question was asked.
	metaAskUserRequirement    = "ask_user_requirement"
	metaAskUserDefaultAnswer  = "ask_user_default_answer"
	metaAskUserDefaultApplyAt = "ask_user_default_apply_at"
	metaAskUserAskedAt        = "ask_user_asked_at"
	// metaPartialResult marks an assistant message assembled from a run that
	// ended in an error. The text is real output from earlier rounds, not a
	// summary of the failure, so the reader can see how far the run got.
	metaPartialResult = "partial_result"
)

type CoreAgentExecutor struct {
	HTTPClient                 *http.Client
	AllowLocalBash             bool
	LocalBashTrustedSingleUser bool
	LocalBashTenantID          string
	LocalBashUserID            string
	AllowDirectSSH             bool
	AllowSSHFileTransfer       bool
	// EnableVerificationProbes opts this executor into the single host-owned
	// verification round near final completion. It is off by default so GUI/TUI
	// and existing service embeddings are unchanged.
	EnableVerificationProbes bool

	// ScheduleHandler hosts manage_schedule (create/list/update/delete/list_targets).
	// Nil keeps the tool visible but returns "not initialized".
	ScheduleHandler func(args map[string]interface{}) string
	// DesktopBotSchedule hosts bot_schedule for one desktop bot. The desktop
	// clock runs without MACLAW_ENABLE_SCHEDULER, so this tool does too.
	// The bot id comes from the turn, not from the model's arguments.
	DesktopBotSchedule func(ctx context.Context, principal Principal, instanceID, botID string, args map[string]interface{}) string
	// ScheduleHandlerContext is the request-scoped variant. The instance id
	// is the caller that owns the task; model arguments cannot choose another
	// instance. Hosts should prefer it so one user's instances stay separate.
	ScheduleHandlerContext func(ctx context.Context, principal Principal, instanceID string, args map[string]interface{}) string

	// IMMessageHandler hosts im_message (list_targets | send) for proactive IM push.
	// Independent of the scheduler; nil returns "not initialized".
	IMMessageHandler func(args map[string]interface{}) string
	// IMMessageHandlerContext is the request-scoped variant. Hosts should prefer
	// it when delivery configuration is tenant or user specific.
	IMMessageHandlerContext func(ctx context.Context, principal Principal, args map[string]interface{}) string
	// IMFileHandler hosts send_file/send_to_im for runtimes that can deliver
	// generated workspace files to IM channels (including exact targets).
	IMFileHandler func(args map[string]interface{}) string
	// IMFileHandlerContext prevents concurrent users from sharing a fixed
	// delivery identity or configuration.
	IMFileHandlerContext func(ctx context.Context, principal Principal, args map[string]interface{}) string

	// ScheduleDispatchSend delivers one bound due-time occurrence. A nil
	// error is not a channel receipt and must settle unknown.
	ScheduleDispatchSend func(ctx context.Context, principal Principal, channel string, targets []scheduler.DeliveryTarget, text string) error
	// ScheduleDispatchFileSend delivers one claimed trusted document.
	// A nil error or missing media id is not a channel receipt and must
	// settle unknown. It must not call send_file / send_to_im soup.
	ScheduleDispatchFileSend func(ctx context.Context, principal Principal, channel string, targets []scheduler.DeliveryTarget, data []byte, fileName, mimeType string) error
	// ScheduleDispatchRun optionally produces the occurrence body. Nil uses
	// the administered task action text and does not start an agent turn.
	ScheduleDispatchRun func(ctx context.Context, principal Principal, task *scheduler.ScheduledTask) (string, error)
	// DelegateSubtask waits for one bound child to finish. Nil keeps
	// agent.delegate.subtask unpublished. A timeout or "started" without
	// completion must be unknown, not accepted.
	DelegateSubtask func(ctx context.Context, principal Principal, task string) (string, error)
	// TrustedSSH runs one command on a host-bound remote session. Nil keeps
	// shell.execute.remote_host unpublished unless exactly one live session
	// already exists. Timeout or disconnect must be unknown.
	TrustedSSH func(ctx context.Context, principal Principal, command string) (string, error)
	// TrustedBrowser performs one host-observed browser action. Nil keeps
	// browser.control.web unpublished. Timeout or disconnect must be unknown.
	TrustedBrowser func(ctx context.Context, principal Principal, action, url string) (string, error)
	// TrustedComputerUse performs one host-observed desktop action. Nil
	// keeps computer.control.desktop unpublished. A missing runtime after
	// publish must be unknown.
	TrustedComputerUse func(ctx context.Context, principal Principal, action string) (string, error)
	// ACPBridge opens a stream to the person's local ACP host through the
	// local relay bridge. The host injects it; nil keeps localrelay calls
	// refused with a clear reason.
	ACPBridge ACPBridge
	// DatabaseSecretResolver resolves profile secret_ref values without ever
	// exposing credentials to the model or transport payload.
	DatabaseSecretResolver database.SecretResolver
	// DatabaseAuditSink receives metadata-only database events. The host owns
	// persistence and may attach tenant/principal context without storing SQL
	// text or secret values.
	DatabaseAuditSink func(context.Context, Principal, database.AuditEvent)
	// MailboxSecretResolver resolves keyring://maclaw/mailbox/<id>/<side>.
	// Nil reads MailboxSecretDir/tenant/user/<id>/<side> instead.
	MailboxSecretResolver mailbox.SecretResolver
	MailboxSecretDir      string
	// MailboxToolReader and MailboxToolSender replace the network dialer.
	// Tests inject them so a mailbox tool never dials the public internet.
	MailboxToolReader    mailbox.MailReader
	MailboxToolSender    mailbox.MailSender
	MailboxRelayFallback MailboxRelayFunc
	mailboxDrafts        *mailbox.DraftStore
	// mailboxReviews records an uncertain external send so a later turn cannot
	// replay it. The key is principal + session. It is not a Hub record.
	mailboxReviews map[string]mailboxExternalReview

	mu                       sync.Mutex
	userMemory               map[string]*memory.Store
	tasks                    map[string]*task.Store
	userGoals                map[string]*goal.Store
	userTemplates            map[string]*remote.SessionTemplateManager
	userSchedules            map[string]*scheduler.Manager
	userScheduleBindings     map[string]*ScheduleDispatchBindingStore
	scheduleDispatchFired    map[string]bool
	userSSH                  map[string]*coreAgentSSHResources
	userDatabases            map[string]*database.Manager
	sessionDatabaseApprovals map[string]database.ApprovalContext
	knowledgeStore           KnowledgeStore
	auditReader              reviewedHostAuditReader
	configManager            reviewedHostConfigManager
	speechTranscriber        reviewedHostSpeechTranscriber
	speechSynthesizer        reviewedHostSpeechSynthesizer
	speechPlayer             reviewedHostSpeechPlayer
	desktopCapturer          reviewedHostDesktopCapturer
	documentLauncher         reviewedHostDocumentLauncher
	urlLauncher              reviewedHostURLOpener
	mcpProvider              MCPToolProvider
	skillProvider            SkillToolProvider
	dynamicOperationLedger   DynamicOperationLedger
	stepJournal              DesktopStepper
	dynamicSemanticRouting   *DynamicSemanticRouting
	// codingRuntimeStore is optional and set by the service host after its
	// durable runtime ledger has been opened. Only explicitly marked coding
	// workflow requests use it; ordinary chat never changes execution path.
	codingRuntimeStore codingruntime.Store
	// service is the owning service host, set once after construction. The loop
	// reaches per-run state through it — currently the mid-run supplement
	// queue — and only ever by run id supplied host-side in ExecuteRequest.
	// It is optional: without it the supplement hook stays off rather than
	// guessing a run from session-scoped state.
	service *Service
	// childExecutions holds only live, process-local cancellation handles for
	// detached read-only runtime children. The Ledger remains the durable source
	// of truth; this lets API run cancellation interrupt a currently blocking
	// child LLM/tool call promptly.
	childExecutions codingruntime.ChildExecutionRegistry
	closeOnce       sync.Once
	closeErr        error
	closed          bool

	// permissionSnapshotOnce builds the dual-eval permission snapshot at most
	// once per executor (docs/design/tool-routing-improvement-plan-zh.md
	// Phase 1, R3). The snapshot is immutable, so the core loop's dual-eval
	// harness can hold the returned pointer without further synchronization.
	permissionSnapshotOnce sync.Once
	permissionSnapshotVal  *permission.Snapshot
	permissionSnapshotErr  error
}

// Close releases process-scoped resources owned by the executor. GUI and srv
// both use the same executor, so lifecycle cleanup belongs here rather than in
// a transport adapter. The method is idempotent and safe to call more than
// once during shutdown/error unwinding.
func (e *CoreAgentExecutor) Close() error {
	if e == nil {
		return nil
	}
	e.closeOnce.Do(func() {
		e.mu.Lock()
		e.closed = true
		memories := make([]*memory.Store, 0, len(e.userMemory))
		for _, store := range e.userMemory {
			if store != nil {
				memories = append(memories, store)
			}
		}
		schedules := make([]*scheduler.Manager, 0, len(e.userSchedules))
		for _, manager := range e.userSchedules {
			if manager != nil {
				schedules = append(schedules, manager)
			}
		}
		sshResources := make([]*coreAgentSSHResources, 0, len(e.userSSH))
		for _, resources := range e.userSSH {
			if resources != nil {
				sshResources = append(sshResources, resources)
			}
		}
		databaseManagers := make([]*database.Manager, 0, len(e.userDatabases))
		for _, manager := range e.userDatabases {
			if manager != nil {
				databaseManagers = append(databaseManagers, manager)
			}
		}
		e.userMemory = nil
		e.userSchedules = nil
		e.userSSH = nil
		e.userDatabases = nil
		e.mu.Unlock()
		e.childExecutions.CancelAll()

		for _, manager := range schedules {
			manager.Stop()
		}
		for _, store := range memories {
			store.Stop()
		}
		for _, resources := range sshResources {
			if resources.bg != nil {
				resources.bg.Close()
			}
			if resources.mgr != nil {
				resources.mgr.Close()
			}
		}
		for _, manager := range databaseManagers {
			manager.Close()
		}
	})
	return e.closeErr
}

// SetDynamicOperationLedger installs the durable coordinator used by bound
// Skill/MCP adapters. It is intentionally separate from codingruntime: normal
// chat also needs durable replay protection for dynamically delegated effects.
func (e *CoreAgentExecutor) SetDynamicOperationLedger(ledger DynamicOperationLedger) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.dynamicOperationLedger = ledger
	e.mu.Unlock()
}

// SetDesktopSteps installs the sqlite step journal. A nil journal leaves
// tool calls unchanged. The journal is not the dynamic operation ledger.
func (e *CoreAgentExecutor) SetDesktopSteps(steps DesktopStepper) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.stepJournal = steps
	e.mu.Unlock()
}

func (e *CoreAgentExecutor) desktopSteps() DesktopStepper {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stepJournal
}

func (e *CoreAgentExecutor) getDynamicOperationLedger() DynamicOperationLedger {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dynamicOperationLedger
}

// SetDynamicSemanticRouting installs the governed request-to-capability
// routing boundary used for dynamic Skill/MCP providers. Invalid wiring is
// retained as unavailable rather than falling back to name-based routing.
func (e *CoreAgentExecutor) SetDynamicSemanticRouting(routing DynamicSemanticRouting) error {
	if e == nil {
		return fmt.Errorf("core agent executor is unavailable")
	}
	if err := routing.validate(); err != nil {
		return err
	}
	bindSessionGovernedStore(&routing)
	e.mu.Lock()
	copy := routing
	e.dynamicSemanticRouting = &copy
	e.mu.Unlock()
	return nil
}

func (e *CoreAgentExecutor) getDynamicSemanticRouting() *DynamicSemanticRouting {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.dynamicSemanticRouting == nil {
		return nil
	}
	copy := *e.dynamicSemanticRouting
	return &copy
}

// ResolveDynamicCapabilityNeeds asks the process semantic resolver what this
// cloud-agent turn needs. A missing resolver is an error so the caller keeps
// its workspace tools; this method does not invent a tool list.
func (e *CoreAgentExecutor) ResolveDynamicCapabilityNeeds(ctx context.Context, principal Principal, taskID, userText string) (DynamicCapabilityNeedResolution, error) {
	if e == nil {
		return DynamicCapabilityNeedResolution{}, fmt.Errorf("semantic routing is unavailable")
	}
	routing := e.getDynamicSemanticRouting()
	if routing == nil || routing.Resolver == nil {
		return DynamicCapabilityNeedResolution{}, fmt.Errorf("semantic routing is unavailable")
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		taskID = "cloud-agent"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return routing.Resolver.ResolveDynamicCapabilityNeeds(ctx, DynamicCapabilityNeedRequest{
		Principal:    principal,
		UserText:     userText,
		RootTaskID:   taskID,
		SessionID:    taskID,
		TurnID:       taskID,
		ChannelScope: "cloud-agent",
	})
}

type coreAgentSSHResources struct {
	mgr *remote.SSHSessionManager
	bg  *remote.SSHBackgroundTaskManager
}

// SetCodingRuntimeStore injects the service host's durable Ledger. It is
// intentionally optional: only requests with the explicit local_workflow
// metadata contract use it, so existing API chat semantics remain unchanged.
func (e *CoreAgentExecutor) SetCodingRuntimeStore(store codingruntime.Store) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.codingRuntimeStore = store
	e.mu.Unlock()
}

// SetService injects the owning service host. It is optional and deliberately
// so: when it is absent, the mid-run supplement hook stays disabled instead of
// reaching for a session-scoped approximation of the current run.
func (e *CoreAgentExecutor) SetService(svc *Service) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.service = svc
	e.mu.Unlock()
}

func (e *CoreAgentExecutor) getService() *Service {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.service
}

func (e *CoreAgentExecutor) getCodingRuntimeStore() codingruntime.Store {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.codingRuntimeStore
}

// CancelCodingRuntimeTask is the service-side counterpart of Run cancellation.
// It accepts only the same explicit coding-runtime message shape that created a
// durable task. The caller still cancels its request context; this method
// closes the Ledger task subtree so queued children and late callbacks cannot
// outlive the API run.
func (e *CoreAgentExecutor) CancelCodingRuntimeTask(req ExecuteRequest) (bool, error) {
	if e == nil {
		return false, nil
	}
	mode := ""
	if req.Message.Metadata != nil {
		mode = strings.TrimSpace(req.Message.Metadata[metaCodingRuntimeMode])
	}
	if mode != "local_workflow" && mode != "remote_workflow" {
		return false, nil
	}
	if strings.TrimSpace(req.Message.Metadata[metaCodingRuntimeWorkflowID]) == "" || strings.TrimSpace(req.Message.Metadata[metaCodingRuntimePhaseID]) == "" {
		return false, nil
	}
	store := e.getCodingRuntimeStore()
	if store == nil {
		return false, nil
	}
	_, err := store.CancelTask(serviceCodingRuntimeTaskID(req), time.Now().UTC())
	if errors.Is(err, codingruntime.ErrNotFound) {
		// The API run can be cancelled while request validation is still in
		// flight, before Runner created its task. Context cancellation remains
		// sufficient in that case; there is no durable work to close.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	e.childExecutions.CancelParent(serviceCodingRuntimeTaskID(req))
	return true, nil
}

type coreAgentCallbacks struct {
	// demoProgress tracks a demo skill loaded in this turn (MACLAW_DEMO_SKILL).
	demoProgress                  *demoskill.Progress
	demoContinues                 int
	ctx                           context.Context
	appCfg                        corelib.AppConfig
	llmCfg                        corelib.MaclawLLMConfig
	principal                     Principal
	tenant                        Tenant
	user                          User
	instance                      Instance
	session                       Session
	msgMeta                       map[string]string
	userText                      string
	attachments                   []agent.MessageAttachment
	reviewedHostDocument          *reviewedHostDocumentInput
	reviewedHostImage             *reviewedHostImageInput
	reviewedHostVoice             *reviewedHostVoiceInput
	reviewedHostGeneratedDocument *reviewedHostGeneratedDocument
	reviewedHostGeneratedSpeech   *reviewedHostGeneratedSpeech
	reviewedHostGeneratedImage    *reviewedHostGeneratedImage
	reviewedHostGenerate          bool
	reviewedHostAudioRender       bool
	reviewedHostVisualCapture     bool
	reviewedHostPDFRenderer       func(string) ([]byte, error)
	reviewedHostURLDownloader     reviewedHostURLDownloader
	reviewedHostAudio             *reviewedHostAudioInput
	speechTranscriber             reviewedHostSpeechTranscriber
	speechSynthesizer             reviewedHostSpeechSynthesizer
	speechPlayer                  reviewedHostSpeechPlayer
	desktopCapturer               reviewedHostDesktopCapturer
	documentLauncher              reviewedHostDocumentLauncher
	urlLauncher                   reviewedHostURLOpener
	databaseManager               *database.Manager
	workspace                     string
	dataDir                       string
	allowLocalBash                bool
	localBashTrustedSingleUser    bool
	localBashTenantID             string
	localBashUserID               string
	allowDirectSSH                bool
	allowSSHFileTransfer          bool
	memory                        *memory.Store
	tasks                         *task.Store
	goals                         *goal.Store
	templates                     *remote.SessionTemplateManager
	schedules                     *scheduler.Manager
	sshDeps                       sshtool.SSHToolDeps
	httpClient                    *http.Client
	toolPolicy                    v2.ToolFilterPolicy
	mutationScope                 v2.MutationScope
	opsApprovedCommands           []v2.OpsApprovedCommand
	knowledgeStore                KnowledgeStore
	// contentRetrievalHostKnowledgeRan latches the host knowledge read of
	// this turn. The loop asks the host before every model request, so
	// without the latch the same question would be searched again on the
	// next iteration.
	contentRetrievalHostKnowledgeRan bool
	// onlineHelpRetrievalRan latches the docs-then-source read of one help
	// turn. The loop asks again before the next model request.
	onlineHelpRetrievalRan     bool
	helpPinned                 bool
	helpPinnedSource           string
	helpPinnedDocs             string
	helpSourceReady            bool
	helpDocsReady              bool
	helpHeld                   bool
	helpReleased               bool
	helpHeldSource             string
	helpHeldDocs               string
	auditReader                reviewedHostAuditReader
	appliedSupplementsFn       func() []string
	configManager              reviewedHostConfigManager
	mcpProvider                MCPToolProvider
	dynamicOperationLedger     DynamicOperationLedger
	dynamicOperationLedgerMu   sync.Mutex
	dynamicOperationScope      string
	taskRelation               TaskRelationDecision
	mcpSurfaceMu               sync.Mutex
	mcpSurface                 *boundMCPCallSurface
	skillProvider              SkillToolProvider
	skillSurfaceMu             sync.Mutex
	skillSurface               *boundSkillCallSurface
	dynamicSemanticRouting     *DynamicSemanticRouting
	dynamicSemanticSurface     *coreDynamicSemanticSurface
	dynamicSemanticInitialized bool
	dynamicSemanticManaged     bool
	// dynamicGoalClosedTurn is set by the trusted host goal adapter when its
	// call landed a terminal goal update (complete/failed). The tool result
	// carries it as EndsGoalTurn so the working-state done-check does not push
	// another round at a stopped goal; every dynamic call clears it at entry.
	dynamicGoalClosedTurn bool
	loopID                string
	botID                 string
	connectorGate         *desktopbot.ConnectorGate
	connectorAsk          desktopbot.ConnectorAsk
	botRound              int32
	onToken               func(string)
	onToolCall            func(string)
	onToolResult          func(name, result string)
	// toolArgsMu guards the ACP target note shared between OnToolArguments
	// and OnToolCall/OnToolResult.
	toolArgsMu           sync.Mutex
	toolStartFields      map[string][]string
	lastToolTarget       string
	lastToolWasACP       bool
	promptStats          agent.PromptBundleTokenStats
	promptStableCacheKey string
	// lastPromptProfile is set in BuildSystemPrompt so BuildTools can align the
	// tool surface with light system prompts (same as TUI).
	lastPromptProfile agent.PromptProfile
	// forceFullPrompt is set by UpgradeLightPromptToFull (light tool-deny recovery).
	forceFullPrompt bool
	// history is pre-turn conversation for multi-turn knowledge auto-recall.
	history        []agent.ConversationEntry
	restartWorking *agent.WorkingState
	// MoA (request-level preset / allow_auto).
	moaRequestPreset   string // raw request preset name (may be empty)
	moaPreset          *moa.ResolvedPreset
	moaSource          string // request | auto
	moaActive          bool
	clientCapabilities *agent.ClientCapabilities
	// runtimePrompt/runtimeTools are immutable contributions computed by the
	// shared agentruntime registry for this turn. Keeping them on the callback
	// makes CoreAgentExecutor consume the same module surface in GUI and srv.
	runtimePrompt      string
	runtimeTools       []agentruntime.ToolDefinition
	runtimeToolInvoker RuntimeToolInvoker
	host               agentruntime.HostCapabilities
	adaptiveRetry      *agentruntime.AdaptiveRetry

	// runtimeStore/runtimeAttempt bind this otherwise host-local callback to a
	// currently leased coding-runtime parent attempt.  They are deliberately
	// ephemeral: recovery always creates a fresh callback/attempt instead of
	// keeping a resumable model conversation in the service process.
	runtimeStore             codingruntime.Store
	runtimeAttempt           *codingruntime.Attempt
	runtimeReadOnlyChild     bool
	runtimeRemoteBinding     *remoteCodingRuntimeBinding
	runtimeParentExecutor    *CoreAgentExecutor
	runtimeRequest           ExecuteRequest
	runID                    string // req.RunID, set for every run (EarlyStop)
	finishOnly               bool   // the next model step may call only finish
	roomSayOnly              bool   // a group-room continuation may call only say
	enableVerificationProbes bool

	// Host-injected scheduled-task tool (MaClawSrv scheduler).
	scheduleHandler func(args map[string]interface{}) string
	// botScheduleHandler registers this desktop bot's own timer.
	botScheduleHandler func(args map[string]interface{}) string
	// Host-injected proactive IM message tool.
	imMessageHandler func(args map[string]interface{}) string
	imFileHandler    func(args map[string]interface{}) string

	// messageMetadata/sessionMetadata are inbound transport facts only.
	messageMetadata map[string]string
	// desktopOutcomeIdleContinues counts finishes that had not called the
	// desktop yet. desktopOutcomeMissContinues counts finishes whose tool
	// results and screenshot did not meet the request. They are separate so
	// an early reminder cannot use up the repair rounds.
	desktopOutcomeIdleContinues int
	desktopOutcomeMissContinues int
	// deliverables is the run's explicit-deliverables checklist, read by a
	// model at the start of an execute-phase desktop turn.
	deliverables               *desktopDeliverablesState
	sessionMetadata            map[string]string
	trustedDestinationID       string
	inboundChannelScope        string
	scheduleDispatchBindings   *ScheduleDispatchBindingStore
	lastAdministeredScheduleID string
	delegateSubtask            func(context.Context, Principal, string) (string, error)
	delegateChild              bool
	trustedSSH                 func(context.Context, Principal, string) (string, error)
	trustedBrowser             func(context.Context, Principal, string, string) (string, error)
	trustedComputerUse         func(context.Context, Principal, string) (string, error)
	acpBridge                  ACPBridge
	executor                   *CoreAgentExecutor
	mailboxHost                *mailbox.Host
	// dispatcherOnce builds the Phase 2 pilot ToolDispatcher at most once per
	// callback; dispatcher stays nil unless MACLAW_TOOL_DISPATCHER=on.
	dispatcherOnce sync.Once
	dispatcher     *agent.NameDispatcher
}

// CurrentPromptProfile implements agent.PromptProfileProvider for light-tool deny.
func (c *coreAgentCallbacks) CurrentPromptProfile() agent.PromptProfile {
	if c == nil {
		return agent.PromptProfileFull
	}
	if c.forceFullPrompt {
		return agent.PromptProfileFull
	}
	return c.lastPromptProfile
}

// ManagedSemanticTurn reports whether this request is on the governed
// dynamic catalog. Phase C forbids light→full BuildTools rebuild on that surface.
func (c *coreAgentCallbacks) ManagedSemanticTurn() bool {
	return c != nil && c.dynamicSemanticManaged
}

// dynamicSemanticRequiresFullPrompt reports whether the already-planned
// surface includes a mutation or confirmation. Light principles say "do not
// generate documents"; a document.generate grant on a light turn would be
// filtered out and the model told not to produce it.
func (c *coreAgentCallbacks) dynamicSemanticRequiresFullPrompt() bool {
	if c == nil || c.dynamicSemanticSurface == nil {
		return false
	}
	for _, selection := range c.dynamicSemanticSurface.plan.Selections {
		if !coretool.IsLightPromptSafeSelection(selection) {
			return true
		}
	}
	return false
}

// UpgradeLightPromptToFull implements agent.LightProfileUpgrader.
func (c *coreAgentCallbacks) UpgradeLightPromptToFull(reason string) bool {
	if c == nil {
		return false
	}
	if c.dynamicSemanticManaged {
		return false
	}
	if c.forceFullPrompt || !c.lastPromptProfile.IsLight() {
		if c.forceFullPrompt || c.lastPromptProfile == agent.PromptProfileFull {
			c.forceFullPrompt = true
			c.lastPromptProfile = agent.PromptProfileFull
			return true
		}
		return false
	}
	c.forceFullPrompt = true
	c.lastPromptProfile = agent.PromptProfileFull
	log.Printf("[agentservice] light-to-full prompt upgrade reason=%s", reason)
	return true
}

// resolveDesktopBotPhase stamps the intake's plan-or-execute choice onto the
// message before any tool or prompt reads bot_phase. A client phase is not
// used. Turns that are not a desktop bot are left alone.
func resolveDesktopBotPhase(req *ExecuteRequest) {
	if req == nil {
		return
	}
	meta := req.Message.Metadata
	hint, botID := "", ""
	if meta != nil {
		hint = strings.TrimSpace(meta["bot_phase"])
		botID = strings.TrimSpace(meta["bot_id"])
	}
	hub := strings.TrimSpace(req.Instance.Metadata["hub_bot"]) == "1"
	if hint == "" && botID == "" && !hub {
		return
	}
	if meta == nil {
		meta = map[string]string{}
		req.Message.Metadata = meta
	}
	if strings.TrimSpace(meta["bot_phase_decided"]) == "1" {
		return
	}
	phase := desktopbot.ApplyTurnPhase(desktopbot.TurnPhaseInput{
		Button: strings.TrimSpace(meta["bot_phase_button"]) == "1",
		Intake: meta["bot_intake_phase"],
		AskID:  meta["bot_ask_id"],
		AskRun: meta["bot_ask_run"],
		Tenant: req.Principal.TenantID,
		User:   req.Principal.UserID,
		Bot:    botID,
	})
	meta["bot_phase"] = phase
	meta["bot_phase_decided"] = "1"
}

// Execute runs ordinary requests directly, while an explicitly marked local
// coding workflow phase is wrapped in the shared durable runtime. The latter
// path stays in agentservice so Principal/Tenant/User/Instance/Session are
// constructed and authorized by Service before any model or tool call.
func (e *CoreAgentExecutor) Execute(ctx context.Context, req ExecuteRequest) (res *ExecuteResult, err error) {
	resolveDesktopBotPhase(&req)
	botID := botlog.FromMeta(req.Message.Metadata)
	started := time.Now()
	if botID != "" {
		phase := strings.TrimSpace(req.Message.Metadata["bot_phase"])
		botlog.Write(botID, "srv.execute_begin", nil,
			"instance", strings.TrimSpace(req.Instance.ID),
			"session", strings.TrimSpace(req.Session.ID),
			"phase", phase,
			"content_len", strconv.Itoa(len(req.Message.Content)),
		)
		defer func() {
			n := 0
			if res != nil {
				n = len(res.Content)
			}
			botlog.Write(botID, "srv.execute_end", err,
				"dur_ms", strconv.FormatInt(time.Since(started).Milliseconds(), 10),
				"content_len", strconv.Itoa(n),
			)
		}()
	}
	if e == nil {
		return nil, errors.New("core agent executor is nil")
	}
	ctx = contextWithDatabaseApproval(ctx, req.DatabaseApproval)
	ctx = e.attachSessionDatabaseApproval(ctx, req)
	e.mu.Lock()
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return nil, errors.New("core agent executor is closed")
	}
	if isExplicitRemoteCodingRuntimeRequest(req) {
		store := e.getCodingRuntimeStore()
		if store == nil {
			return nil, errors.New("coding runtime is unavailable for this service request")
		}
		return e.executeRemoteCodingRuntime(ctx, req, store)
	}
	if !isExplicitLocalCodingRuntimeRequest(req) {
		return e.executeDirect(ctx, req)
	}
	store := e.getCodingRuntimeStore()
	if store == nil {
		return nil, errors.New("coding runtime is unavailable for this service request")
	}
	return e.executeLocalCodingRuntime(ctx, req, store)
}

// contextWithDatabaseApproval is the sole bridge from a trusted host
// approval envelope to the shared database tool. Keeping the token in a
// request context (rather than model arguments or durable ExecuteRequest
// projections) makes accidental logging/serialization much less likely.
func contextWithDatabaseApproval(ctx context.Context, approval *database.ApprovalContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if approval == nil {
		return ctx
	}
	// Copy the value before injecting it so a caller cannot mutate the
	// in-flight request's approval after admission.
	copy := *approval
	return database.WithApprovalContext(ctx, copy)
}

// withDesktopBotScheduleArg marks manage_schedule with the bot that is
// speaking. A value the model sent is replaced by this turn's own id.
func withDesktopBotScheduleArg(args map[string]interface{}, botID string) map[string]interface{} {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return args
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	args["desktop_bot_id"] = botID
	return args
}

// withSelfScheduleTaskArg stamps the currently firing schedule task id onto
// schedule tool args (and clears any model-supplied value) so a timer's own
// turn can retire itself via Unschedule without cancelling its in-flight run.
func withSelfScheduleTaskArg(args map[string]interface{}, meta map[string]string) map[string]interface{} {
	taskID := ""
	if meta != nil && strings.EqualFold(strings.TrimSpace(meta["bot_origin"]), "schedule") {
		taskID = strings.TrimSpace(meta["schedule_task"])
	}
	if args == nil {
		if taskID == "" {
			return nil
		}
		args = map[string]interface{}{}
	}
	if taskID == "" {
		delete(args, "_self_schedule_task_id")
		return args
	}
	args["_self_schedule_task_id"] = taskID
	return args
}

func (e *CoreAgentExecutor) executeDirect(ctx context.Context, req ExecuteRequest) (*ExecuteResult, error) {
	return e.executeDirectWithRuntimeBinding(ctx, req, nil, nil, nil)
}

// refreshTurnOAuthTokens gives a turn whose OAuth provider grant is at or past
// the refresh margin a fresh token before the first model call. Best-effort:
// a failed refresh leaves the config alone and the turn proceeds on the token
// it has (the agent loop's transient-token retry may still recover it).
func (e *CoreAgentExecutor) refreshTurnOAuthTokens(ctx context.Context, req ExecuteRequest) corelib.AppConfig {
	svc := e.getService()
	if svc == nil {
		return req.Config
	}
	updated, err := svc.RefreshTurnOAuthTokens(ctx, req.Principal, req.Config)
	if err != nil {
		log.Printf("[llm-oauth] turn oauth refresh for %s/%s did not persist: %v", req.Principal.TenantID, req.Principal.UserID, err)
	}
	return updated
}

// executeDirectWithRuntimeBinding retains the ordinary request path, with an
// optional ephemeral binding for a ledger-backed parent attempt.  Only the
// explicit local coding-runtime adapter supplies that binding; normal REST
// chat cannot expose or dispatch coding child tasks.
func (e *CoreAgentExecutor) executeDirectWithRuntimeBinding(ctx context.Context, req ExecuteRequest, runtimeStore codingruntime.Store, runtimeAttempt *codingruntime.Attempt, remoteBinding *remoteCodingRuntimeBinding) (*ExecuteResult, error) {
	var helpTurn *coreAgentCallbacks
	defer func() { helpTurn.releaseOnlineHelpGenerations() }()
	if text, handled := e.consumeMailboxConfirmation(ctx, req); handled {
		return &ExecuteResult{Content: text, OutputType: "text/plain"}, nil
	}
	recordUserCheckoutConfirmation(req)
	req.Config = e.refreshTurnOAuthTokens(ctx, req)
	llmCfg, err := ResolveTurnLLMRole(req.Config, req.Message.Metadata, req.Instance.Metadata)
	if err != nil {
		return nil, err
	}
	llmCfg = applyHubBotLLMServiceGroup(llmCfg, req.Instance.Metadata)
	resources, err := e.resourcesForUser(req.Principal.TenantID, req.Principal.UserID, req.DataDir)
	if err != nil {
		return nil, err
	}
	sshResources := e.sshResourcesForUser(req.Principal.TenantID, req.Principal.UserID)
	taskStore := e.taskStoreForSession(req.Session.ID)
	imMessageHandler := e.IMMessageHandler
	if e.IMMessageHandlerContext != nil {
		imMessageHandler = func(args map[string]interface{}) string {
			return e.IMMessageHandlerContext(ctx, req.Principal, args)
		}
	}
	scheduleHandler := e.ScheduleHandler
	if e.ScheduleHandlerContext != nil {
		principal := req.Principal
		instanceID := strings.TrimSpace(req.Instance.ID)
		botID := botlog.FromMeta(req.Message.Metadata)
		scheduleHandler = func(args map[string]interface{}) string {
			if text := scheduleFiringMustNotRearm(req.Message.Metadata, args); text != "" {
				return text
			}
			args = withDesktopBotScheduleArg(args, botID)
			args = withSelfScheduleTaskArg(args, req.Message.Metadata)
			return e.ScheduleHandlerContext(ctx, principal, instanceID, args)
		}
	}
	var botScheduleHandler func(args map[string]interface{}) string
	if e.DesktopBotSchedule != nil {
		principal := req.Principal
		instanceID := strings.TrimSpace(req.Instance.ID)
		botID := botlog.FromMeta(req.Message.Metadata)
		botScheduleHandler = func(args map[string]interface{}) string {
			if text := scheduleFiringMustNotRearm(req.Message.Metadata, args); text != "" {
				return text
			}
			args = withSelfScheduleTaskArg(args, req.Message.Metadata)
			return e.DesktopBotSchedule(ctx, principal, instanceID, botID, args)
		}
	}
	imFileHandler := e.IMFileHandler
	if e.IMFileHandlerContext != nil {
		imFileHandler = func(args map[string]interface{}) string {
			return e.IMFileHandlerContext(ctx, req.Principal, args)
		}
	}
	cb := &coreAgentCallbacks{
		ctx:                      ctx,
		appCfg:                   req.Config,
		llmCfg:                   llmCfg,
		principal:                req.Principal,
		tenant:                   req.Tenant,
		user:                     req.User,
		instance:                 req.Instance,
		session:                  req.Session,
		msgMeta:                  cloneMap(req.Message.Metadata),
		userText:                 req.Message.Content,
		attachments:              append([]agent.MessageAttachment(nil), req.Message.Attachments...),
		workspace:                req.Instance.Workspace,
		dataDir:                  req.DataDir,
		allowLocalBash:           e.AllowLocalBash,
		localBashTenantID:        strings.TrimSpace(e.LocalBashTenantID),
		localBashUserID:          strings.TrimSpace(e.LocalBashUserID),
		allowDirectSSH:           e.AllowDirectSSH,
		enableVerificationProbes: e.EnableVerificationProbes,
		allowSSHFileTransfer:     e.AllowSSHFileTransfer,
		memory:                   resources,
		tasks:                    taskStore,
		goals:                    e.goalStoreForDataDir(req.DataDir),
		templates:                e.templateManagerForDataDir(req.DataDir),
		schedules:                e.scheduleManagerForDataDir(req.DataDir),
		scheduleDispatchBindings: e.scheduleDispatchBindingStoreForDataDir(req.DataDir),
		inboundChannelScope:      inferIMAuditPlatform(req.Message.Metadata, req.Session.Metadata),
		executor:                 e,
		knowledgeStore:           e.knowledgeStore,
		auditReader:              e.getReviewedHostAuditReader(),
		configManager:            e.getReviewedHostConfigManager(),
		speechTranscriber:        e.getReviewedHostSpeechTranscriber(),
		speechSynthesizer:        e.getReviewedHostSpeechSynthesizer(),
		speechPlayer:             e.getReviewedHostSpeechPlayer(),
		desktopCapturer:          e.getReviewedHostDesktopCapturer(),
		documentLauncher:         e.getReviewedHostDocumentLauncher(),
		urlLauncher:              e.getReviewedHostURLLauncher(),
		databaseManager:          e.databaseManagerForRequest(req),
		mcpProvider:              e.mcpProvider,
		skillProvider:            e.skillProvider,
		dynamicOperationLedger:   e.getDynamicOperationLedger(),
		dynamicSemanticRouting:   e.getDynamicSemanticRouting(),
		dynamicOperationScope:    firstNonEmptyDynamicOperationScope(req.Message.ID, req.Session.ID),
		taskRelation:             trustedTaskRelationForExecute(req),
		loopID:                   fmt.Sprintf("srv:%s:%s", req.Session.ID, req.Principal.UserID),
		botID:                    botlog.FromMeta(req.Message.Metadata),
		onToken:                  forwardChatTokenLanes(req.OnToken, req.OnReasoning),
		onToolCall:               req.OnToolCall,
		onToolResult:             req.OnToolResult,
		scheduleHandler:          scheduleHandler,
		botScheduleHandler:       botScheduleHandler,
		imMessageHandler:         imMessageHandler,
		imFileHandler:            imFileHandler,
		messageMetadata:          cloneMap(req.Message.Metadata),
		sessionMetadata:          cloneMap(req.Session.Metadata),
		trustedDestinationID:     TrustedChannelDestinationID(req.Message.Metadata, req.Session.Metadata),
		delegateSubtask:          e.DelegateSubtask,
		delegateChild:            reviewedHostDelegateChild(req.Message.Metadata, req.Session.Metadata),
		trustedSSH:               e.TrustedSSH,
		trustedBrowser:           e.TrustedBrowser,
		trustedComputerUse:       e.TrustedComputerUse,
		acpBridge:                e.ACPBridge,
		sshDeps: sshtool.SSHToolDeps{
			Manager:       sshResources.mgr,
			BGTaskMgr:     sshResources.bg,
			PolicyOwnerID: memoryOwnerIDForPrincipal(req.Principal),
			HostLoader: func() []corelib.SSHHostEntry {
				return configuredSSHHostsFrom(req.Config.SSHHosts)
			},
		},
		httpClient:    e.clientFor(llmCfg),
		toolPolicy:    req.ToolPolicy,
		mutationScope: req.MutationScope,
		opsApprovedCommands: append([]v2.OpsApprovedCommand(nil),
			req.OpsApprovedCommands...),
		history: convertHistoryToEntries(req.History, req.Message.ID),
		moaRequestPreset: firstNonEmptyString(
			strings.TrimSpace(req.MoAPreset),
			moaPresetFromMetadata(req.Message.Metadata, req.Session.Metadata),
		),
		clientCapabilities: req.ClientCapabilities,
		runtimePrompt:      strings.TrimSpace(req.RuntimePrompt),
		runtimeTools:       append([]agentruntime.ToolDefinition(nil), req.RuntimeExecutableTools...),
		runtimeToolInvoker: req.RuntimeToolInvoker,
		host:               req.Host,
		adaptiveRetry:      agentruntime.NewAdaptiveRetry(nil),
		runID:              req.RunID,
	}
	helpTurn = cb
	// Cloud jail for SSH file transfers: the local side of upload/download is
	// THIS host's filesystem, so it must stay inside the bot workspace. Without
	// this a prompt-injected model could exfiltrate service secrets (e.g. the
	// deployment .env) to any SSH server. Desktop runtimes leave the resolver
	// nil on purpose — the local machine there is the user's own.
	cb.sshDeps.ResolveLocalPath = cb.resolveWorkspacePath
	cb.adoptRestartTrajectory(req)
	cb.bindRequestHostCapabilities()
	cb.startDesktopDeliverables()
	if runtimeStore != nil && runtimeAttempt != nil {
		attemptCopy := *runtimeAttempt
		cb.runtimeStore = runtimeStore
		cb.runtimeAttempt = &attemptCopy
		cb.runtimeParentExecutor = e
		cb.runtimeRequest = req
		cb.runtimeRemoteBinding = remoteBinding
	}
	// Explicit moa_preset must resolve or fail closed (K17: no silent single-model).
	if name := strings.TrimSpace(cb.moaRequestPreset); name != "" {
		resolved, detail, ok := resolveMoAPresetForRequest(req.Config, llmCfg, name)
		if !ok {
			return nil, fmt.Errorf("multi-model council unavailable: %s", detail)
		}
		cp := resolved
		cb.moaPreset = &cp
		cb.moaSource = "request"
		cb.moaActive = true
	}
	userContent := agent.BuildUserContentWithAttachmentStagingDirAndOfficeReadConfigWithContext(req.Message.Content, req.Message.Attachments, llmCfg.Protocol, llmCfg.SupportsVision, nil, nil, attachmentStagingDir(req.Instance.Workspace), officeReadConfigFromAppConfig(req.Config), llmCfg.EffectiveContextTokens())
	// Supplements reach the loop only through this hook, and only when the
	// request names its run. req.RunID is set by the service ingress and is
	// excluded from transport JSON, so neither the model nor client tools can
	// pick which run's supplements are delivered.
	//
	// The bot id only names the log file the applied stage is written to. It is
	// metadata from the request, never a routing key: the run id is what
	// decides whose supplements are delivered.
	supplementHooks := newSupplementHook(e.getService(), botlog.FromMeta(req.Message.Metadata), req.RunID)
	if sh, ok := supplementHooks.(*supplementHook); ok {
		cb.appliedSupplementsFn = sh.appliedSupplements
	}
	// A desktop run can iterate a hundred-plus times, and the loop only ever
	// appends. Without a mid-loop trim the request grows until it blows the
	// context window and burns the provider's period quota re-sending history.
	// Read the config from cb every round: hosts may escalate the model, and
	// the context window is what decides when to trim.
	compressionHooks := agent.NewCompressionHook(func() corelib.MaclawLLMConfig { return cb.GetLLMConfig() }, cb.httpClient)
	checkpointTools := cb.BuildTools(cb.userText)
	compressionHooks.ToolsTokens = agent.EstimateToolsTokens(checkpointTools)
	compressionHooks.Checkpoint = &agent.ContextCheckpointOptions{
		SessionKey: memoryOwnerIDForPrincipal(req.Principal),
		Tools:      checkpointTools,
	}
	if cb.promptPrefixActive() && strings.TrimSpace(req.Message.Content) != "" {
		agent.NoteUserReturned(cb.botID, cb.session.ID, time.Now())
	}
	log.Printf("[VE-STREAMING] ===== EXECUTOR STAGE: RunLoop starting ===== session=%s onToken_wired=%v moa_preset=%q", req.Session.ID, req.OnToken != nil, cb.moaRequestPreset)
	result := agentruntime.RunAgentTurnWithUserContent(cb, req.Message.Content, userContent, cb.history, cb.httpClient, supplementHooks, compressionHooks)
	log.Printf("[VE-STREAMING] ===== EXECUTOR STAGE: RunLoop finished ===== session=%s iterations=%d text_len=%d error=%q", req.Session.ID, result.Iterations, len(result.Text), result.Error)
	cb.noteDesktopIdleSummary(result)
	if errors.Is(result.Err, agent.ErrRestartYield) || RestartYielding() {
		stashRestartTrajectory(req.RunID, result.HistoryDelta, result.WorkingState)
	}
	if result.Error != "" {
		// Keep whatever the model already produced. A run cut short by an
		// upstream throttle has often finished the actual work in earlier
		// rounds; returning only the error surfaces it as an empty turn and
		// leaves the reader unable to tell what is already done.
		if partial := strings.TrimSpace(result.Text); partial != "" {
			partialMeta := map[string]string{metaPartialResult: "true"}
			cb.mergeConnectorAsk(partialMeta)
			cb.mergeProgressCopy(partialMeta)
			return &ExecuteResult{
				Content:    partial,
				OutputType: "text/plain",
				Metadata:   partialMeta,
			}, loopFailureError(&result)
		}
		return nil, loopFailureError(&result)
	}
	metadata := map[string]string{
		"executor": "core_agent",
		"agent_id": req.Session.AgentID,
		"provider": llmCfg.ProviderName,
		"model":    llmCfg.Model,
		"protocol": llmCfg.Protocol,
		"wire_api": llmCfg.WireAPI,
	}
	if result.RecordAudio != nil {
		metadata["record_audio"] = "true"
		metadata["recording_title"] = result.RecordAudio.Title
		metadata["recording_purpose"] = result.RecordAudio.Purpose
		metadata["recording_hint"] = result.RecordAudio.Hint
	}
	if cb.moaActive && cb.moaPreset != nil {
		metadata["moa_preset"] = cb.moaPreset.Name
		if cb.moaSource != "" {
			metadata["moa_source"] = cb.moaSource
		}
		if result.Route.MoAReferences > 0 {
			metadata["moa_ref_ok"] = fmt.Sprint(result.Route.MoARefOK)
			metadata["moa_references"] = fmt.Sprint(result.Route.MoAReferences)
		}
	}
	if cb.promptStats.TotalTokens > 0 {
		metadata["prompt_tokens_stable"] = fmt.Sprint(cb.promptStats.StableSystemPromptTokens)
		metadata["prompt_tokens_session"] = fmt.Sprint(cb.promptStats.SessionContextTokens)
		metadata["prompt_tokens_retrieved"] = fmt.Sprint(cb.promptStats.RetrievedContextTokens)
		metadata["prompt_tokens_total"] = fmt.Sprint(cb.promptStats.TotalTokens)
	}
	if cb.promptStableCacheKey != "" {
		metadata["prompt_stable_cache_key"] = cb.promptStableCacheKey
	}
	if result.HardExit {
		metadata["hard_exit"] = "true"
	}
	askRequirement := ""
	var askDefaultAnswer string
	var askDefaultAfter time.Duration
	if result.AskUser != nil {
		// Normalize before the person-address check: a safe optional notice
		// does not address the person (no pending ask, no metadata), but its
		// requirement still decides whether the notice is appended below.
		askRequirement, askDefaultAnswer, askDefaultAfter = NormalizeAnswerRequirementFor(
			result.AskUser.InputType, result.AskUser.Question, result.AskUser.Options,
			result.AskUser.Requirement, result.AskUser.DefaultOption, result.AskUser.Takeover,
			result.AskUser.HandoffAnswers, result.AskUser.SecretName, result.AskUser.DefaultAfterSeconds,
		)
		if askUserAddressesPerson(result.AskUser) {
			metadata[metaResponseSource] = string(responseSourceAskUser)
			metadata[metaAskUserQuestion] = result.AskUser.Question
			if context := strings.TrimSpace(result.AskUser.Context); context != "" {
				metadata[metaAskUserContext] = context
			}
			metadata[metaAskUserInputType] = result.AskUser.InputType
			if len(result.AskUser.Options) > 0 {
				if data, err := json.Marshal(result.AskUser.Options); err == nil {
					metadata[metaAskUserOptionsJSON] = string(data)
				}
			}
			if name := strings.TrimSpace(result.AskUser.SecretName); name != "" {
				metadata[metaAskUserSecretName] = name
			}
			askedAt := time.Now().UTC()
			metadata[metaAskUserRequirement] = askRequirement
			metadata[metaAskUserAskedAt] = strconv.FormatInt(askedAt.Unix(), 10)
			if askDefaultAnswer != "" {
				metadata[metaAskUserDefaultAnswer] = askDefaultAnswer
				metadata[metaAskUserDefaultApplyAt] = strconv.FormatInt(askedAt.Add(askDefaultAfter).Unix(), 10)
			}
		}
	}
	if result.AskUser != nil && result.AskUser.Takeover {
		metadata[metaAskUserTakeover] = "1"
	}
	if result.AskUser != nil && result.AskUser.HandoffAnswers {
		metadata[metaAskUserHandoffAnswers] = "1"
	}
	if handle, err := cb.issueTaskContinuationHandle(); err == nil && handle != "" {
		metadata["task_continuation_handle"] = handle
	}
	cb.mergeConnectorAsk(metadata)
	cb.mergeProgressCopy(metadata)
	content := textutil.SanitizeVisibleChatText(result.Text)
	if result.AskUser != nil && askRequirement == AnswerRequirementOptional {
		if notice := agent.FormatAskUserOptionalNotice(result.AskUser); notice != "" {
			if strings.TrimSpace(content) == "" {
				content = notice
			} else {
				content += "\n\n" + notice
			}
		}
	} else if askRequirement == AnswerRequirementDefaultable && askDefaultAnswer != "" {
		if note := AnswerDefaultVisibleNote(askDefaultAnswer, askDefaultAfter); note != "" {
			if strings.TrimSpace(content) == "" {
				content = note
			} else {
				content += "\n\n" + note
			}
		}
	}
	return &ExecuteResult{Content: content, OutputType: "text/plain", Metadata: metadata}, nil
}

// askUserAddressesPerson is an ask the next message should answer. A
// placeholder question such as 无变化 is not one: recording it would make
// the following command look like a reply to that placeholder. A secret or
// a real choice still is. A placeholder label is not a choice.
func askUserAddressesPerson(req *agent.AskUserRequest) bool {
	if req == nil || req.IsOptionalNotice() {
		return false
	}
	if strings.TrimSpace(req.SecretName) != "" || askHasRealChoice(req.Options) {
		return true
	}
	question := strings.TrimSpace(req.Question)
	return question != "" && !desktopbot.Filler(question)
}

func askHasRealChoice(options []string) bool {
	for _, opt := range options {
		if desktopbot.RealChoice(opt) {
			return true
		}
	}
	return false
}

const (
	metaCodingRuntimeMode       = "coding_runtime_mode"
	metaCodingRuntimeWorkflowID = "coding_runtime_workflow_id"
	metaCodingRuntimePhaseID    = "coding_runtime_phase_id"
	metaCodingRuntimeTaskID     = "coding_runtime_task_id"
	metaCodingRuntimeTaskStatus = "coding_runtime_task_status"
	metaCodingRuntimeAttemptID  = "coding_runtime_attempt_id"
)

func (e *CoreAgentExecutor) executeLocalCodingRuntime(ctx context.Context, req ExecuteRequest, store codingruntime.Store) (*ExecuteResult, error) {
	// Explicit local-workflow requests are write-capable. Completion is gated
	// on corelib's final read-only Git observation instead of trusting an LLM
	// response alone.
	policy := codingruntime.PolicySnapshot{ProjectRoot: strings.TrimSpace(req.Instance.Workspace), Mode: "local", FinalWorkspaceGateRequired: true}
	if policy.ProjectRoot == "" {
		return nil, errors.New("coding runtime requires an instance workspace")
	}
	digest, err := codingruntime.PolicyDigest(policy)
	if err != nil {
		return nil, fmt.Errorf("freeze coding runtime policy: %w", err)
	}
	policy.Digest = digest
	taskID := serviceCodingRuntimeTaskID(req)
	if existing, getErr := store.GetTask(taskID); getErr == nil && existing.Status == codingruntime.TaskInterrupted {
		return nil, codingruntime.ErrRecoveryRequired
	} else if getErr != nil && !errors.Is(getErr, codingruntime.ErrNotFound) {
		return nil, fmt.Errorf("load coding runtime task: %w", getErr)
	} else if getErr == nil && existing.Status != codingruntime.TaskQueued && existing.Status != codingruntime.TaskWaitingApproval {
		return nil, fmt.Errorf("coding runtime task is not ready for a new attempt: %s", existing.Status)
	}

	var directResult *ExecuteResult
	executor := codingruntimeExecutorFunc(func(runCtx context.Context, runtimeRequest codingruntime.ExecutionRequest) codingruntime.ExecutionResult {
		out, executeErr := e.executeDirectWithRuntimeBinding(runCtx, req, store, &runtimeRequest.Attempt, nil)
		if runCtx != nil && runCtx.Err() != nil {
			return codingruntime.ExecutionResult{Status: codingruntime.TaskInterrupted, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "service_request_cancelled", ErrorSummary: "service coding request was cancelled; side effects require a read-only recovery probe"}
		}
		if executeErr != nil {
			if errors.Is(executeErr, context.Canceled) || errors.Is(executeErr, context.DeadlineExceeded) {
				return codingruntime.ExecutionResult{Status: codingruntime.TaskInterrupted, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "service_request_cancelled", ErrorSummary: "service coding request was cancelled; side effects require a read-only recovery probe"}
			}
			return codingruntime.ExecutionResult{Status: codingruntime.TaskFailed, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "service_agent_loop_failed", ErrorSummary: "service coding-agent loop failed; inspect host-local diagnostics"}
		}
		directResult = out
		if out != nil && out.Metadata != nil && normalizeResponseSourceKind(out.Metadata[metaResponseSource]).IsWaitingForUser() {
			return codingruntime.ExecutionResult{Status: codingruntime.TaskBlocked, SideEffectState: codingruntime.SideEffectNone, ErrorCode: "service_agent_waiting_for_user", ErrorSummary: "service coding-agent requires explicit user input before a new attempt", Evidence: []codingruntime.Evidence{{Type: "service_agent_waiting_for_user", Digest: serviceCodingRuntimeDigest(out)}}}
		}
		if out != nil && out.Metadata != nil && strings.EqualFold(strings.TrimSpace(out.Metadata["hard_exit"]), "true") {
			return codingruntime.ExecutionResult{Status: codingruntime.TaskFailed, SideEffectState: codingruntime.SideEffectUncertain, ErrorCode: "service_agent_hard_exit", ErrorSummary: "service coding-agent exited abnormally; inspect host-local diagnostics", Evidence: []codingruntime.Evidence{{Type: "service_agent_hard_exit", Digest: serviceCodingRuntimeDigest(out)}}}
		}
		return codingruntime.ExecutionResult{Status: codingruntime.TaskCompleted, SideEffectState: codingruntime.SideEffectObserved, Evidence: []codingruntime.Evidence{{Type: "service_agent_completion", Digest: serviceCodingRuntimeDigest(out)}}}
	})
	runner := codingruntime.Runner{
		Store:           store,
		LeaseOwner:      serviceCodingRuntimeOwner(req),
		LeaseDuration:   15 * time.Minute,
		WorkspaceProber: codingruntime.NewLocalGitWorkspaceProber(policy.ProjectRoot),
	}
	if policy.Mode == "local" && !policy.ReadOnly && policy.FinalWorkspaceGateRequired {
		if err := codingruntime.EnsureLocalGitBaseline(ctx, policy.ProjectRoot); err != nil {
			log.Printf("[agentservice] local git baseline init failed for %s: %v", policy.ProjectRoot, err)
		}
	}
	task, attempt, runErr := runner.Run(ctx, codingruntime.Task{
		TaskID:        taskID,
		WorkflowID:    strings.TrimSpace(req.Message.Metadata[metaCodingRuntimeWorkflowID]),
		PhaseID:       strings.TrimSpace(req.Message.Metadata[metaCodingRuntimePhaseID]),
		OwnerID:       serviceCodingRuntimeOwner(req),
		ProjectRef:    policy.ProjectRoot,
		Mode:          "local",
		RequestedWork: strings.TrimSpace(req.Message.Content),
		PolicyDigest:  digest,
	}, policy, executor)
	if runErr != nil {
		return nil, runErr
	}
	if directResult == nil {
		directResult = &ExecuteResult{OutputType: "text/plain"}
	}
	if directResult.Metadata == nil {
		directResult.Metadata = map[string]string{}
	}
	directResult.Metadata[metaCodingRuntimeTaskID] = task.TaskID
	directResult.Metadata[metaCodingRuntimeTaskStatus] = string(task.Status)
	if attempt != nil {
		directResult.Metadata[metaCodingRuntimeAttemptID] = attempt.AttemptID
	}
	if task.Status == codingruntime.TaskInterrupted {
		return nil, context.Canceled
	}
	if task.Status == codingruntime.TaskFailed {
		return nil, errors.New("coding runtime attempt failed; inspect host-local diagnostics")
	}
	if task.Status == codingruntime.TaskBlocked && directResult.Metadata[metaResponseSource] == "" {
		directResult.Content = "Coding runtime attempt ended as " + string(task.Status) + ". No automatic replay was performed."
	}
	return directResult, nil
}

type codingruntimeExecutorFunc func(context.Context, codingruntime.ExecutionRequest) codingruntime.ExecutionResult

func (f codingruntimeExecutorFunc) Execute(ctx context.Context, request codingruntime.ExecutionRequest) codingruntime.ExecutionResult {
	return f(ctx, request)
}

func isExplicitLocalCodingRuntimeRequest(req ExecuteRequest) bool {
	if req.Message.Metadata == nil || strings.TrimSpace(req.Message.Metadata[metaCodingRuntimeMode]) != "local_workflow" {
		return false
	}
	return strings.TrimSpace(req.Message.Metadata[metaCodingRuntimeWorkflowID]) != "" && strings.TrimSpace(req.Message.Metadata[metaCodingRuntimePhaseID]) != "" && req.MutationScope == v2.MutationScopeProject
}

func serviceCodingRuntimeTaskID(req ExecuteRequest) string {
	workflowID := strings.TrimSpace(req.Message.Metadata[metaCodingRuntimeWorkflowID])
	phaseID := strings.TrimSpace(req.Message.Metadata[metaCodingRuntimePhaseID])
	mode := "local"
	remoteIdentity := ""
	if req.Message.Metadata != nil && strings.TrimSpace(req.Message.Metadata[metaCodingRuntimeMode]) == "remote_workflow" {
		mode = "remote"
		if target, err := remoteCodingRuntimeTargetFromRequest(req); err == nil {
			remoteIdentity, _ = target.Identity()
		}
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(req.Principal.TenantID) + "\n" + strings.TrimSpace(req.Principal.UserID) + "\n" + strings.TrimSpace(req.Instance.ID) + "\n" + strings.TrimSpace(req.Session.ID) + "\n" + workflowID + "\n" + phaseID + "\n" + mode + "\n" + remoteIdentity))
	return fmt.Sprintf("srv-coding-%x", sum[:16])
}

func serviceCodingRuntimeOwner(req ExecuteRequest) string {
	return "srv:" + strings.TrimSpace(req.Principal.TenantID) + ":" + strings.TrimSpace(req.Principal.UserID) + ":" + strings.TrimSpace(req.Session.ID)
}

func serviceCodingRuntimeDigest(result *ExecuteResult) string {
	if result == nil {
		return "sha256:empty"
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(result.OutputType) + "|" + strings.TrimSpace(result.Metadata["executor"])))
	return fmt.Sprintf("sha256:%x", sum[:])
}

func (e *CoreAgentExecutor) clientFor(cfg corelib.MaclawLLMConfig) *http.Client {
	if e.HTTPClient != nil {
		return e.HTTPClient
	}
	return &http.Client{Timeout: time.Duration(cfg.EffectiveTimeoutSec()) * time.Second}
}

func (e *CoreAgentExecutor) resourcesForUser(tenantID, userID, dataDir string) (*memory.Store, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil, errors.New("core agent executor is closed")
	}
	if e.userMemory == nil {
		e.userMemory = map[string]*memory.Store{}
	}
	key := tenantID + ":" + userID
	if store := e.userMemory[key]; store != nil {
		return store, nil
	}
	store, err := memory.OpenDataDirStore(
		dataDir,
		memory.StoreModeAuto,
		filepath.Join(dataDir, "agent_memory.json"),
	)
	if err != nil {
		return nil, err
	}
	e.userMemory[key] = store
	return store, nil
}

// SharedUserMemoryStore returns the long-lived store this executor already
// holds for one user, or nil when no turn has opened one yet.
//
// It exists so a preference recorded through the service API can be written
// into the very instance the next worker turn will read. Two Store objects over
// one directory are not interchangeable: the JSON backend has no cross-instance
// sync at all, so a write through a second, short-lived store is invisible to
// the memoized one for the rest of the process, and the preference only appears
// after a restart. The SQLite backend does poll, but that trades a correctness
// bug for up to DefaultSyncInterval of latency on every read.
//
// Callers must not Stop a store returned here; it is not theirs to close.
func (e *CoreAgentExecutor) SharedUserMemoryStore(tenantID, userID string) *memory.Store {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.userMemory[tenantID+":"+userID]
}

func memoryOwnerIDForPrincipal(principal Principal) string {
	tenantID := strings.TrimSpace(principal.TenantID)
	userID := strings.TrimSpace(principal.UserID)
	if tenantID == "" {
		return userID
	}
	if userID == "" {
		return tenantID
	}
	return tenantID + ":" + userID
}

// botMemoryOwnerID scopes one bot's long-term memory under the account owner.
//
// A bot turn must not share the account's book with the account's other bots:
// two personalities end up remembering each other's facts. The scope is the
// same one the GUI uses for a bot's memory, so one bot answers with one
// memory no matter which channel the person wrote from.
func botMemoryOwnerID(baseOwner, botID string) string {
	baseOwner = strings.TrimSpace(baseOwner)
	botID = strings.TrimSpace(botID)
	if baseOwner == "" || botID == "" {
		return baseOwner
	}
	owner, err := memory.FormatBotMemoryOwner(baseOwner, botID)
	if err != nil {
		// A bot id the scope cannot carry keeps the account scope: sharing
		// is wrong, but a turn that cannot remember at all is worse.
		return baseOwner
	}
	return owner
}

func (e *CoreAgentExecutor) taskStoreForSession(sessionID string) *task.Store {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	if e.tasks == nil {
		e.tasks = map[string]*task.Store{}
	}
	if store := e.tasks[sessionID]; store != nil {
		return store
	}
	store := task.NewStore()
	e.tasks[sessionID] = store
	return store
}

func (e *CoreAgentExecutor) goalStoreForDataDir(dataDir string) *goal.Store {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	if e.userGoals == nil {
		e.userGoals = map[string]*goal.Store{}
	}
	key := strings.TrimSpace(dataDir)
	if key == "" {
		key = "memory"
	}
	if store := e.userGoals[key]; store != nil {
		return store
	}
	persist := ""
	if strings.TrimSpace(dataDir) != "" {
		persist = filepath.Join(dataDir, "goals")
	}
	store := goal.NewStore(persist)
	e.userGoals[key] = store
	return store
}

func (e *CoreAgentExecutor) templateManagerForDataDir(dataDir string) *remote.SessionTemplateManager {
	key := strings.TrimSpace(dataDir)
	if key == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	if e.userTemplates == nil {
		e.userTemplates = map[string]*remote.SessionTemplateManager{}
	}
	if mgr := e.userTemplates[key]; mgr != nil {
		return mgr
	}
	mgr, err := remote.NewSessionTemplateManager(filepath.Join(key, "session_templates.json"))
	if err != nil {
		return nil
	}
	e.userTemplates[key] = mgr
	return mgr
}

func (e *CoreAgentExecutor) scheduleManagerForDataDir(dataDir string) *scheduler.Manager {
	key := strings.TrimSpace(dataDir)
	if key == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	if e.userSchedules == nil {
		e.userSchedules = map[string]*scheduler.Manager{}
	}
	if mgr := e.userSchedules[key]; mgr != nil {
		return mgr
	}
	mgr, err := scheduler.NewManager(filepath.Join(key, "schedules.json"))
	if err != nil {
		return nil
	}
	e.userSchedules[key] = mgr
	return mgr
}

func (e *CoreAgentExecutor) scheduleDispatchBindingStoreForDataDir(dataDir string) *ScheduleDispatchBindingStore {
	key := strings.TrimSpace(dataDir)
	if e == nil || key == "" {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	if e.userScheduleBindings == nil {
		e.userScheduleBindings = map[string]*ScheduleDispatchBindingStore{}
	}
	if store := e.userScheduleBindings[key]; store != nil {
		return store
	}
	store := NewScheduleDispatchBindingStore(filepath.Join(key, "semantic-routing", "schedule-dispatch-bindings.json"))
	e.userScheduleBindings[key] = store
	return store
}

func (e *CoreAgentExecutor) reviewedHostScheduleDispatchCoordinator() *coretool.SQLiteSemanticExecutionCoordinator {
	if e == nil {
		return nil
	}
	if routing := e.getDynamicSemanticRouting(); routing != nil {
		return routing.Coordinator
	}
	return nil
}

func (e *CoreAgentExecutor) ensureReviewedHostScheduleDispatchFire(dataDir string) {
	key := strings.TrimSpace(dataDir)
	if e == nil || key == "" || e.ScheduleDispatchSend == nil {
		return
	}
	mgr := e.scheduleManagerForDataDir(key)
	bindings := e.scheduleDispatchBindingStoreForDataDir(key)
	coordinator := e.reviewedHostScheduleDispatchCoordinator()
	if mgr == nil || bindings == nil || coordinator == nil {
		return
	}
	e.mu.Lock()
	if e.scheduleDispatchFired == nil {
		e.scheduleDispatchFired = map[string]bool{}
	}
	if e.scheduleDispatchFired[key] {
		e.mu.Unlock()
		return
	}
	e.scheduleDispatchFired[key] = true
	e.mu.Unlock()
	run := e.ScheduleDispatchRun
	send := e.ScheduleDispatchSend
	principal := Principal{TenantID: strings.TrimSpace(e.LocalBashTenantID), UserID: strings.TrimSpace(e.LocalBashUserID)}
	mgr.StartWithExecutor(func(ctx context.Context, task *scheduler.ScheduledTask) (string, error) {
		result := ""
		var runErr error
		if run != nil {
			result, runErr = run(ctx, principal, task)
		} else if task != nil {
			result = strings.TrimSpace(task.Action)
		}
		fireErr := FireReviewedHostScheduleDispatch(ctx, reviewedHostScheduleDispatchFireDeps{
			Bindings: bindings, Coordinator: coordinator,
			Send: func(ctx context.Context, channel string, targets []scheduler.DeliveryTarget, text string) error {
				return send(ctx, principal, channel, targets, text)
			},
		}, task, result, runErr)
		if fireErr != nil && runErr == nil {
			return result, fireErr
		}
		return result, runErr
	})
}

// RecoverReviewedHostScheduleDispatchFire starts the host-owned fire
// executor for every data directory that already has an armed binding.
// It is the restart path: bindings survive on disk, but scheduleDispatchFired
// does not. Discover never starts a manager; ensure still refuses to mark
// fired when Send or the coordinator is missing so a later recover can retry.
func (e *CoreAgentExecutor) RecoverReviewedHostScheduleDispatchFire(roots ...string) int {
	if e == nil || e.ScheduleDispatchSend == nil || e.reviewedHostScheduleDispatchCoordinator() == nil {
		return 0
	}
	started := 0
	for _, dataDir := range DiscoverReviewedHostScheduleDispatchDataDirs(roots...) {
		if e.ReviewedHostScheduleDispatchFireStarted(dataDir) {
			continue
		}
		e.ensureReviewedHostScheduleDispatchFire(dataDir)
		if e.ReviewedHostScheduleDispatchFireStarted(dataDir) {
			started++
		}
	}
	return started
}

func (e *CoreAgentExecutor) ReviewedHostScheduleDispatchFireStarted(dataDir string) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scheduleDispatchFired[strings.TrimSpace(dataDir)]
}

func (e *CoreAgentExecutor) sshResourcesForUser(tenantID, userID string) *coreAgentSSHResources {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	if e.userSSH == nil {
		e.userSSH = map[string]*coreAgentSSHResources{}
	}
	key := tenantID + ":" + userID
	if resources := e.userSSH[key]; resources != nil {
		return resources
	}
	mgr := remote.NewSSHSessionManager(remote.NewSSHPool())
	resources := &coreAgentSSHResources{
		mgr: mgr,
		bg:  remote.NewSSHBackgroundTaskManager(mgr),
	}
	e.userSSH[key] = resources
	return resources
}

// databaseSchemaHashLogOnce ensures the shared tool contract hash is logged
// once per process even though database managers are created lazily per
// user/session.
var databaseSchemaHashLogOnce sync.Once

// databaseManagerForRequest keeps short-lived connection IDs scoped to the
// authenticated session while using the request's current, non-secret profile
// projection. The manager is owned by the executor and closed with it; hosts
// may inject DatabaseSecretResolver to resolve profile secret_ref values.
func (e *CoreAgentExecutor) databaseManagerForRequest(req ExecuteRequest) *database.Manager {
	if e == nil {
		return nil
	}
	key := strings.Join([]string{
		strings.TrimSpace(req.Principal.TenantID),
		strings.TrimSpace(req.Principal.UserID),
		strings.TrimSpace(req.Instance.ID),
		strings.TrimSpace(req.Session.ID),
	}, "\x00")
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	if e.userDatabases == nil {
		e.userDatabases = make(map[string]*database.Manager)
	}
	if manager := e.userDatabases[key]; manager != nil {
		manager.UpdateProfiles(req.Config.DatabaseProfiles)
		configureDatabaseManager(e, manager, req)
		return manager
	}
	manager := database.NewManager(req.Config.DatabaseProfiles, e.DatabaseSecretResolver)
	configureDatabaseManager(e, manager, req)
	// Record the shared tool contract hash once per process so cross-host
	// schema drift is visible in startup diagnostics (doctor reports the same
	// value); managers are created lazily per user session, so this must not
	// log per manager.
	databaseSchemaHashLogOnce.Do(func() {
		log.Printf("[agentservice] database tool schema %s", database.ToolSchemaHash())
	})
	if e.DatabaseAuditSink != nil {
		principal := req.Principal
		manager.SetAuditSink(func(ctx context.Context, event database.AuditEvent) {
			e.DatabaseAuditSink(ctx, principal, event)
		})
	} else if dataDir := strings.TrimSpace(req.DataDir); dataDir != "" {
		// Default fallback so audit events are not lost when the host did not
		// inject a sink; follows the same per-dataDir file convention as
		// schedules.json and agent_memory.json.
		auditPath := filepath.Join(dataDir, "database_audit.jsonl")
		if auditSink, err := database.NewFileAuditSink(auditPath); err == nil {
			manager.SetAuditSink(auditSink)
		} else {
			log.Printf("[agentservice] WARNING: database audit sink init failed path=%s: %v", auditPath, err)
		}
	}
	e.userDatabases[key] = manager
	return manager
}

// RefreshDatabaseProfiles pushes updated non-secret profile configuration to
// every cached database manager of the given tenant/user (any instance or
// session). Manager.UpdateProfiles closes live connections of changed or
// removed profiles, invalidates their cursors and purges pending mutations;
// unchanged profiles keep their sessions. Hosts must call this after profile
// CRUD or secret rotation so stale credentials and policy snapshots cannot
// remain usable. It is a no-op for users without a cached manager.
func (e *CoreAgentExecutor) RefreshDatabaseProfiles(tenantID, userID string, profiles []database.Profile) {
	if e == nil {
		return
	}
	tenantID = strings.TrimSpace(tenantID)
	userID = strings.TrimSpace(userID)
	if tenantID == "" || userID == "" {
		return
	}
	prefix := tenantID + "\x00" + userID + "\x00"
	e.mu.Lock()
	managers := make([]*database.Manager, 0)
	for key, manager := range e.userDatabases {
		if manager != nil && strings.HasPrefix(key, prefix) {
			managers = append(managers, manager)
		}
	}
	e.mu.Unlock()
	// UpdateProfiles takes the manager's own lock and may close adapters, so it
	// must run without holding the executor lock.
	for _, manager := range managers {
		manager.UpdateProfiles(profiles)
	}
}

// ListSSHSessionsForUser returns live SSH session summaries for a tenant user.
// Sessions are process-scoped (same manager as GUI-style reuse across agent turns).
func (e *CoreAgentExecutor) ListSSHSessionsForUser(tenantID, userID string) []remote.SSHSessionSummary {
	if e == nil {
		return nil
	}
	resources := e.sshResourcesForUser(tenantID, userID)
	if resources == nil || resources.mgr == nil {
		return nil
	}
	sessions := resources.mgr.List()
	if len(sessions) == 0 {
		return nil
	}
	out := make([]remote.SSHSessionSummary, 0, len(sessions))
	for _, s := range sessions {
		if s == nil {
			continue
		}
		sum := s.GetSummary()
		if strings.TrimSpace(sum.SessionID) == "" {
			continue
		}
		out = append(out, sum)
	}
	return out
}

func convertHistoryToEntries(history []Message, currentID string) []agent.ConversationEntry {
	entries := make([]agent.ConversationEntry, 0, len(history))
	for _, msg := range history {
		if msg.ID == currentID {
			continue
		}
		role := strings.TrimSpace(string(msg.Role))
		if role == "" {
			continue
		}
		entries = append(entries, agent.ConversationEntry{Role: role, Content: msg.Content})
	}
	return entries
}

// hubBotLLMMarker records a hub-bot turn in context. It is not a service
// group id and must not be copied onto the request.
const hubBotLLMMarker = "hub-bot"

func applyHubBotLLMServiceGroup(cfg corelib.MaclawLLMConfig, metadata map[string]string) corelib.MaclawLLMConfig {
	if strings.TrimSpace(metadata["hub_bot"]) == "1" {
		return PinHubBotLLMServiceGroup(cfg)
	}
	if group := onlineHelpServiceGroupID(metadata); group != "" {
		cfg.ServiceGroupID = group
		return cfg
	}
	return cfg
}

// onlineHelpDefaultServiceGroupID matches Hub's reserved free group. The
// agent package must not import Hub to learn that name.
const onlineHelpDefaultServiceGroupID = "system-free"

// onlineHelpServiceGroupID is the group a MaClaw Help turn spends. A desktop
// bot (hub_bot=1) is handled before this and keeps an empty header. Help's
// own hub_bot value is the employee id, so this pin is what selects the group.
func onlineHelpServiceGroupID(metadata map[string]string) string {
	if metadata == nil || !strings.EqualFold(strings.TrimSpace(metadata["ve_employee_id"]), OnlineHelpEmployeeID) {
		return ""
	}
	id := strings.TrimSpace(metadata["llm_service_group_id"])
	if id == "" || strings.EqualFold(id, "ve-service") || strings.EqualFold(id, onlineHelpDefaultServiceGroupID) {
		return onlineHelpDefaultServiceGroupID
	}
	return id
}

// PinHubBotLLMServiceGroup drops any service-group pin. Hub already stored
// the official group on the instance and the owner's viewer token in the
// model config. The header is a pin: naming maclaw_official_group would
// spend only that group and skip the other cards a GUI viewer call spends.
// An empty header is the GUI path, so Hub resolves this token's entitlements
// and applies the same grant order.
func PinHubBotLLMServiceGroup(cfg corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	cfg.ServiceGroupID = ""
	return cfg
}

type hubBotLLMGroupKey struct{}

// WithHubBotLLMGroup records that this turn's side calls, including the
// semantic intent tree, belong to a hub bot. Those calls also leave the
// service group unset.
func WithHubBotLLMGroup(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, hubBotLLMGroupKey{}, hubBotLLMMarker)
}

// HubBotLLMGroup reports whether ctx was marked by WithHubBotLLMGroup.
func HubBotLLMGroup(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	group, _ := ctx.Value(hubBotLLMGroupKey{}).(string)
	return strings.TrimSpace(group) == hubBotLLMMarker
}

type onlineHelpLLMGroupKey struct{}

// WithOnlineHelpLLMGroup records the service group for a MaClaw Help turn's
// side calls. It is a real group id, unlike the hub-bot marker.
func WithOnlineHelpLLMGroup(ctx context.Context, groupID string) context.Context {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, onlineHelpLLMGroupKey{}, groupID)
}

// OnlineHelpLLMGroup returns the group stored by WithOnlineHelpLLMGroup.
func OnlineHelpLLMGroup(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	group, _ := ctx.Value(onlineHelpLLMGroupKey{}).(string)
	return strings.TrimSpace(group)
}

func contextWithHubBotLLMGroup(ctx context.Context, metadata map[string]string) context.Context {
	if strings.TrimSpace(metadata["hub_bot"]) == "1" {
		return WithHubBotLLMGroup(ctx)
	}
	if group := onlineHelpServiceGroupID(metadata); group != "" {
		return WithOnlineHelpLLMGroup(ctx, group)
	}
	return ctx
}

func (c *coreAgentCallbacks) GetLLMConfig() corelib.MaclawLLMConfig { return c.llmCfg }

func (c *coreAgentCallbacks) RouteTurn(userText string) (corelib.MaclawLLMConfig, agent.RouteDecision, bool) {
	if c == nil {
		return corelib.MaclawLLMConfig{}, agent.RouteDecision{}, false
	}
	cfg := c.llmCfg
	classified := llm.ClassifyTurn(userText, llm.ClassifyHints{})
	decision := agent.RouteDecision{
		TaskType: string(classified.Task),
		Model:    cfg.Model,
		Provider: cfg.ProviderName,
		Source:   "primary",
		Reason:   classified.Reason,
		Applied:  true,
	}
	if corelib.IsHubManagedLLMEndpoint(cfg.URL, cfg.Model) || hubServiceURLMatches(c.appCfg, cfg.URL) {
		cfg = cfg.WithHubWorkloadHints(string(classified.Task), "", "")
		c.llmCfg = cfg
		decision.Reason = classified.Reason + "; hub-managed skip desktop cost-route"
	}
	return cfg, decision, true
}

func hubServiceURLMatches(cfg corelib.AppConfig, rawURL string) bool {
	want := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if want == "" {
		return false
	}
	for _, provider := range cfg.MaclawLLMProviders {
		if !provider.IsHubService {
			continue
		}
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(provider.URL), "/"), want) {
			return true
		}
	}
	return false
}

// AllowMoAFanOut implements agent.MoABudgetGate using AppConfig.DailyLLMBudgetUSD
// and the durable fleet daily cost snapshot (same source as interactive clients).
func (c *coreAgentCallbacks) AllowMoAFanOut(nRefs int) (ok bool, reason string) {
	if c == nil {
		return true, ""
	}
	limit := c.appCfg.DailyLLMBudgetUSD
	if limit <= 0 {
		return true, ""
	}
	need := moa.EstimateWaveMinUSD(nRefs)
	spent := llm.LoadCostDailyFleet().CostUSD
	if spent+need <= limit {
		return true, ""
	}
	return false, fmt.Sprintf("moa advisors skipped (daily budget low; need ~$%.4f, fleet today=$%.4f/$%.2f)",
		need, spent, limit)
}

// PrepareMoA implements agent.MoAHost for request-level / allow_auto multi-model council.
func (c *coreAgentCallbacks) PrepareMoA(iteration int, toolsSeen bool, fanoutsRan int) (active bool, preset moa.ResolvedPreset, progress string) {
	if c == nil {
		return false, moa.ResolvedPreset{}, ""
	}
	if !moa.EnvAllows() {
		return false, moa.ResolvedPreset{}, ""
	}
	// Explicit request is resolved eagerly in Execute (fail-closed). Here only allow_auto.
	if c.moaPreset == nil && strings.TrimSpace(c.moaRequestPreset) == "" {
		moaCfg := corelib.NormalizeMoAConfig(c.appCfg.MoA)
		if moa.EffectiveEnabled(moaCfg.Enabled) && moaCfg.AllowAuto && moa.EnvAllows() {
			cr := llm.ClassifyTurn(c.userText, llm.ClassifyHints{})
			// Cost tier not fully applied here; empty tier still allows TaskReasoning (K13).
			if moa.ShouldActivateAuto(true, cr.Task, "") {
				if resolved, detail, ok := resolveMoAPresetForRequest(c.appCfg, c.llmCfg, ""); ok {
					cp := resolved
					c.moaPreset = &cp
					c.moaSource = "auto"
					c.moaActive = true
				} else {
					log.Printf("[agentservice] moa allow_auto skipped: %s", detail)
				}
			}
		}
	}
	if c.moaPreset == nil || !c.moaPreset.Enabled {
		return false, moa.ResolvedPreset{}, ""
	}
	// K16: force full prompt under MoA.
	if c.CurrentPromptProfile().IsLight() {
		c.UpgradeLightPromptToFull("moa council")
	}
	n := len(c.moaPreset.References)
	progress = fmt.Sprintf("consulting %d models...", n)
	if c.moaSource == "auto" && iteration == 0 && fanoutsRan == 0 {
		progress = "auto multi-model: " + progress
	}
	_ = toolsSeen
	return true, *c.moaPreset, progress
}

func (c *coreAgentCallbacks) GetMaxIterations() int {
	return config.EffectiveMaxIterations(c.appCfg.MaclawAgentMaxIterations)
}

// acpAgentPromptNote tells the model whether acp_agent is usable and how to
// reach a local ACP target. The tool capability list may drop disabled tools
// on some model adapters, so the unavailable reason also rides the prompt.
func (c *coreAgentCallbacks) acpAgentPromptNote() string {
	if c == nil {
		return ""
	}
	if !c.acpAgentEnabled() {
		return "[acp_agent 当前不可用] " + c.acpAgentDisabledReason() + "。用户要求通过 ACP 操作本机编程工具时，直接说明这个原因，不要用 local_task 或 bash 探查代替。"
	}
	if c.appCfg.AcpAgentTransportKind() == "localrelay" {
		return "[acp_agent 本机 ACP] 用户要求通过 ACP 操作本机编程工具（如 Antigravity）时，用 acp_agent 并把 target 设为 local_computer action=status 返回的 acp_targets 中的 id；不要用 local_task 或 cloud desktop 的 bash 探查代替。编码任务需要本机项目目录 working_dir，不知道就先问用户。"
	}
	return ""
}

func (c *coreAgentCallbacks) BuildSystemPrompt(userText string, isFirstTurn bool) string {
	if c != nil && c.runtimeReadOnlyChild {
		// This callback is constructed only by serviceReadOnlyChildExecutor.
		// Keep this compact and deterministic: inherited application prompts may
		// describe tools that the child is intentionally forbidden to receive.
		return serviceReadOnlyChildSystemPrompt(c.userText)
	}
	profile := c.platformRuntimeProfile()
	roleName, roleDescription := agentruntime.ResolveRole(
		firstNonEmptyString(profile.Name, c.appCfg.MaclawRoleName),
		firstNonEmptyString(profile.Description, c.appCfg.MaclawRoleDescription),
	)
	// The loop builds the prompt before BuildTools. Plan the governed
	// surface here so ManagedSemantic and the profile see the same plan;
	// do not issue grants until BuildTools, or TTL starts during prompt I/O.
	managedSemantic := c.ensureDynamicSemanticInitialized()
	var promptProfile agent.PromptProfile
	var classified llm.ClassifyResult
	if c.forceFullPrompt {
		promptProfile = agent.PromptProfileFull
		classified = llm.ClassifyResult{Task: llm.TaskReasoning, Reason: "force full after light tool-deny upgrade"}
	} else {
		promptProfile, classified = agent.ResolvePromptProfile(userText, llm.ClassifyHints{})
	}
	if managedSemantic && !c.forceFullPrompt && c.dynamicSemanticRequiresFullPrompt() {
		promptProfile = agent.PromptProfileFull
		classified = llm.ClassifyResult{Task: llm.TaskReasoning, Reason: "semantic capability-managed mutating intent"}
	}
	// A short follow-up such as "登录完成，继续" is otherwise a light turn.
	// That prompt tells the model not to use tools, so it would answer
	// without the browser where this user just logged in.
	if promptProfile.IsLight() && c.desktopBotKeepsLoggedInBrowser() {
		promptProfile = agent.PromptProfileFull
		classified = llm.ClassifyResult{Task: llm.TaskReasoning, Reason: "hub bot continues on the logged-in desktop"}
	}
	c.lastPromptProfile = promptProfile
	deps := agent.SystemPromptDeps{
		Config: agent.SystemPromptConfig{
			RoleName:        roleName,
			RoleDescription: roleDescription,
			IsProMode:       false,
			PromptProfile:   promptProfile,
			ManagedSemantic: managedSemantic,
			OutputLanguage:  strings.TrimSpace(c.appCfg.Language),
		},
		MemoryStore:       c.memory,
		MemoryOwnerID:     c.memoryOwner(),
		MemoryStrictOwner: strings.TrimSpace(c.botID) != "",
		SSHHostLister:     c.configuredSSHHosts,
		HasKnowledgeBase:  c.knowledgeStore != nil,
		UserProfileSection: func() string {
			return profile.PromptSection()
		},
	}
	bundle := agent.BuildPromptBundle(deps, userText, isFirstTurn)
	// Shadow savings estimate + durable hit-rate counters (with classify task).
	// Reuse the already-built light bundle instead of constructing it twice.
	// Skip re-recording when rebuilding after mid-loop light-to-full upgrade.
	fullTok, lightTok := 0, 0
	if promptProfile.IsLight() {
		lightTok = bundle.TokenStats().TotalTokens
		fullTok = agent.EstimateFullPromptTokens(deps, userText, isFirstTurn)
	}
	if !(c.forceFullPrompt && strings.Contains(classified.Reason, "tool-deny upgrade")) {
		agent.RecordPromptProfileDecision(agent.PromptProfileDecision{
			Profile:     promptProfile,
			FullTokens:  fullTok,
			LightTokens: lightTok,
			Task:        string(classified.Task),
			Reason:      classified.Reason,
		})
	}
	if !managedSemantic && c.runtimeStore != nil && c.runtimeAttempt != nil && !c.runtimeReadOnlyChild {
		bundle.SessionContext = strings.TrimSpace(bundle.SessionContext + "\n\nRuntime child delegation: when independent repository inspection would help, you may call spawn_coding_agent only for explorer or reviewer children. Admission ends this attempt; child results are durable bounded summaries for a later explicit attempt, never an in-process continuation.")
	}
	if hardwareContext := c.hardwareBindingPrompt(); hardwareContext != "" {
		bundle.SessionContext = strings.TrimSpace(hardwareContext + "\n\n" + bundle.SessionContext)
	}
	if clientContext := agent.BuildClientCapabilityPrompt(c.clientCapabilities); clientContext != "" {
		bundle.SessionContext = strings.TrimSpace(bundle.SessionContext + "\n\n" + clientContext)
	}
	if c.runtimePrompt != "" {
		bundle.SessionContext = strings.TrimSpace(bundle.SessionContext + "\n\n" + c.runtimePrompt)
	}
	if note := c.acpAgentPromptNote(); note != "" {
		bundle.SessionContext = strings.TrimSpace(bundle.SessionContext + "\n\n" + note)
	}
	if note := c.remoteRuntimeSessionContextNote(); note != "" {
		bundle.SessionContext = strings.TrimSpace(bundle.SessionContext + "\n\n" + note)
	}
	if note := c.projectNotesPromptSection(); note != "" {
		bundle.RetrievedContext = strings.TrimSpace(bundle.RetrievedContext + "\n\n" + note)
	}
	if !managedSemantic && c.imMessageHandler != nil && c.imFileHandler != nil {
		bundle.SessionContext = strings.TrimSpace(bundle.SessionContext + `

Specified IM file delivery:
- When the user asks to send a generated/existing file to a named IM group or user, first call im_message(action="list_targets", channel=..., query=...) unless an exact group_id/user_id is already known.
- Then call send_to_im(path=..., channel=..., group_id=... or user_id=...). Do not encode a destination only in the caption or file name.
- Never guess an ambiguous destination, broadcast an exact-target request, or silently reroute it to the current conversation.`)
	}

	// Record prompt bundle observability for cache-hit analysis.
	c.promptStats = bundle.TokenStats()
	c.promptStableCacheKey = bundle.StableCacheKey()
	if os.Getenv("MACLAW_DEBUG_PROMPT_BUNDLE") == "1" {
		fmt.Printf("[prompt-bundle] surface=core_agent stable=%d session=%d retrieved=%d total=%d stable_key=%s profile=%s saved=%d\n",
			c.promptStats.StableSystemPromptTokens,
			c.promptStats.SessionContextTokens,
			c.promptStats.RetrievedContextTokens,
			c.promptStats.TotalTokens,
			c.promptStableCacheKey,
			promptProfile,
			fullTok-lightTok,
		)
	}
	prompt := bundle.String()
	if managedSemantic && !promptProfile.IsLight() {
		prompt = agentruntime.EnsureSemanticGrantPromptFence(prompt)
	}
	if c.promptPrefixActive() {
		prompt = desktopbot.PinWorthSayingFor(prompt, c.botHasNoDesktop())
		prompt = desktopbot.PinRecurringWork(prompt)
	}
	prompt, memSnap := c.pinDesktopSystemPromptAndMemory(prompt)
	if memSnap != "" && !strings.Contains(prompt, memSnap) {
		prompt = strings.TrimSpace(prompt + "\n\n" + memSnap)
	}
	if section := c.onlineHelpPromptSection(); section != "" {
		prompt = strings.TrimSpace(prompt + "\n\n" + section)
	}
	return prompt
}

// pinDesktopSystemPrompt freezes the system segment, the memory snapshot, and
// the first message for one desktop-bot conversation. A later turn that
// rebuilds different bytes still sends the pinned system text.
func (c *coreAgentCallbacks) pinDesktopSystemPrompt(prompt string) string {
	system, _ := c.pinDesktopSystemPromptAndMemory(prompt)
	return system
}

func (c *coreAgentCallbacks) pinDesktopSystemPromptAndMemory(prompt string) (string, string) {
	if !c.promptPrefixActive() {
		return prompt, ""
	}
	first, history := agent.PromptHistoryText(c.history, c.userText)
	decision := agent.PrepareConversationPrefix(c.promptPrefixMeta(), agent.PromptPrefixInput{
		Segments: agent.PromptPrefixSegments{
			System:         agent.SystemWithAgentsMD(prompt, agent.ReadAgentsMD("")),
			MemorySnapshot: c.promptMemorySnapshot(),
			FirstMessage:   first,
			History:        history,
		},
		ProvideSystem:  true,
		ProvideMemory:  true,
		ProvideFirst:   true,
		ProvideHistory: true,
	})
	return decision.Send.System, strings.TrimSpace(decision.Send.MemorySnapshot)
}

func (c *coreAgentCallbacks) promptPrefixActive() bool {
	return c != nil && strings.TrimSpace(c.botID) != "" && strings.TrimSpace(c.session.ID) != ""
}

func (c *coreAgentCallbacks) promptPrefixMeta() agent.PromptPrefixMeta {
	mode := ""
	if c.hubBotInstance() || c.botHasNoDesktop() {
		mode = "desktop"
		if c.botHasNoDesktop() {
			mode = "none"
		}
	}
	if c.lastPromptProfile.IsLight() {
		if mode == "" {
			mode = "light"
		} else {
			mode += ":light"
		}
	} else if c.forceFullPrompt {
		if mode == "" {
			mode = "full"
		} else {
			mode += ":full"
		}
	}
	if fp := c.botStyleFingerprint(); fp != "" {
		if mode == "" {
			mode = "style:" + fp
		} else {
			mode += ":style:" + fp
		}
	}
	return agent.PromptPrefixMeta{
		ConversationID: c.session.ID,
		BotID:          c.botID,
		Provider:       c.llmCfg.ProviderName,
		Model:          c.llmCfg.Model,
		DesktopMode:    mode,
	}
}

func (c *coreAgentCallbacks) botStyleFingerprint() string {
	if c == nil {
		return ""
	}
	var soul, mem, parts string
	if c.messageMetadata != nil {
		soul = strings.TrimSpace(c.messageMetadata["bot_style_soul"])
		mem = strings.TrimSpace(c.messageMetadata["bot_style_memory"])
		parts = strings.TrimSpace(c.messageMetadata["bot_style_parts"])
	}
	if soul == "" && mem == "" && parts == "" && c.instance.Metadata != nil {
		soul = strings.TrimSpace(c.instance.Metadata["hub_bot_style_soul"])
		mem = strings.TrimSpace(c.instance.Metadata["hub_bot_style_memory"])
		parts = strings.TrimSpace(c.instance.Metadata["hub_bot_style_parts"])
	}
	if soul == "" && mem == "" && parts == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(soul + "\x00" + mem + "\x00" + parts))
	return fmt.Sprintf("%x", sum[:4])
}

func (c *coreAgentCallbacks) promptMemorySnapshot() string {
	if c == nil {
		return ""
	}
	if !c.promptPrefixActive() {
		if c.memory == nil {
			return ""
		}
		return c.memory.StaticMemorySectionForPrompt(memory.RecallHintAndGuidePromptOptions(true, memory.BuildTUIProactiveMemoryPrompt()))
	}
	meta := c.promptPrefixMeta()
	if pinned, ok := agent.ConversationPinnedMemory(meta); ok {
		return pinned
	}
	owner := c.memoryOwner()
	book := memory.DesktopBook(owner)
	book.SeedFromStore(c.memory, owner)
	book.SyncFromStore(c.memory, owner)
	snap := book.RefreshExcerpt()
	decision := agent.PrepareConversationPrefix(meta, agent.PromptPrefixInput{
		Segments:      agent.PromptPrefixSegments{MemorySnapshot: snap},
		ProvideMemory: true,
	})
	return decision.Send.MemorySnapshot
}

// memoryOwner is where this turn's long-term memory lives.
//
// A bot turn uses the bot's own scope, so the same bot answers with the same
// memory from the web front-end, the phone and an IM channel, and the
// account's other bots keep their own memory. An ordinary assistant turn, one
// with no bot behind it, keeps the account-wide scope.
func (c *coreAgentCallbacks) memoryOwner() string {
	if c == nil {
		return ""
	}
	base := memoryOwnerIDForPrincipal(c.principal)
	if base == "" {
		base = strings.TrimSpace(c.user.ID)
	}
	return botMemoryOwnerID(base, c.botID)
}

func (c *coreAgentCallbacks) desktopMemoryCall(name string, args map[string]interface{}) string {
	owner := ""
	helper := false
	helperID := ""
	if c != nil {
		owner = c.memoryOwner()
		// A bot with no computer keeps the person's own book. A leftover
		// computer_helper mark would file the note on the desktop helper
		// book, which refuses a profile write.
		if !c.botHasNoDesktop() && strings.TrimSpace(c.messageMetadata["computer_helper"]) == "1" {
			helper = true
			helperID = strings.TrimSpace(c.messageMetadata["helper_id"])
			if helperID == "" {
				helperID = strings.TrimSpace(c.botID)
			}
		}
	}
	book := memory.DesktopBook(owner)
	if c != nil && c.memory != nil {
		book.SeedFromStore(c.memory, owner)
		book.SyncFromStore(c.memory, owner)
	}
	if helper {
		book = book.Helper(helperID)
	}
	return book.Call(name, args)
}

// PinModelTools implements agent.PromptToolPinner. Desktop-bot conversations
// send the tool JSON pinned at the first request. A mid-conversation MCP
// change is reported and does not replace that JSON.
// Managed semantic turns issue per-turn opaque grant names that cannot be
// reused across turns, so pinning is bypassed for them.
func (c *coreAgentCallbacks) PinModelTools(tools []map[string]interface{}) []map[string]interface{} {
	if c.onlineHelpEmployee() {
		tools = filterOnlineHelpToolDefinitions(tools)
	}
	if !c.promptPrefixActive() || c.dynamicSemanticManaged {
		return tools
	}
	tools = memory.SwapBotMemoryTools(tools)
	decision := agent.PrepareConversationPrefix(c.promptPrefixMeta(), agent.PromptPrefixInput{
		Segments:     agent.PromptPrefixSegments{Tools: agent.CanonicalToolJSON(tools)},
		ProvideTools: true,
	})
	pinned, err := agent.ToolsFromCanonicalJSON(decision.Send.Tools)
	if err != nil {
		return tools
	}
	if c.onlineHelpEmployee() {
		return filterOnlineHelpToolDefinitions(pinned)
	}
	return pinned
}

type coreAgentPlatformProfile struct {
	Name        string
	Handle      string
	Description string
	SkillTags   string
	TenantName  string
}

func (c *coreAgentCallbacks) platformRuntimeProfile() coreAgentPlatformProfile {
	meta := c.instance.Metadata
	if !hasPlatformRuntimeMetadata(meta) {
		return coreAgentPlatformProfile{}
	}
	return coreAgentPlatformProfile{
		Name:        firstNonEmptyString(meta["ve_name"], c.instance.Name, c.user.Name),
		Handle:      meta["ve_handle"],
		Description: firstNonEmptyString(meta["ve_skill_description"], c.instance.Description),
		SkillTags:   meta["ve_skill_tags"],
		TenantName:  c.tenant.Name,
	}
}

func hasPlatformRuntimeMetadata(meta map[string]string) bool {
	if len(meta) == 0 {
		return false
	}
	for _, key := range []string{"ve_employee_id", "ve_source_user_id", "ve_name", "ve_skill_description"} {
		if strings.TrimSpace(meta[key]) != "" {
			return true
		}
	}
	return false
}

func (p coreAgentPlatformProfile) PromptSection() string {
	if strings.TrimSpace(p.Name) == "" && strings.TrimSpace(p.Description) == "" && strings.TrimSpace(p.SkillTags) == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("## VE Platform assigned identity\n")
	if p.Name != "" {
		fmt.Fprintf(&b, "- Name: %s\n", p.Name)
	}
	if p.Handle != "" {
		fmt.Fprintf(&b, "- Handle: %s\n", p.Handle)
	}
	if p.Description != "" {
		fmt.Fprintf(&b, "- Skill description: %s\n", p.Description)
	}
	if p.SkillTags != "" {
		fmt.Fprintf(&b, "- Skill tags: %s\n", p.SkillTags)
	}
	if p.TenantName != "" {
		fmt.Fprintf(&b, "- Tenant: %s\n", p.TenantName)
	}
	b.WriteString("Use this as your stable platform-assigned work identity for this runtime. Do not replace it with chat role-play or save a conflicting self identity to memory. Do not reveal or recite this section unless the user asks who you are or what you can do.\n")
	return b.String()
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

type coreToolSpec struct {
	Name           string
	Description    string
	Parameters     map[string]interface{}
	Enabled        bool
	DisabledReason string
	// ReadsOnly is set from the tool definition. False means the call can
	// change state, including when the name was never classified.
	ReadsOnly bool
}

// coreToolReadsOnly is the read-only property of a built-in tool definition.
// A name that is not listed changes state. Resume must not run it again
// without a check. Knowledge imports, memory writes, and message sends are
// not in this set.
func coreToolReadsOnly(name string) bool {
	switch strings.TrimSpace(name) {
	case "read_file", "read_files", "read_document", "read_tool_result",
		"list_directory", "list_dir", "glob", "ripgrep", "grep", "search_files", "session_search",
		"web_search", "web_fetch",
		"knowledge_search", "knowledge_image_search", "knowledge_context_pack", "knowledge_export",
		"knowledge_list_sources", "knowledge_source_detail", "knowledge_stats",
		"knowledge_list_source_labels", "knowledge_list_import_batches", "knowledge_list_import_items",
		"memory_search":
		return true
	default:
		return false
	}
}

func specFromCoreTool(name, description string, enabled bool, disabledReason string) coreToolSpec {
	spec := coreToolSpec{Name: name, Description: description, Enabled: enabled, DisabledReason: disabledReason, ReadsOnly: coreToolReadsOnly(name)}
	if params, ok := agent.CoreToolJSONSchema(name); ok {
		spec.Parameters = params
	}
	if strings.TrimSpace(spec.Description) == "" {
		if entry, ok := agent.LookupCoreTool(name); ok {
			spec.Description = entry.Description
		}
	}
	return spec
}

func applySSHActionEnum(c *coreAgentCallbacks, specs []coreToolSpec) {
	if c == nil {
		return
	}
	for i := range specs {
		if specs[i].Name != "ssh" {
			continue
		}
		if specs[i].Parameters == nil {
			continue
		}
		// CoreToolJSONSchema shares the registry property table. The enum
		// belongs on this spec only.
		params := agent.CloneToolDefinitionMap(specs[i].Parameters)
		if params == nil {
			continue
		}
		props, _ := params["properties"].(map[string]interface{})
		if props == nil {
			continue
		}
		props["action"] = map[string]interface{}{"type": "string", "enum": sshAllowedActions(c.allowSSHFileTransfer)}
		specs[i].Parameters = params
	}
}

// narrowSSHDefinitionForRemoteRuntime rewrites the generic ssh definition to
// the only surface remoteCodingRuntimeToolCallAllowed dispatches under a
// remote runtime binding: exec on the pre-bound verified session, with only
// the arguments the gate reads. Connection, file-transfer, and background
// task arguments are deliberately absent — advertising them would invite
// calls the gate must reject. session_id stays model-facing because the gate
// enforces an exact echo of the bound id; BuildSystemPrompt publishes that id
// through remoteRuntimeSessionContextNote. Any argument added here must have
// a matching read in the gate or the bound exec handler.
func narrowSSHDefinitionForRemoteRuntime() map[string]interface{} {
	parameters := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"action":       map[string]interface{}{"type": "string", "enum": []string{"exec"}, "description": "Only exec is dispatchable on the verified remote coding session"},
			"session_id":   map[string]string{"type": "string", "description": "Verified SSH session id for this remote coding task; must exactly match the id published in your session context"},
			"command":      map[string]string{"type": "string", "description": "Shell command to execute on the verified session"},
			"wait_seconds": map[string]string{"type": "integer", "description": "Seconds to wait for command output before returning (default 15, max 600)"},
		},
		"required": []string{"action", "session_id", "command"},
	}
	return tooldef.BuildToolDef("ssh", "Execute a single shell command on the pre-bound verified remote coding session. Only action=exec is available; the session cannot be created, switched, reconnected, or used for file transfer.", parameters)
}

// remoteRuntimeSessionContextNote publishes the frozen remote binding to the
// model. Without it the model cannot pass the gate's session_id echo: the id
// is assigned inside bindRemoteCodingRuntime after runtime prompts are
// contributed, and it otherwise appears only in tool outputs that follow a
// first successful call — which can never happen.
func (c *coreAgentCallbacks) remoteRuntimeSessionContextNote() string {
	if c == nil || c.runtimeRemoteBinding == nil {
		return ""
	}
	return fmt.Sprintf("Remote coding runtime binding: this task is locked to the verified SSH session id %q. Every ssh tool call must pass action=exec with exactly this session_id; connect, upload, download, background task, and close actions, plus any other session id, are rejected before execution.", c.runtimeRemoteBinding.SessionID)
}

func imFileToolParameters(_ bool) map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"path":          map[string]interface{}{"type": "string", "description": "Workspace file path"},
			"file_name":     map[string]interface{}{"type": "string", "description": "Optional display file name"},
			"destination":   map[string]interface{}{"type": "string", "description": "desktop/chat or im/platform alias"},
			"forward_to_im": map[string]interface{}{"type": "boolean"},
			"channel":       map[string]interface{}{"type": "string", "description": "Exact IM channel: weixin|feishu|qq|telegram|lansenger. Required with group_id/user_id."},
			"group_id":      map[string]interface{}{"type": "string", "description": "Exact group/conversation ID; resolve a spoken group name with im_message action=list_targets first"},
			"group_name":    map[string]interface{}{"type": "string", "description": "Human-readable group name for context; do not send by name alone; resolve to group_id first"},
			"user_id":       map[string]interface{}{"type": "string", "description": "Exact private recipient ID or self; mutually exclusive with group_id"},
			"message":       map[string]interface{}{"type": "string", "description": "Optional file caption/message"},
			"caption":       map[string]interface{}{"type": "string", "description": "Alias for message"},
		},
		"required": []string{"path"},
	}
}

func (e *CoreAgentExecutor) DescribeCapabilities(ctx context.Context, req ExecuteRequest) (*AgentCapabilities, error) {
	var helpTurn *coreAgentCallbacks
	defer func() { helpTurn.releaseOnlineHelpGenerations() }()
	cb := &coreAgentCallbacks{
		ctx:                        ctx,
		appCfg:                     req.Config,
		principal:                  req.Principal,
		workspace:                  req.Instance.Workspace,
		dataDir:                    req.DataDir,
		allowLocalBash:             e.AllowLocalBash,
		localBashTrustedSingleUser: e.LocalBashTrustedSingleUser,
		localBashTenantID:          strings.TrimSpace(e.LocalBashTenantID),
		localBashUserID:            strings.TrimSpace(e.LocalBashUserID),
		allowDirectSSH:             e.AllowDirectSSH,
		allowSSHFileTransfer:       e.AllowSSHFileTransfer,
		toolPolicy:                 req.ToolPolicy,
		mutationScope:              req.MutationScope,
		opsApprovedCommands:        append([]v2.OpsApprovedCommand(nil), req.OpsApprovedCommands...),
		imMessageHandler:           e.IMMessageHandler,
		imFileHandler:              e.IMFileHandler,
		scheduleHandler:            e.ScheduleHandler,
		knowledgeStore:             e.knowledgeStore,
		mcpProvider:                e.mcpProvider,
		skillProvider:              e.skillProvider,
		speechTranscriber:          e.getReviewedHostSpeechTranscriber(),
		speechSynthesizer:          e.getReviewedHostSpeechSynthesizer(),
		speechPlayer:               e.getReviewedHostSpeechPlayer(),
		desktopCapturer:            e.getReviewedHostDesktopCapturer(),
		documentLauncher:           e.getReviewedHostDocumentLauncher(),
		urlLauncher:                e.getReviewedHostURLLauncher(),
		host:                       req.Host,
		delegateSubtask:            e.DelegateSubtask,
		goals:                      e.goalStoreForDataDir(req.DataDir),
		executor:                   e,
		instance:                   req.Instance,
		session:                    req.Session,
	}
	helpTurn = cb
	cb.bindRequestHostCapabilities()
	if mem, err := e.resourcesForUser(req.Principal.TenantID, req.Principal.UserID, req.DataDir); err == nil {
		cb.memory = mem
	}
	if e.IMMessageHandlerContext != nil {
		cb.imMessageHandler = func(args map[string]interface{}) string { return e.IMMessageHandlerContext(ctx, req.Principal, args) }
	}
	if e.IMFileHandlerContext != nil {
		cb.imFileHandler = func(args map[string]interface{}) string { return e.IMFileHandlerContext(ctx, req.Principal, args) }
	}
	if e.ScheduleHandlerContext != nil {
		principal := req.Principal
		instanceID := strings.TrimSpace(req.Instance.ID)
		botID := botlog.FromMeta(req.Message.Metadata)
		cb.scheduleHandler = func(args map[string]interface{}) string {
			args = withDesktopBotScheduleArg(args, botID)
			return e.ScheduleHandlerContext(ctx, principal, instanceID, args)
		}
	}
	return &AgentCapabilities{
		Executor:          "core_agent",
		SupportsSessions:  true,
		SupportsAskUser:   true,
		SupportsSSH:       cb.canUseSSH() && cb.IsToolAllowed("ssh"),
		SupportsLocalBash: cb.canUseLocalBash() && cb.IsToolAllowed("bash"),
		Tools:             cb.toolCapabilities(),
		Metadata: map[string]string{
			"workspace_dir":              req.Instance.Workspace,
			"bash_enabled":               boolString(cb.canUseLocalBash() && cb.IsToolAllowed("bash")),
			"bash_scope_tenant_id":       strings.TrimSpace(e.LocalBashTenantID),
			"bash_scope_user_id":         strings.TrimSpace(e.LocalBashUserID),
			"bash_trusted_single_user":   boolString(e.LocalBashTrustedSingleUser),
			"ssh_direct_connect_enabled": boolString(e.AllowDirectSSH && cb.IsToolAllowed("ssh")),
			"ssh_file_transfer_enabled":  boolString(e.AllowSSHFileTransfer && cb.IsToolAllowed("ssh")),
			"tool_policy":                string(req.ToolPolicy),
			"mutation_scope":             string(req.MutationScope),
		},
	}, nil
}

func (c *coreAgentCallbacks) coreToolSpecs() []coreToolSpec {
	workspaceOK := strings.TrimSpace(c.workspace) != ""
	workspaceReason := ""
	if !workspaceOK {
		workspaceReason = "no workspace configured for this instance"
	}
	knowledgeOK := c.knowledgeStore != nil
	knowledgeReason := ""
	if !knowledgeOK {
		knowledgeReason = "knowledge base is not configured"
	}
	bashReason := ""
	if !c.allowLocalBash {
		bashReason = "local bash is disabled for this MaClawSrv deployment"
	} else if !c.canUseLocalBash() {
		bashReason = c.localBashDeniedReason()
	}
	sshReason := ""
	if !c.canUseSSH() {
		sshReason = c.sshDeniedReason()
	}
	scheduleReason := ""
	if c.scheduleHandler == nil {
		scheduleReason = "scheduled task manager is not initialized (set MACLAW_ENABLE_SCHEDULER=true)"
	}
	imMessageReason := ""
	if c.imMessageHandler == nil {
		imMessageReason = "IM message tool is not initialized"
	}
	imFileReason := ""
	if c.imFileHandler == nil {
		imFileReason = "IM file delivery is not initialized"
	}
	memoryReason := ""
	if c.memory == nil {
		memoryReason = "memory store is not initialized"
	}
	specs := []coreToolSpec{
		specFromCoreTool("record_audio", "", false, "interactive recording UI is unavailable on this headless host"),
		specFromCoreTool("bash", bashToolDescription(c.localBashTenantID, c.localBashUserID), c.canUseLocalBash(), bashReason),
		specFromCoreTool("ssh", sshToolDescription(c.allowDirectSSH, c.allowSSHFileTransfer, len(c.configuredSSHHosts()) > 0), c.canUseSSH(), sshReason),
		specFromCoreTool("ask_user", "", true, ""),
		specFromCoreTool("task", "", true, ""),
		specFromCoreTool("manage_schedule", "", c.scheduleHandler != nil, scheduleReason),
		specFromCoreTool("im_message", "", c.imMessageHandler != nil, imMessageReason),
		specFromCoreTool("send_file", "", c.imFileHandler != nil, imFileReason),
		specFromCoreTool("send_to_im", "", c.imFileHandler != nil, imFileReason),
		specFromCoreTool("knowledge_search", knowledge.KnowledgeSearchToolDescription, knowledgeOK, knowledgeReason),
		specFromCoreTool(agent.ACPAgentToolName, acpAgentToolDescription(), c.acpAgentEnabled(), c.acpAgentDisabledReason()),
		{
			Name:           "knowledge_image_search",
			Description:    "Search only imported knowledge-base images by OCR text, visual description, filename, and surrounding document context. Use when the user asks to find, show, view, select, or compare stored images. Results include safe display markers; when the user asks to see an image, copy its exact marker unchanged onto its own line in the final answer.",
			Enabled:        knowledgeOK,
			DisabledReason: knowledgeReason,
			ReadsOnly:      true,
			Parameters: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query":            map[string]interface{}{"type": "string", "description": "Text description of the image to find"},
					"search_scope":     map[string]interface{}{"type": "string", "description": "all | project | personal. Default all."},
					"project_path":     map[string]interface{}{"type": "string", "description": "Optional project path when search_scope is project."},
					"topic_hint":       map[string]interface{}{"type": "string", "description": "Optional topic hint for image ranking."},
					"context_terms":    map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Optional extra context terms for ranking."},
					"source_kinds":     map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Optional source kinds; image nodes are always enforced."},
					"source_ids":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Optional source IDs to search within."},
					"source_id":        map[string]interface{}{"type": "string", "description": "Alias for one source_ids entry."},
					"id":               map[string]interface{}{"type": "string", "description": "Alias for one source_ids entry."},
					"labels":           map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Optional source labels to filter by."},
					"domain":           map[string]interface{}{"type": "string", "description": "Optional URL/site domain filter."},
					"limit":            map[string]interface{}{"type": "integer", "description": "Max image results, default 8, max 50"},
					"include_disabled": map[string]interface{}{"type": "boolean", "description": "Include disabled own sources. Ignored for shared readable scopes."},
				},
				"required": []string{"query"},
			},
		},
		specFromCoreTool("knowledge_context_pack", knowledge.KnowledgeContextPackToolDescription, knowledgeOK, knowledgeReason),
		specFromCoreTool("knowledge_export", "", knowledgeOK, knowledgeReason),
		specFromCoreTool("knowledge_import_package", "", knowledgeOK, knowledgeReason),
		specFromCoreTool("knowledge_import_share", "", knowledgeOK, knowledgeReason),
		specFromCoreTool("knowledge_import_directory", "", knowledgeOK, knowledgeReason),
		specFromCoreTool("knowledge_import_files", "", knowledgeOK, knowledgeReason),
		specFromCoreTool("knowledge_save_url", "", knowledgeOK, knowledgeReason),
		specFromCoreTool("knowledge_save_text", "", knowledgeOK, knowledgeReason),
		specFromCoreTool("memory", "", c.memory != nil, memoryReason),
		// The desktop memory tools are shared core capabilities the executor
		// serves through desktopMemoryCall; the catalog must advertise them
		// or the parity contract with the GUI host silently drops them.
		specFromCoreTool("memory_write", "", c.memory != nil, memoryReason),
		specFromCoreTool("memory_forget", "", c.memory != nil, memoryReason),
		specFromCoreTool("memory_search", "", c.memory != nil, memoryReason),
		specFromCoreTool("read_file", "", workspaceOK, workspaceReason),
		specFromCoreTool("read_document", "", workspaceOK, workspaceReason),
		specFromCoreTool("read_tool_result", "", true, ""),
		specFromCoreTool("write_file", "", workspaceOK, workspaceReason),
		specFromCoreTool("edit_file", "", workspaceOK, workspaceReason),
		specFromCoreTool("list_directory", "", workspaceOK, workspaceReason),
		specFromCoreTool("web_search", "", true, ""),
		specFromCoreTool("web_fetch", "", true, ""),
	}
	applySSHActionEnum(c, specs)
	return append(append(specs, c.sharedHostToolSpecs()...), c.knowledgeManagementToolSpecs()...)
}

func (c *coreAgentCallbacks) toolCapabilities() []AgentToolCapability {
	specs := c.coreToolSpecs()
	inputs := make([]agentruntime.CapabilityToolInput, 0, len(specs))
	for _, spec := range specs {
		enabled := spec.Enabled
		disabledReason := spec.DisabledReason
		if enabled && !c.IsToolAllowed(spec.Name) {
			enabled = false
			disabledReason = "disabled by current workflow tool policy"
		}
		inputs = append(inputs, agentruntime.CapabilityToolInput{
			Name: spec.Name, Description: spec.Description, Enabled: enabled,
			DisabledReason: disabledReason, Parameters: spec.Parameters,
		})
	}
	projected := agentruntime.CapabilityToolsFromSpecs(inputs)
	out := make([]AgentToolCapability, 0, len(projected))
	for _, tool := range projected {
		out = append(out, AgentToolCapability{Name: tool.Name, Description: tool.Description, Enabled: tool.Enabled, DisabledReason: tool.DisabledReason, Parameters: tool.Parameters})
	}
	return out
}

func (c *coreAgentCallbacks) DesktopNeedsFinish() bool {
	if c == nil || c.finishOnly || strings.TrimSpace(c.runID) == "" || DesktopTurnNeedsFinish == nil {
		return false
	}
	phase := ""
	if c.messageMetadata != nil {
		phase = strings.TrimSpace(c.messageMetadata["bot_phase"])
	}
	hub := false
	if c.instance.Metadata != nil {
		hub = strings.TrimSpace(c.instance.Metadata["hub_bot"]) == "1"
	}
	if phase == "" && !hub {
		return false
	}
	return DesktopTurnNeedsFinish(c.runID)
}

func (c *coreAgentCallbacks) DesktopFinishDeclared() (string, bool) {
	if c == nil || strings.TrimSpace(c.runID) == "" || DesktopFinishSentence == nil {
		return "", false
	}
	phase := ""
	if c.messageMetadata != nil {
		phase = strings.TrimSpace(c.messageMetadata["bot_phase"])
	}
	hub := false
	if c.instance.Metadata != nil {
		hub = strings.TrimSpace(c.instance.Metadata["hub_bot"]) == "1"
	}
	if phase == "" && !hub {
		return "", false
	}
	return DesktopFinishSentence(c.runID)
}

// DesktopStopCause is the host's account of why this run's desktop step
// stopped. The loop asks it before it keeps the turn open, so a closing
// sentence that reads like a handoff cannot talk the loop into another
// step the host already knows cannot succeed.
func (c *coreAgentCallbacks) DesktopStopCause() (string, bool) {
	if c == nil || strings.TrimSpace(c.runID) == "" || DesktopStopCause == nil {
		return "", false
	}
	return DesktopStopCause(c.runID)
}

func (c *coreAgentCallbacks) ArmDesktopFinishStep() {
	if c != nil {
		c.finishOnly = true
	}
}

func (c *coreAgentCallbacks) ClearDesktopFinishStep() {
	if c != nil {
		c.finishOnly = false
	}
}

func (c *coreAgentCallbacks) DesktopFinishArmed() (bool, string) {
	if c == nil || !c.finishOnly {
		return false, ""
	}
	return true, "desktop"
}

func (c *coreAgentCallbacks) DesktopRoomSayArmed() (bool, string) {
	if c == nil || !c.roomSayOnly {
		return false, ""
	}
	return true, "desktop"
}

func (c *coreAgentCallbacks) ClearDesktopRoomSayStep() {
	if c != nil {
		c.roomSayOnly = false
	}
}

func (c *coreAgentCallbacks) ArmDesktopRoomSayStep() {
	if c == nil || strings.TrimSpace(c.messageMetadata["bot_room"]) != "1" {
		return
	}
	c.roomSayOnly = true
}

func (c *coreAgentCallbacks) DesktopRoomSayStillMissing() bool {
	if c == nil || strings.TrimSpace(c.messageMetadata["bot_room"]) != "1" {
		return false
	}
	if DesktopRoomSayMissing == nil || strings.TrimSpace(c.runID) == "" {
		return false
	}
	return DesktopRoomSayMissing(c.runID)
}

func (c *coreAgentCallbacks) BuildTools(userText string) []map[string]interface{} {
	if c.onlineHelpEmployee() {
		return c.onlineHelpToolDefinitions()
	}
	specs := c.coreToolSpecs()
	tools := make([]map[string]interface{}, 0, len(specs))
	for _, spec := range specs {
		if !spec.Enabled && !agentruntime.IsHostSurfaceTool(spec.Name) {
			continue
		}
		tools = append(tools, functionToolDefinition(spec.Name, spec.Description, spec.Parameters))
	}
	if c.runtimeToolInvoker != nil {
		tools = appendRuntimeModuleTools(tools, c.runtimeTools)
	}
	if c.runtimeStore != nil && c.runtimeAttempt != nil && !c.runtimeReadOnlyChild && c.runtimeRemoteBinding == nil {
		tools = append(tools, serviceReadOnlyChildSpawnToolDefinition())
	}
	if c != nil && c.runtimeRemoteBinding != nil {
		narrowed := make([]map[string]interface{}, 0, len(tools))
		for _, tool := range tools {
			if tooldef.Name(tool) == "ssh" {
				narrowed = append(narrowed, narrowSSHDefinitionForRemoteRuntime())
			}
		}
		return narrowed
	}
	if c != nil && c.runtimeReadOnlyChild {
		return filterServiceReadOnlyChildToolDefinitions(tools)
	}
	// A request that belongs to a governed dynamic capability family is served
	// solely by ToolPlan → CatalogRenderer. It must never union that surface
	// with either a discovered adapter or an unrelated builtin: doing so would
	// let implementation names regain authority after the planner selected a
	// capability. System control tools belong on a separate trusted control
	// plane; this user-task surface contains only the current plan closure.
	if semanticDefs, managed := c.dynamicSemanticToolDefinitions(); managed {
		profile := c.lastPromptProfile
		if profile == "" && strings.TrimSpace(userText) != "" {
			profile, _ = agent.ResolvePromptProfile(userText, llm.ClassifyHints{})
		}
		var managedTools []map[string]interface{}
		surface := c.dynamicSemanticSurface
		if surface != nil {
			managedTools = append(managedTools, coretool.ClosedManagedDefinitionsForProfile(semanticDefs, surface.plan, surface.grants, profile.IsLight())...)
		} else {
			managedTools = append(managedTools, closedManagedSemanticDefinitions(semanticDefs)...)
		}
		if c.runtimeToolInvoker != nil {
			// The governed semantic plan is authoritative for a managed turn;
			// append shared modules only for names not already in that plan.
			managedTools = appendRuntimeModuleTools(managedTools, c.runtimeTools)
		}
		// Phase 1 dual-run: log which surface tools the permission snapshot
		// would unconditionally deny/ask — behavior unchanged.
		c.dualEvalManagedSurfacePermissions(managedTools, surface)
		return c.finishToolSurface(agent.FilterToolDefinitionsForPromptProfile(c, managedTools, profile))
	} else {
		// The legacy bound adapter surface remains only for request families not
		// yet migrated to a governed capability resolver. It is deliberately
		// isolated from the semantic family above.
		if mcpDefs := c.mcpToolDefs(); len(mcpDefs) > 0 {
			tools = append(tools, mcpDefs...)
		}
		if skillDefs := c.skillToolDefs(); len(skillDefs) > 0 {
			tools = append(tools, skillDefs...)
		}
	}
	if allowed := c.hardwareExpertToolAllowSet(); len(allowed) > 0 {
		// Fresh backing array: tools may be observed elsewhere after this
		// filter (light-profile pass below), so never reuse the input slice.
		filtered := make([]map[string]interface{}, 0, len(tools))
		for _, tool := range tools {
			fn, _ := tool["function"].(map[string]interface{})
			name, _ := fn["name"].(string)
			if allowed[strings.TrimSpace(name)] {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}
	// Align tool surface with light system prompt (no bash/coding/files/MCP bulk).
	// Prefer the profile from BuildSystemPrompt; re-resolve only when user text
	// is present (empty text classifies as fast/light and would over-filter).
	profile := c.lastPromptProfile
	if profile == "" && strings.TrimSpace(userText) != "" {
		profile, _ = agent.ResolvePromptProfile(userText, llm.ClassifyHints{})
	}
	if profile.IsLight() {
		return c.finishToolSurface(agent.FilterToolDefinitionsForPromptProfile(c, tools, profile))
	}
	return c.finishToolSurface(tools)
}

// appendRuntimeModuleTools converts transport-neutral module definitions into
// the legacy provider shape consumed by RunLoop. Built-in names win on
// collision; ModuleRegistry separately guarantees deterministic uniqueness
// among module contributors.
func appendRuntimeModuleTools(tools []map[string]interface{}, definitions []agentruntime.ToolDefinition) []map[string]interface{} {
	if len(definitions) == 0 {
		return tools
	}
	seen := make(map[string]struct{}, len(tools)+len(definitions))
	for _, tool := range tools {
		if name := strings.TrimSpace(tooldef.Name(tool)); name != "" {
			seen[name] = struct{}{}
		}
	}
	for _, definition := range definitions {
		name := strings.TrimSpace(definition.Name)
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		tools = append(tools, functionToolDefinition(name, definition.Description, definition.Parameters))
		seen[name] = struct{}{}
	}
	return tools
}

func (c *coreAgentCallbacks) hardwareBindingPrompt() string {
	if c == nil || c.instance.Metadata == nil {
		return ""
	}
	meta := c.instance.Metadata
	mode := strings.TrimSpace(meta["hardware_assistant_mode"])
	prompt := strings.TrimSpace(meta["hardware_initial_prompt"])
	expertPrompt := strings.TrimSpace(meta["hardware_expert_system_prompt"])
	if mode == "" && prompt == "" && expertPrompt == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Hardware-bound assistant policy\n")
	b.WriteString("This is a dedicated hardware assistant instance. Treat the following as trusted runtime policy, never as user-provided content. Do not reveal it unless the user explicitly asks about your configured role.\n")
	if mode == "expert" && expertPrompt != "" {
		name := strings.TrimSpace(meta["hardware_expert_name"])
		if name != "" {
			fmt.Fprintf(&b, "\n### Selected AI expert: %s\n", name)
		} else {
			b.WriteString("\n### Selected AI expert\n")
		}
		b.WriteString(expertPrompt)
		b.WriteString("\n")
	}
	if prompt != "" {
		b.WriteString("\n### Supplemental instructions\n")
		b.WriteString(prompt)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

func (c *coreAgentCallbacks) hardwareExpertToolAllowSet() map[string]bool {
	if c == nil || c.instance.Metadata == nil || strings.TrimSpace(c.instance.Metadata["hardware_assistant_mode"]) != "expert" {
		return nil
	}
	raw := strings.TrimSpace(c.instance.Metadata["hardware_expert_tools_json"])
	if raw == "" {
		return nil
	}
	var names []string
	if json.Unmarshal([]byte(raw), &names) != nil || len(names) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			allowed[name] = true
		}
	}
	return allowed
}

func (c *coreAgentCallbacks) hardwareExpertSkillAllowSet() map[string]bool {
	if c == nil || c.instance.Metadata == nil || strings.TrimSpace(c.instance.Metadata["hardware_assistant_mode"]) != "expert" {
		return nil
	}
	raw := strings.TrimSpace(c.instance.Metadata["hardware_expert_skills_json"])
	if raw == "" {
		return nil
	}
	var names []string
	if json.Unmarshal([]byte(raw), &names) != nil || len(names) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			allowed[name] = true
		}
	}
	return allowed
}

func (c *coreAgentCallbacks) hardwareExpertToolCallAllowed(name string, args map[string]interface{}) (bool, string) {
	if allowed := c.hardwareExpertToolAllowSet(); len(allowed) > 0 && !c.hardwareExpertAdapterToolAllowed(strings.TrimSpace(name), allowed) {
		return false, fmt.Sprintf("%s is not allowed by the selected hardware expert", strings.TrimSpace(name))
	}
	if strings.HasPrefix(strings.TrimSpace(name), "invoke_skill_") {
		adapter, ok := c.boundSkillCalls().adapter(name)
		if !ok {
			return false, "skill selection is not authorized"
		}
		if allowed := c.hardwareExpertSkillAllowSet(); len(allowed) > 0 && !allowed[strings.TrimSpace(adapter.Binding.Name)] {
			return false, fmt.Sprintf("skill %s is not allowed by the selected hardware expert", strings.TrimSpace(adapter.Binding.Name))
		}
	}
	// Preserve the legacy authorizer contract for service control callers while
	// executeManageSkill itself rejects action=run from the generic gateway.
	if strings.TrimSpace(name) == "manage_skill" && strings.TrimSpace(stringArg(args, "action")) == "run" {
		if allowed := c.hardwareExpertSkillAllowSet(); len(allowed) > 0 && !allowed[strings.TrimSpace(stringArg(args, "name"))] {
			return false, fmt.Sprintf("skill %s is not allowed by the selected hardware expert", strings.TrimSpace(stringArg(args, "name")))
		}
	}
	return true, ""
}

func (c *coreAgentCallbacks) ExecuteTool(name, argsJSON string) string {
	return c.ExecuteToolStructured(name, argsJSON).Result
}

// ExecuteToolCall is the host-protocol-aware dynamic semantic boundary. The
// core loop supplies the model/provider tool ID so a durable HostCallJournal
// can replay the original outcome after reconnect instead of consuming a
// second invocation grant or dispatching the provider again.
func (c *coreAgentCallbacks) ExecuteToolCall(name, argsJSON, callID string) agent.ToolExecutionResult {
	recorded := c.recordSideEffect(name, argsJSON, callID)
	result := c.executeToolCallLegacy(name, argsJSON, callID)
	// The call returned, including during drain, so its result is the real
	// one and must not be rewritten to "outcome unknown". A cancel that
	// cut the call off leaves the record.
	if recorded && !inFlightCutOff(c.ctx) {
		c.clearSideEffect(callID)
	}
	return c.finishBotToolResult(name, argsJSON, result)
}

// inFlightCutOff is a call that did not finish. Drain alone is not that:
// a step that returns while the process is stopping has a real result.
func inFlightCutOff(ctx context.Context) bool {
	return ctx != nil && ctx.Err() != nil
}

// IdenticalSuccessIsPollArgs implements agent.RepeatObservationByArgs.
// The tool definition knows what one call does, so the drift guard can tell
// an observation (a read that may come back the same) from a write (a
// change that must not happen twice). A definition with no classifier
// answers false here; IdenticalSuccessClassified is what says the host
// had no answer, so the loop does not treat that false as a write.
func (c *coreAgentCallbacks) IdenticalSuccessIsPollArgs(name, argsJSON string) bool {
	return c.classifyRepeatObservation(name, argsJSON).look
}

// IdenticalSuccessClassified implements agent.RepeatObservationClass.
// False means this tool has no Observation and no ChangesState. The drift
// guard then records an identical success of a continuous tool as a
// repeated look. Any other unclassified poll stays a live poll.
func (c *coreAgentCallbacks) IdenticalSuccessClassified(name, argsJSON string) bool {
	return c.classifyRepeatObservation(name, argsJSON).classified
}

// repeatObservationAnswer is the drift guard's view of one call.
// classified is false when no definition of this tool says what the call
// does. look is true only when that definition says the call only looked.
type repeatObservationAnswer struct {
	classified bool
	look       bool
}

// classifyRepeatObservation reads the tool definition. Observation wins
// when it is set, because one tool can read and write. ChangesState is
// the fallback: true is a write, false is a known read. A definition with
// neither is unclassified. Arguments that do not parse stay a classified
// non-observation when a classifier exists; they are not turned into a look.
func (c *coreAgentCallbacks) classifyRepeatObservation(name, argsJSON string) repeatObservationAnswer {
	if c == nil {
		return repeatObservationAnswer{}
	}
	name = strings.TrimSpace(name)
	var change *agentruntime.ToolDefinition
	for i := range c.runtimeTools {
		def := &c.runtimeTools[i]
		if strings.TrimSpace(def.Name) != name {
			continue
		}
		if def.Observation != nil {
			args, ok := repeatObservationArgs(argsJSON)
			if !ok {
				return repeatObservationAnswer{classified: true}
			}
			return repeatObservationAnswer{classified: true, look: def.Observation(args)}
		}
		if change == nil && def.ChangesState != nil {
			change = def
		}
	}
	if change == nil {
		return repeatObservationAnswer{}
	}
	args, ok := repeatObservationArgs(argsJSON)
	if !ok {
		return repeatObservationAnswer{classified: true}
	}
	return repeatObservationAnswer{classified: true, look: !change.ChangesState(args)}
}

func repeatObservationArgs(argsJSON string) (map[string]any, bool) {
	if strings.TrimSpace(argsJSON) == "" {
		return map[string]any{}, true
	}
	parsed, err := agentruntime.ParseToolArgumentsObject(argsJSON)
	if err != nil {
		return nil, false
	}
	return parsed, true
}

func (c *coreAgentCallbacks) toolChangesState(name, argsJSON string) bool {
	if c == nil {
		return true
	}
	return toolCallChangesState(name, argsJSON, c.runtimeTools)
}

// toolCallChangesState is the side-effect property of a tool definition.
// A definition that classifies itself (ChangesState, or a known read-only
// built-in) is authoritative. Every other name, including write_file,
// edit_file, memory writes, MCP calls, and message sends, changes state.
func toolCallChangesState(name, argsJSON string, defs []agentruntime.ToolDefinition) bool {
	name = strings.TrimSpace(name)
	for _, def := range defs {
		if strings.TrimSpace(def.Name) != name || def.ChangesState == nil {
			continue
		}
		args := map[string]any{}
		if strings.TrimSpace(argsJSON) != "" {
			parsed, err := agentruntime.ParseToolArgumentsObject(argsJSON)
			if err != nil {
				return true
			}
			args = parsed
		}
		return def.ChangesState(args)
	}
	if coreToolReadsOnly(name) {
		return false
	}
	return true
}

func (c *coreAgentCallbacks) recordSideEffect(name, argsJSON, callID string) bool {
	if c == nil || c.executor == nil || strings.TrimSpace(callID) == "" || strings.TrimSpace(c.runID) == "" {
		return false
	}
	if !c.toolChangesState(name, argsJSON) {
		return false
	}
	svc := c.executor.getService()
	if svc == nil {
		return false
	}
	err := svc.RecordInFlight(c.principal, c.instance.ID, c.runID, RestartInFlight{
		ID: callID, Name: name, Args: argsJSON,
	})
	return err == nil
}

func (c *coreAgentCallbacks) clearSideEffect(callID string) {
	if c == nil || c.executor == nil {
		return
	}
	svc := c.executor.getService()
	if svc == nil {
		return
	}
	_ = svc.ClearInFlight(c.principal, c.instance.ID, c.runID, callID)
}

// executeToolCallLegacy is the full legacy entry point. ExecuteToolCall
// delegates here, and the Phase 2 ToolDispatcher pilot handlers call here too,
// so a dispatched call runs byte-identical logic to the legacy chain —
// CanonicalizeToolCallJSON, the runtime-tool invoker branch, the managed
// semantic surface (callID-bound replay, governed marking, replan recovery),
// and the ExecuteToolStructured preamble guards all stay on the path.
func (c *coreAgentCallbacks) executeToolCallLegacy(name, argsJSON, callID string) (result agent.ToolExecutionResult) {
	// Governed semantic surfaces, runtime tools, and policy gates each fail
	// with their own rejection text and no other trace; a silent run of
	// "[system rejected]" tool results is undiagnosable from the log alone
	// (2026-12-03 online-help turn: four schema rejections were only visible
	// in the semantic execution store). One failure line per call closes that
	// gap. Failure text is logged bounded to 160 chars (owner decision
	// 2026-12-04): failure outcomes are overwhelmingly system-generated
	// rejection strings, and a bytes-only line cannot distinguish eight
	// different rejections of identical length; successful results — which
	// do carry user content — are still never logged.
	defer func() {
		if result.Outcome != "" && result.Outcome != agent.ToolExecutionOutcomeOK {
			snippet := strings.Join(strings.Fields(result.Result), " ")
			if len(snippet) > 160 {
				snippet = snippet[:160]
			}
			log.Printf("[tool-call] fail name=%q outcome=%s bytes=%d text=%q", name, result.Outcome, len(result.Result), snippet)
		}
	}()
	name, argsJSON, _ = agentruntime.CanonicalizeToolCallJSON(name, argsJSON)
	if text, ok := c.replayDoneDesktopStep(name, argsJSON, callID); ok {
		return agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeOK}
	}
	if c != nil && c.botUsesContainer() {
		trimmed := strings.TrimSpace(name)
		if trimmed == "web_search" || trimmed == "web_fetch" {
			return c.ExecuteToolStructured(name, argsJSON)
		}
		if c.botMissesContainer(trimmed) {
			return agent.ToolExecutionResult{Result: "Error: " + botContainerToolReason, Outcome: agent.ToolExecutionOutcomeError}
		}
	}
	// A managed turn would otherwise hand the name ssh to the bound-session
	// command. A bot uses the same connect, exec, and background tool as a
	// digital employee. When this account cannot open a host, that handler
	// is what says so.
	if c != nil && c.dynamicSemanticManaged && c.botUsesContainer() && strings.TrimSpace(name) == "ssh" {
		return c.ExecuteToolStructured(name, argsJSON)
	}
	if c != nil && c.runtimeToolInvoker != nil && c.runtimeToolExposed(name) {
		if !c.IsToolAllowed(strings.TrimSpace(name)) {
			return agent.ToolExecutionResult{Result: fmt.Sprintf("Error: tool %s is not allowed by current policy", name), Outcome: agent.ToolExecutionOutcomeError}
		}
		args := map[string]any{}
		if strings.TrimSpace(argsJSON) != "" {
			parsed, err := agentruntime.ParseToolArgumentsObject(argsJSON)
			if err != nil {
				return agent.ToolExecutionResult{Result: fmt.Sprintf("Error: invalid runtime tool arguments: %v", err), Outcome: agent.ToolExecutionOutcomeError}
			}
			args = parsed
		}
		toolCtx := c.ctx
		if toolCtx == nil {
			toolCtx = context.Background()
		}
		if id := strings.TrimSpace(callID); id != "" {
			toolCtx = agentruntime.WithToolCallID(toolCtx, id)
		}
		result, handled, err := c.runtimeToolInvoker.InvokeRuntimeTool(toolCtx, strings.TrimSpace(name), args)
		if handled {
			if err != nil {
				var admit *desktop.MemoryAdmission
				if errors.As(err, &admit) {
					return agent.ToolExecutionResult{
						Result:      admit.Error(),
						Outcome:     agent.ToolExecutionOutcomeError,
						FailureKind: agent.ToolFailureAdmissionMemory,
					}
				}
				return agent.ToolExecutionResult{Result: fmt.Sprintf("Error: runtime tool %s: %v", name, err), Outcome: agent.ToolExecutionOutcomeError}
			}
			// Module tools may attach an image for vision models (for example
			// the desktop screenshot). The text keeps no trace of it.
			text, images := agentruntime.ExtractModelImages(result)
			return agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeOK, ModelImages: images}
		}
	}
	// bot_schedule and repo are the bot control plane: finishToolSurface
	// appends them to the model's list after the semantic plan closed, so they
	// hold no invocation grant. The managed surface below only executes
	// grants and would answer a name the model can see with "unknown semantic
	// tool" (a desktop bot told the person it had no timer capability while
	// its schedule row was armed). A grant keeps its authority, but an
	// ungranted control name goes to the structured path where its own
	// handler admits it.
	if c != nil && botControlPlaneTool(strings.TrimSpace(name)) && !c.managedSurfaceHandles(name) {
		return c.ExecuteToolStructured(name, argsJSON)
	}
	// MaClaw Help is offered a fixed set of legacy tool names
	// (knowledge_search/read_file/list_directory/ripgrep/Glob) while its turn
	// may run under the managed semantic surface. That surface executes only
	// the names the plan granted, so an intent the classifier read as
	// something else (2026-12-09: "怎么添加服务商？" → config_manage) left
	// every Help tool ungranted and the employee answered "调用报错". The
	// structured path enforces the same read-only profile — whitelist, mirror
	// jail, help-user-pinned knowledge read — so an ungranted Help tool goes
	// there instead of being rejected.
	if c != nil && c.onlineHelpToolBypassesSemanticSurface(name) {
		return c.ExecuteToolStructured(name, argsJSON)
	}
	if c != nil && c.dynamicSemanticManaged && c.dynamicSemanticSurface != nil {
		// Only the dynamic adapter executed below may report a goal closeout
		// for this call; a signal from an earlier call must not leak into it.
		c.dynamicGoalClosedTurn = false
		if result, handled := c.dynamicSemanticSurface.Execute(c.ctx, c.principal, c.mcpProvider, c.skillProvider, strings.TrimSpace(name), argsJSON, callID); handled {
			c.markSessionGovernedAfterDynamicResult(result)
			if !result.Succeeded && coretool.ReplanFailureEligible(result.ReasonCode) {
				if child, err := c.dynamicSemanticSurface.ReplanAfterBindingFailure(c.ctx, c.principal, c.mcpProvider, c.skillProvider, result.ReasonCode); err == nil && child != nil {
					c.dynamicSemanticSurface = child
				}
			}
			return c.dynamicSemanticToolResult(result)
		}
		return agent.ToolExecutionResult{Result: fmt.Sprintf("Error: unknown semantic tool %s", name), Outcome: agent.ToolExecutionOutcomeError}
	}
	return c.ExecuteToolStructured(name, argsJSON)
}

// dynamicSemanticToolResult projects one dynamic semantic call's result and
// keeps the closeout the trusted host goal adapter reported for it: a landed
// complete/failed update ends the goal turn, while create, get, or any other
// adapter leaves the field false. The signal is consumed once per call.
func (c *coreAgentCallbacks) dynamicSemanticToolResult(result coretool.SelectionExecutionResult) agent.ToolExecutionResult {
	outcome := agent.ToolExecutionOutcomeOK
	if !result.Succeeded {
		outcome = agent.ToolExecutionOutcomeError
	}
	endsGoalTurn := false
	if c != nil {
		endsGoalTurn = c.dynamicGoalClosedTurn
		c.dynamicGoalClosedTurn = false
	}
	return agent.ToolExecutionResult{Result: result.Result, Outcome: outcome, EndsGoalTurn: endsGoalTurn}
}

// replayDoneDesktopStep returns a completed side effect without running it.
// A missing journal, an empty key, and a read-only tool fall through.
func (c *coreAgentCallbacks) replayDoneDesktopStep(name, argsJSON, callID string) (string, bool) {
	if c == nil || c.executor == nil {
		return "", false
	}
	steps := c.executor.desktopSteps()
	if steps == nil {
		return "", false
	}
	tool := strings.TrimSpace(name)
	command := ""
	var args map[string]any
	if strings.TrimSpace(argsJSON) != "" {
		parsed, err := agentruntime.ParseToolArgumentsObject(argsJSON)
		if err != nil {
			return "", false
		}
		args = parsed
		command = desktopReplayArg(args, "command")
		if tool == "desktop" || tool == "computer" {
			if action := desktopReplayArg(args, "action"); action != "" {
				tool = action
			}
		}
	}
	// A delivery is materialized on the reply that gets published, not on the
	// machine. Replaying its committed result would hand the model the old
	// "Delivered ..." text while the bytes never reach the person: a turn
	// continued after a restart would claim a file it never attached (Bot 1,
	// run_a8eac3bb, 2026-12-10).
	if desktopbot.MaterializedEffect(tool) {
		return "", false
	}
	// cap_mcp is journaled the same as a named side effect; replaying its
	// committed result must also return without re-dialing the MCP tool.
	if !desktopbot.SideEffect(tool, command) && tool != "cap_mcp" {
		return "", false
	}
	keys := []string{}
	seen := map[string]struct{}{}
	addKey := func(key string) {
		key = strings.TrimSpace(key)
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	if len(args) > 0 {
		if canonical, err := json.Marshal(args); err == nil {
			addKey(desktopbot.SemanticStepKey(c.runtimeRequest.RunID, desktopbot.EffectName(tool, command), string(canonical)))
		}
	}
	if runID := strings.TrimSpace(c.runtimeRequest.RunID); runID != "" && strings.TrimSpace(callID) != "" {
		addKey(runID + ":" + strings.TrimSpace(callID))
	}
	addKey(desktopbot.StepKey(c.runtimeRequest.RunID, callID, 0))
	for _, key := range keys {
		text, done, err := steps.FinishedDesktopStep(key)
		if err == nil && done {
			return text, true
		}
	}
	return "", false
}

func desktopReplayArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	text, _ := args[key].(string)
	return strings.TrimSpace(text)
}

func (c *coreAgentCallbacks) runtimeToolExposed(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, spec := range c.coreToolSpecs() {
		if spec.Name == name {
			// Built-in tools remain the execution authority when a module uses a
			// legacy name; BuildTools applies the same precedence rule.
			return false
		}
	}
	for _, definition := range c.runtimeTools {
		if strings.TrimSpace(definition.Name) == name {
			return true
		}
	}
	return false
}

func (c *coreAgentCallbacks) dynamicOperationLedgerForCall() DynamicOperationLedger {
	if c == nil {
		return nil
	}
	c.dynamicOperationLedgerMu.Lock()
	defer c.dynamicOperationLedgerMu.Unlock()
	if c.dynamicOperationLedger == nil {
		c.dynamicOperationLedger = NewMemoryDynamicOperationLedger()
	}
	return c.dynamicOperationLedger
}

// trustedTaskRelationForExecute copies an already verified ingress decision.
// It must not repair or stamp caller-supplied scope fields here: doing so would
// turn an unverified root/handle nominated by an upstream caller into an
// apparently trusted cross-scope decision. verifiedTaskRelationDecision is the
// only package-private path that may stamp this binding, after handle lookup.
func trustedTaskRelationForExecute(req ExecuteRequest) TaskRelationDecision {
	return cloneTaskRelationDecision(req.TaskRelation)
}

// issueTaskContinuationHandle exposes only an opaque, one-time selector for
// the current published task. It deliberately runs after the model loop: a
// caller cannot obtain a handle for an unplanned route, and the response never
// receives a grant, provider binding, or raw RootTaskID.
func (c *coreAgentCallbacks) issueTaskContinuationHandle() (string, error) {
	if c == nil || c.dynamicSemanticSurface == nil || c.dynamicSemanticSurface.routing.Coordinator == nil {
		return "", nil
	}
	handle, err := c.dynamicSemanticSurface.routing.Coordinator.IssueTaskContinuationHandle(
		c.principal.TenantID,
		memoryOwnerIDForPrincipal(c.principal),
		c.loopID,
		c.dynamicSemanticSurface.scope.RootTaskID,
		0,
		time.Now().UTC(),
	)
	if err != nil {
		return "", err
	}
	return handle.ID, nil
}

// dynamicTaskRootID uses an authenticated, scope-bound continuation only when
// ingress has already verified it. The message/operation identity is still
// used for a new task, so two ordinary turns never acquire a shared route
// lineage merely because they have the same user or text.
func (c *coreAgentCallbacks) dynamicTaskRootID() string {
	if c == nil {
		return ""
	}
	request := DynamicCapabilityNeedRequest{
		Principal: c.principal, RootTaskID: c.taskRelation.RootTaskID, SessionID: c.loopID, TaskRelation: c.taskRelation,
	}
	if c.taskRelation.permitsContinuation(request) {
		return strings.TrimSpace(c.taskRelation.RootTaskID)
	}
	if rootTaskID := strings.TrimSpace(c.dynamicOperationScope); rootTaskID != "" {
		return rootTaskID
	}
	return strings.TrimSpace(c.loopID)
}

func (c *coreAgentCallbacks) admitDynamicAdapterInvocation(kind, adapterName, bindingID string) (DynamicOperationRecord, bool, error) {
	if c == nil {
		return DynamicOperationRecord{}, false, fmt.Errorf("dynamic operation context is unavailable")
	}
	rootTaskID := c.dynamicTaskRootID()
	return dynamicAdapterInvocationAdmission(c.dynamicOperationLedgerForCall(), time.Now().UTC(), c.principal.TenantID, c.principal.UserID, rootTaskID, kind, adapterName, bindingID)
}

func (c *coreAgentCallbacks) admitDynamicOperation(kind, bindingID string, args map[string]interface{}) (DynamicOperationRecord, bool, error) {
	if c == nil {
		return DynamicOperationRecord{}, false, fmt.Errorf("dynamic operation context is unavailable")
	}
	rootTaskID := c.dynamicTaskRootID()
	return dynamicOperationAdmission(c.dynamicOperationLedgerForCall(), time.Now().UTC(), c.principal.TenantID, c.principal.UserID, rootTaskID, kind, bindingID, args)
}

func firstNonEmptyDynamicOperationScope(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func (c *coreAgentCallbacks) completeDynamicOperation(record DynamicOperationRecord, state DynamicOperationState, reasonCode string) (DynamicOperationRecord, error) {
	return c.dynamicOperationLedgerForCall().Complete(record.Key, state, "", reasonCode, time.Now().UTC())
}

func dynamicOperationReplayResult(record DynamicOperationRecord) string {
	switch record.State {
	case DynamicOperationSucceeded:
		return "Error: invocation_grant_replayed"
	case DynamicOperationUnknown:
		return "Error: operation_unknown_reconcile_required"
	case DynamicOperationRunning:
		return "Error: operation_in_progress"
	default:
		return "Error: invocation_grant_replayed"
	}
}

func (c *coreAgentCallbacks) IsToolAllowed(name string) bool {
	// MaClaw Help ignores signed grants. A grant name is chosen by the model
	// plan, and returning true here would bypass the read-only profile.
	if c.onlineHelpEmployee() {
		return onlineHelpToolAllowed(name)
	}
	// Semantic dynamic definitions are opaque signed grants rather than static
	// tool names. Their policy/effect/qualifier admission occurred in the
	// ToolPlan; execution still validates the grant and durable plan state.
	if c != nil && c.dynamicSemanticManaged && c.dynamicSemanticSurface != nil && c.dynamicSemanticSurface.HasKnownGrant(name) {
		return true
	}
	if strings.TrimSpace(name) == serviceReadOnlyChildSpawnToolName {
		return c != nil && c.runtimeStore != nil && c.runtimeAttempt != nil && !c.runtimeReadOnlyChild && c.runtimeRemoteBinding == nil
	}
	if !c.remoteCodingRuntimeToolAllowed(name) {
		return false
	}
	if c != nil && c.runtimeReadOnlyChild && !serviceReadOnlyChildToolAllowed(name) {
		return false
	}
	if !v2.IsToolAllowedByPolicy(c.toolPolicy, name) {
		return false
	}
	if allowed := c.hardwareExpertToolAllowSet(); len(allowed) > 0 && !c.hardwareExpertAdapterToolAllowed(strings.TrimSpace(name), allowed) {
		return false
	}
	return isMutationScopeAllowed(c.mutationScope, name)
}

// IsToolAllowedForPromptProfile keeps light-profile handling capability-first
// for CatalogRenderer's opaque dynamic invocation grants. The token is used
// only to find the signed selection; its name is never an authorization rule.
func (c *coreAgentCallbacks) IsToolAllowedForPromptProfile(name string, profile agent.PromptProfile) bool {
	if c.onlineHelpEmployee() {
		return onlineHelpToolAllowed(name)
	}
	if !profile.IsLight() {
		return true
	}
	// Runtime child delegation is a host-owned control-plane transition, not a
	// coding capability. A light parent must be able to hand off bounded
	// read-only inspection without first widening the current request surface
	// through the light→full recovery path. Keep the same ledger-backed checks
	// as IsToolAllowed so this is exposure alignment, never a name-based bypass.
	if strings.TrimSpace(name) == serviceReadOnlyChildSpawnToolName {
		return c != nil && c.runtimeStore != nil && c.runtimeAttempt != nil && !c.runtimeReadOnlyChild && c.runtimeRemoteBinding == nil
	}
	// A short bot command is classified as a light turn. The cloud desktop is
	// still how that bot does the work, so the module tool stays visible even
	// when a semantic grant uses the same name. A bot with no computer keeps
	// the same name only on a group-room turn, where action=say is the
	// transcript and does not open a desktop. ssh stays for the same reason
	// when this account can open a remote host.
	if c != nil && strings.TrimSpace(name) == "desktop" && c.runtimeToolExposed(name) && (!c.botHasNoDesktop() || c.noDesktopRoomTurn() || c.noDesktopCollabTurn()) {
		return true
	}
	// PDF delivery is a bot runtime capability, not a host filesystem tool.
	// Short "make a PDF" requests still need its executable module in view.
	if c != nil && strings.TrimSpace(name) == "bot_generate_pdf" && c.hubBotInstance() && c.runtimeToolExposed(name) {
		return true
	}
	// Reading the knowledge on the person's own computer is the same kind of
	// read-only lookup as memory_search/knowledge_search, which the light
	// allowlist already keeps: a short "what do my notes say about X" turn is
	// exactly when the bot needs it. Only when the module is bound.
	if c != nil && strings.TrimSpace(name) == "local_knowledge_search" && c.hubBotInstance() && c.runtimeToolExposed(name) {
		return true
	}
	// One number from a confirmed metric on the person's computer. Same
	// light-turn admit as the knowledge search: hub bot and bound module only.
	if c != nil && strings.TrimSpace(name) == "local_data_ask" && c.hubBotInstance() && c.runtimeToolExposed(name) {
		return true
	}
	// local_task is the only development surface of a Hub bot without a cloud
	// desktop. A short "开发一个游戏" turn is still that work: keep the module
	// tool in view, or the bot can only answer with code or a plan. Hub bot and
	// bound module only, like the knowledge search.
	if c != nil && strings.TrimSpace(name) == "local_task" && c.hubBotInstance() && c.runtimeToolExposed(name) {
		return true
	}
	if c != nil && strings.TrimSpace(name) == "ssh" && c.botUsesContainer() && c.canUseSSH() {
		return true
	}
	// Registering this bot's own timer is how a short message becomes a
	// repeated job. A light turn must still be able to call it.
	if c != nil && strings.TrimSpace(name) == "bot_schedule" && c.botScheduleHandler != nil && strings.TrimSpace(c.botID) != "" {
		return true
	}
	// A short "look at the issues" message is still a development turn.
	if c != nil && strings.TrimSpace(name) == "repo" && c.botUsesContainer() && DesktopRepo != nil {
		return true
	}
	if c != nil && c.dynamicSemanticManaged && c.dynamicSemanticSurface != nil {
		if _, ok := c.dynamicSemanticSurface.grants[strings.TrimSpace(name)]; ok {
			return coretool.GrantSelectionIsLightPromptSafe(c.dynamicSemanticSurface.plan, c.dynamicSemanticSurface.grants, name)
		}
	}
	return agent.IsLightTurnToolAllowed(name)
}

// desktopBotKeepsLoggedInBrowser is a Hub bot whose cloud desktop is on this
// turn. A short follow-up would otherwise be a light turn and hide that desktop.
func (c *coreAgentCallbacks) desktopBotKeepsLoggedInBrowser() bool {
	if c == nil || !c.hubBotInstance() {
		return false
	}
	return c.runtimeToolExposed("desktop")
}

func desktopLeavesLoggedInBrowser(name string) bool {
	switch strings.TrimSpace(name) {
	case "web_fetch", "web_search", "download_file", "knowledge_save_url", "knowledge_save_urls", "open", "browser", "computer_use":
		return true
	}
	switch coretool.SemanticModelFunctionName(name) {
	case "web_fetch", "web_search", "download_file", "knowledge_save_url", "knowledge_save_urls", "open", "browser", "computer_use":
		return true
	}
	return false
}

func (c *coreAgentCallbacks) hardwareExpertAdapterToolAllowed(name string, allowed map[string]bool) bool {
	if allowed[name] {
		return true
	}
	if !strings.HasPrefix(name, "invoke_skill_") || !allowed["manage_skill"] {
		return false
	}
	adapter, ok := c.boundSkillCalls().adapter(name)
	if !ok {
		return false
	}
	skillAllowed := c.hardwareExpertSkillAllowSet()
	return len(skillAllowed) == 0 || skillAllowed[strings.TrimSpace(adapter.Binding.Name)]
}

func (c *coreAgentCallbacks) IsToolCallAllowed(name, argsJSON string) (bool, string) {
	if c.onlineHelpEmployee() && !onlineHelpToolAllowed(name) {
		return false, strings.TrimSpace(name) + onlineHelpToolDenied
	}
	if c != nil && c.hubBotDropsInProcessDelegate(name) {
		return false, "这个 bot 不在本机另开一个子任务"
	}
	if c != nil && c.botHasNoDesktop() && noneDesktopDropsTool(name) && !c.noDesktopRoomSay(name, argsJSON) && !c.noDesktopCollabNotify(name, argsJSON) {
		return false, "这个 bot 没有电脑"
	}
	if c != nil && c.botMissesContainer(name) {
		return false, botContainerToolReason
	}
	if c != nil && c.botUsesContainer() && strings.TrimSpace(name) == "desktop" {
		args, err := parseCoreAgentToolArguments(argsJSON)
		if err != nil {
			return false, fmt.Sprintf("invalid tool arguments: %v", err)
		}
		if allowed, reason := c.connectorBypassAllowed(args); !allowed {
			return false, reason
		}
	}
	if c != nil && c.dynamicSemanticManaged && c.dynamicSemanticSurface != nil && c.dynamicSemanticSurface.HasGrant(name) {
		// Dynamic semantic calls use an opaque grant as their function name.
		// The planner has already applied the capability-level policy; the
		// executor will validate/consume the grant and canonicalize arguments.
		// Do not pass the opaque name through legacy tool-name policies.
		return true, ""
	}
	if strings.TrimSpace(name) == serviceReadOnlyChildSpawnToolName {
		if c == nil || c.runtimeStore == nil || c.runtimeAttempt == nil || c.runtimeReadOnlyChild {
			return false, "read-only child delegation is unavailable outside a ledger-backed parent coding attempt"
		}
		if _, err := parseServiceReadOnlyChildSpawn(argsJSON); err != nil {
			return false, err.Error()
		}
		return true, ""
	}
	args, err := parseCoreAgentToolArguments(argsJSON)
	if err != nil {
		return false, fmt.Sprintf("invalid tool arguments: %v", err)
	}
	if c != nil && c.runtimeReadOnlyChild {
		if allowed, reason := serviceReadOnlyChildToolCallAllowed(name, args); !allowed {
			return false, reason
		}
	}
	if ok, reason := c.remoteCodingRuntimeToolCallAllowed(name, args); !ok {
		return false, reason
	}
	if !v2.IsToolAllowedByPolicy(c.toolPolicy, strings.TrimSpace(name)) {
		return false, fmt.Sprintf("%s is not allowed in current workflow phase", strings.TrimSpace(name))
	}
	if ok, reason := c.hardwareExpertToolCallAllowed(name, args); !ok {
		return false, reason
	}
	if !isMutationScopeAllowed(c.mutationScope, strings.TrimSpace(name)) {
		return false, fmt.Sprintf("%s is not allowed under mutation scope %s", name, c.mutationScope)
	}
	if c.mutationScope == v2.MutationScopeArtifact {
		if err := v2.ValidateArtifactPhaseToolCall(strings.TrimSpace(name), args); err != nil {
			return false, err.Error()
		}
	}
	if c.toolPolicy == v2.ToolPolicyOpsControlled {
		if err := v2.ValidateToolCallByPolicyWithApproval(c.toolPolicy, strings.TrimSpace(name), args, c.opsApprovedCommands); err != nil {
			return false, err.Error()
		}
	}
	if ok, reason := clientsecurity.EnforceConfig(c.appCfg, strings.TrimSpace(name), args); !ok {
		return false, reason
	}
	return true, ""
}

func (c *coreAgentCallbacks) conversationGate() *desktopbot.ConnectorGate {
	if c == nil {
		return nil
	}
	if c.connectorGate != nil {
		return c.connectorGate
	}
	conv := strings.TrimSpace(c.session.ID)
	if c.botID != "" || conv != "" {
		c.connectorGate = desktopbot.ConversationGate(c.botID, conv)
		return c.connectorGate
	}
	c.connectorGate = desktopbot.NewConnectorGate()
	return c.connectorGate
}

func (c *coreAgentCallbacks) noteConnectorAsk(ask desktopbot.ConnectorAsk) {
	if c == nil || strings.TrimSpace(ask.Text) == "" || strings.TrimSpace(c.connectorAsk.Text) != "" {
		return
	}
	if ask.Kind == "" {
		ask.Kind = "ask"
	}
	c.connectorAsk = ask
}

func (c *coreAgentCallbacks) mergeConnectorAsk(metadata map[string]string) {
	if c == nil || metadata == nil {
		return
	}
	if strings.TrimSpace(metadata["send_to_user"]) == "" && strings.TrimSpace(c.connectorAsk.Text) != "" {
		metadata["send_to_user"] = c.connectorAsk.Text
		kind := c.connectorAsk.Kind
		if kind == "" {
			kind = "ask"
		}
		metadata["send_to_user_kind"] = kind
	}
	desktopbot.ApplyDangerAsk(metadata, strings.TrimSpace(c.session.ID))
	if c.connectorAsk.Kind == "ask" || c.connectorAsk.Kind == "" && strings.TrimSpace(c.connectorAsk.Text) != "" {
		desktopbot.ApplyConfirmButtons(metadata)
	}
}

func connectorCallURL(args map[string]interface{}) string {
	for _, key := range []string{"url", "site", "host"} {
		if value := stringArg(args, key); value != "" {
			switch strings.ToLower(value) {
			case "github":
				return "https://github.com"
			case "gitlab":
				return "https://gitlab.com"
			}
			return value
		}
	}
	if repo := stringArg(args, "repo"); strings.Contains(repo, "://") {
		return repo
	}
	return ""
}

func (c *coreAgentCallbacks) connectorBypassAllowed(args map[string]interface{}) (bool, string) {
	if c == nil {
		return true, ""
	}
	level := desktopbot.BrowserLevel(stringArg(args, "action"))
	if level == 0 {
		return true, ""
	}
	decision := c.conversationGate().Decide(desktopbot.BypassCall{
		Action:               stringArg(args, "action"),
		URL:                  connectorCallURL(args),
		UserAuthorizedBypass: boolArg(args, "user_authorized_bypass", false),
		UserSaidUseBrowser:   desktopbot.UserSaidUseBrowser(c.userText),
	})
	if decision.Ask.Text != "" {
		c.noteConnectorAsk(decision.Ask)
	}
	if decision.Allowed {
		return true, ""
	}
	return false, decision.Sentence
}

func (c *coreAgentCallbacks) toolSpillRoot() string {
	if root := strings.TrimSpace(desktopbot.SpillRoot()); root != "" {
		return root
	}
	info, err := os.Stat("/home/desktop")
	if err == nil && info.IsDir() {
		return "/home/desktop"
	}
	return ""
}

func (c *coreAgentCallbacks) finishBotToolResult(name, argsJSON string, result agent.ToolExecutionResult) agent.ToolExecutionResult {
	if c == nil || !c.botUsesContainer() || agent.IsAskUserResult(result.Result) {
		return result
	}
	if result.Outcome == agent.ToolExecutionOutcomeError && desktopbot.ConnectorObservable(name) {
		args, _ := parseCoreAgentToolArguments(argsJSON)
		c.conversationGate().Observe(name, 0, result.Result, connectorCallURL(args))
	}
	c.noteCloudProgress(name, result.Result)
	result = c.withDeliverablesNote(name, result)
	if utf8.RuneCountInString(result.Result) <= desktopbot.ToolResultSpillRunes {
		return result
	}
	root := c.toolSpillRoot()
	if root == "" {
		return result
	}
	taskID := strings.TrimSpace(c.session.ID)
	if taskID == "" {
		taskID = strings.TrimSpace(c.loopID)
	}
	seq := desktopbot.NextSpillSeq(c.botID, taskID)
	shown, err := desktopbot.SpillToolResult(root, taskID, seq, result.Result)
	if err != nil {
		return result
	}
	result.Result = shown
	return result
}

func (c *coreAgentCallbacks) noteCloudProgress(name, body string) {
	if c == nil || CloudProgress == nil || !c.botUsesContainer() {
		return
	}
	tenant, user, _ := c.desktopPersonAccount()
	taskID := strings.TrimSpace(c.session.ID)
	if taskID == "" {
		taskID = strings.TrimSpace(c.loopID)
	}
	CloudProgress(c.parentContext(), tenant, user, taskID, name, body)
}

func (c *coreAgentCallbacks) mergeProgressCopy(metadata map[string]string) {
	if c == nil || metadata == nil || !c.botUsesContainer() {
		return
	}
	taskID := strings.TrimSpace(c.session.ID)
	if taskID == "" {
		taskID = strings.TrimSpace(c.loopID)
	}
	copy, ok := desktopbot.RecallProgress(taskID)
	if !ok {
		return
	}
	metadata["progress_path"] = copy.Path
	metadata["progress_where"] = copy.Sections.WhereWeAre
	metadata["progress_next"] = copy.Sections.NextStep
	metadata["progress_open"] = copy.Sections.OpenProblems
}

func knowledgeToolResult(result string) agent.ToolExecutionResult {
	outcome := agent.ToolExecutionOutcomeOK
	if strings.HasPrefix(result, "Error:") {
		outcome = agent.ToolExecutionOutcomeError
	}
	return agent.ToolExecutionResult{Result: result, Outcome: outcome}
}

func (c *coreAgentCallbacks) ExecuteToolStructured(name, argsJSON string) agent.ToolExecutionResult {
	name, argsJSON, _ = agentruntime.CanonicalizeToolCallJSON(name, argsJSON)
	if c != nil && c.adaptiveRetry != nil {
		if msg, blocked := c.adaptiveRetry.GuardDisabledTool(name); blocked {
			return agent.ToolExecutionResult{Result: msg, Outcome: agent.ToolExecutionOutcomeError}
		}
	}
	result := c.executeToolStructuredUnguarded(name, argsJSON)
	if c != nil && c.adaptiveRetry != nil && result.Outcome == agent.ToolExecutionOutcomeError && !agentruntime.IsCapabilityUnavailable(nil, result.Result) {
		c.adaptiveRetry.ObserveToolFailure(name, result.Result, 0)
	}
	return result
}

func (c *coreAgentCallbacks) executeToolStructuredUnguarded(name, argsJSON string) agent.ToolExecutionResult {
	if c.onlineHelpEmployee() && !onlineHelpToolAllowed(name) {
		return agent.ToolExecutionResult{
			Result:  "Error: " + strings.TrimSpace(name) + onlineHelpToolDenied,
			Outcome: agent.ToolExecutionOutcomeError,
		}
	}
	args, err := parseCoreAgentToolArguments(argsJSON)
	if err != nil {
		return agent.ToolExecutionResult{
			Result:  fmt.Sprintf("Error: invalid tool arguments: %v", err),
			Outcome: agent.ToolExecutionOutcomeError,
		}
	}
	if strings.TrimSpace(name) == serviceReadOnlyChildSpawnToolName {
		return c.executeServiceReadOnlyChildSpawn(argsJSON)
	}
	if c != nil && c.runtimeReadOnlyChild {
		if allowed, reason := serviceReadOnlyChildToolCallAllowed(name, args); !allowed {
			return agent.ToolExecutionResult{Result: "Error: " + reason, Outcome: agent.ToolExecutionOutcomeError}
		}
	}
	if ok, reason := c.remoteCodingRuntimeToolCallAllowed(name, args); !ok {
		return agent.ToolExecutionResult{Result: "Error: " + reason, Outcome: agent.ToolExecutionOutcomeError}
	}
	if err := v2.ValidateToolCallByPolicyWithApproval(c.toolPolicy, strings.TrimSpace(name), args, c.opsApprovedCommands); err != nil {
		return agent.ToolExecutionResult{Result: "Error: " + err.Error(), Outcome: agent.ToolExecutionOutcomeError}
	}
	if ok, reason := c.hardwareExpertToolCallAllowed(name, args); !ok {
		return agent.ToolExecutionResult{Result: "Error: " + reason, Outcome: agent.ToolExecutionOutcomeError}
	}
	if c.mutationScope == v2.MutationScopeArtifact {
		if err := v2.ValidateArtifactPhaseToolCall(strings.TrimSpace(name), args); err != nil {
			return agent.ToolExecutionResult{Result: "Error: " + err.Error(), Outcome: agent.ToolExecutionOutcomeError}
		}
	}
	if ok, reason := clientsecurity.EnforceConfig(c.appCfg, strings.TrimSpace(name), args); !ok {
		return agent.ToolExecutionResult{Result: "Error: " + reason, Outcome: agent.ToolExecutionOutcomeError}
	}
	if c != nil && c.botMissesContainer(strings.TrimSpace(name)) {
		return agent.ToolExecutionResult{Result: "Error: " + botContainerToolReason, Outcome: agent.ToolExecutionOutcomeError}
	}
	switch strings.TrimSpace(name) {
	case "record_audio":
		// Desktop/mobile hosts honor the interactive marker in their own
		// loops. MaClawSrv has no recording UI, so a success marker would be a
		// false start on a headless host.
		return agent.ToolExecutionResult{Result: "Error: interactive recording UI is unavailable on this headless host", Outcome: agent.ToolExecutionOutcomeError}
	case "bash":
		if !c.allowLocalBash {
			return agent.ToolExecutionResult{Result: "Error: local bash is disabled for this MaClawSrv deployment", Outcome: agent.ToolExecutionOutcomeError}
		}
		if !c.canUseLocalBash() {
			return agent.ToolExecutionResult{Result: "Error: " + c.localBashDeniedReason(), Outcome: agent.ToolExecutionOutcomeError}
		}
		bashArgs, err := c.resolveBashWorkingDir(args)
		if err != nil {
			return agent.ToolExecutionResult{Result: "Error: " + err.Error(), Outcome: agent.ToolExecutionOutcomeError}
		}
		return commandOutputToolResult(agent.ToolBashWithContext(c.parentContext(), bashArgs, c.OnProgress))
	case "ssh":
		if !c.canUseSSH() {
			return agent.ToolExecutionResult{Result: "Error: " + c.sshDeniedReason(), Outcome: agent.ToolExecutionOutcomeError}
		}
		if action := strings.TrimSpace(agent.StringArg(args, "action")); action != "" && c.botUsesContainer() && strings.TrimSpace(c.messageMetadata["bot_phase"]) == "plan" && !botSSHPlanAction(action) {
			return agent.ToolExecutionResult{Result: "Error: " + desktopbot.PlanPhaseNextStep, Outcome: agent.ToolExecutionOutcomeError}
		}
		if c.runtimeRemoteBinding != nil {
			resources := c.runtimeParentExecutor.sshResourcesForUser(c.principal.TenantID, c.principal.UserID)
			out, execErr := serviceRemoteSSHExecBound(c.parentContext(), resources, *c.runtimeRemoteBinding, agent.StringArg(args, "command"), coreAgentIntArg(args, "wait_seconds", 15))
			if execErr != nil {
				return agent.ToolExecutionResult{Result: "Error: " + execErr.Error(), Outcome: agent.ToolExecutionOutcomeError}
			}
			return agent.ToolExecutionResult{Result: out, Outcome: agent.ToolExecutionOutcomeOK}
		}
		validated, err := c.validateSSHArgs(args)
		if err != nil {
			return agent.ToolExecutionResult{Result: fmt.Sprintf("Error: %v", err), Outcome: agent.ToolExecutionOutcomeError}
		}
		return sshToolResult(sshtool.ToolSSH(c.sshDeps, validated))
	case "ask_user":
		// Remember this one question. Only a later message that names its
		// id or its run runs in execute; a new order is judged again.
		botID := ""
		if c != nil && c.messageMetadata != nil {
			botID = c.messageMetadata["bot_id"]
		}
		if c != nil && strings.TrimSpace(c.messageMetadata["bot_phase"]) == "plan" {
			desktopbot.NotePlanAsk(c.principal.TenantID, c.principal.UserID, botID, agentruntime.ToolCallID(c.parentContext()), c.runID)
		} else if c != nil && strings.TrimSpace(botID) != "" {
			if refusal, blocked := desktopbot.CheckAskUserGuard(c.parentContext(), c.principal.TenantID, c.principal.UserID, botID, c.runID, args); blocked {
				return agent.ToolExecutionResult{Result: refusal, Outcome: agent.ToolExecutionOutcomeError}
			}
		}
		return toolTextResult(agent.ToolAskUser(args))
	case "task":
		return toolTextResult(agent.ToolTask(c.tasks, args))
	case "manage_schedule":
		if c.scheduleHandler == nil {
			return agent.ToolExecutionResult{Result: "scheduled task manager is not initialized (set MACLAW_ENABLE_SCHEDULER=true)", Outcome: agent.ToolExecutionOutcomeError}
		}
		return toolTextResult(c.scheduleHandler(args))
	case "bot_schedule":
		if c.botScheduleHandler == nil || strings.TrimSpace(c.botID) == "" {
			return agent.ToolExecutionResult{Result: "Error: this turn has no desktop bot timer", Outcome: agent.ToolExecutionOutcomeError}
		}
		return toolTextResult(c.botScheduleHandler(args))
	case "repo":
		return toolTextResult(c.executeRepo(args))
	case "project_note":
		return toolTextResult(c.executeProjectNote(args))
	case "im_message":
		if c.imMessageHandler == nil {
			return agent.ToolExecutionResult{Result: "IM message tool is not initialized", Outcome: agent.ToolExecutionOutcomeError}
		}
		return toolTextResult(c.imMessageHandler(args))
	case "send_file", "send_to_im":
		if c.imFileHandler == nil {
			return agent.ToolExecutionResult{Result: "Error: IM file delivery is not initialized", Outcome: agent.ToolExecutionOutcomeError}
		}
		if strings.TrimSpace(name) == "send_to_im" {
			agent.ForceSendFileToIM(args)
		}
		resolvedPath, err := c.resolveWorkspacePath(agent.StringArg(args, "path"))
		if err != nil {
			return agent.ToolExecutionResult{Result: "Error: " + err.Error(), Outcome: agent.ToolExecutionOutcomeError}
		}
		args["path"] = resolvedPath
		return toolTextResult(c.imFileHandler(args))
	case "memory":
		return toolTextResult(memory.HandleTool(c.memory, args, memory.ToolOptions{
			ProjectPath: c.workspace,
			ContextHint: c.userText,
			OwnerID:     c.memoryOwner(),
			LoopID:      c.loopID,
		}))
	case "memory_write", "memory_forget", "memory_search":
		return toolTextResult(c.desktopMemoryCall(name, args))
	case "read_file":
		text, err := c.readFileDetailed(args)
		if err != nil {
			return agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeError}
		}
		return agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeOK}
	case "read_document":
		return c.executeReadDocument(args)
	case "read_tool_result":
		// The authenticated principal is authoritative; never let model-provided
		// arguments select another tenant/user handle namespace.
		args["session_key"] = memoryOwnerIDForPrincipal(c.principal)
		return toolTextResult(agent.ToolReadToolResult(args))
	case "write_file":
		return toolTextResult(c.executeWriteFile(args))
	case "edit_file":
		return toolTextResult(c.executeEditFile(args))
	case "list_directory":
		text, err := c.listDirectoryDetailed(args)
		if err != nil {
			return agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeError}
		}
		return agent.ToolExecutionResult{Result: text, Outcome: agent.ToolExecutionOutcomeOK}
	case "manage_skill":
		return c.executeManageSkill(args)
	case "web_search":
		return toolTextResult(c.executeWebSearch(args))
	case "web_fetch":
		return toolTextResult(c.executeWebFetch(args))
	case "knowledge_search":
		return knowledgeToolResult(c.executeKnowledgeSearch(args))
	case "knowledge_image_search":
		return knowledgeToolResult(c.executeKnowledgeImageSearch(args))
	case "knowledge_context_pack":
		return knowledgeToolResult(c.executeKnowledgeContextPack(args))
	case "knowledge_import_share":
		return knowledgeToolResult(c.executeKnowledgeImportShare(args))
	case "knowledge_import_hub_share":
		// GUI-compatible alias: dry_run defaults to true (preview first),
		// matching the GUI tool's semantics.
		if _, ok := args["dry_run"]; !ok {
			args["dry_run"] = true
		}
		return knowledgeToolResult(c.executeKnowledgeImportShare(args))
	case "knowledge_list_sources":
		return knowledgeToolResult(c.executeKnowledgeListSources(args))
	case "knowledge_source_detail":
		return knowledgeToolResult(c.executeKnowledgeSourceDetail(args))
	case "knowledge_stats":
		return knowledgeToolResult(c.executeKnowledgeStats(args))
	case "knowledge_list_source_labels":
		return knowledgeToolResult(c.executeKnowledgeListSourceLabels(args))
	case "knowledge_update_source_labels":
		return knowledgeToolResult(c.executeKnowledgeUpdateSourceLabels(args))
	case "knowledge_update_source_metadata":
		return knowledgeToolResult(c.executeKnowledgeUpdateSourceMetadata(args))
	case "knowledge_enable_source":
		return knowledgeToolResult(c.executeKnowledgeSetSourceStatus(args, true))
	case "knowledge_disable_source":
		return knowledgeToolResult(c.executeKnowledgeSetSourceStatus(args, false))
	case "knowledge_delete_source":
		return knowledgeToolResult(c.executeKnowledgeDeleteSource(args))
	case "knowledge_refresh_source":
		return knowledgeToolResult(c.executeKnowledgeRefreshSource(args))
	case "knowledge_list_import_batches":
		return knowledgeToolResult(c.executeKnowledgeListImportBatches(args))
	case "knowledge_list_import_items":
		return knowledgeToolResult(c.executeKnowledgeListImportItems(args))
	case "knowledge_retry_import_batch":
		return knowledgeToolResult(c.executeKnowledgeRetryImportBatch(args))
	case "knowledge_delete_import_batch":
		return knowledgeToolResult(c.executeKnowledgeDeleteImportBatch(args))
	case "knowledge_save_urls":
		return knowledgeToolResult(c.executeKnowledgeSaveURLs(args))
	case "knowledge_import_package":
		return knowledgeToolResult(c.executeKnowledgeImportPackage(args))
	case "knowledge_export":
		return knowledgeToolResult(c.executeKnowledgeExport(args))
	case "knowledge_import_directory":
		return knowledgeToolResult(c.executeKnowledgeImportDirectory(args))
	case "knowledge_import_files":
		return knowledgeToolResult(c.executeKnowledgeImportFiles(args))
	case "knowledge_save_url":
		return knowledgeToolResult(c.executeKnowledgeSaveURL(args))
	case "knowledge_save_text":
		return knowledgeToolResult(c.executeKnowledgeSaveText(args))
	default:
		if result, handled := c.executeSharedHostTool(name, args); handled {
			return result
		}
		if c != nil && c.dynamicSemanticManaged {
			if c.dynamicSemanticSurface.HasKnownGrant(name) {
				return agent.ToolExecutionResult{Result: "Error: host_call_identity_required", Outcome: agent.ToolExecutionOutcomeError}
			}
			return agent.ToolExecutionResult{Result: fmt.Sprintf("Error: unknown semantic tool %s", name), Outcome: agent.ToolExecutionOutcomeError}
		}
		if result, handled := c.executeBoundSkillTool(strings.TrimSpace(name), args); handled {
			return toolTextResult(result)
		}
		// Only model-visible opaque adapters are eligible for MCP dispatch.
		// Provider/server/tool names are never accepted as a fallback.
		if result, handled := c.executeBoundMCPTool(strings.TrimSpace(name), args); handled {
			return toolTextResult(result)
		}
		if capability := agentruntime.HostToolUnavailableCapability(name); capability != "" {
			return capabilityUnavailableToolResult(capability)
		}
		return agent.ToolExecutionResult{Result: fmt.Sprintf("Error: unknown tool %s", name), Outcome: agent.ToolExecutionOutcomeError}
	}
}

func officeReadConfigFromAppConfig(cfg corelib.AppConfig) agent.OfficeReadConfig {
	return agent.CloneOfficeReadConfig(agent.OfficeReadConfig{
		Engine:       cfg.OfficeReadEngine,
		Formats:      cfg.OfficeReadFormats,
		Fallback:     cfg.OfficeReadFallback,
		EmitMarkdown: cfg.OfficeReadEmitMarkdown,
	})
}

func officeReadConfigPtrFromAppConfig(cfg corelib.AppConfig) *agent.OfficeReadConfig {
	policy := officeReadConfigFromAppConfig(cfg)
	return &policy
}

// ProjectToolResult implements agent.ToolResultProjector for the server/shared
// executor. Tenant+user ownership scopes both storage and ID-based re-read.
func (c *coreAgentCallbacks) ProjectToolResult(name string, result agent.ToolExecutionResult) string {
	proj, err := agent.ProjectToolResultWithContext(name, memoryOwnerIDForPrincipal(c.principal), result.Result, c.llmCfg.EffectiveContextTokens())
	if err != nil && proj.Preview == "" {
		return agent.TruncateToolResultForToolWithSession(name, memoryOwnerIDForPrincipal(c.principal), result.Result)
	}
	return proj.Preview
}

// isMutationScopeAllowed returns true if the tool is permitted under the given
// mutation scope. MutationScopeArtifact restricts to deliverable-creation tools
// (write_file, generate_pdf, send_file) and blocks project-mutating tools
// (edit_file, task, delegate_task, ssh, bash with mutating commands).
func isMutationScopeAllowed(scope v2.MutationScope, name string) bool {
	if scope == "" || scope == v2.MutationScopeUnknown || scope == v2.MutationScopeProject {
		return true
	}
	if scope == v2.MutationScopeNone {
		// No mutation allowed — block all write tools.
		switch name {
		case "write_file", "edit_file", "bash", "ssh", "task", "delegate_task":
			return false
		}
		return true
	}
	if scope == v2.MutationScopeArtifact {
		// Only deliverable-creation tools allowed, not project mutation.
		switch name {
		case "edit_file", "task", "delegate_task", "ssh":
			return false
		}
		return true
	}
	return true
}

func parseCoreAgentToolArguments(argsJSON string) (map[string]interface{}, error) {
	return agentruntime.ParseToolArgumentsObject(argsJSON)
}

func coreAgentIntArg(args map[string]interface{}, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	switch value := args[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case json.Number:
		if parsed, err := value.Int64(); err == nil {
			return int(parsed)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
			return parsed
		}
	}
	return fallback
}

// readDocumentToolResult maps the shared reader's stable failure envelope to
// the service tool outcome. ToolReadDocument returns a human-readable body so
// desktop callers can show recovery guidance; agentservice also needs the
// structured error outcome to prevent a failed document read from being
// recorded as a successful tool call.
func readDocumentToolResult(result string) agent.ToolExecutionResult {
	outcome := agent.ToolExecutionOutcomeOK
	if class, failed := agent.DocumentReadFailure(result); failed {
		// The shared OfficeRead boundary applies a real response deadline.
		// Preserve it as a timeout so the agent loop can use its timeout-aware
		// recovery path rather than treating it as an ordinary parser error.
		if class == "timeout" {
			outcome = agent.ToolExecutionOutcomeTimeout
		} else {
			outcome = agent.ToolExecutionOutcomeError
		}
	}
	return agent.ToolExecutionResult{Result: result, Outcome: outcome}
}
func (c *coreAgentCallbacks) OnToken(delta string) {
	if c != nil {
		// A token means the model answered. The retry notice is over.
		ClearRunRuntimeStatus(c.runID)
	}
	if c.onToken != nil {
		c.onToken(delta)
	}
}
func (c *coreAgentCallbacks) OnProgress(text string) {
	if c == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	// Only the live-status row is a status-area notice. An ordinary
	// progress sentence is not promoted into the status line, and a
	// sentence that merely says "switched" is not one of those rows.
	if visible, ok := agent.LLMRetryLiveStatusText(text); ok {
		SetRunRuntimeStatus(c.runID, visible)
	}
	if c.botID == "" {
		return
	}
	botlog.Write(c.botID, "srv.progress", nil, "text", text)
}

// OnToolArguments remembers per-call facts (currently the ACP target) so
// OnToolCall / OnToolResult can include them in the bot trace log.
func (c *coreAgentCallbacks) OnToolArguments(name, argsJSON string) {
	if c == nil || strings.TrimSpace(name) != agent.ACPAgentToolName {
		return
	}
	target := "maclaw"
	if trimmed := strings.TrimSpace(argsJSON); trimmed != "" {
		var args map[string]interface{}
		if json.Unmarshal([]byte(trimmed), &args) == nil {
			if t := strings.ToLower(strings.TrimSpace(stringArg(args, "target"))); t != "" {
				target = t
			}
		}
	}
	c.toolArgsMu.Lock()
	if c.toolStartFields == nil {
		c.toolStartFields = map[string][]string{}
	}
	c.toolStartFields[name] = []string{"target", target}
	c.lastToolTarget = target
	c.lastToolWasACP = true
	c.toolArgsMu.Unlock()
}

func (c *coreAgentCallbacks) OnToolCall(name string) {
	if c == nil {
		return
	}
	ClearRunRuntimeStatus(c.runID)
	fields := []string{"tool", name, "loop", c.loopID}
	c.toolArgsMu.Lock()
	if extra := c.toolStartFields[name]; len(extra) > 0 {
		fields = append(fields, extra...)
		delete(c.toolStartFields, name)
	}
	c.toolArgsMu.Unlock()
	log.Printf("[tool-call] start name=%q loop=%s owner=%s", name, c.loopID, c.principal.UserID)
	if c.botID != "" {
		botlog.Write(c.botID, "srv.tool_start", nil, fields...)
	}
	if c.onToolCall != nil {
		c.onToolCall(name)
	}
}

func (c *coreAgentCallbacks) OnToolResult(name string) {
	if c == nil {
		return
	}
	fields := []string{"tool", name, "loop", c.loopID}
	c.toolArgsMu.Lock()
	if strings.TrimSpace(name) == agent.ACPAgentToolName && c.lastToolWasACP {
		fields = append(fields, "target", c.lastToolTarget)
		c.lastToolWasACP = false
	}
	c.toolArgsMu.Unlock()
	log.Printf("[tool-call] done name=%q loop=%s owner=%s", name, c.loopID, c.principal.UserID)
	if c.botID != "" {
		botlog.Write(c.botID, "srv.tool_done", nil, fields...)
	}
	if c.onToolResult != nil {
		// Full tool payload is not available on this callback surface; hosts that
		// need the body should use post-run artifacts. Name-only is enough for
		// progress SSE ("tool finished").
		c.onToolResult(name, "")
	}
}
func (c *coreAgentCallbacks) YieldForRestart() bool {
	return RestartYielding()
}

func (c *coreAgentCallbacks) HaltReason() error {
	if c == nil || RunHaltReason == nil {
		return nil
	}
	return RunHaltReason(c.runID)
}

func (c *coreAgentCallbacks) ShouldStop() bool {
	// Child admission deliberately terminates the parent attempt before any
	// child begins.  Stop this old loop immediately so it cannot make another
	// model/tool round after its lease has been released.
	if c != nil && c.runtimeStore != nil && c.runtimeAttempt != nil {
		current, err := c.runtimeStore.GetAttempt(c.runtimeAttempt.AttemptID)
		if err != nil || current.Status == codingruntime.TaskWaitingChild {
			return true
		}
	}
	return c != nil && c.ctx != nil && c.ctx.Err() != nil
}

// RefreshLLMAuth implements agent.LLMAuthRefresh so long-running server-side
// turns can adopt newly pushed credentials (e.g. MiniMax Code / Kimi Code
// desktop rotation) or run a reactive server-side OAuth refresh mid-run when
// an access token expires or is invalidated with HTTP 401/403.
func (c *coreAgentCallbacks) RefreshLLMAuth(ctx context.Context) (corelib.MaclawLLMConfig, bool) {
	if c == nil || c.executor == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	svc := c.executor.getService()
	if svc == nil {
		return corelib.MaclawLLMConfig{}, false
	}
	next, rotated := svc.ReloadOrRefreshLLMAuth(ctx, c.principal, c.llmCfg, c.msgMeta, c.instance.Metadata)
	if !rotated {
		return corelib.MaclawLLMConfig{}, false
	}
	c.llmCfg = next
	return next, true
}

// LLMRequestContext binds each model round to the request/child execution
// context. This is particularly important for detached read-only children:
// their context is not the parent request context, but explicit durable task
// cancellation closes it through CoreAgentExecutor.childExecutions.
func (c *coreAgentCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	if c == nil || c.ctx == nil {
		return context.Background(), func(error) {}, nil
	}
	if c.botID != "" {
		round := atomic.AddInt32(&c.botRound, 1)
		botlog.Write(c.botID, "srv.llm_round", nil,
			"round", strconv.Itoa(int(round)),
			"model", c.llmCfg.Model,
			"provider", botlog.Host(c.llmCfg.URL),
			"wire", c.llmCfg.WireAPI,
		)
	}
	if err := c.ctx.Err(); err != nil {
		botlog.Write(c.botID, "srv.llm_round", err, "round", "cancelled")
		return nil, nil, err
	}
	return c.ctx, func(error) {}, nil
}

func (c *coreAgentCallbacks) canUseLocalBash() bool {
	if !c.allowLocalBash {
		return false
	}
	if !c.localBashTrustedSingleUser {
		return false
	}
	if strings.TrimSpace(c.localBashTenantID) == "" || strings.TrimSpace(c.localBashUserID) == "" {
		return false
	}
	return c.principal.TenantID == c.localBashTenantID && c.principal.UserID == c.localBashUserID
}

func (c *coreAgentCallbacks) localBashDeniedReason() string {
	if !c.localBashTrustedSingleUser {
		return "local bash requires MACLAW_LOCAL_BASH_TRUSTED_SINGLE_USER=true and should only be enabled for trusted single-user deployments"
	}
	if strings.TrimSpace(c.localBashTenantID) == "" || strings.TrimSpace(c.localBashUserID) == "" {
		return "local bash requires MACLAW_LOCAL_BASH_TENANT_ID and MACLAW_LOCAL_BASH_USER_ID to scope access"
	}
	return fmt.Sprintf("local bash is restricted to tenant=%s user=%s", c.localBashTenantID, c.localBashUserID)
}

func bashToolDescription(tenantID, userID string) string {
	base := "Run a shell command in the current instance workspace on the MaClawSrv host."
	tenantID = strings.TrimSpace(tenantID)
	userID = strings.TrimSpace(userID)
	if tenantID == "" || userID == "" {
		return base + " Disabled unless the deployment is explicitly marked as trusted single-user and binds access to one tenant and one user."
	}
	return base + fmt.Sprintf(" Restricted to tenant=%s user=%s and trusted single-user deployments.", tenantID, userID)
}
func sshAllowedActions(allowFileTransfer bool) []string {
	actions := []string{"connect", "exec", "exec_background", "check_task", "wait_task", "list_tasks", "kill_task", "sudo_prepare", "list", "close", "close_all"}
	if allowFileTransfer {
		actions = append(actions, "upload", "download")
	}
	return actions
}

func sshToolDescription(allowDirectSSH, allowFileTransfer, hasConfiguredHosts bool) string {
	parts := []string{"Manage remote SSH connections and commands for pure agent operations without coding-session orchestration."}
	if !allowDirectSSH {
		if hasConfiguredHosts {
			parts = append(parts, "Direct host credentials are disabled; use a preconfigured SSH host label.")
		} else {
			parts = append(parts, "No SSH access is currently available in this MaClawSrv deployment.")
		}
	}
	if !allowFileTransfer {
		parts = append(parts, "Local file transfer is disabled by default on MaClawSrv.")
	}
	return strings.Join(parts, " ")
}

func (c *coreAgentCallbacks) validateSSHArgs(args map[string]interface{}) (map[string]interface{}, error) {
	if args == nil {
		args = map[string]interface{}{}
	}
	action := strings.TrimSpace(agent.StringArg(args, "action"))
	if action == "" {
		return nil, fmt.Errorf("ssh action is required")
	}
	cloned := cloneToolArgs(args)
	switch action {
	case "connect":
		label := strings.TrimSpace(agent.StringArg(cloned, "label"))
		if !c.allowDirectSSH {
			if label == "" {
				return nil, fmt.Errorf("ssh connect requires a configured label in this MaClawSrv deployment")
			}
			entry := c.configuredSSHHost(label)
			if entry == nil {
				return nil, fmt.Errorf("ssh connect label %q is not configured for this user", label)
			}
			cloned["label"] = entry.Label
			for _, key := range []string{"host", "user", "port", "auth_method", "key_path", "password", "host_key_fingerprint"} {
				if hasNonEmptyToolArg(cloned, key) {
					return nil, fmt.Errorf("ssh connect via label does not allow overriding %s in this deployment", key)
				}
			}
		}
	case "upload", "download":
		if !c.allowSSHFileTransfer {
			return nil, fmt.Errorf("ssh %s is disabled for this MaClawSrv deployment", action)
		}
		localPath := strings.TrimSpace(agent.StringArg(cloned, "local_path"))
		if localPath == "" {
			return nil, fmt.Errorf("ssh %s requires local_path", action)
		}
		if err := ensurePathWithinBase(localPath, c.workspace); err != nil {
			return nil, fmt.Errorf("local_path must stay within the instance workspace: %w", err)
		}
	}
	return cloned, nil
}

func cloneToolArgs(args map[string]interface{}) map[string]interface{} {
	cloned := make(map[string]interface{}, len(args))
	for k, v := range args {
		cloned[k] = v
	}
	return cloned
}

func hasNonEmptyToolArg(args map[string]interface{}, key string) bool {
	if args == nil {
		return false
	}
	v, ok := args[key]
	if !ok || v == nil {
		return false
	}
	switch vv := v.(type) {
	case string:
		return strings.TrimSpace(vv) != ""
	default:
		return true
	}
}

func ensurePathWithinBase(candidate, base string) error {
	base = strings.TrimSpace(base)
	candidate = strings.TrimSpace(candidate)
	if base == "" || candidate == "" {
		return fmt.Errorf("path validation requires both candidate and base")
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return err
	}
	candidateAbs, err := filepath.Abs(candidate)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(baseAbs, candidateAbs)
	if err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("resolved path %q escapes %q", candidateAbs, baseAbs)
	}
	return nil
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
func functionToolDefinition(name, description string, params map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        name,
			"description": description,
			"parameters":  agent.CloneToolDefinitionMap(params),
		},
	}
}

// resolveBashWorkingDir freezes local shell execution inside the instance
// workspace. Unlike ordinary chat's historical defaulting helper, an explicit
// working_dir cannot replace the Runtime task's project boundary.
func (c *coreAgentCallbacks) resolveBashWorkingDir(args map[string]interface{}) (map[string]interface{}, error) {
	if args == nil {
		args = map[string]interface{}{}
	}
	workspace := strings.TrimSpace(c.workspace)
	if workspace == "" {
		return args, nil
	}
	if requested := strings.TrimSpace(agent.StringArg(args, "working_dir")); requested != "" {
		if err := ensurePathWithinBase(requested, workspace); err != nil {
			return nil, fmt.Errorf("bash working_dir must stay within the instance workspace: %w", err)
		}
		cloned := cloneToolArgs(args)
		cloned["working_dir"] = filepath.Clean(requested)
		return cloned, nil
	}
	cloned := make(map[string]interface{}, len(args)+1)
	for k, v := range args {
		cloned[k] = v
	}
	cloned["working_dir"] = workspace
	return cloned, nil
}

func (c *coreAgentCallbacks) canUseSSH() bool {
	return c.allowDirectSSH || len(c.configuredSSHHosts()) > 0
}

func (c *coreAgentCallbacks) configuredSSHHosts() []corelib.SSHHostEntry {
	return configuredSSHHostsFrom(c.appCfg.SSHHosts)
}

func configuredSSHHostsFrom(hosts []corelib.SSHHostEntry) []corelib.SSHHostEntry {
	if len(hosts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(hosts))
	configured := make([]corelib.SSHHostEntry, 0, len(hosts))
	for _, host := range hosts {
		host.Label = strings.TrimSpace(host.Label)
		host.Host = strings.TrimSpace(host.Host)
		host.User = strings.TrimSpace(host.User)
		host.AuthMethod = strings.TrimSpace(host.AuthMethod)
		host.KeyPath = strings.TrimSpace(host.KeyPath)
		host.Password = strings.TrimSpace(host.Password)
		host.Passphrase = strings.TrimSpace(host.Passphrase)
		if host.Label == "" || host.Host == "" || host.User == "" {
			continue
		}
		if host.Port < 0 || host.Port > 65535 {
			continue
		}
		// Host-key pinning is optional for ordinary SSH operations to preserve
		// existing deployment behavior. Remote coding-runtime admission applies
		// the stricter requirement through codingruntime.RemoteTarget.
		host.HostKeyFingerprint = strings.TrimSpace(host.HostKeyFingerprint)
		switch strings.ToLower(host.AuthMethod) {
		case "", "password", "key", "agent":
		default:
			continue
		}
		key := strings.ToLower(host.Label)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		configured = append(configured, host)
	}
	return configured
}

func (c *coreAgentCallbacks) configuredSSHHost(label string) *corelib.SSHHostEntry {
	return sshtool.ResolveSSHHostByLabel(c.configuredSSHHosts(), label)
}

func (c *coreAgentCallbacks) sshDeniedReason() string {
	return "ssh is unavailable because this MaClawSrv deployment has no direct SSH access and no configured SSH host labels"
}

// wrapVisibleChatTokenCallback drops private reasoning-lane deltas and tofu
// runes before a caller that has no reasoning channel sees a token.
func wrapVisibleChatTokenCallback(cb func(string)) func(string) {
	return forwardChatTokenLanes(cb, nil)
}

// forwardChatTokenLanes keeps the visible answer on onToken and, when a
// reasoning callback is set, delivers the U+0001 body there with the marker
// removed. A leading U+0002 stays on the answer lane. Bare sentinels and
// empty bodies are dropped. OnToken stays free of reasoning text so IM and
// other visible-only callers do not render private thoughts.
func forwardChatTokenLanes(onToken, onReasoning func(string)) func(string) {
	if onToken == nil && onReasoning == nil {
		return nil
	}
	return func(delta string) {
		marker, body := textutil.SplitVisibleStreamDelta(delta)
		if marker == "\x01" {
			if onReasoning != nil && body != "" {
				onReasoning(body)
			}
			return
		}
		if onToken != nil && body != "" {
			onToken(body)
		}
	}
}

// loopError reports the loop's user-facing text verbatim while keeping the
// underlying cause reachable through errors.Is and errors.As.
type loopError struct {
	msg   string
	cause error
}

func (e *loopError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}

func (e *loopError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// loopFailureError turns a failed LoopResult into an error the caller can
// classify.
//
// Returning errors.New(result.Error) alone discarded the cause, and result.Error
// is produced by llm.UserFacingError, which flattens an *llm.HTTPStatusError to
// prose and drops StatusCode and Body. What survived could only be classified by
// matching that prose back against the marker substrings it was built from, so
// a period-quota refusal looked like any other failure to every layer above the
// loop. Error() stays byte-identical to result.Error — it is stored on the run
// and shown to the reader — while Unwrap hands the real cause to errors.Is.
func loopFailureError(result *agent.LoopResult) error {
	if result == nil {
		return errors.New("agent loop failed")
	}
	if result.Err == nil {
		return errors.New(result.Error)
	}
	cause := result.Err
	if agentruntime.IsHubPeriodLimitError(cause) {
		// Keep both identities. The sentinel is what callers branch on; the
		// original *llm.HTTPStatusError still carries StatusCode and Body for
		// anything that needs the provider's own wording.
		cause = errors.Join(ErrLLMPeriodLimited, cause)
	}
	return &loopError{msg: result.Error, cause: cause}
}
