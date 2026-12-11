package agentservice

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/chatcard"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

type Config struct {
	DataRoot         string
	TokenSecret      string
	TokenTTL         time.Duration
	CredentialPepper string
	// StoreBackend selects the durable control-plane repository when store is
	// nil. "file" (or empty) preserves the historical JSON backend; "sqlite"
	// gives message/run/outbox lifecycle operations one ACID database boundary.
	StoreBackend string
	// RuntimeModules is the single composition-root registry for transport-
	// neutral Agent modules shared by GUI, srv, and future hosts.
	RuntimeModules []agentruntime.Module
	// RuntimeMetricsTenantLimit bounds tenant-hash time series exposed by the
	// shared Runtime collector. Zero uses the collector's conservative default.
	RuntimeMetricsTenantLimit int
	// RuntimeRateLimitRate is the per-tenant Agent turn admission rate in
	// tokens/second. A non-positive value disables burst limiting (the default,
	// preserving historical behavior for embedders).
	RuntimeRateLimitRate float64
	// RuntimeRateLimitBurst is the maximum number of immediately admitted
	// turns per tenant. Zero derives a one-turn burst when rate limiting is
	// enabled.
	RuntimeRateLimitBurst int
	// RuntimeRateLimitTenantLimit bounds in-memory limiter buckets. Tenants
	// beyond the bound are accounted for but fail open; zero uses a default.
	RuntimeRateLimitTenantLimit int
	// RequireAtomicLifecycle rejects caller-supplied stores that cannot commit
	// run state and its durable outbox through RunLifecycleTransactionStore.
	// Headless production hosts should enable this; it remains opt-in for
	// embedders while legacy custom stores migrate. When false, a store that
	// lacks the contract still starts, but NewService logs that lifecycle
	// persistence is best_effort.
	RequireAtomicLifecycle bool
	// DistributedRateLimiter optionally supplies cross-process tenant admission
	// enforcement. The local token bucket remains the offline fallback; when
	// this port is configured it is authoritative for the request.
	DistributedRateLimiter DistributedRateLimiter
}

// DistributedRateLimiter is the narrow host port for deployments that need
// tenant fairness across multiple service instances. Implementations must be
// atomic for a single tenant key and return a retry duration when denied.
type DistributedRateLimiter interface {
	Allow(context.Context, string) (allowed bool, retryAfter time.Duration, err error)
}

