package guiapp

// The knowledge cloud sync reconcile is tested against a stateful stub that
// behaves like the small part of MaClawSrv the pusher relies on: an import
// job that turns package items into cloud rows, a sanitized source list, and
// deletes. Everything bookkeeping-side (mapping authority, machine filter,
// delete-then-push on edits, batching) runs against the real SQLite store.

import (
	"context"
	"encoding/json"
	"fmt"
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
	mu       sync.Mutex
	rows     []knowledgeCloudSourceRow
	imports  [][]knowledgeCloudSourceRow
	idemKeys []string
	deleted  []string
	nextID   int
	jobSeq   int
	// importJobs holds what the server reports about one import job: its
	// status and the cloud ids the package entries landed on.
	importJobs map[string]knowledgeCloudJobStatus
	// truncated makes the fake report that the list it shows is only part
	// of the library, the way a library past the server's page cap does.
	truncated bool
	// importSkips makes the fake report that the last entries of the batch
	// did not land, the way a skipped or cancelled import does.
	importSkips int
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
	status := knowledgeCloudJobStatus{Status: "succeeded"}
	status.Result.Total = len(pkg.Sources)
	landed := pkg.Sources
	if f.importSkips > 0 && len(landed) > 0 {
		drop := f.importSkips
		if drop > len(landed) {
			drop = len(landed)
		}
		for _, item := range landed[len(landed)-drop:] {
			status.Result.SkippedSourceIDs = append(status.Result.SkippedSourceIDs, item.ID)
		}
		landed = landed[:len(landed)-drop]
		status.Result.Skipped = drop
	}
	for _, item := range landed {
		f.nextID++
		cloudID := fmt.Sprintf("srv_%d", f.nextID)
		f.rows = append(f.rows, knowledgeCloudSourceRow{
			ID:     cloudID,
			Kind:   item.Kind,
			Title:  item.Title,
			URI:    item.URI,
			Status: "active",
			// MaClawSrv rewrites the row on the way in, so the hash the
			// server reports is not the hash this computer knows.
			ContentHash: "srv-" + item.ContentHash,
			MachineID:   item.MachineID,
		})
		status.Result.ImportedSourceIDs = append(status.Result.ImportedSourceIDs, cloudID)
	}
	status.Result.Imported = len(landed)
	f.jobSeq++
	job := fmt.Sprintf("job_%d", f.jobSeq)
	if f.importJobs == nil {
		f.importJobs = map[string]knowledgeCloudJobStatus{}
	}
	f.importJobs[job] = status
	return job
}

func (f *fakeKnowledgeCloud) ListSources(ctx context.Context) (knowledgeCloudSourceList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return knowledgeCloudSourceList{
		Rows:      append([]knowledgeCloudSourceRow{}, f.rows...),
		Truncated: f.truncated,
	}, nil
}

func (f *fakeKnowledgeCloud) ImportPackage(ctx context.Context, idempotencyKey string, pkg []byte) (string, error) {
	return f.serveImport(idempotencyKey, pkg), nil
}

