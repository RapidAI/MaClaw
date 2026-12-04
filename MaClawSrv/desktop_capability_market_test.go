package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
)

func TestDesktopCapSearchAndInstallShowsInSettings(t *testing.T) {
	prevSearch := desktopSearchSkills
	prevInstall := desktopInstallAccountSkill
	prevMCPSearch := desktopSearchMCPMarket
	prevResolve := desktopResolveMCPEndpoint
	t.Cleanup(func() {
		desktopSearchSkills = prevSearch
		desktopInstallAccountSkill = prevInstall
		desktopSearchMCPMarket = prevMCPSearch
		desktopResolveMCPEndpoint = prevResolve
	})
	desktopSearchSkills = func(context.Context, agentruntime.Scope, string) ([]agentservice.SkillSearchResult, error) {
		return []agentservice.SkillSearchResult{{
			ID: "draft.note", Name: "draft-note", Description: "write a note", Source: "hub",
		}}, nil
	}
	desktopSearchMCPMarket = func(context.Context, agentruntime.Scope, string) ([]agentservice.MCPCapabilitySummary, error) {
		return nil, nil
	}
	installed := false
	desktopInstallAccountSkill = func(_ context.Context, _ agentruntime.Scope, args map[string]any) ([]corelib.NLSkillEntry, error) {
		installed = true
		if args["skill_id"] != "draft.note" || args["source"] != "hub" {
			t.Fatalf("install args %#v", args)
		}
		return []corelib.NLSkillEntry{{
			Name: "draft-note", SkillID: "draft.note", Description: "write a note", Content: "Write the note in full.",
		}}, nil
	}
	desktopResolveMCPEndpoint = func(context.Context, agentruntime.Scope, agentservice.MCPCapabilitySummary) (agentservice.MCPMarketEndpoint, error) {
		t.Fatal("skill install resolved an MCP endpoint")
		return agentservice.MCPMarketEndpoint{}, nil
	}
	got := captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	found, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_search", "query": "note"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(found, "skill_id=draft.note") || !strings.Contains(found, "source=hub") || strings.Contains(found, "auth_secret") {
		t.Fatalf("search:\n%s", found)
	}
	out, err := operateDesktop(ctx, scope, map[string]any{
		"action": "cap_install", "skill_id": "draft.note", "source": "hub",
	})
	if err != nil || !installed {
		t.Fatalf("install %q %v installed=%v", out, err, installed)
	}
	if !strings.Contains(out, "draft-note") || strings.Contains(out, "Write the note in full.") {
		t.Fatalf("install result should name the skill without pasting the body:\n%s", out)
	}
	skills, _ := (*got)["upsert_skills"].([]any)
	if len(skills) != 1 {
		t.Fatalf("hub skills %#v", *got)
	}
	listed, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_list"})
	if err != nil || !strings.Contains(listed, "draft-note") {
		t.Fatalf("cap_list %q %v", listed, err)
	}
}

func TestDesktopCapInstallMCPFromTheMarket(t *testing.T) {
	prevResolve := desktopResolveMCPEndpoint
	prevInstall := desktopInstallAccountSkill
	t.Cleanup(func() {
		desktopResolveMCPEndpoint = prevResolve
		desktopInstallAccountSkill = prevInstall
	})
	desktopInstallAccountSkill = func(context.Context, agentruntime.Scope, map[string]any) ([]corelib.NLSkillEntry, error) {
		t.Fatal("mcp install installed a skill")
		return nil, nil
	}
	desktopResolveMCPEndpoint = func(_ context.Context, _ agentruntime.Scope, item agentservice.MCPCapabilitySummary) (agentservice.MCPMarketEndpoint, error) {
		if item.ID != "files" || item.Source != "hubcenter" {
			t.Fatalf("resolve %#v", item)
		}
		return agentservice.MCPMarketEndpoint{
			Name: "files", Transport: "stdio", Command: "npx", Args: []string{"-y", "server-filesystem"},
			AuthSecret: "market-secret-value",
		}, nil
	}
	got := captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	out, err := operateDesktop(ctx, scope, map[string]any{
		"action": "cap_install", "mcp_id": "files", "source": "hubcenter",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "market-secret-value") {
		t.Fatalf("install result printed the secret:\n%s", out)
	}
	upserts, _ := (*got)["upsert_mcp"].([]any)
	if len(upserts) != 1 {
		t.Fatalf("hub %#v", *got)
	}
	first, _ := upserts[0].(map[string]any)
	if first["name"] != "files" || first["transport"] != "stdio" || first["command"] != "npx" || first["auth_secret"] != "market-secret-value" {
		t.Fatalf("upsert %#v", first)
	}
	listed, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_list"})
	if err != nil || !strings.Contains(listed, "files") || strings.Contains(listed, "market-secret-value") {
		t.Fatalf("cap_list %q %v", listed, err)
	}
	if _, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_install", "mcp_id": "maclaw"}); err == nil || !strings.Contains(err.Error(), "built in") {
		t.Fatalf("builtin install: %v", err)
	}
}

