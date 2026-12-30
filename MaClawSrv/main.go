package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/logx"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
	cskill "github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/corelib/versioncheck"
	"github.com/RapidAI/CodeClaw/internal/servicehost"
)

var (
	serviceVersion = "dev"
	serviceCommit  = ""
	serviceBuiltAt = ""
)

// srvLogger is the production structured logger. It is initialized to a
// redacting stderr logger at declaration and replaced by
// configureServiceLogging once the log file is open. configureServiceLogging
// runs before ListenAndServe, so the goroutine serving requests observes the
// file logger via the goroutine-start happens-before edge. Note the log file
// handle is intentionally kept open for the process lifetime (no rotation
// support yet).
var srvLogger = logx.NewFromEnv(nil)

func srvLog() *slog.Logger {
	return srvLogger
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "model-serve" {
		if err := modelServeMain(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "site-experience" {
		os.Exit(siteExpMain(os.Args[2:], os.Stdout))
	}
	if len(os.Args) > 1 && os.Args[1] == "runs" {
		os.Exit(desktopRunsMain(os.Args[2:], os.Stdout))
	}
	if err := servicehost.Run("MaClawSrv", runServer); err != nil {
		log.Fatal(err)
	}
}

// bindServicePort claims the service's HTTP port. Startup calls it before
// anything durable happens: agentservice.NewService reconciles the runs a
// previous process left behind, so a second maclawsrv that opened the
// stores before it owned the port marked the live instance's in-flight runs
// as orphans and took their one-shot restart-resume claim before dying on
// "bind: address already in use" (2026-12-04: 430 restarts, every task lost
// with "interrupted by restart"). A process that cannot serve must fail
// here, before the store is opened.
func bindServicePort(addr string) (net.Listener, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", addr, err)
	}
	return listener, nil
}

// createServiceOnListener is the same ordering boundary when startup claimed
// the socket earlier: the service store is opened only after the port is owned.
func createServiceOnListener(cfg agentservice.Config, executor agentservice.Executor, listener net.Listener) (*agentservice.Service, error) {
	svc, err := agentservice.NewService(cfg, nil, executor)
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("create service: %w", err)
	}
	// The local intake decision model gets the first word on every message.
	// It watches by default: the head writes its verdict next to the remote
	// decision and the remote one still decides, until the shadow log says
	// the head is worth trusting.
	svc.SetLocalIntakeDecider(newSrvLocalIntakeDecider())
	return svc, nil
}

