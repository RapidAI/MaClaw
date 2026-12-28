// Package main contains the V2 workflow engine integration with the GUI layer.
package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/codingruntime"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// workflowV2Router is the V2 workflow router instance.
// Set during App initialization when workflow_engine_version == "v2".
type workflowV2State struct {
	router   *v2.WorkflowRouter
	machine  *v2.StateMachine
	store    v2.WorkflowStore
	registry *v2.TemplateRegistry
}

// initWorkflowV2 initializes the V2 workflow engine.
func (a *App) initWorkflowV2() *workflowV2State {
	log.Printf("[workflow-v2] initWorkflowV2 called")
	dbPath := filepath.Join(a.getMaclawBaseDir(), "workflow_v2.db")
	store, err := v2.NewSQLiteStore(dbPath)
	if err != nil {
		log.Printf("[workflow-v2] failed to init SQLite store: %v, falling back to memory", err)
		memStore := v2.NewMemoryStore()
		return a.buildWorkflowV2StateWithLLM(memStore)
	}
	log.Printf("[workflow-v2] initialized with SQLite store at %s", dbPath)
	return a.buildWorkflowV2StateWithLLM(store)
}

func (a *App) buildWorkflowV2StateWithLLM(store v2.WorkflowStore) *workflowV2State {
	st := buildWorkflowV2State(store)
	// Wire LLM-based confirm classifier.
	st.machine.SetConfirmClassifier(a.workflowV2ConfirmClassifier)
	if strings.TrimSpace(a.testHomeDir) != "" {
		st.machine.SetAllowTempTestPaths(true)
	}
	// Startup recovery over a single shared snapshot of the stored workflow
	// state: repair only the completed Ledger -> Workflow metadata handoff
	// (never starts a coding loop — the checkpoint holds completed result
	// references and the report only), then self-heal by suspending stale
	// active workflows left over from a previous session (e.g. app crash,
	// forced quit, or update restart). Without the suspension pass, the stale
	// active state causes routing conflicts when the user starts a new workflow.
	// Both passes run synchronously here — a stale workflow must be suspended
	// before the first user message is routed.
	staleCancelled := a.recoverWorkflowsOnStartup(st)
	log.Printf("[workflow-v2] engine ready: router=%v machine=%v store=%v", st.router != nil, st.machine != nil, st.store != nil)

	// On startup, dismiss any stale frontend workflow board state.
	// The frontend persists board state to ai_assistant_ui_state.db and restores it
	// on reload, but the backend workflow may have been cancelled or completed since then.
	// We emit a dismiss event so the frontend starts clean; if there's an active workflow,
	// the next user message will re-emit the correct phase_update via routeWithWorkflowV2.
	//
	// Skip the delayed emit if we already cancelled a stale workflow above — the state
	// is already clean, and the delayed emit could race with a new workflow the user
	// starts within the 500ms window.
	if !staleCancelled {
		go func() {
			time.Sleep(500 * time.Millisecond) // Wait for Wails runtime to be ready
			emitWorkflowV2Event(a, "workflow:suggest_maximize_dismiss", nil)
			emitWorkflowV2Event(a, "workflow:phase_update", nil)
			log.Printf("[workflow-v2] startup: emitted board reset to clear stale frontend state")
		}()
	}

	return st
}

// workflowStartupSnapshot is the single shared read of stored workflow state
// that the startup recovery passes consume. Listing every user and loading
// each state once (instead of once per pass) avoids a second full-store scan
// during startup; both passes keep their original per-user order and still
// perform their writes synchronously, before the first user message.
type workflowStartupSnapshot struct {
	// userIDs is the ordered result of one ListAllStoredUserIDs call. On a
	// listing error it holds the suspension pass's original fallback list.
	userIDs []string
	// states maps userID -> loaded state from a single store.Load per user.
	// A nil state means no row only when the corresponding loadErr is nil.
	states map[string]*v2.WorkflowState
	// loadErr preserves per-user Load failures so the suspension pass can
	// retry them instead of confusing a transient error with missing state.
	loadErr map[string]error
	// listErr reports that listing failed. The projection repair pass skips
	// entirely (its original behavior), while the suspension pass falls back
	// to userIDs and re-reads state per user.
	listErr bool
	// repaired marks users whose state the projection repair rewrote after the
	// snapshot was taken (a successful RecordOutput can complete the last
	// phase). The suspension pass re-reads those users instead of acting on
	// the stale snapshot copy.
	repaired map[string]bool
}

// loadWorkflowStartupSnapshot lists every stored user once and loads each
// workflow state once, for shared use by the startup recovery passes.
func (a *App) loadWorkflowStartupSnapshot(st *workflowV2State) *workflowStartupSnapshot {
	snap := &workflowStartupSnapshot{
		states:  map[string]*v2.WorkflowState{},
		loadErr: map[string]error{},
	}
	userIDs, err := st.machine.ListAllStoredUserIDs()
	if err != nil {
		log.Printf("[workflow-v2] startup: failed to list stored workflows: %v", err)
		log.Printf("[coding-runtime] list workflows for completed projection repair failed: %v", err)
		snap.listErr = true
		snap.userIDs = []string{"desktop-user"}
		return snap
	}
	snap.userIDs = userIDs
	for _, userID := range userIDs {
		state, loadErr := st.store.Load(userID)
		snap.states[userID] = state
		snap.loadErr[userID] = loadErr
	}
	return snap
}

// recoverWorkflowsOnStartup runs the two startup recovery passes over one
// shared snapshot: first the completed coding projection repair, then stale
// active workflow suspension. It returns true if a stale workflow was
// suspended (see cancelStaleWorkflowsOnStartup).
func (a *App) recoverWorkflowsOnStartup(st *workflowV2State) bool {
	if st == nil || st.machine == nil {
		return false
	}
	snap := a.loadWorkflowStartupSnapshot(st)
	a.repairCompletedCodingWorkflowProjections(st, snap)
	return a.cancelStaleWorkflowsOnStartup(st.machine, snap)
}

// suspendStaleWorkflowsOnStartup marks any active workflow from a previous session
// as suspended. Returns true if a workflow was suspended.
//
// Mechanism: App restart is a session boundary. Workflows depend on continuous
// interactive confirm/modify loops that are broken when the app closes. Without
// suspension, the router's Step 1 ("active workflow takes priority") hijacks the
// user's first message, routing it to the stale workflow's current phase instead
// of treating it as a fresh request.
//
// Suspension (vs cancellation): The workflow state and all completed phase outputs
// are preserved. The user can resume by saying "继续" (which the confirm classifier
// recognizes), or send an unrelated message which passes through to the agent loop.
// This preserves the user's work (requirements, design docs, etc.) while preventing
// automatic execution hijacking.
//
// snap is normally the shared startup snapshot (see recoverWorkflowsOnStartup);
// a nil snap falls back to listing users and loading state per user.
func (a *App) cancelStaleWorkflowsOnStartup(machine *v2.StateMachine, snap *workflowStartupSnapshot) bool {
	if machine == nil {
		return false
	}
	if snap == nil {
		snap = &workflowStartupSnapshot{}
		ids, err := machine.ListAllStoredUserIDs()
		if err != nil {
			log.Printf("[workflow-v2] startup: failed to list stored workflows: %v", err)
			ids = []string{"desktop-user"}
		}
		snap.userIDs = ids
	}

	suspended := false
	for _, userID := range snap.userIDs {
		// GetActive equivalent over the snapshot: a successfully loaded missing
		// row or a non-active workflow is skipped. Failed loads, users the repair
		// pass rewrote, and users never snapshotted get a fresh GetActive read.
		state, ok := snap.states[userID]
		if !ok || snap.loadErr[userID] != nil || snap.repaired[userID] {
			state = machine.GetActive(userID)
		} else if state != nil && state.Status != v2.StatusActive {
			state = nil
		}
		if state == nil {
			continue
		}
		if state.Suspended {
			// Already suspended from a previous startup — still counts as "handled"
			suspended = true
			continue
		}
		if err := machine.SuspendWorkflow(userID); err != nil {
			log.Printf("[workflow-v2] startup: failed to suspend workflow %s (user=%s): %v", state.ID, userID, err)
			// Fallback: try to cancel or delete to prevent hijacking
			if cancelErr := machine.Cancel(userID); cancelErr != nil {
				_ = machine.DeleteState(userID)
			}
			suspended = true
			continue
		}
		log.Printf("[workflow-v2] startup: suspended workflow %s (user=%s, type=%s, phase=%d, age=%s)",
			state.ID, userID, state.Type, state.CurrentPhase, time.Since(state.UpdatedAt).Truncate(time.Second))
		suspended = true
	}

	if suspended {
		go func() {
			time.Sleep(500 * time.Millisecond)
			emitWorkflowV2Event(a, "workflow:suggest_maximize_dismiss", nil)
			emitWorkflowV2Event(a, "workflow:phase_update", nil)
		}()
	}
	return suspended
}

// workflowV2ConfirmClassifier uses LLM to classify user intent during workflow confirmation.
// Retries once on transient errors. An unavailable classifier does not guess from wording.
func (a *App) workflowV2ConfirmClassifier(phaseContext, userText string) string {
	hubClient := a.hubClient()
	if hubClient == nil {
		return ""
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return ""
	}

	req := LLMClassifyRequest{
		SystemPrompt:      v2.ConfirmClassifierSystemPrompt,
		UserMessage:       v2.BuildConfirmClassifierUserPrompt(phaseContext, userText),
		TimeoutSec:        12,
		Tag:               "workflow-confirm-v2",
		PreferLightweight: true,
	}

	// Try up to 2 times (initial + 1 retry) with a short backoff.
	var result *LLMClassifyResult
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		result, err = handler.LLMClassify(ctx, req)
		cancel()
		if err == nil {
			break
		}
		if attempt == 0 {
			log.Printf("[workflow-v2] confirm classifier attempt 1 failed: %v, retrying in 2s", err)
			time.Sleep(2 * time.Second)
		}
	}
	if err != nil || result == nil {
		log.Printf("[workflow-v2] confirm classifier LLM failed after retry: %v", err)
		return ""
	}
	intent := v2.ParseConfirmClassifierResponse(result.Text)
	log.Printf("[workflow-v2] confirm classifier: text=%q → intent=%q (latency=%s)", userText, intent, result.Latency.Round(time.Millisecond))
	return intent
}

func buildWorkflowV2State(store v2.WorkflowStore) *workflowV2State {
	registry := v2.NewTemplateRegistry()
	v2.RegisterBuiltinTemplates(registry)
	machine := v2.NewStateMachine(store, registry)
	router := v2.NewWorkflowRouter(machine, registry, nil) // no LLM confirm for now
	// Populate the template-keyword-driven explicit hint registry so that
	// inferExplicitWorkflowHint works for ALL templates, not just PPT.
	SetExplicitHintTemplates(registry)
	return &workflowV2State{
		router:   router,
		machine:  machine,
		store:    store,
		registry: registry,
	}
}

// intentLabelToTemplateType maps UIC intent labels that don't directly
// correspond to template registry type names. This bridges the vocabulary gap
// between the intent classifier (which uses domain labels like "office") and
// the template registry (which uses specific type names like "presentation_design").
//
// Only workflow-candidate labels need mapping here. Non-workflow labels (ssh,
// search, etc.) are passed through for veto purposes and don't need mapping.
//
// TODO: When more mappings accumulate, move to IntentDefinition.MappedWorkflowType
// field in corelib/intent/definitions.go so it's part of the unified intent data.
func intentLabelToTemplateType(label string) string {
	switch label {
	case "office":
		return "presentation_design"
	default:
		return ""
	}
}

// workflowHintExclusionPatterns are verbs/patterns that indicate the user is
// operating on an EXISTING artifact (open, read, send, delete) rather than
// requesting to CREATE a new one. This is a closed set — there are only a few
// ways to reference an existing file. In contrast, creation patterns are open-ended
// ("做"/"搞"/"弄"/"帮我来个"/...) and cannot be enumerated.
//
// Design principle: exclude the finite set of non-creation actions rather than
// enumerate the infinite set of creation actions.
var workflowHintExclusionPatterns = []string{
	// File operations — user is acting on an existing artifact
	"打开", "读取", "查看", "看看", "阅读", "浏览", "预览",
	"发送", "发给", "转发", "分享",
	"删除", "移除", "清理",
	"截图", "截屏",
	// Modification — ambiguous (could be "modify existing" vs "create new"),
	// conservatively excluded to avoid false-positive workflow triggers
	"修改", "编辑", "更新",
	// Content processing — when combined with a template keyword (e.g. "总结这个PPT"),
	// usually means operating on existing material, not creating from scratch.
	// Ambiguous cases (e.g. "做竞品分析总结") fall through to UIC for accurate classification.
	"总结", "翻译", "转换",
	// English equivalents
	"open", "read", "view", "preview", "send", "forward", "delete", "remove",
	"edit", "modify", "update", "summarize", "translate", "convert", "screenshot",
}

// inferExplicitWorkflowHint detects explicit template signals from user text by
// matching template Keywords. This is a fast pre-router heuristic (~0ms) that
// provides a high-confidence hint before the full UIC classification (~7s).
//
// Logic: if the message contains a strong template keyword AND does NOT contain
// an exclusion pattern (file operations, read/send/delete), return that template
// type as hint. The exclusion set is finite and stable; the creation intent set
// is open and need not be enumerated.
//
// Returns the template type string if matched, empty otherwise.
func inferExplicitWorkflowHint(text string) string {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" || utf8.RuneCountInString(lower) < 3 {
		return ""
	}
	// Step 1: Match a strong template keyword.
	reg := getExplicitHintRegistry()
	if reg == nil {
		return ""
	}
	matched := reg.matchStrongKeyword(lower)
	if matched == "" {
		return ""
	}
	// Step 2: Check exclusion — if the message looks like a file operation on
	// an existing artifact rather than a creation request, don't hint.
	for _, excl := range workflowHintExclusionPatterns {
		if containsWorkflowHintExclusion(lower, excl) {
			return ""
		}
	}
	return matched
}

// explicitHintRegistry caches strong keywords from templates for fast matching.
// The entries slice is populated once at init time and never modified after,
// so no mutex is needed for reads.
type explicitHintRegistry struct {
	entries []explicitHintEntry
}

type explicitHintEntry struct {
	keyword           string // lowercased
	workflowType      string
	needsWordBoundary bool // true for short ASCII keywords that would substring-match common words
}

var globalExplicitHintRegistry *explicitHintRegistry
var globalExplicitHintRegistryOnce sync.Once

// getExplicitHintRegistry returns the hint registry, lazy-initializing it from
// builtin templates if SetExplicitHintTemplates was not called (e.g. in tests).
func getExplicitHintRegistry() *explicitHintRegistry {
	globalExplicitHintRegistryOnce.Do(func() {
		if globalExplicitHintRegistry == nil {
			// Lazy init from builtin templates for test and fallback scenarios.
			registry := v2.NewTemplateRegistry()
			v2.RegisterBuiltinTemplates(registry)
			SetExplicitHintTemplates(registry)
		}
	})
	return globalExplicitHintRegistry
}

// SetExplicitHintTemplates populates the hint registry from template keywords.
// Called once during initialization when the TemplateRegistry is ready.
func SetExplicitHintTemplates(templates *v2.TemplateRegistry) {
	if templates == nil {
		return
	}
	reg := &explicitHintRegistry{}
	for _, typ := range templates.AllTypes() {
		tmpl := templates.Get(typ)
		if tmpl == nil {
			continue
		}
		// SemanticOnly templates are explicitly designed to NOT be activated
		// via keyword matching — they require IUM LLM classification.
		if tmpl.SemanticOnly {
			continue
		}
		for _, kw := range tmpl.Keywords {
			kwLower := strings.ToLower(strings.TrimSpace(kw))
			if kwLower == "" {
				continue
			}
			// Only include "strong" keywords: >=3 CJK chars, or uppercase
			// abbreviations (PPT, SWOT, PRD), or multi-word phrases.
			if isStrongExplicitKeyword(kwLower) {
				reg.entries = append(reg.entries, explicitHintEntry{
					keyword:           kwLower,
					workflowType:      tmpl.Type,
					needsWordBoundary: needsWordBoundaryMatch(kwLower),
				})
			}
		}
	}
	globalExplicitHintRegistry = reg
}

func isStrongExplicitKeyword(kw string) bool {
	if kw == "powerpoint" {
		return true
	}
	// Uppercase abbreviations (original case was lowered, check if short and ASCII)
	if len(kw) >= 2 && len(kw) <= 6 && isASCIIAlpha(kw) {
		return true // PPT, SWOT, PRD etc
	}
	// CJK-heavy strings (>=3 runes that are CJK)
	cjkCount := 0
	for _, r := range kw {
		if r >= 0x4E00 && r <= 0x9FFF {
			cjkCount++
		}
	}
	if cjkCount >= 3 {
		return true // 幻灯片, 演示文稿, 商业计划, 竞品分析, etc.
	}
	// Multi-word English phrases
	if strings.Contains(kw, " ") && len(kw) >= 8 {
		return true // "slide deck", "business plan", etc.
	}
	return false
}

func isASCIIAlpha(s string) bool {
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

// needsWordBoundaryMatch returns true for short ASCII keywords that could
// accidentally substring-match common English words (e.g. "dd" in "add",
// "bp" in "subproject"). CJK keywords don't need this because CJK characters
// are inherently word-boundary-separated in text.
func needsWordBoundaryMatch(kw string) bool {
	// Only pure-ASCII short keywords need word boundary.
	// CJK keywords (幻灯片, 演示文稿) don't — they're self-delimiting.
	if !isASCIIAlpha(kw) {
		return false
	}
	return len(kw) <= 4 // "dd"(2), "bp"(2), "ppt"(3), "prd"(3), "qa"(2), "swot"(4)
}

func (r *explicitHintRegistry) matchStrongKeyword(lowerText string) string {
	for _, entry := range r.entries {
		if entry.needsWordBoundary {
			// Short ASCII keywords require word-boundary matching to avoid
			// false positives like "dd" matching "add" or "bp" matching "subproject".
			if containsWordBoundary(lowerText, entry.keyword) {
				return entry.workflowType
			}
		} else {
			if strings.Contains(lowerText, entry.keyword) {
				return entry.workflowType
			}
		}
	}
	return ""
}

// containsWordBoundary checks if keyword appears in text at a word boundary.
// A word boundary is: start/end of string, space, punctuation, or CJK character.
// The keyword is guaranteed to be pure ASCII (from isASCIIAlpha + needsWordBoundary),
// so strings.Index byte positions correctly delimit the keyword. We only need
// proper UTF-8 decoding for the boundary characters adjacent to the keyword.
func containsWorkflowHintExclusion(lowerText, exclusion string) bool {
	exclusion = strings.ToLower(strings.TrimSpace(exclusion))
	if exclusion == "" {
		return false
	}
	if isASCIIAlpha(exclusion) {
		return containsWordBoundary(lowerText, exclusion)
	}
	return strings.Contains(lowerText, exclusion)
}
func containsWordBoundary(text, keyword string) bool {
	idx := 0
	for {
		pos := strings.Index(text[idx:], keyword)
		if pos < 0 {
			return false
		}
		absPos := idx + pos
		endPos := absPos + len(keyword)

		// Check left boundary: decode the rune ending at absPos.
		leftOK := absPos == 0
		if !leftOK {
			r, _ := utf8.DecodeLastRuneInString(text[:absPos])
			leftOK = r != utf8.RuneError && isWordBoundaryChar(r)
		}

		// Check right boundary: decode the rune starting at endPos.
		rightOK := endPos >= len(text)
		if !rightOK {
			r, _ := utf8.DecodeRuneInString(text[endPos:])
			rightOK = isWordBoundaryChar(r)
		}

		if leftOK && rightOK {
			return true
		}
		idx = absPos + 1
		if idx >= len(text) {
			return false
		}
	}
}

func isWordBoundaryChar(r rune) bool {
	return r == ' ' || r == '	' || r == '\n' || r == ',' || r == '.' ||
		r == '!' || r == '?' || r == ';' || r == ':' || r == '"' || r == '\'' ||
		r == '(' || r == ')' || r == '[' || r == ']' || r == '{' || r == '}' ||
		r == '/' || r == '-' || r == '_' || unicode.IsPunct(r) || unicode.IsSpace(r) ||
		(r >= 0x4E00 && r <= 0x9FFF) || // CJK char is always a boundary
		(r >= 0x3000 && r <= 0x303F) // CJK punctuation
}

// routeWithWorkflowV2 is the V2 replacement for routeWorkflowIMMessage.
// Returns a workflowIMRouteResult compatible with the existing entry context.
func (h *IMMessageHandler) routeWithWorkflowV2(msg IMUserMessage, trimmed string) workflowIMRouteResult {
	// Wizard「无工作流」handoff: this message must not be intercepted or start
	// a workflow — pass it straight through to the agent loop. Additive: only
	// messages carrying the one-shot host flag take this exit. The bypass is
	// intentionally total for this message: it also skips explicit
	// `__workflow_choice__` command handling and other in-router command
	// branches — the wizard's「无」selection is authoritative for the handoff
	// message, so a flagged choice command is treated as plain task text.
	if msg.NoWorkflowInterception {
		log.Printf("[workflow-v2] routing bypassed (no_workflow_interception): user=%s", msg.UserID)
		return workflowIMRouteResult{}
	}
	// The session wave repeats the chat task. It is not a review reply, a retry
	// command, or phase input. The state machine would otherwise confirm, revise,
	// or cancel an open workflow, or replace the wave with a form or a barrier.
	if sessionRoundTurn(msg.Text, msg.Platform) || sessionRoundTurn(trimmed, msg.Platform) {
		log.Printf("[workflow-v2] routing bypassed (session round continuation): user=%s", msg.UserID)
		return workflowIMRouteResult{}
	}
	wf := h.getWorkflowV2()
	if wf == nil {
		log.Printf("[workflow-v2] routeWithWorkflowV2: wf is nil, app=%v app.workflowV2=%v", h.app != nil, h.app != nil && h.app.workflowV2 != nil)
		return workflowIMRouteResult{}
	}

	// --- Handle experiment orchestrator control commands ---
	if resp := h.handleExperimentOrchestratorCommand(msg.UserID, trimmed); resp != nil {
		return workflowIMRouteResult{Response: resp}
	}

	// --- Deliver pending experiment notifications ---
	if notif, ok := h.pendingExperimentNotification.LoadAndDelete(msg.UserID); ok {
		if notifStr, ok := notif.(string); ok && notifStr != "" {
			// Prepend the notification to whatever response will be generated
			// For now, deliver it immediately as a standalone response
			return workflowIMRouteResult{Response: &IMAgentResponse{Text: notifStr}}
		}
	}

	// Coding implementation resume: 重试失败 / 继续执行 (before review / router).
	if retryRoute := h.tryQueueCodingExecRetryCommand(msg.UserID, trimmed); retryRoute != nil {
		return *retryRoute
	}

	// Review replies must be handled before generic router matching. Otherwise
	// short confirms like "继续推进" or implementation requests at the coding
	// task-breakdown gate can be misrouted as a fresh task or a new workflow.
	if h.app != nil && h.app.workflowEngine != nil && h.app.workflowEngine.IsAwaitingReview(msg.UserID) {
		if resp := h.handleWorkflowReview(h.app.workflowEngine, msg.UserID, trimmed, msg.Platform); resp != nil {
			return workflowIMRouteResult{Response: resp}
		}
		// A marker set above was armed by this review decision, including a
		// repair loop that leaves the phase pending review. A stale marker was
		// cleared when review handling began.
		if marker, ok := h.workflowAgentLoopMarker.Load(msg.UserID); ok {
			if enabled, _ := marker.(bool); enabled {
				if _, promptOK := h.stashedPhasePrompt.Load(msg.UserID); !promptOK {
					if phasePrompt := h.app.workflowEngine.BuildPhasePrompt(msg.UserID); strings.TrimSpace(phasePrompt) != "" {
						h.stashedPhasePrompt.Store(msg.UserID, phasePrompt)
					} else if wf.machine != nil {
						if state := wf.machine.GetActive(msg.UserID); state != nil {
							if phasePrompt := v2.BuildPhasePrompt(state); strings.TrimSpace(phasePrompt) != "" {
								h.stashedPhasePrompt.Store(msg.UserID, phasePrompt)
							}
						}
					}
				}
				return workflowIMRouteResult{WorkflowAgentLoop: true}
			}
		}
		if h.app.workflowEngine.IsAwaitingReview(msg.UserID) {
			if barrier := h.reviewBarrierResponse(h.app.workflowEngine, msg.UserID); barrier != nil {
				return workflowIMRouteResult{Response: barrier}
			}
		}
	}

	// --- Handle pending coding complexity choice ---
	if choice := h.handleCodingComplexityCommand(msg, trimmed); choice != nil {
		return *choice
	}
	if h.hasPendingTemplateSubAgentExecution(msg.UserID) {
		log.Printf("[workflow-v2] template SubAgent mode awaiting user task: user=%s", msg.UserID)
		return workflowIMRouteResult{WorkflowAgentLoop: true}
	}

	log.Printf("[workflow-v2] routing: user=%s text_len=%d", msg.UserID, len([]rune(trimmed)))

	// VE group executor messages should not trigger workflow creation.
	// They execute specific tasks delegated by the group conversation —
	// workflow routing is for user-initiated tasks only.
	// Background tasks (scheduled, auto-picked) also bypass workflow.
	if msg.Platform == "ve_group_executor" || msg.IsBackground {
		return workflowIMRouteResult{}
	}

	var attachments []v2.Attachment
	for _, a := range msg.Attachments {
		attachments = append(attachments, v2.Attachment{Type: a.Type, Name: a.FileName})
	}

	// Workflows are started only from the workflow panel. Ordinary messages must
	// never be classified or matched as a new workflow; this path only continues
	// an already active workflow. Panel launches are handled above as explicit
	// workflow choice commands.
	if wf.machine == nil || wf.machine.GetActive(msg.UserID) == nil {
		return workflowIMRouteResult{}
	}

	result := wf.router.Route(msg.UserID, trimmed, attachments)

	switch result.Target {
	case v2.RouteToAgentLoop:
		log.Printf("[workflow-v2] route_result: user=%s target=agent_loop", msg.UserID)
		return workflowIMRouteResult{}

	case v2.RouteToWorkflow:
		if result.HandleResult != nil {
			// Active workflow handled the message
			return h.handleWorkflowV2Action(msg, result.HandleResult)
		}
		// A message unrelated to the active workflow may match a template in the
		// generic router. Do not turn that into an implicit workflow launch.
		return workflowIMRouteResult{}
	}

	return workflowIMRouteResult{}
}

func (h *IMMessageHandler) startNewWorkflowV2(msg IMUserMessage, routeResult *v2.RouteResult) workflowIMRouteResult {
	wf := h.getWorkflowV2()
	if wf == nil {
		return workflowIMRouteResult{}
	}

	// Cancel any existing workflow and reset the frontend dashboard before starting a new one.
	// Without this, the old workflow's phase progress (completed checkmarks) bleeds into the new panel.
	if prevState := wf.machine.GetActive(msg.UserID); prevState != nil {
		wf.machine.Cancel(msg.UserID)
		h.workflowV2Adapters.Delete(msg.UserID)
		h.clearCodingExecCheckpoint(msg.UserID)
		emitWorkflowV2Event(h.app, "workflow:phase_update", map[string]interface{}{
			"id":             prevState.ID,
			"status":         string(v2.StatusCancelled),
			"type":           prevState.Type,
			"project_path":   workflowEventProjectPath(prevState),
			"event_scope_id": h.app.getEventScopeID(prevState.UserID),
		})
		emitWorkflowV2Event(h.app, "workflow:suggest_maximize_dismiss", map[string]interface{}{
			"event_scope_id": h.app.getEventScopeID(prevState.UserID),
			"project_path":   workflowEventProjectPath(prevState),
		})
		log.Printf("[workflow-v2] cancelled previous workflow before starting new one: user=%s", msg.UserID)
	} else {
		// No active workflow, but a durable checkpoint may still linger from a prior run.
		h.clearCodingExecCheckpoint(msg.UserID)
	}

	// Resolve working directory with the same chain as ProjectDirBar / tools /
	// system prompt. Never prefer config.Projects (GetCurrentProjectPath) over
	// the user-visible top-bar working directory — that mismatch made agents
	// list home or unrelated trees while the UI showed another path.
	projectPath := strings.TrimSpace(routeResult.ProjectPath)
	if projectPath == "" || projectPath == "." {
		projectPath = h.workflowStartProjectPathForOwner(msg.UserID)
	}
	// Ensure project path is ASCII-safe for SubAgent (LLMs struggle with Chinese paths)
	if projectPath != "" {
		cleaned := v2.TruncateToValidPathChars(projectPath)
		if cleaned != "" {
			projectPath = cleaned
		}
	}
	if projectPath == "" {
		projectPath = "."
	}

	state, err := wf.machine.Create(msg.UserID, routeResult.WorkflowType, projectPath, msg.Text)
	if err != nil {
		// If project path was rejected (temp/test directory), retry with "." for non-coding workflows
		if routeResult.WorkflowType != "coding" && projectPath != "." {
			log.Printf("[workflow-v2] Create failed with path %q, retrying with '.': %v", projectPath, err)
			state, err = wf.machine.Create(msg.UserID, routeResult.WorkflowType, ".", msg.Text)
		}
		if err != nil {
			log.Printf("[workflow-v2] Create failed: user=%s type=%s err=%v", msg.UserID, routeResult.WorkflowType, err)
			return workflowIMRouteResult{}
		}
	}

	log.Printf("[workflow-v2] started: user=%s type=%s project=%s id=%s", msg.UserID, state.Type, state.ProjectPath, state.ID)
	resetUnattendedWorkflowContinuations(msg.UserID)

	// Run the first phase and return its output directly as the response.
	// The phase runs as a single agent loop call — loop ends, output returned.
	// User sees the document and the workflow waits for their next message.
	// Note: emitWorkflowV2Progress is called inside runWorkflowV2Phase (both
	// the form path and the agent-loop path), so no need to call it here.
	return h.runWorkflowV2Phase(msg.UserID, state, "")
}

func (h *IMMessageHandler) handleWorkflowV2Action(msg IMUserMessage, hr *v2.HandleResult) workflowIMRouteResult {
	if hr == nil {
		return workflowIMRouteResult{}
	}
	switch hr.Action {
	case v2.ActionShowForm:
		if h.unattendedTurn(msg.UserID) {
			if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
				if err := wf.machine.SkipPhaseForm(msg.UserID); err != nil {
					log.Printf("[workflow-v2] unattended form skip failed: user=%s err=%v", msg.UserID, err)
				}
				if fresh := wf.machine.GetActive(msg.UserID); fresh != nil {
					hr.State = fresh
				}
			}
			log.Printf("[workflow-v2] unattended form skipped user=%s", msg.UserID)
			return h.runWorkflowV2Phase(msg.UserID, hr.State, "")
		}
		if hr.Phase != nil && hr.Phase.InputSchema != nil {
			prefilled := h.prefillWorkflowFormFields(msg.UserID, hr.Phase, msg.Text)
			hr.PrefilledData = prefilled
			h.emitWorkflowV2PhaseForm(msg.UserID, hr.State, hr.Phase, prefilled)
			h.emitWorkflowV2Progress(msg.UserID, hr.State)
			return workflowIMRouteResult{Response: &IMAgentResponse{Text: "请在右侧任务面板填写信息后提交。"}}
		}
		return h.runWorkflowV2Phase(msg.UserID, hr.State, "")
	case v2.ActionRunPhase:
		// Confirmation is a Workflow boundary, not merely a template convention.
		// A persisted/custom phase may carry subagent execution metadata while it
		// still requires review. Keep that phase on the document-producing path;
		// do not mark it executing or arm the write-capable runtime until the
		// StateMachine has advanced it after an explicit confirmation.
		if hr.Phase != nil && hr.Phase.NeedsConfirm {
			return h.runWorkflowV2Phase(msg.UserID, hr.State, "")
		}
		if hr.Phase != nil {
			switch hr.Phase.ExecMode {
			case v2.ExecModeSubAgent:
				log.Printf("[workflow-v2] ActionRunPhase: ExecMode=subagent for phase=%s", hr.Phase.ID)
				if wf := h.getWorkflowV2(); wf != nil {
					if err := wf.machine.MarkPhaseExecuting(msg.UserID); err != nil {
						log.Printf("[workflow-v2] MarkPhaseExecuting failed: %v", err)
					}
					if fresh := wf.machine.GetActive(msg.UserID); fresh != nil {
						hr.State = fresh
					}
				}
				h.emitWorkflowV2Progress(msg.UserID, hr.State)
				// Pure sticky coding must not steal the workflow implementation turn.
				h.clearPendingPureCodingTemplateExecution(msg.UserID)
				h.pendingV2SubAgentExecution.Store(msg.UserID, true)
				h.workflowOriginalRequest.Store(msg.UserID, "执行编码任务")
				h.workflowAgentLoopMarker.Store(msg.UserID, true)
				return workflowIMRouteResult{WorkflowAgentLoop: true, WorkflowDocPhase: false}
			case v2.ExecModeRemoteSubAgent:
				log.Printf("[workflow-v2] ActionRunPhase: ExecMode=remote_subagent for phase=%s", hr.Phase.ID)
				if resp := h.launchRemoteExperimentOrchestrator(msg.UserID, hr.State); resp != nil {
					return workflowIMRouteResult{Response: resp}
				}
				log.Printf("[workflow-v2] RemoteExperimentOrchestrator launch failed, falling back to agent loop")
			case v2.ExecModeAutoFromPrev:
				log.Printf("[workflow-v2] ActionRunPhase: ExecMode=auto_from_prev for phase=%s, auto-completing", hr.Phase.ID)
				if h.unattendedTurn(msg.UserID) {
					return h.finishUnattendedAutoFromPrev(msg, hr)
				}
				if wf := h.getWorkflowV2(); wf != nil {
					if updatedState := wf.machine.GetActive(msg.UserID); updatedState != nil {
						h.emitWorkflowV2Progress(msg.UserID, updatedState)
					}
				}
				return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流已完成"}}
			default:
				log.Printf("[workflow-v2] ActionRunPhase: ExecMode=default for phase=%s, running as agent loop", hr.Phase.ID)
			}
		}
		return h.runWorkflowV2Phase(msg.UserID, hr.State, "")
	case v2.ActionModify:
		return h.runWorkflowV2Phase(msg.UserID, hr.State, hr.ModifyHint)
	case v2.ActionConfirmed:
		h.emitWorkflowV2Progress(msg.UserID, hr.State)
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "所有阶段已完成！工作流结束。"}}
	case v2.ActionCancelled:
		h.workflowV2Adapters.Delete(msg.UserID)
		h.clearCodingExecCheckpoint(msg.UserID)
		if hr.State != nil {
			emitWorkflowV2Event(h.app, "workflow:phase_update", map[string]interface{}{"id": hr.State.ID, "status": string(v2.StatusCancelled), "type": hr.State.Type, "project_path": workflowEventProjectPath(hr.State), "event_scope_id": h.app.getEventScopeID(hr.State.UserID)})
		} else {
			emitWorkflowV2Event(h.app, "workflow:phase_update", nil)
		}
		emitWorkflowV2Event(h.app, "workflow:suggest_maximize_dismiss", map[string]interface{}{
			"event_scope_id": h.app.getEventScopeID(msg.UserID),
			"project_path":   projectPathFromSessionOwnerID(msg.UserID),
		})
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流已取消"}}
	case v2.ActionCancelAndExecute:
		h.workflowV2Adapters.Delete(msg.UserID)
		h.clearCodingExecCheckpoint(msg.UserID)
		originalRequest := ""
		if hr.State != nil {
			originalRequest = hr.State.Summary
		}
		log.Printf("[workflow-v2] ActionCancelAndExecute: user=%s original_len=%d", msg.UserID, len([]rune(originalRequest)))
		if hr.State != nil {
			emitWorkflowV2Event(h.app, "workflow:phase_update", map[string]interface{}{"id": hr.State.ID, "status": string(v2.StatusCancelled), "type": hr.State.Type, "project_path": workflowEventProjectPath(hr.State), "event_scope_id": h.app.getEventScopeID(hr.State.UserID)})
		} else {
			emitWorkflowV2Event(h.app, "workflow:phase_update", nil)
		}
		emitWorkflowV2Event(h.app, "workflow:suggest_maximize_dismiss", map[string]interface{}{
			"event_scope_id": h.app.getEventScopeID(msg.UserID),
			"project_path":   projectPathFromSessionOwnerID(msg.UserID),
		})
		if originalRequest != "" {
			h.pendingCancelExecuteRequest.Store(msg.UserID, originalRequest)
		}
		return workflowIMRouteResult{SkipNeedsConfirmGate: true}
	case v2.ActionReviewPending:
		if strings.EqualFold(strings.TrimSpace(msg.Platform), unattendedWorkflowPlatform) && h.unattendedTurn(msg.UserID) {
			return h.continueUnattendedWaitingPhase(msg)
		}
		if resp := h.workflowReviewBarrierFromState(hr.State); resp != nil {
			return workflowIMRouteResult{Response: resp}
		}
		return workflowIMRouteResult{}
	case v2.ActionPassThrough:
		return workflowIMRouteResult{SkipNeedsConfirmGate: true}
	}
	return workflowIMRouteResult{}
}

