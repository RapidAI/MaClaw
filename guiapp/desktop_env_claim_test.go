package guiapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// desktopEnvFakeHub answers the claim, the verification and the enrollment
// of one hub. The codes follow the hub contract: one code per requested
// device kind, and the code of a computer without a kind comes back under
// an empty key.
type desktopEnvFakeHub struct {
	claimed  []map[string]any
	verified []map[string]any
	enrolled []map[string]any
	verifiedAnswer bool
	sentTo   string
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

func TestDesktopEnvRegisterEnrollsEverySelectedComputer(t *testing.T) {
	fake := &desktopEnvFakeHub{verifiedAnswer: true}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token", RemoteUserID: "alice",
	}}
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
	if len(fake.claimed) != 1 {
		t.Fatalf("claim calls %d", len(fake.claimed))
	}
	if fake.claimed[0]["account"] != "alice@example.com" {
		t.Fatalf("the claim named %v", fake.claimed[0]["account"])
	}
	wanted := desktopEnvFakeDevices(fake.claimed[0])
	if len(wanted) != 2 || wanted[0] != "macos" || wanted[1] != "ios_simulator" {
		t.Fatalf("the claim asked for %v", wanted)
	}
	if len(fake.enrolled) != 2 {
		t.Fatalf("enrollments %d", len(fake.enrolled))
	}
	spent := map[string]string{}
	for _, body := range fake.enrolled {
		kind, _ := body["device"].(string)
		code, _ := body["code"].(string)
		spent[kind] = code
		name, _ := body["name"].(string)
		if name == "" {
			t.Fatalf("no computer name %v", body)
		}
		if kind == "ios_simulator" && !strings.Contains(name, "iOS 模拟器") {
			t.Fatalf("the simulator computer is not told apart: %q", name)
		}
	}
	// Every computer spends the code the hub issued for its own kind.
	if spent["macos"] != "CODE-macos" || spent["ios_simulator"] != "CODE-ios_simulator" {
		t.Fatalf("the computers spent %v", spent)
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
		t.Fatalf("a verified claim still asks for a code: %+v", status)
	}
}

func TestDesktopEnvRegisterUsesTheEmptyDeviceListOutsideMacOS(t *testing.T) {
	fake := &desktopEnvFakeHub{verifiedAnswer: true}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token", RemoteUserID: "alice",
	}}
	svc := app.desktopEnv()
	svc.mu.Lock()
	svc.hostGOOS = "windows"
	svc.mu.Unlock()

	if _, err := app.RegisterDesktopEnv(hub.URL, "alice@example.com", []string{"macos"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.claimed) != 1 {
		t.Fatalf("claim calls %d", len(fake.claimed))
	}
	if devices := desktopEnvFakeDevices(fake.claimed[0]); len(devices) != 0 {
		t.Fatalf("the claim asked for %v", devices)
	}
	if len(fake.enrolled) != 1 {
		t.Fatalf("enrollments %d", len(fake.enrolled))
	}
	device, _ := fake.enrolled[0]["device"].(string)
	code, _ := fake.enrolled[0]["code"].(string)
	if device != "" || code != "CODE-SCREEN" {
		t.Fatalf("the own screen enrolled %v with %q", device, code)
	}
}

func TestDesktopEnvRegisterWaitsForTheVerificationCode(t *testing.T) {
	fake := &desktopEnvFakeHub{sentTo: "a***@example.com"}
	hub := httptest.NewServer(fake.handler(t))
	defer hub.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token", RemoteUserID: "alice",
	}}

	status, err := app.RegisterDesktopEnv(hub.URL, "bob@example.com", []string{"macos"})
	if err != nil {
		t.Fatal(err)
	}
	if !status.VerifyRequired || status.VerifySentTo != "a***@example.com" {
		t.Fatalf("the panel does not know a code is needed: %+v", status)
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

func TestDesktopEnvRegisterRefusesAnotherHub(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer hub.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer other.Close()
	app := &App{testHomeDir: t.TempDir(), configCacheValid: true, configCache: corelib.AppConfig{
		RemoteHubURL: hub.URL, RemoteMachineToken: "machine-token", RemoteUserID: "alice",
	}}
	if _, err := app.RegisterDesktopEnv(other.URL, "alice@example.com", []string{"macos"}); err == nil {
		t.Fatal("another hub issued a registration code")
	} else if !strings.Contains(err.Error(), "enrollment code") {
		t.Fatalf("the refusal does not point at the enrollment code: %v", err)
	}
}
