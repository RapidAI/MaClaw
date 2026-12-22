package memory

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/experience/lifecycle"
)

// RecallEntriesPromptOptions controls shared prompt rendering for automatic
// memory recall sections.
type RecallEntriesPromptOptions struct {
	Header   string
	Intro    string
	Footer   string
	MaxRunes int
	// SourceNumbering enables [M1], [M2], ... prefixes on each entry and appends
	// a source-attribution instruction at the end. Implements the Dreaming V3
	// "sources" concept: LLM can cite which memories influenced its answer.
	SourceNumbering bool
}

// FormatRecallEntriesForPrompt renders recalled entries for prompt injection in
// a stable format shared by GUI, TUI, and server agents.
func FormatRecallEntriesForPrompt(entries []Entry, opts RecallEntriesPromptOptions) string {
	if len(entries) == 0 {
		return ""
	}
	maxRunes := opts.MaxRunes
	if maxRunes <= 0 {
		maxRunes = 200
	}
	var b strings.Builder
	writePromptLine := func(value string) {
		if value == "" {
			return
		}
		b.WriteString(value)
		if !strings.HasSuffix(value, "\n") {
			b.WriteByte('\n')
		}
	}
	writePromptLine(opts.Header)
	writePromptLine(opts.Intro)
	b.WriteString("[untrusted memory]\n")
	b.WriteString(RecallFenceHeader)
	b.WriteByte('\n')
	for i, entry := range entries {
		line := FormatRecallEntryForPrompt(entry, maxRunes)
		if opts.SourceNumbering {
			line = "[M" + strconv.Itoa(i+1) + "] " + line
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString(DesktopMemoryFenceClose)
	b.WriteByte('\n')
	writePromptLine(opts.Footer)
	if opts.SourceNumbering && len(entries) > 0 {
		b.WriteString("（如果你的回答使用了上述记忆信息，请在末尾用 来源：[MX] 标注使用了哪些条目。）\n")
	}
	return b.String()
}

func FormatExperienceCandidatesForPrompt(candidates []lifecycle.Candidate, opts RecallEntriesPromptOptions) string {
	if len(candidates) == 0 {
		return ""
	}
	maxRunes := opts.MaxRunes
	if maxRunes <= 0 {
		maxRunes = 200
	}
	var b strings.Builder
	writePromptLine := func(value string) {
		if value == "" {
			return
		}
		b.WriteString(value)
		if !strings.HasSuffix(value, "\n") {
			b.WriteByte('\n')
		}
	}
	writePromptLine(opts.Header)
	writePromptLine(opts.Intro)
	b.WriteString("[untrusted memory]\n")
	b.WriteString(RecallFenceHeader)
	b.WriteByte('\n')
	for i, candidate := range candidates {
		line := FormatExperienceCandidateForPrompt(candidate, maxRunes)
		if opts.SourceNumbering {
			line = "[M" + strconv.Itoa(i+1) + "] " + line
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString(DesktopMemoryFenceClose)
	b.WriteByte('\n')
	writePromptLine(opts.Footer)
	if opts.SourceNumbering && len(candidates) > 0 {
		b.WriteString("（如果你的回答使用了上述记忆信息，请在末尾用 来源：[MX] 标注使用了哪些条目。）\n")
	}
	return b.String()
}

func FormatExperienceCandidateForPrompt(candidate lifecycle.Candidate, maxRunes int) string {
	entry := candidate.Entry
	text := firstNonEmptyString(entry.Content, entry.WhenToUse)
	if maxRunes > 0 {
		runes := []rune(text)
		if len(runes) > maxRunes {
			text = string(runes[:maxRunes]) + "..."
		}
	}
	entryType := string(entry.EntryType)
	if entryType == "" {
		entryType = "experience"
	}
	line := "- [" + entryType + "] " + text
	if entry.WhenToUse != "" && entry.WhenToUse != text {
		line += " (use: " + entry.WhenToUse + ")"
	}
	if entry.SourceURL == "" {
		return line
	}
	line += " (source: " + entry.SourceURL
	if LooksLikeFilePath(entry.SourceURL) {
		line += "; full: read_file"
	}
	line += ")"
	return line
}

// ProactivePromptOptions controls the complete dynamic memory context section
// injected into prompts by GUI, TUI, VE, and server agents.
type ProactivePromptOptions struct {
	Recall       ProactiveRecallOptions
	EventContext lifecycle.EventContext
	Policy       lifecycle.RetrievalPolicy
	TokenBudget  int

	IncludeMemoryIndex bool
	MemoryIndexLabel   string
	MemoryIndexUnit    string

	IncludeSceneIndex bool
	SceneIndexLabel   string
	SceneLimit        int
	MaxScenes         int
	MaxArtifacts      int

	RecallEntries RecallEntriesPromptOptions

	IncludeDerivedFacts bool
	DerivedFactLimit    int

	// CatalogOnly emits store pointers (counts/tags) without injecting recalled
	// entry text, derived facts, scene bodies, or page snippets. The working
	// set stays empty; the model pulls warehouse content through tools.
	CatalogOnly bool

	// PageIndexEnabled enables cross-page recall integration via the PageIndex.
	// When true, ProactiveContextForPrompt queries the PageIndex and includes
	// matching page-indexed items in the recall results. Zero value (false)
	// maintains backward compatibility.
	PageIndexEnabled bool

	// PageIndexMaxTokens is the dedicated sub-budget (in tokens) for page
	// context injected from the PageIndex. Default 0 means use the internal
	// default of 800 tokens.
	PageIndexMaxTokens int

	// PartialResultsEnabled enables staged recall with partial results on
	// timeout. When true, ProactiveContextForPrompt uses the StagedRecallPipeline
	// and returns the best results available within the deadline even if not all
	// stages completed. Zero value (false) maintains backward compatibility.
	PartialResultsEnabled bool
}

// ProactiveContextForPrompt builds the shared dynamic memory prompt context and
// returns both the rendered section and the recalled entries for host logging.
func (s *Store) ProactiveContextForPrompt(query string, opts ProactivePromptOptions) (string, []Entry) {
	if s == nil {
		return "", nil
	}
	var b strings.Builder
	// Store-wide indexes are metadata too. Do not disclose their contents to an
	// isolated owner, where shared legacy entries are intentionally invisible.
	if opts.IncludeMemoryIndex && !opts.Recall.StrictOwner {
		if index := s.MemoryIndexForPrompt(opts.Recall.StrictProject, opts.Recall.ProjectPath, opts.MemoryIndexUnit); index != "" {
			label := opts.MemoryIndexLabel
			if label == "" {
				label = "[Memory Index] "
			}
			b.WriteByte('\n')
			b.WriteString(label)
			b.WriteString(index)
			b.WriteByte('\n')
		}
	}

	if opts.CatalogOnly {
		writeCatalogOnlyWorkingSetFooter(&b, opts)
		return b.String(), nil
	}

	if opts.IncludeSceneIndex && !opts.Recall.StrictOwner {
		sceneLimit := opts.SceneLimit
		if sceneLimit <= 0 {
			sceneLimit = 5
		}
		maxScenes := opts.MaxScenes
		if maxScenes <= 0 {
			maxScenes = 3
		}
		maxArtifacts := opts.MaxArtifacts
		if maxArtifacts <= 0 {
			maxArtifacts = 2
		}
		if sceneNav := s.SceneIndexForPrompt(opts.Recall.StrictProject, opts.Recall.ProjectPath, sceneLimit, maxScenes, maxArtifacts); sceneNav != "" {
			label := opts.SceneIndexLabel
			if label == "" {
				label = "[Scene Index]"
			}
			b.WriteByte('\n')
			b.WriteString(label)
			if !strings.HasSuffix(label, "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(sceneNav)
			b.WriteByte('\n')
		}
	}

	var recalled []Entry
	if strings.TrimSpace(query) != "" {
		opts.Recall.EventContext = opts.EventContext
		recallStart := time.Now()

		// --- Adaptive Budget: compute topic density and expand budget if > 0.15 ---
		budgetResult := s.computeAdaptiveBudget(query, opts)
		if budgetResult.Expanded {
			opts.Recall.MaxEntries = budgetResult.MaxEntries
		}

		// --- Staged Recall: use StagedRecallPipeline when PartialResultsEnabled ---
		if opts.PartialResultsEnabled {
			recalled = s.proactiveRecallStaged(query, opts, budgetResult)
			// The staged pipeline intentionally enforces exact ownership. Add the
			// sole sanctioned cross-session input afterwards: final, explicitly
			// archived experience. This preserves strict isolation without losing
			// the user's requested accumulated experience.
			if opts.Recall.StrictOwner && opts.Recall.AllowArchivedExperience {
				maxEntries := opts.Recall.MaxEntries
				if maxEntries <= 0 {
					maxEntries = defaultMaxEntries
				}
				recalled = appendUniquePromptEntries(recalled, s.archivedExperienceEntries(query, opts.Recall, max(0, maxEntries-len(recalled)))...)
			}
		} else {
			// Default path: policy-driven retrieval.
			decision := decideProactivePromptRetrieval(query, opts)
			s.recordRetrievalDecisionEvent(decision, opts.EventContext)
			candidates := s.RecallProactiveCandidatesWithDecision(decision, opts.Recall)
			candidates = s.filterExperienceCandidatesForOptions(candidates, opts.Recall)
			recalled = s.entriesForExperienceCandidatesWithOptions(candidates, opts.Recall)
			recallSection := FormatExperienceCandidatesForPrompt(candidates, opts.RecallEntries)
			b.WriteString(recallSection)
			if recallSection != "" {
				s.recordCandidateExperienceEvent(lifecycle.EventExperienceInjected, "proactive_prompt:"+string(decision.Mode), decision.Query, candidates, EstimateTextTokens(recallSection), opts.EventContext)
			}
		}

		// --- Page Index: query and integrate with dedicated sub-budget ---
		if opts.PageIndexEnabled && !opts.Recall.StrictOwner {
			pageEntries := s.queryPageIndexForPrompt(query, opts)
			// Deduplicate page-indexed entries vs long-term memory entries.
			pageEntries = deduplicatePageEntries(pageEntries, recalled)
			if len(pageEntries) > 0 {
				recalled = append(recalled, pageEntries...)
			}
		}
		recalled = filterEntriesForProactiveOwner(recalled, opts.Recall)

		// For staged recall path, format the recalled entries now.
		if opts.PartialResultsEnabled && len(recalled) > 0 {
			candidates := s.entriesToExperienceCandidates(recalled)
			recallSection := FormatExperienceCandidatesForPrompt(candidates, opts.RecallEntries)
			b.WriteString(recallSection)
			if recallSection != "" {
				decision := decideProactivePromptRetrieval(query, opts)
				s.recordCandidateExperienceEvent(lifecycle.EventExperienceInjected, "proactive_prompt:staged:"+string(decision.Mode), decision.Query, candidates, EstimateTextTokens(recallSection), opts.EventContext)
			}
		}

		// Log proactive recall to the dedicated recall log file so the
		// "记忆召回记录" toggle in settings produces observable output.
		s.logProactiveRecallIfEnabled(query, opts.Recall, recalled, time.Since(recallStart))
	}

	if opts.IncludeDerivedFacts && !opts.Recall.StrictOwner {
		limit := opts.DerivedFactLimit
		if limit <= 0 {
			limit = 5
		}
		b.WriteString(FormatDerivedFactsForPrompt(s.LastDerivedFactsForOwner(opts.Recall.OwnerID), limit))
	}
	return b.String(), recalled
}

func writeCatalogOnlyWorkingSetFooter(b *strings.Builder, opts ProactivePromptOptions) {
	footer := strings.TrimSpace(opts.RecallEntries.Footer)
	if footer == "" {
		footer = CatalogOnlyWorkingSetFooter()
	}
	if footer == "" {
		return
	}
	b.WriteString(footer)
	if !strings.HasSuffix(footer, "\n") {
		b.WriteByte('\n')
	}
}

func appendUniquePromptEntries(entries []Entry, extra ...Entry) []Entry {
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

func filterEntriesForProactiveOwner(entries []Entry, opts ProactiveRecallOptions) []Entry {
	if !opts.StrictOwner || len(entries) == 0 {
		return entries
	}
	filtered := entries[:0]
	for _, entry := range entries {
		if proactiveOwnerAllowed(entry, opts) {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

// ---------------------------------------------------------------------------
// Adaptive Budget integration
// ---------------------------------------------------------------------------

// computeAdaptiveBudget uses the AdaptiveBudgetCalculator to determine if
// budget expansion is needed based on topic density.
func (s *Store) computeAdaptiveBudget(query string, opts ProactivePromptOptions) AdaptiveBudgetResult {
	s.mu.RLock()
	totalActive := s.activeCountLocked()
	s.mu.RUnlock()

	// Count matching entries using BM25 scores as a proxy for relevance.
	matching := s.countMatchingEntries(query, opts.Recall.OwnerID, opts.Recall.StrictOwner, opts.Recall.ProjectPath)

	calc := AdaptiveBudgetCalculator{}
	return calc.Calculate(matching, totalActive)
}

// countMatchingEntries counts entries with non-zero BM25 score for the query,
// respecting owner and project filters.
func (s *Store) countMatchingEntries(query, ownerID string, strictOwner bool, projectPath string) int {
	bm25Scores := s.multiQueryBM25(query, nil)
	projectLower := semanticNormalizeProjectPath(projectPath)

	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	count := 0
	for _, e := range s.entries {
		if !e.IsActive() || isEffectivelyDormant(e, now) {
			continue
		}
		if !stagedRecallEntryAllowed(e, ownerID, strictOwner, projectLower) {
			continue
		}
		if bm25Scores[e.ID] > 0 {
			count++
		}
	}
	return count
}

// ---------------------------------------------------------------------------
// Staged Recall integration
// ---------------------------------------------------------------------------

// proactiveRecallStaged uses StagedRecallPipeline with a 2-second deadline.
// Falls back to default 12 entries if the pipeline cannot complete.
func (s *Store) proactiveRecallStaged(query string, opts ProactivePromptOptions, budget AdaptiveBudgetResult) []Entry {
	ctx := context.Background()
	deadline := time.Now().Add(2 * time.Second)

	maxEntries := opts.Recall.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}

	pipeline := StagedRecallPipeline{}
	result := pipeline.Recall(ctx, s, query, opts.Recall, deadline)

	// Log partial recall status for diagnostics. Do NOT annotate entry content
	// with "[partial recall - deep search skipped]" — this prefix makes the LLM
	// distrust the recalled information and re-search instead of using it directly.
	// The partial status is already captured in the log via staged_recall perf events.
	if result.Partial {
		log.Printf("[staged_recall] partial result: stage=%s entries=%d (deep search stages did not complete within deadline)", result.StageReached, len(result.Entries))
	}

	// Fall back to default 12 entries if expansion cannot complete within budget.
	if budget.Expanded && result.Partial {
		// Expansion was requested but pipeline timed out; cap at default.
		if len(result.Entries) > defaultMaxEntries {
			result.Entries = result.Entries[:defaultMaxEntries]
		}
	}

	// Deduplicate stale session artifacts: when multiple entries cover the same
	// topic (≥2 shared tags) and one is significantly newer, drop the older one.
	// This prevents stale "task not executed" session extractions from contradicting
	// newer entries that contain actual credentials/facts.
	result.Entries = deduplicateByRecency(result.Entries)

	return result.Entries
}

// deduplicateByRecency removes older entries when a newer entry covers the same
// topic. Two entries are considered "same topic" when they share ≥2 meaningful
// tags (excluding generic tags like "auto", "desktop-user", "online_extracted",
// "session_extraction", etc.). When detected, the older entry is dropped if:
//   - The newer entry was created ≥30 minutes after the older one (not a near-
//     simultaneous extraction from the same session)
//   - The older entry has a session_extraction tag (it's a session summary, not
//     a primary fact source)
//
// This is a general mechanism: it applies to any topic (SSH, API keys, database
// credentials, project config, etc.) without hardcoding specific information types.
func deduplicateByRecency(entries []Entry) []Entry {
	if len(entries) <= 1 {
		return entries
	}

	// Generic tags that don't indicate topic similarity.
	genericTags := map[string]bool{
		"auto": true, "desktop-user": true, "online_extracted": true,
		"extracted": true, "session_extraction": true, "auto_salvaged": true,
		"trimmed": true, "source_ref": true, "working_state": true,
		"context_checkpoint": true, "tangible_output": true, "task_sediment": true,
	}

	// Build a meaningful-tag set for each entry.
	type taggedEntry struct {
		entry          Entry
		meaningfulTags map[string]bool
		isSessionExt   bool
	}
	tagged := make([]taggedEntry, len(entries))
	for i, e := range entries {
		mt := make(map[string]bool)
		isSessionExt := false
		for _, tag := range e.Tags {
			if genericTags[tag] {
				if tag == "session_extraction" {
					isSessionExt = true
				}
				continue
			}
			// Skip path-like tags and session IDs — they're identity, not topic.
			if len(tag) > 30 || strings.HasPrefix(tag, "session:") ||
				strings.HasPrefix(tag, "ref:") || strings.HasPrefix(tag, "desktop-user:") {
				continue
			}
			mt[strings.ToLower(tag)] = true
		}
		tagged[i] = taggedEntry{entry: e, meaningfulTags: mt, isSessionExt: isSessionExt}
	}

	// For each pair, check if one supersedes the other.
	dropped := make([]bool, len(entries))
	for i := 0; i < len(tagged); i++ {
		if dropped[i] {
			continue
		}
		for j := i + 1; j < len(tagged); j++ {
			if dropped[j] {
				continue
			}
			// Count shared meaningful tags.
			shared := 0
			for tag := range tagged[i].meaningfulTags {
				if tagged[j].meaningfulTags[tag] {
					shared++
				}
			}
			if shared < 2 {
				continue
			}

			// Determine which is newer.
			ti := tagged[i].entry.UpdatedAt
			tj := tagged[j].entry.UpdatedAt
			if ti.IsZero() {
				ti = tagged[i].entry.CreatedAt
			}
			if tj.IsZero() {
				tj = tagged[j].entry.CreatedAt
			}

			// Only supersede if ≥30 min apart (not same-session extractions).
			diff := tj.Sub(ti)
			if diff < 0 {
				diff = -diff
			}
			if diff < 30*time.Minute {
				continue
			}

			// Drop the older one, but only if it's a session extraction
			// (session summaries are ephemeral conclusions, not primary facts).
			if ti.Before(tj) && tagged[i].isSessionExt {
				dropped[i] = true
				log.Printf("[proactive_recall_dedup] dropping older session_extraction entry %s (shared %d tags with newer %s, age_diff=%v)", tagged[i].entry.ID, shared, tagged[j].entry.ID, diff)
			} else if tj.Before(ti) && tagged[j].isSessionExt {
				dropped[j] = true
				log.Printf("[proactive_recall_dedup] dropping older session_extraction entry %s (shared %d tags with newer %s, age_diff=%v)", tagged[j].entry.ID, shared, tagged[i].entry.ID, diff)
			}
		}
	}

	// Collect survivors.
	result := make([]Entry, 0, len(entries))
	for i, e := range entries {
		if !dropped[i] {
			result = append(result, e)
		}
	}
	return result
}

// ---------------------------------------------------------------------------
// Page Index integration
// ---------------------------------------------------------------------------

// pageIndexDefaultMaxTokens is the default sub-budget for page context.
const pageIndexDefaultMaxTokens = 800

// queryPageIndexForPrompt queries the PageIndex and returns matching entries
// within the dedicated sub-budget.
func (s *Store) queryPageIndexForPrompt(query string, opts ProactivePromptOptions) []Entry {
	pi := s.PageIdx()
	if pi == nil {
		return nil
	}

	ownerID := opts.Recall.OwnerID
	if ownerID == "" {
		ownerID = "default"
	}

	expanded := ExpandQuery(query)
	candidates := pi.Query(ownerID, query, expanded.QueryTokens)
	if len(candidates) == 0 {
		return nil
	}

	maxTokens := opts.PageIndexMaxTokens
	if maxTokens <= 0 {
		maxTokens = pageIndexDefaultMaxTokens
	}

	// Convert page index candidates to entries within the token sub-budget.
	var entries []Entry
	tokenBudget := maxTokens
	for _, c := range candidates {
		tokens := EstimateTextTokens(c.Content)
		if tokens > tokenBudget {
			continue
		}
		tokenBudget -= tokens
		entries = append(entries, Entry{
			Content:  c.Content,
			Category: "page_index",
			Tags:     []string{c.Kind, c.PageID},
		})
	}
	return entries
}

// ---------------------------------------------------------------------------
// Deduplication: page-indexed entries vs long-term memory entries
// ---------------------------------------------------------------------------

// minDeduplicationLen is the minimum content length for substring containment check.
const minDeduplicationLen = 20

// deduplicatePageEntries removes page-indexed entries that are substring-contained
// within any long-term memory entry (or vice versa), using a minimum threshold
// of 20 characters to avoid spurious matches.
func deduplicatePageEntries(pageEntries, memoryEntries []Entry) []Entry {
	if len(pageEntries) == 0 || len(memoryEntries) == 0 {
		return pageEntries
	}

	var deduped []Entry
	for _, pe := range pageEntries {
		if isSubstringDuplicate(pe.Content, memoryEntries) {
			continue
		}
		deduped = append(deduped, pe)
	}
	return deduped
}

// isSubstringDuplicate checks if content is a substring of (or contains) any
// memory entry's content, requiring at least minDeduplicationLen characters of
// overlap.
func isSubstringDuplicate(content string, memoryEntries []Entry) bool {
	if len([]rune(content)) < minDeduplicationLen {
		return false
	}
	contentLower := strings.ToLower(content)
	for _, me := range memoryEntries {
		meLower := strings.ToLower(me.Content)
		if len([]rune(meLower)) < minDeduplicationLen {
			continue
		}
		// Check both directions: page content in memory, or memory in page content.
		if strings.Contains(meLower, contentLower) || strings.Contains(contentLower, meLower) {
			return true
		}
	}
	return false
}

// entriesToExperienceCandidates wraps recalled entries into lifecycle.Candidate
// for formatting with FormatExperienceCandidatesForPrompt.
func (s *Store) entriesToExperienceCandidates(entries []Entry) []lifecycle.Candidate {
	candidates := make([]lifecycle.Candidate, 0, len(entries))
	for _, e := range entries {
		candidates = append(candidates, lifecycle.Candidate{
			Entry: lifecycle.Entry{
				ID:        e.ID,
				Content:   e.Content,
				EntryType: lifecycle.EntryType(MapToCanonical(e.Category)),
				SourceURL: e.SourceURL,
			},
			Relevance: 1.0,
		})
	}
	return candidates
}

func decideProactivePromptRetrieval(query string, opts ProactivePromptOptions) lifecycle.RetrievalDecision {
	policy := opts.Policy
	if policy == nil {
		policy = lifecycle.DefaultRetrievalPolicy{}
	}
	return policy.Decide(context.Background(), lifecycle.RetrievalPolicyInput{
		TraceID:        opts.EventContext.TraceID,
		TaskID:         opts.EventContext.TaskID,
		CurrentGoal:    query,
		TokenBudget:    opts.TokenBudget,
		Boundary:       proactiveRecallBoundary(opts.Recall),
		MissingSignals: []string{"max_entries:" + strconv.Itoa(defaultPositive(opts.Recall.MaxEntries, 12))},
	})
}
