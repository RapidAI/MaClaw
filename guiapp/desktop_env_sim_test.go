package guiapp

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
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
		if len(args) >= 4 && args[1] == "list" && args[3] == "available" {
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
		if len(args) >= 4 && args[1] == "list" && args[3] == "available" {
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
	t.Cleanup(resetScreenInputGateForTest)
	var calls []string
	svc.mu.Lock()
	svc.simGOOS = "darwin"
	svc.simRun = func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "list devices available"):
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
	svc.mu.Unlock()

	// The simulator is a computer of its own: it has its own port and
	// serves the simulator alone.
	dev := desktopEnvTestDevice(t, svc, iosSimTargetKind, "desk-token", edgelink.Credentials{})
	if err := svc.listenDevice(dev); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.stopDeviceListen(dev) })
	addr := dev.addr()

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
	frameDir := desktopEnvFrameDir(addr, viewURL)
	frameStatus, frame := desktopCall(t, addr, http.MethodGet, frameDir+"frame.png", nil)
	if frameStatus != http.StatusOK || len(frame) < 8 || string(frame[:8]) != "\x89PNG\r\n\x1a\n" {
		t.Fatalf("ticket frame %d %q", frameStatus, frame)
	}
	inputURL := frameDir + "input"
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

func iosSimPNG(w, h int) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, w, h)))
	return buf.Bytes()
}

const iosSimOtherUDID = "CCCCCCCC-BBBB-CCCC-DDDD-EEEEEEEEEEEE"

func TestIOSSimListsShutdownAndRefusesSilentBoot(t *testing.T) {
	raw := []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-17-5":[{"udid":"` + iosSimTestUDID + `","name":"iPhone 15","state":"Shutdown"},{"udid":"` + iosSimOtherUDID + `","name":"iPad","state":"Shutdown"}]}}`)
	var calls []string
	got := inspectIOSSimulator(context.Background(), "darwin", func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if len(args) >= 4 && args[1] == "list" {
			return raw, nil
		}
		return []byte("ok"), nil
	})
	if got.Available || got.UDID != "" || len(got.Devices) != 0 || !strings.Contains(got.Reason, "iPhone 15") || !strings.Contains(got.Reason, "iPad") {
		t.Fatalf("shutdown check %+v", got)
	}
	for _, call := range calls {
		if strings.Contains(call, " boot") {
			t.Fatalf("inspect booted a device: %s", call)
		}
	}
}

func TestIOSSimRequiresChoiceWhenSeveralAreBooted(t *testing.T) {
	multi := inspectIOSSimulator(context.Background(), "darwin", func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) >= 4 && args[1] == "list" {
			return []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-18-0":[{"udid":"` + iosSimOtherUDID + `","name":"iPhone 16","state":"Booted"},{"udid":"` + iosSimTestUDID + `","name":"iPhone 15","state":"Booted"}]}}`), nil
		}
		return []byte("ok"), nil
	})
	if !multi.Available || multi.UDID != "" || multi.Name != "" || len(multi.Devices) != 2 || simulatorNote(multi) == "" {
		t.Fatalf("multi check %+v", multi)
	}
	picked := selectIOSSim(multi, iosSimTestUDID)
	if !picked.Available || picked.UDID != iosSimTestUDID || picked.Name != "iPhone 15" {
		t.Fatalf("pick %+v", picked)
	}
}

func TestCaptureIOSSimulatorReadsPNGSize(t *testing.T) {
	raw, w, h, err := captureIOSSimulator(context.Background(), func(_ context.Context, _ string, args ...string) ([]byte, error) {
		return nil, os.WriteFile(args[len(args)-1], iosSimPNG(12, 34), 0o600)
	}, iosSimTestUDID)
	if err != nil || w != 12 || h != 34 || len(raw) < 8 {
		t.Fatalf("size %d %d err %v", w, h, err)
	}
}

func TestSwipeIOSSimulatorKeepsEndpoints(t *testing.T) {
	var got []string
	err := swipeIOSSimulator(context.Background(), func(_ context.Context, name string, args ...string) ([]byte, error) {
		got = append([]string{name}, args...)
		return []byte("ok"), nil
	}, iosSimTestUDID, 10, 20, 80, 20)
	if err != nil {
		t.Fatal(err)
	}
	want := "xcrun simctl sendEvent " + iosSimTestUDID + " swipe 10 20 80 20"
	if strings.Join(got, " ") != want {
		t.Fatalf("swipe %q", strings.Join(got, " "))
	}
}

