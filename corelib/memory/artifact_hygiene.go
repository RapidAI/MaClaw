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
	var strengthCandidates []Entry
	for _, e := range s.entries {
		if !e.IsActive() || e.Pinned || e.Category.IsProtected() || IsDurableTaskManagementEntry(&e) {
			continue
		}
		if e.Strength > maxEntryStrength {
			strengthCandidates = append(strengthCandidates, e)
		}
	}
	s.mu.RUnlock()

	if len(strengthCandidates) > 0 {
		result.StrengthsClamped = s.clampStrengthsChunked(strengthCandidates)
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
// task-management stub: only a title/header, the repeated title, and optional
// "Created from task management." / Task ID / Working directory lines, with no
// substantive knowledge body. Legacy rows predate the "Created from task
// management." marker, so the marker is optional; any other prose line still
// makes the record real content. These records stay durable for ProjectIndex
// but should not pollute general semantic recall or waste LLM compaction calls.
func isBoilerplateTaskManagementStub(e *Entry) bool {
	if !IsDurableTaskManagementEntry(e) {
		return false
	}
	titleNorm := strings.TrimSpace(strings.TrimLeft(e.Title, "# "))
	sawBoilerplate := false
	for _, rawLine := range strings.Split(e.Content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			sawBoilerplate = true
			continue
		}
		if line == "Created from task management." ||
			strings.HasPrefix(line, "Task ID:") ||
			strings.HasPrefix(line, "Working directory:") {
			sawBoilerplate = true
			continue
		}
		if titleNorm != "" && strings.EqualFold(line, titleNorm) {
			sawBoilerplate = true
			continue
		}
		// Any additional prose line means this record carries real content.
		return false
	}
	return sawBoilerplate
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
		if n, ok := s.tryDeleteEntriesLive(chunk); ok {
			removed += n
			continue
		}
		// Fallback to single-entry delete so one concurrent mutation does not
		// block removing the rest of the chunk.
		for _, e := range chunk {
			if n, ok := s.tryDeleteEntriesLive([]Entry{e}); ok {
				removed += n
			}
		}
	}
	return removed
}

// liveEntriesByIDs returns the current store rows for the given IDs.
//
// Hygiene guard expectations must be re-read before every retry: a delete or
// archive batch strips deleted IDs out of unrelated survivors' relations, and
// that strip bumps those survivors' Version/UpdatedAt. Retrying a later chunk
// (or a single entry from the pre-batch snapshot) with the old snapshot would
// therefore fail CAS forever and leave most redundant artifacts in the hot set.
func (s *Store) liveEntriesByIDs(ids []string) []Entry {
	if s == nil || len(ids) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			wanted[id] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	s.mu.RLock()
	out := make([]Entry, 0, len(wanted))
	for _, e := range s.entries {
		if _, ok := wanted[e.ID]; ok {
			out = append(out, e)
		}
	}
	s.mu.RUnlock()
	return out
}

func uniqueEntryIDs(entries []Entry) []string {
	ids := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func (s *Store) tryDeleteEntriesLive(entries []Entry) (int, bool) {
	ids := uniqueEntryIDs(entries)
	if len(ids) == 0 {
		return 0, true
	}
	contentKeys := make(map[string]string, len(entries))
	for _, e := range entries {
		if id := strings.TrimSpace(e.ID); id != "" {
			contentKeys[id] = strings.TrimSpace(strings.ToLower(e.Content))
		}
	}
	live := s.liveEntriesByIDs(ids)
	deleteIDs := make([]string, 0, len(live))
	expected := make(map[string]Entry, len(live))
	for _, e := range live {
		if !isHygieneEligibleArtifact(e) {
			continue
		}
		// A concurrent edit that rewrote the body means this is no longer the
		// duplicate we planned to drop; leave it alone.
		if key, ok := contentKeys[e.ID]; ok && key != "" && key != strings.TrimSpace(strings.ToLower(e.Content)) {
			continue
		}
		deleteIDs = append(deleteIDs, e.ID)
		expected[e.ID] = e
	}
	if len(deleteIDs) == 0 {
		return 0, true
	}
	applied, err := s.UpdateEntriesAndDeleteIDsIfUnchanged(nil, deleteIDs, expected)
	if err != nil {
		log.Printf("[memory_hygiene] delete duplicate task_artifacts failed: %v", err)
		return 0, false
	}
	if !applied {
		return 0, false
	}
	return len(deleteIDs), true
}

func (s *Store) archiveEntriesResilient(entries []Entry) int {
	archived := 0
	for start := 0; start < len(entries); start += hygieneArchiveChunkSize {
		end := start + hygieneArchiveChunkSize
		if end > len(entries) {
			end = len(entries)
		}
		chunkIDs := uniqueEntryIDs(entries[start:end])
		if n, ok := s.archiveEntriesLive(chunkIDs); ok {
			archived += n
			continue
		}
		// A concurrent TouchAccess/update on one entry rejects the chunk CAS.
		// Fall back per entry so every untouched entry still archives cleanly.
		for _, id := range chunkIDs {
			if n, ok := s.archiveEntriesLive([]string{id}); ok {
				archived += n
			}
		}
	}
	return archived
}

func (s *Store) archiveEntriesLive(ids []string) (int, bool) {
	live := s.liveEntriesByIDs(ids)
	targets := make([]Entry, 0, len(live))
	for _, e := range live {
		// Re-check eligibility on the live row: a concurrent pin or category
		// change must keep it out of the archive.
		if isHygieneEligibleArtifact(e) {
			targets = append(targets, e)
		}
	}
	if len(targets) == 0 {
		return 0, true
	}
	if err := s.ArchiveActiveEntries(targets); err != nil {
		return 0, false
	}
	return len(targets), true
}

func (s *Store) clampStrengthsChunked(candidates []Entry) int {
	clamped := 0
	ids := uniqueEntryIDs(candidates)
	for start := 0; start < len(ids); start += hygieneArchiveChunkSize {
		end := start + hygieneArchiveChunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunkIDs := ids[start:end]
		if n, ok := s.clampStrengthsLive(chunkIDs); ok {
			clamped += n
			continue
		}
		for _, id := range chunkIDs {
			if n, ok := s.clampStrengthsLive([]string{id}); ok {
				clamped += n
			}
		}
	}
	return clamped
}

func (s *Store) clampStrengthsLive(ids []string) (int, bool) {
	live := s.liveEntriesByIDs(ids)
	expected := make(map[string]Entry, len(live))
	after := make([]Entry, 0, len(live))
	for _, e := range live {
		if !e.IsActive() || e.Pinned || e.Category.IsProtected() || IsDurableTaskManagementEntry(&e) {
			continue
		}
		if e.Strength <= maxEntryStrength {
			continue
		}
		expected[e.ID] = e
		updated := e
		updated.Strength = maxEntryStrength
		after = append(after, updated)
	}
	if len(after) == 0 {
		return 0, true
	}
	applied, err := s.UpdateEntriesAndDeleteIDsIfUnchanged(after, nil, expected)
	if err != nil {
		log.Printf("[memory_hygiene] clamp inflated strengths failed: %v", err)
		return 0, false
	}
	if !applied {
		return 0, false
	}
	return len(after), true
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
