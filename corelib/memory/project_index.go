package memory

import (
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
	"github.com/RapidAI/CodeClaw/corelib/textutil"
	_ "modernc.org/sqlite"
)

// ProjectRecord represents a single project in the index.
// It aggregates information from multiple memory entries that share
// the same project path.
type ProjectRecord struct {
	// ProjectPath is the canonical absolute path of the project directory.
	// This is the primary key of the index.
	ProjectPath string `json:"project_path"`

	// Name is a human-readable project name, extracted from the first
	// task_artifact or project_knowledge entry's content (first line).
	Name string `json:"name"`

	// WorkflowType is the workflow template type if a workflow was used
	// (e.g. "coding", "product_design"). Empty if no workflow.
	WorkflowType string `json:"workflow_type,omitempty"`

	// Tags is the union of all tags from entries belonging to this project.
	Tags []string `json:"tags,omitempty"`

	// EntryCount is the number of memory entries associated with this project.
	EntryCount int `json:"entry_count"`

	// LastActivity is the most recent UpdatedAt across all entries.
	LastActivity time.Time `json:"last_activity"`

	// CreatedAt is the earliest creation time across all entries belonging to
	// this project. Unlike LastActivity, it is stable when a task is reopened,
	// indexed, or receives derived memory updates.
	CreatedAt time.Time `json:"created_at"`

	// Preview is a short content preview (~150 rune) from the most recently
	// updated entry.
	Preview string `json:"preview,omitempty"`

	// Categories lists the distinct memory categories present for this project.
	Categories []Category `json:"categories,omitempty"`

	// HasOutput marks records backed by a tangible user-visible output.
	HasOutput bool `json:"has_output,omitempty"`

	// Archived indicates whether this project has been archived.
	// Archived projects are hidden by default but can be found via search.
	Archived bool `json:"archived,omitempty"`

	// seenIDs tracks entry IDs already counted to prevent double-counting
	// when the same entry is re-indexed (e.g. after tag merge in dedup paths).
	seenIDs            map[string]bool `json:"-"`
	nameExplicit       bool            `json:"-"` // true if Name was set from Entry.Title (not content heuristic)
	nameFromOutput     bool            `json:"-"`
	outputLastActivity time.Time       `json:"-"`
	outputPreview      string          `json:"-"`
}

// ProjectIndex maintains a lightweight in-memory index that maps
// project paths to aggregated project metadata. It is rebuilt from
// memory entries on startup and incrementally updated on each Save.
//
// Thread-safe: all methods acquire the internal mutex.
type ProjectIndex struct {
	mu           sync.RWMutex
	prefsWriteMu sync.Mutex                // serializes snapshot + SQLite persistence and Close()
	records      map[string]*ProjectRecord // projectPath → record
	prefs        map[string]*TaskPref      // projectPath → user preferences (persisted)
	prefsPath    string                    // legacy task_prefs.json path (for one-time import)
	prefsDB      *sql.DB                   // SQLite backing store (shared memory.db or standalone task_prefs.db)
	ownsPrefsDB  bool
	// building is set by BeginRebuild, before the caller releases the store
	// lock, and cleared when that generation installs its map or aborts.
	// The replacement map is built without mu so a sidebar read is not stuck
	// behind a full rescan. Incremental edits apply to records immediately
	// and are also queued: IndexEntry does not schedule another rebuild, so
	// an edit that lands after the current snapshot must be replayed onto it.
	// A newer snapshot already contains every entry still in the store, so
	// entry replays from the previous generation are dropped. Tag edits are
	// not stored on the entry and stay queued.
	building   bool
	rebuildGen uint64
	pending    []projectIndexReplay
	// dropped projects stay out of the index after a permanent delete, including
	// a rebuild whose snapshot was taken before the delete landed.
	dropped map[string]struct{}

	// OnChanged is called (outside pi.mu but possibly inside Store.mu)
	// when IndexEntry produces a meaningful change to the index — a new
	// project record is created, or an existing record's LastActivity is
	// updated. Callers can use this to notify the UI.
	//
	// The callback receives the affected project path. It must be
	// non-blocking (e.g. async event emission) since it may be called
	// while Store.mu is held.
	//
	// Not called during Rebuild (bulk initialization) to avoid a storm of
	// notifications on startup.
	OnChanged func(projectPath string)
}

// TaskPref stores user-defined preferences for a task in the recent tasks list.
type TaskPref struct {
	Name     string `json:"name,omitempty"`     // custom display name (empty = auto-generated)
	Pinned   bool   `json:"pinned,omitempty"`   // pinned to top of list
	Hidden   bool   `json:"hidden,omitempty"`   // hidden from list (soft delete)
	Archived bool   `json:"archived,omitempty"` // archived (hidden + read-only, experience preserved)
	// LLMProviderID and LLMModel pin the review model of a coding task (the
	// upgradeable slot; empty follows the coding slot), and the single general
	// model of every other task. An empty pair follows 模型分配 live. Both
	// fields are required; one side alone is not a pin. Model ids may contain
	// colons, so this is not a tag.
	LLMProviderID string `json:"llmProviderId,omitempty"`
	LLMModel      string `json:"llmModel,omitempty"`
	// LLMCodingProviderID and LLMCodingModel pin the coding model — the base
	// of a coding task. An empty pair uses the assignment coding model. The
	// v0→v1 migration (migrateTaskPrefsToCodingBase) filled it from a v0
	// review-follow once, so legacy tasks keep their old effective model.
	LLMCodingProviderID string `json:"llmCodingProviderId,omitempty"`
	LLMCodingModel      string `json:"llmCodingModel,omitempty"`
}

// NewProjectIndex creates an empty ProjectIndex.
// When dataDir is non-empty, task preferences are persisted in a standalone
// SQLite file (task_prefs.db) inside dataDir and any legacy task_prefs.json
// is imported once on startup. Pass empty string to disable persistence.
func NewProjectIndex(dataDir ...string) *ProjectIndex {
	pi := &ProjectIndex{
		records: make(map[string]*ProjectRecord),
		prefs:   make(map[string]*TaskPref),
	}
	if len(dataDir) > 0 && strings.TrimSpace(dataDir[0]) != "" {
		dir := strings.TrimSpace(dataDir[0])
		pi.prefsPath = filepath.Join(dir, "task_prefs.json")
		dbPath := filepath.Join(dir, "task_prefs.db")
		if err := os.MkdirAll(dir, 0o755); err == nil {
			dsn := dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=wal_autocheckpoint(1000)"
			if db, err := sql.Open("sqlite", dsn); err == nil {
				db.SetMaxOpenConns(1)
				db.SetMaxIdleConns(1)
				pi.prefsDB = db
				pi.ownsPrefsDB = true
			} else {
				log.Printf("[ProjectIndex] open task_prefs.db failed: %v", err)
			}
		}
		pi.initPrefsStore()
	}
	return pi
}

// NewProjectIndexWithDB creates a ProjectIndex whose task preferences share
// an existing SQLite *sql.DB (e.g. memory.db) without opening a second
// connection. legacyDir, if non-empty, is checked once for legacy
// task_prefs.json / task_names.json migration.
func NewProjectIndexWithDB(db *sql.DB, legacyDir string) *ProjectIndex {
	if db == nil {
		return NewProjectIndex(legacyDir)
	}
	pi := &ProjectIndex{
		records:     make(map[string]*ProjectRecord),
		prefs:       make(map[string]*TaskPref),
		prefsDB:     db,
		ownsPrefsDB: false,
	}
	if strings.TrimSpace(legacyDir) != "" {
		pi.prefsPath = filepath.Join(strings.TrimSpace(legacyDir), "task_prefs.json")
	}
	pi.initPrefsStore()
	return pi
}

