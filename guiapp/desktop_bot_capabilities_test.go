package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
)

// namedSteps builds count named bash steps for summary tests.
func namedSteps(count int) []corelib.NLSkillStep {
	steps := make([]corelib.NLSkillStep, 0, count)
	for i := 0; i < count; i++ {
		steps = append(steps, corelib.NLSkillStep{Action: "bash", Name: fmt.Sprintf("step %d", i+1)})
	}
	return steps
}

// capabilityHubStub answers the capabilities GET/PUT the way the Hub does:
// the PUT is applied locally so the next read sees the stored document.
func capabilityHubStub(t *testing.T, doc *botcapability.Document, puts *[]botcapability.Update) {
	t.Helper()
	prev := desktopBotExchangeOverride
	t.Cleanup(func() { desktopBotExchangeOverride = prev })
	desktopBotExchangeOverride = func(_ context.Context, method, path string, body any, dest any, _ time.Duration, _ map[string]string) (int, error) {
		if !strings.HasSuffix(path, "/api/v1/bots/capabilities") {
			return http.StatusNotFound, fmt.Errorf("unexpected path %s", path)
		}
		if method == http.MethodPut {
			up, ok := body.(botcapability.Update)
			if !ok {
				return http.StatusBadRequest, fmt.Errorf("PUT body is %T, want botcapability.Update", body)
			}
			next, err := botcapability.Apply(*doc, up)
			if err != nil {
				return http.StatusBadRequest, err
			}
			*doc = next
			*puts = append(*puts, up)
		}
		if dest != nil {
			raw, err := json.Marshal(botcapability.ViewOf(*doc))
			if err != nil {
				return http.StatusInternalServerError, err
			}
			if err := json.Unmarshal(raw, dest); err != nil {
				return http.StatusInternalServerError, err
			}
		}
		return http.StatusOK, nil
	}
}

