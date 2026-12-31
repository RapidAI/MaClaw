package desktopd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestMRDPLeaseHTTPRoutes(t *testing.T) {
	store, err := OpenMRDPStore(filepath.Join(t.TempDir(), "http-lease.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var synced []mrdp.LeaseRecord
	svc := &Service{
		MRDPLeases: NewMRDPLeaseCoordinator(store),
		MRDPLeaseSyncFunc: func(_ context.Context, rec mrdp.LeaseRecord) {
			synced = append(synced, rec)
		},
	}
	mux := http.NewServeMux()
	authOK := func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer tok" }
	registerMRDPLeaseRoutes(mux, svc, authOK)

	// Unauthenticated request rejected.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/mrdp/lease?tenant_id=t1&user_id=alice", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}

	// Human takeover succeeds.
	body, _ := json.Marshal(map[string]any{
		"action":    "takeover",
		"tenant_id": "t1",
		"user_id":   "alice",
		"bot_key":   "bot-1",
		"actor_id":  "alice",
		"ttl_sec":   60,
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/mrdp/lease", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 takeover, got %d body=%s", w2.Code, w2.Body.String())
	}

	// Bot claim while human holds takeover returns 409 Conflict.
	claimBody, _ := json.Marshal(map[string]any{
		"action":    "claim_bot",
		"tenant_id": "t1",
		"user_id":   "alice",
		"bot_key":   "bot-1",
		"bot_id":    "bot-1",
	})
	req3 := httptest.NewRequest(http.MethodPost, "/v1/mrdp/lease", bytes.NewReader(claimBody))
	req3.Header.Set("Authorization", "Bearer tok")
	w3 := httptest.NewRecorder()
	mux.ServeHTTP(w3, req3)
	if w3.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got %d body=%s", w3.Code, w3.Body.String())
	}

	// Handback transitions to bot_active.
	hbBody, _ := json.Marshal(map[string]any{
		"action":    "handback",
		"tenant_id": "t1",
		"user_id":   "alice",
		"bot_key":   "bot-1",
		"actor_id":  "alice",
		"bot_id":    "bot-1",
	})
	req4 := httptest.NewRequest(http.MethodPost, "/v1/mrdp/lease", bytes.NewReader(hbBody))
	req4.Header.Set("Authorization", "Bearer tok")
	w4 := httptest.NewRecorder()
	mux.ServeHTTP(w4, req4)
	if w4.Code != http.StatusOK {
		t.Fatalf("expected 200 handback, got %d body=%s", w4.Code, w4.Body.String())
	}
	var got mrdp.LeaseRecord
	if err := json.Unmarshal(w4.Body.Bytes(), &got); err != nil || got.State != mrdp.LeaseBotActive {
		t.Fatalf("unexpected handback state: %+v err=%v", got, err)
	}
	if len(synced) != 2 || synced[0].State != mrdp.LeaseHumanTakeover || synced[1].State != mrdp.LeaseBotActive {
		t.Fatalf("expected lease sync callbacks for takeover and handback, got %+v", synced)
	}
}
