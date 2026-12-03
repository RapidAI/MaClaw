//go:build !windows

package guiapp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

type unixSessionHost struct {
	list   func(context.Context) ([]osSession, error)
	launch func(context.Context, string) (osSession, error)
}

func newPlatformSessionHost() osSessionHost {
	return unixSessionHost{list: listUnixSessions, launch: launchUnixUser}
}

func (h unixSessionHost) List(ctx context.Context) ([]osSession, error) {
	if h.list == nil {
		return listUnixSessions(ctx)
	}
	return h.list(ctx)
}

func (h unixSessionHost) Launch(ctx context.Context, user string) (osSession, error) {
	if h.launch == nil {
		return launchUnixUser(ctx, user)
	}
	return h.launch(ctx, user)
}

func (h unixSessionHost) Attach(context.Context, osSession) error {
	// Binding an existing graphical session must not call loginctl activate:
	// that steals the human foreground. Computer Use already captures the
	// seat this process can see; a second user's seat is launched, not switched.
	return nil
}

func (h unixSessionHost) CanLaunchSeparateUsers() bool {
	return runtime.GOOS == "linux" || runtime.GOOS == "darwin"
}

func listUnixSessions(ctx context.Context) ([]osSession, error) {
	if runtime.GOOS == "linux" {
		if _, err := exec.LookPath("loginctl"); err == nil {
			return listLoginctlSessions(ctx)
		}
	}
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("LOGNAME")
	}
	if user == "" {
		user = "console"
	}
	id := os.Getenv("XDG_SESSION_ID")
	if id == "" {
		id = "console"
	}
	return []osSession{{
		ID:        id,
		User:      user,
		State:     "active",
		Graphical: os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" || runtime.GOOS == "darwin",
		Current:   true,
	}}, nil
}

func listLoginctlSessions(ctx context.Context) ([]osSession, error) {
	// list-sessions is not a stable column layout: UID sits where a parser
	// would read the user name. show-session is the machine-readable form.
	cmd := exec.CommandContext(ctx, "loginctl", "list-sessions", "--no-legend")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var seats []osSession
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 1 || !sessionIDToken(fields[0]) {
			continue
		}
		seat := showUnixSession(ctx, fields[0])
		if seat.ID == "" {
			continue
		}
		seats = append(seats, seat)
	}
	if len(seats) == 0 {
		return listUnixFallback()
	}
	return seats, nil
}

func showUnixSession(ctx context.Context, id string) osSession {
	cmd := exec.CommandContext(ctx, "loginctl", "show-session", id, "-p", "Id", "-p", "Name", "-p", "State", "-p", "Type", "-p", "Display")
	out, err := cmd.Output()
	if err != nil {
		return osSession{}
	}
	return parseShowSession(id, string(out), os.Getenv("XDG_SESSION_ID"))
}

func listUnixFallback() ([]osSession, error) {
	user := os.Getenv("USER")
	if user == "" {
		user = "console"
	}
	return []osSession{{ID: "console", User: user, State: "active", Graphical: true, Current: true}}, nil
}

func launchUnixUser(ctx context.Context, user string) (osSession, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return osSession{}, errors.New("unix user is required to launch a session")
	}
	listed, err := listUnixSessions(ctx)
	if err == nil {
		if seat, ok := matchUser(listed, user); ok {
			return seat, nil
		}
	}
	if runtime.GOOS != "linux" {
		return osSession{}, errors.New("macOS fast user switching needs an existing login; " + user + " is not logged on")
	}
	if _, err := exec.LookPath("loginctl"); err != nil {
		return osSession{}, errors.New("loginctl is not available")
	}
	// A lingering user bus is not a graphical seat. Do not start one here:
	// opening a display for another user needs a seat manager the GUI does
	// not own. Queue instead of sharing the current console.
	return osSession{}, errors.New("linux user " + user + " has no graphical session; queue instead of sharing the console")
}
