package guiapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAcceptancePosixSameImage(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "snake")
	if err := os.WriteFile(real, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "sub", "..", "snake")
	if !acceptancePosixSameImage(alias, real) {
		t.Fatalf("alias %q real %q", alias, real)
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	if acceptancePosixSameImage(other, real) || acceptancePosixSameImage("", real) || acceptancePosixSameImage(real, "") {
		t.Fatal("different or empty paths matched")
	}
	link := filepath.Join(dir, "snake-link")
	if err := os.Symlink(real, link); err == nil && !acceptancePosixSameImage(link, real) {
		t.Fatalf("symlink %q did not match %q", link, real)
	}
}

func TestAcceptanceForeignPickKeepsAnEmptyTitle(t *testing.T) {
	got, ok := acceptanceForeignPick([]acceptanceForeignWindow{
		{ID: 8, PID: 42, Area: 408 * 444, Frame: false, Title: "shadow"},
		{ID: 7, PID: 42, Area: 400 * 436, Frame: true, Title: ""},
		{ID: 9, PID: 99, Area: 2000 * 2000, Frame: true, Title: "other"},
	}, 42)
	if !ok || got.ID != 7 || got.Title != "" {
		t.Fatalf("pick %+v ok=%v", got, ok)
	}
}

func TestAcceptanceX11CommandsStayOnTheWindow(t *testing.T) {
	search := strings.Join(acceptanceX11SearchArgs(42), " ")
	if search != "search --onlyvisible --pid 42" || strings.Contains(search, "--name") {
		t.Fatalf("search %q", search)
	}
	key, err := acceptanceX11KeyArgs("left")
	joined := strings.Join(key, " ")
	if err != nil || joined != "key --clearmodifiers Left" || strings.Contains(joined, "--window") || strings.Contains(joined, "ydotool") {
		t.Fatalf("key %q err=%v", joined, err)
	}
	if _, err := acceptanceX11KeyArgs("tab"); err == nil {
		t.Fatal("unknown key was accepted")
	}
	if strings.Join(acceptanceX11ActivateArgs(7), " ") != "windowactivate --sync 7" {
		t.Fatalf("activate %v", acceptanceX11ActivateArgs(7))
	}
	if strings.Join(acceptanceX11ClickArgs(3, 9), " ") != "mousemove --sync 3 9 click 1" {
		t.Fatalf("click %v", acceptanceX11ClickArgs(3, 9))
	}
	geom := strings.Join(acceptanceX11SearchGeometryArgs(42), " ")
	if geom != "search --all --onlyvisible --pid 42 --name .* getwindowgeometry --shell %@" ||
		strings.Contains(geom, "--window") || strings.Contains(geom, "ydotool") || strings.Contains(geom, "%1") {
		t.Fatalf("geometry %q", geom)
	}
}

func TestAcceptanceX11GeometryListKeepsCompleteWindows(t *testing.T) {
	text := strings.Join([]string{
		"WINDOW=7",
		"X=8",
		"Y=9",
		"WIDTH=400",
		"HEIGHT=300",
		"SCREEN=0",
		"WINDOW=11",
		"X=-4",
		"Y=2",
		"WIDTH=20",
		"HEIGHT=20",
		"SCREEN=0",
		"WINDOW=15",
		"X=1",
		"Y=2",
		"WIDTH=800",
	}, "\n")
	got := acceptanceParseX11GeometryList(text)
	if len(got) != 2 || got[0].ID != 7 || got[0].X != 8 || got[0].Y != 9 || got[0].W != 400 || got[0].H != 300 {
		t.Fatalf("first %+v", got)
	}
	if got[1].ID != 11 || got[1].X != -4 || got[1].W != 20 || got[1].H != 20 {
		t.Fatalf("second %+v", got[1])
	}
	if acceptanceForeignPixelArea(0, 10) != 0 || acceptanceForeignPixelArea(-3, 9) != 0 || acceptanceForeignPixelArea(3, 4) != 12 {
		t.Fatal("non-positive or ordinary area")
	}
	max := int(^uint(0) >> 1)
	if acceptanceForeignPixelArea(max, max) != max || acceptanceForeignPixelArea(max, 2) != max {
		t.Fatalf("clamp %d %d", acceptanceForeignPixelArea(max, max), acceptanceForeignPixelArea(max, 2))
	}
	if edge, ok := acceptanceForeignCorner(-4, 20); !ok || edge != 16 {
		t.Fatalf("corner %d ok=%v", edge, ok)
	}
	if _, ok := acceptanceForeignCorner(max, 2); ok {
		t.Fatal("overflowing corner was usable")
	}
	if _, ok := acceptanceForeignCorner(8, 0); ok {
		t.Fatal("empty extent was usable")
	}
}

