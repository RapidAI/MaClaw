//go:build windows

package guiapp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func platformAcceptanceSession() (consoleAcceptanceSession, string) {
	return &realConsoleSession{}, ""
}

// realConsoleSession drives one console program through one helper process.
// MaClaw already owns a hidden console, and a process can attach to only one,
// so the helper is a separate process. Its stdin and stdout are the command
// pipe. The game's screen and keyboard are CONOUT$ and CONIN$, opened for
// the life of that attachment. Polling must not start a new process per probe:
// each process would attach again, and GetStdHandle would still be the pipe.
//
// The stdout reader is the only caller of Cmd.Wait, and it calls Wait only
// after Scan sees EOF. Wait closes the read end; calling it earlier drops a
// reply that was written as the helper exited.
type realConsoleSession struct {
	mu           sync.Mutex
	target       int
	stdin        io.WriteCloser
	queue        *acceptanceLineQueue
	proc         *os.Process
	done         chan struct{}
	stderr       *bytes.Buffer
	ready        bool
	helperStarts int
}

func (s *realConsoleSession) Start(ctx context.Context, exe, dir string) (int, func(time.Duration) bool, func(), error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, nil, err
	}
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return 0, nil, nil, errors.New("empty executable")
	}
	cmdLine := acceptanceQuoteWindowsArg(exe)
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	// An empty directory must be NULL. A pointer to "" is not the default
	// directory; CreateProcess rejects it.
	var cwd *uint16
	if strings.TrimSpace(dir) != "" {
		cwd = windows.StringToUTF16Ptr(dir)
	}
	// The game needs its own console. Do not set CREATE_NO_WINDOW or
	// DETACHED_PROCESS, and do not inherit std handles: that would hide the
	// buffer ReadConsoleOutput has to see.
	err := windows.CreateProcess(
		windows.StringToUTF16Ptr(exe),
		windows.StringToUTF16Ptr(cmdLine),
		nil,
		nil,
		false,
		windows.CREATE_NEW_CONSOLE|windows.CREATE_NEW_PROCESS_GROUP,
		nil,
		cwd,
		&si,
		&pi,
	)
	if err != nil {
		return 0, nil, nil, err
	}
	_ = windows.CloseHandle(pi.Thread)
	proc := pi.Process
	pid := int(pi.ProcessId)
	if pid == 0 || pid == os.Getpid() {
		_ = windows.CloseHandle(proc)
		return 0, nil, nil, errors.New("refusing process id")
	}
	var once sync.Once
	kill := func() {
		once.Do(func() {
			// Detach the observer before the console itself is destroyed.
			s.closeHelper()
			cmd := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(pid))
			_ = cmd.Run()
			_ = windows.CloseHandle(proc)
		})
	}
	exitedWithin := func(d time.Duration) bool {
		ms := uint32(d / time.Millisecond)
		if ms == 0 {
			ms = 1
		}
		ev, waitErr := windows.WaitForSingleObject(proc, ms)
		return waitErr == nil && ev == windows.WAIT_OBJECT_0
	}
	return pid, exitedWithin, kill, nil
}

func (s *realConsoleSession) Probe(ctx context.Context, pid int) (consoleHelperResult, error) {
	return s.roundTrip(ctx, pid, "probe", "")
}

func (s *realConsoleSession) Read(ctx context.Context, pid int) (consoleGrid, error) {
	res, err := s.roundTrip(ctx, pid, "read", "")
	if err != nil {
		return consoleGrid{}, err
	}
	return gridFromText(res.Text), nil
}

func (s *realConsoleSession) Write(ctx context.Context, pid int, key string) error {
	_, err := s.roundTrip(ctx, pid, "write", key)
	return err
}

