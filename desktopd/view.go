package desktopd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// errScreenNotUp is a nudge of a display that is not running.
var errScreenNotUp = errors.New("screen is not up")

// PeekSession returns the noVNC (and CDP) page for a screen that is already
// running. It never starts, restores, or refreshes last_activity. An empty
// Session means the screen is not up; that is not an error.
func (s *Service) PeekSession(ctx context.Context, spec Spec) (Session, error) {
	spec, err := normalize(spec)
	if err != nil {
		return Session{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return Session{}, ctx.Err()
	}
	base, err := s.publicBase()
	if err != nil {
		return Session{}, err
	}
	// Ask whether the display is up before reading its address. A docker
	// failure here is not "stopped": an empty page would make Hub reopen a
	// desktop that is still up.
	live, err := s.screenLive(ctx, spec)
	if err != nil {
		return Session{}, err
	}
	if !live {
		return Session{}, nil
	}
	status, err := s.Screen(ctx, spec)
	if err != nil {
		return Session{}, err
	}
	if strings.TrimSpace(status.Token) == "" || !desktop.ValidDisplay(status.Display) {
		return Session{}, nil
	}
	// One tunnel per container, named by the owner. The gate token in the
	// URL userinfo selects this bot's screen, not the owner's / Bot 1 screen.
	ownerKey, err := desktop.UserKey(spec.TenantID, spec.UserID)
	if err != nil {
		return Session{}, err
	}
	session := Session{Display: status.Display, Container: containerName(spec.TenantID, spec.UserID)}
	if cdp, err := tunnelEndpoint(base, ownerKey, "cdp", status.Token, "", ""); err == nil {
		session.CDP = cdp
	}
	novnc, err := tunnelEndpoint(base, ownerKey, "vnc", status.Token, "vnc.html", "autoconnect=1&resize=scale")
	if err != nil {
		return Session{}, nil
	}
	session.Novnc = novnc
	return session, nil
}

// screenLive reports whether this screen's display is up. A stopped
// container or an explicit running:false is not live and not an error.
// A docker failure while the container is running is an error: the screen
// may still be up, and an empty answer would look like it had stopped.
func (s *Service) screenLive(ctx context.Context, spec Spec) (bool, error) {
	key, err := specKey(spec)
	if err != nil {
		return false, err
	}
	name := containerName(spec.TenantID, spec.UserID)
	if name == "" {
		return false, nil
	}
	out, err := s.docker(ctx, "inspect", "--format", "{{.State.Running}}", name)
	if err != nil {
		if missingObject(err) {
			return false, nil
		}
		return false, err
	}
	if strings.TrimSpace(out) != "true" {
		return false, nil
	}
	out, err = s.docker(ctx, "exec", name, "python3", "/desktop_supervisor.py", "display", key)
	if err != nil {
		// The supervisor's own "never opened" is an answer: this screen is
		// not up. Any other exec failure may be a blink while it is up.
		if strings.Contains(err.Error(), "desktop was never opened") {
			return false, nil
		}
		return false, err
	}
	return displayStatusLive(out), nil
}

// NudgeSession turns a running screen's picture back on. Xvfb blanks after
// ten minutes, and a display that is still running then stays black while
// its address looks live. This does not start, stop, or refresh activity.
func (s *Service) NudgeSession(ctx context.Context, spec Spec) error {
	spec, err := normalize(spec)
	if err != nil {
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	// A redroid screen has no X display to blank and no xset inside the
	// container. "Not up" is the answer that makes the caller record
	// nothing, which is the right bookkeeping for a screen that cannot
	// blank itself.
	if _, ok := s.redroidDisplayOf(spec.TenantID, desktop.BotDesktopUser(spec.UserID, spec.BotID)); ok {
		return errScreenNotUp
	}
	live, err := s.screenLive(ctx, spec)
	if err != nil {
		return err
	}
	if !live {
		// Not up is not a successful unblank. Callers record a success as
		// "just touched", and that would hold off restarting a screen that
		// is actually stopped.
		return errScreenNotUp
	}
	status, err := s.Screen(ctx, spec)
	if err != nil {
		return err
	}
	display := strings.TrimSpace(status.Display)
	if !desktop.ValidDisplay(display) {
		return errScreenNotUp
	}
	name := containerName(spec.TenantID, spec.UserID)
	if name == "" {
		return errScreenNotUp
	}
	// xset may be missing in an old image. The screen is still up either way.
	// Each call is bounded so a stuck X command cannot hold the watch poll.
	for _, argv := range [][]string{
		{"xset", "s", "reset"},
		{"xset", "-dpms"},
		{"xset", "dpms", "force", "on"},
	} {
		_, _ = s.execOnDisplay(ctx, name, display, argv...)
	}
	// A bot display has no wallpaper. A minimized Chromium is a black screen
	// with the process still running, so the address looks live and 唤醒 is
	// never offered. Map it only when nothing visible is already up, so a
	// captcha the person is dragging is left alone.
	if spec.BotID != "" {
		s.mapHiddenBrowser(ctx, name, display)
	}
	return nil
}

func (s *Service) execOnDisplay(ctx context.Context, name, display string, argv ...string) (string, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	args := append([]string{"exec", "-e", "DISPLAY=" + display, name}, argv...)
	return s.docker(cmdCtx, args...)
}

func (s *Service) mapHiddenBrowser(ctx context.Context, name, display string) {
	out, err := s.execOnDisplay(ctx, name, display, "xdotool", "search", "--class", "chromium")
	if err != nil {
		return
	}
	hidden := ""
	hiddenWidth := 0
	for _, wid := range strings.Fields(out) {
		if !decimalID(wid) {
			continue
		}
		info, err := s.execOnDisplay(ctx, name, display, "xwininfo", "-id", wid)
		if err != nil {
			continue
		}
		state, width := windowMapState(info)
		if width < 200 {
			continue
		}
		if state == "IsViewable" {
			return
		}
		if state != "" && width > hiddenWidth {
			hidden, hiddenWidth = wid, width
		}
	}
	if hidden == "" {
		return
	}
	_, _ = s.execOnDisplay(ctx, name, display, "xdotool", "windowmap", hidden)
	_, _ = s.execOnDisplay(ctx, name, display, "xdotool", "windowactivate", hidden)
}

func decimalID(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func windowMapState(info string) (string, int) {
	state, width := "", 0
	for _, line := range strings.Split(info, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Map State:") {
			state = strings.TrimSpace(strings.TrimPrefix(line, "Map State:"))
		} else if strings.HasPrefix(line, "Width:") {
			for _, field := range strings.Fields(strings.TrimPrefix(line, "Width:")) {
				n := 0
				ok := true
				for _, r := range field {
					if r < '0' || r > '9' {
						ok = false
						break
					}
					n = n*10 + int(r-'0')
				}
				if ok {
					width = n
				}
				break
			}
		}
	}
	return state, width
}

func displayStatusLive(out string) bool {
	line := statusLine(out)
	if line == "" {
		return true
	}
	var status struct {
		Running *bool `json:"running"`
	}
	if json.Unmarshal([]byte(line), &status) != nil || status.Running == nil {
		return true
	}
	return *status.Running
}

// displayRunning is the supervisor's running bit for this screen. A missing
// or unreadable answer is treated as up when Screen already returned a
// token, so an older supervisor still yields a view. running:false stays
// empty: a slept screen must not look live.
func (s *Service) displayRunning(ctx context.Context, spec Spec) bool {
	key, err := specKey(spec)
	if err != nil {
		return false
	}
	name := containerName(spec.TenantID, spec.UserID)
	if name == "" {
		return false
	}
	out, err := s.docker(ctx, "exec", name, "python3", "/desktop_supervisor.py", "display", key)
	if err != nil {
		return false
	}
	return displayStatusLive(out)
}

const (
	DesktopRunning        = "running"
	DesktopAsleep         = "asleep"
	DesktopDisplayStopped = "display_stopped"
	DesktopUnavailable    = "unavailable"
	// DesktopADBNotReady is a redroid container that is up while adb is not.
	// It is not running: Hub fast-wake and the frame route must retry
	// OpenSession instead of skipping it. A stopped container stays asleep.
	DesktopADBNotReady = "adb_not_ready"
)

// ViewState is the typed picture for a viewer. It never starts the desktop.
// A docker failure is unavailable, a stopped container is asleep, and a
// container whose display is not running is display_stopped. A tablet or
// phone answers from its redroid container instead: running with no page,
// because the human viewer fetches its frames over the screen ctl.
func (s *Service) ViewState(ctx context.Context, spec Spec) (Session, error) {
	spec, err := normalize(spec)
	if err != nil {
		return Session{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return Session{}, ctx.Err()
	}
	if view, ok := s.redroidViewOf(ctx, spec); ok {
		session, err := s.redroidViewState(ctx, spec, view)
		if err != nil {
			return Session{}, err
		}
		// The view itself is a meter checkpoint (电脑使用时长): the container
		// state just observed settles the open interval before it is
		// returned. Only states that prove the container is up may open an
		// interval — an inspect error (unavailable) must not.
		if session.State == DesktopRunning || session.State == DesktopADBNotReady {
			s.noteBotUsage(spec, true, nil)
		} else if session.State == DesktopAsleep {
			s.noteBotUsage(spec, false, nil)
		}
		session.RunningSeconds = s.botUsageSeconds(spec.TenantID, spec.UserID, spec.BotID)
		return session, nil
	}
	if desktop.BotDesktopTypeIsMacOS(spec.DesktopType) {
		got, err := s.macosViewState(ctx, spec)
		if err != nil {
			return Session{}, err
		}
		got.RunningSeconds = s.botUsageSeconds(spec.TenantID, spec.UserID, spec.BotID)
		return got, nil
	}
	if desktop.BotDesktopTypeIsWindows(spec.DesktopType) {
		got, err := s.windowsViewState(ctx, spec)
		if err != nil {
			return Session{}, err
		}
		got.RunningSeconds = s.botUsageSeconds(spec.TenantID, spec.UserID, spec.BotID)
		return got, nil
	}
	name := containerName(spec.TenantID, spec.UserID)
	up, err := s.containerRunning(ctx, name)
	if err != nil {
		// A docker blink is not a state change: leave the meter alone and
		// still answer with the recorded total, so the admin list keeps the
		// figure instead of reading a transient failure as zero.
		return Session{State: DesktopUnavailable, RunningSeconds: s.botUsageSeconds(spec.TenantID, spec.UserID, spec.BotID)}, nil
	}
	live := false
	if up {
		live, err = s.screenLive(ctx, spec)
		if err != nil {
			return Session{State: DesktopUnavailable, RunningSeconds: s.botUsageSeconds(spec.TenantID, spec.UserID, spec.BotID)}, nil
		}
	}
	s.noteBotUsage(spec, up && live, nil)
	var page string
	var session Session
	if up && live {
		session, err = s.PeekSession(ctx, spec)
		if err != nil {
			return Session{}, err
		}
		page = session.Novnc
	}
	session.State = classifyDesktopView(up, live, page)
	if session.State != DesktopRunning {
		session.Novnc = ""
	}
	session.RunningSeconds = s.botUsageSeconds(spec.TenantID, spec.UserID, spec.BotID)
	return session, nil
}

// redroidViewOf resolves this desktop user's redroid display record when the
// screen is a tablet or phone. The remembered record from the last session
// open is the authority; an explicit android desktop_type on the request
// reconstructs the record after a desktopd restart lost it, so a viewer of a
// phone never falls through to the owner's Linux screen. A Linux desktop
// user has neither and reports false.
func (s *Service) redroidViewOf(ctx context.Context, spec Spec) (redroidDisplay, bool) {
	desktopUser := desktop.BotDesktopUser(spec.UserID, spec.BotID)
	if view, ok := s.redroidDisplayOf(spec.TenantID, desktopUser); ok && desktop.BotDesktopTypeIsAndroid(view.DesktopType) {
		return view, true
	}
	if !desktop.BotDesktopTypeIsAndroid(spec.DesktopType) {
		return redroidDisplay{}, false
	}
	device, deviceOK := desktop.RedroidDeviceKindForDesktopType(spec.DesktopType)
	if !deviceOK {
		return redroidDisplay{}, false
	}
	orient, err := desktop.NormalizeRedroidOrientation(device, "")
	if err != nil {
		return redroidDisplay{}, false
	}
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID:    spec.TenantID,
		DesktopUser: desktopUser,
		DesktopType: spec.DesktopType,
		Orientation: string(orient),
	})
	if err != nil {
		return redroidDisplay{}, false
	}
	// Only a container that is really there may re-seed the memory, and its
	// own labels are the writer of record for the true rotation — the
	// natural-orientation fallback above would lie about a rotated device.
	current, err := s.inspectRedroid(ctx, resolved.Container)
	if err != nil || !current.Exists || !current.Running {
		return redroidDisplay{}, false
	}
	if orient, err := desktop.NormalizeRedroidOrientation(device, current.Orientation); err == nil && orient != resolved.Orient {
		if rotated, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
			TenantID:    spec.TenantID,
			DesktopUser: desktopUser,
			DesktopType: spec.DesktopType,
			Orientation: string(orient),
		}); err == nil {
			resolved = rotated
		}
	}
	seed := Spec{TenantID: spec.TenantID, UserID: spec.UserID, BotID: spec.BotID}
	s.rememberRedroidDisplay(seed, resolved)
	// Re-seeding from a live container is not a finished adb connect. A
	// restart, or a connect that failed before anything was remembered,
	// must not look running or Hub will skip OpenSession.
	s.noteRedroidADBNotReady(seed)
	view, _ := s.redroidDisplayOf(spec.TenantID, desktopUser)
	return view, true
}

