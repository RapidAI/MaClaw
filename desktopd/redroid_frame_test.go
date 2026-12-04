package desktopd

import (
	"context"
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
	var offline atomic.Bool
	svc := newFrameTestService(&captures, &offline)
	resolved := rememberPhoneDisplay(t, svc)
	// The background refresh is off in a test binary. Turn it on for this
	// test and wait for the capture, so no goroutine outlives the test.
	restore := redroidFrameRefreshAllowed
	redroidFrameRefreshAllowed = true
	t.Cleanup(func() { redroidFrameRefreshAllowed = restore })

	first := framePoll(t, svc, "")
	picture, _ := first["image_base64"].(string)
	if picture == "" {
		t.Fatalf("the first poll has no picture: %v", first)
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

	second := framePoll(t, svc, "")
	if got, _ := second["image_base64"].(string); got != picture {
		t.Fatal("the cached picture changed")
	}
	if got := captures.Load(); got != 1 {
		t.Fatalf("the second poll waited for a screencap: %d captures", got)
	}

	// The refresh behind the poll does run: the device is photographed
	// again without the viewer waiting for it. The wait is for the
	// published picture, so the goroutine is done before the test ends.
	store := svc.redroidFrameStoreFor(redroidDisplayKey("tenant-a", desktop.BotDesktopUser("alice", "bot_1")), resolved.ADBPort)
	store.mu.Lock()
	before := store.frame.at
	store.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		store.mu.Lock()
		published := store.frame.at.After(before)
		store.mu.Unlock()
		if published {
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
	}, 75)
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
// so the extra captures only cost the device and the host.
func TestRedroidFrameRefreshGapBacksOffForAStillScreen(t *testing.T) {
	if got := redroidFrameRefreshGapFor(0); got != redroidFrameRefreshGap {
		t.Fatalf("a changing screen gap %s", got)
	}
	if got := redroidFrameRefreshGapFor(1); got <= redroidFrameRefreshGap {
		t.Fatalf("a still screen gap %s", got)
	}
	if got := redroidFrameRefreshGapFor(9); got != redroidFrameMaxRefreshGap {
		t.Fatalf("the gap did not stop at %s: %s", redroidFrameMaxRefreshGap, got)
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
	}, 75)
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
