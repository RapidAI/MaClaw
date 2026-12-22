package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/fileutil"
)

// LLMChatCaller abstracts the LLM chat call needed by the compressor for
// multi-message (system+user) prompts. This is richer than LLMSummarizer
// because the compressor needs system prompts.
type LLMChatCaller interface {
	// ChatCall sends messages to the LLM and returns the assistant reply text.
	ChatCall(messages []map[string]string) (string, error)
	// IsConfigured reports whether the LLM backend is ready.
	IsConfigured() bool
}

// ContextualLLMChatCaller is implemented by LLM adapters that can honor caller
// cancellation and deadlines. Background memory work should prefer it so a new
// foreground agent turn can abort stale post-processing promptly.
type ContextualLLMChatCaller interface {
	LLMChatCaller
	ChatCallContext(ctx context.Context, messages []map[string]string) (string, error)
}

var ErrLLMCallBudgetExhausted = errors.New("memory LLM call budget exhausted")

type llmCallBudgetContextKey struct{}

type LLMCallBudget struct {
	mu        sync.Mutex
	remaining int
	used      int
	exhausted bool
}

func NewLLMCallBudget(maxCalls int) *LLMCallBudget {
	if maxCalls < 0 {
		maxCalls = 0
	}
	return &LLMCallBudget{remaining: maxCalls}
}

func WithLLMCallBudget(ctx context.Context, budget *LLMCallBudget) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if budget == nil {
		return ctx
	}
	return context.WithValue(ctx, llmCallBudgetContextKey{}, budget)
}

func LLMCallBudgetFromContext(ctx context.Context) (*LLMCallBudget, bool) {
	if ctx == nil {
		return nil, false
	}
	budget, ok := ctx.Value(llmCallBudgetContextKey{}).(*LLMCallBudget)
	return budget, ok && budget != nil
}

func (b *LLMCallBudget) TryConsume() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.remaining <= 0 {
		b.exhausted = true
		return false
	}
	b.remaining--
	b.used++
	return true
}

func (b *LLMCallBudget) Snapshot() (used, remaining int, exhausted bool) {
	if b == nil {
		return 0, 0, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used, b.remaining, b.exhausted
}

func (b *LLMCallBudget) Depleted() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.remaining <= 0
}

func chatCallWithContext(ctx context.Context, llm LLMChatCaller, messages []map[string]string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	default:
	}
	if budget, ok := LLMCallBudgetFromContext(ctx); ok && !budget.TryConsume() {
		return "", ErrLLMCallBudgetExhausted
	}
	if contextual, ok := llm.(ContextualLLMChatCaller); ok {
		return contextual.ChatCallContext(ctx, messages)
	}
	// Fallback for LLM callers that don't support context cancellation:
	// run the blocking ChatCall in a goroutine so we can still respect ctx
	// cancellation. This prevents a cancelled pipeline from being stuck
	// waiting for an in-flight HTTP request to timeout naturally (60-120s).
	type callResult struct {
		text string
		err  error
	}
	ch := make(chan callResult, 1)
	go func() {
		text, err := llm.ChatCall(messages)
		ch <- callResult{text, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-ch:
		return r.text, r.err
	}
}

// LLMConfigRefresher optionally refreshes the LLM config. Implementations
// that wrap a mutable config source can implement this.
type LLMConfigRefresher interface {
	RefreshConfig()
}

// maxConsecutiveCompressFailures is the circuit breaker threshold.
// After this many consecutive failures, the background loop stops retrying
// until the next scheduled cycle (inspired by Claude Code's autocompact).
const maxConsecutiveCompressFailures = 3

// Compressor compresses long memory entries via LLM and manages backups.
type Compressor struct {
	store         *Store
	llm           LLMChatCaller
	emitter       corelib.EventEmitter
	minContentLen int
	maxBackups    int
	gcThreshold   int

	operationMu           sync.Mutex
	backupMu              sync.Mutex
	mu                    sync.Mutex
	running               bool
	cancelFn              context.CancelFunc
	lastRun               time.Time
	lastResult            *CompressResult
	lastError             string
	experienceProtection  string
	compressCount         int
	consecutiveFailures   int  // circuit breaker: consecutive compress failures
	circuitBreakerTripped bool // true when failures >= maxConsecutiveCompressFailures
}

// NewCompressor creates a Compressor.
func NewCompressor(store *Store, llm LLMChatCaller, emitter corelib.EventEmitter) *Compressor {
	return &Compressor{
		store:         store,
		llm:           llm,
		emitter:       emitter,
		minContentLen: 200,
		gcThreshold:   450,
	}
}

// SetLLM rewires the LLM used to build compact prompt projections.
func (mc *Compressor) SetLLM(llm LLMChatCaller) {
	mc.mu.Lock()
	mc.llm = llm
	mc.mu.Unlock()
}

// SetExperienceProtectionSamples installs a bounded, read-only prompt prelude
// from the memory experience distiller. It does not change compression
// eligibility; it only tells LLM-backed maintenance which concrete evidence is
// unsafe to flatten.
func (mc *Compressor) SetExperienceProtectionSamples(samples []ProtectedExperienceCandidate) {
	mc.mu.Lock()
	mc.experienceProtection = FormatExperienceProtectionPrompt(samples)
	mc.mu.Unlock()
}

func (mc *Compressor) experienceProtectionPrompt() string {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.experienceProtection
}

// SetGCThreshold sets the active entry count threshold that triggers GC.
func (mc *Compressor) SetGCThreshold(n int) {
	mc.gcThreshold = n
}

