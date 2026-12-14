package guiapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// desktopEnvFakeHub answers the direct registration, the claim, the
// verification and the enrollment of one hub. The codes follow the hub
// contract: one code per requested device kind, and the code of a computer
// without a kind comes back under an empty key.
type desktopEnvFakeHub struct {
	claimed    []map[string]any
	verified   []map[string]any
	enrolled   []map[string]any
	registered []map[string]any
	// noDirect makes the hub answer like an older one: it has no direct
	// registration endpoint.
	noDirect bool
	// verifiedAnswer makes the claim answer with codes right away.
	verifiedAnswer bool
	sentTo         string
	// failEdge fails the next edge enrollments. A spent verification
	// code must still be retryable after that.
	failEdge int
}

func desktopEnvFakeCodes(devices []string) map[string]string {
	codes := map[string]string{}
	for _, kind := range devices {
		codes[kind] = "CODE-" + kind
	}
	if len(devices) == 0 {
		codes[""] = "CODE-SCREEN"
	}
	return codes
}

func (f *desktopEnvFakeHub) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		switch r.URL.Path {
		case "/api/v1/bots/desktop-env/enroll":
			f.registered = append(f.registered, body)
			if f.noDirect {
				http.NotFound(w, r)
				return
			}
			account, _ := body["account"].(string)
			if account != "" && !strings.EqualFold(account, "alice@example.com") && !strings.EqualFold(account, "alice") {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":"DESKTOP_ENV_ACCOUNT","message":"this account is not yours"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"node_id":"node-` + string(rune('0'+len(f.registered))) + `","node_secret":"secret-` + string(rune('0'+len(f.registered))) + `","tenant_id":"tenant-a","account":"alice"}`))
		case "/api/v1/bots/desktop-env/claim":
			f.claimed = append(f.claimed, body)
			devices := desktopEnvFakeDevices(body)
			if !f.verifiedAnswer {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true,"verified":false,"account":"alice","kind":"email","sent_to":"` + f.sentTo + `"}`))
				return
			}
			codes, _ := json.Marshal(desktopEnvFakeCodes(devices))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true,"verified":true,"codes":` + string(codes) + `,"account":"alice"}`))
		case "/api/v1/bots/desktop-env/claim/verify":
			f.verified = append(f.verified, body)
			codes, _ := json.Marshal(desktopEnvFakeCodes(desktopEnvFakeDevices(body)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true,"verified":true,"codes":` + string(codes) + `,"account":"alice"}`))
		case "/api/v1/edge/desktop-env/enroll":
			if f.failEdge > 0 {
				f.failEdge--
				http.Error(w, "unavailable", http.StatusInternalServerError)
				return
			}
			f.enrolled = append(f.enrolled, body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"node_id":"node-` + string(rune('0'+len(f.enrolled))) + `","node_secret":"secret-` + string(rune('0'+len(f.enrolled))) + `","tenant_id":"tenant-a"}`))
		default:
			http.NotFound(w, r)
		}
	}
}

// desktopEnvFakeDevices reads the device list a claim asked for.
func desktopEnvFakeDevices(body map[string]any) []string {
	out := []string{}
	list, _ := body["devices"].([]any)
	for _, item := range list {
		if kind, ok := item.(string); ok {
			out = append(out, kind)
		}
	}
	return out
}

// desktopEnvTestApp is a GUI signed in to one hub.
func desktopEnvTestApp(t *testing.T, hub string) *App {
	t.Helper()
	return &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub, RemoteMachineToken: "machine-token", RemoteUserID: "alice",
	}}
}

