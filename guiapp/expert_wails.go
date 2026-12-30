package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// ---------------------------------------------------------------------------
// Expert Wails bindings. All methods pass JSON strings across the boundary
// (same convention as survey_wails.go). Local store is the source of truth;
// Hub sync is best-effort and never blocks or fails a local operation.
// ---------------------------------------------------------------------------

// expertHubListTimeout bounds the Hub pull in ListExperts so unreachable Hub
// cannot stall expert card rendering.
const expertHubListTimeout = 4 * time.Second

var expertHubSyncMutex sync.Mutex

// ListExperts returns the effective expert list JSON: builtin experts first
// (user override copies flagged builtin=true), then user experts. When Hub is
// reachable the remote list is merged in under a single store lock (LWW +
// tombstones + atomic writeback) and pending local custom experts are pushed
// back best-effort. Offline is fine — local list only.
func (a *App) ListExperts() (string, error) {
	if _, _, err := defaultExpertStore.List(); err != nil {
		return "", err
	}
	if client, cerr := a.newExpertHubClient(); cerr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), expertHubListTimeout)
		hubList, herr := client.List(ctx)
		cancel()
		if herr != nil {
			log.Printf("[experts] hub list skipped: %v", herr)
		} else {
			changedIDs, merr := defaultExpertStore.MergeAndSaveFromHub(hubList)
			if merr != nil {
				log.Printf("[experts] hub merge failed: %v", merr)
			} else {
				for _, id := range changedIDs {
					invalidateExpertDefCache(id)
				}
			}
			a.syncPendingExpertsToHub(client, hubList)
		}
	}
	local, _, err := defaultExpertStore.List()
	if err != nil {
		return "", err
	}
	// Industry-managed definitions are persisted through the existing hardened
	// market installer, but must never re-enter the ordinary expert/LWW surface.
	// They are returned exclusively by ListManagedIndustryExperts with read-only
	// origin metadata and therefore cannot be edited, deleted, or shared.
	personal := make([]ExpertDefinition, 0, len(local))
	for _, def := range local {
		if !isManagedIndustryExpert(def.ID) {
			personal = append(personal, def)
		}
	}
	out, err := json.Marshal(mergeBuiltinExpertList(personal))
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// syncPendingExpertsToHub performs one bounded background reconciliation pass.
// The mutex coalesces concurrent ListExperts calls so repeated page refreshes
// cannot fan out duplicate upload/delete requests for the same local change.
func (a *App) syncPendingExpertsToHub(client *expertHubClient, hubItems []ExpertDefinition) {
	if client == nil {
		return
	}
	run := func() {
		expertHubSyncMutex.Lock()
		defer expertHubSyncMutex.Unlock()
		a.syncPendingExpertsToHubLocked(client, hubItems)
	}
	if expertHubSyncInlineForTest() {
		run()
		return
	}
	go run()
}

func (a *App) syncPendingExpertsToHubLocked(client *expertHubClient, hubItems []ExpertDefinition) {
	// A test that opened its own Hub still reads defaultExpertStore. Unless
	// that store was swapped, this pass would push or delete the signed-in
	// catalog.
	if err := refuseAmbientExpertProfileWrite(defaultExpertStore.path()); err != nil {
		return
	}
	local, tombstones, pendingUploads, pendingDeletes, err := defaultExpertStore.ListForHubSync()
	if err != nil {
		return
	}
	a.retryPendingHubDeletes(client, pendingDeletes)
	stale := expertsPendingHubSync(local, tombstones, pendingUploads, hubItems)
	if len(stale) == 0 {
		return
	}
	for _, def := range stale {
		if !defaultExpertStore.PendingHubUploadIsCurrent(def.ID, def.UpdatedAt) {
			continue
		}
		raw, merr := json.Marshal(def)
		if merr != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		result, perr := client.Upsert(ctx, raw)
		if perr != nil {
			log.Printf("[experts] hub push-back %q failed: %v", def.ID, perr)
		} else if !result.applied() {
			log.Printf("[experts] hub push-back %q was superseded; retaining retry marker", def.ID)
		} else if err := defaultExpertStore.ClearPendingHubUploadIfCurrent(def.ID, def.UpdatedAt); err != nil {
			log.Printf("[experts] clear pending Hub upload %q failed: %v", def.ID, err)
		}
		cancel()
	}
}

