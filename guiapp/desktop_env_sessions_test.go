package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Pro", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)

	first, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1")
	if err != nil || !granted || first.Session.ID != "1" {
		t.Fatalf("first %+v %v %v", first, granted, err)
	}
	// This computer has one screen and one occupant: the second user can
	// be launched only after the first bot lets the screen go.
	if _, released := svc.releaseBot("bot-1"); !released {
		t.Fatal("bot-1 was not released")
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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

func TestHeldSessionIgnoresTheSimulator(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-console"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	got := svc.heldSession("alice", "")
	if got.User != "console" || got.ID != "seat" {
		t.Fatalf("host session %+v", got)
	}
	if sim := svc.heldSession("alice", "bot-sim"); sim.User == iosSimSessionUser {
		t.Fatalf("simulator bot was given the host seat %+v", sim)
	}
	if snap := svc.snapshot(); snap.Holder != "bot-console" || !snap.Occupied {
		t.Fatalf("holder %q occupied %v", snap.Holder, snap.Occupied)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/screenshot", nil)
	if svc.screenshotAllowedFor(req, "alice", "bot-sim") {
		t.Fatal("the simulator bot was allowed to photograph the host screen")
	}
	if !svc.screenshotAllowedFor(req, "alice", "bot-console") {
		t.Fatal("the console bot was refused its own screen")
	}
}

func TestSnapshotDoesNotTreatTheSimulatorAsTheHostScreen(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	link := &edgelinkRunner{}
	link.mu.Lock()
	link.up = true
	link.mu.Unlock()
	svc.device(desktopEnvDeviceMacOS).link = link
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	snap := svc.snapshot()
	if snap.Occupied || snap.Holder != "" || snap.Status != desktopenv.StatusOnline {
		t.Fatalf("simulator hold marked the screen taken: occupied %v holder %q status %q", snap.Occupied, snap.Holder, snap.Status)
	}
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-console"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	snap = svc.snapshot()
	if !snap.Occupied || snap.Holder != "bot-console" || snap.Status != desktopenv.StatusOccupied {
		t.Fatalf("console hold occupied %v holder %q status %q", snap.Occupied, snap.Holder, snap.Status)
	}
	if _, ok := svc.releaseBot("bot-console"); !ok {
		t.Fatal("release")
	}
	if _, granted, err := svc.lock.Acquire("bob", "console", "other", "bot-bob"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	snap = svc.snapshot()
	if !snap.Occupied || snap.Holder != "bot-bob" {
		t.Fatalf("another account's screen holder occupied %v holder %q", snap.Occupied, snap.Holder)
	}
	if _, err := svc.lock.Enqueue("bob", "console", "other", "bot-waiting"); err != nil {
		t.Fatal(err)
	}
	snap = svc.snapshot()
	if snap.Queue != 1 {
		t.Fatalf("queue behind another account's holder = %d", snap.Queue)
	}
}

func TestRetiredRegistrationStaysOnThePage(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.mu.Lock()
	svc.retired = []desktopEnvRetiredNode{{Hub: "https://hub.example", NodeID: "node-old"}}
	svc.errText = ""
	svc.mu.Unlock()
	if got := svc.snapshot().Error; got != errDesktopEnvPreviousRegistration.Error() {
		t.Fatalf("a later success hid the old node: %q", got)
	}
	svc.mu.Lock()
	svc.errText = "enrollment code is invalid"
	svc.mu.Unlock()
	if got := svc.snapshot().Error; got != "enrollment code is invalid" {
		t.Fatalf("a newer failure was replaced: %q", got)
	}
}

func TestDesktopEnvStatusFollowsTheTunnel(t *testing.T) {
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{RemoteUserID: "alice"}}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.mu.Lock()
	svc.status = desktopenv.StatusOnline
	svc.prefs.Enabled = true
	svc.mu.Unlock()
	link := &edgelinkRunner{}
	svc.device(desktopEnvDeviceMacOS).link = link
	snap := svc.snapshot()
	if snap.Status != desktopenv.StatusOffline || len(snap.Devices) != 1 || snap.Devices[0].Online {
		t.Fatalf("a down tunnel still looked online: status %q devices %+v", snap.Status, snap.Devices)
	}
	link.mu.Lock()
	link.up = true
	link.mu.Unlock()
	snap = svc.snapshot()
	if snap.Status != desktopenv.StatusOnline || !snap.Devices[0].Online {
		t.Fatalf("an up tunnel looked down: status %q online %v", snap.Status, snap.Devices[0].Online)
	}
}

func TestDesktopEnvGapIsQuietWhenIdle(t *testing.T) {
	parallel := desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2}
	if got := desktopEnvGap(parallel, false, "", ""); got != "" {
		t.Fatalf("an idle computer reported a gap %q", got)
	}
	if got := desktopEnvGap(parallel, false, attachModeQueued, ""); got != "waiting for an interactive session" {
		t.Fatalf("queued gap %q", got)
	}
	if got := desktopEnvGap(parallel, true, "", ""); got != "" {
		t.Fatalf("a seated computer reported a gap %q", got)
	}
	home := desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1}
	if got := desktopEnvGap(home, false, "", ""); got == "" {
		t.Fatal("a single-session machine said nothing about taking turns")
	}
}

