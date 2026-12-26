package guiapp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExpertStoreRefusesSignedInProfileWrite(t *testing.T) {
	paths := collectAmbientExpertProfilePaths()
	if len(paths) == 0 {
		t.Fatal("no signed-in expert profile path")
	}
	path := paths[0]
	const sentinel = "expert-test-must-not-persist"
	store := newExpertStore(path)
	err := store.Save(ExpertDefinition{
		ID: sentinel, Name: "nope",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	})
	if err == nil || !strings.Contains(err.Error(), "signed-in expert profile") {
		t.Fatalf("signed-in profile write err=%v", err)
	}
	// A full-file comparison is not safe: the desktop app may save this file
	// during the test. Only the sentinel id would mean this call wrote it.
	if after, readErr := os.ReadFile(path); readErr == nil && bytes.Contains(after, []byte(`"`+sentinel+`"`)) {
		removeSentinelExpert(t, path, sentinel)
		t.Fatal("sentinel was written into the signed-in profile")
	}
	temp := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	if err := temp.Save(ExpertDefinition{
		ID: "expert-temp", Name: "temp",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
}

func removeSentinelExpert(t *testing.T, path, id string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
		return
	}
	var file expertStoreFile
	if err := json.Unmarshal(data, &file); err != nil {
		t.Error(err)
		return
	}
	kept := file.Experts[:0]
	found := false
	for _, expert := range file.Experts {
		if expert.ID == id {
			found = true
			continue
		}
		kept = append(kept, expert)
	}
	if !found {
		return
	}
	file.Experts = kept
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Error(err)
		return
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Error(err)
	}
}

func TestExpertHubUpsertResultAppliedCompatibility(t *testing.T) {
	var legacy expertHubUpsertResult
	if err := json.Unmarshal([]byte(`{"id":"expert-legacy"}`), &legacy); err != nil {
		t.Fatalf("decode legacy result: %v", err)
	}
	if !legacy.applied() {
		t.Fatal("Hub responses without applied must remain compatible")
	}
	var rejected expertHubUpsertResult
	if err := json.Unmarshal([]byte(`{"id":"expert-newer","applied":false}`), &rejected); err != nil {
		t.Fatalf("decode rejected result: %v", err)
	}
	if rejected.applied() {
		t.Fatal("explicit applied=false must retain the local retry marker")
	}
}

func testExpert(id, updatedAt string) ExpertDefinition {
	return ExpertDefinition{
		ID:           id,
		Name:         "专家" + id,
		Description:  "desc",
		Icon:         "🧪",
		SystemPrompt: "prompt",
		Tools:        []string{},
		Skills:       []string{},
		CreatedAt:    "2026-01-02T00:00:00Z",
		UpdatedAt:    updatedAt,
	}
}

func TestExpertStoreSaveLoadRoundtrip(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts", "experts.json"))

	a := testExpert("expert-a", "2026-02-01T10:00:00Z")
	b := testExpert("expert-b", "2026-02-02T10:00:00Z")
	if err := store.Save(a); err != nil {
		t.Fatalf("save a: %v", err)
	}
	if err := store.Save(b); err != nil {
		t.Fatalf("save b: %v", err)
	}

	// Update a in place.
	a.Description = "updated"
	if err := store.Save(a); err != nil {
		t.Fatalf("update a: %v", err)
	}

	experts, tombstones, err := store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(experts) != 2 {
		t.Fatalf("expected 2 experts, got %d", len(experts))
	}
	if experts[0].Description != "updated" {
		t.Fatalf("expected updated description, got %q", experts[0].Description)
	}
	if len(tombstones) != 0 {
		t.Fatalf("expected no tombstones, got %v", tombstones)
	}

	// Delete with tombstone, then reload from disk to verify persistence.
	if err := store.Delete("expert-b", true); err != nil {
		t.Fatalf("delete b: %v", err)
	}
	reloaded := newExpertStore(store.path())
	experts, tombstones, err = reloaded.List()
	if err != nil {
		t.Fatalf("reload list: %v", err)
	}
	if len(experts) != 1 || experts[0].ID != "expert-a" {
		t.Fatalf("expected only expert-a after delete, got %+v", experts)
	}
	if _, ok := tombstones["expert-b"]; !ok {
		t.Fatalf("expected tombstone for expert-b, got %v", tombstones)
	}

	// No tmp file left behind by the atomic writer.
	if _, err := os.Stat(store.path() + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("tmp file should not exist after rename: %v", err)
	}
}

