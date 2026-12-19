package guiapp

import (
	"encoding/json"
	"testing"
)

func TestSemanticOfficeWriteInvocationArgsUnwrapsStringifiedImages(t *testing.T) {
	args := map[string]interface{}{
		"path": "deck.pptx",
		"slides": []interface{}{
			map[string]interface{}{
				"title":  "t",
				"images": `[{"path":"a.png"}]`,
			},
		},
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out := semanticOfficeWriteInvocationArgs(string(raw))
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	slide := parsed["slides"].([]interface{})[0].(map[string]interface{})
	images, ok := slide["images"].([]interface{})
	if !ok || len(images) != 1 {
		t.Fatalf("stringified images not unwrapped: %#v", slide["images"])
	}
	image, ok := images[0].(map[string]interface{})
	if !ok || image["path"] != "a.png" {
		t.Fatalf("image object not preserved: %#v", images[0])
	}
}

func TestSemanticOfficeWriteInvocationArgsUnwrapsStringifiedImageObjects(t *testing.T) {
	args := map[string]interface{}{
		"path": "deck.pptx",
		"slides": []interface{}{
			map[string]interface{}{
				"title":  "t",
				"images": []interface{}{`{"path":"b.png"}`},
			},
		},
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out := semanticOfficeWriteInvocationArgs(string(raw))
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatal(err)
	}
	slide := parsed["slides"].([]interface{})[0].(map[string]interface{})
	images, ok := slide["images"].([]interface{})
	if !ok || len(images) != 1 {
		t.Fatalf("image array lost: %#v", slide["images"])
	}
	image, ok := images[0].(map[string]interface{})
	if !ok || image["path"] != "b.png" {
		t.Fatalf("stringified image object not unwrapped: %#v", images[0])
	}
}