func TestAcceptanceForeignTypeProbeAsksOnlyTheWindowsThatCanWin(t *testing.T) {
	windows := []acceptanceForeignWindow{
		{ID: 1, Area: 40 * 40, Frame: true},
		{ID: 2, Area: 800 * 600, Frame: true},
		{ID: 3, Area: 400 * 400, Frame: true},
		{ID: 4, Area: 10 * 10, Frame: true},
	}
	order := acceptanceForeignTypeProbeOrder(windows)
	if len(order) != 2 || windows[order[0]].ID != 2 || windows[order[1]].ID != 3 {
		t.Fatalf("order %v", order)
	}
	if acceptanceForeignTypeProbeOrder([]acceptanceForeignWindow{{ID: 2, Area: 800 * 600, Frame: true}}) != nil {
		t.Fatal("one window needs no type")
	}
	if acceptanceForeignTypeProbeOrder([]acceptanceForeignWindow{
		{ID: 2, Area: 800 * 600, Frame: true},
		{ID: 1, Area: 40 * 40, Frame: true},
	}) != nil {
		t.Fatal("a window below a quarter of the largest cannot take the lead")
	}
	same := []acceptanceForeignWindow{
		{ID: 8, Area: 400 * 400, Frame: true},
		{ID: 9, Area: 400 * 400, Frame: true},
	}
	order = acceptanceForeignTypeProbeOrder(same)
	if len(order) != 2 || same[order[0]].ID != 8 || same[order[1]].ID != 9 {
		t.Fatalf("equal areas %v", order)
	}
	known := make([]bool, len(windows))
	if acceptanceForeignTypeProbeStop(windows, order, known) {
		t.Fatal("nothing has been read")
	}
	known[order[0]] = true
	if !acceptanceForeignTypeProbeStop(windows, order, known) {
		t.Fatal("largest frame settles the probe")
	}
	windows[order[0]].Frame = false
	if acceptanceForeignTypeProbeStop(windows, order, known) {
		t.Fatal("an unread challenger can still be the frame")
	}
	known[order[1]] = true
	windows[order[1]].Frame = true
	if !acceptanceForeignTypeProbeStop(windows, order, known) {
		t.Fatal("a frame large enough to beat the shadow settles the probe")
	}
	windows[order[1]].Frame = false
	if !acceptanceForeignTypeProbeStop(windows, order, known) {
		t.Fatal("every challenger was read")
	}
	tied := []acceptanceForeignWindow{
		{ID: 2, Area: 800 * 600, Frame: false},
		{ID: 8, Area: 400 * 400, Frame: true},
		{ID: 9, Area: 400 * 400, Frame: true},
	}
	tiedOrder := acceptanceForeignTypeProbeOrder(tied)
	if len(tiedOrder) != 3 {
		t.Fatalf("tied order %v", tiedOrder)
	}
	tiedKnown := make([]bool, len(tied))
	if acceptanceForeignApplyProbedType(tied, tiedOrder, tiedKnown, tiedOrder[0], false) {
		t.Fatal("largest shadow leaves the probe open")
	}
	if acceptanceForeignApplyProbedType(tied, tiedOrder, tiedKnown, tiedOrder[1], true) {
		t.Fatal("an equal-area window is still unread")
	}
	if !acceptanceForeignApplyProbedType(tied, tiedOrder, tiedKnown, tiedOrder[2], false) {
		t.Fatal("the equal-area pair is read")
	}
	if tied[1].Frame != true || tied[2].Frame != false {
		t.Fatalf("settled frames %+v", tied)
	}
	half := []acceptanceForeignWindow{
		{ID: 2, Area: 800 * 600, Frame: true},
		{ID: 3, Area: 400 * 400, Frame: true},
	}
	halfOrder := acceptanceForeignTypeProbeOrder(half)
	halfKnown := make([]bool, len(half))
	if acceptanceForeignApplyProbedType(half, halfOrder, halfKnown, halfOrder[0], false) {
		t.Fatal("one shadow is not a finished probe")
	}
	acceptanceForeignClearUnsettledTypes(half)
	if !half[0].Frame || !half[1].Frame {
		t.Fatal("an unfinished probe must leave both windows as frames")
	}
}

func TestAcceptanceX11FrameClassAndGeometry(t *testing.T) {
	if !acceptanceX11Frame("") || !acceptanceX11Frame("_NET_WM_WINDOW_TYPE_NORMAL") || !acceptanceX11Frame("_NET_WM_WINDOW_TYPE_DIALOG") {
		t.Fatal("normal and dialog windows must stay activatable, and a missing type must too")
	}
	if acceptanceX11Frame("_NET_WM_WINDOW_TYPE_UTILITY") || acceptanceX11Frame("_NET_WM_WINDOW_TYPE_MENU") {
		t.Fatal("utility and menu windows are shadows")
	}
	if acceptanceX11Class(`WM_CLASS(STRING) = "snake", "Snake"`) != "Snake" || acceptanceX11Class("none") != "" {
		t.Fatalf("class %q", acceptanceX11Class(`WM_CLASS(STRING) = "snake", "Snake"`))
	}
	x, y, w, h, ok := acceptanceParseX11Geometry("X=8\nY=9\nWIDTH=20\nHEIGHT=30\n")
	if !ok || x != 8 || y != 9 || w != 20 || h != 30 {
		t.Fatalf("geometry %d %d %d %d ok=%v", x, y, w, h, ok)
	}
	if _, _, _, _, ok := acceptanceParseX11Geometry("X=1\nY=2\nWIDTH=3\n"); ok {
		t.Fatal("incomplete geometry parsed")
	}
}

