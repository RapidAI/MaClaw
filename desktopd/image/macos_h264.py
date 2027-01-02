#!/usr/bin/env python3
"""Probe the built-in VNC port and reap its own helper sockets.

The image's vnc_server.py owns the picture. This helper does not encode a
second stream. If it starts a helper, that helper is a new session so
SIGTERM reaches the whole group, then a timeout promotes to SIGKILL.
"""

import errno
import os
import signal
import socket
import subprocess
import sys

HELPERS = []
STOP_TIMEOUT = 5
KILL_TIMEOUT = 2


def port():
    raw = os.environ.get("IDROID_VNC_PORT", "5900")
    try:
        value = int(raw)
    except ValueError:
        return 5900
    if value < 1 or value > 65535:
        return 5900
    return value


def close_pipes(proc):
    for stream in (proc.stdin, proc.stdout, proc.stderr):
        if stream is not None:
            try:
                stream.close()
            except OSError:
                pass


def stop_group(proc, sig):
    if proc.poll() is not None:
        try:
            proc.wait(timeout=0)
        except subprocess.TimeoutExpired:
            pass
        return
    try:
        os.killpg(proc.pid, sig)
    except OSError as exc:
        if exc.errno != errno.ESRCH:
            proc.send_signal(sig)


def stop_helpers(_signum=None, _frame=None):
    for proc in list(HELPERS):
        stop_group(proc, signal.SIGTERM)
        try:
            proc.wait(timeout=STOP_TIMEOUT)
        except subprocess.TimeoutExpired:
            stop_group(proc, signal.SIGKILL)
            try:
                proc.wait(timeout=KILL_TIMEOUT)
            except subprocess.TimeoutExpired:
                pass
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
    HELPERS.append(proc)
    return proc


def main(argv):
    signal.signal(signal.SIGTERM, stop_helpers)
    signal.signal(signal.SIGINT, stop_helpers)
    if len(argv) > 1:
        spawn(argv[1:])
    vnc = port()
    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    sock.settimeout(0.4)
    try:
        ok = sock.connect_ex(("127.0.0.1", vnc)) == 0
    except OSError:
        ok = False
    finally:
        sock.close()
    if not ok:
        print("built-in VNC %s is closed" % vnc, file=sys.stderr)
        return 1
    print("built-in VNC %s is open" % vnc)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
