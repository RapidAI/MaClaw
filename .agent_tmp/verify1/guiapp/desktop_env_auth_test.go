package guiapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// desktopEnvAuthService is a desktop environment service with a signed-in
// account and a short authorization wait.
func desktopEnvAuthService(t *testing.T) (*App, *desktopEnvService) {
	t.Helper()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	if svc == nil {
		t.Fatal("desktop environment service is unavailable")
	}
	previous := desktopEnvAuthWait
	desktopEnvAuthWait = 5 * time.Second
	t.Cleanup(func() { desktopEnvAuthWait = previous })
	return app, svc
}

// desktopEnvAuthCtl sends one control request in the background and hands
// the recorded answer back. The bot waits for the person, so the call
// cannot run on the test goroutine.
func desktopEnvAuthCtl(svc *desktopEnvService, request map[string]any) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		raw, err := json.Marshal(map[string]any{"request": request})
		if err != nil {
			done <- httptest.NewRecorder()
			return
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/desktops/ctl", strings.NewReader(string(raw)))
		rec := httptest.NewRecorder()
		svc.handleCtl(rec, req)
		done <- rec
	}()
	return done
}

// desktopEnvAuthAnswer decodes one control answer.
func desktopEnvAuthAnswer(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("ctl status %d body %s", rec.Code, rec.Body.String())
	}
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("ctl answer %q: %v", rec.Body.String(), err)
	}
	return out
}

// desktopEnvAuthWaitForRequest waits until the person can see the request.
func desktopEnvAuthWaitForRequest(t *testing.T, svc *desktopEnvService) DesktopEnvStatus {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap := svc.snapshot()
		if snap.AuthRequired {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("no authorization request reached the panel: %+v", snap)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDesktopEnvAuthRequestWaitsForThePerson(t *testing.T) {
	app, svc := desktopEnvAuthService(t)
	done := desktopEnvAuthCtl(svc, map[string]any{
		"op":     desktop.CtlAuthRequired,
		"bot_id": "bot-1",
		"title":  "Install the driver",
		"reason": "the installer needs an administrator password",
	})
	snap := desktopEnvAuthWaitForRequest(t, svc)
	if snap.AuthRequestID == "" || snap.AuthReason == "" {
		t.Fatalf("the panel has nothing to show: %+v", snap)
	}
	if snap.AuthTitle != "Install the driver" {
		t.Fatalf("auth title = %q", snap.AuthTitle)
	}
	status, err := app.ResolveDesktopEnvAuth(snap.AuthRequestID, true)
	if err != nil {
		t.Fatal(err)
	}
	if status.AuthRequired {
		t.Fatalf("the answered request is still open: %+v", status)
	}
	out := desktopEnvAuthAnswer(t, <-done)
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("the bot was not told the answer: %+v", out)
	}
	if granted, _ := out["authorized"].(bool); !granted {
		t.Fatalf("the answer was not carried back: %+v", out)
	}
	if id, _ := out["request_id"].(string); id != snap.AuthRequestID {
		t.Fatalf("request id = %q, want %q", id, snap.AuthRequestID)
	}
}

func TestDesktopEnvAuthDeniedIsReportedToTheBot(t *testing.T) {
	app, svc := desktopEnvAuthService(t)
	done := desktopEnvAuthCtl(svc, map[string]any{
		"op":     desktop.CtlAuthRequired,
		"bot_id": "bot-1",
		"reason": "the installer needs an administrator password",
	})
	snap := desktopEnvAuthWaitForRequest(t, svc)
	if _, err := app.ResolveDesktopEnvAuth(snap.AuthRequestID, false); err != nil {
		t.Fatal(err)
	}
	out := desktopEnvAuthAnswer(t, <-done)
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("a declined authorization must not read as granted: %+v", out)
	}
	if message, _ := out["error"].(string); !strings.Contains(message, "declined") {
		t.Fatalf("the bot was not told why: %+v", out)
	}
}

func TestDesktopEnvAuthWithoutThePersonStaysOpen(t *testing.T) {
	_, svc := desktopEnvAuthService(t)
	// The person is not at the machine: the wait ends, the request does not.
	desktopEnvAuthWait = 50 * time.Millisecond
	out := desktopEnvAuthAnswer(t, <-desktopEnvAuthCtl(svc, map[string]any{
		"op":     desktop.CtlAuthRequired,
		"bot_id": "bot-1",
		"reason": "the installer needs an administrator password",
	}))
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("an unanswered request is not a failure: %+v", out)
	}
	if pending, _ := out["pending"].(bool); !pending {
		t.Fatalf("the answer does not say the person is still asked: %+v", out)
	}
	if id, _ := out["request_id"].(string); id == "" {
		t.Fatalf("the bot cannot ask again without the request id: %+v", out)
	}
	// The request stays open, so the person may still answer it later.
	snap := svc.snapshot()
	if !snap.AuthRequired || snap.AuthRequestID != out["request_id"] {
		t.Fatalf("the open request is gone: %+v", snap)
	}
}

func TestDesktopEnvAuthSameRequestIsNotStacked(t *testing.T) {
	_, svc := desktopEnvAuthService(t)
	first := svc.beginAuthRequest("bot-1", "Install", "needs a password", "")
	if first == nil {
		t.Fatal("no authorization request was registered")
	}
	second := svc.beginAuthRequest("bot-1", "Install", "needs a password", "")
	if second == nil || second.ID != first.ID {
		t.Fatalf("the same request was stacked twice: %v %v", first, second)
	}
	other := svc.beginAuthRequest("bot-1", "Install", "needs another password", "")
	if other == nil || other.ID == first.ID {
		t.Fatalf("a different reason must open its own request: %v", other)
	}
	if err := svc.resolveAuthRequest(first.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.resolveAuthRequest(first.ID, true); err == nil {
		t.Fatal("an answered request was answered twice")
	}
	if err := svc.resolveAuthRequest("no-such-request", true); err == nil {
		t.Fatal("an unknown request was answered")
	}
}
