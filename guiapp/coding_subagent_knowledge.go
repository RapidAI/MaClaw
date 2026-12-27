package guiapp

// coding_subagent_knowledge.go implements knowledge base integration for CodingSubAgent.
//
// Two knowledge stores are consulted:
// 1. Coding Knowledge Store (coding_knowledge.db) — accumulated coding experiences
// 2. General Knowledge Store (knowledge.db) — project documents, API specs, design docs
//
// Both are queried at task start (injected into system prompt) and available
// as read-only tools during execution.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/enterpriseknowledge"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
)

const knowledgeImageDisplayPromptRule = `
## Knowledge image display
- Use knowledge_image_search when the user asks to find, view, show, select, or compare an imported knowledge-base image.
- Its result can contain a [KB_IMAGE:asset_id|data_url] marker. When the user asks to see an image, copy the exact marker unchanged onto its own line in the final response so the chat can render it.
- Never construct a marker yourself and never expose local image paths.
`

// ---------------------------------------------------------------------------
// Knowledge store references on CodingSubAgent
// ---------------------------------------------------------------------------

// SetKnowledgeStores configures the coding experience store and general knowledge store.
// Both are optional — nil stores are gracefully skipped.
func (s *CodingSubAgent) SetKnowledgeStores(codingKB *knowledge.CodingKnowledgeStore, generalKB *knowledge.SQLiteStore) {
	if s == nil {
		return
	}
	s.codingKB = codingKB
	s.generalKB = generalKB
}

// SetMemoryStore configures the shared long-term memory store (memory.db).
// Optional — a nil store is gracefully skipped. Coding agents only get the
// read-only memory_search tool; they can never save, delete, or supersede.
func (s *CodingSubAgent) SetMemoryStore(store *corememory.Store) {
	if s == nil {
		return
	}
	s.memoryStore = store
}

// codingKnowledgeReadOptions scopes the general-knowledge read to the session
// owner. Desktop-owned sessions get the same read visibility a normal chat
// has: the whole desktop library (personal + every project + shared
// libraries) instead of only the active project — projectPath then only boosts
// same-project ranking in scoreSearchResult. A session outside the desktop
// owner (group chats, isolated personas, IM users) keeps the original
// project_path pin: it must not read the desktop owner's personal or
// cross-project knowledge.
func codingKnowledgeReadOptions(opts knowledge.SearchOptions, projectPath, userID string) knowledge.SearchOptions {
	if owner, _ := codingMemoryOwner(userID); owner == desktopUserID {
		opts.OwnerID, opts.OwnerLineage, opts.SearchScope = applyDesktopKnowledgeMembershipRead("", "all")
		opts.UseMembership = true
		opts.IncludeEmptyOwner = false
	} else {
		opts.OwnerID = owner
		opts.OwnerLineage = false
		opts.UseMembership = false
		opts.IncludeEmptyOwner = false
	}
	opts.ProjectPath = strings.TrimSpace(projectPath)
	return opts
}

// codingMemoryOwner resolves the long-term memory owner for a coding-agent
// turn. Desktop-owned sessions (the main chat and project tabs) all belong to
// the same human, so they share the desktopUserID namespace — that is what
// lets a coding task reuse facts the owner saved in ordinary conversations.
// Deliberately isolated personas (expert, ACP, pet companion) and external
// sessions (group chats, IM users) keep their own memory namespace instead of
// borrowing the desktop owner's; strictness mirrors the chat memory isolation
// rules in isIsolatedAssistantSessionUserID. An empty userID (detached or
// test agents) falls back to the desktop identity because the coding
// workbench is a desktop-owner surface.
func codingMemoryOwner(userID string) (owner string, strict bool) {
	userID = strings.TrimSpace(userID)
	switch {
	case isACPAssistantSessionUserID(userID) ||
		isPetCompanionUser(userID) ||
		expertIDFromUserID(userID) != "":
		return userID, true
	case isDesktopCodingOwner(userID) || userID == "":
		return desktopUserID, false
	default:
		return userID, isIsolatedAssistantSessionUserID(userID)
	}
}

type codingKnowledgeRecallContextKey struct{}

// codingKnowledgeRecallSink binds the turn generation at tool-call start. A
// late result from a replaced turn must not append to the new turn.
type codingKnowledgeRecallSink struct {
	loop       *LoopContext
	generation uint64
}

// withCodingKnowledgeRecallContext gives the main-agent knowledge tool a
// turn-scoped place to record which experiences it returned. The value is a
// LoopContext, not a grant: without a delegated runtime task it cannot change
// confidence.
func withCodingKnowledgeRecallContext(ctx context.Context, loop *LoopContext) context.Context {
	if loop == nil {
		return ctx
	}
	return context.WithValue(ctx, codingKnowledgeRecallContextKey{}, codingKnowledgeRecallSink{
		loop:       loop,
		generation: loop.SemanticTurnGeneration(),
	})
}

func codingKnowledgeRecallLoopContext(ctx context.Context) *LoopContext {
	if ctx == nil {
		return nil
	}
	sink, _ := ctx.Value(codingKnowledgeRecallContextKey{}).(codingKnowledgeRecallSink)
	return sink.loop
}

func codingKnowledgeRecallGeneration(ctx context.Context) uint64 {
	if ctx == nil {
		return 0
	}
	sink, _ := ctx.Value(codingKnowledgeRecallContextKey{}).(codingKnowledgeRecallSink)
	return sink.generation
}

