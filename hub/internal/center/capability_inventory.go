package center

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// capabilityInventoryDigestKey carries a content digest of the Hub capability
// inventory. HubCenter uses it to detect an unchanged heartbeat without
// diffing the full email lists, while older HubCenter nodes ignore it and
// keep consuming the legacy full fields (double-write compatibility).
const capabilityInventoryDigestKey = "capabilities_digest"

// adminInventoryRevisionTracker issues an RFC3339 revision that only advances
// when the authoritative tenant-administrator inventory changes. HubCenter
// rejects heartbeats carrying an older revision; a revision derived from
// time.Now on every call made every heartbeat look like changed inventory.
type adminInventoryRevisionTracker struct {
	mu       sync.Mutex
	digest   string
	revision string
}

func (t *adminInventoryRevisionTracker) revisionFor(adminEmails map[string][]string) string {
	encoded, err := json.Marshal(adminEmails)
	if err != nil {
		encoded = []byte("{}")
	}
	sum := sha256.Sum256(encoded)
	digest := hex.EncodeToString(sum[:])

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.digest == digest && t.revision != "" {
		return t.revision
	}
	now := time.Now().UTC()
	revision := now.Format(time.RFC3339Nano)
	if previous, err := time.Parse(time.RFC3339Nano, t.revision); err == nil && !now.After(previous) {
		revision = previous.Add(time.Nanosecond).Format(time.RFC3339Nano)
	}
	t.digest = digest
	t.revision = revision
	return revision
}

func (t *adminInventoryRevisionTracker) current() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.revision == "" {
		t.revision = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return t.revision
}

func capabilityInventoryDigest(caps map[string]any) string {
	if len(caps) == 0 {
		return ""
	}
	without := make(map[string]any, len(caps))
	for key, value := range caps {
		if key == capabilityInventoryDigestKey {
			continue
		}
		without[key] = value
	}
	encoded, err := json.Marshal(without)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// tenantAdminEmailsByTenant loads the authoritative tenant-administrator
// inventory. The second result is false when the inventory could not be read;
// callers must not treat that as an empty authoritative inventory.
func (s *Service) tenantAdminEmailsByTenant(ctx context.Context) (map[string][]string, bool) {
	tenantAdminEmails := map[string][]string{}
	if s == nil || s.admins == nil {
		return tenantAdminEmails, false
	}
	admins, err := s.admins.ListAllTenantAdmins(ctx)
	if err != nil {
		return tenantAdminEmails, false
	}
	for _, admin := range admins {
		if admin == nil || !strings.EqualFold(strings.TrimSpace(admin.Scope), "tenant") {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(admin.Status), "active") {
			continue
		}
		tenantID := strings.TrimSpace(admin.TenantID)
		email := normalizeEmail(admin.Email)
		if tenantID == "" || email == "" {
			continue
		}
		tenantAdminEmails[tenantID] = appendUniqueSortedEmail(tenantAdminEmails[tenantID], email)
	}
	return tenantAdminEmails, true
}

// tokenBankAutoCounters exposes per-pass diagnostics for the automatic
// Token Bank loop. The loop can be disabled at any time by storing
// {"enabled":false} in the token_bank_auto_withdraw system setting (a manual
// admin switch does not change the default-on behavior of an empty document).
type tokenBankAutoCounters struct {
	passes        atomic.Uint64
	confirms      atomic.Uint64
	debits        atomic.Uint64
	registryLoads atomic.Uint64
}

func (s *Service) TokenBankAutoStats() map[string]uint64 {
	if s == nil {
		return nil
	}
	return map[string]uint64{
		"passes":         s.tokenBankAuto.passes.Load(),
		"confirms":       s.tokenBankAuto.confirms.Load(),
		"debits":         s.tokenBankAuto.debits.Load(),
		"registry_loads": s.tokenBankAuto.registryLoads.Load(),
	}
}
