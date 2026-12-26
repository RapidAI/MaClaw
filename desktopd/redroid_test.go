package desktopd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestRedroidSessionStartsIsolatedContainerAndConnectsADB(t *testing.T) {
	var dockerCalls []string
	var hostCalls []string
	svc := &Service{
		AdvertiseHost: "docker.example",
		Run: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			dockerCalls = append(dockerCalls, line)
			switch args[0] {
			case "image":
				return "sha256:redroid", nil
			case "inspect":
				return "", fmt.Errorf("%w: no such container", ErrDocker)
			case "volume":
				if len(args) > 1 && args[1] == "inspect" {
					return "", fmt.Errorf("%w: no such volume", ErrDocker)
				}
				return args[len(args)-1], nil
			case "run":
				return "redroid-id", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			hostCalls = append(hostCalls, line)
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return "connected to " + args[2], nil
			}
			return "", nil
		},
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
	}
	h := Handler(svc, "tok", "", nil, nil)
	body := `{"tenant_id":"tenant","user_id":"alice","bot_id":"bot_1","desktop_type":"android_tablet","orientation":"portrait","image":"redroid/redroid:12.0.0_64only-latest","memory":"3g","cpus":"1.5","shm_size":"1g"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/session", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var session Session
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	name, err := desktop.RedroidContainerName("tenant", desktop.BotDesktopUser("alice", "bot_1"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := desktop.RedroidADBHostPort("tenant", desktop.BotDesktopUser("alice", "bot_1"))
	if err != nil {
		t.Fatal(err)
	}
	serial := desktop.RedroidADBSerial(port)
	userKey, err := desktop.UserKey("tenant", desktop.BotDesktopUser("alice", "bot_1"))
	if err != nil {
		t.Fatal(err)
	}
	wantNovnc, err := svc.redroidH264URL(userKey)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(dockerCalls, "\n")
	if strings.Contains(joined, "maclaw-desktop-") || strings.Contains(joined, "desktop_supervisor.py") || redroidDockerTouchedLinux(joined) {
		t.Fatalf("redroid open touched the Linux desktop path:\n%s", joined)
	}
	if !strings.Contains(joined, "run -d --name "+name) || !strings.Contains(joined, "maclaw.desktop_kind=redroid") || !strings.Contains(joined, "127.0.0.1:"+strconv.Itoa(port)+":5555/tcp") {
		t.Fatalf("redroid run missing isolated publish:\n%s", joined)
	}
	if session.Container != name || session.Display != serial || session.CDP != "" || session.Novnc != wantNovnc || session.State != "running" {
		t.Fatalf("session %#v want container %s serial %s novnc %s", session, name, serial, wantNovnc)
	}
	host := strings.Join(hostCalls, "\n")
	if !strings.Contains(host, "adb connect "+serial) || !strings.Contains(host, "adb -s "+serial+" wait-for-device") || !strings.Contains(host, "wm size 1200x1920") {
		t.Fatalf("adb was not connected:\n%s", host)
	}
}

func TestLinuxSessionIgnoresDesktopTypeEmpty(t *testing.T) {
	var calls []string
	svc := &Service{AdvertiseHost: "docker.example", Run: fakeBotDocker(&calls)}
	h := Handler(svc, "tok", "", nil, nil)
	body := `{"tenant_id":"tenant","user_id":"alice","bot_id":"bot_1","image":"maclaw-gui:2","memory":"3g","cpus":"1.5","shm_size":"1g"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/session", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	joined := strings.Join(calls, "\n")
	if strings.Contains(joined, "maclaw-redroid-") || strings.Contains(joined, "androidboot.redroid") {
		t.Fatalf("linux session started redroid:\n%s", joined)
	}
}

