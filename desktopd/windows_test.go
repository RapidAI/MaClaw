package desktopd

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)


type fakeWindows struct {
	view      windowsView
	ran       []string
	exec      []string
	stopped   int
	removed   int
	failExec  bool
	port      string
	portErr   error
	portQuery []string
}

func (f *fakeWindows) Inspect(context.Context, string) (windowsView, error) {
	return f.view, nil
}

func (f *fakeWindows) Run(_ context.Context, args []string) error {
	f.ran = append([]string{}, args...)
	f.view = windowsView{Exists: true, Running: true, Image: desktop.WindowsImage, Display: "vnc"}
	return nil
}

func (f *fakeWindows) Exec(_ context.Context, _ string, argv []string) error {
	f.exec = append([]string{}, argv...)
	if f.failExec {
		return errors.New("overlay failed")
	}
	return nil
}

func (f *fakeWindows) Stop(context.Context, string) error {
	f.stopped++
	f.view.Running = false
	return nil
}

func (f *fakeWindows) Remove(context.Context, string) error {
	f.removed++
	f.view = windowsView{}
	return nil
}

func (f *fakeWindows) PublishedPort(_ context.Context, name, containerPort string) (string, error) {
	if f.portErr != nil {
		return "", f.portErr
	}
	f.portQuery = []string{name, containerPort}
	if f.port == "" {
		return "", errors.New("unpublished")
	}
	return f.port, nil
}

func TestEnsureWindowsPlansOverlayAndLeavesARunningDesktop(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true, Image: desktop.WindowsImage, Display: "vnc"}}
	svc := &Service{Windows: fake}
	got, err := svc.EnsureWindows(context.Background(), desktop.WindowsSpec{TenantID: "tenant", DesktopUser: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || fake.ran != nil {
		t.Fatalf("running desktop was recreated: %+v ran=%v", got, fake.ran)
	}
	if !strings.Contains(got.Overlay, "lowerdir=/opt/pocketnt/rootfs-base") || !strings.Contains(got.Overlay, "/upper") || !strings.Contains(got.Overlay, "/work") {
		t.Fatalf("overlay = %s", got.Overlay)
	}
	if strings.Contains(got.Overlay, "lowerdir=/,") || strings.HasSuffix(got.Overlay, "lowerdir=/") || strings.Contains(got.Overlay, "lowerdir=/opt/pocketnt,") {
		t.Fatal("overlay covers the install root")
	}
	if got.Drive != "--drive S=/shared" {
		t.Fatalf("drive = %s", got.Drive)
	}
}

func TestEnsureWindowsRecreatesOnImageDriftAndRollsBack(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true, Image: "maclaw-win:0", Display: "vnc"}, failExec: true}
	svc := &Service{Windows: fake}
	_, err := svc.EnsureWindows(context.Background(), desktop.WindowsSpec{TenantID: "tenant", DesktopUser: "alice"})
	if err == nil {
		t.Fatal("overlay failure was ignored")
	}
	if fake.stopped != 1 || fake.removed < 1 {
		t.Fatalf("cleanup = stop %d remove %d", fake.stopped, fake.removed)
	}
	joined := strings.Join(fake.exec, " ")
	if !strings.Contains(joined, "mount -t overlay") || strings.Contains(joined, "lowerdir=/ ") || strings.Contains(joined, "lowerdir=/opt/pocketnt,") {
		t.Fatalf("exec = %s", joined)
	}
	if !strings.Contains(joined, "lowerdir=/opt/pocketnt/rootfs-base") || !strings.Contains(joined, "/merged") {
		t.Fatalf("exec = %s", joined)
	}
}

func TestStopWindowsUnmountsBeforeStopping(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true}}
	svc := &Service{Windows: fake}
	if _, err := svc.StopWindows(context.Background(), "tenant", "alice"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(fake.exec, " ")
	if !strings.Contains(joined, "umount \"/shared\"") || !strings.Contains(joined, "umount \"/var/lib/maclaw/windows/state/") || !strings.Contains(joined, "/merged\"") {
		t.Fatalf("cleanup = %s", joined)
	}
	if fake.stopped != 1 {
		t.Fatalf("stopped = %d", fake.stopped)
	}
}

func TestEnsureWindowsCreatesRootfsBaseBeforeRun(t *testing.T) {
	root := t.TempDir()
	fake := &fakeWindows{}
	svc := &Service{Windows: fake, PocketNTRoot: root}
	_, err := svc.EnsureWindows(context.Background(), desktop.WindowsSpec{TenantID: "t", DesktopUser: "u"})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "rootfs-base"))
	if err != nil || !info.IsDir() {
		t.Fatalf("rootfs-base missing: %v", err)
	}
	if len(fake.ran) == 0 {
		t.Fatal("docker run did not happen")
	}
}

