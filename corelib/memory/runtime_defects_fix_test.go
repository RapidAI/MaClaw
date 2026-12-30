package memory

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type stubExtractLLM struct {
	mu      sync.Mutex
	calls   int
	handler func(ctx context.Context, call int, prompt string) (string, error)
}

func (s *stubExtractLLM) ChatCall(messages []map[string]string) (string, error) {
	return s.ChatCallContext(context.Background(), messages)
}

func (s *stubExtractLLM) ChatCallContext(ctx context.Context, messages []map[string]string) (string, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.mu.Unlock()
	prompt := ""
	if len(messages) > 0 {
		prompt = messages[len(messages)-1]["content"]
	}
	return s.handler(ctx, call, prompt)
}

func (s *stubExtractLLM) IsConfigured() bool { return true }

func TestM1_OnlineExtractor_DeadlineNotMaskedAsNoop(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStoreWithModeAndLegacyJSON(dir, StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithModeAndLegacyJSON: %v", err)
	}
	t.Cleanup(store.Stop)

	// Seed an existing entry so Phase 2 invokes classifyOperation via LLM.
	if err := store.Save(Entry{
		ID:       "seed-1",
		Content:  "User prefers Go for backend services",
		Category: CategoryUserFact,
		OwnerID:  "owner-1",
		Status:   StatusActive,
	}); err != nil {
		t.Fatalf("store.Save: %v", err)
	}

	llm := &stubExtractLLM{
		handler: func(ctx context.Context, call int, prompt string) (string, error) {
			if call == 1 {
				return `[{"content":"User prefers Go for backend services and Rust for CLI tools","category":"user_fact","tags":["go","rust"]}]`, nil
			}
			return "", context.DeadlineExceeded
		},
	}

	oe := NewOnlineExtractor(store, llm)
	oe.SetCooldown(0)
	res := oe.ExtractAndIntegrate(context.Background(), []ConversationMessage{
		{Role: "user", Content: "I prefer Go for backend services and Rust for CLI tools"},
		{Role: "assistant", Content: "Got it, I will remember your language preferences."},
	}, "", time.Now(), "owner-1", WriteContext{OwnerID: "owner-1"})

	if !res.Aborted {
		t.Fatalf("expected Aborted=true on Phase 2 deadline, got %+v", res)
	}
	if res.AbortReason != "deadline_exceeded" {
		t.Fatalf("expected AbortReason=deadline_exceeded, got %q", res.AbortReason)
	}
	if res.Noops != 0 {
		t.Fatalf("deadline error must not be masked as OpNoop, got Noops=%d", res.Noops)
	}
	if res.ProcessedFacts != 0 || res.ExtractedFacts != 1 {
		t.Fatalf("expected ProcessedFacts=0 ExtractedFacts=1, got %+v", res)
	}
}

func TestM1_OnlineExtractor_BlankFactFilteredBeforeExtractedCount(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStoreWithModeAndLegacyJSON(dir, StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithModeAndLegacyJSON: %v", err)
	}
	t.Cleanup(store.Stop)

	llm := &stubExtractLLM{
		handler: func(ctx context.Context, call int, prompt string) (string, error) {
			return `[{"content":"   ","category":"user_fact"},{"content":"User uses MacLaw on Windows","category":"user_fact","tags":["maclaw"]}]`, nil
		},
	}
	oe := NewOnlineExtractor(store, llm)
	oe.SetCooldown(0)
	res := oe.ExtractAndIntegrate(context.Background(), []ConversationMessage{
		{Role: "user", Content: "I use MacLaw on Windows"},
		{Role: "assistant", Content: "Noted that you use MacLaw on Windows."},
	}, "", time.Now(), "owner-1", WriteContext{OwnerID: "owner-1"})

	if res.Aborted || res.Errors != 0 {
		t.Fatalf("unexpected error/abort: %+v", res)
	}
	if res.ExtractedFacts != 1 || res.ProcessedFacts != 1 || res.Added != 1 {
		t.Fatalf("expected ExtractedFacts=1 ProcessedFacts=1 Added=1, got %+v", res)
	}
}