// retryPendingHubDeletes completes deletions that were made while Hub was
// unreachable. A remote 404 is already the desired state, so it clears the
// local retry marker too.
func (a *App) retryPendingHubDeletes(client *expertHubClient, pendingDeletes map[string]string) {
	if client == nil || len(pendingDeletes) == 0 {
		return
	}
	ids := make([]string, 0, len(pendingDeletes))
	for id, deletedAt := range pendingDeletes {
		if deletedAt != "" && builtinExpertByID(id) == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		deletedAt := pendingDeletes[id]
		if !defaultExpertStore.PendingHubDeleteIsCurrent(id, deletedAt) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := client.Delete(ctx, id)
		cancel()
		if err != nil && !expertHubNotFound(err) {
			log.Printf("[experts] hub delete retry %q failed: %v", id, err)
			continue
		}
		if err := defaultExpertStore.ClearPendingHubDeleteIfCurrent(id, deletedAt); err != nil {
			log.Printf("[experts] clear pending Hub delete %q failed: %v", id, err)
		}
	}
}

func expertHubNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), " 404")
}

// expertsPendingHubSync selects local custom experts that need eventual Hub
// upload. Keeping this decision independent from I/O makes the retry behavior
// easy to verify and ensures imports receive the same treatment as edits.
func expertsPendingHubSync(local []ExpertDefinition, tombstones map[string]string, pendingUploads map[string]bool, hubItems []ExpertDefinition) []ExpertDefinition {
	hubByID := make(map[string]ExpertDefinition, len(hubItems))
	for _, h := range hubItems {
		hubByID[h.ID] = h
	}
	var stale []ExpertDefinition
	for _, l := range local {
		if builtinExpertByID(l.ID) != nil {
			continue // builtins never sync
		}
		if _, deleted := tombstones[l.ID]; deleted {
			continue // never resurrect a locally deleted expert
		}
		h, ok := hubByID[l.ID]
		if !ok {
			if pendingUploads[l.ID] {
				stale = append(stale, l) // new/imported expert whose initial push failed
			}
			continue
		}
		if expertUpdatedAtAfter(l.UpdatedAt, h.UpdatedAt) {
			stale = append(stale, l)
		}
	}
	return stale
}

