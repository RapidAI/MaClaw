//go:build linux

package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func init() {
	acceptanceForeignOSLaunch = acceptanceUnixLaunch
	acceptanceForeignOSDisplay = linuxAcceptanceDisplay
	acceptanceForeignOSWindows = linuxAcceptanceWindows
	acceptanceForeignOSAnswers = linuxAcceptanceAnswers
	acceptanceForeignOSActivate = linuxAcceptanceActivate
	acceptanceForeignOSForeground = linuxAcceptanceForeground
	acceptanceForeignOSConfirm = linuxAcceptanceActiveID
	acceptanceForeignOSRect = linuxAcceptanceRect
	acceptanceForeignOSControls = linuxAcceptanceControls
	acceptanceForeignOSKey = linuxAcceptanceKey
	acceptanceForeignOSClick = linuxAcceptanceClick
}

func platformDesktopAcceptanceSession() (desktopAcceptanceSession, string) {
	if testing.Testing() {
		return nil, acceptanceReasonTestNoDesktop
	}
	return &foreignDesktopSession{}, ""
}

func platformAcceptanceListens(project string) []acceptanceListen {
	return nil
}

func linuxAcceptanceDisplay() error {
	if testing.Testing() {
		return errors.New("refusing to launch a window under test")
	}
	_, err := exec.LookPath("xdotool")
	haveTool := err == nil
	display := os.Getenv("DISPLAY")
	session := os.Getenv("XDG_SESSION_TYPE")
	if display == "" && acceptanceForeignWaylandSession(session, display, os.Getenv("WAYLAND_DISPLAY")) {
		session = "wayland"
	}
	return acceptanceX11DisplayBlock(haveTool, display != "", session)
}

func linuxAcceptanceWindows(ctx context.Context, pid int) (acceptanceForeignScan, error) {
	if testing.Testing() {
		return acceptanceForeignScan{}, errors.New("refusing to list windows under test")
	}
	scan := acceptanceForeignScan{
		Wayland: acceptanceForeignWaylandSession(os.Getenv("XDG_SESSION_TYPE"), os.Getenv("DISPLAY"), os.Getenv("WAYLAND_DISPLAY")),
	}
	if err := ctx.Err(); err != nil {
		return scan, err
	}
	scan.ScreenW, scan.ScreenH = linuxScreen(ctx)
	image := linuxProcessImage(pid)
	// Sizes for the whole search arrive in this one transcript. The attach
	// budget limits the window-type queries after that. A window still
	// enters the ranker when its type was not read; an unread type is a
	// normal frame, the same as a missing _NET_WM_WINDOW_TYPE.
	started := time.Now()
	cmdCtx, cancel := context.WithTimeout(ctx, acceptanceAttachWindow)
	out, err := linuxXdotoolWithinOutput(cmdCtx, acceptanceX11SearchGeometryArgs(pid)...)
	cancel()
	if ctx.Err() != nil {
		return scan, ctx.Err()
	}
	blocks := acceptanceParseX11GeometryList(out)
	if len(blocks) == 0 {
		if miss := acceptanceX11SearchMiss(nil, err, out); miss != nil {
			return scan, miss
		}
		return scan, nil
	}
	for _, block := range blocks {
		if err := ctx.Err(); err != nil {
			return scan, err
		}
		area := acceptanceForeignPixelArea(block.W, block.H)
		right, rightOK := acceptanceForeignCorner(block.X, block.W)
		bottom, bottomOK := acceptanceForeignCorner(block.Y, block.H)
		if !rightOK {
			right = block.X
		}
		if !bottomOK {
			bottom = block.Y
		}
		win := acceptanceForeignWindow{
			ID: block.ID, PID: pid, Area: area, Frame: true, Image: image,
			Left: block.X, Top: block.Y, Right: right, Bottom: bottom,
		}
		scan.Windows = acceptanceForeignRememberWindow(scan.Windows, win)
	}
	// Types are read only for windows that can take the lead from the
	// largest one. Tree order is not the rank, so a small window earlier
	// in the tree must not spend the budget ahead of that pair. If the
	// budget ends before the probe settles, every window stays a frame.
	order := acceptanceForeignTypeProbeOrder(scan.Windows)
	known := make([]bool, len(scan.Windows))
	settled := len(order) == 0
	for _, idx := range order {
		if err := ctx.Err(); err != nil {
			return scan, err
		}
		if idx < 0 || idx >= len(scan.Windows) || !acceptanceForeignScanBudgetOpen(started, time.Now()) {
			break
		}
		prop, propErr := linuxXprop(ctx, scan.Windows[idx].ID, "_NET_WM_WINDOW_TYPE")
		if ctx.Err() != nil {
			return scan, ctx.Err()
		}
		frame := true
		if propErr == nil {
			frame = acceptanceX11Frame(prop)
		}
		if acceptanceForeignApplyProbedType(scan.Windows, order, known, idx, frame) {
			settled = true
			break
		}
	}
	if !settled {
		acceptanceForeignClearUnsettledTypes(scan.Windows)
	}
	return scan, nil
}

