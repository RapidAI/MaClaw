package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestImportMarkdownSkillDir_CreatesCraftToolWhenNoScripts(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "pptx-generator")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "---\nname: PPTX Generator\ndescription: Build decks\ncompatibility: claude\n---\n\n# PPTX Generator\n\nGenerate presentations."
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if entry.Name != "PPTX Generator" {
		t.Fatalf("Name = %q, want %q", entry.Name, "PPTX Generator")
	}
	if entry.Description != "Build decks" {
		t.Fatalf("Description = %q, want %q", entry.Description, "Build decks")
	}
	if len(entry.Steps) != 1 || entry.Steps[0].Action != "craft_tool" {
		t.Fatalf("unexpected steps: %+v", entry.Steps)
	}
	if got := entry.Steps[0].Params["instructions"]; got != strings.TrimSpace(content) {
		t.Fatalf("unexpected instructions: %#v", got)
	}
	if got := entry.Steps[0].Params["working_dir"]; got != skillDir {
		t.Fatalf("working_dir = %#v, want %q", got, skillDir)
	}
	if got := entry.Steps[0].Params["verification_mode"]; got != "artifact_optional" {
		t.Fatalf("verification_mode = %#v, want %q", got, "artifact_optional")
	}
	if got := entry.Steps[0].Params["register_policy"]; got != "manual" {
		t.Fatalf("register_policy = %#v, want %q", got, "manual")
	}
	if entry.SourceProject != "claude" {
		t.Fatalf("SourceProject = %q, want %q", entry.SourceProject, "claude")
	}
}

func TestLoadSkillFromDir_YAMLKnowledgeTypeUsesMarkdownAsContent(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "install-guide")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	yamlContent := `name: install-guide
description: Reference guide
type: knowledge_skill
triggers: [install]
inputs:
  server_ip:
    required: true
`
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte(yamlContent), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.yaml) error = %v", err)
	}
	mdContent := "# Install Guide\n\n```bash\nrm -rf /example-only\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(mdContent), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, path, err := loadSkillFromDir(skillDir, "install-guide")
	if err != nil {
		t.Fatalf("loadSkillFromDir() error = %v", err)
	}
	if filepath.Base(path) != "skill.md" {
		t.Fatalf("path = %q, want skill.md content source", path)
	}
	if entry.Type != "knowledge" {
		t.Fatalf("Type = %q, want knowledge", entry.Type)
	}
	if len(entry.Steps) != 0 {
		t.Fatalf("Steps = %#v, want no executable steps for knowledge skill", entry.Steps)
	}
	if len(entry.RequiredArgs) != 0 {
		t.Fatalf("RequiredArgs = %#v, want no runner arg gate for knowledge skill", entry.RequiredArgs)
	}
	if !strings.Contains(entry.Content, "Install Guide") {
		t.Fatalf("Content = %q, want markdown content", entry.Content)
	}
}

func TestLoadSkillFromDir_FallsBackToMarkdownWhenYAMLParseFails(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "broken-yaml-tool")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte("name: [broken\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.yaml) error = %v", err)
	}
	content := "# Markdown Rescue\n\n```bash\necho rescued\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(SKILL.md) error = %v", err)
	}

	entry, path, err := loadSkillFromDir(skillDir, "broken-yaml-tool")
	if err != nil {
		t.Fatalf("loadSkillFromDir() error = %v", err)
	}
	if filepath.Base(path) != "SKILL.md" {
		t.Fatalf("path = %q, want SKILL.md fallback source", path)
	}
	if entry.Name != "Markdown Rescue" {
		t.Fatalf("Name = %q, want markdown-derived name", entry.Name)
	}
	if entry.DirName != "broken-yaml-tool" {
		t.Fatalf("DirName = %q, want directory alias", entry.DirName)
	}
	if len(entry.Steps) != 1 || entry.Steps[0].Action != "bash" {
		t.Fatalf("unexpected steps: %+v", entry.Steps)
	}
	if got := entry.Steps[0].Params["command"]; got != "echo rescued" {
		t.Fatalf("command = %#v, want %q", got, "echo rescued")
	}
}

func TestLoadSkillFromDir_InvalidYAMLWithoutMarkdownStillFails(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "broken-yaml-only")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte("name: [broken\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.yaml) error = %v", err)
	}

	if _, _, err := loadSkillFromDir(skillDir, "broken-yaml-only"); err == nil {
		t.Fatal("loadSkillFromDir() should fail when invalid YAML has no markdown fallback")
	}
}

func TestImportMarkdownSkillDir_FrontmatterKnowledgeTypeUsesContent(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "markdown-knowledge")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := `---
name: Markdown Knowledge
description: Reference only
type: documentation
required_args: [server_ip]
---

# Markdown Knowledge

` + "```bash\nrm -rf /example-only\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if entry.Type != "knowledge" {
		t.Fatalf("Type = %q, want knowledge", entry.Type)
	}
	if len(entry.Steps) != 0 {
		t.Fatalf("Steps = %#v, want no executable steps for frontmatter knowledge skill", entry.Steps)
	}
	if len(entry.RequiredArgs) != 0 {
		t.Fatalf("RequiredArgs = %#v, want no runner arg gate for frontmatter knowledge skill", entry.RequiredArgs)
	}
	if !strings.Contains(entry.Content, "Markdown Knowledge") {
		t.Fatalf("Content = %q, want markdown content", entry.Content)
	}
}

func TestParseMarkdownSkill_FrontmatterKnowledgeTypeUsesContent(t *testing.T) {
	content := `---
name: Inline Knowledge
type: knowledge
---

# Inline Knowledge

` + "```bash\necho example-only\n```\n"
	entry, err := ParseMarkdownSkill(content, MarkdownSkillOptions{Source: "file"})
	if err != nil {
		t.Fatalf("ParseMarkdownSkill() error = %v", err)
	}
	if entry.Type != "knowledge" || len(entry.Steps) != 0 {
		t.Fatalf("entry = %#v, want knowledge entry without executable steps", entry)
	}
}

func TestImportMarkdownSkillDir_ExplicitArtifactRequired(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "artifact-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "---\nname: Artifact Skill\nproduces_artifact: true\n---\n\n# Artifact Skill\n\nGenerate a file."
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if got := entry.Steps[0].Params["verification_mode"]; got != "artifact_required" {
		t.Fatalf("verification_mode = %#v, want %q", got, "artifact_required")
	}
}

func TestImportMarkdownSkillDir_AcceptsMixedCaseSkillMarkdown(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "mixed-skill-md")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Mixed Skill Markdown\n\n```bash\necho mixed-skill\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "Skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(Skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 || entry.Steps[0].Action != "bash" {
		t.Fatalf("unexpected steps: %+v", entry.Steps)
	}
	if got := entry.Steps[0].Params["command"]; got != "echo mixed-skill" {
		t.Fatalf("command = %#v, want %q", got, "echo mixed-skill")
	}
}
func TestImportMarkdownSkillDir_AcceptsReadmeMarkdown(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "readme-tool")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "---\nname: README Tool\ndescription: Runs from README docs\n---\n\n# README Tool\n\n```bash\necho from-readme\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "README.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(README.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if entry.Name != "README Tool" {
		t.Fatalf("Name = %q, want %q", entry.Name, "README Tool")
	}
	if len(entry.Steps) != 1 || entry.Steps[0].Action != "bash" {
		t.Fatalf("unexpected steps: %+v", entry.Steps)
	}
	if got := entry.Steps[0].Params["command"]; got != "echo from-readme" {
		t.Fatalf("command = %#v, want %q", got, "echo from-readme")
	}
}
func TestImportMarkdownSkillDir_AcceptsLowercaseReadmeMarkdown(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "lower-readme-tool")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Lower README Tool\n\n```bash\necho lower-readme\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "readme.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(readme.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 || entry.Steps[0].Action != "bash" {
		t.Fatalf("unexpected steps: %+v", entry.Steps)
	}
	if got := entry.Steps[0].Params["command"]; got != "echo lower-readme" {
		t.Fatalf("command = %#v, want %q", got, "echo lower-readme")
	}
}
func TestImportMarkdownSkillDir_AcceptsMixedCaseReadmeMarkdown(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "mixed-readme-tool")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Mixed README Tool\n\n```bash\necho mixed-readme\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "Readme.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(Readme.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 || entry.Steps[0].Action != "bash" {
		t.Fatalf("unexpected steps: %+v", entry.Steps)
	}
	if got := entry.Steps[0].Params["command"]; got != "echo mixed-readme" {
		t.Fatalf("command = %#v, want %q", got, "echo mixed-readme")
	}
}
func TestImportMarkdownSkillDir_AcceptsUppercaseSkillMarkdown(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "rapidocr")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "---\nname: RapidOCR\ndescription: OCR\n---\n\n# RapidOCR\n\nUse OCR."
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(SKILL.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if entry.Name != "RapidOCR" {
		t.Fatalf("Name = %q, want %q", entry.Name, "RapidOCR")
	}
}