func (h *IMMessageHandler) runWorkflowV2Phase(userID string, state *v2.WorkflowState, modifyHint string) workflowIMRouteResult {
	if state == nil {
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流阶段无法启动：工作流状态不存在", Error: "workflow state is nil"}}
	}
	// Templates may gain explicit data dependencies after a workflow has already
	// been persisted. Backfill only missing metadata so resumed workflows receive
	// the same safe handoff semantics as newly created ones.
	if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil && wf.machine.GetRegistry() != nil {
		if tmpl := wf.machine.GetRegistry().Get(state.Type); v2.BackfillPhaseDependenciesFromTemplate(state, tmpl) {
			if err := wf.store.Save(state); err != nil {
				log.Printf("[workflow-v2] dependency metadata backfill persistence failed: user=%s err=%v", userID, err)
			}
		}
	}
	phase := state.ActivePhase()
	if phase == nil {
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流已完成"}}
	}
	if phase.InputSchema != nil && phase.FormData == nil {
		if h.unattendedTurn(userID) {
			if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
				if err := wf.machine.SkipPhaseForm(userID); err != nil {
					log.Printf("[workflow-v2] unattended form skip failed: user=%s err=%v", userID, err)
				} else if fresh := wf.machine.GetActive(userID); fresh != nil {
					state = fresh
					phase = state.ActivePhase()
				}
			}
			if phase == nil {
				return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流已完成"}}
			}
			if phase.InputSchema != nil && phase.FormData == nil {
				log.Printf("[workflow-v2] unattended form still blocking user=%s", userID)
				return h.stopUnattendedWorkflow(userID, "定时任务无法填写这个阶段的表单，工作流已停止。")
			}
		} else {
			prefilled := h.prefillWorkflowFormFields(userID, phase, "")
			h.emitWorkflowV2PhaseForm(userID, state, phase, prefilled)
			h.emitWorkflowV2Progress(userID, state)
			return workflowIMRouteResult{Response: &IMAgentResponse{Text: "请在右侧面板填写信息后提交。"}}
		}
	}
	if missing := v2.MissingFullDependencies(state); len(missing) > 0 {
		errText := fmt.Sprintf("阶段 %s 缺少已确认的前序产出物：%s", phase.ID, strings.Join(missing, "、"))
		log.Printf("[workflow-v2] phase blocked by missing dependencies: user=%s type=%s phase=%s missing=%v", userID, state.Type, phase.ID, missing)
		if h.unattendedTurn(userID) {
			return h.stopUnattendedWorkflow(userID, errText+"。定时任务无法补齐前序产出，工作流已停止。")
		}
		h.emitWorkflowV2Progress(userID, state)
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: errText + "。请恢复或重新执行缺失阶段后再继续。", Error: errText}}
	}
	if err := ensureWorkflowV2PhaseWorkDir(state); err != nil {
		log.Printf("[workflow-v2] phase workdir unavailable: user=%s type=%s phase=%s project=%q err=%v", userID, state.Type, phase.ID, state.ProjectPath, err)
		h.emitWorkflowV2Progress(userID, state)
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: fmt.Sprintf("工作流阶段无法启动：%s", err.Error()), Error: err.Error()}}
	}
	h.emitWorkflowV2Progress(userID, state)
	phasePrompt := v2.BuildPhasePrompt(state)
	if modifyHint != "" {
		if workflowV2IsArtifactPhase(phase) {
			phasePrompt += "\n\n## 用户修改意见\n\n" + modifyHint + "\n\n请根据以上修改意见重新生成最终产物文件，不要改为输出文档或需求澄清。"
		} else {
			phasePrompt += "\n\n## 用户修改意见\n\n" + modifyHint + "\n\n请根据以上修改意见重新生成本阶段文档。"
		}
	}
	log.Printf("[workflow-v2] stashedPhasePrompt.Store: key=%q len=%d", userID, len(phasePrompt))
	h.stashedPhasePrompt.Store(userID, phasePrompt)
	h.workflowAgentLoopMarker.Store(userID, true)
	if h.memory != nil {
		h.memory.Clear(userID)
	}
	phaseUserText := workflowV2PhaseUserRequest(phase)
	if modifyHint != "" {
		if workflowV2IsArtifactPhase(phase) {
			phaseUserText += "\n\n用户修改意见：" + modifyHint + "。直接重新生成并发送最终文件。"
		} else {
			phaseUserText = fmt.Sprintf("请根据修改意见重新生成「%s」的完整文档。直接输出完整内容。", phase.Name)
		}
	} else if !workflowV2IsArtifactPhase(phase) && phase.FormData != nil && len(phase.FormData) > 0 {
		phaseUserText = buildFormDataInlinedUserText(phase)
	}
	h.workflowOriginalRequest.Store(userID, phaseUserText)
	log.Printf("[workflow-v2] running phase: user=%s type=%s phase=%s project=%s", userID, state.Type, phase.ID, state.ProjectPath)
	return workflowIMRouteResult{WorkflowAgentLoop: true, WorkflowDocPhase: phase.NeedsConfirm, WorkflowPhaseID: phase.ID, PhasePrompt: phasePrompt}
}

func workflowV2IsArtifactPhase(phase *v2.Phase) bool {
	return phase != nil && (phase.Kind == v2.PhaseKindArtifactGeneration || phase.MutationScope == v2.MutationScopeArtifact)
}

func workflowV2PhaseUserRequest(phase *v2.Phase) string {
	if phase == nil {
		return "请执行当前工作流阶段。"
	}
	if workflowV2IsArtifactPhase(phase) {
		return fmt.Sprintf("立即执行「%s」产物生成：系统提示中已提供所有前序阶段的权威内容，直接据此生成并发送最终文件。不要询问主题、受众、页数或要点；不要搜索项目目录、PDF、记忆或历史对话来补充上下文；不要输出计划或 Markdown 文档。必须调用适当的生成工具（PPT 阶段优先运行 pptx-generator），成功后发送最终 .pptx 文件。", phase.Name)
	}
	return fmt.Sprintf("请现在生成「%s」阶段的完整文档内容。不要引用或指向之前的对话，直接在本次回复中输出完整文档。", phase.Name)
}
func ensureWorkflowV2PhaseWorkDir(state *v2.WorkflowState) error {
	if state == nil {
		return nil
	}
	projectPath, created, err := ensureAbsoluteDirectoryPath(state.ProjectPath, "workflow project path")
	state.ProjectPath = projectPath
	if err != nil {
		return err
	}
	if projectPath == "" {
		return nil
	}
	if created {
		log.Printf("[workflow-v2] created phase workdir type=%s phase=%s project=%q", state.Type, activeWorkflowV2PhaseID(state), projectPath)
	}
	return nil
}

func activeWorkflowV2PhaseID(state *v2.WorkflowState) string {
	if state == nil {
		return ""
	}
	if phase := state.ActivePhase(); phase != nil {
		return phase.ID
	}
	return ""
}

// buildFormDataInlinedUserText constructs a user message that directly embeds
// the FormData key-value pairs. This is the mechanism-level fix for models that
// ignore system prompt sections: by putting the actual data in the user message
// (highest compliance weight), the model physically sees it as "the user's request"
// rather than a background instruction it can skip.
//
// The system prompt still has the full FormData section (for structured field
// labels, variant info, and parsing guidance). The user message provides a
// redundant but authoritative copy that weak models cannot miss.
func buildFormDataInlinedUserText(phase *v2.Phase) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("我已通过表单提交了「%s」阶段的全部输入信息，具体如下：\n\n", phase.Name))
	sb.WriteString(v2.RenderFormDataFields(phase, false))
	sb.WriteString("\n请直接基于以上信息生成本阶段完整文档。")
	sb.WriteString("如果信息中包含文件路径，请直接用 read_file 或 bash 读取该文件内容后再生成文档。")
	return sb.String()
}

// getWorkflowV2 returns the V2 workflow state, or nil if not initialized.
func (h *IMMessageHandler) getWorkflowV2() *workflowV2State {
	if h == nil || h.app == nil {
		return nil
	}
	return h.app.workflowV2
}

// emitWorkflowV2PhaseUpdateEvent builds and emits the workflow:phase_update event payload.
// Extracted so it can be reused by both emitWorkflowV2Progress (which also emits
// suggest_maximize) and emitWorkflowV2ProgressPayloadOnly (which does not).
func (h *IMMessageHandler) emitWorkflowV2PhaseUpdateEvent(state *v2.WorkflowState) {
	if h.app == nil || state == nil {
		return
	}
	activePhase := state.ActivePhase()
	activePhaseID := ""
	if activePhase != nil {
		activePhaseID = activePhase.ID
	}
	awaitingForm := activePhase != nil && activePhase.InputSchema != nil && activePhase.FormData == nil

	phases := make([]map[string]interface{}, len(state.Phases))
	for i, p := range state.Phases {
		expectsDoc := p.NeedsConfirm
		if p.ID == activePhaseID && awaitingForm {
			expectsDoc = false
		}
		phases[i] = map[string]interface{}{
			"id":               p.ID,
			"name":             p.Name,
			"status":           string(p.Status),
			"needs_confirm":    p.NeedsConfirm,
			"expects_document": expectsDoc,
		}
	}

	phaseOutputs := make(map[string]interface{})
	for _, p := range state.Phases {
		if p.Output != "" {
			phaseOutputs[p.ID] = p.Output
		}
	}

	payload := map[string]interface{}{
		"id":             state.ID,
		"status":         string(state.Status),
		"type":           state.Type,
		"current_phase":  activePhaseID,
		"phases":         phases,
		"phase_outputs":  phaseOutputs,
		"project_path":   workflowEventProjectPath(state),
		"event_scope_id": h.app.getEventScopeID(state.UserID),
	}
	if awaitingForm {
		payload["awaiting_form"] = true
	}
	emitWorkflowV2Event(h.app, "workflow:phase_update", payload)
}

// emitWorkflowV2ProgressPayloadOnly emits only the workflow:phase_update event
// without suggest_maximize side effects. Used for tab-switch refresh where the
// panel state is already restored and doesn't need maximize suggestions.
func (h *IMMessageHandler) emitWorkflowV2ProgressPayloadOnly(userID string, state *v2.WorkflowState) {
	if adapter := h.workflowV2GUIAdapter(userID); adapter != nil {
		// Keep V2 on the same persistence/instance-namespacing path as legacy
		// workflows. Previously V2 only emitted an event, so its documents were
		// never made available to the adapter's durable workflow store.
		_ = adapter.EmitPhaseUpdate(userID, mapV2StateToV1(state))
		if state != nil && state.Status != v2.StatusActive {
			h.workflowV2Adapters.Delete(userID)
		}
		return
	}
	h.emitWorkflowV2PhaseUpdateEvent(state)
}

// emitWorkflowV2Progress sends workflow phase update events to the frontend.
// Uses the same event name and data format so the frontend preview panel works.
func (h *IMMessageHandler) emitWorkflowV2Progress(userID string, state *v2.WorkflowState) {
	if h.app == nil || state == nil {
		return
	}
	if adapter := h.workflowV2GUIAdapter(userID); adapter != nil {
		_ = adapter.EmitPhaseUpdate(userID, mapV2StateToV1(state))
	} else {
		h.emitWorkflowV2PhaseUpdateEvent(state)
	}

	// Also emit suggest_maximize for desktop panel to auto-expand.
	// But NOT when the active phase is waiting for form input — there's no
	// document content to preview yet, and opening the workflow doc panel would
	// obscure the AgentView form that the user needs to fill in.
	activePhase := state.ActivePhase()
	awaitingForm := activePhase != nil && activePhase.InputSchema != nil && activePhase.FormData == nil
	if state.Status == v2.StatusActive {
		if !awaitingForm {
			emitWorkflowV2Event(h.app, "workflow:suggest_maximize", map[string]interface{}{
				"workflow_type":  state.Type,
				"event_scope_id": h.app.getEventScopeID(state.UserID),
				"project_path":   workflowEventProjectPath(state),
			})
		}
	} else {
		emitWorkflowV2Event(h.app, "workflow:suggest_maximize_dismiss", map[string]interface{}{
			"event_scope_id": h.app.getEventScopeID(state.UserID),
			"project_path":   workflowEventProjectPath(state),
		})
		// The per-owner adapter retains instance metadata for persistence. Once
		// the workflow is terminal, release it so a later task cannot inherit
		// stale state and long-running IM sessions do not retain adapters forever.
		h.workflowV2Adapters.Delete(userID)
	}
}

// emitWorkflowV2PhaseForm builds and emits an AG UI form from the phase's InputSchema.
// The form appears in the right-side task panel (AgentTaskPanel).
// prefilled contains auto-collected default values with provenance tracking.
func (h *IMMessageHandler) emitWorkflowV2PhaseForm(userID string, state *v2.WorkflowState, phase *v2.Phase, prefilled map[string]*v2.PrefilledValue) {
	if h == nil || h.app == nil || phase == nil || phase.InputSchema == nil {
		return
	}
	schema := phase.InputSchema
	workflowID := ""
	if state != nil {
		workflowID = state.ID
	}

	fields := make([]map[string]interface{}, 0, len(schema.Fields)+3)
	for _, f := range schema.Fields {
		field := map[string]interface{}{
			"name":  f.Name,
			"label": f.Label,
			"type":  f.Type,
		}
		if f.Required {
			field["required"] = true
		}
		if f.Sensitive {
			field["sensitive"] = true
		}
		if f.Description != "" {
			field["description"] = f.Description
		}
		if f.Placeholder != "" {
			field["placeholder"] = f.Placeholder
		}
		if len(f.Options) > 0 {
			opts := make([]map[string]string, len(f.Options))
			for i, o := range f.Options {
				opts[i] = map[string]string{"label": o.Label, "value": o.Value}
			}
			field["options"] = opts
		}
		// Apply prefilled value (from memory/knowledge/context) or static default
		if pv, ok := prefilled[f.Name]; ok && pv != nil && pv.Value != nil {
			field["value"] = pv.Value
			field["prefill_source"] = pv.Source
			if pv.SourceDetail != "" {
				field["prefill_detail"] = pv.SourceDetail
			}
			if pv.NeedsConfirm {
				field["prefill_needs_confirm"] = true
			}
		} else if f.Default != nil {
			field["value"] = f.Default
		}
		fields = append(fields, field)
	}

	// Hidden routing fields
	fields = append(fields, map[string]interface{}{"name": "_workflow_phase", "type": "hidden", "value": phase.ID})
	fields = append(fields, map[string]interface{}{"name": "_workflow_user_id", "type": "hidden", "value": userID})
	fields = append(fields, map[string]interface{}{"name": "_workflow_id", "type": "hidden", "value": workflowID})
	if scopeID := strings.TrimSpace(h.app.getEventScopeID(userID)); scopeID != "" {
		fields = append(fields, map[string]interface{}{"name": workflowFormEventScopeField, "type": "hidden", "value": scopeID})
	}

	viewID := "workflow:form:" + phase.ID
	view := map[string]interface{}{
		"type":        "form",
		"id":          viewID,
		"title":       schema.Title,
		"description": schema.Description,
		"fields":      fields,
		"submitLabel": "提交",
		"meta": map[string]interface{}{
			"source":   "workflow_v2.phase_form",
			"phase_id": phase.ID,
		},
	}
	// Alternate-input groups (e.g. file OR url OR paste) for client-side validation.
	if len(schema.RequireAnyOf) > 0 {
		groups := make([][]string, len(schema.RequireAnyOf))
		for i, g := range schema.RequireAnyOf {
			groups[i] = append([]string(nil), g...)
		}
		view["require_any_of"] = groups
	}
	// Declare resume upload capability — frontend renders file upload entry at form top
	if schema.AcceptsResume {
		view["accepts_resume"] = true
	}
	// Declare supplementary documents upload capability
	if schema.AcceptsSupplementary != nil {
		suppConfig := map[string]interface{}{
			"label":       schema.AcceptsSupplementary.Label,
			"description": schema.AcceptsSupplementary.Description,
		}
		if schema.AcceptsSupplementary.MaxFiles > 0 {
			suppConfig["max_files"] = schema.AcceptsSupplementary.MaxFiles
		}
		if len(schema.AcceptsSupplementary.AcceptedTypes) > 0 {
			suppConfig["accepted_types"] = schema.AcceptsSupplementary.AcceptedTypes
		}
		view["accepts_supplementary"] = suppConfig
	}
	// Pass through variants (mutually exclusive field groups) if defined.
	// Prefill values are applied to variant fields the same way as common fields —
	// this is critical for forms where ALL user-facing fields live inside variants
	// (e.g. academic application forms: schema.Fields=[] and all fields are in manual_mode variant).
	if len(schema.Variants) > 0 {
		variants := make([]map[string]interface{}, 0, len(schema.Variants))
		for _, v := range schema.Variants {
			variantFields := make([]map[string]interface{}, 0, len(v.Fields))
			for _, f := range v.Fields {
				vf := map[string]interface{}{
					"name":  f.Name,
					"label": f.Label,
					"type":  f.Type,
				}
				if f.Required {
					vf["required"] = true
				}
				if f.Sensitive {
					vf["sensitive"] = true
				}
				if f.Description != "" {
					vf["description"] = f.Description
				}
				if f.Placeholder != "" {
					vf["placeholder"] = f.Placeholder
				}
				if len(f.Options) > 0 {
					opts := make([]map[string]string, len(f.Options))
					for i, o := range f.Options {
						opts[i] = map[string]string{"label": o.Label, "value": o.Value}
					}
					vf["options"] = opts
				}
				// Apply prefilled value (from memory/knowledge) or static default.
				if pv, ok := prefilled[f.Name]; ok && pv != nil && pv.Value != nil {
					vf["value"] = pv.Value
					vf["prefill_source"] = pv.Source
					if pv.SourceDetail != "" {
						vf["prefill_detail"] = pv.SourceDetail
					}
					if pv.NeedsConfirm {
						vf["prefill_needs_confirm"] = true
					}
				} else if f.Default != nil {
					vf["value"] = f.Default
				}
				variantFields = append(variantFields, vf)
			}
			variants = append(variants, map[string]interface{}{
				"id":     v.ID,
				"label":  v.Label,
				"fields": variantFields,
			})
		}
		view["variants"] = variants
	}
	// Coding remote variant: inject SSH host options after variants exist.
	if h.app != nil {
		injectSSHProfileOptionsIntoAgentView(view, h.app.sshHostEntries())
	}
	h.app.emitAgentView(view)
	log.Printf("[workflow-v2] emitted AG UI form: phase=%s fields=%d variants=%d prefilled=%d", phase.ID, len(schema.Fields), len(schema.Variants), len(prefilled))
}

// emitWorkflowV2FormWithPrefill re-emits the AG UI form in manual_mode with
// pre-filled values from resume parsing. The form is switched to manual_mode
// so all fields are visible, and extracted values are set as default values.
// The user reviews, fills any gaps (e.g. missing required fields), then submits.
func (h *IMMessageHandler) emitWorkflowV2FormWithPrefill(userID, phaseID string, schema *v2.PhaseInputSchema, prefilled map[string]*v2.PrefilledValue) {
	if h == nil || h.app == nil || schema == nil {
		return
	}

	wf := h.getWorkflowV2()
	if wf == nil {
		return
	}
	state := wf.machine.GetActive(userID)
	workflowID := ""
	if state != nil {
		workflowID = state.ID
	}

	// Find the manual_mode variant
	var manualVariant *v2.PhaseInputVariant
	for i := range schema.Variants {
		if schema.Variants[i].ID == "manual_mode" {
			manualVariant = &schema.Variants[i]
			break
		}
	}
	if manualVariant == nil {
		log.Printf("[workflow-v2] emitWorkflowV2FormWithPrefill: no manual_mode variant found")
		return
	}

	// Build the form fields from manual_mode variant with prefilled values injected
	fields := make([]map[string]interface{}, 0, len(manualVariant.Fields)+3)
	for _, f := range manualVariant.Fields {
		field := map[string]interface{}{
			"name":  f.Name,
			"label": f.Label,
			"type":  f.Type,
		}
		if f.Required {
			field["required"] = true
		}
		if f.Description != "" {
			field["description"] = f.Description
		}
		if f.Placeholder != "" {
			field["placeholder"] = f.Placeholder
		}
		if len(f.Options) > 0 {
			opts := make([]map[string]string, len(f.Options))
			for i, o := range f.Options {
				opts[i] = map[string]string{"label": o.Label, "value": o.Value}
			}
			field["options"] = opts
		}
		// Inject prefilled value from resume extraction
		if pv, ok := prefilled[f.Name]; ok && pv != nil && pv.Value != nil {
			field["value"] = pv.Value
			field["prefill_source"] = pv.Source
			if pv.SourceDetail != "" {
				field["prefill_detail"] = pv.SourceDetail
			}
		} else if f.Default != nil {
			field["value"] = f.Default
		}
		fields = append(fields, field)
	}

	// Hidden routing fields — force manual_mode
	fields = append(fields, map[string]interface{}{"name": "_workflow_phase", "type": "hidden", "value": phaseID})
	fields = append(fields, map[string]interface{}{"name": "_workflow_user_id", "type": "hidden", "value": userID})
	fields = append(fields, map[string]interface{}{"name": "_workflow_id", "type": "hidden", "value": workflowID})
	if scopeID := strings.TrimSpace(h.app.getEventScopeID(userID)); scopeID != "" {
		fields = append(fields, map[string]interface{}{"name": workflowFormEventScopeField, "type": "hidden", "value": scopeID})
	}
	fields = append(fields, map[string]interface{}{"name": "_agent_view_variant", "type": "hidden", "value": "manual_mode"})

	viewID := "workflow:form:" + phaseID
	description := fmt.Sprintf("已从简历中提取 %d 个字段（绿色标记）。请核对信息，补充未提取到的字段后提交。", len(prefilled))

	view := map[string]interface{}{
		"type":        "form",
		"id":          viewID,
		"title":       schema.Title,
		"description": description,
		"fields":      fields,
		"submitLabel": "确认提交",
		"meta": map[string]interface{}{
			"source":        "workflow_v2.resume_prefill",
			"phase_id":      phaseID,
			"resume_mode":   true,
			"prefill_count": len(prefilled),
		},
	}
	if len(schema.RequireAnyOf) > 0 {
		groups := make([][]string, len(schema.RequireAnyOf))
		for i, g := range schema.RequireAnyOf {
			groups[i] = append([]string(nil), g...)
		}
		view["require_any_of"] = groups
	}
	// No variants — we force manual_mode as a flat form for user review
	h.app.emitAgentView(view)
	log.Printf("[workflow-v2] re-emitted form with %d prefilled fields for user review: phase=%s", len(prefilled), phaseID)
}

// handleWorkflowV2FormSubmit processes the user's AG UI form submission for a
// workflow v2 phase. It stores the form data in the state machine, dismisses
// the form panel, and auto-triggers phase execution via an async message
// ("继续") through the normal message path. The agent loop starts without
// requiring the user to manually type "继续".
func (h *IMMessageHandler) handleWorkflowV2FormSubmit(userID, phaseID string, data map[string]interface{}, requestID string) *IMAgentResponse {
	wf := h.getWorkflowV2()
	if wf == nil {
		return &IMAgentResponse{Text: "工作流未初始化", Error: "no workflow v2 state"}
	}

	// Strip hidden routing fields from form data before storing.
	// Preserve _agent_view_variant (needed by BuildPhasePrompt to identify active variant).
	cleanData := make(map[string]interface{}, len(data))
	for k, v := range data {
		if k == "" {
			continue
		}
		if k[0] == '_' && k != "_agent_view_variant" {
			continue
		}
		cleanData[k] = v
	}

	// --- Resume mode handling ---
	// If user selected "resume_mode" variant and provided a file path,
	// parse the resume and RE-EMIT the form in manual_mode with pre-filled values.
	// The user reviews extracted fields, fills any gaps, then submits again.
	if activeVariant, _ := cleanData["_agent_view_variant"].(string); activeVariant == "resume_mode" {
		resumePath, _ := cleanData["resume_file"].(string)
		if resumePath == "" {
			return &IMAgentResponse{Text: "请选择简历文件", Error: "resume_file is empty"}
		}

		// Get the phase schema for field extraction
		state := wf.machine.GetActive(userID)
		var phaseSchema *v2.PhaseInputSchema
		if state != nil {
			if phase := state.ActivePhase(); phase != nil {
				phaseSchema = phase.InputSchema
			}
		}
		if phaseSchema == nil || len(phaseSchema.Variants) == 0 {
			return &IMAgentResponse{Text: "工作流配置错误：找不到表单字段定义", Error: "no input schema with variants"}
		}

		// Extract text from resume file
		resumeText, err := extractTextFromFile(resumePath)
		if err != nil {
			return &IMAgentResponse{Text: fmt.Sprintf("读取简历文件失败: %v", err), Error: err.Error()}
		}
		resumeText = sanitizeExtractedText(resumeText)
		if strings.TrimSpace(resumeText) == "" {
			return &IMAgentResponse{Text: "简历文件内容为空", Error: "empty resume text"}
		}

		// Parse resume using LLM
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		caller := &appResumeLLMCaller{app: h.app}
		result, err := v2.ParseResumeForSchema(ctx, v2.ResumeParseRequest{
			ResumeText: resumeText,
			Schema:     phaseSchema,
		}, caller)
		if err != nil {
			errMsg := "简历解析失败: " + err.Error()
			log.Printf("[workflow-v2] resume parse failed: user=%s phase=%s err=%v", userID, phaseID, err)
			return &IMAgentResponse{Text: errMsg, Error: errMsg}
		}

		prefilled := v2.ResumeParseResultToPrefilled(result, phaseSchema)
		if len(prefilled) == 0 {
			return &IMAgentResponse{Text: "未能从简历中提取到有效信息，请切换到手动填写模式", Error: "no fields extracted"}
		}

		log.Printf("[workflow-v2] resume_mode: extracted %d fields, re-emitting form in manual_mode for user review",
			len(prefilled))

		// Sediment to memory asynchronously for future recall
		go func() {
			formData := make(map[string]interface{}, len(prefilled))
			for name, pv := range prefilled {
				formData[name] = pv.Value
			}
			activeState := wf.machine.GetActive(userID)
			h.sedimentFormDataToMemory(userID, phaseID, formData, activeState)
		}()

		// Re-emit the form in manual_mode with pre-filled values from resume.
		// The user reviews extracted fields, fills any missing required fields, then submits again.
		h.emitWorkflowV2FormWithPrefill(userID, phaseID, phaseSchema, prefilled)

		return &IMAgentResponse{
			Text:      fmt.Sprintf("已从简历中提取 %d 个字段，请在右侧面板核对信息并补充未提取到的字段后提交。", len(prefilled)),
			KeepPanel: true, // prevent frontend from auto-dismissing the AG view panel
		}
	}

	// Coding remote variant: resolve SSH profile / new connection → host/user/port.
	if h.app != nil {
		if err := resolveCodingWorkflowRemoteFormData(h.app.sshHostEntries(), cleanData); err != nil {
			return &IMAgentResponse{Text: err.Error(), Error: err.Error()}
		}
	}

	// Session-only remote creds (password/key) + sticky non-secret meta +
	// left-sidebar remote_coding_dev task (tags only; no password).
	if formDataTrimString(cleanData, "_agent_view_variant") == workflowFormExecRemote {
		creds := captureCodingWorkflowRemoteCreds(cleanData)
		h.storeCodingWorkflowRemoteCreds(userID, creds)
		h.bindCodingWorkflowRemoteSticky(userID, creds)
		// Strip secrets before durable FormData / task sync.
		delete(cleanData, workflowFormSSHPasswordField)
		// Sync after secret strip; may write remote_task_path into cleanData.
		stateForSync := wf.machine.GetActive(userID)
		h.syncCodingWorkflowRemoteTask(userID, cleanData, stateForSync)
	}

	// Local project_path validation (remote uses remote_workdir, not local paths).
	if pp := strings.TrimSpace(fmt.Sprint(cleanData[workflowFormProjectPathField])); pp != "" && pp != "<nil>" {
		if normalized, _, err := normalizeWorkflowProjectPath(pp); err != nil {
			return &IMAgentResponse{Text: fmt.Sprintf("项目路径无效: %v", err), Error: err.Error()}
		} else {
			cleanData[workflowFormProjectPathField] = normalized
		}
	}

	if err := wf.machine.SubmitForm(userID, cleanData); err != nil {
		log.Printf("[workflow-v2] SubmitForm failed: user=%s phase=%s err=%v", userID, phaseID, err)
		return &IMAgentResponse{Text: "表单提交失败: " + err.Error(), Error: err.Error()}
	}

	log.Printf("[workflow-v2] form submitted: user=%s phase=%s fields=%d", userID, phaseID, len(cleanData))

	// Emit progress so the frontend dashboard updates.
	state := wf.machine.GetActive(userID)
	if state != nil {
		h.emitWorkflowV2Progress(userID, state)
	}

	// Sediment confirmed form data to long-term memory for future prefill reuse.
	// Only factual user information is persisted (name, institution, etc.) — not
	// task-specific creative content. Runs async to not block the response.
	go h.sedimentFormDataToMemory(userID, phaseID, cleanData, state)

	// Dismiss the AG UI form panel after successful submission.
	if h.app != nil {
		h.app.emitAgentViewLifecycle("dismiss", map[string]interface{}{
			"view_id":          "workflow:form:" + phaseID,
			"workflow_phase":   phaseID,
			"workflow_user_id": userID,
		})
	}

	// Build echo text summarizing what the user submitted.
	echoText := buildFormSubmissionEcho(state, cleanData)

	// Auto-trigger phase execution immediately after form submission.
	// No need to require user to type "继续" — the form was the data collection step,
	// execution should begin automatically once data is available.
	if state != nil {
		phase := state.ActivePhase()
		if phase != nil && phase.FormData != nil {
			autoContinueText := "继续"

			// Emit echo as an immediate streaming token so the frontend shows it
			// while the async agent loop starts. In deferred mode, response.Text
			// is not rendered by the frontend — only streaming events are.
			if h.app != nil && h.app.ctx != nil && requestID != "" && echoText != "" {
				h.app.emitStreamingToken(requestID, userID, echoText+"\n\n")
			}

			// Form submission is a synchronous Wails binding call — we cannot run
			// the agent loop inline. Dispatch an async message through the normal
			// message path so that the workflow routing kicks in (ActionRunPhase),
			// sets the marker, and the agent loop actually starts.
			//
			// Return Deferred=true with the same RequestID so the frontend keeps
			// the streaming round open and associates async tokens/response with it.
			if h.app != nil {
				go func() {
					log.Printf("[workflow-v2] form auto-continue: dispatching agent loop for user=%s requestID=%s text_len=%d", userID, requestID, len([]rune(autoContinueText)))
					if _, err := h.app.continueAIAssistantWorkflowMessage(userID, autoContinueText, requestID); err != nil {
						log.Printf("[workflow-v2] form auto-continue failed: user=%s err=%v", userID, err)
						// Emit a final response to resolve the frontend's deferred round.
						// Without this, the round stays in "requesting" state with spinner forever.
						h.app.emitAIAssistantResponse(requestID, &IMAgentResponse{
							Text:       echoText + "\n\n自动执行失败，请发送「继续」手动触发。",
							SessionKey: userID,
						})
					}
				}()
			}
			return &IMAgentResponse{
				Text:      echoText,
				RequestID: requestID,
				Deferred:  true,
			}
		}
	}

	return &IMAgentResponse{
		Text: echoText + "\n\n发送「继续」开始生成文档。",
	}
}

// document output is produced during a workflow phase.
func (h *IMMessageHandler) recordWorkflowV2Output(userID, output string) {
	wf := h.getWorkflowV2()
	if wf == nil {
		return
	}
	if err := wf.machine.RecordOutput(userID, output); err != nil {
		log.Printf("[workflow-v2] RecordOutput failed: user=%s err=%v", userID, err)
		return
	}
	// Load state after RecordOutput. Use store.Load directly instead of GetActive
	// because RecordOutput may have completed the workflow (Status=Completed),
	// and GetActive filters out non-active workflows. We still need to emit
	// progress and doc_update events for the completed state.
	state, _ := wf.store.Load(userID)
	if state == nil {
		return
	}
	if h.app != nil && h.app.workflowEngine != nil {
		h.app.workflowEngine.StoreActiveState(userID, mapV2StateToV1(state))
	}
	// Emit phase_update so the progress board reflects the new state.
	h.emitWorkflowV2Progress(userID, state)
	// Emit doc_update for the phase that just produced output. This is essential
	// for the frontend's docUpdatePhaseIDsRef tracking — once a phase receives
	// doc_update, subsequent phase_update events won't overwrite its content.
	// The phase that just produced output depends on NeedsConfirm:
	//   - NeedsConfirm=true: RecordOutput sets WaitingConfirm, ActivePhase() still has output
	//   - NeedsConfirm=false: RecordOutput auto-advances CurrentPhase, completed phase is at CurrentPhase-1
	if phase := state.ActivePhase(); phase != nil && phase.Output != "" {
		// NeedsConfirm=true path: current phase has output and is WaitingConfirm
		h.emitDocUpdateV2(userID, phase.ID, phase.Output)
	} else if state.CurrentPhase > 0 && state.CurrentPhase <= len(state.Phases) {
		// NeedsConfirm=false path (or workflow completed): look at the just-completed phase
		prevPhase := &state.Phases[state.CurrentPhase-1]
		if prevPhase.Output != "" {
			h.emitDocUpdateV2(userID, prevPhase.ID, prevPhase.Output)
		}
	}
	h.acceptUnattendedWorkflowConfirm(userID, state)
}

// acceptUnattendedWorkflowConfirm approves a review phase when the turn has
// nobody present. The phase output is already recorded. A following phase is
// started by a continuation turn after this one releases the session.
func (h *IMMessageHandler) acceptUnattendedWorkflowConfirm(userID string, state *v2.WorkflowState) {
	if h == nil || state == nil || !state.IsWaitingConfirm() || !h.unattendedTurn(userID) {
		return
	}
	wf := h.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		return
	}
	result, err := wf.machine.ConfirmIfWaiting(userID)
	if err != nil {
		log.Printf("[workflow-v2] unattended confirm failed: user=%s err=%v", userID, err)
		if fresh := wf.machine.GetActive(userID); fresh != nil && fresh.IsWaitingConfirm() {
			if h.cancelUnattendedWorkflow(userID) {
				log.Printf("[workflow-v2] unattended workflow stopped after confirm failure user=%s", userID)
			}
		}
		return
	}
	if result == nil || (result.Action != v2.ActionRunPhase && result.Action != v2.ActionConfirmed) {
		return
	}
	log.Printf("[workflow-v2] unattended confirm user=%s", userID)
	if result.State != nil && h.app != nil && h.app.workflowEngine != nil {
		h.app.workflowEngine.StoreActiveState(userID, mapV2StateToV1(result.State))
	}
	if result.Action == v2.ActionRunPhase {
		if h.scheduleUnattendedWorkflowContinuation(userID) {
			return
		}
		// The next phase is already running, and nothing will start it.
		// Cancel so a scheduled run can finish instead of waiting forever.
		if h.cancelUnattendedWorkflow(userID) {
			log.Printf("[workflow-v2] unattended workflow stopped at continuation cap user=%s", userID)
		}
		return
	}
	resetUnattendedWorkflowContinuations(userID)
}

// cancelUnattendedWorkflow ends a workflow that would otherwise wait for a
// person. A failed cancel leaves the continuation counter in place.
func (h *IMMessageHandler) cancelUnattendedWorkflow(userID string) bool {
	if h == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	wf := h.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		return false
	}
	if wf.machine.GetActive(userID) == nil {
		resetUnattendedWorkflowContinuations(userID)
		return true
	}
	if err := wf.machine.Cancel(userID); err != nil {
		log.Printf("[workflow-v2] unattended cancel failed: user=%s err=%v", userID, err)
		return false
	}
	if h.app != nil && h.app.workflowEngine != nil && wf.store != nil {
		if cancelled, loadErr := wf.store.Load(userID); loadErr == nil && cancelled != nil {
			h.app.workflowEngine.StoreActiveState(userID, mapV2StateToV1(cancelled))
		}
	}
	resetUnattendedWorkflowContinuations(userID)
	return true
}

func (h *IMMessageHandler) stopUnattendedWorkflow(userID, text string) workflowIMRouteResult {
	if !h.cancelUnattendedWorkflow(userID) {
		log.Printf("[workflow-v2] unattended stop left the workflow active user=%s", userID)
	}
	if strings.TrimSpace(text) == "" {
		text = "定时任务无法继续这个工作流，已停止。"
	}
	return workflowIMRouteResult{Response: &IMAgentResponse{Text: text}}
}

// finishUnattendedAutoFromPrev records the acceptance phase. Saying the
// workflow is done while leaving it active keeps a scheduled run open.
func (h *IMMessageHandler) finishUnattendedAutoFromPrev(msg IMUserMessage, hr *v2.HandleResult) workflowIMRouteResult {
	userID := strings.TrimSpace(msg.UserID)
	wf := h.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流已完成"}}
	}
	state := wf.machine.GetActive(userID)
	if state == nil && hr != nil {
		state = hr.State
	}
	output := "自动验收"
	phaseID := ""
	if state != nil {
		if phase := state.ActivePhase(); phase != nil {
			phaseID = phase.ID
		}
		if state.CurrentPhase > 0 && state.CurrentPhase <= len(state.Phases) {
			if prev := strings.TrimSpace(state.Phases[state.CurrentPhase-1].Output); prev != "" {
				output = prev
			}
		}
	}
	if err := wf.machine.RecordOutput(userID, output); err != nil {
		log.Printf("[workflow-v2] unattended auto phase record failed: user=%s phase=%s err=%v", userID, phaseID, err)
		return h.stopUnattendedWorkflow(userID, "定时任务没能完成自动验收，工作流已停止。")
	}
	fresh := wf.machine.GetActive(userID)
	if fresh == nil {
		if h.app != nil && h.app.workflowEngine != nil && wf.store != nil {
			if done, loadErr := wf.store.Load(userID); loadErr == nil && done != nil {
				h.app.workflowEngine.StoreActiveState(userID, mapV2StateToV1(done))
			}
		}
		resetUnattendedWorkflowContinuations(userID)
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流已完成"}}
	}
	if fresh.IsWaitingConfirm() {
		h.acceptUnattendedWorkflowConfirm(userID, fresh)
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "已确认，继续执行。"}}
	}
	phase := fresh.ActivePhase()
	if phase == nil {
		resetUnattendedWorkflowContinuations(userID)
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流已完成"}}
	}
	if phase.ID == phaseID {
		return h.stopUnattendedWorkflow(userID, "定时任务没能完成自动验收，工作流已停止。")
	}
	action := v2.ActionRunPhase
	if phase.InputSchema != nil && phase.FormData == nil {
		action = v2.ActionShowForm
	}
	return h.handleWorkflowV2Action(msg, &v2.HandleResult{Action: action, Phase: phase, State: fresh})
}

