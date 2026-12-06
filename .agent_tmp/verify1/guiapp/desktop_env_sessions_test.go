package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

type fakeSessionHost struct {
	seats     []osSession
	launched  []string
	attached  []string
	can       bool
	launchErr error
}

func (h *fakeSessionHost) List(context.Context) ([]osSession, error) {
	return append([]osSession(nil), h.seats...), nil
}

func (h *fakeSessionHost) Launch(_ context.Context, user string) (osSession, error) {
	h.launched = append(h.launched, user)
	if h.launchErr != nil {
		return osSession{}, h.launchErr
	}
	seat := osSession{ID: "seat-" + user, User: user, State: "active", Graphical: true}
	h.seats = append(h.seats, seat)
	return seat, nil
}

func (h *fakeSessionHost) Attach(_ context.Context, session osSession) error {
	h.attached = append(h.attached, session.ID)
	return nil
}

func (h *fakeSessionHost) CanLaunchSeparateUsers() bool { return h.can }

func TestPrepareAttachesExistingSession(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)

	attach, hold, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1")
	if err != nil || !granted || attach.Mode != attachModeAttached || hold.Session != "7" {
		t.Fatalf("attach %+v hold %+v granted %v err %v", attach, hold, granted, err)
	}
	if len(host.launched) != 0 || len(host.attached) != 1 {
		t.Fatalf("launched %v attached %v", host.launched, host.attached)
	}
}

func TestPrepareLaunchesSecondUserWhenOSAllows(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Pro", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)

	first, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1")
	if err != nil || !granted || first.Session.ID != "1" {
		t.Fatalf("first %+v %v %v", first, granted, err)
	}
	second, hold, granted, err := svc.prepare(context.Background(), "acct", "bob", "bot-2")
	if err != nil || !granted || second.Mode != attachModeLaunched || hold.User != "bob" {
		t.Fatalf("second %+v hold %+v granted %v err %v", second, hold, granted, err)
	}
	if len(host.launched) != 1 || host.launched[0] != "bob" {
		t.Fatalf("launch calls %v", host.launched)
	}
}

func TestHomeQueuesInsteadOfLaunching(t *testing.T) {
	host := &fakeSessionHost{
		can:   false,
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	svc.sessions = newDesktopSessionBook(host)

	first, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1")
	if err != nil || !granted {
		t.Fatalf("owner %+v %v %v", first, granted, err)
	}
	second, _, granted, err := svc.prepare(context.Background(), "acct", "bob", "bot-2")
	if err != nil || granted || second.Mode != attachModeQueued {
		t.Fatalf("home second bot must queue %+v granted %v err %v", second, granted, err)
	}
	if len(host.launched) != 0 {
		t.Fatalf("home must not launch: %v", host.launched)
	}
	holder, ok := svc.lock.Holder("acct", "alice", "1")
	if !ok || holder.BotID != "bot-1" {
		t.Fatalf("console still held by %+v %v", holder, ok)
	}
}

func TestTwoBotsCannotShareOneSession(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "9", User: "alice", State: "active", Graphical: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 3})
	svc.sessions = newDesktopSessionBook(host)

	if _, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	again, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-2")
	if err != nil || granted || again.Mode != attachModeQueued {
		t.Fatalf("second bot on same seat %+v granted %v err %v", again, granted, err)
	}
	holder, ok := svc.lock.Holder("acct", "alice", "9")
	if !ok || holder.BotID != "bot-1" {
		t.Fatalf("holder %+v %v", holder, ok)
	}
}

func TestPrepareDoesNotAttachBlankUserSeat(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "1", User: "", State: "active", Graphical: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)

	attach, _, granted, err := svc.prepare(context.Background(), "acct", "bob", "bot-2")
	if err != nil || !granted || attach.Session.ID == "1" || attach.Mode != attachModeLaunched {
		t.Fatalf("blank seat must not be reused %+v granted %v err %v", attach, granted, err)
	}
}