func TestInstallDesktopBotMCPServersCopiesSelectedLocalServers(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	defer app.closeSemanticInvocationStore()
	app.mcpRegistry = NewMCPRegistry(app)
	if err := app.mcpRegistry.RegisterLocal(corelib.LocalMCPServerEntry{ID: "echo", Name: "Echo", Command: "node", Args: []string{"echo.js"}, Env: map[string]string{"TOKEN": "t1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.mcpRegistry.register(corelib.MCPServerEntry{ID: "docs", Name: "Docs", EndpointURL: "https://mcp.example/mcp", AuthSecret: "s3cret"}, false); err != nil {
		t.Fatal(err)
	}
	doc := botcapability.Document{}
	var puts []botcapability.Update
	capabilityHubStub(t, &doc, &puts)

	page, err := app.InstallDesktopBotMCPServers([]string{"echo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.MCP) != 2 || !page.MCP[0].Builtin || page.MCP[0].ID != botcapability.BuiltinHostID || page.MCP[1].ID != "echo" {
		t.Fatalf("page.MCP = %+v, want built-in MaClaw then echo", page.MCP)
	}
	if !page.MCP[1].SecretSet {
		t.Fatalf("echo secret_set = false, want true (env stored)")
	}
	if len(puts) != 1 || len(puts[0].UpsertMCP) != 1 {
		t.Fatalf("puts = %+v, want one upsert of one server", puts)
	}
	up := puts[0].UpsertMCP[0]
	if up.Command != "node" || up.Env["TOKEN"] != "t1" {
		t.Fatalf("upsert lost command/env: %+v", up)
	}

	// Installing a second server must not touch the first one's stored secrets.
	if _, err := app.InstallDesktopBotMCPServers([]string{" docs "}); err != nil {
		t.Fatal(err)
	}
	if len(doc.MCP) != 2 {
		t.Fatalf("doc.MCP = %+v, want echo+docs", doc.MCP)
	}
	for _, s := range doc.MCP {
		if s.ID == "docs" && s.AuthSecret != "s3cret" {
			t.Fatalf("docs auth secret lost: %+v", s)
		}
	}

	if _, err := app.InstallDesktopBotMCPServers([]string{"missing"}); err == nil {
		t.Fatalf("installing an unknown server id must fail")
	}
	if _, err := app.InstallDesktopBotMCPServers(nil); err == nil {
		t.Fatalf("installing nothing must fail")
	}
}

func TestUpdateDesktopBotCapabilitiesTurnsOffBuiltinHostWithoutStoringIt(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	defer app.closeSemanticInvocationStore()
	doc := botcapability.Document{}
	var puts []botcapability.Update
	capabilityHubStub(t, &doc, &puts)

	page, err := app.UpdateDesktopBotCapabilities(DesktopBotCapabilityUpdate{SetDisabled: map[string]bool{"maclaw": true}})
	if err != nil {
		t.Fatal(err)
	}
	if !doc.BuiltinDisabled || len(doc.MCP) != 0 {
		t.Fatalf("document stored the host: %#v", doc)
	}
	if len(page.MCP) != 1 || !page.MCP[0].Builtin || !page.MCP[0].Disabled || page.MCP[0].ID != botcapability.BuiltinHostID {
		t.Fatalf("page: %+v", page.MCP)
	}
	if _, err := app.UpdateDesktopBotCapabilities(DesktopBotCapabilityUpdate{RemoveMCP: []string{botcapability.BuiltinHostID}}); err == nil || !strings.Contains(err.Error(), "cannot be removed") {
		t.Fatal(err)
	}
}

// The registry accepts ids the account set would normalize (the management UI
// lets a person type any id), so the installer must match the RAW registry
// entry — by id or by name — before the id gets hashed.
func TestInstallDesktopBotMCPServersMatchesRawIDOrName(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	defer app.closeSemanticInvocationStore()
	app.mcpRegistry = NewMCPRegistry(app)
	if err := app.mcpRegistry.RegisterLocal(corelib.LocalMCPServerEntry{ID: "my server", Name: "Weird", Command: "node", Args: []string{"x.js"}}); err != nil {
		t.Fatal(err)
	}
	doc := botcapability.Document{}
	var puts []botcapability.Update
	capabilityHubStub(t, &doc, &puts)

	if _, err := app.InstallDesktopBotMCPServers([]string{"my server"}); err != nil {
		t.Fatal(err)
	}
	if len(doc.MCP) != 1 || doc.MCP[0].Name != "Weird" || doc.MCP[0].ID == "my server" {
		t.Fatalf("doc.MCP = %+v, want Weird under a normalized id", doc.MCP)
	}
	if doc.MCP[0].Command != "node" {
		t.Fatalf("command lost: %+v", doc.MCP[0])
	}

	// Installing again by name merges into the same stored server.
	if _, err := app.InstallDesktopBotMCPServers([]string{"weird"}); err != nil {
		t.Fatal(err)
	}
	if len(doc.MCP) != 1 {
		t.Fatalf("name install duplicated the server: %+v", doc.MCP)
	}
}

func TestCapabilityPageListsExecutorInstalledSkills(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	defer app.closeSemanticInvocationStore()
	app.skillExecutor = NewSkillExecutor(app, nil, nil)
	// loadSkills reconciles status overlays on a background goroutine; drain
	// it before TempDir removal or the late write races the cleanup
	// ("The directory is not empty").
	t.Cleanup(app.skillExecutor.waitForStatusOverlayPersistence)

	// A storage-dir skill (the coding-agent installer layout).
	storage := app.GetSkillsDir("")
	if err := os.MkdirAll(filepath.Join(storage, "draft"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storage, "draft", "skill.md"), []byte("---\nname: draft\ndescription: save a draft\n---\n\nSave the draft.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// File-based skills (the skills-management source): one with steps only,
	// one with a SKILL.md doc. Both must exist before the first List() — the
	// executor caches its registry for 10 minutes.
	externalDir := filepath.Join(tmpHome, "ext-skills")
	if err := os.MkdirAll(filepath.Join(externalDir, "first"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(externalDir, "first", "skill.yaml"), []byte("name: first\ndescription: echo first skill\ntriggers: [first]\nsteps:\n  - action: bash\n    params:\n      command: echo first\nstatus: active\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(externalDir, "wiki"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(externalDir, "wiki", "SKILL.md"), []byte("---\nname: wiki\ndescription: write wiki pages\n---\n\nWrite the wiki.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// A config-registered knowledge skill with inline content.
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	// SaveConfig reacts to floating-appearance changes by spawning the pet
	// button, whose async position save races TempDir cleanup. Keep the pet
	// off in this test.
	cfg.PetEnabled = false
	cfg.ExternalSkillDirs = []string{externalDir}
	cfg.NLSkills = append(cfg.NLSkills, corelib.NLSkillEntry{
		Name: "kbnotes", Description: "note taking", Type: "knowledge",
		Content: "Write notes into the daily file.", Status: "active",
	})
	// A skill the management page does not treat as ready must not be offered.
	cfg.NLSkills = append(cfg.NLSkills, corelib.NLSkillEntry{
		Name: "pending", Description: "awaiting review", Type: "knowledge",
		Content: "Draft content.", Status: "needs_review",
	})
	// A legacy entry without a status stays selectable.
	cfg.NLSkills = append(cfg.NLSkills, corelib.NLSkillEntry{
		Name: "legacy", Description: "old entry", Type: "knowledge",
		Content: "Old but readable.",
	})
	// A steps-only skill with an oversized description: the synthesized body
	// must be capped under the 24000-rune upload limit so enabling succeeds.
	cfg.NLSkills = append(cfg.NLSkills, corelib.NLSkillEntry{
		Name: "huge", Description: strings.Repeat("很长的说明", 4000), Status: "active",
		Steps: namedSteps(50),
	})
	// Fifty named steps exercise the 40-step cap in the summary.
	cfg.NLSkills = append(cfg.NLSkills, corelib.NLSkillEntry{
		Name: "manysteps", Description: "many steps", Status: "active",
		Steps: namedSteps(50),
	})
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	doc := botcapability.Document{}
	var puts []botcapability.Update
	capabilityHubStub(t, &doc, &puts)

	page, err := app.GetDesktopBotCapabilityPage()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]DesktopBotSkillChoice{}
	for _, s := range page.Skills {
		byName[strings.ToLower(s.Name)] = s
	}
	for _, want := range []string{"draft", "first", "kbnotes", "wiki", "legacy"} {
		choice, ok := byName[want]
		if !ok {
			t.Fatalf("skill %s missing from page: %+v", want, page.Skills)
		}
		if !choice.Local {
			t.Fatalf("skill %s not marked local: %+v", want, choice)
		}
	}
	if _, ok := byName["pending"]; ok {
		t.Fatalf("needs_review skill was offered: %+v", page.Skills)
	}

	// Enabling a not-ready skill is refused, not silently uploaded.
	if _, err := app.UpdateDesktopBotCapabilities(DesktopBotCapabilityUpdate{EnableSkills: []string{"pending"}}); err == nil {
		t.Fatalf("enabling a needs_review skill must fail")
	}

	// Enabling a steps-only executor skill uploads its summary text.
	if _, err := app.UpdateDesktopBotCapabilities(DesktopBotCapabilityUpdate{EnableSkills: []string{"first"}}); err != nil {
		t.Fatal(err)
	}
	if len(doc.Skills) != 1 || doc.Skills[0].Name != "first" {
		t.Fatalf("doc.Skills = %+v, want first", doc.Skills)
	}
	if !strings.Contains(doc.Skills[0].Body, "echo first skill") || !strings.Contains(doc.Skills[0].Body, "1. bash") {
		t.Fatalf("uploaded body = %q, want description plus step summary", doc.Skills[0].Body)
	}

	// Enabling the knowledge skill uploads its content verbatim.
	if _, err := app.UpdateDesktopBotCapabilities(DesktopBotCapabilityUpdate{EnableSkills: []string{"kbnotes"}}); err != nil {
		t.Fatal(err)
	}
	if len(doc.Skills) != 2 {
		t.Fatalf("doc.Skills = %+v, want first+kbnotes", doc.Skills)
	}
	for _, s := range doc.Skills {
		if s.Name == "kbnotes" && s.Body != "Write notes into the daily file." {
			t.Fatalf("kbnotes body = %q", s.Body)
		}
	}

	// The synthesized body of an oversized skill is capped under the upload
	// limit, so enabling succeeds instead of failing cleanSkill.
	if _, err := app.UpdateDesktopBotCapabilities(DesktopBotCapabilityUpdate{EnableSkills: []string{"huge"}}); err != nil {
		t.Fatal(err)
	}
	if len(doc.Skills) != 3 {
		t.Fatalf("doc.Skills = %+v, want first+kbnotes+huge", doc.Skills)
	}
	for _, s := range doc.Skills {
		if s.Name == "huge" && utf8.RuneCountInString(s.Body) > maxSynthesizedSkillRunes+2 {
			t.Fatalf("huge body = %d runes, want capped at %d", utf8.RuneCountInString(s.Body), maxSynthesizedSkillRunes)
		}
	}

	// Fifty steps collapse into forty numbered lines plus the ellipsis marker.
	if _, err := app.UpdateDesktopBotCapabilities(DesktopBotCapabilityUpdate{EnableSkills: []string{"manysteps"}}); err != nil {
		t.Fatal(err)
	}
	for _, s := range doc.Skills {
		if s.Name != "manysteps" {
			continue
		}
		if !strings.Contains(s.Body, "40. step 40") || strings.Contains(s.Body, "41.") || !strings.Contains(s.Body, "…") {
			t.Fatalf("manysteps body = %q, want 40 lines plus ellipsis", s.Body)
		}
	}

	// The doc-backed executor skill reads from its own directory.
	sk, err := app.readLocalSkill("wiki")
	if err != nil {
		t.Fatalf("readLocalSkill(wiki) error: %v", err)
	}
	if sk.Name != "wiki" || !strings.Contains(sk.Body, "Write the wiki.") {
		t.Fatalf("readLocalSkill(wiki) = %+v", sk)
	}
	if _, err := app.readLocalSkill("no-such-skill"); err == nil {
		t.Fatalf("readLocalSkill of an unknown skill must fail")
	}
}