func TestAcceptanceX11DisplayBlock(t *testing.T) {
	if !errors.Is(acceptanceX11DisplayBlock(false, true, "x11"), errAcceptanceNoXdotool) {
		t.Fatal("missing xdotool")
	}
	if !errors.Is(acceptanceX11DisplayBlock(true, false, "wayland"), errAcceptanceWayland) {
		t.Fatal("wayland without display")
	}
	if !errors.Is(acceptanceX11DisplayBlock(true, false, "x11"), errAcceptanceNoDisplay) {
		t.Fatal("x11 without display")
	}
	if err := acceptanceX11DisplayBlock(true, true, "wayland"); err != nil {
		t.Fatal(err)
	}
	if err := acceptanceX11DisplayBlock(true, true, ""); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptanceDarwinKeyCodes(t *testing.T) {
	want := map[string]int{"left": 123, "right": 124, "down": 125, "up": 126, "space": 49, "enter": 36, "z": 6, "x": 7, "c": 8}
	for key, code := range want {
		got, ok := acceptanceDarwinKeyCode(key)
		if !ok || got != code {
			t.Fatalf("%s got %d ok=%v", key, got, ok)
		}
	}
	if _, ok := acceptanceDarwinKeyCode("tab"); ok {
		t.Fatal("unknown darwin key")
	}
}

func foreignSnakeExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "snake")
	if err := os.WriteFile(exe, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return exe
}

func foreignSnakeScan(exe string) acceptanceForeignScan {
	return acceptanceForeignScan{Windows: []acceptanceForeignWindow{
		{ID: 1, PID: 42, Area: 10, Frame: true, Image: exe, Title: ""},
		{ID: 7, PID: 42, Area: 400 * 400, Frame: false, Image: exe, Title: "", Class: "game", Left: 10, Top: 20, Right: 410, Bottom: 420},
		{ID: 9, PID: 99, Area: 2000 * 2000, Frame: true, Image: exe, Title: "other"},
	}}
}

func foreignFrontObs(scan acceptanceForeignScan, id uintptr) desktopObservation {
	for _, win := range scan.Windows {
		if win.ID == id {
			return win.observation(0, 0)
		}
	}
	return desktopObservation{}
}

func TestAcceptanceForeignEmptyTitleIsOwned(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := acceptanceForeignScan{
		Wayland: true,
		Windows: []acceptanceForeignWindow{{
			ID: 7, PID: 42, Area: 400 * 400, Frame: true, Image: exe, Title: "",
		}},
	}
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		return scan, nil
	}
	acceptanceForeignAnswersHook = func(pid int, id uintptr) bool {
		return pid == 42 && id == 7
	}
	pid, kill, err := (&foreignDesktopSession{}).Start(context.Background(), exe, t.TempDir())
	if kill != nil {
		defer kill()
	}
	if err != nil || pid != 42 {
		t.Fatalf("pid=%d err=%v", pid, err)
	}
}

func TestAcceptanceForeignWaitHungWhenTheWindowNeverAnswers(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	answers := 0
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		return scan, nil
	}
	acceptanceForeignAnswersHook = func(int, uintptr) bool {
		answers++
		return false
	}
	_, _, err := (&foreignDesktopSession{}).Start(context.Background(), exe, t.TempDir())
	if !errors.Is(err, errAcceptanceHung) || answers < 1 {
		t.Fatalf("err=%v answers=%d", err, answers)
	}
}

func TestAcceptanceForeignWaitMissesADifferentImage(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(filepath.Join(t.TempDir(), "helper"))
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		return scan, nil
	}
	acceptanceForeignAnswersHook = func(int, uintptr) bool {
		t.Fatal("answers called for a different image")
		return false
	}
	_, _, err := (&foreignDesktopSession{}).Start(context.Background(), exe, t.TempDir())
	if err == nil || errors.Is(err, errAcceptanceHung) || errors.Is(err, errAcceptanceWayland) || !strings.Contains(err.Error(), "没有等到该进程的可见窗口") {
		t.Fatalf("err=%v", err)
	}
}

func TestAcceptanceForeignWaylandWithoutXWindow(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		return acceptanceForeignScan{Wayland: true}, nil
	}
	acceptanceForeignAnswersHook = func(int, uintptr) bool {
		t.Fatal("answers called without a window")
		return false
	}
	_, _, err := (&foreignDesktopSession{}).Start(context.Background(), exe, t.TempDir())
	if !errors.Is(err, errAcceptanceWayland) {
		t.Fatalf("err=%v", err)
	}
}

