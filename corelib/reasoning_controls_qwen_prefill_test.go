package corelib

import "testing"

func TestQwenChatTemplatePrefillsThink(t *testing.T) {
	local := MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Model:        "looped-qwen4-35b-uncensored",
		ProviderName: "qwen4",
	}
	if QwenChatTemplatePrefillsThink(local) {
		t.Fatal("local qwen4 auto still prefills")
	}
	enabled := local
	enabled.ThinkingMode = "enabled"
	if QwenChatTemplatePrefillsThink(enabled) {
		t.Fatal("local qwen4 enabled still prefills")
	}
	disabled := local
	disabled.ThinkingMode = "disabled"
	if QwenChatTemplatePrefillsThink(disabled) {
		t.Fatal("local qwen4 disabled still prefills")
	}
	qwen4Max := local
	qwen4Max.Model = "qwen4-max-preview"
	qwen4Max.ThinkingMode = "enabled"
	if QwenChatTemplatePrefillsThink(qwen4Max) {
		t.Fatal("qwen4-max still prefills through the qwen-max token")
	}

	qwen3 := local
	qwen3.Model = "qwen3-32b"
	qwen3.ProviderName = "qwen"
	if !QwenChatTemplatePrefillsThink(qwen3) {
		t.Fatal("local qwen3 auto does not prefill")
	}
	qwen3.ThinkingMode = "enabled"
	if !QwenChatTemplatePrefillsThink(qwen3) {
		t.Fatal("local qwen3 enabled does not prefill")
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
	officialQwen4 := official
	officialQwen4.Model = "qwen-4-max"
	officialQwen4.ThinkingMode = "enabled"
	if QwenChatTemplatePrefillsThink(officialQwen4) {
		t.Fatal("official qwen4 enabled still prefills")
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

	auto := map[string]interface{}{}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Model:        "looped-qwen4-35b-uncensored",
		ProviderName: "qwen4",
	}, auto, ReasoningAPIChat)
	if auto["enable_thinking"] != false {
		t.Fatalf("qwen4 auto enable_thinking = %#v", auto["enable_thinking"])
	}
	autoKw, _ := auto["chat_template_kwargs"].(map[string]interface{})
	if autoKw["enable_thinking"] != false {
		t.Fatalf("qwen4 auto kwargs = %#v", auto["chat_template_kwargs"])
	}

	effort := map[string]interface{}{}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:             "http://192.168.1.202:8100/v1",
		Model:           "looped-qwen4-35b-uncensored",
		ReasoningEffort: "high",
	}, effort, ReasoningAPIChat)
	if _, ok := effort["enable_thinking"]; ok {
		t.Fatalf("qwen4 auto effort stamped enable_thinking %#v", effort["enable_thinking"])
	}

	qwen3 := map[string]interface{}{}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:   "http://192.168.1.202:8100/v1",
		Model: "qwen3-32b",
	}, qwen3, ReasoningAPIChat)
	if _, ok := qwen3["enable_thinking"]; ok {
		t.Fatalf("qwen3 auto wrote enable_thinking %#v", qwen3["enable_thinking"])
	}

	named := map[string]interface{}{}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Model:        "qwen2.5-instruct",
		ProviderName: "qwen4",
	}, named, ReasoningAPIChat)
	if _, ok := named["enable_thinking"]; ok {
		t.Fatalf("provider name qwen4 changed qwen2.5: %#v", named)
	}

	dashAuto := map[string]interface{}{}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:   "https://dashscope.aliyuncs.com/compatible-mode/v1",
		Model: "qwen-4-max",
	}, dashAuto, ReasoningAPIChat)
	if _, ok := dashAuto["enable_thinking"]; ok {
		t.Fatalf("dashscope qwen4 auto wrote enable_thinking %#v", dashAuto["enable_thinking"])
	}
	if _, ok := dashAuto["chat_template_kwargs"]; ok {
		t.Fatalf("dashscope qwen4 auto gained kwargs %#v", dashAuto["chat_template_kwargs"])
	}

	keptOn := map[string]interface{}{"enable_thinking": true}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:   "http://192.168.1.202:8100/v1",
		Model: "looped-qwen4-35b-uncensored",
	}, keptOn, ReasoningAPIChat)
	if keptOn["enable_thinking"] != true {
		t.Fatalf("caller enable_thinking was overwritten: %#v", keptOn["enable_thinking"])
	}
	if _, ok := keptOn["chat_template_kwargs"]; ok {
		t.Fatalf("caller enable_thinking gained kwargs %#v", keptOn["chat_template_kwargs"])
	}

	loneFalse := map[string]interface{}{
		"enable_thinking":      false,
		"chat_template_kwargs": map[string]interface{}{"foo": "bar"},
	}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:   "http://192.168.1.202:8100/v1",
		Model: "looped-qwen4-35b-uncensored",
	}, loneFalse, ReasoningAPIChat)
	if loneFalse["enable_thinking"] != false {
		t.Fatalf("lone false enable_thinking = %#v", loneFalse["enable_thinking"])
	}
	loneKw, _ := loneFalse["chat_template_kwargs"].(map[string]interface{})
	if loneKw["foo"] != "bar" || loneKw["enable_thinking"] != false {
		t.Fatalf("lone false kwargs = %#v", loneFalse["chat_template_kwargs"])
	}

	keptKw := map[string]interface{}{
		"enable_thinking":      false,
		"chat_template_kwargs": map[string]interface{}{"enable_thinking": true},
	}
	ApplyReasoningControls(MaclawLLMConfig{
		URL:   "http://192.168.1.202:8100/v1",
		Model: "looped-qwen4-35b-uncensored",
	}, keptKw, ReasoningAPIChat)
	keptMap, _ := keptKw["chat_template_kwargs"].(map[string]interface{})
	if keptKw["enable_thinking"] != false || keptMap["enable_thinking"] != true {
		t.Fatalf("caller kwargs overwritten: %#v", keptKw)
	}
}

