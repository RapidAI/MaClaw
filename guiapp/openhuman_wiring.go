package guiapp

// openhuman_wiring.go wires the OpenHuman-inspired modules into the GUI layer.
// Each module has its own initialization and injection point.
//
// Modules wired here:
// ToolMemory below is only a per-tool rule cache; durable memory remains in
// corelib/memory.Store.
// - A3: ModelRouter (corelib/llm) — per-task model routing
// - A4: ToolMemory (corelib/tool) — per-tool persistent rules
// - A5: SituationReport (corelib/agent) — context injection
// - B1: StabilityDetector (corelib/memory) — recall boost/penalty (via store)
// - B2: Heartbeat (corelib/agent) — proactive notifications
// - B5: CostTracker (corelib/llm) — usage cost tracking
// - C5: InjectionGuard (corelib/security) — prompt injection detection
//
// TokenJuice (A1) is already wired in im_conversation_trim.go.
// EventBus (B4) and AgentRegistry (B3) are available but not yet consumed.
// MemoryTree (C1), Subconscious (C2), AutoFetch (C3), ForkContext (C4) are
// infrastructure-level and will be wired in dedicated init files.

import (
	"encoding/json"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/buddy/protocol"
	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/eventbus"
	cllm "github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/security"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// --- Module instances on IMMessageHandler ---

// openhumanModules holds lazily-initialized OpenHuman module instances.
type openhumanModules struct {
	modelRouter        *cllm.ModelRouter
	cachedAuxLLM       corelib.AuxiliaryLLMConfig // cached at init, avoids per-call loadConfig
	toolMemory         *coretool.ToolMemoryStore
	costTracker        *cllm.CostTracker
	injectionGuard     *security.InjectionGuard
	heartbeat          *agent.HeartbeatEngine
	subconsciousEngine *memory.SubconsciousEngine
	autoFetchEngine    *agent.AutoFetchEngine
	eventBus           *eventbus.Bus
}

// --- Initialization ---

// initOpenHumanModules initializes all OpenHuman-inspired modules.
// Called once during App startup (after initCoreInfra).
func (a *App) initOpenHumanModules() {
	cfg, err := a.LoadConfig()
	if err != nil {
		log.Printf("[openhuman] failed to load config: %v", err)
		cfg = corelib.AppConfig{}
	}

	// B4: Event Bus (initialized first — other modules can publish events)
	a.ohModules.eventBus = eventbus.New()

	// Cache auxiliary LLM config to avoid per-call loadConfig lock contention
	a.ohModules.cachedAuxLLM = cfg.AuxiliaryLLM

	// A3: Model Router
	a.reloadModelRouterFromConfig(cfg)

	// Pure-coding checkpoint sidecar budget from config.
	setCodingCheckpointSidecarMaxMB(cfg.CodingCheckpointSidecarMaxMB)

	// A4: Tool Memory
	toolMemPath := filepath.Join(corelib.MaclawDataDir(), "tool_rules.json")
	a.ohModules.toolMemory = coretool.NewToolMemoryStore(toolMemPath)
	log.Printf("[openhuman] tool memory initialized at %s", toolMemPath)

	// B5: Cost Tracker
	budgetLimit := 0.0 // unlimited by default
	if cfg.DailyLLMBudgetUSD > 0 {
		budgetLimit = cfg.DailyLLMBudgetUSD
	}
	a.ohModules.costTracker = cllm.NewCostTracker(budgetLimit)
	log.Printf("[openhuman] cost tracker initialized (budget=$%.2f)", budgetLimit)

	// C5: Injection Guard
	a.ohModules.injectionGuard = security.NewInjectionGuard()
	// Developer mode check deferred to first use (needs config reload)

	// B2: Heartbeat Engine
	a.ohModules.heartbeat = agent.NewHeartbeatEngine(5*time.Minute, func(alerts []agent.HeartbeatAlert) {
		for _, alert := range alerts {
			log.Printf("[heartbeat] %s: %s — %s", alert.Priority, alert.Title, alert.Body)
			a.emitEvent("heartbeat:alert", map[string]any{
				"id":       alert.ID,
				"priority": alert.Priority,
				"title":    alert.Title,
				"body":     alert.Body,
				"source":   alert.Source,
			})
			// The buddy glass is the point of a proactive alert: it is the
			// screen the person walks past without opening MaClaw. Priority
			// picks the colour and the TTL — a high alert holds the page
			// longer, a low one clears itself quickly.
			kind, ttl := buddyNoticeForPriority(alert.Priority)
			_ = a.BuddyPushNotice(alert.Title, alert.Body, kind, ttl)
		}
	})
	// Heartbeat checks will be added by other modules (SSH, background tasks, etc.)

	// C1: Memory Tree seal scheduler (background goroutine)
	go a.startMemoryTreeSealScheduler()

	// C2: Subconscious Engine (background goroutine)
	go a.startSubconsciousEngine()

	// C3: AutoFetch Engine (background goroutine, opt-in via config)
	go a.startAutoFetchEngine()
}

// buddyNoticeForPriority maps a heartbeat priority onto the buddy notice kind
// and TTL. A "high" alert is the one worth walking over to look at, so it stays
// up longest; a "low" one is a nudge that should not linger.
func buddyNoticeForPriority(priority string) (string, int) {
	switch priority {
	case "high":
		return string(protocol.NoticeAction), 120
	case "medium":
		return string(protocol.NoticeWarn), 60
	default:
		return string(protocol.NoticeInfo), 30
	}
}

// --- Model Router Integration ---

// routeLLMConfig applies model routing to the assistant profile.
// A turn that already resolved a loop role must not call this: the assistant
// assignment can name a different provider than that role. Use
// escalateRoleConfig for a post-tool upgrade.
func (h *IMMessageHandler) routeLLMConfig(task cllm.TaskType) corelib.MaclawLLMConfig {
	primary := h.getMaclawLLMConfig()
	return h.routeLLMConfigFromBase(task, primary)
}

// escalateRoleConfig upgrades a light turn without leaving the role that
// started it. Background and computer-use keep the model and hint they
// already pinned: a Hub inherit must not be rewritten to reasoning, and a
// local cost-route must not replace them. A foreground Hub role stays on
// Hub and only raises the workload hint. Any other role applies its own
// reasoning route. A Hub-looking active config does not abandon a non-Hub
// role. The assistant profile is not reread.
func (h *IMMessageHandler) escalateRoleConfig(roleBase, active corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	base := roleBase
	if strings.TrimSpace(base.Model) == "" && strings.TrimSpace(base.URL) == "" {
		base = active
	}
	// A model the MCP caller chose stays for the whole round. Tool use must
	// not replace it with the reasoning route, and a Hub hint must not move
	// the upstream model either.
	if maclawLLMRoleSkipsLocalRoute(base.Profile) || base.RouteSource == mcpCallerModelRoute {
		return active
	}
	if isHubManagedTurnConfig(h, base) {
		src := active
		if !isHubManagedTurnConfig(h, src) {
			src = base
		}
		return src.WithHubWorkloadHints(string(cllm.TaskReasoning), src.WorkflowTypeHint, src.PhaseKindHint)
	}
	return h.routeLLMConfigFromBase(cllm.TaskReasoning, base)
}

// llmRoleRequestIdentityChanged reports a change the next request's endpoint,
// credentials, or context budget must observe. A Hub TaskTypeHint change is
// not one of those.
func llmRoleRequestIdentityChanged(before, after corelib.MaclawLLMConfig) bool {
	return after.Model != before.Model ||
		after.URL != before.URL ||
		after.Key != before.Key ||
		after.Protocol != before.Protocol ||
		after.ProviderName != before.ProviderName ||
		after.ProviderID != before.ProviderID ||
		after.ContextLength != before.ContextLength
}

// llmRoleEscalationChanged reports a post-tool upgrade the next request must
// observe. A Hub hint change counts: the provider and model id stay put while
// Hub selects a stronger upstream model.
func llmRoleEscalationChanged(before, after corelib.MaclawLLMConfig) bool {
	if strings.TrimSpace(after.Model) == "" {
		return false
	}
	return llmRoleRequestIdentityChanged(before, after) || after.TaskTypeHint != before.TaskTypeHint
}

// routeCodingLLMConfig applies a request-level route to an already resolved
// coding profile snapshot. It must never re-read the assistant profile: coding
// profiles may be independent and callers may be executing a long-lived task
// that intentionally retains its start-time selection.
func (h *IMMessageHandler) routeCodingLLMConfig(task cllm.TaskType, primary corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	// A model the MCP caller chose stays on that pair. The reasoning route
	// must not replace it after the workbench takes the turn.
	if primary.RouteSource == mcpCallerModelRoute || primary.RouteSource == codingReviewModelRoute {
		return primary
	}
	return h.routeLLMConfigFromBase(task, primary)
}

func (h *IMMessageHandler) routeLLMConfigFromBase(task cllm.TaskType, primary corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	if isHubManagedTurnConfig(h, primary) {
		return primary
	}
	if h.app == nil || h.app.ohModules.modelRouter == nil {
		return primary
	}
	routed := h.app.ohModules.modelRouter.RouteWithAux(task, primary, h.app.ohModules.cachedAuxLLM)
	if routed.Model == primary.Model && routed.URL == primary.URL && routed.Key == primary.Key && routed.Protocol == primary.Protocol && routed.ProviderName == primary.ProviderName && routed.ContextLength == primary.ContextLength {
		return primary
	}
	// Routes only replace request-level details. Preserve profile attribution
	// and mark why this final model differs from its configured base choice.
	routed.Profile = primary.Profile
	routed.ProviderID = primary.ProviderID
	if routed.ProviderName == "" {
		routed.ProviderName = primary.ProviderName
	}
	routed.RouteSource = "route"
	routed.SupportsVision = h.routedConfigSupportsVision(primary, routed)
	return routed
}

// reloadModelRouterFromConfig rebuilds the in-process ModelRouter from AppConfig.
// Safe to call after PatchConfigFields(model_routes) so pure-coding route prefs
// pick up settings without restart.
func (a *App) reloadModelRouterFromConfig(cfg corelib.AppConfig) {
	if a == nil {
		return
	}
	if len(cfg.ModelRoutes) > 0 {
		routes := make(map[string]cllm.ModelRoute, len(cfg.ModelRoutes))
		for k, v := range cfg.ModelRoutes {
			routes[k] = cllm.ModelRoute{
				Model:         v.Model,
				URL:           v.URL,
				Key:           v.Key,
				Protocol:      v.Protocol,
				Provider:      v.Provider,
				ContextLength: v.ContextLength,
			}
		}
		if a.ohModules.modelRouter == nil {
			a.ohModules.modelRouter = cllm.NewModelRouter(routes)
		} else {
			a.ohModules.modelRouter.SetRoutes(routes)
		}
		invalidateCodingRouteCapabilitiesCache()
		log.Printf("[openhuman] model router reloaded with %d routes", len(routes))
		return
	}
	if a.ohModules.modelRouter == nil {
		a.ohModules.modelRouter = cllm.NewModelRouter(nil)
	} else {
		a.ohModules.modelRouter.SetRoutes(nil)
	}
	invalidateCodingRouteCapabilitiesCache()
	log.Printf("[openhuman] model router cleared (no model_routes)")
}

// modelRouteDecision is the observable outcome of turn/model routing for one
// agent loop (and optional mid-loop escalations).
func agentRouteFromModelRoute(d modelRouteDecision, cfg corelib.MaclawLLMConfig) agent.RouteDecision {
	return agent.RouteDecision{
		TaskType:         d.Task,
		Model:            cfg.Model,
		Provider:         cfg.ProviderName,
		Source:           d.Source,
		Reason:           d.Reason,
		Applied:          true,
		CostTier:         d.CostTier,
		CostRouteMode:    d.CostRouteMode,
		CostRouteApplied: d.CostRouteApplied,
		ThinkingPolicy:   d.ThinkingPolicy,
	}
}

type modelRouteDecision struct {
	Task      string `json:"task"`
	Source    string `json:"source"` // route | aux | primary | escalate
	Model     string `json:"model"`
	Provider  string `json:"provider,omitempty"`
	Reason    string `json:"reason"`
	Baseline  string `json:"baseline_model,omitempty"`
	Escalated bool   `json:"escalated,omitempty"`
	// Cost tier observation (OpenSquilla-inspired Phase 1–3).
	CostTier         string `json:"cost_tier,omitempty"`          // c0–c3
	CostRouteMode    string `json:"cost_route_mode,omitempty"`    // off|shadow|on
	CostRouteApplied bool   `json:"cost_route_applied,omitempty"` // Phase 2+ model/thinking apply
	ThinkingPolicy   string `json:"thinking_policy,omitempty"`    // off|low|high (Phase 3)
}

// applyTurnModelRoute classifies the user turn and selects a model via
// ModelRouter + auxiliary LLM. Returns primary unchanged when routing is
// unavailable or the decision stays on the primary model.
func (h *IMMessageHandler) applyTurnModelRoute(primary corelib.MaclawLLMConfig, userText string, ctx *LoopContext, attachments []MessageAttachment) (corelib.MaclawLLMConfig, modelRouteDecision) {
	decision := modelRouteDecision{
		Task:     string(cllm.TaskDefault),
		Source:   "primary",
		Model:    primary.Model,
		Provider: primary.ProviderName,
		Baseline: primary.Model,
		Reason:   "primary config",
	}
	if h == nil {
		return primary, decision
	}
	var router *cllm.ModelRouter
	var aux corelib.AuxiliaryLLMConfig
	if h.app != nil {
		router = h.app.ohModules.modelRouter
		aux = h.app.ohModules.cachedAuxLLM
	}
	hasImage := semanticTurnHasImageAttachment(attachments) || (ctx != nil && ctx.Runtime.VisionFallthrough)
	hints := cllm.ClassifyHints{HasAttachments: hasImage}
	if ctx != nil {
		if ctx.WorkflowAgentLoop || ctx.Kind == LoopKindBackground {
			hints.ToolHeavy = true
		}
		if ctx.Runtime.Execution.Layer != "" {
			// Execution router already tagged a non-trivial layer — prefer strong model.
			switch strings.ToLower(ctx.Runtime.Execution.TaskType) {
			case "coding", "browser", "ssh", "office", "workflow":
				hints.ToolHeavy = true
			}
		}
	}
	// Zip, voice, and other non-document files still need a strong model.
	// A selected PDF or office file must not: ToolHeavy becomes TaskReasoning,
	// Hub maps that to the code workload, and a datasheet question then sits
	// on "正在整理上下文并准备模型请求" for the thinking model's whole
	// time-to-first-token (production 2026-10-20: 35,366 tokens, 23.9s, no
	// tool call).
	heavyAttachment := !hasImage && attachmentForcesHeavyModel(attachments)
	if heavyAttachment {
		hints.ToolHeavy = true
	}
	// Classify the user's request, not host staging/OCR/failure notes. The
	// English word "image" in "[Host note: selected image …]" would otherwise
	// force TaskVision after a failed picker load.
	routeText := semanticUserIntentText(userText)
	var history []agent.ConversationEntry
	if ctx != nil {
		history = ctx.History
	}
	// 接口 and 终端 on a datasheet are pin names. This flag does not grant a
	// file read; it only keeps the turn off the code-tier thinking model.
	if !hasImage && !hints.ToolHeavy && !hints.ForceReasoning && turnHasNativeDocument(userText, attachments, history) {
		hints.DocumentRead = true
	}
	classified := cllm.ClassifyTurn(routeText, hints)
	// TaskDefault and TaskVision are not Hub workload classes. The heuristic
	// then reads 代码 in the system prompt and selects the code-tier thinking
	// model, which is the stall on a datasheet question (including 「然后」
	// and 「图片」 with no image attached).
	classified = keepDocumentReadOnChat(classified, hints)
	cost := cllm.DecideCostRoute(classified.Task, hints, classified.Reason)
	// Background, computer-use, and a model the MCP caller chose already
	// picked their model. Desktop cost routing must not replace it. Hub auto
	// still receives workload hints.
	callerKept := primary.RouteSource == mcpCallerModelRoute
	if maclawLLMRoleSkipsLocalRoute(primary.Profile) || callerKept {
		decision.Task = string(classified.Task)
		decision.Reason = classified.Reason + "; role model kept"
		if callerKept && !maclawLLMRoleSkipsLocalRoute(primary.Profile) {
			decision.Reason = classified.Reason + "; caller model kept"
		}
		decision.CostTier = string(cost.Tier)
		decision.CostRouteMode = string(cost.Mode)
		decision.CostRouteApplied = false
		decision.ThinkingPolicy = string(cost.Thinking)
		if cllm.CostRouteSurfaces(cost.Mode) {
			kept := "role"
			if callerKept && !maclawLLMRoleSkipsLocalRoute(primary.Profile) {
				kept = "caller"
			}
			log.Printf("[cost-route] mode=%s tier=%s task=%s model=%s applied=false reason=%s:%s",
				cost.Mode, cost.Tier, classified.Task, primary.Model, kept, primary.Profile)
		}
		if h.app != nil {
			h.app.recordLastModelRoute(decision)
		}
		if isHubManagedTurnConfig(h, primary) {
			return attachHubWorkloadHints(primary, classified.Task, ctx), decision
		}
		return primary, decision
	}
	if isHubManagedTurnConfig(h, primary) {
		decision.Task = string(classified.Task)
		decision.Reason = classified.Reason + "; hub-managed skip desktop cost-route"
		decision.CostTier = string(cost.Tier)
		decision.CostRouteMode = string(cost.Mode)
		decision.CostRouteApplied = false
		decision.ThinkingPolicy = string(cost.Thinking)
		if cllm.CostRouteSurfaces(cost.Mode) {
			log.Printf("[cost-route] mode=%s tier=%s task=%s model=%s applied=false reason=hub-managed",
				cost.Mode, cost.Tier, classified.Task, primary.Model)
		}
		if h.app != nil {
			h.app.recordLastModelRoute(decision)
		}
		return attachHubWorkloadHints(primary, classified.Task, ctx), decision
	}

	var cfg corelib.MaclawLLMConfig
	var source, reason string
	if cost.Mode == cllm.CostRouteOn {
		var detail string
		cfg, cost.Applied, source, detail = cllm.ApplyCostTierConfig(router, primary, aux, cost.Tier, cost.Mode)
		// Phase 3: bind extended thinking to tier when applying.
		cfg = cllm.ApplyThinkingPolicy(cfg, cost.Thinking)
		cost.Reason = detail + "; think=" + string(cost.Thinking)
		reason = classified.Reason + "; " + cost.Reason
	} else {
		cfg, _, source, reason = cllm.DecideTurn(router, primary, aux, routeText, hints)
		if cllm.CostRouteSurfaces(cost.Mode) {
			reason = reason + "; " + cost.Reason
		}
	}

	// A route can change only the model name. Do not let it inherit the
	// primary model's vision flag: image bytes require a confirmed final
	// provider/model pair.
	cfg.SupportsVision = h.routedConfigSupportsVision(primary, cfg)

	decision = modelRouteDecision{
		Task:             string(classified.Task),
		Source:           source,
		Model:            cfg.Model,
		Provider:         cfg.ProviderName,
		Baseline:         primary.Model,
		Reason:           reason,
		CostTier:         string(cost.Tier),
		CostRouteMode:    string(cost.Mode),
		CostRouteApplied: cost.Applied,
		ThinkingPolicy:   string(cost.Thinking),
	}
	if cllm.CostRouteSurfaces(cost.Mode) {
		log.Printf("[cost-route] mode=%s tier=%s think=%s task=%s model=%s→%s applied=%v",
			cost.Mode, cost.Tier, cost.Thinking, classified.Task, primary.Model, cfg.Model, cost.Applied)
	}
	if cfg.Model != primary.Model || cfg.URL != primary.URL || source != "primary" {
		log.Printf("[model-route] task=%s source=%s model=%s→%s reason=%q",
			classified.Task, source, primary.Model, cfg.Model, reason)
	} else {
		log.Printf("[model-route] task=%s source=%s model=%s reason=%q", classified.Task, source, cfg.Model, reason)
	}
	if h.app != nil {
		h.app.recordLastModelRoute(decision)
	}
	return cfg, decision
}

// keepDocumentReadOnChat pins a plain PDF or office question to chat.
// Coding cues, workflow/background turns, and a real image stay put.
// DocumentRead is set only when those are already false.
func keepDocumentReadOnChat(classified cllm.ClassifyResult, hints cllm.ClassifyHints) cllm.ClassifyResult {
	if !hints.DocumentRead {
		return classified
	}
	switch classified.Task {
	case cllm.TaskDefault, cllm.TaskVision:
		classified.Task = cllm.TaskFast
		classified.Reason += "; document question stays on chat"
	}
	return classified
}

// attachmentForcesHeavyModel is true for zip, audio, and other files that are
// not a native document. A PDF or office attachment is classified from the
// user's question instead of being forced onto the reasoning workload.
func attachmentForcesHeavyModel(attachments []MessageAttachment) bool {
	for _, item := range attachments {
		if strings.EqualFold(strings.TrimSpace(item.Type), "image") {
			continue
		}
		if attachmentIsNativeDocument(item) {
			continue
		}
		return true
	}
	return false
}

// turnHasNativeDocument reports a document the user is still asking about.
// That is the current picker, a document attachment, the historical picker
// marker in this same text, or a user history entry that still carries either
// marker. Images do not count. This is a model-tier signal, not a file grant.
func turnHasNativeDocument(userText string, attachments []MessageAttachment, history []agent.ConversationEntry) bool {
	// The current picker wins over an older datasheet. A historical marker in
	// this same text is only an echo of a previous selection.
	if promptHasSelectedDocument(userText) {
		return true
	}
	for _, item := range attachments {
		if attachmentIsNativeDocument(item) {
			return true
		}
	}
	if currentPickerHasOnlyNonDocuments(userText) {
		return false
	}
	if markerSectionHasDocument(userText, agent.FilePathPromptPrefixHistorical) {
		return true
	}
	return historyHasNativeDocument(history)
}

func currentPickerHasOnlyNonDocuments(userText string) bool {
	paths := agent.SelectedLocalFilePathsFromPrompt(userText)
	if len(paths) == 0 {
		return false
	}
	for _, path := range paths {
		if agent.IsDocumentFilePath(path) {
			return false
		}
	}
	return true
}

func attachmentIsNativeDocument(item MessageAttachment) bool {
	if strings.EqualFold(strings.TrimSpace(item.Type), "image") {
		return false
	}
	if agent.IsDocumentFilePath(item.FileName) {
		return true
	}
	return mimeIsNativeDocument(item.MimeType)
}

func mimeIsNativeDocument(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "application/pdf",
		"application/msword",
		"application/vnd.ms-excel",
		"application/vnd.ms-powerpoint",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"application/vnd.openxmlformats-officedocument.presentationml.presentation",
		"text/plain",
		"text/markdown",
		"text/csv",
		"application/json",
		"application/xml",
		"text/xml":
		return true
	default:
		return false
	}
}

