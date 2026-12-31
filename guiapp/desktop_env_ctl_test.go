package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

// desktopEnvCtlTestService is a desktop environment service with a
// signed-in account.
func desktopEnvCtlTestService(t *testing.T) *desktopEnvService {
	t.Helper()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	if svc == nil {
		t.Fatal("desktop environment service is unavailable")
	}
	return svc
}

// desktopEnvCtlPost sends one control request and reads the answer.
func desktopEnvCtlPost(t *testing.T, svc *desktopEnvService, body map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/ctl", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	svc.handleCtl(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ctl status %d body %s", rec.Code, rec.Body.String())
	}
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("ctl answer %q: %v", rec.Body.String(), err)
	}
	return out
}

// desktopEnvCtlHeld is the desktop user of the bot that holds the screen.
const desktopEnvCtlHeld = "alice::desk::bot-1"

// desktopEnvCtlHold makes bot-1 the holder of this computer's screen.
func desktopEnvCtlHold(t *testing.T, svc *desktopEnvService) {
	t.Helper()
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-1"); err != nil || !granted {
		t.Fatalf("hold %v granted %v", err, granted)
	}
}

// desktopEnvCtlPicture is a picture of a screen, with the given size.
func desktopEnvCtlPicture(t *testing.T, width, height int, shade uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.NRGBA{shade, shade, shade, 255}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// desktopEnvCtlShot is a capture of a screen that is twice its logical
// size, the way a retina screen photographs.
func desktopEnvCtlShot(t *testing.T, screenW, screenH int, shade uint8) desktopEnvShot {
	t.Helper()
	data := desktopEnvCtlPicture(t, screenW*2, screenH*2, shade)
	return desktopEnvShot{
		Data:         data,
		MIME:         "image/png",
		ScreenWidth:  screenW,
		ScreenHeight: screenH,
		ImageWidth:   screenW * 2,
		ImageHeight:  screenH * 2,
		Region:       desktop.ShotRegion{Width: screenW, Height: screenH},
		Scale:        2,
	}
}

func TestDesktopEnvCtlHubOpsKeepAnswering(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	for _, op := range []string{
		desktop.CtlBotState, desktop.CtlTakeoverBegin, desktop.CtlTakeoverEnd,
		desktop.CtlViewHold, desktop.CtlViewRelease, desktop.CtlDemoBegin,
		desktop.CtlDemoShot, desktop.CtlQRScan, desktop.CtlAndroidInput, "input_grant",
	} {
		out := desktopEnvCtlPost(t, svc, map[string]any{"request": map[string]any{"op": op}})
		if ok, _ := out["ok"].(bool); !ok {
			t.Fatalf("%s was refused: %+v", op, out)
		}
	}
}

func TestDesktopEnvCtlUnknownOpIsRefused(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	out := desktopEnvCtlPost(t, svc, map[string]any{"request": map[string]any{"op": "launch_missiles"}})
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("an unknown operation answered ok: %+v", out)
	}
	if reason, _ := out["error"].(string); !strings.Contains(reason, "not a desktop control operation") {
		t.Fatalf("error = %q", reason)
	}
}

func TestDesktopEnvCtlScreenOpsAreNotRefusedAsUnavailable(t *testing.T) {
	for _, op := range []string{
		desktop.CtlWindows, desktop.CtlWindow, desktop.CtlA11yProbe, desktop.CtlA11yAct,
	} {
		if reason, refused := desktopEnvCtlUnsupportedOps[op]; refused {
			t.Fatalf("%s is still refused: %s", op, reason)
		}
	}
}

func TestDesktopEnvCtlNeedsTheBotThatHoldsTheScreen(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlClipboardGet},
	})
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("a clipboard was read without a holder: %+v", out)
	}
	if reason, _ := out["error"].(string); !strings.Contains(reason, "not held by this bot") {
		t.Fatalf("error = %q", reason)
	}
	for _, op := range []string{desktop.CtlComputerStep, desktop.CtlWindows, desktop.CtlWindow, desktop.CtlA11yProbe, desktop.CtlA11yAct} {
		refused := desktopEnvCtlPost(t, svc, map[string]any{
			"user_id": desktopEnvCtlHeld,
			"request": map[string]any{"op": op, "kind": "type", "text": "hi", "do": "click", "id": float64(1)},
		})
		reason, _ := refused["error"].(string)
		if refused["ok"] != false || !strings.Contains(reason, "not held") {
			t.Fatalf("%s without a seat %#v", op, refused)
		}
	}
}

