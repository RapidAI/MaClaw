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

func TestWindowsImageWorkflowPublishesCurrentImage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "windows-image.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{
		"ghcr.io/rapidai/maclaw-win",
		"desktopd/image/Dockerfile.windows",
		"packages: write",
		"secrets.GITHUB_TOKEN",
		"workflow_dispatch:",
		"maclaw-win-v*",
		"IMAGE: ${{ env.IMAGE }}",
		"provenance: false",
		"sbom: false",
		"type=raw,value=1",
		"type=raw,value=latest",
		"aquasecurity/trivy-action",
		"scanners: secret",
		"maclaw-windows-entry",
		"/opt/pocketnt",
		"/var/lib/maclaw/windows/state",
		"test ! -e /opt/pocketnt/pocketnt-desktop",
		"6080/tcp",
		"3389/tcp",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("windows-image.yml missing %q", want)
		}
	}
	if strings.Contains(text, "password: ${{ secrets.") && !strings.Contains(text, "password: ${{ secrets.GITHUB_TOKEN }}") {
		t.Fatalf("workflow must log in with GITHUB_TOKEN only, not a stored secret")
	}
	on := text[strings.Index(text, "\non:"):]
	on = on[:strings.Index(on, "\npermissions:")]
	if strings.Contains(on, "maclaw-win-v*") || strings.Contains(on, "tags:") {
		t.Fatalf("tag pushes cannot share the branch path filter:\n%s", on)
	}
	if !strings.Contains(on, "desktopd/image/**") {
		t.Fatalf("branch push should watch the image directory:\n%s", on)
	}
	tagBody, err := os.ReadFile(filepath.Join("..", ".github", "workflows", "windows-image-tag.yml"))
	if err != nil {
		t.Fatal(err)
	}
	tag := string(tagBody)
	if !strings.Contains(tag, "maclaw-win-v*") || strings.Contains(tag, "paths:") || strings.Contains(tag, "branches:") {
		t.Fatalf("tag workflow must trigger on the image tag without a path filter:\n%s", tag)
	}
	if !strings.Contains(tag, "uses: ./.github/workflows/windows-image.yml") {
		t.Fatal("tag workflow should reuse the checked image workflow")
	}
	contract := imageContractScript(desktop.WindowsImage)
	for _, want := range []string{
		"/usr/local/bin/maclaw-windows-entry",
		"/usr/local/lib/maclaw/windows_supervisor.py",
		"/opt/pocketnt",
		"test ! -e /opt/pocketnt/pocketnt-desktop",
		"python3 /usr/local/lib/maclaw/windows_supervisor.py contract",
	} {
		if !strings.Contains(contract, want) {
			t.Fatalf("windows pull contract missing %q: %s", want, contract)
		}
	}
	if strings.Contains(contract, "chromium") || strings.Contains(contract, "startxfce4") || strings.Contains(contract, "/desktop_supervisor.py") {
		t.Fatalf("windows pull contract must not require the Linux desktop: %s", contract)
	}
	for _, banned := range []string{"Dockerfile.v2", "desktop_supervisor.py", "maclaw-gui", "privileged"} {
		if strings.Contains(text, banned) {
			t.Fatalf("windows-image.yml must not contain %q", banned)
		}
	}
}

