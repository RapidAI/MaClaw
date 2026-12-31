package desktopd

import (
	"context"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// MRDPPool caches pooled keep-alive MRDPClient connections for running containers.
// Stopped containers must be forgotten via Forget() so port 19100 is never probed
// while a desktop is sleeping (sleep.go invariant).
type MRDPPool struct {
	mu      sync.Mutex
	clients map[string]*MRDPClient
}

// NewMRDPPool constructs an empty container client pool.
func NewMRDPPool() *MRDPPool {
	return &MRDPPool{clients: map[string]*MRDPClient{}}
}

// GetOrCreate returns the cached client for containerKey or creates one.
func (p *MRDPPool) GetOrCreate(containerKey, host, token string) *MRDPClient {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.clients[containerKey]; ok {
		return c
	}
	c := NewMRDPClient(host, token)
	p.clients[containerKey] = c
	return c
}

// Lookup returns an already-cached client without creating or probing a new one.
func (p *MRDPPool) Lookup(containerKey string) (*MRDPClient, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.clients[containerKey]
	return c, ok
}

// Forget removes a container client (called on stop/sleep/restart).
func (p *MRDPPool) Forget(containerKey string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.clients[containerKey]; ok {
		c.HTTP.CloseIdleConnections()
		delete(p.clients, containerKey)
	}
}

// MRDPLeaseCoordinator owns the authoritative host-side lease state backed by
// SQLite (mrdp_leases / mrdp_lease_events). Handback always succeeds even when
// a bot screen is stopped or maclaw-rdpd has restarted.
type MRDPLeaseCoordinator struct {
	store    *MRDPStore
	mu       sync.Mutex
	machines map[string]*mrdp.LeaseMachine
}

// NewMRDPLeaseCoordinator creates a coordinator backed by store (may be nil in memory-only tests).
func NewMRDPLeaseCoordinator(store *MRDPStore) *MRDPLeaseCoordinator {
	return &MRDPLeaseCoordinator{
		store:    store,
		machines: map[string]*mrdp.LeaseMachine{},
	}
}

func leaseMapKey(tenantID, userID, botKey string) string {
	return tenantID + "\x00" + userID + "\x00" + botKey
}

func (c *MRDPLeaseCoordinator) machine(ctx context.Context, tenantID, userID, botKey string) *mrdp.LeaseMachine {
	k := leaseMapKey(tenantID, userID, botKey)
	c.mu.Lock()
	defer c.mu.Unlock()
	if m, ok := c.machines[k]; ok {
		return m
	}
	m := mrdp.NewLeaseMachine(tenantID, userID, botKey)
	if c.store != nil {
		if rec, ok, err := c.store.GetLease(ctx, tenantID, userID, botKey); err == nil && ok {
			m.Load(rec)
		}
	}
	c.machines[k] = m
	return m
}

// Snapshot returns the current authoritative lease record.
func (c *MRDPLeaseCoordinator) Snapshot(ctx context.Context, tenantID, userID, botKey string) mrdp.LeaseRecord {
	return c.machine(ctx, tenantID, userID, botKey).Snapshot()
}

// ClaimBot acquires the lease for a bot unless human takeover is active.
func (c *MRDPLeaseCoordinator) ClaimBot(ctx context.Context, tenantID, userID, botKey, botID string, ttl time.Duration) (mrdp.LeaseRecord, error) {
	m := c.machine(ctx, tenantID, userID, botKey)
	ev, err := m.ClaimBot(botID, ttl)
	if err != nil {
		return m.Snapshot(), err
	}
	rec := m.Snapshot()
	if c.store != nil {
		if err := c.store.UpsertLease(ctx, rec, ev); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// TakeoverHuman transitions the screen to human_takeover and persists atomically.
func (c *MRDPLeaseCoordinator) TakeoverHuman(ctx context.Context, tenantID, userID, botKey, humanID string, ttl time.Duration, reason string) (mrdp.LeaseRecord, error) {
	m := c.machine(ctx, tenantID, userID, botKey)
	ev, err := m.TakeoverHuman(humanID, ttl, reason)
	if err != nil {
		return m.Snapshot(), err
	}
	rec := m.Snapshot()
	if c.store != nil {
		if err := c.store.UpsertLease(ctx, rec, ev); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// HandbackToBot returns control to bot_active (or idle if botID is empty).
func (c *MRDPLeaseCoordinator) HandbackToBot(ctx context.Context, tenantID, userID, botKey, humanID, botID string, ttl time.Duration) (mrdp.LeaseRecord, error) {
	m := c.machine(ctx, tenantID, userID, botKey)
	ev, err := m.HandbackToBot(humanID, botID, ttl)
	if err != nil {
		return m.Snapshot(), err
	}
	rec := m.Snapshot()
	if c.store != nil {
		if err := c.store.UpsertLease(ctx, rec, ev); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// Release transitions the screen back to idle (disconnect/revoked/display_stopped).
func (c *MRDPLeaseCoordinator) Release(ctx context.Context, tenantID, userID, botKey, actorRole, actorID, reason string) (mrdp.LeaseRecord, error) {
	m := c.machine(ctx, tenantID, userID, botKey)
	ev := m.Release(actorRole, actorID, reason)
	rec := m.Snapshot()
	if c.store != nil {
		if err := c.store.UpsertLease(ctx, rec, ev); err != nil {
			return rec, err
		}
	}
	return rec, nil
}
