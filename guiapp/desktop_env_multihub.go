package guiapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// Multi-Hub identity scoping, per-bot workspace isolation, cross-Hub privacy
// checks, and tunnel disconnect grace cleanup.

const (
	desktopEnvScopedPrefix    = "hub:"
	desktopEnvDisconnectGrace = 20 * time.Second
)

// scopedBotID namespaces a bot ID with the Hub registration's NodeID and
// owning user account so that two Hubs or two different users on the same Hub
// with the same bot_id never collide in the shared physical seat lock, input
// gate, or frame tickets.
// Unenrolled test devices (empty NodeID) keep the raw botID for compatibility.
func scopedBotID(dev *desktopEnvDevice, account, botID string) string {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return ""
	}
	if strings.HasPrefix(botID, desktopEnvScopedPrefix) {
		return botID
	}
	nodeID := dev.nodeID()
	if nodeID == "" {
		return botID
	}
	acct := strings.TrimSpace(account)
	if acct == "" {
		return desktopEnvScopedPrefix + nodeID + "::" + botID
	}
	return desktopEnvScopedPrefix + nodeID + "::" + acct + "::" + botID
}

// unscopedBotID strips the internal hub:<nodeID>::[<account>::] prefix before
// presenting a holder name to API callers or the UI.
func unscopedBotID(id string) string {
	id = strings.TrimSpace(id)
	if !strings.HasPrefix(id, desktopEnvScopedPrefix) {
		return id
	}
	rest := strings.TrimPrefix(id, desktopEnvScopedPrefix)
	if idx := strings.LastIndex(rest, "::"); idx >= 0 {
		return rest[idx+2:]
	}
	return id
}

// scopedNodeID extracts the NodeID from a scoped bot ID, or "" if unscoped.
func scopedNodeID(id string) string {
	id = strings.TrimSpace(id)
	if !strings.HasPrefix(id, desktopEnvScopedPrefix) {
		return ""
	}
	rest := strings.TrimPrefix(id, desktopEnvScopedPrefix)
	nodeID, _, ok := strings.Cut(rest, "::")
	if !ok {
		return ""
	}
	return nodeID
}

// holdBelongsToDevice reports whether a physical seat hold belongs to the
// same Hub registration (NodeID) as dev. Prevents cross-Hub screen peeking
// and cross-Hub preemption.
func (s *desktopEnvService) holdBelongsToDevice(hold desktopenv.Hold, dev *desktopEnvDevice) bool {
	if hold.BotID == "" {
		return false
	}
	holdNode := scopedNodeID(hold.BotID)
	devNode := dev.nodeID()
	if holdNode == "" || devNode == "" {
		return true
	}
	return holdNode == devNode
}

// hubForScopedBot resolves the Hub URL of the currently active scoped holder.
func (s *desktopEnvService) hubForScopedBot(scoped string) string {
	nodeID := scopedNodeID(scoped)
	if nodeID == "" || s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dev := range s.devices {
		if dev != nil && dev.nodeID() == nodeID {
			return dev.hubURL()
		}
	}
	return ""
}

// sanitizePathSegment turns an arbitrary hub/node/bot identifier into a safe
// single directory segment so bots never escape or share data directories.
func sanitizePathSegment(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._ ")
	if out == "" || out == "." || out == ".." {
		return fallback
	}
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}

// botWorkspaceDir returns (and creates) an isolated per-(Hub/Node, User, Bot)
// data directory on the hardware computer so multiple bots — including bots
// with the exact same name owned by different users or on different Hubs —
// never mix or overwrite each other's working files.
func (s *desktopEnvService) botWorkspaceDir(dev *desktopEnvDevice, account, rawBotID string) string {
	base := ""
	if s != nil && s.app != nil {
		base = s.app.GetDataDir()
	}
	if base == "" {
		base = os.TempDir()
	}
	hubSeg := sanitizePathSegment(dev.nodeID(), "local")
	userSeg := sanitizePathSegment(account, "default-user")
	botSeg := sanitizePathSegment(unscopedBotID(rawBotID), "default-bot")
	dir := filepath.Join(base, "desktop-env-workspaces", hubSeg, userSeg, botSeg)
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

// releaseNodeHolds releases all seat holds and input gate entries owned by
// a specific Hub node (called on node unregister or disconnect timeout).
func (s *desktopEnvService) releaseNodeHolds(nodeID string) int {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || s.lock == nil || nodeID == "" {
		return 0
	}
	prefix := desktopEnvScopedPrefix + nodeID + "::"
	holds := s.lock.Holds()
	released := 0
	for _, h := range holds {
		if strings.HasPrefix(h.BotID, prefix) {
			if _, ok := s.releaseBot(h.BotID); ok {
				released++
			}
		}
	}
	return released
}

// scheduleNodeDisconnectCleanup starts a grace timer when a Hub tunnel goes
// offline. If the tunnel does not reconnect within desktopEnvDisconnectGrace,
// all holds owned by that Hub are released so other Hubs/bots are never deadlocked.
func (s *desktopEnvService) scheduleNodeDisconnectCleanup(dev *desktopEnvDevice) {
	if s == nil || dev == nil {
		return
	}
	nodeID := dev.nodeID()
	if nodeID == "" {
		return
	}
	time.AfterFunc(desktopEnvDisconnectGrace, func() {
		s.mu.Lock()
		stillOffline := dev.link == nil || !dev.link.online()
		s.mu.Unlock()
		if stillOffline {
			s.releaseNodeHolds(nodeID)
		}
	})
}

// addHub registers this hardware computer to an additional Hub without
// replacing existing Hub registrations. Cross-Hub registrations require an
// enrollment code from the target Hub and may specify a target account.
func (s *desktopEnvService) addHub(ctx context.Context, hubURL, account, code, kind string) error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	hub, err := edgelink.NormalizeHubURL(strings.TrimSpace(hubURL))
	if err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	kind = desktopEnvDeviceKind(kind)
	if code == "" {
		if !s.sameHub(hub) {
			err := desktopenv.ErrCodeRequired
			s.setError(err)
			return err
		}
		if err := s.enrollDeviceDirect(ctx, hub, strings.TrimSpace(account), kind); err != nil {
			s.setError(err)
			return err
		}
		return nil
	}
	if err := s.enrollDevice(ctx, hub, strings.TrimSpace(account), code, kind); err != nil {
		s.setError(err)
		return err
	}
	return nil
}