func TestWindowsImageContract(t *testing.T) {
	docker, err := os.ReadFile("image/Dockerfile.windows")
	if err != nil {
		t.Fatal(err)
	}
	text := string(docker)
	for _, want := range []string{
		"ENTRYPOINT [\"/usr/bin/tini\", \"--\", \"/usr/local/bin/maclaw-windows-entry\"]",
		"tini",
		"xclip",
		"xdotool",
		"COPY windows_supervisor.py /usr/local/lib/maclaw/windows_supervisor.py",
		"COPY maclaw-windows-entry /usr/local/bin/maclaw-windows-entry",
		"VOLUME [\"/var/lib/maclaw/windows/state\"]",
		"EXPOSE 6080 3389",
		"python3 /usr/local/lib/maclaw/windows_supervisor.py contract",
		"POCKETNT_GPU=0",
		"xvfb",
		"x11vnc",
		"novnc",
		"python3-websockify",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("Dockerfile.windows missing %q", want)
		}
	}
	for _, banned := range []string{
		"COPY desktop_supervisor.py", "maclaw-gui", "privileged", "COPY PocketNT",
		"seccomp=unconfined", "SYS_PTRACE", "--cap-add",
		".esd", "install.wim", "install.esd", "sources/install",
	} {
		if strings.Contains(text, banned) {
			t.Fatalf("Dockerfile.windows must not contain %q", banned)
		}
	}
	entry, err := os.ReadFile("image/maclaw-windows-entry")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(entry), "exec python3 /usr/local/lib/maclaw/windows_supervisor.py") {
		t.Fatalf("entrypoint = %s", entry)
	}
}

func TestWindowsDesktopLaunchWritesNoUpdatesBeforeStart(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	script := filepath.Join("image", "windows_supervisor.py")
	flagDir := t.TempDir()
	probe := exec.Command(python, "-c", `
import importlib.util, sys
from pathlib import Path
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
flag = Path(sys.argv[2]) / "no-updates"
mod.NO_UPDATES = flag
written = mod.disable_pocketnt_updates()
argv = mod.desktop_launch_argv(Path("/opt/pocketnt/pocketnt-desktop"))
text = Path(written).read_text(encoding="ascii")
print("FLAG")
print(written)
print("ARGV")
print("\n".join(argv))
print("END")
if not Path(written).is_file() or written != flag:
    raise SystemExit("flag missing")
if "--no-updates" in argv or "--no-menu" in argv or len(argv) != 1:
    raise SystemExit("flag switch still on the command")
if text != "":
    raise SystemExit("flag is not empty")
`, script, flagDir)
	probe.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
	raw, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("no-updates probe: %v\n%s", err, raw)
	}
	text := string(raw)
	if !strings.Contains(text, filepath.Join(flagDir, "no-updates")) && !strings.Contains(text, "/no-updates") {
		t.Fatalf("flag path missing:\n%s", text)
	}
	if !strings.Contains(text, "/opt/pocketnt/pocketnt-desktop") && !strings.Contains(text, `\opt\pocketnt\pocketnt-desktop`) {
		t.Fatalf("desktop binary missing:\n%s", text)
	}
	if strings.Contains(text, "--no-updates") || strings.Contains(text, "--no-menu") {
		t.Fatalf("launch still passes a flag that exits:\n%s", text)
	}
	source, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	body := string(source)
	if !strings.Contains(body, `Path("/root/.local/state/pocketnt/no-updates")`) {
		t.Fatal("supervisor does not target /root/.local/state/pocketnt/no-updates")
	}
	if strings.Contains(body, `"--no-updates"`) || strings.Contains(body, `"--no-menu"`) {
		t.Fatal("supervisor still launches pocketnt-desktop with a flag that exits")
	}
}