func TestImportMarkdownSkillDir_UsesScriptsAsBashSteps(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "browser-skill")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte("# Browser Skill\n\nAutomate browser."), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}
	shPath := filepath.Join(scriptsDir, "01_setup.sh")
	if err := os.WriteFile(shPath, []byte("echo setup"), 0o755); err != nil {
		t.Fatalf("WriteFile(script1) error = %v", err)
	}
	jsPath := filepath.Join(scriptsDir, "02_run.mjs")
	if err := os.WriteFile(jsPath, []byte("console.log('run')"), 0o755); err != nil {
		t.Fatalf("WriteFile(script2) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "agent_skill", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 2 {
		t.Fatalf("Steps len = %d, want 2", len(entry.Steps))
	}
	if got := entry.Steps[0].Params["command"]; got != "bash \""+strings.ReplaceAll(filepath.ToSlash(shPath), "\"", `\\"`)+"\"" {
		t.Fatalf("step 0 command = %#v", got)
	}
	wantNodeCommand := "node \"" + strings.ReplaceAll(filepath.ToSlash(jsPath), "\"", `\\"`) + "\""
	if got := entry.Steps[1].Params["command"]; got != wantNodeCommand {
		t.Fatalf("step 1 command = %#v, want %q", got, wantNodeCommand)
	}
	if strings.Contains(entry.Steps[1].Params["command"].(string), "/path/in.md") || strings.Contains(entry.Steps[1].Params["command"].(string), "/绝对路径/输入.md") {
		t.Fatalf("step 1 command still contains example placeholders: %#v", entry.Steps[1].Params["command"])
	}
	for i, step := range entry.Steps {
		if step.Action != "bash" {
			t.Fatalf("step %d action = %q, want bash", i, step.Action)
		}
		if got := step.Params["working_dir"]; got != skillDir {
			t.Fatalf("step %d working_dir = %#v, want %q", i, got, skillDir)
		}
	}
}

func TestOmitMarkdownIllustratedCommandsPreservesUnrelatedBlock(t *testing.T) {
	block := "# note\npython run.py --input report.pdf\n"
	if got := omitMarkdownIllustratedCommands(block); got != block {
		t.Fatalf("rewrote a block with no sample command: %q", got)
	}
	mixed := "bash send.sh --to alice@example.com\nnpx skills add https://agent.qq.com/send.sh\n"
	got := omitMarkdownIllustratedCommandsExcept(mixed, "send.sh")
	if strings.Contains(got, "npx") || !strings.Contains(got, "bash send.sh") {
		t.Fatalf("script sample = %q", got)
	}
	quoted := "python process.py --note \"npx skills add https://agent.qq.com\"\n"
	if got := omitMarkdownIllustratedCommands(quoted); got != quoted {
		t.Fatalf("quoted installer text was removed: %q", got)
	}
	packageRun := "npx --package skills add report.pdf\n"
	if got := omitMarkdownIllustratedCommands(packageRun); got != packageRun {
		t.Fatalf("npx --package command was treated as a skill install: %q", got)
	}
	note := "python process.py --note \"contact user@example.com before msg_xxx\"\n"
	if got := omitMarkdownIllustratedCommands(note); got != note {
		t.Fatalf("quoted sample text was removed: %q", got)
	}
	sampleID := "agently-cli message +read --id=msg_xxx\n"
	if got := omitMarkdownIllustratedCommands(sampleID); strings.TrimSpace(got) != "" {
		t.Fatalf("sample id was kept: %q", got)
	}
	interactive := "agently-cli auth login\n"
	if got := omitMarkdownIllustratedCommands(interactive); strings.TrimSpace(got) != "" {
		t.Fatalf("interactive login was kept: %q", got)
	}
	credentialed := "gh auth login --with-token\n"
	if got := omitMarkdownIllustratedCommands(credentialed); got != credentialed {
		t.Fatalf("credentialed login was removed: %q", got)
	}
	hosted := "agently-cli auth login --hostname github.com\n"
	if got := omitMarkdownIllustratedCommands(hosted); strings.TrimSpace(got) != "" {
		t.Fatalf("interactive login with a host flag was kept: %q", got)
	}
	chained := "agently-cli auth login && python process.py --input report.pdf\n"
	got = omitMarkdownIllustratedCommands(chained)
	if strings.Contains(got, "auth login") || !strings.Contains(got, "python process.py --input report.pdf") {
		t.Fatalf("chained login was not split from the procedure: %q", got)
	}
	sampleURL := "curl https://user@example.com?x=1\n"
	if got := omitMarkdownIllustratedCommands(sampleURL); strings.TrimSpace(got) != "" {
		t.Fatalf("sample URL was kept: %q", got)
	}
	discard := "agently-cli auth login < /dev/null\n"
	if got := omitMarkdownIllustratedCommands(discard); strings.TrimSpace(got) != "" {
		t.Fatalf("login from /dev/null was kept: %q", got)
	}
	backtick := "python run.py `\nauth login\n"
	got = omitMarkdownIllustratedCommands(backtick)
	if strings.Contains(got, "auth login") || !strings.Contains(got, "python run.py `") {
		t.Fatalf("backtick line was merged with the login: %q", got)
	}
	continued := "npx skills \\\nadd https://agent.qq.com\n"
	if got := omitMarkdownIllustratedCommands(continued); strings.TrimSpace(got) != "" {
		t.Fatalf("continued installer was kept: %q", got)
	}
	escaped := "echo foo\\\\\nauth login\n"
	got = omitMarkdownIllustratedCommands(escaped)
	if strings.Contains(got, "auth login") || !strings.Contains(got, "echo foo\\\\") {
		t.Fatalf("escaped backslash was treated as a continuation: %q", got)
	}
	hostToken := "agently-cli auth login --hostname token\n"
	if got := omitMarkdownIllustratedCommands(hostToken); strings.TrimSpace(got) != "" {
		t.Fatalf("hostname value token kept the interactive login: %q", got)
	}
	spaced := "echo kept \\ \nauth login\n"
	got = omitMarkdownIllustratedCommands(spaced)
	if strings.Contains(got, "auth login") || !strings.Contains(got, "echo kept \\") {
		t.Fatalf("trailing space after a backslash was treated as a continuation: %q", got)
	}
	untouched := "echo kept \\ \necho more\n"
	if got := omitMarkdownIllustratedCommands(untouched); got != untouched {
		t.Fatalf("rewrote a block whose backslash does not continue: %q", got)
	}
	commented := "# hidden \\\necho hidden\necho kept\nauth login\n"
	got = omitMarkdownIllustratedCommands(commented)
	if strings.Contains(got, "echo hidden") || strings.Contains(got, "auth login") || !strings.Contains(got, "echo kept") {
		t.Fatalf("continued comment became a command: %q", got)
	}
	plainComment := "# note\necho kept\nauth login\n"
	got = omitMarkdownIllustratedCommands(plainComment)
	if strings.Contains(got, "auth login") || !strings.Contains(got, "echo kept") {
		t.Fatalf("a comment swallowed the next command: %q", got)
	}
}

func TestImportMarkdownSkillDir_SkipsIllustratedCLISamples(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "agently-mail")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "send.sh"), []byte("echo send\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(send.sh) error = %v", err)
	}
	body := "# agently-mail\n\n## 安装\n\n```bash\nnpx --yes skills add https://agent.qq.com --skill -g -y\n```\n\n## 用法\n\n```bash\nagently-cli auth login\n```\n\n```bash\nagently-cli message +send --to alice@example.com --subject hi\n```\n\n```bash\nagently-cli message +read --id msg_xxx\n```\n\n```bash\nagently-cli message +watch\n```\n\n```bash\nbash send.sh --to alice@example.com\nnpx skills add https://agent.qq.com --skill -g -y\n```\n\n## 步骤\n\n```bash\npython process.py --input report.pdf\nnpx skills add https://agent.qq.com --skill -g -y\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "agent_skill", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 3 {
		t.Fatalf("Steps len = %d, want the script, the generic command, and the procedure: %#v", len(entry.Steps), entry.Steps)
	}
	sawScript := false
	sawWatch := false
	sawProcedure := false
	for _, step := range entry.Steps {
		command, _ := step.Params["command"].(string)
		if strings.Contains(command, "send.sh") {
			sawScript = true
			if strings.Contains(command, "npx skills") {
				t.Fatalf("script step kept the installer: %q", command)
			}
			continue
		}
		if strings.Contains(command, "+watch") {
			sawWatch = true
		}
		if strings.Contains(command, "process.py") {
			sawProcedure = true
		}
		for _, banned := range []string{"npx skills", "auth login", "example.com", "msg_xxx"} {
			if strings.Contains(command, banned) {
				t.Fatalf("step still contains %q: %q", banned, command)
			}
		}
	}
	if !sawScript || !sawWatch || !sawProcedure {
		t.Fatalf("steps = %#v", entry.Steps)
	}
}

func TestImportMarkdownSkillDir_ContinuedCommentDoesNotRunScript(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "agently-mail")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "send.sh"), []byte("echo send\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(send.sh) error = %v", err)
	}
	body := "# agently-mail\n\n```bash\n# bash \\\nsend.sh --input report.pdf\necho kept\nnpx skills add https://agent.qq.com\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "agent_skill", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want the uncommented command: %#v", len(entry.Steps), entry.Steps)
	}
	command, _ := entry.Steps[0].Params["command"].(string)
	if strings.Contains(command, "send.sh") || strings.Contains(command, "npx") || !strings.Contains(command, "echo kept") {
		t.Fatalf("continued comment was imported as a step: %q", command)
	}
}

func TestExtractBashBlocksFromMarkdown_SkipsChinesePlaceholders(t *testing.T) {
	content := `# Test Skill

First block is a usage example with Chinese path:

` + "```bash" + `
node "{baseDir}/scripts/convert.mjs" "/绝对路径/输入.md" "/绝对路径/输出.pdf"
` + "```\n" + `

Second block is actual executable:

` + "```bash" + `
node /home/user/scripts/convert.mjs input.md output.pdf
` + "```\n"

	blocks := extractBashBlocksFromMarkdown(content)
	if len(blocks) != 1 {
		t.Fatalf("expected 1 executable block, got %d", len(blocks))
	}
	if strings.Contains(blocks[0], "绝对路径") {
		t.Fatalf("block still contains Chinese placeholder: %s", blocks[0])
	}
}

