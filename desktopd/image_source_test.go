package desktopd

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

const testSource = "ghcr.io/rapidai/maclaw-gui:2"

// pullDocker fakes the docker commands an image source pull runs.
type pullDocker struct {
	mu        sync.Mutex
	commands  []string
	local     map[string]bool // local image names that exist
	ids       map[string]string
	live      map[string]bool // image ids that still exist on the daemon
	noShell   map[string]bool // image ids whose /bin/sh is missing (contract cannot run)
	buildErr  error
	pullErr   error
	contract  error
	pullGate  chan struct{} // when set, pull blocks until it is closed
	onPull    func()        // runs after a successful pull
	pullCount int
}

func newPullDocker(local ...string) *pullDocker {
	f := &pullDocker{local: map[string]bool{}, live: map[string]bool{}}
	for _, image := range local {
		f.local[image] = true
	}
	return f
}

func (f *pullDocker) run(ctx context.Context, args ...string) (string, error) {
	line := strings.Join(args, " ")
	f.mu.Lock()
	f.commands = append(f.commands, line)
	f.mu.Unlock()
	switch {
	case strings.HasPrefix(line, "image inspect --format {{.Id}} "):
		image := args[len(args)-1]
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.local[image] {
			id := f.ids[image]
			if id == "" {
				id = "sha256:" + strings.Repeat("a", 12)
			}
			f.live[id] = true
			return id, nil
		}
		return "", errString("Error: No such image: " + image)
	case args[0] == "pull":
		f.mu.Lock()
		f.pullCount++
		gate := f.pullGate
		f.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		if f.pullErr != nil {
			return "", f.pullErr
		}
		f.mu.Lock()
		f.local[args[1]] = true
		f.mu.Unlock()
		if f.onPull != nil {
			f.onPull()
		}
		return "", nil
	case args[0] == "run":
		// run --rm --entrypoint sh <id> -c <script>: a shell-less image id
		// cannot even start the entrypoint, like the official redroid image.
		f.mu.Lock()
		shellLess := len(args) > 4 && f.noShell[args[4]]
		// An image whose last tag was removed is gone for real.
		gone := len(args) > 4 && args[4] != "" && !f.live[args[4]]
		f.mu.Unlock()
		if shellLess {
			return "", errString(`docker: Error response from daemon: failed to create task: exec: "sh": executable file not found in $PATH`)
		}
		if gone {
			return "", errString("docker: Error response from daemon: No such image: " + args[4])
		}
		return "missing startxfce4", f.contract
	case args[0] == "build":
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.buildErr != nil {
			return "build output", f.buildErr
		}
		tag := args[len(args)-2]
		for i, a := range args {
			if a == "-t" && i+1 < len(args) {
				tag = args[i+1]
			}
		}
		f.local[tag] = true
		if f.ids == nil {
			f.ids = map[string]string{}
		}
		f.ids[tag] = "sha256:" + strings.Repeat("b", 12)
		f.live[f.ids[tag]] = true
		return "", nil
	case args[0] == "tag":
		f.mu.Lock()
		f.local[args[2]] = true
		if f.ids == nil {
			f.ids = map[string]string{}
		}
		// The source of a tag is a name or a raw image id.
		id := f.ids[args[1]]
		if id == "" && strings.HasPrefix(args[1], "sha256:") {
			id = args[1]
		}
		if id != "" {
			f.ids[args[2]] = id
			f.live[id] = true
		}
		f.mu.Unlock()
		return "", nil
	case args[0] == "rmi":
		f.mu.Lock()
		name := args[len(args)-1]
		id := f.ids[name]
		delete(f.local, name)
		delete(f.ids, name)
		// Docker deletes an image whose last tag is removed.
		if id != "" {
			stillTagged := false
			for _, other := range f.ids {
				if other == id {
					stillTagged = true
					break
				}
			}
			if !stillTagged {
				delete(f.live, id)
			}
		}
		f.mu.Unlock()
		return "", nil
	}
	return "", nil
}