func TestPrepareReconnectsDisconnectedSeat(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "4", User: "bob", State: "disc", Graphical: false}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Enterprise", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)

	attach, _, granted, err := svc.prepare(context.Background(), "acct", "bob", "bot-2")
	if err != nil || !granted || attach.Mode != attachModeLaunched || attach.Session.ID != "seat-bob" {
		t.Fatalf("reconnect %+v granted %v err %v", attach, granted, err)
	}
	if len(host.launched) != 1 {
		t.Fatalf("expected reconnect launch, got %v", host.launched)
	}
}

func TestDisableClearsSessionAttachment(t *testing.T) {
	host := &fakeSessionHost{can: true, seats: []osSession{{ID: "3", User: "alice", State: "active", Graphical: true}}}
	app := &App{testHomeDir: t.TempDir()}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)
	if _, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if err := svc.disable(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := svc.sessions.status(); ok {
		t.Fatal("session attachment survived disable")
	}
	again, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-2")
	if err != nil || !granted || again.Mode != attachModeAttached {
		t.Fatalf("after disable %+v granted %v err %v", again, granted, err)
	}
}

func TestHeldSessionFollowsOccupancyNotConsole(t *testing.T) {
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	if _, granted, err := svc.lock.Acquire("acct", "bob", "seat-bob", "bot-2"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	got := svc.heldSession("acct", "bot-2")
	if got.User != "bob" || got.ID != "seat-bob" {
		t.Fatalf("view/input must follow the held seat, got %+v", got)
	}
}

func TestLaunchFailureQueues(t *testing.T) {
	host := &fakeSessionHost{can: true, launchErr: errors.New("user is not logged on")}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)

	attach, _, granted, err := svc.prepare(context.Background(), "acct", "carol", "bot-1")
	if err != nil || granted || attach.Mode != attachModeQueued {
		t.Fatalf("failed launch should queue %+v granted %v err %v", attach, granted, err)
	}
}

