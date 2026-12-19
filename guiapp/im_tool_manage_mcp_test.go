package guiapp

import (
	"context"
	"strings"
	"testing"

	corelib "github.com/RapidAI/CodeClaw/corelib"
	mcputil "github.com/RapidAI/CodeClaw/corelib/mcp"
)

// TestToolManageMCPAllCanonicalActionsHandled verifies the GUI dispatcher has
// a handler for every action in the mcputil.ManageMCPActions catalog. If a new
// action is added to the single source of truth but not to the switch, this
// fails — the same contract TestToolManageSkill_AllCanonicalActionsHandled
// pins for manage_skill.
func TestToolManageMCPAllCanonicalActionsHandled(t *testing.T) {
	h := &IMMessageHandler{app: &App{}}
	for _, action := range mcputil.ManageMCPActionNames() {
		got := h.toolManageMCP(context.Background(), map[string]interface{}{"action": action}, nil)
		if strings.Contains(got, "未知 manage_mcp action") {
			t.Errorf("GUI dispatcher has no handler for canonical action %q: %s", action, got)
		}
	}
}

func TestToolManageMCPUnknownActionListsActions(t *testing.T) {
	h := &IMMessageHandler{app: &App{}}
	got := h.toolManageMCP(context.Background(), map[string]interface{}{"action": "bogus"}, nil)
	if !strings.Contains(got, "未知 manage_mcp action") {
		t.Fatalf("expected unknown action error, got %q", got)
	}
	for _, action := range mcputil.ManageMCPActionNames() {
		if !strings.Contains(got, action) {
			t.Errorf("error message should contain action %q, got %q", action, got)
		}
	}
}

func TestToolManageMCPAddArgumentValidation(t *testing.T) {
	h := &IMMessageHandler{app: &App{}}
	cases := []struct {
		label string
		args  map[string]interface{}
		want  string
	}{
		{"missing name", map[string]interface{}{"action": "add", "url": "http://127.0.0.1:9/mcp"}, "缺少 name 参数"},
		{"missing target", map[string]interface{}{"action": "add", "name": "n"}, "缺少 url 或 command 参数"},
		{"both targets", map[string]interface{}{"action": "add", "name": "n", "url": "http://127.0.0.1:9/mcp", "command": "npx"}, "只能二选一"},
		{"bad auth type", map[string]interface{}{"action": "add", "name": "n", "url": "http://127.0.0.1:9/mcp", "auth_type": "oauth"}, "auth_type 只支持 none/api_key/bearer"},
	}
	for _, tc := range cases {
		got := h.toolManageMCP(context.Background(), tc.args, nil)
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want it to contain %q", tc.label, got, tc.want)
		}
	}
}

// TestToolManageMCPListMasksAuthSecret pins that a listed server's auth
// secret never reaches model context — presence only.
func TestToolManageMCPListMasksAuthSecret(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	registry := NewMCPRegistry(app)
	app.mcpRegistry = registry
	if _, err := registry.register(corelib.MCPServerEntry{
		ID: "secretive", Name: "Secretive",
		EndpointURL: "http://127.0.0.1:9/mcp",
		AuthType:    "bearer", AuthSecret: "super-secret-value",
	}, false); err != nil {
		t.Fatalf("register: %v", err)
	}
	h := &IMMessageHandler{app: app}
	got := h.toolManageMCP(context.Background(), map[string]interface{}{"action": "list"}, nil)
	if strings.Contains(got, "super-secret-value") {
		t.Fatalf("auth secret leaked into model context: %q", got)
	}
	if !strings.Contains(got, "Secretive") || !strings.Contains(got, "已设置") {
		t.Fatalf("list should show the server and secret presence, got %q", got)
	}
}

// TestToolManageMCPEnableDisableRefuseRemoteEntry pins the local-only
// lifecycle boundary: MCPServerEntry has no Disabled field, so enable/disable
// on a remote server must explain the boundary instead of failing obscurely.
func TestToolManageMCPEnableDisableRefuseRemoteEntry(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	registry := NewMCPRegistry(app)
	app.mcpRegistry = registry
	if _, err := registry.register(corelib.MCPServerEntry{
		ID: "remote-only", Name: "RemoteOnly", EndpointURL: "http://127.0.0.1:9/mcp",
	}, false); err != nil {
		t.Fatalf("register: %v", err)
	}
	h := &IMMessageHandler{app: app}
	for _, action := range []string{"enable", "disable"} {
		got := h.toolManageMCP(context.Background(), map[string]interface{}{"action": action, "server_id": "RemoteOnly"}, nil)
		if !strings.Contains(got, "只适用于本地 stdio") {
			t.Errorf("%s on remote entry: got %q, want the local-only boundary text", action, got)
		}
	}
}