func TestDesktopEnvCtlClipboardReadAndWrite(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	stored := "hello 世界"
	oldRead, oldWrite := desktopEnvClipboardRead, desktopEnvClipboardWrite
	desktopEnvClipboardRead = func(*desktopEnvService) (string, error) { return stored, nil }
	desktopEnvClipboardWrite = func(_ *desktopEnvService, text string) error {
		stored = text
		return nil
	}
	t.Cleanup(func() {
		desktopEnvClipboardRead, desktopEnvClipboardWrite = oldRead, oldWrite
	})

	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlClipboardGet},
	})
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("clipboard read failed: %+v", out)
	}
	if text, _ := out["text"].(string); text != stored {
		t.Fatalf("text = %q want %q", text, stored)
	}

	out = desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlClipboardSet, "text": "新的内容"},
	})
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("clipboard write failed: %+v", out)
	}
	if stored != "新的内容" {
		t.Fatalf("clipboard = %q", stored)
	}
}

func TestDesktopEnvCtlClipboardImageIsRefused(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlClipboardGet, "type": "image"},
	})
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("an image clipboard answered ok: %+v", out)
	}
}

func TestDesktopEnvCtlScreenReportsTheGeometry(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 800, 600, 40), nil
	}
	t.Cleanup(func() { desktopEnvCaptureShot = oldCapture })

	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlScreen},
	})
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("screen read failed: %+v", out)
	}
	if width, _ := out["width"].(float64); int(width) != 800 {
		t.Fatalf("width = %v", out["width"])
	}
	if height, _ := out["height"].(float64); int(height) != 600 {
		t.Fatalf("height = %v", out["height"])
	}
	if scale, _ := out["scale"].(float64); scale != 2 {
		t.Fatalf("scale = %v", out["scale"])
	}
	if orientation, _ := out["orientation"].(string); orientation != "landscape" {
		t.Fatalf("orientation = %v", out["orientation"])
	}
}

func TestDesktopEnvCtlScreenDirectionUsesThePictureNotTheFarEdge(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvShot{
			MIME: "image/png", ScreenWidth: 3840, ScreenHeight: 1920,
			ImageWidth: 1080, ImageHeight: 1920, Scale: 1,
			Region: desktop.ShotRegion{X: 1920, Y: 0, Width: 1080, Height: 1920},
		}, nil
	}
	t.Cleanup(func() { desktopEnvCaptureShot = oldCapture })
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlScreen},
	})
	region, _ := out["region"].(map[string]any)
	if out["ok"] != true || out["orientation"] != "portrait" || out["width"] != float64(3840) || region["width"] != float64(1080) || region["x"] != float64(1920) {
		t.Fatalf("screen %#v", out)
	}
}

func TestDesktopEnvCtlScreenSkipsAnUnchangedPicture(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 400, 300, 90), nil
	}
	t.Cleanup(func() { desktopEnvCaptureShot = oldCapture })

	first := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlScreen, "capture": true},
	})
	picture, _ := first["image_base64"].(string)
	if picture == "" {
		t.Fatalf("no picture in the answer: %+v", first)
	}
	token, _ := first["frame_token"].(string)
	if token == "" {
		t.Fatalf("no frame token in the answer: %+v", first)
	}
	second := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlScreen, "capture": true, "frame_token": token},
	})
	if unchanged, _ := second["unchanged"].(bool); !unchanged {
		t.Fatalf("an unchanged screen was sent again: %+v", second)
	}
	if again, _ := second["image_base64"].(string); again != "" {
		t.Fatalf("an unchanged screen carried a picture: %+v", second)
	}
}

func TestDesktopEnvCtlWaitForAWindowIsRefused(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlWait, "for": "window", "title": "x"},
	})
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("a window wait answered ok: %+v", out)
	}
}

func TestDesktopEnvCtlWaitSeesTheScreenChange(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	calls := 0
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		calls++
		return desktopEnvCtlShot(t, 200, 150, uint8(20*calls)), nil
	}
	oldPoll := desktopEnvCtlPoll
	desktopEnvCtlPoll = 5 * time.Millisecond
	t.Cleanup(func() {
		desktopEnvCaptureShot = oldCapture
		desktopEnvCtlPoll = oldPoll
	})

	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlWait, "for": "change", "timeout": 5},
	})
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("the wait failed: %+v", out)
	}
	if changed, _ := out["changed"].(bool); !changed {
		t.Fatalf("the wait did not report a change: %+v", out)
	}
}

