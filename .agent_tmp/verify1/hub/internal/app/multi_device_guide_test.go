package app

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

// memorySystemSettings is an in-memory store.SystemSettingsRepository used by
// the one-time guide tests.
type memorySystemSettings struct {
	mu     sync.Mutex
	values map[string]string
	getErr error
	setErr error
}

func (m *memorySystemSettings) Get(_ context.Context, key string) (string, error) {
	if m.getErr != nil {
		return "", m.getErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.values[key], nil
}

func (m *memorySystemSettings) Set(_ context.Context, key, value string) error {
	if m.setErr != nil {
		return m.setErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.values == nil {
		m.values = map[string]string{}
	}
	m.values[key] = value
	return nil
}

func (m *memorySystemSettings) stored(key string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.values[key]
}

func TestMultiDeviceGuideClaimsOncePerUser(t *testing.T) {
	settings := &memorySystemSettings{}
	guide := newMultiDeviceGuideOnce(settings)
	ctx := context.Background()

	if !guide.claim(ctx, "tenant_a", "user-1") {
		t.Fatal("first claim must be admitted")
	}
	if guide.claim(ctx, "tenant_a", "user-1") {
		t.Fatal("second claim for the same user must be suppressed")
	}
	raw := settings.stored(multiDeviceGuideMarkerKey("tenant_a", "user-1"))
	var marker struct {
		SentAt string `json:"sent_at"`
	}
	if err := json.Unmarshal([]byte(raw), &marker); err != nil || marker.SentAt == "" {
		t.Fatalf("claim must persist a valid marker payload, got %q (err=%v)", raw, err)
	}
}

func TestMultiDeviceGuideClaimIsPerUserAndTenant(t *testing.T) {
	settings := &memorySystemSettings{}
	guide := newMultiDeviceGuideOnce(settings)
	ctx := context.Background()

	if !guide.claim(ctx, "tenant_a", "user-1") {
		t.Fatal("tenant_a/user-1 first claim must be admitted")
	}
	if !guide.claim(ctx, "tenant_b", "user-1") {
		t.Fatal("same user id in another tenant must be independent")
	}
	if !guide.claim(ctx, "tenant_a", "user-2") {
		t.Fatal("another user in the same tenant must be independent")
	}
	if guide.claim(ctx, "tenant_b", "user-1") {
		t.Fatal("already claimed tenant_b/user-1 must stay suppressed")
	}
}

func TestMultiDeviceGuideMarkerKey(t *testing.T) {
	cases := []struct {
		tenantID string
		userID   string
		want     string
	}{
		{"", "u", "multi_device_guide_sent:u"},
		{"tenant_default", "u", "multi_device_guide_sent:u"},
		{"tenant_a", "u", "tenant:tenant_a:multi_device_guide_sent:u"},
	}
	for _, tc := range cases {
		if got := multiDeviceGuideMarkerKey(tc.tenantID, tc.userID); got != tc.want {
			t.Fatalf("multiDeviceGuideMarkerKey(%q, %q) = %q, want %q", tc.tenantID, tc.userID, got, tc.want)
		}
	}
}

func TestMultiDeviceGuideClaimFailsClosedOnSettingsErrors(t *testing.T) {
	readErr := &memorySystemSettings{getErr: errors.New("db down")}
	if newMultiDeviceGuideOnce(readErr).claim(context.Background(), "tenant_a", "user-1") {
		t.Fatal("a failed marker read must suppress the send")
	}
	writeErr := &memorySystemSettings{setErr: errors.New("db full")}
	if newMultiDeviceGuideOnce(writeErr).claim(context.Background(), "tenant_a", "user-1") {
		t.Fatal("a failed marker write must suppress the send")
	}
	if newMultiDeviceGuideOnce(nil).claim(context.Background(), "tenant_a", "user-1") {
		t.Fatal("a missing settings store must suppress the send")
	}
}

func TestMultiDeviceGuideClaimRejectsEmptyUser(t *testing.T) {
	settings := &memorySystemSettings{}
	guide := newMultiDeviceGuideOnce(settings)
	if guide.claim(context.Background(), "tenant_a", "   ") {
		t.Fatal("empty user must not claim or persist a marker")
	}
	if len(settings.values) != 0 {
		t.Fatalf("empty user must not write a marker, got %#v", settings.values)
	}
}

func TestMultiDeviceGuideClaimIsConcurrencySafe(t *testing.T) {
	settings := &memorySystemSettings{}
	guide := newMultiDeviceGuideOnce(settings)
	var wg sync.WaitGroup
	var claimed atomic.Int32
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if guide.claim(context.Background(), "tenant_a", "user-1") {
				claimed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := claimed.Load(); got != 1 {
		t.Fatalf("concurrent claims = %d, want exactly 1", got)
	}
}
