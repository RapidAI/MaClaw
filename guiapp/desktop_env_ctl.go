package guiapp

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	wailsruntime "github.com/RapidAI/CodeClaw/guiapp/wruntime"
)

// desktopEnvCtlNotHeld is the answer for a control request that no bot
// holds the screen for. The bot asked to drive this computer and the
// computer is not driving for it.
const desktopEnvCtlNotHeld = "the interactive session on this computer is not held by this bot"

// desktopEnvCtlHubOps are the control operations the Hub sends on its own
// behalf. They are never a bot's request: the takeover state machine, the
// viewer hold, the demonstration recording and the phone's own input.
// They keep answering ok:true, because a Hub that got an error here would
// keep retrying against a computer that never runs an isolated bot
// display.
var desktopEnvCtlHubOps = map[string]bool{
	desktop.CtlBotState:       true,
	desktop.CtlTakeoverBegin:  true,
	desktop.CtlTakeoverEnd:    true,
	desktop.CtlViewHold:       true,
	desktop.CtlViewRelease:    true,
	desktop.CtlDemoBegin:      true,
	desktop.CtlDemoNarrate:    true,
	desktop.CtlDemoEnd:        true,
	desktop.CtlDemoInputBegin: true,
	desktop.CtlDemoInputEnd:   true,
	desktop.CtlDemoShot:       true,
	desktop.CtlQRScan:         true,
	desktop.CtlAndroidInput:   true,
	// input_grant predates the operation vocabulary and still arrives
	// from older hubs.
	"input_grant": true,
}

// desktopEnvCtlUnsupportedOps are the operations a personal computer
// cannot do. They answer with a sentence the bot can act on instead of
// pretending the work happened.
var desktopEnvCtlUnsupportedOps = map[string]string{}

// desktopEnvCtlRequest is one control request as the Hub sends it: the
// desktop user it belongs to, and the operation itself.
type desktopEnvCtlRequest struct {
	UserID  string         `json:"user_id"`
	BotID   string         `json:"bot_id"`
	Display string         `json:"display"`
	Request map[string]any `json:"request"`
}

// handleCtl answers one desktop control request.
//
// The answer is always HTTP 200 with an "ok" field: the caller reads the
// body, not the status. An operation this computer cannot do answers
// ok:false with a sentence the bot can act on. It never answers ok:true
// for work that did not happen.
func (s *desktopEnvService) handleCtl(w http.ResponseWriter, r *http.Request) {
	var in desktopEnvCtlRequest
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in)
	request := in.Request
	if request == nil {
		request = map[string]any{}
	}
	op := strings.TrimSpace(desktopEnvCtlText(request, "op"))
	switch {
	case op == "":
		desktopEnvCtlFail(w, "the control request names no operation")
	case op == desktop.CtlAuthRequired:
		s.handleAuthRequired(w, r, request)
	case desktopEnvCtlHubOp(op):
		if op == desktop.CtlTakeoverBegin || op == "input_grant" {
			account, rawBotID := s.sessionIdentity(in.UserID, in.BotID, r.Header.Get("X-Bot-Id"))
			dev := s.deviceOf(r)
			scoped := scopedBotID(dev, account, rawBotID)
			s.clearBotActivity(scoped)
			s.clearBotActivity(rawBotID)
			clearedHolder := ""
			if rawBotID == "" {
				if holder, held := s.hostConsoleHolder(); held && s.holdBelongsToDevice(holder, dev) {
					s.clearBotActivity(holder.BotID)
					clearedHolder = holder.BotID
				}
			}
			log.Printf("[desktop-env] takeover begin: op=%q raw_bot=%q scoped_bot=%q fallback_holder=%q (cleared bot activity window)", op, rawBotID, scoped, clearedHolder)
		} else if op == desktop.CtlTakeoverEnd {
			account, rawBotID := s.sessionIdentity(in.UserID, in.BotID, r.Header.Get("X-Bot-Id"))
			log.Printf("[desktop-env] takeover end: op=%q raw_bot=%q scoped_bot=%q", op, rawBotID, scopedBotID(s.deviceOf(r), account, rawBotID))
		}
		desktopEnvCtlHubAnswer(w, op)
	case op == desktop.CtlClipboardGet:
		s.ctlClipboardGet(w, r, in, request)
	case op == desktop.CtlClipboardSet:
		s.ctlClipboardSet(w, r, in, request)
	case op == desktop.CtlScreen:
		s.ctlScreen(w, r, in, request)
	case op == desktop.CtlStatus:
		s.ctlStatus(w, r, in, request)
	case op == desktop.CtlWait:
		s.ctlWait(w, r, in, request)
	case op == desktop.CtlComputerStep:
		s.ctlComputerStep(w, r, in, request)
	case op == desktop.CtlWindows:
		s.ctlWindows(w, r, in)
	case op == desktop.CtlWindow:
		s.ctlWindow(w, r, in, request)
	case op == desktop.CtlA11yProbe:
		s.ctlA11yProbe(w, r, in, request)
	case op == desktop.CtlA11yAct:
		s.ctlA11yAct(w, r, in, request)
	case desktopEnvCtlUnsupportedOps[op] != "":
		desktopEnvCtlFail(w, desktopEnvCtlUnsupportedOps[op])
	default:
		desktopEnvCtlFail(w, fmt.Sprintf("%q is not a desktop control operation", op))
	}
}