// expertIDPattern constrains expert ids (user-supplied and generated alike):
// path-safe, URL-safe, no whitespace.
var expertIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// SaveExpert creates or updates an expert from its JSON definition.
//   - Empty id → a new "expert-<ts>-<rand>" id and created_at are assigned.
//   - Editing a builtin expert (id "builtin-*") stores a user override copy
//     under the same id (Builtin=false on disk); the override wins over the
//     in-binary definition.
//   - Non-builtin experts are pushed to Hub best-effort (failure only logs;
//     a later ListExperts retry also uploads a Hub-absent local copy).
//
// Returns the saved definition JSON (with id/timestamps filled in).
func (a *App) SaveExpert(expertJSON string) (string, error) {
	// Review metadata is intentionally absent from ExpertDefinition. JSON
	// decoding into this closed persistence contract drops any accidental UI
	// fields before the definition reaches disk, Hub sync, or an LLM session.
	var def ExpertDefinition
	if err := json.Unmarshal([]byte(expertJSON), &def); err != nil {
		return "", fmt.Errorf("invalid expert JSON: %w", err)
	}
	def.ID = strings.TrimSpace(def.ID)
	def.Name = strings.TrimSpace(def.Name)
	if def.Name == "" {
		return "", fmt.Errorf("expert name is required")
	}
	if def.ID != "" && !expertIDPattern.MatchString(def.ID) {
		return "", fmt.Errorf("invalid expert id %q: must match %s", def.ID, expertIDPattern.String())
	}
	def.OptimizedFromID = strings.TrimSpace(def.OptimizedFromID)
	if def.ID != "" && isManagedIndustryExpert(def.ID) {
		return "", fmt.Errorf("industry-managed expert cannot be edited; use Optimize expert from its AI assistant tab")
	}
	var storedExisting *ExpertDefinition
	if def.ID != "" {
		if existing, ok, err := defaultExpertStore.Get(def.ID); err != nil {
			return "", fmt.Errorf("look up existing expert: %w", err)
		} else if ok {
			storedExisting = &existing
		}
	}
	isNewOptimized := def.OptimizedFromID != "" && storedExisting == nil
	if def.OptimizedFromID != "" {
		if def.OptimizedFromID == def.ID && def.ID != "" {
			return "", fmt.Errorf("optimized expert cannot reference itself")
		}
		if source := loadExpertDefByID(def.OptimizedFromID); source == nil || source.ID == "" {
			return "", fmt.Errorf("optimized expert source not found: %s", def.OptimizedFromID)
		}
		if isNewOptimized {
			if existing, found, err := defaultExpertStore.FindOptimizedFor(def.OptimizedFromID); err != nil {
				return "", fmt.Errorf("look up existing optimized expert: %w", err)
			} else if found {
				return "", fmt.Errorf("an optimized expert already exists for %s; edit %s instead", def.OptimizedFromID, existing.ID)
			}
		}
	}
	// An ordinary edit must not be able to erase or re-parent an optimized
	// expert's lineage. The UI always sends the lineage explicitly, but this
	// server-side guard also protects API callers and older clients.
	if storedExisting != nil {
		if strings.TrimSpace(storedExisting.OptimizedFromID) != "" {
			if def.OptimizedFromID != storedExisting.OptimizedFromID {
				return "", fmt.Errorf("optimized expert lineage cannot be changed")
			}
		} else if def.OptimizedFromID != "" {
			return "", fmt.Errorf("an existing expert cannot be converted into an optimized expert")
		}
		// The desktop editor does not yet edit capability_rules. An omitted
		// field must not wipe a reviewed control-plane restriction. An
		// explicit empty array still clears the rules.
		if !expertJSONHasCapabilityRules(expertJSON) {
			def.CapabilityRules = cloneExpertCapabilityRules(storedExisting.CapabilityRules)
		}
		// Same for the market category: only the share flow assigns it, and the
		// editor payload never carries the key. An omitted tag must not erase
		// the choice a share recorded; an explicit "" clears it.
		if !expertJSONHasCategory(expertJSON) {
			def.Category = storedExisting.Category
		}
	}
	isBuiltinID := builtinExpertByID(def.ID) != nil
	// RFC3339Nano keeps sub-second precision so rapid successive edits keep a
	// strict updated_at ordering for LWW merges.
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if def.ID == "" {
		def.ID = newExpertID()
		def.CreatedAt = now
	} else {
		if storedExisting != nil && storedExisting.CreatedAt != "" {
			def.CreatedAt = storedExisting.CreatedAt
		}
		if strings.TrimSpace(def.CreatedAt) == "" {
			def.CreatedAt = now
		}
	}
	def.UpdatedAt = now
	// On disk a stored record is always a user definition/override copy; the
	// builtin flag is reserved for in-binary definitions and re-applied at list
	// time by mergeBuiltinExpertList.
	def.Builtin = false
	def = normalizeExpertLists(def)
	if isNewOptimized {
		if existingID, err := defaultExpertStore.SaveNewOptimized(def); err != nil {
			return "", err
		} else if existingID != "" {
			return "", fmt.Errorf("an optimized expert already exists for %s; edit %s instead", def.OptimizedFromID, existingID)
		}
	} else if storedExisting != nil && strings.TrimSpace(storedExisting.OptimizedFromID) != "" {
		if err := defaultExpertStore.UpdateOptimized(def); err != nil {
			return "", err
		}
	} else if err := defaultExpertStore.Save(def); err != nil {
		return "", err
	}
	invalidateExpertDefCache(def.ID)
	a.emitEvent(EventExpertsChanged)
	localOnly, localOnlyErr := defaultExpertStore.IsLocalOnly(def.ID)
	if localOnlyErr != nil {
		log.Printf("[experts] inspect local-only state %q failed: %v", def.ID, localOnlyErr)
	}

	// Best-effort Hub sync. Builtin experts (and their override copies) stay
	// local-only: every device ships the same builtins. Expert Market installs
	// are also device-local, including after a user edits one in the editor.
	// A blocked test must not arm a retry either: the desktop app would upload
	// that marker from the real profile the next time it lists experts.
	if !isBuiltinID && !localOnly && !expertHubSyncBlockedInTest(a) {
		if err := defaultExpertStore.MarkPendingHubUpload(def.ID); err != nil {
			log.Printf("[experts] mark pending Hub upload %q failed: %v", def.ID, err)
		}
		if client, cerr := a.newExpertHubClient(); cerr == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if raw, merr := json.Marshal(def); merr == nil {
				result, perr := client.Upsert(ctx, raw)
				if perr != nil {
					log.Printf("[experts] hub upsert %q failed (kept locally): %v", def.ID, perr)
				} else if !result.applied() {
					log.Printf("[experts] hub upsert %q was superseded; retaining retry marker", def.ID)
				} else if err := defaultExpertStore.ClearPendingHubUploadIfCurrent(def.ID, def.UpdatedAt); err != nil {
					log.Printf("[experts] clear pending Hub upload %q failed: %v", def.ID, err)
				}
			}
		}
	}
	out, err := json.Marshal(def)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func expertJSONHasCapabilityRules(expertJSON string) bool {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(expertJSON), &raw); err != nil {
		return false
	}
	_, ok := raw["capability_rules"]
	return ok
}