// The client registers itself: the hub issues and spends the enrollment
// code, so no code is asked for and none is carried.
func TestDesktopEnvRegisterEnrollsEverySelectedComputer(t *testing.T) {
	fake := &desktopEnvFakeHub{verifiedAnswer: true}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.hostGOOS = "darwin"
	svc.simGOOS = "darwin"
	svc.simRun = desktopEnvTestSimRunner(t, iosSimTestUDID)
	svc.mu.Unlock()

	status, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos", "ios_simulator"})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.claimed) != 0 {
		t.Fatalf("the registration asked for codes: %v", fake.claimed)
	}
	if len(fake.registered) != 2 {
		t.Fatalf("registrations %d", len(fake.registered))
	}
	kinds := map[string]bool{}
	for _, body := range fake.registered {
		kind, _ := body["device"].(string)
		name, _ := body["name"].(string)
		if name == "" {
			t.Fatalf("no computer name %v", body)
		}
		if kind == "ios_simulator" && !strings.Contains(name, "iOS 模拟器") {
			t.Fatalf("the simulator computer is not told apart: %q", name)
		}
		if code, _ := body["code"].(string); code != "" {
			t.Fatalf("the registration carried a code: %v", body)
		}
		kinds[kind] = true
	}
	if !kinds["macos"] || !kinds["ios_simulator"] {
		t.Fatalf("the registered kinds are %v", kinds)
	}
	if len(status.Devices) != 2 {
		t.Fatalf("registered computers %+v", status.Devices)
	}
	nodes := map[string]bool{}
	for _, dev := range status.Devices {
		if dev.NodeID == "" || dev.Name == "" {
			t.Fatalf("computer %+v", dev)
		}
		nodes[dev.NodeID] = true
	}
	if len(nodes) != 2 {
		t.Fatalf("the computers share a node: %v", nodes)
	}
	if status.ClaimAccount != "alice" {
		t.Fatalf("claim account %q", status.ClaimAccount)
	}
	if status.VerifyRequired {
		t.Fatalf("a registered computer still asks for a code: %+v", status)
	}
}

func TestDesktopEnvRegisterUsesTheEmptyDeviceListOutsideMacOS(t *testing.T) {
	fake := &desktopEnvFakeHub{verifiedAnswer: true}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.hostGOOS = "windows"
	svc.mu.Unlock()

	if _, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.registered) != 1 {
		t.Fatalf("registrations %d", len(fake.registered))
	}
	device, _ := fake.registered[0]["device"].(string)
	if device != "" {
		t.Fatalf("the own screen registered %q", device)
	}
	if len(fake.claimed) != 0 {
		t.Fatalf("the registration asked for codes: %v", fake.claimed)
	}
}

// The direct registration carries the account id of this GUI, so the hub
// does not have to look the account up.
func TestDesktopEnvRegisterCarriesTheOwnAccountID(t *testing.T) {
	fake := &desktopEnvFakeHub{verifiedAnswer: true}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token", RemoteUserID: "alice", RemoteEmail: "alice@example.com",
	}}

	if _, err := app.RegisterDesktopEnv(hub.URL, "Alice＠Example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.registered) != 1 {
		t.Fatalf("registrations %d", len(fake.registered))
	}
	account, _ := fake.registered[0]["account"].(string)
	if account != "alice" {
		t.Fatalf("the registration carried %q", account)
	}
	if len(fake.claimed) != 0 {
		t.Fatalf("the registration asked for codes: %v", fake.claimed)
	}
}

// A phone-only sign-in is named by that phone, including a leading 86.
// The registration still carries the account id, and the panel shows the
// phone rather than the internal id.
func TestDesktopEnvRegisterCarriesTheOwnAccountIDFromAPhone(t *testing.T) {
	cases := []struct{ stored, typed string }{
		{"13800138000", "138-0013-8000"},
		{"13800138000", "+86 138 0013 8000"},
		{"13800138000", "0086-13800138000"},
		{"13800138000", "＋８６　０１３８００１３８０００"},
		{"8613800138000", "13800138000"},
	}
	for _, tc := range cases {
		t.Run(tc.typed, func(t *testing.T) {
			fake := &desktopEnvFakeHub{verifiedAnswer: true}
			hub := httptest.NewServer(fake.handler(t))
			defer hub.Close()
			app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
				RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token",
				RemoteUserID: "alice", RemoteMobile: tc.stored,
			}}
			if got := app.GetDesktopEnvStatus().Account; got != "13800138000" {
				t.Fatalf("the panel shows %q", got)
			}
			if _, err := app.RegisterDesktopEnv(hub.URL, tc.typed, []string{"macos"}); err != nil {
				t.Fatal(err)
			}
			if len(fake.claimed) != 0 {
				t.Fatalf("the own phone asked for a code: %v", fake.claimed)
			}
			if len(fake.registered) != 1 {
				t.Fatalf("registrations %d", len(fake.registered))
			}
			account, _ := fake.registered[0]["account"].(string)
			if account != "alice" {
				t.Fatalf("the registration carried %q", account)
			}
		})
	}
}