// ---------------------------------------------------------------------------
// System prompt injection
// ---------------------------------------------------------------------------

// buildKnowledgePromptSections generates the knowledge-related system prompt
// sections for the SubAgent. Returns empty string if no relevant knowledge found.
func (c *codingSubAgentCallbacks) buildKnowledgePromptSections() string {
	if c == nil || c.subagent == nil {
		return ""
	}
	// Skip knowledge retrieval if already cancelled.
	if c.ShouldStop() {
		return ""
	}

	var b strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	taskQuery := ""
	taskLanguage := ""
	if c.task != nil {
		taskQuery = c.task.Title
		if c.task.Description != "" {
			taskQuery += " " + c.task.Description
		}
		taskLanguage = inferLanguageFromTaskFiles(c.task.Files)
	}
	if taskQuery == "" {
		return ""
	}

	projectPath := c.subagent.projectPath
	taskFiles := []string(nil)
	if c.task != nil {
		taskFiles = c.task.Files
	}
	frameworks := inferCodingFrameworks(projectPath, taskFiles)
	preferredLanguage := ""
	if taskLanguage == "" {
		// High-level tasks often list no source files. The project manifest is
		// still a useful language prior, but only as a ranking hint: guessing a
		// strict language here could hide the other half of a mixed repository.
		preferredLanguage = inferCodingProjectLanguage(projectPath)
	}

	// 1. Coding knowledge (experiences), plus read-only enterprise technical assets.
	var pack knowledge.ContextPackResult
	if c.subagent.codingKB != nil {
		loadPack := func(query string) knowledge.ContextPackResult {
			got, err := c.subagent.codingKB.ContextPackForTask(ctx, knowledge.CodingContextPackOptions{
				Query:             query,
				Language:          taskLanguage,
				PreferredLanguage: preferredLanguage,
				Frameworks:        frameworks,
				ProjectPath:       projectPath,
				MaxItems:          4,
				MaxChars:          1500,
				MaxTokens:         750,
			})
			if err != nil {
				return knowledge.ContextPackResult{}
			}
			c.noteRecalledExperienceIDs(contextPackSourceIDs(got))
			return got
		}
		pack = loadPack(taskQuery)
		// A retry or continuation often carries its only useful failure text in
		// the previous outputs, not in the unchanged task wording. Use that as
		// a fallback query only when the task query found nothing.
		if len(pack.Items) == 0 {
			if fallback := codingKnowledgeFallbackQuery(c.prevOutputs...); fallback != "" {
				pack = loadPack(fallback)
			}
		}
	}
	if c.subagent.handler != nil && c.subagent.handler.app != nil {
		pack = c.subagent.handler.app.mergeEnterpriseCodingPack(ctx, pack, taskQuery, taskLanguage, projectPath, 4)
	}
	appendCodingKnowledgePromptItems(&b, pack.Items)

	// 2. General knowledge (project docs)
	if c.subagent.generalKB != nil {
		b.WriteString(knowledgeImageDisplayPromptRule)
		searchOpts := codingKnowledgeReadOptions(knowledge.SearchOptions{
			Query: taskQuery,
			Limit: 10,
		}, projectPath, c.subagent.taskPermissionOwnerID())
		pack, err := c.subagent.generalKB.ContextPack(knowledgeSearchContext(ctx), knowledge.ContextPackOptions{
			SearchOptions: searchOpts,
			MaxItems:      3,
			MaxChars:      2000,
		})
		if err == nil && len(pack.Items) > 0 {
			b.WriteString("\n## 知识库参考资料（来自通用知识库）\n")
			b.WriteString("以下是与当前任务相关的知识库内容：\n")
			b.WriteString(corememory.WrapUntrustedRecall("knowledge", knowledge.FormatContextPackForLLM(pack)))
		}
	}

	// 3. Long-term memory (conversation-captured common info, read-only).
	b.WriteString(codingMemoryPromptSection(c.subagent.memoryStore, taskQuery, projectPath, c.subagent.taskPermissionOwnerID()))

	return b.String()
}