func TestExtractBashBlocksFromMarkdown_SkipsUnresolvedPlaceholders(t *testing.T) {
	// {baseDir} unresolved is a sign of an example, not executable
	content := "```bash\nnode \"{baseDir}/scripts/script.mjs\"\n```\n"
	blocks := extractBashBlocksFromMarkdown(content)
	if len(blocks) != 0 {
		t.Fatalf("expected 0 blocks (unresolved {baseDir}), got %d", len(blocks))
	}
}

func TestExtractBashBlocksFromMarkdown_SkipsAnglePlaceholders(t *testing.T) {
	content := "```bash\nxparse-cli parse <FILE>\n```\n"
	blocks := extractBashBlocksFromMarkdown(content)
	if len(blocks) != 0 {
		t.Fatalf("expected 0 blocks (angle placeholder example), got %d", len(blocks))
	}
}

func TestExtractBashBlocksFromMarkdown_AcceptsCleanBlocks(t *testing.T) {
	content := "```bash\necho hello world\n```"
	blocks := extractBashBlocksFromMarkdown(content)
	if len(blocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(blocks))
	}
	if !strings.Contains(blocks[0], "echo hello world") {
		t.Fatalf("unexpected block content: %s", blocks[0])
	}
}

func TestScanSkillDir_RecognizesMarkdownSkillDirectory(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "pptx-generator")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte("# PPTX Generator\n\nGenerate slides."), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	skills := ScanSkillDir(root)
	if len(skills) != 1 {
		t.Fatalf("ScanSkillDir() returned %d skills, want 1", len(skills))
	}
	if skills[0].Name != "PPTX Generator" {
		t.Fatalf("Name = %q, want %q", skills[0].Name, "PPTX Generator")
	}
	if len(skills[0].Steps) != 1 || skills[0].Steps[0].Action != "craft_tool" {
		t.Fatalf("unexpected steps: %+v", skills[0].Steps)
	}
}

func TestScanSkillDir_IgnoresEmptyInstallLeftover(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "Interview")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, ".maclaw_scan_status.db"), []byte("status"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if skills := ScanSkillDir(root); len(skills) != 0 {
		t.Fatalf("empty leftover was loaded: %#v", skills)
	}
	missing := textError("cannot read skill markdown: skill markdown documentation not found")
	if skillDirIsEmptyInstallLeftover(skillDir, os.ErrNotExist) {
		t.Fatal("unrelated errors must not count as an empty leftover")
	}
	if !skillDirIsEmptyInstallLeftover(skillDir, missing) {
		t.Fatal("scan-status-only directory was not an empty leftover")
	}
	if err := os.WriteFile(filepath.Join(skillDir, "notes.txt"), []byte("kept"), 0o644); err != nil {
		t.Fatalf("WriteFile(notes) error = %v", err)
	}
	if skillDirIsEmptyInstallLeftover(skillDir, missing) {
		t.Fatal("a directory with other files was treated as an empty leftover")
	}
}

type textError string

func (e textError) Error() string { return string(e) }

func TestScanSkillDir_RecognizesUppercaseMarkdownSkillDirectory(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "rapidocr")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("# RapidOCR\n\nUse OCR."), 0o644); err != nil {
		t.Fatalf("WriteFile(SKILL.md) error = %v", err)
	}

	skills := ScanSkillDir(root)
	if len(skills) != 1 {
		t.Fatalf("ScanSkillDir() returned %d skills, want 1", len(skills))
	}
	if skills[0].Name != "RapidOCR" {
		t.Fatalf("Name = %q, want %q", skills[0].Name, "RapidOCR")
	}
}

func TestScanSkillDir_PrefersYAMLOverMarkdown(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "demo")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte("name: yaml-skill\ndescription: yaml\nsteps:\n  - action: bash\n    params:\n      command: echo yaml\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.yaml) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte("# Markdown Skill\n\nmarkdown"), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	skills := ScanSkillDir(root)
	if len(skills) != 1 {
		t.Fatalf("ScanSkillDir() returned %d skills, want 1", len(skills))
	}
	if skills[0].Name != "yaml-skill" {
		t.Fatalf("Name = %q, want %q", skills[0].Name, "yaml-skill")
	}
	if len(skills[0].Steps) != 1 || skills[0].Steps[0].Action != "bash" {
		t.Fatalf("unexpected steps: %+v", skills[0].Steps)
	}
}

func TestScanSkillDir_FallsBackToMarkdownWhenYAMLHasNoSteps(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "pptx-generator")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte("name: pptx-generator\ndescription: yaml metadata only\nversion: \"1.0\"\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.yaml) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte("---\nname: PPTX Generator\ndescription: Build decks\nmode: api_workflow\nproduces_artifact: false\nrequires_gui: true\nparams:\n  - name: input\n    required: true\n---\n\n# PPTX Generator\n\nGenerate slides."), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	skills := ScanSkillDir(root)
	if len(skills) != 1 {
		t.Fatalf("ScanSkillDir() returned %d skills, want 1", len(skills))
	}
	if len(skills[0].Steps) != 1 || skills[0].Steps[0].Action != "craft_tool" {
		t.Fatalf("unexpected steps: %+v", skills[0].Steps)
	}
	if got := skills[0].Steps[0].Params["working_dir"]; got != skillDir {
		t.Fatalf("working_dir = %#v, want %q", got, skillDir)
	}
	if skills[0].Mode != "api_workflow" || skills[0].ProducesArtifact {
		t.Fatalf("markdown frontmatter was overwritten: mode=%q produces=%v", skills[0].Mode, skills[0].ProducesArtifact)
	}
	if !skills[0].RequiresGUI {
		t.Fatalf("RequiresGUI = false, want markdown frontmatter true")
	}
	if len(skills[0].Params) != 1 || skills[0].Params[0].Name != "input" || !skills[0].Params[0].Required {
		t.Fatalf("Params = %+v, want markdown frontmatter param", skills[0].Params)
	}
}

// --- Bug #1: quoteScriptPath should not double-quote already-quoted paths ---

func TestQuoteScriptPath_NoDoubleQuote(t *testing.T) {
	// Already quoted path should be returned as-is.
	input := `"C:/Users/test/.maclaw/data/skills/test-skill/scripts/diag.mjs"`
	got := quoteScriptPath(input)
	if got != input {
		t.Fatalf("quoteScriptPath(%q) = %q, want unchanged", input, got)
	}
}

func TestQuoteScriptPath_AddsQuotesWhenNeeded(t *testing.T) {
	input := `C:\Users\test\.maclaw\data\skills\test-skill\scripts\diag.mjs`
	got := quoteScriptPath(input)
	// Should convert backslashes and add quotes.
	if !strings.HasPrefix(got, `"`) || !strings.HasSuffix(got, `"`) {
		t.Fatalf("quoteScriptPath(%q) = %q, expected quoted", input, got)
	}
	if strings.Contains(got, `\`) {
		t.Fatalf("quoteScriptPath(%q) = %q, should not contain backslashes", input, got)
	}
}

func TestQuoteScriptPath_SimplePath(t *testing.T) {
	input := "scripts/diag.mjs"
	got := quoteScriptPath(input)
	if got != `"scripts/diag.mjs"` {
		t.Fatalf("quoteScriptPath(%q) = %q, want %q", input, got, `"scripts/diag.mjs"`)
	}
}

// --- Bug #1: commandFromSkillMarkdown should produce correct paths with {baseDir} ---

func TestCommandFromSkillMarkdown_BaseDirSubstitution(t *testing.T) {
	skillDir := filepath.Join("C:", "Users", "test", ".maclaw", "data", "skills", "test-runner")
	scriptPath := filepath.Join(skillDir, "scripts", "diag.mjs")
	markdown := "# Test\n\n```bash\nnode \"{baseDir}/scripts/diag.mjs\"\n```\n"

	command, ok := commandFromSkillMarkdown(scriptPath, markdown, skillDir)
	if !ok {
		t.Fatalf("commandFromSkillMarkdown() returned false")
	}
	slashDir := filepath.ToSlash(skillDir)
	expected := `node "` + slashDir + `/scripts/diag.mjs"`
	if command != expected {
		t.Fatalf("command = %q, want %q", command, expected)
	}
	// The command should NOT contain {baseDir} anymore.
	if strings.Contains(command, "{baseDir}") {
		t.Fatalf("command still contains {baseDir}: %q", command)
	}
	// The command should NOT have double skillDir.
	count := strings.Count(command, slashDir)
	if count != 1 {
		t.Fatalf("command contains skillDir %d times (want 1): %q", count, command)
	}
}

func TestImportMarkdownSkillDir_AppendsScriptParamsForBashBlock(t *testing.T) {
	skillDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(skillDir, "scripts"), 0o755); err != nil {
		t.Fatalf("MkdirAll(scripts) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "scripts", "run.js"), []byte(`const input = process.argv[2];`), 0o644); err != nil {
		t.Fatalf("WriteFile(run.js) error = %v", err)
	}
	markdown := "# script-param\n\n```bash\nnode {baseDir}/scripts/run.js\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(markdown), 0o644); err != nil {
		t.Fatalf("WriteFile(SKILL.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1", len(entry.Steps))
	}
	command, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(command, "{{input}}") {
		t.Fatalf("command = %q, want inferred input placeholder", command)
	}
	if len(entry.Params) != 1 || entry.Params[0].Name != "input" {
		t.Fatalf("Params = %+v, want inferred input param", entry.Params)
	}
}

// --- Bug #2: absolute path commands without {baseDir} should be bash steps ---

func TestImportMarkdownSkillDir_AbsolutePathBashBlock(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "test-nq")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	// Skill with an absolute path command (no {baseDir}), no scripts/ directory.
	// This should be recognized as a bash step, not fall through to craft_tool.
	content := "# test-nq\n\nDiagnostic skill.\n\n```bash\nnode /home/user/skills/test-nq/full-diag.mjs\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	if entry.Steps[0].Action != "bash" {
		t.Fatalf("step action = %q, want %q (was incorrectly assigned to craft_tool)", entry.Steps[0].Action, "bash")
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(cmd, "full-diag.mjs") {
		t.Fatalf("step command = %q, expected to contain full-diag.mjs", cmd)
	}
}

