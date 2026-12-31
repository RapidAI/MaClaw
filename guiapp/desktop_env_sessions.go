package guiapp

import (
	"context"
	"errors"
	"log"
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
	// This bot asked for the host screen. Keeping a simulator hold makes
	// the grant fail, and a queue entry behind that hold is never
	// promoted: the bot would wait on a seat it can never take.
	s.releaseSimulator(botID)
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
		// A refused launch must not take a free seat. Only an existing
		// holder keeps this bot queued behind that session.
		hold, acqErr := s.lock.Enqueue(account, seat.User, seat.ID, botID)
		if acqErr != nil {
			return attach, desktopenv.Hold{}, false, acqErr
		}
		// Release promotes the next waiter onto the seat before this
		// call. The book still says the seat is taken, but this bot is
		// now the holder and must be told so.
		if hold.BotID != "" && hold.BotID == botID {
			if attach.Session.ID == "" {
				attach.Session.ID = hold.Session
				attach.Session.User = hold.User
			}
			attach.Mode = attachModeAttached
			attach.Queued = false
			attach.Reason = ""
			s.sessions.note(attach)
			s.sessions.remember(attach.Session)
			if busy := claimHostScreen(s, botID); busy.BotID != "" {
				attach.Mode = attachModeQueued
				attach.Queued = true
				attach.Reason = screenOccupantChatBusy
				s.sessions.note(attach)
				log.Printf("[desktop-env] prepare promoted-waiter refused by screen gate: bot=%q account=%q holder=%q", botID, account, busy.BotID)
				return attach, busy, false, nil
			}
			log.Printf("[desktop-env] prepare promoted-waiter granted: bot=%q account=%q session=%s/%s", botID, account, attach.Session.User, attach.Session.ID)
			return attach, hold, true, nil
		}
		attach.Mode = attachModeQueued
		s.sessions.note(attach)
		log.Printf("[desktop-env] prepare queued (attach queued): bot=%q account=%q session=%s/%s holder=%q reason=%q", botID, account, seat.User, seat.ID, hold.BotID, attach.Reason)
		return attach, hold, false, nil
	}
	if desktopScreenInputGate.blocksSessionAcquire() {
		attach.Mode = attachModeQueued
		attach.Queued = true
		attach.Reason = screenOccupantChatBusy
		s.sessions.note(attach)
		log.Printf("[desktop-env] prepare blocked by chat turn: bot=%q account=%q", botID, account)
		return attach, desktopenv.Hold{BotID: screenOccupantChat}, false, nil
	}
	hold, granted, acqErr := s.lock.Acquire(account, attach.Session.User, attach.Session.ID, botID)
	if acqErr != nil {
		log.Printf("[desktop-env] prepare acquire error: bot=%q account=%q err=%v", botID, account, acqErr)
		return attach, desktopenv.Hold{}, false, acqErr
	}
	if !granted {
		if current, held := s.lock.Holder(account, attach.Session.User, attach.Session.ID); held {
			hold = current
		}
		attach.Mode = attachModeQueued
		attach.Queued = true
		attach.Reason = "interactive session is already held"
		s.sessions.note(attach)
		log.Printf("[desktop-env] prepare queued (session held): bot=%q account=%q session=%s/%s holder=%q",
			botID, account, attach.Session.User, attach.Session.ID, hold.BotID)
		return attach, hold, false, nil
	}
	s.sessions.note(attach)
	s.sessions.remember(attach.Session)
	if busy := claimHostScreen(s, botID); busy.BotID != "" {
		attach.Mode = attachModeQueued
		attach.Queued = true
		attach.Reason = screenOccupantChatBusy
		s.sessions.note(attach)
		log.Printf("[desktop-env] prepare refused by screen gate: bot=%q account=%q holder=%q", botID, account, busy.BotID)
		return attach, busy, false, nil
	}
	log.Printf("[desktop-env] prepare granted: bot=%q account=%q session=%s/%s mode=%q", botID, account, attach.Session.User, attach.Session.ID, attach.Mode)
	return attach, hold, true, nil
}

// claimHostScreen marks the bot after the seat is granted. If the screen
// was taken by a chat turn in that gap, the seat is given back.
func claimHostScreen(s *desktopEnvService, botID string) desktopenv.Hold {
	if botID == "" || botID == "viewer" {
		return desktopenv.Hold{}
	}
	holder, ok := desktopScreenInputGate.claimMbot(botID)
	if ok {
		return desktopenv.Hold{}
	}
	if s != nil && s.lock != nil {
		if released, ok := s.lock.Release(botID); ok {
			s.forgetSessionIfFree(released)
		}
	}
	if holder == "" {
		holder = screenOccupantChat
	}
	return desktopenv.Hold{BotID: holder}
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

func (b *desktopSessionBook) release(sessionID string) {
	if b == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if sessionID != "" {
		delete(b.attached, sessionID)
	}
	if sessionID != "" && b.last.ID == sessionID {
		b.last = osSession{}
		b.lastMode = ""
		b.lastReason = ""
	}
}

func (b *desktopSessionBook) note(attach sessionAttach) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	// A refused launch must not replace the seat a bot already holds.
	// Status and frame routing read last; a queue note would point them
	// at a user who never logged on.
	if attach.Queued && len(b.attached) > 0 {
		b.lastReason = attach.Reason
		return
	}
	b.last = attach.Session
	b.lastMode = attach.Mode
	b.lastReason = attach.Reason
	if attach.Session.ID != "" && !attach.Queued {
		b.attached[attach.Session.ID] = attach.Session
	}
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
		if hold.User == iosSimSessionUser {
			// The simulator is the other computer. Treating its hold as
			// this screen would let that bot type and photograph here,
			// and the status line would name whichever hold the map
			// returned first.
			continue
		}
		if botID != "" && hold.BotID != botID {
			continue
		}
		return interactiveSession{User: hold.User, ID: hold.Session}
	}
	if seat, mode, _, ok := s.sessions.status(); ok && seat.ID != "" && mode != attachModeQueued {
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
			// A different user must not inherit that seat when the holder leaves.
			if seat.ID == "" || (wantUser != "" && seat.User != "" && !strings.EqualFold(seat.User, wantUser)) {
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
			// Home and a single console cannot open that other user.
			// Queue without naming the foreground as this bot's seat:
			// a free console must stay attachable by its own user.
			return sessionAttach{
				Mode:    attachModeQueued,
				Queued:  true,
				Reason:  "this edition only queues; a second interactive session is not launched",
				Session: osSession{ID: "foreground", User: wantUser, State: "queued"},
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

func sessionIDToken(field string) bool {
	field = strings.TrimPrefix(strings.TrimSpace(field), "c")
	if field == "" {
		return false
	}
	for _, r := range field {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// parseShowSession reads loginctl show-session output. list-sessions columns
// are not stable, so the user name must come from Name=, not field 3.
func parseShowSession(id, raw, currentID string) osSession {
	props := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		props[strings.TrimSpace(key)] = strings.TrimSpace(val)
	}
	seatID := props["Id"]
	if seatID == "" {
		seatID = strings.TrimSpace(id)
	}
	user := props["Name"]
	if user == "" || seatID == "" {
		return osSession{}
	}
	state := strings.ToLower(props["State"])
	if state == "" {
		state = "active"
	}
	kind := strings.ToLower(props["Type"])
	graphical := props["Display"] != "" || kind == "wayland" || kind == "x11" || kind == "mir"
	return osSession{
		ID:        seatID,
		User:      user,
		State:     state,
		Graphical: graphical,
		Current:   currentID != "" && seatID == currentID,
	}
}

func sessionFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