// Compress performs exact dedup and builds compact prompt projections.
// Canonical Content is never rewritten: repeated lossy compression would make
// facts decay on every maintenance cycle and could not be recovered by recall.
func (mc *Compressor) Compress(ctx context.Context) (*CompressResult, error) {
	if mc.store == nil {
		return nil, fmt.Errorf("memory store is nil")
	}
	mc.mu.Lock()
	mc.compressCount++
	mc.mu.Unlock()
	defer func() {
		mc.mu.Lock()
		mc.compressCount--
		mc.mu.Unlock()
	}()
	mc.operationMu.Lock()
	defer mc.operationMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	backupName, err := mc.createBackup()
	if err != nil {
		return nil, fmt.Errorf("failed to create backup: %w", err)
	}

	result := &CompressResult{
		BackupName:   backupName,
		TotalEntries: mc.entryCount(),
	}

	deduped, dedupErr := mc.dedupWithError()
	result.DedupCount = deduped
	if dedupErr != nil {
		result.ErrorCount++
	}

	// Deterministic task_artifact hygiene runs after backup + dedup and before
	// LLM projection so manual "Compress Memories" / memory tool compress
	// actions immediately reclaim redundant conversation_trim_ref and excess
	// session_start_extraction bloat without wasting LLM calls on them.
	if hygiene := mc.store.PruneRedundantTaskArtifacts(); hygiene.TotalAffected() > 0 {
		result.DedupCount += hygiene.DedupRemoved
		result.ArchivedCount += hygiene.TrimRefsArchived + hygiene.SessionSummariesCapped
	}

	if mc.llm != nil && mc.llm.IsConfigured() {
		mc.store.mu.RLock()
		var candidates []Entry
		for _, e := range mc.store.entries {
			if !e.IsActive() || e.Category.IsProtected() || e.Pinned || e.CompactForm != "" || IsDurableTaskManagementEntry(&e) {
				continue
			}
			if len([]rune(e.Content)) >= mc.minContentLen {
				candidates = append(candidates, e)
			}
		}
		mc.store.mu.RUnlock()

		for _, entry := range candidates {
			select {
			case <-ctx.Done():
				return result, ctx.Err()
			default:
			}

			compact, err := mc.compactOneEntry(ctx, entry.Content, entry.Category)
			if err != nil {
				result.ErrorCount++
				continue
			}
			if compact == "" || len([]rune(compact)) >= len([]rune(entry.Content)) {
				result.SkippedCount++
				continue
			}

			updated := entry
			updated.CompactForm = compact
			applied, err := mc.store.UpdateEntriesAndDeleteIDsIfUnchanged([]Entry{updated}, nil, entryExpectations([]Entry{entry}))
			if err != nil {
				result.ErrorCount++
				continue
			}
			if !applied {
				result.SkippedCount++
				continue
			}
			result.CompressedCount++
			result.SavedChars += len([]rune(entry.Content)) - len([]rune(compact))
		}
	}

	result.TotalEntries = mc.entryCount()

	if mc.llm != nil && mc.llm.IsConfigured() {
		mc.backfillCompactForms(ctx)
	}

	return result, nil
}

func entryExpectations(entries []Entry) map[string]Entry {
	expected := make(map[string]Entry, len(entries))
	for _, entry := range entries {
		expected[entry.ID] = entry
	}
	return expected
}

// ---------------------------------------------------------------------------
// CompactForm backfill
// ---------------------------------------------------------------------------

// backfillCompactForms generates CompactForm for entries missing it.
// Processes up to 30 entries per cycle to limit LLM calls.
func (mc *Compressor) backfillCompactForms(ctx context.Context) {
	mc.store.mu.RLock()
	type pending struct {
		id       string
		content  string
		cat      Category
		expected Entry
	}
	var todo []pending
	for _, e := range mc.store.entries {
		if e.IsActive() && e.CompactForm == "" && len([]rune(e.Content)) > 20 && !e.Category.IsProtected() && !IsDurableTaskManagementEntry(&e) {
			todo = append(todo, pending{id: e.ID, content: e.Content, cat: e.Category, expected: e})
		}
	}
	mc.store.mu.RUnlock()

	if len(todo) == 0 {
		return
	}
	if len(todo) > 30 {
		todo = todo[:30]
	}

	updates := make([]Entry, 0, len(todo))
	expectedEntries := make(map[string]Entry, len(todo))
	for _, p := range todo {
		select {
		case <-ctx.Done():
			goto done
		default:
		}

		compact, err := mc.compactOneEntry(ctx, p.content, p.cat)
		if err != nil || compact == "" {
			continue
		}
		if len([]rune(compact)) >= len([]rune(p.content)) {
			continue
		}

		mc.store.mu.RLock()
		for i := range mc.store.entries {
			current := mc.store.entries[i]
			if current.ID == p.id && current.CompactForm == "" && entryMatchesExpectation(current, map[string]Entry{p.id: p.expected}, p.id) {
				updated := current
				updated.CompactForm = compact
				updates = append(updates, updated)
				expectedEntries[p.id] = p.expected
				break
			}
		}
		mc.store.mu.RUnlock()
	}
done:

	if len(updates) > 0 {
		applied, err := mc.store.UpdateEntriesAndDeleteIDsIfUnchanged(updates, nil, expectedEntries)
		if err != nil {
			log.Printf("[memory_compact] persist compact forms: %v", err)
			return
		}
		if applied {
			log.Printf("[memory_compact] backfilled %d/%d compact forms", len(updates), len(todo))
		}
	}
}

