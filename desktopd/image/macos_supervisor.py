#!/usr/bin/env python3
"""Prepare one bot overlay before upstream entrypoint.sh, then bridge noVNC.

entrypoint.sh checks $IDROID_DATA/mac/root/.system-volume as soon as it
starts and re-downloads a 15GB firmware image unless that path is already
an overlayfs mount. web-panel.py starts vnc_server.py on 5900 and never
starts websockify. This helper is invoked by maclaw-macos-entry before the
upstream script, and also by desktopd for mount recovery. It never writes
the shared lower layer.
"""

import errno
import os
import signal
import subprocess
import sys
import time

SHARED_ROOT = "/opt/idroid-shared"
SHARED = SHARED_ROOT + "/rootfs-base"
STATE = "/var/lib/maclaw/macos/state"
NOVNC = "/usr/share/novnc"
WEBSOCKIFY_LOG = "/var/log/maclaw-websockify.log"
STOP_TIMEOUT = 5
KILL_TIMEOUT = 2
CHILDREN = []


def bot_key():
    key = os.environ.get("MACLAW_MACOS_KEY", "").strip()
    if not key or "/" in key or ".." in key or len(key) > 64:
        raise SystemExit("refusing invalid macos key")
    return key


def paths(key):
    data = os.path.join(STATE, key)
    guest = os.path.join(data, "mac", "root")
    lower = os.path.join(SHARED_ROOT, "rootfs-base", "root")
    upper = os.path.join(data, "overlay", "upper")
    work = os.path.join(data, "overlay", "work")
    return guest, lower, upper, work


def run(argv, check=True):
    proc = subprocess.run(argv, stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False)
    if check and proc.returncode != 0:
        err = proc.stderr.decode("utf-8", "replace").strip()
        raise SystemExit(err or "command failed: %s" % " ".join(argv))
    return proc


def mounted(path):
    return run(["mountpoint", "-q", path], check=False).returncode == 0


def mount_matches(path, guest, lower, upper, work):
    proc = run(["findmnt", "-n", "-o", "FSTYPE,SOURCE,OPTIONS", "--target", path], check=False)
    text = proc.stdout.decode("utf-8", "replace")
    wanted = "lowerdir=%s,upperdir=%s,workdir=%s" % (lower, upper, work)
    return proc.returncode == 0 and text.startswith("overlay") and wanted in text and "ro," not in text and (guest + ":") not in text


def detach(path):
    if not mounted(path):
        return
    if run(["umount", path], check=False).returncode != 0:
        run(["umount", "-l", path])


def clear_work(work):
    """Drop a stale index only. Never delete whiteouts already in upper."""
    if os.path.isdir(work):
        run(["find", work, "-mindepth", "1", "-maxdepth", "1", "-exec", "rm", "-rf", "--", "{}", "+"], check=False)
    os.makedirs(work, mode=0o755, exist_ok=True)


def _devicetree_name(names, source):
    for name in names:
        if not name.startswith("DeviceTree.") or not name.endswith(".im4p"):
            continue
        path = os.path.join(source, name)
        try:
            if os.path.isfile(path) and os.path.getsize(path) > 0:
                return name
        except OSError:
            continue
    return ""


def devicetree():
    source = os.path.join(SHARED_ROOT, "rootfs-base", "firmware")
    try:
        names = os.listdir(source)
    except OSError as exc:
        raise SystemExit("shared firmware directory is missing") from exc
    found = _devicetree_name(names, source)
    if not found:
        raise SystemExit("DeviceTree.*.im4p is missing from the shared layer")
    return os.path.join(source, found)


def copy_devicetree(key, guest):
    del guest
    source = devicetree()
    name = os.path.basename(source)
    dest_dir = os.path.join(STATE, key, "mac", "firmware")
    dest = os.path.join(dest_dir, name)
    os.makedirs(dest_dir, mode=0o755, exist_ok=True)
    try:
        if os.path.isfile(dest) and os.path.getsize(dest) == os.path.getsize(source):
            return
    except OSError:
        pass
    tmp = dest + ".tmp"
    try:
        with open(source, "rb") as src, open(tmp, "wb") as out:
            while True:
                chunk = src.read(1024 * 1024)
                if not chunk:
                    break
                out.write(chunk)
            out.flush()
            os.fsync(out.fileno())
        os.replace(tmp, dest)
    except OSError:
        try:
            os.remove(tmp)
        except OSError:
            pass
        raise


def ensure_marker(guest, lower):
    marker = os.path.join(guest, ".system-volume")
    if os.path.isfile(marker):
        return
    source = os.path.join(lower, ".system-volume")
    if os.path.isfile(source):
        with open(source, "rb") as src, open(marker, "wb") as out:
            out.write(src.read())
        return
    with open(marker, "wb"):
        pass