// Close releases the standalone task_prefs.db connection if owned by this
// ProjectIndex. Shared DB connections are left open for their owner.
func (pi *ProjectIndex) Close() error {
	if pi == nil {
		return nil
	}
	pi.prefsWriteMu.Lock()
	defer pi.prefsWriteMu.Unlock()
	pi.mu.Lock()
	db := pi.prefsDB
	owns := pi.ownsPrefsDB
	if owns {
		pi.prefsDB = nil
		pi.ownsPrefsDB = false
	}
	pi.mu.Unlock()
	if owns && db != nil {
		_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		return db.Close()
	}
	return nil
}

// projectCategories are the memory categories that contribute to the project index.
var projectCategories = map[Category]bool{
	CategoryProjectKnowledge:    true,
	CategoryTaskArtifact:        true,
	CategoryConversationSummary: true,
	CategoryProject:             true,
	CategoryReference:           true,
}

// projectIndexReplay is one incremental edit that landed while a rebuild was
// in flight. Replaying it after the swap is silent: IndexEntry already told
// the UI about the live apply.
type projectIndexReplayKind uint8

const (
	projectIndexReplayEntry projectIndexReplayKind = iota
	projectIndexReplayTags
)

type projectIndexReplay struct {
	kind         projectIndexReplayKind
	entry        Entry
	path         string
	dropPrefixes []string
	addTags      []string
}

// BeginRebuild marks the start of an off-lock rescan. The caller holds the
// store write lock, so the snapshot it just copied cannot race IndexEntry.
// A later BeginRebuild supersedes this generation; the older rescan must not
// install its map.
//
// Entry replays queued for the previous generation are dropped. That snapshot
// already contains every entry still in the store, and replaying one that was
// deleted since then would put the project back. Tag edits never live in the
// entry body, so those ops stay queued for the generation that installs.
func (pi *ProjectIndex) BeginRebuild() uint64 {
	if pi == nil {
		return 0
	}
	pi.mu.Lock()
	defer pi.mu.Unlock()
	pi.building = true
	pi.rebuildGen++
	var kept []projectIndexReplay
	for i := range pi.pending {
		if pi.pending[i].kind != projectIndexReplayTags {
			continue
		}
		if kept == nil {
			kept = make([]projectIndexReplay, 0, len(pi.pending)-i)
		}
		kept = append(kept, pi.pending[i])
	}
	pi.pending = kept
	return pi.rebuildGen
}

// AbortRebuild drops an in-flight rescan that will not call finishRebuild.
// A newer generation owns the queue and is left alone. Incremental edits
// were already applied to the live map; the replay is idempotent.
func (pi *ProjectIndex) AbortRebuild(gen uint64) {
	if pi == nil || gen == 0 {
		return
	}
	pi.mu.Lock()
	defer pi.mu.Unlock()
	if pi.rebuildGen != gen {
		return
	}
	pi.replayPendingLocked()
	pi.pending = nil
	pi.building = false
}

// Rebuild reconstructs the entire index from a snapshot of memory entries.
// Called once on Store initialization and by the synchronous rescan.
//
// The new map is built without pi.mu. Holding the write lock across every
// entry stalled sidebar ListTasks and task open for as long as the rescan
// took. Readers keep using the previous map until the swap. Edits that land
// during the build are replayed onto the new map.
func (pi *ProjectIndex) Rebuild(entries []Entry) {
	if pi == nil {
		return
	}
	pi.finishRebuild(pi.BeginRebuild(), entries)
}

// finishRebuild installs entries when gen is still the current rebuild.
// The async rescan passes the generation BeginRebuild returned; a stale
// caller returns without touching records or the pending queue.
func (pi *ProjectIndex) finishRebuild(gen uint64, entries []Entry) {
	if pi == nil || gen == 0 {
		return
	}
	pi.mu.Lock()
	if pi.rebuildGen != gen {
		pi.mu.Unlock()
		return
	}
	dropped := make(map[string]struct{}, len(pi.dropped))
	for key := range pi.dropped {
		dropped[key] = struct{}{}
	}
	pi.mu.Unlock()

	next := make(map[string]*ProjectRecord)
	scratch := &ProjectIndex{records: next, dropped: dropped}
	for i := range entries {
		_, _ = scratch.indexEntryLocked(&entries[i])
	}

	pi.mu.Lock()
	defer pi.mu.Unlock()
	if pi.rebuildGen != gen {
		return
	}
	for key := range pi.dropped {
		delete(next, key)
	}
	pi.records = next
	pi.replayPendingLocked()
	pi.pending = nil
	pi.building = false
}

// replayPendingLocked applies queued edits onto the map the caller just
// installed. Entries go first. IndexEntry only unions tags, so an entry that
// still carries an old prefixed tag would put that tag back if it ran after
// the replacement. Prefix replacement is the authority for those tags and
// runs last; later replacements still run after earlier ones.
func (pi *ProjectIndex) replayPendingLocked() {
	for i := range pi.pending {
		op := &pi.pending[i]
		if op.kind != projectIndexReplayEntry {
			continue
		}
		_, _ = pi.indexEntryLocked(&op.entry)
	}
	for i := range pi.pending {
		op := &pi.pending[i]
		if op.kind != projectIndexReplayTags {
			continue
		}
		_ = pi.replacePrefixedTagsLocked(op.path, op.dropPrefixes, op.addTags)
	}
}

// ForgetProject removes one project from the live index and keeps a later
// rebuild from putting it back. Delete uses this so the sidebar drops the
// row without waiting for the full rescan. A rebuild already in flight
// deletes this key again at swap time.
func (pi *ProjectIndex) ForgetProject(projectPath string) {
	if pi == nil {
		return
	}
	key := normalizeProjectPath(toForwardSlash(projectPath))
	if key == "" {
		return
	}
	pi.mu.Lock()
	if pi.dropped == nil {
		pi.dropped = make(map[string]struct{})
	}
	pi.dropped[key] = struct{}{}
	delete(pi.records, key)
	pi.mu.Unlock()
}

// IndexEntry incrementally updates the index for a single entry.
// Called after each Save/SaveWithContext. Entries that cannot name a project
// return without being queued: a user fact must not pin its body for the
// rest of a rescan, and it must not disturb the rescan.
func (pi *ProjectIndex) IndexEntry(e *Entry) {
	if pi == nil || e == nil {
		return
	}
	pi.mu.Lock()
	if !entryAffectsProjectIndex(e) {
		pi.mu.Unlock()
		return
	}
	if projPath := inferProjectPath(e); projPath != "" {
		if _, skip := pi.dropped[projPath]; skip {
			pi.mu.Unlock()
			return
		}
	}
	changed, projPath := pi.indexEntryLocked(e)
	if pi.building {
		pi.pending = append(pi.pending, projectIndexReplay{
			kind:  projectIndexReplayEntry,
			entry: cloneProjectIndexEntry(e),
		})
	}
	cb := pi.OnChanged
	pi.mu.Unlock()

	// Fire callback outside the lock to avoid deadlocks with consumers
	// that call back into ProjectIndex (e.g. SearchProjects).
	if changed && cb != nil {
		cb(projPath)
	}
}

// entryAffectsProjectIndex reports whether IndexEntry would read this entry
// into a project record. Dormant, superseded, and non-project rows do not.
func entryAffectsProjectIndex(e *Entry) bool {
	if e == nil {
		return false
	}
	if !projectCategories[e.Category] && !projectCategories[MapToCanonical(e.Category)] {
		return false
	}
	if e.Status == StatusDormant || e.Status == StatusSuperseded {
		return false
	}
	return inferProjectPath(e) != ""
}