func TestIOSSimulatorInputRejectsMissingGesture(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.mu.Lock()
	svc.simGOOS = "darwin"
	svc.simRun = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "list devices available") {
			return []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-17-5":[{"udid":"` + iosSimTestUDID + `","name":"iPhone 15","state":"Booted"}]}}`), nil
		}
		if strings.Contains(joined, "sendEvent") {
			return nil, context.DeadlineExceeded
		}
		return []byte("ok"), nil
	}
	svc.mu.Unlock()
	_, err := app.DesktopBotIOSSimulatorInput("bot-a", map[string]any{"action": "key", "code": 4})
	if err == nil || !strings.Contains(err.Error(), "Screenshot only") {
		t.Fatalf("input err %v", err)
	}
}

func TestOpeningTheConsoleLeavesTheSimulator(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	svc.sessions = newDesktopSessionBook(host)

	if _, granted, err := svc.holdSimulator("alice", "bot-a", iosSimTestUDID); err != nil || !granted {
		t.Fatalf("simulator granted %v err %v", granted, err)
	}
	attach, _, granted, err := svc.prepare(context.Background(), "alice", "alice", "bot-a")
	if err != nil || !granted || attach.Mode != attachModeAttached {
		t.Fatalf("console %+v granted %v err %v", attach, granted, err)
	}
	if svc.simHeldBy("alice", "bot-a", iosSimTestUDID) {
		t.Fatal("simulator hold stayed after the bot opened the console")
	}

	if _, granted, err := svc.holdSimulator("alice", "bot-a", iosSimTestUDID); err != nil || !granted {
		t.Fatalf("back to the simulator granted %v err %v", granted, err)
	}
	if _, _, granted, err := svc.prepare(context.Background(), "alice", "alice", "bot-b"); err != nil || !granted {
		t.Fatalf("other bot console granted %v err %v", granted, err)
	}
	queued, _, granted, err := svc.prepare(context.Background(), "alice", "alice", "bot-a")
	if err != nil || granted {
		t.Fatalf("queued behind the console %+v granted %v err %v", queued, granted, err)
	}
	if svc.simHeldBy("alice", "bot-a", iosSimTestUDID) {
		t.Fatal("a bot waiting for the console still held the simulator")
	}
	if _, released := svc.releaseBot("bot-b"); !released {
		t.Fatal("release")
	}
	if holder, held := svc.lock.Holder("alice", "alice", "1"); !held || holder.BotID != "bot-a" {
		t.Fatalf("waiter was not promoted: %+v %v", holder, held)
	}
}

func TestSwitchToSimulatorFreesTheConsoleSeat(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	svc.sessions = newDesktopSessionBook(host)

	first, _, granted, err := svc.prepare(context.Background(), "alice", "alice", "bot-a")
	if err != nil || !granted || first.Mode != attachModeAttached {
		t.Fatalf("first attach %+v granted %v err %v", first, granted, err)
	}
	if _, simGranted, err := svc.holdSimulator("alice", "bot-a", iosSimTestUDID); err != nil || !simGranted {
		t.Fatalf("switch granted %v err %v", simGranted, err)
	}
	next, _, granted, err := svc.prepare(context.Background(), "alice", "alice", "bot-b")
	if err != nil || !granted || next.Mode != attachModeAttached {
		t.Fatalf("console stayed taken after the switch %+v granted %v err %v", next, granted, err)
	}
}

func TestSimulatorSwitchReleasesPreviousHold(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	host, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-a")
	if err != nil || !granted || host.BotID != "bot-a" {
		t.Fatalf("host hold %+v %v %v", host, granted, err)
	}
	sim, simGranted, err := svc.holdSimulator("alice", "bot-a", iosSimTestUDID)
	if err != nil || !simGranted || sim.User != iosSimSessionUser {
		t.Fatalf("switch %+v granted %v err %v", sim, simGranted, err)
	}
	if _, still := svc.lock.BotHold("bot-a"); !still || svc.simHeldBy("alice", "bot-a", iosSimTestUDID) == false {
		t.Fatal("simulator hold missing after switch")
	}
	if _, held := svc.lock.Holder("alice", "console", "seat"); held {
		t.Fatal("host seat still held after switching to the simulator")
	}
	other, otherGranted, err := svc.holdSimulator("alice", "bot-b", iosSimTestUDID)
	if err != nil || otherGranted || other.BotID == "bot-b" {
		t.Fatalf("second bot shared the simulator %+v granted %v err %v", other, otherGranted, err)
	}
	released, ok := svc.releaseSimulator("bot-a")
	if !ok || released.User != iosSimSessionUser {
		t.Fatalf("release %+v %v", released, ok)
	}
	if svc.simHeldBy("alice", "bot-a", iosSimTestUDID) {
		t.Fatal("simulator hold leaked after release")
	}
}

// desktopEnvFrameDir is the directory of a viewer URL. The page is
// view.html; frame.png and input sit next to it.
func desktopEnvFrameDir(addr, viewURL string) string {
	path := strings.TrimPrefix(viewURL, "http://"+addr)
	if i := strings.LastIndex(path, "/"); i >= 0 {
		path = path[:i+1]
	}
	return path
}
