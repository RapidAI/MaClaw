package desktopd

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// newFrameTestService is a service whose device answers every screencap
// with the same picture. The counter says how many captures ran, the flag
// says whether the device answers at all.
func newFrameTestService(captures *atomic.Int32, offline *atomic.Bool) *Service {
	svc := &Service{
		AdvertiseHost: "docker.example",
		Run: func(_ context.Context, args ...string) (string, error) {
			if args[0] == "inspect" && strings.Contains(args[len(args)-1], "redroid") {
				return "true", nil
			}
			return "", nil
		},
	}
	svc.RunHostBytes = func(_ context.Context, args ...string) ([]byte, string, error) {
		captures.Add(1)
		if offline.Load() {
			return nil, "device offline", fmt.Errorf("screencap failed")
		}
		return []byte(redroidTestPNG()), "", nil
	}
	return svc
}

// newGatedFrameTestService is a service whose device answers the first
// screencap at once and every later one only after the test opens the
// gate. A poll that waited for the device would be stuck behind the gate,
// and the gate says so instead of letting a slow poll pass unnoticed.
func newGatedFrameTestService(captures *atomic.Int32, gate <-chan struct{}) *Service {
	svc := &Service{
		AdvertiseHost: "docker.example",
		Run: func(_ context.Context, args ...string) (string, error) {
			if args[0] == "inspect" && strings.Contains(args[len(args)-1], "redroid") {
				return "true", nil
			}
			return "", nil
		},
	}
	svc.RunHostBytes = func(_ context.Context, args ...string) ([]byte, string, error) {
		if captures.Load() > 0 {
			// Not the first capture: the device is slow until the
			// test opens the gate.
			select {
			case <-gate:
			case <-time.After(2 * time.Second):
				return nil, "", fmt.Errorf("the device did not answer")
			}
		}
		captures.Add(1)
		return []byte(redroidTestPNG()), "", nil
	}
	return svc
}

func framePoll(t *testing.T, svc *Service, token string) map[string]any {
	t.Helper()
	request := map[string]any{
		"op": desktop.CtlScreen, "capture": true, "format": "jpeg", "quality": 75,
	}
	if token != "" {
		request["frame_token"] = token
	}
	out, ok, err := svc.redroidScreenCtl(context.Background(),
		Spec{TenantID: "tenant-a", UserID: "alice", BotID: "bot_1"}, request)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("the screen op was not answered")
	}
	return out
}

// A poll that follows a poll is answered from the picture the device
// already gave. The viewer waits for the device once, not on every poll.
func TestRedroidViewerFrameServesTheCachedPicture(t *testing.T) {
	var captures atomic.Int32
	gate := make(chan struct{})
	svc := newGatedFrameTestService(&captures, gate)
	resolved := rememberPhoneDisplay(t, svc)
	// The background refresh is off in a test binary. Turn it on for this
	// test and wait for the capture, so no goroutine outlives the test.
	restore := redroidFrameRefreshAllowed
	redroidFrameRefreshAllowed = true
t.Cleanup(func() { redroidFrameRefreshAllowed = restore })
	// The gate is opened once the poll has proved that it does not wait
	// for the device. A test that fails before that opens it anyway, so
	// no capture is left waiting.
	release := func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}
	t.Cleanup(release)

	first := framePoll(t, svc, "")
	picture, _ := first["image_base64"].(string)
	if picture == "" {
		t.Fatalf("the first poll has no picture: %v", first)
	}
	// The viewer gets the JPEG of the capture. The PNG of an
	// animating phone screen is an 878 KB picture against a 163 KB
	// JPEG (measured on the production phone) and this route crosses
	// the internet to the viewer, so the smaller picture is the one
	// that arrives sooner.
	if first["mime"] != "image/jpeg" {
		t.Fatalf("mime %#v", first["mime"])
	}
	raw, err := base64.StdEncoding.DecodeString(picture)
	if err != nil || desktop.SniffImageMIME(raw) != "image/jpeg" {
		t.Fatalf("the viewer frame is not a jpeg")
	}
	if first["frame_state"] != "live" {
		t.Fatalf("frame_state %v", first["frame_state"])
	}
	if token, _ := first["frame_token"].(string); token == "" {
		t.Fatal("the first poll has no frame token")
	}
	if got := captures.Load(); got != 1 {
		t.Fatalf("captures %d, want 1", got)
	}

	store := svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort)

	// The second poll is answered from the picture in hand. The device is
	// slow behind the gate, so a poll that waited for it would fail
	// instead of passing unnoticed.
	second := framePoll(t, svc, "")
	if got, _ := second["image_base64"].(string); got != picture {
		t.Fatal("the cached picture changed")
	}
	if got := captures.Load(); got != 1 {
		t.Fatalf("the second poll waited for a screencap: %d captures", got)
	}

	// The refresh behind the poll does run: the device is photographed
	// again without the viewer waiting for it. The gate is opened, the
	// capture finishes, and the picture is published.
	//
	// The wait is on the store's count of equal screens, not on the
	// picture's clock: two captures can land in the same tick of a
	// coarse system clock (this machine's clock ticks about every half a
	// millisecond), and a picture whose timestamp did not move would
	// otherwise look like a refresh that never happened.
	release()
	deadline := time.Now().Add(5 * time.Second)
	for {
		store.mu.Lock()
		published := store.frame.stable > 0
		store.mu.Unlock()
		if published && !store.isRefreshing() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the picture was never refreshed: %d captures", captures.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := captures.Load(); got < 2 {
		t.Fatalf("the picture was never refreshed: %d captures", got)
	}
}

