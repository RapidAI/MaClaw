package llm

import (
	"encoding/json"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestCompatMediaFlatteningIgnoresBlocksSanitizerDrops(t *testing.T) {
	messages := []interface{}{map[string]interface{}{
		"role": "user",
		"content": []interface{}{
			map[string]interface{}{"type": "text", "text": "hello"},
			map[string]interface{}{"image_url": map[string]interface{}{"url": "data:image/png;base64,AAAA"}},
			map[string]interface{}{"type": "IMAGE_URL", "image_url": map[string]interface{}{"url": "data:image/png;base64,AAAA"}},
			map[string]interface{}{"type": "image_url"},
		},
	}}
	for _, cfg := range []corelib.MaclawLLMConfig{
		{URL: "https://api.deepseek.com/v1", Model: "deepseek-v4-flash"},
		{URL: "https://open.bigmodel.cn/api/paas/v4", Model: "glm-5.1", AgentType: "Kilo Code"},
	} {
		_, body, err := BuildOpenAIChatRequestData(cfg, messages, OpenAIChatRequestOptions{})
		if err != nil {
			t.Fatalf("BuildOpenAIChatRequestData(%+v): %v", cfg, err)
		}
		var req map[string]interface{}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("unmarshal body: %v", err)
		}
		msg := req["messages"].([]interface{})[0].(map[string]interface{})
		if got, ok := msg["content"].(string); !ok || got != "hello" {
			t.Fatalf("%+v content = %#v, want flattened text-only %q (no dropped-block array)", cfg, msg["content"], "hello")
		}
	}
}

func TestAnthropicImageSourceWhitespaceAgreesWithMediaPredicate(t *testing.T) {
	source := map[string]interface{}{"type": " base64 ", "media_type": " image/png ", "data": " AAAA "}
	if got := anthropicImageSourceToDataURL(source); got != "data:image/png;base64,AAAA" {
		t.Fatalf("anthropicImageSourceToDataURL = %q", got)
	}
	block := map[string]interface{}{"type": "image", "source": source}
	if !corelib.OpenAICompatContentBlockIsMedia(block) {
		t.Fatalf("padded anthropic image block lost media classification: %#v", block)
	}
	for _, dropped := range []map[string]interface{}{
		{"type": "base64", "data": "   "},
		{"type": "url", "url": "   "},
		{"type": " base64 ", "data": ""},
	} {
		if got := anthropicImageSourceToDataURL(dropped); got != "" {
			t.Fatalf("anthropicImageSourceToDataURL(%#v) = %q, want empty", dropped, got)
		}
		if corelib.OpenAICompatContentBlockIsMedia(map[string]interface{}{"type": "image", "source": dropped}) {
			t.Fatalf("dropped source treated as media: %#v", dropped)
		}
	}

	messages := []interface{}{map[string]interface{}{
		"role": "user",
		"content": []interface{}{
			map[string]interface{}{"type": "text", "text": "what color"},
			map[string]interface{}{"type": "image", "source": source},
		},
	}}
	cfg := corelib.MaclawLLMConfig{URL: "https://api.deepseek.com/v1", Model: "deepseek-v4-flash"}
	_, body, err := BuildOpenAIChatRequestData(cfg, messages, OpenAIChatRequestOptions{})
	if err != nil {
		t.Fatalf("BuildOpenAIChatRequestData: %v", err)
	}
	var req map[string]interface{}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	msg := req["messages"].([]interface{})[0].(map[string]interface{})
	blocks, ok := msg["content"].([]interface{})
	if !ok || len(blocks) != 2 {
		t.Fatalf("content = %#v, want kept media block array", msg["content"])
	}
	image, ok := blocks[1].(map[string]interface{})
	if !ok {
		t.Fatalf("second block = %#v", blocks[1])
	}
	imageURL, _ := image["image_url"].(map[string]interface{})
	if image["type"] != "image_url" || imageURL["url"] != "data:image/png;base64,AAAA" {
		t.Fatalf("normalized image block = %#v", image)
	}
}