func (f *fakeKnowledgeCloud) JobStatus(ctx context.Context, jobID string) (knowledgeCloudJobStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if status, ok := f.importJobs[jobID]; ok {
		return status, nil
	}
	return knowledgeCloudJobStatus{Status: "failed"}, nil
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

// saveSyncTitle saves a note with a title of its own, so two notes can
// share a title while their content differs.
func saveSyncTitle(t *testing.T, store *knowledge.SQLiteStore, machine, title, text string) knowledge.Source {
	t.Helper()
	source, err := store.SaveText(context.Background(), knowledge.TextSaveRequest{
		Text: text, Title: title, MachineID: machine, MachineKnown: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func runSyncCycle(store *knowledge.SQLiteStore, machineID string, state *knowledgeCloudSyncState, api knowledgeCloudSyncAPI, budget knowledgeCloudSyncBudget) (knowledgeCloudSyncResult, error) {
	return runKnowledgeCloudSyncCycle(context.Background(), &knowledgeCloudSyncCycle{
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
	if len(state.Holds) != 0 {
		t.Fatalf("a server-side disappearance is not a withdrawal: %#v", state.Holds)
	}
	if len(state.LastCloud) != 0 {
		t.Fatalf("re-push should retire the tombstone: %#v", state.LastCloud)
	}
}

func TestKnowledgeCloudNoteWithdrawalRemembersTheLocalCopy(t *testing.T) {
	state := knowledgeCloudSyncState{Mappings: map[string]knowledgeCloudMapping{
		"local-1": {CloudID: "srv_9", ContentHash: "h1"},
	}}
	if !knowledgeCloudNoteWithdrawal(&state, "srv_9", nil) {
		t.Fatal("expected the pushed row to be noted")
	}
	if state.Holds["local-1"].ContentHash != "h1" {
		t.Fatalf("hold = %#v", state.Holds)
	}
	if knowledgeCloudNoteWithdrawal(&state, "not-ours", nil) {
		t.Fatal("an import this computer did not push has nothing to hold")
	}
	// Same bytes on a different local id are not this mapping.
	state = knowledgeCloudSyncState{LastCloud: map[string]knowledgeCloudTombstone{
		"srv_9": {LocalID: "local-1", ContentHash: "h1"},
	}}
	if knowledgeCloudNoteWithdrawal(&state, "srv_9", []knowledge.Source{{ID: "local-2", ContentHash: "h1"}}) {
		t.Fatal("a different note with the same bytes is not this mapping")
	}
	if len(state.Holds) != 0 {
		t.Fatalf("hash scan held a note: %#v", state.Holds)
	}
	if knowledgeCloudNoteWithdrawal(&state, "srv_9", nil) {
		t.Fatal("a tombstone without the local note must not become a hold")
	}
	changed := knowledge.Source{ID: "local-1", ContentHash: "h2"}
	if knowledgeCloudNoteWithdrawal(&state, "srv_9", []knowledge.Source{changed}) {
		t.Fatal("a changed copy is a new note")
	}
	if state.LastCloud["srv_9"].ContentHash != "h1" {
		t.Fatal("tombstone dropped before the bytes matched")
	}
	if !knowledgeCloudNoteWithdrawal(&state, "srv_9", []knowledge.Source{{ID: "local-1", ContentHash: "h1"}}) {
		t.Fatal("the same local note with the same hash should be held")
	}
	if _, ok := state.LastCloud["srv_9"]; ok {
		t.Fatal("tombstone should be spent once the hold is recorded")
	}
}

func TestKnowledgeCloudSyncDoesNotRestoreACopyThePersonWithdrew(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	source := saveSyncText(t, store, "m_self", "从共享库里删掉的笔记")
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	if _, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget()); err != nil {
		t.Fatal(err)
	}
	cloudID := state.Mappings[source.ID].CloudID
	if !knowledgeCloudNoteWithdrawal(&state, cloudID, nil) {
		t.Fatal("withdrawal did not find the mapping")
	}
	api.mu.Lock()
	api.rows = nil
	api.mu.Unlock()
	result, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil {
		t.Fatal(err)
	}
	if result.Pruned != 1 || result.Pushed != 0 {
		t.Fatalf("withdrawn reconcile: pruned %d pushed %d (%v)", result.Pruned, result.Pushed, result.Warnings)
	}
	if _, ok := state.Mappings[source.ID]; ok {
		t.Fatal("the vanished mapping should be pruned")
	}
	if state.Holds[source.ID].ContentHash != source.ContentHash {
		t.Fatalf("hold lost: %#v", state.Holds)
	}
	again, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil || again.Pushed != 0 || again.Pruned != 0 {
		t.Fatalf("second cycle restored the copy: %+v (%v)", again, err)
	}
	other := saveSyncText(t, store, "m_self", "另一条笔记")
	pushed, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil || pushed.Pushed != 1 {
		t.Fatalf("new note: pushed %d (%v)", pushed.Pushed, err)
	}
	if _, ok := state.Mappings[other.ID]; !ok {
		t.Fatal("the new note was not mapped")
	}
	if _, ok := state.Mappings[source.ID]; ok {
		t.Fatal("the withdrawn note was mapped again")
	}
}

func TestKnowledgeCloudSyncDoesNotRestoreACopyWhoseMappingWasAlreadyPruned(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	source := saveSyncText(t, store, "m_self", "剪枝之后才删的笔记")
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	if _, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget()); err != nil {
		t.Fatal(err)
	}
	cloudID := state.Mappings[source.ID].CloudID
	api.mu.Lock()
	api.rows = nil
	api.mu.Unlock()
	// Prune without spending a push, the window where the mapping is already
	// gone and the person has not deleted the cloud row yet.
	budget := syncTestBudget()
	budget.MaxBatchesPerCycle = 0
	pruned, err := runSyncCycle(store, "m_self", &state, api, budget)
	if err != nil {
		t.Fatal(err)
	}
	if pruned.Pruned != 1 || pruned.Pushed != 0 {
		t.Fatalf("prune without push: pruned %d pushed %d (%v)", pruned.Pruned, pruned.Pushed, pruned.Warnings)
	}
	if _, ok := state.Mappings[source.ID]; ok {
		t.Fatal("the vanished mapping should be pruned")
	}
	if len(state.Holds) != 0 {
		t.Fatalf("prune is not a withdrawal: %#v", state.Holds)
	}
	tomb, ok := state.LastCloud[cloudID]
	if !ok || tomb.LocalID != source.ID || tomb.ContentHash != source.ContentHash {
		t.Fatalf("tombstone = %#v ok=%v", tomb, ok)
	}
	if !knowledgeCloudNoteWithdrawal(&state, cloudID, []knowledge.Source{source}) {
		t.Fatal("delete after prune did not record the hold")
	}
	if state.Holds[source.ID].ContentHash != source.ContentHash {
		t.Fatalf("hold = %#v", state.Holds)
	}
	quiet, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil || quiet.Pushed != 0 {
		t.Fatalf("held note was pushed: %+v (%v)", quiet, err)
	}
	other := saveSyncText(t, store, "m_self", "另一条还能同步的笔记")
	pushed, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil || pushed.Pushed != 1 {
		t.Fatalf("other note: pushed %d (%v)", pushed.Pushed, err)
	}
	if _, ok := state.Mappings[other.ID]; !ok {
		t.Fatal("the other note was not mapped")
	}
	if _, ok := state.Mappings[source.ID]; ok {
		t.Fatal("the withdrawn note was mapped again")
	}
}

func TestDropKnowledgeCloudTombstoneWhenTheLocalNoteIsGone(t *testing.T) {
	state := knowledgeCloudSyncState{
		Holds: map[string]knowledgeCloudHold{"gone": {ContentHash: "h"}},
		LastCloud: map[string]knowledgeCloudTombstone{
			"srv":  {LocalID: "gone", ContentHash: "h"},
			"keep": {LocalID: "stay", ContentHash: "h"},
		},
	}
	dropKnowledgeCloudHoldsForMissingLocals(&state, map[string]knowledge.Source{
		"stay": {ID: "stay"},
	})
	if _, ok := state.Holds["gone"]; ok {
		t.Fatal("hold for a missing note survived")
	}
	if _, ok := state.LastCloud["srv"]; ok {
		t.Fatal("tombstone for a missing note survived")
	}
	if state.LastCloud["keep"].LocalID != "stay" {
		t.Fatal("tombstone for a live note was dropped")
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

// The import job is the authority on where a note landed. A note whose
// content changed lands on a NEW cloud row, and the old row keeps the same
// title — so guessing by title would find two rows with one title and
// refuse to pick. Without the job's answer the mapping never converges and
// the note is pushed again every cycle.
func TestKnowledgeCloudSyncTakesTheMappingFromTheImportJob(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	first := saveSyncTitle(t, store, "m_self", "同一个标题", "第一版")
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	if _, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget()); err != nil {
		t.Fatal(err)
	}
	second := saveSyncTitle(t, store, "m_self", "同一个标题", "第二版")
	if second.ID == first.ID {
		t.Fatal("expected a new local row for new content")
	}
	result, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 1 {
		t.Fatalf("the edited note was not pushed: %+v", result)
	}
	mapping, ok := state.Mappings[second.ID]
	if !ok || mapping.CloudID == "" {
		t.Fatalf("the edited note got no mapping: %#v", state.Mappings)
	}
	api.mu.Lock()
	rows := append([]knowledgeCloudSourceRow{}, api.rows...)
	api.mu.Unlock()
	if len(rows) != 2 || rows[0].Title != rows[1].Title {
		t.Fatalf("the fake should hold two rows with one title: %#v", rows)
	}
	// Both rows carry the title, so only the job could tell them apart.
	if mapping.CloudID != rows[1].ID {
		t.Fatalf("the mapping points at %q, the job named %q", mapping.CloudID, rows[1].ID)
	}
	// And the book is settled: the next cycle has nothing to push.
	quiet, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil || quiet.Pushed != 0 {
		t.Fatalf("the book did not settle: %+v (%v)", quiet, err)
	}
}

// A job that did not land the whole batch cannot be read as the mapping:
// the ids that did land would be read against the wrong notes. The claim in
// the cloud list is the fallback, and it only fires where the title is
// unambiguous.
func TestKnowledgeCloudSyncFallsBackToTheClaimWhenTheJobIsIncomplete(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	saveSyncTitle(t, store, "m_self", "甲笔记", "甲")
	saveSyncTitle(t, store, "m_self", "乙笔记", "乙")
	api := &fakeKnowledgeCloud{importSkips: 1}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	result, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 2 {
		t.Fatalf("push: %+v", result)
	}
	api.mu.Lock()
	job := api.importJobs["job_1"]
	api.mu.Unlock()
	skipped := job.Result.SkippedSourceIDs
	if len(skipped) != 1 {
		t.Fatalf("the fake did not report the entry that did not land: %#v", job.Result)
	}
	if _, ok := state.Mappings[skipped[0]]; ok {
		t.Fatalf("a note that did not land got a mapping: %#v", state.Mappings)
	}
	// The note that did land is still claimed by its unique title.
	if len(state.Mappings) != 1 {
		t.Fatalf("mappings: %#v", state.Mappings)
	}
	for localID, mapping := range state.Mappings {
		if localID == skipped[0] {
			t.Fatal("the note that did not land was mapped")
		}
		if mapping.CloudID == "" {
			t.Fatalf("a mapping without a cloud id: %#v", state.Mappings)
		}
	}
}

// A cloud list the server says is incomplete cannot prove that a row is
// gone. Pruning on that evidence would drop the mapping of a note that is
// still in the cloud, and the note would be pushed all over again.
func TestKnowledgeCloudSyncDoesNotPruneOnATruncatedCloudList(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	source := saveSyncTitle(t, store, "m_self", "云端还在的笔记", "内容")
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	if _, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget()); err != nil {
		t.Fatal(err)
	}
	// The row is past the page the server showed.
	api.mu.Lock()
	api.rows = nil
	api.truncated = true
	api.mu.Unlock()
	result, err := runSyncCycle(store, "m_self", &state, api, syncTestBudget())
	if err != nil {
		t.Fatal(err)
	}
	if result.Pruned != 0 {
		t.Fatalf("pruned %d rows on an incomplete list", result.Pruned)
	}
	if _, ok := state.Mappings[source.ID]; !ok {
		t.Fatal("the mapping of a live note was dropped")
	}
	if result.Pushed != 0 {
		t.Fatalf("a live note was pushed again: %+v", result)
	}
}

// The local library is read page by page: a library that outgrows one page
// must still be pushed in full, and every note must still be mapped.
func TestKnowledgeCloudSyncReadsTheLocalLibraryPageByPage(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	for _, text := range []string{"甲", "乙", "丙"} {
		saveSyncTitle(t, store, "m_self", text, text)
	}
	api := &fakeKnowledgeCloud{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	budget := syncTestBudget()
	budget.LocalPageSize = 1
	result, err := runSyncCycle(store, "m_self", &state, api, budget)
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 3 || len(state.Mappings) != 3 {
		t.Fatalf("paged push: %d pushed, %d mappings (%v)", result.Pushed, len(state.Mappings), result.Warnings)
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

// A withdrawal dies with its note.
//
// The cycle drops the withdrawal of a note that is gone, but the write-back
// merges the withdrawals saved while the cycle was on the network, and the
// file still had the dropped one. The merge must not bring it back: a hold
// for a note that no longer exists keeps the book growing, cycle after
// cycle, and nothing is left to keep out of the cloud.
func TestKnowledgeCloudHoldDiesWithItsNote(t *testing.T) {
	state := &knowledgeCloudSyncState{Holds: map[string]knowledgeCloudHold{"s1": {ContentHash: "h1"}}}
	fresh := &knowledgeCloudSyncState{Holds: map[string]knowledgeCloudHold{"s1": {ContentHash: "h1"}}}
	knowledgeCloudWriteBack(state, fresh, map[string]knowledge.Source{})
	if len(state.Holds) != 0 {
		t.Fatalf("the merge brought a withdrawn note back: %#v", state.Holds)
	}
}

// The withdrawal of a note that is still there stays: it is what keeps that
// copy out of the shared library.
func TestKnowledgeCloudHoldOfALiveNoteSurvivesTheWriteBack(t *testing.T) {
	state := &knowledgeCloudSyncState{}
	fresh := &knowledgeCloudSyncState{Holds: map[string]knowledgeCloudHold{"s1": {ContentHash: "h1"}}}
	knowledgeCloudWriteBack(state, fresh, map[string]knowledge.Source{"s1": {ID: "s1", ContentHash: "h1"}})
	if len(state.Holds) != 1 {
		t.Fatalf("the withdrawal of a live note was lost: %#v", state.Holds)
	}
}

// The notes are unknown, not gone. A cycle that could not read the library
// must not drop the withdrawals: that would put withdrawn copies back into
// the cloud.
func TestKnowledgeCloudHoldSurvivesAnUnknownLocalList(t *testing.T) {
	state := &knowledgeCloudSyncState{Holds: map[string]knowledgeCloudHold{"s1": {ContentHash: "h1"}}}
	knowledgeCloudWriteBack(state, nil, nil)
	if len(state.Holds) != 1 {
		t.Fatalf("an unknown local list dropped the withdrawals: %#v", state.Holds)
	}
}

type recordingKnowledgeCloudAPI struct {
	fakeKnowledgeCloud
	rawBodies [][]byte
}

func (r *recordingKnowledgeCloudAPI) ImportPackage(ctx context.Context, idempotencyKey string, pkg []byte) (string, error) {
	r.mu.Lock()
	r.rawBodies = append(r.rawBodies, append([]byte(nil), pkg...))
	r.mu.Unlock()
	return r.serveImport(idempotencyKey, pkg), nil
}

// Retrying the same batch must send the exact same package_id, created_at,
// serialized JSON bytes, and Idempotency-Key so MaClawSrv replays the job
// instead of returning 409 "job idempotency key conflicts with a different request".
func TestKnowledgeCloudSyncPushOneBatchIsDeterministicAcrossRetries(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	source := saveSyncTitle(t, store, "m_self", "Retry Note", "same body every retry")
	api := &recordingKnowledgeCloudAPI{}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	cycle := &knowledgeCloudSyncCycle{
		API:       api,
		Store:     store,
		MachineID: "m_self",
		State:     &state,
		Budget:    syncTestBudget(),
	}
	if _, err := cycle.pushOneBatch(context.Background(), []knowledge.Source{source}); err != nil {
		t.Fatalf("first pushOneBatch: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := cycle.pushOneBatch(context.Background(), []knowledge.Source{source}); err != nil {
		t.Fatalf("second pushOneBatch: %v", err)
	}
	if len(api.idemKeys) != 2 || len(api.rawBodies) != 2 {
		t.Fatalf("expected 2 imports, got keys=%d bodies=%d", len(api.idemKeys), len(api.rawBodies))
	}
	if api.idemKeys[0] != api.idemKeys[1] {
		t.Fatalf("idempotency keys differed across retries: %q vs %q", api.idemKeys[0], api.idemKeys[1])
	}
	if !strings.HasPrefix(api.idemKeys[0], "kcx2_") {
		t.Fatalf("expected kcx2_ key prefix to bypass poisoned legacy kcx_ jobs, got %q", api.idemKeys[0])
	}
	if string(api.rawBodies[0]) != string(api.rawBodies[1]) {
		t.Fatalf("serialized package differed across retries:\nfirst:  %s\nsecond: %s", api.rawBodies[0], api.rawBodies[1])
	}
	var pkg struct {
		Manifest struct {
			PackageID string `json:"package_id"`
			CreatedAt string `json:"created_at"`
		} `json:"manifest"`
	}
	if err := json.Unmarshal(api.rawBodies[0], &pkg); err != nil {
		t.Fatalf("unmarshal package: %v", err)
	}
	wantPkgID := knowledgeCloudIdempotencyKey("m_self", []knowledge.Source{source})
	if pkg.Manifest.PackageID != wantPkgID {
		t.Fatalf("manifest.package_id = %q, want %q", pkg.Manifest.PackageID, wantPkgID)
	}
}

type failNthImportKnowledgeCloudAPI struct {
	fakeKnowledgeCloud
	failAt int
	calls  int
}

func (f *failNthImportKnowledgeCloudAPI) ImportPackage(ctx context.Context, idempotencyKey string, pkg []byte) (string, error) {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.mu.Unlock()
	if call == f.failAt {
		return "", fmt.Errorf("simulated failure on batch %d", call)
	}
	return f.serveImport(idempotencyKey, pkg), nil
}

// When batch 1 succeeds and batch 2 fails, batch 1's cloud IDs must still be
// recorded in the mapping book instead of being dropped on early return.
func TestKnowledgeCloudSyncRecordsMappingsWhenLaterBatchFails(t *testing.T) {
	store := newKnowledgeCloudSyncTestStore(t)
	s1 := saveSyncTitle(t, store, "m_self", "Note One", "body one")
	s2 := saveSyncTitle(t, store, "m_self", "Note Two", "body two")
	api := &failNthImportKnowledgeCloudAPI{failAt: 2}
	state := knowledgeCloudSyncState{MachineID: "m_self", Mappings: map[string]knowledgeCloudMapping{}}
	budget := syncTestBudget()
	budget.MaxSourcesPerBatch = 1
	budget.MaxBatchesPerCycle = 2
	result, err := runSyncCycle(store, "m_self", &state, api, budget)
	if err != nil {
		t.Fatalf("runSyncCycle: %v", err)
	}
	if result.Pushed != 1 {
		t.Fatalf("pushed = %d, want 1", result.Pushed)
	}
	if len(state.Mappings) != 1 {
		t.Fatalf("mappings = %#v, want 1 recorded mapping for the succeeded batch", state.Mappings)
	}
	if _, ok := state.Mappings[s1.ID]; !ok {
		if _, ok2 := state.Mappings[s2.ID]; !ok2 {
			t.Fatalf("expected either %s or %s to be mapped, got %#v", s1.ID, s2.ID, state.Mappings)
		}
	}
	if state.PendingPush != 1 {
		t.Fatalf("pending_push = %d, want 1", state.PendingPush)
	}
	if len(result.Warnings) == 0 || !strings.Contains(result.Warnings[0], "第 2 批推送失败") {
		t.Fatalf("expected batch 2 failure warning, got %v", result.Warnings)
	}
}
