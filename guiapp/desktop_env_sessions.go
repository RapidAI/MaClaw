package guiapp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

const (
	attachModeAttached = "attached"
	attachModeLaunched = "launched"
	attachModeQueued   = "queued"
)

// osSession is one interactive OS user seat the host can attach to.
type osSession struct {
	ID        string
	User      string
	State     string
	Graphical bool
	Current   bool
}

// osSessionHost is the platform seam. Tests inject a host; production uses
// the Windows or Unix implementation.
type osSessionHost interface {
	List(ctx context.Context) ([]osSession, error)
	// Launch starts or resumes an interactive session for user when the OS
	// allows a second seat. It must not invent a second console on Home.
	Launch(ctx context.Context, user string) (osSession, error)
	// Attach binds an already-running interactive session. It does not
	// switch the foreground away from a human unless the caller asked.
	Attach(ctx context.Context, session osSession) error
	CanLaunchSeparateUsers() bool
}

type sessionAttach struct {
	Session osSession
	Mode    string
	Queued  bool
	Reason  string
}

type desktopSessionBook struct {
	mu         sync.Mutex
	host       osSessionHost
	attached   map[string]osSession
	last       osSession
	lastMode   string
	lastReason string
	now        func() time.Time
}

func newDesktopSessionBook(host osSessionHost) *desktopSessionBook {
	if host == nil {
		host = platformSessionHost()
	}
	return &desktopSessionBook{
		host:     host,
		attached: map[string]osSession{},
		now:      time.Now,
	}
}

func (b *desktopSessionBook) setHost(host osSessionHost) {
	if b == nil || host == nil {
		return
	}
	b.mu.Lock()
	b.host = host
	b.mu.Unlock()
}

// prepare binds bot to an interactive OS session and then the occupancy lock.
// A second bot never receives the same session. Home and a single foreground
// session queue instead of launching a competing console.
func (s *desktopEnvService) prepare(ctx context.Context, account, user, botID string) (sessionAttach, desktopenv.Hold, bool, error) {
	if s == nil {
		return sessionAttach{}, desktopenv.Hold{}, false, errors.New("desktop environment is unavailable")
	}
	if s.sessions == nil {
		s.sessions = newDesktopSessionBook(platformSessionHost())
	}
	attach, err := s.sessions.prepare(ctx, s.lock.Policy(), user)
	if err != nil {
		return attach, desktopenv.Hold{}, false, err
	}
	s.sessions.note(attach)
	if attach.Queued {
		account = strings.TrimSpace(account)
		if account == "" {
			account = "local"
		}
		seat := attach.Session
		if seat.User == "" {
			seat.User = "console"
		}
		if seat.ID == "" {
			seat.ID = "foreground"
		}
		_, granted, acqErr := s.lock.Acquire(account, seat.User, seat.ID, botID)
		if acqErr != nil {
			return attach, desktopenv.Hold{}, false, acqErr
		}
		_ = granted
		hold, _ := s.lock.Holder(account, seat.User, seat.ID)
		attach.Mode = attachModeQueued
		return attach, hold, false, nil
	}
	hold, granted, acqErr := s.lock.Acquire(account, attach.Session.User, attach.Session.ID, botID)
	if acqErr != nil {
		return attach, desktopenv.Hold{}, false, acqErr
	}
	if !granted {
		attach.Mode = attachModeQueued
		attach.Queued = true
		attach.Reason = "interactive session is already held"
		return attach, hold, false, nil
	}
	s.sessions.remember(attach.Session)
	return attach, hold, true, nil
}

func (b *desktopSessionBook) remember(session osSession) {
	if b == nil || session.ID == "" {
		return
	}
	b.mu.Lock()
	b.attached[session.ID] = session
	b.last = session
	b.lastMode = attachModeAttached
	b.mu.Unlock()
}

func (b *desktopSessionBook) note(attach sessionAttach) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.last = attach.Session
	b.lastMode = attach.Mode
	b.lastReason = attach.Reason
	if attach.Session.ID != "" && !attach.Queued {
		b.attached[attach.Session.ID] = attach.Session
	}
	b.mu.Unlock()
}

func (b *desktopSessionBook) clear() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.attached = map[string]osSession{}
	b.last = osSession{}
	b.lastMode = ""
	b.lastReason = ""
	b.mu.Unlock()
}

func (s *desktopEnvService) heldSession(account, botID string) interactiveSession {
	if s == nil || s.lock == nil {
		return currentInteractiveSession()
	}
	botID = strings.TrimSpace(botID)
	for _, hold := range s.lock.Holds() {
		if hold.Account != account {
			continue
		}
		if botID != "" && hold.BotID != botID {
			continue
		}
		return interactiveSession{User: hold.User, ID: hold.Session}
	}
	if seat, _, _, ok := s.sessions.status(); ok && seat.ID != "" {
		return interactiveSession{User: seat.User, ID: seat.ID}
	}
	return currentInteractiveSession()
}

func (b *desktopSessionBook) status() (osSession, string, string, bool) {
	if b == nil {
		return osSession{}, "", "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last.ID == "" && b.lastMode == "" {
		return osSession{}, "", "", false
	}
	return b.last, b.lastMode, b.lastReason, true
}