func TestHubAccountIsNotAnOSUser(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "1", User: "console", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)
	body := strings.NewReader(`{"user_id":"alice@example.com","bot_id":"bot-1"}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/session", body)
	rec := httptest.NewRecorder()

	svc.handleSession(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["attach_mode"] != attachModeAttached || out["os_user"] != "console" || out["os_session"] != "1" {
		t.Fatalf("hub account must attach the console, got %s", rec.Body.String())
	}
	if len(host.launched) != 0 {
		t.Fatalf("must not launch the MaClaw account as an OS user, launched %v", host.launched)
	}
}

func TestReleaseFreesAttachedSeat(t *testing.T) {
	host := &fakeSessionHost{
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	svc.sessions = newDesktopSessionBook(host)
	if _, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	queued, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-2")
	if err != nil || granted || queued.Mode != attachModeQueued {
		t.Fatalf("second bot should queue before release %+v granted %v err %v", queued, granted, err)
	}
	if _, released := svc.releaseBot("bot-1"); !released {
		t.Fatal("bot-1 was not released")
	}
	again, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-2")
	if err != nil || !granted || again.Mode != attachModeAttached {
		t.Fatalf("released seat must attach again %+v granted %v err %v", again, granted, err)
	}
}

func TestSnapshotReportsAttachedSeat(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)
	if _, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1"); err != nil || !granted {
		t.Fatal(err, granted)
	}

	snap := svc.snapshot()
	if snap.SessionUser != "alice" || snap.SessionID != "7" || snap.AttachMode != attachModeAttached {
		t.Fatalf("tools page must show the attached seat, got %+v", snap)
	}
	if snap.QueueReason != "" {
		t.Fatalf("attached seat must not carry a queue reason, got %q", snap.QueueReason)
	}
}

func TestFailedLaunchDoesNotOccupyConsole(t *testing.T) {
	host := &fakeSessionHost{
		can:       true,
		launchErr: errors.New("user is not logged on"),
		seats:     []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)

	queued, _, granted, err := svc.prepare(context.Background(), "acct", "carol", "bot-1")
	if err != nil || granted || queued.Mode != attachModeQueued {
		t.Fatalf("carol %+v granted %v err %v", queued, granted, err)
	}
	if svc.lock.Occupied() {
		t.Fatal("queued launch occupied a seat")
	}
	attached, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-2")
	if err != nil || !granted || attached.Mode != attachModeAttached || attached.Session.ID != "1" {
		t.Fatalf("console must stay attachable %+v granted %v err %v", attached, granted, err)
	}
}

func TestHomeDoesNotGiveForeignUserTheFreeConsole(t *testing.T) {
	host := &fakeSessionHost{
		can:   false,
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	svc.sessions = newDesktopSessionBook(host)

	queued, _, granted, err := svc.prepare(context.Background(), "acct", "bob", "bot-2")
	if err != nil || granted || queued.Mode != attachModeQueued {
		t.Fatalf("foreign %+v granted %v err %v", queued, granted, err)
	}
	if svc.lock.Occupied() {
		t.Fatal("foreign queue occupied the console")
	}
	owner, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1")
	if err != nil || !granted || owner.Mode != attachModeAttached || owner.Session.ID != "1" {
		t.Fatalf("owner console must attach %+v granted %v err %v", owner, granted, err)
	}
}

func TestSnapshotReportsQueueReason(t *testing.T) {
	host := &fakeSessionHost{can: true, launchErr: errors.New("user is not logged on")}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)
	if _, _, granted, err := svc.prepare(context.Background(), "acct", "carol", "bot-1"); err != nil || granted {
		t.Fatal(err, granted)
	}

	snap := svc.snapshot()
	if snap.AttachMode != attachModeQueued || snap.QueueReason == "" || snap.SessionUser != "carol" {
		t.Fatalf("queued launch must stay visible, got %+v", snap)
	}
}

func TestQueueNoteDoesNotReplaceHeldSeat(t *testing.T) {
	host := &fakeSessionHost{
		can:       true,
		launchErr: errors.New("user is not logged on"),
		seats:     []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)

	if _, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	queued, _, granted, err := svc.prepare(context.Background(), "acct", "carol", "bot-2")
	if err != nil || granted || queued.Mode != attachModeQueued {
		t.Fatalf("carol %+v granted %v err %v", queued, granted, err)
	}
	seat, mode, reason, ok := svc.sessions.status()
	if !ok || seat.User != "alice" || seat.ID != "1" || mode != attachModeAttached {
		t.Fatalf("held seat overwritten by queue, got %+v mode %q ok %v", seat, mode, ok)
	}
	if reason == "" {
		t.Fatal("queue reason should stay visible beside the held seat")
	}
	got := svc.heldSession("acct", "bot-2")
	if got.User == "carol" || got.ID == "foreground" {
		t.Fatalf("waiter must not receive the frame session, got %+v", got)
	}
}

func TestParseShowSessionIgnoresListColumnShift(t *testing.T) {
	// list-sessions field 3 is the UID, not the user. show-session Name= is the user.
	raw := "Id=c2\nName=alice\nState=active\nType=wayland\nDisplay=:0\n"
	seat := parseShowSession("c2", raw, "c2")
	if seat.User != "alice" || seat.ID != "c2" || !seat.Graphical || !seat.Current || seat.State != "active" {
		t.Fatalf("show-session %+v", seat)
	}
	if !sessionIDToken("c2") || sessionIDToken("1000") == false || sessionIDToken("alice") {
		t.Fatal("session id token")
	}
	if got := parseShowSession("1", "Id=1\nName=\nState=active\n", ""); got.ID != "" {
		t.Fatalf("missing name must not invent a user, got %+v", got)
	}
}