func TestExpertStoreSaveClearsTombstone(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	e := testExpert("expert-x", "2026-02-01T10:00:00Z")
	if err := store.Save(e); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.Delete("expert-x", true); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := store.Save(e); err != nil {
		t.Fatalf("re-save: %v", err)
	}
	_, tombstones, err := store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if _, ok := tombstones["expert-x"]; ok {
		t.Fatalf("save should clear tombstone for expert-x")
	}
}

func TestExpertStorePendingHubUploadLifecycle(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	e := testExpert("expert-pending", "2026-02-01T10:00:00Z")
	if err := store.Save(e); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.MarkPendingHubUpload(e.ID); err != nil {
		t.Fatalf("mark pending: %v", err)
	}
	_, _, pending, _, err := store.ListForHubSync()
	if err != nil {
		t.Fatalf("list for hub sync: %v", err)
	}
	if !pending[e.ID] {
		t.Fatalf("expected %q to be pending, got %v", e.ID, pending)
	}
	if err := store.ClearPendingHubUploadIfCurrent(e.ID, e.UpdatedAt); err != nil {
		t.Fatalf("clear pending: %v", err)
	}
	if err := store.MarkPendingHubUpload(e.ID); err != nil {
		t.Fatalf("mark pending again: %v", err)
	}
	if err := store.Delete(e.ID, true); err != nil {
		t.Fatalf("delete: %v", err)
	}
	_, tombstones, pending, _, err := store.ListForHubSync()
	if err != nil {
		t.Fatalf("list after delete: %v", err)
	}
	if _, ok := tombstones[e.ID]; !ok {
		t.Fatalf("expected tombstone for %q, got %v", e.ID, tombstones)
	}
	if pending[e.ID] {
		t.Fatalf("deleted expert %q must not remain pending, got %v", e.ID, pending)
	}
}

func TestExpertStoreStaleHubUploadAcknowledgementKeepsNewerPendingChange(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	older := testExpert("expert-race", "2026-02-01T10:00:00Z")
	newer := testExpert("expert-race", "2026-02-01T10:00:01Z")
	if err := store.Save(older); err != nil {
		t.Fatalf("save older: %v", err)
	}
	if err := store.MarkPendingHubUpload(older.ID); err != nil {
		t.Fatalf("mark pending: %v", err)
	}
	if err := store.Save(newer); err != nil {
		t.Fatalf("save newer: %v", err)
	}
	if err := store.ClearPendingHubUploadIfCurrent(older.ID, older.UpdatedAt); err != nil {
		t.Fatalf("clear stale acknowledgement: %v", err)
	}
	_, _, pending, _, err := store.ListForHubSync()
	if err != nil {
		t.Fatalf("list for hub sync: %v", err)
	}
	if !pending[older.ID] {
		t.Fatal("stale acknowledgement must not clear the newer pending upload")
	}
	if err := store.ClearPendingHubUploadIfCurrent(newer.ID, newer.UpdatedAt); err != nil {
		t.Fatalf("clear current acknowledgement: %v", err)
	}
	_, _, pending, _, err = store.ListForHubSync()
	if err != nil {
		t.Fatalf("list after current acknowledgement: %v", err)
	}
	if pending[newer.ID] {
		t.Fatal("current acknowledgement should clear the pending upload")
	}
}

func TestExpertStorePendingHubOperationsAreCurrentOnly(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	expert := testExpert("expert-current", "2026-02-01T10:00:00Z")
	if err := store.Save(expert); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.MarkPendingHubUpload(expert.ID); err != nil {
		t.Fatalf("mark upload: %v", err)
	}
	if !store.PendingHubUploadIsCurrent(expert.ID, expert.UpdatedAt) {
		t.Fatal("current pending upload should be selected")
	}
	if store.PendingHubUploadIsCurrent(expert.ID, "2026-02-01T10:00:01Z") {
		t.Fatal("stale pending upload must be skipped")
	}

	if err := store.Delete(expert.ID, true); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.MarkPendingHubDelete(expert.ID); err != nil {
		t.Fatalf("mark delete: %v", err)
	}
	_, tombstones, _, _, err := store.ListForHubSync()
	if err != nil {
		t.Fatalf("list tombstone: %v", err)
	}
	if !store.PendingHubDeleteIsCurrent(expert.ID, tombstones[expert.ID]) {
		t.Fatal("current pending delete should be selected")
	}
	if err := store.Save(expert); err != nil {
		t.Fatalf("recreate: %v", err)
	}
	if store.PendingHubDeleteIsCurrent(expert.ID, tombstones[expert.ID]) {
		t.Fatal("recreated expert must cancel a queued delete")
	}
}

