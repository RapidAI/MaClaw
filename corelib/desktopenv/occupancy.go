// Package desktopenv is the occupancy and registration model for the GUI
// "桌面环境服务". Hub and the built-in desktopd share these rules so two
// bots cannot drive the same interactive session.
package desktopenv

import (
	"errors"
	"strings"
	"sync"
	"time"
)

const (
	// CodeTTL matches the private bot enroll code: three hours, one use.
	CodeTTL = 3 * time.Hour

	StatusOffline     = "offline"
	StatusRegistering = "registering"
	StatusOnline      = "online"
	StatusOccupied    = "occupied"

	ModeQueue    = "queue"
	ModeParallel = "parallel"
)

var (
	ErrSessionBusy    = errors.New("interactive session is already occupied")
	ErrNotHolder      = errors.New("bot does not hold this session")
	ErrInvalidBot     = errors.New("bot id is required")
	ErrInvalidSession = errors.New("session id is required")
	ErrInvalidAccount = errors.New("account is required")
	ErrQueueClosed    = errors.New("session queue is closed")
)

// PlatformPolicy is the only platform-specific occupancy fact. Session
// launch itself is not decided here.
type PlatformPolicy struct {
	// OS is windows, darwin, or linux.
	OS string
	// Edition is a Windows edition name such as Home, Pro, or Enterprise.
	// Empty on other systems.
	Edition string
	// InteractiveSessions is how many interactive sessions the OS can keep
	// at once. Home / a single console is 1.
	InteractiveSessions int
}

// independentSession is a target that does not share the OS console, such as
// a booted iOS Simulator. It must not block or be blocked by a host desktop.
func independentSession(user string) bool {
	return strings.TrimSpace(user) == "ios-simulator"
}

// ParallelSessions reports whether bots of one account may run on different
// system users at the same time. Windows Home, and any host with a single
// foreground session, queues. Windows Pro/Enterprise, macOS, and Linux
// parallelize only when the OS actually exposes more than one session.
func (p PlatformPolicy) ParallelSessions() bool {
	osName := strings.ToLower(strings.TrimSpace(p.OS))
	edition := strings.ToLower(strings.TrimSpace(p.Edition))
	switch osName {
	case "windows":
		// Home, an unnamed edition, or a single console always queues.
		// Pro / Enterprise / Education parallelize only when the OS
		// actually exposes more than one interactive session.
		if strings.Contains(edition, "home") || edition == "" {
			return false
		}
		pro := strings.Contains(edition, "pro") || strings.Contains(edition, "enterprise") ||
			strings.Contains(edition, "education") || strings.Contains(edition, "专业") ||
			strings.Contains(edition, "企业") || strings.Contains(edition, "教育")
		return pro && p.InteractiveSessions > 1
	case "darwin", "linux":
		return p.InteractiveSessions > 1
	default:
		return false
	}
}

// Mode is the label the tools page shows: queue or parallel.
func (p PlatformPolicy) Mode() string {
	if p.ParallelSessions() {
		return ModeParallel
	}
	return ModeQueue
}

// SessionKey is one interactive desktop. Two bots must never share it.
type SessionKey struct {
	Account string
	User    string
	Session string
}

func (k SessionKey) id() string {
	return strings.TrimSpace(k.Account) + "\x00" + strings.TrimSpace(k.User) + "\x00" + strings.TrimSpace(k.Session)
}

// Hold is one exclusive occupancy.
type Hold struct {
	Account string
	User    string
	Session string
	BotID   string
	Since   time.Time
}

// Waiter is a bot queued for a session it does not yet hold.
type Waiter struct {
	BotID   string
	Account string
	User    string
	Session string
	Since   time.Time
}

// Locker serializes bot occupancy. Same account on one system user queues.
// Different system users may run together only when the platform allows it.
// The same interactive session is never shared.
type Locker struct {
	mu     sync.Mutex
	now    func() time.Time
	policy PlatformPolicy
	holds  map[string]Hold
	queues map[string][]Waiter
	byBot  map[string]string
	// accountQ queues same-account bots when the platform cannot run two
	// sessions at once. The waiter is promoted onto its own session key.
	accountQ map[string][]Waiter
}