func TestHeldSessionFollowsOccupancyNotConsole(t *testing.T) {
	app := &App{}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	if out["cdp_url"] != "" || out["display"] != ":gui" {
		t.Fatalf("the host screen must not announce a browser, got %s", rec.Body.String())
	}
}

func TestHostOpenStartsNotepadAndRefusesAShell(t *testing.T) {
	host := &fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "1", User: "console", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "linux", InteractiveSessions: 2})
	svc.sessions = newDesktopSessionBook(host)
	var started []string
	previous := desktopEnvStartProgram
	desktopEnvStartProgram = func(program string, args []string) error {
		started = append(started, program)
		if len(args) != 0 {
			t.Fatalf("args %v", args)
		}
		return nil
	}
	t.Cleanup(func() { desktopEnvStartProgram = previous })

	sessionReq := httptest.NewRequest(http.MethodPost, "/v1/desktops/session", strings.NewReader(`{"user_id":"alice::desk::bot-1"}`))
	sessionRec := httptest.NewRecorder()
	svc.handleSession(sessionRec, sessionReq)
	if sessionRec.Code != http.StatusOK || !strings.Contains(sessionRec.Body.String(), `"cdp_url":""`) {
		t.Fatalf("session %d %s", sessionRec.Code, sessionRec.Body.String())
	}

	openReq := httptest.NewRequest(http.MethodPost, "/v1/desktops/open", strings.NewReader(`{"user_id":"alice::desk::bot-1","program":"notepad","display":":gui"}`))
	openRec := httptest.NewRecorder()
	svc.handleOpen(openRec, openReq)
	if openRec.Code != http.StatusOK || !strings.Contains(openRec.Body.String(), `"output":"opened notepad"`) {
		t.Fatalf("open %d %s", openRec.Code, openRec.Body.String())
	}
	if len(started) != 1 || started[0] != "notepad" {
		t.Fatalf("started %v", started)
	}
	otherReq := httptest.NewRequest(http.MethodPost, "/v1/desktops/open", strings.NewReader(`{"user_id":"alice::desk::bot-2","program":"calc","display":":gui"}`))
	otherRec := httptest.NewRecorder()
	svc.handleOpen(otherRec, otherReq)
	if otherRec.Code == http.StatusOK || len(started) != 1 {
		t.Fatalf("another bot opened a program: %d %s started %v", otherRec.Code, otherRec.Body.String(), started)
	}

	bashReq := httptest.NewRequest(http.MethodPost, "/v1/desktops/open", strings.NewReader(`{"user_id":"alice::desk::bot-1","program":"bash","display":":gui"}`))
	bashRec := httptest.NewRecorder()
	svc.handleOpen(bashRec, bashReq)
	if bashRec.Code == http.StatusOK || strings.Contains(bashRec.Body.String(), "opened bash") {
		t.Fatalf("bash was started: %d %s", bashRec.Code, bashRec.Body.String())
	}
	if len(started) != 1 {
		t.Fatalf("bash reached the starter: %v", started)
	}

	// OpenArgv trims around the name; the starter must receive that checked
	// name, not the raw field from the request body.
	paddedReq := httptest.NewRequest(http.MethodPost, "/v1/desktops/open", strings.NewReader(`{"user_id":"alice::desk::bot-1","program":" notepad ","display":":gui"}`))
	paddedRec := httptest.NewRecorder()
	svc.handleOpen(paddedRec, paddedReq)
	if paddedRec.Code != http.StatusOK || !strings.Contains(paddedRec.Body.String(), `"output":"opened notepad"`) {
		t.Fatalf("padded open %d %s", paddedRec.Code, paddedRec.Body.String())
	}
	if len(started) != 2 || started[1] != "notepad" {
		t.Fatalf("started %v", started)
	}

	sim := svc.device(iosSimTargetKind)
	simReq := httptest.NewRequest(http.MethodPost, "/v1/desktops/open", strings.NewReader(`{"user_id":"alice::desk::bot-1","program":"notepad","display":"AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"}`))
	simReq = simReq.WithContext(context.WithValue(simReq.Context(), desktopEnvDeviceKey{}, sim))
	simRec := httptest.NewRecorder()
	svc.handleOpen(simRec, simReq)
	if !strings.Contains(simRec.Body.String(), `"ok":false`) || len(started) != 2 {
		t.Fatalf("simulator open %d %s started %v", simRec.Code, simRec.Body.String(), started)
	}
}