func TestDesktopEnvCtlWaitTimesOutOnAStillScreen(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 200, 150, 70), nil
	}
	oldPoll := desktopEnvCtlPoll
	desktopEnvCtlPoll = 5 * time.Millisecond
	t.Cleanup(func() {
		desktopEnvCaptureShot = oldCapture
		desktopEnvCtlPoll = oldPoll
	})

	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlWait, "for": "change", "timeout": 1},
	})
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("a still screen answered ok: %+v", out)
	}
	if timedOut, _ := out["timeout"].(bool); !timedOut {
		t.Fatalf("the wait did not report a timeout: %+v", out)
	}
}

func TestDesktopEnvCtlWithoutABotIsRefused(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	// The session was opened by a bot, so a request that names no bot is
	// not the bot that holds this computer.
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": "alice",
		"request": map[string]any{"op": desktop.CtlClipboardGet},
	})
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("a request without a bot answered ok: %+v", out)
	}
	if reason, _ := out["error"].(string); !strings.Contains(reason, "not held by this bot") {
		t.Fatalf("error = %q", reason)
	}
}

func TestDesktopEnvCtlWaitStopsWhenTheBotGoesAway(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 200, 150, 70), nil
	}
	oldPoll := desktopEnvCtlPoll
	desktopEnvCtlPoll = 20 * time.Millisecond
	t.Cleanup(func() {
		desktopEnvCaptureShot = oldCapture
		desktopEnvCtlPoll = oldPoll
	})

	raw, err := json.Marshal(map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlWait, "for": "change", "timeout": 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/ctl", strings.NewReader(string(raw))).WithContext(ctx)
	rec := httptest.NewRecorder()
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()
	svc.handleCtl(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ctl status %d body %s", rec.Code, rec.Body.String())
	}
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("a cancelled wait answered ok: %+v", out)
	}
	if reason, _ := out["error"].(string); !strings.Contains(reason, "cancelled") {
		t.Fatalf("error = %q", reason)
	}
}

func TestDesktopEnvCtlStatusCountsTheHoldersAndWatchers(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldDisplays := desktopEnvDisplays
	desktopEnvDisplays = func() ([]remote.DisplayInfo, error) {
		return []remote.DisplayInfo{{X: 0, Y: 0, Width: 1280, Height: 800, Primary: true}}, nil
	}
	t.Cleanup(func() { desktopEnvDisplays = oldDisplays })
	// A person looking at the screen through a viewer ticket.
	svc.rememberFrameTicket("ticket-1", frameTicket{BotID: "bot-1", Until: time.Now().Add(time.Minute)})

	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlStatus},
	})
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("the status failed: %+v", out)
	}
	// The holders are the bots that drive this computer, the viewers
	// are the people who look at it.
	if holders, _ := out["holders"].(float64); holders != 1 {
		t.Fatalf("holders = %v", out["holders"])
	}
	if viewers, _ := out["viewers"].(float64); viewers != 1 {
		t.Fatalf("viewers = %v", out["viewers"])
	}
	screen, _ := out["screen"].([]any)
	if len(screen) != 2 {
		t.Fatalf("screen = %v", out["screen"])
	}
	if width, _ := screen[0].(float64); int(width) != 1280 {
		t.Fatalf("screen width = %v", screen[0])
	}
}

func TestDesktopEnvCtlStatusIgnoresTheOtherComputer(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatalf("simulator hold %v granted %v", err, granted)
	}
	svc.rememberFrameTicket("ticket-host", frameTicket{BotID: "bot-1", Until: time.Now().Add(time.Minute)})
	svc.rememberFrameTicket("ticket-sim", frameTicket{BotID: "bot-sim", Target: iosSimTargetKind, Until: time.Now().Add(time.Minute)})

	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlStatus},
	})
	if holders, _ := out["holders"].(float64); holders != 1 {
		t.Fatalf("holders = %v", out["holders"])
	}
	if viewers, _ := out["viewers"].(float64); viewers != 1 {
		t.Fatalf("viewers = %v", out["viewers"])
	}
}

