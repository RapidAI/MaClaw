package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestBubaoTitlePetAnimatedDefaultsOnAndPatchRoundTrips(t *testing.T) {
	if !corelib.BubaoTitlePetAnimatedValue(corelib.AppConfig{}) {
		t.Fatal("an unset config keeps the title-bar mascot animated")
	}

	app := &App{testHomeDir: t.TempDir()}
	if _, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_title_pet_animated": false}); err != nil {
		t.Fatalf("PatchConfigFields(false): %v", err)
	}
	if saved, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig(false): %v", err)
	} else if corelib.BubaoTitlePetAnimatedValue(saved) {
		t.Fatal("an explicit false must keep the title-bar mascot still")
	}
	// The Bubao settings tab reads its values through the tab DTO; an omitted
	// key would read as animated there even with false persisted.
	tabDTO, err := app.GetSettingsTabConfig("bubao")
	if err != nil {
		t.Fatalf("GetSettingsTabConfig: %v", err)
	}
	if animated, ok := tabDTO["bubao_title_pet_animated"].(bool); !ok || animated {
		t.Fatalf("bubao tab DTO must carry the persisted false, got %#v", tabDTO["bubao_title_pet_animated"])
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"bubao_title_pet_animated": true}); err != nil {
		t.Fatalf("PatchConfigFields(true): %v", err)
	}
	if saved, err := app.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig(true): %v", err)
	} else if !corelib.BubaoTitlePetAnimatedValue(saved) {
		t.Fatal("turning the switch back on must restore the animated mascot")
	}
}