// cloneProjectIndexEntry copies the fields the project index reads. Embeddings
// and graph edges stay on the live row; the queue only has to outlive the rescan.
func cloneProjectIndexEntry(e *Entry) Entry {
	out := *e
	out.Embedding = nil
	out.RelatedIDs = nil
	out.RelatedEdges = nil
	out.EvidenceIDs = nil
	out.Versions = nil
	out.Entities = nil
	out.ChildIDs = nil
	out.CompactForm = ""
	if e.Tags != nil {
		out.Tags = append([]string(nil), e.Tags...)
	}
	if e.Boundary != nil {
		boundary := *e.Boundary
		out.Boundary = &boundary
	}
	return out
}

// indexEntryLocked updates the index for a single entry (caller holds mu.Lock).
// Safe to call multiple times for the same entry (idempotent for EntryCount
// via entry ID tracking).
// Returns (changed, projectPath): changed is true when a new record was
// created or an existing record's LastActivity was updated.
func (pi *ProjectIndex) indexEntryLocked(e *Entry) (bool, string) {
	if !projectCategories[e.Category] && !projectCategories[MapToCanonical(e.Category)] {
		return false, ""
	}
	if e.Status == StatusDormant || e.Status == StatusSuperseded {
		return false, ""
	}

	// Determine project path from entry metadata.
	isOutput := isRecentTaskOutputEntry(e)
	projPath := inferProjectPath(e)
	if projPath == "" {
		return false, ""
	}
	if _, skip := pi.dropped[projPath]; skip {
		return false, ""
	}

	changed := false
	rec, ok := pi.records[projPath]
	if !ok {
		rec = &ProjectRecord{
			ProjectPath: projPath,
			seenIDs:     make(map[string]bool),
		}
		pi.records[projPath] = rec
		changed = true // new project record
	}

	// Deduplicate entry count: only increment for entries we haven't seen.
	if rec.seenIDs == nil {
		rec.seenIDs = make(map[string]bool)
	}
	if e.ID != "" && !rec.seenIDs[e.ID] {
		rec.seenIDs[e.ID] = true
		rec.EntryCount++
		// A new entry is a change even when its timestamp does not advance the
		// project's last activity: two saves in the same clock tick are
		// ordinary, and the host still has to hear about the second one.
		changed = true
	}

	// Update last activity.
	if e.UpdatedAt.After(rec.LastActivity) {
		rec.LastActivity = e.UpdatedAt
		// Update preview from the most recent entry.
		rec.Preview = truncateRunes(firstMeaningfulLine(e.Content), 150)
		changed = true // activity timestamp advanced
	}

	// Keep a stable project creation time. Older persisted entries may not have
	// CreatedAt populated, so use their update time as the best available
	// historical fallback rather than leaving the task without a display time.
	entryCreatedAt := e.CreatedAt
	if entryCreatedAt.IsZero() {
		entryCreatedAt = e.UpdatedAt
	}
	if !entryCreatedAt.IsZero() && (rec.CreatedAt.IsZero() || entryCreatedAt.Before(rec.CreatedAt)) {
		rec.CreatedAt = entryCreatedAt
	}

	// Merge tags.
	rec.Tags = mergeTagsDedup(rec.Tags, e.Tags)

	// Track categories.
	rec.Categories = addCategoryDedup(rec.Categories, e.Category)
	outputBecameLatest := false
	if isOutput {
		if !rec.HasOutput {
			changed = true
		}
		rec.HasOutput = true
		if e.UpdatedAt.After(rec.outputLastActivity) {
			rec.outputLastActivity = e.UpdatedAt
			rec.outputPreview = truncateRunes(outputPreviewLine(e.Content), 150)
			outputBecameLatest = true
			changed = true
		}
	}

	// Extract name.
	// Priority: Entry.Title (explicit, set by writer) > content-extracted title (heuristic).
	// Entry.Title is the mechanism-level fix: writers know what the entry is about
	// and set a clean title at creation time. Content extraction is the fallback
	// for legacy entries that don't have Title set.
	candidateName := e.Title
	candidateIsExplicit := candidateName != ""
	if candidateName == "" {
		candidateName = extractTitle(e.Content)
	}
	if candidateName != "" {
		better := false
		switch {
		case rec.Name == "":
			better = true
		case isOutput && !rec.nameFromOutput:
			better = true
		case isOutput && outputBecameLatest && candidateIsExplicit:
			better = true
		case candidateIsExplicit && !rec.nameExplicit:
			// Explicit Title wins over any content-extracted name.
			better = true
		case !candidateIsExplicit && !rec.nameExplicit && isHeadingTitle(candidateName) && !isHeadingTitle(rec.Name):
			// Among content-extracted names: heading beats first-line fallback.
			better = true
			// When both are explicit (or both are heuristic and same quality): keep first.
		}
		if better {
			rec.Name = candidateName
			rec.nameExplicit = candidateIsExplicit
			rec.nameFromOutput = isOutput
		}
	}

	// Extract workflow type from tags.
	if rec.WorkflowType == "" {
		for _, tag := range e.Tags {
			if strings.HasPrefix(tag, "workflow:") {
				rec.WorkflowType = strings.TrimPrefix(tag, "workflow:")
				break
			}
			if strings.HasPrefix(tag, "phase:") {
				// phase tags imply a workflow exists; type may be in another tag
				continue
			}
		}
	}

	return changed, projPath
}

// Search returns project records matching the query, sorted by relevance.
// Uses simple substring + tag matching for speed (<1ms).
func (pi *ProjectIndex) Search(query string, limit int) []ProjectRecord {
	return pi.SearchMatching(query, limit, nil)
}

// SearchMatching returns visible output-backed records that match query and
// predicate, ranked using the same relevance rules as Search. The predicate is
// applied before the result limit so filtered consumers do not lose matching
// records to unrelated results.
func (pi *ProjectIndex) SearchMatching(query string, limit int, predicate func(ProjectRecord) bool) []ProjectRecord {
	if limit <= 0 {
		limit = 10
	}
	query = strings.TrimSpace(query)

	pi.mu.RLock()
	defer pi.mu.RUnlock()

	if query == "" {
		// No query: return all projects sorted by last activity (most recent first).
		if predicate == nil {
			return pi.allSortedByActivityLocked(limit)
		}
		return pi.listRecentMatchingLocked(limit, predicate)
	}

	queryLower := strings.ToLower(query)
	queryTokens := strings.Fields(queryLower)

	type scored struct {
		rec   ProjectRecord
		score float64
	}
	var results []scored
	includeArchived := queryWantsArchived(queryLower)

	for _, rec := range pi.records {
		if !rec.HasOutput && !IsDurableTaskManagementRecord(rec) {
			continue
		}
		if p, ok := pi.prefs[rec.ProjectPath]; ok {
			if p.Hidden {
				continue
			}
			if p.Archived && !includeArchived {
				continue
			}
		}
		clone := pi.outputRecordCloneLocked(rec)
		if predicate != nil && !predicate(clone) {
			continue
		}
		score := pi.scoreRecord(&clone, queryLower, queryTokens)
		if score > 0 {
			results = append(results, scored{rec: clone, score: score})
		}
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		return results[i].rec.LastActivity.After(results[j].rec.LastActivity)
	})

	out := make([]ProjectRecord, 0, limit)
	for i := 0; i < len(results) && i < limit; i++ {
		out = append(out, results[i].rec)
	}
	return out
}

func queryWantsArchived(queryLower string) bool {
	return strings.Contains(queryLower, "archive") || strings.Contains(queryLower, "归档") || strings.Contains(queryLower, "歸檔")
}

