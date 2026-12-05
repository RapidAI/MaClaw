package guiapp

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// DesktopEnvComputer is one computer the signed-in account owns on the Hub.
// A computer this GUI registered — a macOS console, or the iOS Simulator on
// it — is one of them, and the device kind tells which. The agent of a bot
// still runs on a server; the screen comes from one of these.
type DesktopEnvComputer struct {
	// NodeID is the Hub node of that computer.
	NodeID string `json:"node_id"`
	// ServerID is the Hub server record of that computer, when it has one.
	ServerID string `json:"server_id"`
	// Name is the machine name the owner sees.
	Name string `json:"name"`
	// Online is true while the tunnel of that computer is up.
	Online bool `json:"online"`
	// Active is true while a bot holds that computer.
	Active bool `json:"active"`
	// DeviceKind is what the computer drives: "macos" or "ios_simulator".
	// Empty is a container node.
	DeviceKind string `json:"device_kind,omitempty"`
	// WithSrv is true when MaClawSrv also runs on that machine.
	WithSrv bool `json:"with_srv"`
}

// GetDesktopEnvComputers lists the computers this account owns on the Hub.
// The create-bot dialog offers them, so the user can pick the computer the
// new bot drives.
func (a *App) GetDesktopEnvComputers() ([]DesktopEnvComputer, error) {
	var out struct {
		Enabled bool                 `json:"enabled"`
		Nodes   []hubSelfDesktopNode `json:"nodes"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/desktop-node", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	computers := make([]DesktopEnvComputer, 0, len(out.Nodes))
	for _, node := range out.Nodes {
		id := strings.TrimSpace(node.NodeID)
		if id == "" {
			continue
		}
		computers = append(computers, DesktopEnvComputer{
			NodeID:     id,
			ServerID:   node.ServerID,
			Name:       node.Name,
			Online:     node.Online,
			Active:     node.Active,
			DeviceKind: node.DeviceKind,
			WithSrv:    node.WithSrv != nil && *node.WithSrv,
		})
	}
	return computers, nil
}
