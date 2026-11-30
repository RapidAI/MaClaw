package desktopd

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestMigrationCleanupSurvivesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cleaned := false
	svc := &Service{Run: func(cmdCtx context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(line, "run ") && strings.Contains(line, "maclaw-migrate-"):
			cancel()
			return "id", nil
		case strings.HasPrefix(line, "exec maclaw-migrate-"):
			return "", context.Canceled
		case strings.HasPrefix(line, "rm -f maclaw-migrate-"):
			_, hasDeadline := cmdCtx.Deadline()
			cleaned = cmdCtx.Err() == nil && hasDeadline
			return "", nil
		default:
			return "", nil
		}
	}}
	if err := svc.migrateLiveFiles(ctx, containerName("tenant", "alice"), Spec{TenantID: "tenant", UserID: "alice"}); err == nil {
		t.Fatal("migration error was hidden")
	}
	if !cleaned {
		t.Fatal("migration temporary container cleanup was canceled or unbounded")
	}
}

func readyMounts(t *testing.T, tenantID, userID string) string {
	t.Helper()
	mounts, err := desktop.UserMounts(tenantID, userID)
	if err != nil {
		t.Fatal(err)
	}
	parts := make([]string, 0, len(mounts))
	for _, mount := range mounts {
		parts = append(parts, mount.Volume+"="+mount.Target)
	}
	return strings.Join(parts, " ")
}

func TestRecreateReasonDecidesImageMigration(t *testing.T) {
	mounts := readyMounts(t, "tenant", "alice")
	state, err := desktop.StateImage("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	spec := func(image string) Spec {
		return Spec{TenantID: "tenant", UserID: "alice", Image: image, ShmSize: "1g"}
	}
	cases := []struct {
		name      string
		container containerState
		spec      Spec
		proxy     string
		recreate  bool
	}{
		{"no container", containerState{}, spec("maclaw-gui:2"), "", false},
		{"legacy container still on legacy image", containerState{Exists: true, Shm: "1g", Mounts: mounts, ConfigImage: "maclaw-gui:1"}, spec("maclaw-gui:1"), "", false},
		{"legacy container from v1 state image stays on v1", containerState{Exists: true, Shm: "1g", Mounts: mounts, ConfigImage: state}, spec("maclaw-gui:1"), "", false},
		{"legacy container moves to v2", containerState{Exists: true, Shm: "1g", Mounts: mounts, ConfigImage: "maclaw-gui:1"}, spec("maclaw-gui:2"), "", true},
		{"legacy state-image container moves to v2", containerState{Exists: true, Shm: "1g", Mounts: mounts, ConfigImage: state}, spec("maclaw-gui:2"), "", true},
		{"labelled v2 container from its state image", containerState{Exists: true, Shm: "1g", Mounts: mounts, Image: "maclaw-gui:2", ConfigImage: state}, spec("maclaw-gui:2"), "", false},
		{"labelled container moves to a new tag", containerState{Exists: true, Shm: "1g", Mounts: mounts, Image: "maclaw-gui:2", ConfigImage: "maclaw-gui:2"}, spec("maclaw-gui:3"), "", true},
		{"label wins over config image", containerState{Exists: true, Shm: "1g", Mounts: mounts, Image: "maclaw-gui:2", ConfigImage: "maclaw-gui:1"}, spec("maclaw-gui:2"), "", false},
		{"shm changed", containerState{Exists: true, Shm: "512m", Mounts: mounts, Image: "maclaw-gui:2"}, spec("maclaw-gui:2"), "", true},
		{"shm case only", containerState{Exists: true, Shm: "1G", Mounts: mounts, Image: "maclaw-gui:2"}, spec("maclaw-gui:2"), "", false},
		{"private volumes missing", containerState{Exists: true, Shm: "1g", Image: "maclaw-gui:2"}, spec("maclaw-gui:2"), "", true},
		{"proxy added to an existing desktop", containerState{Exists: true, Shm: "1g", Mounts: mounts, Image: "maclaw-gui:2"}, spec("maclaw-gui:2"), "http://172.17.0.1:18083", true},
		{"proxy unchanged", containerState{Exists: true, Shm: "1g", Mounts: mounts, Image: "maclaw-gui:2", DesktopProxy: "http://172.17.0.1:18083"}, spec("maclaw-gui:2"), "http://172.17.0.1:18083", false},
		{"proxy removed from an existing desktop", containerState{Exists: true, Shm: "1g", Mounts: mounts, Image: "maclaw-gui:2", DesktopProxy: "http://172.17.0.1:18083"}, spec("maclaw-gui:2"), "", true},
	}
	for _, tc := range cases {
		reason := (&Service{DesktopProxyURL: tc.proxy}).recreateReason(tc.container, tc.spec)
		if (reason != "") != tc.recreate {
			t.Errorf("%s: reason=%q want recreate=%v", tc.name, reason, tc.recreate)
		}
	}
}

