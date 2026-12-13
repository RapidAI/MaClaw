package guiapp

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/memory"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestClearUserProfileCascadesToMemoryProfile(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)
	dataDir := app.GetDataDir()

	// Seed corelib/user profile.
	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("userModelForOwner returned nil")
	}
	if err := model.CorrectDimension(user.DimensionCommunicationStyle, "先给结论"); err != nil {
		t.Fatalf("CorrectDimension: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("model.Save: %v", err)
	}

	// Seed corelib/memory CategoryProfile + memory/profile.md + non-profile memory.
	ms, err := memory.NewStore(filepath.Join(dataDir, "memory.json"))
	if err != nil {
		t.Fatalf("memory.NewStore: %v", err)
	}
	t.Cleanup(ms.Stop)
	app.memoryStore = ms
	if err := ms.Save(memory.Entry{
		Content:  "legacy memory profile entry",
		Category: memory.CategoryProfile,
		OwnerID:  desktopUserID,
	}); err != nil {
		t.Fatalf("save CategoryProfile: %v", err)
	}
	if err := ms.Save(memory.Entry{
		Content:  "project fact should stay",
		Category: memory.CategoryProjectKnowledge,
		OwnerID:  desktopUserID,
	}); err != nil {
		t.Fatalf("save CategoryProjectKnowledge: %v", err)
	}
	profileMD := filepath.Join(dataDir, "memory", "profile.md")
	if err := os.MkdirAll(filepath.Dir(profileMD), 0o755); err != nil {
		t.Fatalf("mkdir memory: %v", err)
	}
	if err := os.WriteFile(profileMD, []byte("- warm profile\n"), 0o600); err != nil {
		t.Fatalf("write profile.md: %v", err)
	}

	snap, err := app.ClearUserProfile()
	if err != nil {
		t.Fatalf("ClearUserProfile: %v", err)
	}
	if snap.Filled != 0 {
		t.Fatalf("ClearUserProfile Filled = %d, want 0", snap.Filled)
	}
	if _, err := os.Stat(profileMD); !os.IsNotExist(err) {
		t.Fatalf("memory/profile.md was not removed on ClearUserProfile: err=%v", err)
	}
	if got := len(ms.List(memory.CategoryProfile, "")); got != 0 {
		t.Fatalf("CategoryProfile entries remained after ClearUserProfile: %d", got)
	}
	if got := len(ms.List(memory.CategoryProjectKnowledge, "")); got != 1 {
		t.Fatalf("non-profile memory was removed: %d", got)
	}
}

func TestSettingsResetUserProfileDimensionAndRemoveSingleTaboo(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)
	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("userModelForOwner returned nil")
	}
	ev := user.Evidence{Observation: "seed", Timestamp: time.Now(), Source: "test"}
	if err := model.ApplyCorrection(user.DimensionCommunicationStyle, "先给结论", ev); err != nil {
		t.Fatalf("seed communication_style: %v", err)
	}
	if err := model.ApplyCorrection(user.DimensionTaboos, "不要输出 PDF", ev); err != nil {
		t.Fatalf("seed taboo 1: %v", err)
	}
	if err := model.ApplyCorrection(user.DimensionTaboos, "不要使用表情符号", ev); err != nil {
		t.Fatalf("seed taboo 2: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("model.Save: %v", err)
	}

	// Remove a single taboo item while keeping the other.
	snap, err := app.RemoveUserProfileValue(user.DimensionTaboos, "不要输出 PDF")
	if err != nil {
		t.Fatalf("RemoveUserProfileValue: %v", err)
	}
	var tabooDim, styleDim *UserProfileDimensionView
	for i := range snap.Dimensions {
		switch snap.Dimensions[i].Name {
		case user.DimensionTaboos:
			tabooDim = &snap.Dimensions[i]
		case user.DimensionCommunicationStyle:
			styleDim = &snap.Dimensions[i]
		}
	}
	if tabooDim == nil || !tabooDim.MultiValue {
		t.Fatalf("expected taboos dimension with MultiValue=true, got %+v", tabooDim)
	}
	if len(tabooDim.Values) != 1 || tabooDim.Values[0] != "不要使用表情符号" {
		t.Fatalf("unexpected remaining taboos: %+v", tabooDim.Values)
	}
	if styleDim == nil || !styleDim.HasValue {
		t.Fatalf("communication_style should still be set: %+v", styleDim)
	}

	// Reset one dimension without touching remaining taboos.
	snap, err = app.ResetUserProfileDimension(user.DimensionCommunicationStyle)
	if err != nil {
		t.Fatalf("ResetUserProfileDimension: %v", err)
	}
	for i := range snap.Dimensions {
		switch snap.Dimensions[i].Name {
		case user.DimensionCommunicationStyle:
			if snap.Dimensions[i].HasValue || !snap.Dimensions[i].Cleared {
				t.Fatalf("communication_style should be cleared, got %+v", snap.Dimensions[i])
			}
		case user.DimensionTaboos:
			if len(snap.Dimensions[i].Values) != 1 || snap.Dimensions[i].Values[0] != "不要使用表情符号" {
				t.Fatalf("taboos should remain intact after resetting communication_style: %+v", snap.Dimensions[i].Values)
			}
		}
	}
}

func TestSettingsMutationDoesNotCreatePhantomStoreOnEmptyMachine(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	snap, err := app.ResetUserProfileDimension(user.DimensionCommunicationStyle)
	if err != nil {
		t.Fatalf("ResetUserProfileDimension on empty machine: %v", err)
	}
	if snap.Exists {
		t.Fatalf("ResetUserProfileDimension created phantom profile store: %+v", snap)
	}
	snap, err = app.RemoveUserProfileValue(user.DimensionTaboos, "不要输出 PDF")
	if err != nil {
		t.Fatalf("RemoveUserProfileValue on empty machine: %v", err)
	}
	if snap.Exists {
		t.Fatalf("RemoveUserProfileValue created phantom profile store: %+v", snap)
	}
}

func TestProfileTaskCardCarriesCanonicalClassForFeedback(t *testing.T) {
	proj := BubaoProfileProject{Name: "QmStampRegV26", Path: "/work/QmStampRegV26"}
	card := bubaoProfileTaskCard(BubaoUserProfile{Projects: []BubaoProfileProject{proj}}, proj, "dev", "Go", bubaoProfileHumanTone{})
	if card.Class == "" {
		t.Fatalf("expected non-empty card.Class for suggestion_accepted feedback, got %+v", card)
	}
	if pattern := bubaoProfileClassWorkPattern(card.Class); pattern == "" {
		t.Fatalf("card.Class %q did not map to a canonical work-pattern phrase", card.Class)
	}
}