// removeHub disconnects, unregisters, and removes one Hub registration while
// leaving all other Hub registrations running.
func (s *desktopEnvService) removeHub(ctx context.Context, hubURL, kind string) error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	normHub, err := edgelink.NormalizeHubURL(strings.TrimSpace(hubURL))
	if err != nil {
		return err
	}
	kind = desktopEnvDeviceKind(kind)
	s.mu.Lock()
	var target *desktopEnvDevice
	var targetKey string
	for k, dev := range s.devices {
		if dev != nil && desktopEnvDeviceKind(dev.kind) == kind && edgelink.SameHubURL(dev.state.Creds.HubURL, normHub) {
			target = dev
			targetKey = k
			break
		}
	}
	if target == nil {
		s.mu.Unlock()
		return errors.New("hub registration not found")
	}
	link := target.link
	target.link = nil
	creds := target.state.Creds
	s.mu.Unlock()

	if link != nil {
		link.stop()
	}
	s.releaseNodeHolds(creds.NodeID)
	if creds.NodeID != "" && creds.HubURL != "" {
		if err := s.unregister(ctx, creds.HubURL, creds.NodeID, creds.NodeSecret); err != nil {
			// Reconnect if remote unregister failed so state stays truthful.
			_ = s.reconnectDevice(ctx, target)
			s.setError(err)
			return err
		}
	}
	s.stopDeviceListen(target)
	s.mu.Lock()
	delete(s.devices, targetKey)
	if len(s.devices) == 0 {
		s.prefs.Enabled = false
		s.status = desktopenv.StatusOffline
	} else if edgelink.SameHubURL(s.prefs.HubURL, normHub) {
		for _, remaining := range s.devices {
			if remaining != nil && strings.TrimSpace(remaining.hubURL()) != "" {
				s.prefs.HubURL = remaining.hubURL()
				break
			}
		}
	}
	s.syncServiceListenerLocked()
	s.mu.Unlock()
	return s.writeState()
}

// botActivityTracker records the last timestamp each scoped bot performed an
// automated desktop operation (open, ctl, bot-initiated screenshot). Remote
// human input is blocked while a bot is actively driving the desktop.
var botActivityTracker struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (s *desktopEnvService) noteBotActivity(scopedBot string) {
	scopedBot = strings.TrimSpace(scopedBot)
	if scopedBot == "" {
		return
	}
	botActivityTracker.mu.Lock()
	if botActivityTracker.last == nil {
		botActivityTracker.last = map[string]time.Time{}
	}
	botActivityTracker.last[scopedBot] = time.Now()
	botActivityTracker.mu.Unlock()
}

func (s *desktopEnvService) clearBotActivity(scopedBot string) {
	clearBotActivityGlobal(scopedBot)
}

func clearBotActivityGlobal(scopedBot string) {
	scopedBot = strings.TrimSpace(scopedBot)
	if scopedBot == "" {
		return
	}
	botActivityTracker.mu.Lock()
	delete(botActivityTracker.last, scopedBot)
	botActivityTracker.mu.Unlock()
}

func (s *desktopEnvService) botActivelyDriving(scopedBot string) bool {
	scopedBot = strings.TrimSpace(scopedBot)
	if scopedBot == "" || hostStreamBotActiveWindow <= 0 {
		return false
	}
	botActivityTracker.mu.Lock()
	at, ok := botActivityTracker.last[scopedBot]
	botActivityTracker.mu.Unlock()
	return ok && time.Since(at) < hostStreamBotActiveWindow
}

