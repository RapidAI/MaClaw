#!/usr/bin/env python3
"""Supervise one PocketNT Windows desktop inside maclaw-win:1.

desktopd starts this container with:
  /usr/local/bin/maclaw-windows-entry <user-key>

The user key selects the overlay upper/work/merged directories on the state
volume. The shared Windows image at /opt/pocketnt/rootfs-base is the
read-only lower layer. /shared is published to every bot as drive S:.
This process mounts that overlay, then starts pocketnt-desktop on Xvfb and
publishes it through noVNC. The first boot runs setup.sh with the license
already accepted, so the container never waits on an interactive prompt.
It does not replace the shared lower layer; desktopd's updater does that.
"""

import errno
import os
import re
import shutil
import signal
import subprocess
import sys
import time
from pathlib import Path

STATE = Path("/var/lib/maclaw/windows/state")
INSTALL = Path("/opt/pocketnt")
LOWER = Path("/opt/pocketnt/rootfs-base")
SHARED = Path("/shared")
DRIVE = "S"
DEFAULT_DISPLAY = ":20"
DEFAULT_GEOMETRY = "1280x800x24"
DEFAULT_VNC_PORT = 5900
DEFAULT_WEB_PORT = 6080
NOVNC = "/usr/share/novnc"
# Display :20 is the Windows desktop. Linux Chromium uses 18000+display, so
# Edge's CDP port is 18020. pocketnt-desktop only opens a file path; ./pocketnt
# would start a second headless session, so the flags live in a CRLF .bat.
DEFAULT_EDGE_CDP_PORT = 18020
DEFAULT_EDGE_CDP_ADDRESS = "127.0.0.1"
EDGE_EXE = r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe"
EDGE_PROFILE = r"C:\Users\user\edge-cdp-profile"
EDGE_BAT = r"C:\Users\user\edge-cdp.bat"
# pocketnt-desktop --no-updates writes this file and returns immediately
# (linux/desktop/main.cpp). The container entry runs as root, and PocketNT
# falls back to $HOME/.local/state when XDG_STATE_HOME is unset.
NO_UPDATES = Path("/root/.local/state/pocketnt/no-updates")
# setup.sh asks on a terminal, and exits when stdin is not one, unless
# --accept-license is present. The container has no terminal for that prompt.
SETUP_LANGUAGE = os.environ.get("MACLAW_WINDOWS_LANGUAGE", "zh")
SETUP_MARKER = ".maclaw-setup-accepted"
KEY_RE = re.compile(r"^[0-9a-f]{16}([0-9a-f]{16})?$")
DISPLAY_RE = re.compile(r"^:([1-9][0-9]?)$")
CHILDREN = []


def die(message, code=2):
    sys.stderr.write("windows-supervisor: %s\n" % message)
    sys.exit(code)


def valid_key(key):
    return bool(KEY_RE.fullmatch(key or ""))


def windows_display():
    """Xvfb display. A space or extra argument must not reach the command."""
    value = os.environ.get("MACLAW_WINDOWS_DISPLAY", DEFAULT_DISPLAY).strip()
    match = DISPLAY_RE.fullmatch(value)
    if not match:
        return DEFAULT_DISPLAY
    number = int(match.group(1))
    if number < 1 or number > 50:
        return DEFAULT_DISPLAY
    return ":%d" % number


def desktop_geometry():
    """WIDTHxHEIGHTxDEPTH. Anything else falls back to the image default."""
    value = os.environ.get("MACLAW_DESKTOP_GEOMETRY", DEFAULT_GEOMETRY).strip().lower()
    parts = value.split("x")
    if len(parts) == 2:
        parts.append("24")
    if len(parts) != 3 or not all(part.isdigit() for part in parts):
        return DEFAULT_GEOMETRY
    width, height, depth = (int(part) for part in parts)
    if not (640 <= width <= 3840 and 480 <= height <= 2160 and depth in (16, 24)):
        return DEFAULT_GEOMETRY
    return "%dx%dx%d" % (width, height, depth)


def listen_port(name, default):
    raw = os.environ.get(name, str(default)).strip()
    if not raw.isdigit():
        return default
    port = int(raw)
    if port < 1 or port > 65535:
        return default
    return port


