package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestMaterializeProviderHonorsPerModelVisionOverride(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	on := corelib.MaclawLLMProvider{
		ID: "llmp_test", Name: "Local", URL: "https://llm.example/v1", Model: "m",
		SupportsVision: false,
		VisionByModel:  []corelib.ModelVision{{Model: "m", Override: "on"}},
	}
	if got := app.materializeMaclawLLMProvider(on); !got.SupportsVision {
		t.Fatalf("materialize provider lost override on: %+v", got)
	}
	if got := app.materializeMaclawLLMSelection(maclawLLMProfileAssistant, on, "m"); !got.SupportsVision {
		t.Fatalf("materialize selection lost override on: %+v", got)
	}

	off := corelib.MaclawLLMProvider{
		ID: "llmp_test", Name: "Local", URL: "https://llm.example/v1", Model: "m",
		SupportsVision: true,
		VisionModels:   []string{"m"}, VisionTestedModels: []string{"m"},
		VisionByModel: []corelib.ModelVision{{Model: "m", Override: "off"}},
	}
	if got := app.materializeMaclawLLMProvider(off); got.SupportsVision {
		t.Fatalf("materialize provider ignored override off: %+v", got)
	}
	if got := app.materializeMaclawLLMSelection(maclawLLMProfileAssistant, off, "m"); got.SupportsVision {
		t.Fatalf("materialize selection ignored override off: %+v", got)
	}
}

func TestNormalizeProviderSyncsLegacyVisionWithOverride(t *testing.T) {
	off := normalizeMaclawLLMProvider(corelib.MaclawLLMProvider{
		Model: "m", SupportsVision: true, VisionModels: []string{"m"},
		VisionByModel: []corelib.ModelVision{{Model: "m", Override: "off"}},
	})
	if off.SupportsVision {
		t.Fatalf("normalize kept legacy SupportsVision=true despite override off: %+v", off)
	}
	on := normalizeMaclawLLMProvider(corelib.MaclawLLMProvider{
		Model: "m", VisionByModel: []corelib.ModelVision{{Model: "m", Override: "on"}},
	})
	if !on.SupportsVision {
		t.Fatalf("normalize lost override on in legacy field: %+v", on)
	}
}
