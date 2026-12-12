package guiapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

func TestDesktopEnvAuthNamesTheConsoleBotWhenASimulatorIsHeld(t *testing.T) {
	app, svc := desktopEnvAuthService(t)
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatalf("simulator hold %v granted %v", err, granted)
	}
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-console"); err != nil || !granted {
		t.Fatalf("console hold %v granted %v", err, granted)
	}
	done := desktopEnvAuthCtl(svc, map[string]any{
		"op":     desktop.CtlAuthRequired,
		"title":  "Install the driver",
		"reason": "the installer needs an administrator password",
	})
	snap := desktopEnvAuthWaitForRequest(t, svc)
	req := svc.authRequestByID(snap.AuthRequestID)
	if req == nil || req.BotID != "bot-console" {
		t.Fatalf("authorization was attributed to %+v", req)
	}
	if _, err := app.ResolveDesktopEnvAuth(snap.AuthRequestID, true); err != nil {
		t.Fatal(err)
	}
	answer := desktopEnvAuthAnswer(t, <-done)
	if authorized, _ := answer["authorized"].(bool); !authorized {
		t.Fatalf("answer %+v", answer)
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

func TestDesktopEnvAuthAnswerAfterTheWaitReachesTheBot(t *testing.T) {
	_, svc := desktopEnvAuthService(t)
	desktopEnvAuthWait = 40 * time.Millisecond
	body := map[string]any{
		"op":     desktop.CtlAuthRequired,
		"bot_id": "bot-1",
		"reason": "the installer needs an administrator password",
	}
	first := desktopEnvAuthAnswer(t, <-desktopEnvAuthCtl(svc, body))
	if pending, _ := first["pending"].(bool); !pending {
		t.Fatalf("the wait should stay open: %+v", first)
	}
	id, _ := first["request_id"].(string)
	if err := svc.resolveAuthRequest(id, true); err != nil {
		t.Fatal(err)
	}
	second := desktopEnvAuthAnswer(t, <-desktopEnvAuthCtl(svc, body))
	if granted, _ := second["authorized"].(bool); !granted {
		t.Fatalf("the click after the wait was dropped: %+v", second)
	}
	if got, _ := second["request_id"].(string); got != id {
		t.Fatalf("request id = %q, want %q", got, id)
	}
}

func TestDesktopEnvAuthAnswerWakesEveryWaiter(t *testing.T) {
	_, svc := desktopEnvAuthService(t)
	req := svc.beginAuthRequest("bot-1", "Install", "needs a password", "")
	if req == nil {
		t.Fatal("no authorization request was registered")
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	missed := make(chan struct{}, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			granted, answered := svc.waitAuthRequest(req, time.Second)
			if !granted || !answered {
				missed <- struct{}{}
			}
		}()
	}
	close(start)
	time.Sleep(30 * time.Millisecond)
	if err := svc.resolveAuthRequest(req.ID, true); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if len(missed) != 0 {
		t.Fatal("one waiter did not receive the answer")
	}
}

func TestDesktopEnvAuthPruneDropsTheOldestPendingRequest(t *testing.T) {
	_, svc := desktopEnvAuthService(t)
	first := svc.beginAuthRequest("bot-1", "Install", "reason-0", "")
	for i := 1; i < desktopEnvAuthLimit; i++ {
		svc.beginAuthRequest("bot-1", "Install", fmt.Sprintf("reason-%d", i), "")
	}
	first.CreatedAt = time.Now().Add(-time.Hour)
	fresh := svc.beginAuthRequest("bot-1", "Install", "fresh", "")
	if svc.authRequestByID(first.ID) != nil {
		t.Fatal("the oldest unanswered request was kept past the limit")
	}
	if fresh == nil || svc.authRequestByID(fresh.ID) == nil {
		t.Fatal("the new request was not kept")
	}
}

func TestDesktopEnvAuthRequestIDDoesNotCrossBots(t *testing.T) {
	_, svc := desktopEnvAuthService(t)
	first := svc.beginAuthRequest("bot-1", "Install", "needs a password", "")
	if first == nil {
		t.Fatal("no authorization request was registered")
	}
	other := svc.openAuthRequest(first.ID, "bot-2", "Install", "needs a password", "")
	if other == nil || other.ID == first.ID {
		t.Fatal("another bot joined the open request")
	}
	same := svc.openAuthRequest(first.ID, "bot-1", "Install", "something else", "")
	if same == nil || same.ID != first.ID {
		t.Fatal("the bot that asked could not rejoin its request")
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