func TestRedroidScreenInfoReadsDeviceAndSyncedRotation(t *testing.T) {
	var hostCalls []string
	svc := &Service{
		AdvertiseHost: "docker.example",
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "container" {
				return "", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			hostCalls = append(hostCalls, strings.Join(args, " "))
			if len(args) >= 2 && args[1] == "connect" {
				return "already connected to " + args[2], nil
			}
			return "", nil
		},
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
	}
	user := desktop.BotDesktopUser("alice", "bot_1")
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID: "tenant", DesktopUser: user, DesktopType: desktop.BotDesktopTypeAndroidPhone,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.rememberRedroidDisplay(Spec{TenantID: "tenant", UserID: "alice", BotID: "bot_1"}, resolved)
	h := Handler(svc, "tok", "", nil, nil)
	read := func(body string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/v1/desktops/ctl", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status %d %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := read(`{"tenant_id":"tenant","user_id":"alice","bot_id":"bot_1","request":{"op":"screen"}}`)
	if before["device"] != "phone" || before["device_name"] != "手机" || before["orientation"] != "portrait" || before["orientation_name"] != "竖屏" {
		t.Fatalf("before rotation %#v", before)
	}
	if before["width"] != float64(1080) || before["height"] != float64(2400) {
		t.Fatalf("phone frame %#v", before)
	}
	after := read(`{"tenant_id":"tenant","user_id":"alice","bot_id":"bot_1","request":{"op":"screen","orientation":"landscape"}}`)
	if after["orientation"] != "landscape" || after["orientation_name"] != "横屏" || after["device"] != "phone" {
		t.Fatalf("after rotation %#v", after)
	}
	if after["width"] != float64(2400) || after["height"] != float64(1080) {
		t.Fatalf("rotated frame %#v", after)
	}
	again := read(`{"tenant_id":"tenant","user_id":"alice","bot_id":"bot_1","request":{"op":"screen"}}`)
	if again["orientation"] != "landscape" || again["width"] != float64(2400) {
		t.Fatalf("rotation was not remembered %#v", again)
	}
	host := strings.Join(hostCalls, "\n")
	if !strings.Contains(host, "wm size 2400x1080") || !strings.Contains(host, "user_rotation 1") {
		t.Fatalf("rotation was not applied over adb:\n%s", host)
	}
	linux, err := svc.Ctl(context.Background(), "tenant", "alice", ":20", map[string]any{"op": "screen"})
	if err == nil && linux["device"] == "phone" {
		t.Fatalf("owner screen answered as a phone %#v", linux)
	}
}

func TestRedroidRotationFailureKeepsThePreviousDirection(t *testing.T) {
	svc := &Service{
		Run: func(_ context.Context, _ ...string) (string, error) { return "", nil },
		RunHost: func(_ context.Context, args ...string) (string, error) {
			joined := strings.Join(args, " ")
			if strings.Contains(joined, "wm size") {
				return "", fmt.Errorf("wm size failed")
			}
			if len(args) >= 2 && args[1] == "connect" {
				return "already connected to " + args[2], nil
			}
			return "", nil
		},
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
	}
	user := desktop.BotDesktopUser("alice", "bot_1")
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID: "tenant", DesktopUser: user, DesktopType: desktop.BotDesktopTypeAndroidTablet,
		Orientation: "portrait",
	})
	if err != nil {
		t.Fatal(err)
	}
	spec := Spec{TenantID: "tenant", UserID: "alice", BotID: "bot_1"}
	svc.rememberRedroidDisplay(spec, resolved)
	_, err = svc.Ctl(context.Background(), "tenant", user, "", map[string]any{
		"op": "screen", "orientation": "landscape",
	})
	if err == nil {
		t.Fatal("failed rotation returned success")
	}
	again, err := svc.Ctl(context.Background(), "tenant", user, "", map[string]any{"op": "screen"})
	if err != nil {
		t.Fatal(err)
	}
	if again["device"] != "tablet" || again["device_name"] != "Android 平板" || again["orientation"] != "portrait" || again["orientation_name"] != "竖屏" {
		t.Fatalf("failed rotation changed the stored direction %#v", again)
	}
	if again["width"] != 1200 || again["height"] != 1920 {
		t.Fatalf("failed rotation changed the frame %#v", again)
	}
	if again["desktop_type"] != desktop.BotDesktopTypeAndroidTablet {
		t.Fatalf("failed rotation changed the device %#v", again)
	}
}

