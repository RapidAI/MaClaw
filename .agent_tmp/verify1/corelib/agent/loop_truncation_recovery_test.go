package agent

import (
	"strings"
	"testing"
)

func TestBuildToolCallTruncationRecoveryKeepsEditWhole(t *testing.T) {
	tools := []map[string]interface{}{
		{"function": map[string]interface{}{"name": "edit_file"}},
		{"function": map[string]interface{}{"name": "edit_lines"}},
		{"function": map[string]interface{}{"name": "write_file"}},
		{"function": map[string]interface{}{"name": "bash"}},
	}

	edit := buildToolCallTruncationRecovery([]string{"edit_file"}, tools, "ship the parser")
	if strings.Contains(edit, "oversized") || strings.Contains(strings.ToLower(edit), "split") {
		t.Fatalf("edit recovery told the model to shrink or split: %q", edit)
	}
	if !strings.Contains(edit, "no content-length limit") || !strings.Contains(edit, "one complete JSON object") {
		t.Fatalf("edit recovery = %q", edit)
	}
	if !strings.Contains(edit, "ship the parser") {
		t.Fatalf("edit recovery dropped the goal: %q", edit)
	}

	lines := buildToolCallTruncationRecovery([]string{"edit_lines"}, tools, "")
	if strings.Contains(lines, "oversized") || !strings.Contains(lines, "no content-length limit") {
		t.Fatalf("edit_lines recovery = %q", lines)
	}

	write := buildToolCallTruncationRecovery([]string{"write_file"}, tools, "")
	if !strings.Contains(write, "Do not repeat the same oversized call") || !strings.Contains(write, "For write_file:") || !strings.Contains(write, "split into overwrite") {
		t.Fatalf("write_file recovery = %q", write)
	}

	mixed := buildToolCallTruncationRecovery([]string{"write_file", "edit_file"}, tools, "")
	if strings.Contains(mixed, "oversized") {
		t.Fatalf("mixed recovery called the edit oversized: %q", mixed)
	}
	if !strings.Contains(mixed, "For write_file:") || !strings.Contains(mixed, "For edit_file and edit_lines: there is no content-length limit") {
		t.Fatalf("mixed recovery = %q", mixed)
	}
}

func TestAppendTruncatedEditResendKeepsPartialWriteAndEdit(t *testing.T) {
	partial := "[system] saved.\nKeep each chunk under 3000 characters to avoid further truncation."
	writeOnly := AppendTruncatedEditResend(partial, []string{"write_file"})
	if writeOnly != partial {
		t.Fatalf("write-only partial changed: %q", writeOnly)
	}
	mixed := AppendTruncatedEditResend(partial, []string{"write_file", "edit_file"})
	if !strings.HasPrefix(mixed, partial) {
		t.Fatalf("partial write instruction was replaced: %q", mixed)
	}
	clause := strings.TrimPrefix(mixed, partial)
	if !strings.Contains(clause, "no content-length limit") || !strings.Contains(clause, "one complete JSON object") {
		t.Fatalf("edit clause = %q", clause)
	}
	if strings.Contains(strings.ToLower(clause), "split") || strings.Contains(clause, "oversized") || strings.Contains(clause, "3000") {
		t.Fatalf("edit clause changed the write policy or told the model to shrink: %q", clause)
	}
	lines := AppendTruncatedEditResend(partial, []string{"edit_lines"})
	if !strings.Contains(lines, "no content-length limit") {
		t.Fatalf("edit_lines clause missing: %q", lines)
	}
}
