package hubs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
)

// InventoryShardedCapabilityKey marks a slim heartbeat whose full inventory
// lists were uploaded through the chunked inventory endpoint instead of the
// 64KiB heartbeat body. HubCenter merges the preserved inventory keys back
// from the stored full capabilities before comparing/storing the heartbeat.
const InventoryShardedCapabilityKey = "inventory_sharded"

// Heartbeat response fields through which HubCenter advertises digest-only
// support and asks the Hub to resend the full inventory. A digest-only
// heartbeat carries the top-level `inventory_digest_only: true` request field
// (HeartbeatHubUpdate.InventoryDigestOnly) instead of a capability marker, so
// older HubCenter nodes ignore it and never persist an unknown key into the
// stored capabilities.
const (
	HeartbeatResponseInventoryDigestSupportedKey = "inventory_digest_supported"
	HeartbeatResponseInventoryResendRequiredKey  = "inventory_resend_required"
)

// inventoryHeavyCapabilityKeys are the email-list keys omitted from a slim
// heartbeat and restored from the inventory upload.
var inventoryHeavyCapabilityKeys = []string{
	"user_emails",
	"tenant_user_emails",
	"tenant_admin_emails",
}

// CapabilityInventoryDigest returns the same content digest the Hub attaches
// to capabilities (sha256 of the canonical JSON without the digest key).
func CapabilityInventoryDigest(caps map[string]any) string {
	if len(caps) == 0 {
		return ""
	}
	without := make(map[string]any, len(caps))
	for key, value := range caps {
		if key == "capabilities_digest" {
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

// ApplyHubInventory applies a complete sharded capability inventory uploaded
// by a Hub. It authenticates the Hub again under the inventory lock, validates
// the content digest, preserves the tenant-admin revision guard, stores the
// full capabilities (so later slim heartbeats compare unchanged) and runs the
// same inventory reconciliation as a legacy full-capabilities heartbeat.
func (s *Service) ApplyHubInventory(ctx context.Context, hubID, rawSecret, digest string, capabilities map[string]any) error {
	hubID = strings.TrimSpace(hubID)
	digest = strings.TrimSpace(digest)
	if hubID == "" || rawSecret == "" || len(capabilities) == 0 {
		return ErrHubUnauthorized
	}
	if digest == "" || CapabilityInventoryDigest(capabilities) != digest {
		return fmt.Errorf("hub inventory digest mismatch")
	}
	s.tenantAdminInventoryMu.Lock()
	defer s.tenantAdminInventoryMu.Unlock()
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return err
	}
	if hub == nil {
		if s.sync != nil {
			return ErrHubNotReadyOnNode
		}
		return ErrHubUnauthorized
	}
	if hub.HubSecretHash != hashToken(rawSecret) {
		return ErrHubUnauthorized
	}
	if hub.Status == "pending_confirmation" {
		return ErrHubPendingConfirmation
	}
	if hub.IsDisabled || hub.Status == "disabled" {
		return ErrHubDisabled
	}

	existingCaps := hubCapabilities(hub)
	incoming := make(map[string]any, len(capabilities))
	for key, value := range capabilities {
		if key == InventoryShardedCapabilityKey {
			continue
		}
		incoming[key] = value
	}
	applyTenantAdminInventory := shouldApplyTenantAdminInventory(existingCaps, incoming)
	if !applyTenantAdminInventory {
		preserveTenantAdminInventoryCapabilities(incoming, existingCaps)
	}
	encoded, err := json.Marshal(incoming)
	if err != nil {
		return err
	}
	if string(encoded) == hub.CapabilitiesJSON {
		return nil
	}
	now := time.Now()
	hub.CapabilitiesJSON = string(encoded)
	hub.UpdatedAt = now
	if err := s.updateHubRegistration(ctx, hub); err != nil {
		return err
	}
	s.recordHubInstance(ctx, hub)
	if applyTenantAdminInventory {
		return s.syncHubUserInventoriesFromCapabilities(ctx, hub.ID, incoming, now)
	}
	return s.syncHubTenantUserEmailInventory(ctx, hub.ID, tenantUserEmailCapabilityMap(incoming), now)
}

type digestOnlyOutcome int

const (
	digestOnlyFallback digestOnlyOutcome = iota
	digestOnlyUnchanged
	digestOnlyResend
)

type storedCapabilitiesSlim struct {
	values       map[string]any
	heavyPresent map[string]bool
}

// skippedCapabilityValue discards a heavy inventory value during the token
// walk. encoding/json still scans and validates the whole value before calling
// UnmarshalJSON, and the offered slice points into the decoder buffer, so the
// raw JSON text is not copied into a per-heartbeat buffer.
type skippedCapabilityValue struct{}

func (*skippedCapabilityValue) UnmarshalJSON([]byte) error { return nil }

func isInventoryHeavyCapabilityKey(key string) bool {
	for _, candidate := range inventoryHeavyCapabilityKeys {
		if key == candidate {
			return true
		}
	}
	return false
}

// parseStoredCapabilitiesSlim decodes only the non-inventory keys of a stored
// capabilities JSON document. The heavy inventory lists (user_emails,
// tenant_user_emails, tenant_admin_emails) are skipped without decoding their
// elements; only their presence is recorded. A malformed document returns
// ok=false so the caller falls back to the full decode path and preserves its
// exact behavior.
func parseStoredCapabilitiesSlim(raw string) (storedCapabilitiesSlim, bool) {
	out := storedCapabilitiesSlim{values: map[string]any{}, heavyPresent: map[string]bool{}}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return out, false
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return out, false
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return out, false
	}
	var skipped skippedCapabilityValue
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return out, false
		}
		key, ok := keyTok.(string)
		if !ok {
			return out, false
		}
		if isInventoryHeavyCapabilityKey(key) {
			// Validate and skip the whole value without decoding thousands
			// of email strings or copying the raw value into a buffer.
			if err := dec.Decode(&skipped); err != nil {
				return out, false
			}
			out.heavyPresent[key] = true
			continue
		}
		var value any
		if err := dec.Decode(&value); err != nil {
			return out, false
		}
		out.values[key] = value
	}
	if _, err := dec.Token(); err != nil {
		return out, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return out, false
	}
	return out, true
}