func TestStateImageIsOnlyUsedForItsOwnBaseImage(t *testing.T) {
	cases := []struct {
		label, requested string
		usable           bool
	}{
		{"", "maclaw-gui:1", true},
		{"<no value>", "maclaw-gui:1", true},
		{"", "maclaw-gui:2", false},
		{"maclaw-gui:1", "maclaw-gui:2", false},
		{"maclaw-gui:2", "maclaw-gui:2", true},
		{"maclaw-gui:2", "maclaw-gui:3", false},
	}
	for _, tc := range cases {
		if got := stateImageUsable(tc.label, tc.requested); got != tc.usable {
			t.Errorf("label=%q requested=%q usable=%v want %v", tc.label, tc.requested, got, tc.usable)
		}
	}
}

func TestParseInspectReadsOldAndNewFormats(t *testing.T) {
	old := parseInspect("true|512m|a=/desktops b=/opt ")
	if !old.Exists || !old.Running || old.Shm != "512m" || old.Image != "" || old.ConfigImage != "" || containerImage(old) != desktop.LegacyImage {
		t.Fatalf("old=%#v", old)
	}
	current := parseInspect("false|1g|a=/desktops |maclaw-gui:2|maclaw-desktop-user-0123456789abcdef:state")
	if current.Running || current.Image != "maclaw-gui:2" || containerImage(current) != "maclaw-gui:2" || current.Mounts != "a=/desktops " {
		t.Fatalf("current=%#v", current)
	}
	missing := parseInspect("true||a=/desktops|<no value>|maclaw-gui:1")
	if missing.Shm != "" || missing.Image != "" || containerImage(missing) != "maclaw-gui:1" {
		t.Fatalf("missing=%#v", missing)
	}
	proxied := parseInspect("true|1g|a=/desktops |maclaw-gui:2|maclaw-gui:2|http://172.17.0.1:18083")
	if !proxied.Running || proxied.DesktopProxy != "http://172.17.0.1:18083" || proxied.Image != "maclaw-gui:2" {
		t.Fatalf("proxied=%#v", proxied)
	}
}

// fakeDocker answers the docker calls a session makes for alice. stateLabel
// is the maclaw.image label of her state image ("missing" when there is none).
type fakeDocker struct {
	t          *testing.T
	inspect    string
	stateLabel string
	commands   []string
}

