package main

import "testing"

func TestDesktopStepKeyIsRunScoped(t *testing.T) {
	a := desktopStepKey("run-a", "call_0")
	b := desktopStepKey("run-b", "call_0")
	if a == "" || a == b {
		t.Fatalf("same tool_call_id in two runs must not share a journal key: %q %q", a, b)
	}
	if desktopStepKey("run-a", "call_1") == a {
		t.Fatal("two calls in one run share a key")
	}
	if desktopStepKey("run-a", "") != "" {
		t.Fatal("no call id must not journal")
	}
	if desktopStepKey("", "call_9") != "call_9" {
		t.Fatal("no run id keeps the call id")
	}
}

func TestDesktopSemanticStepKeyIgnoresCallIDAndMapOrder(t *testing.T) {
	argsA := map[string]any{"action": "install", "packages": []any{"curl"}}
	argsB := map[string]any{"packages": []any{"curl"}, "action": "install"}
	a := desktopSemanticStepKey("run-a", "install", argsA)
	b := desktopSemanticStepKey("run-a", "install", argsB)
	if a == "" || a != b {
		t.Fatalf("canonical args must produce one key: %q %q", a, b)
	}
	if got := desktopSemanticStepKey("run-b", "install", argsA); got == a {
		t.Fatal("semantic key is not run scoped")
	}
	if got := desktopSemanticStepKey("run-a", "install", map[string]any{"action": "install", "packages": []any{"git"}}); got == a {
		t.Fatal("semantic key does not include arguments")
	}
	if desktopSemanticStepKey("", "install", argsA) != "" || desktopSemanticStepKey("run-a", "", argsA) != "" || desktopSemanticStepKey("run-a", "install", nil) != "" {
		t.Fatal("incomplete semantic identity must not journal")
	}
}
