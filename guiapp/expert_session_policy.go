package guiapp

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/permission"
	"github.com/RapidAI/CodeClaw/corelib/pptx"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// ---------------------------------------------------------------------------
// Expert session policy: resolve an expert persona from a session userID and
// apply its tool/skill allow-lists.
//
// An expert with no task path uses userID "desktop-user:expert:<expertId>".
// A task of that expert uses "desktop-user:expert:<expertId>:task:<path>" so
// one task cannot cancel another by resetting a shared live session. The
// persona swap itself lives in im_system_prompt.go; this file owns the
// reverse lookup plus the allow-list filters.
// ---------------------------------------------------------------------------

// expertSessionUserIDPrefix prefixes expert session userIDs.
const expertSessionUserIDPrefix = desktopUserID + ":expert:"

// expertTaskSessionMark separates the expert id from the task path. Expert
// ids cannot contain ":", so the first mark is unambiguous.
const expertTaskSessionMark = ":task:"

// expertSessionUserID builds the session userID for an expert with no task path.
func expertSessionUserID(expertID string) string {
	return expertSessionUserIDPrefix + strings.TrimSpace(expertID)
}

// canonicalExpertTaskPath is the path segment of an expert task session key.
// Both sides of the desktop use forward slashes, so a Windows bind and the
// frontend key name the same session.
func canonicalExpertTaskPath(projectPath string) string {
	path := normalizeProjectSessionPath(projectPath)
	if path == "" {
		return ""
	}
	return strings.ReplaceAll(path, "\\", "/")
}

// expertTaskSessionUserID is the agent session owned by one expert task.
// An empty path stays on the expert key, which has no task to isolate.
func expertTaskSessionUserID(expertID, projectPath string) string {
	base := expertSessionUserID(expertID)
	path := canonicalExpertTaskPath(projectPath)
	if strings.TrimSpace(expertID) == "" || path == "" {
		return base
	}
	return base + expertTaskSessionMark + path
}

// expertTabSessionID mirrors the frontend expertTabId() (expertTypes.ts):
// expert tab session files (tab_<id>.json) are keyed by this id.
func expertTabSessionID(expertID string) string {
	return "expert-" + strings.TrimSpace(expertID)
}

// expertIDFromUserID extracts the expert id from an expert session userID,
// including a per-task key. Returns "" for non-expert userIDs.
func expertIDFromUserID(userID string) string {
	userID = strings.TrimSpace(userID)
	if !strings.HasPrefix(userID, expertSessionUserIDPrefix) {
		return ""
	}
	rest := strings.TrimSpace(strings.TrimPrefix(userID, expertSessionUserIDPrefix))
	if cut := strings.Index(rest, expertTaskSessionMark); cut >= 0 {
		rest = strings.TrimSpace(rest[:cut])
	}
	return rest
}

// projectPathFromExpertTaskUserID returns the task path stored in a per-task
// expert session key, or "" when the key is not task-scoped.
func projectPathFromExpertTaskUserID(userID string) string {
	userID = strings.TrimSpace(userID)
	if !strings.HasPrefix(userID, expertSessionUserIDPrefix) {
		return ""
	}
	rest := strings.TrimPrefix(userID, expertSessionUserIDPrefix)
	cut := strings.Index(rest, expertTaskSessionMark)
	if cut < 0 {
		return ""
	}
	return normalizeProjectSessionPath(rest[cut+len(expertTaskSessionMark):])
}

// expertDefCacheTTL bounds how long a resolved expert definition is reused.
// Edits invalidate explicitly; the TTL is only a safety net.
const expertDefCacheTTL = 10 * time.Second

// expertDefCacheMaxEntries bounds the per-user/expert cache. A TTL alone lets
// entries from long-gone sessions stay in the map unless the same key is read.
const expertDefCacheMaxEntries = 256

type expertDefCacheEntry struct {
	def       *ExpertDefinition
	expiresAt time.Time
}

var expertDefCache sync.Map           // userID -> expertDefCacheEntry
var assistantBindingByUserID sync.Map // scoped userID -> *assistantBindingTurnScope

func pruneExpertDefCache(now time.Time, keepKey string) {
	expertDefCache.Range(func(key, value any) bool {
		if key == keepKey {
			return true
		}
		entry, ok := value.(expertDefCacheEntry)
		if !ok || !now.Before(entry.expiresAt) {
			expertDefCache.Delete(key)
		}
		return true
	})
	live := 0
	expertDefCache.Range(func(_, _ any) bool {
		live++
		return true
	})
	for live > expertDefCacheMaxEntries {
		removed := false
		expertDefCache.Range(func(key, _ any) bool {
			if key == keepKey {
				return true
			}
			expertDefCache.Delete(key)
			removed = true
			live--
			return false
		})
		if !removed {
			return
		}
	}
}