func TestM1_OnlineExtractionQueue_PreemptionDoesNotCountAsAttempt(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStoreWithModeAndLegacyJSON(dir, StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithModeAndLegacyJSON: %v", err)
	}
	t.Cleanup(store.Stop)

	var calls atomic.Int32
	llm := &stubExtractLLM{
		handler: func(ctx context.Context, call int, prompt string) (string, error) {
			n := calls.Add(1)
			if n <= 3 {
				return "", context.Canceled
			}
			return `[{"content":"Recovered after 3 preemptions","category":"user_fact"}]`, nil
		},
	}

	oe := NewOnlineExtractor(store, llm)
	oe.SetCooldown(0)
	store.SetOnlineExtractor(oe)
	q := oe.extractionQueue()
	q.mu.Lock()
	q.preemptBackoff = 5 * time.Millisecond
	q.retryBackoff = func(attempt int) time.Duration { return 5 * time.Millisecond }
	q.mu.Unlock()

	_ = oe.EnqueueExtraction(context.Background(), []ConversationMessage{
		{Role: "user", Content: "Remember this after preemption"},
		{Role: "assistant", Content: "Sure, I will keep that in mind."},
	}, "", time.Now(), "owner-preempt", WriteContext{OwnerID: "owner-preempt"})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if calls.Load() >= 4 {
			q.mu.Lock()
			pendingCount := len(q.pending)
			q.mu.Unlock()
			if pendingCount == 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	if calls.Load() < 4 {
		t.Fatalf("expected >=4 calls (3 preemptions + 1 success), got %d", calls.Load())
	}
	var dlCount int
	if err := store.sqliteDB().QueryRow(`SELECT COUNT(*) FROM online_extraction_dead_letters`).Scan(&dlCount); err != nil {
		t.Fatalf("query dead letters: %v", err)
	}
	if dlCount != 0 {
		t.Fatalf("preemption must not dead-letter messages, got %d dead letters", dlCount)
	}
}

func TestM1_OnlineExtractionQueue_FiveRealFailuresDeadLetterOnlyProcessedBatch(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStoreWithModeAndLegacyJSON(dir, StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithModeAndLegacyJSON: %v", err)
	}
	t.Cleanup(store.Stop)

	var calls atomic.Int32
	var appendedOnce sync.Once
	var oe *OnlineExtractor
	llm := &stubExtractLLM{
		handler: func(ctx context.Context, call int, prompt string) (string, error) {
			n := calls.Add(1)
			if n <= 5 {
				if n == 5 {
					// Append a new message concurrently while the 5th attempt is failing.
					appendedOnce.Do(func() {
						_ = oe.EnqueueExtraction(context.Background(), []ConversationMessage{
							{Role: "user", Content: "Fresh turn that should survive dead-lettering"},
							{Role: "assistant", Content: "Acknowledged the fresh turn."},
						}, "", time.Now(), "owner-dl", WriteContext{OwnerID: "owner-dl"})
					})
				}
				return "", errors.New("upstream 500 error")
			}
			return `[{"content":"Fresh turn survived dead-lettering","category":"user_fact"}]`, nil
		},
	}

	oe = NewOnlineExtractor(store, llm)
	oe.SetCooldown(0)
	store.SetOnlineExtractor(oe)
	q := oe.extractionQueue()
	q.mu.Lock()
	q.retryBackoff = func(attempt int) time.Duration { return 5 * time.Millisecond }
	q.mu.Unlock()

	_ = oe.EnqueueExtraction(context.Background(), []ConversationMessage{
		{Role: "user", Content: "Poison batch that fails 5 times"},
		{Role: "assistant", Content: "Response for poison batch."},
	}, "", time.Now(), "owner-dl", WriteContext{OwnerID: "owner-dl"})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if calls.Load() >= 6 {
			q.mu.Lock()
			pendingCount := len(q.pending)
			q.mu.Unlock()
			if pendingCount == 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	var dlCount, dlMsgCount int
	if err := store.sqliteDB().QueryRow(`SELECT COUNT(*) FROM online_extraction_dead_letters`).Scan(&dlCount); err != nil {
		t.Fatalf("query dead letters: %v", err)
	}
	if err := store.sqliteDB().QueryRow(`SELECT COUNT(*) FROM online_extraction_dead_letter_messages`).Scan(&dlMsgCount); err != nil {
		t.Fatalf("query dead letter messages: %v", err)
	}
	if dlCount != 1 || dlMsgCount != 2 {
		t.Fatalf("expected 1 dead-letter batch with 2 messages, got batches=%d msgs=%d", dlCount, dlMsgCount)
	}
	entries := store.List(CategoryUserFact, "")
	foundSurvived := false
	for _, e := range entries {
		if strings.Contains(e.Content, "Fresh turn survived") {
			foundSurvived = true
			break
		}
	}
	if !foundSurvived {
		t.Fatalf("expected concurrently appended turn to succeed after dead-lettering poison batch, entries=%+v", entries)
	}
}

func TestM2_Pipeline_TriggerSoonAntiStarvationMaxWait(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "memory.db"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(store.Stop)

	p := NewPipeline(store, nil, nil, nil, nil)
	t.Cleanup(p.Stop)

	// Continuously re-trigger with 60ms delay every 20ms for 300ms.
	// maxWait = min(max(2*60ms, 10ms), 20m) = 120ms, so it must fire well before 300ms.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 15; i++ {
			p.TriggerSoon(60 * time.Millisecond)
			time.Sleep(20 * time.Millisecond)
		}
	}()
	<-done

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		runAt := p.lastRun
		p.mu.Unlock()
		if !runAt.IsZero() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Pipeline.TriggerSoon starved under continuous triggers (lastRun is still zero)")
}