// promptHasSelectedDocument reports a current picker document, such as a PDF.
// Image paths are not documents. Historical picker markers are ignored here
// because that helper must not look like a renewed local-file grant.
func promptHasSelectedDocument(userText string) bool {
	for _, path := range agent.SelectedLocalFilePathsFromPrompt(userText) {
		if agent.IsDocumentFilePath(path) {
			return true
		}
	}
	return false
}

// promptHasReferencedDocument reports a current or historical picker document
// in this text. The historical marker still does not authorize a file read.
func promptHasReferencedDocument(userText string) bool {
	if promptHasSelectedDocument(userText) {
		return true
	}
	return markerSectionHasDocument(userText, agent.FilePathPromptPrefixHistorical)
}

func historyHasNativeDocument(history []agent.ConversationEntry) bool {
	for _, entry := range history {
		if !strings.EqualFold(strings.TrimSpace(entry.Role), "user") {
			continue
		}
		if promptHasReferencedDocument(historyEntryText(entry.Content)) {
			return true
		}
	}
	return false
}

func historyEntryText(content interface{}) string {
	switch v := content.(type) {
	case string:
		return v
	case []interface{}:
		var b strings.Builder
		for _, block := range v {
			m, ok := block.(map[string]interface{})
			if !ok {
				continue
			}
			if kind, _ := m["type"].(string); kind != "text" && kind != "" {
				continue
			}
			if text, ok := m["text"].(string); ok {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(text)
			}
		}
		return b.String()
	default:
		return ""
	}
}

