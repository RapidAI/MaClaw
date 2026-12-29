package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestMigrateVisionProbeImagesOnceClearsStaleNegative(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SaveConfig(corelib.AppConfig{
		MaclawLLMProviders: []corelib.MaclawLLMProvider{{
			ID:                   "llmp_codegen",
			Name:                 "CodeGen",
			URL:                  "https://codegen.example/api/v1",
			Model:                "vendor/deepseek-v4-flash",
			Models:               []string{"vendor/deepseek-v4-flash", "deepseek-flash", "vendor/GLM-5.3-Flash"},
			ConnectionTestPassed: true,
			IsCustom:             true,
			VisionModels:         []string{"deepseek-flash", "vendor/GLM-5.3-Flash"},
			VisionTestedModels:   []string{"vendor/deepseek-v4-flash", "deepseek-flash", "vendor/GLM-5.3-Flash"},
		}},
		MaclawLLMCurrentProvider: "CodeGen",
		MaclawLLMProfiles: &corelib.MaclawLLMProfiles{
			Version:   maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{ProviderID: "llmp_codegen", Model: "vendor/deepseek-v4-flash"},
			Coding:    corelib.MaclawLLMProfile{InheritAssistant: true},
		},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	app.migrateVisionProbeImagesOnce()

	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.VisionProbeImagesMigrated {
		t.Fatal("migration marker was not persisted")
	}
	if len(cfg.MaclawLLMProviders) != 1 {
		t.Fatalf("providers = %#v", cfg.MaclawLLMProviders)
	}
	provider := cfg.MaclawLLMProviders[0]
	if containsStringFold(provider.VisionTestedModels, "vendor/deepseek-v4-flash") {
		t.Fatalf("stale negative survived migration: %#v", provider.VisionTestedModels)
	}
	if !containsStringFold(provider.VisionTestedModels, "deepseek-flash") || !containsStringFold(provider.VisionModels, "vendor/GLM-5.3-Flash") {
		t.Fatalf("positive verdicts were lost: %#v", provider)
	}

	// The read path must not re-derive "tested" from ConnectionTestPassed;
	// the dropped model stays unknown and probe-eligible.
	normalized := app.GetMaclawLLMProviders().Providers[0]
	if containsStringFold(normalized.VisionTestedModels, "vendor/deepseek-v4-flash") {
		t.Fatalf("read normalization re-added the dropped negative: %#v", normalized.VisionTestedModels)
	}
	sees, known, probe := corelib.ProviderVisionDecision(normalized, "vendor/deepseek-v4-flash")
	if sees || known || !probe {
		t.Fatalf("decision = sees:%v known:%v probe:%v, want unknown/probe", sees, known, probe)
	}
	if got := providerVisionTestStatus(normalized, "vendor/deepseek-v4-flash"); got != "untested" {
		t.Fatalf("status = %q, want untested", got)
	}
}