// A screen that did not change is not sent twice. The viewer sends the
// token of the picture it holds and gets a small answer back.
func TestRedroidViewerFrameSkipsAnUnchangedScreen(t *testing.T) {
	var captures atomic.Int32
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	rememberPhoneDisplay(t, svc)

	first := framePoll(t, svc, "")
	token, _ := first["frame_token"].(string)
	if token == "" {
		t.Fatal("the first poll has no frame token")
	}
	second := framePoll(t, svc, token)
	if second["unchanged"] != true {
		t.Fatalf("an unchanged screen was not reported: %v", second)
	}
	if picture, _ := second["image_base64"].(string); picture != "" {
		t.Fatal("an unchanged screen was sent again")
	}
	if second["frame_state"] != "live" {
		t.Fatalf("frame_state %v", second["frame_state"])
	}
}

// A device that stopped answering is a stale picture, not a live one. The
// last picture stays; the viewer is told it is not live.
func TestRedroidViewerFrameReportsAStaleScreen(t *testing.T) {
	var captures atomic.Int32
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	resolved := rememberPhoneDisplay(t, svc)

	first := framePoll(t, svc, "")
	if first["frame_state"] != "live" {
		t.Fatalf("frame_state %v", first["frame_state"])
	}
	// The device goes away and the picture ages out of the fresh window.
	offline.Store(true)
	store := svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort)
	store.mu.Lock()
	store.frame.at = time.Now().Add(-time.Hour)
	store.mu.Unlock()

	second := framePoll(t, svc, "")
	if second["frame_state"] != "stale" {
		t.Fatalf("a dead device was reported live: %v", second["frame_state"])
	}
	if picture, _ := second["image_base64"].(string); picture == "" {
		t.Fatal("the last picture was dropped")
	}
}

// A poll must not wait for the device, not even when the picture it
// holds is older than the fresh window. A capture costs more than the poll
// interval, so a poll that waited for one would make the next poll wait
// too, and the slow path would keep itself alive.
func TestRedroidViewerFrameNeverWaitsForAnOldPicture(t *testing.T) {
	var captures atomic.Int32
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	resolved := rememberPhoneDisplay(t, svc)

	first := framePoll(t, svc, "")
	picture, _ := first["image_base64"].(string)
	if picture == "" {
		t.Fatal("the first poll has no picture")
	}
	// The viewer was away: the picture it holds is older than the window.
	store := svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort)
	store.mu.Lock()
	store.frame.at = time.Now().Add(-redroidFrameFreshWindow - time.Second)
	store.mu.Unlock()

	started := time.Now()
	second := framePoll(t, svc, "")
	elapsed := time.Since(started)
	if got, _ := second["image_base64"].(string); got != picture {
		t.Fatal("the cached picture changed")
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("the poll waited for the device: %s", elapsed)
	}
	if got := captures.Load(); got != 1 {
		t.Fatalf("the poll photographed the device: %d captures", got)
	}
	if second["frame_state"] != "live" {
		t.Fatalf("frame_state %v", second["frame_state"])
	}
}