func TestExpertStorePendingHubDeleteLifecycle(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	e := testExpert("expert-pending-delete", "2026-02-01T10:00:00Z")
	if err := store.Save(e); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.Delete(e.ID, true); err != nil {
		t.Fatalf("delete: %v", err)
	}
	deletedAt, err := store.MarkPendingHubDelete(e.ID)
	if err != nil {
		t.Fatalf("mark pending delete: %v", err)
	}
	_, _, _, pendingDeletes, err := store.ListForHubSync()
	if err != nil {
		t.Fatalf("list for hub sync: %v", err)
	}
	if pendingDeletes[e.ID] != deletedAt {
		t.Fatalf("expected %q to be pending deletion, got %v", e.ID, pendingDeletes)
	}
	if err := store.ClearPendingHubDeleteIfCurrent(e.ID, deletedAt); err != nil {
		t.Fatalf("clear pending delete: %v", err)
	}
	_, _, _, pendingDeletes, err = store.ListForHubSync()
	if err != nil {
		t.Fatalf("list after clear: %v", err)
	}
	if pendingDeletes[e.ID] != "" {
		t.Fatalf("expected pending deletion to be cleared, got %v", pendingDeletes)
	}
}

func TestExpertStoreStaleHubDeleteAcknowledgementKeepsNewerDeletePending(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	expert := testExpert("expert-delete-race", "2026-02-01T10:00:00Z")
	if err := store.Save(expert); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := store.Delete(expert.ID, true); err != nil {
		t.Fatalf("first delete: %v", err)
	}
	firstDeleteAt, err := store.MarkPendingHubDelete(expert.ID)
	if err != nil {
		t.Fatalf("mark first delete: %v", err)
	}
	if err := store.Save(expert); err != nil {
		t.Fatalf("recreate: %v", err)
	}
	if err := store.Delete(expert.ID, true); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	secondDeleteAt, err := store.MarkPendingHubDelete(expert.ID)
	if err != nil {
		t.Fatalf("mark second delete: %v", err)
	}
	if secondDeleteAt == firstDeleteAt {
		t.Fatal("separate delete operations must have distinct revisions")
	}
	if err := store.ClearPendingHubDeleteIfCurrent(expert.ID, firstDeleteAt); err != nil {
		t.Fatalf("clear stale delete acknowledgement: %v", err)
	}
	_, _, _, pendingDeletes, err := store.ListForHubSync()
	if err != nil {
		t.Fatalf("list after stale acknowledgement: %v", err)
	}
	if pendingDeletes[expert.ID] != secondDeleteAt {
		t.Fatalf("stale delete acknowledgement must preserve newer delete, got %v", pendingDeletes)
	}
}

func TestExpertsPendingHubSync(t *testing.T) {
	localNew := testExpert("expert-new", "2026-02-03T10:00:00Z")
	alreadySynced := testExpert("expert-removed-remotely", "2026-02-03T10:00:00Z")
	localNewer := testExpert("expert-newer", "2026-02-04T10:00:00Z")
	localOlder := testExpert("expert-older", "2026-02-01T10:00:00Z")
	deleted := testExpert("expert-deleted", "2026-02-05T10:00:00Z")
	builtin := testExpert("builtin-paper-polish", "2026-02-05T10:00:00Z")

	pending := expertsPendingHubSync(
		[]ExpertDefinition{localNew, alreadySynced, localNewer, localOlder, deleted, builtin},
		map[string]string{"expert-deleted": "2026-02-05T10:00:00Z"},
		map[string]bool{"expert-new": true, "expert-deleted": true},
		[]ExpertDefinition{
			testExpert("expert-newer", "2026-02-02T10:00:00Z"),
			testExpert("expert-older", "2026-02-06T10:00:00Z"),
		},
	)
	if len(pending) != 2 || !containsString(expertIDs(pending), "expert-new") || !containsString(expertIDs(pending), "expert-newer") {
		t.Fatalf("expected pending new and newer experts, got %+v", pending)
	}
}

func TestExpertsPendingHubSyncSkipsLocalOnlyMarketExpert(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	marketExpert := testExpert("pkgexp-market-local", "2026-02-03T10:00:00Z")
	regularExpert := testExpert("expert-regular", "2026-02-03T10:00:00Z")
	if err := store.SaveLocalOnly(marketExpert); err != nil {
		t.Fatalf("save local-only market expert: %v", err)
	}
	if err := store.Save(regularExpert); err != nil {
		t.Fatalf("save regular expert: %v", err)
	}
	if err := store.MarkPendingHubUpload(regularExpert.ID); err != nil {
		t.Fatalf("mark regular expert pending: %v", err)
	}
	local, tombstones, pendingUploads, _, err := store.ListForHubSync()
	if err != nil {
		t.Fatalf("list for Hub sync: %v", err)
	}

	pending := expertsPendingHubSync(
		local,
		tombstones,
		pendingUploads,
		nil,
	)
	if len(pending) != 1 || pending[0].ID != regularExpert.ID {
		t.Fatalf("local-only market expert must not be queued for Hub upload, got %+v", pending)
	}
}