func TestWindowsFirstBootAcceptsLicenseWithoutPrompt(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	script := filepath.Join("image", "windows_supervisor.py")
	root := t.TempDir()
	probe := exec.Command(python, "-c", `
import importlib.util, sys
from pathlib import Path
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
root = Path(sys.argv[2])
(root / "setup.sh").write_text("#!/bin/sh\n", encoding="ascii")
calls = []
class Done:
    returncode = 0
def fake_run(argv, check=False):
    calls.append(list(argv))
    if "--accept-license" not in argv:
        raise SystemExit("interactive license prompt")
    (root / "rootfs").mkdir(parents=True, exist_ok=True)
    return Done()
first = mod.ensure_windows_setup(root, fake_run)
second = mod.ensure_windows_setup(root, fake_run)
print("FIRST")
print("\n".join(first or []))
print("SECOND")
print("NONE" if second is None else "\n".join(second))
print("CALLS")
print(len(calls))
print("END")
if first is None or len(calls) != 1:
    raise SystemExit("setup did not run once")
if "--language" not in first or "zh" not in first or "--edge" not in first:
    raise SystemExit("setup argv incomplete")
`, script, root)
	probe.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8", "MACLAW_WINDOWS_STATE="+filepath.Join(root, "state"))
	raw, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("setup probe: %v\n%s", err, raw)
	}
	text := string(raw)
	for _, want := range []string{"--accept-license", "--language", "zh", "--edge", "NONE", "CALLS"} {
		if !strings.Contains(text, want) {
			t.Fatalf("setup output missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "CALLS\n1") && !strings.Contains(text, "CALLS\r\n1") {
		t.Fatalf("setup did not run once:\n%s", text)
	}
	if strings.Contains(text, "yes/no") || strings.Contains(text, "interactive license prompt") {
		t.Fatalf("setup still prompts:\n%s", text)
	}
	fallback := exec.Command(python, "-c", `
import importlib.util, sys
from pathlib import Path
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
root = Path(sys.argv[2])
install = root / "install"
current = install / "current"
current.mkdir(parents=True)
script = current / "setup.sh"
script.write_text("#!/bin/sh\n", encoding="ascii")
mod.INSTALL = install
seen = {}
class Done:
    returncode = 0
def fake_run(argv, check=False, cwd=None, env=None):
    seen["argv"] = list(argv)
    seen["cwd"] = cwd
    seen["home"] = (env or {}).get("HOME", "")
    if cwd is None or str(install) in str(cwd):
        raise SystemExit("setup cwd is the read-only install")
    if str(install) in seen["home"]:
        raise SystemExit("setup HOME is the read-only install")
    return Done()
mod.ensure_windows_setup(root / "merged", fake_run)
if seen["argv"][1] != str(script):
    raise SystemExit("did not fall back to current/setup.sh: %s" % seen["argv"])
`, script, root)
	fallback.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8", "MACLAW_WINDOWS_STATE="+filepath.Join(root, "state"), "MACLAW_WINDOWS_KEY=0123456789abcdef")
	raw, err = fallback.CombinedOutput()
	if err != nil {
		t.Fatalf("setup fallback: %v\n%s", err, raw)
	}
	source, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	body := string(source)
	if !strings.Contains(body, "ensure_windows_setup(merged)") {
		t.Fatal("desktop start does not run setup")
	}
	start := strings.Index(body, "def start_desktop")
	spawn := strings.Index(body, "spawn(desktop_launch_argv(binary), env)")
	setupCall := strings.Index(body, "ensure_windows_setup(merged)")
	if start < 0 || spawn < 0 || setupCall < start || setupCall > spawn {
		t.Fatal("setup does not run before the desktop")
	}
}

func TestWindowsEdgeCDPLaunchIsACrlfBatchFile(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	script := filepath.Join("image", "windows_supervisor.py")
	root := t.TempDir()
	probe := exec.Command(python, "-c", `
import importlib.util, sys
from pathlib import Path
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
root = Path(sys.argv[2])
target, payload = mod.write_edge_cdp_bat(root)
argv = mod.edge_launch_argv(Path("/opt/pocketnt/pocketnt-desktop"), root, target)
text = payload.decode("ascii")
print("ARGV")
print("\n".join(argv))
print("BYTES")
sys.stdout.buffer.write(payload)
print("END")
if b"\n" not in payload or b"\r\n" not in payload or payload.count(b"\n") != payload.count(b"\r\n"):
    raise SystemExit("not crlf")
if b"\n--remote-debugging" in payload or text.count("\n") != text.count("\r\n"):
    raise SystemExit("lf-only line")
if "./pocketnt" in argv or "pocketnt" in argv[1:]:
    raise SystemExit("headless pocketnt")
if any(item.startswith("--remote-debugging") or item.startswith("--user-data-dir") for item in argv):
    raise SystemExit("flags on pocketnt-desktop")
if argv != [str(Path("/opt/pocketnt/pocketnt-desktop")), "--root", str(root), str(target)]:
    raise SystemExit("argv shape")
`, script, root)
	probe.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
	raw, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("edge launch probe: %v\n%s", err, raw)
	}
	text := string(raw)
	for _, want := range []string{
		"--root",
		"edge-cdp.bat",
		"--remote-debugging-port=18020",
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=C:\\Users\\user\\edge-cdp-profile",
		"msedge.exe",
		"\r\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("edge launch missing %q\n%s", want, text)
		}
	}
	if strings.Contains(text, "./pocketnt ") || strings.Contains(text, "\n./pocketnt\n") {
		t.Fatalf("launch used the headless pocketnt session:\n%s", text)
	}
}

