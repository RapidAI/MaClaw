package desktopd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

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
	if !strings.Contains(host, "settings put global cached_apps_freezer disabled") || !strings.Contains(host, "device_config put activity_manager use_freezer false") {
		t.Fatalf("freezer was not disabled after boot:\n%s", host)
	}
	if strings.Index(host, "boot_completed") > strings.Index(host, "cached_apps_freezer") {
		t.Fatalf("freezer write ran before boot_completed:\n%s", host)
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

func TestApplyRedroidFreezerDisableAfterBoot(t *testing.T) {
	resolved := desktop.RedroidResolved{ADBPort: 23456, Kind: desktop.RedroidDevicePhone, Orient: desktop.RedroidPortrait}
	serial := desktop.RedroidADBSerial(resolved.ADBPort)

	t.Run("writes both rows once", func(t *testing.T) {
		var hostCalls []string
		svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
			hostCalls = append(hostCalls, strings.Join(args, " "))
			return "", nil
		}}
		svc.applyRedroidFreezerDisable(context.Background(), resolved)
		if len(hostCalls) != 2 {
			t.Fatalf("calls = %d, want 2:\n%s", len(hostCalls), strings.Join(hostCalls, "\n"))
		}
		if hostCalls[0] != "adb -s "+serial+" shell settings put global cached_apps_freezer disabled" {
			t.Fatalf("settings %q", hostCalls[0])
		}
		if hostCalls[1] != "adb -s "+serial+" shell device_config put activity_manager use_freezer false" {
			t.Fatalf("device_config %q", hostCalls[1])
		}
	})

	t.Run("settings down retries then succeeds", func(t *testing.T) {
		var hostCalls []string
		svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			hostCalls = append(hostCalls, line)
			if strings.Contains(line, "settings put") && strings.Count(strings.Join(hostCalls, "\n"), "settings put") == 1 {
				return "", errors.New("Can't find service: settings")
			}
			return "", nil
		}}
		start := time.Now()
		svc.applyRedroidFreezerDisable(context.Background(), resolved)
		if time.Since(start) < redroidFreezerRetryGap {
			t.Fatal("retry returned without waiting")
		}
		settings, device := 0, 0
		for _, line := range hostCalls {
			switch {
			case strings.Contains(line, "settings put global cached_apps_freezer disabled"):
				settings++
			case strings.Contains(line, "device_config put activity_manager use_freezer false"):
				device++
			default:
				t.Fatalf("unexpected host call %q", line)
			}
		}
		if settings != 2 || device != 1 {
			t.Fatalf("settings=%d device_config=%d, want the failed settings row retried and the landed device_config row left alone:\n%s", settings, device, strings.Join(hostCalls, "\n"))
		}
	})

	t.Run("landed settings is not rewritten when device_config retries", func(t *testing.T) {
		var hostCalls []string
		svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			hostCalls = append(hostCalls, line)
			if strings.Contains(line, "device_config put") && strings.Count(strings.Join(hostCalls, "\n"), "device_config put") == 1 {
				return "", errors.New("Can't find service: device_config")
			}
			return "", nil
		}}
		svc.applyRedroidFreezerDisable(context.Background(), resolved)
		settings, device := 0, 0
		for _, line := range hostCalls {
			switch {
			case strings.Contains(line, "settings put global cached_apps_freezer disabled"):
				settings++
			case strings.Contains(line, "device_config put activity_manager use_freezer false"):
				device++
			default:
				t.Fatalf("unexpected host call %q", line)
			}
		}
		if settings != 1 || device != 2 {
			t.Fatalf("settings=%d device_config=%d, want the landed settings row left alone:\n%s", settings, device, strings.Join(hostCalls, "\n"))
		}
	})

	t.Run("exhausted retries do not return an error", func(t *testing.T) {
		var calls int
		svc := &Service{RunHost: func(_ context.Context, args ...string) (string, error) {
			calls++
			return "", errors.New("Can't find service: settings")
		}}
		svc.applyRedroidFreezerDisable(context.Background(), resolved)
		if calls != redroidFreezerTries*2 {
			t.Fatalf("calls = %d, want %d (both rows, every attempt)", calls, redroidFreezerTries*2)
		}
	})

	t.Run("cancelled boot wait does not run adb", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		svc := &Service{RunHost: func(context.Context, ...string) (string, error) {
			t.Fatal("adb ran after the boot wait was already over")
			return "", nil
		}}
		svc.applyRedroidFreezerDisable(ctx, resolved)
	})

	t.Run("boot deadline already past does not run adb", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		svc := &Service{RunHost: func(context.Context, ...string) (string, error) {
			t.Fatal("adb ran after the boot wait deadline")
			return "", nil
		}}
		start := time.Now()
		svc.applyRedroidFreezerDisable(ctx, resolved)
		if time.Since(start) >= redroidFreezerWriteTimeout {
			t.Fatal("an expired boot wait was turned into a fresh freezer write timeout")
		}
	})

	t.Run("write deadline retries the unstarted row on a fresh budget", func(t *testing.T) {
		var cancelWrite context.CancelFunc
		prev := redroidFreezerWriteCancel
		redroidFreezerWriteCancel = func(cancel context.CancelFunc) {
			cancelWrite = cancel
		}
		t.Cleanup(func() { redroidFreezerWriteCancel = prev })
		var hostCalls []string
		svc := &Service{RunHost: func(callCtx context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			hostCalls = append(hostCalls, line)
			if strings.Contains(line, "settings put") && strings.Count(strings.Join(hostCalls, "\n"), "settings put") == 1 {
				// The first put stands in for a hung adb. Ending this write
				// budget must not end the open: the unstarted row still has
				// the remaining tries, each with its own 15s budget.
				if cancelWrite != nil {
					cancelWrite()
				}
				return "", context.DeadlineExceeded
			}
			if callCtx != nil && callCtx.Err() != nil {
				t.Fatalf("later put inherited a spent write budget: %s", line)
			}
			return "", nil
		}}
		start := time.Now()
		svc.applyRedroidFreezerDisable(context.Background(), resolved)
		if time.Since(start) < redroidFreezerRetryGap {
			t.Fatal("unstarted row was not given a later try")
		}
		settings, device := 0, 0
		for _, line := range hostCalls {
			switch {
			case strings.Contains(line, "settings put global cached_apps_freezer disabled"):
				settings++
			case strings.Contains(line, "device_config put activity_manager use_freezer false"):
				device++
			default:
				t.Fatalf("unexpected host call %q", line)
			}
		}
		if settings != 2 || device != 1 {
			t.Fatalf("settings=%d device_config=%d, want the hung settings row retried and the unstarted device_config row written once:\n%s", settings, device, strings.Join(hostCalls, "\n"))
		}
	})

	t.Run("write deadline keeps a row that landed in the same instant", func(t *testing.T) {
		var cancelWrite context.CancelFunc
		prev := redroidFreezerWriteCancel
		redroidFreezerWriteCancel = func(cancel context.CancelFunc) {
			cancelWrite = cancel
		}
		t.Cleanup(func() { redroidFreezerWriteCancel = prev })
		var hostCalls []string
		svc := &Service{RunHost: func(callCtx context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			hostCalls = append(hostCalls, line)
			if strings.Contains(line, "settings put") && strings.Count(strings.Join(hostCalls, "\n"), "settings put") == 1 {
				// The put landed, then the budget ended. Returning nil
				// after the cancel must still count as success, or the
				// next try rewrites a row that is already disabled.
				if cancelWrite != nil {
					cancelWrite()
				}
				return "", nil
			}
			if callCtx != nil && callCtx.Err() != nil {
				t.Fatalf("later put inherited a spent write budget: %s", line)
			}
			return "", nil
		}}
		svc.applyRedroidFreezerDisable(context.Background(), resolved)
		settings, device := 0, 0
		for _, line := range hostCalls {
			switch {
			case strings.Contains(line, "settings put global cached_apps_freezer disabled"):
				settings++
			case strings.Contains(line, "device_config put activity_manager use_freezer false"):
				device++
			default:
				t.Fatalf("unexpected host call %q", line)
			}
		}
		if settings != 1 || device != 1 {
			t.Fatalf("settings=%d device_config=%d, want the landed settings row kept and the unstarted device_config row retried once:\n%s", settings, device, strings.Join(hostCalls, "\n"))
		}
	})
}