func expertIDs(experts []ExpertDefinition) []string {
	ids := make([]string, 0, len(experts))
	for _, expert := range experts {
		ids = append(ids, expert.ID)
	}
	return ids
}

func TestExpertStoreDeleteWithoutTombstone(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts.json"))
	e := testExpert("builtin-paper-polish", "2026-02-01T10:00:00Z")
	if err := store.Save(e); err != nil {
		t.Fatalf("save: %v", err)
	}
	// Reset-builtin path: removal without tombstone.
	if err := store.Delete(e.ID, false); err != nil {
		t.Fatalf("delete: %v", err)
	}
	experts, tombstones, err := store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(experts) != 0 {
		t.Fatalf("expected empty store, got %+v", experts)
	}
	if len(tombstones) != 0 {
		t.Fatalf("expected no tombstone for reset, got %v", tombstones)
	}
}

func TestMergeExpertsForSyncLWW(t *testing.T) {
	local := []ExpertDefinition{
		testExpert("expert-1", "2026-02-01T10:00:00Z"),
		testExpert("expert-2", "2026-02-03T10:00:00Z"),
	}
	hubNewer := testExpert("expert-1", "2026-02-05T10:00:00Z")
	hubNewer.Description = "hub wins"
	hubOlder := testExpert("expert-2", "2026-02-01T10:00:00Z")
	hubOlder.Description = "hub loses"
	hubOnly := testExpert("expert-3", "2026-02-04T10:00:00Z")

	merged, changedIDs, needsSave := mergeExpertsForSync(local, []ExpertDefinition{hubNewer, hubOlder, hubOnly}, nil)
	if !needsSave {
		t.Fatal("expected localNeedsSave=true")
	}
	if len(merged) != 3 {
		t.Fatalf("expected 3 merged, got %d", len(merged))
	}
	byID := map[string]ExpertDefinition{}
	for _, e := range merged {
		byID[e.ID] = e
	}
	if byID["expert-1"].Description != "hub wins" {
		t.Fatalf("hub newer should win LWW, got %q", byID["expert-1"].Description)
	}
	if byID["expert-2"].Description != "desc" {
		t.Fatalf("local newer should be kept, got %q", byID["expert-2"].Description)
	}
	if _, ok := byID["expert-3"]; !ok {
		t.Fatal("hub-only expert should be added")
	}
	// changed ids = hub-updated + hub-added (expert-2 local-won is excluded).
	if len(changedIDs) != 2 || !containsString(changedIDs, "expert-1") || !containsString(changedIDs, "expert-3") {
		t.Fatalf("expected changedIDs [expert-1 expert-3], got %v", changedIDs)
	}

	// Same inputs again → nothing new to save.
	_, changedIDs, needsSave = mergeExpertsForSync(merged, []ExpertDefinition{hubNewer, hubOlder, hubOnly}, nil)
	if needsSave {
		t.Fatal("idempotent merge should report localNeedsSave=false")
	}
	if len(changedIDs) != 0 {
		t.Fatalf("idempotent merge should report no changed ids, got %v", changedIDs)
	}
}

func TestMergeExpertsForSyncTombstonePreventsRevival(t *testing.T) {
	local := []ExpertDefinition{
		testExpert("expert-1", "2026-02-01T10:00:00Z"),
		testExpert("expert-2", "2026-02-02T10:00:00Z"),
	}
	hub := []ExpertDefinition{
		// Hub still holds a newer copy of the locally deleted expert.
		testExpert("expert-1", "2026-02-09T10:00:00Z"),
	}
	tombstones := map[string]string{
		"expert-1": time.Now().UTC().Format(time.RFC3339),
	}
	merged, changedIDs, needsSave := mergeExpertsForSync(local, hub, tombstones)
	if !needsSave {
		t.Fatal("tombstone removal should mark localNeedsSave=true")
	}
	if len(merged) != 1 || merged[0].ID != "expert-2" {
		t.Fatalf("tombstoned expert must stay deleted, got %+v", merged)
	}
	if len(changedIDs) != 1 || changedIDs[0] != "expert-1" {
		t.Fatalf("expected changedIDs [expert-1], got %v", changedIDs)
	}
}