func TestWindowsSupervisorRefusesABadKeyAndRootfs(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	script := filepath.Join("image", "windows_supervisor.py")
	bad := exec.Command(python, script, "../alice")
	raw, err := bad.CombinedOutput()
	if err == nil {
		t.Fatalf("bad key accepted: %s", raw)
	}
	if !strings.Contains(string(raw), "user key is invalid") {
		t.Fatalf("bad key output = %s", raw)
	}
	good := exec.Command(python, "-c", `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
mod.LOWER = mod.Path("/")
try:
    mod.mount_overlay("0123456789abcdef")
except SystemExit as exc:
    print(exc.code)
    raise SystemExit(0)
print("accepted")
raise SystemExit(1)
`)
	good.Args = append(good.Args, script)
	raw, err = good.CombinedOutput()

	if err != nil {
		t.Fatalf("rootfs probe: %v\n%s", err, raw)
	}
	if !strings.Contains(string(raw), "refusing to overlay rootfs") && !strings.Contains(string(raw), "2") {
		t.Fatalf("rootfs output = %s", raw)
	}
	readonly := exec.Command(python, "-c", `
import importlib.util, io, sys
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

class Missing:
    def is_dir(self):
        return False
    def mkdir(self, *args, **kwargs):
        raise OSError(30, "Read-only file system")
    def __str__(self):
        return "/opt/pocketnt/rootfs-base"

mod.LOWER = Missing()
captured = io.StringIO()
mod.sys.stderr = captured
try:
    mod.require_lower()
except SystemExit:
    text = captured.getvalue()
    if "rootfs-base" not in text or "Read-only" in text:
        raise SystemExit(text or "missing rootfs-base diagnostic")
else:
    raise SystemExit("mkdir attempted on read-only root")

`)
	readonly.Args = append(readonly.Args, script)
	raw, err = readonly.CombinedOutput()

	if err != nil {
		t.Fatalf("read-only lower probe: %v\n%s", err, raw)
	}
	raced := exec.Command(python, "-c", `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
calls = {"mount": 0}

def fake_run(argv, check=False):
    if argv[:2] == ["mountpoint", "-q"]:
        return type("R", (), {"returncode": 0 if calls["mount"] else 1})()
    calls["mount"] += 1
    return type("R", (), {"returncode": 32})()

mod.subprocess.run = fake_run
mod.mount_or_ready(["mount", "-t", "overlay", "overlay"], "/merged", "overlay mount failed")
if calls["mount"] != 1:
    raise SystemExit("raced mount was not treated as success")
`, script)
	raced.Args = append(raced.Args, script)
	raw, err = raced.CombinedOutput()
	if err != nil {
		t.Fatalf("raced mount probe: %v\n%s", err, raw)
	}
}

