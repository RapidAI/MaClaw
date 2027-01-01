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
	// Platform is the host OS reported by the computer (e.g. "windows",
	// "darwin", "linux"), distinguishing physical Windows hosts from
	// PocketNT Windows containers.
	Platform string `json:"platform,omitempty"`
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
		if node.NoDesktop {
			// A private service without a desktop shows no screen, so it is
			// not a computer a bot can drive. GetSelfDesktopServices lists it.
			continue
		}
		computers = append(computers, DesktopEnvComputer{
			NodeID:     id,
			ServerID:   node.ServerID,
			Name:       node.Name,
			Online:     node.Online,
			Active:     node.Active,
			DeviceKind: node.DeviceKind,
			Platform:   node.Platform,
			WithSrv:    node.WithSrv != nil && *node.WithSrv,
		})
	}
	return computers, nil
}

// DesktopEnvService is one private service the signed-in account owns on the
// Hub. It runs bots but has no desktop of its own, so it shows no screen: a
// bot can run there, but the service cannot be picked as the computer a bot
// drives.
type DesktopEnvService struct {
	// NodeID is the Hub node of that service.
	NodeID string `json:"node_id"`
	// Name is the machine name the owner reads as the service name.
	Name string `json:"name"`
	// Online is true while the tunnel of that service is up.
	Online bool `json:"online"`
	// WithSrv is true when MaClawSrv runs on that machine.
	WithSrv bool `json:"with_srv"`
}

// GetSelfDesktopServices lists the private services this account owns on the
// Hub that have no desktop of their own. They are the account's own nodes,
// so the create-bot dialog can show them beside the computers: the service
// is there, and it says why it cannot be picked.
func (a *App) GetSelfDesktopServices() ([]DesktopEnvService, error) {
	var out struct {
		Enabled bool                 `json:"enabled"`
		Nodes   []hubSelfDesktopNode `json:"nodes"`
	}
	if err := a.desktopBotCall(context.Background(), http.MethodGet, "/api/v1/bots/desktop-node", nil, &out, 20*time.Second); err != nil {
		return nil, err
	}
	services := make([]DesktopEnvService, 0, len(out.Nodes))
	for _, node := range out.Nodes {
		if !node.NoDesktop {
			continue
		}
		id := strings.TrimSpace(node.NodeID)
		if id == "" {
			continue
		}
		services = append(services, DesktopEnvService{
			NodeID:  id,
			Name:    node.Name,
			Online:  node.Online,
			WithSrv: node.WithSrv != nil && *node.WithSrv,
		})
	}
	return services, nil
}