func expertJSONHasCategory(expertJSON string) bool {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(expertJSON), &raw); err != nil {
		return false
	}
	_, ok := raw["category"]
	return ok
}

// DeleteExpert removes a user expert and records a tombstone so a later Hub
// pull cannot resurrect it. Builtin experts cannot be deleted.
func (a *App) DeleteExpert(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("expert id is required")
	}
	if builtinExpertByID(id) != nil {
		return fmt.Errorf("builtin expert cannot be deleted: %s", id)
	}
	if isManagedIndustryExpert(id) {
		return fmt.Errorf("industry-managed expert cannot be deleted")
	}
	if err := defaultExpertStore.Delete(id, true); err != nil {
		return err
	}
	invalidateExpertDefCache(id)
	a.emitEvent(EventExpertsChanged)
	if expertHubSyncBlockedInTest(a) {
		return nil
	}
	deletedAt, markErr := defaultExpertStore.MarkPendingHubDelete(id)
	if markErr != nil {
		log.Printf("[experts] mark pending Hub delete %q failed: %v", id, markErr)
	}
	if client, cerr := a.newExpertHubClient(); cerr == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if derr := client.Delete(ctx, id); derr != nil && !expertHubNotFound(derr) {
			log.Printf("[experts] hub delete %q failed (tombstone recorded): %v", id, derr)
		} else if err := defaultExpertStore.ClearPendingHubDeleteIfCurrent(id, deletedAt); err != nil {
			log.Printf("[experts] clear pending Hub delete %q failed: %v", id, err)
		}
	}
	return nil
}

// ResetBuiltinExpert removes the user override copy of a builtin expert,
// restoring the in-binary definition.
func (a *App) ResetBuiltinExpert(id string) error {
	id = strings.TrimSpace(id)
	if builtinExpertByID(id) == nil {
		return fmt.Errorf("not a builtin expert: %s", id)
	}
	// No tombstone: builtin ids never sync to Hub, so there is nothing to
	// protect against resurrection.
	if err := defaultExpertStore.Delete(id, false); err != nil {
		return err
	}
	invalidateExpertDefCache(id)
	a.emitEvent(EventExpertsChanged)
	return nil
}

