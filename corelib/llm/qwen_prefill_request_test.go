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
	if !corelib.QwenChatTemplatePrefillsThink(local) {
		t.Fatal("local qwen4 auto does not prefill")
	}
	auto := buildOpenAIChatRequestBody(local, messages, OpenAIChatRequestOptions{})
	if _, ok := auto["enable_thinking"]; ok {
		t.Fatalf("local auto wrote enable_thinking %#v", auto["enable_thinking"])
	}
	if _, ok := auto["chat_template_kwargs"]; ok {
		t.Fatalf("local auto wrote chat_template_kwargs %#v", auto["chat_template_kwargs"])
	}

	enabled := local
	enabled.ThinkingMode = "enabled"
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
	if !corelib.QwenChatTemplatePrefillsThink(effort) {
		t.Fatal("local auto effort does not prefill")
	}
	withEffort := buildOpenAIChatRequestBody(effort, messages, OpenAIChatRequestOptions{})
	if withEffort["enable_thinking"] != true || templateThinking(t, withEffort) != true {
		t.Fatalf("auto effort body = enable %#v kwargs %#v", withEffort["enable_thinking"], withEffort["chat_template_kwargs"])
	}

	qwen2 := local
	qwen2.Model = "qwen2.5-instruct"
	if corelib.QwenChatTemplatePrefillsThink(qwen2) {
		t.Fatal("qwen2.5 prefills")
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