func NewLocker(policy PlatformPolicy) *Locker {
	if policy.InteractiveSessions < 1 {
		policy.InteractiveSessions = 1
	}
	return &Locker{
		now:      time.Now,
		policy:   policy,
		holds:    map[string]Hold{},
		queues:   map[string][]Waiter{},
		byBot:    map[string]string{},
		accountQ: map[string][]Waiter{},
	}
}

func (l *Locker) SetNow(now func() time.Time) {
	if l == nil || now == nil {
		return
	}
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

func (l *Locker) Policy() PlatformPolicy {
	if l == nil {
		return PlatformPolicy{InteractiveSessions: 1}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.policy
}

// Acquire gives bot an exclusive hold, or queues it behind the current holder
// of that interactive session. A second acquire by the same bot is idempotent.
// A different bot never receives a hold that is already taken.
// waitOnly records a waiter without taking a free seat. Session launch uses
// it when the OS refused to start that user, so a failed launch cannot occupy
// the console the next bot should attach.
func (l *Locker) Acquire(account, user, session, botID string) (Hold, bool, error) {
	return l.acquire(account, user, session, botID, false)
}

// Enqueue waits behind session without taking it when it is free.
func (l *Locker) Enqueue(account, user, session, botID string) (Hold, error) {
	hold, _, err := l.acquire(account, user, session, botID, true)
	return hold, err
}

func (l *Locker) acquire(account, user, session, botID string, waitOnly bool) (Hold, bool, error) {
	if l == nil {
		return Hold{}, false, ErrQueueClosed
	}
	account = strings.TrimSpace(account)
	user = strings.TrimSpace(user)
	session = strings.TrimSpace(session)
	botID = strings.TrimSpace(botID)
	if account == "" {
		return Hold{}, false, ErrInvalidAccount
	}
	if user == "" {
		user = "console"
	}
	if session == "" {
		return Hold{}, false, ErrInvalidSession
	}
	if botID == "" {
		return Hold{}, false, ErrInvalidBot
	}
	key := SessionKey{Account: account, User: user, Session: session}.id()
	l.mu.Lock()
	defer l.mu.Unlock()
	// A refused launch only waits on its own key. The account queue would
	// promote that bot into a hold when the console frees, which blocks the
	// user who can actually attach. A booted iOS Simulator is not that queue.
	if !waitOnly && !l.policy.ParallelSessions() && !independentSession(user) {
		for _, hold := range l.holds {
			if hold.Account == account && hold.BotID != botID && !independentSession(hold.User) {
				l.enqueueAccountLocked(Waiter{BotID: botID, Account: account, User: user, Session: session, Since: l.now()})
				return Hold{}, false, nil
			}
		}
	}
	if waitOnly {
		if existing, ok := l.holds[key]; ok && existing.BotID == botID {
			return existing, true, nil
		}
		l.enqueueLocked(key, Waiter{BotID: botID, Account: account, User: user, Session: session, Since: l.now()})
		if existing, ok := l.holds[key]; ok {
			return existing, false, nil
		}
		return Hold{}, false, nil
	}
	if existing, ok := l.holds[key]; ok {
		if existing.BotID == botID {
			return existing, true, nil
		}
		l.enqueueLocked(key, Waiter{BotID: botID, Account: account, User: user, Session: session, Since: l.now()})
		return Hold{}, false, nil
	}
	if other, ok := l.byBot[botID]; ok && other != key {
		return Hold{}, false, ErrSessionBusy
	}
	hold := Hold{Account: account, User: user, Session: session, BotID: botID, Since: l.now()}
	l.holds[key] = hold
	l.byBot[botID] = key
	l.dropQueuedLocked(key, botID)
	return hold, true, nil
}

func (l *Locker) enqueueAccountLocked(w Waiter) {
	// One bot waits in one place. Leaving the earlier session-queue entry
	// in place counted the bot twice, and releasing it promoted that
	// leftover entry back onto the console.
	l.dropFromSessionQueuesLocked(w.BotID)
	for i, item := range l.accountQ[w.Account] {
		if item.BotID == w.BotID {
			l.accountQ[w.Account][i] = w
			return
		}
	}
	l.accountQ[w.Account] = append(l.accountQ[w.Account], w)
}

func (l *Locker) enqueueLocked(key string, w Waiter) {
	l.dropFromAccountQueueLocked(w.Account, w.BotID)
	for other := range l.queues {
		if other == key {
			continue
		}
		l.dropQueuedLocked(other, w.BotID)
	}
	for _, item := range l.queues[key] {
		if item.BotID == w.BotID {
			return
		}
	}
	l.queues[key] = append(l.queues[key], w)
}

func (l *Locker) dropFromSessionQueuesLocked(botID string) {
	for key := range l.queues {
		l.dropQueuedLocked(key, botID)
	}
}

func (l *Locker) dropFromAccountQueueLocked(account, botID string) {
	q := l.accountQ[account]
	if len(q) == 0 {
		return
	}
	next := q[:0]
	for _, item := range q {
		if item.BotID != botID {
			next = append(next, item)
		}
	}
	if len(next) == 0 {
		delete(l.accountQ, account)
		return
	}
	l.accountQ[account] = next
}

func (l *Locker) dropQueuedLocked(key, botID string) {
	q := l.queues[key]
	if len(q) == 0 {
		return
	}
	next := q[:0]
	for _, item := range q {
		if item.BotID != botID {
			next = append(next, item)
		}
	}
	if len(next) == 0 {
		delete(l.queues, key)
		return
	}
	l.queues[key] = next
}

// Release drops bot's hold and promotes the next waiter of that session.
// Releasing a bot that only waited removes it from the queue.
func (l *Locker) Release(botID string) (Hold, bool) {
	if l == nil {
		return Hold{}, false
	}
	botID = strings.TrimSpace(botID)
	l.mu.Lock()
	defer l.mu.Unlock()
	for key := range l.queues {
		l.dropQueuedLocked(key, botID)
	}
	for account, q := range l.accountQ {
		next := q[:0]
		for _, item := range q {
			if item.BotID != botID {
				next = append(next, item)
			}
		}
		if len(next) == 0 {
			delete(l.accountQ, account)
			continue
		}
		l.accountQ[account] = next
	}
	key, ok := l.byBot[botID]
	if !ok {
		return Hold{}, false
	}
	hold := l.holds[key]
	delete(l.holds, key)
	delete(l.byBot, botID)
	l.promoteLocked(key)
	if !l.policy.ParallelSessions() {
		l.promoteAccountLocked(hold.Account)
	}
	return hold, true
}

func (l *Locker) promoteLocked(key string) {
	q := l.queues[key]
	if len(q) == 0 {
		delete(l.queues, key)
		return
	}
	var next Waiter
	found := false
	rest := q[:0]
	for _, item := range q {
		if !found {
			if _, busy := l.byBot[item.BotID]; busy {
				rest = append(rest, item)
				continue
			}
			next = item
			found = true
			continue
		}
		rest = append(rest, item)
	}
	if len(rest) == 0 {
		delete(l.queues, key)
	} else {
		l.queues[key] = rest
	}
	if !found {
		return
	}
	l.dropFromAccountQueueLocked(next.Account, next.BotID)
	// A simulator hold is not the console. Promoting the next console
	// waiter must not wait for it, and promoting a simulator waiter must
	// not wait for the console.
	if !l.policy.ParallelSessions() && !independentSession(next.User) {
		for _, hold := range l.holds {
			if hold.Account == next.Account && !independentSession(hold.User) {
				l.queues[key] = append([]Waiter{next}, l.queues[key]...)
				return
			}
		}
	}
	hold := Hold{Account: next.Account, User: next.User, Session: next.Session, BotID: next.BotID, Since: l.now()}
	l.holds[key] = hold
	l.byBot[next.BotID] = key
}

func (l *Locker) promoteAccountLocked(account string) {
	q := l.accountQ[account]
	if len(q) == 0 {
		return
	}
	for _, hold := range l.holds {
		if hold.Account == account && !independentSession(hold.User) {
			return
		}
	}
	var next Waiter
	found := false
	rest := q[:0]
	for _, item := range q {
		if !found {
			if _, busy := l.byBot[item.BotID]; busy {
				rest = append(rest, item)
				continue
			}
			next = item
			found = true
			continue
		}
		rest = append(rest, item)
	}
	if len(rest) == 0 {
		delete(l.accountQ, account)
	} else {
		l.accountQ[account] = rest
	}
	if !found {
		return
	}
	key := SessionKey{Account: next.Account, User: next.User, Session: next.Session}.id()
	if _, taken := l.holds[key]; taken {
		l.accountQ[account] = append([]Waiter{next}, l.accountQ[account]...)
		return
	}
	l.dropFromSessionQueuesLocked(next.BotID)
	l.holds[key] = Hold{Account: next.Account, User: next.User, Session: next.Session, BotID: next.BotID, Since: l.now()}
	l.byBot[next.BotID] = key
}

// ReleaseWhere drops holds and waiters whose session user matches.
// Stopping one computer uses it so the other computer keeps its bots.
// It does not promote: a stop leaves that computer idle.
func (l *Locker) ReleaseWhere(match func(user string) bool) []Hold {
	if l == nil || match == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Hold, 0, len(l.holds))
	for key, hold := range l.holds {
		if !match(hold.User) {
			continue
		}
		out = append(out, hold)
		delete(l.holds, key)
		if l.byBot[hold.BotID] == key {
			delete(l.byBot, hold.BotID)
		}
	}
	for key, q := range l.queues {
		kept := q[:0]
		for _, item := range q {
			if match(item.User) {
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) == 0 {
			delete(l.queues, key)
			continue
		}
		l.queues[key] = kept
	}
	for account, q := range l.accountQ {
		kept := q[:0]
		for _, item := range q {
			if match(item.User) {
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) == 0 {
			delete(l.accountQ, account)
			continue
		}
		l.accountQ[account] = kept
	}
	return out
}

// ReleaseAll drops every hold and queue. Used when the tool is turned off.
func (l *Locker) ReleaseAll() []Hold {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Hold, 0, len(l.holds))
	for _, hold := range l.holds {
		out = append(out, hold)
	}
	l.holds = map[string]Hold{}
	l.queues = map[string][]Waiter{}
	l.accountQ = map[string][]Waiter{}
	l.byBot = map[string]string{}
	return out
}

// Holder reports who owns session, if anyone.
func (l *Locker) Holder(account, user, session string) (Hold, bool) {
	if l == nil {
		return Hold{}, false
	}
	key := SessionKey{Account: account, User: user, Session: session}.id()
	l.mu.Lock()
	defer l.mu.Unlock()
	hold, ok := l.holds[key]
	return hold, ok
}

// BotHold is the interactive session this bot currently holds, if any.
func (l *Locker) BotHold(botID string) (Hold, bool) {
	if l == nil {
		return Hold{}, false
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return Hold{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	key, ok := l.byBot[botID]
	if !ok {
		return Hold{}, false
	}
	hold, ok := l.holds[key]
	return hold, ok
}

// QueueDepth is how many bots wait on that interactive session.
func (l *Locker) QueueDepth(account, user, session string) int {
	if l == nil {
		return 0
	}
	key := SessionKey{Account: account, User: user, Session: session}.id()
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.queues[key])
	// The account queue is the console line. A simulator seat does not
	// share it, so a console waiter must not show up as waiting for the
	// simulator.
	if !independentSession(user) {
		n += len(l.accountQ[account])
	}
	return n
}

// HolderOf reports one current holder. The status page has a single field.
func (l *Locker) HolderOf() (Hold, bool) {
	if l == nil {
		return Hold{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, hold := range l.holds {
		return hold, true
	}
	return Hold{}, false
}

// Waiting is how many bots are queued on this machine.
func (l *Locker) Waiting() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, q := range l.queues {
		n += len(q)
	}
	for _, q := range l.accountQ {
		n += len(q)
	}
	return n
}

// Holds returns a copy of every exclusive occupancy.
func (l *Locker) Holds() []Hold {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Hold, 0, len(l.holds))
	for _, hold := range l.holds {
		out = append(out, hold)
	}
	return out
}

// Occupied is true when any bot holds a session on this machine.
func (l *Locker) Occupied() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.holds) > 0
}
