package guiapp

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	card := bubaoProfileTaskCard(BubaoUserProfile{Projects: []BubaoProfileProject{proj}}, proj, "dev", "Go", bubaoProfileHumanTone{}, "")
	if card.Class == "" {
		t.Fatalf("expected non-empty card.Class for suggestion_accepted feedback, got %+v", card)
	}
	if pattern := bubaoProfileClassWorkPattern(card.Class); pattern == "" {
		t.Fatalf("card.Class %q did not map to a canonical work-pattern phrase", card.Class)
	}
}

func TestRecordProfilePushOutcomeDoesNotStampLastPushAtOnError(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	recordProfilePushOutcome(ProfileSyncStatus{LoggedIn: false, Error: "hub offline"}, nil)
	state := user.CurrentSyncState()
	if state.LastError != "hub offline" {
		t.Fatalf("LastError = %q, want hub offline", state.LastError)
	}
	if !state.LastPushAt.IsZero() {
		t.Fatalf("failed push falsely stamped LastPushAt=%v", state.LastPushAt)
	}
	if status, _ := userProfileHubStatus(); status != "error" {
		t.Fatalf("userProfileHubStatus = %q, want error", status)
	}

	recordProfilePushOutcome(ProfileSyncStatus{LoggedIn: true, Revision: "rev-1"}, nil)
	state = user.CurrentSyncState()
	if state.LastError != "" || state.LastPushAt.IsZero() || state.LastRevision != "rev-1" {
		t.Fatalf("successful push state unexpected: %+v", state)
	}
}

func TestRecordProfileSyncResultDoesNotStampSyncTimesOnFailure(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })
	app := &App{}

	app.recordProfileSyncResult("push", desktopUserID, ProfileSyncStatus{LoggedIn: false, Error: "offline"}, nil)
	app.recordProfileSyncResult("pull", desktopUserID, ProfileSyncStatus{LoggedIn: true}, errors.New("timeout"))
	state := user.CurrentSyncState()
	if !state.LastPushAt.IsZero() || !state.LastPullAt.IsZero() || !state.LastSyncAt.IsZero() {
		t.Fatalf("failed sync falsely stamped times: push=%v pull=%v sync=%v", state.LastPushAt, state.LastPullAt, state.LastSyncAt)
	}

	app.recordProfileSyncResult("pull", desktopUserID, ProfileSyncStatus{LoggedIn: true, HasDocument: true}, nil)
	state = user.CurrentSyncState()
	if state.LastPullAt.IsZero() || state.LastSyncAt.IsZero() || !state.LastPushAt.IsZero() {
		t.Fatalf("successful pull state unexpected: push=%v pull=%v sync=%v", state.LastPushAt, state.LastPullAt, state.LastSyncAt)
	}

	app.recordProfileSyncResult("push", desktopUserID, ProfileSyncStatus{LoggedIn: true, Revision: "rev-2"}, nil)
	state = user.CurrentSyncState()
	if state.LastPushAt.IsZero() || state.LastSyncAt.IsZero() || state.LastRevision != "rev-2" {
		t.Fatalf("successful push state unexpected: %+v", state)
	}
}

func TestSemanticUserProfileProjectionAllowsHyphenatedWordsAndBlocksRealKeys(t *testing.T) {
	legit := "用户画像:\n- 工具偏好: Flask-SQLAlchemy、disk-io\n- 办事偏好: task-driven、ask-first"
	out, err := semanticTrustedUserProfileResultProjection(legit)
	if err != nil || out != legit {
		t.Fatalf("legitimate profile text falsely rejected: out=%q err=%v", out, err)
	}

	for _, leaked := range []string{
		"用户画像:\n- 工具偏好: sk-proj-1234567890abcdef123456",
		"api_key=secret",
		"llm_url=https://example.com",
	} {
		if _, err := semanticTrustedUserProfileResultProjection(leaked); err == nil || !strings.Contains(err.Error(), "secret_leaked") {
			t.Fatalf("expected secret leak rejection for %q, got err=%v", leaked, err)
		}
	}
}

func TestProfileTaskSuggestionsSkipsExcludedCategoryAndUsesVisibleFallback(t *testing.T) {
	profile := BubaoUserProfile{
		Projects: []BubaoProfileProject{
			{Name: "市场拓展", Path: "/work/market"},
			{Name: "GoTool", Path: "/work/gotool"},
		},
	}
	excluded := []string{"business"}
	categories := []string{"business", "ops", "research"}
	fallback := bubaoProfileFirstVisibleCategory(categories, excluded)
	if fallback != "ops" {
		t.Fatalf("fallback = %q, want ops", fallback)
	}

	// "市场" maps to excluded "business" (must be skipped); "GoTool" falls back to visible "ops".
	cards := bubaoProfileTaskCards(profile, []string{"市场", "GoTool"}, fallback, excluded, []string{"竞品分析"}, bubaoProfileHumanTone{}, "")
	if len(cards) != 1 {
		t.Fatalf("expected 1 visible card (skipping excluded business), got %+v", cards)
	}
	if cards[0].ProjectName != "GoTool" || cards[0].Category != "ops" {
		t.Fatalf("unexpected card: %+v", cards[0])
	}
}

