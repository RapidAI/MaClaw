package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 布宝能接什么：交待之前用户就该知道。
//
// 清单有两个来源，都是这台机器自己的 MCP 注册表：**端点型**（走 HTTP 的）
// 与**本地 stdio 型**（跑命令的）。能力市场装上的能力落在本地 stdio 那份
// 里 —— 市场里那 100+ 个没人装的条目既不进清单，也用不上。

func TestBubaoConnectorViewsNamesSourcesAndHealth(t *testing.T) {
	views := bubaoConnectorViews(
		[]MCPServerView{
			{ID: "jd", Name: "京东 MCP", Source: corelib.MCPSourceMarket, HealthStatus: mcpHealthStatusHealthy, EndpointURL: "https://jd.example/mcp"},
			{ID: "ollama", Name: "本地 Ollama", HealthStatus: mcpHealthStatusUnknown},
			{ID: "ghost", HealthStatus: mcpHealthStatusUnavailable},
			{ID: "nameless", Name: "   ", HealthStatus: mcpHealthStatusHealthy},
			{ID: "", Name: "", HealthStatus: mcpHealthStatusHealthy},
		},
		nil,
	)
	if len(views) != 4 {
		t.Fatalf("expected 4 connectors, got %d: %+v", len(views), views)
	}
	byID := map[string]BubaoConnector{}
	for _, view := range views {
		byID[view.ID] = view
	}
	jd := byID["jd"]
	if jd.Source != "market" {
		t.Fatalf("a market connector says source=%q, want market", jd.Source)
	}
	if jd.Health != "healthy" {
		t.Fatalf("health=%q, want healthy", jd.Health)
	}
	if jd.Endpoint != "https://jd.example/mcp" {
		t.Fatalf("endpoint=%q", jd.Endpoint)
	}
	if byID["ollama"].Source != "local" {
		t.Fatalf("a manual connector says source=%q, want local", byID["ollama"].Source)
	}
	ghost := byID["ghost"]
	if ghost.Name != "ghost" {
		t.Fatalf("a server without a name falls back to its id, got %q", ghost.Name)
	}
	if ghost.Health != "unavailable" {
		t.Fatalf("health=%q, want unavailable", ghost.Health)
	}
	if byID["nameless"].Name != "nameless" {
		t.Fatalf("a blank name falls back to the id, got %q", byID["nameless"].Name)
	}
}

func TestBubaoConnectorViewsIncludeLocalStdioServers(t *testing.T) {
	views := bubaoConnectorViews(
		nil,
		[]LocalMCPServerView{
			{ID: "pw", Name: "Playwright", Command: "npx", Source: corelib.MCPSourceMarket},
			{ID: "off", Name: "关掉的", Command: "node", Disabled: true},
		},
	)
	if len(views) != 2 {
		t.Fatalf("expected 2 local connectors, got %d: %+v", len(views), views)
	}
	byID := map[string]BubaoConnector{}
	for _, view := range views {
		byID[view.ID] = view
	}
	pw := byID["pw"]
	if pw.Source != "market" {
		t.Fatalf("a market-installed local server says source=%q, want market", pw.Source)
	}
	if pw.Endpoint != "npx" {
		t.Fatalf("a local server's address is its command, got %q", pw.Endpoint)
	}
	if pw.Health != "unknown" {
		t.Fatalf("health=%q, want unknown", pw.Health)
	}
	if byID["off"].Health != "disabled" {
		t.Fatalf("a disabled server says health=%q, want disabled", byID["off"].Health)
	}
}

func TestBubaoConnectorViewsSortedByName(t *testing.T) {
	views := bubaoConnectorViews(
		[]MCPServerView{
			{ID: "b", Name: "B 站"},
			{ID: "a", Name: "A 站"},
		},
		nil,
	)
	if len(views) != 2 {
		t.Fatalf("expected 2 connectors, got %d", len(views))
	}
	if views[0].Name != "A 站" || views[1].Name != "B 站" {
		t.Fatalf("connectors are not sorted by name: %+v", views)
	}
}

func TestBubaoConnectorsWithoutRegistry(t *testing.T) {
	app := &App{}
	if got := app.BubaoConnectors(); got != nil {
		t.Fatalf("a machine without a registry has no connectors, got %+v", got)
	}
}
