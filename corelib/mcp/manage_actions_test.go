package mcp

import (
	"strings"
	"testing"
)

// TestManageMCPActionsCatalogIsValid keeps the single source of truth clean:
// every action needs a name, a brief, and no duplicates.
func TestManageMCPActionsCatalogIsValid(t *testing.T) {
	seen := make(map[string]bool, len(ManageMCPActions))
	for _, action := range ManageMCPActions {
		if strings.TrimSpace(action.Name) == "" {
			t.Fatal("catalog contains an action with an empty name")
		}
		if strings.TrimSpace(action.Brief) == "" {
			t.Errorf("action %q has an empty brief", action.Name)
		}
		if seen[action.Name] {
			t.Errorf("duplicate action %q in catalog", action.Name)
		}
		seen[action.Name] = true
		if !ManageMCPActionIsValid(action.Name) {
			t.Errorf("ManageMCPActionIsValid does not recognize catalog action %q", action.Name)
		}
	}
	if len(seen) < 6 {
		t.Fatalf("catalog unexpectedly small: %d actions", len(seen))
	}
}

// TestManageMCPDescriptionListsEveryAction pins that the model-facing
// description (and therefore the unknown-action error) names every action,
// and that it steers bulk JSON imports to import_mcp_servers instead of
// inventing an install action.
func TestManageMCPDescriptionListsEveryAction(t *testing.T) {
	desc := ManageMCPDescription()
	for _, action := range ManageMCPActionNames() {
		if !strings.Contains(desc, action) {
			t.Errorf("description does not mention action %q", action)
		}
	}
	if !strings.Contains(desc, "import_mcp_servers") {
		t.Fatal("description should steer JSON imports to import_mcp_servers")
	}
	if !strings.Contains(desc, "config.db") {
		t.Fatal("description should warn against direct config.db edits")
	}
	got := ManageMCPUnknownActionError("bogus")
	for _, action := range ManageMCPActionNames() {
		if !strings.Contains(got, action) {
			t.Errorf("unknown-action error does not list action %q: %s", action, got)
		}
	}
}

// TestNormalizeManageMCPActionAliases pins the alias funnel. "install" maps
// to add: adding a server by url/command IS the install path for MCP; bulk
// JSON imports stay on import_mcp_servers.
func TestNormalizeManageMCPActionAliases(t *testing.T) {
	cases := map[string]string{
		"  LIST ":     "list",
		"Servers":     "list",
		"状态":          "list",
		"create":      "add",
		"register":    "add",
		"install":     "add",
		"install_loc": "install_loc", // near-miss stays verbatim for the error
		"添加":          "add",
		"安装":          "add",
		"delete":      "remove",
		"uninstall":   "remove",
		"rm":          "remove",
		"删除":          "remove",
		"start":       "enable",
		"启用":          "enable",
		"stop":        "disable",
		"禁用":          "disable",
		"auto_start":  "set_autostart",
		"autostart":   "set_autostart",
		"check":       "health_check",
		"健康检查":        "health_check",
		"list_tools":  "tools",
		"工具":          "tools",
	}
	for input, want := range cases {
		if got := NormalizeManageMCPAction(input); got != want {
			t.Errorf("NormalizeManageMCPAction(%q) = %q, want %q", input, got, want)
		}
	}
}
