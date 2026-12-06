package app

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// multiDeviceGuideMarkerPrefix prefixes the system-settings key that records
// the one-time multi-device online guide. The key carries the tenant prefix
// used by other tenant-scoped settings (see botmgmt's per-user journal) so a
// tenant merge copies the marker with the rest of the tenant's state.
const multiDeviceGuideMarkerPrefix = "multi_device_guide_sent:"

// multiDeviceGuideClaimMu serializes the read-then-mark claim. MarkOnline can
// run the hook from two machines that both observe two online devices at the
// same moment; without the lock both would see "unset" and both would send.
var multiDeviceGuideClaimMu sync.Mutex

// multiDeviceGuideOnce caps the multi-device guide at one send per user for
// the lifetime of the deployment. The marker lives in system settings so it
// survives Hub restarts. The claim is recorded before the send: never
// repeating matters more than this hint, so a failed delivery is not retried
// on the next login either.
type multiDeviceGuideOnce struct {
	settings store.SystemSettingsRepository
}

func newMultiDeviceGuideOnce(settings store.SystemSettingsRepository) *multiDeviceGuideOnce {
	return &multiDeviceGuideOnce{settings: settings}
}

// claim reports whether the guide should be sent to this user and durably
// records the claim before returning true. A settings read or write failure
// suppresses the send: an unreadable marker must not become repeated sends.
func (g *multiDeviceGuideOnce) claim(ctx context.Context, tenantID, userID string) bool {
	if g == nil || g.settings == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	key := multiDeviceGuideMarkerKey(tenantID, userID)
	multiDeviceGuideClaimMu.Lock()
	defer multiDeviceGuideClaimMu.Unlock()
	existing, err := g.settings.Get(ctx, key)
	if err != nil {
		log.Printf("[bootstrap] multi-device guide marker read failed for user=%s: %v", userID, err)
		return false
	}
	if strings.TrimSpace(existing) != "" {
		return false
	}
	payload := fmt.Sprintf(`{"sent_at":%q}`, time.Now().UTC().Format(time.RFC3339))
	if err := g.settings.Set(ctx, key, payload); err != nil {
		log.Printf("[bootstrap] multi-device guide marker write failed for user=%s: %v", userID, err)
		return false
	}
	return true
}

// multiDeviceGuideMarkerKey keeps the tenant prefix first, matching the
// tenant-scoped settings keys that tenant merges rewrite.
func multiDeviceGuideMarkerKey(tenantID, userID string) string {
	tenantID = store.NormalizeTenantID(tenantID)
	key := multiDeviceGuideMarkerPrefix + userID
	if tenantID == store.DefaultTenantID {
		return key
	}
	return "tenant:" + tenantID + ":" + key
}