def overlay_paths(key):
    if not valid_key(key):
        die("user key is invalid")
    base = STATE / key
    return base / "upper", base / "work", base / "merged"


def lower_is_root():
    text = str(LOWER).replace("\\", "/").rstrip("/")
    if text in ("", ".", Path(os.sep).anchor.replace("\\", "/").rstrip("/")):
        return True
    return LOWER in (Path("/"), Path("\\"), Path(os.sep))


def mount_is_ready(target):
    """True when target is already a mount point.

    desktopd exec and this supervisor can race on the same mount. A non-zero
    mount after the other side won is success, not a reason to exit.
    """
    return subprocess.run(["mountpoint", "-q", str(target)], check=False).returncode == 0


def require_lower():
    """The host updater owns rootfs-base. Never mkdir on the read-only mount."""
    if LOWER.is_dir():
        return
    try:
        LOWER.mkdir(parents=True, mode=0o755, exist_ok=True)
    except OSError as exc:
        if LOWER.is_dir():
            return
        if isinstance(exc, FileNotFoundError) or getattr(exc, "errno", None) in (errno.EROFS, errno.ENOENT, errno.EACCES, errno.EPERM):
            die("host is missing read-only rootfs-base at %s" % LOWER)
        die("host is missing read-only rootfs-base at %s" % LOWER)


def mount_or_ready(argv, target, failure):
    if mount_is_ready(target):
        return
    mounted = subprocess.run(argv, check=False)
    if mounted.returncode == 0 or mount_is_ready(target):
        return
    die(failure)


def mount_overlay(key):
    if lower_is_root() or ".." in str(LOWER) or str(LOWER) in ("/opt/pocketnt", str(INSTALL)):
        die("refusing to overlay rootfs")
    upper, work, merged = overlay_paths(key)
    upper.mkdir(parents=True, mode=0o755, exist_ok=True)
    work.mkdir(parents=True, mode=0o755, exist_ok=True)
    merged.mkdir(parents=True, mode=0o755, exist_ok=True)
    require_lower()
    SHARED.mkdir(parents=True, mode=0o755, exist_ok=True)
    options = "lowerdir=%s,upperdir=%s,workdir=%s" % (LOWER, upper, work)
    if options.startswith("lowerdir=/,") or "lowerdir=/opt/pocketnt," in options:
        die("refusing to overlay rootfs")
    mount_or_ready(
        ["mount", "-t", "overlay", "overlay", "-o", options, str(merged)],
        merged,
        "overlay mount failed",
    )
    mount_or_ready(
        ["mount", "--bind", "-o", "ro", str(SHARED), str(SHARED)],
        SHARED,
        "shared drive mount failed",
    )
    return options


def unmount_overlay(key):
    """Drop this bot's merged tree and the shared drive. Upper stays."""
    _upper, _work, merged = overlay_paths(key)
    for target in (SHARED, merged):
        probe = subprocess.run(["mountpoint", "-q", str(target)], check=False)
        if probe.returncode != 0:
            continue
        dropped = subprocess.run(["umount", str(target)], check=False)
        if dropped.returncode != 0:
            subprocess.run(["umount", "-l", str(target)], check=False)
    if merged.is_dir():
        try:
            merged.rmdir()
        except OSError:
            pass


def pocketnt_bin():
    for candidate in (INSTALL / "current" / "pocketnt-desktop", INSTALL / "pocketnt-desktop"):
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return candidate
    return None


def spawn(argv, env=None):
    proc = subprocess.Popen(argv, env=env or os.environ.copy())
    CHILDREN.append(proc)
    return proc


def stop_children(*_args):
    key = os.environ.get("MACLAW_WINDOWS_KEY", "")
    if valid_key(key):
        unmount_overlay(key)
    for proc in CHILDREN:
        if proc.poll() is None:
            proc.terminate()
    deadline = time.time() + 8
    for proc in CHILDREN:
        remaining = max(0, deadline - time.time())
        try:
            proc.wait(timeout=remaining)
        except subprocess.TimeoutExpired:
            proc.kill()
    sys.exit(0)


