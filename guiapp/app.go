package guiapp

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/RapidAI/CodeClaw/buddy/service"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"runtime/debug"
	"runtime/metrics"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/guiapp/wruntime"
	"github.com/fsnotify/fsnotify"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/archiveutil"
	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/RapidAI/CodeClaw/corelib/clientsecurity"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/configfile"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/enterpriseknowledge"
	"github.com/RapidAI/CodeClaw/corelib/experience/lifecycle"
	"github.com/RapidAI/CodeClaw/corelib/goal"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/intent/locall3"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	llmcompat "github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/permission"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/corelib/security"
	"github.com/RapidAI/CodeClaw/corelib/session"
	"github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/corelib/steering"
	"github.com/RapidAI/CodeClaw/corelib/swarm"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/tts"
	"github.com/RapidAI/CodeClaw/corelib/user"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
	workflow "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// App struct
type App struct {
	ctx             context.Context
	CurrentLanguage string
	// uiLanguageStateMu guards CurrentLanguage and uiLanguageSeq. The companion
	// watch goroutine writes CurrentLanguage while Wails calls read it.
	uiLanguageStateMu sync.Mutex
	// uiLanguageSeq counts language commits in this process. Startup may apply
	// the saved config language only when the count is still the one it saw
	// before the window could accept a choice.
	uiLanguageSeq uint64
	// uiLanguageSideMu serializes the tray, the agent-view language, and the
	// sidecar write. Those run after the memory commit, so a newer switch can
	// land while an older call is still inside UpdateTrayMenu.
	uiLanguageSideMu sync.Mutex
	// suitePurchases caches the latest purchase entitlement per Suite so the
	// subsequent download/install request can carry purchase_id without
	// exposing payment identifiers in the UI state.
	suitePurchasesMu           sync.Mutex
	suitePurchases             map[string]string
	referralHandoffMu          sync.Mutex
	pendingReferralHandoff     ReferralHandoffLaunch
	creditGiftMu               sync.Mutex
	pendingCreditGift          CreditGiftLaunch
	cloudWorkspaceShareMu      sync.Mutex
	pendingCloudWorkspaceShare CloudWorkspaceShareLaunch
	// cloudAgentRepos caches the connect dialog's repository list per service
	// (github/gitlab). In-memory only; see cloud_agent_repos.go for the TTLs.
	cloudAgentRepos cloudAgentRepoCache
	watcher         *fsnotify.Watcher
	// knowledgeFolderWatch tracks user-selected folders and imports document changes.
	knowledgeFolderWatchOnce sync.Once
	knowledgeFolderWatch     *knowledgeFolderWatchState
	// knowledgeCloudSync pushes local knowledge updates into the account's
	// MaClawSrv library. One goroutine, woken by write triggers; the mutex
	// guards the pace fields, never network I/O.
	knowledgeCloudSyncMu            sync.Mutex
	knowledgeCloudSyncStarted       bool
	knowledgeCloudSyncWake          chan struct{}
	knowledgeCloudSyncRunning       atomic.Bool
	knowledgeCloudSyncNextAllowedAt time.Time
	knowledgeCloudSyncFailures      int
	// knowledgeCloudBookMu serializes read-modify-write of the push book
	// file. The pace lock above stays off the network; this one only covers
	// the file, so a withdrawal saved while a cycle is uploading is merged
	// into the book that cycle writes back.
	knowledgeCloudBookMu sync.Mutex
	// llmProfileHealth holds only non-sensitive, effective-profile probe
	// results. It is deliberately separate from AppConfig: connection health is
	// ephemeral and must never be persisted alongside credentials.
	llmProfileHealthMu sync.Mutex
	llmProfileHealth   map[string]maclawLLMProfileHealthRecord
	// llmLimitMu guards llmLimitNote: the limit the last real model request
	// was refused for. Ephemeral like llmProfileHealth, never persisted.
	llmLimitMu   sync.Mutex
	llmLimitNote maclawLLMLimitNote
	// botLLMCacheMu guards botLLMChoice only. It is never held across Hub I/O,
	// so a role lookup is not stuck behind a settings sync.
	botLLMCacheMu  sync.RWMutex
	desktopEnvOnce sync.Once
	desktopEnvSvc  *desktopEnvService
	botLLMChoice   map[string]DesktopBotLLM
	// botLLMSyncMu keeps two migrations from uploading the same pins.
	botLLMSyncMu sync.Mutex
	// llmProfileHealthProbeMu serializes periodic and user-triggered profile
	// health checks. Probing two providers can take up to the request timeout;
	// serializing prevents concurrent token refreshes against the same provider.
	llmProfileHealthProbeMu sync.Mutex

	// configLastInternalWrite records the time of the most recent internal
	// config file write (SaveConfig/PatchConfigFields/patchConfig). The
	// fsnotify watcher uses this to suppress redundant config-updated events
	// triggered by our own writes (debounce window: 500ms).
	configLastInternalWrite atomic.Int64
	// systemCleanupLoopStarted is set when the hourly temp-file cleanup loop
	// is launched. Startup can be retried; only one loop should run.
	systemCleanupLoopStarted atomic.Bool
	// watchedConfigStoragePath is the storage path currently registered with the
	// fsnotify watcher. The storage can switch from config.json to config.db
	// when the legacy migration lands after startup, so the watcher must be
	// re-pointed or external edits to the database would go unnoticed.
	watchedConfigStoragePath atomic.Value // stores string
	configWatchMu            sync.Mutex
	// verifiedInstallers are the installers produced by successful
	// DownloadUpdate* calls, keyed by canonical file path. LaunchInstallerAndExit
	// runs one silently (and on Windows with elevation), so it only ever accepts
	// an exact file this process fetched, re-verified at launch time. Different
	// update targets (for example a manual rollback next to a silent background
	// download) coexist here because their destination file names differ.
	// Kept in memory only: these are launch authorizations, not application state.
	verifiedInstallerMu sync.Mutex
	verifiedInstallers  map[string]*verifiedInstaller
	// downloadedUpdates are the verified installers awaiting the user's install
	// decision, keyed by normalized version, whether they came from a silent
	// background or a manual dialog download. The timer drives a deferred
	// install that the user already authorized; the flag serializes
	// install/defer decisions. Neither is an automatic update approval.
	downloadedUpdateMu            sync.Mutex
	downloadedUpdates             map[string]*downloadedUpdateReady
	downloadedUpdateTimer         *time.Timer
	downloadedUpdateActionRunning bool
	updateIgnoreMu                sync.Mutex
	// pendingBugReportUpload keeps the most recent locally-created diagnostics
	// archive available after an upload failure. It is deliberately kept outside
	// config: the archive contains sensitive diagnostics and should not become a
	// permanent application setting.
	pendingBugReportUploadMu sync.Mutex
	pendingBugReportUpload   *pendingBugReportUpload
	// guiBugReportShot is the temp path of the main-window PNG captured before
	// the report dialog opens. That path is the token returned to the dialog.
	// Discard removes the file only while this field is still that path, so a
	// close that loses the race with the next capture cannot delete the new
	// picture. It is not config: the picture is only for the next send.
	guiBugReportShotMu sync.Mutex
	guiBugReportShot   string
	// bugReportUploadMu serializes archive creation and retry uploads. Without
	// this, a second submission could remove the first pending archive while a
	// retry is still streaming it to HubCenter.
	bugReportUploadMu sync.Mutex
	// virtualRepositorySyncScheduleMu coalesces rapid local edits into one Hub
	// synchronization and keeps an offline edit queued for bounded retry.
	virtualRepositorySyncScheduleMu sync.Mutex
	virtualRepositorySyncStateMu    sync.Mutex
	virtualRepositorySyncTimer      *time.Timer
	// virtualRepositorySyncGeneration advances after every local virtual
	// repository mutation. A sync run compares it around its network phase so
	// it never applies an older snapshot over a newly saved local change.
	virtualRepositorySyncGeneration atomic.Uint64
	// headerCloudSearchSeq and headerDataDirSearchSeq let a newer header
	// search stop the previous one's file reads. Keystrokes overlap otherwise.
	headerCloudSearchSeq   atomic.Uint64
	headerDataDirSearchSeq atomic.Uint64
	// virtualRepositoryBackgroundSyncs counts automatic sync work that should
	// block the manual Sync button: the short debounce queue and an active run.
	// Failed-retry waits deliberately do not increment this counter so a Hub or
	// SSH outage cannot leave the UI stuck on "syncing" for minutes.
	virtualRepositoryBackgroundSyncs atomic.Int32
	// Background-sync UI phase/message fields are guarded by
	// virtualRepositorySyncScheduleMu (same lock as the retry timer).
	virtualRepositorySyncPhase         string
	virtualRepositorySyncStatusMessage string
	// virtualRepositorySyncRepairRepositoryID identifies the remote repository
	// that caused a recoverable automatic-sync failure. It is exposed as
	// structured status metadata so the UI never has to parse an error string.
	virtualRepositorySyncRepairRepositoryID string
	virtualRepositorySyncAttempt            int
	virtualRepositorySyncNextRetryAt        time.Time
	virtualRepositorySyncTimerBlocksUI      bool

	// Managers to reduce struct complexity
	managers                     *AppManagers
	semanticInvocationMu         sync.Mutex
	semanticExecutionCoordinator *tool.SQLiteSemanticExecutionCoordinator
	semanticInvocationStore      *tool.SQLiteInvocationGrantStore
	semanticPlanExecutionStore   *tool.SQLitePlanExecutionStore
	semanticRouteStateStore      *tool.SQLiteRouteStateStore
	semanticHostCallJournal      *tool.SQLiteHostCallJournal
	semanticArtifactStore        *tool.SQLiteArtifactStore
	hopJITPersistence            hopJITPersistenceState
	hopJITRuns                   hopJITRunState
	semanticDynamicContracts     agentservice.DynamicCapabilityContractRegistry
	semanticDynamicPublisher     *agentservice.DynamicCapabilityContractPublisher
	// codingCaps is the single owner of every desktop Coding capability:
	// the R1a authenticated semantic-task relation authority, per-owner task
	// sessions, ingress tokens, workspace handles, generation fences and the
	// continuation chain. All rules that mint, chain, fence, or revoke live
	// on desktopCodingCapabilityIssuer; App only delegates.
	codingCaps desktopCodingCapabilityIssuer
	// semanticEffectReceiptWorker is the generic reconciliation loop for
	// receipt-bound dynamic effects. It owns no sources yet; channel/provider
	// integrations register their binding-specific receipt source here.
	semanticEffectReceiptWorker        *agentservice.DynamicEffectReceiptWorker
	semanticInvocationKey              []byte
	testHomeDir                        string // For testing purposes
	botCatalogMcpsDir                  string // optional override for bot catalog mcps/
	botCatalogSkillsLock               string // optional override for skills-lock.json
	testSkillMarketLoginAttemptTimeout time.Duration
	downloadCancelers                  map[string]*downloadCanceler
	downloadMutex                      sync.Mutex
	skillInstallConfirm                sync.Map
	IsInitMode                         bool
	IsAutoStart                        bool
	// fileCompanion owns the companion window's session state and Darwin latch.
	fileCompanion       *fileCompanionRuntime
	fileCompanionInitMu sync.Mutex
	processHooks        desktopProcessHooks
	// mainWindowHidden suppresses startup recovery from revealing the main
	// window during a companion-only launch.
	mainWindowHidden atomic.Bool
	// companionHidMainWindow records that the companion took over the screen
	// from a visible main window: hiding the companion gives the workbench
	// back. It stays false for a companion-only launch, whose main window is
	// pending rather than displaced.
	companionHidMainWindow atomic.Bool
	mainWindowHTMLReady    atomic.Bool
	mainWindowPending      atomic.Bool
	domReadyFinished       atomic.Bool
	// secondInstanceQueue holds launch handoffs that arrive before
	// ServiceStartup finishes. The single-instance listener starts inside
	// application.New — before the main window exists and before a.ctx is set —
	// so acting on one immediately would drop it.
	secondInstanceMu    sync.Mutex
	secondInstanceReady bool
	secondInstanceQueue []secondInstanceLaunch
	// fileCompanionNotesReply caches whether the Hub records host replies. It
	// stays false until a list request succeeds on a Hub that supports them,
	// so an updated desktop talking to an older Hub keeps answering locally.
	fileCompanionNotesReply atomic.Bool
	// fileCompanionNotesReview caches whether reader notes wait for host
	// review. The discussion watcher only answers approved notes there.
	fileCompanionNotesReview atomic.Bool
	envCheckMu               sync.Mutex    // Serializes CheckEnvironment runs across frontend/backend triggers
	envCheckRunning          bool          // True while a CheckEnvironment run is active
	envCheckDoneCh           chan struct{} // Closed when the active CheckEnvironment run completes
	envBgProbeDone           atomic.Bool   // Ensures background health probe runs at most once per startup
	envAutoRepairTriggered   atomic.Bool   // Prevents infinite background auto-repair loops when offline
	installMutex             sync.Mutex
	// legacyInstallResults stores the latest structured outcome for the
	// compatibility InstallSkill API. The Wails method historically returns
	// only error, so the result is exposed through InstallSkillDetailed while
	// keeping the old binding source-compatible.
	legacyInstallResultsMu sync.Mutex
	legacyInstallResults   map[string]LegacySkillInstallResult
	// legacyDetailedMu serializes the clear-call-read sequence used by the
	// *Detailed compatibility wrappers.  The underlying legacy methods already
	// serialize filesystem mutations with installMutex, but without this second
	// lock two concurrent detailed calls for the same Skill could overwrite the
	// process-local result map and return the other request's outcome.
	legacyDetailedMu sync.Mutex
	// legacySkillWriteFile is intentionally narrow and test-overridable. It
	// keeps settings/metadata atomic writes behind one adapter so failure
	// injection can verify the durable install rollback contract.
	legacySkillWriteFile func(string, []byte) error
	// legacySkillClearCompensation is a narrow test seam for the post-commit
	// cleanup boundary. Production uses the durable queue implementation; tests
	// can force cleanup failure and verify committed/pending recovery semantics
	// without relying on platform-specific file permission behavior.
	legacySkillClearCompensation func(string, string, string) error
	// skillDeleteClearCompensation is the equivalent narrow seam for the
	// shared DeleteNLSkill adapter. Production leaves it nil; tests can force
	// the queue-clear boundary to fail and verify that an audited deletion
	// remains committed while cleanup stays pending across restart.
	skillDeleteClearCompensation       func(string, string, string) error
	toolInstallLocks                   map[string]bool // Track which tools are currently being installed
	toolLockMutex                      sync.Mutex      // Mutex for toolInstallLocks map
	remoteSessions                     *RemoteSessionManager
	remoteInfraMu                      sync.RWMutex         // publishes remote infrastructure pointers after initialization
	remoteWatches                      *remoteWatchRegistry // remote-control live mirror watches; nil until first watch_task op
	viewerSubMu                        sync.Mutex
	viewerSubs                         []func(viewerEvent)
	testEmit                           func(name string, data ...interface{})
	remoteActivationBackgroundDisabled bool // test-only: skip post-activation background connect
	browserSessions                    *BrowserAgentManager
	powerStateMutex                    sync.Mutex
	powerStateProcess                  *exec.Cmd
	screenDimCancel                    context.CancelFunc // cancels the screen-dim goroutine
	workstationCancel                  context.CancelFunc // cancels the workstation-mode anti-lock goroutine
	workstationPowerRequest            uintptr            // Windows process-level PowerCreateRequest handle
	mcpRegistry                        *MCPRegistry
	goModule                           *goModuleRuntime
	localMCPManager                    *LocalMCPManager
	skillExecutor                      *SkillExecutor
	cachedSkillScanner                 *CachedSkillScanner
	skillRunner                        *SkillRunner
	maclawAppInstallMixedSkill         func(source, id, installRef string) error
	sessionStarter                     *CodingSessionStarter
	skillMarketClient                  *SkillMarketClient
	skillMarketAutoLoginRunning        atomic.Bool
	skillMarketAutoLoginNextAttempt    atomic.Value // stores time.Time; throttles failed machine-login retries
	// petStoreSessionRefreshMu prevents several initial Pet Store requests
	// (listings, account, and rankings) from all exchanging the same expired
	// session at once when the embedded market opens.
	petStoreSessionRefreshMu sync.Mutex
	// expertMarketBaseMu guards the HubCenter chosen for Expert Market reads.
	// Official nodes do not all store that catalogue, so the first request
	// probes them and keeps the node that actually has this account's listings.
	expertMarketBaseMu    sync.Mutex
	expertMarketBase      string
	expertMarketBaseToken string
	expertMarketBaseUntil time.Time
	expertMarketProbe     chan struct{}
	skillLifecycle        *SkillLifecycleManager
	gossipClient          *GossipClient
	gossipAutoPublish     *AutoPublishTrigger
	evolutionPipeline     *skill.EvolutionPipeline
	// evolutionAuditWriter is a narrow dependency-injection seam for lifecycle
	// transaction tests. Production leaves it nil so strict audit events use the
	// durable core sink; tests can deterministically fail the final-audit phase
	// without relying on platform-specific filesystem permissions.
	evolutionAuditWriter func(string, map[string]string) error
	// Maclaw capability evolution components
	riskAssessor      *RiskAssessor
	policyEngine      *PolicyEngine
	auditLog          *AuditLog
	llmSecurityReview *LLMSecurityReview
	mdnsScanner       *MDNSScanner
	projectScanner    *ProjectScanner
	toolDefGenerator  *ToolDefinitionGenerator
	toolRouter        *ToolRouter

	unifiedClassifier *intent.UnifiedIntentClassifier // UIC: shared three-layer intent classifier
	classifierOnce    sync.Once                       // guards single creation of unifiedClassifier + gateIntentClassifier
	// classifierMu guards the **publication** of unifiedClassifier (§19.67).
	//
	// classifierOnce 只保证「只创建一次」，**不保证「读者看得见」** —— 不调 Do
	// 的读者与写的人之间没有 happens-before，race detector 会报出数据竞争
	// （写方：initEarlyClassifier；读方：newIMMessageHandler 构造 IM 处理器时
	// 抄的那一份）。这把锁给并发读者一条安全的读路，语义不变。
	classifierMu             sync.Mutex
	embeddingActivated       atomic.Bool  // ensures activateEmbedderAsync runs at most once
	intentEmbeddingActive    atomic.Bool  // ensures UIC-only embedding activation runs at most once
	frontendDOMReady         atomic.Bool  // set when Wails OnDomReady fires (may be about:blank)
	frontendHTMLReady        atomic.Bool  // set when index.html boot-ping arrives
	frontendReactReady       atomic.Bool  // set when main.tsx boot-ping arrives
	startupAutoResumeStarted atomic.Bool  // ensures restart auto-resume sweep runs once
	hubVersionToastPending   atomic.Value // map[string]interface{}; replayed in markFrontendReactReady (events before React loads are lost)
	// pendingForegroundRounds buffers foreground-round-started events emitted
	// before main.tsx subscribes (startup auto-continuations race the boot
	// ping); replayed in markFrontendReactReady, same pattern as the toast.
	pendingForegroundRoundsMu sync.Mutex
	pendingForegroundRounds   map[string]AIAssistantStreamEvent
	// turnStartedAt remembers when each backend-initiated round was announced
	// (request_id -> time.Time) so its terminal response can carry elapsed_ms
	// even on paths that never pass through runAIAssistantMessageAsyncForUser
	// (goal/session continuations, MCP tasks, ACP). emitAIAssistantResponse
	// consumes the entry.
	turnStartedAt            sync.Map
	frontendEnvCheckDone     atomic.Bool // set when env-check-done has been emitted
	frontendEnvCheckPromoted atomic.Bool // set when compact splash has been dismissed from Go
	// splashPaintsDuringStartup is set for the normal click launch, where the
	// WebView is created on the UI thread while startup runs. Callers that
	// show the window only after startup returns leave it false: nothing can
	// paint during their wait, so they keep the short bound.
	splashPaintsDuringStartup atomic.Bool
	// startupConfigReady opens the environment check. It is set after the
	// data-directory migration and LoadConfig, so that check reads the final
	// directory. Shutdown and a panic set it too, so the waiter stays inside
	// startupSplashYieldLimit.
	startupConfigReady atomic.Bool
	// startupSuperseded is set when shutdown starts while the background
	// startup body is still running. The splash yield returns, and the
	// embedding load does not start.
	startupSuperseded       atomic.Bool
	embeddingMu             sync.Mutex
	intentEmbedder          embedding.Embedder // local model held for UIC and reused when vector search is enabled
	intentEmbedderPath      string             // absolute/loader-provided path for the shared local embedding runtime
	localL3Once             sync.Once          // guards localL3
	localL3                 *locall3.Runtime   // local intent L3 (head matching intentEmbedder); see app_local_intent.go
	usageTracker            *tool.UsageTracker
	goalContinuation        *GoalContinuationEngine
	experienceEvents        *lifecycle.EventTrail
	experienceSink          lifecycle.EventSink
	experienceExtractor     *ExperienceExtractor
	llmEndpointFailuresOnce sync.Once
	llmEndpointFailures     *llmEndpointFailureGate
	orchestrator            *Orchestrator
	sharedContext           *SharedContextStore
	toolSelector            *ToolSelector
	skillHubClient          *SkillHubClient
	capabilityGapDetector   *CapabilityGapDetector
	agentRegistry           *agent.AgentRegistry
	agentRegistryOnce       sync.Once
	ohModules               openhumanModules
	lastModelRouteMu        sync.RWMutex
	lastModelRoute          modelRouteDecision // last turn routing decision (debug/settings)
	stopHubTicker           chan struct{}      // signals the 24h recommendation refresh goroutine to stop
	hubUpdCache             *hubUpdateCache
	hubCenterCacheMu        sync.Mutex                      // guards lazy HubCenter cache/persister initialization
	hubCenterCache          *remote.HubCenterSelectionCache // shared cache from corelib/remote
	hubCenterPersister      *guiHubCenterPersister          // persister for HubCenter URL config
	oauthMu                 sync.Mutex
	oauthCancel             context.CancelFunc
	oauthGeneration         uint64
	credentialStore         *oauth.FileCredentialStore  // independent OAuth credential storage (credentials.json)
	anthropicOAuthParams    *oauth.AnthropicOAuthParams // in-progress Anthropic OAuth params
	copilotDeviceCode       string                      // in-progress GitHub Copilot device code
	copilotPollInterval     int                         // Copilot device code poll interval
	copilotPollCtx          context.Context             // Copilot device code polling context
	githubLogin             *githubLoginFlow            // in-progress GitHub account device login
	githubOwnedGen          uint64                      // oauth generation owned by the GitHub login above
	githubTokenOnce         sync.Once                   // seeds githubTokenCache lazily on first use
	githubTokenCache        atomic.Value                // string: connected account OAuth token ("" = none)
	kimiLogin               *kimiCodeLogin              // in-progress Kimi Code device login
	kimiOwnedGen            uint64                      // oauth generation owned by the Kimi login above
	minimaxLogin            *minimaxCodeLogin           // in-progress MiniMax Code device login
	minimaxOwnedGen         uint64                      // oauth generation owned by the MiniMax Code login above
	qoderLogin              *qoderLoginFlow             // in-progress Qoder device login
	qoderOwnedGen           uint64                      // oauth generation owned by the Qoder login above
	cursorLogin             *cursorLoginFlow            // in-progress Cursor deep-link login
	cursorOwnedGen          uint64                      // oauth generation owned by the Cursor login above
	devecoLogin             *devecoLoginFlow            // in-progress DevEco Code browser login
	devecoOwnedGen          uint64                      // oauth generation owned by the DevEco Code login above
	geminiUltraLogin        *geminiUltraLoginFlow       // in-progress Gemini Ultra browser login
	geminiUltraOwnedGen     uint64                      // oauth generation owned by the Gemini Ultra login above
	traeLogin               *traeLoginFlow              // in-progress Trae device login
	traeOwnedGen            uint64                      // oauth generation owned by the Trae login above
	lobsterLogin            *lobsterLoginFlow           // in-progress LobsterAI browser login
	lobsterOwnedGen         uint64                      // oauth generation owned by the LobsterAI login above
	zhipuLogin              *zhipuLoginFlow             // in-progress Zhipu (智谱) online login
	zhipuOwnedGen           uint64                      // oauth generation owned by the Zhipu login above
	devinLogin              *devinLoginFlow             // in-progress Devin account login
	devinSaveMu             sync.Mutex                  // serializes Devin credential writes
	// Smart session components
	memoryStore           *memory.Store
	memoryStoreMu         sync.RWMutex
	memRuntime            atomic.Pointer[memoryRuntimeState]
	memRuntimeGeneration  atomic.Uint64
	sceneIndexCacheMu     sync.Mutex
	sceneIndexCacheGen    uint64
	sceneIndexCacheLimit  int
	sceneIndexCache       []memory.SceneRecord
	sceneIndexCacheAt     time.Time
	answerCacheMu         sync.Mutex
	answerCache           *answerCacheStore
	aiAssistantUIStateDB  *aiAssistantUIStateDatabase
	bubaoChatStateDB      *bubaoChatStateDatabase
	bubaoLineDB           *bubaoLineDatabase
	maclawAppRunHistoryDB *maclawAppRunHistoryDatabase
	maclawAppApprovalDB   *maclawAppApprovalDatabase
	maclawAppInstallDB    *maclawAppInstallDatabase
	configManager         *ConfigManager
	templateManager       *remote.SessionTemplateManager
	contextResolver       *SessionContextResolver
	sessionPrecheck       *SessionPrecheck
	conversationArchiver  *ConversationArchiver
	sessionCheckpointer   *SessionCheckpointer
	startupFeedback       *SessionStartupFeedback
	imHandler             *IMMessageHandler
	// arxivSearchMu guards the one in-memory expansion for the companion
	// search dialog. A later page of the same goal reuses it, so the model
	// is not called again.
	arxivSearchMu   sync.Mutex
	arxivSearchSlot arxivSearchSlot
	// arxivExpand, when set, replaces the model call. Tests inject it.
	// A nil hook uses imHandler.LLMClassify. A missing handler falls back
	// to the words the reader typed.
	arxivExpand                       func(ctx context.Context, goal string) (arxivExpansion, error)
	ioRelay                           *SessionIORelay
	aiConversationMemory              *agent.ConversationMemory
	conversationMemoryMu              sync.Mutex
	aiConfirmationStore               *aiConfirmationStore
	confirmationStoreMu               sync.Mutex
	swarmOrchestrator                 *swarm.SwarmOrchestrator
	swarmInitOnce                     sync.Once // per-App; package-level Once would skip init for later test Apps
	memoryCompressor                  *MemoryCompressor
	memoryMaintenance                 *memory.Maintenance
	memoryPipelineMu                  sync.RWMutex // guards memPipeline replacement and use
	memPipeline                       *memory.Pipeline
	memoryPipelineDebounce            time.Duration
	memoryPipelineMaxWait             time.Duration
	disableBackgroundEmbeddingForTest bool
	memoryPipelineScheduleMu          sync.Mutex
	memoryPipelineTimer               *time.Timer
	memoryPipelineScheduleSeq         uint64
	memoryPipelineFirstScheduledAt    time.Time
	memoryPipelineNextFireAt          time.Time
	memoryPipelinePeriodic            bool
	memoryPipelineRetryActive         bool
	memoryPipelineRunCancel           context.CancelFunc
	memoryPipelineRunSeq              uint64
	memoryPipelineRunActive           bool
	memoryEvolutionLLMFingerprint     string
	foregroundAgentLoops              atomic.Int64
	repoWikiMu                        sync.Mutex
	repoWikiRuns                      map[string]*repoWikiRun
	repoWikiErrors                    map[string]string
	repoWikiRevisions                 map[string]uint64
	repoWikiGate                      chan struct{}
	repoWikiMaintenanceSleeping       map[string]*repoWikiMaintenanceWaiter
	repoWikiPending                   map[string]repoWikiPendingRun
	compressorMu                      sync.Mutex // guards lazy creation of memoryCompressor
	scheduledTaskManagerMu            sync.Mutex // guards lazy scheduler creation across concurrent IM gateways
	scheduledTaskManager              *scheduler.Manager
	runWindowManagerMu                sync.Mutex
	runWindowManager                  *runWindowManager
	// scheduleTargetCatalogs maps delivery channel → target list (groups/users).
	// Agent tools use channel as a parameter; new IM platforms only register here.
	scheduleTargetCatalogs            *scheduler.TargetCatalogRegistry
	scheduleTargetListCache           *scheduler.TargetListCache
	scheduleTargetCatalogsOnce        sync.Once
	deliveryStateStoreCached          *scheduler.DeliveryStateStore
	deliveryStateStoreOnce            sync.Once
	scheduleDispatchBindings          *scheduleDispatchBindingStore
	scheduleDispatchBindingsOnce      sync.Once
	remoteInfraOnce                   sync.Once   // guards ensureRemoteInfra initialization
	remoteInfraReady                  atomic.Bool // fast-path check for ensureRemoteInfra
	backgroundUpdateOnce              sync.Once   // guards startBackgroundUpdateChecks single loop
	startupEnvironmentCheckOnce       sync.Once   // guards the automatic CheckEnvironment(false) startup check
	warmupDone                        atomic.Bool // true after WarmupTools + WarmupHTTPConn complete
	mcpAutoDiscovery                  *MCPAutoDiscovery
	llmPromptCache                    *corelib.LLMPromptResponseCache
	llmPromptCacheDir                 string
	llmPromptCacheMu                  sync.Mutex
	localCacheHitRateStates           sync.Map // provider string → *localLLMCacheHitRateState
	toolVersionCache                  *ToolVersionCache
	securityFirewall                  *SecurityFirewall
	securityRiskAnalyzer              *SecurityRiskAnalyzer
	hubSecurityCache                  hubSecurityCache
	digitalEmployeeAuthCache          digitalEmployeeAuthorizationCache
	hubViewerTokenRecoveryNextAttempt atomic.Value // stores time.Time; throttles failed viewer-token recovery
	capabilitySyncRunning             atomic.Bool
	capabilitySyncNextAttempt         atomic.Value // stores time.Time; throttles heartbeat-triggered managed sync retries and steady-state re-syncs
	hubMarketplaceUnsupported         atomic.Bool  // capability discovery: hub doesn't have marketplace API
	hubMarketplace404URL              atomic.Value // stores the hub URL (string) that returned 404
	// hubInvitationStatusRouteFallback records Hub URLs that do not yet expose
	// the lightweight invitation-status endpoint. It avoids a 404 before every
	// compatibility poll during rolling deployments.
	hubInvitationStatusRouteFallback sync.Map // hub URL (string) -> expiry time.Time
	managedDeploymentIDs             sync.Map // capability_ref (string) -> true; cached from last sync
	contextBridge                    *ContextBridge
	aiTrace                          *AITraceService
	taskOrchestrator2                *TaskOrchestrator2
	// Buddy companion display over USB serial (see buddy_service.go).
	buddyMu sync.Mutex
	// buddyCfgWrite serializes buddy.json updates. A device sound report must
	// not save a stale enabled=true over an uncheck that just released the port.
	buddyCfgWrite     sync.Mutex
	buddyRunner       *service.Runner
	buddyCancel       context.CancelFunc
	buddyDone         chan struct{}
	buddyCfg          buddyConfig
	buddyLastSnapshot string
	buddyLastPushAt   time.Time
	// Last resolved ambient weather snapshot. Hardware re-attaches and the
	// periodic loop reuse it while it sits inside the device expiry window
	// instead of re-running the weather pipeline. ambientResolveMu
	// serializes the resolve itself so a loop tick colliding with a device
	// attach cannot double-spend a search + LLM request.
	ambientWeatherMu   sync.Mutex
	ambientWeather     deviceAmbientWeather
	ambientWeatherAt   time.Time
	ambientResolveMu   sync.Mutex
	qqBotGateway       *qqBotGatewayManager
	telegramGateway    *telegramGatewayManager
	slackGateway       *slackGatewayManager
	messengerGateway   *messengerGatewayManager
	weixinGateway      *weixinGatewayManager
	lansengerGateway   *lansengerGatewayManager
	lansengerGateways  *lansengerGatewayRegistry
	localStartMenu     *localStartMenuService
	localStartMenuMu   sync.Mutex
	lansengerWatch     *lansengerWatchService
	lansengerWatchOnce sync.Once
	thirdPartyGateway  *thirdPartyGatewayManager
	acpHost            *acpHost // Mode B: loopback ACP for VS Code programming agent
	acpHostMu          sync.Mutex
	mcpHost            *mcpHost // Inbound MCP: other tools create and read tasks on this GUI
	mcpHostMu          sync.Mutex
	mcpHostSyncMu      sync.Mutex
	mcpRunsMu          sync.Mutex
	mcpRuns            map[string]*mcpRunRecord
	// 布宝派发队列（P2-1）：执行并发上限下的 FIFO 排队项与占用槽位的任务。
	bubaoQueueMu        sync.Mutex
	bubaoQueueEntries   []*bubaoDispatchEntry
	bubaoQueueActive    map[string]bool
	bubaoQueueInFlight  int
	bubaoQueueSeq       int64
	bubaoQueuePumping   bool
	bubaoQueuePumpAgain bool
	// mcpRunArchive keeps replaced rounds so get_task and read_log can ask
	// for one run_id. The live map only holds the current round.
	mcpRunArchive map[string][]*mcpRunRecord
	// mcpChildPending holds a child result that landed before the run listed
	// that child. Admission and finish apply it. Capped at mcpChildPendingLimit.
	mcpChildPending map[string]mcpChildView
	// mcpTurnHeld is the follow-up that may install the next run. It closes
	// the gap where two sends both still see needs_confirmation.
	mcpTurnHeld map[string]uint64
	mcpTurnSeq  map[string]uint64
	mcpAccess   mcpAccessStore
	mcpPinsMu   sync.Mutex
	mcpPins     map[string]mcpModelPin
	mcpReqMu    sync.Mutex
	mcpReqs     map[string]*mcpClientRequest
	mcpReqOrder []string
	mcpReqTombs map[string]mcpRequestTomb
	// mcpStateDir is the durable MCP host directory. Tests set it to a temp
	// dir. An empty dir under testing.Testing does not touch the user data dir.
	mcpStateDir string
	// mcpDiskMu serializes snapshot writes. The writer recaptures after taking
	// this lock, so an older snapshot cannot replace a newer one.
	mcpDiskMu           sync.Mutex
	mcpDurableOnce      sync.Once
	mcpExpiredMu        sync.Mutex
	mcpExpired          map[string]time.Time
	mcpConfirmIDs       map[string]string
	imGatewaySyncMu     sync.Mutex
	passthroughRegistry *PassthroughRegistry
	// configMu serializes writers (load/mutate/publish). Hot-path readers do NOT
	// take configMu: they copy from configSnap (atomic.Pointer to an immutable
	// AppConfig). Writers always publish a fresh heap snapshot via
	// publishConfigLocked; invalidation stores nil.
	// Disk I/O uses configDiskMu and must not hold configMu.
	configMu   sync.Mutex
	configSnap atomic.Pointer[corelib.AppConfig]
	// nlSkillsSnap holds the skill table separately so config snaps and token
	// patches stay small. Always published together with configSnap.
	nlSkillsSnap atomic.Pointer[[]corelib.NLSkillEntry]
	// configCache / configCacheValid are write-side mirrors kept under configMu
	// for mutation helpers and for unit tests that seed App{} composites.
	// Prefer publishedConfig() / publishConfigLocked for all production paths.
	configCache      corelib.AppConfig
	configCacheValid bool
	// configFileState validates disk-backed snapshots across processes. A nil
	// state is used only before the first disk read/write or for legacy test seeds.
	configFileState      atomic.Pointer[configFileFingerprint]
	configWritesInFlight atomic.Int32
	configDiskMu         sync.Mutex // serializes config storage writes
	configStoreMu        sync.Mutex
	configStore          *config.SQLiteStore
	configStoreJSONPath  string
	// pendingDataDirReset is set under configMu when the effective data dir
	// changes; drainPendingDataDirReset must run only after releasing configMu
	// so DB/memory teardown never blocks LoadConfig readers.
	pendingDataDirReset atomic.Bool
	// dataDirResetMu serializes the full path-bound teardown and lets one
	// drain coalesce changes published while that teardown was running. A
	// second config change may be published while the first drain is already
	// inside teardown; without this mutex both drains would consume the
	// migration source and migrate overlapping coding epochs concurrently.
	dataDirResetMu sync.Mutex
	// pendingDataDirMigrationSource records the pre-switch data directory for
	// the coding authorization stores. The reset drain consumes it after the
	// old stores have been quiesced so their durable history can be copied
	// without copying live capabilities.
	pendingDataDirMigrationSource atomic.Value // stores string
	// pendingConfigDiskWrite is set when loadConfigLocked produced an in-memory
	// config that must be written after releasing configMu (first-run bootstrap,
	// legacy migration materialize, pet-field migration). Unified drain is
	// runConfigPostUnlock → drainPendingConfigDiskWrite.
	pendingConfigDiskWrite     atomic.Bool
	effectiveBaseDir           atomic.Value // stores string
	tokenUsageMu               sync.Mutex   // guards AccumulateLLMTokenUsage + pending flush
	tokenUsagePending          map[string]*pendingLLMTokenDelta
	tokenUsageFlushScheduled   bool
	ssoPolling                 *ssoPollingSession // active embedded SSO polling session
	ssoPollingMu               sync.Mutex         // guards ssoPolling
	interactionInfraOnce       sync.Once          // guards ensureInteractionInfra initialization
	interactionInfraDone       atomic.Bool
	hubClientEnsureMu          sync.Mutex
	aiAssistantReadyAt         atomic.Int64
	aiAssistantFirstChatLogged atomic.Bool
	docGenerator               *swarm.SwarmDocGenerator // cached PDF doc generator
	mermaidRasterReady         atomic.Bool
	mermaidRasterGaveUp        atomic.Bool
	mermaidRasterSkipLogged    atomic.Bool
	mermaidRasterPauseUntil    atomic.Int64
	mermaidRasterSeq           atomic.Uint64
	mermaidRasterWait          sync.Map
	mermaidReadyOnce           sync.Once
	mermaidReadyCh             chan struct{}
	mermaidRasterCacheMu       sync.Mutex
	mermaidRasterCache         []mermaidCachedPNG
	workflowEngine             *workflow.WorkflowEngine        // TEST ONLY: never instantiated in production. Always nil at runtime.
	workflowV2                 *workflowV2State                // V2 workflow engine (clean state machine)
	workflowArtifactSaver      *deferredArtifactSaver          // shared artifact saver for OwnerID injection
	steeringStore              *steering.Store                 // declarative rule injection (corelib/steering)
	codeEventEmitter           *CodeEventEmitter               // emits code file events to frontend for code preview panel
	codePreviewEventObserver   func(CodeFileEvent)             // test hook; production leaves this nil
	codingKnowledgeStore       *knowledge.CodingKnowledgeStore // independent coding experience store (coding_knowledge.db)
	codingRuntimeStore         *codingruntime.SQLiteStore      // durable local/remote coding attempt ledger
	codingRuntimeStoreMu       sync.Mutex
	codingRuntimeStorePath     string
	codingRuntimeStoreClosed   bool
	// codingAuthorizationDataDir is the coding store epoch directory. It lags
	// GetDataDir during a data-dir switch until old runners/capabilities have
	// been quiesced and durable history migration has reached its commit point.
	codingAuthorizationDataDir atomic.Value                   // stores string
	enterpriseKnowledgeStore   *knowledge.SQLiteStore         // enterprise digital assets local KB (legacy pointer; prefer enterpriseClient)
	enterpriseClient           *enterpriseknowledge.Client    // shared enterprise knowledge client
	enterpriseSync             *enterpriseknowledge.SyncAgent // Hub→local one-way sync for digital assets
	deepCrawlMu                sync.Mutex                     // guards deepCrawlCancel
	deepCrawlCancel            context.CancelFunc             // cancels active deep crawl session
	deepCrawlCtx               context.Context                // active deep crawl context (used to identify ownership)
	deepCrawlMode              string                         // active deep crawl owner: crawl or preview
	floatingAssistant          *FloatingAssistantManager
	floatingAssistantMu        sync.Mutex
	petDuty                    petDutyState
	petRearing                 petRearingState
	petClickMu                 sync.Mutex
	petClickBurst              petClickBurst
	petClickTimer              *time.Timer
	petClickGen                uint64
	petClickEpoch              atomic.Uint64
	petClickClosed             bool
	petClickExit               bool
	agentViewEmissionSeq       atomic.Int64
	agentViewOpenMu            sync.Mutex
	agentViewOpen              map[string]agentViewOpenRecord // view_id → open revision/schema

	// IM audit store (SQLite-backed IM message audit for review/export).
	imAuditStore   *IMAuditStore
	imAuditStoreMu sync.Once

	// Session search store (FTS5 full-text search across historical conversations).
	sessionSearchStore   *session.Store
	sessionSearchStoreMu sync.RWMutex

	// User model (dialectic user modeling with confidence-scored dimensions).
	// 按 owner 隔离（§12.1）：同一台机器上跑着多个助手会话时，
	// A 的偏好不能进 B 的档案 —— 这里一个 owner 一份模型。
	userModels   map[string]*user.Model
	userModelsMu sync.Mutex

	// Evidence collector for user modeling (lazily initialized, per owner).
	evidenceCollectors   map[string]*user.Collector
	evidenceCollectorsMu sync.Mutex

	// Cross-device profile sync state per owner (debounce + last revision).
	profileSyncMu     sync.Mutex
	profileSyncOwners map[string]*profileSyncOwnerState

	// TTS manager (lazy-loaded, auto-unloading).
	ttsManager   *tts.Manager
	ttsManagerMu sync.Mutex
	// hardwareTTSManagers caches non-default device reply voices. Each manager
	// owns an immutable Kokoro voice, so devices can synthesize concurrently
	// without ever mutating the desktop-wide TTS manager.
	hardwareTTSMu       sync.Mutex
	hardwareTTSManagers map[string]*tts.Manager

	// Project Tab session persistence (disk-backed session read/write + cleanup).
	// Hot conversation saves run under tabWorkingDirMu.RLock now, so lazy
	// creation and shutdown reset of the persist handle need their own mutex.
	projectTabSessionPersistMu sync.Mutex
	projectTabSessionPersist   *ProjectTabSessionPersist

	// tabProjectPaths caches tabID -> projectPath mappings in memory to avoid
	// unnecessary disk reads in SendMessageForTab. Populated in CreateProjectTabSession.
	tabProjectPaths sync.Map

	// tabWorkingDirOverrides caches tabID -> user-specified working directory.
	// A working directory is a conversation-tab setting, never a task-path or
	// desktop-global setting. This keeps tabs that share a task independent.
	tabWorkingDirOverrides sync.Map
	// tabWorkingDirMu serializes each durable directory update with its runtime
	// publication. Without it, two rapid picker completions could persist one
	// directory while leaving the live owner cache pointed at the other.
	// Conversation persistence takes the shared RLock for ordinary per-tab
	// saves/loads so tabs do not queue behind each other; lifecycle operations
	// (create/close/clear/delete/directory changes) take the exclusive Lock.
	tabWorkingDirMu sync.RWMutex
	// tabConversationLocks stripes per-tab conversation read-modify-write
	// operations. Holding tabWorkingDirMu.RLock allows different tabs to save
	// concurrently; a tab's own saves and clears still serialize on its stripe.
	tabConversationLocks [64]sync.Mutex
	// deletingProjectTasks stays set after DeleteTask releases tabWorkingDirMu
	// and while session rows and the task directory are still being removed.
	// Create and save re-check it under the lock so a queued flush cannot
	// write those files back.
	deletingProjectTasks sync.Map
	// deletingProjectTabs is the tab id of a session file DeleteTask is
	// removing. The expert tab file has no project path, and a project tab
	// flush can arrive after its path cache was cleared, so the path
	// tombstone alone does not cover every writer. Project tab ids stay set
	// for the process lifetime. The shared expert tab id is cleared when
	// DeleteTask returns, because the next task of that expert reuses it.
	deletingProjectTabs sync.Map
	// assistantSessionWorkingDirs bridges a UI tab's private directory to its
	// runtime session owner, which is the identity used by tools and prompts.
	assistantSessionWorkingDirs sync.Map
	// expertSessionTaskPaths records the task whose execution directory is
	// bound to an expert session. Keyed by that task's session userID. A new
	// task has its own key, so another task's directory must not be copied
	// onto it from the shared expert tab.
	expertSessionTaskPaths sync.Map
	// expertTabSessionOwners is the task session currently bound to an expert
	// tab. The directory chip addresses a tab id; tools address the task session.
	expertTabSessionOwners sync.Map

	// ACP conversations need a private owner even when they use one workspace.
	acpSessionWorkingDirs sync.Map // ACP ownerID -> normalized working directory

	// sessionEventScopeIDs caches userID -> event_scope_id (tab ID) mappings.
	// Populated when SendAIAssistantMessage receives a request with event_scope_id.
	// Used by workflow event emission to include the scope ID in all events.
	sessionEventScopeIDs sync.Map

	// Sticky VE session caches: (veID -> sessionID) and (sorted participant key -> sessionID).
	// Ensures conversations with the same VE/group always reuse the same session unless archived.
	veSessionCache           sync.Map // string -> string
	groupSessionCache        sync.Map // string -> string
	groupSessionReturnVEIDs  sync.Map // sessionID -> []string
	veDefaultResponder       sync.Map // sessionID -> participantID
	veSessionActiveCache     sync.Map // string -> time.Time
	veDetailRefreshCache     sync.Map // sessionID -> *veDetailRefreshState
	veDiscoverableCache      sync.Map // hubURL/token/localID -> veDiscoverableCacheEntry
	veDiscoverableCacheEpoch atomic.Uint64

	// VE session renewal tracking (closed session -> renewed session mapping).
	veSessionRenewalMap sync.Map // closedSessionID -> *veSessionRenewalEntry

	// Capability market sync: permanently skipped capabilities (with TTL).
	capabilitySyncPermanentSkips sync.Map // capability ID -> time.Time

	// Skill operation recorder: records tool calls and generates portable skills.
	skillRecorder *SkillOperationRecorder

	// Notification cache: in-memory LRU cache of up to 10 unread notifications.
	notifCache *notificationCache

	// Pinned (置顶) messages shown by the sidebar floating banner. Replaced
	// wholesale by PullPinnedNotifications; see notification_binding.go.
	pinnedNotifs *pinnedCache
	// pinnedPullMu serializes PullPinnedNotifications end to end (fetch →
	// replace → publish). Reconnect, a pinned push, and a revoke can each
	// fire a pull concurrently; without the lock a stale fetch could finish
	// last and its publish would win, leaving the banner stale until the
	// next event. With it, completion order == publish order.
	pinnedPullMu sync.Mutex

	// Pinned-banner button presses on this computer. Closed when the data
	// directory changes so the next press opens the file in the new directory.
	pinnedBannerAckOnce sync.Once
	pinnedBannerAcks    pinnedBannerAckDB

	// permissionSnapshotOnce builds the dual-eval permission snapshot at most
	// once per App (docs/design/tool-routing-improvement-plan-zh.md Phase 1,
	// R3). The snapshot is immutable, so the core loop's dual-eval harness can
	// hold the returned pointer without further synchronization.
	permissionSnapshotOnce sync.Once
	permissionSnapshotVal  *permission.Snapshot
	permissionSnapshotErr  error
}

type pendingBugReportUpload struct {
	zipPath       string
	includedFiles int
}

type pendingBugReportUploadMetadata struct {
	ZipPath       string `json:"zip_path"`
	IncludedFiles int    `json:"included_files"`
}

func (a *App) ensureExperienceLifecycleSink(stores ...*memory.Store) lifecycle.EventSink {
	if a == nil {
		return lifecycle.NoopEventSink{}
	}
	if a.experienceEvents == nil {
		a.experienceEvents = lifecycle.NewEventTrail(512)
	}
	if a.experienceSink == nil {
		a.experienceSink = &lifecycle.AttributingEventSink{Sink: a.experienceEvents, Resolve: a.resolveExperienceProviderForAttribution}
	}
	if a.usageTracker != nil {
		a.usageTracker.SetExperienceEventSink(a.experienceSink)
	}
	var store *memory.Store
	if len(stores) > 0 {
		store = stores[0]
	} else {
		store = a.currentSharedMemoryStore()
	}
	if store != nil {
		store.SetExperienceEventSink(a.experienceSink)
	}
	return a.experienceSink
}

func (a *App) resolveExperienceProviderForAttribution() lifecycle.Provider {
	store := a.currentSharedMemoryStore()
	if store == nil {
		return nil
	}
	providers := []lifecycle.Provider{memory.NewExperienceProvider(store)}
	if a.skillExecutor != nil {
		// loadSkills uses configMu; do not hold skillExecutor.mu across it.
		skills := a.skillExecutor.loadSkills()
		if len(skills) > 0 {
			providers = append(providers, skill.NewExperienceProvider(skills))
			providers = append(providers, skill.NewGovernanceDraftProvider(skills, skill.SkillMaintenancePlanOptions{MaxActions: 12}))
		}
	}
	// workflowEngine experience provider not used.
	return lifecycle.NewCompositeProvider(providers...)
}

// Safe no-op defaults so callers never need nil checks before tray is ready.
var OnConfigChanged func(corelib.AppConfig) = func(corelib.AppConfig) {}
var UpdateTrayMenu func(string) = func(string) {}
var UpdateTrayVisibility func(bool) = func(bool) {}

// UpdateComputerUseTray refreshes tray Computer Use submenu labels/enabled state.
// Set by platform tray setup (Windows); no-op elsewhere.
var UpdateComputerUseTray func() = func() {}

// ShowNotification displays a system tray balloon/toast notification.
// title is the notification title, message is the body text.
// iconFlag: 0=none, 1=info, 2=warning, 3=error
var ShowNotification func(title, message string, iconFlag uint32) = func(string, string, uint32) {}

// FlashAndBeep draws attention at the taskbar or dock.
// On Windows the tray balloon plays the notification sound.
// Set by platform-specific tray setup code.
var FlashAndBeep func() = func() {}

// IsMainWindowVisible reports whether the main window is currently shown.
// Set by platform tray setup; defaults to visible so headless/test
// environments treat the window as visible.
var IsMainWindowVisible func() bool = func() bool { return true }

// NewApp creates a new App application struct
func NewApp() *App {
	bgCtx := context.Background()
	app := &App{
		ctx:               nil,
		downloadCancelers: make(map[string]*downloadCanceler),
		toolInstallLocks:  make(map[string]bool),
		floatingAssistant: nil,
		managers:          NewAppManagers(bgCtx),
		hubUpdCache:       newHubUpdateCache(),
		hubCenterCache:    remote.NewHubCenterSelectionCache(60 * time.Second),
		toolVersionCache:  NewToolVersionCache(),
		notifCache:        newNotificationCache(),
		pinnedNotifs:      &pinnedCache{},
	}
	// Runtime image refusals recorded by the shared agent loop persist through
	// this App instance (see vision_runtime_evidence.go).
	visionRuntimeEvidenceApp.Store(app)
	// The legacy direct-search chain (embedded hub mobile search, provider
	// paths) selects browser fallback engines under the same persisted
	// strategy as the main web_search path. Reading it per call keeps saved
	// changes effective without restarting.
	websearch.SetWebSearchStrategyProvider(app.effectiveWebSearchStrategy)
	// The extractor reads this provider on every request, so persisted setting
	// changes apply immediately. Env variables still override it for emergency
	// rollback before a GUI configuration can be loaded.
	agent.SetOfficeReadConfigProvider(func() agent.OfficeReadConfig {
		cfg, err := app.LoadConfig()
		if err != nil {
			return agent.OfficeReadConfig{}
		}
		return agent.CloneOfficeReadConfig(agent.OfficeReadConfig{
			Engine:       cfg.OfficeReadEngine,
			Formats:      cfg.OfficeReadFormats,
			Fallback:     cfg.OfficeReadFallback,
			EmitMarkdown: cfg.OfficeReadEmitMarkdown,
		})
	})
	agent.SetOfficeReadObservationHandler(func(observation agent.OfficeReadObservation) {
		// The adapter deliberately excludes path, body, images and raw parser
		// errors. Keep the GUI log equally structured so it is useful for the
		// dual-read rollout without becoming a document-content telemetry sink.
		log.Printf("[office-read] engine=%s format=%s source_bytes=%d elapsed_ms=%d office_ok=%t office_runes=%d office_tokens=%d legacy_ok=%t legacy_runes=%d legacy_tokens=%d shared_tokens=%d fallback=%t error_class=%s",
			observation.Engine, observation.Format, observation.SourceBytes, observation.Elapsed.Milliseconds(),
			observation.OfficeReadOK, observation.OfficeReadSize, observation.OfficeReadTokens, observation.LegacyOK, observation.LegacySize, observation.LegacyTokens, observation.SharedTokens,
			observation.FallbackUsed, observation.ErrorClass)
	})
	agent.SetOfficeReadResourceObserver(func() agent.OfficeReadResourceSnapshot {
		samples := [4]metrics.Sample{
			{Name: "/memory/classes/heap/objects:bytes"},
			{Name: "/gc/heap/allocs:bytes"},
			{Name: "/memory/classes/total:bytes"},
			{Name: "/gc/cycles/total:gc-cycles"},
		}
		metrics.Read(samples[:])
		var snap agent.OfficeReadResourceSnapshot
		if samples[0].Value.Kind() == metrics.KindUint64 {
			snap.HeapAllocBytes = samples[0].Value.Uint64()
		}
		if samples[1].Value.Kind() == metrics.KindUint64 {
			snap.TotalAlloc = samples[1].Value.Uint64()
		}
		if samples[2].Value.Kind() == metrics.KindUint64 {
			snap.SysBytes = samples[2].Value.Uint64()
		}
		if samples[3].Value.Kind() == metrics.KindUint64 {
			snap.NumGC = uint32(samples[3].Value.Uint64())
		}
		return snap
	}, func(observation agent.OfficeReadResourceObservation) {
		// Resource telemetry deliberately shares the adapter's privacy boundary:
		// it contains no source path, document content, image bytes or raw errors.
		heapDelta := int64(observation.After.HeapAllocBytes) - int64(observation.Before.HeapAllocBytes)
		totalAllocDelta := int64(observation.After.TotalAlloc) - int64(observation.Before.TotalAlloc)
		sysDelta := int64(observation.After.SysBytes) - int64(observation.Before.SysBytes)
		gcDelta := int64(observation.After.NumGC) - int64(observation.Before.NumGC)
		log.Printf("[office-read-resource] engine=%s format=%s source_bytes=%d elapsed_ms=%d heap_delta_bytes=%d total_alloc_delta_bytes=%d sys_delta_bytes=%d gc_delta=%d",
			observation.Engine, observation.Format, observation.SourceBytes, observation.Elapsed.Milliseconds(), heapDelta, totalAllocDelta, sysDelta, gcDelta)
	})
	return app
}

func bytesToMiB(v uint64) uint64 {
	return v / 1024 / 1024
}

func (a *App) logMemorySnapshot(stage string) {
	var stats goruntime.MemStats
	goruntime.ReadMemStats(&stats)
	log.Printf("[mem] %s heap=%dMiB sys=%dMiB stack=%dMiB objects=%d goroutines=%d gc=%d",
		stage,
		bytesToMiB(stats.HeapAlloc),
		bytesToMiB(stats.Sys),
		bytesToMiB(stats.StackInuse),
		stats.HeapObjects,
		goruntime.NumGoroutine(),
		stats.NumGC,
	)
}

// ensureRemoteInfra initializes remoteSessions, mcpRegistry, and skillExecutor
// if they haven't been created yet. Call this before any remote operation.
// Thread-safe: uses sync.Once-style check-lock-check to avoid races.
// Only initializes Layer 0 (core) components for minimal startup memory.
func (a *App) ensureRemoteInfra() {
	// Ultra-fast path: atomic load, no lock.
	if a.remoteInfraReady.Load() {
		return
	}
	a.remoteInfraOnce.Do(func() {
		t0 := time.Now()
		a.remoteInfraMu.Lock()
		a.initCoreInfra()
		a.remoteInfraReady.Store(true)
		a.remoteInfraMu.Unlock()
		log.Printf("[ensureRemoteInfra] first-time init done in %v", time.Since(t0))
	})
}

// remoteSessionManagerIfReady returns the currently published remote-session
// manager. Callers that do not themselves initialize remote infrastructure must
// use this accessor so a best-effort background action waits for an in-flight
// first initialization instead of racing its pointer publication. It also keeps
// manually seeded managers usable by focused tests before ready is marked.
func (a *App) remoteSessionManagerIfReady() *RemoteSessionManager {
	if a == nil {
		return nil
	}
	a.remoteInfraMu.RLock()
	defer a.remoteInfraMu.RUnlock()
	return a.remoteSessions
}

// ---------------------------------------------------------------------------
// Layer 0 -Core infrastructure: minimal set needed for Hub connection and
// basic IM message routing. Initialized at startup.
// ---------------------------------------------------------------------------
func (a *App) initCoreInfra() {
	coreStart := time.Now()
	// Per-step timing: this function is the largest remaining block in startup
	// and the steps have very different costs on different machines (disk
	// scans, file writes, JSON). Without a breakdown a slow start is
	// unattributable, and bug reports only ever contain the total.
	//
	// Each step is mirrored through bootLog as well. The shared log.Printf sink
	// has been observed to drop lines from these goroutines while still writing
	// neighbouring lines, and step timing that silently disappears is worse than
	// none: it reads as "that step was free".
	stepStart := coreStart
	mark := func(name string) {
		now := time.Now()
		line := fmt.Sprintf("[initCoreInfra] step=%s took=%s at=%s", name,
			now.Sub(stepStart).Round(time.Millisecond), now.Sub(coreStart).Round(time.Millisecond))
		log.Printf("%s", line)
		bootLog("[perf] %s", line)
		stepStart = now
	}

	// One config read for the whole init. LoadConfig copies the whole
	// AppConfig by value and stats the file on disk, so the three separate
	// reads below paid that twice more for nothing: nothing here writes the
	// config, so the snapshot cannot go stale between them. The read stays
	// lazy (a failure is retried, and a test run that skips it still never
	// touches the disk), and only a successful read is remembered.
	var initCfg corelib.AppConfig
	var initCfgLoaded bool
	loadInitCfg := func() (corelib.AppConfig, error) {
		if initCfgLoaded {
			return initCfg, nil
		}
		cfg, err := a.LoadConfig()
		if err != nil {
			return corelib.AppConfig{}, err
		}
		initCfg = cfg
		initCfgLoaded = true
		return initCfg, nil
	}

	// Deploy bundled skills (pdf-word, doc-redact, etc.) to the active data directory.
	// on first run. Idempotent — skips if already deployed.
	if strings.TrimSpace(a.testHomeDir) == "" {
		_, _ = loadInitCfg()
		mark("load-config")
		if primaryDir, err := a.primarySkillsDir(); err == nil {
			deployBuiltinSkillsToDir(primaryDir)
		}
		mark("deploy-builtin-skills")
		if err := a.reloadPPTStyles(); err != nil {
			log.Printf("[ppt-style] load: %v", err)
		}
		if err := a.reloadPDFStyles(); err != nil {
			log.Printf("[pdf-style] load: %v", err)
		}
		mark("reload-styles")
	}

	if a.remoteSessions == nil {
		a.remoteSessions = NewRemoteSessionManager(a)
	}
	if a.browserSessions == nil {
		a.browserSessions = NewBrowserAgentManager(a)
	}
	if a.mcpRegistry == nil {
		a.mcpRegistry = NewMCPRegistry(a)
	}
	if a.skillExecutor == nil {
		a.skillExecutor = NewSkillExecutor(a, a.mcpRegistry, a.remoteSessions)
	}
	if a.cachedSkillScanner == nil {
		a.cachedSkillScanner = &CachedSkillScanner{}
		cfg, err := loadInitCfg()
		if err == nil {
			roots := a.skillScanRootsWithExternal(cfg.ExternalSkillDirs)
			a.cachedSkillScanner.Init(roots)
		} else {
			roots := a.skillScanRootsWithExternal(nil)
			a.cachedSkillScanner.Init(roots)
		}
	}
	mark("registries-and-skill-scanner")
	if a.sessionStarter == nil {
		a.sessionStarter = NewCodingSessionStarter(a)
	}
	if a.riskAssessor == nil {
		a.riskAssessor = &RiskAssessor{}
	}
	if a.policyEngine == nil {
		mode := ""
		if cfg, err := loadInitCfg(); err == nil {
			mode = cfg.SecurityPolicyMode
		}
		a.policyEngine = NewPolicyEngineWithMode(mode)
	}
	if a.toolDefGenerator == nil {
		tdgStart := time.Now()
		builtins := (&IMMessageHandler{}).buildToolDefinitions()
		a.toolDefGenerator = NewToolDefinitionGenerator(a.mcpRegistry, builtins)
		a.toolDefGenerator.SetLocalMCPManager(a.localMCPManager)
		// Progressive tool discovery: defer low-frequency tools so they don't
		// bloat the initial prompt. The LLM can discover them via discover_tool.
		a.toolDefGenerator.SetDeferredTools(DeferredToolNames)
		log.Printf("[initCoreInfra] toolDefGenerator built in %v", time.Since(tdgStart))
	}
	mark("tool-definitions")
	if a.toolRouter == nil {
		a.toolRouter = NewToolRouter(a.toolDefGenerator)
	}
	mark("new-tool-router")
	// Wire skill-aware routing: when skillExecutor is available, connect it
	// to the toolRouter so that Route() can match user messages against
	// installed skills and enrich the manage_skill tool description with
	// "Available Skill: xh-md-to-pdf" hints. Without this wiring, skillMatchScore
	// always returns 0 and the LLM never gets skill-specific routing hints.
	if a.toolRouter != nil && a.skillExecutor != nil {
		a.toolRouter.SetSkillProvider(&skillExecutorProvider{executor: a.skillExecutor})
	}
	mark("set-skill-provider")
	if a.usageTracker == nil {
		trackerPath := tool.DefaultUsageTrackerPath()
		if trackerPath != "" {
			tracker, err := tool.NewUsageTracker(trackerPath)
			mark("new-usage-tracker")
			if err != nil {
				log.Printf("[App] failed to load usage tracker: %v", err)
			} else {
				a.usageTracker = tracker
				a.ensureExperienceLifecycleSink()
				a.toolRouter.SetUsageTracker(tracker)
				mark("set-usage-tracker")

				// Register fingerprint providers for invalidation detection.
				//
				// The providers read the published config snapshot (PeekConfig), not
				// LoadConfig. A fingerprint is computed on every tool call while the
				// usage tracker holds its write lock, and LoadConfig stats the file on
				// disk and copies the whole 340-field AppConfig by value — disk IO
				// under that lock. The published snapshot is the same configuration
				// without either cost. A config change still reaches the tracker: every
				// write path publishes a new snapshot, and the explicit invalidation
				// call on PatchConfig is unchanged.
				tracker.FingerprintProviders = []tool.FingerprintProvider{
					tool.NewConfigFingerprintProviderFromFields(func(toolName string) map[string]interface{} {
						// Fingerprint LLM config fields that affect tool reliability.
						switch toolName {
						case "craft_tool", "delegate_task", "ask_user":
							cfg := a.PeekConfig()
							if cfg == nil {
								return nil
							}
							return map[string]interface{}{
								"provider": cfg.MaclawLLMCurrentProvider,
							}
						}
						return nil
					}),
					tool.NewSSHFingerprintProviderFromStatic(func(toolName string) *tool.StaticSSHHostConfig {
						if toolName != "ssh" {
							return nil
						}
						cfg := a.PeekConfig()
						if cfg == nil || len(cfg.SSHHosts) == 0 {
							return nil
						}
						// Use the first (default) SSH host for fingerprint.
						h := cfg.SSHHosts[0]
						return &tool.StaticSSHHostConfig{
							Host:    h.Host,
							Port:    h.Port,
							User:    h.User,
							KeyPath: h.KeyPath,
						}
					}),
				}
				mark("fingerprint-providers")
			}
		}
	}
	if a.goalContinuation == nil {
		goalDataDir := filepath.Join(a.GetDataDir(), "goals")
		goalStore := goal.NewStore(goalDataDir)
		mark("new-goal-store")
		a.goalContinuation = NewGoalContinuationEngine(goalStore, a)
	}
	mark("goal-continuation")
	if a.sharedContext == nil {
		a.sharedContext = NewSharedContextStore()
	}
	if a.toolSelector == nil {
		a.toolSelector = NewToolSelector()
	}
	mark("shared-context-and-selector")
	if a.configManager == nil {
		a.configManager = NewConfigManager(a)
	}
	mark("config-manager")
	// Register OEM extra tools into the built-in tool registry.
	{
		registry := make(map[string]bool, len(remoteToolCatalog))
		for name := range remoteToolCatalog {
			registry[name] = true
		}
		if err := brand.RegisterExtraTools(registry); err != nil {
			fmt.Printf("[initCoreInfra] WARNING: failed to register OEM extra tools: %v\n", err)
		}
	}
	mark("remaining")
	log.Printf("[initCoreInfra] done in %v", time.Since(coreStart))
}

// ---------------------------------------------------------------------------
// Layer 1 -Interaction infrastructure: components needed when the user
// actually starts interacting (first IM message, first session launch, etc.).
// Deferred from startup to reduce idle memory.
// ---------------------------------------------------------------------------

func (a *App) ensureInteractionInfra() {
	a.ensureRemoteInfra()
	a.interactionInfraOnce.Do(func() {
		a.initInteractionInfra()
		a.interactionInfraDone.Store(true)
	})
}

func (a *App) interactionInfraReady() bool {
	return a.interactionInfraDone.Load()
}

func (a *App) markAIAssistantReady() {
	a.warmupDone.Store(true)
	a.aiAssistantReadyAt.Store(time.Now().UnixNano())
	a.aiAssistantFirstChatLogged.Store(false)
	// Best-effort: imHandler may already be wired with memoryStore.
	a.scheduleWarmFrozenMemorySnapshot()
}

// scheduleWarmFrozenMemorySnapshot precomputes the static system-prompt memory
// section for desktop chat so the first user message avoids a multi-second
// StaticMemorySectionForPrompt cost on the critical path.
func (a *App) scheduleWarmFrozenMemorySnapshot() {
	if a == nil {
		return
	}
	handler := a.imHandler
	if handler == nil && a.remoteSessions != nil && a.remoteSessions.hubClient != nil {
		handler = a.remoteSessions.hubClient.currentIMHandler()
	}
	if handler == nil {
		return
	}
	// Wire memory store if handler was created before ensureMemoryStore finished.
	if store := a.currentSharedMemoryStore(); handler.currentMemoryStore() == nil && store != nil {
		handler.SetMemoryStore(store)
	}
	go handler.WarmFrozenMemorySnapshot(desktopUserID)
}

// refreshActiveAgentMemorySnapshots drops cached prompt memory for handlers
// backed by the App's shared memory store. It backs whole-store operations
// (backup restore, compression) that cannot be expressed as per-entry
// retractions: every affected Agent's pinned snapshot ends here, so its very
// next prompt build reads the replaced store. Handlers with private stores
// (for example hardware runtimes) are excluded.
func (a *App) refreshActiveAgentMemorySnapshots() {
	a.refreshAgentMemorySnapshotsForStore(a.currentSharedMemoryStore())
}

func (a *App) refreshAgentMemorySnapshotsForStore(store *memory.Store) {
	a.notifyMemoryWarehouseChangedForStore(store, memoryWarehouseChange{})
	for handler := range a.sharedMemoryStoreHandlers() {
		if store != nil && handler.currentMemoryStore() != store {
			continue
		}
		handler.InvalidateAllFrozenMemorySnapshots()
	}
}

func warehouseChangeFromEntries(entries []memory.Entry, kind, replacement string) memoryWarehouseChange {
	change := memoryWarehouseChange{}
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		content := strings.TrimSpace(entry.Content)
		if content == "" {
			continue
		}
		if _, ok := seen[content]; ok {
			continue
		}
		seen[content] = struct{}{}
		change.Needles = append(change.Needles, content)
		change.Items = append(change.Items, agent.MemoryRetractionItem{
			Kind:        kind,
			Content:     content,
			Replacement: strings.TrimSpace(replacement),
		})
	}
	return change
}

func (a *App) memoryEntriesByIDs(ids ...string) []memory.Entry {
	store := a.currentSharedMemoryStore()
	if store == nil {
		return nil
	}
	var out []memory.Entry
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		out = append(out, store.SearchDirectByID(id)...)
	}
	return out
}

// sharedMemoryStoreHandlers collects every agent handler whose prompt pipeline
// the App's warehouse changes can reach. Callers apply the shared-store guard
// themselves: hardware-bound handlers intentionally own a private store.
func (a *App) sharedMemoryStoreHandlers() map[*IMMessageHandler]struct{} {
	handlers := make(map[*IMMessageHandler]struct{}, 8)
	add := func(handler *IMMessageHandler) {
		if handler != nil {
			handlers[handler] = struct{}{}
		}
	}
	add(a.imHandler)
	if hub := a.hubClient(); hub != nil {
		add(hub.currentIMHandler())
	}
	// Gateway handlers are separate Agent instances, so their frozen prompt
	// snapshots must be invalidated too.
	if a.weixinGateway != nil {
		add(a.weixinGateway.currentLocalHandler())
	}
	if a.telegramGateway != nil {
		add(a.telegramGateway.currentLocalHandler())
	}
	if a.slackGateway != nil {
		add(a.slackGateway.currentLocalHandler())
	}
	if a.messengerGateway != nil {
		add(a.messengerGateway.currentLocalHandler())
	}
	if a.qqBotGateway != nil {
		add(a.qqBotGateway.currentLocalHandler())
	}
	if a.lansengerGateways != nil && !a.lansengerGateways.isEmpty() {
		for _, handler := range a.lansengerGateways.handlers() {
			add(handler)
		}
	} else if a.lansengerGateway != nil {
		add(a.lansengerGateway.currentLocalHandler())
	}
	if a.thirdPartyGateway != nil {
		add(a.thirdPartyGateway.currentLocalHandler())
		for _, handler := range a.thirdPartyGateway.localHardwareHandlers() {
			add(handler)
		}
	}
	return handlers
}

func (a *App) notifyMemoryWarehouseChanged(change memoryWarehouseChange) {
	a.notifyMemoryWarehouseChangedForStore(a.currentSharedMemoryStore(), change)
}

func (a *App) notifyMemoryWarehouseChangedForStore(store *memory.Store, change memoryWarehouseChange) {
	if a == nil {
		return
	}
	if store != nil {
		store.InvalidateAllRecallCaches()
	}
	for handler := range a.sharedMemoryStoreHandlers() {
		if store != nil && handler.currentMemoryStore() != store {
			continue
		}
		if len(change.Items) > 0 || len(change.Needles) > 0 {
			handler.applyMemoryWarehouseChange(change)
		}
	}
}

func (a *App) beginFirstAIAssistantChatTelemetry() (readyAt int64, shouldLog bool) {
	readyAt = a.aiAssistantReadyAt.Load()
	shouldLog = readyAt > 0 && a.aiAssistantFirstChatLogged.CompareAndSwap(false, true)
	return readyAt, shouldLog
}

func (a *App) initInteractionInfra() {
	t0 := time.Now()
	a.logMemorySnapshot("initInteractionInfra:start")

	// --- Critical path: components required for the first AI message ---
	if a.ioRelay == nil {
		a.ioRelay = NewSessionIORelay()
	}
	if a.aiTrace == nil {
		a.aiTrace = NewAITraceService()
	}

	log.Printf("[initInteractionInfra] critical path done in %v", time.Since(t0))
	a.logMemorySnapshot("initInteractionInfra:critical-done")

	// Non-critical interaction services now initialize on-demand via ensure* helpers.
}

// --- Fine-grained ensure helpers for Layer 2 components ---

func (a *App) ensureMemoryStore() {
	a.memoryStoreMu.Lock()
	if a.memoryStore != nil {
		a.memoryStoreMu.Unlock()
		return
	}
	a.ensureAITrace()
	memStepAt := time.Now()
	memMark := func(name string) {
		now := time.Now()
		if took := now.Sub(memStepAt); took >= 20*time.Millisecond {
			bootLog("[perf] mem-store step=%s took=%s", name, took.Round(time.Millisecond))
		}
		memStepAt = now
	}
	a.logMemorySnapshot("ensureMemoryStore:start")
	baseDir := a.getMaclawBaseDir()
	memPath := filepath.Join(memory.DataDirStoreDir(baseDir), "memories.json")
	ms, err := memory.OpenDataDirStore(baseDir, memory.StoreModeSQLite)
	memMark("open-store")
	if err != nil {
		fmt.Printf("[ensureMemoryStore] WARNING: failed to load SQLite memory store from %s: %v\n", baseDir, err)
		backupPath := memPath + ".bad." + time.Now().Format("20060102_150405")
		_ = os.Rename(memPath, backupPath)
		fmt.Printf("[ensureMemoryStore] renamed problematic legacy file to %s, retrying JSON mode\n", backupPath)
		ms, err = memory.OpenDataDirStore(baseDir, memory.StoreModeJSON)
		if err != nil {
			fmt.Printf("[ensureMemoryStore] ERROR: memory store still failed after retry: %v\n", err)
		}
	}
	var compressorToConfigure *MemoryCompressor
	if ms != nil {
		a.memoryStore = ms
		a.ensureExperienceLifecycleSink(ms)

		// Register ProjectIndex change callback. When any memory entry
		// updates the project index, notify the frontend and debounce memory
		// maintenance from the single ProjectIndex change point instead of
		// wiring per-writer events.
		if pi := ms.ProjectIndex(); pi != nil {
			pi.OnChanged = func(_ string) {
				if a.ctx != nil {
					a.emitEvent("task-list-changed")
				}
				a.triggerMemoryPipelineSoon(a.projectIndexMemoryDebounce())
			}
		}
		// Corelib owns the memory maintenance topology: compressor, pipeline,
		// synthesizer, TiMem consolidators, recall gating, and online extraction.
		maintenance := memory.NewMaintenance(ms, nil, guiMemoryEventEmitter{app: a})
		maintenance.InstallRuntime()
		if extractor := ms.OnlineExtractor(); extractor != nil {
			extractor.SetQueuePauseChecker(func(string) bool { return a.activeForegroundAgentLoops() > 0 })
		}
		a.memoryMaintenance = maintenance
		a.installMemoryRuntime(ms, maintenance, baseDir)
		compressor := maintenance.Compressor()
		// Defer configureMemoryCompressor until after memoryStoreMu is released:
		// configure → LoadConfig → applyDataDirFromConfig may call
		// resetPathBoundStateForDataDirChange, which re-locks memoryStoreMu (deadlock).
		compressorToConfigure = compressor
		a.compressorMu.Lock()
		a.memoryCompressor = compressor
		a.compressorMu.Unlock()
		a.setMemoryPipeline(maintenance.Pipeline())
		a.triggerMemoryPipelineSoon(a.memoryPipelineStartupDelay())
		// refreshMemoryEvolutionLLM is deferred until after memoryStoreMu is
		// released, same as configureMemoryCompressor below: it goes through
		// LoadConfig, which may drain a pending data-dir reset that re-locks
		// memoryStoreMu (self-deadlock).
		// Static memory snapshot does not need embeddings — prewarm as soon as
		// the store is open so first chat message can reuse the cache.
		a.scheduleWarmFrozenMemorySnapshot()
		if a.disableBackgroundEmbeddingForTest {
			a.logMemorySnapshot("ensureMemoryStore:embedding-load-disabled-for-test")
			a.logMemorySnapshot("ensureMemoryStore:ready")
		} else {
			// Load embedding model asynchronously so it doesn't block the first
			// AI assistant message. Vector search will become available once
			// the model finishes loading in the background. Tool embedding
			// cache is also pre-warmed so the first routeTools() call is fast.
			go func() {
				defer func() {
					// Embedder load runs native-heavy GGUF parsing in the
					// background; degrade to no-embedder instead of crashing
					// the whole process.
					if r := recover(); r != nil {
						log.Printf("[ensureMemoryStore] embedding load panic suppressed: %v", r)
					}
				}()
				cfg, err := a.LoadConfig()
				if err != nil {
					return
				}
				a.logMemorySnapshot("ensureMemoryStore:embedding-load")
				modelPath := embedding.DefaultModelPath()
				emb, err := a.sharedEmbeddingEmbedder(modelPath, loadAppEmbedder(false))
				if err != nil {
					log.Printf("[ensureMemoryStore] embedding model load failed: %v", err)
					return
				}
				if embedding.IsNoop(emb) {
					return // model not found, skip
				}
				if cfg.VectorSearchEnabled {
					a.activateEmbedderAsync(emb)
					log.Println("[ensureMemoryStore] embedding model loaded in background")
					return
				}
				a.activateIntentClassifierEmbedderAsync(emb)
				log.Println("[ensureMemoryStore] memory/tool vector search disabled (vector_search_enabled=false); intent embedding model loaded for routing only")
			}()
			a.logMemorySnapshot("ensureMemoryStore:ready")
		}
	}
	justOpened := ms != nil
	// Unlock before configure: LoadConfig may re-enter path-bound state resets.
	a.memoryStoreMu.Unlock()
	if compressorToConfigure != nil {
		a.configureMemoryCompressor(compressorToConfigure)
	}
	if justOpened {
		// Repair compressor/dedup-merged task identity entries BEFORE disk
		// recovery: a merged entry matches every managed task's identity
		// upsert, so recovery would keep rewriting it instead of recreating
		// per-task records. Task list is derived from the memory index, not
		// from scanning data/tasks.
		if n := a.repairMergedTaskIdentityEntries(ms); n > 0 {
			log.Printf("[ensureMemoryStore] repaired %d merged task identity entries", n)
		}
		// Recover before the evolution-LLM refresh so the first ListTasks
		// does not wait on a config/LLM round-trip.
		if n := a.recoverManagedTaskRecordsFromDisk(); n > 0 {
			log.Printf("[ensureMemoryStore] recovered %d managed task records from disk", n)
		}
		a.reconcileDismissedACPAssistantTabTasks()
	}
	if compressorToConfigure != nil {
		// Newly opened store: refresh the memory-evolution LLM outside the
		// store mutex (it loads config, see above).
		a.refreshMemoryEvolutionLLM()
	}
}

// newHardwareMemoryStore keeps StoreFactory ownership in the application host
// while hardware runtimes retain isolated, per-device memory data.
func (a *App) newHardwareMemoryStore(clientID string) (*memory.Store, error) {
	baseDir := hardwareAgentDataDir(a, clientID)
	if baseDir == "" {
		return nil, fmt.Errorf("hardware agent data directory is not configured")
	}
	store, err := memory.NewStoreWithMode(filepath.Join(baseDir, "memory"), memory.StoreModeSQLite)
	if err != nil {
		return nil, fmt.Errorf("open hardware memory store: %w", err)
	}
	if a.embeddingActivated.Load() {
		if emb := a.activeInterruptEmbedder(); emb != nil {
			store.SetEmbedder(emb)
		}
	}
	return store, nil
}

func (a *App) ensureMemoryPipeline() {
	a.ensureInteractionInfra()
	if a.currentMemoryPipeline() == nil {
		return
	}
	a.triggerMemoryPipelineSoon(a.projectIndexMemoryDebounce())
}

func (a *App) projectIndexMemoryDebounce() time.Duration {
	if a != nil && a.memoryPipelineDebounce > 0 {
		return a.memoryPipelineDebounce
	}
	return 10 * time.Minute
}

func (a *App) memoryPipelineStartupDelay() time.Duration {
	if a != nil && a.memoryPipelineDebounce > 0 {
		return a.memoryPipelineDebounce
	}
	return 10 * time.Minute
}

func (a *App) memoryPipelineMaxWaitDuration() time.Duration {
	if a != nil && a.memoryPipelineMaxWait > 0 {
		return a.memoryPipelineMaxWait
	}
	if a != nil && a.memoryPipelineDebounce > 0 {
		return 2 * a.memoryPipelineDebounce
	}
	return 20 * time.Minute
}

func (a *App) triggerMemoryPipelineSoon(delay time.Duration) {
	a.triggerMemoryPipelineSoonWithReason(delay, "")
}

func (a *App) triggerMemoryPipelineSoonWithReason(delay time.Duration, reason string) {
	if a == nil || a.currentMemoryPipeline() == nil {
		return
	}
	if delay < 0 {
		delay = 0
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "event"
	}
	maxWait := a.memoryPipelineMaxWaitDuration()

	a.memoryPipelineScheduleMu.Lock()
	now := time.Now()
	if a.memoryPipelineFirstScheduledAt.IsZero() {
		a.memoryPipelineFirstScheduledAt = now
	}
	age := now.Sub(a.memoryPipelineFirstScheduledAt)
	rawTarget := now.Add(delay)
	targetAt := rawTarget
	if capAt := a.memoryPipelineFirstScheduledAt.Add(maxWait); capAt.Before(targetAt) {
		targetAt = capAt
	}
	if targetAt.Before(now) {
		targetAt = now
	}

	// When an idle-retry backoff timer is active (foreground busy/quiet), only
	// override it if the caller's raw delay is strictly earlier; never let an
	// expired maxWait collapse a 30s retry into a 0s busy-loop.
	if a.memoryPipelineRetryActive && a.memoryPipelineTimer != nil && a.memoryPipelineNextFireAt.After(now) {
		if !rawTarget.Before(a.memoryPipelineNextFireAt) {
			seq := a.memoryPipelineScheduleSeq
			remaining := time.Until(a.memoryPipelineNextFireAt)
			a.memoryPipelineScheduleMu.Unlock()
			log.Printf("[agent-qos] schedule_memory_pipeline seq=%d reason=%s delay=%s reset=false age=%s", seq, reason, remaining.Round(time.Millisecond), age.Round(time.Millisecond))
			return
		}
		targetAt = rawTarget
	} else if a.memoryPipelineTimer != nil && !a.memoryPipelinePeriodic && !a.memoryPipelineNextFireAt.IsZero() && !targetAt.Before(a.memoryPipelineNextFireAt) {
		seq := a.memoryPipelineScheduleSeq
		remaining := time.Until(a.memoryPipelineNextFireAt)
		a.memoryPipelineScheduleMu.Unlock()
		log.Printf("[agent-qos] schedule_memory_pipeline seq=%d reason=%s delay=%s reset=false age=%s", seq, reason, remaining.Round(time.Millisecond), age.Round(time.Millisecond))
		return
	}

	a.memoryPipelineScheduleSeq++
	seq := a.memoryPipelineScheduleSeq
	if a.memoryPipelineTimer != nil {
		a.memoryPipelineTimer.Stop()
	}
	a.memoryPipelinePeriodic = false
	a.memoryPipelineRetryActive = false
	a.memoryPipelineNextFireAt = targetAt
	fireDelay := time.Until(targetAt)
	if fireDelay < 0 {
		fireDelay = 0
	}
	a.memoryPipelineTimer = time.AfterFunc(fireDelay, func() {
		a.runMemoryPipelineWhenIdle(seq)
	})
	a.memoryPipelineScheduleMu.Unlock()
	log.Printf("[agent-qos] schedule_memory_pipeline seq=%d reason=%s delay=%s reset=true age=%s", seq, reason, fireDelay.Round(time.Millisecond), age.Round(time.Millisecond))
}

func (a *App) scheduleMemoryPipelinePeriodic(delay time.Duration) {
	if a == nil || a.currentMemoryPipeline() == nil {
		return
	}
	if delay < 0 {
		delay = 0
	}
	a.memoryPipelineScheduleMu.Lock()
	now := time.Now()
	a.memoryPipelineScheduleSeq++
	seq := a.memoryPipelineScheduleSeq
	if a.memoryPipelineTimer != nil {
		a.memoryPipelineTimer.Stop()
	}
	a.memoryPipelineFirstScheduledAt = time.Time{}
	a.memoryPipelineNextFireAt = now.Add(delay)
	a.memoryPipelinePeriodic = true
	a.memoryPipelineRetryActive = false
	a.memoryPipelineTimer = time.AfterFunc(delay, func() {
		a.runMemoryPipelineWhenIdle(seq)
	})
	a.memoryPipelineScheduleMu.Unlock()
	log.Printf("[agent-qos] schedule_memory_pipeline seq=%d reason=periodic delay=%s reset=true age=0s", seq, delay.Round(time.Millisecond))
}

func (a *App) runMemoryPipelineWhenIdle(seq uint64) {
	if a == nil || a.currentMemoryPipeline() == nil {
		return
	}
	if !a.isCurrentMemoryPipelineSchedule(seq) {
		log.Printf("[agent-qos] skip_stale_memory_pipeline seq=%d", seq)
		return
	}
	now := time.Now()
	active := a.activeForegroundAgentLoops()
	quietUntil := foregroundAgentQuietUntil("")
	if active > 0 || quietUntil.After(now) {
		retryDelay := 30 * time.Second
		if quietDelay := time.Until(quietUntil); quietDelay > retryDelay {
			retryDelay = quietDelay
		}
		log.Printf("[agent-qos] defer_memory_pipeline_until_idle seq=%d active=%d quiet_for=%s retry=%s", seq, active, foregroundAgentQuietFor(quietUntil), retryDelay.Round(time.Millisecond))
		a.rescheduleMemoryPipelineRun(seq, retryDelay)
		return
	}
	if a.hasActiveMemoryPipelineRun() {
		retryDelay := 30 * time.Second
		log.Printf("[agent-qos] defer_memory_pipeline_run_active seq=%d retry=%s", seq, retryDelay.Round(time.Millisecond))
		a.rescheduleMemoryPipelineRun(seq, retryDelay)
		return
	}
	log.Printf("[agent-qos] run_memory_pipeline_idle seq=%d", seq)
	ctx, cancel := context.WithCancel(context.Background())
	a.memoryPipelineScheduleMu.Lock()
	if a.memoryPipelineScheduleSeq != seq {
		a.memoryPipelineScheduleMu.Unlock()
		cancel()
		log.Printf("[agent-qos] skip_stale_memory_pipeline_before_run seq=%d", seq)
		return
	}
	savedFirstScheduledAt := a.memoryPipelineFirstScheduledAt
	a.memoryPipelineTimer = nil
	a.memoryPipelineFirstScheduledAt = time.Time{}
	a.memoryPipelineNextFireAt = time.Time{}
	a.memoryPipelinePeriodic = false
	a.memoryPipelineRetryActive = false
	a.memoryPipelineRunCancel = cancel
	a.memoryPipelineRunSeq = seq
	a.memoryPipelineRunActive = true
	a.memoryPipelineScheduleMu.Unlock()
	runSucceeded := false
	defer func() {
		if r := recover(); r != nil {
			// Keep background memory work from killing the process; log stack for diagnosis.
			log.Printf("[agent-qos] memory_pipeline_panic seq=%d panic=%v\n%s", seq, r, string(debug.Stack()))
		}
		a.memoryPipelineScheduleMu.Lock()
		if a.memoryPipelineRunSeq == seq {
			a.memoryPipelineRunCancel = nil
			a.memoryPipelineRunSeq = 0
			a.memoryPipelineRunActive = false
		}
		if !runSucceeded && !savedFirstScheduledAt.IsZero() {
			if a.memoryPipelineFirstScheduledAt.IsZero() || savedFirstScheduledAt.Before(a.memoryPipelineFirstScheduledAt) {
				a.memoryPipelineFirstScheduledAt = savedFirstScheduledAt
			}
		}
		a.memoryPipelineScheduleMu.Unlock()
		cancel()
		if !runSucceeded && a.isCurrentMemoryPipelineSchedule(seq) {
			a.triggerMemoryPipelineSoonWithReason(a.projectIndexMemoryDebounce(), "retry-after-abort")
		}
	}()
	// Keep the selected pipeline alive for the complete run. A data-directory
	// reset may replace it concurrently; it waits for this read lock before
	// stopping the old instance, rather than racing a RunOnce call.
	a.memoryPipelineMu.RLock()
	pipeline := a.memPipeline
	if pipeline != nil {
		pipeline.RunOnce(ctx)
	}
	a.memoryPipelineMu.RUnlock()
	if pipeline == nil || ctx.Err() != nil {
		return
	}
	runSucceeded = true
	if a.isCurrentMemoryPipelineSchedule(seq) {
		a.scheduleMemoryPipelinePeriodic(6 * time.Hour)
	}
}

func (a *App) currentMemoryPipeline() *memory.Pipeline {
	if a == nil {
		return nil
	}
	a.memoryPipelineMu.RLock()
	defer a.memoryPipelineMu.RUnlock()
	return a.memPipeline
}

func (a *App) setMemoryPipeline(pipeline *memory.Pipeline) {
	if a == nil {
		return
	}
	a.memoryPipelineMu.Lock()
	a.memPipeline = pipeline
	a.memoryPipelineMu.Unlock()
}

// stopAndClearMemoryPipeline first detaches the pipeline from future scheduled
// work, then stops it after any in-flight RunOnce has released its read lock.
func (a *App) stopAndClearMemoryPipeline() {
	if a == nil {
		return
	}
	a.memoryPipelineMu.Lock()
	pipeline := a.memPipeline
	a.memPipeline = nil
	a.memoryPipelineMu.Unlock()
	if pipeline != nil {
		pipeline.Stop()
	}
}

func (a *App) hasActiveMemoryPipelineRun() bool {
	if a == nil {
		return false
	}
	a.memoryPipelineScheduleMu.Lock()
	defer a.memoryPipelineScheduleMu.Unlock()
	return a.memoryPipelineRunActive
}

func (a *App) rescheduleMemoryPipelineRun(seq uint64, delay time.Duration) {
	if a == nil {
		return
	}
	if delay < 0 {
		delay = 0
	}
	a.memoryPipelineScheduleMu.Lock()
	if a.memoryPipelineScheduleSeq == seq {
		if a.memoryPipelineTimer != nil {
			a.memoryPipelineTimer.Stop()
		}
		a.memoryPipelinePeriodic = false
		a.memoryPipelineRetryActive = true
		a.memoryPipelineNextFireAt = time.Now().Add(delay)
		a.memoryPipelineTimer = time.AfterFunc(delay, func() {
			a.runMemoryPipelineWhenIdle(seq)
		})
	}
	a.memoryPipelineScheduleMu.Unlock()
}

func (a *App) cancelMemoryPipelineRun(reason string) bool {
	if a == nil {
		return false
	}
	a.memoryPipelineScheduleMu.Lock()
	cancel := a.memoryPipelineRunCancel
	if cancel != nil {
		a.memoryPipelineRunCancel = nil
		a.memoryPipelineScheduleSeq++
	}
	a.memoryPipelineScheduleMu.Unlock()
	if cancel == nil {
		return false
	}
	log.Printf("[agent-qos] cancel_memory_pipeline_run reason=%s", strings.TrimSpace(reason))
	cancel()
	return true
}

func (a *App) stopMemoryPipelineSchedule(reason string) {
	if a == nil {
		return
	}
	a.memoryPipelineScheduleMu.Lock()
	cancel := a.memoryPipelineRunCancel
	a.memoryPipelineRunCancel = nil
	a.memoryPipelineRunSeq = 0
	a.memoryPipelineRunActive = false
	a.memoryPipelineFirstScheduledAt = time.Time{}
	a.memoryPipelineNextFireAt = time.Time{}
	a.memoryPipelinePeriodic = false
	a.memoryPipelineRetryActive = false
	if a.memoryPipelineTimer != nil {
		a.memoryPipelineTimer.Stop()
		a.memoryPipelineTimer = nil
	}
	a.memoryPipelineScheduleSeq++
	seq := a.memoryPipelineScheduleSeq
	a.memoryPipelineScheduleMu.Unlock()
	if cancel != nil {
		log.Printf("[agent-qos] stop_memory_pipeline_schedule reason=%s seq=%d", strings.TrimSpace(reason), seq)
		cancel()
	}
}

func (a *App) isCurrentMemoryPipelineSchedule(seq uint64) bool {
	if a == nil {
		return false
	}
	a.memoryPipelineScheduleMu.Lock()
	defer a.memoryPipelineScheduleMu.Unlock()
	return a.memoryPipelineScheduleSeq == seq
}

// wireScheduledTaskChangeEvents points a task manager's change/run-start
// callbacks at the frontend refresh event. onChange covers persisted task
// state (completion, expire, edits); onRunStart covers the execution lease
// claim, so the UI can disable a running task's run button while it executes
// instead of learning the run happened only at completion.
func (a *App) wireScheduledTaskChangeEvents(m *scheduler.Manager) {
	m.SetOnChange(func() {
		a.emitEvent("scheduled-tasks-changed")
		a.bubaoProfileRefreshAfterScheduleChange()
	})
	m.SetOnRunStart(func() {
		a.emitEvent("scheduled-tasks-changed")
	})
}

func (a *App) ensureScheduledTaskManager() {
	a.ensureRunWindowManager()
	a.scheduledTaskManagerMu.Lock()
	defer a.scheduledTaskManagerMu.Unlock()
	if a.scheduledTaskManager != nil {
		return
	}
	a.ensureRemoteInfra()
	baseDir := a.getMaclawBaseDir()
	// scheduled_tasks.json is imported once. Later rows live in scheduled_tasks.db.
	stm, err := scheduler.NewManager(filepath.Join(baseDir, "scheduled_tasks.json"))
	if err == nil {
		a.scheduledTaskManager = stm
		// Notify frontend when task state changes (fire/expire/create/delete)
		// and when a run claims its lease.
		a.wireScheduledTaskChangeEvents(a.scheduledTaskManager)
		// Bot timers belong on the server clock. Copies saved into this
		// manager showed up under 计划任务 and counted a run every tick.
		if n := dropLocalDesktopBotScheduleRows(a.scheduledTaskManager); n > 0 {
			log.Printf("[desktop-bot-schedule] removed %d bot timer(s) from the local schedule; the server clock owns them", n)
		}
		// Start the scheduler immediately with a local executor that doesn't
		// depend on Hub connectivity. This ensures scheduled tasks fire even
		// for desktop-only users who never connect to Hub.
		// If Hub connects later, createAndWireHubClient() upgrades the executor
		// to a Hub-aware version that also pushes results to IM channels.
		a.scheduledTaskManager.StartWithExecutor(a.buildLocalScheduledTaskExecutor())
	} else {
		fmt.Printf("[ensureScheduledTaskManager] WARNING: failed to init: %v\n", err)
	}
}

// scheduledTaskManagerForIMHandler initializes and returns the App-wide
// scheduler under the same lock that protects its lazy creation. Local gateway
// handlers can arrive concurrently during startup, so they must not race a
// first-time assignment while attaching to the shared scheduler.
func (a *App) scheduledTaskManagerForIMHandler() *scheduler.Manager {
	if a == nil {
		return nil
	}
	a.ensureScheduledTaskManager()
	a.scheduledTaskManagerMu.Lock()
	defer a.scheduledTaskManagerMu.Unlock()
	return a.scheduledTaskManager
}

func (a *App) ensureMCPAutoDiscovery() {
	// Dormant discovery stays off unless the operator explicitly opts in:
	// a .mcp.json in a project directory (or a global mcp-servers.json) must
	// never register/probe MCP servers without consent. This function is also
	// not wired into startup; see the MCP review plan WP0.5.
	if !mcpAutoDiscoveryOptIn() {
		return
	}
	if a.mcpAutoDiscovery != nil {
		return
	}
	a.ensureRemoteInfra()
	if a.mcpRegistry == nil {
		return
	}
	a.mcpAutoDiscovery = NewMCPAutoDiscovery(a, nil, a.mcpRegistry)
	if err := a.mcpAutoDiscovery.ScanGlobal(); err != nil {
		fmt.Printf("[ensureMCPAutoDiscovery] WARNING: global MCP scan failed: %v\n", err)
	}
	if cfg, err := a.LoadConfig(); err == nil {
		for _, p := range cfg.Projects {
			if p.Path != "" {
				_ = a.mcpAutoDiscovery.ScanProject(p.Path)
				_ = a.mcpAutoDiscovery.WatchProject(p.Path)
			}
		}
	}
}

func (a *App) ensureTemplateManager() {
	if a.templateManager != nil {
		return
	}
	baseDir := a.getMaclawBaseDir()
	tm, err := NewSessionTemplateManager(filepath.Join(baseDir, "templates.json"))
	if err == nil {
		a.templateManager = tm
	}
}

func (a *App) ensureMDNSScanner() {
	// LAN mDNS discovery is opt-in only: without MACLAW_MCP_AUTO_DISCOVERY=on
	// no multicast probe runs and nothing is registered (WP0.5).
	if !mcpAutoDiscoveryOptIn() {
		return
	}
	if a.mdnsScanner != nil {
		return
	}
	a.ensureRemoteInfra()
	if a.mcpRegistry != nil {
		a.mdnsScanner = NewMDNSScanner(a.mcpRegistry)
	}
	if a.projectScanner == nil && a.mcpRegistry != nil {
		a.projectScanner = NewProjectScanner(a.mcpRegistry)
	}
}

func (a *App) ensureSkillMarketClient() {
	if a.skillMarketClient != nil {
		return
	}
	a.skillMarketClient = NewSkillMarketClient(a)
}

func (a *App) ensureSkillLifecycleManager() {
	if a.skillLifecycle != nil {
		a.skillLifecycle.StartBackgroundProcessing(context.Background(), skillUploadQueueProcessInterval)
		return
	}
	a.skillLifecycle = NewSkillLifecycleManager(a)
	a.skillLifecycle.StartBackgroundProcessing(context.Background(), skillUploadQueueProcessInterval)
}

func (a *App) recoverSkillUploadQueueAfterStartup() {
	probe := NewSkillLifecycleManager(a)
	runnable, err := probe.HasRunnableUploadItems(time.Now())
	if err != nil {
		log.Printf("[skill-lifecycle] startup queue probe failed: %v", err)
		return
	}
	if !runnable {
		return
	}
	a.ensureSkillLifecycleManager()
}

func (a *App) ensureSkillRunner() {
	a.ensureInteractionInfra()
	if a.skillRunner != nil || a.skillExecutor == nil {
		return
	}
	a.skillRunner = NewSkillRunner(a.skillExecutor)
	a.skillRunner.packageFn = a.packageSkillForMarket
	if err := a.skillRunner.UseDurableRuntimeStores(filepath.Join(a.GetDataDir(), "runtime")); err != nil {
		log.Printf("[skill-runner] durable runtime stores unavailable: %v", err)
	}

	// Wire evolution pipeline (async background self-evolution + self-repair).
	a.ensureEvolutionPipeline()
	a.skillRunner.evolutionPipeline = a.evolutionPipeline
	// Route self-repair through the pipeline so it shares delay/coalesce/throttle
	// with optimize/promote, and so SkillRunner does not spawn a parallel repair.
	if a.evolutionPipeline != nil && a.skillRunner != nil {
		runner := a.skillRunner
		a.evolutionPipeline.RepairHook = func(entry *corelib.NLSkillEntry, runArgs map[string]string) {
			// entry is already a deep copy from the pipeline.
			if entry == nil || runner == nil {
				return
			}
			// Re-check eligibility with latest repairer availability.
			if !runner.canStartRepairSkill(entry) {
				runner.repairingSkills.Delete(entry.Name)
				return
			}
			// Ensure pending marker is set (may already be set by updateUsageStats).
			runner.markSelfRepairPending(entry.Name)
			// Runs on the evolution worker goroutine — do not spawn another.
			runner.maybeRepairSkill(entry)
		}
		a.evolutionPipeline.RepairHookWithContext = func(ctx context.Context, entry *corelib.NLSkillEntry, runArgs map[string]string) {
			if entry == nil || runner == nil {
				return
			}
			if !runner.canStartRepairSkill(entry) {
				runner.repairingSkills.Delete(entry.Name)
				return
			}
			runner.markSelfRepairPending(entry.Name)
			runner.maybeRepairSkillWithContextAndArgs(ctx, entry, runArgs, false)
		}
	}
}

func (a *App) ensureEvolutionPipeline() {
	if a.evolutionPipeline != nil {
		return
	}
	pipeline := skill.NewEvolutionPipeline()
	pipeline.UsageTracker = a.usageTracker
	pipeline.Versioner = &skill.Versioner{}
	// Automatic definition changes are default-on (2026-12-19); an explicit
	// skill_evolution_enabled=false or the env kill switch turns the mutating
	// stages off while the worker stays alive for read-only observation.
	automaticEvolutionEnabled := false
	if cfg, err := a.LoadConfig(); err == nil {
		pipeline.RepairCooldown = skill.RepairCooldownFromHours(cfg.SkillEvolutionRepairCooldownHours)
		pipeline.MaxConcurrentWorkers = cfg.EffectiveSkillEvolutionMaxConcurrentWorkers()
		pipeline.WorkerTimeout = time.Duration(cfg.EffectiveSkillEvolutionWorkerTimeoutSeconds()) * time.Second
		automaticEvolutionEnabled = cfg.IsSkillEvolutionEnabled() && !skill.EvolutionEnvDisabled()
	}
	pipeline.EnableRepair = automaticEvolutionEnabled
	pipeline.EnableOptimizer = automaticEvolutionEnabled
	// NudgePromoter currently writes its generated YAML directly to the final
	// SkillsDir before asking a registrar to update config.  That bypasses the
	// GUI's staged SkillCommitter transaction (compensation, checked index,
	// final audit, and post-commit cleanup), so it is deliberately unavailable
	// here even when the broader evolution opt-in is enabled.  Do not wire a
	// registrar as an alternate persistence path; re-enable only once the core
	// promoter can submit a fully staged candidate to the shared committer.
	pipeline.EnablePromoter = false
	// RepairGate: sandbox-replay historical args before accepting repairs/optimizations.
	// Bash-only steps run via TempDirSandboxExecutor; non-bash steps soft-pass so
	// craft_tool-only skills are not false-rejected.
	pipeline.Gate = skill.NewRepairGate(skill.RepairGateConfig{}, skill.NewDefaultSandboxExecutor())
	pipeline.SkillLoader = func() []corelib.NLSkillEntry {
		if a.skillExecutor == nil {
			return nil
		}
		// loadSkills is self-synchronized (skillCacheMu + LoadConfig); avoid e.mu.
		return a.skillExecutor.loadSkills()
	}
	pipeline.SkillSaver = func(skills []corelib.NLSkillEntry) error {
		if a.skillExecutor == nil {
			return nil
		}
		// Serialize skill-table writes; saveSkills takes configMu via PatchConfig.
		return a.skillExecutor.withSkillListMutate(func() error {
			return a.skillExecutor.saveSkills(skills)
		})
	}
	// The pipeline's shared committer must hold the App-wide mutation boundary
	// across config, YAML, checked-index and final-audit phases. SkillSaver only
	// protects its individual config write; the transaction-wide guard prevents
	// a concurrent install/delete from publishing a stale full-list snapshot.
	pipeline.MutationMutex = &a.installMutex
	pipeline.MutationAdmission = func(skillName string) error {
		return ensureSkillEvolutionMutationAdmission(a, skillName)
	}
	pipeline.IndexRefresher = func() error {
		if a.toolRouter != nil {
			return a.toolRouter.RefreshSkillIndexChecked()
		}
		return nil
	}
	pipeline.FinalAuditor = func(event string, data map[string]string) error {
		return skill.RecordEvolutionEventStrict(event, data, "desktop")
	}
	// Wire LLM for optimization (lazy config picks up provider changes).
	pipeline.LLM = NewSkillEvolutionLLMAdapter(a.GetMaclawLLMConfig)
	pipeline.Optimizer = skill.NewSkillOptimizer(pipeline.LLM, pipeline.Gate, pipeline.Versioner)
	pipeline.OptimizeSecurityCheck = func(ctx context.Context, entry *corelib.NLSkillEntry) error {
		if entry == nil || a.isRiskGuardrailOffMode() {
			return nil
		}
		scanner := skill.NewSecurityScanner(nil)
		report := scanner.ScanInstallStaged(ctx, entry, entry.SkillDir, func(status string) {
			a.log(fmt.Sprintf("[skill-optimize-gui] security scan %s: %s", entry.Name, status))
		})
		if report == nil && a.skillInstallMissingScanShouldBlock() {
			return fmt.Errorf("security scan unavailable")
		}
		if report != nil && a.skillInstallUnattendedShouldBlock(report) {
			return fmt.Errorf("level=%s summary=%s", report.FinalLevel, report.Summary)
		}
		return nil
	}

	// Wire EventEmitter: durable audit + frontend notify when skills evolve.
	pipeline.EventEmitter = func(event string, data map[string]string) {
		if err := skill.RecordEvolutionEventStrict(event, data, "desktop"); err != nil {
			log.Printf("[skill-evolution] audit write failed event=%s: %v", event, err)
			// Success notifications are fail-closed: without a durable audit row
			// the UI must not claim that a repair/optimization/discovery committed.
			switch event {
			case skill.EventSkillRepaired, skill.EventSkillOptimized, skill.EventSkillAutoDiscovered:
				return
			}
		}
		a.emitEvent(event, data)
	}

	// Wire UploadTrigger: after successful optimization/promotion, enqueue
	// upload through SkillLifecycleManager (which applies portability gate,
	// runtime proof, package completeness, and quality checks before submission).
	//
	// NOTE: We pre-ensure the lifecycle manager here (on the main goroutine)
	// rather than inside the closure, because ensureSkillLifecycleManager is
	// not goroutine-safe (no internal mutex).
	a.ensureSkillLifecycleManager()
	pipeline.UploadTrigger = func(skillName string, _ *skill.SkillExecutionResultCompat) {
		if cfg, err := a.LoadConfig(); err != nil || !cfg.IsSkillAutoUploadEnabled() {
			return
		}
		if a.skillLifecycle == nil {
			return
		}
		if a.evolutionPipeline != nil && a.evolutionPipeline.HasPendingCompensation(skillName) {
			log.Printf("[evolution-pipeline] skip upload for %s: pending evolution compensation", skillName)
			return
		}
		// Find skill dir for the enqueue call.
		var skillDir string
		if a.skillExecutor != nil {
			for _, s := range a.skillExecutor.loadSkills() {
				if s.Name == skillName {
					if strings.EqualFold(strings.TrimSpace(s.Status), "staged") {
						log.Printf("[evolution-pipeline] skip upload for staged skill %s", skillName)
						return
					}
					skillDir = s.SkillDir
					break
				}
			}
		}
		if _, err := a.skillLifecycle.EnqueueUpload(
			context.Background(),
			skillName,
			skillDir,
			"skill_evolution_auto",
			true, // requireRuntimeProof  - must have at least one successful run
			true, // processNow  - try to upload immediately
		); err != nil {
			log.Printf("[evolution-pipeline] upload enqueue failed for %s: %v", skillName, err)
		}
	}

	a.evolutionPipeline = pipeline

	// Wire MaintenanceScheduler: runs BuildSkillMaintenancePlan every 24h,
	// persists high-value results to long-term memory / experience learning.
	pipeline.Scheduler = skill.NewMaintenanceScheduler(
		pipeline.SkillLoader,
		func(content string, tags []string) error {
			if a.memoryStore == nil {
				return nil
			}
			_, err := a.memoryStore.UpsertTaskArtifact(memory.TaskArtifactUpsertOptions{
				Title:            "Skill maintenance plan",
				Content:          content,
				Tags:             tags,
				IdentityTagCount: 2, // ["skill_maintenance", "auto_scheduled"] form stable identity
				SourceType:       "skill_maintenance",
			})
			return err
		},
	)
	pipeline.Scheduler.ObservationEnabled = func() bool {
		if cfg, err := a.LoadConfig(); err == nil {
			return cfg.IsSkillMaintenanceObservationEnabled()
		}
		// Preserve the historical fail-open behavior for read-only observation
		// when configuration is temporarily unavailable.
		return true
	}
	if a.usageTracker != nil {
		tracker := a.usageTracker
		pipeline.Scheduler.UsageIngester = func(skills []corelib.NLSkillEntry, opts skill.SkillMaintenancePlanOptions) int {
			return skill.IngestHighValueMaintenanceExperience(tracker, skills, opts)
		}
	}

	pipeline.Start()
}

// syncEvolutionPipelineFromConfig applies runtime configuration updates to the
// running EvolutionPipeline under its internal policyMu so concurrent workers
// and Status() readers never observe data races.
func (a *App) syncEvolutionPipelineFromConfig(cfg corelib.AppConfig) {
	if a == nil || a.evolutionPipeline == nil {
		return
	}
	autoEnabled := cfg.IsSkillEvolutionEnabled() && !skill.EvolutionEnvDisabled()
	promoterEnabled := false
	cooldown := skill.RepairCooldownFromHours(cfg.SkillEvolutionRepairCooldownHours)
	maxWorkers := cfg.EffectiveSkillEvolutionMaxConcurrentWorkers()
	workerTimeout := time.Duration(cfg.EffectiveSkillEvolutionWorkerTimeoutSeconds()) * time.Second
	a.evolutionPipeline.UpdatePolicy(skill.EvolutionPolicyUpdate{
		EnableRepair:         &autoEnabled,
		EnableOptimizer:      &autoEnabled,
		EnablePromoter:       &promoterEnabled,
		RepairCooldown:       &cooldown,
		MaxConcurrentWorkers: &maxWorkers,
		WorkerTimeout:        &workerTimeout,
	})
}

func (a *App) ensureLLMSecurityReview() {
	a.ensureInteractionInfra()
	if a.llmSecurityReview != nil {
		return
	}
	cfg := a.GetMaclawLLMConfig()
	a.llmSecurityReview = NewLLMSecurityReview(cfg)
}

// refreshMemoryEvolutionLLM wires the current MaClaw LLM caller into every
// memory component that can evolve or filter long-term memory. This is kept
// independent from embedding activation: text-only memory extraction and
// reflection should work even when vector search is disabled or unavailable.
func (a *App) computeMemoryEvolutionLLMFingerprint() string {
	configured := a.isMaclawLLMConfigured()
	cfg := a.GetMaclawLLMConfig()
	archiverOK := isArchiverLLMConfigured(configured, cfg)
	return fmt.Sprintf("%t|%t|%s|%s|%s|%s",
		configured,
		archiverOK,
		strings.TrimSpace(cfg.ProviderName),
		strings.TrimSpace(cfg.URL),
		strings.TrimSpace(cfg.Model),
		strings.TrimSpace(cfg.Protocol),
	)
}

func (a *App) refreshMemoryEvolutionLLM() {
	if a.memoryStore == nil || !a.isMaclawLLMConfigured() {
		return
	}
	createdMaintenance := false
	if a.memoryMaintenance == nil {
		createdMaintenance = true
		a.memoryMaintenance = memory.NewMaintenance(a.memoryStore, nil, guiMemoryEventEmitter{app: a})
		a.memoryMaintenance.InstallRuntime()
		if a.currentMemoryPipeline() == nil {
			a.setMemoryPipeline(a.memoryMaintenance.Pipeline())
		}
		if compressor := a.memoryMaintenance.Compressor(); compressor != nil {
			a.configureMemoryCompressor(compressor)
			var oldCompressor *MemoryCompressor
			a.compressorMu.Lock()
			if a.memoryCompressor != compressor {
				oldCompressor = a.memoryCompressor
				a.memoryCompressor = compressor
			}
			a.compressorMu.Unlock()
			if oldCompressor != nil {
				oldCompressor.Stop()
			}
		}
	}
	a.memoryMaintenance.SetLLM(&archiverLLMCaller{app: a})
	fp := a.computeMemoryEvolutionLLMFingerprint()
	a.memoryPipelineScheduleMu.Lock()
	fpChanged := a.memoryEvolutionLLMFingerprint != fp
	a.memoryEvolutionLLMFingerprint = fp
	a.memoryPipelineScheduleMu.Unlock()
	if createdMaintenance || fpChanged {
		a.triggerMemoryPipelineSoonWithReason(a.projectIndexMemoryDebounce(), "llm-config-changed")
	}
}

func (a *App) ensureExperienceExtractor() {
	a.ensureInteractionInfra()
	if a.experienceExtractor != nil {
		return
	}
	cfg := a.GetMaclawLLMConfig()
	a.experienceExtractor = NewExperienceExtractor(a, a.skillExecutor, cfg)
}

// skillHubRefreshWG tracks the fire-and-forget RefreshRecommendations
// goroutine spawned by ensureSkillHubClient so tests can drain it before
// stopping the app and removing temporary config directories (a successful
// refresh persists the HubCenter selection to config.json).
var skillHubRefreshWG sync.WaitGroup

func (a *App) ensureSkillHubClient() {
	a.ensureRemoteInfra()
	if a.skillHubClient != nil {
		return
	}
	a.ensureInteractionInfra()
	a.skillHubClient = NewSkillHubClient(a)
	// Async: don't block initialization on HubCenter reachability.
	skillHubRefreshWG.Add(1)
	go func(client *SkillHubClient) {
		defer skillHubRefreshWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = client.RefreshRecommendations(ctx)
	}(a.skillHubClient)
	if a.stopHubTicker == nil {
		a.stopHubTicker = make(chan struct{})
		go func(stop <-chan struct{}, client *SkillHubClient) {
			ticker := time.NewTicker(24 * time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					_ = client.RefreshRecommendations(context.Background())
				case <-stop:
					return
				}
			}
		}(a.stopHubTicker, a.skillHubClient)
	}
	if a.toolRouter != nil {
		a.toolRouter.SetHubClient(a.skillHubClient)
	}
}

func (a *App) ensureCapabilityGapDetector() {
	a.ensureInteractionInfra()
	if a.capabilityGapDetector != nil {
		return
	}
	a.ensureSkillHubClient()
	cfg := a.GetMaclawLLMConfig()
	a.capabilityGapDetector = NewCapabilityGapDetector(
		a, a.skillHubClient, a.skillExecutor, a.riskAssessor, a.auditLog, cfg,
	)
}

func (a *App) ensureGossipClient() {
	if a.gossipClient != nil {
		return
	}
	a.ensureInteractionInfra()
	a.gossipClient = NewGossipClient(a)
}

func (a *App) ensureGossipAutoPublish() {
	a.ensureGossipClient()
	if a.gossipAutoPublish != nil || a.gossipClient == nil {
		return
	}
	a.gossipAutoPublish = NewAutoPublishTrigger(a.gossipClient, func() bool {
		if cfg, err := a.LoadConfig(); err == nil {
			return cfg.GossipAutoPublish
		}
		return true
	})
	a.gossipAutoPublish.SetLLMConfigFn(func() corelib.MaclawLLMConfig {
		return a.GetMaclawLLMConfig()
	})
	a.gossipAutoPublish.SetGossipAllowedFn(func() bool {
		return a.isGossipAllowed()
	})
}

func (a *App) ensureContextBridge() {
	a.ensureInteractionInfra()
	if a.contextBridge != nil {
		return
	}
	a.contextBridge = NewContextBridge()
}

func (a *App) buildTrajectoryRecorderFactory() func() *TrajectoryRecorder {
	// Return a factory that checks the config dynamically on each call,
	// so toggling the setting at runtime takes effect immediately.
	return func() *TrajectoryRecorder {
		cfg, err := a.LoadConfig()
		if err != nil || !cfg.LLMTrajectoryLogging {
			return nil
		}
		recorder := NewTrajectoryRecorderForBaseDir(a.getMaclawBaseDir())
		recorder.SetPipeline(a.buildSkillAutoSummaryPipeline())
		return recorder
	}
}

func (a *App) buildSkillAutoSummaryPipeline() *SkillAutoSummaryPipeline {
	a.ensureInteractionInfra()
	if a.skillExecutor == nil {
		return nil
	}
	a.ensureSkillLifecycleManager()
	// Auto-summary runs after the user already executed these tools in-session.
	// DefaultSkillSecurityPolicy uses Ask for shell/network, but background
	// pipelines cannot surface a UI prompt — the old askFn always returned false
	// and dropped every learned skill that touched shell/network. Allow here;
	// execution-time tool guards still enforce policy when the skill is run.
	checker := NewSecurityPolicyChecker(SkillSecurityPolicy{
		NetworkAccess:    SecurityAllow,
		FileSystemAccess: SecurityAllow,
		ShellExec:        SecurityAllow,
		DatabaseAccess:   SecurityAllow,
	}, nil)
	// The pipeline's one model call is the skill brief (name, description and
	// parameter descriptions); it runs on a background goroutine after a
	// session, and a stalled endpoint must only delay that one learning, not
	// hold resources for the default repair timeout.
	return NewSkillAutoSummaryPipeline(
		NewTagGenerator(),
		checker,
		a.skillExecutor,
		nil,
	).WithNamingLLM(NewSkillEvolutionLLMAdapter(a.GetMaclawLLMConfig).WithTimeout(45 * time.Second)).WithEmbedder(a.skillLearningEmbedder)
}

func (a *App) ensureAITrace() {
	if a.aiTrace != nil {
		return
	}
	a.aiTrace = NewAITraceService()
}

func (a *App) ensureSecurityRiskAnalyzer() {
	a.ensureInteractionInfra()
	if a.securityRiskAnalyzer != nil {
		return
	}
	a.securityRiskAnalyzer = NewSecurityRiskAnalyzer()
}

func (a *App) ensureSecurityFirewall() {
	a.ensureInteractionInfra()
	if a.securityFirewall != nil {
		return
	}
	a.ensureSecurityRiskAnalyzer()
	a.ensureAuditLog()
	if a.policyEngine != nil && a.securityRiskAnalyzer != nil && a.auditLog != nil {
		a.securityFirewall = NewSecurityFirewall(a.securityRiskAnalyzer, a.policyEngine, a.auditLog)
	}
}

func (a *App) ensureLocalMCPManager() {
	a.ensureInteractionInfra()
	if a.localMCPManager != nil {
		return
	}
	a.localMCPManager = NewLocalMCPManager(a.mcpRegistry)
	if a.toolDefGenerator != nil {
		a.toolDefGenerator.SetLocalMCPManager(a.localMCPManager)
	}
}

func (a *App) autoStartLocalMCPServers(entries []corelib.LocalMCPServerEntry) {
	// Start only the entries that explicitly opted into AutoStart. A full
	// SyncFromConfig() (which starts every enabled local server) would let one
	// AutoStart entry launch an imported/manual entry too; the manager's
	// "sync starts all enabled" contract stays intact for explicit syncs.
	for _, server := range entries {
		if server.Disabled || !server.AutoStart || !a.mcpRuntimeSyncAllowsAutomaticStart(server) {
			continue
		}
		a.ensureLocalMCPManager()
		if a.localMCPManager == nil {
			return
		}
		manager := a.localMCPManager
		serverID := strings.TrimSpace(server.ID)
		if serverID == "" {
			continue
		}
		go func() {
			if _, err := manager.StartServerChecked(serverID); err != nil {
				log.Printf("[LocalMCP] auto-start %s failed: %v", serverID, err)
				return
			}
			a.invalidateIMToolCaches()
		}()
	}
}

func (a *App) ensureOrchestrator() {
	a.ensureInteractionInfra()
	if a.orchestrator == nil && a.remoteSessions != nil && a.sharedContext != nil && a.toolSelector != nil {
		a.orchestrator = NewOrchestrator(a, a.remoteSessions, a.sharedContext, a.toolSelector)
	}
}

func (a *App) ensureTaskOrchestrator2() {
	a.ensureInteractionInfra()
	if a.taskOrchestrator2 == nil && a.remoteSessions != nil && a.toolSelector != nil {
		a.ensureContextBridge()
		a.taskOrchestrator2 = NewTaskOrchestrator2WithPersist(a.remoteSessions, a.toolSelector, a.contextBridge, filepath.Join(a.GetDataDir(), "runtime", "task_plans.json"))
		if err := a.taskOrchestrator2.UseDurableRuntimeStores(filepath.Join(a.GetDataDir(), "runtime")); err != nil {
			log.Printf("[task-orchestrator] durable runtime stores unavailable: %v", err)
		}
	}
}

func (a *App) ensureContextResolver() {
	a.ensureInteractionInfra()
	if a.contextResolver == nil {
		a.contextResolver = NewSessionContextResolver(a)
	}
}

func (a *App) ensureSessionPrecheck() {
	a.ensureInteractionInfra()
	if a.sessionPrecheck == nil {
		a.sessionPrecheck = NewSessionPrecheck(a)
	}
}

func (a *App) ensureConversationArchiver() {
	a.ensureInteractionInfra()
	if a.memoryStore == nil {
		a.ensureMemoryStore()
	}
	a.ensureMemoryPipeline()
	if a.conversationArchiver == nil && a.memoryStore != nil {
		a.conversationArchiver = NewConversationArchiver(a.memoryStore, a)
	}
	if a.conversationArchiver != nil {
		a.conversationArchiver.SetSlotScopeResolver(func(userID string) *agent.UnfinishedTaskSlot {
			mem := a.ensureConversationMemory()
			if mem == nil {
				return nil
			}
			return mem.ActiveUnfinishedSlot(userID)
		})
	}
}

func (a *App) ensureSessionCheckpointer() {
	a.ensureInteractionInfra()
	if a.memoryStore == nil {
		a.ensureMemoryStore()
	}
	a.ensureContextBridge()
	if a.sessionCheckpointer == nil && a.memoryStore != nil {
		a.sessionCheckpointer = NewSessionCheckpointer(a.memoryStore, a.contextBridge)
	}
}

func (a *App) ensureStartupFeedback() {
	a.ensureInteractionInfra()
	if a.startupFeedback == nil && a.remoteSessions != nil {
		a.startupFeedback = NewSessionStartupFeedback(a.remoteSessions)
	}
	a.ensureSessionCheckpointer()
	if a.startupFeedback == nil || a.sessionCheckpointer == nil {
		return
	}
	a.startupFeedback.SetCheckpointer(a.sessionCheckpointer)
	a.startupFeedback.SetUnfinishedSlotResolver(func(projectPath string) *agent.UnfinishedTaskSlot {
		mem := a.ensureConversationMemory()
		if mem == nil {
			return nil
		}
		slot := mem.ActiveUnfinishedSlot(desktopUserID)
		if slot == nil {
			return nil
		}
		if strings.TrimSpace(slot.ProjectPath) != strings.TrimSpace(projectPath) {
			return nil
		}
		return slot
	})
}

func (a *App) ensureConversationMemory() *agent.ConversationMemory {
	// Do not hold the memory lock while bootstrapping remote infrastructure:
	// that bootstrap can construct handlers which also need this shared memory.
	if strings.TrimSpace(a.testHomeDir) == "" {
		a.ensureRemoteInfra()
	}
	a.conversationMemoryMu.Lock()
	defer a.conversationMemoryMu.Unlock()
	if a.aiConversationMemory != nil {
		return a.aiConversationMemory
	}
	if strings.TrimSpace(a.testHomeDir) != "" {
		storePath := filepath.Join(a.GetDataDir(), "ai_assistant_conversation.json")
		databasePath := strings.TrimSuffix(storePath, filepath.Ext(storePath)) + ".db"
		_, jsonErr := os.Stat(storePath)
		_, databaseErr := os.Stat(databasePath)
		if jsonErr == nil || databaseErr == nil {
			if jsonErr == nil {
				log.Printf("[paths] ai_conversation_memory mode=persistent db_path=%q legacy_json=%q", databasePath, storePath)
			} else {
				log.Printf("[paths] ai_conversation_memory mode=persistent db_path=%q", databasePath)
			}
			a.aiConversationMemory = agent.NewPersistentConversationMemory(storePath)
		} else {
			log.Printf("[paths] ai_conversation_memory mode=memory test_home=%q missing_db=%q", a.testHomeDir, databasePath)
			a.aiConversationMemory = agent.NewConversationMemory()
		}
		a.attachPetConversationFile(a.aiConversationMemory)
		return a.aiConversationMemory
	}
	storePath := filepath.Join(a.GetDataDir(), "ai_assistant_conversation.json")
	databasePath := strings.TrimSuffix(storePath, filepath.Ext(storePath)) + ".db"
	if _, jsonErr := os.Stat(storePath); jsonErr == nil {
		log.Printf("[paths] ai_conversation_memory mode=persistent db_path=%q legacy_json=%q", databasePath, storePath)
	} else {
		log.Printf("[paths] ai_conversation_memory mode=persistent db_path=%q", databasePath)
	}
	// The desktop transcript can be tens of megabytes. Parse it off the startup
	// path; the first history read waits until the load finishes.
	mem := agent.NewBackgroundPersistentConversationMemoryAfterLoad(storePath, func(loaded *agent.ConversationMemory) {
		a.attachPetConversationFileDuringLoad(loaded)
	})
	a.aiConversationMemory = mem
	return mem
}

// currentConversationMemory returns the currently published shared memory
// without creating one. UI/read-only paths use it so a data-directory reset
// cannot race with an unsynchronised pointer read.
func (a *App) currentConversationMemory() *agent.ConversationMemory {
	if a == nil {
		return nil
	}
	a.conversationMemoryMu.Lock()
	defer a.conversationMemoryMu.Unlock()
	return a.aiConversationMemory
}

func (a *App) ensureAIConfirmationStore() *aiConfirmationStore {
	a.ensureRemoteInfra()
	a.confirmationStoreMu.Lock()
	defer a.confirmationStoreMu.Unlock()
	if a.aiConfirmationStore == nil {
		storePath := filepath.Join(a.GetDataDir(), "ai_assistant_confirmation.json")
		log.Printf("[paths] ai_confirmation_store path=%q", storePath)
		a.aiConfirmationStore = newAIConfirmationStore(storePath)
	}
	return a.aiConfirmationStore
}

func (a *App) currentAIConfirmationStore() *aiConfirmationStore {
	if a == nil {
		return nil
	}
	a.confirmationStoreMu.Lock()
	defer a.confirmationStoreMu.Unlock()
	return a.aiConfirmationStore
}

func (a *App) ensureDocGenerator() {
	if a.docGenerator != nil {
		return
	}
	a.docGenerator = swarm.NewSwarmDocGenerator()
}

func (a *App) ensureAuditLog() {
	if a.auditLog != nil {
		return
	}
	dir := filepath.Join(a.GetDataDir(), "audit")
	al, err := NewAuditLog(dir)
	if err == nil {
		a.auditLog = al
	}
}

// createAndWireHubClient creates a new RemoteHubClient, wires all subsystem
// handlers into it, and connects. This keeps hub-client setup in one place.
func (a *App) createAndWireHubClient() *RemoteHubClient {
	cwStart := time.Now()
	a.logMemorySnapshot("createAndWireHubClient:start")
	a.ensureInteractionInfra()
	log.Printf("[createAndWireHubClient] ensureInteractionInfra done in %v", time.Since(cwStart))
	hubClient := NewRemoteHubClient(a, a.remoteSessions)
	a.remoteSessions.SetHubClient(hubClient)
	hubClient.configureIMHandler = func(handler *IMMessageHandler) {
		if a.capabilityGapDetector == nil {
			a.ensureCapabilityGapDetector()
		}
		if a.capabilityGapDetector != nil {
			handler.SetCapabilityGapDetector(a.capabilityGapDetector)
		}
		if a.toolDefGenerator != nil {
			a.ensureLocalMCPManager()
			handler.SetToolDefGenerator(a.toolDefGenerator)
		}
		if a.toolRouter != nil {
			handler.SetToolRouter(a.toolRouter)
		}
		if a.usageTracker != nil {
			handler.SetUsageTracker(a.usageTracker)
		}
		if a.memoryStore == nil {
			a.ensureMemoryStore()
		}
		if a.memoryStore != nil {
			handler.SetMemoryStore(a.memoryStore)
		}
		if store := a.ensureAIConfirmationStore(); store != nil {
			handler.SetConfirmationStore(store)
		}
		a.ensureAITrace()
		if a.aiTrace != nil {
			handler.SetTraceService(a.aiTrace)
		}
		handler.SetTrajectoryRecorderFactory(a.buildTrajectoryRecorderFactory())
		if a.configManager != nil {
			handler.SetConfigManager(a.configManager)
		}
		a.ensureTemplateManager()
		if a.templateManager != nil {
			handler.SetTemplateManager(a.templateManager)
		}
		if a.scheduledTaskManager != nil {
			handler.SetScheduledTaskManager(a.scheduledTaskManager)
		}
		if a.contextResolver == nil {
			a.ensureContextResolver()
		}
		if a.contextResolver != nil {
			handler.SetContextResolver(a.contextResolver)
		}
		if a.sessionPrecheck == nil {
			a.ensureSessionPrecheck()
		}
		if a.sessionPrecheck != nil {
			handler.SetSessionPrecheck(a.sessionPrecheck)
		}
		a.ensureStartupFeedback()
		if a.startupFeedback != nil {
			handler.SetStartupFeedback(a.startupFeedback)
		}
		if a.securityFirewall == nil {
			a.ensureSecurityFirewall()
		}
		if a.securityFirewall != nil {
			handler.SetSecurityFirewall(a.securityFirewall)
		}
		// Wire IM file sender so the desktop AI assistant can forward files to
		// the user's Feishu/WeChat. Prefer local Weixin gateway; fall back to Hub.
		handler.SetStructuredIMFileSender(func(req agent.IMFileDeliveryRequest) error {
			return a.forwardDesktopFileToIMRequest(hubClient, req)
		})
		// Initialize and wire BackgroundLoopManager + SessionMonitor.
		statusC := make(chan StatusEvent, 32)
		blm := NewBackgroundLoopManager(statusC)
		// Emit Wails event when background loop state changes.
		blm.OnChange = func() {
			if a.ctx != nil {
				a.emitEvent("background-loops-changed")
			}
		}
		handler.SetBackgroundLoopManager(blm)
		// Register GUI automation tools with async background replay support.
		registerGUIAutomationTools(handler.registry, blm, handler.agentActivity, statusC, a)
		// Text-primary Computer Use (OmniParser + OCR SoM for non-vision models).
		bindComputerUseYOLOGate(a)
		registerComputerUseTools(handler.registry, a)
		// Keep group discussion available after late tool registration rebuilds.
		registerGroupDiscussionTools(handler.registry, a, handler)
		// Rebuild the tool builder so it picks up the newly registered GUI tools.
		handler.toolBuilder = NewDynamicToolBuilder(handler.registry)
		// A rebuilt builder starts without its hybrid retriever. Restore it only
		// when full vector search is active; intent-only embedding must remain
		// limited to routing and interruption relevance.
		if a.embeddingActivated.Load() {
			if emb := a.activeInterruptEmbedder(); emb != nil {
				handler.toolBuilder.SetEmbedder(emb)
			}
		}
		// Re-sync the router's registry snapshot so late-registered tools
		// (computer_* and group discussion) get Priority/Tags scoring.
		handler.SetToolRouter(a.toolRouter)
		// Wire skill-aware routing to the tool builder.
		if a.skillExecutor != nil {
			handler.toolBuilder.SetSkillProvider(&skillExecutorProvider{executor: a.skillExecutor})
		}
		// Keep interruption relevance on the intent runtime even when the user
		// has disabled vector search. Tool vector retrieval was restored above
		// only when full activation is active, so do not infer that policy from
		// memoryStore's embedder here.
		if emb := a.activeInterruptEmbedder(); emb != nil && handler.interruptHandler != nil {
			handler.interruptHandler.SetEmbedder(emb)
		}
		// Wire the statusC into the chat loop's LoopContext so it can drain
		// background events. This is done lazily: the chat LoopContext gets
		// statusC assigned in HandleIMMessageWithProgress before runAgentLoop.

		sm := NewSessionMonitor(a.remoteSessions, statusC, 20*time.Second)
		handler.SetSessionMonitor(sm)

		a.ensureConversationArchiver()
		if a.conversationArchiver != nil {
			handler.memory.Archiver = a.conversationArchiver
		}
	}
	if a.ioRelay != nil {
		hubClient.SetIORelay(a.ioRelay)
	}
	// Wire the scheduled task executor so that due tasks are sent to the
	// agent loop via the IM handler, making scheduled tasks actually fire.
	// This upgrades the local executor (set in ensureScheduledTaskManager)
	// to a Hub-aware version that also pushes results to IM channels.
	if a.scheduledTaskManager != nil {
		a.scheduledTaskManager.SetExecutor(a.buildHubScheduledTaskExecutor(hubClient))
		a.wireScheduledTaskChangeEvents(a.scheduledTaskManager)
	}
	// Pre-initialize the IM handler before exposing AI assistant readiness so the
	// first chat request does not pay handler construction/configuration cost.
	preInitStart := time.Now()
	hubClient.ensureIMHandler()
	log.Printf("[createAndWireHubClient] ensureIMHandler (pre-init) done in %v", time.Since(preInitStart))
	connectStart := time.Now()
	_ = hubClient.Connect()
	log.Printf("[createAndWireHubClient] Hub Connect done in %v", time.Since(connectStart))
	a.logMemorySnapshot("createAndWireHubClient:connected")
	a.markAIAssistantReady()
	log.Printf("[createAndWireHubClient] total=%v -AI assistant now ready", time.Since(cwStart))
	a.emitEvent("ai-assistant-init-progress", "ready")
	// Do not eagerly warm tools or HTTP connections after Hub login/connect.
	// That extra preload is not required for correctness and causes a large
	// idle memory jump right after first login.

	// Start configured client-side IM gateways.
	a.syncIMGatewaysFromConfig()

	return hubClient
}

// prepareHubClientSync performs the synchronous (fast, no network I/O) portion of
// Hub client setup: creates the client, configures the IM handler, and wires all
// subsystems. This is safe to call on the startup critical path because it only
// does in-memory initialization and local file reads.
func (a *App) prepareHubClientSync() {
	a.hubClientEnsureMu.Lock()
	defer a.hubClientEnsureMu.Unlock()
	if a.remoteSessions != nil {
		if existing := a.remoteSessions.GetHubClient(); existing != nil && existing.configureIMHandler != nil {
			log.Printf("[prepareHubClientSync] hubClient already prepared; skipping")
			return
		}
	}
	cwStart := time.Now()
	a.logMemorySnapshot("prepareHubClientSync:start")
	a.ensureInteractionInfra()
	log.Printf("[prepareHubClientSync] ensureInteractionInfra done in %v", time.Since(cwStart))
	hubClient := a.remoteSessions.GetHubClient()
	if hubClient == nil {
		hubClient = NewRemoteHubClient(a, a.remoteSessions)
		a.remoteSessions.SetHubClient(hubClient)
	}
	hubClient.configureIMHandler = a.buildHubClientIMHandlerConfigurator(hubClient)
	if a.ioRelay != nil {
		hubClient.SetIORelay(a.ioRelay)
	}
	// Wire the scheduled task executor so that due tasks are sent to the
	// agent loop via the IM handler, making scheduled tasks actually fire.
	if a.scheduledTaskManager != nil {
		a.scheduledTaskManager.SetExecutor(a.buildHubScheduledTaskExecutor(hubClient))
		a.wireScheduledTaskChangeEvents(a.scheduledTaskManager)
	}
	// Pre-initialize the IM handler so the first chat request does not pay
	// handler construction/configuration cost.
	//
	// This stays synchronous on purpose. IsAIAssistantReady/GetAIAssistantInitStatus
	// treat a missing handler as "not ready", so returning before the handler
	// exists reports the assistant as unready and makes callers self-heal a
	// client that is already being built. Moving this to the background traded a
	// startup win for a readiness race; the honest fix is to make handler
	// construction itself cheaper, not to hide it.
	preInitStart := time.Now()
	hubClient.ensureIMHandler()
	log.Printf("[prepareHubClientSync] ensureIMHandler (pre-init) done in %v", time.Since(preInitStart))
	a.logMemorySnapshot("prepareHubClientSync:done")
	log.Printf("[prepareHubClientSync] total=%v", time.Since(cwStart))
}

// asyncHubConnect performs Hub WebSocket connection, authentication, and post-connect
// setup in a background goroutine. This is the network I/O portion that was previously
// blocking startup(). After successful auth, it emits the "ready" event and refreshes
// IM gateway claims. Startup already opened the sockets. sendMachineHelloLocked()
// runs in a separate goroutine so it doesn't delay the "ready" signal. On failure,
// the system operates in degraded mode (local features, including those sockets, work).
func (a *App) asyncHubConnect() {
	connectStart := time.Now()
	log.Printf("[asyncHubConnect] starting Hub connection in background")

	hubClient := a.remoteSessions.GetHubClient()
	if hubClient == nil {
		log.Printf("[asyncHubConnect] no hub client available, skipping")
		return
	}
	hubClient.watchOnce.Do(func() { go hubClient.watchHubConnection(nil) })

	// ConnectAuthOnly performs WebSocket dial + sendMachineAuth + read auth response
	// without calling sendMachineHelloLocked(). This allows us to emit "ready"
	// immediately after auth succeeds.
	err := hubClient.ConnectAuthOnly()
	if err != nil {
		log.Printf("[asyncHubConnect] Hub auth failed in %v: %v -operating in degraded mode", time.Since(connectStart), err)
		// Degraded mode: local LLM, local tools, and the IM sockets started
		// during GUI startup still work. Hub relay waits for reconnect.
		a.emitEvent("ai-assistant-init-progress", "degraded")
		return
	}

	log.Printf("[asyncHubConnect] Hub auth succeeded in %v", time.Since(connectStart))
	a.logMemorySnapshot("asyncHubConnect:connected")
	a.emitEvent("ai-assistant-init-progress", "ready")

	// sendMachineHelloLocked() runs in a separate goroutine so its network
	// latency (tool version checks, skill list sync) doesn't delay UI
	// interactivity or the "ready" signal.
	go func() {
		helloStart := time.Now()
		hubClient.mu.Lock()
		// Verify connection is still alive before sending hello.
		// Between auth completion and acquiring the lock, the connection
		// may have been closed by a concurrent disconnect/reconnect.
		if hubClient.conn == nil || !hubClient.connected {
			hubClient.mu.Unlock()
			log.Printf("[asyncHubConnect] sendMachineHelloLocked skipped: connection lost before hello")
			return
		}
		err := hubClient.sendMachineHelloLocked()
		hubClient.mu.Unlock()
		if err != nil {
			log.Printf("[asyncHubConnect] sendMachineHelloLocked failed in %v: %v", time.Since(helloStart), err)
			// Hello failure is non-fatal -connection is already established,
			// auth succeeded, and local features work. Hub will eventually
			// receive hello on next heartbeat or reconnect.
			return
		}
		log.Printf("[asyncHubConnect] sendMachineHelloLocked done in %v", time.Since(helloStart))
	}()

	// Refresh IM gateways now that Hub can accept claims. Startup already opened
	// the sockets; this is idempotent when nothing in config changed.
	a.syncIMGatewaysFromConfig()
}

// buildHubClientIMHandlerConfigurator returns the configureIMHandler closure used by
// both createAndWireHubClient (legacy path) and prepareHubClientSync (new non-blocking path).
func (a *App) buildHubClientIMHandlerConfigurator(hubClient *RemoteHubClient) func(handler *IMMessageHandler) {
	return func(handler *IMMessageHandler) {
		// This closure measured ~1.2s of the startup critical path. Each step is
		// an ensure* that may lazily open a store, so the slow one has to be
		// named before anything can be deferred. Only steps over 20ms are
		// reported; the list is long and most are free.
		wireStarted := time.Now()
		stepAt := wireStarted
		mark := func(name string) {
			now := time.Now()
			if took := now.Sub(stepAt); took >= 20*time.Millisecond {
				bootLog("[perf] im-wire step=%s took=%s at=%s", name,
					took.Round(time.Millisecond), now.Sub(wireStarted).Round(time.Millisecond))
			}
			stepAt = now
		}
		if a.capabilityGapDetector == nil {
			a.ensureCapabilityGapDetector()
		}
		mark("capability-gap-detector")
		if a.capabilityGapDetector != nil {
			handler.SetCapabilityGapDetector(a.capabilityGapDetector)
		}
		if a.toolDefGenerator != nil {
			a.ensureLocalMCPManager()
			handler.SetToolDefGenerator(a.toolDefGenerator)
		}
		mark("local-mcp-manager")
		if a.toolRouter != nil {
			handler.SetToolRouter(a.toolRouter)
		}
		if a.usageTracker != nil {
			handler.SetUsageTracker(a.usageTracker)
		}
		if a.memoryStore == nil {
			a.ensureMemoryStore()
		}
		mark("memory-store")
		if a.memoryStore != nil {
			handler.SetMemoryStore(a.memoryStore)
		}
		if store := a.ensureAIConfirmationStore(); store != nil {
			handler.SetConfirmationStore(store)
		}
		mark("confirmation-store")
		a.ensureAITrace()
		if a.aiTrace != nil {
			handler.SetTraceService(a.aiTrace)
		}
		handler.SetTrajectoryRecorderFactory(a.buildTrajectoryRecorderFactory())
		mark("trajectory-recorder")
		if a.configManager != nil {
			handler.SetConfigManager(a.configManager)
		}
		a.ensureTemplateManager()
		mark("template-manager")
		if a.templateManager != nil {
			handler.SetTemplateManager(a.templateManager)
		}
		if a.scheduledTaskManager != nil {
			handler.SetScheduledTaskManager(a.scheduledTaskManager)
		}
		if a.contextResolver == nil {
			a.ensureContextResolver()
		}
		mark("context-resolver")
		if a.contextResolver != nil {
			handler.SetContextResolver(a.contextResolver)
		}
		if a.sessionPrecheck == nil {
			a.ensureSessionPrecheck()
		}
		mark("session-precheck")
		if a.sessionPrecheck != nil {
			handler.SetSessionPrecheck(a.sessionPrecheck)
		}
		a.ensureStartupFeedback()
		mark("startup-feedback")
		if a.startupFeedback != nil {
			handler.SetStartupFeedback(a.startupFeedback)
		}
		if a.securityFirewall == nil {
			a.ensureSecurityFirewall()
		}
		if a.securityFirewall != nil {
			handler.SetSecurityFirewall(a.securityFirewall)
		}
		// Wire IM file sender so the desktop AI assistant can forward files to
		// the user's Feishu/WeChat. Prefer local Weixin gateway; fall back to Hub.
		handler.SetStructuredIMFileSender(func(req agent.IMFileDeliveryRequest) error {
			return a.forwardDesktopFileToIMRequest(hubClient, req)
		})
		// Initialize and wire BackgroundLoopManager + SessionMonitor.
		statusC := make(chan StatusEvent, 32)
		blm := NewBackgroundLoopManager(statusC)
		// Emit Wails event when background loop state changes.
		blm.OnChange = func() {
			if a.ctx != nil {
				a.emitEvent("background-loops-changed")
			}
		}
		handler.SetBackgroundLoopManager(blm)
		// Register GUI automation tools with async background replay support.
		registerGUIAutomationTools(handler.registry, blm, handler.agentActivity, statusC, a)
		// Text-primary Computer Use (OmniParser + OCR SoM for non-vision models).
		bindComputerUseYOLOGate(a)
		registerComputerUseTools(handler.registry, a)
		// Keep group discussion available after late tool registration rebuilds.
		registerGroupDiscussionTools(handler.registry, a, handler)
		// Rebuild the tool builder so it picks up the newly registered GUI tools.
		handler.toolBuilder = NewDynamicToolBuilder(handler.registry)
		// Re-sync the router's registry snapshot so late-registered tools
		// (computer_* and group discussion) get Priority/Tags scoring.
		handler.SetToolRouter(a.toolRouter)
		// Wire skill-aware routing to the tool builder.
		if a.skillExecutor != nil {
			handler.toolBuilder.SetSkillProvider(&skillExecutorProvider{executor: a.skillExecutor})
		}
		// Interruption relevance is useful with intent-only embedding as well;
		// tool vector retrieval is restored above only for full activation.
		if emb := a.activeInterruptEmbedder(); emb != nil && handler.interruptHandler != nil {
			handler.interruptHandler.SetEmbedder(emb)
		}

		sm := NewSessionMonitor(a.remoteSessions, statusC, 20*time.Second)
		handler.SetSessionMonitor(sm)

		a.ensureConversationArchiver()
		if a.conversationArchiver != nil {
			handler.memory.Archiver = a.conversationArchiver
		}
	}
}

// tryLockTool attempts to acquire a lock for installing a specific tool
// Returns true if lock acquired, false if tool is already being installed
func (a *App) tryLockTool(toolName string) bool {
	a.toolLockMutex.Lock()
	defer a.toolLockMutex.Unlock()

	if a.toolInstallLocks == nil {
		a.toolInstallLocks = make(map[string]bool)
	}
	if a.toolInstallLocks[toolName] {
		return false // Already being installed
	}
	a.toolInstallLocks[toolName] = true
	return true
}

// unlockTool releases the lock for a specific tool
func (a *App) unlockTool(toolName string) {
	a.toolLockMutex.Lock()
	defer a.toolLockMutex.Unlock()
	delete(a.toolInstallLocks, toolName)
}

// isToolLocked checks if a tool is currently being installed
func (a *App) isToolLocked(toolName string) bool {
	a.toolLockMutex.Lock()
	defer a.toolLockMutex.Unlock()
	if a.toolInstallLocks == nil {
		return false
	}
	return a.toolInstallLocks[toolName]
}

// IsToolBeingInstalled checks if a tool is currently being installed (exported for frontend)
func (a *App) IsToolBeingInstalled(toolName string) bool {
	return false
}

func (a *App) syncIMGatewaysFromConfig() {
	// Each channel serializes itself. imGatewaySyncMu stays with the
	// third-party listener and the hardware controls that share it: holding
	// that lock across a Lansenger token fetch or Slack auth check also
	// stalled Hub's post-connect hardware sync and status reads.
	var wg sync.WaitGroup
	start := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}
	start(a.ensureQQBotGateway)
	start(a.ensureTelegramGateway)
	start(a.ensureSlackGateway)
	start(a.ensureMessengerGateway)
	start(a.ensureWeixinGateway)
	start(a.ensureLansengerGateway)
	start(a.ensureThirdPartyGateway)
	wg.Wait()
}

// releaseIMSyncLock runs stop without holding mu. The caller must hold mu.
// Gateway Stop waits for in-flight message handlers, and a handler can call
// SyncFromConfig to send a reply. Keeping mu across that wait deadlocks the handler.
func releaseIMSyncLock(mu *sync.Mutex, stop func()) {
	if stop == nil {
		return
	}
	mu.Unlock()
	defer mu.Lock()
	stop()
}

// startup is called when the app starts. The context is saved
// so we can call the runtime methods
func (a *App) startup(ctx context.Context) {
	// Quit flushes through this hook before its deadline starts. Register it
	// before the --quit fast path so that launch also writes the resume slot.
	appExit.setPrepareExit(a.prepareProcessExit)
	// Sampled before any slow startup work. A language choice that lands while
	// config is still loading must keep the sidecar, or the companion follows
	// the previous language after the main window has already switched.
	languageSeq := a.currentUILanguageSeq()
	startupBegin := time.Now()
	log.Printf("[startup] begin")
	bootLog("App.startup ctx_nil=%v", ctx == nil)
	// Return freed heap to the OS once the app has been idle for a while so
	// RSS drops after work finishes instead of only when a model unloads.
	applyMemoryLimit()
	startIdleMemoryReleaser()
	a.ctx = ctx
	// Managed browser pages stay in the assistant preview. This must run
	// before any browser session so the first launch is already windowless.
	a.installAgentBrowserStage()
	a.installDesktopHandoff()
	// Recover the persistent desktop-bot outbox so sends that were queued or
	// unadmitted when the app last closed come back as still-to-deliver. The
	// data dir is derivable this early; loading now keeps a restarted window
	// honest about what never reached Hub.
	a.desktopBotOutboxInit()
	// `MaClaw.exe --quit` only reaches OnStartup when no running instance was
	// there to receive the handoff. The user asked for an exit, so do not open
	// a window just because there was nothing to quit.
	if secondInstanceRequestsQuit(os.Args[1:]) {
		log.Printf("[exit-lifecycle] --quit without a running instance; exiting")
		requestAppQuit(ctx)
		return
	}
	a.installMermaidPDFRaster()
	botNoticeApp.Store(a)
	// Repair the command PATH for every corelib shell (background tasks,
	// craft scripts) the way codingCommandEnv repairs the coding bash: a
	// machine whose PATH lacks the Go install must not fail `go build` in
	// the general assistant or a background task either.
	installCorelibCommandEnvAugmenter()
	// Picture PDFs have no text layer. Wire OCR before the first document read
	// so auto-extract and office(read_document) share the local engine.
	wireOfficeImagePDFOCR()
	if err := registerFileCompanionLinuxDesktop(); err != nil {
		log.Printf("[file-companion] linux desktop register: %v", err)
	}
	a.watchFrontendPaint()
	// Runtime watchdog for the WebView2 "renders but input dies" failure mode;
	// boot-time paint watches cannot detect it because the render heartbeat
	// keeps ticking (see frontend_input_watch.go).
	a.watchFrontendInput()
	// On Windows, set the native HWND icon as early as possible so the taskbar
	// and window switcher use the same asset as the notification-area icon.
	setMainWindowIconFromTray()
	// Initialize agentView sequence with a time-based epoch so post-restart
	// events are never rejected as stale by a surviving frontend WebView.
	a.initAgentViewSeqEpoch()
	// Initialize code event emitter for code preview panel.
	a.codeEventEmitter = NewCodeEventEmitter(a)
	// A panic or an early return still releases the environment check.
	// The --quit return above stays ahead of this defer: that launch exits
	// before any window exists. On a panic the superseded flag is stored
	// first, so the check sees a closed startup and does not read a
	// half-migrated data directory.
	defer a.noteStartupConfigReady()
	defer func() {
		if rec := recover(); rec != nil {
			a.startupSuperseded.Store(true)
			panic(rec)
		}
	}()
	// Click launch: the WebView is already coming up on the UI thread. Wait
	// for the splash frame before disk migration and the model load, so those
	// stay off the first paint. The environment check waits for
	// noteStartupConfigReady, which lands after LoadConfig below.
	var clickSplashYield time.Duration
	if a.splashPaintsDuringStartup.Load() {
		paintWaitStart := time.Now()
		waitForFirstPaintOrTimeoutStop(startupSplashYieldLimit, a.startupYieldStopped)
		clickSplashYield = time.Since(paintWaitStart)
		logStartupPhase("first-paint yield", paintWaitStart, startupBegin)
		if a.skipStartupHeavyInit() {
			return
		}
	}
	// The first sample walks every process. A click launch does that after
	// the splash frame, once the WebView processes exist.
	startPerfSampler()
	a.logStoragePaths("startup.begin", nil)
	// Ambient date is rendered locally by the hardware; GUI owns live weather
	// resolution and publishes compact snapshots through the authenticated Hub.
	a.startDeviceAmbientWeather(ctx)
	// USB companion display: auto-detects a buddy board and mirrors the task
	// census the sidebar shows. Disabled state is persisted in data/buddy.json.
	a.startBuddyService()
	// Migrate legacy ~/.cceasy data to ~/.maclaw/data on first launch.
	// MaclawBaseDir already applied the configured data_dir on its first
	// call (initLogFile). A full LoadConfig here would scan pet packs and
	// can write into that directory before the move below finishes.
	a.MigrateDataDir()
	// One-time enable shared agent loop for pre-default installs.
	a.migrateSharedAgentLoopOnce()
	// One-time turn on skill self-evolution for pre-default installs.
	a.migrateSkillEvolutionDefaultOnce()
	// One-time repair vector search for installs overwritten by a bulk zero write.
	a.migrateVectorSearchDefaultOnce()
	// One-time drop of negative vision probes recorded while request building
	// still stripped image blocks.
	a.migrateVisionProbeImagesOnce()
	// Initialize independent credential store (OAuth tokens separated from config.json).
	a.credentialStore = oauth.NewFileCredentialStore(oauth.DefaultCredentialStorePath())
	// Migrate data to custom data_dir if configured and not yet migrated.
	a.migrateToCustomDataDir()
	// A reading-group invitation has to reach this person even when the
	// assistant panel is closed, and keep asking until they decide. The watcher
	// polls the pending list and raises the system notification. It starts after
	// the data-directory migration so the first poll reads the final config.
	a.startCompanionGroupInviteWatch()
	// Resume folder watches after the data directory is final.
	go func() {
		if err := a.ensureKnowledgeFolderWatch(); err != nil {
			log.Printf("[knowledge-watch] start failed: %v", err)
		}
	}()
	// The knowledge cloud sync reconciles once at startup so a library
	// changed while the app was closed reaches the bots' cloud library, then
	// goes quiet until a local write wakes it.
	a.triggerKnowledgeCloudSync()
	// Platform specific initialization
	a.platformStartup()
	a.startConfigWatcher()
	// Reconciliation loop for receipt-bound dynamic Skill/MCP effects. It runs
	// with an empty source set until a trusted channel/provider integration
	// registers a binding-specific receipt source.
	a.startSemanticEffectReceiptWorker(ctx)
	log.Printf("[startup] platform+config_watcher done in %v", time.Since(startupBegin))
	// Click launch reaches this only after the splash frame. Main prewarms the
	// same dictionary for the GUI path before the window comes up, so this call
	// is a no-op there; it still matters for the paths that reach startup
	// without Main (tests, a promoted companion). LoadDict takes seconds.
	bm25.PrewarmDict()
	// Initialize CodeBuddy config in project directory
	if config, err := a.LoadConfig(); err == nil {
		// First launch of the local day empties logs and trajectories.
		// Run that before today's startup lines and workdir_ready.txt:
		// both are written into the logs directory the clear removes.
		if a.maybeClearDiagnosticsForNewDay(time.Now()) {
			config.LogDetailEnabled = true
			config.LLMTrajectoryLogging = true
			// This value was loaded before the reset. An open session's
			// restore point was moved to on in that reset; leaving the old
			// off values here would put them back on the next full save.
			if config.BugReportEnabled {
				config.BugReportPreviousLogDetail = true
				config.BugReportPreviousTrajectory = true
			}
			// The clear removed the [startup] begin line written above.
			// Today's log still needs that boot marker, and the splash yield
			// that ran before the clear.
			log.Printf("[startup] begin err=none daily_diagnostics_reset=1 elapsed=%v", time.Since(startupBegin))
			if clickSplashYield > 0 {
				log.Printf("[startup] first-paint yield err=none waited=%v elapsed=%v", clickSplashYield.Round(time.Millisecond), time.Since(startupBegin).Round(time.Millisecond))
			}
		}
		if shouldCollectMemoryDiagnostics() {
			logMemoryDiagnosticsSnapshot("startup-config-loaded")
		}
		// Apply user-configured working directory (or keep default).
		corelib.SetWorkspaceDir(config.WorkingDirectory)
		effectiveWD := corelib.EffectiveWorkspaceDir()
		skillTemp := filepath.Join(effectiveWD, ".maclaw-tmp")
		if err := os.MkdirAll(skillTemp, 0o755); err != nil {
			log.Printf("[startup] warn: create skill_temp failed path=%q err=%v", skillTemp, err)
		}
		// Always-important markers (err= keyword forces log filter pass) + sidecar file.
		// Keep this line ASCII-only so Windows log encoding cannot drop it.
		log.Printf("[startup] workdir ready err=none download_file=builtin effective_wd_set=%t skill_temp_set=%t elapsed=%v",
			strings.TrimSpace(effectiveWD) != "", strings.TrimSpace(skillTemp) != "", time.Since(startupBegin))
		writeWorkdirReadySidecar(config.WorkingDirectory, effectiveWD, skillTemp)
		a.logStoragePaths("startup.config_loaded", &config)
		a.applyConfiguredProxies(config)
		// a.syncToCodeBuddySettings(config, ")
		a.applyConfigLanguageIfUnchanged(config.Language, languageSeq)
		// The environment check reads the data directory. Release it now,
		// after migration and LoadConfig, so it overlaps the model load.
		a.noteStartupConfigReady()

		// A click launch already yielded before migration. Callers that show
		// the window only after startup returns still wait here, on the short
		// bound: nothing can paint during that wait.
		if !a.splashPaintsDuringStartup.Load() {
			paintWaitStart := time.Now()
			waitForFirstPaintOrTimeoutStop(1500*time.Millisecond, a.startupYieldStopped)
			logStartupPhase("first-paint yield", paintWaitStart, startupBegin)
		}
		if a.skipStartupHeavyInit() {
			return
		}
		// The splash and the data directory are ready. A second click can
		// focus the window now; waiting for the embedding load made that
		// click look ignored.
		a.releaseSecondInstanceAfterSplash()
		// Draining the second-instance queue can create the companion window.
		// A quit that lands in that wait must not start the embedding load.
		if a.skipStartupHeavyInit() {
			return
		}
		a.ensureRepoMaintWorker()
		prewarmWindowsCodingToolchain()

		// Open saved IM channels after the first frame, in parallel with the
		// embedding load below. Hub registration does not gate this; auth only
		// refreshes claims once the sockets are up.
		go a.syncIMGatewaysFromConfig()

		// Synchronous embedding engine initialization: ensure the intent classifier
		// has Layer 2 (embedding) ready BEFORE the UI becomes interactive.
		// This prevents the cold-start window where BM25 noise can trigger wrong
		// workflows because the semantic veto layer isn't available yet.
		// Only blocks when the model file exists on disk (~1.5s load time).
		// If the file is missing (needs download), skip and let async path handle it.
		embedStart := time.Now()
		a.ensureEmbeddingEngineSync(config.VectorSearchEnabled)
		logStartupPhase("ensure-embedding-engine", embedStart, startupBegin)

		if config.RemoteMachineID != "" && config.RemoteMachineToken != "" && config.RemoteHubURL != "" {
			// Synchronous: prepare Hub client infrastructure (fast, no network I/O).
			hubPrepStart := time.Now()
			a.prepareHubClientSync()
			log.Printf("[startup] prepareHubClientSync done in %v (since startup begin: %v)", time.Since(hubPrepStart), time.Since(startupBegin))
			// Mark AI assistant ready BEFORE Hub connection -user can interact immediately.
			a.markAIAssistantReady()
			a.emitEvent("ai-assistant-init-progress", "ready")
			// Background: Hub WebSocket connect + auth + sendHello (network I/O).
			go a.asyncHubConnect()
			go a.scheduleVirtualRepositorySync()
			// Enterprise digital assets: one-way Hub→local sync (staggered).
			if strings.TrimSpace(config.RemoteViewerToken) != "" {
				go a.StartEnterpriseDigitalAssetSync()
			}
		} else if config.RemoteEmail != "" && config.RemoteHubURL != "" {
			// No full credentials yet -mark ready immediately, auto-register in background.
			hubPrepStart := time.Now()
			a.prepareHubClientSync()
			log.Printf("[startup] prepareHubClientSync (local/degraded) done in %v (since startup begin: %v)", time.Since(hubPrepStart), time.Since(startupBegin))
			a.markAIAssistantReady()
			a.emitEvent("ai-assistant-init-progress", "degraded")
			go a.autoRegisterOnStartup(config)
		} else {
			// No Hub credentials at all -mark ready immediately without attempting connection.
			// Frontend shows "degraded" (Hub offline) state, user can register from settings.
			hubPrepStart := time.Now()
			a.prepareHubClientSync()
			log.Printf("[startup] prepareHubClientSync (local/degraded) done in %v (since startup begin: %v)", time.Since(hubPrepStart), time.Since(startupBegin))
			a.markAIAssistantReady()
			a.emitEvent("ai-assistant-init-progress", "degraded")
		}
		// Bring registered desktop-environment computers back online now.
		// The service is otherwise created lazily on the first tools-page call,
		// which left the Hub edge tunnel down after a restart.
		a.startDesktopEnv()
		// Unified desktop OAuth/SSO keep-alive loop: proactively renews
		// expiring tokens for all logged-in OAuth providers so idle grants
		// do not lapse into requiring a manual re-login.
		a.startOAuthTokenKeepAlive()
		// Desktop-side Kimi Code refresh-and-deliver loop: the desktop owns the
		// rotating login and pushes fresh pairs to cloud instances. It stays
		// idle (no Hub I/O) until a Kimi Code login and a matching cloud
		// instance both exist.
		a.startCloudKimiTokenSync()
		// MiniMax Code refresh stays on this desktop. The loop pushes only
		// the access token; the single-use refresh token never leaves.
		a.startCloudMiniMaxTokenSync()
		// MBot model OAuth grants: the remote bot refreshes its own copy near
		// expiry. This loop only re-saves the bot model settings when a grant
		// here actually rotated, so the new refresh token reaches the srv.
		a.startDesktopBotOAuthTokenSync()
		a.refreshPowerOptimizationStateFromConfig(config)
		a.refreshWorkstationMode(config)
		a.maybeStartSystemCleanup()
		a.maybePruneToolResultsOnStartup()
		// Auto-start local MCP servers that are enabled for app launch.
		a.autoStartLocalMCPServers(config.LocalMCPServers)
		// Reconcile reviewed contracts, then observe every configured remote
		// MCP server. Planning only reads that snapshot.
		a.reconcileReviewedDynamicContracts()
		go a.reconcileMCPRuntimeOnStartup(ctx)

		// Ensure local AI models are ready for features the user has not
		// explicitly disabled. Missing assets are downloaded and then enabled.
		go a.ensureConfiguredAIModels()
		// TinyTeX scheme-small is enabled by default. Missing installs are
		// downloaded from the official TinyTeX release and verified in the background.
		go a.ensureLatexTinyTeX()
		// Computer Use: pre-start UIA sidecar / seed csharp exe in background.
		go a.backgroundWarmupComputerUse()

		// Keep the AI assistant in a lightweight "connecting" state until the
		// user actually opens or uses it; avoid pre-warming the full interaction
		// stack during startup because it eagerly loads memory-heavy services.
		// Mode B: loopback ACP host so VS Code can use GUI AI assistant as programming agent.
		go func() {
			// Defer slightly so hub/IM handler warmup can begin first.
			time.Sleep(2 * time.Second)
			a.ensureACPHost()
			a.ensureMCPHost()
		}()
		// CodeGen SSO token validation on startup (qianxin brand only).
		// Claude/QAgent Code now uses CodeGen's remote Anthropic-compatible
		// base URL directly; the legacy local adapter remains disabled.
		go func() {
			if err := a.ensureCodeGenToken(); err != nil {
				log.Printf("[CodeGen] startup token check failed: %v", err)
			} else if err := a.ensureCodeGenConfiguredModelAvailable(); err != nil {
				log.Printf("[CodeGen] startup model availability check failed: %v", err)
			}
		}()
		// Migrate OAuth credentials from config.json to independent credential store.
		go a.migrateOAuthCredentialsOnStartup(config)
		go func() {
			time.Sleep(90 * time.Second)
			a.recoverSkillUploadQueueAfterStartup()
		}()
		if config.PetEnabled {
			go func(cfg corelib.AppConfig) {
				if fa := a.ensureFloatingAssistant(); fa != nil {
					fa.RefreshAppearance(cfg)
				}
			}(config)
		}

		// Legacy workflow engine init disabled — V2 is sole engine.
		// go a.initWorkflowEngine()
		// Initialize V2 workflow engine (clean state machine).
		a.workflowV2 = a.initWorkflowV2()
		// Initialize steering store (declarative rule injection from ~/.maclaw/steering/).
		go a.initSteeringStore()
		// Initialize TTS manager if assets are already present.
		go a.initTTSManager()
		a.startSkillArtifactRegistryMaintenance(ctx)

		// Initialize project tab session persistence and clean up stale sessions (>30 days).
		persist := NewProjectTabSessionPersistForBaseDir(a.getMaclawBaseDir())
		a.projectTabSessionPersistMu.Lock()
		a.projectTabSessionPersist = persist
		a.projectTabSessionPersistMu.Unlock()
		go func() {
			removed, err := persist.CleanupStale(30 * 24 * time.Hour)
			if err != nil {
				log.Printf("[startup] project tab session cleanup error: %v", err)
			} else if removed > 0 {
				log.Printf("[startup] project tab session cleanup: removed %d stale sessions", removed)
			}
		}()

		// Create shared intent classifiers synchronously. Until semantic classifiers are ready,
		// they return conservative unknown/ambiguous results instead of local keyword decisions.
		classifierStart := time.Now()
		a.initEarlyClassifier()
		log.Printf("[startup] initEarlyClassifier done in %v", time.Since(classifierStart))

		// Background warmup: open the memory store off the startup critical path
		// so the first ListTasks doesn't pay the cold-start open/migration cost.
		go a.ensureMemoryStore()

		// Reader notes on this account's shared documents are answered by its
		// own companion agent, and the answers go back out as notes everyone
		// can read. Start it after the Hub client is prepared so the first
		// pending note has a handler to run in.
		a.startFileCompanionShareDiscussionWatch()
		a.startGoModuleSupervisor(&config)
		log.Printf("[startup] complete in %v", time.Since(startupBegin))
		perfMarkStartupDone()
		return
	}
	a.noteStartupConfigReady()
	if a.skipStartupHeavyInit() {
		return
	}
	a.releaseSecondInstanceAfterSplash()
	if a.skipStartupHeavyInit() {
		return
	}
	a.ensureRepoMaintWorker()
	prewarmWindowsCodingToolchain()
	a.setPowerOptimizationEnabled(false)
	// Background warmup: same memory-store prewarm for the no-config path.
	go a.ensureMemoryStore()
	a.startFileCompanionShareDiscussionWatch()
	a.startGoModuleSupervisor(nil)
	log.Printf("[startup] complete (no config) in %v", time.Since(startupBegin))
	perfMarkStartupDone()
}

// domReady is called after the frontend Dom has been loaded.
// OnDomReady stays this method. The Darwin document latch returns before the
// environment check; commitDarwinMainWindow replays finishDomReady once.
func (a *App) domReady(ctx context.Context) {
	if a.darwinDocumentLatchOpen() {
		a.frontendDOMReady.Store(true)
		a.deferDarwinDomReady()
		bootLog("wails OnDomReady deferred by darwin file latch")
		return
	}
	a.finishDomReady(ctx)
}

// startProfileRuntimeSteps 是「HTML 到位之后」要起的那三样的实现。
//
// 它是**测试口子**：把三样换掉，就能钉住「两条就绪路都起它们」，
// 而不必在测试里真的起后台东西。
var startProfileRuntimeSteps = func(a *App) {
	a.startProfileShadowLog()
	a.startBubaoWatch()
	a.startBubaoProfileBriefing()
}

// startProfileRuntime 起「HTML 到位之后」的那三样后台东西：
//
//   - shadow 对照记录的落盘钩子（切 on 的核对面要跨会话留存）；
//   - 布宝的 watcher（它盯着布宝自己排的活）；
//   - 布宝开机画像卡（读项目索引，在后台做，不卡窗口）。
//
// 它们原来只挂在 `finishDomReady` 一条路上，而**那条路有一个提前返回**：
// index.html 的 boot ping 还没到就 return（about:blank 先完成导航）。
// 真正进 index.html 那次导航会再来一遍 —— **前提是 ping 那时已经到**。
// ping 迟到、或者干脆没到（AGENTS.md 记着「有些启动它就没到」），这条路上
// 就再没有第二次机会：那三样**一次都没起过**，而症状是静默的：
//
//   - shadow 对照记录永远不落盘 → 切 on 的核对面（§17.1 / §19.43 步骤 2）
//     永远是空的，读起来像「shadow 一次都没跑过」；
//   - 布宝开机画像卡不生成；
//   - 布宝的 watcher 不启动。
//
// `markFrontendHTMLReady` 是那条备份路（boot ping 或绑定上报 html-ready）：
// 它补的是环境检查与更新检查，**不补这三样**。现在两处都调这一处 ——
// 三样各自都有自己的一次性保护（briefing 是包级 sync.Once，watch 自带
// running 判断，shadow 落盘只是重挂一次 sink），起两遍也不出事。
func (a *App) startProfileRuntime() {
	if a == nil {
		return
	}
	startProfileRuntimeSteps(a)
	// 任务级画像的回收（§19.120）：任务删了、进程崩了，画像可能还躺着 ——
	// 启动时扫一遍，任务目录已经不在的那些汇总进主档案然后删掉。
	//
	// **只跑一次**：两处启动路径都会调这里。
	runRetireTaskUserModelSweepOnce(func() { a.sweepRetiredTaskUserModels() })
}

func (a *App) finishDomReady(ctx context.Context) {
	a.frontendDOMReady.Store(true)
	perfMarkDOMReady()
	go a.startTeamInbox()
	go a.startLocalRelay()
	bootLog("wails OnDomReady htmlReady=%v (about:blank also fires this)", a.frontendHTMLReady.Load())
	log.Printf("[domReady] err=none wails navigation completed htmlReady=%v warmup_done=%v", a.frontendHTMLReady.Load(), a.warmupDone.Load())
	if !a.frontendHTMLReady.Load() {
		// about:blank completes navigation before index.html is requested.
		//
		// 这里提前返回，整段启动动作（环境检查、更新检查、布宝 watcher、
		// 开机画像卡、shadow 落盘钩子）就都没起。真正进 index.html 那次
		// 导航会再来一遍 —— **前提是 boot ping 那时已经到**。ping 迟到、
		// 或者干脆没到（AGENTS.md 记着「有些启动它就没到」），这条路上就
		// 再没有第二次机会：那三样一次都没起过，症状是静默的（详见
		// `startProfileRuntime`）。所以它们由 HTML 到位那条路补上。
		return
	}
	if !a.domReadyFinished.CompareAndSwap(false, true) {
		return
	}
	hideNativeEnvCheckSplash()
	// Trigger environment check on startup
	// IsInitMode and PauseEnvCheck logic is handled inside CheckEnvironment
	a.startStartupEnvironmentCheck()
	// Always arm the loop: each attempt re-reads check_update_on_startup so
	// enabling/disabling mid-session takes effect without a restart.
	a.startBackgroundUpdateChecks()
	// 布宝的 watcher、开机画像卡、shadow 对照记录的落盘钩子。
	// **两处都调**（DOM 就绪与 HTML 到位）：它们原来只挂在这一条路上，
	// 而这条路上有个提前返回。
	a.startProfileRuntime()
	// Startup may begin maximised (low-res policy). Clamp after first paint so
	// Win10 frameless windows do not sit under the taskbar.
	a.scheduleClampMaximizedWindowToWorkArea(120 * time.Millisecond)
	if handoff := a.peekPendingReferralHandoff(); handoff.Handoff != "" {
		a.emitEvent("referral-handoff", handoff)
	}
	if gift := a.peekPendingCreditGift(); gift.Code != "" {
		a.emitEvent(EventTokenBankCredit, gift)
	}
	a.applyPendingCloudWorkspaceShare()
}

func (a *App) startStartupEnvironmentCheck() {
	if a == nil {
		return
	}
	started := false
	a.startupEnvironmentCheckOnce.Do(func() {
		started = true
		// The boot ping runs on the HTTP handler. Waiting here would hold
		// that handler across migration. The body waits for the final data
		// directory, then starts the check.
		go func() {
			if !a.waitStartupConfigReady() {
				bootLog("startup environment check skipped; config not ready or startup superseded")
				return
			}
			a.CheckEnvironment(false)
		}()
	})
	if !started {
		bootLog("startup environment check already triggered; skipping duplicate")
	}
}

// noteStartupConfigReady lets the environment check read the final data
// directory. Repeated calls are safe.
func (a *App) noteStartupConfigReady() {
	if a == nil {
		return
	}
	a.startupConfigReady.Store(true)
}

// startupConfigReadyLimit bounds the environment-check wait. The check starts
// when the splash document pings, during the paint yield. Migration and
// LoadConfig run after that yield. The bound covers both. Past it the check
// is skipped: running it mid-migration reads the wrong data directory.
var startupConfigReadyLimit = startupSplashYieldLimit + 60*time.Second

// waitStartupConfigReady blocks the environment check until migration and
// LoadConfig have finished. A launch that does not paint during startup
// returns immediately: its window is shown only after startup returns, so
// the check cannot overlap the data-directory move. False means the check
// must not start.
func (a *App) waitStartupConfigReady() bool {
	if a == nil {
		return false
	}
	if !a.splashPaintsDuringStartup.Load() {
		return true
	}
	deadline := time.Now().Add(startupConfigReadyLimit)
	for {
		if a.startupSuperseded.Load() {
			return false
		}
		if a.startupConfigReady.Load() {
			return !a.startupSuperseded.Load()
		}
		if !time.Now().Before(deadline) {
			break
		}
		pause := 20 * time.Millisecond
		if remain := time.Until(deadline); remain < pause {
			pause = remain
		}
		if pause <= 0 {
			break
		}
		time.Sleep(pause)
	}
	if a.startupSuperseded.Load() || !a.startupConfigReady.Load() {
		bootLog("startup environment check: config not ready within %s", startupConfigReadyLimit)
		return false
	}
	return true
}

func (a *App) startupYieldStopped() bool {
	return a != nil && a.startupSuperseded.Load()
}

// releaseSecondInstanceAfterSplash lets a second click through once the
// splash is up and the data directory is final. The startup goroutine is
// what drains the queue, so this stays off until revealMainWindow can focus
// the existing window without waiting for this same goroutine.
func (a *App) releaseSecondInstanceAfterSplash() {
	if a == nil || !a.splashPaintsDuringStartup.Load() || a.startupSuperseded.Load() {
		return
	}
	a.markSecondInstanceReady()
}

// skipStartupHeavyInit stops the embedding load after the user has closed
// the window. The in-flight model load is left to finish; starting another
// one after quit is what this skips.
func (a *App) skipStartupHeavyInit() bool {
	if a == nil || !a.startupSuperseded.Load() {
		return false
	}
	log.Printf("[startup] heavy init skipped err=none superseded=1")
	perfMarkStartupDone()
	return true
}

func (a *App) markFrontendHTMLReady() {
	if a == nil || !a.frontendHTMLReady.CompareAndSwap(false, true) {
		return
	}
	perfMarkHTMLReady()
	if a.darwinDocumentLatchOpen() {
		bootLog("index.html boot-ping deferred by darwin file latch")
		return
	}
	bootLog("index.html boot-ping; hiding overlay and starting env check")
	hideNativeEnvCheckSplash()
	a.startStartupEnvironmentCheck()
	a.startBackgroundUpdateChecks()
	// DOM 就绪那条路可能因为 ping 没到而整段没跑（`finishDomReady` 的
	// 提前返回）：那三样由这条备份路补上。
	a.startProfileRuntime()
	a.scheduleClampMaximizedWindowToWorkArea(120 * time.Millisecond)
	a.watchEnvCheckPromote()
	a.startCloudWorkspaceTaskSync(a.ctx)
}

func (a *App) markFrontendReactReady() {
	if a == nil || !a.frontendReactReady.CompareAndSwap(false, true) {
		return
	}
	perfMarkReactReady()
	// A real frontend loaded, so the stuck-startup relaunch cooldown ends: a
	// later unrelated stall gets a fresh relaunch budget.
	clearWebviewStartupRestartMarker(defaultWebviewUserDataPath())
	bootLog("react main.tsx loaded; envCheckDone=%v", a.frontendEnvCheckDone.Load())
	if a.frontendEnvCheckDone.Load() {
		bootLog("replaying env-check-done after late React load")
		a.emitEvent("env-check-done")
	}
	a.flushHubVersionToast()
	a.replayPendingForegroundRounds()
	a.scheduleStartupAutoResume()
	go a.applyPendingCloudWorkspaceShare()
	// Skydive work-card window is prewarmed on demand when the user opens the
	// Skydive panel (SkydivePrewarmWorkWindow) rather than unconditionally
	// spawning a second hidden WebView2 controller at startup.
}

type ReferralHandoffLaunch struct {
	Handoff string `json:"handoff"`
	HubURL  string `json:"hub_url"`
}

func (a *App) setPendingReferralHandoff(handoff ReferralHandoffLaunch) {
	if a == nil || strings.TrimSpace(handoff.Handoff) == "" || strings.TrimSpace(handoff.HubURL) == "" {
		return
	}
	a.referralHandoffMu.Lock()
	a.pendingReferralHandoff = ReferralHandoffLaunch{Handoff: strings.TrimSpace(handoff.Handoff), HubURL: strings.TrimRight(strings.TrimSpace(handoff.HubURL), "/")}
	ready := a.ctx != nil && a.hasWailsEventsContext()
	a.referralHandoffMu.Unlock()
	if ready {
		a.emitEvent("referral-handoff", handoff)
	}
}

func (a *App) takePendingReferralHandoff() ReferralHandoffLaunch {
	if a == nil {
		return ReferralHandoffLaunch{}
	}
	a.referralHandoffMu.Lock()
	defer a.referralHandoffMu.Unlock()
	handoff := a.pendingReferralHandoff
	a.pendingReferralHandoff = ReferralHandoffLaunch{}
	return handoff
}

func (a *App) peekPendingReferralHandoff() ReferralHandoffLaunch {
	if a == nil {
		return ReferralHandoffLaunch{}
	}
	a.referralHandoffMu.Lock()
	defer a.referralHandoffMu.Unlock()
	return a.pendingReferralHandoff
}

// ConsumeReferralHandoff lets the frontend recover a deep link that arrived
// before React installed its Wails event listener. It clears the in-memory
// value on read and deliberately never persists the bearer handoff token.
func (a *App) ConsumeReferralHandoff() ReferralHandoffLaunch {
	return a.takePendingReferralHandoff()
}

// GetUIZoomFactor returns the saved UI zoom factor.
// 0 means Auto (frontend applies a DPI/resolution-based recommendation).
// Manual values are in [0.5, 2.0].
func (a *App) GetUIZoomFactor() float64 {
	cfg, err := a.LoadConfig()
	if err != nil {
		return 0
	}
	if cfg.UIZoomFactor < 0 {
		return 0
	}
	if cfg.UIZoomFactor > 0 && cfg.UIZoomFactor < 0.5 {
		return 0.5
	}
	if cfg.UIZoomFactor > 2.0 {
		return 2.0
	}
	return cfg.UIZoomFactor
}

// SetUIZoomFactor persists the UI zoom factor.
// Pass 0 for Auto (DPI-adaptive). Manual range is [0.5, 2.0].
func (a *App) SetUIZoomFactor(factor float64) error {
	if factor < 0 {
		factor = 0
	}
	if factor > 0 && factor < 0.5 {
		factor = 0.5
	}
	if factor > 2.0 {
		factor = 2.0
	}
	_, err := a.PatchConfigFields(map[string]interface{}{"ui_zoom_factor": factor})
	return err
}

// GetChatFontSize returns the saved chat font size in pixels.
// Missing, zero, and values below 12 are the default 14. Values above 24 clamp to 24.
// A LoadConfig error is returned as an error. Startup and config-changed apply a
// resolved number, so a failed read must not look like the stored default.
func (a *App) GetChatFontSize() (int, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return 0, err
	}
	if cfg.ChatFontSize <= 0 || cfg.ChatFontSize < 12 {
		return 14, nil
	}
	if cfg.ChatFontSize > 24 {
		return 24, nil
	}
	return cfg.ChatFontSize, nil
}

// SetChatFontSize persists the chat font size (clamped to 12-24).
func (a *App) SetChatFontSize(size int) error {
	if size < 12 {
		size = 12
	}
	if size > 24 {
		size = 24
	}
	_, err := a.PatchConfigFields(map[string]interface{}{"chat_font_size": size})
	return err
}

// Conversation-assistant faces. Keep in sync with CONVERSATION_FONT_OPTIONS.
var chatFontFamilyIDs = map[string]struct{}{
	"system":        {},
	"maple-mono":    {},
	"dengxian":      {},
	"sarasa-gothic": {},
	"lxgw-wenkai":   {},
}

// Programming-assistant faces. Keep in sync with CODING_FONT_OPTIONS.
var codingFontFamilyIDs = map[string]struct{}{
	"system":         {},
	"maple-mono":     {},
	"jetbrains-mono": {},
	"cascadia-code":  {},
	"fira-code":      {},
	"sarasa-mono":    {},
}

func normalizeFontFamilyID(id string, allowed map[string]struct{}) string {
	id = strings.TrimSpace(id)
	if _, ok := allowed[id]; ok {
		return id
	}
	return "system"
}

// GetChatFontFamily returns the conversation-assistant font id.
// Unknown and empty ids normalize to "system". A LoadConfig error is returned
// as an error so a failed read is not applied as the system face.
func (a *App) GetChatFontFamily() (string, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return "", err
	}
	return normalizeFontFamilyID(cfg.ChatFontFamily, chatFontFamilyIDs), nil
}

// SetChatFontFamily persists a conversation-assistant font id.
// Unknown ids, including programming-only faces, are stored as system.
func (a *App) SetChatFontFamily(id string) error {
	id = normalizeFontFamilyID(id, chatFontFamilyIDs)
	_, err := a.PatchConfigFields(map[string]interface{}{"chat_font_family": id})
	return err
}

// GetCodingFontFamily returns the programming-assistant font id.
// Unknown and empty ids normalize to "system". A LoadConfig error is returned
// as an error so a failed read is not applied as the system face.
func (a *App) GetCodingFontFamily() (string, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return "", err
	}
	return normalizeFontFamilyID(cfg.CodingFontFamily, codingFontFamilyIDs), nil
}

// SetCodingFontFamily persists a programming-assistant font id.
// Unknown ids, including conversation-only faces, are stored as system.
func (a *App) SetCodingFontFamily(id string) error {
	id = normalizeFontFamilyID(id, codingFontFamilyIDs)
	_, err := a.PatchConfigFields(map[string]interface{}{"coding_font_family": id})
	return err
}

func chatBubblesEnabled(cfg corelib.AppConfig) bool {
	if cfg.ChatBubblesEnabled == nil {
		return true
	}
	return *cfg.ChatBubblesEnabled
}

// GetChatBubblesEnabled reports whether assistant conversations draw message
// bubbles. A missing value stays on. A failed load is an error: callers must
// not treat that failure as the stored default, or a switch already taken
// from a config payload flips back on.
func (a *App) GetChatBubblesEnabled() (bool, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return false, err
	}
	return chatBubblesEnabled(cfg), nil
}

// SetChatBubblesEnabled persists the assistant conversation bubble frame.
func (a *App) SetChatBubblesEnabled(enabled bool) error {
	_, err := a.PatchConfigFields(map[string]interface{}{"chat_bubbles_enabled": enabled})
	return err
}

func previewAutoOpenEnabled(cfg corelib.AppConfig) bool {
	if cfg.PreviewAutoOpen == nil {
		return true
	}
	return *cfg.PreviewAutoOpen
}

// GetPreviewAutoOpen reports whether a task's file changes pop the preview
// pane open. A missing value stays on. A failed load is an error: callers must
// not treat that failure as the stored default, or a switch already taken
// from a config payload flips back on.
func (a *App) GetPreviewAutoOpen() (bool, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return false, err
	}
	return previewAutoOpenEnabled(cfg), nil
}

// SetPreviewAutoOpen persists the preview-pane auto-open switch.
func (a *App) SetPreviewAutoOpen(enabled bool) error {
	_, err := a.PatchConfigFields(map[string]interface{}{"preview_auto_open": enabled})
	return err
}

func bootIntroSoundEnabled(cfg corelib.AppConfig) bool {
	if cfg.BootIntroSoundEnabled == nil {
		return true
	}
	return *cfg.BootIntroSoundEnabled
}

// GetBootIntroSoundEnabled reports whether the startup brand clip plays with
// its sound. A missing value stays on. A failed load is an error: callers must
// not treat that failure as the stored default, or a switch already taken
// from a config payload flips back on.
func (a *App) GetBootIntroSoundEnabled() (bool, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return false, err
	}
	return bootIntroSoundEnabled(cfg), nil
}

// SetBootIntroSoundEnabled persists the startup brand clip sound switch.
func (a *App) SetBootIntroSoundEnabled(enabled bool) error {
	_, err := a.PatchConfigFields(map[string]interface{}{"boot_intro_sound_enabled": enabled})
	return err
}

// prepareProcessExit runs before the quit deadline.
func (a *App) prepareProcessExit() {
	// Before the flush budget. Tray, --quit, and restart never call the pet
	// menu, and the patrol origin lives only on the native window until
	// something copies it. The pet-menu quit already did that and destroyed
	// the window, so this second call does not write again.
	a.persistLivePetOriginForExit()
	a.sealDesktopPetClick()
	a.flushPetRearingForExit()
	closeCompanionReaderStateDB()
	closeDesktopBotLocalStoreDB()
	closeDesktopBotLooksDB()
	closeDesktopBotOrderDB()
	closeMaclawAppsPanelStateDB()
	closeBrowserExtensionDB()
	closeToolVersionDB()
	closeAllCommitApprovalStores()
	a.persistSessionsForShutdown()
}

// persistSessionsForShutdown writes the resume slot and the debounced
// conversation / coding-workbench state before slower shutdown work. Quit
// force-kills the process a few seconds later, so this has to be first.
func (a *App) persistSessionsForShutdown() {
	started := time.Now()
	a.conversationMemoryMu.Lock()
	conversationMemory := a.aiConversationMemory
	a.aiConversationMemory = nil
	a.conversationMemoryMu.Unlock()
	if conversationMemory != nil {
		// Persist unfinished-task slots for sessions with active agent loops
		// BEFORE the flush below, so a graceful exit leaves a resume entry
		// point (previously only crashes/max-rounds produced one).
		if a.imHandler != nil {
			a.imHandler.snapshotInterruptedSessionsForShutdown()
			a.imHandler.waitForInterruptedSessionsForShutdown()
		}
		// Force-flush dirty state to disk BEFORE stopping the persist loop.
		// Without an explicit flush, the 150ms debounce timer in persistLoop
		// may not have fired yet, losing the latest conversation history and
		// unfinished task slots.
		if err := conversationMemory.FlushNow(); err != nil {
			log.Printf("[shutdown] conversation memory flush failed: %v", err)
		}
		conversationMemory.Stop()
	}
	// Pure-coding sticky (.coding_workbench.json): step-status updates use a
	// debounced disk write; flush all pending + in-memory sessions now.
	// Use existing hubClient only — do not ensure/create infrastructure at exit.
	if hub := a.hubClient(); hub != nil && hub.imHandler != nil {
		hub.imHandler.FlushAllStickyCodingWorkbenchMemory()
	} else {
		flushAllStickyCodingDebouncedPersist()
	}
	log.Printf("[exit-lifecycle] session state flushed in %s", time.Since(started).Round(time.Millisecond))
}

func (a *App) shutdown(ctx context.Context) {
	// The click-launch startup body runs beside the window. Closing during
	// that body must release the splash yield and the environment-check wait,
	// and must keep the embedding load from starting.
	a.startupSuperseded.Store(true)
	perfStopDiagnostics()
	a.noteStartupConfigReady()
	// Wails can reach OnShutdown without requestAppQuit (the main window's
	// own close). The pet window is still alive here. requestAppQuit already
	// wrote this in prepareProcessExit; a second call writes only if she
	// moved again while shutdown was starting.
	a.persistLivePetOriginForExit()
	a.stopFileCompanionConfigWatcher()
	if handler := a.fileCompanionHandler(); handler != nil && handler.memory != nil {
		_ = handler.memory.FlushNow()
		handler.memory.Stop()
	}
	a.stopLocalRelay()
	a.stopMCPHost()
	// The desktop lease belongs to this process. Handing it back on the
	// way out lets the next provider take the computer without waiting
	// for the stale heartbeat to time out.
	skydiveDisarmFromControl()
	releaseComputerUseLease()
	// Persist resume state before the slower teardown. Tray quit force-kills
	// the process a few seconds after shutdown starts, and the serial-port
	// and network steps below can use that whole window.
	a.persistSessionsForShutdown()
	// The COM port closes with the process. Waiting the full restart budget
	// here kept the tray icon up for most of the quit deadline.
	a.stopBuddyServiceWithin(200 * time.Millisecond)
	// Closing the window stops this surface's wait. It does not cancel the
	// server run. The person saying stop is what posts cancel.
	abandonDesktopSurface()
	a.stopCompanionGroupInviteWatch()
	a.stopFileCompanionNotificationWatch()
	a.stopBubaoWatch()
	a.stopFileCompanionShareDiscussionWatch()
	closeKnowledgeEmbeddingRefresh()
	a.stopKnowledgeFolderWatch()
	a.releaseAllCloudWorkspaces()
	if a.screenDimCancel != nil {
		a.screenDimCancel()
	}
	// loadSkills may have queued a status-overlay write after classifying an
	// imported Markdown workflow. Drain it before other shutdown work (and
	// before temporary application data can be removed).
	if a.skillExecutor != nil {
		a.skillExecutor.waitForStatusOverlayPersistenceWithin(200 * time.Millisecond)
	}
	// System cleanup runs on its own timer. Exit is too short: tray quit kills
	// the process before a scan can finish.
	// Clean up workstation mode (restore lock screen policy, etc.)
	a.setWorkstationMode(false, 0)
	if a.localMCPManager != nil {
		a.localMCPManager.StopAll()
	}
	if a.remoteSessions != nil {
		a.remoteSessions.SaveActiveCheckpointsForShutdown()
	}
	a.confirmationStoreMu.Lock()
	confirmationStore := a.aiConfirmationStore
	a.aiConfirmationStore = nil
	a.confirmationStoreMu.Unlock()
	if confirmationStore != nil {
		confirmationStore.stop()
	}
	a.saveAndCloseUserModel("shutdown")
	if a.memoryMaintenance != nil {
		a.memoryMaintenance.Stop()
	} else {
		a.stopAndClearMemoryPipeline()
		a.compressorMu.Lock()
		memoryCompressor := a.memoryCompressor
		a.compressorMu.Unlock()
		if memoryCompressor != nil {
			memoryCompressor.Stop()
		}
	}
	a.stopMemoryPipelineSchedule("shutdown")
	if a.memoryStore != nil {
		a.memoryStore.Stop()
	}
	// Close V2 workflow SQLite store.
	if a.workflowV2 != nil {
		if closer, ok := a.workflowV2.store.(interface{ Close() error }); ok {
			closer.Close()
		}
	}
	// Close coding knowledge store.
	a.closeCodingTaskRelationService()
	a.closeCodingRuntimeStore()
	if a.codingKnowledgeStore != nil {
		_ = a.codingKnowledgeStore.Close()
		a.codingKnowledgeStore = nil
	}
	// OpenHuman modules shutdown
	if a.ohModules.toolMemory != nil {
		a.ohModules.toolMemory.Flush()
	}
	if a.ohModules.heartbeat != nil {
		a.ohModules.heartbeat.Stop()
	}
	if a.ohModules.subconsciousEngine != nil {
		a.ohModules.subconsciousEngine.Stop()
	}
	if a.ohModules.autoFetchEngine != nil {
		a.ohModules.autoFetchEngine.Stop()
	}
	if a.ohModules.eventBus != nil {
		a.ohModules.eventBus.Close()
	}
	if a.scheduledTaskManager != nil {
		a.scheduledTaskManager.Stop() // cancels ticker + all in-flight executor goroutines
	}
	if a.skillLifecycle != nil {
		a.skillLifecycle.StopBackgroundProcessing()
	}
	if a.evolutionPipeline != nil {
		a.evolutionPipeline.Stop()
	}
	if a.stopHubTicker != nil {
		close(a.stopHubTicker)
	}
	if a.mdnsScanner != nil {
		a.mdnsScanner.Stop()
	}
	if a.auditLog != nil {
		a.auditLog.Close()
	}
	a.closeSessionStore()
	a.projectTabSessionPersistMu.Lock()
	if a.projectTabSessionPersist != nil {
		_ = a.projectTabSessionPersist.Close()
		a.projectTabSessionPersist = nil
	}
	a.projectTabSessionPersistMu.Unlock()
	if a.taskOrchestrator2 != nil {
		a.taskOrchestrator2.Close()
		a.taskOrchestrator2 = nil
	}
	a.closeRunWindowManager()
	aiAssistantUIStateMu.Lock()
	a.closeAIAssistantUIStateDBLocked()
	aiAssistantUIStateMu.Unlock()
	bubaoChatStateMu.Lock()
	a.closeBubaoChatStateDBLocked()
	bubaoChatStateMu.Unlock()
	bubaoLineMu.Lock()
	a.closeBubaoLineDBLocked()
	bubaoLineMu.Unlock()
	maclawAppRunHistoryMu.Lock()
	a.closeMaclawAppRunHistoryDB()
	maclawAppRunHistoryMu.Unlock()
	maclawAppApprovalDBMu.Lock()
	a.closeMaclawAppApprovalDBLocked()
	maclawAppApprovalDBMu.Unlock()
	maclawAppInstallDBMu.Lock()
	a.closeMaclawAppInstallDBLocked()
	maclawAppInstallDBMu.Unlock()
	agentViewSchemaPersistentStore.Lock()
	closeAgentViewSchemaStoreLocked()
	agentViewSchemaPersistentStore.Unlock()
	closePendingReplyDiskStores()
	a.stopSemanticEffectReceiptWorker()
	a.closeHopJITPersistence()
	a.closeSemanticInvocationStore()
	if a.qqBotGateway != nil {
		a.qqBotGateway.Stop()
	}
	if a.telegramGateway != nil {
		a.telegramGateway.Stop()
	}
	if a.slackGateway != nil {
		a.slackGateway.Stop()
	}
	if a.messengerGateway != nil {
		a.messengerGateway.Stop()
	}
	if a.weixinGateway != nil {
		a.weixinGateway.Stop()
	}
	if a.lansengerGateways != nil {
		a.lansengerGateways.stopAll()
	} else if a.lansengerGateway != nil {
		a.lansengerGateway.Stop()
	}
	if a.thirdPartyGateway != nil {
		a.thirdPartyGateway.Stop()
	}
	ttsSpeakMu.Lock()
	a.ttsManagerMu.Lock()
	if a.ttsManager != nil {
		a.ttsManager.Unload()
		a.ttsManager = nil
	}
	a.ttsManagerMu.Unlock()
	ttsSpeakMu.Unlock()
	a.unloadHardwareSpeechSynthesizers()
	a.platformShutdown()
}

func (a *App) refreshPowerOptimizationStateFromConfig(config corelib.AppConfig) {
	enabled := config.PowerOptimization && a.hasActiveRemoteTasks()
	a.reconcilePlatformPowerState(enabled, config.WorkstationMode)
	// Workstation mode also owns the display-off timer: it prevents sleep/lock
	// while still allowing the screen to turn off after the configured idle time.
	a.updateScreenDimTimer(enabled || config.WorkstationMode, config.ScreenDimTimeoutMin)
}

func (a *App) refreshPowerOptimizationState() {
	config, err := a.LoadConfig()
	if err != nil {
		a.setPowerOptimizationEnabled(false)
		return
	}
	a.refreshPowerOptimizationStateFromConfig(config)
}

func (a *App) hasActiveRemoteTasks() bool {
	sessions := a.remoteSessionManagerIfReady()
	if sessions == nil {
		return false
	}
	return sessions.HasActiveSessions()
}

func (a *App) resolveProjectProxyURL(config corelib.AppConfig, projectDir string) string {
	var proxyHost, proxyPort, proxyUsername, proxyPassword string

	var targetProj *corelib.ProjectConfig
	for i := range config.Projects {
		if config.Projects[i].Path == projectDir {
			targetProj = &config.Projects[i]
			break
		}
	}
	if targetProj == nil {
		for i := range config.Projects {
			if config.Projects[i].Id == config.CurrentProject {
				targetProj = &config.Projects[i]
				break
			}
		}
	}

	if targetProj != nil {
		proxyHost = targetProj.ProxyHost
		proxyPort = targetProj.ProxyPort
		proxyUsername = targetProj.ProxyUsername
		proxyPassword = targetProj.ProxyPassword
	}

	if proxyHost == "" {
		proxyHost = config.DefaultProxyHost
		proxyPort = config.DefaultProxyPort
		proxyUsername = config.DefaultProxyUsername
		proxyPassword = config.DefaultProxyPassword
	}

	if proxyHost == "" || proxyPort == "" {
		return ""
	}

	scheme := config.DefaultProxyProtocol
	if scheme == "" {
		scheme = "http"
	}

	if proxyUsername != "" && proxyPassword != "" {
		return fmt.Sprintf("%s://%s:%s@%s:%s", scheme, proxyUsername, proxyPassword, proxyHost, proxyPort)
	}
	return fmt.Sprintf("%s://%s:%s", scheme, proxyHost, proxyPort)
}

// Named flags for whether launch-env builders may rewrite each tool's native
// CLI config files (~/.codex, ~/.claude, …). Prefer these over bare booleans.
const (
	persistNativeToolConfig = true  // remote session start
	probeNativeToolConfig   = false // diagnostics, readiness, dry-run probes
)

func (a *App) buildClaudeLaunchEnv(
	config corelib.AppConfig,
	selectedModel *corelib.ModelConfig,
	projectDir string,
	useProxy bool,
	writeNativeConfig bool,
) (map[string]string, error) {
	if selectedModel == nil {
		return nil, fmt.Errorf("selected claude model is nil")
	}

	env := map[string]string{}
	env["CLAUDE_CODE_USE_COLORS"] = "true"
	env["CLAUDE_CODE_MAX_OUTPUT_TOKENS"] = "128000"
	env["MAX_THINKING_TOKENS"] = "10000"

	wireAPI := effectiveToolWireAPI("claude", *selectedModel)
	if !selectedModel.IsBuiltin {
		if strings.TrimSpace(selectedModel.WireApi) != "" && !corelib.IsAnthropicWireAPI(wireAPI) {
			return nil, fmt.Errorf("claude provider %q must use anthropic wire_api", selectedModel.ModelName)
		}
		if selectedModel.ApiKey != "" {
			env["ANTHROPIC_AUTH_TOKEN"] = strings.TrimSpace(selectedModel.ApiKey)
		}
		if selectedModel.ModelUrl != "" {
			env["ANTHROPIC_BASE_URL"] = strings.TrimSpace(selectedModel.ModelUrl)
		}
		if selectedModel.ModelId != "" {
			modelID := strings.TrimSpace(selectedModel.ModelId)
			// CodeGen's model list includes both "auto" (OpenAI shorthand) and
			// "qax-codegen/Auto" (canonical name). Claude Code uses Anthropic
			// protocol which requires the canonical form. Normalize here so
			// users who pick "auto" from the model list don't get a 400.
			if corelib.IsCodeGenURL(selectedModel.ModelUrl) {
				modelID = corelib.NormalizeCodeGenModel(modelID)
			}
			env["ANTHROPIC_MODEL"] = modelID
			env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = modelID
			env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = modelID
			env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = modelID
		}
	}

	switch normalizeModelProviderKind(selectedModel.ModelName) {
	case modelProviderQianfan:
		modelID := selectedModel.ModelId
		if modelID == "" {
			modelID = "qianfan-code-latest"
		}
		env["ANTHROPIC_AUTH_TOKEN"] = selectedModel.ApiKey
		env["ANTHROPIC_BASE_URL"] = "https://qianfan.baidubce.com/anthropic/coding"
		env["ANTHROPIC_MODEL"] = modelID
		env["ANTHROPIC_SMALL_FAST_MODEL"] = modelID
	}

	// For all non-builtin (third-party) providers: disable nonessential traffic
	// and increase API timeout. Third-party Anthropic-compatible APIs
	// such as DeepSeek typically have stricter rate limits than Anthropic's own API.
	// Claude Code's internal agent loop sends requests very rapidly without human
	// interaction pauses, which easily triggers 429 rate limits on these providers.
	// CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 prevents background telemetry,
	// model availability checks, and other non-essential API calls.
	// API_TIMEOUT_MS=600000 (10 min) gives the provider's rate limiter time to
	// recover between retries instead of failing fast.
	if !selectedModel.IsBuiltin {
		env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
		if _, ok := env["API_TIMEOUT_MS"]; !ok {
			env["API_TIMEOUT_MS"] = "600000"
		}
	}

	for _, proj := range config.Projects {
		if proj.Path == projectDir || proj.Id == config.CurrentProject {
			if proj.TeamMode {
				env["CLAUDE_CODE_EXPERIMENTAL_AGENT_TEAMS"] = "1"
			}
			break
		}
	}

	a.injectProxyEnv(env, config, projectDir, useProxy)

	if !writeNativeConfig {
		return env, nil
	}

	if !selectedModel.IsBuiltin {
		// Surgical update: write only provider-specific env fields into
		// ~/.claude/settings.json, preserving all user state (conversations,
		// plugins, hooks, etc.).
		if err := configfile.WriteClaudeProviderSettings(selectedModel.ModelName, selectedModel.ApiKey, env["ANTHROPIC_BASE_URL"], env["ANTHROPIC_MODEL"]); err != nil {
			return nil, fmt.Errorf("write claude provider settings: %w", err)
		}
	} else {
		// Surgical cleanup: remove only third-party env fields from settings.json,
		// preserving all other user state (conversations, plugins, hooks, etc.).
		if err := configfile.ClearClaudeThirdPartySettings(); err != nil {
			log.Printf("[LaunchTool] Claude: ClearClaudeThirdPartySettings error: %v", err)
		}

		// Backward-compat migration: if a pre-fix backup directory exists
		// (created by the old clearClaudeConfig -backupToolNativeConfig flow),
		// restore it one last time so users don't lose their old state.
		backupDir := filepath.Join(a.configBackupDir("claude"), ".claude")
		if info, err := os.Stat(backupDir); err == nil && info.IsDir() {
			log.Printf("[LaunchTool] Claude: pre-fix backup found at %s -running one-time migration restore", backupDir)
			a.restoreToolNativeConfig("claude")
		}
	}
	return env, nil
}

func (a *App) buildClaudeLaunchSpec(
	config corelib.AppConfig,
	yoloMode bool,
	adminMode bool,
	pythonEnv string,
	projectDir string,
	useProxy bool,
) (LaunchSpec, error) {
	return a.buildRemoteLaunchSpec("claude", config, yoloMode, adminMode, pythonEnv, projectDir, useProxy, "", persistNativeToolConfig)
}

func (a *App) buildCodexLaunchEnv(
	config corelib.AppConfig,
	selectedModel *corelib.ModelConfig,
	projectDir string,
	useProxy bool,
	writeNativeConfig bool,
) (map[string]string, error) {
	if selectedModel == nil {
		return nil, fmt.Errorf("selected codex model is nil")
	}

	env := map[string]string{}

	if !selectedModel.IsBuiltin {
		baseURL := normalizedOpenAICompatibleToolBaseURL(remoteToolNameCodex.String(), *selectedModel)
		if selectedModel.ApiKey != "" {
			env["OPENAI_API_KEY"] = selectedModel.ApiKey
		}
		if baseURL != "" {
			env["OPENAI_BASE_URL"] = baseURL
		}
		if writeNativeConfig {
			// Surgical update: persist provider config to ~/.codex/auth.json and
			// ~/.codex/config.toml so Codex subprocesses pick up the settings.
			// Preserves user's MCP servers, profiles, and other config.
			if err := configfile.WriteCodexConfigWithClientName(selectedModel.ApiKey, baseURL, selectedModel.ModelId, selectedModel.ModelName, effectiveToolWireAPI("codex", *selectedModel), codeGenClientNameForModelConfig(config, *selectedModel)); err != nil {
				return nil, fmt.Errorf("prepare codex provider switch: %w", err)
			}
		}
	} else if writeNativeConfig {
		// Surgical cleanup: remove only third-party auth/provider entries,
		// preserving all other user state (MCP servers, profiles, etc.).
		if err := configfile.ClearCodexThirdPartySettings(); err != nil {
			return nil, fmt.Errorf("prepare codex builtin switch: %w", err)
		}

		// Backward-compat migration: if a pre-fix backup directory exists
		// (created by the old clearCodexConfig -backupToolNativeConfig flow),
		// restore it one last time so users don't lose their old state.
		backupDir := filepath.Join(a.configBackupDir("codex"), ".codex")
		if info, err := os.Stat(backupDir); err == nil && info.IsDir() {
			log.Printf("[LaunchTool] Codex: pre-fix backup found at %s -running one-time migration restore", backupDir)
			a.restoreToolNativeConfig("codex")
		}
	}

	a.injectProxyEnv(env, config, projectDir, useProxy)

	return env, nil
}

func (a *App) buildOpencodeLaunchEnv(
	config corelib.AppConfig,
	selectedModel *corelib.ModelConfig,
	projectDir string,
	useProxy bool,
	writeNativeConfig bool,
) (map[string]string, error) {
	if selectedModel == nil {
		return nil, fmt.Errorf("selected opencode model is nil")
	}

	env := map[string]string{}
	if !selectedModel.IsBuiltin {
		baseURL := normalizedOpenAICompatibleToolBaseURL(remoteToolNameOpencode.String(), *selectedModel)
		if selectedModel.ApiKey != "" {
			env["OPENCODE_API_KEY"] = selectedModel.ApiKey
		}
		if baseURL != "" {
			env["OPENCODE_BASE_URL"] = baseURL
		}
		if selectedModel.ModelId != "" {
			env["OPENCODE_MODEL"] = selectedModel.ModelId
		}
		if writeNativeConfig {
			a.backupToolNativeConfig("opencode")
			// Write ~/.config/opencode/opencode.json for persistence across subprocess restarts.
			// Env vars alone don't populate the model selector in OpenCode's UI.
			if err := configfile.WriteOpencodeConfig(selectedModel.ApiKey, baseURL, selectedModel.ModelId, selectedModel.ModelName); err != nil {
				log.Printf("[opencode-config] failed to write config: %v", err)
			}
		}
	} else {
		if writeNativeConfig {
			// Restore native config so Opencode can use its own auth.
			a.restoreToolNativeConfig("opencode")
		}
		if selectedModel.ModelId != "" {
			env["OPENCODE_MODEL"] = selectedModel.ModelId
		}
	}

	a.injectProxyEnv(env, config, projectDir, useProxy)

	return env, nil
}

func (a *App) buildIFlowLaunchEnv(
	config corelib.AppConfig,
	selectedModel *corelib.ModelConfig,
	projectDir string,
	useProxy bool,
	writeNativeConfig bool,
) (map[string]string, error) {
	if selectedModel == nil {
		return nil, fmt.Errorf("selected iflow model is nil")
	}

	env := map[string]string{}
	if !selectedModel.IsBuiltin {
		baseURL := normalizedOpenAICompatibleToolBaseURL(remoteToolNameIFlow.String(), *selectedModel)
		if selectedModel.ApiKey != "" {
			env["OPENAI_API_KEY"] = selectedModel.ApiKey
			env["IFLOW_API_KEY"] = selectedModel.ApiKey
		}
		if baseURL != "" {
			env["OPENAI_BASE_URL"] = baseURL
			env["IFLOW_BASE_URL"] = baseURL
		}
		if selectedModel.ModelId != "" {
			env["IFLOW_MODEL"] = selectedModel.ModelId
		}
		if writeNativeConfig {
			a.backupToolNativeConfig("iflow")
			// Write ~/.iflow/settings.json for persistence across subprocess restarts.
			// Without this config file, iFlow CLI prompts the user to configure provider URL.
			if err := configfile.WriteIFlowConfig(selectedModel.ApiKey, baseURL, selectedModel.ModelId); err != nil {
				log.Printf("[iflow-config] failed to write config: %v", err)
			}
		}
	} else {
		if writeNativeConfig {
			// Restore native config so iFlow can use its own auth.
			a.restoreToolNativeConfig("iflow")
		}
		if selectedModel.ModelId != "" {
			env["IFLOW_MODEL"] = selectedModel.ModelId
		}
	}

	a.injectProxyEnv(env, config, projectDir, useProxy)

	return env, nil
}

func (a *App) buildKiloLaunchEnv(
	config corelib.AppConfig,
	selectedModel *corelib.ModelConfig,
	projectDir string,
	useProxy bool,
	writeNativeConfig bool,
) (map[string]string, error) {
	if selectedModel == nil {
		return nil, fmt.Errorf("selected kilo model is nil")
	}

	env := map[string]string{}
	if !selectedModel.IsBuiltin {
		baseURL := normalizedOpenAICompatibleToolBaseURL(remoteToolNameKilo.String(), *selectedModel)
		if selectedModel.ApiKey != "" {
			env["OPENAI_API_KEY"] = selectedModel.ApiKey
			env["KILO_API_KEY"] = selectedModel.ApiKey
		}
		if baseURL != "" {
			env["OPENAI_BASE_URL"] = baseURL
			env["KILO_BASE_URL"] = baseURL
		}
		if selectedModel.ModelId != "" {
			env["KILO_MODEL"] = selectedModel.ModelId
		}
		if writeNativeConfig {
			a.backupToolNativeConfig("kilo")
			// Write ~/.kilocode/cli/config.json for persistence across subprocess restarts.
			// Env vars alone don't populate the model selector in Kilo Code's UI.
			if err := configfile.WriteKiloConfig(selectedModel.ApiKey, baseURL, selectedModel.ModelId); err != nil {
				log.Printf("[kilo-config] failed to write config: %v", err)
			}
		}
	} else {
		if writeNativeConfig {
			// Restore native config so Kilo can use its own auth.
			a.restoreToolNativeConfig("kilo")
		}
		if selectedModel.ModelId != "" {
			env["KILO_MODEL"] = selectedModel.ModelId
		}
	}

	a.injectProxyEnv(env, config, projectDir, useProxy)

	return env, nil
}

func (a *App) buildRemoteLaunchEnvForTool(
	toolName string,
	config corelib.AppConfig,
	selectedModel *corelib.ModelConfig,
	projectDir string,
	useProxy bool,
	writeNativeConfig bool,
) (map[string]string, error) {
	// External coding CLIs are not launched, so a launch spec must not rewrite
	// their native config files (~/.claude, ~/.codex, and the rest).
	if writeNativeConfig && isExternalCodingCLITool(toolName) {
		writeNativeConfig = false
	}
	toolKind := normalizeRemoteToolNameKind(toolName)
	switch toolKind {
	case remoteToolNameClaude:
		return a.buildClaudeLaunchEnv(config, selectedModel, projectDir, useProxy, writeNativeConfig)
	case remoteToolNameCodex:
		return a.buildCodexLaunchEnv(config, selectedModel, projectDir, useProxy, writeNativeConfig)
	case remoteToolNameOpencode:
		return a.buildOpencodeLaunchEnv(config, selectedModel, projectDir, useProxy, writeNativeConfig)
	case remoteToolNameIFlow:
		return a.buildIFlowLaunchEnv(config, selectedModel, projectDir, useProxy, writeNativeConfig)
	case remoteToolNameKilo:
		return a.buildKiloLaunchEnv(config, selectedModel, projectDir, useProxy, writeNativeConfig)
	default:
		// Check OEM extra tools
		extraTool := findExtraTool(toolKind.String())
		if extraTool != nil {
			return a.buildExtraToolLaunchEnv(extraTool, selectedModel, projectDir, useProxy, config)
		}
		return nil, fmt.Errorf("remote launch is not supported for tool: %s", toolName)
	}
}

// findExtraTool looks up an OEM extra tool by name from brand.Current().ExtraTools.
// Returns nil if no matching extra tool is found.
func findExtraTool(toolName string) *brand.ExtraToolDef {
	for i, et := range brand.Current().ExtraTools {
		if extraToolNameMatches(et, toolName) {
			return &brand.Current().ExtraTools[i]
		}
	}
	return nil
}

func extraToolNameMatches(et brand.ExtraToolDef, toolName string) bool {
	if strings.EqualFold(et.Name, toolName) {
		return true
	}
	return strings.EqualFold(et.Name, corelib.CodeGenClientName) && strings.EqualFold(toolName, corelib.CodeGenLegacyClientName)
}

func extraToolConfig(cfg corelib.AppConfig, et brand.ExtraToolDef) corelib.ToolConfig {
	if cfg.ExtraToolConfigs == nil {
		return corelib.ToolConfig{}
	}
	if tc, ok := cfg.ExtraToolConfigs[et.ConfigKey]; ok {
		return tc
	}
	if strings.EqualFold(et.ConfigKey, corelib.CodeGenClientName) {
		if tc, ok := cfg.ExtraToolConfigs[corelib.CodeGenLegacyClientName]; ok {
			return tc
		}
	}
	return corelib.ToolConfig{}
}

// buildExtraToolLaunchEnv builds environment variables for an OEM extra tool.
// If the ExtraToolDef has a custom EnvBuilderFunc, it is used; otherwise a
// generic OpenAI-compatible env set is produced.
func (a *App) buildExtraToolLaunchEnv(
	et *brand.ExtraToolDef,
	selectedModel *corelib.ModelConfig,
	projectDir string,
	useProxy bool,
	config corelib.AppConfig,
) (map[string]string, error) {
	if selectedModel == nil {
		return nil, fmt.Errorf("selected model is nil for extra tool %s", et.Name)
	}

	var env map[string]string
	if et.EnvBuilderFunc != nil {
		env = et.EnvBuilderFunc(nil, selectedModel, projectDir)
	} else {
		// Generic OpenAI-compatible environment variable builder
		env = map[string]string{}
		if selectedModel.ApiKey != "" {
			env["OPENAI_API_KEY"] = selectedModel.ApiKey
		}
		if selectedModel.ModelUrl != "" {
			env["OPENAI_BASE_URL"] = selectedModel.ModelUrl
		}
		if selectedModel.ModelId != "" {
			env["OPENAI_MODEL"] = selectedModel.ModelId
		}
	}

	a.injectProxyEnv(env, config, projectDir, useProxy)

	return env, nil
}

func (a *App) buildRemoteLaunchSpec(
	toolName string,
	config corelib.AppConfig,
	yoloMode bool,
	adminMode bool,
	pythonEnv string,
	projectDir string,
	useProxy bool,
	providerOverride string,
	writeNativeConfig bool,
) (LaunchSpec, error) {
	tool := normalizeRemoteToolName(toolName)
	meta, err := getRemoteToolMetadata(tool)
	if err != nil {
		return LaunchSpec{}, err
	}
	if meta.ConfigSelector == nil {
		return LaunchSpec{}, fmt.Errorf("tool config unavailable for tool: %s", tool)
	}
	toolCfg := meta.ConfigSelector(config)

	targetProvider := toolCfg.CurrentModel
	if strings.TrimSpace(providerOverride) != "" {
		targetProvider = strings.TrimSpace(providerOverride)
	}

	var selectedModel *corelib.ModelConfig
	for _, m := range toolCfg.Models {
		if strings.EqualFold(m.ModelName, targetProvider) {
			model := m
			selectedModel = &model
			break
		}
	}
	if selectedModel == nil {
		if strings.TrimSpace(providerOverride) != "" {
			return LaunchSpec{}, fmt.Errorf("provider %q not found for tool %s", targetProvider, tool)
		}
		return LaunchSpec{}, fmt.Errorf("no %s provider selected", tool)
	}

	if !isValidProvider(*selectedModel) {
		return LaunchSpec{}, fmt.Errorf("provider %q has no API key configured", targetProvider)
	}

	if projectDir == "" {
		projectDir = a.GetCurrentProjectPath()
	}
	projectDir = filepath.Clean(projectDir)

	env, err := a.buildRemoteLaunchEnvForTool(tool, config, selectedModel, projectDir, useProxy, writeNativeConfig)
	if err != nil {
		return LaunchSpec{}, err
	}

	title := filepath.Base(projectDir)
	if title == "" || title == "." || title == string(filepath.Separator) {
		title = meta.DefaultTitle
	}

	teamMode := false
	if normalizeRemoteToolNameKind(tool).IsClaude() {
		for _, proj := range config.Projects {
			if proj.Path == projectDir || proj.Id == config.CurrentProject {
				teamMode = proj.TeamMode
				break
			}
		}
	}

	return LaunchSpec{
		Tool:         tool,
		ProjectPath:  projectDir,
		ModelName:    selectedModel.ModelName,
		ModelID:      selectedModel.ModelId,
		IsBuiltin:    selectedModel.IsBuiltin,
		BinaryName:   meta.BinaryName,
		Title:        title,
		LaunchSource: RemoteLaunchSourceDesktop,
		YoloMode:     a.enforceYoloModeQuiet(yoloMode),
		AdminMode:    adminMode,
		PythonEnv:    pythonEnv,
		UseProxy:     useProxy,
		TeamMode:     teamMode,
		Env:          env,
	}, nil
}

// ensureConfigWatchedStoragePath registers the current config storage path
// with the file watcher, re-pointing it when the storage moved (legacy
// migration renaming config.json to config.db). Idempotent and safe to call
// on every config load/save; a nil watcher (tests, startup failure) is a no-op.
func (a *App) ensureConfigWatchedStoragePath() {
	if a == nil || a.watcher == nil {
		return
	}
	configPath, err := a.getConfigPath()
	if err != nil {
		return
	}
	storagePath := a.configStoreForPath(configPath).StoragePath()
	a.configWatchMu.Lock()
	defer a.configWatchMu.Unlock()
	if v, ok := a.watchedConfigStoragePath.Load().(string); ok && v == storagePath {
		return
	}
	if err := a.watcher.Add(storagePath); err != nil {
		a.log("Failed to watch config storage: " + err.Error())
		return
	}
	a.watchedConfigStoragePath.Store(storagePath)
	a.log("Watching config storage: " + storagePath)
}

func (a *App) startConfigWatcher() {
	var err error
	a.watcher, err = fsnotify.NewWatcher()
	if err != nil {
		a.log("Failed to create file watcher: " + err.Error())
		return
	}
	go func() {
		for {
			select {
			case event, ok := <-a.watcher.Events:
				if !ok {
					return
				}
				if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) != 0 {
					a.configMu.Lock()
					a.invalidateConfigCacheLocked()
					a.configMu.Unlock()
					// Skip events triggered by our own writes (debounce 500ms).
					if time.Now().UnixMilli()-a.configLastInternalWrite.Load() < 500 {
						continue
					}
					a.log(a.tr("Config file modified: ") + event.Name)
					// External edit detected  - reload and notify frontend.
					config, err := a.LoadConfig()
					if err == nil {
						a.refreshPowerOptimizationStateFromConfig(config)
						a.refreshWorkstationMode(config)
						a.emitEvent("config-updated", config)
						// Re-sync IM gateways on config change, including gateways
						// newly enabled by direct config edits.
						a.syncIMGatewaysFromConfig()
						// Trigger tool outcome invalidation for externally-modified
						// SSH host or LLM provider fields. The fingerprint mechanism
						// catches this on the next RecordExperience call, but
						// immediate invalidation ensures ContextOutcomeScore is
						// accurate before that next call.
						a.invalidateOutcomesFromExternalConfigChange(config)
					}
				}
			case err, ok := <-a.watcher.Errors:
				if !ok {
					return
				}
				a.log("Watcher error: " + err.Error())
			}
		}
	}()
	a.ensureConfigWatchedStoragePath()
}
func (a *App) SetLanguage(lang string) {
	a.setLanguage(lang, true)
}

// setLanguage stores the interface language and shares it with the companion
// window. Adopting a watched change passes false to avoid an echo.
func (a *App) setLanguage(lang string, publish bool) {
	a.commitLanguage(lang, publish, 0, false)
}

// applyConfigLanguageIfUnchanged publishes a language read from config when
// no commit has landed since seen. The check and the memory write are one
// critical section, so a choice that arrived during the read is left as-is.
func (a *App) applyConfigLanguageIfUnchanged(lang string, seen uint64) {
	if strings.TrimSpace(lang) == "" {
		return
	}
	a.commitLanguage(lang, true, seen, true)
}

func (a *App) currentUILanguageSeq() uint64 {
	if a == nil {
		return 0
	}
	a.uiLanguageStateMu.Lock()
	defer a.uiLanguageStateMu.Unlock()
	return a.uiLanguageSeq
}

// commitLanguage records one interface language. mustMatch refuses the commit
// when uiLanguageSeq is no longer seen. Tray text, agent-view text, and the
// sidecar are applied under uiLanguageSideMu, and only while this commit is
// still the latest. UpdateTrayMenu can block; a newer switch waits, then
// paints after the older call, instead of letting the older menu win.
//
// 语言真的变了（从一句已提交的语言换成另一句）时重做画像卡：卡上的推荐
// 文案按界面语言生成，key 里也带了语言 —— 不刷新的话，切完语言那张卡要
// 等下次启动才换。启动首次应用（previous 为空）不触发：那一拍项目索引
// 还没加载好，抢跑会把「没有项目」的兜底卡落盘 —— 启动路径自己有 2s
// 延迟和空读重试。
func (a *App) commitLanguage(lang string, publish bool, seen uint64, mustMatch bool) {
	if a == nil {
		return
	}
	normalized := string(normalizeAppLanguageKind(lang))
	a.uiLanguageStateMu.Lock()
	if mustMatch && a.uiLanguageSeq != seen {
		a.uiLanguageStateMu.Unlock()
		return
	}
	previous := a.CurrentLanguage
	a.uiLanguageSeq++
	seq := a.uiLanguageSeq
	a.CurrentLanguage = normalized
	a.uiLanguageStateMu.Unlock()

	changed := previous != "" && previous != normalized

	a.uiLanguageSideMu.Lock()
	defer a.uiLanguageSideMu.Unlock()
	if a.currentUILanguageSeq() != seq {
		return
	}
	setAgentViewLang(normalized)
	if UpdateTrayMenu != nil {
		UpdateTrayMenu(normalized)
	}
	if !publish {
		if changed {
			a.refreshBubaoProfileBriefingAsync()
		}
		return
	}
	logUILanguageWrite(a.publishUILanguageIfCurrent(normalized))
	a.deliverCompanionLanguage(normalized)
	if changed {
		a.refreshBubaoProfileBriefingAsync()
	}
}

// Greet returns a greeting for the given name
func (a *App) ResizeWindow(width, height int) {
	// The frontend calls this after the environment check completes. Preserve the
	// low-resolution startup policy here as well: on Windows, WindowSetSize can
	// otherwise change the geometry after the window was initially maximised.
	if shouldMaximiseMainWindowForPrimaryScreen() {
		runtime.WindowMaximise(a.ctx)
		// Win10 frameless maximise can cover the taskbar; clamp after the OS settles.
		a.scheduleClampMaximizedWindowToWorkArea(50 * time.Millisecond)
		return
	}
	runtime.WindowSetSize(a.ctx, width, height)
	runtime.WindowCenter(a.ctx)
}

// GetAdaptiveWindowSize returns the recommended window dimensions for the
// current display. On Windows, once a main HWND exists, its monitor work area
// is used so the returned size accounts for that monitor's DPI and taskbar.
// Frontend can call this instead of hardcoding resize dimensions.
func (a *App) GetAdaptiveWindowSize() map[string]int {
	// Startup uses the primary display before an HWND exists. Once the frontend
	// asks to leave the compact environment-check shell, use the monitor that
	// currently owns the window instead: Wails scales WindowSetSize with that
	// window's DPI, so primary-monitor metrics can otherwise overshoot on a
	// mixed-DPI multi-monitor setup.
	w, h := adaptiveWindowSizeForCurrentWindow()
	return map[string]int{"width": w, "height": h}
}

// RestoreWindowGeometry is no longer used -kept as no-op for binding compatibility.
func (a *App) RestoreWindowGeometry() {
}

// MaximiseAndSaveGeometry is no longer used -kept as no-op for binding compatibility.
func (a *App) MaximiseAndSaveGeometry() bool {
	return false
}

func (a *App) WindowHide() {
	a.hideMainWindow()
	if fa := a.ensureFloatingAssistant(); fa != nil {
		fa.ShowFloatingButton()
	}
}

// hideMainWindow hides the main workbench and keeps the taskbar/tray state in
// step. The file companion uses it to swap itself in for the workbench without
// surfacing the desktop pet, which belongs to the title-bar hide flow.
func (a *App) hideMainWindow() {
	a.mainWindowHidden.Store(true)
	if a.processHooks.hideMainWindow != nil {
		a.processHooks.hideMainWindow()
		return
	}
	runtime.WindowHide(a.ctx)
	// The taskbar button goes away with the window. The in-progress count
	// usually does not change while the window is hidden, so the overlay
	// has to be painted again once the button exists. runtime WindowHide
	// (title bar, file companion) arms the same replay from WM_SHOWWINDOW.
	noteTaskbarBadgeWindowHidden()
	if UpdateTrayVisibility != nil {
		UpdateTrayVisibility(false)
	}
}
func (a *App) SetFullscreen(fullscreen bool) {
	if fullscreen {
		runtime.WindowMaximise(a.ctx)
		a.scheduleClampMaximizedWindowToWorkArea(50 * time.Millisecond)
	} else {
		runtime.WindowUnmaximise(a.ctx)
	}
}
func (a *App) SelectProjectDir() string {
	selection, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Project Directory",
	})
	if err != nil {
		return ""
	}
	return selection
}

// SelectWorkingDir opens a native directory picker for the user to choose
// a default working directory. Returns the selected path or empty string
// if cancelled.
func (a *App) SelectWorkingDir() string {
	selection, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Working Directory",
	})
	if err != nil {
		return ""
	}
	return selection
}

// SetWorkflowWorkingDir sets the working directory for the current coding
// workflow. This updates the project-scoped workflow when a current project is
// selected; otherwise it falls back to the desktop workflow owner.
func (a *App) SetWorkflowWorkingDir(dir string) {
	trimmed, _, err := normalizeWorkflowProjectPath(dir)
	if trimmed == "" || a == nil {
		return
	}
	if err != nil {
		log.Printf("[workflow-v2] invalid workflow working directory %s: %v", strings.TrimSpace(dir), err)
		return
	}
	// Single path with SetTabWorkingDir: keep phase prompts / adapter / V2 state aligned.
	a.syncActiveWorkflowWorkingDir(a.workflowOwnerIDForCurrentProject(), trimmed)
}

func (a *App) workflowOwnerIDForCurrentProject() string {
	if a == nil {
		return desktopUserID
	}
	projectOwnerID := projectSessionOwnerID(a.GetCurrentProjectPath())
	if projectOwnerID != desktopUserID {
		if a.workflowEngine != nil {
			if state := a.workflowEngine.GetActiveWorkflow(projectOwnerID); state != nil {
				return projectOwnerID
			}
		}
		if a.workflowV2 != nil && a.workflowV2.machine != nil && a.workflowV2.machine.GetActive(projectOwnerID) != nil {
			return projectOwnerID
		}
	}
	return desktopUserID
}

// GetWorkflowWorkingDir returns the current workflow working directory.
func (a *App) GetWorkflowWorkingDir() string {
	if a == nil {
		return ""
	}
	ownerID := a.workflowOwnerIDForCurrentProject()
	// V2: return the active workflow's project path if available.
	if a.workflowV2 != nil && a.workflowV2.machine != nil {
		if state := a.workflowV2.machine.GetActive(ownerID); state != nil {
			return state.ProjectPath
		}
	}
	if a.workflowEngine != nil {
		if state := a.workflowEngine.GetActiveWorkflow(ownerID); state != nil {
			return strings.TrimSpace(state.ProjectPath)
		}
	}
	return ""
}

// RefreshWorkflowV2StateForTab re-emits the full workflow state (phase_update + doc_update)
// for the given tab's project path. Called by the frontend on tab switch to ensure the
// preview panel shows the correct workflow state even if events were missed while the tab
// was inactive (background agent loops emit events that are rejected by the inactive tab's
// event filter — this refresh bridges that gap).
func (a *App) RefreshWorkflowV2StateForTab(projectPath string, tabIDs []string) {
	if a.workflowV2 == nil {
		return
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return
	}
	// An expert task's workflow lives on its task session, not the shared
	// project-path session. Resolving only the project path reloaded another
	// task's board into this expert tab.
	userID := a.sessionOwnerForProjectPath(projectPath)
	if userID == "" {
		return
	}
	// Seed the event_scope_id if provided, ensuring refreshed events carry the tab scope
	// even when no user message has been sent yet (e.g., after app restart).
	if len(tabIDs) > 0 && strings.TrimSpace(tabIDs[0]) != "" {
		a.sessionEventScopeIDs.Store(userID, strings.TrimSpace(tabIDs[0]))
	}
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return
	}
	wf := handler.getWorkflowV2()
	if wf == nil {
		return
	}
	// Try active workflow first, then load from store (may be completed).
	state := wf.machine.GetActive(userID)
	if state == nil {
		state, _ = wf.store.Load(userID)
	}
	if state == nil {
		return
	}
	// Re-emit full progress (phases + phase_outputs + current_phase).
	// Emit phase_update directly instead of through emitWorkflowV2Progress to avoid
	// the suggest_maximize side effect — tab switch is not a new document event.
	handler.emitWorkflowV2ProgressPayloadOnly(userID, state)
	// Re-emit doc_update for all phases that have output, so the frontend
	// docUpdatePhaseIDsRef is correctly populated — this prevents subsequent
	// phase_update events from overwriting doc_update content during normal
	// workflow operation after a tab switch.
	// Emit directly instead of through emitDocUpdateV2 to avoid repeated store.Load.
	// Content is sanitized to remove any persisted role-prefix hallucinations.
	projectPath = workflowEventProjectPath(state)
	workflowID := state.ID
	for _, p := range state.Phases {
		if p.Output != "" {
			emitWorkflowV2Event(a, "workflow:doc_update", map[string]interface{}{
				"phase_id":       p.ID,
				"content":        stripRolePrefixHallucination(p.Output),
				"project_path":   projectPath,
				"workflow_id":    workflowID,
				"event_scope_id": a.getEventScopeID(userID),
			})
		}
	}
}

func (a *App) GetUserHomeDir() string {
	if a.testHomeDir != "" {
		return a.testHomeDir
	}
	home, _ := os.UserHomeDir()
	return home
}

// GetDataDir returns the persistent data directory that
// survives uninstalls and is easy to back up / transfer.
// When data_dir is configured, returns <data_dir>/data; otherwise ~/.maclaw/data.
func (a *App) GetDataDir() string {
	return filepath.Join(a.getMaclawBaseDir(), "data")
}

// getEventScopeID returns the event_scope_id (tab ID) for a given userID.
// Returns empty string if no scope has been registered for this session.
func (a *App) getEventScopeID(userID string) string {
	if v, ok := a.sessionEventScopeIDs.Load(userID); ok {
		return v.(string)
	}
	return ""
}

// sessionSearchDBPath returns the path to the session search FTS5 database.
func (a *App) sessionSearchDBPath() string {
	return filepath.Join(a.GetDataDir(), "session_search.db")
}

// userModelPath returns the legacy JSON path used to locate the user model store.
func (a *App) userModelPath() string {
	return filepath.Join(a.GetDataDir(), "user_model.json")
}

func (a *App) saveAndCloseUserModel(stage string) {
	if a == nil {
		return
	}
	a.userModelsMu.Lock()
	defer a.userModelsMu.Unlock()
	for ownerID, model := range a.userModels {
		if model == nil {
			continue
		}
		if err := model.Save(); err != nil {
			log.Printf("[lifecycle] stage=%s user model save failed owner=%q: %v", stage, ownerID, err)
		}
		if err := model.Close(); err != nil {
			log.Printf("[lifecycle] stage=%s user model close failed owner=%q: %v", stage, ownerID, err)
		}
	}
	a.userModels = nil
}

// userModelForOwner returns the profile model of one owner, loading it on
// first use. The desktop main profile keeps the base store (legacy data),
// every other assistant identity gets its own file — see §12.1.
func (a *App) userModelForOwner(ownerID string) *user.Model {
	if a == nil {
		return nil
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.userModelsMu.Lock()
	defer a.userModelsMu.Unlock()
	if a.userModels == nil {
		a.userModels = map[string]*user.Model{}
	}
	if model, ok := a.userModels[ownerID]; ok && model != nil {
		return model
	}
	model, err := user.NewModelForOwner(a.userModelPath(), ownerID)
	if err != nil {
		log.Printf("[user-model] load failed owner=%q: %v", ownerID, err)
		return nil
	}
	a.userModels[ownerID] = model
	// 跨端画像：后台拉一次（不阻塞调用方）。
	go a.PullProfileInBackground(ownerID)
	return model
}

// setUserModel stores an already-built model for one owner.
func (a *App) setUserModel(ownerID string, model *user.Model) {
	if a == nil {
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.userModelsMu.Lock()
	defer a.userModelsMu.Unlock()
	if a.userModels == nil {
		a.userModels = map[string]*user.Model{}
	}
	if model == nil {
		delete(a.userModels, ownerID)
		return
	}
	a.userModels[ownerID] = model
}

// setEvidenceCollector stores an already-built collector for one owner.
func (a *App) setEvidenceCollector(ownerID string, collector *user.Collector) {
	if a == nil {
		return
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.evidenceCollectorsMu.Lock()
	defer a.evidenceCollectorsMu.Unlock()
	if a.evidenceCollectors == nil {
		a.evidenceCollectors = map[string]*user.Collector{}
	}
	if collector == nil {
		delete(a.evidenceCollectors, ownerID)
		return
	}
	a.evidenceCollectors[ownerID] = collector
}

// userModelCount returns how many owner profiles are currently loaded.
func (a *App) userModelCount() int {
	if a == nil {
		return 0
	}
	a.userModelsMu.Lock()
	defer a.userModelsMu.Unlock()
	return len(a.userModels)
}

// evidenceCollectorCount returns how many owner collectors are currently loaded.
func (a *App) evidenceCollectorCount() int {
	if a == nil {
		return 0
	}
	a.evidenceCollectorsMu.Lock()
	defer a.evidenceCollectorsMu.Unlock()
	return len(a.evidenceCollectors)
}

// evidenceCollectorForOwner returns the evidence collector of one owner.
func (a *App) evidenceCollectorForOwner(ownerID string) *user.Collector {
	if a == nil {
		return nil
	}
	ownerID = user.NormalizeOwnerID(ownerID)
	a.evidenceCollectorsMu.Lock()
	defer a.evidenceCollectorsMu.Unlock()
	if a.evidenceCollectors == nil {
		a.evidenceCollectors = map[string]*user.Collector{}
	}
	if collector, ok := a.evidenceCollectors[ownerID]; ok && collector != nil {
		return collector
	}
	model := a.userModelForOwner(ownerID)
	if model == nil {
		return nil
	}
	collector := user.NewCollector(model)
	// 队列从磁盘读回来：上一个进程排队的话不该因为重启就消失 ——
	// 批量抽取是画像的主力采集路径（§2.5）。
	restoreProfileBatchQueue(model, collector)
	a.evidenceCollectors[ownerID] = collector
	return collector
}

// GetTempDir returns the temporary directory for maclaw.
// When data_dir is configured, returns <data_dir>/temp; otherwise ~/.maclaw/temp.
func (a *App) GetTempDir() string {
	tmp := filepath.Join(a.getMaclawBaseDir(), "temp")
	_ = os.MkdirAll(tmp, 0o755)
	return tmp
}

// GetTempSubDir returns a sanitized namespaced subdirectory under GetTempDir()
// and ensures it exists. Routing temporary artifacts through this helper keeps
// them under the data directory's managed temp tree so periodic cleanup never
// loses track of them.
func (a *App) GetTempSubDir(namespace string) string {
	root := a.GetTempDir()
	clean := maclawpath.SanitizeTempNamespace(namespace)
	if clean == "" {
		return root
	}
	sub := filepath.Join(root, clean)
	_ = os.MkdirAll(sub, 0o755)
	return sub
}

// getMaclawBaseDir returns the effective maclaw base directory for this App instance.
// It tracks the data_dir config when present; testHomeDir is only the default fallback.
func (a *App) getMaclawBaseDir() string {
	if a != nil {
		if base, ok := a.effectiveBaseDir.Load().(string); ok && strings.TrimSpace(base) != "" {
			return base
		}
	}
	if a == nil {
		return corelib.MaclawBaseDir()
	}
	if a.testHomeDir != "" {
		return filepath.Join(a.testHomeDir, ".maclaw")
	}
	return corelib.MaclawBaseDir()
}

// BrandInfo is the JSON-friendly brand information exposed to the frontend.
type BrandInfo struct {
	ID              string `json:"id"`
	DisplayName     string `json:"displayName"`
	DisplayNameCN   string `json:"displayNameCN"`
	Slogan          string `json:"slogan"`
	Author          string `json:"author"`
	BusinessContact string `json:"businessContact"`
	WebsiteURL      string `json:"websiteURL"`
	GitHubURL       string `json:"githubURL"`
	IconPath        string `json:"iconPath"`
}

// GetBrandInfo returns the current brand configuration for the frontend.
func (a *App) GetBrandInfo() BrandInfo {
	b := brand.Current()
	return BrandInfo{
		ID:              b.ID,
		DisplayName:     b.DisplayName,
		DisplayNameCN:   b.DisplayNameCN,
		Slogan:          b.Slogan,
		Author:          b.Author,
		BusinessContact: b.BusinessContact,
		WebsiteURL:      b.WebsiteURL,
		GitHubURL:       b.GitHubURL,
		IconPath:        b.IconPath,
	}
}

// MigrateDataDir moves legacy ~/.cceasy/* subdirectories into ~/.maclaw/data/
// on first launch. It is safe to call multiple times (no-op once migrated).
func (a *App) MigrateDataDir() {
	home := a.GetUserHomeDir()
	oldBase := filepath.Join(home, ".cceasy")
	newBase := a.GetDataDir()

	// If old directory doesn't exist, nothing to migrate.
	if _, err := os.Stat(oldBase); os.IsNotExist(err) {
		return
	}

	// Ensure new base exists.
	_ = os.MkdirAll(newBase, 0o755)

	// Subdirectories to migrate.
	subs := []string{"files", "screenshots", "im_files", "audit", "cache", "config_backup", "skills", "tools", "node"}
	for _, sub := range subs {
		src := filepath.Join(oldBase, sub)
		dst := filepath.Join(newBase, sub)
		if _, err := os.Stat(src); err != nil {
			continue // source doesn't exist
		}
		if _, err := os.Stat(dst); err == nil {
			continue // destination already exists, skip
		}
		if err := os.Rename(src, dst); err != nil {
			log.Printf("[MigrateDataDir] failed to move %s -%s: %v", src, dst, err)
		} else {
			log.Printf("[MigrateDataDir] migrated %s -%s", src, dst)
		}
	}

	// Fix .cmd/.bat shim files that contain hardcoded old paths.
	toolsDir := filepath.Join(newBase, "tools")
	if entries, err := os.ReadDir(toolsDir); err == nil {
		for _, e := range entries {
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext != ".cmd" && ext != ".bat" {
				continue
			}
			p := filepath.Join(toolsDir, e.Name())
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			content := string(data)
			if !strings.Contains(content, ".cceasy") {
				continue
			}
			// Replace both absolute path and %USERPROFILE% forms.
			fixed := content
			fixed = strings.ReplaceAll(fixed, oldBase, newBase)
			fixed = strings.ReplaceAll(fixed, `%USERPROFILE%\.cceasy\tools`, strings.ReplaceAll(filepath.Join(newBase, "tools"), home, `%USERPROFILE%`))
			fixed = strings.ReplaceAll(fixed, `%USERPROFILE%\.cceasy`, strings.ReplaceAll(newBase, home, `%USERPROFILE%`))
			if fixed != content {
				_ = os.WriteFile(p, []byte(fixed), 0644)
				log.Printf("[MigrateDataDir] fixed old path in %s", e.Name())
			}
		}
	}

	// Remove old .cceasy directory if empty.
	if entries, err := os.ReadDir(oldBase); err == nil && len(entries) == 0 {
		_ = os.Remove(oldBase)
		log.Printf("[MigrateDataDir] removed empty legacy directory %s", oldBase)
	}
}

func (a *App) GetLocalCacheDir() string {
	// Use shorter path to avoid Windows 260 character path limit
	// npm's _cacache directory structure can create very long paths
	return filepath.Join(a.GetDataDir(), "cache")
}
func (a *App) GetCurrentProjectPath() string {
	config, err := a.LoadConfig()
	if err != nil {
		return ""
	}
	for _, p := range config.Projects {
		if p.Id == config.CurrentProject {
			return p.Path
		}
	}
	if len(config.Projects) > 0 {
		return config.Projects[0].Path
	}
	// No configured project. Do NOT use os.Getwd() — on Windows that is the
	// maclaw installation directory (e.g. C:\Program Files\MaClaw\), which is
	// not a valid project directory and causes search tools to scan system files.
	// Return empty and let the caller handle the fallback (EffectiveWorkspaceDir
	// or taskDir/workspace/).
	return ""
}
func (a *App) getClaudeConfigPaths(projectDir string, instanceID string) (string, string, string) {
	// Use project-specific config directory with instance ID to avoid cross-contamination
	if projectDir != "" && instanceID != "" {
		dir := filepath.Join(projectDir, ".aicoder", "claude", instanceID)
		settings := filepath.Join(dir, "settings.json")
		legacy := filepath.Join(dir, "claude.json")
		return dir, settings, legacy
	}
	// Fallback to home directory (for backward compatibility)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".claude")
	settings := filepath.Join(dir, "settings.json")
	legacy := filepath.Join(home, ".claude.json")
	return dir, settings, legacy
}
func (a *App) getCodexConfigPaths(projectDir string, instanceID string) (string, string) {
	// Use project-specific config directory with instance ID to avoid cross-contamination
	if projectDir != "" && instanceID != "" {
		dir := filepath.Join(projectDir, ".aicoder", "codex", instanceID)
		auth := filepath.Join(dir, "auth.json")
		return dir, auth
	}
	// Fallback to home directory (for backward compatibility)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".codex")
	auth := filepath.Join(dir, "auth.json")
	return dir, auth
}
func (a *App) getOpencodeConfigPaths(projectDir string, instanceID string) (string, string) {
	// Use project-specific config directory with instance ID to avoid cross-contamination
	if projectDir != "" && instanceID != "" {
		dir := filepath.Join(projectDir, ".aicoder", "opencode", instanceID)
		config := filepath.Join(dir, "opencode.json")
		return dir, config
	}
	// Fallback to home directory (for backward compatibility)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".config", "opencode")
	config := filepath.Join(dir, "opencode.json")
	return dir, config
}
func (a *App) getIFlowConfigPaths(projectDir string, instanceID string) (string, string) {
	// Use project-specific config directory with instance ID to avoid cross-contamination
	if projectDir != "" && instanceID != "" {
		dir := filepath.Join(projectDir, ".aicoder", "iflow", instanceID)
		config := filepath.Join(dir, "settings.json")
		return dir, config
	}
	// Fallback to home directory (for backward compatibility)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".iflow")
	config := filepath.Join(dir, "settings.json")
	return dir, config
}

// ---------------------------------------------------------------------------
// Native config backup / restore
// ---------------------------------------------------------------------------
// When switching to a third-party provider we need to clear the tool's native
// config directory (e.g. ~/.claude, ~/.codex) so that env-var-based
// credentials take effect.  Instead of deleting the directory outright we move
// it to a backup location (~/.maclaw/data/config_backup/<tool>/) so that switching
// back to the original provider can restore it without forcing the user to
// re-authenticate.

// toolNativeConfigPaths returns the native config directory and any extra
// legacy files that belong to the tool's original-provider configuration.
func (a *App) toolNativeConfigPaths(tool string) (dir string, extras []string) {
	home := a.GetUserHomeDir()
	switch normalizeRemoteToolNameKind(tool) {
	case remoteToolNameClaude:
		return filepath.Join(home, ".claude"),
			[]string{
				filepath.Join(home, ".claude.json"),
				filepath.Join(home, ".claude.json.backup"),
			}
	case remoteToolNameCodex:
		return filepath.Join(home, ".codex"), nil
	case remoteToolNameOpencode:
		return filepath.Join(home, ".config", "opencode"), nil
	case remoteToolNameIFlow:
		return filepath.Join(home, ".iflow"), nil
	case remoteToolNameKilo:
		return filepath.Join(home, ".kilocode", "cli"), nil
	default:
		return filepath.Join(home, "."+strings.ToLower(tool)), nil
	}
}

// configBackupDir returns <active data dir>/config_backup/<tool>.
func (a *App) configBackupDir(tool string) string {
	return filepath.Join(a.GetDataDir(), "config_backup", strings.ToLower(tool))
}

// backupToolNativeConfig moves the tool's native config directory (and any
// legacy files) into the backup location.  If a backup already exists it is
// left untouched so we never overwrite a good backup with an empty directory.
func (a *App) backupToolNativeConfig(tool string) {
	srcDir, extras := a.toolNativeConfigPaths(tool)
	backupBase := a.configBackupDir(tool)

	// Only backup if the source directory actually exists and is non-empty.
	if info, err := os.Stat(srcDir); err == nil && info.IsDir() {
		backupDirDst := filepath.Join(backupBase, filepath.Base(srcDir))
		// Don't overwrite an existing backup -it may contain a valid login.
		if _, err := os.Stat(backupDirDst); os.IsNotExist(err) {
			os.MkdirAll(backupBase, 0755)
			if err := os.Rename(srcDir, backupDirDst); err != nil {
				// Rename can fail across filesystems; fall back to copy.
				a.copyDir(srcDir, backupDirDst)
				os.RemoveAll(srcDir)
			}
			a.log(fmt.Sprintf("[config-backup] backed up %s -> %s", srcDir, backupDirDst))
		} else {
			// Backup already exists, just remove the source.
			os.RemoveAll(srcDir)
			a.log(fmt.Sprintf("[config-backup] backup already exists for %s, removed source", tool))
		}
	}

	// Handle legacy extra files the same way.
	for _, extra := range extras {
		if _, err := os.Stat(extra); err == nil {
			backupPath := filepath.Join(backupBase, filepath.Base(extra))
			if _, err := os.Stat(backupPath); os.IsNotExist(err) {
				os.MkdirAll(backupBase, 0755)
				os.Rename(extra, backupPath)
				a.log(fmt.Sprintf("[config-backup] backed up %s", extra))
			} else {
				os.Remove(extra)
			}
		}
	}
}

// restoreToolNativeConfig restores a previously backed-up native config
// directory (and legacy files) back to their original locations.
func (a *App) restoreToolNativeConfig(tool string) {
	srcDir, extras := a.toolNativeConfigPaths(tool)
	backupBase := a.configBackupDir(tool)

	backupDirSrc := filepath.Join(backupBase, filepath.Base(srcDir))
	if info, err := os.Stat(backupDirSrc); err == nil && info.IsDir() {
		// Remove any current config that might have been written by a
		// third-party provider so the restore is clean.
		os.RemoveAll(srcDir)
		if err := os.Rename(backupDirSrc, srcDir); err != nil {
			a.copyDir(backupDirSrc, srcDir)
			os.RemoveAll(backupDirSrc)
		}
		a.log(fmt.Sprintf("[config-restore] restored %s -> %s", backupDirSrc, srcDir))
	}

	// Restore legacy extra files.
	for _, extra := range extras {
		backupPath := filepath.Join(backupBase, filepath.Base(extra))
		if _, err := os.Stat(backupPath); err == nil {
			os.Remove(extra) // remove any stale version
			os.Rename(backupPath, extra)
			a.log(fmt.Sprintf("[config-restore] restored %s", extra))
		}
	}

	// Clean up the backup directory if it's now empty.
	if entries, err := os.ReadDir(backupBase); err == nil && len(entries) == 0 {
		os.Remove(backupBase)
	}
}

// copyDir recursively copies src to dst (best-effort, used as fallback when
// os.Rename fails across filesystems).
func (a *App) copyDir(src, dst string) {
	filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode())
	})
}

func (a *App) clearOpencodeConfig() {
	a.backupToolNativeConfig("opencode")
	a.log("Cleared Opencode configuration directory (backed up)")
}
func (a *App) clearIFlowConfig() {
	a.backupToolNativeConfig("iflow")
	a.log("Cleared iFlow configuration directory (backed up)")
}
func (a *App) getKiloConfigPaths(projectDir string, instanceID string) (string, string) {
	// Use project-specific config directory with instance ID to avoid cross-contamination
	if projectDir != "" && instanceID != "" {
		dir := filepath.Join(projectDir, ".aicoder", "kilocode", "cli", instanceID)
		config := filepath.Join(dir, "config.json")
		return dir, config
	}
	// Fallback to home directory (for backward compatibility)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".kilocode", "cli")
	config := filepath.Join(dir, "config.json")
	return dir, config
}
func (a *App) clearKiloConfig() {
	a.backupToolNativeConfig("kilo")
	a.log("Cleared Kilo Code configuration file (backed up)")
}
func (a *App) clearEnvVars() {
	vars := []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "CLAUDE_CODE_MAX_OUTPUT_TOKENS",
		"MAX_THINKING_TOKENS", "API_TIMEOUT_MS",
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "WIRE_API",
		"OPENCODE_API_KEY", "OPENCODE_BASE_URL",
		"CODEBUDDY_API_KEY", "CODEBUDDY_BASE_URL", "CODEBUDDY_CODE_MAX_OUTPUT_TOKENS",
		"IFLOW_API_KEY", "IFLOW_BASE_URL",
		"KILO_API_KEY", "KILO_BASE_URL", "KILO_MODEL",
	}
	for _, v := range vars {
		os.Unsetenv(v)
	}
}

func effectiveToolWireAPI(toolName string, model corelib.ModelConfig) string {
	wireAPI := strings.TrimSpace(model.WireApi)
	if wireAPI != "" {
		return wireAPI
	}
	if strings.EqualFold(toolName, "claude") {
		trimmedURL := strings.TrimRight(strings.TrimSpace(model.ModelUrl), "/")
		if trimmedURL == "" || strings.HasSuffix(trimmedURL, "/anthropic") || strings.Contains(trimmedURL, "/anthropic/") {
			return "anthropic"
		}
		return "anthropic"
	}
	if strings.EqualFold(toolName, "codex") {
		return "responses"
	}
	return ""
}

func (a *App) syncToClaudeSettings(config corelib.AppConfig, projectDir string, instanceID string) error {
	var selectedModel *corelib.ModelConfig
	for _, m := range config.Claude.Models {
		if m.ModelName == config.Claude.CurrentModel {
			selectedModel = &m
			break
		}
	}
	if selectedModel == nil {
		return fmt.Errorf("selected model not found")
	}
	dir, settingsPath, legacyPath := a.getClaudeConfigPaths(projectDir, instanceID)
	if selectedModel.IsBuiltin {
		// Surgical cleanup: remove third-party env fields from settings.json,
		// preserving all other user state (conversations, plugins, hooks, etc.).
		if err := configfile.ClearClaudeThirdPartySettings(); err != nil {
			log.Printf("[syncToClaudeSettings] Claude: ClearClaudeThirdPartySettings error: %v", err)
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	settings := make(map[string]interface{})
	env := make(map[string]string)
	wireAPI := effectiveToolWireAPI("claude", *selectedModel)
	if strings.TrimSpace(selectedModel.WireApi) != "" && !corelib.IsAnthropicWireAPI(wireAPI) {
		return fmt.Errorf("claude provider %q must use anthropic wire_api", selectedModel.ModelName)
	}
	// Exclusively use AUTH_TOKEN for custom providers
	env["ANTHROPIC_AUTH_TOKEN"] = selectedModel.ApiKey
	env["CLAUDE_CODE_USE_COLORS"] = "true"
	env["MAX_THINKING_TOKENS"] = "31999"
	switch normalizeModelProviderKind(selectedModel.ModelName) {
	case modelProviderKimi:
		env["ANTHROPIC_BASE_URL"] = "https://api.kimi.com/coding"
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_MODEL"] = selectedModel.ModelId
	case modelProviderGLM:
		env["ANTHROPIC_BASE_URL"] = "https://open.bigmodel.cn/api/anthropic"
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_MODEL"] = selectedModel.ModelId
		settings["permissions"] = map[string]string{"defaultMode": "dontAsk"}
	case modelProviderDoubao:
		env["ANTHROPIC_BASE_URL"] = "https://ark.cn-beijing.volces.com/api/coding"
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_MODEL"] = selectedModel.ModelId
	case modelProviderXFYun:
		modelId := selectedModel.ModelId
		if modelId == "" {
			modelId = "astron-code-latest"
		}
		env["ANTHROPIC_BASE_URL"] = "https://maas-coding-api.cn-huabei-1.xf-yun.com/anthropic"
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = modelId
		env["ANTHROPIC_MODEL"] = modelId
	case modelProviderMiniMax:
		env["ANTHROPIC_BASE_URL"] = "https://api.minimaxi.com/anthropic"
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_MODEL"] = selectedModel.ModelId
		env["ANTHROPIC_SMALL_FAST_MODEL"] = selectedModel.ModelId
		env["API_TIMEOUT_MS"] = "3000000"
		env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
	case modelProviderDeepSeek:
		env["ANTHROPIC_BASE_URL"] = "https://api.deepseek.com/anthropic"
		modelId := selectedModel.ModelId
		if modelId == "" {
			modelId = "deepseek-chat"
		}
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = modelId
		env["ANTHROPIC_MODEL"] = modelId
	case modelProviderGACCode:
		env["ANTHROPIC_BASE_URL"] = "https://gaccode.com/claudecode"
		modelId := selectedModel.ModelId
		if modelId == "" {
			modelId = "sonnet"
		}
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = modelId
		env["ANTHROPIC_MODEL"] = modelId
	case modelProviderTencent:
		env["ANTHROPIC_BASE_URL"] = "https://api.lkeap.cloud.tencent.com/coding/anthropic"
		modelId := selectedModel.ModelId
		if modelId == "" {
			modelId = "glm-5"
		}
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = modelId
		env["ANTHROPIC_MODEL"] = modelId
	case modelProviderAliyun:
		env["ANTHROPIC_BASE_URL"] = "https://coding.dashscope.aliyuncs.com/apps/anthropic"
		modelId := selectedModel.ModelId
		if modelId == "" {
			modelId = "glm-5"
		}
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = modelId
		env["ANTHROPIC_MODEL"] = modelId
	case modelProviderQianfan:
		modelId := selectedModel.ModelId
		if modelId == "" {
			modelId = "qianfan-code-latest"
		}
		env["ANTHROPIC_BASE_URL"] = "https://qianfan.baidubce.com/anthropic/coding"
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = modelId
		env["ANTHROPIC_MODEL"] = modelId
		env["ANTHROPIC_SMALL_FAST_MODEL"] = modelId
		env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
		env["API_TIMEOUT_MS"] = "600000"
		settings["permissions"] = map[string][]string{
			"allow": {},
			"deny":  {},
		}
	case modelProviderCodegen:
		// CodeGen: use the configured Anthropic-compatible provider directly.
		// Normalize "auto" → "qax-codegen/Auto" since the Anthropic endpoint
		// requires the canonical model name.
		env["ANTHROPIC_BASE_URL"] = selectedModel.ModelUrl
		modelId := corelib.NormalizeCodeGenModel(selectedModel.ModelId)
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_OPUS_MODEL"] = modelId
		env["ANTHROPIC_DEFAULT_SONNET_MODEL"] = modelId
		env["ANTHROPIC_MODEL"] = modelId
	default:
		env["ANTHROPIC_BASE_URL"] = selectedModel.ModelUrl
		env["ANTHROPIC_MODEL"] = selectedModel.ModelId
	}
	settings["env"] = env
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	// Check if settings file needs update
	if existingData, err := os.ReadFile(settingsPath); err == nil {
		if bytes.Equal(existingData, data) {
			// Settings file is already up to date, skip main settings write
			// But still need to update .claude.json for API key responses
			goto updateLegacyJson
		}
	}
	if err := os.WriteFile(settingsPath, data, 0644); err != nil {
		return err
	}
	// 2. Sync to ~/.claude.json for customApiKeyResponses
updateLegacyJson:
	var claudeJson map[string]interface{}
	if jsonData, err := os.ReadFile(legacyPath); err == nil {
		json.Unmarshal(jsonData, &claudeJson)
	}
	if claudeJson == nil {
		claudeJson = make(map[string]interface{})
	}
	claudeJson["customApiKeyResponses"] = map[string]interface{}{
		"approved": []string{selectedModel.ApiKey},
		"rejected": []string{},
	}
	claudeJson["hasCompletedOnboarding"] = true
	data2, err := json.MarshalIndent(claudeJson, "", "  ")
	if err != nil {
		return err
	}
	// Check if legacy file needs update
	if existingData, err := os.ReadFile(legacyPath); err == nil {
		if bytes.Equal(existingData, data2) {
			return nil
		}
	}
	return os.WriteFile(legacyPath, data2, 0644)
}

func (a *App) syncToCodexSettings(config corelib.AppConfig, projectDir string, instanceID string) error {
	var selectedModel *corelib.ModelConfig
	for _, m := range config.Codex.Models {
		if m.ModelName == config.Codex.CurrentModel {
			selectedModel = &m
			break
		}
	}
	if selectedModel == nil {
		return fmt.Errorf("selected codex model not found")
	}
	dir, _ := a.getCodexConfigPaths(projectDir, instanceID)
	if selectedModel.IsBuiltin {
		// Surgical cleanup: remove third-party auth and provider config,
		// preserving MCP servers, profiles, and other user settings.
		if err := configfile.ClearCodexThirdPartySettingsAt(dir); err != nil {
			log.Printf("[syncToCodexSettings] Codex: ClearCodexThirdPartySettings error: %v", err)
			return err
		}
		return nil
	}
	return configfile.WriteCodexConfigAtWithClientName(
		dir,
		selectedModel.ApiKey,
		normalizedOpenAICompatibleToolBaseURL(remoteToolNameCodex.String(), *selectedModel),
		selectedModel.ModelId,
		selectedModel.ModelName,
		effectiveToolWireAPI("codex", *selectedModel),
		codeGenClientNameForModelConfig(config, *selectedModel),
	)
}

func codeGenClientNameForModelConfig(config corelib.AppConfig, selectedModel corelib.ModelConfig) string {
	if !corelib.IsCodeGenURL(selectedModel.ModelUrl) {
		return ""
	}
	if strings.TrimSpace(selectedModel.AgentType) != "" {
		return selectedModel.AgentType
	}
	modelURL := strings.TrimRight(strings.TrimSpace(selectedModel.ModelUrl), "/")
	modelName := strings.TrimSpace(selectedModel.ModelName)
	for _, provider := range config.MaclawLLMProviders {
		providerURL := strings.TrimRight(strings.TrimSpace(provider.URL), "/")
		providerName := strings.TrimSpace(provider.Name)
		if !corelib.IsCodeGenURL(providerURL) && !strings.EqualFold(providerName, codegenProviderName) {
			continue
		}
		if strings.EqualFold(providerURL, modelURL) || strings.EqualFold(providerName, modelName) {
			return provider.UserAgent()
		}
	}
	return corelib.CodeGenClientName
}

func openAICompatibleToolUserAgent(toolName string, model corelib.ModelConfig) string {
	if agent := strings.TrimSpace(model.AgentType); agent != "" {
		return agent
	}
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case remoteToolNameKilo.String():
		return "Kilo Code"
	case remoteToolNameOpencode.String(), remoteToolNameCodex.String(), remoteToolNameIFlow.String(), remoteToolNameCodeBuddy.String():
		return "OpenCode"
	default:
		return "OpenCode"
	}
}

func normalizedOpenAICompatibleToolBaseURL(toolName string, model corelib.ModelConfig) string {
	return strings.TrimRight(corelib.NormalizeGLMCodingPlanOpenAIBaseURL(strings.TrimSpace(model.ModelUrl), openAICompatibleToolUserAgent(toolName, model)), "/")
}

func (a *App) syncToOpencodeSettings(config corelib.AppConfig, projectDir string, instanceID string) error {
	var selectedModel *corelib.ModelConfig
	for _, m := range config.Opencode.Models {
		if m.ModelName == config.Opencode.CurrentModel {
			selectedModel = &m
			break
		}
	}
	if selectedModel == nil {
		return fmt.Errorf("selected opencode model not found")
	}
	dir, configPath := a.getOpencodeConfigPaths(projectDir, instanceID)
	if selectedModel.IsBuiltin {
		a.clearOpencodeConfig()
		return nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	baseUrl := normalizedOpenAICompatibleToolBaseURL(remoteToolNameOpencode.String(), *selectedModel)
	modelId := selectedModel.ModelId
	providerKind := normalizeModelProviderKind(selectedModel.ModelName)
	providerName := strings.TrimSpace(selectedModel.ModelName)
	if providerName == "" && providerKind != modelProviderUnknown {
		providerName = string(providerKind)
	}
	// Fallback logic for Opencode (align with Codex providers)
	if modelId == "" {
		switch providerKind {
		case modelProviderDeepSeek:
			modelId = "deepseek-chat"
			if baseUrl == "" {
				baseUrl = "https://api.deepseek.com/v1"
			}
		case modelProviderGLM:
			modelId = "GLM-5.2"
			if baseUrl == "" {
				baseUrl = "https://open.bigmodel.cn/api/coding/paas/v4"
			}
		case modelProviderDoubao:
			modelId = "doubao-seed-code-preview-latest"
			if baseUrl == "" {
				baseUrl = "https://ark.cn-beijing.volces.com/api/coding/v3"
			}
		case modelProviderXFYun:
			modelId = "astron-code-latest"
			if baseUrl == "" {
				baseUrl = "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2"
			}
		case modelProviderKimi:
			modelId = "kimi-for-coding"
			if baseUrl == "" {
				baseUrl = "https://api.kimi.com/coding/v1"
			}
		case modelProviderMiniMax:
			modelId = "MiniMax-M2.1"
			if baseUrl == "" {
				baseUrl = "https://api.minimaxi.com/v1"
			}
		case modelProviderAliyun:
			modelId = "glm-5"
			if baseUrl == "" {
				baseUrl = "https://coding.dashscope.aliyuncs.com/apps/anthropic/v1"
			}
		case modelProviderTencent:
			modelId = "glm-5"
			if baseUrl == "" {
				baseUrl = "https://api.lkeap.cloud.tencent.com/coding/v3"
			}
		default:
			modelId = "opencode-1.0"
			if baseUrl == "" {
				baseUrl = "https://api.aicodemirror.com/api/opencode/v1"
			}
		}
	}
	// Build the JSON structure
	opencodeJson := map[string]interface{}{
		"$schema": "https://opencode.ai/config.json",
		"provider": map[string]interface{}{
			"myprovider": map[string]interface{}{
				"npm":  "@ai-sdk/openai-compatible",
				"name": providerName,
				"options": map[string]interface{}{
					"baseURL":   baseUrl,
					"apiKey":    selectedModel.ApiKey,
					"maxTokens": 8192,
				},
				"models": map[string]interface{}{
					modelId: map[string]interface{}{
						"name": modelId,
						"limit": map[string]interface{}{
							"context": 8192,
							"output":  8192,
						},
					},
				},
			},
		},
	}
	data, err := json.MarshalIndent(opencodeJson, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath, data, 0644)
}
func (a *App) syncToIFlowSettings(config corelib.AppConfig, projectDir string, instanceID string) error {
	var selectedModel *corelib.ModelConfig
	for _, m := range config.IFlow.Models {
		if m.ModelName == config.IFlow.CurrentModel {
			selectedModel = &m
			break
		}
	}
	if selectedModel == nil {
		return fmt.Errorf("selected iflow model not found")
	}
	dir, configPath := a.getIFlowConfigPaths(projectDir, instanceID)
	if selectedModel.IsBuiltin {
		a.clearIFlowConfig()
		return nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	// Prepare defaults
	baseUrl := normalizedOpenAICompatibleToolBaseURL(remoteToolNameIFlow.String(), *selectedModel)
	modelId := selectedModel.ModelId
	providerKind := normalizeModelProviderKind(selectedModel.ModelName)
	// Fallback logic for iFlow (align with Codex providers)
	if modelId == "" {
		switch providerKind {
		case modelProviderDeepSeek:
			modelId = "deepseek-chat"
			if baseUrl == "" {
				baseUrl = "https://api.deepseek.com/v1"
			}
		case modelProviderGLM:
			modelId = "GLM-5.2"
			if baseUrl == "" {
				baseUrl = "https://open.bigmodel.cn/api/coding/paas/v4"
			}
		case modelProviderDoubao:
			modelId = "doubao-seed-code-preview-latest"
			if baseUrl == "" {
				baseUrl = "https://ark.cn-beijing.volces.com/api/coding/v3"
			}
		case modelProviderKimi:
			modelId = "kimi-for-coding"
			if baseUrl == "" {
				baseUrl = "https://api.kimi.com/coding/v1"
			}
		case modelProviderMiniMax:
			modelId = "MiniMax-M2.1"
			if baseUrl == "" {
				baseUrl = "https://api.minimaxi.com/v1"
			}
		case modelProviderAliyun:
			modelId = "glm-5"
			if baseUrl == "" {
				baseUrl = "https://coding.dashscope.aliyuncs.com/apps/anthropic/v1"
			}
		case modelProviderTencent:
			modelId = "glm-5"
			if baseUrl == "" {
				baseUrl = "https://api.lkeap.cloud.tencent.com/coding/v3"
			}
		default:
			modelId = "gpt-4o"
		}
	}
	// Build the JSON structure for settings.json
	settings := map[string]string{
		"selectedAuthType": "openai-compatible",
		"apiKey":           selectedModel.ApiKey,
		"baseUrl":          baseUrl,
		"modelName":        modelId,
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath, data, 0644)
}
func (a *App) syncToKiloSettings(config corelib.AppConfig, projectDir string, instanceID string) error {
	var selectedModel *corelib.ModelConfig
	for _, m := range config.Kilo.Models {
		if m.ModelName == config.Kilo.CurrentModel {
			selectedModel = &m
			break
		}
	}
	if selectedModel == nil {
		return fmt.Errorf("selected kilo model not found")
	}
	dir, configPath := a.getKiloConfigPaths(projectDir, instanceID)
	if selectedModel.IsBuiltin {
		a.clearKiloConfig()
		return nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	// Read existing config if it exists
	var kiloConfig map[string]interface{}
	existingData, err := os.ReadFile(configPath)
	if err == nil {
		// File exists, parse it
		if err := json.Unmarshal(existingData, &kiloConfig); err != nil {
			// If parsing fails, create new config
			kiloConfig = make(map[string]interface{})
		}
	} else {
		// File doesn't exist, create new config
		kiloConfig = make(map[string]interface{})
	}
	// Prepare provider configuration
	baseUrl := normalizedOpenAICompatibleToolBaseURL(remoteToolNameKilo.String(), *selectedModel)
	modelId := selectedModel.ModelId
	providerKind := normalizeModelProviderKind(selectedModel.ModelName)
	// Fallback logic for common providers
	if modelId == "" {
		switch providerKind {
		case modelProviderDeepSeek:
			modelId = "deepseek-chat"
			if baseUrl == "" {
				baseUrl = "https://api.deepseek.com/v1"
			}
		case modelProviderGLM:
			modelId = "GLM-5.2"
			if baseUrl == "" {
				baseUrl = "https://open.bigmodel.cn/api/coding/paas/v4"
			}
		case modelProviderDoubao:
			modelId = "doubao-seed-code-preview-latest"
			if baseUrl == "" {
				baseUrl = "https://ark.cn-beijing.volces.com/api/coding/v3"
			}
		case modelProviderKimi:
			modelId = "kimi-for-coding"
			if baseUrl == "" {
				baseUrl = "https://api.kimi.com/coding/v1"
			}
		case modelProviderMiniMax:
			modelId = "MiniMax-M2.1"
			if baseUrl == "" {
				baseUrl = "https://api.minimaxi.com/v1"
			}
		case modelProviderXiaomi:
			modelId = "mimo-v2-flash"
			if baseUrl == "" {
				baseUrl = "https://api.xiaomimimo.com/v1"
			}
		case modelProviderAliyun:
			modelId = "glm-5"
			if baseUrl == "" {
				baseUrl = "https://coding.dashscope.aliyuncs.com/apps/anthropic/v1"
			}
		default:
			modelId = "gpt-4o"
		}
	}
	// Build provider object
	provider := map[string]interface{}{
		"id":            "default",
		"provider":      "openai",
		"openAiApiKey":  selectedModel.ApiKey,
		"openAiModelId": modelId,
		"openAiBaseUrl": baseUrl,
	}
	// Update providers array
	kiloConfig["providers"] = []interface{}{provider}
	// Write config file
	data, err := json.MarshalIndent(kiloConfig, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath, data, 0644)
}

func (a *App) syncToCodeBuddySettings(config corelib.AppConfig, projectPath string) error {
	if projectPath == "" {
		projectPath = a.GetCurrentProjectPath()
	}
	if projectPath == "" {
		return nil
	}
	cbDir := filepath.Join(projectPath, ".codebuddy")
	if err := os.MkdirAll(cbDir, 0755); err != nil {
		return err
	}
	cbFilePath := filepath.Join(cbDir, "models.json")
	var cbModels []corelib.CodeBuddyModel
	var availableModelIds []string
	for _, m := range config.CodeBuddy.Models {
		// Only sync the currently selected model
		if m.ModelName != config.CodeBuddy.CurrentModel {
			continue
		}
		if m.IsBuiltin {
			continue
		}
		vendor := strings.ToLower(m.ModelName)
		vendorKind := normalizeModelProviderKind(m.ModelName)
		idStr := m.ModelId
		if idStr == "" {
			switch vendorKind {
			case modelProviderDeepSeek:
				idStr = "deepseek-chat"
			case modelProviderGLM:
				idStr = "GLM-5.2"
			case modelProviderDoubao:
				idStr = "doubao-seed-code-preview-latest"
			case modelProviderKimi:
				idStr = "kimi-for-coding"
			case modelProviderMiniMax:
				idStr = "MiniMax-M2.1"
			default:
				idStr = vendor + "-model"
			}
		}
		modelIds := strings.Split(idStr, ",")
		modelUrl := strings.TrimSpace(m.ModelUrl)
		if modelUrl != "" {
			modelUrl = llmcompat.BuildOpenAIChatCompletionsEndpoint(corelib.NormalizeGLMCodingPlanOpenAIBaseURL(modelUrl, openAICompatibleToolUserAgent(remoteToolNameCodeBuddy.String(), m)))
		}
		for _, id := range modelIds {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			availableModelIds = append(availableModelIds, id)
			cbModels = append(cbModels, corelib.CodeBuddyModel{
				Id:               id,
				Name:             id,
				Vendor:           vendor,
				ApiKey:           m.ApiKey,
				MaxInputTokens:   200000,
				MaxOutputTokens:  8192,
				Url:              modelUrl,
				SupportsToolCall: true,
				SupportsImages:   true,
			})
		}
	}
	cbConfig := corelib.CodeBuddyFileConfig{
		Models:          cbModels,
		AvailableModels: availableModelIds,
	}
	data, err := json.MarshalIndent(cbConfig, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cbFilePath, data, 0644)
}
func getBaseUrl(selectedModel *corelib.ModelConfig) string {
	// If user provided a URL for the selected model, always prefer it.
	if selectedModel.ModelUrl != "" {
		return selectedModel.ModelUrl
	}
	// Otherwise, fall back to hardcoded defaults for known providers that have them.
	baseUrl := "" // Default to empty string
	switch normalizeModelProviderKind(selectedModel.ModelName) {
	case modelProviderKimi:
		baseUrl = "https://api.kimi.com/coding"
	case modelProviderGLM:
		baseUrl = "https://open.bigmodel.cn/api/anthropic"
	case modelProviderDoubao:
		baseUrl = "https://ark.cn-beijing.volces.com/api/coding"
	case modelProviderXFYun:
		baseUrl = "https://maas-coding-api.cn-huabei-1.xf-yun.com/anthropic"
	case modelProviderMiniMax:
		baseUrl = "https://api.minimaxi.com/anthropic"
	case modelProviderDeepSeek:
		baseUrl = "https://api.deepseek.com/anthropic"
	case modelProviderGACCode:
		baseUrl = "https://gaccode.com/claudecode"
	case modelProviderQianfan:
		baseUrl = "https://qianfan.baidubce.com/anthropic/coding"
	}
	return baseUrl
}
func (a *App) LaunchTool(toolName string, yoloMode bool, adminMode bool, pythonProject bool, pythonEnv string, projectDir string, useProxy bool) error {
	return errExternalProgrammingToolsDisabled()
}

func (a *App) launchToolRemoteSession(
	toolName string,
	config corelib.AppConfig,
	yoloMode, adminMode bool,
	pythonEnv, projectDir string,
	useProxy bool,
	launchToolKind remoteToolNameKind,
) error {
	return errExternalProgrammingToolsDisabled()
}
func (a *App) log(message string) {
	if a.IsInitMode {
		fmt.Println(message)
	}
	if a.ctx != nil {
		a.emitEvent("env-log", message)
	}
}

// writeWorkdirReadySidecar records download/workdir binding outside the filtered
// maclaw.log stream so operators and verify scripts always have a signal.
// It also appends one line directly to maclaw.log (bypassing detailAwareLogWriter)
// because some production builds were observed to drop the standard log.Printf
// for this exact startup section while still executing the following statements.
func writeWorkdirReadySidecar(configured, effective, skillTemp string) {
	dir := corelib.MaclawLogsDir()
	_ = os.MkdirAll(dir, 0o755)
	now := time.Now()
	body := fmt.Sprintf("%s download_file=builtin configured_wd=%q effective_wd=%q skill_temp=%q\n",
		now.Format(time.RFC3339),
		strings.TrimSpace(configured),
		strings.TrimSpace(effective),
		strings.TrimSpace(skillTemp),
	)
	path := filepath.Join(dir, "workdir_ready.txt")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		log.Printf("[startup] warn: write workdir_ready sidecar failed path=%q err=%v", path, err)
	}
	// Unfiltered append — must stay visible even when log detail filter drops lines.
	logLine := fmt.Sprintf("%s workdir_ready.go:0: [startup] workdir ready err=none download_file=builtin configured_wd=%q effective_wd=%q skill_temp=%q\n",
		now.Format("2006/01/02 15:04:05"),
		strings.TrimSpace(configured),
		strings.TrimSpace(effective),
		strings.TrimSpace(skillTemp),
	)
	if f, err := os.OpenFile(filepath.Join(dir, "maclaw.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString(logLine)
		_ = f.Close()
	}
}

func (a *App) logStoragePaths(stage string, config *corelib.AppConfig) {
	cwd, cwdErr := os.Getwd()
	if cwdErr != nil {
		cwd = "<error:" + cwdErr.Error() + ">"
	}
	exe, exeErr := os.Executable()
	if exeErr != nil {
		exe = "<error:" + exeErr.Error() + ">"
	}
	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		home = "<error:" + homeErr.Error() + ">"
	}
	configPath, configErr := a.getConfigPath()
	if configErr != nil {
		configPath = "<error:" + configErr.Error() + ">"
	}
	configuredDataDir := ""
	configuredWorkingDir := ""
	if config != nil {
		configuredDataDir = strings.TrimSpace(config.DataDir)
		configuredWorkingDir = strings.TrimSpace(config.WorkingDirectory)
	}
	baseDir := a.getMaclawBaseDir()
	dataDir := a.GetDataDir()
	conversationPath := filepath.Join(dataDir, "ai_assistant_conversation.json")
	confirmationPath := filepath.Join(dataDir, "ai_assistant_confirmation.json")
	uiStatePath := filepath.Join(dataDir, "ai_assistant_ui_state.db")
	log.Printf("[paths] stage=%s cwd=%q exe=%q home=%q config_path=%q base_dir=%q data_dir=%q ai_conversation=%q ai_confirmation=%q ai_ui_state=%q configured_data_dir=%q configured_working_dir=%q",
		stage, cwd, exe, home, configPath, baseDir, dataDir, conversationPath, confirmationPath, uiStatePath, configuredDataDir, configuredWorkingDir)
}

func (a *App) getConfigPath() (string, error) {
	if a.testHomeDir != "" {
		return filepath.Join(a.testHomeDir, ".maclaw", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".maclaw", "config.json"), nil
}

func (a *App) configStoreForPath(path string) *config.SQLiteStore {
	a.configStoreMu.Lock()
	defer a.configStoreMu.Unlock()
	if a.configStore == nil || a.configStoreJSONPath != path {
		a.configStore = config.NewSQLiteStore(filepath.Dir(path))
		a.configStoreJSONPath = path
	}
	return a.configStore
}

func (a *App) getConfigDBPath() (string, error) {
	path, err := a.getConfigPath()
	if err != nil {
		return "", err
	}
	return config.ConfigDBPathForJSON(path), nil
}

func (a *App) migrateLegacyConfigLocked(path string) error {
	if _, err := os.Stat(config.ConfigDBPathForJSON(path)); err == nil {
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	home := a.GetUserHomeDir()
	oldPath := filepath.Join(home, ".aicoder_config.json")
	data, err := os.ReadFile(oldPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	data = sanitizeLegacyCodingToolSelection(data)
	return configfile.AtomicWrite(path, data)
}

func sanitizeLegacyCodingToolSelection(data []byte) []byte {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return data
	}
	changed := false
	if tool, ok := raw["active_tool"].(string); ok {
		if normalized, valid := normalizeCodingToolSelection(tool); valid {
			if normalized != tool {
				raw["active_tool"] = normalized
				changed = true
			}
		} else {
			raw["active_tool"] = "claude"
			changed = true
		}
	}
	if tool, ok := raw["default_tool"].(string); ok && strings.TrimSpace(tool) != "" {
		if normalized, valid := normalizeCodingToolSelection(tool); valid {
			if normalized != tool {
				raw["default_tool"] = normalized
				changed = true
			}
		} else {
			raw["default_tool"] = "claude"
			changed = true
		}
	}
	if !changed {
		return data
	}
	out, err := json.Marshal(raw)
	if err != nil {
		return data
	}
	return out
}

// LoadConfig returns the current app config. All access goes through the
// unified config transaction protocol in config_txn.go (read snapshot +
// runConfigPostUnlock). Callers must not take configMu themselves for reads.
func (a *App) LoadConfig() (corelib.AppConfig, error) {
	return a.loadConfigSnapshot()
}

// getConfigForMutationLocked returns a working copy for in-memory mutation.
// Prefer the write-side configCache (full, including skills) under configMu so
// token patches do not reassemble skills from a separate snap incorrectly.
// The returned value owns its slices/maps (cloneAppConfigForMutation).
func (a *App) getConfigForMutationLocked() (corelib.AppConfig, error) {
	if a.configCacheValid {
		if a.configCacheMatchesDisk() {
			return cloneAppConfigForMutation(a.configCache), nil
		}
		a.invalidateConfigCacheLocked()
	}
	cfg, err := a.loadConfigLocked()
	if err != nil {
		return corelib.AppConfig{}, err
	}
	return cloneAppConfigForMutation(cfg), nil
}

// LoadConfigForUI is the frontend-facing config load. Same as LoadConfig but
// omits NLSkills (UI uses ListNLSkills) to shrink Wails JSON payloads.
func (a *App) LoadConfigForUI() (corelib.AppConfig, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return cfg, err
	}
	cfg.NLSkills = nil
	return cfg, nil
}

// commitConfigToDisk persists config after an in-memory mutation. Prefer the
// latest published snapshot so concurrent PatchConfig coalesces to last
// mutation; fall back to the caller snapshot if the cache was invalidated.
// Disk I/O is serialized inside saveToPath (configDiskMu).
func (a *App) commitConfigToDisk(path string, fallback corelib.AppConfig) error {
	toWrite := fallback
	if cfg, ok := a.publishedConfig(); ok {
		toWrite = cfg
	}
	err := a.saveToPath(path, toWrite)
	if err == nil {
		// Any successful full write satisfies deferred bootstrap/pet persists.
		a.pendingConfigDiskWrite.Store(false)
	}
	return err
}

// applyDataDirFromConfigLocked updates the effective data dir under configMu.
// When the path changes it only sets pendingDataDirReset — never tear down
// stores here. Call drainPendingDataDirReset after releasing configMu.
func (a *App) applyDataDirFromConfigLocked(config corelib.AppConfig) (dataDirChanged bool) {
	if a == nil {
		return false
	}
	oldBase := a.getMaclawBaseDir()
	var newBase string
	if strings.TrimSpace(a.testHomeDir) != "" && strings.TrimSpace(config.DataDir) == "" {
		newBase = filepath.Join(a.testHomeDir, ".maclaw")
		corelib.SetMaclawBaseDir(newBase)
	} else {
		corelib.SetMaclawBaseDirFromConfig(config.DataDir)
		newBase = corelib.MaclawBaseDir()
	}
	oldDataDir := filepath.Join(filepath.Clean(oldBase), "data")
	if current, ok := a.codingAuthorizationDataDir.Load().(string); !ok || strings.TrimSpace(current) == "" {
		a.codingAuthorizationDataDir.Store(oldDataDir)
	}
	a.effectiveBaseDir.Store(newBase)
	changed := strings.TrimSpace(oldBase) != "" && !sameCodingDataDirPath(oldBase, newBase)
	if changed {
		if current, ok := a.codingAuthorizationDataDir.Load().(string); ok && strings.TrimSpace(current) != "" {
			a.pendingDataDirMigrationSource.Store(filepath.Clean(current))
		} else {
			a.pendingDataDirMigrationSource.Store(oldDataDir)
		}
		a.pendingDataDirReset.Store(true)
	}
	return changed
}

// drainPendingDataDirReset runs path-bound store teardown if a prior locked
// apply flagged a data-dir change. Safe and idempotent; never call under configMu.
func (a *App) drainPendingDataDirReset() {
	if a == nil || !a.pendingDataDirReset.Load() {
		return
	}
	a.dataDirResetMu.Lock()
	defer a.dataDirResetMu.Unlock()
	// Keep draining inside the serialization lock. If another data-dir change
	// is published while this reset is running, performing it here uses the
	// newest effective directory and prevents a queued duplicate drain from
	// tearing down stores a second time for a transition already coalesced.
	for a.pendingDataDirReset.CompareAndSwap(true, false) {
		a.resetPathBoundStateForDataDirChange()
	}
}

// drainPendingConfigDiskWrite persists a config snapshot that was prepared
// under configMu (bootstrap / migration / pet sanitize) without holding the
// lock across storage writes. Never call under configMu.
func (a *App) drainPendingConfigDiskWrite(cfg corelib.AppConfig) {
	if a == nil || !a.pendingConfigDiskWrite.CompareAndSwap(true, false) {
		return
	}
	path, err := a.getConfigPath()
	if err != nil {
		a.pendingConfigDiskWrite.Store(true)
		log.Printf("[config] deferred_disk_write get_path_failed err=%v", err)
		return
	}
	if err := a.commitConfigToDisk(path, cfg); err != nil {
		a.pendingConfigDiskWrite.Store(true)
		log.Printf("[config] deferred_disk_write failed err=%v", err)
		return
	}
	log.Printf("[config] deferred_disk_write ok variant=%q", cfg.PetVariant)
}

// sshHostEntries returns configured SSH hosts for form option injection.
// Never returns passwords to callers that only need profile metadata.
func (a *App) sshHostEntries() []corelib.SSHHostEntry {
	if a == nil {
		return nil
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil
	}
	if len(cfg.SSHHosts) == 0 {
		return nil
	}
	out := make([]corelib.SSHHostEntry, len(cfg.SSHHosts))
	copy(out, cfg.SSHHosts)
	// Strip secrets so form helpers cannot accidentally persist them.
	for i := range out {
		out[i].Password = ""
		out[i].Passphrase = ""
	}
	return out
}

func (a *App) invalidateConfigCacheLocked() {
	a.configSnap.Store(nil)
	a.nlSkillsSnap.Store(nil)
	a.configFileState.Store(nil)
	a.configCache = corelib.AppConfig{}
	a.configCacheValid = false
}

func (a *App) loadConfigLocked() (corelib.AppConfig, error) {
	start := time.Now()
	log.Printf("[config] LoadConfig:start")

	path, err := a.getConfigPath()
	if err != nil {
		log.Printf("[config] LoadConfig:get_path_failed after=%s err=%v", time.Since(start), err)
		return corelib.AppConfig{}, err
	}
	log.Printf("[config] LoadConfig:path=%q", path)
	if err := a.migrateLegacyConfigLocked(path); err != nil {
		log.Printf("[config] LoadConfig:migrate_failed after=%s err=%v", time.Since(start), err)
		return corelib.AppConfig{}, err
	}
	configStore := a.configStoreForPath(path)
	readPath := configStore.StoragePath()
	// Helper for default models
	defaultClaudeModels := []corelib.ModelConfig{
		{ModelName: "Original", ModelId: "", ModelUrl: "", ApiKey: "", IsBuiltin: true},
		{ModelName: "GLM", ModelId: "glm-4.7", ModelUrl: "https://open.bigmodel.cn/api/anthropic", ApiKey: ""},
		{ModelName: "Kimi", ModelId: "kimi-k2-thinking", ModelUrl: "https://api.kimi.com/coding", ApiKey: ""},
		{ModelName: "Doubao", ModelId: "doubao-seed-code-preview-latest", ModelUrl: "https://ark.cn-beijing.volces.com/api/coding", ApiKey: ""},
		{ModelName: "iFlytek", ModelId: "astron-code-latest", ModelUrl: "https://maas-coding-api.cn-huabei-1.xf-yun.com/anthropic", ApiKey: "", HasSubscription: true},
		{ModelName: "MiniMax", ModelId: "MiniMax-M2.1", ModelUrl: "https://api.minimaxi.com/anthropic", ApiKey: ""},
		{ModelName: "DeepSeek", ModelId: "deepseek-chat", ModelUrl: "https://api.deepseek.com/anthropic", ApiKey: ""},
		{ModelName: "Baidu Qianfan", ModelId: "qianfan-code-latest", ModelUrl: "https://qianfan.baidubce.com/anthropic/coding", ApiKey: "", HasSubscription: true},
		{ModelName: "Tencent Cloud", ModelId: "glm-5", ModelUrl: "https://api.lkeap.cloud.tencent.com/coding/anthropic", ApiKey: "", HasSubscription: true},
		{ModelName: "Moore Threads", ModelId: "GLM-4.7", ModelUrl: "https://coding-plan-endpoint.kuaecloud.net", ApiKey: "", HasSubscription: true},
		{ModelName: "Kuaishou", ModelId: "kat-coder-pro-v1", ModelUrl: "https://wanqing.streamlakeapi.com/api/gateway/coding/kat-coder-pro-v1/claude-code-proxy", ApiKey: "", HasSubscription: true},
		{ModelName: "Aliyun", ModelId: "glm-5", ModelUrl: "https://coding.dashscope.aliyuncs.com/apps/anthropic", ApiKey: "", HasSubscription: true},
		{ModelName: "Custom", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom1", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom2", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom3", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom4", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom5", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
	}
	defaultCodexModels := []corelib.ModelConfig{
		{ModelName: "Original", ModelId: "", ModelUrl: "", ApiKey: "", IsBuiltin: true},
		{ModelName: "DeepSeek", ModelId: "deepseek-chat", ModelUrl: "https://api.deepseek.com/v1", ApiKey: "", WireApi: "responses"},
		{ModelName: "GLM", ModelId: "GLM-5.2", ModelUrl: "https://open.bigmodel.cn/api/coding/paas/v4", ApiKey: "", WireApi: "responses"},
		{ModelName: "Doubao", ModelId: "doubao-seed-code-preview-latest", ModelUrl: "https://ark.cn-beijing.volces.com/api/coding/v3", ApiKey: "", WireApi: "responses"},
		{ModelName: "iFlytek", ModelId: "astron-code-latest", ModelUrl: "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", ApiKey: "", WireApi: "responses", HasSubscription: true},
		{ModelName: "Kimi", ModelId: "kimi-for-coding", ModelUrl: "https://api.kimi.com/coding/v1", ApiKey: "", WireApi: "responses"},
		{ModelName: "MiniMax", ModelId: "MiniMax-M2.1", ModelUrl: "https://api.minimaxi.com/v1", ApiKey: "", WireApi: "responses"},
		{ModelName: "Tencent Cloud", ModelId: "glm-5", ModelUrl: "https://api.lkeap.cloud.tencent.com/coding/v3", ApiKey: "", WireApi: "responses", HasSubscription: true},
		{ModelName: "Moore Threads", ModelId: "GLM-4.7", ModelUrl: "https://coding-plan-endpoint.kuaecloud.net/v1", ApiKey: "", WireApi: "responses", HasSubscription: true},
		{ModelName: "Kuaishou", ModelId: "kat-coder-pro-v1", ModelUrl: "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", ApiKey: "", WireApi: "responses", HasSubscription: true},
		{ModelName: "Custom", ModelId: "", ModelUrl: "", ApiKey: "", WireApi: "responses", IsCustom: true},
		{ModelName: "Custom1", ModelId: "", ModelUrl: "", ApiKey: "", WireApi: "responses", IsCustom: true},
		{ModelName: "Custom2", ModelId: "", ModelUrl: "", ApiKey: "", WireApi: "responses", IsCustom: true},
		{ModelName: "Custom3", ModelId: "", ModelUrl: "", ApiKey: "", WireApi: "responses", IsCustom: true},
		{ModelName: "Custom4", ModelId: "", ModelUrl: "", ApiKey: "", WireApi: "responses", IsCustom: true},
		{ModelName: "Custom5", ModelId: "", ModelUrl: "", ApiKey: "", WireApi: "responses", IsCustom: true},
	}
	defaultOpencodeModels := []corelib.ModelConfig{
		{ModelName: "Original", ModelId: "", ModelUrl: "", ApiKey: "", IsBuiltin: true},
		{ModelName: "DeepSeek", ModelId: "deepseek-chat", ModelUrl: "https://api.deepseek.com/v1", ApiKey: ""},
		{ModelName: "GLM", ModelId: "GLM-5.2", ModelUrl: "https://open.bigmodel.cn/api/coding/paas/v4", ApiKey: ""},
		{ModelName: "Doubao", ModelId: "doubao-seed-code-preview-latest", ModelUrl: "https://ark.cn-beijing.volces.com/api/coding/v3", ApiKey: ""},
		{ModelName: "iFlytek", ModelId: "astron-code-latest", ModelUrl: "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", ApiKey: "", HasSubscription: true},
		{ModelName: "Kimi", ModelId: "kimi-for-coding", ModelUrl: "https://api.kimi.com/coding/v1", ApiKey: ""},
		{ModelName: "MiniMax", ModelId: "MiniMax-M2.1", ModelUrl: "https://api.minimaxi.com/v1", ApiKey: ""},
		{ModelName: "Tencent Cloud", ModelId: "glm-5", ModelUrl: "https://api.lkeap.cloud.tencent.com/coding/v3", ApiKey: "", HasSubscription: true},
		{ModelName: "Moore Threads", ModelId: "GLM-4.7", ModelUrl: "https://coding-plan-endpoint.kuaecloud.net/v1", ApiKey: "", HasSubscription: true},
		{ModelName: "Kuaishou", ModelId: "kat-coder-pro-v1", ModelUrl: "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", ApiKey: "", HasSubscription: true},
		{ModelName: "Custom", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom1", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom2", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom3", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom4", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom5", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
	}
	defaultIFlowModels := []corelib.ModelConfig{
		{ModelName: "Original", ModelId: "", ModelUrl: "", ApiKey: "", IsBuiltin: true},
		{ModelName: "DeepSeek", ModelId: "deepseek-chat", ModelUrl: "https://api.deepseek.com/v1", ApiKey: ""},
		{ModelName: "GLM", ModelId: "GLM-5.2", ModelUrl: "https://open.bigmodel.cn/api/coding/paas/v4", ApiKey: ""},
		{ModelName: "Doubao", ModelId: "doubao-seed-code-preview-latest", ModelUrl: "https://ark.cn-beijing.volces.com/api/coding/v3", ApiKey: ""},
		{ModelName: "iFlytek", ModelId: "astron-code-latest", ModelUrl: "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", ApiKey: "", HasSubscription: true},
		{ModelName: "Kimi", ModelId: "kimi-for-coding", ModelUrl: "https://api.kimi.com/coding/v1", ApiKey: ""},
		{ModelName: "MiniMax", ModelId: "MiniMax-M2.1", ModelUrl: "https://api.minimaxi.com/v1", ApiKey: ""},
		{ModelName: "XiaoMi", ModelId: "mimo-v2-flash", ModelUrl: "https://api.xiaomimimo.com/v1", ApiKey: ""},
		{ModelName: "Tencent Cloud", ModelId: "glm-5", ModelUrl: "https://api.lkeap.cloud.tencent.com/coding/v3", ApiKey: "", HasSubscription: true},
		{ModelName: "Moore Threads", ModelId: "GLM-4.7", ModelUrl: "https://coding-plan-endpoint.kuaecloud.net/v1", ApiKey: "", HasSubscription: true},
		{ModelName: "Kuaishou", ModelId: "kat-coder-pro-v1", ModelUrl: "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", ApiKey: "", HasSubscription: true},
		{ModelName: "Custom", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom1", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
	}
	defaultKiloModels := []corelib.ModelConfig{
		{ModelName: "Original", ModelId: "", ModelUrl: "", ApiKey: "", IsBuiltin: true},
		{ModelName: "DeepSeek", ModelId: "deepseek-chat", ModelUrl: "https://api.deepseek.com/v1", ApiKey: ""},
		{ModelName: "GLM", ModelId: "GLM-5.2", ModelUrl: "https://open.bigmodel.cn/api/coding/paas/v4", ApiKey: ""},
		{ModelName: "Doubao", ModelId: "doubao-seed-code-preview-latest", ModelUrl: "https://ark.cn-beijing.volces.com/api/coding/v3", ApiKey: ""},
		{ModelName: "iFlytek", ModelId: "astron-code-latest", ModelUrl: "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", ApiKey: "", HasSubscription: true},
		{ModelName: "Kimi", ModelId: "kimi-for-coding", ModelUrl: "https://api.kimi.com/coding/v1", ApiKey: ""},
		{ModelName: "MiniMax", ModelId: "MiniMax-M2.1", ModelUrl: "https://api.minimaxi.com/v1", ApiKey: ""},
		{ModelName: "XiaoMi", ModelId: "mimo-v2-flash", ModelUrl: "https://api.xiaomimimo.com/v1", ApiKey: ""},
		{ModelName: "Tencent Cloud", ModelId: "glm-5", ModelUrl: "https://api.lkeap.cloud.tencent.com/coding/v3", ApiKey: "", HasSubscription: true},
		{ModelName: "Moore Threads", ModelId: "GLM-4.7", ModelUrl: "https://coding-plan-endpoint.kuaecloud.net/v1", ApiKey: "", HasSubscription: true},
		{ModelName: "Kuaishou", ModelId: "kat-coder-pro-v1", ModelUrl: "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", ApiKey: "", HasSubscription: true},
		{ModelName: "Custom", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom1", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom2", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom3", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom4", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
		{ModelName: "Custom5", ModelId: "", ModelUrl: "", ApiKey: "", IsCustom: true},
	}
	configFileInfo, statErr := os.Stat(readPath)
	if os.IsNotExist(statErr) {
		// Check for old config file for migration
		home, _ := os.UserHomeDir()
		oldPath := filepath.Join(home, ".claude_model_config.json")
		if _, err := os.Stat(oldPath); err == nil {
			// Migrate old config
			data, err := os.ReadFile(oldPath)
			if err == nil {
				var oldConfig struct {
					CurrentModel string                  `json:"current_model"`
					Models       []corelib.ModelConfig   `json:"models"`
					Projects     []corelib.ProjectConfig `json:"projects"`
					CurrentProj  string                  `json:"current_project"`
				}
				if err := json.Unmarshal(data, &oldConfig); err == nil {
					// Start from AppConfigDefaults so any new default-true fields
					// are automatically inherited — no manual sync required.
					config := corelib.AppConfigDefaults()
					config.Claude = corelib.ToolConfig{
						CurrentModel: oldConfig.CurrentModel,
						Models:       oldConfig.Models,
					}
					config.Codex = corelib.ToolConfig{
						CurrentModel: "Codex",
						Models:       defaultCodexModels,
					}
					config.Opencode = corelib.ToolConfig{
						CurrentModel: "Original",
						Models:       defaultOpencodeModels,
					}
					config.CodeBuddy = corelib.ToolConfig{
						CurrentModel: "Original",
						Models:       defaultOpencodeModels,
					}
					config.IFlow = corelib.ToolConfig{
						CurrentModel: "Original",
						Models:       defaultIFlowModels,
					}
					config.Kilo = corelib.ToolConfig{
						CurrentModel: "Original",
						Models:       defaultKiloModels,
					}
					config.Projects = oldConfig.Projects
					config.CurrentProject = oldConfig.CurrentProj
					config.ActiveTool = "claude"
					config.RemoteHubCenterURL = defaultRemoteHubCenterURL
					config.RemoteHeartbeatSec = corelib.DefaultRemoteHeartbeatSec
					config.SubAgentConcurrency = corelib.DefaultSubAgentConcurrency
					config.BubaoMaxConcurrentTasks = corelib.DefaultBubaoMaxConcurrentTasks
					// New-format install path (legacy file migration): figurative pet.
					corelib.ApplyNewInstallPetDefaults(&config)
					corelib.ApplyNewInstallDiagnosticDefaults(&config)

					// Publish in-memory only; disk write is deferred via
					// pendingConfigDiskWrite → runConfigPostUnlock (no configMu held).
					a.publishConfigLocked(config)
					a.configFileState.Store(nil)
					a.pendingConfigDiskWrite.Store(true)
					// Optional: os.Remove(oldPath)
					return config, nil
				}
			}
		}
		// Create default config — start from AppConfigDefaults() so that any
		// new default-true field is automatically picked up.
		defaultConfig := corelib.AppConfigDefaults()
		defaultConfig.Claude = corelib.ToolConfig{
			CurrentModel: "GLM",
			Models:       defaultClaudeModels,
		}
		defaultConfig.Codex = corelib.ToolConfig{
			CurrentModel: "Codex",
			Models:       defaultCodexModels,
		}
		defaultConfig.Opencode = corelib.ToolConfig{
			CurrentModel: "AiCodeMirror",
			Models:       defaultOpencodeModels,
		}
		defaultConfig.CodeBuddy = corelib.ToolConfig{
			CurrentModel: "AiCodeMirror",
			Models:       defaultOpencodeModels,
		}
		defaultConfig.IFlow = corelib.ToolConfig{
			CurrentModel: "Original",
			Models:       defaultIFlowModels,
		}
		defaultConfig.Kilo = corelib.ToolConfig{
			CurrentModel: "Original",
			Models:       defaultKiloModels,
		}
		defaultConfig.ActiveTool = "claude"
		defaultConfig.EnvCheckInterval = 7
		defaultConfig.RemoteHubCenterURL = defaultRemoteHubCenterURL
		defaultConfig.RemoteHeartbeatSec = corelib.DefaultRemoteHeartbeatSec
		defaultConfig.ScreenDimTimeoutMin = 3
		defaultConfig.SubAgentConcurrency = corelib.DefaultSubAgentConcurrency
		defaultConfig.BubaoMaxConcurrentTasks = corelib.DefaultBubaoMaxConcurrentTasks
		defaultConfig.NetworkLevel = "full"
		defaultConfig.SandboxMode = "none"
		if _, err := a.ensureDefaultHardwareWelcome(&defaultConfig); err != nil {
			return corelib.AppConfig{}, err
		}
		// K18: first-run figurative pet (must not come from UnmarshalJSON seed).
		corelib.ApplyNewInstallPetDefaults(&defaultConfig)
		corelib.ApplyNewInstallDiagnosticDefaults(&defaultConfig)
		// Defer the storage write until after configMu is released.
		a.publishConfigLocked(defaultConfig)
		a.configFileState.Store(nil)
		a.pendingConfigDiskWrite.Store(true)
		return defaultConfig, nil
	}
	data, _ := os.ReadFile(path)
	config, err := configStore.LoadConfig()
	if err != nil {
		return corelib.AppConfig{}, err
	}
	if corelib.ApplyOfficeReadFullScopeMigration(&config) {
		// Persist this versioned promotion after the config lock is released.
		// It upgrades only the historical default `.ppt` scope; subsequent
		// user-selected partial scopes remain valid format-level rollbacks.
		a.pendingConfigDiskWrite.Store(true)
	}
	// The old desktop-only hardware token was never part of Hub's actual
	// device-authentication protocol. Hub issues and stores per-device
	// credentials during pairing, so remove this obsolete config residue on the
	// next safe write rather than retaining a confusing, unused secret.
	var rawConfig map[string]json.RawMessage
	if json.Unmarshal(data, &rawConfig) == nil {
		if _, legacyHardwareToken := rawConfig["hardware_gateway_token"]; legacyHardwareToken {
			a.pendingConfigDiskWrite.Store(true)
		}
	}
	if changed, err := a.ensureDefaultHardwareWelcome(&config); err != nil {
		return config, err
	} else if changed {
		a.pendingConfigDiskWrite.Store(true)
	}
	// Upgrade only the exact historic default. Any other value is a user-defined
	// role description and must remain untouched.
	if config.MaclawRoleDescription == "一个尽心尽责无所不能的软件开发管家" {
		config.MaclawRoleDescription = corelib.DefaultMaclawRoleDescription
	}

	// All bool/struct defaults are handled by AppConfig.UnmarshalJSON via
	// appConfigDefaults(). Only non-bool post-unmarshal fixups remain here.
	if config.NetworkLevel == "" {
		config.NetworkLevel = "full"
	}
	if config.SandboxMode == "" {
		config.SandboxMode = "none"
	}
	config.RemoteHeartbeatSec = corelib.NormalizeRemoteHeartbeatIntervalSec(config.RemoteHeartbeatSec)

	// Set default values for new fields if not present or invalid
	if config.EnvCheckInterval < 2 || config.EnvCheckInterval > 30 {
		config.EnvCheckInterval = 7 // Default to 7 days
	}
	// Ensure defaults for new fields
	if config.Claude.CurrentModel == "" && len(config.Claude.Models) > 0 {
		config.Claude.CurrentModel = config.Claude.Models[0].ModelName
	}
	// Helper to rename a model (migrate old name -new name), preserving user's API key and settings.
	// If newName already exists, the old entry is removed to avoid duplicates.
	renameModel := func(models *[]corelib.ModelConfig, oldName, newName string, currentModel *string) {
		newIdx := -1
		oldIdx := -1
		for i := range *models {
			if (*models)[i].ModelName == oldName {
				oldIdx = i
			}
			if strings.EqualFold((*models)[i].ModelName, newName) {
				newIdx = i
			}
		}
		if oldIdx == -1 {
			return // old name not found, nothing to migrate
		}
		if newIdx != -1 && newIdx != oldIdx {
			// Both old and new exist -merge: copy user settings from old to new if new has none, then remove old
			if (*models)[newIdx].ApiKey == "" && (*models)[oldIdx].ApiKey != "" {
				(*models)[newIdx].ApiKey = (*models)[oldIdx].ApiKey
			}
			if (*models)[newIdx].ModelId == "" && (*models)[oldIdx].ModelId != "" {
				(*models)[newIdx].ModelId = (*models)[oldIdx].ModelId
			}
			if (*models)[newIdx].ModelUrl == "" && (*models)[oldIdx].ModelUrl != "" {
				(*models)[newIdx].ModelUrl = (*models)[oldIdx].ModelUrl
			}
			if (*models)[newIdx].WireApi == "" && (*models)[oldIdx].WireApi != "" {
				(*models)[newIdx].WireApi = (*models)[oldIdx].WireApi
			}
			*models = append((*models)[:oldIdx], (*models)[oldIdx+1:]...)
		} else if newIdx == -1 {
			// Only old exists -just rename
			(*models)[oldIdx].ModelName = newName
		}
		// Update current_model reference
		if *currentModel == oldName {
			*currentModel = newName
		}
	}

	// Migrate Chinese provider names to English (legacy config compatibility).
	// Previous versions used Chinese names; current version uses English names.
	chineseToEnglish := map[string]string{
		"\u817e\u8baf\u4e91":       "Tencent Cloud",
		"\u6469\u5c14\u7ebf\u7a0b": "Moore Threads",
		"\u5feb\u624b":             "Kuaishou",
		"\u963f\u91cc\u4e91":       "Aliyun",
		"\u767e\u5ea6\u5343\u5e06": "Baidu Qianfan",
		"\u8baf\u98de\u661f\u8fb0": "iFlytek",
	}
	allToolCfgs := []*corelib.ToolConfig{
		&config.Claude, &config.Codex, &config.Opencode,
		&config.CodeBuddy, &config.IFlow, &config.Kilo,
	}
	for oldName, newName := range chineseToEnglish {
		for _, tc := range allToolCfgs {
			renameModel(&tc.Models, oldName, newName, &tc.CurrentModel)
		}
	}

	// Helper to ensure a model exists in the list
	ensureModel := func(models *[]corelib.ModelConfig, name, url, id, wireApi string, hasSubscription ...bool) {
		hasSub := false
		if len(hasSubscription) > 0 {
			hasSub = hasSubscription[0]
		}
		for i := range *models {
			if strings.EqualFold((*models)[i].ModelName, name) {
				(*models)[i].ModelName = name // Update to canonical casing
				if url != "" {
					(*models)[i].ModelUrl = url
				}
				// Only set ModelId if user hasn't customized it (empty means not set yet)
				if id != "" && (*models)[i].ModelId == "" {
					(*models)[i].ModelId = id
				}
				if wireApi != "" {
					(*models)[i].WireApi = wireApi
				}
				(*models)[i].HasSubscription = hasSub
				return
			}
		}
		*models = append(*models, corelib.ModelConfig{ModelName: name, ModelUrl: url, ModelId: id, WireApi: wireApi, ApiKey: "", HasSubscription: hasSub})
	}
	// Helper to remove a model from the list
	removeModel := func(models *[]corelib.ModelConfig, name string) {
		var newModels []corelib.ModelConfig
		for _, m := range *models {
			if !strings.EqualFold(m.ModelName, name) {
				newModels = append(newModels, m)
			}
		}
		*models = newModels
	}
	if config.Codex.Models == nil || len(config.Codex.Models) == 0 {
		config.Codex.Models = defaultCodexModels
		config.Codex.CurrentModel = "Original"
	}
	if config.Opencode.Models == nil || len(config.Opencode.Models) == 0 {
		config.Opencode.Models = defaultOpencodeModels
		config.Opencode.CurrentModel = "Original"
	}
	if config.CodeBuddy.Models == nil || len(config.CodeBuddy.Models) == 0 {
		config.CodeBuddy.Models = defaultOpencodeModels
		config.CodeBuddy.CurrentModel = "Original"
	}
	if config.IFlow.Models == nil || len(config.IFlow.Models) == 0 {
		config.IFlow.Models = defaultIFlowModels
		config.IFlow.CurrentModel = "Original"
	}
	if config.Kilo.Models == nil || len(config.Kilo.Models) == 0 {
		config.Kilo.Models = defaultKiloModels
		config.Kilo.CurrentModel = "Original"
	}
	ensureModel(&config.Claude.Models, "DeepSeek", "https://api.deepseek.com/anthropic", "deepseek-chat", "anthropic")
	ensureModel(&config.Claude.Models, "Kimi", "https://api.kimi.com/coding", "kimi-k2-thinking", "anthropic")
	ensureModel(&config.Claude.Models, "Doubao", "https://ark.cn-beijing.volces.com/api/coding", "doubao-seed-code-preview-latest", "anthropic")
	ensureModel(&config.Claude.Models, "iFlytek", "https://maas-coding-api.cn-huabei-1.xf-yun.com/anthropic", "astron-code-latest", "anthropic", true)
	ensureModel(&config.Claude.Models, "GLM", "https://open.bigmodel.cn/api/anthropic", "glm-4.7", "anthropic")
	ensureModel(&config.Claude.Models, "MiniMax", "https://api.minimaxi.com/anthropic", "MiniMax-M2.1", "anthropic")
	ensureModel(&config.Claude.Models, "Baidu Qianfan", "https://qianfan.baidubce.com/anthropic/coding", "qianfan-code-latest", "anthropic", true)
	ensureModel(&config.Claude.Models, "XiaoMi", "https://api.xiaomimimo.com/anthropic", "mimo-v2-flash", "anthropic")
	ensureModel(&config.Claude.Models, "Tencent Cloud", "https://api.lkeap.cloud.tencent.com/coding/anthropic", "glm-5", "anthropic", true)
	ensureModel(&config.Claude.Models, "Moore Threads", "https://coding-plan-endpoint.kuaecloud.net", "GLM-4.7", "anthropic", true)
	ensureModel(&config.Claude.Models, "Kuaishou", "https://wanqing.streamlakeapi.com/api/gateway/coding/kat-coder-pro-v1/claude-code-proxy", "kat-coder-pro-v1", "anthropic", true)
	ensureModel(&config.Claude.Models, "Aliyun", "https://coding.dashscope.aliyuncs.com/apps/anthropic", "glm-5", "anthropic", true)
	ensureModel(&config.Codex.Models, "DeepSeek", "https://api.deepseek.com/v1", "deepseek-chat", "responses")
	ensureModel(&config.Codex.Models, "GLM", "https://open.bigmodel.cn/api/coding/paas/v4", "GLM-5.2", "responses")
	ensureModel(&config.Codex.Models, "Doubao", "https://ark.cn-beijing.volces.com/api/coding/v3", "doubao-seed-code-preview-latest", "responses")
	ensureModel(&config.Codex.Models, "iFlytek", "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", "astron-code-latest", "responses", true)
	ensureModel(&config.Codex.Models, "Kimi", "https://api.kimi.com/coding/v1", "kimi-for-coding", "responses")
	ensureModel(&config.Codex.Models, "MiniMax", "https://api.minimaxi.com/v1", "MiniMax-M2.1", "responses")
	ensureModel(&config.Codex.Models, "XiaoMi", "https://api.xiaomimimo.com/v1", "mimo-v2-flash", "responses")
	ensureModel(&config.Codex.Models, "Tencent Cloud", "https://api.lkeap.cloud.tencent.com/coding/v3", "glm-5", "responses", true)
	ensureModel(&config.Codex.Models, "Moore Threads", "https://coding-plan-endpoint.kuaecloud.net/v1", "GLM-4.7", "responses", true)
	ensureModel(&config.Codex.Models, "Kuaishou", "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", "kat-coder-pro-v1", "responses", true)
	for i := range config.Codex.Models {
		if !config.Codex.Models[i].IsBuiltin && strings.TrimSpace(config.Codex.Models[i].WireApi) == "" {
			config.Codex.Models[i].WireApi = "responses"
		}
	}
	ensureModel(&config.Opencode.Models, "DeepSeek", "https://api.deepseek.com/v1", "deepseek-chat", "")
	ensureModel(&config.Opencode.Models, "GLM", "https://open.bigmodel.cn/api/coding/paas/v4", "GLM-5.2", "")
	ensureModel(&config.Opencode.Models, "Doubao", "https://ark.cn-beijing.volces.com/api/coding/v3", "doubao-seed-code-preview-latest", "")
	ensureModel(&config.Opencode.Models, "iFlytek", "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", "astron-code-latest", "", true)
	ensureModel(&config.Opencode.Models, "Kimi", "https://api.kimi.com/coding/v1", "kimi-for-coding", "")
	ensureModel(&config.Opencode.Models, "MiniMax", "https://api.minimaxi.com/v1", "MiniMax-M2.1", "")
	ensureModel(&config.Opencode.Models, "XiaoMi", "https://api.xiaomimimo.com/v1", "mimo-v2-flash", "")
	ensureModel(&config.Opencode.Models, "Tencent Cloud", "https://api.lkeap.cloud.tencent.com/coding/v3", "glm-5", "", true)
	ensureModel(&config.Opencode.Models, "Moore Threads", "https://coding-plan-endpoint.kuaecloud.net/v1", "GLM-4.7", "", true)
	ensureModel(&config.Opencode.Models, "Kuaishou", "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", "kat-coder-pro-v1", "", true)
	ensureModel(&config.CodeBuddy.Models, "DeepSeek", "https://api.deepseek.com/v1", "deepseek-chat", "")
	ensureModel(&config.CodeBuddy.Models, "GLM", "https://open.bigmodel.cn/api/coding/paas/v4", "GLM-5.2", "")
	ensureModel(&config.CodeBuddy.Models, "Doubao", "https://ark.cn-beijing.volces.com/api/coding/v3", "doubao-seed-code-preview-latest", "")
	ensureModel(&config.CodeBuddy.Models, "iFlytek", "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", "astron-code-latest", "", true)
	ensureModel(&config.CodeBuddy.Models, "Kimi", "https://api.kimi.com/coding/v1", "kimi-for-coding", "")
	ensureModel(&config.CodeBuddy.Models, "MiniMax", "https://api.minimaxi.com/v1", "MiniMax-M2.1", "")
	ensureModel(&config.CodeBuddy.Models, "XiaoMi", "https://api.xiaomimimo.com/v1", "mimo-v2-flash", "")
	ensureModel(&config.CodeBuddy.Models, "Tencent Cloud", "https://api.lkeap.cloud.tencent.com/coding/v3", "glm-5", "", true)
	ensureModel(&config.CodeBuddy.Models, "Moore Threads", "https://coding-plan-endpoint.kuaecloud.net/v1", "GLM-4.7", "", true)
	ensureModel(&config.CodeBuddy.Models, "Kuaishou", "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", "kat-coder-pro-v1", "", true)
	ensureModel(&config.IFlow.Models, "DeepSeek", "https://api.deepseek.com/v1", "deepseek-chat", "")
	ensureModel(&config.IFlow.Models, "GLM", "https://open.bigmodel.cn/api/coding/paas/v4", "GLM-5.2", "")
	ensureModel(&config.IFlow.Models, "Doubao", "https://ark.cn-beijing.volces.com/api/coding/v3", "doubao-seed-code-preview-latest", "")
	ensureModel(&config.IFlow.Models, "iFlytek", "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", "astron-code-latest", "", true)
	ensureModel(&config.IFlow.Models, "Kimi", "https://api.kimi.com/coding/v1", "kimi-for-coding", "")
	ensureModel(&config.IFlow.Models, "MiniMax", "https://api.minimaxi.com/v1", "MiniMax-M2.1", "")
	ensureModel(&config.IFlow.Models, "XiaoMi", "https://api.xiaomimimo.com/v1", "mimo-v2-flash", "")
	ensureModel(&config.IFlow.Models, "Tencent Cloud", "https://api.lkeap.cloud.tencent.com/coding/v3", "glm-5", "", true)
	ensureModel(&config.IFlow.Models, "Moore Threads", "https://coding-plan-endpoint.kuaecloud.net/v1", "GLM-4.7", "", true)
	ensureModel(&config.IFlow.Models, "Kuaishou", "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", "kat-coder-pro-v1", "", true)
	ensureModel(&config.Kilo.Models, "DeepSeek", "https://api.deepseek.com/v1", "deepseek-chat", "")
	ensureModel(&config.Kilo.Models, "GLM", "https://open.bigmodel.cn/api/coding/paas/v4", "GLM-5.2", "")
	ensureModel(&config.Kilo.Models, "Doubao", "https://ark.cn-beijing.volces.com/api/coding/v3", "doubao-seed-code-preview-latest", "")
	ensureModel(&config.Kilo.Models, "iFlytek", "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", "astron-code-latest", "", true)
	ensureModel(&config.Kilo.Models, "Kimi", "https://api.kimi.com/coding/v1", "kimi-for-coding", "")
	ensureModel(&config.Kilo.Models, "MiniMax", "https://api.minimaxi.com/v1", "MiniMax-M2.1", "")
	ensureModel(&config.Kilo.Models, "XiaoMi", "https://api.xiaomimimo.com/v1", "mimo-v2-flash", "")
	ensureModel(&config.Kilo.Models, "Tencent Cloud", "https://api.lkeap.cloud.tencent.com/coding/v3", "glm-5", "", true)
	ensureModel(&config.Kilo.Models, "Moore Threads", "https://coding-plan-endpoint.kuaecloud.net/v1", "GLM-4.7", "", true)
	ensureModel(&config.Kilo.Models, "Kuaishou", "https://wanqing.streamlakeapi.com/api/gateway/coding/v1", "kat-coder-pro-v1", "", true)

	// Purge Aliyun from other tools if it exists
	removeModel(&config.Codex.Models, "Aliyun")
	removeModel(&config.Opencode.Models, "Aliyun")
	removeModel(&config.CodeBuddy.Models, "Aliyun")
	removeModel(&config.Codex.Models, "Baidu Qianfan")
	removeModel(&config.Opencode.Models, "Baidu Qianfan")
	removeModel(&config.CodeBuddy.Models, "Baidu Qianfan")
	removeModel(&config.IFlow.Models, "Baidu Qianfan")
	removeModel(&config.Kilo.Models, "Baidu Qianfan")
	removeModel(&config.IFlow.Models, "Aliyun")
	removeModel(&config.Kilo.Models, "Aliyun")
	removeModel(&config.Codex.Models, "aliyun")
	removeModel(&config.Opencode.Models, "aliyun")
	removeModel(&config.CodeBuddy.Models, "aliyun")
	removeModel(&config.IFlow.Models, "aliyun")
	removeModel(&config.Kilo.Models, "aliyun")
	removeDisallowedCodingToolProviders(&config)

	// Ensure 'Original' is always present and first
	ensureOriginal := func(models *[]corelib.ModelConfig) {
		found := false
		for _, m := range *models {
			if m.ModelName == "Original" {
				found = true
				break
			}
		}
		if !found {
			*models = append([]corelib.ModelConfig{{ModelName: "Original", ModelUrl: "", ApiKey: "", IsBuiltin: true}}, *models...)
		}
	}
	// Opencode does NOT use common relay providers
	cleanOpencodeModels := func(models *[]corelib.ModelConfig) {
		var newModels []corelib.ModelConfig
		for _, m := range *models {
			name := strings.ToLower(m.ModelName)
			if name != "aigocode" && name != "aicodemirror" && name != "coderelay" && name != "chatfire" {
				newModels = append(newModels, m)
			}
		}
		*models = newModels
	}
	ensureOriginal(&config.Claude.Models)
	ensureOriginal(&config.Codex.Models)
	ensureOriginal(&config.Opencode.Models)
	ensureOriginal(&config.CodeBuddy.Models)
	ensureOriginal(&config.IFlow.Models)
	ensureOriginal(&config.Kilo.Models)
	cleanOpencodeModels(&config.Opencode.Models)
	cleanOpencodeModels(&config.CodeBuddy.Models)
	cleanOpencodeModels(&config.IFlow.Models)
	// Ensure at least 2 custom models are always present, and at most 6
	// Custom models are identified by IsCustom flag, not by name
	ensureCustom := func(models *[]corelib.ModelConfig) {
		customCount := 0
		for _, m := range *models {
			if m.IsCustom {
				customCount++
			}
		}
		// Ensure at least 2 custom models exist
		for customCount < 2 {
			customCount++
			name := "Custom"
			if customCount > 1 {
				name = fmt.Sprintf("Custom%d", customCount-1)
			}
			*models = append(*models, corelib.ModelConfig{ModelName: name, ModelUrl: "", ApiKey: "", IsCustom: true})
		}
		// Ensure at most 6 custom models exist
		if customCount > 6 {
			var newModels []corelib.ModelConfig
			customAdded := 0
			for _, m := range *models {
				if m.IsCustom {
					if customAdded < 6 {
						newModels = append(newModels, m)
						customAdded++
					}
				} else {
					newModels = append(newModels, m)
				}
			}
			*models = newModels
		}
	}
	ensureCustom(&config.Claude.Models)
	ensureCustom(&config.Codex.Models)
	ensureCustom(&config.Opencode.Models)
	ensureCustom(&config.CodeBuddy.Models)
	ensureCustom(&config.IFlow.Models)
	ensureCustom(&config.Kilo.Models)
	// Ensure custom models are always last for all tools
	// Custom models are identified by IsCustom flag, not by name
	moveCustomToLast := func(models *[]corelib.ModelConfig) {
		var customModels []corelib.ModelConfig
		var newModels []corelib.ModelConfig
		for _, m := range *models {
			if m.IsCustom {
				customModels = append(customModels, m)
			} else {
				newModels = append(newModels, m)
			}
		}
		// Append all custom models at the end
		*models = append(newModels, customModels...)
	}
	// Ensure 'Original' is always first for all tools
	ensureOriginalFirst := func(models *[]corelib.ModelConfig) {
		var originalModel *corelib.ModelConfig
		var newModels []corelib.ModelConfig
		for i := range *models {
			m := &(*models)[i]
			if m.ModelName == "Original" {
				m.IsBuiltin = true
				originalModel = m
			} else {
				newModels = append(newModels, *m)
			}
		}
		if originalModel != nil {
			*models = append([]corelib.ModelConfig{*originalModel}, newModels...)
		}
	}
	moveCustomToLast(&config.Claude.Models)
	moveCustomToLast(&config.Codex.Models)
	moveCustomToLast(&config.Opencode.Models)
	moveCustomToLast(&config.CodeBuddy.Models)
	moveCustomToLast(&config.IFlow.Models)
	moveCustomToLast(&config.Kilo.Models)
	ensureOriginalFirst(&config.Claude.Models)
	ensureOriginalFirst(&config.Codex.Models)
	ensureOriginalFirst(&config.Opencode.Models)
	ensureOriginalFirst(&config.CodeBuddy.Models)
	ensureOriginalFirst(&config.IFlow.Models)
	ensureOriginalFirst(&config.Kilo.Models)
	// Ensure CurrentModel is valid
	if config.Codex.CurrentModel == "" {
		config.Codex.CurrentModel = "Original"
	}
	if config.Opencode.CurrentModel == "" {
		config.Opencode.CurrentModel = "Original"
	}
	if config.CodeBuddy.CurrentModel == "" {
		config.CodeBuddy.CurrentModel = "Original"
	}
	if config.IFlow.CurrentModel == "" {
		config.IFlow.CurrentModel = "Original"
	}
	if config.Kilo.Models == nil || len(config.Kilo.Models) == 0 {
		config.Kilo.Models = defaultKiloModels
		config.Kilo.CurrentModel = "Original"
	}
	if config.Kilo.CurrentModel == "" {
		config.Kilo.CurrentModel = "Original"
	}
	if config.ActiveTool == "" {
		config.ActiveTool = "message"
	}
	// Normalize CurrentModel casing for all tools
	normalizeCurrentModel := func(toolCfg *corelib.ToolConfig) {
		matched := false
		for _, m := range toolCfg.Models {
			if strings.EqualFold(m.ModelName, toolCfg.CurrentModel) {
				toolCfg.CurrentModel = m.ModelName
				matched = true
				break
			}
		}
		if !matched && len(toolCfg.Models) > 0 {
			toolCfg.CurrentModel = toolCfg.Models[0].ModelName
		}
	}
	normalizeCurrentModel(&config.Claude)
	normalizeCurrentModel(&config.Codex)
	normalizeCurrentModel(&config.Opencode)
	normalizeCurrentModel(&config.CodeBuddy)
	normalizeCurrentModel(&config.IFlow)
	normalizeCurrentModel(&config.Kilo)
	sanitizeCodingToolSelection(&config)
	normalizeConfigTimeouts(&config)
	normalizeProjectNames(&config)
	EnsurePetPackRegistryScanned()
	// Snapshot for K18: empty pet_variant must resolve AND persist as classic for legacy installs.
	beforePetVariant := config.PetVariant
	beforePetMigrated := config.PetVariantMigrated
	beforePetSkin := config.PetSkin
	beforePetPrompt := config.PetFigurativeUpgradePromptPending
	sanitizePetConfig(&config)
	petConfigMutated := beforePetVariant != config.PetVariant ||
		beforePetMigrated != config.PetVariantMigrated ||
		beforePetSkin != config.PetSkin ||
		beforePetPrompt != config.PetFigurativeUpgradePromptPending
	config.LLMPromptCache = config.LLMPromptCache.WithDefaults()
	if err := migrateLLMPromptCacheDirIfNeeded(corelib.DefaultLLMPromptCacheConfig(), config.LLMPromptCache); err != nil {
		log.Printf("[config] LoadConfig:llm_cache_migrate_failed err=%v", err)
	}
	// Defer K18 pet migration disk write until after configMu is released so a
	// cold LoadConfig does not hold the exclusive lock across storage writes.
	if petConfigMutated {
		a.pendingConfigDiskWrite.Store(true)
	}
	log.Printf("[config] LoadConfig:done total=%s config_path=%q configured_data_dir=%q configured_working_dir=%q effective_base_dir=%q effective_data_dir=%q ai_conversation=%q",
		time.Since(start), path, strings.TrimSpace(config.DataDir), strings.TrimSpace(config.WorkingDirectory), a.getMaclawBaseDir(), a.GetDataDir(), filepath.Join(a.GetDataDir(), "ai_assistant_conversation.json"))
	recordedPath := configStore.StoragePath()
	// The storage path can switch here (legacy migration config.json →
	// config.db); make sure the file watcher follows it.
	a.ensureConfigWatchedStoragePath()
	// Publish immutable snap + data-dir pointer; heavy reset deferred.
	// A same-process write may be committing right now (its persist runs after
	// configMu is released). Its published snapshot is newer than anything on
	// disk, so publishing the disk read we just made would regress the cache
	// and let the pending commitConfigToDisk persist our stale copy over it.
	if a.configWritesInFlight.Load() > 0 {
		if p := a.configSnap.Load(); p != nil {
			cfg := a.attachPublishedSkills(*p)
			log.Printf("[config] LoadConfig:defer_to_in_flight_write path=%q", recordedPath)
			return cfg, nil
		}
	}
	a.publishConfigLocked(config)
	if recordedPath != readPath {
		configFileInfo = nil
	}
	a.recordConfigFileStateAfterRead(recordedPath, configFileInfo)
	corelib.SetLogDetailEnabled(config.LogDetailEnabled)
	memory.SetMemoryRecallLogEnabled(config.MemoryRecallLogEnabled)
	SetMemoryDiagnosticsEnabled(config.MemoryDiagnosticsEnabled)
	return config, nil
}

// applyDataDirFromConfig updates the effective data dir and, when the path
// actually changes, resets path-bound stores. Safe to call without configMu.
func (a *App) applyDataDirFromConfig(config corelib.AppConfig) {
	a.applyDataDirFromConfigLocked(config)
	a.drainPendingDataDirReset()
}

func (a *App) resetPathBoundStateForDataDirChange() {
	// Capture the transition target once. A newer config write may become
	// effective while the generic teardown below is still running; it must be
	// handled by the serialized drain as the next epoch rather than silently
	// retargeting this teardown halfway through.
	replacementDataDir := filepath.Clean(a.GetDataDir())
	a.closePinnedBannerAcks()
	a.retireCodingRuntimeStoreForDataDirChangeTo(replacementDataDir)
	codingruntime.CancelLiveCodingAttemptsOutsideSQLiteStorePath(filepath.Join(replacementDataDir, "coding_runtime.db"))
	invalidateLatexVerifiedCache()
	a.answerCacheMu.Lock()
	answerCache := a.answerCache
	a.answerCache = nil
	a.answerCacheMu.Unlock()
	if answerCache != nil {
		answerCache.close()
	}
	aiAssistantUIStateMu.Lock()
	a.closeAIAssistantUIStateDBLocked()
	aiAssistantUIStateMu.Unlock()
	bubaoChatStateMu.Lock()
	a.closeBubaoChatStateDBLocked()
	bubaoChatStateMu.Unlock()
	bubaoLineMu.Lock()
	a.closeBubaoLineDBLocked()
	bubaoLineMu.Unlock()
	maclawAppRunHistoryMu.Lock()
	a.closeMaclawAppRunHistoryDB()
	maclawAppRunHistoryMu.Unlock()
	maclawAppApprovalDBMu.Lock()
	a.closeMaclawAppApprovalDBLocked()
	maclawAppApprovalDBMu.Unlock()
	maclawAppInstallDBMu.Lock()
	a.closeMaclawAppInstallDBLocked()
	maclawAppInstallDBMu.Unlock()
	agentViewSchemaPersistentStore.Lock()
	closeAgentViewSchemaStoreLocked()
	agentViewSchemaPersistentStore.Unlock()
	a.conversationMemoryMu.Lock()
	conversationMemory := a.aiConversationMemory
	a.aiConversationMemory = nil
	a.conversationMemoryMu.Unlock()
	if conversationMemory != nil {
		if err := conversationMemory.FlushNow(); err != nil {
			log.Printf("[config] data_dir_change: conversation memory flush failed: %v", err)
		}
		conversationMemory.Stop()
	}
	a.confirmationStoreMu.Lock()
	confirmationStore := a.aiConfirmationStore
	a.aiConfirmationStore = nil
	a.confirmationStoreMu.Unlock()
	if confirmationStore != nil {
		confirmationStore.stop()
	}
	if a.auditLog != nil {
		_ = a.auditLog.Close()
		a.auditLog = nil
	}
	a.closeSessionStore()
	if a.imAuditStore != nil {
		_ = a.imAuditStore.Close()
		a.imAuditStore = nil
	}
	a.imAuditStoreMu = sync.Once{}
	migrationSource, _ := a.pendingDataDirMigrationSource.Load().(string)
	a.pendingDataDirMigrationSource.Store("")
	a.resetCodingAuthorizationStoresForDataDirChangeTo(migrationSource, replacementDataDir)
	if a.codingKnowledgeStore != nil {
		codingKnowledgeStoreMu.Lock()
		_ = a.codingKnowledgeStore.Close()
		a.codingKnowledgeStore = nil
		codingKnowledgeStoreMu.Unlock()
	}
	a.saveAndCloseUserModel("data_dir_change")
	// 诊断状态与路径绑定的画像运行态一并复位：换数据目录后，旧目录的画像实况、
	// 去抖推送定时器、lastPull 冷却、布宝卡缓存、轮次计数与退休扫描闩全部作废。
	a.resetProfileSyncStateForDataDirChange()
	user.ResetSyncState()
	user.DefaultModelCallBudget.Reset()
	a.evidenceCollectorsMu.Lock()
	a.evidenceCollectors = nil
	a.evidenceCollectorsMu.Unlock()
	evidenceTurnCounters.Range(func(k, _ any) bool {
		evidenceTurnCounters.Delete(k)
		return true
	})
	a.resetBubaoProfileBriefingState()
	resetRetireTaskUserModelSweep()
	a.templateManager = nil
	a.projectTabSessionPersistMu.Lock()
	if a.projectTabSessionPersist != nil {
		_ = a.projectTabSessionPersist.Close()
		a.projectTabSessionPersist = nil
	}
	a.projectTabSessionPersistMu.Unlock()
	if a.taskOrchestrator2 != nil {
		a.taskOrchestrator2.Close()
		a.taskOrchestrator2 = nil
	}
	a.closeRunWindowManager()
	closePendingReplyDiskStores()
	retiredRuntime := a.detachMemoryRuntime()
	for handler := range a.sharedMemoryStoreHandlers() {
		handler.resetPendingReplyStoreForDataDirChange()
		handler.cancelAllBackgroundLLM("data_dir_change")
	}
	if a.memoryMaintenance != nil {
		a.memoryMaintenance.Stop()
		a.memoryMaintenance = nil
	}
	a.stopAndClearMemoryPipeline()
	a.stopMemoryPipelineSchedule("data_dir_change")
	a.compressorMu.Lock()
	if a.memoryCompressor != nil {
		a.memoryCompressor.Stop()
		a.memoryCompressor = nil
	}
	a.compressorMu.Unlock()
	a.memoryStoreMu.Lock()
	legacyStore := a.memoryStore
	a.memoryStore = nil
	a.memoryStoreMu.Unlock()
	if retiredRuntime == nil && legacyStore != nil {
		retiredRuntime = newMemoryRuntimeState(legacyStore, nil, "", a.memRuntimeGeneration.Add(1))
	}
	if retiredRuntime != nil {
		retiredRuntime.stopWhenIdle()
	}
	a.conversationArchiver = nil
	a.sessionCheckpointer = nil
	// The grant file lives under the data dir. Drop the table that was loaded
	// from the previous directory; the next check reads the new file.
	resetMCPServerWriteGrantStore()
}

func normalizeConfigTimeouts(config *corelib.AppConfig) {
	config.MaclawLLMTimeoutSec = corelib.NormalizeAgentTimeoutSec(config.MaclawLLMTimeoutSec)
	config.AgentResponseTimeoutSec = corelib.NormalizeAgentTimeoutSec(config.AgentResponseTimeoutSec)
	config.SkillRunnerTimeoutSec = corelib.NormalizeSkillRunnerTimeoutSec(config.SkillRunnerTimeoutSec)
	for i := range config.MaclawLLMProviders {
		config.MaclawLLMProviders[i].TimeoutSec = corelib.NormalizeAgentTimeoutSec(config.MaclawLLMProviders[i].TimeoutSec)
	}
}

// normalizeProjectNames ensures every project has a non-empty Name.
// Projects created by older code paths or tests may have an empty Name field.
func normalizeProjectNames(config *corelib.AppConfig) {
	changed := false
	for i := range config.Projects {
		if strings.TrimSpace(config.Projects[i].Name) == "" {
			// Derive name from the last component of the path.
			name := filepath.Base(config.Projects[i].Path)
			if name == "" || name == "." || name == "/" || name == "\\" {
				name = "Project"
			}
			config.Projects[i].Name = name
			changed = true
		}
	}
	_ = changed // normalization is in-place; caller persists if needed
}

// getProviderModel gets the model for a specific provider name from a tool config
func getProviderModel(toolConfig *corelib.ToolConfig, providerName string) *corelib.ModelConfig {
	for i := range toolConfig.Models {
		if strings.EqualFold(toolConfig.Models[i].ModelName, providerName) {
			return &toolConfig.Models[i]
		}
	}
	return nil
}

// syncAllProviderApiKeys synchronizes apikeys of all providers (except 'Original' and 'Custom') across all tools
func syncAllProviderApiKeys(a *App, oldConfig, newConfig *corelib.AppConfig) {
	// Map of tools for easy access
	tools := map[string]*corelib.ToolConfig{
		"claude":    &newConfig.Claude,
		"codex":     &newConfig.Codex,
		"opencode":  &newConfig.Opencode,
		"codebuddy": &newConfig.CodeBuddy,
		"iflow":     &newConfig.IFlow,
		"kilo":      &newConfig.Kilo,
	}
	oldTools := map[string]*corelib.ToolConfig{
		"claude":    &oldConfig.Claude,
		"codex":     &oldConfig.Codex,
		"opencode":  &oldConfig.Opencode,
		"codebuddy": &oldConfig.CodeBuddy,
		"iflow":     &oldConfig.IFlow,
		"kilo":      &oldConfig.Kilo,
	}
	// providerName (lower) -> intended API key
	intentions := make(map[string]string)
	activeToolName := strings.ToLower(newConfig.ActiveTool)
	// 1. Detect Intent from Active Tool (Highest Priority)
	if activeTool, ok := tools[activeToolName]; ok {
		oldActive := oldTools[activeToolName]
		if oldActive != nil {
			for _, m := range activeTool.Models {
				if m.IsBuiltin || m.IsCustom {
					continue
				}
				oldM := getProviderModel(oldActive, m.ModelName)
				// If key changed or a new key was added where none existed
				if (oldM != nil && m.ApiKey != oldM.ApiKey) || (oldM == nil && m.ApiKey != "") {
					intentions[strings.ToLower(m.ModelName)] = m.ApiKey
					a.log(fmt.Sprintf("Sync: detected %s intent from active tool %s", m.ModelName, activeToolName))
				}
			}
		}
	}
	// 2. Detect Intent from other tools (if not already captured from active tool)
	for name, tool := range tools {
		if name == activeToolName {
			continue
		}
		oldTool := oldTools[name]
		if oldTool == nil {
			continue
		}
		for _, m := range tool.Models {
			if m.IsBuiltin || m.IsCustom {
				continue
			}
			lowerName := strings.ToLower(m.ModelName)
			if _, handled := intentions[lowerName]; handled {
				continue
			}
			oldM := getProviderModel(oldTool, m.ModelName)
			if (oldM != nil && m.ApiKey != oldM.ApiKey) || (oldM == nil && m.ApiKey != "") {
				intentions[lowerName] = m.ApiKey
				a.log(fmt.Sprintf("Sync: detected %s intent from tool %s", m.ModelName, name))
			}
		}
	}
	// 3. Propagate all intentions to ALL tools
	for providerLower, targetKey := range intentions {
		for _, tool := range tools {
			for i := range tool.Models {
				if strings.ToLower(tool.Models[i].ModelName) == providerLower {
					if tool.Models[i].ApiKey != targetKey {
						tool.Models[i].ApiKey = targetKey
					}
				}
			}
		}
	}
}
func (a *App) hubSecurityExplicitlyCentralizedFalse() bool {
	if a == nil {
		return false
	}
	policy := a.hubSecurityCache.get()
	return policy != nil && !policy.CentralizedSecurity
}

func sanitizeCodingToolSelection(config *corelib.AppConfig) {
	if tool, ok := normalizeCodingToolSelection(config.ActiveTool); ok {
		config.ActiveTool = tool
	} else {
		config.ActiveTool = "claude"
	}
	if strings.TrimSpace(config.DefaultTool) != "" {
		if tool, ok := normalizeCodingToolSelection(config.DefaultTool); ok {
			config.DefaultTool = tool
		} else {
			config.DefaultTool = "claude"
		}
	}
}

func removeDisallowedCodingToolProviders(config *corelib.AppConfig) {
	removeProvider := func(toolCfg *corelib.ToolConfig, name string) {
		models := toolCfg.Models[:0]
		for _, model := range toolCfg.Models {
			if !strings.EqualFold(model.ModelName, name) {
				models = append(models, model)
			}
		}
		toolCfg.Models = models
		if strings.EqualFold(toolCfg.CurrentModel, name) {
			if len(toolCfg.Models) > 0 {
				toolCfg.CurrentModel = toolCfg.Models[0].ModelName
			} else {
				toolCfg.CurrentModel = "Original"
			}
		}
	}
	for _, toolCfg := range []*corelib.ToolConfig{
		&config.Claude,
		&config.Codex,
		&config.Opencode,
		&config.CodeBuddy,
		&config.IFlow,
		&config.Kilo,
	} {
		removeProvider(toolCfg, "ChatFire")
	}
}

func normalizeCodingToolSelection(tool string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(tool))
	switch normalized {
	case "claude", "codex", "opencode", "codebuddy", "iflow", "kilo":
		return normalized, true
	default:
		return "", false
	}
}

func (a *App) shouldPreserveHubManagedSecurity(current corelib.AppConfig) bool {
	if !current.HubSecurityCentralized {
		return false
	}
	return !a.hubSecurityExplicitlyCentralizedFalse()
}

// preserveBackendOwnedFields prevents a stale frontend snapshot (from SaveConfig)
// from overwriting fields that backend goroutines manage concurrently.
//
// SaveConfig is called from the Model Settings panel save button. The frontend
// snapshot was loaded when the panel opened  - any backend changes since then
// (credentials, LLM provider, onboarding, hub state) would be silently reverted
// without this protection.
//
// Strategy: for a small, explicit set of "backend-owned" fields, always use the
// authoritative on-disk value regardless of what the frontend sent. The frontend
// must use PatchConfigFields to modify these fields (which runs atomically under
// configMu). All other fields pass through from the frontend snapshot unchanged.
//
// This is the inverse of a whitelist: we enumerate the fields the frontend must
// NOT overwrite (small, stable set managed by backend goroutines), rather than
// the fields it CAN overwrite (large, grows with every new setting).
func sameOptionalBool(left, right *bool) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func preserveBackendOwnedFields(incoming *corelib.AppConfig, ondisk *corelib.AppConfig) {
	var restored []string

	// ── Remote credentials (ActivateRemote, clearMachineCredentials, persistViewerToken) ──
	if incoming.RemoteMachineID != ondisk.RemoteMachineID {
		restored = append(restored, "remote_machine_id")
	}
	incoming.RemoteMachineID = ondisk.RemoteMachineID
	incoming.RemoteMachineToken = ondisk.RemoteMachineToken
	incoming.RemoteViewerToken = ondisk.RemoteViewerToken
	incoming.RemoteSN = ondisk.RemoteSN
	incoming.RemoteUserID = ondisk.RemoteUserID
	incoming.RemoteClientID = ondisk.RemoteClientID
	incoming.RemoteHubID = ondisk.RemoteHubID
	incoming.RemoteTenantID = ondisk.RemoteTenantID
	incoming.RemoteTenantName = ondisk.RemoteTenantName
	incoming.RemoteNickname = ondisk.RemoteNickname
	incoming.RemoteMachineName = ondisk.RemoteMachineName
	incoming.SkillMarketSessionToken = ondisk.SkillMarketSessionToken
	incoming.SkillMarketSessionBaseURL = ondisk.SkillMarketSessionBaseURL

	// Hardware enablement is system-owned. The IM gateway fields intentionally
	// do not belong here: an IM token change must never be overwritten because
	// hardware happens to be enabled.
	if incoming.HardwareEnabled != ondisk.HardwareEnabled {
		restored = append(restored, "hardware_transport")
	}
	incoming.HardwareEnabled = ondisk.HardwareEnabled

	// ── Local hardware labels (SetThirdPartyHardwareDeviceAlias) ──
	// Display labels are saved independently of the full settings form. Keep a
	// stale form snapshot from erasing a recent rename or restoring a label for
	// an already-unbound device.
	incoming.HardwareDeviceAliases = ondisk.HardwareDeviceAliases
	// Per-device assistant and reply-voice choices are also updated through a
	// dedicated local endpoint. A stale full settings snapshot must not erase a
	// recently changed policy or restore one after the device was unbound.
	incoming.HardwareAgentBindings = ondisk.HardwareAgentBindings

	// ── MaClaw LLM provider state (SaveMaclawLLMProviders, syncHubLLMServiceStatusToConfig) ──
	if incoming.MaclawLLMCurrentProvider != ondisk.MaclawLLMCurrentProvider {
		restored = append(restored, "maclaw_llm_current_provider("+incoming.MaclawLLMCurrentProvider+"->"+ondisk.MaclawLLMCurrentProvider+")")
	}
	incoming.MaclawLLMCurrentProvider = ondisk.MaclawLLMCurrentProvider
	incoming.MaclawLLMUrl = ondisk.MaclawLLMUrl
	incoming.MaclawLLMKey = ondisk.MaclawLLMKey
	incoming.MaclawLLMModel = ondisk.MaclawLLMModel
	incoming.MaclawLLMProtocol = ondisk.MaclawLLMProtocol
	incoming.MaclawLLMTimeoutSec = ondisk.MaclawLLMTimeoutSec
	incoming.MaclawLLMContextLength = ondisk.MaclawLLMContextLength
	incoming.MaclawLLMProviders = ondisk.MaclawLLMProviders
	// Model assignments are backend-owned and revision-protected. Once the
	// dual-profile contract exists on disk, a stale whole-config form must not
	// erase it or revive its old assistant-only selection. Initial setup is
	// still allowed to supply profiles when the on-disk config has none.
	if ondisk.MaclawLLMProfiles != nil {
		incoming.MaclawLLMProfiles = ondisk.MaclawLLMProfiles
	}

	// ── Onboarding (PatchConfigFields from useRemotePanel) ──
	if incoming.OnboardingDone != ondisk.OnboardingDone {
		restored = append(restored, fmt.Sprintf("onboarding_done(%v->%v)", incoming.OnboardingDone, ondisk.OnboardingDone))
	}
	incoming.OnboardingDone = ondisk.OnboardingDone

	// ── HubCenter URLs (failover persistence) ──
	// Once the backend has persisted a HubCenter candidate list, preserve it
	// from stale full-config snapshots. During first-time setup the on-disk
	// field is nil, so allow SaveConfig to write the caller's initial list.
	if ondisk.RemoteHubCenterURLs != nil {
		incoming.RemoteHubCenterURLs = ondisk.RemoteHubCenterURLs
	}

	// ── LLM Token Usage (AccumulateLLMTokenUsageWithCache, ResetLLMTokenUsage) ──
	// This field is only modified by backend via PatchConfig. A stale frontend
	// snapshot must not overwrite accumulated token counts. Unconditionally
	// restore from on-disk, same as other backend-owned fields.
	if ondisk.LLMTokenUsage != nil && incoming.LLMTokenUsage != nil {
		// Both non-nil: check if incoming would lose data (lower totals).
		for k, ondiskStat := range ondisk.LLMTokenUsage {
			if inStat, ok := incoming.LLMTokenUsage[k]; !ok || inStat == nil || inStat.TotalTokens < ondiskStat.TotalTokens {
				restored = append(restored, "llm_token_usage")
				break
			}
		}
	}
	incoming.LLMTokenUsage = ondisk.LLMTokenUsage
	// Profile-aware usage is likewise backend-owned. It must survive stale
	// full-config writes independently of the legacy provider aggregate.
	incoming.LLMProfileTokenUsage = ondisk.LLMProfileTokenUsage
	// Day buckets are written only by the usage flush. A frontend snapshot
	// must not drop today/week/month history.
	incoming.LLMTokenUsageByDay = ondisk.LLMTokenUsageByDay
	// Per-task lifetime token totals are written only by the usage flush.
	incoming.LLMTaskTokenUsage = ondisk.LLMTaskTokenUsage

	// ── Working directory (SetTabWorkingDir for local tab) ──
	// Only PatchConfigFields should modify this. A stale frontend snapshot
	// must not accidentally set it to a Project Tab's directory.
	if incoming.WorkingDirectory != ondisk.WorkingDirectory {
		restored = append(restored, fmt.Sprintf("working_directory(%s->%s)", incoming.WorkingDirectory, ondisk.WorkingDirectory))
	}
	incoming.WorkingDirectory = ondisk.WorkingDirectory

	// The desktop pet menu owns this flag. A settings snapshot does not know
	// the field until the generated frontend model includes it, and a full
	// save would otherwise clear a pin the user just turned on.
	if incoming.PetPositionLocked != ondisk.PetPositionLocked {
		restored = append(restored, "pet_position_locked")
	}
	incoming.PetPositionLocked = ondisk.PetPositionLocked

	// Drag, border patrol, hide, and exit write the origin from the live
	// window. The settings form still has the coordinates from when it was
	// opened, and a missing JSON field decodes as zero, so a full save would
	// put her back on the old screen. A backup restore skips this function.
	if incoming.FloatingBtnX != ondisk.FloatingBtnX ||
		incoming.FloatingBtnY != ondisk.FloatingBtnY ||
		incoming.FloatingBtnPositionSet != ondisk.FloatingBtnPositionSet {
		restored = append(restored, "floating_btn_position")
	}
	incoming.FloatingBtnX = ondisk.FloatingBtnX
	incoming.FloatingBtnY = ondisk.FloatingBtnY
	incoming.FloatingBtnPositionSet = ondisk.FloatingBtnPositionSet

	if len(restored) > 0 {
		log.Printf("[config] SaveConfig:preserved_backend_fields=%v", restored)
	}
}

func (a *App) SaveConfig(config corelib.AppConfig) error {
	// SaveConfig sanitizes nested slices and maps in place. Its value argument
	// can still share backing storage with a caller's prior LoadConfig result,
	// so take ownership before acquiring the writer lock. Otherwise concurrent
	// full saves can mutate a snapshot while another save is serializing it.
	config = cloneAppConfigForMutation(config)
	corelib.ApplyZhipuCodingConfigMigration(&config)
	remapLegacyZhipuCodingProfileModels(config.MaclawLLMProfiles, config.MaclawLLMProviders)
	lockStart := time.Now()
	a.configMu.Lock()
	lockWait := time.Since(lockStart)
	if lockWait > 50*time.Millisecond {
		log.Printf("[config] SaveConfig:lock_wait=%s", lockWait)
	}
	start := time.Now()
	log.Printf("[config] SaveConfig:start")

	path, err := a.getConfigPath()
	if err != nil {
		a.unlockConfigAbort(config)
		log.Printf("[config] SaveConfig:get_path_failed after=%s err=%v", time.Since(start), err)
		return err
	}
	log.Printf("[config] SaveConfig:path=%q configured_data_dir=%q configured_working_dir=%q", path, strings.TrimSpace(config.DataDir), strings.TrimSpace(config.WorkingDirectory))
	if err := a.migrateLegacyConfigLocked(path); err != nil {
		a.invalidateConfigCacheLocked()
		a.unlockConfigAbort(config)
		log.Printf("[config] SaveConfig:migrate_failed after=%s err=%v", time.Since(start), err)
		return err
	}
	if a.configCacheValid && !a.configCacheMatchesDisk() {
		a.invalidateConfigCacheLocked()
	}
	// Sanitize: Ensure Custom models have a name (prevent empty tab button)
	sanitizeCustomNames := func(models []corelib.ModelConfig) {
		for i := range models {
			if models[i].IsCustom && strings.TrimSpace(models[i].ModelName) == "" {
				models[i].ModelName = "Custom"
			}
		}
	}
	sanitizeCustomNames(config.Claude.Models)
	sanitizeCustomNames(config.Codex.Models)
	sanitizeCustomNames(config.Opencode.Models)
	sanitizeCustomNames(config.CodeBuddy.Models)
	sanitizeCustomNames(config.IFlow.Models)
	sanitizeCustomNames(config.Kilo.Models)
	removeDisallowedCodingToolProviders(&config)
	sanitizeCodingToolSelection(&config)
	config.SubAgentConcurrency = corelib.NormalizeSubAgentConcurrency(config.SubAgentConcurrency)
	config.BubaoMaxConcurrentTasks = corelib.NormalizeBubaoMaxConcurrentTasks(config.BubaoMaxConcurrentTasks)
	config.RemoteHeartbeatSec = corelib.NormalizeRemoteHeartbeatIntervalSec(config.RemoteHeartbeatSec)
	normalizeConfigTimeouts(&config)
	sanitizePetConfig(&config)
	// Load old config to compare for sync logic.
	// Use the in-memory configCache (authoritative under configMu) rather than
	// re-reading from disk  - avoids Windows SHARING_VIOLATION if an antivirus
	// or sync tool has the file open, and avoids the edge case where the file
	// doesn't exist yet (first run).
	var oldConfig corelib.AppConfig
	oldConfigLoaded := false
	if a.configCacheValid {
		oldConfig = a.configCache
		oldConfigLoaded = true
	} else if configStore := a.configStoreForPath(path); configStore != nil {
		if _, statErr := os.Stat(configStore.StoragePath()); statErr == nil {
			if loaded, loadErr := configStore.LoadConfig(); loadErr == nil {
				oldConfig = loaded
				oldConfigLoaded = true
			}
		}
	}
	config.LLMPromptCache = config.LLMPromptCache.WithDefaults()
	oldCacheConfig := corelib.DefaultLLMPromptCacheConfig()
	if oldConfigLoaded {
		oldCacheConfig = oldConfig.LLMPromptCache
	}
	if err := migrateLLMPromptCacheDirIfNeeded(oldCacheConfig, config.LLMPromptCache); err != nil {
		a.invalidateConfigCacheLocked()
		a.unlockConfigAbort(config)
		log.Printf("[config] SaveConfig:llm_cache_migrate_failed after=%s err=%v", time.Since(start), err)
		return err
	}
	if strings.TrimSpace(oldConfig.DefaultLaunchMode) != "" && !userDataMigrationIsConfigRestore(a) {
		config.DefaultLaunchMode = oldConfig.DefaultLaunchMode
	}
	// ── Backend-owned field preservation ──────────────────────────────────
	// The frontend SaveConfig receives a full config snapshot that may be
	// stale by the time it arrives (user opened model settings, edited API
	// keys, then clicked Save  - meanwhile backend goroutines updated
	// credentials, LLM provider state, onboarding flags via PatchConfig).
	// Without this, the stale snapshot would overwrite concurrent updates.
	//
	// Strategy: unconditionally restore a small set of backend-owned fields
	// from the authoritative on-disk config. These fields are only modified
	// by backend goroutines through PatchConfig (which is atomic under
	// configMu). The frontend must use PatchConfigFields to modify them.
	if oldConfigLoaded && !userDataMigrationIsConfigRestore(a) {
		preserveBackendOwnedFields(&config, &oldConfig)
	}
	if a.shouldPreserveHubManagedSecurity(oldConfig) {
		clientsecurity.PreserveHubManagedSecurityConfig(oldConfig, &config)
	} else if a.hubSecurityExplicitlyCentralizedFalse() {
		config.HubSecurityCentralized = false
	}
	// Sync all apikeys across all tools before saving
	syncStart := time.Now()
	if !userDataMigrationIsConfigRestore(a) {
		syncAllProviderApiKeys(a, &oldConfig, &config)
	}
	log.Printf("[config] SaveConfig:sync_api_keys=%s", time.Since(syncStart))
	corelib.SetLogDetailEnabled(config.LogDetailEnabled)
	memory.SetMemoryRecallLogEnabled(config.MemoryRecallLogEnabled)
	SetMemoryDiagnosticsEnabled(config.MemoryDiagnosticsEnabled)
	policyModeChanged := a.policyEngine != nil && config.SecurityPolicyMode != oldConfig.SecurityPolicyMode
	floatingChanged := floatingAppearanceChanged(oldConfig, config)
	motionChanged := floatingMotionChanged(oldConfig, config)
	soundChanged := floatingSoundChanged(oldConfig, config)
	positionLockChanged := floatingPositionLockChanged(oldConfig, config)
	devicePetChanged := !oldConfigLoaded || devicePetProfileChanged(oldConfig, config)
	buddyPetChanged := !oldConfigLoaded || buddyPetAssetChanged(oldConfig, config)
	hardwareCustomPetsDisabled := oldConfig.HardwareAllowCustomPets && !config.HardwareAllowCustomPets
	hardwareWelcomeChanged := !oldConfigLoaded || hardwareWelcomeConfigChanged(oldConfig, config)
	hardwareVolumeChanged := !oldConfigLoaded || hardwareVolumeChanged(oldConfig, config)
	hardwareBrightnessChanged := !oldConfigLoaded || hardwareBrightnessChanged(oldConfig, config)
	hubClient := (*RemoteHubClient)(nil)
	if a.remoteSessions != nil {
		hubClient = a.remoteSessions.hubClient
	}
	if positionLockChanged {
		// Still holding configMu. A backup restore becomes the newest pin
		// before a menu patch waiting on this lock is allowed to store the
		// click it captured earlier.
		rememberPetPositionLock(config.PetPositionLocked)
	}
	// Unified epilogue: publish cache → unlock → post-unlock drains → disk write.
	// See config_txn.go protocol.
	writeStart := time.Now()
	if err := a.unlockConfigAndFinish(config, path, true); err != nil {
		a.configMu.Lock()
		a.invalidateConfigCacheLocked()
		a.configMu.Unlock()
		log.Printf("[config] SaveConfig:save_to_path_failed after=%s err=%v", time.Since(writeStart), err)
		return err
	}
	log.Printf("[config] SaveConfig:save_to_path=%s", time.Since(writeStart))

	stepStart := time.Now()
	a.refreshPowerOptimizationStateFromConfig(config)
	log.Printf("[config] SaveConfig:refresh_power_optimization=%s", time.Since(stepStart))
	stepStart = time.Now()
	a.refreshWorkstationMode(config)
	log.Printf("[config] SaveConfig:refresh_workstation_mode=%s", time.Since(stepStart))
	a.syncEvolutionPipelineFromConfig(config)
	// Apply user-configured working directory change immediately.
	corelib.SetWorkspaceDir(config.WorkingDirectory)
	if policyModeChanged {
		stepStart = time.Now()
		a.policyEngine.SetMode(config.SecurityPolicyMode)
		log.Printf("[config] SaveConfig:set_policy_mode=%s", time.Since(stepStart))
	}
	if OnConfigChanged != nil {
		go OnConfigChanged(config)
	}
	if floatingChanged {
		go func(cfg corelib.AppConfig) {
			if cfg.PetEnabled {
				if fa := a.ensureFloatingAssistant(); fa != nil {
					fa.RefreshAppearance(cfg)
				}
				return
			}
			if fa := a.existingFloatingAssistant(); fa != nil {
				fa.RefreshAppearance(cfg)
			}
		}(config)
	}
	if !floatingChanged && (soundChanged || motionChanged || positionLockChanged) {
		go func(cfg corelib.AppConfig) {
			if fa := a.existingFloatingAssistant(); fa != nil {
				// Keep the requested sound preference current before recalculating
				// quiet/reduced-motion policy for the live window.
				if soundChanged {
					fa.UpdateSoundConfig(cfg)
				}
				if motionChanged {
					fa.UpdateMotionConfig(cfg)
				}
				if positionLockChanged {
					applyPetPositionLock(fa, cfg.PetPositionLocked)
				}
			}
		}(config)
	}
	if !floatingChanged && floatingVoiceCompanionChanged(oldConfig, config) {
		a.syncPetVoiceCompanion()
	}
	if (devicePetChanged && !config.HardwareAllowCustomPets || hardwareCustomPetsDisabled) && a.thirdPartyGateway != nil {
		// Local Gateway mode has no Hub relay; broadcast to paired devices
		// directly so they follow the same settings change in real time. Runs
		// outside the hubClient guard because local mode may have no Hub client.
		go func(cfg corelib.AppConfig) {
			a.thirdPartyGateway.broadcastPetProfile(a.devicePetProfileForConfig(cfg))
		}(config)
	}
	if buddyPetChanged {
		// The USB companion always mirrors the GUI pet, independent of the
		// hardware gateway's custom-pet policy.
		go a.refreshBuddyPetForConfig(config)
	}
	if hubClient != nil {
		if oldConfigLoaded && oldConfig.RemoteHeartbeatSec != config.RemoteHeartbeatSec {
			hubClient.InvalidateHeartbeatIntervalCache()
		}
		go func(client *RemoteHubClient, cfg corelib.AppConfig, syncPet, syncWelcome, syncVolume, syncBrightness bool) {
			if client.IsConnected() {
				if syncPet {
					if err := client.SendDeviceGatewayPetProfile(cfg); err != nil {
						log.Printf("[device-pet] profile sync failed: %v", err)
					}
				}
				if syncWelcome {
					if err := a.SyncHardwareWelcome(); err != nil {
						log.Printf("[device-welcome] configuration sync failed: %v", err)
					}
				}
				if syncVolume {
					if err := a.SyncHardwareVolume(); err != nil {
						log.Printf("[device-volume] configuration sync failed: %v", err)
					}
				}
				if syncBrightness {
					if err := a.SyncHardwareBrightness(); err != nil {
						log.Printf("[device-brightness] configuration sync failed: %v", err)
					}
				}
				client.SyncLaunchProjects()
			}
		}(hubClient, config, (devicePetChanged && !config.HardwareAllowCustomPets) || hardwareCustomPetsDisabled, hardwareWelcomeChanged, hardwareVolumeChanged, hardwareBrightnessChanged)
	}
	log.Printf("[config] SaveConfig:done total=%s config_path=%q configured_data_dir=%q configured_working_dir=%q effective_base_dir=%q effective_data_dir=%q ai_conversation=%q",
		time.Since(start), path, strings.TrimSpace(config.DataDir), strings.TrimSpace(config.WorkingDirectory), a.getMaclawBaseDir(), a.GetDataDir(), filepath.Join(a.GetDataDir(), "ai_assistant_conversation.json"))
	return nil
}

// SkillEvolutionStatus is the Wails-facing snapshot of the desktop EvolutionPipeline.
type SkillEvolutionStatus struct {
	PipelineStarted        bool   `json:"pipeline_started"`
	PendingSkills          int    `json:"pending_skills"`
	CoalescedNotifications uint64 `json:"coalesced_notifications"`
	DroppedNotifications   uint64 `json:"dropped_notifications"`
	ProcessedRequests      int    `json:"processed_requests"`
	EnableRepair           bool   `json:"enable_repair"`
	EnableOptimizer        bool   `json:"enable_optimizer"`
	EnablePromoter         bool   `json:"enable_promoter"`
	RepairCooldown         string `json:"repair_cooldown"`
	HasRepairHook          bool   `json:"has_repair_hook"`
	HasOptimizer           bool   `json:"has_optimizer"`
	HasPromoter            bool   `json:"has_promoter"`
	MaxConcurrentWorkers   int    `json:"max_concurrent_workers"`
	RepairCooldownHours    int    `json:"repair_cooldown_hours"`
	// EnvDisabled is true when MACLAW_DISABLE_SKILL_EVOLUTION is set.
	EnvDisabled bool `json:"env_disabled"`
	// ConfigEnabled is the effective skill_evolution_enabled setting
	// (default-on; only an explicit false opts out).
	ConfigEnabled                  bool `json:"config_enabled"`
	ObservationEnabled             bool `json:"observation_enabled"`
	MaxConcurrentWorkersConfigured int  `json:"max_concurrent_workers_configured"`
	WorkerTimeoutSeconds           int  `json:"worker_timeout_seconds"`
	// ConfigDisabled is true when the user turned off evolution in settings.
	ConfigDisabled bool `json:"config_disabled"`
	// Disabled is true when evolution is fully suppressed (env and/or config).
	Disabled bool `json:"disabled"`
	// Audit fields expose local JSONL sink health to the GUI.
	AuditAvailable           bool                            `json:"audit_available"`
	LastAuditError           string                          `json:"last_audit_error,omitempty"`
	AuditFailureCount        uint64                          `json:"audit_failure_count"`
	LastAuditSuccessAt       string                          `json:"last_audit_success_at,omitempty"`
	OldestPendingAt          string                          `json:"oldest_pending_at,omitempty"`
	QueueWaitSeconds         int                             `json:"queue_wait_seconds"`
	FailureSummaries         []skill.EvolutionFailureSummary `json:"failure_summaries,omitempty"`
	ActiveSkills             int                             `json:"active_skills"`
	CancelledRequests        uint64                          `json:"cancelled_requests"`
	TimedOutRequests         uint64                          `json:"timed_out_requests"`
	PendingCompensations     int                             `json:"pending_compensations"`
	CompensationQueueHealthy bool                            `json:"compensation_queue_healthy"`
	CompensationQueueError   string                          `json:"compensation_queue_error,omitempty"`
	Requests                 []skill.EvolutionRequestStatus  `json:"requests,omitempty"`
}

// ListSkillEvolutionCompensations returns operator-safe pending rollback
// summaries. It never exposes the durable YAML/config/draft snapshots.
func (a *App) ListSkillEvolutionCompensations() map[string]interface{} {
	out := map[string]interface{}{"ok": true, "items": []skill.EvolutionCompensationSummary{}}
	items, err := skill.ListEvolutionCompensationSummaries()
	if err != nil {
		out["ok"] = false
		out["error"] = skill.SummarizeEvolutionCompensationError(err)
		out["fail_closed"] = true
		return out
	}
	out["items"] = items
	out["count"] = len(items)
	return out
}

// RetrySkillEvolutionCompensation retries one explicitly selected durable
// compensation. The request ID, Skill and action must all match exactly;
// confirm is required so this endpoint cannot be triggered accidentally by a
// stale read-only queue refresh.
func (a *App) RetrySkillEvolutionCompensation(requestID, skillName, action string, confirm bool) map[string]interface{} {
	out := map[string]interface{}{"ok": false, "request_id": strings.TrimSpace(requestID), "skill": strings.TrimSpace(skillName), "action": strings.TrimSpace(action), "recovered": false}
	if !confirm {
		out["error"] = "confirm=true is required"
		out["fail_closed"] = true
		return out
	}
	if a == nil {
		out["error"] = "app not initialized"
		out["fail_closed"] = true
		return out
	}
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		out["error"] = skill.SummarizeEvolutionCompensationError(err)
		out["fail_closed"] = true
		return out
	}
	a.ensureEvolutionPipeline()
	summary, recovered, err := skill.RetryEvolutionCompensation(requestID, skillName, action, a.evolutionPipeline)
	out["summary"] = summary
	out["recovered"] = recovered
	if err != nil {
		out["error"] = skill.SummarizeEvolutionCompensationError(err)
		out["fail_closed"] = true
		return out
	}
	out["ok"] = true
	return out
}

// ClearSkillEvolutionCompensation removes one committed compensation after
// verifying its declared post-commit artifacts are already gone. It never
// discards an uncommitted rollback snapshot and always requires confirmation.
func (a *App) ClearSkillEvolutionCompensation(requestID, skillName, action string, confirm bool) map[string]interface{} {
	out := map[string]interface{}{"ok": false, "request_id": strings.TrimSpace(requestID), "skill": strings.TrimSpace(skillName), "action": strings.TrimSpace(action)}
	if !confirm {
		out["error"] = "confirm=true is required"
		out["fail_closed"] = true
		return out
	}
	if a == nil {
		out["error"] = "app not initialized"
		out["fail_closed"] = true
		return out
	}
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		out["error"] = skill.SummarizeEvolutionCompensationError(err)
		out["fail_closed"] = true
		return out
	}
	summary, err := skill.ClearEvolutionCompensationManually(requestID, skillName, action)
	out["summary"] = summary
	if err != nil {
		out["error"] = skill.SummarizeEvolutionCompensationError(err)
		out["fail_closed"] = true
		return out
	}
	out["ok"] = true
	return out
}

// ListSkillYAMLBackups returns Versioner backup versions for a named skill's SkillDir.
func (a *App) ListSkillYAMLBackups(skillName string) map[string]interface{} {
	out := map[string]interface{}{
		"ok":       true,
		"skill":    skillName,
		"versions": []int{},
		"latest":   0,
	}
	entry, err := a.findNLSkillEntry(skillName)
	if err != nil {
		out["ok"] = false
		out["error"] = err.Error()
		return out
	}
	dir := strings.TrimSpace(entry.SkillDir)
	if dir == "" {
		out["ok"] = false
		out["error"] = "skill has no skill_dir (not file-backed)"
		return out
	}
	v := &skill.Versioner{}
	versions := v.ListVersions(dir)
	out["skill_dir"] = dir
	out["versions"] = versions
	out["latest"] = v.LatestVersion(dir)
	return out
}

// RestoreSkillYAMLBackup restores skill.yaml from Versioner backup v{version}.
// version<=0 means latest. confirm must be true. Always pre-backs up current first.
func (a *App) RestoreSkillYAMLBackup(skillName string, version int, confirm bool) map[string]interface{} {
	out := map[string]interface{}{
		"ok":      false,
		"skill":   skillName,
		"version": version,
	}
	if !confirm {
		out["error"] = "confirm=true is required"
		return out
	}
	if a == nil || a.skillExecutor == nil {
		out["error"] = "skill executor not initialized"
		return out
	}
	a.skillExecutor.suspendStatusOverlayPersistence()
	defer a.skillExecutor.resumeStatusOverlayPersistence()
	entry, err := a.findNLSkillEntry(skillName)
	if err != nil {
		out["error"] = err.Error()
		return out
	}
	dir := strings.TrimSpace(entry.SkillDir)
	if dir == "" {
		out["error"] = "skill has no skill_dir (not file-backed)"
		return out
	}
	// SkillCommitter invokes a definition writer only when a current YAML
	// definition exists (that is its normal update contract). Reject an
	// incomplete directory up front so a missing current file cannot turn a
	// requested restore into a config/index-only commit that never writes the
	// selected backup.
	if _, err := readSkillDefinitionBytes(dir); err != nil {
		out["error"] = "read current skill definition: " + err.Error()
		return out
	}
	if err := ensureSkillEvolutionMutationAdmission(a, entry.Name); err != nil {
		out["error"] = err.Error()
		out["state"] = "blocked"
		return out
	}
	// Version restore changes the authoritative YAML and registry/index view.
	// Serialize the complete commit with installs/deletes/status writes, then
	// repeat admission after waiting so a newly-pending compensation cannot be
	// bypassed by a stale pre-lock check.
	a.installMutex.Lock()
	defer a.installMutex.Unlock()
	if err := ensureSkillEvolutionMutationAdmission(a, entry.Name); err != nil {
		out["error"] = err.Error()
		out["state"] = "blocked"
		return out
	}
	requestID := fmt.Sprintf("evo_restore_%d", time.Now().UnixNano())
	configRevision := skillEvolutionConfigRevision(a)
	if err := skill.RecordEvolutionEventStrict("skill:yaml_restore_started", map[string]string{
		"skill": skillName, "action": "yaml_restore", "decision": "apply", "via": "operator",
		"request_id": requestID, "attempt": "1", "config_revision": configRevision, "schema_version": "2", "evidence_mode": "none",
	}, "desktop"); err != nil {
		out["error"] = "audit unavailable: " + err.Error()
		return out
	}
	// YAML restore does not intentionally change the config overlay, but the
	// compensation record must still carry the exact pre-operation snapshot.
	// Do not reconstruct it from loadSkills after a failed index refresh: that
	// view may be stale or may already reflect the partially restored file.
	loadedSkills := a.skillExecutor.loadSkills()
	originalSkills := make([]corelib.NLSkillEntry, len(loadedSkills))
	for i := range loadedSkills {
		if cp := skill.CloneNLSkillEntry(&loadedSkills[i]); cp != nil {
			originalSkills[i] = *cp
		}
	}
	v := &skill.Versioner{}
	var written string
	var restored, pre int
	auditData := map[string]string{
		"skill": skillName, "action": "yaml_restore", "decision": "applied",
		"request_id": requestID, "attempt": "1", "config_revision": configRevision,
		"schema_version": "2", "evidence_mode": "real",
	}
	// Versioner.Restore* performs the selected backup copy and creates a
	// reversible pre-image. It is invoked inside SkillCommitter's definition
	// writer so config/index/audit failures restore the exact original bytes.
	committer := &skill.SkillCommitter{
		SkillLoader: func() []corelib.NLSkillEntry { return a.skillExecutor.loadSkills() },
		SkillSaver: func(entries []corelib.NLSkillEntry) error {
			return a.skillExecutor.withSkillListMutate(func() error { return a.skillExecutor.saveSkills(entries) })
		},
		RollbackSkillSaver: func(entries []corelib.NLSkillEntry) error {
			return a.skillExecutor.withSkillListMutate(func() error { return a.skillExecutor.restoreSkillsSnapshot(entries) })
		},
		DefinitionWriter: func(*corelib.NLSkillEntry) error {
			if version <= 0 {
				written, restored, pre, err = v.RestoreLatest(dir, true)
			} else {
				written, pre, err = v.RestoreVersion(dir, version, true)
				restored = version
			}
			if err == nil {
				auditData["backup_version"] = fmt.Sprintf("%d", pre)
				auditData["restored_version"] = fmt.Sprintf("%d", restored)
				auditData["written_path"] = written
			}
			return err
		},
		IndexRefresher: func() error { return a.refreshSkillIndexesAfterMutationChecked(skillName) },
		FinalAuditor: func(event string, data map[string]string) error {
			return skill.RecordEvolutionEventStrict(event, data, "desktop")
		},
		ConfigRevision: configRevision,
	}
	// Restore changes only the authoritative YAML; the config entry is passed
	// through unchanged while the committer still snapshots it for rollback.
	commitCtx := skill.WithEvolutionRequestMetadata(context.Background(), requestID, 1)
	result := committer.Commit(commitCtx, entry.Name, entry, "skill:yaml_restore", auditData)
	if result.State != "committed" || result.CleanupStatus != "clear" {
		out["state"] = result.State
		out["cleanup_status"] = result.CleanupStatus
		out["error"] = fmt.Sprintf("YAML restore not committed: %s (%s)", result.State, result.FailureReason)
		return out
	}
	out["ok"] = true
	out["version"] = restored
	out["written_path"] = written
	out["pre_backup_version"] = pre
	out["message"] = fmt.Sprintf("restored skill.yaml from v%d (current saved as v%d)", restored, pre)
	return out
}

// findNLSkillEntry locates a skill by name in the desktop skill executor list.
func (a *App) findNLSkillEntry(skillName string) (*corelib.NLSkillEntry, error) {
	if a == nil {
		return nil, fmt.Errorf("app not initialized")
	}
	skillName = strings.TrimSpace(skillName)
	if skillName == "" {
		return nil, fmt.Errorf("skill name is required")
	}
	a.ensureSkillRunner()
	if a.skillExecutor == nil {
		return nil, fmt.Errorf("skill executor not initialized")
	}
	// loadSkills is self-synchronized; do not hold skillExecutor.mu (configMu inversion).
	skills := a.skillExecutor.loadSkills()
	for i := range skills {
		if skills[i].MatchesName(skillName) || skills[i].Name == skillName {
			cp := skill.CloneNLSkillEntry(&skills[i])
			if cp == nil {
				e := skills[i]
				return &e, nil
			}
			return cp, nil
		}
	}
	return nil, fmt.Errorf("skill %q not found", skillName)
}

// ApplySkillMaintenanceAction applies one approved maintenance draft action.
// kind: improve_contract | merge_duplicate
// skill: primary skill name
// relatedSkill: required for merge_duplicate (the other skill in the pair)
// confirm: must be true for real apply (dry_run=false)
// allowDuplicateRetire: required for merge_duplicate real apply
// saveSkillListForMaintenance is indirected so tests can exercise both the
// forward config write and the rollback write without touching disk globally.
var saveSkillListForMaintenance = func(exec *SkillExecutor, skills []corelib.NLSkillEntry) error {
	return exec.saveSkills(skills)
}

func (a *App) ApplySkillMaintenanceAction(kind, skillName, relatedSkill string, confirm, allowDuplicateRetire bool) map[string]interface{} {
	out := map[string]interface{}{
		"ok":      false,
		"action":  kind,
		"skill":   skillName,
		"related": relatedSkill,
	}
	if a == nil {
		out["error"] = "app not initialized"
		return out
	}
	a.ensureSkillRunner()
	if a.skillExecutor == nil {
		out["error"] = "skill executor not initialized"
		return out
	}
	// Drain asynchronous status-overlay writers before taking installMutex;
	// otherwise a writer waiting on the same mutex could deadlock the drain.
	a.skillExecutor.suspendStatusOverlayPersistence()
	defer a.skillExecutor.resumeStatusOverlayPersistence()
	// Maintenance computes a full-list mutation before entering SkillCommitter.
	// Serialize that planning snapshot with legacy/install/delete writers so a
	// concurrent mutation cannot be overwritten by the captured `updated` list.
	a.installMutex.Lock()
	defer a.installMutex.Unlock()
	if strings.TrimSpace(skillName) == "" {
		out["error"] = "skill is required"
		return out
	}
	if err := ensureSkillEvolutionMutationAdmission(a, skillName); err != nil {
		out["error"] = err.Error()
		out["state"] = "blocked"
		return out
	}
	requestID := fmt.Sprintf("evo_maintenance_%d", time.Now().UnixNano())
	configRevision := skillEvolutionConfigRevision(a)
	if !confirm {
		_, res := skill.ApplyTargetedMaintenanceAction(a.skillExecutor.loadSkills(), kind, skillName, relatedSkill, false, false, allowDuplicateRetire)
		out["result"], out["error"], out["message"] = res.Result, res.Error, res.Message
		out["ok"] = res.OK
		return out
	}
	original := a.skillExecutor.loadSkills()
	updated := append([]corelib.NLSkillEntry(nil), original...)
	var res skill.TargetedMaintenanceApplyResult
	var patchDraft *skill.SkillMaintenancePatchDraft
	fileBackedContract := false
	contractSkillDir := ""
	if strings.EqualFold(strings.TrimSpace(kind), skill.MaintenanceActionImproveContract) {
		for _, item := range original {
			if item.Name == skillName || item.MatchesName(skillName) {
				contractSkillDir = strings.TrimSpace(item.SkillDir)
				fileBackedContract = contractSkillDir != ""
				break
			}
		}
	}
	if fileBackedContract {
		updated, res = skill.ApplyTargetedMaintenanceAction(original, kind, skillName, relatedSkill, true, true, allowDuplicateRetire)
		patchDraft = res.PatchDraft
		if patchDraft == nil {
			out["result"], out["error"], out["message"] = res.Result, res.Error, res.Message
			return out
		}
		for i := range updated {
			if updated[i].Name == skillName || updated[i].MatchesName(skillName) {
				updated[i].RequiredArgs = append([]string(nil), patchDraft.RequiredArgs...)
				updated[i].Params = append([]corelib.NLSkillParam(nil), patchDraft.Params...)
				break
			}
		}
	} else {
		updated, res = skill.ApplyTargetedMaintenanceAction(original, kind, skillName, relatedSkill, false, true, allowDuplicateRetire)
	}
	var rollbackCleanupPaths []string
	if fileBackedContract {
		// ApplyFileBackedContractPatch creates the next Versioner backup inside
		// DefinitionWriter. Record its deterministic path in the pre-image so a
		// later index/audit failure can remove only this transaction's artifact.
		versioner := &skill.Versioner{}
		next := versioner.LatestVersion(contractSkillDir) + 1
		base := "skill.yaml"
		if _, err := os.Stat(filepath.Join(contractSkillDir, base)); err != nil {
			if _, ymlErr := os.Stat(filepath.Join(contractSkillDir, "skill.yml")); ymlErr == nil {
				base = "skill.yml"
			}
		}
		candidate := filepath.Join(contractSkillDir, fmt.Sprintf("%s.v%d", base, next))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			rollbackCleanupPaths = []string{candidate}
		}
	}
	if !res.OK || res.Result.ExecutedCount == 0 && patchDraft == nil {
		out["result"], out["error"], out["message"] = res.Result, res.Error, res.Message
		if res.OK && res.Result.ExecutedCount == 0 && patchDraft == nil {
			// A confirmed maintenance action that produced no effective change is
			// an idempotent terminal result. Do not create a compensation row,
			// refresh indexes, or emit an applied audit event.
			out["state"] = "skipped"
			out["cleanup_status"] = "clear"
			out["ok"] = true
			out["message"] = "no changes required"
			out["request_id"] = requestID
			return out
		}
		out["ok"] = res.OK
		return out
	}
	// Emit the started audit only after planning proves that this confirmed
	// action changes something. A no-op must remain genuinely side-effect free:
	// no compensation, index refresh, final audit, or misleading "started"
	// event should be recorded.
	startAudit := map[string]string{"skill": skillName, "action": kind, "decision": "apply", "via": "operator", "request_id": requestID, "attempt": "1", "config_revision": configRevision, "schema_version": "2", "evidence_mode": "none"}
	if err := skill.RecordEvolutionEventStrict("skill:maintenance_apply_started", startAudit, "desktop"); err != nil {
		out["error"] = "audit unavailable: " + err.Error()
		return out
	}
	auditData := map[string]string{"skill": skillName, "related_skill": relatedSkill, "action": kind, "decision": "applied", "via": "operator", "request_id": requestID, "attempt": "1", "config_revision": configRevision, "schema_version": "2", "evidence_mode": "real"}
	auditData["explanation"] = fmt.Sprintf("action=%s related=%s msg=%s", kind, relatedSkill, res.Message)
	committer := &skill.SkillCommitter{
		SkillLoader: func() []corelib.NLSkillEntry { return a.skillExecutor.loadSkills() },
		SkillSaver: func(entries []corelib.NLSkillEntry) error {
			return a.skillExecutor.withSkillListMutate(func() error { return saveSkillListForMaintenance(a.skillExecutor, entries) })
		},
		RollbackSkillSaver: func(entries []corelib.NLSkillEntry) error {
			// Rollback receives the authoritative pre-image. Bypass the normal
			// anti-wipe/overlay projection so a failed maintenance mutation cannot
			// retain newly-created entries or silently drop fields from the snapshot.
			return a.skillExecutor.withSkillListMutate(func() error { return a.skillExecutor.restoreSkillsSnapshot(entries) })
		},
		EntriesMutator: func(_ []corelib.NLSkillEntry) ([]corelib.NLSkillEntry, error) {
			return updated, nil
		},
		CompensationMutator: func(record *skill.EvolutionCompensationRecord) {
			if len(rollbackCleanupPaths) > 0 {
				record.SetRollbackCleanupPaths(rollbackCleanupPaths)
			}
		},
		DefinitionWriterWithCompensation: func(entry *corelib.NLSkillEntry, record *skill.EvolutionCompensationRecord) error {
			if !fileBackedContract || patchDraft == nil {
				return nil
			}
			_, path, err := skill.ApplyFileBackedContractPatch(entry, patchDraft, &skill.Versioner{})
			if err == nil && record != nil && strings.TrimSpace(path) != "" {
				// Preserve rollback artifacts registered by the maintenance planner;
				// the versioned contract file is an additional transaction-owned
				// artifact, not a replacement for the existing cleanup plan.
				rollbackPaths := append([]string(nil), record.RollbackCleanupPaths...)
				rollbackPaths = append(rollbackPaths, path)
				record.SetRollbackCleanupPaths(rollbackPaths)
			}
			return err
		},
		IndexRefresher: func() error {
			// Every maintenance mutation changes the effective registry entry,
			// including file-backed contract patches. Refreshing the checked
			// index is therefore part of the transaction even when the planner
			// did not set RequiresIndexRefresh explicitly.
			return a.refreshSkillIndexesAfterMutationChecked(skillName)
		},
		FinalAuditor: func(event string, data map[string]string) error {
			return skill.RecordEvolutionEventStrict(event, data, "desktop")
		},
		ConfigRevision:       configRevision,
		SkipIfUnchanged:      !fileBackedContract,
		SkipDefinitionBackup: !fileBackedContract,
	}
	// A merge/delete mutator may remove the requested entry from the published
	// list.  Keep the committer identity stable by falling back to the original
	// pre-image instead of attributing the transaction to an unrelated
	// updated[0] entry (or failing because the target disappeared).
	commitEntry := maintenanceEntryByName(updated, skillName)
	if commitEntry == nil {
		commitEntry = maintenanceEntryByName(original, skillName)
	}
	if commitEntry == nil {
		out["state"] = "rolled_back"
		out["cleanup_status"] = "clear"
		out["error"] = "maintenance primary entry disappeared"
		return out
	}
	commitCtx := skill.WithEvolutionRequestMetadata(context.Background(), requestID, 1)
	commitResult := committer.Commit(commitCtx, skillName, commitEntry, "skill:maintenance_apply", auditData)
	out["result"] = res.Result
	out["requires_index_refresh"] = res.RequiresIndexRefresh
	if res.MergeDraft != nil {
		out["merge_draft"] = res.MergeDraft
	}
	if res.PatchDraft != nil {
		out["patch_draft"] = res.PatchDraft
	}
	if commitResult.State == "skipped" {
		out["state"] = "skipped"
		out["cleanup_status"] = "clear"
		out["ok"] = true
		out["message"] = "no changes required"
		out["request_id"] = commitResult.RequestID
		return out
	}
	if commitResult.State != "committed" || commitResult.CleanupStatus != "clear" {
		out["state"] = commitResult.State
		out["cleanup_status"] = commitResult.CleanupStatus
		out["error"] = fmt.Sprintf("maintenance not committed: %s (%s)", commitResult.State, commitResult.FailureReason)
		return out
	}
	out["ok"] = true
	out["state"] = commitResult.State
	out["cleanup_status"] = commitResult.CleanupStatus
	out["message"] = res.Message
	out["request_id"] = commitResult.RequestID
	out["backup_version"] = commitResult.BackupVersion
	return out
}

func newMaintenanceCompensation(requestID, skillName string, originalSkills []corelib.NLSkillEntry, originalYAML map[string][]byte, reason string) (skill.EvolutionCompensationRecord, error) {
	var entry *corelib.NLSkillEntry
	for i := range originalSkills {
		if originalSkills[i].Name == skillName || originalSkills[i].MatchesName(skillName) {
			entry = skill.CloneNLSkillEntry(&originalSkills[i])
			break
		}
	}
	if entry == nil {
		return skill.EvolutionCompensationRecord{}, fmt.Errorf("skill %q not found in maintenance snapshot", skillName)
	}
	var yamlPath string
	var yamlBackup []byte
	if entry.SkillDir != "" {
		if data, ok := originalYAML[entry.SkillDir]; ok {
			yamlPath, yamlBackup = skillYAMLPath(entry.SkillDir), data
		}
		if yamlPath == "" {
			yamlPath = filepath.Join(entry.SkillDir, "skill.yaml")
		}
	}
	return skill.NewEvolutionCompensationRecord(requestID, entry.Name, "maintenance", yamlPath, yamlBackup, len(yamlBackup) > 0, originalSkills, reason), nil
}

// restoreMaintenanceSnapshots restores the complete config overlay and every
// file-backed definition captured for a maintenance transaction. It is safe
// to call after the mutation lock has been released.
func restoreMaintenanceSnapshots(a *App, originalSkills []corelib.NLSkillEntry, originalYAML map[string][]byte) error {
	if a == nil || a.skillExecutor == nil {
		return fmt.Errorf("skill executor not initialized")
	}
	return a.skillExecutor.withSkillListMutate(func() error {
		if err := saveSkillListForMaintenance(a.skillExecutor, originalSkills); err != nil {
			return fmt.Errorf("restore config: %w", err)
		}
		for dir, data := range originalYAML {
			if err := restoreSkillDefinitionBytes(dir, data); err != nil {
				return fmt.Errorf("restore YAML %s: %w", dir, err)
			}
		}
		return nil
	})
}

// persistMaintenanceCompensation stores the pre-maintenance config/YAML
// snapshot when rollback itself fails. Maintenance actions are single-skill
// operations; the matching skill's definition is sufficient for restart
// recovery while ConfigBackup preserves the full overlay.
func persistMaintenanceCompensation(a *App, requestID, skillName string, originalSkills []corelib.NLSkillEntry, originalYAML map[string][]byte, reason string) error {
	if a == nil {
		return fmt.Errorf("app not initialized")
	}
	var entry *corelib.NLSkillEntry
	for i := range originalSkills {
		if originalSkills[i].Name == skillName || originalSkills[i].MatchesName(skillName) {
			entry = skill.CloneNLSkillEntry(&originalSkills[i])
			break
		}
	}
	if entry == nil {
		return fmt.Errorf("skill %q not found in maintenance snapshot", skillName)
	}
	var yamlPath string
	var yamlBackup []byte
	if entry.SkillDir != "" {
		if data, ok := originalYAML[entry.SkillDir]; ok {
			yamlPath, yamlBackup = skillYAMLPath(entry.SkillDir), data
		}
		if yamlPath == "" {
			yamlPath = filepath.Join(entry.SkillDir, "skill.yaml")
		}
	}
	record := skill.NewEvolutionCompensationRecord(requestID, entry.Name, "maintenance", yamlPath, yamlBackup, len(yamlBackup) > 0, originalSkills, reason)
	return skill.PersistEvolutionCompensation(record)
}

// ListSkillMaintenanceDrafts returns read-only patch/merge review drafts from a
// dry-run of the local skill maintenance plan. Never mutates skills.
func (a *App) ListSkillMaintenanceDrafts() map[string]interface{} {
	out := map[string]interface{}{
		"ok":            true,
		"non_executing": true,
		"boundary":      "read-only maintenance review drafts; no skill was modified",
		"patch_drafts":  []interface{}{},
		"merge_drafts":  []interface{}{},
		"queued_repair": []interface{}{},
	}
	if a == nil {
		out["ok"] = false
		out["error"] = "app not initialized"
		return out
	}
	a.ensureSkillRunner()
	if a.skillExecutor == nil {
		out["ok"] = false
		out["error"] = "skill executor not initialized"
		return out
	}
	skills := a.skillExecutor.loadSkills()
	drafts := skill.CollectMaintenanceReviewDrafts(skills, skill.SkillMaintenancePlanOptions{
		Now:        time.Now(),
		MaxActions: 40,
	})
	out["generated_at"] = drafts.GeneratedAt
	out["plan_summary"] = drafts.PlanSummary
	out["plan_actions"] = drafts.PlanActions
	out["patch_drafts"] = drafts.PatchDrafts
	out["merge_drafts"] = drafts.MergeDrafts
	out["queued_repair"] = drafts.QueuedRepair
	out["patch_count"] = len(drafts.PatchDrafts)
	out["merge_count"] = len(drafts.MergeDrafts)
	return out
}

// ListSkillEvolutionAudit returns the newest durable evolution audit rows
// (JSONL under ~/.maclaw/skill_evolution/audit.jsonl). limit defaults to 50.
func (a *App) ListSkillEvolutionAudit(limit int) []map[string]interface{} {
	events, err := skill.ListEvolutionAudit(skill.DefaultEvolutionAuditPath(), limit)
	if err != nil || len(events) == 0 {
		return []map[string]interface{}{}
	}
	out := make([]map[string]interface{}, 0, len(events))
	for _, ev := range events {
		row := map[string]interface{}{
			"timestamp":   ev.Timestamp,
			"kind":        ev.Kind,
			"skill":       ev.Skill,
			"explanation": ev.Explanation,
			"source":      ev.Source,
		}
		if ev.RequestID != "" {
			row["request_id"] = ev.RequestID
		}
		if ev.Attempt != "" {
			row["attempt"] = ev.Attempt
		}
		// Optional fields (omitempty in the JSONL): only include when present
		// so older rows keep their original shape.
		if ev.Status != "" {
			row["status"] = ev.Status
		}
		if ev.Via != "" {
			row["via"] = ev.Via
		}
		if ev.Action != "" {
			row["action"] = ev.Action
		}
		if ev.Decision != "" {
			row["decision"] = ev.Decision
		}
		if ev.Reason != "" {
			row["reason"] = ev.Reason
		}
		if ev.Risk != "" {
			row["risk"] = ev.Risk
		}
		if ev.GateStatus != "" {
			row["gate_status"] = ev.GateStatus
		}
		if ev.EvidenceDigest != "" {
			row["evidence_digest"] = ev.EvidenceDigest
		}
		if ev.BackupVersion != "" {
			row["backup_version"] = ev.BackupVersion
		}
		if ev.Operator != "" {
			row["operator"] = ev.Operator
		}
		if ev.Trigger != "" {
			row["trigger"] = ev.Trigger
		}
		if ev.SchemaVersion != "" {
			row["schema_version"] = ev.SchemaVersion
		}
		if ev.ConfigRevision != "" {
			row["config_revision"] = ev.ConfigRevision
		}
		if ev.EvidenceMode != "" {
			row["evidence_mode"] = ev.EvidenceMode
		}
		if ev.FailureReason != "" {
			row["failure_reason"] = ev.FailureReason
		}
		if ev.Termination != "" {
			row["termination"] = ev.Termination
		}
		out = append(out, row)
	}
	return out
}

// GetSkillEvolutionStatus returns desktop skill evolution pipeline diagnostics.
// Wails binding for Skills Management → Evolution settings.
func (a *App) GetSkillEvolutionStatus() SkillEvolutionStatus {
	out := SkillEvolutionStatus{}
	if a == nil {
		return out
	}
	out.EnvDisabled = skill.EvolutionEnvDisabled()
	auditHealth := skill.EvolutionAuditHealth()
	out.AuditAvailable = auditHealth.Available
	out.LastAuditError = auditHealth.LastError
	out.AuditFailureCount = auditHealth.FailureCount
	out.LastAuditSuccessAt = auditHealth.LastSuccessAt
	// A read failure is not permission to mutate Skill definitions. Keep the
	// diagnostic fail-closed as well, so the UI cannot claim automatic evolution
	// is active without an authoritative configuration.
	out.ConfigEnabled = false
	if cfg, err := a.LoadConfig(); err == nil {
		out.RepairCooldownHours = cfg.SkillEvolutionRepairCooldownHours
		if out.RepairCooldownHours <= 0 {
			out.RepairCooldownHours = 1
		}
		out.ConfigEnabled = cfg.IsSkillEvolutionEnabled()
		out.ObservationEnabled = cfg.IsSkillMaintenanceObservationEnabled()
		out.MaxConcurrentWorkersConfigured = cfg.EffectiveSkillEvolutionMaxConcurrentWorkers()
		out.WorkerTimeoutSeconds = cfg.EffectiveSkillEvolutionWorkerTimeoutSeconds()
	}
	out.ConfigDisabled = !out.ConfigEnabled
	out.Disabled = out.EnvDisabled || out.ConfigDisabled
	// Ensure pipeline exists so status reflects live wiring when skills have run.
	// Still build status when kill-switched so operators can see the disabled flag.
	a.ensureEvolutionPipeline()
	if a.evolutionPipeline == nil {
		return out
	}
	st := a.evolutionPipeline.Status()
	out.PipelineStarted = true
	out.PendingSkills = st.PendingSkills
	out.CoalescedNotifications = st.CoalescedNotifications
	out.DroppedNotifications = st.DroppedNotifications
	out.ProcessedRequests = st.ProcessedRequests
	out.EnableRepair = st.EnableRepair && !out.Disabled
	out.EnableOptimizer = st.EnableOptimizer && !out.Disabled
	out.EnablePromoter = st.EnablePromoter && !out.Disabled
	out.RepairCooldown = st.RepairCooldown.String()
	out.HasRepairHook = st.HasRepairHook
	out.HasOptimizer = st.HasOptimizer
	out.HasPromoter = st.HasPromoter
	out.MaxConcurrentWorkers = st.MaxConcurrentWorkers
	out.OldestPendingAt = st.OldestPendingAt
	out.QueueWaitSeconds = st.QueueWaitSeconds
	out.FailureSummaries = st.FailureSummaries
	out.ActiveSkills = st.ActiveSkills
	out.CancelledRequests = st.CancelledRequests
	out.TimedOutRequests = st.TimedOutRequests
	out.PendingCompensations = st.PendingCompensations
	out.CompensationQueueHealthy = st.CompensationQueueHealthy
	out.CompensationQueueError = st.CompensationQueueError
	out.Requests = st.Requests
	return out
}

// CancelSkillEvolution cancels a pending or active background evolution job
// for one skill. It does not cancel the user's skill execution.
func (a *App) CancelSkillEvolution(skillName string) bool {
	if a == nil {
		return false
	}
	a.ensureEvolutionPipeline()
	if a.evolutionPipeline == nil {
		return false
	}
	return a.evolutionPipeline.CancelSkill(skillName)
}

// parseLansengerGroupIDList accepts []string / []any from the settings UI.
func parseLansengerGroupIDList(key string, value interface{}) ([]string, error) {
	switch raw := value.(type) {
	case nil:
		return nil, nil
	case []string:
		ids := make([]string, 0, len(raw))
		for _, id := range raw {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return nil, nil
		}
		return ids, nil
	case []any:
		ids := make([]string, 0, len(raw))
		for _, item := range raw {
			id, ok := item.(string)
			if !ok {
				continue
			}
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			return nil, nil
		}
		return ids, nil
	default:
		return nil, fmt.Errorf("%s must be a string array", key)
	}
}

// parseLansengerGroupPermissionList validates owner-configured group-bot
// permissions. Values are deduplicated after trimming so a hand-edited config
// cannot grow unbounded or accidentally grant the same item multiple times.
func parseLansengerGroupPermissionList(key string, value interface{}, maxItems int) ([]string, error) {
	values, err := parseLansengerGroupIDList(key, value)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
		if maxItems > 0 && len(result) > maxItems {
			return nil, fmt.Errorf("%s exceeds the maximum of %d entries", key, maxItems)
		}
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

// PatchConfigFields is a frontend-safe atomic config patch endpoint.
// It only accepts whitelisted small settings so stale frontend snapshots cannot
// overwrite unrelated config fields while a user toggles general settings.
func (a *App) PatchConfigFields(patch map[string]interface{}) (corelib.AppConfig, error) {
	if len(patch) == 0 {
		return a.LoadConfig()
	}

	boolField := func(key string, value interface{}) (bool, error) {
		v, ok := value.(bool)
		if !ok {
			return false, fmt.Errorf("config field %q must be boolean", key)
		}
		return v, nil
	}
	stringField := func(key string, value interface{}) (string, error) {
		v, ok := value.(string)
		if !ok {
			return "", fmt.Errorf("config field %q must be string", key)
		}
		return v, nil
	}
	intField := func(key string, value interface{}) (int, error) {
		switch v := value.(type) {
		case int:
			return v, nil
		case float64:
			return int(v), nil
		case float32:
			return int(v), nil
		default:
			return 0, fmt.Errorf("config field %q must be number", key)
		}
	}
	floatField := func(key string, value interface{}) (float64, error) {
		switch v := value.(type) {
		case float64:
			return v, nil
		case float32:
			return float64(v), nil
		case int:
			return float64(v), nil
		default:
			return 0, fmt.Errorf("config field %q must be number", key)
		}
	}
	cacheField := func(key string, value interface{}) (corelib.LLMPromptCacheConfig, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return corelib.LLMPromptCacheConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		var cache corelib.LLMPromptCacheConfig
		if err := json.Unmarshal(data, &cache); err != nil {
			return corelib.LLMPromptCacheConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		return cache.WithDefaults(), nil
	}
	semanticRoutingField := func(key string, value interface{}, base corelib.SemanticToolScopeRoutingConfig) (corelib.SemanticToolScopeRoutingConfig, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return corelib.SemanticToolScopeRoutingConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		cfg := base
		// Old/partially materialized configs may have a zero nested struct. Seed
		// only fields omitted by this patch; an explicit zero budget remains an
		// invalid fail-closed configuration.
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(data, &raw)
		defaults := corelib.DefaultSemanticToolScopeRoutingConfig()
		if cfg.Mode == "" {
			if _, present := raw["mode"]; !present {
				cfg.Mode = defaults.Mode
			}
		}
		if cfg.LegacyTextRoute == "" {
			if _, present := raw["legacy_text_route"]; !present {
				cfg.LegacyTextRoute = defaults.LegacyTextRoute
			}
		}
		if cfg.MaxSelections == 0 {
			if _, present := raw["max_selections"]; !present {
				cfg.MaxSelections = defaults.MaxSelections
			}
		}
		if cfg.MaxSchemaTokens == 0 {
			if _, present := raw["max_schema_tokens"]; !present {
				cfg.MaxSchemaTokens = defaults.MaxSchemaTokens
			}
		}
		if cfg.MaxIterations == 0 {
			if _, present := raw["max_iterations"]; !present {
				cfg.MaxIterations = defaults.MaxIterations
			}
		}
		if !cfg.RequireCatalogCoverage {
			if _, present := raw["require_catalog_coverage"]; !present && base == (corelib.SemanticToolScopeRoutingConfig{}) {
				cfg.RequireCatalogCoverage = defaults.RequireCatalogCoverage
			}
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			return corelib.SemanticToolScopeRoutingConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		if _, err := cfg.Normalize(); err != nil {
			return corelib.SemanticToolScopeRoutingConfig{}, fmt.Errorf("config field %q invalid: %w", key, err)
		}
		return cfg, nil
	}
	modelRoutesField := func(key string, value interface{}) (map[string]corelib.ModelRouteConfig, error) {
		if value == nil {
			return nil, nil
		}
		data, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		// Empty object clears routes.
		if string(data) == "null" || string(data) == "{}" {
			return map[string]corelib.ModelRouteConfig{}, nil
		}
		var routes map[string]corelib.ModelRouteConfig
		if err := json.Unmarshal(data, &routes); err != nil {
			return nil, fmt.Errorf("config field %q must be model_routes object: %w", key, err)
		}
		// Normalize keys; drop empty model entries.
		out := make(map[string]corelib.ModelRouteConfig, len(routes))
		for k, v := range routes {
			k = strings.ToLower(strings.TrimSpace(k))
			v.Model = strings.TrimSpace(v.Model)
			if k == "" || v.Model == "" {
				continue
			}
			v.URL = strings.TrimSpace(v.URL)
			v.Key = strings.TrimSpace(v.Key)
			v.Protocol = strings.TrimSpace(v.Protocol)
			v.Provider = strings.TrimSpace(v.Provider)
			if v.ContextLength < 0 {
				return nil, fmt.Errorf("config field %q route %q context_length must be non-negative", key, k)
			}
			out[k] = v
		}
		return out, nil
	}
	systemCleanupField := func(key string, value interface{}, base corelib.SystemCleanupConfig) (corelib.SystemCleanupConfig, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return corelib.SystemCleanupConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		cfg := base.WithDefaults()
		if err := json.Unmarshal(data, &cfg); err != nil {
			return corelib.SystemCleanupConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		cfg = cfg.WithDefaults()
		cfg.DisabledCategories = filterSystemCleanupCategories(cfg.DisabledCategories)
		return cfg, nil
	}
	toolCacheMaintenanceField := func(key string, value interface{}, base corelib.ToolCacheMaintenanceConfig) (corelib.ToolCacheMaintenanceConfig, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return corelib.ToolCacheMaintenanceConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		cfg := base.WithDefaults()
		if err := json.Unmarshal(data, &cfg); err != nil {
			return corelib.ToolCacheMaintenanceConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
		}
		return cfg.WithDefaults(), nil
	}
	projectsField := func(key string, value interface{}) ([]corelib.ProjectConfig, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("config field %q must be array: %w", key, err)
		}
		var projects []corelib.ProjectConfig
		if err := json.Unmarshal(data, &projects); err != nil {
			return nil, fmt.Errorf("config field %q must be array: %w", key, err)
		}
		return projects, nil
	}
	stringSliceField := func(key string, value interface{}) ([]string, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("config field %q must be string array: %w", key, err)
		}
		var values []string
		if err := json.Unmarshal(data, &values); err != nil {
			return nil, fmt.Errorf("config field %q must be string array: %w", key, err)
		}
		return values, nil
	}
	stringMapField := func(key string, value interface{}) (map[string]string, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("config field %q must be string map: %w", key, err)
		}
		var values map[string]string
		if err := json.Unmarshal(data, &values); err != nil {
			return nil, fmt.Errorf("config field %q must be string map: %w", key, err)
		}
		return values, nil
	}
	toolCurrentModelField := func(key string, value interface{}) (string, string, error) {
		data, err := json.Marshal(value)
		if err != nil {
			return "", "", fmt.Errorf("config field %q must be object: %w", key, err)
		}
		var patch struct {
			Tool  string `json:"tool"`
			Model string `json:"model"`
		}
		if err := json.Unmarshal(data, &patch); err != nil {
			return "", "", fmt.Errorf("config field %q must be object: %w", key, err)
		}
		tool := strings.TrimSpace(strings.ToLower(patch.Tool))
		model := strings.TrimSpace(patch.Model)
		if _, ok := normalizeCodingToolSelection(tool); !ok {
			return "", "", fmt.Errorf("config field %q has invalid tool: %s", key, patch.Tool)
		}
		if model == "" {
			return "", "", fmt.Errorf("config field %q model cannot be empty", key)
		}
		return tool, model, nil
	}
	setToolCurrentModel := func(cfg *corelib.AppConfig, tool, model string) error {
		var toolCfg *corelib.ToolConfig
		switch tool {
		case "claude":
			toolCfg = &cfg.Claude
		case "codex":
			toolCfg = &cfg.Codex
		case "opencode":
			toolCfg = &cfg.Opencode
		case "codebuddy":
			toolCfg = &cfg.CodeBuddy
		case "iflow":
			toolCfg = &cfg.IFlow
		case "kilo":
			toolCfg = &cfg.Kilo
		default:
			return fmt.Errorf("invalid coding tool: %s", tool)
		}
		for _, candidate := range toolCfg.Models {
			if strings.EqualFold(candidate.ModelName, model) {
				toolCfg.CurrentModel = candidate.ModelName
				return nil
			}
		}
		return fmt.Errorf("model %q not found for tool %s", model, tool)
	}

	a.configMu.Lock()
	cfg, err := a.getConfigForMutationLocked()
	if err != nil {
		a.unlockConfigAbort(corelib.AppConfig{})
		return corelib.AppConfig{}, err
	}
	current := cfg
	// Unified abort: any early return before unlockConfigAndFinish runs post-unlock drains.
	configTxnCommitted := false
	defer func() {
		if !configTxnCommitted {
			a.unlockConfigAbort(cfg)
		}
	}()
	proxyChanged := false
	policyModeChanged := false
	imGatewayChanged := false
	acpHostChanged := false
	mcpHostChanged := false
	petChanged := false
	currentProjectChanged := false

	for key, value := range patch {
		switch key {
		case "language":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.Language = strings.TrimSpace(v)
		case "active_tool":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ActiveTool = strings.TrimSpace(v)
		case "current_project":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.CurrentProject = strings.TrimSpace(v)
			currentProjectChanged = true
		case "projects":
			v, err := projectsField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.Projects = v
			currentProjectChanged = true
		case "favorite_employees":
			v, err := stringSliceField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.FavoriteEmployees = v
		case "favorite_employee_names":
			v, err := stringMapField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.FavoriteEmployeeNames = v
		case "tool_current_model":
			tool, model, err := toolCurrentModelField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if err := setToolCurrentModel(&cfg, tool, model); err != nil {
				return corelib.AppConfig{}, err
			}
		case "remote_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.RemoteEnabled = v
		case "remote_device_connect_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.RemoteDeviceConnectEnabled = &v
		case "remote_hub_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.RemoteHubID = strings.TrimSpace(v)
		case "remote_hub_url":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.RemoteHubURL = strings.TrimSpace(v)
		case "remote_hubcenter_url":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			v = strings.TrimRight(strings.TrimSpace(v), "/")
			if v != "" && remote.IsLoopbackURL(v) {
				return corelib.AppConfig{}, fmt.Errorf("remote_hubcenter_url must not be a loopback address")
			}
			cfg.RemoteHubCenterURL = v
		case "remote_email":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.RemoteEmail = strings.TrimSpace(v)
		case "remote_mobile":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.RemoteMobile = strings.TrimSpace(v)
		case "onboarding_done":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			// About → Clear registration sends this field alone. A larger patch
			// is a settings snapshot and must not wipe a finished first run.
			if !v && current.OnboardingDone && len(patch) != 1 {
				log.Printf("[config] ignored bundled clear of onboarding_done keys=%d", len(patch))
				break
			}
			cfg.OnboardingDone = v
		case "silent_update_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SilentUpdateEnabled = v
		case "prefer_beta_channel":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PreferBetaChannel = v
		case "skydive_stop_shortcut":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if strings.TrimSpace(v) == "" {
				return corelib.AppConfig{}, fmt.Errorf("skydive_stop_shortcut must not be empty")
			}
			cfg.SkydiveStopShortcut = strings.TrimSpace(v)
		case "skydive_text_input_shortcut":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if strings.TrimSpace(v) == "" {
				return corelib.AppConfig{}, fmt.Errorf("skydive_text_input_shortcut must not be empty")
			}
			cfg.SkydiveTextInputShortcut = strings.TrimSpace(v)
		case "skydive_paint_shortcut":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if strings.TrimSpace(v) == "" {
				return corelib.AppConfig{}, fmt.Errorf("skydive_paint_shortcut must not be empty")
			}
			cfg.SkydivePaintShortcut = strings.TrimSpace(v)
		case "skydive_model_speed":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			switch strings.TrimSpace(v) {
			case "", "slow", "balanced", "fast":
				cfg.SkydiveModelSpeed = strings.TrimSpace(v)
			default:
				return corelib.AppConfig{}, fmt.Errorf("invalid skydive_model_speed: %s", v)
			}
		case "skydive_mouse_speed":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			switch strings.TrimSpace(v) {
			case "", "slow", "normal", "fast":
				cfg.SkydiveMouseSpeed = strings.TrimSpace(v)
			default:
				return corelib.AppConfig{}, fmt.Errorf("invalid skydive_mouse_speed: %s", v)
			}
		case "skydive_custom_instructions":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if utf8.RuneCountInString(v) > skydiveCustomInstructionsMaxRunes {
				return corelib.AppConfig{}, fmt.Errorf("skydive_custom_instructions too long (max %d runes)", skydiveCustomInstructionsMaxRunes)
			}
			cfg.SkydiveCustomInstructions = strings.TrimSpace(v)
		case "default_launch_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			launchMode := normalizeLaunchModeKind(v)
			if launchMode == launchModeInvalid {
				return corelib.AppConfig{}, fmt.Errorf("invalid default launch mode: %s", v)
			}
			cfg.DefaultLaunchMode = string(launchMode)
		case "startup_view":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			// Validated like default_launch_mode right above: a view id that
			// reaches disk unvalidated would silently fall back to the default
			// at every read instead of being reported to whoever wrote it.
			view := NormalizeStartupView(v)
			if view == "" {
				return corelib.AppConfig{}, fmt.Errorf("invalid startup_view %q: valid values are %s, %s", strings.TrimSpace(v), StartupViewNewTask, StartupViewBubaoWorkbench)
			}
			cfg.StartupView = view
		case "security_policy_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SecurityPolicyMode = strings.TrimSpace(v)
			policyModeChanged = cfg.SecurityPolicyMode != current.SecurityPolicyMode
		case "sandbox_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SandboxMode = strings.TrimSpace(v)
		case "network_level":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			// Validated like default_launch_mode right above: a level that
			// reaches disk unvalidated is indistinguishable from "full" at
			// enforcement, so a typo silently disables the restriction instead
			// of being reported back to whoever typed it.
			level, ok := clientsecurity.NormalizeNetworkLevel(v)
			if !ok {
				return corelib.AppConfig{}, fmt.Errorf("invalid network_level %q: valid levels are %s", strings.TrimSpace(v), strings.Join(clientsecurity.KnownNetworkLevels(), ", "))
			}
			cfg.NetworkLevel = level
		case "network_allowlist":
			v, err := stringSliceField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.NetworkAllowlist = v
		case "yolo_mode_allowed":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.YoloModeAllowed = v
		case "smart_route_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SmartRouteEnabled = v
		case "semantic_tool_scope_routing":
			v, err := semanticRoutingField(key, value, cfg.SemanticToolScopeRouting)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SemanticToolScopeRouting = v
		case "github_client_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.GitHubClientID = strings.TrimSpace(v)
		case "gossip_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.GossipEnabled = v
		case "file_outbound_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.FileOutboundEnabled = v
		case "image_outbound_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ImageOutboundEnabled = v
		case "skill_sources_allowed":
			v, err := stringSliceField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SkillSourcesAllowed = v
		case "maclaw_role_name":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.MaclawRoleName = strings.TrimSpace(v)
		case "maclaw_role_description":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.MaclawRoleDescription = strings.TrimSpace(v)
		case "cloud_agent_llm_provider":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.CloudAgentLLMProvider = strings.TrimSpace(v)
		case "cloud_agent_llm_model":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.CloudAgentLLMModel = strings.TrimSpace(v)
		case "im_progress_nudge_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.IMProgressNudgeEnabled = &v
		case "knowledge_auto_recall_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.KnowledgeAutoRecallEnabled = &v
		case "knowledge_auto_recall_min_score":
			v, err := floatField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 {
				v = 0
			}
			if v > 10 {
				v = 10
			}
			cfg.KnowledgeAutoRecallMinScore = v
		case "tool_cache_maintenance":
			v, err := toolCacheMaintenanceField(key, value, cfg.ToolCacheMaintenance)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ToolCacheMaintenance = v
		case "system_cleanup":
			v, err := systemCleanupField(key, value, cfg.SystemCleanup)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SystemCleanup = v
		case "qqbot_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.QQBotEnabled = v
			imGatewayChanged = true
		case "qqbot_app_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.QQBotAppID = strings.TrimSpace(v)
			imGatewayChanged = true
		case "qqbot_app_secret":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.QQBotAppSecret = v
			imGatewayChanged = true
		case "qqbot_owner_openid":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.QQBotOwnerOpenID = strings.TrimSpace(v)
			// Owner openid is for proactive push only; no gateway restart required.
		case "telegram_bot_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.TelegramBotEnabled = v
			imGatewayChanged = true
		case "telegram_bot_token":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.TelegramBotToken = strings.TrimSpace(v)
			imGatewayChanged = true
		case "telegram_owner_chat_id":
			// Accept string (preferred, full int64) or number from legacy UI.
			var id corelib.DecimalInt64String
			switch v := value.(type) {
			case string:
				if err := id.SetString(v); err != nil {
					return corelib.AppConfig{}, fmt.Errorf("config field %q: %w", key, err)
				}
			case float64:
				if v != float64(int64(v)) {
					return corelib.AppConfig{}, fmt.Errorf("config field %q must be integer", key)
				}
				id.SetInt64(int64(v))
			case int:
				id.SetInt64(int64(v))
			case int64:
				id.SetInt64(v)
			case nil:
				id = ""
			default:
				// coerce via string
				s := strings.TrimSpace(fmt.Sprint(value))
				if err := id.SetString(s); err != nil {
					return corelib.AppConfig{}, fmt.Errorf("config field %q must be chat id string/number", key)
				}
			}
			cfg.TelegramBotOwnerChatID = id
		case "slack_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SlackEnabled = v
			imGatewayChanged = true
		case "slack_client_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SlackClientID = strings.TrimSpace(v)
		case "slack_client_secret":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SlackClientSecret = strings.TrimSpace(v)
		case "slack_bot_token":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SlackBotToken = strings.TrimSpace(v)
			imGatewayChanged = true
		case "slack_team_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SlackTeamID = strings.TrimSpace(v)
		case "slack_team_name":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SlackTeamName = strings.TrimSpace(v)
		case "slack_bot_user_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SlackBotUserID = strings.TrimSpace(v)
		case "messenger_enabled", "messenger_page_id", "messenger_page_access_token", "messenger_app_secret", "messenger_verify_token", "messenger_graph_api_version", "messenger_webhook_path", "messenger_listen_host", "messenger_listen_port", "messenger_allow_from", "messenger_dm_policy", "messenger_default_psid", "messenger_public_base_url":
			if err := applyMessengerConfigField(&cfg, key, value); err != nil {
				return corelib.AppConfig{}, err
			}
			imGatewayChanged = true
		case "lansenger_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerEnabled = v
			imGatewayChanged = true
		case "lansenger_app_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerAppID = strings.TrimSpace(v)
			imGatewayChanged = true
		case "lansenger_app_secret":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerAppSecret = v
			imGatewayChanged = true
		case "lansenger_gateway_url":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerGatewayURL = strings.TrimSpace(v)
			imGatewayChanged = true
		case "lansenger_wss_url":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerWSSURL = strings.TrimSpace(v)
			imGatewayChanged = true
		case "lansenger_group_policy":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			// Normalize to open|allowlist|disabled (empty → open via Effective helper).
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "", "open":
				cfg.LansengerGroupPolicy = "open"
			case "allowlist", "allow", "whitelist":
				cfg.LansengerGroupPolicy = "allowlist"
			case "disabled", "off", "none":
				cfg.LansengerGroupPolicy = "disabled"
			default:
				return corelib.AppConfig{}, fmt.Errorf("lansenger_group_policy must be open, allowlist, or disabled")
			}
		case "lansenger_require_mention":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerRequireMention = &v
		case "lansenger_respond_to_at_all":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerRespondToAtAll = v
		case "lansenger_auto_mention_reply":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerAutoMentionReply = v
		case "lansenger_auto_quote_reply":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerAutoQuoteReply = v
		case "lansenger_group_knowledge_source_ids":
			ids, err := parseLansengerGroupPermissionList(key, value, 500)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerGroupKnowledgeSourceIDs = ids
		case "lansenger_group_allow_web_search":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerGroupAllowWebSearch = v
		case "lansenger_group_allow_all_directories":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerGroupAllowAllDirectories = v
		case "lansenger_group_allowed_directories":
			dirs, err := parseLansengerGroupPermissionList(key, value, 100)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerGroupAllowedDirectories = dirs
		case "lansenger_allowed_group_ids":
			ids, err := parseLansengerGroupIDList(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerAllowedGroupIDs = ids
		case "lansenger_ignored_group_ids":
			ids, err := parseLansengerGroupIDList(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LansengerIgnoredGroupIDs = ids
		case "thirdparty_gateway_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ThirdPartyGatewayEnabled = v
			imGatewayChanged = true
		case "thirdparty_gateway_token":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ThirdPartyGatewayToken = strings.TrimSpace(v)
			imGatewayChanged = true
		case "thirdparty_gateway_host":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ThirdPartyGatewayHost = strings.TrimSpace(v)
			imGatewayChanged = true
		case "thirdparty_gateway_port":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 1 || v > 65535 {
				return corelib.AppConfig{}, fmt.Errorf("thirdparty_gateway_port must be between 1 and 65535")
			}
			cfg.ThirdPartyGatewayPort = v
			imGatewayChanged = true
		case "hardware_welcome_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.HardwareWelcomeEnabled = v
		case "hardware_welcome_text":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if len([]rune(strings.TrimSpace(v))) > 80 {
				return corelib.AppConfig{}, fmt.Errorf("hardware_welcome_text must be at most 80 characters")
			}
			cfg.HardwareWelcomeText = strings.TrimSpace(v)
		case "hardware_welcome_voice_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			voiceID, err := normalizeHardwareWelcomeVoiceID(v)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.HardwareWelcomeVoiceID = voiceID
		case "hardware_welcome_audio_path":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.HardwareWelcomeAudioPath = strings.TrimSpace(v)
		case "hardware_volume":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 || v > 100 {
				return corelib.AppConfig{}, fmt.Errorf("hardware_volume must be between 0 and 100")
			}
			cfg.HardwareVolume = v
		case "hardware_brightness":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 || v > 100 {
				return corelib.AppConfig{}, fmt.Errorf("hardware_brightness must be between 0 and 100")
			}
			cfg.HardwareBrightness = v
		case "hardware_device_aliases":
			v, err := stringMapField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.HardwareDeviceAliases = v
		case "hardware_allow_custom_pets":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.HardwareAllowCustomPets = v
		case "coding_quality_gate_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetCodingQualityGateEnabled(v)
		case "coding_advisor_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetCodingAdvisorEnabled(v)
		case "coding_final_review_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetCodingFinalReviewEnabled(v)
		case "coding_plan_coverage_check_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetCodingPlanCoverageCheckEnabled(v)
		case "coding_final_review_triggers":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			normalized, err := corelib.NormalizeCodingFinalReviewTriggers(v)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetCodingFinalReviewTriggers(normalized)
		case "coding_final_review_max_per_turn":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < corelib.CodingFinalReviewMaxPerTurnDefault || v > corelib.CodingFinalReviewMaxPerTurnLimit {
				return corelib.AppConfig{}, fmt.Errorf("coding_final_review_max_per_turn must be between %d and %d", corelib.CodingFinalReviewMaxPerTurnDefault, corelib.CodingFinalReviewMaxPerTurnLimit)
			}
			cfg.SetCodingFinalReviewMaxPerTurn(v)
		case "acp_host_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetAcpHostEnabled(v)
			acpHostChanged = true
		case "acp_host_port":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 || v > 65535 {
				return corelib.AppConfig{}, fmt.Errorf("acp_host_port must be between 0 and 65535 (0 = ephemeral)")
			}
			cfg.AcpHostPort = v
			acpHostChanged = true
		case "acp_host_mirror_ui":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetAcpHostMirrorUI(v)
			// no restart required
		case "acp_client_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetAcpClientEnabled(v)
			// no restart required
		case "acp_agent_command":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AcpAgentCommand = strings.TrimSpace(v)
			// no restart required
		case "acp_agent_args":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AcpAgentArgs = strings.TrimSpace(v)
			// no restart required
		case "acp_agent_transport":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			transport := strings.ToLower(strings.TrimSpace(v))
			switch transport {
			case "localrelay", "local-relay", "local_relay", "relay", "bridge", "localbridge", "local_bridge":
				// The local bridge transport: the cloud bot reaches the local ACP
				// host on the person's computer through Hub's outbound link.
				transport = "localrelay"
			case "", "stdio", "tcp":
			default:
				return corelib.AppConfig{}, fmt.Errorf("acp_agent_transport must be stdio, tcp or localrelay")
			}
			cfg.AcpAgentTransport = transport
			// no restart required
		case "acp_agent_host":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AcpAgentHost = strings.TrimSpace(v)
			// no restart required
		case "acp_agent_port":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 || v > 65535 {
				return corelib.AppConfig{}, fmt.Errorf("acp_agent_port must be between 0 and 65535")
			}
			cfg.AcpAgentPort = v
			// no restart required
		case "acp_agent_token":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AcpAgentToken = strings.TrimSpace(v)
			// no restart required
		case "acp_agent_auto_approve":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetAcpAgentAutoApprove(v)
			// no restart required
		case "acp_agent_env":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AcpAgentEnv = strings.TrimSpace(v)
			// no restart required
		case "acp_agent_auth_method":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AcpAgentAuthMethod = strings.TrimSpace(v)
			// no restart required
		case "acp_agent_auth_token":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AcpAgentAuthToken = strings.TrimSpace(v)
			// no restart required
		case "acp_agent_auth_params":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AcpAgentAuthParams = strings.TrimSpace(v)
			// no restart required
		case "mcp_host_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetMcpHostEnabled(v)
			mcpHostChanged = true
		case "mcp_host_port":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 || v > 65535 {
				return corelib.AppConfig{}, fmt.Errorf("mcp_host_port must be between 0 and 65535 (0 = try 18790)")
			}
			cfg.McpHostPort = v
			mcpHostChanged = true
		case "mcp_host_lan_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetMcpHostLanEnabled(v)
			mcpHostChanged = true
		case "default_proxy_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyEnabled = v
			proxyChanged = true
		case "default_proxy_protocol":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyProtocol = strings.TrimSpace(v)
			proxyChanged = true
		case "default_proxy_host":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyHost = strings.TrimSpace(v)
			proxyChanged = true
		case "default_proxy_port":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyPort = strings.TrimSpace(v)
			proxyChanged = true
		case "default_proxy_username":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyUsername = v
			proxyChanged = true
		case "default_proxy_password":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyPassword = v
			proxyChanged = true
		case "default_proxy_bypass":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyBypass = strings.TrimSpace(v)
			proxyChanged = true
		case "default_proxy_scope_maclaw":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyScopeMaclaw = v
			proxyChanged = true
		case "default_proxy_scope_agent":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DefaultProxyScopeAgent = v
			proxyChanged = true
		case "pause_env_check":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PauseEnvCheck = v
		case "env_check_done":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.EnvCheckDone = v
		case "show_ai_trace_entry":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowAITraceEntry = v
		case "show_token_usage":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowTokenUsage = v
		case "show_app_entry":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowAppEntry = &v
		case "show_workflow_entry":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowWorkflowEntry = &v
		case "show_utilities_entry":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowUtilitiesEntry = &v
		case "plugins_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PluginsEnabled = &v
		case "survey_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SurveyEnabled = &v
		case "recent_task_count":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 {
				v = 0
			}
			if v > 50 {
				v = 50
			}
			cfg.RecentTaskCount = &v
		case "bubao_retry_limit":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 {
				v = 0
			}
			if v > corelib.MaxBubaoRetryLimit {
				v = corelib.MaxBubaoRetryLimit
			}
			cfg.BubaoRetryLimit = &v
		case "bubao_title_pet_animated":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BubaoTitlePetAnimated = &v
		case "bubao_max_concurrent_tasks":
			// 布宝执行并发上限（P2-1）：加载/保存/补丁统一归一夹紧。
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BubaoMaxConcurrentTasks = corelib.NormalizeBubaoMaxConcurrentTasks(v)
		case "bubao_queue_restore_on_restart":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BubaoQueueRestoreOnRestart = &v
		case "bubao_model_pairing":
			// 结构化字段：显式校验枚举与两半的 provider/model，不走通用
			// Schema 整块反序列化（那条路径会跳过校验）。
			if err := applyBubaoModelPairingPatch(&cfg, value); err != nil {
				return corelib.AppConfig{}, err
			}
		case "bubao_patrol_config":
			// 结构化字段（P1-4）：模式/节奏/范围显式校验，定时项由保存后
			// 的宿主钩子同步（见 bubaoPatrolSyncSchedule）。
			if err := applyBubaoPatrolConfigPatch(&cfg, value); err != nil {
				return corelib.AppConfig{}, err
			}
		case "cloud_agent_model_pins":
			// 结构化字段：云端实例逐实例模型钉选（任务页切换芯片）。显式
			// 校验并丢弃空条目，不走通用 Schema 整块反序列化。
			if err := applyCloudAgentModelPinsPatch(&cfg, value); err != nil {
				return corelib.AppConfig{}, err
			}
		case "show_coding_tool_entry":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowCodingToolEntry = v
		case "show_codex":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowCodex = v
		case "show_opencode":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowOpenCode = v
		case "show_codebuddy":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowCodeBuddy = v
		case "show_iflow":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowIFlow = v
		case "show_kilo":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowKilo = v
		case "workstation_mode":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.WorkstationMode = v
		case "screen_dim_timeout_min":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ScreenDimTimeoutMin = max(0, v)
		case "remote_heartbeat_sec":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.RemoteHeartbeatSec = corelib.NormalizeRemoteHeartbeatIntervalSec(v)
			if hub := a.hubClient(); hub != nil {
				hub.InvalidateHeartbeatIntervalCache()
			}
		case "agent_response_timeout_sec":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AgentResponseTimeoutSec = v
		case "skill_runner_timeout_sec":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SkillRunnerTimeoutSec = v
		case "skill_evolution_repair_cooldown_hours":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 {
				v = 0
			}
			if v > 24*30 {
				v = 24 * 30
			}
			cfg.SkillEvolutionRepairCooldownHours = v
		case "skill_evolution_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetSkillEvolutionEnabled(v)
		case "skill_maintenance_observation_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetSkillMaintenanceObservationEnabled(v)
		case "skill_evolution_max_concurrent_workers":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 1 {
				v = 1
			}
			if v > 16 {
				v = 16
			}
			cfg.SkillEvolutionMaxConcurrentWorkers = v
		case "skill_evolution_worker_timeout_seconds":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < corelib.MinSkillEvolutionWorkerTimeoutSeconds {
				v = corelib.MinSkillEvolutionWorkerTimeoutSeconds
			}
			if v > corelib.MaxSkillEvolutionWorkerTimeoutSeconds {
				v = corelib.MaxSkillEvolutionWorkerTimeoutSeconds
			}
			cfg.SkillEvolutionWorkerTimeoutSeconds = v
		case "embed_hw_accel":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetEmbedHWAccel(v)
			embedding.SetHWAccelPreferred(v)
		case "skill_auto_upload_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SetSkillAutoUploadEnabled(v)
		case "skill_auto_upload_min_successes":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 {
				v = 0
			}
			cfg.SkillAutoUploadMinSuccesses = v
		case "maclaw_llm_timeout_sec":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.MaclawLLMTimeoutSec = v
		case "maclaw_llm_current_provider":
			if cfg.MaclawLLMProfiles != nil {
				return corelib.AppConfig{}, fmt.Errorf("LLM profiles are enabled; update the assistant profile through model assignments")
			}
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.MaclawLLMCurrentProvider = strings.TrimSpace(v)
		case "audio_input_device_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AudioInputDeviceID = strings.TrimSpace(v)
		case "audio_output_device_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AudioOutputDeviceID = strings.TrimSpace(v)
		case "noise_floor_calibrated":
			v, err := floatField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.NoiseFloorCalibrated = max(0, v)
		case "speech_level_calibrated":
			v, err := floatField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SpeechLevelCalibrated = max(0, v)
		case "llm_prompt_cache":
			v, err := cacheField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LLMPromptCache = v
		case "model_routes":
			v, err := modelRoutesField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ModelRoutes = v
		case "coding_route_pref":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.CodingRoutePref = normalizeCodingRoutePref(v)
		case "coding_route_pref_mirror":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.CodingRoutePrefMirror = v
		case "coding_checkpoint_sidecar_max_mb":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 {
				v = 0
			}
			if v > 8192 {
				v = 8192
			}
			cfg.CodingCheckpointSidecarMaxMB = v
		case "coding_knowledge_auto_save_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			v = strings.ToLower(strings.TrimSpace(v))
			switch v {
			case "observe", "auto", "off":
				cfg.CodingKnowledgeAutoSaveMode = v
			default:
				return corelib.AppConfig{}, fmt.Errorf("coding_knowledge_auto_save_mode must be observe, auto or off")
			}
		case "coding_knowledge_save_strategy":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			v = strings.ToLower(strings.TrimSpace(v))
			switch v {
			case "always", "on_success", "on_retry_success", "off":
				cfg.CodingKnowledgeSaveStrategy = v
			default:
				return corelib.AppConfig{}, fmt.Errorf("coding_knowledge_save_strategy must be always, on_success, on_retry_success or off")
			}
		case "coding_knowledge_max_per_project":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 1 || v > 100_000 {
				return corelib.AppConfig{}, fmt.Errorf("coding_knowledge_max_per_project must be between 1 and 100000")
			}
			cfg.CodingKnowledgeMaxPerProject = v
		case "coding_knowledge_max_total":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 1 || v > 1_000_000 {
				return corelib.AppConfig{}, fmt.Errorf("coding_knowledge_max_total must be between 1 and 1000000")
			}
			cfg.CodingKnowledgeMaxTotal = v
		case "coding_knowledge_auto_promote_observations":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 || v > 20 {
				return corelib.AppConfig{}, fmt.Errorf("coding_knowledge_auto_promote_observations must be between 0 and 20")
			}
			cfg.CodingKnowledgeAutoPromoteObservations = v
		case "coding_knowledge_max_reviewed_per_project":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 1 || v > 5000 {
				return corelib.AppConfig{}, fmt.Errorf("coding_knowledge_max_reviewed_per_project must be between 1 and 5000")
			}
			cfg.CodingKnowledgeMaxReviewedPerProject = v
		case "coding_knowledge_max_reviewed_tokens_per_project":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 1 || v > 1_000_000 {
				return corelib.AppConfig{}, fmt.Errorf("coding_knowledge_max_reviewed_tokens_per_project must be between 1 and 1000000")
			}
			cfg.CodingKnowledgeMaxReviewedTokensPerProject = v
		case "gossip_auto_publish":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.GossipAutoPublish = v
		case "show_hub_ranking":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ShowHubRanking = &v
		case "tray_task_completion_notify":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.TrayTaskCompletionNotify = &v
		case "llm_trajectory_logging":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LLMTrajectoryLogging = v
		case "bug_report_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BugReportEnabled = v
		case "bug_report_previous_trajectory":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BugReportPreviousTrajectory = v
		case "bug_report_previous_log_detail":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BugReportPreviousLogDetail = v
		case "log_detail_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LogDetailEnabled = v
		case "memory_recall_log_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.MemoryRecallLogEnabled = v
		case "memory_diagnostics_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.MemoryDiagnosticsEnabled = v
		case "working_directory":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.WorkingDirectory = strings.TrimSpace(v)
		case "ui_zoom_factor":
			v, err := floatField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			// 0 = Auto (DPI-adaptive on the frontend). Manual range [0.5, 2.0].
			if v < 0 {
				v = 0
			}
			if v > 0 && v < 0.5 {
				v = 0.5
			}
			if v > 2.0 {
				v = 2.0
			}
			cfg.UIZoomFactor = v
		case "chat_font_size":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 12 {
				v = 12
			}
			if v > 24 {
				v = 24
			}
			cfg.ChatFontSize = v
		case "chat_font_family":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ChatFontFamily = normalizeFontFamilyID(v, chatFontFamilyIDs)
		case "coding_font_family":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.CodingFontFamily = normalizeFontFamilyID(v, codingFontFamilyIDs)
		case "chat_bubbles_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ChatBubblesEnabled = &v
		case "preview_auto_open":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PreviewAutoOpen = &v
		case "boot_intro_sound_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BootIntroSoundEnabled = &v
		case "user_profile_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			normalized := strings.ToLower(strings.TrimSpace(v))
			switch normalized {
			case "", user.ProfileModeOn, user.ProfileModeShadow, user.ProfileModeOff:
				cfg.UserProfileMode = normalized
			default:
				return corelib.AppConfig{}, fmt.Errorf("invalid user_profile_mode: %s", v)
			}
		case "env_check_interval":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 2 || v > 30 {
				return corelib.AppConfig{}, fmt.Errorf("env_check_interval must be between 2 and 30 days")
			}
			cfg.EnvCheckInterval = v
		case "last_env_check_time":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LastEnvCheckTime = strings.TrimSpace(v)
		case "vector_search_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.VectorSearchEnabled = v
		case "latex_tinytex_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.LatexTinyTeXEnabled = v
		case "office_read_engine":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			engine := strings.ToLower(strings.TrimSpace(v))
			switch engine {
			case "legacy", "dual", "officeread":
				cfg.OfficeReadEngine = engine
			default:
				return corelib.AppConfig{}, fmt.Errorf("office_read_engine must be legacy, dual, or officeread")
			}
		case "office_read_formats":
			v, err := stringSliceField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			formats, err := normalizeOfficeReadFormats(v)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.OfficeReadFormats = formats
		case "office_read_fallback":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.OfficeReadFallback = &v
		case "office_read_emit_markdown":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.OfficeReadEmitMarkdown = &v
		case "screen_parsing_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ScreenParsingEnabled = &v
		case "computer_use_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ComputerUseEnabled = &v
		case "coding_interactive_acceptance":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.CodingInteractiveAcceptance = &v
		case "computer_use_target_apps":
			// Accept []interface{} of strings or a comma/semicolon-separated string.
			var apps []string
			switch v := value.(type) {
			case string:
				for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '，' || r == '；' }) {
					if s := strings.TrimSpace(part); s != "" {
						apps = append(apps, s)
					}
				}
			case []interface{}:
				for _, item := range v {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						apps = append(apps, strings.TrimSpace(s))
					}
				}
			default:
				return corelib.AppConfig{}, fmt.Errorf("config field %q must be string array or comma-separated string", key)
			}
			cfg.ComputerUseTargetApps = apps
		case "computer_use_approved_apps":
			// Accept []interface{} of strings or a comma/semicolon-separated string.
			var apps []string
			switch v := value.(type) {
			case string:
				for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '，' || r == '；' }) {
					if s := strings.TrimSpace(part); s != "" {
						apps = append(apps, s)
					}
				}
			case []interface{}:
				for _, item := range v {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						apps = append(apps, s)
					}
				}
			default:
				return corelib.AppConfig{}, fmt.Errorf("config field %q must be string array or comma-separated string", key)
			}
			cfg.ComputerUseApprovedApps = apps
		case "computer_use_require_app_approval":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ComputerUseRequireAppApproval = v
		case "computer_use_log_keep_newest":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 {
				v = 0
			}
			if v > 100 {
				v = 100
			}
			cfg.ComputerUseLogKeepNewest = &v
		case "computer_use_log_max_age_days":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			if v < 0 {
				v = 0
			}
			if v > 3650 {
				v = 3650
			}
			cfg.ComputerUseLogMaxAgeDays = &v
		case "computer_use_log_auto_prune":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ComputerUseLogAutoPrune = &v
		case "asr_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ASREnabled = v
		case "ocr_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.OCREnabled = v
		case "ocr_model_tier":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.OCRModelTier = corelib.NormalizeOCRModelTier(v)
		case "formula_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.FormulaEnabled = v
		case "diarization_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.DiarizationEnabled = v
		case "asr_voice_correction_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.ASRVoiceCorrectionEnabled = v
		case "tts_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.TTSEnabled = v
		case "tts_voice_id":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.TTSVoiceID = normalizeTTSVoiceID(v)
		case "bot_voice_readback_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BotVoiceReadback = v
		case "bot_busy_motion_always":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BotBusyMotionAlways = v
		case "bot_notify_sound_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BotNotifySoundEnabled = &v
		case "bot_notify_sound_preset":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.BotNotifySoundPreset = normalizeBotNotifySoundPreset(v)
		case "agent_voice_readback_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.AgentVoiceReadback = v
		case "maclaw_agent_max_iterations":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.MaclawAgentMaxIterations = config.EffectiveMaxIterations(v)
		case "maclaw_llm_thinking_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.MaclawLLMThinkingMode = normalizeThinkingModeSetting(v)
		case "subagent_concurrency":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SubAgentConcurrency = corelib.NormalizeSubAgentConcurrency(v)
		case "subagent_full_access":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.SubAgentFullAccess = v
		case "trusted_skill_package_key_fingerprints":
			v, err := stringSliceField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.TrustedSkillPackageKeyFingerprints = v
		case "trial_reflect_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.TrialReflectEnabled = v
		case "pet_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetEnabled = v
			petChanged = true
		case "pet_skin":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetSkin = strings.TrimSpace(v)
			petChanged = true
		case "pet_size":
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetSize = v
			petChanged = true
		case "pet_ambient_city":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetAmbientCity = strings.TrimSpace(v)
		case "pet_motion_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetMotionEnabled = &v
			petChanged = true
		case "pet_motion_sound_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetMotionSound = &v
			petChanged = true
		case "pet_motion_sound_preset":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetMotionSoundPreset = strings.TrimSpace(v)
			petChanged = true
		case "pet_text_interaction_enabled":
			// 暂无消费者，功能落地后再暴露 UI（字段保留）。
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetTextInteraction = &v
			petChanged = true
		case "pet_voice_input_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetVoiceInput = v
			petChanged = true
		case "pet_voice_readback_enabled":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetVoiceReadback = v
			petChanged = true
		case "pet_file_drop_enabled":
			// 暂无消费者，功能落地后再暴露 UI（字段保留）。
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetFileDropEnabled = &v
			petChanged = true
		case "pet_interaction_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetInteractionMode = strings.TrimSpace(v)
			petChanged = true
		case "pet_conversation_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetConversationMode = strings.TrimSpace(v)
			petChanged = true
		case "pet_readback_mode":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetReadbackMode = strings.TrimSpace(v)
			petChanged = true
		case "pet_auto_retry_on_no_hear":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetAutoRetryOnNoHear = v
			petChanged = true
		case "pet_continuous_timeout_sec":
			// 暂无消费者，功能落地后再暴露 UI（字段保留）。
			v, err := intField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetContinuousTimeout = v
			petChanged = true
		case "pet_quiet_mode":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetQuietMode = v
			petChanged = true
		case "pet_variant":
			v, err := stringField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetVariant = strings.TrimSpace(v)
			cfg.PetVariantMigrated = true
			if cfg.PetVariant == "default" || cfg.PetVariant == "figurative" {
				cfg.PetFigurativeUpgradePromptPending = false
			}
			petChanged = true
		case "pet_reduced_motion":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetReducedMotion = v
			petChanged = true
		case "pet_position_locked":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			// The menu published this click before taking configMu. A newer
			// click or a backup restore may have published since. Leave the
			// loaded value alone so this write cannot replace it.
			if !petPositionLockWriteCurrent() {
				break
			}
			cfg.PetPositionLocked = v
			petChanged = true
		case "pet_figurative_upgrade_prompt_pending":
			v, err := boolField(key, value)
			if err != nil {
				return corelib.AppConfig{}, err
			}
			cfg.PetFigurativeUpgradePromptPending = v
			petChanged = true
		case "claude", "codex", "opencode", "codebuddy", "iflow", "kilo":
			data, err := json.Marshal(value)
			if err != nil {
				return corelib.AppConfig{}, fmt.Errorf("config field %q must be object: %w", key, err)
			}
			var tc corelib.ToolConfig
			if err := json.Unmarshal(data, &tc); err != nil {
				return corelib.AppConfig{}, fmt.Errorf("config field %q must be ToolConfig object: %w", key, err)
			}
			// Sanitize custom model names
			for i := range tc.Models {
				if tc.Models[i].IsCustom && strings.TrimSpace(tc.Models[i].ModelName) == "" {
					tc.Models[i].ModelName = "Custom"
				}
			}
			switch key {
			case "claude":
				cfg.Claude = tc
			case "codex":
				cfg.Codex = tc
			case "opencode":
				cfg.Opencode = tc
			case "codebuddy":
				cfg.CodeBuddy = tc
			case "iflow":
				cfg.IFlow = tc
			case "kilo":
				cfg.Kilo = tc
			}
		default:
			// Schema 里有、显式 switch 没写的字段走通用写入（config_schema_patch.go）；
			// 未登记、受保护、只读的键仍然按原样拒绝。
			if err := applySchemaConfigField(&cfg, key, value); err != nil {
				return corelib.AppConfig{}, err
			}
		}
	}
	if a.shouldPreserveHubManagedSecurity(current) {
		clientsecurity.PreserveHubManagedSecurityConfig(current, &cfg)
	} else if a.hubSecurityExplicitlyCentralizedFalse() {
		cfg.HubSecurityCentralized = false
	}
	sanitizeCodingToolSelection(&cfg)
	normalizeConfigTimeouts(&cfg)
	if petChanged {
		sanitizePetConfig(&cfg)
	}
	if _, ok := patch["llm_prompt_cache"]; ok {
		if err := migrateLLMPromptCacheDirIfNeeded(current.LLMPromptCache, cfg.LLMPromptCache); err != nil {
			a.invalidateConfigCacheLocked()
			return corelib.AppConfig{}, err
		}
	}

	path, err := a.getConfigPath()
	if err != nil {
		return corelib.AppConfig{}, err
	}
	floatingChanged := petChanged && floatingAppearanceChanged(current, cfg)
	motionChanged := petChanged && floatingMotionChanged(current, cfg)
	soundChanged := petChanged && floatingSoundChanged(current, cfg)
	positionLockChanged := petChanged && floatingPositionLockChanged(current, cfg)
	devicePetChanged := devicePetProfileChanged(current, cfg)
	buddyPetChanged := buddyPetAssetChanged(current, cfg)
	hardwareCustomPetsDisabled := current.HardwareAllowCustomPets && !cfg.HardwareAllowCustomPets
	hardwareWelcomeChanged := hardwareWelcomeConfigChanged(current, cfg)
	hardwareVolumeChanged := hardwareVolumeChanged(current, cfg)
	hardwareBrightnessChanged := hardwareBrightnessChanged(current, cfg)
	// Unified epilogue: publish → unlock → post-unlock drains → persist.
	// Mark committed before finish so defer does not double-unlock.
	configTxnCommitted = true
	if err := a.unlockConfigAndFinish(cfg, path, true); err != nil {
		a.configMu.Lock()
		a.invalidateConfigCacheLocked()
		a.configMu.Unlock()
		return corelib.AppConfig{}, err
	}
	if fullControl, ok := patch["subagent_full_access"].(bool); ok {
		recordSubAgentPermissionModeAudit(a, fullControl)
	}
	if currentProjectChanged {
		a.syncInstalledGoModules(goModuleProjectPath(&cfg))
	}

	// When LLM provider is switched, emit the same event that SaveMaclawLLMProviders
	// uses so the sidebar token usage display refreshes automatically.
	if _, ok := patch["maclaw_llm_current_provider"]; ok {
		a.clearMoAStickyForAllUsers()
		if a.ctx != nil {
			a.emitEvent("llm-token-usage-changed", cfg.MaclawLLMCurrentProvider)
			a.emitEvent("moa-session-changed", nil)
		}
	}
	// Hot-reload ModelRouter when pure-coding / task routes change.
	if _, ok := patch["model_routes"]; ok {
		a.reloadModelRouterFromConfig(cfg)
		if a.ctx != nil {
			a.emitEvent("model-routes-changed", nil)
		}
	}
	if _, ok := patch["coding_checkpoint_sidecar_max_mb"]; ok {
		setCodingCheckpointSidecarMaxMB(cfg.CodingCheckpointSidecarMaxMB)
	}

	// Invalidate tool outcome records when SSH host or LLM provider config changes.
	// This ensures OutcomeScore reflects current tool reliability rather than stale
	// historical performance under different conditions (Req 1.1, 1.3, 1.4).
	if tracker := a.usageTracker; tracker != nil {
		// SSH host field changes → invalidate "ssh" tool outcomes.
		for key := range patch {
			if isSSHConfigField(key) {
				tracker.InvalidateOutcomes("ssh", fmt.Sprintf("config_change:%s", key))
				break
			}
		}
		// LLM provider change → invalidate LLM-dependent tool outcomes.
		if _, changed := patch["maclaw_llm_current_provider"]; changed {
			for _, toolName := range []string{"craft_tool", "delegate_task", "ask_user"} {
				tracker.InvalidateOutcomes(toolName, "llm_provider_changed")
			}
		}
	}

	corelib.SetLogDetailEnabled(cfg.LogDetailEnabled)
	memory.SetMemoryRecallLogEnabled(cfg.MemoryRecallLogEnabled)
	SetMemoryDiagnosticsEnabled(cfg.MemoryDiagnosticsEnabled)
	// Data dir already applied under configMu before commit; only workspace path remains.
	corelib.SetWorkspaceDir(cfg.WorkingDirectory)
	a.refreshPowerOptimizationStateFromConfig(cfg)
	a.refreshWorkstationMode(cfg)
	if policyModeChanged && a.policyEngine != nil {
		a.policyEngine.SetMode(cfg.SecurityPolicyMode)
	}
	// Notify all frontend listeners of the config change unconditionally.
	// OnConfigChanged (tray callback) also emits this event on platforms with
	// tray support, but may be nil. Emitting directly ensures all UI components
	// stay in sync (e.g. workflow toggle in the AI assistant title bar).
	if a.ctx != nil {
		a.emitEvent("config-changed", cfg)
	}
	if OnConfigChanged != nil {
		go OnConfigChanged(cfg)
	}
	if imGatewayChanged && a.ctx != nil {
		go a.syncIMGatewaysFromConfig()
	}
	if acpHostChanged && a.ctx != nil {
		go a.syncACPHostFromConfig()
	}
	if mcpHostChanged && a.ctx != nil {
		// The tools page reloads MCP status as soon as this call returns.
		// The apikey file, the listener token, and endpoint.json have to
		// name the same key before that reload, or a client keeps a missing
		// or stale key and the next call is rejected.
		a.syncMCPHostFromConfig()
	}
	if floatingChanged {
		go func(cfg corelib.AppConfig) {
			if cfg.PetEnabled {
				if fa := a.ensureFloatingAssistant(); fa != nil {
					fa.RefreshAppearance(cfg)
				}
				return
			}
			if fa := a.existingFloatingAssistant(); fa != nil {
				fa.RefreshAppearance(cfg)
			}
		}(cfg)
	}
	if !floatingChanged && (soundChanged || motionChanged || positionLockChanged) {
		go func(cfg corelib.AppConfig) {
			if fa := a.existingFloatingAssistant(); fa != nil {
				if soundChanged {
					fa.UpdateSoundConfig(cfg)
				}
				if motionChanged {
					fa.UpdateMotionConfig(cfg)
				}
				if positionLockChanged {
					applyPetPositionLock(fa, cfg.PetPositionLocked)
				}
			}
		}(cfg)
	}
	if !floatingChanged && floatingVoiceCompanionChanged(current, cfg) {
		a.syncPetVoiceCompanion()
	}
	if devicePetChanged && !cfg.HardwareAllowCustomPets || hardwareCustomPetsDisabled {
		// Propagate the active GUI pet immediately. Previously the Hub profile was
		// refreshed only when the GUI happened to send a gateway reply, so changing
		// packs while the ESP was idle had no observable effect. This is a
		// transport-side state transition, not a frontend event: app context can
		// be nil during startup/reconnect while the Hub socket is already live.
		// Gating it on a.ctx therefore silently dropped real pet selections.
		go func(cfg corelib.AppConfig) {
			if hub := a.hubClient(); hub != nil && hub.IsConnected() {
				if err := hub.SendDeviceGatewayPetProfile(cfg); err != nil {
					log.Printf("[device-pet] profile sync failed: %v", err)
				}
			}
			// Local Gateway mode has no Hub relay; broadcast to paired devices
			// directly so they follow the same settings change in real time.
			if a.thirdPartyGateway != nil {
				a.thirdPartyGateway.broadcastPetProfile(a.devicePetProfileForConfig(cfg))
			}
		}(cfg)
	}
	if buddyPetChanged {
		// Switching the system pet must update the USB companion even while
		// the dedicated hardware gateway uses its own custom pet.
		go a.refreshBuddyPetForConfig(cfg)
	}
	if hardwareWelcomeChanged {
		// PatchConfigFields is also used by non-settings callers. Sync here so
		// changing the switch or replacing the WAV cannot depend on the settings
		// panel remaining mounted.
		go func() {
			if err := a.SyncHardwareWelcome(); err != nil {
				log.Printf("[device-welcome] configuration sync failed: %v", err)
			}
		}()
	}
	if hardwareVolumeChanged {
		go func() {
			if err := a.SyncHardwareVolume(); err != nil {
				log.Printf("[device-volume] configuration sync failed: %v", err)
			}
		}()
	}
	if hardwareBrightnessChanged {
		go func() {
			if err := a.SyncHardwareBrightness(); err != nil {
				log.Printf("[device-brightness] configuration sync failed: %v", err)
			}
		}()
	}
	if proxyChanged {
		a.applyConfiguredProxies(cfg)
	}
	// Live-update evolution pipeline policy safely under policyMu.
	a.syncEvolutionPipelineFromConfig(cfg)
	if _, ok := patch["plugins_enabled"]; ok {
		a.syncGoModuleEnabled(&cfg)
	}
	if _, ok := patch["bubao_patrol_config"]; ok && bubaoPatrolConfigSavedHook != nil {
		bubaoPatrolConfigSavedHook(a, &cfg)
	}
	if _, ok := patch["bubao_max_concurrent_tasks"]; ok && a != nil && bubaoQueueConfigPumpHook != nil {
		// 并发上限调大后立刻让队列里等着的任务有机会开始。
		bubaoQueueConfigPumpHook(a)
	}
	log.Printf("[config] PatchConfigFields:done fields=%d keys=%v", len(patch), configPatchKeys(patch))
	return cfg, nil
}

// normalizeOfficeReadFormats keeps the persisted GUI policy canonical and
// rejects formats the extractor cannot route. A nil/empty list is valid: it
// restores the default full OfficeRead scope at runtime.
func normalizeOfficeReadFormats(values []string) ([]string, error) {
	allowed := map[string]struct{}{
		"doc": {}, "docx": {}, "xls": {}, "xlsx": {}, "ppt": {}, "pptx": {},
	}
	seen := make(map[string]struct{}, len(values))
	formats := make([]string, 0, len(values))
	for _, value := range values {
		format := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), ".")
		if format == "" {
			// A non-empty patch with a blank item is malformed rather than an
			// implicit request to shorten the rollout scope. This matches the
			// runtime all-or-nothing parser and prevents an external GUI/API
			// client from accidentally persisting a partially applied policy.
			return nil, fmt.Errorf("office_read_formats contains an empty format")
		}
		if _, ok := allowed[format]; !ok {
			return nil, fmt.Errorf("office_read_formats contains unsupported format %q", value)
		}
		if _, duplicate := seen[format]; duplicate {
			continue
		}
		seen[format] = struct{}{}
		formats = append(formats, format)
	}
	sort.Strings(formats)
	return formats, nil
}

// configPatchKeys extracts sorted keys from a patch map for diagnostic logging.
func configPatchKeys(patch map[string]interface{}) []string {
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	return keys
}

// isSSHConfigField returns true if the patch key relates to SSH host configuration.
// Matches fields containing ssh_host, ssh_port, ssh_user, ssh_key, or the
// aggregate ssh_hosts array field.
func isSSHConfigField(key string) bool {
	k := strings.ToLower(key)
	return strings.Contains(k, "ssh_host") ||
		strings.Contains(k, "ssh_port") ||
		strings.Contains(k, "ssh_user") ||
		strings.Contains(k, "ssh_key")
}

// invalidateOutcomesFromExternalConfigChange triggers tool outcome invalidation
// when an external config edit (detected by file watcher) may have changed
// SSH host or LLM provider fields. This is a best-effort comparison against
// the previous config cache — if the cache is stale, the fingerprint mechanism
// catches the change on the next RecordExperience call.
func (a *App) invalidateOutcomesFromExternalConfigChange(newCfg corelib.AppConfig) {
	tracker := a.usageTracker
	if tracker == nil {
		return
	}
	// Compare LLM provider against the fingerprint's known state to avoid
	// redundant invalidation. We fire invalidation unconditionally here because
	// the file watcher cannot determine which fields changed (it only knows
	// the file was modified). The fingerprint mechanism will deduplicate if
	// the provider hasn't actually changed.
	// This is intentionally simple: invalidate both SSH and LLM tools on any
	// external config file edit. Cost is minimal (just updates timestamps),
	// and the decay formula's grace period (multiplier=1.0 at t=0) ensures
	// no immediate impact if the invalidation was spurious.
	if len(newCfg.SSHHosts) > 0 {
		tracker.InvalidateOutcomes("ssh", "external_config_edit")
	}
	if newCfg.MaclawLLMCurrentProvider != "" {
		for _, toolName := range []string{"craft_tool", "delegate_task", "ask_user"} {
			tracker.InvalidateOutcomes(toolName, "external_config_edit")
		}
	}
}

// PatchConfig performs an atomic read-modify-write on the config store.
// The patchFn receives the current config and may modify any fields.
// Mutation and cache publish run under configMu; disk I/O is serialized by
// configDiskMu outside configMu so concurrent LoadConfig readers are not
// blocked on a storage transaction. This eliminates the TOCTOU race of LoadConfig-
// modify-SaveConfig while keeping the UI path responsive.
//
// Use PatchConfig when updating a small number of fields (credentials, flags)
// while other goroutines may be concurrently modifying the config. Use
// SaveConfig when you hold a complete, authoritative config snapshot (e.g.
// from the frontend settings panel) that needs the full sanitization and
// API-key sync pipeline.
//
// Note: PatchConfig intentionally skips sanitizeCustomNames, syncAllProvider-
// ApiKeys, and post-save side effects (refreshWorkstationMode, etc.) because
// those are only relevant when the corresponding fields change. Callers that
// modify model/API-key/workspace fields should use SaveConfig instead.
func (a *App) SetDefaultLaunchMode(mode string) error {
	launchMode := normalizeLaunchModeKind(mode)
	if launchMode == launchModeInvalid {
		return fmt.Errorf("invalid default launch mode: %s", mode)
	}
	return a.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.DefaultLaunchMode = launchMode.String()
		if launchMode.IsRemote() {
			cfg.RemoteEnabled = true
		}
	})
}

func (a *App) SetAuthRequestSoundConfig(preset string, muted bool) error {
	normalizedPreset := strings.ToLower(strings.TrimSpace(preset))
	switch normalizedPreset {
	case "classic", "soft", "bright", "pulse", "urgent":
	default:
		normalizedPreset = "classic"
	}
	return a.PatchConfig(func(cfg *corelib.AppConfig) {
		cfg.GroupDiscussion.AuthRequestSoundPreset = normalizedPreset
		cfg.GroupDiscussion.AuthRequestSoundMuted = muted
	})
}

func (a *App) PatchConfig(patchFn func(cfg *corelib.AppConfig)) error {
	return a.patchConfig(patchFn, false)
}

func (a *App) PatchConfigIfChanged(patchFn func(cfg *corelib.AppConfig) bool) (bool, error) {
	return a.patchConfigIfChanged(patchFn, false)
}

func configPatchCaller(skip int) string {
	for i := skip; i < skip+8; i++ {
		pc, file, line, ok := goruntime.Caller(i)
		if !ok {
			continue
		}
		fnName := ""
		if fn := goruntime.FuncForPC(pc); fn != nil {
			fnName = fn.Name()
			if idx := strings.LastIndex(fnName, "/"); idx >= 0 {
				fnName = fnName[idx+1:]
			}
		}
		base := filepath.Base(file)
		if base == "app.go" && (strings.Contains(fnName, ".patchConfig") || strings.Contains(fnName, ".PatchConfig")) {
			continue
		}
		if fnName == "" {
			return fmt.Sprintf("%s:%d", base, line)
		}
		return fmt.Sprintf("%s:%d %s", base, line, fnName)
	}
	return "unknown"
}

func (a *App) patchConfigIfChanged(patchFn func(cfg *corelib.AppConfig) bool, allowHubManagedSecurity bool) (bool, error) {
	// Unified write protocol — see config_txn.go.
	return a.mutateConfigMaybe(patchFn, configMutateOpts{
		allowHubManagedSecurity: allowHubManagedSecurity,
		caller:                  configPatchCaller(2),
	})
}

func (a *App) patchConfig(patchFn func(cfg *corelib.AppConfig), allowHubManagedSecurity bool) error {
	// Unified write protocol — see config_txn.go.
	return a.mutateConfig(patchFn, configMutateOpts{
		allowHubManagedSecurity: allowHubManagedSecurity,
		caller:                  configPatchCaller(2),
	})
}

// saveToPath persists through the store selected for path. All config disk
// writers use this helper so configDiskMu serializes their transactions.
// Do not call while holding configMu if the write can be deferred.
func (a *App) saveToPath(path string, config corelib.AppConfig) error {
	a.configDiskMu.Lock()
	defer a.configDiskMu.Unlock()
	a.configWritesInFlight.Add(1)
	defer a.configWritesInFlight.Add(-1)
	store := a.configStoreForPath(path)
	err := store.SaveConfig(config)
	if err == nil {
		a.configLastInternalWrite.Store(time.Now().UnixMilli())
		a.recordConfigFileStateAfterWrite(store.StoragePath())
		// A successful save means the storage is the database now; make sure
		// the watcher follows a storage that switched (first-run migration).
		a.ensureConfigWatchedStoragePath()
	}
	return err
}

type UpdateResult struct {
	HasUpdate           bool   `json:"has_update"`
	LatestVersion       string `json:"latest_version"`
	ReleaseUrl          string `json:"release_url"`
	TagName             string `json:"tag_name"`
	DownloadUrl         string `json:"download_url"`
	DownloadUnavailable bool   `json:"download_unavailable"` // true when new version exists but installer package is not yet available
	SHA256              string `json:"sha256,omitempty"`     // expected sha256 hash of the installer (from manifest)
	Channel             string `json:"channel,omitempty"`    // "stable" or "beta" — which channel this result came from
}

// RollbackRelease is one server-published formal build that can be installed
// from the online update dialog. Builds deliberately remain opaque strings:
// neither the client nor the UI derives a formal version from a beta build.
type RollbackRelease struct {
	Build               string `json:"build"`
	PublishedAt         string `json:"published_at"`
	DownloadUrl         string `json:"download_url"`
	SHA256              string `json:"sha256,omitempty"`
	DownloadUnavailable bool   `json:"download_unavailable"`
}

const (
	githubReleaseDownloadBase = "https://github.com/RapidAI/MaClaw/releases/download"
	githubLatestManifestURL   = "https://github.com/RapidAI/MaClaw/releases/latest/download/latest.json"
	r2LatestManifestURL       = "https://pub-c837069cbe31469590a5fea6235b436b.r2.dev/latest.json"
	r2PublicBaseURL           = "https://pub-c837069cbe31469590a5fea6235b436b.r2.dev"

	// Beta channel manifest URL
	r2BetaManifestURL = "https://pub-c837069cbe31469590a5fea6235b436b.r2.dev/beta.json"

	// Published only by stable release jobs. The contents are the server-side
	// authority for rollbackable formal builds, not a locally inferred history.
	r2StableHistoryURL = "https://pub-c837069cbe31469590a5fea6235b436b.r2.dev/stable-history.json"
)

type updateManifest struct {
	Version string                         `json:"version"`
	Tag     string                         `json:"tag"`
	Assets  map[string]updateManifestAsset `json:"assets"`
}

type updateManifestAsset struct {
	Name   string   `json:"name"`
	Size   int64    `json:"size"`
	URL    string   `json:"url"`
	URLs   []string `json:"urls"`
	SHA256 string   `json:"sha256,omitempty"`
}

type stableHistoryManifest struct {
	Releases []stableHistoryRelease `json:"releases"`
}

type stableHistoryRelease struct {
	Build       string                         `json:"build"`
	PublishedAt string                         `json:"published_at"`
	Assets      map[string]updateManifestAsset `json:"assets"`
}

func isReleaseMirrorURL(rawURL string, targetFileName string, isBeta bool) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme != "https" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return false
	}
	prefix := "latest"
	if isBeta {
		prefix = "beta"
	}
	expectedPath := "/" + prefix + "/" + targetFileName
	if parsed.EscapedPath() != expectedPath {
		return false
	}
	return parsed.Host == mirrorHost(r2PublicBaseURL)
}

func mirrorHost(baseURL string) string {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return parsed.Host
}

func updateHTTPClient(responseHeaderTimeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 6 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   6 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		return nil
	}}
}

func updateTargetFileName() string {
	return updateTargetFileNameFor(brand.Current().DisplayName, goruntime.GOOS)
}

// versionedInstallerFileName qualifies the download destination with the
// target version so installers of different releases never share one path.
// Every download truncates its destination before writing; sharing a fixed
// name across versions let a silent background download overwrite the bytes
// of a rollback (or vice versa) while the user was still deciding, and even
// a hash re-check could not distinguish them once the verified record was
// replaced. The version is stripped to file-name-safe characters only.
func versionedInstallerFileName(fileName, version string) string {
	fileName = strings.TrimSpace(fileName)
	version = strings.TrimSpace(version)
	if fileName == "" || version == "" {
		return fileName
	}
	var clean strings.Builder
	for _, r := range version {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			clean.WriteRune(r)
		default:
			clean.WriteByte('_')
		}
	}
	suffix := strings.Trim(clean.String(), "._-")
	if suffix == "" {
		return fileName
	}
	ext := filepath.Ext(fileName)
	base := strings.TrimSuffix(fileName, ext)
	return base + "-" + suffix + ext
}

func updateTargetFileNameFor(brandName, goos string) string {
	if strings.TrimSpace(brandName) == "" {
		brandName = "MaClaw"
	}
	if goos == "darwin" {
		return brandName + "-Universal.pkg"
	}
	return brandName + "-Setup.exe"
}

func r2ReleaseAssetURL(fileName string, isBeta bool) string {
	prefix := "latest"
	if isBeta {
		prefix = "beta"
	}
	return fmt.Sprintf("%s/%s/%s", r2PublicBaseURL, prefix, fileName)
}

func immutableReleaseAssetURL(baseURL, build, fileName string) string {
	return fmt.Sprintf("%s/releases/%s/%s", baseURL, url.PathEscape(build), url.PathEscape(fileName))
}

// githubReleaseAssetURL is deterministic from the server-published build and
// platform installer name. Rollback history never supplies an arbitrary GitHub
// URL; it only authorizes the immutable R2 archive metadata and checksum.
func githubReleaseAssetURL(build, fileName string) string {
	return fmt.Sprintf("%s/%s/%s", githubReleaseDownloadBase, url.PathEscape(build), url.PathEscape(fileName))
}

func combineDownloadURLList(urls ...string) string {
	seen := make(map[string]bool, len(urls))
	cleaned := make([]string, 0, len(urls))
	for _, url := range urls {
		url = strings.TrimSpace(url)
		if url == "" || seen[url] {
			continue
		}
		seen[url] = true
		cleaned = append(cleaned, url)
	}
	return strings.Join(cleaned, "\n")
}

func manifestAssetDownloadURLs(manifest updateManifest, targetFileName, tagName string, isBeta bool) []string {
	urls := []string{}
	if asset, ok := manifest.Assets[targetFileName]; ok {
		for _, candidateURL := range append(asset.URLs, asset.URL) {
			if isReleaseMirrorURL(candidateURL, targetFileName, isBeta) {
				urls = append(urls, candidateURL)
			}
		}
	}
	if tagName != "" {
		urls = append(urls, r2ReleaseAssetURL(targetFileName, isBeta))
	}
	combined := combineDownloadURLList(urls...)
	if combined == "" {
		return nil
	}
	return strings.Split(combined, "\n")
}

func (a *App) CheckUpdate(currentVersion string) (UpdateResult, error) {
	release, source, err := a.fetchLatestReleaseFast()
	if err != nil {
		a.log(a.tr("CheckUpdate: all update sources failed: %v", err))
		return UpdateResult{LatestVersion: "fetch_failed", ReleaseUrl: ""}, err
	}
	a.log(a.tr("CheckUpdate: using update source: %s", source))
	return a.buildUpdateResult(currentVersion, release, false)
}

// buildUpdateResult is the shared version comparison and URL construction logic
// used by both CheckUpdate (stable) and CheckUpdateBeta (beta).
func (a *App) buildUpdateResult(currentVersion string, release latestReleaseInfo, isBeta bool) (UpdateResult, error) {
	targetFileName := updateTargetFileName()

	tagName := strings.TrimSpace(release.TagName)
	if tagName == "" {
		tagName = strings.TrimSpace(release.Name)
	}
	if tagName == "" {
		return UpdateResult{LatestVersion: "unknown", ReleaseUrl: ""}, fmt.Errorf("no version found in release")
	}

	githubDownloadUrl := strings.TrimSpace(release.GitHubDownloadURL)
	if githubDownloadUrl == "" {
		githubDownloadUrl = githubReleaseAssetURL(tagName, targetFileName)
	}
	downloadUrl := strings.TrimSpace(release.DownloadURL)
	if downloadUrl == "" {
		primary := r2ReleaseAssetURL(targetFileName, isBeta)
		if !isBeta {
			primary = immutableReleaseAssetURL(r2PublicBaseURL, tagName, targetFileName)
		}
		downloadUrl = combineDownloadURLList(
			primary,
			r2ReleaseAssetURL(targetFileName, isBeta),
			githubDownloadUrl,
		)
	}

	displayVersion := strings.TrimSpace(tagName)
	if !strings.HasPrefix(strings.ToUpper(displayVersion), "V") {
		displayVersion = "V" + displayVersion
	}
	latestVersionForComparison := strings.TrimPrefix(strings.TrimSpace(strings.ToLower(tagName)), "v")
	latestVersionForComparison = strings.Split(latestVersionForComparison, " ")[0]
	cleanCurrent := strings.TrimPrefix(strings.TrimSpace(strings.ToLower(currentVersion)), "v")
	cleanCurrent = strings.Split(cleanCurrent, " ")[0]

	channel := "stable"
	if isBeta {
		channel = "beta"
	}
	a.log(a.tr("CheckUpdate[%s]: Latest=%s, Current=%s, Display=%s", channel, latestVersionForComparison, cleanCurrent, displayVersion))
	if compareVersions(latestVersionForComparison, cleanCurrent) > 0 {
		a.log(a.tr("CheckUpdate[%s]: Update available! %s > %s", channel, latestVersionForComparison, cleanCurrent))
		return UpdateResult{HasUpdate: true, LatestVersion: displayVersion, ReleaseUrl: release.ReleaseURL, TagName: tagName, DownloadUrl: downloadUrl, DownloadUnavailable: downloadUrl == "", SHA256: release.SHA256, Channel: channel}, nil
	}
	a.log(a.tr("CheckUpdate[%s]: Already on latest version", channel))
	return UpdateResult{HasUpdate: false, LatestVersion: displayVersion, ReleaseUrl: release.ReleaseURL, TagName: tagName, DownloadUrl: downloadUrl, SHA256: release.SHA256, Channel: channel}, nil
}

// CheckUpdateBeta checks for updates when the user opts into 尝鲜测试版.
// It fetches both the beta and stable channels (in parallel) and returns the
// newer one, so a newer formal release is never hidden behind an older beta build.
func (a *App) CheckUpdateBeta(currentVersion string) (UpdateResult, error) {
	type channelOutcome struct {
		result UpdateResult
		err    error
	}
	var beta, stable channelOutcome
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				beta.err = fmt.Errorf("beta check panic: %v", r)
			}
		}()
		release, source, err := a.fetchBetaReleaseFast()
		if err != nil {
			a.log(a.tr("CheckUpdateBeta: all beta sources failed: %v", err))
			beta.err = err
			return
		}
		a.log(a.tr("CheckUpdateBeta: using beta source: %s", source))
		beta.result, beta.err = a.buildUpdateResult(currentVersion, release, true)
	}()
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				stable.err = fmt.Errorf("stable check panic: %v", r)
			}
		}()
		release, source, err := a.fetchLatestReleaseFast()
		if err != nil {
			a.log(a.tr("CheckUpdateBeta: stable check failed: %v", err))
			stable.err = err
			return
		}
		a.log(a.tr("CheckUpdateBeta: also checked stable source: %s", source))
		stable.result, stable.err = a.buildUpdateResult(currentVersion, release, false)
	}()
	wg.Wait()

	result, err := pickPreferredUpdateResult(beta.result, beta.err, stable.result, stable.err)
	if err != nil {
		a.log(a.tr("CheckUpdateBeta: all update sources failed: %v", err))
		return result, err
	}
	a.log(a.tr("CheckUpdateBeta: preferred channel=%s latest=%s has_update=%v", result.Channel, result.LatestVersion, result.HasUpdate))
	return result, nil
}

// updateResultVersionKey returns the best string for semver comparison.
// Prefer TagName (raw manifest tag) over LatestVersion (display, may have a V prefix).
func updateResultVersionKey(r UpdateResult) string {
	if tag := strings.TrimSpace(r.TagName); tag != "" {
		return tag
	}
	return strings.TrimSpace(r.LatestVersion)
}

// pickPreferredUpdateResult chooses the better of beta and stable update results.
// The user opted into beta, so equal versions prefer beta; a strictly newer
// stable release always wins so formal updates are not masked by the beta channel.
func pickPreferredUpdateResult(beta UpdateResult, betaErr error, stable UpdateResult, stableErr error) (UpdateResult, error) {
	if betaErr != nil && stableErr != nil {
		return UpdateResult{LatestVersion: "fetch_failed", ReleaseUrl: ""}, fmt.Errorf("beta: %v; stable: %v", betaErr, stableErr)
	}
	if betaErr != nil {
		return stable, nil
	}
	if stableErr != nil {
		return beta, nil
	}
	// Prefer whichever release is strictly newer; on tie keep beta (user opted in).
	if compareVersions(updateResultVersionKey(stable), updateResultVersionKey(beta)) > 0 {
		return stable, nil
	}
	return beta, nil
}

func (a *App) fetchBetaReleaseFast() (latestReleaseInfo, string, error) {
	return a.fetchFirstManifestRelease([]updateSourceSpec{{source: "r2-beta", url: r2BetaManifestURL, timeout: 5 * time.Second}})
}

type latestReleaseInfo struct {
	TagName           string
	Name              string
	ReleaseURL        string
	DownloadURL       string
	GitHubDownloadURL string
	SHA256            string
}

// updateSourceSpec is one compiled-in manifest endpoint. The public URLs are
// fixed at build time; a manifest can never redirect the client elsewhere.
type updateSourceSpec struct {
	source  string
	url     string
	timeout time.Duration
}

func latestManifestSources() []updateSourceSpec {
	return []updateSourceSpec{
		{source: "github", url: githubLatestManifestURL, timeout: 4 * time.Second},
		{source: "r2", url: r2LatestManifestURL, timeout: 5 * time.Second},
	}
}

func (a *App) fetchLatestReleaseFast() (latestReleaseInfo, string, error) {
	return a.fetchFirstManifestRelease(latestManifestSources())
}

// fetchFirstManifestRelease queries every manifest source concurrently and
// returns the first successful answer. GitHub and the R2 mirror serve the
// same publisher-generated manifest, so the winner changes nothing about
// which release is discovered. On machines where github.com is unreachable
// this keeps each check at mirror latency instead of always paying a dead
// source's full timeout first. A source that answers first but fails does
// not end the check; the slower source still gets to win.
func (a *App) fetchFirstManifestRelease(sources []updateSourceSpec) (latestReleaseInfo, string, error) {
	type outcome struct {
		release latestReleaseInfo
		source  string
		err     error
	}
	results := make(chan outcome, len(sources))
	for _, spec := range sources {
		spec := spec
		a.log(a.tr("CheckUpdate: Starting %s manifest check against %s", spec.source, spec.url))
		go func() {
			release, err := a.fetchManifestLatestRelease(spec.source, spec.url, spec.timeout)
			results <- outcome{release: release, source: spec.source, err: err}
		}()
	}
	failures := make([]string, 0, len(sources))
	for range sources {
		out := <-results
		if out.err == nil {
			if len(failures) > 0 {
				a.log(a.tr("CheckUpdate: using %s manifest after other sources failed: %s", out.source, strings.Join(failures, "; ")))
			}
			return out.release, out.source, nil
		}
		failures = append(failures, fmt.Sprintf("%s: %v", out.source, out.err))
	}
	return latestReleaseInfo{}, "", fmt.Errorf("all latest manifest checks failed: %s", strings.Join(failures, "; "))
}

func (a *App) fetchManifestLatestRelease(source, manifestURL string, timeout time.Duration) (latestReleaseInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", manifestURL, nil)
	if err != nil {
		return latestReleaseInfo{}, err
	}
	req.Header.Set("User-Agent", brand.Current().DisplayName)
	client := updateHTTPClient(timeout)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return latestReleaseInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		bodyText, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return latestReleaseInfo{}, fmt.Errorf("%s latest manifest returned status %d: %s", source, resp.StatusCode, string(bodyText))
	}
	var manifest updateManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&manifest); err != nil {
		return latestReleaseInfo{}, err
	}
	tagName := strings.TrimSpace(manifest.Tag)
	if tagName == "" {
		tagName = strings.TrimSpace(manifest.Version)
	}
	// A parseable body without a tag/version (stale object, captive portal,
	// truncated publish) is a failed check, not a successful empty answer:
	// treating it as success here would skip the mirror fallback entirely.
	if tagName == "" {
		return latestReleaseInfo{}, fmt.Errorf("%s latest manifest has no tag/version", source)
	}
	targetFileName := updateTargetFileName()
	isBeta := strings.Contains(tagName, "-beta") || strings.Contains(tagName, "-alpha") || strings.Contains(tagName, "-rc")
	mirrorURLs := manifestAssetDownloadURLs(manifest, targetFileName, tagName, isBeta)
	githubURL := githubReleaseAssetURL(tagName, targetFileName)
	sha256 := ""
	if asset, ok := manifest.Assets[targetFileName]; ok {
		sha256 = strings.TrimSpace(asset.SHA256)
	}
	// The immutable per-tag mirror always matches the manifest checksum.
	// latest/<file> is rewritten before the manifest during publish, so it
	// is only a later fallback; beta has no per-tag mirror directory.
	var r2URLs []string
	if isBeta {
		r2URLs = []string{r2ReleaseAssetURL(targetFileName, true)}
	} else {
		r2URLs = []string{
			immutableReleaseAssetURL(r2PublicBaseURL, tagName, targetFileName),
			r2ReleaseAssetURL(targetFileName, false),
		}
	}
	// The client only accepts the compiled-in public mirror from the
	// manifest; never let remote metadata introduce an arbitrary download host.
	downloadURLs := append(append(r2URLs, githubURL), mirrorURLs...)
	return latestReleaseInfo{TagName: tagName, Name: tagName, ReleaseURL: "https://github.com/RapidAI/MaClaw/releases/latest", DownloadURL: combineDownloadURLList(downloadURLs...), GitHubDownloadURL: githubURL, SHA256: sha256}, nil
}

// ListRollbackReleases returns at most five formal builds from the server-
// published history. The client never synthesizes this list from local state or
// from a beta manifest.
func (a *App) ListRollbackReleases() ([]RollbackRelease, error) {
	// Prefer the static R2 history manifest first so normal rollback checks
	// never hit api.github.com or consume GitHub API rate-limit quota.
	// Fall back to GitHub Releases only if R2 fails or has fewer than 5 builds.
	var failures []string
	var mirror []RollbackRelease
	if releases, err := fetchStableHistory("r2", r2StableHistoryURL, 6*time.Second); err == nil {
		mirror = releases
		a.log(a.tr("ListRollbackReleases: using r2 stable history (%d)", len(releases)))
	} else {
		failures = append(failures, fmt.Sprintf("r2: %v", err))
		a.log(a.tr("ListRollbackReleases: r2 stable history failed, trying github fallback: %v", err))
	}
	var github []RollbackRelease
	if len(mirror) < 5 {
		releases, err := fetchGitHubStableHistory(20 * time.Second)
		if err != nil {
			failures = append(failures, fmt.Sprintf("github: %v", err))
		} else {
			github = releases
			a.log(a.tr("ListRollbackReleases: using github releases fallback (%d)", len(releases)))
		}
	}
	merged := mergeRollbackReleases(mirror, github, 5)
	if len(merged) == 0 {
		if len(failures) == 0 {
			failures = append(failures, "no valid rollback releases")
		}
		return nil, fmt.Errorf("all stable history checks failed: %s", strings.Join(failures, "; "))
	}
	return merged, nil
}

type githubReleaseSummary struct {
	TagName     string `json:"tag_name"`
	PublishedAt string `json:"published_at"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

const githubReleaseListMaxBytes = 16 * 1024 * 1024

// A release page includes every platform asset, so thirty releases are large
// enough to miss the desktop deadline. The client then keeps only the mirror
// catalogue. Pages of ten stay inside that deadline, and three pages still
// cover the same thirty newest releases when drafts or missing installers
// mean the first page has fewer than five usable builds.
const (
	githubRollbackPageSize = 10
	githubRollbackMaxPages = 3
)

var errGitHubReleasePageTruncated = errors.New("github releases page truncated")

// decodeGitHubReleaseSummaries keeps the response bounded while allowing for
// the large platform-asset catalogue attached to each release. The array is
// newest-first. A read error, or a body that is not a complete JSON array,
// still returns every release object that was fully present at the start.
// A deadline or a short body then cannot discard builds already in hand.
func decodeGitHubReleaseSummaries(r io.Reader) ([]githubReleaseSummary, error) {
	// Read one byte past the cap so an oversized response cannot be mistaken
	// for a successfully decoded prefix when the JSON value happens to end at
	// the limit.
	data, readErr := io.ReadAll(io.LimitReader(r, githubReleaseListMaxBytes+1))
	if len(data) > githubReleaseListMaxBytes {
		return nil, fmt.Errorf("github releases response exceeds %d bytes", githubReleaseListMaxBytes)
	}
	if readErr == nil {
		var summaries []githubReleaseSummary
		if err := json.Unmarshal(data, &summaries); err != nil {
			readErr = err
		} else {
			return summaries, nil
		}
	}
	if summaries, ok := githubReleaseSummaryPrefix(data); ok {
		return summaries, errGitHubReleasePageTruncated
	}
	return nil, readErr
}

// githubReleaseSummaryPrefix returns release objects that were fully present
// at the start of a newest-first JSON array. A value cut off mid-object is
// not returned.
func githubReleaseSummaryPrefix(data []byte) ([]githubReleaseSummary, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	token, err := dec.Token()
	if err != nil {
		return nil, false
	}
	delim, ok := token.(json.Delim)
	if !ok || delim != '[' {
		return nil, false
	}
	summaries := make([]githubReleaseSummary, 0)
	for dec.More() {
		var summary githubReleaseSummary
		if err := dec.Decode(&summary); err != nil {
			break
		}
		summaries = append(summaries, summary)
	}
	return summaries, len(summaries) > 0
}

func githubRollbackReleasesURL(page int) string {
	return fmt.Sprintf("https://api.github.com/repos/RapidAI/MaClaw/releases?per_page=%d&page=%d", githubRollbackPageSize, page)
}

// collectGitHubRollbackSummaries reads newest-first pages until this brand
// has five digest-backed builds, the catalogue ends, or the deadline is
// exhausted. A later page is older, so it cannot add a build newer than five
// already accepted. A failed later page keeps the earlier pages. A page cut
// off before its closing bracket is read once more; the complete releases
// already decoded are kept when that retry fails or is shorter. The next
// page is not read after that, because it would skip the unread tail.
func collectGitHubRollbackSummaries(ctx context.Context, fetchPage func(context.Context, int) ([]githubReleaseSummary, error), targetFileName string) ([]githubReleaseSummary, error) {
	var combined []githubReleaseSummary
	var truncatedPrefix []githubReleaseSummary
	retriedTruncation := false
	for page := 1; page <= githubRollbackMaxPages; page++ {
		if err := ctx.Err(); err != nil {
			if len(truncatedPrefix) > 0 {
				combined = append(combined, truncatedPrefix...)
			}
			if len(combined) == 0 {
				return nil, err
			}
			return combined, nil
		}
		summaries, err := fetchPage(ctx, page)
		if errors.Is(err, errGitHubReleasePageTruncated) {
			if !retriedTruncation && ctx.Err() == nil {
				retriedTruncation = true
				truncatedPrefix = summaries
				page--
				continue
			}
			if len(summaries) < len(truncatedPrefix) {
				summaries = truncatedPrefix
			}
			combined = append(combined, summaries...)
			break
		}
		if err != nil {
			if len(truncatedPrefix) > 0 {
				combined = append(combined, truncatedPrefix...)
			}
			if len(combined) == 0 {
				return nil, err
			}
			return combined, nil
		}
		retriedTruncation = false
		truncatedPrefix = nil
		combined = append(combined, summaries...)
		if len(summaries) < githubRollbackPageSize || len(rollbackReleasesFromGitHubSummaries(combined, targetFileName)) >= 5 {
			break
		}
	}
	return combined, nil
}

func fetchGitHubRollbackPage(ctx context.Context, client *http.Client, pageURL string) ([]githubReleaseSummary, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", brand.Current().DisplayName)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github releases returned status %d", resp.StatusCode)
	}
	if resp.ContentLength > githubReleaseListMaxBytes {
		return nil, fmt.Errorf("github releases response exceeds %d bytes", githubReleaseListMaxBytes)
	}
	return decodeGitHubReleaseSummaries(resp.Body)
}

// fetchGitHubStableHistory derives rollback metadata from public, non-draft,
// non-prerelease GitHub releases. The checksum is the digest GitHub publishes
// on the brand installer itself. latest.json is only a fallback when that
// digest is missing, so one slow manifest download cannot stop the walk after
// the newest build and hide every older OEM package.
func fetchGitHubStableHistory(timeout time.Duration) ([]RollbackRelease, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	client := updateHTTPClient(timeout)
	defer client.CloseIdleConnections()
	target := updateTargetFileName()
	summaries, err := collectGitHubRollbackSummaries(ctx, func(ctx context.Context, page int) ([]githubReleaseSummary, error) {
		return fetchGitHubRollbackPage(ctx, client, githubRollbackReleasesURL(page))
	}, target)
	if err != nil {
		return nil, err
	}
	result := rollbackReleasesFromGitHubSummaries(summaries, target)
	// Five digest-backed builds are not always the five newest. A newer
	// formal release can lack an asset digest and still publish latest.json.
	// The fill skips builds that cannot enter that newest-five window, so a
	// full digest result does not download manifests for older releases.
	filled, fillErr := rollbackReleasesFromGitHubManifests(ctx, summaries, target, result)
	if fillErr != nil && len(result) == 0 {
		return nil, fillErr
	}
	result = mergeRollbackReleases(result, filled, 5)
	if len(result) == 0 {
		return nil, fmt.Errorf("github releases contain no valid rollback releases")
	}
	return result, nil
}

// githubDigestSHA256 accepts the digest GitHub attaches to a release asset
// (`sha256:` plus 64 hex characters). Anything else is refused so a missing
// or non-sha256 digest cannot be stored as an installer checksum.
func githubDigestSHA256(digest string) (string, bool) {
	digest = strings.TrimSpace(digest)
	const prefix = "sha256:"
	if len(digest) <= len(prefix) || !strings.EqualFold(digest[:len(prefix)], prefix) {
		return "", false
	}
	hexPart := digest[len(prefix):]
	if !validSHA256Digest(hexPart) {
		return "", false
	}
	return strings.ToLower(hexPart), true
}

// rollbackReleasesFromGitHubSummaries lists formal builds whose brand
// installer is attached to the release and carries a GitHub sha256 digest.
// It does not download latest.json and does not invent a checksum. The page
// is not trusted to be newest-first: every matching build is kept, then the
// five newest are returned.
func rollbackReleasesFromGitHubSummaries(summaries []githubReleaseSummary, targetFileName string) []RollbackRelease {
	const limit = 5
	result := make([]RollbackRelease, 0, limit)
	index := make(map[string]int)
	for _, summary := range summaries {
		if summary.Draft || summary.Prerelease {
			continue
		}
		build := strings.TrimSpace(summary.TagName)
		publishedAt := strings.TrimSpace(summary.PublishedAt)
		if build == "" || !validRollbackPublishedAt(publishedAt) {
			continue
		}
		var installerURL, digest string
		for _, asset := range summary.Assets {
			if asset.Name != targetFileName {
				continue
			}
			installerURL = strings.TrimSpace(asset.BrowserDownloadURL)
			digest = asset.Digest
			break
		}
		sha, ok := githubDigestSHA256(digest)
		if !ok || !validGitHubReleaseAssetURL(installerURL, build, targetFileName) {
			continue
		}
		candidate := RollbackRelease{
			Build:       build,
			PublishedAt: publishedAt,
			DownloadUrl: combineDownloadURLList(githubReleaseAssetURL(build, targetFileName), immutableReleaseAssetURL(r2PublicBaseURL, build, targetFileName)),
			SHA256:      sha,
		}
		if pos, exists := index[build]; exists {
			if !rollbackPublishedAfter(publishedAt, result[pos].PublishedAt) {
				continue
			}
			result[pos] = candidate
			continue
		}
		index[build] = len(result)
		result = append(result, candidate)
	}
	sortRollbackReleases(result)
	if len(result) > limit {
		result = result[:limit]
	}
	return result
}

// rollbackManifestCandidates lists formal releases whose brand installer has
// no usable GitHub digest, newest first. Drafts, releases the digest pass
// already accepted, and releases without a valid latest.json attachment are
// omitted. The page order is not trusted: spending the shared deadline on an
// older manifest can cancel the walk before a newer digest-less build is read.
func rollbackManifestCandidates(summaries []githubReleaseSummary, targetFileName string, digested []RollbackRelease) []githubReleaseSummary {
	already := make(map[string]bool, len(digested))
	for _, release := range digested {
		already[strings.TrimSpace(release.Build)] = true
	}
	ordered := make([]githubReleaseSummary, 0, len(summaries))
	for _, summary := range summaries {
		if summary.Draft || summary.Prerelease {
			continue
		}
		build := strings.TrimSpace(summary.TagName)
		publishedAt := strings.TrimSpace(summary.PublishedAt)
		if build == "" || already[build] || !validRollbackPublishedAt(publishedAt) {
			continue
		}
		var installerURL, manifestURL, digest string
		for _, asset := range summary.Assets {
			switch asset.Name {
			case targetFileName:
				installerURL = strings.TrimSpace(asset.BrowserDownloadURL)
				digest = asset.Digest
			case "latest.json":
				manifestURL = strings.TrimSpace(asset.BrowserDownloadURL)
			}
		}
		if _, ok := githubDigestSHA256(digest); ok && validGitHubReleaseAssetURL(installerURL, build, targetFileName) {
			continue
		}
		if !validGitHubReleaseAssetURL(installerURL, build, targetFileName) || !validGitHubReleaseAssetURL(manifestURL, build, "latest.json") {
			continue
		}
		ordered = append(ordered, summary)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return rollbackPublishedAfter(ordered[i].PublishedAt, ordered[j].PublishedAt)
	})
	return ordered
}

// rollbackReleasesFromGitHubManifests is the digest-less fallback. Each
// release still has to publish latest.json with the brand installer's
// checksum. digested is the newest-first digest pass. Candidates are walked
// newest first, and the walk stops once a build can no longer be one of the
// five newest, so an older manifest is not downloaded once the window is full.
func rollbackReleasesFromGitHubManifests(ctx context.Context, summaries []githubReleaseSummary, targetFileName string, digested []RollbackRelease) ([]RollbackRelease, error) {
	const limit = 5
	accepted := append([]RollbackRelease(nil), digested...)
	sortRollbackReleases(accepted)
	if len(accepted) > limit {
		accepted = accepted[:limit]
	}
	result := make([]RollbackRelease, 0, limit)
	seen := make(map[string]bool, limit)
	for _, summary := range rollbackManifestCandidates(summaries, targetFileName, digested) {
		build := strings.TrimSpace(summary.TagName)
		publishedAt := strings.TrimSpace(summary.PublishedAt)
		if build == "" || seen[build] {
			continue
		}
		if !rollbackReleaseCanEnter(accepted, publishedAt) {
			break
		}
		if ctx.Err() != nil {
			break
		}
		var manifestURL string
		for _, asset := range summary.Assets {
			if asset.Name == "latest.json" {
				manifestURL = strings.TrimSpace(asset.BrowserDownloadURL)
				break
			}
		}
		sha, err := fetchGitHubReleaseSHA256(ctx, manifestURL, targetFileName)
		if err != nil || !validSHA256Digest(sha) {
			continue
		}
		candidate := RollbackRelease{
			Build:       build,
			PublishedAt: publishedAt,
			DownloadUrl: combineDownloadURLList(githubReleaseAssetURL(build, targetFileName), immutableReleaseAssetURL(r2PublicBaseURL, build, targetFileName)),
			SHA256:      strings.ToLower(strings.TrimSpace(sha)),
		}
		result = append(result, candidate)
		seen[build] = true
		accepted = append(accepted, candidate)
		sortRollbackReleases(accepted)
		if len(accepted) > limit {
			accepted = accepted[:limit]
		}
	}
	sortRollbackReleases(result)
	if len(result) == 0 {
		if len(digested) > 0 {
			return nil, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("github releases contain no valid rollback releases")
	}
	return result, nil
}

// rollbackReleaseCanEnter reports whether publishedAt can be one of the five
// newest formal builds. accepted is newest-first. Fewer than five accepted
// builds still leave an open slot.
func rollbackReleaseCanEnter(accepted []RollbackRelease, publishedAt string) bool {
	const limit = 5
	if len(accepted) < limit {
		return true
	}
	return rollbackPublishedAfter(publishedAt, accepted[limit-1].PublishedAt)
}

// mergeRollbackReleases keeps the newest formal builds. primary wins when the
// same build appears in both sources, so a GitHub digest is not replaced by a
// mirror copy of the same release.
func mergeRollbackReleases(primary, extra []RollbackRelease, limit int) []RollbackRelease {
	if limit <= 0 {
		return nil
	}
	byBuild := make(map[string]RollbackRelease, len(primary)+len(extra))
	order := make([]string, 0, len(primary)+len(extra))
	add := func(release RollbackRelease, overwrite bool) {
		build := strings.TrimSpace(release.Build)
		if build == "" || (byBuild[build].Build != "" && !overwrite) {
			return
		}
		if !validRollbackPublishedAt(release.PublishedAt) || !validSHA256Digest(release.SHA256) || strings.TrimSpace(release.DownloadUrl) == "" {
			return
		}
		if _, ok := byBuild[build]; !ok {
			order = append(order, build)
		}
		release.Build = build
		byBuild[build] = release
	}
	for _, release := range extra {
		add(release, false)
	}
	for _, release := range primary {
		add(release, true)
	}
	releases := make([]RollbackRelease, 0, len(order))
	for _, build := range order {
		releases = append(releases, byBuild[build])
	}
	sortRollbackReleases(releases)
	if len(releases) > limit {
		releases = releases[:limit]
	}
	return releases
}

func sortRollbackReleases(releases []RollbackRelease) {
	sort.SliceStable(releases, func(i, j int) bool {
		return rollbackPublishedAfter(releases[i].PublishedAt, releases[j].PublishedAt)
	})
}

func rollbackPublishedAfter(left, right string) bool {
	leftTime, leftErr := time.Parse(time.RFC3339, strings.TrimSpace(left))
	rightTime, rightErr := time.Parse(time.RFC3339, strings.TrimSpace(right))
	if leftErr != nil || rightErr != nil {
		return strings.TrimSpace(left) > strings.TrimSpace(right)
	}
	return leftTime.After(rightTime)
}

func validGitHubReleaseAssetURL(rawURL, build, fileName string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme != "https" || parsed.Host != "github.com" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return false
	}
	expected := "/RapidAI/MaClaw/releases/download/" + url.PathEscape(build) + "/" + url.PathEscape(fileName)
	return parsed.EscapedPath() == expected
}

func fetchGitHubReleaseSHA256(ctx context.Context, manifestURL, target string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", brand.Current().DisplayName)
	client := updateHTTPClient(8 * time.Second)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github latest manifest returned status %d", resp.StatusCode)
	}
	var manifest updateManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&manifest); err != nil {
		return "", err
	}
	asset, ok := manifest.Assets[target]
	if !ok {
		return "", fmt.Errorf("manifest missing %s", target)
	}
	return strings.TrimSpace(asset.SHA256), nil
}

func fetchStableHistory(source, historyURL string, timeout time.Duration) ([]RollbackRelease, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, historyURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", brand.Current().DisplayName)
	client := updateHTTPClient(timeout)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s stable history returned status %d", source, resp.StatusCode)
	}
	var manifest stableHistoryManifest
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024))
	if err := decoder.Decode(&manifest); err != nil {
		return nil, err
	}
	releases := rollbackReleasesFromManifest(manifest, updateTargetFileName())
	if len(releases) == 0 {
		return nil, fmt.Errorf("%s stable history contains no valid rollback releases", source)
	}
	return releases, nil
}

func rollbackReleasesFromManifest(manifest stableHistoryManifest, targetFileName string) []RollbackRelease {
	const limit = 5
	releases := make([]RollbackRelease, 0, len(manifest.Releases))
	index := make(map[string]int, len(manifest.Releases))
	for _, release := range manifest.Releases {
		build := strings.TrimSpace(release.Build)
		publishedAt := strings.TrimSpace(release.PublishedAt)
		asset, ok := release.Assets[targetFileName]
		if build == "" || !validRollbackPublishedAt(publishedAt) || !ok || !validSHA256Digest(asset.SHA256) {
			continue
		}
		// Use only URLs that correspond to this build's fixed, immutable public
		// mirror location. History payloads provide the build/date/hash only;
		// they cannot redirect the installer to an arbitrary host.
		r2URL := immutableReleaseAssetURL(r2PublicBaseURL, build, targetFileName)
		if !rollbackAssetURLsMatch(asset, r2URL) {
			continue
		}
		// Prefer GitHub's release attachment for rollback downloads so the
		// project mirrors carry less egress, then retain R2 as a verified
		// fallback when GitHub is unavailable.
		candidate := RollbackRelease{
			Build:       build,
			PublishedAt: publishedAt,
			DownloadUrl: combineDownloadURLList(githubReleaseAssetURL(build, targetFileName), r2URL),
			SHA256:      strings.TrimSpace(asset.SHA256),
		}
		if pos, exists := index[build]; exists {
			if !rollbackPublishedAfter(publishedAt, releases[pos].PublishedAt) {
				continue
			}
			releases[pos] = candidate
			continue
		}
		index[build] = len(releases)
		releases = append(releases, candidate)
	}
	// The catalogue is defined as the five newest formal builds. File order
	// is not that order: a prepend failure or a hand-edited history must not
	// hide a newer build behind the first five rows.
	sortRollbackReleases(releases)
	if len(releases) > limit {
		releases = releases[:limit]
	}
	return releases
}

// validRollbackPublishedAt accepts the UTC RFC 3339 timestamp emitted by the
// release publisher. The UI displays its calendar-date prefix verbatim, so do
// not admit arbitrary strings that could be mistaken for a formal release
// date.
func validRollbackPublishedAt(value string) bool {
	_, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	return err == nil
}

func validSHA256Digest(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) != 64 {
		return false
	}
	for _, char := range value {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
			return false
		}
	}
	return true
}

func rollbackAssetURLsMatch(asset updateManifestAsset, allowedURLs ...string) bool {
	allowed := map[string]bool{}
	for _, allowedURL := range allowedURLs {
		allowed[allowedURL] = true
	}
	for _, candidate := range append(asset.URLs, asset.URL) {
		if allowed[strings.TrimSpace(candidate)] {
			return true
		}
	}
	return false
}

// Helper function to get map keys
func getMapKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

type DownloadProgress struct {
	Percentage    float64                `json:"percentage"`
	Downloaded    int64                  `json:"downloaded"`
	Total         int64                  `json:"total"`
	Status        downloadProgressStatus `json:"status"`
	RuntimeStatus agentruntime.JobStatus `json:"runtime_status"`
	Source        string                 `json:"source,omitempty"`
	Error         string                 `json:"error,omitempty"`
}

// downloadCancelDrainTimeout bounds how long a new download waits for a
// cancelled one to release the shared destination file.
const downloadCancelDrainTimeout = 5 * time.Second

// downloadStallTimeout aborts a download whose body delivers zero bytes for
// this long, so a half-open connection cannot hold the whole source timeout.
const downloadStallTimeout = 60 * time.Second

// downloadCanceler tracks one in-flight download. done is closed when the
// attempt has returned, which is the point at which the destination file is
// closed again.
type downloadCanceler struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (a *App) DownloadUpdate(url string, fileName string) (string, error) {
	return a.DownloadUpdateWithSHA256(url, fileName, "")
}

func (a *App) DownloadUpdateWithSHA256(url string, fileName string, expectedSHA256 string) (string, error) {
	return a.downloadUpdateWithSHA256(url, fileName, expectedSHA256, true)
}

func (a *App) downloadUpdateWithSHA256(url string, fileName string, expectedSHA256 string, emitProgress bool) (string, error) {
	emitDownloadProgress := func(progress DownloadProgress) {
		if emitProgress {
			a.emitEvent("download-progress", progress)
		}
	}
	// The name is joined with the Downloads folder and that path is what
	// LaunchInstallerAndExit later runs silently and elevated: keep it a bare
	// file name so a crafted manifest cannot aim the launch elsewhere.
	safeName, err := sanitizeInstallerFileName(fileName)
	if err != nil {
		a.log(fmt.Sprintf("DownloadUpdate: rejected file name %q: %v", fileName, err))
		return "", err
	}
	fileName = safeName
	urls := splitDownloadURLs(url)
	if len(urls) == 0 {
		return "", fmt.Errorf("download url is empty")
	}
	a.log(fmt.Sprintf("DownloadUpdate: Starting download candidates: %v", urls))
	downloadsDir, err := a.GetDownloadsFolder()
	if err != nil {
		return "", fmt.Errorf("failed to get downloads folder: %w", err)
	}
	destPath := filepath.Join(downloadsDir, fileName)
	ctx, cancel := context.WithCancel(context.Background())
	downloadID := downloadRegistryKey(fileName)
	canceler := &downloadCanceler{cancel: cancel, done: make(chan struct{})}
	// A cancelled download keeps the destination open until its next read
	// returns, and on Windows an open file can neither be deleted nor
	// recreated. Drain the previous attempt before touching the same name,
	// otherwise "download again" fails with a sharing violation.
	a.downloadMutex.Lock()
	previous, hadPrevious := a.downloadCancelers[downloadID]
	a.downloadMutex.Unlock()
	if hadPrevious {
		previous.cancel()
		select {
		case <-previous.done:
		case <-time.After(downloadCancelDrainTimeout):
			a.log("DownloadUpdate: previous download did not release the destination in time; continuing")
		}
	}
	a.downloadMutex.Lock()
	a.downloadCancelers[downloadID] = canceler
	a.downloadMutex.Unlock()
	// This attempt rewrites the destination file. A record left over from an
	// earlier verified download of this same file must not authorize it again:
	// os.Create truncates in place, so a no-hash manifest's file-identity check
	// could otherwise bless a half-written installer if a launch ran
	// mid-download. Other targets keep their own verified entries: their files
	// are version-qualified and do not share this destination.
	a.forgetVerifiedInstaller(destPath)
	defer func() {
		a.downloadMutex.Lock()
		// Only clear our own entry: a newer download may already own the key.
		if current, ok := a.downloadCancelers[downloadID]; ok && current == canceler {
			delete(a.downloadCancelers, downloadID)
		}
		a.downloadMutex.Unlock()
		cancel()
		close(canceler.done)
	}()

	var lastErr error
	failures := make([]string, 0, len(urls))
	for index, candidateURL := range urls {
		if _, err := os.Stat(destPath); err == nil {
			_ = os.Remove(destPath)
		}
		a.log(fmt.Sprintf("DownloadUpdate: Trying source %d/%d: %s", index+1, len(urls), candidateURL))
		emitDownloadProgress(DownloadProgress{Status: downloadProgressStatusDownloading, Source: downloadSourceHost(candidateURL)})
		path, err := a.downloadUpdateFromURL(ctx, candidateURL, fileName, destPath, emitDownloadProgress)
		if err == nil {
			// SHA256 verification (if expected hash is provided from manifest)
			if expectedSHA256 != "" {
				emitDownloadProgress(DownloadProgress{Percentage: 100, Status: downloadProgressStatusVerifying})
				if verifyErr := verifySHA256File(path, expectedSHA256); verifyErr != nil {
					a.log(fmt.Sprintf("DownloadUpdate: SHA256 verification failed for %s: %v", candidateURL, verifyErr))
					err = verifyErr
				}
			}
			if err == nil {
				if expectedSHA256 != "" {
					a.log("DownloadUpdate: SHA256 verification passed")
				}
				// Authorize this exact file for the later silent launch.
				a.rememberVerifiedInstaller(path, expectedSHA256)
				emitDownloadProgress(DownloadProgress{Percentage: 100, Status: downloadProgressStatusCompleted})
				return path, nil
			}
		}
		// Do not leave a truncated or failed installer in Downloads after the
		// final candidate fails.
		_ = os.Remove(destPath)
		lastErr = err
		host := downloadSourceHost(candidateURL)
		if host == "" {
			host = "download source"
		}
		failures = append(failures, fmt.Sprintf("%s: %v", host, err))
		a.log(fmt.Sprintf("DownloadUpdate: Source failed, will try fallback if available: %v", err))
		if ctx.Err() == context.Canceled {
			break
		}
	}
	if ctx.Err() == context.Canceled {
		// A user cancel is not a failed mirror sweep. Emitting the terminal
		// error after the cancelled event would race the dialog's cleanup and
		// can re-display "download cancelled" as a failure.
		emitDownloadProgress(DownloadProgress{Status: downloadProgressStatusCancelled})
		return "", fmt.Errorf("download cancelled")
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("all download sources failed")
	} else if len(failures) > 1 {
		lastErr = fmt.Errorf("all download sources failed: %s", strings.Join(failures, "; "))
	}
	emitDownloadProgress(DownloadProgress{Status: downloadProgressStatusError, Error: lastErr.Error()})
	return "", lastErr
}

// downloadSourceHost deliberately exposes only the host. Download URLs can contain
// short-lived signed query parameters and should never be forwarded to the UI.
func downloadSourceHost(downloadURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(downloadURL))
	if err == nil && parsed.Host != "" {
		return parsed.Hostname()
	}
	return ""
}

func splitDownloadURLs(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == '\n' || r == '\r' || r == '|'
	})
	urls := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, field := range fields {
		url := strings.TrimSpace(field)
		if url == "" || seen[url] {
			continue
		}
		seen[url] = true
		urls = append(urls, url)
	}
	return urls
}

// verifySHA256File verifies the SHA256 hash of a file against an expected hex digest.
// Returns nil if expected is empty (no verification requested) or if the hash matches.
func verifySHA256File(path, expected string) error {
	expected = strings.TrimSpace(strings.ToLower(expected))
	if expected == "" {
		return nil
	}
	if len(expected) != 64 {
		return fmt.Errorf("invalid sha256 digest length %d: %q", len(expected), expected)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := fmt.Sprintf("%x", h.Sum(nil))
	if actual != expected {
		return fmt.Errorf("file integrity verification failed (expected %s..., got %s...)", expected[:8], actual[:8])
	}
	return nil
}

func (a *App) downloadUpdateFromURL(ctx context.Context, url string, fileName string, destPath string, emitDownloadProgress func(DownloadProgress)) (string, error) {
	if emitDownloadProgress == nil {
		emitDownloadProgress = func(DownloadProgress) {}
	}
	sourceTimeout := 30 * time.Minute
	if strings.Contains(url, "github.com/") || strings.Contains(url, "githubusercontent.com/") {
		sourceTimeout = 90 * time.Second
	}
	sourceCtx, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	// reqCtx lets the stall watchdog below abort a half-open connection
	// mid-body without confusing that abort with a user cancel or the
	// whole-source timeout.
	reqCtx, reqCancel := context.WithCancel(sourceCtx)
	defer reqCancel()
	req, err := http.NewRequestWithContext(reqCtx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "MaClaw-App")
	client := updateHTTPClient(12 * time.Second)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("installer not found (HTTP 404)")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed: %s", resp.Status)
	}
	contentType := resp.Header.Get("Content-Type")
	a.log(fmt.Sprintf("DownloadUpdate: Content-Type: %s", contentType))
	if !strings.Contains(strings.ToLower(contentType), "application/octet-stream") &&
		!strings.Contains(strings.ToLower(contentType), "application/x-msdownload") &&
		!strings.Contains(strings.ToLower(contentType), "application/x-dosexec") &&
		!strings.Contains(strings.ToLower(contentType), "application/vnd.apple.installer+xml") {
		a.log(fmt.Sprintf("Warning: Unexpected Content-Type: %s", contentType))
	}
	if resp.ContentLength >= 0 && resp.ContentLength < 5*1024*1024 {
		return "", fmt.Errorf("file too small (%d bytes), possibly an error page", resp.ContentLength)
	}
	expectedExt := ".exe"
	if goruntime.GOOS == "darwin" {
		expectedExt = ".pkg"
	}
	if !strings.HasSuffix(strings.ToLower(fileName), expectedExt) {
		return "", fmt.Errorf("invalid file extension: %s (expected %s)", fileName, expectedExt)
	}
	size := resp.ContentLength
	out, err := os.Create(destPath)
	if err != nil {
		return "", err
	}
	// Close before hashing below; the deferred close only covers the error
	// paths and ignores its (now redundant) error.
	defer func() { _ = out.Close() }()
	var downloaded int64
	buffer := make([]byte, 256*1024)
	lastReport := time.Now()
	// A half-open TCP connection can deliver zero bytes for the entire
	// source timeout. Abort when no byte has arrived for downloadStallTimeout
	// so the next mirror gets its turn instead of hanging the download.
	var lastReadNanos atomic.Int64
	lastReadNanos.Store(time.Now().UnixNano())
	stallDone := make(chan struct{})
	defer close(stallDone)
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stallDone:
				return
			case <-ticker.C:
				if time.Since(time.Unix(0, lastReadNanos.Load())) > downloadStallTimeout {
					reqCancel()
					return
				}
			}
		}
	}()
	for {
		n, err := resp.Body.Read(buffer)
		if n > 0 {
			lastReadNanos.Store(time.Now().UnixNano())
			if _, writeErr := out.Write(buffer[:n]); writeErr != nil {
				return "", writeErr
			}
			downloaded += int64(n)
			if time.Since(lastReport) > 100*time.Millisecond {
				percentage := 0.0
				if size > 0 {
					percentage = float64(downloaded) / float64(size) * 100
				}
				emitDownloadProgress(DownloadProgress{Percentage: percentage, Downloaded: downloaded, Total: size, Status: downloadProgressStatusDownloading})
				lastReport = time.Now()
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			if ctx.Err() == context.Canceled {
				// The outer multi-source wrapper owns the terminal cancelled
				// event; emitting here as well would double-publish it.
				return "", fmt.Errorf("download cancelled")
			}
			if sourceCtx.Err() == context.DeadlineExceeded {
				return "", fmt.Errorf("download source timed out: %s", url)
			}
			if reqCtx.Err() == context.Canceled {
				return "", fmt.Errorf("download stalled (no data for %s): %s", downloadStallTimeout, url)
			}
			return "", err
		}
	}
	// Flush and close before returning: the caller hashes this file, and a
	// close error on Windows can mean the final writes never reached disk.
	if err := out.Close(); err != nil {
		return "", fmt.Errorf("closing installer file: %w", err)
	}
	emitDownloadProgress(DownloadProgress{Percentage: 100, Downloaded: downloaded, Total: size, Status: downloadProgressStatusDownloading})
	return destPath, nil
}
func (a *App) CancelDownload(downloadID string) {
	a.downloadMutex.Lock()
	defer a.downloadMutex.Unlock()
	if canceler, ok := a.downloadCancelers[downloadRegistryKey(downloadID)]; ok {
		// Keep the entry: the cancelled download still holds the destination
		// open, and the next download of the same installer waits on done to
		// let it go. The download's own cleanup removes the entry on return.
		canceler.cancel()
	}
}
func (a *App) RecoverCC() error {
	a.emitRecoverLog("Starting recovery process...")
	home := a.GetUserHomeDir()

	// Remove ~/.claude.json file
	claudeJsonPath := filepath.Join(home, ".claude.json")
	a.emitRecoverLog(fmt.Sprintf("Checking file: %s", claudeJsonPath))
	if _, err := os.Stat(claudeJsonPath); !os.IsNotExist(err) {
		a.emitRecoverLog("Found .claude.json file. Removing...")
		if err := os.Remove(claudeJsonPath); err != nil && !os.IsNotExist(err) {
			a.emitRecoverLog(fmt.Sprintf("Failed to remove .claude.json file: %v", err))
			return fmt.Errorf("failed to remove .claude.json file: %w", err)
		}
		a.emitRecoverLog("Successfully removed .claude.json file.")
	} else {
		a.emitRecoverLog(".claude.json file not found, skipping.")
	}

	// Remove ~/.claude/settings.json file
	settingsPath := configfile.ClaudeSettingsPath()
	if a.testHomeDir != "" {
		settingsPath = filepath.Join(home, ".claude", "settings.json")
	}
	a.emitRecoverLog(fmt.Sprintf("Checking file: %s", settingsPath))
	if _, err := os.Stat(settingsPath); !os.IsNotExist(err) {
		a.emitRecoverLog("Found .claude/settings.json file. Removing...")
		if err := os.Remove(settingsPath); err != nil && !os.IsNotExist(err) {
			a.emitRecoverLog(fmt.Sprintf("Failed to remove .claude/settings.json file: %v", err))
			return fmt.Errorf("failed to remove .claude/settings.json file: %w", err)
		}
		a.emitRecoverLog("Successfully removed .claude/settings.json file.")
	} else {
		a.emitRecoverLog(".claude/settings.json file not found, skipping.")
	}

	// Remove ~/.claude/hooks/*.json files
	hooksDir := filepath.Join(home, ".claude", "hooks")
	a.emitRecoverLog(fmt.Sprintf("Checking hooks directory: %s", hooksDir))
	if entries, err := os.ReadDir(hooksDir); err == nil {
		foundHookConfig := false
		for _, entry := range entries {
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
				continue
			}
			foundHookConfig = true
			hookPath := filepath.Join(hooksDir, entry.Name())
			a.emitRecoverLog(fmt.Sprintf("Found hook config: %s. Removing...", hookPath))
			if err := os.Remove(hookPath); err != nil && !os.IsNotExist(err) {
				a.emitRecoverLog(fmt.Sprintf("Failed to remove hook config %s: %v", hookPath, err))
				return fmt.Errorf("failed to remove hook config %s: %w", hookPath, err)
			}
			a.emitRecoverLog(fmt.Sprintf("Successfully removed hook config: %s", hookPath))
		}
		if !foundHookConfig {
			a.emitRecoverLog("No .json hook config files found, skipping.")
		}
	} else if os.IsNotExist(err) {
		a.emitRecoverLog(".claude/hooks directory not found, skipping.")
	} else {
		a.emitRecoverLog(fmt.Sprintf("Failed to read hooks directory: %v", err))
		return fmt.Errorf("failed to read hooks directory: %w", err)
	}

	a.emitRecoverLog("Recovery process completed successfully.")
	return nil
}
func (a *App) emitRecoverLog(msg string) {
	a.emitEvent("recover-log", msg)
}
func (a *App) ShowMessage(title, message string) {
	a.emitEvent("show-message", map[string]string{
		"title":   title,
		"message": message,
	})
}

// ShowToast emits a lightweight toast notification to the frontend.
// typ can be "success", "error", "warning", or "info" (default).
func (a *App) ShowToast(message, typ string) {
	if typ == "" {
		typ = "info"
	}
	a.emitEvent("show-toast", map[string]interface{}{
		"message":  message,
		"type":     typ,
		"duration": 3500,
	})
}

// hasWailsEventsContext reports whether a.ctx is the real Wails lifecycle
// context that carries the frontend events bus. context.Background() and nil
// are NOT valid — calling runtime.EventsEmit with them log.Fatals and aborts
// the whole process (which used to fail go test ./gui/ with package-level FAIL
// and no --- FAIL: TestXxx after async AI assistant loops finished).
func (a *App) hasWailsEventsContext() bool {
	if a == nil || a.ctx == nil {
		return false
	}
	return a.ctx.Value("events") != nil
}

// emitEvent is the only safe way to push Wails events from App. It never
// calls runtime.EventsEmit unless the lifecycle context is present, so
// headless/test code cannot kill the process via log.Fatalf.
func (a *App) emitEvent(name string, data ...interface{}) {
	if a != nil && a.testEmit != nil {
		a.testEmit(name, data...)
	}
	if a != nil && name == "env-check-done" {
		a.frontendEnvCheckDone.Store(true)
		bootLog("emit env-check-done reactReady=%v", a.frontendReactReady.Load())
		go a.promotePastEnvCheckSplash("emit")
	}
	if !a.hasWailsEventsContext() {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[wails] emitEvent skipped name=%s err=%v", name, r)
		}
	}()
	runtime.EventsEmit(a.ctx, name, data...)
}
func (a *App) ClipboardGetText() (string, error) {
	// Try Wails runtime first
	if a.ctx != nil {
		text, err := runtime.ClipboardGetText(a.ctx)
		if err == nil && text != "" {
			return text, nil
		}
	}
	// Fallback for macOS: use pbpaste command
	cmd := exec.Command("pbpaste")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err == nil {
		return out.String(), nil
	}
	return "", nil
}

// splitVersionPreRelease splits a version string into its numeric part and
// pre-release suffix. e.g. "1.3.0-beta.1" → ("1.3.0", "beta.1"),
// "1.3.0" → ("1.3.0", "").
func splitVersionPreRelease(version string) (string, string) {
	// Find the first hyphen that separates the numeric part from pre-release.
	// Must come after at least one digit (to avoid splitting negative numbers, though
	// versions don't have those).
	idx := strings.IndexByte(version, '-')
	if idx <= 0 {
		return version, ""
	}
	return version[:idx], version[idx+1:]
}

// preReleaseWeight returns an ordering weight for pre-release labels.
// Lower weight = earlier in release order. No pre-release (stable) = highest.
func preReleaseWeight(preRelease string) int {
	if preRelease == "" {
		return 100 // stable is always "newer" than any pre-release of same version
	}
	lower := strings.ToLower(preRelease)
	if strings.HasPrefix(lower, "alpha") {
		return 10
	}
	if strings.HasPrefix(lower, "beta") {
		return 20
	}
	if strings.HasPrefix(lower, "rc") {
		return 30
	}
	return 15 // unknown pre-release type between alpha and beta
}

// preReleaseNumber extracts the numeric suffix from a pre-release label.
// e.g. "beta.2" → 2, "rc1" → 1, "beta" → 0
func preReleaseNumber(preRelease string) int {
	// Try common separators: "beta.2", "beta-2", "rc1"
	num := 0
	for i := len(preRelease) - 1; i >= 0; i-- {
		if preRelease[i] >= '0' && preRelease[i] <= '9' {
			continue
		}
		if i < len(preRelease)-1 {
			fmt.Sscanf(preRelease[i+1:], "%d", &num)
		}
		break
	}
	return num
}

// compareVersions returns 1 if v1 > v2, -1 if v1 < v2, 0 if equal.
// Supports semver pre-release suffixes: 1.3.0-beta.1 < 1.3.0-beta.2 < 1.3.0-rc.1 < 1.3.0 (stable).
func compareVersions(v1, v2 string) int {
	// Normalize: strip "v"/"V" prefix, lowercase, take first word
	clean := func(s string) string {
		s = strings.TrimPrefix(strings.TrimSpace(strings.ToLower(s)), "v")
		return strings.Split(s, " ")[0]
	}
	v1 = clean(v1)
	v2 = clean(v2)

	numeric1, pre1 := splitVersionPreRelease(v1)
	numeric2, pre2 := splitVersionPreRelease(v2)

	// Compare numeric parts first
	parts1 := strings.Split(numeric1, ".")
	parts2 := strings.Split(numeric2, ".")
	maxLen := len(parts1)
	if len(parts2) > maxLen {
		maxLen = len(parts2)
	}
	for i := 0; i < maxLen; i++ {
		val1 := 0
		if i < len(parts1) {
			fmt.Sscanf(parts1[i], "%d", &val1)
		}
		val2 := 0
		if i < len(parts2) {
			fmt.Sscanf(parts2[i], "%d", &val2)
		}
		if val1 > val2 {
			return 1
		}
		if val1 < val2 {
			return -1
		}
	}

	// Numeric parts are equal — compare pre-release suffixes.
	// Stable (no pre-release) > any pre-release of the same version.
	w1 := preReleaseWeight(pre1)
	w2 := preReleaseWeight(pre2)
	if w1 != w2 {
		if w1 > w2 {
			return 1
		}
		return -1
	}
	// Same pre-release type — compare numeric suffix (beta.1 vs beta.2)
	n1 := preReleaseNumber(pre1)
	n2 := preReleaseNumber(pre2)
	if n1 > n2 {
		return 1
	}
	if n1 < n2 {
		return -1
	}
	return 0
}
func (a *App) getInstalledClaudeVersion(claudePath string) (string, error) {
	return "", errExternalProgrammingToolsDisabled()
}
func (a *App) getLatestNpmVersion(npmPath string, packageName string) (string, error) {
	var cmd *exec.Cmd
	// Use npm view <package> version
	localCacheDir := a.GetLocalCacheDir()
	if err := os.MkdirAll(localCacheDir, 0755); err != nil {
		a.log(fmt.Sprintf("Warning: Failed to create local npm cache dir: %v", err))
	}
	args := []string{"view", packageName, "version", "--cache", localCacheDir}
	if normalizeAppLanguageKind(a.CurrentLanguage).IsChinese() {
		args = append(args, "--registry=https://registry.npmmirror.com")
	}
	cmd = createNpmInstallCmd(npmPath, args) // Using createNpmInstallCmd as it's a general npm command runner
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

type SystemInfo struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	OSVersion string `json:"os_version"`
}

func (a *App) GetSystemInfo() SystemInfo {
	return SystemInfo{
		OS:        goruntime.GOOS,
		Arch:      goruntime.GOARCH,
		OSVersion: a.getOSVersion(),
	}
}
func (a *App) getOSVersion() string {
	switch goruntime.GOOS {
	case "darwin":
		out, err := exec.Command("sw_vers", "-productVersion").Output()
		if err == nil {
			return strings.TrimSpace(string(out))
		}
	case "windows":
		// Use platform-specific function to hide window
		if ver := getWindowsVersionHidden(); ver != "" {
			return ver
		}
	case "linux":
		// Try /etc/os-release
		if data, err := os.ReadFile("/etc/os-release"); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "PRETTY_NAME=") {
					return strings.Trim(line[12:], "\"")
				}
			}
		}
	}
	return "Unknown"
}
func (a *App) PackLog(logContent string) (string, error) {
	// Create a temp file for the zip
	timestamp := time.Now().Format("20060102_150405")
	fileName := fmt.Sprintf("maclaw_log_%s.zip", timestamp)
	tempDir := a.GetTempDir()
	zipPath := filepath.Join(tempDir, fileName)
	// Create the zip file
	zipFile, err := os.Create(zipPath)
	if err != nil {
		return "", fmt.Errorf("failed to create zip file: %w", err)
	}
	defer zipFile.Close()
	// Initialize zip writer
	archive := zip.NewWriter(zipFile)
	defer archive.Close()
	// Create file inside zip
	f, err := archive.Create("install_log.txt")
	if err != nil {
		return "", fmt.Errorf("failed to create file in zip: %w", err)
	}
	// Write content
	_, err = f.Write([]byte(logContent))
	if err != nil {
		return "", fmt.Errorf("failed to write content to zip: %w", err)
	}
	return zipPath, nil
}

// SetBugReportEnabled starts or stops a bounded diagnostic collection session.
// Starting clears only logs and trajectories, then forces diagnostic settings.
// Stopping restores the values saved at the beginning of the session.
func (a *App) SetBugReportEnabled(enabled bool) (corelib.AppConfig, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.AppConfig{}, err
	}
	if cfg.BugReportEnabled == enabled {
		return cfg, nil
	}
	if enabled {
		a.clearBugReportDiagnostics()
		return a.PatchConfigFields(map[string]interface{}{
			"bug_report_enabled":             true,
			"bug_report_previous_trajectory": cfg.LLMTrajectoryLogging,
			"bug_report_previous_log_detail": cfg.LogDetailEnabled,
			"llm_trajectory_logging":         true,
			"log_detail_enabled":             true,
		})
	} else {
		return a.PatchConfigFields(map[string]interface{}{
			"bug_report_enabled":     false,
			"llm_trajectory_logging": cfg.BugReportPreviousTrajectory,
			"log_detail_enabled":     cfg.BugReportPreviousLogDetail,
		})
	}
}

// clearBugReportDiagnostics empties, but does not remove, the diagnostic
// directories. Keeping their roots prevents logger reinitialization races;
// files still held open by another process are truncated when removal fails.
func (a *App) clearBugReportDiagnostics() {
	// Drop our own handles first. On Windows an open handle makes RemoveAll
	// fail, and truncating that same path leaves the original handle's offset
	// past EOF, so later writes never show up in the file the operator reads.
	base := a.getMaclawBaseDir()
	// Runs after the sinks are reopened and logSinkMu is released: startup
	// head attach lines are gone with the cleared logs, so restate them.
	defer a.logHeadStatus("diagnostics-cleared")
	logSinkMu.Lock()
	defer logSinkMu.Unlock()
	closeLogSinksLocked()
	var notes []string
	defer func() {
		rebindDiagnosticLogSinksLocked(filepath.Join(base, "logs"))
		for _, note := range notes {
			log.Printf("%s", note)
		}
	}()

	a.clearDiagnosticDirsLocked(base, &notes)
}

func rebindDiagnosticLogSinksLocked(logDir string) {
	opened := openLogSinksLocked(logDir, false)
	programLogger.initAt(logDir)
	if opened {
		log.Printf("[bug-report] diagnostics cleared; log sinks reopened")
		return
	}
	log.Printf("[bug-report] diagnostics cleared; file log sinks unavailable")
}

const (
	diagnosticsArchiveDirName  = "diagnostics-archive"
	maxDiagnosticsArchiveBytes = 64 * 1024 * 1024 // 64 MiB cap for the prior-day archive
)

// archiveBugReportDiagnosticsForNewDay moves yesterday's logs and trajectories
// into diagnostics-archive/<prevDay>/ (keeping only the latest single prior
// day under a size cap) before reopening clean sinks for today.
// SetBugReportEnabled(true) continues to use clearBugReportDiagnostics.
func (a *App) archiveBugReportDiagnosticsForNewDay(prevDay string) {
	base := a.getMaclawBaseDir()
	defer a.logHeadStatus("diagnostics-cleared")
	logSinkMu.Lock()
	defer logSinkMu.Unlock()
	closeLogSinksLocked()
	var notes []string
	defer func() {
		rebindDiagnosticLogSinksLocked(filepath.Join(base, "logs"))
		for _, note := range notes {
			log.Printf("%s", note)
		}
	}()

	archiveRoot := filepath.Join(base, diagnosticsArchiveDirName)
	if isSymlinkPath(archiveRoot) {
		notes = append(notes, fmt.Sprintf("[bug-report] skipping symbolic-link archive root %s", archiveRoot))
		a.clearDiagnosticDirsLocked(base, &notes)
		return
	}
	label := strings.TrimSpace(prevDay)
	if label == "" {
		label = "previous"
	}
	// Rotate: keep only the most recent prior-day snapshot.
	if err := os.RemoveAll(archiveRoot); err != nil {
		notes = append(notes, fmt.Sprintf("[bug-report] cannot prune old archive root %s: %v", archiveRoot, err))
	}
	targetRoot := filepath.Join(archiveRoot, label)
	var archivedBytes int64
	for _, name := range []string{"logs", "trajectories"} {
		dir := filepath.Join(base, name)
		if isSymlinkPath(dir) {
			notes = append(notes, fmt.Sprintf("[bug-report] skipping symbolic-link diagnostic root %s", dir))
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			notes = append(notes, fmt.Sprintf("[bug-report] cannot create %s directory %s: %v", name, dir, err))
			continue
		}
		if isSymlinkPath(dir) {
			notes = append(notes, fmt.Sprintf("[bug-report] skipping symbolic-link diagnostic root %s", dir))
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			notes = append(notes, fmt.Sprintf("[bug-report] cannot read %s directory %s: %v", name, dir, err))
			continue
		}
		if len(entries) == 0 {
			continue
		}
		dstDir := filepath.Join(targetRoot, name)
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			notes = append(notes, fmt.Sprintf("[bug-report] cannot create archive dir %s: %v", dstDir, err))
			continue
		}
		for _, entry := range entries {
			srcPath := filepath.Join(dir, entry.Name())
			if isSymlinkPath(srcPath) {
				continue
			}
			dstPath := filepath.Join(dstDir, entry.Name())
			if archivedBytes < maxDiagnosticsArchiveBytes {
				if info, statErr := entry.Info(); statErr == nil && !entry.IsDir() {
					if archivedBytes+info.Size() <= maxDiagnosticsArchiveBytes {
						if err := os.Rename(srcPath, dstPath); err == nil {
							archivedBytes += info.Size()
							continue
						}
					}
				}
			}
			if err := os.RemoveAll(srcPath); err != nil {
				if !entry.IsDir() {
					if truncateErr := truncateBugReportDiagnosticFile(srcPath); truncateErr == nil {
						continue
					}
				}
				notes = append(notes, fmt.Sprintf("[bug-report] keeping inaccessible %s entry %s: %v", name, srcPath, err))
			}
		}
	}
}

func (a *App) clearDiagnosticDirsLocked(base string, notes *[]string) {
	for _, name := range []string{"logs", "trajectories"} {
		dir := filepath.Join(base, name)
		if isSymlinkPath(dir) {
			*notes = append(*notes, fmt.Sprintf("[bug-report] skipping symbolic-link diagnostic root %s", dir))
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			*notes = append(*notes, fmt.Sprintf("[bug-report] cannot create %s directory %s: %v", name, dir, err))
			continue
		}
		if isSymlinkPath(dir) {
			*notes = append(*notes, fmt.Sprintf("[bug-report] skipping symbolic-link diagnostic root %s", dir))
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			*notes = append(*notes, fmt.Sprintf("[bug-report] cannot read %s directory %s: %v", name, dir, err))
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if err := os.RemoveAll(path); err != nil {
				if !entry.IsDir() {
					if truncateErr := truncateBugReportDiagnosticFile(path); truncateErr == nil {
						continue
					}
				}
				*notes = append(*notes, fmt.Sprintf("[bug-report] keeping inaccessible %s entry %s: %v", name, path, err))
			}
		}
	}
}

// truncateBugReportDiagnosticFile clears a file without replacing its path.
// Used only for files this process does not own; our log sinks are closed
// before the directory walk so they can be removed and reopened cleanly.
func truncateBugReportDiagnosticFile(path string) error {
	if err := rejectSymlinkFile(path); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	return file.Close()
}

func (a *App) SelectBugReportScreenshots() []string {
	files, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   "Select AI assistant screenshots",
		Filters: []runtime.FileFilter{{DisplayName: "Images (*.png;*.jpg;*.jpeg;*.webp;*.bmp)", Pattern: "*.png;*.jpg;*.jpeg;*.webp;*.bmp"}},
	})
	if err != nil {
		return []string{}
	}
	if files == nil {
		return []string{}
	}
	return normalizeBugReportScreenshotPaths(files)
}

const maxBugReportScreenshots = 12

func normalizeBugReportScreenshotPaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	selected := make([]string, 0, min(len(paths), maxBugReportScreenshots))
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		cleanPath := filepath.Clean(path)
		key := cleanPath
		if goruntime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		selected = append(selected, cleanPath)
		if len(selected) == maxBugReportScreenshots {
			break
		}
	}
	return selected
}

// BugReportScreenshotPreviewDataURL creates a compact, browser-safe thumbnail
// for a user-selected diagnostic screenshot.  The frontend receives only image
// data, never a local file URL/path, and therefore cannot accidentally expose it.
func (a *App) BugReportScreenshotPreviewDataURL(path string) (string, error) {
	return a.bugReportScreenshotDataURL(path, 240)
}

// BugReportScreenshotMarkDataURL is the bitmap the About-page editor paints on.
// It uses the same file guards as the thumbnail and the header dialog's 4096
// long-edge cap. An unmarked upload still reads the original file bytes.
func (a *App) BugReportScreenshotMarkDataURL(path string) (string, error) {
	return a.bugReportScreenshotDataURL(path, guiBugReportPreviewMaxEdge)
}

func (a *App) bugReportScreenshotDataURL(path string, maxEdge int) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("screenshot path is required")
	}
	if maxEdge < 1 {
		maxEdge = 240
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() || info.Size() > 10*1024*1024 {
		return "", fmt.Errorf("screenshot must be an image file no larger than 10 MB")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	config, _, err := image.DecodeConfig(file)
	if err != nil {
		return "", fmt.Errorf("inspect screenshot: %w", err)
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 32_000_000 {
		return "", fmt.Errorf("screenshot dimensions are not supported")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	source, _, err := image.Decode(file)
	if err != nil {
		return "", fmt.Errorf("decode screenshot: %w", err)
	}
	bounds := source.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return "", fmt.Errorf("screenshot has invalid dimensions")
	}
	width, height := bounds.Dx(), bounds.Dy()
	if width > maxEdge || height > maxEdge {
		if width >= height {
			height = max(1, height*maxEdge/width)
			width = maxEdge
		} else {
			width = max(1, width*maxEdge/height)
			height = maxEdge
		}
	}
	thumbnail := image.NewRGBA(image.Rect(0, 0, width, height))
	// Catmull-Rom preserves text and UI edges materially better than nearest
	// neighbour while still producing a compact preview for the report dialog.
	draw.CatmullRom.Scale(thumbnail, thumbnail.Bounds(), source, bounds, draw.Over, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, thumbnail); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

// openAIAssistantAttachmentImage validates that path names a modest local image
// and returns it rewound to the start, along with the format name reported by
// the decoder. Callers own the returned file.
func openAIAssistantAttachmentImage(path string) (*os.File, string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, "", fmt.Errorf("attachment path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if info.IsDir() || info.Size() > 12*1024*1024 {
		return nil, "", fmt.Errorf("attachment must be an image file no larger than 12 MB")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	config, format, err := image.DecodeConfig(file)
	if err != nil {
		file.Close()
		return nil, "", fmt.Errorf("inspect attachment image: %w", err)
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 32_000_000 {
		file.Close()
		return nil, "", fmt.Errorf("attachment image dimensions are not supported")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, "", err
	}
	return file, format, nil
}

// AIAssistantAttachmentPreviewDataURL returns a bounded thumbnail for a local
// image the user has explicitly attached to the assistant.  It deliberately
// returns image data rather than a file URL, so the WebView never needs direct
// filesystem access to render a compact attachment preview.
func (a *App) AIAssistantAttachmentPreviewDataURL(path string) (string, error) {
	file, _, err := openAIAssistantAttachmentImage(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	source, _, err := image.Decode(file)
	if err != nil {
		return "", fmt.Errorf("decode attachment image: %w", err)
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	// 320 keeps the in-chat attachment preview (up to ~140px tall) crisp on
	// hi-DPI displays while the PNG stays a few KB over the bridge. Composer
	// chips reuse the same data URL and just downscale it further.
	const maxEdge = 320
	if width > maxEdge || height > maxEdge {
		if width >= height {
			height = max(1, height*maxEdge/width)
			width = maxEdge
		} else {
			width = max(1, width*maxEdge/height)
			height = maxEdge
		}
	}
	thumbnail := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(thumbnail, thumbnail.Bounds(), source, bounds, draw.Over, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, thumbnail); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

// Formats the WebView can render straight from a data URL, so the full-size
// preview keeps the original bytes instead of re-encoding them.
var aiAssistantInlineImageMIMEByFormat = map[string]string{
	"png":  "image/png",
	"jpeg": "image/jpeg",
	"gif":  "image/gif",
	"webp": "image/webp",
}

const (
	// Beyond this the original bytes are downscaled rather than pushed through
	// the bridge, which would cost roughly 4/3 of the file size as base64.
	aiAssistantFullPreviewInlineLimit = 6 * 1024 * 1024
	aiAssistantFullPreviewMaxEdge     = 1920
)

// AIAssistantAttachmentFullDataURL returns an attached image at full fidelity
// for the in-chat preview overlay. Like the thumbnail variant it hands back
// image data rather than a file URL, so the WebView never needs direct
// filesystem access.
func (a *App) AIAssistantAttachmentFullDataURL(path string) (string, error) {
	if _, ok := deckForSlideImage(path); ok {
		data, err := readStableSlideImage(path)
		if err != nil {
			return "", err
		}
		return fullDataURLFromImageBytes(data)
	}
	file, format, err := openAIAssistantAttachmentImage(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if mime, inlineable := aiAssistantInlineImageMIMEByFormat[format]; inlineable && info.Size() <= aiAssistantFullPreviewInlineLimit {
		raw, err := io.ReadAll(file)
		if err != nil {
			return "", err
		}
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw), nil
	}
	source, _, err := image.Decode(file)
	if err != nil {
		return "", fmt.Errorf("decode attachment image: %w", err)
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width > aiAssistantFullPreviewMaxEdge || height > aiAssistantFullPreviewMaxEdge {
		if width >= height {
			height = max(1, height*aiAssistantFullPreviewMaxEdge/width)
			width = aiAssistantFullPreviewMaxEdge
		} else {
			width = max(1, width*aiAssistantFullPreviewMaxEdge/height)
			height = aiAssistantFullPreviewMaxEdge
		}
	}
	bounded := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(bounded, bounded.Bounds(), source, bounds, draw.Over, nil)
	var out bytes.Buffer
	// Photographic sources stay JPEG so a downscaled 12 MB capture does not
	// come back as an even larger lossless payload; anything that may carry
	// alpha keeps PNG.
	mime := "image/png"
	if format == "jpeg" {
		mime = "image/jpeg"
		err = jpeg.Encode(&out, bounded, &jpeg.Options{Quality: 85})
	} else {
		err = png.Encode(&out, bounded)
	}
	if err != nil {
		return "", err
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

func fullDataURLFromImageBytes(data []byte) (string, error) {
	if len(data) > 12*1024*1024 {
		return "", fmt.Errorf("attachment must be an image file no larger than 12 MB")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("inspect attachment image: %w", err)
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 32_000_000 {
		return "", fmt.Errorf("attachment image dimensions are not supported")
	}
	if mime, inlineable := aiAssistantInlineImageMIMEByFormat[format]; inlineable && int64(len(data)) <= aiAssistantFullPreviewInlineLimit {
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("decode attachment image: %w", err)
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width > aiAssistantFullPreviewMaxEdge || height > aiAssistantFullPreviewMaxEdge {
		if width >= height {
			height = max(1, height*aiAssistantFullPreviewMaxEdge/width)
			width = aiAssistantFullPreviewMaxEdge
		} else {
			width = max(1, width*aiAssistantFullPreviewMaxEdge/height)
			height = aiAssistantFullPreviewMaxEdge
		}
	}
	bounded := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(bounded, bounded.Bounds(), source, bounds, draw.Over, nil)
	var out bytes.Buffer
	mime := "image/png"
	if format == "jpeg" {
		mime = "image/jpeg"
		err = jpeg.Encode(&out, bounded, &jpeg.Options{Quality: 85})
	} else {
		err = png.Encode(&out, bounded)
	}
	if err != nil {
		return "", err
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

// SubmitBugReport makes a diagnostics archive and posts it to HubCenter.
// The SkillMarket session is derived from the current Hub principal. The local
// archive is retained for a retry if the request fails.
func (a *App) SubmitBugReport(osVersion, description string, screenshots []string) (map[string]interface{}, error) {
	return a.submitBugReport(osVersion, description, screenshots, nil, true, "bug")
}

func (a *App) submitBugReport(osVersion, description string, screenshots []string, roots []bugReportRootFile, includeDiagnostics bool, kind string) (map[string]interface{}, error) {
	a.bugReportUploadMu.Lock()
	defer a.bugReportUploadMu.Unlock()
	osVersion, description = strings.TrimSpace(osVersion), strings.TrimSpace(description)
	if osVersion == "" || description == "" {
		return nil, fmt.Errorf("operating system and problem description are required")
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil, err
	}
	if !bugReportCanReachHubCenter(cfg) {
		return nil, errHubCenterSignInRequired
	}
	zipPath := filepath.Join(a.GetTempDir(), fmt.Sprintf("maclaw-diagnostics-%d.zip", time.Now().UnixNano()))
	includedFiles, err := a.createBugReportArchive(zipPath, roots, includeDiagnostics)
	if err != nil {
		return nil, err
	}
	zipInfo, err := os.Stat(zipPath)
	if err != nil {
		_ = os.Remove(zipPath)
		return nil, err
	}
	if zipInfo.Size() > bugReportArchiveLimitBytes {
		if !includeDiagnostics {
			_ = os.Remove(zipPath)
			return nil, fmt.Errorf("diagnostics archive exceeds the 100 MB upload limit")
		}
		// The archive overflowed after compression. Rebuild it with early
		// logs and trajectories dropped at the same cutoff time so the
		// remaining data covers one recent window.
		includedFiles, err = a.rebuildTrimmedBugReportArchive(zipPath, roots, screenshots)
		if err != nil {
			_ = os.Remove(zipPath)
			return nil, err
		}
	}
	a.setPendingBugReportUpload(zipPath, includedFiles)
	return a.uploadBugReportArchive(zipPath, includedFiles, osVersion, description, screenshots, kind)
}

// RetryBugReportUpload retries the latest failed submission without recreating
// the archive. This avoids losing the exact diagnostics captured when the
// problem occurred.
func (a *App) RetryBugReportUpload(osVersion, description string, screenshots []string) (map[string]interface{}, error) {
	a.bugReportUploadMu.Lock()
	defer a.bugReportUploadMu.Unlock()
	pending := a.getPendingBugReportUpload()
	if pending == nil || strings.TrimSpace(pending.zipPath) == "" {
		return nil, fmt.Errorf("no failed diagnostic upload is available to retry")
	}
	if _, err := os.Stat(pending.zipPath); err != nil {
		a.clearPendingBugReportUpload(pending.zipPath)
		return nil, fmt.Errorf("saved diagnostics archive is no longer available: %w", err)
	}
	return a.uploadBugReportArchive(pending.zipPath, pending.includedFiles, osVersion, description, screenshots, "bug")
}

// HasPendingBugReportUpload reports whether this running desktop client still
// has diagnostics retained from a failed submission.
func (a *App) HasPendingBugReportUpload() bool {
	return a.getPendingBugReportUpload() != nil
}

func (a *App) pendingBugReportUploadPath() string {
	return filepath.Join(a.GetTempDir(), "pending-bug-report-upload.json")
}

func (a *App) isPendingBugReportArchivePath(path string) bool {
	cleanPath := filepath.Clean(path)
	rel, err := filepath.Rel(filepath.Clean(a.GetTempDir()), cleanPath)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	return strings.EqualFold(filepath.Ext(cleanPath), ".zip") && strings.HasPrefix(filepath.Base(cleanPath), "maclaw-diagnostics-")
}

func (a *App) getPendingBugReportUpload() *pendingBugReportUpload {
	a.pendingBugReportUploadMu.Lock()
	defer a.pendingBugReportUploadMu.Unlock()
	pending := a.pendingBugReportUpload
	if pending == nil {
		data, err := os.ReadFile(a.pendingBugReportUploadPath())
		if err == nil {
			var saved pendingBugReportUploadMetadata
			if json.Unmarshal(data, &saved) == nil && a.isPendingBugReportArchivePath(saved.ZipPath) {
				pending = &pendingBugReportUpload{zipPath: saved.ZipPath, includedFiles: saved.IncludedFiles}
				a.pendingBugReportUpload = pending
			}
		}
	}
	if pending == nil || strings.TrimSpace(pending.zipPath) == "" {
		return nil
	}
	info, err := os.Lstat(pending.zipPath)
	if !a.isPendingBugReportArchivePath(pending.zipPath) || err != nil || !info.Mode().IsRegular() {
		a.pendingBugReportUpload = nil
		_ = os.Remove(a.pendingBugReportUploadPath())
		return nil
	}
	return pending
}

func (a *App) setPendingBugReportUpload(zipPath string, includedFiles int) {
	a.pendingBugReportUploadMu.Lock()
	defer a.pendingBugReportUploadMu.Unlock()
	if !a.isPendingBugReportArchivePath(zipPath) {
		return
	}
	previous := a.pendingBugReportUpload
	a.pendingBugReportUpload = &pendingBugReportUpload{zipPath: zipPath, includedFiles: includedFiles}
	metadata, err := json.Marshal(pendingBugReportUploadMetadata{ZipPath: zipPath, IncludedFiles: includedFiles})
	if err == nil {
		metadataPath := a.pendingBugReportUploadPath()
		temporaryPath := metadataPath + ".tmp"
		if os.WriteFile(temporaryPath, metadata, 0o600) == nil {
			// Windows cannot replace an existing file with Rename. Removing the
			// previous small metadata file keeps the persisted retry state current.
			_ = os.Remove(metadataPath)
			if err := os.Rename(temporaryPath, metadataPath); err != nil {
				_ = os.Remove(temporaryPath)
			}
		}
	}
	if previous != nil && previous.zipPath != zipPath {
		_ = os.Remove(previous.zipPath)
	}
}

func (a *App) clearPendingBugReportUpload(zipPath string) {
	a.pendingBugReportUploadMu.Lock()
	defer a.pendingBugReportUploadMu.Unlock()
	if a.pendingBugReportUpload != nil && a.pendingBugReportUpload.zipPath == zipPath {
		a.pendingBugReportUpload = nil
		_ = os.Remove(a.pendingBugReportUploadPath())
	}
}

func (a *App) uploadBugReportArchive(zipPath string, includedFiles int, osVersion, description string, screenshots []string, kind string) (map[string]interface{}, error) {
	osVersion, description = strings.TrimSpace(osVersion), strings.TrimSpace(description)
	if osVersion == "" || description == "" {
		return nil, fmt.Errorf("operating system and problem description are required")
	}
	session, candidates, principal, err := a.bugReportSessionAndCandidates(context.Background())
	if err != nil {
		return nil, err
	}
	file, err := os.Open(zipPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	convertedScreenshots := make([]string, 0)
	defer func() {
		for _, path := range convertedScreenshots {
			_ = os.Remove(path)
		}
	}()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("os_version", osVersion)
	// Keep this field name aligned with HubCenter's ProblemReport.GUIVersion
	// (multipart key: gui_version). remoteAppVersion also supplies a stable
	// fallback for local/dev builds where the linker has not set main.version.
	_ = mw.WriteField("gui_version", remoteAppVersion())
	_ = mw.WriteField("description", description)
	// HubCenter turns this into the stored 【报告类型】 line. The description
	// field stays the text the person wrote.
	_ = mw.WriteField("kind", bugReportKindToken(kind))
	part, err := mw.CreateFormFile("diagnostics", filepath.Base(zipPath))
	if err != nil {
		return nil, err
	}
	if _, err = io.Copy(part, file); err != nil {
		return nil, err
	}
	for _, path := range normalizeBugReportScreenshotPaths(screenshots) {
		info, statErr := os.Stat(path)
		ext := strings.ToLower(filepath.Ext(path))
		if statErr != nil || info.IsDir() || info.Size() > 10<<20 || (ext != ".png" && ext != ".jpg" && ext != ".jpeg" && ext != ".webp" && ext != ".bmp") {
			continue
		}
		if ext == ".bmp" {
			converted, convertErr := a.convertBugReportBMPToPNG(path)
			if convertErr != nil {
				return nil, fmt.Errorf("convert BMP screenshot %q: %w", filepath.Base(path), convertErr)
			}
			path, ext = converted, ".png"
			convertedScreenshots = append(convertedScreenshots, converted)
		}
		if err := validateBugReportScreenshot(path); err != nil {
			return nil, fmt.Errorf("invalid screenshot %q: %w", filepath.Base(path), err)
		}
		if err := copyBugReportScreenshotPart(mw, path); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	contentType := mw.FormDataContentType()
	payload := body.Bytes()
	status, data, err := a.doBugReportHubCenterRequestWithCandidates(session, candidates, principal, func(s skillMarketSession) (int, []byte, error) {
		return postHubCenterBugReport(s, contentType, payload)
	})
	if err != nil {
		return nil, err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HubCenter rejected report: %s", strings.TrimSpace(string(data)))
	}
	var result map[string]interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	reportID, hasReportID := result["id"].(string)
	if !hasReportID || strings.TrimSpace(reportID) == "" {
		// A 2xx response without a report identifier cannot be treated as a
		// completed submission: preserve the local archive for retry instead of
		// discarding diagnostics after a malformed proxy/server response.
		return nil, fmt.Errorf("HubCenter returned a successful response without a report identifier")
	}
	// Close before removing: Windows does not permit deletion of an archive that
	// this process still has open. The deferred Close remains harmless on the
	// error paths above.
	if err := file.Close(); err != nil {
		log.Printf("[bug-report] close uploaded diagnostics archive %s: %v", zipPath, err)
	}
	// A successful upload no longer needs a local copy. Failed requests return
	// before this point, intentionally preserving it for direct retry.
	if err := os.Remove(zipPath); err != nil {
		log.Printf("[bug-report] remove uploaded diagnostics archive %s: %v", zipPath, err)
	}
	a.clearPendingBugReportUpload(zipPath)
	// The HubCenter has accepted the archive. Clear exactly the local data that
	// was collected for this report so it is not silently included next time.
	// Cleanup is best-effort: a post-upload Windows file lock must not turn a
	// successful, already-persisted report into an apparent failed submission.
	a.clearBugReportDiagnostics()
	result["diagnostic_file_count"] = includedFiles
	return result, nil
}

// ListMyBugReports returns only reports owned by the signed-in HubCenter user.
func (a *App) ListMyBugReports() (map[string]interface{}, error) {
	session, candidates, principal, err := a.bugReportSessionAndCandidates(context.Background())
	if err != nil {
		if errors.Is(err, errHubCenterSignInRequired) {
			return nil, fmt.Errorf("please sign in to HubCenter to view your reports")
		}
		return nil, err
	}
	status, data, err := a.doBugReportHubCenterRequestWithCandidates(session, candidates, principal, getHubCenterBugReports)
	if err != nil {
		if errors.Is(err, errHubCenterSignInRequired) {
			return nil, fmt.Errorf("please sign in to HubCenter to view your reports")
		}
		return nil, err
	}
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("HubCenter rejected report lookup: %s", strings.TrimSpace(string(data)))
	}
	var result map[string]interface{}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	filterArchivedBugReports(result)
	return result, nil
}

// filterArchivedBugReports removes archived entries from a ListMyBugReports
// payload so archived reports never appear in MaClaw GUI's submitted list,
// even when connected to an older HubCenter node.
func filterArchivedBugReports(payload map[string]interface{}) {
	if payload == nil {
		return
	}
	for _, key := range []string{"items", "reports"} {
		raw, ok := payload[key].([]interface{})
		if !ok {
			continue
		}
		filtered := make([]interface{}, 0, len(raw))
		removed := 0
		for _, entry := range raw {
			if m, ok := entry.(map[string]interface{}); ok {
				if status, ok := m["status"].(string); ok && strings.EqualFold(strings.TrimSpace(status), "archived") {
					removed++
					continue
				}
			}
			filtered = append(filtered, entry)
		}
		payload[key] = filtered
		if key == "items" && removed > 0 {
			if total, ok := payload["total"].(float64); ok {
				next := int(total) - removed
				if next < len(filtered) {
					next = len(filtered)
				}
				payload["total"] = float64(next)
			}
		}
	}
}

func (a *App) hubCenterSessionForReport(force bool) (skillMarketSession, error) {
	ctx, cancel := newSkillMarketDeriveContext()
	defer cancel()
	return a.ensureSkillMarketSession(ctx, force, skillMarketPrincipal{})
}

func postHubCenterBugReport(session skillMarketSession, contentType string, body []byte) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(session.Base, "/")+"/api/v1/problem-reports", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+session.Token)
	req.Header.Set("Content-Type", contentType)
	resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, data, err
	}
	return resp.StatusCode, data, nil
}

func getHubCenterBugReports(session skillMarketSession) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(session.Base, "/")+"/api/v1/problem-reports/mine", nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+session.Token)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, data, err
	}
	return resp.StatusCode, data, nil
}

func (a *App) convertBugReportBMPToPNG(source string) (string, error) {
	in, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer in.Close()
	img, _, err := image.Decode(in)
	if err != nil {
		return "", err
	}
	outPath := filepath.Join(a.GetTempDir(), fmt.Sprintf("bug-report-screenshot-%d.png", time.Now().UnixNano()))
	out, err := os.Create(outPath)
	if err != nil {
		return "", err
	}
	err = png.Encode(out, img)
	closeErr := out.Close()
	if err != nil {
		return "", err
	}
	return outPath, closeErr
}

func validateBugReportScreenshot(path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	config, format, err := image.DecodeConfig(in)
	if err != nil {
		return err
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 50_000_000 {
		return fmt.Errorf("image dimensions exceed the limit")
	}
	if format != "png" && format != "jpeg" && format != "webp" && format != "bmp" {
		return fmt.Errorf("unsupported image format")
	}
	return nil
}

func copyBugReportScreenshotPart(mw *multipart.Writer, path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	part, err := mw.CreateFormFile("screenshots", filepath.Base(path))
	if err != nil {
		return err
	}
	_, err = io.Copy(part, in)
	return err
}

// normalizeOpenPath expands portable ~/… home paths and rejects empty results.
// Windows does not interpret "~", so open/stat must always expand first.
// Prefer normalizeOpenPathForApp when an *App is available so testHomeDir applies.
func normalizeOpenPath(path string) (string, error) {
	return normalizeOpenPathHome(path, "")
}

func normalizeOpenPathHome(path, home string) (string, error) {
	if strings.TrimSpace(home) != "" {
		path = filepath.Clean(corelib.ExpandHomePathWithHome(path, home))
	} else {
		path = filepath.Clean(corelib.ExpandHomePath(path))
	}
	if path == "" || path == "." {
		return "", fmt.Errorf("empty path")
	}
	return path, nil
}

func (a *App) normalizeOpenPathForApp(path string) (string, error) {
	home := ""
	if a != nil {
		home = a.GetUserHomeDir()
	}
	return normalizeOpenPathHome(path, home)
}

// startShownItemCommand launches the file manager. Tests replace it so a
// reveal check does not open Explorer.
var startShownItemCommand = func(cmd *exec.Cmd) error { return cmd.Start() }

// explorerSelectCommandLine is the Windows command line that selects path.
// Explorer reads /select,path as one switch. Separate arguments put a space
// after the comma, and a path that contains a space is then not selected.
// Quotes wrap the path only.
func explorerSelectCommandLine(explorer, path string) string {
	explorer = strings.ReplaceAll(explorer, `"`, "")
	path = strings.ReplaceAll(path, `"`, "")
	return `"` + explorer + `" /select,"` + path + `"`
}

// startSystemOpenForTest replaces the real OS default-handler launch in tests.
// ShellExecuteW can block for minutes when the registered handler for a file
// type answers DDE slowly or not at all, which stalls the whole test binary.
var startSystemOpenForTest func(path string) error

// startSystemOpen opens path with the OS default handler (non-blocking).
func startSystemOpen(path string) error {
	if startSystemOpenForTest != nil {
		return startSystemOpenForTest(path)
	}
	if goruntime.GOOS == "windows" {
		winPath := filepath.FromSlash(path)
		if err := startSystemOpenWindows(winPath); err == nil {
			return nil
		} else {
			log.Printf("[app-open-file] ShellExecuteW failed path=%q err=%v; falling back to rundll32", winPath, err)
			path = winPath
		}
	}
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "windows":
		cmd = exec.Command(windowsSystemExecutable("rundll32.exe"), "url.dll,FileProtocolHandler", path)
		hideCommandWindow(cmd)
	case "darwin":
		cmd = exec.Command("open", path)
	case "linux":
		cmd = exec.Command("xdg-open", path)
	default:
		return fmt.Errorf("unsupported platform")
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func (a *App) ShowItemInFolder(path string) error {
	path, err := a.normalizeOpenPathForApp(path)
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-R", path)
	case "windows":
		path = filepath.FromSlash(path)
		exe := windowsSystemExecutable("explorer.exe")
		cmd = exec.Command(exe)
		applyExplorerSelect(cmd, exe, path)
		hideCommandWindow(cmd)
	case "linux":
		cmd = exec.Command("xdg-open", filepath.Dir(path))
	default:
		return fmt.Errorf("unsupported platform")
	}
	// Use Start instead of Run to avoid waiting for the process and ignoring exit codes (like 1 on Windows)
	return startShownItemCommand(cmd)
}

func (a *App) OpenFileOrShowInFolder(path string) error {
	return a.openShownFile(path, "")
}

// OpenBotFile opens a path from one bot's chat. A path on that bot's
// computer opens the copy this app saved for the same bot.
func (a *App) OpenBotFile(botID, path string) error {
	return a.openShownFile(path, botID)
}

func (a *App) openShownFile(path, botID string) error {
	path, err := a.normalizeOpenPathForApp(path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		// Only a path on the bot's computer may open a file this app saved.
		// A missing local path stays missing.
		if cloudDesktopOpenPath(path) {
			if local := deliveredFileForOpen(botID, path); local != "" {
				path = local
			}
		}
		if _, statErr := os.Stat(path); statErr != nil {
			log.Printf("[app-open-file] path unavailable path=%q err=%v", path, err)
			return err
		}
	}
	if err := startSystemOpen(path); err != nil {
		log.Printf("[app-open-file] system open failed path=%q err=%v; falling back to reveal", path, err)
		return a.ShowItemInFolder(path)
	}
	return nil
}

func windowsSystemExecutable(name string) string {
	if goruntime.GOOS != "windows" {
		return name
	}
	root := strings.TrimSpace(os.Getenv("SystemRoot"))
	if root == "" {
		root = strings.TrimSpace(os.Getenv("windir"))
	}
	if root == "" {
		root = `C:\Windows`
	}
	candidates := []string{
		filepath.Join(root, "System32", name),
		filepath.Join(root, name),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return name
}

func (a *App) OpenSkillRunArtifact(runID string, artifactID string) error {
	return a.openSkillRunArtifactByID("", runID, artifactID, false)
}

// OpenProjectDirectory opens a directory in the system file explorer.
// This is a Wails binding method called from the ProjectDirBar component.
func (a *App) OpenProjectDirectory(path string) error {
	path, err := a.normalizeOpenPathForApp(path)
	if err != nil {
		return err
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		if err != nil {
			return err
		}
		return fmt.Errorf("not a directory: %s", path)
	}
	if err := startSystemOpen(path); err != nil {
		log.Printf("[OpenProjectDirectory] system open failed path=%q err=%v", path, err)
		return err
	}
	return nil
}

func (a *App) RevealSkillRunArtifact(runID string, artifactID string) error {
	return a.openSkillRunArtifactByID("", runID, artifactID, true)
}

func (a *App) OpenSkillRunArtifactForOwner(ownerID string, runID string, artifactID string) error {
	return a.openSkillRunArtifactByID(ownerID, runID, artifactID, false)
}

func (a *App) RevealSkillRunArtifactForOwner(ownerID string, runID string, artifactID string) error {
	return a.openSkillRunArtifactByID(ownerID, runID, artifactID, true)
}

func (a *App) openSkillRunArtifactByID(ownerID string, runID string, artifactID string, reveal bool) error {
	if a == nil {
		return fmt.Errorf("app is nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	runID = strings.TrimSpace(runID)
	artifactID = strings.TrimSpace(artifactID)
	path, err := a.lookupSkillArtifactPathForOwner(ownerID, runID, artifactID)
	if err != nil {
		if entry, downloadErr := a.DownloadSkillRunArtifactForOwner(ownerID, runID, artifactID); downloadErr == nil && entry != nil && entry.Available {
			path, err = a.lookupSkillArtifactPathForOwner(ownerID, runID, artifactID)
		}
	}
	if err != nil {
		if a.skillRunner == nil {
			return err
		}
		status, statusErr := a.skillRunner.GetRunStatus(runID)
		if statusErr != nil {
			return statusErr
		}
		path, err = resolveSkillRunArtifactPath(status, artifactID)
		if err != nil {
			return err
		}
		if ownerID != "" && strings.TrimSpace(status.OwnerID) != "" && ownerID != strings.TrimSpace(status.OwnerID) {
			return fmt.Errorf("artifact owner mismatch")
		}
		a.registerSkillRunArtifacts(status)
	}
	if reveal {
		return a.ShowItemInFolder(path)
	}
	return a.OpenFileOrShowInFolder(path)
}

func (a *App) GetSkillsDir(toolName string) string {
	baseDir := filepath.Join(a.GetDataDir(), "skills")
	storageDir := filepath.Join(baseDir, "storage")

	// Migration: If storage doesn't exist but claude does, rename claude to storage
	// This ensures existing skills are preserved and shared
	if _, err := os.Stat(storageDir); os.IsNotExist(err) {
		oldDir := filepath.Join(baseDir, "claude")
		if _, err := os.Stat(oldDir); err == nil {
			os.Rename(oldDir, storageDir)
		}
	}

	return storageDir
}
func (a *App) selectFile(title string, filters []runtime.FileFilter) string {
	selection, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title:   title,
		Filters: filters,
	})
	if err != nil {
		return ""
	}
	return selection
}

func (a *App) SelectSkillFile() string {
	return a.selectFile("Select Skill Zip File (.zip, usually with skill.md)", []runtime.FileFilter{{DisplayName: "Skill Zip Files (*.zip)", Pattern: "*.zip"}})
}

// SelectGoPluginZip picks a person-provided plugin source zip. Catalog downloads do not use it.
func (a *App) SelectGoPluginZip() string {
	return a.selectFile("选择插件源码 zip", []runtime.FileFilter{{DisplayName: "Zip (*.zip)", Pattern: "*.zip"}})
}

func (a *App) SelectAIAssistantFile() string {
	return a.selectFile("Select File for AI Assistant", nil)
}

// SelectAIAssistantFiles opens a native multi-file selection dialog and returns the selected file paths.
// Returns empty slice if user cancels or an error occurs.
func (a *App) SelectAIAssistantFiles() []string {
	selections, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Select Files for AI Assistant",
	})
	if err != nil {
		return []string{} // Return empty slice instead of nil for consistency
	}
	return selections
}

// getInstalledSkillDirs returns a list of installed skill directory names for both user and project locations
func (a *App) getInstalledSkillDirs(toolName string, location string, projectPath string) []string {
	var installedDirs []string
	configDirName := getToolConfigDirName(toolName)
	locationKind := normalizeSkillInstallLocationKind(location)

	var skillsDir string
	if locationKind.IsUser() {
		home, err := os.UserHomeDir()
		if err != nil {
			return installedDirs
		}
		skillsDir = filepath.Join(home, configDirName, "skills")
	} else if locationKind.IsProject() {
		if projectPath == "" {
			return installedDirs
		}
		skillsDir = filepath.Join(projectPath, configDirName, "skills")
	} else {
		return installedDirs
	}

	// Check if skills directory exists
	if _, err := os.Stat(skillsDir); os.IsNotExist(err) {
		return installedDirs
	}

	// Read all entries in the skills directory
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		return installedDirs
	}

	// Collect directory names
	for _, entry := range entries {
		if entry.IsDir() {
			installedDirs = append(installedDirs, entry.Name())
		}
	}

	return installedDirs
}

func (a *App) ListSkills(toolName string) []corelib.Skill {
	skillsDir := a.GetSkillsDir(toolName)
	metadataPath := filepath.Join(skillsDir, "metadata.json")

	var defaultSkills []corelib.Skill
	// Add default skills for all tools
	defaultSkills = append(defaultSkills, corelib.Skill{
		Name:        "Claude Official Documentation Skill Package",
		Description: "Claude Official Documentation Skill Package",
		Type:        "address",
		Value:       "document-skills@anthropic-agent-skills",
	})
	defaultSkills = append(defaultSkills, corelib.Skill{
		Name:        "Superpowers Marketplace",
		Description: "Superpowers marketplace skill source",
		Type:        "address",
		Value:       "superpowers@superpowers-marketplace",
	})

	if _, err := os.Stat(metadataPath); os.IsNotExist(err) {
		return defaultSkills
	}
	data, err := os.ReadFile(metadataPath)
	if err != nil {
		return defaultSkills
	}
	var skills []corelib.Skill
	json.Unmarshal(data, &skills)

	// Filter out duplicates of default skills if they exist in JSON
	// AND filter out 'address' type skills for Codex
	requiresZipSkills := normalizeRemoteToolNameKind(toolName).RequiresZipSkills()

	filteredSkills := defaultSkills
	for _, s := range skills {
		if requiresZipSkills && normalizeSkillTypeKind(s.Type).IsAddress() {
			continue
		}

		isDefault := false
		for _, ds := range defaultSkills {
			if s.Name == ds.Name {
				isDefault = true
				break
			}
		}
		if !isDefault {
			filteredSkills = append(filteredSkills, s)
		}
	}
	return filteredSkills
}

// ListSkillsWithInstallStatus returns skills list with installed status marked
func (a *App) ListSkillsWithInstallStatus(toolName string, location string, projectPath string) []corelib.Skill {
	// Get all available skills
	allSkills := a.ListSkills(toolName)

	// Get installed skill directories
	installedDirs := a.getInstalledSkillDirs(toolName, location, projectPath)
	installedMap := make(map[string]bool)
	for _, dir := range installedDirs {
		installedMap[dir] = true
	}

	// Also check enabledPlugins in ~/.claude/settings.json for address-type skills
	enabledPlugins := make(map[string]bool)
	home, _ := os.UserHomeDir()
	settingsFile := filepath.Join(home, ".claude", "settings.json")
	if data, err := os.ReadFile(settingsFile); err == nil {
		var settings map[string]interface{}
		if err := json.Unmarshal(data, &settings); err == nil {
			if plugins, ok := settings["enabledPlugins"].(map[string]interface{}); ok {
				for k, v := range plugins {
					if enabled, ok := v.(bool); ok && enabled {
						enabledPlugins[k] = true
					}
				}
			}
		}
	}

	// Mark skills as installed based on their type
	for i := range allSkills {
		skill := &allSkills[i]

		switch normalizeSkillTypeKind(skill.Type) {
		case skillTypeZip:
			// For zip skills, extract the skill directory name from the zip filename
			// The zip file should extract to a directory with the same base name
			zipName := filepath.Base(skill.Value)
			// Remove .zip extension
			dirName := strings.TrimSuffix(zipName, ".zip")
			dirName = strings.TrimSuffix(dirName, ".rar")

			// Check if this directory exists in installed dirs
			skill.Installed = installedMap[dirName]
		case skillTypeAddress:
			// For address skills, check enabledPlugins in settings.json
			skill.Installed = enabledPlugins[skill.Value]
			// Fallback: also check skill directories
			if !skill.Installed {
				parts := strings.Split(skill.Value, "@")
				if len(parts) > 0 {
					dirName := parts[0]
					skill.Installed = installedMap[dirName]
				}
			}
		}
	}

	return allSkills
}

func (a *App) validateSkillZip(path string) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("invalid zip file: %v", err)
	}
	defer r.Close()
	if err := validateSkillZipResourceLimits(r.File); err != nil {
		return err
	}

	type zipSkillLayout struct {
		hasMarkdown   bool
		hasLegacyMD   bool
		hasLegacyMeta bool
	}

	layouts := make(map[string]*zipSkillLayout)
	rootFileCount := 0
	validRootMarkdown := false
	rootHasLegacyMD := false
	rootHasLegacyMeta := false
	for _, f := range r.File {
		if f.FileInfo().Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("zip contains unsupported symlink entry: %s", f.Name)
		}
		name, err := archiveutil.CanonicalEntry(f.Name, skillZipArchiveLimits())
		if err != nil {
			return fmt.Errorf("illegal file path: %s", f.Name)
		}
		parts := strings.Split(name, "/")
		if len(parts) > 0 && (strings.HasPrefix(parts[0], "__MACOSX") || strings.HasPrefix(parts[0], ".")) {
			continue
		}
		if len(parts) == 1 {
			if f.FileInfo().IsDir() {
				continue
			}
			rootFileCount++
			if isSkillMarkdownDocFileName(parts[0]) {
				validRootMarkdown = true
				if parts[0] == "SKILL.md" {
					rootHasLegacyMD = true
				}
			} else if parts[0] == "_meta.json" {
				rootHasLegacyMeta = true
			}
			continue
		}
		dir := parts[0]
		layout := layouts[dir]
		if layout == nil {
			layout = &zipSkillLayout{}
			layouts[dir] = layout
		}
		if len(parts) == 2 {
			if isSkillMarkdownDocFileName(parts[1]) {
				layout.hasMarkdown = true
				if parts[1] == "SKILL.md" {
					layout.hasLegacyMD = true
				}
			} else if parts[1] == "_meta.json" {
				layout.hasLegacyMeta = true
			}
		}
	}
	if validRootMarkdown && !rootHasLegacyMeta {
		return nil
	}
	if rootHasLegacyMD || rootHasLegacyMeta {
		return fmt.Errorf("legacy SKILL.md/_meta.json skill packages must be migrated to skill.yaml or skill.md")
	}
	if len(layouts) == 0 {
		if rootFileCount > 0 {
			return fmt.Errorf("skill package root must contain skill.md/SKILL.md or README.md in a common case variant")
		}
		return fmt.Errorf("skill package is empty or contains no valid directories")
	}
	for dir, layout := range layouts {
		if layout.hasLegacyMeta {
			return fmt.Errorf("directory '%s' uses legacy skill format (SKILL.md/_meta.json); please migrate to skill.yaml or skill.md", dir)
		}
		if !layout.hasMarkdown {
			return fmt.Errorf("directory '%s' is missing skill.md/SKILL.md or README.md in a common case variant", dir)
		}
	}
	return nil
}

const (
	maxSkillZipEntries            = 2048
	maxSkillZipFileBytes          = 64 << 20
	maxSkillZipTotalExpandedBytes = 256 << 20
)

func validateSkillZipResourceLimits(files []*zip.File) error {
	if len(files) > maxSkillZipEntries {
		return fmt.Errorf("zip contains too many entries: %d > %d", len(files), maxSkillZipEntries)
	}
	var total uint64
	for _, file := range files {
		if file == nil || file.FileInfo().IsDir() {
			continue
		}
		if _, err := archiveutil.CanonicalEntry(file.Name, skillZipArchiveLimits()); err != nil {
			return fmt.Errorf("illegal file path: %s", file.Name)
		}
		size := file.UncompressedSize64
		if size > maxSkillZipFileBytes {
			return fmt.Errorf("zip entry %q is too large after decompression: %d > %d bytes", file.Name, size, maxSkillZipFileBytes)
		}
		total += size
		if total > maxSkillZipTotalExpandedBytes {
			return fmt.Errorf("zip expands to too much data: %d > %d bytes", total, maxSkillZipTotalExpandedBytes)
		}
	}
	return nil
}

func skillZipArchiveLimits() archiveutil.Limits {
	return archiveutil.Limits{
		MaxFiles:      maxSkillZipEntries,
		MaxFileBytes:  maxSkillZipFileBytes,
		MaxTotalBytes: maxSkillZipTotalExpandedBytes,
	}
}

type skillZipInstallScanResult struct {
	HighestReport *skill.ScanReport
	ByName        map[string]*skill.ScanReport
	ByDirName     map[string]*skill.ScanReport
}

func (a *App) scanSkillZipBeforeInstall(path, displayName, description string) (*skill.ScanReport, error) {
	result, err := a.scanSkillZipBeforeInstallDetailed(path, displayName, description)
	if result == nil {
		return nil, err
	}
	return result.HighestReport, err
}

func (a *App) scanSkillZipBeforeInstallDetailed(path, displayName, description string) (*skillZipInstallScanResult, error) {
	tmpDir, err := os.MkdirTemp("", "maclaw-skill-scan-*")
	if err != nil {
		return nil, fmt.Errorf("create skill scan staging directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	if err := a.unzip(path, tmpDir); err != nil {
		return nil, fmt.Errorf("extract skill for security scan: %w", err)
	}

	scanner := skill.NewSecurityScanner(nil)
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	roots := candidateInstalledSkillDirs(tmpDir)
	if len(roots) == 0 {
		roots = []string{tmpDir}
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	a.emitSkillInstallProgress(name, "extract", "Extracted skill package for pre-install security scan.", nil)
	result := &skillZipInstallScanResult{
		ByName:    make(map[string]*skill.ScanReport),
		ByDirName: make(map[string]*skill.ScanReport),
	}
	skippedRiskScan := false
	for _, root := range roots {
		entry, err := loadImportedSkillEntry(root)
		if err != nil {
			entry = &corelib.NLSkillEntry{
				Name:        name,
				Description: description,
				SkillDir:    root,
				Source:      "zip",
				TrustLevel:  "community",
			}
		}
		dirName := filepath.Base(root)
		if strings.TrimSpace(entry.Name) == "" {
			entry.Name = name
		}
		if strings.TrimSpace(entry.Description) == "" {
			entry.Description = description
		}
		entry.SkillDir = root
		entry.Source = firstNonEmpty(entry.Source, "zip")
		entry.TrustLevel = firstNonEmpty(entry.TrustLevel, "community")
		if a.isRiskGuardrailOffMode() {
			skippedRiskScan = true
			if err := a.admitManualSkillInstall(ctx, entry, "manual zip", nil); err != nil {
				return result, err
			}
			continue
		}
		report := scanner.ScanInstallStaged(ctx, entry, root, func(status string) {
			if a != nil {
				a.log(status)
				a.emitSkillInstallProgress(entry.Name, "scanning", status, nil)
			}
		})
		result.HighestReport = higherSkillInstallScanReport(result.HighestReport, report)
		if report != nil {
			if key := strings.TrimSpace(entry.Name); key != "" {
				result.ByName[key] = report
			}
			if key := strings.TrimSpace(dirName); key != "" {
				result.ByDirName[key] = report
			}
		}
		if err := a.admitManualSkillInstall(ctx, entry, "manual zip", report); err != nil {
			return result, err
		}
	}
	if result.HighestReport == nil && !skippedRiskScan {
		entry := &corelib.NLSkillEntry{Name: name, Description: description, SkillDir: tmpDir, Source: "zip", TrustLevel: "community"}
		result.HighestReport = scanner.ScanInstallStaged(ctx, entry, tmpDir, func(status string) {
			if a != nil {
				a.log(status)
				a.emitSkillInstallProgress(name, "scanning", status, nil)
			}
		})
		if result.HighestReport != nil {
			result.ByName[name] = result.HighestReport
			result.ByDirName[filepath.Base(tmpDir)] = result.HighestReport
		}
		if err := a.admitManualSkillInstall(ctx, entry, "manual zip", result.HighestReport); err != nil {
			return result, err
		}
	}
	return result, nil
}

func higherSkillInstallScanReport(current, next *skill.ScanReport) *skill.ScanReport {
	if current == nil {
		return next
	}
	if next == nil {
		return current
	}
	if security.RiskLevelOrder[next.FinalLevel] > security.RiskLevelOrder[current.FinalLevel] {
		return next
	}
	return current
}

func getToolConfigDirName(tool string) string {
	return normalizeRemoteToolNameKind(tool).ConfigDirName()
}

// legacySkillCommitError preserves whether the legacy metadata transaction
// crossed its commit boundary. InstallSkill uses this to avoid deleting an
// already-published directory when only post-commit cleanup failed.
type legacySkillCommitError struct {
	err           error
	committed     bool
	cleanupStatus string
	requestID     string
}

// legacySkillNoChangeError marks an idempotent legacy request. Compatibility
// APIs translate it back to nil while the detailed result preserves skipped.
type legacySkillNoChangeError struct{}

func (e *legacySkillNoChangeError) Error() string { return "no changes required" }

// LegacySkillInstallResult is the structured outcome of the traditional GUI
// ZIP/plugin installer. It deliberately mirrors the shared committer result
// axes so callers cannot treat a nil error as proof that cleanup completed.
// The legacy adapter remains a migration boundary and is still not eligible
// for automatic installation.
type LegacySkillInstallResult struct {
	OK               bool   `json:"ok"`
	State            string `json:"state"`          // skipped | committed | rolled_back | audit_pending
	CleanupStatus    string `json:"cleanup_status"` // clear | pending | needs_review
	RequestID        string `json:"request_id,omitempty"`
	FailureReason    string `json:"failure_reason,omitempty"`
	RollbackComplete bool   `json:"rollback_complete"`
}

func legacySkillResultKey(operation, skillName string) string {
	return strings.ToLower(strings.TrimSpace(operation)) + "|" + strings.TrimSpace(skillName)
}

func (a *App) recordLegacySkillResult(operation, skillName string, result LegacySkillInstallResult) {
	if a == nil {
		return
	}
	a.legacyInstallResultsMu.Lock()
	defer a.legacyInstallResultsMu.Unlock()
	if a.legacyInstallResults == nil {
		a.legacyInstallResults = make(map[string]LegacySkillInstallResult)
	}
	a.legacyInstallResults[legacySkillResultKey(operation, skillName)] = result
}

func (a *App) writeLegacySkillFile(path string, data []byte) error {
	if a != nil && a.legacySkillWriteFile != nil {
		return a.legacySkillWriteFile(path, data)
	}
	return atomicWriteFile(path, data)
}

func (a *App) clearLegacySkillCompensation(requestID, skillName, action string) error {
	if a != nil && a.legacySkillClearCompensation != nil {
		return a.legacySkillClearCompensation(requestID, skillName, action)
	}
	return skill.ClearEvolutionCompensation(requestID, skillName, action)
}

// InstallSkillDetailed returns the structured result for the legacy GUI
// installer. InstallSkill remains the compatibility error-only entry point
// used by existing Wails bindings; new callers should branch on State and
// CleanupStatus exactly as they do for SkillCommitter results.
func (a *App) InstallSkillDetailed(name, description, skillType, value, location, projectPath, toolName string) LegacySkillInstallResult {
	if a == nil {
		return LegacySkillInstallResult{State: "rolled_back", CleanupStatus: "clear", FailureReason: "app not initialized"}
	}
	a.legacyDetailedMu.Lock()
	defer a.legacyDetailedMu.Unlock()
	// Do not let a previous invocation for the same name leak into an early
	// validation failure that occurs before InstallSkill allocates a request ID.
	a.legacyInstallResultsMu.Lock()
	delete(a.legacyInstallResults, legacySkillResultKey("install", name))
	a.legacyInstallResultsMu.Unlock()
	err := a.InstallSkill(name, description, skillType, value, location, projectPath, toolName)
	a.legacyInstallResultsMu.Lock()
	result, ok := a.legacyInstallResults[legacySkillResultKey("install", name)]
	a.legacyInstallResultsMu.Unlock()
	if !ok {
		result = LegacySkillInstallResult{State: "rolled_back", CleanupStatus: "clear", RollbackComplete: err == nil}
	}
	if err != nil && result.FailureReason == "" {
		result.FailureReason = err.Error()
	}
	return result
}

// AddSkillDetailed and DeleteSkillDetailed provide the same explicit result
// contract for the two remaining legacy GUI mutation entry points. The
// compatibility methods keep their historical error-only signatures.
func (a *App) AddSkillDetailed(name, description, skillType, value, toolName string) LegacySkillInstallResult {
	if a == nil {
		return LegacySkillInstallResult{State: "rolled_back", CleanupStatus: "clear", FailureReason: "app not initialized"}
	}
	a.legacyDetailedMu.Lock()
	defer a.legacyDetailedMu.Unlock()
	a.legacyInstallResultsMu.Lock()
	delete(a.legacyInstallResults, legacySkillResultKey("add", name))
	a.legacyInstallResultsMu.Unlock()
	err := a.AddSkill(name, description, skillType, value, toolName)
	return a.readLegacySkillResult("add", name, err)
}

func (a *App) DeleteSkillDetailed(name, toolName string) LegacySkillInstallResult {
	if a == nil {
		return LegacySkillInstallResult{State: "rolled_back", CleanupStatus: "clear", FailureReason: "app not initialized"}
	}
	a.legacyDetailedMu.Lock()
	defer a.legacyDetailedMu.Unlock()
	a.legacyInstallResultsMu.Lock()
	delete(a.legacyInstallResults, legacySkillResultKey("delete", name))
	a.legacyInstallResultsMu.Unlock()
	err := a.DeleteSkill(name, toolName)
	return a.readLegacySkillResult("delete", name, err)
}

func (a *App) readLegacySkillResult(operation, skillName string, err error) LegacySkillInstallResult {
	a.legacyInstallResultsMu.Lock()
	result, ok := a.legacyInstallResults[legacySkillResultKey(operation, skillName)]
	a.legacyInstallResultsMu.Unlock()
	if ok {
		if err != nil && result.FailureReason == "" {
			result.FailureReason = err.Error()
		}
		return result
	}
	return legacySkillResultFromError(operation, skillName, err)
}

func legacySkillResultFromError(operation, skillName string, err error) LegacySkillInstallResult {
	result := LegacySkillInstallResult{OK: err == nil, State: "committed", CleanupStatus: "clear", RollbackComplete: err == nil}
	if err != nil {
		result.State = "rolled_back"
		result.RollbackComplete = !strings.Contains(strings.ToLower(err.Error()), "rollback incomplete")
		result.FailureReason = err.Error()
		var committedErr *legacySkillCommitError
		if errors.As(err, &committedErr) && committedErr.committed {
			result.State = "committed"
			result.RequestID = strings.TrimSpace(committedErr.requestID)
			result.CleanupStatus = strings.TrimSpace(committedErr.cleanupStatus)
			if result.CleanupStatus == "" || result.CleanupStatus == "clear" {
				result.CleanupStatus = "pending"
			}
			result.RollbackComplete = true
		}
	}
	return result
}

func (e *legacySkillCommitError) Error() string { return e.err.Error() }
func (e *legacySkillCommitError) Unwrap() error { return e.err }

// resolveLegacySkillPackagePath makes the legacy metadata API deterministic:
// a bare package name is always resolved relative to the selected tool's
// skills directory, while an explicit path is preserved. This prevents a
// process working-directory change from reading or publishing an unintended
// ZIP file.
func resolveLegacySkillPackagePath(value, skillsDir string) string {
	value = strings.TrimSpace(value)
	if value == "" || filepath.IsAbs(value) || strings.ContainsAny(value, `/\\`) {
		return value
	}
	return filepath.Join(skillsDir, value)
}

func (a *App) legacyAddressInstallAlreadyCurrent(name, description, skillType, value, toolName string) bool {
	if a == nil || !normalizeRemoteToolNameKind(toolName).IsClaude() {
		return false
	}
	metadataPath := filepath.Join(a.GetSkillsDir(toolName), "metadata.json")
	data, err := os.ReadFile(metadataPath)
	if err != nil {
		return false
	}
	var entries []corelib.Skill
	if json.Unmarshal(data, &entries) != nil {
		return false
	}
	found := false
	for _, entry := range entries {
		if entry.Name == name && entry.Description == description && entry.Type == skillType && entry.Value == value {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	settingsPath := filepath.Join(a.GetUserHomeDir(), ".claude", "settings.json")
	settingsData, err := os.ReadFile(settingsPath)
	if err != nil {
		return false
	}
	var settings map[string]interface{}
	if json.Unmarshal(settingsData, &settings) != nil || settings == nil {
		return false
	}
	enabled, ok := settings["enabledPlugins"].(map[string]interface{})
	if !ok {
		return false
	}
	enabledValue, ok := enabled[value].(bool)
	return ok && enabledValue
}

// recoverLegacySkillCompensations replays only the legacy GUI metadata
// transactions owned by this adapter. The generic queue remains authoritative
// and unreadable/pending records fail closed before any new metadata, package,
// or settings write is attempted.
func recoverLegacySkillCompensationsForPrefixes(skillName string, indexRefresher func() error, prefixes ...string) error {
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		return fmt.Errorf("legacy Skill mutation blocked: compensation queue unavailable: %w", err)
	}
	for _, prefix := range prefixes {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			continue
		}
		if _, pending, err := skill.RecoverPendingEvolutionCompensationsForActionPrefixAndSkill(prefix, skillName, nil, indexRefresher); err != nil {
			return fmt.Errorf("legacy Skill compensation recovery failed: %w", err)
		} else if pending > 0 {
			return fmt.Errorf("legacy Skill mutation blocked: pending compensation requires review")
		}
	}
	if strings.TrimSpace(skillName) != "" {
		pipeline := skill.NewEvolutionPipeline()
		if pipeline.HasPendingCompensation(skillName) {
			return fmt.Errorf("legacy Skill mutation blocked: pending compensation for %q", skillName)
		}
	}
	return nil
}

func recoverLegacySkillCompensations(skillName string) error {
	return recoverLegacySkillCompensationsForPrefixes(skillName, nil, "legacy_gui_skill_add", "legacy_gui_skill_delete", "legacy_gui_skill_install")
}

func (a *App) AddSkill(name, description, skillType, value, toolName string) (retErr error) {
	if a == nil {
		return fmt.Errorf("app not initialized")
	}
	// Legacy metadata writes share installMutex with asynchronous status-overlay
	// persistence. Drain first so a queued overlay cannot deadlock behind a lock
	// that this method is about to hold, or overwrite the new metadata afterward.
	if a.skillExecutor != nil {
		a.skillExecutor.suspendStatusOverlayPersistence()
		defer a.skillExecutor.resumeStatusOverlayPersistence()
	}
	a.installMutex.Lock()
	defer a.installMutex.Unlock()
	noChange := false
	defer func() {
		if noChange {
			a.recordLegacySkillResult("add", name, LegacySkillInstallResult{OK: true, State: "skipped", CleanupStatus: "clear", RollbackComplete: true, FailureReason: "no_change"})
			return
		}
		a.recordLegacySkillResult("add", name, legacySkillResultFromError("add", name, retErr))
	}()
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("skill name required")
	}
	err := a.addSkillLocked(name, description, skillType, value, toolName)
	var noChangeErr *legacySkillNoChangeError
	if errors.As(err, &noChangeErr) {
		noChange = true
		return nil
	}
	return err
}

// addSkillLocked is the legacy metadata registry transaction. Callers that
// already hold installMutex (InstallSkill) use this helper to keep directory,
// package and metadata writes serialized as one local critical section.
func (a *App) addSkillLocked(name, description, skillType, value, toolName string) error {
	return a.addSkillLockedWithRecord(name, description, skillType, value, toolName, nil)
}

// addSkillLockedWithRecord reuses an already-persisted outer install record.
// This prevents InstallSkill from creating a nested durable transaction for
// metadata/package publication; the outer record remains the sole recovery
// authority and owns the final audit/commit boundary.
func (a *App) addSkillLockedWithRecord(name, description, skillType, value, toolName string, sharedRecord *skill.EvolutionCompensationRecord) error {
	// InstallSkill owns an outer install transaction. Do not recover that
	// in-flight record recursively while addSkillLocked updates metadata.
	if sharedRecord == nil {
		if err := recoverLegacySkillCompensationsForPrefixes(name, func() error { return a.refreshSkillIndexesAfterMutationChecked(name) }, "legacy_gui_skill_add", "legacy_gui_skill_delete"); err != nil {
			return err
		}
		// Recovery of legacy records must run before admission so corrupt
		// rollback payloads can accumulate bounded attempts and transition to
		// needs_review. The admission check still executes before the first
		// metadata/package write below.
		if err := ensureSkillEvolutionMutationAdmission(a, name); err != nil {
			return err
		}
	}
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "install", "name": name, "type": skillType, "tool": toolName}); err != nil {
		return err
	}
	skillKind := normalizeSkillTypeKind(skillType)
	// Prevent address skills for Codex
	if normalizeRemoteToolNameKind(toolName).RequiresZipSkills() && skillKind.IsAddress() {
		return fmt.Errorf("codex only supports zip package skills")
	}
	// Validate zip if applicable
	if skillKind.IsZip() {
		zipPath := resolveLegacySkillPackagePath(value, a.GetSkillsDir(toolName))
		if err := a.validateSkillZip(zipPath); err != nil {
			return err
		}
	}
	skillsDir := a.GetSkillsDir(toolName)
	if err := os.MkdirAll(skillsDir, 0755); err != nil {
		return err
	}
	metadataPath := filepath.Join(skillsDir, "metadata.json")
	// Load existing
	var skills []corelib.Skill
	if data, err := os.ReadFile(metadataPath); err == nil {
		if err := json.Unmarshal(data, &skills); err != nil {
			return fmt.Errorf("decode skill metadata: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read skill metadata: %w", err)
	}
	originalMetadata, metadataExists := []byte(nil), false
	if data, err := os.ReadFile(metadataPath); err == nil {
		originalMetadata, metadataExists = data, true
	}
	// Check for duplicate name - update if exists
	found := false
	// ZIP metadata stores only the package basename. Normalize the incoming
	// value before the no-op comparison so retrying AddSkill with the same
	// absolute path does not manufacture a second package transaction.
	comparisonValue := value
	if skillKind.IsZip() {
		comparisonValue = filepath.Base(resolveLegacySkillPackagePath(value, skillsDir))
	}
	var stagedPackage, packageDestination, packageBackup string
	packageHadPrevious := false
	packagePublished := false
	defer func() {
		if stagedPackage != "" {
			_ = os.Remove(stagedPackage)
		}
	}()
	rollbackPackage := func() error {
		if !packagePublished {
			if stagedPackage != "" {
				_ = os.Remove(stagedPackage)
			}
			return nil
		}
		if err := os.Remove(packageDestination); err != nil && !os.IsNotExist(err) {
			return err
		}
		if packageBackup != "" {
			if err := os.Rename(packageBackup, packageDestination); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil
	}
	stagePackage := func(src, dest string) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		tmp, err := os.CreateTemp(filepath.Dir(dest), ".skill-package-*.tmp")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		ok := false
		defer func() {
			_ = tmp.Close()
			if !ok {
				_ = os.Remove(tmpPath)
			}
		}()
		if _, err := io.Copy(tmp, in); err != nil {
			return err
		}
		if err := tmp.Sync(); err != nil {
			return err
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		ok = true
		stagedPackage = tmpPath
		packageDestination = dest
		return nil
	}
	publishPackage := func() error {
		if stagedPackage == "" {
			return nil
		}
		packageBackup = packageDestination + ".prev"
		if _, err := os.Stat(packageBackup); err == nil {
			return fmt.Errorf("skill package backup conflict: %s already exists", filepath.Base(packageBackup))
		} else if !os.IsNotExist(err) {
			return err
		}
		if _, err := os.Stat(packageDestination); err == nil {
			packageHadPrevious = true
			if err := os.Rename(packageDestination, packageBackup); err != nil {
				return fmt.Errorf("backup skill package: %w", err)
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(stagedPackage, packageDestination); err != nil {
			if packageBackup != "" {
				_ = os.Rename(packageBackup, packageDestination)
			}
			return fmt.Errorf("publish skill package: %w", err)
		}
		stagedPackage = ""
		packagePublished = true
		return nil
	}
	for i, s := range skills {
		if s.Name == name {
			// A legacy registry update with an identical authoritative payload is
			// a true no-op. Do not create a package backup, rewrite metadata, or
			// invalidate the scanner merely because the caller repeated the same
			// request.
			storedValue := s.Value
			if skillKind.IsZip() {
				// Older metadata rows may have retained an absolute package path;
				// compare their basename as well so the migration remains idempotent.
				storedValue = filepath.Base(storedValue)
			}
			if sharedRecord == nil && s.Description == description && s.Type == skillType && storedValue == comparisonValue {
				return &legacySkillNoChangeError{}
			}
			finalValue := value
			if skillKind.IsZip() {
				// If value is a path (contains separator)", assume it's a new file to copy
				if strings.ContainsAny(value, `/\\`) {
					fileName := filepath.Base(value)
					destPath := filepath.Join(skillsDir, fileName)
					if err := stagePackage(resolveLegacySkillPackagePath(value, skillsDir), destPath); err != nil {
						return fmt.Errorf("stage skill package: %w", err)
					}
					finalValue = fileName
				}
			}
			skills[i] = corelib.Skill{
				Name:        name,
				Description: description,
				Type:        skillType,
				Value:       finalValue,
				Installed:   s.Installed,
			}
			found = true
			break
		}
	}
	if !found {
		finalValue := value
		if skillKind.IsZip() {
			fileName := filepath.Base(value)
			destPath := filepath.Join(skillsDir, fileName)
			if err := stagePackage(resolveLegacySkillPackagePath(value, skillsDir), destPath); err != nil {
				return fmt.Errorf("stage skill package: %w", err)
			}
			finalValue = fileName
		}
		newSkill := corelib.Skill{
			Name:        name,
			Description: description,
			Type:        skillType,
			Value:       finalValue,
		}
		skills = append(skills, newSkill)
	}
	// Save
	data, err := json.MarshalIndent(skills, "", "  ")
	if err != nil {
		return err
	}
	// Persist the legacy metadata/package pre-image before crossing the first
	// destructive filesystem boundary. The package itself remains on disk and
	// is represented by a durable file move plan; metadata is bounded and stored
	// as an exact snapshot so a restart can restore the pair deterministically.
	legacyRequestID := fmt.Sprintf("legacy_gui_skill_add_%d", time.Now().UnixNano())
	legacyRecord := skill.NewEvolutionCompensationRecord(legacyRequestID, name, "legacy_gui_skill_add", "", nil, false, nil, "legacy_skill_mutation")
	legacyRecord.FinalAuditKind = skill.KindFromEventName("skill:legacy_installed")
	if sharedRecord != nil {
		legacyRecord = *sharedRecord
		legacyRequestID = legacyRecord.RequestID
	} else {
		legacyRecord.TransactionState = "prepared"
		legacyRecord.CleanupStatus = "pending"
		legacyRecord.SetRecoveryScope(skillsDir)
		legacyRecord.SetFileSnapshots([]skill.EvolutionFileSnapshot{{Path: metadataPath, BackupB64: base64.StdEncoding.EncodeToString(originalMetadata), Exists: metadataExists}})
	}
	if stagedPackage != "" {
		rollbackCleanup := append([]string(nil), legacyRecord.RollbackCleanupPaths...)
		rollbackCleanup = append(rollbackCleanup, stagedPackage)
		legacyRecord.SetRollbackCleanupPaths(rollbackCleanup)
		if _, statErr := os.Stat(packageDestination); statErr == nil {
			legacyRecord.SetDirectoryMoves([]skill.EvolutionDirectoryMove{{OriginalPath: packageDestination, BackupPath: packageDestination + ".prev", HadPrevious: true}})
		} else if os.IsNotExist(statErr) {
			created := append([]string(nil), legacyRecord.CreatedDirs...)
			created = append(created, packageDestination)
			legacyRecord.SetCreatedDirectories(created)
		} else {
			return fmt.Errorf("inspect legacy Skill package destination: %w", statErr)
		}
	}
	if sharedRecord == nil {
		if err := skill.PersistEvolutionCompensation(legacyRecord); err != nil {
			return fmt.Errorf("persist legacy Skill compensation: %w", err)
		}
	}
	legacyRecordPersisted := true
	persistLegacyRecord := func() error {
		if sharedRecord != nil {
			*sharedRecord = legacyRecord
			return nil
		}
		return skill.ReplaceEvolutionCompensation(legacyRecord)
	}
	clearLegacyRecord := func(committed bool, cleanupErr error) error {
		if !legacyRecordPersisted {
			return cleanupErr
		}
		if sharedRecord != nil {
			*sharedRecord = legacyRecord
			return cleanupErr
		}
		if committed {
			legacyRecord.TransactionState = "committed"
			legacyRecord.CleanupStatus = "pending"
			if cleanupErr != nil {
				// Keep committed business state separate from post-commit cleanup.
				// The shared helper owns bounded retry and needs_review escalation
				// so legacy Add/Install paths cannot drift from newer installers.
				if err := skill.MarkEvolutionCompensationCleanupFailure(&legacyRecord, cleanupErr); err != nil {
					return fmt.Errorf("persist cleanup failure: %w", err)
				}
				return cleanupErr
			}
			if err := skill.ReplaceEvolutionCompensation(legacyRecord); err != nil && cleanupErr == nil {
				return err
			}
			return cleanupErr
		}
		if cleanupErr != nil {
			legacyRecord.TransactionState = "audit_pending"
			legacyRecord.CleanupStatus = "pending"
			legacyRecord.LastError = cleanupErr.Error()
			if err := skill.MarkEvolutionCompensationRollbackFailure(&legacyRecord, cleanupErr); err != nil {
				return fmt.Errorf("persist rollback compensation: %w", err)
			}
			return nil
		}
		if err := a.clearLegacySkillCompensation(legacyRecord.RequestID, legacyRecord.Skill, legacyRecord.Action); err != nil {
			legacyRecord.TransactionState = "rolled_back"
			legacyRecord.CleanupStatus = "pending"
			legacyRecord.LastError = err.Error()
			if persistErr := skill.MarkEvolutionCompensationRollbackFailure(&legacyRecord, err); persistErr != nil {
				return fmt.Errorf("persist compensation cleanup failure: %w", persistErr)
			}
			return err
		}
		legacyRecordPersisted = false
		return nil
	}
	if err := publishPackage(); err != nil {
		rollbackErr := rollbackPackage()
		if rollbackErr != nil {
			if stateErr := clearLegacyRecord(false, rollbackErr); stateErr != nil {
				return fmt.Errorf("publish skill package: %w; rollback package: %v; persist compensation: %v", err, rollbackErr, stateErr)
			}
			return fmt.Errorf("publish skill package: %w; rollback package: %v", err, rollbackErr)
		}
		if stateErr := clearLegacyRecord(false, err); stateErr != nil {
			return fmt.Errorf("publish skill package: %w; persist compensation: %v", err, stateErr)
		}
		return err
	}
	if stagedPackage == "" && packagePublished {
		if packageHadPrevious && packageBackup != "" {
			legacyRecord.SetDirectoryMoves([]skill.EvolutionDirectoryMove{{OriginalPath: packageDestination, BackupPath: packageBackup, HadPrevious: true, Moved: true, Published: true}})
			// InstallSkill may already have registered input staging artifacts
			// (for example the temporary ZIP snapshot) on the outer record. Keep
			// those durable cleanup targets when adding the package backup; using
			// the setter with a fresh slice would silently drop the earlier target
			// and leak it across a crash after the final audit.
			postCommitCleanup := append([]string(nil), legacyRecord.PostCommitCleanupPaths...)
			postCommitCleanup = append(postCommitCleanup, packageBackup)
			legacyRecord.SetPostCommitCleanupPaths(postCommitCleanup)
		} else {
			// InstallSkill may already have registered directories extracted from
			// the archive in the outer record. Preserve those paths when the inner
			// metadata transaction publishes its package copy; otherwise an index or
			// audit failure would roll back metadata but orphan the extracted Skill.
			created := append([]string(nil), legacyRecord.CreatedDirs...)
			created = append(created, packageDestination)
			legacyRecord.SetCreatedDirectories(created)
		}
		if err := persistLegacyRecord(); err != nil {
			rollbackErr := rollbackPackage()
			if rollbackErr != nil {
				if stateErr := clearLegacyRecord(false, rollbackErr); stateErr != nil {
					return fmt.Errorf("persist legacy package compensation: %w; rollback package: %v; persist compensation: %v", err, rollbackErr, stateErr)
				}
				return fmt.Errorf("persist legacy package compensation: %w; rollback package: %v", err, rollbackErr)
			}
			if stateErr := clearLegacyRecord(false, err); stateErr != nil {
				return fmt.Errorf("persist legacy package compensation: %w; persist compensation: %v", err, stateErr)
			}
			return fmt.Errorf("persist legacy package compensation: %w", err)
		}
	}
	if err := atomicWriteFile(metadataPath, data); err != nil {
		rollbackErr := rollbackPackage()
		if rollbackErr != nil {
			if stateErr := clearLegacyRecord(false, rollbackErr); stateErr != nil {
				return fmt.Errorf("write skill metadata: %w; rollback package: %v; persist compensation: %v", err, rollbackErr, stateErr)
			}
			return fmt.Errorf("write skill metadata: %w; rollback package: %v", err, rollbackErr)
		}
		if metadataExists {
			if restoreErr := atomicWriteFile(metadataPath, originalMetadata); restoreErr != nil {
				if stateErr := clearLegacyRecord(false, restoreErr); stateErr != nil {
					return fmt.Errorf("write skill metadata: %w; restore metadata: %v; persist compensation: %v", err, restoreErr, stateErr)
				}
				return fmt.Errorf("write skill metadata: %w; restore metadata: %v", err, restoreErr)
			}
		} else {
			if removeErr := os.Remove(metadataPath); removeErr != nil && !os.IsNotExist(removeErr) {
				if stateErr := clearLegacyRecord(false, removeErr); stateErr != nil {
					return fmt.Errorf("write skill metadata: %w; remove metadata: %v; persist compensation: %v", err, removeErr, stateErr)
				}
				return fmt.Errorf("write skill metadata: %w; remove metadata: %v", err, removeErr)
			}
		}
		if stateErr := clearLegacyRecord(false, err); stateErr != nil {
			return fmt.Errorf("write skill metadata: %w; persist compensation: %v", err, stateErr)
		}
		return fmt.Errorf("write skill metadata: %w", err)
	}
	// The legacy registry is not self-contained: routing is a derived but
	// checked publication boundary. Refresh it only after metadata/package are
	// in their forward state; if the refresh fails, restore both authoritative
	// inputs before retaining/clearing the compensation record.
	if sharedRecord == nil {
		if err := a.refreshSkillIndexesAfterMutationChecked(name); err != nil {
			rollbackErr := rollbackPackage()
			if metadataExists {
				if restoreErr := atomicWriteFile(metadataPath, originalMetadata); restoreErr != nil {
					if rollbackErr != nil {
						rollbackErr = fmt.Errorf("%v; restore metadata: %w", rollbackErr, restoreErr)
					} else {
						rollbackErr = restoreErr
					}
				}
			} else if removeErr := os.Remove(metadataPath); removeErr != nil && !os.IsNotExist(removeErr) {
				if rollbackErr != nil {
					rollbackErr = fmt.Errorf("%v; remove metadata: %w", rollbackErr, removeErr)
				} else {
					rollbackErr = removeErr
				}
			}
			// Rebuild the checked index from the restored metadata/package state
			// before clearing the durable record. Clearing first would make a
			// second index failure unrecoverable after a process restart.
			if restoreIndexErr := a.refreshSkillIndexesAfterMutationChecked(name); restoreIndexErr != nil {
				if rollbackErr != nil {
					rollbackErr = fmt.Errorf("%v; restore index: %w", rollbackErr, restoreIndexErr)
				} else {
					rollbackErr = restoreIndexErr
				}
			}
			if rollbackErr != nil {
				if stateErr := clearLegacyRecord(false, rollbackErr); stateErr != nil {
					return fmt.Errorf("refresh Skill index: %w; rollback: %v; persist compensation: %v", err, rollbackErr, stateErr)
				}
				return fmt.Errorf("refresh Skill index: %w; rollback: %v", err, rollbackErr)
			}
			if clearErr := clearLegacyRecord(false, err); clearErr != nil {
				return fmt.Errorf("refresh Skill index: %w; clear compensation: %v", err, clearErr)
			}
			return fmt.Errorf("refresh Skill index: %w", err)
		}
	}
	if sharedRecord != nil {
		// The outer InstallSkill transaction owns index publication, final audit,
		// and commit-state persistence. Do not emit a local "installed" audit here:
		// doing so would leave an applied event behind if the outer checked-index
		// or final-audit step later fails and rolls this metadata/package change
		// back. Keep the prepared outer record intact and let the caller continue.
		*sharedRecord = legacyRecord
		return nil
	}
	if err := skill.RecordEvolutionEventStrict("skill:legacy_installed", map[string]string{
		"skill": name, "action": "legacy_gui_skill_add", "decision": "applied", "request_id": legacyRequestID,
		"attempt": "1", "config_revision": skillEvolutionConfigRevision(a), "schema_version": "2", "evidence_mode": "none",
	}, "desktop"); err != nil {
		rollbackErr := rollbackPackage()
		if metadataExists {
			if restoreErr := atomicWriteFile(metadataPath, originalMetadata); restoreErr != nil {
				if rollbackErr != nil {
					rollbackErr = fmt.Errorf("%v; restore metadata: %w", rollbackErr, restoreErr)
				} else {
					rollbackErr = restoreErr
				}
			}
		} else if removeErr := os.Remove(metadataPath); removeErr != nil && !os.IsNotExist(removeErr) {
			if rollbackErr != nil {
				rollbackErr = fmt.Errorf("%v; remove metadata: %w", rollbackErr, removeErr)
			} else {
				rollbackErr = removeErr
			}
		}
		if restoreIndexErr := a.refreshSkillIndexesAfterMutationChecked(name); restoreIndexErr != nil {
			if rollbackErr != nil {
				rollbackErr = fmt.Errorf("%v; restore index: %w", rollbackErr, restoreIndexErr)
			} else {
				rollbackErr = restoreIndexErr
			}
		}
		if rollbackErr != nil {
			if stateErr := clearLegacyRecord(false, rollbackErr); stateErr != nil {
				return fmt.Errorf("legacy Skill final audit: %w; rollback: %v; persist compensation: %v", err, rollbackErr, stateErr)
			}
			return fmt.Errorf("legacy Skill final audit: %w; rollback: %v", err, rollbackErr)
		}
		if clearErr := clearLegacyRecord(false, err); clearErr != nil {
			return fmt.Errorf("legacy Skill final audit: %w; clear compensation: %v", err, clearErr)
		}
		return fmt.Errorf("legacy Skill final audit: %w", err)
	}
	// The final audit is the business commit boundary. Persist that fact before
	// deleting package backups or the compensation record; otherwise a process
	// crash in the cleanup window could make startup recovery roll back an
	// already-audited metadata/package pair.
	if err := clearLegacyRecord(true, nil); err != nil {
		return &legacySkillCommitError{err: fmt.Errorf("legacy Skill commit state persist failed: %w", err), committed: true, requestID: legacyRecord.RequestID}
	}
	if packageBackup != "" {
		if err := os.Remove(packageBackup); err != nil && !os.IsNotExist(err) {
			// The new metadata/package pair is already committed. Surface cleanup
			// failure so callers do not mistake this legacy API for a clear commit.
			cleanupErr := fmt.Errorf("skill metadata committed but package cleanup failed: %w", err)
			if stateErr := clearLegacyRecord(true, cleanupErr); stateErr != nil && !errors.Is(stateErr, cleanupErr) {
				cleanupErr = fmt.Errorf("%v; persist cleanup state: %w", cleanupErr, stateErr)
			}
			return &legacySkillCommitError{err: cleanupErr, committed: true, cleanupStatus: legacyRecord.CleanupStatus, requestID: legacyRecord.RequestID}
		}
	}
	if err := a.clearLegacySkillCompensation(legacyRecord.RequestID, legacyRecord.Skill, legacyRecord.Action); err != nil {
		if markErr := skill.MarkEvolutionCompensationCleanupFailure(&legacyRecord, err); markErr != nil {
			return &legacySkillCommitError{err: fmt.Errorf("legacy Skill cleanup state could not persist: %w", markErr), committed: true, cleanupStatus: legacyRecord.CleanupStatus, requestID: legacyRecord.RequestID}
		}
		return &legacySkillCommitError{err: fmt.Errorf("legacy Skill compensation cleanup failed: %w", err), committed: true, cleanupStatus: legacyRecord.CleanupStatus, requestID: legacyRecord.RequestID}
	}
	if a.skillExecutor != nil {
		a.skillExecutor.invalidateSkillCache()
	} else if a.cachedSkillScanner != nil {
		a.cachedSkillScanner.Invalidate()
	}
	return nil
}

const (
	legacyMarketplaceAction = "legacy_gui_marketplace"
	legacyMarketplaceSkill  = "default_marketplace"
)

// recoverLegacyMarketplaceCompensations replays only the durable settings
// transactions owned by the legacy GUI marketplace adapter. A pending record
// blocks new writes until the exact settings pre-image is restored (or the
// record reaches needs_review), and the recovery scope prevents another home
// directory from claiming the record.
func (a *App) recoverLegacyMarketplaceCompensations() error {
	if a == nil {
		return fmt.Errorf("app not initialized")
	}
	home := strings.TrimSpace(a.GetUserHomeDir())
	if home == "" {
		return fmt.Errorf("user home directory is unavailable")
	}
	if err := skill.CheckEvolutionCompensationQueue(); err != nil {
		return fmt.Errorf("legacy marketplace mutation blocked: compensation queue unavailable: %w", err)
	}
	pipeline := skill.NewEvolutionPipeline()
	if _, pending, err := pipeline.RecoverPendingCompensationsForActionPrefixAndScopeWithExternalRecovery(legacyMarketplaceAction, home, nil); err != nil {
		return fmt.Errorf("legacy marketplace compensation recovery failed: %w", err)
	} else if pending > 0 {
		return fmt.Errorf("legacy marketplace mutation blocked: pending compensation requires review")
	}
	return nil
}

// prepareDefaultMarketplaceSettings builds the exact settings post-image
// without writing anything. Keeping this pure lets the public API persist a
// durable pre-image before creating ~/.claude or replacing settings.json.
func (a *App) prepareDefaultMarketplaceSettings() (settingsFile string, before []byte, existed bool, after []byte, changed bool, err error) {
	home := strings.TrimSpace(a.GetUserHomeDir())
	if home == "" {
		return "", nil, false, nil, false, fmt.Errorf("user home directory is unavailable")
	}
	settingsFile = filepath.Join(home, ".claude", "settings.json")
	var settings map[string]interface{}
	if data, readErr := os.ReadFile(settingsFile); readErr == nil {
		before = append([]byte(nil), data...)
		existed = true
		if err := json.Unmarshal(data, &settings); err != nil {
			return "", nil, false, nil, false, fmt.Errorf("decode marketplace settings: %w", err)
		}
		if settings == nil {
			return "", nil, false, nil, false, fmt.Errorf("decode marketplace settings: top-level JSON must be an object")
		}
	} else if !os.IsNotExist(readErr) {
		return "", nil, false, nil, false, fmt.Errorf("read marketplace settings: %w", readErr)
	} else {
		settings = make(map[string]interface{})
	}
	marketplaces, ok := settings["extraKnownMarketplaces"].(map[string]interface{})
	if !ok {
		if _, exists := settings["extraKnownMarketplaces"]; exists {
			return "", nil, false, nil, false, fmt.Errorf("decode marketplace settings: extraKnownMarketplaces must be an object")
		}
		marketplaces = make(map[string]interface{})
	}
	marketplaceMatches := func(key, repo string) bool {
		entry, ok := marketplaces[key].(map[string]interface{})
		if !ok {
			return false
		}
		source, ok := entry["source"].(map[string]interface{})
		return ok && source["source"] == "github" && source["repo"] == repo
	}
	if existing, exists := marketplaces["anthropic-agent-skills"]; exists && !marketplaceMatches("anthropic-agent-skills", "anthropics/skills") {
		return "", nil, false, nil, false, fmt.Errorf("decode marketplace settings: anthropic-agent-skills has a conflicting source (%T)", existing)
	}
	if existing, exists := marketplaces["superpowers-marketplace"]; exists && !marketplaceMatches("superpowers-marketplace", "obra/superpowers-marketplace") {
		return "", nil, false, nil, false, fmt.Errorf("decode marketplace settings: superpowers-marketplace has a conflicting source (%T)", existing)
	}
	if _, exists := marketplaces["anthropic-agent-skills"]; !exists {
		marketplaces["anthropic-agent-skills"] = map[string]interface{}{"source": map[string]interface{}{"source": "github", "repo": "anthropics/skills"}}
		changed = true
	}
	if _, exists := marketplaces["superpowers-marketplace"]; !exists {
		marketplaces["superpowers-marketplace"] = map[string]interface{}{"source": map[string]interface{}{"source": "github", "repo": "obra/superpowers-marketplace"}}
		changed = true
	}
	if !changed {
		return settingsFile, before, existed, nil, false, nil
	}
	settings["extraKnownMarketplaces"] = marketplaces
	after, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", nil, false, nil, false, fmt.Errorf("marshal marketplace settings: %w", err)
	}
	return settingsFile, before, existed, after, true, nil
}

// installDefaultMarketplaceMutationLocked applies only the settings mutation
// while the caller owns installMutex. InstallSkill uses this helper inside its
// outer durable record; it must not create a nested compensation or audit.
func (a *App) installDefaultMarketplaceMutationLocked() error {
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "install", "source": "default_marketplace"}); err != nil {
		return err
	}
	settingsFile, _, _, data, changed, err := a.prepareDefaultMarketplaceSettings()
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if err := a.applyDefaultMarketplaceSettingsLocked(settingsFile, data); err != nil {
		return fmt.Errorf("failed to write settings: %w", err)
	}
	return nil
}

// applyDefaultMarketplaceSettingsLocked performs only the prepared settings
// write. Callers that already own a durable outer transaction use this helper
// so the write can be fenced and rolled back together with the rest of the
// install; the standalone InstallDefaultMarketplace path keeps its own
// transaction around the same mutation.
func (a *App) applyDefaultMarketplaceSettingsLocked(settingsFile string, data []byte) error {
	if err := a.writeLegacySkillFile(settingsFile, data); err != nil {
		return err
	}
	a.log("Default marketplaces added to ~/.claude/settings.json")
	return nil
}

// InstallDefaultMarketplace is a standalone legacy settings transaction. It
// persists the pre-image before the first write, uses a strict audit as the
// business boundary, and never restores an already-audited settings image.
func (a *App) InstallDefaultMarketplace() error {
	if a == nil {
		return fmt.Errorf("app not initialized")
	}
	a.installMutex.Lock()
	defer a.installMutex.Unlock()
	if err := a.recoverLegacyMarketplaceCompensations(); err != nil {
		return err
	}
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "install", "source": "default_marketplace"}); err != nil {
		return err
	}
	settingsFile, before, existed, after, changed, err := a.prepareDefaultMarketplaceSettings()
	if err != nil || !changed {
		return err
	}
	requestID := fmt.Sprintf("%s_%d", legacyMarketplaceAction, time.Now().UnixNano())
	record := skill.NewEvolutionCompensationRecord(requestID, legacyMarketplaceSkill, legacyMarketplaceAction, "", nil, false, nil, "legacy_marketplace_mutation")
	record.FinalAuditKind = skill.KindFromEventName("skill:legacy_marketplace_committed")
	record.TransactionState = "prepared"
	record.CleanupStatus = "pending"
	record.SetSkipIndexRefresh(true)
	record.SetRecoveryScope(a.GetUserHomeDir())
	record.SetFileSnapshots([]skill.EvolutionFileSnapshot{{Path: settingsFile, BackupB64: base64.StdEncoding.EncodeToString(before), Exists: existed}})
	if err := skill.PersistEvolutionCompensation(record); err != nil {
		return fmt.Errorf("persist legacy marketplace compensation: %w", err)
	}
	persisted := true
	rollback := func(cause error) error {
		if !persisted {
			return cause
		}
		if restoreErr := skill.RestoreEvolutionCompensation(record, nil, nil); restoreErr != nil {
			record.TransactionState = "audit_pending"
			record.CleanupStatus = "pending"
			record.LastError = restoreErr.Error()
			if stateErr := skill.MarkEvolutionCompensationRollbackFailure(&record, restoreErr); stateErr != nil {
				return fmt.Errorf("%v; restore marketplace settings: %v; persist compensation: %w", cause, restoreErr, stateErr)
			}
			return fmt.Errorf("%v; restore marketplace settings: %w", cause, restoreErr)
		}
		if clearErr := a.clearLegacySkillCompensation(record.RequestID, record.Skill, record.Action); clearErr != nil {
			record.TransactionState = "rolled_back"
			record.CleanupStatus = "pending"
			record.LastError = clearErr.Error()
			if stateErr := skill.MarkEvolutionCompensationRollbackFailure(&record, clearErr); stateErr != nil {
				return fmt.Errorf("%v; clear marketplace compensation: %v; persist compensation: %w", cause, clearErr, stateErr)
			}
			return fmt.Errorf("%v; clear marketplace compensation: %w", cause, clearErr)
		}
		persisted = false
		return cause
	}
	if err := a.writeLegacySkillFile(settingsFile, after); err != nil {
		return rollback(fmt.Errorf("write marketplace settings: %w", err))
	}
	a.log("Default marketplaces added to ~/.claude/settings.json")
	postImage, err := os.ReadFile(settingsFile)
	if err != nil {
		return rollback(fmt.Errorf("snapshot published marketplace settings: %w", err))
	}
	if err := record.SetFileSnapshotPostImage(settingsFile, postImage, true); err != nil {
		return rollback(fmt.Errorf("record published marketplace settings: %w", err))
	}
	if err := skill.ReplaceEvolutionCompensation(record); err != nil {
		return rollback(fmt.Errorf("persist published marketplace settings fence: %w", err))
	}
	if err := skill.RecordEvolutionEventStrict("skill:legacy_marketplace_committed", map[string]string{
		"skill": legacyMarketplaceSkill, "action": legacyMarketplaceAction, "decision": "applied", "request_id": requestID,
		"attempt": "1", "config_revision": skillEvolutionConfigRevision(a), "schema_version": "2", "evidence_mode": "none",
	}, "desktop"); err != nil {
		return rollback(fmt.Errorf("legacy marketplace final audit: %w", err))
	}
	record.TransactionState = "committed"
	record.CleanupStatus = "pending"
	record.FailureReason = "post_commit_cleanup_pending"
	if err := skill.ReplaceEvolutionCompensation(record); err != nil {
		return &legacySkillCommitError{err: fmt.Errorf("legacy marketplace commit state persist failed: %w", err), committed: true, requestID: requestID, cleanupStatus: record.CleanupStatus}
	}
	if err := a.clearLegacySkillCompensation(record.RequestID, record.Skill, record.Action); err != nil {
		if markErr := skill.MarkEvolutionCompensationCleanupFailure(&record, err); markErr != nil {
			return &legacySkillCommitError{err: fmt.Errorf("legacy marketplace cleanup state persist failed: %w", markErr), committed: true, requestID: requestID, cleanupStatus: record.CleanupStatus}
		}
		return &legacySkillCommitError{err: fmt.Errorf("legacy marketplace compensation cleanup failed: %w", err), committed: true, requestID: requestID, cleanupStatus: record.CleanupStatus}
	}
	return nil
}
func (a *App) unzip(src, dest string) error {
	stage, err := archiveutil.PrepareMergeStage(dest)
	if err != nil {
		return fmt.Errorf("create skill extraction staging directory: %w", err)
	}
	defer os.RemoveAll(stage)
	result := archiveutil.ExtractToDirectory(src, stage, skillZipArchiveLimits())
	if !result.OK {
		return fmt.Errorf("extract skill ZIP: %s: %s", result.Code, result.Message)
	}
	if result.Format != archiveutil.FormatZIP {
		return fmt.Errorf("skill package must be a ZIP archive, got %s", result.Format)
	}

	// Preserve the established installer semantics in the common archive layer:
	// incoming top-level directories replace their predecessors, while files at
	// the package root merge into the existing destination. This keeps every
	// staging-to-destination write subject to archiveutil's link checks.
	if err := archiveutil.ReplaceValidatedTopLevelDirectories(stage, dest); err != nil {
		return fmt.Errorf("copy extracted skill package: %w", err)
	}
	return nil
}

// ensureSkillZipDoesNotOverwriteExisting applies the legacy GUI install
// fail-closed rule. The archive installer still has a separate metadata
// registry, so replacing an existing skill directory here could leave the
// directory and metadata at different versions if a later step fails. Until
// this entry is migrated to the shared durable directory committer, only new
// top-level skill directories (or an entirely empty destination for a root
// package) are allowed.
func ensureSkillZipDoesNotOverwriteExisting(archivePath, destinationRoot string) error {
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("inspect skill ZIP for overwrite: %w", err)
	}
	defer archive.Close()
	if _, err := os.Stat(destinationRoot); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	rootHasFiles := false
	topLevels := make(map[string]struct{})
	for _, entry := range archive.File {
		name := strings.Trim(strings.ReplaceAll(entry.Name, "\\", "/"), "/")
		if name == "" || strings.HasPrefix(name, "__MACOSX/") || name == "__MACOSX" {
			continue
		}
		parts := strings.Split(name, "/")
		if len(parts) == 1 {
			if entry.FileInfo().IsDir() {
				continue
			}
			rootHasFiles = true
			continue
		}
		topLevels[parts[0]] = struct{}{}
	}
	if rootHasFiles {
		entries, readErr := os.ReadDir(destinationRoot)
		if readErr != nil {
			return fmt.Errorf("inspect existing skill destination: %w", readErr)
		}
		// Root-level files are merged by the legacy extractor. An empty
		// destination is safe because every incoming file is a new path and is
		// recorded in the durable CreatedDirs rollback plan below. A non-empty
		// destination could contain files that would be overwritten without a
		// bounded pre-image, so retain the fail-closed guard there.
		if len(entries) == 0 {
			return nil
		}
		for _, existing := range entries {
			if existing.Name() == "." || existing.Name() == ".." {
				continue
			}
			return fmt.Errorf("skill ZIP would overwrite existing destination %q; legacy GUI updates are disabled", filepath.Base(destinationRoot))
		}
	}
	for top := range topLevels {
		target := filepath.Join(destinationRoot, top)
		if _, err := os.Lstat(target); err == nil {
			return fmt.Errorf("skill ZIP would overwrite existing skill directory %q; legacy GUI updates are disabled", top)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// legacySkillInstallCreatedPaths predicts the top-level paths (and root-level
// files) an archive publication may create. It is persisted before extraction
// so a crash during unzip still leaves a durable, bounded removal plan.
// Existing top-level paths are rejected by ensureSkillZipDoesNotOverwriteExisting.
func legacySkillInstallCreatedPaths(archivePath, destinationRoot string) ([]string, error) {
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("inspect skill ZIP mutation paths: %w", err)
	}
	defer archive.Close()
	rootHasFiles := false
	rootFiles := make(map[string]struct{})
	tops := make(map[string]struct{})
	for _, entry := range archive.File {
		name := strings.Trim(strings.ReplaceAll(entry.Name, "\\", "/"), "/")
		if name == "" || strings.HasPrefix(name, "__MACOSX/") || name == "__MACOSX" {
			continue
		}
		parts := strings.Split(name, "/")
		if len(parts) == 1 {
			if !entry.FileInfo().IsDir() {
				rootHasFiles = true
				rootFiles[parts[0]] = struct{}{}
			}
			continue
		}
		tops[parts[0]] = struct{}{}
	}
	paths := make([]string, 0, len(tops)+len(rootFiles)+1)
	if rootHasFiles {
		if _, statErr := os.Stat(destinationRoot); os.IsNotExist(statErr) {
			paths = append(paths, destinationRoot)
		} else if statErr != nil {
			return nil, statErr
		} else {
			// The overwrite guard allows an existing destination only when it is
			// empty. Record each root-level file explicitly so rollback removes
			// only files created by this transaction rather than the destination
			// directory (which may be shared by other skills).
			for file := range rootFiles {
				paths = append(paths, filepath.Join(destinationRoot, file))
			}
		}
	}
	for top := range tops {
		paths = append(paths, filepath.Join(destinationRoot, top))
	}
	return paths, nil
}

// legacySkillInstallScanCacheDirs identifies only the Skill directories that
// this ZIP can publish. The legacy installer may add a package beside existing
// Skills in one shared root; caching every discovered directory there would
// overwrite unrelated Skills' scan evidence with the current package report.
func legacySkillInstallScanCacheDirs(archivePath, destinationRoot string) ([]string, error) {
	archive, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, fmt.Errorf("inspect skill ZIP scan-cache paths: %w", err)
	}
	defer archive.Close()

	rootHasSkillDoc := false
	topLevels := make(map[string]struct{})
	for _, entry := range archive.File {
		rawName := strings.ReplaceAll(entry.Name, "\\", "/")
		if strings.HasPrefix(rawName, "/") {
			return nil, fmt.Errorf("unsafe absolute skill ZIP path %q", entry.Name)
		}
		name := strings.Trim(rawName, "/")
		if name == "" || strings.HasPrefix(name, "__MACOSX/") || name == "__MACOSX" {
			continue
		}
		parts := strings.Split(name, "/")
		for _, part := range parts {
			if part == "" || part == "." || part == ".." || filepath.VolumeName(part) != "" {
				return nil, fmt.Errorf("unsafe skill ZIP path %q", entry.Name)
			}
		}
		if len(parts) == 1 {
			if !entry.FileInfo().IsDir() && isSkillMarkdownDocFileName(parts[0]) {
				rootHasSkillDoc = true
			}
			continue
		}
		topLevels[parts[0]] = struct{}{}
	}

	dirs := make([]string, 0, len(topLevels)+1)
	if rootHasSkillDoc && directoryHasSkillDoc(destinationRoot) {
		dirs = append(dirs, destinationRoot)
	}
	tops := make([]string, 0, len(topLevels))
	for top := range topLevels {
		tops = append(tops, top)
	}
	sort.Strings(tops)
	for _, top := range tops {
		dir := filepath.Join(destinationRoot, top)
		if directoryHasSkillDoc(dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs, nil
}

func (a *App) InstallSkill(name, description, skillType, value, location, projectPath, toolName string) (retErr error) {
	if a == nil {
		return fmt.Errorf("app not initialized")
	}
	if a.skillExecutor != nil {
		a.skillExecutor.suspendStatusOverlayPersistence()
		defer a.skillExecutor.resumeStatusOverlayPersistence()
	}
	a.installMutex.Lock()
	defer a.installMutex.Unlock()
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("skill name required")
	}
	if err := recoverLegacySkillCompensationsForPrefixes(name, func() error { return a.refreshSkillIndexesAfterMutationChecked(name) }, "legacy_gui_skill_add", "legacy_gui_skill_delete", "legacy_gui_skill_install"); err != nil {
		return err
	}
	if err := a.recoverLegacyMarketplaceCompensations(); err != nil {
		return err
	}
	// Legacy recovery must precede admission so a corrupt rollback record gets
	// its bounded retry accounting and can become needs_review. Both recovery
	// helpers are fail-closed on an unreadable queue, and this check remains
	// before any new package, metadata, or settings write.
	if err := ensureSkillEvolutionMutationAdmission(a, name); err != nil {
		return err
	}
	locationKind := normalizeSkillInstallLocationKind(location)
	if !locationKind.IsUser() && !locationKind.IsProject() {
		return fmt.Errorf("skill install location must be user or project")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if locationKind.IsProject() && projectPath == "" {
		projectPath = normalizeProjectSessionPath(a.GetCurrentProjectPath())
	}
	if locationKind.IsProject() && projectPath == "" {
		return fmt.Errorf("project path required")
	}
	policyOwnerID := a.defaultManualPolicyOwnerID()
	if locationKind.IsProject() {
		policyOwnerID = projectSessionOwnerID(projectPath)
	}
	if err := a.ensureWorkflowAllowsRemoteToolCallForOwner(policyOwnerID, "manage_skill", map[string]interface{}{"action": "install", "name": name, "type": skillType, "location": location, "project_path": projectPath, "tool": toolName}); err != nil {
		return err
	}
	skillKind := normalizeSkillTypeKind(skillType)
	// Address/plugin installs are idempotent when both the legacy metadata
	// entry and the enabledPlugins setting already match. Return a structured
	// skipped result before touching marketplace/settings or creating durable
	// compensation state.
	if locationKind.IsUser() && skillKind.IsAddress() && a.legacyAddressInstallAlreadyCurrent(name, description, skillType, value, toolName) {
		a.recordLegacySkillResult("install", name, LegacySkillInstallResult{
			OK: true, State: "skipped", CleanupStatus: "clear", RollbackComplete: true, FailureReason: "already_current",
		})
		return nil
	}
	// 1. Validate
	if locationKind.IsProject() && skillKind.IsAddress() {
		return fmt.Errorf("project installation only supports zip/rar files")
	}
	// For zip validation, we need to know if value is a path or filename
	var fullPath string
	var installScanReport *skill.ScanReport
	var installScanReports *skillZipInstallScanResult
	var zipSnapshotPath string
	if skillKind.IsZip() {
		fullPath = resolveLegacySkillPackagePath(value, a.GetSkillsDir(toolName))
		snapshot, cleanup, err := snapshotSkillZipForInstall(fullPath)
		if err != nil {
			return err
		}
		defer cleanup()
		fullPath = snapshot
		zipSnapshotPath = snapshot
		if err := a.validateSkillZip(fullPath); err != nil {
			return err
		}
		report, err := a.scanSkillZipBeforeInstallDetailed(fullPath, name, description)
		if err != nil {
			return err
		}
		installScanReports = report
		if report != nil {
			installScanReport = report.HighestReport
		}
	}
	configDirName := getToolConfigDirName(toolName)
	if skillKind.IsZip() {
		// The legacy GUI path cannot yet atomically commit directory contents,
		// metadata.json and scan cache as one durable transaction. Reject an
		// overwrite before touching the destination; new-directory installs
		// remain available for manual confirmation.
		if locationKind.IsUser() {
			home := a.GetUserHomeDir()
			if strings.TrimSpace(home) == "" {
				return fmt.Errorf("user home directory is unavailable")
			}
			if err := ensureSkillZipDoesNotOverwriteExisting(fullPath, filepath.Join(home, configDirName, "skills")); err != nil {
				return err
			}
		} else if locationKind.IsProject() {
			if err := ensureSkillZipDoesNotOverwriteExisting(fullPath, filepath.Join(projectPath, configDirName, "skills")); err != nil {
				return err
			}
		}
	}
	var installedSkillDirs []string
	// InstallSkill has historically composed directory extraction/settings
	// mutation with addSkillLocked's independent metadata transaction. Create
	// an outer durable record before either side effect so a crash cannot leave
	// an extracted directory or plugin setting without a recovery plan.
	installRequestID := fmt.Sprintf("legacy_gui_skill_install_%d", time.Now().UnixNano())
	installRecord := skill.NewEvolutionCompensationRecord(installRequestID, name, "legacy_gui_skill_install", "", nil, false, nil, "legacy_skill_install")
	installRecord.FinalAuditKind = skill.KindFromEventName("skill:legacy_install_committed")
	installRecord.TransactionState = "prepared"
	installRecord.CleanupStatus = "pending"
	var installDestinationRoot string
	if skillKind.IsZip() {
		if locationKind.IsUser() {
			installDestinationRoot = filepath.Join(a.GetUserHomeDir(), configDirName, "skills")
		} else if locationKind.IsProject() {
			installDestinationRoot = filepath.Join(projectPath, configDirName, "skills")
		}
	}
	// User installs touch both the configured desktop data directory and the
	// tool's home directory; project installs add a third root. There is no
	// single safe filesystem scope for this legacy adapter, so ownership is
	// restricted by the dedicated action prefix and each durable path is still
	// validated by the compensation reader.
	// addSkillLocked always owns the shared legacy metadata registry, including
	// project installs; snapshot that exact path rather than deriving a project
	// local path that the inner transaction will never write.
	installMetadataPath := filepath.Join(a.GetSkillsDir(toolName), "metadata.json")
	installMetadataBefore, installMetadataExists := []byte(nil), false
	if before, readErr := os.ReadFile(installMetadataPath); readErr == nil {
		installMetadataBefore, installMetadataExists = append([]byte(nil), before...), true
	} else if !os.IsNotExist(readErr) {
		return fmt.Errorf("snapshot install metadata: %w", readErr)
	}
	fileSnapshots := []skill.EvolutionFileSnapshot{{Path: installMetadataPath, BackupB64: base64.StdEncoding.EncodeToString(installMetadataBefore), Exists: installMetadataExists}}
	// Plugin installation mutates settings before metadata registration. Include
	// that pre-image in the same durable record so recovery does not depend on a
	// process-local defer.
	var settingsPath string
	var settingsBefore []byte
	settingsExisted := false
	var marketplaceSettingsPath string
	var marketplaceSettingsData []byte
	marketplaceSettingsChanged := false
	if locationKind.IsUser() && skillKind.IsAddress() {
		home := a.GetUserHomeDir()
		if strings.TrimSpace(home) == "" {
			return fmt.Errorf("user home directory is unavailable")
		}
		// Prepare the marketplace mutation before the outer compensation is
		// persisted, but defer the actual write until after that durable boundary.
		// This keeps marketplace registration and plugin enablement in the same
		// rollback scope instead of committing a nested settings transaction that
		// could survive a later metadata/index failure.
		var prepErr error
		var preparedBefore []byte
		var preparedExisted bool
		marketplaceSettingsPath, preparedBefore, preparedExisted, marketplaceSettingsData, marketplaceSettingsChanged, prepErr = a.prepareDefaultMarketplaceSettings()
		if prepErr != nil {
			return prepErr
		}
		// Reuse the exact pre-image read by prepareDefaultMarketplaceSettings for
		// the outer snapshot. A second independent read would widen the race
		// window and could restore an image that never preceded the prepared write.
		settingsPath = marketplaceSettingsPath
		settingsBefore = append([]byte(nil), preparedBefore...)
		settingsExisted = preparedExisted
		fileSnapshots = append(fileSnapshots, skill.EvolutionFileSnapshot{Path: settingsPath, BackupB64: base64.StdEncoding.EncodeToString(settingsBefore), Exists: settingsExisted})
	}
	if skillKind.IsZip() && installDestinationRoot != "" {
		created, pathErr := legacySkillInstallCreatedPaths(fullPath, installDestinationRoot)
		if pathErr != nil {
			return pathErr
		}
		installRecord.SetCreatedDirectories(created)
	}
	if skillKind.IsZip() && zipSnapshotPath != "" {
		// The archive snapshot is an input staging artifact. Record it in both
		// cleanup directions so a crash before extraction or after commit cannot
		// leak a temporary ZIP outside the process lifetime. The normal defer is
		// only an in-process fast path; durable recovery owns the crash boundary.
		installRecord.SetRollbackCleanupPaths([]string{zipSnapshotPath})
		installRecord.SetPostCommitCleanupPaths([]string{zipSnapshotPath})
		// addSkillLocked publishes a metadata-registry package copy after the
		// archive has been extracted. Reserve its deterministic destination in
		// the outer record as well; otherwise an outer audit failure could remove
		// the extracted directory while leaving the inner package orphaned.
		packagePath := filepath.Join(a.GetSkillsDir(toolName), filepath.Base(zipSnapshotPath))
		if _, statErr := os.Lstat(packagePath); statErr == nil {
			return fmt.Errorf("legacy Skill package destination already exists: %s", filepath.Base(packagePath))
		} else if !os.IsNotExist(statErr) {
			return fmt.Errorf("inspect legacy Skill package destination: %w", statErr)
		}
		created := append([]string(nil), installRecord.CreatedDirs...)
		created = append(created, packagePath)
		installRecord.SetCreatedDirectories(created)
	}
	installRecord.SetFileSnapshots(fileSnapshots)
	installRecordPersisted := false
	installCommitted := false
	// Publish a structured result for callers that opt into
	// InstallSkillDetailed. The legacy Wails method keeps its error-only
	// signature, but every transaction outcome is still classified using the
	// same state axes as SkillCommitter.
	defer func() {
		result := LegacySkillInstallResult{
			OK:               retErr == nil,
			State:            strings.TrimSpace(installRecord.TransactionState),
			CleanupStatus:    strings.TrimSpace(installRecord.CleanupStatus),
			RequestID:        installRequestID,
			RollbackComplete: retErr == nil,
		}
		if result.State == "" {
			result.State = "rolled_back"
		}
		if result.CleanupStatus == "" {
			result.CleanupStatus = "clear"
		}
		if retErr != nil {
			if result.State == "prepared" {
				result.State = "rolled_back"
			}
			result.RollbackComplete = result.State == "rolled_back" && !strings.Contains(strings.ToLower(retErr.Error()), "rollback incomplete")
			result.FailureReason = retErr.Error()
			var committedErr *legacySkillCommitError
			if errors.As(retErr, &committedErr) && committedErr.committed {
				result.OK = false
				result.State = "committed"
				// A legacy cleanup hook may exhaust its bounded retry budget in
				// process (for example when a locked file prevents queue removal).
				// Preserve the durable terminal state instead of flattening it back
				// to pending in the compatibility result.
				result.CleanupStatus = strings.TrimSpace(installRecord.CleanupStatus)
				if result.CleanupStatus == "" || result.CleanupStatus == "clear" {
					result.CleanupStatus = "pending"
				}
				result.RollbackComplete = true
			}
		} else {
			result.OK = true
			result.State = "committed"
			result.CleanupStatus = "clear"
		}
		a.recordLegacySkillResult("install", name, result)
	}()
	installCleanup := func() error {
		if !installRecordPersisted {
			return nil
		}
		if installCommitted {
			// Remove only explicitly registered post-commit artifacts before
			// clearing the durable record. Clearing first would lose the recovery
			// plan if the process crashed between queue deletion and artifact
			// cleanup (notably the temporary ZIP snapshot used by legacy installs).
			if err := skill.CleanupCommittedEvolutionCompensation(installRecord); err != nil {
				if markErr := skill.MarkEvolutionCompensationCleanupFailure(&installRecord, err); markErr != nil {
					return fmt.Errorf("persist install cleanup state: %w", markErr)
				}
				return err
			}
			if err := a.clearLegacySkillCompensation(installRecord.RequestID, installRecord.Skill, installRecord.Action); err != nil {
				if markErr := skill.MarkEvolutionCompensationCleanupFailure(&installRecord, err); markErr != nil {
					return fmt.Errorf("persist install cleanup state: %w", markErr)
				}
				return err
			}
			installRecordPersisted = false
			return nil
		}
		// Restore authoritative files/directories first. The checked index is
		// rebuilt explicitly below so this rollback path has one observable index
		// attempt and can retain the durable record when that attempt fails.
		if err := skill.RestoreEvolutionCompensation(installRecord, nil, nil); err != nil {
			installRecord.LastError = err.Error()
			installRecord.TransactionState = "audit_pending"
			installRecord.CleanupStatus = "pending"
			if stateErr := skill.MarkEvolutionCompensationRollbackFailure(&installRecord, err); stateErr != nil {
				return fmt.Errorf("install rollback failed: %v; persist compensation: %w", err, stateErr)
			}
			return err
		}
		// The outer record owns extracted directories and the metadata/settings
		// pre-images. Rebuild the checked routing index after restoring those
		// authoritative inputs; otherwise a failed install could remain routable
		// through a stale index even though its files were rolled back.
		if err := a.refreshSkillIndexesAfterMutationChecked(name); err != nil {
			installRecord.LastError = err.Error()
			installRecord.TransactionState = "audit_pending"
			installRecord.CleanupStatus = "pending"
			if stateErr := skill.MarkEvolutionCompensationRollbackFailure(&installRecord, err); stateErr != nil {
				return fmt.Errorf("restore install index failed: %v; persist compensation: %w", err, stateErr)
			}
			return err
		}
		if err := a.clearLegacySkillCompensation(installRecord.RequestID, installRecord.Skill, installRecord.Action); err != nil {
			installRecord.LastError = err.Error()
			installRecord.TransactionState = "rolled_back"
			installRecord.CleanupStatus = "pending"
			if stateErr := skill.MarkEvolutionCompensationRollbackFailure(&installRecord, err); stateErr != nil {
				return fmt.Errorf("clear install compensation failed: %v; persist compensation: %w", err, stateErr)
			}
			return err
		}
		installRecordPersisted = false
		return nil
	}
	if err := skill.PersistEvolutionCompensation(installRecord); err != nil {
		return fmt.Errorf("persist legacy Skill install compensation: %w", err)
	}
	installRecordPersisted = true
	defer func() {
		if retErr != nil && installRecordPersisted && !installCommitted {
			if err := installCleanup(); err != nil {
				retErr = fmt.Errorf("%v; install rollback incomplete: %w", retErr, err)
			}
		}
	}()
	markInstallCommitted := func() error {
		if err := skill.RecordEvolutionEventStrict("skill:legacy_install_committed", map[string]string{
			"skill": name, "action": "legacy_gui_skill_install", "decision": "applied", "request_id": installRequestID,
			"attempt": "1", "config_revision": skillEvolutionConfigRevision(a), "schema_version": "2", "evidence_mode": "none",
		}, "desktop"); err != nil {
			return fmt.Errorf("legacy Skill install final audit: %w", err)
		}
		// The outer install business boundary is crossed at final audit. Set the
		// flag before persisting state so a failure to update the queue cannot
		// trigger a destructive rollback of an already-audited inner metadata
		// transaction.
		installCommitted = true
		installRecord.TransactionState = "committed"
		installRecord.CleanupStatus = "pending"
		installRecord.FailureReason = "post_commit_cleanup_pending"
		if err := skill.ReplaceEvolutionCompensation(installRecord); err != nil {
			return &legacySkillCommitError{err: fmt.Errorf("legacy Skill install commit state persist failed: %w", err), committed: true}
		}
		return installCleanup()
	}
	persistInstallAuditPending := func(cause error) error {
		// The outer transaction has not crossed its business boundary when the
		// final audit or checked-index step fails. Keep it audit-pending so the
		// deferred rollback restores directory/settings/metadata pre-images.
		installCommitted = false
		installRecord.TransactionState = "audit_pending"
		installRecord.CleanupStatus = "pending"
		installRecord.FailureReason = "outer_install_audit_or_index_failed"
		if cause != nil {
			installRecord.LastError = cause.Error()
		}
		if err := skill.ReplaceEvolutionCompensation(installRecord); err != nil {
			return fmt.Errorf("persist committed install compensation: %w", err)
		}
		return fmt.Errorf("audit-pending-install")
	}
	// 2. Install to Tool
	// Settings restoration is owned by the durable outer compensation record
	// (FileSnapshots). Do not perform a second best-effort process-local restore
	// here: an ignored write/remove error could leave settings divergent while
	// the queue is incorrectly cleared. installCleanup restores the snapshot and
	// retains the record whenever that checked restore cannot be proven.
	if locationKind.IsUser() {
		if skillKind.IsAddress() {
			// Skill ID installation
			if !normalizeRemoteToolNameKind(toolName).IsClaude() {
				return fmt.Errorf("skill ID installation is currently only supported for Claude")
			}
			// Ensure default marketplaces are registered
			if marketplaceSettingsChanged {
				if err := a.applyDefaultMarketplaceSettingsLocked(marketplaceSettingsPath, marketplaceSettingsData); err != nil {
					return fmt.Errorf("ensure default marketplaces: %w", err)
				}
			}
			// Enable plugin in ~/.claude/settings.json
			home := a.GetUserHomeDir()
			if strings.TrimSpace(home) == "" {
				return fmt.Errorf("user home directory is unavailable")
			}
			settingsFile := filepath.Join(home, ".claude", "settings.json")
			var settings map[string]interface{}
			if data, err := os.ReadFile(settingsFile); err == nil {
				if err := json.Unmarshal(data, &settings); err != nil {
					return fmt.Errorf("decode plugin settings: %w", err)
				}
				if settings == nil {
					return fmt.Errorf("decode plugin settings: top-level JSON must be an object")
				}
			} else if os.IsNotExist(err) {
				settings = make(map[string]interface{})
			} else {
				return fmt.Errorf("read plugin settings: %w", err)
			}
			enabledPlugins, ok := settings["enabledPlugins"].(map[string]interface{})
			if !ok {
				if _, exists := settings["enabledPlugins"]; exists {
					return fmt.Errorf("decode plugin settings: enabledPlugins must be an object")
				}
				enabledPlugins = make(map[string]interface{})
			}
			enabledPlugins[value] = true
			settings["enabledPlugins"] = enabledPlugins
			data, err := json.MarshalIndent(settings, "", "  ")
			if err != nil {
				return fmt.Errorf("failed to marshal settings: %v", err)
			}
			if err := a.writeLegacySkillFile(settingsFile, data); err != nil {
				return fmt.Errorf("failed to write settings: %v", err)
			}
			// Capture the published image before any later metadata/index/audit
			// step can fail. Recovery compares this digest before restoring so a
			// concurrent settings writer is never overwritten by a stale pre-image.
			if installRecordPersisted {
				postSettings, readErr := os.ReadFile(settingsFile)
				if readErr != nil {
					return fmt.Errorf("snapshot published plugin settings: %w", readErr)
				}
				if err := installRecord.SetFileSnapshotPostImage(settingsFile, postSettings, true); err != nil {
					return fmt.Errorf("record published plugin settings: %w", err)
				}
				if err := skill.ReplaceEvolutionCompensation(installRecord); err != nil {
					return fmt.Errorf("persist published plugin settings fence: %w", err)
				}
			}
			a.log(fmt.Sprintf("Plugin %s enabled in settings.json", value))
		} else {
			// Unzip to ~/.<tool>/skills
			home := a.GetUserHomeDir()
			if strings.TrimSpace(home) == "" {
				return fmt.Errorf("user home directory is unavailable")
			}
			destDir := filepath.Join(home, configDirName, "skills")
			// Re-check the destination after the durable record has been
			// prepared. This closes the common race where another writer populated
			// an initially empty skills directory during validation.
			if err := ensureSkillZipDoesNotOverwriteExisting(fullPath, destDir); err != nil {
				return fmt.Errorf("recheck skill ZIP destination: %w", err)
			}
			_, destinationStatErr := os.Stat(destDir)
			destinationExisted := destinationStatErr == nil
			beforeDirs := installedSkillDirSet(destDir)
			a.emitSkillInstallProgress(name, "installing", "Installing approved skill package.", installScanReport)
			if err := a.unzip(fullPath, destDir); err != nil {
				return fmt.Errorf("unzip failed: %v", err)
			}
			for _, dir := range newlyInstalledSkillDirs(destDir, beforeDirs) {
				// A pre-existing empty destination can legitimately receive
				// root-level package files. It is not transaction-owned as a whole;
				// the durable CreatedDirs plan tracks those individual files.
				if destinationExisted && filepath.Clean(dir) == filepath.Clean(destDir) {
					continue
				}
				installedSkillDirs = append(installedSkillDirs, dir)
			}
			created := append([]string(nil), installedSkillDirs...)
			for _, existing := range installRecord.CreatedDirs {
				created = append(created, existing)
			}
			installRecord.SetCreatedDirectories(created)
			if err := skill.ReplaceEvolutionCompensation(installRecord); err != nil {
				return fmt.Errorf("persist extracted Skill compensation: %w", err)
			}
			cacheDirs, cacheDirsErr := legacySkillInstallScanCacheDirs(fullPath, destDir)
			if cacheDirsErr != nil {
				return cacheDirsErr
			}
			if err := writeSkillScanCacheForInstalledZipDirs(name, description, cacheDirs, installScanReport, installScanReports); err != nil {
				return fmt.Errorf("write skill scan cache: %w", err)
			}
		}
	} else if locationKind.IsProject() {
		destDir := filepath.Join(projectPath, configDirName, "skills")
		if err := ensureSkillZipDoesNotOverwriteExisting(fullPath, destDir); err != nil {
			return fmt.Errorf("recheck skill ZIP destination: %w", err)
		}
		_, destinationStatErr := os.Stat(destDir)
		destinationExisted := destinationStatErr == nil
		beforeDirs := installedSkillDirSet(destDir)
		a.emitSkillInstallProgress(name, "installing", "Installing approved skill package.", installScanReport)
		if err := a.unzip(fullPath, destDir); err != nil {
			return fmt.Errorf("unzip failed: %v", err)
		}
		for _, dir := range newlyInstalledSkillDirs(destDir, beforeDirs) {
			if destinationExisted && filepath.Clean(dir) == filepath.Clean(destDir) {
				continue
			}
			installedSkillDirs = append(installedSkillDirs, dir)
		}
		created := append([]string(nil), installedSkillDirs...)
		for _, existing := range installRecord.CreatedDirs {
			created = append(created, existing)
		}
		installRecord.SetCreatedDirectories(created)
		if err := skill.ReplaceEvolutionCompensation(installRecord); err != nil {
			return fmt.Errorf("persist extracted Skill compensation: %w", err)
		}
		cacheDirs, cacheDirsErr := legacySkillInstallScanCacheDirs(fullPath, destDir)
		if cacheDirsErr != nil {
			return cacheDirsErr
		}
		if err := writeSkillScanCacheForInstalledZipDirs(name, description, cacheDirs, installScanReport, installScanReports); err != nil {
			return fmt.Errorf("write skill scan cache: %w", err)
		}
	}
	// 3. Add to App List
	addSkillValue := value
	if zipSnapshotPath != "" {
		addSkillValue = zipSnapshotPath
	}
	if err := a.addSkillLockedWithRecord(name, description, skillType, addSkillValue, toolName, &installRecord); err != nil {
		var committedErr *legacySkillCommitError
		if errors.As(err, &committedErr) && committedErr.committed {
			// The inner metadata/package transaction is already audited. Preserve
			// the published pair and close the outer durable record as a committed
			// but cleanup-pending result instead of restoring the pre-image.
			if indexErr := a.refreshSkillIndexesAfterMutationChecked(name); indexErr != nil {
				pendingErr := persistInstallAuditPending(indexErr)
				return fmt.Errorf("%v; refresh Skill index after inner commit: %v; %v", err, indexErr, pendingErr)
			}
			if commitErr := markInstallCommitted(); commitErr != nil {
				// The inner metadata/package transaction is already audited. Preserve
				// the published pair and leave the outer record committed/pending so
				// recovery only retries cleanup; never restore the old metadata here.
				if installCommitted {
					// Final audit succeeded and only committed-state persistence or
					// cleanup failed. Preserve the audited result and keep settings.
					return &legacySkillCommitError{err: fmt.Errorf("%v; outer install cleanup: %w", err, commitErr), committed: true, requestID: installRecord.RequestID, cleanupStatus: installRecord.CleanupStatus}
				}
				pendingErr := persistInstallAuditPending(commitErr)
				return fmt.Errorf("%v; %v; %v", err, commitErr, pendingErr)
			}
			return err
		} else {
			if cleanupErr := cleanupImportedSkillDirs(installedSkillDirs); cleanupErr != nil {
				return fmt.Errorf("%v; %w", err, cleanupErr)
			}
		}
		return err
	}
	// addSkillLockedWithRecord has now published the metadata registry and
	// package copy. Persist a post-image digest before the checked index and
	// final audit; rollback will refuse to overwrite a concurrent metadata
	// mutation that occurred after this transaction's write.
	if installRecordPersisted {
		postMetadata, readErr := os.ReadFile(installMetadataPath)
		if readErr != nil {
			return fmt.Errorf("snapshot published install metadata: %w", readErr)
		}
		if err := installRecord.SetFileSnapshotPostImage(installMetadataPath, postMetadata, true); err != nil {
			return fmt.Errorf("record published install metadata: %w", err)
		}
		if err := skill.ReplaceEvolutionCompensation(installRecord); err != nil {
			return fmt.Errorf("persist published install metadata fence: %w", err)
		}
	}
	// The legacy metadata writer has a separate transaction and does not publish
	// the checked routing index. Treat index refresh as an explicit outer step;
	// its failure is handled by the durable install rollback above.
	if err := a.refreshSkillIndexesAfterMutationChecked(name); err != nil {
		return fmt.Errorf("refresh Skill index after legacy install: %w", err)
	}
	if err := markInstallCommitted(); err != nil {
		if installCommitted {
			return &legacySkillCommitError{err: fmt.Errorf("legacy Skill install committed but cleanup failed: %w", err), committed: true, requestID: installRecord.RequestID, cleanupStatus: installRecord.CleanupStatus}
		}
		// Final-audit failure has not crossed the business commit boundary.
		// Return a normal error so the deferred outer compensation restores
		// extracted directories, metadata and settings instead of reporting a
		// false committed result.
		return err
	}
	a.emitSkillInstallProgress(name, "done", "Skill installed successfully.", installScanReport)
	return nil
}

func snapshotSkillZipForInstall(src string) (string, func(), error) {
	srcFile, err := os.Open(src)
	if err != nil {
		return "", func() {}, fmt.Errorf("open skill zip: %w", err)
	}
	defer srcFile.Close()

	// Keep the snapshot isolated while preserving the caller's basename. The
	// legacy metadata registry stores filepath.Base(value); a random CreateTemp
	// basename would make an identical retry look like a different package.
	tmpDir, err := os.MkdirTemp("", "maclaw-skill-install-*")
	if err != nil {
		return "", func() {}, fmt.Errorf("create skill zip snapshot directory: %w", err)
	}
	base := filepath.Base(src)
	if base == "." || base == string(filepath.Separator) || strings.TrimSpace(base) == "" {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("invalid skill zip filename")
	}
	tmpPath := filepath.Join(tmpDir, base)
	tmp, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("create skill zip snapshot: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }
	if _, err := io.Copy(tmp, srcFile); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("copy skill zip snapshot: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("sync skill zip snapshot: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("close skill zip snapshot: %w", err)
	}
	return tmpPath, cleanup, nil
}

func (a *App) DeleteSkill(name, toolName string) (retErr error) {
	if a == nil {
		return fmt.Errorf("app not initialized")
	}
	if a.skillExecutor != nil {
		a.skillExecutor.suspendStatusOverlayPersistence()
		defer a.skillExecutor.resumeStatusOverlayPersistence()
	}
	a.installMutex.Lock()
	defer a.installMutex.Unlock()
	noChange := false
	defer func() {
		if noChange {
			a.recordLegacySkillResult("delete", name, LegacySkillInstallResult{OK: true, State: "skipped", CleanupStatus: "clear", RollbackComplete: true, FailureReason: "no_change"})
			return
		}
		a.recordLegacySkillResult("delete", name, legacySkillResultFromError("delete", name, retErr))
	}()
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("skill name required")
	}
	if err := recoverLegacySkillCompensationsForPrefixes(name, func() error { return a.refreshSkillIndexesAfterMutationChecked(name) }, "legacy_gui_skill_add", "legacy_gui_skill_delete", "legacy_gui_skill_install"); err != nil {
		return err
	}
	if err := a.ensureWorkflowAllowsRemoteToolCall("manage_skill", map[string]interface{}{"action": "uninstall", "name": name, "tool": toolName}); err != nil {
		return err
	}
	// Prevent deletion of the hardcoded skill
	if name == "Claude Official Documentation Skill Package" {
		return fmt.Errorf("cannot delete system skill package")
	}
	skillsDir := a.GetSkillsDir(toolName)
	metadataPath := filepath.Join(skillsDir, "metadata.json")
	var skills []corelib.Skill
	var originalMetadata []byte
	metadataExists := false
	if data, err := os.ReadFile(metadataPath); err == nil {
		originalMetadata, metadataExists = append([]byte(nil), data...), true
		if err := json.Unmarshal(data, &skills); err != nil {
			return fmt.Errorf("decode skill metadata: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read skill metadata: %w", err)
	}
	var newSkills []corelib.Skill
	foundSkill := false
	type deletedPackage struct {
		original string
		staged   string
		moved    bool
	}
	var deleted []deletedPackage
	for _, s := range skills {
		if s.Name == name {
			foundSkill = true
			if normalizeSkillTypeKind(s.Type).IsZip() {
				packagePath := resolveLegacySkillPackagePath(s.Value, skillsDir)
				if _, err := os.Stat(packagePath); err == nil {
					stage, stageErr := os.CreateTemp(filepath.Dir(packagePath), ".skill-delete-*")
					if stageErr != nil {
						return fmt.Errorf("stage skill package deletion: %w", stageErr)
					}
					stagePath := stage.Name()
					if closeErr := stage.Close(); closeErr != nil {
						_ = os.Remove(stagePath)
						return fmt.Errorf("stage skill package deletion: %w", closeErr)
					}
					_ = os.Remove(stagePath)
					// Only allocate the quarantine path here. The durable intent is
					// persisted below before the first rename crosses a destructive
					// filesystem boundary.
					deleted = append(deleted, deletedPackage{original: packagePath, staged: stagePath})
				} else if !os.IsNotExist(err) {
					return fmt.Errorf("inspect skill package: %w", err)
				}
			}
		} else {
			newSkills = append(newSkills, s)
		}
	}
	if !foundSkill {
		noChange = true
		return nil
	}
	data, err := json.MarshalIndent(newSkills, "", "  ")
	if err != nil {
		return err
	}
	requestID := fmt.Sprintf("legacy_gui_skill_delete_%d", time.Now().UnixNano())
	record := skill.NewEvolutionCompensationRecord(requestID, name, "legacy_gui_skill_delete", "", nil, false, nil, "legacy_skill_delete")
	record.FinalAuditKind = skill.KindFromEventName("skill:legacy_deleted")
	record.TransactionState = "prepared"
	record.CleanupStatus = "pending"
	record.SetRecoveryScope(skillsDir)
	record.SetFileSnapshots([]skill.EvolutionFileSnapshot{{Path: metadataPath, BackupB64: base64.StdEncoding.EncodeToString(originalMetadata), Exists: metadataExists}})
	moves := make([]skill.EvolutionDirectoryMove, 0, len(deleted))
	for _, item := range deleted {
		moves = append(moves, skill.EvolutionDirectoryMove{OriginalPath: item.original, BackupPath: item.staged, HadPrevious: true})
	}
	record.SetDirectoryMoves(moves)
	if err := skill.PersistEvolutionCompensation(record); err != nil {
		for _, item := range deleted {
			_ = os.Remove(item.staged)
		}
		return fmt.Errorf("persist legacy Skill delete compensation: %w", err)
	}
	restoreOrQueue := func(cause error) error {
		if restoreErr := skill.RestoreEvolutionCompensation(record, nil, nil); restoreErr != nil {
			record.TransactionState = "audit_pending"
			record.CleanupStatus = "pending"
			record.LastError = fmt.Sprintf("%v; restore: %v", cause, restoreErr)
			if stateErr := skill.MarkEvolutionCompensationRollbackFailure(&record, restoreErr); stateErr != nil {
				return fmt.Errorf("%v; legacy Skill delete rollback state persist failed: %w", cause, stateErr)
			}
			return fmt.Errorf("%v; legacy Skill delete rollback incomplete", cause)
		}
		// The routing index is derived state but still a publication boundary.
		// Restore authoritative metadata/package inputs first, then rebuild the
		// checked index before clearing the durable compensation record. Clearing
		// first would make a second index failure unrecoverable after restart.
		if indexErr := a.refreshSkillIndexesAfterMutationChecked(name); indexErr != nil {
			record.TransactionState = "audit_pending"
			record.CleanupStatus = "pending"
			record.LastError = fmt.Sprintf("%v; restore index: %v", cause, indexErr)
			if stateErr := skill.MarkEvolutionCompensationRollbackFailure(&record, indexErr); stateErr != nil {
				return fmt.Errorf("%v; legacy Skill delete index rollback state persist failed: %w", cause, stateErr)
			}
			return fmt.Errorf("%v; legacy Skill delete index rollback incomplete: %v", cause, indexErr)
		}
		if clearErr := a.clearLegacySkillCompensation(record.RequestID, record.Skill, record.Action); clearErr != nil {
			record.TransactionState = "rolled_back"
			record.CleanupStatus = "pending"
			record.LastError = clearErr.Error()
			if stateErr := skill.MarkEvolutionCompensationRollbackFailure(&record, clearErr); stateErr != nil {
				return fmt.Errorf("%v; clear compensation state persist failed: %w", cause, stateErr)
			}
			return fmt.Errorf("%v; clear compensation: %v", cause, clearErr)
		}
		return cause
	}
	for i := range deleted {
		if err := skill.RetryDirectoryRename(deleted[i].original, deleted[i].staged); err != nil {
			return restoreOrQueue(fmt.Errorf("stage skill package deletion: %w", err))
		}
		deleted[i].moved = true
		moves[i].Moved = true
		record.SetDirectoryMoves(moves)
		if err := skill.ReplaceEvolutionCompensation(record); err != nil {
			return restoreOrQueue(fmt.Errorf("persist delete move compensation: %w", err))
		}
	}
	if err := atomicWriteFile(metadataPath, data); err != nil {
		return restoreOrQueue(fmt.Errorf("write skill metadata: %w", err))
	}
	// Publish the checked routing index only after metadata/package deletion is
	// staged. If publication fails, restore both authoritative inputs and then
	// refresh the index from the restored state via restoreOrQueue.
	if err := a.refreshSkillIndexesAfterMutationChecked(name); err != nil {
		return restoreOrQueue(fmt.Errorf("refresh Skill index: %w", err))
	}
	if err := skill.RecordEvolutionEventStrict("skill:legacy_deleted", map[string]string{
		"skill": name, "action": "legacy_gui_skill_delete", "decision": "applied", "request_id": requestID,
		"attempt": "1", "config_revision": skillEvolutionConfigRevision(a), "schema_version": "2", "evidence_mode": "none",
	}, "desktop"); err != nil {
		return restoreOrQueue(fmt.Errorf("legacy Skill final audit: %w", err))
	}
	record.TransactionState = "committed"
	record.CleanupStatus = "pending"
	record.FailureReason = "post_commit_cleanup_pending"
	record.SetPostCommitCleanupPaths(func() []string {
		paths := make([]string, 0, len(deleted))
		for _, item := range deleted {
			paths = append(paths, item.staged)
		}
		return paths
	}())
	if err := skill.ReplaceEvolutionCompensation(record); err != nil {
		return &legacySkillCommitError{err: fmt.Errorf("legacy Skill delete committed but compensation update failed: %w", err), committed: true, requestID: record.RequestID, cleanupStatus: record.CleanupStatus}
	}
	for _, item := range deleted {
		if err := os.Remove(item.staged); err != nil && !os.IsNotExist(err) {
			if markErr := skill.MarkEvolutionCompensationCleanupFailure(&record, err); markErr != nil {
				return &legacySkillCommitError{err: fmt.Errorf("legacy Skill metadata committed but cleanup state could not persist: %w", markErr), committed: true, cleanupStatus: record.CleanupStatus, requestID: record.RequestID}
			}
			return &legacySkillCommitError{err: fmt.Errorf("legacy Skill metadata committed but package cleanup failed: %w", err), committed: true, cleanupStatus: record.CleanupStatus}
		}
	}
	if err := a.clearLegacySkillCompensation(record.RequestID, record.Skill, record.Action); err != nil {
		if markErr := skill.MarkEvolutionCompensationCleanupFailure(&record, err); markErr != nil {
			return &legacySkillCommitError{err: fmt.Errorf("legacy Skill delete cleanup state could not persist: %w", markErr), committed: true, cleanupStatus: record.CleanupStatus, requestID: record.RequestID}
		}
		return &legacySkillCommitError{err: fmt.Errorf("legacy Skill delete compensation cleanup failed: %w", err), committed: true, cleanupStatus: record.CleanupStatus}
	}
	if a.skillExecutor != nil {
		a.skillExecutor.invalidateSkillCache()
	} else if a.cachedSkillScanner != nil {
		a.cachedSkillScanner.Invalidate()
	}
	return nil
}

// Translation logic
var translations = map[string]map[string]string{
	"Show AI assistant button": {
		"zh-Hans": "\u663e\u793a AI \u52a9\u624b\u6309\u94ae",
		"zh-Hant": "\u986f\u793a AI \u52a9\u624b\u6309\u9215",
		"mn":      "AI \u0442\u0443\u0441\u043b\u0430\u0445 \u0442\u043e\u0432\u0447\u0438\u0439\u0433 \u0445\u0430\u0440\u0443\u0443\u043b\u0430\u0445",
	},
	"Service Redeem": {
		"zh-Hans": "\u670d\u52a1\u5151\u6362",
		"zh-Hant": "\u670d\u52d9\u5151\u63db",
		"mn":      "\u04ae\u0439\u043b\u0447\u0438\u043b\u0433\u044d\u044d \u0438\u0434\u044d\u0432\u0445\u0436\u04af\u04af\u043b\u044d\u0445",
	},
	"Security": {
		"zh-Hans": "\u5b89\u5168",
		"zh-Hant": "\u5b89\u5168",
		"mn":      "\u0410\u044e\u0443\u043b\u0433\u04af\u0439 \u0431\u0430\u0439\u0434\u0430\u043b",
	},
	"New version %s is available. Open About to download the update.": {
		"zh-Hans": "\u53d1\u73b0\u65b0\u7248\u672c %s\uff0c\u53ef\u524d\u5f80\u5173\u4e8e\u9875\u9762\u4e0b\u8f7d\u66f4\u65b0\u3002",
		"zh-Hant": "\u767c\u73fe\u65b0\u7248\u672c %s\uff0c\u53ef\u524d\u5f80\u95dc\u65bc\u9801\u9762\u4e0b\u8f09\u66f4\u65b0\u3002",
		"mn":      "\u0428\u0438\u043d\u044d \u0445\u0443\u0432\u0438\u043b\u0431\u0430\u0440 %s \u0431\u0430\u0439\u043d\u0430. \u0428\u0438\u043d\u044d\u0447\u043b\u044d\u043b\u0438\u0439\u0433 \u0422\u0443\u0445\u0430\u0439 \u0445\u0443\u0443\u0434\u0441\u0430\u0430\u0441 \u0442\u0430\u0442\u043d\u0430 \u0443\u0443.",
	},
}

func (a *App) tr(key string, args ...interface{}) string {
	lang := normalizeAppLanguageKind(a.CurrentLanguage).TranslationTag()
	var format string
	if dict, ok := translations[key]; ok {
		if val, ok := dict[lang]; ok {
			format = val
		}
	}
	if format == "" {
		format = key
	}
	if len(args) > 0 {
		return fmt.Sprintf(format, args...)
	}
	return format
}
func (a *App) OpenSystemUrl(url string) error {
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "darwin":
		a.log("Opening URL on macOS: " + url)
		cmd = exec.Command("open", url)
	case "windows":
		a.log("Opening URL on Windows: " + url)
		// Escape & to ^& for cmd.exe
		escapedUrl := strings.ReplaceAll(url, "&", "^&")
		cmdExe := os.Getenv("ComSpec")
		if cmdExe == "" {
			if sysroot := os.Getenv("SystemRoot"); sysroot != "" {
				cmdExe = filepath.Join(sysroot, "System32", "cmd.exe")
			} else {
				cmdExe = `C:\Windows\System32\cmd.exe`
			}
		}
		cmd = exec.Command(cmdExe, "/c", "start", "", escapedUrl)
		hideCommandWindow(cmd)
	case "linux":
		cmd = exec.Command("xdg-open", url)
	default:
		return fmt.Errorf("unsupported platform")
	}
	return cmd.Start()
}

// PingSkillHub tests whether a SkillHUB URL is reachable.
// Returns a JSON-friendly struct with online status and latency.
func (a *App) PingSkillHub(url string) map[string]interface{} {
	result := map[string]interface{}{
		"url":    url,
		"online": false,
		"ms":     0,
		"error":  "",
	}
	if strings.TrimSpace(url) == "" {
		result["error"] = "empty URL"
		return result
	}
	target := strings.TrimRight(strings.TrimSpace(url), "/")
	start := time.Now()
	client := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		result["error"] = err.Error()
		return result
	}
	req.Header.Set("User-Agent", "MaClaw/1.0")
	resp, err := client.Do(req)
	elapsed := time.Since(start).Milliseconds()
	result["ms"] = elapsed
	if err != nil {
		result["error"] = err.Error()
		return result
	}
	defer resp.Body.Close()
	// Any response (2xx, 3xx, 4xx) means the server is reachable
	if resp.StatusCode < 500 {
		result["online"] = true
	} else {
		result["error"] = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return result
}

// ValidateSkillHub probes a SkillHub/ClawHub URL and reports the detected API flavor.
// Return shape: {"type": "standard"|"clawhub"|"clawhub_mirror"|"unsupported", "reason": "..."}.
func (a *App) ValidateSkillHub(rawURL string) map[string]interface{} {
	result := map[string]interface{}{
		"type":   "unsupported",
		"reason": "",
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		result["reason"] = "URL \u4e0d\u80fd\u4e3a\u7a7a"
		return result
	}

	base := strings.TrimRight(rawURL, "/")
	client := &http.Client{Timeout: 8 * time.Second}

	// Probe 1: ClawSkillHub / skillhub.space list API: /api/skills?search=test&limit=1
	if probeSkillHubSpace(client, base) {
		result["type"] = "skillhub_space"
		result["reason"] = "Connected to ClawSkillHub API (skillhub.space format)"
		return result
	}

	// Probe 2: standard Hub search API: /api/v1/skills/search?q=test
	if hubType := probeStandardHub(client, base); hubType {
		result["type"] = "standard"
		result["reason"] = "Connected to standard SkillHub API"
		return result
	}

	// Probe 3: ClawHub mirror stats API: /api/stats
	if hubType := probeClawHubMirror(client, base); hubType {
		result["type"] = "clawhub_mirror"
		result["reason"] = "Connected to ClawHub mirror API (topclawhubskills.com format)"
		return result
	}

	// Probe 4: ClawHub item list API: /api/v1/skills
	if hubType := probeClawHub(client, base); hubType {
		result["type"] = "clawhub"
		result["reason"] = "Connected to ClawHub API (clawhub.ai format)"
		return result
	}

	// Fallback: if the base URL itself is reachable, report it as a generic mirror.
	if resp, err := client.Get(base); err == nil {
		resp.Body.Close()
		if resp.StatusCode < 400 {
			result["type"] = "mirror"
			result["reason"] = "Site is reachable, but it was not identified as a standard SkillHub API"
			return result
		}
	}

	result["reason"] = "Not identified as a usable SkillHub or ClawHub API"
	return result
}

// probeSkillHubSpace checks the skillhub.space/clawskillhub.com API flavor.
// GET /api/skills?search=test&limit=1 returns a JSON array of skill summaries.
func probeSkillHubSpace(client *http.Client, base string) bool {
	endpoint := base + "/api/skills?search=test&limit=1"
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "MaClaw/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	// Expected response shape: [{"id":..., "slug":..., "owner":...}, ...].
	var items []json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return false
	}
	return true
}

// probeStandardHub checks the standard Hub skill search API.
func probeStandardHub(client *http.Client, base string) bool {
	endpoint := base + "/api/v1/skills/search?q=test"
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "MaClaw/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	// Expected response shape: an object containing a "skills" field.
	var body map[string]json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false
	}
	_, hasSkills := body["skills"]
	return hasSkills
}

// probeClawHubMirror checks the topclawhubskills.com mirror API.
func probeClawHubMirror(client *http.Client, base string) bool {
	endpoint := base + "/api/stats"
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "MaClaw/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false
	}
	// Expected response shape: {"ok": true, "total_skills": ...}.
	if ok, _ := body["ok"].(bool); ok {
		if _, has := body["total_skills"]; has {
			return true
		}
	}
	return false
}

// probeClawHub checks the clawhub.ai list API.
func probeClawHub(client *http.Client, base string) bool {
	endpoint := base + "/api/v1/skills"
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "MaClaw/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var body map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false
	}
	// Expected response shape: {"items": [...], "nextCursor": ...}.
	_, hasItems := body["items"]
	return hasItems
}
