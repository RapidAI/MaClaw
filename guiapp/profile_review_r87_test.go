package guiapp

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestWelcomeLayer2CardsCarryProjectSource(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	original := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(a *App) ([]BubaoProfileProject, string) {
		return testProfileProjects(), ""
	}
	t.Cleanup(func() { bubaoProfileProjectsSource = original })

	user.UpdateSyncState(func(state *user.SyncState) {
		state.SetProfileHub(desktopUserID, true)
	})

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatalf("ProfileTaskSuggestions: %v", err)
	}
	if result.Source != "project" {
		t.Fatalf("result.Source = %q, want project", result.Source)
	}
	if len(result.Suggestions) == 0 {
		t.Fatal("expected Layer 2 suggestions")
	}
	for i, card := range result.Suggestions {
		if card.Source != "project" {
			t.Fatalf("card[%d].Source = %q, want project", i, card.Source)
		}
	}
}

func TestShadowTaskSuggestionsRecordTaboosAndExcludedCategories(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	original := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(a *App) ([]BubaoProfileProject, string) {
		return nil, ""
	}
	t.Cleanup(func() { bubaoProfileProjectsSource = original })

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "以后别再写周报了", Timestamp: time.Now(), Source: "correction"}
	if err := model.UpdateDimension(user.DimensionTaboos, "写周报", ev); err != nil {
		t.Fatalf("UpdateDimension(taboos): %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	app.bubaoProfileRecordShadowTaskSuggestions()

	evRecorded, ok := user.LastShadowEvent(user.ShadowKindTaskSuggestions)
	if !ok {
		t.Fatal("expected shadow record for taboo-only profile")
	}
	if !strings.Contains(evRecorded.Payload, "排除分类：writing") || !strings.Contains(evRecorded.Payload, "雷区过滤：周报") {
		t.Fatalf("shadow record missing excluded category or blocked taboo: %s", evRecorded.Payload)
	}
}

func TestBubaoProfileSedimentRelightsValueLevelExpiredEntry(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	model := app.userModelForOwner(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	now := time.Now()
	stale := now.Add(-user.DimensionTTL(user.DimensionDeliveryPreferences) - 48*time.Hour)
	if err := model.SetDimension(user.DimensionDeliveryPreferences, user.Dimension{
		Values:     []string{"产出清一色是文档", "偏好表格汇总"},
		Value:      "产出清一色是文档",
		Confidence: 0.5,
		UpdatedAt:  now,
		ValueUpdatedAt: map[string]time.Time{
			"产出清一色是文档": stale,
			"偏好表格汇总":   now,
		},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	written := app.bubaoProfileSedimentHumanLayer(sedimentTestProfile())
	if written == 0 {
		t.Fatal("expected sediment to re-light value-level expired entry")
	}
	after, _ := user.ProfileDimension(model.GetProfile(), user.DimensionDeliveryPreferences)
	fresh := after.FreshValues(time.Now(), user.DimensionTTL(user.DimensionDeliveryPreferences))
	found := false
	for _, v := range fresh {
		if v == "产出清一色是文档" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected value-level expired entry to be fresh again after sediment, fresh=%v updatedAt=%v", fresh, after.ValueUpdatedAt)
	}
	if user.CurrentSyncState().Dimensions == 0 {
		t.Fatal("expected bubaoProfileSedimentHumanLayer to refresh CurrentSyncState().Dimensions")
	}
}

func TestUserModelViewMarksExpiredDimensionAndSyncsProfileState(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	handler := &IMMessageHandler{app: app}
	model := handler.getUserModel(desktopUserID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	stale := time.Now().Add(-user.DimensionTTL(user.DimensionCurrentGoals) - 72*time.Hour)
	deadline := stale.Add(user.DimensionTTL(user.DimensionCurrentGoals))
	if err := model.SetDimension(user.DimensionCurrentGoals, user.Dimension{
		Values:         []string{"旧季度目标"},
		Value:          "旧季度目标",
		Confidence:     0.5,
		UpdatedAt:      stale,
		ExpiredAt:      &deadline,
		ValueUpdatedAt: map[string]time.Time{"旧季度目标": stale},
	}); err != nil {
		t.Fatalf("SetDimension: %v", err)
	}

	view := handler.userModelView(model)
	if !strings.Contains(view, "[已过期]") {
		t.Fatalf("userModelView should mark expired dimension with [已过期], got:\n%s", view)
	}

	user.UpdateSyncState(func(state *user.SyncState) {
		state.Dimensions = 0
		state.Expired = 0
	})
	_ = handler.userModelCorrect(model, map[string]any{
		"dimension": user.DimensionCommunicationStyle,
		"value":     "简短直接",
	})
	if user.CurrentSyncState().Dimensions < 2 {
		t.Fatalf("expected syncProfileState after userModelCorrect, Dimensions=%d", user.CurrentSyncState().Dimensions)
	}
}

func TestRecordProfileFeedbackAndSaveProfileModelSyncState(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		Signal:    string(user.FeedbackSuggestionAccepted),
		Dimension: user.DimensionPreferredLanguages,
		Value:     "Python",
	}); err != nil {
		t.Fatalf("RecordProfileFeedback: %v", err)
	}
	if user.CurrentSyncState().Dimensions == 0 {
		t.Fatal("RecordProfileFeedback should refresh CurrentSyncState().Dimensions")
	}

	user.UpdateSyncState(func(state *user.SyncState) {
		state.Dimensions = 0
	})
	saveProfileModel(app, desktopUserID)
	if user.CurrentSyncState().Dimensions == 0 {
		t.Fatal("saveProfileModel should refresh CurrentSyncState().Dimensions")
	}
}