func TestAcceptanceForeignIgnoresAnotherProcess(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		return acceptanceForeignScan{Windows: []acceptanceForeignWindow{{
			ID: 9, PID: 99, Area: 2000 * 2000, Frame: true, Image: exe, Title: "other",
		}}}, nil
	}
	acceptanceForeignAnswersHook = func(int, uintptr) bool {
		t.Fatal("answers called for another process")
		return false
	}
	acceptanceForeignActivateHook = func(int, uintptr) error {
		t.Fatal("activate called for another process")
		return nil
	}
	_, _, err := (&foreignDesktopSession{}).Start(context.Background(), exe, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "没有等到该进程的可见窗口") {
		t.Fatalf("err=%v", err)
	}
}

func TestAcceptanceForeignKeysTheOwnedWindow(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	var keys []string
	var activates []uintptr
	clicks := 0
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		return scan, nil
	}
	acceptanceForeignAnswersHook = func(pid int, id uintptr) bool {
		return pid == 42 && id == 7
	}
	acceptanceForeignActivateHook = func(pid int, id uintptr) error {
		if pid != 42 {
			t.Errorf("activate pid %d", pid)
		}
		activates = append(activates, id)
		return nil
	}
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		return foreignFrontObs(scan, 7), true
	}
	acceptanceForeignKeyHook = func(pid int, key string) error {
		if pid != 42 {
			t.Errorf("key pid %d", pid)
		}
		keys = append(keys, key)
		return nil
	}
	acceptanceForeignClickHook = func(int, int, int) error {
		clicks++
		return nil
	}
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status != acceptanceStatusPassed || strings.Join(keys, ",") != "left,right,down" || clicks != 0 {
		t.Fatalf("status=%s reason=%s keys=%v clicks=%d", acc.Status, acc.Reason, keys, clicks)
	}
	if len(activates) != 3 {
		t.Fatalf("activates=%v", activates)
	}
	for _, id := range activates {
		if id != 7 {
			t.Fatalf("activates=%v", activates)
		}
	}
}

func TestAcceptanceForeignWrongForegroundDoesNotSend(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		obs := foreignFrontObs(scan, 7)
		obs.windowID = 8
		return obs, true
	}
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status == acceptanceStatusPassed || len(*keys) != 0 || !acceptanceDetailHas(acc, "image_mismatch") || !strings.Contains(acc.Reason, "前台窗口不是刚激活的那个") {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
}

func TestAcceptanceForeignWrongProcessDoesNotSend(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		obs := foreignFrontObs(scan, 7)
		obs.processID = 99
		return obs, true
	}
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status == acceptanceStatusPassed || len(*keys) != 0 || !acceptanceDetailHas(acc, "image_mismatch") || !strings.Contains(acc.Reason, "前台映像路径与刚构建的程序不一致") {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
}

func TestAcceptanceForeignSecureInputDoesNotSend(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		obs := foreignFrontObs(scan, 7)
		obs.PasswordEdit = true
		return obs, true
	}
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status == acceptanceStatusPassed || len(*keys) != 0 || !acceptanceDetailHas(acc, "handoff_refused") {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
}

func TestAcceptanceForeignControlTimeoutDoesNotSend(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignControlsHook = func(int, uintptr) (acceptanceForeignControls, error) {
		return acceptanceForeignControls{}, errAcceptanceHung
	}
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status == acceptanceStatusPassed || len(*keys) != 0 || !strings.Contains(acc.Reason, "窗口没有响应") {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
}

func TestAcceptanceForeignDisplayBlockDoesNotLaunch(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	cases := []struct {
		err    error
		reason string
	}{
		{errAcceptanceNoXdotool, "没有 xdotool，不能验收窗口程序。没有发送键鼠。"},
		{errAcceptanceNoDisplay, "没有 X11 显示，不能验收窗口程序。没有发送键鼠。"},
		{errAcceptanceWayland, "当前会话是 Wayland，没有这个进程的 X11 窗口。没有发送键鼠。"},
		{errAcceptanceNoAX, "没有辅助功能权限，不能把按键送进刚构建的窗口。没有发送键鼠。"},
		{errors.New("boom"), "CreateProcess 失败：boom。没有发送键鼠。"},
	}
	for _, tc := range cases {
		launches := 0
		acceptanceForeignDisplayHook = func() error { return tc.err }
		acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
			launches++
			return 42, func() {}, nil
		}
		acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
		if launches != 0 || acc.Status != acceptanceStatusPlatformBlocked || acc.Reason != tc.reason {
			t.Fatalf("err=%v launches=%d acc=%+v", tc.err, launches, acc)
		}
	}
}