func TestMergeExpertsForSyncLocalOnlyPreventsMarketRevival(t *testing.T) {
	marketID := "pkgexp-market-local"
	hub := []ExpertDefinition{testExpert(marketID, "2026-02-09T10:00:00Z")}

	merged, changedIDs, needsSave := mergeExpertsForSyncWithLocalOnly(nil, hub, nil, map[string]bool{marketID: true})
	if needsSave || len(merged) != 0 || len(changedIDs) != 0 {
		t.Fatalf("a local-only market uninstall must ignore stale Hub copy: merged=%+v changed=%v save=%v", merged, changedIDs, needsSave)
	}
}

func TestMergeExpertsForSyncDropsBuiltinIDs(t *testing.T) {
	// A (buggy or malicious) Hub copy under a builtin id must never enter the
	// local store: builtins ship in-binary and never sync.
	local := []ExpertDefinition{}
	hub := []ExpertDefinition{
		testExpert("builtin-paper-polish", "2026-02-09T10:00:00Z"),
		testExpert("expert-legit", "2026-02-09T10:00:00Z"),
	}
	merged, changedIDs, needsSave := mergeExpertsForSync(local, hub, nil)
	if len(merged) != 1 || merged[0].ID != "expert-legit" {
		t.Fatalf("builtin hub item must be dropped, got %+v", merged)
	}
	if !needsSave || len(changedIDs) != 1 || changedIDs[0] != "expert-legit" {
		t.Fatalf("expected only expert-legit to change, got ids=%v needsSave=%v", changedIDs, needsSave)
	}
}

func TestMergeExpertsForSyncUnparseableTimestamps(t *testing.T) {
	local := []ExpertDefinition{testExpert("expert-1", "not-a-date")}
	hub := []ExpertDefinition{testExpert("expert-1", "2026-02-01T10:00:00Z")}
	merged, _, needsSave := mergeExpertsForSync(local, hub, nil)
	if !needsSave {
		t.Fatal("hub with valid newer timestamp should beat unparseable local")
	}
	if merged[0].UpdatedAt != "2026-02-01T10:00:00Z" {
		t.Fatalf("expected hub version, got %q", merged[0].UpdatedAt)
	}

	// Both unparseable → tie → keep local (fail-safe toward local-first).
	local2 := []ExpertDefinition{testExpert("expert-1", "zzz")}
	local2[0].Description = "local kept"
	hub2 := []ExpertDefinition{testExpert("expert-1", "aaa")}
	hub2[0].Description = "hub must lose"
	merged2, _, needsSave2 := mergeExpertsForSync(local2, hub2, nil)
	if needsSave2 {
		t.Fatal("both-unparseable timestamps must be a tie (keep local)")
	}
	if merged2[0].Description != "local kept" {
		t.Fatalf("tie should keep local copy, got %q", merged2[0].Description)
	}
}

func TestExpertStoreMergeAndSaveFromHub(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts", "experts.json"))
	local := testExpert("expert-1", "2026-02-01T10:00:00Z")
	if err := store.Save(local); err != nil {
		t.Fatalf("save: %v", err)
	}
	hubNewer := testExpert("expert-1", "2026-02-05T10:00:00Z")
	hubNewer.Description = "from hub"
	hubOnly := testExpert("expert-2", "2026-02-04T10:00:00Z")
	hubBuiltin := testExpert("builtin-paper-polish", "2026-02-09T10:00:00Z")

	changedIDs, err := store.MergeAndSaveFromHub([]ExpertDefinition{hubNewer, hubOnly, hubBuiltin})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if len(changedIDs) != 2 || !containsString(changedIDs, "expert-1") || !containsString(changedIDs, "expert-2") {
		t.Fatalf("expected changedIDs [expert-1 expert-2], got %v", changedIDs)
	}
	experts, _, err := store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(experts) != 2 {
		t.Fatalf("expected 2 experts after merge (builtin rejected), got %+v", experts)
	}
	byID := map[string]ExpertDefinition{}
	for _, e := range experts {
		byID[e.ID] = e
	}
	if byID["expert-1"].Description != "from hub" {
		t.Fatalf("hub newer should have been persisted, got %q", byID["expert-1"].Description)
	}

	// Re-merge the same hub list: no changes, and mtime untouched (no write).
	dbPath := expertStoreDBPath(store.path())
	infoBefore, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	changedIDs, err = store.MergeAndSaveFromHub([]ExpertDefinition{hubNewer, hubOnly})
	if err != nil {
		t.Fatalf("re-merge: %v", err)
	}
	if len(changedIDs) != 0 {
		t.Fatalf("re-merge should be a no-op, got %v", changedIDs)
	}
	infoAfter, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Fatal("no-op merge must not rewrite the store file")
	}
}

