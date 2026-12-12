package guiapp

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// desktopEnvAuthWait is how long one authorization request waits for the
// person on this computer. The wait is bounded: a person who is not at the
// machine must not hold a bot's turn open forever. The request stays open
// after the wait, so the bot may ask again and get the same request back.
var desktopEnvAuthWait = 30 * time.Second

// desktopEnvAuthHistory is how long an answered request is kept. The bot
// may read the answer once more; after that the request is dropped.
const desktopEnvAuthHistory = 10 * time.Minute

// desktopEnvAuthLimit is how many authorization requests this process
// keeps. A request that nobody answers is still dropped once the limit is
// reached: the oldest one goes first.
const desktopEnvAuthLimit = 32

// The states an authorization request reaches.
const (
	desktopEnvAuthPending = "pending"
	desktopEnvAuthGranted = "granted"
	desktopEnvAuthDenied  = "denied"
)

// desktopEnvAuthRequest is one authorization a bot asked the person on
// this computer for. A bot cannot give itself an administrator prompt or a
// UAC prompt, so it asks the person. The secret never passes through the
// bot: the person does the privileged action on this computer, and the GUI
// only carries the answer back.
type desktopEnvAuthRequest struct {
	// ID identifies the request. The bot keeps it and may ask again with
	// it to read the answer.
	ID string
	// BotID is the bot that asked. An empty bot id means the request came
	// from a session this computer does not name.
	BotID string
	// Title and Reason are what the person reads in the panel.
	Title  string
	Reason string
	// Device is the computer the request arrived on.
	Device string
	// CreatedAt is when the request arrived.
	CreatedAt time.Time
	// State is pending, granted or denied.
	State string
	// delivered is set once a bot has been told the answer. Until then a
	// retry reads the same request, including one the person answered
	// after the previous wait had already returned.
	delivered bool
	// done is closed when the person answers. Closing wakes every waiter;
	// the answer itself lives in State.
	done chan struct{}
}

// beginAuthRequest registers the authorization a bot asked for. The same
// bot asking the same thing again joins the request that is already open
// instead of stacking a second prompt in front of the person.
func (s *desktopEnvService) beginAuthRequest(botID, title, reason, device string) *desktopEnvAuthRequest {
	return s.openAuthRequest("", botID, title, reason, device)
}