// A different number, or a note that happens to contain this number, is
// somebody else. It is not registered as this GUI's account.
func TestDesktopEnvRegisterDoesNotTreatAnotherPhoneAsOwn(t *testing.T) {
	cases := []struct{ typed, sent string }{
		{"+86 13900001111", "13900001111"},
		{"＋８６　０１３９００００１１１１", "13900001111"},
		{"ext 13800138000", "ext 13800138000"},
	}
	for _, tc := range cases {
		t.Run(tc.typed, func(t *testing.T) {
			fake := &desktopEnvFakeHub{sentTo: "139****1111"}
			hub := httptest.NewServer(fake.handler(t))
			defer hub.Close()
			app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
				RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token",
				RemoteUserID: "alice", RemoteMobile: "13800138000",
			}}

			status, err := app.RegisterDesktopEnv(hub.URL, tc.typed, []string{"macos"})
			if err != nil {
				t.Fatal(err)
			}
			if !status.VerifyRequired {
				t.Fatalf("%q was registered as this account: %+v", tc.typed, status)
			}
			if len(fake.registered) != 1 {
				t.Fatalf("registrations %d", len(fake.registered))
			}
			account, _ := fake.registered[0]["account"].(string)
			if account != tc.sent {
				t.Fatalf("%q was sent as %q", tc.typed, account)
			}
		})
	}
}

func TestDesktopEnvVerifyKeepsTheCodesWhenEnrollFails(t *testing.T) {
	fake := &desktopEnvFakeHub{sentTo: "a***@example.com", failEdge: 1}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)

	if _, err := app.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.VerifyDesktopEnvRegistration("123456"); err == nil {
		t.Fatal("enrollment failure was ignored")
	}
	status := app.GetDesktopEnvStatus()
	if !status.VerifyRequired {
		t.Fatalf("a failed enroll forgot the verification: %+v", status)
	}
	if len(fake.verified) != 1 {
		t.Fatalf("verification calls %d", len(fake.verified))
	}
	status, err := app.VerifyDesktopEnvRegistration("123456")
	if err != nil {
		t.Fatal(err)
	}
	if status.VerifyRequired {
		t.Fatalf("the retried enroll still waits: %+v", status)
	}
	if len(fake.verified) != 1 {
		t.Fatalf("the retry asked for another verification code: %v", fake.verified)
	}
	if len(fake.enrolled) != 1 {
		t.Fatalf("enrolled %d", len(fake.enrolled))
	}
}

func TestDesktopEnvVerifyRetriesAfterTheCodeIsSpent(t *testing.T) {
	fake := &desktopEnvFakeHub{sentTo: "a***@example.com"}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)
	svc := app.desktopEnv()
	t.Cleanup(func() {
		for _, dev := range svc.deviceList() {
			svc.stopDeviceListen(dev)
		}
	})
	if _, err := app.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	// The data directory is a file, so the computer can be stored in
	// memory after the hub spends the code, but not written to disk.
	dataDir := filepath.Join(app.testHomeDir, ".maclaw", "data")
	if err := os.RemoveAll(dataDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dataDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataDir, []byte("not-a-directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := app.VerifyDesktopEnvRegistration("123456"); err == nil {
		t.Fatal("a failed save was treated as success")
	}
	if len(fake.enrolled) != 1 || len(fake.verified) != 1 {
		t.Fatalf("enrolled %d verified %d", len(fake.enrolled), len(fake.verified))
	}
	if err := os.Remove(dataDir); err != nil {
		t.Fatal(err)
	}
	status, err := app.VerifyDesktopEnvRegistration("123456")
	if err != nil {
		t.Fatal(err)
	}
	if status.VerifyRequired {
		t.Fatalf("the computer was not stored on the retry: %+v", status)
	}
	if len(fake.enrolled) != 1 || len(fake.verified) != 1 {
		t.Fatalf("the retry spent another code: enrolled %d verified %d", len(fake.enrolled), len(fake.verified))
	}
}