func (b *desktopSessionBook) prepare(ctx context.Context, policy desktopenv.PlatformPolicy, wantUser string) (sessionAttach, error) {
	if b == nil || b.host == nil {
		return sessionAttach{Mode: attachModeQueued, Queued: true, Reason: "session host unavailable"}, nil
	}
	listed, err := b.host.List(ctx)
	if err != nil {
		return sessionAttach{}, err
	}
	wantUser = strings.TrimSpace(wantUser)
	interactive := graphicalSessions(listed)
	if !policy.ParallelSessions() || !b.host.CanLaunchSeparateUsers() {
		seat := pickForeground(interactive, "")
		b.mu.Lock()
		already := len(b.attached) > 0
		b.mu.Unlock()
		if already {
			// One interactive seat is already held. Do not attach a second bot.
			if seat.ID == "" {
				seat = osSession{ID: "foreground", User: sessionFirstNonEmpty(wantUser, "console"), State: "queued"}
			}
			return sessionAttach{
				Mode:    attachModeQueued,
				Queued:  true,
				Reason:  "interactive session is already held; this edition will not launch another",
				Session: seat,
			}, nil
		}
		if wantUser != "" && seat.User != "" && !strings.EqualFold(seat.User, wantUser) {
			// Home and a single console cannot open that other user. Queue
			// behind the one interactive seat instead of stealing it.
			return sessionAttach{
				Mode:    attachModeQueued,
				Queued:  true,
				Reason:  "this edition only queues; a second interactive session is not launched",
				Session: seat,
			}, nil
		}
		if seat.ID == "" {
			return sessionAttach{
				Mode:    attachModeQueued,
				Queued:  true,
				Reason:  "this edition only queues; a second interactive session is not launched",
				Session: osSession{ID: "foreground", User: sessionFirstNonEmpty(wantUser, "console"), State: "queued"},
			}, nil
		}
		if err := b.host.Attach(ctx, seat); err != nil {
			return sessionAttach{}, err
		}
		return sessionAttach{Session: seat, Mode: attachModeAttached}, nil
	}
	if seat, ok := matchUser(listed, wantUser); ok && !seat.Graphical && strings.EqualFold(seat.State, "disc") {
		launched, err := b.host.Launch(ctx, wantUser)
		if err != nil {
			return sessionAttach{
				Mode:    attachModeQueued,
				Queued:  true,
				Reason:  err.Error(),
				Session: seat,
			}, nil
		}
		return sessionAttach{Session: launched, Mode: attachModeLaunched}, nil
	}
	if seat, ok := matchUser(interactive, wantUser); ok {
		if err := b.host.Attach(ctx, seat); err != nil {
			return sessionAttach{}, err
		}
		return sessionAttach{Session: seat, Mode: attachModeAttached}, nil
	}
	if wantUser == "" {
		if seat := pickForeground(interactive, ""); seat.ID != "" {
			if err := b.host.Attach(ctx, seat); err != nil {
				return sessionAttach{}, err
			}
			return sessionAttach{Session: seat, Mode: attachModeAttached}, nil
		}
	}
	launched, err := b.host.Launch(ctx, wantUser)
	if err != nil {
		return sessionAttach{
			Mode:    attachModeQueued,
			Queued:  true,
			Reason:  err.Error(),
			Session: osSession{ID: "foreground", User: sessionFirstNonEmpty(wantUser, "console"), State: "queued"},
		}, nil
	}
	if launched.User == "" {
		launched.User = wantUser
	}
	if launched.ID == "" {
		return sessionAttach{}, errors.New("launched session has no id")
	}
	return sessionAttach{Session: launched, Mode: attachModeLaunched}, nil
}

func graphicalSessions(in []osSession) []osSession {
	out := make([]osSession, 0, len(in))
	for _, item := range in {
		if !item.Graphical {
			continue
		}
		state := strings.ToLower(strings.TrimSpace(item.State))
		if state == "disconnected" || state == "listen" || state == "closing" {
			continue
		}
		if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.User) == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

func matchUser(in []osSession, user string) (osSession, bool) {
	user = strings.TrimSpace(user)
	if user == "" {
		return osSession{}, false
	}
	var fallback osSession
	for _, item := range in {
		if item.User == "" || !strings.EqualFold(item.User, user) {
			continue
		}
		if item.Current || strings.EqualFold(item.State, "active") {
			return item, true
		}
		if fallback.ID == "" {
			fallback = item
		}
	}
	if fallback.ID != "" {
		return fallback, true
	}
	return osSession{}, false
}

func pickForeground(in []osSession, user string) osSession {
	if user != "" {
		if seat, ok := matchUser(in, user); ok {
			return seat
		}
		return osSession{}
	}
	for _, item := range in {
		if item.Current {
			return item
		}
	}
	for _, item := range in {
		if strings.EqualFold(item.State, "active") {
			return item
		}
	}
	if len(in) > 0 {
		return in[0]
	}
	return osSession{}
}

func sessionFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
