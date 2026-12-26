package desktopd

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// redroidProxyFixture opens one android_tablet session with the proxy URL
// set on the service and returns the recorded host (adb) argv lines plus the
// adb host port the container was published on. The container starts absent,
// so the session creates it, boots it, and then applies the proxy.
func redroidProxyFixture(t *testing.T, proxyURL string) ([]string, int) {
	t.Helper()
	withBinderMount(t)
	var mu sync.Mutex
	var hostCalls []string
	svc := &Service{
		AdvertiseHost:   "docker.example",
		DesktopProxyURL: proxyURL,
		redroidGPU:      redroidGPUGuestProbe(),
		Run: func(_ context.Context, args ...string) (string, error) {
			switch args[0] {
			case "image":
				return "sha256:redroid", nil
			case "inspect":
				return "", fmt.Errorf("%w: no such container", ErrDocker)
			case "volume":
				if len(args) > 1 && args[1] == "inspect" {
					return "", fmt.Errorf("%w: no such volume", ErrDocker)
				}
				return args[len(args)-1], nil
			case "run":
				return "redroid-id", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			mu.Lock()
			hostCalls = append(hostCalls, strings.Join(args, " "))
			mu.Unlock()
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return "connected to " + args[2], nil
			}
			return "", nil
		},
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
	}
	spec := Spec{
		TenantID: "tenant", UserID: "alice", BotID: "bot_1",
		DesktopType: desktop.BotDesktopTypeAndroidTablet,
		Orientation: "portrait",
	}
	if _, err := svc.openRedroidSession(context.Background(), spec); err != nil {
		t.Fatalf("openRedroidSession: %v", err)
	}
	// Keyboard and browser installs run after ready and append to the same
	// slice. Copy under the lock so the caller does not race those writes.
	mu.Lock()
	recorded := append([]string(nil), hostCalls...)
	mu.Unlock()
	port, err := desktop.RedroidADBHostPort("tenant", desktop.BotDesktopUser("alice", "bot_1"))
	if err != nil {
		t.Fatal(err)
	}
	return recorded, port
}

func TestRedroidProxyWrittenAfterBoot(t *testing.T) {
	hostCalls, port := redroidProxyFixture(t, "http://172.17.0.1:18083")
	serial := desktop.RedroidADBSerial(port)
	joined := strings.Join(hostCalls, "\n")
	wantProxy := "adb -s " + serial + " shell settings put global http_proxy 172.17.0.1:18083"
	if !strings.Contains(joined, wantProxy) {
		t.Fatalf("missing global http_proxy write %q:\n%s", wantProxy, joined)
	}
	wantExcl := "adb -s " + serial + " shell settings put global global_http_proxy_exclusion_list localhost,127.0.0.1,::1"
	if !strings.Contains(joined, wantExcl) {
		t.Fatalf("missing exclusion list write %q:\n%s", wantExcl, joined)
	}
	// Boot must complete before the proxy is written: the wait-for-device
	// argv precedes the settings write in the recorded order.
	bootIdx := strings.Index(joined, "wait-for-device")
	proxyIdx := strings.Index(joined, "settings put global http_proxy")
	if bootIdx < 0 || proxyIdx < 0 || bootIdx > proxyIdx {
		t.Fatalf("proxy write must follow boot completion:\n%s", joined)
	}
}

func TestRedroidProxyStripsSchemeAndUserinfo(t *testing.T) {
	hostCalls, _ := redroidProxyFixture(t, "http://user:secret@10.0.0.5:8080")
	joined := strings.Join(hostCalls, "\n")
	if !strings.Contains(joined, "settings put global http_proxy 10.0.0.5:8080") {
		t.Fatalf("proxy host:port was not stripped of scheme/userinfo:\n%s", joined)
	}
	if strings.Contains(joined, "secret") || strings.Contains(joined, "http://") {
		t.Fatalf("scheme or credentials leaked into adb argv:\n%s", joined)
	}
}