// compactOneEntry asks the LLM to produce a minimal representation of a memory
// entry for context injection. The result should be ≤50% of the original length.
func (mc *Compressor) compactOneEntry(ctx context.Context, content string, cat Category) (string, error) {
	return generateCompactForm(ctx, mc.llm, content, cat)
}

// generateCompactForm holds the shared compaction prompt used by both the
// pipeline's backfillCompactForms pass and the async post-Save backfill
// (Store.SetCompactFormGenerator), so the two paths never diverge.
func generateCompactForm(ctx context.Context, llm LLMChatCaller, content string, cat Category) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	default:
	}

	systemPrompt := `You are a memory compactor. Compress the memory entry into the shortest possible representation that preserves ALL key facts and remains searchable.

Rules:
- Use concise natural language sentences (NOT telegraphic arrows or symbols)
- Keep entity names adjacent to their attributes (e.g. "api.rapidai.tech: OmniRoute Docker, port 18099, GLM-5.1")
- Keep names, numbers, paths, commands, hostnames EXACTLY as-is
- Use semicolons to separate independent facts within the same topic
- Target ≤40% of original length
- Return ONLY the compact text, no commentary

Good: "api.rapidai.tech 服务器部署 OmniRoute Docker 容器, 使用 GLM-5.1 模型, 端口 18099"
Bad: "服务器→api.rapidai.tech→OmniRoute→Docker; 模型→GLM-5.1; 端口→18099"`

	userPrompt := fmt.Sprintf("[%s] %s", cat, content)

	resp, err := chatCallWithContext(ctx, llm, []map[string]string{
		{"role": "system", "content": systemPrompt},
		{"role": "user", "content": userPrompt},
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(resp), nil
}

// llmCompactFormGenerator adapts an LLMChatCaller to Store.CompactFormGenerator
// for the async post-Save CompactForm backfill. It reuses generateCompactForm
// so the prompt stays identical to the pipeline's compactOneEntry.
type llmCompactFormGenerator struct {
	llm LLMChatCaller
}

// NewLLMCompactFormGenerator builds a CompactFormGenerator backed by the given
// LLM caller. It returns nil when llm is nil so hosts can pass their caller
// unconditionally.
func NewLLMCompactFormGenerator(llm LLMChatCaller) CompactFormGenerator {
	if llm == nil {
		return nil
	}
	return &llmCompactFormGenerator{llm: llm}
}

func (g *llmCompactFormGenerator) Generate(content string, cat Category) (string, error) {
	if g.llm == nil || !g.llm.IsConfigured() {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return generateCompactForm(ctx, g.llm, content, cat)
}

// ---------------------------------------------------------------------------
// Dedup logic
// ---------------------------------------------------------------------------

const minSubstringLen = 20

func (mc *Compressor) dedup() int {
	removed, _ := mc.dedupWithError()
	return removed
}

func (mc *Compressor) dedupWithError() (int, error) {
	mc.store.mu.RLock()

	n := len(mc.store.entries)
	if n < 2 {
		mc.store.mu.RUnlock()
		return 0, nil
	}
	entries := append([]Entry(nil), mc.store.entries...)
	mc.store.mu.RUnlock()

	lower := make([]string, n)
	lowerRuneLen := make([]int, n)
	contentRuneLen := make([]int, n)
	buckets := make(map[catOwnerKey][]int)
	for i := range entries {
		e := entries[i]
		if !e.IsActive() || e.Pinned || e.Category.IsProtected() {
			continue
		}
		l := strings.TrimSpace(strings.ToLower(e.Content))
		lower[i] = l
		lowerRuneLen[i] = utf8.RuneCountInString(l)
		contentRuneLen[i] = utf8.RuneCountInString(e.Content)
		key := catOwnerKey{
			Category:   MapToCanonical(e.Category),
			OwnerID:    strings.TrimSpace(e.OwnerID),
			ProjectKey: compressionProjectKey(e),
		}
		buckets[key] = append(buckets[key], i)
	}

	remove := make(map[int]bool)

	for _, idxs := range buckets {
		if len(idxs) < 2 {
			continue
		}
		// Phase 1: O(K) exact duplicate collapse on lowercased content.
		exactWinner := make(map[string]int, len(idxs))
		for _, idx := range idxs {
			l := lower[idx]
			if prev, exists := exactWinner[l]; exists {
				loser := pickLoserWithRuneLen(entries, contentRuneLen, prev, idx)
				remove[loser] = true
				if loser == prev {
					exactWinner[l] = idx
				}
			} else {
				exactWinner[l] = idx
			}
		}

		// Phase 2: substring dedup only across surviving unique candidates
		// that meet minSubstringLen.
		subIdxs := make([]int, 0, len(exactWinner))
		for _, idx := range idxs {
			if !remove[idx] && lowerRuneLen[idx] >= minSubstringLen {
				subIdxs = append(subIdxs, idx)
			}
		}
		for a := 0; a < len(subIdxs); a++ {
			i := subIdxs[a]
			if remove[i] {
				continue
			}
			ci := lower[i]
			for b := a + 1; b < len(subIdxs); b++ {
				j := subIdxs[b]
				if remove[j] {
					continue
				}
				cj := lower[j]
				var contained bool
				if len(ci) <= len(cj) {
					contained = strings.Contains(cj, ci)
				} else {
					contained = strings.Contains(ci, cj)
				}
				if !contained {
					continue
				}
				loser := pickLoserWithRuneLen(entries, contentRuneLen, i, j)
				remove[loser] = true
				if loser == i {
					break
				}
			}
		}
	}

	if len(remove) == 0 {
		return 0, nil
	}

	deleteIDs := make([]string, 0, len(remove))
	expectedEntries := make([]Entry, 0, len(remove))
	for i := range remove {
		if entries[i].ID != "" {
			deleteIDs = append(deleteIDs, entries[i].ID)
			expectedEntries = append(expectedEntries, entries[i])
		}
	}
	applied, err := mc.store.UpdateEntriesAndDeleteIDsIfUnchanged(nil, deleteIDs, entryExpectations(expectedEntries))
	if err != nil {
		log.Printf("[memory_compact] persist duplicate removal: %v", err)
		return 0, err
	}
	if !applied {
		return 0, nil
	}
	return len(deleteIDs), nil
}

func isDuplicateLower(a, b Entry, ca, cb string) bool {
	if !a.IsActive() || !b.IsActive() || !memoryOwnersEqual(a.OwnerID, b.OwnerID) {
		return false
	}
	if MapToCanonical(a.Category) != MapToCanonical(b.Category) || compressionProjectKey(a) != compressionProjectKey(b) {
		return false
	}

	if ca == cb {
		return true
	}
	// Claude-style categories already matched above, so a contained body is the
	// same fact written at two lengths.
	runeA, runeB := utf8.RuneCountInString(ca), utf8.RuneCountInString(cb)
	shorter := runeA
	if runeB < shorter {
		shorter = runeB
	}
	if shorter >= minSubstringLen {
		if len(ca) <= len(cb) {
			return strings.Contains(cb, ca)
		}
		return strings.Contains(ca, cb)
	}
	return false
}

func pickLoserWithRuneLen(entries []Entry, runeLens []int, i, j int) int {
	li, lj := runeLens[i], runeLens[j]
	if li != lj {
		if li > lj {
			return j
		}
		return i
	}
	ei, ej := entries[i], entries[j]
	if ei.AccessCount != ej.AccessCount {
		if ei.AccessCount > ej.AccessCount {
			return j
		}
		return i
	}
	if ei.UpdatedAt.After(ej.UpdatedAt) {
		return j
	}
	return i
}

func pickLoser(entries []Entry, i, j int) int {
	ei, ej := entries[i], entries[j]
	li := utf8.RuneCountInString(ei.Content)
	lj := utf8.RuneCountInString(ej.Content)

	if li != lj {
		if li > lj {
			return j
		}
		return i
	}
	if ei.AccessCount != ej.AccessCount {
		if ei.AccessCount > ej.AccessCount {
			return j
		}
		return i
	}
	if ei.UpdatedAt.After(ej.UpdatedAt) {
		return j
	}
	return i
}

// ---------------------------------------------------------------------------
// LLM semantic merge
// ---------------------------------------------------------------------------

const mergeBatchSize = 25

type catOwnerKey struct {
	Category   Category
	OwnerID    string
	ProjectKey string
}

func compressionProjectKey(entry Entry) string {
	// Generated trim/checkpoint/session summaries are not project-bound records;
	// their timestamped memory_refs paths must not split identical content into
	// separate dedup buckets.
	if isNonProjectGeneratedSourceType(entry.SourceType) {
		return ""
	}
	return semanticNormalizeProjectPath(inferProjectPath(&entry))
}

func (mc *Compressor) mergeSemanticDuplicates(ctx context.Context) (int, error) {
	totalMerged := 0
	var lastErr error

	mc.store.mu.RLock()
	groupSet := make(map[catOwnerKey]bool)
	for _, e := range mc.store.entries {
		if !e.IsActive() {
			continue
		}
		groupSet[catOwnerKey{Category: MapToCanonical(e.Category), OwnerID: strings.TrimSpace(e.OwnerID), ProjectKey: compressionProjectKey(e)}] = true
	}
	mc.store.mu.RUnlock()

	for key := range groupSet {
		if key.Category.IsProtected() {
			continue
		}
		mc.store.mu.RLock()
		var entries []Entry
		for _, e := range mc.store.entries {
			if e.IsActive() && MapToCanonical(e.Category) == key.Category && strings.TrimSpace(e.OwnerID) == key.OwnerID && compressionProjectKey(e) == key.ProjectKey && !e.Pinned && !IsDurableTaskManagementEntry(&e) {
				entries = append(entries, e)
			}
		}
		mc.store.mu.RUnlock()

		if len(entries) < 2 {
			continue
		}
		for start := 0; start < len(entries); start += mergeBatchSize {
			select {
			case <-ctx.Done():
				return totalMerged, ctx.Err()
			default:
			}
			end := start + mergeBatchSize
			if end > len(entries) {
				end = len(entries)
			}
			batch := entries[start:end]
			if len(batch) < 2 {
				continue
			}
			merged, err := mc.mergeBatch(ctx, batch)
			if err != nil {
				lastErr = err
				continue
			}
			totalMerged += merged
		}
	}
	return totalMerged, lastErr
}

type mergeInstruction struct {
	Keep   int    `json:"keep"`
	Remove []int  `json:"remove"`
	Merged string `json:"merged"`
}

func (mc *Compressor) mergeBatch(ctx context.Context, batch []Entry) (int, error) {
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	default:
	}

	var sb strings.Builder
	for i, e := range batch {
		sb.WriteString(formatExperiencePromptEntry(i, e, 500))
	}

	systemPrompt := `You are a memory compression assistant. You will receive a numbered list of memory entries from the same category.
Your job is to reduce the total number of entries by merging. There are two merge strategies:

1. **Semantic dedup**: entries that express the same meaning or fact → merge into the shortest version.
2. **Fact consolidation**: multiple short, scattered entries about the same topic/entity → combine into ONE comprehensive entry.

Reply with a JSON array. Each element is an object:
  {"keep": <index of the entry to keep>, "remove": [<indices to remove>], "merged": "<merged text>"}

Rules:
- "merged" must be the shortest text that preserves ALL key facts, decisions, names, numbers, paths, and commands from every entry in the group.
- Use concise bullet points when combining multiple distinct facts into one entry.
- Do NOT group unrelated entries just because they are short.
- If an entry has nothing to merge with, do NOT include it.
- Return ONLY the JSON array, no markdown, no commentary.
- Indices are 0-based, matching the [N] labels.
- If nothing can be merged, return an empty array: []`

	userPrompt := sb.String()
	if protection := mc.experienceProtectionPrompt(); protection != "" {
		userPrompt = protection + "\n\nEntries:\n" + userPrompt
	}

	messages := []map[string]string{
		{"role": "system", "content": systemPrompt},
		{"role": "user", "content": userPrompt},
	}

	resp, err := chatCallWithContext(ctx, mc.llm, messages)
	if err != nil {
		return 0, err
	}

	var instructions []mergeInstruction
	if err := extractJSONFromLLMResponse(resp, &instructions); err != nil {
		return 0, fmt.Errorf("parse merge response: %w", err)
	}

	if len(instructions) == 0 {
		return 0, nil
	}

	claimed := make(map[int]bool)
	var validInstructions []mergeInstruction
	for _, inst := range instructions {
		if inst.Keep < 0 || inst.Keep >= len(batch) || inst.Merged == "" {
			continue
		}
		validRemove := make([]int, 0, len(inst.Remove))
		for _, r := range inst.Remove {
			if r >= 0 && r < len(batch) && r != inst.Keep && !claimed[r] {
				validRemove = append(validRemove, r)
			}
		}
		if len(validRemove) == 0 || claimed[inst.Keep] {
			continue
		}
		inst.Remove = validRemove
		claimed[inst.Keep] = true
		for _, r := range validRemove {
			claimed[r] = true
		}
		validInstructions = append(validInstructions, inst)
	}

	removeIDs := make(map[string]bool)
	for _, inst := range validInstructions {
		groupIndices := append([]int{inst.Keep}, inst.Remove...)

		bestIdx := inst.Keep
		bestAccess := batch[inst.Keep].AccessCount
		for _, idx := range inst.Remove {
			if batch[idx].AccessCount > bestAccess {
				bestAccess = batch[idx].AccessCount
				bestIdx = idx
			}
		}

		allTags := make([]string, 0)
		for _, idx := range groupIndices {
			allTags = append(allTags, batch[idx].Tags...)
		}

		survivor := batch[bestIdx]
		survivor.Content = inst.Merged
		survivor.Tags = mergeTags(nil, allTags)
		survivor.CompactForm = ""
		survivor.Embedding = nil
		survivor.InvalidAt = nil
		survivor.Stale = false
		deleteIDs := make([]string, 0, len(groupIndices)-1)
		expectedEntries := make([]Entry, 0, len(groupIndices))
		for _, idx := range groupIndices {
			expectedEntries = append(expectedEntries, batch[idx])
			if idx != bestIdx {
				deleteIDs = append(deleteIDs, batch[idx].ID)
			}
		}
		applied, err := mc.store.UpdateEntriesAndDeleteIDsIfUnchanged([]Entry{survivor}, deleteIDs, entryExpectations(expectedEntries))
		if err != nil {
			return 0, err
		}
		if !applied {
			continue
		}
		mc.store.scheduleStoredEntryEmbedding(survivor.ID)
		for _, id := range deleteIDs {
			removeIDs[id] = true
		}
	}

	return len(removeIDs), nil
}

// ---------------------------------------------------------------------------
// Background service
// ---------------------------------------------------------------------------

// Start begins the background auto-compression service.
func (mc *Compressor) Start() {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if mc.running {
		return
	}
	mc.running = true
	ctx, cancel := context.WithCancel(context.Background())
	mc.cancelFn = cancel
	go mc.loop(ctx)
}

// Stop halts the background service.
func (mc *Compressor) Stop() {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	if !mc.running {
		return
	}
	mc.cancelFn()
	mc.running = false
}

// IsRunning returns whether the background service is active.
func (mc *Compressor) IsRunning() bool {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.running
}

// IsCompressing returns whether a compression operation is currently in progress.
func (mc *Compressor) IsCompressing() bool {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	return mc.compressCount > 0
}

// Status returns the current service status.
func (mc *Compressor) Status() CompressorStatus {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	s := CompressorStatus{Running: mc.running}
	if !mc.lastRun.IsZero() {
		s.LastRun = mc.lastRun.Format(time.RFC3339)
	}
	s.LastResult = mc.lastResult
	s.LastError = mc.lastError
	return s
}

func (mc *Compressor) loop(ctx context.Context) {
	// Delay initial compaction to avoid competing with the user's first
	// message for API bandwidth. The backfill and GC are background
	// maintenance — they can wait until the system is idle.
	select {
	case <-ctx.Done():
		return
	case <-time.After(60 * time.Second):
	}

	mc.maybeRunGC(ctx)
	mc.runOnce(ctx)
	mc.runDreamCycle()

	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if refresher, ok := mc.llm.(LLMConfigRefresher); ok {
				refresher.RefreshConfig()
			}
			// Reset circuit breaker on each scheduled cycle.
			mc.mu.Lock()
			mc.circuitBreakerTripped = false
			mc.consecutiveFailures = 0
			mc.mu.Unlock()

			mc.maybeRunGC(ctx)
			mc.runOnce(ctx)
			mc.runDreamCycle()
		}
	}
}

