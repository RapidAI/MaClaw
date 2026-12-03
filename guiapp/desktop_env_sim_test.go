package guiapp

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

const iosSimTestUDID = "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"

func TestInspectIOSSimulatorRejectsNonMacAndMissingTools(t *testing.T) {
	called := false
	got := inspectIOSSimulator(context.Background(), "windows", func(context.Context, string, ...string) ([]byte, error) {
		called = true
		return nil, nil
	})
	if called || got.Available || !strings.Contains(got.Reason, "macOS") {
		t.Fatalf("windows check %+v called %v", got, called)
	}
	got = inspectIOSSimulator(context.Background(), "darwin", func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "help" {
			return nil, context.DeadlineExceeded
		}
		t.Fatalf("unexpected %v", args)
		return nil, nil
	})
	if got.Available || !strings.Contains(got.Reason, "xcrun simctl") {
		t.Fatalf("missing tools %+v", got)
	}
}

func TestInspectIOSSimulatorPicksBootedDeviceAndGesture(t *testing.T) {
	raw := []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.watchOS-10-0":[{"udid":"11111111-1111-1111-1111-111111111111","name":"Watch","state":"Booted"}],"com.apple.CoreSimulator.SimRuntime.iOS-17-5":[{"udid":"` + iosSimTestUDID + `","name":"iPhone 15","state":"Booted"},{"udid":"BBBBBBBB-BBBB-CCCC-DDDD-EEEEEEEEEEEE","name":"Shutdown","state":"Shutdown"}]}}`)
	got := inspectIOSSimulator(context.Background(), "darwin", func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 2 && args[1] == "help" && len(args) == 2 {
			return []byte("ok"), nil
		}
		if len(args) >= 3 && args[1] == "list" {
			return raw, nil
		}
		if len(args) >= 3 && args[2] == "sendEvent" {
			return []byte("ok"), nil
		}
		t.Fatalf("unexpected %v", args)
		return nil, nil
	})
	if !got.Available || !got.Gesture || got.UDID != iosSimTestUDID || got.Name != "iPhone 15" || got.Runtime != "iOS-17-5" || got.Reason != "" {
		t.Fatalf("check %+v", got)
	}
	noGesture := inspectIOSSimulator(context.Background(), "darwin", func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 3 && args[2] == "sendEvent" {
			return nil, context.DeadlineExceeded
		}
		if len(args) >= 3 && args[1] == "list" {
			return raw, nil
		}
		return []byte("ok"), nil
	})
	if !noGesture.Available || noGesture.Gesture || noGesture.Reason != "" || simulatorNote(noGesture) == "" {
		t.Fatalf("screenshot-only check %+v", noGesture)
	}
}

func TestIOSSimulatorOccupancyScreenshotAndGesture(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	var calls []string
	svc.mu.Lock()
	svc.simGOOS = "darwin"
	svc.simRun = func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "list devices"):
			return []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-17-5":[{"udid":"` + iosSimTestUDID + `","name":"iPhone 15","state":"Booted"}]}}`), nil
		case strings.Contains(joined, "screenshot"):
			path := args[len(args)-1]
			if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\nframe"), 0o600); err != nil {
				return nil, err
			}
			return nil, nil
		default:
			return []byte("ok"), nil
		}
	}
	svc.token = "desk-token"
	svc.mu.Unlock()

	if err := svc.listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.stopListen)
	addr := svc.ln.Addr().String()

	missing := postDesktopJSON(t, addr, "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-a", "target": "ios_simulator"})
	if missing["desktop_state"] != "running" || missing["desktop_type"] != iosSimTargetKind || missing["holder"] != "bot-a" {
		t.Fatalf("session %+v", missing)
	}
	queued := postDesktopJSON(t, addr, "/v1/desktops/session", map[string]string{"user_id": "alice", "bot_id": "bot-b", "target": "ios_simulator"})
	if queued["desktop_state"] != "occupied" || queued["holder"] != "bot-a" {
		t.Fatalf("queued %+v", queued)
	}
	denied := desktopStatus(t, addr, "POST", "/v1/desktops/screenshot", map[string]string{"user_id": "alice", "bot_id": "bot-b", "target": "ios_simulator"})
	if denied != 409 {
		t.Fatalf("other bot screenshot %d", denied)
	}

	status, raw := desktopCall(t, addr, "POST", "/v1/desktops/screenshot", map[string]string{"user_id": "alice", "bot_id": "bot-a", "target": "ios_simulator"})
	if status != 200 || len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("screenshot %d %q", status, raw)
	}
	gesture := postDesktopJSON(t, addr, "/v1/desktops/app", map[string]any{
		"user_id": "alice",
		"bot_id":  "bot-a",
		"target":  "ios_simulator",
		"args":    []string{"click", "12", "34"},
	})
	if gesture["output"] != "ok" {
		t.Fatalf("gesture %+v", gesture)
	}
	foundTap := false
	for _, call := range calls {
		if strings.Contains(call, "sendEvent "+iosSimTestUDID+" tap 12 34") {
			foundTap = true
		}
	}
	if !foundTap {
		t.Fatalf("calls %v", calls)
	}
	viewURL, _ := missing["novnc_url"].(string)
	if viewURL == "" || !strings.Contains(viewURL, "/v1/desktops/frame/") {
		t.Fatalf("viewer url %q", viewURL)
	}
	pageStatus, page := desktopCall(t, addr, http.MethodGet, strings.TrimPrefix(viewURL, "http://"+addr), nil)
	if pageStatus != http.StatusOK || !bytes.Contains(page, []byte("frame.png")) {
		t.Fatalf("viewer page %d %q", pageStatus, page)
	}
	frameStatus, frame := desktopCall(t, addr, http.MethodGet, strings.TrimPrefix(strings.TrimSuffix(viewURL, "vnc.html?autoconnect=1"), "http://"+addr)+"frame.png", nil)
	if frameStatus != http.StatusOK || len(frame) < 8 || string(frame[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("ticket frame %d %q", frameStatus, frame)
	}
	inputURL := strings.TrimSuffix(strings.TrimPrefix(viewURL, "http://"+addr), "vnc.html?autoconnect=1") + "input"
	inputStatus, _ := desktopCall(t, addr, http.MethodPost, inputURL, map[string]any{"action": "click", "x": 8, "y": 9})
	if inputStatus != http.StatusOK {
		t.Fatalf("ticket input %d", inputStatus)
	}
	foundTicketTap := false
	for _, call := range calls {
		if strings.Contains(call, "sendEvent "+iosSimTestUDID+" tap 8 9") {
			foundTicketTap = true
		}
	}
	if !foundTicketTap {
		t.Fatalf("ticket calls %v", calls)
	}
	host, hostGranted, err := svc.lock.Acquire("alice", "console", "seat", "host-bot")
	if err != nil || !hostGranted || host.BotID != "host-bot" {
		t.Fatalf("host hold %+v granted %v err %v", host, hostGranted, err)
	}
	if !svc.simHeldBy("alice", "bot-a", iosSimTestUDID) {
		t.Fatal("host occupancy displaced the simulator hold")
	}
	svc.lock.Release("host-bot")
	busy, _, err := svc.lock.Acquire("alice", "console", "seat", "bot-a")
	if err != desktopenv.ErrSessionBusy || busy.BotID != "" {
		t.Fatalf("same bot second seat hold %+v err %v", busy, err)
	}
}