// assistantBindingTurnScope holds immutable, turn-local binding policy. In
// particular, ExpertDef is resolved before the loop starts. If an administrator
// deletes that expert during a running turn, the rest of the turn retains the
// same restrictive tool/skill policy instead of becoming an unrestricted
// general session after cache invalidation.
type assistantBindingTurnScope struct {
	binding   agent.AssistantBinding
	expertDef *ExpertDefinition
}

// cloneAssistantBinding makes transport-owned binding metadata safe to carry
// into an asynchronous follow-up. The policy must never borrow mutable slices
// from the inbound message or allow a synthetic command to mutate its parent.
func cloneAssistantBinding(binding *agent.AssistantBinding) *agent.AssistantBinding {
	if binding == nil {
		return nil
	}
	clone := *binding
	clone.DocumentDirectories = append([]string(nil), binding.DocumentDirectories...)
	clone.AllowedDirectories = append([]string(nil), binding.AllowedDirectories...)
	return &clone
}

// prepareAssistantBindingTurn validates and snapshots a binding without making
// it visible to policy lookups yet. Normal IM turns acquire their per-session
// serialization lock later in the entry path; publishing earlier would let a
// queued same-session turn temporarily replace the active turn's policy.
func prepareAssistantBindingTurn(msg IMUserMessage) (*assistantBindingTurnScope, string) {
	if msg.AssistantBinding == nil || strings.TrimSpace(msg.UserID) == "" {
		return nil, ""
	}
	binding := *cloneAssistantBinding(msg.AssistantBinding)
	scope := assistantBindingTurnScope{binding: binding}
	if strings.EqualFold(strings.TrimSpace(binding.Mode), corelib.LansengerAssistantModeExpert) {
		expertID := strings.TrimSpace(binding.ExpertID)
		if expertID == "" {
			return nil, unavailableAssistantBindingExpertMessage
		}
		scope.expertDef = loadExpertDefByID(expertID)
		if scope.expertDef == nil {
			return nil, unavailableAssistantBindingExpertMessage
		}
	}
	return &scope, ""
}

func activateAssistantBindingForTurn(userID string, scope *assistantBindingTurnScope) func() {
	userID = strings.TrimSpace(userID)
	if scope == nil || userID == "" {
		return func() {}
	}
	// Store the scope pointer rather than the value: a binding contains directory
	// slices and is therefore not comparable. Pointer identity also ensures a
	// stale cleanup can never remove a newer turn's scope.
	assistantBindingByUserID.Store(userID, scope)
	return func() { assistantBindingByUserID.CompareAndDelete(userID, scope) }
}

// bindAssistantForTurn is retained for direct callers and tests. The normal
// IM entry path uses prepare + activate after acquiring session serialization.
func bindAssistantForTurn(msg IMUserMessage) (func(), string) {
	scope, errText := prepareAssistantBindingTurn(msg)
	if errText != "" {
		return func() {}, errText
	}
	return activateAssistantBindingForTurn(msg.UserID, scope), ""
}

func assistantBindingForUserID(userID string) *agent.AssistantBinding {
	if value, ok := assistantBindingByUserID.Load(strings.TrimSpace(userID)); ok {
		if scope, ok := value.(*assistantBindingTurnScope); ok && scope != nil {
			binding := scope.binding
			return &binding
		}
	}
	return nil
}

func assistantBindingExpertDefForUserID(userID string) *ExpertDefinition {
	if value, ok := assistantBindingByUserID.Load(strings.TrimSpace(userID)); ok {
		if scope, ok := value.(*assistantBindingTurnScope); ok && scope != nil {
			return scope.expertDef
		}
	}
	return nil
}

const unavailableAssistantBindingExpertMessage = "绑定的 AI 专家已不可用，请在蓝信机器人设置中重新选择。"