// markerSectionHasDocument reads only the path block after marker. A non-path
// line ends the block, so an injected document body cannot invent a hit.
func markerSectionHasDocument(text, marker string) bool {
	idx := strings.Index(text, marker)
	if idx < 0 {
		return false
	}
	rest := text[idx+len(marker):]
	rest = strings.TrimPrefix(rest, "\r\n")
	rest = strings.TrimPrefix(rest, "\n")
	for _, line := range strings.Split(rest, "\n") {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
		if trimmed == "" {
			continue
		}
		if !routingPathLine(trimmed) {
			break
		}
		if agent.IsDocumentFilePath(trimmed) {
			return true
		}
	}
	return false
}

func routingPathLine(s string) bool {
	if agent.IsDocumentFilePath(s) || agent.IsImageFilePath(s) {
		return true
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `\\`) {
		return true
	}
	if len(s) >= 3 {
		r0 := s[0]
		letter := (r0 >= 'A' && r0 <= 'Z') || (r0 >= 'a' && r0 <= 'z')
		if letter && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
			return true
		}
	}
	return false
}

func (h *IMMessageHandler) routedConfigSupportsVision(primary, cfg corelib.MaclawLLMConfig) bool {
	if cfg.SupportsVision && cfg.Model == primary.Model && cfg.URL == primary.URL && cfg.ProviderName == primary.ProviderName {
		return true
	}
	if h == nil || h.app == nil {
		// Standalone handlers have no provider catalogue to verify a changed
		// route. Preserve a known primary capability only; never assume that a
		// route-selected model accepts image input.
		return false
	}
	providerName := strings.TrimSpace(cfg.ProviderName)
	if providerName == "" {
		return false
	}
	for _, provider := range h.app.GetMaclawLLMProviders().Providers {
		if !strings.EqualFold(strings.TrimSpace(provider.Name), providerName) {
			continue
		}
		if strings.TrimSpace(cfg.URL) != "" && strings.TrimSpace(provider.URL) != "" &&
			!strings.EqualFold(strings.TrimRight(cfg.URL, "/"), strings.TrimRight(provider.URL, "/")) {
			return false
		}
		return corelib.ProviderSupportsVisionForModel(provider, cfg.Model)
	}
	return cfg.SupportsVision && cfg.Model == primary.Model && cfg.URL == primary.URL
}