func (f *fakeDocker) run(_ context.Context, args ...string) (string, error) {
	line := strings.Join(args, " ")
	f.commands = append(f.commands, line)
	switch args[0] {
	case "inspect":
		if f.inspect == "" {
			return "", errString("Error: No such object")
		}
		return f.inspect, nil
	case "image":
		if strings.Contains(line, ":state") {
			if f.stateLabel == "missing" {
				return "", errString("Error: No such image")
			}
			return f.stateLabel, nil
		}
		return "sha256:base", nil
	case "commit":
		// The committed state carries the label keepUserLayer passed.
		for i, arg := range args {
			if arg == "--change" && i+1 < len(args) {
				value := strings.TrimPrefix(args[i+1], "LABEL "+desktop.ImageLabel+"=")
				f.stateLabel = strings.Trim(value, `"`)
			}
		}
		return "sha256:state", nil
	case "rmi":
		f.stateLabel = "missing"
		return "untagged", nil
	case "tag", "rm", "run", "stop", "update", "start", "volume", "cp", "create":
		return "ok", nil
	case "exec":
		return `{"display":":20","cdp_port":19020}`, nil
	case "port":
		return "0.0.0.0:32768", nil
	}
	return "", errString("unexpected " + line)
}

func (f *fakeDocker) has(prefix, part string) bool {
	for _, line := range f.commands {
		if strings.HasPrefix(line, prefix) && strings.Contains(line, part) {
			return true
		}
	}
	return false
}