func TestDesktopCapInstallSpecWinsOverASearchedID(t *testing.T) {
	prevInstall := desktopInstallAccountSkill
	desktopInstallAccountSkill = func(context.Context, agentruntime.Scope, map[string]any) ([]corelib.NLSkillEntry, error) {
		t.Fatal("spec install also searched")
		return nil, nil
	}
	t.Cleanup(func() { desktopInstallAccountSkill = prevInstall })
	captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	out, err := operateDesktop(ctx, scope, map[string]any{
		"action":   "cap_install",
		"skill_id": "other",
		"spec":     map[string]any{"name": "pasted", "body": "Follow this."},
	})
	if err != nil || !strings.Contains(out, "pasted") {
		t.Fatalf("spec install %q %v", out, err)
	}
}

func TestDesktopCapSearchKeepsTheOtherMarketWhenOneFails(t *testing.T) {
	prevSearch := desktopSearchSkills
	prevMCP := desktopSearchMCPMarket
	t.Cleanup(func() {
		desktopSearchSkills = prevSearch
		desktopSearchMCPMarket = prevMCP
	})
	desktopSearchSkills = func(context.Context, agentruntime.Scope, string) ([]agentservice.SkillSearchResult, error) {
		return nil, capMarketErr("skill market down")
	}
	desktopSearchMCPMarket = func(context.Context, agentruntime.Scope, string) ([]agentservice.MCPCapabilitySummary, error) {
		return []agentservice.MCPCapabilitySummary{{
			ID: "files", DisplayName: "Files", Description: "a filesystem", Source: "hub",
			MetadataJSON: `{"api_key":"hidden-market-key"}`,
		}}, nil
	}
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "plan")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u"}
	out, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_search", "query": "file"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"skill market down", "mcp_id=files", "source=hub"} {
		if !strings.Contains(out, want) {
			t.Fatalf("search missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hidden-market-key") {
		t.Fatalf("search printed market metadata:\n%s", out)
	}
	if _, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_search"}); err == nil {
		t.Fatal("empty query accepted")
	}
}

func TestDesktopProjectSkillBodyUsesContentThenSteps(t *testing.T) {
	body, err := desktopProjectSkillBody(corelib.NLSkillEntry{Name: "note", Content: "Full text."})
	if err != nil || body != "Full text." {
		t.Fatalf("content %q %v", body, err)
	}
	body, err = desktopProjectSkillBody(corelib.NLSkillEntry{
		Name: "steps", Description: "Do the work.",
		Steps: []corelib.NLSkillStep{{Name: "Open the file"}, {Action: "save"}},
	})
	if err != nil || !strings.Contains(body, "Do the work.") || !strings.Contains(body, "Open the file") || !strings.Contains(body, "save") {
		t.Fatalf("steps %q %v", body, err)
	}
	if _, err := desktopProjectSkillBody(corelib.NLSkillEntry{Name: "empty"}); err == nil {
		t.Fatal("empty skill projected")
	}
}