func TestAcceptanceForeignConfirmLeavesBeforeTheKey(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignConfirmHook = func() (uintptr, bool) { return 8, true }
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status == acceptanceStatusPassed || len(*keys) != 0 || !strings.Contains(acc.Reason, "前台窗口不是刚激活的那个") {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
}

func TestAcceptanceForeignStartRefusesWithoutLaunchHook(t *testing.T) {
	lockAcceptanceHooks(t)
	_, _, err := (&foreignDesktopSession{}).Start(context.Background(), foreignSnakeExe(t), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "refusing to launch a window under test") {
		t.Fatalf("err=%v", err)
	}
}

func TestAcceptanceForeignUnresponsiveOtherWindowDoesNotSend(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		obs := foreignFrontObs(scan, 7)
		obs.windowID = 8
		obs.unresponsive = true
		return obs, true
	}
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status == acceptanceStatusPassed || len(*keys) != 0 || !acceptanceDetailHas(acc, "image_mismatch") || !strings.Contains(acc.Reason, "前台窗口不是刚激活的那个") || strings.Contains(acc.Reason, "窗口没有响应") {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
}

func TestAcceptanceForeignUnresponsiveOwnedWindowDoesNotSend(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		obs := foreignFrontObs(scan, 7)
		obs.unresponsive = true
		return obs, true
	}
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status == acceptanceStatusPassed || len(*keys) != 0 || !acceptanceDetailHas(acc, "observe_failed") || !strings.Contains(acc.Reason, "窗口没有响应") {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
}

func TestAcceptanceForeignUnresponsiveOtherProcessDoesNotSend(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		obs := foreignFrontObs(scan, 7)
		obs.processID = 99
		obs.unresponsive = true
		return obs, true
	}
	acc := runDesktopAcceptance(context.Background(), &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status == acceptanceStatusPassed || len(*keys) != 0 || !acceptanceDetailHas(acc, "image_mismatch") || !strings.Contains(acc.Reason, "前台映像路径与刚构建的程序不一致") || strings.Contains(acc.Reason, "窗口没有响应") {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
}

func TestAcceptanceForeignSearchToolMissDoesNotWait(t *testing.T) {
	lockAcceptanceHooks(t)
	calls := 0
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		calls++
		return acceptanceForeignScan{}, errAcceptanceNoXdotool
	}
	_, _, err := (&foreignDesktopSession{}).Start(context.Background(), foreignSnakeExe(t), t.TempDir())
	if !errors.Is(err, errAcceptanceNoXdotool) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestAcceptanceForeignWaylandSession(t *testing.T) {
	if !acceptanceForeignWaylandSession("wayland", "", "") || !acceptanceForeignWaylandSession("WAYLAND", ":0", "") {
		t.Fatal("session type")
	}
	if !acceptanceForeignWaylandSession("", ":0", "wayland-0") || !acceptanceForeignWaylandSession("", "", "wayland-0") {
		t.Fatal("WAYLAND_DISPLAY stays set beside DISPLAY")
	}
	if acceptanceForeignWaylandSession("x11", ":0", "") || acceptanceForeignWaylandSession("", ":0", "  ") {
		t.Fatal("plain X11")
	}
	if acceptanceForeignWaylandSession("x11", ":0", "wayland-0") || acceptanceForeignWaylandSession("X11", "", "wayland-0") {
		t.Fatal("explicit X11 keeps a leftover WAYLAND_DISPLAY from turning the miss into Wayland")
	}
}

func TestAcceptanceLinuxExePathStripsDeleted(t *testing.T) {
	if acceptanceLinuxExePath("/usr/bin/snake (deleted)") != "/usr/bin/snake" {
		t.Fatal("deleted suffix")
	}
	if acceptanceLinuxExePath("  /tmp/snake (deleted)  ") != "/tmp/snake" {
		t.Fatal("trimmed deleted suffix")
	}
	if acceptanceLinuxExePath("/usr/bin/snake") != "/usr/bin/snake" || acceptanceLinuxExePath("") != "" {
		t.Fatal("ordinary path")
	}
}

func TestAcceptanceX11SearchMiss(t *testing.T) {
	parentDeadline := context.DeadlineExceeded
	if !errors.Is(acceptanceX11SearchMiss(parentDeadline, parentDeadline, ""), parentDeadline) {
		t.Fatal("parent deadline")
	}
	if !errors.Is(acceptanceX11SearchMiss(context.Canceled, nil, "7"), context.Canceled) {
		t.Fatal("parent cancel")
	}
	if !errors.Is(acceptanceX11SearchMiss(nil, errAcceptanceNoXdotool, ""), errAcceptanceNoXdotool) {
		t.Fatal("missing xdotool")
	}
	if !errors.Is(acceptanceX11SearchMiss(nil, context.Canceled, ""), context.Canceled) {
		t.Fatal("child cancel")
	}
	if err := acceptanceX11SearchMiss(nil, context.DeadlineExceeded, ""); err != nil {
		t.Fatalf("child timeout is a retryable miss: %v", err)
	}
	if err := acceptanceX11SearchMiss(nil, context.DeadlineExceeded, "7"); err != nil {
		t.Fatalf("child timeout with partial output is still a miss: %v", err)
	}
	if err := acceptanceX11SearchMiss(nil, errors.New("exit status 1"), ""); err != nil {
		t.Fatalf("empty search is no window: %v", err)
	}
	boom := errors.New("exit status 1")
	if !errors.Is(acceptanceX11SearchMiss(nil, boom, "7\n"), boom) {
		t.Fatal("output plus an error is returned")
	}
	if acceptanceX11SearchMiss(nil, nil, "7") != nil {
		t.Fatal("successful search")
	}
}

func TestAcceptanceForeignScanBudget(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	if !acceptanceForeignScanBudgetOpen(start, start.Add(acceptanceAttachWindow-time.Millisecond)) {
		t.Fatal("inside the attach budget")
	}
	if acceptanceForeignScanBudgetOpen(start, start.Add(acceptanceAttachWindow)) {
		t.Fatal("budget closed")
	}
	if !acceptanceForeignScanBudgetOpen(time.Time{}, start) {
		t.Fatal("foreground read is not on the scan budget")
	}
}

func TestAcceptanceForeignRememberWindow(t *testing.T) {
	var got []acceptanceForeignWindow
	for i := 1; i <= 16; i++ {
		got = acceptanceForeignRememberWindow(got, acceptanceForeignWindow{ID: uintptr(i), Area: 10})
	}
	if len(got) != 16 {
		t.Fatalf("tinies %d", len(got))
	}
	got = acceptanceForeignRememberWindow(got, acceptanceForeignWindow{ID: 100, Area: 10})
	if len(got) != 16 || got[0].ID != 1 {
		t.Fatal("17th tiny")
	}
	got = acceptanceForeignRememberWindow(got, acceptanceForeignWindow{ID: 150, Area: 20})
	if len(got) != 16 || got[0].ID != 150 || acceptanceForeignHasID(got, 1) {
		t.Fatalf("larger tiny %+v", got)
	}
	got = acceptanceForeignRememberWindow(got, acceptanceForeignWindow{ID: 200, Area: 800 * 600})
	if len(got) != 1 || got[0].ID != 200 {
		t.Fatalf("sizable replaces tinies %+v", got)
	}
	got = acceptanceForeignRememberWindow(got, acceptanceForeignWindow{ID: 201, Area: 20})
	if len(got) != 1 || got[0].ID != 200 {
		t.Fatal("tiny after sizable")
	}
	got = acceptanceForeignRememberWindow(got, acceptanceForeignWindow{ID: 202, Area: acceptanceForegroundMinArea})
	if len(got) != 2 || got[1].ID != 202 {
		t.Fatalf("second sizable %+v", got)
	}
	if next := acceptanceForeignRememberWindow(got, acceptanceForeignWindow{ID: 0, Area: 900 * 900}); len(next) != 2 {
		t.Fatal("zero id")
	}
	full := []acceptanceForeignWindow{}
	for i := 1; i <= 16; i++ {
		full = acceptanceForeignRememberWindow(full, acceptanceForeignWindow{ID: uintptr(i), Area: 400 * 400})
	}
	full = acceptanceForeignRememberWindow(full, acceptanceForeignWindow{ID: 99, Area: 800 * 600})
	if len(full) != 16 || full[0].ID != 99 || acceptanceForeignHasID(full, 1) || full[15].ID != 16 {
		t.Fatalf("larger window %+v", full)
	}
	skipped := acceptanceForeignRememberWindow(full, acceptanceForeignWindow{ID: 50, Area: acceptanceForegroundMinArea, Frame: true})
	if len(skipped) != 16 || skipped[0].ID != 99 || acceptanceForeignHasID(skipped, 50) {
		t.Fatalf("worse window %+v", skipped)
	}
	framed := acceptanceForeignRememberWindow(skipped, acceptanceForeignWindow{ID: 77, Area: 400 * 400, Frame: true})
	if len(framed) != 16 || !acceptanceForeignHasID(framed, 77) || !acceptanceForeignHasID(framed, 99) || acceptanceForeignHasID(framed, 2) {
		t.Fatalf("frame %+v", framed)
	}
}

func acceptanceForeignHasID(windows []acceptanceForeignWindow, id uintptr) bool {
	for _, w := range windows {
		if w.ID == id {
			return true
		}
	}
	return false
}

func TestAcceptanceForeignControlCooldown(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	if acceptanceForeignControlCooling(time.Time{}, start) {
		t.Fatal("no failure")
	}
	if !acceptanceForeignControlCooling(start, start.Add(acceptanceForeignControlCooldown-time.Millisecond)) {
		t.Fatal("inside cooldown")
	}
	if acceptanceForeignControlCooling(start, start.Add(acceptanceForeignControlCooldown)) {
		t.Fatal("cooldown elapsed")
	}
}

func TestAcceptancePollForeground(t *testing.T) {
	lockAcceptanceHooks(t)
	reads := 0
	var limits []time.Duration
	if err := acceptancePollForeground(7, func(limit time.Duration) (uintptr, bool) {
		reads++
		limits = append(limits, limit)
		return 7, true
	}); err != nil || reads != 1 || len(limits) != 1 || limits[0] != acceptanceForeignFocusSlice {
		t.Fatalf("immediate err=%v reads=%d limits=%v", err, reads, limits)
	}
	reads = 0
	limits = nil
	if err := acceptancePollForeground(7, func(limit time.Duration) (uintptr, bool) {
		reads++
		limits = append(limits, limit)
		if reads >= 3 {
			return 7, true
		}
		return 3, true
	}); err != nil || reads != 3 || limits[0] != acceptanceForeignFocusSlice {
		t.Fatalf("retry err=%v reads=%d limits=%v", err, reads, limits)
	}
	reads = 0
	if err := acceptancePollForeground(0, func(time.Duration) (uintptr, bool) {
		reads++
		return 0, true
	}); err == nil || reads != 0 || err.Error() != "window did not become foreground" {
		t.Fatalf("zero err=%v reads=%d", err, reads)
	}
	if err := acceptancePollForeground(7, func(time.Duration) (uintptr, bool) { return 3, true }); err == nil || err.Error() != "window did not become foreground" {
		t.Fatalf("give up %v", err)
	}
}

func TestAcceptanceDarwinFrontSkipsATinyOverlay(t *testing.T) {
	got, ok := acceptanceDarwinFrontChoice([]acceptanceForeignWindow{
		{ID: 1, Area: 20 * 20, Frame: true},
		{ID: 2, Area: 900 * 900, Frame: false},
		{ID: 3, Area: 800 * 600, Frame: true},
	})
	if !ok || got.ID != 2 {
		t.Fatalf("front sizable window %+v ok=%v", got, ok)
	}
	got, ok = acceptanceDarwinFrontChoice([]acceptanceForeignWindow{
		{ID: 6, Area: acceptanceForegroundMinArea, Frame: true},
		{ID: 7, Area: 1000 * 1000, Frame: true},
	})
	if !ok || got.ID != 6 {
		t.Fatalf("first large window %+v ok=%v", got, ok)
	}
	got, ok = acceptanceDarwinFrontChoice([]acceptanceForeignWindow{
		{ID: 4, Area: 8 * 8, Frame: true},
	})
	if !ok || got.ID != 4 {
		t.Fatalf("only overlay %+v ok=%v", got, ok)
	}
	got, ok = acceptanceDarwinFrontChoice([]acceptanceForeignWindow{
		{ID: 5, Area: 900 * 900, Frame: false},
	})
	if !ok || got.ID != 5 {
		t.Fatalf("large non-frame %+v ok=%v", got, ok)
	}
	got, ok = acceptanceDarwinFrontChoice([]acceptanceForeignWindow{
		{ID: 8, Area: 10 * 10, Frame: false},
		{ID: 9, Area: 12 * 12, Frame: true},
	})
	if !ok || got.ID != 9 {
		t.Fatalf("tiny layer-0 %+v ok=%v", got, ok)
	}
	got, ok = acceptanceDarwinFrontChoice([]acceptanceForeignWindow{
		{ID: 10, Area: 10 * 10, Frame: false},
	})
	if !ok || got.ID != 10 {
		t.Fatalf("tiny non-frame %+v ok=%v", got, ok)
	}
	if _, ok = acceptanceDarwinFrontChoice([]acceptanceForeignWindow{
		{ID: 0, Area: 800 * 600, Frame: true},
		{Area: 0, Frame: true},
	}); ok {
		t.Fatal("empty identity")
	}
}

func TestAcceptanceX11PidReply(t *testing.T) {
	if !errors.Is(acceptanceX11PidReply(7, "", context.DeadlineExceeded), errAcceptanceHung) {
		t.Fatal("deadline is hung")
	}
	if !errors.Is(acceptanceX11PidReply(7, "7", errAcceptanceHung), errAcceptanceHung) {
		t.Fatal("hung stays hung")
	}
	boom := errors.New("exit status 1")
	if !errors.Is(acceptanceX11PidReply(7, "", boom), boom) {
		t.Fatal("other error")
	}
	if err := acceptanceX11PidReply(7, "nope", nil); err == nil || err.Error() != "window pid mismatch" {
		t.Fatalf("bad text %v", err)
	}
	if err := acceptanceX11PidReply(7, "8", nil); err == nil || err.Error() != "window pid mismatch" {
		t.Fatalf("other pid %v", err)
	}
	if acceptanceX11PidReply(7, " 7\n", nil) != nil {
		t.Fatal("matching pid")
	}
}

func TestAcceptanceForeignCancelDuringWait(t *testing.T) {
	lockAcceptanceHooks(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		cancel()
		return acceptanceForeignScan{}, errAcceptanceHung
	}
	acc := runDesktopAcceptance(ctx, &foreignDesktopSession{}, foreignSnakeExe(t), t.TempDir(), nil, nil)
	if acc.Status != acceptanceStatusCancelled || acc.Reason != acceptanceReasonCancelled {
		t.Fatalf("acc=%+v", acc)
	}
	if strings.Contains(acc.Reason, "窗口没有响应") || strings.Contains(acc.Reason, "CreateProcess") {
		t.Fatalf("reason=%s", acc.Reason)
	}
}

func TestAcceptanceForeignCancelDuringObserve(t *testing.T) {
	lockAcceptanceHooks(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		cancel()
		return acceptanceForeignScan{}, errAcceptanceHung
	}
	if _, err := (&foreignDesktopSession{}).Observe(ctx, 42); !errors.Is(err, context.Canceled) {
		t.Fatalf("observe %v", err)
	}

	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	calls := 0
	var keys []string
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		calls++
		if calls == 1 {
			return scan, nil
		}
		runCancel()
		return acceptanceForeignScan{}, errAcceptanceHung
	}
	acceptanceForeignAnswersHook = func(pid int, id uintptr) bool {
		return pid == 42 && id == 7
	}
	acceptanceForeignKeyHook = func(int, string) error {
		keys = append(keys, "sent")
		return nil
	}
	acc := runDesktopAcceptance(runCtx, &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status != acceptanceStatusCancelled || acc.Reason != acceptanceReasonCancelled || len(keys) != 0 {
		t.Fatalf("calls=%d keys=%v acc=%+v", calls, keys, acc)
	}
	if strings.Contains(acc.Reason, "没有可见窗口") || strings.Contains(acc.Reason, "窗口没有响应") {
		t.Fatalf("reason=%s", acc.Reason)
	}
	if len(acc.Checks) != 1 || acc.Checks[0].Detail != "cancelled" {
		t.Fatalf("checks=%+v", acc.Checks)
	}
}

func TestAcceptanceForeignCancelDuringAfterObserve(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	var keys []string
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		calls++
		// wait, the pre-key observe, and claim each list once. The next
		// list is the re-read after the key.
		if calls < 4 {
			return scan, nil
		}
		cancel()
		return acceptanceForeignScan{}, errAcceptanceHung
	}
	acceptanceForeignAnswersHook = func(pid int, id uintptr) bool {
		return pid == 42 && id == 7
	}
	acceptanceForeignActivateHook = func(int, uintptr) error { return nil }
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		return foreignFrontObs(scan, 7), true
	}
	acceptanceForeignKeyHook = func(pid int, key string) error {
		if pid != 42 {
			t.Errorf("key pid %d", pid)
		}
		keys = append(keys, key)
		return nil
	}
	acc := runDesktopAcceptance(ctx, &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status != acceptanceStatusCancelled || acc.Reason != acceptanceReasonCancelled || len(keys) != 1 {
		t.Fatalf("calls=%d keys=%v acc=%+v", calls, keys, acc)
	}
	if strings.Contains(acc.Reason, "观察窗口失败") || strings.Contains(acc.Reason, "窗口没有响应") {
		t.Fatalf("reason=%s", acc.Reason)
	}
}

func TestAcceptanceForeignCancelDuringKeyDoesNotSend(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := foreignSnakeExe(t)
	scan := foreignSnakeScan(exe)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	keys := installForeignSendProbe(t, exe, scan)
	acceptanceForeignActivateHook = func(int, uintptr) error {
		cancel()
		return nil
	}
	acc := runDesktopAcceptance(ctx, &foreignDesktopSession{}, exe, t.TempDir(), nil, nil)
	if acc.Status != acceptanceStatusCancelled || acc.Reason != acceptanceReasonCancelled || len(*keys) != 0 {
		t.Fatalf("keys=%v acc=%+v", *keys, acc)
	}
	if strings.Contains(acc.Reason, "按键失败") || strings.Contains(acc.Reason, "窗口没有响应") {
		t.Fatalf("reason=%s", acc.Reason)
	}
}

func TestAcceptanceLinuxATSPIScriptKeepsWalkingForAPassword(t *testing.T) {
	if strings.Contains(linuxATSPIScript, "len(labels) >= 24") {
		t.Fatal("the label cap stops the walk before a later password")
	}
	if !strings.Contains(linuxATSPIScript, "len(labels) < 24") || !strings.Contains(linuxATSPIScript, "if not secret:") {
		t.Fatal("password name is copied into focused, or labels are uncapped")
	}
	if strings.Contains(linuxATSPIScript, "kAXValue") || strings.Contains(linuxATSPIScript, "node.text") {
		t.Fatal("script reads a control value")
	}
}

func installForeignSendProbe(t *testing.T, exe string, scan acceptanceForeignScan) *[]string {
	t.Helper()
	var keys []string
	acceptanceForeignLaunchHook = func(context.Context, string, string) (int, func(), error) {
		return 42, func() {}, nil
	}
	acceptanceForeignWindowsHook = func(context.Context, int) (acceptanceForeignScan, error) {
		return scan, nil
	}
	acceptanceForeignAnswersHook = func(pid int, id uintptr) bool {
		return pid == 42 && id == 7
	}
	acceptanceForeignActivateHook = func(int, uintptr) error { return nil }
	acceptanceForeignForegroundHook = func() (desktopObservation, bool) {
		return foreignFrontObs(scan, 7), true
	}
	acceptanceForeignKeyHook = func(pid int, key string) error {
		if pid != 42 {
			t.Errorf("key pid %d", pid)
		}
		keys = append(keys, key)
		return nil
	}
	_ = exe
	return &keys
}
