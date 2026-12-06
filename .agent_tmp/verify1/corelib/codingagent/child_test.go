package codingagent

import (
	"strings"
	"testing"
)

func TestParseChildSpawnArgsAcceptsOneAndMany(t *testing.T) {
	single, err := ParseChildSpawnArgs(`{"role":"reviewer","task":"核对需求覆盖","context":"背景"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(single) != 1 || single[0].Role != RoleReviewer || single[0].Task != "核对需求覆盖" || single[0].Context != "背景" {
		t.Fatalf("single = %#v", single)
	}
	batch, err := ParseChildSpawnArgs(`{"agents":[{"role":"explorer","task":"定位调用方"},{"task":"默认是 explorer"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 2 {
		t.Fatalf("batch = %#v", batch)
	}
	if batch[0].Role != RoleExplorer || batch[1].Role != RoleExplorer {
		t.Fatalf("batch roles = %#v", batch)
	}
}

func TestParseChildSpawnArgsRefusesWritingRoles(t *testing.T) {
	if _, err := ParseChildSpawnArgs(`{"role":"worker","task":"改文件"}`); err == nil {
		t.Fatal("worker must be refused by the shared contract")
	}
	if _, err := ParseChildSpawnArgs(`{"role":"wizard","task":"改文件"}`); err == nil {
		t.Fatal("an unknown role must be refused")
	}
	if _, err := ParseChildSpawnArgs(`{"role":"explorer"}`); err == nil {
		t.Fatal("a child without a task must be refused")
	}
	if _, err := ParseChildSpawnArgs(`{"agents":[]}`); err == nil {
		t.Fatal("an empty batch must be refused")
	}
}

func TestChildRoleCategoriesKeepExplorerShellFree(t *testing.T) {
	explorer := ChildRoleCategories(RoleExplorer)
	for _, category := range explorer {
		if category == CategoryShell {
			t.Fatal("an explorer must not reach the shell class")
		}
	}
	reviewer := ChildRoleCategories(RoleReviewer)
	found := false
	for _, category := range reviewer {
		if category == CategoryShell {
			found = true
		}
	}
	if !found {
		t.Fatal("a reviewer must reach the shell class")
	}
}

func TestChildToolPolicyUsesTheHostMapping(t *testing.T) {
	byCategory := map[ToolCategory][]string{
		CategoryRead:  {"read_file", "list_directory"},
		CategoryShell: {"bash"},
	}
	explorer := ChildToolPolicy(RoleExplorer, byCategory, map[string]bool{"ocr_recognize": true})
	if !explorer.Allows("read_file") || !explorer.Allows("list_directory") {
		t.Fatal("an explorer must read")
	}
	if explorer.Allows("bash") {
		t.Fatal("an explorer must not reach the shell class")
	}
	if !explorer.Allows("ocr_recognize") {
		t.Fatal("a host's extra tool must survive")
	}
	reviewer := ChildToolPolicy(RoleReviewer, byCategory, nil)
	if !reviewer.Allows("bash") {
		t.Fatal("a reviewer must reach the shell class")
	}
	// A class the host does not implement contributes nothing.
	empty := ChildToolPolicy(RoleReviewer, map[ToolCategory][]string{}, nil)
	if empty.Allows("bash") || empty.Allows("read_file") {
		t.Fatal("a host without a category must not gain its tools")
	}
}

func TestBoundChildSummaryCountsRunes(t *testing.T) {
	if got := BoundChildSummary("  hello  ", 100); got != "hello" {
		t.Fatalf("summary = %q", got)
	}
	if got := BoundChildSummary(strings.Repeat("界", 10), 4); len([]rune(got)) != 4 {
		t.Fatalf("summary = %q", got)
	}
}