func (f *pullDocker) has(prefix string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, line := range f.commands {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func (f *pullDocker) pulls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pullCount
}

func sourceService(f *pullDocker) *Service {
	return &Service{Run: f.run, ImageSources: map[string]string{DefaultImage: testSource}, ImagePullTimeout: time.Minute}
}

func TestParseImageSources(t *testing.T) {
	cases := []struct {
		raw  string
		want map[string]string
		bad  bool
	}{
		{"", map[string]string{"maclaw-gui:2": DefaultImageSource, "maclaw-redroid:12": DefaultRedroidImageSource, "maclaw-win:1": DefaultWindowsImageSource, "maclaw-macos:1": DefaultMacOSImageSource}, false},
		{"off", nil, false},
		{"OFF", nil, false},
		{"none", nil, false},
		{"registry.example.com/maclaw-gui:2", map[string]string{"maclaw-gui:2": "registry.example.com/maclaw-gui:2", "maclaw-redroid:12": DefaultRedroidImageSource, "maclaw-win:1": DefaultWindowsImageSource, "maclaw-macos:1": DefaultMacOSImageSource}, false},
		{"ghcr.io/rapidai/maclaw-gui@sha256:4078a47c", map[string]string{"maclaw-gui:2": "ghcr.io/rapidai/maclaw-gui@sha256:4078a47c", "maclaw-redroid:12": DefaultRedroidImageSource, "maclaw-win:1": DefaultWindowsImageSource, "maclaw-macos:1": DefaultMacOSImageSource}, false},
		{"maclaw-gui:2=ghcr.io/rapidai/maclaw-gui:2-cc24156, maclaw-gui:3=ghcr.io/rapidai/maclaw-gui:3",
			map[string]string{"maclaw-gui:2": "ghcr.io/rapidai/maclaw-gui:2-cc24156", "maclaw-gui:3": "ghcr.io/rapidai/maclaw-gui:3", "maclaw-redroid:12": DefaultRedroidImageSource, "maclaw-win:1": DefaultWindowsImageSource, "maclaw-macos:1": DefaultMacOSImageSource}, false},
		{"--all-tags", nil, true},
		{"maclaw-gui:2=-x", nil, true},
		{"maclaw-gui:2=a b", nil, true},
		{"x@sha256:1=ghcr.io/a:1", nil, true},
		{"maclaw-gui:2=", nil, true},
	}
	for _, tc := range cases {
		got, err := ParseImageSources(tc.raw)
		if (err != nil) != tc.bad {
			t.Errorf("%q: err=%v want bad=%v", tc.raw, err, tc.bad)
			continue
		}
		if tc.bad {
			continue
		}
		if len(got) != len(tc.want) {
			t.Errorf("%q: got %v want %v", tc.raw, got, tc.want)
			continue
		}
		for k, v := range tc.want {
			if got[k] != v {
				t.Errorf("%q: got %v want %v", tc.raw, got, tc.want)
			}
		}
	}
}

func TestPresentImageIsNeverPulledOrReplaced(t *testing.T) {
	f := newPullDocker(DefaultImage)
	if err := sourceService(f).installImage(context.Background(), DefaultImage); err != nil {
		t.Fatal(err)
	}
	if f.has("pull") || f.has("tag") || f.has("run") {
		t.Fatalf("present image was touched: %v", f.commands)
	}
}

func TestMissingImageIsPulledCheckedAndTagged(t *testing.T) {
	f := newPullDocker()
	if err := sourceService(f).installImage(context.Background(), DefaultImage); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"image inspect --format {{.Id}} maclaw-gui:2",
		"pull " + testSource,
		"image inspect --format {{.Id}} " + testSource,
		"run --rm --entrypoint sh sha256:aaaaaaaaaaaa -c ",
		"image inspect --format {{.Id}} maclaw-gui:2",
		"tag sha256:aaaaaaaaaaaa maclaw-gui:2",
	}
	if len(f.commands) != len(want) {
		t.Fatalf("commands = %q", f.commands)
	}
	for i, prefix := range want {
		if !strings.HasPrefix(f.commands[i], prefix) {
			t.Fatalf("command %d = %q, want prefix %q", i, f.commands[i], prefix)
		}
	}
	if !strings.Contains(f.commands[3], "startxfce4") || !strings.Contains(f.commands[3], "/desktop_supervisor.py") {
		t.Fatalf("contract check is incomplete: %q", f.commands[3])
	}
}