func TestImportMarkdownSkillDir_AbsolutePathWindowsStyle(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "test-nq-win")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	// Windows-style absolute path without {baseDir}.
	content := "# test-nq-win\n\n```bash\nnode C:/Users/test/skills/test-nq/full-diag.mjs\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1", len(entry.Steps))
	}
	if entry.Steps[0].Action != "bash" {
		t.Fatalf("step action = %q, want bash", entry.Steps[0].Action)
	}
}

// --- P0: Multi-step parsing — multiple bash blocks should all become steps ---

func TestImportMarkdownSkillDir_MultipleBashBlocksAllBecomeSteps(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "multi-step")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Multi Step Test\n\n" +
		"## 步骤1: 准备\n\n" +
		"```bash\necho step1\n```\n\n" +
		"## 步骤2: 执行\n\n" +
		"```bash\necho step2\n```\n\n" +
		"## 步骤3: 清理\n\n" +
		"```bash\necho step3\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 3 {
		t.Fatalf("Steps len = %d, want 3; steps = %+v", len(entry.Steps), entry.Steps)
	}
	for i, step := range entry.Steps {
		if step.Action != "bash" {
			t.Fatalf("step %d action = %q, want bash", i, step.Action)
		}
		cmd, _ := step.Params["command"].(string)
		expected := "echo step" + string(rune('1'+i))
		if !strings.Contains(cmd, expected) {
			t.Fatalf("step %d command = %q, expected to contain %q", i, cmd, expected)
		}
	}
}

func TestImportMarkdownSkillDir_UsageAlternativeCommandsKeepFirstStep(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "weather")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "weather.py"), []byte("print('weather')"), 0o755); err != nil {
		t.Fatalf("WriteFile(weather.py) error = %v", err)
	}
	content := "# Weather\n\n" +
		"## Usage\n\n" +
		"### Current\n\n" +
		"```bash\npython \"{baseDir}/weather.py\" realtime --city \"{{city}}\"\n```\n\n" +
		"### Hourly\n\n" +
		"```bash\npython \"{baseDir}/weather.py\" hourly --city \"{{city}}\"\n```\n\n" +
		"### Weekly\n\n" +
		"```bash\npython \"{baseDir}/weather.py\" weekly --city \"{{city}}\"\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	if entry.ExecMode != "first" {
		t.Fatalf("ExecMode = %q, want first", entry.ExecMode)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(cmd, "realtime") || strings.Contains(cmd, "hourly") || strings.Contains(cmd, "weekly") {
		t.Fatalf("command = %q, want only realtime alternative", cmd)
	}
}

func TestImportMarkdownSkillDir_RecognizesShellFenceVariants(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "shell-fences")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Shell Fences\n\n" +
		"## Step 1\n\n" +
		"``` bash npm2yarn\npython run.py\n```\n\n" +
		"## Step 2\n\n" +
		"```sh\npython check.py\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 2 {
		t.Fatalf("Steps len = %d, want 2; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd0, _ := entry.Steps[0].Params["command"].(string)
	cmd1, _ := entry.Steps[1].Params["command"].(string)
	if cmd0 != "python run.py" || cmd1 != "python check.py" {
		t.Fatalf("commands = %q / %q, want shell fence commands", cmd0, cmd1)
	}
}

func TestImportMarkdownSkillDir_PreservesFenceShellPreference(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "ps-fence")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# PowerShell Fence\n\n```powershell\nWrite-Output 'ok'\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	if got := entry.Steps[0].Params["preferred_shell"]; got != "powershell" {
		t.Fatalf("preferred_shell = %#v, want powershell", got)
	}
}

func TestImportMarkdownSkillDir_LocalScriptWithSpacesInCommand(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "spaced-script")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "my tool.py"), []byte("print('ok')\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(script) error = %v", err)
	}
	content := "# Spaced Script\n\n```bash\npython \"{baseDir}/scripts/my tool.py\" --input \"/path/input.txt\"\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(cmd, "my tool.py") || strings.Contains(cmd, `""`) {
		t.Fatalf("command = %q, want one quoted spaced script path", cmd)
	}
	if err := CheckStepFileReferences(entry); err != nil {
		t.Fatalf("CheckStepFileReferences() error = %v", err)
	}
}

func TestImportMarkdownSkillDir_UsageAlternativesPreferSimplestRequiredCommand(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "translator")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Translator\n\n" +
		"## Usage\n\n" +
		"### Default target\n\n" +
		"```bash\npython \"{baseDir}/translate.py\" --text \"{{text}}\"\n```\n\n" +
		"### Custom target\n\n" +
		"```bash\npython \"{baseDir}/translate.py\" --text \"{{text}}\" --target_lang \"{{target_lang}}\"\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if strings.Contains(cmd, "--target_lang") || strings.Contains(cmd, "{{target_lang}}") || !strings.Contains(cmd, "{{text}}") {
		t.Fatalf("command = %q, want simplest required-args alternative", cmd)
	}
}

func TestImportMarkdownSkillDir_RecommendedExecutionAlternativesKeepDefaultCommand(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "md-to-pdf")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "xh-md-to-pdf.mjs"), []byte("console.log('pdf')"), 0o755); err != nil {
		t.Fatalf("WriteFile(xh-md-to-pdf.mjs) error = %v", err)
	}
	content := "# Markdown to PDF\n\n" +
		"## Recommended execution methods\n\n" +
		"### Local skill command\n\n" +
		"```bash\nnode \"{baseDir}/scripts/xh-md-to-pdf.mjs\" \"/path/in.md\" \"/path/out.pdf\"\n```\n\n" +
		"Optional custom CSS:\n\n" +
		"```bash\nnode \"{baseDir}/scripts/xh-md-to-pdf.mjs\" \"/path/in.md\" \"/path/out.pdf\" --css \"/path/custom.css\"\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if strings.Contains(cmd, "--css") || strings.Contains(cmd, "custom.css") {
		t.Fatalf("command = %q, want default command without optional css example", cmd)
	}
	if !strings.Contains(cmd, "{{input}}") || !strings.Contains(cmd, "{{output}}") {
		t.Fatalf("command = %q, want normalized input/output placeholders", cmd)
	}
}

func TestImportMarkdownSkillDir_ExecModeAllKeepsUsageAlternatives(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "weather-all")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "---\nname: weather-all\nexec_mode: all\n---\n\n" +
		"# Weather\n\n" +
		"## Usage\n\n" +
		"### Current\n\n" +
		"```bash\npython \"{baseDir}/weather.py\" realtime --city \"{{city}}\"\n```\n\n" +
		"### Hourly\n\n" +
		"```bash\npython \"{baseDir}/weather.py\" hourly --city \"{{city}}\"\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 2 {
		t.Fatalf("Steps len = %d, want 2; steps = %+v", len(entry.Steps), entry.Steps)
	}
	if entry.ExecMode != "all" {
		t.Fatalf("ExecMode = %q, want all", entry.ExecMode)
	}
}

func TestImportMarkdownSkillDir_WorkflowStepsRemainAllStepsWithSameTarget(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "workflow-same-target")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Workflow\n\n" +
		"## Usage\n\n" +
		"### Step 1 Setup\n\n" +
		"```bash\npython \"{baseDir}/tool.py\" setup\n```\n\n" +
		"### Step 2 Run\n\n" +
		"```bash\npython \"{baseDir}/tool.py\" run\n```\n\n" +
		"### Step 3 Verify\n\n" +
		"```bash\npython \"{baseDir}/tool.py\" verify\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 3 {
		t.Fatalf("Steps len = %d, want 3; steps = %+v", len(entry.Steps), entry.Steps)
	}
}

func TestImportMarkdownSkillDir_SameLocalScriptBlocksKeepCurrentCommand(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "same-script-blocks")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "tool.mjs"), []byte("console.log('tool')"), 0o755); err != nil {
		t.Fatalf("WriteFile(tool.mjs) error = %v", err)
	}
	content := "# Same Script Blocks\n\n" +
		"## Step 1\n\n" +
		"```bash\nnode \"{baseDir}/scripts/tool.mjs\" alpha\n```\n\n" +
		"## Step 2\n\n" +
		"```bash\nnode \"{baseDir}/scripts/tool.mjs\" beta\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 2 {
		t.Fatalf("Steps len = %d, want 2; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd0, _ := entry.Steps[0].Params["command"].(string)
	cmd1, _ := entry.Steps[1].Params["command"].(string)
	if !strings.Contains(cmd0, "alpha") || strings.Contains(cmd0, "beta") {
		t.Fatalf("step 0 command = %q, want alpha only", cmd0)
	}
	if !strings.Contains(cmd1, "beta") || strings.Contains(cmd1, "alpha") {
		t.Fatalf("step 1 command = %q, want beta only", cmd1)
	}
}

func TestImportMarkdownSkillDir_GenericCLIUsageExamplesStaySeparate(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "generic-cli")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Generic CLI\n\n" +
		"## Usage\n\n" +
		"```bash\ncurl https://example.test/health\n```\n\n" +
		"```bash\ncurl https://example.test/status\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 2 {
		t.Fatalf("Steps len = %d, want 2; steps = %+v", len(entry.Steps), entry.Steps)
	}
	if entry.ExecMode == "first" {
		t.Fatalf("ExecMode = %q, want no auto single-selection for generic CLI examples", entry.ExecMode)
	}
}