func runServer(ctx context.Context) error {
	dataRoot := defaultDataRoot()
	adminSecret := os.Getenv("MACLAW_ADMIN_SECRET")
	tokenSecret := os.Getenv("MACLAW_TOKEN_SECRET")
	if err := validateStartupSecrets(adminSecret, tokenSecret); err != nil {
		return fmt.Errorf("invalid security configuration: %w", err)
	}
	// Claim the listen port before anything durable happens. A second
	// maclawsrv on this host used to open the shared stores, reconcile the
	// live instance's in-flight runs as orphans, take their one-shot
	// restart-resume claim, and only then die on "bind: address already in
	// use" (2026-12-04: 430 restarts, every task lost with "interrupted by
	// restart"). Binding first means a process that cannot serve never
	// touches another process's work.
	addr := getenv("MACLAW_HTTP_ADDR", "127.0.0.1:18080")
	listener, err := bindServicePort(addr)
	if err != nil {
		return err
	}
	defer func() {
		_ = listener.Close()
	}()
	if err := configureServiceLogging(dataRoot); err != nil {
		return fmt.Errorf("configure logging: %w", err)
	}
	warnDesktopdMemoryConfig()
	if err := desktopbot.BindSpecFile(filepath.Join(dataRoot, "desktop-bot-specs.json")); err != nil {
		srvLog().Warn("desktop bot spec file", slog.String("error", err.Error()))
	}

	executor, err := buildCoreAgentExecutorFromEnv()
	if err != nil {
		return fmt.Errorf("invalid executor environment configuration: %w", err)
	}
	if err := validateLocalBashScope(executor); err != nil {
		return fmt.Errorf("invalid local bash configuration: %w", err)
	}
	credentialPepper := os.Getenv("MACLAW_CREDENTIAL_PEPPER")
	if err := validateCredentialPepper(credentialPepper); err != nil {
		return fmt.Errorf("invalid credential pepper configuration: %w", err)
	}
	runtimeRate, err := parseRuntimeRateLimitRate()
	if err != nil {
		return err
	}
	runtimeBurst, err := parseRuntimeRateLimitInt(runtimeRateLimitBurstEnv, 0, 1_000_000)
	if err != nil {
		return err
	}
	runtimeTenantLimit, err := parseRuntimeRateLimitInt(runtimeRateLimitTenantEnv, 0, 1_000_000)
	if err != nil {
		return err
	}
	runtimeShared, err := parseRuntimeRateLimitShared()
	if err != nil {
		return err
	}
	var distributedLimiter agentservice.DistributedRateLimiter
	if runtimeShared && runtimeRate > 0 {
		limiter, limiterErr := agentservice.NewSQLiteDistributedRateLimiter(filepath.Join(dataRoot, "runtime_rate_limit.db"), runtimeRate, runtimeBurst)
		if limiterErr != nil {
			return fmt.Errorf("shared runtime rate limiter: %w", limiterErr)
		}
		distributedLimiter = limiter
	}
	svc, err := createServiceOnListener(agentservice.Config{
		DataRoot:         dataRoot,
		TokenSecret:      tokenSecret,
		TokenTTL:         12 * time.Hour,
		CredentialPepper: credentialPepper,
		// The headless server uses the ACID repository so user message, run
		// state and durable runtime events cannot diverge across a crash or
		// concurrent retry. GUI/tests may continue selecting the JSON backend.
		StoreBackend:                getenv("MACLAW_STORE_BACKEND", "sqlite"),
		RequireAtomicLifecycle:      true,
		RuntimeRateLimitRate:        runtimeRate,
		RuntimeRateLimitBurst:       runtimeBurst,
		RuntimeRateLimitTenantLimit: runtimeTenantLimit,
		DistributedRateLimiter:      distributedLimiter,
		RuntimeModules:              srvDesktopRuntimeModules(),
	}, executor, listener)
	if err != nil {
		if closer, ok := distributedLimiter.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		return err
	}
	// The executor needs the service host so the agent loop can reach per-run
	// state (mid-run supplements) by run id, which only the ingress supplies.
	// Without it the hook stays off rather than inferring a run from
	// session-scoped state.
	executor.SetService(svc)
	// srv is a headless host: desktop/audio side effects are explicitly
	// unavailable while server-side capabilities remain discoverable.
	svc.SetRuntimeHostCapabilities(agentruntime.HeadlessHostCapabilities{Capabilities: map[string]bool{
		"sessions":          true,
		"http":              true,
		"bash":              executor.AllowLocalBash,
		"ssh":               executor.AllowDirectSSH,
		"ssh_file_transfer": executor.AllowSSHFileTransfer,
	}})
	// Every return path after service creation must release the executor and
	// durable stores. HTTPServer.Close is idempotent and is wired once the
	// transport is initialized below.
	var server *HTTPServer
	var knowledgeMgr *knowledgeStoreManager
	defer func() {
		if server != nil {
			server.Close()
		}
		if knowledgeMgr != nil {
			knowledgeMgr.Close()
		}
		_ = svc.Close()
	}()
	var semanticErr, kmErr error
	var storageWait sync.WaitGroup
	storageWait.Add(2)
	go func() {
		defer storageWait.Done()
		semanticErr = svc.PrepareDynamicSemanticRoutingResources()
	}()
	go func() {
		defer storageWait.Done()
		knowledgeMgr, kmErr = newKnowledgeStoreManager(dataRoot)
	}()
	storageWait.Wait()
	if semanticErr != nil {
		return semanticErr
	}
	if err := configureSrvDynamicSemanticRouting(svc); err != nil {
		return err
	}
	receiptWorker, err := startSrvDynamicEffectReceiptWorker(ctx, svc)
	if err != nil {
		return err
	}
	defer receiptWorker.Stop()
	startDesktopHandoffKeepalive(ctx)

	// Wire skill source control — three-level resolution (global/tenant/user).
	// Uses the same SourceControlService as the hub, backed by a file-based KVStore.
	skillSourceSvc := cskill.NewSourceControlService(newFileKVStore(filepath.Join(dataRoot, "skill_source_control.json")))
	wireSkillSourceFilter(svc, skillSourceSvc)

	// Initialize knowledge store (non-fatal: degrades to no-knowledge mode).
	if kmErr != nil {
		srvLog().Warn("knowledge initialization failed (non-fatal, knowledge features disabled)", slog.String("error", kmErr.Error()))
	} else {
		executor.SetKnowledgeStore(knowledgeMgr.AgentStore())
		// The cloud half of a bot's knowledge search. The other half is the
		// person's own computer, reached through the relay bridge; a bot
		// that talks to the person needs both, and each half says whether
		// it answered.
		localKnowledgeCloudSearch = func(ctx context.Context, tenantID, ownerID, query string, limit int) ([]knowledge.SearchResult, error) {
			store := knowledgeMgr.AgentStore()
			if store == nil {
				return nil, nil
			}
			return store.Search(ctx, knowledge.SearchOptions{
				Query:    query,
				TenantID: tenantID,
				OwnerID:  ownerID,
				Limit:    limit,
			})
		}
		srvLog().Info("knowledge initialized")
		// The cloud knowledge mirror: the notes the person's own computers
		// publish to the Hub are pulled into the library the bots search, so
		// a bot that cannot reach that computer still knows what it holds.
		knowledgeCloudSync := startKnowledgeCloudSync(svc, knowledgeMgr.Store())
		if knowledgeCloudSync != nil {
			defer knowledgeCloudSync.Stop()
		}
	}

	// Hub→local enterprise digital assets sync (per-user data dirs; non-fatal).
	enterpriseSync := startEnterpriseDigitalAssetSync(svc)
	if enterpriseSync != nil {
		defer enterpriseSync.Stop()
	}

	// Wire MCP tool provider — enables agent to discover and invoke MCP tools
	// registered via the REST API. Newly installed MCP servers take effect on
	// the next agent Execute() call without restart.
	executor.SetMCPToolProvider(agentservice.NewMCPToolBridge(svc))

	// Wire Skill tool provider — enables agent to list, search, and run Skills
	// installed via the REST API.
	executor.SetSkillToolProvider(agentservice.NewSkillToolBridge(svc))

	// The Hub writes the owner's search strategy into the account config, so
	// a bot searches with the engines the person chose in the MBot settings.
	desktopUserSearchStrategy = func(tenantID, userID string) (corelib.WebSearchStrategy, bool) {
		tenantID = strings.TrimSpace(tenantID)
		userID = strings.TrimSpace(userID)
		if tenantID == "" || userID == "" {
			return corelib.WebSearchStrategy{}, false
		}
		cfg, err := svc.GetRawUserConfig(ctx, agentservice.Principal{TenantID: tenantID, UserID: userID})
		if err != nil || cfg == nil {
			return corelib.WebSearchStrategy{}, false
		}
		return desktopStoredSearchStrategy(cfg.AppConfig)
	}

	server, err = NewHTTPServerWithError(svc, adminSecret, knowledgeMgr, skillSourceSvc)
	if err != nil {
		return fmt.Errorf("create HTTP server: %w", err)
	}
	server.SetCoreAgentExecutor(executor)
	server.StartCloudAgents(context.Background())
	server.enterpriseSync = enterpriseSync
	// Wire the admin database profile configuration API to the runtime executor
	// so profile CRUD/rotation hot-refreshes cached per-user managers.
	server.SetDatabaseProfileRuntime(executor, executor.DatabaseSecretResolver)
	server.SetMailboxSecretDir(filepath.Join(dataRoot, "mailbox-secrets"), executor)
	// The owner's team-wide mailbox grant is a snapshot of the person's
	// login, so the runtime renews the stored login before its access
	// token runs out. Without this the team's mail access stops after
	// about an hour.
	startMailboxSecretRefresh(ctx, filepath.Join(dataRoot, "mailbox-secrets"))
	// The owner's team-wide forge grant lands here, so every bot of that
	// owner can reuse the desktop's GitHub/GitLab login after a restart.
	desktopForgeSecretDir = filepath.Join(dataRoot, "forge-secrets")
	desktopRepoAuthDir = filepath.Join(dataRoot, "desktop-repo-auth")
	desktopPayVaultDir = filepath.Join(dataRoot, "pay-vault")
	// Route database tool audit events into the central tenant audit chain
	// (replaces the per-user JSONL fallback inside the executor).
	wireDatabaseAuditSink(svc, executor)
	wireSrvReviewedHostSpeechTranscriber(executor, server)
	wireSrvReviewedHostSpeechSynthesizer(executor, server)
	wireSrvReviewedHostSpeechPlayer(executor)
	wireSrvReviewedHostDesktopCapturer(executor)
	wireSrvReviewedHostDocumentLauncher(executor)
	wireSrvReviewedHostURLLauncher(executor)

	// Wire WeChat proactive push + catalog peers for scheduled-task delivery.
	if server != nil && server.weixinRuntime != nil {
		setSrvWeixinProactiveSender(func(text string) (string, error) {
			return server.weixinRuntime.SendProactiveTextAny(text)
		})
		setSrvWeixinExactFileSender(func(ctx context.Context, peer string, data []byte, fileName, mimeType string) error {
			return server.weixinRuntime.SendProactiveFileToPeer(ctx, peer, data, fileName, mimeType)
		})
		setSrvScheduleCatalogWeixinLister(func() []scheduler.TargetRef {
			return server.weixinRuntime.ListProactivePeers()
		})
		defer setSrvWeixinProactiveSender(nil)
		defer setSrvWeixinExactFileSender(nil)
		defer setSrvScheduleCatalogWeixinLister(nil)
	}
	// Warm delivery target catalog registry (lansenger/weixin/telegram/qq).
	_ = ensureSrvScheduleTargetCatalogs(svc)

	// Proactive IM text tool (independent of scheduler enablement).
	if executor != nil {
		executor.IMMessageHandlerContext = newSrvIMMessageHandlerContext(svc)
		executor.IMFileHandlerContext = newSrvIMFileHandlerContext(svc)
		defer func() {
			executor.IMMessageHandlerContext = nil
			executor.IMFileHandlerContext = nil
		}()
	}

	// Desktop-bot timers always start. MACLAW_ENABLE_SCHEDULER=true also
	// starts every other scheduled task. Resume runs after that init: a
	// continued turn uses the scheduler and the long-job service, which do
	// not exist before initScheduler returns. Reconcile inside init still
	// finishes before the clock fires.
	schMgr := initScheduler(dataRoot, svc, executor)
	svc.ResumeExecutionHooks = func(p agentservice.Principal, inst agentservice.Instance, ask string) (func(context.Context) context.Context, func(context.Context, *agentservice.Run, *agentservice.Message, error)) {
		return desktopResumeExecutionHooks(svc, p, inst, ask)
	}
	svc.ResumeHold = func(run agentservice.Run) func() {
		return holdResumedDesktopSchedule(svc, run)
	}
	installDesktopCommitmentSay(svc)
	installDesktopRestartNotice(svc)
	initDesktopProjectNotes(dataRoot)
	defer closeDesktopProjectNotes()
	svc.RecoverCommitmentsAtStartup(context.Background())
	svc.ResumeInterruptedRuns(context.Background())
	if schMgr != nil {
		defer func() {
			schMgr.Stop()
			setSrvSchedulerManager(nil)
			if executor != nil {
				executor.ScheduleHandler = nil
				executor.ScheduleHandlerContext = nil
			}
		}()
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Ordinary responses. Synchronous /messages replaces this per request
		// in allowMessageResponseWrite because that handler writes nothing
		// until the turn finishes.
		WriteTimeout:   120 * time.Second,
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}
	tlsCertFile := os.Getenv("MACLAW_TLS_CERT_FILE")
	tlsKeyFile := os.Getenv("MACLAW_TLS_KEY_FILE")
	allowInsecureHTTP, err := getenvBoolStrict("MACLAW_ALLOW_INSECURE_HTTP", false)
	if err != nil {
		return fmt.Errorf("invalid transport environment configuration: %w", err)
	}
	if err := validateTransportSecurity(addr, tlsCertFile, tlsKeyFile, allowInsecureHTTP); err != nil {
		return fmt.Errorf("invalid transport configuration: %w", err)
	}

	startMemWatchdog(filepath.Join(svc.DataRoot(), "profiles"))
	// Online-help mirrors are timed by this process. One shared tree lives
	// under the data root; Hub does not own the clock.
	agentservice.SetOnlineHelpSharedRoot(svc.DataRoot())
	ReloadHelpSchedules(svc.DataRoot())
	defer StopHelpSchedules()
	errCh := make(chan error, 1)
	go func() {
		srvLog().Info("maclawsrv listening", slog.String("addr", addr), slog.String("data_root", svc.DataRoot()), slog.String("version", serviceVersion), slog.String("commit", serviceCommit), slog.Int("protocol", versioncheck.ProtocolVersion))
		if tlsCertFile != "" || tlsKeyFile != "" {
			if tlsCertFile == "" || tlsKeyFile == "" {
				errCh <- errors.New("both MACLAW_TLS_CERT_FILE and MACLAW_TLS_KEY_FILE are required when TLS is enabled")
				return
			}
			errCh <- httpServer.ServeTLS(listener, tlsCertFile, tlsKeyFile)
			return
		}
		errCh <- httpServer.Serve(listener)
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		srvLog().Info("shutdown requested, stopping maclawsrv")
		// Let in-flight runs reach a step boundary. TimeoutStopSec on the
		// unit must be longer than this grace plus the HTTP shutdown below.
		drainCtx, drainCancel := context.WithTimeout(context.Background(), agentservice.ShutdownGrace())
		svc.Drain(drainCtx)
		drainCancel()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown server: %w", err)
		}
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	return nil
}