// codingMemoryPromptSection renders a small auto-recalled long-term memory
// excerpt for the task-start prompt, mirroring the general-knowledge
// ContextPack above. It goes through the same HandleTool recall path as
// memory_search — owner resolved by codingMemoryOwner, dynamic mode, capped
// at three entries — so the injected content matches exactly what the tool
// would return for the same query.
func codingMemoryPromptSection(store *corememory.Store, query, projectPath, userID string) string {
	if store == nil || strings.TrimSpace(query) == "" {
		return ""
	}
	owner, strict := codingMemoryOwner(userID)
	text := corememory.HandleTool(store, map[string]interface{}{
		"action": string(corememory.MemoryToolActionRecall),
		"mode":   "dynamic",
		"query":  query,
		"limit":  3,
	}, corememory.ToolOptions{
		ProjectPath: projectPath,
		OwnerID:     owner,
		StrictOwner: strict,
	})
	text = strings.TrimSpace(text)
	// Only the "Recalled N relevant memories" envelope counts as a hit; the
	// empty and lock-timeout responses carry the same fixed prefixes.
	if !strings.HasPrefix(text, "Recalled ") {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## 长期记忆参考资料\n")
	b.WriteString("以下是本机长期记忆中与当前任务相关的内容（需要更多时用 memory_search 继续查找）：\n")
	b.WriteString(corememory.WrapUntrustedRecall("memory", text))
	return b.String()
}

// ---------------------------------------------------------------------------
// Knowledge search tools (read-only)
// ---------------------------------------------------------------------------

// codingKnowledgeSearchToolDef returns the tool definition for coding_knowledge_search.
func codingKnowledgeSearchToolDef() map[string]interface{} {
	return buildToolDef(
		"coding_knowledge_search",
		"搜索编程经验知识库，获取算法选型、技术方案、常见陷阱等编码经验。当你不确定某个技术决策或遇到不熟悉的模式时使用。",
		map[string]interface{}{
			"query": map[string]interface{}{
				"type":        "string",
				"description": "搜索关键词，描述你想了解的技术问题或决策",
			},
		},
		[]string{"query"},
	)
}

// knowledgeSearchToolDef returns the tool definition for knowledge_search.
func knowledgeSearchToolDef() map[string]interface{} {
	return buildToolDef(
		"knowledge_search",
		"搜索本机知识库，获取已保存的资料、API 文档、接口规范、设计文档和普通会话存入的信息。当你需要了解项目约定、接口细节或查找知识库中已保存的内容时使用。",
		map[string]interface{}{
			"query": map[string]interface{}{
				"type":        "string",
				"description": "搜索关键词，描述你需要的项目信息",
			},
			"limit": map[string]interface{}{
				"type":        "integer",
				"description": "可选的最大返回条数，默认 8，最大 20。",
			},
			"labels": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "可选的来源标签过滤（需同时包含所有指定标签）。",
			},
			"source_kinds": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "可选的来源类型过滤，如 file、url、text、image。",
			},
			"domain": map[string]interface{}{
				"type":        "string",
				"description": "可选的 URL 来源域名过滤。",
			},
			"retrieval": map[string]interface{}{
				"type":        "string",
				"description": "可选检索模式：hybrid（默认）、lexical、semantic。",
			},
		},
		[]string{"query"},
	)
}

// knowledgeSaveToolDef lets coding subagents persist project specifications,
// architecture notes, verified API contracts, or user-requested knowledge into
// the general knowledge base.
func knowledgeSaveToolDef() map[string]interface{} {
	return buildToolDef(
		"knowledge_save",
		"将重要的项目规范、架构结论、接口契约或用户要求沉淀的资料保存到知识库中，便于后续会话和编程任务检索复用。",
		map[string]interface{}{
			"text": map[string]interface{}{
				"type":        "string",
				"description": "要保存的知识正文内容（必填）。",
			},
			"title": map[string]interface{}{
				"type":        "string",
				"description": "可选的知识标题。",
			},
			"labels": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "可选的标签列表，便于后续按标签检索。",
			},
			"topic_hint": map[string]interface{}{
				"type":        "string",
				"description": "可选的主题提示。",
			},
			"save_scope": map[string]interface{}{
				"type":        "string",
				"description": "保存范围：project（默认，关联当前项目）或 personal（个人通用知识库）。",
			},
		},
		[]string{"text"},
	)
}

// knowledgeImageSearchToolDef is the coding subagent variant of the dedicated
// text-to-image route. It returns image evidence only; display remains the
// responsibility of the outer client that owns the image asset store.
func knowledgeImageSearchToolDef() map[string]interface{} {
	return buildToolDef(
		"knowledge_image_search",
		"搜索本机知识库中已导入的图片，基于 OCR 文本、视觉描述、文件名和文档上下文召回。用户要求查找、查看或比较已保存图片时使用。结果可包含安全展示标记；需要展示时原样复制该标记，绝不构造标记或暴露本地路径。",
		map[string]interface{}{
			"query": map[string]interface{}{
				"type":        "string",
				"description": "图片 OCR、描述或上下文的搜索关键词",
			},
			"topic_hint": map[string]interface{}{
				"type":        "string",
				"description": "可选的当前任务主题提示，用于本地重排。",
			},
			"context_terms": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "可选的当前任务或对话术语，用于本地重排。",
			},
			"source_kinds": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "可选的来源类型过滤；结果始终只包含图片节点。",
			},
			"source_ids": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "可选的精确来源 ID 过滤。",
			},
			"ids": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "source_ids 的别名。",
			},
			"labels": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "string"},
				"description": "可选的来源标签/集合过滤。",
			},
			"domain": map[string]interface{}{
				"type":        "string",
				"description": "可选的 URL 来源域名过滤。",
			},
			"include_disabled": map[string]interface{}{
				"type":        "boolean",
				"description": "是否显式包含已禁用的当前项目来源；默认 false。",
			},
			"limit": map[string]interface{}{
				"type":        "integer",
				"description": "最大图片结果数，默认 5，最大 10。",
			},
		},
		[]string{"query"},
	)
}

// memorySearchToolDef returns the tool definition for memory_search. It is the
// coding surface's read-only window into the shared long-term memory
// (memory.db): the handler only ever sees the recall action, so no model
// input can reach save/delete/derived_surgery.
func memorySearchToolDef() map[string]interface{} {
	return buildToolDef(
		"memory_search",
		"搜索本机长期记忆库，获取普通会话中沉淀下来的用户偏好、决策、重要事实和公用信息。当任务依赖之前会话记录过的信息时使用；此工具只读，不会修改记忆。",
		map[string]interface{}{
			"query": map[string]interface{}{
				"type":        "string",
				"description": "搜索关键词，描述你要找的记忆内容",
			},
		},
		[]string{"query"},
	)
}