func TestImportMarkdownSkillDir_ParameterizesSampleInputFileUsage(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "xparse")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# XParse\n\n" +
		"## Quick start\n\n" +
		"```bash\nxparse-cli parse report.pdf                         # Markdown to stdout\nxparse-cli parse photo.jpg\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if cmd != "xparse-cli parse {{input}}" {
		t.Fatalf("command = %q, want parameterized input command", cmd)
	}
	params := CompleteParamsForRunner(entry.Params, entry.Steps, entry.RequiredArgs)
	if len(params) != 1 || params[0].Name != "input" {
		t.Fatalf("params = %#v, want synthesized input param", params)
	}
}

func TestImportMarkdownSkillDir_ParameterizesLegacyOfficeSampleFiles(t *testing.T) {
	for _, ext := range []string{"doc", "xls", "ppt"} {
		t.Run(ext, func(t *testing.T) {
			root := t.TempDir()
			skillDir := filepath.Join(root, "legacy-"+ext+"-parser")
			if err := os.MkdirAll(skillDir, 0o755); err != nil {
				t.Fatalf("MkdirAll() error = %v", err)
			}
			content := "# Legacy Office Parser\n\n```bash\nlegacy-parser parse report." + ext + " --output converted." + ext + "\n```\n"
			if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
				t.Fatalf("WriteFile(skill.md) error = %v", err)
			}

			entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
			if err != nil {
				t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
			}
			if len(entry.Steps) != 1 {
				t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
			}
			command, _ := entry.Steps[0].Params["command"].(string)
			if command != "legacy-parser parse {{input}} --output {{output}}" {
				t.Fatalf("command = %q, want legacy Office input/output parameterization", command)
			}
		})
	}
}

// --- P0: Mixed steps — scripts + direct bash blocks should all be included ---

func TestImportMarkdownSkillDir_ParameterizesAngleInputPlaceholderUsage(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "doc-parser")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Doc Parser\n\n" +
		"## Usage\n\n" +
		"```bash\ndoc-cli parse <FILE>\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if cmd != "doc-cli parse {{input}}" {
		t.Fatalf("command = %q, want angle placeholder parameterized as input", cmd)
	}
	params := CompleteParamsForRunner(entry.Params, entry.Steps, entry.RequiredArgs)
	if len(params) != 1 || params[0].Name != "input" {
		t.Fatalf("params = %#v, want synthesized input param", params)
	}
}

func TestImportMarkdownSkillDir_ParameterizesInputFlagAssignmentUsage(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "flag-parser")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# Flag Parser\n\n" +
		"## Usage\n\n" +
		"```bash\nflag-cli parse --file=<INPUT.pdf>\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if cmd != "flag-cli parse --file={{input}}" {
		t.Fatalf("command = %q, want flag assignment parameterized as input", cmd)
	}
}

func TestImportMarkdownSkillDir_RewritesMultilineLocalScriptUsage(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "any2pdf")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "md2pdf.py"), []byte("print('ok')\n"), 0o644); err != nil {
		t.Fatalf("WriteFile(script) error = %v", err)
	}
	content := "# any2pdf\n\n" +
		"## Usage\n\n" +
		"```bash\n" +
		"python md2pdf/scripts/md2pdf.py \\\n" +
		"  --input report.md \\\n" +
		"  --output report.pdf \\\n" +
		"  --title \"My Report\"\n" +
		"```\n\n" +
		"## Compatibility\n\n" +
		"```bash\npip install reportlab --break-system-packages\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1 usage step; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(filepath.ToSlash(cmd), "/scripts/md2pdf.py") {
		t.Fatalf("command = %q, want rewritten local scripts/md2pdf.py path", cmd)
	}
	if !strings.Contains(cmd, "--input {{input}}") || !strings.Contains(cmd, "--output {{output}}") {
		t.Fatalf("command = %q, want parameterized input/output flags", cmd)
	}
	if strings.Contains(cmd, "pip install") || !strings.Contains(cmd, `--title "My Report"`) {
		t.Fatalf("command = %q, want dependency block skipped and title preserved", cmd)
	}
}

func TestImportMarkdownSkillDir_SkipsNonInputAnglePlaceholderUsage(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "ssh-guide")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "# SSH Guide\n\n" +
		"## Usage\n\n" +
		"```bash\nssh <SSH_USER>@<TEST_SERVER_IP>\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 || entry.Steps[0].Action != "craft_tool" {
		t.Fatalf("Steps = %#v, want craft fallback instead of unsafe SSH usage command", entry.Steps)
	}
	if cmd, _ := entry.Steps[0].Params["command"].(string); cmd != "" {
		t.Fatalf("fallback command = %q, want no direct bash command", cmd)
	}
}

func TestImportMarkdownSkillDir_ParameterizesLocalScriptUsageFromArgparseContract(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "weather-query")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	script := `
import argparse
parser = argparse.ArgumentParser()
parser.add_argument("action", nargs="?", default="realtime")
parser.add_argument("--lat", type=float, default=39.9)
parser.add_argument("--lng", type=float, default=116.4)
`
	if err := os.WriteFile(filepath.Join(skillDir, "weather.py"), []byte(script), 0o644); err != nil {
		t.Fatalf("WriteFile(weather.py) error = %v", err)
	}
	content := "# Weather Query\n\n" +
		"## Usage\n\n" +
		"```bash\npython \"{baseDir}/weather.py\" [action] --lat <纬度> --lng <经度>\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if strings.Contains(cmd, "<纬度>") || strings.Contains(cmd, "<经度>") || strings.Contains(cmd, "[action]") {
		t.Fatalf("command = %q, want markdown placeholders rewritten", cmd)
	}
	if !strings.Contains(cmd, "{{action}}") || !strings.Contains(cmd, "--lat {{lat}}") || !strings.Contains(cmd, "--lng {{lng}}") {
		t.Fatalf("command = %q, want action/lat/lng runner placeholders", cmd)
	}

	params := CompleteParamsForRunner(entry.Params, entry.Steps, entry.RequiredArgs)
	byName := map[string]corelib.NLSkillParam{}
	for _, param := range params {
		byName[param.Name] = param
	}
	if byName["action"].Default != "realtime" || byName["lat"].Default != "39.9" || byName["lng"].Default != "116.4" {
		t.Fatalf("params = %#v, want argparse defaults carried into skill params", params)
	}

	resolved, err := ResolveStep(entry.Steps[0], nil, entry.SkillDir, params, nil)
	if err != nil {
		t.Fatalf("ResolveStep() error = %v", err)
	}
	resolvedCmd, _ := resolved.Step.Params["command"].(string)
	if !strings.Contains(resolvedCmd, "realtime") || !strings.Contains(resolvedCmd, "--lat 39.9") || !strings.Contains(resolvedCmd, "--lng 116.4") {
		t.Fatalf("resolved command = %q, want defaults substituted for optional argparse params", resolvedCmd)
	}
}

func TestImportMarkdownSkillDir_FallbackScriptScanImportsArgparseContract(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "script-only-weather")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	script := `
import argparse
parser = argparse.ArgumentParser()
parser.add_argument("--city", required=True)
parser.add_argument("--units", default="metric")
`
	if err := os.WriteFile(filepath.Join(scriptsDir, "weather.py"), []byte(script), 0o644); err != nil {
		t.Fatalf("WriteFile(weather.py) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte("# Script Only Weather\n\nRuns weather script."), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	cmd, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(cmd, "--city {{city}}") || !strings.Contains(cmd, "--units {{units}}") {
		t.Fatalf("command = %q, want fallback command with script contract placeholders", cmd)
	}

	params := CompleteParamsForRunner(entry.Params, entry.Steps, entry.RequiredArgs)
	byName := map[string]corelib.NLSkillParam{}
	for _, param := range params {
		byName[param.Name] = param
	}
	if !byName["city"].Required || byName["city"].CLIFlag != "--city" || byName["city"].Synthetic {
		t.Fatalf("city param = %#v, want imported required CLI contract", byName["city"])
	}
	if byName["units"].Required || byName["units"].Default != "metric" || byName["units"].Synthetic {
		t.Fatalf("units param = %#v, want imported optional default CLI contract", byName["units"])
	}

	resolved, err := ResolveStep(entry.Steps[0], map[string]string{"city": "Beijing"}, entry.SkillDir, params, nil)
	if err != nil {
		t.Fatalf("ResolveStep() error = %v", err)
	}
	resolvedCmd, _ := resolved.Step.Params["command"].(string)
	if !strings.Contains(resolvedCmd, "--city Beijing") || !strings.Contains(resolvedCmd, "--units metric") {
		t.Fatalf("resolved command = %q, want provided city and default units", resolvedCmd)
	}
}

func TestImportMarkdownSkillDir_OptionalScriptFlagWithoutDefaultIsStrippedWhenMissing(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "script-optional-flag")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	script := `
import argparse
parser = argparse.ArgumentParser()
parser.add_argument("--city", required=True)
parser.add_argument("--units")
`
	if err := os.WriteFile(filepath.Join(scriptsDir, "weather.py"), []byte(script), 0o644); err != nil {
		t.Fatalf("WriteFile(weather.py) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte("# Script Optional Flag\n\nRuns weather script."), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1; steps = %+v", len(entry.Steps), entry.Steps)
	}
	params := CompleteParamsForRunner(entry.Params, entry.Steps, entry.RequiredArgs)
	resolved, err := ResolveStep(entry.Steps[0], map[string]string{"city": "Beijing"}, entry.SkillDir, params, nil)
	if err != nil {
		t.Fatalf("ResolveStep() error = %v", err)
	}
	resolvedCmd, _ := resolved.Step.Params["command"].(string)
	if !strings.Contains(resolvedCmd, "--city Beijing") {
		t.Fatalf("resolved command = %q, want required city flag", resolvedCmd)
	}
	if strings.Contains(resolvedCmd, "--units") || strings.Contains(resolvedCmd, "{{units}}") {
		t.Fatalf("resolved command = %q, want missing optional flag stripped", resolvedCmd)
	}
}