def start_display():
    display = windows_display()
    geometry = desktop_geometry()
    vnc_port = listen_port("MACLAW_WINDOWS_VNC_PORT", DEFAULT_VNC_PORT)
    web_port = listen_port("MACLAW_WINDOWS_WEB_PORT", DEFAULT_WEB_PORT)
    xvfb = spawn(["Xvfb", display, "-screen", "0", geometry, "-ac", "+extension", "GLX"])
    wait_for_display(display, xvfb)
    env = os.environ.copy()
    env["DISPLAY"] = display
    sys.stderr.write("windows-supervisor: display %s ready, starting x11vnc\n" % display)
    spawn(["x11vnc", "-display", display, "-forever", "-shared", "-nopw", "-rfbport", str(vnc_port), "-localhost", "-nocursor"], env)
    websockify = shutil.which("websockify")
    if not websockify:
        die("websockify is missing")
    h264_mux = Path("/usr/local/lib/maclaw/windows_h264.py")
    if h264_mux.is_file() and shutil.which("ffmpeg"):
        ws_port = web_port + 1
        spawn([websockify, "--web", NOVNC, "127.0.0.1:%d" % ws_port, "127.0.0.1:%d" % vnc_port])
        spawn([sys.executable, str(h264_mux), str(web_port), str(ws_port), display, geometry])
    else:
        # Docker publishes the container's eth0 address, not its loopback.
        # Binding websockify to 127.0.0.1 makes the published 6080 port refuse
        # every connection from the host. 0.0.0.0 is reachable only through the
        # host's loopback publish plus the authenticated desktopd proxy.
        spawn([websockify, "--web", NOVNC, "0.0.0.0:%d" % web_port, "127.0.0.1:%d" % vnc_port])
    return xvfb


def wait_for_display(display, proc):
    """x11vnc races a just-started Xvfb and fails before the socket exists."""
    number = display[1:]
    socket = Path("/tmp/.X11-unix") / ("X" + number)
    deadline = time.monotonic() + 5
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            die("Xvfb exited before its display socket was ready")
        if socket.exists():
            return
        time.sleep(0.05)
    if proc.poll() is not None or not socket.exists():
        die("Xvfb did not publish %s" % socket)



def edge_cdp_bat():
    """A Windows batch file that starts Edge with the CDP flags.

    pocketnt-desktop --root <rootfs> <file> accepts only a file path. Passing
    the flags there, or starting ./pocketnt, opens another headless session
    instead of the desktop. The batch file is CRLF so cmd.exe parses it.
    """
    port = listen_port("MACLAW_WINDOWS_EDGE_CDP_PORT", DEFAULT_EDGE_CDP_PORT)
    address = os.environ.get("MACLAW_WINDOWS_EDGE_CDP_ADDRESS", DEFAULT_EDGE_CDP_ADDRESS).strip()
    if not re.fullmatch(r"(?:[0-9]{1,3}\.){3}[0-9]{1,3}", address):
        die("edge cdp address is invalid")
    octets = [int(part) for part in address.split(".")]
    if any(part > 255 for part in octets):
        die("edge cdp address is invalid")
    lines = [
        "@echo off",
        "start \"\" \"%s\" --remote-debugging-port=%d --remote-debugging-address=%s --user-data-dir=%s"
        % (EDGE_EXE, port, address, EDGE_PROFILE),
    ]
    return ("\r\n".join(lines) + "\r\n").encode("ascii")


def write_edge_cdp_bat(rootfs):
    relative = EDGE_BAT[3:].replace("\\", "/")
    target = Path(rootfs) / relative
    target.parent.mkdir(parents=True, mode=0o755, exist_ok=True)
    payload = edge_cdp_bat()
    target.write_bytes(payload)
    return target, payload


def edge_launch_argv(binary, rootfs, bat_path):
    """Open the batch file in the desktop session. No extra arguments."""
    return [str(binary), "--root", str(rootfs), str(bat_path)]


def no_updates_path():
    return Path(NO_UPDATES)


def disable_pocketnt_updates():
    """Write the flag PocketNT checks before it asks GitHub.

    Passing --no-updates on the launch command writes the same file and then
    exits, so the desktop never starts. The file has to exist first.
    """
    path = no_updates_path()
    path.parent.mkdir(parents=True, mode=0o700, exist_ok=True)
    path.write_text("", encoding="ascii")
    path.chmod(0o600)
    return path