// maybeRunGC checks if active entry count >= gcThreshold and runs GC if so.
func (mc *Compressor) maybeRunGC(ctx context.Context) {
	if mc.store.ActiveCount() >= mc.gcThreshold {
		_, _ = mc.RunGC(ctx)
	}
}

// runDreamCycle executes the background self-healing pass.
func (mc *Compressor) runDreamCycle() {
	result := mc.store.DreamCycle()
	if mc.emitter != nil && result != nil {
		mc.emitter.Emit("memory:dream", result)
	}
}

func (mc *Compressor) runOnce(ctx context.Context) {
	// Circuit breaker: skip if tripped.
	mc.mu.Lock()
	if mc.circuitBreakerTripped {
		mc.mu.Unlock()
		log.Printf("[memory_compress] circuit breaker active (%d consecutive failures) — skipping", mc.consecutiveFailures)
		return
	}
	mc.mu.Unlock()

	result, err := mc.Compress(ctx)
	mc.recordRun(result, err)
	mc.mu.Lock()
	if err != nil {
		mc.consecutiveFailures++
		if mc.consecutiveFailures >= maxConsecutiveCompressFailures {
			mc.circuitBreakerTripped = true
			log.Printf("[memory_compress] circuit breaker tripped after %d consecutive failures", mc.consecutiveFailures)
		}
	} else {
		mc.consecutiveFailures = 0
		mc.circuitBreakerTripped = false
	}
	mc.mu.Unlock()

	if mc.emitter != nil {
		mc.emitter.Emit("memory:compressed", result)
	}
}

