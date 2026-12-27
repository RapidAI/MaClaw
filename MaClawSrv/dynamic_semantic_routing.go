package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// srvIntentTreeHTTPTimeout is only a stuck-connection backstop. The unified
// classifier waits its full LLM budget (30s) on every path, including after
// an embedding guess. The 12s fusion default turned a slow hub reply into a
// degraded label and an empty tool list.
const srvIntentTreeHTTPTimeout = 35 * time.Second

// srvIntentMaxOutputTokens is the tree reply cap. The schema allows at most
// three short candidates. The chat default reserves 65536 output tokens at
// the hub before this control-plane call is allowed to start.
const srvIntentMaxOutputTokens = 512

// srvIntentReasoningMaxOutputTokens reserves enough headroom for models whose
// wire still emits a thinking trace when thinking is omitted or forced on
// (e.g. MiniMax DeepSeek-Flash/M3.1/M4, Kimi K3, GLM-5.3, Gemini 3/4), so the
// trace does not consume the entire budget before the JSON decision arrives.
const srvIntentReasoningMaxOutputTokens = 2048

type srvIntentPrincipalContextKey struct{}

// srvIntentTreeFunc classifies one utterance with the requesting principal's
// LLM. Tests replace it; production loads that principal's config.
type srvIntentTreeFunc func(ctx, parentCtx context.Context, p agentservice.Principal, systemPrompt, userText string) (string, error)

type srvIntentPrincipalID struct {
	tenantID string
	userID   string
}

// srvIntentLeaseTTL covers the fusion wait and a delayed start of the
// background tree. The principal is read once, at the start of that retry.
// srvIntentLeaseGrace keeps an expired principal visible as a tombstone so a
// different tenant who then says the same words cannot be billed for the
// first tenant's retry.
const (
	srvIntentLeaseTTL   = 2 * time.Minute
	srvIntentLeaseGrace = 2 * time.Minute
)

// srvPrincipalIntentClassifier is the same UnifiedIntentClassifier the GUI
// uses. Layer 2 (the shared embedding model) decides a plain weather lookup
// locally. Layer 3 runs only when that guess is ambiguous, and a timeout or
// protocol failure comes back as a classification result. Returning that
// failure as an error used to mark the turn managed with an empty tool list,
// so the model answered that it could not read live weather.
type srvPrincipalIntentClassifier struct {
	svc    *agentservice.Service
	client *http.Client
	uic    *intent.UnifiedIntentClassifier
	tree   srvIntentTreeFunc
	// clock is replaced by tests. Production uses time.Now.
	clock func() time.Time
	// embedderMu guards the last attached model so a second ready signal does
	// not wipe a warmup that is already running or finished.
	embedderMu sync.Mutex
	embedder   embedding.Embedder
	embedderAt time.Time
	// leases keeps the principal for a late tree verdict. That retry runs on
	// context.Background after the turn's deadline, so the request context is
	// gone. Entries are keyed by the utterance, then by tenant and user.
	leases srvIntentLeaseBook
}

// srvIntentLeaseBook is the in-flight utterance table. A mutex keeps the
// "exactly one principal" check atomic with inserts; sync.Map's Range can
// observe only one of two concurrent tenants.
type srvIntentLeaseBook struct {
	mu    sync.Mutex
	items map[string]map[srvIntentPrincipalID]srvIntentLease
}

// srvIntentLease is one principal's claim on an utterance. hubBot remembers
// that the turn was a hub bot, because a late tree retries on a background
// context that no longer carries the request marker. helpGroup is the same
// kind of sticky pin for MaClaw Help: an empty later remember does not clear it.
type srvIntentLease struct {
	until     time.Time
	hubBot    bool
	helpGroup string
}

// srvDynamicIntentClassifier is the process classifier so the embedding model
// can be attached after knowledge startup, the same late wiring the GUI uses.
var srvDynamicIntentClassifier *srvPrincipalIntentClassifier