func TestDesktopEnvCtlStatusAnswersTheSimulatorHolder(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	svc.rememberFrameTicket("ticket-sim", frameTicket{BotID: "bot-sim", Target: iosSimTargetKind, Until: time.Now().Add(time.Minute)})
	svc.rememberFrameTicket("ticket-host", frameTicket{BotID: "bot-host", Until: time.Now().Add(time.Minute)})
	sim := &desktopEnvDevice{kind: iosSimTargetKind}

	out := desktopEnvCtlPostOn(t, svc, sim, map[string]any{
		"user_id": "alice::desk::bot-sim",
		"request": map[string]any{"op": desktop.CtlStatus},
	})
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("simulator status: %+v", out)
	}
	if holders, _ := out["holders"].(float64); holders != 1 {
		t.Fatalf("holders = %v", out["holders"])
	}
	if viewers, _ := out["viewers"].(float64); viewers != 1 {
		t.Fatalf("viewers = %v", out["viewers"])
	}

	screen := desktopEnvCtlPostOn(t, svc, sim, map[string]any{
		"user_id": "alice::desk::bot-sim",
		"request": map[string]any{"op": desktop.CtlScreen},
	})
	reason, _ := screen["error"].(string)
	if ok, _ := screen["ok"].(bool); ok || !strings.Contains(reason, "does not report a screen") {
		t.Fatalf("simulator screen: %+v", screen)
	}

	desktopEnvCtlHold(t, svc)
	hostAsk := desktopEnvCtlPostOn(t, svc, sim, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlStatus},
	})
	if reason, _ := hostAsk["error"].(string); !strings.Contains(reason, "not held") {
		t.Fatalf("console bot was answered about the simulator: %+v", hostAsk)
	}
	missed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": "alice::desk::bot-sim",
		"request": map[string]any{"op": desktop.CtlStatus},
	})
	if reason, _ := missed["error"].(string); !strings.Contains(reason, "not held") {
		t.Fatalf("simulator bot was answered about the host screen: %+v", missed)
	}
}

func desktopEnvCtlPostOn(t *testing.T, svc *desktopEnvService, dev *desktopEnvDevice, body map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/ctl", strings.NewReader(string(raw)))
	if dev != nil {
		req = req.WithContext(context.WithValue(req.Context(), desktopEnvDeviceKey{}, dev))
	}
	rec := httptest.NewRecorder()
	svc.handleCtl(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ctl status %d body %s", rec.Code, rec.Body.String())
	}
	out := map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDesktopEnvScreenshotCarriesTheGeometryHeaders(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	oldDisplays := desktopEnvDisplays
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 800, 600, 40), nil
	}
	desktopEnvDisplays = func() ([]remote.DisplayInfo, error) {
		return []remote.DisplayInfo{{X: 0, Y: 0, Width: 800, Height: 600, Primary: true}}, nil
	}
	t.Cleanup(func() {
		desktopEnvCaptureShot = oldCapture
		desktopEnvDisplays = oldDisplays
	})

	raw, err := json.Marshal(map[string]any{"user_id": desktopEnvCtlHeld})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/screenshot", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	svc.handleScreenshot(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("screenshot status %d body %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get(desktop.HeaderShotScreen); got != "800x600" {
		t.Fatalf("screen size header = %q", got)
	}
	if got := rec.Header().Get(desktop.HeaderShotImage); got != "1600x1200" {
		t.Fatalf("image size header = %q", got)
	}
	if got := rec.Header().Get(desktop.HeaderShotRegion); got != "0,0,800,600" {
		t.Fatalf("region header = %q", got)
	}
	shot, err := desktop.ParseShotHeaders(rec.Header().Get, rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if shot.Scale != 2 {
		t.Fatalf("the hub read scale %v", shot.Scale)
	}
	// The bot clicks in picture pixels; the hub turns them into the
	// screen units the input simulator drives.
	if x, y := shot.ToScreen(800, 600); x != 400 || y != 300 {
		t.Fatalf("the middle of the picture landed on %d,%d", x, y)
	}
}