func TestFailedSourcePullFailsWithoutTaggingOrDockerHub(t *testing.T) {
	f := newPullDocker()
	f.pullErr = errString("dial tcp: i/o timeout")
	err := sourceService(f).installImage(context.Background(), DefaultImage)
	if err == nil || !strings.Contains(err.Error(), testSource) {
		t.Fatalf("err = %v", err)
	}
	if f.has("tag") || f.has("pull maclaw-gui:2") {
		t.Fatalf("failed pull still tagged or fell back to docker.io: %v", f.commands)
	}
}

func TestImageFailingTheContractIsNotTagged(t *testing.T) {
	f := newPullDocker()
	f.contract = errString("exit status 1")
	err := sourceService(f).installImage(context.Background(), DefaultImage)
	if err == nil || !strings.Contains(err.Error(), "contract") {
		t.Fatalf("err = %v", err)
	}
	if f.has("tag") {
		t.Fatalf("image failing the contract was tagged: %v", f.commands)
	}
}

func TestLocalImageBuiltDuringThePullWins(t *testing.T) {
	f := newPullDocker()
	f.onPull = func() {
		f.mu.Lock()
		f.local[DefaultImage] = true // built on the host meanwhile
		f.mu.Unlock()
	}
	if err := sourceService(f).installImage(context.Background(), DefaultImage); err != nil {
		t.Fatal(err)
	}
	if f.has("tag") {
		t.Fatalf("local image was replaced: %v", f.commands)
	}
}

func TestConcurrentRequestsShareOnePull(t *testing.T) {
	f := newPullDocker()
	f.pullGate = make(chan struct{})
	svc := sourceService(f)
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- svc.installImage(context.Background(), DefaultImage)
		}()
	}
	deadline := time.Now().Add(2 * time.Second)
	for f.pulls() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(f.pullGate)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := f.pulls(); n != 1 {
		t.Fatalf("pulls = %d, want 1", n)
	}
}

func TestFailedPullIsNotRetriedOnEveryRequest(t *testing.T) {
	f := newPullDocker()
	f.pullErr = errString("connection refused")
	svc := sourceService(f)
	for i := 0; i < 3; i++ {
		if err := svc.installImage(context.Background(), DefaultImage); err == nil {
			t.Fatal("missing image was accepted")
		}
	}
	if n := f.pulls(); n != 1 {
		t.Fatalf("pulls = %d, want 1 within the retry window", n)
	}
	statuses := svc.ImagePullStatuses()
	if len(statuses) != 1 || statuses[0].State != "failed" || statuses[0].Source != testSource {
		t.Fatalf("statuses = %+v", statuses)
	}
}

func TestCallerTimeoutLeavesThePullRunning(t *testing.T) {
	f := newPullDocker()
	f.pullGate = make(chan struct{})
	svc := sourceService(f)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := svc.installImage(ctx, DefaultImage)
	if err == nil || !strings.Contains(err.Error(), "still being pulled") {
		t.Fatalf("err = %v", err)
	}
	if s := svc.ImagePullStatuses(); s[0].State != "pulling" {
		t.Fatalf("status = %+v", s)
	}
	close(f.pullGate)
	if err := svc.installImage(context.Background(), DefaultImage); err != nil {
		t.Fatal(err)
	}
	if n := f.pulls(); n != 1 {
		t.Fatalf("pulls = %d, want the background pull to be reused", n)
	}
	if !f.has("tag sha256:aaaaaaaaaaaa maclaw-gui:2") {
		t.Fatalf("background pull did not tag: %v", f.commands)
	}
}

