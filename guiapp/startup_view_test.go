package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestStartupViewDefaultsToNewTask(t *testing.T) {
	if view := StartupViewOrDefault(corelib.AppConfig{}); view != StartupViewNewTask {
		t.Fatalf("an unset config keeps the new-task startup view, got %q", view)
	}
	if view := StartupViewOrDefault(corelib.AppConfig{StartupView: "bogus"}); view != StartupViewNewTask {
		t.Fatalf("an unknown stored id keeps the new-task startup view, got %q", view)
	}
	if view := StartupViewOrDefault(corelib.AppConfig{StartupView: StartupViewBubaoWorkbench}); view != StartupViewBubaoWorkbench {
		t.Fatalf("an explicit workbench choice must resolve, got %q", view)
	}
}

func TestStartupViewPatchRoundTripsAndRejectsUnknown(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"startup_view": StartupViewBubaoWorkbench}); err != nil {
		t.Fatalf("PatchConfigFields(workbench): %v", err)
	}
	if saved, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig(workbench): %v", err)
	} else if saved.StartupView != StartupViewBubaoWorkbench {
		t.Fatalf("an explicit workbench choice must persist, got %q", saved.StartupView)
	}
	if view, err := app.GetStartupView(); err != nil || view != StartupViewBubaoWorkbench {
		t.Fatalf("GetStartupView after patch = %q, %v", view, err)
	}
	if err := app.SetStartupView(StartupViewNewTask); err != nil {
		t.Fatalf("SetStartupView(new task): %v", err)
	}
	if saved, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig(new task): %v", err)
	} else if saved.StartupView != StartupViewNewTask {
		t.Fatalf("switching back to the new-task view must persist it, got %q", saved.StartupView)
	}

	for _, bogus := range []string{"", "  ", "workbench", "NewTask"} {
		if _, err := app.PatchConfigFields(map[string]interface{}{"startup_view": bogus}); err == nil {
			t.Fatalf("PatchConfigFields(%q) must be rejected", bogus)
		} else if !strings.Contains(err.Error(), "invalid startup_view") {
			t.Fatalf("PatchConfigFields(%q) error must name the key, got %v", bogus, err)
		}
	}
	if err := app.SetStartupView("workbench"); err == nil {
		t.Fatal("SetStartupView must reject an unknown id")
	}
	// The rejected patches must not have touched the stored value.
	if view, err := app.GetStartupView(); err != nil || view != StartupViewNewTask {
		t.Fatalf("rejected patches must keep the stored view, got %q, %v", view, err)
	}
}
