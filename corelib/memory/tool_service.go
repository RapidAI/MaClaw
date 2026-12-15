package memory

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ToolOptions carries host-specific context into the shared memory tool logic.
type ToolOptions struct {
	ProjectPath  string
	ContextHint  string
	OwnerID      string
	WriteContext WriteContext
	// StrictOwner excludes legacy shared entries (OwnerID="") from recall.
	// It is for isolated surfaces such as group conversations; the zero value
	// preserves the desktop and private-chat shared-memory behavior.
	StrictOwner bool
	// AllowArchivedExperience permits only completed archived experience to be
	// returned across a strict owner boundary.
	AllowArchivedExperience bool
	AfterWrite              func()

	// LoopID identifies the current agent loop execution for scroll session
	// scoping. Hosts set this field; corelib manages the session lifecycle.
	// Zero value (empty string) means no scroll session association.
	LoopID string
}

// ToolRecallResult is the shared recall outcome used by GUI, TUI, and server agents.
type ToolRecallResult struct {
	Entries        []Entry             `json:"entries"`
	Trace          RecallTrace         `json:"trace,omitempty"`
	AdaptivePlan   *AdaptiveRecallPlan `json:"adaptive_plan,omitempty"`
	LightMemPlan   *LightMemRecallPlan `json:"lightmem_plan,omitempty"`
	NormalizedMode string              `json:"mode"`
}

// ToolCandidatesResult is the shared inspection payload for quarantined memory
// candidates. Hosts can render it as JSON or feed it to the text formatter.
type ToolCandidatesResult struct {
	Candidates    []MemoryCandidateSnapshot     `json:"candidates"`
	Health        MemoryCandidateHealth         `json:"health"`
	Consolidation *CandidateConsolidationResult `json:"consolidation,omitempty"`
}

// ToolThemesOptions controls shared theme inspection and maintenance actions.
type ToolThemesOptions struct {
	Limit         int
	Stats         bool
	EvidenceLimit int
	Diagnose      bool
	IssueLimit    int
	Plan          bool
	Apply         bool
	ActionLimit   int
}

// ToolThemesResult is the shared theme inspection payload used by CLI and tools.
type ToolThemesResult struct {
	Themes            []ThemeNode             `json:"themes,omitempty"`
	Health            ThemeHealth             `json:"health"`
	Stats             bool                    `json:"-"`
	Explanations      []ThemeExplanation      `json:"explanations,omitempty"`
	Diagnostics       ThemeDiagnosticReport   `json:"diagnostics,omitempty"`
	Plan              ThemeMaintenancePlan    `json:"plan,omitempty"`
	MaintenanceResult *ThemeMaintenanceResult `json:"result,omitempty"`
}

// MemoryCandidatesForTool centralizes candidate inspection and optional safe
// consolidation for host adapters.
func (s *Store) MemoryCandidatesForTool(ctx context.Context, keyword string, limit int, apply bool) ToolCandidatesResult {
	result := ToolCandidatesResult{}
	if s == nil {
		return result
	}
	if apply {
		consolidation := s.ConsolidateMemoryCandidates(ctx)
		result.Consolidation = &consolidation
	}
	result.Candidates = s.ListMemoryCandidates(keyword, limit)
	result.Health = s.MemoryCandidateHealth()
	return result
}

// MemoryThemesForTool centralizes theme inspection, diagnosis, planning, and
// conservative maintenance actions for host adapters.
func (s *Store) MemoryThemesForTool(opts ToolThemesOptions) ToolThemesResult {
	result := ToolThemesResult{Stats: opts.Stats}
	if s == nil {
		return result
	}
	if opts.Limit <= 0 {
		opts.Limit = 20
	}
	if opts.IssueLimit <= 0 {
		opts.IssueLimit = 50
	}
	if opts.ActionLimit <= 0 {
		opts.ActionLimit = 20
	}
	s.EnsureThemesUpToDate()
	result.Themes = s.ThemeManager().TopThemes(opts.Limit)
	result.Health = s.ThemeHealth()
	if opts.EvidenceLimit > 0 {
		result.Explanations = s.ThemeExplanations(opts.Limit, opts.EvidenceLimit)
	}
	if opts.Diagnose || opts.Plan || opts.Apply {
		result.Diagnostics = s.ThemeDiagnostics(opts.IssueLimit)
	}
	if opts.Plan || opts.Apply {
		result.Plan = PlanThemeMaintenance(result.Diagnostics, opts.ActionLimit)
	}
	if opts.Apply {
		maintenanceResult := s.ApplyThemeMaintenancePlan(opts.IssueLimit, opts.ActionLimit)
		result.MaintenanceResult = &maintenanceResult
		s.EnsureThemesUpToDate()
		result.Themes = s.ThemeManager().TopThemes(opts.Limit)
		result.Health = s.ThemeHealth()
		result.Diagnostics = s.ThemeDiagnostics(opts.IssueLimit)
		result.Plan = PlanThemeMaintenance(result.Diagnostics, opts.ActionLimit)
		if opts.EvidenceLimit > 0 {
			result.Explanations = s.ThemeExplanations(opts.Limit, opts.EvidenceLimit)
		}
	}
	return result
}

