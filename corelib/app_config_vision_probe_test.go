package corelib

import "testing"

func TestApplyVisionProbeImagesMigrationDropsOnlyNegativeVerdicts(t *testing.T) {
	cfg := AppConfig{
		MaclawLLMProviders: []MaclawLLMProvider{{
			ID:                   "codegen",
			Name:                 "CodeGen",
			URL:                  "https://codegen.example/api/v1",
			Model:                "vendor/deepseek-v4-flash",
			ConnectionTestPassed: true,
			VisionModels:         []string{"deepseek-flash", "vendor/GLM-5.3-Flash"},
			VisionTestedModels:   []string{"vendor/deepseek-v4-flash", "deepseek-flash", "vendor/GLM-5.3-Flash"},
		}},
	}
	if !ApplyVisionProbeImagesMigration(&cfg) {
		t.Fatal("first migration run must report a change")
	}
	if !cfg.VisionProbeImagesMigrated {
		t.Fatal("migration marker was not set")
	}
	provider := cfg.MaclawLLMProviders[0]
	for _, tested := range provider.VisionTestedModels {
		if tested == "vendor/deepseek-v4-flash" {
			t.Fatalf("negative verdict survived migration: %#v", provider.VisionTestedModels)
		}
	}
	for _, positive := range []string{"deepseek-flash", "vendor/GLM-5.3-Flash"} {
		found := false
		for _, tested := range provider.VisionTestedModels {
			if tested == positive {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("positive verdict %q dropped: %#v", positive, provider.VisionTestedModels)
		}
	}
	sees, known, probe := ProviderVisionDecision(provider, "vendor/deepseek-v4-flash")
	if sees || known || !probe {
		t.Fatalf("migrated model decision = sees:%v known:%v probe:%v, want unknown/probe", sees, known, probe)
	}
	if ApplyVisionProbeImagesMigration(&cfg) {
		t.Fatal("second migration run must be a no-op")
	}
}

func TestApplyVisionProbeImagesMigrationReopensConnectedLegacyProvider(t *testing.T) {
	// A provider whose only vision record was a negative verdict has an empty
	// VisionModels list. After the migration drops that stale negative both
	// lists are empty, so the legacy boolean must not lock the model as
	// unsupported: a connection-tested provider is probe-eligible again.
	cfg := AppConfig{
		MaclawLLMProviders: []MaclawLLMProvider{{
			ID:                   "p",
			Name:                 "P",
			URL:                  "https://example.test/v1",
			Model:                "text-model",
			ConnectionTestPassed: true,
			VisionTestedModels:   []string{"text-model"},
		}},
	}
	if !ApplyVisionProbeImagesMigration(&cfg) {
		t.Fatal("migration must run once")
	}
	provider := cfg.MaclawLLMProviders[0]
	if len(provider.VisionTestedModels) != 0 || len(provider.VisionModels) != 0 {
		t.Fatalf("stale negative survived migration: %#v", provider)
	}
	if got := ModelVisionOverride(provider, "text-model"); got != "auto" {
		t.Fatalf("dropped default negative override = %q, want auto probe-eligible row", got)
	}
	sees, known, probe := ProviderVisionDecision(provider, "text-model")
	if sees || known || !probe {
		t.Fatalf("decision after migration = sees:%v known:%v probe:%v, want probe-eligible", sees, known, probe)
	}
}

func TestApplyVisionProbeImagesMigrationNilSafe(t *testing.T) {
	if ApplyVisionProbeImagesMigration(nil) {
		t.Fatal("nil config must be a no-op")
	}
}