func newSrvPrincipalIntentClassifier(svc *agentservice.Service) *srvPrincipalIntentClassifier {
	c := &srvPrincipalIntentClassifier{
		svc:    svc,
		client: &http.Client{Timeout: srvIntentTreeHTTPTimeout},
		leases: srvIntentLeaseBook{items: map[string]map[srvIntentPrincipalID]srvIntentLease{}},
	}
	c.tree = c.defaultIntentTree
	c.uic = intent.New(intent.Config{
		LLMContextFunc: c.classifyTree,
		LLMTimeout:     intent.DefaultLLMTimeout,
		// Match the desktop classifier. The 12s default (DefaultFusionTreeDeadline)
		// expired under a slow hub model and the turn continued with no tools.
		FusionTreeDeadline: intent.DefaultLLMTimeout,
	})
	return c
}

// srvIntentEmbedderRearm is how long an in-flight warmup owns the embedder.
// A ready signal inside that window used to call SetEmbedder again, which
// drops the generation and discards the anchors already being built.
const srvIntentEmbedderRearm = time.Minute

func (c *srvPrincipalIntentClassifier) setEmbedder(emb embedding.Embedder) {
	if c == nil || c.uic == nil {
		return
	}
	now := c.timeNow()
	c.embedderMu.Lock()
	defer c.embedderMu.Unlock()
	if !srvEmbedderAttachNeeded(c.embedder, emb, c.uic.Ready(), c.embedderAt, now) {
		return
	}
	c.embedder = emb
	c.embedderAt = now
	c.uic.SetEmbedder(emb)
}

func srvEmbedderAttachNeeded(current, next embedding.Embedder, ready bool, attachedAt, now time.Time) bool {
	if next == nil || embedding.IsNoop(next) {
		return false
	}
	if !sameSrvIntentEmbedder(current, next) {
		return true
	}
	if ready {
		return false
	}
	if attachedAt.IsZero() {
		return true
	}
	return !now.Before(attachedAt.Add(srvIntentEmbedderRearm))
}

func sameSrvIntentEmbedder(current, next embedding.Embedder) bool {
	currentAdapter, currentOK := current.(srvAIModelEmbedderAdapter)
	nextAdapter, nextOK := next.(srvAIModelEmbedderAdapter)
	return currentOK && nextOK && currentAdapter.manager == nextAdapter.manager
}

func attachSrvIntentEmbedder(emb embedding.Embedder) {
	if srvDynamicIntentClassifier == nil {
		return
	}
	srvDynamicIntentClassifier.setEmbedder(emb)
}

