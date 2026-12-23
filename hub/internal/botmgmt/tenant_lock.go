package botmgmt

import (
	"hash/fnv"
	"sync"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const tenantLockShardCount = 256

// tenantLocker provides per-tenant sharded read-write locks so mutations in one
// tenant never serialize unrelated tenants on a single global mutex.
//
// Lock ordering invariant: when both a tenant shard lock and Service.mu are
// needed, always acquire the tenant shard lock BEFORE Service.mu.
type tenantLocker struct {
	shards [tenantLockShardCount]sync.RWMutex
}

func (l *tenantLocker) shard(tenantID string) *sync.RWMutex {
	id := store.NormalizeTenantID(tenantID)
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return &l.shards[h.Sum32()%tenantLockShardCount]
}

func (l *tenantLocker) Lock(tenantID string) {
	l.shard(tenantID).Lock()
}

func (l *tenantLocker) Unlock(tenantID string) {
	l.shard(tenantID).Unlock()
}

func (l *tenantLocker) RLock(tenantID string) {
	l.shard(tenantID).RLock()
}

func (l *tenantLocker) RUnlock(tenantID string) {
	l.shard(tenantID).RUnlock()
}

func (s *Service) lockTenant(tenantID string) {
	if s == nil {
		return
	}
	s.tenantLocks.Lock(tenantID)
}

func (s *Service) unlockTenant(tenantID string) {
	if s == nil {
		return
	}
	s.tenantLocks.Unlock(tenantID)
}

func (s *Service) rlockTenant(tenantID string) {
	if s == nil {
		return
	}
	s.tenantLocks.RLock(tenantID)
}

func (s *Service) runlockTenant(tenantID string) {
	if s == nil {
		return
	}
	s.tenantLocks.RUnlock(tenantID)
}