func linuxDescribeWindow(ctx context.Context, id uintptr, image string) (acceptanceForeignWindow, bool, bool) {
	idArg := strconv.FormatUint(uint64(id), 10)
	pidText, err := linuxXdotoolOutput(ctx, "getwindowpid", idArg)
	if errors.Is(err, context.DeadlineExceeded) {
		return acceptanceForeignWindow{}, false, true
	}
	pid, pidErr := strconv.Atoi(strings.TrimSpace(pidText))
	if err != nil || pidErr != nil || pid <= 0 {
		return acceptanceForeignWindow{}, false, false
	}
	geom, err := linuxXdotoolOutput(ctx, "getwindowgeometry", "--shell", idArg)
	if errors.Is(err, context.DeadlineExceeded) {
		return acceptanceForeignWindow{}, false, true
	}
	x, y, w, h, ok := acceptanceParseX11Geometry(geom)
	if err != nil || !ok {
		return acceptanceForeignWindow{}, false, false
	}
	right, rightOK := acceptanceForeignCorner(x, w)
	bottom, bottomOK := acceptanceForeignCorner(y, h)
	if !rightOK {
		right = x
	}
	if !bottomOK {
		bottom = y
	}
	name, err := linuxXdotoolOutput(ctx, "getwindowname", idArg)
	if errors.Is(err, context.DeadlineExceeded) {
		return acceptanceForeignWindow{}, false, true
	}
	if err != nil {
		name = ""
	}
	frame := true
	class := ""
	if prop, propErr := linuxXprop(ctx, id, "_NET_WM_WINDOW_TYPE"); propErr == nil {
		frame = acceptanceX11Frame(prop)
	}
	if prop, propErr := linuxXprop(ctx, id, "WM_CLASS"); propErr == nil {
		class = acceptanceX11Class(prop)
	}
	return acceptanceForeignWindow{
		ID: id, PID: pid, Area: acceptanceForeignPixelArea(w, h), Frame: frame,
		Title: name, Class: class, Image: image,
		Left: x, Top: y, Right: right, Bottom: bottom,
	}, true, false
}

func linuxAcceptanceAnswers(pid int, id uintptr) bool {
	if testing.Testing() || pid <= 0 || id == 0 {
		return false
	}
	out, err := linuxXdotoolOutput(context.Background(), "getwindowpid", strconv.FormatUint(uint64(id), 10))
	return acceptanceX11PidReply(pid, out, err) == nil
}