func TestV1DesktopMovesToV2AndKeepsPrivateVolumes(t *testing.T) {
	state, err := desktop.StateImage("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	prev := strings.TrimSuffix(state, ":state") + ":prev"
	name := "maclaw-desktop-" + mustKey(t, "tenant", "alice")
	// A container created by the old desktopd: no maclaw.image label, running
	// from her v1-based state image that has no label either.
	f := &fakeDocker{t: t, inspect: "true|1g|" + readyMounts(t, "tenant", "alice") + "||" + state, stateLabel: ""}
	svc := &Service{AdvertiseHost: "docker.example", Run: f.run}
	if _, err := svc.OpenSession(context.Background(), Spec{TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2", ShmSize: "1g"}); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(f.commands, "\n")
	if !f.has("stop ", name) || !f.has("rm -f", name) {
		t.Fatalf("v1 desktop was not replaced:\n%s", joined)
	}
	if !f.has("commit ", `LABEL maclaw.image="maclaw-gui:1"`) {
		t.Fatalf("old layer was not kept with its base image:\n%s", joined)
	}
	if !f.has("tag ", state+" "+prev) || !f.has("rmi ", state) {
		t.Fatalf("stale v1 state image was not set aside:\n%s", joined)
	}
	if strings.Contains(joined, "volume rm") || strings.Contains(joined, "rmi "+prev) {
		t.Fatalf("migration deleted user data:\n%s", joined)
	}
	ran := false
	for _, line := range f.commands {
		if !strings.HasPrefix(line, "run ") || !strings.Contains(line, "--name "+name) {
			continue
		}
		ran = true
		if !strings.Contains(line, " maclaw-gui:2 -c") || strings.Contains(line, state) {
			t.Fatalf("new desktop did not start from v2: %s", line)
		}
		if !strings.Contains(line, "--label maclaw.image=maclaw-gui:2") {
			t.Fatalf("new desktop is not labelled with its image: %s", line)
		}
		mounts, _ := desktop.UserMounts("tenant", "alice")
		for _, mount := range mounts {
			if !strings.Contains(line, mount.Volume+":"+mount.Target) {
				t.Fatalf("new desktop lost %s: %s", mount.Target, line)
			}
		}
	}
	if !ran {
		t.Fatalf("no new desktop:\n%s", joined)
	}
	for i, line := range f.commands {
		if strings.HasPrefix(line, "rm -f "+name) {
			flushed := false
			for _, before := range f.commands[:i] {
				if strings.Contains(before, " flush ") {
					flushed = true
				}
			}
			if !flushed {
				t.Fatal("desktop removed before the browser wrote the login")
			}
		}
	}
}

func TestSameImageTagReusesDesktopAndUserLayer(t *testing.T) {
	state, err := desktop.StateImage("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDocker{t: t, inspect: "false|1g|" + readyMounts(t, "tenant", "alice") + "|maclaw-gui:2|" + state, stateLabel: "maclaw-gui:2"}
	svc := &Service{AdvertiseHost: "docker.example", Run: f.run}
	created, err := svc.Create(context.Background(), Spec{TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2", ShmSize: "1g"})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range f.commands {
		for _, bad := range []string{"rm ", "commit ", "tag ", "rmi ", "run "} {
			if strings.HasPrefix(line, bad) {
				t.Fatalf("same image rebuilt the desktop: %s", line)
			}
		}
	}
	if !f.has("start ", "maclaw-desktop-") || created.Image != state {
		t.Fatalf("desktop=%#v commands=%v", created, f.commands)
	}
}

func TestNewDesktopUsesMatchingStateImage(t *testing.T) {
	state, err := desktop.StateImage("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDocker{t: t, stateLabel: "maclaw-gui:2"}
	svc := &Service{AdvertiseHost: "docker.example", Run: f.run}
	if _, err := svc.Create(context.Background(), Spec{TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2"}); err != nil {
		t.Fatal(err)
	}
	if !f.has("run ", state+" -c") || !f.has("run ", "--label maclaw.image=maclaw-gui:2") || f.has("tag ", state) {
		t.Fatalf("matching state image was not used: %v", f.commands)
	}
	// The state image's supervisor may be older than the image: refresh it.
	if !f.has("create ", "maclaw-gui:2") || !f.has("cp ", "-supervisor:/desktop_supervisor.py") || !f.has("cp ", ":/desktop_supervisor.py") {
		t.Fatalf("supervisor was not refreshed from the base image: %v", f.commands)
	}
}

func TestNewDesktopFromBaseImageSkipsSupervisorRefresh(t *testing.T) {
	f := &fakeDocker{t: t}
	svc := &Service{AdvertiseHost: "docker.example", Run: f.run}
	if _, err := svc.Create(context.Background(), Spec{TenantID: "tenant", UserID: "bob", Image: "maclaw-gui:2"}); err != nil {
		t.Fatal(err)
	}
	if f.has("cp ", "desktop_supervisor.py") {
		t.Fatalf("base-image desktop got a supervisor copy: %v", f.commands)
	}
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	img.Set(1, 1, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestScreenshotCapturesTheUsersDisplay(t *testing.T) {
	want := testPNG(t)
	var got []string
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		got = append([]string(nil), args...)
		return base64.StdEncoding.EncodeToString(want) + "\n", nil
	}}
	data, err := svc.Screenshot(context.Background(), "tenant", "alice", "")
	if err != nil || !bytes.Equal(data, want) {
		t.Fatalf("data=%d bytes err=%v", len(data), err)
	}
	name := "maclaw-desktop-" + mustKey(t, "tenant", "alice")
	shot := commandPayload(t, got)
	if got[1] != name || shot.Op != "shot" || shot.Display != desktop.DefaultDisplay {
		t.Fatalf("docker args=%v shot=%+v", got, shot)
	}
	if !strings.Contains(shot.Script, "import -window root") || !strings.Contains(shot.Script, "scrot") || !strings.Contains(shot.Script, "base64 -w0") {
		t.Fatalf("script=%s", shot.Script)
	}
	if _, err := svc.Screenshot(context.Background(), "tenant", "alice", ":20; rm -rf /"); err == nil {
		t.Fatal("invalid display was accepted")
	}
	if _, err := svc.Screenshot(context.Background(), "tenant", "", ":20"); err == nil {
		t.Fatal("missing user was accepted")
	}
	bad := &Service{Run: func(context.Context, ...string) (string, error) {
		return base64.StdEncoding.EncodeToString([]byte("not a png")), nil
	}}
	if _, err := bad.Screenshot(context.Background(), "tenant", "alice", ":20"); err == nil {
		t.Fatal("non-PNG output was accepted")
	}
}

func TestScreenshotSaveWritesTheDesktopFile(t *testing.T) {
	want := testPNG(t)
	var script string
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		script = commandPayload(t, args).Script
		return base64.StdEncoding.EncodeToString(want), nil
	}}
	data, saved, err := svc.CaptureScreenshot(context.Background(), "tenant", "alice", ":20", "baidu_screenshot.png")
	if err != nil || !bytes.Equal(data, want) || saved != "/home/desktop/Desktop/baidu_screenshot.png" {
		t.Fatalf("saved=%q err=%v", saved, err)
	}
	if !strings.Contains(script, `cp "$f" /home/desktop/Desktop/baidu_screenshot.png`) || !strings.Contains(script, "mkdir -p /home/desktop/Desktop") {
		t.Fatalf("script=%s", script)
	}
	called := false
	svc.Run = func(context.Context, ...string) (string, error) {
		called = true
		return "", nil
	}
	if _, _, err := svc.CaptureScreenshot(context.Background(), "tenant", "alice", ":20", "../secret.png"); err == nil || called {
		t.Fatalf("bad name err=%v called=%v", err, called)
	}
}

func TestScreenshotEndpointNeedsTokenAndReturnsPNG(t *testing.T) {
	want := testPNG(t)
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		return base64.StdEncoding.EncodeToString(want), nil
	}}
	srv := httptest.NewServer(Handler(svc, "primary-token", "", nil, nil))
	defer srv.Close()
	get := func(token string) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/desktops/screenshot?tenant_id=tenant&user_id=alice", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	for _, token := range []string{"", "wrong"} {
		resp := get(token)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("token %q status=%d", token, resp.StatusCode)
		}
	}
	resp := get("primary-token")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || !bytes.Equal(body, want) {
		t.Fatalf("status=%d type=%q body=%d bytes", resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/desktops/screenshot", strings.NewReader(`{"tenant_id":"tenant","user_id":"alice","display":"bad"}`))
	req.Header.Set("Authorization", "Bearer primary-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid display status=%d", resp.StatusCode)
	}
}

func TestV2ImageBuildKeepsTheDesktopContract(t *testing.T) {
	raw, err := os.ReadFile("image/Dockerfile.v2")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{"ARG BASE_IMAGE=", "ARG APT_MIRROR=", "COPY desktop_supervisor.py /desktop_supervisor.py", "chmod 755 /desktop_supervisor.py", `VOLUME ["/desktops"]`, "chromium", "fonts-noto-cjk", "xvfb", "xdotool", "x11vnc", "novnc", "python3-websockify", "imagemagick", "scrot", "xfce4-session", "fcitx5", "libclose_range_shim.so", "/etc/ld.so.preload"} {
		if !strings.Contains(text, want) {
			t.Fatalf("Dockerfile.v2 missing %s", want)
		}
	}
	// /opt and /usr/local are per-user volumes that hide anything the image
	// puts there, and FROM maclaw-gui:1 would tie v2 to the old image.
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "FROM maclaw-gui") || strings.Contains(line, " /opt/") || strings.Contains(line, " /usr/local/") {
			t.Fatalf("Dockerfile.v2 line breaks the per-user volumes: %s", line)
		}
	}
	for _, file := range []string{"image/close_range_shim.c", "image/fcitx5-profile"} {
		if _, err := os.Stat(file); err != nil {
			t.Fatal(err)
		}
	}
	// Every COPY source must exist under image/ so any packaging that ships
	// the directory stays a complete build context. A staged context missing
	// theme/ once failed the host build at COPY time.
	for _, dockerfile := range []string{"image/Dockerfile", "image/Dockerfile.v2"} {
		raw, err := os.ReadFile(dockerfile)
		if err != nil {
			t.Fatal(err)
		}
		// Drop comment lines, then join backslash continuations so a
		// multi-line COPY is checked whole — docker drops comment lines
		// inside continuations too.
		var logical []string
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if n := len(logical); n > 0 && strings.HasSuffix(logical[n-1], "\\") {
				logical[n-1] = strings.TrimSuffix(logical[n-1], "\\") + " " + line
			} else {
				logical = append(logical, line)
			}
		}
		for _, line := range logical {
			fields := strings.Fields(line)
			if len(fields) == 0 || (!strings.EqualFold(fields[0], "COPY") && !strings.EqualFold(fields[0], "ADD")) {
				continue
			}
			fields = fields[1:]
			isFromStage := false
			for len(fields) > 0 && strings.HasPrefix(fields[0], "--") {
				if strings.HasPrefix(fields[0], "--from=") {
					isFromStage = true
				}
				fields = fields[1:]
			}
			if isFromStage || len(fields) < 2 {
				continue
			}
			for _, src := range fields[:len(fields)-1] {
				// ADD can fetch URLs; those are not context files.
				if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
					continue
				}
				if _, err := os.Stat("image/" + src); err != nil {
					t.Fatalf("%s COPYs %s which is missing under image/", dockerfile, src)
				}
			}
		}
	}
}