func (mc *Compressor) recordRun(result *CompressResult, err error) {
	mc.mu.Lock()
	defer mc.mu.Unlock()
	mc.lastRun = time.Now()
	mc.lastResult = result
	mc.lastError = ""
	if err != nil {
		mc.lastError = err.Error()
	}
}

func (mc *Compressor) entryCount() int {
	mc.store.mu.RLock()
	defer mc.store.mu.RUnlock()
	return len(mc.store.entries)
}

// RunGC performs an intelligent garbage collection cycle:
// 1. Skip pinned and protected entries
// 2. Sort remaining by LRU (lowest AccessCount, oldest UpdatedAt)
// 3. Archive low-priority entries to bring count below threshold
// 4. Scan archive for entries relevant to top-20 recently accessed active entries
// 5. Revive matching archived entries (limit 10 per cycle)
// 6. Emit memory:gc event with GCResult
// ownerID is used for multi-tenant isolation (empty string for single-user mode).
func (mc *Compressor) RunGC(ctx context.Context, ownerID ...string) (*GCResult, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}

	// Extract ownerID from variadic parameter (for backward compatibility).
	filterOwner := ""
	if len(ownerID) > 0 {
		filterOwner = ownerID[0]
	}

	mc.store.mu.RLock()
	snapshot := make([]Entry, len(mc.store.entries))
	copy(snapshot, mc.store.entries)
	mc.store.mu.RUnlock()

	result := &GCResult{
		ActiveBefore: len(snapshot),
	}

	// Separate protected/pinned from evictable.
	var protected []Entry
	var evictable []Entry
	for _, e := range snapshot {
		// 多租户隔离：只处理属于该用户的记忆（或共享记忆）
		if !namedOwnerVisible(e.OwnerID, filterOwner) {
			protected = append(protected, e) // 其他用户的记忆视为受保护
			continue
		}
		if e.Pinned || e.Category.IsProtected() || IsDurableTaskManagementEntry(&e) {
			protected = append(protected, e)
			result.SkippedPinned++
		} else {
			evictable = append(evictable, e)
		}
	}

	// Sort evictable: inactive (dormant/superseded) entries leave first, then
	// LRU by lowest AccessCount and oldest UpdatedAt.
	sort.SliceStable(evictable, func(i, j int) bool {
		if evictable[i].IsActive() != evictable[j].IsActive() {
			return !evictable[i].IsActive()
		}
		if evictable[i].AccessCount != evictable[j].AccessCount {
			return evictable[i].AccessCount < evictable[j].AccessCount
		}
		return evictable[i].UpdatedAt.Before(evictable[j].UpdatedAt)
	})

	// Determine how many to archive to bring count below threshold.
	target := mc.gcThreshold - len(protected)
	if target < 0 {
		target = 0
	}

	var toArchive []Entry
	if len(evictable) > target {
		excess := len(evictable) - target
		toArchive = evictable[:excess]
	}

	// Archive evicted entries.
	if len(toArchive) > 0 {
		if err := mc.store.ArchiveActiveEntries(toArchive); err != nil {
			return nil, err
		}
	}
	result.ArchivedCount = len(toArchive)

	// The revive step below must not undo this pass's own eviction:
	// FindRelevant matches on category alone against the survivors' top-20
	// categories, so a just-archived entry frequently qualifies and would be
	// handed straight back — GC would never reduce anything.
	var justArchived map[string]bool
	if len(toArchive) > 0 {
		justArchived = make(map[string]bool, len(toArchive))
		for _, e := range toArchive {
			justArchived[e.ID] = true
		}
	}

	// Revive relevant archived entries (limit 10).
	if mc.store.archive != nil {
		// Collect tags and categories from top-20 most recently accessed active entries.
		mc.store.mu.RLock()
		active := make([]Entry, len(mc.store.entries))
		copy(active, mc.store.entries)
		mc.store.mu.RUnlock()

		// Sort by AccessCount desc, then UpdatedAt desc to find top-20.
		sort.SliceStable(active, func(i, j int) bool {
			if active[i].AccessCount != active[j].AccessCount {
				return active[i].AccessCount > active[j].AccessCount
			}
			return active[i].UpdatedAt.After(active[j].UpdatedAt)
		})
		topN := 20
		if len(active) < topN {
			topN = len(active)
		}
		top := active[:topN]

		tagSet := make(map[string]bool)
		catSet := make(map[Category]bool)
		for _, e := range top {
			for _, tag := range e.Tags {
				tagSet[tag] = true
			}
			catSet[e.Category] = true
		}

		tags := make([]string, 0, len(tagSet))
		for t := range tagSet {
			tags = append(tags, t)
		}
		cats := make([]Category, 0, len(catSet))
		for c := range catSet {
			cats = append(cats, c)
		}

		relevant := mc.store.archive.FindRelevant(tags, cats, 10, filterOwner)
		var reviveIDs []string
		for _, re := range relevant {
			if len(reviveIDs) >= 10 {
				break
			}
			// Skip entries this same pass just archived.
			if justArchived[re.ID] {
				continue
			}
			// Re-check owner isolation before reviving archived entries.
			if !namedOwnerVisible(re.OwnerID, filterOwner) {
				continue
			}
			reviveIDs = append(reviveIDs, re.ID)
		}

		if len(reviveIDs) > 0 {
			revived, err := mc.store.ReviveArchivedEntries(reviveIDs)
			if err != nil {
				return nil, err
			}
			result.RevivedCount = len(revived)
		}
	}

	mc.store.mu.RLock()
	result.ActiveAfter = len(mc.store.entries)
	mc.store.mu.RUnlock()

	// Emit memory:gc event.
	if mc.emitter != nil {
		mc.emitter.Emit("memory:gc", result)
	}

	log.Printf("[memory_gc] archived=%d revived=%d active: %d->%d skipped_pinned=%d",
		result.ArchivedCount, result.RevivedCount, result.ActiveBefore, result.ActiveAfter, result.SkippedPinned)

	return result, nil
}