func (s *realConsoleSession) roundTrip(ctx context.Context, pid int, op, key string) (consoleHelperResult, error) {
	if err := ctx.Err(); err != nil {
		return consoleHelperResult{}, err
	}
	if pid <= 0 || pid == os.Getpid() {
		return consoleHelperResult{Reason: "console_pid_mismatch"}, errors.New("console_pid_mismatch")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureLocked(ctx, pid); err != nil {
		return s.failHelperLocked(err)
	}
	line := op + "\n"
	if op == "write" {
		line = "write " + key + "\n"
	}
	if _, err := io.WriteString(s.stdin, line); err != nil {
		return s.failHelperLocked(err)
	}
	timeout := acceptanceHelperTimeout
	if !s.ready && acceptanceHelperStartTimeout > timeout {
		timeout = acceptanceHelperStartTimeout
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, timeout)
	defer cancelWait()
	queue := s.queue
	skipped := 0
	for {
		if ctx.Err() != nil {
			return s.failHelperLocked(ctx.Err())
		}
		text, err := queue.next(waitCtx)
		if err != nil {
			// A reply that landed as the deadline fired is still this command's
			// result. Cancellation is not: the turn is over.
			if ctx.Err() == nil {
				if late, ok := queue.tryNext(); ok {
					text = late
					err = nil
				}
			}
			if err != nil {
				if ctx.Err() != nil {
					return s.failHelperLocked(ctx.Err())
				}
				timedOut := errors.Is(err, context.DeadlineExceeded)
				if timedOut {
					err = errors.New("console helper timed out")
				}
				res, ferr := s.failHelperLocked(err)
				if timedOut {
					res.Reason = "console_helper_timeout"
				}
				return res, ferr
			}
		}
		text = strings.TrimSpace(text)
		if text == "" || text[0] != '{' {
			skipped++
			if skipped > 32 {
				return s.failHelperLocked(errors.New("console helper flooded stdout"))
			}
			continue
		}
		res, err := unmarshalAcceptanceHelperStdout([]byte(text))
		if err != nil {
			return s.failHelperLocked(err)
		}
		s.ready = true
		if !res.OK {
			if res.Reason == "" {
				res.Reason = "attach_console_failed"
			}
			if res.Win32 != 0 {
				return res, fmt.Errorf("%s: win32 %d", res.Reason, res.Win32)
			}
			return res, errors.New(res.Reason)
		}
		return res, nil
	}
}

func (s *realConsoleSession) ensureLocked(ctx context.Context, pid int) error {
	if s.target == pid && s.done != nil && s.queue != nil && !acceptanceHelperExited(s.proc) {
		select {
		case <-s.done:
		default:
			return nil
		}
	}
	s.closeHelperLocked()
	if err := ctx.Err(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// DETACHED_PROCESS: the helper must not inherit MaClaw's hidden console.
	// CommandContext uses the turn context, not a per-call timeout, so the
	// attachment survives from the first probe through the last read.
	cmd := exec.CommandContext(ctx, exe, "console-buffer", "--pid", strconv.Itoa(pid), "--host", strconv.Itoa(os.Getpid()), "session")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = stdout.Close()
		return err
	}
	// After the process exits, don't let a stuck stderr copy hold the reader.
	cmd.WaitDelay = time.Second
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	queue := newAcceptanceLineQueue()
	go readAcceptanceHelperStdout(cmd, stdout, queue, done)
	s.stdin = stdin
	s.queue = queue
	s.proc = cmd.Process
	s.done = done
	s.stderr = stderr
	s.target = pid
	s.ready = false
	s.helperStarts++
	log.Printf("[coding-acceptance] console session helper=%d target=%d", cmd.Process.Pid, pid)
	return nil
}

// readAcceptanceHelperStdout owns the pipe until EOF, then Wait. Wait closes
// the read end, so it must not run on the side while a reply is still queued
// in the kernel pipe.
func readAcceptanceHelperStdout(cmd *exec.Cmd, stdout io.Reader, queue *acceptanceLineQueue, done chan struct{}) {
	defer close(done)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		queue.push(sc.Text())
	}
	queue.closeWith(sc.Err())
	_ = cmd.Wait()
}