func TestWindowsViewUsesThePublishedPort(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.URL.Path == "/vnc/vnc.html" || r.URL.Path == "/vnc.html") && (r.URL.RawQuery == "autoconnect=1" || r.URL.RawQuery == "") {
			w.Header().Set("X-Novnc", "ok")
			_, _ = w.Write([]byte("novnc"))
			return
		}
		if r.URL.Path == "/websockify" {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, bufrw, err := hj.Hijack()
			if err != nil {
				return
			}
			key := r.Header.Get("Sec-WebSocket-Key")
			sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
			_, _ = bufrw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n")
			_ = bufrw.Flush()
			_ = conn.Close()
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()
	port := strings.TrimPrefix(upstream.URL, "http://127.0.0.1:")
	fake := &fakeWindows{port: port}
	mux := http.NewServeMux()
	registerWindowsViewRoutes(mux, &Service{Windows: fake}, func(r *http.Request) bool {
		return r.Header.Get("Authorization") == "Bearer ok"
	})
	container := "maclaw-win-" + strings.Repeat("ab", 8)
	req := httptest.NewRequest(http.MethodGet, "/v1/desktops/windows/"+container+"/vnc/vnc.html?autoconnect=1", nil)
	req.Header.Set("Authorization", "Bearer ok")
	req.RemoteAddr = "10.0.0.8:1234"
	remote := httptest.NewRecorder()
	mux.ServeHTTP(remote, req)
	if remote.Code != http.StatusOK || remote.Body.String() != "novnc" || remote.Header().Get("X-Novnc") != "ok" {
		t.Fatalf("published view code=%d body=%q", remote.Code, remote.Body.String())
	}
	if fake.portQuery[0] != container || fake.portQuery[1] != desktop.WindowsVNCPort {
		t.Fatalf("port query = %v", fake.portQuery)
	}
	bare := httptest.NewRequest(http.MethodGet, "/v1/desktops/windows/"+container+"?autoconnect=1", nil)
	bare.Header.Set("Authorization", "Bearer ok")
	bareRec := httptest.NewRecorder()
	mux.ServeHTTP(bareRec, bare)
	if bareRec.Code != http.StatusFound || bareRec.Header().Get("Location") != "/v1/desktops/windows/"+container+"/vnc.html?autoconnect=1" {
		t.Fatalf("bare view code=%d location=%q", bareRec.Code, bareRec.Header().Get("Location"))
	}
	for _, path := range []string{
		"/v1/desktops/windows/" + container + "/",
		"/v1/desktops/windows/" + container + "/vnc.html",
	} {
		page := httptest.NewRequest(http.MethodGet, path, nil)
		page.Header.Set("Authorization", "Bearer ok")
		page.RemoteAddr = "203.0.113.9:9"
		pageRec := httptest.NewRecorder()
		mux.ServeHTTP(pageRec, page)
		if pageRec.Code != http.StatusOK || pageRec.Body.String() != "novnc" {
			t.Fatalf("%s code=%d body=%s", path, pageRec.Code, pageRec.Body.String())
		}
	}
	missing := httptest.NewRequest(http.MethodGet, "/v1/desktops/windows/maclaw-win-"+strings.Repeat("cd", 8), nil)
	missing.Header.Set("Authorization", "Bearer ok")
	missingRec := httptest.NewRecorder()
	fake.port = ""
	fake.portErr = errors.New("No such container")
	mux.ServeHTTP(missingRec, missing)
	if missingRec.Code != http.StatusNotFound || !strings.Contains(missingRec.Body.String(), "not found") {
		t.Fatalf("missing container code=%d body=%s", missingRec.Code, missingRec.Body.String())
	}
	fake.portErr = errors.New("port is not published")
	unpublished := httptest.NewRecorder()
	mux.ServeHTTP(unpublished, missing)
	if unpublished.Code != http.StatusBadGateway || !strings.Contains(unpublished.Body.String(), "not published") {
		t.Fatalf("unpublished code=%d body=%s", unpublished.Code, unpublished.Body.String())
	}
	fake.port = port
	fake.portErr = nil
	slash := httptest.NewRequest(http.MethodGet, "/v1/desktops/windows/"+container+"/", nil)
	slash.Header.Set("Authorization", "Bearer ok")
	slash.RemoteAddr = "203.0.113.9:9"
	slashRec := httptest.NewRecorder()
	mux.ServeHTTP(slashRec, slash)
	if slashRec.Code == http.StatusUnauthorized || slashRec.Code == http.StatusForbidden || slashRec.Code == http.StatusNotFound || slashRec.Code == http.StatusBadRequest {
		t.Fatalf("container path rejected: %d body=%s", slashRec.Code, slashRec.Body.String())
	}
	viewer := httptest.NewServer(mux)
	defer viewer.Close()
	raw, err := net.Dial("tcp", strings.TrimPrefix(viewer.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	key := base64.StdEncoding.EncodeToString([]byte("windows-view-key"))
	_, _ = raw.Write([]byte("GET /v1/desktops/windows/" + container + "/websockify HTTP/1.1\r\nHost: " + strings.TrimPrefix(viewer.URL, "http://") + "\r\nAuthorization: Bearer ok\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: " + key + "\r\n\r\n"))
	status, err := bufio.NewReader(raw).ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("websockify upgrade=%q err=%v", status, err)
	}
	unauth := httptest.NewRequest(http.MethodGet, "/v1/desktops/windows/"+container+"/vnc/vnc.html", nil)
	unauth.RemoteAddr = "127.0.0.1:1234"
	denied := httptest.NewRecorder()
	mux.ServeHTTP(denied, unauth)
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("unauth code=%d", denied.Code)
	}
	keyOnly := httptest.NewRequest(http.MethodGet, "/v1/desktops/windows/"+strings.Repeat("ab", 8)+"/vnc.html", nil)
	keyOnly.Header.Set("Authorization", "Bearer ok")
	keyOnlyRec := httptest.NewRecorder()
	mux.ServeHTTP(keyOnlyRec, keyOnly)
	if keyOnlyRec.Code != http.StatusBadRequest {
		t.Fatalf("bare key code=%d", keyOnlyRec.Code)
	}
}