// desktopEnvCtlHubOp reports whether the Hub sent this operation itself.
func desktopEnvCtlHubOp(op string) bool {
	return desktopEnvCtlHubOps[op] || desktop.IsCtlHubOnlyOp(op)
}

// desktopEnvCtlHubAnswer answers the operations the Hub sends itself.
func desktopEnvCtlHubAnswer(w http.ResponseWriter, op string) {
	switch op {
	case desktop.CtlTakeoverBegin, "input_grant":
		writeDesktopJSON(w, map[string]any{"ok": true, "input_granted": true})
	case desktop.CtlTakeoverEnd:
		writeDesktopJSON(w, map[string]any{"ok": true, "input_granted": false})
	default:
		writeDesktopJSON(w, map[string]any{"ok": true})
	}
}

// desktopEnvCtlFail answers that the operation did not happen.
func desktopEnvCtlFail(w http.ResponseWriter, reason string) {
	log.Printf("[desktop-env] ctl fail: reason=%q", reason)
	writeDesktopJSON(w, map[string]any{"ok": false, "error": reason})
}

// desktopEnvCtlText reads one string field of a control request.
func desktopEnvCtlText(request map[string]any, key string) string {
	if request == nil {
		return ""
	}
	text, _ := request[key].(string)
	return strings.TrimSpace(text)
}

// desktopEnvCtlNumber reads one number field of a control request.
func desktopEnvCtlNumber(request map[string]any, key string) (float64, bool) {
	if request == nil {
		return 0, false
	}
	switch value := request[key].(type) {
	case float64:
		return value, true
	case int:
		return float64(value), true
	case int64:
		return float64(value), true
	case json.Number:
		number, err := value.Float64()
		return number, err == nil
	}
	return 0, false
}

// desktopEnvCtlBool reads one boolean field of a control request.
func desktopEnvCtlBool(request map[string]any, key string) bool {
	if request == nil {
		return false
	}
	value, _ := request[key].(bool)
	return value
}

// desktopEnvCtlHolder reports whether the request may drive this
// computer. The rule is the one the App channel uses: the request must
// name the bot that holds the session.
func (s *desktopEnvService) desktopEnvCtlHolder(in desktopEnvCtlRequest, r *http.Request) bool {
	if s == nil || s.lock == nil {
		return false
	}
	account, rawBotID := s.sessionIdentity(in.UserID, in.BotID, r.Header.Get("X-Bot-Id"))
	if rawBotID == "" {
		return false
	}
	// The simulator is its own seat. A bot that holds only that seat can
	// ask about it; it still cannot type on this machine's screen.
	if s.desktopEnvCtlSimulator(r) {
		botID := scopedBotID(s.deviceOf(r), account, rawBotID)
		hold, held := s.lock.BotHold(botID)
		if !held {
			hold, held = s.lock.BotHold(rawBotID)
		}
		return held && hold.Account == account && hold.User == iosSimSessionUser
	}
	botID := scopedBotID(s.deviceOf(r), account, rawBotID)
	session := s.heldSession(account, botID)
	holder, held := s.lock.Holder(account, session.User, session.ID)
	if held && (holder.BotID == botID || holder.BotID == rawBotID) {
		s.noteBotActivity(holder.BotID)
		return true
	}
	log.Printf("[desktop-env] ctl denied (not holder): raw_bot=%q scoped_bot=%q account=%q session=%s/%s held=%t holder=%q",
		rawBotID, botID, account, session.User, session.ID, held, holder.BotID)
	return false
}

