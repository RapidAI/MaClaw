package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/bgsched"
	corecardstore "github.com/RapidAI/CodeClaw/corelib/cardstore"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/auth"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/cardstore"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/entry"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/ha"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/httpapi"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

// LLMModule holds all LLM service components for the HubCenter app.
type LLMModule struct {
	Service        *llmservice.Service
	AuthChecker    *llmservice.AuthorizationChecker
	ProxyCfg       *llmservice.ProxyConfig
	CardStoreSvc   *cardstore.Service
	BindingManager *ha.LLMBindingManager
	UsageRecorder  *llmservice.UsageRecorderImpl
	// TokenBank is the ledger repository, exposed so the router can hand it to
	// the Token Bank client API (§6.1). It is the same instance the HA sync
	// sink is attached to, so HTTP writes and replicated writes share one path.
	TokenBank *sqlite.TokenBankRepo
}

// InitLLMModule initializes the LLM service module and registers routes.
// Call this after the SQLite provider and system settings are available.
//
// LLM persistence is a required dependency when HA is enabled: a node must
// never begin pulling compute-market operations until its local repositories
// can durably apply them.
func InitLLMModule(provider *sqlite.Provider, system store.SystemSettingsRepository, nodeID string, entrySvc *entry.Service, haSvc *ha.Service, dataDir string) (*LLMModule, error) {
	httpapi.SetLLMEmbeddingDataDir(dataDir)
	httpapi.EnsureEmbeddingModelDownload()
	// 1. Ensure database tables
	if err := sqlite.EnsureLLMTables(provider.Write); err != nil {
		return nil, fmt.Errorf("ensure LLM tables: %w", err)
	}

	// 2. Create repositories
	baseAuthRepo := sqlite.NewLLMAuthRepo(provider)
	authRepo := llmservice.TenantAuthorizationRepository(baseAuthRepo)
	usageRepo := sqlite.NewLLMUsageRepo(provider)
	attemptRepo := sqlite.NewProxyBillingAttemptRepo(provider)
	baseCardTypeRepo := sqlite.NewLLMCardTypeRepo(provider)
	cardTypeRepo := cardstore.CardTypeRepository(baseCardTypeRepo)
	baseOrderRepo := sqlite.NewLLMOrderRepo(provider)
	orderRepo := cardstore.PurchaseOrderRepository(baseOrderRepo)
	bindingRepo := sqlite.NewLLMBindingRepo(provider)
	TokenBankRepo := sqlite.NewTokenBankRepo(provider)
	if haSvc != nil {
		haSvc.AttachLLMAuthorizations(baseAuthRepo)
		haSvc.AttachLLMBindings(bindingRepo)
		haSvc.AttachLLMUsage(usageRepo)
		// The Token Bank balance IS the ledger, so an unreplicated ledger is an
		// unreplicated balance: each node would drift apart by whatever it
		// settled locally. Attaching here makes every appended ledger row reach
		// the peers, where it is applied idempotently by deterministic id (E1).
		haSvc.AttachTokenBankLedger(TokenBankRepo)
		authRepo = &haLLMAuthorizationRepo{inner: baseAuthRepo, sync: haSvc}
		haSvc.AttachCardTypes(baseCardTypeRepo)
		cardTypeRepo = &haCardTypeRepo{inner: baseCardTypeRepo, sync: haSvc}
		haSvc.AttachCardOrders(baseOrderRepo)
		orderRepo = &haCardOrderRepo{inner: baseOrderRepo, sync: haSvc}
	}
	// 3. Create services
	llmSvc := llmservice.NewService(system)
	// Token Bank tier arrays are platform-owned: seed them before anything can
	// route through them so a shared model always has somewhere to land.
	if err := llmSvc.EnsureTokenBankArrays(context.Background()); err != nil {
		return nil, fmt.Errorf("ensure token bank arrays: %w", err)
	}
	llmSvc.BindMemberHealth(nodeID)
	if haSvc != nil {
		haSvc.SetLLMRegistryCacheInvalidator(llmSvc.InvalidateCache)
		llmSvc.SetOfficialHeadRoster(haSvc.NodeID(), haSvc.PeerNodeIDs())
		haSvc.SetOfficialClassHeadRemoteAck(func(key string) {
			llmSvc.SetOfficialHeadRoster(haSvc.NodeID(), haSvc.PeerNodeIDs())
			llmSvc.AckOfficialClassHeadAfterRemoteApplyKey(key)
		})
	} else {
		local := strings.TrimSpace(nodeID)
		if local == "" {
			local = "local"
		}
		llmSvc.SetOfficialHeadRoster(local, nil)
	}
	authChecker := llmservice.NewAuthorizationChecker(authRepo)
	var recorderRepo llmservice.UsageRepository = usageRepo
	if haSvc != nil {
		recorderRepo = &localOriginUsageRepo{UsageRepository: usageRepo, local: usageRepo, nodeID: nodeID}
	}
	usageRecorder := llmservice.NewUsageRecorder(recorderRepo)
	attemptStore := llmservice.NewProxyBillingAttemptStore(attemptRepo)
	// Batching shares one write transaction across concurrent request tails.
	// Usage rows still carry origin_node_id for the HA seed pass when HA is on.
	originNodeID := ""
	if haSvc != nil {
		originNodeID = nodeID
	}
	billingBatcher := llmservice.NewBillingWriteBatcher(sqlite.NewLLMBillingBatchRepo(provider, originNodeID))
	usageRecorder.SetBillingWriteBatcher(billingBatcher)
	attemptStore.SetBillingWriteBatcher(billingBatcher)
	if haSvc != nil && strings.TrimSpace(nodeID) == "" {
		log.Printf("[llm-init] HA enabled but node ID is empty: llm usage replication disabled on this node")
	} else if haSvc != nil {
		// Capture the seed cutoff before the live replicator starts: rows at or
		// below it are backfilled by the seed pass, rows above it flow through
		// the live buffer. Publishing the same row through both channels would
		// use two batch IDs and defeat the peers' idempotent batch ledger.
		seedCutoff, err := usageRepo.MaxUsageID(context.Background())
		if err != nil {
			log.Printf("[llm-init] read llm usage max id failed, skip usage sync seed this run: %v", err)
		}
		syncBuffer := newLLMUsageSyncBuffer(nodeID, haSvc.AppendLLMUsageBatch)
		usageRecorder.SetSyncSink(syncBuffer.Add)
		go syncBuffer.Run()
		if err == nil {
			go seedLLMUsageHAOps(context.Background(), haSvc, usageRepo, nodeID, seedCutoff)
		}
	}
	// Token Bank ledger replication. Its cutoff is a wall-clock instant rather
	// than a row id, because ledger ids are content-derived strings with no
	// ordering. Rows appended after this instant flow through the live buffer;
	// anything already in the table is backfilled by the seed pass.
	if haSvc != nil && strings.TrimSpace(nodeID) != "" {
		ledgerCutoff := time.Now().UTC()
		ledgerBuffer := newTokenBankLedgerSyncBuffer(nodeID, haSvc.AppendTokenBankLedgerBatch)
		TokenBankRepo.SetSyncSink(ledgerBuffer.Add)
		go ledgerBuffer.Run()
		go seedTokenBankLedgerHAOps(context.Background(), haSvc, TokenBankRepo, nodeID, ledgerCutoff)
	}
	if haSvc != nil && strings.TrimSpace(nodeID) != "" {
		// The price book is admin-managed and read on every proxied request, so
		// an edit that stayed local would leave each node charging — and
		// crediting — its own prices for the same model.
		haSvc.AttachTokenBankPriceBook(TokenBankRepo)
		TokenBankRepo.SetPriceBookSyncSink(func(rule sqlite.TokenBankPriceRule, deleted bool) {
			if deleted {
				if err := haSvc.AppendTokenBankPriceRuleDelete(context.Background(), rule.ID, time.Now().UTC()); err != nil {
					// Unlike the ledger buffer there is no retry queue here: the
					// rule row is already gone locally, so only the log and the
					// restart seed can surface the gap. The peer keeps serving
					// the stale price until the admin edits or re-deletes it.
					log.Printf("[llm-init] token bank price rule delete replicate failed: rule=%s err=%v (peers keep the old rule until the next edit or a re-delete)", rule.ID, err)
				}
				return
			}
			if err := haSvc.AppendTokenBankPriceRule(context.Background(), &rule); err != nil {
				log.Printf("[llm-init] token bank price rule replicate failed: rule=%s err=%v (the restart seed pass will republish it)", rule.ID, err)
			}
		})
		// The live sink only fires on writes made after this node started, so a
		// rule configured while the node ran standalone — or one whose append
		// hit a transient HA error — would otherwise never reach the peers and
		// each node would settle at its own prices. Deletes cannot be recovered
		// this way: the row is gone locally, so a delete whose append failed
		// needs a re-delete (the sink logs it loudly).
		go seedTokenBankPriceBookHAOps(context.Background(), haSvc, TokenBankRepo)
	}
	bindingMgr := ha.NewLLMBindingManager(nodeID, bindingRepo)
	// Expired leases/release tombstones and the Token Bank cache mirror share
	// one scheduler: the reconcile pass still runs at startup before the first
	// request reads a balance, while the 1-minute binding cleanup is staggered
	// off the same minute boundary as the app-level maintenance loops.
	llmSched := bgsched.New("hubcenter-llm")
	if TokenBankRepo != nil {
		if err := llmSched.Add(bgsched.Task{
			Name:         "token-bank-cache-reconcile",
			Interval:     tokenBankCacheReconcileInterval,
			RunOnStart:   true,
			InitialDelay: 2 * time.Second,
			Run: func(ctx context.Context) {
				if n := runTokenBankCacheReconcileOnce(ctx, TokenBankRepo); n > 0 {
					log.Printf("[llm-init] token bank cache reconcile: repaired %d account(s)", n)
				}
			},
		}); err != nil {
			log.Printf("[llm-init] register token bank cache reconcile: %v", err)
		}
	}
	if err := llmSched.Add(bgsched.Task{
		Name:         "llm-binding-cleanup",
		Interval:     time.Minute,
		InitialDelay: 7 * time.Second,
		Run: func(ctx context.Context) {
			bindingMgr.CleanupExpired(ctx)
		},
	}); err != nil {
		log.Printf("[llm-init] register llm binding cleanup: %v", err)
	}
	go llmSched.Run(context.Background())
	if haSvc != nil {
		bindingMgr.SetSyncBinding(haSvc.AppendLLMNodeBinding)
		// A binding op replicated from a peer (e.g. a release tombstone)
		// must evict the local caches or TryBind keeps trusting a stale
		// cached lease until its wall-clock expiry.
		haSvc.SetBindingInvalidator(bindingMgr.InvalidateCachedBinding)
	}

	// 4. Create proxy config
	proxyCfg := &llmservice.ProxyConfig{
		Service:     llmSvc,
		AuthChecker: authChecker,
		Cache:       llmpool.NewCache(nil, llmpool.CacheConfig{MemoryMaxEntries: 256, MemoryMaxBytes: 16 << 20}),
		Concurrency: llmpool.NewConcurrencyController(),
		Resilience:  llmpool.NewResilienceController(),
		Usage:       usageRecorder,
		Quotes:      llmservice.NewProxyQuoteStore(),
		Attempts:    attemptStore,
		// P0 (2026-09-09 review): this client carried InsecureSkipVerify:true
		// unconditionally, so every request to an LLM provider — prompts,
		// completions and the provider API key in the Authorization header —
		// could be read by anyone able to intercept the connection.
		//
		// Verification is now on by default. Operators whose provider presents
		// a private-CA certificate can install that CA in the system trust
		// store, and only as a last resort set
		// HUBCENTER_LLM_TLS_SKIP_VERIFY=true to restore the old behaviour
		// (logged once at startup).
		HTTPClient: &http.Client{
			// Non-streaming requests keep an overall 180s budget. Streaming
			// requests swap to proxyStreamingHTTPClient, which clears this
			// total timeout and relies on the transport's header timeout plus
			// the per-provider idle watchdog instead.
			Timeout:   180 * time.Second,
			Transport: newUpstreamHTTPTransport(llmTLSSkipVerify()),
		},
		NodeID: nodeID,
		CheckBinding: func(ctx context.Context, hubID, tenantID string) (bool, string) {
			ok, existing, err := bindingMgr.TryBind(ctx, hubID, tenantID)
			if err != nil {
				// On error, allow (fail-open for availability)
				return true, ""
			}
			if !ok && existing != nil {
				return false, existing.NodeID
			}
			return true, ""
		},
	}
	if haSvc != nil {
		proxyCfg.LookupNodeURL = haSvc.LookupNodeURL
		proxyCfg.ReleaseBinding = func(ctx context.Context, hubID, nodeID string) (int, error) {
			return bindingMgr.ReleaseBindingsForHubNode(ctx, hubID, nodeID, time.Now().UTC())
		}
		proxyCfg.LookupAccessPeer = haSvc.AccessPeer
		proxyCfg.SignPeerRequest = haSvc.SignPeerRequest
		proxyCfg.ClusterSecret = haSvc.ClusterSecret
		proxyCfg.ListAccessNodes = func() []llmservice.AccessNodeView {
			nodes := haSvc.ListAccessNodes()
			out := make([]llmservice.AccessNodeView, 0, len(nodes))
			for _, node := range nodes {
				out = append(out, llmservice.AccessNodeView{
					NodeID:    node.NodeID,
					Name:      node.Name,
					Host:      node.Host,
					Reachable: node.Reachable,
					Self:      node.Self,
				})
			}
			return out
		}
	}

	// 5. Create card store service
	cardStoreSvc := cardstore.NewService(cardTypeRepo, orderRepo, authRepo)
	cardStoreSvc.SetServiceGroupResolver(func(ctx context.Context, serviceGroupID string) (string, string, string) {
		reg, err := llmSvc.LoadRegistry(ctx)
		if err != nil {
			return serviceGroupID, "", ""
		}
		want := strings.TrimSpace(serviceGroupID)
		for _, group := range reg.ServiceGroups {
			if strings.EqualFold(strings.TrimSpace(group.ID), want) {
				return group.Name, group.AgentID, group.AgentName
			}
		}
		return serviceGroupID, "", ""
	})
	cardStoreSvc.SetServiceGroupCatalog(func(ctx context.Context) ([]cardstore.ServiceGroupRecord, string) {
		reg, err := llmSvc.LoadRegistry(ctx)
		if err != nil || reg == nil {
			return nil, ""
		}
		groups := make([]cardstore.ServiceGroupRecord, 0, len(reg.ServiceGroups))
		for _, group := range reg.ServiceGroups {
			id := strings.TrimSpace(group.ID)
			if id == "" || strings.EqualFold(id, llmservice.ExternalComputePermissionServiceGroupID) {
				continue
			}
			groups = append(groups, cardstore.ServiceGroupRecord{
				ID:           id,
				Name:         group.Name,
				AgentID:      group.AgentID,
				AgentName:    group.AgentName,
				AccessPolicy: group.AccessPolicy,
			})
		}
		return groups, strings.TrimSpace(reg.DefaultServiceGroupID)
	})
	if entrySvc != nil {
		cardStoreSvc.SetTenantVerifier(func(ctx context.Context, hubID, tenantID, email string) error {
			if ok, err := entrySvc.EmailHasHubTenantAdministratorLink(ctx, email, hubID, tenantID); err != nil {
				return err
			} else if ok {
				return nil
			}
			return fmt.Errorf("email %s is not a tenant administrator for hub=%s tenant=%s", email, hubID, tenantID)
		})
	}
	if err := ensureCardBackedServiceGroupsRequireGrant(context.Background(), cardStoreSvc, llmSvc); err != nil {
		log.Printf("[llm-init] failed to repair card-backed service group access policy: %v", err)
	}
	if err := ensureDefaultComputeCardTypes(context.Background(), cardStoreSvc, llmSvc); err != nil {
		log.Printf("[llm-init] failed to seed default compute card types: %v", err)
	}
	if haSvc != nil {
		// Seed only after defaults and policy repairs have completed. Otherwise a
		// fresh cluster can create its local catalog after the HA seed pass and
		// never publish those card types to the other HubCenter nodes.
		seedLLMCardTypeHAOps(context.Background(), haSvc, baseCardTypeRepo)
		seedLLMAuthorizationHAOps(context.Background(), haSvc, baseAuthRepo)
		seedLLMCardOrderHAOps(context.Background(), haSvc, baseOrderRepo)
		seedLLMRegistryHAOp(context.Background(), haSvc, system)
	}

	// Load payment config from system settings (admin configures via API)
	if raw, err := system.Get(context.Background(), "llm_cardstore_payment_config"); err == nil && raw != "" {
		var paymentCfg struct {
			PaymentMode string                              `json:"payment_mode"`
			Personal    corecardstore.PersonalPaymentConfig `json:"personal_payment"`
			Alipay      corecardstore.AlipayDirectConfig    `json:"alipay_direct"`
		}
		if json.Unmarshal([]byte(raw), &paymentCfg) == nil {
			personal, alipay := effectiveCardStorePaymentConfig(paymentCfg.PaymentMode, paymentCfg.Personal, paymentCfg.Alipay)
			cardStoreSvc.SetPaymentConfig(personal, alipay)
		}
	}

	// 6. Register LLM route hook — will be called during NewRouter
	statsSvc := llmservice.NewStatsService(usageRepo)
	httpapi.SetLLMAuthorizationSyncChecker(authChecker)
	llmservice.SetProviderBillingCatalog(func(ctx context.Context) []llmpool.ProviderBillingPolicy {
		return llmSvc.ListProviderBilling(ctx)
	})
	httpapi.SetLLMRouteHook(func(mux *http.ServeMux, adminService *auth.AdminService, hubService *hubs.Service, smHandlers *httpapi.SkillMarketHandlers) {
		if hubService != nil {
			proxyCfg.VerifyHubSecret = hubService.VerifyHubSecret
			cardStoreSvc.SetPublicBaseURLProvider(hubService.PublicBaseURL)
			cardStoreSvc.SetHubTenantResolver(hubService.ResolveHubTenantDisplayNames)
		}
		httpapi.RegisterLLMRoutes(mux, adminService, hubService, llmSvc, proxyCfg, authChecker, cardStoreSvc, statsSvc, smHandlers)
		if haSvc != nil {
			mux.HandleFunc("POST /api/internal/ha/llm/upstream", llmservice.UpstreamHopHandler(proxyCfg, haSvc.AuthenticatePeerRequest))
		}
	})

	log.Printf("[llm-init] LLM service module initialized (node=%s)", nodeID)

	return &LLMModule{
		Service:        llmSvc,
		AuthChecker:    authChecker,
		ProxyCfg:       proxyCfg,
		CardStoreSvc:   cardStoreSvc,
		BindingManager: bindingMgr,
		UsageRecorder:  usageRecorder,
		TokenBank:      TokenBankRepo,
	}, nil
}