def mount_writable_overlay(key):
    """Mount overlayfs before entrypoint.sh inspects mac/root."""
    guest, lower, upper, work = paths(key)
    for banned in ("/", "/opt", "/opt/idroid", "/opt/idroid-shared", SHARED, lower):
        if os.path.abspath(guest) == banned:
            raise SystemExit("refusing to overlay image runtime")
    if not os.path.isdir(lower):
        raise SystemExit("overlay lower is missing")
    os.makedirs(guest, mode=0o755, exist_ok=True)
    os.makedirs(upper, mode=0o755, exist_ok=True)
    copy_devicetree(key, guest)
    opts = "lowerdir=%s,upperdir=%s,workdir=%s" % (lower, upper, work)
    if mounted(guest) and mount_matches(guest, guest, lower, upper, work):
        pass
    else:
        # docker stop unmounts this namespace. A matching mount is reused so
        # a restart never clears upper. A different or half-mounted tree is
        # detached, then remounted over the same upper.
        detach(guest)
        clear_work(work)
        run(["mount", "-t", "overlay", "overlay", "-o", opts, guest])
    ensure_marker(guest, lower)
    if not mount_matches(guest, guest, lower, upper, work):
        raise SystemExit("guest root is not a writable overlay")
    probe = os.path.join(SHARED, ".maclaw-lower-write-probe")
    try:
        fd = os.open(probe, os.O_CREAT | os.O_WRONLY, 0o644)
    except OSError:
        return
    os.close(fd)
    raise SystemExit("lowerdir is writable")


def recover_overlay(key):
    mount_writable_overlay(key)


def bridge_listening():
    """True when 6080 is already a listener. Do not treat :16080 as 6080."""
    proc = run(["ss", "-ltn"], check=False)
    text = proc.stdout.decode("utf-8", "replace")
    for line in text.splitlines():
        for field in line.split():
            host, sep, port = field.rpartition(":")
            if sep and port == "6080" and host in ("*", "0.0.0.0", "[::]", "127.0.0.1", "::1", "[::1]"):
                return True
    return False


def start_websockify():
    """Bridge published 6080 to the upstream VNC listener on 5900."""
    if bridge_listening():
        return None
    if not os.path.isfile(os.path.join(NOVNC, "vnc.html")):
        raise SystemExit("noVNC web root is missing")
    log = open(WEBSOCKIFY_LOG, "ab")
    try:
        proc = subprocess.Popen(
            ["websockify", "--web=" + NOVNC, "0.0.0.0:6080", "127.0.0.1:5900"],
            stdin=subprocess.DEVNULL,
            stdout=log,
            stderr=subprocess.STDOUT,
            close_fds=True,
            start_new_session=True,
        )
    finally:
        log.close()
    CHILDREN.append(proc)
    return proc


def close_pipes(proc):
    for stream in (proc.stdin, proc.stdout, proc.stderr):
        if stream is not None:
            try:
                stream.close()
            except OSError:
                pass


def reap(proc, timeout):
    try:
        return proc.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        return None


def stop_group(proc, sig):
    if proc.poll() is not None:
        reap(proc, 0)
        return
    try:
        os.killpg(proc.pid, sig)
    except OSError as exc:
        if exc.errno != errno.ESRCH:
            proc.send_signal(sig)
    reap(proc, 0)


def stop_children(_signum=None, _frame=None):
    for proc in list(CHILDREN):
        stop_group(proc, signal.SIGTERM)
        if reap(proc, STOP_TIMEOUT) is None:
            stop_group(proc, signal.SIGKILL)
            reap(proc, KILL_TIMEOUT)
        close_pipes(proc)
    while True:
        try:
            pid, _ = os.waitpid(-1, os.WNOHANG)
        except OSError:
            break
        if pid == 0:
            break
    raise SystemExit(0)


def spawn(argv):
    proc = subprocess.Popen(
        argv,
        stdin=subprocess.DEVNULL,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        close_fds=True,
        start_new_session=True,
    )
    CHILDREN.append(proc)
    return proc


def supervise(argv):
    if not argv:
        raise SystemExit("missing child command")
    signal.signal(signal.SIGTERM, stop_children)
    signal.signal(signal.SIGINT, stop_children)
    proc = spawn(argv)
    while proc.poll() is None:
        time.sleep(0.2)
    close_pipes(proc)
    return proc.returncode or 0


def prepare(key):
    # Overlay and DeviceTree only. maclaw-macos-entry starts websockify in
    # its own session before exec, so this process can exit without taking
    # the bridge down or swallowing tini's signals.
    mount_writable_overlay(key)
    return 0


def main(argv):
    if len(argv) < 2:
        raise SystemExit("usage: macos_supervisor.py prepare|recover|stop|supervise ...")
    cmd = argv[1]
    if cmd == "prepare":
        return prepare(bot_key())
    if cmd == "recover":
        recover_overlay(bot_key())
        return 0
    if cmd == "stop":
        stop_children()
    if cmd == "supervise":
        return supervise(argv[2:])
    raise SystemExit("unknown command")


if __name__ == "__main__":
    sys.exit(main(sys.argv))