type Service struct {
	store               Store
	records             RecordStore
	dynamicOperations   DynamicOperationLedger
	dynamicCapabilities DynamicCapabilityContractRegistry
	runEvents           RunEventStore
	dynamicSemanticMu   sync.Mutex
	dynamicSemantic     *DynamicSemanticRoutingResources
	executor            Executor
	runtime             agentruntime.Runtime
	runtimeModules      *agentruntime.ModuleRegistry
	runtimeHost         agentruntime.HostCapabilities
	metrics             *agentruntime.RuntimeMetrics
	rateLimiter         *agentruntime.TenantTokenBucket
	distributedLimiter  DistributedRateLimiter
	metricsMu           sync.Mutex
	tokens              *TokenManager
	dataRoot            string
	credentialPepper    string
	now                 func() time.Time

	// SkillSourceFilter returns the allowed skill sources for a given principal.
	// nil means all sources are allowed. Set by MaClawSrv at initialization
	// to integrate with the skill source control system.
	SkillSourceFilter func(tenantID, userID string) []string

	// registry is the capability vocabulary shared by the dynamic capability
	// publisher and the planner catalog. Set by ConfigureDynamicSemanticRouting
	// so that vendor-declared external (x:) capabilities registered at publish
	// time are visible to the catalog that the planner reads. A single shared
	// instance is required: the publisher registers x: capabilities into this
	// registry and PublishWithCoverage validates provider provisions against
	// it, so a separate registry would make every declared x: capability an
	// "unknown capability" and break dynamic routing. The publisher is
	// constructed from this field (see NewHTTPServerWithError) to guarantee
	// the two never diverge.
	//
	// Guarded by dynamicSemanticMu, like dynamicSemantic: hosts may construct
	// the publisher from a request-goroutine while routing is being configured.
	registry *coretool.CapabilityRegistry

	// chatCards is the durable interaction record. Nil keeps the older ask path.
	chatCards *chatcard.Store
	// chatCardObserver re-reads the current task when a person says they
	// finished a handoff. Nil means verification cannot claim evidence.
	chatCardObserver ChatCardObserver
	// chatCardBeforeFinish, when set by a test, fails the delivery after the
	// continuation has run and before its result is committed.
	chatCardBeforeFinish func() error
	chatCardMu           sync.Mutex
	chatCardCancel       context.CancelFunc

	// AssistantMessageMetadataHook lets the hosting server attach runtime
	// capability metadata after an assistant response is produced.
	AssistantMessageMetadataHook func(ctx context.Context, p Principal, inst Instance, sess Session, run Run, msg Message, cfg corelib.AppConfig) map[string]string

	// ResumeExecutionHooks supplies the desktop reply slot for a run continued
	// after a process restart. That continuation is not an HTTP turn, so
	// without this hook the turn has nowhere to attach a screenshot or a
	// delivered file. ask is the person's original message, not the restart
	// notice, so a request for a picture is still a request for a picture.
	ResumeExecutionHooks func(p Principal, inst Instance, ask string) (
		func(context.Context) context.Context,
		func(context.Context, *Run, *Message, error),
	)
	// ResumeHold is taken before a restarted turn is admitted and released
	// when that turn finishes. The scheduler lease ended with the cancelled
	// executor, so without this hold the next interval starts a second turn.
	ResumeHold func(run Run) (release func())

	// CommitmentWakeupHandler executes one claimed durable wakeup. Hosts that
	// own external executors (for example MaClawSrv's long-job watcher) install
	// this hook; the service only owns claiming, retry, and audit state.
	CommitmentWakeupHandler func(ctx context.Context, commitment Commitment, wakeup Wakeup) error

	// CommitmentNotificationDeliverer is the out-of-band transport for a
	// commitment notification whose triggering turn was not posted through a
	// person-connected endpoint: a wakeup recovery, a schedule fire, or a
	// reminder has no chat response waiting for it, and the durable session
	// record alone reaches nobody. Turns admitted through a client (their
	// replies already travel the reply/delivery path) are not offered here.
	// Called after the session record is ensured; an error retries the row,
	// so the implementation must be idempotent on n.ID.
	CommitmentNotificationDeliverer func(ctx context.Context, n NotificationOutbox, c Commitment, sendToUser string) error

	// RestartNoticeDeliverer publishes the one line the person sees when a
	// restart interrupts a task and the task continues by itself. The
	// session record the service writes is a receipt nobody reads; the
	// chat is the hub's say channel, so without this the person sees
	// nothing until the continued task finally reports. Hosts install this
	// hook; a failed delivery is logged and never stops the continuation.
	// attempt is the continuation count of this run, so a later restart of
	// the same run is a new line and not a repeat of the first one.
	RestartNoticeDeliverer func(ctx context.Context, run Run, attempt int, text string) error

	// CommitmentControlHandler mirrors a successful user control command into
	// host-owned executors. MaClawSrv uses it to pause/resume/delete the durable
	// scheduler row behind a timer commitment. It is best-effort after the
	// authoritative commitment write; the executor must also read the projection
	// before firing.
	CommitmentControlHandler func(ctx context.Context, commitment Commitment, action string) error

	runMu       sync.Mutex
	runningRuns map[string]context.CancelFunc
	draining    atomic.Bool
	drainCond   *sync.Cond
	// runToolSuccess counts successful tool.result events per in-memory run.
	// The count is runtime-observed fact: it powers the generic inference-level
	// verification evidence for hosts that have no richer measurement hook.
	// Entries are deleted when the run's terminal commitment projection happens.
	runToolSuccess sync.Map
	// runDownloadedFacts holds host-measured download lines per in-memory run.
	// The text comes from the download tool implementation itself after the
	// file hit disk with a measured byte count — it is host-observed fact, not
	// model narrative, so it qualifies as a download_verified direct fact.
	runDownloadedFacts sync.Map
	// runArtifactFacts holds host-measured write_file success lines per run,
	// sharing runDownloadedFactsMu for the same slice-append serialization.
	runArtifactFacts sync.Map
	// runProbeFacts holds graded verification-probe facts per run. Unlike the
	// download/artifact string pools these entries are already structured
	// VerificationFact values because GradeProbeResult owns their polarity.
	runProbeFacts sync.Map
	// runDownloadedFactsMu serializes append/read of the per-run fact slices:
	// concurrent tool.result events and the terminal reader would otherwise
	// race on the shared slice header.
	runDownloadedFactsMu sync.Mutex
	// supplements carries mid-run supplementary instructions per run, keyed by
	// run id. It shares runMu with runningRuns: the loop drains a run's queue
	// while an HTTP handler may be appending to the very same run.
	//
	// Deliberately in-process instead of durably stored: a run lives only as
	// long as this process holds it, so a queue that outlived the process would
	// hold input that can no longer be delivered. Supplement text is never
	// written to logs or tables, which is also why it is not persisted.
	supplements *runSupplements
	// pauses holds a run at its next step boundary (see run_pause.go).
	pauses           runPauses
	activeRequests   sync.WaitGroup
	closed           bool
	idempotencyMu    sync.Mutex
	idempotencyLocks map[string]*idempotencyLock
	// userConfigMu is the commit lock for a user's app config. A user-visible
	// save and a Hub/admin save both take it around the read, merge, store
	// write, and config file write. The user-visible path copies
	// desktop_bot_capabilities from the row read under this lock, so an admin
	// replacement or clear that landed after the user's earlier snapshot is
	// the value that remains.
	userConfigMu sync.Mutex
	// inflightMu guards the side-effect calls dispatched and not yet returned.
	// They are their own rows, not fields of the run row.
	inflightMu     sync.Mutex
	inflightLoaded bool
	inflight       map[string]RestartInFlight
	// restartResumeClaims singleflights admission of an interrupted run while
	// restart recovery or an explicit user resume is preparing its continuation.
	// The durable checkpoint is still the crash boundary; this map closes the
	// same-process race before that checkpoint write can be observed.
	restartResumeClaims sync.Map
	// commitmentWatchdogStop stops the durable lease reconciler. It is separate
	// from request cancellation because lease expiry is control-plane work even
	// when no user request is active.
	commitmentWatchdogStop chan struct{}
	closeOnce              sync.Once
	closeErr               error
	// skillInstallTxnMu serializes local Skill directory transactions and
	// protects the service-owned cross-restart compensation journal.
	skillInstallTxnMu sync.Mutex
	// skillInstallRecoveryBlocked is fail-closed state set when AgentService
	// startup cannot prove that its durable directory compensation queue has
	// been recovered. Reads remain available, but imports/updates are refused
	// until a later admission check clears the condition.
	skillInstallRecoveryBlocked bool
	// skillDirectoryRename is the filesystem boundary used by Skill imports.
	// Production uses the retrying compensation primitive; tests may inject a
	// deterministic failure at a specific batch step to verify all-or-nothing
	// rollback semantics.
	skillDirectoryRename func(oldPath, newPath string) error
	// skillPostCommitCleanup is a test seam for validating the distinct
	// committed-but-cleanup-pending outcome. Production leaves it nil and uses
	// the normal idempotent backup cleanup in the importer.
	skillPostCommitCleanup func() error
}