// continueUnattendedWaitingPhase confirms a review gate without asking the
// classifier. The continuation turn then runs the next phase itself.
func (h *IMMessageHandler) continueUnattendedWaitingPhase(msg IMUserMessage) workflowIMRouteResult {
	wf := h.getWorkflowV2()
	if wf == nil || wf.machine == nil {
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "工作流已结束。"}}
	}
	result, err := wf.machine.ConfirmIfWaiting(msg.UserID)
	if err != nil || result == nil {
		log.Printf("[workflow-v2] unattended waiting confirm failed: user=%s err=%v", msg.UserID, err)
		return h.stopUnattendedWorkflow(msg.UserID, "定时任务无法继续确认这个阶段，工作流已停止。")
	}
	if result.State != nil && h.app != nil && h.app.workflowEngine != nil {
		h.app.workflowEngine.StoreActiveState(msg.UserID, mapV2StateToV1(result.State))
	}
	switch result.Action {
	case v2.ActionRunPhase:
		if result.Phase != nil && result.Phase.InputSchema != nil && result.Phase.FormData == nil {
			return h.handleWorkflowV2Action(msg, &v2.HandleResult{Action: v2.ActionShowForm, Phase: result.Phase, State: result.State})
		}
		return h.handleWorkflowV2Action(msg, result)
	case v2.ActionConfirmed:
		resetUnattendedWorkflowContinuations(msg.UserID)
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "所有阶段已完成！工作流结束。"}}
	default:
		if fresh := wf.machine.GetActive(msg.UserID); fresh != nil && fresh.ActivePhase() != nil && !fresh.IsWaitingConfirm() {
			phase := fresh.ActivePhase()
			action := v2.ActionRunPhase
			if phase.InputSchema != nil && phase.FormData == nil {
				action = v2.ActionShowForm
			}
			return h.handleWorkflowV2Action(msg, &v2.HandleResult{Action: action, Phase: phase, State: fresh})
		}
		return workflowIMRouteResult{Response: &IMAgentResponse{Text: "已确认，继续执行。"}}
	}
}

func (h *IMMessageHandler) scheduleUnattendedWorkflowContinuation(userID string) bool {
	if h == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	unattendedWorkflowContinuationMu.Lock()
	next := 1
	if raw, ok := unattendedWorkflowContinuations.Load(userID); ok {
		if n, ok := raw.(int); ok {
			next = n + 1
		}
	}
	if next > unattendedWorkflowContinuationCap {
		unattendedWorkflowContinuationMu.Unlock()
		log.Printf("[workflow-v2] unattended confirm stopped: continuation cap user=%s", userID)
		return false
	}
	unattendedWorkflowContinuations.Store(userID, next)
	unattendedWorkflowContinuationMu.Unlock()
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[workflow-v2] unattended continuation panic: user=%s err=%v", userID, rec)
			}
		}()
		h.HandleIMMessage(IMUserMessage{
			RequestID: fmt.Sprintf("unattended-wf-%s-%d", userID, next),
			UserID:    userID,
			Platform:  unattendedWorkflowPlatform,
			Text:      "确认并继续",
		})
	}()
	return true
}

// emitDocUpdateV2 sends document update to frontend preview panel.
// Content is sanitized to remove role-prefix hallucinations before emission.
func (h *IMMessageHandler) emitDocUpdateV2(userID, phaseID, content string) {
	if h.app == nil {
		return
	}
	content = stripRolePrefixHallucination(content)
	wf := h.getWorkflowV2()
	projectPath := ""
	workflowID := ""
	if wf != nil {
		// Use store.Load instead of GetActive — GetActive filters out completed
		// workflows, but we still need project_path and workflow_id for event
		// routing when emitting doc_update for the final phase of a completed workflow.
		if state, _ := wf.store.Load(userID); state != nil {
			projectPath = workflowEventProjectPath(state)
			workflowID = state.ID
		}
	}
	if adapter := h.workflowV2GUIAdapter(userID); adapter != nil {
		// Persist before publishing the UI update. This is intentionally shared
		// with the legacy path so a completed V2 phase always has a durable
		// Markdown representation in addition to its authoritative SQLite output.
		_ = adapter.EmitDocUpdate(userID, phaseID, content)
		return
	}
	emitWorkflowV2Event(h.app, "workflow:doc_update", map[string]interface{}{
		"phase_id":       phaseID,
		"content":        content,
		"project_path":   projectPath,
		"workflow_id":    workflowID,
		"event_scope_id": h.app.getEventScopeID(userID),
	})
}

func (h *IMMessageHandler) workflowV2GUIAdapter(userID string) *GUIWorkflowAdapter {
	if h == nil || h.app == nil || h.app.workflowEngine == nil {
		return nil
	}
	engine := h.app.workflowEngine
	if adapter, ok := engine.GetCallbacks().(*GUIWorkflowAdapter); ok {
		return adapter
	}
	// V2 workflows bypass the legacy engine's normal start path. Keep an
	// adapter dedicated to each workflow owner instead of replacing another
	// host callback or sharing mutable instance state between users.
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil
	}
	if adapter, ok := h.workflowV2Adapters.Load(userID); ok {
		return adapter.(*GUIWorkflowAdapter)
	}
	adapter := NewGUIWorkflowAdapter(h.app, engine)
	actual, _ := h.workflowV2Adapters.LoadOrStore(userID, adapter)
	return actual.(*GUIWorkflowAdapter)
}

// cancelWorkflowV2 cancels any active V2 workflow for the user.
func (h *IMMessageHandler) cancelWorkflowV2(userID string) {
	wf := h.getWorkflowV2()
	if wf == nil {
		return
	}
	// Read state before Cancel() so we can emit a targeted reset event.
	state := wf.machine.GetActive(userID)
	wf.machine.Cancel(userID)
	h.clearCodingExecCheckpoint(userID)
	// Emit targeted reset: include workflow_id and project_path so only
	// the matching tab clears its preview panel.
	if state != nil {
		emitWorkflowV2Event(h.app, "workflow:phase_update", map[string]interface{}{
			"id":             state.ID,
			"status":         string(v2.StatusCancelled),
			"type":           state.Type,
			"project_path":   workflowEventProjectPath(state),
			"event_scope_id": h.app.getEventScopeID(state.UserID),
		})
	} else {
		emitWorkflowV2Event(h.app, "workflow:phase_update", nil)
	}
	emitWorkflowV2Event(h.app, "workflow:suggest_maximize_dismiss", map[string]interface{}{
		"event_scope_id": h.app.getEventScopeID(userID),
		"project_path":   projectPathFromSessionOwnerID(userID),
	})
}

// isWorkflowV2Active returns true if user has an active V2 workflow.
func (h *IMMessageHandler) isWorkflowV2Active(userID string) bool {
	wf := h.getWorkflowV2()
	if wf == nil {
		return false
	}
	return wf.machine.GetActive(userID) != nil
}

// handleWorkflowV2ExecutionPhase handles the implementation phase using TaskRunner + SubAgent.
// Delegates to the progress-aware path so cancel / failed-retry / checkpoint stay consistent.
func (h *IMMessageHandler) handleWorkflowV2ExecutionPhase(userID string, state *v2.WorkflowState) *IMAgentResponse {
	return h.handleWorkflowV2ExecutionPhaseWithProgress(userID, state, nil, nil, nil)
}

// handleWorkflowV2ExecutionPhaseWithProgress wraps handleWorkflowV2ExecutionPhase
// but uses the provided onProgress callback (which carries request_id context)
// instead of raw runtime.EventsEmit. This ensures progress events reach the frontend
// with the correct request_id for the active round.
func (h *IMMessageHandler) handleWorkflowV2ExecutionPhaseWithProgress(userID string, state *v2.WorkflowState, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	// Manual 重试失败 / 继续执行 — consume before the phase gate so a stale
	// marker is never left orphaned when the phase is no longer executable.
	if raw, ok := h.pendingCodingExecRetryAction.LoadAndDelete(userID); ok {
		if action, _ := raw.(string); action != "" {
			if state == nil || !state.IsExecutionPhase() {
				// The action is gone. Directed step ids belong to this attempt.
				h.storeCodingExecRetrySteps(userID, nil)
				return &IMAgentResponse{Text: codingExecText(
					"Not in the coding execution phase — cannot retry. Please re-enter coding execution in the programming workflow.",
					"当前不在编码执行阶段，无法重试。请重新进入编程工作流的编码执行阶段。",
					"目前不在編碼執行階段，無法重試。請重新進入程式設計工作流的編碼執行階段。",
				)}
			}
			if resp := h.runCodingExecFromCheckpoint(userID, action, state, onProgress, onToken, parentLoop); resp != nil {
				return resp
			}
		}
	}

	if state == nil || !state.IsExecutionPhase() {
		return nil
	}

	// Coding workflow remote variant: execute tasks via RemoteCodingSubAgent/SSH.
	if isCodingWorkflowRemoteExecution(state) {
		return h.handleWorkflowV2RemoteExecutionPhaseWithProgress(userID, state, onProgress, onToken, parentLoop)
	}

	return h.handleWorkflowV2LocalExecutionPhaseWithProgress(userID, state, onProgress, onToken, parentLoop)
}

// handleWorkflowV2LocalExecutionPhaseWithProgress runs local CodingSubAgent tasks
// with cancel support, one automatic failed-only retry, and resume checkpoint.
func (h *IMMessageHandler) handleWorkflowV2LocalExecutionPhaseWithProgress(userID string, state *v2.WorkflowState, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	if state == nil || !state.IsExecutionPhase() {
		return nil
	}
	onProgress = wrapCodingAgentUserProgress(onProgress)

	tasksPhaseOutput := getPhaseOutput(state, "tasks")
	if tasksPhaseOutput == "" {
		if wf := h.getWorkflowV2(); wf != nil {
			if fresh := wf.machine.GetActive(userID); fresh != nil {
				tasksPhaseOutput = getPhaseOutput(fresh, "tasks")
				if tasksPhaseOutput != "" {
					state = fresh
				}
			}
		}
	}
	if tasksPhaseOutput == "" {
		log.Printf("[workflow-v2] execution phase (with progress) but no task breakdown output, falling back")
		return nil
	}

	tasks := v2.ParseTaskList(tasksPhaseOutput)
	if len(tasks) == 0 {
		log.Printf("[workflow-v2] no tasks parsed from breakdown (output_len=%d), falling back", len(tasksPhaseOutput))
		return nil
	}

	if err := v2.EnsureProjectDir(state.ProjectPath); err != nil {
		log.Printf("[workflow-v2] failed to ensure project dir %s: %v", state.ProjectPath, err)
	}

	reqCtx := truncateRunesV2(getPhaseOutput(state, "requirements"), 500)
	designCtx := truncateRunesV2(getPhaseOutput(state, "design"), 500)
	totalTasks := len(tasks)

	log.Printf("[workflow-v2] starting local execution: %d tasks, project=%s", totalTasks, state.ProjectPath)

	if wf := h.getWorkflowV2(); wf != nil {
		if err := wf.machine.MarkPhaseExecuting(userID); err != nil {
			log.Printf("[workflow-v2] MarkPhaseExecuting failed: %v", err)
		}
		if fresh := wf.machine.GetActive(userID); fresh != nil {
			state = fresh
		}
	}
	h.emitWorkflowV2Progress(userID, state)

	emitProgress := func(msg string) {
		if onProgress != nil && strings.TrimSpace(msg) != "" {
			onProgress(msg)
		}
	}
	emitProgress(fmt.Sprintf(codingExecText(
		"① Local coding execution: %d tasks @ %s",
		"① 本机编码执行：共 %d 个任务 @ %s",
		"① 本機編碼執行：共 %d 個任務 @ %s",
	), totalTasks, state.ProjectPath))

	loopCtx := parentLoop
	ownLoop := false
	if loopCtx == nil {
		loopCtx = NewLoopContext("workflow-local-coding-exec", h.getMaclawAgentMaxIterations(), h.client)
		ownLoop = true
	}
	ensureLoopCtxUserID(loopCtx, userID)
	loopCtx.WorkflowID = state.ID
	runCtx, cancelRun := loopCtx.Context()
	defer cancelRun()
	if ownLoop {
		defer func() {
			loopCtx.Cancel()
			loopCtx.Done()
		}()
	}

	reasoningToken := wrapCodingAgentReasoningToken(onToken)

	cfg := h.codingLLMConfigForSession(userID)
	httpClient := h.client
	subAgentFn := func(ctx context.Context, task *v2.TaskItem, config v2.TaskRunnerConfig, tokenCB func(string), progressCB func(string)) *v2.TaskRunResult {
		if task == nil {
			return &v2.TaskRunResult{Status: v2.TaskFailed, Error: "nil task"}
		}
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if progressCB != nil {
			progressCB(fmt.Sprintf(codingExecText("② Local task %d/%d: %s", "② 本机任务 %d/%d：%s", "② 本機任務 %d/%d：%s"), task.Index, totalTasks, task.Title))
		}
		v1Task := &TaskItem{
			Index:       task.Index,
			Title:       task.Title,
			Description: task.Description,
			Kind:        task.Kind,
			Files:       task.Files,
			DependsOn:   task.DependsOn,
		}
		var fn subAgentTaskFunc
		if runTaskWithSubAgent != nil {
			fn = runTaskWithSubAgent
		} else {
			fn = RunTaskWithSubAgent
		}
		v1Result := fn(h, cfg, httpClient, v1Task, config.ProjectPath, config.RequirementsCtx, config.DesignCtx, nil, loopCtx, tokenCB, progressCB)
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if v1Result == nil {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskFailed, Error: "SubAgent returned nil"}
		}
		status := mapLocalCodingSubAgentStatusForRetry(v1Result.Status)
		if progressCB != nil {
			switch status {
			case v2.TaskPassed:
				progressCB(fmt.Sprintf(codingExecText("✓ Local task %d/%d done: %s", "✓ 本机任务 %d/%d 完成：%s", "✓ 本機任務 %d/%d 完成：%s"), task.Index, totalTasks, task.Title))
			case v2.TaskSkipped:
				progressCB(fmt.Sprintf(codingExecText("⊘ Local task %d/%d skipped: %s", "⊘ 本机任务 %d/%d 跳过：%s", "⊘ 本機任務 %d/%d 跳過：%s"), task.Index, totalTasks, task.Title))
			default:
				progressCB(fmt.Sprintf(codingExecText("❌ Local task %d/%d failed: %s", "❌ 本机任务 %d/%d 失败：%s", "❌ 本機任務 %d/%d 失敗：%s"), task.Index, totalTasks, task.Title))
			}
		}
		return &v2.TaskRunResult{
			TaskIndex:      task.Index,
			Title:          task.Title,
			Status:         status,
			Summary:        v1Result.Summary,
			FilesCreated:   v1Result.FilesCreated,
			FilesModified:  v1Result.FilesModified,
			CommandsRun:    codingSubAgentVerificationEvidence(v1Result.CommandsRun, v1Result.lastEditSeq),
			Error:          v1Result.Error,
			RuntimeTaskID:  v1Result.RuntimeTaskID,
			RuntimeHandoff: v1Result.RuntimeHandoff,
			Children:       cloneChildTaskViews(v1Result.Children),
		}
	}

	config := v2.TaskRunnerConfig{
		ProjectPath:     state.ProjectPath,
		RequirementsCtx: reqCtx,
		DesignCtx:       designCtx,
		MaxRetries:      0,
		TDDMode:         true,
		MaxParallel:     1,
	}

	runner := v2.NewTaskRunner(config, subAgentFn)
	allResults := runner.RunAll(runCtx, tasks, reasoningToken, func(progress string) {
		log.Printf("[workflow-v2-exec] %s", progress)
		emitProgress(progress)
	})

	allResults = autoRetryFailedCodingTasks(runCtx, loopCtx, config, subAgentFn, tasks, allResults, reasoningToken, emitProgress, "local")

	cancelled := runCtx.Err() != nil || loopCtx.IsCancelled()
	report := formatTaskRunResultsReportEx(allResults, cancelled)
	emitCodingAgentFinishToken(onToken, report, allResults, cancelled)

	return h.finalizeCodingImplementation(userID, state, tasks, allResults, report, cancelled, false, codingExecCheckpoint{
		IsRemote:        false,
		Tasks:           tasks,
		Results:         allResults,
		RequirementsCtx: reqCtx,
		DesignCtx:       designCtx,
		ProjectPath:     state.ProjectPath,
		Cancelled:       cancelled,
	}, onProgress)
}

// handleWorkflowV2RemoteExecutionPhaseWithProgress runs coding workflow
// implementation tasks on a remote host via SSH + RemoteCodingSubAgent.
// parentLoop (when non-nil) shares cancellation with the AI assistant turn so
// the user can stop remote execution via the normal cancel control.
func (h *IMMessageHandler) handleWorkflowV2RemoteExecutionPhaseWithProgress(userID string, state *v2.WorkflowState, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	if state == nil || !state.IsExecutionPhase() {
		return nil
	}
	onProgress = wrapCodingAgentUserProgress(onProgress)

	tasksPhaseOutput := getPhaseOutput(state, "tasks")
	if tasksPhaseOutput == "" {
		if wf := h.getWorkflowV2(); wf != nil {
			if fresh := wf.machine.GetActive(userID); fresh != nil {
				tasksPhaseOutput = getPhaseOutput(fresh, "tasks")
				if tasksPhaseOutput != "" {
					state = fresh
				}
			}
		}
	}
	if tasksPhaseOutput == "" {
		log.Printf("[workflow-v2-remote-exec] no task breakdown output, falling back")
		return nil
	}
	tasks := v2.ParseTaskList(tasksPhaseOutput)
	if len(tasks) == 0 {
		log.Printf("[workflow-v2-remote-exec] no tasks parsed, falling back")
		return nil
	}

	host, user, _, port, _ := codingWorkflowRemoteEnvFromState(state)
	if port <= 0 {
		port = 22
	}
	totalTasks := len(tasks)
	emitRemoteProgress := func(msg string) {
		if onProgress != nil && strings.TrimSpace(msg) != "" {
			onProgress(msg)
		}
	}

	// Cancellation: prefer the assistant turn's LoopContext so Stop cancels SSH work.
	loopCtx := parentLoop
	ownLoop := false
	if loopCtx == nil {
		loopCtx = NewLoopContext("workflow-remote-coding-exec", h.getMaclawAgentMaxIterations(), h.client)
		ownLoop = true
	}
	ensureLoopCtxUserID(loopCtx, userID)
	loopCtx.WorkflowID = state.ID
	runCtx, cancelRun := loopCtx.Context()
	defer cancelRun()
	if ownLoop {
		defer func() {
			loopCtx.Cancel()
			loopCtx.Done()
		}()
	}

	if loopCtx.IsCancelled() || runCtx.Err() != nil {
		return &IMAgentResponse{Text: codingExecText(
			"Remote coding cancelled",
			"远程编码已取消",
			"遠端編碼已取消",
		)}
	}

	emitRemoteProgress(fmt.Sprintf(codingExecText(
		"① Connecting to remote %s@%s:%d …",
		"① 正在连接远程服务器 %s@%s:%d …",
		"① 正在連線遠端伺服器 %s@%s:%d …",
	), user, host, port))

	sessionID, remoteWorkDir, errMsg := h.ensureCodingWorkflowRemoteSSHSession(userID, state)
	if errMsg != "" {
		emitRemoteProgress(codingExecText("❌ Remote connection failed: ", "❌ 远程连接失败: ", "❌ 遠端連線失敗: ") + errMsg)
		return &IMAgentResponse{Text: errMsg, Error: errMsg}
	}
	if loopCtx.IsCancelled() || runCtx.Err() != nil {
		emitRemoteProgress(codingExecText(
			"⏹ Cancelled after SSH connect — no coding tasks started",
			"⏹ 远程连接后已取消，未开始编码任务",
			"⏹ 遠端連線後已取消，未開始編碼任務",
		))
		return &IMAgentResponse{Text: codingExecText(
			"Remote coding cancelled (SSH connected but no tasks ran)",
			"远程编码已取消（SSH 已连接但未执行任务）",
			"遠端編碼已取消（SSH 已連線但未執行任務）",
		)}
	}
	emitRemoteProgress(fmt.Sprintf(codingExecText(
		"② SSH connected %s@%s:%d, work dir %s, %d coding tasks",
		"② SSH 已连接 %s@%s:%d，工作目录 %s，共 %d 个编码任务",
		"② SSH 已連線 %s@%s:%d，工作目錄 %s，共 %d 個編碼任務",
	), user, host, port, remoteWorkDir, totalTasks))

	// Mark phase executing (locked path)
	if wf := h.getWorkflowV2(); wf != nil {
		if err := wf.machine.MarkPhaseExecuting(userID); err != nil {
			log.Printf("[workflow-v2-remote-exec] MarkPhaseExecuting failed: %v", err)
		}
		if fresh := wf.machine.GetActive(userID); fresh != nil {
			state = fresh
		}
	}
	h.emitWorkflowV2Progress(userID, state)

	reqCtx := truncateRunesV2(getPhaseOutput(state, "requirements"), 500)
	designCtx := truncateRunesV2(getPhaseOutput(state, "design"), 500)
	log.Printf("[workflow-v2-remote-exec] starting: %d tasks session=%s workdir=%s", totalTasks, sessionID, remoteWorkDir)

	reasoningToken := wrapCodingAgentReasoningToken(onToken)

	cfg := h.codingLLMConfigForSession(userID)
	httpClient := h.client

	// 1-based ordinal for user-facing progress (TaskItem.Index may already be 1-based).
	taskOrdinal := func(task *v2.TaskItem, fallback int) int {
		if task != nil && task.Index > 0 {
			return task.Index
		}
		return fallback
	}

	subAgentFn := func(ctx context.Context, task *v2.TaskItem, config v2.TaskRunnerConfig, tokenCB func(string), progressCB func(string)) *v2.TaskRunResult {
		if task == nil {
			return &v2.TaskRunResult{Status: v2.TaskFailed, Error: "nil task"}
		}
		ord := taskOrdinal(task, 0)
		title := strings.TrimSpace(task.Title)
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			if progressCB != nil {
				progressCB(codingExecRemoteTaskProgress("cancel", ord, totalTasks, title, ""))
			}
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if progressCB != nil {
			progressCB(codingExecRemoteTaskProgress("start", ord, totalTasks, title, ""))
		}

		desc, taskContext := buildCodingRemoteTaskPrompt(task, config.RequirementsCtx, config.DesignCtx)

		// Nest agent progress under the current task banner.
		nestedProgress := progressCB
		if progressCB != nil {
			nestedProgress = func(msg string) {
				if isCodingAgentUserProgressText(msg) {
					progressCB(msg)
					return
				}
				msg = strings.TrimSpace(msg)
				if msg != "" {
					log.Printf("[workflow-v2-remote-exec] T%d %s", ord, truncateRunesV2(msg, 200))
				}
			}
		}

		agent := NewRemoteCodingSubAgent(h, cfg, httpClient, sessionID, remoteWorkDir, remoteWorkDir, loopCtx)
		agent.SetCallbacks(wrapCodingAgentReasoningToken(tokenCB), nestedProgress)
		agent.SetSourcePreviewEnabled(true)
		if h.app != nil {
			codingKB := h.app.ensureCodingKnowledgeStore()
			generalKB := getAutoRecallStoreForApp(h.app, false)
			agent.SetKnowledgeStores(codingKB, generalKB)
			agent.SetMemoryStore(h.currentMemoryStore())
		}
		result := agent.ExecuteTask(desc, taskContext)
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			if progressCB != nil {
				progressCB(codingExecRemoteTaskProgress("cancel", ord, totalTasks, title, ""))
			}
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if result == nil {
			if progressCB != nil {
				progressCB(codingExecRemoteTaskProgress("fail_nil", ord, totalTasks, title, ""))
			}
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: title, Status: v2.TaskFailed, Error: "RemoteCodingSubAgent returned nil"}
		}
		status := mapRemoteCodingSubAgentStatus(result.Status)
		if progressCB != nil {
			switch status {
			case v2.TaskPassed:
				progressCB(codingExecRemoteTaskProgress("pass", ord, totalTasks, title, ""))
			case v2.TaskSkipped:
				if isCodingExecCancelError(result.Error) || strings.Contains(strings.ToLower(result.Status), "cancel") {
					progressCB(codingExecRemoteTaskProgress("cancel", ord, totalTasks, title, ""))
				} else {
					progressCB(codingExecRemoteTaskProgress("skip", ord, totalTasks, title, ""))
				}
			default:
				errBrief := strings.TrimSpace(result.Error)
				if errBrief == "" {
					errBrief = result.Status
				}
				progressCB(codingExecRemoteTaskProgress("fail", ord, totalTasks, title, truncateRunesV2(errBrief, 80)))
			}
		}
		return &v2.TaskRunResult{
			TaskIndex:      task.Index,
			Title:          title,
			Status:         status,
			Summary:        result.Summary,
			FilesCreated:   result.FilesCreated,
			FilesModified:  result.FilesModified,
			FileChanges:    codingSubAgentTaskFileChanges(result.DiffStat, result.FilesCreated),
			CommandsRun:    codingSubAgentVerificationEvidence(result.CommandsRun, result.lastEditSeq),
			Error:          result.Error,
			RuntimeTaskID:  result.RuntimeTaskID,
			RuntimeHandoff: result.RuntimeHandoff,
			Children:       cloneChildTaskViews(result.Children),
		}
	}

	// ProjectPath for TaskRunner is local workspace for docs; remote agent uses remoteWorkDir.
	config := v2.TaskRunnerConfig{
		ProjectPath:     state.ProjectPath,
		RequirementsCtx: reqCtx,
		DesignCtx:       designCtx,
		MaxRetries:      0,
		TDDMode:         true,
		MaxParallel:     1,
	}
	runner := v2.NewTaskRunner(config, subAgentFn)
	allResults := runner.RunAll(runCtx, tasks, reasoningToken, func(progress string) {
		log.Printf("[workflow-v2-remote-exec] %s", progress)
		emitRemoteProgress(progress)
	})

	allResults = autoRetryFailedCodingTasks(runCtx, loopCtx, config, subAgentFn, tasks, allResults, reasoningToken, emitRemoteProgress, "remote")

	cancelled := runCtx.Err() != nil || loopCtx.IsCancelled()
	report := formatTaskRunResultsReportEx(allResults, cancelled)
	emitRemoteProgress(fmt.Sprintf(codingExecText(
		"④ Remote coding phase finished (%d tasks), summarizing…",
		"④ 远程编码阶段结束（%d 个任务），正在汇总…",
		"④ 遠端編碼階段結束（%d 個任務），正在彙總…",
	), totalTasks))
	emitCodingAgentFinishToken(onToken, report, allResults, cancelled)

	cp := codingExecCheckpoint{
		IsRemote:        true,
		Tasks:           tasks,
		Results:         allResults,
		RequirementsCtx: reqCtx,
		DesignCtx:       designCtx,
		ProjectPath:     state.ProjectPath,
		RemoteSessionID: sessionID,
		RemoteWorkDir:   remoteWorkDir,
		RemoteHost:      host,
		RemoteUser:      user,
		RemotePort:      port,
		Cancelled:       cancelled,
	}
	resp := h.finalizeCodingImplementation(userID, state, tasks, allResults, report, cancelled, true, cp, onProgress)
	// On full success, re-arm pure remote coding for continued chat
	// (including cancel-after-last-task races where all results already Passed).
	if resp != nil && allCodingTasksPassed(tasks, allResults) && sessionID != "" {
		remoteCtx := remoteCodingTemplateContext{
			SessionID:  sessionID,
			WorkDir:    remoteWorkDir,
			ProjectDir: remoteWorkDir,
		}
		h.rearmStickyRemoteCodingEnvironment(userID, remoteCtx)
		if taskPath := remoteTaskPathFromWorkflowState(state); taskPath != "" {
			h.bindCodingWorkflowRemoteTaskSticky(userID, taskPath, host, user, remoteWorkDir, port)
			taskOwner := projectSessionOwnerID(taskPath)
			if taskOwner != "" && taskOwner != userID {
				h.rearmStickyRemoteCodingEnvironment(taskOwner, remoteCtx)
				h.bindCodingWorkflowRemoteTaskSticky(taskOwner, taskPath, host, user, remoteWorkDir, port)
			}
		}
	}
	return resp
}

// finalizeCodingImplementation records success (advance) or saves checkpoint for resume.
func (h *IMMessageHandler) finalizeCodingImplementation(
	userID string,
	state *v2.WorkflowState,
	tasks []*v2.TaskItem,
	results []v2.TaskRunResult,
	report string,
	cancelled bool,
	isRemote bool,
	cp codingExecCheckpoint,
	onProgress func(string),
) *IMAgentResponse {
	// The ledger is the execution source of truth. Workflow gets only a bounded
	// projection (the normal report plus opaque RuntimeTaskID references), while
	// ConversationMemory gets one recovery-facing opaque reference. Neither
	// surface receives command/tool payloads or an implicit replay plan.
	h.projectCodingRuntimeProjection(userID, state, results, report, cancelled)
	_, failed, skipped := countTaskRunStatuses(results)
	// Advance only when every task has a Passed result. A cancel that races
	// after the last task still advances; empty/partial results never do.
	allOK := allCodingTasksPassed(tasks, results)

	if allOK {
		// Persist the completed Ledger -> Workflow handoff before attempting the
		// Workflow write. A crash or store failure after the executor committed
		// must leave an opaque, recoverable projection marker rather than cause a
		// later workflow resume to invoke the coding executor again.
		cp.Results = results
		cp.Cancelled = false
		cp.IsRemote = isRemote
		cp.ProjectionPending = true
		if state != nil {
			cp.WorkflowID = state.ID
			if phase := state.ActivePhase(); phase != nil {
				cp.WorkflowPhaseID = phase.ID
			}
			if strings.TrimSpace(cp.ProjectPath) == "" {
				cp.ProjectPath = state.ProjectPath
			}
		}
		h.storeCodingExecCheckpoint(userID, cp)
		if wf := h.getWorkflowV2(); wf != nil {
			if err := wf.machine.RecordOutput(userID, report); err != nil {
				log.Printf("[workflow-v2-exec] durable coding completed but Workflow projection failed: user=%s err=%v", userID, err)
				return h.completedCodingProjectionPendingResponse(tasks, results, report)
			}
			// The coding phase itself is now durably projected. Any following
			// auto-generated workflow phase is ordinary Workflow metadata and is
			// never grounds to rerun the already completed coding executor.
			// The clear is lineage-aware: a stale detached review must not wipe
			// a checkpoint a foreign turn wrote after its base.
			h.clearCodingExecCheckpointIfLineage(userID, cp)
			if updatedState := wf.machine.GetActive(userID); updatedState != nil {
				if nextPhase := updatedState.ActivePhase(); nextPhase != nil && nextPhase.ExecMode == v2.ExecModeAutoFromPrev {
					if onProgress != nil {
						onProgress(codingExecText(
							"⑤ Auto-advancing to acceptance…",
							"⑤ 自动进入验收阶段…",
							"⑤ 自動進入驗收階段…",
						))
					}
					log.Printf("[workflow-v2-exec] auto-completing phase=%s", nextPhase.ID)
					if err := wf.machine.RecordOutput(userID, report); err != nil {
						log.Printf("[workflow-v2-exec] durable coding completed but auto phase projection failed: user=%s err=%v", userID, err)
					}
				}
			}
			if updatedState := wf.machine.GetActive(userID); updatedState != nil {
				h.emitWorkflowV2Progress(userID, updatedState)
			} else if state != nil {
				emitWorkflowV2Event(h.app, "workflow:phase_update", map[string]interface{}{
					"id":             state.ID,
					"status":         "completed",
					"type":           state.Type,
					"project_path":   workflowEventProjectPath(state),
					"event_scope_id": h.app.getEventScopeID(userID),
				})
			}
		}
		if onProgress != nil {
			if isRemote {
				onProgress(codingExecText(
					"✅ Workflow remote execution completed",
					"✅ 工作流远程执行全部完成",
					"✅ 工作流遠端執行全部完成",
				))
			} else {
				onProgress(codingExecText(
					"✅ Workflow local execution completed",
					"✅ 工作流本机执行全部完成",
					"✅ 工作流本機執行全部完成",
				))
			}
		}
		resp := &IMAgentResponse{Text: formatCodingExecCompletedUserText(report)}
		setCodingStepOutcomes(resp, results)
		return resp
	}

	// Partial / cancelled: keep phase open and store checkpoint.
	cp.Results = results
	cp.Cancelled = cancelled
	cp.IsRemote = isRemote
	if state != nil {
		cp.WorkflowID = state.ID
		if strings.TrimSpace(cp.ProjectPath) == "" {
			cp.ProjectPath = state.ProjectPath
		}
	}
	h.storeCodingExecCheckpoint(userID, cp)
	// A delivered child-result handoff continues automatically: the fresh
	// review attempt consumes it under the same durable gates as the explicit
	// 「审阅子任务结果」 action, so the main task keeps running without a
	// manual click. The hop budget bounds repeated spawn→review chains.
	if !cancelled && cp.AutoReviewHops < codingAutoChildReviewMaxHops {
		if store, closeStore, storeErr := openGUICodingRuntimeStore(h); storeErr == nil {
			ready := codingChildReviewTargetsReady(store, cp)
			closeStore()
			// A superseded lineage must not spend a fresh parent attempt:
			// every checkpoint write from it would be dropped anyway.
			if ready && cp.reviewEpoch != 0 && !h.codingExecCheckpointLineageCurrent(userID, cp) {
				ready = false
			}
			if ready {
				cp.AutoReviewHops++
				h.storeCodingExecCheckpoint(userID, cp)
				// The hop store itself is lineage-fenced: if a foreign write
				// landed after the probe, this store was dropped and every
				// later write in the review would be dropped too. Fall through
				// to the ordinary incomplete response instead.
				if cp.reviewEpoch != 0 && !h.codingExecCheckpointLineageCurrent(userID, cp) {
					ready = false
				}
			}
			if ready {
				if onProgress != nil {
					onProgress(codingExecText(
						"▶ Child findings delivered — auto-reviewing and continuing the main task…",
						"▶ 子任务结论已交付 — 自动审阅并继续主任务…",
						"▶ 子任務結論已交付 — 自動審閱並繼續主任務…",
					))
				}
				log.Printf("[coding-child-review] auto-chaining review user=%s hops=%d", userID, cp.AutoReviewHops)
				return h.reviewCodingExecChildResults(userID, state, cp, onProgress, nil, nil)
			}
		}
	}
	if wf := h.getWorkflowV2(); wf != nil {
		if err := wf.machine.SaveExecutionProgress(userID, report); err != nil {
			log.Printf("[workflow-v2-exec] SaveExecutionProgress failed: %v", err)
		}
		if updated := wf.machine.GetActive(userID); updated != nil {
			h.emitWorkflowV2Progress(userID, updated)
		}
	}
	if onProgress != nil {
		if cancelled {
			onProgress(codingExecText(
				"⏹ Coding paused — workflow stays on coding execution (retry failed / continue)",
				"⏹ 编码已暂停，工作流停在「编码执行」— 可 重试失败 / 继续执行",
				"⏹ 編碼已暫停，工作流停在「編碼執行」— 可 重試失敗 / 繼續執行",
			))
		} else if failed > 0 {
			onProgress(fmt.Sprintf(codingExecText(
				"⚠ %d failed tasks remain — workflow stays on coding execution",
				"⚠ 仍有 %d 个失败任务，工作流停在「编码执行」",
				"⚠ 仍有 %d 個失敗任務，工作流停在「編碼執行」",
			), failed))
		} else {
			onProgress(fmt.Sprintf(codingExecText(
				"⚠ Coding incomplete (%d skipped/blocked) — workflow stays on coding execution",
				"⚠ 编码未全部完成（%d 步跳过或未开始），工作流停在「编码执行」",
				"⚠ 編碼未全部完成（%d 步跳過或未開始），工作流停在「編碼執行」",
			), skipped+countBlockedTaskRuns(results)))
		}
	}
	resp := &IMAgentResponse{
		Text:    formatCodingExecIncompleteUserText(cp, isRemote, report),
		Actions: codingExecResumeActions(cp),
	}
	setCodingStepOutcomes(resp, results)
	return resp
}

func (h *IMMessageHandler) completedCodingProjectionPendingResponse(tasks []*v2.TaskItem, results []v2.TaskRunResult, report string) *IMAgentResponse {
	_ = tasks
	resp := &IMAgentResponse{Text: formatCodingExecProjectionPendingUserText(report)}
	setCodingStepOutcomes(resp, results)
	return resp
}