func attachHubWorkloadHints(cfg corelib.MaclawLLMConfig, task cllm.TaskType, ctx *LoopContext) corelib.MaclawLLMConfig {
	workflowType, phaseKind := "", ""
	if ctx != nil && ctx.WorkflowAgentLoop {
		workflowType = strings.TrimSpace(ctx.WorkflowType)
		phaseKind = strings.TrimSpace(ctx.WorkflowPhaseKind)
		if phaseKind == "" {
			phaseKind = strings.TrimSpace(ctx.WorkflowPhaseID)
		}
	}
	return cfg.WithHubWorkloadHints(string(task), workflowType, phaseKind)
}

func isHubManagedTurnConfig(h *IMMessageHandler, cfg corelib.MaclawLLMConfig) bool {
	if corelib.IsHubManagedLLMEndpoint(cfg.URL, cfg.Model) {
		return true
	}
	if h == nil || h.app == nil {
		return false
	}
	for _, provider := range h.app.GetMaclawLLMProviders().Providers {
		if !provider.IsHubService {
			continue
		}
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(provider.URL), "/"), strings.TrimRight(strings.TrimSpace(cfg.URL), "/")) {
			return true
		}
	}
	return false
}

// escalateRunStateToReasoning upgrades a light turn to the reasoning model after
// tools appear. No-op when already on reasoning/primary-strong config.
// The upgrade starts from the role captured before light routing. It does not
// reread the assistant profile, which may name a different provider.
func (h *IMMessageHandler) escalateRunStateToReasoning(run *agentLoopRunState, why string) {
	if h == nil || run == nil || run.RouteEscalated {
		return
	}
	// Already on a non-light path — skip.
	switch strings.ToLower(strings.TrimSpace(run.RouteTask)) {
	case string(cllm.TaskReasoning), string(cllm.TaskDefault), string(cllm.TaskVision):
		if run.RouteSource == "primary" || run.RouteSource == "route" {
			// Still allow escalate when we started on aux/fast and task was mislabeled.
			if run.RouteSource != "aux" && run.RouteTask != string(cllm.TaskFast) && run.RouteTask != string(cllm.TaskSummary) && run.RouteTask != string(cllm.TaskIntent) {
				return
			}
		}
	}
	// Only escalate when the loop started on a lightweight path.
	light := run.RouteTask == string(cllm.TaskFast) ||
		run.RouteTask == string(cllm.TaskSummary) ||
		run.RouteTask == string(cllm.TaskIntent) ||
		run.RouteSource == "aux"
	if !light {
		return
	}
	before := run.ActiveConfig
	upgraded := h.escalateRoleConfig(run.RoleBase, run.ActiveConfig)
	if !llmRoleEscalationChanged(before, upgraded) {
		return
	}
	run.ActiveConfig = upgraded
	run.EffectiveTokenLimit = upgraded.EffectiveContextTokens()
	run.RouteTask = string(cllm.TaskReasoning)
	run.RouteSource = "escalate"
	run.RouteModel = upgraded.Model
	run.RouteProvider = upgraded.ProviderName
	run.RouteReason = why
	run.RouteEscalated = true
	if run.Telemetry != nil {
		run.Telemetry.Route = run.routeDecision()
	}
	if h.app != nil {
		h.app.recordLastModelRoute(run.routeDecision())
	}
	log.Printf("[model-route] escalate provider=%s model=%s→%s hint=%s→%s reason=%q",
		upgraded.ProviderName, before.Model, upgraded.Model, before.TaskTypeHint, upgraded.TaskTypeHint, why)
}

