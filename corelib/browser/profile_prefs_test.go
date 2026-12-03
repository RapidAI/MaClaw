package browser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureManagedProfilePrefsMergesAndPreserves(t *testing.T) {
	dir := t.TempDir()
	def := filepath.Join(dir, "Default")
	if err := os.MkdirAll(def, 0o755); err != nil {
		t.Fatal(err)
	}
	existing := map[string]any{
		"homepage": "https://example.com",
		"protocol_handler": map[string]any{
			"excluded_schemes": map[string]any{"mailto": true},
		},
	}
	raw, _ := json.Marshal(existing)
	if err := os.WriteFile(filepath.Join(def, "Preferences"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	EnsureManagedProfilePrefs(dir)
	out, err := os.ReadFile(filepath.Join(def, "Preferences"))
	if err != nil {
		t.Fatal(err)
	}
	var prefs map[string]any
	if err := json.Unmarshal(out, &prefs); err != nil {
		t.Fatal(err)
	}
	if prefs["homepage"] != "https://example.com" {
		t.Fatalf("existing key lost: %v", prefs["homepage"])
	}
	handler := prefs["protocol_handler"].(map[string]any)
	excluded := handler["excluded_schemes"].(map[string]any)
	for _, scheme := range []string{"jdmobile", "openapp.jdmobile", "taobao", "alipay", "weixin", "intent"} {
		if blocked, _ := excluded[scheme].(bool); !blocked {
			t.Fatalf("scheme %q not excluded", scheme)
		}
	}
	if blocked, _ := excluded["mailto"].(bool); !blocked {
		t.Fatal("pre-existing exclusion lost")
	}
	before := len(out)
	EnsureManagedProfilePrefs(dir)
	after, _ := os.ReadFile(filepath.Join(def, "Preferences"))
	if len(after) != before {
		t.Fatal("second merge rewrote the file; not idempotent")
	}
}

func TestEnsureManagedProfilePrefsCreatesMissingFile(t *testing.T) {
	dir := t.TempDir()
	EnsureManagedProfilePrefs(dir)
	out, err := os.ReadFile(filepath.Join(dir, "Default", "Preferences"))
	if err != nil {
		t.Fatal(err)
	}
	var prefs map[string]any
	if err := json.Unmarshal(out, &prefs); err != nil {
		t.Fatal(err)
	}
	excluded := prefs["protocol_handler"].(map[string]any)["excluded_schemes"].(map[string]any)
	if len(excluded) != len(managedExcludedSchemes) {
		t.Fatalf("excluded count %d, want %d", len(excluded), len(managedExcludedSchemes))
	}
}