// A container created before the freezer puts existed must converge on the
// next open. Recreating it to change a setting would stop a running phone,
// and the shared binderfs bind is not a recreate reason either: swapping
// that mount is what a per-container binderfs would require, and that stays
// deferred. Reuse still writes both freezer rows, after boot_completed, and
// never removes the container.
func TestReusedRedroidWritesFreezerWithoutRecreate(t *testing.T) {
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID:    "tenant",
		DesktopUser: desktop.BotDesktopUser("alice", "bot_1"),
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
		Orientation: string(desktop.RedroidPortrait),
	})
	if err != nil {
		t.Fatal(err)
	}
	inspect := "true|" + resolved.Spec.Image + "|" + string(resolved.Kind) + "|" + string(resolved.Orient) + "|" + strconv.Itoa(resolved.ADBPort)
	var dockerCalls []string
	var hostCalls []string
	svc := &Service{
		redroidGPU: redroidGPUGuestProbe(),
		Run: func(_ context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			dockerCalls = append(dockerCalls, line)
			if args[0] == "inspect" {
				return inspect, nil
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
	spec := Spec{TenantID: "tenant", UserID: "alice", BotID: "bot_1", DesktopType: desktop.BotDesktopTypeAndroidPhone}
	if _, err := svc.openRedroidUnlocked(context.Background(), spec, resolved); err != nil {
		t.Fatal(err)
	}
	dockerJoined := strings.Join(dockerCalls, "\n")
	for _, forbidden := range []string{"\nrm ", " rm ", "\nrun ", " run ", "\nstart ", " start "} {
		if strings.Contains("\n"+dockerJoined, forbidden) {
			t.Fatalf("reused redroid was recreated or started:\n%s", dockerJoined)
		}
	}
	if strings.Contains(dockerJoined, "binderfs") || strings.Contains(dockerJoined, "mount") {
		t.Fatalf("reused redroid touched the shared binderfs bind:\n%s", dockerJoined)
	}
	host := strings.Join(hostCalls, "\n")
	bootAt := strings.Index(host, "boot_completed")
	freezerAt := strings.Index(host, "settings put global cached_apps_freezer disabled")
	deviceAt := strings.Index(host, "device_config put activity_manager use_freezer false")
	if bootAt < 0 || freezerAt < bootAt || deviceAt < freezerAt {
		t.Fatalf("reused redroid did not disable the freezer after boot_completed:\n%s", host)
	}
}

func TestOpenRedroidRestartsWedgedRunningContainer(t *testing.T) {
	prevWait := redroidRunningReconnectWait
	redroidRunningReconnectWait = 50 * time.Millisecond
	t.Cleanup(func() { redroidRunningReconnectWait = prevWait })

	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID:    "tenant",
		DesktopUser: desktop.BotDesktopUser("alice", "bot_1"),
		DesktopType: desktop.BotDesktopTypeAndroidTablet,
	})
	if err != nil {
		t.Fatal(err)
	}
	inspect := "true|" + resolved.Spec.Image + "|" + string(resolved.Kind) + "|" + string(resolved.Orient) + "|" + strconv.Itoa(resolved.ADBPort)
	restarted := false
	var dockerCalls []string
	var hostCalls []string
	svc := &Service{
		redroidGPU: redroidGPUGuestProbe(),
		Run: func(_ context.Context, args ...string) (string, error) {
			dockerCalls = append(dockerCalls, strings.Join(args, " "))
			if args[0] == "inspect" {
				return inspect, nil
			}
			if args[0] == "restart" {
				restarted = true
				return resolved.Container, nil
			}
			return "", nil
		},
		RunHost: func(ctx context.Context, args ...string) (string, error) {
			hostCalls = append(hostCalls, strings.Join(args, " "))
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return "connected to " + args[2], nil
			}
			if len(args) >= 4 && args[0] == "adb" && args[3] == "wait-for-device" && !restarted {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return "", nil
		},
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
	}
	spec := Spec{TenantID: "tenant", UserID: "alice", BotID: "bot_1", DesktopType: desktop.BotDesktopTypeAndroidTablet}
	sess, err := svc.openRedroidUnlocked(context.Background(), spec, resolved)
	if err != nil {
		t.Fatalf("expected wedged running redroid to self-heal via restart, got err=%v", err)
	}
	if !restarted {
		t.Fatalf("expected docker restart to be invoked, dockerCalls=%v", dockerCalls)
	}
	if sess.Display != desktop.RedroidADBSerial(resolved.ADBPort) {
		t.Fatalf("unexpected display %q", sess.Display)
	}
	if !strings.Contains(strings.Join(hostCalls, "\n"), "adb disconnect "+desktop.RedroidADBSerial(resolved.ADBPort)) {
		t.Fatalf("expected adb disconnect before restart, hostCalls=%v", hostCalls)
	}
}