// TestToolManageMCPToggleLocalEntryFlipsDisabled pins the local toggle path:
// disable flips the entry's Disabled flag through UpdateLocalMCPServer and
// stops the runtime; enable flips it back and reports the async start.
func TestToolManageMCPToggleLocalEntryFlipsDisabled(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	registry := NewMCPRegistry(app)
	app.mcpRegistry = registry
	entry := corelib.LocalMCPServerEntry{
		ID: "local-toggle", Name: "LocalToggle", Command: "noop",
		Source: corelib.MCPSourceManual,
	}
	if err := registry.RegisterLocal(entry); err != nil {
		t.Fatalf("register local: %v", err)
	}
	h := &IMMessageHandler{app: app}
	got := h.toolManageMCP(context.Background(), map[string]interface{}{"action": "disable", "server_id": "LocalToggle"}, nil)
	if !strings.Contains(got, "已禁用") {
		t.Fatalf("disable output = %q", got)
	}
	if stored := registry.findLocalServer("local-toggle"); stored == nil || !stored.Disabled {
		t.Fatalf("disable did not persist the Disabled flag: %+v", stored)
	}
	got = h.toolManageMCP(context.Background(), map[string]interface{}{"action": "enable", "server_id": "local-toggle"}, nil)
	if !strings.Contains(got, "已启用") {
		t.Fatalf("enable output = %q", got)
	}
	if stored := registry.findLocalServer("local-toggle"); stored == nil || stored.Disabled {
		t.Fatalf("enable did not clear the Disabled flag: %+v", stored)
	}
	// Disable again, then disable once more: the second consecutive disable
	// is a no-op answer, not an error — the model should learn the state
	// without a mutation.
	got = h.toolManageMCP(context.Background(), map[string]interface{}{"action": "disable", "server_id": "local-toggle"}, nil)
	if !strings.Contains(got, "已禁用") || strings.Contains(got, "已经是") {
		t.Fatalf("second disable output = %q", got)
	}
	got = h.toolManageMCP(context.Background(), map[string]interface{}{"action": "disable", "server_id": "local-toggle"}, nil)
	if !strings.Contains(got, "已经是已禁用") {
		t.Fatalf("repeat disable output = %q", got)
	}
	// A tools listing must not start a disabled entry on demand.
	got = h.toolManageMCP(context.Background(), map[string]interface{}{"action": "tools", "server_id": "local-toggle"}, nil)
	if !strings.Contains(got, "已被禁用") {
		t.Fatalf("tools on disabled entry output = %q", got)
	}
}

// TestToolManageMCPAddLocalPersistsEntry pins the local add path through the
// dispatcher: a policy-rejected working_dir never reaches the registry, and a
// valid entry persists with AutoStart=false (registration never auto-starts a
// local process — the dedicated autostart toggle is the only path that flips
// it).
func TestToolManageMCPAddLocalPersistsEntry(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	registry := NewMCPRegistry(app)
	app.mcpRegistry = registry
	h := &IMMessageHandler{app: app}

	rejected := h.toolManageMCP(context.Background(), map[string]interface{}{
		"action": "add", "name": "bad-dir", "command": "noop",
		"working_dir": "C:\\bad\ndir",
	}, nil)
	if !strings.Contains(rejected, "working_dir 被拒绝") {
		t.Fatalf("control-character working_dir output = %q", rejected)
	}
	for _, s := range registry.ListLocalServers() {
		if s.Name == "bad-dir" {
			t.Fatalf("rejected entry was persisted anyway: %+v", s)
		}
	}

	got := h.toolManageMCP(context.Background(), map[string]interface{}{
		"action": "add", "name": "persisted", "command": "noop",
		"args": []interface{}{"-y", "@demo/mcp"},
	}, nil)
	if !strings.Contains(got, "已注册本地 stdio MCP Server") {
		t.Fatalf("add local output = %q", got)
	}
	var stored *corelib.LocalMCPServerEntry
	for i, s := range registry.ListLocalServers() {
		if s.Name == "persisted" {
			stored = &registry.ListLocalServers()[i]
			break
		}
	}
	if stored == nil {
		t.Fatal("valid local entry was not persisted")
	}
	if stored.AutoStart {
		t.Fatal("registration must not opt the entry into AutoStart")
	}
	if len(stored.Args) != 2 || stored.Args[1] != "@demo/mcp" {
		t.Fatalf("args not persisted: %v", stored.Args)
	}
}

// TestToolManageMCPAddRemoteRejectsBadEndpoint pins that a model-supplied
// endpoint goes through the shared ValidateRemoteEndpoint policy.
func TestToolManageMCPAddRemoteRejectsBadEndpoint(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	registry := NewMCPRegistry(app)
	app.mcpRegistry = registry
	h := &IMMessageHandler{app: app}
	got := h.toolManageMCP(context.Background(), map[string]interface{}{
		"action": "add", "name": "broken", "url": "not-a-url",
	}, nil)
	if !strings.Contains(got, "注册远端 MCP Server 失败") || !strings.Contains(got, "endpoint_url") {
		t.Fatalf("bad endpoint output = %q", got)
	}
	for _, s := range registry.ListServers() {
		if s.Name == "broken" {
			t.Fatalf("rejected remote entry was persisted anyway: %+v", s)
		}
	}
}