func (s *Service) beginRequest() error {
	if s == nil {
		return ErrServiceClosed
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.closed {
		return ErrServiceClosed
	}
	s.activeRequests.Add(1)
	return nil
}

// idempotencyLock is a small keyed mutex used to make client session/message
// keys atomic without serializing unrelated principals or sessions.
type idempotencyLock struct {
	mu   sync.Mutex
	refs int
}

func (s *Service) lockIdempotency(key string) func() {
	key = strings.TrimSpace(key)
	if s == nil || key == "" {
		return func() {}
	}
	s.idempotencyMu.Lock()
	if s.idempotencyLocks == nil {
		s.idempotencyLocks = make(map[string]*idempotencyLock)
	}
	lock := s.idempotencyLocks[key]
	if lock == nil {
		lock = &idempotencyLock{}
		s.idempotencyLocks[key] = lock
	}
	lock.refs++
	s.idempotencyMu.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		s.idempotencyMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(s.idempotencyLocks, key)
		}
		s.idempotencyMu.Unlock()
	}
}

func idempotencyKey(parts ...string) string {
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return strings.Join(parts, "\x00")
}

// correlationMetadata copies the transport-neutral correlation id into
// durable run metadata. The id is already validated by agentruntime, so it is
// safe to expose to GUI/srv/TUI clients and to use when joining audit/events.
func correlationMetadata(ctx context.Context) map[string]string {
	metadata := make(map[string]string, 4)
	if id := agentruntime.CorrelationID(ctx); id != "" {
		metadata["request_id"] = id
	}
	if id := agentruntime.TraceID(ctx); id != "" {
		metadata["trace_id"] = id
	}
	if id := agentruntime.SpanID(ctx); id != "" {
		metadata["span_id"] = id
	}
	if id := agentruntime.RunSpanID(ctx); id != "" {
		metadata["run_span_id"] = id
	}
	if len(metadata) == 0 {
		return nil
	}
	return metadata
}