// runCodingExecFromCheckpoint re-runs failed or incomplete tasks from a checkpoint.
func (h *IMMessageHandler) runCodingExecFromCheckpoint(userID, action string, state *v2.WorkflowState, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	onProgress = wrapCodingAgentUserProgress(onProgress)
	// Take the directed ids before any early return. This attempt owns them;
	// leaving them stored would make a later workbench turn rerun those steps.
	directed := []string(nil)
	if action == codingExecRetryActionFailed || action == codingExecRetryActionResume {
		directed = h.takeCodingExecRetrySteps(userID)
	}
	cp, ok := h.loadCodingExecCheckpoint(userID)
	if !ok || len(cp.Tasks) == 0 {
		return &IMAgentResponse{Text: codingExecText(
			"No coding checkpoint to retry. Please re-enter the coding execution phase.",
			"没有可重试的编码检查点。请重新进入编码执行阶段。",
			"沒有可重試的編碼檢查點。請重新進入編碼執行階段。",
		)}
	}
	// Prefer live state path/env.
	if state == nil {
		if wf := h.getWorkflowV2(); wf != nil {
			state = wf.machine.GetActive(userID)
		}
	}
	if !codingExecCheckpointMatchesActive(cp, state) {
		h.clearCodingExecCheckpoint(userID)
		return &IMAgentResponse{Text: codingExecText(
			"The coding checkpoint expired or does not match the current workflow and was cleared. Please re-enter coding execution.",
			"编码检查点已过期或与当前工作流不匹配，已清除。请重新进入编码执行阶段。",
			"編碼檢查點已過期或與目前工作流不符，已清除。請重新進入編碼執行階段。",
		)}
	}
	var targets []*v2.TaskItem
	if len(directed) > 0 {
		selected, selErr := codingExecSelectRetrySteps(cp.Tasks, cp.Results, directed)
		if selErr != nil {
			return &IMAgentResponse{Text: selErr.Error(), Error: selErr.Error()}
		}
		targets = selected
	} else {
		switch action {
		case codingExecRetryActionFailed:
			targets = failedTaskItemsFromResults(cp.Tasks, cp.Results)
		case codingExecRetryActionResume:
			targets = incompleteTaskItemsFromResults(cp.Tasks, cp.Results)
		case codingExecRetryActionReviewChildren:
			return h.reviewCodingExecChildResults(userID, state, cp, onProgress, onToken, parentLoop)
		default:
			return &IMAgentResponse{Text: codingExecText(
				fmt.Sprintf("Unknown retry action. Send “%s” or “%s”.", codingExecCmdRetryFailed(), codingExecCmdResume()),
				fmt.Sprintf("未知重试动作。请发送「%s」或「%s」。", codingExecCmdRetryFailed(), codingExecCmdResume()),
				fmt.Sprintf("未知重試動作。請傳送「%s」或「%s」。", codingExecCmdRetryFailed(), codingExecCmdResume()),
			)}
		}
	}
	if len(targets) == 0 {
		return &IMAgentResponse{Text: codingExecText(
			"No tasks need retry.",
			"没有需要重试的任务。",
			"沒有需要重試的任務。",
		)}
	}
	// Subset re-run must not re-evaluate DependsOn against an incomplete result set.
	targets = tasksForSubsetRerun(targets)
	if onProgress != nil {
		label := codingExecCmdRetryFailed()
		if action == codingExecRetryActionResume {
			label = codingExecCmdResume()
		}
		onProgress(fmt.Sprintf(codingExecText(
			"▶ %s: %d tasks…",
			"▶ %s：%d 个任务…",
			"▶ %s：%d 個任務…",
		), label, len(targets)))
	}
	// Keep phase status consistent with first-run execution.
	if wf := h.getWorkflowV2(); wf != nil {
		if err := wf.machine.MarkPhaseExecuting(userID); err != nil {
			log.Printf("[coding-exec-retry] MarkPhaseExecuting failed: %v", err)
		}
		if fresh := wf.machine.GetActive(userID); fresh != nil {
			state = fresh
		}
	}

	if cp.IsRemote || isCodingWorkflowRemoteExecution(state) {
		return h.runCodingExecTargetsRemote(userID, state, cp, targets, onProgress, onToken, parentLoop)
	}
	return h.runCodingExecTargetsLocal(userID, state, cp, targets, onProgress, onToken, parentLoop)
}

// reviewCodingExecChildResults begins a fresh, explicit parent review attempt
// only after Runtime confirms every child has delivered its bounded result. It
// never uses an old parent transcript, command, tool argument, or prior model
// context. The only injected evidence is the host ledger for that child:
// status, paths the host opened, and a localization file or symbol the host
// already accepted against those paths. The child's own message stays behind.
func (h *IMMessageHandler) reviewCodingExecChildResults(userID string, state *v2.WorkflowState, cp codingExecCheckpoint, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	targets := childHandoffTaskItemsFromResults(cp.Tasks, cp.Results)
	if len(targets) == 0 {
		return &IMAgentResponse{Text: codingExecText(
			"No Runtime child-result handoff is ready for review.",
			"没有可审阅的 Runtime 子任务结果交接。",
			"沒有可審閱的 Runtime 子任務結果交接。",
		)}
	}
	store, closeStore, err := openGUICodingRuntimeStore(h)
	if err != nil {
		return &IMAgentResponse{Text: codingExecText("Unable to open the coding Runtime ledger.", "无法打开编码 Runtime 台账。", "無法開啟編碼 Runtime 台帳。"), Error: err.Error()}
	}
	defer closeStore()
	byIndex := make(map[int]v2.TaskRunResult, len(cp.Results))
	for _, result := range cp.Results {
		byIndex[result.TaskIndex] = result
	}
	continuations := make(map[int]*codingruntime.ParentContinuation, len(targets))
	for _, target := range targets {
		result := byIndex[target.Index]
		continuation, prepareErr := (codingruntime.ChildTaskService{Store: store}).PrepareParentContinuation(result.RuntimeTaskID)
		if prepareErr != nil {
			return &IMAgentResponse{Text: codingExecText(
				"Child results are not ready for review yet; the parent was not restarted.",
				"子任务结果尚未准备好审阅；父任务没有被重新启动。",
				"子任務結果尚未準備好審閱；父任務沒有被重新啟動。",
			)}
		}
		continuations[target.Index] = continuation
	}
	// This action bypasses the ordinary retry switch, so explicitly preserve
	// the phase transition used by all implementation executions.
	if wf := h.getWorkflowV2(); wf != nil {
		if err := wf.machine.MarkPhaseExecuting(userID); err != nil {
			log.Printf("[coding-child-review] MarkPhaseExecuting failed: %v", err)
		}
		if fresh := wf.machine.GetActive(userID); fresh != nil {
			state = fresh
		}
	}
	if onProgress != nil {
		onProgress(fmt.Sprintf(codingExecText(
			"▶ Reviewing bounded child results for %d task(s)…",
			"▶ 正在审阅 %d 个任务的受限子任务结果…",
			"▶ 正在審閱 %d 個任務的受限子任務結果…",
		), len(targets)))
	}
	if cp.IsRemote || isCodingWorkflowRemoteExecution(state) {
		return h.runCodingExecChildReviewTargetsRemote(userID, state, cp, targets, continuations, onProgress, onToken, parentLoop)
	}
	return h.runCodingExecChildReviewTargetsLocal(userID, state, cp, targets, continuations, onProgress, onToken, parentLoop)
}

func codingRuntimeChildReviewContext(continuation *codingruntime.ParentContinuation) string {
	if continuation == nil {
		return ""
	}
	const maxResults = 8
	// 360 runes bound the opened-file list. Localization lines are kept
	// separately inside codingRuntimeChildReviewSummary.
	const maxSummaryRunes = 360
	var b strings.Builder
	b.WriteString(codingChildReviewContextHeader + "\n")
	b.WriteString("This is a fresh review attempt. The lines below are host facts from the child ledger. Read the named files and file your own report. Do not replay a command or a prior parent tool action.\n")
	for i, result := range continuation.ChildResults {
		if i >= maxResults {
			break
		}
		fmt.Fprintf(&b, "- Child %d (%s): %s\n", i+1, codingHandoffStatusWord(result.Status), codingRuntimeChildReviewSummary(result.Status, result.Summary, maxSummaryRunes))
		if digest := codingHandoffDigestText(result.EvidenceDigest); digest != "" {
			fmt.Fprintf(&b, "  Evidence digest: %s\n", digest)
		}
	}
	return strings.TrimSpace(b.String())
}

// codingChildErrorFactMaxRunes bounds one durable error fact line. The value
// is host-compacted prose (compactSubAgentErrorSummary's own output can run
// to 1000 runes); the ledger fact line stays a single short line.
const codingChildErrorFactMaxRunes = 240

// codingChildCancelErrorMarkers are the bare cancellation causes the loop
// reports for an interrupted turn. They carry no information beyond the
// status word the summary already leads with — a durable "error=cancelled"
// line would render as a red reason under an 「已取消」 row.
var codingChildCancelErrorMarkers = map[string]struct{}{
	"cancelled":        {},
	"canceled":         {},
	"context canceled": {},
}

// codingChildErrorFactLine renders a non-completed child's failure reason as
// one `error=` fact line for the durable child summary. A completed child
// carries no error line, a bare cancellation cause stays absent, and an
// empty cause stays absent rather than writing "error=" with nothing behind
// it. The cap is exact — no truncation suffix — because the fact schema is
// one single line of bounded length, and truncateRunesForSubAgent's
// "…（已截断）" tail would break both.
func codingChildErrorFactLine(status codingruntime.TaskStatus, errText string) string {
	if status == codingruntime.TaskCompleted {
		return ""
	}
	flat := strings.Join(strings.Fields(strings.TrimSpace(errText)), " ")
	if _, bare := codingChildCancelErrorMarkers[strings.ToLower(flat)]; bare {
		return ""
	}
	if runes := []rune(flat); len(runes) > codingChildErrorFactMaxRunes {
		flat = string(runes[:codingChildErrorFactMaxRunes])
	}
	if flat == "" {
		return ""
	}
	return "error=" + flat
}

// codingReadOnlyChildHandoffSummary is the only text a read-only child may
// leave for a later parent attempt. Each line is a host fact: the status
// enum, counts the host incremented, paths the host opened, and localization
// fields the host already accepted and checked against those paths.
// root_cause_symbol is copied only when that token occurred in source text
// the host returned for the opened file. The model's message, causal
// sentences, reproduction text, and command arguments stay on the child
// and are not copied. observed is keyed by the opened path; a nil map
// omits the symbol.
func codingReadOnlyChildHandoffSummary(status codingruntime.TaskStatus, iterations, toolCalls int, filesRead []string, evidence *CodingSubAgentLocalizationEvidence, observed map[string]map[string]struct{}) string {
	if iterations < 0 {
		iterations = 0
	}
	if toolCalls < 0 {
		toolCalls = 0
	}
	files, _ := codingHandoffFileLines(filesRead, localizationRootFile(evidence))
	lines := []string{
		codingHandoffStatusLine(status),
		fmt.Sprintf("iterations=%d tool_calls=%d", iterations, toolCalls),
	}
	// Localization is the fact the next attempt reviews. It is written before
	// the file list so a later prefix trim cannot drop the cause and keep
	// only the extra paths.
	lines = append(lines, codingHandoffLocalizationLines(filesRead, evidence, observed)...)
	lines = append(lines, files...)
	return strings.Join(lines, "\n")
}

func codingReadOnlyChildRefusal(status codingruntime.TaskStatus, reason string) codingruntime.ChildTaskResult {
	summary := codingHandoffStatusLine(status)
	switch reason {
	case "role", "policy", "cancelled", "no_result":
		summary += "\nreason=" + reason
	}
	return codingruntime.ChildTaskResult{Status: status, Summary: summary}
}

// codingRuntimeChildReviewSummary renders a stored child summary for a fresh
// parent prompt. Only host-fact lines are kept. Model prose, including a
// sentence that names a file or a command, does not match the ledger schema
// and is dropped. The status word comes from the result enum, not from the
// stored text.
//
// Accepted localization is one bounded line per field, so it is kept even
// when it lands after the file list in an older row. limit trims only the
// extra files_read lines. A stored row can claim at most codingHandoffMaxFiles
// of those paths; further copies are ignored.
func codingRuntimeChildReviewSummary(status codingruntime.TaskStatus, summary string, limit int) string {
	statusLine := codingHandoffStatusLine(status)
	const (
		kindIterations = "iterations"
		kindCount      = "files_read_count"
		kindFile       = "root_cause_file"
		kindSymbol     = "root_cause_symbol"
		kindConfidence = "confidence"
		kindResearch   = "research_decision"
		kindReason     = "reason"
		kindError      = "error"
		kindRead       = "files_read"
	)
	found := map[string]string{}
	var files []string
	for _, line := range strings.Split(summary, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == statusLine || !codingHandoffFactLine(line) {
			continue
		}
		kind := codingHandoffFactKind(line)
		if kind == kindRead {
			if len(files) < codingHandoffMaxFiles {
				files = append(files, line)
			}
			continue
		}
		if _, ok := found[kind]; ok {
			continue
		}
		found[kind] = line
	}
	lines := []string{statusLine}
	for _, kind := range []string{kindIterations, kindReason, kindError, kindCount, kindFile, kindSymbol, kindConfidence, kindResearch} {
		if line, ok := found[kind]; ok {
			lines = append(lines, line)
		}
	}
	var b strings.Builder
	for _, line := range lines {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(line)
	}
	for _, line := range files {
		next := line
		if b.Len() > 0 {
			next = " " + line
		}
		if limit > 0 && utf8.RuneCountInString(b.String()+next) > limit {
			break
		}
		b.WriteString(next)
	}
	if b.Len() == 0 {
		return statusLine
	}
	return b.String()
}

func codingHandoffFactKind(line string) string {
	switch {
	case strings.HasPrefix(line, "iterations="):
		return "iterations"
	case strings.HasPrefix(line, "files_read_count="):
		return "files_read_count"
	case strings.HasPrefix(line, "files_read="):
		return "files_read"
	case strings.HasPrefix(line, "root_cause_file="):
		return "root_cause_file"
	case strings.HasPrefix(line, "root_cause_symbol="):
		return "root_cause_symbol"
	case strings.HasPrefix(line, "confidence="):
		return "confidence"
	case strings.HasPrefix(line, "research_decision="):
		return "research_decision"
	case strings.HasPrefix(line, "reason="):
		return "reason"
	case strings.HasPrefix(line, "error="):
		return "error"
	default:
		return ""
	}
}

func codingHandoffStatusLine(status codingruntime.TaskStatus) string {
	return "read-only child status=" + codingHandoffStatusWord(status)
}

func codingHandoffStatusWord(status codingruntime.TaskStatus) string {
	switch status {
	case codingruntime.TaskQueued, codingruntime.TaskRunning, codingruntime.TaskWaitingApproval, codingruntime.TaskWaitingChild,
		codingruntime.TaskInterrupted, codingruntime.TaskCompleted, codingruntime.TaskFailed, codingruntime.TaskBlocked, codingruntime.TaskCancelled:
		return string(status)
	default:
		return string(codingruntime.TaskFailed)
	}
}

func codingHandoffDigestText(value string) string {
	value = strings.TrimSpace(value)
	const prefix = "sha256:"
	if len(value) != len(prefix)+64 || !strings.HasPrefix(value, prefix) {
		return ""
	}
	for _, r := range value[len(prefix):] {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return ""
		}
	}
	return value
}

func codingHandoffFactLine(line string) bool {
	switch {
	case strings.HasPrefix(line, "iterations="):
		var iterations, toolCalls int
		_, err := fmt.Sscanf(line, "iterations=%d tool_calls=%d", &iterations, &toolCalls)
		return err == nil && iterations >= 0 && toolCalls >= 0 && fmt.Sprintf("iterations=%d tool_calls=%d", iterations, toolCalls) == line
	case strings.HasPrefix(line, "files_read_count="):
		var count int
		_, err := fmt.Sscanf(line, "files_read_count=%d", &count)
		return err == nil && count >= 0 && fmt.Sprintf("files_read_count=%d", count) == line
	case strings.HasPrefix(line, "files_read="):
		return codingHandoffKeyedPath(line, "files_read=")
	case strings.HasPrefix(line, "root_cause_file="):
		return codingHandoffKeyedPath(line, "root_cause_file=")
	case strings.HasPrefix(line, "root_cause_symbol="):
		return codingHandoffSymbolOK(strings.TrimPrefix(line, "root_cause_symbol="))
	case strings.HasPrefix(line, "confidence="):
		rest := strings.TrimPrefix(line, "confidence=")
		var value float64
		if _, err := fmt.Sscanf(rest, "%f", &value); err != nil || value <= 0 || value > 1 {
			return false
		}
		return rest == fmt.Sprintf("%.2f", value)
	case strings.HasPrefix(line, "research_decision="):
		switch strings.TrimPrefix(line, "research_decision=") {
		case "searched", "not_needed", "unavailable":
			return true
		default:
			return false
		}
	case strings.HasPrefix(line, "reason="):
		switch strings.TrimPrefix(line, "reason=") {
		case "role", "policy", "cancelled", "no_result":
			return true
		default:
			return false
		}
	case strings.HasPrefix(line, "error="):
		// One host-compacted cause line: single-line, trimmed, bounded. Model
		// prose never enters the ledger through this door — the writer is
		// codingChildErrorFactLine, and the parser accepts exactly its shape.
		rest := strings.TrimPrefix(line, "error=")
		return rest != "" && utf8.RuneCountInString(rest) <= codingChildErrorFactMaxRunes
	default:
		return false
	}
}

func codingHandoffKeyedPath(line, key string) bool {
	path := strings.TrimPrefix(line, key)
	if path != strings.TrimSpace(path) || strings.Contains(path, `\`) {
		return false
	}
	return codingHandoffPathOK(path) && key+path == line
}

const codingHandoffMaxFiles = 8

// codingHandoffMaxObservedSymbols bounds the identifier set kept for one
// opened file. Further tokens are dropped, so a symbol past the cap is
// omitted rather than accepted unread.
const codingHandoffMaxObservedSymbols = 8192

func codingHandoffFileLines(files []string, prefer string) ([]string, int) {
	seen := make(map[string]struct{}, len(files))
	clean := make([]string, 0, len(files))
	for _, file := range files {
		file = filepath.ToSlash(strings.TrimSpace(file))
		if !codingHandoffPathOK(file) {
			continue
		}
		if _, ok := seen[file]; ok {
			continue
		}
		seen[file] = struct{}{}
		clean = append(clean, file)
	}
	sort.Strings(clean)
	clean = codingHandoffPreferFile(clean, prefer)
	count := len(clean)
	if len(clean) > codingHandoffMaxFiles {
		clean = clean[:codingHandoffMaxFiles]
	}
	lines := []string{fmt.Sprintf("files_read_count=%d", count)}
	for _, file := range clean {
		lines = append(lines, "files_read="+file)
	}
	return lines, count
}

func codingHandoffPreferFile(files []string, prefer string) []string {
	prefer = filepath.ToSlash(strings.TrimSpace(prefer))
	if prefer == "" || len(files) == 0 {
		return files
	}
	idx := -1
	for i, file := range files {
		if sameLocalizationPath(file, prefer) {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return files
	}
	out := make([]string, 0, len(files))
	out = append(out, files[idx])
	out = append(out, files[:idx]...)
	out = append(out, files[idx+1:]...)
	return out
}

func localizationRootFile(evidence *CodingSubAgentLocalizationEvidence) string {
	if evidence == nil {
		return ""
	}
	return evidence.RootCauseFile
}

func codingHandoffLocalizationLines(files []string, evidence *CodingSubAgentLocalizationEvidence, observed map[string]map[string]struct{}) []string {
	if evidence == nil {
		return nil
	}
	if err := validateLocalizationEvidence(evidence, ""); err != nil {
		return nil
	}
	claimed := filepath.ToSlash(strings.TrimSpace(evidence.RootCauseFile))
	hostFile := ""
	for _, file := range files {
		file = filepath.ToSlash(strings.TrimSpace(file))
		if codingHandoffPathOK(file) && sameLocalizationPath(file, claimed) {
			hostFile = file
			break
		}
	}
	if hostFile == "" {
		return nil
	}
	lines := []string{"root_cause_file=" + hostFile}
	if symbol := strings.TrimSpace(evidence.RootCauseSymbol); codingHandoffSymbolSeen(symbol, codingHandoffSymbolsFor(hostFile, observed)) {
		lines = append(lines, "root_cause_symbol="+symbol)
	}
	lines = append(lines, fmt.Sprintf("confidence=%.2f", evidence.Confidence))
	switch strings.ToLower(strings.TrimSpace(evidence.ResearchDecision)) {
	case "searched", "not_needed", "unavailable":
		lines = append(lines, "research_decision="+strings.ToLower(strings.TrimSpace(evidence.ResearchDecision)))
	}
	return lines
}

// codingHandoffPathOK accepts a path the host opened. Whitespace, a URL, and
// shell metacharacters are rejected, so a model-chosen path cannot carry a
// command into the parent prompt. A real file with such a name is omitted.
func codingHandoffPathOK(path string) bool {
	if path == "" || path != strings.TrimSpace(path) || path != filepath.ToSlash(path) {
		return false
	}
	if strings.Contains(path, "://") || utf8.RuneCountInString(path) > 240 {
		return false
	}
	if err := validateLocalizationEvidencePath("path", path); err != nil {
		return false
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return false
		}
		switch r {
		case ';', '|', '&', '$', '`', '<', '>', '(', ')', '{', '}', '[', ']', '!', '*', '?', '~', '#', '"', '\'', '\\':
			return false
		}
	}
	return true
}

func codingHandoffSymbolOK(symbol string) bool {
	if symbol == "" || symbol != strings.TrimSpace(symbol) || utf8.RuneCountInString(symbol) > 160 {
		return false
	}
	for _, r := range symbol {
		if codingHandoffSymbolRune(r) {
			continue
		}
		return false
	}
	return true
}

func codingHandoffSymbolRune(r rune) bool {
	return r == '_' || r == '.' || r == ':' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// codingHandoffAccumulateSymbols records maximal identifier tokens from source
// text the host returned for path. The text itself is not kept.
func codingHandoffAccumulateSymbols(dst *map[string]map[string]struct{}, path, source string) {
	if dst == nil {
		return
	}
	path = filepath.ToSlash(strings.TrimSpace(path))
	if path == "" || source == "" {
		return
	}
	if *dst == nil {
		*dst = make(map[string]map[string]struct{})
	}
	tokens := (*dst)[path]
	if tokens == nil {
		tokens = make(map[string]struct{})
		(*dst)[path] = tokens
	}
	if len(tokens) >= codingHandoffMaxObservedSymbols {
		return
	}
	codingHandoffCollectSymbols(source, tokens)
}

func codingHandoffCollectSymbols(text string, tokens map[string]struct{}) {
	if tokens == nil || text == "" {
		return
	}
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		tok := text[start:end]
		start = -1
		if !codingHandoffTokenKeep(tok) || len(tokens) >= codingHandoffMaxObservedSymbols {
			return
		}
		tokens[tok] = struct{}{}
	}
	for i, r := range text {
		if codingHandoffSymbolRune(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		flush(i)
	}
	flush(len(text))
}

func codingHandoffTokenKeep(tok string) bool {
	if tok == "" || utf8.RuneCountInString(tok) > 160 {
		return false
	}
	for _, r := range tok {
		if r != '_' && r != '.' && r != ':' {
			return true
		}
	}
	return false
}

func codingHandoffCopySymbols(src map[string]map[string]struct{}) map[string]map[string]struct{} {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]map[string]struct{}, len(src))
	for path, tokens := range src {
		copied := make(map[string]struct{}, len(tokens))
		for token := range tokens {
			copied[token] = struct{}{}
		}
		out[path] = copied
	}
	return out
}

func codingHandoffSymbolsFrom(text string) map[string]struct{} {
	tokens := make(map[string]struct{})
	codingHandoffCollectSymbols(text, tokens)
	return tokens
}

func codingHandoffSymbolsFor(hostFile string, observed map[string]map[string]struct{}) map[string]struct{} {
	if len(observed) == 0 || hostFile == "" {
		return nil
	}
	if tokens, ok := observed[hostFile]; ok {
		return tokens
	}
	for path, tokens := range observed {
		path = filepath.ToSlash(strings.TrimSpace(path))
		if path == hostFile || sameLocalizationPath(path, hostFile) {
			return tokens
		}
	}
	return nil
}

// codingHandoffSymbolSeen reports that symbol is a token the host returned,
// or a dot/colon-separated piece of one. A character-class match is not enough.
func codingHandoffSymbolSeen(symbol string, tokens map[string]struct{}) bool {
	if !codingHandoffSymbolOK(symbol) || len(tokens) == 0 {
		return false
	}
	if _, ok := tokens[symbol]; ok {
		return true
	}
	for token := range tokens {
		if codingHandoffSymbolComponent(token, symbol) {
			return true
		}
	}
	return false
}

func codingHandoffSymbolComponent(token, symbol string) bool {
	if symbol == "" || symbol == token || len(symbol) > len(token) {
		return false
	}
	from := 0
	for from <= len(token)-len(symbol) {
		rel := strings.Index(token[from:], symbol)
		if rel < 0 {
			return false
		}
		start := from + rel
		end := start + len(symbol)
		if codingHandoffSymbolBounded(token, start, end) {
			return true
		}
		from = start + 1
	}
	return false
}

func codingHandoffSymbolBounded(token string, start, end int) bool {
	if start > 0 {
		r, size := utf8.DecodeLastRuneInString(token[:start])
		if size <= 0 || !codingHandoffSymbolSeparator(r) {
			return false
		}
	}
	if end < len(token) {
		r, size := utf8.DecodeRuneInString(token[end:])
		if size <= 0 || !codingHandoffSymbolSeparator(r) {
			return false
		}
	}
	return true
}

func codingHandoffSymbolSeparator(r rune) bool {
	return r == '.' || r == ':'
}

func (h *IMMessageHandler) runCodingExecChildReviewTargetsLocal(userID string, state *v2.WorkflowState, cp codingExecCheckpoint, targets []*v2.TaskItem, continuations map[int]*codingruntime.ParentContinuation, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	projectPath := cp.ProjectPath
	if state != nil && strings.TrimSpace(state.ProjectPath) != "" {
		projectPath = state.ProjectPath
	}
	loopCtx := parentLoop
	if loopCtx == nil {
		loopCtx = NewLoopContext("workflow-local-child-review", h.getMaclawAgentMaxIterations(), h.client)
		// Chained hops carry the trusted IM target inside the lineage
		// checkpoint so grandchildren keep the channel this detached
		// review's result should be pushed back to.
		loopCtx.DeliveryTarget = cp.reviewDeliveryTarget
		defer func() { loopCtx.Cancel(); loopCtx.Done() }()
	}
	ensureLoopCtxUserID(loopCtx, userID)
	if state != nil {
		loopCtx.WorkflowID = state.ID
	}
	runCtx, cancelRun := loopCtx.Context()
	defer cancelRun()
	cfg, total := h.codingLLMConfigForSession(userID), len(targets)
	subAgentFn := func(ctx context.Context, task *v2.TaskItem, config v2.TaskRunnerConfig, tokenCB func(string), progressCB func(string)) *v2.TaskRunResult {
		if task == nil {
			return &v2.TaskRunResult{Status: v2.TaskFailed, Error: "nil task"}
		}
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if progressCB != nil {
			progressCB(fmt.Sprintf(codingExecText("Review local child results %d/%d: %s", "审阅本机子任务结果 %d/%d：%s", "審閱本機子任務結果 %d/%d：%s"), task.Index, total, task.Title))
		}
		continuation := continuations[task.Index]
		v1Task := &TaskItem{Index: task.Index, Title: task.Title, Description: task.Description, Kind: task.Kind, Files: append([]string(nil), task.Files...), DependsOn: append([]int(nil), task.DependsOn...)}
		// A child-result review starts a fresh parent writer Attempt. Carry the
		// same task-scoped declaration and final workspace gate as an ordinary
		// production turn; continuation identity alone must never reopen the
		// historical nil-options/unknown-write-set path.
		options := defaultGUICodingRuntimeOptions(v1Task, projectPath)
		options.ExistingTaskID = continuation.Task.TaskID
		options.ParentContinuationAttemptID = continuation.ParentAttemptID
		result := runTaskWithSubAgentRuntimeOptions(h, cfg, h.client, v1Task, projectPath, config.RequirementsCtx, config.DesignCtx, []string{codingRuntimeChildReviewContext(continuation)}, loopCtx, tokenCB, progressCB, options)
		if result == nil {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskFailed, Error: "child-result review returned nil"}
		}
		return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: mapLocalCodingSubAgentStatusForRetry(result.Status), Summary: result.Summary, FilesCreated: result.FilesCreated, FilesModified: result.FilesModified, FileChanges: codingSubAgentTaskFileChanges(result.DiffStat, result.FilesCreated), CommandsRun: codingSubAgentVerificationEvidence(result.CommandsRun, result.lastEditSeq), Error: result.Error, RuntimeTaskID: result.RuntimeTaskID, RuntimeHandoff: result.RuntimeHandoff, Children: cloneChildTaskViews(result.Children)}
	}
	config := v2.TaskRunnerConfig{ProjectPath: projectPath, RequirementsCtx: cp.RequirementsCtx, DesignCtx: cp.DesignCtx, MaxRetries: 0, TDDMode: false}
	results := v2.NewTaskRunner(config, subAgentFn).RunAll(runCtx, tasksForSubsetRerun(targets), onToken, onProgress)
	return h.finalizeChildReviewResults(userID, state, cp, results, false, onProgress, onToken, runCtx.Err() != nil || loopCtx.IsCancelled())
}

func (h *IMMessageHandler) runCodingExecChildReviewTargetsRemote(userID string, state *v2.WorkflowState, cp codingExecCheckpoint, targets []*v2.TaskItem, continuations map[int]*codingruntime.ParentContinuation, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	sessionID, workDir := cp.RemoteSessionID, cp.RemoteWorkDir
	if sid, wd, errMsg := h.ensureCodingWorkflowRemoteSSHSession(userID, state); errMsg == "" {
		sessionID, workDir = sid, wd
	} else if sessionID == "" {
		return &IMAgentResponse{Text: codingExecText("Unable to connect SSH for child-result review: ", "无法连接 SSH 以审阅子任务结果：", "無法連線 SSH 以審閱子任務結果：") + errMsg, Error: errMsg}
	}
	loopCtx := parentLoop
	if loopCtx == nil {
		loopCtx = NewLoopContext("workflow-remote-child-review", h.getMaclawAgentMaxIterations(), h.client)
		loopCtx.DeliveryTarget = cp.reviewDeliveryTarget
		defer func() { loopCtx.Cancel(); loopCtx.Done() }()
	}
	ensureLoopCtxUserID(loopCtx, userID)
	if state != nil {
		loopCtx.WorkflowID = state.ID
	}
	runCtx, cancelRun := loopCtx.Context()
	defer cancelRun()
	cfg, total := h.codingLLMConfigForSession(userID), len(targets)
	subAgentFn := func(ctx context.Context, task *v2.TaskItem, config v2.TaskRunnerConfig, tokenCB func(string), progressCB func(string)) *v2.TaskRunResult {
		if task == nil {
			return &v2.TaskRunResult{Status: v2.TaskFailed, Error: "nil task"}
		}
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if progressCB != nil {
			progressCB(fmt.Sprintf(codingExecText("Review remote child results %d/%d: %s", "审阅远程子任务结果 %d/%d：%s", "審閱遠端子任務結果 %d/%d：%s"), task.Index, total, task.Title))
		}
		continuation := continuations[task.Index]
		desc, taskContext := buildCodingRemoteTaskPrompt(task, config.RequirementsCtx, config.DesignCtx)
		taskContext = strings.TrimSpace(taskContext + "\n\n" + codingRuntimeChildReviewContext(continuation))
		agent := NewRemoteCodingSubAgent(h, cfg, h.client, sessionID, workDir, workDir, loopCtx)
		agent.runtimeExistingTaskID = continuation.Task.TaskID
		agent.runtimeParentContinuationAttemptID = continuation.ParentAttemptID
		agent.SetCallbacks(wrapCodingAgentReasoningToken(tokenCB), progressCB)
		agent.SetSourcePreviewEnabled(true)
		if h.app != nil {
			agent.SetKnowledgeStores(h.app.ensureCodingKnowledgeStore(), getAutoRecallStoreForApp(h.app, false))
			agent.SetMemoryStore(h.currentMemoryStore())
		}
		result := agent.ExecuteTask(desc, taskContext)
		if result == nil {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskFailed, Error: "remote child-result review returned nil"}
		}
		return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: mapRemoteCodingSubAgentStatus(result.Status), Summary: result.Summary, FilesCreated: result.FilesCreated, FilesModified: result.FilesModified, FileChanges: codingSubAgentTaskFileChanges(result.DiffStat, result.FilesCreated), CommandsRun: codingSubAgentVerificationEvidence(result.CommandsRun, result.lastEditSeq), Error: result.Error, RuntimeTaskID: result.RuntimeTaskID, RuntimeHandoff: result.RuntimeHandoff, Children: cloneChildTaskViews(result.Children)}
	}
	config := v2.TaskRunnerConfig{ProjectPath: cp.ProjectPath, RequirementsCtx: cp.RequirementsCtx, DesignCtx: cp.DesignCtx, MaxRetries: 0, TDDMode: false}
	results := v2.NewTaskRunner(config, subAgentFn).RunAll(runCtx, tasksForSubsetRerun(targets), onToken, onProgress)
	cp.RemoteSessionID, cp.RemoteWorkDir = sessionID, workDir
	return h.finalizeChildReviewResults(userID, state, cp, results, true, onProgress, onToken, runCtx.Err() != nil || loopCtx.IsCancelled())
}

func (h *IMMessageHandler) finalizeChildReviewResults(userID string, state *v2.WorkflowState, cp codingExecCheckpoint, updates []v2.TaskRunResult, isRemote bool, onProgress func(string), onToken func(string), cancelled bool) *IMAgentResponse {
	merged := mergeTaskRunResultsByIndex(cp.Results, updates)
	for i := range merged {
		if merged[i].RuntimeHandoff && merged[i].Status != v2.TaskSkipped {
			merged[i].RuntimeHandoff = false
		}
	}
	report := formatTaskRunResultsReportEx(merged, cancelled)
	emitCodingAgentFinishToken(onToken, report, merged, cancelled)
	cp.Results, cp.Cancelled, cp.IsRemote = merged, cancelled, isRemote
	return h.finalizeCodingImplementation(userID, state, cp.Tasks, merged, report, cancelled, isRemote, cp, onProgress)
}

func (h *IMMessageHandler) runCodingExecTargetsLocal(userID string, state *v2.WorkflowState, cp codingExecCheckpoint, targets []*v2.TaskItem, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	projectPath := cp.ProjectPath
	if state != nil && state.ProjectPath != "" {
		projectPath = state.ProjectPath
	}
	loopCtx := parentLoop
	if loopCtx == nil {
		loopCtx = NewLoopContext("workflow-local-coding-retry", h.getMaclawAgentMaxIterations(), h.client)
		defer func() { loopCtx.Cancel(); loopCtx.Done() }()
	}
	ensureLoopCtxUserID(loopCtx, userID)
	if state != nil {
		loopCtx.WorkflowID = state.ID
	}
	runCtx, cancelRun := loopCtx.Context()
	defer cancelRun()

	cfg := h.codingLLMConfigForSession(userID)
	httpClient := h.client
	total := len(targets)
	subAgentFn := func(ctx context.Context, task *v2.TaskItem, config v2.TaskRunnerConfig, tokenCB func(string), progressCB func(string)) *v2.TaskRunResult {
		if task == nil {
			return &v2.TaskRunResult{Status: v2.TaskFailed, Error: "nil task"}
		}
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if progressCB != nil {
			progressCB(fmt.Sprintf(codingExecText("Local retry %d/%d: %s", "本机重试 %d/%d：%s", "本機重試 %d/%d：%s"), task.Index, total, task.Title))
		}
		v1Task := &TaskItem{Index: task.Index, Title: task.Title, Description: task.Description, Kind: task.Kind, Files: task.Files, DependsOn: task.DependsOn}
		fn := RunTaskWithSubAgent
		if runTaskWithSubAgent != nil {
			fn = runTaskWithSubAgent
		}
		v1Result := fn(h, cfg, httpClient, v1Task, config.ProjectPath, config.RequirementsCtx, config.DesignCtx, nil, loopCtx, tokenCB, progressCB)
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if v1Result == nil {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskFailed, Error: "SubAgent returned nil"}
		}
		status := mapLocalCodingSubAgentStatusForRetry(v1Result.Status)
		return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: status, Summary: v1Result.Summary, FilesCreated: v1Result.FilesCreated, FilesModified: v1Result.FilesModified, CommandsRun: codingSubAgentVerificationEvidence(v1Result.CommandsRun, v1Result.lastEditSeq), Error: v1Result.Error, RuntimeTaskID: v1Result.RuntimeTaskID, RuntimeHandoff: v1Result.RuntimeHandoff, Children: cloneChildTaskViews(v1Result.Children)}
	}
	config := v2.TaskRunnerConfig{ProjectPath: projectPath, RequirementsCtx: cp.RequirementsCtx, DesignCtx: cp.DesignCtx, MaxRetries: 1, TDDMode: true}
	runner := v2.NewTaskRunner(config, subAgentFn)
	retryResults := runner.RunAll(runCtx, targets, onToken, onProgress)
	merged := mergeTaskRunResultsByIndex(cp.Results, retryResults)
	cancelled := runCtx.Err() != nil || loopCtx.IsCancelled()
	report := formatTaskRunResultsReportEx(merged, cancelled)
	emitCodingAgentFinishToken(onToken, report, merged, cancelled)
	cp.Results = merged
	cp.Cancelled = cancelled
	return h.finalizeCodingImplementation(userID, state, cp.Tasks, merged, report, cancelled, false, cp, onProgress)
}

