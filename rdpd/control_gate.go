package rdpd

import (
	"sync"
)

// DesktopSessionRole defines unified control roles shared by human remote control
// and MBot desktop automation so both paths enforce the exact same permission
// and single-writer lease contract.
type DesktopSessionRole string

const (
	RoleObserver      DesktopSessionRole = "observer"
	RoleHumanTakeover DesktopSessionRole = "human_takeover"
	RoleMBotAgent     DesktopSessionRole = "mbot_agent"
)

// DesktopInputAuthz describes the outcome of checking an input request against
// the current grant permission and single-writer takeover lease.
type DesktopInputAuthz struct {
	Allowed bool
	Code    string // "" | "PERMISSION_DENIED" | "LEASE_HELD_BY_HUMAN" | "LEASE_EXPIRED"
	Message string
}

// DesktopControlGate arbitrates input access between human remote-control
// sessions and MBot automation agents on the same desktop.
//
// Rules:
//   - observer (or canInput == false): NEVER allowed to inject input.
//   - human_takeover (canInput == true): preempts MBot lease immediately.
//   - mbot_agent (canInput == true): allowed ONLY when no active human_takeover
//     lease is held on this desktop.
type DesktopControlGate struct {
	mu            sync.Mutex
	activeHumanID string
	humanRefs     int
	activeMBotID  string
}

// NewDesktopControlGate constructs a DesktopControlGate.
func NewDesktopControlGate() *DesktopControlGate {
	return &DesktopControlGate{}
}

// AcquireHumanTakeover grants exclusive human input control and pauses MBot input.
// Repeated acquisitions with the same sessionID (e.g. multi-monitor concurrent
// streams of one remote-control session) are ref-counted so closing a secondary
// monitor window never revokes the primary monitor's lease.
func (g *DesktopControlGate) AcquireHumanTakeover(sessionID string, canInput bool) DesktopInputAuthz {
	if !canInput {
		return DesktopInputAuthz{Allowed: false, Code: "PERMISSION_DENIED", Message: "当前权限仅支持查看"}
	}
	g.mu.Lock()
	if g.activeHumanID == sessionID && g.humanRefs > 0 {
		g.humanRefs++
	} else {
		g.activeHumanID = sessionID
		g.humanRefs = 1
	}
	g.mu.Unlock()
	return DesktopInputAuthz{Allowed: true}
}

// ReleaseHumanTakeover releases one ref of the human takeover lock; MBot may
// resume only after the last stream for that session closes.
func (g *DesktopControlGate) ReleaseHumanTakeover(sessionID string) {
	g.mu.Lock()
	if g.activeHumanID == sessionID {
		g.humanRefs--
		if g.humanRefs <= 0 {
			g.activeHumanID = ""
			g.humanRefs = 0
		}
	}
	g.mu.Unlock()
}

// AuthorizeInput checks whether the caller (human OR mbot_agent) may inject
// mouse/keyboard/text events right now.
func (g *DesktopControlGate) AuthorizeInput(role DesktopSessionRole, sessionID string, canInput bool) DesktopInputAuthz {
	if !canInput || role == RoleObserver {
		return DesktopInputAuthz{
			Allowed: false,
			Code:    "PERMISSION_DENIED",
			Message: "当前权限仅支持查看",
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch role {
	case RoleHumanTakeover:
		if g.activeHumanID != "" && g.activeHumanID != sessionID {
			return DesktopInputAuthz{
				Allowed: false,
				Code:    "LEASE_HELD_BY_HUMAN",
				Message: "已有其他人工控制端正在接管此桌面",
			}
		}
		return DesktopInputAuthz{Allowed: true}
	case RoleMBotAgent:
		if g.activeHumanID != "" {
			return DesktopInputAuthz{
				Allowed: false,
				Code:    "LEASE_HELD_BY_HUMAN",
				Message: "人工正在接管桌面，MBot 输入已暂停",
			}
		}
		g.activeMBotID = sessionID
		return DesktopInputAuthz{Allowed: true}
	default:
		return DesktopInputAuthz{
			Allowed: false,
			Code:    "PERMISSION_DENIED",
			Message: "未知会话角色，拒绝输入操作",
		}
	}
}
