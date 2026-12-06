package botmgmt

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// androidViewFake answers the typed picture of a redroid screen: running
// with no page at all, exactly what desktopd's redroid view branch returns.
// Open (from desktopCounter) returns the adb serial the Android open path
// produces.
type androidViewFake struct {
	desktopCounter
	mu    sync.Mutex
	views int
	state string
	novnc string
}

func (f *androidViewFake) DesktopViewState(context.Context, string, string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.views++
	return f.state, f.novnc, nil
}

func (f *androidViewFake) viewCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.views
}

func androidBotRecordJSON(t *testing.T, id, owner, desktopType string) string {
	t.Helper()
	raw, err := json.Marshal(record{
		BaseURL:     "http://maclawsrv.example",
		AccessToken: "secret-token",
		Bots: []Bot{
			{ID: id, Name: "phone", InstanceID: "inst_" + id, OwnerUserID: owner,
				DesktopMode: desktop.BotDesktopModeIsolated, DesktopType: desktopType},
		},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: owner}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func newAndroidPictureService(t *testing.T, tenant, owner, botID, desktopType string, fake *androidViewFake) *Service {
	t.Helper()
	settings := &memSettings{}
	if err := settings.Set(context.Background(), storageKey(tenant), androidBotRecordJSON(t, botID, owner, desktopType)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.Desktop = fake
	return svc
}

// A phone watch must answer running with no page. An adb serial returned by
// the open must never become the cached picture the Linux viewer would show.
func TestDesktopPictureAndroidAnswersRunningWithoutPage(t *testing.T) {
	ctx := context.Background()
	desk := &androidViewFake{
		desktopCounter: desktopCounter{url: "127.0.0.1:34567"},
		state:          DesktopStateRunning,
	}
	svc := newAndroidPictureService(t, "tenant-a", "alice", "bot_phone", desktop.BotDesktopTypeAndroidPhone, desk)

	url, control, state, err := svc.DesktopPicture(ctx, "tenant-a", "alice", "bot_phone", true)
	if err != nil {
		t.Fatal(err)
	}
	if url != "" || control || state != DesktopStateRunning {
		t.Fatalf("wake url=%q control=%v state=%q", url, control, state)
	}
	// The fast wake path reads the typed view (running) and skips the full
	// session open entirely.
	if desk.viewCount() != 1 {
		t.Fatalf("wake asked desktopd %d times, want 1", desk.viewCount())
	}
	if desk.open != 0 {
		t.Fatalf("wake of a running phone still opened the session %d times", desk.open)
	}
	if cached := svc.desktopViewURL("tenant-a", desktop.BotDesktopUser("alice", "bot_phone")); cached != "" {
		t.Fatalf("adb serial cached as a picture %q", cached)
	}

	url, control, state, err = svc.DesktopPicture(ctx, "tenant-a", "alice", "bot_phone", false)
	if err != nil {
		t.Fatal(err)
	}
	if url != "" || control || state != DesktopStateRunning {
		t.Fatalf("hold url=%q control=%v state=%q", url, control, state)
	}
	if desk.viewCount() != 2 {
		t.Fatalf("hold asked desktopd %d times, want 2 (separate request, fresh memo)", desk.viewCount())
	}
}

// A wake of a screen that is not up (or whose read is unknown) still runs
// the full open and answers running.
func TestDesktopPictureAndroidWakeStartsAStoppedScreen(t *testing.T) {
	ctx := context.Background()
	desk := &androidViewFake{
		desktopCounter: desktopCounter{url: "127.0.0.1:34567"},
		state:          DesktopStateAsleep,
	}
	svc := newAndroidPictureService(t, "tenant-a", "alice", "bot_phone", desktop.BotDesktopTypeAndroidPhone, desk)

	url, control, state, err := svc.DesktopPicture(ctx, "tenant-a", "alice", "bot_phone", true)
	if err != nil {
		t.Fatal(err)
	}
	if url != "" || control || state != DesktopStateRunning {
		t.Fatalf("wake url=%q control=%v state=%q", url, control, state)
	}
	if desk.open == 0 {
		t.Fatalf("wake of a stopped phone skipped the open")
	}
}

// desktopd reports asleep when the container is up but connectRedroidADB
// failed or was cancelled. Fast-wake must not treat that as a session.
func TestDesktopPictureAndroidWakeRetriesWhenADBNotReady(t *testing.T) {
	ctx := context.Background()
	desk := &androidViewFake{
		desktopCounter: desktopCounter{url: "127.0.0.1:34567"},
		state:          DesktopStateAsleep,
	}
	svc := newAndroidPictureService(t, "tenant-a", "alice", "bot_phone", desktop.BotDesktopTypeAndroidPhone, desk)

	url, control, state, err := svc.DesktopPicture(ctx, "tenant-a", "alice", "bot_phone", true)
	if err != nil {
		t.Fatal(err)
	}
	if url != "" || control || state != DesktopStateRunning {
		t.Fatalf("wake url=%q control=%v state=%q", url, control, state)
	}
	if desk.viewCount() == 0 || desk.open == 0 {
		t.Fatalf("adb-not-ready wake views=%d opens=%d", desk.viewCount(), desk.open)
	}
}

// The typed adb_not_ready state is also not a session. Fast-wake must open.
func TestDesktopPictureAndroidWakeRetriesADBNotReadyState(t *testing.T) {
	ctx := context.Background()
	desk := &androidViewFake{
		desktopCounter: desktopCounter{url: "127.0.0.1:34567"},
		state:          DesktopStateADBNotReady,
	}
	svc := newAndroidPictureService(t, "tenant-a", "alice", "bot_phone", desktop.BotDesktopTypeAndroidPhone, desk)

	_, _, state, err := svc.DesktopPicture(ctx, "tenant-a", "alice", "bot_phone", true)
	if err != nil {
		t.Fatal(err)
	}
	if state != DesktopStateRunning || desk.open == 0 {
		t.Fatalf("adb_not_ready wake state=%q opens=%d", state, desk.open)
	}
}

// A Linux screen with no page is a stopped display, as before. The android
// contract must not loosen the Linux one.
func TestDesktopPictureLinuxWithoutPageStaysAsleep(t *testing.T) {
	ctx := context.Background()
	desk := &androidViewFake{
		desktopCounter: desktopCounter{url: "http://dockerd.example/vnc.html"},
		state:          DesktopStateRunning,
	}
	svc := newAndroidPictureService(t, "tenant-a", "alice", "bot_linux", "", desk)

	_, _, state, err := svc.DesktopPicture(ctx, "tenant-a", "alice", "bot_linux", false)
	if err != nil {
		t.Fatal(err)
	}
	if state != DesktopStateAsleep {
		t.Fatalf("linux running without a page state=%q", state)
	}
}

func TestDesktopUserForScreenViewChecksOwnerAndKind(t *testing.T) {
	ctx := context.Background()
	settings := &memSettings{}
	if err := settings.Set(ctx, storageKey("tenant-a"), androidBotRecordJSON(t, "bot_phone", "alice", desktop.BotDesktopTypeAndroidPhone)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)

	desktopUser, kind, orientation, err := svc.DesktopUserForScreenView(ctx, "tenant-a", "alice", "bot_phone")
	if err != nil {
		t.Fatal(err)
	}
	if desktopUser != desktop.BotDesktopUser("alice", "bot_phone") || kind != desktop.BotDesktopTypeAndroidPhone || orientation != "" {
		t.Fatalf("screen view user=%q kind=%q orient=%q", desktopUser, kind, orientation)
	}
	if _, _, _, err := svc.DesktopUserForScreenView(ctx, "tenant-a", "bob", "bot_phone"); err != ErrNotFound {
		t.Fatalf("another owner's bot err=%v", err)
	}
	if _, _, _, err := svc.DesktopUserForScreenView(ctx, "tenant-a", "alice", "bot_missing"); err != ErrNotFound {
		t.Fatalf("missing bot err=%v", err)
	}

	// A Linux bot has no redroid frame: the route must refuse it.
	if err := settings.Set(ctx, storageKey("tenant-b"), androidBotRecordJSON(t, "bot_linux", "alice", "")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.DesktopUserForScreenView(ctx, "tenant-b", "alice", "bot_linux"); err == nil {
		t.Fatalf("linux bot accepted for screen frames")
	}
	_ = context.Background

	if got := svc.DesktopBotTypeFor(ctx, "tenant-a", "alice", "bot_phone"); got != desktop.BotDesktopTypeAndroidPhone {
		t.Fatalf("DesktopBotTypeFor=%q", got)
	}
	if got := svc.DesktopBotTypeFor(ctx, "tenant-a", "alice", "bot_linux"); got != "" {
		t.Fatalf("linux bot desktop type %q", got)
	}
	if got := svc.DesktopBotTypeFor(ctx, "tenant-a", "bob", "bot_phone"); got != "" {
		t.Fatalf("another owner's bot desktop type %q", got)
	}
}