// shellFuncBody returns the text of `name() { ... }` from a shell file, from
// the signature line through the first closing-brace-only line.
func shellFuncBody(t *testing.T, path, name string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(line, name+"() {") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("%s: function %s not found", path, name)
	}
	var b strings.Builder
	for i := start; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		b.WriteString(line)
		b.WriteByte('\n')
		if line == "}" && i > start {
			return b.String()
		}
	}
	t.Fatalf("%s: function %s is not closed", path, name)
	return ""
}

// remote_deploy.sh is uploaded standalone, so it inlines the context check
// from scripts/check_image_context.sh. The copies must stay identical.
func TestImageContextCheckMatchesDeployInlineCopy(t *testing.T) {
	deploy := shellFuncBody(t, "remote_deploy.sh", "image_context_missing")
	script := shellFuncBody(t, "scripts/check_image_context.sh", "image_context_missing")
	if deploy != script {
		t.Fatalf("image_context_missing differs between remote_deploy.sh and scripts/check_image_context.sh:\n--- deploy ---\n%s\n--- script ---\n%s", deploy, script)
	}
}

func TestCheckImageContextScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	out, err := exec.Command(sh, "scripts/check_image_context.sh", "image").CombinedOutput()
	if err != nil {
		t.Fatalf("script reported the repo image dir incomplete (exit %v): %s", err, out)
	}
	// A context staged the old way — file list without theme/ — must fail
	// naming the missing sources.
	dir := t.TempDir()
	for _, f := range []string{"Dockerfile", "Dockerfile.v2", "desktop_supervisor.py", "close_range_shim.c", "fcitx5-profile"} {
		data, err := os.ReadFile("image/" + f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	out, err = exec.Command(sh, "scripts/check_image_context.sh", dir).CombinedOutput()
	if err == nil {
		t.Fatalf("script accepted a context missing theme/: %s", out)
	}
	if !strings.Contains(string(out), "theme/wallpapers/") {
		t.Fatalf("missing output should name theme/ sources, got: %s", out)
	}
	// A directory with no Dockerfile at all must not silently pass.
	out, err = exec.Command(sh, "scripts/check_image_context.sh", t.TempDir()).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Dockerfile") {
		t.Fatalf("dockerfile-less dir should fail loudly, err=%v out=%s", err, out)
	}
}