func TestFlushEvidenceOnSessionEndDeletesNormalizedTurnCounter(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOff)
	normalized := user.NormalizeOwnerID("")
	c := &atomic.Int64{}
	c.Store(7)
	evidenceTurnCounters.Store(normalized, c)
	t.Cleanup(func() { evidenceTurnCounters.Delete(normalized) })

	h := &IMMessageHandler{}
	h.flushEvidenceOnSessionEnd("")
	if _, stillPresent := evidenceTurnCounters.Load(normalized); stillPresent {
		t.Fatalf("expected normalized turn counter %q to be deleted on session end", normalized)
	}
}

func TestBubaoProfileSedimentRespectsUserClearedDimensionAndValueTombstone(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	now := time.Now().UTC()
	staleProfile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "报表工具", Path: "d:/work/报表工具", Kind: "coding_dev", Artifacts: []string{"a.pdf"}, HasOutput: true, LastActivity: now.Add(-10 * time.Minute).Format(time.RFC3339)},
		{Name: "论文初稿", Path: "d:/work/论文初稿", Kind: "coding_dev", Artifacts: []string{"b.md"}, HasOutput: true, LastActivity: now.Add(-5 * time.Minute).Format(time.RFC3339)},
	}, "")
	if written := app.bubaoProfileSedimentHumanLayer(staleProfile); written == 0 {
		t.Fatal("initial sedimentation should write delivery_preferences")
	}

	// User explicitly removes "产出清一色是文档" in Settings (value tombstone) and resets work_patterns.
	if _, err := app.RemoveUserProfileValue(user.DimensionDeliveryPreferences, "产出清一色是文档"); err != nil {
		t.Fatalf("RemoveUserProfileValue: %v", err)
	}
	if _, err := app.ResetUserProfileDimension(user.DimensionWorkPatterns); err != nil {
		t.Fatalf("ResetUserProfileDimension: %v", err)
	}

	// Re-running sedimentation on the same (older) projects must NOT resurrect the deleted value/dimension.
	if written := app.bubaoProfileSedimentHumanLayer(staleProfile); written != 0 {
		t.Fatalf("stale sedimentation resurrected cleared preferences: written=%d", written)
	}
	p := app.userModelForOwner(desktopUserID).GetProfile()
	if got := p.DeliveryPreferences.DisplayValue(); got != "" {
		t.Fatalf("removed delivery preference resurrected: %q", got)
	}

	// Genuinely NEWER project activity after the clear MAY sediment again.
	newerProfile := bubaoProfileBuild([]BubaoProfileProject{
		{Name: "新报表", Path: "d:/work/新报表", Kind: "coding_dev", Artifacts: []string{"c.pdf"}, HasOutput: true, LastActivity: now.Add(10 * time.Minute).Format(time.RFC3339)},
		{Name: "新论文", Path: "d:/work/新论文", Kind: "coding_dev", Artifacts: []string{"d.md"}, HasOutput: true, LastActivity: now.Add(12 * time.Minute).Format(time.RFC3339)},
	}, "")
	if written := app.bubaoProfileSedimentHumanLayer(newerProfile); written == 0 {
		t.Fatal("newer project activity after clear should be allowed to sediment")
	}
	p2 := app.userModelForOwner(desktopUserID).GetProfile()
	if !strings.Contains(p2.DeliveryPreferences.DisplayValue(), "产出清一色是文档") {
		t.Fatalf("expected newer activity to re-sediment delivery preference, got %q", p2.DeliveryPreferences.DisplayValue())
	}
}

func TestRetireTaskUserModelStopsTrailingSyncTimerAndClearsTurnCounter(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOn)
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)

	taskOwner := "desktop-user:" + filepath.Join(t.TempDir(), "task-retire-sync")
	taskModel := app.userModelForOwner(taskOwner)
	if taskModel == nil {
		t.Fatal("task model missing")
	}
	if err := taskModel.UpdateDimension(user.DimensionDeliveryPreferences, "Markdown", user.Evidence{
		Observation: "test", Timestamp: time.Now(), Source: "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	// Arm a pending trailing sync state & turn counter for the task owner.
	app.ScheduleProfileSync(taskOwner)
	cnt := &atomic.Int64{}
	cnt.Store(4)
	evidenceTurnCounters.Store(user.NormalizeOwnerID(taskOwner), cnt)
	t.Cleanup(func() { evidenceTurnCounters.Delete(user.NormalizeOwnerID(taskOwner)) })

	if err := app.retireTaskUserModel(taskOwner); err != nil {
		t.Fatalf("retireTaskUserModel: %v", err)
	}

	app.profileSyncMu.Lock()
	_, stillTracked := app.profileSyncOwners[user.NormalizeOwnerID(taskOwner)]
	app.profileSyncMu.Unlock()
	if stillTracked {
		t.Fatalf("retired task owner %q still present in profileSyncOwners", taskOwner)
	}
	if _, stillCounted := evidenceTurnCounters.Load(user.NormalizeOwnerID(taskOwner)); stillCounted {
		t.Fatalf("retired task owner %q still present in evidenceTurnCounters", taskOwner)
	}
}