func (h *IMMessageHandler) runCodingExecTargetsRemote(userID string, state *v2.WorkflowState, cp codingExecCheckpoint, targets []*v2.TaskItem, onProgress func(string), onToken func(string), parentLoop *LoopContext) *IMAgentResponse {
	// Refresh SSH session if needed.
	sessionID := cp.RemoteSessionID
	workDir := cp.RemoteWorkDir
	host, user, port := cp.RemoteHost, cp.RemoteUser, cp.RemotePort
	if state != nil {
		if h2, u2, w2, p2, ok := codingWorkflowRemoteEnvFromState(state); ok {
			host, user, workDir, port = h2, u2, w2, p2
		}
	}
	if port <= 0 {
		port = 22
	}
	if onProgress != nil {
		onProgress(fmt.Sprintf(codingExecText(
			"① Checking remote connection %s@%s:%d before retry…",
			"① 重试前检查远程连接 %s@%s:%d …",
			"① 重試前檢查遠端連線 %s@%s:%d …",
		), user, host, port))
	}
	if sid, wd, errMsg := h.ensureCodingWorkflowRemoteSSHSession(userID, state); errMsg == "" {
		sessionID, workDir = sid, wd
	} else if sessionID == "" {
		return &IMAgentResponse{Text: codingExecText(
			"Remote retry failed: cannot connect SSH — ",
			"远程重试失败：无法连接 SSH — ",
			"遠端重試失敗：無法連線 SSH — ",
		) + errMsg, Error: errMsg}
	}

	loopCtx := parentLoop
	if loopCtx == nil {
		loopCtx = NewLoopContext("workflow-remote-coding-retry", h.getMaclawAgentMaxIterations(), h.client)
		defer func() { loopCtx.Cancel(); loopCtx.Done() }()
	}
	ensureLoopCtxUserID(loopCtx, userID)
	if state != nil {
		loopCtx.WorkflowID = state.ID
	}
	runCtx, cancelRun := loopCtx.Context()
	defer cancelRun()

	cfg := h.codingLLMConfigForSession(userID)
	httpClient := h.client
	total := len(targets)
	subAgentFn := func(ctx context.Context, task *v2.TaskItem, config v2.TaskRunnerConfig, tokenCB func(string), progressCB func(string)) *v2.TaskRunResult {
		if task == nil {
			return &v2.TaskRunResult{Status: v2.TaskFailed, Error: "nil task"}
		}
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if progressCB != nil {
			progressCB(fmt.Sprintf(codingExecText("Remote retry %d/%d: %s", "远程重试 %d/%d：%s", "遠端重試 %d/%d：%s"), task.Index, total, task.Title))
		}
		desc, taskContext := buildCodingRemoteTaskPrompt(task, config.RequirementsCtx, config.DesignCtx)
		agent := NewRemoteCodingSubAgent(h, cfg, httpClient, sessionID, workDir, workDir, loopCtx)
		agent.SetCallbacks(wrapCodingAgentReasoningToken(tokenCB), progressCB)
		agent.SetSourcePreviewEnabled(true)
		if h.app != nil {
			codingKB := h.app.ensureCodingKnowledgeStore()
			generalKB := getAutoRecallStoreForApp(h.app, false)
			agent.SetKnowledgeStores(codingKB, generalKB)
			agent.SetMemoryStore(h.currentMemoryStore())
		}
		result := agent.ExecuteTask(desc, taskContext)
		if ctx.Err() != nil || loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if result == nil {
			return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: v2.TaskFailed, Error: "RemoteCodingSubAgent returned nil"}
		}
		status := mapRemoteCodingSubAgentStatus(result.Status)
		return &v2.TaskRunResult{TaskIndex: task.Index, Title: task.Title, Status: status, Summary: result.Summary, FilesCreated: result.FilesCreated, FilesModified: result.FilesModified, FileChanges: codingSubAgentTaskFileChanges(result.DiffStat, result.FilesCreated), CommandsRun: codingSubAgentVerificationEvidence(result.CommandsRun, result.lastEditSeq), Error: result.Error, RuntimeTaskID: result.RuntimeTaskID, RuntimeHandoff: result.RuntimeHandoff, Children: cloneChildTaskViews(result.Children)}
	}
	config := v2.TaskRunnerConfig{ProjectPath: cp.ProjectPath, RequirementsCtx: cp.RequirementsCtx, DesignCtx: cp.DesignCtx, MaxRetries: 1, TDDMode: true}
	runner := v2.NewTaskRunner(config, subAgentFn)
	retryResults := runner.RunAll(runCtx, targets, onToken, onProgress)
	merged := mergeTaskRunResultsByIndex(cp.Results, retryResults)
	cancelled := runCtx.Err() != nil || loopCtx.IsCancelled()
	report := formatTaskRunResultsReportEx(merged, cancelled)
	emitCodingAgentFinishToken(onToken, report, merged, cancelled)
	cp.Results = merged
	cp.RemoteSessionID = sessionID
	cp.RemoteWorkDir = workDir
	cp.RemoteHost = host
	cp.RemoteUser = user
	cp.RemotePort = port
	cp.Cancelled = cancelled
	cp.IsRemote = true
	return h.finalizeCodingImplementation(userID, state, cp.Tasks, merged, report, cancelled, true, cp, onProgress)
}

// buildCodingRemoteTaskPrompt builds the remote SubAgent task description and
// requirements/design context (shared by first-run and checkpoint retry paths).
func buildCodingRemoteTaskPrompt(task *v2.TaskItem, reqCtx, designCtx string) (desc, taskContext string) {
	if task != nil {
		desc = strings.TrimSpace(task.Title)
		if d := strings.TrimSpace(task.Description); d != "" {
			if desc != "" {
				desc = desc + "\n\n" + d
			} else {
				desc = d
			}
		}
		if len(task.Files) > 0 {
			desc += "\n\n相关文件: " + strings.Join(task.Files, ", ")
		}
	}
	var parts []string
	if strings.TrimSpace(reqCtx) != "" {
		parts = append(parts, "需求摘要:\n"+reqCtx)
	}
	if strings.TrimSpace(designCtx) != "" {
		parts = append(parts, "设计摘要:\n"+designCtx)
	}
	return desc, strings.Join(parts, "\n\n")
}

// autoRetryFailedCodingTasks is retained for callers that have independently
// proven idempotence. Coding execution does not enable it because a failed
// task may already have edited files or triggered external side effects.
func autoRetryFailedCodingTasks(
	runCtx context.Context,
	loopCtx *LoopContext,
	config v2.TaskRunnerConfig,
	subAgentFn v2.SubAgentFunc,
	tasks []*v2.TaskItem,
	allResults []v2.TaskRunResult,
	onToken func(string),
	onProgress func(string),
	envLabel string,
) []v2.TaskRunResult {
	if !config.AllowAutomaticRetries {
		return allResults
	}
	cancelled := runCtx != nil && runCtx.Err() != nil
	if !cancelled && loopCtx != nil && loopCtx.IsCancelled() {
		cancelled = true
	}
	if cancelled {
		if onProgress != nil {
			// envLabel is "local" or "remote" (stable key).
			switch envLabel {
			case "remote":
				onProgress(codingExecText(
					"⏹ Remote coding cancelled — skip automatic failed retry",
					"⏹ 远程编码已取消，跳过自动失败重试",
					"⏹ 遠端編碼已取消，跳過自動失敗重試",
				))
			default:
				onProgress(codingExecText(
					"⏹ Local coding cancelled — skip automatic failed retry",
					"⏹ 本机编码已取消，跳过自动失败重试",
					"⏹ 本機編碼已取消，跳過自動失敗重試",
				))
			}
		}
		return allResults
	}
	failedTasks := tasksForSubsetRerun(failedTaskItemsFromResults(tasks, allResults))
	if len(failedTasks) == 0 {
		return allResults
	}
	if onProgress != nil {
		onProgress(fmt.Sprintf(codingExecText(
			"↻ Found %d failed tasks — retrying failures only…",
			"↻ 发现 %d 个失败任务，正在仅重试失败项…",
			"↻ 發現 %d 個失敗任務，正在僅重試失敗項…",
		), len(failedTasks)))
	}
	retryConfig := config
	retryConfig.MaxRetries = 1
	retryRunner := v2.NewTaskRunner(retryConfig, subAgentFn)
	retryResults := retryRunner.RunAll(runCtx, failedTasks, onToken, func(progress string) {
		if onProgress != nil {
			onProgress("↻ " + progress)
		}
	})
	merged := mergeTaskRunResultsByIndex(allResults, retryResults)
	if onProgress != nil {
		onProgress(fmt.Sprintf(codingExecText(
			"↻ Failed-task retry finished (%d items)",
			"↻ 失败项重试结束（%d 项）",
			"↻ 失敗項重試結束（%d 項）",
		), len(failedTasks)))
	}
	return merged
}

// mapRemoteCodingSubAgentStatus normalizes RemoteCodingSubAgent status strings.
func mapRemoteCodingSubAgentStatus(status string) v2.TaskRunStatus {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "passed", "success", "ok", "completed", "done":
		return v2.TaskPassed
	case "skipped", "cancelled", "canceled", "interrupted", "waiting_child":
		return v2.TaskSkipped
	default:
		return v2.TaskFailed
	}
}

// mapLocalCodingSubAgentStatusForRetry keeps durable parent handoffs out of
// the retry failure bucket. waiting_child has no completed parent decision
// yet; a fresh Runtime attempt must explicitly consume the child results.
func mapLocalCodingSubAgentStatusForRetry(status TaskExecStatus) v2.TaskRunStatus {
	switch status {
	case TaskExecPassed:
		return v2.TaskPassed
	case TaskExecSkipped, TaskExecWaitingApproval, TaskExecWaitingChild, TaskExecInterrupted:
		return v2.TaskSkipped
	case TaskExecBlocked:
		return v2.TaskBlocked
	default:
		return v2.TaskFailed
	}
}

// codingWorkbenchStepOutcome resolves a coding SubAgent result into the v2 run
// status, the sticky plan-step status, the step summary, and the user-visible
// error. An iteration-budget handoff stays open. A transient provider outage
// that outlived the loop's retry budget is not a failure of the step's own work:
// it becomes a resumable skip (继续 reruns every non-passed step) instead of a
// terminal failure that stops the sequence and skips the rest of the plan.
func codingWorkbenchStepOutcome(v1Result *CodingSubAgentResult) (v2.TaskRunStatus, string, string, string) {
	status := mapLocalCodingSubAgentStatusForRetry(v1Result.Status)
	stepStatus := codingStepFailed
	switch status {
	case v2.TaskPassed:
		stepStatus = codingStepPassed
	case v2.TaskSkipped:
		stepStatus = codingStepSkipped
	case v2.TaskBlocked:
		stepStatus = codingStepBlocked
	}
	stepSummary := v1Result.Summary
	resultErr := v1Result.Error
	cancelled := codingResultCancelled(v1Result) ||
		(v1Result.Status == TaskExecInterrupted && !codingResultInterruptedNeedsRecovery(v1Result))
	if cancelled || v1Result.Status == TaskExecInterrupted {
		// A stop is not an ordinary skipped row (which counts as closed work)
		// and not a failure. Keep the checklist row interrupted so resume can
		// pick it up, and let the turn outcome record "cancelled". A crash or
		// stale-attempt interrupt also stays open, but its recovery record is
		// not a user stop.
		status = v2.TaskSkipped
		stepStatus = codingStepInterrupted
		switch {
		case cancelled:
			// The checklist note matches the remote path and interruptOpen:
			// the row is a stop, not the adapter's English stock sentence.
			stepSummary = "cancelled"
			if strings.TrimSpace(resultErr) == "" {
				resultErr = "cancelled"
			}
		case codingAgentSummaryIsRecoveryFallback(stepSummary):
			stepSummary = codingInterruptedRecoveryText()
		}
	}
	if status == v2.TaskFailed && (codingLoopIterationExhausted(v1Result.Error) || codingLoopMutationStalled(v1Result.Error) || codingLoopExplorationStalled(v1Result.Error)) {
		// The step is still open and resumable, not currently running and not
		// a hard failure. Record it paused so the header badge, task list, and
		// step checklist do not claim the task is still in progress.
		stepStatus = codingStepPaused
		stepSummary = stickyCodingCarrySummary(v1Result.Summary, v1Result.Error)
	}
	if status == v2.TaskFailed && isSubAgentTransientProviderError(v1Result.Error) {
		status = v2.TaskSkipped
		stepStatus = codingStepSkipped
		resultErr = codingExecText(
			"The model service was temporarily unreachable and the retry budget was spent. Send 继续 to resume this step.",
			"模型服务暂时不可达，重试后仍失败，本步骤已暂停。发送「继续」可从本步骤恢复执行。",
			"模型服務暫時不可達，重試後仍失敗，本步驟已暫停。傳送「繼續」可從本步驟恢復執行。",
		)
		stepSummary = resultErr
	}
	// Scope approval is a pause, not a skip and not a child-review handoff.
	// The runner has no waiting value, so the run stays skipped and 继续 can
	// start a fresh attempt after the decision. The checklist row must not
	// be an ordinary skip: that is what the completion gate treats as done.
	if v1Result.Status == TaskExecWaitingApproval && !v1Result.RuntimeHandoff && !mcpSkipIsReviewHandoff(resultErr) {
		status = v2.TaskSkipped
		stepStatus = mcpStatusNeedsConfirmation
		if strings.TrimSpace(resultErr) == "" {
			resultErr = "scope_approval_required"
		}
		stepSummary = mcpApprovalWaitErrorText
	}
	// A child-review handoff is not a failed step and not an ordinary skip.
	// The review command resumes it. retry_steps must not start the parent again.
	if v1Result.RuntimeHandoff || v1Result.Status == TaskExecWaitingChild || mcpSkipIsReviewHandoff(resultErr) {
		status = v2.TaskSkipped
		stepStatus = mcpStepWaiting
		reason, _ := mcpHandoffReason(resultErr, true)
		resultErr = reason
		stepSummary = mcpReviewHandoffErrorText
	}
	if status == v2.TaskFailed && stepStatus == codingStepFailed {
		stepSummary = codingFailedStepSummary(stepSummary, resultErr)
	}
	return status, stepStatus, stepSummary, resultErr
}

// codingRunnerSkipNeedsStickyMirror reports a skip or block the task runner
// recorded without a subagent result. A review handoff is already
// waiting_review on the checklist. Copying the runner's skipped status over
// that row hides the child and makes 继续 treat the review as ordinary
// unfinished work.
// codingResultInterruptedNeedsRecovery reports a TaskExecInterrupted result
// that records a crash/stale-attempt interrupt rather than a user stop. The
// runtime adapter reports those with the attempt error or the fixed
// "read-only recovery probe required" note; a cancel carries its canonical
// token and is already recognized by codingResultCancelled.
func codingResultInterruptedNeedsRecovery(result *CodingSubAgentResult) bool {
	if result == nil || result.Status != TaskExecInterrupted || codingResultCancelled(result) {
		return false
	}
	if strings.TrimSpace(result.Error) != "" {
		return true
	}
	summary := strings.ToLower(strings.TrimSpace(result.Summary))
	return codingAgentSummaryIsRecoveryFallback(result.Summary) ||
		strings.Contains(summary, "recovery probe") ||
		strings.Contains(summary, "read-only recovery")
}

func codingRunnerSkipNeedsStickyMirror(rr v2.TaskRunResult) bool {
	if rr.Status != v2.TaskSkipped && rr.Status != v2.TaskBlocked {
		return false
	}
	if rr.RuntimeHandoff || mcpSkipIsReviewHandoff(rr.Error) {
		return false
	}
	return true
}

// codingRunnerSkipStickyStatus is the checklist status for a runner skip.
// A cancellation is not an ordinary skip: that status counts as closed and
// lets the task look completed.
func codingRunnerSkipStickyStatus(errText string) string {
	if isCodingExecCancelError(errText) {
		return codingStepInterrupted
	}
	// TaskRunner stores a scope-approval pause as a skip because it has no
	// waiting status. Mirroring that skip onto the checklist makes the
	// completion gate treat the row as finished. Keep the confirmation row
	// so approval can resume the same step.
	if mcpSkipIsApprovalWait(errText) {
		return mcpStatusNeedsConfirmation
	}
	return codingStepSkipped
}

// codingRunnerBlockStickyStatus is the checklist status for a runner block:
// the step never started, so it is open work — not a finished skip.
func codingRunnerBlockStickyStatus() string {
	return codingStepBlocked
}

// failedTaskItemsFromResults returns original task items whose matching result failed.
func failedTaskItemsFromResults(tasks []*v2.TaskItem, results []v2.TaskRunResult) []*v2.TaskItem {
	if len(tasks) == 0 || len(results) == 0 {
		return nil
	}
	byIndex := make(map[int]v2.TaskRunStatus, len(results))
	for _, r := range results {
		byIndex[r.TaskIndex] = r.Status
	}
	var failed []*v2.TaskItem
	for _, t := range tasks {
		if t == nil {
			continue
		}
		if byIndex[t.Index] == v2.TaskFailed {
			failed = append(failed, t)
		}
	}
	return failed
}

// mergeTaskRunResultsByIndex replaces results with the same TaskIndex from updates.
func mergeTaskRunResultsByIndex(base, updates []v2.TaskRunResult) []v2.TaskRunResult {
	if len(updates) == 0 {
		return base
	}
	out := append([]v2.TaskRunResult(nil), base...)
	for _, u := range updates {
		replaced := false
		for i := range out {
			if out[i].TaskIndex == u.TaskIndex {
				out[i] = u
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, u)
		}
	}
	return out
}

// formatTaskRunResultsReport builds a summary report from task run results.
func formatTaskRunResultsReport(results []v2.TaskRunResult) string {
	return formatTaskRunResultsReportEx(results, false)
}

// formatTaskRunResultsReportEx writes the user-visible coding finish in engineer
// prose. Scorecard headings such as "## Execution report" stay out of the chat.
func formatTaskRunResultsReportEx(results []v2.TaskRunResult, cancelled bool) string {
	return formatCodingAgentUserFinish(results, cancelled)
}

// codingExecRemoteTaskProgress localizes remote first-run task progress banners.
func codingExecRemoteTaskProgress(kind string, ord, total int, title, detail string) string {
	switch kind {
	case "start":
		if strings.TrimSpace(title) != "" {
			return fmt.Sprintf(codingExecText(
				"③ Remote task %d/%d: %s",
				"③ 远程任务 %d/%d：%s",
				"③ 遠端任務 %d/%d：%s",
			), ord, total, title)
		}
		return fmt.Sprintf(codingExecText(
			"③ Remote task %d/%d",
			"③ 远程任务 %d/%d",
			"③ 遠端任務 %d/%d",
		), ord, total)
	case "cancel":
		return fmt.Sprintf(codingExecText(
			"⏹ Remote task %d/%d cancelled: %s",
			"⏹ 远程任务 %d/%d 已取消：%s",
			"⏹ 遠端任務 %d/%d 已取消：%s",
		), ord, total, title)
	case "pass":
		return fmt.Sprintf(codingExecText(
			"✓ Remote task %d/%d done: %s",
			"✓ 远程任务 %d/%d 完成：%s",
			"✓ 遠端任務 %d/%d 完成：%s",
		), ord, total, title)
	case "skip":
		return fmt.Sprintf(codingExecText(
			"⊘ Remote task %d/%d skipped: %s",
			"⊘ 远程任务 %d/%d 已跳过：%s",
			"⊘ 遠端任務 %d/%d 已跳過：%s",
		), ord, total, title)
	case "fail_nil":
		return fmt.Sprintf(codingExecText(
			"❌ Remote task %d/%d failed: SubAgent returned nothing",
			"❌ 远程任务 %d/%d 失败：SubAgent 无返回",
			"❌ 遠端任務 %d/%d 失敗：SubAgent 無返回",
		), ord, total)
	case "fail":
		return fmt.Sprintf(codingExecText(
			"❌ Remote task %d/%d failed: %s — %s",
			"❌ 远程任务 %d/%d 失败：%s — %s",
			"❌ 遠端任務 %d/%d 失敗：%s — %s",
		), ord, total, title, detail)
	default:
		return title
	}
}

func getPhaseOutput(state *v2.WorkflowState, phaseID string) string {
	if state == nil {
		return ""
	}
	for _, p := range state.Phases {
		if p.ID == phaseID {
			return p.Output
		}
	}
	return ""
}

func listPhaseIDs(state *v2.WorkflowState) []string {
	if state == nil {
		return nil
	}
	ids := make([]string, len(state.Phases))
	for i, p := range state.Phases {
		ids[i] = fmt.Sprintf("%s(status=%s,output_len=%d)", p.ID, p.Status, len(p.Output))
	}
	return ids
}