// ListRecent returns the N most recently active projects.
func (pi *ProjectIndex) ListRecent(limit int) []ProjectRecord {
	if limit <= 0 {
		limit = 10
	}
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	return pi.allSortedByActivityLocked(limit)
}

// ListRecentMatching returns the newest visible records matching predicate.
// It applies the predicate before the limit, so callers can efficiently build
// filtered views without repeatedly broadening a recent-record query.
func (pi *ProjectIndex) ListRecentMatching(limit int, predicate func(ProjectRecord) bool) []ProjectRecord {
	if limit <= 0 {
		limit = 10
	}
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	return pi.listRecentMatchingLocked(limit, predicate)
}

// ListAllMatching returns every output-backed record that matches predicate,
// including hidden and archived records. It is intended for internal identity
// lookups where a soft-hidden record must still reserve its stable key.
// Durable task-management records are included even without output backing so
// a lost output entry cannot split one task into duplicate identities.
func (pi *ProjectIndex) ListAllMatching(predicate func(ProjectRecord) bool) []ProjectRecord {
	pi.mu.RLock()
	defer pi.mu.RUnlock()

	matched := make([]ProjectRecord, 0, len(pi.records))
	for _, rec := range pi.records {
		if !rec.HasOutput && !IsDurableTaskManagementRecord(rec) {
			continue
		}
		clone := pi.outputRecordCloneLocked(rec)
		if predicate != nil && !predicate(clone) {
			continue
		}
		matched = append(matched, clone)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		return matched[i].LastActivity.After(matched[j].LastActivity)
	})
	return matched
}