// seedTokenBankPriceBookHAOps republishes price rules that predate the live
// replication sink or whose sink append failed. Batch-level dedup is by the
// rule id: a rule already present in the oplog is skipped, so repeated seed
// passes (every restart) republish nothing in steady state.
func seedTokenBankPriceBookHAOps(ctx context.Context, haSvc *ha.Service, repo *sqlite.TokenBankRepo) {
	if haSvc == nil || repo == nil {
		return
	}
	rules, err := repo.ListPriceRules(ctx)
	if err != nil {
		log.Printf("[llm-init] seed token bank price book HA ops failed: %v", err)
		return
	}
	seeded := 0
	for i := range rules {
		rule := rules[i]
		exists, err := haSvc.HasEntityVersion(ctx, ha.EntityTokenBankPriceBook, rule.ID)
		if err != nil {
			log.Printf("[llm-init] inspect token bank price book HA entity version failed: rule=%s err=%v", rule.ID, err)
			continue
		}
		if exists {
			continue
		}
		if err := haSvc.AppendTokenBankPriceRule(ctx, &rule); err != nil {
			log.Printf("[llm-init] seed token bank price book rule failed: rule=%s err=%v", rule.ID, err)
			continue
		}
		seeded++
	}
	if seeded > 0 {
		log.Printf("[llm-init] seeded token bank price book HA ops: count=%d", seeded)
	}
}