// RecallByMode applies the shared memory recall mode matrix used by GUI, TUI,
// and server agents. Empty mode means "auto": simple queries use
// RecallDynamic, while complex compare/analyze/summarize queries use
// RecallAdaptiveHier. Always pass projectPath and ownerID from the host context
// so project scope, tenant isolation, and derived-memory boundaries are honored.
func (s *Store) RecallByMode(query string, category Category, mode string, projectPath string, limit int, ownerID ...string) (ToolRecallResult, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "auto"
	}
	result := ToolRecallResult{NormalizedMode: mode}
	if s == nil {
		return result, nil
	}
	start := time.Now()
	switch mode {
	case "dynamic":
		result.Entries, result.Trace = s.recallDynamicTool(query, category, projectPath, ownerID...)
	case "hybrid", "recall":
		result.Entries = s.SearchByMode(query, SearchHybrid, category, projectPath, limit, ownerID...)
	case "lightmem", "light_mem", "planned":
		entries, plan := s.RecallLightMemDebug(query, category, projectPath, ownerID...)
		result.Entries = entries
		result.LightMemPlan = &plan
	case "auto":
		if ShouldUseAdaptiveRecall(query) {
			s.EnsureThemesUpToDate()
			entries, plan := s.RecallAdaptiveHierDebug(query, category, projectPath, ownerID...)
			result.Entries = entries
			result.AdaptivePlan = &plan
		} else {
			result.Entries, result.Trace = s.recallDynamicTool(query, category, projectPath, ownerID...)
		}
	case "adaptive", "hier", "adaptive_hier":
		s.EnsureThemesUpToDate()
		entries, plan := s.RecallAdaptiveHierDebug(query, category, projectPath, ownerID...)
		result.Entries = entries
		result.AdaptivePlan = &plan
	default:
		return result, fmt.Errorf("unknown memory recall mode: %s (use dynamic|hybrid|lightmem|adaptive|auto)", mode)
	}
	if limit > 0 && len(result.Entries) > limit {
		result.Entries = result.Entries[:limit]
		if result.AdaptivePlan != nil && len(result.AdaptivePlan.ResultEntryIDs) > limit {
			result.AdaptivePlan.ResultEntryIDs = result.AdaptivePlan.ResultEntryIDs[:limit]
		}
		if result.LightMemPlan != nil && len(result.LightMemPlan.ResultEntryIDs) > limit {
			result.LightMemPlan.ResultEntryIDs = result.LightMemPlan.ResultEntryIDs[:limit]
		}
	}
	// Log to recall log file for modes that don't already log internally.
	// "dynamic" delegates to RecallDynamicForTool which logs as "dynamic_tool".
	// "auto" without adaptive plan also used RecallDynamicForTool.
	// All other modes (adaptive, lightmem, hybrid, etc.) need explicit logging.
	needsLog := mode != "dynamic"
	if mode == "auto" && result.AdaptivePlan == nil {
		needsLog = false // auto → RecallDynamicForTool path (already logged)
	}
	if needsLog {
		s.logRecallIfEnabled("tool:"+mode, query, category, projectPath, ownerID, start, result.Entries)
	}
	return result, nil
}

// EnsureThemesUpToDate centralizes the lazy theme rebuild used by all frontends.
func (s *Store) EnsureThemesUpToDate() {
	if s == nil || s.ThemeManager() == nil {
		return
	}
	s.ThemeManager().EnsureUpToDate(s.List("", ""), nil)
}

