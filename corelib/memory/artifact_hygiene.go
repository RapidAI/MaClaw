package memory

import (
	"log"
	"sort"
	"strings"
)

const (
	// maxActiveSessionSummariesPerOwner bounds how many unpinned
	// session_start_extraction task_artifact entries stay in the active hot set
	// per human owner. Older summaries are archived to archive.db so they remain
	// recoverable without flooding active recall or memory capacity.
	maxActiveSessionSummariesPerOwner = 5

	// hygieneArchiveChunkSize limits each CAS archive batch so a concurrent
	// TouchAccess on one hot entry cannot roll back hundreds of unrelated rows.
	hygieneArchiveChunkSize = 25
)

// ArtifactCleanupResult summarizes one deterministic, zero-LLM hygiene pass
// over generated task_artifact entries and legacy inflated strengths.
type ArtifactCleanupResult struct {
	DedupRemoved           int `json:"dedup_removed,omitempty"`
	TrimRefsArchived       int `json:"trim_refs_archived,omitempty"`
	SessionSummariesCapped int `json:"session_summaries_capped,omitempty"`
	StrengthsClamped       int `json:"strengths_clamped,omitempty"`
}

// TotalAffected returns the total number of redundant entries cleaned or repaired.
func (r ArtifactCleanupResult) TotalAffected() int {
	return r.DedupRemoved + r.TrimRefsArchived + r.SessionSummariesCapped + r.StrengthsClamped
}