// --- Tool Memory Integration ---

// injectToolMemoryHint returns a hint string to prepend to tool results
// based on learned rules for this tool + context.
func (h *IMMessageHandler) injectToolMemoryHint(toolName, argsJSON string) string {
	if h.app == nil || h.app.ohModules.toolMemory == nil {
		return ""
	}
	// Parse args to extract context keys
	var args map[string]interface{}
	if argsJSON != "" {
		cleaned := coretool.CleanToolArguments(argsJSON)
		_ = json.Unmarshal([]byte(cleaned), &args)
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	contextKeys := coretool.ExtractContextKeys(toolName, args)
	return h.app.ohModules.toolMemory.InjectRules(toolName, contextKeys)
}

// learnToolRule records a learned rule after successful tool execution.
func (h *IMMessageHandler) learnToolRule(toolName, key, context, content string) {
	if h.app == nil || h.app.ohModules.toolMemory == nil {
		return
	}
	h.app.ohModules.toolMemory.LearnRule(toolName, key, context, content)
}

// flushToolMemory persists tool memory to disk.
func (h *IMMessageHandler) flushToolMemory() {
	if h.app == nil || h.app.ohModules.toolMemory == nil {
		return
	}
	h.app.ohModules.toolMemory.Flush()
}

// --- Cost Tracker Integration ---

// recordLLMCost records the cost of an LLM call from the response usage data.
func (h *IMMessageHandler) recordLLMCost(model string, inputTokens, outputTokens int) {
	if h.app == nil || h.app.ohModules.costTracker == nil {
		return
	}
	cost := h.app.ohModules.costTracker.Record(model, inputTokens, outputTokens)
	if cost > 0.01 { // only log significant costs
		log.Printf("[cost] %s: input=%d output=%d cost=$%.4f", model, inputTokens, outputTokens, cost)
	}
}

// isOverDailyBudget returns true if the daily LLM cost budget is exceeded.
func (h *IMMessageHandler) isOverDailyBudget() bool {
	if h.app == nil || h.app.ohModules.costTracker == nil {
		return false
	}
	return h.app.ohModules.costTracker.IsOverBudget()
}

// checkDailyBudgetGate blocks new agent turns when daily budget is exhausted.
// Returns (blocked, user-facing message). Soft-warns at 80% without blocking.
func (h *IMMessageHandler) checkDailyBudgetGate() (blocked bool, userMsg string) {
	if h == nil || h.app == nil || h.app.ohModules.costTracker == nil {
		return false, ""
	}
	ct := h.app.ohModules.costTracker
	if ct.BudgetLimit() <= 0 {
		return false, ""
	}
	if ct.IsOverBudget() {
		msg := ct.BudgetGateMessage()
		log.Printf("[cost] budget hard-stop: %s", ct.DailySummary())
		return true, msg
	}
	if ct.ShouldWarn() {
		log.Printf("[cost] budget warning (≥80%%): %s", ct.DailySummary())
	}
	return false, ""
}

// llmCostSessionSummary returns a human-readable cost summary for logging.
func (h *IMMessageHandler) llmCostSessionSummary() string {
	if h.app == nil || h.app.ohModules.costTracker == nil {
		return ""
	}
	return h.app.ohModules.costTracker.SessionSummary()
}

// --- Injection Guard Integration ---

// checkToolResultInjection scans a tool result for prompt injection attempts.
// Returns a warning prefix if injection is detected, empty string otherwise.
func (h *IMMessageHandler) checkToolResultInjection(toolName, result string) string {
	if h.app == nil || h.app.ohModules.injectionGuard == nil {
		return ""
	}
	alert := h.app.ohModules.injectionGuard.CheckToolResult(toolName, result)
	if alert == nil {
		return ""
	}
	log.Printf("[injection-guard] detected in %s result: pattern=%s category=%s confidence=%.2f",
		toolName, alert.Pattern, alert.Category, alert.Confidence)
	return security.AnnotateWarning(alert)
}

// --- Situation Report Integration ---

// buildSituationReport generates the current situation context for system prompt injection.
// No caching — the report is lightweight (<1ms) and must be per-user accurate.
func (h *IMMessageHandler) buildSituationReport(userID string) string {
	userID = strings.TrimSpace(userID)
	// CurrentTime stays zero. Minute time must not enter the system prompt.
	ctx := agent.SituationContext{}

	// Active workflow — legacy engine removed, always nil.

	// Active SSH sessions owned by this conversation. Another conversation's
	// session is not part of this turn's situation.
	if h.sshMgr != nil {
		ctx.ActiveSSHSessions = sshBoundSituationSessionIDs(h.sshMgr.List(), userID, sshSituationSessionAlive)
	}

	// Background tasks
	if h.localBgTaskMgr != nil {
		if tasks := h.localBgTaskMgr.List(); len(tasks) > 0 {
			for _, t := range tasks {
				if len(ctx.BackgroundTasks) >= 3 {
					break
				}
				if string(t.Status) == "running" {
					ctx.BackgroundTasks = append(ctx.BackgroundTasks, t.TaskID)
				}
			}
		}
	}

	// This turn belongs to one task. Name that task, and keep other tasks'
	// titles out of the report. A bare 「继续」 was reading those titles as
	// the work to resume.
	project := projectPathFromSessionOwnerID(userID)
	recoveryTitle, recoveryResumed := h.situationRecoveryTask(userID)
	if ctx.InFlightTask == "" {
		ctx.InFlightTask = situationCurrentTaskTitle(userID)
	}
	if ctx.InFlightTask == "" && recoveryTitle != "" {
		if recoveryResumed {
			ctx.InFlightTask = recoveryTitle
		} else {
			ctx.UnfinishedTask = recoveryTitle
		}
	}
	// The desktop chat and the process default are shared by every task that
	// lost its directory. While this session still has that interrupted run,
	// other outputs in the same folder are not its progress.
	sharedSession := project == "" || isProcessDefaultWorkspacePath(project)
	if h.currentMemoryStore() != nil && userID != "" && !(sharedSession && recoveryTitle != "") {
		ctx.RecentArtifacts = situationRecentArtifactTitles(
			h.currentMemoryStore().EntriesSince(time.Now().Add(-24*time.Hour)),
			userID,
		)
	}

	if !ctx.HasMeaningfulContext() {
		return ""
	}
	return agent.BuildSituationReport(ctx)
}

// situationCurrentTaskTitle is the task this session is already inside.
// The folder name is that task. Other sidebar titles are not.
func situationCurrentTaskTitle(userID string) string {
	project := projectPathFromSessionOwnerID(userID)
	if project == "" || isProcessDefaultWorkspacePath(project) {
		return ""
	}
	name := strings.TrimSpace(stripTaskDirTimestampSuffix(filepath.Base(project)))
	if strings.EqualFold(name, "workspace") {
		parent := normalizeProjectSessionPath(filepath.Dir(project))
		if parent == "" || parent == "." || isProcessDefaultWorkspacePath(parent) {
			return ""
		}
		name = strings.TrimSpace(stripTaskDirTimestampSuffix(filepath.Base(parent)))
	}
	if name == "" || name == "." || name == string(filepath.Separator) || strings.EqualFold(name, "workspace") {
		return ""
	}
	return name
}

// situationRecoveryTask is the interrupted run stored on this session.
// The folder name is a better title when the session has one. This fills
// the report when the live directory is only the shared default workspace.
// A bare 「继续」 is not a task name.
func (h *IMMessageHandler) situationRecoveryTask(userID string) (string, bool) {
	if h == nil || h.memory == nil {
		return "", false
	}
	slot := h.memory.GetUnfinishedSlot(userID)
	if slot == nil || slot.Status == agent.UnfinishedTaskSlotStatusCompleted {
		return "", false
	}
	title := strings.TrimSpace(slot.LastTask)
	if title == "" || bareContinuationUtterance(title) {
		return "", false
	}
	return title, slot.Status == agent.UnfinishedTaskSlotStatusResumed
}

// situationRecentArtifactTitles is this task's own recent output.
// Desktop task rows are stored as task_artifact with an empty owner, so an
// owner check lets every recent task title into every session. Those rows
// are the task list, not completed work, and a different task's file is
// not this turn's progress.
func situationRecentArtifactTitles(entries []memory.Entry, userID string) []string {
	userID = strings.TrimSpace(userID)
	project := projectPathFromSessionOwnerID(userID)
	type titled struct {
		title string
		at    time.Time
	}
	var items []titled
	for _, e := range entries {
		if memory.MapToCanonical(e.Category) != memory.CategoryTaskArtifact {
			continue
		}
		if owner := strings.TrimSpace(e.OwnerID); owner != "" && owner != userID {
			continue
		}
		if memory.IsDurableTaskManagementEntry(&e) {
			continue
		}
		if project == "" {
			if situationEntryOutsideDefaultWorkspace(e) {
				continue
			}
		} else if !situationArtifactInProject(e, project) {
			continue
		}
		title := strings.TrimSpace(e.Title)
		if title == "" {
			content := strings.TrimSpace(e.Content)
			if runes := []rune(content); len(runes) > 50 {
				title = string(runes[:50]) + "..."
			} else {
				title = content
			}
		}
		if title == "" {
			continue
		}
		at := e.UpdatedAt
		if at.IsZero() {
			at = e.CreatedAt
		}
		items = append(items, titled{title: title, at: at})
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].at.After(items[j].at)
	})
	out := make([]string, 0, min(len(items), 3))
	seen := make(map[string]struct{}, min(len(items), 3))
	for _, item := range items {
		if _, ok := seen[item.title]; ok {
			continue
		}
		seen[item.title] = struct{}{}
		out = append(out, item.title)
		if len(out) == 3 {
			break
		}
	}
	return out
}