func TestM3_MemoriesFTS_DuplicateIDRowsRepairedOnReopen(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "memory.db")

	b, err := NewSQLiteBackend(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteBackend: %v", err)
	}
	if err := b.SaveEntry(&Entry{
		ID:        "cjk-1",
		Content:   "张三在深圳使用 MacLaw 进行嵌入式开发",
		Category:  CategoryUserFact,
		Tags:      []string{"maclaw", "嵌入式"},
		Status:    StatusActive,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}

	// Corrupt memories_fts with duplicate rows for the same ID and reset integrity marker.
	if _, err := b.DB().Exec(`INSERT INTO memories_fts(id, text) VALUES ('cjk-1', 'duplicate row 1'), ('cjk-1', 'duplicate row 2')`); err != nil {
		t.Fatalf("inject duplicates: %v", err)
	}
	if _, err := b.DB().Exec(`DELETE FROM memory_meta WHERE key = 'fts_integrity_v2'`); err != nil {
		t.Fatalf("reset meta: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen: ensureMemoriesFTSIntegrity must repair duplicates.
	b2, err := NewSQLiteBackend(dbPath)
	if err != nil {
		t.Fatalf("reopen NewSQLiteBackend: %v", err)
	}
	t.Cleanup(func() { _ = b2.Close() })

	var ftsCount, distinctCount, mapCount, activeCount int
	_ = b2.DB().QueryRow(`SELECT COUNT(*) FROM memories_fts`).Scan(&ftsCount)
	_ = b2.DB().QueryRow(`SELECT COUNT(DISTINCT id) FROM memories_fts`).Scan(&distinctCount)
	_ = b2.DB().QueryRow(`SELECT COUNT(*) FROM memories_fts_rowid`).Scan(&mapCount)
	_ = b2.DB().QueryRow(`SELECT COUNT(*) FROM memories WHERE deleted_at IS NULL AND dormant = 0 AND superseded = 0`).Scan(&activeCount)
	if ftsCount != 1 || distinctCount != 1 || mapCount != 1 || activeCount != 1 {
		t.Fatalf("expected aligned counts=1, got fts=%d distinct=%d map=%d active=%d", ftsCount, distinctCount, mapCount, activeCount)
	}

	ids, err := b2.SearchTextIDs("嵌入式开发", 10)
	if err != nil {
		t.Fatalf("SearchTextIDs: %v", err)
	}
	if len(ids) != 1 || ids[0] != "cjk-1" {
		t.Fatalf("expected CJK FTS recall [cjk-1], got %v", ids)
	}
}

func TestM4a_ZeroJSONFilesCreatedInMemoryDir(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStoreWithModeAndLegacyJSON(dir, StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithModeAndLegacyJSON: %v", err)
	}

	if err := store.Save(Entry{
		ID:       "e-1",
		Content:  "Project note for zero JSON test",
		Category: CategoryProjectKnowledge,
		Tags:     []string{"project:d:/demo"},
		Status:   StatusActive,
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if store.ProjectIndex() != nil {
		store.ProjectIndex().SetPinned("d:/demo", true)
	}
	if err := store.ArchiveActiveEntries(store.List(CategoryProjectKnowledge, "")); err != nil {
		t.Fatalf("ArchiveActiveEntries: %v", err)
	}

	// Verify archive_entries has no entry_json column.
	cols, err := tableColumns(store.archive.db, "archive_entries")
	if err != nil {
		t.Fatalf("tableColumns: %v", err)
	}
	if cols["entry_json"] {
		t.Fatalf("fresh archive_entries must not contain entry_json column")
	}
	if cols["extra"] || cols["tags"] || cols["entities"] {
		t.Fatalf("fresh archive_entries must not contain legacy JSON columns extra/tags/entities")
	}

	store.Stop()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, de := range entries {
		name := strings.ToLower(de.Name())
		if strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".jsonl") {
			t.Fatalf("unexpected live JSON/JSONL file created in memory dir: %s", de.Name())
		}
	}
}

func TestM4b_RelationalV2_LegacyMigrationAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "memory.db")

	// 1. Create a legacy v1 SQLite database with tags, entities, extra JSON columns.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE memories (
			id TEXT PRIMARY KEY,
			content TEXT NOT NULL DEFAULT '',
			compact_form TEXT NOT NULL DEFAULT '',
			content_hash TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT '',
			owner_id TEXT NOT NULL DEFAULT '',
			tags TEXT NOT NULL DEFAULT '[]',
			entities TEXT NOT NULL DEFAULT '[]',
			embedding BLOB DEFAULT NULL,
			strength REAL NOT NULL DEFAULT 1.0,
			access_count INTEGER NOT NULL DEFAULT 1,
			scope TEXT NOT NULL DEFAULT '',
			source_type TEXT NOT NULL DEFAULT '',
			source_url TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			stale INTEGER NOT NULL DEFAULT 0,
			dormant INTEGER NOT NULL DEFAULT 0,
			superseded INTEGER NOT NULL DEFAULT 0,
			pinned INTEGER NOT NULL DEFAULT 0,
			level INTEGER NOT NULL DEFAULT 0,
			version INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			deleted_at TEXT DEFAULT NULL,
			extra TEXT NOT NULL DEFAULT '{}'
		);
		CREATE TABLE memory_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO memory_meta(key, value) VALUES ('max_version', '1');
	`)
	if err != nil {
		t.Fatalf("create legacy table: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	validAt := now.Add(-2 * time.Hour)
	invalidAt := now.Add(24 * time.Hour)
	bSince := now.Add(-48 * time.Hour)
	bUntil := now.Add(48 * time.Hour)
	want := Entry{
		ID:           "legacy-1",
		Content:      "Full relational_v2 migration test entry",
		CompactForm:  "rel_v2 test",
		Category:     CategoryProjectKnowledge,
		OwnerID:      "owner-v2",
		Tags:         []string{"tag-a", "tag-b"},
		Entities:     []string{"MacLaw", "SQLite"},
		Strength:     0.85,
		AccessCount:  4,
		Scope:        ScopeGlobal,
		SourceType:   "online_extract",
		SourceURL:    "file:///d:/workprj/aicoder",
		Title:        "Migration Title",
		Pinned:       true,
		Level:        LevelSession,
		Version:      1,
		CreatedAt:    now,
		UpdatedAt:    now,
		Status:       StatusActive,
		RelatedIDs:   []string{"rel-1", "rel-2"},
		RelatedEdges: []RelatedEdge{{ID: "rel-1", Strength: 0.9, LinkType: LinkRelated, UpdatedAt: now}},
		Versions:     []VersionSnapshot{{Content: "old version", Timestamp: validAt}},
		Interval:     &TimeInterval{Start: validAt, End: invalidAt},
		ParentID:     "parent-1",
		ChildIDs:     []string{"child-1", "child-2"},
		ValidAt:      &validAt,
		InvalidAt:    &invalidAt,
		Stability: &StabilityMeta{
			Level:           StabilityStable,
			ConfirmCount:    3,
			ContradictCount: 1,
			LastVerifiedAt:  now,
		},
		EvidenceIDs: []string{"ev-1", "ev-2"},
		DerivedKind: "consolidation",
		Boundary: &MemoryBoundary{
			ProjectPath: "D:/workprj/aicoder",
			OwnerID:     "owner-v2",
			TaskType:    "coding",
			Workflow:    "review",
			Toolchain:   "go",
			SourceScope: "repo",
			Since:       &bSince,
			Until:       &bUntil,
		},
	}

	tagsJSON, _ := json.Marshal(want.Tags)
	entJSON, _ := json.Marshal(want.Entities)
	extraJSON := marshalExtra(&want)
	_, err = rawDB.Exec(`INSERT INTO memories
		(id, content, compact_form, content_hash, category, owner_id, tags, entities,
		 strength, access_count, scope, source_type, source_url, title,
		 stale, dormant, superseded, pinned, level, version, created_at, updated_at, extra)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		want.ID, want.Content, want.CompactForm, want.ContentHash, string(want.Category), want.OwnerID,
		string(tagsJSON), string(entJSON),
		want.Strength, want.AccessCount, string(want.Scope), want.SourceType, want.SourceURL, want.Title,
		0, 0, 0, 1, int(want.Level), want.Version,
		want.CreatedAt.Format(time.RFC3339Nano), want.UpdatedAt.Format(time.RFC3339Nano),
		string(extraJSON),
	)
	if err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}
	_ = rawDB.Close()

	// 2. Open with NewSQLiteBackend -> triggers relational_v2 migration.
	b, err := NewSQLiteBackend(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteBackend migration: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	var schemaVer string
	if err := b.DB().QueryRow(`SELECT value FROM memory_meta WHERE key = 'schema_version'`).Scan(&schemaVer); err != nil {
		t.Fatalf("query schema_version: %v", err)
	}
	if schemaVer != "relational_v2" {
		t.Fatalf("expected schema_version=relational_v2, got %q", schemaVer)
	}
	cols, err := tableColumns(b.DB(), "memories")
	if err != nil {
		t.Fatalf("tableColumns: %v", err)
	}
	if cols["extra"] || cols["tags"] || cols["entities"] {
		t.Fatalf("legacy columns extra/tags/entities must be dropped after relational_v2 migration")
	}

	loaded, err := b.LoadAll()
	if err != nil || len(loaded) != 1 {
		t.Fatalf("LoadAll: len=%d err=%v", len(loaded), err)
	}
	got := loaded[0]
	if !reflect.DeepEqual(got.Tags, want.Tags) || !reflect.DeepEqual(got.Entities, want.Entities) {
		t.Fatalf("tags/entities mismatch: got=(%v,%v) want=(%v,%v)", got.Tags, got.Entities, want.Tags, want.Entities)
	}
	if !reflect.DeepEqual(got.RelatedIDs, want.RelatedIDs) || len(got.RelatedEdges) != 1 || got.RelatedEdges[0].ID != "rel-1" {
		t.Fatalf("relations mismatch: got=(%v,%+v)", got.RelatedIDs, got.RelatedEdges)
	}
	if !reflect.DeepEqual(got.ChildIDs, want.ChildIDs) || !reflect.DeepEqual(got.EvidenceIDs, want.EvidenceIDs) {
		t.Fatalf("children/evidence mismatch: got=(%v,%v)", got.ChildIDs, got.EvidenceIDs)
	}
	if len(got.Versions) != 1 || got.Versions[0].Content != "old version" {
		t.Fatalf("versions mismatch: got=%+v", got.Versions)
	}
	if got.ParentID != want.ParentID || got.DerivedKind != want.DerivedKind {
		t.Fatalf("parent/derived mismatch: got=(%q,%q)", got.ParentID, got.DerivedKind)
	}
	if got.Stability == nil || got.Stability.Level != StabilityStable || got.Stability.ConfirmCount != 3 || got.Stability.ContradictCount != 1 {
		t.Fatalf("stability mismatch: got=%+v", got.Stability)
	}
	if got.Boundary == nil || got.Boundary.ProjectPath != "D:/workprj/aicoder" || got.Boundary.Toolchain != "go" || got.Boundary.Since == nil || got.Boundary.Until == nil {
		t.Fatalf("boundary mismatch: got=%+v", got.Boundary)
	}
	if got.Interval == nil || got.ValidAt == nil || got.InvalidAt == nil {
		t.Fatalf("interval/validAt/invalidAt mismatch: got=(%+v,%v,%v)", got.Interval, got.ValidAt, got.InvalidAt)
	}

	// Verify Since(0) also hydrates all relations cleanly.
	sinceEntries, _, err := b.Since(0)
	if err != nil || len(sinceEntries) != 1 || !reflect.DeepEqual(sinceEntries[0].Tags, want.Tags) {
		t.Fatalf("Since(0) hydration mismatch: len=%d err=%v", len(sinceEntries), err)
	}
}