func TestHostOpenRefusesWhileChatUsesScreen(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	t.Cleanup(resetScreenInputGateForTest)
	desktopEnvCtlHold(t, svc)
	release, busy := desktopScreenInputGate.beginChat()
	if busy != "" {
		t.Fatal(busy)
	}
	t.Cleanup(release)
	started := 0
	previous := desktopEnvStartProgram
	desktopEnvStartProgram = func(string, []string) error {
		started++
		return nil
	}
	t.Cleanup(func() { desktopEnvStartProgram = previous })
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/open", strings.NewReader(`{"user_id":"alice::desk::bot-1","program":"notepad","display":":gui"}`))
	rec := httptest.NewRecorder()
	svc.handleOpen(rec, req)
	if rec.Code == http.StatusOK || started != 0 || !strings.Contains(rec.Body.String(), "chat") || !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("open while chat occupies the screen: %d %s started %d", rec.Code, rec.Body.String(), started)
	}
}

func TestReleaseLetsALaterBotAttach(t *testing.T) {
	host := &fakeSessionHost{
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	svc.sessions = newDesktopSessionBook(host)
	if _, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if _, released := svc.releaseBot("bot-1"); !released {
		t.Fatal("bot-1 was not released")
	}
	again, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-2")
	if err != nil || !granted || again.Mode != attachModeAttached || again.Session.ID != "1" {
		t.Fatalf("a free console must attach %+v granted %v err %v", again, granted, err)
	}
}

func TestStopOneComputerLeavesTheOtherHeld(t *testing.T) {
	app := &App{}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "darwin", InteractiveSessions: 1})
	hostDev := svc.device(desktopEnvDeviceMacOS)
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-host"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	svc.sessions.remember(osSession{ID: "seat", User: "console", State: "active", Graphical: true})
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/stop", strings.NewReader(`{"user_id":"alice"}`))
	req = req.WithContext(context.WithValue(req.Context(), desktopEnvDeviceKey{}, hostDev))
	rec := httptest.NewRecorder()
	svc.handleStop(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := svc.lock.BotHold("bot-host"); ok {
		t.Fatal("stopping the console released nothing")
	}
	if _, ok := svc.lock.BotHold("bot-sim"); !ok {
		t.Fatal("stopping the console released the simulator")
	}
	if _, _, _, ok := svc.sessions.status(); ok {
		t.Fatal("the console seat stayed attached after stop")
	}
}