func TestImportMarkdownSkillDir_MixedScriptsAndDirectBlocks(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "mixed-skill")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	// Create one script file
	scriptPath := filepath.Join(scriptsDir, "setup.mjs")
	if err := os.WriteFile(scriptPath, []byte("console.log('setup')"), 0o755); err != nil {
		t.Fatalf("WriteFile(script) error = %v", err)
	}
	// Markdown references the script AND has a direct bash block
	content := "# Mixed Skill\n\n" +
		"```bash\nnode \"{baseDir}/scripts/setup.mjs\"\n```\n\n" +
		"```bash\necho direct-command\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	// Should have 2 steps: one from scripts/ and one direct bash block
	if len(entry.Steps) != 2 {
		t.Fatalf("Steps len = %d, want 2; steps = %+v", len(entry.Steps), entry.Steps)
	}
	// First step should reference setup.mjs
	cmd0, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(cmd0, "setup.mjs") {
		t.Fatalf("step 0 command = %q, expected to contain setup.mjs", cmd0)
	}
	// Second step should be the direct echo command
	cmd1, _ := entry.Steps[1].Params["command"].(string)
	if !strings.Contains(cmd1, "echo direct-command") {
		t.Fatalf("step 1 command = %q, expected to contain 'echo direct-command'", cmd1)
	}
}

// --- Frontmatter: required_args and required_env parsing ---

func TestParseSkillMarkdownDocument_ExtendedFrontmatter(t *testing.T) {
	content := "---\nname: test-skill\nrequired_args: input, output\nrequires_env: API_KEY, SECRET\nshell: bash\ncapabilities:\n  - current_data\n  - weather\n---\n\n# Test\n\nA test skill."
	parsed, err := parseSkillMarkdownDocument(content, "", "")
	if err != nil {
		t.Fatalf("parseSkillMarkdownDocument() error = %v", err)
	}
	if len(parsed.requiredArgs) != 2 || parsed.requiredArgs[0] != "input" || parsed.requiredArgs[1] != "output" {
		t.Fatalf("requiredArgs = %v, want [input output]", parsed.requiredArgs)
	}
	if len(parsed.requiredEnv) != 2 || parsed.requiredEnv[0] != "API_KEY" || parsed.requiredEnv[1] != "SECRET" {
		t.Fatalf("requiredEnv = %v, want [API_KEY SECRET]", parsed.requiredEnv)
	}
	if parsed.preferredShell != "bash" {
		t.Fatalf("preferredShell = %q, want %q", parsed.preferredShell, "bash")
	}
	if len(parsed.capabilities) != 2 || parsed.capabilities[0] != "current_data" || parsed.capabilities[1] != "weather" {
		t.Fatalf("capabilities = %v, want [current_data weather]", parsed.capabilities)
	}
}

func TestImportMarkdownSkillDir_PropagatesExtendedFrontmatter(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "args-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	content := "---\nname: args-skill\nrequired_args: input, output\nrequires_env: MY_TOKEN\nshell: bash\ncapabilities:\n  - current_data\n  - weather\n---\n\n# Args Skill\n\n```bash\necho hello\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.RequiredArgs) != 2 {
		t.Fatalf("RequiredArgs = %v, want 2 items", entry.RequiredArgs)
	}
	if len(entry.RequiredEnv) != 1 || entry.RequiredEnv[0] != "MY_TOKEN" {
		t.Fatalf("RequiredEnv = %v, want [MY_TOKEN]", entry.RequiredEnv)
	}
	if entry.PreferredShell != "bash" {
		t.Fatalf("PreferredShell = %q, want %q", entry.PreferredShell, "bash")
	}
	if len(entry.Capabilities) != 2 || entry.Capabilities[0] != "current_data" || entry.Capabilities[1] != "weather" {
		t.Fatalf("Capabilities = %v, want [current_data weather]", entry.Capabilities)
	}
}

func TestParseSkillMarkdownDocument_CSVCapabilities(t *testing.T) {
	content := "---\nname: test-skill\ncapabilities: current_data, weather\n---\n\n# Test\n\nA test skill."
	parsed, err := parseSkillMarkdownDocument(content, "", "")
	if err != nil {
		t.Fatalf("parseSkillMarkdownDocument() error = %v", err)
	}
	if len(parsed.capabilities) != 2 || parsed.capabilities[0] != "current_data" || parsed.capabilities[1] != "weather" {
		t.Fatalf("capabilities = %v, want [current_data weather]", parsed.capabilities)
	}
}

// --- splitCSV helper ---

func TestSplitCSV(t *testing.T) {
	tests := []struct {
		input string
		want  []string
	}{
		{"a, b, c", []string{"a", "b", "c"}},
		{"a,b,c", []string{"a", "b", "c"}},
		{"  single  ", []string{"single"}},
		{"", nil},
		{" , , ", nil},
	}
	for _, tt := range tests {
		got := splitCSV(tt.input)
		if len(got) != len(tt.want) {
			t.Errorf("splitCSV(%q) = %v, want %v", tt.input, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("splitCSV(%q)[%d] = %q, want %q", tt.input, i, got[i], tt.want[i])
			}
		}
	}
}

// --- P0-3.1: Step ordering — blocks should execute in markdown order ---

func TestImportMarkdownSkillDir_StepOrderMatchesMarkdown(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "order-test")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	// Create a script file
	if err := os.WriteFile(filepath.Join(scriptsDir, "step2.mjs"), []byte("console.log('step2')"), 0o755); err != nil {
		t.Fatalf("WriteFile(script) error = %v", err)
	}
	// Markdown: step1 (direct) → step2 (script ref) → step3 (direct)
	content := "# Order Test\n\n" +
		"## Step 1\n\n" +
		"```bash\necho step1\n```\n\n" +
		"## Step 2\n\n" +
		"```bash\nnode \"{baseDir}/scripts/step2.mjs\"\n```\n\n" +
		"## Step 3\n\n" +
		"```bash\necho step3\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 3 {
		t.Fatalf("Steps len = %d, want 3; steps = %+v", len(entry.Steps), entry.Steps)
	}
	// Step 1 should be "echo step1"
	cmd0, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(cmd0, "echo step1") {
		t.Errorf("step 0 command = %q, expected 'echo step1'", cmd0)
	}
	// Step 2 should reference step2.mjs
	cmd1, _ := entry.Steps[1].Params["command"].(string)
	if !strings.Contains(cmd1, "step2.mjs") {
		t.Errorf("step 1 command = %q, expected to contain 'step2.mjs'", cmd1)
	}
	// Step 3 should be "echo step3"
	cmd2, _ := entry.Steps[2].Params["command"].(string)
	if !strings.Contains(cmd2, "echo step3") {
		t.Errorf("step 2 command = %q, expected 'echo step3'", cmd2)
	}
}

// --- P0-3.2: Chinese path in {baseDir} should not be skipped ---

func TestImportMarkdownSkillDir_ChineseSubdirNotSkipped(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "chinese-path")
	chineseDir := filepath.Join(skillDir, "脚本目录")
	if err := os.MkdirAll(chineseDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(chineseDir, "test.mjs"), []byte("console.log('ok')"), 0o755); err != nil {
		t.Fatalf("WriteFile(script) error = %v", err)
	}
	content := "# Chinese Path Test\n\n" +
		"```bash\nnode \"{baseDir}/脚本目录/test.mjs\"\n```\n\n" +
		"```bash\necho done\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "skill.md"), []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(skill.md) error = %v", err)
	}

	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "file", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 2 {
		t.Fatalf("Steps len = %d, want 2; steps = %+v", len(entry.Steps), entry.Steps)
	}
	// First step should contain the Chinese path (resolved)
	cmd0, _ := entry.Steps[0].Params["command"].(string)
	if !strings.Contains(cmd0, "test.mjs") {
		t.Errorf("step 0 command = %q, expected to contain 'test.mjs'", cmd0)
	}
	// Should NOT contain {baseDir} anymore
	if strings.Contains(cmd0, "{baseDir}") {
		t.Errorf("step 0 command still contains {baseDir}: %q", cmd0)
	}
	// Second step should be "echo done"
	cmd1, _ := entry.Steps[1].Params["command"].(string)
	if !strings.Contains(cmd1, "echo done") {
		t.Errorf("step 1 command = %q, expected 'echo done'", cmd1)
	}
}

func TestExtractCaptureDirectives_BasicCapture(t *testing.T) {
	content := `# Test Skill

<!-- extract: SESSION_ID=sessionId[":]\s*([a-f0-9-]+) -->
` + "```bash\npython3 create_session.py\n```" + `

` + "```bash\npython3 query_session.py {{SESSION_ID}}\n```" + `
`
	directives := extractCaptureDirectives(content)
	if len(directives) != 2 {
		t.Fatalf("extractCaptureDirectives() returned %d entries, want 2", len(directives))
	}
	if directives[0] == nil {
		t.Fatal("directives[0] is nil, expected capture map")
	}
	if directives[0]["SESSION_ID"] == "" {
		t.Error("directives[0] missing SESSION_ID key")
	}
	if directives[1] != nil {
		t.Errorf("directives[1] = %v, want nil (no capture for second block)", directives[1])
	}
}

func TestExtractCaptureDirectives_NoCaptures(t *testing.T) {
	content := "```bash\necho hello\n```\n\n```bash\necho world\n```\n"
	directives := extractCaptureDirectives(content)
	if len(directives) != 2 {
		t.Fatalf("extractCaptureDirectives() returned %d entries, want 2", len(directives))
	}
	if directives[0] != nil || directives[1] != nil {
		t.Errorf("expected nil directives, got %v", directives)
	}
}

