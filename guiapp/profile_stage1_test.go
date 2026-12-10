package guiapp

// 用户画像：owner 隔离与总开关的验收（阶段一）。

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

func newProfileTestApp(t *testing.T) *App {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(filepath.Join(tmpHome, ".maclaw")) })
	return &App{testHomeDir: tmpHome}
}

func TestUserModelIsolatesOwners(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	modelA := app.userModelForOwner("desktop-user:D:/projects/a")
	if modelA == nil {
		t.Fatal("owner A model missing")
	}
	modelB := app.userModelForOwner("desktop-user:D:/projects/b")
	if modelB == nil {
		t.Fatal("owner B model missing")
	}
	if modelA.FilePath() == modelB.FilePath() {
		t.Fatalf("owners share one store: %s", modelA.FilePath())
	}

	ev := user.Evidence{Observation: "uses Go", Timestamp: time.Now(), Source: "pattern"}
	if err := modelA.UpdateDimension("preferred_languages", "Go", ev); err != nil {
		t.Fatal(err)
	}
	if modelB.GetProfile().PreferredLanguages.Value != "" {
		t.Fatal("owner B sees owner A evidence")
	}
}

func TestUserProfilePromptSectionRespectsKillSwitch(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	model := app.userModelForOwner("desktop-user")
	if model == nil {
		t.Fatal("profile model missing")
	}
	if err := model.CorrectDimension("communication_style", "简短"); err != nil {
		t.Fatal(err)
	}

	// off：画像完全不参与。
	t.Setenv(user.ProfileModeEnvVar, "off")
	if section := h.userProfilePromptSection("desktop-user"); section != nil {
		t.Fatal("off mode must not inject the profile")
	}

	// shadow：不注入，但记下「本该注入什么」。
	t.Setenv(user.ProfileModeEnvVar, "shadow")
	if section := h.userProfilePromptSection("desktop-user"); section != nil {
		t.Fatal("shadow mode must not inject the profile")
	}
	event, ok := user.LastShadowEvent(user.ShadowKindPromptProfile)
	if !ok {
		t.Fatal("shadow mode did not record what it would have injected")
	}
	if !strings.Contains(event.Payload, "简短") {
		t.Fatalf("shadow payload = %q", event.Payload)
	}

	// on：注入。
	t.Setenv(user.ProfileModeEnvVar, "on")
	section := h.userProfilePromptSection("desktop-user")
	if section == nil {
		t.Fatal("on mode must inject the profile")
	}
	if payload := section(); !strings.Contains(payload, "简短") {
		t.Fatalf("injected payload = %q", payload)
	}
}

func TestRunEvidenceCollectionSkippedWhenProfileOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	t.Setenv(user.ProfileModeEnvVar, "off")
	h.runEvidenceCollection("desktop-user", "以后回答简短点")
	if count := app.evidenceCollectorCount(); count != 0 {
		t.Fatalf("off mode created %d collectors", count)
	}

	t.Setenv(user.ProfileModeEnvVar, "shadow")
	h.runEvidenceCollection("desktop-user", "以后回答简短点")
	if count := app.evidenceCollectorCount(); count != 1 {
		t.Fatalf("shadow mode collectors = %d, want 1", count)
	}
}