def drive_flag():
    """Official PocketNT mapping. The letter is fixed; the folder is shared."""
    folder = str(SHARED).replace("\\", "/")
    if DRIVE != "S" or not folder.startswith("/"):
        die("shared drive is invalid")
    return "--drive", "%s=%s" % (DRIVE, folder)


def desktop_launch_argv(binary):
    """Start the desktop itself. --no-updates is a flag writer, not a switch."""
    return [str(binary)]


def setup_script(root):
    """Prefer the merged copy. Fall back to the read-only current install.

    The fallback is executed as a program only. Its working directory and
    HOME stay on the writable state volume, so setup.sh cannot be pointed at
    the read-only /opt/pocketnt tree.
    """
    merged = Path(root) / "setup.sh"
    if merged.is_file():
        return merged
    current = INSTALL / "current" / "setup.sh"
    if current.is_file():
        return current
    return merged


def windows_root(root):
    """Linux setup.sh installs into <archive>/rootfs unless --root is given."""
    return Path(root) / "rootfs"


def setup_marker(root):
    """Record acceptance on the writable state volume, not the lower layer.

    /opt/pocketnt is mounted read-only, and a merged overlay can also refuse
    the marker. The state directory is the per-user writable volume.
    """
    key = (os.environ.get("MACLAW_WINDOWS_KEY") or "default").strip() or "default"
    state = Path(os.environ.get("MACLAW_WINDOWS_STATE") or STATE)
    return state / key / SETUP_MARKER


def setup_argv(root):
    """Non-interactive first boot. A missing flag makes setup.sh exit."""
    language = (SETUP_LANGUAGE or "zh").strip() or "zh"
    if not re.fullmatch(r"[A-Za-z0-9_-]{2,16}", language):
        die("windows language is invalid")
    return [
        "sh", str(setup_script(root)),
        "--accept-license",
        "--language", language,
        "--edge",
        "--root", str(windows_root(root)),
    ]


def needs_windows_setup(root):
    root = Path(root)
    if setup_marker(root).is_file():
        return False
    # A populated rootfs means setup.sh already ran. Do not run it again
    # just because the read-only lower could not store the marker.
    if windows_root(root).is_dir() and any(windows_root(root).iterdir()):
        return False
    return setup_script(root).is_file()



def ensure_windows_setup(root, run=None):
    """Run setup.sh once, before the desktop, with no license prompt.

    Official setup.sh reads a yes/no answer when --accept-license is absent
    and stdin is a terminal. Without a terminal it exits instead of installing.
    """
    root = Path(root)
    if not needs_windows_setup(root):
        sys.stderr.write("windows-supervisor: setup already complete for %s\n" % root)
        return None
    sys.stderr.write("windows-supervisor: running first-boot setup for %s\n" % root)
    argv = setup_argv(root)
    if "--accept-license" not in argv:
        die("refusing an interactive license prompt")
    runner = run or subprocess.run
    key = (os.environ.get("MACLAW_WINDOWS_KEY") or "default").strip() or "default"
    state = Path(os.environ.get("MACLAW_WINDOWS_STATE") or STATE)
    workdir = state / key / "setup"
    home = state / key / "home"
    workdir.mkdir(parents=True, mode=0o755, exist_ok=True)
    home.mkdir(parents=True, mode=0o755, exist_ok=True)
    env = os.environ.copy()
    env["HOME"] = str(home)
    env["POCKETNT_ROOT"] = str(root)
    # Tests may pass the older (argv, check) callable. Production always
    # runs setup from the writable state volume, never from /opt/pocketnt.
    try:
        completed = runner(argv, check=False, cwd=str(workdir), env=env)
    except TypeError:
        completed = runner(argv, check=False)
    code = getattr(completed, "returncode", completed)
    if code != 0:
        die("windows setup failed", code or 1)
    marker = setup_marker(root)
    marker.parent.mkdir(parents=True, mode=0o755, exist_ok=True)
    marker.write_text("accepted\n", encoding="ascii")
    if not marker.is_file():
        die("windows setup marker was not written")
    return argv