// situationEntryOutsideDefaultWorkspace is a file that belongs to some task
// directory. The desktop session has no project of its own, so those files
// are other tasks. Files under the process default stay; that is this chat.
func situationEntryOutsideDefaultWorkspace(e memory.Entry) bool {
	home := corelib.EffectiveWorkspaceDir()
	if strings.TrimSpace(home) == "" {
		home = corelib.WorkspaceDir()
	}
	paths := make([]string, 0, 1+len(e.Tags))
	if strings.TrimSpace(e.SourceURL) != "" {
		paths = append(paths, e.SourceURL)
	}
	paths = append(paths, e.Tags...)
	for _, raw := range paths {
		if !situationLooksLikePath(raw) {
			continue
		}
		if home != "" && (isProcessDefaultWorkspacePath(raw) || situationPathInProject(raw, home)) {
			continue
		}
		return true
	}
	return false
}

func situationArtifactInProject(e memory.Entry, project string) bool {
	roots := situationProjectRoots(project)
	if len(roots) == 0 {
		return false
	}
	home := corelib.EffectiveWorkspaceDir()
	if strings.TrimSpace(home) == "" {
		home = corelib.WorkspaceDir()
	}
	matched := false
	for _, tag := range e.Tags {
		pathTag := situationTaskPath(tag)
		if pathTag == "" {
			continue
		}
		if situationPathInAnyRoot(pathTag, roots) {
			matched = true
			continue
		}
		// A file can sit in the shared default workspace and still name
		// another task in its tags. That tag is the task, not this session.
		if home != "" && (isProcessDefaultWorkspacePath(pathTag) || situationPathInProject(pathTag, home)) {
			continue
		}
		return false
	}
	if situationPathInAnyRoot(e.SourceURL, roots) {
		return true
	}
	return matched
}