func TestExpertStoreUninstalledMarketExpertCannotReviveFromHub(t *testing.T) {
	store := newExpertStore(filepath.Join(t.TempDir(), "experts", "experts.json"))
	marketExpert := testExpert("pkgexp-market-local", "2026-02-01T10:00:00Z")
	if err := store.SaveLocalOnly(marketExpert); err != nil {
		t.Fatalf("save local-only market expert: %v", err)
	}
	if err := store.Delete(marketExpert.ID, false); err != nil {
		t.Fatalf("uninstall local-only market expert: %v", err)
	}
	if changedIDs, err := store.MergeAndSaveFromHub([]ExpertDefinition{testExpert(marketExpert.ID, "2026-02-09T10:00:00Z")}); err != nil {
		t.Fatalf("merge Hub copy: %v", err)
	} else if len(changedIDs) != 0 {
		t.Fatalf("local-only Hub copy must not change store, got %v", changedIDs)
	}
	experts, _, err := store.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(experts) != 0 {
		t.Fatalf("uninstalled market expert was restored from Hub: %+v", experts)
	}
}

func TestBuiltinExpertListMerge(t *testing.T) {
	builtins := builtinExperts()
	if len(builtins) == 0 {
		t.Fatal("expected at least one builtin expert")
	}
	// Asserted as required ids rather than a count: adding a builtin expert must
	// not silently pass a stale expectation, and removing one must not slip
	// through just because the number went up elsewhere.
	required := []string{
		"builtin-paper-polish",
		"builtin-paper-translate",
		"builtin-pptx-maker",
		builtinLatexExpertID,
		builtinPluginAuthorExpertID,
	}
	seen := make(map[string]bool, len(builtins))
	for _, b := range builtins {
		if seen[b.ID] {
			t.Fatalf("duplicate builtin expert id %q", b.ID)
		}
		seen[b.ID] = true
		if !b.Builtin {
			t.Fatalf("builtin expert %s must have Builtin=true", b.ID)
		}
		if b.ID == "" || b.Name == "" || b.SystemPrompt == "" || b.Icon == "" {
			t.Fatalf("builtin expert %+v has empty required field", b)
		}
		if b.CreatedAt == "" || b.UpdatedAt == "" {
			t.Fatalf("builtin expert %s must carry a stable timestamp so last-writer-wins is stable", b.ID)
		}
	}
	for _, id := range required {
		if !seen[id] {
			t.Fatalf("builtin expert %q is missing", id)
		}
	}
	if builtinExpertByID("builtin-pptx-maker") == nil {
		t.Fatal("builtin-pptx-maker missing")
	}
	if builtinExpertByID("nope") != nil {
		t.Fatal("unknown id should return nil")
	}

	// User override copy replaces the builtin entry and keeps builtin flag.
	override := testExpert("builtin-paper-polish", "2026-03-01T10:00:00Z")
	override.Builtin = false // on-disk form
	user := testExpert("expert-user-1", "2026-03-02T10:00:00Z")
	list := mergeBuiltinExpertList([]ExpertDefinition{override, user})
	// Builtins first, then the user's own experts; the count is derived from the
	// registry so adding a builtin expert does not need a test edit here.
	if len(list) != len(builtins)+1 {
		t.Fatalf("expected %d builtin + 1 user, got %d", len(builtins), len(list))
	}
	if list[0].ID != "builtin-paper-polish" || !list[0].Builtin {
		t.Fatalf("override copy should lead with builtin flag, got %+v", list[0])
	}
	if list[0].Description != "desc" { // testExpert's description
		t.Fatalf("override content should win over in-binary, got %q", list[0].Description)
	}
	if last := list[len(list)-1]; last.ID != "expert-user-1" || last.Builtin {
		t.Fatalf("user expert should be last with Builtin=false, got %+v", last)
	}
}

func TestParseExpertListJSONShapes(t *testing.T) {
	bare := `[{"id":"e1","name":"a","description":"","icon":"x","system_prompt":"p","tools":[],"skills":[],"builtin":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`
	list, err := parseExpertListJSON([]byte(bare))
	if err != nil || len(list) != 1 || list[0].ID != "e1" {
		t.Fatalf("bare array: list=%+v err=%v", list, err)
	}
	wrapped := `{"experts":[{"id":"e2","name":"b","description":"","icon":"x","system_prompt":"p","tools":[],"skills":[],"builtin":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]}`
	list, err = parseExpertListJSON([]byte(wrapped))
	if err != nil || len(list) != 1 || list[0].ID != "e2" {
		t.Fatalf("wrapped object: list=%+v err=%v", list, err)
	}
	if list, err = parseExpertListJSON(nil); err != nil || list != nil {
		t.Fatalf("empty input: list=%+v err=%v", list, err)
	}
}