// executeCodingKnowledgeSearch handles the coding_knowledge_search tool call.
func (c *codingSubAgentCallbacks) executeCodingKnowledgeSearch(argsJSON string) codingToolExecutionResult {
	if c == nil || c.subagent == nil {
		return codingToolExecutionResult{
			Text:    "编程知识库未配置。暂无可用的编码经验。",
			Outcome: codingToolOutcomeSuccess,
		}
	}
	if c.subagent.codingKB == nil && (c.subagent.handler == nil || c.subagent.handler.app == nil) {
		return codingToolExecutionResult{
			Text:    "编程知识库未配置。暂无可用的编码经验。",
			Outcome: codingToolOutcomeSuccess,
		}
	}

	args := parseCodingSubAgentToolArgs(argsJSON)
	query := knowledgeToolStringArg(args, "query")
	if query == "" {
		return codingToolExecutionResult{
			Text:    "Error: query parameter is required",
			Outcome: codingToolOutcomeFailed,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	taskLanguage := ""
	if c.task != nil {
		taskLanguage = inferLanguageFromTaskFiles(c.task.Files)
	}
	taskFiles := []string(nil)
	if c.task != nil {
		taskFiles = c.task.Files
	}
	frameworks := inferCodingFrameworks(c.subagent.projectPath, taskFiles)
	preferredLanguage := ""
	if taskLanguage == "" {
		preferredLanguage = inferCodingProjectLanguage(c.subagent.projectPath)
	}

	var experiences []knowledge.CodingExperience
	var err error
	if c.subagent.codingKB != nil {
		experiences, err = c.subagent.codingKB.SearchExperiences(ctx, knowledge.CodingSearchOptions{
			Query:             query,
			Language:          taskLanguage,
			PreferredLanguage: preferredLanguage,
			Frameworks:        frameworks,
			ProjectPath:       c.subagent.projectPath,
			Status:            []string{knowledge.CodingStatusActive, knowledge.CodingStatusVerified},
			Limit:             5,
		})
	}
	var app *App
	if c.subagent.handler != nil {
		app = c.subagent.handler.app
	}
	c.noteRecalledExperiences(experiences)
	experiences, err = finishCodingKnowledgeSearch(app, ctx, experiences, err, query, taskLanguage, c.subagent.projectPath, 5)
	if err != nil {
		return codingToolExecutionResult{
			// Knowledge is advisory. A transient DB/index failure must not turn
			// an otherwise executable coding task into a failed tool turn.
			Text:    fmt.Sprintf("编程知识库当前不可用；请继续通过项目文件和验证命令完成任务。(%v)", err),
			Outcome: codingToolOutcomeSuccess,
		}
	}
	if len(experiences) == 0 {
		return codingToolExecutionResult{
			Text:    fmt.Sprintf("未找到与 %q 相关的编码经验。", query),
			Outcome: codingToolOutcomeSuccess,
		}
	}

	c.trackSearchResult("coding_knowledge_search", map[string]interface{}{"query": query},
		fmt.Sprintf("%d results", len(experiences)), true)

	return codingToolExecutionResult{
		Text:    formatCodingExperienceSearchHits(experiences),
		Outcome: codingToolOutcomeSuccess,
	}
}

func codingGeneralKnowledgeSearchOptions(args map[string]interface{}, projectPath, userID string) knowledge.SearchOptions {
	limit := knowledgeToolIntArg(args, "limit", 8)
	if limit <= 0 {
		limit = 8
	}
	if limit > 20 {
		limit = 20
	}
	return codingKnowledgeReadOptions(knowledge.SearchOptions{
		Query:       knowledgeToolStringArg(args, "query"),
		Labels:      knowledgeToolStringSlice(args["labels"]),
		SourceKinds: knowledgeToolStringSlice(args["source_kinds"]),
		Domain:      knowledgeToolStringArg(args, "domain"),
		Retrieval:   knowledgeToolStringArg(args, "retrieval"),
		Limit:       limit,
	}, projectPath, userID)
}

func runCodingGeneralKnowledgeSearch(app *App, generalKB *knowledge.SQLiteStore, args map[string]interface{}, projectPath, userID, fallbackAdvice string) (string, int, error) {
	query := knowledgeToolStringArg(args, "query")
	if query == "" {
		return "Error: query parameter is required", 0, fmt.Errorf("missing query")
	}
	ctx, cancel := context.WithTimeout(knowledgeSearchContext(context.Background()), 8*time.Second)
	defer cancel()

	opts := codingGeneralKnowledgeSearchOptions(args, projectPath, userID)
	results, err := generalKB.Search(ctx, opts)
	if err != nil {
		return fmt.Sprintf("项目知识库当前不可用；%s(%v)", fallbackAdvice, err), 0, nil
	}
	if enriched, ctxErr := generalKB.AttachSearchNodeContext(ctx, query, results); ctxErr == nil {
		results = enriched
	}
	if app != nil && opts.OwnerID == desktopUserID && len(opts.Labels) == 0 && len(opts.SourceKinds) == 0 && opts.Domain == "" {
		if entResults, entErr := app.EnterpriseKnowledgeSearch(query, ""); entErr == nil && len(entResults) > 0 {
			results = enterpriseknowledge.MergeSearchResults(results, entResults, opts.Limit, true)
		}
	}
	results = knowledge.ProjectImageSearchResultsForTool(results)
	if len(results) == 0 {
		return fmt.Sprintf("未找到与 %q 相关的项目资料。", query), 0, nil
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("找到 %d 条相关项目资料：\n\n", len(results)))
	for i, r := range results {
		source := knowledge.FormatSourceLabel(r)
		text := knowledgeSearchSnippet(r)
		b.WriteString(fmt.Sprintf("%d. [%.1f] **%s**", i+1, r.Score, source))
		if id := strings.TrimSpace(r.Source.ID); id != "" {
			b.WriteString(fmt.Sprintf(" (source_id: %s)", id))
		}
		b.WriteString("\n")
		if cite := strings.TrimSpace(r.Citation); cite != "" && cite != source {
			b.WriteString(fmt.Sprintf("   引用: %s\n", cite))
		}
		b.WriteString(fmt.Sprintf("   %s\n\n", text))
	}
	return corememory.WrapUntrustedRecall("knowledge", b.String()), len(results), nil
}

func runCodingGeneralKnowledgeSave(app *App, generalKB *knowledge.SQLiteStore, args map[string]interface{}, projectPath, userID string) (string, bool) {
	if generalKB == nil {
		return "项目知识库未配置，无法保存知识。", false
	}
	text := strings.TrimSpace(knowledgeToolStringArg(args, "text"))
	if text == "" {
		return "Error: text parameter is required", false
	}
	owner, _ := codingMemoryOwner(userID)
	saveScope := strings.ToLower(strings.TrimSpace(knowledgeToolStringArg(args, "save_scope")))
	if saveScope == "" {
		if strings.TrimSpace(projectPath) != "" {
			saveScope = knowledge.SaveScopeProject
		} else {
			saveScope = knowledge.SaveScopePersonal
		}
	}
	reqProjectPath := strings.TrimSpace(projectPath)
	if saveScope == knowledge.SaveScopePersonal || saveScope == knowledge.SaveScopeLocalOnly {
		reqProjectPath = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	src, err := generalKB.SaveText(ctx, knowledge.TextSaveRequest{
		Text:        text,
		Title:       knowledgeToolStringArg(args, "title"),
		OwnerID:     owner,
		ProjectPath: reqProjectPath,
		TopicHint:   knowledgeToolStringArg(args, "topic_hint"),
		SaveScope:   saveScope,
		Labels:      knowledgeToolStringSlice(args["labels"]),
		AutoLabels:  true,
	})
	if err != nil {
		return fmt.Sprintf("保存到知识库失败: %v", err), false
	}
	if app != nil && owner == desktopUserID {
		app.triggerKnowledgeCloudSync()
	}
	title := strings.TrimSpace(src.Title)
	if title == "" {
		title = src.ID
	}
	return fmt.Sprintf("已保存到知识库：%s (source_id: %s, scope: %s)", title, src.ID, saveScope), true
}

// executeKnowledgeSearch handles the knowledge_search tool call (general knowledge).
func (c *codingSubAgentCallbacks) executeKnowledgeSearch(argsJSON string) codingToolExecutionResult {
	if c.subagent.generalKB == nil {
		return codingToolExecutionResult{
			Text:    "项目知识库未配置。请使用 read_file 直接查看项目文件获取信息。",
			Outcome: codingToolOutcomeSuccess,
		}
	}

	args := parseCodingSubAgentToolArgs(argsJSON)
	var app *App
	if c.subagent.handler != nil {
		app = c.subagent.handler.app
	}
	text, count, err := runCodingGeneralKnowledgeSearch(
		app,
		c.subagent.generalKB,
		args,
		c.subagent.projectPath,
		c.subagent.taskPermissionOwnerID(),
		"请使用 read_file、Glob 或 ripgrep 获取一手项目证据。",
	)
	if err != nil {
		return codingToolExecutionResult{Text: text, Outcome: codingToolOutcomeFailed}
	}
	if count > 0 {
		c.trackSearchResult("knowledge_search", map[string]interface{}{"query": knowledgeToolStringArg(args, "query")},
			fmt.Sprintf("%d results", count), true)
	}
	return codingToolExecutionResult{Text: text, Outcome: codingToolOutcomeSuccess}
}

// executeKnowledgeSave handles the knowledge_save tool call.
func (c *codingSubAgentCallbacks) executeKnowledgeSave(argsJSON string) codingToolExecutionResult {
	if c == nil || c.subagent == nil || c.subagent.generalKB == nil {
		return codingToolExecutionResult{Text: "项目知识库未配置，无法保存知识。", Outcome: codingToolOutcomeFailed}
	}
	args := parseCodingSubAgentToolArgs(argsJSON)
	var app *App
	if c.subagent.handler != nil {
		app = c.subagent.handler.app
	}
	text, ok := runCodingGeneralKnowledgeSave(app, c.subagent.generalKB, args, c.subagent.projectPath, c.subagent.taskPermissionOwnerID())
	return codingToolExecutionResult{Text: text, Outcome: codingOutcomeFromSuccess(ok)}
}

func (c *codingSubAgentCallbacks) executeKnowledgeImageSearch(argsJSON string) codingToolExecutionResult {
	if c.subagent.generalKB == nil {
		return codingToolExecutionResult{Text: "项目知识库未配置。", Outcome: codingToolOutcomeSuccess}
	}
	args := parseCodingSubAgentToolArgs(argsJSON)
	query, _ := args["query"].(string)
	if query == "" {
		return codingToolExecutionResult{Text: "Error: query parameter is required", Outcome: codingToolOutcomeFailed}
	}
	ctx, cancel := context.WithTimeout(knowledgeSearchContext(context.Background()), 8*time.Second)
	defer cancel()
	results, err := c.subagent.generalKB.SearchImages(ctx, knowledge.ImageSearchOptions{SearchOptions: codingKnowledgeImageSearchOptions(args, c.subagent.projectPath, c.subagent.taskPermissionOwnerID())})
	if err != nil {
		return codingToolExecutionResult{Text: fmt.Sprintf("图片知识库当前不可用；请继续使用文本项目证据完成任务。(%v)", err), Outcome: codingToolOutcomeSuccess}
	}
	if len(results) == 0 {
		return codingToolExecutionResult{Text: fmt.Sprintf("未找到与 %q 相关的已导入图片。", query), Outcome: codingToolOutcomeSuccess}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("找到 %d 张相关图片：\n\n", len(results)))
	for i, r := range results {
		source := knowledge.FormatImageSourceLabel(r)
		title := knowledge.SafeImageDisplayText(r.NodeTitle)
		if title == "" {
			title = "image evidence"
		}
		b.WriteString(fmt.Sprintf("%d. [%.1f] **%s**\n   %s\n   证据：%s\n", i+1, r.Score, source, title, knowledgeSearchSnippet(r)))
		// The marker contains only an opaque asset ID and an in-memory thumbnail.
		// It is intentionally safe to pass through the model/UI boundary and lets
		// the outer chat renderer show the matched evidence inline.
		if embed := knowledge.EmbedImageThumbForSearchResult(r, c.subagent.generalKB.ImageAssetBaseDir()); embed != nil {
			if marker := knowledge.FormatKBImageMarker(embed); marker != "" {
				b.WriteString("   " + marker + "\n")
			}
		}
		b.WriteString("\n")
	}
	c.trackSearchResult("knowledge_image_search", codingKnowledgeImageSearchAuditArgs(args), fmt.Sprintf("%d results", len(results)), true)
	return codingToolExecutionResult{Text: corememory.WrapUntrustedRecall("knowledge", b.String()), Outcome: codingToolOutcomeSuccess}
}

// executeMemorySearch handles the memory_search tool call (read-only recall
// against the shared long-term memory store). Owner is resolved from the
// session by codingMemoryOwner — the same visibility a normal desktop chat
// has for desktop-owned sessions — and is never taken from model arguments.
func (c *codingSubAgentCallbacks) executeMemorySearch(argsJSON string) codingToolExecutionResult {
	if c == nil || c.subagent == nil || c.subagent.memoryStore == nil {
		return codingToolExecutionResult{
			Text:    "长期记忆未配置。暂无可用的记忆库。",
			Outcome: codingToolOutcomeSuccess,
		}
	}
	args := parseCodingSubAgentToolArgs(argsJSON)
	query := knowledgeToolStringArg(args, "query")
	if query == "" {
		return codingToolExecutionResult{
			Text:    "Error: query parameter is required",
			Outcome: codingToolOutcomeFailed,
		}
	}
	owner, strict := codingMemoryOwner(c.subagent.taskPermissionOwnerID())
	text := corememory.HandleTool(c.subagent.memoryStore, map[string]interface{}{
		"action": string(corememory.MemoryToolActionRecall),
		"query":  query,
	}, corememory.ToolOptions{
		ProjectPath: c.subagent.projectPath,
		OwnerID:     owner,
		StrictOwner: strict,
	})
	c.trackSearchResult("memory_search", map[string]interface{}{"query": query}, text, true)
	return codingToolExecutionResult{
		Text:    corememory.WrapUntrustedRecall("memory", text),
		Outcome: codingToolOutcomeSuccess,
	}
}

// codingKnowledgeImageSearchOptions carries the same read-only filters as the
// GUI image search. Desktop-owned sessions use the whole-library desktop
// identity (the same visibility a normal chat has); other sessions stay
// project-pinned. The tool definition deliberately omits
// project_path/search_scope so a model cannot change the fixed read identity.
func codingKnowledgeImageSearchOptions(args map[string]interface{}, projectPath, userID string) knowledge.SearchOptions {
	limit := knowledgeToolIntArg(args, "limit", 5)
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}
	return codingKnowledgeReadOptions(knowledge.SearchOptions{
		Query:           knowledgeToolStringArg(args, "query"),
		TopicHint:       knowledgeToolStringArg(args, "topic_hint"),
		ContextTerms:    knowledgeToolStringSlice(args["context_terms"]),
		SourceKinds:     knowledgeToolStringSlice(args["source_kinds"]),
		SourceIDs:       knowledgeToolSourceIDs(args),
		Labels:          knowledgeToolStringSlice(args["labels"]),
		Domain:          knowledgeToolStringArg(args, "domain"),
		IncludeDisabled: knowledgeToolBoolArg(args, "include_disabled", false),
		Limit:           limit,
	}, projectPath, userID)
}

// codingKnowledgeImageSearchAuditArgs records only declared, read-only search
// filters. It intentionally omits thumbnail bytes and does not accept hidden
// scope overrides in the audit payload.
func codingKnowledgeImageSearchAuditArgs(args map[string]interface{}) map[string]interface{} {
	result := map[string]interface{}{"query": knowledgeToolStringArg(args, "query")}
	for _, key := range []string{"topic_hint", "context_terms", "source_kinds", "source_ids", "ids", "labels", "domain", "include_disabled", "limit"} {
		if value, ok := args[key]; ok {
			result[key] = value
		}
	}
	return result
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// inferLanguageFromTaskFiles guesses the primary language from file extensions.
func inferLanguageFromTaskFiles(files []string) string {
	langCounts := make(map[string]int)
	for _, f := range files {
		ext := strings.ToLower(strings.TrimSpace(f))
		if idx := strings.LastIndex(ext, "."); idx >= 0 {
			ext = ext[idx:]
		} else {
			continue
		}
		switch ext {
		case ".go":
			langCounts["go"]++
		case ".py":
			langCounts["python"]++
		case ".ts", ".tsx":
			langCounts["typescript"]++
		case ".js", ".jsx":
			langCounts["javascript"]++
		case ".cpp", ".cc", ".cxx", ".h", ".hpp":
			langCounts["cpp"]++
		case ".rs":
			langCounts["rust"]++
		case ".java":
			langCounts["java"]++
		case ".rb":
			langCounts["ruby"]++
		case ".cs":
			langCounts["csharp"]++
		case ".swift":
			langCounts["swift"]++
		case ".kt", ".kts":
			langCounts["kotlin"]++
		}
	}
	// Return the language with the highest count
	best := ""
	bestCount := 0
	for lang, count := range langCounts {
		if count > bestCount {
			best = lang
			bestCount = count
		}
	}
	return best
}

// knowledgeSearchSnippet extracts the best display text from a general search result.
// Delegates to the shared knowledge.BestContentText with truncation for SubAgent context budget.
func knowledgeSearchSnippet(r knowledge.SearchResult) string {
	text := knowledge.BestContentText(r)
	if text == "" {
		return "(no content)"
	}
	return truncateRunesForSubAgent(text, 1200)
}

// parseCodingSubAgentToolArgs is a simple JSON parse helper for tool arguments.
func parseCodingSubAgentToolArgs(argsJSON string) map[string]interface{} {
	args := make(map[string]interface{})
	if argsJSON == "" {
		return args
	}
	normalized := normalizeCodingSubAgentToolArguments(argsJSON)
	if normalized == "" {
		return args
	}
	_ = json.Unmarshal([]byte(normalized), &args)
	return args
}

// runCodingKnowledgeSearch is the shared executor behind coding_knowledge_search
// for both the remote coding surface (executeRemoteCodingKnowledgeSearch) and
// the registry (IM/desktop) dispatch. Callers layer their own transport
// parsing, recall tracking, and language inference on top; the search itself —
// coding-KB store lookup, app-side finish/merge, and hit formatting — lives
// here exactly once. The second return value is the local writer-owned
// evidence list: enterprise read-only items may appear in the rendered text but
// can never produce a local recall outcome.
func runCodingKnowledgeSearch(app *App, kb *knowledge.CodingKnowledgeStore, query, language, projectPath string, limit int) (string, []knowledge.CodingExperience) {
	if app == nil && kb == nil {
		return "编程知识库未配置。暂无可用的编码经验。", nil
	}
	limit = normalizeCodingKnowledgeSearchLimit(limit)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var localExperiences []knowledge.CodingExperience
	var localErr error
	if kb != nil {
		frameworks := inferCodingFrameworks(projectPath, nil)
		preferredLanguage := ""
		if strings.TrimSpace(language) == "" {
			// The caller has no task-specific language, but the project still
			// provides a useful ranking hint. Keep Language empty so project and
			// other-language guidance remain searchable.
			preferredLanguage = inferCodingProjectLanguage(projectPath)
		}
		localExperiences, localErr = kb.SearchExperiences(ctx, knowledge.CodingSearchOptions{
			Query:             query,
			Language:          language,
			PreferredLanguage: preferredLanguage,
			Frameworks:        frameworks,
			ProjectPath:       projectPath,
			Status:            []string{knowledge.CodingStatusActive, knowledge.CodingStatusVerified},
			Limit:             limit,
		})
	}
	merged, err := finishCodingKnowledgeSearch(app, ctx, localExperiences, localErr, query, language, projectPath, limit)
	if err != nil {
		return fmt.Sprintf("编程知识库当前不可用；请继续通过 ssh_read_file、ssh_bash 和验证命令完成任务。(%v)", err), localExperiences
	}
	if len(merged) == 0 {
		return fmt.Sprintf("未找到与 %q 相关的编码经验。", query), localExperiences
	}
	return formatCodingExperienceSearchHits(merged), localExperiences
}

func normalizeCodingKnowledgeSearchLimit(limit int) int {
	if limit <= 0 {
		return 5
	}
	if limit > 20 {
		return 20
	}
	return limit
}

func finishCodingKnowledgeSearch(app *App, ctx context.Context, local []knowledge.CodingExperience, localErr error, query, language, projectPath string, limit int) ([]knowledge.CodingExperience, error) {
	if app == nil {
		return local, localErr
	}
	merged := app.mergeEnterpriseCodingSearch(ctx, local, query, language, projectPath, limit)
	if localErr != nil && len(merged) == 0 {
		return nil, localErr
	}
	return merged, nil
}

func appendUniqueExperienceIDs(dst []string, ids []string) []string {
	seen := make(map[string]struct{}, len(dst)+len(ids))
	for _, id := range dst {
		seen[id] = struct{}{}
	}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		dst = append(dst, id)
	}
	return dst
}

func formatCodingExperienceSearchHits(experiences []knowledge.CodingExperience) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("找到 %d 条相关编码经验：\n\n", len(experiences)))
	for i, exp := range experiences {
		b.WriteString(fmt.Sprintf("%d. **%s** [%s/%s] (置信度: %.1f)\n", i+1, exp.Title, exp.Scope, exp.Category, exp.Confidence))
		if exp.ID != "" {
			// The tool description promises citable hits. Keep the ID visible so
			// the agent can cite the exact experience (and reviewers can find it).
			b.WriteString(fmt.Sprintf("   经验ID: %s\n", exp.ID))
		}
		if exp.TriggerCondition != "" {
			b.WriteString(fmt.Sprintf("   触发条件: %s\n", exp.TriggerCondition))
		}
		if exp.Content != "" {
			b.WriteString(fmt.Sprintf("   %s\n", truncateRunesForSubAgent(exp.Content, 800)))
		}
		if exp.CodeSnippet != "" {
			b.WriteString(fmt.Sprintf("   代码片段:\n   ```\n   %s\n   ```\n", truncateRunesForSubAgent(exp.CodeSnippet, 300)))
		}
		if len(exp.FailedAttempts) > 0 {
			b.WriteString("   失败尝试（不要重复）:\n")
			for _, fa := range exp.FailedAttempts {
				b.WriteString(fmt.Sprintf("   - %s\n", truncateRunesForSubAgent(fa, 100)))
			}
		}
		if len(exp.Contraindications) > 0 {
			b.WriteString("   不适用场景:\n")
			for _, ci := range exp.Contraindications {
				b.WriteString(fmt.Sprintf("   - %s\n", truncateRunesForSubAgent(ci, 100)))
			}
		}
		b.WriteString("\n")
	}
	return corememory.WrapUntrustedRecall("knowledge", b.String())
}