func validateStartupSecrets(adminSecret, tokenSecret string) error {
	if len(adminSecret) < 24 {
		return errors.New("MACLAW_ADMIN_SECRET must be set and at least 24 characters")
	}
	if len(tokenSecret) < 32 {
		return errors.New("MACLAW_TOKEN_SECRET must be set and at least 32 characters")
	}
	if adminSecret == "maclaw-admin-dev" || tokenSecret == "maclaw-token-dev" {
		return errors.New("default development secrets are not allowed")
	}
	return nil
}

func wireSkillSourceFilter(svc *agentservice.Service, skillSourceSvc *cskill.SourceControlService) {
	if svc == nil || skillSourceSvc == nil {
		return
	}
	svc.SkillSourceFilter = func(tenantID, userID string) []string {
		return skillSourceSvc.ResolveForUser(context.Background(), strings.TrimSpace(userID), tenantID)
	}
}

func configureServiceLogging(dataRoot string) error {
	logPath := defaultServiceLogPath(dataRoot)
	if strings.TrimSpace(logPath) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	log.SetOutput(f)
	srvLogger = logx.NewFromEnv(f)
	slog.SetDefault(srvLogger)
	srvLog().Info("maclawsrv logging initialized", slog.String("path", logPath))
	return nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func parseCommaSeparated(s string) []string {
	var result []string
	for _, part := range strings.Split(s, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func defaultDataRoot() string {
	if v := strings.TrimSpace(os.Getenv("MACLAW_DATA_ROOT")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ".maclaw_srv"
	}
	return filepath.Join(home, ".maclaw_srv")
}

func buildCoreAgentExecutorFromEnv() (*agentservice.CoreAgentExecutor, error) {
	allowLocalBash, err := getenvBoolStrict("MACLAW_ENABLE_LOCAL_BASH", false)
	if err != nil {
		return nil, err
	}
	trustedSingleUser, err := getenvBoolStrict("MACLAW_LOCAL_BASH_TRUSTED_SINGLE_USER", false)
	if err != nil {
		return nil, err
	}
	allowDirectSSH, err := getenvBoolStrict("MACLAW_ENABLE_DIRECT_SSH", false)
	if err != nil {
		return nil, err
	}
	allowSSHFileTransfer, err := getenvBoolStrict("MACLAW_ENABLE_SSH_FILE_TRANSFER", false)
	if err != nil {
		return nil, err
	}
	enableVerificationProbes, err := getenvBoolStrict("MACLAW_ENABLE_VERIFICATION_PROBES", true)
	if err != nil {
		return nil, err
	}
	return &agentservice.CoreAgentExecutor{
		AllowLocalBash:             allowLocalBash,
		LocalBashTrustedSingleUser: trustedSingleUser,
		LocalBashTenantID:          strings.TrimSpace(os.Getenv("MACLAW_LOCAL_BASH_TENANT_ID")),
		LocalBashUserID:            strings.TrimSpace(os.Getenv("MACLAW_LOCAL_BASH_USER_ID")),
		AllowDirectSSH:             allowDirectSSH,
		AllowSSHFileTransfer:       allowSSHFileTransfer,
		EnableVerificationProbes:   enableVerificationProbes,
		ACPBridge:                  desktopACPBridgeFromEnv(),
	}, nil
}

func getenvBoolStrict(key string, fallback bool) (bool, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	switch v {
	case "1", "true", "TRUE", "True", "yes", "YES", "on", "ON":
		return true, nil
	case "0", "false", "FALSE", "False", "no", "NO", "off", "OFF":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be a boolean", key)
	}
}

func validateTransportSecurity(addr, tlsCertFile, tlsKeyFile string, allowInsecureHTTP bool) error {
	hasTLS := strings.TrimSpace(tlsCertFile) != "" || strings.TrimSpace(tlsKeyFile) != ""
	if hasTLS {
		if strings.TrimSpace(tlsCertFile) == "" || strings.TrimSpace(tlsKeyFile) == "" {
			return errors.New("both MACLAW_TLS_CERT_FILE and MACLAW_TLS_KEY_FILE are required when TLS is enabled")
		}
		return nil
	}
	if allowInsecureHTTP || isLoopbackListenAddr(addr) {
		return nil
	}
	return fmt.Errorf("plain HTTP is only allowed on loopback by default; configure TLS or set MACLAW_ALLOW_INSECURE_HTTP=true for addr %q", addr)
}

func isLoopbackListenAddr(addr string) bool {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return false
	}
	host := trimmed

	if h, _, err := net.SplitHostPort(trimmed); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateLocalBashScope(executor *agentservice.CoreAgentExecutor) error {
	if executor == nil || !executor.AllowLocalBash {
		return nil
	}
	if !executor.LocalBashTrustedSingleUser {
		return errors.New("MACLAW_ENABLE_LOCAL_BASH requires MACLAW_LOCAL_BASH_TRUSTED_SINGLE_USER=true and should only be used for trusted single-user deployments")
	}
	if strings.TrimSpace(executor.LocalBashTenantID) == "" || strings.TrimSpace(executor.LocalBashUserID) == "" {
		return errors.New("MACLAW_ENABLE_LOCAL_BASH requires both MACLAW_LOCAL_BASH_TENANT_ID and MACLAW_LOCAL_BASH_USER_ID")
	}
	return nil
}
func validateCredentialPepper(pepper string) error {
	pepper = strings.TrimSpace(pepper)
	if pepper == "" {
		return nil
	}
	if len(pepper) < 16 {
		return errors.New("MACLAW_CREDENTIAL_PEPPER must be at least 16 characters when set")
	}
	return nil
}