// desktopEnvCtlSimulator reports whether this computer drives the iOS
// Simulator. The simulator has no clipboard and no screen of its own.
func (s *desktopEnvService) desktopEnvCtlSimulator(r *http.Request) bool {
	dev := s.deviceOf(r)
	return dev != nil && dev.serves() == iosSimTargetKind
}

// ctlClipboardGet reads the clipboard of this computer.
func (s *desktopEnvService) ctlClipboardGet(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return
	}
	if s.desktopEnvCtlSimulator(r) {
		desktopEnvCtlFail(w, "the iOS Simulator has no shared clipboard")
		return
	}
	if strings.EqualFold(desktopEnvCtlText(request, "type"), "image") {
		desktopEnvCtlFail(w, "this computer cannot read an image from the clipboard")
		return
	}
	text, err := desktopEnvClipboardRead(s)
	if err != nil {
		hasText, hasImage, known := desktopEnvClipboardFormats()
		switch {
		case known && hasImage:
			desktopEnvCtlFail(w, "the clipboard of this computer holds an image, not text")
			return
		case known && !hasText:
			// Nothing at all on the clipboard is not a failure: the
			// answer says so instead of pretending the read broke.
			writeDesktopJSON(w, map[string]any{"ok": true, "type": "text", "text": "", "empty": true})
			return
		}
		desktopEnvCtlFail(w, err.Error())
		return
	}
	writeDesktopJSON(w, map[string]any{
		"ok":    true,
		"type":  "text",
		"text":  text,
		"empty": text == "",
	})
}

// ctlClipboardSet puts text on the clipboard of this computer.
func (s *desktopEnvService) ctlClipboardSet(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return
	}
	if s.desktopEnvCtlSimulator(r) {
		desktopEnvCtlFail(w, "the iOS Simulator has no shared clipboard")
		return
	}
	text, ok := request["text"].(string)
	if !ok {
		desktopEnvCtlFail(w, "clipboard_set requires text")
		return
	}
	if err := desktopEnvClipboardWrite(s, text); err != nil {
		desktopEnvCtlFail(w, err.Error())
		return
	}
	answer := map[string]any{"ok": true}
	if html, _ := request["html"].(string); strings.TrimSpace(html) != "" {
		// The rich text is not written: this computer can only put
		// plain text on the clipboard. Saying so is better than
		// letting the bot believe the formatting is on it.
		answer["html_written"] = false
		answer["note"] = "the rich text was written as plain text; this computer cannot put formatted text on the clipboard"
	}
	writeDesktopJSON(w, answer)
}

// ctlScreen reports the screen of this computer, and with capture the
// picture of it. The picture carries a frame token: a screen that did not
// change is answered without the bytes, so a still picture costs a few
// hundred bytes per poll instead of a whole screen.
func (s *desktopEnvService) ctlScreen(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return
	}
	if s.desktopEnvCtlSimulator(r) {
		desktopEnvCtlFail(w, "the iOS Simulator does not report a screen to the desktop control service")
		return
	}
	if desktopEnvCtlText(request, "orientation") != "" {
		desktopEnvCtlFail(w, "this computer cannot be rotated")
		return
	}
	shot, err := desktopEnvCaptureShot(s)
	if err != nil {
		desktopEnvCtlFail(w, err.Error())
		return
	}
	orientation := "portrait"
	ow, oh := shot.Region.Width, shot.Region.Height
	if ow <= 0 || oh <= 0 {
		ow, oh = shot.ImageWidth, shot.ImageHeight
	}
	if ow > oh {
		orientation = "landscape"
	}
	answer := map[string]any{
		"ok":               true,
		"width":            shot.ScreenWidth,
		"height":           shot.ScreenHeight,
		"scale":            shot.Scale,
		"image_width":      shot.ImageWidth,
		"image_height":     shot.ImageHeight,
		"display":          desktopEnvTargetHost,
		"desktop_type":     "host",
		"device":           "computer",
		"device_name":      "computer",
		"orientation":      orientation,
		"orientation_name": desktop.BotDesktopOrientationName("", orientation),
		// The rectangle of the screen the picture shows, so the bot
		// knows which display it is looking at.
		"region": map[string]any{
			"x":      shot.Region.X,
			"y":      shot.Region.Y,
			"width":  shot.Region.Width,
			"height": shot.Region.Height,
		},
		"mime": shot.MIME,
	}
	if desktopEnvCtlBool(request, "capture") {
		token, err := desktopEnvShotToken(shot)
		if err != nil {
			desktopEnvCtlFail(w, err.Error())
			return
		}
		answer["frame_token"] = token
		if desktopEnvCtlText(request, "frame_token") == token {
			answer["unchanged"] = true
		} else {
			answer["image_base64"] = base64.StdEncoding.EncodeToString(shot.Data)
		}
	}
	writeDesktopJSON(w, answer)
}

