package corelib

import "testing"

func TestQwenChatTemplatePrefillsThink(t *testing.T) {
	local := MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Model:        "looped-qwen4-35b-uncensored",
		ProviderName: "qwen4",
	}
	if !QwenChatTemplatePrefillsThink(local) {
		t.Fatal("local qwen4 auto does not prefill")
	}
	enabled := local
	enabled.ThinkingMode = "enabled"
	if !QwenChatTemplatePrefillsThink(enabled) {
		t.Fatal("local qwen4 enabled does not prefill")
	}
	disabled := local
	disabled.ThinkingMode = "disabled"
	if QwenChatTemplatePrefillsThink(disabled) {
		t.Fatal("local qwen4 disabled still prefills")
	}

	qwen2 := local
	qwen2.Model = "qwen2.5-instruct"
	if QwenChatTemplatePrefillsThink(qwen2) {
		t.Fatal("local qwen2.5 prefills")
	}
	qwen2.ProviderName = "qwen4"
	if QwenChatTemplatePrefillsThink(qwen2) {
		t.Fatal("provider name qwen4 made qwen2.5 prefill")
	}

	official := MaclawLLMConfig{
		URL:   "https://dashscope.aliyuncs.com/compatible-mode/v1",
		Model: "qwen-plus",
	}
	if QwenChatTemplatePrefillsThink(official) {
		t.Fatal("official auto prefills")
	}
	official.ThinkingMode = "enabled"
	if !QwenChatTemplatePrefillsThink(official) {
		t.Fatal("official enabled does not prefill")
	}
	official.ThinkingMode = "disabled"
	if QwenChatTemplatePrefillsThink(official) {
		t.Fatal("official disabled prefills")
	}
}

func TestLocalQwenMergesTemplateThinkingIntoCallerKwargs(t *testing.T) {
	cfg := MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Model:        "looped-qwen4-35b-uncensored",
		ProviderName: "qwen4",
		ThinkingMode: "enabled",
	}
	body := map[string]interface{}{
		"chat_template_kwargs": map[string]interface{}{"foo": "bar"},
	}
	ApplyReasoningControls(cfg, body, ReasoningAPIChat)
	if body["enable_thinking"] != true {
		t.Fatalf("enable_thinking = %#v", body["enable_thinking"])
	}
	kwargs, _ := body["chat_template_kwargs"].(map[string]interface{})
	if kwargs["foo"] != "bar" || kwargs["enable_thinking"] != true {
		t.Fatalf("kwargs = %#v", body["chat_template_kwargs"])
	}

	cfg.ThinkingMode = "disabled"
	off := map[string]interface{}{}
	ApplyReasoningControls(cfg, off, ReasoningAPIChat)
	if off["enable_thinking"] != false {
		t.Fatalf("disabled enable_thinking = %#v", off["enable_thinking"])
	}
	offKw, _ := off["chat_template_kwargs"].(map[string]interface{})
	if offKw["enable_thinking"] != false {
		t.Fatalf("disabled kwargs = %#v", off["chat_template_kwargs"])
	}

	kept := map[string]interface{}{"chat_template_kwargs": "caller"}
	ApplyReasoningControls(cfg, kept, ReasoningAPIChat)
	if kept["chat_template_kwargs"] != "caller" || kept["enable_thinking"] != false {
		t.Fatalf("unexpected kwargs shape = %#v", kept)
	}

	official := map[string]interface{}{}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:          "https://dashscope.aliyuncs.com/compatible-mode/v1",
		Model:        "qwen3",
		ThinkingMode: "enabled",
	}, official, ReasoningAPIChat)
	if official["enable_thinking"] != true {
		t.Fatalf("dashscope enable_thinking = %#v", official["enable_thinking"])
	}
	if _, ok := official["chat_template_kwargs"]; ok {
		t.Fatalf("dashscope gained kwargs %#v", official["chat_template_kwargs"])
	}
}
