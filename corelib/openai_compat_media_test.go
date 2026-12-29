package corelib

import "testing"

func TestOpenAICompatMediaPredicateMatchesSanitizerRetention(t *testing.T) {
	clientKept := []map[string]interface{}{
		{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64,AAAA"}},
		{"type": "image_url", "image_url": "https://example.test/a.png"},
		{"type": "input_image", "image_url": map[string]interface{}{"url": "https://example.test/a.png"}},
		{"type": "image_url", "image_url": map[string]interface{}{"detail": "high"}},
		{"type": "image", "source": map[string]interface{}{"type": "base64", "data": "AAAA"}},
		{"type": "image", "source": map[string]interface{}{"type": "url", "url": "https://example.test/a.png"}},
		{"type": "image", "source": map[string]interface{}{"type": " base64 ", "media_type": " image/png ", "data": " AAAA "}},
		{"type": "input_audio", "input_audio": map[string]interface{}{"data": "AAAA", "format": "wav"}},
		{"type": "file", "file": map[string]interface{}{"file_id": "file-1"}},
		{"type": "input_file", "file": map[string]interface{}{"filename": "a.pdf"}},
		{"type": "input_file", "file_id": "file-1"},
	}
	for _, block := range clientKept {
		if !OpenAICompatContentBlockIsMedia(block) {
			t.Fatalf("client media block not kept: %#v", block)
		}
	}
	clientDropped := []map[string]interface{}{
		{"image_url": map[string]interface{}{"url": "https://example.test/a.png"}},          // missing type
		{"type": "IMAGE_URL", "image_url": map[string]interface{}{"url": "https://x.test"}}, // case-sensitive sanitizer
		{"type": "image_url"}, // no payload
		{"type": "image_url", "image_url": map[string]interface{}{}},
		{"type": "image", "source": map[string]interface{}{"type": "base64"}}, // no data
		{"type": "image", "source": map[string]interface{}{"type": "base64", "data": "   "}},
		{"type": "image", "source": map[string]interface{}{"type": "url", "url": "   "}},
		{"type": "input_audio", "input_audio": map[string]interface{}{}},
		{"type": "file", "file": map[string]interface{}{}},
		{"type": "file"},
		{"type": "text", "text": "hi"},
		{"type": "thinking", "thinking": "trace"},
	}
	for _, block := range clientDropped {
		if OpenAICompatContentBlockIsMedia(block) {
			t.Fatalf("client block should not be treated as kept media: %#v", block)
		}
	}

	if !OpenAICompatForwardContentBlockIsMedia(map[string]interface{}{
		"type": "image_url", "image_url": map[string]interface{}{"url": "https://example.test/a.png"},
	}) {
		t.Fatal("forward image_url block not kept")
	}
	for _, block := range []map[string]interface{}{
		{"type": "input_image", "image_url": map[string]interface{}{"url": "https://x.test"}},
		{"type": "image", "source": map[string]interface{}{"type": "url", "url": "https://x.test"}},
		{"type": "input_file", "file": map[string]interface{}{"file_id": "file-1"}},
		{"image_url": map[string]interface{}{"url": "https://x.test"}},
		{"type": "image_url"},
	} {
		if OpenAICompatForwardContentBlockIsMedia(block) {
			t.Fatalf("forward block should not be treated as kept media: %#v", block)
		}
	}
}
