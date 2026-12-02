package toolargs

import (
	"strings"
	"testing"
)

func TestIntShapes(t *testing.T) {
	args := map[string]interface{}{
		"f":    float64(7),
		"s":    "42",
		"sf":   "4.9",
		"arr":  []interface{}{"12"},
		"bad":  "abc",
		"scan": "12abc",
	}
	if Int(args, "f", 0) != 7 || Int(args, "s", 0) != 42 || Int(args, "sf", 0) != 4 {
		t.Fatal("basic shapes")
	}
	if Int(args, "arr", 0) != 12 {
		t.Fatal("array unwrap")
	}
	if Int(args, "bad", 5) != 5 {
		t.Fatal("fallback")
	}
	// Sscanf tail-tolerant parse matches the executor's historical behavior.
	if Int(args, "scan", 0) != 12 {
		t.Fatal("prefix-number scan")
	}
}

func TestStringSliceCJKAndDedup(t *testing.T) {
	got := StringSlice("alpha, beta；gamma、delta\nalpha")
	if strings.Join(got, "|") != "alpha|beta|gamma|delta" {
		t.Fatalf("CJK split/dedup: %v", got)
	}
}

func TestBoolTokens(t *testing.T) {
	if v, ok := BoolToken("Enabled"); !ok || !v {
		t.Fatal("enabled")
	}
	if v, ok := BoolToken("optional"); !ok || v {
		t.Fatal("optional means false-ish but valid")
	}
	if _, ok := BoolToken("maybe"); ok {
		t.Fatal("unknown token")
	}
}

func TestFirstStringUnwrapsArrays(t *testing.T) {
	if got := FirstString(map[string]interface{}{"k": []interface{}{"  ", "v"}}, "k"); got != "v" {
		t.Fatalf("array unwrap: %q", got)
	}
}