// openAuthRequest joins an authorization the bot already has, or registers
// a new one. id is the request the bot was told to keep. A request the
// person already answered stays joinable until a bot has read that answer.
func (s *desktopEnvService) openAuthRequest(id, botID, title, reason, device string) *desktopEnvAuthRequest {
	if s == nil {
		return nil
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if s.authRequests == nil {
		s.authRequests = map[string]*desktopEnvAuthRequest{}
	}
	if req := s.authRequests[strings.TrimSpace(id)]; req != nil && !req.delivered && (req.BotID == "" || botID == "" || req.BotID == botID) {
		return req
	}
	for _, req := range s.authRequests {
		if req.BotID == botID && req.Reason == reason && req.Device == device && !req.delivered {
			return req
		}
	}
	s.pruneAuthRequestsLocked()
	req := &desktopEnvAuthRequest{
		ID:        desktopEnvAuthID(),
		BotID:     botID,
		Title:     title,
		Reason:    reason,
		Device:    device,
		CreatedAt: time.Now(),
		State:     desktopEnvAuthPending,
		done:      make(chan struct{}),
	}
	s.authRequests[req.ID] = req
	return req
}

// pruneAuthRequestsLocked drops answered requests nobody will read again,
// and the oldest request when too many are kept. Answered requests go
// first. A request nobody answers is still dropped once the limit is
// reached, oldest first, so a stuck prompt cannot block every later one.
func (s *desktopEnvService) pruneAuthRequestsLocked() {
	if s == nil || s.authRequests == nil {
		return
	}
	now := time.Now()
	for id, req := range s.authRequests {
		if req.State == desktopEnvAuthPending {
			continue
		}
		if now.Sub(req.CreatedAt) > desktopEnvAuthHistory {
			delete(s.authRequests, id)
		}
	}
	for len(s.authRequests) >= desktopEnvAuthLimit {
		oldest := s.oldestAuthRequestLocked(true)
		if oldest == nil {
			oldest = s.oldestAuthRequestLocked(false)
		}
		if oldest == nil {
			return
		}
		delete(s.authRequests, oldest.ID)
	}
}

// oldestAuthRequestLocked is the oldest request. answered selects requests
// the person has already decided.
func (s *desktopEnvService) oldestAuthRequestLocked(answered bool) *desktopEnvAuthRequest {
	var oldest *desktopEnvAuthRequest
	for _, req := range s.authRequests {
		decided := req.State != desktopEnvAuthPending
		if decided != answered {
			continue
		}
		if oldest == nil || req.CreatedAt.Before(oldest.CreatedAt) {
			oldest = req
		}
	}
	return oldest
}

// resolveAuthRequest answers an open authorization request. The person
// does the privileged action themselves; the GUI only carries the answer.
func (s *desktopEnvService) resolveAuthRequest(id string, granted bool) error {
	if s == nil {
		return errors.New("desktop environment is unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("the authorization request id is required")
	}
	s.authMu.Lock()
	req := s.authRequests[id]
	if req == nil {
		s.authMu.Unlock()
		return errors.New("this authorization request is not open")
	}
	if req.State != desktopEnvAuthPending {
		s.authMu.Unlock()
		return errors.New("this authorization request is already answered")
	}
	if granted {
		req.State = desktopEnvAuthGranted
	} else {
		req.State = desktopEnvAuthDenied
	}
	s.authMu.Unlock()
	// Close wakes every waiter. The answer is already in State.
	close(req.done)
	return nil
}

// markAuthDelivered records that a bot has read this answer. The next ask
// with the same reason opens a new request.
func (s *desktopEnvService) markAuthDelivered(id string) {
	if s == nil {
		return
	}
	s.authMu.Lock()
	if req := s.authRequests[strings.TrimSpace(id)]; req != nil {
		req.delivered = true
	}
	s.authMu.Unlock()
}

// waitAuthRequest waits for the person's answer. It reports whether the
// person answered at all: a request nobody answered stays open.
func (s *desktopEnvService) waitAuthRequest(req *desktopEnvAuthRequest, timeout time.Duration) (granted bool, answered bool) {
	if req == nil || req.done == nil {
		return false, false
	}
	if timeout <= 0 {
		timeout = desktopEnvAuthWait
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-req.done:
		return s.authAnswer(req)
	case <-timer.C:
		// A click that lands as the timer fires is still this bot's answer.
		return s.authAnswer(req)
	}
}

// authAnswer reads the person's decision. Pending means nobody has answered.
func (s *desktopEnvService) authAnswer(req *desktopEnvAuthRequest) (granted bool, answered bool) {
	if s == nil || req == nil {
		return false, false
	}
	s.authMu.Lock()
	state := req.State
	s.authMu.Unlock()
	if state == desktopEnvAuthPending {
		return false, false
	}
	return state == desktopEnvAuthGranted, true
}

// pendingAuthRequest is the authorization request still waiting for the
// person. The panel shows one prompt at a time.
func (s *desktopEnvService) pendingAuthRequest() *desktopEnvAuthRequest {
	if s == nil {
		return nil
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	var oldest *desktopEnvAuthRequest
	for _, req := range s.authRequests {
		if req.State != desktopEnvAuthPending {
			continue
		}
		if oldest == nil || req.CreatedAt.Before(oldest.CreatedAt) {
			oldest = req
		}
	}
	return oldest
}

// authRequestByID is one authorization request.
func (s *desktopEnvService) authRequestByID(id string) *desktopEnvAuthRequest {
	if s == nil {
		return nil
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	return s.authRequests[strings.TrimSpace(id)]
}

// desktopEnvAuthID is the id of one authorization request.
func desktopEnvAuthID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("auth-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

// desktopEnvAuthText reads one text field of a control request.
func desktopEnvAuthText(request map[string]any, key string) string {
	if request == nil {
		return ""
	}
	text, _ := request[key].(string)
	return strings.TrimSpace(text)
}