func TestImageWithoutSourceKeepsThePlainPull(t *testing.T) {
	f := newPullDocker()
	svc := &Service{Run: f.run} // DESKTOPD_IMAGE_SOURCE=off
	if err := svc.installImage(context.Background(), "registry.example.com/custom:1"); err != nil {
		t.Fatal(err)
	}
	if !f.has("pull registry.example.com/custom:1") || f.has("tag") || f.has("run") {
		t.Fatalf("commands = %v", f.commands)
	}
}

func TestPrefetchPullsOnlyMissingImages(t *testing.T) {
	f := newPullDocker("maclaw-gui:3")
	svc := &Service{Run: f.run, ImageSources: map[string]string{
		"maclaw-gui:2": testSource,
		"maclaw-gui:3": "ghcr.io/rapidai/maclaw-gui:3",
	}}
	svc.PrefetchImages(context.Background())
	if !f.has("pull "+testSource) || f.has("pull ghcr.io/rapidai/maclaw-gui:3") {
		t.Fatalf("commands = %v", f.commands)
	}
}

func TestSourcePullFailureLeavesTheOldDesktopRunning(t *testing.T) {
	f := &fakeDocker{t: t, inspect: "true|1g|" + readyMounts(t, "tenant", "alice") + "||maclaw-gui:1", stateLabel: "missing"}
	var commands []string
	var mu sync.Mutex
	svc := &Service{AdvertiseHost: "docker.example", ImageSources: map[string]string{DefaultImage: testSource},
		Run: func(ctx context.Context, args ...string) (string, error) {
			line := strings.Join(args, " ")
			mu.Lock()
			commands = append(commands, line)
			mu.Unlock()
			if strings.HasPrefix(line, "image inspect") && strings.HasSuffix(line, " maclaw-gui:2") {
				return "", errString("Error: No such image")
			}
			if args[0] == "pull" {
				return "", errString("net/http: TLS handshake timeout")
			}
			return f.run(ctx, args...)
		}}
	if _, err := svc.Create(context.Background(), Spec{TenantID: "tenant", UserID: "alice", Image: "maclaw-gui:2", ShmSize: "1g"}); err == nil {
		t.Fatal("missing image was accepted")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, line := range commands {
		for _, bad := range []string{"stop ", "rm ", "commit ", "exec ", "tag "} {
			if strings.HasPrefix(line, bad) {
				t.Fatalf("old desktop was touched after a failed source pull: %s", line)
			}
		}
	}
}

func TestRedroidImageIsInventoriedPulledAndPreviousKept(t *testing.T) {
	f := newPullDocker(desktop.RedroidImage)
	svc := &Service{Run: f.run, ImageSources: map[string]string{
		desktop.RedroidImage: DefaultRedroidImageSource,
	}, ImagePullTimeout: time.Minute}
	// A present local image is inventoried and never replaced.
	if err := svc.installImage(context.Background(), desktop.RedroidImage); err != nil {
		t.Fatal(err)
	}
	if f.has("pull") || f.has("tag") {
		t.Fatalf("present redroid image was replaced: %v", f.commands)
	}

	f = newPullDocker()
	svc.Run = f.run
	if err := svc.installImage(context.Background(), desktop.RedroidImage); err != nil {
		t.Fatal(err)
	}
	if !f.has("pull "+DefaultRedroidImageSource) || !f.has("tag sha256:aaaaaaaaaaaa "+desktop.RedroidImage) {
		t.Fatalf("commands = %v", f.commands)
	}
	joined := strings.Join(f.commands, "\n")
	if strings.Contains(joined, "startxfce4") || strings.Contains(joined, "/desktop_supervisor.py") {
		t.Fatalf("redroid pull used the Linux desktop contract: %s", joined)
	}
	if !strings.Contains(joined, "test -x /init") {
		t.Fatalf("redroid contract missing: %s", joined)
	}
	if !f.has("tag sha256:aaaaaaaaaaaa maclaw-redroid:12-aaaaaaaaaaaa") {
		t.Fatalf("pulled generation was not retained: %v", f.commands)
	}
	if f.has("rmi") || f.has("tag "+desktop.RedroidImage+" ") {
		t.Fatalf("a first inventory must not retire a previous name: %v", f.commands)
	}
	// The digest pin is tagged before the local name, so a failed local tag
	// still leaves the pulled generation inventoried.
	pinAt, localAt := -1, -1
	for i, line := range f.commands {
		if strings.HasPrefix(line, "tag sha256:aaaaaaaaaaaa maclaw-redroid:12-aaaaaaaaaaaa") {
			pinAt = i
		}
		if strings.HasPrefix(line, "tag sha256:aaaaaaaaaaaa "+desktop.RedroidImage) && !strings.Contains(line, desktop.RedroidImage+"-") {
			localAt = i
		}
	}
	if pinAt < 0 || localAt < 0 || pinAt > localAt {
		t.Fatalf("generation pin must precede the local name: %v", f.commands)
	}
}

func TestPresentRedroidImageIsNotReplaced(t *testing.T) {
	f := newPullDocker(desktop.RedroidImage)
	svc := &Service{Run: f.run, ImageSources: map[string]string{
		desktop.RedroidImage: DefaultRedroidImageSource,
	}, ImagePullTimeout: time.Minute}
	if err := svc.installImage(context.Background(), desktop.RedroidImage); err != nil {
		t.Fatal(err)
	}
	if f.has("pull") || f.has("tag") || f.has("rmi") {
		t.Fatalf("present redroid image was replaced: %v", f.commands)
	}
}

func redroidService(f *pullDocker) *Service {
	return &Service{Run: f.run, ImageSources: map[string]string{
		desktop.RedroidImage: DefaultRedroidImageSource,
	}, ImagePullTimeout: time.Minute}
}

func TestShellLessUpstreamIsNeverTaggedAsRedroid(t *testing.T) {
	f := newPullDocker()
	// The official redroid image has no /bin/sh at all: the contract check
	// cannot even start on the pulled upstream id.
	f.noShell = map[string]bool{"sha256:" + strings.Repeat("a", 12): true}
	f.buildErr = errString("build failed")
	err := redroidService(f).installImage(context.Background(), desktop.RedroidImage)
	if err == nil {
		t.Fatal("a shell-less upstream whose layer build fails was accepted")
	}
	for _, line := range f.commands {
		if strings.HasPrefix(line, "tag ") && strings.Contains(line, desktop.RedroidImage) {
			t.Fatalf("shell-less upstream was tagged as %s: %v", desktop.RedroidImage, f.commands)
		}
	}
	if !f.has("build") {
		t.Fatalf("the shell thin layer was never built: %v", f.commands)
	}
}

func TestShellLayerBuildPassesContractAndIsTagged(t *testing.T) {
	f := newPullDocker()
	f.noShell = map[string]bool{"sha256:" + strings.Repeat("a", 12): true}
	if err := redroidService(f).installImage(context.Background(), desktop.RedroidImage); err != nil {
		t.Fatal(err)
	}
	layer := "sha256:" + strings.Repeat("b", 12)
	// The thin-layer build must use the pulled source as its base and the
	// new id must pass the redroid contract before any tag.
	if !f.has("build -f ") {
		t.Fatalf("shell thin layer was not built: %v", f.commands)
	}
	joined := strings.Join(f.commands, "\n")
	if !strings.Contains(joined, "REDROID_SOURCE="+DefaultRedroidImageSource) {
		t.Fatalf("thin layer was not based on the pulled source: %s", joined)
	}
	if !f.has("run --rm --entrypoint sh " + layer) {
		t.Fatalf("thin-layer id was never contract-checked: %v", f.commands)
	}
	// Only the thin-layer id may be tagged, never the shell-less upstream.
	if f.has("tag sha256:" + strings.Repeat("a", 12)) {
		t.Fatalf("the bare shell-less upstream id was tagged: %v", f.commands)
	}
	if !f.has("tag " + layer + " maclaw-redroid:12-" + strings.Repeat("b", 12)) {
		t.Fatalf("thin-layer generation was not pinned: %v", f.commands)
	}
	if !f.has("tag " + layer + " " + desktop.RedroidImage) {
		t.Fatalf("thin-layer id was not tagged as the local name: %v", f.commands)
	}
	// Pin before the local name, same order as the direct pull path.
	pinAt, localAt := -1, -1
	for i, line := range f.commands {
		if strings.HasPrefix(line, "tag "+layer+" maclaw-redroid:12-") {
			pinAt = i
		}
		if line == "tag "+layer+" "+desktop.RedroidImage {
			localAt = i
		}
	}
	if pinAt < 0 || localAt < 0 || pinAt > localAt {
		t.Fatalf("generation pin must precede the local name: %v", f.commands)
	}
	// The temporary build tag is dropped afterwards.
	if !f.has("rmi maclaw-redroid-build:") {
		t.Fatalf("temporary build tag was not removed: %v", f.commands)
	}
}

// The thin layer must survive the removal of its scratch build tag. Docker
// deletes an image whose last tag is removed, and the scratch tag is the only
// name the freshly built layer has until the durable names are applied.
// Dropping it too early loses the layer, the contract check then runs against
// an id that no longer exists, and the Android image is never inventoried:
// that is what kept a phone-type desktop from coming up on a host without a
// local maclaw-redroid:12.
func TestShellLayerSurvivesTheScratchTagRemoval(t *testing.T) {
	f := newPullDocker()
	f.noShell = map[string]bool{"sha256:" + strings.Repeat("a", 12): true}
	if err := redroidService(f).installImage(context.Background(), desktop.RedroidImage); err != nil {
		t.Fatalf("install = %v, commands = %v", err, f.commands)
	}
	layer := "sha256:" + strings.Repeat("b", 12)
	rmiAt, localAt, pinAt := -1, -1, -1
	for i, line := range f.commands {
		if strings.HasPrefix(line, "rmi maclaw-redroid-build:") {
			rmiAt = i
		}
		if line == "tag "+layer+" "+desktop.RedroidImage {
			localAt = i
		}
		if strings.HasPrefix(line, "tag "+layer+" maclaw-redroid:12-") {
			pinAt = i
		}
	}
	if rmiAt < 0 || localAt < 0 || pinAt < 0 {
		t.Fatalf("commands = %v", f.commands)
	}
	if rmiAt < localAt || rmiAt < pinAt {
		t.Fatalf("the scratch tag was removed before the durable names existed: %v", f.commands)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.local[desktop.RedroidImage] {
		t.Fatalf("%s was not inventoried: %v", desktop.RedroidImage, f.commands)
	}
	if !f.live[layer] {
		t.Fatalf("the thin layer was deleted together with its scratch tag: %v", f.commands)
	}
}

func TestShellLayerFailingTheContractIsNotTagged(t *testing.T) {
	f := newPullDocker()
	f.noShell = map[string]bool{"sha256:" + strings.Repeat("a", 12): true}
	// The thin layer builds, but its own contract check fails: not a redroid
	// base at all. Nothing may be tagged.
	f.contract = errString("exit status 1")
	err := redroidService(f).installImage(context.Background(), desktop.RedroidImage)
	if err == nil || !strings.Contains(err.Error(), "contract") {
		t.Fatalf("err = %v", err)
	}
	if f.has("tag") {
		t.Fatalf("a thin layer failing the contract was tagged: %v", f.commands)
	}
}