// expertDefForUserID resolves the effective expert definition for a session
// userID (user override copy first, then builtin). Returns nil for non-expert
// sessions. Results are cached briefly to keep prompt/tool hot paths cheap.
func expertDefForUserID(userID string) *ExpertDefinition {
	id := expertIDFromUserID(userID)
	if id == "" {
		if binding := assistantBindingForUserID(userID); binding != nil && strings.EqualFold(binding.Mode, corelib.LansengerAssistantModeExpert) {
			// Binding turns use the definition snapshotted at admission. This is
			// deliberate: it retains restrictions through a concurrent delete.
			return assistantBindingExpertDefForUserID(userID)
		}
	}
	if id == "" {
		return nil
	}
	cacheKey := userID + "\x00" + id
	now := time.Now()
	if v, ok := expertDefCache.Load(cacheKey); ok {
		if entry, ok := v.(expertDefCacheEntry); ok && now.Before(entry.expiresAt) {
			return entry.def
		}
		expertDefCache.Delete(cacheKey)
	}
	def := loadExpertDefByID(id)
	expertDefCache.Store(cacheKey, expertDefCacheEntry{def: def, expiresAt: now.Add(expertDefCacheTTL)})
	pruneExpertDefCache(now, cacheKey)
	return def
}

// invalidateExpertDefCache drops every cached definition for one expert id.
// Cache keys are scoped by session userID so one expert can be used by several
// independent bot profiles. Deleting only the desktop session key would leave
// those profile caches live until their TTL expires.
func invalidateExpertDefCache(expertID string) {
	expertID = strings.TrimSpace(expertID)
	if expertID == "" {
		return
	}
	suffix := "\x00" + expertID
	expertDefCache.Range(func(key, _ interface{}) bool {
		if cacheKey, ok := key.(string); ok && strings.HasSuffix(cacheKey, suffix) {
			expertDefCache.Delete(key)
		}
		return true
	})
}

// loadExpertDefByID reads the store, falling back to the builtin definition.
func loadExpertDefByID(id string) *ExpertDefinition {
	if isManagedIndustryExpert(id) && !isActiveManagedIndustryExpert(id) {
		return nil
	}
	if def, ok, err := defaultExpertStore.Get(id); err == nil && ok {
		cp := def
		return attachLivePPTStyles(&cp)
	} else if err != nil {
		log.Printf("[expert] read store for %q failed: %v", id, err)
	}
	return attachLivePPTStyles(builtinExpertByID(id))
}

// attachLivePPTStyles appends the current built-in and custom style list so a
// stored expert prompt still sees styles created in Settings.
func attachLivePPTStyles(def *ExpertDefinition) *ExpertDefinition {
	if def == nil || !expertUsesPPTStyles(def) {
		return def
	}
	cp := *def
	const marker = "\n\n# 当前可用风格（实时）\n"
	if i := strings.Index(cp.SystemPrompt, marker); i >= 0 {
		cp.SystemPrompt = cp.SystemPrompt[:i]
	}
	cp.SystemPrompt += marker + pptx.FormatDeckStyleCatalog() + "\ntheme 直接填上面的 id 或名称，调用 office(action=\"write_pptx\") 一步套版生成。导入模板的 id 由已存文件填字（列表标有 [导入模板]），并自动填充或插入大纲里的 charts/tables/images 做到图文并茂；无需搜索本地文件、无需调用 manage_template、也不要写 python-pptx 脚本或交给 pptx-gen。\n"
	return &cp
}

func expertUsesPPTStyles(def *ExpertDefinition) bool {
	if def.ID == "builtin-pptx-maker" {
		return true
	}
	for _, skill := range def.Skills {
		if strings.TrimSpace(skill) == "pptx-gen" {
			return true
		}
	}
	return false
}

// expertAlwaysKeptTools are never filtered out of an expert session: without
// ask_user the agent cannot interact, without manage_skill bound skills cannot
// run, and without discover_tool deferred tools stay unreachable.
var expertAlwaysKeptTools = map[string]bool{
	"manage_skill":  true,
	"ask_user":      true,
	"discover_tool": true,
}

// expertToolAllowSet builds the effective tool allow-set for an expert:
// its whitelist plus the always-kept interaction/skill tools.
func expertToolAllowSet(def *ExpertDefinition) map[string]bool {
	allow := make(map[string]bool, len(def.Tools)+len(expertAlwaysKeptTools))
	for _, name := range def.Tools {
		if n := strings.TrimSpace(name); n != "" {
			allow[n] = true
		}
	}
	for name := range expertAlwaysKeptTools {
		allow[name] = true
	}
	return allow
}

// expertSkillAllowed reports whether a skill name is inside the expert's
// skill allow-list (empty list = all skills allowed).
func expertSkillAllowed(def *ExpertDefinition, skillName string) bool {
	if def == nil || len(def.Skills) == 0 {
		return true
	}
	for _, name := range def.Skills {
		if strings.TrimSpace(name) == skillName {
			return true
		}
	}
	return false
}

