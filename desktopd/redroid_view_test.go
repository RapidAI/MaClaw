package desktopd

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func newRedroidViewService() *Service {
	return &Service{
		AdvertiseHost: "docker.example",
		Run: func(_ context.Context, args ...string) (string, error) {
			// containerRunning inspects by name: only a redroid container
			// is ever up in these tests.
			if args[0] == "inspect" && strings.Contains(args[len(args)-1], "redroid") {
				return "true", nil
			}
			if args[0] == "inspect" {
				return "", fmt.Errorf("%w: no such container", ErrDocker)
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "adb" {
				for _, arg := range args {
					if arg == "screencap" {
						return "\x89PNG\r\n\x1a\nframe-bytes", nil
					}
				}
				return "connected to " + args[len(args)-1], nil
			}
			return "", nil
		},
	}
}

func rememberPhoneDisplay(t *testing.T, s *Service) desktop.RedroidResolved {
	t.Helper()
	desktopUser := desktop.BotDesktopUser("alice", "bot_1")
	resolved, err := desktop.NormalizeRedroidSpec(desktop.RedroidSpec{
		TenantID: "tenant-a", DesktopUser: desktopUser,
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.rememberRedroidDisplay(Spec{TenantID: "tenant-a", UserID: "alice", BotID: "bot_1"}, resolved)
	return resolved
}

// op=screen with capture answers the device facts and the current frame;
// without capture it stays an info read. This is the 电脑-tab viewer's feed.
func TestRedroidScreenCtlCaptureReturnsTheFrame(t *testing.T) {
	svc := newRedroidViewService()
	rememberPhoneDisplay(t, svc)
	perBotUser := desktop.BotDesktopUser("alice", "bot_1")

	out, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op":      desktop.CtlScreen,
		"capture": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out["desktop_type"] != desktop.BotDesktopTypeAndroidPhone || out["device_name"] != "手机" {
		t.Fatalf("device facts %#v", out)
	}
	raw, _ := out["image_base64"].(string)
	if got, _ := base64.StdEncoding.DecodeString(raw); string(got) != "\x89PNG\r\n\x1a\nframe-bytes" {
		t.Fatalf("frame base64 %q", raw)
	}
	if out["mime"] != "image/png" {
		t.Fatalf("mime %#v", out["mime"])
	}

	// The plain screen read stays an info read.
	out, err = svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{"op": desktop.CtlScreen})
	if err != nil {
		t.Fatal(err)
	}
	if _, has := out["image_base64"]; has {
		t.Fatalf("plain screen carried a frame %#v", out["image_base64"])
	}
}

// ViewState answers from the redroid container: running with no page and
// the device fields. The Linux container is never consulted.
func TestViewStateAnswersTheRedroidContainer(t *testing.T) {
	svc := newRedroidViewService()
	rememberPhoneDisplay(t, svc)
	perBotUser := desktop.BotDesktopUser("alice", "bot_1")

	session, err := svc.ViewState(context.Background(), Spec{TenantID: "tenant-a", UserID: perBotUser})
	if err != nil {
		t.Fatal(err)
	}
	if session.State != DesktopRunning || session.Novnc != "" {
		t.Fatalf("redroid view state=%q novnc=%q", session.State, session.Novnc)
	}
	if session.DesktopType != desktop.BotDesktopTypeAndroidPhone || session.DeviceName != "手机" {
		t.Fatalf("device fields %#v", session)
	}
	if session.Width != 1080 || session.Height != 2400 {
		t.Fatalf("portrait frame %dx%d", session.Width, session.Height)
	}

	// A stopped container is asleep, the way the GUI offers 唤醒.
	svc2 := newRedroidViewService()
	svc2.Run = func(_ context.Context, args ...string) (string, error) {
		return "", fmt.Errorf("%w: no such container", ErrDocker)
	}
	rememberPhoneDisplay(t, svc2)
	session, err = svc2.ViewState(context.Background(), Spec{TenantID: "tenant-a", UserID: perBotUser})
	if err != nil {
		t.Fatal(err)
	}
	if session.State != DesktopAsleep {
		t.Fatalf("stopped redroid state=%q", session.State)
	}
}

// A desktopd restart loses the redroid memory. The view request carries the
// bound desktop_type, so the record re-seeds from the live container and the
// viewer never lands on the owner's Linux branch.
func TestViewStateReSeedsRedroidAfterRestart(t *testing.T) {
	svc := newRedroidViewService()
	perBotUser := desktop.BotDesktopUser("alice", "bot_1")

	session, err := svc.ViewState(context.Background(), Spec{TenantID: "tenant-a", UserID: perBotUser, DesktopType: desktop.BotDesktopTypeAndroidPhone})
	if err != nil {
		t.Fatal(err)
	}
	if session.State != DesktopRunning || session.DesktopType != desktop.BotDesktopTypeAndroidPhone {
		t.Fatalf("re-seeded view state=%q kind=%q", session.State, session.DesktopType)
	}
	if _, ok := svc.redroidDisplayOf("tenant-a", perBotUser); !ok {
		t.Fatalf("redroid record was not re-seeded")
	}

	// Without the kind and without a record there is nothing redroid here:
	// the Linux fallthrough answers asleep for the (missing) Linux container.
	svc3 := newRedroidViewService()
	session, err = svc3.ViewState(context.Background(), Spec{TenantID: "tenant-a", UserID: perBotUser})
	if err != nil {
		t.Fatal(err)
	}
	if session.State != DesktopAsleep {
		t.Fatalf("unknown user state=%q", session.State)
	}
}

// Human touches ride adb shell input. Coordinates are device pixels the
// viewer read from the frame answer; nothing is rescaled here.
func TestRedroidInputCtlInjectsTouches(t *testing.T) {
	var hostCalls []string
	svc := newRedroidViewService()
	svc.RunHost = func(_ context.Context, args ...string) (string, error) {
		hostCalls = append(hostCalls, strings.Join(args, " "))
		return "", nil
	}
	rememberPhoneDisplay(t, svc)
	perBotUser := desktop.BotDesktopUser("alice", "bot_1")

	out, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op": desktop.CtlAndroidInput, "action": "tap", "x": 100.0, "y": 200.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if out["ok"] != true || out["desktop_type"] != desktop.BotDesktopTypeAndroidPhone {
		t.Fatalf("tap answer %#v", out)
	}
	if !strings.Contains(strings.Join(hostCalls, " "), "input tap 100 200") {
		t.Fatalf("tap adb args %v", hostCalls)
	}

	hostCalls = nil
	_, err = svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op": desktop.CtlAndroidInput, "action": "swipe",
		"x1": 10.0, "y1": 20.0, "x2": 300.0, "y2": 400.0, "duration_ms": 150.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(hostCalls, " "), "input swipe 10 20 300 400 150") {
		t.Fatalf("swipe adb args %v", hostCalls)
	}

	hostCalls = nil
	_, err = svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op": desktop.CtlAndroidInput, "action": "text", "text": "hello world",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(hostCalls, " "), "input text hello%sworld") {
		t.Fatalf("text adb args %v", hostCalls)
	}

	hostCalls = nil
	_, err = svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op": desktop.CtlAndroidInput, "action": "key", "code": 4.0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(hostCalls, " "), "input keyevent 4") {
		t.Fatalf("key adb args %v", hostCalls)
	}

	// Refusals: CJK cannot ride input text, and every device-shell
	// metacharacter is rejected — adb joins the argv and the Android shell
	// re-parses the line, so `;` would run a second command inside the bot's
	// container and a lone quote breaks it.
	hostCalls = nil
	for _, bad := range []string{"a;b", "it's", "a(b", "#foo", "~x", "a|b", "a&b", "$x", "`x", "a*b"} {
		if _, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
			"op": desktop.CtlAndroidInput, "action": "text", "text": bad,
		}); err == nil {
			t.Fatalf("shell-hostile text %q accepted", bad)
		}
	}
	if _, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op": desktop.CtlAndroidInput, "action": "text", "text": "你好",
	}); err == nil {
		t.Fatalf("cjk text accepted")
	}
	if _, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op": desktop.CtlAndroidInput, "action": "drag",
	}); err == nil {
		t.Fatalf("unknown action accepted")
	}
	if _, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op": desktop.CtlAndroidInput, "action": "tap", "x": 1.5, "y": 2.0,
	}); err == nil {
		t.Fatalf("fractional coordinate accepted")
	}
	if len(hostCalls) != 0 {
		t.Fatalf("refused inputs still ran adb %v", hostCalls)
	}

	// The inert set rides through unchanged, spaces already %s-escaped.
	for _, good := range []string{"a.b-c_d@e%f=g,h", "hello%sworld", "P@ssw0rd1"} {
		if _, err := svc.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
			"op": desktop.CtlAndroidInput, "action": "text", "text": good,
		}); err != nil {
			t.Fatalf("inert text %q refused: %v", good, err)
		}
	}

	// A bot without a remembered redroid display never answers here.
	svc2 := newRedroidViewService()
	if _, err := svc2.Ctl(context.Background(), "tenant-a", perBotUser, "", map[string]any{
		"op": desktop.CtlAndroidInput, "action": "tap", "x": 1.0, "y": 2.0,
	}); err == nil {
		t.Fatalf("linux desktop answered an android input")
	}
}

// A redroid screen cannot blank itself; the nudge answers not-up instead of
// running xset inside the Android container.
func TestNudgeSessionSkipsRedroid(t *testing.T) {
	svc := newRedroidViewService()
	rememberPhoneDisplay(t, svc)
	perBotUser := desktop.BotDesktopUser("alice", "bot_1")

	err := svc.NudgeSession(context.Background(), Spec{TenantID: "tenant-a", UserID: perBotUser})
	if err != errScreenNotUp {
		t.Fatalf("nudge err=%v", err)
	}
}