// ---------------------------------------------------------------------------
// Backup management
// ---------------------------------------------------------------------------

func (mc *Compressor) backupDir() string {
	return filepath.Join(filepath.Dir(mc.store.path), "memory_backups")
}

func (mc *Compressor) createBackup() (string, error) {
	mc.backupMu.Lock()
	defer mc.backupMu.Unlock()
	return mc.createBackupLocked()
}

type memoryBackupSnapshot struct {
	Entries []Entry `json:"entries"`
	Archive []Entry `json:"archive"`
}

func decodeMemoryBackup(data []byte) (memoryBackupSnapshot, error) {
	var snapshot memoryBackupSnapshot
	if err := json.Unmarshal(data, &snapshot); err == nil && snapshot.Entries != nil {
		return snapshot, nil
	}
	var entries []Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return memoryBackupSnapshot{}, err
	}
	return memoryBackupSnapshot{Entries: entries, Archive: []Entry{}}, nil
}

func (mc *Compressor) createBackupLocked() (string, error) {
	dir := mc.backupDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create backup dir: %w", err)
	}
	if err := mc.store.flush(); err != nil {
		return "", fmt.Errorf("flush before backup: %w", err)
	}
	mc.store.mu.RLock()
	snapshot := memoryBackupSnapshot{Entries: append([]Entry{}, mc.store.entries...), Archive: []Entry{}}
	if mc.store.archive != nil {
		snapshot.Archive = mc.store.archive.List("", "")
	}
	mc.store.mu.RUnlock()
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal memory snapshot: %w", err)
	}
	name := fmt.Sprintf("memories_backup_%s_%s.json", time.Now().Format("20060102_150405_000000000"), generateID())
	dst := filepath.Join(dir, name)
	if err := fileutil.AtomicWriteFile(dst, data, 0o644); err != nil {
		return "", fmt.Errorf("write backup: %w", err)
	}

	// Prune old backups beyond the retention limit immediately after creation,
	// so the backup directory never grows beyond limit+1 files regardless of
	// whether the user opens the backup list UI.
	// The backup itself succeeded; retention errors are logged and surfaced by status calls.
	if _, err := mc.pruneOldBackups(); err != nil {
		log.Printf("[memory_compact] prune backups: %v", err)
	}

	return name, nil
}