func TestQwen4ChatModelIgnoresParameterSize(t *testing.T) {
	yes := []string{
		"qwen4",
		"Qwen4-Max-Preview",
		"qwen-4-max",
		"looped-qwen4-35b-uncensored",
		"Qwen/Qwen4-35B",
		"qwen4-4b",
		"qwen-4.5",
	}
	no := []string{
		"",
		"qwen-4b",
		"qwen-4b-instruct",
		"qwen-40b",
		"qwen40b",
		"qwen3-4b",
		"qwen2.5-14b",
		"qwen-14b",
		"qwen3-32b",
	}
	for _, id := range yes {
		if !qwen4ChatModel(id) {
			t.Errorf("qwen4ChatModel(%q) = false", id)
		}
	}
	for _, id := range no {
		if qwen4ChatModel(id) {
			t.Errorf("qwen4ChatModel(%q) = true", id)
		}
	}

	local := MaclawLLMConfig{URL: "http://192.168.1.202:8100/v1", ProviderName: "qwen4"}
	for _, id := range []string{"qwen-4b", "qwen-40b", "qwen40b"} {
		cfg := local
		cfg.Model = id
		if QwenChatTemplatePrefillsThink(cfg) {
			t.Errorf("%s prefills", id)
		}
		body := map[string]interface{}{}
		ApplyReasoningControls(cfg, body, ReasoningAPIChat)
		if _, ok := body["enable_thinking"]; ok {
			t.Errorf("%s auto wrote enable_thinking %#v", id, body["enable_thinking"])
		}
	}
	qwen3 := local
	qwen3.Model = "qwen3-4b"
	qwen3.ProviderName = "qwen"
	if !QwenChatTemplatePrefillsThink(qwen3) {
		t.Fatal("qwen3-4b auto does not prefill")
	}
	body := map[string]interface{}{}
	ApplyReasoningControls(qwen3, body, ReasoningAPIChat)
	if _, ok := body["enable_thinking"]; ok {
		t.Fatalf("qwen3-4b auto wrote enable_thinking %#v", body["enable_thinking"])
	}

	qwen4 := MaclawLLMConfig{URL: "http://192.168.1.202:8100/v1", Model: "looped-qwen4-35b-uncensored"}
	noneOnly := map[string]interface{}{"reasoning_effort": "none"}
	ApplyReasoningControls(qwen4, noneOnly, ReasoningAPIChat)
	// reasoning_effort: none is a spelling the vLLM Qwen template does not
	// read: the template only looks at chat_template_kwargs.enable_thinking.
	// Leaving it untranslated sends the request with thinking still on, and
	// the trace comes back glued to the answer.
	noneKw, _ := noneOnly["chat_template_kwargs"].(map[string]interface{})
	if noneKw["enable_thinking"] != false {
		t.Fatalf("reasoning_effort none kwargs = %#v", noneOnly["chat_template_kwargs"])
	}
	mixed := map[string]interface{}{"enable_thinking": false, "reasoning_effort": "high"}
	ApplyReasoningControls(qwen4, mixed, ReasoningAPIChat)
	if _, ok := mixed["chat_template_kwargs"]; ok {
		t.Fatalf("effort high with a false flag gained kwargs %#v", mixed["chat_template_kwargs"])
	}
}
