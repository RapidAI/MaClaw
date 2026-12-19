package agent

import "testing"

func TestSanitizeConversationEntriesWithBaselineUnchangedSharesBaseline(t *testing.T) {
	baseline := []ConversationEntry{
		{ID: "a", Role: "user", Content: "hello"},
		{ID: "b", Role: "assistant", Content: "world"},
	}
	entries := append([]ConversationEntry(nil), baseline...)
	got := sanitizeConversationEntriesWithBaseline(entries, baseline, baseline)
	if len(got) != len(baseline) || &got[0] != &baseline[0] {
		t.Fatalf("unchanged transcript did not share the sanitized baseline: %#v", got)
	}

	// SQLite-loaded rows pass a nil raw baseline; the sanitized baseline is
	// the comparison baseline and must still take the no-map path.
	loaded := []ConversationEntry{{ID: "a", Role: "user", Content: "loaded"}}
	got = sanitizeConversationEntriesWithBaseline(loaded, nil, loaded)
	if len(got) != 1 || &got[0] != &loaded[0] {
		t.Fatal("nil raw baseline did not share the sanitized baseline")
	}

	// A rewritten entry must fall back to the comparison path, keep the
	// unchanged entry from the baseline, and return the new content.
	changed := append([]ConversationEntry(nil), baseline...)
	changed[1].Content = "changed"
	out := sanitizeConversationEntriesWithBaseline(changed, baseline, baseline)
	if len(out) != 2 || out[0].Content != "hello" || out[1].Content != "changed" {
		t.Fatalf("changed flush = %#v", out)
	}
	if &out[0] == &baseline[0] {
		t.Fatal("changed transcript reused the baseline slice")
	}
}

func TestSanitizeConversationEntriesWithBaselineEmptyIDFallsBack(t *testing.T) {
	entries := []ConversationEntry{{Role: "user", Content: "no id"}}
	got := sanitizeConversationEntriesWithBaseline(entries, entries, entries)
	if len(got) != 1 || got[0].Content != "no id" {
		t.Fatalf("empty-id fallback = %#v", got)
	}
}