// HandleTool implements the shared memory tool behavior for GUI and server agents.
func HandleTool(store *Store, args map[string]interface{}, opts ToolOptions) string {
	if store == nil {
		return "long-term memory is not initialized"
	}
	rawAction := toolStringArg(args, "action")
	action := NormalizeMemoryToolAction(rawAction)
	switch action {
	case MemoryToolActionThemes:
		if opts.StrictOwner {
			return "memory themes are unavailable in this isolated conversation"
		}
		evidence := toolBoolArg(args, "evidence", false)
		evidenceLimit := 0
		if evidence {
			evidenceLimit = toolIntArg(args, "evidence_limit", 3)
		}
		themeOpts := ToolThemesOptions{
			Limit:         toolIntArg(args, "limit", 20),
			Stats:         toolBoolArg(args, "stats", false),
			EvidenceLimit: evidenceLimit,
			Diagnose:      toolBoolArg(args, "diagnose", false),
			IssueLimit:    toolIntArg(args, "issue_limit", 50),
			Plan:          toolBoolArg(args, "plan", false),
			Apply:         toolBoolArg(args, "apply", false),
			ActionLimit:   toolIntArg(args, "action_limit", 20),
		}
		result := store.MemoryThemesForTool(themeOpts)
		return FormatMemoryThemesResultForTool(result, themeOpts)

	case MemoryToolActionScenes:
		if opts.StrictOwner {
			return "memory scenes are unavailable in this isolated conversation"
		}
		return FormatSceneIndexForTool(store.SceneIndex(toolIntArg(args, "limit", 10)))

	case MemoryToolActionTrace:
		if opts.StrictOwner {
			return "memory recall trace is unavailable in this isolated conversation"
		}
		formatted := FormatRecallTraceForTool(store.LastRecallTraceForOwner(opts.OwnerID))
		if formatted == "" {
			return "No recall trace available."
		}
		return formatted

	case MemoryToolActionCandidates:
		if opts.StrictOwner {
			return "memory candidates are unavailable in this isolated conversation"
		}
		result := store.MemoryCandidatesForTool(context.Background(), toolStringArg(args, "keyword"), toolIntArg(args, "limit", 20), false)
		return FormatMemoryCandidatesResultForTool(result)

	case MemoryToolActionDerived:
		if opts.StrictOwner {
			return "derived memory inspection is unavailable in this isolated conversation"
		}
		projectPath := firstNonEmptyMemoryToolString(opts.ProjectPath, toolStringArg(args, "project_path"), toolStringArg(args, "project"))
		return FormatDerivedMemoryAuditsForTool(store.DerivedMemoryAudits(projectPath, opts.OwnerID, toolIntArg(args, "limit", 50)))

	case MemoryToolActionDerivedSurgery:
		if opts.StrictOwner {
			return "derived memory surgery is unavailable in this isolated conversation"
		}
		id := toolStringArg(args, "id")
		if id == "" {
			return "missing id parameter"
		}
		surgery := strings.ToLower(strings.TrimSpace(toolStringArg(args, "surgery")))
		if surgery == "" {
			surgery = "supersede"
		}
		if surgery != "supersede" {
			return fmt.Sprintf("unsupported derived surgery: %s (use supersede)", surgery)
		}
		projectPath := firstNonEmptyMemoryToolString(opts.ProjectPath, toolStringArg(args, "project_path"), toolStringArg(args, "project"))
		if err := store.SupersedeDerivedMemory(id, projectPath, opts.OwnerID); err != nil {
			return fmt.Sprintf("derived surgery failed: %s", err.Error())
		}
		if opts.AfterWrite != nil {
			opts.AfterWrite()
		}
		return fmt.Sprintf("Derived memory superseded: %s", id)

	case MemoryToolActionRecall:
		query := toolStringArg(args, "query")
		if query == "" {
			return "missing query parameter"
		}

		// Parse new multi-page recall parameters.
		cursor := toolStringArg(args, "cursor")
		mode := toolStringArg(args, "mode")
		session := toolBoolArg(args, "session", false)
		allowPagination := !opts.StrictOwner

		// Validate mutually exclusive combinations.
		if mode == "exhaustive" && cursor != "" {
			return "cannot combine exhaustive mode with cursor pagination"
		}
		if session && cursor != "" {
			return "cannot combine session mode with cursor pagination"
		}
		if !allowPagination && (cursor != "" || session || mode == "exhaustive") {
			return "memory pagination and exhaustive recall are unavailable in this isolated conversation"
		}

		projectPath := firstNonEmptyMemoryToolString(opts.ProjectPath, toolStringArg(args, "project_path"), toolStringArg(args, "project"))
		category := Category(toolStringArg(args, "category"))
		debug := toolBoolArg(args, "debug", false)

		// --- Dispatch: cursor=xxx → CursorPaginator.NextPage ---
		if cursor != "" {
			paginator := store.Paginator()
			if paginator == nil {
				return "pagination not available"
			}
			result, err := paginator.NextPage(cursor)
			if err != nil {
				return err.Error()
			}
			result.Entries = filterEntriesForToolOwner(result.Entries, opts)
			return formatPaginatedResultForTool(store, query, result, debug)
		}

		// --- Dispatch: mode=exhaustive → Store.RecallExhaustive ---
		if mode == "exhaustive" {
			start := time.Now()
			exhaustiveResult := store.RecallExhaustive(query, category, projectPath, opts.OwnerID)
			if exhaustiveResult != nil {
				exhaustiveResult.Entries = filterEntriesForToolOwner(exhaustiveResult.Entries, opts)
				store.logRecallIfEnabled("tool:exhaustive", query, category, projectPath, []string{opts.OwnerID}, start, exhaustiveResult.Entries)
			}
			return formatExhaustiveResultForTool(store, query, exhaustiveResult, debug)
		}

		// --- Dispatch: session=true → ScrollSessionManager.GetOrCreate + Advance ---
		if session {
			loopID := opts.LoopID
			if loopID == "" {
				loopID = "default"
			}
			sessions := store.ScrollSessions()
			if sessions == nil {
				return "scroll sessions not available"
			}
			sessions.GetOrCreate(loopID, store, query, category, projectPath, opts.OwnerID)
			result, err := sessions.Advance(loopID, perPageTokenBudget, opts.OwnerID)
			if err != nil {
				return err.Error()
			}
			result.Entries = filterEntriesForToolOwner(result.Entries, opts)
			return formatScrollResultForTool(store, query, result, debug)
		}

		// --- Dispatch: no new params + pagination context → CursorPaginator.FirstPage ---
		// When no cursor/mode/session/limit/debug params are given and a LoopID
		// is available (indicating scroll session capability), use CursorPaginator
		// for the initial page. This provides has_more/cursor in the response
		// for subsequent NextPage calls.
		// Without LoopID, fall through to RecallByMode for backward-compatible
		// behavior (preserves trace recording and debug output).
		modeParam := toolStringArg(args, "mode")
		limitParam := toolIntArg(args, "limit", 0)
		if allowPagination && modeParam == "" && limitParam == 0 && !debug && opts.LoopID != "" {
			if paginator := store.Paginator(); paginator != nil {
				result, err := paginator.FirstPage(store, query, category, projectPath, opts.OwnerID)
				if err == nil && result != nil {
					result.Entries = filterEntriesForToolOwner(result.Entries, opts)
					if len(result.Entries) > 0 {
						return formatPaginatedResultForTool(store, query, result, debug)
					}
					if opts.StrictOwner {
						return "No relevant memories found."
					}
				}
				// If FirstPage returns no results or errors, fall through to
				// RecallDynamic for backward-compatible behavior.
			}
		}

		// --- Default: existing RecallDynamic ---
		recall, err := store.RecallByMode(query, category, modeParam, projectPath, limitParam, opts.OwnerID)
		if err != nil {
			return err.Error()
		}
		recall.Entries = filterEntriesForToolOwner(recall.Entries, opts)
		if opts.StrictOwner && opts.AllowArchivedExperience {
			recall.Entries = appendUniqueToolEntries(recall.Entries, store.archivedExperienceEntriesForTool(query, category, projectPath, limitParam)...)
		}
		return FormatRecallResultForTool(store, query, recall, debug, true)

	case MemoryToolActionSave:
		content := toolStringArg(args, "content")
		if content == "" {
			return "missing content parameter"
		}
		category := toolStringArg(args, "category")
		if category == "" {
			category = "user_fact"
		}
		entry := Entry{Content: content, Category: Category(category), Tags: toolStringSliceArg(args, "tags"), OwnerID: opts.OwnerID}
		if len(entry.Tags) == 0 {
			entry.Tags = ExpandQuery(content).Entities
		}
		entry.Title = deriveToolMemoryTitle(content)
		writeContext := opts.WriteContext
		if writeContext.OwnerID == "" {
			writeContext.OwnerID = opts.OwnerID
		}
		if writeContext.ProjectPath == "" {
			writeContext.ProjectPath = opts.ProjectPath
		}
		if writeContext.Source == "" {
			writeContext.Source = "tool"
		}
		writeContext.apply(&entry)
		contextHint := firstNonEmptyMemoryToolString(opts.ContextHint, toolStringArg(args, "_context_hint"))
		decision, err := store.SaveGovernedWithContext(entry, contextHint)
		if err != nil {
			if err == ErrMemoryCandidateRejected {
				return fmt.Sprintf("memory candidate rejected: score=%d reasons=%s", decision.Score, strings.Join(decision.Reasons, "; "))
			}
			return fmt.Sprintf("save memory failed: %s", err.Error())
		}
		if decision.Action != MemoryGovernanceQuarantine {
			_ = store.ApplyVerifiedFact(VerifiedFact{Claim: content, StrictOwner: opts.StrictOwner, WriteContext: writeContext}, opts.OwnerID)
		}
		invalidateToolRecallCaches(store, opts)
		if opts.AfterWrite != nil {
			opts.AfterWrite()
		}
		if decision.Action == MemoryGovernanceQuarantine {
			return FormatMemoryCandidateSavedForTool(content)
		}
		return FormatMemorySavedForTool(content)

	case MemoryToolActionList:
		entries := store.List(Category(toolStringArg(args, "category")), toolStringArg(args, "keyword"))
		entries = filterActiveEntries(entries)
		entries = filterEntriesForToolOwner(entries, opts)
		entries = filterOutDurableTaskManagementEntries(entries)
		if len(entries) == 0 {
			return "No matching memories found."
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Found %d memories\n", len(entries))
		for _, e := range entries {
			fmt.Fprintf(&b, "- [%s] (%s) %s", e.ID, e.Category, e.Content)
			if len(e.Tags) > 0 {
				fmt.Fprintf(&b, " tags=%v", e.Tags)
			}
			b.WriteByte('\n')
		}
		return b.String()

	case MemoryToolActionDelete:
		id := toolStringArg(args, "id")
		if id == "" {
			return "missing id parameter"
		}
		// Archived experience is deliberately shared as read-only distilled
		// knowledge. A session that did not create it must never be able to
		// mutate or erase another session's final experience.
		if strings.TrimSpace(opts.OwnerID) != "" {
			if opts.StrictOwner && store.entryIsArchivedExperience(id) {
				return "archived experience is read-only in this isolated conversation"
			}
			if !store.entryVisibleToToolOwner(id, opts) {
				if opts.StrictOwner {
					return "memory not found in this isolated conversation"
				}
				return "memory not found"
			}
		}
		if err := store.Delete(id); err != nil {
			return fmt.Sprintf("delete memory failed: %s", err.Error())
		}
		invalidateToolRecallCaches(store, opts)
		if opts.AfterWrite != nil {
			opts.AfterWrite()
		}
		return fmt.Sprintf("Memory deleted: %s", id)

	case MemoryToolActionSummary:
		return store.FormatMemorySummaryForOwner(opts.OwnerID, opts.StrictOwner)

	default:
		return fmt.Sprintf("unknown memory action: %s (use save/recall/summary/candidates/derived/derived_surgery/themes/scenes/trace/delete/list)", rawAction)
	}
}

func invalidateToolRecallCaches(store *Store, opts ToolOptions) {
	if store == nil {
		return
	}
	store.InvalidateRecallCaches(opts.OwnerID)
	if !opts.StrictOwner && strings.TrimSpace(opts.OwnerID) != "" {
		store.InvalidateRecallCaches("")
	}
}

func filterActiveEntries(entries []Entry) []Entry {
	if len(entries) == 0 {
		return entries
	}
	filtered := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		if entry.IsActive() {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

func filterEntriesForToolOwner(entries []Entry, opts ToolOptions) []Entry {
	ownerID := strings.TrimSpace(opts.OwnerID)
	if ownerID == "" || len(entries) == 0 {
		return entries
	}
	if opts.StrictOwner {
		filtered := entries[:0]
		for _, entry := range entries {
			if len(filterEntriesForOwner([]Entry{entry}, ownerID, true)) == 1 ||
				(opts.AllowArchivedExperience && isArchivedExperienceEntry(entry)) {
				filtered = append(filtered, entry)
			}
		}
		return filtered
	}
	filtered := entries[:0]
	for _, entry := range entries {
		if opts.AllowArchivedExperience && isArchivedExperienceEntry(entry) {
			filtered = append(filtered, entry)
			continue
		}
		entryOwner := strings.TrimSpace(entry.OwnerID)
		if entryOwner != "" && entryOwner != ownerID {
			continue
		}
		if entry.Boundary != nil && strings.TrimSpace(entry.Boundary.OwnerID) != "" && entry.Boundary.OwnerID != ownerID {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func (s *Store) entryVisibleToToolOwner(id string, opts ToolOptions) bool {
	if s == nil || strings.TrimSpace(id) == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.entries {
		if entry.ID != id {
			continue
		}
		return len(filterEntriesForToolOwner([]Entry{entry}, opts)) == 1
	}
	return false
}

func (s *Store) entryIsArchivedExperience(id string) bool {
	if s == nil || strings.TrimSpace(id) == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.entries {
		if entry.ID == id {
			return isArchivedExperienceEntry(entry)
		}
	}
	return false
}

func (s *Store) archivedExperienceEntriesForTool(query string, category Category, projectPath string, limit int) []Entry {
	if s == nil || (category != "" && MapToCanonical(category) != CategoryProjectKnowledge) {
		return nil
	}
	entries := s.recallDynamicCore(query, CategoryProjectKnowledge, projectPath, projectPath != "")
	filtered := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		if isArchivedExperienceEntry(entry) {
			filtered = append(filtered, entry)
			if limit > 0 && len(filtered) >= limit {
				break
			}
		}
	}
	return filtered
}

func appendUniqueToolEntries(entries []Entry, extra ...Entry) []Entry {
	seen := make(map[string]struct{}, len(entries)+len(extra))
	for _, entry := range entries {
		if entry.ID != "" {
			seen[entry.ID] = struct{}{}
		}
	}
	for _, entry := range extra {
		if entry.ID != "" {
			if _, ok := seen[entry.ID]; ok {
				continue
			}
			seen[entry.ID] = struct{}{}
		}
		entries = append(entries, entry)
	}
	return entries
}

func FormatRecallResultForTool(store *Store, query string, recall ToolRecallResult, debug bool, touch bool) string {
	if recall.Trace.LockTimedOut {
		return "Memory recall timed out because the store was busy.\n" + FormatRecallTraceForTool(recall.Trace)
	}
	if len(recall.Entries) == 0 {
		return "No relevant memories found."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Recalled %d relevant memories\n", len(recall.Entries))
	if debug && recall.Trace.Query == query {
		b.WriteString(FormatRecallTraceForTool(recall.Trace))
	}
	if debug && recall.AdaptivePlan != nil {
		b.WriteString(FormatAdaptiveRecallPlanForTool(*recall.AdaptivePlan))
	}
	if debug && recall.LightMemPlan != nil {
		b.WriteString(FormatLightMemRecallPlanForTool(*recall.LightMemPlan))
	}
	for _, e := range recall.Entries {
		b.WriteString(FormatRecallEntryForTool(e))
		b.WriteByte('\n')
	}
	if touch && store != nil {
		ids := make([]string, 0, len(recall.Entries))
		for _, e := range recall.Entries {
			ids = append(ids, e.ID)
		}
		store.TouchAccess(ids)
	}
	return b.String()
}

// formatPaginatedResultForTool formats a PaginatedResult for the memory tool
// response. Only includes cursor/has_more/page fields when pagination is active.
func formatPaginatedResultForTool(store *Store, query string, result *PaginatedResult, debug bool) string {
	if result == nil || len(result.Entries) == 0 {
		return "No relevant memories found."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Recalled %d relevant memories (page %d)\n", len(result.Entries), result.Page)
	for _, e := range result.Entries {
		b.WriteString(FormatRecallEntryForTool(e))
		b.WriteByte('\n')
	}
	// Response fields: only when activated.
	fmt.Fprintf(&b, "has_more: %v\n", result.HasMore)
	fmt.Fprintf(&b, "page: %d\n", result.Page)
	if result.HasMore && result.Cursor != "" {
		fmt.Fprintf(&b, "cursor: %s\n", result.Cursor)
		b.WriteString(BuildHasMoreHint(result.Cursor))
		b.WriteByte('\n')
	}
	if store != nil {
		ids := make([]string, 0, len(result.Entries))
		for _, e := range result.Entries {
			ids = append(ids, e.ID)
		}
		store.TouchAccess(ids)
	}
	return b.String()
}

// formatExhaustiveResultForTool formats an ExhaustiveResult for the memory tool
// response. Only includes truncated/total_matching fields when caps are hit.
func formatExhaustiveResultForTool(store *Store, query string, result *ExhaustiveResult, debug bool) string {
	if result == nil || len(result.Entries) == 0 {
		return "No relevant memories found."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Recalled %d relevant memories (exhaustive mode)\n", len(result.Entries))
	for _, e := range result.Entries {
		b.WriteString(FormatRecallEntryForTool(e))
		b.WriteByte('\n')
	}
	// Response fields: only when truncated.
	if result.Truncated {
		fmt.Fprintf(&b, "truncated: true\n")
		fmt.Fprintf(&b, "total_matching: %d\n", result.TotalMatching)
		b.WriteString(BuildTruncatedHint(result.TotalMatching))
		b.WriteByte('\n')
	}
	if store != nil {
		ids := make([]string, 0, len(result.Entries))
		for _, e := range result.Entries {
			ids = append(ids, e.ID)
		}
		store.TouchAccess(ids)
	}
	return b.String()
}

// formatScrollResultForTool formats a ScrollResult for the memory tool response.
// Only includes session_exhausted field when session=true is activated.
func formatScrollResultForTool(store *Store, query string, result *ScrollResult, debug bool) string {
	if result == nil {
		return "No relevant memories found."
	}
	if result.SessionExhausted {
		return "session_exhausted: true\n" + HintSessionExhausted
	}
	if len(result.Entries) == 0 {
		return "No relevant memories found."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Recalled %d relevant memories (scroll session)\n", len(result.Entries))
	for _, e := range result.Entries {
		b.WriteString(FormatRecallEntryForTool(e))
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "session_exhausted: false\n")
	if store != nil {
		ids := make([]string, 0, len(result.Entries))
		for _, e := range result.Entries {
			ids = append(ids, e.ID)
		}
		store.TouchAccess(ids)
	}
	return b.String()
}

func FormatAdaptiveRecallPlanForTool(plan AdaptiveRecallPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Adaptive plan: complexity=%s fallback=%v themes=%d expanded=%d\n", plan.Complexity, plan.Fallback, len(plan.SelectedThemes), len(plan.ExpandedEntryIDs))
	fmt.Fprintf(&b, "  budget max_items=%d token_budget=%d\n", plan.Budget.MaxItems, plan.Budget.TokenBudget)
	fmt.Fprintf(&b, "  diversity theme_cap=%d source_cap=%d deferred_theme=%d deferred_source=%d backfilled=%d selected_themes=%d selected_sources=%d selected_theme_coverage=%d/%d->%d reserved=%d\n",
		plan.Diversity.ThemeCap, plan.Diversity.SourceCap, plan.Diversity.DeferredByThemeCap, plan.Diversity.DeferredBySourceCap, plan.Diversity.BackfilledDeferred, plan.Diversity.SelectedThemeCount, plan.Diversity.SelectedSourceCount, plan.Diversity.SelectedThemeCoveredBefore, plan.Diversity.SelectedThemeTargets, plan.Diversity.SelectedThemeCoveredAfter, plan.Diversity.ReservedSelectedThemes)
	for _, facet := range plan.QueryFacets {
		fmt.Fprintf(&b, "  facet %s: %s tokens=%v\n", facet.Kind, facet.Text, facet.Tokens)
	}
	for _, coverage := range plan.FacetCoverage {
		fmt.Fprintf(&b, "  facet_coverage %s: themes=%v expanded=%v\n", coverage.Kind, coverage.SelectedThemeIDs, coverage.ExpandedEntryIDs)
	}
	for _, aggregate := range plan.ThemeAggregates {
		fmt.Fprintf(&b, "  aggregate %s: results=%d seeds=%d expanded=%d tokens=%d facets=%v\n", aggregate.ThemeID, len(aggregate.ResultEntryIDs), len(aggregate.SeedEntryIDs), len(aggregate.ExpandedEntryIDs), aggregate.TokenEstimate, aggregate.MatchedFacets)
		for _, preview := range aggregate.ResultPreviews {
			fmt.Fprintf(&b, "    preview: %s\n", preview)
		}
	}
	for _, theme := range plan.SelectedThemes {
		fmt.Fprintf(&b, "  theme %s: %s (%s facets=%v)\n", theme.ThemeID, theme.Summary, theme.Reason, theme.MatchedFacets)
		for _, ev := range theme.MatchEvidence {
			fmt.Fprintf(&b, "    match %s token=%s entry=%s source=%s preview=%s\n", ev.FacetKind, ev.Token, ev.EntryID, ev.SourceType, ev.ContentPreview)
		}
	}
	for _, ev := range plan.ResultEvidence {
		fmt.Fprintf(&b, "  result #%d %s via %s source=%s theme=%s\n", ev.Rank, ev.EntryID, ev.Reason, ev.SourceType, ev.ThemeID)
	}
	for _, ev := range plan.ExpandedEvidence {
		fmt.Fprintf(&b, "  expanded #%d %s source=%s theme=%s score=%d\n", ev.Rank, ev.EntryID, ev.SourceType, ev.ThemeID, ev.ExpansionScore)
	}
	return b.String()
}

func FormatLightMemRecallPlanForTool(plan LightMemRecallPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "LightMem plan: need_memory=%v reason=%s routes=%d budget=%d/%d\n", plan.NeedMemory, plan.Reason, len(plan.Routes), plan.MaxItems, plan.TokenBudget)
	for _, route := range plan.Routes {
		fmt.Fprintf(&b, "  route %s category=%s budget=%d project=%v candidates=%d reason=%s\n", route.Name, route.Category, route.Budget, route.ProjectScoped, plan.RouteCandidateCounts[route.Name], route.Reason)
	}
	fmt.Fprintf(&b, "  results=%v\n", plan.ResultEntryIDs)
	return b.String()
}

// filterOutDurableTaskManagementEntries keeps sidebar task-management rows out
// of memory-tool listings: they live in the store for ProjectIndex/sidebar use,
// not as browsable memories, and would otherwise flood memory(action=list).
func filterOutDurableTaskManagementEntries(entries []Entry) []Entry {
	if len(entries) == 0 {
		return entries
	}
	out := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		if IsDurableTaskManagementEntry(&entry) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func FormatMemoryCandidatesForTool(store *Store, keyword string, limit int) string {
	if store == nil {
		return "long-term memory is not initialized"
	}
	result := store.MemoryCandidatesForTool(context.Background(), keyword, limit, false)
	return FormatMemoryCandidatesResultForTool(result)
}

func FormatMemoryCandidatesResultForTool(result ToolCandidatesResult) string {
	var b strings.Builder
	if result.Consolidation != nil {
		b.WriteString(FormatCandidateConsolidationForTool(*result.Consolidation))
	}
	b.WriteString(FormatMemoryCandidateSnapshotsForTool(result.Candidates, result.Health))
	return b.String()
}

func FormatMemoryThemesResultForTool(result ToolThemesResult, opts ToolThemesOptions) string {
	if result.MaintenanceResult != nil {
		return FormatThemeMaintenanceResultForTool(*result.MaintenanceResult)
	}
	if opts.Plan {
		return FormatThemeMaintenancePlanForTool(result.Plan, result.Diagnostics, result.Explanations, opts.EvidenceLimit > 0)
	}
	if opts.Diagnose {
		return FormatThemeDiagnosticsForTool(result.Diagnostics, result.Explanations, opts.EvidenceLimit > 0)
	}
	if opts.EvidenceLimit > 0 {
		return FormatThemeExplanationsForTool(result.Explanations, result.Health, result.Stats)
	}
	return FormatThemesForTool(result.Themes, result.Health, result.Stats)
}

func MemoryThemesJSONPayloadForTool(result ToolThemesResult, opts ToolThemesOptions) interface{} {
	if opts.Apply {
		payload := map[string]interface{}{"result": result.MaintenanceResult, "diagnostics": result.Diagnostics, "plan": result.Plan}
		if opts.EvidenceLimit > 0 {
			payload["explanations"] = result.Explanations
		} else {
			payload["themes"] = result.Themes
		}
		return payload
	}
	if opts.Plan {
		payload := map[string]interface{}{"diagnostics": result.Diagnostics, "plan": result.Plan}
		if opts.EvidenceLimit > 0 {
			payload["explanations"] = result.Explanations
		} else {
			payload["themes"] = result.Themes
		}
		return payload
	}
	if opts.Diagnose {
		payload := map[string]interface{}{"diagnostics": result.Diagnostics}
		if opts.EvidenceLimit > 0 {
			payload["explanations"] = result.Explanations
		} else {
			payload["themes"] = result.Themes
		}
		return payload
	}
	if opts.EvidenceLimit > 0 {
		if opts.Stats {
			return map[string]interface{}{"health": result.Health, "explanations": result.Explanations}
		}
		return result.Explanations
	}
	if opts.Stats {
		return map[string]interface{}{"health": result.Health, "themes": result.Themes}
	}
	return result.Themes
}

func FormatMemoryCandidateSnapshotsForTool(candidates []MemoryCandidateSnapshot, health MemoryCandidateHealth) string {
	if len(candidates) == 0 {
		return "No memory candidates found."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Memory candidates: %d (accept=%d quarantine=%d reject=%d stale=%d)\n", health.Total, health.Accept, health.Quarantine, health.Reject, health.Stale)
	for _, candidate := range candidates {
		entry := candidate.Entry
		content := strings.ReplaceAll(entry.Content, "\n", " ")
		if len([]rune(content)) > 120 {
			content = string([]rune(content)[:117]) + "..."
		}
		status := string(entry.Status)
		if entry.Stale {
			status += "/stale"
		}
		fmt.Fprintf(&b, "- [%s] (%s) score=%d action=%s status=%s %s\n", entry.ID, entry.Category, candidate.Decision.Score, candidate.Decision.Action, status, content)
		if len(candidate.Decision.Reasons) > 0 {
			fmt.Fprintf(&b, "  reasons=%s\n", strings.Join(candidate.Decision.Reasons, "; "))
		}
		if len(entry.Tags) > 0 {
			fmt.Fprintf(&b, "  tags=%v\n", entry.Tags)
		}
	}
	return b.String()
}

func FormatSceneIndexForTool(scenes []SceneRecord) string {
	if len(scenes) == 0 {
		return "No project scenes found."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Scene index: %d project(s)\n", len(scenes))
	for i, scene := range scenes {
		fmt.Fprintf(&b, "%d. %s\n", i+1, firstNonEmptyMemoryToolString(scene.Name, scene.ProjectPath))
		fmt.Fprintf(&b, "   project: %s entries=%d\n", scene.ProjectPath, scene.EntryCount)
		if len(scene.WorkflowTypes) > 0 {
			fmt.Fprintf(&b, "   workflows: %s\n", strings.Join(scene.WorkflowTypes, ", "))
		}
		if scene.Preview != "" {
			fmt.Fprintf(&b, "   latest: %s\n", scene.Preview)
		}
		for _, artifact := range scene.RecentArtifacts {
			fmt.Fprintf(&b, "   artifact: %s [%s]", firstNonEmptyMemoryToolString(artifact.Title, artifact.Preview), artifact.SourceType)
			if artifact.SourceURL != "" {
				fmt.Fprintf(&b, " source=%s", artifact.SourceURL)
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func FormatThemesForTool(themes []ThemeNode, health ThemeHealth, includeStats bool) string {
	var b strings.Builder
	if includeStats {
		b.WriteString(FormatThemeHealthForTool(health))
	}
	if len(themes) == 0 {
		b.WriteString("No memory themes found.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "Memory themes: %d\n", len(themes))
	for _, theme := range themes {
		fmt.Fprintf(&b, "- %s members=%d tags=%v summary=%s\n", theme.ID, theme.MemberCount, theme.Tags, theme.Summary)
		if len(theme.Neighbors) > 0 {
			fmt.Fprintf(&b, "  neighbors=%v\n", theme.Neighbors)
		}
	}
	return b.String()
}

func FormatThemeHealthForTool(health ThemeHealth) string {
	return fmt.Sprintf("theme_health: themes=%d active=%d covered=%d uncovered=%d coverage=%.2f avg_size=%.2f max_size=%d neighbor_links=%d isolated=%d duplicate_refs=%d\n",
		health.ThemeCount, health.ActiveEligibleEntries, health.CoveredEntries, health.UncoveredEntries, health.CoverageRate, health.AverageThemeSize, health.MaxThemeSize, health.NeighborLinks, health.IsolatedThemes, health.DuplicateEntryRefs)
}

func FormatThemeExplanationsForTool(explanations []ThemeExplanation, health ThemeHealth, includeStats bool) string {
	if len(explanations) == 0 {
		return FormatThemesForTool(nil, health, includeStats)
	}
	var b strings.Builder
	if includeStats {
		b.WriteString(FormatThemeHealthForTool(health))
	}
	fmt.Fprintf(&b, "Memory themes: %d\n", len(explanations))
	for _, explanation := range explanations {
		theme := explanation.Theme
		fmt.Fprintf(&b, "- %s members=%d cohesion=%.2f tags=%v summary=%s\n", theme.ID, theme.MemberCount, explanation.Cohesion, theme.Tags, theme.Summary)
		for _, ev := range explanation.Evidence {
			fmt.Fprintf(&b, "  evidence %s source=%s sim=%.2f access=%d %s\n", ev.EntryID, ev.SourceType, ev.Similarity, ev.AccessCount, ev.ContentPreview)
			if ev.SourceURL != "" {
				fmt.Fprintf(&b, "    url=%s\n", ev.SourceURL)
			}
		}
	}
	return b.String()
}

func FormatThemeDiagnosticsForTool(report ThemeDiagnosticReport, explanations []ThemeExplanation, includeEvidence bool) string {
	var b strings.Builder
	b.WriteString(FormatThemeHealthForTool(report.Health))
	if len(report.Issues) == 0 {
		b.WriteString("theme_diagnostics: no actionable issues\n")
	} else {
		fmt.Fprintf(&b, "theme_diagnostics: issues=%d\n", len(report.Issues))
		for _, issue := range report.Issues {
			target := firstNonEmptyMemoryToolString(issue.ThemeID, issue.EntryID, "-")
			fmt.Fprintf(&b, "- [%s] %s %s: %s\n", issue.Severity, issue.Kind, target, issue.Message)
			fmt.Fprintf(&b, "  suggestion: %s\n", issue.Suggestion)
		}
	}
	if includeEvidence {
		b.WriteString(FormatThemeExplanationsForTool(explanations, report.Health, false))
	}
	return b.String()
}

func FormatThemeMaintenancePlanForTool(plan ThemeMaintenancePlan, report ThemeDiagnosticReport, explanations []ThemeExplanation, includeEvidence bool) string {
	var b strings.Builder
	b.WriteString(FormatThemeHealthForTool(plan.Health))
	fmt.Fprintf(&b, "theme_diagnostics: issues=%d\n", len(report.Issues))
	if len(plan.Actions) == 0 {
		b.WriteString("theme_maintenance_plan: no actions recommended\n")
	} else {
		fmt.Fprintf(&b, "theme_maintenance_plan: actions=%d\n", len(plan.Actions))
		for _, action := range plan.Actions {
			target := action.ThemeID
			if target == "" {
				target = strings.Join(action.EntryIDs, ",")
			}
			fmt.Fprintf(&b, "- [%s] %s %s\n", action.Priority, action.Action, target)
			fmt.Fprintf(&b, "  reason: %s\n", action.Reason)
			if len(action.IssueKinds) > 0 {
				fmt.Fprintf(&b, "  issues: %s\n", strings.Join(action.IssueKinds, ","))
			}
		}
	}
	if includeEvidence {
		b.WriteString(FormatThemeExplanationsForTool(explanations, plan.Health, false))
	}
	return b.String()
}

func FormatThemeMaintenanceResultForTool(result ThemeMaintenanceResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "theme_maintenance_result: requested=%d rebuilt=%v backfilled=%d coverage=%.2f->%.2f\n", result.RequestedActions, result.RebuiltThemes, result.BackfilledEmbeddings, result.Before.CoverageRate, result.After.CoverageRate)
	if len(result.AppliedActions) > 0 {
		fmt.Fprintf(&b, "applied=%s\n", strings.Join(result.AppliedActions, ","))
	}
	if len(result.SkippedActions) > 0 {
		fmt.Fprintf(&b, "skipped=%s\n", strings.Join(result.SkippedActions, ","))
	}
	if len(result.Errors) > 0 {
		fmt.Fprintf(&b, "errors=%s\n", strings.Join(result.Errors, "; "))
	}
	if len(result.Plan.Actions) > 0 {
		fmt.Fprintf(&b, "planned_actions=%d\n", len(result.Plan.Actions))
	}
	return b.String()
}

func toolStringArg(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func toolBoolArg(args map[string]interface{}, key string, fallback bool) bool {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes", "on":
			return true
		case "false", "0", "no", "off":
			return false
		}
	}
	return fallback
}

func toolIntArg(args map[string]interface{}, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &n); err == nil {
			return n
		}
	}
	return fallback
}

func toolStringSliceArg(args map[string]interface{}, key string) []string {
	if args == nil {
		return nil
	}
	raw, ok := args[key]
	if !ok {
		return nil
	}
	var out []string
	switch v := raw.(type) {
	case []string:
		out = append(out, v...)
	case []interface{}:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		for _, item := range strings.Split(v, ",") {
			if item = strings.TrimSpace(item); item != "" {
				out = append(out, item)
			}
		}
	}
	return out
}

func deriveToolMemoryTitle(content string) string {
	for _, line := range strings.SplitN(content, "\n", 10) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimPrefix(strings.TrimPrefix(line, "## "), "# ")
		if runes := []rune(line); len(runes) > 60 {
			return string(runes[:60])
		}
		return line
	}
	return ""
}

func firstNonEmptyMemoryToolString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