func acceptanceHelperExited(proc *os.Process) bool {
	if proc == nil || proc.Pid <= 0 {
		return true
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(proc.Pid))
	if err != nil {
		// A failed open is not proof the helper exited. The done channel is.
		return false
	}
	defer windows.CloseHandle(h)
	ev, waitErr := windows.WaitForSingleObject(h, 0)
	return waitErr == nil && ev == windows.WAIT_OBJECT_0
}

func (s *realConsoleSession) closeHelper() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeHelperLocked()
}

func (s *realConsoleSession) closeHelperLocked() bool {
	stdin := s.stdin
	proc := s.proc
	done := s.done
	s.stdin = nil
	s.proc = nil
	s.queue = nil
	s.done = nil
	s.stderr = nil
	s.ready = false
	s.target = 0
	if stdin != nil {
		_, _ = io.WriteString(stdin, "quit\n")
		_ = stdin.Close()
	}
	if done == nil {
		if proc != nil {
			_ = proc.Kill()
		}
		return true
	}
	select {
	case <-done:
		return true
	case <-time.After(500 * time.Millisecond):
		if proc != nil {
			_ = proc.Kill()
		}
		select {
		case <-done:
			return true
		case <-time.After(2 * time.Second):
			return false
		}
	}
}

func (s *realConsoleSession) failHelperLocked(err error) (consoleHelperResult, error) {
	buf := s.stderr
	if s.closeHelperLocked() && buf != nil {
		if detail := strings.TrimSpace(buf.String()); detail != "" {
			err = fmt.Errorf("%w: %s", err, detail)
		}
	}
	res := consoleHelperResult{}
	// Cancellation and the caller's own deadline stay unlabeled. Every other
	// broken pipe, crash, or undecodable reply is a dead observer.
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		res.Reason = "console_helper_failed"
	}
	return res, err
}

// acceptanceLineQueue is the helper's stdout. The reader goroutine only
// pushes, so a full pipe cannot stall it behind the command lock.
type acceptanceLineQueue struct {
	mu     sync.Mutex
	lines  []string
	err    error
	closed bool
	notify chan struct{}
}

func newAcceptanceLineQueue() *acceptanceLineQueue {
	return &acceptanceLineQueue{notify: make(chan struct{}, 1)}
}

func (q *acceptanceLineQueue) push(line string) {
	q.mu.Lock()
	q.lines = append(q.lines, line)
	q.mu.Unlock()
	q.wake()
}

func (q *acceptanceLineQueue) closeWith(err error) {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		q.err = err
	}
	q.mu.Unlock()
	q.wake()
}

func (q *acceptanceLineQueue) wake() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *acceptanceLineQueue) tryNext() (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.popLocked()
}

func (q *acceptanceLineQueue) popLocked() (string, bool) {
	if len(q.lines) == 0 {
		return "", false
	}
	line := q.lines[0]
	q.lines[0] = ""
	q.lines = q.lines[1:]
	return line, true
}

func (q *acceptanceLineQueue) next(ctx context.Context) (string, error) {
	for {
		q.mu.Lock()
		if line, ok := q.popLocked(); ok {
			q.mu.Unlock()
			return line, nil
		}
		if q.closed {
			err := q.err
			q.mu.Unlock()
			if err == nil {
				err = errors.New("console helper closed")
			}
			return "", err
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-q.notify:
		}
	}
}

func unmarshalAcceptanceHelperStdout(stdout []byte) (consoleHelperResult, error) {
	var res consoleHelperResult
	payload := bytes.TrimSpace(stdout)
	if len(payload) == 0 {
		return res, errors.New("empty helper stdout")
	}
	if err := json.Unmarshal(payload, &res); err == nil {
		return res, nil
	}
	lines := bytes.Split(payload, []byte("\n"))
	var lastErr error
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var one consoleHelperResult
		if err := json.Unmarshal(line, &one); err != nil {
			lastErr = err
			continue
		}
		return one, nil
	}
	if lastErr != nil {
		return res, lastErr
	}
	return res, errors.New("helper stdout has no JSON object")
}