// A picture that is already older than a viewer accepts is captured right
// away. Resting on top of it would only make it older.
func TestRedroidViewerFrameHurryCoversAnOldPicture(t *testing.T) {
	var captures atomic.Int32
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	resolved := rememberPhoneDisplay(t, svc)

	framePoll(t, svc, "")
	store := svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort)
	store.mu.Lock()
	store.frame.at = time.Now().Add(-redroidFrameFreshWindow - time.Second)
	// A device that failed is tried less often: the rest before the
	// capture would be the longest one.
	store.frame.failures = 3
	store.mu.Unlock()

	started := time.Now()
	svc.refreshRedroidViewerFrame(store, redroidDisplay{
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
		Serial:      "127.0.0.1:1", ADBPort: resolved.ADBPort,
	}, redroidViewerJPEGQuality)
	elapsed := time.Since(started)
	if elapsed >= redroidFrameMaxRefreshGap {
		t.Fatalf("the old picture waited for the rest: %s", elapsed)
	}
	if captures.Load() < 2 {
		t.Fatalf("the old picture was not captured: %d captures", captures.Load())
	}
}

// A container that came back on another adb port starts a new picture: the
// old one belongs to a device that is gone.
func TestRedroidFrameStoreResetsForANotherDevice(t *testing.T) {
	var captures atomic.Int32
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	resolved := rememberPhoneDisplay(t, svc)

	framePoll(t, svc, "")
	store := svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort)
	if len(store.frame.jpeg) == 0 {
		t.Fatal("the store has no picture")
	}
	svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort+1)
	if len(store.frame.jpeg) != 0 {
		t.Fatal("the picture of another device was kept")
	}
}

