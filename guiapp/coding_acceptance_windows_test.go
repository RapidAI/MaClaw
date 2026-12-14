//go:build windows

package guiapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
	"golang.org/x/sys/windows"
)

func TestAcceptanceHelperStdoutKeepsTheJSONObject(t *testing.T) {
	res, err := unmarshalAcceptanceHelperStdout([]byte("banner\n{\"ok\":true,\"text\":\"board\"}\n"))
	if err != nil || !res.OK || res.Text != "board" {
		t.Fatalf("stdout = %+v %v", res, err)
	}
	if _, err := unmarshalAcceptanceHelperStdout(nil); err == nil {
		t.Fatal("empty stdout should fail")
	}
}

func TestAcceptanceHelperFailLabelsTransport(t *testing.T) {
	sess := &realConsoleSession{}
	res, err := sess.failHelperLocked(errors.New("console helper closed"))
	if err == nil || res.Reason != "console_helper_failed" {
		t.Fatalf("transport %+v err=%v", res, err)
	}
	res, err = sess.failHelperLocked(context.Canceled)
	if !errors.Is(err, context.Canceled) || res.Reason != "" {
		t.Fatalf("cancel must stay unlabeled: %+v err=%v", res, err)
	}
}

func TestAcceptanceHelperObserveUsesOneCallback(t *testing.T) {
	cb := acceptanceEnumWindowsCB
	if cb == 0 {
		t.Fatal("window enum callback was not registered")
	}
	for i := 0; i < 32; i++ {
		if _, ok := acceptanceObservePID(-1); ok {
			t.Fatal("pid -1 has no window")
		}
	}
	if acceptanceEnumWindowsCB != cb {
		t.Fatal("window enum allocated a new callback")
	}
}

func TestAcceptanceHelperLineQueue(t *testing.T) {
	q := newAcceptanceLineQueue()
	q.push("probe")
	q.push(" {ok")
	got, err := q.next(context.Background())
	if err != nil || got != "probe" {
		t.Fatalf("first %q %v", got, err)
	}
	got, err = q.next(context.Background())
	if err != nil || got != " {ok" {
		t.Fatalf("second %q %v", got, err)
	}
	q.closeWith(errors.New("boom"))
	if _, err := q.next(context.Background()); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("close %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newAcceptanceLineQueue().next(ctx); err == nil {
		t.Fatal("cancelled next")
	}

	live := newAcceptanceLineQueue()
	go func() {
		time.Sleep(20 * time.Millisecond)
		live.push("late")
	}()
	wait, cancelWait := context.WithTimeout(context.Background(), time.Second)
	defer cancelWait()
	got, err = live.next(wait)
	if err != nil || got != "late" {
		t.Fatalf("late %q %v", got, err)
	}
}

func TestAcceptanceSessionLine(t *testing.T) {
	op, key, ok := parseAcceptanceSessionLine("probe")
	if !ok || op != "probe" || key != "" {
		t.Fatalf("probe: %q %q %v", op, key, ok)
	}
	op, key, ok = parseAcceptanceSessionLine("WRITE Enter")
	if !ok || op != "write" || key != "enter" {
		t.Fatalf("write: %q %q %v", op, key, ok)
	}
	if _, _, ok = parseAcceptanceSessionLine("write"); ok {
		t.Fatal("write without a key")
	}
	if _, _, ok = parseAcceptanceSessionLine("quit now"); ok {
		t.Fatal("quit with extra")
	}
}

