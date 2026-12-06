//go:build windows

package guiapp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// WTS_CONNECTSTATE_CLASS. Active is the only state we treat as an
// interactive seat a bot may attach to.
const (
	wtsActive       = 0
	wtsDisconnected = 4
)

type windowsSessionHost struct {
	enumerate func() ([]osSession, error)
	launch    func(context.Context, string) (osSession, error)
}

func newPlatformSessionHost() osSessionHost {
	return windowsSessionHost{enumerate: enumerateWindowsSessions, launch: launchWindowsUser}
}

func (h windowsSessionHost) List(context.Context) ([]osSession, error) {
	if h.enumerate == nil {
		return enumerateWindowsSessions()
	}
	return h.enumerate()
}

func (h windowsSessionHost) Launch(ctx context.Context, user string) (osSession, error) {
	if h.launch == nil {
		return launchWindowsUser(ctx, user)
	}
	return h.launch(ctx, user)
}

func (h windowsSessionHost) Attach(context.Context, osSession) error { return nil }

func (h windowsSessionHost) CanLaunchSeparateUsers() bool {
	edition := strings.ToLower(windowsEditionName())
	if edition == "" || strings.Contains(edition, "home") || strings.Contains(edition, "家庭") {
		return false
	}
	return strings.Contains(edition, "pro") || strings.Contains(edition, "enterprise") ||
		strings.Contains(edition, "education") || strings.Contains(edition, "专业") ||
		strings.Contains(edition, "企业") || strings.Contains(edition, "教育")
}

type wtsSessionInfo struct {
	SessionID uint32
	// pWinStationName is a pointer; the pad keeps the 32/64-bit layout.
	winStation uintptr
	State      uint32
}

func enumerateWindowsSessions() ([]osSession, error) {
	mod := syscall.NewLazyDLL("wtsapi32.dll")
	enum := mod.NewProc("WTSEnumerateSessionsW")
	var count uint32
	var ptr uintptr
	r1, _, err := enum.Call(0, 0, 1, uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&count)))
	if r1 == 0 {
		if err != nil && err != syscall.Errno(0) {
			return nil, err
		}
		return nil, errors.New("WTSEnumerateSessionsW failed")
	}
	defer mod.NewProc("WTSFreeMemory").Call(ptr)
	out := make([]osSession, 0, count)
	size := unsafe.Sizeof(wtsSessionInfo{})
	for i := uint32(0); i < count; i++ {
		item := (*wtsSessionInfo)(unsafe.Pointer(ptr + uintptr(i)*size))
		if item.SessionID == 0 {
			continue
		}
		state := "other"
		switch item.State {
		case wtsActive:
			state = "active"
		case wtsDisconnected:
			state = "disc"
		default:
			continue
		}
		user := sessionUserName(item.SessionID)
		out = append(out, osSession{
			ID:        strconv.FormatUint(uint64(item.SessionID), 10),
			User:      user,
			State:     state,
			Graphical: item.State == wtsActive,
			Current:   item.SessionID == currentWindowsSessionID(),
		})
	}
	return out, nil
}

func sessionUserName(sessionID uint32) string {
	mod := syscall.NewLazyDLL("wtsapi32.dll")
	query := mod.NewProc("WTSQuerySessionInformationW")
	// WTSUserName = 5
	var buf uintptr
	var bytes uint32
	r1, _, _ := query.Call(0, uintptr(sessionID), 5, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&bytes)))
	if r1 == 0 || buf == 0 {
		// Only the current seat may fall back to this process user.
		// Another session with a failed lookup must not be labeled as us.
		if sessionID == currentWindowsSessionID() {
			return os.Getenv("USERNAME")
		}
		return ""
	}
	defer mod.NewProc("WTSFreeMemory").Call(buf)
	return strings.TrimSpace(utf16PtrToString((*uint16)(unsafe.Pointer(buf))))
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	var chars []uint16
	for {
		c := *p
		if c == 0 {
			break
		}
		chars = append(chars, c)
		p = (*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(p)) + 2))
	}
	return syscall.UTF16ToString(chars)
}

func currentWindowsSessionID() uint32 {
	mod := syscall.NewLazyDLL("kernel32.dll")
	proc := mod.NewProc("ProcessIdToSessionId")
	var id uint32
	r1, _, _ := proc.Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&id)))
	if r1 == 0 {
		return 1
	}
	return id
}

// launchWindowsUser attaches an already-active seat for user, or asks
// tsdiscon-free fast-user-switching via the built-in credential UI only when
// that user is not already logged on. It never creates a second console on
// Home: CanLaunchSeparateUsers is false there, so this is not called.
func launchWindowsUser(ctx context.Context, user string) (osSession, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return osSession{}, errors.New("windows user is required to launch a session")
	}
	listed, err := enumerateWindowsSessions()
	if err == nil {
		if seat, ok := matchUser(listed, user); ok && seat.Graphical {
			return seat, nil
		}
		if seat, ok := matchUser(listed, user); ok && strings.EqualFold(seat.State, "disc") {
			if err := connectWindowsSession(seat.ID); err != nil {
				return osSession{}, err
			}
			seat.State = "active"
			seat.Graphical = true
			return seat, nil
		}
	}
	// A brand-new logon needs credentials this service does not store.
	// Queue instead of stealing the current console.
	if err := ctx.Err(); err != nil {
		return osSession{}, err
	}
	if _, lookErr := exec.LookPath("query"); lookErr == nil {
		cmd := exec.CommandContext(ctx, "query", "user", user)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		out, runErr := cmd.Output()
		if runErr == nil {
			if seat := parseQueryUser(string(out), user); seat.ID != "" {
				return seat, nil
			}
		}
	}
	return osSession{}, errors.New("windows session for " + user + " is not logged on; queue instead of sharing the console")
}

func connectWindowsSession(id string) error {
	n, err := strconv.ParseUint(id, 10, 32)
	if err != nil {
		return err
	}
	current := currentWindowsSessionID()
	mod := syscall.NewLazyDLL("wtsapi32.dll")
	proc := mod.NewProc("WTSConnectSessionW")
	// Password is empty: we only reconnect a session that is already logged on.
	r1, _, callErr := proc.Call(uintptr(uint32(n)), uintptr(current), 0, 0)
	if r1 == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return callErr
		}
		return errors.New("WTSConnectSessionW failed")
	}
	return nil
}

func parseQueryUser(raw, user string) osSession {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(strings.TrimSpace(strings.TrimPrefix(line, ">")))
		if len(fields) < 3 {
			continue
		}
		name := strings.TrimPrefix(fields[0], ">")
		if !strings.EqualFold(name, user) {
			continue
		}
		id := ""
		state := "active"
		for _, field := range fields[1:] {
			if _, err := strconv.Atoi(field); err == nil && id == "" {
				id = field
				continue
			}
			lower := strings.ToLower(field)
			if lower == "active" || lower == "disc" {
				state = lower
			}
		}
		if id == "" || state == "disc" {
			continue
		}
		return osSession{ID: id, User: name, State: "active", Graphical: true}
	}
	return osSession{}
}
