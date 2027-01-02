package desktopd

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestMacOSImageContractKeepsInheritedPortsAndOwnEntry(t *testing.T) {
	workflow, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "macos-image.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(workflow)
	for _, want := range []string{
		"printf '%s' \"$ports\" | grep -q '6080/tcp'",
		`[/usr/bin/tini -- /usr/local/bin/maclaw-macos-entry]`,
		"test -x /usr/local/bin/maclaw-macos-entry",
		"test -x /usr/bin/websockify",
		"command -v python3 >/dev/null",
		"command -v ss >/dev/null",
		"test -f /usr/share/novnc/vnc.html",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("macos-image.yml missing %q", want)
		}
	}
	if strings.Contains(text, "unauthenticated ports must stay unpublished") {
		t.Fatal("contract still rejects ports inherited from the base image")
	}
	docker, err := os.ReadFile("image/Dockerfile.macos")
	if err != nil {
		t.Fatal(err)
	}
	image := string(docker)
	for _, want := range []string{
		"apt-get install -y --no-install-recommends tini ca-certificates iproute2 novnc websockify",
		"COPY maclaw-macos-entry /usr/local/bin/maclaw-macos-entry",
		"chmod 0755 /usr/local/bin/macos_supervisor.py /usr/local/bin/maclaw-macos-entry",
		"test -x /usr/local/bin/maclaw-macos-entry",
		"test -x /usr/bin/websockify",
		"test -f /usr/share/novnc/vnc.html",
		`ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/maclaw-macos-entry"]`,
		"CMD []",
	} {
		if !strings.Contains(image, want) {
			t.Fatalf("Dockerfile.macos missing %q", want)
		}
	}
	if strings.Contains(image, `ENTRYPOINT ["/opt/idroid/docker/entrypoint.sh"]`) {
		t.Fatal("Dockerfile still uses the upstream script as PID 1")
	}
	entry, err := os.ReadFile("image/maclaw-macos-entry")
	if err != nil {
		t.Fatal(err)
	}
	script := string(entry)
	for _, want := range []string{
		"set -eu",
		`case "$key" in`,
		`*"/"*|*".."*`,
		"MACLAW_MACOS_KEY is too long",
		"macos_supervisor.py prepare",
		"setsid -f websockify --web=/usr/share/novnc 0.0.0.0:6080 127.0.0.1:5900",
		"exec /opt/idroid/docker/entrypoint.sh\n",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("maclaw-macos-entry missing %q", want)
		}
	}
	contract := imageContractScript(desktop.MacOSImage)
	for _, want := range []string{
		"/usr/local/bin/maclaw-macos-entry",
		"/usr/bin/websockify",
		"/usr/share/novnc/vnc.html",
		"command -v python3",
		"command -v ss",
		"/opt/idroid/docker/entrypoint.sh",
	} {
		if !strings.Contains(contract, want) {
			t.Fatalf("macos pull contract missing %q: %s", want, contract)
		}
	}
}

func TestMacOSSupervisorPreparesWritableOverlayAndBridge(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	script := filepath.Join("image", "macos_supervisor.py")
	probe := exec.Command(python, "-c", `
import importlib.util, os, sys
spec = importlib.util.spec_from_file_location("macos_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

calls = []
def fake_run(argv, check=True):
    calls.append(list(argv))
    text = ""
    if argv[:2] == ["ss", "-ltn"]:
        text = "LISTEN 0 0 0.0.0.0:22 0.0.0.0:*\n"
    if argv[:3] == ["findmnt", "-n", "-o"]:
        text = "overlay overlay lowerdir=/opt/idroid-shared/rootfs-base/root,upperdir=/upper,workdir=/work\n"
    return type("R", (), {"returncode": 0, "stdout": text.encode(), "stderr": b""})()

mod.run = fake_run
mod.mounted = lambda path: False
mod.os.makedirs = lambda *args, **kwargs: None
mod.os.path.isdir = lambda path: True
def readonly_open(*args, **kwargs):
    raise OSError(30, "Read-only file system")
mod.os.open = readonly_open
copied = []
mod.copy_devicetree = lambda key, guest: copied.append((key, guest))
mod.ensure_marker = lambda guest, lower: None
mod.mount_matches = lambda *args: True
mod.start_websockify = lambda: calls.append(["websockify", "--web", "/usr/share/novnc", "6080", "127.0.0.1:5900"]) or None
os.environ["MACLAW_MACOS_KEY"] = "alice"
if mod.prepare("alice") != 0:
    raise SystemExit("prepare failed")
joined = " ".join(" ".join(item) for item in calls)
if "mount -t overlay overlay" not in joined:
    raise SystemExit("overlay was not mounted: %s" % joined)
if "lowerdir=" not in joined or "upperdir=" not in joined or "workdir=" not in joined:
    raise SystemExit("overlay options missing: %s" % joined)
if "ro," in joined:
    raise SystemExit("overlay is still read-only: %s" % joined)
if not copied:
    raise SystemExit("DeviceTree was not copied")
if "guest:" in joined or "lowerdir=/guest" in joined:
    raise SystemExit("overlay lowerdir is self-referential: %s" % joined)
`, script)
	probe.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8", "MACLAW_MACOS_KEY=alice")
	raw, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("prepare probe: %v\n%s", err, raw)
	}
}
