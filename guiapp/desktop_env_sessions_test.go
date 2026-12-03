package guiapp

import (
	"context"
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
)

type fakeSessionHost struct {
	seats    []osSession
	launched []string
	attached []string
	can      bool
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
		can: true,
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
