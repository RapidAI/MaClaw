package agentservice

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestResolveLLMConfigUsesPerModelVisionDecision(t *testing.T) {
	base := corelib.MaclawLLMProvider{
		Name: "Local", URL: "https://llm.example/v1", Key: "k",
		Model: "m", Protocol: "openai",
		SupportsVision: false,
		VisionByModel:  []corelib.ModelVision{{Model: "m", Override: "on"}},
	}
	got, err := ResolveLLMConfig(corelib.AppConfig{
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProviders:       []corelib.MaclawLLMProvider{base},
	})
	if err != nil {
		t.Fatalf("ResolveLLMConfig: %v", err)
	}
	if !got.SupportsVision {
		t.Fatalf("override on was not applied to resolved config: %+v", got)
	}

	off := base
	off.SupportsVision = true
	off.VisionModels = []string{"m"}
	off.VisionTestedModels = []string{"m"}
	off.VisionByModel = []corelib.ModelVision{{Model: "m", Override: "off"}}
	got, err = ResolveLLMConfig(corelib.AppConfig{
		MaclawLLMCurrentProvider: "Local",
		MaclawLLMProviders:       []corelib.MaclawLLMProvider{off},
	})
	if err != nil {
		t.Fatalf("ResolveLLMConfig off: %v", err)
	}
	if got.SupportsVision {
		t.Fatalf("override off was not applied to resolved config: %+v", got)
	}
}

func TestMaterializeProviderByNameUsesPerModelVisionDecision(t *testing.T) {
	on := corelib.MaclawLLMProvider{
		Name: "Local", URL: "https://llm.example/v1", Key: "k", Model: "m",
		SupportsVision: false,
		VisionByModel:  []corelib.ModelVision{{Model: "m", Override: "on"}},
	}
	got, err := materializeProviderByName(corelib.AppConfig{MaclawLLMProviders: []corelib.MaclawLLMProvider{on}}, "Local")
	if err != nil {
		t.Fatalf("materializeProviderByName on: %v", err)
	}
	if !got.SupportsVision {
		t.Fatalf("override on was not applied: %+v", got)
	}
	off := corelib.MaclawLLMProvider{
		Name: "Local", URL: "https://llm.example/v1", Key: "k", Model: "m",
		SupportsVision: true, VisionModels: []string{"m"}, VisionTestedModels: []string{"m"},
		VisionByModel: []corelib.ModelVision{{Model: "m", Override: "off"}},
	}
	got, err = materializeProviderByName(corelib.AppConfig{MaclawLLMProviders: []corelib.MaclawLLMProvider{off}}, "Local")
	if err != nil {
		t.Fatalf("materializeProviderByName off: %v", err)
	}
	if got.SupportsVision {
		t.Fatalf("override off was not applied: %+v", got)
	}
}