func seedLLMCardOrderHAOps(ctx context.Context, haSvc *ha.Service, repo cardstore.PurchaseOrderRepository) {
	if haSvc == nil || repo == nil {
		return
	}
	seeded := 0
	for offset := 0; ; {
		orders, total, err := repo.List(ctx, cardstore.OrderFilter{IncludeArchived: true, Limit: haSeedPageSize, Offset: offset})
		if err != nil {
			log.Printf("[llm-init] seed llm card order HA ops failed: %v", err)
			break
		}
		for _, order := range orders {
			if order == nil {
				continue
			}
			exists, err := haSvc.HasEntityVersion(ctx, ha.EntityLLMCardOrder, order.OrderNo)
			if err != nil {
				log.Printf("[llm-init] inspect llm card order HA entity version failed: order=%s err=%v", order.OrderNo, err)
				continue
			}
			if exists {
				continue
			}
			haSvc.AppendLLMCardOrder(ctx, order)
			seeded++
		}
		offset += len(orders)
		if len(orders) == 0 || offset >= total {
			break
		}
	}
	if seeded > 0 {
		log.Printf("[llm-init] seeded llm card order HA ops: count=%d", seeded)
	}
}

func seedLLMCardTypeHAOps(ctx context.Context, haSvc *ha.Service, repo cardstore.CardTypeRepository) {
	if haSvc == nil || repo == nil {
		return
	}
	items, err := repo.ListAll(ctx)
	if err != nil {
		log.Printf("[llm-init] seed llm card type HA ops failed: %v", err)
		return
	}
	seeded := 0
	for _, item := range items {
		if item == nil {
			continue
		}
		exists, err := haSvc.HasEntityVersion(ctx, ha.EntityLLMCardType, item.ID)
		if err != nil {
			log.Printf("[llm-init] inspect llm card type HA entity version failed: card_type=%s err=%v", item.ID, err)
			continue
		}
		if exists {
			continue
		}
		haSvc.AppendLLMCardType(ctx, item)
		seeded++
	}
	if seeded > 0 {
		log.Printf("[llm-init] seeded llm card type HA ops: count=%d", seeded)
	}
}