// Another account is not the caller's own: the registration goes the way
// the hub asks for, which is a verification code.
func TestDesktopEnvRegisterDoesNotAskForASecondCode(t *testing.T) {
	fake := &desktopEnvFakeHub{sentTo: "b***@example.com"}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)
	t.Cleanup(func() {
		svc := app.desktopEnv()
		if svc == nil {
			return
		}
		for _, dev := range svc.deviceList() {
			svc.stopDeviceListen(dev)
		}
	})

	first, err := app.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := app.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"})
	if err != nil {
		t.Fatal(err)
	}
	if !second.VerifyRequired || second.VerifySentTo != first.VerifySentTo {
		t.Fatalf("the verification was replaced: %+v", second)
	}
	if len(fake.claimed) != 1 {
		t.Fatalf("the hub was asked for another code: %d", len(fake.claimed))
	}
	status, err := app.VerifyDesktopEnvRegistration("123456")
	if err != nil {
		t.Fatal(err)
	}
	if status.VerifyRequired || len(fake.verified) != 1 || len(fake.enrolled) != 1 {
		t.Fatalf("the first code no longer finishes registration: verify %v enrolled %d status %+v", fake.verified, len(fake.enrolled), status)
	}
}

// A restart must not ask the hub for a second code. The one already in
// the mailbox still finishes the registration.
func TestDesktopEnvVerificationSurvivesRestart(t *testing.T) {
	fake := &desktopEnvFakeHub{sentTo: "b***@example.com"}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	dir := t.TempDir()
	cfg := corelib.AppConfig{RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token", RemoteUserID: "alice"}
	app := &App{testHomeDir: dir, configCacheValid: true, configCache: cfg}
	if _, err := app.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}

	restarted := &App{testHomeDir: dir, configCacheValid: true, configCache: cfg}
	t.Cleanup(func() {
		svc := restarted.desktopEnv()
		if svc == nil {
			return
		}
		for _, dev := range svc.deviceList() {
			svc.stopDeviceListen(dev)
		}
	})
	status := restarted.GetDesktopEnvStatus()
	if !status.VerifyRequired || status.VerifySentTo != "b***@example.com" {
		t.Fatalf("restart forgot the verification: %+v", status)
	}
	if _, err := restarted.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.claimed) != 1 {
		t.Fatalf("restart asked for another code: %d", len(fake.claimed))
	}
	status, err := restarted.VerifyDesktopEnvRegistration("123456")
	if err != nil {
		t.Fatal(err)
	}
	if status.VerifyRequired || len(fake.verified) != 1 || len(fake.enrolled) != 1 {
		t.Fatalf("the original code no longer finishes registration: verify %v enrolled %d status %+v", fake.verified, len(fake.enrolled), status)
	}
}

