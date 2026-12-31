package mrdp

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// Authoritative 3-state lease machine (idle | bot_active | human_takeover).
// Read-only observers do not hold a lease.
const (
	LeaseIdle          = "idle"
	LeaseBotActive     = "bot_active"
	LeaseHumanTakeover = "human_takeover"
)

// LeaseTransitionEvent records one authoritative lease state transition for
// SQLite audit persistence and real-time ch_control broadcast.
type LeaseTransitionEvent struct {
	TenantID     string
	UserID       string
	BotKey       string
	FromState    string
	ToState      string
	ActorRole    string
	ActorID      string
	ReasonCode   string
	DisplayEpoch uint64
	OccurredAtMS int64
}

// LeaseRecord represents the authoritative lease snapshot for one screen.
type LeaseRecord struct {
	TenantID     string
	UserID       string
	BotKey       string
	State        string
	HolderRole   string
	HolderID     string
	DisplayEpoch uint64
	UpdatedAtMS  int64
	ExpiresAtMS  int64
}

var (
	ErrLeaseConflict = errors.New("mrdp: lease conflict")
	ErrLeaseInvalid  = errors.New("mrdp: invalid lease transition")
)

// LeaseMachine enforces deterministic in-memory transitions for one screen.
// Persistence lives in desktopd's SQLite mrdp_leases / mrdp_lease_events tables.
type LeaseMachine struct {
	mu  sync.Mutex
	rec LeaseRecord
	now func() time.Time
}

// NewLeaseMachine creates a lease machine initialized in the idle state.
func NewLeaseMachine(tenantID, userID, botKey string) *LeaseMachine {
	return &LeaseMachine{
		rec: LeaseRecord{
			TenantID:     tenantID,
			UserID:       userID,
			BotKey:       botKey,
			State:        LeaseIdle,
			DisplayEpoch: 1,
		},
		now: time.Now,
	}
}

// Snapshot returns a copy of the current lease state.
func (m *LeaseMachine) Snapshot() LeaseRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rec
}

// Load restores an authoritative lease record (e.g. from SQLite on restart).
func (m *LeaseMachine) Load(rec LeaseRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec.State == "" {
		rec.State = LeaseIdle
	}
	if rec.DisplayEpoch == 0 {
		rec.DisplayEpoch = 1
	}
	m.rec = rec
}

// BumpDisplayEpoch increments the display coordinate version monotonically.
func (m *LeaseMachine) BumpDisplayEpoch() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rec.DisplayEpoch++
	m.rec.UpdatedAtMS = m.now().UnixMilli()
	return m.rec.DisplayEpoch
}

// ClaimBot acquires the lease for a bot unless a human holds takeover.
func (m *LeaseMachine) ClaimBot(botID string, ttl time.Duration) (LeaseTransitionEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.now().UnixMilli()
	if m.rec.State == LeaseHumanTakeover {
		if m.rec.ExpiresAtMS == 0 || m.rec.ExpiresAtMS > ts {
			return LeaseTransitionEvent{}, fmt.Errorf("%w: %s", ErrLeaseConflict, ErrLeaseHeldByHuman)
		}
	}
	prev := m.rec.State
	m.rec.State = LeaseBotActive
	m.rec.HolderRole = RoleBot
	m.rec.HolderID = botID
	m.rec.UpdatedAtMS = ts
	if ttl > 0 {
		m.rec.ExpiresAtMS = ts + ttl.Milliseconds()
	} else {
		m.rec.ExpiresAtMS = 0
	}
	return m.event(prev, LeaseBotActive, RoleBot, botID, "bot_claim", ts), nil
}

// TakeoverHuman transitions the lease to human_takeover, preempting any bot.
func (m *LeaseMachine) TakeoverHuman(humanID string, ttl time.Duration, reason string) (LeaseTransitionEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.now().UnixMilli()
	if reason == "" {
		reason = "human_takeover"
	}
	prev := m.rec.State
	m.rec.State = LeaseHumanTakeover
	m.rec.HolderRole = RoleHuman
	m.rec.HolderID = humanID
	m.rec.UpdatedAtMS = ts
	if ttl > 0 {
		m.rec.ExpiresAtMS = ts + ttl.Milliseconds()
	} else {
		m.rec.ExpiresAtMS = 0
	}
	return m.event(prev, LeaseHumanTakeover, RoleHuman, humanID, reason, ts), nil
}

// HandbackToBot returns control from human_takeover directly to bot_active.
// Safe to call even if the display has stopped or maclaw-rdpd restarted.
func (m *LeaseMachine) HandbackToBot(humanID, botID string, ttl time.Duration) (LeaseTransitionEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.now().UnixMilli()
	prev := m.rec.State
	next := LeaseBotActive
	if botID == "" {
		next = LeaseIdle
	}
	m.rec.State = next
	if next == LeaseBotActive {
		m.rec.HolderRole = RoleBot
		m.rec.HolderID = botID
		if ttl > 0 {
			m.rec.ExpiresAtMS = ts + ttl.Milliseconds()
		} else {
			m.rec.ExpiresAtMS = 0
		}
	} else {
		m.rec.HolderRole = ""
		m.rec.HolderID = ""
		m.rec.ExpiresAtMS = 0
	}
	m.rec.UpdatedAtMS = ts
	return m.event(prev, next, RoleHuman, humanID, "human_handback", ts), nil
}

// Release frees the lease back to idle (disconnect, revoked, display_stopped, run_finished).
func (m *LeaseMachine) Release(actorRole, actorID, reason string) LeaseTransitionEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.now().UnixMilli()
	if reason == "" {
		reason = "release"
	}
	prev := m.rec.State
	m.rec.State = LeaseIdle
	m.rec.HolderRole = ""
	m.rec.HolderID = ""
	m.rec.UpdatedAtMS = ts
	m.rec.ExpiresAtMS = 0
	return m.event(prev, LeaseIdle, actorRole, actorID, reason, ts)
}

func (m *LeaseMachine) event(from, to, role, id, reason string, ts int64) LeaseTransitionEvent {
	return LeaseTransitionEvent{
		TenantID:     m.rec.TenantID,
		UserID:       m.rec.UserID,
		BotKey:       m.rec.BotKey,
		FromState:    from,
		ToState:      to,
		ActorRole:    role,
		ActorID:      id,
		ReasonCode:   reason,
		DisplayEpoch: m.rec.DisplayEpoch,
		OccurredAtMS: ts,
	}
}