func truncateRunesV2(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func formatTaskListBrief(tasks []*v2.TaskItem) string {
	return formatTaskListBriefWithCurrent(tasks, 0)
}

// formatTaskListBriefWithCurrent renders a titles-only plan outline.
// When currentIdx > 0, that step is marked as the active plan step.
// Tasks with Index<=0 are renumbered by stable 1-based position among non-nil tasks.
func formatTaskListBriefWithCurrent(tasks []*v2.TaskItem, currentIdx int) string {
	var sb strings.Builder
	pos := 0
	for _, t := range tasks {
		if t == nil {
			continue
		}
		pos++
		idx := t.Index
		if idx <= 0 {
			idx = pos
		}
		title := strings.TrimSpace(t.Title)
		if title == "" {
			title = "(untitled)"
		}
		if currentIdx > 0 && idx == currentIdx {
			sb.WriteString(fmt.Sprintf("- T%d: %s  ← current (do only this)\n", idx, title))
		} else {
			sb.WriteString(fmt.Sprintf("- T%d: %s\n", idx, title))
		}
	}
	return sb.String()
}

// codingUnplannedReqCtx is the contract for a turn that is not inside a
// multi-step plan. The stored restatement is the host's decision for this
// turn. It replaces the generic continue line, which tells the executor to
// keep changing the previous task.
func codingUnplannedReqCtx(turnCount int, restatement string) string {
	if s := codingExecutionUnderstanding(restatement); s != "" {
		return s
	}
	if turnCount > 0 {
		return fmt.Sprintf("Continue full coding workbench session (turn %d). Prefer incremental changes on prior work.", turnCount+1)
	}
	return ""
}

// prependCodingRequestUnderstanding puts the host restatement in front of an
// unplanned prompt. The restatement is the contract already shown to the user.
func prependCodingRequestUnderstanding(text, restatement string) string {
	restatement = codingExecutionUnderstanding(codingStripOneRecoveryMarker(restatement))
	if restatement == "" || restatement == strings.TrimSpace(text) {
		return text
	}
	return codingCurrentRequestUnderstandingPrefix + restatement + "\n\n" + strings.TrimSpace(text)
}

// localCodingPlanStepReqCtx appends the plan-step context for a local plan
// step to the turn context. It mirrors the remote plan-step prompt shape
// ([Plan step Tn/N] header + step description + titles-only outline) so the
// local SubAgent finalize gates recover the same title/description (via
// extractPlanStepFocusFromTaskText) and can defer build/test verification to
// the later step that owns it. The description must stay between the header
// and the instruction line — that is exactly what the extractor parses.
func localCodingPlanStepReqCtx(reqCtx string, tasks []*v2.TaskItem, step *v2.TaskItem, stepTotal int) string {
	if step == nil {
		return reqCtx
	}
	// formatTaskListBriefWithCurrent renumbers Index<=0 tasks by position; the
	// header/instruction must use the same effective index or the outline
	// current-marker and the [Plan step Tn/N] header disagree.
	idx := step.Index
	if idx <= 0 {
		pos := 0
		for _, task := range tasks {
			if task == nil {
				continue
			}
			pos++
			if task == step {
				idx = pos
				break
			}
		}
	}
	if idx <= 0 {
		idx = 1
	}
	title := strings.TrimSpace(step.Title)
	var stepCtx strings.Builder
	stepCtx.WriteString(fmt.Sprintf("[Plan step T%d/%d] %s\n\n", idx, stepTotal, title))
	if d := strings.TrimSpace(step.Description); d != "" && d != title {
		stepCtx.WriteString(d)
		stepCtx.WriteString("\n\n")
	}
	stepCtx.WriteString(fmt.Sprintf(
		"You are executing plan step T%d/%d: %s\nFocus on this step only; do not skip ahead.",
		idx, stepTotal, title,
	))
	if outline := strings.TrimSpace(formatTaskListBriefWithCurrent(tasks, idx)); outline != "" {
		stepCtx.WriteString("\n\nPlan outline (titles only; later steps are separate tasks — do not execute them now):\n")
		stepCtx.WriteString(outline)
	}
	return strings.TrimSpace(reqCtx + "\n\n" + stepCtx.String())
}

// formatRemotePlanStepCarrySummary builds a short prior-step note for the next
// remote plan step. Full agent summaries often claim "全部完成"; that must not
// license later steps to no-op.
func formatRemotePlanStepCarrySummary(stepIndex int, title, status, sum string) string {
	title = strings.TrimSpace(title)
	status = strings.TrimSpace(status)
	if status == "" {
		status = "unknown"
	}
	body := strings.TrimSpace(sum)
	if body != "" {
		if agent.HandoffMemoCoding() {
			body = agent.PackRemotePlannedFromSummary(body)
		} else {
			body = truncateRunesV2(body, 400)
		}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf(
		"Prior plan step T%d (%s) status=%s. Context only — still execute the CURRENT step fully; ignore any claim that the whole project is already done.",
		stepIndex, title, status,
	))
	if body != "" {
		b.WriteString("\n")
		b.WriteString(body)
	}
	return b.String()
}

// setRemotePlanLastSummary records prior-step context for the next remote step.
// When planned, uses a sanitized carry note so "全部完成" claims do not leak.
func setRemotePlanLastSummary(sessionMem *stickyCodingWorkbenchMemory, planned bool, stepIndex int, title, status, sum string) {
	if sessionMem == nil {
		return
	}
	sum = strings.TrimSpace(sum)
	if sum == "" {
		return
	}
	if planned {
		sessionMem.LastSummary = formatRemotePlanStepCarrySummary(stepIndex, title, status, sum)
		return
	}
	// Same cap as the prompt reader. A shorter cut drops the measurements the
	// next step is supposed to transcribe. Hard cut: a recovery marker here
	// sends the model back to the benchmark.
	sessionMem.LastSummary = truncateRunesV2(sum, codingSubAgentModelSummaryMaxRunes)
}

// applyRemoteCodingTurnFileAudit keeps every remote step's writes on the
// turn result. Sticky memory is what the next "继续" uses to decide it is
// still an implementation session; recording only the last step drops that
// evidence when a later step only runs or reviews.
func applyRemoteCodingTurnFileAudit(result *RemoteCodingSubAgentResult, modified, created []string) {
	if result == nil {
		return
	}
	result.FilesModified = uniqueSortedSubAgentStrings(modified)
	result.FilesCreated = uniqueSortedSubAgentStrings(created)
}

// --- Helper: emit frontend event ---

func emitWorkflowV2Event(a *App, eventName string, data interface{}) {
	if a == nil || a.ctx == nil {
		log.Printf("[workflow-v2-event] %s (no ctx): %v", eventName, data)
		return
	}
	a.emitEvent(eventName, data)
}

// workflowEventProjectPath resolves the project_path for frontend event routing.
// state.ProjectPath may have been truncated by TruncateToValidPathChars (strips
// non-ASCII for SubAgent), making it differ from the frontend tab's projectPath.
// This recovers the original tab path from state.UserID ("desktop-user:<path>").
func workflowEventProjectPath(state *v2.WorkflowState) string {
	if state == nil {
		return ""
	}
	if tabPath := projectPathFromSessionOwnerID(state.UserID); tabPath != "" {
		return tabPath
	}
	return state.ProjectPath
}

// goalContinuationCodingHostError is the coding-task failure a goal
// continuation must carry on IMAgentResponse.Error. The goal scheduler
// closes the goal from that field. A failure that exists only in the
// visible report is later recorded as a missed plan or step.
func goalContinuationCodingHostError(userText string, cancelled bool, results []v2.TaskRunResult) string {
	if cancelled || !isGoalSystemContinuation(userText) {
		return ""
	}
	for _, result := range results {
		if result.Status != v2.TaskFailed {
			continue
		}
		// The iteration budget ends this turn. The continuation engine
		// schedules the same step again. Closing the goal here is what
		// made a long execute step stop after one budget.
		if codingLoopIterationExhausted(result.Error) {
			continue
		}
		if text := strings.TrimSpace(result.Error); text != "" {
			return text
		}
		if text := strings.TrimSpace(result.Summary); text != "" {
			return text
		}
		return "编码步骤未能启动"
	}
	return ""
}

// goalContinuationFailedStart marks a host refusal that never produced a
// task result. Only an actual goal continuation is closed this way.
func goalContinuationFailedStart(userText string, resp *IMAgentResponse) *IMAgentResponse {
	if resp == nil || strings.TrimSpace(resp.Error) != "" || !isGoalSystemContinuation(userText) {
		return resp
	}
	if text := strings.TrimSpace(resp.Text); text != "" {
		resp.Error = text
	}
	return resp
}

// localCodingTurnOutcome derives one local workbench turn's durable verdict
// from the plan runner's per-step results. Any failed step fails the turn,
// including a parallel wave whose last-finishing step passed; a plan where
// nothing actually ran records no verdict.
func localCodingTurnOutcome(results []v2.TaskRunResult, ctx context.Context) string {
	passed, failed, waitingApproval, cancelledSteps, interruptedSteps := 0, 0, 0, 0, 0
	for _, rr := range results {
		switch rr.Status {
		case v2.TaskFailed:
			if codingLoopIterationExhausted(rr.Error) {
				continue
			}
			if codingRunResultCancelled(rr) {
				cancelledSteps++
				continue
			}
			failed++
		case v2.TaskPassed:
			passed++
		case v2.TaskSkipped:
			if mcpSkipIsApprovalWait(rr.Error) {
				waitingApproval++
			}
			if codingRunResultCancelled(rr) {
				cancelledSteps++
			} else if codingRunResultNeedsRecovery(rr) {
				// A crash/expired-attempt interrupt is an open recovery record,
				// not a completed turn and not a user stop.
				interruptedSteps++
			}
		case v2.TaskBlocked:
			if codingRunResultCancelled(rr) {
				cancelledSteps++
			}
		}
	}
	executorOutcome := ""
	if waitingApproval > 0 && failed == 0 {
		// Parked on scope approval. Not completed, and not a child review.
		executorOutcome = "paused"
	} else if interruptedSteps > 0 && failed == 0 {
		// Interrupted outranks completed: an earlier passed step does not
		// close a turn whose later attempt still needs recovery.
		executorOutcome = "interrupted"
	} else if passed > 0 && failed == 0 {
		executorOutcome = "completed"
	}
	turnCancelled := (ctx != nil && ctx.Err() != nil) || cancelledSteps > 0
	return codingWorkbenchTurnOutcomeFromPlan(executorOutcome, failed, turnCancelled)
}

// runCodingTemplateSubAgent executes the pure-coding workbench turn.
// Complex requests may be auto-planned into multiple ordered TaskItems and
// executed sequentially via TaskRunner; simple requests stay single-task.
// Complex plans pause for confirmation in both adaptive and plan-first modes.
func (h *IMMessageHandler) runCodingTemplateSubAgent(userID, userText, projectPath string, loopCtx *LoopContext, onProgress func(string), onToken func(string)) *IMAgentResponse {
	onProgress = wrapCodingAgentUserProgress(onProgress)
	ensureLoopCtxUserID(loopCtx, userID)
	// Register after cancel check, before planning, so guide-launch during plan
	// LLM uses pendingInjection (not the 30s pre-loop bag). Plan-approve early
	// return still cleans up via defer; clearNonGuidePendingInjection keeps guides.
	cleanupPureCodingRuntime := func() {}
	defer func() { cleanupPureCodingRuntime() }()
	var repoMaintAsked bool
	var repoMaintOutcome string
	var repoMaintHaveOutcome bool
	defer repoMaintWatchTurn(h, userID, loopCtx, &repoMaintAsked, &repoMaintOutcome, &repoMaintHaveOutcome)()
	if err := v2.EnsureProjectDir(projectPath); err != nil {
		log.Printf("[workflow-v2] pure coding: failed to ensure project dir %s: %v", projectPath, err)
	}
	if stop := keepCodeSearchWarm(projectPath); stop != nil {
		defer stop()
	}

	// Load AGENTS.md / CLAUDE.md into sticky for this turn.
	h.ensureStickyProjectInstructions(userID, projectPath)

	// Multi-turn session memory: carry prior summaries/files into this turn.
	sessionMem := h.getStickyCodingWorkbenchMemory(userID)
	// Prompt-only. getSticky returns a copy, so a later reload must apply
	// this note again or the executor sees the stored failure summary.
	carryContinuationNote := isSessionRoundContinuation(userText)
	if carryContinuationNote {
		// The previous round's failure summary is host accounting, not the
		// state of the work. A planned resume replaces this note below.
		sessionMem.LastSummary = codingContinuationResumeNote()
	}
	prevOutputs := sessionMem.prevOutputs()
	reqCtx := ""
	if sessionMem.TurnCount > 0 {
		reqCtx = fmt.Sprintf("Continue full coding workbench session (turn %d). Prefer incremental changes on prior work.", sessionMem.TurnCount+1)
	}

	if loopCtx != nil && loopCtx.IsCancelled() {
		return &IMAgentResponse{Text: "编码任务已取消", TraceEventCount: 0}
	}
	if resp := h.tryHostClearCodingWorkspace(userID, userText, projectPath, loopCtx, onProgress, onToken, nil); resp != nil {
		return resp
	}
	cleanupPureCodingRuntime = h.beginPureCodingRuntime(loopCtx, userID, userText)

	// One-shot approved plan from /plan approve.
	var tasks []*v2.TaskItem
	var planMarkdown string
	var planned bool
	var planOutline []*v2.TaskItem
	planStepTotal := 0
	resumeIncompletePlan := false
	repoMaintDirect := false
	recordUserText := sessionRoundCodingTask(userText)
	var decision codingRequestDecision
	// A host continuation is the goal store's phase, not approval of a
	// previously staged file plan. Taking that plan would replace the phase
	// prompt and run file changes before goal(action=plan|step). A session
	// round resumes the plan that is already open; it is not the user
	// approving a different pending plan.
	if next, stop := h.prepareCodingPlanDialogue(userID, userText, projectPath, codingTurnAllowsUserPlan(loopCtx), onProgress, onToken); stop != nil {
		return stop
	} else if next != userText && strings.TrimSpace(next) != "" {
		userText = next
		recordUserText = sessionRoundCodingTask(userText)
		sessionMem = h.getStickyCodingWorkbenchMemory(userID)
	}
	tookApprovedPlan := false
	if codingTurnAllowsUserPlan(loopCtx) && !isGoalSystemContinuation(userText) && !isSessionRoundContinuation(userText) {
		if approved, ok := h.takeStickyApprovedCodingPlan(userID); ok {
			tookApprovedPlan = true
			tasks = approved.Tasks
			planMarkdown = approved.Markdown
			planned = len(tasks) >= codingWorkbenchPlanMinTasks
			if s := strings.TrimSpace(approved.UserText); s != "" {
				recordUserText = s
			}
			// Strip approve marker from display text.
			userText = recordUserText
			decision = approvedCodingPlanDecision()
			log.Printf("[workflow-v2] executing approved coding plan: steps=%d", len(tasks))
			h.persistCodingWorkbenchPlans(userID, formatCodingExecutionPlanMarkdown(recordUserText, tasks, codingPlanMarkdownBanners(planMarkdown)), "")
			h.setStickyCodingStepStatuses(userID, codingWorkbenchStepsFromTasks(tasks, codingStepPending))
		}
	}
	if !tookApprovedPlan {
		if directTasks, directDecision, direct := applyCodingRepoMaintDirectTurn(loopCtx, recordUserText); direct {
			// An automatic delivery is one task in the shared session. It is
			// not a new user request, so the checklist, unconfirmed plan, and
			// requirement line stay where the user left them.
			repoMaintDirect = true
			tasks = directTasks
			decision = directDecision
			planned = false
			planMarkdown = ""
			resumeIncompletePlan = false
			hooks := loadCodingWorkbenchHooks(projectPath)
			if prePlan := runCodingWorkbenchHookPhase(projectPath, hooks, "pre_plan"); prePlan.Report != "" {
				log.Printf("[coding-hooks] pre_plan: %s", truncateRunesV2(prePlan.Report, 200))
			}
		} else {
			// Strip accidental approve marker if present without sticky plan.
			if strings.HasPrefix(strings.TrimSpace(userText), codingPlanApproveExecuteMarker) {
				userText = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(userText), codingPlanApproveExecuteMarker))
				recordUserText = userText
			}
			attachCodingWorkRoot(&sessionMem, projectPath)
			resumeIncompletePlan = codingWorkbenchShouldResumeIncompletePlan(userText, sessionMem)
			if isGoalSystemContinuation(recordUserText) {
				// The goal store already owns this turn's phase. A coding-request
				// paraphrase would rewrite the objective (for example "图形界面"
				// becomes "改成图形界面版本") and the plan gate would wait for
				// /plan approve instead of calling goal(action=plan|step).
				// Goal continuation keeps the checklist and does not start a displayed round.
				resumeIncompletePlan = false
				h.setStickyCodingRequirementRestatement(userID, "")
				sessionMem.RequirementRestatement = ""
				decision = codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false}
			} else if resumeIncompletePlan {
				// Keep the previous requirement text and skip another planner call.
				// "继续" after a credit failure is the unfinished plan, not a new ask.
				// The next displayed round omits earlier passed and pending rows.
				if len(sessionMem.StepStatuses) > 0 {
					h.codingBeginDisplayedStepRound(userID)
				}
				decision = codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: true}
				log.Printf("[coding-plan] continue resumes incomplete local plan user=%s", userID)
			} else {
				// A genuinely new request abandons any validators left pending by
				// a redirected approved plan — drop them here rather than let a
				// later resuming turn stamp them onto unrelated work.
				h.clearApprovedPlanValidators(userID)
				decision = forceWorkspaceClearCodingDecision(recordUserText, h.resolveCodingRequestDecision(userID, recordUserText))
				// The sentence follows this judgment. The write-tool upgrade
				// below must not turn an answer back into an edit echo.
				if got := h.publishCodingRequestUnderstanding(userID, recordUserText, sessionMem, decision, onToken); got != "" {
					sessionMem = h.getStickyCodingWorkbenchMemory(userID)
					attachCodingWorkRoot(&sessionMem, projectPath)
				}
				if got := h.refineCodingRequestUnderstanding(userID, recordUserText, sessionMem, decision); got != "" {
					sessionMem = h.getStickyCodingWorkbenchMemory(userID)
					attachCodingWorkRoot(&sessionMem, projectPath)
				}
				if upgraded := applyCodingSessionImplementationPosture(decision, sessionMem); upgraded.Kind != decision.Kind {
					log.Printf("[coding-plan] session already wrote files; keep read/write implementation")
					decision = upgraded
				}
			}
			hooks := loadCodingWorkbenchHooks(projectPath)
			if prePlan := runCodingWorkbenchHookPhase(projectPath, hooks, "pre_plan"); prePlan.Report != "" {
				log.Printf("[coding-hooks] pre_plan: %s", truncateRunesV2(prePlan.Report, 200))
			}
			// Note: pre_plan fail_on_error does not abort planning (user still needs a plan);
			// step-level fail_on_error is enforced on pre_step / pre_verify.
			tasks, planMarkdown, planned = h.resolveCodingWorkbenchTasksWithDecision(userID, userText, projectPath, sessionMem, decision, onProgress, onToken)
			if msg := h.takeCodingExecRetryError(userID); msg != "" {
				return &IMAgentResponse{Text: msg, Error: msg}
			}
			// A complex plan is a confirmation boundary in both local and remote
			// workbenches.  The planner has already persisted it; return the same
			// actionable prompt regardless of whether the user selected the default
			// adaptive mode or the explicit plan-first preference.
			if planned && !resumeIncompletePlan {
				if _, hasPending := h.loadStickyPendingCodingPlan(userID); hasPending {
					text := formatPendingPlanApprovalText(planMarkdown, len(tasks))
					if onToken != nil {
						onToken("\n\n" + text)
					}
					return &IMAgentResponse{
						Text:    joinCodingUnderstandingAndBody(sessionMem.RequirementRestatement, text),
						Actions: codingPlanApproveActions(),
					}
				}
			}
		}
	}
	if !resumeIncompletePlan {
		// publish/refine stored this turn's understanding after the snapshot
		// above. Unplanned follow-ups otherwise execute the previous restatement.
		sessionMem = h.getStickyCodingWorkbenchMemory(userID)
		if carryContinuationNote {
			sessionMem.LastSummary = codingContinuationResumeNote()
		}
		attachCodingWorkRoot(&sessionMem, projectPath)
		prevOutputs = sessionMem.prevOutputs()
		if !planned {
			if repoMaintDirect {
				// The event is already this turn's task. The stored
				// restatement belongs to the user's own ask.
				reqCtx = ""
			} else {
				reqCtx = codingUnplannedReqCtx(sessionMem.TurnCount, sessionMem.RequirementRestatement)
			}
		}
	}
	if planned && planMarkdown != "" && !resumeIncompletePlan {
		reqCtx = strings.TrimSpace(reqCtx + "\n\nA multi-step execution plan was generated for this request. Complete the CURRENT step fully, then stop; later steps run as separate tasks.")
	}
	if len(tasks) == 0 {
		if resumeIncompletePlan {
			return h.codingChildReviewHoldResponse(userID)
		}
		tasks = []*v2.TaskItem{newCodingUserTaskItem(1, recordUserText)}
		// The plan sentence may already have been appended. This turn has no
		// steps, so the contract is the stored restatement.
		if planned && !resumeIncompletePlan && !repoMaintDirect {
			reqCtx = codingUnplannedReqCtx(sessionMem.TurnCount, sessionMem.RequirementRestatement)
		}
		planned = false
	}
	planOutline = tasks
	planStepTotal = len(tasks)
	if resumeIncompletePlan {
		resumedMem := h.getStickyCodingWorkbenchMemory(userID)
		planOutline, planStepTotal = codingPlanOutlineForPrompt(resumedMem, tasks)
		promptMem := codingPlanResumePromptMemory(resumedMem)
		prevOutputs = promptMem.prevOutputs()
		sessionMem = promptMem
		reqCtx = strings.TrimSpace(reqCtx + "\n\nSession plan is context only. Execute the current unfinished step; do not redo passed steps.")
	}
	if !planned && !resumeIncompletePlan {
		// A finished or abandoned recipe is not this turn's task. Remote
		// unplanned prompts already leave it out.
		prevOutputs = codingPrevOutputsForUnplannedTurn(prevOutputs)
	}
	if repoMaintDirect {
		prevOutputs = codingPrevOutputsForRepoMaintTurn(prevOutputs)
	}
	// Cap this request's continuation chain at the dispatch work actually
	// planned: writer, reviewer, and compile-repair roots per step, plus
	// retry slack (see armDesktopCodingContinuationBudget).
	if h.app != nil {
		h.app.armDesktopCodingContinuationBudget(userID, len(tasks))
	}
	// One-shot review-ledger dispositions (§14.6): unresolved issues from the
	// last review round are handed to this parent turn under the review header.
	// Taken here, after the plan-approval gate, so a turn that only stages a
	// pending plan does not consume the prompt.
	if reviewContext := h.takeCodingPendingReviewContext(userID); reviewContext != "" {
		prevOutputs = append(prevOutputs, reviewContext)
	}
	decision = forceWorkspaceClearCodingDecision(userText, decision)
	requestKind := decision.Kind
	inquiry := requestKind == codingRequestInquiry
	sourcePreview := requestKind == codingRequestImplementation

	log.Printf("[workflow-v2] pure coding: user=%s project=%s task=%q sticky_turn=%d prev_outputs=%d planned=%v steps=%d",
		userID, projectPath, truncateUserRequestDisplay(userText, 80), sessionMem.TurnCount, len(prevOutputs), planned, len(tasks))

	// Resume already announced the remaining steps. A second "继续第 N 轮"
	// line reads like a new turn and the plan was replaced.
	if onProgress != nil && !resumeIncompletePlan && !isSessionRoundContinuation(userText) {
		if inquiry {
			onProgress("仓库分析：正在只读检查")
		} else if planned {
			onProgress(fmt.Sprintf("全功能编程工作台：按计划执行 %d 步", len(tasks)))
		} else if sessionMem.TurnCount > 0 {
			onProgress(fmt.Sprintf("全功能编程工作台：继续第 %d 轮执行", sessionMem.TurnCount+1))
		} else {
			onProgress("全功能编程工作台：开始执行")
		}
	}

	hooks := loadCodingWorkbenchHooks(projectPath)
	cfg := h.codingLLMConfigForSession(userID)
	httpClient := h.client
	worktreeMode := h.getStickyCodingWorktreeMode(userID)
	// Start a fresh source-preview session for each turn. Inquiry and operational
	// sessions use the non-auto-open variant: both may read files while answering
	// or locating an artifact, but neither should look like a source change.
	codeSessionID := newCodingSubAgentCodeSessionID("coding-workbench", userID)
	if loopCtx != nil {
		loopCtx.setCodeSessionID(codeSessionID)
	}
	// Route with tab project path (managed task dir), not exec/working_dir.
	// Frontend shouldAcceptCodeEventForProject filters on activeTab.projectPath.
	previewRoutePath := codePreviewRouteProjectPath(userID, projectPath)
	if !sourcePreview {
		if h.app != nil && h.app.codeEventEmitter != nil {
			h.app.codeEventEmitter.EmitSessionStart(codeSessionID, previewRoutePath)
		}
		defer emitCodingSubAgentCodeSessionEnd(h.app, codeSessionID, previewRoutePath)
	} else {
		emitCodingSubAgentCodeSessionStart(h.app, codeSessionID, previewRoutePath)
		defer emitCodingSubAgentCodeSessionEnd(h.app, codeSessionID, previewRoutePath)
	}
	// Multi-step plans already encode explore→implement→verify; TDD doubling is too heavy.
	// Keep all coding steps serial until write sets and isolated workspaces are
	// verified by the runtime. A worktree creation failure must not fall back to
	// concurrent writes on the primary worktree.
	// The cap is only a scheduler upper-bound: every ready wave is still
	// rejected unless its explicit write declarations satisfy P3 admission.
	maxParallel := codingWorkbenchMaxParallel(requestKind, planned, worktreeMode)
	if resumeIncompletePlan {
		// Passed dependencies were removed so the runner will not skip the
		// step. Leaving MaxParallel at 2 would treat that as a fresh parallel
		// wave and write the continuation off the main tree.
		maxParallel = 1
	}
	var lastCodingResult *CodingSubAgentResult
	totalToolCalls, totalIters := 0, 0
	totalInTok, totalOutTok, lastInTok, lastOutTok := 0, 0, 0, 0
	totalCost := 0.0
	var usageMu sync.Mutex
	var mergeMu sync.Mutex // serialize worktree cherry-picks into main tree
	var attachOnce sync.Once
	finalReviewLimiter := &codingFinalReviewTurnLimiter{}
	var mergedModified, mergedCreated []string
	// sessionProject stays the task's real directory. projectPath becomes a
	// private worktree for a later implementation turn. Sticky memory and the
	// preview route keep the real directory. Hooks and step verify use
	// shellDir: the checkout until the merge, then the real directory.
	sessionProject := projectPath
	var parallelTurn *codingParallelTurn
	subAgentFn := func(ctx context.Context, t *v2.TaskItem, config v2.TaskRunnerConfig, onTk func(string), onPr func(string)) *v2.TaskRunResult {
		if t == nil {
			return &v2.TaskRunResult{Status: v2.TaskFailed, Error: "nil task"}
		}
		if loopCtx != nil && loopCtx.IsCancelled() {
			return &v2.TaskRunResult{TaskIndex: t.Index, Title: t.Title, Status: v2.TaskSkipped, Error: "cancelled"}
		}
		if ctx != nil {
			select {
			case <-ctx.Done():
				return &v2.TaskRunResult{TaskIndex: t.Index, Title: t.Title, Status: v2.TaskSkipped, Error: "cancelled"}
			default:
			}
		}
		h.recordOrchestratedCodingStepStatus(planned, userID, t.Index, codingStepRunning, "")
		if preStepRes := runCodingWorkbenchHookPhase(parallelTurn.shellDir(sessionProject), hooks, "pre_step"); preStepRes.Report != "" || preStepRes.Failed {
			if preStepRes.Report != "" {
				log.Printf("[coding-hooks] pre_step T%d: %s", t.Index, truncateRunesV2(preStepRes.Report, 160))
			}
			if codingHookShouldAbort(hooks, preStepRes) {
				sum := "pre_step hook failed (fail_on_error)\n" + preStepRes.Report
				h.recordOrchestratedCodingStepStatus(planned, userID, t.Index, codingStepFailed, sum)
				return &v2.TaskRunResult{
					TaskIndex: t.Index,
					Title:     t.Title,
					Status:    v2.TaskFailed,
					Summary:   sum,
					Error:     "pre_step hook failed",
				}
			}
		}
		stepReqCtx := reqCtx
		if planned {
			stepReqCtx = localCodingPlanStepReqCtx(reqCtx, planOutline, t, planStepTotal)
		}

		// Worktree isolation is only for implementation turns. A simple local
		// run/build/demo request must execute in the selected project directly:
		// isolating it can hide generated build output from the user and is an
		// unnecessary source of Git/worktree side effects.
		stepProject := config.ProjectPath
		if stepProject == "" {
			stepProject = projectPath
		}
		var wt *codingWorkbenchWorktree
		waveSize := config.WaveSize
		useWT := codingWorkbenchShouldUseWorktree(requestKind, worktreeMode, planned, t.Title, t.Description, maxParallel, waveSize, t.DependsOn)
		// This turn already has a private checkout. A second step worktree
		// would nest inside it and is refused, so the step stays on that checkout.
		if parallelTurn != nil && parallelTurn.deferred {
			useWT = false
		}
		if useWT {
			created, wtErr := createCodingWorkbenchWorktree(projectPath, t.Index, t.Title)
			if wtErr != nil {
				if config.WaveSize > 1 {
					sum := fmt.Sprintf("isolated worktree creation failed; parallel writer was not run on primary workspace: %v", wtErr)
					h.recordOrchestratedCodingStepStatus(planned, userID, t.Index, codingStepFailed, sum)
					return &v2.TaskRunResult{TaskIndex: t.Index, Title: t.Title, Status: v2.TaskFailed, Summary: sum, Error: "isolated worktree unavailable"}
				}
				log.Printf("[coding-worktree] create failed T%d: %v — falling back to main tree", t.Index, wtErr)
				if onPr != nil {
					onPr(fmt.Sprintf("T%d worktree 创建失败，回退主目录: %v", t.Index, wtErr))
				}
			} else if created != nil {
				wt = created
				stepProject = wt.ProjectPath
				h.rememberCodingWorktree(userID, wt, "created")
				if onPr != nil {
					onPr(fmt.Sprintf("T%d 在 git worktree 中执行: %s", t.Index, wt.Branch))
				}
				stepReqCtx = strings.TrimSpace(stepReqCtx +
					"\n\nYou are in an isolated git worktree. Edit only under this project path. Changes will be cherry-picked back to the main tree after the step.")
			}
		}
		if config.WaveSize > 1 && useWT && wt == nil {
			sum := "isolated worktree is unavailable; parallel writer was not run on primary workspace"
			h.recordOrchestratedCodingStepStatus(planned, userID, t.Index, codingStepFailed, sum)
			return &v2.TaskRunResult{TaskIndex: t.Index, Title: t.Title, Status: v2.TaskFailed, Summary: sum, Error: "isolated worktree unavailable"}
		}

		v1Task := &TaskItem{
			Index:                 t.Index,
			Title:                 t.Title,
			Description:           t.Description,
			Kind:                  t.Kind,
			Files:                 t.Files,
			DependsOn:             t.DependsOn,
			RequestKind:           requestKind,
			OperationalAcceptance: decision.Acceptance,
		}
		// Snapshot prevOutputs under lock so parallel waves don't race the slice.
		usageMu.Lock()
		// The active plan is a full recipe. localCodingPlanStepReqCtx already
		// names this step and a titles-only outline, so the recipe is not
		// copied into the executor prompt. Sticky prevOutputs still has it.
		stepPrev := codingPrevOutputsForExecutorStep(prevOutputs)
		if note := codingSessionWriteContractContext(requestKind, sessionMem); note != "" {
			stepPrev = append(stepPrev, note)
		}
		usageMu.Unlock()
		var v1Result *CodingSubAgentResult
		parallelIsolatedWriter := wt != nil && runTaskWithSubAgent == nil && config.WaveSize > 1
		if parallelIsolatedWriter {
			declaredWrites := append([]string(nil), t.Files...)
			v1Result = runTaskWithSubAgentRuntimeOptions(h, cfg, httpClient, v1Task, stepProject, stepReqCtx, "", stepPrev, loopCtx, onTk, onPr, &guiCodingRuntimeOptions{
				DeclaredWrites:       declaredWrites,
				PolicyProjectRoot:    projectPath,
				WorkspaceIsolated:    true,
				RequireFinalDiffGate: true,
				FinalizeWriter: func(result *CodingSubAgentResult) (bool, error) {
					mergeMu.Lock()
					defer mergeMu.Unlock()
					mergedOK, mergeSum, mergeErr := wt.mergeBack(projectPath, declaredWrites)
					if mergeErr != nil {
						log.Printf("[coding-worktree] merge failed T%d: %v", t.Index, mergeErr)
						h.rememberCodingWorktree(userID, wt, "merge-failed")
						h.recordLocalWorktreeConflict(userID, wt, projectPath, mergeErr.Error())
						wt.cleanup(true)
						return false, mergeErr
					}
					if !mergedOK {
						return false, fmt.Errorf("controlled worktree merge did not produce a merge: %s", mergeSum)
					}
					if mergeSum != "" {
						h.rememberCodingWorktree(userID, wt, mergeSum)
						log.Printf("[coding-worktree] T%d %s", t.Index, mergeSum)
					}
					result.FilesModified = remapWorktreePaths(result.FilesModified, wt.ProjectPath, projectPath)
					result.FilesCreated = remapWorktreePaths(result.FilesCreated, wt.ProjectPath, projectPath)
					result.DiffStat = remapWorktreeDiffStat(result.DiffStat, wt.ProjectPath, projectPath)
					wt.cleanup(false)
					return true, nil
				},
			})
		} else if parallelTurn != nil && parallelTurn.deferred && runTaskWithSubAgent == nil {
			v1Result = runTaskWithSubAgentRuntimeOptions(h, cfg, httpClient, v1Task, stepProject, stepReqCtx, "", stepPrev, loopCtx, onTk, onPr, parallelTurn.runtimeOptions(v1Task))
		} else {
			var fn subAgentTaskFunc
			if runTaskWithSubAgent != nil {
				fn = runTaskWithSubAgent
			} else {
				fn = RunTaskWithSubAgent
			}
			v1Result = fn(h, cfg, httpClient, v1Task, stepProject, stepReqCtx, "", stepPrev, loopCtx, onTk, onPr)
		}

		// Merge worktree back (or cleanup on failure).
		if wt != nil && runTaskWithSubAgent != nil {
			if v1Result != nil && v1Result.Status == TaskExecPassed {
				mergeMu.Lock()
				_, mergeSum, mergeErr := wt.mergeBack(projectPath)
				mergeMu.Unlock()
				if mergeErr != nil {
					log.Printf("[coding-worktree] merge failed T%d: %v", t.Index, mergeErr)
					h.rememberCodingWorktree(userID, wt, "merge-failed")
					h.recordLocalWorktreeConflict(userID, wt, projectPath, mergeErr.Error())
					// Keep worktree for inspection + /worktree adopt.
					wt.cleanup(true)
					log.Printf("[coding-worktree] T%d merge failed: %v; use /worktree conflicts or /worktree adopt", t.Index, mergeErr)
					v1Result.Status = TaskExecFailed
					v1Result.Error = mergeErr.Error()
				} else {
					if mergeSum != "" {
						h.rememberCodingWorktree(userID, wt, mergeSum)
						log.Printf("[coding-worktree] T%d %s", t.Index, mergeSum)
					}
					// Remap file paths from worktree → main before sticky merge.
					v1Result.FilesModified = remapWorktreePaths(v1Result.FilesModified, wt.ProjectPath, projectPath)
					v1Result.FilesCreated = remapWorktreePaths(v1Result.FilesCreated, wt.ProjectPath, projectPath)
					v1Result.DiffStat = remapWorktreeDiffStat(v1Result.DiffStat, wt.ProjectPath, projectPath)
					wt.cleanup(false)
				}
			} else {
				// Failed/skipped step: drop worktree branch.
				wt.cleanup(false)
			}
		}
		if parallelIsolatedWriter && (v1Result == nil || v1Result.Status != TaskExecPassed) {
			// A non-successful executor never reaches FinalizeWriter. Its isolated
			// checkout has no controlled merge candidate and must be discarded.
			wt.cleanup(false)
		}

		if v1Result != nil {
			if strings.TrimSpace(v1Result.AskQuestion) != "" {
				repoMaintAsked = true
			}
			// Push step file changes into the right-hand preview immediately
			// (after worktree path remap so events target the main project).
			if parallelTurn != nil {
				disk, modified, created := parallelTurn.previewPaths(projectPath, v1Result.FilesModified, v1Result.FilesCreated)
				v1Result.FilesModified = modified
				v1Result.FilesCreated = created
				if sourcePreview {
					emitCodingSubAgentCodeFileEvents(h.app, codeSessionID, disk, modified, created, previewRoutePath)
				}
			} else if sourcePreview {
				emitCodingSubAgentCodeFileEvents(h.app, codeSessionID, projectPath, v1Result.FilesModified, v1Result.FilesCreated, previewRoutePath)
			}
			usageMu.Lock()
			lastCodingResult = v1Result
			totalToolCalls += v1Result.ToolCalls
			totalIters += v1Result.Iterations
			totalInTok += v1Result.InputTokens
			totalOutTok += v1Result.OutputTokens
			totalCost += v1Result.EstCostRMB
			if v1Result.LastPromptTokens > 0 {
				lastInTok = v1Result.LastPromptTokens
			}
			if v1Result.LastCompletionTokens > 0 {
				lastOutTok = v1Result.LastCompletionTokens
			}
			if v1Result.RouteModel != "" || v1Result.RouteSource != "" {
				h.recordStickyCodingRoute(userID, v1Result.RouteModel, v1Result.RouteSource, v1Result.RouteTask, v1Result.RouteReason)
			}
			mergedModified = append(mergedModified, v1Result.FilesModified...)
			mergedCreated = append(mergedCreated, v1Result.FilesCreated...)
			// Later steps see earlier step summaries in continuity context.
			if item := formatCodingCompletedStepResult(t.Index, t.Title, v1Result.Summary); item != "" {
				prevOutputs = append(prevOutputs, item)
				prevOutputs = trimCodingPrevOutputs(prevOutputs)
			}
			usageMu.Unlock()
			// Attachments only needed on the first step of a multi-step plan.
			attachOnce.Do(func() {
				if loopCtx != nil {
					loopCtx.CodingAttachments = nil
				}
			})
		}
		if v1Result == nil {
			h.recordOrchestratedCodingStepStatus(planned, userID, t.Index, codingStepFailed, "SubAgent returned nil")
			return &v2.TaskRunResult{TaskIndex: t.Index, Title: t.Title, Status: v2.TaskFailed, Error: "SubAgent returned nil"}
		}
		status, stepStatus, stepSummary, resultErr := codingWorkbenchStepOutcome(v1Result)
		summary := v1Result.Summary
		stepVerifySummary := ""
		// Step verification runs where this turn's bytes are. A private checkout
		// is checked in place until the merge. After the merge the primary has
		// the combined tree, and paths recorded earlier are rewritten onto it.
		if status == v2.TaskPassed && planned && stepNeedsVerifyGateForTask(t, planStepTotal) {
			preV := runCodingWorkbenchHookPhase(parallelTurn.shellDir(sessionProject), hooks, "pre_verify")
			if preV.Report != "" {
				log.Printf("[coding-hooks] pre_verify T%d: %s", t.Index, truncateRunesV2(preV.Report, 160))
			}
			if codingHookShouldAbort(hooks, preV) {
				status = v2.TaskFailed
				stepStatus = codingStepVerifyFail
				gateSum := "pre_verify hook failed (fail_on_error)\n" + preV.Report
				if summary != "" {
					summary = summary + "\n\n" + gateSum
				} else {
					summary = gateSum
				}
				h.recordOrchestratedCodingStepStatus(planned, userID, t.Index, stepStatus, summary)
				_ = runCodingWorkbenchHookPhase(parallelTurn.shellDir(sessionProject), hooks, "post_step")
				return &v2.TaskRunResult{
					TaskIndex:     t.Index,
					Title:         t.Title,
					Status:        status,
					Summary:       summary,
					FilesCreated:  v1Result.FilesCreated,
					FilesModified: v1Result.FilesModified,
					CommandsRun:   codingSubAgentVerificationEvidence(v1Result.CommandsRun, v1Result.lastEditSeq),
					Error:         "pre_verify hook failed",
				}
			}
			usageMu.Lock()
			taskFiles := append(append([]string{}, mergedModified...), mergedCreated...)
			usageMu.Unlock()
			verifyRoot := projectPath
			if parallelTurn != nil {
				verifyRoot = parallelTurn.shellDir(projectPath)
				// After the merge the list still names the checkout. A file
				// beside the opened subdirectory lands on the git root. The
				// command itself stays in the subdirectory.
				if verifyRoot != projectPath {
					taskFiles = parallelTurn.remapLandedPaths(parallelTurn.execDir, taskFiles)
				}
			}
			ok, vcmd, vout, skipped := runCodingWorkbenchStepVerifyForTask(ctx, verifyRoot, taskFiles)
			repairNote := ""
			if !skipped && !ok && verifyLogHasCompilerDiagnostic(vout) {
				outcome, usage := runLocalStepCompileRepair(ctx, loopCtx, cfg, httpClient, h, verifyRoot, taskFiles, t.Index, vcmd, vout, onTk, onPr)
				if outcome.Cancelled || outcome.Attempted {
					v1Result.FilesModified = append(v1Result.FilesModified, outcome.Modified...)
					v1Result.FilesCreated = append(v1Result.FilesCreated, outcome.Created...)
					v1Result.Iterations += usage.Iterations
					v1Result.ToolCalls += usage.ToolCalls
					v1Result.InputTokens += usage.InputTokens
					v1Result.OutputTokens += usage.OutputTokens
					v1Result.EstCostRMB += usage.Cost
					if usage.LastPrompt > 0 {
						v1Result.LastPromptTokens = usage.LastPrompt
					}
					if usage.LastCompletion > 0 {
						v1Result.LastCompletionTokens = usage.LastCompletion
					}
					usageMu.Lock()
					mergedModified = append(mergedModified, outcome.Modified...)
					mergedCreated = append(mergedCreated, outcome.Created...)
					totalToolCalls += usage.ToolCalls
					totalIters += usage.Iterations
					totalInTok += usage.InputTokens
					totalOutTok += usage.OutputTokens
					totalCost += usage.Cost
					if usage.LastPrompt > 0 {
						lastInTok = usage.LastPrompt
					}
					if usage.LastCompletion > 0 {
						lastOutTok = usage.LastCompletion
					}
					usageMu.Unlock()
					if sourcePreview && (len(outcome.Modified)+len(outcome.Created) > 0) {
						disk, modified, created := verifyRoot, outcome.Modified, outcome.Created
						if parallelTurn != nil {
							disk, modified, created = parallelTurn.previewPaths(projectPath, modified, created)
						}
						emitCodingSubAgentCodeFileEvents(h.app, codeSessionID, disk, modified, created, previewRoutePath)
					}
				}
				if outcome.Cancelled {
					// A skip is a closed row. Resume would start at the next
					// step and leave this compile unrepaired.
					h.recordOrchestratedCodingStepStatus(planned, userID, t.Index, codingRunnerSkipStickyStatus("cancelled"), "cancelled")
					return &v2.TaskRunResult{
						TaskIndex:     t.Index,
						Title:         t.Title,
						Status:        v2.TaskSkipped,
						FilesCreated:  v1Result.FilesCreated,
						FilesModified: v1Result.FilesModified,
						Error:         "cancelled",
					}
				}
				if outcome.Attempted {
					ok, vcmd, vout = outcome.OK, outcome.Cmd, outcome.Output
					skipped = false
					repairNote = outcome.Note
				}
			}
			gateSum := codingWorkbenchStepGateSummary(ok, vcmd, vout, skipped)
			if repairNote != "" {
				gateSum = repairNote + "\n" + gateSum
			}
			stepVerifyErr := formatStepVerifyFailureError(vcmd, vout)
			if !skipped {
				if ok {
					if unresolved := dropInspectOnlyInventoryFailures(unresolvedFailedSubAgentCommands(v1Result.CommandsRun)); len(unresolved) > 0 {
						ok = false
						failMsg := formatUnresolvedSubAgentCommandsError(unresolved)
						stepVerifyErr = failMsg
						if vout != "" {
							vout = vout + "\n" + failMsg
						} else {
							vout = failMsg
						}
						gateSum = codingWorkbenchStepGateSummary(ok, vcmd, vout, skipped)
						if repairNote != "" {
							gateSum = repairNote + "\n" + gateSum
						}
						log.Printf("[workflow-v2] T%d step verify blocked by unresolved command failure(s): %s", t.Index, failMsg)
					} else {
						log.Printf("[workflow-v2] T%d step verify passed: %s", t.Index, vcmd)
					}
				} else {
					if excerpt := stepVerifyDiagnosticExcerpt(vout, 600); excerpt != "" {
						log.Printf("[workflow-v2] T%d step verify failed: %s — %s", t.Index, vcmd, excerpt)
					} else {
						log.Printf("[workflow-v2] T%d step verify failed: %s", t.Index, vcmd)
					}
				}
				postV := runCodingWorkbenchHookPhase(parallelTurn.shellDir(sessionProject), hooks, "post_verify")
				if postV.Report != "" {
					log.Printf("[coding-hooks] post_verify T%d: %s", t.Index, truncateRunesV2(postV.Report, 160))
				}
				if !ok {
					status = v2.TaskFailed
					stepStatus = codingStepVerifyFail
					if summary != "" {
						summary = summary + "\n\n" + gateSum
					} else {
						summary = gateSum
					}
					h.updateStickyCodingStepVerify(userID, t.Index, vcmd, false, gateSum)
					_ = runCodingWorkbenchHookPhase(parallelTurn.shellDir(sessionProject), hooks, "post_step")
					return &v2.TaskRunResult{
						TaskIndex:     t.Index,
						Title:         t.Title,
						Status:        status,
						Summary:       summary,
						FilesCreated:  v1Result.FilesCreated,
						FilesModified: v1Result.FilesModified,
						CommandsRun:   codingSubAgentVerificationEvidence(v1Result.CommandsRun, v1Result.lastEditSeq),
						Error:         stepVerifyErr,
					}
				}
				h.updateStickyCodingStepVerify(userID, t.Index, vcmd, true, gateSum)
				stepVerifySummary = gateSum
				if summary != "" {
					summary = summary + "\n\n" + gateSum
				} else {
					summary = gateSum
				}
			} else {
				// A configured CMake tree with no builder is still a skip, but
				// the reason has to stay on the step. Other skips stay quiet.
				if strings.TrimSpace(vout) != "" {
					if summary != "" {
						summary = summary + "\n\n" + gateSum
					} else {
						summary = gateSum
					}
				}
				h.recordOrchestratedCodingStepChild(planned, userID, t.Index, stepStatus, summary, firstChildTaskID(v1Result))
			}
		} else {
			h.recordOrchestratedCodingStepChild(planned, userID, t.Index, stepStatus, stepSummary, firstChildTaskID(v1Result))
		}
		_ = runCodingWorkbenchHookPhase(parallelTurn.shellDir(sessionProject), hooks, "post_step")
		if status == v2.TaskPassed && v1Result.Status == TaskExecPassed {
			// Advisory post-turn review runs asynchronously so it never delays
			// step delivery, while feeding unresolved issues back into the next turn.
			reviewResult := v1Result
			if stepVerifySummary != "" && strings.TrimSpace(v1Result.VerificationSummary) == "" {
				copied := *v1Result
				copied.VerificationSummary = stepVerifySummary
				reviewResult = &copied
			}
			h.maybeRunCodingFinalReview(userID, v1Task, reviewResult, finalReviewLimiter)
		}
		return &v2.TaskRunResult{
			TaskIndex:      t.Index,
			Title:          t.Title,
			Status:         status,
			Summary:        summary,
			FilesCreated:   v1Result.FilesCreated,
			FilesModified:  v1Result.FilesModified,
			CommandsRun:    codingSubAgentVerificationEvidence(v1Result.CommandsRun, v1Result.lastEditSeq),
			Error:          resultErr,
			RuntimeTaskID:  v1Result.RuntimeTaskID,
			RuntimeHandoff: v1Result.RuntimeHandoff,
			Children:       cloneChildTaskViews(v1Result.Children),
		}
	}

	// Single-task turns used to always enable TDD. That is correct for
	// "fix the login bug" but wrong for operational pings like
	// "运行下生成的游戏" — those must not enter red/green test generation.
	tddMode := false
	operational := requestKind == codingRequestOperational
	if tddMode {
		log.Printf("[workflow-v2] pure coding: TDD enabled for single implement task user=%s", userID)
	}
	if operational {
		log.Printf("[workflow-v2] pure coding: operational path user=%s acceptance=%s", userID, decision.Acceptance)
	}

	runCtx := context.Background()
	var cancelRun context.CancelFunc
	if loopCtx != nil {
		runCtx, cancelRun = loopCtx.Context()
		if cancelRun != nil {
			defer cancelRun()
		}
	}
	// A goal planning turn is read-only. It stays on the primary tree, the same
	// tree a later implementation turn uses when another task is already there.
	goalPlanTurn := goalContinuationPhase(userText) == "plan"
	if goalPlanTurn {
		log.Printf("[workflow-v2] pure coding: goal plan turn reads the primary tree; no writer queue user=%s", userID)
	} else {
		parallelTurn = h.beginCodingParallelTurn(userID, projectPath, requestKind, onProgress)
	}
	if parallelTurn != nil {
		if parallelTurn.primary != "" {
			sessionProject = parallelTurn.primary
		}
		projectPath = parallelTurn.execDir
		parallelTurn.noteSteps(len(tasks))
		parallelTurn.bindRunCtx(runCtx)
		defer parallelTurn.finish(runCtx)
		if err := parallelTurn.waitReady(runCtx); err != nil {
			return &IMAgentResponse{Text: "编码任务已取消", TraceEventCount: 0}
		}
	}
	config := v2.TaskRunnerConfig{
		ProjectPath: projectPath,
		MaxRetries:  0,
		TDDMode:     tddMode,
		MaxParallel: maxParallel,
		CanRunParallelWave: func(wave []*v2.TaskItem) bool {
			return codingWorkbenchCanRunParallelWaveForSurface(userID, requestKind, planned, worktreeMode, projectPath, wave)
		},
	}

	// Route SubAgent thinking to reasoning panel (collapsed)
	reasoningToken := wrapCodingAgentReasoningToken(onToken)
	if planned {
		memSteps := h.getStickyCodingWorkbenchMemory(userID).StepStatuses
		if len(memSteps) == 0 {
			memSteps = codingWorkbenchStepsFromTasks(tasks, codingStepPending)
		}
		if checklist := formatCodingStepsChecklist(memSteps); checklist != "" {
			log.Printf("[workflow-v2] coding plan armed:\n%s", checklist)
		}
	}
	runner := v2.NewTaskRunner(config, subAgentFn)
	runResults := runner.RunAll(runCtx, tasks, reasoningToken, func(progress string) {
		log.Printf("[workflow-v2-template] %s", progress)
		if onProgress != nil {
			onProgress(progress)
		}
	})
	// TaskRunner may skip later steps without calling SubAgent — mirror those
	// into the sticky checklist. A review handoff is already waiting_review;
	// the runner status is skipped only because the ledger has no waiting value.
	for _, rr := range runResults {
		if !codingRunnerSkipNeedsStickyMirror(rr) {
			continue
		}
		sticky := codingRunnerSkipStickyStatus(rr.Error)
		if rr.Status == v2.TaskBlocked {
			sticky = codingRunnerBlockStickyStatus()
		}
		h.recordOrchestratedCodingStepStatus(planned, userID, rr.TaskIndex, sticky, rr.Error)
	}
	// A step that spent its iteration budget is unfinished, not a failure.
	// The next round is already queued, so the transcript does not get a
	// closing error or a quota notice. A real failure in the same turn stays.
	_, continuing := h.continueCodingWorkbenchAfterIterationBudget(loopCtx, userID, userText, runResults, totalToolCalls)
	_, circuitNotice := h.applyCodingStepCircuitBreaker(planned, userID, resumeIncompletePlan, runResults)
	reported := codingWorkbenchResultsForReport(runResults, continuing)
	turnCancelled := runCtx.Err() != nil || codingResultsCancelled(runResults)
	report := formatCodingWorkbenchUserAnswer(requestKind, reported, turnCancelled)
	if circuitNotice != "" {
		if strings.TrimSpace(report) != "" {
			report = strings.TrimRight(report, "\n") + "\n\n" + circuitNotice
		} else {
			report = circuitNotice
		}
	}
	if lastCodingResult != nil {
		// Aggregate file audit across multi-step runs for sticky memory.
		lastCodingResult.FilesModified = uniqueSortedSubAgentStrings(append(lastCodingResult.FilesModified, mergedModified...))
		lastCodingResult.FilesCreated = uniqueSortedSubAgentStrings(append(lastCodingResult.FilesCreated, mergedCreated...))
		lastCodingResult.ToolCalls = totalToolCalls
		lastCodingResult.Iterations = totalIters
		// The chat answer joins every finished step. LastSummary used to
		// keep only this last executor, so the next turn did not have the
		// earlier deliveries.
		if carry := codingWorkbenchStickyCarry(reported, lastCodingResult.Summary); carry != "" {
			lastCodingResult.Summary = carry
		}
		// Multi-step turns can touch one file per step (so no individual step
		// hits multi_file) while modifying multiple files overall. Evaluate the
		// aggregated turn result once if no per-step review launched yet.
		if len(tasks) > 1 && !turnCancelled && lastCodingResult.Status == TaskExecPassed && finalReviewLimiter.count() == 0 {
			aggTask := &TaskItem{
				DisplayNumber: 1,
				Title:         truncateRunesV2(strings.TrimSpace(userText), 160),
				Description:   userText,
				RequestKind:   requestKind,
			}
			h.maybeRunCodingFinalReview(userID, aggTask, lastCodingResult, finalReviewLimiter)
		}
	}
	// Refresh the preview from files this turn actually created or modified.
	// allowScan is false: a directory listing is not a change, so a read-only
	// turn must not pop the pane. forceOpen also drops sticky history inside
	// emit, so an older file cannot steal the body. Mid-run write_file/edit
	// events already opened those files; this pass covers a write the live
	// event missed. lastCodingResult aggregates multi-step file lists above.
	previewModified := mergedModified
	previewCreated := mergedCreated
	if lastCodingResult != nil {
		previewModified = lastCodingResult.FilesModified
		previewCreated = lastCodingResult.FilesCreated
	}
	previewRoot := projectPath
	if parallelTurn != nil && parallelTurn.hasMerged() {
		previewRoot, previewModified, previewCreated = parallelTurn.previewPaths(parallelTurn.execDir, previewModified, previewCreated)
	}
	stickyFiles := uniqueSortedSubAgentStrings(append(append([]string{}, sessionMem.FilesModified...), sessionMem.FilesCreated...))
	emittedPreview := []string(nil)
	if sourcePreview {
		emittedPreview = emitCodingWorkbenchSourcePreview(h.app, codeSessionID, previewRoot, previewModified, previewCreated, stickyFiles, false, true, previewRoutePath)
	}
	repoMaintOutcome = localCodingTurnOutcome(runResults, runCtx)
	repoMaintHaveOutcome = true
	if repoMaintDirect {
		h.writeStickyLocalCodingTurn(userID, sessionProject, "", lastCodingResult, repoMaintOutcome, false)
	} else {
		h.recordStickyLocalCodingTurn(userID, sessionProject, recordUserText, lastCodingResult, repoMaintOutcome)
	}
	// A shell write the tool audit did not record is not previewed and is not
	// persisted here. This merge only keeps a path when emit returned files
	// that the turn audit and sticky history both missed.
	if shouldStickyMergePreviewScan(previewModified, previewCreated, stickyFiles, emittedPreview) {
		h.updateStickyCodingWorkbenchMemory(userID, func(mem *stickyCodingWorkbenchMemory) {
			if mem == nil {
				return
			}
			mem.FilesModified = uniqueSortedSubAgentStrings(append(mem.FilesModified, emittedPreview...))
			if len(mem.FilesModified) > 40 {
				mem.FilesModified = mem.FilesModified[len(mem.FilesModified)-40:]
			}
		})
	}
	h.recordStickyCodingUsage(userID, totalInTok, lastInTok, totalOutTok, lastOutTok, totalCost)
	if postTurn := runCodingWorkbenchHookPhase(parallelTurn.shellDir(sessionProject), hooks, "post_turn"); postTurn.Report != "" {
		log.Printf("[coding-hooks] post_turn: %s", truncateRunesV2(postTurn.Report, 200))
	}

	memForReport := h.getStickyCodingWorkbenchMemory(userID)
	report = codingRoundConclusion(report, codingDisplayedRoundSteps(memForReport.StepStatuses, memForReport.DisplayedStepRound))
	if onToken != nil && strings.TrimSpace(report) != "" && codingAgentFinishNeedsToken(report, lastCodingResult, runResults, turnCancelled) {
		onToken("\n\n" + report)
	}

	log.Printf("[workflow-v2] pure coding complete: user=%s planned=%v steps=%d tokens_in=%d out=%d\n%s",
		userID, planned, len(tasks), totalInTok, totalOutTok, report)

	// Populate TraceEventCount so /goal continuation does not false-pause after
	// two pure-coding turns (no-tool suppression uses TraceEventCount as proxy).
	memAfter := h.getStickyCodingWorkbenchMemory(userID)
	body := report
	if strings.TrimSpace(body) == "" && !continuing {
		body = codingExecText("No coding steps ran.", "没有运行任何编程步骤。", "沒有執行任何編程步驟。")
	}
	resp := &IMAgentResponse{Text: body}
	h.setCodingResumeStepOutcomes(resp, resumeIncompletePlan, reported, memAfter.StepStatuses, userID)
	if continuing {
		resp.sessionRoundContinue = true
		resp.ResponseSource = sessionRoundContinuationSource
	}
	if errText := goalContinuationCodingHostError(userText, turnCancelled, runResults); errText != "" {
		resp.Error = errText
	}
	h.applyCodingUsageToResponse(userID, resp, totalInTok, totalOutTok, totalCost)
	h.applyCodingReviewDispositionsFromResponse(userID, resp, memAfter.TurnCount)
	if memAfter.LastRouteModel != "" {
		resp.RouteModel = memAfter.LastRouteModel
		resp.RouteSource = memAfter.LastRouteSource
		resp.RouteTask = memAfter.LastRouteTask
		resp.RouteReason = memAfter.LastRouteReason
	}
	if totalToolCalls > 0 || totalIters > 0 {
		resp.TraceEventCount = codingSubAgentActivityTraceCount(totalToolCalls, totalIters)
	} else if lastCodingResult != nil {
		resp.TraceEventCount = codingSubAgentActivityTraceCount(lastCodingResult.ToolCalls, lastCodingResult.Iterations)
	} else if strings.TrimSpace(report) != "" {
		resp.TraceEventCount = 1
	}
	// Frozen-contract validators fire only at the approved plan's terminal
	// round; a continuing or errored response is not the plan's delivery.
	// An automatic delivery is not the user leaving that plan, so the
	// validators stay until the user's own turn finishes or replaces it.
	if !codingTurnAllowsUserPlan(loopCtx) {
		return resp
	}
	return h.finishApprovedPlanValidators(userID, resp, tookApprovedPlan || resumeIncompletePlan, continuing)
}