func TestDesktopEnvScreenshotHonoursTheRequestedSize(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 800, 600, 40), nil
	}
	t.Cleanup(func() { desktopEnvCaptureShot = oldCapture })

	raw, err := json.Marshal(map[string]any{"user_id": desktopEnvCtlHeld, "max_width": 400})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/screenshot", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	svc.handleScreenshot(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("screenshot status %d body %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get(desktop.HeaderShotImage); got != "400x300" {
		t.Fatalf("image size header = %q", got)
	}
	shot, err := desktop.ParseShotHeaders(rec.Header().Get, rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if shot.Scale != 0.5 {
		t.Fatalf("the hub read scale %v", shot.Scale)
	}
}

// A crop that runs past the edge of the screen must report the
// rectangle it really cut. The hub turns the picture's pixels into
// screen units with that rectangle, so a longer one would send every
// click twice as far from where the bot looked.
func TestDesktopEnvScreenshotCropReportsTheRectangleItCut(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 800, 600, 40), nil
	}
	t.Cleanup(func() { desktopEnvCaptureShot = oldCapture })

	raw, err := json.Marshal(map[string]any{
		"user_id": desktopEnvCtlHeld,
		"region":  map[string]any{"x": 600, "y": 0, "width": 400, "height": 300},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/screenshot", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	svc.handleScreenshot(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("screenshot status %d body %s", rec.Code, rec.Body.String())
	}
	// The screen is 800 wide, so only 200 of the asked 400 are there.
	if got := rec.Header().Get(desktop.HeaderShotRegion); got != "600,0,200,300" {
		t.Fatalf("region header = %q", got)
	}
	if got := rec.Header().Get(desktop.HeaderShotImage); got != "400x600" {
		t.Fatalf("image size header = %q", got)
	}
	shot, err := desktop.ParseShotHeaders(rec.Header().Get, rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if shot.Scale != 2 {
		t.Fatalf("the hub read scale %v", shot.Scale)
	}
	// The middle of the crop is the middle of the rectangle it cut.
	if x, y := shot.ToScreen(200, 300); x != 700 || y != 150 {
		t.Fatalf("the middle of the crop landed on %d,%d", x, y)
	}
}

// A crop of another display is not a crop: this computer cannot serve
// it, and saying so beats a picture of the wrong screen.
func TestDesktopEnvScreenshotRefusesARegionOutsideTheScreen(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 800, 600, 40), nil
	}
	t.Cleanup(func() { desktopEnvCaptureShot = oldCapture })

	raw, err := json.Marshal(map[string]any{
		"user_id": desktopEnvCtlHeld,
		"region":  map[string]any{"x": 2000, "y": 0, "width": 100, "height": 100},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/screenshot", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	svc.handleScreenshot(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("screenshot status %d body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "outside this computer's screen") {
		t.Fatalf("the answer does not say why: %s", rec.Body.String())
	}
}

// The pointer cannot be drawn into the picture, so the request is
// refused instead of answered with a picture without it.
func TestDesktopEnvScreenshotRefusesToDrawTheCursor(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 800, 600, 40), nil
	}
	t.Cleanup(func() { desktopEnvCaptureShot = oldCapture })

	raw, err := json.Marshal(map[string]any{"user_id": desktopEnvCtlHeld, "cursor": true})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/screenshot", strings.NewReader(string(raw)))
	rec := httptest.NewRecorder()
	svc.handleScreenshot(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("screenshot status %d body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "mouse pointer") {
		t.Fatalf("the answer does not say why: %s", rec.Body.String())
	}
}

// A wait stops when the person takes the computer back: the bot must
// not keep photographing a screen it no longer drives.
func TestDesktopEnvCtlWaitStopsWhenTheHoldIsGone(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldCapture := desktopEnvCaptureShot
	desktopEnvCaptureShot = func(*desktopEnvService) (desktopEnvShot, error) {
		return desktopEnvCtlShot(t, 200, 150, 70), nil
	}
	oldPoll := desktopEnvCtlPoll
	desktopEnvCtlPoll = 20 * time.Millisecond
	t.Cleanup(func() {
		desktopEnvCaptureShot = oldCapture
		desktopEnvCtlPoll = oldPoll
	})
	go func() {
		time.Sleep(60 * time.Millisecond)
		svc.lock.Release("bot-1")
	}()

	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlWait, "for": "change", "timeout": 5},
	})
	if ok, _ := out["ok"].(bool); ok {
		t.Fatalf("a wait on a released screen answered ok: %+v", out)
	}
	if reason, _ := out["error"].(string); !strings.Contains(reason, "not held by this bot") {
		t.Fatalf("error = %q", reason)
	}
}