func TestWindowsOverlayIsPerBot(t *testing.T) {
	aliceKey, err := desktop.DesktopKey("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	bobKey, err := desktop.DesktopKey("tenant", "bob")
	if err != nil {
		t.Fatal(err)
	}
	alice := planWindowsOverlay(aliceKey)
	bob := planWindowsOverlay(bobKey)
	if alice.Lower != "/opt/pocketnt/rootfs-base" || alice.Lower != bob.Lower {
		t.Fatalf("shared lower = %s %s", alice.Lower, bob.Lower)
	}
	if alice.Upper == bob.Upper || alice.Merge == bob.Merge || alice.Work == bob.Work {
		t.Fatal("bots share a writable layer")
	}
	if alice.Shared != "/shared" || alice.DriveFlag() != "--drive S=/shared" {
		t.Fatalf("drive = %s %s", alice.Shared, alice.DriveFlag())
	}
	cleanup := strings.Join(WindowsOverlayCleanupArgs(aliceKey), " ")
	if !strings.Contains(cleanup, "umount \"/shared\"") || strings.Contains(cleanup, "rm -") {
		t.Fatalf("cleanup = %s", cleanup)
	}
	apply := strings.Join(WindowsOverlayApplyArgs("0123456789abcdef"), " ")
	if !strings.Contains(apply, "mountpoint -q") || !strings.Contains(apply, "rootfs-base") {
		t.Fatalf("overlay apply does not tolerate a raced mount:\n%s", apply)
	}
	injected := strings.Join(WindowsOverlayApplyArgs("alice;touch /tmp/pwn"), " ")
	if strings.Contains(injected, "touch") || !strings.Contains(injected, "/invalid/") {
		t.Fatalf("overlay key was interpolated: %s", injected)
	}
}

func TestEnsureKindWindowsDoesNotStartTheLinuxContainer(t *testing.T) {
	fake := &fakeWindows{}
	svc := &Service{Windows: fake, Run: func(context.Context, ...string) (string, error) {
		t.Fatal("windows ensure started the linux container")
		return "", nil
	}}
	err := svc.Ensure(context.Background(), Spec{TenantID: "tenant", UserID: "alice", DesktopType: desktop.BotDesktopTypeWindows})
	if err != nil {
		t.Fatal(err)
	}
	if fake.ran == nil || !strings.Contains(strings.Join(fake.ran, " "), desktop.WindowsImage) {
		t.Fatalf("windows runtime was not used: %v", fake.ran)
	}
}

func TestOpenSessionWindowsReportsPocketNT(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true, Image: desktop.WindowsImage, Display: "vnc"}}
	svc := &Service{Windows: fake}
	got, err := svc.OpenSession(context.Background(), Spec{TenantID: "tenant", UserID: "alice", DesktopType: desktop.BotDesktopTypeWindows})
	if err != nil {
		t.Fatal(err)
	}
	if got.DesktopType != desktop.BotDesktopTypeWindows || got.State != "running" || got.Display != "vnc" || !strings.Contains(got.Novnc, "maclaw-win-") || !strings.HasSuffix(got.Novnc, "/vnc.html?autoconnect=1&resize=scale") || strings.Contains(got.Novnc, "/vnc/vnc.html") {
		t.Fatalf("session = %+v", got)
	}
	if fake.ran != nil {
		t.Fatalf("a matching desktop was recreated: %v", fake.ran)
	}
}