func TestM7_SQLiteCheckpointAndMaintainSpace(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStoreWithModeAndLegacyJSON(dir, StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithModeAndLegacyJSON: %v", err)
	}
	t.Cleanup(store.Stop)

	if err := store.Save(Entry{
		ID:       "m7-1",
		Content:  "WAL checkpoint and maintain space test",
		Category: CategoryUserFact,
		Status:   StatusActive,
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if mb, ok := store.backend.(sqliteMaintenanceBackend); ok {
		if err := mb.Checkpoint(true); err != nil {
			t.Fatalf("backend.Checkpoint: %v", err)
		}
		if err := mb.MaintainSpace(context.Background()); err != nil {
			t.Fatalf("backend.MaintainSpace: %v", err)
		}
	} else {
		t.Fatalf("expected sqliteBackend to implement sqliteMaintenanceBackend")
	}

	if store.archive != nil {
		if err := store.archive.Checkpoint(true); err != nil {
			t.Fatalf("archive.Checkpoint: %v", err)
		}
		if err := store.archive.MaintainSpace(context.Background()); err != nil {
			t.Fatalf("archive.MaintainSpace: %v", err)
		}
	}
}

func TestM1_OnlineExtractor_Phase2MidBatchCancelLogsProgress(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStoreWithModeAndLegacyJSON(dir, StoreModeSQLite)
	if err != nil {
		t.Fatalf("NewStoreWithModeAndLegacyJSON: %v", err)
	}
	t.Cleanup(store.Stop)

	if err := store.Save(Entry{
		ID:       "seed-mid-1",
		Content:  "User builds desktop tools with Go",
		Category: CategoryUserFact,
		OwnerID:  "owner-mid",
		Status:   StatusActive,
	}); err != nil {
		t.Fatalf("store.Save: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	llm := &stubExtractLLM{
		handler: func(callCtx context.Context, call int, prompt string) (string, error) {
			if call == 1 {
				return `[{"content":"User builds desktop tools with Go and SQLite","category":"user_fact"},{"content":"User runs MacLaw on Windows 11","category":"user_fact"}]`, nil
			}
			if call == 2 {
				// First fact succeeds, then cancel before the second fact.
				cancel()
				return `{"op":"ADD"}`, nil
			}
			return "", context.Canceled
		},
	}

	var buf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(oldOut) })

	oe := NewOnlineExtractor(store, llm)
	oe.SetCooldown(0)
	res := oe.ExtractAndIntegrate(ctx, []ConversationMessage{
		{Role: "user", Content: "I build desktop tools with Go and SQLite on Windows 11"},
		{Role: "assistant", Content: "Noted your Go, SQLite, and Windows 11 setup."},
	}, "", time.Now(), "owner-mid", WriteContext{OwnerID: "owner-mid"})

	if !res.Aborted || res.AbortReason != "preempted" {
		t.Fatalf("expected Aborted=true reason=preempted, got %+v", res)
	}
	if res.ProcessedFacts != 1 || res.ExtractedFacts != 2 {
		t.Fatalf("expected ProcessedFacts=1 ExtractedFacts=2, got %+v", res)
	}
	logText := buf.String()
	if !strings.Contains(logText, "phase=phase2") || !strings.Contains(logText, "processed=1/2") || !strings.Contains(logText, "reason=preempted") {
		t.Fatalf("expected structured phase2 abort log, got: %s", logText)
	}
}

type stubCPUFallbackEmbedder struct {
	fallback bool
}

func (s *stubCPUFallbackEmbedder) Embed(text string) ([]float32, error) {
	return []float32{0.1, 0.2, 0.3, 0.4}, nil
}
func (s *stubCPUFallbackEmbedder) EmbedBatch(texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{0.1, 0.2, 0.3, 0.4}
	}
	return out, nil
}
func (s *stubCPUFallbackEmbedder) Dim() int            { return 4 }
func (s *stubCPUFallbackEmbedder) Close()              {}
func (s *stubCPUFallbackEmbedder) IsCPUFallback() bool { return s.fallback }

func TestM5_CPUFallbackDetectorHelper(t *testing.T) {
	if isEmbedderCPUFallback(nil) {
		t.Fatalf("nil embedder must not report CPU fallback")
	}
	if isEmbedderCPUFallback(&stubCPUFallbackEmbedder{fallback: false}) {
		t.Fatalf("active GPU embedder must not report CPU fallback")
	}
	if !isEmbedderCPUFallback(&stubCPUFallbackEmbedder{fallback: true}) {
		t.Fatalf("fallback embedder must report CPU fallback")
	}
}
