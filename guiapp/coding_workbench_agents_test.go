package guiapp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLoadCodingWorkbenchProjectInstructionsShortVerbatim(t *testing.T) {
	dir := t.TempDir()
	body := "# Project Rules\n\nAlways run `go test ./...` before committing.\nUse snake_case for filenames."
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	content, sources := loadCodingWorkbenchProjectInstructions(dir)
	if len(sources) != 1 || sources[0] != "AGENTS.md" {
		t.Fatalf("sources = %v, want [AGENTS.md]", sources)
	}
	if !strings.Contains(content, "Always run `go test ./...` before committing.") {
		t.Fatalf("short AGENTS.md should be included verbatim, got:\n%s", content)
	}
	if strings.Contains(content, "长指令文件已按需索引") {
		t.Fatalf("short AGENTS.md should not use progressive index wrapper:\n%s", content)
	}
}

func TestLoadCodingWorkbenchProjectInstructionsLargeFileOver256KBIndexed(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("# Workspace Handbook\n\n")
	b.WriteString("Top rule: never push directly to main.\n\n")
	b.WriteString("```bash\n# not a markdown heading inside code fence\necho hello\n```\n\n")
	for i := 1; i <= 140; i++ {
		b.WriteString(fmt.Sprintf("## Module %03d Rules\n\n", i))
		b.WriteString(strings.Repeat(fmt.Sprintf("Rule detail for module %03d explaining invariants and test expectations. ", i), 35))
		b.WriteString("\n\n")
	}
	b.WriteString("## Skydive ASR Precondition\n\n")
	b.WriteString("When editing skydive_asr.go, ensureSkydiveASR owns its ASR precondition and downloads with a real context deadline.\n")

	raw := b.String()
	if len(raw) <= 256*1024 {
		t.Fatalf("fixture should exceed legacy 256KB limit, got %d bytes", len(raw))
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	content, sources := loadCodingWorkbenchProjectInstructions(dir)
	if len(sources) != 1 || sources[0] != "AGENTS.md" {
		t.Fatalf("sources = %v, want [AGENTS.md]", sources)
	}
	if content == "" {
		t.Fatal("large (>256KB) AGENTS.md must not be skipped")
	}
	if got := utf8.RuneCountInString(content); got > codingWorkbenchProjectInstructionsMaxRunes {
		t.Fatalf("rendered runes = %d, exceeds budget %d", got, codingWorkbenchProjectInstructionsMaxRunes)
	}
	if !strings.Contains(content, "Top rule: never push directly to main.") {
		t.Fatalf("expected head excerpt in progressive view:\n%s", content)
	}
	if !strings.Contains(content, "章节索引") || !strings.Contains(content, "read_file") || !strings.Contains(content, "ripgrep") {
		t.Fatalf("expected section index and on-demand retrieval guidance:\n%s", content)
	}
	if strings.Contains(content, "not a markdown heading inside code fence") && strings.Contains(content, "- not a markdown heading inside code fence") {
		t.Fatalf("fenced code comment must not be indexed as a section:\n%s", content)
	}
	if !strings.Contains(content, "Module 001 Rules (L") {
		t.Fatalf("expected line-numbered TOC entry for Module 001:\n%s", content)
	}
	if !strings.Contains(content, "其余") {
		t.Fatalf("expected overflow note for unexpanded sections on 140+ section doc:\n%s", content)
	}

	// Task-aware recall should surface the tail section about skydive_asr.go
	// even though it sits past byte 300KB.
	taskContent, taskSources := renderCodingWorkbenchProjectInstructionsForTask(dir, "修复 guiapp/skydive_asr.go 的 ASR 下载超时问题")
	if len(taskSources) != 1 || taskSources[0] != "AGENTS.md" {
		t.Fatalf("taskSources = %v, want [AGENTS.md]", taskSources)
	}
	if got := utf8.RuneCountInString(taskContent); got > codingWorkbenchTaskProjectInstructionsMaxRunes {
		t.Fatalf("task rendered runes = %d, exceeds budget %d", got, codingWorkbenchTaskProjectInstructionsMaxRunes)
	}
	if !strings.Contains(taskContent, "Skydive ASR Precondition") || !strings.Contains(taskContent, "ensureSkydiveASR owns its ASR precondition") {
		t.Fatalf("expected task-relevant tail section to be recalled inline:\n%s", taskContent)
	}
	if strings.Contains(taskContent, "##### Workspace Handbook (L1-") {
		t.Fatalf("root # container heading must not steal task recall from child ## section:\n%s", taskContent)
	}
}

func TestParseAgentMarkdownSectionsIgnoresCodeFencesAndComputesRanges(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(`
# Root
intro
~~~sh
## Fake Heading Inside Tilde Fence
~~~
## Alpha
a1
### Alpha Sub
a2
## Beta
b1
`), "\n")

	secs := parseAgentMarkdownSections(lines)
	if len(secs) != 4 {
		t.Fatalf("len(secs) = %d, want 4: %+v", len(secs), secs)
	}
	if secs[0].Title != "Root" || secs[0].StartLine != 1 || secs[0].EndLine != len(lines) {
		t.Fatalf("unexpected Root section: %+v", secs[0])
	}
	if secs[1].Title != "Alpha" || secs[1].StartLine != 6 || secs[1].EndLine != 9 {
		t.Fatalf("unexpected Alpha section (should span Alpha Sub): %+v", secs[1])
	}
	if secs[2].Title != "Alpha Sub" || secs[2].StartLine != 8 || secs[2].EndLine != 9 {
		t.Fatalf("unexpected Alpha Sub section: %+v", secs[2])
	}
	if secs[3].Title != "Beta" || secs[3].StartLine != 10 || secs[3].EndLine != 11 {
		t.Fatalf("unexpected Beta section: %+v", secs[3])
	}
}