// Enrollment codes the hub already issued have to outlive the process. A
// failed enroll used to lose them, and the next start asked for a second
// verification code.
func TestDesktopEnvEnrollmentCodesSurviveRestart(t *testing.T) {
	fake := &desktopEnvFakeHub{sentTo: "b***@example.com", failEdge: 1}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	dir := t.TempDir()
	cfg := corelib.AppConfig{RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token", RemoteUserID: "alice"}
	app := &App{testHomeDir: dir, configCacheValid: true, configCache: cfg}
	if _, err := app.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.VerifyDesktopEnvRegistration("123456"); err == nil {
		t.Fatal("enrollment failure was ignored")
	}
	if len(fake.verified) != 1 || len(fake.enrolled) != 0 {
		t.Fatalf("verified %d enrolled %d", len(fake.verified), len(fake.enrolled))
	}

	restarted := &App{testHomeDir: dir, configCacheValid: true, configCache: cfg}
	t.Cleanup(func() {
		svc := restarted.desktopEnv()
		if svc == nil {
			return
		}
		for _, dev := range svc.deviceList() {
			svc.stopDeviceListen(dev)
		}
	})
	status, err := restarted.VerifyDesktopEnvRegistration("does-not-matter")
	if err != nil {
		t.Fatal(err)
	}
	if status.VerifyRequired || len(fake.verified) != 1 || len(fake.enrolled) != 1 {
		t.Fatalf("restart spent another verification: verify %v enrolled %d status %+v", fake.verified, len(fake.enrolled), status)
	}
}

func TestDesktopEnvRegisterWaitsForTheVerificationCode(t *testing.T) {
	fake := &desktopEnvFakeHub{sentTo: "a***@example.com"}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)

	status, err := app.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"})
	if err != nil {
		t.Fatal(err)
	}
	if !status.VerifyRequired || status.VerifySentTo != "a***@example.com" {
		t.Fatalf("the panel does not know a code is needed: %+v", status)
	}
	if len(fake.claimed) != 1 {
		t.Fatalf("the registration did not fall back to the claim: %v", fake.claimed)
	}
	if len(fake.enrolled) != 0 {
		t.Fatalf("an unverified claim enrolled %d computers", len(fake.enrolled))
	}

	status, err = app.VerifyDesktopEnvRegistration("123456")
	if err != nil {
		t.Fatal(err)
	}
	if status.VerifyRequired {
		t.Fatalf("the claim still waits for a code: %+v", status)
	}
	if len(fake.verified) != 1 || fake.verified[0]["code"] != "123456" {
		t.Fatalf("verification calls %v", fake.verified)
	}
	if len(fake.enrolled) != 1 {
		t.Fatalf("the verified claim enrolled %d computers", len(fake.enrolled))
	}
	if len(status.Devices) != 1 || status.Devices[0].NodeID == "" {
		t.Fatalf("registered computers %+v", status.Devices)
	}
}

// An older hub has no direct registration: the registration goes the way
// it always did.
func TestDesktopEnvRegisterFallsBackWhenTheHubHasNoDirectRegistration(t *testing.T) {
	fake := &desktopEnvFakeHub{verifiedAnswer: true, noDirect: true}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := desktopEnvTestApp(t, hub.URL)

	if _, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.registered) != 1 {
		t.Fatalf("the direct endpoint was not tried: %v", fake.registered)
	}
	if len(fake.claimed) != 1 {
		t.Fatalf("the registration did not fall back to the claim: %v", fake.claimed)
	}
	if len(fake.enrolled) != 1 {
		t.Fatalf("the claim enrolled %d computers", len(fake.enrolled))
	}
}

func TestDesktopEnvRegisterTreatsTheDefaultPortAsTheSameHub(t *testing.T) {
	app := desktopEnvTestApp(t, "https://hub.example.test")
	_, err := app.RegisterDesktopEnv("https://hub.example.test:443/", "alice@example.com", []string{"macos"})
	if err == nil {
		t.Fatal("the hub was reached")
	}
	if strings.Contains(err.Error(), "enrollment code") {
		t.Fatalf("the default port was treated as another hub: %v", err)
	}
}

func TestDesktopEnvRegisterRefusesAnotherHub(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer hub.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer other.Close()
	app := desktopEnvTestApp(t, hub.URL)
	if _, err := app.RegisterDesktopEnv(other.URL, "alice@example.com", []string{"macos"}); err == nil {
		t.Fatal("another hub issued a registration code")
	} else if !strings.Contains(err.Error(), "enrollment code") {
		t.Fatalf("the refusal does not point at the enrollment code: %v", err)
	}
}