func mergeCorrelationMetadata(ctx context.Context, metadata map[string]string) map[string]string {
	id := agentruntime.CorrelationID(ctx)
	traceID := agentruntime.TraceID(ctx)
	spanID := agentruntime.SpanID(ctx)
	runSpanID := agentruntime.RunSpanID(ctx)
	if id == "" && traceID == "" && spanID == "" && runSpanID == "" {
		return metadata
	}
	out := make(map[string]string, len(metadata)+4)
	for key, value := range metadata {
		out[key] = value
	}
	if _, exists := out["request_id"]; !exists {
		if id != "" {
			out["request_id"] = id
		}
	}
	if _, exists := out["trace_id"]; !exists && traceID != "" {
		out["trace_id"] = traceID
	}
	if _, exists := out["span_id"]; !exists && spanID != "" {
		out["span_id"] = spanID
	}
	if _, exists := out["run_span_id"]; !exists && runSpanID != "" {
		out["run_span_id"] = runSpanID
	}
	return out
}

type serviceResourceOpen struct {
	name string
	open func() (interface{}, error)
}

func openServiceResources(resources []serviceResourceOpen) ([]interface{}, error) {
	opened := make([]interface{}, len(resources))
	errs := make([]error, len(resources))
	limit := make(chan struct{}, 4)
	var wait sync.WaitGroup
	for i := range resources {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			limit <- struct{}{}
			defer func() { <-limit }()
			opened[index], errs[index] = resources[index].open()
		}(i)
	}
	wait.Wait()
	for i, err := range errs {
		if err == nil {
			continue
		}
		for _, resource := range opened {
			if closer, ok := resource.(interface{ Close() error }); ok {
				_ = closer.Close()
			}
		}
		return nil, fmt.Errorf("%s: %w", resources[i].name, err)
	}
	return opened, nil
}

// monotonicServiceClock gives persisted records a strictly increasing local
// timestamp even on platforms whose wall clock resolution is coarser than one
// admission turn. Parent/thread recovery and audit ordering depend on that
// ordering; the adjustment is at most one nanosecond per same-tick write.
func monotonicServiceClock(base func() time.Time) func() time.Time {
	if base == nil {
		base = time.Now
	}
	var mu sync.Mutex
	var last time.Time
	return func() time.Time {
		now := base()
		mu.Lock()
		if !now.After(last) {
			now = last.Add(time.Nanosecond)
		}
		last = now
		mu.Unlock()
		return now
	}
}