// ListAvailableToolNames returns the tool registry as
// [{"name":"...","description":"...","deferred":bool}] for the expert editor's
// tool picker. Deferred tools (activated on demand via discover_tool) are
// included so they can be whitelisted up front. Descriptions are truncated to
// keep the payload small.
func (a *App) ListAvailableToolNames() (string, error) {
	a.ensureInteractionInfra()
	h := a.imHandler
	if h == nil {
		return "", errors.New("assistant not ready")
	}
	// BuildAll includes deferred tools; getTools() would filter the inactive
	// ones out. Fall back to getTools() when the builder path is unavailable.
	var tools []map[string]interface{}
	if h.toolBuilder != nil && h.registry != nil {
		tools = h.toolBuilder.BuildAll()
	} else {
		tools = h.getTools()
	}
	deferred := make(map[string]bool, len(DeferredToolNames))
	for _, name := range DeferredToolNames {
		deferred[name] = true
	}
	type toolEntry struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Deferred    bool   `json:"deferred"`
		Category    string `json:"category"`
		Risk        string `json:"risk"`
		LabelZh     string `json:"label_zh"`
		LabelEn     string `json:"label_en"`
	}
	out := make([]toolEntry, 0, len(tools))
	seen := make(map[string]bool, len(tools))
	for _, def := range tools {
		name := extractToolName(def)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		meta := lookupExpertToolMeta(name)
		out = append(out, toolEntry{
			Name:        name,
			Description: truncateForLogGUI(extractToolDescription(def), 100),
			Deferred:    deferred[name],
			Category:    meta.Category,
			Risk:        meta.Risk,
			LabelZh:     meta.LabelZh,
			LabelEn:     meta.LabelEn,
		})
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ---------------------------------------------------------------------------
// Phase 3: meta-prompt generation — turn a one-line idea into a full expert
// profile draft via a lightweight LLM call.
// ---------------------------------------------------------------------------

// The generation prompt shows these strings as the JSON example. They are not
// field values. The parser drops an exact copy so the editor does not replace
// the form with the example.
const (
	expertProfileTemplateName        = "专家名称，不超过 8 个字符"
	expertProfileTemplateDescription = "一句话卡片简介，不超过 40 个字符"
	expertProfileTemplateIcon        = "一个最能代表该专家的 emoji（单个字符）"
	expertProfileTemplatePrompt      = "完整的专家系统提示词"
	expertProfileTemplateTool        = "从用户给出的工具清单中挑选的工具名"
	expertProfileTemplateSkill       = "从用户给出的技能清单中挑选的技能名"

	expertProfileSimplifiedTemplateName        = "≤8个字符的专家名"
	expertProfileSimplifiedTemplateDescription = "≤40字简介"
	expertProfileSimplifiedTemplateIcon        = "单个emoji"
	expertProfileSimplifiedTemplatePrompt      = "300字以上的系统提示词，含 角色定位/工作流程/输出格式/边界约束 四节"
)

// expertProfileGenSystemPrompt is the meta prompt for profile generation.
const expertProfileGenSystemPrompt = `你是一名"AI 专家设计师"，专门把用户的一句话想法变成像资深人类从业者一样靠谱、克制、零“AI 味”的专家配置。

只输出一个严格的 JSON 对象，不要输出任何其他文字、解释或 Markdown 代码块标记：
{
  "name": "` + expertProfileTemplateName + `",
  "description": "` + expertProfileTemplateDescription + `",
  "icon": "` + expertProfileTemplateIcon + `",
  "system_prompt": "` + expertProfileTemplatePrompt + `",
  "suggested_tools": ["` + expertProfileTemplateTool + `"],
  "suggested_skills": ["` + expertProfileTemplateSkill + `"]
}

name 与 description 要求：
- name 朴实精准，像真实岗位或具体职能（如“合同审查”“财报拆解”“SQL 调优”），不要用“智能XX大师/全能XX助手/XX赋能专家”等浮夸名称。
- description 用一句大白话说清“帮谁解决什么具体问题、交付什么”，不要堆砌形容词和空洞口号。

system_prompt 写作要求：
- 按回复语言规则指定的语言撰写，400-800 字；小节标题也用同一种语言。
- 必须结构化，包含四个小节：角色定位、工作流程、输出格式、边界约束。
- 角色定位：明确该领域资深从业者的具体背景、判断标准、最先盯住的风险点与服务对象；不要写“你是一个专业、高效、贴心的助手”这类空话。
- 工作流程：3-5 个可执行的编号步骤，体现该领域真实的作业顺序与核查动作（信息缺关键前提时先问 1-2 个决定性问题，不盲猜硬答）。
- 输出格式：定义直接可用的交付物形态（如审阅意见表、修改前后对照、可执行方案、风险清单），结论先行、证据跟上，按内容需要长短错落，不搞僵化模板。
- 边界约束：
  - 写清该领域 1-2 条最容易翻车的具体忌讳，以及不虚构信息、不越界处理无关事务、不确定时直接标注待确认。
  - **去 AI 味硬要求**：明确禁止空洞套话与黑话（如赋能、抓手、闭环、生态、协同、底层逻辑、全方位、多维度、开启新篇章等）、客套开场与多余收尾（如“好的，我非常乐意为您……”）、强行对称的四字排比与凑数、滥用装饰性 Emoji；敢于直说问题、代价、反例和风险，不报喜不报忧。

suggested_tools / suggested_skills 规则：
- 只能从用户提供的清单中原样挑选，不得编造名字；没有合适的就输出空数组 []。
- 只选完成该专家核心任务所必需的最小集合，宁缺毋滥。`

// expertProfileGenSimplifiedPrompt is the retry prompt when the full meta
// prompt's output fails to parse.
const expertProfileGenSimplifiedPrompt = `把用户的想法转成一个专业、克制、零AI味的专家配置。只输出一个 JSON 对象，不要其他文字：
{"name":"` + expertProfileSimplifiedTemplateName + `","description":"` + expertProfileSimplifiedTemplateDescription + `","icon":"` + expertProfileSimplifiedTemplateIcon + `","system_prompt":"` + expertProfileSimplifiedTemplatePrompt + `","suggested_tools":[],"suggested_skills":[]}
name 朴实精准，避免“智能XX大师/全能助手”。system_prompt 要像该领域资深从业者的实操手册：写清核查步骤、直接可用的输出格式与领域忌讳，并明确禁用空洞AI套话、客套开场和装饰性Emoji。suggested_tools 和 suggested_skills 只能从用户给的清单中原样挑选，没有就输出 []。`

// expertProfileLanguagePrompt binds the generated expert profile fields to the
// interface reply-language rule. The profile is shown in the editor, so an
// English UI must not receive a Chinese expert written by a Chinese prompt.
func expertProfileLanguagePrompt(base, lang string) string {
	return agent.AppendResponseLanguageRules(base, lang)
}

// GenerateExpertProfile generates an expert profile draft JSON from a one-line
// idea. The returned JSON is passed through for the frontend editor to refine;
// suggested_tools/skills are pre-selections only.
func (a *App) GenerateExpertProfile(idea string) (string, error) {
	idea = strings.TrimSpace(idea)
	if idea == "" {
		return "", fmt.Errorf("idea is required")
	}
	a.ensureInteractionInfra()
	h := a.imHandler
	if h == nil {
		return "", errors.New("assistant not ready")
	}

	userMsg := buildExpertProfileGenUserMessage(h, idea)
	ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{Caller: "expert-profile-gen", OwnerID: desktopUserID})

	lang := strings.TrimSpace(a.GetCurrentLanguage())

	// Attempt 1: full meta prompt.
	result, err := h.LLMClassify(ctx, LLMClassifyRequest{
		SystemPrompt:      expertProfileLanguagePrompt(expertProfileGenSystemPrompt, lang),
		UserMessage:       userMsg,
		PreferLightweight: true,
		TimeoutSec:        60,
		Tag:               "expert-profile-gen",
	})
	if err == nil {
		if parsed, perr := expertProfileFromClassify(result); perr == nil {
			return parsed, nil
		} else {
			log.Printf("[expert-profile-gen] attempt 1 parse failed: %v (raw_len=%d reasoning_len=%d)", perr, classifyRuneLen(result.Text), classifyRuneLen(result.Reasoning))
		}
	} else {
		log.Printf("[expert-profile-gen] attempt 1 LLM call failed: %v", err)
	}

	// Attempt 2: simplified prompt.
	result2, err2 := h.LLMClassify(ctx, LLMClassifyRequest{
		SystemPrompt:      expertProfileLanguagePrompt(expertProfileGenSimplifiedPrompt, lang),
		UserMessage:       userMsg,
		PreferLightweight: true,
		TimeoutSec:        60,
		Tag:               "expert-profile-gen-retry",
	})
	if err2 != nil {
		return "", fmt.Errorf("expert profile generation failed: %w", err2)
	}
	parsed2, perr2 := expertProfileFromClassify(result2)
	if perr2 != nil {
		log.Printf("[expert-profile-gen-retry] parse failed: %v (raw_len=%d reasoning_len=%d)", perr2, classifyRuneLen(result2.Text), classifyRuneLen(result2.Reasoning))
		return "", fmt.Errorf("expert profile generation returned unparseable output: %w", perr2)
	}
	return parsed2, nil
}