// codingKnowledgePromptItemMaxRunes is the executor system-prompt budget for
// one recalled experience. The snippet has no file behind it.
const codingKnowledgePromptItemMaxRunes = 300

// codingKnowledgePromptItemText quotes one recalled experience. A recovery
// marker would tell the model to reconstruct the cut text. There is no file
// to open, so that reconstruction becomes another search or another run.
func codingKnowledgePromptItemText(text string) string {
	return codingPromptChannelText(text, codingKnowledgePromptItemMaxRunes)
}

// appendCodingKnowledgePromptItems writes the recalled experiences into the
// executor system prompt. A snippet that is only the recovery marker is
// omitted, so the section is not a cue to go recover it.
func appendCodingKnowledgePromptItems(b *strings.Builder, items []knowledge.ContextPackItem) {
	if b == nil {
		return
	}
	var lines []string
	for _, item := range items {
		text := codingKnowledgePromptItemText(item.Text)
		if text == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("- **%s**: %s\n", item.Title, text))
	}
	if len(lines) == 0 {
		return
	}
	b.WriteString("\n## 相关编码经验（来自编程知识库）\n")
	b.WriteString("以下经验来自历史编码任务积累，供参考：\n")
	b.WriteString(corememory.WrapUntrustedRecall("knowledge", strings.Join(lines, "")))
}