// tryApplyDigestOnlyCapabilities handles a digest-only slim heartbeat without
// decoding the stored heavy inventory lists. It returns:
//   - digestOnlyUnchanged: the merged slim payload is semantically identical
//     to the stored row, so the stored JSON string is kept. plan.capabilities
//     intentionally stays nil: an unchanged row never runs inventory
//     reconciliation;
//   - digestOnlyResend: the stored row cannot confirm the digest/inventory,
//     so the row is left untouched and the Hub is asked to resend;
//   - digestOnlyFallback: the full decode path must run (incoming payload
//     carries heavy lists, the stored JSON is malformed, or the non-heavy
//     fields/derived corporate/admin fields differ from the stored row).
func tryApplyDigestOnlyCapabilities(storedJSON string, incoming map[string]any, corporateEmailDomains []string, corporateEmailDomain string, plan *heartbeatUpdatePlan) digestOnlyOutcome {
	for _, key := range inventoryHeavyCapabilityKeys {
		if _, ok := incoming[key]; ok {
			return digestOnlyFallback
		}
	}
	stored, ok := parseStoredCapabilitiesSlim(storedJSON)
	if !ok {
		return digestOnlyFallback
	}
	incomingDigest, _ := incoming["capabilities_digest"].(string)
	incomingDigest = strings.TrimSpace(incomingDigest)
	storedDigest, _ := stored.values["capabilities_digest"].(string)
	hasInventory := stored.heavyPresent["user_emails"] || stored.heavyPresent["tenant_user_emails"]
	if incomingDigest == "" || strings.TrimSpace(storedDigest) != incomingDigest || !hasInventory {
		plan.skipInventorySync = true
		plan.inventoryResendRequired = true
		// The stored JSON is left untouched on a resend, so its already
		// parsed non-inventory view can feed route maintenance.
		plan.capabilitiesForDomains = stored.values
		return digestOnlyResend
	}
	merged := make(map[string]any, len(incoming)+4)
	for key, value := range incoming {
		if key == InventoryShardedCapabilityKey {
			continue
		}
		merged[key] = value
	}
	// Keep the count/revision keys aligned with the restored lists exactly as
	// mergeShardedHeartbeatCapabilities does.
	for _, key := range []string{"user_count", "tenant_user_counts", "tenant_admin_counts", "tenant_admin_inventory_revision"} {
		if _, ok := merged[key]; !ok {
			if value, ok := stored.values[key]; ok {
				merged[key] = value
			}
		}
	}
	capabilities := capabilitiesWithCorporateEmailDomains(merged, corporateEmailDomains, corporateEmailDomain)
	applyTenantAdminInventory := true
	if stored.heavyPresent["tenant_admin_emails"] {
		applyTenantAdminInventory = shouldApplyTenantAdminInventoryRevision(stored.values, normalizeTenantAdminInventoryRevision(capabilities["tenant_admin_inventory_revision"]))
	}
	if !applyTenantAdminInventory {
		// The heavy tenant_admin_emails list is identical to the stored row by
		// construction (it is never decoded here); only the non-heavy keys
		// need the same preservation as preserveTenantAdminInventoryCapabilities.
		for _, key := range []string{"tenant_admin_counts", "tenant_admin_inventory_revision"} {
			if value, ok := stored.values[key]; ok {
				capabilities[key] = value
			} else {
				delete(capabilities, key)
			}
		}
	}
	if !capabilitiesJSONEqual(stored.values, capabilities) {
		return digestOnlyFallback
	}
	plan.applyTenantAdminInventory = applyTenantAdminInventory
	// The stored JSON is preserved unchanged; hand route maintenance the
	// non-inventory view parsed here so it does not parse the row again.
	plan.capabilitiesForDomains = stored.values
	return digestOnlyUnchanged
}