func TestMissingNewImageLeavesTheOldDesktopRunning(t *testing.T) {
	f := &fakeDocker{t: t, inspect: "true|1g|" + readyMounts(t, "tenant", "alice") + "||maclaw-gui:1", stateLabel: "missing"}
	svc := &Service{AdvertiseHost: "docker.example", Run: func(ctx context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		if strings.HasPrefix(line, "image inspect") && strings.HasSuffix(line, " maclaw-gui:2") {
			f.commands = append(f.commands, line)
			return "", errString("Error: No such image")
		}
		if args[0] == "pull" {
			f.commands = append(f.commands, line)
			return "", errString("pull access denied")
		}
		return f.run(ctx, args...)
	}}
	if _, err := svc.Create(context.Background(), Spec{TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2", ShmSize: "1g"}); err == nil {
		t.Fatal("missing image was accepted")
	}
	for _, line := range f.commands {
		for _, bad := range []string{"stop ", "rm ", "commit ", "exec "} {
			if strings.HasPrefix(line, bad) {
				t.Fatalf("old desktop was touched before the new image existed: %s", line)
			}
		}
	}
}

func TestScreenshotOptionsReturnGeometryHeaders(t *testing.T) {
	want := testPNG(t)
	var script string
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		script = commandPayload(t, args).Script
		return "MACLAW_SHOT 1280 800 0 0 1280 800 1024 640 10 20\n" + base64.StdEncoding.EncodeToString(want), nil
	}}
	srv := httptest.NewServer(Handler(svc, "primary-token", "", nil, nil))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/desktops/screenshot?tenant_id=tenant&user_id=alice&max_width=1024&cursor=1", nil)
	req.Header.Set("Authorization", "Bearer primary-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, want) || !strings.Contains(script, `-resize "1024x>"`) {
		t.Fatalf("status=%d script=%s", resp.StatusCode, script)
	}
	if resp.Header.Get("X-Desktop-Screen-Size") != "1280x800" || resp.Header.Get("X-Desktop-Shot-Scale") != "0.800000" || resp.Header.Get("X-Desktop-Cursor") != "10,20" {
		t.Fatalf("headers=%v", resp.Header)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/desktops/screenshot", strings.NewReader(`{"tenant_id":"tenant","user_id":"alice","window":"NEON SERPENT"}`))
	req.Header.Set("Authorization", "Bearer primary-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(script, "windowactivate") || strings.Contains(script, `import -window "$wid"`) {
		t.Fatalf("window status=%d script=%s", resp.StatusCode, script)
	}
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/desktops/screenshot", strings.NewReader(`{"tenant_id":"tenant","user_id":"alice","format":"gif"}`))
	req.Header.Set("Authorization", "Bearer primary-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad format status=%d", resp.StatusCode)
	}
}

