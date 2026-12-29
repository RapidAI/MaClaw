package corelib

import "testing"

func TestProviderSupportsVisionForModelHonorsOverride(t *testing.T) {
	off := MaclawLLMProvider{
		Model:          "m",
		VisionModels:   []string{"m"},
		SupportsVision: true,
		VisionByModel:  []ModelVision{{Model: "m", Override: "off"}},
	}
	if ProviderSupportsVisionForModel(off, "m") {
		t.Fatal("explicit off override must win over probed positive history")
	}
	if sees, known, probe := ProviderVisionDecision(off, "m"); sees || !known || probe {
		t.Fatalf("off decision = sees:%v known:%v probe:%v, want known negative", sees, known, probe)
	}

	on := MaclawLLMProvider{
		Model:              "m",
		VisionTestedModels: []string{"m"},
		VisionByModel:      []ModelVision{{Model: "m", Override: "on"}},
	}
	if !ProviderSupportsVisionForModel(on, "m") {
		t.Fatal("explicit on override must enable vision for the model")
	}
	if sees, known, probe := ProviderVisionDecision(on, "m"); !sees || !known || probe {
		t.Fatalf("on decision = sees:%v known:%v probe:%v, want known positive", sees, known, probe)
	}

	auto := MaclawLLMProvider{
		Model:         "m",
		VisionByModel: []ModelVision{{Model: "m", Override: "auto"}},
	}
	if ProviderSupportsVisionForModel(auto, "m") {
		t.Fatal("auto override must not force vision on")
	}
}