// ctlStatus reports what is happening on this computer: how many bots
// look at it, and how big its screen is.
func (s *desktopEnvService) ctlStatus(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return
	}
	width, height := desktopEnvScreenSize()
	writeDesktopJSON(w, map[string]any{
		"ok":      true,
		"viewers": s.desktopEnvWatchers(s.deviceOf(r)),
		"holders": s.desktopEnvHolders(s.deviceOf(r)),
		"screen":  []int{width, height},
	})
}

// desktopEnvWatchers counts the people looking at this computer right
// now. A viewer of the other computer in this process is not one of them.
func (s *desktopEnvService) desktopEnvWatchers(dev *desktopEnvDevice) int {
	if s == nil {
		return 0
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, item := range s.tickets {
		if now.Before(item.Until) && frameTicketOnDevice(item, dev) {
			count++
		}
	}
	return count
}

// frameTicketOnDevice reports whether a viewer ticket belongs to dev.
// A ticket with no computer recorded is a host ticket: the control
// status of a service that has not bound a listener still counts it.
func frameTicketOnDevice(item frameTicket, dev *desktopEnvDevice) bool {
	sim := dev != nil && dev.kind == iosSimTargetKind
	if item.Target == iosSimTargetKind {
		return sim
	}
	if sim {
		return false
	}
	return item.Device == "" || dev == nil || item.Device == dev.kind
}

// desktopEnvHolders counts the bots that hold a seat on this computer.
// The simulator and the host screen are different seats.
func (s *desktopEnvService) desktopEnvHolders(dev *desktopEnvDevice) int {
	if s == nil || s.lock == nil {
		return 0
	}
	sim := dev != nil && dev.kind == iosSimTargetKind
	count := 0
	for _, hold := range s.lock.Holds() {
		if (hold.User == iosSimSessionUser) == sim {
			count++
		}
	}
	return count
}

// ctlWait waits for the screen of this computer to change. It is the one
// wait a personal computer can do honestly: there is no window list to
// watch, but there is a screen.
func (s *desktopEnvService) ctlWait(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return
	}
	if s.desktopEnvCtlSimulator(r) {
		desktopEnvCtlFail(w, "the iOS Simulator does not report a screen to the desktop control service")
		return
	}
	waitFor := desktopEnvCtlText(request, "for")
	if waitFor == "" {
		waitFor = "change"
	}
	if waitFor != "change" {
		desktopEnvCtlFail(w, "this computer can only wait for the screen to change")
		return
	}
	timeout := desktopEnvCtlWaitSeconds(request)
	start := time.Now()
	base, err := desktopEnvCaptureShot(s)
	if err != nil {
		desktopEnvCtlFail(w, err.Error())
		return
	}
	token, err := desktopEnvShotToken(base)
	if err != nil {
		desktopEnvCtlFail(w, err.Error())
		return
	}
	deadline := start.Add(time.Duration(timeout) * time.Second)
	ticker := time.NewTicker(desktopEnvCtlPoll)
	defer ticker.Stop()
	for {
		if time.Now().After(deadline) {
			writeDesktopJSON(w, map[string]any{
				"ok":      false,
				"timeout": true,
				"waited":  time.Since(start).Seconds(),
				"error":   fmt.Sprintf("the screen of this computer did not change within %ds", timeout),
			})
			return
		}
		select {
		case <-r.Context().Done():
			desktopEnvCtlFail(w, "the wait was cancelled")
			return
		case <-ticker.C:
		}
		// The bot must still hold this computer. A wait that keeps
		// photographing a screen the person took back would hide that
		// the bot's access was revoked.
		if !s.desktopEnvCtlHolder(in, r) {
			desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
			return
		}
		shot, err := desktopEnvCaptureShot(s)
		if err != nil {
			desktopEnvCtlFail(w, err.Error())
			return
		}
		current, err := desktopEnvShotToken(shot)
		if err != nil {
			continue
		}
		if current != token {
			writeDesktopJSON(w, map[string]any{
				"ok":      true,
				"changed": true,
				"waited":  time.Since(start).Seconds(),
			})
			return
		}
	}
}