// The fingerprint has to notice a small change: a typed character or a
// toast is a change of the screen.
func TestDesktopEnvFingerprintSeesASmallChange(t *testing.T) {
	plain := image.NewNRGBA(image.Rect(0, 0, 200, 150))
	draw.Draw(plain, plain.Bounds(), &image.Uniform{C: color.NRGBA{200, 200, 200, 255}}, image.Point{}, draw.Src)
	marked := image.NewNRGBA(image.Rect(0, 0, 200, 150))
	draw.Draw(marked, marked.Bounds(), &image.Uniform{C: color.NRGBA{200, 200, 200, 255}}, image.Point{}, draw.Src)
	draw.Draw(marked, image.Rect(5, 5, 11, 11), &image.Uniform{C: color.NRGBA{10, 10, 10, 255}}, image.Point{}, draw.Src)
	encode := func(img image.Image) []byte {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	before, err := desktopEnvShotFingerprint(encode(plain))
	if err != nil {
		t.Fatal(err)
	}
	after, err := desktopEnvShotFingerprint(encode(marked))
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("a small change on the screen was not noticed")
	}
}

// The geometry names the display the picture shows, and the screen size
// is the extent that display reaches, so the hub's clamp cannot move a
// valid click to another screen.
func TestDesktopEnvShotGeometryFollowsThePrimaryDisplay(t *testing.T) {
	oldDisplays := desktopEnvDisplays
	desktopEnvDisplays = func() ([]remote.DisplayInfo, error) {
		return []remote.DisplayInfo{
			{X: 0, Y: 0, Width: 1920, Height: 1080},
			{X: 1920, Y: 0, Width: 1920, Height: 1080, Primary: true},
		}, nil
	}
	t.Cleanup(func() { desktopEnvDisplays = oldDisplays })

	region, width, height, scale := desktopEnvShotGeometry(1920, 1080)
	if region != (desktop.ShotRegion{X: 1920, Y: 0, Width: 1920, Height: 1080}) {
		t.Fatalf("region = %+v", region)
	}
	if width != 3840 || height != 1080 {
		t.Fatalf("screen = %dx%d", width, height)
	}
	if scale != 1 {
		t.Fatalf("scale = %v", scale)
	}
}

func TestDesktopEnvHostShotSingleFlightCoalescesAndTimesOut(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	var buf bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())

	oldPNG := desktopEnvHostPNG
	oldDisplays := desktopEnvDisplays
	t.Cleanup(func() {
		desktopEnvHostPNG = oldPNG
		desktopEnvDisplays = oldDisplays
	})
	desktopEnvDisplays = func() ([]remote.DisplayInfo, error) {
		return []remote.DisplayInfo{{X: 0, Y: 0, Width: 16, Height: 16, Primary: true}}, nil
	}

	// 1. Concurrent callers coalesce onto a single OS capture call.
	var calls atomic.Int32
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	desktopEnvHostPNG = func() (string, error) {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-gate
		return encoded, nil
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	shots := make([]desktopEnvShot, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			shots[idx], errs[idx] = svc.captureHostShotWithTimeout(2 * time.Second)
		}(i)
	}
	<-started
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("concurrent captures invoked OS shot %d times, want 1", got)
	}
	for i := 0; i < 2; i++ {
		if errs[i] != nil || len(shots[i].Data) == 0 {
			t.Fatalf("caller %d failed: err=%v len=%d", i, errs[i], len(shots[i].Data))
		}
	}

	// 2. A stalled OS capture times out promptly without leaking extra capture calls.
	releaseHung := make(chan struct{})
	hungDone := make(chan struct{})
	calls.Store(0)
	desktopEnvHostPNG = func() (string, error) {
		defer close(hungDone)
		calls.Add(1)
		<-releaseHung
		return encoded, nil
	}
	if _, err := svc.captureHostShotWithTimeout(40 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if _, err := svc.captureHostShotWithTimeout(40 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected second waiter timeout error, got %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("hung capture launched %d OS calls, want 1", got)
	}
	close(releaseHung)
	<-hungDone
	// Wait briefly for the single-flight defer to clear desktopEnvShotActive.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		desktopEnvShotMu.Lock()
		active := desktopEnvShotActive
		desktopEnvShotMu.Unlock()
		if active == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
}