func seedLLMAuthorizationHAOps(ctx context.Context, haSvc *ha.Service, repo llmservice.TenantAuthorizationRepository) {
	if haSvc == nil || repo == nil {
		return
	}
	auths, err := repo.ListAll(ctx)
	if err != nil {
		log.Printf("[llm-init] seed llm authorization HA ops failed: %v", err)
		return
	}
	seeded := 0
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		exists, err := haSvc.HasEntityVersion(ctx, ha.EntityLLMTenantAuth, auth.ID)
		if err != nil {
			log.Printf("[llm-init] inspect llm authorization HA entity version failed: authorization=%s err=%v", auth.ID, err)
			continue
		}
		if exists {
			continue
		}
		haSvc.AppendLLMAuthorization(ctx, auth)
		seeded++
	}
	if seeded > 0 {
		log.Printf("[llm-init] seeded llm authorization HA ops: count=%d", seeded)
	}
}

func effectiveCardStorePaymentConfig(mode string, personal corecardstore.PersonalPaymentConfig, alipay corecardstore.AlipayDirectConfig) (corecardstore.PersonalPaymentConfig, corecardstore.AlipayDirectConfig) {
	switch mode {
	case corecardstore.PaymentModeSemiManual:
		if cardstoreHasEnabledPaymentChannel(personal) {
			return personal, corecardstore.AlipayDirectConfig{}
		}
		return corecardstore.PersonalPaymentConfig{}, alipay
	case corecardstore.PaymentModeAlipay:
		if strings.TrimSpace(alipay.AppID) != "" {
			return corecardstore.PersonalPaymentConfig{}, alipay
		}
		return personal, corecardstore.AlipayDirectConfig{}
	default:
		return personal, alipay
	}
}