func TestCtlEndpointRunsSupervisorRequest(t *testing.T) {
	var got []string
	svc := &Service{Run: func(_ context.Context, args ...string) (string, error) {
		got = args
		return `{"ok":true,"text":"你好"}`, nil
	}}
	srv := httptest.NewServer(Handler(svc, "primary-token", "", nil, nil))
	defer srv.Close()
	post := func(body string) (*http.Response, string) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/desktops/ctl", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer primary-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(data)
	}
	resp, body := post(`{"tenant_id":"tenant","user_id":"alice","request":{"op":"clipboard_get"}}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "你好") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	ctl := commandPayload(t, got)
	decoded, decErr := base64.StdEncoding.DecodeString(ctl.Body)
	if decErr != nil || ctl.Op != "ctl" || ctl.Display != ":20" || !strings.Contains(string(decoded), `"op":"clipboard_get"`) {
		t.Fatalf("ctl=%+v body=%s err=%v", ctl, decoded, decErr)
	}
	if joined := strings.Join(got, " "); strings.Contains(joined, " DISPLAY=") || strings.Contains(joined, " sh ") {
		t.Fatalf("ctl still builds a host shell: %s", joined)
	}
	if resp, _ := post(`{"tenant_id":"tenant","user_id":"alice","request":{"op":"rm -rf"}}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown op status=%d", resp.StatusCode)
	}
	svc.Run = func(context.Context, ...string) (string, error) { return "", nil }
	if resp, _ := post(`{"tenant_id":"tenant","user_id":"alice","request":{"op":"windows"}}`); resp.StatusCode == http.StatusOK {
		t.Fatal("old supervisor answer was accepted")
	}
}
