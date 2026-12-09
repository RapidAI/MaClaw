package guiapp

import (
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
)

// BubaoConnector is one thing 布宝 can plug into: a connector this machine
// can actually hand a job to.
//
// The list is this machine's MCP registry, in both of its shapes: the
// endpoint servers (MCPRegistry.ListServers) and the local stdio servers
// (ListLocalMCPServers). A capability installed from the capability market
// lands in the local stdio list — that is where the install writes it — so
// the market's installed items are in here too. The market's 100+ entries
// nobody installed are not: they are noise, and they are not usable either.
type BubaoConnector struct {
	// The registry id (stable key).
	ID string `json:"id"`
	// The operator-facing name ("京东 MCP").
	Name string `json:"name"`
	// Where it came from: "local" (added here), "market" (installed from the
	// capability market) or "project" (shipped with the project).
	Source string `json:"source"`
	// Its address: an endpoint url, or the command of a local server.
	Endpoint string `json:"endpoint,omitempty"`
	// The last health verdict: healthy | slow | degraded | unavailable |
	// unknown | disabled.
	Health string `json:"health"`
	// How many tools it offers.
	Tools int `json:"tools,omitempty"`
}

// BubaoConnectors lists the connectors 布宝 can use (Wails binding).
//
// It never fails: an empty list means this machine has no connector yet, and
// the workbench says so instead of pretending there is one.
func (a *App) BubaoConnectors() []BubaoConnector {
	if a == nil || a.mcpRegistry == nil {
		return nil
	}
	return bubaoConnectorViews(a.mcpRegistry.ListServers(), a.ListLocalMCPServers())
}

// bubaoConnectorViews turns the registry into the operator-facing list.
// The name is what the operator calls it; a server without a name falls
// back to its id, and a nameless id is not a connector at all.
func bubaoConnectorViews(servers []MCPServerView, locals []LocalMCPServerView) []BubaoConnector {
	out := make([]BubaoConnector, 0, len(servers)+len(locals))
	seen := make(map[string]bool, len(servers)+len(locals))
	add := func(id, name string, source corelib.MCPServerSource, address, health string, tools int) {
		id = strings.TrimSpace(id)
		if seen[id] {
			return
		}
		seen[id] = true
		label := strings.TrimSpace(name)
		if label == "" {
			label = id
		}
		if label == "" {
			return
		}
		out = append(out, BubaoConnector{
			ID:       id,
			Name:     label,
			Source:   bubaoConnectorSource(source),
			Endpoint: strings.TrimSpace(address),
			Health:   health,
			Tools:    tools,
		})
	}
	for _, server := range servers {
		add(
			server.ID,
			server.Name,
			server.Source,
			server.EndpointURL,
			string(normalizeMCPHealthStatus(server.HealthStatus)),
			len(server.Tools),
		)
	}
	for _, server := range locals {
		health := "unknown"
		if server.Disabled {
			health = "disabled"
		}
		add(server.ID, server.Name, server.Source, server.Command, health, 0)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// bubaoConnectorSource says where a connector came from.
func bubaoConnectorSource(source corelib.MCPServerSource) string {
	switch source {
	case corelib.MCPSourceMarket:
		return "market"
	case corelib.MCPSourceProject:
		return "project"
	default:
		return "local"
	}
}