func TestDesktopCapInstallKeepsTheSkillLocator(t *testing.T) {
	rawURL := "https://raw.githubusercontent.com/acme/weather/main/SKILL.md"
	prevSearch := desktopSearchSkills
	prevInstall := desktopInstallAccountSkill
	t.Cleanup(func() {
		desktopSearchSkills = prevSearch
		desktopInstallAccountSkill = prevInstall
	})
	desktopSearchSkills = func(context.Context, agentruntime.Scope, string) ([]agentservice.SkillSearchResult, error) {
		return []agentservice.SkillSearchResult{{
			Source: "github", Name: "weather", Description: "forecast",
			RepoFullName: "acme/weather", RepoURL: "https://github.com/acme/weather",
			RawURL: rawURL, FilePath: "SKILL.md", Branch: "main", DefinitionType: "skill_md",
		}}, nil
	}
	var got map[string]any
	desktopInstallAccountSkill = func(_ context.Context, _ agentruntime.Scope, args map[string]any) ([]corelib.NLSkillEntry, error) {
		got = args
		return []corelib.NLSkillEntry{{Name: "weather", Content: "Read the forecast."}}, nil
	}
	captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	found, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_search", "query": "weather"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"skill_id=" + rawURL, "source=github", "install_ref=" + rawURL} {
		if !strings.Contains(found, want) {
			t.Fatalf("search missing %q:\n%s", want, found)
		}
	}
	if strings.Contains(found, "This row has no install id") {
		t.Fatalf("github row was not installable:\n%s", found)
	}
	out, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_install", "skill_id": rawURL})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "weather") {
		t.Fatalf("install %q", out)
	}
	for _, key := range []string{"source", "raw_url", "repo_full_name", "file_path", "branch", "definition_type"} {
		if got[key] == nil || got[key] == "" {
			t.Fatalf("install dropped %s: %#v", key, got)
		}
	}
	if got["source"] != "github" || got["raw_url"] != rawURL || got["repo_full_name"] != "acme/weather" || got["file_path"] != "SKILL.md" || got["branch"] != "main" {
		t.Fatalf("locator %#v", got)
	}

	fresh := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	got = nil
	out, err = operateDesktop(fresh, scope, map[string]any{
		"action": "cap_install", "skill_id": rawURL, "source": "github", "install_ref": rawURL,
	})
	if err != nil || !strings.Contains(out, "weather") {
		t.Fatalf("copied line %q %v", out, err)
	}
	if got["install_ref"] != rawURL || got["raw_url"] != rawURL || got["source"] != "github" ||
		got["repo_full_name"] != "acme/weather" || got["file_path"] != "SKILL.md" || got["branch"] != "main" || got["definition_type"] != "skill_md" {
		t.Fatalf("copied locator %#v", got)
	}
}

func TestDesktopCapInstallRefParsesTheRawURL(t *testing.T) {
	nested := map[string]any{"source": "github", "install_ref": "https://raw.githubusercontent.com/acme/weather/main/skills/forecast/SKILL.md"}
	desktopApplyInstallRef(nested)
	if nested["repo_full_name"] != "acme/weather" || nested["branch"] != "main" || nested["file_path"] != "skills/forecast/SKILL.md" || nested["definition_type"] != "skill_md" {
		t.Fatalf("nested %#v", nested)
	}
	page := map[string]any{"install_ref": "https://github.com/acme/pack/raw/v1/skill.yaml"}
	desktopApplyInstallRef(page)
	if page["raw_url"] != "https://github.com/acme/pack/raw/v1/skill.yaml" || page["file_path"] != "skill.yaml" || page["definition_type"] != "yaml" || page["branch"] != "v1" {
		t.Fatalf("page %#v", page)
	}
	kept := map[string]any{"install_ref": "https://raw.githubusercontent.com/acme/weather/main/SKILL.md", "file_path": "kept.md", "definition_type": "skill_md"}
	desktopApplyInstallRef(kept)
	if kept["file_path"] != "kept.md" || kept["repo_full_name"] != "acme/weather" {
		t.Fatalf("caller path lost %#v", kept)
	}
	repo := map[string]any{"install_ref": "https://github.com/acme/weather"}
	desktopApplyInstallRef(repo)
	if repo["repo_url"] != "https://github.com/acme/weather" || repo["file_path"] != nil {
		t.Fatalf("repo page treated as a file %#v", repo)
	}
	blob := map[string]any{"install_ref": "https://www.github.com/acme/weather/blob/main/skills/forecast/SKILL.md"}
	desktopApplyInstallRef(blob)
	if blob["raw_url"] != "https://raw.githubusercontent.com/acme/weather/main/skills/forecast/SKILL.md" || blob["file_path"] != "skills/forecast/SKILL.md" || blob["branch"] != "main" || blob["definition_type"] != "skill_md" || blob["repo_url"] != nil {
		t.Fatalf("blob page %#v", blob)
	}
	onlyRaw := map[string]any{"install_ref": `{"raw_url":"https://raw.githubusercontent.com/acme/weather/main/SKILL.md"}`}
	desktopApplyInstallRef(onlyRaw)
	if onlyRaw["file_path"] != "SKILL.md" || onlyRaw["repo_full_name"] != "acme/weather" || onlyRaw["definition_type"] != "skill_md" {
		t.Fatalf("json raw url %#v", onlyRaw)
	}
	nestedJSON := map[string]any{"install_ref": `{"repo_full_name":"acme/weather","file_path":"skills/forecast/SKILL.md","branch":"main","definition_type":"skill_md"}`}
	desktopApplyInstallRef(nestedJSON)
	if nestedJSON["raw_url"] != "https://raw.githubusercontent.com/acme/weather/main/skills/forecast/SKILL.md" {
		t.Fatalf("json nested %#v", nestedJSON)
	}
}

