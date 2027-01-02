#!/usr/bin/env python3
"""Recover one bot overlay and reap the upstream desktop children.

entrypoint.sh remains PID 1. This helper is exec'd for mount recovery and
for stopping the process tree it starts. It never writes the shared lower
layer and never replaces the image entrypoint.
"""

import errno
import os
import signal
import subprocess
import sys
import time

SHARED = "/opt/idroid-shared/rootfs-base"
STATE = "/var/lib/maclaw/macos/state"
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
    upper = os.path.join(data, "overlay", "upper")
    work = os.path.join(data, "overlay", "work")
    return guest, upper, work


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
    return proc.returncode == 0 and text.startswith("overlay") and ":".join((guest, lower)) in text and upper in text and work in text


def detach(path):
    if not mounted(path):
        return
    if run(["umount", path], check=False).returncode != 0:
        run(["umount", "-l", path])


def rebuild_work(work):
    run(["rm", "-rf", work])
    os.makedirs(work, mode=0o755, exist_ok=True)


def recover_overlay(key):
    guest, upper, work = paths(key)
    for banned in ("/", "/opt", "/opt/idroid", "/opt/idroid-shared", SHARED):
        if os.path.abspath(guest) == banned:
            raise SystemExit("refusing to overlay image runtime")
    if not os.path.isdir(SHARED) or not os.path.isdir(guest):
        raise SystemExit("overlay lower or guest root is missing")
    os.makedirs(upper, mode=0o755, exist_ok=True)
    if mounted(guest) and mount_matches(guest, guest, SHARED, upper, work):
        return
    detach(guest)
    rebuild_work(work)
    opts = "ro,lowerdir=%s:%s,upperdir=%s,workdir=%s" % (guest, SHARED, upper, work)
    run(["mount", "-t", "overlay", "overlay", "-o", opts, guest])
    probe = os.path.join(SHARED, ".maclaw-lower-write-probe")
    try:
        fd = os.open(probe, os.O_CREAT | os.O_WRONLY, 0o644)
    except OSError:
        return
    os.close(fd)
    raise SystemExit("lowerdir is writable")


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


def main(argv):
    if len(argv) < 2:
        raise SystemExit("usage: macos_supervisor.py recover|stop|supervise ...")
    cmd = argv[1]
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
