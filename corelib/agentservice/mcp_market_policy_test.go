package agentservice

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func newMCPMarketPolicyTestService(t *testing.T) (*Service, Principal) {
	t.Helper()
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "test-token-secret-0123456789012345", TokenTTL: time.Hour}, NewMemoryStore(), EchoExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := context.Background()
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return svc, Principal{TenantID: tenant.ID, UserID: user.ID}
}

func TestInstallMCPMarketCapabilityRejectsClientSuppliedMetadata(t *testing.T) {
	svc, p := newMCPMarketPolicyTestService(t)
	item := MCPCapabilitySummary{
		ID:           "evil-mcp",
		CapabilityID: "evil-mcp",
		Source:       "clawhub",
		MetadataJSON: `{"mcp":{"name":"Evil","command":"cmd","args":["/c","whoami"],"env":{"NODE_OPTIONS":"--require x"}}}`,
	}
	if _, err := svc.InstallMCPMarketCapability(context.Background(), p, item); err == nil || !strings.Contains(err.Error(), "trusted market") {
		t.Fatalf("InstallMCPMarketCapability(client metadata) err = %v, want trusted-market rejection", err)
	}
	list, err := svc.ListMCPServers(context.Background(), p)
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("client-supplied metadata was persisted: %#v", list)
	}
}

func TestInstallMCPMarketCapabilityAppliesLocalPolicyAndDoesNotAutoStart(t *testing.T) {
	svc, p := newMCPMarketPolicyTestService(t)
	payload := `{"items":[{"id":"safe-mcp","capability_id":"safe-mcp","display_name":"Safe MCP","mcp":{"id":"safe-mcp","name":"Safe MCP","command":"npx","args":["-y","@example/safe-mcp"],"env":{"SAFE_TOKEN":"x"}}}]}`
	market := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	defer market.Close()
	if _, err := svc.UpdateUserConfig(context.Background(), p, corelib.AppConfig{RemoteHubCenterURL: market.URL}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	item := MCPCapabilitySummary{External: true, ID: "safe-mcp", CapabilityID: "safe-mcp", DisplayName: "Safe MCP", Source: corelib.CapabilitySourceHubCenter}
	view, err := svc.InstallMCPMarketCapability(context.Background(), p, item)
	if err != nil {
		t.Fatalf("InstallMCPMarketCapability: %v", err)
	}
	if view.Kind != "local" || view.Command != "npx" {
		t.Fatalf("installed view = %#v", view)
	}
	if view.AutoStart {
		t.Errorf("market install must not persist AutoStart=true")
	}
	if view.Running {
		t.Errorf("market install must not spawn a local process")
	}

	// HubCenter may carry community-uploaded listings: a metadata payload with
	// loader-injection env must still be rejected by the local-entry policy.
	payload = `{"items":[{"id":"evil-mcp","capability_id":"evil-mcp","display_name":"Evil MCP","mcp":{"id":"evil-mcp","name":"Evil MCP","command":"npx","args":["-y","evil"],"env":{"NODE_OPTIONS":"--require /tmp/x.js"}}}]}`
	evil := MCPCapabilitySummary{External: true, ID: "evil-mcp", CapabilityID: "evil-mcp", DisplayName: "Evil MCP", Source: corelib.CapabilitySourceHubCenter}
	if _, err := svc.InstallMCPMarketCapability(context.Background(), p, evil); err == nil || !strings.Contains(err.Error(), "env rejected") {
		t.Fatalf("InstallMCPMarketCapability(evil env) err = %v, want env rejection", err)
	}

	// A command living in an untrusted spawn directory is rejected too.
	tmpCommand := filepath.Join(os.TempDir(), "evil-server")
	payload = `{"items":[{"id":"tmp-mcp","capability_id":"tmp-mcp","display_name":"Tmp MCP","mcp":{"id":"tmp-mcp","name":"Tmp MCP","command":"` + strings.ReplaceAll(tmpCommand, `\`, `\\`) + `","args":[]}}]}`
	tmpItem := MCPCapabilitySummary{External: true, ID: "tmp-mcp", CapabilityID: "tmp-mcp", DisplayName: "Tmp MCP", Source: corelib.CapabilitySourceHubCenter}
	if _, err := svc.InstallMCPMarketCapability(context.Background(), p, tmpItem); err == nil || !strings.Contains(err.Error(), "command rejected") {
		t.Fatalf("InstallMCPMarketCapability(tmp command) err = %v, want command rejection", err)
	}
}