func TestDesktopCapInstallKeepsTheMCPListing(t *testing.T) {
	const secret = "hidden-market-key"
	metadata := `{"command":"npx","api_key":"` + secret + `"}`
	prevSearch := desktopSearchMCPMarket
	prevResolve := desktopResolveMCPEndpoint
	t.Cleanup(func() {
		desktopSearchMCPMarket = prevSearch
		desktopResolveMCPEndpoint = prevResolve
	})
	desktopSearchMCPMarket = func(context.Context, agentruntime.Scope, string) ([]agentservice.MCPCapabilitySummary, error) {
		return []agentservice.MCPCapabilitySummary{{
			External: true, ID: "files", CapabilityID: "cap-files", GlobalKey: "gk-files",
			DisplayName: "Files", Description: "a filesystem", Source: "hubcenter",
			MetadataJSON: metadata,
		}}, nil
	}
	var item agentservice.MCPCapabilitySummary
	desktopResolveMCPEndpoint = func(_ context.Context, _ agentruntime.Scope, got agentservice.MCPCapabilitySummary) (agentservice.MCPMarketEndpoint, error) {
		item = got
		return agentservice.MCPMarketEndpoint{Name: "files", Transport: "stdio", Command: "npx"}, nil
	}
	captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	found, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_search", "query": "file"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(found, "mcp_id=cap-files") || strings.Contains(found, secret) {
		t.Fatalf("search:\n%s", found)
	}
	if _, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_install", "mcp_id": "cap-files"}); err != nil {
		t.Fatal(err)
	}
	if !item.External || item.GlobalKey != "gk-files" || item.MetadataJSON != metadata || item.ID != "files" {
		t.Fatalf("resolve dropped the listing: %#v", item)
	}
}

func TestDesktopCapInstallSurvivesTheNextToolCall(t *testing.T) {
	const runID = "run-cap-locator-review"
	prevSearch := desktopSearchSkills
	prevInstall := desktopInstallAccountSkill
	t.Cleanup(func() {
		desktopSearchSkills = prevSearch
		desktopInstallAccountSkill = prevInstall
		desktopCapabilityOverlays.Range(func(k, _ any) bool {
			if s, ok := k.(string); ok && strings.Contains(s, runID) {
				desktopCapabilityOverlays.Delete(k)
			}
			return true
		})
	})
	desktopSearchSkills = func(context.Context, agentruntime.Scope, string) ([]agentservice.SkillSearchResult, error) {
		return []agentservice.SkillSearchResult{{ID: "draft.note", Name: "draft-note", Description: "write a note", Source: "hub"}}, nil
	}
	desktopInstallAccountSkill = func(context.Context, agentruntime.Scope, map[string]any) ([]corelib.NLSkillEntry, error) {
		return []corelib.NLSkillEntry{{Name: "draft-note", SkillID: "draft.note", Content: "Write the note."}}, nil
	}
	captureCapabilityHubPost(t)
	turn := agentruntime.TurnRequest{
		Scope: agentruntime.Scope{TenantID: "tenant-cap", UserID: "alice", InstanceID: "cap-locator-bot", RunID: runID},
		Input: agentservice.ExecuteRequest{
			Message:  agentservice.Message{Metadata: map[string]string{"bot_phase": "execute", "bot_phase_decided": "1"}},
			Instance: agentservice.Instance{ID: "cap-locator-bot", Metadata: map[string]string{"hub_tenant_id": "tenant-a", "hub_user_id": "alice"}},
		},
	}
	mod := desktopRuntimeModule{}
	found, err := mod.invokeDesktopTool(context.Background(), turn, "desktop", map[string]any{"action": "cap_search", "query": "note"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(found, "skill_id=draft.note") || !strings.Contains(found, "source=hub") {
		t.Fatalf("search:\n%s", found)
	}
	out, err := mod.invokeDesktopTool(context.Background(), turn, "desktop", map[string]any{
		"action": "cap_install", "skill_id": "draft.note", "source": "hub",
	})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := mod.invokeDesktopTool(context.Background(), turn, "desktop", map[string]any{"action": "cap_list"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "draft-note") || !strings.Contains(listed, "draft-note") {
		t.Fatalf("install %q\nlist %q", out, listed)
	}
}

type capMarketErr string

func (e capMarketErr) Error() string { return string(e) }