// desktopEnvCtlPoll is how often the wait looks at the screen.
var desktopEnvCtlPoll = time.Second

// desktopEnvCtlWaitSeconds is how long a wait may last. The supervisor's
// own ceiling is the same one.
func desktopEnvCtlWaitSeconds(request map[string]any) int {
	seconds := 30
	if value, ok := desktopEnvCtlNumber(request, "timeout"); ok && value > 0 {
		seconds = int(value)
	}
	if seconds < 1 {
		// A fractional timeout must not become a wait of no time at
		// all: the answer would claim the screen did not change
		// within 0s.
		seconds = 1
	}
	if seconds > desktop.CtlTimeoutSeconds {
		seconds = desktop.CtlTimeoutSeconds
	}
	return seconds
}

// desktopEnvClipboardRead and desktopEnvClipboardWrite are the seams the
// tests use; the real ones go through the Wails runtime and the OS.
var (
	desktopEnvClipboardRead  = defaultDesktopEnvClipboardRead
	desktopEnvClipboardWrite = defaultDesktopEnvClipboardWrite
)

// defaultDesktopEnvClipboardRead reads the clipboard of this computer.
func defaultDesktopEnvClipboardRead(s *desktopEnvService) (string, error) {
	if s != nil && s.app != nil && s.app.ctx != nil {
		text, err := wailsruntime.ClipboardGetText(s.app.ctx)
		if err != nil {
			return "", fmt.Errorf("the clipboard of this computer could not be read: %v", err)
		}
		return text, nil
	}
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("pbpaste").Output()
		if err != nil {
			return "", errors.New("the clipboard of this computer could not be read")
		}
		return string(out), nil
	case "windows":
		// The console code page decides how PowerShell writes text, so
		// the clipboard goes through a file that is written as UTF-8.
		// Chinese text would otherwise arrive as the code page's bytes.
		name, err := desktopEnvClipboardTempFile()
		if err != nil {
			return "", errors.New("the clipboard of this computer could not be read")
		}
		defer os.Remove(name)
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
			"[System.IO.File]::WriteAllText("+desktopEnvPowerShellString(name)+
				", (Get-Clipboard -Raw), [System.Text.Encoding]::UTF8)")
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("the clipboard of this computer could not be read: %s", strings.TrimSpace(string(out)))
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return "", errors.New("the clipboard of this computer could not be read")
		}
		return string(raw), nil
	default:
		out, err := exec.Command("xclip", "-selection", "clipboard", "-o").Output()
		if err != nil {
			return "", errors.New("the clipboard of this computer could not be read")
		}
		return string(out), nil
	}
}

// defaultDesktopEnvClipboardWrite puts text on the clipboard.
func defaultDesktopEnvClipboardWrite(s *desktopEnvService, text string) error {
	if s != nil && s.app != nil {
		if err := s.app.clipboardSetText(text); err == nil {
			return nil
		}
	}
	switch runtime.GOOS {
	case "darwin":
		cmd := exec.Command("pbcopy")
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	case "windows":
		// Set-Clipboard reads the text from a UTF-8 file, so the
		// console code page cannot change what lands on the clipboard.
		if name, err := desktopEnvClipboardTempFile(); err == nil {
			defer os.Remove(name)
			if err := os.WriteFile(name, []byte(text), 0o600); err == nil {
				cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
					"[System.IO.File]::ReadAllText("+desktopEnvPowerShellString(name)+
						", [System.Text.Encoding]::UTF8) | Set-Clipboard")
				if out, err := cmd.CombinedOutput(); err == nil {
					return nil
				} else if strings.TrimSpace(string(out)) != "" {
					return fmt.Errorf("the clipboard of this computer could not be written: %s", strings.TrimSpace(string(out)))
				}
			}
		}
		cmd := exec.Command("cmd", "/c", "clip")
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	default:
		cmd := exec.Command("xclip", "-selection", "clipboard")
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return errors.New("the clipboard of this computer could not be written")
}