func (c *srvPrincipalIntentClassifier) ClassifyDynamicIntent(ctx context.Context, p agentservice.Principal, userText string) (intent.ClassificationResult, error) {
	if c == nil || c.uic == nil {
		return intent.ClassificationResult{}, fmt.Errorf("semantic intent classifier service is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.rememberPrincipal(p, userText, agentservice.HubBotLLMGroup(ctx), agentservice.OnlineHelpLLMGroup(ctx))
	ctx = context.WithValue(ctx, srvIntentPrincipalContextKey{}, p)
	result := c.uic.ClassifyContext(ctx, intent.MessageContext{Text: userText, UserID: p.UserID})
	return projectSrvReadOnlyLookupForPlanning(result), nil
}

func (c *srvPrincipalIntentClassifier) timeNow() time.Time {
	if c != nil && c.clock != nil {
		return c.clock()
	}
	return time.Now()
}

func (c *srvPrincipalIntentClassifier) rememberPrincipal(p agentservice.Principal, text string, hubBot bool, helpGroup string) {
	if c == nil || strings.TrimSpace(text) == "" || (p.TenantID == "" && p.UserID == "") {
		return
	}
	now := c.timeNow()
	c.leases.mu.Lock()
	defer c.leases.mu.Unlock()
	if c.leases.items == nil {
		c.leases.items = map[string]map[srvIntentPrincipalID]srvIntentLease{}
	}
	c.sweepLeasesLocked(now)
	bucket := c.leases.items[text]
	if bucket == nil {
		bucket = map[srvIntentPrincipalID]srvIntentLease{}
		c.leases.items[text] = bucket
	}
	id := srvIntentPrincipalID{tenantID: p.TenantID, userID: p.UserID}
	lease := bucket[id]
	// A bot pin stays for this utterance. A later non-bot remember of the
	// same principal must not clear it while the late tree can still run.
	if hubBot {
		lease.hubBot = true
	}
	// An empty group is "this call did not name one", not "clear the pin".
	if group := strings.TrimSpace(helpGroup); group != "" {
		lease.helpGroup = group
	}
	lease.until = now.Add(srvIntentLeaseTTL)
	bucket[id] = lease
}

func (c *srvPrincipalIntentClassifier) principalForLateTree(text string) (agentservice.Principal, bool) {
	if c == nil || text == "" {
		return agentservice.Principal{}, false
	}
	now := c.timeNow()
	c.leases.mu.Lock()
	defer c.leases.mu.Unlock()
	c.sweepLeasesLocked(now)
	bucket := c.leases.items[text]
	usable := 0
	tombstones := 0
	var found agentservice.Principal
	for id, lease := range bucket {
		if now.Before(lease.until) {
			usable++
			found = agentservice.Principal{TenantID: id.tenantID, UserID: id.userID}
			continue
		}
		tombstones++
	}
	// A tombstone means some other principal owned this utterance recently.
	// Returning the remaining live one would bill that tenant for a retry
	// that started under the expired principal.
	if usable != 1 || tombstones != 0 {
		return agentservice.Principal{}, false
	}
	return found, true
}

func (c *srvPrincipalIntentClassifier) sweepLeasesLocked(now time.Time) {
	for text, bucket := range c.leases.items {
		for id, lease := range bucket {
			if !now.Before(lease.until.Add(srvIntentLeaseGrace)) {
				delete(bucket, id)
			}
		}
		if len(bucket) == 0 {
			delete(c.leases.items, text)
		}
	}
}

func (c *srvPrincipalIntentClassifier) classifyTree(ctx, parentCtx context.Context, systemPrompt, userText string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	p, ok := principalFromIntentContext(ctx)
	if !ok {
		p, ok = principalFromIntentContext(parentCtx)
	}
	if !ok {
		p, ok = c.principalForLateTree(userText)
	}
	if !ok {
		return "", fmt.Errorf("semantic classifier principal is unavailable")
	}
	if c == nil || c.tree == nil {
		return "", fmt.Errorf("semantic intent classifier service is unavailable")
	}
	return c.tree(ctx, parentCtx, p, systemPrompt, userText)
}

func (c *srvPrincipalIntentClassifier) defaultIntentTree(ctx, parentCtx context.Context, p agentservice.Principal, systemPrompt, userText string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if c == nil || c.svc == nil {
		return "", fmt.Errorf("semantic intent classifier service is unavailable")
	}
	config, err := c.svc.GetRawUserConfig(ctx, p)
	if err != nil {
		return "", fmt.Errorf("load principal semantic classifier configuration: %w", err)
	}
	llmConfig, err := srvIntentRoleLLMConfig(config.AppConfig)
	if err != nil {
		return "", fmt.Errorf("resolve principal semantic classifier configuration: %w", err)
	}
	// The tree prompt mentions code, bugs, and functions. Without an intent
	// hint the hub reads that text and can send this call to the slow code
	// model, which misses the fusion budget. Third-party endpoints stay
	// unmarked: the hint must not turn them into hub-managed calls.
	// A hub bot bills through the owner's viewer token. The late tree no
	// longer has the turn context, so the lease keeps that call on the
	// same unpinned path Hub uses for a GUI viewer.
	llmConfig = c.hubBotLLMConfig(ctx, parentCtx, p, userText, llmConfig)
	llmConfig = srvIntentLLMConfig(llmConfig)
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	client := c.client
	if client == nil {
		client = &http.Client{Timeout: srvIntentTreeHTTPTimeout}
	}
	messages := []interface{}{
		map[string]string{"role": "system", "content": systemPrompt},
		map[string]string{"role": "user", "content": userText},
	}
	ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "maclawsrv-dynamic-semantic-intent"})
	response, err := agent.DoSimpleLLMRequestContextWithOptions(ctx, llmConfig, messages, client, srvIntentCallTimeout(ctx), agent.SimpleLLMRequestOptions{
		ResponseFormat:         intent.TreeResponseFormat(),
		PreserveResponseFormat: true,
	})
	if err != nil {
		return "", err
	}
	return response.Content, nil
}