func runConsoleBufferCommand(args []string) int {
	pid, host, op, key, err := parseConsoleBufferArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err.Error())
		writeAcceptanceHelperJSON(consoleHelperResult{Reason: "bad_args"})
		return 2
	}
	if pid == os.Getpid() {
		fmt.Fprintf(os.Stderr, "refusing helper pid\n")
		writeAcceptanceHelperJSON(consoleHelperResult{Reason: "console_pid_mismatch"})
		return 2
	}
	// CTRL+C belongs to the game. The observer ignores it so a control event
	// on the attached console does not kill the helper.
	procSetConsoleCtrlHandler.Call(0, 1)
	if op == "session" {
		return runConsoleBufferSession(pid, host)
	}
	var hold acceptanceConsoleHold
	defer hold.release()
	res := hold.perform(pid, host, op, key)
	writeAcceptanceHelperJSON(res)
	if !res.OK {
		return 1
	}
	return 0
}

func runConsoleBufferSession(pid, host int) int {
	var hold acceptanceConsoleHold
	defer hold.release()
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		op, key, ok := parseAcceptanceSessionLine(sc.Text())
		if !ok {
			if strings.TrimSpace(sc.Text()) == "" {
				continue
			}
			writeAcceptanceHelperJSON(consoleHelperResult{Reason: "bad_args"})
			continue
		}
		if op == "quit" {
			return 0
		}
		writeAcceptanceHelperJSON(hold.perform(pid, host, op, key))
	}
	return 0
}

func parseAcceptanceSessionLine(line string) (op, key string, ok bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) == 0 {
		return "", "", false
	}
	op = strings.ToLower(fields[0])
	switch op {
	case "probe", "read", "quit":
		return op, "", len(fields) == 1
	case "write":
		if len(fields) != 2 {
			return "", "", false
		}
		return op, strings.ToLower(fields[1]), true
	default:
		return "", "", false
	}
}

// acceptanceConsoleHold is one AttachConsole plus the console devices.
// Releasing it detaches. The command pipe is not part of this hold.
type acceptanceConsoleHold struct {
	attached bool
	in       windows.Handle
	out      windows.Handle
}

func (h *acceptanceConsoleHold) release() {
	if h.in != 0 {
		_ = windows.CloseHandle(h.in)
		h.in = 0
	}
	if h.out != 0 {
		_ = windows.CloseHandle(h.out)
		h.out = 0
	}
	if h.attached {
		procFreeConsole.Call()
		h.attached = false
	}
}

func (h *acceptanceConsoleHold) ensure(pid, host int) consoleHelperResult {
	if h.attached {
		if ok, reason, code := acceptanceConsoleListAllows(pid, host); !ok {
			h.release()
			return consoleHelperResult{Reason: reason, Win32: code, ConsoleHWND: acceptanceConsoleHWND()}
		}
		return consoleHelperResult{OK: true, ConsoleHWND: acceptanceConsoleHWND()}
	}
	if err := acceptanceAttachConsole(pid); err != nil {
		fmt.Fprintf(os.Stderr, "AttachConsole(%d) failed: %v\n", pid, err)
		return consoleHelperResult{Reason: "attach_console_failed", Win32: acceptanceWin32(err), ConsoleHWND: acceptanceConsoleHWND()}
	}
	h.attached = true
	if ok, reason, code := acceptanceConsoleListAllows(pid, host); !ok {
		fmt.Fprintf(os.Stderr, "%s\n", reason)
		h.release()
		return consoleHelperResult{Reason: reason, Win32: code, ConsoleHWND: acceptanceConsoleHWND()}
	}
	in, out, err := openAcceptanceConsoleDevices()
	if err != nil {
		fmt.Fprintf(os.Stderr, "console device: %v\n", err)
		h.release()
		return consoleHelperResult{Reason: "console_device_unavailable", Win32: acceptanceWin32(err), ConsoleHWND: acceptanceConsoleHWND()}
	}
	h.in, h.out = in, out
	return consoleHelperResult{OK: true, ConsoleHWND: acceptanceConsoleHWND()}
}