// situationTaskPath is a directory tag. Keyed metadata such as
// working_dir:C:\... is not a task identity.
func situationTaskPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !situationLooksLikePath(raw) {
		return ""
	}
	if i := strings.Index(raw, ":"); i > 1 {
		return ""
	}
	return raw
}

// situationProjectRoots is the session directory plus its managed-task
// workspace sandbox. A session opened on that sandbox also owns the task
// root: workflow output is tagged with the task directory, while the file
// itself often lives outside the sandbox.
func situationProjectRoots(project string) []string {
	project = normalizeProjectSessionPath(project)
	if project == "" {
		return nil
	}
	roots := []string{project}
	if sandbox := taskWorkspaceSandbox(project); sandbox != "" {
		roots = append(roots, sandbox)
	}
	if isProcessDefaultWorkspacePath(project) || !strings.EqualFold(filepath.Base(project), "workspace") {
		return roots
	}
	parent := normalizeProjectSessionPath(filepath.Dir(project))
	if sameNormalizedPath(taskWorkspaceSandbox(parent), project) {
		roots = append(roots, parent)
	}
	return roots
}

func situationPathInAnyRoot(raw string, roots []string) bool {
	for _, root := range roots {
		if situationPathInProject(raw, root) {
			return true
		}
	}
	return false
}

