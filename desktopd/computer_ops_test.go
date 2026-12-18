package desktopd

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// fakeComputer is a tiny docker for restart/reset: one container that can be
// running, stopped or removed, and a recorded call log.
type fakeComputer struct {
	mu      sync.Mutex
	exists  bool
	running bool
	busy    bool
	busyErr error
	calls   []string
	mounts  string
}

func newFakeComputer(t *testing.T) *fakeComputer {
	mounts, err := desktop.UserMounts("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for _, m := range mounts {
		parts = append(parts, m.Volume+"="+m.Target)
	}
	return &fakeComputer{exists: true, running: true, mounts: strings.Join(parts, " ")}
}

func (f *fakeComputer) run(_ context.Context, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	switch {
	case args[0] == "inspect":
		if !f.exists {
			return "", errors.New("Error: No such object")
		}
		r := "false"
		if f.running {
			r = "true"
		}
		return r + "|" + DefaultShmSize + "|" + f.mounts + "|" + DefaultImage + "|" + DefaultImage + "|", nil
	case strings.Contains(line, "bots-busy"):
		if f.busyErr != nil {
			return "", f.busyErr
		}
		if f.busy {
			return `{"busy":["k"]}`, nil
		}
		return `{"busy":[]}`, nil
	case args[0] == "stop":
		f.running = false
	case args[0] == "start":
		f.running = true
	case args[0] == "rm":
		f.exists, f.running = false, false
	case args[0] == "run" && args[1] == "--rm":
		// volume backup helper
	case args[0] == "run":
		f.exists, f.running = true, true
	case args[0] == "rmi":
		return "", errors.New("Error: No such image")
	}
	return "", nil
}