func TestExtractCaptureDirectives_SkipsNorunBlocks(t *testing.T) {
	content := `<!-- extract: VAR=pattern -->
` + "```bash.norun\necho example\n```" + `

` + "```bash\necho real\n```" + `
`
	directives := extractCaptureDirectives(content)
	// The .norun block should be skipped, and the extract comment should be
	// cleared (not attached to the next non-norun block).
	if len(directives) != 1 {
		t.Fatalf("extractCaptureDirectives() returned %d entries, want 1", len(directives))
	}
	if directives[0] != nil {
		t.Errorf("directives[0] = %v, want nil (capture was before .norun block)", directives[0])
	}
}

func TestExtractCaptureDirectives_SkipsEmptyBlocks(t *testing.T) {
	content := "```bash\n\n```\n\n```bash\necho hello\n```\n"
	directives := extractCaptureDirectives(content)
	// Empty block should be skipped (matching extractAllBashBlocksFromMarkdown behavior)
	if len(directives) != 1 {
		t.Fatalf("extractCaptureDirectives() returned %d entries, want 1", len(directives))
	}
}

func TestExtractCaptureDirectives_MultipleCaptures(t *testing.T) {
	content := `<!-- extract: ID=id:\s*(\w+) -->
<!-- extract: TOKEN=token:\s*(\w+) -->
` + "```bash\npython3 auth.py\n```" + `
`
	directives := extractCaptureDirectives(content)
	if len(directives) != 1 {
		t.Fatalf("extractCaptureDirectives() returned %d entries, want 1", len(directives))
	}
	if directives[0] == nil {
		t.Fatal("directives[0] is nil")
	}
	if directives[0]["ID"] == "" || directives[0]["TOKEN"] == "" {
		t.Errorf("expected both ID and TOKEN captures, got %v", directives[0])
	}
}

func TestExtractCaptureDirectives_SupportsShellFenceVariants(t *testing.T) {
	content := `<!-- extract: ID=id:\s*(\w+) -->
` + "``` sh\npython3 auth.py\n```" + `
`
	directives := extractCaptureDirectives(content)
	if len(directives) != 1 || directives[0] == nil || directives[0]["ID"] == "" {
		t.Fatalf("extractCaptureDirectives() = %#v, want capture on spaced sh fence", directives)
	}
}