func TestViewStateWindowsDoesNotInspectTheLinuxContainer(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true, Image: desktop.WindowsImage, Display: "vnc"}}
	svc := &Service{Windows: fake, Run: func(context.Context, ...string) (string, error) {
		t.Fatal("windows view inspected the linux container")
		return "", nil
	}}
	got, err := svc.ViewState(context.Background(), Spec{TenantID: "tenant", UserID: "alice", DesktopType: desktop.BotDesktopTypeWindows})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != DesktopRunning || got.DesktopType != desktop.BotDesktopTypeWindows || got.Novnc == "" {
		t.Fatalf("view = %+v", got)
	}
}

func TestReleaseWindowsBotDoesNotExecTheLinuxContainer(t *testing.T) {
	svc := &Service{Run: func(context.Context, ...string) (string, error) {
		t.Fatal("windows release exec'd the linux container")
		return "", nil
	}}
	got, err := svc.ReleaseBotKind(context.Background(), "tenant", "alice"+desktop.BotUserSep+"bot1", desktop.BotDesktopTypeWindows)
	if err != nil {
		t.Fatal(err)
	}
	if released, _ := got["released"].(bool); released {
		t.Fatalf("released = %#v", got)
	}
	mux := http.NewServeMux()
	registerBotRelease(mux, svc, func(*http.Request) bool { return true })
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/bot-release", strings.NewReader(`{"tenant_id":"tenant","user_id":"alice","bot_id":"bot1","desktop_type":"windows"}`))
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bot-release with separate bot_id: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestStopKindWindowsKeepsTheVolume(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true}}
	svc := &Service{Windows: fake}
	got, err := svc.StopKind(context.Background(), "tenant", "alice", desktop.BotDesktopTypeWindows)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "stopped" || fake.removed != 0 || !strings.HasPrefix(got.Container, "maclaw-win-") {
		t.Fatalf("stop = %+v removed=%d", got, fake.removed)
	}
}

func TestStopWindowsKeepsTheVolume(t *testing.T) {
	fake := &fakeWindows{view: windowsView{Exists: true, Running: true}}
	svc := &Service{Windows: fake}
	got, err := svc.StopWindows(context.Background(), "tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "stopped" || fake.removed != 0 || got.Volume == "" {
		t.Fatalf("stop removed data: %+v removed=%d", got, fake.removed)
	}
}


func TestPublishedPortKeepsOnlyADialableHostPort(t *testing.T) {
	got, err := publishedPort("6080/tcp -> 127.0.0.1:32768\n6080/tcp -> [::]:32768\n")
	if err != nil || got != "32768" {
		t.Fatalf("port=%q err=%v", got, err)
	}
	for _, raw := range []string{"6080/tcp -> 0.0.0.0:0", "6080/tcp -> [::]:65536", "not-a-port", ""} {
		if _, err := publishedPort(raw); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}

func TestWindowsViewBarePathRedirectsBeforeProxying(t *testing.T) {
	svc := &Service{Windows: &fakeWindows{port: "32768"}}
	mux := http.NewServeMux()
	registerWindowsViewRoutes(mux, svc, func(*http.Request) bool { return true })
	rec := httptest.NewRecorder()
	container := "maclaw-win-" + strings.Repeat("ab", 8)
	req := httptest.NewRequest(http.MethodGet, "/v1/desktops/windows/"+container+"?autoconnect=1", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.10")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != "/v1/desktops/windows/"+container+"/vnc.html?autoconnect=1" {
		t.Fatalf("location=%q", got)
	}
}

func TestWindowsViewDropsCallerForwardedHeaders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, r.Header.Get("X-Forwarded-For"))
	}))
	defer upstream.Close()
	port := upstream.Listener.Addr().(*net.TCPAddr).Port
	svc := &Service{Windows: &fakeWindows{port: strconv.Itoa(port)}}
	mux := http.NewServeMux()
	registerWindowsViewRoutes(mux, svc, func(*http.Request) bool { return true })
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/desktops/windows/maclaw-win-"+strings.Repeat("ab", 8)+"/vnc.html", nil)
	req.RemoteAddr = "192.0.2.8:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.10, 198.51.100.4")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "203.0.113.10") || !strings.Contains(rec.Body.String(), "192.0.2.8") {
		t.Fatalf("status=%d forwarded=%q", rec.Code, rec.Body.String())
	}
}
