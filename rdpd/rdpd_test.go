package rdpd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestWorkerObserveRedactsPasswords(t *testing.T) {
	fb := NewFakeBackend(1280, 720)
	fb.Nodes = []mrdp.UINode{
		{Handle: "p1", Role: "textbox", InputType: "password", Value: "top-secret"},
		{Handle: "t1", Role: "textbox", InputType: "text", Value: "public"},
	}
	wk := NewDisplayWorker(DisplayContext{DisplayID: ":10", ExecutorID: "ctr-1", InitialWidth: 1280, InitialHeight: 720}, fb, fb, fb)
	obs := wk.Observe(context.Background(), mrdp.ObserveRequest{IncludeWindows: true, IncludeA11y: true, ScreenshotMode: "full"})
	if obs.ExecutorID != "ctr-1" || len(obs.ImagePNG) == 0 {
		t.Fatalf("unexpected observe response: %+v", obs)
	}
	if obs.UINodes[0].Value != "" || !obs.UINodes[0].Redacted || obs.UINodes[1].Value != "public" {
		t.Fatalf("password redaction failed: %+v", obs.UINodes)
	}
}

func TestWorkerActAndSettleIdempotentAndBlinkFilter(t *testing.T) {
	fb := NewFakeBackend(1000, 1000)
	wk := NewDisplayWorker(DisplayContext{DisplayID: ":10", ExecutorID: "ctr-1", InitialWidth: 1000, InitialHeight: 1000}, fb, fb, fb)

	// Tiny cursor blink (2x10 = 20 / 1,000,000) must be ignored.
	fb.EmitDirty(mrdp.Rect{X: 10, Y: 10, W: 2, H: 10})
	req := mrdp.ActAndSettleRequest{
		IdempotencyKey: "call-1",
		Actions:        []mrdp.BotAction{{Kind: "click", X: 0.5, Y: 0.5}},
		SettlePolicy:   mrdp.SettlePolicy{QuietMS: 20, MaxWaitMS: 200, MinDirtyAreaRatio: 0.002},
	}
	resp1 := wk.ActAndSettle(context.Background(), req)
	if !resp1.Settled || resp1.SettleReason != mrdp.SettleNoChange || len(fb.Executed) != 1 {
		t.Fatalf("unexpected first ActAndSettle: %+v executed=%d", resp1, len(fb.Executed))
	}
	// Replay must NOT click a second time.
	resp2 := wk.ActAndSettle(context.Background(), req)
	if !resp2.Replayed || len(fb.Executed) != 1 {
		t.Fatalf("idempotency failed: resp2=%+v executed=%d", resp2, len(fb.Executed))
	}
	// Precondition epoch mismatch must fail closed.
	resp3 := wk.ActAndSettle(context.Background(), mrdp.ActAndSettleRequest{
		IdempotencyKey: "call-2",
		Precondition:   &mrdp.Precondition{DisplayEpoch: 999},
	})
	if resp3.ErrorCode != mrdp.ErrPreconditionFailed {
		t.Fatalf("expected precondition failure, got %+v", resp3)
	}
	// Human takeover must block Bot execution.
	wk.SyncLease(mrdp.LeaseHumanTakeover, "alice")
	resp4 := wk.ActAndSettle(context.Background(), mrdp.ActAndSettleRequest{IdempotencyKey: "call-3"})
	if resp4.ErrorCode != mrdp.ErrLeaseHeldByHuman {
		t.Fatalf("expected lease held by human, got %+v", resp4)
	}
}

func TestServerAuthAndObserveEndpoint(t *testing.T) {
	fb := NewFakeBackend(1280, 720)
	wk := NewDisplayWorker(DisplayContext{DisplayID: ":10", ExecutorID: "ctr-1", InitialWidth: 1280, InitialHeight: 720}, fb, fb, fb)
	srv := NewServer("secret-token", "test", "ctr-1", nil)
	srv.RegisterWorker(":10", wk)
	h := srv.Handler()

	// Unauthorized request rejected.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}

	// Authorized observe request succeeds.
	body, _ := json.Marshal(map[string]any{
		"display_id": ":10",
		"request":    mrdp.ObserveRequest{IncludeWindows: true, ScreenshotMode: "full"},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/mrdp/observe", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret-token")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w2.Code, w2.Body.String())
	}
}

func TestServerRejectsEmptyToken(t *testing.T) {
	srv := NewServer("", "test", "ctr-1", nil)
	h := srv.Handler()

	// Missing Authorization header must be rejected.
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without header, got %d", w1.Code)
	}

	// Empty Bearer token must also be rejected.
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Authorization", "Bearer ")
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for empty bearer token, got %d", w2.Code)
	}
}
