package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestTaskTabReadsDesktopProfileAndWritesBackToDesktopUser(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	// Seed desktop-user with a confirmed communication style.
	desktop := app.userModelForOwner(user.DesktopOwnerID)
	if desktop == nil {
		t.Fatal("desktop model missing")
	}
	if err := desktop.CorrectDimension(user.DimensionCommunicationStyle, "先给结论"); err != nil {
		t.Fatal(err)
	}
	if err := desktop.Save(); err != nil {
		t.Fatal(err)
	}

	h := &IMMessageHandler{app: app}
	taskOwner := "desktop-user:" + filepath.Join(t.TempDir(), "my-task")

	// 1. Reading prompt section & human layer from a task tab sees desktop-user's profile.
	section := h.userProfilePromptSection(taskOwner, false)
	if section == nil {
		t.Fatal("task tab prompt section is nil, expected desktop-user profile")
	}
	if got := section(); !strings.Contains(got, "先给结论") {
		t.Fatalf("task tab prompt section did not inherit desktop-user profile: %q", got)
	}
	human := app.profileHumanLayerFor(taskOwner, user.ShadowKindPreferenceOverlay, 600)
	if !strings.Contains(human, "先给结论") {
		t.Fatalf("task tab human layer did not inherit desktop-user profile: %q", human)
	}

	// 2. Evidence collected inside a task tab writes straight to desktop-user.
	h.runEvidenceCollection(taskOwner, "以后都用 Go 写")
	waitForPersistedProfileValue(t, app, user.DimensionPreferredLanguages, "Go")

	// 3. External IM users remain strictly isolated from desktop-user.
	imOwner := "feishu:ou_external_person"
	imHuman := app.profileHumanLayerFor(imOwner, user.ShadowKindPreferenceOverlay, 600)
	if strings.Contains(imHuman, "先给结论") {
		t.Fatalf("external IM user leaked desktop-user profile: %q", imHuman)
	}
}