// PruneRedundantTaskArtifacts performs a deterministic, zero-LLM cleanup of
// generated task_artifact bloat (duplicate/stale conversation_trim_ref rows and
// excess session_start_extraction rows per owner) and clamps legacy entries
// whose Strength exceeded maxEntryStrength before the cap was introduced.
//
// Invariants:
//   - Never touches Pinned, protected, or IsDurableTaskManagementEntry rows.
//   - Exact duplicate generated artifacts are deleted (keeping the best copy).
//   - Non-duplicate stale trim refs (including dormant ones) and excess session
//     summaries are archived into archive.db in resilient chunks via
//     ArchiveActiveEntries (safe, CAS-guarded, recoverable).
func (s *Store) PruneRedundantTaskArtifacts() ArtifactCleanupResult {
	if s == nil {
		return ArtifactCleanupResult{}
	}
	var result ArtifactCleanupResult

	s.mu.RLock()
	snapshot := make([]Entry, len(s.entries))
	copy(snapshot, s.entries)
	hasArchive := s.archive != nil
	s.mu.RUnlock()

	// Step 1: Delete exact duplicate generated artifacts (zero information loss).
	type dupKey struct {
		sourceType string
		ownerID    string
		contentKey string
	}
	bestByDupKey := make(map[dupKey]Entry)
	var dupDelete []Entry

	for _, e := range snapshot {
		if !isHygieneEligibleArtifact(e) {
			continue
		}
		contentKey := strings.TrimSpace(strings.ToLower(e.Content))
		if contentKey == "" {
			continue
		}
		key := dupKey{
			sourceType: strings.ToLower(strings.TrimSpace(e.SourceType)),
			ownerID:    strings.TrimSpace(e.OwnerID),
			contentKey: contentKey,
		}
		if prev, exists := bestByDupKey[key]; exists {
			if artifactEntryPreferred(e, prev) {
				dupDelete = append(dupDelete, prev)
				bestByDupKey[key] = e
			} else {
				dupDelete = append(dupDelete, e)
			}
		} else {
			bestByDupKey[key] = e
		}
	}

	if len(dupDelete) > 0 {
		result.DedupRemoved = s.deleteEntriesChunked(dupDelete)
	}

	// Step 2: Re-snapshot fresh post-dedup state before archiving or clamping
	// so CAS expectations match current rows.
	s.mu.RLock()
	fresh := make([]Entry, len(s.entries))
	copy(fresh, s.entries)
	s.mu.RUnlock()

	if hasArchive {
		trimByOwner := make(map[string][]Entry)
		sessionByOwner := make(map[string][]Entry)
		var sessionToArchive []Entry
		for _, e := range fresh {
			if !isHygieneEligibleArtifact(e) {
				continue
			}
			owner := strings.TrimSpace(e.OwnerID)
			switch strings.ToLower(strings.TrimSpace(e.SourceType)) {
			case "conversation_trim_ref":
				trimByOwner[owner] = append(trimByOwner[owner], e)
			case "session_start_extraction":
				if !e.IsActive() {
					// Dormant session summaries are already inactive; move them
					// to archive.db so they do not consume active store capacity.
					sessionToArchive = append(sessionToArchive, e)
				} else {
					sessionByOwner[owner] = append(sessionByOwner[owner], e)
				}
			}
		}

		var trimToArchive []Entry
		for _, list := range trimByOwner {
			// Legacy conversation_trim_ref rows are superseded by lossless
			// context_checkpoint handles, PageIndex, and FTS5 transcripts;
			// archive all unpinned survivors safely into archive.db.
			trimToArchive = append(trimToArchive, list...)
		}
		if len(trimToArchive) > 0 {
			result.TrimRefsArchived = s.archiveEntriesResilient(trimToArchive)
		}

		for owner, list := range sessionByOwner {
			if isScheduledArtifactOwner(owner) {
				// Automated scheduled/cron polling summaries do not belong in
				// active recallable memory; archive all unpinned rows.
				sessionToArchive = append(sessionToArchive, list...)
				continue
			}
			if len(list) <= maxActiveSessionSummariesPerOwner {
				continue
			}
			sort.SliceStable(list, func(i, j int) bool {
				if !list[i].UpdatedAt.Equal(list[j].UpdatedAt) {
					return list[i].UpdatedAt.After(list[j].UpdatedAt)
				}
				if list[i].AccessCount != list[j].AccessCount {
					return list[i].AccessCount > list[j].AccessCount
				}
				return list[i].ID > list[j].ID
			})
			sessionToArchive = append(sessionToArchive, list[maxActiveSessionSummariesPerOwner:]...)
		}
		if len(sessionToArchive) > 0 {
			result.SessionSummariesCapped = s.archiveEntriesResilient(sessionToArchive)
		}
	}

	// Step 3: Clamp any surviving active unpinned entries whose legacy Strength
	// exceeded maxEntryStrength (e.g. Strength=500 from unbounded prior boosts).
	// Uses CAS-guarded chunked updates so concurrent content/tag edits are never
	// overwritten.
	s.mu.RLock()
	var strengthBefore []Entry
	var strengthAfter []Entry
	for _, e := range s.entries {
		if !e.IsActive() || e.Pinned || e.Category.IsProtected() || IsDurableTaskManagementEntry(&e) {
			continue
		}
		if e.Strength > maxEntryStrength {
			updated := e
			updated.Strength = maxEntryStrength
			strengthBefore = append(strengthBefore, e)
			strengthAfter = append(strengthAfter, updated)
		}
	}
	s.mu.RUnlock()

	if len(strengthAfter) > 0 {
		result.StrengthsClamped = s.clampStrengthsChunked(strengthBefore, strengthAfter)
	}

	if result.TotalAffected() > 0 {
		log.Printf("[memory_hygiene] pruned task_artifacts: dedup_removed=%d trim_refs_archived=%d session_summaries_capped=%d strengths_clamped=%d",
			result.DedupRemoved, result.TrimRefsArchived, result.SessionSummariesCapped, result.StrengthsClamped)
	}
	return result
}

func isScheduledArtifactOwner(ownerID string) bool {
	u := strings.ToLower(strings.TrimSpace(ownerID))
	return u == "scheduled_task" ||
		strings.HasPrefix(u, "scheduled_task:") ||
		strings.HasPrefix(u, "lansenger-scheduled:") ||
		strings.HasPrefix(u, "cron:")
}

// isBoilerplateTaskManagementStub reports whether an entry is a pure sidebar
// task-management stub (only title/header + "Created from task management." +
// Task ID / Working directory lines, with no substantive knowledge body).
// These records stay durable for ProjectIndex but should not pollute general
// semantic recall or waste LLM compaction calls.
func isBoilerplateTaskManagementStub(e *Entry) bool {
	if !IsDurableTaskManagementEntry(e) {
		return false
	}
	if !strings.Contains(e.Content, "Created from task management.") {
		return false
	}
	titleNorm := strings.TrimSpace(strings.TrimLeft(e.Title, "# "))
	for _, rawLine := range strings.Split(e.Content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if line == "Created from task management." ||
			strings.HasPrefix(line, "Task ID:") ||
			strings.HasPrefix(line, "Working directory:") {
			continue
		}
		if titleNorm != "" && strings.EqualFold(line, titleNorm) {
			continue
		}
		// Any additional prose line means this record carries real content.
		return false
	}
	return true
}