// pruneOldBackups removes the oldest backup files that exceed the retention
// limit and returns the surviving files sorted newest-first by modTime.
// Returns (nil, nil) when the directory does not exist (no backups yet).
func (mc *Compressor) pruneOldBackups() ([]backupFileInfo, error) {
	dir := mc.backupDir()
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var files []backupFileInfo
	for _, de := range dirEntries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		files = append(files, backupFileInfo{name: de.Name(), modTime: info.ModTime(), size: info.Size()})
	}
	// Sort newest first.
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})
	limit := mc.getMaxBackups()
	if len(files) <= limit {
		return files, nil
	}
	kept := append([]backupFileInfo(nil), files[:limit]...)
	var errs []error
	for _, old := range files[limit:] {
		if err := removeBackupFile(filepath.Join(dir, old.name)); err != nil {
			kept = append(kept, old)
			errs = append(errs, fmt.Errorf("remove %s: %w", old.name, err))
		}
	}
	return kept, errors.Join(errs...)
}

var removeBackupFile = os.Remove

// backupFileInfo holds the metadata from a single ReadDir + Info call,
// shared between pruneOldBackups and ListBackups to avoid double scanning.
type backupFileInfo struct {
	name    string
	modTime time.Time
	size    int64
}

const (
	// DefaultMaxBackups is the default number of memory backup files to keep.
	DefaultMaxBackups = 20
	// MinBackups is the minimum retention limit accepted by memory backup pruning.
	MinBackups = 8
	// MaxBackups is the maximum retention limit accepted by memory backup pruning.
	MaxBackups = 100
)