func (h *acceptanceConsoleHold) perform(pid, host int, op, key string) consoleHelperResult {
	if res := h.ensure(pid, host); !res.OK {
		return res
	}
	switch op {
	case "probe":
		return consoleHelperResult{OK: true, ConsoleHWND: acceptanceConsoleHWND()}
	case "read":
		if ok, reason, code := acceptanceConsoleListAllows(pid, host); !ok {
			h.release()
			return consoleHelperResult{Reason: reason, Win32: code, ConsoleHWND: acceptanceConsoleHWND()}
		}
		text, cols, rows, readErr := readAcceptanceConsoleWindow(h.out)
		if readErr != nil {
			fmt.Fprintf(os.Stderr, "read: %v\n", readErr)
			return consoleHelperResult{Reason: "console_read_failed", Win32: acceptanceWin32(readErr), ConsoleHWND: acceptanceConsoleHWND()}
		}
		return consoleHelperResult{OK: true, ConsoleHWND: acceptanceConsoleHWND(), Cols: cols, Rows: rows, Text: text}
	case "write":
		if !acceptanceKeyAllowed(key) {
			return consoleHelperResult{Reason: "bad_args"}
		}
		if ok, reason, code := acceptanceConsoleListAllows(pid, host); !ok {
			h.release()
			return consoleHelperResult{Reason: reason, Win32: code, ConsoleHWND: acceptanceConsoleHWND()}
		}
		if writeErr := writeAcceptanceConsoleKey(h.in, key); writeErr != nil {
			fmt.Fprintf(os.Stderr, "write: %v\n", writeErr)
			return consoleHelperResult{Reason: "console_write_failed", Win32: acceptanceWin32(writeErr), ConsoleHWND: acceptanceConsoleHWND()}
		}
		return consoleHelperResult{OK: true, ConsoleHWND: acceptanceConsoleHWND()}
	default:
		return consoleHelperResult{Reason: "bad_args"}
	}
}

// acceptanceAttachConsole attaches this process to pid's console.
// ERROR_ACCESS_DENIED means the helper already has a console; drop it and
// retry once. A target whose console is not ready returns ERROR_INVALID_HANDLE
// and is left for the caller's poll.
func acceptanceAttachConsole(pid int) error {
	r, _, callErr := procAttachConsole.Call(uintptr(pid))
	if r != 0 {
		return nil
	}
	if acceptanceWin32(callErr) == int(windows.ERROR_ACCESS_DENIED) {
		procFreeConsole.Call()
		r, _, callErr = procAttachConsole.Call(uintptr(pid))
		if r != 0 {
			return nil
		}
	}
	if callErr == nil {
		return errors.New("AttachConsole failed")
	}
	return callErr
}

// openAcceptanceConsoleDevices opens the attached console. The helper's
// standard handles stay the JSON pipe and NUL; GetStdHandle does not follow
// AttachConsole.
func openAcceptanceConsoleDevices() (in, out windows.Handle, err error) {
	const access = windows.GENERIC_READ | windows.GENERIC_WRITE
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	out, err = windows.CreateFile(windows.StringToUTF16Ptr("CONOUT$"), access, share, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, 0, err
	}
	in, err = windows.CreateFile(windows.StringToUTF16Ptr("CONIN$"), access, share, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		_ = windows.CloseHandle(out)
		return 0, 0, err
	}
	return in, out, nil
}

func writeAcceptanceHelperJSON(res consoleHelperResult) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(res)
}

func acceptanceConsoleListAllows(client, host int) (bool, string, int) {
	pids, err := acceptanceConsoleProcessList()
	if err != nil {
		return false, "attach_console_failed", acceptanceWin32(err)
	}
	hasClient := false
	for _, pid := range pids {
		if int(pid) == host {
			return false, "attached_host_console", 0
		}
		if int(pid) == client {
			hasClient = true
		}
	}
	if !hasClient {
		return false, "console_pid_mismatch", 0
	}
	return true, "", 0
}

func acceptanceConsoleHWND() uint64 {
	hwnd, _, _ := procGetConsoleWindow.Call()
	return uint64(hwnd)
}