func isHygieneEligibleArtifact(e Entry) bool {
	if e.Pinned || e.Category.IsProtected() || IsDurableTaskManagementEntry(&e) {
		return false
	}
	if MapToCanonical(e.Category) != CategoryTaskArtifact {
		return false
	}
	if e.Status != StatusActive && e.Status != StatusDormant {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(e.SourceType)) {
	case "conversation_trim_ref", "session_start_extraction":
		return true
	default:
		return false
	}
}

func (s *Store) deleteEntriesChunked(entries []Entry) int {
	removed := 0
	for start := 0; start < len(entries); start += hygieneArchiveChunkSize {
		end := start + hygieneArchiveChunkSize
		if end > len(entries) {
			end = len(entries)
		}
		chunk := entries[start:end]
		if n := s.tryDeleteEntries(chunk); n > 0 {
			removed += n
			continue
		}
		// Fallback to single-entry delete so one concurrent mutation does not
		// block removing the rest of the chunk.
		for _, e := range chunk {
			removed += s.tryDeleteEntries([]Entry{e})
		}
	}
	return removed
}

func (s *Store) tryDeleteEntries(entries []Entry) int {
	ids := make([]string, 0, len(entries))
	expected := make(map[string]Entry, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			continue
		}
		if _, dup := expected[id]; dup {
			continue
		}
		ids = append(ids, id)
		expected[id] = e
	}
	if len(ids) == 0 {
		return 0
	}
	applied, err := s.UpdateEntriesAndDeleteIDsIfUnchanged(nil, ids, expected)
	if err != nil {
		log.Printf("[memory_hygiene] delete duplicate task_artifacts failed: %v", err)
		return 0
	}
	if !applied {
		return 0
	}
	return len(ids)
}

func (s *Store) archiveEntriesResilient(entries []Entry) int {
	archived := 0
	for start := 0; start < len(entries); start += hygieneArchiveChunkSize {
		end := start + hygieneArchiveChunkSize
		if end > len(entries) {
			end = len(entries)
		}
		chunk := entries[start:end]
		if err := s.ArchiveActiveEntries(chunk); err == nil {
			archived += len(chunk)
			continue
		}
		// A concurrent TouchAccess/update on one entry rejects the chunk CAS.
		// Fall back per entry so every untouched entry still archives cleanly.
		for _, e := range chunk {
			if err := s.ArchiveActiveEntries([]Entry{e}); err == nil {
				archived++
			}
		}
	}
	return archived
}

func (s *Store) clampStrengthsChunked(before, after []Entry) int {
	clamped := 0
	for start := 0; start < len(after); start += hygieneArchiveChunkSize {
		end := start + hygieneArchiveChunkSize
		if end > len(after) {
			end = len(after)
		}
		if n := s.tryClampStrengths(before[start:end], after[start:end]); n > 0 {
			clamped += n
			continue
		}
		for i := start; i < end; i++ {
			clamped += s.tryClampStrengths(before[i:i+1], after[i:i+1])
		}
	}
	return clamped
}

func (s *Store) tryClampStrengths(before, after []Entry) int {
	if len(after) == 0 || len(before) != len(after) {
		return 0
	}
	expected := make(map[string]Entry, len(before))
	for _, e := range before {
		if id := strings.TrimSpace(e.ID); id != "" {
			expected[id] = e
		}
	}
	applied, err := s.UpdateEntriesAndDeleteIDsIfUnchanged(after, nil, expected)
	if err != nil {
		log.Printf("[memory_hygiene] clamp inflated strengths failed: %v", err)
		return 0
	}
	if !applied {
		return 0
	}
	return len(after)
}

func artifactEntryPreferred(a, b Entry) bool {
	if a.IsActive() != b.IsActive() {
		return a.IsActive()
	}
	if a.AccessCount != b.AccessCount {
		return a.AccessCount > b.AccessCount
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	return a.ID > b.ID
}
