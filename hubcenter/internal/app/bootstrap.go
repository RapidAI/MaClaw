package app

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/auth"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/clusterbridge"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/config"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/dbmaint"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/diagnostics"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/entry"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/ha"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/httpapi"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubbus"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubcluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/mail"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/notification"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skill"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

func Bootstrap(cfg *config.Config) (*App, error) {
	if cfg != nil {
		applySoftMemoryLimit(cfg.Runtime.SoftMemoryLimitMB)
	}
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:                     cfg.Database.DSN,
		WAL:                     cfg.Database.WAL,
		BusyTimeoutMS:           cfg.Database.BusyTimeoutMS,
		MaxReadOpenConns:        cfg.Database.MaxReadOpenConns,
		MaxReadIdleConns:        cfg.Database.MaxReadIdleConns,
		ReportReadOpenConns:     cfg.Database.ReportReadOpenConns,
		ReportReadIdleConns:     cfg.Database.ReportReadIdleConns,
		MaxWriteOpenConns:       cfg.Database.MaxWriteOpenConns,
		MaxWriteIdleConns:       cfg.Database.MaxWriteIdleConns,
		BatchFlushMS:            cfg.Database.BatchFlushMS,
		BatchMaxSize:            cfg.Database.BatchMaxSize,
		BatchQueueSize:          cfg.Database.BatchQueueSize,
		CacheSizeKB:             cfg.Database.CacheSizeKB,
		MmapSizeBytes:           cfg.Database.MmapSizeBytes,
		CheckpointIntervalSec:   cfg.Database.CheckpointIntervalSec,
		CheckpointTruncateEvery: cfg.Database.CheckpointTruncateEvery,
		CoalesceFlushMS:         cfg.Database.CoalesceFlushMS,
		CoalesceMaxBatch:        cfg.Database.CoalesceMaxBatch,
		AutoVacuum:              cfg.Database.AutoVacuum,
		IncrementalVacuumPages:  dbmaint.PruneVacuumPages(cfg.Database.Maintenance.Enabled, cfg.Database.Maintenance.IncrementalVacuumPages),
	})
	if err != nil {
		return nil, err
	}
	appCtx, appCancel := context.WithCancel(context.Background())
	app := &App{Config: cfg, Provider: provider, ctx: appCtx, cancel: appCancel}
	bootOK := false
	defer func() {
		if !bootOK {
			appCancel()
			_ = provider.Close()
		}
	}()

	if err := sqlite.RunMigrations(provider.Write); err != nil {
		return nil, err
	}
	log.Printf("[hubcenter] sqlite migrations complete for %s", cfg.Database.DSN)

	// Rewrite legacy occurred_at values that carry a numeric timezone offset
	// into canonical UTC strings. Offset-formatted values sort after
	// same-instant UTC strings, so they escape the lexical time cutoff used by
	// HA history pruning and pile up forever (observed: multi-GB ha_sync_ops).
	// Best-effort: a failure must not block startup, the prune just stays
	// partially effective until the next boot.
	if fixed, err := sqlite.NormalizeHAOccuredAtUTC(context.Background(), provider.Write, 500); err != nil {
		log.Printf("[hubcenter] normalize ha occurred_at: %v", err)
	} else if fixed > 0 {
		log.Printf("[hubcenter] normalized %d ha occurred_at values to UTC", fixed)
	}

	st := sqlite.NewStore(provider)
	failureRecorder := diagnostics.NewFailureEventRecorder(st.FailureLogs)
	app.FailureRecorder = failureRecorder
	dataDir := filepath.Dir(cfg.Database.DSN)
	haConfigSvc := ha.NewConfigService(cfg.HA, st.System)
	effectiveHA, err := haConfigSvc.CurrentConfig(context.Background())
	if err != nil {
		return nil, err
	}
	cfg.HA = effectiveHA

	var haSvc *ha.Service
	if cfg.HA.Enabled {
		keyMaterial, err := ha.EnsureNodeKeyPair(dataDir, &cfg.HA)
		if err != nil {
			return nil, err
		}
		peers := ha.StaticPeersFromConfig(cfg.HA)
		haSvc = ha.NewService(cfg.HA.NodeID, cfg.HA.NodeName, cfg.HA.AdvertiseURL, cfg.HA.ClusterSecret, peers)
		haSvc.SetPublicURL(cfg.Server.PublicBaseURL)
		haSvc.SetNodeKeyMaterial(keyMaterial)
		haSvc.AttachStore(st)
		haSvc.SetPushDebounceInterval(time.Duration(cfg.HA.PushDebounceSeconds) * time.Second)
		haSvc.SetHeartbeatSyncMinInterval(time.Duration(cfg.HA.HeartbeatSyncMinIntervalSeconds) * time.Second)
		haSvc.SetPeerLagGrace(time.Duration(cfg.HA.HistoryPeerLagGraceMinutes) * time.Minute)
		haSvc.SetFailureEventRecorder(failureRecorder)
	}

	systemSettings := st.System
	gossipRepo := st.Gossip
	if haSvc != nil {
		systemSettings = &haSystemSettings{inner: st.System, sync: haSvc}
		gossipRepo = &haGossipRepo{inner: st.Gossip, sync: haSvc, syncDebounce: 300 * time.Millisecond}
	}

	adminService := auth.NewAdminService(st.Admins, systemSettings, st.AdminAudit)
	mailer := mail.New(*cfg, systemSettings)
	hubClusterStore, err := hubcluster.NewStore(context.Background(), provider.Write, provider.Read, nil)
	if err != nil {
		return nil, fmt.Errorf("init hub cluster store: %w", err)
	}
	hubClusterWitness, err := hubcluster.NewWitnessService(context.Background(), provider.Write, provider.Read, nil)
	if err != nil {
		return nil, fmt.Errorf("init hub cluster witness: %w", err)
	}
	hubService := hubs.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, systemSettings, mailer, cfg.Server.PublicBaseURL)
	hubService.SetFailureEventRecorder(failureRecorder)
	hubService.SetInvitationCodeRoutes(st.InvitationCodeRoutes)
	hubService.SetClusterStore(hubClusterStore)
	entryService := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, systemSettings)
	entryService.SetInvitationCodeRoutes(st.InvitationCodeRoutes)
	entryService.SetClusterEndpointResolver(hubClusterStore)
	hubService.SetRouteSnapshotRefresher(entryService)
	if err := entryService.Rebuild(context.Background()); err != nil {
		return nil, err
	}
	routeStats := entryService.SnapshotStats()
	log.Printf("[hubcenter] route snapshot rebuilt: defaults=%d email_routes=%d domain_routes=%d public_hubs=%d blocked_emails=%d blocked_ips=%d", routeStats.DefaultHubIDs, routeStats.EmailRoutes, routeStats.DomainRoutes, routeStats.PublicHubs, routeStats.BlockedEmails, routeStats.BlockedIPs)

	skillStoreDir := filepath.Join(dataDir, "skills")
	skillStore := skill.NewSkillStore(skillStoreDir)

	gossipCachePath := filepath.Join(dataDir, "gossip_cache.json.gz")
	gossipCache := httpapi.NewGossipCache(st.Gossip, gossipCachePath)
	gossipCache.EnsureExists(context.Background())

	smStore, err := skillmarket.NewStore(provider.Write, provider.Read)
	if err != nil {
		return nil, err
	}
	if haSvc != nil {
		skillStore.SetSyncRecorder(haSvc)
		smStore.SetSyncRecorder(haSvc)
		haSvc.AttachSkillStore(skillStore)
		haSvc.AttachSkillMarket(smStore)
	}
	userSvc := skillmarket.NewUserService(smStore, mailer)
	creditsSvc := skillmarket.NewCreditsService(smStore)
	ratingSvc := skillmarket.NewRatingService(smStore)
	trialMgr := skillmarket.NewTrialManager(smStore, skillStore, ratingSvc)
	versionMgr := skillmarket.NewVersionManager(smStore)
	pendingDir := filepath.Join(dataDir, "sm_pending")
	sandboxDir := filepath.Join(dataDir, "sm_sandbox")
	processor := skillmarket.NewProcessor(pendingDir, sandboxDir, smStore, skillStore, mailer, trialMgr, versionMgr)

	// One-time idempotent migration: assign skill_id to legacy skills without one.
	if report := skillStore.MigrateSkillIDs(smStore); report.Migrated > 0 {
		log.Printf("[hubcenter] skill ID migration: %d skills assigned IDs (%d already migrated, %d skipped)",
			report.Migrated, report.AlreadyMigrated, report.Skipped)
	}

	rsaPrivKey, err := skillmarket.EnsureRSAKeyPair(dataDir)
	if err != nil {
		return nil, err
	}

	searchSvc, err := skillmarket.NewSearchService(smStore, skillStore)
	if err != nil {
		return nil, err
	}
	if err := searchSvc.RebuildIndex(context.Background()); err != nil {
		log.Printf("[hubcenter] rebuild search index: %v", err)
	}
	processor.SetSearchService(searchSvc)
	leaderboardSvc := skillmarket.NewLeaderboardService(skillStore)

	apiKeySvc, err := skillmarket.NewAPIKeyPoolService(smStore, rsaPrivKey.D.Bytes())
	if err != nil {
		return nil, err
	}

	notifSvc, err := skillmarket.NewNotificationService(smStore, mailer)
	if err != nil {
		return nil, err
	}

	refundSvc := skillmarket.NewRefundService(smStore, creditsSvc, mailer)

	tierSvc := skillmarket.NewTierService(smStore)
	rateLimiter := skillmarket.NewRateLimiter(smStore, tierSvc)

	authSvc := skillmarket.NewAuthService(smStore, mailer, cfg.Server.PublicBaseURL)
	authSvc.SetSessionSigningSecret(cfg.HA.ClusterSecret)
	authSvc.SetPublicBaseURLProvider(hubService)

	smCfg := httpapi.SkillMarketConfig{
		Store:          smStore,
		SkillStore:     skillStore,
		UserSvc:        userSvc,
		CreditsSvc:     creditsSvc,
		Processor:      processor,
		RatingSvc:      ratingSvc,
		TrialMgr:       trialMgr,
		SearchSvc:      searchSvc,
		LeaderboardSvc: leaderboardSvc,
		APIKeySvc:      apiKeySvc,
		RefundSvc:      refundSvc,
		RateLimiter:    rateLimiter,
		AuthSvc:        authSvc,
		Settings:       systemSettings,
		RSAPrivKey:     rsaPrivKey,
		PendingDir:     pendingDir,
		DataDir:        dataDir,
		PetStoreMailer: mailer,
		HubVerifier:    hubService,
		HubSecrets:     hubService,
	}
	if haSvc != nil {
		// Assign only a live recorder: a typed-nil *ha.Service stored in the
		// interface would pass the handlers' nil check and then panic on use.
		smCfg.PetStoreSync = haSvc
		smCfg.ExpertMarketSync = haSvc
	}
	smHandlers := httpapi.NewSkillMarketHandlers(smCfg)
	if haSvc != nil {
		haSvc.SetPetStoreSnapshotApplier(smHandlers.ApplyPetStoreSnapshot)
		haSvc.SetPetStoreMetricsApplier(smHandlers.ApplyPetStoreMetrics)
		haSvc.SetExpertMarketSnapshotApplier(smHandlers.ApplyExpertMarketSnapshot)
		haSvc.SetExpertMarketMetricsApplier(smHandlers.ApplyExpertMarketMetrics)
		haSvc.SetExpertMarketCategoriesApplier(smHandlers.ApplyExpertMarketCategoriesSnapshot)
		app.goBackground(func(ctx context.Context) { smHandlers.SeedPetStoreHASync(ctx) })
		app.goBackground(func(ctx context.Context) { smHandlers.SeedExpertMarketHASync(ctx) })
		app.goBackground(func(ctx context.Context) { smHandlers.SeedExpertMarketCategoriesHASync(ctx) })
	}

	app.goBackground(processor.Run)
	app.goBackground(func(ctx context.Context) { httpapi.RunProblemReportArchiver(ctx, smStore) })

	sched := buildHubcenterAppScheduler(cfg, provider, haSvc, hubService, func(ctx context.Context) {
		_ = notifSvc.ProcessPendingNotifications(ctx)
		trialMgr.ProcessExpiredTrials(ctx)
		_ = smStore.DeleteExpiredAuthTokens(ctx)
		_ = smStore.DeleteExpiredSessions(ctx)
	})

	// --- Notification Service Module ---
	notifStore := notification.NewSQLiteStore(provider.Write)
	if err := notifStore.InitSchema(context.Background()); err != nil {
		return nil, fmt.Errorf("notification schema init: %w", err)
	}
	cascadeSvc := notification.NewCascadeService(notifStore)
	hubNotifResolver := &hubServiceNotifResolver{hubService: hubService}
	notifSvcCenter := notification.NewService(notifStore, cascadeSvc, hubNotifResolver)
	// Attach HA before the promoter starts. Only the dispatch node cascades.
	// It replicates a lease before the Hub push, and a peer does not take
	// over until it has pulled that peer's log, so a node that comes back
	// mid-send does not push the same notice.
	probeInterval := haProbeInterval(cfg.HA.SyncIntervalSeconds)
	if haSvc != nil {
		haSvc.AttachNotificationStore(notifStore)
		notifSvcCenter.SetSyncRecorder(haSvc)
		notifSvcCenter.SetDispatchOwner(haSvc)
		haSvc.SetPeerProbeInterval(probeInterval)
	}
	app.goBackground(notifSvcCenter.RunScheduledPublisher)

	if haSvc != nil {
		hubService.SetSyncRecorder(haSvc)
		haSvc.SetRouteSnapshotRefresher(entryService)
		app.goBackground(func(ctx context.Context) {
			seedInitialHASnapshots(ctx, haSvc, entryService, st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.System, st.Gossip, st.News, notifStore, skillStore, smStore)
		})
		app.goBackground(ha.NewProber(haSvc, probeInterval).Run)
	}
	app.goBackground(sched.Run)

	// --- LLM Service Module ---
	nodeID := ""
	if cfg.HA.Enabled && cfg.HA.NodeID != "" {
		nodeID = cfg.HA.NodeID
	} else {
		nodeID = "single"
	}
	llmModule, err := InitLLMModule(provider, systemSettings, nodeID, entryService, haSvc, dataDir)
	if err != nil {
		return nil, fmt.Errorf("initialize LLM module: %w", err)
	}
	// The Token Bank client API lives on the SkillMarket handler set (it shares
	// its session), but the repository is created by the LLM module. Wire the
	// two together here rather than reordering construction: smHandlers is built
	// before the LLM module because SkillMarket must exist even when LLM
	// persistence fails to initialise.
	if llmModule != nil && llmModule.TokenBank != nil {
		smHandlers.SetTokenBankRepo(llmModule.TokenBank, nodeID)
		if haSvc != nil {
			smHandlers.SetTokenBankOrigin(haSvc)
		}
		bank := llmModule.TokenBank
		app.goBackground(func(ctx context.Context) {
			httpapi.RunTokenBankGiftExpiry(ctx, bank, time.Minute)
		})
	}
	// The registry half of Token Bank (§3.2). A share row alone is not
	// reachable: publishing turns each shared model into a registry member that
	// dispatch can select. Wired separately from the repository because it is
	// the LLM service, not the SQLite provider.
	if llmModule != nil && llmModule.Service != nil {
		smHandlers.SetTokenBankPublisher(llmModule.Service)
	}
	// The settlement half of Token Bank (§5, P0-3). The proxy knows a provider
	// id, not a share, so this adapter is what lets a completed call credit the
	// owner. It is installed on the proxy config here because app is the only
	// package that knows both the SQLite repository and the LLM service; a nil
	// adapter (no Token Bank repo) leaves settlement a no-op.
	if llmModule != nil && llmModule.ProxyCfg != nil {
		settler := newTokenBankProxySettler(llmModule.TokenBank, systemSettings)
		if concrete, ok := settler.(*tokenBankProxySettler); ok {
			concrete.llm = llmModule.Service
		}
		llmModule.ProxyCfg.SetTokenBankSettler(settler)
	}
	if llmModule != nil && llmModule.TokenBank != nil {
		bank := llmModule.TokenBank
		svc := llmModule.Service
		if haSvc != nil && svc != nil {
			// A peer can still be writing the registry from a snapshot that
			// has these members paused. Applying that snapshot pauses them
			// again; the spike note left on the row is what this pass matches.
			haSvc.SetLLMRegistryCacheInvalidator(func() {
				svc.InvalidateCache()
				scheduleUsageSpikeResume(app.ctx, bank, svc)
			})
		}
		if haSvc != nil && hubService != nil {
			haSvc.SetHubAuthCacheInvalidator(hubService.InvalidateHubAuth)
		}
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 10*time.Second)
		resumeSharesPausedForUsageSpike(releaseCtx, bank, svc)
		releaseCancel()
		llmservice.ConfigureTokenBankAutoPause(func() int {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			raw, err := systemSettings.Get(ctx, sqlite.TokenBankSettingsKey)
			if err != nil {
				return sqlite.DefaultTokenBankSettings().AutoPauseConsecutiveFailures
			}
			return sqlite.ParseTokenBankSettings(raw).AutoPauseConsecutiveFailures
		}, func(shareID, model, reason string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			now := time.Now().UTC()
			// Both writes share the route lock with resume and republish. A
			// resume that lands between them would leave the row active and
			// the member paused, and a later republish keeps that pause.
			// A failure here must stay visible: the counter only resets on
			// success, so the retry path is the next failure past the
			// threshold (see noteTokenBankAutoPause). Losing the log loses
			// the only trace of why a failing share was never paused.
			if err := llmservice.WithTokenBankRouteLock(func() error {
				if err := bank.SetSharePaused(ctx, shareID, "", reason, true, now); err != nil {
					return err
				}
				_ = bank.NoteShareModelError(ctx, shareID, model, reason)
				if svc == nil {
					return nil
				}
				_, err := svc.SetTokenBankSharePaused(ctx, shareID, true)
				return err
			}); err != nil {
				log.Printf("[token-bank] auto-pause share %s model %s failed: %v (retries on the next failure)", shareID, model, err)
			}
		})
	}
	httpapi.SetLLMProviderMonitorMailer(mailer)
	// Every node starts the monitor loop; in HA the nodes self-elect a single
	// runner through a lease in the replicated system settings. Guarantee:
	// one runner under normal operation — a duplicate cycle is possible only
	// inside failover/split-brain windows and is bounded by the lease TTL.
	hostname, hostErr := os.Hostname()
	if hostErr != nil || strings.TrimSpace(hostname) == "" {
		hostname = "node"
	}
	// Non-HA uses a stable node ID (hostname only): a single node has no
	// peers to fence against, and a stable ID avoids self-lockout after a
	// restart while the previous lease is still fresh.
	monitorNodeID := hostname
	leaseTTL := 3 * time.Minute
	if cfg.HA.Enabled {
		monitorNodeID = strings.TrimSpace(cfg.HA.NodeID)
		if monitorNodeID == "" {
			// Multiple nodes can share a hostname; disambiguate by pid.
			monitorNodeID = fmt.Sprintf("%s-%d", hostname, os.Getpid())
		}
		// The holder renews the lease every 1-minute tick, but renewals reach
		// peers only after the system-setting replication lag (sync interval
		// + push debounce). The TTL must cover that lag with margin — 3x the
		// worst lag also absorbs modest clock skew (peers are assumed to be
		// NTP-disciplined). A 10-minute floor covers tiny custom intervals.
		syncSec := cfg.HA.SyncIntervalSeconds
		if syncSec <= 0 {
			syncSec = 180
		}
		debounceSec := cfg.HA.PushDebounceSeconds
		if debounceSec <= 0 {
			debounceSec = 180
		}
		leaseTTL = time.Duration((syncSec+debounceSec)*3) * time.Second
		if leaseTTL < 10*time.Minute {
			leaseTTL = 10 * time.Minute
		}
		log.Printf("[llm-monitor] HA enabled; provider monitor self-elects a single runner via lease (node=%s, lease_ttl=%s)", monitorNodeID, leaseTTL)
	}
	app.goBackground(func(ctx context.Context) {
		httpapi.RunLLMProviderMonitor(ctx, llmModule.Service, mailer, monitorNodeID, leaseTTL, llmModule.ProxyCfg)
	})
	if haSvc != nil {
		// The HA syncer may apply compute-market operations as soon as it starts.
		// Initialize and attach the LLM repositories first; otherwise a pulled
		// card-order operation can be marked applied while no order repository is
		// available to persist it locally.
		app.goBackground(ha.NewSyncer(haSvc, time.Duration(cfg.HA.SyncIntervalSeconds)*time.Second, cfg.HA.PullBatchSize).Run)
	}

	var llmSvc *llmservice.Service
	if llmModule != nil {
		llmSvc = llmModule.Service
	}
	router := httpapi.NewRouter(adminService, hubService, entryService, mailer, skillStore, st.FailureLogs, gossipRepo, gossipCache, smHandlers, systemSettings, st.News, haConfigSvc, haSvc, st.HubUserUsage, notifSvcCenter, llmSvc, hubClusterStore, hubClusterWitness)

	// Cross-Hub Unified Message Bus (HubBus) coordinator.
	busStore := hubbus.NewStore(provider.Write, provider.Read)
	if err := busStore.Migrate(context.Background()); err != nil {
		return nil, fmt.Errorf("hubbus migrate: %w", err)
	}
	busSvc := hubbus.NewService(busStore, hubService)
	if n, err := busSvc.SeedDefaultPolicies(context.Background()); err != nil {
		log.Printf("[hubcenter] hubbus default policy seed warning: %v", err)
	} else if n > 0 {
		log.Printf("[hubcenter] hubbus seeded %d default wildcard policy rule(s)", n)
	}
	if err := busSvc.ReloadSnapshot(context.Background()); err != nil {
		log.Printf("[hubcenter] hubbus snapshot load warning: %v", err)
	}
	busMux := http.NewServeMux()
	hubbus.RegisterRoutes(busMux, busSvc)
	hubbus.RegisterAdminRoutes(busMux, busSvc, func(h http.HandlerFunc) http.HandlerFunc {
		return httpapi.RequireAdmin(adminService, h)
	})
	busMux.Handle("/", router)

	// Post-Bootstrap Unified Cluster Barrier: all Hub Center SQLite tables
	// (migrations, hubcluster, skillmarket, notification, LLM/TokenBank,
	// PetStore, ExpertMarket, IndustryCatalog, LaTeX templates) are initialized.
	// Attach corelib/cluster Engine when cfg.Cluster.Enabled is true (coexists
	// cleanly with legacy cfg.HA.Enabled for zero-downtime migration).
	var clusterBridge *clusterbridge.Bridge
	var clusterMux *http.ServeMux
	if cfg.Cluster.Enabled {
		cCfg := cfg.Cluster
		if cCfg.Blob.RootDir == "" {
			cCfg.Blob.RootDir = filepath.Join(dataDir, "cluster_blobs")
		}
		if cCfg.PrivateKeyPath == "" {
			cCfg.PrivateKeyPath = filepath.Join(dataDir, "cluster_node_key.pem")
		}
		if cCfg.PublicURL == "" {
			cCfg.PublicURL = cfg.Server.PublicBaseURL
		}
		var cbErr error
		clusterBridge, cbErr = clusterbridge.NewBridge(context.Background(), provider.Write, provider.Read, cCfg, cluster.EngineOptions{}, clusterbridge.CacheHooks{
			OnRouteChanged: func(applyCtx context.Context) {
				if entryService != nil {
					_ = entryService.Rebuild(applyCtx)
				}
			},
			OnHubAuthChanged: func(hubID string) {
				if hubService != nil {
					hubService.InvalidateHubAuth(hubID)
				}
			},
			OnLLMRegistryChanged: func() {
				if llmSvc != nil {
					llmSvc.InvalidateCache()
				}
			},
		})
		if cbErr != nil {
			return nil, fmt.Errorf("init hubcenter cluster bridge: %w", cbErr)
		}
		clusterMux = http.NewServeMux()
		clusterBridge.RegisterHTTPRoutes(clusterMux, func(next http.Handler) http.Handler {
			return httpapi.RequireAdmin(adminService, next.ServeHTTP)
		})
		clusterBridge.Start(appCtx)
	}

	// Always mount /api/admin/cluster/* management & onboarding endpoints so
	// operators can configure or join a brand-new HubCenter machine from the UI
	// even when cluster.enabled is still false.
	adminClusterMux := http.NewServeMux()
	clusterAdminHandlers := httpapi.NewClusterAdminHandlers(cfg, cfg.ConfigPath, clusterBridge)
	clusterAdminHandlers.MountRoutes(adminClusterMux, func(next http.HandlerFunc) http.HandlerFunc {
		return httpapi.RequireAdmin(adminService, next)
	})

	finalHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/admin/cluster/") {
			adminClusterMux.ServeHTTP(w, r)
			return
		}
		if clusterMux != nil && (strings.HasPrefix(p, "/api/internal/cluster/") ||
			p == "/api/client/quality" ||
			p == "/api/client/endpoints") {
			clusterMux.ServeHTTP(w, r)
			return
		}
		busMux.ServeHTTP(w, r)
	})

	app.ClusterBridge = clusterBridge
	app.Store = st
	app.AdminService = adminService
	app.HubService = hubService
	app.EntryService = entryService
	app.Mailer = mailer
	app.HTTPHandler = finalHandler
	bootOK = true
	return app, nil
}