func (c *srvPrincipalIntentClassifier) hubBotLLMConfig(ctx, parentCtx context.Context, p agentservice.Principal, userText string, cfg corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	if agentservice.HubBotLLMGroup(ctx) || agentservice.HubBotLLMGroup(parentCtx) || c.leaseHubBot(p, userText) {
		return agentservice.PinHubBotLLMServiceGroup(cfg)
	}
	group := strings.TrimSpace(agentservice.OnlineHelpLLMGroup(ctx))
	if group == "" {
		group = strings.TrimSpace(agentservice.OnlineHelpLLMGroup(parentCtx))
	}
	if group == "" {
		group = c.leaseHelpGroup(p, userText)
	}
	if group != "" {
		cfg.ServiceGroupID = group
	}
	return cfg
}

func (c *srvPrincipalIntentClassifier) leaseHubBot(p agentservice.Principal, text string) bool {
	if c == nil || strings.TrimSpace(text) == "" {
		return false
	}
	now := c.timeNow()
	c.leases.mu.Lock()
	defer c.leases.mu.Unlock()
	bucket := c.leases.items[text]
	lease, ok := bucket[srvIntentPrincipalID{tenantID: p.TenantID, userID: p.UserID}]
	if !ok || !now.Before(lease.until) {
		return false
	}
	return lease.hubBot
}

func (c *srvPrincipalIntentClassifier) leaseHelpGroup(p agentservice.Principal, text string) string {
	if c == nil || strings.TrimSpace(text) == "" {
		return ""
	}
	now := c.timeNow()
	c.leases.mu.Lock()
	defer c.leases.mu.Unlock()
	bucket := c.leases.items[text]
	lease, ok := bucket[srvIntentPrincipalID{tenantID: p.TenantID, userID: p.UserID}]
	if !ok || !now.Before(lease.until) {
		return ""
	}
	return strings.TrimSpace(lease.helpGroup)
}

// srvIntentRoleLLMConfig resolves the model that classifies a message.
//
// Classifying a message is the decision question, and the owner may have
// pinned a model for it. The flat current provider is the last resort: it is
// the route every other consumer of the configuration reads, so for an owner
// whose models are all third-party it is their own model, and for an owner
// who follows the service it is the service route.
//
// A role that cannot be resolved must not take the classifier down, so the
// next role and finally the flat route are tried in turn.
func srvIntentRoleLLMConfig(cfg corelib.AppConfig) (corelib.MaclawLLMConfig, error) {
	for _, role := range []string{agentservice.LLMRoleDecision, agentservice.LLMRoleForeground} {
		resolved, err := agentservice.ResolveLLMRole(cfg, role)
		if err == nil && strings.TrimSpace(resolved.URL) != "" && strings.TrimSpace(resolved.Model) != "" {
			return resolved, nil
		}
	}
	return agentservice.ResolveLLMConfig(cfg)
}

func srvIntentLLMConfig(cfg corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	if cfg.HubManaged || corelib.IsHubManagedLLMEndpoint(cfg.URL, cfg.Model) {
		// A hub request with no task type is classified from the prompt body.
		// The tree prompt mentions code and functions, which outweighs
		// "classify", so the call lands on the code model and misses the
		// fusion deadline. Pin the lightweight class. A third-party URL is
		// left unmarked: the hint helper also sets HubManaged.
		cfg = cfg.WithHubWorkloadHints(string(llm.TaskIntent), "", "")
	}
	// A pinned reasoning model is not rewritten by that class. Thinking on
	// this control-plane call is what blows the fusion budget. The chat turn
	// keeps the user's own setting; only this copy is turned off. Models
	// that reject thinking.type=disabled also need the room to emit that
	// trace, so they keep the caller's output cap.
	if !corelib.IsAlwaysOnThinkingModel(cfg) {
		cfg.ThinkingMode = "disabled"
		cfg.ReasoningEffort = "none"
		if corelib.ProbeNeedsReasoningRoom(cfg) {
			if cfg.MaxOutputTokens == 0 || cfg.MaxOutputTokens > srvIntentReasoningMaxOutputTokens {
				cfg.MaxOutputTokens = srvIntentReasoningMaxOutputTokens
			}
		} else {
			cfg.MaxOutputTokens = srvIntentMaxOutputTokens
		}
	} else if effort := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)); effort == "" || effort == "high" || effort == "xhigh" || effort == "max" || effort == "medium" {
		// Always-on thinking models reject thinking.type=disabled, but leaving
		// reasoning effort at medium/high/default burns the entire intake
		// budget on internal trace before emitting JSON. Pin the lowest legal
		// effort on control-plane classification calls.
		cfg.ReasoningEffort = "low"
	}
	return cfg
}

