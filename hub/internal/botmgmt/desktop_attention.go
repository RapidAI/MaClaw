package botmgmt

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The attention reason is per bot already, so it is keyed by the owner even
// when an isolated bot's desktop user is passed in.
func desktopAttentionKey(tenantID, userID, botID string) string {
	owner, _ := desktop.SplitDesktopUser(userID)
	return desktopViewKey(tenantID, owner) + "\x00" + strings.TrimSpace(botID)
}

func (s *Service) noteDesktopAttention(tenantID, userID, botID, reason string) {
	if s == nil {
		return
	}
	botID = strings.TrimSpace(botID)
	reason = strings.TrimSpace(reason)
	if botID == "" || reason == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.botRuntimeClosedLocked(tenantID, userID, botID) {
		return
	}
	if s.desktopAttention == nil {
		s.desktopAttention = map[string]string{}
	}
	s.desktopAttention[desktopAttentionKey(tenantID, userID, botID)] = reason
}

func (s *Service) forgetDesktopAttention(tenantID, userID, botID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forgetDesktopAttentionLocked(tenantID, userID, botID)
}

func (s *Service) forgetDesktopAttentionLocked(tenantID, userID, botID string) {
	if s == nil || s.desktopAttention == nil {
		return
	}
	delete(s.desktopAttention, desktopAttentionKey(tenantID, userID, botID))
}

// DesktopAttention is the screen-handoff reason for this bot, if one is current.
func (s *Service) DesktopAttention(tenantID, userID, botID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.desktopAttention == nil {
		return ""
	}
	return strings.TrimSpace(s.desktopAttention[desktopAttentionKey(tenantID, userID, botID)])
}

// DesktopBotScan is the pending GUI scan popup for this bot, if one is current.
func (s *Service) DesktopBotScan(tenantID, userID, botID string) (string, string) {
	if s == nil {
		return "", ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, state := range s.desktopAdmits {
		if state == nil || state.botID != strings.TrimSpace(botID) {
			continue
		}
		state.mu.Lock()
		reason, direction, done := state.scanReason, state.scanDirection, state.done
		state.mu.Unlock()
		if done {
			continue
		}
		reason = strings.TrimSpace(reason)
		direction = strings.TrimSpace(direction)
		if reason != "" && (direction == "to_android" || direction == "to_gui") {
			return reason, direction
		}
	}
	return "", ""
}
