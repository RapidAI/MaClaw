package memory

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"
)

// SessionStartExtractor extracts knowledge from the previous conversation
// session when a new session begins. This is inspired by Codex CLI's
// memories/phase1.rs which processes old rollouts at session startup.
//
// The key difference from KnowledgeExtractor (which runs at session expiry):
// this runs at session START, ensuring knowledge from the previous session
// is available for recall in the new session, not after a 1-hour cooldown.
//
// Design principles:
//   - Async: extraction runs in a goroutine, never blocks the user's message
//   - Idempotent: tracks processed sessions to avoid duplicate extraction
//   - Lightweight: reuses KnowledgeExtractor's LLM call and dedup logic
//   - Bounded: skips trivial sessions (<6 entries) and caps input size
const (
	// minSessionGrowthForReextract avoids re-running LLM extraction on every
	// single turn of an ongoing conversation.
	minSessionGrowthForReextract = 6
	// maxSessionSummaryRunes caps stored session summaries so they remain
	// compact and never bloat recall results or context prompts.
	maxSessionSummaryRunes = 600
)

type SessionStartExtractor struct {
	store *Store
	llm   LLMChatCaller

	mu           sync.Mutex
	processed    map[string]bool // keyed by userID+sessionFingerprint, prevents duplicate calls on unchanged history
	extractedLen map[string]int  // keyed by userID+sessionAnchor, throttles re-extraction of the same session
}

// NewSessionStartExtractor creates an extractor that saves to the given store.
// llm is the LLM caller for knowledge extraction (same interface as KnowledgeExtractor).
func NewSessionStartExtractor(store *Store, llm LLMChatCaller) *SessionStartExtractor {
	return &SessionStartExtractor{
		store:        store,
		llm:          llm,
		processed:    make(map[string]bool),
		extractedLen: make(map[string]int),
	}
}

// MaybeExtractAsync checks if the given conversation entries represent a
// previous session worth extracting, and if so, runs extraction in a
// background goroutine.
//
// "Worth extracting" means:
//   - At least 6 entries (trivial Q&A not worth the LLM call)
//   - Contains at least 1 assistant message with substantial content
//   - Not already processed in this application lifetime
//
// This should be called early in handleIMMessageWithLoop with the entries
// loaded from the previous session (before the new message is appended).
func (e *SessionStartExtractor) MaybeExtractAsync(userID string, entries []ConversationMessage) {
	go e.MaybeExtract(context.Background(), userID, entries)
}

// MaybeExtract performs session-start extraction on the caller's goroutine.
// The caller owns scheduling and cancellation.
func (e *SessionStartExtractor) MaybeExtract(ctx context.Context, userID string, entries []ConversationMessage) {
	if e == nil || e.llm == nil || !e.llm.IsConfigured() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return
	default:
	}
	if len(entries) < 6 {
		return
	}

	// Check for substantial content before taking the throttle slot.
	hasSubstantial := false
	for _, m := range entries {
		if m.Role == "assistant" && len([]rune(m.Content)) > 100 {
			hasSubstantial = true
			break
		}
	}
	if !hasSubstantial {
		return
	}

	// Build lightweight fingerprints for idempotency and per-session throttling.
	fingerprint := userID + "|" + sessionFingerprint(entries)
	anchorKey := userID + "|" + sessionAnchor(entries)

	e.mu.Lock()
	if e.processed[fingerprint] {
		e.mu.Unlock()
		return
	}
	prevLen, hadPrevLen := e.extractedLen[anchorKey]
	if hadPrevLen && len(entries) < prevLen+minSessionGrowthForReextract {
		e.mu.Unlock()
		return
	}
	e.processed[fingerprint] = true
	e.extractedLen[anchorKey] = len(entries)
	// Cap the tracking maps to prevent unbounded growth.
	if len(e.processed) > 200 {
		e.processed = map[string]bool{fingerprint: true}
	}
	if len(e.extractedLen) > 200 {
		e.extractedLen = map[string]int{anchorKey: len(entries)}
	}
	e.mu.Unlock()

	if !e.extract(ctx, userID, entries) {
		// Roll back throttle state on failure/cancellation so the next turn can
		// retry once the LLM is healthy instead of waiting +6 turns. Guard the
		// anchor rollback so a slower failed goroutine cannot clobber a newer
		// extraction that already advanced extractedLen[anchorKey].
		e.mu.Lock()
		delete(e.processed, fingerprint)
		if e.extractedLen[anchorKey] == len(entries) {
			if hadPrevLen {
				e.extractedLen[anchorKey] = prevLen
			} else {
				delete(e.extractedLen, anchorKey)
			}
		}
		e.mu.Unlock()
	}
}

