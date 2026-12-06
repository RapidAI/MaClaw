package guiapp

// The knowledge cloud sync reconcile is tested against a stateful stub that
// behaves like the small part of MaClawSrv the pusher relies on: an import
// job that turns package items into cloud rows, a sanitized source list, and
// deletes. Everything bookkeeping-side (mapping authority, machine filter,
// delete-then-push on edits, batching) runs against the real SQLite store.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

type fakeKnowledgeCloud struct {
	mu         sync.Mutex
	rows       []knowledgeCloudSourceRow
	imports    [][]knowledgeCloudSourceRow
	idemKeys   []string
	deleted    []string
	nextID     int
	importJobs map[string]string // job id -> status
}

func (f *fakeKnowledgeCloud) serveImport(idempotencyKey string, body []byte) string {
	var pkg struct {
		Sources []knowledgeCloudSourceRow `json:"sources"`
	}
	_ = json.Unmarshal(body, &pkg)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imports = append(f.imports, pkg.Sources)
	f.idemKeys = append(f.idemKeys, idempotencyKey)
	for _, item := range pkg.Sources {
		f.nextID++
		f.rows = append(f.rows, knowledgeCloudSourceRow{
			ID:          "srv_" + string(rune('a'+f.nextID-1)),
			Kind:        item.Kind,
			Title:       item.Title,
			URI:         item.URI,
			Status:      "active",
			ContentHash: item.ContentHash,
			MachineID:   item.MachineID,
		})
	}
	job := "job_" + string(rune('a'+f.nextID-1))
	if f.importJobs == nil {
		f.importJobs = map[string]string{}
	}
	f.importJobs[job] = "succeeded"
	return job
}

func (f *fakeKnowledgeCloud) ListSources(ctx context.Context) ([]knowledgeCloudSourceRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]knowledgeCloudSourceRow{}, f.rows...), nil
}

func (f *fakeKnowledgeCloud) ImportPackage(ctx context.Context, idempotencyKey string, pkg []byte) (string, error) {
	return f.serveImport(idempotencyKey, pkg), nil
}

func (f *fakeKnowledgeCloud) JobStatus(ctx context.Context, jobID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if status, ok := f.importJobs[jobID]; ok {
		return status, nil
	}
	return "failed", nil
}

func (f *fakeKnowledgeCloud) DeleteSource(ctx context.Context, cloudID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.rows[:0]
	for _, row := range f.rows {
		if row.ID != cloudID {
			kept = append(kept, row)
		}
	}
	f.rows = kept
	f.deleted = append(f.deleted, cloudID)
	return nil
}

func (f *fakeKnowledgeCloud) importedPackages(t *testing.T) [][]knowledgeCloudSourceRow {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.imports
}