func situationPathInProject(raw, project string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || project == "" || !situationLooksLikePath(raw) {
		return false
	}
	candidate := normalizeProjectSessionPath(raw)
	if candidate == "" {
		return false
	}
	if strings.EqualFold(candidate, project) {
		return true
	}
	return strings.HasPrefix(strings.ToLower(candidate), strings.ToLower(project)+string(filepath.Separator))
}

func situationLooksLikePath(raw string) bool {
	if strings.ContainsAny(raw, `/\`) {
		return true
	}
	return len(raw) >= 2 && raw[1] == ':'
}

// --- Event Bus Integration ---
// The event bus is available for new features to publish/subscribe domain events.
// Existing modules emit events through these helper methods.

// emitToolEvent publishes a tool execution event to the event bus.
func (h *IMMessageHandler) emitToolEvent(kind, toolName, result string) {
	if h.app == nil || h.app.ohModules.eventBus == nil {
		return
	}
	h.app.ohModules.eventBus.Publish(eventbus.ToolEvent{
		Kind:     kind,
		ToolName: toolName,
		Result:   truncateForEvent(result, 200),
	})
}

// emitMemoryEvent publishes a memory operation event.
func (h *IMMessageHandler) emitMemoryEvent(kind, entryID string) {
	if h.app == nil || h.app.ohModules.eventBus == nil {
		return
	}
	h.app.ohModules.eventBus.Publish(eventbus.MemoryEvent{
		Kind:    kind,
		EntryID: entryID,
	})
}

// emitAgentEvent publishes an agent loop event.
func (h *IMMessageHandler) emitAgentEvent(kind, userID, detail string) {
	if h.app == nil || h.app.ohModules.eventBus == nil {
		return
	}
	h.app.ohModules.eventBus.Publish(eventbus.AgentEvent{
		Kind:   kind,
		UserID: userID,
		Detail: detail,
	})
}

func truncateForEvent(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// isExternalSourceTool returns true for tools whose results come from
// external/untrusted sources (web pages, user files, shell output).
// Only these tools need prompt injection scanning.
func isExternalSourceTool(name string) bool {
	switch name {
	case "web_fetch", "web_search", "read_file", "bash", "ssh":
		return true
	}
	return false
}
