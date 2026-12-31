package guiapp

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
)

const (
	screenOccupantChat     = "chat"
	screenOccupantMbotPref = "mbot:"
	screenOccupantChatBusy = "the screen is in use by a chat computer-use turn"
	screenOccupantMbotBusy = "the screen is in use by bot %s"
)

type screenInputGate struct {
	mu        sync.Mutex
	occupant  string
	chatDepth int
}

var desktopScreenInputGate screenInputGate

func screenOccupantMbot(botID string) string {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return ""
	}
	return screenOccupantMbotPref + botID
}

// claimMbot records this bot as the screen occupant. It refuses while a chat
// turn or another bot already holds the screen, so a grant cannot erase
// the chat marker.
func (g *screenInputGate) claimMbot(botID string) (holder string, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	bot := screenOccupantMbot(botID)
	if bot == "" {
		return "", false
	}
	if g.chatDepth > 0 || g.occupant == screenOccupantChat {
		return screenOccupantChat, false
	}
	if g.occupant != "" && g.occupant != bot {
		holder = strings.TrimPrefix(g.occupant, screenOccupantMbotPref)
		if holder == "" {
			holder = g.occupant
		}
		return holder, false
	}
	g.occupant = bot
	return "", true
}

func (g *screenInputGate) clearMbot(botID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.occupant == screenOccupantMbot(botID) {
		g.occupant = ""
	}
}

func (g *screenInputGate) chatActive() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.occupant == screenOccupantChat || g.chatDepth > 0
}

func (g *screenInputGate) blocksSessionAcquire() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.occupant == screenOccupantChat
}

// mbotOccupant returns the bot id when an MBot holds the screen. Chat-side
// helpers that would raise or launch a window use it to stay off the screen
// an MBot is driving.
func (g *screenInputGate) mbotOccupant() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.HasPrefix(g.occupant, screenOccupantMbotPref) {
		return strings.TrimPrefix(g.occupant, screenOccupantMbotPref)
	}
	return ""
}

func (g *screenInputGate) blocksMbot(botID string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch g.occupant {
	case "":
		return ""
	case screenOccupantChat:
		return screenOccupantChatBusy
	default:
		want := screenOccupantMbot(botID)
		if want != "" && g.occupant == want {
			return ""
		}
		holder := strings.TrimPrefix(g.occupant, screenOccupantMbotPref)
		if holder == "" {
			holder = g.occupant
		}
		return fmt.Sprintf(screenOccupantMbotBusy, holder)
	}
}

func (g *screenInputGate) beginChat() (func(), string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.HasPrefix(g.occupant, screenOccupantMbotPref) {
		holder := strings.TrimPrefix(g.occupant, screenOccupantMbotPref)
		return nil, fmt.Sprintf(screenOccupantMbotBusy, holder)
	}
	g.chatDepth++
	g.occupant = screenOccupantChat
	return g.endChat, ""
}

// beginSkydiveChat takes the screen for one Skydive decision only when no
// chat computer-use turn or bot already holds it. Unlike beginChat it does not
// nest an existing chat turn: Skydive waits for that turn to release instead
// of driving the screen beside it.
func (g *screenInputGate) beginSkydiveChat() (func(), string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.HasPrefix(g.occupant, screenOccupantMbotPref) {
		holder := strings.TrimPrefix(g.occupant, screenOccupantMbotPref)
		return nil, fmt.Sprintf(screenOccupantMbotBusy, holder)
	}
	if g.chatDepth > 0 || g.occupant == screenOccupantChat {
		return nil, screenOccupantChatBusy
	}
	g.chatDepth++
	g.occupant = screenOccupantChat
	return g.endChat, ""
}

func (g *screenInputGate) endChat() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.chatDepth > 0 {
		g.chatDepth--
	}
	if g.chatDepth == 0 && g.occupant == screenOccupantChat {
		g.occupant = ""
	}
}

func (g *screenInputGate) snapshotOccupant() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.occupant
}

func (s *desktopEnvService) desktopEnvInputOccupantBlocksBot(in desktopEnvCtlRequest, r *http.Request) string {
	account, rawBotID := s.sessionIdentity(in.UserID, in.BotID, r.Header.Get("X-Bot-Id"))
	botID := scopedBotID(s.deviceOf(r), account, rawBotID)
	msg := desktopScreenInputGate.blocksMbot(botID)
	if msg != "" && botID != rawBotID && rawBotID != "" {
		// Safe fallback for legacy/unenrolled claims: rawBotID can only match
		// an exact unscoped "mbot:<rawBotID>" occupant, never another hub's
		// "mbot:hub:<otherNode>::..." occupant.
		if desktopScreenInputGate.blocksMbot(rawBotID) == "" {
			return ""
		}
	}
	if msg != "" {
		log.Printf("[desktop-env] ctl blocked by screen gate: raw_bot=%q scoped_bot=%q occupant=%q reason=%q",
			rawBotID, botID, desktopScreenInputGate.snapshotOccupant(), msg)
	}
	return msg
}

func cuLeaseScreenForInput(tool string) (func(), string) {
	release, msg := desktopScreenInputGate.beginChat()
	if msg != "" {
		return nil, tool + ": " + msg
	}
	return release, ""
}
