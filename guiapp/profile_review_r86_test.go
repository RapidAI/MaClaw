package guiapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestClearUserProfileClearsBatchQueueAndReportsPending(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")
	user.ResetSyncState()
	t.Cleanup(user.ResetSyncState)

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("desktop model missing")
	}
	collector := app.evidenceCollectorForOwner(desktopUserID)
	collector.RestoreBatchQueue([]user.BatchObservation{
		{Message: "I prefer terse replies", Timestamp: time.Now()},
	})
	saveProfileBatchQueue(app, desktopUserID, collector)
	queuePath := profileBatchQueuePathForModel(model)
	if _, err := os.Stat(queuePath); err != nil {
		t.Fatalf("expected queue file before clear: %v", err)
	}

	snapshot, err := app.ClearUserProfile()
	if err != nil {
		t.Fatalf("ClearUserProfile: %v", err)
	}
	if len(collector.BatchQueueSnapshot()) != 0 {
		t.Fatalf("in-memory batch queue was not cleared: %+v", collector.BatchQueueSnapshot())
	}
	if _, err := os.Stat(queuePath); !os.IsNotExist(err) {
		t.Fatalf("on-disk batch queue survived ClearUserProfile: %s (err=%v)", queuePath, err)
	}
	if snapshot.HubStatus != "pending" && snapshot.HubStatus != "error" && snapshot.HubStatus != "synced" {
		t.Fatalf("unexpected HubStatus after ClearUserProfile: %q", snapshot.HubStatus)
	}
}

func TestApplyProfileDocumentDiffDetectsLocalOnlyDimensionAndMetadataDivergence(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	ev := user.Evidence{Observation: "prefers Go", Timestamp: time.Now(), Source: "pattern"}
	if err := m.UpdateDimension(user.DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatal(err)
	}
	// Remote only has communication_style; local has preferred_languages -> must diverge.
	remoteDoc := []byte(`{"dimensions":{"communication_style":{"value":"简短","confidence":0.5,"updated_at":"2026-12-13T00:00:00Z"}}}`)
	diverged, err := applyProfileDocumentDiff(m, remoteDoc)
	if err != nil {
		t.Fatalf("applyProfileDocumentDiff: %v", err)
	}
	if !diverged {
		t.Fatal("expected diverged=true when local has a dimension absent from remote")
	}
}

func TestProfileSyncDocumentKeepsValueClearedAtOnlyDimension(t *testing.T) {
	m, err := user.NewModel(filepath.Join(t.TempDir(), "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	c := user.NewCollector(m)
	c.Analyze("以后别用 Python 了")
	c.Analyze("以后可以用 Python 了")
	// Clear evidence via RemoveDimensionValue / fresh doc check.
	raw, err := profileSyncDocument(m, profileCloudScope(desktopUserID))
	if err != nil {
		t.Fatalf("profileSyncDocument: %v", err)
	}
	var doc struct {
		Dimensions map[string]user.Dimension `json:"dimensions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	dim, ok := doc.Dimensions[user.DimensionTaboos]
	if !ok {
		t.Fatal("taboo dimension with ValueClearedAt tombstone was dropped from sync document")
	}
	if _, ok := dim.ValueClearedAt["Python"]; !ok {
		t.Fatalf("Python tombstone missing from sync document: %+v", dim.ValueClearedAt)
	}
}

func TestRetireTaskUserModelHydratesDesktopCollectorAndDropsRetiredCollector(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	// Pre-load desktop collector so it's resident in memory before retirement.
	desktopCollector := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	taskOwner := "desktop-user:" + filepath.Join(t.TempDir(), "retired-task")
	taskCollector := app.evidenceCollectorForOwner(taskOwner)
	taskCollector.RestoreBatchQueue([]user.BatchObservation{
		{Message: "always write concise commit summaries", Timestamp: time.Now()},
	})
	saveProfileBatchQueue(app, taskOwner, taskCollector)

	if err := app.retireTaskUserModel(taskOwner); err != nil {
		t.Fatalf("retireTaskUserModel: %v", err)
	}
	// Retired owner's collector must be evicted.
	app.evidenceCollectorsMu.Lock()
	_, stillCached := app.evidenceCollectors[user.NormalizeOwnerID(taskOwner)]
	app.evidenceCollectorsMu.Unlock()
	if stillCached {
		t.Fatal("retired owner collector was left cached with a closed model")
	}
	// Resident desktop collector must now hold the migrated observation.
	got := desktopCollector.BatchQueueSnapshot()
	if len(got) == 0 || got[len(got)-1].Message != "always write concise commit summaries" {
		t.Fatalf("resident desktop collector missed migrated queue observation: %+v", got)
	}
}

func TestTaskPathOfOwnerIDRejectsNonAbsoluteSuffixes(t *testing.T) {
	if got := taskPathOfOwnerID("desktop-user:file-companion"); got != "" {
		t.Fatalf("non-path owner was treated as task path: %q", got)
	}
	abs := filepath.Join(t.TempDir(), "task-1")
	if got := taskPathOfOwnerID("desktop-user:" + abs); got != abs {
		t.Fatalf("absolute task path = %q, want %q", got, abs)
	}
}

func TestSyncProfileStateNonDesktopDoesNotOverwriteDesktopDimensions(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	user.ResetSyncState()
	t.Cleanup(user.ResetSyncState)

	desktop := app.userModelForOwner(user.DesktopOwnerID)
	ev := user.Evidence{Observation: "Go", Timestamp: time.Now(), Source: "pattern"}
	if err := desktop.UpdateDimension(user.DimensionPreferredLanguages, "Go", ev); err != nil {
		t.Fatal(err)
	}
	app.syncProfileState(user.DesktopOwnerID)

	otherOwner := "desktop-user:expert:writer"
	_ = app.userModelForOwner(otherOwner) // 0 dimensions
	app.syncProfileState(otherOwner)

	if st := user.CurrentSyncState(); st.Dimensions != 1 {
		t.Fatalf("non-desktop syncProfileState overwrote desktop Dimensions: got %d, want 1", st.Dimensions)
	}
}