func TestProfileSyncConflictRecoversAfterRemoteDeletion(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	var mu sync.Mutex
	var doc []byte
	var rev string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if len(doc) == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("X-Profile-Revision", rev)
			_, _ = w.Write(doc)
		case http.MethodPut:
			var req struct {
				IfMatchRevision string          `json:"if_match_revision"`
				Payload         json.RawMessage `json:"payload"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			expected := rev
			if expected == "" {
				expected = profileSyncCreateOnlyRevision
			}
			if req.IfMatchRevision != expected {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": "conflict",
					"status": map[string]any{
						"has_document": len(doc) > 0,
						"revision":     rev,
					},
				})
				return
			}
			doc = append([]byte(nil), req.Payload...)
			rev = "rev-" + time.Now().Format("150405.000000")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"has_document": true,
				"revision":     rev,
			})
		}
	}))
	defer srv.Close()

	model := app.userModelForOwner(user.DesktopOwnerID)
	if err := model.CorrectDimension(user.DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	req := ProfileSyncRequest{HubURL: srv.URL, HubToken: "tok", Scope: user.DesktopOwnerID}
	if status, err := app.ProfileSyncPush(req); err != nil || status.Error != "" {
		t.Fatalf("initial push failed: err=%v status=%+v", err, status)
	}

	// Simulate remote DELETE /api/profile on another device.
	mu.Lock()
	doc = nil
	rev = ""
	mu.Unlock()

	if err := model.CorrectDimension(user.DimensionPreferredLanguages, "Go"); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}

	// Second push sends stale rev -> 409 (has_document=false, revision="") ->
	// must clear cached revision and succeed on retry instead of looping 409.
	status, err := app.ProfileSyncPush(req)
	if err != nil || status.Error != "" || !status.HasDocument {
		t.Fatalf("push after remote delete failed: err=%v status=%+v", err, status)
	}
}

func TestSetUserProfileModePersistsAndRespectsEnvOverride(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Cleanup(func() { user.SetConfiguredProfileMode("") })
	t.Setenv(user.ProfileModeEnvVar, "")

	snap, err := app.SetUserProfileMode(user.ProfileModeOn)
	if err != nil {
		t.Fatalf("SetUserProfileMode(on): %v", err)
	}
	if snap.Mode != user.ProfileModeOn || user.ResolveProfileMode() != user.ProfileModeOn {
		t.Fatalf("mode = %q / %q, want on", snap.Mode, user.ResolveProfileMode())
	}

	t.Setenv(user.ProfileModeEnvVar, user.ProfileModeOff)
	if _, err := app.SetUserProfileMode(user.ProfileModeOn); err == nil {
		t.Fatal("expected error when MACLAW_PROFILE env var overrides setting")
	}
}

func TestProfileTaskSuggestionsStaysInLayer1WhenMatchValuesExist(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	original := bubaoProfileProjectsSource
	bubaoProfileProjectsSource = func(a *App) ([]BubaoProfileProject, string) {
		return []BubaoProfileProject{{
			Name: "snake-game",
			Path: filepath.Join(t.TempDir(), "snake-game"),
			Kind: "coding_dev",
		}}, ""
	}
	t.Cleanup(func() { bubaoProfileProjectsSource = original })

	model := app.userModelForOwner(user.DesktopOwnerID)
	ev := user.Evidence{Observation: "科研申报", Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(user.DimensionDomainExpertise, "科研申报", ev); err != nil {
		t.Fatal(err)
	}

	result, err := app.ProfileTaskSuggestions()
	if err != nil {
		t.Fatalf("ProfileTaskSuggestions: %v", err)
	}
	if result.Source != "profile" {
		t.Fatalf("Source = %q, want profile (must not misfile unrelated project into grant via Layer 2)", result.Source)
	}
	if len(result.Suggestions) != 0 {
		t.Fatalf("expected 0 unrelated project cards under grant, got %+v", result.Suggestions)
	}
}

func TestResetBubaoProfileBriefingStateAllowsRebuild(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	bubaoProfileState.Lock()
	bubaoProfileState.started = true
	bubaoProfileState.briefing = &BubaoProfileBriefing{Greeting: "old"}
	bubaoProfileState.Unlock()

	app.resetBubaoProfileBriefingState()

	bubaoProfileState.Lock()
	started := bubaoProfileState.started
	briefing := bubaoProfileState.briefing
	bubaoProfileState.Unlock()
	if started || briefing != nil {
		t.Fatalf("resetBubaoProfileBriefingState did not clear state: started=%v briefing=%v", started, briefing)
	}
}

func TestCollectDesktopProfileEvidenceAsyncWritesDesktopUser(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	bubaoProfileState.Lock()
	bubaoProfileState.started = true
	bubaoProfileState.briefing = &BubaoProfileBriefing{Greeting: "stale"}
	bubaoProfileState.Unlock()

	app.collectDesktopProfileEvidenceAsync("以后回答简短点")
	waitForPersistedProfileValue(t, app, user.DimensionCommunicationStyle, "简短")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bubaoProfileState.Lock()
		started := bubaoProfileState.started
		briefing := bubaoProfileState.briefing
		bubaoProfileState.Unlock()
		if !started && briefing == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	bubaoProfileState.Lock()
	started := bubaoProfileState.started
	briefing := bubaoProfileState.briefing
	bubaoProfileState.Unlock()
	t.Fatalf("collectDesktopProfileEvidenceAsync did not notify/reset Bubao profile briefing: started=%v briefing=%v", started, briefing)
}

func TestPatchConfigFieldsAcceptsAndValidatesUserProfileMode(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	cfg, err := app.PatchConfigFields(map[string]interface{}{"user_profile_mode": "on"})
	if err != nil {
		t.Fatalf("PatchConfigFields valid mode failed: %v", err)
	}
	if cfg.UserProfileMode != user.ProfileModeOn {
		t.Fatalf("UserProfileMode = %q, want %q", cfg.UserProfileMode, user.ProfileModeOn)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"user_profile_mode": "bogus"}); err == nil {
		t.Fatalf("expected invalid user_profile_mode to fail")
	}
}

func TestDesktopEvidenceFlushDoesNotRequireIMHandler(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")
	app.imHandler = nil

	collector := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	if collector == nil {
		t.Fatal("collector missing")
	}
	collector.RestoreBatchQueue([]user.BatchObservation{{
		Message:   "我平时用 Go 写服务，交付用 Markdown",
		Timestamp: time.Now(),
	}})
	saveProfileBatchQueue(app, user.DesktopOwnerID, collector)

	applied, err := app.flushEvidenceBatch(user.DesktopOwnerID, func(text string) (string, error) {
		if !strings.Contains(text, "Go") {
			t.Fatalf("summarizer did not receive queued text: %q", text)
		}
		return "preferred_languages: Go\ndelivery_preferences: Markdown", nil
	})
	if err != nil {
		t.Fatalf("flushEvidenceBatch: %v", err)
	}
	if applied < 1 {
		t.Fatalf("applied = %d, want at least 1", applied)
	}
	waitForPersistedProfileValue(t, app, user.DimensionPreferredLanguages, "Go")
}

func TestRecordProfileFeedbackMapsTaskOwnerToDesktop(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "shadow")

	taskOwner := "desktop-user:" + filepath.Join(t.TempDir(), "feedback-task")
	if err := app.RecordProfileFeedback(ProfileFeedbackRequest{
		OwnerID:   taskOwner,
		Signal:    string(user.FeedbackSuggestionAccepted),
		Dimension: user.DimensionCurrentGoals,
		Value:     "整理会议纪要",
	}); err != nil {
		t.Fatalf("RecordProfileFeedback: %v", err)
	}
	waitForPersistedProfileValue(t, app, user.DimensionCurrentGoals, "整理会议纪要")
}
