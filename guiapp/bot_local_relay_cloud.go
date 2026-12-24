package guiapp

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// CloudAgentLocalAccessState is the cloud agent's access to this
// computer.
//
// The two permissions belong to the cloud agent alone: ask (the default),
// full or denied. The whitelist is shared: it says which folders and
// hosts the person opened on this computer, and every caller reads it.
// That is why the settings page says so next to the lists.
type CloudAgentLocalAccessState struct {
	// Files is the cloud agent's access to the local files:
	// ask, full or denied.
	Files string `json:"files"`
	// Network is the cloud agent's access to this computer's network:
	// ask, full or denied.
	Network string `json:"network"`
	// Roots are the shared allowed folders.
	Roots []localrelay.Root `json:"roots"`
	// NetAllow are the shared allowed hosts: "192.168.1.0/24",
	// "10.0.0.5:22", "gpu.lab:22,8888", "*.lan".
	NetAllow []string `json:"net_allow"`
	// Online says whether the relay link to the server is up.
	Online bool `json:"online"`
}

// GetCloudAgentLocalAccess reads the cloud agent's access and the shared
// whitelist from this computer's policy file.
func (a *App) GetCloudAgentLocalAccess() (*CloudAgentLocalAccessState, error) {
	s := loadLocalRelaySettings()
	acc := s.Callers[string(localrelay.CallerCloudAgent)]
	out := &CloudAgentLocalAccessState{
		Files:    string(acc.Files),
		Network:  string(acc.Network),
		Roots:    s.Roots,
		NetAllow: s.NetAllow,
	}
	if out.Files == "" {
		out.Files = string(localrelay.AccessModeAsk)
	}
	if out.Network == "" {
		out.Network = string(localrelay.AccessModeAsk)
	}
	localRelayState.mu.Lock()
	out.Online = localRelayState.connected
	localRelayState.mu.Unlock()
	return out, nil
}

// SaveCloudAgentLocalAccess stores the cloud agent's access and the
// shared whitelist.
//
// Only the cloud agent's own bucket is touched; the MBot caller's bucket
// and the other settings stay as they are. The whitelist is shared, so
// writing it changes what the other callers may use without asking.
func (a *App) SaveCloudAgentLocalAccess(in CloudAgentLocalAccessState) (*CloudAgentLocalAccessState, error) {
	files := localrelay.AccessMode(strings.TrimSpace(in.Files))
	switch files {
	case localrelay.AccessModeAsk, localrelay.AccessModeFull, localrelay.AccessModeDenied:
	default:
		return nil, fmt.Errorf("本地文件权限只能是询问、完全控制或禁止")
	}
	network := localrelay.AccessMode(strings.TrimSpace(in.Network))
	switch network {
	case localrelay.AccessModeAsk, localrelay.AccessModeFull, localrelay.AccessModeDenied:
	default:
		return nil, fmt.Errorf("内网访问权限只能是询问、完全控制或禁止")
	}
	roots := make([]localrelay.Root, 0, len(in.Roots))
	for _, r := range in.Roots {
		p := localrelay.ExpandHome(r.Path, localRelayHome())
		if strings.TrimSpace(p) == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("文件夹要写完整路径：%s", r.Path)
		}
		roots = append(roots, localrelay.Root{Path: p, Write: r.Write})
	}
	localRelaySettingsMu.Lock()
	s := loadLocalRelaySettingsLocked()
	if s.Callers == nil {
		s.Callers = map[string]localrelay.CallerAccess{}
	}
	s.Callers[string(localrelay.CallerCloudAgent)] = localrelay.CallerAccess{Files: files, Network: network}
	s.Roots = roots
	s.NetAllow = in.NetAllow
	err := saveLocalRelaySettingsLocked(s)
	localRelaySettingsMu.Unlock()
	if err != nil {
		return nil, err
	}
	// A question of the cloud agent that the new permission already answers
	// is released (full allows it, denied refuses it); the MBot's questions
	// and the other kind of access keep waiting.
	saved := loadLocalRelaySettings()
	settleLocalRelayPromptsFor(saved, localrelay.CallerCloudAgent)
	settleLocalACPPermissionsFor(saved, localrelay.CallerCloudAgent)
	a.startLocalRelay()
	nudgeLocalRelay()
	return a.GetCloudAgentLocalAccess()
}