func TestProjectInstructionsDedicatedChannelNotClippedTo160Runes(t *testing.T) {
	dir := t.TempDir()
	ruleTail := "TAIL_INVARIANT_MARKER_MUST_SURVIVE_PROMPT_CHANNEL"
	body := "# Build Rules\n\n" + strings.Repeat("Rule line with important project conventions. ", 12) + "\n" + ruleTail
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	content, sources := loadCodingWorkbenchProjectInstructions(dir)
	formatted := formatProjectInstructionsForContext(content, sources)
	prevOutputs := []string{
		"Session continuity: this is turn 2.",
		formatted,
	}

	// Must be removed from 160-rune bullet lists.
	if bullets := codingPrevOutputsForBullets(prevOutputs); len(bullets) != 1 || strings.Contains(bullets[0], "Project instructions") {
		t.Fatalf("codingPrevOutputsForBullets did not drop project instructions: %#v", bullets)
	}
	if opBullets := codingPrevOutputsForOperationalBullets(prevOutputs); len(opBullets) != 1 || strings.Contains(opBullets[0], "Project instructions") {
		t.Fatalf("codingPrevOutputsForOperationalBullets did not drop project instructions: %#v", opBullets)
	}

	// Must be appended in full via the dedicated channel.
	msg := appendCodingPriorDeliverableWithContext("请执行编码任务", dir, "build rules", prevOutputs)
	if !strings.Contains(msg, "## 项目指令") || !strings.Contains(msg, ruleTail) {
		t.Fatalf("expected full project instructions beyond 160 runes in prompt, got:\n%s", msg)
	}
}

func TestLoadCodingWorkbenchProjectInstructionsPlainTextWithoutHeadings(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	for i := 1; i <= 200; i++ {
		b.WriteString(fmt.Sprintf("Plain rule line %03d: keep functions small and well tested.\n", i))
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	content, _ := loadCodingWorkbenchProjectInstructions(dir)
	if !strings.Contains(content, "未展开范围：L") || !strings.Contains(content, "read_file") {
		t.Fatalf("expected unexpanded line range notice for headingless long file:\n%s", content)
	}
	if got := utf8.RuneCountInString(content); got > codingWorkbenchProjectInstructionsMaxRunes {
		t.Fatalf("rendered runes = %d, exceeds budget %d", got, codingWorkbenchProjectInstructionsMaxRunes)
	}
}
