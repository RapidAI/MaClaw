package corelib

import "testing"

// TestLocalQwen4AutoTranslatesEveryOffSpelling pins the translation of a
// "no thinking" request into the field the vLLM Qwen template reads.
//
// The template reads chat_template_kwargs.enable_thinking and ignores a
// top-level enable_thinking it does not know. A caller that says "no
// thinking" through thinking.type, reasoning.effort or reasoning_effort
// therefore still gets a trace back, glued to the answer.
func TestLocalQwen4AutoTranslatesEveryOffSpelling(t *testing.T) {
	cfg := MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Model:        "looped-qwen4-35b-uncensored",
		ProviderName: "qwen4",
	}
	cases := map[string]map[string]interface{}{
		"thinking.type":    {"thinking": map[string]interface{}{"type": "disabled"}},
		"reasoning.effort": {"reasoning": map[string]interface{}{"effort": "none"}},
		"reasoning_effort": {"reasoning_effort": "none"},
		"enable_thinking":  {"enable_thinking": false},
	}
	for name, body := range cases {
		ApplyReasoningControls(cfg, body, ReasoningAPIChat)
		if body["enable_thinking"] != false {
			t.Errorf("%s: enable_thinking = %#v", name, body["enable_thinking"])
		}
		kwargs, _ := body["chat_template_kwargs"].(map[string]interface{})
		if kwargs["enable_thinking"] != false {
			t.Errorf("%s: kwargs = %#v", name, body["chat_template_kwargs"])
		}
	}
}

// TestLocalQwen4AutoReplacesUnwritableKwargs pins that a kwargs value the
// template cannot read is replaced instead of silently leaving the switch
// undelivered.
func TestLocalQwen4AutoReplacesUnwritableKwargs(t *testing.T) {
	cfg := MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Model:        "looped-qwen4-35b-uncensored",
		ProviderName: "qwen4",
	}
	body := map[string]interface{}{"chat_template_kwargs": "caller"}
	ApplyReasoningControls(cfg, body, ReasoningAPIChat)
	kwargs, ok := body["chat_template_kwargs"].(map[string]interface{})
	if !ok {
		t.Fatalf("kwargs = %#v", body["chat_template_kwargs"])
	}
	if kwargs["enable_thinking"] != false {
		t.Fatalf("kwargs = %#v", body["chat_template_kwargs"])
	}
}

// TestQwen4ModelClassification pins what a model id says about Qwen4.
func TestQwen4ModelClassification(t *testing.T) {
	generations := []string{
		"qwen4", "Qwen4-Max-Preview", "qwen-4-max", "looped-qwen4-35b-uncensored",
		"Qwen/Qwen4-35B", "qwen4-4b", "qwen-4.5", "qwen_4-35b",
	}
	sizes := []string{"qwen4b", "qwen-4b", "qwen-40b", "qwen40b", "qwen-4b-instruct"}
	for _, id := range generations {
		if got := classifyQwen4(id); got != qwen4Generation {
			t.Errorf("classifyQwen4(%q) = %v, want generation", id, got)
		}
	}
	for _, id := range sizes {
		if got := classifyQwen4(id); got != qwen4Size {
			t.Errorf("classifyQwen4(%q) = %v, want size", id, got)
		}
	}
	for _, id := range []string{"", "qwen3-32b", "qwen2.5-14b", "qwen-14b"} {
		if got := classifyQwen4(id); got != qwen4Absent {
			t.Errorf("classifyQwen4(%q) = %v, want absent", id, got)
		}
	}
}

// TestLocalQwen4AutoUsesTheProviderName pins that a provider registered as
// qwen4 counts for a short local model id, and that an id naming another
// generation or a size still wins.
func TestLocalQwen4AutoUsesTheProviderName(t *testing.T) {
	base := MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		ProviderName: "qwen4",
	}
	short := base
	short.Model = "my-local-model"
	if !localQwen4AutoAnswersWithoutThink(short) {
		t.Fatal("provider named qwen4 with a short model id does not turn thinking off")
	}
	other := base
	other.Model = "qwen2.5-instruct"
	if localQwen4AutoAnswersWithoutThink(other) {
		t.Fatal("provider named qwen4 changed qwen2.5")
	}
	third := base
	third.Model = "qwen3-32b"
	if localQwen4AutoAnswersWithoutThink(third) {
		t.Fatal("provider named qwen4 changed qwen3")
	}
	size := base
	size.Model = "qwen-4b"
	if localQwen4AutoAnswersWithoutThink(size) {
		t.Fatal("provider named qwen4 changed a size name")
	}
}