func (e *SessionStartExtractor) extract(ctx context.Context, userID string, entries []ConversationMessage) (succeeded bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[session-start-extractor] panic recovered: %v", r)
		}
	}()

	startedAt := time.Now()

	// Filter: remove system/developer messages and truncate tool results.
	// Same filtering as KnowledgeExtractor.filterMessages (improvement #11).
	var filtered []ConversationMessage
	for _, m := range entries {
		switch m.Role {
		case "system", "developer":
			continue
		case "user":
			if isMemoryExcludedUserContent(m.Content) {
				continue
			}
			filtered = append(filtered, m)
		case "tool":
			msg := m
			if len([]rune(msg.Content)) > 2000 {
				runes := []rune(msg.Content)
				msg.Content = string(runes[:500]) + "\n[...truncated...]"
			}
			filtered = append(filtered, msg)
		case "assistant":
			filtered = append(filtered, m)
		}
	}

	if len(filtered) < 4 {
		return
	}

	// Build conversation text for the LLM. Cap at ~30K chars to stay
	// within typical context windows.
	var sb strings.Builder
	const maxChars = 30000
	for _, m := range filtered {
		line := "[" + m.Role + "]: " + m.Content + "\n"
		if sb.Len()+len(line) > maxChars {
			sb.WriteString("[...conversation truncated for extraction...]\n")
			break
		}
		sb.WriteString(line)
	}
	conversationText := sb.String()
	if strings.TrimSpace(conversationText) == "" {
		return
	}
	select {
	case <-ctx.Done():
		log.Printf("[session-start-extractor] canceled before LLM for user %s: %v", userID, ctx.Err())
		return
	default:
	}

	// Call LLM to extract a structured session summary.
	// This is a simpler prompt than KnowledgeExtractor: we want a
	// single cohesive summary rather than individual knowledge points.
	// Inspired by Codex's phase1 output: raw_memory + rollout_summary.
	summary, err := chatCallWithContext(ctx, e.llm, []map[string]string{
		{"role": "system", "content": sessionExtractionPrompt},
		{"role": "user", "content": conversationText},
	})
	if err != nil {
		log.Printf("[session-start-extractor] LLM call failed for user %s: %v", userID, err)
		return
	}

	summary = strings.TrimSpace(summary)
	if summary == "" || len(summary) < 20 {
		return
	}

	// Redact secrets before saving and enforce a concise rune cap.
	summary = redactSecretsInMemory(summary)
	if runes := []rune(summary); len(runes) > maxSessionSummaryRunes {
		summary = strings.TrimSpace(string(runes[:maxSessionSummaryRunes])) + "..."
	}

	// Save as task_artifact keyed by the stable session opening anchor so
	// re-extraction of the same conversation updates one entry in place instead
	// of spawning duplicate artifacts on every turn.
	title := ""
	if idx := strings.IndexByte(summary, '\n'); idx > 0 {
		title = strings.TrimSpace(summary[:idx])
		title = strings.TrimLeft(title, "# ")
	}
	sourceType := "session_start_extraction"
	anchor := sessionAnchor(entries)
	tags := []string{"session_extraction", "auto", userID, "session_anchor:" + anchor}
	_, err = e.store.UpsertTaskArtifact(TaskArtifactUpsertOptions{
		Title:            title,
		Content:          summary,
		Tags:             tags,
		IdentityTagCount: 4,
		SourceType:       sourceType,
		OwnerID:          userID,
		DerivedKind:      "summary:session_start",
		Boundary:         generatedRecordBoundary(tags, userID, sourceType),
	})
	if err != nil {
		log.Printf("[session-start-extractor] save failed for user %s: %v", userID, err)
		return
	}

	elapsed := time.Since(startedAt)
	log.Printf("[session-start-extractor] extracted session memory for user %s: %d entries -> %d chars summary, took %dms",
		userID, len(entries), len(summary), elapsed.Milliseconds())
	return true
}

// sessionFingerprint creates a lightweight fingerprint from the first and
// last entries to detect whether the same session has already been processed.
func sessionFingerprint(entries []ConversationMessage) string {
	if len(entries) == 0 {
		return ""
	}
	first := entries[0].Content
	last := entries[len(entries)-1].Content
	// Use rune-safe truncation to avoid splitting multi-byte UTF-8 characters.
	if r := []rune(first); len(r) > 50 {
		first = string(r[:50])
	}
	if r := []rune(last); len(r) > 50 {
		last = string(r[:50])
	}
	return computeContentHash(first + "|" + last)
}

// sessionAnchor derives a stable per-conversation key from the first real
// user message (skipping system/developer messages and synthetic compaction
// checkpoints) so repeated extractions of the same conversation update one
// record in place instead of multiplying entries or colliding on static
// [context_checkpoint] boilerplate prefixes after compaction.
func sessionAnchor(entries []ConversationMessage) string {
	var fallbackRole, fallbackText string
	for _, m := range entries {
		if m.Role == "system" || m.Role == "developer" || m.Role == "tool" {
			continue
		}
		text := strings.TrimSpace(m.Content)
		if text == "" {
			continue
		}
		if m.Role == "user" && isMemoryExcludedUserContent(text) {
			continue
		}
		if r := []rune(text); len(r) > 80 {
			text = string(r[:80])
		}
		if m.Role == "user" {
			return computeContentHash(m.Role + "|" + text)
		}
		if fallbackText == "" {
			fallbackRole = m.Role
			fallbackText = text
		}
	}
	if fallbackText != "" {
		return computeContentHash(fallbackRole + "|" + fallbackText)
	}
	return sessionFingerprint(entries)
}

const sessionExtractionPrompt = `You are a conversation memory extraction assistant. Read the prior conversation and produce one compact, structured session summary for future recall.

Include only durable, reusable facts:
- Goal: what the user wanted to accomplish.
- Decisions: key technical or workflow decisions.
- State: what finished and what remains (if anything).
- Anchors: concrete file paths, commands, hosts, or config values.

Requirements:
- Keep it tight and structured, around 200-400 characters (max 500 characters).
- Omit routine status chatter, retries, and raw tool output.
- Exclude secrets and temporary credentials.
- Use concise Markdown bullets.`