func linuxAcceptanceActivate(pid int, id uintptr) error {
	if testing.Testing() {
		return errors.New("refusing to activate a window under test")
	}
	if pid <= 0 || id == 0 {
		return errors.New("refusing window id")
	}
	out, err := linuxXdotoolOutput(context.Background(), "getwindowpid", strconv.FormatUint(uint64(id), 10))
	if reply := acceptanceX11PidReply(pid, out, err); reply != nil {
		return reply
	}
	raiseCtx, raiseCancel := context.WithTimeout(context.Background(), time.Second)
	raiseErr := linuxXdotoolWithin(raiseCtx, acceptanceX11ActivateArgs(id)...)
	raiseCancel()
	if raiseErr == nil {
		return acceptancePollForeground(id, linuxAcceptancePollID)
	}
	if _, lookErr := exec.LookPath("wmctrl"); lookErr == nil {
		wmCtx, wmCancel := context.WithTimeout(context.Background(), time.Second)
		defer wmCancel()
		idArg := strconv.FormatUint(uint64(id), 10)
		cmd := exec.CommandContext(wmCtx, "wmctrl", "-i", "-a", idArg)
		if runErr := cmd.Run(); runErr == nil {
			return acceptancePollForeground(id, linuxAcceptancePollID)
		}
	}
	return errors.New("windowactivate failed")
}

func linuxAcceptanceForeground() (desktopObservation, bool) {
	if testing.Testing() {
		return desktopObservation{}, false
	}
	id, ok := linuxActiveID(context.Background())
	if !ok {
		return desktopObservation{}, false
	}
	win, described, hung := linuxDescribeWindow(context.Background(), id, "")
	if hung {
		return desktopObservation{windowID: id, unresponsive: true}, true
	}
	if !described {
		return desktopObservation{}, false
	}
	win.Image = linuxProcessImage(win.PID)
	obs := win.observation(0, 0)
	screenW, screenH := linuxScreen(context.Background())
	if screenW > 0 && screenH > 0 {
		obs = win.observation(screenW, screenH)
	}
	controls, err := linuxAcceptanceControls(win.PID, id)
	if errors.Is(err, errAcceptanceHung) {
		obs.unresponsive = true
		return obs, true
	}
	if err == nil {
		obs = acceptanceApplyForeignControls(obs, controls)
	}
	return obs, obs.windowID != 0 && obs.processID > 0
}

func linuxAcceptancePollID(limit time.Duration) (uintptr, bool) {
	if testing.Testing() {
		return 0, false
	}
	if limit <= 0 {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return linuxActiveID(ctx)
}

func linuxAcceptanceActiveID() (uintptr, bool) {
	if testing.Testing() {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), acceptanceForeignCommandWait)
	defer cancel()
	return linuxActiveID(ctx)
}

func linuxActiveID(ctx context.Context) (uintptr, bool) {
	out, err := linuxXdotoolOutput(ctx, "getactivewindow")
	if err != nil {
		return 0, false
	}
	id64, conv := strconv.ParseUint(strings.TrimSpace(out), 10, 64)
	if conv != nil || id64 == 0 {
		return 0, false
	}
	return uintptr(id64), true
}

func linuxAcceptanceRect(id uintptr) (int, int, int, int, bool) {
	if testing.Testing() || id == 0 {
		return 0, 0, 0, 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), acceptanceForeignCommandWait)
	defer cancel()
	geom, err := linuxXdotoolOutput(ctx, "getwindowgeometry", "--shell", strconv.FormatUint(uint64(id), 10))
	if err != nil {
		return 0, 0, 0, 0, false
	}
	x, y, w, h, ok := acceptanceParseX11Geometry(geom)
	if !ok {
		return 0, 0, 0, 0, false
	}
	return x, y, x + w, y + h, true
}

func linuxAcceptanceKey(pid int, key string) error {
	if testing.Testing() {
		return errors.New("refusing to send input under test")
	}
	if pid <= 0 {
		return errors.New("refusing process id")
	}
	args, err := acceptanceX11KeyArgs(key)
	if err != nil {
		return err
	}
	return linuxXdotool(context.Background(), args...)
}

func linuxAcceptanceClick(pid, x, y int) error {
	if testing.Testing() {
		return errors.New("refusing to send input under test")
	}
	if pid <= 0 {
		return errors.New("refusing process id")
	}
	return linuxXdotool(context.Background(), acceptanceX11ClickArgs(x, y)...)
}

