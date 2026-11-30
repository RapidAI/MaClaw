package guiapp

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/versioncheck"
)

func withLinkedVersion(t *testing.T, v string) {
	t.Helper()
	old := version
	version = v
	t.Cleanup(func() { version = old })
	resetHubVersionCheckState()
	t.Cleanup(resetHubVersionCheckState)
}

func collectToasts(app *App) (*[]map[string]interface{}, func() []map[string]interface{}) {
	// Tests assert immediate delivery, so the frontend counts as booted unless
	// a test specifically exercises the deferral path.
	app.frontendReactReady.Store(true)
	var mu sync.Mutex
	toasts := []map[string]interface{}{}
	app.testEmit = func(name string, data ...interface{}) {
		if name != "show-toast" || len(data) == 0 {
			return
		}
		if m, ok := data[0].(map[string]interface{}); ok {
			mu.Lock()
			toasts = append(toasts, m)
			mu.Unlock()
		}
	}
	return &toasts, func() []map[string]interface{} {
		mu.Lock()
		defer mu.Unlock()
		out := make([]map[string]interface{}, len(toasts))
		copy(out, toasts)
		return out
	}
}

func hubAckPayload(t *testing.T, hubVersion string) json.RawMessage {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"ok": true,
		"hub_version": map[string]any{
			"component":        versioncheck.ComponentHub,
			"version":          hubVersion,
			"protocol_version": versioncheck.ProtocolVersion,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestCheckHubVersionMismatchWarnsWhenServerBehind(t *testing.T) {
	withLinkedVersion(t, "8.5.1.12800")
	app := &App{}
	_, get := collectToasts(app)

	app.checkHubVersionMismatch(hubAckPayload(t, "12700"))
	toasts := get()
	if len(toasts) != 1 {
		t.Fatalf("expected one upgrade toast, got %d", len(toasts))
	}
	if toasts[0]["type"] != "warning" {
		t.Fatalf("toast type = %v, want warning", toasts[0]["type"])
	}

	// A repeated heartbeat ack must not spam the operator.
	app.checkHubVersionMismatch(hubAckPayload(t, "12700"))
	if got := len(get()); got != 1 {
		t.Fatalf("duplicate ack emitted %d toasts, want 1", got)
	}
}

func TestCheckHubVersionMismatchSilentWhenClientBehind(t *testing.T) {
	withLinkedVersion(t, "8.5.1.12700")
	app := &App{}
	_, get := collectToasts(app)

	// Degraded mode is implicit: an older client against a newer hub is a
	// supported configuration and must not nag.
	app.checkHubVersionMismatch(hubAckPayload(t, "8.5.1.12800"))
	if got := len(get()); got != 0 {
		t.Fatalf("client-behind emitted %d toasts, want 0", got)
	}
}

func TestCheckHubVersionMismatchSilentWhenMatched(t *testing.T) {
	withLinkedVersion(t, "8.5.1.12758")
	app := &App{}
	_, get := collectToasts(app)

	app.checkHubVersionMismatch(hubAckPayload(t, "12758"))
	if got := len(get()); got != 0 {
		t.Fatalf("matched versions emitted %d toasts, want 0", got)
	}
}

func TestCheckHubVersionMismatchIgnoresMissingHubVersion(t *testing.T) {
	withLinkedVersion(t, "8.5.1.12800")
	app := &App{}
	_, get := collectToasts(app)

	app.checkHubVersionMismatch(json.RawMessage(`{"ok":true}`))
	if got := len(get()); got != 0 {
		t.Fatalf("missing hub_version emitted %d toasts, want 0", got)
	}
}

func TestCheckHubVersionMismatchIgnoresDevClient(t *testing.T) {
	withLinkedVersion(t, "dev")
	app := &App{}
	_, get := collectToasts(app)

	app.checkHubVersionMismatch(hubAckPayload(t, "12700"))
	if got := len(get()); got != 0 {
		t.Fatalf("dev client emitted %d toasts, want 0", got)
	}
}

func TestCheckLegacyHubVersionWarnsWhenHelloAckLacksHubVersion(t *testing.T) {
	withLinkedVersion(t, "8.5.1.12800")
	app := &App{}
	_, get := collectToasts(app)

	// A pre-versioning hub's hello ack carries ok plus whatever policy fields
	// it always had — but never hub_version.
	app.checkLegacyHubVersion(json.RawMessage(`{"ok":true,"hub_config":{}}`))
	toasts := get()
	if len(toasts) != 1 {
		t.Fatalf("expected one legacy toast, got %d", len(toasts))
	}
	if toasts[0]["type"] != "warning" {
		t.Fatalf("toast type = %v, want warning", toasts[0]["type"])
	}

	// Reconnects to the same legacy fleet must not re-warn.
	app.checkLegacyHubVersion(json.RawMessage(`{"ok":true}`))
	if got := len(get()); got != 1 {
		t.Fatalf("duplicate legacy ack emitted %d toasts, want 1", got)
	}
}

func TestCheckLegacyHubVersionSilentWhenHelloAckHasHubVersion(t *testing.T) {
	withLinkedVersion(t, "8.5.1.12800")
	app := &App{}
	_, get := collectToasts(app)

	app.checkLegacyHubVersion(hubAckPayload(t, "12758"))
	if got := len(get()); got != 0 {
		t.Fatalf("versioned hub emitted %d legacy toasts, want 0", got)
	}
}

func TestCheckLegacyHubVersionSilentForDevClient(t *testing.T) {
	withLinkedVersion(t, "dev")
	app := &App{}
	_, get := collectToasts(app)

	app.checkLegacyHubVersion(json.RawMessage(`{"ok":true}`))
	if got := len(get()); got != 0 {
		t.Fatalf("dev client emitted %d toasts, want 0", got)
	}
}

func TestMarkHubVersionKeyWarnedRearmsAfterInterval(t *testing.T) {
	resetHubVersionCheckState()
	t.Cleanup(resetHubVersionCheckState)

	now := time.Now()
	if !markHubVersionKeyWarnedAt("k", now) {
		t.Fatal("first marking should report true")
	}
	if markHubVersionKeyWarnedAt("k", now.Add(time.Hour)) {
		t.Fatal("within the re-arm interval should report false")
	}
	if !markHubVersionKeyWarnedAt("k", now.Add(hubVersionWarnRearmInterval+time.Minute)) {
		t.Fatal("after the re-arm interval should report true")
	}
}

func TestEmitHubVersionToastDefersUntilReactReady(t *testing.T) {
	resetHubVersionCheckState()
	t.Cleanup(resetHubVersionCheckState)

	app := &App{} // frontendReactReady is false: simulates early startup
	var mu sync.Mutex
	var toasts []map[string]interface{}
	app.testEmit = func(name string, data ...interface{}) {
		if name != "show-toast" || len(data) == 0 {
			return
		}
		if m, ok := data[0].(map[string]interface{}); ok {
			mu.Lock()
			toasts = append(toasts, m)
			mu.Unlock()
		}
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(toasts)
	}

	payload := map[string]interface{}{"message": "m", "type": "warning", "duration": 12000}
	app.emitHubVersionToast(payload)
	if count() != 0 {
		t.Fatal("toast emitted before React was ready; it would have been lost")
	}
	app.markFrontendReactReady()
	if count() != 1 {
		t.Fatalf("toast not replayed after React ready, got %d", count())
	}

	// Once ready, later warnings go out immediately.
	app.emitHubVersionToast(payload)
	if count() != 2 {
		t.Fatalf("ready frontend did not receive immediate toast, got %d", count())
	}
}
