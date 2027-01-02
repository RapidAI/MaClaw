#!/usr/bin/env python3
"""iDroid supervisor for maclaw-macos:1.

The shared lower layer is /opt/idroid/rootfs-base. The host does not write
its .ready marker. When that marker is missing this process downloads the
Apple firmware and runs fwprep, then renames a temp file onto .ready. Later
containers mount the same tree read-only. Per-user overlay upper/work/merged
stay on the state volume. The H.264 mux is a separate process so a stream
restart does not rebuild the guest disk.

First boot of iDroid can sit on the login window and burn a core. The
watchdog types the bundled darwin/darwin account, then restarts the guest
if that window is still up.
"""
import os
import signal
import subprocess
import sys
import threading
import time

STATE = "/var/lib/maclaw/macos/state"
COMPUTE = "/opt/idroid"
LOWER = COMPUTE + "/rootfs-base"
DISPLAY = os.environ.get("MACLAW_MACOS_DISPLAY", ":20")
GEOMETRY = os.environ.get("MACLAW_DESKTOP_GEOMETRY", "1280x800x24")
WEB_PORT = os.environ.get("MACLAW_MACOS_WEB_PORT", "6080")
VNC_PORT = os.environ.get("MACLAW_MACOS_VNC_PORT", "5900")
LOGIN_USER = os.environ.get("MACLAW_MACOS_LOGIN_USER", "darwin")
LOGIN_PASSWORD = os.environ.get("MACLAW_MACOS_LOGIN_PASSWORD", "darwin")
LOGIN_STALL_SECONDS = 25
LOGIN_ATTEMPTS = 3


def contract():
    missing = []
    for path in (LOWER, STATE, "/usr/local/lib/maclaw/macos_h264.py"):
        if not os.path.exists(path):
            missing.append(path)
    if missing:
        print("macos contract missing: " + ",".join(missing), file=sys.stderr)
        return 1
    print("macos contract ok")
    return 0


def rootfs_ready():
    marker = os.path.join(LOWER, ".ready")
    try:
        return os.path.isfile(marker) and os.path.getsize(marker) > 0
    except OSError:
        return False


def mark_rootfs_ready():
    """Publish the lower layer only after firmware and fwprep both succeed."""
    marker = os.path.join(LOWER, ".ready")
    if rootfs_ready():
        return
    tmp = marker + ".tmp.%d" % os.getpid()
    with open(tmp, "w", encoding="utf-8") as handle:
        handle.write("ready\n")
        handle.flush()
        os.fsync(handle.fileno())
    os.replace(tmp, marker)


def firmware_seeded():
    """A seeded lower layer has an unpacked guest, not just an empty directory."""
    for name in ("System", "fw", "firmware"):
        if os.path.isdir(os.path.join(LOWER, name)):
            return True
    return os.path.isfile(os.path.join(LOWER, "bin", "idroid"))


def seed_rootfs():
    """Download Apple firmware and unpack it before anyone mounts read-only.

    desktopd leaves the compute mount writable until .ready exists. Writing
    the marker on an empty directory would freeze that empty tree.
    """
    if rootfs_ready() and firmware_seeded():
        return
    if rootfs_ready() and not firmware_seeded():
        print("macos rootfs marker is stale; refusing read-only boot", file=sys.stderr)
        raise SystemExit(2)
    os.makedirs(LOWER, exist_ok=True)
    fwprep = os.environ.get("MACLAW_MACOS_FWPREP", os.path.join(COMPUTE, "bin", "fwprep"))
    if not os.path.isfile(fwprep) or not os.access(fwprep, os.X_OK):
        print("macos fwprep missing at %s" % fwprep, file=sys.stderr)
        raise SystemExit(2)
    try:
        subprocess.check_call([fwprep, "--download", "--unpack", "--root", LOWER])
    except subprocess.CalledProcessError as exc:
        print("macos firmware seed failed: %s" % exc, file=sys.stderr)
        raise SystemExit(exc.returncode or 1)
    if not firmware_seeded():
        print("macos fwprep finished without a guest tree", file=sys.stderr)
        raise SystemExit(2)
    mark_rootfs_ready()


def mount_state(key):
    seed_rootfs()
    if not os.path.isdir(LOWER):
        print("host is missing rootfs-base at %s" % LOWER, file=sys.stderr)
        raise SystemExit(2)
    upper = os.path.join(STATE, key, "upper")
    work = os.path.join(STATE, key, "work")
    merged = os.path.join(STATE, key, "merged")
    os.makedirs(upper, exist_ok=True)
    os.makedirs(work, exist_ok=True)
    os.makedirs(merged, exist_ok=True)
    if os.path.ismount(merged):
        return merged
    subprocess.check_call([
        "mount", "-t", "overlay", "overlay",
        "-o", "lowerdir=%s,upperdir=%s,workdir=%s" % (LOWER, upper, work),
        merged,
    ])
    return merged