func TestAcceptanceHelperReadsConsoleScreenNotStdoutPipe(t *testing.T) {
	prev := acceptanceHelperTimeout
	acceptanceHelperTimeout = 30 * time.Second
	t.Cleanup(func() { acceptanceHelperTimeout = prev })

	pid, kill := startAcceptanceConsoleFixture(t)
	t.Cleanup(kill)
	sess := &realConsoleSession{}
	t.Cleanup(sess.closeHelper)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var probe consoleHelperResult
	var err error
	for attempt := 1; attempt <= 4; attempt++ {
		probe, err = sess.Probe(ctx, pid)
		if err == nil && probe.OK {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil || !probe.OK {
		t.Fatalf("probe = %+v err=%v", probe, err)
	}
	var grid consoleGrid
	for attempt := 1; attempt <= 4; attempt++ {
		grid, err = sess.Read(ctx, pid)
		if err == nil && strings.Contains(grid.text, "MACLAW_ACCEPT_BUFFER") {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil || !strings.Contains(grid.text, "MACLAW_ACCEPT_BUFFER") {
		t.Fatalf("piped session did not read the console screen: %q err=%v", grid.text, err)
	}
	if err := sess.Write(ctx, pid, "enter"); err != nil {
		t.Fatalf("write via CONIN$: %v", err)
	}
	if _, err := sess.Read(ctx, pid); err != nil {
		t.Fatalf("second read: %v", err)
	}
	if sess.helperStarts != 1 {
		t.Fatalf("helper processes = %d, want one attachment", sess.helperStarts)
	}
}

func startAcceptanceConsoleFixture(t *testing.T) (int, func()) {
	t.Helper()
	comspec := os.Getenv("ComSpec")
	if strings.TrimSpace(comspec) == "" {
		comspec = `C:\Windows\System32\cmd.exe`
	}
	cmdLine := acceptanceQuoteWindowsArg(comspec) + ` /c "echo MACLAW_ACCEPT_BUFFER& ping -n 60 127.0.0.1 >nul"`
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	err := windows.CreateProcess(
		windows.StringToUTF16Ptr(comspec),
		windows.StringToUTF16Ptr(cmdLine),
		nil,
		nil,
		false,
		windows.CREATE_NEW_CONSOLE|windows.CREATE_NEW_PROCESS_GROUP,
		nil,
		nil,
		&si,
		&pi,
	)
	if err != nil {
		t.Fatalf("fixture console: %v", err)
	}
	_ = windows.CloseHandle(pi.Thread)
	pid := int(pi.ProcessId)
	proc := pi.Process
	return pid, func() {
		cmd := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid))
		_ = cmd.Run()
		_ = windows.CloseHandle(proc)
	}
}

func TestAcceptanceConsoleStructSizes(t *testing.T) {
	if unsafe.Sizeof(acceptanceInputRecord{}) != 24 {
		t.Fatalf("INPUT_RECORD size = %d, want 24", unsafe.Sizeof(acceptanceInputRecord{}))
	}
	if unsafe.Sizeof(acceptanceCharInfo{}) != 4 {
		t.Fatalf("CHAR_INFO size = %d, want 4", unsafe.Sizeof(acceptanceCharInfo{}))
	}
	if unsafe.Sizeof(acceptanceSmallRect{}) != 8 {
		t.Fatalf("SMALL_RECT size = %d, want 8", unsafe.Sizeof(acceptanceSmallRect{}))
	}
	if unsafe.Sizeof(acceptanceConsoleScreenBufferInfo{}) != 22 {
		t.Fatalf("CONSOLE_SCREEN_BUFFER_INFO size = %d, want 22", unsafe.Sizeof(acceptanceConsoleScreenBufferInfo{}))
	}
	key := acceptanceInputRecord{EventType: 0x0001, KeyDown: 1, Repeat: 1, VK: 0x25, Control: 0x0100}
	if key.Control != 0x0100 || key.Rune != 0 {
		t.Fatal("arrow record must set ENHANCED_KEY and leave UnicodeChar empty")
	}
}

// The INPUT_RECORD layout is the Windows one. A shorter struct shifts
// every field: the console reads the virtual key code out of the key-down
// flag and the key-down flag out of the padding. The written key is then a
// key-up of an unknown key, and the program never sees the press.
func TestAcceptanceConsoleKeyRecordLayout(t *testing.T) {
	var record acceptanceInputRecord
	base := uintptr(unsafe.Pointer(&record))
	for _, tc := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"wVirtualKeyCode", uintptr(unsafe.Pointer(&record.VK)) - base, 4},
		{"wVirtualScanCode", uintptr(unsafe.Pointer(&record.Scan)) - base, 6},
		{"uChar", uintptr(unsafe.Pointer(&record.Rune)) - base, 8},
		{"dwControlKeyState", uintptr(unsafe.Pointer(&record.Control)) - base, 12},
		{"dwRepeatCount", uintptr(unsafe.Pointer(&record.Repeat)) - base, 16},
		{"bKeyDown", uintptr(unsafe.Pointer(&record.KeyDown)) - base, 20},
	} {
		if tc.got != tc.want {
			t.Fatalf("%s offset = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
	recs, ok := acceptanceConsoleKeyRecords("left")
	if !ok {
		t.Fatal("left is an accepted key")
	}
	raw := *(*[48]byte)(unsafe.Pointer(&recs[0]))
	if raw[0] != 0x01 || raw[1] != 0x00 || raw[2] != 0x00 || raw[3] != 0x00 {
		t.Fatalf("event type = % x", raw[0:4])
	}
	if raw[4] != 0x25 || raw[5] != 0x00 {
		t.Fatalf("wVirtualKeyCode = % x, want 25 00 (VK_LEFT)", raw[4:6])
	}
	if raw[6] != 0x4B || raw[7] != 0x00 {
		t.Fatalf("wVirtualScanCode = % x, want 4B 00", raw[6:8])
	}
	if raw[8] != 0x00 || raw[9] != 0x00 {
		t.Fatalf("uChar = % x, want 00 00", raw[8:10])
	}
	if raw[12] != 0x00 || raw[13] != 0x01 || raw[14] != 0x00 || raw[15] != 0x00 {
		t.Fatalf("dwControlKeyState = % x, want 00 01 00 00 (ENHANCED_KEY)", raw[12:16])
	}
	if raw[16] != 0x01 || raw[17] != 0x00 || raw[18] != 0x00 || raw[19] != 0x00 {
		t.Fatalf("dwRepeatCount = % x, want 01 00 00 00", raw[16:20])
	}
	if raw[20] != 0x01 || raw[21] != 0x00 || raw[22] != 0x00 || raw[23] != 0x00 {
		t.Fatalf("bKeyDown = % x, want 01 00 00 00", raw[20:24])
	}
	if raw[24] != 0x01 || raw[28] != 0x25 || raw[44] != 0x00 {
		t.Fatalf("key-up record = % x", raw[24:48])
	}
}

// TestAcceptanceConsoleKeyReachesTheProgram writes one key into the
// console input buffer of a program that reads console input, and reads
// back what that program saw. A malformed INPUT_RECORD shifts every field:
// the program then sees a key-up of an unknown key, and the acceptance
// reports that the screen did not change.
func TestAcceptanceConsoleKeyReachesTheProgram(t *testing.T) {
	if os.Getenv("MACLAW_ACCEPT_CONSOLE_ECHO") == "1" {
		acceptanceConsoleEchoKeys()
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "echo.log")
	os.Setenv("MACLAW_ACCEPT_CONSOLE_ECHO", "1")
	os.Setenv("MACLAW_ACCEPT_CONSOLE_ECHO_LOG", logPath)
	t.Cleanup(func() {
		os.Unsetenv("MACLAW_ACCEPT_CONSOLE_ECHO")
		os.Unsetenv("MACLAW_ACCEPT_CONSOLE_ECHO_LOG")
	})
	cmdLine := acceptanceQuoteWindowsArg(exe) + " -test.run=^TestAcceptanceConsoleKeyReachesTheProgram$"
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(
		windows.StringToUTF16Ptr(exe),
		windows.StringToUTF16Ptr(cmdLine),
		nil,
		nil,
		false,
		windows.CREATE_NEW_CONSOLE|windows.CREATE_NEW_PROCESS_GROUP,
		nil,
		nil,
		&si,
		&pi,
	); err != nil {
		t.Fatalf("fixture console: %v", err)
	}
	_ = windows.CloseHandle(pi.Thread)
	pid := int(pi.ProcessId)
	proc := pi.Process
	t.Cleanup(func() {
		cmd := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid))
		_ = cmd.Run()
		_ = windows.CloseHandle(proc)
	})

	sess := &realConsoleSession{}
	t.Cleanup(sess.closeHelper)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var probe consoleHelperResult
	for attempt := 1; attempt <= 10; attempt++ {
		probe, err = sess.Probe(ctx, pid)
		if err == nil && probe.OK {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err != nil || !probe.OK {
		t.Fatalf("probe = %+v err=%v", probe, err)
	}

	// The program reads the console in raw mode. The key is written only
	// after that is on screen, or a cooked console would eat the arrow.
	deadline := time.Now().Add(30 * time.Second)
	ready := false
	for time.Now().Before(deadline) && !ready {
		ready = strings.Contains(acceptanceConsoleEchoText(logPath), "printed READY")
		if !ready {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if !ready {
		t.Fatalf("the program never reached raw mode:\n%s", acceptanceConsoleEchoText(logPath))
	}
	if err := sess.Write(ctx, pid, "left"); err != nil {
		t.Fatalf("write: %v", err)
	}
	seen := false
	for time.Now().Before(deadline) && !seen {
		seen = strings.Contains(acceptanceConsoleEchoText(logPath), "KEYDOWN vk=37")
		if !seen {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if !seen {
		t.Fatalf("the program never saw the key:\n%s", acceptanceConsoleEchoText(logPath))
	}
	// The console screen carries the same line, so the acceptance could
	// read it back the way it reads a console program.
	grid, err := sess.Read(ctx, pid)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(grid.text, "vk=37") {
		t.Fatalf("the console screen does not carry the key: %q", grid.text)
	}
}

// acceptanceConsoleEchoText reads the log the console reader wrote.
func acceptanceConsoleEchoText(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

// acceptanceConsoleEchoKeys reads the console in raw mode and reports the
// virtual key code of the first key-down. The parent reads the log file
// and the console screen.
func acceptanceConsoleEchoKeys() {
	logf := acceptanceConsoleEchoLog
	logf("child started pid=%d", os.Getpid())
	in, err := windows.GetStdHandle(windows.STD_INPUT_HANDLE)
	logf("stdin handle=%v err=%v", in, err)
	if err != nil {
		return
	}
	var mode uint32
	if err := windows.GetConsoleMode(in, &mode); err != nil {
		logf("GetConsoleMode failed: %v", err)
		return
	}
	logf("mode=%#x", mode)
	raw := mode &^ uint32(windows.ENABLE_LINE_INPUT|windows.ENABLE_ECHO_INPUT|windows.ENABLE_PROCESSED_INPUT|windows.ENABLE_MOUSE_INPUT)
	if err := windows.SetConsoleMode(in, raw); err != nil {
		logf("SetConsoleMode failed: %v", err)
		return
	}
	logf("raw mode is on")
	fmt.Printf("READY\r\n")
	logf("printed READY")
	recs := make([]byte, 24*16)
	reported := false
	for {
		var read uint32
		r, _, callErr := acceptanceReadConsoleInputW.Call(
			uintptr(in),
			uintptr(unsafe.Pointer(&recs[0])),
			uintptr(len(recs)/24),
			uintptr(unsafe.Pointer(&read)),
		)
		logf("ReadConsoleInputW r=%v err=%v read=%d", r, callErr, read)
		if read == 0 {
			return
		}
		for i := 0; i < int(read); i++ {
			rec := (*acceptanceInputRecord)(unsafe.Pointer(&recs[i*24]))
			logf("record %d event=%d vk=%d scan=%d down=%d control=%#x", i, rec.EventType, rec.VK, rec.Scan, rec.KeyDown, rec.Control)
			if rec.EventType != 0x0001 || rec.KeyDown == 0 {
				continue
			}
			if !reported {
				reported = true
				fmt.Printf("KEYDOWN vk=%d scan=%d control=%#x\r\n", rec.VK, rec.Scan, rec.Control)
				logf("KEYDOWN vk=%d", rec.VK)
			}
			// The program stays alive so the console screen can still be
			// read by the parent.
		}
	}
}

// acceptanceConsoleEchoLog appends one line to the file the parent named.
func acceptanceConsoleEchoLog(format string, args ...any) {
	path := strings.TrimSpace(os.Getenv("MACLAW_ACCEPT_CONSOLE_ECHO_LOG"))
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, format+"\n", args...)
}

var acceptanceReadConsoleInputW = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReadConsoleInputW")

func TestAcceptanceExtendedKeyFlag(t *testing.T) {
	flags, err := guiautomation.KeyComboFlagWords("left")
	if err != nil || len(flags) != 2 {
		t.Fatalf("left inputs: %v %v", err, flags)
	}
	if flags[0] != 0x0001 || flags[1] != (0x0001|0x0002) {
		t.Fatalf("arrow flags down=%#x up=%#x", flags[0], flags[1])
	}
	letter, err := guiautomation.KeyComboFlagWords("z")
	if err != nil || len(letter) != 2 || letter[0] != 0 || letter[1] != 0x0002 {
		t.Fatalf("letter flags %v %v", letter, err)
	}
	for _, name := range []string{"up", "right", "down", "insert", "delete", "home", "end", "pageup", "pagedown"} {
		got, err := guiautomation.KeyComboFlagWords(name)
		if err != nil || len(got) != 2 || got[0]&0x0001 == 0 || got[1]&0x0001 == 0 {
			down, up := uint32(0), uint32(0)
			if len(got) > 0 {
				down = got[0]
			}
			if len(got) > 1 {
				up = got[1]
			}
			t.Fatalf("%s flags err=%v down=%#x up=%#x", name, err, down, up)
		}
	}
}

func TestAcceptanceWaitsUntilTheWindowPumps(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := `C:\build\snake.exe`
	looks := 0
	acceptanceInspectOwned = func(pid int, controls bool) (uintptr, desktopObservation, error) {
		if pid != 42 || controls {
			t.Fatalf("inspect pid=%d controls=%v", pid, controls)
		}
		looks++
		if looks < 3 {
			return 0, desktopObservation{}, errAcceptanceNoWindow
		}
		return 7, desktopObservation{Image: exe}, nil
	}
	pumps := 0
	acceptanceWindowPumpsHook = func(hwnd uintptr) bool {
		if hwnd != 7 {
			t.Fatalf("pump hwnd %d", hwnd)
		}
		pumps++
		return pumps >= 2
	}
	if err := acceptanceWaitOwnedWindow(context.Background(), 42, exe); err != nil {
		t.Fatal(err)
	}
	if looks != 4 || pumps != 2 {
		t.Fatalf("looks=%d pumps=%d", looks, pumps)
	}

	acceptanceInspectOwned = func(int, bool) (uintptr, desktopObservation, error) {
		return 7, desktopObservation{Image: exe}, nil
	}
	acceptanceWindowPumpsHook = func(uintptr) bool { return false }
	if err := acceptanceWaitOwnedWindow(context.Background(), 42, exe); !errors.Is(err, errAcceptanceHung) {
		t.Fatalf("hung: %v", err)
	}

	acceptanceInspectOwned = func(int, bool) (uintptr, desktopObservation, error) {
		return 9, desktopObservation{Image: `C:\other\helper.exe`}, nil
	}
	acceptanceWindowPumpsHook = func(uintptr) bool {
		t.Fatal("a different executable is not probed")
		return true
	}
	err := acceptanceWaitOwnedWindow(context.Background(), 42, exe)
	if err == nil || errors.Is(err, errAcceptanceHung) || !strings.Contains(err.Error(), "没有等到该进程的可见窗口") {
		t.Fatalf("missing: %v", err)
	}
}

func TestAcceptanceOwnedWindowRank(t *testing.T) {
	if acceptanceOwnedWindowEligible(true, false, false, 0) || acceptanceOwnedWindowEligible(false, false, false, 10) {
		t.Fatal("a hidden or empty window is not a key target")
	}
	if acceptanceOwnedWindowEligible(true, true, false, 10) || acceptanceOwnedWindowEligible(true, false, true, 10) {
		t.Fatal("a cloaked or hung window is not a key target")
	}
	tiny := acceptanceOwnedRank{frame: true, area: 100}
	large := acceptanceOwnedRank{frame: false, area: 10000}
	if !acceptancePreferOwnedWindow(false, acceptanceOwnedRank{}, large) {
		t.Fatal("a tool window is kept when the process has no frame")
	}
	if acceptancePreferOwnedWindow(true, large, tiny) {
		t.Fatal("a tiny helper frame does not hide a much larger window")
	}
	if !acceptancePreferOwnedWindow(true, tiny, large) {
		t.Fatal("a much larger window replaces a tiny helper frame")
	}
	// 32×32 is the smallest frame that can beat a shadow, and only while
	// the shadow is at most four times that area.
	floor := acceptanceOwnedRank{frame: true, area: 32 * 32}
	quarter := acceptanceOwnedRank{frame: false, area: 32 * 32 * 4}
	over := acceptanceOwnedRank{frame: false, area: 32*32*4 + 1}
	if !acceptancePreferOwnedWindow(true, quarter, floor) || acceptancePreferOwnedWindow(true, floor, quarter) {
		t.Fatal("a 32×32 frame replaces a window four times its area, and that window does not replace the frame")
	}
	if acceptancePreferOwnedWindow(true, over, floor) || !acceptancePreferOwnedWindow(true, floor, over) {
		t.Fatal("a 32×32 frame does not replace a window larger than four times its area")
	}
	// 400×436 is the snake window from the report. 408×444 is a slightly larger shadow.
	frame := acceptanceOwnedRank{frame: true, area: 400 * 436}
	shadow := acceptanceOwnedRank{frame: false, area: 408 * 444}
	if !acceptancePreferOwnedWindow(true, shadow, frame) {
		t.Fatal("a real frame replaces a slightly larger shadow")
	}
	if acceptancePreferOwnedWindow(true, frame, shadow) {
		t.Fatal("a shadow must not replace that frame")
	}
	bigger := acceptanceOwnedRank{frame: true, area: frame.area + 1}
	if !acceptancePreferOwnedWindow(true, frame, bigger) {
		t.Fatal("a larger frame replaces a smaller one")
	}
	if acceptancePreferOwnedWindow(true, bigger, frame) || acceptancePreferOwnedWindow(true, frame, frame) {
		t.Fatal("an equal or smaller frame keeps the earlier window")
	}
}

func TestAcceptanceClaimedWindow(t *testing.T) {
	lockAcceptanceHooks(t)
	obs := desktopObservation{windowID: 7}
	if !acceptanceClaimedWindow(obs, 7) {
		t.Fatal("foreground must be the window just activated")
	}
	if acceptanceClaimedWindow(obs, 8) || acceptanceClaimedWindow(desktopObservation{}, 7) {
		t.Fatal("another window of the same process is not the activated window")
	}
	acceptanceReadForeground = func() (desktopObservation, bool) {
		return desktopObservation{}, true
	}
	if !acceptanceClaimedWindow(desktopObservation{}, 7) {
		t.Fatal("a test foreground hook does not record a window id")
	}
}

func TestAcceptanceClaimedProcess(t *testing.T) {
	lockAcceptanceHooks(t)
	if acceptanceClaimedProcess(desktopObservation{processID: 42}, 42) != true {
		t.Fatal("foreground process must be the process this session started")
	}
	if acceptanceClaimedProcess(desktopObservation{processID: 7}, 42) || acceptanceClaimedProcess(desktopObservation{}, 42) {
		t.Fatal("another process with the same executable path is not the started process")
	}
	acceptanceReadForeground = func() (desktopObservation, bool) {
		return desktopObservation{}, true
	}
	if !acceptanceClaimedProcess(desktopObservation{}, 42) {
		t.Fatal("a test foreground hook does not record a process id")
	}
}

func TestAcceptanceDesktopDrivesTheOwnedWindowWhenForegroundIsEmpty(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := `C:\build\snake.exe`
	sess := &realDesktopSession{exe: exe}
	acceptanceReadForeground = func() (desktopObservation, bool) {
		t.Fatal("an empty foreground slot was read as the process window")
		return desktopObservation{}, false
	}
	acceptanceObserveOwned = func(pid int) (desktopObservation, bool) {
		if pid != 42 {
			t.Fatalf("observe pid %d", pid)
		}
		return desktopObservation{
			Image: exe, Title: "Snake", Class: "SnakeWindow",
			HasBounds: true, Right: 400, Bottom: 436,
		}, true
	}
	obs, err := sess.Observe(context.Background(), 42)
	if err != nil || obs.Image != exe || obs.Title != "Snake" {
		t.Fatalf("owned window %+v err=%v", obs, err)
	}

	acceptanceObserveOwned = func(int) (desktopObservation, bool) {
		return desktopObservation{}, false
	}
	if _, err := sess.Observe(context.Background(), 42); err == nil || !strings.Contains(err.Error(), "没有可见窗口") {
		t.Fatalf("missing owned window: %v", err)
	}

	acceptanceReadForeground = func() (desktopObservation, bool) {
		t.Fatal("foreground was read before the owned window was activated")
		return desktopObservation{}, false
	}
	clicks := 0
	acceptanceDesktopClickHook = func(int, int) error {
		clicks++
		return nil
	}
	acceptanceActivateOwned = func(int) error {
		return &acceptanceDesktopDriveFault{detail: "focus_failed", reason: acceptanceReasonNotForeground}
	}
	focusErr := sess.Key(context.Background(), 42, "left")
	detail, reason, ok := acceptanceDesktopFaultDetail(focusErr)
	if clicks != 0 || !ok || detail != "focus_failed" || reason != acceptanceReasonNotForeground {
		t.Fatalf("focus clicks=%d detail=%s reason=%q err=%v", clicks, detail, reason, focusErr)
	}
	clickErr := sess.Click(context.Background(), 42, 10, 12)
	clickDetail, clickReason, clickOK := acceptanceDesktopFaultDetail(clickErr)
	if clicks != 0 || !clickOK || clickDetail != "focus_failed" || clickReason != acceptanceReasonNotForeground {
		t.Fatalf("focus click clicks=%d detail=%s reason=%q err=%v", clicks, clickDetail, clickReason, clickErr)
	}

	acceptanceActivateOwned = func(pid int) error {
		if pid != 42 {
			t.Fatalf("activate pid %d", pid)
		}
		acceptanceReadForeground = func() (desktopObservation, bool) {
			return desktopObservation{Image: exe, Title: "Snake", HasBounds: true, Right: 400, Bottom: 436}, true
		}
		return nil
	}
	keyErr := sess.Key(context.Background(), 42, "left")
	if keyErr == nil || !strings.Contains(keyErr.Error(), "refusing to send input under test") {
		t.Fatalf("authorized key: %v", keyErr)
	}
	if err := sess.Click(context.Background(), 42, 10, 12); err != nil || clicks != 1 {
		t.Fatalf("authorized click clicks=%d err=%v", clicks, err)
	}
}

func TestAcceptanceDesktopClickUsesOneObservation(t *testing.T) {
	lockAcceptanceHooks(t)
	exe := `C:\build\tetris.exe`
	sess := &realDesktopSession{exe: exe}
	clicks := 0
	var gotX, gotY int
	acceptanceDesktopClickHook = func(x, y int) error {
		clicks++
		gotX, gotY = x, y
		return nil
	}
	read := func(obs desktopObservation) {
		t.Helper()
		reads := 0
		acceptanceReadForeground = func() (desktopObservation, bool) {
			reads++
			return obs, true
		}
		err := sess.Click(context.Background(), 1, 10, 12)
		if reads != 1 {
			t.Fatalf("foreground reads=%d obs=%+v err=%v", reads, obs, err)
		}
		if clicks != 0 || err == nil {
			t.Fatalf("sent a click clicks=%d err=%v obs=%+v", clicks, err, obs)
		}
	}
	read(desktopObservation{Image: `C:\other\notepad.exe`, Title: "Notepad", HasBounds: true, Left: 0, Top: 0, Right: 400, Bottom: 300})
	read(desktopObservation{Title: "Game", HasBounds: true, Left: 0, Top: 0, Right: 400, Bottom: 300})
	read(desktopObservation{Image: exe, HasBounds: false, Title: "Tetris"})
	outsideErr := error(nil)
	reads := 0
	acceptanceReadForeground = func() (desktopObservation, bool) {
		reads++
		return desktopObservation{Image: exe, HasBounds: true, Left: 0, Top: 0, Right: 8, Bottom: 8}, true
	}
	outsideErr = sess.Click(context.Background(), 1, 10, 12)
	if reads != 1 || clicks != 0 || outsideErr == nil || !strings.Contains(outsideErr.Error(), "窗口之外") {
		t.Fatalf("outside reads=%d clicks=%d err=%v", reads, clicks, outsideErr)
	}
	reads = 0
	acceptanceReadForeground = func() (desktopObservation, bool) {
		reads++
		return desktopObservation{Image: exe, Title: "Shop", Labels: []string{"立即支付"}, HasBounds: true, Left: 0, Top: 0, Right: 100, Bottom: 80}, true
	}
	payErr := sess.Click(context.Background(), 1, 10, 12)
	if reads != 1 || clicks != 0 || payErr == nil {
		t.Fatalf("pay reads=%d clicks=%d err=%v", reads, clicks, payErr)
	}
	reads = 0
	acceptanceReadForeground = func() (desktopObservation, bool) {
		reads++
		return desktopObservation{Image: exe, Title: "Tetris", HasBounds: true, Left: 0, Top: 0, Right: 100, Bottom: 80}, true
	}
	if err := sess.Click(context.Background(), 1, 10, 12); err != nil || clicks != 1 || reads != 1 || gotX != 10 || gotY != 12 {
		t.Fatalf("inside err=%v clicks=%d reads=%d point=%d,%d", err, clicks, reads, gotX, gotY)
	}
	payDetail, payReason, payOK := acceptanceDesktopFaultDetail(payErr)
	if !payOK || payDetail != "handoff_refused" || !strings.Contains(payReason, "秘密") || strings.Contains(payReason, "点击失败") {
		t.Fatalf("pay fault detail=%s reason=%q", payDetail, payReason)
	}
	reads = 0
	acceptanceReadForeground = func() (desktopObservation, bool) {
		reads++
		return desktopObservation{Image: exe, Class: "wailsWindow", Title: "Tetris", HasBounds: true, Left: 0, Top: 0, Right: 100, Bottom: 80}, true
	}
	maclawErr := sess.Click(context.Background(), 1, 10, 12)
	maclawDetail, maclawReason, maclawOK := acceptanceDesktopFaultDetail(maclawErr)
	if reads != 1 || clicks != 1 || !maclawOK || maclawDetail != "handoff_refused" || maclawReason != acceptanceReasonMaClaw {
		t.Fatalf("maclaw reads=%d clicks=%d detail=%s reason=%q err=%v", reads, clicks, maclawDetail, maclawReason, maclawErr)
	}
	acceptanceReadForeground = func() (desktopObservation, bool) {
		return desktopObservation{Image: exe, Title: "Tetris", HasBounds: true, Left: 0, Top: 0, Right: 100, Bottom: 80}, true
	}
	keyErr := sess.Key(context.Background(), 1, "left")
	if keyErr == nil || !strings.Contains(keyErr.Error(), "refusing to send input under test") {
		t.Fatalf("key under test: %v", keyErr)
	}
	acceptanceReadForeground = func() (desktopObservation, bool) {
		return desktopObservation{Image: exe, Title: "请输入密码", HasBounds: true, Left: 0, Top: 0, Right: 100, Bottom: 80}, true
	}
	secretKey := sess.Key(context.Background(), 1, "left")
	secretDetail, secretReason, secretOK := acceptanceDesktopFaultDetail(secretKey)
	if !secretOK || secretDetail != "handoff_refused" || !strings.Contains(secretReason, "秘密") || strings.Contains(secretKey.Error(), "按键失败") {
		t.Fatalf("secret key detail=%s reason=%q err=%v", secretDetail, secretReason, secretKey)
	}
}

func acceptanceDesktopFaultDetail(err error) (string, string, bool) {
	detail, reason := acceptanceDesktopDriveError(err, "click_failed")
	if detail == "click_failed" {
		return detail, reason, false
	}
	return detail, reason, true
}

func TestAcceptancePasswordEditClass(t *testing.T) {
	if !acceptancePasswordEditClass("Edit", acceptanceESPassword) {
		t.Fatal("edit password style was not a password control")
	}
	if !acceptancePasswordEditClass("RICHEDIT50W", acceptanceESPassword|0x0004) {
		t.Fatal("rich edit password style was not a password control")
	}
	if acceptancePasswordEditClass("Edit", 0) || acceptancePasswordEditClass("Button", acceptanceESPassword) {
		t.Fatal("a plain edit or a button was treated as a password control")
	}
}