// A hung adb must not hold the device lock, and the viewer with it, for
// the whole request.
func TestRedroidCaptureTimeoutBoundsAHungDevice(t *testing.T) {
	restore := redroidCaptureTimeout
	restoreInteractive := redroidInteractiveCaptureTimeout
	redroidCaptureTimeout = 80 * time.Millisecond
	redroidInteractiveCaptureTimeout = 80 * time.Millisecond
	defer func() {
		redroidCaptureTimeout = restore
		redroidInteractiveCaptureTimeout = restoreInteractive
	}()

	svc := &Service{}
	svc.RunHostBytes = func(ctx context.Context, _ ...string) ([]byte, string, error) {
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	started := time.Now()
	if _, err := svc.captureRedroidScreen(context.Background(), 22222); err == nil {
		t.Fatal("a hung device was answered")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("the capture ran for %s", elapsed)
	}
}

// The background refresh must not take the device from a person or a
// Computer Use shot that is already waiting for it.
func TestADBSerialGateLetsAnInteractiveCaptureGoFirst(t *testing.T) {
	gate := &adbSerialGate{}
	release := make(chan struct{})
	backgroundHeld := make(chan struct{})
	go func() {
		if err := gate.acquire(context.Background(), true); err != nil {
			return
		}
		close(backgroundHeld)
		<-release
		gate.release()
	}()
	select {
	case <-backgroundHeld:
	case <-time.After(2 * time.Second):
		t.Fatal("the background capture did not take the device")
	}

	interactive := make(chan struct{})
	go func() {
		if err := gate.acquire(context.Background(), false); err != nil {
			return
		}
		close(interactive)
		gate.release()
	}()
	// Give the interactive waiter time to queue.
	time.Sleep(50 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := gate.acquire(ctx, true); err == nil {
		t.Fatal("a background capture took the device from an interactive request")
	}

	close(release)
	select {
	case <-interactive:
	case <-time.After(2 * time.Second):
		t.Fatal("the interactive capture never got the device")
	}
}

// A still screen is photographed less often. The picture does not change,
// so the extra captures only cost the device and the host. A screen that
// is changing is photographed as fast as the device allows.
func TestRedroidFrameRefreshGapBacksOffForAStillScreen(t *testing.T) {
	if got := redroidFrameRefreshGapFor(redroidFrameActiveGap, 0); got != redroidFrameActiveGap {
		t.Fatalf("a changing screen gap %s", got)
	}
	if got := redroidFrameRefreshGapFor(redroidFrameActiveGap, 1); got != redroidFrameRefreshGap {
		t.Fatalf("a still screen gap %s", got)
	}
	if got := redroidFrameRefreshGapFor(redroidFrameActiveGap, 2); got <= redroidFrameRefreshGap {
		t.Fatalf("a still screen backs off: %s", got)
	}
	if got := redroidFrameRefreshGapFor(redroidFrameActiveGap, 9); got != redroidFrameMaxRefreshGap {
		t.Fatalf("the gap did not stop at %s: %s", redroidFrameMaxRefreshGap, got)
	}
	// The operator's rest replaces the active gap, not the ladder.
	if got := redroidFrameRefreshGapFor(120*time.Millisecond, 0); got != 120*time.Millisecond {
		t.Fatalf("the operator gap %s", got)
	}
	if got := redroidFrameRefreshGapFor(120*time.Millisecond, 1); got != redroidFrameRefreshGap {
		t.Fatalf("the operator gap replaced the ladder: %s", got)
	}
}

// The operator's rest is read from the environment. Empty is the fastest
// cadence; a broken value is not a reason to refuse the service.
func TestRedroidFrameGapFromEnv(t *testing.T) {
	if got := RedroidFrameGapFromEnv(""); got != 0 {
		t.Fatalf("an empty setting is a gap %s", got)
	}
	if got := RedroidFrameGapFromEnv("150"); got != 150*time.Millisecond {
		t.Fatalf("the gap %s", got)
	}
	if got := RedroidFrameGapFromEnv("-5"); got != 0 {
		t.Fatalf("a negative gap %s", got)
	}
	if got := RedroidFrameGapFromEnv("soon"); got != 0 {
		t.Fatalf("a broken gap %s", got)
	}
}

// A device that stopped answering must not stall the poll. The last
// picture stays and is reported as not live; the next attempt runs in the
// background.
func TestRedroidViewerFrameDoesNotBlockAfterAFailedCapture(t *testing.T) {
	var captures atomic.Int32
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	resolved := rememberPhoneDisplay(t, svc)

	first := framePoll(t, svc, "")
	if first["frame_state"] != "live" {
		t.Fatalf("frame_state %v", first["frame_state"])
	}
	offline.Store(true)
	store := svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort)
	store.mu.Lock()
	store.frame.at = time.Now().Add(-time.Hour)
	store.mu.Unlock()

	started := time.Now()
	second := framePoll(t, svc, "")
	elapsed := time.Since(started)
	if second["frame_state"] != "stale" {
		t.Fatalf("a dead device was reported live: %v", second["frame_state"])
	}
	if picture, _ := second["image_base64"].(string); picture == "" {
		t.Fatal("the last picture was dropped")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("the poll waited for the dead device: %s", elapsed)
	}
}

// A screen that did not change keeps the picture the viewer holds: the
// token is the same and the bytes are not sent again.
func TestRedroidViewerFrameKeepsTheTokenOfAStillScreen(t *testing.T) {
	var captures atomic.Int32
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	resolved := rememberPhoneDisplay(t, svc)

	first := framePoll(t, svc, "")
	token, _ := first["frame_token"].(string)
	if token == "" {
		t.Fatal("the first poll has no frame token")
	}
	store := svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort)
	// The background refresh of the still screen: the capture runs, the
	// picture is the same, and the token stays.
	svc.refreshRedroidViewerFrame(store, redroidDisplay{
		DesktopType: desktop.BotDesktopTypeAndroidPhone,
		Serial:      "127.0.0.1:1", ADBPort: resolved.ADBPort,
	}, redroidViewerJPEGQuality)
	store.mu.Lock()
	after := store.frame
	stable := store.frame.stable
	store.mu.Unlock()
	if after.token != token {
		t.Fatalf("a still screen changed the token: %q -> %q", token, after.token)
	}
	if stable != 1 {
		t.Fatalf("the still screen was not counted: %d", stable)
	}
}

// A nil context must not panic the capture. The guard that replaces it
// sits before the lock and before the timeout: a nil parent makes
// context.WithTimeout panic, and the lock takes the same context.
func TestCaptureRedroidScreenAsAcceptsANilContext(t *testing.T) {
	var captures atomic.Int32
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	resolved := rememberPhoneDisplay(t, svc)

	raw, err := svc.captureRedroidScreenAs(nil, resolved.ADBPort, false)
	if err != nil {
		t.Fatalf("a nil context must not fail the capture: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("the capture returned no picture")
	}
	if captures.Load() == 0 {
		t.Fatal("the device was never asked for a picture")
	}
}