// runRouteReconciliationLoop periodically removes only routes whose target Hub
// explicitly confirms the user is absent from that tenant. Every HubCenter node
// may run this loop: deletion is scoped and idempotent, so HA replicas remain
// safe even if they overlap during a failover.
func reconcileStaleUserRoutesOnce(ctx context.Context, service *hubs.Service) {
	if service == nil {
		return
	}
	result, err := service.ReconcileStaleUserRoutes(ctx)
	if err != nil {
		log.Printf("[routing] stale-route reconciliation failed: %v", err)
		return
	}
	if result.Cleaned > 0 || result.Failed > 0 {
		log.Printf("[routing] stale-route reconciliation checked=%d cleaned=%d skipped=%d failed=%d", result.Checked, result.Cleaned, result.Skipped, result.Failed)
	}
}

// haProbeInterval floors health probing at 30s so lowering sync_interval_seconds
// for tighter replication does not cause excessive /api/client/quality chatter.
func haProbeInterval(syncIntervalSeconds int) time.Duration {
	if syncIntervalSeconds <= 0 {
		return 30 * time.Second
	}
	d := time.Duration(syncIntervalSeconds) * time.Second
	if d < 30*time.Second {
		return 30 * time.Second
	}
	return d
}

func haHistoryPruneInterval(intervalMinutes int) time.Duration {
	if intervalMinutes <= 0 {
		intervalMinutes = 10
	}
	return time.Duration(intervalMinutes) * time.Minute
}