// redroidViewState is the typed state of one bot's redroid container. There
// is no X display to blank, so the only states are running and asleep; the
// frame fetch reports its own failures. A docker failure is unavailable.
// A container that is up is not running until connectRedroidADB has
// finished: Hub's fast-wake must retry OpenSession instead of skipping it.
func (s *Service) redroidViewState(ctx context.Context, spec Spec, view redroidDisplay) (Session, error) {
	running, err := s.containerRunning(ctx, view.Container)
	if err != nil {
		return Session{State: DesktopUnavailable}, nil
	}
	session := Session{State: DesktopAsleep}
	if !running {
		return session, nil
	}
	// Device fields stay on a live container so the viewer does not fall
	// through to the owner's Linux screen. running is only an adb session
	// that connectRedroidADB has finished. A container that is merely up
	// is adb_not_ready, not asleep and not running.
	session = redroidSessionShape(session, view)
	if s.redroidADBReady(spec, view) {
		// The device has no browser page: the picture it publishes is
		// its H.264 stream. Hub gates that URL like a noVNC page and the
		// player streams it instead of polling frames. A device that is
		// not connected has no stream to publish.
		if url, err := s.redroidH264URL(view.UserKey); err == nil {
			session.Novnc = url
		}
		session.State = DesktopRunning
		return session, nil
	}
	session.State = DesktopADBNotReady
	return session, nil
}

// redroidADBReady reports whether the last connectRedroidADB for this
// display finished. A record re-seeded from a live container, or cleared
// after a failed or cancelled connect, is not ready.
func (s *Service) redroidADBReady(spec Spec, view redroidDisplay) bool {
	if !view.ADBReady {
		return false
	}
	desktopUser := desktop.BotDesktopUser(spec.UserID, spec.BotID)
	remembered, ok := s.redroidDisplayOf(spec.TenantID, desktopUser)
	return ok && remembered.ADBReady && remembered.Container == view.Container
}

func classifyDesktopView(containerUp, displayLive bool, page string) string {
	if !containerUp {
		return DesktopAsleep
	}
	if !displayLive || strings.TrimSpace(page) == "" {
		return DesktopDisplayStopped
	}
	return DesktopRunning
}
