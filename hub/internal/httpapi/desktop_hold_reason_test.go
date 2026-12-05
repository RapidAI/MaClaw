package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// A hold that names the reason answers the very first watch with it. The
// person must not have to wait for the run reply to learn that this is a
// payment step (2026-12-05: a payment handoff read as "stuck" for nine
// seconds before the reason arrived).
func TestDesktopHoldCarriesTheAttentionReasonIntoTheFirstWatch(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "desktop-token")
	mem := &botSettingsMem{}
	mem.value = `{"bots":[{"id":"bot_alice","name":"duty","instance_id":"inst_alice","owner_user_id":"alice"}],"grants":[{"id":"g1","scope":"user","target_id":"alice"}]}`
	svc := botmgmt.NewService(mem)
	svc.NoteDesktopView("tenant-a", "alice", "http://dockerd.example:6081/vnc.html?autoconnect=1")
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/desktop-services/hold", PostDesktopHoldHandler(svc))
	mux.HandleFunc("GET /api/v1/bots/{id}/desktop", GetBotDesktopHandler(svc, gateRefreshAuth()))

	hold := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/hold", strings.NewReader(`{"tenant_id":"tenant-a","user_id":"alice","instance_id":"inst_alice","attention_reason":"payment_confirm"}`))
	hold.Header.Set("Authorization", "Bearer desktop-token")
	holdRec := httptest.NewRecorder()
	mux.ServeHTTP(holdRec, hold)
	if holdRec.Code != http.StatusOK {
		t.Fatalf("hold status=%d body=%s", holdRec.Code, holdRec.Body.String())
	}

	watch := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_alice/desktop", nil)
	watch.Header.Set("Authorization", "Bearer viewer-token")
	watchRec := httptest.NewRecorder()
	mux.ServeHTTP(watchRec, watch)
	if watchRec.Code != http.StatusOK {
		t.Fatalf("watch status=%d body=%s", watchRec.Code, watchRec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(watchRec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["user_control"] != true {
		t.Fatalf("the hold did not give the person the keyboard: %v", body)
	}
	if body["attention_reason"] != "payment_confirm" {
		t.Fatalf("the first watch came back without the reason: %v", body)
	}
}