func (pi *ProjectIndex) listRecentMatchingLocked(limit int, predicate func(ProjectRecord) bool) []ProjectRecord {
	matched := make([]ProjectRecord, 0, min(limit, len(pi.records)))
	for _, rec := range pi.records {
		if !rec.HasOutput && !IsDurableTaskManagementRecord(rec) {
			continue
		}
		if pref, ok := pi.prefs[rec.ProjectPath]; ok && (pref.Hidden || pref.Archived) {
			continue
		}
		clone := pi.outputRecordCloneLocked(rec)
		if predicate != nil && !predicate(clone) {
			continue
		}
		matched = append(matched, clone)
	}
	sort.SliceStable(matched, func(i, j int) bool {
		iPinned := pi.prefs[matched[i].ProjectPath] != nil && pi.prefs[matched[i].ProjectPath].Pinned
		jPinned := pi.prefs[matched[j].ProjectPath] != nil && pi.prefs[matched[j].ProjectPath].Pinned
		if iPinned != jPinned {
			return iPinned
		}
		return matched[i].LastActivity.After(matched[j].LastActivity)
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	return matched
}

// Count returns the number of indexed projects.
func (pi *ProjectIndex) Count() int {
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	return len(pi.records)
}

// Get returns the record for a specific project path, or nil.
// The path is normalized so both slash styles match the same record.
func (pi *ProjectIndex) Get(projectPath string) *ProjectRecord {
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	key := normalizeProjectPath(toForwardSlash(projectPath))
	if rec, ok := pi.records[key]; ok {
		clone := *rec
		// Populate Archived from prefs.
		if p, ok := pi.prefs[projectPrefKey(rec.ProjectPath)]; ok && p.Archived {
			clone.Archived = true
		}
		return &clone
	}
	return nil
}

// ReplacePrefixedTags drops tags matching any of dropPrefixes on the project
// record, then appends addTags. Used when meta tags (e.g. remote_host:) must
// be replaced rather than unioned — IndexEntry only merge-appends tags.
func (pi *ProjectIndex) ReplacePrefixedTags(projectPath string, dropPrefixes []string, addTags []string) {
	if pi == nil || strings.TrimSpace(projectPath) == "" {
		return
	}
	pi.mu.Lock()
	defer pi.mu.Unlock()
	if !pi.replacePrefixedTagsLocked(projectPath, dropPrefixes, addTags) {
		return
	}
	if pi.building {
		pi.pending = append(pi.pending, projectIndexReplay{
			kind:         projectIndexReplayTags,
			path:         projectPath,
			dropPrefixes: append([]string(nil), dropPrefixes...),
			addTags:      append([]string(nil), addTags...),
		})
	}
}

// replacePrefixedTagsLocked updates one record. Caller holds pi.mu.
// False means the project is not in the live map.
func (pi *ProjectIndex) replacePrefixedTagsLocked(projectPath string, dropPrefixes []string, addTags []string) bool {
	key := normalizeProjectPath(toForwardSlash(projectPath))
	rec, ok := pi.records[key]
	if !ok || rec == nil {
		return false
	}
	shouldDrop := func(tag string) bool {
		for _, p := range dropPrefixes {
			if p != "" && strings.HasPrefix(tag, p) {
				return true
			}
		}
		return false
	}
	kept := make([]string, 0, len(rec.Tags)+len(addTags))
	seen := make(map[string]bool, len(rec.Tags)+len(addTags))
	for _, tag := range rec.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || shouldDrop(tag) || seen[tag] {
			continue
		}
		seen[tag] = true
		kept = append(kept, tag)
	}
	for _, tag := range addTags {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		kept = append(kept, tag)
	}
	rec.Tags = kept
	return true
}

// --- Task preferences (rename / pin / hide) ---

// SetCustomName sets a user-defined display name for a task.
// Pass empty name to clear (revert to auto-generated).
func (pi *ProjectIndex) SetCustomName(projectPath, name string) {
	pi.mu.Lock()
	p := pi.getOrCreatePrefLocked(projectPath)
	p.Name = strings.TrimSpace(name)
	pi.cleanupPrefLocked(projectPath)
	pi.mu.Unlock()
	pi.savePrefs()
}

// CustomName returns the user-set custom name, or empty if none.
func (pi *ProjectIndex) CustomName(projectPath string) string {
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	if p, ok := pi.prefs[projectPrefKey(projectPath)]; ok {
		return p.Name
	}
	return ""
}

// GetDisplayName returns the custom name if set, otherwise the auto-generated name.
func (pi *ProjectIndex) GetDisplayName(projectPath string) string {
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	key := projectPrefKey(projectPath)
	if p, ok := pi.prefs[key]; ok && p.Name != "" {
		return p.Name
	}
	if rec, ok := pi.records[key]; ok {
		return rec.Name
	}
	return ""
}

// SetPinned pins or unpins a task. Pinned tasks appear at the top of the list.
func (pi *ProjectIndex) SetPinned(projectPath string, pinned bool) {
	pi.mu.Lock()
	p := pi.getOrCreatePrefLocked(projectPath)
	p.Pinned = pinned
	pi.cleanupPrefLocked(projectPath)
	pi.mu.Unlock()
	pi.savePrefs()
}

// IsPinned returns whether a task is pinned.
func (pi *ProjectIndex) IsPinned(projectPath string) bool {
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	if p, ok := pi.prefs[projectPrefKey(projectPath)]; ok {
		return p.Pinned
	}
	return false
}

// SetHidden hides or unhides a task from the recent tasks list.
func (pi *ProjectIndex) SetHidden(projectPath string, hidden bool) {
	pi.mu.Lock()
	p := pi.getOrCreatePrefLocked(projectPath)
	p.Hidden = hidden
	pi.cleanupPrefLocked(projectPath)
	pi.mu.Unlock()
	pi.savePrefs()
}

// IsHidden returns whether a task is hidden.
func (pi *ProjectIndex) IsHidden(projectPath string) bool {
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	if p, ok := pi.prefs[projectPrefKey(projectPath)]; ok {
		return p.Hidden
	}
	return false
}

// SetArchived marks a task as archived or unarchived.
// Archived tasks are hidden by default (same as Hidden) but retain their
// experience in long-term memory.
func (pi *ProjectIndex) SetArchived(projectPath string, archived bool) {
	pi.mu.Lock()
	p := pi.getOrCreatePrefLocked(projectPath)
	p.Archived = archived
	pi.cleanupPrefLocked(projectPath)
	pi.mu.Unlock()
	pi.savePrefs()
}

// ClearTaskPrefs removes every user preference stored for a task. It is used
// when a task is permanently deleted, so a later task with the same path does
// not inherit a previous name, pin, hidden, or archive state.
func (pi *ProjectIndex) ClearTaskPrefs(projectPath string) {
	if pi == nil || strings.TrimSpace(projectPath) == "" {
		return
	}
	pi.mu.Lock()
	delete(pi.prefs, projectPrefKey(projectPath))
	pi.mu.Unlock()
	pi.savePrefs()
}

// SetTaskLLM pins a task to one provider and model. An empty provider or an
// empty model clears the pin, so the task follows 模型分配 again. A pin-only
// preference is kept.
func (pi *ProjectIndex) SetTaskLLM(projectPath, providerID, model string) {
	if pi == nil {
		return
	}
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if providerID == "" || model == "" {
		providerID, model = "", ""
	}
	pi.mu.Lock()
	p := pi.getOrCreatePrefLocked(projectPath)
	p.LLMProviderID = providerID
	p.LLMModel = model
	pi.cleanupPrefLocked(projectPath)
	pi.mu.Unlock()
	pi.savePrefs()
}

// TaskLLM returns the pinned provider and model. An incomplete pair is not a pin.
func (pi *ProjectIndex) TaskLLM(projectPath string) (providerID, model string) {
	if pi == nil {
		return "", ""
	}
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	p, ok := pi.prefs[projectPrefKey(projectPath)]
	if !ok || p == nil {
		return "", ""
	}
	providerID = strings.TrimSpace(p.LLMProviderID)
	model = strings.TrimSpace(p.LLMModel)
	if providerID == "" || model == "" {
		return "", ""
	}
	return providerID, model
}

// SetTaskCodingLLM pins the coding model of a task. An empty provider or an
// empty model clears that pin, so coding uses the assignment coding model
// again. The review pin is left as it is.
func (pi *ProjectIndex) SetTaskCodingLLM(projectPath, providerID, model string) {
	if pi == nil {
		return
	}
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if providerID == "" || model == "" {
		providerID, model = "", ""
	}
	pi.mu.Lock()
	p := pi.getOrCreatePrefLocked(projectPath)
	p.LLMCodingProviderID = providerID
	p.LLMCodingModel = model
	pi.cleanupPrefLocked(projectPath)
	pi.mu.Unlock()
	pi.savePrefs()
}

// TaskCodingLLM returns the pinned coding provider and model. An incomplete
// pair is not a pin.
func (pi *ProjectIndex) TaskCodingLLM(projectPath string) (providerID, model string) {
	if pi == nil {
		return "", ""
	}
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	p, ok := pi.prefs[projectPrefKey(projectPath)]
	if !ok || p == nil {
		return "", ""
	}
	providerID = strings.TrimSpace(p.LLMCodingProviderID)
	model = strings.TrimSpace(p.LLMCodingModel)
	if providerID == "" || model == "" {
		return "", ""
	}
	return providerID, model
}

// IsArchived returns whether a task is archived.
func (pi *ProjectIndex) IsArchived(projectPath string) bool {
	pi.mu.RLock()
	defer pi.mu.RUnlock()
	if p, ok := pi.prefs[projectPrefKey(projectPath)]; ok {
		return p.Archived
	}
	return false
}

// getOrCreatePrefLocked returns the pref for a path, creating if needed.
// Caller must hold pi.mu.Lock.
func (pi *ProjectIndex) getOrCreatePrefLocked(projectPath string) *TaskPref {
	projectPath = projectPrefKey(projectPath)
	p, ok := pi.prefs[projectPath]
	if !ok {
		p = &TaskPref{}
		pi.prefs[projectPath] = p
	}
	return p
}

// cleanupPrefLocked removes the pref entry if all fields are zero-value,
// keeping the JSON file clean.
func (pi *ProjectIndex) cleanupPrefLocked(projectPath string) {
	projectPath = projectPrefKey(projectPath)
	if p, ok := pi.prefs[projectPath]; ok {
		if p.Name == "" && !p.Pinned && !p.Hidden && !p.Archived &&
			strings.TrimSpace(p.LLMProviderID) == "" && strings.TrimSpace(p.LLMModel) == "" &&
			strings.TrimSpace(p.LLMCodingProviderID) == "" && strings.TrimSpace(p.LLMCodingModel) == "" {
			delete(pi.prefs, projectPath)
		}
	}
}

func projectPrefKey(projectPath string) string {
	return normalizeProjectPath(toForwardSlash(strings.TrimSpace(projectPath)))
}

func normalizeTaskPrefs(input map[string]*TaskPref) map[string]*TaskPref {
	out := make(map[string]*TaskPref, len(input))
	for path, pref := range input {
		if pref == nil {
			continue
		}
		key := projectPrefKey(path)
		if key == "" {
			continue
		}
		merged := out[key]
		if merged == nil {
			copyPref := *pref
			out[key] = &copyPref
			continue
		}
		if merged.Name == "" {
			merged.Name = pref.Name
		}
		merged.Pinned = merged.Pinned || pref.Pinned
		merged.Hidden = merged.Hidden || pref.Hidden
		merged.Archived = merged.Archived || pref.Archived
		if strings.TrimSpace(merged.LLMProviderID) == "" {
			merged.LLMProviderID = strings.TrimSpace(pref.LLMProviderID)
		}
		if strings.TrimSpace(merged.LLMModel) == "" {
			merged.LLMModel = strings.TrimSpace(pref.LLMModel)
		}
		if strings.TrimSpace(merged.LLMCodingProviderID) == "" {
			merged.LLMCodingProviderID = strings.TrimSpace(pref.LLMCodingProviderID)
		}
		if strings.TrimSpace(merged.LLMCodingModel) == "" {
			merged.LLMCodingModel = strings.TrimSpace(pref.LLMCodingModel)
		}
	}
	return out
}

type persistedPrefs struct {
	Version int                  `json:"version,omitempty"`
	Prefs   map[string]*TaskPref `json:"prefs"`
}

func ensureTaskPrefsSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS task_prefs (
			project_path TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			pinned INTEGER NOT NULL DEFAULT 0,
			hidden INTEGER NOT NULL DEFAULT 0,
			archived INTEGER NOT NULL DEFAULT 0,
			llm_provider_id TEXT NOT NULL DEFAULT '',
			llm_model TEXT NOT NULL DEFAULT '',
			llm_coding_provider_id TEXT NOT NULL DEFAULT '',
			llm_coding_model TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		);
	`)
	return err
}

func (pi *ProjectIndex) initPrefsStore() {
	if pi.prefsDB == nil {
		return
	}
	if err := ensureTaskPrefsSchema(pi.prefsDB); err != nil {
		log.Printf("[ProjectIndex] init task_prefs schema failed: %v", err)
		return
	}
	pi.loadPrefsFromSQLite()
	pi.migrateLegacyPrefsJSON()
}

func (pi *ProjectIndex) loadPrefsFromSQLite() {
	if pi.prefsDB == nil {
		return
	}
	rows, err := pi.prefsDB.Query(`
		SELECT project_path, name, pinned, hidden, archived,
			llm_provider_id, llm_model, llm_coding_provider_id, llm_coding_model
		FROM task_prefs`)
	if err != nil {
		log.Printf("[ProjectIndex] load task_prefs failed: %v", err)
		return
	}
	defer rows.Close()
	loaded := make(map[string]*TaskPref)
	for rows.Next() {
		var (
			path, name, llmProv, llmModel, codingProv, codingModel string
			pinned, hidden, archived                               int
		)
		if err := rows.Scan(&path, &name, &pinned, &hidden, &archived, &llmProv, &llmModel, &codingProv, &codingModel); err != nil {
			continue
		}
		loaded[path] = &TaskPref{
			Name:                name,
			Pinned:              pinned != 0,
			Hidden:              hidden != 0,
			Archived:            archived != 0,
			LLMProviderID:       llmProv,
			LLMModel:            llmModel,
			LLMCodingProviderID: codingProv,
			LLMCodingModel:      codingModel,
		}
	}
	if len(loaded) > 0 {
		pi.prefs = normalizeTaskPrefs(loaded)
	}
}

func (pi *ProjectIndex) migrateLegacyPrefsJSON() {
	if pi.prefsPath == "" || pi.prefsDB == nil {
		return
	}
	data, err := os.ReadFile(pi.prefsPath)
	if err != nil {
		pi.migrateFromTaskNames()
		return
	}
	var pp persistedPrefs
	if json.Unmarshal(data, &pp) != nil || pp.Prefs == nil {
		return
	}
	migrated := normalizeTaskPrefs(pp.Prefs)
	if pp.Version < taskPrefsVersion {
		migrateTaskPrefsMapToCodingBase(migrated)
	}
	// Merge into any existing SQLite prefs (SQLite rows take precedence if present).
	for k, v := range migrated {
		if _, exists := pi.prefs[k]; !exists {
			pi.prefs[k] = v
		}
	}
	if pi.savePrefsToSQLite() {
		_ = os.Rename(pi.prefsPath, pi.prefsPath+".migrated")
		log.Printf("[ProjectIndex] migrated %d task prefs from task_prefs.json to SQLite", len(migrated))
	}
}

// taskPrefsVersion is the legacy schema version of task_prefs.json.
//
// v1 (coding-as-base) inverted the follow direction: before v1 a coding task
// stored only a review pin and let the coding slot follow it, so "review
// pinned, coding empty" meant both roles ran the review pair. Under the
// coding-as-base semantics an empty coding slot means the 模型分配 coding
// model, which can differ — so the v0→v1 migration materializes that follow
// into an explicit coding pin and the two roles become independently settable
// with their old effective values preserved.
const taskPrefsVersion = 1

func migrateTaskPrefsMapToCodingBase(prefs map[string]*TaskPref) {
	for _, p := range prefs {
		if p == nil {
			continue
		}
		if strings.TrimSpace(p.LLMCodingProviderID) != "" || strings.TrimSpace(p.LLMCodingModel) != "" {
			continue
		}
		if strings.TrimSpace(p.LLMProviderID) == "" || strings.TrimSpace(p.LLMModel) == "" {
			continue
		}
		p.LLMCodingProviderID = strings.TrimSpace(p.LLMProviderID)
		p.LLMCodingModel = strings.TrimSpace(p.LLMModel)
	}
}

// migrateFromTaskNames migrates the old task_names.json (map[string]string)
// into SQLite task_prefs. One-time migration on first load.
func (pi *ProjectIndex) migrateFromTaskNames() {
	if pi.prefsPath == "" || pi.prefsDB == nil {
		return
	}
	oldPath := filepath.Join(filepath.Dir(pi.prefsPath), "task_names.json")
	data, err := os.ReadFile(oldPath)
	if err != nil {
		return
	}
	var names map[string]string
	if json.Unmarshal(data, &names) != nil || len(names) == 0 {
		return
	}
	for path, name := range names {
		key := projectPrefKey(path)
		if _, exists := pi.prefs[key]; !exists {
			pi.prefs[key] = &TaskPref{Name: name}
		}
	}
	if pi.savePrefsToSQLite() {
		_ = os.Remove(oldPath)
		log.Printf("[ProjectIndex] migrated %d custom names from task_names.json to SQLite", len(names))
	}
}

func (pi *ProjectIndex) savePrefs() {
	_ = pi.savePrefsToSQLite()
}

func (pi *ProjectIndex) savePrefsToSQLite() bool {
	pi.prefsWriteMu.Lock()
	defer pi.prefsWriteMu.Unlock()
	pi.mu.RLock()
	db := pi.prefsDB
	if db == nil {
		pi.mu.RUnlock()
		return false
	}
	snapshot := make(map[string]TaskPref, len(pi.prefs))
	for k, v := range pi.prefs {
		if v != nil {
			snapshot[k] = *v
		}
	}
	pi.mu.RUnlock()

	tx, err := db.Begin()
	if err != nil {
		log.Printf("[ProjectIndex] savePrefs begin tx failed: %v", err)
		return false
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM task_prefs`); err != nil {
		log.Printf("[ProjectIndex] savePrefs clear failed: %v", err)
		return false
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	stmt, err := tx.Prepare(`
		INSERT INTO task_prefs(
			project_path, name, pinned, hidden, archived,
			llm_provider_id, llm_model, llm_coding_provider_id, llm_coding_model, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		log.Printf("[ProjectIndex] savePrefs prepare failed: %v", err)
		return false
	}
	defer stmt.Close()
	for path, p := range snapshot {
		if _, err := stmt.Exec(
			path, p.Name, boolToInt(p.Pinned), boolToInt(p.Hidden), boolToInt(p.Archived),
			p.LLMProviderID, p.LLMModel, p.LLMCodingProviderID, p.LLMCodingModel, now,
		); err != nil {
			log.Printf("[ProjectIndex] savePrefs insert %q failed: %v", path, err)
			return false
		}
	}
	if err := tx.Commit(); err != nil {
		log.Printf("[ProjectIndex] savePrefs commit failed: %v", err)
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

func (pi *ProjectIndex) allSortedByActivityLocked(limit int) []ProjectRecord {
	all := make([]ProjectRecord, 0, len(pi.records))
	for _, rec := range pi.records {
		// Skip hidden and archived tasks.
		if p, ok := pi.prefs[rec.ProjectPath]; ok && (p.Hidden || p.Archived) {
			continue
		}
		if !rec.HasOutput {
			continue
		}
		all = append(all, pi.outputRecordCloneLocked(rec))
	}
	// Sort: pinned first (by activity within pinned group), then unpinned by activity.
	sort.SliceStable(all, func(i, j int) bool {
		iPinned := pi.prefs[all[i].ProjectPath] != nil && pi.prefs[all[i].ProjectPath].Pinned
		jPinned := pi.prefs[all[j].ProjectPath] != nil && pi.prefs[all[j].ProjectPath].Pinned
		if iPinned != jPinned {
			return iPinned // pinned items first
		}
		return all[i].LastActivity.After(all[j].LastActivity)
	})
	if len(all) > limit {
		all = all[:limit]
	}
	return all
}

func (pi *ProjectIndex) outputRecordCloneLocked(rec *ProjectRecord) ProjectRecord {
	clone := *rec
	if !clone.outputLastActivity.IsZero() {
		clone.LastActivity = clone.outputLastActivity
		clone.Preview = clone.outputPreview
	}
	if p, ok := pi.prefs[rec.ProjectPath]; ok && p.Archived {
		clone.Archived = true
	}
	return clone
}

func (pi *ProjectIndex) scoreRecord(rec *ProjectRecord, queryLower string, queryTokens []string) float64 {
	var score float64

	nameLower := strings.ToLower(rec.Name)
	pathLower := strings.ToLower(rec.ProjectPath)
	previewLower := strings.ToLower(rec.Preview)

	// Archive keyword matching: English and Chinese terms find archived tasks.
	if p, ok := pi.prefs[rec.ProjectPath]; ok && p.Archived {
		if queryWantsArchived(queryLower) {
			score += 10.0
		}
	}

	// Exact substring match in name (highest weight).
	if strings.Contains(nameLower, queryLower) {
		score += 10.0
	}

	// Exact substring match in project path.
	if strings.Contains(pathLower, queryLower) {
		score += 5.0
	}

	// Token-level matching in tags.
	for _, token := range queryTokens {
		for _, tag := range rec.Tags {
			if strings.Contains(strings.ToLower(tag), token) {
				score += 3.0
				break
			}
		}
	}

	// Token-level matching in name.
	for _, token := range queryTokens {
		if strings.Contains(nameLower, token) {
			score += 2.0
		}
	}

	// Substring match in preview.
	if strings.Contains(previewLower, queryLower) {
		score += 1.0
	}

	// Recency boost should rank matched projects, not make every recent project a match.
	if score > 0 && time.Since(rec.LastActivity) < 24*time.Hour {
		score += 0.5
	}

	return score
}

func hasRecentTaskOutputTag(tags []string) bool {
	for _, tag := range tags {
		if tag == "tangible_output" || strings.HasPrefix(tag, "output_tool:") {
			return true
		}
	}
	return false
}

// IsDurableTaskManagementEntry reports whether an entry is a user-created
// task-management row. These must survive capacity eviction: the sidebar
// list is rebuilt only from active memory, while the task directories
// themselves stay on disk.
func IsDurableTaskManagementEntry(e *Entry) bool {
	if e == nil {
		return false
	}
	if MapToCanonical(e.Category) != CategoryTaskArtifact {
		return false
	}
	if hasTag(e.Tags, "task_management") || hasTag(e.Tags, "task_user_created") || hasTag(e.Tags, "task_user_saved") {
		return true
	}
	return hasTag(e.Tags, "manual_task") && hasTag(e.Tags, "recent_task")
}

// IsDurableTaskManagementRecord reports whether a project record carries the
// durable task-management identity tags. Listing paths must keep these rows
// visible even when HasOutput is false: the backing output entry can be lost
// to eviction, supersession, or a partial reindex, and hiding the row would
// make a user-created task vanish from the task list.
func IsDurableTaskManagementRecord(rec *ProjectRecord) bool {
	if rec == nil {
		return false
	}
	if hasTag(rec.Tags, "task_management") || hasTag(rec.Tags, "task_user_created") || hasTag(rec.Tags, "task_user_saved") {
		return true
	}
	return hasTag(rec.Tags, "manual_task") && hasTag(rec.Tags, "recent_task")
}

func isRecentTaskOutputEntry(e *Entry) bool {
	if e == nil {
		return false
	}
	cat := MapToCanonical(e.Category)
	sourceType := strings.ToLower(strings.TrimSpace(e.SourceType))
	if cat == CategoryProjectKnowledge {
		return sourceType == "task_sediment" && hasRecentTaskOutputTag(e.Tags)
	}
	if cat != CategoryTaskArtifact {
		return false
	}
	switch sourceType {
	case "", "task_artifact", "workflow_output", "workflow_output_ref":
		return true
	case "manual":
		return hasRecentTaskOutputTag(e.Tags) || looksLikeProjectPath(inferProjectPath(e))
	case "conversation_trim_ref", "context_checkpoint_ref", "session_start_extraction":
		return false
	default:
		return strings.Contains(sourceType, "workflow_output")
	}
}

func outputPreviewLine(content string) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimLeft(line, "#>*- \t"))
		lower := strings.ToLower(trimmed)
		for _, prefix := range []string{"result:", "output:", "artifact:", "artifacts:"} {
			if strings.HasPrefix(lower, prefix) {
				candidate := strings.TrimSpace(trimmed[len(prefix):])
				if candidate != "" && !isGenericOutputPreviewLine(candidate) {
					return candidate
				}
				for _, next := range lines[i+1:] {
					candidate = strings.TrimSpace(strings.TrimLeft(next, "#>*- \t"))
					if candidate != "" && !isGenericOutputPreviewLine(candidate) {
						return candidate
					}
				}
			}
		}
	}
	return firstMeaningfulLine(content)
}

func isGenericOutputPreviewLine(line string) bool {
	lower := strings.ToLower(strings.Trim(strings.TrimSpace(line), " .,!?:;"))
	switch lower {
	case "", "done", "completed", "finished", "updated", "fixed", "success", "ok":
		return true
	default:
		return false
	}
}

// inferProjectPath extracts a project path from an entry's metadata.
// Priority: Boundary > SourceURL directory > path-like tags > empty.
func inferProjectPath(e *Entry) string {
	if e != nil && e.Boundary != nil && strings.TrimSpace(e.Boundary.ProjectPath) != "" {
		return strings.TrimSpace(e.Boundary.ProjectPath)
	}
	// SourceURL: if it looks like a file path, use its directory. For
	// generated memory_refs files, prefer explicit project path tags below so
	// the navigation scene points at the real project instead of the cache dir.
	deferredSourceDir := ""
	if e.SourceURL != "" {
		if LooksLikeFilePath(e.SourceURL) {
			// Normalize to forward slashes for consistent Dir() behavior
			// across platforms (Linux filepath.Dir doesn't split on '\').
			fwd := toForwardSlash(e.SourceURL)
			dir := pathDir(fwd)
			if dir != "." && dir != "" && looksLikeProjectPath(dir) {
				if strings.Contains(fwd, "/memory_refs/") {
					deferredSourceDir = normalizeProjectPath(dir)
				} else {
					return normalizeProjectPath(dir)
				}
			}
		}
	}

	// Tags: fall back to path-like values for legacy entries.
	for _, tag := range e.Tags {
		fwd := toForwardSlash(tag)
		if looksLikeProjectPath(fwd) {
			return normalizeProjectPath(fwd)
		}
	}

	return deferredSourceDir
}

// toForwardSlash replaces all backslashes with forward slashes.
func toForwardSlash(s string) string {
	return strings.ReplaceAll(s, "\\", "/")
}

// pathDir returns the directory portion of a forward-slash path.
// Unlike filepath.Dir, this always uses '/' as separator, making it
// cross-platform safe for Windows paths processed on Linux.
//
// Matches filepath.Dir semantics: trailing slash means "this is a directory",
// so pathDir("/a/b/") returns "/a/b" (not "/a").
func pathDir(fwdPath string) string {
	// Trailing slash → the path itself is a directory; return it cleaned.
	if len(fwdPath) > 1 && fwdPath[len(fwdPath)-1] == '/' {
		return strings.TrimRight(fwdPath, "/")
	}
	idx := strings.LastIndex(fwdPath, "/")
	if idx < 0 {
		return "."
	}
	dir := fwdPath[:idx]
	if dir == "" {
		return "/"
	}
	return dir
}

// normalizeProjectPath converts a forward-slash path back to the canonical
// form for its platform: Windows paths (drive letter like D:/) get backslashes,
// Unix paths keep forward slashes. This ensures deterministic output regardless
// of the host OS (Linux CI processing Windows paths from user data).
func normalizeProjectPath(fwdPath string) string {
	// Clean up double slashes first (applies to both platforms).
	for strings.Contains(fwdPath, "//") {
		fwdPath = strings.ReplaceAll(fwdPath, "//", "/")
	}
	// Detect Windows path: second char is ':' (e.g. "D:/workprj/snake").
	// Uppercase the drive letter so keys match regardless of input casing.
	if len(fwdPath) >= 2 && fwdPath[1] == ':' {
		fwdPath = strings.ToUpper(fwdPath[:1]) + fwdPath[1:]
		return strings.ReplaceAll(fwdPath, "/", "\\")
	}
	return fwdPath
}

// LooksLikeFilePath returns true if s looks like an absolute file path
// (Windows drive letter, Unix absolute, or home-relative).
func LooksLikeFilePath(s string) bool {
	if len(s) < 3 {
		return false
	}
	// Windows: C:\... or D:\...
	if len(s) >= 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return true
	}
	// Home directory (~/… or ~\…).
	if maclawpath.IsHomePath(s) {
		return true
	}
	// Unix absolute path — require at least 2 segments to avoid matching
	// content fragments like "/path" or "/tmp". Real project paths are
	// "/home/user/project" (3+ segments).
	if s[0] == '/' && len(s) > 1 {
		segments := 0
		for _, c := range s {
			if c == '/' {
				segments++
			}
		}
		// "/home/user" has 2 slashes → accepted.
		// "/path.dirname" has 1 slash → rejected.
		if segments >= 2 {
			return true
		}
	}
	return false
}

func looksLikeProjectPath(s string) bool {
	// Normalize to forward slashes for cross-platform consistency.
	// On Linux, filepath.Ext/Split don't recognize '\' as separator.
	fwd := toForwardSlash(s)
	if !LooksLikeFilePath(fwd) {
		return false
	}
	// Must not look like a regular file (has short extension like .go, .json).
	// Use last '/' to find the basename, then check for extension.
	lastSlash := strings.LastIndex(fwd, "/")
	base := fwd
	if lastSlash >= 0 {
		base = fwd[lastSlash+1:]
	}
	if dotIdx := strings.LastIndex(base, "."); dotIdx >= 0 {
		ext := base[dotIdx:]
		if len(ext) > 0 && len(ext) <= 5 {
			return false
		}
	}
	// Must have at least 2 path segments — bare roots like "C:/" or "/" are
	// not meaningful project paths.
	// Trim trailing slash, then check for at least one '/' after any drive prefix.
	trimmed := strings.TrimRight(fwd, "/")
	if trimmed == "" {
		return false // root "/"
	}
	// For Windows paths like "D:", strip the drive prefix.
	checkPart := trimmed
	if len(checkPart) >= 2 && checkPart[1] == ':' {
		checkPart = checkPart[2:] // "D:/workprj/snake" → "/workprj/snake"
	}
	// Need at least one '/' in the remaining part for 2+ segments.
	if !strings.Contains(checkPart, "/") {
		return false
	}
	return true
}

// extractTitle extracts a human-readable title from content.
// Tries: first markdown heading, then first non-empty meaningful line.
// Strips common noise prefixes that appear in memory entries.
func extractTitle(content string) string {
	lines := strings.SplitN(content, "\n", 15)
	// Pass 1: look for markdown headings (highest quality).
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			return cleanTitle(strings.TrimPrefix(line, "# "))
		}
		if strings.HasPrefix(line, "## ") {
			return cleanTitle(strings.TrimPrefix(line, "## "))
		}
	}
	// Pass 2: first non-empty, non-noise line.
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Skip lines that are just metadata/labels, not real titles.
		if isTitleNoiseLine(line) {
			continue
		}
		return truncateRunes(cleanTitle(line), 60)
	}
	return ""
}

// isHeadingTitle returns true if the title was extracted from a markdown heading
// (contains no leading noise and is reasonably short). Used for quality comparison.
func isHeadingTitle(title string) bool {
	if title == "" {
		return false
	}
	// Heading-extracted titles are clean and short; first-line fallbacks
	// tend to be longer or contain path-like content.
	r := []rune(title)
	return len(r) <= 80 && !strings.ContainsAny(title, "\\/")
}

// cleanTitle removes common noise from extracted titles.
func cleanTitle(s string) string {
	s = strings.TrimSpace(s)
	// Strip leading markdown list markers: "- ", "* ", "1. "
	for _, prefix := range []string{"- ", "* ", "• "} {
		s = strings.TrimPrefix(s, prefix)
	}
	if len(s) > 2 && s[0] >= '0' && s[0] <= '9' && (s[1] == '.' || (s[1] >= '0' && s[1] <= '9' && len(s) > 3 && s[2] == '.')) {
		if idx := strings.Index(s, ". "); idx >= 0 && idx < 4 {
			s = s[idx+2:]
		}
	}
	// Strip leading/trailing bold markers: **text** → text
	s = strings.TrimPrefix(s, "**")
	s = strings.TrimSuffix(s, "**")
	s = strings.TrimSpace(s)
	// Strip leading decorative pictographs (common in workflow documents).
	s = strings.TrimSpace(textutil.StripLeadingEmojiCluster(s))
	// Strip phase prefixes that make all tasks look the same.
	for _, prefix := range []string{
		"需求文档：", "需求文档:", "需求文档 —", "需求文档—",
		"技术设计文档：", "技术设计文档:", "技术设计：", "技术设计:",
		"任务列表：", "任务列表:", "任务拆分：", "任务拆分:",
		"Requirements:", "Technical Design:", "Task List:",
	} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			break
		}
	}
	return s
}

// isTitleNoiseLine returns true if the line is metadata/noise, not a real title.
func isTitleNoiseLine(line string) bool {
	lower := strings.ToLower(line)
	// Phase labels, timestamps, metadata prefixes.
	for _, prefix := range []string{
		"---", "```", "<!--", "category:", "tags:", "scope:",
		"created:", "updated:", "source:", "phase:",
		"working directory:", "task id:",
		"[系统", "[system", "[recover", "[执行",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	// The empty-task template sentence is not a title. Leaving it extractable
	// makes every instruction-less row share one name.
	if lower == "created from task management." {
		return true
	}
	// Markdown metadata lines: "- **key**: value" or "- key: value"
	trimmed := strings.TrimLeft(line, "- *")
	if idx := strings.Index(trimmed, ":"); idx > 0 && idx < 20 {
		key := strings.ToLower(strings.TrimRight(trimmed[:idx], "* "))
		for _, mk := range []string{
			"项目名称", "地址", "端口", "用户", "密码", "路径",
			"name", "address", "host", "port", "user", "path", "url",
			"status", "version", "type", "模型", "状态", "版本", "类型",
		} {
			if key == mk {
				return true
			}
		}
	}
	// Pure path lines.
	if LooksLikeFilePath(line) {
		return true
	}
	// Lines that are mostly path-like (contain backslash sequences).
	if strings.Count(line, "\\") >= 2 {
		return true
	}
	return false
}

// firstMeaningfulLine returns the first line a person would read as content.
// Headings and title-noise (paths, source/created lines, the empty-task
// template) are not previews: otherwise an unnamed row's list title, which
// falls back to the preview, becomes that shared metadata.
func firstMeaningfulLine(content string) string {
	lines := strings.SplitN(content, "\n", 20)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || isTitleNoiseLine(line) {
			continue
		}
		return line
	}
	return ""
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "..."
}

func mergeTagsDedup(existing, newTags []string) []string {
	if len(newTags) == 0 {
		return existing
	}
	set := make(map[string]bool, len(existing))
	for _, t := range existing {
		set[t] = true
	}
	for _, t := range newTags {
		if !set[t] {
			existing = append(existing, t)
			set[t] = true
		}
	}
	return existing
}

func addCategoryDedup(cats []Category, c Category) []Category {
	for _, existing := range cats {
		if existing == c {
			return cats
		}
	}
	return append(cats, c)
}