func TestRedroidProxyClearedWhenUnset(t *testing.T) {
	hostCalls, port := redroidProxyFixture(t, "")
	serial := desktop.RedroidADBSerial(port)
	joined := strings.Join(hostCalls, "\n")
	wantClear := "adb -s " + serial + " shell settings put global http_proxy :0"
	if !strings.Contains(joined, wantClear) {
		t.Fatalf("missing proxy clear %q:\n%s", wantClear, joined)
	}
	if strings.Contains(joined, "http_proxy 1") || strings.Contains(joined, "http_proxy 172") {
		t.Fatalf("a proxy address was written for an empty configuration:\n%s", joined)
	}
}

func TestRedroidProxyClearedWhenUnparseable(t *testing.T) {
	hostCalls, _ := redroidProxyFixture(t, "not a url at all")
	joined := strings.Join(hostCalls, "\n")
	if !strings.Contains(joined, "settings put global http_proxy :0") {
		t.Fatalf("unparseable proxy URL must fall back to clearing:\n%s", joined)
	}
	if strings.Contains(joined, "not a url") {
		t.Fatalf("raw misconfigured text leaked into adb argv:\n%s", joined)
	}
}

// A redroid container that already runs with matching device labels must be
// reused as is: the proxy refresh is an adb write, never an rm/run cycle.
func TestRedroidProxyDoesNotRecreateContainer(t *testing.T) {
	spec := Spec{
		TenantID: "tenant", UserID: "alice", BotID: "bot_1",
		DesktopType: desktop.BotDesktopTypeAndroidTablet,
		Orientation: "portrait",
	}
	resolved, err := desktop.NormalizeRedroidSpec(redroidSpecOf(spec))
	if err != nil {
		t.Fatal(err)
	}
	var dockerCalls []string
	svc := &Service{
		AdvertiseHost:   "docker.example",
		DesktopProxyURL: "http://172.17.0.1:18083",
		redroidGPU:      redroidGPUGuestProbe(),
		Run: func(_ context.Context, args ...string) (string, error) {
			dockerCalls = append(dockerCalls, strings.Join(args, " "))
			if len(args) > 0 && args[0] == "inspect" && args[len(args)-1] != resolved.Spec.Image {
				// A container that already exists, runs, and matches the
				// spec's device labels. inspectRedroid parses pipe-separated
				// fields: running|image|device|orientation|adb_port.
				return "true|" + resolved.Spec.Image + "|" + string(resolved.Kind) + "|" +
					string(resolved.Orient) + "|" + strconv.Itoa(resolved.ADBPort), nil
			}
			if len(args) > 0 && args[0] == "image" {
				return "sha256:redroid", nil
			}
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return "already connected to " + args[2], nil
			}
			return "", nil
		},
		fdroidHook:      func(int) {},
		adbKeyboardHook: func(int) {},
		browserHook:     func(int) {},
	}
	if _, err := svc.openRedroidSession(context.Background(), spec); err != nil {
		t.Fatalf("openRedroidSession: %v", err)
	}
	joined := strings.Join(dockerCalls, "\n")
	if strings.Contains(joined, "rm -f") || strings.Contains(joined, "run -d") {
		t.Fatalf("proxy write recreated the redroid container:\n%s", joined)
	}
}

// redroidRefreshFixture seeds one remembered redroid container on the service
// and runs refreshRedroidProxies, returning the recorded host (adb) argv
// lines. The docker runner records separately so the test can prove no
// container was recreated.
func redroidRefreshFixture(t *testing.T, proxyURL, connectOut string) (hostCalls, dockerCalls []string) {
	t.Helper()
	svc := &Service{
		DesktopProxyURL: proxyURL,
		Run: func(_ context.Context, args ...string) (string, error) {
			dockerCalls = append(dockerCalls, strings.Join(args, " "))
			return "", nil
		},
		RunHost: func(_ context.Context, args ...string) (string, error) {
			hostCalls = append(hostCalls, strings.Join(args, " "))
			if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
				return connectOut, nil
			}
			return "", nil
		},
	}
	port, err := desktop.RedroidADBHostPort("tenant", desktop.BotDesktopUser("alice", "bot_1"))
	if err != nil {
		t.Fatal(err)
	}
	svc.redroidDisplays = map[string]redroidDisplay{
		redroidDisplayKey("tenant", desktop.BotDesktopUser("alice", "bot_1")): {
			ADBPort: port,
			Serial:  desktop.RedroidADBSerial(port),
		},
	}
	svc.refreshRedroidProxies()
	return hostCalls, dockerCalls
}

