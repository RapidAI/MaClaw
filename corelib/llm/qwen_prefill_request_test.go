package llm

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestBuildOpenAIChatRequestBodyLocalQwenSetsTemplateThinking(t *testing.T) {
	messages := []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}
	local := corelib.MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Model:        "looped-qwen4-35b-uncensored",
		ProviderName: "qwen4",
	}
	if corelib.QwenChatTemplatePrefillsThink(local) {
		t.Fatal("local qwen4 auto still prefills")
	}
	auto := buildOpenAIChatRequestBody(local, messages, OpenAIChatRequestOptions{})
	if auto["enable_thinking"] != false || templateThinking(t, auto) != false {
		t.Fatalf("local auto body = enable %#v kwargs %#v", auto["enable_thinking"], auto["chat_template_kwargs"])
	}

	enabled := local
	enabled.ThinkingMode = "enabled"
	if corelib.QwenChatTemplatePrefillsThink(enabled) {
		t.Fatal("local qwen4 enabled still prefills")
	}
	on := buildOpenAIChatRequestBody(enabled, messages, OpenAIChatRequestOptions{})
	if on["enable_thinking"] != true || templateThinking(t, on) != true {
		t.Fatalf("enabled body = enable %#v kwargs %#v", on["enable_thinking"], on["chat_template_kwargs"])
	}

	disabled := local
	disabled.ThinkingMode = "disabled"
	if corelib.QwenChatTemplatePrefillsThink(disabled) {
		t.Fatal("disabled still prefills")
	}
	off := buildOpenAIChatRequestBody(disabled, messages, OpenAIChatRequestOptions{})
	if off["enable_thinking"] != false || templateThinking(t, off) != false {
		t.Fatalf("disabled body = enable %#v kwargs %#v", off["enable_thinking"], off["chat_template_kwargs"])
	}

	effort := local
	effort.ReasoningEffort = "high"
	if corelib.QwenChatTemplatePrefillsThink(effort) {
		t.Fatal("local qwen4 auto effort still prefills")
	}
	withEffort := buildOpenAIChatRequestBody(effort, messages, OpenAIChatRequestOptions{})
	if withEffort["enable_thinking"] != true || templateThinking(t, withEffort) != true {
		t.Fatalf("auto effort body = enable %#v kwargs %#v", withEffort["enable_thinking"], withEffort["chat_template_kwargs"])
	}

	qwen3 := local
	qwen3.Model = "qwen3-32b"
	qwen3.ProviderName = "qwen"
	if !corelib.QwenChatTemplatePrefillsThink(qwen3) {
		t.Fatal("local qwen3 auto does not prefill")
	}
	qwen3Body := buildOpenAIChatRequestBody(qwen3, messages, OpenAIChatRequestOptions{})
	if _, ok := qwen3Body["enable_thinking"]; ok {
		t.Fatalf("qwen3 auto wrote enable_thinking %#v", qwen3Body["enable_thinking"])
	}
	if _, ok := qwen3Body["chat_template_kwargs"]; ok {
		t.Fatalf("qwen3 auto wrote chat_template_kwargs %#v", qwen3Body["chat_template_kwargs"])
	}

	qwen2 := local
	qwen2.Model = "qwen2.5-instruct"
	if corelib.QwenChatTemplatePrefillsThink(qwen2) {
		t.Fatal("qwen2.5 prefills")
	}
	qwen2Body := buildOpenAIChatRequestBody(qwen2, messages, OpenAIChatRequestOptions{})
	if _, ok := qwen2Body["enable_thinking"]; ok {
		t.Fatalf("provider name qwen4 changed qwen2.5: %#v", qwen2Body["enable_thinking"])
	}

	dash := corelib.MaclawLLMConfig{
		URL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Model: "qwen-plus",
	}
	if corelib.QwenChatTemplatePrefillsThink(dash) {
		t.Fatal("official auto prefills")
	}
	dash.ThinkingMode = "enabled"
	if !corelib.QwenChatTemplatePrefillsThink(dash) {
		t.Fatal("official enabled does not prefill")
	}
	official := buildOpenAIChatRequestBody(dash, messages, OpenAIChatRequestOptions{})
	if official["enable_thinking"] != true {
		t.Fatalf("official enabled = %#v", official["enable_thinking"])
	}
	if _, ok := official["chat_template_kwargs"]; ok {
		t.Fatalf("official enabled gained kwargs %#v", official["chat_template_kwargs"])
	}

	sized := local
	sized.Model = "qwen-4b"
	sizedBody := buildOpenAIChatRequestBody(sized, messages, OpenAIChatRequestOptions{})
	if _, ok := sizedBody["enable_thinking"]; ok {
		t.Fatalf("qwen-4b auto wrote enable_thinking %#v", sizedBody["enable_thinking"])
	}

	loneFalse := buildOpenAIChatRequestBody(local, messages, OpenAIChatRequestOptions{
		ExtraBody: map[string]interface{}{"enable_thinking": false},
	})
	if loneFalse["enable_thinking"] != false || templateThinking(t, loneFalse) != false {
		t.Fatalf("lone false body = enable %#v kwargs %#v", loneFalse["enable_thinking"], loneFalse["chat_template_kwargs"])
	}
}

func templateThinking(t *testing.T, body map[string]interface{}) bool {
	t.Helper()
	kwargs, ok := body["chat_template_kwargs"].(map[string]interface{})
	if !ok {
		t.Fatalf("chat_template_kwargs = %#v", body["chat_template_kwargs"])
	}
	on, ok := kwargs["enable_thinking"].(bool)
	if !ok {
		t.Fatalf("enable_thinking = %#v", kwargs["enable_thinking"])
	}
	return on
}