func srvIntentCallTimeout(ctx context.Context) time.Duration {
	timeout := srvIntentTreeHTTPTimeout
	if ctx == nil {
		return timeout
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return timeout
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return time.Millisecond
	}
	if remaining < timeout {
		return remaining
	}
	return timeout
}

func principalFromIntentContext(ctx context.Context) (agentservice.Principal, bool) {
	if ctx == nil {
		return agentservice.Principal{}, false
	}
	p, ok := ctx.Value(srvIntentPrincipalContextKey{}).(agentservice.Principal)
	if !ok || (p.TenantID == "" && p.UserID == "") {
		return agentservice.Principal{}, false
	}
	return p, true
}

// projectSrvReadOnlyLookupForPlanning applies the GUI lookup planning
// projection. A search/live_data hint at or above 0.70, including the
// degraded hint left when the tree times out after a local guess, still has
// to clear the shared 0.78 resolver floor or the governed web_search grant
// never appears. A protocol failure and every non-lookup label stay put:
// this projection must not mint a write.
func projectSrvReadOnlyLookupForPlanning(result intent.ClassificationResult) intent.ClassificationResult {
	if result.ControlPlaneFailure || result.Confidence < intent.EmbeddingLookupMinScore || !srvReadOnlyLookupFamily(result) {
		return result
	}
	result.Degraded = false
	if result.Confidence < agentservice.ReviewedIntentMinimumConfidence {
		result.Confidence = agentservice.ReviewedIntentMinimumConfidence
	}
	return result
}

func srvReadOnlyLookupFamily(result intent.ClassificationResult) bool {
	switch result.Primary {
	case intent.LabelSearch, intent.LabelLiveData:
	default:
		return false
	}
	for _, label := range result.Labels() {
		if label.IsNonCapabilityLabel() {
			continue
		}
		if label != intent.LabelSearch && label != intent.LabelLiveData {
			return false
		}
	}
	return true
}

