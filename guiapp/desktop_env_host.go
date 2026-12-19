package guiapp

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	desktopcomputeruse "github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
)

// desktopEnvHostWindow is one top-level window in EnumWindows order
// (topmost first). The ctl response reverses that order.
type desktopEnvHostWindow struct {
	ID         uint64
	Title      string
	Class      string
	PID        int
	X, Y, W, H int
	Active     bool
}

// desktopEnvHostWindows lists the windows the bot may name. Tests replace it.
var desktopEnvHostWindows = desktopEnvHostWindowsFromOS

// desktopEnvActivateWindow brings one listed window to the front. Tests replace it.
var desktopEnvActivateWindow = accessibility.ActivateWindow

func desktopEnvWindowClassName(image string) string {
	image = strings.TrimSpace(image)
	if image == "" {
		return ""
	}
	base := filepath.Base(image)
	// WindowIsBrowser matches the class without .exe. Normalize every
	// browser executable it knows, not just chrome/msedge/firefox, so
	// chromium.exe and google-chrome.exe cannot slip past PixelRefusal.
	lower := strings.ToLower(base)
	if trimmed := strings.TrimSuffix(lower, ".exe"); desktopcomputeruse.WindowIsBrowser(trimmed) {
		return trimmed
	}
	return base
}

func desktopEnvWindowHex(id uint64) string {
	return fmt.Sprintf("%016x", id)
}

func desktopEnvParseWindowID(text string) (uint64, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false
	}
	id, err := strconv.ParseUint(text, 16, 64)
	return id, err == nil && id != 0
}

func (s *desktopEnvService) ctlWindows(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return
	}
	if s.desktopEnvCtlSimulator(r) {
		desktopEnvCtlFail(w, "the iOS Simulator is not this computer's screen")
		return
	}
	if display := strings.TrimSpace(in.Display); display != "" && display != ":gui" {
		desktopEnvCtlFail(w, "this computer's screen is display :gui")
		return
	}
	writeDesktopJSON(w, desktopEnvWindowsBody(desktopEnvHostWindows()))
}

func desktopEnvWindowsBody(list []desktopEnvHostWindow) map[string]any {
	windows := make([]any, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		item := list[i]
		windows = append(windows, map[string]any{
			"id":     desktopEnvWindowHex(item.ID),
			"title":  item.Title,
			"class":  item.Class,
			"pid":    item.PID,
			"x":      item.X,
			"y":      item.Y,
			"width":  item.W,
			"height": item.H,
			"active": item.Active,
		})
	}
	return map[string]any{"ok": true, "windows": windows}
}

func (s *desktopEnvService) ctlWindow(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return
	}
	if s.desktopEnvCtlSimulator(r) {
		desktopEnvCtlFail(w, "the iOS Simulator is not this computer's screen")
		return
	}
	if display := strings.TrimSpace(in.Display); display != "" && display != ":gui" {
		desktopEnvCtlFail(w, "this computer's screen is display :gui")
		return
	}
	if msg := s.desktopEnvInputOccupantBlocksBot(in, r); msg != "" {
		desktopEnvCtlFail(w, msg)
		return
	}
	do := strings.ToLower(strings.TrimSpace(desktopEnvCtlText(request, "do")))
	switch do {
	case "", "activate", "focus":
		var act func() error
		if id, ok := desktopEnvParseWindowID(desktopEnvCtlText(request, "id")); ok {
			if _, listed := desktopEnvFindHostWindow(id); !listed {
				desktopEnvCtlFail(w, "that window is not in the current list")
				return
			}
			act = func() error { return desktopEnvActivateWindow(id) }
		} else {
			title := desktopEnvCtlText(request, "title")
			if title == "" {
				title = desktopEnvCtlText(request, "name")
			}
			if title == "" {
				desktopEnvCtlFail(w, "window activate requires an id")
				return
			}
			act = func() error { return focusHostWindowByName(title) }
		}
		if err := skydiveBeforeDesktopInject(act); err != nil {
			desktopEnvCtlFail(w, err.Error())
			return
		}
		writeDesktopJSON(w, map[string]any{"ok": true})
	default:
		desktopEnvCtlFail(w, "this computer cannot minimize, maximize, move, or close a window")
	}
}

// focusHostWindowByName scores titles in EnumWindows order. A tie is a
// refusal: the first row of a reversed list would be the bottom window.
func desktopEnvFindHostWindow(id uint64) (desktopEnvHostWindow, bool) {
	for _, item := range desktopEnvHostWindows() {
		if item.ID == id {
			return item, true
		}
	}
	return desktopEnvHostWindow{}, false
}

func desktopEnvMatchHostWindow(name string) (uint64, error) {
	list := desktopEnvHostWindows()
	bestScore := 0
	var bestID uint64
	ties := 0
	for _, item := range list {
		score := computeruse.ScoreWindowHint(name, item.Title)
		if score <= 0 {
			continue
		}
		if score > bestScore {
			bestScore = score
			bestID = item.ID
			ties = 1
			continue
		}
		if score == bestScore {
			ties++
		}
	}
	if bestScore == 0 || ties != 1 {
		return 0, fmt.Errorf("no single window matches %q", name)
	}
	return bestID, nil
}

func focusHostWindowByName(name string) error {
	id, err := desktopEnvMatchHostWindow(name)
	if err != nil {
		return err
	}
	return desktopEnvActivateWindow(id)
}

// desktopEnvHostWindowsFromOS is the production list. Small frames keep
// their real rectangle. This process and blocked titles stay off the list.
func desktopEnvHostWindowsFromOS() []desktopEnvHostWindow {
	raw := accessibility.ListWindows()
	out := make([]desktopEnvHostWindow, 0, len(raw))
	for _, item := range raw {
		if win, ok := desktopEnvHostWindowFromInfo(item); ok {
			out = append(out, win)
		}
	}
	return out
}

// desktopEnvHostWindowFromInfo turns one OS window into a listed window.
// Hidden frames are skipped: ListWindows keeps them so chat focus can wake
// a tray app, but a bot would only see stale rectangles and ActivateWindow
// would SW_SHOW the hidden window. This process and blocked titles stay off
// the list too.
func desktopEnvHostWindowFromInfo(item accessibility.WindowInfo) (desktopEnvHostWindow, bool) {
	if item.ID == 0 || !item.Visible || computeruse.TitleBlocked(item.Title) || accessibility.WindowOwnedBySelf(item.ID) {
		return desktopEnvHostWindow{}, false
	}
	x, y, width, height := item.Bounds.X, item.Bounds.Y, item.Bounds.Width, item.Bounds.Height
	if rect, ok := accessibility.FullWindowRect(item.ID); ok {
		x, y, width, height = rect.X, rect.Y, rect.Width, rect.Height
	}
	return desktopEnvHostWindow{
		ID:     item.ID,
		Title:  item.Title,
		Class:  desktopEnvWindowClassName(desktopEnvProcessImage(item.PID)),
		PID:    item.PID,
		X:      x,
		Y:      y,
		W:      width,
		H:      height,
		Active: item.Foreground,
	}, true
}