func TestSaveAndroidShotWritesToDesktopPath(t *testing.T) {
	pngBytes := []byte("\x89PNG\r\n\x1a\nfake-android-shot")
	var writtenPath string
	var writtenBytes []byte
	svc := &Service{
		Run: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "inspect" {
				return "true", nil
			}
			return "", nil
		},
		RunCommand: func(_ context.Context, stdin io.Reader, args ...string) (string, int, error) {
			for i, a := range args {
				if a == "write" && i+1 < len(args) {
					writtenPath = args[i+1]
				}
			}
			if stdin != nil {
				writtenBytes, _ = io.ReadAll(stdin)
			}
			return "", 0, nil
		},
	}
	spec, err := normalize(Spec{TenantID: "tenant", UserID: desktop.BotDesktopUser("alice", "bot_1")})
	if err != nil {
		t.Fatal(err)
	}
	saved := svc.saveAndroidShot(context.Background(), spec, "coast-1.png", pngBytes)
	want := desktop.DesktopShotPath("coast-1.png")
	if saved != want {
		t.Fatalf("saved=%q, want %q", saved, want)
	}
	if writtenPath != want {
		t.Fatalf("writtenPath=%q, want %q", writtenPath, want)
	}
	if string(writtenBytes) != string(pngBytes) {
		t.Fatalf("writtenBytes=%q, want %q", string(writtenBytes), string(pngBytes))
	}
	if got := svc.saveAndroidShot(context.Background(), spec, "", pngBytes); got != "" {
		t.Fatalf("empty name should not save, got %q", got)
	}
}