func NewService(cfg Config, store Store, executor Executor) (*Service, error) {
	if strings.TrimSpace(cfg.DataRoot) == "" {
		return nil, fmt.Errorf("data root is required")
	}
	useFileStores := store == nil
	ownedStore := false
	if store == nil {
		switch strings.ToLower(strings.TrimSpace(cfg.StoreBackend)) {
		case "", "file", "json":
			fileStore, err := NewFileStore(filepath.Join(cfg.DataRoot, "state", "store.json"))
			if err != nil {
				return nil, fmt.Errorf("create file store: %w", err)
			}
			store = fileStore
			ownedStore = true
		case "sqlite":
			sqliteStore, err := NewSQLiteStore(filepath.Join(cfg.DataRoot, "state", "service.db"))
			if err != nil {
				return nil, fmt.Errorf("create sqlite store: %w", err)
			}
			store = sqliteStore
			ownedStore = true
		default:
			return nil, fmt.Errorf("unsupported store backend %q (want file or sqlite)", cfg.StoreBackend)
		}
	}
	if _, ok := store.(RunLifecycleTransactionStore); !ok {
		if cfg.RequireAtomicLifecycle {
			if ownedStore {
				if closer, closeOK := store.(interface{ Close() error }); closeOK {
					_ = closer.Close()
				}
			}
			return nil, fmt.Errorf("atomic lifecycle store is required; %T does not implement RunLifecycleTransactionStore", store)
		}
		log.Printf("[agentservice] store %T does not implement RunLifecycleTransactionStore; run lifecycle persistence is best_effort", store)
	}
	closeOwnedStore := func() {
		if !ownedStore {
			return
		}
		if closer, ok := store.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	}
	if executor == nil {
		executor = EchoExecutor{}
	}
	runtimeModules, err := agentruntime.RegisterBuiltinModules(cfg.RuntimeModules...)
	if err != nil {
		closeOwnedStore()
		return nil, fmt.Errorf("create runtime module registry: %w", err)
	}
	if err := secureMkdirAll(cfg.DataRoot); err != nil {
		closeOwnedStore()
		return nil, fmt.Errorf("create data root: %w", err)
	}
	var records RecordStore
	var dynamicOperations DynamicOperationLedger
	var dynamicCapabilities DynamicCapabilityContractRegistry
	var runEvents RunEventStore
	runEventsOwned := false
	// Every resource below is created by this constructor and must be released
	// if a later dependency fails. The supplied Store remains caller-owned;
	// only an internally-created backend is closed here. When a Store also owns
	// the event outbox (FileStore/SQLiteStore), close it once via runEvents and
	// skip the duplicate store close.
	cleanupInitialized := func() {
		if closer, ok := records.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		if closer, ok := dynamicOperations.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		if closer, ok := dynamicCapabilities.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		if runEventsOwned {
			if closer, ok := runEvents.(interface{ Close() error }); ok {
				_ = closer.Close()
			}
		}
		if ownedStore {
			if !runEventsOwned {
				if closer, ok := store.(interface{ Close() error }); ok {
					_ = closer.Close()
				}
			}
		}
	}
	if useFileStores {
		resources := []serviceResourceOpen{
			{name: "create record store", open: func() (interface{}, error) {
				return NewSQLiteRecordStore(filepath.Join(cfg.DataRoot, "records", "records.db"))
			}},
			{name: "create dynamic operation ledger", open: func() (interface{}, error) {
				return NewSQLiteDynamicOperationLedger(filepath.Join(cfg.DataRoot, "operations", "dynamic_operations.db"))
			}},
			{name: "create dynamic capability registry", open: func() (interface{}, error) {
				return NewSQLiteDynamicCapabilityRegistry(filepath.Join(cfg.DataRoot, "capabilities", "dynamic_contracts.db"))
			}},
		}
		_, storeOwnsEvents := store.(RunEventStore)
		if !storeOwnsEvents {
			resources = append(resources, serviceResourceOpen{name: "create run event store", open: func() (interface{}, error) {
				return NewSQLiteRunEventStore(filepath.Join(cfg.DataRoot, "events", "run_events.db"))
			}})
		}
		opened, openErr := openServiceResources(resources)
		if openErr != nil {
			closeOwnedStore()
			return nil, openErr
		}
		records = opened[0].(RecordStore)
		dynamicOperations = opened[1].(DynamicOperationLedger)
		dynamicCapabilities = opened[2].(DynamicCapabilityContractRegistry)
		// The built-in file backend (FileStore) keeps the run outbox in the
		// same SQLite database as messages and runs. Keep a SQLite fallback
		// for custom file-backed stores supplied by embedders that do not
		// implement RunEventStore.
		if storeOwnsEvents {
			runEvents = store.(RunEventStore)
		} else {
			runEvents = opened[3].(RunEventStore)
		}
		runEventsOwned = true
	} else {
		records = NewMemoryRecordStore()
		dynamicOperations = NewMemoryDynamicOperationLedger()
		dynamicCapabilities = NewDynamicCapabilityRegistry()
		// A Store that also owns RunEventStore is the preferred composition:
		// message/run lifecycle and its outbox then share one repository lock
		// (and, for the built-in file backend, one SQLite database). Custom
		// stores that have not migrated retain the standalone in-memory event
		// store.
		if eventStore, ok := store.(RunEventStore); ok {
			runEvents = eventStore
			runEventsOwned = ownedStore
		} else {
			runEvents = NewMemoryRunEventStore()
			runEventsOwned = true
		}
	}
	// A previous process may have crashed after dispatching a dynamic provider
	// but before it persisted a terminal receipt. Never automatically replay
	// such work: make the stale lease explicitly unknown for reconciliation.
	if _, err := dynamicOperations.ReconcileStaleRunning(time.Now().UTC(), DynamicOperationRunningLease); err != nil {
		cleanupInitialized()
		return nil, fmt.Errorf("reconcile dynamic operation ledger: %w", err)
	}
	service := &Service{store: store, records: records, dynamicOperations: dynamicOperations, dynamicCapabilities: dynamicCapabilities, runEvents: runEvents, executor: executor, runtime: NewRuntimeExecutorWithModules(executor, runtimeModules), runtimeModules: runtimeModules, runtimeHost: agentruntime.HeadlessHostCapabilities{}, metrics: agentruntime.NewRuntimeMetrics(cfg.RuntimeMetricsTenantLimit), rateLimiter: agentruntime.NewTenantTokenBucket(cfg.RuntimeRateLimitRate, cfg.RuntimeRateLimitBurst, cfg.RuntimeRateLimitTenantLimit), distributedLimiter: cfg.DistributedRateLimiter, tokens: NewTokenManager(cfg.TokenSecret, cfg.TokenTTL), dataRoot: cfg.DataRoot, credentialPepper: cfg.CredentialPepper, now: monotonicServiceClock(time.Now)}
	service.drainCond = sync.NewCond(&service.runMu)
	// Recover AgentService-owned directory transactions during startup, not
	// only immediately before a later import.  A pending/unreadable record is
	// retained as a fail-closed admission condition while read-only APIs remain
	// usable for diagnosis.
	if _, pending, recoverErr := service.recoverAgentSkillInstallCompensations(); recoverErr != nil || pending > 0 {
		service.skillInstallRecoveryBlocked = true
	}
	if n := service.reconcileOrphanRuns(); n > 0 {
		log.Printf("[agentservice] marked %d orphaned running run(s) interrupted at startup", n)
	}
	service.restoreStoredPauses()
	if setter, ok := executor.(interface{ SetDynamicOperationLedger(DynamicOperationLedger) }); ok {
		setter.SetDynamicOperationLedger(dynamicOperations)
	}
	if db, ok := store.(*SQLiteStore); ok && db != nil {
		if setter, ok := executor.(interface{ SetDesktopSteps(DesktopStepper) }); ok {
			setter.SetDesktopSteps(db)
		}
		if n, err := db.ReconcileCommitmentLeasesAtStartup(context.Background(), time.Now().UTC()); err != nil {
			log.Printf("[commitment] startup lease reconciliation failed: %v", err)
		} else if n > 0 {
			log.Printf("[commitment] marked %d in-progress commitment(s) unknown at startup", n)
		}
		// A duty parked on someone must say what it waits for. Rows written
		// before the projection existed kept the creation-time placeholder, so
		// the task list showed a wait and that placeholder at the same time.
		if n, err := db.RepairStaleNextAction(context.Background()); err != nil {
			log.Printf("[commitment] startup next action repair failed: %v", err)
		} else if n > 0 {
			log.Printf("[commitment] repaired %d parked commitment(s) with a stale next action line at startup", n)
		}
		service.commitmentWatchdogStop = make(chan struct{})
		go service.commitmentLeaseReconciler(db, service.commitmentWatchdogStop)
		// Notification rows are durable precisely for the crash-before-delivery
		// case, so drain them once at startup instead of waiting for the first
		// periodic tick.
		go service.processDueCommitmentNotifications(db)
	}
	return service, nil
}