func cardstoreHasEnabledPaymentChannel(cfg corecardstore.PersonalPaymentConfig) bool {
	for _, ch := range cfg.Channels {
		if ch.Enabled {
			return true
		}
	}
	return false
}

func ensureCardBackedServiceGroupsRequireGrant(ctx context.Context, cardStoreSvc *cardstore.Service, llmSvc *llmservice.Service) error {
	if cardStoreSvc == nil || llmSvc == nil {
		return nil
	}
	cardBackedGroups := map[string]struct{}{}
	cardTypes, err := cardStoreSvc.ListAllCardTypes(ctx)
	if err != nil {
		return err
	}
	for _, ct := range cardTypes {
		if ct == nil {
			continue
		}
		if groupID := strings.TrimSpace(ct.ServiceGroupID); groupID != "" {
			cardBackedGroups[groupID] = struct{}{}
		}
	}
	orders, _, err := cardStoreSvc.ListOrders(ctx, cardstore.OrderFilter{IncludeArchived: true, Limit: 10000})
	if err != nil {
		return err
	}
	for _, order := range orders {
		if order == nil {
			continue
		}
		if groupID := strings.TrimSpace(order.ServiceGroupID); groupID != "" {
			cardBackedGroups[groupID] = struct{}{}
		}
	}
	if len(cardBackedGroups) == 0 {
		return nil
	}
	var repaired []string
	if err := llmSvc.MutateRegistry(ctx, func(reg *llmservice.Registry) (bool, error) {
		if reg == nil {
			return false, nil
		}
		changed := false
		for i := range reg.ServiceGroups {
			groupID := strings.TrimSpace(reg.ServiceGroups[i].ID)
			if groupID == "" {
				continue
			}
			if _, ok := cardBackedGroups[groupID]; !ok {
				continue
			}
			if reg.ServiceGroups[i].AccessPolicy == llmservice.AccessPolicyGrantRequired {
				continue
			}
			reg.ServiceGroups[i].AccessPolicy = llmservice.AccessPolicyGrantRequired
			changed = true
			repaired = append(repaired, groupID)
		}
		return changed, nil
	}); err != nil {
		return err
	}
	if len(repaired) > 0 {
		log.Printf("[llm-init] repaired card-backed LLM service groups to grant_required: %s", strings.Join(repaired, ","))
	}
	return nil
}