// buildRemoteCodingPlanStepText builds the user prompt for one remote pure-coding
// plan step. When planned, it mirrors local pure-coding constraints: complete only
// the CURRENT step, then stop; later steps run as separate RemoteCodingSubAgent runs.
// Full multi-step implementation details are replaced with a titles-only outline so
// the model is not encouraged to implement T2–Tn during T1.
//
// stepIdx should be the 1-based plan index (prefer step.Index). stepTotal is the
// plan length used for "Tn/N" display.
// lastSummary should already be carry-sanitized for planned multi-step runs
// (see formatRemotePlanStepCarrySummary).
func buildRemoteCodingPlanStepText(
	step *v2.TaskItem,
	stepIdx, stepTotal int,
	planned bool,
	userText string,
	tasks []*v2.TaskItem,
	turnCount int,
	sessionPlan string,
	lastSummary string,
	filesModified []string,
	filesCreated []string,
) string {
	userText = strings.TrimSpace(userText)
	if step != nil && planned {
		if step.Index > 0 {
			stepIdx = step.Index
		}
		if stepTotal < 1 {
			stepTotal = 0
			for _, t := range tasks {
				if t != nil {
					stepTotal++
				}
			}
		}
		if stepTotal < 1 {
			stepTotal = stepIdx
		}
	}

	var cont strings.Builder
	// Typical remote step prompt is 1–2KB; pre-size to avoid mid-build growth.
	cont.Grow(1280)

	if step != nil && planned {
		title := strings.TrimSpace(step.Title)
		cont.WriteString(fmt.Sprintf("[Plan step T%d/%d] %s\n\n", stepIdx, stepTotal, title))
		if d := strings.TrimSpace(step.Description); d != "" {
			cont.WriteString(d)
			cont.WriteString("\n\n")
		}
		// Parity with local pure-coding stepReqCtx (same file, local path).
		cont.WriteString(fmt.Sprintf(
			"You are executing plan step T%d/%d: %s\n"+
				"Focus on this step only; do not skip ahead.\n"+
				"Complete the CURRENT step fully, then stop; later steps run as separate tasks.\n"+
				"Do not implement, create files for, verify, or report on work that belongs to later plan steps.\n"+
				"If you use todo_write, only subdivide THIS step — do not re-list the whole plan as todos.\n",
			stepIdx, stepTotal, title,
		))
		// Overall goal is context only; keep short so it does not dominate the step brief.
		if userText != "" {
			cont.WriteString("\n## Overall user request (context only — not a license to finish later steps)\n")
			cont.WriteString(truncateUserRequestForPrompt(userText, 600))
		}
	} else {
		cont.WriteString(userText)
	}
	if turnCount > 0 || planned {
		cont.WriteString("\n\n[Session continuity")
		if turnCount > 0 {
			cont.WriteString(fmt.Sprintf(" turn %d", turnCount+1))
		}
		cont.WriteString("]")
	}
	// Multi-step planned: titles-only outline with current marker (never full later-step recipes).
	// Unplanned: session goal + prior summary only — never re-inject sticky full ExecutionPlan.
	if planned {
		outline := strings.TrimSpace(formatTaskListBriefWithCurrent(tasks, stepIdx))
		if outline == "" && step != nil {
			outline = fmt.Sprintf("- T%d: %s  ← current (do only this)", stepIdx, strings.TrimSpace(step.Title))
		}
		if outline != "" {
			cont.WriteString("\nPlan outline (titles only; later steps are separate remote tasks — do not execute them now):\n")
			cont.WriteString(outline)
		}
	} else if plan := codingPromptChannelText(codingExecutionUnderstanding(sessionPlan), codingSessionPlanMaxRunes); plan != "" {
		cont.WriteString("\n")
		cont.WriteString(codingSessionPlanPrefix)
		cont.WriteString(plan)
	}
	if sum := codingPromptPreviousTurnSummary(lastSummary); sum != "" {
		cont.WriteString("\nPrevious turn summary:\n")
		// Planned carries are already short. Unplanned summaries are stored
		// up to the model-summary cap; a 600-rune cut drops the result the
		// next turn is supposed to transcribe. The recovery marker is stripped
		// here so a stored compact summary does not send the model back to the
		// benchmark. The stored summary itself still keeps that marker.
		cont.WriteString(sum)
		// Planned steps already say to execute the current step. The
		// don't-recreate rule is for an unplanned follow-up whose previous
		// answer is the thing to transcribe. Host stop/continuation notes
		// are not that answer.
		if !planned && !codingHostAccountingSummary(sum) {
			cont.WriteString("\n")
			cont.WriteString(codingPriorDeliverableInputRule)
			cont.WriteString("\n")
		}
	}
	if len(filesModified) > 0 {
		files := uniqueSortedSubAgentStrings(filesModified)
		if len(files) > 12 {
			files = files[:12]
		}
		cont.WriteString("\nFiles modified earlier: ")
		cont.WriteString(strings.Join(files, ", "))
	}
	if len(filesCreated) > 0 {
		files := uniqueSortedSubAgentStrings(filesCreated)
		if len(files) > 12 {
			files = files[:12]
		}
		cont.WriteString("\nFiles created earlier: ")
		cont.WriteString(strings.Join(files, ", "))
	}
	return cont.String()
}

func (h *IMMessageHandler) runRemoteCodingTemplateSubAgent(userID, userText string, remoteCtx remoteCodingTemplateContext, loopCtx *LoopContext, onProgress func(string), onToken func(string)) *IMAgentResponse {
	onProgress = wrapCodingAgentUserProgress(onProgress)
	ensureLoopCtxUserID(loopCtx, userID)
	remoteTaskLabel := func(coding, maintenance string) string {
		if remoteCtx.Maintenance {
			return maintenance
		}
		return coding
	}
	sessionWave := isSessionRoundContinuation(userText)
	requested := sessionRoundCodingTask(userText)
	if requested == "" {
		requested = remoteTaskLabel("执行远程编程任务", "执行远程维护任务")
		userText = requested
	} else if !isSessionRoundContinuation(userText) {
		// Ordinary turns keep the normalized text. A host wave must stay
		// recognizable until the resume decision below reads it.
		userText = requested
	}
	// SSH/cancel preflight first; register before planning (see below).
	cleanupPureCodingRuntime := func() {}
	defer func() { cleanupPureCodingRuntime() }()
	var repoMaintAsked bool
	var repoMaintOutcome string
	var repoMaintHaveOutcome bool
	defer repoMaintWatchTurn(h, userID, loopCtx, &repoMaintAsked, &repoMaintOutcome, &repoMaintHaveOutcome)()
	// SSHSessionManager only retains live sessions in memory. A sticky remote
	// workbench, however, is persisted and can therefore outlive that manager
	// (for example after a timeout removes the session or after app restart).
	// Recreate a missing session from the stored non-secret coordinates before
	// reporting a project-directory error. sshConnect will use a configured key
	// or SSH agent when available; passwords deliberately remain non-persistent.
	var reconnectErr string
	remoteCtx, reconnectErr = h.recoverStickyRemoteCodingSSHSession(userID, remoteCtx)
	if reconnectErr != "" {
		h.noteUnexecutedRemoteCodingRequest(userID, requested)
		if _, restored := h.restoreApprovedCodingPlanAsPending(userID); restored {
			return goalContinuationFailedStart(userText, &IMAgentResponse{Text: "远程连接暂不可用，已将待执行计划恢复为待确认状态。请重连后再次点击“开始实施”。\n\n" + reconnectErr})
		}
		return goalContinuationFailedStart(userText, &IMAgentResponse{Text: reconnectErr})
	}
	if strings.TrimSpace(remoteCtx.SessionID) == "" {
		h.noteUnexecutedRemoteCodingRequest(userID, requested)
		if _, restored := h.restoreApprovedCodingPlanAsPending(userID); restored {
			return goalContinuationFailedStart(userText, &IMAgentResponse{Text: "远程 SSH 会话不可用，已将待执行计划恢复为待确认状态。请重连后再次点击“开始实施”。"})
		}
		return goalContinuationFailedStart(userText, &IMAgentResponse{Text: remoteTaskLabel("远程编程无法启动：缺少 SSH 会话。请先连接远程服务器。", "远程维护无法启动：缺少 SSH 会话。请先连接远程服务器。")})
	}
	if remoteCtx.ProjectDir == "" {
		remoteCtx.ProjectDir = "."
	}
	if remoteCtx.WorkDir == "" {
		remoteCtx.WorkDir = remoteCtx.ProjectDir
	}

	if loopCtx != nil && loopCtx.IsCancelled() {
		return &IMAgentResponse{Text: remoteTaskLabel("远程编程任务已取消", "远程维护任务已取消")}
	}
	// After SSH is healthy: register before planning so guide-launch mid-plan
	// lands in pendingInjection. Plan-approve pause cleans up via defer.
	if loopCtx == nil {
		loopCtx = NewLoopContext("template-remote-coding-subagent", h.getMaclawAgentMaxIterations(), h.client)
		defer func() {
			loopCtx.Cancel()
			loopCtx.Done()
		}()
		ensureLoopCtxUserID(loopCtx, userID)
	}
	if resp := h.tryHostClearCodingWorkspace(userID, userText, remoteCtx.ProjectDir, loopCtx, onProgress, onToken, &remoteCtx); resp != nil {
		return resp
	}
	cleanupPureCodingRuntime = h.beginPureCodingRuntime(loopCtx, userID, userText)
	sessionMem := h.getStickyCodingWorkbenchMemory(userID)
	// Remote may not have local AGENTS.md; still try project dir if mirrored locally.
	// Hooks also load from the local task project path (.maclaw/hooks.json), not the SSH tree.
	localHooksPath := strings.TrimSpace(sessionMem.ProjectPath)
	if p := localHooksPath; p != "" {
		h.ensureStickyProjectInstructions(userID, p)
		sessionMem = h.getStickyCodingWorkbenchMemory(userID)
	}
	hooks := loadCodingWorkbenchHooks(localHooksPath)

	var tasks []*v2.TaskItem
	var planMarkdown string
	var planned bool
	var planOutline []*v2.TaskItem
	planStepTotal := 0
	resumeIncompletePlan := false
	repoMaintDirect := false
	recordUserText := sessionRoundCodingTask(userText)
	if next, stop := h.prepareCodingPlanDialogue(userID, userText, remoteCtx.ProjectDir, codingTurnAllowsUserPlan(loopCtx) && !remoteCtx.Maintenance, onProgress, onToken); stop != nil {
		return stop
	} else if next != userText && strings.TrimSpace(next) != "" {
		userText = next
		recordUserText = sessionRoundCodingTask(userText)
		sessionMem = h.getStickyCodingWorkbenchMemory(userID)
	}
	decisionForRecord := func() codingRequestDecision {
		if decision, ok := normalizeCodingRequestDecision(codingRequestDecision{
			Kind:       remoteCtx.RequestKind,
			NeedsPlan:  remoteCtx.RequestNeedsPlan,
			Acceptance: remoteCtx.OperationalAcceptance,
		}); ok {
			return decision
		}
		return h.resolveCodingRequestDecision(userID, recordUserText)
	}
	var decision codingRequestDecision
	tookApprovedPlan := false
	if codingTurnAllowsUserPlan(loopCtx) && !isGoalSystemContinuation(userText) && !isSessionRoundContinuation(userText) {
		if approved, ok := h.takeStickyApprovedCodingPlan(userID); ok {
			tookApprovedPlan = true
			tasks = approved.Tasks
			planMarkdown = approved.Markdown
			planned = len(tasks) >= codingWorkbenchPlanMinTasks
			if s := strings.TrimSpace(approved.UserText); s != "" {
				recordUserText = s
				userText = s
			}
			decision = approvedCodingPlanDecision()
			h.persistCodingWorkbenchPlans(userID, formatCodingExecutionPlanMarkdown(recordUserText, tasks, codingPlanMarkdownBanners(planMarkdown)), "")
			h.setStickyCodingStepStatuses(userID, codingWorkbenchStepsFromTasks(tasks, codingStepPending))
		}
	}
	if !tookApprovedPlan {
		if directTasks, directDecision, direct := applyCodingRepoMaintDirectTurn(loopCtx, recordUserText); direct {
			repoMaintDirect = true
			tasks = directTasks
			decision = directDecision
			planned = false
			planMarkdown = ""
			resumeIncompletePlan = false
			if prePlan := runCodingWorkbenchHookPhase(localHooksPath, hooks, "pre_plan"); prePlan.Report != "" {
				log.Printf("[coding-hooks] remote pre_plan: %s", truncateRunesV2(prePlan.Report, 200))
			}
		} else {
			if strings.HasPrefix(strings.TrimSpace(userText), codingPlanApproveExecuteMarker) {
				userText = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(userText), codingPlanApproveExecuteMarker))
				recordUserText = userText
			}
			attachCodingWorkRoot(&sessionMem, remoteCtx.ProjectDir)
			resumeIncompletePlan = codingWorkbenchShouldResumeIncompletePlan(userText, sessionMem)
			if isGoalSystemContinuation(recordUserText) {
				// Goal continuation keeps the checklist and does not start a displayed round.
				resumeIncompletePlan = false
				h.setStickyCodingRequirementRestatement(userID, "")
				sessionMem.RequirementRestatement = ""
				decision = codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: false}
			} else if resumeIncompletePlan {
				if len(sessionMem.StepStatuses) > 0 {
					h.codingBeginDisplayedStepRound(userID)
				}
				decision = codingRequestDecision{Kind: codingRequestImplementation, NeedsPlan: true}
				log.Printf("[coding-plan] continue resumes incomplete remote plan user=%s", userID)
			} else {
				decision = forceWorkspaceClearCodingDecision(recordUserText, decisionForRecord())
				if got := h.publishCodingRequestUnderstanding(userID, recordUserText, sessionMem, decision, onToken); got != "" {
					sessionMem = h.getStickyCodingWorkbenchMemory(userID)
					attachCodingWorkRoot(&sessionMem, remoteCtx.ProjectDir)
				}
				if got := h.refineCodingRequestUnderstanding(userID, recordUserText, sessionMem, decision); got != "" {
					sessionMem = h.getStickyCodingWorkbenchMemory(userID)
					attachCodingWorkRoot(&sessionMem, remoteCtx.ProjectDir)
				}
				if !remoteCtx.Maintenance {
					if upgraded := applyCodingSessionImplementationPosture(decision, sessionMem); upgraded.Kind != decision.Kind {
						log.Printf("[coding-plan] remote session already wrote files; keep read/write implementation")
						decision = upgraded
					}
				}
			}
			if prePlan := runCodingWorkbenchHookPhase(localHooksPath, hooks, "pre_plan"); prePlan.Report != "" {
				log.Printf("[coding-hooks] remote pre_plan: %s", truncateRunesV2(prePlan.Report, 200))
			}
			tasks, planMarkdown, planned = h.resolveCodingWorkbenchTasksWithDecision(userID, userText, remoteCtx.ProjectDir, sessionMem, decision, onProgress, onToken)
			if msg := h.takeCodingExecRetryError(userID); msg != "" {
				return &IMAgentResponse{Text: msg, Error: msg}
			}
			if planned && !resumeIncompletePlan {
				if _, hasPending := h.loadStickyPendingCodingPlan(userID); hasPending {
					text := formatPendingPlanApprovalText(planMarkdown, len(tasks))
					if onToken != nil {
						onToken("\n\n" + text)
					}
					return &IMAgentResponse{Text: joinCodingUnderstandingAndBody(sessionMem.RequirementRestatement, text), Actions: codingPlanApproveActions()}
				}
			}
		}
	}
	if planned {
		sessionMem = h.getStickyCodingWorkbenchMemory(userID)
	}
	if len(tasks) == 0 {
		if resumeIncompletePlan {
			return h.codingChildReviewHoldResponse(userID)
		}
		tasks = []*v2.TaskItem{newCodingUserTaskItem(1, recordUserText)}
		planned = false
	}
	planOutline = tasks
	planStepTotal = len(tasks)
	if resumeIncompletePlan {
		planOutline, planStepTotal = codingPlanOutlineForPrompt(sessionMem, tasks)
		if goal := codingPlanResumeGoal(requested, sessionMem); goal != "" {
			userText = goal
		}
		sessionMem.LastSummary = codingPlanResumeStopNote()
	} else {
		// A host wave carries a continuation header. The step prompt and the
		// decision below use the task the wave repeats, not that header.
		userText = recordUserText
		if sessionWave {
			// Prompt-only: the previous round's failure summary is host
			// accounting, not the state of the work.
			sessionMem.LastSummary = codingContinuationResumeNote()
		}
	}
	// Same continuation-chain budget as the local runner: writer, reviewer,
	// and compile-repair roots per step, plus retry slack, so a remote
	// multi-step plan cannot mint an unbounded turn chain either.
	if h.app != nil {
		h.app.armDesktopCodingContinuationBudget(userID, len(tasks))
	}
	// Planning already consumed this decision. Copy it onto the remote context
	// after maintenance and the session write-contract have been applied.
	decisionText := userText
	if resumeIncompletePlan {
		// userText is now the original goal. A goal that mentions clearing a
		// directory must not turn "继续" into a workspace wipe.
		decisionText = requested
	}
	decision = forceWorkspaceClearCodingDecision(decisionText, decision)
	remoteCtx.RequestKind = decision.Kind
	remoteCtx.RequestNeedsPlan = decision.NeedsPlan
	remoteCtx.OperationalAcceptance = decision.Acceptance
	remoteReviewContext := h.takeCodingPendingReviewContext(userID)

	buildRemoteTaskText := func(step *v2.TaskItem, stepIdx, stepTotal int) string {
		outline := planOutline
		if len(outline) == 0 {
			outline = tasks
		}
		total := planStepTotal
		if total < 1 {
			total = stepTotal
		}
		sessionPlan := sessionMem.SessionPlan
		lastSummary := sessionMem.LastSummary
		if repoMaintDirect {
			sessionPlan = ""
			lastSummary = ""
		}
		text := buildRemoteCodingPlanStepText(
			step,
			stepIdx,
			total,
			planned,
			userText,
			outline,
			sessionMem.TurnCount,
			sessionPlan,
			lastSummary,
			sessionMem.FilesModified,
			sessionMem.FilesCreated,
		)
		if !planned && !resumeIncompletePlan && !repoMaintDirect {
			text = prependCodingRequestUnderstanding(text, sessionMem.RequirementRestatement)
		}
		if note := codingSessionWriteContractContext(remoteCtx.RequestKind, sessionMem); note != "" {
			text += "\n\n" + note
		}
		if remoteReviewContext != "" {
			text += "\n\n" + remoteReviewContext
		}
		return text
	}

	log.Printf("[workflow-v2] pure remote coding: user=%s session=%s project=%s task=%q sticky_turn=%d planned=%v steps=%d acceptance=%s",
		userID, remoteCtx.SessionID, remoteCtx.ProjectDir, truncateUserRequestDisplay(userText, 80), sessionMem.TurnCount, planned, len(tasks), remoteCtx.OperationalAcceptance)
	if planned {
		memSteps := h.getStickyCodingWorkbenchMemory(userID).StepStatuses
		if len(memSteps) == 0 {
			memSteps = codingWorkbenchStepsFromTasks(tasks, codingStepPending)
		}
		if checklist := formatCodingStepsChecklist(memSteps); checklist != "" {
			log.Printf("[workflow-v2] remote coding plan armed:\n%s", checklist)
		}
	}

	cfg := h.codingLLMConfigForSession(userID)
	httpClient := h.client
	runner := remoteCodingTemplateRunner
	if runner == nil {
		runner = defaultRemoteCodingTemplateRunner
	}

	var result *RemoteCodingSubAgentResult
	var turnFilesModified, turnFilesCreated []string
	totalTools, totalIters := 0, 0
	totalInTok, totalOutTok, lastInTok, lastOutTok := 0, 0, 0, 0
	totalCost := 0.0
	var runResults []v2.TaskRunResult
	for i, step := range tasks {
		if step == nil {
			continue
		}
		if loopCtx != nil && loopCtx.IsCancelled() {
			break
		}
		h.recordOrchestratedCodingStepStatus(planned, userID, step.Index, codingStepRunning, "")
		if preStepRes := runCodingWorkbenchHookPhase(localHooksPath, hooks, "pre_step"); preStepRes.Report != "" || preStepRes.Failed {
			if preStepRes.Report != "" {
				log.Printf("[coding-hooks] remote pre_step T%d: %s", step.Index, truncateRunesV2(preStepRes.Report, 160))
			}
			if codingHookShouldAbort(hooks, preStepRes) {
				sum := "pre_step hook failed (fail_on_error)\n" + preStepRes.Report
				h.recordOrchestratedCodingStepStatus(planned, userID, step.Index, codingStepFailed, sum)
				result = &RemoteCodingSubAgentResult{Status: "failed", Error: "pre_step hook failed", Summary: sum}
				runResults = append(runResults, remoteCodingStepToRunResult(step, result))
				h.skipRemainingOrchestratedCodingSteps(planned, userID, step.Index, "skipped: prior step failed")
				break
			}
		}
		stepIdx := i + 1
		if step.Index > 0 {
			stepIdx = step.Index
		}
		taskText := buildRemoteTaskText(step, stepIdx, len(tasks))

		// Remote write isolation is only for implementation turns. A simple
		// run/build/demo task must execute in the chosen project directly: an
		// isolated copy would add SSH writes and can hide its generated build
		// output from the user without improving safety.
		stepRemoteCtx := remoteCtx
		var isolate *remoteCodingIsolate
		wtMode := h.getStickyCodingWorktreeMode(userID)
		// Resume drops dependencies that already passed so the runner will not
		// skip the step. Auto isolation treats "no deps" as a fresh parallel
		// step and would copy the remote tree again. Stay on the main tree.
		isolatePlanned := planned && !resumeIncompletePlan
		if remoteCtx.RequestKind == codingRequestImplementation &&
			shouldUseRemoteCodingIsolate(wtMode, isolatePlanned, step.Title, step.Description, step.DependsOn) {
			allowCopy := normalizeCodingWorktreeMode(wtMode) == codingWorktreeModeAlways
			iso, isoErr := createRemoteCodingIsolate(h, remoteCtx.SessionID, remoteCtx.ProjectDir, step.Index, allowCopy, step.Files)
			if isoErr != nil {
				if remoteIsolateCreationMustFailClosed(wtMode) {
					sum := fmt.Sprintf("remote isolated workspace creation failed; always mode will not write the primary remote workspace: %v", isoErr)
					log.Printf("[remote-isolate] T%d %s", step.Index, sum)
					h.recordOrchestratedCodingStepStatus(planned, userID, step.Index, codingStepFailed, sum)
					result = &RemoteCodingSubAgentResult{Status: "failed", Error: "remote isolated workspace unavailable", Summary: sum}
					runResults = append(runResults, remoteCodingStepToRunResult(step, result))
					h.skipRemainingOrchestratedCodingSteps(planned, userID, step.Index, "skipped: remote isolation unavailable")
					break
				}
				log.Printf("[remote-isolate] T%d create failed: %v — using main remote dir (auto mode, serial execution)", step.Index, isoErr)
				if onProgress != nil {
					onProgress(fmt.Sprintf("T%d 远程隔离目录创建失败；auto 模式按串行策略使用主目录: %v", step.Index, isoErr))
				}
			} else if iso != nil {
				isolate = iso
				stepRemoteCtx.ProjectDir = iso.IsolateDir
				stepRemoteCtx.WorkDir = iso.IsolateDir
				if onProgress != nil {
					onProgress(fmt.Sprintf("T%d 在远程隔离目录执行: %s", step.Index, iso.IsolateDir))
				}
			}
		}

		stepResult := runner(h, cfg, httpClient, stepRemoteCtx, loopCtx, taskText, onProgress, wrapCodingAgentReasoningToken(onToken))
		if isolate != nil {
			if stepResult != nil && stepResult.Status == "success" {
				if mergeSum, mergeErr := isolate.mergeBack(h, step.Files); mergeErr != nil {
					log.Printf("[remote-isolate] T%d merge failed: %v", step.Index, mergeErr)
					h.storeStickyCodingConflict(userID, codingWorkbenchConflict{
						StepIndex:   step.Index,
						Path:        isolate.IsolateDir,
						MainProject: remoteCtx.ProjectDir,
						Files:       append([]string(nil), isolate.DeclaredWrites...),
						Error:       mergeErr.Error(),
						Kind:        "remote_isolate",
					})
					// Local project path (task root) for hooks.json — not remote isolate dir.
					h.fireCodingOnConflictHook(userID, "")
					log.Printf("[remote-isolate] T%d merge failed: %v; use /worktree conflicts or /worktree discard", step.Index, mergeErr)
					stepResult.Status = "failed"
					stepResult.Error = mergeErr.Error()
					// keep isolate for inspection
				} else {
					if mergeSum != "" {
						log.Printf("[remote-isolate] T%d %s", step.Index, mergeSum)
					}
					isolate.cleanup(h)
				}
			} else {
				isolate.cleanup(h)
			}
		}
		// Attachments only on first remote step.
		if loopCtx != nil && len(loopCtx.CodingAttachments) > 0 {
			loopCtx.CodingAttachments = nil
		}

		if stepResult != nil {
			result = stepResult
			turnFilesModified = append(turnFilesModified, stepResult.FilesModified...)
			turnFilesCreated = append(turnFilesCreated, stepResult.FilesCreated...)
			totalTools += stepResult.ToolCalls
			totalIters += stepResult.Iterations
			totalInTok += stepResult.InputTokens
			totalOutTok += stepResult.OutputTokens
			totalCost += stepResult.EstCostRMB
			if stepResult.LastPromptTokens > 0 {
				lastInTok = stepResult.LastPromptTokens
			}
			if stepResult.LastCompletionTokens > 0 {
				lastOutTok = stepResult.LastCompletionTokens
			}
			if stepResult.RouteModel != "" || stepResult.RouteSource != "" {
				h.recordStickyCodingRoute(userID, stepResult.RouteModel, stepResult.RouteSource, stepResult.RouteTask, stepResult.RouteReason)
			}
			stepStatus, sum, childID := remoteCodingStickyStep(stepResult)
			// Remote step verification gate (parity with local pure-coding).
			if stepResult.Status == "success" && planned &&
				stepNeedsVerifyGateForTask(step, planStepTotal) {
				preV := runCodingWorkbenchHookPhase(localHooksPath, hooks, "pre_verify")
				if preV.Report != "" {
					log.Printf("[coding-hooks] remote pre_verify T%d: %s", step.Index, truncateRunesV2(preV.Report, 160))
				}
				if codingHookShouldAbort(hooks, preV) {
					stepStatus = codingStepVerifyFail
					stepResult.Status = "failed"
					gateSum := "pre_verify hook failed (fail_on_error)\n" + preV.Report
					if sum != "" {
						sum = sum + "\n\n" + gateSum
					} else {
						sum = gateSum
					}
					stepResult.Summary = sum
					h.recordOrchestratedCodingStepChild(planned, userID, step.Index, stepStatus, sum, childID)
					setRemotePlanLastSummary(&sessionMem, planned, step.Index, step.Title, "verify_failed", sum)
					runResults = append(runResults, remoteCodingStepToRunResult(step, stepResult))
					_ = runCodingWorkbenchHookPhase(localHooksPath, hooks, "post_step")
					h.skipRemainingOrchestratedCodingSteps(planned, userID, step.Index, "skipped: prior step failed")
					break
				}
				taskFiles := append(append([]string{}, turnFilesModified...), turnFilesCreated...)
				ok, vcmd, vout, skipped := runCodingWorkbenchRemoteStepVerifyForTask(h, remoteCtx.SessionID, remoteCtx.ProjectDir, taskFiles)
				repairNote := ""
				if !skipped && !ok && verifyLogHasCompilerDiagnostic(vout) {
					outcome, usage := runRemoteStepCompileRepair(nil, loopCtx, cfg, httpClient, h, remoteCtx, runner, remoteCtx.ProjectDir, taskFiles, step.Index, vcmd, vout, wrapCodingAgentReasoningToken(onToken), onProgress)
					if outcome.Cancelled || outcome.Attempted {
						stepResult.FilesModified = append(stepResult.FilesModified, outcome.Modified...)
						stepResult.FilesCreated = append(stepResult.FilesCreated, outcome.Created...)
						turnFilesModified = append(turnFilesModified, outcome.Modified...)
						turnFilesCreated = append(turnFilesCreated, outcome.Created...)
						stepResult.Iterations += usage.Iterations
						stepResult.ToolCalls += usage.ToolCalls
						stepResult.InputTokens += usage.InputTokens
						stepResult.OutputTokens += usage.OutputTokens
						stepResult.EstCostRMB += usage.Cost
						if usage.LastPrompt > 0 {
							stepResult.LastPromptTokens = usage.LastPrompt
						}
						if usage.LastCompletion > 0 {
							stepResult.LastCompletionTokens = usage.LastCompletion
						}
						totalTools += usage.ToolCalls
						totalIters += usage.Iterations
						totalInTok += usage.InputTokens
						totalOutTok += usage.OutputTokens
						totalCost += usage.Cost
						if usage.LastPrompt > 0 {
							lastInTok = usage.LastPrompt
						}
						if usage.LastCompletion > 0 {
							lastOutTok = usage.LastCompletion
						}
					}
					if outcome.Cancelled {
						stepResult.Status = "cancelled"
						stepResult.Error = "cancelled"
						// Same row as a runner cancel. codingStepSkipped is
						// closed, so 继续 would pass over this step.
						stepStatus = codingRunnerSkipStickyStatus(stepResult.Error)
						h.recordOrchestratedCodingStepChild(planned, userID, step.Index, stepStatus, "cancelled", childID)
						runResults = append(runResults, remoteCodingStepToRunResult(step, stepResult))
						_ = runCodingWorkbenchHookPhase(localHooksPath, hooks, "post_step")
						break
					}
					if outcome.Attempted {
						ok, vcmd, vout = outcome.OK, outcome.Cmd, outcome.Output
						skipped = false
						repairNote = outcome.Note
					}
				}
				gateSum := codingWorkbenchStepGateSummary(ok, vcmd, vout, skipped)
				if repairNote != "" {
					gateSum = repairNote + "\n" + gateSum
				}
				if !skipped {
					if ok {
						log.Printf("[workflow-v2] T%d remote step verify passed: %s", step.Index, vcmd)
					} else {
						if excerpt := stepVerifyDiagnosticExcerpt(vout, 600); excerpt != "" {
							log.Printf("[workflow-v2] T%d remote step verify failed: %s — %s", step.Index, vcmd, excerpt)
						} else {
							log.Printf("[workflow-v2] T%d remote step verify failed: %s", step.Index, vcmd)
						}
					}
					if postV := runCodingWorkbenchHookPhase(localHooksPath, hooks, "post_verify"); postV.Report != "" {
						log.Printf("[coding-hooks] remote post_verify T%d: %s", step.Index, truncateRunesV2(postV.Report, 160))
					}
					if !ok {
						stepStatus = codingStepVerifyFail
						stepResult.Status = "failed"
						stepResult.Error = formatStepVerifyFailureError(vcmd, vout)
						if sum != "" {
							sum = sum + "\n\n" + gateSum
						} else {
							sum = gateSum
						}
						stepResult.Summary = sum
						h.updateStickyCodingStepVerify(userID, step.Index, vcmd, false, gateSum)
						setRemotePlanLastSummary(&sessionMem, planned, step.Index, step.Title, "verify_failed", sum)
						runResults = append(runResults, remoteCodingStepToRunResult(step, stepResult))
						_ = runCodingWorkbenchHookPhase(localHooksPath, hooks, "post_step")
						h.skipRemainingOrchestratedCodingSteps(planned, userID, step.Index, "skipped: prior step failed")
						break
					}
					h.updateStickyCodingStepVerify(userID, step.Index, vcmd, true, gateSum)
					if sum != "" {
						sum = sum + "\n\n" + gateSum
					} else {
						sum = gateSum
					}
				} else {
					if strings.TrimSpace(vout) != "" {
						if sum != "" {
							sum = sum + "\n\n" + gateSum
						} else {
							sum = gateSum
						}
						stepResult.Summary = sum
					}
					h.recordOrchestratedCodingStepChild(planned, userID, step.Index, stepStatus, sum, childID)
				}
			} else {
				h.recordOrchestratedCodingStepChild(planned, userID, step.Index, stepStatus, sum, childID)
			}
			_ = runCodingWorkbenchHookPhase(localHooksPath, hooks, "post_step")
			stepResult.Summary = sum
			if sum != "" {
				setRemotePlanLastSummary(&sessionMem, planned, step.Index, step.Title, stepResult.Status, sum)
			}
			runResults = append(runResults, remoteCodingStepToRunResult(step, stepResult))
			// Sequential plans stop on a real failure. An iteration cap ends
			// this round too, but the later steps are still open.
			if stepResult.Status != "success" {
				// A cancel leaves the tail pending. interrupt records those
				// rows as interrupted. A prior-step skip would count them done.
				if reason := remoteCodingDependentsAfterStop(stepResult.Status, stepResult.Error); reason != "" {
					h.skipRemainingOrchestratedCodingSteps(planned, userID, step.Index, reason)
				}
				break
			}
		} else {
			h.recordOrchestratedCodingStepStatus(planned, userID, step.Index, codingStepFailed, "nil result")
			runResults = append(runResults, remoteCodingStepToRunResult(step, nil))
			_ = runCodingWorkbenchHookPhase(localHooksPath, hooks, "post_step")
			h.skipRemainingOrchestratedCodingSteps(planned, userID, step.Index, "skipped: prior step failed")
			break
		}
	}

	applyRemoteCodingTurnFileAudit(result, turnFilesModified, turnFilesCreated)
	if remoteCodingTurnNeedsInterrupt(loopCtx != nil && loopCtx.IsCancelled(), result) {
		h.interruptOpenCodingSteps(userID)
	}
	h.recordStickyCodingUsage(userID, totalInTok, lastInTok, totalOutTok, lastOutTok, totalCost)
	if postTurn := runCodingWorkbenchHookPhase(localHooksPath, hooks, "post_turn"); postTurn.Report != "" {
		log.Printf("[coding-hooks] remote post_turn: %s", truncateRunesV2(postTurn.Report, 200))
	}
	memAfter := h.getStickyCodingWorkbenchMemory(userID)
	runResults = appendCodingWorkbenchSkippedResults(runResults, tasks, memAfter.StepStatuses)
	cancelled := (loopCtx != nil && loopCtx.IsCancelled()) || codingResultsCancelled(runResults)
	if result == nil && len(runResults) == 0 {
		note := ""
		if pending := h.pendingSteerInjectionNote(userID); pending != "" {
			note = "\n\n" + pending
		}
		if cancelled {
			return &IMAgentResponse{Text: formatCodingAgentUserFinish(nil, true) + note}
		}
		return goalContinuationFailedStart(userText, &IMAgentResponse{Text: remoteTaskLabel("远程编程执行失败：RemoteCodingSubAgent 没有返回结果。", "远程维护执行失败：未收到执行结果。") + note})
	}
	passedSteps, failedSteps, skippedSteps, blockedSteps := countCodingWorkbenchStepOutcomes(memAfter.StepStatuses)
	totalSteps := codingPlanReportedStepTotal(planned, len(tasks), len(memAfter.StepStatuses))
	resultStatus := ""
	if result != nil {
		resultStatus = result.Status
	}
	// Record the turn verdict after the plan counts: a failed step fails the
	// turn even when the remote executor reports success for the last step.
	// Spending the iteration budget is not that failure.
	executorOutcome := codingWorkbenchTurnOutcomeRemote(resultStatus)
	if result != nil && codingLoopIterationExhausted(result.Error) && failedSteps == 0 {
		executorOutcome = ""
	}
	statusText := formatRemoteCodingPlanStatusText(planned, resultStatus, totalSteps, passedSteps, failedSteps, skippedSteps, blockedSteps, remoteCtx.Maintenance)
	log.Printf("[workflow-v2] remote coding complete: %s", statusText)
	// The next round is already queued. Do not close the transcript with a
	// limit notice or a task-error paragraph. A real failure still shows.
	_, continuing := h.continueCodingWorkbenchAfterIterationBudget(loopCtx, userID, userText, runResults, totalTools)
	_, circuitNotice := h.applyCodingStepCircuitBreaker(planned, userID, resumeIncompletePlan, runResults)
	reported := codingWorkbenchResultsForReport(runResults, continuing)
	report := formatCodingWorkbenchUserAnswer(decision.Kind, reported, cancelled)
	if circuitNotice != "" {
		if strings.TrimSpace(report) != "" {
			report = strings.TrimRight(report, "\n") + "\n\n" + circuitNotice
		} else {
			report = circuitNotice
		}
	}
	if result != nil {
		if carry := codingWorkbenchStickyCarry(reported, result.Summary); carry != "" {
			result.Summary = carry
		}
	}
	remoteOutcome := codingWorkbenchTurnOutcomeFromPlan(executorOutcome, failedSteps, cancelled)
	if repoMaintDirect {
		h.writeStickyRemoteCodingTurn(userID, "", result, remoteOutcome, false)
	} else {
		h.recordStickyRemoteCodingTurn(userID, recordUserText, result, remoteOutcome)
	}
	if strings.TrimSpace(report) == "" && !continuing {
		report = codingExecText("No coding steps ran.", "没有运行任何编程步骤。", "沒有執行任何編程步驟。")
	}
	// A round that ended early (failed step, nil result) may never have reached
	// an iteration boundary, leaving the user's mid-run steering queued. Surface
	// it instead of letting the injection sit silently until the next round.
	if note := h.pendingSteerInjectionNote(userID); note != "" {
		report = strings.TrimRight(report, "\n") + "\n\n" + note
	}
	report = codingRoundConclusion(report, codingDisplayedRoundSteps(memAfter.StepStatuses, memAfter.DisplayedStepRound))
	if onToken != nil && strings.TrimSpace(report) != "" && codingAgentFinishNeedsToken(report, nil, runResults, cancelled) {
		onToken("\n\n" + report)
	}
	resp := &IMAgentResponse{
		Text:            report,
		TraceEventCount: codingSubAgentActivityTraceCount(totalTools, totalIters),
	}
	h.setCodingResumeStepOutcomes(resp, resumeIncompletePlan, reported, memAfter.StepStatuses, userID)
	if continuing {
		resp.sessionRoundContinue = true
		resp.ResponseSource = sessionRoundContinuationSource
	}
	if errText := goalContinuationCodingHostError(userText, cancelled, runResults); errText != "" {
		resp.Error = errText
	}
	h.applyCodingUsageToResponse(userID, resp, totalInTok, totalOutTok, totalCost)
	h.applyCodingReviewDispositionsFromResponse(userID, resp, memAfter.TurnCount)
	if memAfter.LastRouteModel != "" {
		resp.RouteModel = memAfter.LastRouteModel
		resp.RouteSource = memAfter.LastRouteSource
		resp.RouteTask = memAfter.LastRouteTask
		resp.RouteReason = memAfter.LastRouteReason
	}
	return resp
}