// Close releases process-held resources (e.g. SQLite record store). Safe to call
// multiple times; hosts should call this when tearing down a Service instance.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.stopChatCardReconciler()
		var closeErrs []error
		collectCloseErr := func(err error) {
			if err != nil {
				closeErrs = append(closeErrs, err)
			}
		}
		if s.commitmentWatchdogStop != nil {
			close(s.commitmentWatchdogStop)
			s.commitmentWatchdogStop = nil
		}
		// Cancel live requests before closing durable stores so no executor
		// callback can race a store close during host shutdown.
		s.runMu.Lock()
		s.closed = true
		cancels := make([]context.CancelFunc, 0, len(s.runningRuns))
		for runID, cancel := range s.runningRuns {
			cancels = append(cancels, cancel)
			delete(s.runningRuns, runID)
		}
		s.runMu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		s.activeRequests.Wait()

		// Local MCP child processes are long-lived and owned by the runtime,
		// not by the request that started them (startLocal deliberately uses a
		// context detached from the caller's cancellation). Without this step,
		// every server that was ever left running would survive the host,
		// including the AutoStart=true servers EnsureReady brought up before
		// this was introduced. Stop them before the executor so no tool
		// callback can race a torn-down process during shutdown.
		//
		// Load-only on purpose: looking this up must not create an entry for
		// every Service that closes without ever touching MCP, because nothing
		// ever deletes them from the map.
		if rt, ok := mcpRuntimeForService(s); ok {
			rt.stopAllLocal()
		}

		// The executor owns process-scoped runtime resources (memory stores,
		// schedulers, SSH sessions). Keep this optional for lightweight test
		// executors and backwards-compatible embedders.
		if s.runtime != nil {
			collectCloseErr(s.runtime.Close())
		} else if c, ok := s.executor.(interface{ Close() error }); ok {
			collectCloseErr(c.Close())
		}
		for _, resource := range []interface{}{
			s.records, s.dynamicOperations, s.dynamicCapabilities, s.runEvents, s.distributedLimiter,
		} {
			if c, ok := resource.(interface{ Close() error }); ok {
				collectCloseErr(c.Close())
			}
		}
		// Custom control-plane stores are not required to implement
		// RunEventStore, so they are not necessarily present in the resource
		// list above. Close them here to avoid leaking database handles in
		// embedders. When the store also owns RunEventStore, runEvents points to
		// the same object and remains the single closer for that resource.
		if _, ownsEvents := s.store.(RunEventStore); !ownsEvents {
			if c, ok := s.store.(interface{ Close() error }); ok {
				collectCloseErr(c.Close())
			}
		}
		s.dynamicSemanticMu.Lock()
		semantic := s.dynamicSemantic
		s.dynamicSemantic = nil
		s.dynamicSemanticMu.Unlock()
		if semantic != nil {
			collectCloseErr(semantic.Close())
		}
		switch len(closeErrs) {
		case 0:
			s.closeErr = nil
		case 1:
			// Preserve the historical identity of a single close error for
			// callers that compare a sentinel directly; aggregate only when
			// multiple resources fail.
			s.closeErr = closeErrs[0]
		default:
			s.closeErr = errors.Join(closeErrs...)
		}
	})
	return s.closeErr
}