// expertToolNameAllowListAppliesToManagedSemantic is false because
// ExpertDefinition.Tools is a legacy function-name list. There is no
// reviewed control-plane name→capability mapping, so a managed turn must
// ignore that list: the model-visible surface comes only from ToolPlanner
// plus CatalogRenderer. The name filter remains for unmigrated legacy loops.
func expertToolNameAllowListAppliesToManagedSemantic() bool {
	return false
}

// filterToolsForExpert applies the expert's tool allow-list. A nil definition
// or an empty Tools list means "all tools" and the input is returned as-is.
// Tool defs without an extractable name are kept (fail-open for unknown shapes).
// Do not call this on a managed semantic surface.
func filterToolsForExpert(tools []map[string]interface{}, def *ExpertDefinition) []map[string]interface{} {
	if def == nil || len(def.Tools) == 0 || len(tools) == 0 {
		return tools
	}
	allow := expertToolAllowSet(def)
	out := make([]map[string]interface{}, 0, len(tools))
	for _, td := range tools {
		name := extractToolName(td)
		if name == "" || allow[name] {
			out = append(out, td)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Execution-layer enforcement. The visibility-layer filters above only hide
// tools from the LLM's tool list; a determined model can still emit a call by
// name. expertToolCallRejectionWithDef is the hard gate evaluated at dispatch
// time (see executeAgentLoopToolCall / executeBonusRoundTool).
// ---------------------------------------------------------------------------

// expertToolCallRejectionWithDef returns a non-empty rejection text when the
// tool call falls outside the expert's allow-lists; "" means allowed.
// Pure function — the def resolution lives in expertToolExecutionRejection.
func expertToolCallRejectionWithDef(def *ExpertDefinition, toolName, argsJSON string) string {
	if def == nil {
		return ""
	}
	toolName = strings.TrimSpace(toolName)
	if len(def.Tools) > 0 && !expertToolAllowSet(def)[toolName] {
		return fmt.Sprintf("[system rejected] 该专家未授权工具 %s，本次调用已被拦截。如需该能力，请在专家设置中将其加入工具白名单。", toolName)
	}
	// manage_skill is always tool-allowed (skills are the expert's execution
	// entry point), so skill gating lives here on the run branch instead.
	if len(def.Skills) > 0 && toolName == "manage_skill" {
		var args struct {
			Action string `json:"action"`
			Name   string `json:"name"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err == nil {
			if strings.EqualFold(strings.TrimSpace(args.Action), "run") {
				if skill := strings.TrimSpace(args.Name); skill != "" && !expertSkillAllowed(def, skill) {
					return fmt.Sprintf("[system rejected] 该专家未授权技能 %s，本次调用已被拦截。如需该技能，请在专家设置中将其加入技能白名单。", skill)
				}
			}
		}
	}
	return ""
}

// expertToolExecutionRejection resolves the expert for userID and evaluates
// the dispatch-time gate. Returns "" for non-expert sessions. This free
// function runs without an App (tests, TUI paths) and therefore performs no
// dual-eval; IMMessageHandler.expertToolExecutionRejection is the production
// entry point that passes the App's permission snapshot.
func expertToolExecutionRejection(userID, toolName, argsJSON string) string {
	return expertToolExecutionRejectionWithSnapshot(userID, toolName, argsJSON, nil)
}

// expertToolExecutionRejectionWithSnapshot evaluates the legacy gate and, when
// snap is non-nil, dual-evaluates the call against the permission snapshot
// (subject = expert id). The comparison is observation-only: the returned
// rejection is always the legacy outcome, never the snapshot's.
func expertToolExecutionRejectionWithSnapshot(userID, toolName, argsJSON string, snap *permission.Snapshot) string {
	def := expertDefForUserID(userID)
	rejection := expertToolCallRejectionWithDef(def, toolName, argsJSON)
	expertGateDualEval(snap, def, toolName, argsJSON, rejection)
	return rejection
}

// expertGateDualEvalMismatchHook mirrors corelib/agent's dualEvalMismatchHook:
// replaceable in tests to capture mismatch reports.
var expertGateDualEvalMismatchHook = func(expertID, tool string, legacyEffect, newEffect permission.Effect, rule *permission.Rule) {
	coretool.RecordPermissionDualEvalMismatch("expert_whitelist", tool, string(legacyEffect), string(newEffect))
	src := ""
	reason := ""
	if rule != nil {
		src = rule.Source
		reason = rule.Reason
	}
	// Field order matches the uniform corelib/agent hook shape; the expert id
	// is appended at the END so base fields stay in the same positions as the
	// other gates' lines.
	log.Printf("[permission-dual-eval] gate=expert_whitelist tool=%q legacy=%s new=%s rule_source=%s reason=%q expert=%q",
		tool, legacyEffect, newEffect, src, reason, expertID)
}

// expertGateDualEval compares the legacy gate outcome with the snapshot's
// subject-scoped decision for the same call. A legacy rejection maps to
// EffectDeny, a legacy pass to EffectAllow. Only CONCRETE snapshot matches
// (dec.Rule != nil) are reported — Decision.Default carries no policy intent
// (notably the untranslatable "non-whitelisted tool" case; see
// expert_permission_rules.go) and must not spam the log. Never changes
// behavior; observation only.
//
// NOTE (skill-level deny unrepresentable): a legacy rejection from the
// skill whitelist (manage_skill run of a non-whitelisted skill) is
// indistinguishable here from a tool-whitelist rejection, and the snapshot
// can only model a tool-level manage_skill allow. The flip slice MUST add
// skill-predicate rule support BEFORE flipping this gate; flip stays BLOCKED
// for experts with a non-empty Skills list (see expert_permission_rules.go
// header).
func expertGateDualEval(snap *permission.Snapshot, def *ExpertDefinition, toolName, argsJSON, legacyRejection string) {
	if snap == nil || def == nil {
		return
	}
	expertID := strings.TrimSpace(def.ID)
	if expertID == "" {
		return
	}
	var args map[string]interface{}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			args = nil
		}
	}
	toolName = strings.TrimSpace(toolName)
	dec := snap.DecideFor(expertID, toolName, permission.BuiltinKind(toolName), args)
	if dec.Rule == nil {
		return
	}
	legacyEffect := permission.EffectAllow
	if legacyRejection != "" {
		legacyEffect = permission.EffectDeny
	}
	if dec.Effect == legacyEffect {
		return
	}
	expertGateDualEvalMismatchHook(expertID, toolName, legacyEffect, dec.Effect, dec.Rule)
}

// expertToolExecutionRejection is the production gate entry point: same
// legacy outcome as the free function, plus dual-eval against the App's
// permission snapshot when one is available. TUI standalone mode (nil app)
// skips dual-eval silently.
func (h *IMMessageHandler) expertToolExecutionRejection(userID, toolName, argsJSON string) string {
	return expertToolExecutionRejectionWithSnapshot(userID, toolName, argsJSON, h.expertGateDualEvalSnapshot())
}

// expertGateDualEvalSnapshot resolves the App's snapshot for the expert gate.
// permissionSnapshot() itself is nil-safe and honors the MACLAW_PERMISSION_DUAL_EVAL
// kill switch, so a nil return here simply disables dual-eval.
func (h *IMMessageHandler) expertGateDualEvalSnapshot() *permission.Snapshot {
	if h == nil || h.app == nil {
		return nil
	}
	return h.app.permissionSnapshot()
}

// filterToolsForExpertUser resolves the expert for userID and filters tools.
func (h *IMMessageHandler) filterToolsForExpertUser(userID string, tools []map[string]interface{}) []map[string]interface{} {
	def := expertDefForUserID(userID)
	if def == nil || len(def.Tools) == 0 {
		return tools
	}
	before := len(tools)
	out := filterToolsForExpert(tools, def)
	if len(out) != before {
		log.Printf("[expert] tool allow-list user=%q expert=%q tools=%d->%d", userID, def.ID, before, len(out))
	}
	return out
}

// filterSkillsForExpert applies the expert's skill allow-list. A nil
// definition or an empty Skills list means "all skills".
func filterSkillsForExpert(skills []NLSkillDefinition, def *ExpertDefinition) []NLSkillDefinition {
	if def == nil || len(def.Skills) == 0 || len(skills) == 0 {
		return skills
	}
	allow := make(map[string]bool, len(def.Skills))
	for _, name := range def.Skills {
		if n := strings.TrimSpace(name); n != "" {
			allow[n] = true
		}
	}
	out := make([]NLSkillDefinition, 0, len(skills))
	for _, s := range skills {
		if allow[s.Name] {
			out = append(out, s)
		}
	}
	return out
}

// filterSkillsForExpertUser resolves the expert for userID and filters skills.
func (h *IMMessageHandler) filterSkillsForExpertUser(userID string, skills []NLSkillDefinition) []NLSkillDefinition {
	def := expertDefForUserID(userID)
	if def == nil || len(def.Skills) == 0 {
		return skills
	}
	before := len(skills)
	out := filterSkillsForExpert(skills, def)
	if len(out) != before {
		log.Printf("[expert] skill allow-list user=%q expert=%q skills=%d->%d", userID, def.ID, before, len(out))
	}
	return out
}