func TestExpertProfileFromClassifyReadsReasoning(t *testing.T) {
	object := `{"name":"审稿专家","description":"d","icon":"📝","system_prompt":"按原文审稿","suggested_tools":[],"suggested_skills":[]}`
	got, err := expertProfileFromClassify(&LLMClassifyResult{
		Reasoning: "<think>先列标准。\n" + object + "</think>",
	})
	if err != nil {
		t.Fatalf("reasoning-only profile: %v", err)
	}
	if !strings.Contains(got, "审稿专家") || !strings.Contains(got, "按原文审稿") {
		t.Fatalf("got %s", got)
	}

	body := `{"name":"正文专家","description":"d","icon":"📝","system_prompt":"用正文","suggested_tools":[],"suggested_skills":[]}`
	got, err = expertProfileFromClassify(&LLMClassifyResult{Text: body, Reasoning: object})
	if err != nil {
		t.Fatalf("body profile: %v", err)
	}
	if !strings.Contains(got, "正文专家") || strings.Contains(got, "审稿专家") {
		t.Fatalf("body should win, got %s", got)
	}

	if _, err := expertProfileFromClassify(&LLMClassifyResult{}); err == nil {
		t.Fatal("empty classify result must fail")
	}
}

func TestParseExpertProfileResponseKeepsLastObject(t *testing.T) {
	schema := `{"name":"专家名称，不超过 8 个字符","description":"一句话简介","icon":"📝","system_prompt":"完整的专家系统提示词","suggested_tools":[],"suggested_skills":[]}`
	real := `{"name":"审稿专家","description":"按四项标准打分","icon":"📝","system_prompt":"先核创新性，再核数据","suggested_tools":[],"suggested_skills":[]}`
	out, err := parseExpertProfileResponse("格式如下：\n" + schema + "\n最终：\n" + real)
	if err != nil {
		t.Fatalf("last profile: %v", err)
	}
	if !strings.Contains(out, "审稿专家") || !strings.Contains(out, "先核创新性") || strings.Contains(out, "不超过 8 个字符") {
		t.Fatalf("schema echo must not win, got %s", out)
	}

	unclosed := "先看 {未闭合的说明\n" + real
	out, err = parseExpertProfileResponse(unclosed)
	if err != nil || !strings.Contains(out, "审稿专家") {
		t.Fatalf("unclosed brace must not hide the profile: %s %v", out, err)
	}

	wrapped := "说明 {先写\n" + real + "\n}"
	out, err = parseExpertProfileResponse(wrapped)
	if err != nil || !strings.Contains(out, "审稿专家") || strings.Contains(out, "不超过 8 个字符") {
		t.Fatalf("a prose brace closed later must not swallow the profile: %s %v", out, err)
	}

	if _, err := parseExpertProfileResponse(schema); err == nil {
		t.Fatal("the prompt template must not become a profile")
	}
	out, err = parseExpertProfileResponse(real + "\n" + schema)
	if err != nil || !strings.Contains(out, "审稿专家") || strings.Contains(out, "不超过 8 个字符") {
		t.Fatalf("a trailing template must not replace the profile: %s %v", out, err)
	}

	nested := `{"name":"审稿专家","description":"d","icon":"📝","system_prompt":"先核创新性","meta":{"name":"内层","system_prompt":"不要用我"}}`
	out, err = parseExpertProfileResponse(nested)
	if err != nil || !strings.Contains(out, "先核创新性") || strings.Contains(out, "不要用我") {
		t.Fatalf("outer profile must win over a nested object: %s %v", out, err)
	}
	mistyped := `{"name":"审稿专家","system_prompt":"先核创新性","icon":1,"suggested_tools":"bash"}`
	out, err = parseExpertProfileResponse(mistyped)
	var wire struct {
		Name           string   `json:"name"`
		Icon           string   `json:"icon"`
		SystemPrompt   string   `json:"system_prompt"`
		SuggestedTools []string `json:"suggested_tools"`
	}
	if err != nil || json.Unmarshal([]byte(out), &wire) != nil || wire.Name != "审稿专家" || wire.SystemPrompt != "先核创新性" || wire.Icon != "" || len(wire.SuggestedTools) != 1 || wire.SuggestedTools[0] != "bash" {
		t.Fatalf("optional field types must not reject the profile: %+v %s %v", wire, out, err)
	}
	sections := `{"name":"审稿专家","system_prompt":{"工作流程":"先核创新性","角色定位":"你是审稿人"}}`
	out, err = parseExpertProfileResponse(sections)
	if err != nil || json.Unmarshal([]byte(out), &wire) != nil {
		t.Fatalf("section object: %s %v", out, err)
	}
	role := strings.Index(wire.SystemPrompt, "# 角色定位\n你是审稿人")
	flow := strings.Index(wire.SystemPrompt, "# 工作流程\n先核创新性")
	if role < 0 || flow < 0 || role > flow {
		t.Fatalf("sections joined out of order: %q", wire.SystemPrompt)
	}

	echoed := `{"name":"` + expertProfileTemplateName + `","description":"` + expertProfileTemplateDescription + `","icon":"` + expertProfileTemplateIcon + `","system_prompt":"先核创新性","suggested_tools":["` + expertProfileTemplateTool + `","bash"],"suggested_skills":["` + expertProfileTemplateSkill + `"]}`
	out, err = parseExpertProfileResponse(echoed)
	var echoedWire struct {
		Name            string   `json:"name"`
		Description     string   `json:"description"`
		Icon            string   `json:"icon"`
		SystemPrompt    string   `json:"system_prompt"`
		SuggestedTools  []string `json:"suggested_tools"`
		SuggestedSkills []string `json:"suggested_skills"`
	}
	if err != nil || json.Unmarshal([]byte(out), &echoedWire) != nil {
		t.Fatalf("example fields: %s %v", out, err)
	}
	if echoedWire.Name != "" || echoedWire.Description != "" || echoedWire.Icon != "" || echoedWire.SystemPrompt != "先核创新性" || len(echoedWire.SuggestedTools) != 1 || echoedWire.SuggestedTools[0] != "bash" || len(echoedWire.SuggestedSkills) != 0 {
		t.Fatalf("prompt examples must not fill the editor: %+v", echoedWire)
	}
	onlyExampleSection := `{"name":"审稿专家","system_prompt":{"角色定位":"` + expertProfileTemplatePrompt + `"}}`
	if _, err := parseExpertProfileResponse(onlyExampleSection); err == nil {
		t.Fatal("a section that is only the prompt example must not become a profile")
	}
}

