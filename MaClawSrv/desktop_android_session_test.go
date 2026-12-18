package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// A phone or tablet has no browser. Its session is valid with the adb
// serial alone.
func TestDesktopSessionAcceptsAnAndroidDevice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cdp_url":"","display":"127.0.0.1:44714","desktop_type":"android_tablet"}`))
	}))
	defer srv.Close()
	client := &desktopHubClient{baseURL: srv.URL, token: "t", http: srv.Client()}
	endpoint, err := client.Session(context.Background(), "tenant-a", "alice::desk::bot_a")
	if err != nil {
		t.Fatalf("session err=%v", err)
	}
	if endpoint.Display != "127.0.0.1:44714" || endpoint.CDP != "" {
		t.Fatalf("endpoint %+v", endpoint)
	}
	if endpoint.Device != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("device %q", endpoint.Device)
	}
	if !desktopEndpointIsAndroid(endpoint) {
		t.Fatal("the android device was not read as one")
	}
	if err := validateDesktopEndpoint(endpoint); err != nil {
		t.Fatalf("the android session was refused: %v", err)
	}
}

// A bot recorded as a tablet can still be looking at this computer. The
// host marker wins, and the android kind is not copied onto the endpoint.
func TestDesktopSessionAcceptsTheHostScreenAheadOfAnAndroidRecord(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cdp_url":"","display":":gui","desktop_type":"android_tablet","host_kind":"gui"}`))
	}))
	defer srv.Close()
	client := &desktopHubClient{baseURL: srv.URL, token: "t", http: srv.Client()}
	endpoint, err := client.Session(context.Background(), "tenant-a", "alice::desk::bot_a")
	if err != nil {
		t.Fatalf("session err=%v", err)
	}
	if endpoint.Device != "" || endpoint.CDP != "" || endpoint.HostKind != "gui" || endpoint.Display != ":gui" {
		t.Fatalf("endpoint %+v", endpoint)
	}
	if desktopEndpointIsAndroid(endpoint) {
		t.Fatal("the host screen was treated as a phone")
	}
	if err := validateDesktopEndpoint(endpoint); err != nil {
		t.Fatalf("the host screen was refused: %v", err)
	}
	if desktopAndroidActionAllowed("computer") {
		t.Fatal("computer is not an android action; the host gate must not use that allow-list")
	}
}

func TestHostComputerOnAnAndroidRecordIsNotRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cdp_url":"","display":":gui","desktop_type":"android_tablet","host_kind":"gui"}`))
	}))
	defer srv.Close()
	client := &desktopHubClient{baseURL: srv.URL, token: "t", http: srv.Client()}
	oldSession, oldCtl, oldApp, oldShot, oldWait := desktopRemoteSession, desktopRemoteCtl, desktopRemoteApp, desktopRemoteShot, desktopAppWait
	desktopRemoteSession = func(ctx context.Context, tenant, user string) (desktopEndpoint, error) {
		return client.Session(ctx, tenant, user)
	}
	var kinds []string
	desktopRemoteCtl = func(_ context.Context, _, _, _ string, request map[string]any) (map[string]any, error) {
		if request["op"] == "computer_step" {
			kinds = append(kinds, fmt.Sprint(request["kind"]))
		}
		return map[string]any{"ok": true, "windows": []any{
			map[string]any{"class": "", "active": true},
		}}, nil
	}
	desktopRemoteApp = func(_ context.Context, _, _, _ string, args []string) (string, error) {
		t.Fatalf("xdotool %v", args)
		return "", nil
	}
	desktopRemoteShot = func(context.Context, string, string, string, desktop.ShotOptions) (desktop.Shot, error) {
		return desktop.Shot{Data: desktopTestPNG(t, 4, 4, false), MIME: "image/png", Scale: 1, ImageWidth: 4, ImageHeight: 4}, nil
	}
	desktopAppWait = func(context.Context, time.Duration) {}
	t.Cleanup(func() {
		desktopRemoteSession, desktopRemoteCtl, desktopRemoteApp, desktopRemoteShot, desktopAppWait = oldSession, oldCtl, oldApp, oldShot, oldWait
		resetBotScreens()
	})
	scope := agentruntime.Scope{TenantID: "tenant-a", UserID: "alice::desk::bot_a", RunID: "host-android-record"}
	markBotScreen(scope.RunID)
	text, err := operateDesktop(context.Background(), scope, map[string]any{
		"action": "computer",
		"actions": []any{
			map[string]any{"action": "type", "text": "hello"},
		},
	})
	if err != nil || strings.Contains(text, "Android") || strings.Contains(text, "Linux desktop") {
		t.Fatalf("text=%q err=%v", text, err)
	}
	if len(kinds) != 1 || kinds[0] != "type" {
		t.Fatalf("kinds %v", kinds)
	}
}

func TestDesktopSessionDoesNotTreatASimulatorUDIDAsTheHostScreen(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cdp_url":"","display":"AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE","host_kind":"gui"}`))
	}))
	defer srv.Close()
	client := &desktopHubClient{baseURL: srv.URL, token: "t", http: srv.Client()}
	if _, err := client.Session(context.Background(), "tenant-a", "alice"); err == nil {
		t.Fatal("a simulator display was accepted as the host screen")
	}
}

// A Linux session still needs its browser and its X display.
func TestDesktopSessionStillRefusesABrokenLinuxBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cdp_url":"","display":":22"}`))
	}))
	defer srv.Close()
	client := &desktopHubClient{baseURL: srv.URL, token: "t", http: srv.Client()}
	if _, err := client.Session(context.Background(), "tenant-a", "alice"); err == nil {
		t.Fatal("a session without a browser was accepted")
	}
}

// An android round reads its screen and refuses the work that needs a
// browser, instead of driving the owner's screen by mistake.
func TestDesktopAndroidRoundRefusesBrowserWork(t *testing.T) {
	t.Setenv(desktopHubURLEnv, "")
	t.Setenv(desktopHubTokenEnv, "")
	previousSession := desktopRemoteSession
	previousShot := desktopRemoteScreenshot
	t.Cleanup(func() {
		desktopRemoteSession = previousSession
		desktopRemoteScreenshot = previousShot
		resetBotScreens()
	})
	desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
		return desktopEndpoint{Display: "127.0.0.1:44714", Device: desktop.BotDesktopTypeAndroidTablet}, nil
	}
	desktopRemoteScreenshot = func(context.Context, string, string, string) ([]byte, error) {
		return desktopTestPNG(t, 8, 8, false), nil
	}
	scope := agentruntime.Scope{TenantID: "tenant-android", UserID: "alice::desk::bot_a", InstanceID: "android-bot", RunID: "round-android"}
	markBotScreen(scope.RunID)

	if _, err := operateDesktop(context.Background(), scope, map[string]any{"action": "navigate", "url": "https://www.jd.com"}); err == nil || !strings.Contains(err.Error(), "Linux desktop") {
		t.Fatalf("navigate err=%v", err)
	}
	if _, err := operateDesktop(context.Background(), scope, map[string]any{"action": "screenshot"}); err != nil {
		t.Fatalf("screenshot err=%v", err)
	}
}
