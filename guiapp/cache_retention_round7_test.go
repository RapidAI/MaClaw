package guiapp

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestMemoryRetractionsByOwnerDropsExpiredEntries(t *testing.T) {
	h := &IMMessageHandler{}
	expiredAt := time.Now().Add(-time.Hour)
	const (
		ownerExpired = "desktop-user:expired"
		ownerActive  = "desktop-user:active"
	)

	// Admitting an already-expired edit must not leave a typed-nil entry in
	// the owner map.
	h.admitMemoryRetractionsForOwner(ownerExpired, []agent.MemoryRetractionItem{{
		Kind:       "deleted",
		Content:    "expired retraction admitted late",
		AdmittedAt: expiredAt,
	}})
	if _, ok := h.memoryRetractionsByOwner.Load(ownerExpired); ok {
		t.Fatal("expired owner retraction was retained after admit")
	}

	// A stale entry stored before the fix (or left behind by an earlier
	// admission) is swept when another owner loads its retractions, while a
	// live owner entry stays readable.
	h.memoryRetractionsByOwner.Store(ownerExpired, &agent.MemoryRetraction{Items: []agent.MemoryRetractionItem{{
		Kind:       "deleted",
		Content:    "stale owner entry",
		AdmittedAt: expiredAt,
	}}})
	h.memoryRetractionsByOwner.Store(ownerActive, &agent.MemoryRetraction{Items: []agent.MemoryRetractionItem{{
		Kind:       "deleted",
		Content:    "active owner entry",
		AdmittedAt: time.Now(),
	}}})
	got := h.LoadMemoryRetractionsForUser(ownerActive)
	if got == nil || len(got.Items) != 1 || got.Items[0].Content != "active owner entry" {
		t.Fatalf("active owner retraction = %#v", got)
	}
	if _, ok := h.memoryRetractionsByOwner.Load(ownerExpired); ok {
		t.Fatal("sweep did not drop the expired owner entry")
	}
	if _, ok := h.memoryRetractionsByOwner.Load(ownerActive); !ok {
		t.Fatal("sweep dropped the live owner entry")
	}

	// Loading the expired owner directly also deletes the entry rather than
	// storing a typed nil back into the map.
	h.memoryRetractionsByOwner.Store(ownerExpired, &agent.MemoryRetraction{Items: []agent.MemoryRetractionItem{{
		Kind:       "deleted",
		Content:    "direct expired entry",
		AdmittedAt: expiredAt,
	}}})
	if got := h.LoadMemoryRetractionsForUser(ownerExpired); got != nil {
		t.Fatalf("expired owner retraction = %#v", got)
	}
	if _, ok := h.memoryRetractionsByOwner.Load(ownerExpired); ok {
		t.Fatal("expired owner entry remained after load")
	}
}