func acceptanceWin32(err error) int {
	if err == nil {
		return 0
	}
	if errno, ok := err.(syscall.Errno); ok && errno != 0 {
		return int(errno)
	}
	return 0
}

var (
	kernel32Console                = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole              = kernel32Console.NewProc("AttachConsole")
	procFreeConsole                = kernel32Console.NewProc("FreeConsole")
	procGetConsoleProcessList      = kernel32Console.NewProc("GetConsoleProcessList")
	procGetConsoleScreenBufferInfo = kernel32Console.NewProc("GetConsoleScreenBufferInfo")
	procReadConsoleOutputW         = kernel32Console.NewProc("ReadConsoleOutputW")
	procWriteConsoleInputW         = kernel32Console.NewProc("WriteConsoleInputW")
	procGetConsoleWindow           = kernel32Console.NewProc("GetConsoleWindow")
	procSetConsoleCtrlHandler      = kernel32Console.NewProc("SetConsoleCtrlHandler")
)

type acceptanceCoord struct {
	X int16
	Y int16
}

type acceptanceSmallRect struct {
	Left   int16
	Top    int16
	Right  int16
	Bottom int16
}

type acceptanceConsoleScreenBufferInfo struct {
	Size       acceptanceCoord
	Cursor     acceptanceCoord
	Attributes uint16
	Window     acceptanceSmallRect
	Maximum    acceptanceCoord
}

type acceptanceCharInfo struct {
	Char uint16
	Attr uint16
}

// acceptanceInputRecord is one Windows INPUT_RECORD holding a KEY_EVENT.
// The layout is the Windows one, byte for byte:
//
//	WORD  EventType          // 0
//	WORD  Reserved           // 2
//	WORD  wVirtualKeyCode    // 4
//	WORD  wVirtualScanCode   // 6
//	WCHAR uChar              // 8
//	WORD  padding            // 10
//	DWORD dwControlKeyState  // 12
//	DWORD dwRepeatCount      // 16
//	BOOL  bKeyDown           // 20
//
// sizeof(INPUT_RECORD) is 24. A shorter struct shifts every field: the
// console would read the virtual key code out of the key-down flag and the
// key-down flag out of the padding, and the second record of the pair would
// be stack garbage. Arrow keys set ENHANCED_KEY (0x0100) on
// dwControlKeyState. That is not SendInput's extended-key flag.
type acceptanceInputRecord struct {
	EventType uint16
	_         uint16
	VK        uint16 // wVirtualKeyCode
	Scan      uint16 // wVirtualScanCode
	Rune      uint16 // uChar
	_         uint16 // padding before dwControlKeyState
	Control   uint32 // dwControlKeyState
	Repeat    uint32 // dwRepeatCount
	KeyDown   int32  // bKeyDown
}

func acceptanceConsoleProcessList() ([]uint32, error) {
	buf := make([]uint32, 16)
	for {
		n, _, callErr := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 {
			if callErr != nil && acceptanceWin32(callErr) != 0 {
				return nil, callErr
			}
			return nil, errors.New("GetConsoleProcessList failed")
		}
		if int(n) <= len(buf) {
			out := append([]uint32(nil), buf[:n]...)
			return out, nil
		}
		buf = make([]uint32, n)
	}
}