func newKnowledgeCloudSyncTestStore(t *testing.T) *knowledge.SQLiteStore {
	t.Helper()
	store, err := knowledge.NewSQLiteStore(filepath.Join(t.TempDir(), "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func saveSyncText(t *testing.T, store *knowledge.SQLiteStore, machine, text string) knowledge.Source {
	t.Helper()
	source, err := store.SaveText(context.Background(), knowledge.TextSaveRequest{
		Text: text, Title: text, MachineID: machine, MachineKnown: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func runSyncCycle(store *knowledge.SQLiteStore, machineID string, state *knowledgeCloudSyncState, api knowledgeCloudSyncAPI, budget knowledgeCloudSyncBudget) (knowledgeCloudSyncResult, error) {
	return runKnowledgeCloudSyncCycle(context.Background(), knowledgeCloudSyncCycle{
		API:       api,
		Store:     store,
		Cfg:       corelib.AppConfig{},
		MachineID: machineID,
		State:     state,
		Budget:    budget,
	})
}

func syncTestBudget() knowledgeCloudSyncBudget {
	budget := defaultKnowledgeCloudSyncBudget()
	budget.JobPollInterval = time.Millisecond
	budget.JobPollTimeout = 2 * time.Second
	return budget
}

func TestKnowledgeCloudSyncFirstRunPushesOnlyOwnMachineRows(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	saveSyncText(t, store, "m_self", "本机的笔记")
	saveSyncText(t, store, "m_self", "本机的第二条")
	saveSyncText(t, store, "m_other", "别台电脑的笔记")
	// One row with no machine on record: an origin-unknown import.
	if _, err := store.SaveText(context.Background(), knowledge.TextSaveRequest{
		Text: "来源不明", Title: "来源不明", MachineID: "", MachineKnown: true,
	}); err != nil {
		t.Fatal(err)
	}
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	result, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 2 {
		t.Fatalf("pushed = %d, warnings: %v", result.Pushed, result.Warnings)
	}
	packages := api.importedPackages(t)
	if len(packages) != 1 || len(packages[0]) != 2 {
		t.Fatalf("packages: %d batches", len(packages))
	}
	for _, item := range packages[0] {
		if item.MachineID != "m_self" {
			t.Fatalf("package carried a foreign row: %#v", item)
		}
	}
	if len(state.Mappings) != 2 {
		t.Fatalf("mappings: %#v", state.Mappings)
	}
	joined := strings.Join(result.Warnings, "; ")
	if !strings.Contains(joined, "来源不明") {
		t.Fatalf("unknown-origin warning missing: %v", result.Warnings)
	}
}

func TestKnowledgeCloudSyncDeleteFollowsTheBook(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	source := saveSyncText(t, store, "m_self", "会删掉的笔记")
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	if _, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget()); err != nil {
		t.Fatal(err)
	}
	mapping, ok := state.Mappings[source.ID]
	if !ok || mapping.CloudID == "" {
		t.Fatalf("mapping missing: %#v", state.Mappings)
	}
	if err := store.DeleteSource(context.Background(), source.ID); err != nil {
		t.Fatal(err)
	}
	result, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil {
		t.Fatal(err)
	}
	if result.Deleted != 1 || len(state.Mappings) != 0 {
		t.Fatalf("delete reconcile: %d deleted, mappings %#v", result.Deleted, state.Mappings)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.deleted) != 1 || api.deleted[0] != mapping.CloudID {
		t.Fatalf("cloud deletes: %v", api.deleted)
	}
}

func TestKnowledgeCloudSyncEditedTextIsANewRow(t *testing.T) {
	// SaveText dedupes by content hash: editing a note creates a NEW source
	// id and the old row keeps living in the local library. Both are real
	// notes the person still has, so the cloud mirrors both; nothing is
	// deleted until the person deletes the row locally.
	store := newKnowledgeCloudSyncTestStore(t)
	first := saveSyncText(t, store, "m_self", "第一版内容")
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	if _, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget()); err != nil {
		t.Fatal(err)
	}
	if len(state.Mappings) != 1 || state.Mappings[first.ID].CloudID == "" {
		t.Fatalf("first run mapping: %#v", state.Mappings)
	}
	second, err := store.SaveText(context.Background(), knowledge.TextSaveRequest{
		Text: "第二版内容", Title: "第二版内容", MachineID: "m_self", MachineKnown: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID || second.ContentHash == first.ContentHash {
		t.Fatalf("expected a new row for new content: %#v", second)
	}
	result, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 1 || result.Deleted != 0 {
		t.Fatalf("edit reconcile: pushed %d deleted %d (%v)", result.Pushed, result.Deleted, result.Warnings)
	}
	api.mu.Lock()
	deleted := append([]string{}, api.deleted...)
	api.mu.Unlock()
	if len(deleted) != 0 {
		t.Fatalf("the kept local row was deleted from the cloud: %v", deleted)
	}
	if len(state.Mappings) != 2 || state.Mappings[second.ID].ContentHash != second.ContentHash {
		t.Fatalf("mappings after edit: %#v", state.Mappings)
	}
	// Both rows still exist locally; a third cycle does nothing.
	quiet, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil || quiet.Pushed != 0 || quiet.Deleted != 0 {
		t.Fatalf("settled cycle moved: %+v (%v)", quiet, err)
	}
}

func TestKnowledgeCloudSyncPrunesAMappingWhoseCloudRowVanished(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	source := saveSyncText(t, store, "m_self", "云端被删的笔记")
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	if _, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget()); err != nil {
		t.Fatal(err)
	}
	// The cloud row disappears server-side; the next cycle re-pushes it.
	api.mu.Lock()
	api.rows = nil
	api.mu.Unlock()
	result, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil {
		t.Fatal(err)
	}
	if result.Pruned != 1 || result.Pushed != 1 {
		t.Fatalf("prune reconcile: pruned %d pushed %d", result.Pruned, result.Pushed)
	}
	if _, ok := state.Mappings[source.ID]; !ok {
		t.Fatal("re-push did not restore the mapping")
	}
}

func TestKnowledgeCloudSyncBatchesAndPacesItself(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	for _, text := range []string{"甲", "乙", "丙", "丁"} {
		saveSyncText(t, store, "m_self", text)
	}
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	budget := syncTestBudget()
	budget.MaxSourcesPerBatch = 2
	budget.MaxBatchesPerCycle = 1
	result, err := runSyncCycle(store, "m_self", &state, api, budget)
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 2 {
		t.Fatalf("one batch of two should push: %d (%v)", result.Pushed, result.Warnings)
	}
	joined := strings.Join(result.Warnings, "; ")
	if !strings.Contains(joined, "下轮继续") {
		t.Fatalf("pace warning missing: %v", result.Warnings)
	}
	result, err = runSyncCycle(store, "m_self", &state, api, budget)
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 2 || len(state.Mappings) != 4 {
		t.Fatalf("second cycle: pushed %d mappings %d", result.Pushed, len(state.Mappings))
	}
}

func TestKnowledgeCloudSyncURLRefetchDriftDoesNotLoop(t *testing.T) {
	// An URL MaClawSrv re-fetched keeps the address but its content hash
	// drifts by design. The claim must still find the row by the URI shape,
	// so the book records it and the next cycle skips (the skip compares the
	// mapping's hash with the local hash, never the cloud's).
	source := knowledge.Source{
		ID: "s_url", Kind: knowledge.SourceKindURL,
		URI: "https://notes.example/page", ContentHash: "local-hash",
	}
	cloudRows := []knowledgeCloudSourceRow{
		{ID: "srv_a", Kind: "text", ContentHash: "other-row", MachineID: "m_self"},
		{ID: "srv_b", Kind: "url", URI: "https://notes.example/page?token=[redacted]", ContentHash: "drifted", MachineID: "m_self"},
	}
	row, ok := claimKnowledgeCloudRow(cloudRows, source, "m_self", map[string]bool{})
	if !ok || row.ID != "srv_b" {
		t.Fatalf("URL claim: %#v ok=%v", row, ok)
	}
	// A row of another computer is never claimed.
	cloudRows[1].MachineID = "m_other"
	if _, ok := claimKnowledgeCloudRow(cloudRows, source, "m_self", map[string]bool{}); ok {
		t.Fatal("claimed a foreign machine's row")
	}
}

// A note the server rewrote on the way in matches neither rule: a file note
// becomes a conversation row with a new hash and a new address, so the hash
// moved and there is no http shape to compare. The title is what survives the
// trip, so the row is claimed by it — but only when the title is unique. Two
// rows with one title are two notes, and guessing which one is ours would
// let a later deletion remove the wrong row.
func TestKnowledgeCloudSyncClaimsARewrittenRowByItsTitle(t *testing.T) {
	source := knowledge.Source{
		ID: "s_note", Kind: "markdown",
		Title:       "Ub3GoFaUcds-笔记",
		URI:         `C:\Users\ma139\.maclaw\data\file-companion\note.md`,
		ContentHash: "local-hash",
	}
	cloudRows := []knowledgeCloudSourceRow{
		{ID: "srv_a", Kind: "conversation", Title: "另一条笔记", ContentHash: "other", MachineID: "m_self"},
		{ID: "srv_b", Kind: "conversation", Title: "Ub3GoFaUcds-笔记", URI: "knowledge://conversation/abc", ContentHash: "server-hash", MachineID: "m_self"},
	}
	row, ok := claimKnowledgeCloudRow(cloudRows, source, "m_self", map[string]bool{})
	if !ok || row.ID != "srv_b" {
		t.Fatalf("rewritten row claim: %#v ok=%v", row, ok)
	}
	// An ambiguous title is left alone: claiming one of the two would let a
	// deletion remove the wrong note.
	cloudRows = append(cloudRows, knowledgeCloudSourceRow{ID: "srv_c", Kind: "conversation", Title: "Ub3GoFaUcds-笔记", ContentHash: "third", MachineID: "m_self"})
	if _, ok := claimKnowledgeCloudRow(cloudRows, source, "m_self", map[string]bool{}); ok {
		t.Fatal("claimed a row by an ambiguous title")
	}
	// Another computer's row with the same title is never claimed.
	foreign := []knowledgeCloudSourceRow{
		{ID: "srv_d", Kind: "conversation", Title: "Ub3GoFaUcds-笔记", ContentHash: "foreign", MachineID: "m_other"},
	}
	if _, ok := claimKnowledgeCloudRow(foreign, source, "m_self", map[string]bool{}); ok {
		t.Fatal("claimed a foreign machine's row by title")
	}
}

func TestKnowledgeCloudSyncIdempotencyKeyIsStablePerBatchContent(t *testing.T) {
	first := []knowledge.Source{{ID: "s1", ContentHash: "h1"}, {ID: "s2", ContentHash: "h2"}}
	again := []knowledge.Source{{ID: "s1", ContentHash: "h1"}, {ID: "s2", ContentHash: "h2"}}
	if knowledgeCloudIdempotencyKey("m_self", first) != knowledgeCloudIdempotencyKey("m_self", again) {
		t.Fatal("same batch produced different keys")
	}
	if knowledgeCloudIdempotencyKey("m_self", first) == knowledgeCloudIdempotencyKey("m_other", first) {
		t.Fatal("machine id does not take part in the key")
	}
	if knowledgeCloudIdempotencyKey("m_self", first) == knowledgeCloudIdempotencyKey("m_self", first[:1]) {
		t.Fatal("different batch sizes share a key")
	}
}

func TestKnowledgeCloudSyncWithoutAMachineNameRefuses(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{Mappings: map[string]knowledgeCloudMapping{}}
	if _, err := runSyncCycle(store, "", &state, api, syncTestBudget()); err == nil {
		t.Fatal("an unnamed computer must not push")
	}
	if got := len(api.importedPackages(t)); got != 0 {
		t.Fatalf("packages pushed: %d", got)
	}
}

func TestKnowledgeCloudSyncSettingsAndStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "cloud-sync-settings.json")
	statePath := filepath.Join(dir, "cloud-push-state.json")
	if got := loadKnowledgeCloudSyncSettings(settingsPath); !got.Enabled {
		t.Fatal("a missing settings file means enabled")
	}
	if err := saveKnowledgeCloudSyncSettings(settingsPath, knowledgeCloudSyncSettings{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if got := loadKnowledgeCloudSyncSettings(settingsPath); got.Enabled {
		t.Fatal("disabled setting did not persist")
	}
	state := knowledgeCloudSyncState{
		Version:   knowledgeCloudSyncStateVersion,
		MachineID: "m_self",
		Mappings:  map[string]knowledgeCloudMapping{"s1": {CloudID: "srv_x", ContentHash: "h"}},
	}
	if err := saveKnowledgeCloudSyncState(statePath, state); err != nil {
		t.Fatal(err)
	}
	loaded := loadKnowledgeCloudSyncState(statePath)
	if loaded.MachineID != "m_self" || loaded.Mappings["s1"].CloudID != "srv_x" {
		t.Fatalf("state round trip: %#v", loaded)
	}
	_ = os.Remove(settingsPath)
}

func TestKnowledgeCloudURIShapeMatchesThroughTheSanitizer(t *testing.T) {
	local := "https://notes.example/page?token=secret"
	shape := knowledgeCloudURIShape(local)
	if shape != "https://notes.example/page" {
		t.Fatalf("shape = %q", shape)
	}
	if knowledgeCloudURIShape("file:///C:/Users/me/note.md") != "" {
		t.Fatal("file URIs have no matchable host shape")
	}
}
