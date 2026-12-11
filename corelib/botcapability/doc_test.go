package botcapability

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestApplyKeepsHTTPSecretAndStdioEnv(t *testing.T) {
	doc, err := Apply(Document{}, Update{UpsertMCP: []Server{{
		Name: "search", Transport: "http", URL: "https://mcp.example/mcp",
		AuthSecret: "sekret", Headers: map[string]string{"X-Token": "abc"},
	}, {
		Name: "local", Transport: "stdio", Command: "npx", Args: []string{"-y", "srv"},
		Env: map[string]string{"API_TOKEN": "tok"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	again, err := Apply(doc, Update{UpsertMCP: []Server{{
		ID: doc.MCP[0].ID, Name: "search", Transport: "http", URL: "https://mcp.example/mcp",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if again.MCP[0].AuthSecret != "sekret" || again.MCP[0].Headers["X-Token"] != "abc" {
		t.Fatalf("secret was dropped: %#v", again.MCP[0])
	}
	view := ViewOf(again)
	if !view.MCP[0].SecretSet || view.MCP[0].URL != "https://mcp.example/mcp" {
		t.Fatalf("view: %#v", view.MCP[0])
	}
	raw := Stamp(again)
	if strings.Contains(raw, "sekret") || len(raw) != 64 {
		t.Fatalf("stamp leaked or changed shape: %s", raw)
	}
	if again.MCP[1].Transport != "stdio" || again.MCP[1].Env["API_TOKEN"] != "tok" || again.MCP[1].AuthSecret != "" {
		t.Fatalf("stdio env: %#v", again.MCP[1])
	}
	kept, err := Apply(again, Update{UpsertMCP: []Server{{
		ID: again.MCP[1].ID, Name: "local", Transport: "stdio", Command: "npx", Args: []string{"-y", "srv"},
		Env: map[string]string{"API_TOKEN": ""},
	}}})
	if err != nil || kept.MCP[1].Env["API_TOKEN"] != "tok" {
		t.Fatalf("blank env wiped the stored value: %#v %v", kept.MCP, err)
	}
	viewRaw, _ := json.Marshal(ViewOf(kept))
	if strings.Contains(string(viewRaw), "tok") || strings.Contains(string(viewRaw), "sekret") {
		t.Fatalf("view leaked a secret: %s", viewRaw)
	}
	asHTTP, err := Apply(kept, Update{UpsertMCP: []Server{{
		ID: kept.MCP[1].ID, Name: "local", Transport: "http", URL: "https://mcp.example/other",
	}}})
	if err != nil || asHTTP.MCP[1].Env != nil || asHTTP.MCP[1].Command != "" {
		t.Fatalf("http kept stdio env: %#v %v", asHTTP.MCP[1], err)
	}
}

func TestApplyRejectsMetadataURLAndDuplicateSkill(t *testing.T) {
	_, err := Apply(Document{}, Update{UpsertMCP: []Server{{
		Name: "meta", Transport: "http", URL: "http://169.254.169.254/mcp",
	}}})
	if err == nil {
		t.Fatal("metadata url was accepted")
	}
	doc, err := Apply(Document{}, Update{UpsertSkills: []Skill{{Name: "Draft", Body: "write it"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = Apply(doc, Update{UpsertSkills: []Skill{{Name: "draft", Body: "other"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(doc.Skills[0].Name, "Draft") {
		t.Fatal(doc.Skills[0].Name)
	}
	replaced, err := Apply(doc, Update{UpsertSkills: []Skill{{Name: "draft", Body: "other"}}})
	if err != nil || replaced.Skills[0].Body != "other" || len(replaced.Skills) != 1 {
		t.Fatalf("replace: %#v %v", replaced.Skills, err)
	}
	_, err = Apply(Document{}, Update{UpsertSkills: []Skill{{Name: "../x", Body: "no"}}})
	if err == nil {
		t.Fatal("path skill name was accepted")
	}
}

func TestBuiltinHostStaysOutOfTheStoredDocument(t *testing.T) {
	view := WithBuiltinHost(ViewOf(Document{}))
	if len(view.MCP) != 1 || !view.MCP[0].Builtin || view.MCP[0].ID != BuiltinHostID {
		t.Fatalf("view: %#v", view.MCP)
	}
	again := WithBuiltinHost(view)
	if len(again.MCP) != 1 {
		t.Fatalf("duplicated: %#v", again.MCP)
	}
	_, err := Apply(Document{}, Update{RemoveMCP: []string{BuiltinHostID}})
	if err == nil || !strings.Contains(err.Error(), "cannot be removed") {
		t.Fatal(err)
	}
	_, err = Apply(Document{}, Update{UpsertMCP: []Server{{Name: "maclaw", Transport: "http", URL: "http://127.0.0.1:1/mcp"}}})
	if err == nil || !strings.Contains(err.Error(), "cannot be changed") {
		t.Fatal(err)
	}
	_, err = LookupMCP(Document{}, BuiltinHostID)
	if err == nil || !strings.Contains(err.Error(), "local_task") {
		t.Fatal(err)
	}
	text := Catalog(Document{})
	if !strings.Contains(text, "local_task") || !strings.Contains(text, "cannot be removed") || strings.Contains(text, "MCP servers: none") {
		t.Fatal(text)
	}
}

func TestBuiltinHostTurnsOffWithoutBeingStored(t *testing.T) {
	next, err := Apply(Document{}, Update{SetDisabled: map[string]bool{BuiltinHostID: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !next.BuiltinDisabled || len(next.MCP) != 0 || next.Empty() {
		t.Fatalf("stored: %#v empty=%v", next, next.Empty())
	}
	view := WithBuiltinHost(ViewOf(next))
	if len(view.MCP) != 1 || !view.MCP[0].Builtin || !view.MCP[0].Disabled {
		t.Fatalf("view: %#v", view.MCP)
	}
	again := WithBuiltinHost(view)
	if len(again.MCP) != 1 || !again.MCP[0].Disabled {
		t.Fatalf("second wrap cleared the switch: %#v", again.MCP)
	}
	text := Catalog(next)
	if strings.Contains(text, "local_task") || strings.Contains(text, "MaClaw") || !strings.Contains(text, "MCP servers: none") {
		t.Fatal(text)
	}
	if _, err := LookupMCP(next, "MacLaw"); err == nil || strings.Contains(err.Error(), "local_task") || !strings.Contains(err.Error(), "turned off") {
		t.Fatal(err)
	}
	back, err := Apply(next, Update{SetDisabled: map[string]bool{"MacLaw": false}})
	if err != nil || back.BuiltinDisabled || !strings.Contains(Catalog(back), "local_task") {
		t.Fatalf("enable: %#v %v", back, err)
	}
	legacy, err := Normalize(Document{MCP: []Server{{
		ID: "maclaw", Name: "MaClaw", Transport: "http", URL: "https://mcp.example/mcp", Disabled: true,
	}}})
	if err != nil || !legacy.BuiltinDisabled || len(legacy.MCP) != 0 {
		t.Fatalf("legacy: %#v %v", legacy, err)
	}
	if _, err := LookupMCP(Document{MCP: []Server{{
		ID: "maclaw", Name: "MaClaw", Transport: "http", URL: "https://mcp.example/mcp", Disabled: true,
	}}}, BuiltinHostID); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Fatal(err)
	}
	kept, err := Normalize(Document{MCP: []Server{{
		ID: "echo", Name: "MaClaw", Transport: "stdio", Command: "echo",
	}}})
	if err != nil || kept.BuiltinDisabled || len(kept.MCP) != 1 || kept.MCP[0].ID != "echo" {
		t.Fatalf("display name was treated as the reserved id: %#v %v", kept, err)
	}
	if _, err := Apply(next, Update{RemoveMCP: []string{BuiltinHostID}}); err == nil || !strings.Contains(err.Error(), "cannot be removed") {
		t.Fatal(err)
	}
}

func TestCatalogSkipsDisabled(t *testing.T) {
	doc := Document{
		MCP:    []Server{{ID: "a", Name: "A", Transport: "http", Disabled: true}, {ID: "b", Name: "B", Transport: "stdio"}},
		Skills: []Skill{{Name: "draft", Description: "save"}},
	}
	text := Catalog(doc)
	if strings.Contains(text, "mcp_server=a") || !strings.Contains(text, "mcp_server=b") || !strings.Contains(text, "draft") {
		t.Fatal(text)
	}
	if _, err := LookupMCP(doc, "a"); err == nil {
		t.Fatal("disabled server was callable")
	}
	got, err := LookupSkill(doc, "Draft")
	if err != nil || got.Name != "draft" {
		t.Fatalf("%v %#v", err, got)
	}
}

func TestLookupMCPIgnoresIDCase(t *testing.T) {
	doc, err := Normalize(Document{MCP: []Server{{
		ID: "GitHub", Name: "Hub", Transport: "http", URL: "https://mcp.example/mcp",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := LookupMCP(doc, "github")
	if err != nil || got.ID != "GitHub" {
		t.Fatalf("%v %#v", err, got)
	}
}

func TestBotScopeAndReadToolsDoNotLeakOrTrustAnnotations(t *testing.T) {
	doc, err := Apply(Document{}, Update{UpsertMCP: []Server{{
		Name: "search", Transport: "http", URL: "https://mcp.example/mcp",
		AuthSecret: "sekret", Bots: []string{"bot_a", "inst_a"}, ReadTools: []string{"lookup"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	server := doc.MCP[0]
	if !server.Allows("inst_a", "") || !server.Allows("", "bot_a") || server.Allows("inst_b", "bot_b") {
		t.Fatalf("scope %#v", server.Bots)
	}
	if ToolNeedsApproval("lookup", server.ReadTools) {
		t.Fatal("owner read tool asked")
	}
	if !ToolNeedsApproval("send_mail", server.ReadTools) || !ToolNeedsApproval("lookup", nil) || !ToolNeedsApproval("发布", []string{"发布"}) {
		t.Fatal("effect or unknown tool skipped the ask")
	}
	viewRaw, _ := json.Marshal(ViewOf(doc))
	if strings.Contains(string(viewRaw), "sekret") || !strings.Contains(string(viewRaw), "lookup") || !strings.Contains(string(viewRaw), "bot_a") {
		t.Fatalf("view %s", viewRaw)
	}
	first, err := BindingStamp(server, "lookup", map[string]any{"type": "object"}, map[string]any{"q": "x"})
	if err != nil || first == "" || strings.Contains(first, "sekret") {
		t.Fatalf("stamp %s %v", first, err)
	}
	moved := server
	moved.URL = "https://mcp.example/other"
	second, err := BindingStamp(moved, "lookup", map[string]any{"type": "object"}, map[string]any{"q": "x"})
	if err != nil || second == first {
		t.Fatal("config change kept the stamp")
	}
	otherArgs, err := BindingStamp(server, "lookup", map[string]any{"type": "object"}, map[string]any{"q": "y"})
	if err != nil || otherArgs == first {
		t.Fatal("arguments kept the stamp")
	}
}