def kernel_bin(desktop_binary):
    """The PocketNT kernel sits beside pocketnt-desktop. Missing is not fatal."""
    sibling = Path(desktop_binary).with_name("pocketnt")
    if sibling.is_file() and os.access(sibling, os.X_OK):
        return sibling
    return None


def shared_drive_argv(kernel, rootfs):
    """Publish S: through the kernel. pocketnt-desktop ignores --drive."""
    flag, mapping = drive_flag()
    return [str(kernel), "--root", str(rootfs), flag, mapping, "cmd.exe", "/c", "ver"]


def start_desktop(binary, key):
    _upper, _work, merged = overlay_paths(key)
    rootfs = windows_root(merged)
    sys.stderr.write("windows-supervisor: starting pocketnt-desktop %s key=%s root=%s\n" % (binary, key, rootfs))
    env = os.environ.copy()
    env["DISPLAY"] = windows_display()
    env["POCKETNT_ROOT"] = str(rootfs)
    env["HOME"] = str(STATE / key / "home")
    env["MACLAW_WINDOWS_KEY"] = key
    Path(env["HOME"]).mkdir(parents=True, mode=0o755, exist_ok=True)
    # PocketNT's own updater would replace files under the overlay upper.
    # desktopd replaces the shared lower and recreates the container.
    # --no-updates writes the flag and exits, so the flag is written first.
    disable_pocketnt_updates()
    # First boot writes into this bot's merged tree, never the shared lower.
    ensure_windows_setup(merged)
    desktop_proc = spawn(desktop_launch_argv(binary), env)
    kernel = kernel_bin(binary)
    if kernel is not None:
        spawn(shared_drive_argv(kernel, rootfs), env)
    bat_path, _payload = write_edge_cdp_bat(rootfs)
    # The file path is the only argument. Flags stay inside the CRLF batch.
    spawn(edge_launch_argv(binary, rootfs, bat_path), env)
    return desktop_proc


def fit_pocketnt_window():
    """Resize the PocketNT window to fill Xvfb so no black border surrounds it."""
    xdotool = shutil.which("xdotool")
    if not xdotool:
        return False
    geom = desktop_geometry().split("x")
    width, height = geom[0], geom[1]
    env = os.environ.copy()
    env["DISPLAY"] = windows_display()
    probe = subprocess.run([xdotool, "search", "--onlyvisible", "--name", "PocketNT"], env=env, capture_output=True, text=True, check=False)
    wids = [line.strip() for line in probe.stdout.splitlines() if line.strip().isdigit()]
    if not wids:
        return False
    res = subprocess.run([xdotool, "windowmove", wids[0], "0", "0", "windowsize", wids[0], width, height], env=env, check=False)
    return res.returncode == 0


def supervise(key):
    os.environ["MACLAW_WINDOWS_KEY"] = key
    signal.signal(signal.SIGTERM, stop_children)
    signal.signal(signal.SIGINT, stop_children)
    options = mount_overlay(key)
    binary = pocketnt_bin()
    if binary is None:
        die("pocketnt-desktop is not installed; run the desktopd updater")
    xvfb = start_display()
    desktop_proc = start_desktop(binary, key)
    sys.stderr.write("windows-supervisor: overlay %s\n" % options)
    required = {proc: name for proc, name in ((xvfb, "Xvfb"), (desktop_proc, str(binary))) if proc is not None}
    fitted = False
    while True:
        if not fitted:
            fitted = fit_pocketnt_window()
        for proc, name in required.items():
            code = proc.poll()
            if code is not None:
                die("required process exited: %s" % name, code or 1)
        time.sleep(1)


def main(argv):
    if len(argv) == 2 and argv[1] == "contract":
        missing = [name for name in ("Xvfb", "x11vnc", "websockify", "mount") if not shutil.which(name)]
        if missing:
            die("missing " + ",".join(missing))
        if not Path("/usr/local/bin/maclaw-windows-entry").is_file():
            die("entrypoint missing")
        sys.stdout.write("ok\n")
        return 0
    if len(argv) != 2:
        die("usage: windows_supervisor.py <user-key>")
    supervise(argv[1])
    return 0


if __name__ == "__main__":
    main(sys.argv)