// ListBackups returns available backup snapshots.
func (mc *Compressor) ListBackups() ([]BackupInfo, error) {
	mc.backupMu.Lock()
	defer mc.backupMu.Unlock()
	// pruneOldBackups scans the directory, prunes excess files, and returns
	// the surviving files sorted newest-first. Reuse that list directly.
	files, err := mc.pruneOldBackups()
	if err != nil {
		return nil, err
	}

	dir := mc.backupDir()
	backups := make([]BackupInfo, 0, len(files))
	for _, f := range files {
		count := mc.countEntriesInFile(filepath.Join(dir, f.name))
		backups = append(backups, BackupInfo{
			Name:       f.name,
			CreatedAt:  f.modTime.Format(time.RFC3339),
			SizeBytes:  f.size,
			EntryCount: count,
		})
	}
	return backups, nil
}

func (mc *Compressor) getMaxBackups() int {
	mc.mu.Lock()
	n := mc.maxBackups
	mc.mu.Unlock()
	if n > 0 {
		return n
	}
	return DefaultMaxBackups
}

// SetMaxBackups updates the backup retention limit and immediately prunes
// any excess backup files.
func (mc *Compressor) SetMaxBackups(n int) error {
	if n < MinBackups {
		n = MinBackups
	}
	if n > MaxBackups {
		n = MaxBackups
	}
	mc.backupMu.Lock()
	defer mc.backupMu.Unlock()
	mc.mu.Lock()
	mc.maxBackups = n
	mc.mu.Unlock()
	_, err := mc.pruneOldBackups()
	return err
}

// RestoreBackup restores a backup by name.
func (mc *Compressor) RestoreBackup(backupName string) error {
	mc.operationMu.Lock()
	defer mc.operationMu.Unlock()
	mc.backupMu.Lock()
	defer mc.backupMu.Unlock()
	if strings.ContainsAny(backupName, `/\`) || backupName != filepath.Base(backupName) {
		return fmt.Errorf("invalid backup name: %s", backupName)
	}
	src := filepath.Join(mc.backupDir(), backupName)
	data, err := os.ReadFile(src)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("backup not found: %s", backupName)
		}
		return fmt.Errorf("read backup: %w", err)
	}
	snapshot, err := decodeMemoryBackup(data)
	if err != nil {
		return fmt.Errorf("parse backup: %w", err)
	}
	if err := validateRestoredSnapshot(snapshot.Entries); err != nil {
		return err
	}
	if err := validateRestoredSnapshot(snapshot.Archive); err != nil {
		return err
	}
	if _, err := mc.createBackupLocked(); err != nil {
		return fmt.Errorf("create safety backup: %w", err)
	}
	previousActive := mc.store.List("", "")
	if err := mc.store.RestoreEntriesSnapshot(snapshot.Entries); err != nil {
		return fmt.Errorf("restore memory snapshot: %w", err)
	}
	if mc.store.archive != nil {
		if err := mc.store.archive.ReplaceEntriesDurable(snapshot.Archive); err != nil {
			rollbackErr := mc.store.RestoreEntriesSnapshot(previousActive)
			if rollbackErr != nil {
				return fmt.Errorf("restore archive snapshot: %v; rollback active memory: %v", err, rollbackErr)
			}
			return fmt.Errorf("restore archive snapshot: %w", err)
		}
	} else if len(snapshot.Archive) > 0 {
		rollbackErr := mc.store.RestoreEntriesSnapshot(previousActive)
		if rollbackErr != nil {
			return fmt.Errorf("archive is unavailable; rollback active memory: %v", rollbackErr)
		}
		return fmt.Errorf("memory archive not initialized")
	}
	return nil
}

// DeleteBackup removes a backup by name.
func (mc *Compressor) DeleteBackup(backupName string) error {
	mc.backupMu.Lock()
	defer mc.backupMu.Unlock()
	if strings.ContainsAny(backupName, `/\`) || backupName != filepath.Base(backupName) {
		return fmt.Errorf("invalid backup name: %s", backupName)
	}
	p := filepath.Join(mc.backupDir(), backupName)
	if _, err := os.Stat(p); err != nil {
		return fmt.Errorf("backup not found: %s", backupName)
	}
	return os.Remove(p)
}

func (mc *Compressor) countEntriesInFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return -1
	}
	snapshot, err := decodeMemoryBackup(data)
	if err != nil {
		return -1
	}
	return len(snapshot.Entries)
}

func truncStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