func (f *fakeComputer) has(prefix string) int {
	for i, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

func TestRestartFlushesStopsAndStartsKeepingTheContainer(t *testing.T) {
	f := newFakeComputer(t)
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	svc.noteComputerScreenRunning(Spec{TenantID: "tenant", UserID: "alice", BotID: "bot1"}, ":21", true)
	out, err := svc.Restart(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false)
	if err != nil {
		t.Fatal(err)
	}
	flush, stop, start := f.has("exec maclaw-desktop-"), f.has("stop "), f.has("start ")
	if out.Action != "restart" || flush < 0 || stop < flush || start < stop {
		t.Fatalf("out=%+v calls=%v", out, f.calls)
	}
	botKey, _ := desktop.BotKey("tenant", "alice", "bot1")
	ownerFlush := "exec maclaw-desktop-" + mustKey(t, "tenant", "alice") + " python3 /desktop_supervisor.py flush " + mustKey(t, "tenant", "alice")
	if bf, of := f.has("exec maclaw-desktop-"+mustKey(t, "tenant", "alice")+" python3 /desktop_supervisor.py flush "+botKey), f.has(ownerFlush); bf < 0 || of < bf || of > stop {
		t.Fatalf("bot screen then owner must be written back before stop: %v", f.calls)
	}
	if f.has("rm ") >= 0 || f.has("commit ") >= 0 || f.has("run ") >= 0 {
		t.Fatalf("restart must not recreate: %v", f.calls)
	}
	if f.has("exec maclaw-desktop-"+mustKey(t, "tenant", "alice")+" python3 /desktop_supervisor.py ensure") < 0 {
		t.Fatalf("supervisor not brought back: %v", f.calls)
	}
}

func TestRestartRefusesWhileBotsBusyUnlessForced(t *testing.T) {
	f := newFakeComputer(t)
	f.busy = true
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	if _, err := svc.Restart(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false); !errors.Is(err, ErrDesktopBusy) {
		t.Fatalf("err=%v", err)
	}
	if f.has("stop ") >= 0 {
		t.Fatal("busy restart stopped the container")
	}
	if _, err := svc.Restart(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, true); err != nil {
		t.Fatal(err)
	}
}

func TestRestartRefusesWhenBotBusyStateIsUnknown(t *testing.T) {
	f := newFakeComputer(t)
	f.busyErr = errors.New("docker exec timeout")
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	if _, err := svc.Restart(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false); !errors.Is(err, ErrDocker) {
		t.Fatalf("err=%v", err)
	}
	if f.has("stop ") >= 0 {
		t.Fatal("restart stopped the container with unknown bot state")
	}
	if _, err := svc.Restart(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, true); err != nil {
		t.Fatalf("explicit force did not override unknown state: %v", err)
	}
}

func TestRestartWithoutDesktopIsNotFound(t *testing.T) {
	f := newFakeComputer(t)
	f.exists, f.running = false, false
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	if _, err := svc.Restart(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false); !errors.Is(err, ErrNoDesktop) {
		t.Fatalf("err=%v", err)
	}
}

func TestResetBacksUpLayerDropsStateAndRecreatesWithVolumes(t *testing.T) {
	f := newFakeComputer(t)
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	out, err := svc.Reset(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false)
	if err != nil {
		t.Fatal(err)
	}
	state, _ := desktop.StateImage("tenant", "alice")
	prev := strings.TrimSuffix(state, ":state") + ":prev"
	flush, stop, commit, rm, rmi, run := f.has("exec maclaw-desktop-"), f.has("stop "), f.has("commit "), f.has("rm -f"), f.has("rmi "+state), f.has("run -d")
	if out.Backup != prev || !(flush < stop && stop < commit && commit < rm && rm < rmi && rmi < run) || flush < 0 {
		t.Fatalf("out=%+v calls=%v", out, f.calls)
	}
	if !strings.HasSuffix(f.calls[commit], prev) {
		t.Fatalf("commit=%s", f.calls[commit])
	}
	runLine := f.calls[run]
	for _, v := range strings.Fields(f.mounts) {
		vol := strings.SplitN(v, "=", 2)
		if !strings.Contains(runLine, "--volume "+vol[0]+":"+vol[1]) {
			t.Fatalf("volume %s missing from %s", v, runLine)
		}
	}
	mounts, _ := desktop.UserMounts("tenant", "alice")
	for _, m := range mounts {
		backup := m.Volume + ResetBackupSuffix
		copyAt, removeAt := f.has("run --rm --network none --entrypoint sh --volume "+m.Volume+":/from:ro --volume "+backup+":/to"), f.has("volume rm "+m.Volume)
		if m.Target == "/opt" || m.Target == "/usr/local" {
			if f.has("volume create "+backup) < 0 || copyAt < rm || removeAt < copyAt || removeAt > run {
				t.Fatalf("%s not backed up then removed before run: %v", m.Volume, f.calls)
			}
		} else if copyAt >= 0 || removeAt >= 0 {
			t.Fatalf("%s (%s) must be kept: %v", m.Volume, m.Target, f.calls)
		}
	}
	if !strings.Contains(runLine, " "+DefaultImage+" ") {
		t.Fatalf("reset did not run the clean image: %s", runLine)
	}
	assertSoftwareResetKeepsPackageMounts(t, f)
}

func TestSoftwareResetIsTheDefaultAndKeepsPackageMounts(t *testing.T) {
	f := newFakeComputer(t)
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	out, err := svc.ResetMode(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false, "  software  ")
	if err != nil || out.Action != "reset" || out.Backup == "" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	assertResetVolumes(t, f, ResetSoftware)
}

// removedTargets maps every mount target whose volume was removed to whether
// its "-prev" backup copy ran first.
func removedTargets(t *testing.T, f *fakeComputer) map[string]bool {
	t.Helper()
	mounts, err := desktop.UserMounts("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, m := range mounts {
		copyAt := f.has("run --rm --network none --entrypoint sh --volume " + m.Volume + ":/from:ro --volume " + m.Volume + ResetBackupSuffix + ":/to")
		removeAt := f.has("volume rm " + m.Volume)
		// "volume rm -f <backup>" is the stale backup clean-up, not a removal.
		if removeAt >= 0 {
			out[m.Target] = copyAt >= 0 && copyAt < removeAt
		} else if copyAt >= 0 {
			t.Fatalf("%s copied but not removed: %v", m.Volume, f.calls)
		}
	}
	return out
}

func assertResetVolumes(t *testing.T, f *fakeComputer, mode string) {
	t.Helper()
	want := map[string]bool{"/opt": true, "/usr/local": true}
	if mode == ResetSystem || mode == ResetFactory {
		for _, target := range []string{"/usr", "/etc", "/var/lib/dpkg", "/var/lib/apt"} {
			want[target] = true
		}
	}
	if mode == ResetFactory {
		want["/desktops"], want["/home/desktop"] = true, true
	}
	got := removedTargets(t, f)
	if len(got) != len(want) {
		t.Fatalf("%s reset removed %v, want %v", mode, got, want)
	}
	for target := range want {
		if !got[target] {
			t.Fatalf("%s reset: %s not backed up then removed: %v", mode, target, f.calls)
		}
	}
	run := f.has("run -d")
	for _, m := range mustUserMounts(t) {
		if rm := f.has("volume rm " + m.Volume); rm > run {
			t.Fatalf("%s removed after the new container started", m.Volume)
		}
	}
}

func mustUserMounts(t *testing.T) []desktop.Mount {
	t.Helper()
	mounts, err := desktop.UserMounts("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	return mounts
}

func TestSystemResetRestoresPackageMountsAndKeepsLoginsAndHome(t *testing.T) {
	f := newFakeComputer(t)
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	out, err := svc.ResetMode(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false, ResetSystem)
	if err != nil || out.Action != "reset" || out.Backup == "" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	assertResetVolumes(t, f, ResetSystem)
	if f.has("rm -f maclaw-work") < 0 && f.has("rm -f "+workspaceName("tenant", "alice")) < 0 {
		t.Fatalf("workspace container was not removed before its volumes: %v", f.calls)
	}
}

func TestFactoryResetRemovesLoginsHomeAndNeverMountsOldOnesBack(t *testing.T) {
	f := newFakeComputer(t)
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	out, err := svc.ResetMode(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false, ResetFactory)
	if err != nil || out.Action != "reset" || out.Backup == "" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	assertResetVolumes(t, f, ResetFactory)
	run := f.has("run -d")
	if run < 0 {
		t.Fatalf("no new container: %v", f.calls)
	}
	for _, call := range f.calls {
		if strings.Contains(call, "run -d") && strings.Contains(call, ResetBackupSuffix+":") {
			t.Fatalf("a -prev backup was mounted into the new container: %s", call)
		}
		if strings.Contains(call, "maclaw-migrate-") {
			t.Fatalf("factory reset copied old files back into volumes: %s", call)
		}
	}
}

func TestFactoryResetDoesNotMigrateLiveFilesIntoRemovedVolumes(t *testing.T) {
	f := newFakeComputer(t)
	f.mounts = "" // legacy container with no private volumes mounted
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	if _, err := svc.ResetMode(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false, ResetFactory); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.calls {
		if strings.Contains(call, "maclaw-migrate-") {
			t.Fatalf("factory reset migrated live files: %s", call)
		}
	}
}

func TestResetModeRejectsUnknownKind(t *testing.T) {
	f := newFakeComputer(t)
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	for _, kind := range []string{"hard", "SYSTEM", "all"} {
		if _, err := svc.ResetMode(context.Background(), Spec{TenantID: "tenant", UserID: "alice"}, false, kind); !errors.Is(err, ErrInvalid) {
			t.Fatalf("kind %q err=%v", kind, err)
		}
	}
	if f.has("stop ") >= 0 || f.has("rm ") >= 0 {
		t.Fatalf("an invalid kind touched the container: %v", f.calls)
	}
}

func assertSoftwareResetKeepsPackageMounts(t *testing.T, f *fakeComputer) {
	t.Helper()
	pkgs, err := desktop.PackageMounts("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range pkgs {
		for _, call := range f.calls {
			// Recreate may ensure the package volume still exists. That is
			// not a reset: no backup copy and no removal.
			if strings.HasPrefix(call, "volume rm") && strings.Contains(call, m.Volume) || strings.Contains(call, "--volume "+m.Volume+":/from") || strings.Contains(call, "--volume "+m.Volume+ResetBackupSuffix) {
				t.Fatalf("software reset must not back up or remove package volume %s (%s): %s", m.Volume, m.Target, call)
			}
		}
	}
	priv, err := desktop.PrivateMounts("tenant", "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range priv {
		backedUp := false
		for _, call := range f.calls {
			if strings.Contains(call, "volume rm "+m.Volume) || strings.Contains(call, "--volume "+m.Volume+":/from") {
				backedUp = true
			}
		}
		want := m.Target == "/opt" || m.Target == "/usr/local"
		if backedUp != want {
			t.Fatalf("volume %s target %s backedUp=%v want %v", m.Volume, m.Target, backedUp, want)
		}
	}
}

func TestComputerEndpointsAuthAndStatus(t *testing.T) {
	f := newFakeComputer(t)
	f.busy = true
	svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
	h := Handler(svc, "secret", t.TempDir(), nil, nil)
	do := func(path, token, body string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := do("/v1/desktops/restart", "", `{"tenant_id":"tenant","user_id":"alice"}`); c != http.StatusUnauthorized {
		t.Fatalf("no token: %d", c)
	}
	if c := do("/v1/desktops/restart", "secret", `{"tenant_id":"tenant","user_id":"alice"}`); c != http.StatusConflict {
		t.Fatalf("busy: %d", c)
	}
	if c := do("/v1/desktops/reset", "secret", `{"tenant_id":"tenant","user_id":"alice","force":true}`); c != http.StatusOK {
		t.Fatalf("reset: %d", c)
	}
}

func TestResetEndpointKind(t *testing.T) {
	post := func(f *fakeComputer, body string) int {
		svc := &Service{Run: f.run, ComputerDir: t.TempDir()}
		req := httptest.NewRequest(http.MethodPost, "/v1/desktops/reset", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer secret")
		rec := httptest.NewRecorder()
		Handler(svc, "secret", t.TempDir(), nil, nil).ServeHTTP(rec, req)
		return rec.Code
	}
	f := newFakeComputer(t)
	if c := post(f, `{"tenant_id":"tenant","user_id":"alice","kind":"nope"}`); c != http.StatusBadRequest {
		t.Fatalf("invalid kind: %d", c)
	}
	if f.has("stop ") >= 0 || f.has("rm ") >= 0 {
		t.Fatalf("invalid kind touched the container: %v", f.calls)
	}
	for kind, want := range map[string]string{"": ResetSoftware, "software": ResetSoftware, "system": ResetSystem, "factory": ResetFactory} {
		f := newFakeComputer(t)
		if c := post(f, `{"tenant_id":"tenant","user_id":"alice","force":true,"kind":"`+kind+`"}`); c != http.StatusOK {
			t.Fatalf("kind %q: %d", kind, c)
		}
		assertResetVolumes(t, f, want)
	}
}