func linuxAcceptanceControls(pid int, id uintptr) (acceptanceForeignControls, error) {
	if testing.Testing() || pid <= 0 {
		return acceptanceForeignControls{}, nil
	}
	_ = id
	if _, err := exec.LookPath("python3"); err != nil {
		return acceptanceForeignControls{}, nil
	}
	if acceptanceForeignControlSkip(time.Now()) {
		return acceptanceForeignControls{}, nil
	}
	// The tree names controls. It is not the input pump. A healthy walk
	// gets the interpreter budget. A missed deadline stays an empty tree
	// and is not asked again on the next key.
	ctx, cancel := context.WithTimeout(context.Background(), acceptanceForeignControlWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", linuxATSPIScript)
	cmd.Env = append(os.Environ(), "MACLAW_ACCEPT_PID="+strconv.Itoa(pid))
	out, err := cmd.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		acceptanceForeignNoteControlTimeout(time.Now())
		return acceptanceForeignControls{}, nil
	}
	if err != nil {
		return acceptanceForeignControls{}, nil
	}
	acceptanceForeignNoteControlAnswer()
	var parsed struct {
		Labels   []string `json:"labels"`
		Password bool     `json:"password"`
		Focused  string   `json:"focused"`
		Role     string   `json:"role"`
	}
	if json.Unmarshal(out, &parsed) != nil {
		return acceptanceForeignControls{}, nil
	}
	return acceptanceForeignControls{
		Labels:    parsed.Labels,
		Password:  parsed.Password,
		Focused:   parsed.Focused,
		FocusKind: parsed.Role,
	}, nil
}

func linuxScreen(ctx context.Context) (int, int) {
	text, err := linuxXdotoolOutput(ctx, "getdisplaygeometry")
	if err != nil {
		return 0, 0
	}
	fields := strings.Fields(text)
	if len(fields) < 2 {
		return 0, 0
	}
	w, errW := strconv.Atoi(fields[0])
	h, errH := strconv.Atoi(fields[1])
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0
	}
	return w, h
}

func linuxProcessImage(pid int) string {
	if pid <= 0 {
		return ""
	}
	target, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		return ""
	}
	return acceptanceLinuxExePath(target)
}

func linuxXprop(ctx context.Context, id uintptr, atom string) (string, error) {
	if _, err := exec.LookPath("xprop"); err != nil {
		return "", err
	}
	cmdCtx, cancel := context.WithTimeout(ctx, acceptanceForeignCommandWait)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "xprop", "-id", strconv.FormatUint(uint64(id), 10), atom)
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
		return "", context.DeadlineExceeded
	}
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// linuxXdotool runs xdotool only. A missing binary is the xdotool error.
// ydotool is never invoked from acceptance: it cannot name a window.
func linuxXdotool(ctx context.Context, args ...string) error {
	_, err := linuxXdotoolOutput(ctx, args...)
	return err
}

func linuxXdotoolWithin(ctx context.Context, args ...string) error {
	_, err := linuxXdotoolWithinOutput(ctx, args...)
	return err
}

func linuxXdotoolWithinOutput(ctx context.Context, args ...string) (string, error) {
	if _, err := exec.LookPath("xdotool"); err != nil {
		return "", errAcceptanceNoXdotool
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "xdotool", args...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err == nil {
		return text, nil
	}
	if ctx.Err() != nil {
		return text, ctx.Err()
	}
	msg := text
	if len(msg) > 180 {
		msg = msg[:180]
	}
	if msg == "" {
		return "", err
	}
	return text, fmt.Errorf("%w (%s)", err, msg)
}

func linuxXdotoolOutput(ctx context.Context, args ...string) (string, error) {
	if _, err := exec.LookPath("xdotool"); err != nil {
		return "", errAcceptanceNoXdotool
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx, cancel := context.WithTimeout(ctx, acceptanceForeignCommandWait)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "xdotool", args...)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if ctx.Err() != nil {
		return text, ctx.Err()
	}
	if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
		return text, context.DeadlineExceeded
	}
	if err != nil {
		msg := text
		if len(msg) > 180 {
			msg = msg[:180]
		}
		if msg == "" {
			return "", err
		}
		return text, fmt.Errorf("%w (%s)", err, msg)
	}
	return text, nil
}