func TestExpertPromptTemplatesStayInThePrompts(t *testing.T) {
	checks := []struct{ prompt, example string }{
		{expertProfileGenSystemPrompt, expertProfileTemplateName},
		{expertProfileGenSystemPrompt, expertProfileTemplateDescription},
		{expertProfileGenSystemPrompt, expertProfileTemplateIcon},
		{expertProfileGenSystemPrompt, expertProfileTemplatePrompt},
		{expertProfileGenSystemPrompt, expertProfileTemplateTool},
		{expertProfileGenSystemPrompt, expertProfileTemplateSkill},
		{expertProfileGenSimplifiedPrompt, expertProfileSimplifiedTemplateName},
		{expertProfileGenSimplifiedPrompt, expertProfileSimplifiedTemplateDescription},
		{expertProfileGenSimplifiedPrompt, expertProfileSimplifiedTemplateIcon},
		{expertProfileGenSimplifiedPrompt, expertProfileSimplifiedTemplatePrompt},
		{expertOptimizeSystemPrompt, expertOptimizeTemplateName},
		{expertOptimizeSystemPrompt, expertProfileTemplateDescription},
		{expertOptimizeSystemPrompt, expertProfileTemplateIcon},
		{expertOptimizeSystemPrompt, expertOptimizeTemplatePrompt},
	}
	for _, check := range checks {
		if !strings.Contains(check.prompt, check.example) {
			t.Fatalf("prompt example %q is not in the prompt the parser checks", check.example)
		}
	}
}

func TestParseExpertProfileResponse(t *testing.T) {
	raw := "前言废话\n```json\n{\"name\":\"翻译助手\",\"description\":\"d\",\"icon\":\"🌐\",\"system_prompt\":\"完整的提示词内容\",\"suggested_tools\":[\"bash\"],\"suggested_skills\":[]}\n```\n"
	out, err := parseExpertProfileResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if out == "" || out[0] != '{' {
		t.Fatalf("expected raw JSON object, got %q", out)
	}
	if _, err := parseExpertProfileResponse("no json here"); err == nil {
		t.Fatal("expected error for non-JSON")
	}
	if _, err := parseExpertProfileResponse(`{"name":"","system_prompt":""}`); err == nil {
		t.Fatal("expected error for empty required fields")
	}
}