def reap(children, timeout):
    """Terminate every child, then kill anything still alive.

    Waiting only on the first process leaves Xvfb, websockify, and the guest
    running after the supervisor exits.
    """
    for child in children:
        if child.poll() is None:
            child.terminate()
    deadline = time.monotonic() + timeout
    for child in children:
        remaining = deadline - time.monotonic()
        if remaining < 0:
            remaining = 0
        try:
            child.wait(timeout=remaining)
        except subprocess.TimeoutExpired:
            if child.poll() is None:
                child.kill()
            child.wait()


def unmount_state(key):
    merged = os.path.join(STATE, key, "merged")
    if os.path.ismount(merged):
        if subprocess.call(["umount", merged]) != 0:
            subprocess.call(["umount", "-l", merged])
    try:
        os.rmdir(merged)
    except OSError:
        pass


def login_window_stuck():
    try:
        out = subprocess.check_output(
            ["xdotool", "search", "--name", "loginwindow"],
            stderr=subprocess.DEVNULL,
        )
    except (OSError, subprocess.CalledProcessError):
        return False
    return bool(out.strip())


def type_login():
    env = dict(os.environ, DISPLAY=DISPLAY)
    subprocess.call(
        ["xdotool", "type", "--delay", "40", LOGIN_USER],
        env=env,
    )
    subprocess.call(["xdotool", "key", "Tab"], env=env)
    subprocess.call(
        ["xdotool", "type", "--delay", "40", LOGIN_PASSWORD],
        env=env,
    )
    subprocess.call(["xdotool", "key", "Return"], env=env)


def autologin_watchdog(guest, stop_event):
    """Retry darwin/darwin while the login window is still up.

    A guest that stays on that window after the retries is restarted so it
    cannot sit at ~400% CPU with nobody at the keyboard.
    """
    for _ in range(LOGIN_ATTEMPTS):
        if stop_event.wait(LOGIN_STALL_SECONDS):
            return
        if guest.poll() is not None:
            return
        if not login_window_stuck():
            return
        try:
            type_login()
        except OSError as exc:
            print("macos autologin failed: %s" % exc, file=sys.stderr)
            return
    if stop_event.wait(LOGIN_STALL_SECONDS):
        return
    if guest.poll() is None and login_window_stuck():
        print("macos login stalled; restarting guest", file=sys.stderr)
        guest.terminate()


def start(key):
    if os.environ.get("MACLAW_MACOS_PLATFORM", "linux/arm64") != "linux/arm64":
        print("iDroid requires linux/arm64", file=sys.stderr)
        return 2
    merged = mount_state(key)
    display_num = DISPLAY.lstrip(":")
    width = GEOMETRY.split("x")[0]
    procs = [
        ["Xvfb", DISPLAY, "-screen", "0", GEOMETRY, "-ac"],
        ["x11vnc", "-display", DISPLAY, "-rfbport", VNC_PORT, "-forever", "-shared", "-nopw"],
        ["websockify", "--web", "/usr/share/novnc", WEB_PORT, "127.0.0.1:" + VNC_PORT],
        ["python3", "/usr/local/lib/maclaw/macos_h264.py", DISPLAY, width, "800", display_num],
    ]
    children = []
    stop_event = threading.Event()

    def stop(*_):
        stop_event.set()
        reap(children, 5)
        unmount_state(key)
        sys.exit(0)

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    for argv in procs:
        children.append(subprocess.Popen(argv, env=dict(os.environ, DISPLAY=DISPLAY)))
    guest = os.path.join(merged, "bin", "idroid")
    guest_proc = None
    if os.path.isfile(guest) and os.access(guest, os.X_OK):
        guest_proc = subprocess.Popen([guest, "--display", DISPLAY], env=dict(os.environ, DISPLAY=DISPLAY))
        children.append(guest_proc)
        threading.Thread(
            target=autologin_watchdog,
            args=(guest_proc, stop_event),
            daemon=True,
        ).start()
    code = children[0].wait()
    stop_event.set()
    reap(children, 5)
    unmount_state(key)
    return code


def main(argv):
    if len(argv) == 2 and argv[1] == "contract":
        return contract()
    if len(argv) != 2 or not argv[1] or "/" in argv[1]:
        print("usage: macos_supervisor.py <user-key>", file=sys.stderr)
        return 2
    try:
        return start(argv[1])
    except subprocess.CalledProcessError as exc:
        print("macos supervisor failed: %s" % exc, file=sys.stderr)
        return exc.returncode or 1
    except OSError as exc:
        print("macos supervisor failed: %s" % exc, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