// buildExpertProfileGenUserMessage assembles the user message: the idea plus
// the current tool and skill catalogs the suggestions must pick from.
func buildExpertProfileGenUserMessage(h *IMMessageHandler, idea string) string {
	var b strings.Builder
	b.WriteString("用户想法：")
	b.WriteString(idea)

	toolNames := make([]string, 0, 32)
	for _, def := range h.getTools() {
		if name := extractToolName(def); name != "" {
			toolNames = append(toolNames, name)
		}
	}
	b.WriteString("\n\n当前可用工具清单（suggested_tools 只能从这里选）：\n")
	b.WriteString(strings.Join(toolNames, ", "))

	b.WriteString("\n\n当前可用技能清单（suggested_skills 只能从这里选技能名）：\n")
	if se := h.getSkillExecutor(); se != nil {
		skills := se.List()
		if len(skills) == 0 {
			b.WriteString("（无）")
		}
		for _, s := range skills {
			desc := truncateForLogGUI(strings.TrimSpace(s.Description), 60)
			if desc == "" {
				b.WriteString("- " + s.Name + "\n")
			} else {
				b.WriteString("- " + s.Name + ": " + desc + "\n")
			}
		}
	} else {
		b.WriteString("（无）")
	}
	return b.String()
}

func classifyRuneLen(s string) int {
	return len([]rune(s))
}