// codingKnowledgeFallbackQuery builds a bounded recall query from prior turn
// outputs. The current request understanding is the contract for this turn.
// A tail of the whole list is the end of the previous measurement once that
// summary is long, so the search looks up the benchmark instead of the ask.
// Without that contract, the most recent text is kept: a retry's failure
// summary is usually the last item.
func codingKnowledgeFallbackQuery(texts ...string) string {
	if body := codingPromptChannelText(codingLabeledPrevOutputBody(texts, codingCurrentRequestUnderstandingPrefix), 400); body != "" {
		return body
	}
	runes := make([]rune, 0, 512)
	for _, text := range texts {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if len(runes) > 0 {
			runes = append(runes, '\n')
		}
		runes = append(runes, []rune(text)...)
		if len(runes) > 800 {
			runes = runes[len(runes)-800:]
		}
	}
	if len(runes) > 400 {
		runes = runes[len(runes)-400:]
	}
	return strings.TrimSpace(string(runes))
}

func contextPackSourceIDs(pack knowledge.ContextPackResult) []string {
	ids := make([]string, 0, len(pack.Items))
	for _, item := range pack.Items {
		ids = append(ids, item.SourceID)
	}
	return ids
}

func recalledExperienceIDs(items []knowledge.CodingExperience) []string {
	ids := make([]string, 0, len(items))
	for _, exp := range items {
		if exp.Status != knowledge.CodingStatusActive && exp.Status != knowledge.CodingStatusVerified {
			continue
		}
		ids = append(ids, exp.ID)
	}
	return ids
}

func (c *codingSubAgentCallbacks) noteRecalledExperiences(items []knowledge.CodingExperience) {
	c.noteRecalledExperienceIDs(recalledExperienceIDs(items))
}

func (c *codingSubAgentCallbacks) noteRecalledExperienceIDs(ids []string) {
	if c == nil || len(ids) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recalledExperienceIDs = appendUniqueExperienceIDs(c.recalledExperienceIDs, ids)
}

func (c *codingSubAgentCallbacks) snapshotRecalledExperienceIDs() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.recalledExperienceIDs) == 0 {
		return nil
	}
	out := make([]string, len(c.recalledExperienceIDs))
	copy(out, c.recalledExperienceIDs)
	return out
}