// remoteIsolateCreationMustFailClosed gives `/worktree mode always` a literal
// meaning: if the requested remote isolation cannot be made, no implementation
// tool is allowed to fall back to the primary remote checkout. Auto mode stays
// serial and may use its primary-directory fallback.
func remoteIsolateCreationMustFailClosed(mode string) bool {
	return normalizeCodingWorktreeMode(mode) == codingWorktreeModeAlways
}

// recoverStickyRemoteCodingSSHSession creates a fresh managed SSH session when
// the sticky session ID is no longer present. It intentionally uses only
// persisted non-secret coordinates and any configured key/agent auth; a missing
// password must be supplied through the normal connection UI instead of being
// stored in a workbench file.
func (h *IMMessageHandler) recoverStickyRemoteCodingSSHSession(userID string, remoteCtx remoteCodingTemplateContext) (remoteCodingTemplateContext, string) {
	if h == nil || strings.TrimSpace(remoteCtx.SessionID) == "" {
		return remoteCtx, ""
	}
	// A managed record can outlive its underlying connection. Treat terminal
	// states like a missing session so the normal recovery path can create a
	// fresh connection rather than sending the approved plan into a dead PTY.
	if h.sshSessionAlive(remoteCtx.SessionID) {
		return remoteCtx, ""
	}

	mem := h.getStickyCodingWorkbenchMemory(userID)
	// Only recover a session that actually belongs to this persisted sticky
	// workbench. Ad-hoc/template contexts may intentionally supply a session ID
	// through a test or an external runtime and must retain their existing
	// execution path instead of being replaced with a reconnect prompt.
	if mem.Kind != "remote" || strings.TrimSpace(mem.RemoteSessionID) != strings.TrimSpace(remoteCtx.SessionID) {
		return remoteCtx, ""
	}
	host := strings.TrimSpace(mem.RemoteHost)
	user := strings.TrimSpace(mem.RemoteUser)
	port := mem.RemotePort
	if host == "" || user == "" {
		return remoteCtx, fmt.Sprintf("远程 SSH 会话 %s 已失效，且没有可用于自动重建的主机信息。请重新连接后继续。", remoteCtx.SessionID)
	}
	if port <= 0 || port >= 65536 {
		port = 22
	}

	// Same pin policy as prepare. A recovery that omitted capture created an
	// unpinned session, and the next prepare refused to adopt it and dialed again.
	label := ""
	keyPath := ""
	authMethod := ""
	pin := ""
	for _, entry := range h.loadSSHHosts() {
		entryPort := entry.Port
		if entryPort <= 0 {
			entryPort = 22
		}
		if strings.EqualFold(strings.TrimSpace(entry.Host), host) && strings.EqualFold(strings.TrimSpace(entry.User), user) && entryPort == port {
			label = strings.TrimSpace(entry.Label)
			authMethod = strings.TrimSpace(entry.AuthMethod)
			keyPath = strings.TrimSpace(entry.KeyPath)
			pin = strings.TrimSpace(entry.HostKeyFingerprint)
			break
		}
	}
	connectResult := h.sshConnect(stickyRecoverySSHConnectArgs(user, host, port, label, keyPath, authMethod, pin))
	newSessionID := extractSSHSessionIDFromConnectResult(connectResult)
	if newSessionID == "" {
		return remoteCtx, fmt.Sprintf("远程 SSH 会话 %s 已失效，已尝试自动新建 %s@%s:%d，但未能建立连接。请在远程连接面板重新认证后继续。\n\n%s", remoteCtx.SessionID, user, host, port, truncateRunesV2(connectResult, 500))
	}

	oldSessionID := remoteCtx.SessionID
	remoteCtx.SessionID = newSessionID
	h.bindStickyRemoteCodingContext(userID, remoteCtx, host, user, port)
	log.Printf("[workflow-v2] recreated missing sticky SSH session old=%s new=%s host=%s", oldSessionID, newSessionID, fmt.Sprintf("%s@%s:%d", user, host, port))
	return remoteCtx, ""
}

// codingSubAgentActivityTraceCount maps SubAgent work into IMAgentResponse.TraceEventCount
// so goal-continuation no-tool suppression treats pure coding turns as active work.
func codingSubAgentActivityTraceCount(toolCalls, iterations int) int {
	if toolCalls > 0 {
		return toolCalls
	}
	if iterations > 0 {
		return iterations
	}
	return 0
}

type remoteCodingTemplateRunnerFunc func(*IMMessageHandler, corelib.MaclawLLMConfig, *http.Client, remoteCodingTemplateContext, *LoopContext, string, func(string), func(string)) *RemoteCodingSubAgentResult

var remoteCodingTemplateRunner remoteCodingTemplateRunnerFunc

func defaultRemoteCodingTemplateRunner(h *IMMessageHandler, cfg corelib.MaclawLLMConfig, httpClient *http.Client, remoteCtx remoteCodingTemplateContext, loopCtx *LoopContext, userText string, onProgress func(string), onToken func(string)) *RemoteCodingSubAgentResult {
	subAgent := NewRemoteCodingSubAgent(h, cfg, httpClient, remoteCtx.SessionID, remoteCtx.WorkDir, remoteCtx.ProjectDir, loopCtx)
	subAgent.requestKind = remoteCtx.RequestKind
	subAgent.operationalAcceptance = remoteCtx.OperationalAcceptance
	subAgent.maintenance = remoteCtx.Maintenance
	// The preview is a code-change affordance. Keep it out of simple remote
	// inquiry/run/build turns: they may read files to locate an artifact, but
	// force-opening a diff-like panel would incorrectly suggest source changes.
	subAgent.SetSourcePreviewEnabled(remoteCodingShouldEnableSourcePreview(remoteCtx.RequestKind))
	// Wire approval BEFORE SetCallbacks so we never briefly install a
	// prompt-everything state that could race with the first tool call.
	// Input-box "完全控制" (full) skips path + high-risk prompts.
	if h != nil && h.app != nil {
		globalFull := h.app.isSubAgentFullAccessGranted()
		userID := ""
		if loopCtx != nil {
			userID = loopCtx.UserID
		}
		fullAccess := h.stickyCodingEffectiveFullAccess(userID, globalFull)
		subAgent.SetHighRiskApprovalCallback(buildRemoteHighRiskApprovalCallback(h, loopCtx, onProgress, remoteCtx.Maintenance), fullAccess)
		// When not already full, overlay sticky path trust / high-risk / allow_dir.
		if !fullAccess && subAgent.highRiskApproval != nil && userID != "" {
			h.applyStickyRemoteCodingPermissions(userID, subAgent.highRiskApproval)
		}
		subAgent.SetKnowledgeStores(h.app.ensureCodingKnowledgeStore(), getAutoRecallStoreForApp(h.app, false))
		subAgent.SetMemoryStore(h.currentMemoryStore())
	}
	// SetCallbacks after approval config: highRiskApprovalExplicit blocks overwrite.
	subAgent.SetCallbacks(wrapCodingAgentReasoningToken(onToken), onProgress)
	return subAgent.ExecuteTask(userText, "")
}

func remoteCodingShouldEnableSourcePreview(kind codingRequestKind) bool {
	return kind == codingRequestImplementation
}

// codingWorkbenchShouldUseWorktree centralizes the request-kind boundary for
// local pure-coding turns. Operational/inquiry requests execute in the selected
// project; only implementation turns may receive write isolation.
func codingWorkbenchShouldUseWorktree(kind codingRequestKind, mode string, planned bool, title, description string, maxParallel, waveSize int, dependsOn []int) bool {
	return kind == codingRequestImplementation &&
		shouldUseCodingWorktree(mode, planned, title, description, maxParallel, waveSize, dependsOn)
}

const codingWorkbenchParallelWriterLimit = 2

func codingWorkbenchMaxParallel(kind codingRequestKind, planned bool, worktreeMode string) int {
	if kind != codingRequestImplementation || !planned || normalizeCodingWorktreeMode(worktreeMode) == codingWorktreeModeOff {
		return 1
	}
	return codingWorkbenchParallelWriterLimit
}

// codingWorkbenchCanRunParallelWaveForSurface gates parallel writer waves on
// the dispatch surface before the declaration checks run. The verified
// desktop surface executes on a single active relation chain: concurrent
// writers would consume and rotate the same task handle, failing each other
// closed mid-plan, so waves are serialized there instead of starting work
// that cannot finish.
func codingWorkbenchCanRunParallelWaveForSurface(userID string, kind codingRequestKind, planned bool, worktreeMode, projectPath string, wave []*v2.TaskItem) bool {
	if isDesktopCodingOwner(userID) {
		return false
	}
	return codingWorkbenchCanRunParallelWriterWave(kind, planned, worktreeMode, projectPath, wave)
}

// codingWorkbenchCanRunParallelWriterWave verifies the planner-provided
// declaration before a TaskRunner goroutine is launched. Files is untrusted
// model output: malformed, empty, read-only, unknown, overlapping, or
// non-isolated work is serialized. Worktree creation is checked separately in
// the callback and likewise must never fall back to a shared write workspace.
func codingWorkbenchCanRunParallelWriterWave(kind codingRequestKind, planned bool, worktreeMode, projectPath string, wave []*v2.TaskItem) bool {
	if kind != codingRequestImplementation || !planned || len(wave) < 2 || len(wave) > codingWorkbenchParallelWriterLimit || normalizeCodingWorktreeMode(worktreeMode) == codingWorktreeModeOff {
		return false
	}
	sets := make([]codingruntime.WriteSet, 0, len(wave))
	for _, task := range wave {
		if task == nil || isCodingPlanExploreOnlyStep(task.Title, task.Description) || len(task.Files) == 0 {
			return false
		}
		set, err := codingruntime.NormalizeWriteSet(codingruntime.WriteScope{Mode: "local", ProjectRef: projectPath}, task.Files)
		if err != nil || set.Unknown {
			return false
		}
		for _, prior := range sets {
			if codingruntime.CanAdmitParallelWriters(prior, set, true, true, true).Conflicts {
				return false
			}
		}
		sets = append(sets, set)
	}
	return true
}

// callLightweightLLM makes a quick non-streaming LLM call for lightweight
// workflow classification helpers.
func (h *IMMessageHandler) callLightweightLLM(cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec int) string {
	// Three attempts let the error-class policy enforce its own caps: auth,
	// quota, permission, cancelled and unknown still stop after one try,
	// network/timeout after two, and rate_limit/server_busy after three
	// (backoff 1s then 4s).
	return h.callLightweightLLMWithAttempts(cfg, systemPrompt, userText, timeoutSec, 3)
}

// callLightweightLLMOnce is for latency-sensitive routing decisions. A failed
// classifier safely falls back to the conservative implementation posture, so
// retrying it only makes simple turns feel mechanically slow.
func (h *IMMessageHandler) callLightweightLLMOnce(cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec int) string {
	return h.callLightweightLLMWithAttemptsCtx(context.Background(), cfg, systemPrompt, userText, timeoutSec, 1)
}

func (h *IMMessageHandler) callLightweightLLMOnceWithContext(baseCtx context.Context, cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec int) string {
	return h.callLightweightLLMWithAttemptsCtx(baseCtx, cfg, systemPrompt, userText, timeoutSec, 1)
}

func (h *IMMessageHandler) callLightweightLLMOnceWithContextUsage(baseCtx context.Context, cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec int) (string, codingLLMUsageTotals) {
	return h.callLightweightLLMWithAttemptsCtxUsage(baseCtx, cfg, systemPrompt, userText, timeoutSec, 1)
}

func (h *IMMessageHandler) callLightweightLLMWithAttempts(cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec, maxAttempts int) string {
	return h.callLightweightLLMWithAttemptsCtx(context.Background(), cfg, systemPrompt, userText, timeoutSec, maxAttempts)
}

func (h *IMMessageHandler) callLightweightLLMWithAttemptsCtx(baseCtx context.Context, cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec, maxAttempts int) string {
	content, _ := h.callLightweightLLMWithAttemptsCtxUsage(baseCtx, cfg, systemPrompt, userText, timeoutSec, maxAttempts)
	return content
}

// callLightweightLLMWithAttemptsCtxUsage is callLightweightLLMWithAttemptsCtx
// plus the provider-reported usage of every successful response attempt.
func (h *IMMessageHandler) callLightweightLLMWithAttemptsCtxUsage(baseCtx context.Context, cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec, maxAttempts int) (string, codingLLMUsageTotals) {
	var totals codingLLMUsageTotals
	if h == nil || h.client == nil {
		return "", totals
	}
	messages := []interface{}{
		map[string]string{"role": "system", "content": systemPrompt},
		map[string]string{"role": "user", "content": userText},
	}

	if maxAttempts < 1 {
		maxAttempts = 1
	}
	// An empty/nil response is not an error class, so keep its retry budget at
	// one retry even when the caller allows three classified attempts.
	contentRetryLimit := maxAttempts
	if contentRetryLimit > 2 {
		contentRetryLimit = 2
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		ctx := baseCtx
		if ctx == nil {
			ctx = context.Background()
		}
		if _, ok := llm.RequestTraceFromContext(ctx); !ok {
			ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "workflow-v2-lightweight"})
		}
		resp, err := doSimpleLLMRequest(ctx, cfg, messages, h.client, time.Duration(timeoutSec)*time.Second)
		if err != nil {
			class := llm.ClassifyLLMError(err)
			limit := llm.LLMErrorAttemptLimit(class)
			if limit > maxAttempts {
				limit = maxAttempts
			}
			log.Printf("[workflow-v2] callLightweightLLM: attempt %d/%d class=%s failed: %v", attempt, limit, class, err)
			if attempt < limit {
				if !sleepLightweightRetry(ctx, llm.LLMErrorBackoff(class, attempt)) {
					return "", totals
				}
				continue
			}
			return "", totals
		}
		if resp == nil {
			if attempt < contentRetryLimit {
				if !sleepLightweightRetry(ctx, 2*time.Second) {
					return "", totals
				}
				continue
			}
			return "", totals
		}
		totals.add(cfg, resp.Usage)
		content := strings.TrimSpace(resp.Content)
		if content == "" && attempt < contentRetryLimit {
			// Model returned empty content — retry once.
			if !sleepLightweightRetry(ctx, 2*time.Second) {
				return "", totals
			}
			continue
		}
		return content, totals
	}
	return "", totals
}

// callLightweightLLMWithAttemptsCtxUsageHard is the review-trigger variant of
// callLightweightLLMWithAttemptsCtxUsage that uses a hard wall-clock budget:
// the per-attempt context carries the timeout and the request runs with
// AwaitResponse + YieldSlotOnPreempt, so a schedule-slot release or preemption
// does not let an abandoned backend read keep spending tokens. It returns the
// stop reason (see codingagent.ReviewStopReason*) so the ledger records why a
// call produced no verdict instead of a silent timeout.
func (h *IMMessageHandler) callLightweightLLMWithAttemptsCtxUsageHard(baseCtx context.Context, cfg corelib.MaclawLLMConfig, systemPrompt, userText string, timeoutSec, maxAttempts int) (string, codingLLMUsageTotals, string) {
	var totals codingLLMUsageTotals
	if h == nil || h.client == nil {
		return "", totals, "unavailable"
	}
	messages := []interface{}{
		map[string]string{"role": "system", "content": systemPrompt},
		map[string]string{"role": "user", "content": userText},
	}
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	contentRetryLimit := maxAttempts
	if contentRetryLimit > 2 {
		contentRetryLimit = 2
	}
	stopReason := ""
	classify := func(ctxErr, err error) string {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctxErr, context.DeadlineExceeded) {
			return "timeout"
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctxErr, context.Canceled) {
			return "cancelled"
		}
		if isLLMBudgetFiredError(err) {
			return "timeout"
		}
		return "upstream_error"
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		ctx := baseCtx
		if ctx == nil {
			ctx = context.Background()
		}
		if _, ok := llm.RequestTraceFromContext(ctx); !ok {
			ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "workflow-v2-lightweight"})
		}
		attemptCtx := ctx
		cancel := func() {}
		if timeoutSec > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		}
		resp, err := doSimpleLLMRequestWithOptions(attemptCtx, cfg, messages, h.client, time.Duration(timeoutSec)*time.Second, simpleLLMRequestOptions{
			AwaitResponse:      true,
			YieldSlotOnPreempt: true,
		})
		ctxErr := attemptCtx.Err()
		cancel()
		if err != nil {
			stopReason = classify(ctxErr, err)
			// A cancelled parent or a hard timeout ends the call: retrying
			// after the wall clock or a user stop would only burn more time.
			// "timeout" is this call's own wall clock (attemptCtx deadline,
			// the request budget, or a fired shared LLM budget) — retrying it
			// would turn the documented 20s/45s/120s cap into a multiple of
			// itself instead of honoring it.
			if stopReason == "cancelled" || errors.Is(ctx.Err(), context.Canceled) {
				return "", totals, "cancelled"
			}
			if stopReason == "timeout" {
				return "", totals, stopReason
			}
			class := llm.ClassifyLLMError(err)
			limit := llm.LLMErrorAttemptLimit(class)
			if limit > maxAttempts {
				limit = maxAttempts
			}
			log.Printf("[workflow-v2] callLightweightLLMHard: attempt %d/%d class=%s stop=%s failed: %v", attempt, limit, class, stopReason, err)
			if attempt < limit {
				if !sleepLightweightRetry(ctx, llm.LLMErrorBackoff(class, attempt)) {
					return "", totals, "cancelled"
				}
				continue
			}
			return "", totals, stopReason
		}
		if resp == nil {
			stopReason = "empty_response"
			if attempt < contentRetryLimit {
				if !sleepLightweightRetry(ctx, 2*time.Second) {
					return "", totals, "cancelled"
				}
				continue
			}
			return "", totals, stopReason
		}
		totals.add(cfg, resp.Usage)
		content := strings.TrimSpace(resp.Content)
		if content == "" {
			stopReason = "empty_response"
			if attempt < contentRetryLimit {
				if !sleepLightweightRetry(ctx, 2*time.Second) {
					return "", totals, "cancelled"
				}
				continue
			}
			// The provider answered with an empty body on the final allowed
			// attempt: report why no verdict exists instead of an empty reason.
			return "", totals, stopReason
		}
		return content, totals, ""
	}
	return "", totals, stopReason
}

// sleepLightweightRetry waits before a retry and aborts as soon as the caller
// cancels the request context, so a canceled plan or classification call does
// not sit through the 1s/4s backoff window.
func sleepLightweightRetry(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// --- Workflow Confirm Choice (user decides whether to enter workflow) ---

const (
	workflowChoiceCommandPrefix = "__workflow_choice__"
	workflowChoiceComplex       = "complex" // Full SDD / structured workflow
	workflowChoiceSkip          = "skip"    // Not a workflow task, use normal agent loop
	workflowChoiceDirect        = "direct"  // Non-coding direct handling, use normal agent loop
)

// pendingWorkflowChoice stores the original route result while waiting for user choice.
type pendingWorkflowChoice struct {
	Msg         IMUserMessage
	RouteResult *v2.RouteResult
	ChoiceID    string
}

type remoteCodingTemplateContext struct {
	SessionID             string
	WorkDir               string
	ProjectDir            string
	RequestKind           codingRequestKind
	RequestNeedsPlan      bool
	OperationalAcceptance codingOperationalAcceptance
	// Maintenance keeps the user-visible operation intent separate from the
	// shared remote-coding execution engine (including tool activity events).
	Maintenance bool
	// ForceInitialInquiry locks only an entry-point's first auto-sent turn to
	// evidence-only inspection. Later messages are classified normally.
	ForceInitialInquiry bool
}

func scrubActivePhaseSensitiveFormData(state *v2.WorkflowState) bool {
	if state == nil {
		return false
	}
	phase := state.ActivePhase()
	if phase == nil || phase.FormData == nil {
		return false
	}
	sensitiveNames := map[string]bool{}
	if phase.InputSchema != nil {
		collect := func(fields []v2.PhaseInputField) {
			for _, field := range fields {
				if field.Sensitive && strings.TrimSpace(field.Name) != "" {
					sensitiveNames[field.Name] = true
				}
			}
		}
		collect(phase.InputSchema.Fields)
		for _, variant := range phase.InputSchema.Variants {
			collect(variant.Fields)
		}
	}
	changed := false
	for key := range phase.FormData {
		lower := strings.ToLower(strings.TrimSpace(key))
		if sensitiveNames[key] || strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
			delete(phase.FormData, key)
			changed = true
		}
	}
	return changed
}

func (h *IMMessageHandler) hasPendingTemplateSubAgentExecution(userID string) bool {
	if h == nil {
		return false
	}
	if _, pending := h.pendingV2SubAgentExecution.Load(userID); !pending {
		return false
	}
	if _, ok := h.pendingTemplateCodingProjectPath.Load(userID); ok {
		return true
	}
	if _, ok := h.pendingTemplateRemoteCoding.Load(userID); ok {
		return true
	}
	return false
}

func buildWorkflowChoiceCommand(choice, choiceID string) string {
	return workflowChoiceCommandPrefix + " " + choice + " " + choiceID
}

func parseWorkflowChoiceCommand(text string) (choice, choiceID string, ok bool) {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) != 3 || fields[0] != workflowChoiceCommandPrefix {
		return "", "", false
	}
	return fields[1], fields[2], true
}

func inferRemoteProjectDirFromSSHSession(initialCommand string) string {
	cmd := strings.TrimSpace(initialCommand)
	for _, separator := range []string{"&&", ";", "\n"} {
		cmd = strings.ReplaceAll(cmd, separator, "\n")
	}
	for _, part := range strings.Split(cmd, "\n") {
		if dir := remoteProjectDirFromCDCommand(part); dir != "" {
			return dir
		}
	}
	return ""
}

func remoteProjectDirFromCDCommand(commandPart string) string {
	part := strings.TrimSpace(commandPart)
	if part == "cd" || !strings.HasPrefix(part, "cd") {
		return ""
	}
	rest := strings.TrimPrefix(part, "cd")
	if rest == "" || rest == part {
		return ""
	}
	if rest[0] != ' ' && rest[0] != '\t' {
		return ""
	}
	dir := strings.TrimSpace(rest)
	for {
		switch {
		case strings.HasPrefix(dir, "-- "):
			dir = strings.TrimSpace(strings.TrimPrefix(dir, "--"))
		case strings.HasPrefix(dir, "-P "):
			dir = strings.TrimSpace(strings.TrimPrefix(dir, "-P"))
		case strings.HasPrefix(dir, "-L "):
			dir = strings.TrimSpace(strings.TrimPrefix(dir, "-L"))
		default:
			goto parseTarget
		}
	}

parseTarget:
	if dir == "" {
		return ""
	}
	if strings.HasPrefix(dir, "\"") || strings.HasPrefix(dir, "'") {
		quote := dir[:1]
		dir = strings.TrimPrefix(dir, quote)
		if idx := strings.Index(dir, quote); idx >= 0 {
			dir = dir[:idx]
		}
	} else if fields := strings.Fields(dir); len(fields) > 0 {
		dir = fields[0]
	}
	return strings.TrimSpace(dir)
}

// askWorkflowConfirmChoice presents the user with a choice before entering a workflow.
// For coding: full SDD workflow vs skip (pure coding is created via task management).
// For other templates: enter workflow / handle directly.
func (h *IMMessageHandler) askWorkflowConfirmChoice(msg IMUserMessage, result *v2.RouteResult) workflowIMRouteResult {
	choiceID := fmt.Sprintf("wc_%d", time.Now().UnixMilli())

	// Store pending state
	h.pendingWorkflowChoice.Store(msg.UserID, &pendingWorkflowChoice{
		Msg:         msg,
		RouteResult: result,
		ChoiceID:    choiceID,
	})

	var text string
	var actions []IMResponseAction

	if result.WorkflowType == "coding" {
		text = "识别到这可能是一个**编程开发任务**，请选择处理方式：\n\n" +
			"**1. 完整开发流程 SDD（推荐用于中大型项目）**\n" +
			"系统引导完成：需求文档 → 技术设计 → 任务拆分 → 逐任务编码 → 验收\n" +
			"耗时较长，但能显著提升代码质量和可维护性：\n" +
			"• 需求先行，避免返工和需求遗漏\n" +
			"• 架构设计确保模块解耦、接口清晰\n" +
			"• 任务拆分让每个子任务可独立验证，降低集成风险\n" +
			"适合：多模块系统、游戏、完整应用、需要多人协作或长期维护的项目\n\n" +
			"**2. 这不是编程工作流任务**\n" +
			"不走编程工作流；小改动/快速编码请用任务管理中的「纯编程」环境\n" +
			"适合：翻译、整理文档、搜索资料，或已通过任务管理进入纯编程工作台的场景"
		actions = []IMResponseAction{
			{Label: "完整开发流程", Command: buildWorkflowChoiceCommand(workflowChoiceComplex, choiceID), Style: "primary"},
			{Label: "不是编程工作流", Command: buildWorkflowChoiceCommand(workflowChoiceSkip, choiceID), Style: "secondary"},
		}
	} else {
		templateName := result.WorkflowType
		if wf := h.getWorkflowV2(); wf != nil {
			if tmpl := wf.registry.Get(result.WorkflowType); tmpl != nil && tmpl.Name != "" {
				templateName = tmpl.Name
			}
		}

		// When a close runner-up exists, show disambiguation panel with both options.
		if result.RunnerUp != "" {
			runnerUpName := result.RunnerUp
			if wf := h.getWorkflowV2(); wf != nil {
				if tmpl := wf.registry.Get(result.RunnerUp); tmpl != nil && tmpl.Name != "" {
					runnerUpName = tmpl.Name
				}
			}
			text = fmt.Sprintf("识别到多个可能匹配的工作流，请选择：\n\n"+
				"**1. %s**\n"+
				"**2. %s**\n"+
				"**3. 直接处理**（不走工作流）", templateName, runnerUpName)
			// Store runner-up in pending choice for retrieval when user clicks option 2
			actions = []IMResponseAction{
				{Label: fmt.Sprintf("%s", templateName), Command: buildWorkflowChoiceCommand(workflowChoiceComplex, choiceID), Style: "primary"},
				{Label: fmt.Sprintf("%s", runnerUpName), Command: buildWorkflowChoiceCommand("alt_"+result.RunnerUp, choiceID), Style: "secondary"},
				{Label: "直接处理", Command: buildWorkflowChoiceCommand(workflowChoiceDirect, choiceID), Style: "secondary"},
			}
		} else {
			text = fmt.Sprintf("识别到这可能适合使用**%s**工作流，请选择处理方式：\n\n"+
				"**1. 进入%s工作流（推荐）**\n"+
				"系统按阶段引导完成，每个阶段产出结构化文档，完成后再进入下一阶段\n\n"+
				"**2. 直接处理**\n"+
				"不走工作流，当作普通任务由 AI 自由发挥完成", templateName, templateName)
			actions = []IMResponseAction{
				{Label: fmt.Sprintf("进入%s工作流", templateName), Command: buildWorkflowChoiceCommand(workflowChoiceComplex, choiceID), Style: "primary"},
				{Label: "直接处理", Command: buildWorkflowChoiceCommand(workflowChoiceDirect, choiceID), Style: "secondary"},
			}
		}
	}

	log.Printf("[workflow-v2] askWorkflowConfirmChoice: user=%s type=%s choiceID=%s", msg.UserID, result.WorkflowType, choiceID)

	return workflowIMRouteResult{
		Response: &IMAgentResponse{
			Text:    text,
			Actions: actions,
		},
	}
}

// handleCodingComplexityCommand intercepts structured choice commands from button clicks.
// Returns nil if the message is not a choice command.
// Also clears stale pending state when user sends a non-command message.
func (h *IMMessageHandler) handleCodingComplexityCommand(msg IMUserMessage, trimmed string) *workflowIMRouteResult {
	choice, choiceID, ok := parseWorkflowChoiceCommand(trimmed)
	if !ok {
		// Not a choice command — clear any stale pending state so the new message
		// flows through normal routing without interference.
		h.pendingWorkflowChoice.Delete(msg.UserID)
		return nil
	}

	// Consume pending choice
	raw, loaded := h.pendingWorkflowChoice.LoadAndDelete(msg.UserID)
	if !loaded {
		// No pending choice. Check if a workflow is already active for this user
		// (common scenario: user double-clicks the button, first click consumed
		// the pending and started the workflow, second click arrives here).
		if wf := h.getWorkflowV2(); wf != nil && wf.machine != nil {
			if active := wf.machine.GetActive(msg.UserID); active != nil {
				// Workflow is running — re-emit the form if the current phase has one,
				// or return a helpful message pointing the user to the panel.
				if phase := active.ActivePhase(); phase != nil && phase.InputSchema != nil && phase.FormData == nil {
					prefilled := h.prefillWorkflowFormFields(msg.UserID, phase, "")
					h.emitWorkflowV2PhaseForm(msg.UserID, active, phase, prefilled)
					result := workflowIMRouteResult{
						Response: &IMAgentResponse{Text: "请在右侧任务面板填写信息后提交。"},
					}
					return &result
				}
				result := workflowIMRouteResult{
					Response: &IMAgentResponse{Text: "工作流已在进行中，请在右侧面板操作或直接输入内容继续。"},
				}
				return &result
			}
		}
		// Truly stale/expired button click — no active workflow either.
		result := workflowIMRouteResult{
			Response: &IMAgentResponse{Text: "选择已过期，请重新发送任务。"},
		}
		return &result
	}
	pending := raw.(*pendingWorkflowChoice)

	// Validate choiceID matches the stored pending — reject stale button clicks
	// from a previous prompt that was superseded by a new one.
	if pending.ChoiceID != choiceID {
		result := workflowIMRouteResult{
			Response: &IMAgentResponse{Text: "选择已过期，请重新发送任务。"},
		}
		return &result
	}

	switch choice {
	case workflowChoiceComplex:
		// Full SDD workflow (or full structured workflow for non-coding)
		log.Printf("[workflow-v2] user chose: COMPLEX (full workflow) type=%s", pending.RouteResult.WorkflowType)
		result := h.startNewWorkflowV2(pending.Msg, pending.RouteResult)
		return &result

	case workflowChoiceSkip:
		// Not a workflow task — route to normal agent loop with original message.
		// ReplayText tells the entry layer to substitute the button command with
		// the user's original task text for agent loop processing.
		log.Printf("[workflow-v2] user chose: SKIP (normal agent loop)")
		result := workflowIMRouteResult{
			ReplayText: pending.Msg.Text,
		}
		return &result

	case workflowChoiceDirect:
		log.Printf("[workflow-v2] user chose: DIRECT (normal agent loop) type=%s", pending.RouteResult.WorkflowType)
		result := workflowIMRouteResult{
			ReplayText: pending.Msg.Text,
		}
		return &result

	default:
		// Handle alt_<type> choices from disambiguation panel
		if strings.HasPrefix(choice, "alt_") {
			altType := strings.TrimPrefix(choice, "alt_")
			log.Printf("[workflow-v2] user chose: ALT template %s (was %s)", altType, pending.RouteResult.WorkflowType)
			// Override the route result with the user's chosen template
			pending.RouteResult.WorkflowType = altType
			result := h.startNewWorkflowV2(pending.Msg, pending.RouteResult)
			return &result
		}
		// Retired one-shot workflow buttons (coding_subagent / remote_coding_subagent / simple)
		// may still appear in older chat history. Point users at the supported paths.
		if choice == "coding_subagent" || choice == "remote_coding_subagent" || choice == "simple" {
			log.Printf("[workflow-v2] user chose retired template choice %q", choice)
			result := workflowIMRouteResult{
				Response: &IMAgentResponse{Text: "该入口已下线。请用任务管理创建「纯编程」环境，或重新发送任务并选择「完整开发流程」。"},
			}
			return &result
		}
		result := workflowIMRouteResult{
			Response: &IMAgentResponse{Text: "无效选择，请重新发送任务。"},
		}
		return &result
	}
}