func (s *Service) DataRoot() string { return s.dataRoot }

// DynamicSemanticRegistry returns the capability vocabulary shared by the
// dynamic capability publisher and the planner catalog. It is non-nil only
// after ConfigureDynamicSemanticRouting has run. Hosts construct the publisher
// from this registry so vendor-declared external (x:) capabilities registered
// at publish time are visible to the catalog the planner reads.
func (s *Service) DynamicSemanticRegistry() *coretool.CapabilityRegistry {
	if s == nil {
		return nil
	}
	s.dynamicSemanticMu.Lock()
	defer s.dynamicSemanticMu.Unlock()
	return s.registry
}

// RuntimeMetrics exposes the shared, transport-neutral runtime counters. The
// returned collector is safe for concurrent updates and snapshots; callers
// must not mutate its internal state. A non-nil collector is always returned
// for a live Service, while a nil receiver yields nil for compatibility.
func (s *Service) RuntimeMetrics() *agentruntime.RuntimeMetrics {
	if s == nil {
		return nil
	}
	s.metricsMu.Lock()
	defer s.metricsMu.Unlock()
	if s.metrics == nil {
		// Keep custom/legacy Service literals safe. NewService initializes this
		// eagerly, but embedded tests may construct Service directly.
		s.metrics = agentruntime.NewRuntimeMetrics(0)
	}
	return s.metrics
}