func readAcceptanceConsoleWindow(handle windows.Handle) (string, int, int, error) {
	if handle == 0 || handle == windows.InvalidHandle {
		return "", 0, 0, errors.New("console output handle is invalid")
	}
	var info acceptanceConsoleScreenBufferInfo
	r, _, callErr := procGetConsoleScreenBufferInfo.Call(uintptr(handle), uintptr(unsafe.Pointer(&info)))
	if r == 0 {
		return "", 0, 0, callErr
	}
	width := int(info.Window.Right - info.Window.Left + 1)
	height := int(info.Window.Bottom - info.Window.Top + 1)
	if width < 1 || height < 1 {
		return "", 0, 0, errors.New("empty console window")
	}
	if width > acceptanceGridCols {
		width = acceptanceGridCols
	}
	if height > acceptanceGridRows {
		height = acceptanceGridRows
	}
	buf := make([]acceptanceCharInfo, width*height)
	region := acceptanceSmallRect{
		Left:   info.Window.Left,
		Top:    info.Window.Top,
		Right:  info.Window.Left + int16(width) - 1,
		Bottom: info.Window.Top + int16(height) - 1,
	}
	r, _, callErr = procReadConsoleOutputW.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&buf[0])),
		acceptancePackCoord(int16(width), int16(height)),
		acceptancePackCoord(0, 0),
		uintptr(unsafe.Pointer(&region)),
	)
	if r == 0 {
		return "", 0, 0, callErr
	}
	lines := make([]string, height)
	for row := 0; row < height; row++ {
		chars := make([]uint16, width)
		for col := 0; col < width; col++ {
			chars[col] = buf[row*width+col].Char
		}
		lines[row] = strings.TrimRight(string(utf16.Decode(chars)), " \x00")
	}
	return strings.Join(lines, "\n"), width, height, nil
}

func writeAcceptanceConsoleKey(handle windows.Handle, key string) error {
	recs, ok := acceptanceConsoleKeyRecords(key)
	if !ok {
		return errors.New("key rejected")
	}
	if handle == 0 || handle == windows.InvalidHandle {
		return errors.New("console input handle is invalid")
	}
	var written uint32
	r, _, callErr := procWriteConsoleInputW.Call(
		uintptr(handle),
		uintptr(unsafe.Pointer(&recs[0])),
		2,
		uintptr(unsafe.Pointer(&written)),
	)
	if r == 0 {
		return callErr
	}
	if written != 2 {
		return fmt.Errorf("wrote %d console input records", written)
	}
	return nil
}

// acceptanceConsoleKeyRecords is the key-down and key-up pair of one key.
// dwRepeatCount is 1, not a leftover flag word: the console repeats a
// record by that count.
func acceptanceConsoleKeyRecords(key string) ([2]acceptanceInputRecord, bool) {
	vk, scan, char, enhanced, ok := acceptanceConsoleKey(key)
	if !ok {
		return [2]acceptanceInputRecord{}, false
	}
	var control uint32
	if enhanced {
		control = 0x0100
	}
	return [2]acceptanceInputRecord{
		{EventType: 0x0001, VK: vk, Scan: scan, Rune: char, Control: control, Repeat: 1, KeyDown: 1},
		{EventType: 0x0001, VK: vk, Scan: scan, Rune: char, Control: control, Repeat: 1, KeyDown: 0},
	}, true
}

func acceptanceConsoleKey(key string) (vk, scan, char uint16, enhanced, ok bool) {
	switch strings.ToLower(key) {
	case "left":
		return 0x25, 0x4B, 0, true, true
	case "up":
		return 0x26, 0x48, 0, true, true
	case "right":
		return 0x27, 0x4D, 0, true, true
	case "down":
		return 0x28, 0x50, 0, true, true
	case "space":
		return 0x20, 0x39, ' ', false, true
	case "enter":
		return 0x0D, 0x1C, '\r', false, true
	case "z":
		return 0x5A, 0x2C, 'z', false, true
	case "x":
		return 0x58, 0x2D, 'x', false, true
	case "c":
		return 0x43, 0x2E, 'c', false, true
	default:
		return 0, 0, 0, false, false
	}
}

func acceptancePackCoord(x, y int16) uintptr {
	return uintptr(uint32(uint16(x)) | uint32(uint16(y))<<16)
}

func acceptanceQuoteWindowsArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			slashes++
		case '"':
			for n := 0; n < slashes*2+1; n++ {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
			slashes = 0
		default:
			for n := 0; n < slashes; n++ {
				b.WriteByte('\\')
			}
			slashes = 0
			b.WriteByte(s[i])
		}
	}
	for n := 0; n < slashes*2; n++ {
		b.WriteByte('\\')
	}
	b.WriteByte('"')
	return b.String()
}
