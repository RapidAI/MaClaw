package corelib

import "testing"

func TestForwardCompatMediaFlatteningIgnoresBlocksSanitizerDrops(t *testing.T) {
	cfg := MaclawLLMConfig{URL: "https://api.deepseek.com/v1", Model: "deepseek-v4-flash"}
	body := map[string]interface{}{
		"model": "deepseek-v4-flash",
		"messages": []interface{}{map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "text", "text": "hello"},
				map[string]interface{}{"image_url": map[string]interface{}{"url": "data:image/png;base64,AAAA"}},
				map[string]interface{}{"type": "image_url"},
			},
		}},
	}
	sanitizeOpenAICompatForwardBody(cfg, body)
	msgs := body["messages"].([]interface{})
	content := msgs[0].(map[string]interface{})["content"]
	if got, ok := content.(string); !ok || got != "hello" {
		t.Fatalf("forward content = %#v, want flattened text-only %q", content, "hello")
	}
}
