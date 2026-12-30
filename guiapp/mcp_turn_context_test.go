package guiapp

import (
	"errors"
	"strings"
	"testing"
)

func TestBuildMCPResourceTurnContextBudgetAndFallback(t *testing.T) {
	refs := []AIAssistantMCPResourceRef{
		{ServerID: "srv1", ServerName: "Docs", URI: "file:///a.md", Name: "Spec", MIMEType: "text/markdown"},
		// Duplicate should be skipped.
		{ServerID: "srv1", ServerName: "Docs", URI: "file:///a.md", Name: "Spec"},
		{ServerID: "srv2", ServerName: "DB", URI: "db://schema", Name: "Schema"},
	}
	calls := 0
	out := buildMCPResourceTurnContextWithReader(refs, func(ref AIAssistantMCPResourceRef) (MCPResourceReadResult, error) {
		calls++
		if ref.ServerID == "srv2" {
			return MCPResourceReadResult{}, errors.New("connection refused")
		}
		return MCPResourceReadResult{
			ServerID: ref.ServerID,
			URI:      ref.URI,
			Text:     strings.Repeat("a", 500),
		}, nil
	}, 200)

	if calls != 2 {
		t.Fatalf("expected 2 unique reads, got %d", calls)
	}
	if !strings.Contains(out, "MCP Resource: Docs / Spec") {
		t.Fatalf("missing Docs / Spec header: %q", out)
	}
	if strings.Count(out, "...[truncated]") != 1 || strings.Contains(out, "...(truncated)") {
		t.Fatalf("expected exactly one canonical truncation marker, got: %q", out)
	}
	if !strings.Contains(out, "failed to read MCP resource: connection refused") {
		t.Fatalf("expected graceful error note for srv2: %q", out)
	}
}