func hasStoredInventoryCapabilities(caps map[string]any) bool {
	for _, key := range []string{"user_emails", "tenant_user_emails"} {
		if _, ok := caps[key]; ok {
			return true
		}
	}
	return false
}

// digestOnlyInventoryMatches reports whether the stored row holds the full
// inventory the incoming digest-only slim heartbeat refers to. HubCenter
// mutates stored capabilities after the Hub computed its digest (corporate
// email domains, tenant-admin revision guard) so it cannot recompute the
// digest; it requires the digest the Hub reported last time to be identical
// and the stored row to still carry the heavy inventory lists.
func digestOnlyInventoryMatches(existing, incoming map[string]any) bool {
	incomingDigest, _ := incoming["capabilities_digest"].(string)
	incomingDigest = strings.TrimSpace(incomingDigest)
	if incomingDigest == "" {
		return false
	}
	storedDigest, _ := existing["capabilities_digest"].(string)
	if strings.TrimSpace(storedDigest) != incomingDigest {
		return false
	}
	return hasStoredInventoryCapabilities(existing)
}

// mergeShardedHeartbeatCapabilities restores the heavy inventory lists from
// the stored full capabilities when a slim heartbeat arrives. The second
// result is false when the stored row has no inventory to restore (the
// upload has not landed yet), in which case callers must skip inventory
// reconciliation instead of treating missing lists as an empty inventory.
func mergeShardedHeartbeatCapabilities(incoming, existing map[string]any) (map[string]any, bool) {
	merged := make(map[string]any, len(incoming)+len(inventoryHeavyCapabilityKeys))
	hasExistingInventory := hasStoredInventoryCapabilities(existing)
	for key, value := range incoming {
		if key == InventoryShardedCapabilityKey {
			continue
		}
		merged[key] = value
	}
	for _, key := range inventoryHeavyCapabilityKeys {
		if value, ok := existing[key]; ok {
			merged[key] = value
		}
	}
	// Also keep the matching count/revision keys aligned with the restored
	// lists when the slim heartbeat did not carry them.
	for _, key := range []string{"user_count", "tenant_user_counts", "tenant_admin_counts", "tenant_admin_inventory_revision"} {
		if _, ok := merged[key]; !ok {
			if value, ok := existing[key]; ok {
				merged[key] = value
			}
		}
	}
	return merged, hasExistingInventory
}