func TestWindowsSupervisorIsolatesEachBotAndPublishesDriveS(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	script := filepath.Join("image", "windows_supervisor.py")
	probe := exec.Command(python, "-c", `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
alice = mod.overlay_paths("0123456789abcdef")
bob = mod.overlay_paths("fedcba9876543210")
print("LOWER", mod.LOWER)
print("ALICE", alice[0], alice[1], alice[2])
print("BOB", bob[0], bob[1], bob[2])
print("DRIVE", " ".join(mod.drive_flag()))
print("KERNEL", " ".join(mod.shared_drive_argv("/opt/pocketnt/pocketnt", alice[2])))
if str(mod.LOWER).replace("\\", "/").rstrip("/") != "/opt/pocketnt/rootfs-base":
    raise SystemExit("lower is not the shared rootfs-base")
if alice[2] == bob[2] or alice[0] == bob[0]:
    raise SystemExit("bots share a writable layer")
if "rootfs-base" not in str(alice[2]) and "/0123456789abcdef/merged" not in str(alice[2]).replace("\\", "/"):
    raise SystemExit("merged is not per bot")
flag = mod.drive_flag()
if flag != ("--drive", "S=/shared"):
    raise SystemExit("drive flag %s" % (flag,))
kernel = mod.shared_drive_argv("/opt/pocketnt/pocketnt", alice[2])
if "--drive" not in kernel or "S=/shared" not in kernel or kernel[0].endswith("pocketnt-desktop"):
    raise SystemExit("kernel argv %s" % kernel)
`, script)
	probe.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
	raw, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("isolation probe: %v\n%s", err, raw)
	}
	text := string(raw)
	for _, want := range []string{"/opt/pocketnt/rootfs-base", "--drive S=/shared", "/0123456789abcdef/", "/fedcba9876543210/"} {
		if !strings.Contains(strings.ReplaceAll(text, `\`, "/"), want) {
			t.Fatalf("missing %q\n%s", want, text)
		}
	}
	source, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	body := string(source)
	if !strings.Contains(body, "def unmount_overlay") || !strings.Contains(body, `["umount", str(target)]`) {
		t.Fatal("supervisor does not unmount the bot overlay")
	}
}

func TestWindowsSupervisorRejectsInjectedDisplayAndAddress(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	script := filepath.Join("image", "windows_supervisor.py")
	probe := exec.Command(python, "-c", `
import importlib.util, os, sys
spec = importlib.util.spec_from_file_location("windows_supervisor", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
os.environ["MACLAW_WINDOWS_DISPLAY"] = ":20;touch /tmp/pwn"
os.environ["MACLAW_DESKTOP_GEOMETRY"] = "1280x800x24;id"
os.environ["MACLAW_WINDOWS_VNC_PORT"] = "5900;id"
os.environ["MACLAW_WINDOWS_EDGE_CDP_ADDRESS"] = "127.0.0.1;calc"
os.environ["MACLAW_WINDOWS_EDGE_CDP_PORT"] = "not-a-port"
print("DISPLAY", mod.windows_display())
print("GEOMETRY", mod.desktop_geometry())
print("PORT", mod.listen_port("MACLAW_WINDOWS_VNC_PORT", mod.DEFAULT_VNC_PORT))
try:
    mod.edge_cdp_bat()
except SystemExit:
    print("ADDRESS rejected")
else:
    raise SystemExit("address accepted")
if mod.windows_display() != ":20" or ";" in mod.desktop_geometry() or mod.listen_port("MACLAW_WINDOWS_VNC_PORT", 5900) != 5900:
    raise SystemExit("injected value reached a command")
if mod.valid_key("0123456789abcdef0123456789abcdef00"):
    raise SystemExit("48-hex key accepted")
`, script)
	probe.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
	raw, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("display probe: %v\n%s", err, raw)
	}
	text := string(raw)
	if !strings.Contains(text, "ADDRESS rejected") || strings.Contains(text, "touch") || strings.Contains(text, ";id") {
		t.Fatalf("injected display was accepted:\n%s", text)
	}
	docker, err := os.ReadFile("image/Dockerfile.windows")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(docker), "APT_MIRROR must be a hostname") {
		t.Fatal("Dockerfile.windows does not reject a non-hostname APT_MIRROR")
	}
}