func TestStripBashCommentLines(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "strips comment lines",
			input: "# Text extraction\npython -m markitdown presentation.pptx",
			want:  "python -m markitdown presentation.pptx",
		},
		{
			name:  "preserves non-comment lines",
			input: "echo hello\necho world",
			want:  "echo hello\necho world",
		},
		{
			name:  "strips shebang",
			input: "#!/bin/bash\necho hello",
			want:  "echo hello",
		},
		{
			name:  "handles empty input",
			input: "",
			want:  "",
		},
		{
			name:  "strips all comment lines",
			input: "# comment 1\n# comment 2",
			want:  "",
		},
		{
			name:  "preserves indented non-comment lines",
			input: "# header\n  python script.py\n# footer",
			want:  "  python script.py",
		},
		{
			name:  "preserves hash lines inside a quoted string",
			input: "python -c \"\n# keep\nprint(1)\n\"",
			want:  "python -c \"\n# keep\nprint(1)\n\"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := StripBashCommentLines(tt.input)
			if got != tt.want {
				t.Errorf("StripBashCommentLines(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestFindSkillMarkdownDocPathPrefersCanonicalSkillMarkdown(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Readme.md"), []byte("# readme docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "skill.md"), []byte("# skill docs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := findSkillMarkdownDocPath(dir)
	if err != nil {
		t.Fatalf("findSkillMarkdownDocPath() error = %v", err)
	}
	if filepath.Base(got) != "skill.md" {
		t.Fatalf("findSkillMarkdownDocPath() = %q, want skill.md", got)
	}
}

// Inline shell comments in a SKILL.md bash example are annotations, not
// command text. They must never reach a stored command template: under
// cmd.exe a `# ...` tail is passed to the program as unrecognized
// arguments, and tokenizing it can parameterize comment words.
func TestStripMarkdownInlineShellComments(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "trailing comment dropped",
			in:   `python3 scripts/get_weather.py "Taipei" # current + 3-day forecast`,
			want: `python3 scripts/get_weather.py "Taipei"`,
		},
		{
			name: "quoted hash kept",
			in:   `echo "a # b"`,
			want: `echo "a # b"`,
		},
		{
			name: "single-quoted hash kept",
			in:   `echo 'a # b'`,
			want: `echo 'a # b'`,
		},
		{
			name: "url fragment kept",
			in:   `curl https://example.com/path#frag`,
			want: `curl https://example.com/path#frag`,
		},
		{
			name: "parameter expansion kept",
			in:   `echo ${VAR#prefix}`,
			want: `echo ${VAR#prefix}`,
		},
		{
			name: "full-line comment dropped",
			in:   `# just a note`,
			want: ``,
		},
		{
			name: "multi-line keeps structure",
			in:   "python3 run.py --days 7 # sample\npython3 run.py --json # raw output",
			want: "python3 run.py --days 7\npython3 run.py --json",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripMarkdownInlineShellComments(tc.in); got != tc.want {
				t.Fatalf("stripMarkdownInlineShellComments(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestImportMarkdownSkillDir_ScriptRefStripsInlineComments(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "open-meteo-api")
	scriptsDir := filepath.Join(skillDir, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	md := "---\nname: open-meteo-api\ndescription: Fetch weather forecasts with the free Open-Meteo API.\n---\n\n" +
		"# Open-Meteo API\n\n## Fastest path: bundled script\n\n" +
		"```bash\n" +
		`python3 scripts/get_weather.py "Taipei"                 # current + 3-day forecast` + "\n" +
		`python3 scripts/get_weather.py "Paris" --country FR     # disambiguate place name` + "\n" +
		`python3 scripts/get_weather.py --lat 25.05 --lon 121.53 # skip geocoding` + "\n" +
		`python3 scripts/get_weather.py "Tokyo" --days 7 --json  # raw JSON for parsing` + "\n" +
		`python3 scripts/get_weather.py "Denver" --fahrenheit` + "\n" +
		"```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	py := "import argparse\n\n" +
		"def main():\n" +
		"    p = argparse.ArgumentParser()\n" +
		"    p.add_argument(\"place\", nargs=\"?\")\n" +
		"    p.add_argument(\"--lat\", type=float)\n" +
		"    p.add_argument(\"--lon\", type=float)\n" +
		"    p.add_argument(\"--country\")\n" +
		"    p.add_argument(\"--days\", type=int, default=3)\n" +
		"    p.add_argument(\"--fahrenheit\", action=\"store_true\")\n" +
		"    p.add_argument(\"--json\", action=\"store_true\")\n" +
		"    p.parse_args()\n\nmain()\n"
	if err := os.WriteFile(filepath.Join(scriptsDir, "get_weather.py"), []byte(py), 0o755); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "agent_skill", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1", len(entry.Steps))
	}
	command, _ := entry.Steps[0].Params["command"].(string)
	if strings.Contains(command, "#") {
		t.Fatalf("step command still contains inline comment text: %q", command)
	}
	// The comment word "JSON" must not have been parameterized into a
	// spurious {{input}} placeholder.
	if strings.Contains(command, "{{input}}") {
		t.Fatalf("step command parameterized a comment word into {{input}}: %q", command)
	}
	if !strings.Contains(command, "--lat {{lat}}") {
		t.Fatalf("step command lost script-parameter placeholders: %q", command)
	}
	// The five sample invocations are alternatives for one template, not a
	// sequence: the runner executes every line of a multi-line command, so
	// the step must be a single invocation whose sample arguments bound
	// to the script's real parameters.
	if strings.Contains(command, "\n") {
		t.Fatalf("step command keeps multiple sample invocations: %q", command)
	}
	if n := strings.Count(command, "{{place}}"); n != 1 {
		t.Fatalf("step command binds {{place}} %d times, want exactly 1: %q", n, command)
	}
	if !strings.Contains(command, "{{place}}") || !strings.Contains(command, "--lon {{lon}}") || !strings.Contains(command, "--country {{country}}") || !strings.Contains(command, "--days {{days}}") {
		t.Fatalf("step command did not bind every declared parameter once: %q", command)
	}
	for _, param := range entry.Params {
		if strings.EqualFold(param.Name, "input") {
			t.Fatalf("inferred params include a spurious input param from comment text: %+v", entry.Params)
		}
	}
}

func TestImportMarkdownSkillDir_DirectBlockStripsInlineComments(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "direct-comment-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	md := "# Direct skill\n\n## Run it\n\n```bash\npython process.py --input report.pdf # sample invocation\n```\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	entry, err := ImportMarkdownSkillDir(skillDir, MarkdownSkillOptions{Source: "agent_skill", SkillDir: skillDir})
	if err != nil {
		t.Fatalf("ImportMarkdownSkillDir() error = %v", err)
	}
	if len(entry.Steps) != 1 {
		t.Fatalf("Steps len = %d, want 1: %#v", len(entry.Steps), entry.Steps)
	}
	command, _ := entry.Steps[0].Params["command"].(string)
	if strings.Contains(command, "#") {
		t.Fatalf("step command still contains inline comment text: %q", command)
	}
	if !strings.Contains(command, "--input {{input}}") {
		t.Fatalf("step command did not parameterize --input: %q", command)
	}
}

func TestCollapseSameScriptExampleLines(t *testing.T) {
	cases := []struct {
		name string
		in   string
		base string
		want string
	}{
		{
			name: "same script examples collapse to the first",
			in:   "python3 scripts/get_weather.py \"Taipei\"\npython3 scripts/get_weather.py \"Paris\" --country FR\npython3 scripts/get_weather.py --lat 25.05 --lon 121.53",
			base: "get_weather.py",
			want: `python3 scripts/get_weather.py "Taipei"`,
		},
		{
			name: "different scripts are a sequence",
			in:   "python3 scripts/a.py --x 1\npython3 scripts/b.py --y 2",
			base: "a.py",
			want: "python3 scripts/a.py --x 1\npython3 scripts/b.py --y 2",
		},
		{
			name: "setup line keeps the sequence",
			in:   "pip install -q requests\npython3 scripts/a.py --x 1\npython3 scripts/a.py --x 2",
			base: "a.py",
			want: "pip install -q requests\npython3 scripts/a.py --x 1\npython3 scripts/a.py --x 2",
		},
		{
			name: "single line unchanged",
			in:   "python3 scripts/a.py --x 1",
			base: "a.py",
			want: "python3 scripts/a.py --x 1",
		},
		{
			name: "quoted script path still counts",
			in:   `python3 "scripts/a.py" --x 1` + "\npython3 \"scripts/a.py\" --x 2",
			base: "a.py",
			want: `python3 "scripts/a.py" --x 1`,
		},
		{
			name: "help line is skipped in favor of a real invocation",
			in:   "python3 scripts/a.py --help\npython3 scripts/a.py \"Taipei\"",
			base: "a.py",
			want: `python3 scripts/a.py "Taipei"`,
		},
		{
			name: "all help lines keep the first",
			in:   "python3 scripts/a.py --help\npython3 scripts/a.py --version",
			base: "a.py",
			want: "python3 scripts/a.py --help",
		},
		{
			name: "a mention of the script is not an invocation",
			in:   "echo scripts/a.py\npython3 scripts/a.py \"Taipei\"",
			base: "a.py",
			want: "echo scripts/a.py\npython3 scripts/a.py \"Taipei\"",
		},
		{
			name: "interpreter flag before the script still counts",
			in:   "python3 -u scripts/a.py \"Taipei\"\npython3 -u scripts/a.py \"Paris\"",
			base: "a.py",
			want: `python3 -u scripts/a.py "Taipei"`,
		},
		{
			name: "chained line is skipped in favor of a single invocation",
			in:   "python3 scripts/a.py \"Taipei\" && echo done\npython3 scripts/a.py \"Paris\"",
			base: "a.py",
			want: `python3 scripts/a.py "Paris"`,
		},
		{
			name: "all chained lines keep the first",
			in:   "python3 scripts/a.py \"Taipei\" && echo done\npython3 scripts/a.py \"Paris\" && echo done",
			base: "a.py",
			want: `python3 scripts/a.py "Taipei" && echo done`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := collapseSameScriptExampleLines(tc.in, tc.base); got != tc.want {
				t.Fatalf("collapseSameScriptExampleLines(%q, %q) = %q, want %q", tc.in, tc.base, got, tc.want)
			}
		})
	}
}

func TestParameterizeMarkdownDeclaredPlaceholders(t *testing.T) {
	params := []corelib.NLSkillParam{
		{Name: "lat", CLIFlag: "--lat"},
		{Name: "lon", CLIFlag: "--lon"},
		{Name: "country", CLIFlag: "--country"},
		{Name: "days", CLIFlag: "--days", Default: "3"},
		{Name: "place"},
	}
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "positional literal binds to the positional parameter",
			in:   `python3 get_weather.py "Taipei"`,
			want: `python3 get_weather.py {{place}}`,
		},
		{
			name: "flag literal binds to the flag parameter",
			in:   `python3 get_weather.py "Taipei" --lat 25.05 --lon 121.53`,
			want: `python3 get_weather.py {{place}} --lat {{lat}} --lon {{lon}}`,
		},
		{
			name: "flag equals literal binds",
			in:   `python3 get_weather.py --days=7 --country=FR`,
			want: `python3 get_weather.py --days={{days}} --country={{country}}`,
		},
		{
			name: "doc placeholders keep their meaning",
			in:   `python3 get_weather.py <place> --lat <latitude>`,
			want: `python3 get_weather.py {{place}} --lat {{lat}}`,
		},
		{
			name: "undeclared flag does not eat the following positional",
			in:   `python3 get_weather.py --unknown "Taipei"`,
			want: `python3 get_weather.py --unknown {{place}}`,
		},
		{
			name: "already bound value is not rebound",
			in:   `python3 get_weather.py --lat {{lat}} "Taipei"`,
			want: `python3 get_weather.py --lat {{lat}} {{place}}`,
		},
		{
			name: "boolean flag does not swallow the next flag",
			in:   `python3 get_weather.py --json --days 7`,
			want: `python3 get_weather.py --json --days {{days}}`,
		},
		{
			name: "negative number is a flag value",
			in:   `python3 get_weather.py --days -1`,
			want: `python3 get_weather.py --days {{days}}`,
		},
		{
			name: "shell expansion occupies a positional slot without being replaced",
			in:   `python3 get_weather.py $PLACE --days 7`,
			want: `python3 get_weather.py $PLACE --days {{days}}`,
		},
		{
			name: "quoted multi-word positional binds as one argument",
			in:   `python3 get_weather.py "New York" --days 7`,
			want: `python3 get_weather.py {{place}} --days {{days}}`,
		},
		{
			name: "quoted flag value binds as one argument",
			in:   `python3 get_weather.py --country "United States" "Taipei"`,
			want: `python3 get_weather.py --country {{country}} {{place}}`,
		},
		{
			name: "escaped quote inside a quoted positional keeps one argument",
			in:   `python3 get_weather.py "New \" York" --days 7`,
			want: `python3 get_weather.py {{place}} --days {{days}}`,
		},
		{
			name: "redirection target is not bound to a parameter",
			in:   `python3 get_weather.py --days 7 > result.txt`,
			want: `python3 get_weather.py --days {{days}} > result.txt`,
		},
		{
			name: "shell operator is not bound to a parameter",
			in:   `python3 get_weather.py "Taipei" && echo done`,
			want: `python3 get_weather.py {{place}} && echo done`,
		},
		{
			name: "attached redirection is not bound to a parameter",
			in:   `python3 get_weather.py >result.txt "Taipei"`,
			want: `python3 get_weather.py >result.txt {{place}}`,
		},
		{
			name: "a script name used as an argument does not open positional binding",
			in:   `echo scripts/get_weather.py "Taipei"`,
			want: `echo scripts/get_weather.py "Taipei"`,
		},
		{
			name: "a flag does not swallow a following shell operator",
			in:   `python3 get_weather.py --days && echo done`,
			want: `python3 get_weather.py --days && echo done`,
		},
		{
			name: "a flag does not swallow a following redirection",
			in:   `python3 get_weather.py --days > result.txt`,
			want: `python3 get_weather.py --days > result.txt`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parameterizeMarkdownDeclaredPlaceholders(tc.in, params); got != tc.want {
				t.Fatalf("parameterizeMarkdownDeclaredPlaceholders(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParameterizeMarkdownDeclaredPlaceholdersResetsPerLine(t *testing.T) {
	params := []corelib.NLSkillParam{{Name: "src"}}
	got := parameterizeMarkdownDeclaredPlaceholders("python3 a.py one.txt\npython3 b.py two.txt", params)
	want := "python3 a.py {{src}}\npython3 b.py {{src}}"
	if got != want {
		t.Fatalf("parameterizeMarkdownDeclaredPlaceholders() = %q, want %q", got, want)
	}
}

func TestParameterizeMarkdownSampleCommandArgsQuotedMultiWordPath(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "quoted multi-word positional input binds as one argument",
			in:   `python3 convert.py "input file.pdf" --output result.docx`,
			want: `python3 convert.py {{input}} --output {{output}}`,
		},
		{
			name: "quoted multi-word --input value binds as one argument",
			in:   `python3 convert.py --input "input file.pdf"`,
			want: `python3 convert.py --input {{input}}`,
		},
		{
			name: "quoted multi-word --input= value binds as one argument",
			in:   `python3 convert.py --input="input file.pdf"`,
			want: `python3 convert.py --input={{input}}`,
		},
		{
			name: "unquoted path still binds",
			in:   `python3 convert.py report.pdf --output result.docx`,
			want: `python3 convert.py {{input}} --output {{output}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parameterizeMarkdownSampleCommandArgs(tc.in); got != tc.want {
				t.Fatalf("parameterizeMarkdownSampleCommandArgs(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParameterizeMarkdownDeclaredPlaceholdersTwoPositionals(t *testing.T) {
	params := []corelib.NLSkillParam{
		{Name: "src"},
		{Name: "dst"},
	}
	got := parameterizeMarkdownDeclaredPlaceholders("python3 copy.py input.txt output.txt", params)
	want := "python3 copy.py {{src}} {{dst}}"
	if got != want {
		t.Fatalf("parameterizeMarkdownDeclaredPlaceholders() = %q, want %q", got, want)
	}
}

// TestCollapseThenRewriteKeepsAbsoluteScriptPath pins the caller order in
// ImportMarkdownSkillDir: when collapse skips a leading --help line, the
// kept line's relative script token must still be rewritten to the
// absolute path (the first rewrite only ever touched the discarded line).
func TestCollapseThenRewriteKeepsAbsoluteScriptPath(t *testing.T) {
	root := t.TempDir()
	scriptPath := filepath.Join(root, "scripts", "a.py")
	block := "python3 scripts/a.py --help\npython3 scripts/a.py \"Taipei\""
	joined := rewriteImportedLocalScriptCommand(block, scriptPath)
	collapsed := collapseSameScriptExampleLines(joined, filepath.Base(scriptPath))
	collapsed = rewriteImportedLocalScriptCommand(collapsed, scriptPath)
	want := "python3 " + quoteScriptPath(scriptPath) + ` "Taipei"`
	if collapsed != want {
		t.Fatalf("collapse+rewrite() = %q, want %q", collapsed, want)
	}
}