func pruneHAHistoryOnce(ctx context.Context, haSvc *ha.Service, retentionDays float64, maxRetainedOps, batchSize int) {
	if haSvc == nil {
		return
	}
	if retentionDays <= 0 {
		retentionDays = 0.5
	}
	if maxRetainedOps <= 0 {
		maxRetainedOps = 4000
	}
	if batchSize <= 0 {
		batchSize = 1000
	}
	retention := time.Duration(retentionDays * float64(24*time.Hour))
	result, err := haSvc.PruneHistory(ctx, retention, int64(maxRetainedOps), int64(batchSize))
	if err != nil {
		log.Printf("[hubcenter][ha] prune history: %v", err)
		return
	}
	if result != nil && (result.DeletedOps > 0 || result.DeletedAppliedOps > 0) {
		log.Printf("[hubcenter][ha] pruned history: ops=%d applied_ops=%d remaining_ops=%d max_seq=%d ack_seq=%d ack_known=%t checkpointed_heads=%d", result.DeletedOps, result.DeletedAppliedOps, result.RemainingOps, result.MaxSeq, result.AckSeq, result.AckKnown, result.CheckpointedHeads)
	} else if result != nil && int64(maxRetainedOps) > 0 && result.RemainingOps > int64(maxRetainedOps) && !result.AckKnown {
		log.Printf("[hubcenter][ha] prune kept remaining_ops=%d above cap=%d max_seq=%d: peer acks are incomplete, so newest ops stay until every peer reports an ack", result.RemainingOps, maxRetainedOps, result.MaxSeq)
	}
}