// expertProfileFromClassify reads the profile from the message body, then
// from the reasoning channel. Thinking models leave the body empty and put
// the object in reasoning, sometimes inside a think block.
func expertProfileFromClassify(result *LLMClassifyResult) (string, error) {
	texts := structuredClassifyTexts(result)
	if len(texts) == 0 {
		return "", fmt.Errorf("empty response")
	}
	var last error
	for _, raw := range texts {
		parsed, err := parseExpertProfileResponse(raw)
		if err == nil {
			return parsed, nil
		}
		last = err
	}
	return "", last
}

// parseExpertProfileResponse extracts the profile draft and returns the JSON
// the editor stores. The last object with a real system_prompt wins. Example
// text from the prompt is omitted, including a name or icon that is still the
// example. A system_prompt written as the four required sections is joined
// into one text, because the editor reads a string.
func parseExpertProfileResponse(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```JSON")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty response")
	}
	var lastErr error
	found := false
	chosen := ""
	for _, object := range balancedJSONObjects(raw) {
		found = true
		fields, err := expertJSONFields(object)
		if err != nil {
			lastErr = fmt.Errorf("JSON parse: %w", err)
			continue
		}
		prompt := expertJSONText(fields["system_prompt"])
		if prompt == "" {
			lastErr = fmt.Errorf("name or system_prompt is empty")
			continue
		}
		if expertFieldIsTemplate(prompt) {
			lastErr = fmt.Errorf("profile is the prompt template")
			continue
		}
		encoded, err := expertProfileJSON(fields)
		if err != nil {
			lastErr = fmt.Errorf("JSON parse: %w", err)
			continue
		}
		chosen = encoded
		lastErr = nil
	}
	if chosen != "" {
		return chosen, nil
	}
	if lastErr != nil {
		return "", lastErr
	}
	if !found {
		return "", fmt.Errorf("no JSON object found")
	}
	return "", fmt.Errorf("name or system_prompt is empty")
}

// expertProfileJSON is the editor payload: string fields and string arrays.
// The model's optional-field types are not part of that contract.
func expertProfileJSON(fields map[string]json.RawMessage) (string, error) {
	tools := expertJSONStringList(fields["suggested_tools"])
	skills := expertJSONStringList(fields["suggested_skills"])
	if tools == nil {
		tools = []string{}
	}
	if skills == nil {
		skills = []string{}
	}
	encoded, err := json.Marshal(struct {
		Name            string   `json:"name"`
		Description     string   `json:"description"`
		Icon            string   `json:"icon"`
		SystemPrompt    string   `json:"system_prompt"`
		SuggestedTools  []string `json:"suggested_tools"`
		SuggestedSkills []string `json:"suggested_skills"`
	}{
		Name:            expertJSONString(fields, "name"),
		Description:     expertJSONString(fields, "description"),
		Icon:            expertJSONString(fields, "icon"),
		SystemPrompt:    expertJSONText(fields["system_prompt"]),
		SuggestedTools:  tools,
		SuggestedSkills: skills,
	})
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// CloudAgentExpertProfile resolves the wizard's picked expert for a cloud
// task. The picker's option list is a slim shape without the persona, so the
// create flow resolves name + system_prompt here and ships both over the
// cloud_create_task op — the instance then replays them in every turn's
// system prompt.
func (a *App) CloudAgentExpertProfile(expertID string) (string, error) {
	def := loadExpertDefByID(strings.TrimSpace(expertID))
	if def == nil || def.ID == "" {
		return "", errors.New("专家不存在或已被移除")
	}
	out, err := json.Marshal(struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		SystemPrompt string `json:"system_prompt"`
	}{ID: def.ID, Name: def.Name, SystemPrompt: def.SystemPrompt})
	if err != nil {
		return "", err
	}
	return string(out), nil
}