func TestHostFrameTicketFollowsTheConsoleBot(t *testing.T) {
	app := &App{}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	if _, granted, err := svc.lock.Acquire("alice", "alice", "1", "bot-host"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	ticket := svc.mintFrameTicket(&desktopEnvDevice{kind: desktopEnvDeviceMacOS}, "")
	svc.mu.Lock()
	item := svc.tickets[ticket]
	svc.mu.Unlock()
	if item.BotID != "bot-host" {
		t.Fatalf("ticket stamped %q", item.BotID)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/desktops/frame/"+ticket+"/view.html", nil)
	if !svc.frameTicketHolds(req) {
		t.Fatal("the console holder cannot use the frame")
	}
	if _, ok := svc.releaseBot("bot-host"); !ok {
		t.Fatal("release")
	}
	if svc.frameTicketHolds(req) {
		t.Fatal("a released console still authorizes the frame")
	}
	if _, ok := svc.lock.BotHold("bot-sim"); !ok {
		t.Fatal("the simulator hold was dropped with the console")
	}
}

func TestReleaseFreesAttachedSeat(t *testing.T) {
	host := &fakeSessionHost{
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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
	t.Cleanup(resetScreenInputGateForTest)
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

func TestClaimHostScreenFreesTheSessionBookWhenChatTakesTheScreen(t *testing.T) {
	host := &fakeSessionHost{
		can:   false,
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	svc.sessions = newDesktopSessionBook(host)
	if _, granted, err := svc.lock.Acquire("acct", "alice", "1", "bot-1"); err != nil || !granted {
		t.Fatalf("hold %v granted %v", err, granted)
	}
	svc.sessions.note(sessionAttach{Session: osSession{ID: "1", User: "alice"}, Mode: attachModeAttached})
	release, busy := desktopScreenInputGate.beginChat()
	if busy != "" {
		t.Fatal(busy)
	}
	t.Cleanup(func() {
		release()
		_, _ = svc.lock.Release("bot-1")
		svc.releaseBot("bot-2")
	})
	if got := claimHostScreen(svc, "bot-1"); got.BotID == "" {
		t.Fatal("chat was not reported after the grant")
	}
	if _, held := svc.lock.BotHold("bot-1"); held {
		t.Fatal("the seat stayed with the bot")
	}
	release()
	if _, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-2"); err != nil || !granted {
		t.Fatalf("the freed seat stayed queued after the claim failed: granted=%v err=%v", granted, err)
	}
}

func TestPrepareFreesTheSeatAndBookWhenAnotherBotHoldsTheScreen(t *testing.T) {
	host := &fakeSessionHost{
		can:   false,
		seats: []osSession{{ID: "1", User: "alice", State: "active", Graphical: true, Current: true}},
	}
	app := &App{}
	svc := app.desktopEnv()
	t.Cleanup(resetScreenInputGateForTest)
	svc.lock = desktopenv.NewLocker(desktopenv.PlatformPolicy{OS: "windows", Edition: "Home", InteractiveSessions: 1})
	svc.sessions = newDesktopSessionBook(host)
	if _, ok := desktopScreenInputGate.claimMbot("bot-other"); !ok {
		t.Fatal("could not take the screen for bot-other")
	}
	t.Cleanup(func() {
		desktopScreenInputGate.clearMbot("bot-other")
		desktopScreenInputGate.clearMbot("bot-1")
	})
	attach, hold, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1")
	if err != nil || granted || attach.Mode != attachModeQueued || hold.BotID != "bot-other" {
		t.Fatalf("prepare %+v hold %+v granted %v err %v", attach, hold, granted, err)
	}
	if _, held := svc.lock.BotHold("bot-1"); held {
		t.Fatal("the failed claim kept the seat")
	}
	desktopScreenInputGate.clearMbot("bot-other")
	again, secondHold, secondGranted, err := svc.prepare(context.Background(), "acct", "alice", "bot-1")
	if err != nil || !secondGranted || again.Mode != attachModeAttached || secondHold.BotID != "bot-1" {
		t.Fatalf("second prepare %+v hold %+v granted %v err %v", again, secondHold, secondGranted, err)
	}
	svc.releaseBot("bot-1")
}