func ensureDefaultComputeCardTypes(ctx context.Context, cardStoreSvc *cardstore.Service, llmSvc *llmservice.Service) error {
	if cardStoreSvc == nil || llmSvc == nil {
		return nil
	}
	serviceGroupID, ok := defaultComputeCardServiceGroupID(ctx, llmSvc)
	if !ok {
		log.Printf("[llm-init] skip default compute card types: no grant-required LLM service group configured")
		return nil
	}
	if err := cardStoreSvc.EnsureDefaultComputeCardTypes(ctx, serviceGroupID); err != nil {
		return err
	}
	return nil
}

func defaultComputeCardServiceGroupID(ctx context.Context, llmSvc *llmservice.Service) (string, bool) {
	reg, err := llmSvc.LoadRegistry(ctx)
	if err != nil || reg == nil {
		return "", false
	}
	if id := strings.TrimSpace(reg.DefaultServiceGroupID); id != "" {
		for _, group := range reg.ServiceGroups {
			if group.ID == id && group.AccessPolicy == llmservice.AccessPolicyGrantRequired {
				return group.ID, true
			}
		}
	}
	for _, group := range reg.ServiceGroups {
		if group.ID != "" && group.AccessPolicy == llmservice.AccessPolicyGrantRequired {
			return group.ID, true
		}
	}
	return "", false
}