func TestRedroidProxyRefreshWritesRunningContainer(t *testing.T) {
	hostCalls, dockerCalls := redroidRefreshFixture(t, "http://172.17.0.1:18083", "connected to 127.0.0.1:51700")
	port, err := desktop.RedroidADBHostPort("tenant", desktop.BotDesktopUser("alice", "bot_1"))
	if err != nil {
		t.Fatal(err)
	}
	serial := desktop.RedroidADBSerial(port)
	joined := strings.Join(hostCalls, "\n")
	if !strings.Contains(joined, "adb connect "+serial) {
		t.Fatalf("refresh must reconnect adb before writing:\n%s", joined)
	}
	want := "adb -s " + serial + " shell settings put global http_proxy 172.17.0.1:18083"
	if !strings.Contains(joined, want) {
		t.Fatalf("refresh missing proxy write %q:\n%s", want, joined)
	}
	dockerJoined := strings.Join(dockerCalls, "\n")
	if strings.Contains(dockerJoined, "rm -f") || strings.Contains(dockerJoined, "run -d") || strings.Contains(dockerJoined, "stop") {
		t.Fatalf("refresh must never recreate or stop a container:\n%s", dockerJoined)
	}
}

func TestRedroidProxyRefreshIsIdempotent(t *testing.T) {
	svc := &Service{
		DesktopProxyURL: "http://172.17.0.1:18083",
		Run:             func(_ context.Context, args ...string) (string, error) { return "", nil },
	}
	var writes int
	svc.RunHost = func(_ context.Context, args ...string) (string, error) {
		if len(args) >= 2 && args[0] == "adb" && args[1] == "connect" {
			return "connected to 127.0.0.1:51700", nil
		}
		for _, a := range args {
			if strings.Contains(a, "http_proxy") && !strings.Contains(a, "exclusion") {
				writes++
			}
		}
		return "", nil
	}
	port, err := desktop.RedroidADBHostPort("tenant", desktop.BotDesktopUser("alice", "bot_1"))
	if err != nil {
		t.Fatal(err)
	}
	key := redroidDisplayKey("tenant", desktop.BotDesktopUser("alice", "bot_1"))
	svc.redroidDisplays = map[string]redroidDisplay{key: {ADBPort: port, Serial: desktop.RedroidADBSerial(port)}}
	svc.refreshRedroidProxies()
	first := writes
	svc.refreshRedroidProxies()
	if first == 0 || writes != first*2 {
		t.Fatalf("two refreshes must write the same rows twice (first=%d total=%d)", first, writes)
	}
}

func TestRedroidProxyRefreshSkipsDeadContainer(t *testing.T) {
	hostCalls, _ := redroidRefreshFixture(t, "http://172.17.0.1:18083", "cannot connect to 127.0.0.1:51700")
	joined := strings.Join(hostCalls, "\n")
	if strings.Contains(joined, "settings put") {
		t.Fatalf("an unreachable container must not receive settings writes:\n%s", joined)
	}
}

func TestRedroidProxyRefreshClearsWhenUnset(t *testing.T) {
	hostCalls, _ := redroidRefreshFixture(t, "", "connected to 127.0.0.1:51700")
	joined := strings.Join(hostCalls, "\n")
	if !strings.Contains(joined, "settings put global http_proxy :0") {
		t.Fatalf("clearing the panel config must clear the android proxy:\n%s", joined)
	}
}

func TestRedroidProxyHostPortParse(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"  ", ""},
		{"http://172.17.0.1:18083", "172.17.0.1:18083"},
		{"http://user:pass@10.0.0.5:8080", "10.0.0.5:8080"},
		{"https://10.0.0.5:8443/path?q=1", "10.0.0.5:8443"},
		{"172.17.0.1:18083", "172.17.0.1:18083"}, // bare host:port accepted like Linux/curl
		{"http://172.17.0.1", ""},                // missing port: cannot express host:port
		{"not a url", ""},                        // unparseable
		{"http://[fd00::1]:18083", "[fd00::1]:18083"},
	}
	for _, tc := range cases {
		if got := redroidProxyHostPort(tc.in); got != tc.want {
			t.Errorf("redroidProxyHostPort(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