func TestLinuxScreenInfoNamesComputerDesktopAndKeepsSupervisorDirection(t *testing.T) {
	calls := 0
	svc := &Service{Run: func(_ context.Context, _ ...string) (string, error) {
		calls++
		if calls == 1 {
			return `{"ok":true,"width":1440,"height":900}`, nil
		}
		return `{"ok":true,"width":900,"height":1440,"device":"linux","device_name":"Linux 电脑桌面","orientation":"portrait","orientation_name":"竖屏"}`, nil
	}}
	wide, err := svc.Ctl(context.Background(), "tenant", "alice", ":20", map[string]any{"op": "screen"})
	if err != nil {
		t.Fatal(err)
	}
	if wide["device"] != "linux" || wide["device_name"] != "Linux 电脑桌面" || wide["orientation"] != "landscape" || wide["orientation_name"] != "横屏" {
		t.Fatalf("wide linux screen %#v", wide)
	}
	tall, err := svc.Ctl(context.Background(), "tenant", "alice", ":20", map[string]any{"op": "screen"})
	if err != nil {
		t.Fatal(err)
	}
	if tall["orientation"] != "portrait" || tall["orientation_name"] != "竖屏" || tall["width"] != float64(900) {
		t.Fatalf("rotated linux screen %#v", tall)
	}
}

func TestRedroidRunRefusesLinuxDesktopPorts(t *testing.T) {
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID: "tenant", DesktopUser: desktop.BotDesktopUser("alice", "bot_1"),
		DesktopType: "android_phone", Image: "maclaw-redroid:12",
	})
	if err != nil {
		t.Fatal(err)
	}
	base, err := desktop.RedroidRunArgs(resolved, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range linuxDesktopPorts {
		var ran bool
		svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
			ran = true
			return "", nil
		}}
		bad := append([]string{}, base...)
		bad = append(bad, "--publish", "127.0.0.1"+port+":5555/tcp")
		err := svc.runRedroidArgs(context.Background(), bad)
		if err == nil || ran {
			t.Fatalf("port %s was published or not refused: %v ran=%v", port, err, ran)
		}
	}
	// Linux publishes CDP and noVNC with an empty host port (bind::6080).
	// The X display is the port itself (:20), not a doubled colon.
	for _, publish := range []string{
		"127.0.0.1:20:5555/tcp",
		"127.0.0.1::6080/tcp",
		"127.0.0.1::6081/tcp",
		"127.0.0.1::19020/tcp",
	} {
		var ran bool
		svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
			ran = true
			return "", nil
		}}
		bad := append([]string{}, base...)
		bad = append(bad, "--publish", publish)
		if err := svc.runRedroidArgs(context.Background(), bad); err == nil || ran {
			t.Fatalf("publish %s was not refused: %v ran=%v", publish, err, ran)
		}
	}
}

func TestRedroidRunAllowsADBPortsThatStartWith20(t *testing.T) {
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID: "tenant", DesktopUser: desktop.BotDesktopUser("alice", "bot_1"),
		DesktopType: "android_phone", Image: "maclaw-redroid:12",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{20000, 20345, 20999} {
		spec := resolved
		spec.ADBPort = port
		args, err := desktop.RedroidRunArgs(spec, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		var ran bool
		svc := &Service{Run: func(_ context.Context, got ...string) (string, error) {
			ran = true
			if strings.Join(got, " ") != strings.Join(args, " ") {
				t.Fatalf("docker args changed for port %d", port)
			}
			return "redroid-id", nil
		}}
		if err := svc.runRedroidArgs(context.Background(), args); err != nil || !ran {
			t.Fatalf("adb port %d was refused: %v ran=%v", port, err, ran)
		}
		if redroidDockerTouchedLinux(strings.Join(args, " ")) {
			t.Fatalf("adb port %d looked like a Linux desktop port", port)
		}
	}
}
