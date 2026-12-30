package mesh

import (
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

// SoftEntry is one TTL-bounded in-memory routing/presence entry (never written to SQLite).
type SoftEntry struct {
	Namespace    string `json:"ns"`
	Key          string `json:"key"`
	OwnerNodeID  string `json:"owner_node_id"`
	Epoch        int64  `json:"epoch"`
	Payload      []byte `json:"payload,omitempty"`
	TTLMs        int64  `json:"ttl_ms"`
	Deleted      bool   `json:"deleted,omitempty"`
	ExpiresMono  int64  `json:"-"`
	LocalVersion int64  `json:"-"`
}

const (
	softDeleteTombstoneTTL = 15 * time.Second
	maxRemoteSoftTTLMs     = int64(10 * time.Minute / time.Millisecond)
	maxSoftEntries         = 100_000
)

// SoftStateStore is a generic, zero-disk, TTL-bounded soft-state mesh map.
// A single instance serves device presence, viewer subscriptions, worker load, etc.
// separated cleanly by Namespace.
type SoftStateStore struct {
	mu      sync.RWMutex
	clock   wire.Clock
	selfID  string
	version int64
	entries map[string]map[string]*SoftEntry // namespace -> key -> entry
}

// NewSoftStateStore constructs an in-memory SoftStateStore.
func NewSoftStateStore(selfNodeID string, clk wire.Clock) *SoftStateStore {
	if clk == nil {
		clk = wire.NewRealClock()
	}
	return &SoftStateStore{
		clock:   clk,
		selfID:  selfNodeID,
		entries: make(map[string]map[string]*SoftEntry),
	}
}

// SetLocal sets or refreshes a locally-owned soft-state entry with a TTL.
func (s *SoftStateStore) SetLocal(namespace, key string, epoch int64, payload []byte, ttl time.Duration) {
	if namespace == "" || key == "" {
		return
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	nowMono := s.clock.MonoMilli()
	cp := make([]byte, len(payload))
	copy(cp, payload)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.version++
	nsMap := s.entries[namespace]
	if nsMap == nil {
		nsMap = make(map[string]*SoftEntry)
		s.entries[namespace] = nsMap
	}
	if cur := nsMap[key]; cur != nil && nowMono < cur.ExpiresMono && epoch <= cur.Epoch {
		epoch = cur.Epoch + 1
	}
	nsMap[key] = &SoftEntry{
		Namespace:    namespace,
		Key:          key,
		OwnerNodeID:  s.selfID,
		Epoch:        epoch,
		Payload:      cp,
		TTLMs:        ttl.Milliseconds(),
		Deleted:      false,
		ExpiresMono:  nowMono + ttl.Milliseconds(),
		LocalVersion: s.version,
	}
}

// DeleteLocal marks a locally-owned key as deleted with a short-lived tombstone so peers
// immediately drop stale presence on the next gossip round instead of waiting for TTL expiry.
func (s *SoftStateStore) DeleteLocal(namespace, key string) {
	nowMono := s.clock.MonoMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	if nsMap := s.entries[namespace]; nsMap != nil {
		if cur := nsMap[key]; cur != nil && cur.OwnerNodeID == s.selfID && !cur.Deleted {
			s.version++
			tombTTL := softDeleteTombstoneTTL.Milliseconds()
			nsMap[key] = &SoftEntry{
				Namespace:    namespace,
				Key:          key,
				OwnerNodeID:  s.selfID,
				Epoch:        cur.Epoch + 1,
				TTLMs:        tombTTL,
				Deleted:      true,
				ExpiresMono:  nowMono + tombTTL,
				LocalVersion: s.version,
			}
		}
	}
}

// Get returns a non-expired, non-deleted entry for (namespace, key).
func (s *SoftStateStore) Get(namespace, key string) (SoftEntry, bool) {
	nowMono := s.clock.MonoMilli()
	s.mu.RLock()
	defer s.mu.RUnlock()
	nsMap := s.entries[namespace]
	if nsMap == nil {
		return SoftEntry{}, false
	}
	e := nsMap[key]
	if e == nil || e.Deleted || nowMono >= e.ExpiresMono {
		return SoftEntry{}, false
	}
	cp := *e
	if len(e.Payload) > 0 {
		cp.Payload = append([]byte(nil), e.Payload...)
	}
	return cp, true
}

// OwnerNode returns the node ID currently owning (namespace, key), or "" if absent/expired.
func (s *SoftStateStore) OwnerNode(namespace, key string) string {
	e, ok := s.Get(namespace, key)
	if !ok {
		return ""
	}
	return e.OwnerNodeID
}

// ExportLocal returns all live locally-owned entries (including short-lived deletion tombstones)
// for gossip sync to peers.
func (s *SoftStateStore) ExportLocal() []SoftEntry {
	nowMono := s.clock.MonoMilli()
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SoftEntry, 0)
	for _, nsMap := range s.entries {
		for _, e := range nsMap {
			if e.OwnerNodeID == s.selfID && nowMono < e.ExpiresMono {
				cp := *e
				cp.TTLMs = e.ExpiresMono - nowMono
				if len(e.Payload) > 0 {
					cp.Payload = append([]byte(nil), e.Payload...)
				}
				out = append(out, cp)
			}
		}
	}
	return out
}

// MergeRemote merges remote soft-state entries (and deletion tombstones) using monotonic
// Epoch comparison and local monotonic TTLs (immune to cross-machine clock skew).
func (s *SoftStateStore) MergeRemote(remoteEntries []SoftEntry) int {
	nowMono := s.clock.MonoMilli()
	merged := 0
	s.mu.Lock()
	defer s.mu.Unlock()

	totalEntries := 0
	for _, m := range s.entries {
		totalEntries += len(m)
	}

	for _, re := range remoteEntries {
		if re.Namespace == "" || re.Key == "" || re.OwnerNodeID == "" || re.OwnerNodeID == s.selfID {
			continue
		}
		if re.TTLMs <= 0 && !re.Deleted {
			continue
		}
		if re.TTLMs > maxRemoteSoftTTLMs {
			re.TTLMs = maxRemoteSoftTTLMs
		}
		nsMap := s.entries[re.Namespace]
		if nsMap == nil {
			if totalEntries >= maxSoftEntries {
				totalEntries -= s.sweepExpiredLocked(nowMono)
				if totalEntries >= maxSoftEntries {
					continue
				}
			}
			nsMap = make(map[string]*SoftEntry)
			s.entries[re.Namespace] = nsMap
		}
		cur := nsMap[re.Key]
		if cur != nil && nowMono < cur.ExpiresMono {
			// A live entry from another owner supersedes a local tombstone even under slight wall-clock skew.
			if !(cur.Deleted && !re.Deleted && cur.OwnerNodeID != re.OwnerNodeID) {
				if cur.Epoch > re.Epoch {
					continue
				}
				if cur.Epoch == re.Epoch && cur.OwnerNodeID > re.OwnerNodeID {
					continue
				}
			}
		}
		if re.Deleted {
			// Retain a short-lived tombstone both when clearing an existing entry from the sender
			// and when the tombstone arrives before a delayed older live packet from that sender,
			// while any live reconnect on another node (or higher epoch) supersedes immediately.
			if cur == nil || nowMono >= cur.ExpiresMono || cur.OwnerNodeID == re.OwnerNodeID {
				if cur == nil {
					if totalEntries >= maxSoftEntries {
						totalEntries -= s.sweepExpiredLocked(nowMono)
						if totalEntries >= maxSoftEntries {
							continue
						}
						nsMap = s.entries[re.Namespace]
						if nsMap == nil {
							nsMap = make(map[string]*SoftEntry)
							s.entries[re.Namespace] = nsMap
						}
					}
					totalEntries++
				}
				tombTTL := re.TTLMs
				if tombTTL <= 0 || tombTTL > softDeleteTombstoneTTL.Milliseconds() {
					tombTTL = softDeleteTombstoneTTL.Milliseconds()
				}
				nsMap[re.Key] = &SoftEntry{
					Namespace:   re.Namespace,
					Key:         re.Key,
					OwnerNodeID: re.OwnerNodeID,
					Epoch:       re.Epoch,
					TTLMs:       tombTTL,
					Deleted:     true,
					ExpiresMono: nowMono + tombTTL,
				}
				merged++
			}
			continue
		}
		if cur == nil {
			if totalEntries >= maxSoftEntries {
				totalEntries -= s.sweepExpiredLocked(nowMono)
				if totalEntries >= maxSoftEntries {
					continue
				}
				nsMap = s.entries[re.Namespace]
				if nsMap == nil {
					nsMap = make(map[string]*SoftEntry)
					s.entries[re.Namespace] = nsMap
				}
			}
			totalEntries++
		}
		cp := re
		cp.ExpiresMono = nowMono + re.TTLMs
		if len(re.Payload) > 0 {
			cp.Payload = append([]byte(nil), re.Payload...)
		}
		nsMap[re.Key] = &cp
		merged++
	}
	return merged
}

// SweepExpired removes expired entries to keep memory bounded.
func (s *SoftStateStore) SweepExpired() int {
	nowMono := s.clock.MonoMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweepExpiredLocked(nowMono)
}

func (s *SoftStateStore) sweepExpiredLocked(nowMono int64) int {
	removed := 0
	for ns, nsMap := range s.entries {
		for k, e := range nsMap {
			if nowMono >= e.ExpiresMono {
				delete(nsMap, k)
				removed++
			}
		}
		if len(nsMap) == 0 {
			delete(s.entries, ns)
		}
	}
	return removed
}
