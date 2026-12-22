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

func TestProjectInstructionsChannelDiskAuthoritativeAndGoalContinuation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(path, []byte("# Rules\n\nAlways keep the disk rule marker.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// No ProjectInstructions entry in prevOutputs: still rendered from projectPath.
	if body := codingProjectInstructionsChannelBody(dir, "rules", nil); !strings.Contains(body, "Always keep the disk rule marker.") {
		t.Fatalf("expected disk instructions even without prevOutputs entry, got %q", body)
	}

	// Goal continuation tasks carry project rules without re-attaching prior deliverables.
	cb := &codingSubAgentCallbacks{
		task:     &TaskItem{Index: 1, Title: "[系统续接] 实现下一步", Description: "[系统续接] 实现下一步"},
		subagent: &CodingSubAgent{projectPath: dir},
		prevOutputs: []string{
			"Session continuity: this is turn 2.",
			codingPreviousTurnResultPrefix + "OLD_DELIVERABLE_SHOULD_STAY_DROPPED",
		},
	}
	msg := cb.buildTaskUserMessage()
	if !strings.Contains(msg, "Always keep the disk rule marker.") {
		t.Fatalf("goal continuation user message missing project instructions:\n%s", msg)
	}
	if strings.Contains(msg, "OLD_DELIVERABLE_SHOULD_STAY_DROPPED") {
		t.Fatalf("goal continuation user message must not re-attach prior deliverable:\n%s", msg)
	}

	// Removing the file must not resurrect a stale prevOutputs copy.
	stalePrev := []string{formatProjectInstructionsForContext("STALE_RULE_NOT_ON_DISK", []string{"AGENTS.md"})}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if body := codingProjectInstructionsChannelBody(dir, "rules", stalePrev); body != "" {
		t.Fatalf("deleted on-disk AGENTS.md must not fall back to stale prevOutputs, got %q", body)
	}
}

func TestExtractAgentQueryTokensFileNamesSurviveLongChineseText(t *testing.T) {
	query := strings.Repeat("修复一个软件模块里面的下载与配置问题，顺便检查状态是否正常。", 12) + " guiapp/quartzrender_pipeline.go"
	tokens := extractAgentQueryTokens(query)
	found := false
	for _, tok := range tokens {
		if tok == "quartzrender" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected filename token quartzrender to survive CJK token cap, tokens=%v", tokens)
	}
}

func TestSelectTaskRelevantAgentSectionsRejectsSingleGenericCJKBigram(t *testing.T) {
	doc := loadedAgentInstructionFile{
		Text:       "## 配置管理总则\n\n一些通用的配置约定。\n\n## 网络下载策略\n\n下载超时与重试约定。\n",
		HasHeading: true,
	}
	doc.Lines = strings.Split(doc.Text, "\n")
	doc.RuneCount = utf8.RuneCountInString(doc.Text)
	doc.Sections = parseAgentMarkdownSections(doc.Lines)

	// A single generic CJK bigram ("配置") matching one title must not trigger recall.
	got := selectTaskRelevantAgentSections(doc, "帮我看看配置", 0, 2)
	if len(got) != 0 {
		t.Fatalf("single generic CJK bigram must not recall a section, got %+v", got)
	}

	// Distinct matching bigrams across title and body still recall the right section.
	got = selectTaskRelevantAgentSections(doc, "下载超时与重试约定", 0, 2)
	if len(got) == 0 || got[0].Title != "网络下载策略" {
		t.Fatalf("expected 网络下载策略 recall for 下载+超时/重试, got %+v", got)
	}
}

func TestExcerptAgentSectionBodyCentersOnDeepMatch(t *testing.T) {
	lines := []string{"## Deep Section"}
	for i := 1; i <= 90; i++ {
		lines = append(lines, fmt.Sprintf("Filler paragraph %02d with unrelated background prose about release checklists and reviews.", i))
	}
	lines = append(lines, "CRITICAL_RULE_DEEP_ANCHOR: always validate quartz signature before publish.")
	lines = append(lines, "Trailing detail that follows the anchor line.")

	sec := agentMarkdownSection{Level: 2, Title: "Deep Section", StartLine: 1, EndLine: len(lines)}
	tokens := extractAgentQueryTokens("quartz signature publish")
	body := excerptAgentSectionBody(lines, sec, 260, tokens)
	if !strings.Contains(body, "CRITICAL_RULE_DEEP_ANCHOR") {
		t.Fatalf("expected excerpt to include deep match line, got:\n%s", body)
	}
	if !strings.Contains(body, "Trailing detail") {
		t.Fatalf("expected excerpt to include surrounding context after the match, got:\n%s", body)
	}
	if got := utf8.RuneCountInString(body); got > 260 {
		t.Fatalf("excerpt runes = %d, exceeds 260 budget", got)
	}
	if !strings.Contains(body, "[片段 L") {
		t.Fatalf("expected window line-range tag in excerpt, got:\n%s", body)
	}
}

func TestAgentDocProgressiveStrictRuneBudget(t *testing.T) {
	// Adversarial boundary newlines must never push truncation past maxRunes.
	for maxRunes := 1; maxRunes <= 200; maxRunes++ {
		s := strings.Repeat("abcde\n", 100)
		if got := truncateAgentDocRunes(s, maxRunes); utf8.RuneCountInString(got) > maxRunes {
			t.Fatalf("truncateAgentDocRunes(%d) exceeded cap", maxRunes)
		}
	}

	// Multi-doc tight budget must stay under the total ceiling for any task query.
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("# Top Rule\nTop invariant stays visible.\n\n")
	for i := 1; i <= 60; i++ {
		b.WriteString(fmt.Sprintf("## Section %02d\n%s\n\n", i, strings.Repeat("content body text with words. ", 80)))
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "CODEX.md"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int{400, 800, 2000, 4500} {
		got, _ := renderAgentInstructionDocs(loadAgentInstructionDocsFromDisk(dir), "Section content", budget)
		if runes := utf8.RuneCountInString(got); runes > budget {
			t.Fatalf("renderAgentInstructionDocs budget %d exceeded: got %d runes", budget, runes)
		}
	}
}

func TestAgentDocBudgetShortFileVerbatimBesideLongFile(t *testing.T) {
	dir := t.TempDir()
	shortBody := "# Short Rules\n\n" + strings.Repeat("Short convention line with details.\n", 80) + "SHORT_UNIQUE_LAST_RULE"
	if runes := utf8.RuneCountInString(shortBody); runes < 2800 || runes > 3500 {
		t.Fatalf("short fixture runes = %d, want ~3000", runes)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(shortBody), 0o644); err != nil {
		t.Fatal(err)
	}
	var longB strings.Builder
	longB.WriteString("# Long Rules\n\n")
	for i := 1; i <= 80; i++ {
		longB.WriteString(fmt.Sprintf("## Long Section %02d\n\n%s\n\n", i, strings.Repeat("Long rule body detail sentence. ", 40)))
	}
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(longB.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	docs := loadAgentInstructionDocsFromDisk(dir)
	if len(docs) != 2 {
		t.Fatalf("expected 2 docs, got %d", len(docs))
	}
	got, _ := renderAgentInstructionDocs(docs, "", codingWorkbenchProjectInstructionsMaxRunes)
	if !strings.Contains(got, "SHORT_UNIQUE_LAST_RULE") {
		t.Fatalf("expected 3000-rune short file to stay verbatim beside long CLAUDE.md, got tail:\n%s", got[len(got)-600:])
	}
	if strings.Contains(got, "长指令文件已按需索引：AGENTS.md") {
		t.Fatalf("short AGENTS.md should not be switched to progressive index:\n%s", got[:400])
	}
	if runes := utf8.RuneCountInString(got); runes > codingWorkbenchProjectInstructionsMaxRunes {
		t.Fatalf("combined render %d runes exceeds budget", runes)
	}
}

func TestParseAgentMarkdownSectionsSkipsIndentedCodeBlocks(t *testing.T) {
	lines := strings.Split(strings.Join([]string{
		"# Root",
		"intro",
		"",
		"    # Four-space indented code comment, not a heading",
		"\t# Tab-indented code comment, not a heading",
		"   ## Indented Real Heading",
		"body",
		"   ```bash",
		"   # Comment inside indented fence",
		"   ```",
		"## Next Section",
		"end",
	}, "\n"), "\n")
	secs := parseAgentMarkdownSections(lines)
	var titles []string
	for _, s := range secs {
		titles = append(titles, s.Title)
	}
	joined := strings.Join(titles, "|")
	if strings.Contains(joined, "code comment") || strings.Contains(joined, "inside indented fence") {
		t.Fatalf("code-block pseudo heading indexed: %v", titles)
	}
	if len(secs) != 3 || secs[1].Title != "Indented Real Heading" || secs[1].StartLine != 6 || secs[1].EndLine != 10 {
		t.Fatalf("unexpected sections: %+v", secs)
	}
}

func TestSelectTaskRelevantAgentSectionsNoParentChildOverlap(t *testing.T) {
	text := strings.Join([]string{
		"## Alpha",
		"",
		"tokenalpha sharedrule invariant intro lines",
		"",
		"### Beta",
		"",
		"tokenalpha sharedrule invariant child body",
		"",
		"## Delta",
		"",
		"plain text",
	}, "\n")
	doc := loadedAgentInstructionFile{Text: text, Lines: strings.Split(text, "\n"), HasHeading: true}
	doc.RuneCount = utf8.RuneCountInString(text)
	doc.Sections = parseAgentMarkdownSections(doc.Lines)

	got := selectTaskRelevantAgentSections(doc, "tokenalpha sharedrule invariant", 0, 2)
	for i := range got {
		for j := i + 1; j < len(got); j++ {
			a, b := got[i], got[j]
			if a.StartLine <= b.EndLine && b.StartLine <= a.EndLine {
				t.Fatalf("recalled overlapping sections: %+v and %+v", a, b)
			}
		}
	}
}

func TestHorizonSystemPromptDoesNotDuplicateProjectInstructions(t *testing.T) {
	dir := t.TempDir()
	body := "# Rules\n\nHORIZON_UNIQUE_RULE_BODY\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	content, sources := loadCodingWorkbenchProjectInstructions(dir)
	prev := []string{"Session continuity: this is turn 2.", formatProjectInstructionsForContext(content, sources)}
	cb := &codingSubAgentCallbacks{
		task:        &TaskItem{Index: 1, Title: "实现功能", Description: "修改代码"},
		subagent:    &CodingSubAgent{projectPath: dir, horizonPosture: true},
		prevOutputs: prev,
	}
	sys := cb.BuildSystemPrompt("user task", true)
	if strings.Contains(sys, "HORIZON_UNIQUE_RULE_BODY") {
		t.Fatalf("horizon system prompt should not duplicate project instructions:\n%s", sys)
	}
	usr := cb.buildTaskUserMessage()
	if !strings.Contains(usr, "HORIZON_UNIQUE_RULE_BODY") {
		t.Fatalf("task user message must carry project instructions:\n%s", usr)
	}
}