// RuntimeRateLimiter exposes the shared per-tenant admission limiter for
// host diagnostics and tests. NewService always initializes it; a nil
// receiver or legacy Service literal gets a disabled limiter lazily.
func (s *Service) RuntimeRateLimiter() *agentruntime.TenantTokenBucket {
	if s == nil {
		return nil
	}
	s.metricsMu.Lock()
	defer s.metricsMu.Unlock()
	if s.rateLimiter == nil {
		s.rateLimiter = agentruntime.NewTenantTokenBucket(0, 0, 0)
	}
	return s.rateLimiter
}

// Runtime exposes the transport-neutral Agent contract. Hosts should use this
// facade for new integrations; existing service APIs remain source-compatible
// while their executor implementation is migrated behind RuntimeExecutor.
func (s *Service) Runtime() agentruntime.Runtime {
	if s == nil {
		return nil
	}
	if s.runtime != nil {
		return s.runtime
	}
	return NewRuntimeExecutorWithModules(s.executor, s.runtimeModules)
}

// SetRuntimeHostCapabilities injects the GUI or headless host surface used by
// new Runtime integrations. It is request-independent metadata; authorization
// remains the responsibility of the concrete host adapter.
func (s *Service) SetRuntimeHostCapabilities(host agentruntime.HostCapabilities) {
	if s == nil {
		return
	}
	s.runMu.Lock()
	s.runtimeHost = host
	s.runMu.Unlock()
}

func (s *Service) runtimeHostCapabilities() agentruntime.HostCapabilities {
	if s == nil {
		return nil
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	return s.runtimeHost
}

// UserDataRoot returns the isolated persistent data directory for one
// principal. Host-side integrations use it for per-user delivery cursors and
// must not place that state in the service-wide root.
func (s *Service) UserDataRoot(p Principal) string {
	if s == nil {
		return ""
	}
	return s.userDataRoot(p.TenantID, p.UserID)
}

func (s *Service) userRoot(tenantID, userID string) string {
	return filepath.Join(s.dataRoot, "tenants", slugID(tenantID), "users", slugID(userID))
}
func (s *Service) userDataRoot(tenantID, userID string) string {
	return filepath.Join(s.userRoot(tenantID, userID), "data")
}
func (s *Service) userConfigPath(tenantID, userID string) string {
	return filepath.Join(s.userRoot(tenantID, userID), "config", "app_config.json")
}

var (
	auditExportSecretKeyPattern    = auditExportSecretKeyRegexpPattern()
	safePathPart                   = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
	auditExportInlineSecretPattern = regexp.MustCompile(`(?i)(` + auditExportSecretKeyPattern + `)(\s*[:=]\s*)([^\s,;]+)`)
	auditExportBearerPattern       = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	auditExportJSONSecretPattern   = regexp.MustCompile(`(?i)("?(?:` + auditExportSecretKeyPattern + `)"?\s*:\s*)"[^"]*"`)
)

func slugID(v string) string { return safePathPart.ReplaceAllString(v, "_") }
func cloneMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// freezeRun detaches metadata before a run is handed to another goroutine
// or stored. The caller must still be the only writer of the source map.
// Later writes stay on the caller's map and do not race a reader of the
// frozen copy.
func freezeRun(run Run) Run {
	run.Metadata = cloneMap(run.Metadata)
	return run
}

func freezeMessage(msg Message) Message {
	msg.Metadata = cloneMap(msg.Metadata)
	return msg
}
func defaultString(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func laterTime(current *time.Time, candidate time.Time) *time.Time {
	if candidate.IsZero() {
		return current
	}
	if current == nil || candidate.After(*current) {
		next := candidate
		return &next
	}
	return current
}
