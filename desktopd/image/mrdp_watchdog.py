"""Watchdog & 5-crash circuit breaker for /usr/bin/maclaw-rdpd inside containers.

Per MRDP/2 v12 §5.1 / §12.2:
- Exponential backoff: 0.2s -> 1.0s -> 5.0s
- 5 abnormal exits within 30 seconds trip the circuit breaker (mrdp_degraded)
  so desktopd smoothly falls back to legacy maclaw-h264/1 and ctl paths.
"""

from collections import deque
import os
import subprocess
import time

BACKOFF_SECONDS = (0.2, 1.0, 5.0)
CRASH_WINDOW_SECONDS = 30.0
MAX_CRASHES_IN_WINDOW = 5
DEFAULT_BINARY = "/maclaw-rdpd"
DEFAULT_PORT = 19100
DEFAULT_XORG_CONF = "/etc/maclaw/xorg-dummy.conf"
DEGRADED_MARKER = "/tmp/mrdp_degraded"


class CircuitBreaker:
    def __init__(self, max_crashes=MAX_CRASHES_IN_WINDOW, window_seconds=CRASH_WINDOW_SECONDS, marker_path=DEGRADED_MARKER):
        self.max_crashes = max_crashes
        self.window_seconds = window_seconds
        self.marker_path = marker_path
        self._crashes = deque()
        self.degraded = False

    def record_crash(self, now=None):
        """Record one abnormal exit. Returns True if circuit breaker is now open."""
        ts = time.monotonic() if now is None else now
        self._crashes.append(ts)
        cutoff = ts - self.window_seconds
        while self._crashes and self._crashes[0] < cutoff:
            self._crashes.popleft()
        if len(self._crashes) >= self.max_crashes:
            self.degraded = True
            if self.marker_path:
                try:
                    with open(self.marker_path, "w", encoding="ascii") as f:
                        f.write("mrdp_degraded\n")
                except OSError:
                    pass
        return self.degraded

    def backoff_delay(self):
        idx = min(max(len(self._crashes) - 1, 0), len(BACKOFF_SECONDS) - 1)
        return BACKOFF_SECONDS[idx]


def binary_available(path=DEFAULT_BINARY):
    return os.path.isfile(path) and os.access(path, os.X_OK)


def build_argv(path=DEFAULT_BINARY, port=DEFAULT_PORT, executor_id=""):
    argv = [path, "-listen", f"0.0.0.0:{int(port)}"]
    if executor_id:
        argv.extend(["-executor-id", str(executor_id)])
    return argv


def xorg_config_path(path=DEFAULT_XORG_CONF):
    """Return the Xorg dummy config path when present, else empty string."""
    if path and os.path.isfile(path) and os.access(path, os.R_OK):
        return path
    return ""


def start_once(path=DEFAULT_BINARY, port=DEFAULT_PORT, executor_id="", env=None):
    """Spawn maclaw-rdpd once if installed; return None on legacy images."""
    if not binary_available(path):
        return None
    return subprocess.Popen(build_argv(path, port, executor_id), env=env)


def run_supervised(
    path=DEFAULT_BINARY,
    port=DEFAULT_PORT,
    executor_id="",
    env=None,
    breaker=None,
    stop_event=None,
    sleep_fn=time.sleep,
    popen_fn=subprocess.Popen,
    available_fn=binary_available,
):
    """Supervise maclaw-rdpd with exponential backoff and a 5-crash breaker.

    Returns True when the circuit breaker tripped (mrdp_degraded), or False
    when stopped cleanly or the binary is absent.
    """
    if not available_fn(path):
        return False
    cb = breaker if breaker is not None else CircuitBreaker()
    argv = build_argv(path, port, executor_id)
    while True:
        if stop_event is not None and stop_event.is_set():
            return False
        if cb.degraded:
            return True
        proc = popen_fn(argv, env=env)
        rc = proc.wait()
        if stop_event is not None and stop_event.is_set():
            return False
        if rc == 0:
            return False
        if cb.record_crash():
            return True
        sleep_fn(cb.backoff_delay())