// configureSrvDynamicSemanticRouting activates the reviewed
// information.search.web family (LabelSearch / LabelLiveData) via the host
// web-search provider, keeps information.lookup for published MCP/Skill
// contracts, and the host-owned
// information.current_time clock, knowledge.read.local store read,
// security.audit.read, information.fetch.web, fs.read.local, repo.inspect.vcs,
// document.read.local, fs.write.local, document.write.office (spreadsheet),
// shell.execute.local, agent.delegate.subtask, knowledge.ingest.local,
// memory.manage.agent, task.track.local, goal.manage.longrunning,
// template.manage.session, schedule.administer.local,
// knowledge.admin.maintenance, config.manage.self,
// session.manage.coding, and audio.transcribe.speech. GUI desktop families such as
// schedule.dispatch.channel live in the IM builtin
// catalog and are not copied here: this host has no IM catalog and no
// delivery-receipt worker. current_time, knowledge_read,
// audit_read (events plus principal conversation snippets), web_fetch,
// file_read (workspace text, native Office/PDF extract, optional search), git_inspect,
// document_read (one trusted current-turn attachment from host-published
// ingress), file_write (workspace overwrite/append with a host-owned
// local mutation receipt), office_write (workspace spreadsheet path+sheets
// with a host-owned local mutation receipt; not word/presentation, not
// office / write_excel soup), shell (workspace command plus optional
// timeout; cwd is host-fixed, not bash / project_path soup), delegate
// (task only; wait for a child receipt; started is not completed; child
// turns set delegate_child so they cannot nest), and knowledge_write (text XOR url XOR workspace
// path ingest with a host-owned local mutation receipt; file vs directory
// is decided by the filesystem type, not keywords), and memory_manage
// (content XOR query XOR id, or empty list, with a host-owned local
// mutation receipt; not knowledge read/ingest), and task_track (title
// create, id+status update, id delete, or empty list, with a host-owned
// local mutation receipt; not goal/delegate/schedule), goal_manage
// (objective create, empty get, status complete/failed, with a
// host-owned local mutation receipt; no continuation engine, budget, or
// pause/resume), and template_manage (name+coding_tool create, name get, empty
// list, with a host-owned local mutation receipt; no launch, yolo_mode,
// or session drive), and schedule_manage (name+task_action+hour create,
// id update/delete, empty list, with a host-owned local mutation
// receipt; no Delivery, list_targets, or fire), and knowledge_admin
// (empty list, id get, id+status enable/disable/delete, id+refresh,
// with a host-owned local mutation receipt; not read/ingest, no quality
// plan or snapshot soup), and config_manage (empty get,
// max_iterations or thinking_mode alone, with a host-owned local
// mutation receipt; provider/url/key/model switch is fail-closed),
// and session_manage (empty list, id get, with a host-owned local
// mutation receipt; drive/interrupt/send/launch are fail-closed),
// and audio_transcribe (empty object only; one trusted current-turn
// audio attachment plus the host ASR manager when the model file is
// present; no path/asr/minutes)
// are not satisfied by lookup. Other labels remain unmanaged until they have descriptors, policies,
// a lifecycle publisher, and receipt semantics. This function has no keyword
// fallback.
func configureSrvDynamicSemanticRouting(svc *agentservice.Service) error {
	registry, err := agentservice.NewReviewedDynamicCapabilityRegistry()
	if err != nil {
		return fmt.Errorf("create reviewed dynamic capability registry: %w", err)
	}
	classifier := newSrvPrincipalIntentClassifier(svc)
	srvDynamicIntentClassifier = classifier
	resolver := &agentservice.PrincipalIntentLabelCapabilityNeedResolver{
		Classifier:        classifier,
		Registry:          registry,
		Rules:             agentservice.ReviewedDynamicIntentCapabilityNeedRules(),
		MinimumConfidence: agentservice.ReviewedIntentMinimumConfidence,
		AmbientRetrieval:  true,
		ArchetypeBundles:  true,
	}
	if err := svc.ConfigureDynamicSemanticRouting(registry, resolver, agentservice.ReviewedDynamicCapabilityPolicyAdapter(), coretool.DefaultInvocationGrantTTL); err != nil {
		return fmt.Errorf("configure dynamic semantic routing: %w", err)
	}
	// SessionGovernedTask is Service-owned. Continuation replays only
	// planner-granted unfinished side-effect needs; read-only families settle
	// succeeded at plan time. fs.write.local, knowledge.ingest.local,
	// memory.manage.agent, task.track.local, goal.manage.longrunning,
	// template.manage.session, schedule.administer.local,
	// knowledge.admin.maintenance, config.manage.self, and
	// session.manage.coding stay
	// pending until the host local mutation receipt, then continue must not replay.
	return nil
}

// startSrvDynamicEffectReceiptWorker launches the generic receipt
// reconciliation loop for dynamic external/sensitive effects. No
// binding-specific receipt source is registered yet; the loop runs empty
// until a trusted channel/provider integration attaches one. The worker
// settles only through Service.ReconcileDynamicEffectReceiptSource, so it
// holds no grant, adapter name, or dispatch path.
func startSrvDynamicEffectReceiptWorker(ctx context.Context, svc *agentservice.Service) (*agentservice.DynamicEffectReceiptWorker, error) {
	worker, err := agentservice.NewDynamicEffectReceiptWorker(svc.ReconcileDynamicEffectReceiptSource, 0)
	if err != nil {
		return nil, fmt.Errorf("create dynamic effect receipt worker: %w", err)
	}
	worker.Logf = func(format string, args ...interface{}) {
		log.Printf("[semantic-effect-receipts] "+format, args...)
	}
	// With no source registered the loop would otherwise do nothing at all.
	// Expiring stale receipt waits is what keeps an unconfirmed operation from
	// parking in awaiting_receipt forever, where nothing -- including manual
	// resolution -- can reach it.
	worker.ExpireReceiptWaits = svc.ExpireDynamicEffectReceiptWaits
	if err := worker.Start(ctx); err != nil {
		return nil, fmt.Errorf("start dynamic effect receipt worker: %w", err)
	}
	return worker, nil
}