// capabilitiesJSONEqual reports whether two decoded capability maps carry the
// same JSON content. The heartbeat path uses it to keep the stored
// CapabilitiesJSON string instead of re-encoding an unchanged (potentially
// large) inventory on every heartbeat. Unrecognized types return false so the
// caller falls back to encoding.
func capabilitiesJSONEqual(left, right map[string]any) bool {
	if len(left) != len(right) {
		return false
	}
	for key, leftValue := range left {
		rightValue, ok := right[key]
		if !ok || !jsonValueEqual(leftValue, rightValue) {
			return false
		}
	}
	return true
}

func jsonValueEqual(left, right any) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	switch lv := left.(type) {
	case string:
		rv, ok := right.(string)
		return ok && lv == rv
	case bool:
		rv, ok := right.(bool)
		return ok && lv == rv
	case []any:
		switch rv := right.(type) {
		case []any:
			if len(lv) != len(rv) {
				return false
			}
			if len(lv) > 0 && &lv[0] == &rv[0] {
				// The sharded/digest-only merge restores the stored heavy
				// lists by reference: identical slices are equal without
				// walking a potentially large inventory list.
				return true
			}
			for i := range lv {
				if !jsonValueEqual(lv[i], rv[i]) {
					return false
				}
			}
			return true
		case []string:
			if len(lv) != len(rv) {
				return false
			}
			for i := range lv {
				item, ok := lv[i].(string)
				if !ok || item != rv[i] {
					return false
				}
			}
			return true
		default:
			return false
		}
	case []string:
		switch rv := right.(type) {
		case []string:
			if len(lv) != len(rv) {
				return false
			}
			if len(lv) > 0 && &lv[0] == &rv[0] {
				return true
			}
			for i := range lv {
				if lv[i] != rv[i] {
					return false
				}
			}
			return true
		case []any:
			if len(lv) != len(rv) {
				return false
			}
			for i := range lv {
				item, ok := rv[i].(string)
				if !ok || lv[i] != item {
					return false
				}
			}
			return true
		default:
			return false
		}
	case map[string]any:
		rv, ok := right.(map[string]any)
		return ok && capabilitiesJSONEqual(lv, rv)
	}
	if leftInt, ok := jsonIntegerValue(left); ok {
		if rightInt, ok := jsonIntegerValue(right); ok {
			return leftInt == rightInt
		}
		if rightFloat, ok := jsonFloatValue(right); ok {
			const maxExactInteger = 1 << 53
			if leftInt > maxExactInteger || leftInt < -maxExactInteger {
				return false
			}
			return float64(leftInt) == rightFloat
		}
		return false
	}
	if leftFloat, ok := jsonFloatValue(left); ok {
		if rightFloat, ok := jsonFloatValue(right); ok {
			return leftFloat == rightFloat
		}
		if rightInt, ok := jsonIntegerValue(right); ok {
			const maxExactInteger = 1 << 53
			if rightInt > maxExactInteger || rightInt < -maxExactInteger {
				return false
			}
			return leftFloat == float64(rightInt)
		}
	}
	return false
}

func jsonIntegerValue(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int8:
		return int64(v), true
	case int16:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case uint:
		if uint64(v) > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case uint8:
		return int64(v), true
	case uint16:
		return int64(v), true
	case uint32:
		return int64(v), true
	case uint64:
		if v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	default:
		return 0, false
	}
}

func jsonFloatValue(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	default:
		return 0, false
	}
}