func normalizeCardStoreTenantID(tenantID string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" || tenantID == "tenant_default" {
		return "default"
	}
	return tenantID
}

// llmTLSSkipVerify reports whether outbound LLM provider TLS verification is
// disabled. It defaults to false (verify). The escape hatch exists only for
// providers fronted by a private CA that cannot be installed system-wide, and
// its use is logged because it exposes prompts and provider API keys to any
// network observer. P0 of the 2026-09-09 review.
// newUpstreamHTTPTransport builds the shared HubCenter -> provider transport.
// The zero-value http.Transport only keeps 2 idle connections per host, which
// forces repeated TCP/TLS handshakes under concurrent streaming load. The
// header timeout bounds a silent upstream before headers arrive without
// capping how long a healthy stream may run.
func newUpstreamHTTPTransport(skipVerify bool) *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          512,
		MaxIdleConnsPerHost:   128,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: skipVerify},
	}
}

func llmTLSSkipVerify() bool {
	raw := strings.TrimSpace(os.Getenv("HUBCENTER_LLM_TLS_SKIP_VERIFY"))
	if raw == "" {
		return false
	}
	skip, err := strconv.ParseBool(raw)
	if err != nil {
		log.Printf("llm: ignoring unparseable HUBCENTER_LLM_TLS_SKIP_VERIFY=%q (TLS verification stays on)", raw)
		return false
	}
	if skip {
		log.Printf("llm: WARNING TLS certificate verification is DISABLED for LLM provider connections (HUBCENTER_LLM_TLS_SKIP_VERIFY=true); prompts and provider API keys are exposed to interception")
	}
	return skip
}
