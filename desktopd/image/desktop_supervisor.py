#!/usr/bin/env python3
"""Start one virtual desktop per user key inside the GUI container.

One user has one master Chrome profile. Each screen clones a working copy
and Chrome opens only that copy. A later ensure for the same key reuses
that desktop. Another user's path cannot open this profile. The file
service answers one screen's CDP address, profile path, gate token, and
display through the screen command. Callers do not add a port to the display.
The file command reads, writes, lists, and returns bytes. The control plane
does not build head, ls, or base64 itself. The command service runs a shell,
a screenshot, a click, and ctl. The control plane does not put bash, xdotool,
or sh on the docker exec line.
"""
import base64
from contextlib import contextmanager
import fcntl
import hashlib
import hmac
import inspect
import io
import json
import math
import os
import posixpath
import re
import secrets
import shlex
import shutil
import signal
import socket
import stat
import struct
import subprocess
import sys
import threading
import time
import zlib
from pathlib import Path
from urllib.parse import parse_qs, quote, urlsplit

ROOT = Path("/desktops")
PROC = Path("/proc")
MAX_RUNNING = 3
DISPLAY_MIN = 20
DISPLAY_MAX = 50
# The VNC gate fronts websockify on the published noVNC port; websockify
# itself only listens on loopback so the raw screen cannot be reached.
VNC_GATE_PORT = 6080
VNC_WEBSOCKIFY_PORT = 6081
# Dedicated internal bridge port for maclaw-rdpd (MRDP/2). Kept clear of
# VNC websockify (6081 + display offset) and CDP/file proxy (19000 + display).
MRDP_PORT = 19100
# Per-bot displays (desktop_mode=isolated). A bot key is the owner's 16-hex
# user key followed by 16 hex of the bot id. Each bot gets its own display
# above DISPLAY_MIN with only Xvfb and xfwm4. Chrome uses a working copy of
# the owner's master profile, not an empty profile under the bot key. The
# owner's two published gates (CDP 19020, noVNC 6080) route a bot's token to
# that bot's display, so no new container port is needed.
BOT_IDLE_SECONDS = 600
BOT_BUSY_SECONDS = 120
BOT_HUMAN_YIELD_SECONDS = 20
MAX_BOTS_RUNNING = 3
# Memory savers for bot browsers (measured: a bot display costs ~70 MB plus
# its Chromium). Merged into the one --disable-features flag.
BOT_BROWSER_FLAGS = [
    "--renderer-process-limit=2",
    "--disable-site-isolation-trials",
    "--process-per-site",
    "--disable-component-update",
    "--js-flags=--max-old-space-size=512",
    "--disk-cache-size=67108864",
]
BOT_DISABLE_FEATURES = ["IsolateOrigins", "site-per-process", "Translate", "OptimizationHints", "MediaRouter", "BackForwardCache"]


def env_int(name, default):
    try:
        value = int(os.environ.get(name, "").strip())
    except ValueError:
        return default
    return value if value > 0 else default


def owner_key():
    owner = os.environ.get("MACLAW_DESKTOP_KEY", "").strip()
    return owner if valid_key(owner) and len(owner) == 16 else ""


def is_bot_key(key, owner=None):
    """A bot display key of this container's owner: owner key + 16 hex."""
    owner = owner_key() if owner is None else owner
    return bool(owner) and valid_key(key) and len(key) == 32 and key.startswith(owner)


def vnc_ws_port(display):
    return VNC_WEBSOCKIFY_PORT + (int(display) - DISPLAY_MIN)


def vnc_rfb_port(display):
    return 5900 + (int(display) - DISPLAY_MIN)
# A fixed screen size keeps agent click coordinates and screenshots stable;
# noVNC scales it for people. MACLAW_DESKTOP_GEOMETRY overrides it per image
# or container (WIDTHxHEIGHT or WIDTHxHEIGHTxDEPTH). Images built from
# Dockerfile.v2 set it to 1280x800 (smaller screenshots for models); this
# fallback stays 1440x900 so containers created from an older image keep
# their screen size when they get a newer supervisor.
DEFAULT_DESKTOP_GEOMETRY = "1440x900x24"


def desktop_geometry():
    value = os.environ.get("MACLAW_DESKTOP_GEOMETRY", "").strip().lower()
    parts = value.split("x")
    if len(parts) == 2:
        parts.append("24")
    if len(parts) != 3 or not all(part.isdigit() for part in parts):
        return DEFAULT_DESKTOP_GEOMETRY
    width, height, depth = (int(part) for part in parts)
    if not (640 <= width <= 3840 and 480 <= height <= 2160 and depth in (16, 24)):
        return DEFAULT_DESKTOP_GEOMETRY
    return "%dx%dx%d" % (width, height, depth)


OFFICE_COMPAT_MARKER = "maclaw-cjk-compat"
# First family is the preferred substitute. Later names are only used when
# that face is not installed. Serif names stay on Noto Serif; sans names stay
# on Noto Sans. Latin faces stay on Liberation and are not pulled into CJK.
OFFICE_FONT_FALLBACKS = (
    ("SimSun", ("Noto Serif CJK SC", "Noto Sans CJK SC")),
    ("NSimSun", ("Noto Serif CJK SC", "Noto Sans CJK SC")),
    ("宋体", ("Noto Serif CJK SC", "Noto Sans CJK SC")),
    ("新宋体", ("Noto Serif CJK SC", "Noto Sans CJK SC")),
    ("KaiTi", ("Noto Serif CJK SC", "Noto Sans CJK SC")),
    ("楷体", ("Noto Serif CJK SC", "Noto Sans CJK SC")),
    ("FangSong", ("Noto Serif CJK SC", "Noto Sans CJK SC")),
    ("仿宋", ("Noto Serif CJK SC", "Noto Sans CJK SC")),
    ("SimHei", ("Noto Sans CJK SC", "Noto Serif CJK SC")),
    ("黑体", ("Noto Sans CJK SC", "Noto Serif CJK SC")),
    ("Microsoft YaHei", ("Noto Sans CJK SC", "Noto Serif CJK SC")),
    ("微软雅黑", ("Noto Sans CJK SC", "Noto Serif CJK SC")),
    ("Microsoft YaHei UI", ("Noto Sans CJK SC", "Noto Serif CJK SC")),
    ("DengXian", ("Noto Sans CJK SC", "Noto Serif CJK SC")),
    ("等线", ("Noto Sans CJK SC", "Noto Serif CJK SC")),
    ("Calibri", ("Liberation Sans",)),
    ("Calibri Light", ("Liberation Sans",)),
    ("Cambria", ("Liberation Serif",)),
    ("Cambria Math", ("Liberation Serif",)),
    ("Segoe UI", ("Liberation Sans",)),
    ("Arial", ("Liberation Sans",)),
    ("Times New Roman", ("Liberation Serif",)),
    ("Courier New", ("Liberation Mono",)),
)


def _xml_text(value):
    return (
        str(value)
        .replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace('"', "&quot;")
    )


def office_font_snippet():
    """One LibreOffice substitution node per missing face.

    SubstFonts is searched first to last (VCL.xcs). A user node on the same
    path is left alone: this only fills a face that is not already listed.
    """
    parts = []
    for name, fonts in OFFICE_FONT_FALLBACKS:
        parts.append(
            '<item oor:path="/org.openoffice.VCL/FontSubstitutions/zh-CN/%s">'
            '<prop oor:name="SubstFonts" oor:op="fuse"><value>%s</value></prop>'
            "</item>" % (_xml_text(name), _xml_text(";".join(fonts)))
        )
    parts.append(
        '<item oor:path="/org.openoffice.Office.Common/I18N/CTL">'
        '<prop oor:name="CJKGrid" oor:op="fuse"><value>true</value></prop></item>'
        '<item oor:path="/org.openoffice.Office.Common/I18N/CJK">'
        '<prop oor:name="AsianTypography" oor:op="fuse"><value>true</value></prop></item>'
    )
    return "".join(parts)


def office_compat_body(body):
    """Replace only this supervisor's block. A user's own items stay.

    A missing or unclosed document is not spliced. That would make the file
    invalid XML, so the block is written as a new document and the old text
    is left untouched. Repeating the call with the same snippet is a no-op.
    """
    snippet = office_font_snippet()
    block = "<!-- %s -->%s<!-- /%s -->" % (OFFICE_COMPAT_MARKER, snippet, OFFICE_COMPAT_MARKER)
    text = body if isinstance(body, str) else ""
    start = text.find("<!-- %s -->" % OFFICE_COMPAT_MARKER)
    end = text.find("<!-- /%s -->" % OFFICE_COMPAT_MARKER)
    if start >= 0 and end > start:
        end += len("<!-- /%s -->" % OFFICE_COMPAT_MARKER)
        if text[start:end] == block:
            return text, False
        return text[:start] + block + text[end:], True
    close = text.rfind("</oor:items>")
    if close < 0 or "<oor:items" not in text[:close]:
        return (
            '<?xml version="1.0" encoding="UTF-8"?>\n'
            '<oor:items xmlns:oor="http://openoffice.org/2001/registry" '
            'xmlns:xs="http://www.w3.org/2001/XMLSchema">'
            + block + "</oor:items>\n"
        ), True
    return text[:close] + block + text[close:], True


def ensure_office_compat():
    """Chinese font fallback and line-breaking for LibreOffice.

    An old container keeps the supervisor that was copied in at start, so a
    font or office tweak that only lives in the image never reaches a desktop
    that was already running. /etc/fonts/local.conf is not rewritten here.
    This only fills faces the user has not already substituted, and only when
    soffice is installed. A second call with the same mapping does not write.
    """
    if shutil.which("soffice") is None and shutil.which("libreoffice") is None:
        return
    try:
        root = Path("/home/desktop/.config/libreoffice/4/user")
        root.mkdir(parents=True, mode=0o700, exist_ok=True)
        registrymodifications = root / "registrymodifications.xcu"
        current = registrymodifications.read_text(encoding="utf-8") if registrymodifications.exists() else ""
        body, changed = office_compat_body(current)
        if changed:
            registrymodifications.write_text(body, encoding="utf-8")
        os.chmod(registrymodifications, 0o600)
    except OSError:
        pass


def ensure_atspi():
    """Start the AT-SPI registry the agent reads, once per container.

    XFCE no longer sets NO_AT_BRIDGE, but nothing launches the registry, so the
    first a11y read pays for a cold start and sometimes finds no bus. The dock
    keeps its own NO_AT_BRIDGE=1 and is not part of this tree. A container
    without the launcher (an older image) is left as it is.
    """
    if os.environ.get("MACLAW_NO_ATSPI") == "1":
        return 0
    if shutil.which("at-spi-bus-launcher") is None:
        return 0
    for entry in PROC.iterdir() if PROC.is_dir() else []:
        if not entry.name.isdigit():
            continue
        argv = proc_argv(int(entry.name))
        if argv and os.path.basename(argv[0]) == "at-spi-bus-launcher":
            return int(entry.name)
    env = os.environ.copy()
    env.pop("NO_AT_BRIDGE", None)
    env.setdefault("GTK_MODULES", "gail:atk-bridge")
    log = None
    try:
        log = open("/tmp/maclaw-atspi.log", "ab")
    except OSError:
        log = subprocess.DEVNULL
    try:
        proc = spawn(["at-spi-bus-launcher"], env, log)
        return proc.pid
    finally:
        if log not in (None, subprocess.DEVNULL):
            try:
                log.close()
            except OSError:
                pass


def audio_runtime(display):
    """PulseAudio runtime for one display. Missing pulseaudio yields no paths.

    Each display gets its own runtime directory. A shared /run/maclaw/audio
    makes every daemon see the same native socket, pid file and cookie, so
    the second display attaches to the first daemon instead of starting one.
    """
    if os.environ.get("MACLAW_NO_AUDIO") == "1" or shutil.which("pulseaudio") is None:
        return None
    try:
        display = int(display)
    except (TypeError, ValueError):
        return None
    runtime = Path("/run/maclaw/audio") / str(display)
    try:
        runtime.mkdir(mode=0o700, parents=True, exist_ok=True)
    except OSError:
        return None
    return runtime, runtime / "native"


def audio_pulse_env(display):
    """Environment that pins PulseAudio commands to this display's daemon."""
    located = audio_runtime(display)
    if located is None:
        return {}
    runtime, _sock = located
    env = os.environ.copy()
    env["DISPLAY"] = ":%d" % int(display)
    env["XDG_RUNTIME_DIR"] = str(runtime)
    env["PULSE_RUNTIME_PATH"] = str(runtime)
    env["PULSE_STATE_PATH"] = str(runtime)
    return env


def ensure_audio(display):
    """One virtual sound card for this display, shared by every container user.

    The stream is published on the display's own loopback socket and reaches the
    browser only inside the token-checked noVNC channel (see start_vnc). No new
    listening port is opened. Containers without pulseaudio keep working.
    The daemon pid is recorded so stop_desktop_audio can exit it instead of
    leaving a daemonized pulseaudio after the screen is gone.
    """
    located = audio_runtime(display)
    if located is None:
        return ""
    runtime, sock = located
    env = audio_pulse_env(display)
    pid_file = runtime / "pulse.pid"
    # A failed start must not spawn another --disallow-exit daemon on every
    # later call. The socket is the only sign the daemon is actually up.
    if not sock.exists() and not pid_file.exists():
        log = None
        try:
            log = open("/tmp/maclaw-audio-%d.log" % display, "ab")
        except OSError:
            log = subprocess.DEVNULL
        try:
            # --daemonize forks; the launcher pid exits immediately. Record the
            # pid pulseaudio itself writes, otherwise stop kills a dead launcher
            # and the real daemon keeps the sink after the screen is gone.
            proc = spawn(["pulseaudio", "--daemonize=yes", "--exit-idle-time=-1", "--disallow-exit",
                          "-n", "--load=module-native-protocol-unix", "socket=%s" % sock,
                          "--load=module-null-sink", "sink_name=maclaw", "sink_properties=device.description=MaClaw",
                          "--use-pid-file=yes", "--pid-file=%s" % pid_file], env, log)
            try:
                proc.wait(timeout=3)
            except (OSError, subprocess.TimeoutExpired):
                pass
        finally:
            if log not in (None, subprocess.DEVNULL):
                try:
                    log.close()
                except OSError:
                    pass
        for _ in range(20):
            if sock.exists():
                break
            time.sleep(0.1)
        # The launcher pid is already gone. Writing it would make the next call
        # skip a retry and would make stop signal a process that is not the daemon.
        if not sock.exists():
            try:
                pid_file.unlink()
            except OSError:
                pass
    if not sock.exists():
        return ""
    return "unix:%s" % sock


def audio_env(display):
    """Environment entries that point players at this display's sound card."""
    server = ensure_audio(display)
    if not server:
        return {}
    return {"PULSE_SERVER": server, "PULSE_SINK": "maclaw"}


# ffmpeg children started by serve_audio. The gate thread that owns a
# connection is the one that waits on its child; stop_desktop also signals
# every child of a display so an idle screen does not keep capturing audio.
_audio_forwarders = {}
_audio_forwarders_lock = threading.Lock()


def register_audio_forwarder(display, proc):
    with _audio_forwarders_lock:
        _audio_forwarders.setdefault(int(display), []).append(proc)


def unregister_audio_forwarder(display, proc):
    with _audio_forwarders_lock:
        procs = _audio_forwarders.get(int(display))
        if not procs:
            return
        _audio_forwarders[int(display)] = [item for item in procs if item is not proc]
        if not _audio_forwarders[int(display)]:
            _audio_forwarders.pop(int(display), None)


def stop_audio_forwarders(display):
    """Terminate every ffmpeg reading this display, then wait so they do not linger as zombies."""
    with _audio_forwarders_lock:
        procs = list(_audio_forwarders.pop(int(display), []))
    for proc in procs:
        try:
            proc.terminate()
        except OSError:
            pass
    for proc in procs:
        try:
            proc.wait(timeout=2)
        except subprocess.TimeoutExpired:
            try:
                proc.kill()
            except OSError:
                pass
            try:
                proc.wait(timeout=1)
            except (subprocess.TimeoutExpired, OSError):
                pass
        except OSError:
            pass


def stop_desktop_audio(display):
    """Stop this display's PulseAudio daemon and its virtual sink.

    The daemon was started with --disallow-exit, so unloading the sink is not
    enough: the process itself has to be signaled. A missing daemon, or a
    container without pulseaudio, is not an error.
    """
    try:
        display = int(display)
    except (TypeError, ValueError):
        return
    stop_audio_forwarders(display)
    located = audio_runtime(display)
    if located is None:
        return
    runtime, sock = located
    pid_file = runtime / "pulse.pid"
    pid = 0
    try:
        pid = int(pid_file.read_text(encoding="utf-8").strip() or "0")
    except (OSError, ValueError):
        pid = 0
    if pid > 0:
        kill_pid(pid)
    for path in (sock, pid_file):
        try:
            path.unlink()
        except OSError:
            pass


def session_argv():
    """The window session for the display.

    maclaw-gui:2 ships XFCE, which people can actually use (panel, file
    manager, terminal, input method). maclaw-gui:1 only has fluxbox, so the
    same supervisor keeps working there.
    """
    if shutil.which("startxfce4") and shutil.which("dbus-launch"):
        return ["dbus-launch", "--exit-with-session", "startxfce4"]
    return ["fluxbox"]


def clear_stale_display(display):
    """Remove the X lock and socket a killed Xvfb left behind.

    docker stop ends the container with SIGKILL for everything but pid 1, so
    Xvfb never removes /tmp/.X<n>-lock. The container keeps its /tmp, and on
    the next start Xvfb refuses the display ("Server is already active") while
    the stale socket makes the display look ready. Only a lock whose pid is
    not a running Xvfb is removed.
    """
    lock = Path("/tmp/.X%d-lock" % display)
    try:
        pid = int(lock.read_text(encoding="ascii").strip())
    except (OSError, ValueError):
        pid = 0
    if pid > 0:
        try:
            comm = (PROC / str(pid) / "comm").read_text(encoding="utf-8").strip()
        except OSError:
            comm = ""
        if comm == "Xvfb":
            return
    for path in (lock, Path("/tmp/.X11-unix/X%d" % display)):
        try:
            path.unlink()
        except OSError:
            pass


def start_session_bus(env, log, display):
    """Start a D-Bus session bus for one desktop.

    Returns (address, pid), or ("", 0) when no bus could be started; the
    caller then falls back to dbus-launch, which gives XFCE a bus of its own.
    The bus listens on a fixed socket per display, so its address is known
    without reading it back from the daemon.
    """
    if not shutil.which("dbus-daemon"):
        return "", 0
    socket_path = Path("/tmp/.maclaw-dbus-%d" % display)
    try:
        socket_path.unlink()
    except OSError:
        pass
    address = "unix:path=%s" % socket_path
    try:
        bus = spawn(["dbus-daemon", "--session", "--nofork", "--nopidfile", "--address=" + address], env, log)
    except OSError:
        return "", 0
    for _ in range(40):
        if socket_path.exists():
            return address, bus.pid
        if bus.poll() is not None:
            return "", 0
        time.sleep(0.25)
    try:
        bus.kill()
    except OSError:
        pass
    return "", 0


# apt inside the desktop. Images built on a Tencent Cloud host carried that
# cloud's intranet mirror (mirrors.tencentyun.com) in debian.sources, and
# desktopd's egress proxy (HTTP(S)_PROXY) sends root's apt abroad, where that
# mirror does not exist: "502 Bad Gateway [IP: 172.17.0.1 18083]". The
# supervisor picks a public mirror and the route to it (direct or through the
# proxy) by measuring both, writes debian.sources and an apt proxy file, and
# keeps the proxy variables across sudo. MACLAW_APT_MIRROR overrides it:
#   unset/"auto"  measure deb.debian.org and mirrors.tencent.com, use the faster
#   "off"         leave the apt sources alone (the proxy file is still written)
#   a mirror      "mirrors.ustc.edu.cn", "https://mirror.example/" (one is
#                 used as is; several, comma separated, are measured)
APT_SOURCES = "etc/apt/sources.list.d/debian.sources"
APT_PROXY_CONF = "etc/apt/apt.conf.d/90maclaw-proxy"
APT_STATE = "var/lib/maclaw/apt-mirror.json"
APT_SUDOERS = "etc/sudoers.d/maclaw-proxy-env"
APT_MARKER = "# maclaw-apt-mirror:"
APT_DEFAULT_MIRROR = "http://deb.debian.org"
APT_AUTO_MIRRORS = (APT_DEFAULT_MIRROR, "https://mirrors.tencent.com")
# debian.sources pointing only at these hosts is a stock file the supervisor
# may rewrite; any other mirror in it was chosen by a person and stays.
APT_STOCK_HOSTS = frozenset((
    "deb.debian.org", "security.debian.org", "mirrors.tencentyun.com",
    "mirrors.tencent.com", "mirrors.cloud.tencent.com",
))
APT_RECHECK_SECONDS = 24 * 3600
APT_PROBE_TIMEOUT = 6.0
APT_CONFIG_VERSION = 1
PROXY_ENV_NAMES = ("http_proxy", "https_proxy", "no_proxy", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY")
SUDOERS_PROXY_ENV = (
    "# Written by /desktop_supervisor.py: sudo keeps the desktop's egress proxy.\n"
    'Defaults env_keep += "%s"\n' % " ".join(PROXY_ENV_NAMES)
)


def apt_write_file(path, text, mode):
    """Atomically write text unless the file already holds it."""
    path = Path(path)
    try:
        if path.exists() and path.read_text(encoding="utf-8") == text:
            if (path.stat().st_mode & 0o777) != mode:
                os.chmod(str(path), mode)
            return False
        path.parent.mkdir(parents=True, exist_ok=True)
        temporary = path.with_name("." + path.name + ".tmp")
        temporary.write_text(text, encoding="utf-8")
        os.chmod(str(temporary), mode)
        os.replace(str(temporary), str(path))
        return True
    except OSError:
        return False


def container_proxy(env=None):
    """The proxy URL apt should use, from the container environment, or ""."""
    env = os.environ if env is None else env
    for name in ("http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY"):
        value = (env.get(name) or "").strip()
        if not value:
            continue
        parsed = urlsplit(value)
        if parsed.scheme in ("http", "https") and parsed.hostname and not re.search(r'[\s";\\]', value):
            return value
        return ""
    return ""


def normalize_apt_mirror(raw):
    """"mirrors.ustc.edu.cn" / "https://x/debian/" -> "scheme://host[/path]", or ""."""
    value = raw.strip().rstrip("/")
    if not value:
        return ""
    if "://" not in value:
        value = "http://" + value
    parsed = urlsplit(value)
    path = parsed.path.rstrip("/")
    if path.endswith("/debian"):
        path = path[: -len("/debian")]
    if parsed.scheme not in ("http", "https") or not parsed.hostname or parsed.query or parsed.fragment:
        return ""
    if not re.fullmatch(r"[A-Za-z0-9.-]+(:[0-9]{1,5})?", parsed.netloc) or not re.fullmatch(r"[A-Za-z0-9._~/-]*", path):
        return ""
    return "%s://%s%s" % (parsed.scheme, parsed.netloc.lower(), path)


def apt_mirror_setting(env=None):
    """("off", []), ("auto", candidates) or ("fixed", [mirror]) from MACLAW_APT_MIRROR."""
    env = os.environ if env is None else env
    raw = (env.get("MACLAW_APT_MIRROR") or "").strip()
    if raw.lower() in ("off", "keep", "none", "no", "false", "0"):
        return "off", []
    if raw.lower() in ("", "auto"):
        return "auto", list(APT_AUTO_MIRRORS)
    mirrors = []
    for item in re.split(r"[\s,]+", raw):
        mirror = normalize_apt_mirror(item)
        if mirror and mirror not in mirrors:
            mirrors.append(mirror)
    if not mirrors:
        return "auto", list(APT_AUTO_MIRRORS)
    return ("fixed" if len(mirrors) == 1 else "auto"), mirrors


def debian_codename(root=Path("/")):
    try:
        for line in (Path(root) / "etc/os-release").read_text(encoding="utf-8").splitlines():
            if line.startswith("VERSION_CODENAME="):
                name = line.split("=", 1)[1].strip().strip('"')
                if re.fullmatch(r"[a-z]+", name):
                    return name
    except OSError:
        pass
    return "bookworm"


def apt_sources_text(mirror, codename):
    return (
        "%s %s\n"
        "# Written by /desktop_supervisor.py. Set MACLAW_APT_MIRROR=off on the\n"
        "# container to keep your own sources; edits to this file are replaced.\n"
        "Types: deb\n"
        "URIs: %s/debian\n"
        "Suites: %s %s-updates\n"
        "Components: main\n"
        "Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg\n"
        "\n"
        "Types: deb\n"
        "URIs: %s/debian-security\n"
        "Suites: %s-security\n"
        "Components: main\n"
        "Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg\n"
    ) % (APT_MARKER, mirror, mirror, codename, codename, mirror, codename)


def apt_sources_replaceable(text):
    """True for our own file or Debian's/Tencent's stock one, False for a person's."""
    if text is None or APT_MARKER in text:
        return True
    hosts = set()
    for line in text.splitlines():
        line = line.strip()
        if line.startswith("#") or not line:
            continue
        if line.lower().startswith("uris:"):
            urls = line.split(":", 1)[1].split()
        elif line.startswith(("deb ", "deb-src ")):
            urls = [word for word in line.split()[1:] if "://" in word][:1]
        else:
            continue
        for url in urls:
            hosts.add((urlsplit(url).hostname or "").lower())
    return bool(hosts) and hosts <= APT_STOCK_HOSTS


def apt_proxy_text(proxy, direct_mirror=""):
    """apt.conf: every repository through the proxy, the chosen mirror maybe direct.

    Root's apt reads HTTP(S)_PROXY from the environment, but sudo drops it and
    so do services. The file gives apt one route however it is started.
    """
    lines = [
        "// Written by /desktop_supervisor.py from the container's proxy environment.",
        'Acquire::http::Proxy "%s";' % proxy,
        'Acquire::https::Proxy "%s";' % proxy,
    ]
    host = (urlsplit(direct_mirror).hostname or "") if direct_mirror else ""
    if host:
        lines.append('Acquire::http::Proxy::%s "DIRECT";' % host)
        lines.append('Acquire::https::Proxy::%s "DIRECT";' % host)
    return "\n".join(lines) + "\n"


def probe_apt_mirror(mirror, codename, proxy, timeout=APT_PROBE_TIMEOUT):
    """Seconds to fetch the mirror's InRelease (direct, or through proxy), or None."""
    import urllib.request

    handler = urllib.request.ProxyHandler({"http": proxy, "https": proxy} if proxy else {})
    opener = urllib.request.build_opener(handler)
    url = "%s/debian/dists/%s/InRelease" % (mirror, codename)
    started = time.monotonic()
    try:
        with opener.open(urllib.request.Request(url, headers={"User-Agent": "maclaw-apt-probe"}), timeout=timeout) as response:
            if response.status != 200:
                return None
            body = response.read(4 << 20)
    except Exception:
        return None
    if b"Origin: Debian" not in body:
        return None
    return round(time.monotonic() - started, 3)


def choose_apt_route(mirrors, codename, proxy, probe=None):
    """(mirror, through_proxy, results): the fastest working mirror and route."""
    probe = probe or probe_apt_mirror
    routes = [(mirror, False) for mirror in mirrors]
    if proxy:
        routes += [(mirror, True) for mirror in mirrors]
    results = {}

    def run(route):
        results[route] = probe(route[0], codename, proxy if route[1] else "")

    threads = [threading.Thread(target=run, args=(route,), daemon=True) for route in routes]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join(APT_PROBE_TIMEOUT + 2)
    working = [(results[route], index, route) for index, route in enumerate(routes) if results.get(route) is not None]
    report = {"%s %s" % (mirror, "proxy" if via else "direct"): results.get((mirror, via)) for mirror, via in routes}
    if not working:
        return mirrors[0], bool(proxy), report
    _, _, (mirror, via) = min(working)
    return mirror, via, report


def apt_fingerprint(env, root=Path("/")):
    setting = apt_mirror_setting(env)
    raw = json.dumps([APT_CONFIG_VERSION, setting, container_proxy(env), debian_codename(root)])
    return hashlib.sha256(raw.encode()).hexdigest()[:16]


def read_apt_state(root=Path("/")):
    try:
        state = json.loads((Path(root) / APT_STATE).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    return state if isinstance(state, dict) else {}


def apt_config_current(root=Path("/"), env=None, now=None):
    env = os.environ if env is None else env
    now = time.time() if now is None else now
    state = read_apt_state(root)
    if state.get("fingerprint") != apt_fingerprint(env, root):
        return False
    if now - float(state.get("checked_at") or 0) > APT_RECHECK_SECONDS:
        return False
    if state.get("mirror"):
        try:
            text = (Path(root) / APT_SOURCES).read_text(encoding="utf-8")
        except OSError:
            return False
        return text == apt_sources_text(state["mirror"], debian_codename(root))
    return True


def write_sudoers_proxy_env(root=Path("/")):
    """sudo keeps HTTP(S)_PROXY (sudo's env_reset drops them otherwise)."""
    root = Path(root)
    target = root / APT_SUDOERS
    if not target.parent.is_dir():
        return False
    try:
        if target.exists() and target.read_text(encoding="utf-8") == SUDOERS_PROXY_ENV:
            return False
    except OSError:
        return False
    temporary = target.with_name(".maclaw-proxy-env.tmp")
    try:
        temporary.write_text(SUDOERS_PROXY_ENV, encoding="utf-8")
        os.chmod(str(temporary), 0o440)
        visudo = shutil.which("visudo")
        if visudo and str(root) == "/":
            # A broken sudoers.d file breaks every sudo; never install one.
            checked = subprocess.run([visudo, "-cqf", str(temporary)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=10)
            if checked.returncode != 0:
                temporary.unlink()
                return False
        os.replace(str(temporary), str(target))
        return True
    except (OSError, subprocess.SubprocessError):
        try:
            temporary.unlink()
        except OSError:
            pass
        return False


def configure_apt(root=Path("/"), env=None, probe=None, now=None, default_only=False):
    """Point apt at a reachable public mirror and give it the container's proxy.

    Idempotent. default_only (image build) writes deb.debian.org without
    measuring anything and records no decision, so the first desktop start
    measures from wherever the container runs.
    """
    root = Path(root)
    env = os.environ if env is None else env
    now = time.time() if now is None else now
    codename = debian_codename(root)
    proxy = container_proxy(env)
    mode, mirrors = apt_mirror_setting(env)
    sources = root / APT_SOURCES
    try:
        current = sources.read_text(encoding="utf-8") if sources.exists() else None
    except OSError:
        current = ""
    result = {"mode": mode, "proxy": bool(proxy), "mirror": "", "via_proxy": bool(proxy)}
    write_sudoers_proxy_env(root)
    if default_only:
        if mode != "off" and apt_sources_replaceable(current):
            apt_write_file(sources, apt_sources_text(mirrors[0] if mode == "fixed" else APT_DEFAULT_MIRROR, codename), 0o644)
        return result
    replace = mode == "fixed" or (mode == "auto" and apt_sources_replaceable(current))
    if replace:
        if len(mirrors) == 1 and not proxy:
            mirror, via, report = mirrors[0], False, {}
        else:
            mirror, via, report = choose_apt_route(mirrors, codename, proxy, probe)
        apt_write_file(sources, apt_sources_text(mirror, codename), 0o644)
        result.update(mirror=mirror, via_proxy=bool(proxy) and via, probes=report)
    proxy_conf = root / APT_PROXY_CONF
    if proxy:
        direct = result["mirror"] if result["mirror"] and not result["via_proxy"] else ""
        apt_write_file(proxy_conf, apt_proxy_text(proxy, direct), 0o600 if urlsplit(proxy).username else 0o644)
    else:
        try:
            proxy_conf.unlink()
        except OSError:
            pass
    state = dict(result, fingerprint=apt_fingerprint(env, root), checked_at=int(now))
    apt_write_file(root / APT_STATE, json.dumps(state, sort_keys=True) + "\n", 0o644)
    return result


def configure_apt_locked():
    """configure_apt() for the CLI; a second run while one measures does nothing."""
    lock_path = Path("/run/maclaw-apt-mirror.lock")
    try:
        lock_file = open(lock_path, "a", encoding="utf-8")
    except OSError:
        lock_file = None
    try:
        if lock_file is not None:
            try:
                fcntl.flock(lock_file, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except OSError:
                return {"skipped": "another apt-mirror run is measuring"}
        return configure_apt()
    finally:
        if lock_file is not None:
            lock_file.close()


def ensure_apt_config():
    """Called by ensure(): measure in the background when the decision is stale.

    Measuring takes a few seconds; the desktop does not wait for it.
    """
    try:
        if apt_config_current():
            return
        log = open("/var/log/maclaw-apt-mirror.log", "ab")
        try:
            spawn([sys.executable, os.path.abspath(__file__), "apt-mirror"], os.environ.copy(), log)
        finally:
            log.close()
    except OSError as exc:
        print("apt mirror check skipped: %s" % exc, file=sys.stderr)


def main(argv):
    if len(argv) in (2, 3) and argv[1] == "apt-mirror":
        if len(argv) == 3 and argv[2] != "--default":
            print("usage: desktop_supervisor.py apt-mirror [--default]", file=sys.stderr)
            return 2
        if len(argv) == 3:
            print(json.dumps(configure_apt(default_only=True), sort_keys=True))
        else:
            print(json.dumps(configure_apt_locked(), sort_keys=True))
        return 0
    if len(argv) >= 2 and argv[1] == "browser":
        return open_shared_browser(argv[2:])
    if len(argv) == 3 and argv[1] == "ctl":
        return run_ctl(argv[2])
    if len(argv) == 2 and argv[1] == "windows":
        # Pinned dock item. Lists open windows and switches, minimizes or
        # closes the one the person picks. Does not start xfce4-panel.
        return dock_window_switcher()
    if len(argv) == 2 and argv[1] == "apps":
        # Leftmost dock item. Opens a layered start menu above that icon.
        # Does not start xfce4-panel or xfdesktop, and does not open an icon grid.
        return dock_start_menu()
    if len(argv) == 3 and argv[1] == "restore-login":
        if not valid_key(argv[2]):
            return 2
        return run_restore_login(argv[2])
    if len(argv) == 3 and argv[1] == "a11y":
        return run_a11y(argv[2])
    if len(argv) == 3 and argv[1] == "external-dialog":
        print(json.dumps({"ok": True, "visible": external_protocol_dialog_visible(int(argv[2]))}))
        return 0
    if len(argv) == 2 and argv[1] == "install-browser":
        install_browser_integration()
        return 0
    if len(argv) == 5 and argv[1] == "gate":
        return serve_gate(int(argv[2]), int(argv[3]), argv[4])
    if len(argv) in (2, 3) and argv[1] == "tidy-tabs":
        print(json.dumps(tidy_tabs(argv[2] if len(argv) == 3 else os.environ.get("DISPLAY", ""))))
        return 0
    if len(argv) == 3 and argv[1] == "loginsync":
        if not valid_key(argv[2]) or len(argv[2]) != 16:
            return 2
        return run_loginsync(argv[2])
    if len(argv) == 4 and argv[1] == "watch":
        return watch_vnc(argv[2], int(argv[3]))
    if len(argv) == 3 and argv[1] == "flush":
        key = argv[2]
        if not valid_key(key):
            print("invalid user key", file=sys.stderr)
            return 2
        if owner_key() and key != owner_key() and not is_bot_key(key):
            print("desktop data belongs to another user", file=sys.stderr)
            return 2
        return flush_browser(key)
    if len(argv) == 3 and argv[1] == "idle":
        key = argv[2]
        if not valid_key(key):
            print("invalid user key", file=sys.stderr)
            return 2
        return print_idle(key)
    if len(argv) == 3 and argv[1] == "display":
        key = argv[2]
        if not valid_key(key):
            print("invalid user key", file=sys.stderr)
            return 2
        entry = (load_registry().get("users", {}) or {}).get(key) or {}
        if not entry.get("display"):
            print("desktop was never opened", file=sys.stderr)
            return 1
        print(json.dumps({"display": ":%d" % int(entry["display"]), "running": desktop_running(key)}))
        return 0
    if len(argv) == 2 and argv[1] == "bots-busy":
        print(json.dumps({"busy": [key for key in running_bot_keys() if bot_busy(key)]}))
        return 0
    if len(argv) == 2 and argv[1] == "reclaim-bot":
        print(json.dumps(reclaim_idle_bot(), sort_keys=True))
        return 0
    if len(argv) == 3 and argv[1] == "stop":
        key = argv[2]
        if not valid_key(key):
            print("invalid user key", file=sys.stderr)
            return 2
        if owner_key() and key != owner_key() and not is_bot_key(key):
            print("desktop data belongs to another user", file=sys.stderr)
            return 2
        stop_desktop(key)
        return 0
    if len(argv) == 3 and argv[1] == "release-bot":
        key = argv[2]
        if not valid_key(key) or not is_bot_key(key):
            print("invalid bot key", file=sys.stderr)
            return 2
        result = release_bot(key)
        print(json.dumps(result))
        return 3 if result.get("busy") else 0
    if len(argv) == 3 and argv[1] == "prune-bots":
        keep = set() if argv[2] == "-" else {k for k in argv[2].split(",") if valid_key(k)}
        print(json.dumps({"released": prune_bots(keep)}))
        return 0
    if len(argv) == 3 and argv[1] == "screen":
        key = argv[2]
        if not valid_key(key):
            print("invalid user key", file=sys.stderr)
            return 2
        if owner_key() and key != owner_key() and not is_bot_key(key):
            print("desktop data belongs to another user", file=sys.stderr)
            return 2
        record = screen_record(key)
        if not record:
            print("desktop was never opened", file=sys.stderr)
            return 1
        print(json.dumps(record, sort_keys=True))
        return 0
    if len(argv) >= 2 and argv[1] == "file":
        return run_file(argv)
    if len(argv) >= 2 and argv[1] == "command":
        return run_command(argv)
    if len(argv) == 3 and argv[1] == "sentinel":
        print(json.dumps(read_sentinel(argv[2])))
        return 0
    if len(argv) == 2 and argv[1] == "boot":
        print(json.dumps(boot_restore(), sort_keys=True))
        return 0
    if len(argv) == 4 and argv[1] == "bot-proxy":
        key = argv[2]
        if not valid_key(key):
            print("invalid user key", file=sys.stderr)
            return 2
        if not is_bot_key(key):
            print("invalid bot key", file=sys.stderr)
            return 2
        with desktop_lock():
            result = set_bot_proxy(key, argv[3])
        print(json.dumps(result))
        return 0
    if len(argv) not in (3, 4) or argv[1] != "ensure":
        print("usage: desktop_supervisor.py ensure <user-key> [proxy-url]", file=sys.stderr)
        return 2
    key = argv[2]
    if not valid_key(key):
        print("invalid user key", file=sys.stderr)
        return 2
    owner = os.environ.get("MACLAW_DESKTOP_KEY", "").strip()
    if owner and key != owner and not is_bot_key(key):
        print("desktop data belongs to another user", file=sys.stderr)
        return 2
    proxy = argv[3].strip() if len(argv) == 4 else ""
    with desktop_lock():
        result = ensure(key, proxy)
    print(json.dumps(result))
    return 0


def boot_restore():
    """Bring the screens back after the container (re)starts.

    pid 1 runs this on every container start and desktopd runs it when it sees
    a desktop container start, so a docker restart or host reboot brings the
    owner's :20 (Chrome, gates, loginsync) and the bot screens that were in use
    back without anyone calling ensure. It is idempotent: a second run finds
    everything up. Output carries keys only, never tokens.
    """
    owner = owner_key()
    if not owner:
        return {"restored": [], "skipped": "no owner key"}
    restored, failed = [], {}
    try:
        with desktop_lock():
            ensure(owner)
        restored.append(owner)
    except (Exception, SystemExit) as exc:
        failed[owner] = str(exc)[:200]
    idle_limit = env_int("MACLAW_BOT_IDLE_SECONDS", BOT_IDLE_SECONDS)
    for key in sorted(load_registry().get("users", {})):
        if not is_bot_key(key, owner):
            continue
        age = bot_file_age(key, "activity")
        if age is None or age > idle_limit:
            continue
        try:
            with desktop_lock():
                # The bot keeps the proxy of its own across a container
                # restart: the host may not be there to hand it over
                # again, and the registry already knows it.
                ensure_bot(key, stored_bot_proxy(key))
            restored.append(key)
        except (Exception, SystemExit) as exc:
            failed[key] = str(exc)[:200]
    log_event("boot_restore", restored=restored, failed=sorted(failed))
    out = {"restored": restored}
    if failed:
        out["failed"] = failed
    return out


_desktop_lock_held = False


@contextmanager
def desktop_lock():
    """One user's desktop is started or stopped, never both at once.

    The stop writes the website login. A start in the middle of that write
    opens a second browser and the login stays in the one that is exiting.
    """
    global _desktop_lock_held
    if _desktop_lock_held:
        yield
        return
    ROOT.mkdir(mode=0o700, exist_ok=True)
    lock_file = open(ROOT / "lock", "a", encoding="utf-8")
    fcntl.flock(lock_file, fcntl.LOCK_EX)
    _desktop_lock_held = True
    try:
        yield
    finally:
        _desktop_lock_held = False
        fcntl.flock(lock_file, fcntl.LOCK_UN)
        lock_file.close()


def valid_key(key):
    return bool(key) and len(key) <= 64 and all(ch in "0123456789abcdef" for ch in key)


def in_tool_workspace():
    """True inside a maclaw-work-* tool workspace: the desktop's headless
    sibling, detected by its hold-the-container entrypoint.

    The workspace shares the desktop's volumes, so a desktop booted here
    fights the real one's pids.json from a different pid namespace: each
    side's ensure_gates saw the other's recorded pid as dead and restarted
    its gate every tick, resetting every viewer stream (the af24af gate-kill
    loop of 12-01). Desktop lifecycle calls made here are skipped instead.
    """
    try:
        entry = (PROC / "1" / "cmdline").read_bytes()
    except OSError:
        return False
    # Both containers end pid 1 with `sleep infinity & wait`; only the real
    # desktop's entrypoint also runs `desktop_supervisor.py boot` first.
    return b"sleep infinity" in entry and b"desktop_supervisor" not in entry


def ensure(key, proxy=""):
    if in_tool_workspace():
        return {"display": "", "cdp_port": 0, "token": "", "skipped": "workspace"}
    if is_bot_key(key):
        return ensure_bot(key, proxy)
    if (proxy or "").strip():
        # Only a bot has a proxy of its own. The owner's browser shares the
        # container's proxy with every other bot, and a proxy meant for one
        # bot must never reach it.
        log_event("proxy_ignored", key=key, reason="not a bot")
    ensure_apt_config()
    try:
        install_browser_integration()
    except OSError as exc:
        # A read-only image keeps its old browser entries; the desktop still opens.
        print("browser integration skipped: %s" % exc, file=sys.stderr)
    registry = load_registry()
    users = registry.setdefault("users", {})
    entry = users.get(key)
    if entry is None:
        entry = {"display": allocate_display(users), "last_used": 0}
        users[key] = entry
    # This container publishes only display :20. Another display, or another
    # key left in an old registry, would put CDP on a port that is not published.
    owner = os.environ.get("MACLAW_DESKTOP_KEY", "").strip()
    if owner == key:
        for other in list(users):
            if other != key and not is_bot_key(other, owner):
                stop_desktop(other)
                del users[other]
        if int(entry.get("display") or 0) != DISPLAY_MIN:
            stop_desktop(key)
            entry["display"] = DISPLAY_MIN
    display = int(entry["display"])
    entry["last_used"] = int(time.time())
    token = entry.get("token")
    if not token or not valid_key(token):
        token = secrets.token_hex(16)
        entry["token"] = token
    save_registry(registry)
    if not desktop_running(key):
        start_desktop(key, display)
    else:
        ensure_vnc(key, display)
        ensure_proxy(key, display)
    # The gate is a long-running Python process, not a file deployment by
    # itself. Reconcile it here too: an owner-only desktop has no bot watcher
    # to replace a gate that is still running the pre-deploy supervisor.
    ensure_gates()
    ensure_watch(key, display)
    reap(users, key)
    save_registry(registry)
    return {"display": ":%d" % display, "cdp_port": proxy_port(display), "token": token}


def allocate_display(users):
    used = {int(item.get("display", 0)) for item in users.values()}
    for display in range(DISPLAY_MIN, DISPLAY_MAX + 1):
        if display not in used:
            return display
    raise SystemExit("no free desktop display")


# Login files copied between the master profile and a screen's working copy.
# Chromium keeps these under Default/. The rest of a screen's copy (open
# tabs) stays on that screen. Cookie values are never written to the record
# or to a log line.
SCREEN_LOGIN_REL = (
    Path("Default") / "Cookies",
    Path("Default") / "Local Storage",
    Path("Default") / "Login Data",
)
PROFILE_LOCK_NAMES = ("SingletonLock", "SingletonCookie", "SingletonSocket")
# Chromium session files. A bot screen must not restore the owner's tabs.
# Cookies and Login Data are not in this list.
PROFILE_SESSION_NAMES = ("Sessions", "Current Session", "Current Tabs", "Last Session", "Last Tabs")


def user_key_of(key):
    """The 16-hex owner of this screen. A bot key belongs to that owner.

    Empty when this container's owner is set and the key is someone else.
    """
    owner = owner_key()
    if is_bot_key(key, owner or None):
        return owner or key[:16]
    if valid_key(key) and len(key) == 16:
        if owner and key != owner:
            return ""
        return key
    return ""


def master_profile(userkey):
    """This user's one Chrome profile. Chrome is not pointed at it."""
    return ROOT / userkey / "profile"


def screen_profile(userkey, display):
    """The working copy one screen opens. Two displays never share it."""
    return ROOT / userkey / "screens" / str(int(display)) / "profile"


def screen_login_record(userkey, display):
    """Clone and write-back record. It sits beside the working copy, not inside it."""
    return ROOT / userkey / "screens" / str(int(display)) / "login-record.json"


def _display_number(display):
    try:
        if isinstance(display, str):
            display = display.strip().lstrip(":")
        number = int(display)
    except (TypeError, ValueError):
        return 0
    if number < DISPLAY_MIN or number > DISPLAY_MAX:
        return 0
    return number


def display_of(key):
    """The display supervisor stored for this key, or :20 for the owner."""
    entry = (load_registry().get("users", {}) or {}).get(key) or {}
    number = _display_number(entry.get("display") or 0)
    if number:
        return number
    if is_bot_key(key):
        return 0
    return DISPLAY_MIN


def _same_path(left, right):
    try:
        return Path(left).resolve() == Path(right).resolve()
    except OSError:
        return Path(left) == Path(right)


def profile_path_allowed(userkey, path):
    """True when path stays under this user's /desktops/<userkey> tree."""
    if not (valid_key(userkey) and len(userkey) == 16):
        return False
    root = ROOT / userkey
    try:
        target = Path(path).resolve()
        base = root.resolve()
    except OSError:
        return False
    try:
        target.relative_to(base)
    except ValueError:
        return False
    return True


def profile_for(key, display=None):
    """Working copy Chrome opens for this screen. Never the master."""
    user = user_key_of(key)
    if not user:
        return None
    number = _display_number(display if display is not None else display_of(key))
    if not number:
        return None
    path = screen_profile(user, number)
    if not profile_path_allowed(user, path) or _same_path(path, master_profile(user)):
        return None
    return path


def profiles_of(key, display=None):
    """Profiles whose browser means this screen is still up.

    The working copy is first. The master is included so a browser still
    open on the pre-working-copy path counts, and a second browser is not
    started on top of it. The master's lock is not cleared here.
    """
    found = []
    work = profile_for(key, display)
    if work is not None:
        found.append(work)
    user = user_key_of(key)
    if user:
        master = master_profile(user)
        if not any(_same_path(master, item) for item in found):
            found.append(master)
    legacy = ROOT / key / "profile"
    if not any(_same_path(legacy, item) for item in found):
        found.append(legacy)
    return found


def _chmod_private(path):
    try:
        os.chmod(str(path), 0o700)
    except OSError:
        pass


def _ignore_profile_copy(bot):
    """Clone helper. A new bot screen does not receive the owner's tabs."""
    def ignore(directory, names):
        skipped = _ignore_profile_locks(directory, names)
        if not bot:
            return skipped
        for name in names:
            if name in PROFILE_SESSION_NAMES and name not in skipped:
                skipped.append(name)
        return skipped
    return ignore


def _ignore_profile_locks(directory, names):
    """Skip Chromium's singleton files and symlinks while cloning."""
    skipped = []
    for name in names:
        if name in PROFILE_LOCK_NAMES:
            skipped.append(name)
            continue
        try:
            if (Path(directory) / name).is_symlink():
                skipped.append(name)
        except OSError:
            skipped.append(name)
    return skipped


def _copy_login_path(src, dst, userkey):
    """Copy one login file or directory. Symlinks are not followed."""
    src = Path(src)
    dst = Path(dst)
    if not profile_path_allowed(userkey, dst):
        return False
    try:
        if src.is_symlink() or (dst.exists() and dst.is_symlink()):
            return False
    except OSError:
        return False
    if src.is_dir():
        if dst.exists():
            shutil.rmtree(dst)
        shutil.copytree(str(src), str(dst), ignore=_ignore_profile_locks)
        return True
    if src.is_file():
        dst.parent.mkdir(parents=True, mode=0o700, exist_ok=True)
        shutil.copy2(str(src), str(dst))
        return True
    return False


def _note_login_record(userkey, display, cloned, wrote_back):
    """Record that this working copy was cloned from, or written back to, the master.

    The file stores paths and the two flags only. It does not store cookies.
    """
    path = screen_login_record(userkey, display)
    previous = {}
    try:
        current = json.loads(path.read_text(encoding="utf-8"))
        if isinstance(current, dict):
            previous = current
    except (OSError, ValueError):
        previous = {}
    record = {
        "master": str(master_profile(userkey)),
        "work": str(screen_profile(userkey, display)),
        "cloned_from_master": True if cloned else bool(previous.get("cloned_from_master")),
        "wrote_back": True if wrote_back else bool(previous.get("wrote_back")),
    }
    path.parent.mkdir(parents=True, mode=0o700, exist_ok=True)
    temporary = path.with_suffix(".json.tmp")
    temporary.write_text(json.dumps(record, sort_keys=True), encoding="utf-8")
    os.replace(str(temporary), str(path))


def prepare_screen_profile(key, display):
    """Clone the master into this screen's working copy.

    An already-open screen is left as it is: it re-reads the master on its
    next start, not while its Chrome is running. The master's lock is not
    removed, and Chrome is not given the master's path.
    """
    user = user_key_of(key)
    if not user:
        raise SystemExit("desktop data belongs to another user")
    number = _display_number(display)
    if not number:
        raise SystemExit("no free desktop display")
    master = master_profile(user)
    work = screen_profile(user, number)
    if not profile_path_allowed(user, master) or not profile_path_allowed(user, work) or _same_path(master, work):
        raise SystemExit("desktop data belongs to another user")
    user_home = ROOT / user
    user_home.mkdir(mode=0o700, exist_ok=True)
    master.mkdir(mode=0o700, exist_ok=True)
    _chmod_private(user_home)
    _chmod_private(master)
    if browser_pid(master):
        raise SystemExit("master profile is open")
    screens = user_home / "screens"
    screen_dir = screens / str(number)
    screen_dir.mkdir(parents=True, mode=0o700, exist_ok=True)
    _chmod_private(screens)
    _chmod_private(screen_dir)
    if work.exists() and browser_pid(work):
        return work
    if work.exists():
        for rel in SCREEN_LOGIN_REL:
            src = master / rel
            if src.exists() and not src.is_symlink():
                _copy_login_path(src, work / rel, user)
    else:
        shutil.copytree(str(master), str(work), ignore=_ignore_profile_copy(is_bot_key(key)))
    _chmod_private(work)
    _note_login_record(user, number, True, False)
    return work


def writeback_screen_login(key, display=None):
    """Copy this screen's login files onto the master after its Chrome is gone.

    Cookies, Local Storage, and Login Data only. A later screen's write
    replaces those files in the master. Nothing is copied while this
    screen's Chrome, or a Chrome on the master, is still running, and the
    master's lock is not cleared.
    """
    user = user_key_of(key)
    if not user:
        return False
    number = _display_number(display if display is not None else display_of(key))
    if not number:
        return False
    work = screen_profile(user, number)
    master = master_profile(user)
    if not profile_path_allowed(user, work) or not profile_path_allowed(user, master):
        return False
    if browser_pid(work) or browser_pid(master):
        return False
    if not work.exists():
        return False
    master.mkdir(mode=0o700, exist_ok=True)
    _chmod_private(master)
    copied = False
    # With live sync the master's cookies come from login-state.json, which is
    # newer than a screen that missed a later change. Its exit copy would put
    # a logged-out session back. Cookies are skipped then; the rest is copied.
    stale = loginsync_screen_is_stale(user, number)
    state = (loginsync_load(user) or {}) if loginsync_mode(user) != "off" else None
    for rel in SCREEN_LOGIN_REL:
        src = work / rel
        if not src.exists() or src.is_symlink():
            continue
        if rel == Path("Default") / "Cookies":
            merged = merge_cookie_db(src, master / rel, user, state)
            if merged is not None:
                copied = copied or merged
                continue
            if stale:
                continue
        if _copy_login_path(src, master / rel, user):
            copied = True
    if copied:
        _note_login_record(user, number, False, True)
    return copied


CHROME_EPOCH_OFFSET = 11644473600  # seconds from 1601-01-01 to 1970-01-01


def _cookie_db_ok(path):
    """True when path is a Chromium Cookies SQLite file."""
    try:
        with open(str(path), "rb") as fh:
            if fh.read(16) != b"SQLite format 3\x00":
                return False
        import sqlite3
        conn = sqlite3.connect("file:%s?mode=ro" % quote(str(path)), uri=True)
        try:
            return bool(conn.execute("select 1 from sqlite_master where type='table' and name='cookies'").fetchone())
        finally:
            conn.close()
    except Exception:
        return False


def _cookie_key_columns(conn, cols):
    """Columns of the cookies table's unique index (Chromium's cookie identity)."""
    for row in conn.execute("PRAGMA main.index_list(cookies)").fetchall():
        if row[2]:
            key = [r[2] for r in conn.execute("PRAGMA main.index_info(%s)" % json.dumps(row[1])).fetchall()]
            if key and all(k in cols for k in key):
                return key
    return [c for c in ("host_key", "top_frame_site_key", "name", "path") if c in cols]


def loginsync_tombstones(state):
    """(name, domain, path) -> unix time of the logout seen by live sync."""
    out = {}
    for key, item in ((state or {}).get("cookies") or {}).items():
        if not isinstance(item, dict) or item.get("c") is not None:
            continue
        parts = str(key).split("\t")
        if len(parts) >= 3:
            k = (parts[0], parts[1], parts[2] or "/")
            out[k] = max(out.get(k, 0), float(item.get("t") or 0))
    return out


def merge_cookie_db(src, dst, user, state):
    """Merge a screen's Cookies into the master instead of replacing the file.

    With live sync on (state given; {} before the loop saved any), the master is the union of both files,
    newest row per cookie identity, minus cookies live sync saw deleted (a
    logout) after the row was written. A stale or partial screen copy can
    then not shrink the master. Returns True/False for merged/no change, or
    None when a plain copy applies (no sync state, or not SQLite files).
    """
    if state is None or not profile_path_allowed(user, dst):
        return None
    src, dst = Path(src), Path(dst)
    if dst.is_symlink() or not _cookie_db_ok(src):
        return None
    if not dst.exists():
        return None
    if not _cookie_db_ok(dst):
        return None
    import sqlite3
    tomb = loginsync_tombstones(state)
    tmp = dst.with_name(".Cookies.merge")
    shutil.copy2(str(dst), str(tmp))
    changed = 0
    conn = sqlite3.connect(str(tmp))
    try:
        conn.execute("ATTACH DATABASE ? AS s", (str(src),))
        mcols = [r[1] for r in conn.execute("PRAGMA main.table_info(cookies)")]
        scols = set(r[1] for r in conn.execute("PRAGMA s.table_info(cookies)"))
        cols = [c for c in mcols if c in scols]
        key = _cookie_key_columns(conn, cols)
        tcol = "last_update_utc" if "last_update_utc" in cols else "creation_utc"
        if not key or tcol not in cols:
            tmp.unlink()
            return None
        sel = ", ".join('"%s"' % c for c in cols)
        where = " AND ".join('"%s" IS ?' % k for k in key)
        ki = [cols.index(k) for k in key]
        ti = cols.index(tcol)

        def unix(row):
            try:
                return int(row[ti]) / 1e6 - CHROME_EPOCH_OFFSET
            except (TypeError, ValueError):
                return 0

        def dead(row):
            d = dict(zip(cols, row))
            t = tomb.get((d.get("name") or "", d.get("host_key") or "", d.get("path") or "/"))
            return t is not None and t >= unix(row)

        for row in conn.execute("SELECT %s FROM s.cookies" % sel).fetchall():
            if dead(row):
                continue
            kv = [row[i] for i in ki]
            cur = conn.execute('SELECT "%s" FROM main.cookies WHERE %s' % (tcol, where), kv).fetchone()
            if cur is not None and (cur[0] or 0) >= (row[ti] or 0):
                continue
            conn.execute("DELETE FROM main.cookies WHERE %s" % where, kv)
            conn.execute("INSERT INTO main.cookies (%s) VALUES (%s)" % (sel, ",".join("?" * len(cols))), row)
            changed += 1
        for row in conn.execute("SELECT %s FROM main.cookies" % sel).fetchall():
            if dead(row):
                conn.execute("DELETE FROM main.cookies WHERE %s" % where, [row[i] for i in ki])
                changed += 1
        conn.commit()
    finally:
        conn.close()
    if not changed:
        tmp.unlink()
        return False
    os.chmod(str(tmp), 0o600)
    os.replace(str(tmp), str(dst))
    return True


def _is_master_profile(key, profile):
    user = user_key_of(key)
    if not user or profile is None:
        return False
    return _same_path(profile, master_profile(user))


def flush_target(key):
    """The browser this flush quits, and the profile it has open.

    Prefer this screen's working copy. A browser still open on the master
    is quit so its cookies land there; that path is not then overwritten
    from a working copy, and its lock is not cleared.
    """
    recorded = read_pids(key).get("chromium")
    for profile in profiles_of(key):
        pid = browser_pid(profile)
        if pid_alive(pid):
            return profile, pid
    work = profile_for(key)
    if work is not None:
        return work, recorded
    return ROOT / key / "profile", recorded


def browser_pid(profile):
    """The browser process that has this profile open.

    Chromium's launcher pid can exit while the real browser keeps the login.
    Treating that as stopped would start a second browser and a new profile.
    """
    needle = b"--user-data-dir=" + str(profile).encode()
    proc = PROC
    if not proc.is_dir():
        return 0
    for entry in proc.iterdir():
        if not entry.name.isdigit():
            continue
        try:
            cmd = (entry / "cmdline").read_bytes()
        except OSError:
            continue
        if needle not in cmd or b"--type=" in cmd:
            continue
        if not pid_alive(entry.name):
            continue
        return int(entry.name)
    return 0


def desktop_running(key):
    """True only while this screen's browser is still the one that is running.

    A recorded pid can be reused by an unrelated process after Chromium exits.
    Treating that as the desktop would skip starting the browser, so the
    website login stays in the profile and the agent never reaches it.
    A browser still open on the master profile counts too, so a second
    browser is not started against it.
    """
    profiles = profiles_of(key)
    for profile in profiles:
        if browser_pid(profile):
            return True
    pid = read_pids(key).get("chromium")
    if not pid_alive(pid):
        return False
    try:
        cmd = (PROC / str(int(pid)) / "cmdline").read_bytes()
    except (OSError, TypeError, ValueError):
        return True
    if b"--type=" in cmd:
        return False
    for profile in profiles:
        if b"--user-data-dir=" + str(profile).encode() in cmd:
            return True
    return False


def desktop_env(display):
    """The environment every program of this desktop runs with."""
    user_home = Path("/home/desktop")
    user_home.mkdir(mode=0o700, exist_ok=True)
    for path in (
        user_home / ".config",
        user_home / ".local" / "share",
        user_home / ".local" / "bin",
        user_home / ".cache",
    ):
        path.mkdir(parents=True, mode=0o700, exist_ok=True)
    env = os.environ.copy()
    env["HOME"] = str(user_home)
    env["XDG_CONFIG_HOME"] = str(user_home / ".config")
    env["XDG_DATA_HOME"] = str(user_home / ".local" / "share")
    env["XDG_CACHE_HOME"] = str(user_home / ".cache")
    env["PATH"] = str(user_home / ".local" / "bin") + os.pathsep + env.get("PATH", "")
    env["DISPLAY"] = ":%d" % display
    # The agent reads non-browser programs through AT-SPI (a11y command).
    # GTK exposes its tree unless NO_AT_BRIDGE is set; Qt only when asked.
    env.pop("NO_AT_BRIDGE", None)
    env["QT_ACCESSIBILITY"] = "1"
    env["QT_LINUX_ACCESSIBILITY_ALWAYS_ON"] = "1"
    return env


def browser_argv(profile, chrome_port, bot=False, proxy=""):
    """The one browser of this desktop: the agent's CDP and the person's window.

    Every other way to open a browser here (panel launcher, menu, xdg-open,
    x-www-browser) goes through open_shared_browser, which joins this
    process with the same --user-data-dir instead of starting a second one.
    The proxy argument gives this browser a route of its own; without it the
    browser follows the container's proxy like every other screen.
    """
    # No start URL. A blank page would cover the restored tabs, and the
    # website login lives in this profile.
    return [
        browser_bin(),
        "--no-sandbox",
        "--disable-dev-shm-usage",
        "--disable-gpu",
        "--user-data-dir=%s" % profile,
        "--profile-directory=Default",
        "--password-store=basic",
        "--disable-sync",
        "--no-first-run",
        "--no-default-browser-check",
        # The bubble that offers to restore the pages of a session that did
        # not end cleanly is hidden by --hide-crash-restore-bubble in
        # Chromium 150 and newer (measured in the Chromium 156 binary on
        # 2026-12-08). --disable-session-crashed-bubble is the old name of
        # that switch and is not in the binary any more, so the bubble
        # showed on every start of a browser that was killed and not closed.
        # Both names are passed: the new one for the current Chromium, the
        # old one for the builds that still know it, and an unknown switch
        # is ignored.
        "--hide-crash-restore-bubble",
        "--disable-session-crashed-bubble",
    ] + ([] if bot else ["--restore-last-session"]) + [
        "--disable-features=" + ",".join([
            "TrackingProtection3pcd",
            "ThirdPartyStoragePartitioning",
            "LocalNetworkAccessChecks",
            "LocalNetworkAccessChecksSplitPermissions",
        ] + (BOT_DISABLE_FEATURES if bot else [])),
        "--remote-debugging-port=%d" % chrome_port,
        "--remote-allow-origins=*",
        "--start-maximized",
    ] + (BOT_BROWSER_FLAGS if bot else []) + browser_test_type_flags() + browser_proxy_flags(proxy)


def browser_test_type_flags():
    """--test-type hides the "--no-sandbox ... security will suffer" bar.

    The desktop runs Chromium as root in a container, so --no-sandbox is
    required and the bar is noise the person cannot act on (Daniel 10-31:
    "桌面上还有这个提示"). No policy hides it; --test-type is the switch that
    does. On by default; MACLAW_BROWSER_TEST_TYPE=0 shows the bar again.
    """
    if os.environ.get("MACLAW_BROWSER_TEST_TYPE", "").strip() == "0":
        return []
    return ["--test-type"]


def proxy_target(url, require_port=False):
    """The host:port a usable http proxy URL points at, "" when it is not usable.

    Chromium's --proxy-server names the proxy itself, so only a plain http
    proxy works here and the URL must carry a host. Userinfo is dropped:
    Chromium never takes credentials from that flag, so a proxy that needs
    them cannot be used this way. require_port is for a proxy that is
    addressed by a port of its own, like a bot's own entry on the host's
    proxy: without that port the URL is not the route it claims to be.
    """
    parsed = urlsplit(url or "")
    if parsed.scheme != "http" or not parsed.hostname:
        return ""
    try:
        port = parsed.port
    except ValueError:
        return ""
    if require_port and not port:
        return ""
    host = parsed.hostname
    if port:
        host += ":%d" % port
    return host


def browser_env_proxy():
    """The proxy URL the container's environment asks for, "" when it has none.

    The first variable that carries a value wins, as it always did: an
    unusable value there means the browser runs without a proxy, not that
    the next variable is tried.
    """
    for name in ("https_proxy", "HTTPS_PROXY", "http_proxy", "HTTP_PROXY"):
        value = os.environ.get(name, "").strip()
        if value:
            return value
    return ""


def proxy_log_value(url):
    """The proxy host without its credentials, for a log line."""
    try:
        parsed = urlsplit(url or "")
        host = parsed.hostname or ""
        port = parsed.port
    except ValueError:
        return "invalid"
    if port:
        host += ":%d" % port
    return host or "invalid"


def usable_proxy(proxy=""):
    """The proxy URL when it is a usable http proxy URL, "" otherwise.

    A malformed URL must not stop a browser from starting: it is dropped
    with a log line and the container's proxy applies as before.
    """
    value = (proxy or "").strip()
    if not value:
        return ""
    if proxy_target(value, require_port=True):
        return value
    log_event("browser_proxy_invalid", proxy=proxy_log_value(value))
    return ""


def browser_proxy_flags(proxy=""):
    """Chromium proxy flags for this browser.

    desktopd can inject HTTP(S)_PROXY into the container when the desktops
    egress through a proxy. Chromium does not read those variables, and it
    never takes credentials from --proxy-server, so userinfo is dropped here;
    the proxy desktopd points the container at must not need them.
    A bot can be given a proxy of its own so its traffic is told apart from
    its owner's; that explicit URL replaces the container's one for this
    browser only. Without a proxy there are no extra flags.
    """
    resolved = usable_proxy(proxy) or browser_env_proxy()
    host = proxy_target(resolved)
    if not host:
        return []
    bypass = os.environ.get("no_proxy") or os.environ.get("NO_PROXY") or ""
    rules = [rule.strip() for rule in bypass.replace(";", ",").split(",") if rule.strip()]
    rules.append("<local>")
    return ["--proxy-server=http://%s" % host, "--proxy-bypass-list=%s" % ";".join(rules)]



# External-protocol schemes the desktop browser must never hand to the OS.
# Shopping pages auto-fire openapp.jdmobile:// and friends to pull the user
# into the native app; without an exclusion Chromium shows a modal
# "Open xdg-open?" confirmation that eats every click on the page, and an
# unattended bot cannot answer it (bot5 run_da707b87 root cause).
# excluded=true blocks the handoff silently -- no dialog at all.
#
# That pref stopped working. Chromium 150+ dropped "excluded_schemes": the
# string is not in the binary any more, and a profile that still carries it
# shows the prompt anyway (measured on Chromium 156, 2026-12-08). Chromium
# has no "block this scheme" setting left, so a deep link is either asked
# about or allowed:
#   * allowed_origin_protocol_pairs lets one site launch one scheme without
#     asking, so the prompt never appears. Chromium then hands the URL to
#     xdg-open, which without a handler falls back to
#     x-scheme-handler/unknown (chromium.desktop) and opens a junk tab in
#     the shared browser. The shopping schemes get a no-op handler
#     (NOOP_PROTOCOL_DESKTOP), so the handoff ends there instead.
#   * a prompt from any other site, or any other scheme, is cancelled by
#     the watcher: dismiss_external_protocol_dialog.
BROWSER_EXCLUDED_SCHEMES = (
    "jdmobile", "openapp.jdmobile", "jd", "jdcaller",
    "taobao", "tbopen", "tmall", "alipay", "alipays", "alipayqr",
    "pinduoduo", "dewu", "poizon", "suning", "vip", "kaola",
    "weixin", "wechat", "mqq", "qq", "tim", "dingtalk", "wxwork",
    "snssdk1128", "snssdk2329", "douyin", "iesdouyin", "kuaishou", "xhsdiscover",
    "meituan", "meituanwaimai", "eleme", "dianping", "imeituan",
    "baiduboxapp", "baidumap", "zhihu", "bilibili", "youku", "iqiyi", "kuaikan",
    "amap", "qqmap", "ctrip", "qunar", "didi", "neteasemusic", "qqmusic",
    "intent", "market",
)

# Shopping sites that fire a deep link by themselves (JD's login page does).
# Chromium keys the allow-list by origin, so a page that opens the prompt
# from another subdomain is not covered here; the watcher cancels that one.
BROWSER_ALLOWED_ORIGINS = (
    "https://plogin.m.jd.com",
    "https://login.m.jd.com",
    "https://passport.jd.com",
    "https://m.jd.com",
    "https://www.jd.com",
    "https://item.m.jd.com",
    "https://item.jd.com",
    "https://so.m.jd.com",
    "https://plugin.m.jd.com",
    "https://trade.jd.com",
    "https://union-click.jd.com",
    "https://3.cn",
    "https://h5.m.taobao.com",
    "https://main.m.taobao.com",
    "https://login.m.taobao.com",
    "https://uland.taobao.com",
)

# Where an allowed deep link ends. Without a handler xdg-open falls back to
# x-scheme-handler/unknown, which is chromium.desktop here, and the shared
# browser opens a junk tab for every deep link the page fires.
NOOP_PROTOCOL_DESKTOP_NAME = "maclaw-noop-protocol.desktop"
NOOP_PROTOCOL_DESKTOP = """[Desktop Entry]
Type=Application
Name=MaClaw no-op (app deep links)
Comment=Shopping pages fire app deep links; the desktop drops them.
Exec=/bin/true %s
NoDisplay=true
Terminal=false
"""


def write_browser_prefs(profile):
    """Merge the external-protocol prefs into the profile before launch.

    Preferences is a JSON document; every existing key is preserved. Written
    before every start so a profile created by an older image gains the keys
    on its next browser start. Both keys are written: the old one still
    helps on Chromium before 150, the new one is the one Chromium 150+
    reads.
    """
    prefs_path = Path(profile) / "Default" / "Preferences"
    try:
        prefs = json.loads(prefs_path.read_text(encoding="utf-8"))
        if not isinstance(prefs, dict):
            prefs = {}
    except (OSError, ValueError):
        prefs = {}
    handler = prefs.get("protocol_handler")
    if not isinstance(handler, dict):
        handler = {}
    excluded = handler.get("excluded_schemes")
    if not isinstance(excluded, dict):
        excluded = {}
    allowed = handler.get("allowed_origin_protocol_pairs")
    if not isinstance(allowed, dict):
        allowed = {}
    changed = False
    for scheme in BROWSER_EXCLUDED_SCHEMES:
        if excluded.get(scheme) is not True:
            excluded[scheme] = True
            changed = True
    for origin in BROWSER_ALLOWED_ORIGINS:
        pairs = allowed.get(origin)
        if not isinstance(pairs, dict):
            pairs = {}
            allowed[origin] = pairs
            changed = True
        for scheme in BROWSER_EXCLUDED_SCHEMES:
            if pairs.get(scheme) is not True:
                pairs[scheme] = True
                changed = True
    if not changed:
        return
    handler["excluded_schemes"] = excluded
    handler["allowed_origin_protocol_pairs"] = allowed
    prefs["protocol_handler"] = handler
    try:
        prefs_path.parent.mkdir(parents=True, exist_ok=True)
        tmp = prefs_path.with_name("Preferences.maclaw-tmp")
        tmp.write_text(json.dumps(prefs), encoding="utf-8")
        tmp.replace(prefs_path)
    except OSError:
        pass


def start_browser(key, profile, env, log, chrome_port, bot=False, proxy=""):
    """Start this screen's Chromium.

    The proxy argument gives this browser a route of its own: a bot with a
    proxy entry of its own must not share the container's route with the
    owner's browser.
    """
    env = dict(env)
    # /etc/chromium.d/zz-maclaw-shared-browser sends every other chromium
    # start to open_shared_browser. This is the start it must let through.
    env[SUPERVISED_BROWSER_ENV] = "1"
    log_signin(key, "start: before browser", browser=False)
    write_browser_prefs(profile)
    spawn(browser_argv(profile, chrome_port, bot, proxy), env, log)
    # The launcher pid can exit. Only the process that still has this profile
    # open is the browser with the website login.
    wait_for(lambda: browser_pid(profile) and port_open(chrome_port), "chromium profile %s" % profile)
    # The saved logins of the other screens go in before this screen is used.
    loginsync_on_browser_start(key, chrome_port)


def keep_screen_awake(display):
    """Keep this display's framebuffer from going black.

    Xvfb blanks the picture after ten minutes with no input. Watching does
    not send input, so the desktop someone is looking at goes black, and
    taking over attaches to that same black frame. The window session can
    turn blanking back on after it starts, so the watcher repeats this.
    """
    if shutil.which("xset") is None:
        return
    env = os.environ.copy()
    env["DISPLAY"] = ":%d" % int(display)
    for argv in (
        ["xset", "s", "off"],
        ["xset", "s", "noblank"],
        ["xset", "s", "reset"],
        ["xset", "-dpms"],
        # A screen that already blanked stays black until something turns the
        # picture back on. reset alone does not, once DPMS has fired.
        ["xset", "dpms", "force", "on"],
    ):
        try:
            subprocess.call(argv, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=2)
        except (OSError, subprocess.TimeoutExpired):
            return


def session_alive(pids, display):
    """True while this desktop's X server and window session still run.

    A person can close the browser window, which ends Chromium but not the
    desktop. Starting the whole desktop again then would put a second XFCE
    session (panels, window manager) on the same display.
    """
    return (
        pid_alive(pids.get("xvfb"))
        and pid_alive(pids.get("fluxbox"))
        and Path("/tmp/.X11-unix/X%d" % display).exists()
    )


def write_dock_browser_entry(profile):
    """Desktop entry the Plank dock's browser launcher points to.

    Chromium started with --user-data-dir names its windows
    WM_CLASS "chromium (<profile>)", and bamf (Plank's window matcher) treats
    such a window as a separate app, so the dock showed a second browser icon
    instead of marking the launcher running. StartupWMClass with that exact
    instance joins them. The profile path is per user, so it is written here.
    """
    src = Path("/usr/share/applications/chromium.desktop")
    if not src.exists() or not shutil.which("plank"):
        return
    lines = []
    for line in src.read_text(encoding="utf-8", errors="replace").splitlines():
        if line.startswith("StartupWMClass=") or line.startswith("Icon="):
            continue
        lines.append(line)
        if line.strip() == "[Desktop Entry]":
            lines.append("StartupWMClass=chromium (%s)" % profile)
            lines.append("Icon=%s" % DOCK_ICON["browser"])
    target = Path("/home/desktop/.local/share/applications/maclaw-browser.desktop")
    target.parent.mkdir(parents=True, exist_ok=True)
    write_if_changed(target, "\n".join(lines) + "\n", 0o644)


EVENT_LOG_MAX = 5 << 20


def log_event(event, **fields):
    """One structured line per desktop event (docs/desktop-observability.md)
    in /desktops/events.jsonl, rotated at EVENT_LOG_MAX to events.jsonl.1.
    Never raises."""
    try:
        record = {"ts": time.strftime("%Y-%m-%dT%H:%M:%S%z"), "event": event}
        record.update({k: v for k, v in fields.items() if v is not None})
        key = str(record.get("key") or "")
        owner = owner_key()
        if key and owner and key.startswith(owner) and len(key) > len(owner):
            record["bot"] = key[len(owner):]
        if key:
            for name, value in srv_ids(key).items():
                if name in ("srv_bot", "srv_run") and name not in record:
                    record[name] = value
        line = json.dumps(record, ensure_ascii=False, separators=(",", ":"))
        path = ROOT / "events.jsonl"
        try:
            if path.stat().st_size > EVENT_LOG_MAX:
                os.replace(path, ROOT / "events.jsonl.1")
        except OSError:
            pass
        with open(path, "a", encoding="utf-8") as fh:
            fh.write(line + "\n")
    except Exception:
        pass


_mrdp_watchdog_lock = threading.Lock()
_mrdp_watchdog_thread = None


def ensure_mrdp_daemon(env=None, log=None, token=""):
    """Best-effort supervised launch of /maclaw-rdpd inside containers.

    Skips silently when the binary is absent (legacy images), when no bearer
    token is configured (fail-closed), or when the 5-crash circuit breaker
    tripped (/tmp/mrdp_degraded). Runs the watchdog loop in a daemon thread so
    crashes back off exponentially and trip /tmp/mrdp_degraded after 5 exits
    within 30 seconds.
    """
    global _mrdp_watchdog_thread
    try:
        if os.path.exists("/tmp/mrdp_degraded"):
            return None
        with _mrdp_watchdog_lock:
            if _mrdp_watchdog_thread is not None and _mrdp_watchdog_thread.is_alive():
                return _mrdp_watchdog_thread
            binary = ""
            for candidate in ("/maclaw-rdpd", "/usr/bin/maclaw-rdpd"):
                if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
                    binary = candidate
                    break
            if not binary:
                return None
            child_env = dict(os.environ if env is None else env)
            mrdp_token = (child_env.get("MACLAW_MRDP_TOKEN") or token or "").strip()
            if not mrdp_token:
                return None
            child_env["MACLAW_MRDP_TOKEN"] = mrdp_token
            import socket
            with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
                sock.settimeout(0.2)
                if sock.connect_ex(("127.0.0.1", MRDP_PORT)) == 0:
                    return None
            import mrdp_watchdog
            xorg_conf = mrdp_watchdog.xorg_config_path()
            if xorg_conf and not child_env.get("MACLAW_XORG_CONF"):
                child_env["MACLAW_XORG_CONF"] = xorg_conf
            executor_id = child_env.get("MACLAW_EXECUTOR_ID") or child_env.get("HOSTNAME") or ""
            def _run():
                try:
                    mrdp_watchdog.run_supervised(
                        path=binary,
                        port=MRDP_PORT,
                        executor_id=executor_id,
                        env=child_env,
                    )
                except Exception as exc:
                    if log is not None:
                        try:
                            log.write(("mrdp_watchdog loop error: %s\n" % exc).encode("utf-8", "replace"))
                            log.flush()
                        except OSError:
                            pass
            t = threading.Thread(target=_run, name="mrdp-watchdog", daemon=True)
            t.start()
            _mrdp_watchdog_thread = t
            return t
    except Exception as exc:
        if log is not None:
            try:
                log.write(("mrdp_watchdog skip: %s\n" % exc).encode("utf-8", "replace"))
                log.flush()
            except OSError:
                pass
        return None


def start_desktop(key, display):
    log_event("display_start", key=key, display=display, kind="owner")
    home = ROOT / key
    home.mkdir(mode=0o700, exist_ok=True)
    profile = prepare_screen_profile(key, display)
    # The previous browser is already gone. A leftover lock on this screen's
    # working copy would make this start open a new empty profile and drop
    # the website login. A leftover flush flag would make the next stop skip
    # writing this new login. The master profile's lock is left in place.
    clear_flush_flag(key)
    release_profile_lock(profile)
    keep_website_login(profile)
    log_path = home / "desktop.log"
    log = open(log_path, "ab")
    env = desktop_env(display)
    try:
        write_dock_browser_entry(profile)
    except OSError:
        pass
    chrome_port = chrome_cdp_port(display)
    # What actually runs in this container, not only what pids.json says. An
    # earlier start that was cut off (desktopd restarted, the request was
    # dropped, Chromium was slow) leaves its X server, session and VNC running
    # without a record. Starting a second set beside them puts two sessions on
    # one display, and the new VNC cannot bind its ports, so the watcher kept
    # restarting the screen and noVNC reconnected every few seconds.
    pids = current_pids(key, display)
    if session_alive(pids, display):
        restart_browser(key, display, profile, env, log, chrome_port, pids)
        return
    # No usable session: whatever is left of the old one belongs to a display
    # that is about to be replaced, and it would hold the VNC ports.
    for name in ("proxy", "vgate", "vnc", "x11vnc", "panel", "panelbus", "fluxbox", "dbus", "xvfb"):
        if display == DISPLAY_MIN and name in ("proxy", "vgate") and pid_alive(pids.get(name)):
            continue
        kill_pid(pids.pop(name, None))
    clear_stale_display(display)
    # -s 0 disables the server's own ten-minute blank before any client connects.
    xvfb = spawn(["Xvfb", ":%d" % display, "-screen", "0", desktop_geometry(), "-ac", "+extension", "GLX", "+render", "-noreset", "-s", "0"], env, log)
    pids["xvfb"] = xvfb.pid
    write_pids(key, pids)
    wait_for(lambda: Path("/tmp/.X11-unix/X%d" % display).exists(), "display :%d" % display)
    keep_screen_awake(display)
    ensure_atspi()
    ensure_office_compat()
    env.update(audio_env(display))
    token = desktop_token_for(key)
    kept_vgate = pids.get("vgate") if display == DISPLAY_MIN and pid_alive(pids.get("vgate")) else 0
    vnc = start_vnc(env, log, display, token, with_gate=not kept_vgate) if token else None
    if vnc is not None:
        record_vnc(pids, vnc)
        if kept_vgate:
            pids["vgate"] = kept_vgate
        write_pids(key, pids)
    session = session_argv()
    bus_pid = 0
    if session[0] == "dbus-launch":
        env.setdefault("XDG_SESSION_TYPE", "x11")
        env.setdefault("XDG_CURRENT_DESKTOP", "XFCE")
        # Chromium is started here, not by XFCE. It has to be on the same
        # session bus as XFCE and fcitx5: its GTK input-method module talks to
        # fcitx5 over D-Bus, so a browser outside the session bus cannot type
        # Chinese. Start the bus first and hand it to both.
        address, bus_pid = start_session_bus(env, log, display)
        if address:
            env["DBUS_SESSION_BUS_ADDRESS"] = address
            session = session[2:]
    # The pid key stays "fluxbox" so stop_desktop and pids.json written by
    # older supervisors keep the same meaning: the window session.
    flux = spawn(session, env, log)
    pids["fluxbox"] = flux.pid
    if bus_pid:
        pids["dbus"] = bus_pid
    # Recorded before the browser starts: a start that stops at the browser
    # still leaves a session the next ensure reuses instead of duplicating.
    write_pids(key, pids)
    start_browser(key, profile, env, log, chrome_port)
    restore_page_login_background(key)
    proxy = None
    if token and not (display == DISPLAY_MIN and pid_alive(pids.get("proxy"))):
        proxy = spawn([sys.executable, __file__, "gate", str(proxy_port(display)), str(chrome_port), token], env, log)
    ensure_mrdp_daemon(env, log, token=token)
    pids["chromium"] = browser_pid(profile)
    if proxy is not None:
        pids["proxy"] = proxy.pid
        pids["proxy_code"] = supervisor_code()
    write_pids(key, pids)


def restart_browser(key, display, profile, env, log, chrome_port, pids):
    """Start only the browser on a desktop whose session is still running."""
    keep_screen_awake(display)
    # A live session skips the audio setup in start_desktop. Without this the
    # replacement browser has no PULSE_SERVER and plays into the void.
    env.update(audio_env(display))
    bus = Path("/tmp/.maclaw-dbus-%d" % display)
    if pid_alive(pids.get("dbus")) and bus.exists():
        env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=%s" % bus
    if shutil.which("startxfce4"):
        env.setdefault("XDG_SESSION_TYPE", "x11")
        env.setdefault("XDG_CURRENT_DESKTOP", "XFCE")
    start_browser(key, profile, env, log, chrome_port)
    restore_page_login_background(key)
    pids["chromium"] = browser_pid(profile)
    write_pids(key, pids)
    ensure_vnc(key, display)
    ensure_proxy(key, display)


def release_profile_lock(profile):
    profile = Path(profile)
    for name in ("SingletonLock", "SingletonCookie", "SingletonSocket"):
        path = profile / name
        try:
            if path.is_symlink() or path.exists():
                path.unlink()
        except OSError:
            pass


def drop_bot_session_files(profile):
    """Remove restored tabs from a bot profile. Cookies and logins stay."""
    root = Path(profile)
    default = root / "Default"
    sessions = default / "Sessions"
    try:
        if sessions.is_dir() and not sessions.is_symlink():
            shutil.rmtree(sessions)
    except OSError:
        pass
    for base in (default, root):
        for name in PROFILE_SESSION_NAMES:
            if name == "Sessions":
                continue
            path = base / name
            try:
                if path.is_symlink() or path.is_file():
                    path.unlink()
            except OSError:
                pass


def keep_website_login(profile, bot=False):
    """Keep session cookies in this profile when the desktop stops.

    A clean exit otherwise deletes cookies that have no expiry. The next
    start would be the same browser files but a logged-out site. The previous
    exit state stays as Chromium wrote it, so a crashed window can still
    restore the logged-in tabs.
    """
    pref = Path(profile) / "Default" / "Preferences"
    try:
        pref.parent.mkdir(mode=0o700, exist_ok=True)
    except OSError:
        return
    data = {}
    try:
        current = json.loads(pref.read_text(encoding="utf-8"))
        if isinstance(current, dict):
            data = current
    except (OSError, json.JSONDecodeError):
        data = {}
    session = data.get("session")
    if not isinstance(session, dict):
        session = {}
    # 5 opens a new tab and does not restore tabs. Only a bot screen uses it.
    # The owner's saved mode stays: writing 1 here would cover "open a new
    # tab" the same way a managed RestoreOnStartup covered "continue".
    if bot:
        session["restore_on_startup"] = 5
    elif "restore_on_startup" not in session:
        session["restore_on_startup"] = 1
    # Debian Chromium's new tab and first run open Google. A bot always
    # starts on a new tab (restore 5), and an owner with nothing to restore
    # does too. Pin that tab, and a fresh homepage, to a blank page. An
    # owner's saved URLs stay: only an empty list is filled.
    urls = session.get("startup_urls")
    if not isinstance(urls, list) or not urls:
        session["startup_urls"] = ["about:blank"]
    data["session"] = session
    # A login often finishes on another site and stores the session there.
    # Blocking those cookies, or keeping them only until exit, leaves this
    # same browser logged out when the agent continues.
    profile_prefs = data.get("profile")
    if not isinstance(profile_prefs, dict):
        profile_prefs = {}
    profile_prefs["block_third_party_cookies"] = False
    profile_prefs["cookie_controls_mode"] = 0
    defaults = profile_prefs.get("default_content_setting_values")
    if not isinstance(defaults, dict):
        defaults = {}
    defaults["cookies"] = 1
    profile_prefs["default_content_setting_values"] = defaults
    data["profile"] = profile_prefs
    # "Allow Chromium sign-in" off (the policy written by install-browser does
    # the same where /etc is writable): with it on, each start signed the
    # person out of Google websites.
    signin = data.get("signin")
    if not isinstance(signin, dict):
        signin = {}
    signin["allowed"] = False
    signin["allowed_on_next_startup"] = False
    data["signin"] = signin
    tmp = pref.with_suffix(".tmp")
    try:
        tmp.write_text(json.dumps(data), encoding="utf-8")
        os.replace(tmp, pref)
    except OSError:
        pass


def flush_flag(key):
    return ROOT / key / "flushing"


def claim_flush(key):
    """True only for the first live caller. A second stop must not signal again."""
    path = flush_flag(key)
    path.parent.mkdir(mode=0o700, exist_ok=True)
    try:
        fd = os.open(str(path), os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    except FileExistsError:
        return False
    except OSError:
        return False
    try:
        os.write(fd, str(os.getpid()).encode("ascii"))
    except OSError:
        pass
    os.close(fd)
    return True


def flush_claim(key):
    """The process that claimed this stop, and whether it already signaled."""
    try:
        raw = flush_flag(key).read_text(encoding="ascii")
    except OSError:
        return 0, False
    pid = 0
    signaled = False
    for line in raw.splitlines():
        line = line.strip()
        if not line:
            continue
        if line == "signaled":
            signaled = True
            continue
        if pid == 0:
            try:
                pid = int(line)
            except ValueError:
                pid = 0
    return pid, signaled


# Google keeps a sign-in in these cookies. Only how many are present is
# logged, never a value or a host, so a stop/start can be checked for whether
# the sign-in reached the disk and came back.
GOOGLE_SIGNIN_COOKIES = ("SID", "__Secure-1PSID", "__Secure-3PSID", "SAPISID", "__Secure-1PSIDTS", "__Secure-3PSIDTS")


def google_signin_on_disk(key):
    """How many Google sign-in cookies the profile's cookie file holds, or -1."""
    try:
        import sqlite3
        db = None
        for profile in profiles_of(key):
            candidate = profile / "Default" / "Cookies"
            if candidate.exists() and not candidate.is_symlink():
                db = candidate
                break
        if db is None or not db.exists():
            return 0
        # The running browser holds the file locked; immutable reads it anyway.
        conn = sqlite3.connect("file:%s?mode=ro&immutable=1" % quote(str(db)), uri=True, timeout=2)
        try:
            marks = ",".join("?" * len(GOOGLE_SIGNIN_COOKIES))
            row = conn.execute(
                "select count(*) from cookies where host_key in ('.google.com', 'google.com') and name in (%s)" % marks,
                GOOGLE_SIGNIN_COOKIES,
            ).fetchone()
        finally:
            conn.close()
        return int(row[0])
    except Exception:
        return -1


def google_signin_in_browser(key):
    """How many Google sign-in cookies the running browser has, or -1."""
    try:
        version = http_json("127.0.0.1", chrome_debug_port(key), "/json/version")
        with cdp_connection(version.get("webSocketDebuggerUrl") or "") as conn:
            result = conn.call("Storage.getCookies", {})
        cookies = result.get("cookies") if isinstance(result, dict) else None
        if not isinstance(cookies, list):
            return -1
        return sum(
            1 for c in cookies
            if isinstance(c, dict) and c.get("name") in GOOGLE_SIGNIN_COOKIES
            and str(c.get("domain") or "").lstrip(".") == "google.com"
        )
    except Exception:
        return -1


def log_signin(key, stage, browser=True):
    """One desktop.log line with sign-in cookie counts (no values, no hosts)."""
    line = "%s [maclaw] %s: google sign-in cookies browser=%s disk=%s\n" % (
        time.strftime("%Y-%m-%d %H:%M:%S"),
        stage,
        google_signin_in_browser(key) if browser else "-",
        google_signin_on_disk(key),
    )
    try:
        with open(ROOT / key / "desktop.log", "a", encoding="utf-8") as f:
            f.write(line)
    except OSError:
        pass


def mark_flush_signaled(key):
    """Remember that this stop already asked the browser to write the login."""
    path = flush_flag(key)
    try:
        current = path.read_text(encoding="ascii")
    except OSError:
        current = ""
    if "signaled" in current.split():
        return
    try:
        path.write_text(current.rstrip() + "\nsignaled\n", encoding="ascii")
    except OSError:
        pass


def flush_owner_gone(key):
    """True when the flush that claimed this stop died before it signaled.

    A dead claim must not block the container stop. That stop would then
    kill the browser before the website login is written. A claim that
    already signaled stays, so the next stop waits instead of signaling again.
    """
    pid, signaled = flush_claim(key)
    if signaled:
        return False
    if pid <= 0:
        return True
    return not pid_alive(pid)


def clear_flush_flag(key):
    try:
        flush_flag(key).unlink()
    except OSError:
        pass


def chrome_cdp_port(display):
    """The CDP port Chromium binds for this display.

    This is the only place that port is chosen. The file service reports
    the address through screen_record. Other code calls this function.
    """
    number = _display_number(display)
    if not number:
        return 0
    return 18000 + number


def screen_record(key):
    """One screen, as the file service reports it.

    Display, the CDP address Chromium binds, the working-copy profile, and
    the gate token already stored for this key. It does not start Chrome,
    clone the master, write the token, or refresh last_used.
    """
    entry = (load_registry().get("users", {}) or {}).get(key) or {}
    if not isinstance(entry, dict):
        return None
    number = _display_number(entry.get("display") or 0)
    if not number:
        return None
    user = user_key_of(key)
    if not user:
        return None
    profile = screen_profile(user, number)
    master = master_profile(user)
    if not profile_path_allowed(user, profile) or _same_path(profile, master):
        return None
    port = chrome_cdp_port(number)
    token = entry.get("token") or ""
    if not port or not token or not valid_key(token):
        return None
    return {
        "display": ":%d" % number,
        "cdp": "http://127.0.0.1:%d" % port,
        "profile": str(profile),
        "token": token,
    }


# HOME matches corelib/desktop.ContainerHome. container_path matches
# ContainerPath, including absolute paths outside that home.
FILE_HOME = "/home/desktop"
# link is only the Hub /desktop-file fetch. read/write/list/bytes stay
# unrestricted so a bot can share ~/Downloads or /tmp.
FILE_OPS = ("read", "write", "list", "bytes", "link")


def container_path(raw):
    """The container path ContainerPath would hand to a file call."""
    if not isinstance(raw, str):
        raise ValueError("path is invalid")
    raw = raw.strip()
    if raw == "" or any(ch in raw for ch in "\r\n\x00\\") or ":" in raw:
        raise ValueError("path is invalid")
    if raw == "~":
        raw = FILE_HOME
    elif raw.startswith("~/"):
        raw = FILE_HOME + "/" + raw[2:]
    elif not raw.startswith("/"):
        raw = FILE_HOME + "/" + raw
    cleaned = posixpath.normpath(raw)
    if not cleaned.startswith("/") or ":" in cleaned or len(cleaned) > 4096:
        raise ValueError("path is invalid")
    return cleaned


def file_list_command(path):
    """Directory listing stays ls -la. The host does not assemble it."""
    return ["ls", "-la", "--", path]


def file_read(path, limit):
    with open(path, "rb") as handle:
        return handle.read(limit)


def file_write(path, body):
    """Write body to path, creating the parent folder.

    A file-like body is copied in 1 MiB pieces so a large upload is not held
    twice. Plain bytes are written as they are. This still truncates path
    before the copy; desktopd writes a sibling .partial and renames it.
    """
    parent = posixpath.dirname(path)
    if parent not in ("", "/"):
        os.makedirs(parent, exist_ok=True)
    with open(path, "wb") as handle:
        read = getattr(body, "read", None)
        if read is None:
            handle.write(body)
        else:
            while True:
                chunk = read(1 << 20)
                if not chunk:
                    break
                handle.write(chunk)
    base = posixpath.basename(path)
    if base.startswith(".maclaw-secret-"):
        os.chmod(path, 0o600)
    return b""


def file_bytes(path, limit):
    return base64.b64encode(file_read(path, limit))


def _link_root(real):
    roots = (FILE_HOME + "/work", FILE_HOME + "/Desktop", FILE_HOME + "/桌面")
    for root in roots:
        if real == root or real.startswith(root + "/"):
            return root
    return ""


def _reject_link_parts(real):
    parts = [part for part in real.split("/") if part not in ("", ".", "..")]
    if any(part.startswith(".") for part in parts):
        raise ValueError("path is invalid")


def _posix_path(value):
    """A container path, even when this process is not running on Linux.

    os.path on Windows rejects /home/desktop before any injected check runs.
    The container always uses slash-separated absolute paths.
    """
    if not isinstance(value, str):
        return ""
    text = value.replace("\\", "/")
    if len(text) >= 2 and text[1] == ":":
        text = text[2:]
    return posixpath.normpath(text)


def _walk_deliverable(path, is_link, exists, realpath, is_dir):
    """Walk one /desktop-file path without opening it.

    is_link, exists, realpath, and is_dir are injected so the refusal can
    be tested where creating a symlink is not allowed. A symlink component
    is refused before realpath is asked to follow it. realpath's answer is
    read as a POSIX path: a Windows host must not turn /home/desktop into
    an invalid path before the injected function is called.
    """
    lexical = _posix_path(path)
    if not lexical.startswith("/") or ":" in lexical or "\\" in lexical:
        raise ValueError("path is invalid")
    _reject_link_parts(lexical)
    root = _link_root(lexical)
    if not root:
        raise ValueError("path is invalid")
    current = "/"
    for part in [item for item in lexical.split("/") if item not in ("", ".", "..")]:
        current = current.rstrip("/") + "/" + part
        if is_link(current):
            raise ValueError("path is invalid")
        if not exists(current):
            raise ValueError("path is invalid")
        real = _posix_path(realpath(current))
        if not real.startswith("/") or ":" in real:
            raise ValueError("path is invalid")
        _reject_link_parts(real)
        # Parents such as /home and /home/desktop are not themselves a
        # deliverable root. A resolved parent may only be a strict ancestor
        # of that root (/home matches /home/desktop, /home/desk does not).
        # The file itself must resolve inside the same root.
        resolved = _link_root(real)
        parent = real.rstrip("/")
        ancestor = parent != "" and root.startswith(parent + "/")
        if current == lexical:
            if resolved != root:
                raise ValueError("path is invalid")
        elif resolved != root and not ancestor:
            raise ValueError("path is invalid")
    if is_dir(current):
        raise ValueError("path is invalid")
    return current


def deliverable_file(path):
    """The real path of a regular file the person may fetch through /desktop-file.

    A symlink anywhere on the path is refused before it is opened. The
    lexical path is not enough: each existing component is resolved, and
    both that component and the final path must stay inside the work tree
    or the Desktop. A hidden directory is refused. The shared file read
    does not use this. The link op reads through read_deliverable so a
    symlink swapped in after this check is not followed.
    """
    return _walk_deliverable(
        path,
        os.path.islink,
        os.path.lexists,
        os.path.realpath,
        os.path.isdir,
    )


def read_deliverable(path, limit):
    """Read one deliverable file without following a symlink.

    Each component is opened with O_NOFOLLOW from the parent directory fd.
    A symlink on the path, including one created after deliverable_file
    returned, fails closed. The bytes come from that fd, not from a later
    path open. Missing O_NOFOLLOW also fails closed.
    """
    lexical = _posix_path(path)
    if not lexical.startswith("/") or ":" in lexical or "\\" in lexical:
        raise ValueError("path is invalid")
    _reject_link_parts(lexical)
    root = _link_root(lexical)
    if not root:
        raise ValueError("path is invalid")
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    directory = getattr(os, "O_DIRECTORY", 0)
    if not nofollow or not directory:
        raise ValueError("path is invalid")
    parts = [item for item in lexical.split("/") if item not in ("", ".", "..")]
    if not parts:
        raise ValueError("path is invalid")
    flags = os.O_RDONLY | nofollow
    fd = -1
    try:
        fd = os.open("/", flags | directory)
        for index, part in enumerate(parts):
            last = index == len(parts) - 1
            opened = os.open(part, flags if last else flags | directory, dir_fd=fd)
            os.close(fd)
            fd = opened
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode):
            raise ValueError("path is invalid")
        proc = "/proc/self/fd/%d" % fd
        try:
            real = _posix_path(os.readlink(proc))
        except OSError:
            real = ""
        if real.endswith(" (deleted)"):
            real = real[: -len(" (deleted)")]
        if real and _link_root(real) != root:
            raise ValueError("path is invalid")
        return base64.b64encode(os.read(fd, limit))
    except OSError as exc:
        raise ValueError("path is invalid") from exc
    finally:
        if fd >= 0:
            os.close(fd)


def file_list(path):
    proc = subprocess.run(file_list_command(path))
    return proc.returncode


def run_file(argv):
    """Read, write, list, or return bytes for one container path.

    This does not start Chrome, clone a profile, write the registry, or
    refresh last_used. A bad path is refused before any file is opened.
    """
    usage = "usage: desktop_supervisor.py file read|write|list|bytes|link <path> [limit]"
    if len(argv) < 4 or argv[1] != "file" or argv[2] not in FILE_OPS:
        print(usage, file=sys.stderr)
        return 2
    op = argv[2]
    try:
        path = container_path(argv[3])
    except ValueError:
        print("path is invalid", file=sys.stderr)
        return 2
    limit = None
    if op in ("read", "bytes", "link"):
        if len(argv) != 5:
            print(usage, file=sys.stderr)
            return 2
        try:
            limit = int(argv[4])
        except (TypeError, ValueError):
            print("path is invalid", file=sys.stderr)
            return 2
        if limit < 1:
            print("path is invalid", file=sys.stderr)
            return 2
    elif len(argv) != 4:
        print(usage, file=sys.stderr)
        return 2
    if op == "link":
        try:
            payload = read_deliverable(path, limit)
        except ValueError:
            print("path is invalid", file=sys.stderr)
            return 2
        if payload:
            sys.stdout.buffer.write(payload)
        return 0
    try:
        if op == "list":
            return file_list(path)
        if op == "write":
            payload = file_write(path, sys.stdin.buffer)
        elif op == "bytes":
            payload = file_bytes(path, limit)
        else:
            payload = file_read(path, limit)
    except OSError as exc:
        print(exc, file=sys.stderr)
        return 1
    if payload:
        sys.stdout.buffer.write(payload)
    return 0


COMMAND_OPS = ("shell", "click", "shot", "ctl")
COMMAND_DISPLAY = re.compile(r"^:[0-9]{1,3}$")
SHELL_MAX = 16 << 10
CLICK_MAX = 128
CTL_BODY_MAX = 96 << 10


def command_request(encoded):
    try:
        raw = base64.b64decode(encoded.encode("ascii"), validate=True)
    except (ValueError, UnicodeError) as exc:
        raise ValueError("command is invalid") from exc
    try:
        req = json.loads(raw.decode("utf-8"))
    except (ValueError, UnicodeError) as exc:
        raise ValueError("command is invalid") from exc
    if not isinstance(req, dict):
        raise ValueError("command is invalid")
    return req


def command_display(value, required):
    if value is None or value == "":
        if required:
            raise ValueError("display is invalid")
        return ""
    if not isinstance(value, str) or COMMAND_DISPLAY.match(value) is None:
        raise ValueError("display is invalid")
    return value


def command_plan(req):
    """The process the command service runs. It does not start Chrome."""
    op = req.get("op")
    if op not in COMMAND_OPS:
        raise ValueError("command is invalid")
    if op == "ctl":
        body = req.get("body")
        if not isinstance(body, str) or body == "" or len(body) > CTL_BODY_MAX:
            raise ValueError("command is invalid")
        return {"op": "ctl", "body": body, "display": command_display(req.get("display"), True)}
    display = command_display(req.get("display"), op != "shell")
    env = {}
    cwd = None
    timeout = 0
    if op == "shell":
        timeout = req.get("timeout_seconds", 0)
        if type(timeout) is not int or timeout < 0 or timeout > 3600:
            raise ValueError("command timeout is invalid")
        command = req.get("command")
        if not isinstance(command, str) or command.strip() == "" or "\x00" in command or len(command) > SHELL_MAX:
            raise ValueError("command is empty")
        argv = ["bash", "-c", command]
        env["HOME"] = FILE_HOME
        cwd = FILE_HOME
        if display:
            env["DISPLAY"] = display
    elif op == "click":
        args = req.get("args")
        if not isinstance(args, list) or not args or len(args) > CLICK_MAX:
            raise ValueError("app command is invalid")
        argv = ["xdotool"]
        for arg in args:
            if not isinstance(arg, str) or arg.strip() == "" or "\n" in arg or "\x00" in arg:
                raise ValueError("app command is invalid")
            argv.append(arg)
        env["DISPLAY"] = display
    else:
        script = req.get("script")
        if not isinstance(script, str) or script == "" or "\x00" in script:
            raise ValueError("command is invalid")
        argv = ["sh", "-c", script]
        env["DISPLAY"] = display
    token = req.get("sentinel") if op == "shell" else ""
    if not isinstance(token, str):
        token = ""
    return {"op": op, "argv": argv, "env": env, "cwd": cwd, "sentinel": token, "timeout": timeout}


SENTINEL_DIR = "/tmp/maclaw-sentinel"
SENTINEL_DISPLAYS = range(80, 90)


class SentinelDisplay:
    """A display number whose socket only records that an X client connected.

    It does not speak X. needs_screen is false, so the shell gets this
    display instead of a real one. A connection is the screen_required signal.
    """

    def __init__(self):
        self.hit = False
        self.number = None
        self.sock = None
        self.stop = False
        self.thread = None
        os.makedirs("/tmp/.X11-unix", exist_ok=True)
        os.makedirs(SENTINEL_DIR, exist_ok=True)
        for number in SENTINEL_DISPLAYS:
            if not self._claim(number):
                continue
            break
        if self.number is None:
            print("sentinel displays X80-X89 are all in use", file=sys.stderr)

    def _owner_path(self, number):
        return os.path.join(SENTINEL_DIR, "display-%d.pid" % number)

    def _stale(self, number):
        """A leftover socket whose owner is gone. A live owner is kept."""
        try:
            with open(self._owner_path(number), encoding="utf-8") as handle:
                pid = int((handle.read() or "0").strip() or "0")
        except (OSError, ValueError):
            return True
        if pid <= 0:
            return True
        try:
            os.kill(pid, 0)
        except OSError:
            return True
        return False

    def _claim(self, number):
        path = "/tmp/.X11-unix/X%d" % number
        if os.path.exists(path) and not self._stale(number):
            return False
        try:
            os.unlink(path)
        except OSError:
            pass
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        try:
            sock.bind(path)
        except OSError:
            sock.close()
            return False
        sock.listen(8)
        try:
            with open(self._owner_path(number), "w", encoding="utf-8") as handle:
                handle.write(str(os.getpid()))
        except OSError:
            sock.close()
            try:
                os.unlink(path)
            except OSError:
                pass
            return False
        self.number = number
        self.sock = sock
        self.thread = threading.Thread(target=self._accept, daemon=True)
        self.thread.start()
        return True

    @property
    def display(self):
        if self.number is None:
            return ""
        return ":%d" % self.number

    def _accept(self):
        self.sock.settimeout(0.2)
        while not self.stop:
            try:
                conn, _ = self.sock.accept()
            except socket.timeout:
                continue
            except OSError:
                return
            self.hit = True
            try:
                conn.close()
            except OSError:
                pass

    def close(self):
        self.stop = True
        if self.sock is not None:
            try:
                self.sock.close()
            except OSError:
                pass
        if self.thread is not None:
            self.thread.join(timeout=1)
        if self.number is not None:
            try:
                os.unlink("/tmp/.X11-unix/X%d" % self.number)
            except OSError:
                pass
            try:
                os.unlink(self._owner_path(self.number))
            except OSError:
                pass

    def write(self, token):
        os.makedirs(SENTINEL_DIR, exist_ok=True)
        safe = "".join(ch for ch in token if ch.isalnum())
        if not safe:
            return
        with open(os.path.join(SENTINEL_DIR, safe), "w", encoding="utf-8") as handle:
            json.dump({"x_client": self.hit}, handle)


def read_sentinel(token):
    safe = "".join(ch for ch in str(token) if ch.isalnum())
    path = os.path.join(SENTINEL_DIR, safe)
    try:
        with open(path, encoding="utf-8") as handle:
            data = json.load(handle)
    except (OSError, ValueError):
        return {"x_client": False}
    try:
        os.unlink(path)
    except OSError:
        pass
    return {"x_client": bool(data.get("x_client"))}


def run_shell_command(plan):
    proc = subprocess.Popen(plan["argv"], cwd=plan["cwd"], env=plan["env"], start_new_session=True)
    try:
        return proc.wait(timeout=plan.get("timeout") or None)
    except subprocess.TimeoutExpired:
        print("command timed out", file=sys.stderr)
    try:
        if os.name == "posix":
            os.killpg(proc.pid, signal.SIGTERM)
        else:
            proc.terminate()
    except OSError:
        pass
    try:
        proc.wait(timeout=3)
    except subprocess.TimeoutExpired:
        pass
    try:
        if os.name == "posix":
            os.killpg(proc.pid, signal.SIGKILL)
        elif proc.poll() is None:
            proc.kill()
    except OSError:
        pass
    proc.wait()
    return 124


def run_command(argv):
    """Run one shell, screenshot, click, or ctl request.

    ctl keeps the old wrapper: its stderr is discarded and the process
    exits 0 so the caller can read the JSON whether or not the op worked.
    This does not start Chrome, clone a profile, or write the registry.
    """
    if len(argv) != 3 or argv[1] != "command":
        print("usage: desktop_supervisor.py command <request>", file=sys.stderr)
        return 2
    try:
        plan = command_plan(command_request(argv[2]))
    except ValueError as exc:
        print(exc, file=sys.stderr)
        return 2
    if plan["op"] == "ctl":
        os.environ["DISPLAY"] = plan["display"]
        saved = sys.stderr
        devnull = open(os.devnull, "w")
        sys.stderr = devnull
        try:
            run_ctl(plan["body"])
        except Exception:
            pass
        finally:
            sys.stderr = saved
            devnull.close()
        return 0
    child = os.environ.copy()
    child.update(plan["env"])
    sentinel = None
    token = plan.get("sentinel") or ""
    # An explicit display is the screen the caller opened. The sentinel
    # replaces DISPLAY only when the shell has none.
    if token and not child.get("DISPLAY"):
        sentinel = SentinelDisplay()
        if sentinel.display:
            child["DISPLAY"] = sentinel.display
    if plan["op"] == "shell":
        plan["env"] = child
        try:
            return run_shell_command(plan)
        finally:
            if sentinel is not None:
                sentinel.close()
                sentinel.write(token)
    proc = subprocess.run(plan["argv"], cwd=plan["cwd"], env=child)
    return proc.returncode


def chrome_debug_port(key):
    registry = load_registry()
    users = registry.get("users") or {}
    entry = users.get(key) if isinstance(users, dict) else None
    display = DISPLAY_MIN
    if isinstance(entry, dict):
        try:
            display = int(entry.get("display") or DISPLAY_MIN)
        except (TypeError, ValueError):
            display = DISPLAY_MIN
    if display < DISPLAY_MIN or display > DISPLAY_MAX:
        display = DISPLAY_MIN
    return chrome_cdp_port(display)


def session_cookie(cookie):
    """True when this cookie would disappear on a clean browser exit."""
    if not isinstance(cookie, dict) or not cookie.get("name"):
        return False
    if not (cookie.get("domain") or cookie.get("url")):
        return False
    if cookie.get("session"):
        return True
    try:
        expires = float(cookie.get("expires") or 0)
    except (TypeError, ValueError):
        return False
    return expires <= 0


def persistent_cookie(cookie, now):
    name = cookie.get("name") or ""
    host = str(cookie.get("domain") or "").lstrip(".")
    path = cookie.get("path") or "/"
    # __Host- cookies are rejected when a domain is set. They are the usual
    # form of a website login, so write them with a URL instead.
    if name.startswith("__Host-"):
        path = "/"
    secure = bool(cookie.get("secure")) or name.startswith("__Host-") or name.startswith("__Secure-") or cookie.get("sameSite") == "None"
    params = {
        "name": name,
        "value": cookie.get("value") if cookie.get("value") is not None else "",
        "path": path,
        "secure": secure,
        "httpOnly": bool(cookie.get("httpOnly")),
        # Chrome drops a cookie dated further out than 400 days.
        "expires": float(now) + 400 * 24 * 3600,
    }
    if name.startswith("__Host-") and host:
        params["url"] = cookie_page_url("https", host, "/")
    else:
        if cookie.get("url"):
            params["url"] = cookie.get("url")
        if cookie.get("domain"):
            params["domain"] = cookie.get("domain")
    same = cookie.get("sameSite")
    if same in ("Strict", "Lax", "None"):
        params["sameSite"] = same
    # A partitioned login cookie is a different cookie from the unpartitioned
    # one. Writing it without the partition leaves the real login as a
    # session cookie, and the clean exit deletes it.
    partition = cookie.get("partitionKey")
    if isinstance(partition, dict) and partition.get("topLevelSite"):
        params["partitionKey"] = partition
    elif isinstance(partition, str) and partition:
        params["partitionKey"] = partition
    return params


def cookie_page_url(scheme, host, path):
    """A page URL Chromium will accept for this cookie.

    The stored path is not always a valid URL. A space or a non-ASCII
    character makes the write fail, and the clean exit then deletes the login.
    """
    host = str(host or "").strip().lstrip(".")
    if not host or scheme not in ("http", "https"):
        return ""
    path = str(path or "/")
    if not path.startswith("/"):
        path = "/" + path
    return "%s://%s%s" % (scheme, host, quote(path, safe="/%:@"))


def save_session_cookie(conn, cookie, now):
    """Write one session cookie so a clean exit does not delete the login.

    Chromium rejects some login cookies when only a domain is set. A protocol
    error is the same rejection. If that write does not stick, write the same
    cookie through its page URL.
    """
    params = persistent_cookie(cookie, now)
    try:
        result = conn.call("Network.setCookie", params)
    except (OSError, ValueError, TypeError):
        result = None
    if isinstance(result, dict) and result.get("success"):
        return
    host = str(cookie.get("domain") or "").lstrip(".")
    if not host:
        return
    retry = dict(params)
    retry.pop("domain", None)
    scheme = "https" if retry.get("secure") else "http"
    page = cookie_page_url(scheme, host, retry.get("path") or "/")
    if not page:
        return
    retry["url"] = page
    try:
        conn.call("Network.setCookie", retry)
    except (OSError, ValueError, TypeError):
        return


def persist_website_login(key):
    """Keep the website login in this profile across a desktop stop.

    The person and the agent share this browser. Session cookies would be
    deleted when it exits, so the next start would be the same profile but
    logged out. Give those cookies an expiry before asking the browser to exit.
    """
    try:
        version = http_json("127.0.0.1", chrome_debug_port(key), "/json/version")
        ws = version.get("webSocketDebuggerUrl") or ""
        if not isinstance(ws, str) or not ws.startswith("ws://"):
            return
        with cdp_connection(ws) as conn:
            # Enabling the network domain streams events. Those events used
            # to crowd out the cookie reply, and the exit then deleted the login.
            result = conn.call("Network.getAllCookies", {})
            cookies = result.get("cookies") if isinstance(result, dict) else None
            if not isinstance(cookies, list):
                return
            now = time.time()
            for cookie in cookies:
                if not session_cookie(cookie):
                    continue
                try:
                    save_session_cookie(conn, cookie, now)
                except (OSError, ValueError, TypeError):
                    continue
    except (OSError, ValueError, TypeError, KeyError):
        return


def local_cdp_ws(ws_url):
    """Use the browser on this machine, not the host name it advertised.

    That name often does not resolve here. The cookie write then never
    happens, and the exit deletes the website login.
    """
    if not isinstance(ws_url, str) or not ws_url.startswith("ws://"):
        return ""
    rest = ws_url[len("ws://"):]
    hostport, sep, path = rest.partition("/")
    if not sep or not path:
        return ""
    if hostport.startswith("["):
        _, _, tail = hostport[1:].partition("]")
        port = tail[1:] if tail.startswith(":") else ""
    else:
        _, _, port = hostport.partition(":")
    if not port.isdigit():
        return ""
    return "ws://127.0.0.1:%s/%s" % (port, path)


class cdp_connection:
    def __init__(self, ws_url):
        self.sock = None
        self.ws_url = ws_url
        self.pending = bytearray()
        self.call_id = 0
        self.saw_document = False
        self.watch_document = False
        self.baseline_loader = ""

    def __enter__(self):
        local = local_cdp_ws(self.ws_url)
        if local:
            self.ws_url = local
        rest = self.ws_url[len("ws://"):]
        hostport, _, path = rest.partition("/")
        if hostport.startswith("["):
            host, _, tail = hostport[1:].partition("]")
            port = int((tail[1:] if tail.startswith(":") else "") or "80")
        else:
            host, _, port_text = hostport.partition(":")
            port = int(port_text or "80")
        sock = socket.create_connection((host, port), 5)
        sock.settimeout(8)
        key = base64.b64encode(os.urandom(16)).decode("ascii")
        request = (
            "GET /%s HTTP/1.1\r\nHost: %s:%d\r\nUpgrade: websocket\r\n"
            "Connection: Upgrade\r\nSec-WebSocket-Key: %s\r\n"
            "Sec-WebSocket-Version: 13\r\n\r\n"
        ) % (path, host, port, key)
        sock.sendall(request.encode("ascii"))
        buf = bytearray()
        while b"\r\n\r\n" not in buf:
            chunk = sock.recv(4096)
            if not chunk:
                break
            buf.extend(chunk)
        # The cookie reply can share this read with the handshake. Dropping
        # those bytes makes the write time out, and the exit deletes the login.
        header, sep, extra = bytes(buf).partition(b"\r\n\r\n")
        if not sep or b" 101 " not in header.split(b"\r\n", 1)[0]:
            sock.close()
            raise OSError("cdp websocket was rejected")
        self.pending = bytearray(extra)
        self.sock = sock
        return self

    def __exit__(self, exc_type, exc, tb):
        if self.sock is not None:
            try:
                self.sock.close()
            except OSError:
                pass
            self.sock = None
        return False

    def call(self, method, params):
        self.call_id += 1
        want = self.call_id
        payload = json.dumps({"id": want, "method": method, "params": params or {}}).encode("utf-8")
        self.sock.sendall(ws_client_frame(payload))
        # Events have no id. Stopping after a fixed number of them hides the
        # cookie reply, and the browser exit then deletes the website login.
        deadline = time.time() + 8
        while time.time() < deadline:
            message = json.loads(ws_read(self.sock, self.pending).decode("utf-8"))
            if not isinstance(message, dict):
                continue
            # The reload reply can arrive after the new page event. Remember
            # that event here, or the next start reloads the logged-in page again.
            # Events from attaching are the page already open. Only a
            # document after the reload is the one that receives the login.
            if self.watch_document and main_document_navigated(message) and document_replaced(self, message):
                self.saw_document = True
            if message.get("id") != want:
                continue
            if message.get("error"):
                raise OSError("cdp call failed")
            result = message.get("result")
            return result if isinstance(result, dict) else {}
        raise OSError("cdp call had no reply")


def http_json(host, port, path):
    data = http_json_any(host, port, path)
    if not isinstance(data, dict):
        raise ValueError("cdp version is not an object")
    return data


def http_message_body(buf):
    """The JSON after the headers. A chunked listing is still the page list."""
    head, sep, body = buf.partition(b"\r\n\r\n")
    if not sep:
        raise ValueError("cdp http response has no body")
    header = head.decode("iso-8859-1", "replace").lower()
    encoding = ""
    for line in header.split("\n"):
        if line.startswith("transfer-encoding:"):
            encoding = line.split(":", 1)[1]
    if "chunked" in encoding:
        return unchunk_http(body)
    return body


def unchunk_http(body):
    out = bytearray()
    while body:
        line, sep, body = body.partition(b"\r\n")
        if not sep:
            raise ValueError("cdp http chunk is truncated")
        size_text = line.split(b";", 1)[0].strip()
        if not size_text:
            continue
        size = int(size_text, 16)
        if size == 0:
            return bytes(out)
        if len(body) < size:
            raise ValueError("cdp http chunk is truncated")
        out += body[:size]
        body = body[size:]
        if body.startswith(b"\r\n"):
            body = body[2:]
    raise ValueError("cdp http chunk is truncated")


def http_json_any(host, port, path):
    sock = socket.create_connection((host, port), 2)
    try:
        sock.settimeout(2)
        # Chromium builds the webSocketDebuggerUrl it returns from this Host
        # header. Without the port it answered ws://127.0.0.1/devtools/...,
        # every CDP connection went to port 80 and was refused, and the
        # cookie and page saves before a stop silently did nothing.
        sock.sendall(("GET %s HTTP/1.1\r\nHost: %s:%d\r\nConnection: close\r\n\r\n" % (path, host, port)).encode("ascii"))
        buf = bytearray()
        while True:
            try:
                chunk = sock.recv(65536)
            except (TimeoutError, socket.timeout):
                # The page list is already here. Waiting for the debug port
                # to close must not throw that listing away. Python 3.9
                # raises socket.timeout, which is not TimeoutError yet.
                break
            if not chunk:
                break
            buf += chunk
            if http_response_complete(buf):
                # Chromium keeps the debug socket open after the answer.
                # Waiting for it to close cost the full timeout per call.
                break
    finally:
        sock.close()
    return json.loads(http_message_body(bytes(buf)).decode("utf-8"))


def http_response_complete(buf):
    """True once the whole response is in buf (Content-Length or last chunk)."""
    head, sep, body = bytes(buf).partition(b"\r\n\r\n")
    if not sep:
        return False
    length = None
    chunked = False
    for line in head.decode("iso-8859-1", "replace").lower().split("\r\n")[1:]:
        name, _, value = line.partition(":")
        name = name.strip()
        if name == "content-length":
            try:
                length = int(value.strip())
            except ValueError:
                return False
        elif name == "transfer-encoding" and "chunked" in value:
            chunked = True
    if chunked:
        return body.endswith(b"0\r\n\r\n")
    return length is not None and len(body) >= length


def page_origin(raw):
    try:
        parts = urlsplit(str(raw))
    except ValueError:
        return ""
    if parts.scheme not in ("http", "https") or not parts.netloc:
        return ""
    return parts.scheme + "://" + parts.netloc.lower()


def cdp_eval_value(result):
    if not isinstance(result, dict) or result.get("exceptionDetails"):
        return None
    inner = result.get("result")
    if not isinstance(inner, dict):
        return None
    return inner.get("value")


def page_login_path(key):
    return ROOT / key / "page-login.json"


def merge_unread_page_login(key, saved, read_origins):
    """Keep a tab whose login could not be read this time.

    Other tabs that were read are updated. Replacing the whole file would
    drop the unread tab, and the next start of this same browser would be
    logged out on that site.
    """
    seen = set(read_origins)
    merged = list(saved)
    for item in merged:
        origin = page_origin(item.get("url") or "")
        if origin:
            seen.add(origin)
    try:
        previous = json.loads(page_login_path(key).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return merged
    if not isinstance(previous, list):
        return merged
    for item in previous:
        if len(merged) >= 8:
            break
        if not isinstance(item, dict):
            continue
        origin = page_origin(item.get("url") or "")
        if not origin or origin in seen:
            continue
        seen.add(origin)
        merged.append(item)
    return merged


def capture_page_login(key):
    """Remember this tab's login before the browser exits.

    Cookies are saved on their own. A login that lives in the tab is gone
    when the process exits, so the next start of this same profile would be
    logged out. The agent continues in that browser only if the tab still
    has it.
    """
    try:
        pages = http_json_any("127.0.0.1", chrome_debug_port(key), "/json/list")
    except (OSError, ValueError, TypeError):
        return
    if not isinstance(pages, list):
        return
    saved = []
    read_origins = set()
    unread = False
    for page in pages:
        if len(saved) >= 8:
            # Later tabs were not read. Keep their previous login instead of
            # replacing the file with only the tabs that fit.
            unread = True
            break
        if not isinstance(page, dict) or page.get("type") != "page":
            continue
        url = str(page.get("url") or "")
        origin = page_origin(url)
        if origin == "":
            continue
        state = read_page_storage(str(page.get("webSocketDebuggerUrl") or ""))
        if not isinstance(state, dict):
            # The page was there but its login could not be read. Keep the
            # previous record instead of treating this tab as logged out.
            unread = True
            continue
        read_origins.add(origin)
        session = state.get("session") if isinstance(state.get("session"), dict) else {}
        local = state.get("local") if isinstance(state.get("local"), dict) else {}
        if not session and not local:
            continue
        item = {"url": url, "session": session, "local": local}
        if len(json.dumps(item, ensure_ascii=False).encode("utf-8")) > 512 * 1024:
            unread = True
            continue
        saved.append(item)
    if unread:
        saved = merge_unread_page_login(key, saved, read_origins)
    path = page_login_path(key)
    try:
        if not saved:
            if unread:
                return
            path.unlink()
            return
        path.parent.mkdir(mode=0o700, exist_ok=True)
        path.write_text(json.dumps(saved, ensure_ascii=False), encoding="utf-8")
    except OSError:
        return


def read_page_storage(ws):
    if not isinstance(ws, str) or not ws.startswith("ws://"):
        return None
    expression = (
        "(() => { const dump = (store) => { const out = {}; "
        "for (let i = 0; i < store.length; i++) { const key = store.key(i); "
        "out[key] = store.getItem(key); } return out; }; "
        "return {session: dump(sessionStorage), local: dump(localStorage)}; })()"
    )
    try:
        with cdp_connection(ws) as conn:
            result = conn.call("Runtime.evaluate", {"expression": expression, "returnByValue": True})
    except (OSError, ValueError, TypeError):
        return None
    value = cdp_eval_value(result)
    return value if isinstance(value, dict) else None


def browser_pages(listed):
    if not isinstance(listed, list):
        return []
    pages = []
    for item in listed:
        if not isinstance(item, dict) or item.get("type") != "page":
            continue
        if not str(item.get("webSocketDebuggerUrl") or "").startswith("ws://"):
            continue
        pages.append(item)
    return pages


def saved_page_origins(saved):
    origins = set()
    for item in saved:
        if not isinstance(item, dict):
            continue
        origin = page_origin(item.get("url") or "")
        if origin:
            origins.add(origin)
    return origins


_page_login_timings = {}


def restore_page_login(key):
    """Put the tab login back into the browser this profile just opened.
    Timed: a page_login_restore event records how long it took, per site."""
    started = time.time()
    _page_login_timings[key] = []
    try:
        return _restore_page_login(key)
    finally:
        took = time.time() - started
        sites = [{"origin": o, "seconds": t, "result": r} for o, t, r in _page_login_timings.pop(key, [])]
        if took >= 0.5 or sites:
            log_event("page_login_restore", key=key, seconds=round(took, 2), sites=sites)


def _apply_page_login_bounded(key, pages, item, reloaded):
    """apply_page_login with a per-site time limit (MACLAW_PAGE_LOGIN_SITE_SECONDS,
    default 6). A site that does not answer (a 502 behind the proxy, a page
    that never loads) is left for the next start. Returns (applied, finished)."""
    limit = env_int("MACLAW_PAGE_LOGIN_SITE_SECONDS", 6)
    box = {}

    def run():
        try:
            box["ok"] = apply_page_login(key, pages, item, reloaded)
        except Exception:  # a broken site never stops the others
            box["ok"] = False

    worker = threading.Thread(target=run, daemon=True)
    worker.start()
    worker.join(limit if limit > 0 else None)
    if worker.is_alive():
        return False, False
    return bool(box.get("ok")), True


# First connect. Restoring the saved tab logins took 32-40 s (10-22), and it
# ran inside the display start, so the viewer waited for it. It now runs in
# its own process after the browser is up: the screen and the stream start
# at once, the person sees the page while logins are put back, and bot
# actions wait (bot_state, at most MACLAW_RESTORE_WAIT_SECONDS) for it.


def restore_pending_path(key):
    return ROOT / key / "restore_pending"


def restore_pending(key, max_age=120):
    try:
        return time.time() - restore_pending_path(key).stat().st_mtime < max_age
    except OSError:
        return False


def restore_page_login_background(key):
    if not page_login_path(key).exists():
        return
    if os.environ.get("MACLAW_PAGE_LOGIN_BACKGROUND", "1").strip() == "0":
        try:
            restore_page_login(key)
        except (OSError, ValueError, TypeError):
            pass
        return
    try:
        restore_pending_path(key).parent.mkdir(mode=0o700, exist_ok=True)
        restore_pending_path(key).write_text(str(time.time()), encoding="utf-8")
        log = open(ROOT / key / "desktop.log", "ab")
        subprocess.Popen([sys.executable, __file__, "restore-login", key], stdout=log, stderr=subprocess.STDOUT,
                         stdin=subprocess.DEVNULL, start_new_session=True)
        log_event("page_login_restore_started", key=key)
    except OSError:
        try:
            restore_pending_path(key).unlink()
        except OSError:
            pass


def run_restore_login(key):
    try:
        restore_page_login(key)
    except (OSError, ValueError, TypeError):
        pass
    finally:
        try:
            restore_pending_path(key).unlink()
        except OSError:
            pass
    return 0


def wait_restore_done(key):
    """Bot actions wait for the background login restore (capped)."""
    cap = env_int("MACLAW_RESTORE_WAIT_SECONDS", 35)
    end = time.time() + cap
    waited = False
    while restore_pending(key) and time.time() < end:
        waited = True
        time.sleep(0.25)
    return waited


def _restore_page_login(key):
    path = page_login_path(key)
    try:
        saved = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return
    if not isinstance(saved, list):
        return
    origins = saved_page_origins(saved)
    # A blank tab often appears before Chrome restores the logged-in one.
    # Writing the login into that first tab, then letting the real tab open,
    # leaves the website without it.
    pages = []
    previous = None
    stable = 0
    settled = False
    settle_started = time.time()
    settle_end = settle_started + env_int("MACLAW_PAGE_LOGIN_SETTLE_SECONDS", 25)
    for _ in range(400):
        if time.time() > settle_end:
            break
        try:
            listed = http_json_any("127.0.0.1", chrome_debug_port(key), "/json/list")
        except (OSError, ValueError, TypeError):
            listed = None
        current = browser_pages(listed)
        if not current:
            time.sleep(0.25)
            continue
        pages = current
        # One site often appears before the others. Stopping there and
        # deleting the record drops the login that has not opened yet.
        open_origins = {page_origin(item.get("url") or "") for item in current}
        open_origins.discard("")
        if origins and origins.issubset(open_origins):
            settled = True
            break
        signature = tuple(sorted(str(item.get("url") or "") for item in current))
        if signature == previous:
            stable += 1
            # A blank tab that stays blank is the whole window. A tab that
            # is still changing is Chrome opening the logged-in page.
            if stable >= 8:
                settled = True
                break
        else:
            stable = 0
            previous = signature
        time.sleep(0.25)
    _page_login_timings.setdefault(key, []).append(("settle", round(time.time() - settle_started, 2), "ok" if settled else "no"))
    if not pages or not settled:
        return
    deadline = time.time() + env_int("MACLAW_PAGE_LOGIN_TOTAL_SECONDS", 25)
    timings = _page_login_timings.setdefault(key, [])
    reloaded = set()
    applied = False
    left = []
    for item in saved:
        if not isinstance(item, dict):
            continue
        # A blank tab used for one site must not be reused for the next.
        try:
            listed = http_json_any("127.0.0.1", chrome_debug_port(key), "/json/list")
            fresh = browser_pages(listed)
            if fresh:
                pages = fresh
        except (OSError, ValueError, TypeError):
            pass
        origin = page_origin(item.get("url") or "")
        if time.time() > deadline:
            if origin:
                left.append(item)
                timings.append((origin, 0.0, "skipped"))
            continue
        site_started = time.time()
        ok, done = _apply_page_login_bounded(key, pages, item, reloaded)
        timings.append((origin, round(time.time() - site_started, 2), "ok" if ok else ("timeout" if not done else "no")))
        if ok:
            applied = True
        elif origin:
            left.append(item)
    if not applied:
        return
    if left:
        try:
            path.write_text(json.dumps(left, ensure_ascii=False), encoding="utf-8")
        except OSError:
            pass
        return
    try:
        path.unlink()
    except OSError:
        pass


def page_storage_script(payload):
    """Fill this tab's storage before the website reads it.

    The script runs in the page, not a side world. A missing key is filled
    once. A key the site already has, including one it cleared on logout, is
    left alone on later loads because the script is removed after this reload.
    """
    return (
        "(() => { const data = " + payload + "; const fill = (store, values) => {"
        " if (!values || typeof values !== 'object') return;"
        " for (const key of Object.keys(values)) {"
        " if (store.getItem(key) === null && values[key] !== null && values[key] !== undefined) {"
        " store.setItem(key, String(values[key])); } } };"
        " try { fill(sessionStorage, data.session); fill(localStorage, data.local); } catch (e) {} })()"
    )


def main_document_navigated(message):
    """True for the real page, not an iframe or the blank document Chrome opens first."""
    if not isinstance(message, dict) or message.get("method") != "Page.frameNavigated":
        return False
    params = message.get("params")
    frame = params.get("frame") if isinstance(params, dict) else None
    if not isinstance(frame, dict) or frame.get("parentId"):
        return False
    return page_origin(frame.get("url") or "") != ""


def document_loader(message):
    params = message.get("params") if isinstance(message, dict) else None
    frame = params.get("frame") if isinstance(params, dict) else None
    if not isinstance(frame, dict):
        return ""
    return str(frame.get("loaderId") or "")


def main_loader_id(tree):
    """The document that is open now, before this reload."""
    if not isinstance(tree, dict):
        return ""
    frame_tree = tree.get("frameTree")
    frame = frame_tree.get("frame") if isinstance(frame_tree, dict) else None
    if not isinstance(frame, dict) or frame.get("parentId"):
        return ""
    return str(frame.get("loaderId") or "")


def document_replaced(conn, message):
    """True when this navigation is not the page that was already open.

    The debugger reports that page as soon as it attaches. Treating it as
    the reload removes the login script before the new document reads it.
    """
    loader = document_loader(message)
    if not loader:
        return False
    baseline = str(getattr(conn, "baseline_loader", "") or "")
    return baseline == "" or loader != baseline


def discard_buffered_cdp(conn):
    """Drop events that arrived before the reload.

    Attaching reports the page that is already open. Treating that report
    as the reloaded document removes the login script before it runs, and
    the next start of this browser is logged out.
    """
    if conn is None or conn.sock is None:
        return
    conn.watch_document = False
    conn.saw_document = False
    deadline = time.time() + 0.2
    try:
        conn.sock.settimeout(0.05)
    except OSError:
        conn.watch_document = True
        return
    try:
        while time.time() < deadline:
            try:
                ws_read(conn.sock, conn.pending)
            except (OSError, ValueError, TypeError):
                if not conn.pending:
                    break
    finally:
        try:
            conn.sock.settimeout(8)
        except OSError:
            pass
    conn.saw_document = False
    conn.watch_document = True


def wait_for_new_document(conn):
    """True once the reloaded page has started, so its login script has run."""
    if conn.sock is None:
        return False
    if getattr(conn, "saw_document", False):
        time.sleep(0.2)
        return True
    deadline = time.time() + 2
    conn.sock.settimeout(0.4)
    try:
        while time.time() < deadline:
            try:
                message = json.loads(ws_read(conn.sock, conn.pending).decode("utf-8"))
            except (OSError, ValueError, TypeError):
                continue
            if not main_document_navigated(message) or not document_replaced(conn, message):
                continue
            time.sleep(0.2)
            return True
    finally:
        try:
            conn.sock.settimeout(8)
        except OSError:
            pass
    return False


def open_same_browser_tab(key, pages):
    """Open one tab in this browser when a saved login has nowhere to go.

    A blank tab can take the next site. With none, that login would stay in
    the record and never return to the browser the person and the agent share.
    """
    if not isinstance(pages, list):
        return None
    try:
        version = http_json("127.0.0.1", chrome_debug_port(key), "/json/version")
        ws = version.get("webSocketDebuggerUrl") or ""
        if not isinstance(ws, str) or not ws.startswith("ws://"):
            return None
        with cdp_connection(ws) as conn:
            # No page address here. The saved site is opened only after its
            # login script is in place, so the site cannot read an empty tab.
            created = conn.call("Target.createTarget", {"url": "data:,"})
    except (OSError, ValueError, TypeError, KeyError):
        return None
    target_id = str(created.get("targetId") or "") if isinstance(created, dict) else ""
    if not target_id:
        return None
    for _ in range(10):
        time.sleep(0.1)
        try:
            listed = http_json_any("127.0.0.1", chrome_debug_port(key), "/json/list")
        except (OSError, ValueError, TypeError):
            continue
        for page in browser_pages(listed):
            # Another tab can appear with no address while Chrome restores a
            # site. Navigating that tab would leave its login behind.
            if str(page.get("id") or "") != target_id:
                continue
            if page_origin(page.get("url") or "") == "":
                return page
    return None


def apply_page_login(key, pages, item, reloaded):
    origin = page_origin(item.get("url") or "")
    if not origin:
        return False
    session = item.get("session") if isinstance(item.get("session"), dict) else {}
    local = item.get("local") if isinstance(item.get("local"), dict) else {}
    payload = json.dumps({"session": session, "local": local}, ensure_ascii=False)
    script = page_storage_script(payload)
    targets = []
    blanks = []
    for page in pages:
        if not isinstance(page, dict) or page.get("type") != "page":
            continue
        ws = str(page.get("webSocketDebuggerUrl") or "")
        if not ws.startswith("ws://") or ws in reloaded:
            continue
        if page_origin(page.get("url") or "") == origin:
            targets.append(page)
        elif page_origin(page.get("url") or "") == "":
            blanks.append(page)
    # Another site is already open in this browser. Navigating it away would
    # leave that login behind. A blank tab can open the saved site instead.
    navigate = ""
    if not targets and blanks:
        targets = blanks[:1]
        navigate = str(item.get("url") or "")
    elif not targets:
        opened = open_same_browser_tab(key, pages)
        if opened:
            targets = [opened]
            navigate = str(item.get("url") or "")
    applied = False
    for page in targets:
        ws = str(page.get("webSocketDebuggerUrl") or "")
        try:
            with cdp_connection(ws) as conn:
                # localStorage is read when the page opens. Writing it into the
                # document that already loaded leaves this browser logged out.
                if session or local or navigate:
                    conn.call("Page.enable", {})
                    added = conn.call("Page.addScriptToEvaluateOnNewDocument", {"source": script})
                    conn.baseline_loader = main_loader_id(conn.call("Page.getFrameTree", {}))
                    conn.saw_document = False
                    discard_buffered_cdp(conn)
                    if navigate:
                        conn.call("Page.navigate", {"url": navigate})
                    else:
                        conn.call("Page.reload", {})
                    saw = wait_for_new_document(conn)
                    ident = added.get("identifier") if isinstance(added, dict) else ""
                    if ident:
                        # The script only belongs to this reload. Leaving it
                        # in would write the old login over a later visit.
                        conn.call("Page.removeScriptToEvaluateOnNewDocument", {"identifier": ident})
                    if not saw:
                        continue
                else:
                    conn.call("Runtime.evaluate", {"expression": script, "returnByValue": True})
                reloaded.add(ws)
                applied = True
        except (OSError, ValueError, TypeError):
            continue
    return applied


def ws_client_frame(payload, opcode=0x81):
    mask = os.urandom(4)
    length = len(payload)
    header = bytearray([opcode])
    if length < 126:
        header.append(0x80 | length)
    elif length < 65536:
        header.append(0x80 | 126)
        header.extend(struct.pack(">H", length))
    else:
        header.append(0x80 | 127)
        header.extend(struct.pack(">Q", length))
    masked = bytes(byte ^ mask[index % 4] for index, byte in enumerate(payload))
    return bytes(header) + mask + masked


def ws_read(sock, pending=None):
    """Read one CDP message. Chromium may split a large cookie list across frames.

    A short frame cap cuts that list off. The browser then exits without the
    website login. A ping has to be answered with the same payload, or the
    connection drops while those cookies are still being written. Bytes that
    arrived with the handshake stay in pending, or that first reply is lost.
    """
    if pending is None:
        pending = bytearray()
    parts = []
    total = 0
    frames = 0
    while frames < 4096:
        frames += 1
        fin, opcode, data = ws_frame(sock, pending)
        if opcode == 8:
            raise OSError("cdp websocket closed")
        if opcode == 9:
            sock.sendall(ws_client_frame(data, 0x8A))
            continue
        if opcode in (0, 1):
            total += len(data)
            if total > 8 * 1024 * 1024:
                raise OSError("cdp message is too large")
            parts.append(data)
        if fin and parts:
            return b"".join(parts)
    raise OSError("cdp message was incomplete")


def ws_frame(sock, pending=None):
    if pending is None:
        pending = bytearray()

    def recvn(count):
        while len(pending) < count:
            chunk = sock.recv(max(count - len(pending), 4096))
            if not chunk:
                raise OSError("short websocket frame")
            pending.extend(chunk)
        out = bytes(pending[:count])
        del pending[:count]
        return out

    first, second = recvn(2)
    opcode = first & 0x0F
    length = second & 0x7F
    if length == 126:
        length = struct.unpack(">H", recvn(2))[0]
    elif length == 127:
        length = struct.unpack(">Q", recvn(8))[0]
    if length > 8 * 1024 * 1024:
        raise OSError("cdp frame is too large")
    if second & 0x80:
        mask = recvn(4)
        data = bytes(byte ^ mask[index % 4] for index, byte in enumerate(recvn(length)))
    else:
        data = recvn(length)
    return bool(first & 0x80), opcode, data


def flush_browser(key):
    """Ask Chromium to exit so cookies and the open tabs are written down.

    Stopping the container kills the browser immediately. The website login
    would then be missing the next time this profile starts. A second signal,
    or closing the display while this process is still exiting, drops that write.
    The container stop calls this twice: once before docker stop, and again
    from pid 1. Only the first call signals. The later call waits.
    A start waits for this lock, so it cannot open a second browser while
    the website login is still being written.
    """
    with desktop_lock():
        return flush_browser_locked(key)


def flush_browser_locked(key):
    profile, pid = flush_target(key)
    if profile is None:
        clear_flush_flag(key)
        return 0
    if not pid_alive(pid):
        clear_flush_flag(key)
        # Cookies are already in the master when that is the profile that
        # just exited. Copying a working copy over it would replace them.
        if not _is_master_profile(key, profile):
            writeback_screen_login(key)
        return 0
    owned = claim_flush(key)
    if not owned and flush_owner_gone(key):
        clear_flush_flag(key)
        owned = claim_flush(key)
    if owned:
        # A clean exit deletes cookies the site marked as session-only.
        # Write them into this profile first, then let the browser exit.
        persist_website_login(key)
        capture_page_login(key)
        log_signin(key, "stop: before quit")
        mark_flush_signaled(key)
        if not quit_browser(key, pid, profile):
            clear_flush_flag(key)
            return 0
    for _ in range(150):
        if not browser_pid(profile) and not pid_alive(pid):
            clear_flush_flag(key)
            if owned:
                log_signin(key, "stop: browser exited", browser=False)
            if not _is_master_profile(key, profile):
                writeback_screen_login(key)
            return 0
        # The first flush died before it could signal. This stop still has
        # to write the website login into the same profile.
        if not owned and flush_owner_gone(key):
            clear_flush_flag(key)
            if claim_flush(key):
                owned = True
                persist_website_login(key)
                capture_page_login(key)
                mark_flush_signaled(key)
                if not quit_browser(key, pid, profile):
                    clear_flush_flag(key)
                    return 0
        time.sleep(0.1)
    return 0


def quit_browser(key, pid, profile):
    """Quit Chromium the way a person quits it, so the cookie store is written.

    On SIGTERM Chromium ends as at a system logout (exit_type "SessionEnded"):
    preferences and tabs are saved, but the cookie database, which Chromium
    commits only every 30 seconds, is not. Cookies set or renewed shortly
    before the stop were lost, including the session cookies made persistent
    just above and sign-in cookies that sites such as Google keep rotating,
    and the next start came up signed out. Browser.close over CDP is a normal
    quit that writes them. SIGTERM stays the fallback.
    Returns False only when the browser could not be signaled at all.
    """
    asked = False
    try:
        version = http_json("127.0.0.1", chrome_debug_port(key), "/json/version")
        ws = version.get("webSocketDebuggerUrl") or ""
        if isinstance(ws, str) and ws.startswith("ws://"):
            with cdp_connection(ws) as conn:
                payload = json.dumps({"id": 1, "method": "Browser.close", "params": {}}).encode("utf-8")
                conn.sock.sendall(ws_client_frame(payload))
                asked = True
                try:
                    # The reply, or the socket closing as the browser exits.
                    ws_read(conn.sock, conn.pending)
                except (OSError, ValueError):
                    pass
    except (OSError, ValueError, TypeError, KeyError):
        pass
    if asked:
        for _ in range(100):
            if not browser_pid(profile) and not pid_alive(pid):
                return True
            time.sleep(0.1)
    try:
        os.kill(int(pid), 15)
    except (OSError, TypeError, ValueError):
        return False
    return True


SUPERVISED_BROWSER_ENV = "MACLAW_SUPERVISED_BROWSER"

# /usr/bin/chromium (Debian's launcher script) sources /etc/chromium.d/* before
# it starts the browser. Run as root without --no-sandbox Chromium exits at
# once, and with its default profile it would not be the agent's browser
# anyway. This hook sends every chromium start that is not the supervisor's
# own (panel launcher, application menu, xdg-open, x-www-browser,
# sensible-browser) to maclaw-browser, which joins the supervised browser.
CHROMIUM_HOOK = """# MaClaw desktop: written by /desktop_supervisor.py (install-browser).
# Every chromium start in this desktop joins the supervised browser that the
# agent drives over CDP: same profile, same login, one window list.
# The supervisor's own start sets MACLAW_SUPERVISED_BROWSER=1; an explicit
# --user-data-dir keeps a deliberate separate profile.
case " $* " in
  *" --user-data-dir"*) ;;
  *)
    if [ -z "${MACLAW_SUPERVISED_BROWSER:-}" ] && [ -n "${DISPLAY:-}" ] && [ -x /usr/bin/maclaw-browser ]; then
      exec /usr/bin/maclaw-browser "$@"
    fi
    ;;
esac
"""

SHARED_BROWSER_WRAPPER = """#!/bin/sh
# MaClaw desktop: open the desktop's one browser (the supervised Chromium the
# agent uses), focusing its window or opening the given URLs in it.
# Written by /desktop_supervisor.py (install-browser).
if [ -f /desktop_supervisor.py ]; then
  exec python3 /desktop_supervisor.py browser "$@"
fi
MACLAW_SUPERVISED_BROWSER=1 exec /usr/bin/chromium --no-sandbox --test-type "$@"
"""

BROWSER_SIGNIN_POLICY = '{"BrowserSignin": 0}\n'

# Fewer prompts and bubbles in front of what the agent works on. Downloads go
# to ~/Downloads of the desktop user without the save dialog; the person can
# still change a site's settings. "${home}" is a Chromium policy variable.
AGENT_BROWSER_POLICY = json.dumps({
    "TranslateEnabled": False,
    "PromptForDownloadLocation": False,
    "DownloadDirectory": "${home}/Downloads",
    "PasswordManagerEnabled": False,
    "AutofillAddressEnabled": False,
    "AutofillCreditCardEnabled": False,
    "DefaultNotificationsSetting": 2,
    "DefaultGeolocationSetting": 2,
    "VideoCaptureAllowed": False,
    "AudioCaptureAllowed": False,
    "DefaultSensorsSetting": 2,
    "DefaultSerialGuardSetting": 2,
    "DefaultWebUsbGuardSetting": 2,
    "DefaultWebBluetoothGuardSetting": 2,
    "DefaultLocalFontsSetting": 2,
    "DefaultWindowManagementSetting": 2,
    "DefaultBrowserSettingEnabled": False,
    "PromotionalTabsEnabled": False,
    # Debian Chromium opens Google for a new tab and the homepage. The
    # supervised start passes no URL, so those defaults are the page a
    # fresh desktop lands on. A blank page is not a site. Do not set
    # RestoreOnStartup here: a managed value overrides the owner's
    # "continue last session" preference.
    "NewTabPageLocation": "about:blank",
    "HomepageLocation": "about:blank",
    "HomepageIsNewTabPage": False,
    "HideRestoreDialogEnabled": True,
    # Public sites (e.g. JD's payment security widget on item.jd.com) probe
    # 127.0.0.1 / localhost, which triggers Chromium's Local Network Access
    # permission bubble ("wants to Access other apps and services on this
    # device [Block] [Allow]"). That native bubble sits outside the DOM and
    # blocks automated flows while also risking access to local desktop/CDP
    # ports. Block public->local probes silently by policy so no prompt pops
    # up; same-origin localhost pages still work normally.
    "LocalNetworkAccessRestrictionsEnabled": True,
    "LocalNetworkAccessBlockedForUrls": ["*"],
    "LocalNetworkBlockedForUrls": ["*"],
    "LoopbackNetworkBlockedForUrls": ["*"],
}, indent=2, sort_keys=True) + "\n"

# xfce4-notifyd draws popups over the screen the agent reads. It is not
# started with the session, and if a program starts it over D-Bus it stays
# in do-not-disturb (notifications are still logged).
NOTIFYD_AUTOSTART_OFF = """[Desktop Entry]
Type=Application
Name=Notification Daemon
Exec=/usr/lib/x86_64-linux-gnu/xfce4/notifyd/xfce4-notifyd
Hidden=true
X-XFCE-Autostart-Override=true
"""
NOTIFYD_DND = """<?xml version="1.0" encoding="UTF-8"?>

<channel name="xfce4-notifyd" version="1.0">
  <property name="do-not-disturb" type="bool" value="true"/>
  <property name="notification-log" type="bool" value="true"/>
</channel>
"""

BROWSER_MIME_TYPES = (
    "text/html",
    "application/xhtml+xml",
    "x-scheme-handler/http",
    "x-scheme-handler/https",
    "x-scheme-handler/about",
    "x-scheme-handler/unknown",
)


def write_if_changed(path, text, mode):
    path = Path(path)
    try:
        if path.exists() and path.read_text(encoding="utf-8") == text:
            if (path.stat().st_mode & 0o777) != mode:
                os.chmod(str(path), mode)
            return False
        path.parent.mkdir(parents=True, exist_ok=True)
        temporary = path.with_name("." + path.name + ".tmp")
        temporary.write_text(text, encoding="utf-8")
        os.chmod(str(temporary), mode)
        os.replace(str(temporary), str(path))
        return True
    except OSError:
        return False


def set_ini_value(path, section, key, value):
    """Set key=value in an ini-style file, keeping every other line."""
    path = Path(path)
    try:
        lines = path.read_text(encoding="utf-8").splitlines() if path.exists() else []
    except OSError:
        return False
    out, current, done, seen_section = [], None, False, section is None
    for line in lines:
        stripped = line.strip()
        if stripped.startswith("[") and stripped.endswith("]"):
            if current == section and not done:
                out.append("%s=%s" % (key, value))
                done = True
            current = stripped[1:-1]
            seen_section = seen_section or current == section
        elif current == section and stripped.split("=", 1)[0].strip() == key:
            if not done:
                out.append("%s=%s" % (key, value))
                done = True
            continue
        out.append(line)
    if not done:
        if not seen_section and section is not None:
            out.append("[%s]" % section)
        out.append("%s=%s" % (key, value))
    return write_if_changed(path, "\n".join(out) + "\n", 0o644)


# Bottom dock only: an app grid, then browser, terminal, files, home, and one
# pinned window switcher. Writer and Mousepad stay in the grid, not pinned.
# The home item opens the desktop user's folder, not a copied website or a
# second file manager. The grid and the switcher are not a taskbar.
CLEAN_DOCK_ITEMS = ("applications.dockitem", "maclaw-browser.dockitem", "xfce4-terminal.dockitem", "thunar.dockitem", "home.dockitem", "windows.dockitem")
APPS_ICON = "/usr/share/icons/hicolor/64x64/apps/maclaw-apps.png"
# Flat rounded icons painted by the supervisor. Absolute paths beat the
# system icon theme, so Plank and the app grid do not fall back to the old
# Chromium circle, orange folder arrow, or stacked-window glyph.
DOCK_ICON = {
    "apps": APPS_ICON,
    "browser": "/usr/share/icons/hicolor/64x64/apps/maclaw-browser.png",
    "terminal": "/usr/share/icons/hicolor/64x64/apps/maclaw-terminal.png",
    "files": "/usr/share/icons/hicolor/64x64/apps/maclaw-files.png",
    "home": "/usr/share/icons/hicolor/64x64/apps/maclaw-home.png",
    "windows": "/usr/share/icons/hicolor/64x64/apps/maclaw-windows.png",
}
APPS_LAUNCHER = """[Desktop Entry]
Type=Application
Name=应用
Comment=已安装的应用
Icon=%s
Exec=/desktop_supervisor.py apps
StartupWMClass=maclaw-apps
Terminal=false
NoDisplay=true
""" % APPS_ICON
HOME_LAUNCHER = """[Desktop Entry]
Type=Application
Name=主目录
Icon=%s
Exec=thunar /home/desktop
StartupWMClass=Thunar
Terminal=false
""" % DOCK_ICON["home"]
WINDOWS_LAUNCHER = """[Desktop Entry]
Type=Application
Name=窗口
Comment=切换、最小化或关闭已打开的窗口
Icon=%s
Exec=/desktop_supervisor.py windows
StartupWMClass=maclaw-windows
Terminal=false
NoDisplay=true
""" % DOCK_ICON["windows"]
TERMINAL_LAUNCHER = """[Desktop Entry]
Type=Application
Name=终端
Icon=%s
Exec=xfce4-terminal
StartupWMClass=Xfce4-terminal
Terminal=false
""" % DOCK_ICON["terminal"]
FILES_LAUNCHER = """[Desktop Entry]
Type=Application
Name=文件管理器
Icon=%s
Exec=thunar
StartupWMClass=Thunar
Terminal=false
""" % DOCK_ICON["files"]


# Same file the image copies to /etc/xdg/picom.conf. ensure() writes it again
# so a container from an older image gets the 16px clip without a rebuild.
# corner-radius only clips the composited picture; the excludes keep a
# maximized window, a fullscreen window, the dock and menus square.
PICOM_CONF = """# maclaw-gui:2: CPU-only compositor (Xvfb has no GPU).
# corner-radius is picom 9.1 (Debian bookworm). It only clips the
# composited window; maximized windows are excluded so they still fill
# the work area above the dock.
backend = "xrender";
corner-radius = 16;
rounded-corners-exclude = [
  "window_type = 'dock'",
  "window_type = 'desktop'",
  "window_type = 'dnd'",
  "window_type = 'tooltip'",
  "window_type = 'popup_menu'",
  "window_type = 'dropdown_menu'",
  "class_g = 'Plank'",
  "class_g = 'Zenity'",
  "_NET_WM_STATE@:32a *= '_NET_WM_STATE_MAXIMIZED_VERT'",
  "_NET_WM_STATE@:32a *= '_NET_WM_STATE_FULLSCREEN'"
];
vsync = false;
use-damage = true;
shadow = true;
shadow-radius = 14;
shadow-opacity = 0.28;
shadow-offset-x = -12;
shadow-offset-y = -10;
shadow-exclude = [
  "class_g = 'Plank'",
  "class_g = 'Zenity'",
  "class_g = 'fcitx'",
  "window_type = 'desktop'",
  "window_type = 'dock'",
  "window_type = 'dnd'",
  "_GTK_FRAME_EXTENTS@:c",
  "_NET_WM_STATE@:32a *= '_NET_WM_STATE_MAXIMIZED_VERT'"
];
# Short fades so screenshots settle quickly.
fading = true;
fade-in-step = 0.12;
fade-out-step = 0.12;
fade-delta = 8;
no-fading-openclose = false;
inactive-opacity = 1.0;
active-opacity = 1.0;
frame-opacity = 1.0;
detect-client-opacity = true;
detect-transient = true;
mark-wmwin-focused = true;
mark-ovredir-focused = true;
unredir-if-possible = false;
wintypes: {
  tooltip = { fade = true; shadow = false; };
  popup_menu = { shadow = true; };
  dropdown_menu = { shadow = true; };
  dock = { shadow = false; };
};
"""


def install_clean_dock(root=Path("/")):
    """Pin the bottom icons for a new image and an already running one.

    dconf's system db is the default only until the user database has the
    key. ensure() therefore also rewrites a text user dock list: Writer and
    Mousepad come off, and a person's own extra icons stay.
    """
    root = Path(root)
    system = root / "etc/dconf/db/local.d/10-maclaw-plank"
    if system.exists():
        set_ini_value(system, "net/launchpad/plank/docks/dock1", "dock-items", "[%s]" % ", ".join("'%s'" % item for item in CLEAN_DOCK_ITEMS))
        # MaClaw-Light is the rounded translucent bar. Transparent is square
        # and fully clear, which reads as no dock. An already running image
        # picks this up on the next ensure without a rebuild.
        set_ini_value(system, "net/launchpad/plank/docks/dock1", "theme", "'MaClaw-Light'")
        set_ini_value(system, "net/launchpad/plank/docks/dock1", "alignment", "'center'")
        set_ini_value(system, "net/launchpad/plank/docks/dock1", "position", "'bottom'")
        set_ini_value(system, "net/launchpad/plank/docks/dock1", "hide-mode", "'none'")
        set_ini_value(system, "net/launchpad/plank/docks/dock1", "zoom-enabled", "false")
        set_ini_value(system, "net/launchpad/plank/docks/dock1", "lock-items", "true")
    for home in (root / "etc/skel", root / "home/desktop"):
        apps = home / ".local/share/applications"
        launchers = home / ".config/plank/dock1/launchers"
        if not launchers.is_dir() and not (home / ".config").is_dir():
            continue
        write_if_changed(apps / "maclaw-home.desktop", HOME_LAUNCHER, 0o644)
        write_if_changed(launchers / "home.dockitem", "[PlankDockItemPreferences]\nLauncher=file:///home/desktop/.local/share/applications/maclaw-home.desktop\n", 0o644)
        write_if_changed(apps / "maclaw-windows.desktop", WINDOWS_LAUNCHER, 0o644)
        write_if_changed(launchers / "windows.dockitem", "[PlankDockItemPreferences]\nLauncher=file:///home/desktop/.local/share/applications/maclaw-windows.desktop\n", 0o644)
        write_if_changed(apps / "maclaw-apps.desktop", APPS_LAUNCHER, 0o644)
        write_if_changed(launchers / "applications.dockitem", "[PlankDockItemPreferences]\nLauncher=file:///home/desktop/.local/share/applications/maclaw-apps.desktop\n", 0o644)
        write_if_changed(apps / "maclaw-terminal.desktop", TERMINAL_LAUNCHER, 0o644)
        write_if_changed(launchers / "xfce4-terminal.dockitem", "[PlankDockItemPreferences]\nLauncher=file:///home/desktop/.local/share/applications/maclaw-terminal.desktop\n", 0o644)
        write_if_changed(apps / "maclaw-files.desktop", FILES_LAUNCHER, 0o644)
        write_if_changed(launchers / "thunar.dockitem", "[PlankDockItemPreferences]\nLauncher=file:///home/desktop/.local/share/applications/maclaw-files.desktop\n", 0o644)
        for stale in ("libreoffice-writer.dockitem", "org.xfce.mousepad.dockitem"):
            try:
                (launchers / stale).unlink()
            except OSError:
                pass
        user_db = home / ".config/dconf/user"
        if user_db.is_file():
            set_user_dock_items(user_db)
    ensure_dock_icons(root)
    return True


def reload_dock_icons(display):
    """Ask a running Plank to reread icons after the PNG files changed.

    Plank keeps the old pixbuf until it is signaled. One SIGHUP per process
    is enough; a missing dock is not an error and is not restarted here.
    """
    signaled = False
    for entry in PROC.iterdir():
        if not entry.name.isdigit():
            continue
        pid = int(entry.name)
        argv = proc_argv(pid)
        if not argv or os.path.basename(argv[0]) != "plank":
            continue
        try:
            raw = (entry / "environ").read_bytes().split(b"\0")
        except OSError:
            continue
        if ("DISPLAY=:%d" % display).encode() not in raw and ("DISPLAY=:%d.0" % display).encode() not in raw:
            continue
        try:
            os.kill(pid, signal.SIGHUP)
            signaled = True
        except OSError:
            continue
    return signaled


def clean_dock_list(value):
    """The pinned icons, plus anything the person added themselves.

    Writer and Mousepad were the old image default. They come off the bar.
    An icon the person pinned later stays, in the same order.
    """
    found = re.findall(r"'([^']+)'", value or "")
    dropped = {"libreoffice-writer.dockitem", "org.xfce.mousepad.dockitem"}
    kept = [item for item in found if item not in dropped and item not in CLEAN_DOCK_ITEMS]
    return "[%s]" % ", ".join("'%s'" % item for item in list(CLEAN_DOCK_ITEMS) + kept)


def set_user_dock_items(path):
    """Apply clean_dock_list to a text dconf dump.

    A binary user db is left alone: rewriting it needs the session dconf
    service, which a desktop start does not have yet. The system default
    and the launcher files still apply until that db has the key.
    """
    path = Path(path)
    try:
        text = path.read_text(encoding="utf-8")
    except (OSError, UnicodeError):
        return False
    if "dock-items" not in text or text.startswith("GVariant") or "\x00" in text:
        return False
    out = []
    for line in text.splitlines():
        if line.startswith("dock-items="):
            line = "dock-items=" + clean_dock_list(line.split("=", 1)[1])
        out.append(line)
    return write_if_changed(path, "\n".join(out) + "\n", 0o600)


def xfwm4_with_dock_margin(text, px=None):
    """Put the dock reserve into an xfwm4 channel, once.

    The close/minimize/maximize button layout and every other property stay.
    """
    px = DOCK_RESERVE_PX if px is None else int(px)
    prop = '    <property name="margin_bottom" type="int" value="%d"/>' % px
    if 'name="margin_bottom"' in text:
        return re.sub(r'[ \t]*<property name="margin_bottom" type="int" value="\d+"\s*/>', prop, text, count=1)
    closing = text.rfind("  </property>")
    if closing < 0:
        return text
    return text[:closing] + prop + "\n" + text[closing:]


def install_dock_margin(root=Path("/")):
    """Keep a maximized window above the dock on a new image and a running one.

    The system channel is the default until a user channel exists. A running
    session is updated over xfconf, which is what xfwm4 actually reads.
    """
    root = Path(root)
    path = root / "etc/xdg/xfce4/xfconf/xfce-perchannel-xml/xfwm4.xml"
    if path.exists():
        try:
            text = path.read_text(encoding="utf-8")
        except (OSError, UnicodeError):
            text = ""
        if text:
            write_if_changed(path, xfwm4_with_dock_margin(text), 0o644)
    if root != Path("/"):
        return
    reserve_dock_workarea(DISPLAY_MIN)


_dock_margin_set = set()
_dock_items_pinned = set()


def reserve_dock_workarea(display):
    """Tell this display's xfwm4 to stop maximized windows above the dock.

    Idempotent. A missing xfconf, or a window manager that is not up yet,
    is retried by the next watch. Does not start a panel or touch Plank.
    """
    try:
        display = int(display)
    except (TypeError, ValueError):
        return False
    if display in _dock_margin_set or shutil.which("xfconf-query") is None:
        return display in _dock_margin_set
    env = desktop_env(display)
    bus = Path("/tmp/.maclaw-dbus-%d" % display)
    if bus.exists():
        env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=%s" % bus
    try:
        code = subprocess.call(
            ["xfconf-query", "-c", "xfwm4", "-p", "/general/margin_bottom", "-n", "-t", "int", "-s", str(DOCK_RESERVE_PX)],
            env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=5,
        )
    except (OSError, subprocess.TimeoutExpired):
        return False
    if code == 0:
        _dock_margin_set.add(display)
        return True
    return False


def install_browser_integration(root=Path("/")):
    """Make the desktop's browser entries open the supervised browser.

    Idempotent and best effort: the image build runs it, and ensure() runs it
    again so containers created from an older image pick it up with the next
    supervisor copy. maclaw-gui:1 has no XFCE; the XFCE parts are skipped.
    """
    root = Path(root)
    install_clean_dock(root)
    install_dock_margin(root)
    # v1 has no compositor. Only rewrite picom when this image already has one.
    if (root / "etc/xdg/picom.conf").exists() or (root / "usr/bin/picom").exists():
        write_if_changed(root / "etc/xdg/picom.conf", PICOM_CONF, 0o644)
    write_if_changed(root / "usr/bin/maclaw-browser", SHARED_BROWSER_WRAPPER, 0o755)
    if (root / "etc/chromium.d").is_dir() or (root / "usr/bin/chromium").exists():
        write_if_changed(root / "etc/chromium.d/zz-maclaw-shared-browser", CHROMIUM_HOOK, 0o644)
        # Chromium without Google's API keys still offers "Allow Chromium
        # sign-in". With it on, every browser start signs the person out of
        # Google websites (Gmail, YouTube, accounts.google.com show "Signed
        # out") although the cookies were kept; other sites are not affected.
        # Turning browser sign-in off keeps the website login. Logging in to
        # Google websites still works.
        write_if_changed(root / "etc/chromium/policies/managed/maclaw-browser-signin.json", BROWSER_SIGNIN_POLICY, 0o644)
        write_if_changed(root / "etc/chromium/policies/managed/maclaw-agent.json", AGENT_BROWSER_POLICY, 0o644)
    if (root / "etc/xdg/autostart/xfce4-notifyd.desktop").exists():
        # Overrides the package entry by name from the user's autostart
        # directory, which XFCE reads first; the package file stays untouched.
        write_if_changed(root / "etc/skel/.config/autostart/xfce4-notifyd.desktop", NOTIFYD_AUTOSTART_OFF, 0o644)
        write_if_changed(root / "home/desktop/.config/autostart/xfce4-notifyd.desktop", NOTIFYD_AUTOSTART_OFF, 0o644)
        write_if_changed(root / "etc/xdg/xfce4/xfconf/xfce-perchannel-xml/xfce4-notifyd.xml", NOTIFYD_DND, 0o644)
    # XFCE "Preferred Applications": the panel's Web Browser launcher and
    # exo-open/xdg-open use this helper. chromium.desktop runs /usr/bin/chromium,
    # which the hook above routes to the shared browser.
    helpers = root / "etc/xdg/xfce4/helpers.rc"
    if helpers.exists():
        set_ini_value(helpers, None, "WebBrowser", "chromium")
    # xdg-mime / xdg-settings and GLib apps.
    # An allowed deep link ends at a no-op handler. Without one xdg-open
    # falls back to x-scheme-handler/unknown (chromium.desktop) and the
    # shared browser opens a junk tab for every deep link the page fires.
    write_if_changed(root / "usr/share/applications" / NOOP_PROTOCOL_DESKTOP_NAME, NOOP_PROTOCOL_DESKTOP, 0o644)
    for mimeapps in (root / "etc/xdg/mimeapps.list", root / "usr/share/applications/mimeapps.list"):
        if not (root / "usr/share/applications/chromium.desktop").exists():
            break
        for mime in BROWSER_MIME_TYPES:
            set_ini_value(mimeapps, "Default Applications", mime, "chromium.desktop")
        for scheme in BROWSER_EXCLUDED_SCHEMES:
            set_ini_value(mimeapps, "Default Applications", "x-scheme-handler/%s" % scheme, NOOP_PROTOCOL_DESKTOP_NAME)
    # Atril is the desktop PDF reader. System, new-user, and the live desktop
    # user all need the same default, or xdg-open still offers Chromium.
    if (root / "usr/share/applications/atril.desktop").exists():
        for mimeapps in (
            root / "etc/xdg/mimeapps.list",
            root / "etc/skel/.config/mimeapps.list",
            root / "home/desktop/.config/mimeapps.list",
        ):
            set_ini_value(mimeapps, "Default Applications", "application/pdf", "atril.desktop")


def shared_browser_key(env=None):
    """The user key whose desktop this process runs on, or ""."""
    env = os.environ if env is None else env
    raw = env.get("DISPLAY", "")
    try:
        display = int(raw.split(":", 1)[1].split(".", 1)[0])
    except (IndexError, ValueError):
        display = 0
    users = load_registry().get("users", {})
    owner = env.get("MACLAW_DESKTOP_KEY", "").strip()
    # A bot display joins that screen's working copy, not the owner's screen.
    if display and display != DISPLAY_MIN:
        for key, entry in users.items():
            try:
                if valid_key(key) and int(entry.get("display") or 0) == display:
                    return key
            except (TypeError, ValueError):
                continue
    if valid_key(owner) and owner in users:
        return owner
    for key, entry in users.items():
        try:
            if valid_key(key) and display and int(entry.get("display") or 0) == display:
                return key
        except (TypeError, ValueError):
            continue
    return ""


def browser_windows(env):
    """The shared browser's top-level windows, topmost first.

    Minimized windows count: they are not "visible" to xdotool, yet they are
    what the person expects the panel launcher to bring back. The window
    manager's client list tells real windows from Chromium's hidden helpers.
    """
    def run(args):
        return subprocess.run(args, env=env, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                              timeout=5).stdout.decode("ascii", "ignore")

    chromium = [int(w) for w in run(["xdotool", "search", "--class", "chromium"]).split() if w.isdigit()]
    try:
        stacking = [int(w, 16) for w in re.findall(r"0x[0-9a-fA-F]+", run(["xprop", "-root", "_NET_CLIENT_LIST_STACKING"]))]
    except (OSError, subprocess.SubprocessError):
        stacking = []
    if stacking:
        return [w for w in reversed(stacking) if w in chromium]
    return [int(w) for w in run(["xdotool", "search", "--onlyvisible", "--class", "chromium"]).split() if w.isdigit()]


def activate_browser_window(display, wait_seconds=3.0):
    """Raise the shared browser's window. False when there is none to raise."""
    if not shutil.which("xdotool"):
        return False
    env = os.environ.copy()
    env["DISPLAY"] = ":%d" % display
    deadline = time.time() + wait_seconds
    while True:
        try:
            windows = browser_windows(env)
        except (OSError, subprocess.SubprocessError):
            return False
        for window in windows:
            try:
                done = subprocess.run(["xdotool", "windowactivate", str(window)], env=env,
                                      stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=5)
            except (OSError, subprocess.SubprocessError):
                continue
            if done.returncode == 0:
                return True
        if time.time() >= deadline:
            return False
        time.sleep(0.3)


def open_shared_browser(args):
    """Panel launcher, menu, xdg-open: use the desktop's one browser.

    The supervised Chromium has the agent's CDP port and the website login.
    When it runs, a start with the same --user-data-dir only hands the URLs
    to it (Chromium's process singleton) and exits; with no URL its window is
    raised. When the person closed it, it is started again with the
    supervisor's flags, so CDP comes back too.
    """
    key = shared_browser_key()
    if not key:
        print("maclaw-browser: this display has no MaClaw desktop", file=sys.stderr)
        return 1
    entry = load_registry().get("users", {}).get(key) or {}
    display = int(entry.get("display") or DISPLAY_MIN)
    profile = profile_for(key, display)
    if profile is None:
        print("maclaw-browser: this display has no MaClaw desktop", file=sys.stderr)
        return 1
    started = False
    opened = next((item for item in profiles_of(key, display) if browser_pid(item)), None)
    if opened is None:
        with desktop_lock():
            ensure(key)
        started = True
        opened = profile
    urls = [arg for arg in args if arg and not arg.startswith("-")]
    if not urls and activate_browser_window(display, 5.0 if started else 1.0):
        return 0
    if started and not urls:
        return 0
    env = os.environ.copy()
    env[SUPERVISED_BROWSER_ENV] = "1"
    argv = [browser_bin(), "--no-sandbox", "--user-data-dir=%s" % opened, "--profile-directory=Default"] + browser_test_type_flags() + list(args)
    os.execvpe(argv[0], argv, env)
    return 0


def browser_bin():
    for name in ("chromium", "chromium-browser", "google-chrome"):
        found = shutil.which(name)
        if found:
            return found
    return "chromium"


def pid_alive(pid):
    try:
        pid = int(pid or 0)
    except (TypeError, ValueError):
        return False
    if pid <= 0:
        return False
    try:
        text = (PROC / str(pid) / "stat").read_text(encoding="utf-8")
    except OSError:
        return False
    # "pid (comm) state". A zombie still has a /proc entry and the old
    # command line, but it is not the browser that holds the website login.
    end = text.rfind(")")
    if end < 0 or end + 2 >= len(text):
        return False
    state = text[end + 2:].lstrip().split(" ", 1)[0]
    return state != "" and state != "Z"


def read_pids(key):
    """The pids recorded for this desktop since the container last started.

    pids.json lives on the desktop volume and outlasts docker stop. After the
    next docker start its numbers belong to other processes, so a file written
    before the restart (its "boot" differs) records nothing. Files from older
    supervisors have no "boot" and are still read.
    """
    pid_file = ROOT / key / "pids.json"
    try:
        data = json.loads(pid_file.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    if not isinstance(data, dict):
        return {}
    boot = data.pop("boot", None)
    if boot is not None and boot != container_boot():
        return {}
    return data


def write_pids(key, pids):
    home = ROOT / key
    home.mkdir(mode=0o700, exist_ok=True)
    data = {name: pid for name, pid in pids.items() if name != "boot" and pid}
    boot = container_boot()
    if boot:
        data["boot"] = boot
    tmp = home / "pids.json.tmp"
    tmp.write_text(json.dumps(data), encoding="utf-8")
    os.replace(str(tmp), str(home / "pids.json"))


def proc_stat_fields(pid):
    """Fields of /proc/<pid>/stat after "(comm)": state, ppid, ..."""
    try:
        text = (PROC / str(int(pid)) / "stat").read_text(encoding="utf-8")
    except (OSError, TypeError, ValueError):
        return []
    end = text.rfind(")")
    return text[end + 2:].split() if end >= 0 else []


def container_boot():
    """When this container started: the start time of its pid 1.

    It changes with every docker start, so it tells pids recorded in this run
    of the container from numbers left over from an earlier one.
    """
    fields = proc_stat_fields(1)
    # starttime is field 22 of stat, the 20th after "(comm)".
    return "b" + fields[19] if len(fields) > 19 else ""


def proc_argv(pid):
    try:
        raw = (PROC / str(int(pid)) / "cmdline").read_bytes()
    except (OSError, TypeError, ValueError):
        return []
    return [part.decode("utf-8", "replace") for part in raw.split(b"\0") if part]


def proc_on_panel_bus(pid, display):
    """The desktop taskbar the supervisor runs (its private bus), not a panel of the session."""
    try:
        raw = (PROC / str(int(pid)) / "environ").read_bytes()
    except (OSError, TypeError, ValueError):
        return False
    return ("DBUS_SESSION_BUS_ADDRESS=unix:path=%s" % bot_panel_bus(display)).encode() in raw.split(b"\0")


def proc_on_display(pid, display):
    try:
        raw = (PROC / str(int(pid)) / "environ").read_bytes()
    except (OSError, TypeError, ValueError):
        return False
    return ("DISPLAY=:%d" % display).encode() in raw.split(b"\0")


# Desktop parts found by command line. Chromium is found by its profile.
DESKTOP_PARTS = ("xvfb", "fluxbox", "dbus", "x11vnc", "vnc", "vgate", "proxy", "watch", "fcitx", "panel", "panelbus")


def desktop_part(pid, key, display):
    """Which part of this desktop the process is, or ""."""
    argv = proc_argv(pid)
    if not argv:
        return ""
    names = [os.path.basename(arg) for arg in argv[:2]]
    screen = ":%d" % display
    if names[0] == "Xvfb":
        return "xvfb" if len(argv) > 1 and argv[1] == screen else ""
    if names[0] == "x11vnc":
        return "x11vnc" if screen in argv else ""
    if names[0] == "dbus-daemon" and "--address=unix:path=%s" % bot_panel_bus(display) in argv:
        return "panelbus"
    if names[0] == "dbus-daemon":
        return "dbus" if "--address=unix:path=/tmp/.maclaw-dbus-%d" % display in argv else ""
    if names[0] in ("xfce4-session", "fluxbox") or "startxfce4" in names:
        return "fluxbox" if proc_on_display(pid, display) else ""
    if names[0] == "xfwm4" and display != DISPLAY_MIN:
        # A bot display runs only the window manager; the pid key stays
        # "fluxbox" (the window session) like the owner's desktop.
        return "fluxbox" if proc_on_display(pid, display) else ""
    if names[0] in ("xfce4-panel", BOT_DOCK_NAME) and (display != DISPLAY_MIN or proc_on_panel_bus(pid, display)):
        return "panel" if proc_on_display(pid, display) else ""
    if names[0] == "fcitx5" and display != DISPLAY_MIN:
        return "fcitx" if proc_on_display(pid, display) else ""
    if "websockify" in names:
        return "vnc" if "127.0.0.1:%d" % vnc_ws_port(display) in argv else ""
    if len(argv) >= 4 and names[1] == "desktop_supervisor.py":
        # The two gates belong to the owner's display. A bot display reuses
        # them by token, so stopping a bot must never adopt or kill them.
        if argv[2] == "gate" and argv[3] == str(VNC_GATE_PORT):
            return "vgate" if display == DISPLAY_MIN else ""
        if argv[2] == "gate" and argv[3] == str(proxy_port(display)):
            return "proxy" if display == DISPLAY_MIN else ""
        if argv[2] == "watch" and argv[3] == key:
            return "watch"
    return ""


def find_desktop_parts(key, display):
    """The running process of each desktop part, found by command line.

    A part can have several processes (websockify forks one per connection,
    startxfce4 runs xfce4-session); the outermost, oldest one is the part.
    """
    found = {}
    if not PROC.is_dir():
        return {}
    me = os.getpid()
    for entry in PROC.iterdir():
        if not entry.name.isdigit():
            continue
        pid = int(entry.name)
        if pid in (1, me) or not pid_alive(pid):
            continue
        part = desktop_part(pid, key, display)
        if part:
            found.setdefault(part, []).append(pid)
    parts = {}
    for part, pids in found.items():
        outer = [pid for pid in pids if proc_ppid(pid) not in pids] or pids
        outer.sort(key=proc_start_time)
        parts[part] = outer[0]
    return parts


def proc_ppid(pid):
    fields = proc_stat_fields(pid)
    try:
        return int(fields[1])
    except (IndexError, ValueError):
        return 0


def proc_start_time(pid):
    fields = proc_stat_fields(pid)
    try:
        return int(fields[19])
    except (IndexError, ValueError):
        return 0


def current_pids(key, display):
    """pids.json brought in line with the processes that really run.

    A recorded pid that is gone or is now another process is replaced by the
    running part, and a running part nobody recorded is adopted. The file is
    rewritten when anything changed.
    """
    pids = read_pids(key)
    found = None
    changed = False
    for part in DESKTOP_PARTS:
        pid = pids.get(part)
        if pid and pid_alive(pid) and desktop_part(pid, key, display) == part:
            continue
        if found is None:
            found = find_desktop_parts(key, display)
        if part in found:
            pids[part] = found[part]
            changed = True
        elif part in pids:
            del pids[part]
            changed = True
    browser = 0
    for profile in profiles_of(key, display):
        browser = browser_pid(profile)
        if browser:
            break
    if browser and pids.get("chromium") != browser:
        pids["chromium"] = browser
        changed = True
    if changed:
        write_pids(key, pids)
    return pids


def reap_children():
    """Collect exited children so they do not stay behind as zombies."""
    # os.WNOHANG exists only on POSIX. Windows has no zombies to reap: Popen
    # objects collect themselves, and waitpid(-1, ...) is unavailable.
    if not hasattr(os, "WNOHANG"):
        return
    while True:
        try:
            pid, _ = os.waitpid(-1, os.WNOHANG)
        except ChildProcessError:
            return
        except OSError:
            return
        if pid == 0:
            return


def desktop_token_for(key):
    """This key's gate token, or "" before the first ensure recorded one."""
    try:
        registry = load_registry()
        token = (registry.get("users", {}).get(key) or {}).get("token")
    except (OSError, ValueError):
        return ""
    return token if token and valid_key(token) else ""


def ensure_proxy(key, display):
    """Bring the CDP gate back without restarting the browser.

    The website login lives in the running Chromium. A dead gate only
    hides that browser from the agent.
    """
    pids = current_pids(key, display)
    if pid_alive(pids.get("proxy")):
        return
    token = desktop_token_for(key)
    if not token:
        return
    kill_pid(pids.get("proxy"))
    home = ROOT / key
    home.mkdir(mode=0o700, exist_ok=True)
    log = open(home / "desktop.log", "ab")
    chrome_port = chrome_cdp_port(display)
    proxy = spawn([sys.executable, __file__, "gate", str(proxy_port(display)), str(chrome_port), token], os.environ.copy(), log)
    pids["proxy"] = proxy.pid
    pids["proxy_code"] = supervisor_code()
    write_pids(key, pids)


def ensure_vnc(key, display):
    """Bring noVNC back without restarting the browser.

    The screen capture and the web client are a pair. A live websockify whose
    x11vnc has exited still looks healthy and leaves the login view black.
    """
    if shutil.which("x11vnc") is None or shutil.which("websockify") is None:
        return
    # Found by command line, so VNC processes nobody recorded are seen too.
    # Restarting beside them failed to bind the ports and dropped the view
    # every few seconds.
    pids = current_pids(key, display)
    if vnc_pair_alive(pids):
        return
    token = desktop_token_for(key)
    if not token:
        return
    kept_vgate = pids.get("vgate") if display == DISPLAY_MIN and pid_alive(pids.get("vgate")) else 0
    kill_pid(pids.get("vnc"))
    if not kept_vgate:
        kill_pid(pids.get("vgate"))
    kill_pid(pids.get("x11vnc"))
    home = ROOT / key
    home.mkdir(mode=0o700, exist_ok=True)
    log = open(home / "desktop.log", "ab")
    env = os.environ.copy()
    env["DISPLAY"] = ":%d" % display
    pair = start_vnc(env, log, display, token, with_gate=not kept_vgate)
    if pair is None:
        return
    record_vnc(pids, pair)
    if kept_vgate:
        pids["vgate"] = kept_vgate
    write_pids(key, pids)


def record_vnc(pids, pair):
    for name, proc in zip(("x11vnc", "vnc", "vgate"), pair):
        if proc is not None:
            pids[name] = proc.pid
        else:
            pids.pop(name, None)
    if pids.get("vgate"):
        pids["vgate_code"] = supervisor_code()


def vnc_pair_alive(pids):
    # Process liveness only. Opening the VNC port here drops the person's
    # login connection, and one refused probe used to restart a healthy view.
    return pid_alive(pids.get("x11vnc")) and pid_alive(pids.get("vnc")) and pid_alive(pids.get("vgate"))


def kill_pid(pid):
    try:
        pid = int(pid or 0)
    except (TypeError, ValueError):
        return
    if pid <= 0 or not (PROC / str(pid)).exists():
        return
    try:
        os.kill(pid, 15)
    except OSError:
        return
    for _ in range(20):
        if not (PROC / str(pid)).exists():
            return
        time.sleep(0.05)
    try:
        os.kill(pid, 9)
    except OSError:
        pass


def ensure_watch(key, display):
    """Keep the login view up while the browser is still running.

    A watcher keeps running the supervisor it was started with. After a
    deploy copied in a new desktop_supervisor.py, the old watcher would go on
    restarting VNC by its old rules, so it is replaced once by one that runs
    the current file.
    """
    pids = current_pids(key, display)
    code = supervisor_code()
    if pid_alive(pids.get("watch")) and pids.get("watch_code") == code:
        return
    kill_pid(pids.get("watch"))
    home = ROOT / key
    home.mkdir(mode=0o700, exist_ok=True)
    log = open(home / "desktop.log", "ab")
    proc = spawn([sys.executable, __file__, "watch", key, str(display)], os.environ.copy(), log)
    pids["watch"] = proc.pid
    pids["watch_code"] = code
    write_pids(key, pids)


def supervisor_code():
    """Short hash of this supervisor file, to tell old watchers from new."""
    try:
        return "c" + hashlib.sha256(Path(__file__).read_bytes()).hexdigest()[:16]
    except OSError:
        return ""


def watch_vnc(key, display):
    if not valid_key(key):
        return 2
    if is_bot_key(key):
        return watch_bot(key, display)
    started = time.time()
    checks = [20, 90]
    while desktop_running(key):
        # Whether a Google sign-in that came back from disk is still there
        # once the restored pages have talked to Google.
        if checks and time.time() - started >= checks[0]:
            log_signin(key, "running %ds" % checks.pop(0))
        try:
            dismiss_external_protocol_dialog(key, display)
        except Exception as exc:  # never break the watcher
            print("external dialog guard: %s" % exc, file=sys.stderr)
        lock_file = open(ROOT / "lock", "a", encoding="utf-8")
        try:
            fcntl.flock(lock_file, fcntl.LOCK_EX)
            if desktop_running(key):
                ensure_vnc(key, display)
                ensure_proxy(key, display)
                ensure_gates()
                keep_screen_awake(display)
                try:
                    ensure_bot_panel(key, display)
                except Exception as exc:  # never break the watcher
                    print("desktop panel: %s" % exc, file=sys.stderr)
        finally:
            fcntl.flock(lock_file, fcntl.LOCK_UN)
            lock_file.close()
        # VNC parts this watcher restarted are its children.
        reap_children()
        time.sleep(2)
    return 0


def start_vnc(env, log, display, token, with_gate=True):
    """Start noVNC when the image has it. A missing binary does not stop the desktop."""
    if shutil.which("x11vnc") is None:
        return None
    x11 = spawn(["x11vnc", "-display", ":%d" % display, "-nopw", "-localhost", "-forever", "-shared", "-rfbport", "5900"], env, log)
    web = None
    gate = None
    if shutil.which("websockify") is not None:
        web = spawn(["websockify", "--web", "/usr/share/novnc", "127.0.0.1:%d" % VNC_WEBSOCKIFY_PORT, "localhost:5900"], env, log)
        if with_gate:
            gate = spawn([sys.executable, __file__, "gate", str(VNC_GATE_PORT), str(VNC_WEBSOCKIFY_PORT), token], env, log)
        for _ in range(20):
            if port_open(VNC_GATE_PORT) and port_open(5900):
                break
            time.sleep(0.1)
    return x11, web, gate


def spawn(argv, env, log):
    return subprocess.Popen(argv, env=env, stdout=log, stderr=subprocess.STDOUT, start_new_session=True)


def wait_for(ready, label):
    for _ in range(80):
        if ready():
            return
        time.sleep(0.25)
    raise SystemExit(label + " did not start")


def port_open(port):
    try:
        sock = socket.create_connection(("127.0.0.1", port), 0.2)
    except OSError:
        return False
    sock.close()
    return True


def proxy_port(display):
    return 19000 + display


def reap(users, current):
    # Bot displays have their own idle stop and cap (evict_bots).
    running = [key for key in users if key != current and not is_bot_key(key) and desktop_running(key)]
    running.sort(key=lambda key: int(users[key].get("last_used") or 0))
    while len(running) + 1 > MAX_RUNNING:
        stop_desktop(running.pop(0))


def activity_stamp(key):
    """Newest CDP or noVNC activity file, in seconds. Missing files are ignored."""
    last = 0
    for name in ("activity", "human_input"):
        try:
            last = max(last, int((ROOT / key / name).stat().st_mtime))
        except OSError:
            pass
    return last


def print_idle(key):
    """One JSON line with how long this user's desktop has been idle.

    ensure() still writes last_used. Bot CDP / human_input refresh activity;
    mere noVNC/H.264 watching does not, so 正在观看 cannot block idle-sleep.
    """
    registry = load_registry()
    entry = (registry.get("users", {}) or {}).get(key) or {}
    last_used = int(entry.get("last_used") or 0)
    stamp = activity_stamp(key)
    if stamp > last_used:
        last_used = stamp
    print(json.dumps({
        "running": desktop_running(key),
        "idle_seconds": max(0, int(time.time()) - last_used) if last_used else 0,
        "known": bool(last_used),
    }))
    return 0


def stop_desktop(key):
    log_event("display_stop", key=key)
    # The audio forwarder is not a pid in pids.json: it is an ffmpeg child of
    # this process, plus a daemonized PulseAudio. Stop both before the screen
    # is torn down so an idle desktop does not keep capturing audio.
    try:
        entry = (load_registry().get("users", {}) or {}).get(key) or {}
        display = int(entry.get("display") or 0)
    except (TypeError, ValueError, OSError):
        display = 0
    if DISPLAY_MIN <= display <= DISPLAY_MAX:
        stop_desktop_audio(display)
        stop_clipboard_servers(display)
    # Write cookies and tabs before the process is gone. The next start of
    # this same profile then still has the website login.
    flush_browser(key)
    browser_gone = not any(browser_pid(profile) for profile in profiles_of(key))
    pid_file = ROOT / key / "pids.json"
    if not pid_file.exists():
        return
    # Only pids from this run of the container: older numbers are now other
    # processes.
    pids = read_pids(key)
    # The idle stop runs inside this display's watcher: signaling "watch"
    # ends this very process, so it goes last or the parts after it in
    # pids.json (dock, its bus, websockify) were left running.
    for name, pid in sorted(pids.items(), key=lambda item: item[0] == "watch"):
        if not isinstance(pid, int):
            continue
        # The browser was already asked to exit. Signaling it again, or
        # closing its display first, aborts the cookie write.
        if name in ("chromium", "xvfb", "fluxbox", "dbus") and not browser_gone:
            continue
        if name in ("chromium", "proxy", "vgate"):
            continue
        if name == "watch" and pid == os.getpid():
            continue
        try:
            os.kill(int(pid), 15)
        except (OSError, TypeError, ValueError):
            pass
    if not browser_gone:
        return
    gates = {}
    if key == owner_key():
        for name in ("proxy", "vgate"):
            pid = pids.get(name)
            if isinstance(pid, int) and pid_alive(pid) and desktop_part(pid, key, DISPLAY_MIN) == name:
                gates[name] = pid
                if pids.get(name + "_code"):
                    gates[name + "_code"] = pids[name + "_code"]
    if gates:
        write_pids(key, gates)
        return
    try:
        pid_file.unlink()
    except OSError:
        pass


def load_registry():
    path = ROOT / "registry.json"
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {"users": {}}
    if not isinstance(data.get("users"), dict):
        data["users"] = {}
    return data


def save_registry(registry):
    path = ROOT / "registry.json"
    temporary = path.with_suffix(".json.tmp")
    temporary.write_text(json.dumps(registry), encoding="utf-8")
    os.replace(temporary, path)


def pipe(left, right, watch=None):
    try:
        while True:
            data = left.recv(65536)
            if not data:
                break
            if watch is not None:
                watch.feed(data)
            right.sendall(data)
    except OSError:
        pass
    # shutdown() before close(): the opposite pipe thread is blocked in
    # recv() on these sockets, and a bare close() from this thread neither
    # wakes it nor sends FIN while that recv holds the file. websockify then
    # never sees the viewer leave and its per-connection child lives forever
    # (seen live: 16 children, one real viewer).
    for item in (left, right):
        try:
            item.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass
        try:
            item.close()
        except OSError:
            pass


def tcp_keepalive(sock, idle=60, interval=15, count=4):
    """Let the kernel fail a silently-dead peer instead of blocking recv forever.

    A gate relay deliberately sits quiet for hours on idle noVNC/CDP/H.264
    sessions, so an app-level timeout cannot tell "quiet" from "gone". A
    peer that vanishes without FIN/RST (laptop suspend, dropped wifi, dead
    NAT entry) leaves recv() blocked forever: the pipe thread, its
    GATE_MAX_CONNECTIONS slot, and every downstream subscriber leak — a
    dead /h264 viewer even keeps the shared ffmpeg encoding for nobody and
    holds one of the four H264_MAX_STREAMS slots. After <idle> silent
    seconds the kernel probes every <interval> and errors the socket after
    <count> misses, which unblocks recv and frees the whole chain. Live
    idle peers answer the probes at TCP level, so only genuinely dead
    connections are reaped.
    """
    try:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1)
        for name, value in (("TCP_KEEPIDLE", idle), ("TCP_KEEPINTVL", interval), ("TCP_KEEPCNT", count)):
            option = getattr(socket, name, None)
            if option is not None:
                sock.setsockopt(socket.IPPROTO_TCP, option, value)
    except OSError:
        pass


def note_gate_activity():
    """An owner CDP or noVNC connection counts as activity.

    Bot connections already touch their own activity file. The token is not
    written into the file or the log. print_idle reads the mtime.
    """
    key = owner_key()
    if key:
        touch_bot_file(key, "activity")


GATE_MAX_CONNECTIONS = 64
_gate_connections = threading.BoundedSemaphore(GATE_MAX_CONNECTIONS)


def start_gate_connection(client, listen_port, target_port, token):
    if not _gate_connections.acquire(blocking=False):
        return False
    def run():
        try:
            gate_connection(client, listen_port, target_port, token)
        finally:
            _gate_connections.release()
    try:
        threading.Thread(target=run, daemon=True).start()
    except RuntimeError:
        _gate_connections.release()
        return False
    return True


def serve_gate(listen_port, target_port, token):
    """Token-checked TCP gate for the container's published browser ports.

    Each connection must open with an HTTP request carrying a valid
    Authorization: Bearer token; the connection is then piped raw so both the
    CDP JSON endpoints and WebSocket upgrades pass through unchanged. The
    token travels as URL userinfo from desktopd and is attached by the Hub
    noVNC proxy, so an unauthenticated peer on the Docker host network can no
    longer drive a logged-in browser or watch its screen.
    """
    server = socket.socket()
    server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    server.bind(("0.0.0.0", listen_port))
    server.listen(32)

    while True:
        try:
            client, _ = server.accept()
        except OSError:
            continue
        # One thread per connection: the header read (10s), a bot's first
        # noVNC start and the upstream connect retry (10s) must not hold up
        # every other CDP or noVNC client on this gate. The global bound keeps
        # unauthenticated peers from exhausting the container's threads.
        if not start_gate_connection(client, listen_port, target_port, token):
            client.close()


def gate_connection(client, listen_port, target_port, token):
    """Authorize one gate connection, then pipe it to its local port."""
    reap_children()
    try:
        head = read_request_head(client)
        if head is not None and listen_port == VNC_GATE_PORT and h264_path(head):
            if h264_path(head) == "/audio":
                # Sound rides the same gate and the same token as the picture.
                serve_audio(client, head, token)
                return
            if h264_enabled():
                serve_h264(client, head, token)
                return
            if h264_path(head) == "/h264.html":
                # Flag off: hand the GUI's new-player URL its noVNC page.
                h264_redirect_to_vnc(client, head)
                return
        route = None
        if head is not None:
            if owner_gate_authorized(head, token):
                route = (target_port, "")
            else:
                route = bot_gate_route(listen_port, request_bearer(head))
        if route is None:
            client.close()
            return
        target, bot = route
        remote = None
        for _ in range(40):
            try:
                remote = socket.create_connection(("127.0.0.1", target), 1)
                break
            except OSError:
                time.sleep(0.25)
        if remote is None:
            client.close()
            return
        # read_request_head leaves a 10s timeout on the client and
        # create_connection leaves its connect timeout on the remote.
        # Both must go: an idle noVNC screen or a quiet CDP session is
        # normal, and the relay has to sit there silently for hours.
        client.settimeout(None)
        remote.settimeout(None)
        # Hours of silence are normal, but a peer that vanished without
        # FIN must not pin the connection slot (and, for /h264, the shared
        # encoder and a stream slot) forever — keepalive reaps it.
        tcp_keepalive(client)
        remote.sendall(head)
        watch = None
        if bot:
            if listen_port == VNC_GATE_PORT:
                # VNC/H.264 watch: no activity stamp. Input still marks human_input.
                watch = BotTraffic(bot, sniff_input=True)
            else:
                # Bot CDP is real desktop work — counts as activity.
                touch_bot_file(bot, "activity")
                watch = BotTraffic(bot, sniff_input=False)
        else:
            # Owner CDP / control paths still count; pure VNC watch does not.
            if listen_port != VNC_GATE_PORT:
                note_gate_activity()
        def relay_client():
            try:
                pipe(client, remote, watch)
            finally:
                # Input is sniffed on this direction only. Releasing from this
                # thread's own finally means every feed() has finished, so a
                # late chunk cannot stamp human_input back after the clear.
                if watch is not None and watch.saw_input and bot:
                    release_human_occupancy(bot)
        threading.Thread(target=relay_client, daemon=True).start()
        pipe(remote, client)
    except OSError:
        try:
            client.close()
        except OSError:
            pass

def read_request_head(client, limit=16384, timeout=10):
    """Read up to the end of the HTTP request header block.

    Returns every byte received so far — a body arriving with the same recv is
    forwarded along with the head when the caller relays the connection.
    """
    client.settimeout(timeout)
    chunks = []
    size = 0
    while size <= limit:
        try:
            data = client.recv(4096)
        except OSError:
            return None
        if not data:
            return None
        chunks.append(data)
        size += len(data)
        if b"\r\n\r\n" in data or b"\n\n" in data:
            return b"".join(chunks)
    return None


def request_bearer(head):
    """The Bearer credential of an HTTP request head, or ""."""
    try:
        text = head.decode("latin-1")
    except UnicodeDecodeError:
        return ""
    for line in text.split("\n")[1:]:
        if line.strip() == "":
            break
        name, _, value = line.partition(":")
        if name.strip().lower() != "authorization":
            continue
        scheme, _, credential = value.strip().partition(" ")
        return credential.strip() if scheme.lower() == "bearer" else ""
    return ""


def request_authorized(head, token):
    try:
        text = head.decode("latin-1")
    except UnicodeDecodeError:
        return False
    lines = text.split("\n")
    for line in lines[1:]:
        if line.strip() == "":
            break
        name, _, value = line.partition(":")
        if name.strip().lower() != "authorization":
            continue
        scheme, _, credential = value.strip().partition(" ")
        if scheme.lower() != "bearer":
            return False
        return hmac.compare_digest(credential.strip(), token)
    return False


def owner_gate_authorized(head, gate_token):
    """Owner access uses the registry's current token once an owner exists.

    The shared gates outlive owner desktop stops. Rotating or rebuilding the
    registry token must not require killing those gates (and every bot viewer
    behind them) merely because the token baked into their argv is old.
    """
    credential = request_bearer(head)
    if not credential:
        return False
    owner = owner_key()
    if not owner:
        return hmac.compare_digest(credential, gate_token)
    entry = (load_registry().get("users", {}) or {}).get(owner)
    if not isinstance(entry, dict):
        return False
    current = entry.get("token")
    return isinstance(current, str) and valid_key(current) and hmac.compare_digest(current, credential)



# ---------------------------------------------------------------------------
# H.264 desktop stream with input (on by default).
#
# Unless MACLAW_DESKTOP_H264=off (or 0/false/no), the noVNC gate (6080) answers
# GET /h264.html (the player) and a WebSocket upgrade on /h264. A Hub or
# desktopd tunnel prefix is kept in front of the path; only the last segment
# counts. The gate token is the same one noVNC uses (Authorization: Bearer,
# attached by desktopd/Hub) and selects the screen: the owner's display or a
# bot's display. With the flag off, /h264.html redirects to the noVNC page
# named in its "vnc" query value, so a GUI that asks for the new player still
# gets a picture.
#
# Wire format ("maclaw-h264/1", one WebSocket, docs/desktop-h264-takeover.md):
#   server -> client binary: u32 BE header length, u32 BE payload length,
#     JSON header {seq, key, ts, codec, w, h}, H.264 Annex B access unit
#     (SPS/PPS in front of every IDR). With ?mse=1 the binary messages are
#     fragmented MP4 instead, for a Media Source player (one frame later).
#   server -> client text: hello (with display_state), display_state, lease,
#     clipboard, input_error.
#   client -> server text: input {seq, events}, frame_ack,
#     request_keyframe {reason?}, clipboard_set, clipboard_get.
#
# Annex B viewers share one ffmpeg per display and start from its cached
# keyframe chain. ffmpeg's mpdecimate drops frames that did not change and the
# output is variable frame rate, so an idle screen sends almost nothing. The
# encoder writes FLV, whose tags carry exact frame sizes with no muxer delay.
# When one viewer falls behind (queued frames or unacknowledged frames pile
# up) its deltas are dropped; resynchronization atomically replays the cached
# GOP for that viewer or waits for the encoder's next periodic IDR. Consumer
# loss is never a reason to restart the shared capture.
#
# Input is injected through one XTEST connection per display, spoken directly
# over the X11 socket (no python-xlib needed, so older images work too).
# Input is accepted only on the owner's own screen, or on a bot's screen while
# a takeover is open. One viewer holds the input lease at a time; the lease
# lapses INPUT_LEASE_SECONDS after that viewer's last input, and keys and
# buttons it left pressed are released when the lease moves or lapses. A
# person's input marks the screen's human_input file, which ctl bot_state
# reports as lease "human" so the bot yields.
#
# Written for MaClaw. Ideas from trycua/cua's public protocol docs
# (MEDIA.md, PRESENCE.md); no cua code was used.

H264_MAX_STREAMS = 4
H264_DEFAULT_FPS = 20
# 10-31 papers: a takeover viewer at 30 fps with no frame dropping kept a
# 1.5-CPU bot container at ~107% while the person only watched, and bot steps
# timed out at 90-100 s. 25 fps with a light mpdecimate sends every moving
# pointer, caret, or scroll frame while skipping truly identical still frames.
H264_INTERACTIVE_FPS = 25
H264_MAX_FPS = 30
H264_GOP_SECONDS = 2
H264_KEEPALIVE_SECONDS = 1
H264_MAX_QUEUED = 3
# MSE chunks are pipe-sized byte ranges (up to ~64KB), not per-frame items —
# the item cap above tolerates under ~200KB of send stall, which a viewer on a
# tunnelled mobile link hits routinely. Bound the backlog by bytes instead.
H264_MAX_QUEUED_MSE_BYTES = 4 * 1024 * 1024
H264_MAX_INFLIGHT = 12
H264_IDR_WAIT_SECONDS = 1.0
H264_LINGER_SECONDS = 3.0
# A consumer resync never restarts the shared encoder. Recovery replays at
# most one complete encoder GOP (bounded by the keyframe interval); anything
# longer is closer to the next periodic IDR than to a useful retransmission.
H264_RESYNC_REPLAY_MAX = H264_MAX_FPS * H264_GOP_SECONDS
H264_RESYNC_SECONDS = 2.0
INPUT_LEASE_SECONDS = 5
_h264_streams = threading.BoundedSemaphore(H264_MAX_STREAMS)


def h264_enabled(env=None):
    env = os.environ if env is None else env
    # On unless explicitly disabled (off/0/false/no).
    return str(env.get("MACLAW_DESKTOP_H264", "")).strip().lower() not in ("0", "off", "false", "no")


def h264_fps(env=None):
    env = os.environ if env is None else env
    try:
        value = int(str(env.get("MACLAW_DESKTOP_H264_FPS", "")).strip() or H264_DEFAULT_FPS)
    except ValueError:
        value = H264_DEFAULT_FPS
    return max(5, min(H264_MAX_FPS, value))


def request_target(head):
    """(method, path) of an HTTP request head."""
    try:
        line = head.decode("latin-1").split("\n", 1)[0].strip()
    except UnicodeDecodeError:
        return "", ""
    parts = line.split(" ")
    if len(parts) < 2:
        return "", ""
    return parts[0].upper(), urlsplit(parts[1]).path


def request_query(head):
    try:
        line = head.decode("latin-1").split("\n", 1)[0].strip()
    except UnicodeDecodeError:
        return {}
    parts = line.split(" ")
    if len(parts) < 2:
        return {}
    return {key: values[-1] for key, values in parse_qs(urlsplit(parts[1]).query).items()}


def request_header(head, wanted):
    try:
        text = head.decode("latin-1")
    except UnicodeDecodeError:
        return ""
    for line in text.split("\n")[1:]:
        if line.strip() == "":
            break
        name, _, value = line.partition(":")
        if name.strip().lower() == wanted:
            return value.strip()
    return ""


def h264_requested(head, env=None):
    if not h264_enabled(env):
        return False
    return h264_path(head) != ""


def h264_path(head):
    """"/h264", "/h264.html", "/audio" or "". A Hub or desktopd tunnel prefix is
    kept in front of the path, so only the last segment counts."""
    _, path = request_target(head)
    last = "/" + path.rsplit("/", 1)[-1]
    return last if last in ("/h264", "/h264.html", "/audio") else ""


def serve_audio(client, head, owner_token):
    """Stream this display's sound card to the browser, Opus in a WebM stream.

    It rides the same token-checked gate as /h264, so audio opens no new port
    and a viewer without the desktop token gets nothing. ffmpeg reads the
    monitor of the null sink ensure_audio created; without a sound card the
    endpoint answers 404 and the player simply stays silent.
    """
    try:
        if h264_screen(request_bearer(head), owner_token) is None:
            client.sendall(b"HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            return
        display = h264_display(request_bearer(head), owner_token)
        server = ensure_audio(display) if isinstance(display, int) else ""
        if not server or shutil.which("ffmpeg") is None:
            client.sendall(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            return
        client.sendall(b"HTTP/1.1 200 OK\r\nContent-Type: audio/webm\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n")
        env = os.environ.copy()
        env["PULSE_SERVER"] = server
        proc = subprocess.Popen(
            ["ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin",
             "-f", "pulse", "-i", "maclaw.monitor",
             "-c:a", "libopus", "-b:a", "64k", "-frame_duration", "20",
             "-f", "webm", "-cluster_time_limit", "200", "pipe:1"],
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, stdin=subprocess.DEVNULL, env=env)
        try:
            register_audio_forwarder(display, proc)
            while True:
                chunk = proc.stdout.read(8192)
                if not chunk:
                    break
                client.sendall(chunk)
        finally:
            # The viewer left, or stop_desktop_audio already signaled this
            # child. Either way wait for it: kill() alone leaves a zombie
            # until this process exits, and a second signal on a dead pid
            # is ignored.
            try:
                proc.terminate()
            except OSError:
                pass
            try:
                proc.wait(timeout=2)
            except subprocess.TimeoutExpired:
                try:
                    proc.kill()
                except OSError:
                    pass
                try:
                    proc.wait(timeout=1)
                except (subprocess.TimeoutExpired, OSError):
                    pass
            except OSError:
                pass
            unregister_audio_forwarder(display, proc)
    except (OSError, ValueError):
        pass
    finally:
        try:
            client.close()
        except OSError:
            pass


def h264_fallback_location(head):
    """The sibling noVNC page named by ?vnc=, or "" when it is not one.

    Only a relative "vnc.html?..." is accepted, so this is never an open
    redirect."""
    target = str(request_query(head).get("vnc") or "")
    if not target.startswith("vnc.html") or any(ch in target for ch in "\r\n\\") or "//" in target:
        return ""
    return target


def h264_redirect_to_vnc(client, head):
    location = h264_fallback_location(head) or "vnc.html?autoconnect=1&resize=scale"
    try:
        client.sendall(("HTTP/1.1 302 Found\r\nLocation: %s\r\nCache-Control: no-store\r\n"
                        "Content-Length: 0\r\nConnection: close\r\n\r\n" % location).encode("latin-1"))
    except OSError:
        pass
    try:
        client.close()
    except OSError:
        pass


def h264_screen(credential, owner_token):
    """(display, key, owner) a gate token may watch, or None."""
    if not credential:
        return None
    owner = owner_key()
    users = load_registry().get("users", {}) or {}
    for key, entry in users.items():
        if not isinstance(entry, dict):
            continue
        token = entry.get("token")
        if not isinstance(token, str) or not valid_key(token) or not hmac.compare_digest(token, credential):
            continue
        try:
            display = int(entry.get("display") or 0)
        except (TypeError, ValueError):
            return None
        if not DISPLAY_MIN <= display <= DISPLAY_MAX:
            return None
        # ensure_gates stores the owner's gate token in the registry too, so
        # the owner's own entry matches here and must keep owner rights.
        return display, str(key), bool(owner) and str(key) == owner
    if not owner and owner_token and hmac.compare_digest(credential, owner_token):
        return DISPLAY_MIN, "", True
    return None


def h264_display(credential, owner_token):
    """The display a gate token may watch, or None."""
    screen = h264_screen(credential, owner_token)
    return screen[0] if screen else None


def x_display_running(key, display):
    """The X screen itself is up, whether or not Chromium currently is."""
    try:
        pid = read_pids(key).get("xvfb")
        if pid_alive(pid) and desktop_part(pid, key, display) == "xvfb":
            return True
        return bool(find_desktop_parts(key, display).get("xvfb"))
    except OSError:
        return False


def h264_input_allowed(key, owner):
    """The owner's own screen takes input; a bot's only while the person has
    it (takeover)."""
    if owner:
        return True
    return bool(key) and takeover_state(key) is not None


def h264_ffmpeg_argv(display, size, fps=H264_DEFAULT_FPS, mse=False, interactive=False, out_size=None):
    # mpdecimate max: at most about a second of dropped frames in a row, so
    # an idle screen still emits a tiny frame soon after each keyframe interval.
    # FLV for the Annex B stream (no muxer delay, see FlvToAnnexB); the MSE
    # fallback needs fragmented MP4, which arrives one frame late.
    # out_size: mobile viewers ask for a narrower stream (the ?w= query);
    # x11grab still grabs the full display, the scale filter shrinks the
    # encode so a slow link carries a fraction of the bytes.
    if mse:
        container = ["-movflags", "empty_moov+default_base_moof+frag_every_frame", "-f", "mp4"]
    else:
        container = ["-f", "flv"]
    keepalive = fps * H264_KEEPALIVE_SECONDS
    decimate = ("mpdecimate=hi=32:lo=16:frac=0.05:max=%d" % keepalive) if interactive else ("mpdecimate=hi=512:lo=256:frac=0.25:max=%d" % keepalive)
    filters = decimate + ",format=yuv420p"
    scale_flags = []
    if out_size and out_size != size:
        filters = "scale=%s,%s" % (out_size.replace("x", ":"), filters)
        scale_flags = ["-sws_flags", "fast_bilinear"]
    return [
        "ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin",
        "-f", "x11grab", "-draw_mouse", "1", "-framerate", str(fps),
        "-video_size", size, "-i", ":%d" % display,
        # A person driving the screen needs every frame: mpdecimate drops
        # small changes (a moving pointer, a caret), which reads as lag.
        "-vf", filters,
    ] + scale_flags + [
        "-fps_mode", "vfr",
        "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
        "-profile:v", "baseline", "-level", "4.1", "-g", str(fps * H264_GOP_SECONDS), "-bf", "0",
        # x264 counts -g in encoded frames. mpdecimate removes most of them on
        # a still screen, so -g alone stretches the wall-clock IDR interval to
        # tens of seconds and a viewer that lost its reference chain sits on a
        # black canvas. Force keyframes by presentation time instead; the first
        # frame mpdecimate lets through after each interval becomes the IDR.
        "-force_key_frames", "expr:gte(t,n_forced*%d)" % H264_GOP_SECONDS,
        "-crf", "28", "-maxrate", "6M", "-bufsize", "3M",
        "-flush_packets", "1",
    ] + container + ["pipe:1"]


def ws_server_frame(payload, opcode=0x82):
    length = len(payload)
    header = bytearray([opcode])
    if length < 126:
        header.append(length)
    elif length < 65536:
        header.append(126)
        header.extend(struct.pack(">H", length))
    else:
        header.append(127)
        header.extend(struct.pack(">Q", length))
    return bytes(header) + payload


def ws_accept_key(key):
    digest = hashlib.sha1((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode("latin-1")).digest()
    return base64.b64encode(digest).decode("ascii")


def h264_video_message(header, payload):
    """One binary video message: u32 BE header length, u32 BE payload length,
    JSON header, payload."""
    head = json.dumps(header, separators=(",", ":")).encode("utf-8")
    return struct.pack(">II", len(head), len(payload)) + head + payload


# --- FLV -> Annex B ------------------------------------------------------------
#
# The encoder's output container is FLV: every video tag is one access unit
# with its size up front, and the muxer writes it the moment it is encoded.
# (Fragmented MP4 holds each frame until the next one arrives, because the
# sample duration is part of the fragment; with an idle, variable frame rate
# screen that delayed every change by up to two seconds.)


def avcc_config(avcc):
    """(codec string, length size, [SPS..], [PPS..]) of an avcC record."""
    if len(avcc) < 7:
        raise ValueError("short avcC")
    codec = "avc1.%02X%02X%02X" % (avcc[1], avcc[2], avcc[3])
    length_size = (avcc[4] & 3) + 1
    offset = 5
    count = avcc[offset] & 0x1F
    offset += 1
    sps = []
    for _ in range(count):
        size = struct.unpack_from(">H", avcc, offset)[0]
        sps.append(bytes(avcc[offset + 2:offset + 2 + size]))
        offset += 2 + size
    pps = []
    count = avcc[offset]
    offset += 1
    for _ in range(count):
        size = struct.unpack_from(">H", avcc, offset)[0]
        pps.append(bytes(avcc[offset + 2:offset + 2 + size]))
        offset += 2 + size
    return codec, length_size, sps, pps


class FlvToAnnexB:
    """Turns the encoder's FLV stream into Annex B access units, each
    complete the moment its tag is."""

    def __init__(self):
        self.buffer = bytearray()
        self.header_done = False
        self.codec = ""
        self.length_size = 4
        self.parameter_sets = b""

    def feed(self, data):
        """Append encoder bytes; returns [(annexb, keyframe)] completed."""
        self.buffer.extend(data)
        frames = []
        if not self.header_done:
            if len(self.buffer) < 9:
                return frames
            if bytes(self.buffer[:3]) != b"FLV":
                raise ValueError("not FLV")
            skip = struct.unpack_from(">I", self.buffer, 5)[0] + 4
            if len(self.buffer) < skip:
                return frames
            del self.buffer[:skip]
            self.header_done = True
        while len(self.buffer) >= 11:
            kind = self.buffer[0]
            size = int.from_bytes(self.buffer[1:4], "big")
            if len(self.buffer) < 11 + size + 4:
                break
            body = bytes(self.buffer[11:11 + size])
            del self.buffer[:11 + size + 4]
            if kind == 9 and len(body) >= 5 and body[0] & 0x0F == 7:
                frame = self._video(body)
                if frame is not None:
                    frames.append(frame)
        return frames

    def _video(self, body):
        packet = body[1]
        if packet == 0:
            codec, self.length_size, sps, pps = avcc_config(body[5:])
            self.codec = codec
            self.parameter_sets = b"".join(b"\x00\x00\x00\x01" + nal for nal in sps + pps)
            return None
        if packet != 1 or not self.codec:
            return None
        annexb, key, has_ps = self._annexb(body[5:])
        if not annexb:
            return None
        if key and not has_ps:
            annexb = self.parameter_sets + annexb
        return annexb, key

    def _annexb(self, sample):
        out = bytearray()
        key = False
        has_ps = False
        offset = 0
        size_len = self.length_size
        while offset + size_len <= len(sample):
            size = int.from_bytes(sample[offset:offset + size_len], "big")
            offset += size_len
            nal = sample[offset:offset + size]
            offset += size
            if not nal:
                continue
            kind = nal[0] & 0x1F
            if kind == 5:
                key = True
            elif kind in (7, 8):
                has_ps = True
            out += b"\x00\x00\x00\x01" + nal
        return bytes(out), key, has_ps


# --- XTEST over the raw X11 socket -------------------------------------------

# KeyboardEvent.code -> X keysym. Physical keys only: the person's layout and
# IME stay on their side, the guest's (fcitx) on the desktop.
KEYSYM_BY_CODE = {
    "Escape": 0xFF1B, "Tab": 0xFF09, "CapsLock": 0xFFE5, "Enter": 0xFF0D,
    "Backspace": 0xFF08, "Space": 0x20, "Minus": 0x2D, "Equal": 0x3D,
    "BracketLeft": 0x5B, "BracketRight": 0x5D, "Backslash": 0x5C,
    "Semicolon": 0x3B, "Quote": 0x27, "Backquote": 0x60, "Comma": 0x2C,
    "Period": 0x2E, "Slash": 0x2F, "IntlBackslash": 0x3C,
    "ShiftLeft": 0xFFE1, "ShiftRight": 0xFFE2, "ControlLeft": 0xFFE3,
    "ControlRight": 0xFFE4, "AltLeft": 0xFFE9, "AltRight": 0xFFEA,
    "MetaLeft": 0xFFEB, "MetaRight": 0xFFEC, "ContextMenu": 0xFF67,
    "PrintScreen": 0xFF61, "ScrollLock": 0xFF14, "Pause": 0xFF13,
    "Insert": 0xFF63, "Home": 0xFF50, "PageUp": 0xFF55, "Delete": 0xFFFF,
    "End": 0xFF57, "PageDown": 0xFF56, "ArrowLeft": 0xFF51, "ArrowUp": 0xFF52,
    "ArrowRight": 0xFF53, "ArrowDown": 0xFF54, "NumLock": 0xFF7F,
    "NumpadDivide": 0xFFAF, "NumpadMultiply": 0xFFAA, "NumpadSubtract": 0xFFAD,
    "NumpadAdd": 0xFFAB, "NumpadEnter": 0xFF8D, "NumpadDecimal": 0xFFAE,
}
for _index in range(26):
    KEYSYM_BY_CODE["Key%s" % chr(65 + _index)] = 0x61 + _index
for _index in range(10):
    KEYSYM_BY_CODE["Digit%d" % _index] = 0x30 + _index
    KEYSYM_BY_CODE["Numpad%d" % _index] = 0xFFB0 + _index
for _index in range(12):
    KEYSYM_BY_CODE["F%d" % (_index + 1)] = 0xFFBE + _index
# Keypad digits are only on the keypad keysyms with NumLock; fall back to
# the plain digit when the server map has no keypad entry.
KEYSYM_FALLBACK = {0xFFB0 + i: 0x30 + i for i in range(10)}
KEYSYM_FALLBACK.update({0xFF8D: 0xFF0D, 0xFFAE: 0x2E, 0xFFAB: 0x2B, 0xFFAD: 0x2D, 0xFFAA: 0x2A, 0xFFAF: 0x2F, 0xFFEC: 0xFFEB, 0xFFEA: 0xFFE9})

X_KEY_PRESS, X_KEY_RELEASE, X_BUTTON_PRESS, X_BUTTON_RELEASE, X_MOTION = 2, 3, 4, 5, 6


def _pad4(size):
    return (4 - size % 4) % 4


class X11Input:
    """A minimal X11 client that speaks just enough to inject XTEST input:
    connection setup, QueryExtension, GetKeyboardMapping and FakeInput.
    The desktop's Xvfb runs with -ac, so no authorization is sent."""

    def __init__(self, display, socket_dir="/tmp/.X11-unix"):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(5)
        self.sock.connect("%s/X%d" % (socket_dir, display))
        self.sequence = 0
        self.sock.sendall(struct.pack("<BxHHHHxx", 0x6C, 11, 0, 0, 0))
        head = self._recv(8)
        body = self._recv(struct.unpack_from("<H", head, 6)[0] * 4)
        if head[0] != 1:
            raise OSError("X11 connection refused")
        vendor_len = struct.unpack_from("<H", body, 16)[0]
        formats = body[21]
        self.min_keycode, self.max_keycode = body[26], body[27]
        screen = 32 + vendor_len + _pad4(vendor_len) + 8 * formats
        self.root = struct.unpack_from("<I", body, screen)[0]
        self.width, self.height = struct.unpack_from("<HH", body, screen + 20)
        self.xtest = self._query_extension(b"XTEST")
        if not self.xtest:
            raise OSError("XTEST is not available")
        self.keycodes = self._keyboard_map()

    def _recv(self, count):
        data = bytearray()
        while len(data) < count:
            chunk = self.sock.recv(count - len(data))
            if not chunk:
                raise OSError("X11 connection closed")
            data.extend(chunk)
        return bytes(data)

    def _request(self, data):
        self.sequence = (self.sequence + 1) & 0xFFFF
        self.sock.sendall(data)
        return self.sequence

    def _reply(self, sequence):
        while True:
            packet = self._recv(32)
            kind = packet[0] & 0x7F
            if kind == 1:
                extra = self._recv(struct.unpack_from("<I", packet, 4)[0] * 4)
                if struct.unpack_from("<H", packet, 2)[0] == sequence:
                    return packet + extra
            elif kind == 0 and struct.unpack_from("<H", packet, 2)[0] == sequence:
                raise OSError("X11 error %d" % packet[1])

    def _query_extension(self, name):
        data = struct.pack("<BxHHxx", 98, 2 + (len(name) + _pad4(len(name))) // 4, len(name)) + name + b"\x00" * _pad4(len(name))
        reply = self._reply(self._request(data))
        return reply[9] if reply[8] else 0

    def _keyboard_map(self):
        count = self.max_keycode - self.min_keycode + 1
        reply = self._reply(self._request(struct.pack("<BxHBBxx", 101, 2, self.min_keycode, count)))
        per = reply[1]
        keycodes = {}
        for index in range(count):
            for column in range(per):
                keysym = struct.unpack_from("<I", reply, 32 + (index * per + column) * 4)[0]
                # Prefer the unshifted column: the person's Shift arrives as
                # its own key event.
                if keysym and (keysym not in keycodes or column < keycodes[keysym][1]):
                    keycodes[keysym] = (self.min_keycode + index, column)
        return {keysym: value[0] for keysym, value in keycodes.items()}

    def keycode(self, keysym):
        code = self.keycodes.get(keysym)
        if code is None and keysym in KEYSYM_FALLBACK:
            code = self.keycodes.get(KEYSYM_FALLBACK[keysym])
        return code

    def fake(self, kind, detail, x=0, y=0):
        self._request(struct.pack("<BBHBBHIIIIhhIHBB", self.xtest, 2, 9, kind, detail, 0, 0,
                                  self.root if kind == X_MOTION else 0, 0, 0, x, y, 0, 0, 0, 0))

    def drain(self):
        """Discard errors the server queued for FakeInput requests."""
        try:
            self.sock.setblocking(False)
            while self.sock.recv(65536):
                pass
        except (BlockingIOError, InterruptedError):
            pass
        finally:
            self.sock.settimeout(5)

    def close(self):
        try:
            self.sock.close()
        except OSError:
            pass


class ScreenInput:
    """Input state of one display inside this gate process: the XTEST
    connection, the lease holder and what that holder has pressed."""

    def __init__(self, display):
        self.display = display
        self.lock = threading.Lock()
        self.x11 = None
        self.holder = None
        self.holder_at = 0.0
        self.keys = set()
        self.buttons = set()

    def _conn(self):
        if self.x11 is None:
            self.x11 = X11Input(self.display)
        return self.x11

    def holder_now(self, now=None):
        now = time.monotonic() if now is None else now
        if self.holder is not None and now - self.holder_at >= INPUT_LEASE_SECONDS:
            return None
        return self.holder

    def _release_locked(self):
        if not self.keys and not self.buttons:
            return
        try:
            conn = self._conn()
            for code in list(self.keys):
                conn.fake(X_KEY_RELEASE, code)
            for button in list(self.buttons):
                conn.fake(X_BUTTON_RELEASE, button)
            conn.drain()
        except OSError:
            self._drop_conn()
        self.keys.clear()
        self.buttons.clear()

    def _drop_conn(self):
        if self.x11 is not None:
            self.x11.close()
        self.x11 = None

    def release(self, viewer=None):
        """Release held keys/buttons (of viewer, when given) and, for a lapsed
        or leaving holder, the lease itself."""
        with self.lock:
            if viewer is not None and self.holder is not viewer:
                return
            self._release_locked()
            if viewer is not None:
                self.holder = None

    def expire(self):
        """Release what a lapsed holder left pressed. Returns True if it did."""
        with self.lock:
            if self.holder is None or self.holder_now() is not None:
                return False
            self._release_locked()
            self.holder = None
            return True

    def apply(self, viewer, events):
        """Inject events for viewer. Returns "" or an input_error code."""
        with self.lock:
            now = time.monotonic()
            current = self.holder_now(now)
            if current is not None and current is not viewer:
                return "lease_busy"
            if self.holder is not viewer:
                # The lease moves: nothing the previous holder pressed may
                # stay down under the new one.
                self._release_locked()
                self.holder = viewer
            self.holder_at = now
            try:
                conn = self._conn()
                for event in events:
                    self._inject(conn, event)
                conn.drain()
            except OSError:
                self._drop_conn()
                return "inject_failed"
            return ""

    def _point(self, conn, event):
        try:
            x = float(event.get("x"))
            y = float(event.get("y"))
        except (TypeError, ValueError):
            return None
        if not math.isfinite(x) or not math.isfinite(y):
            return None
        x = min(max(x, 0.0), 1.0)
        y = min(max(y, 0.0), 1.0)
        return int(round(x * (conn.width - 1))), int(round(y * (conn.height - 1)))

    def _inject(self, conn, event):
        if not isinstance(event, dict):
            return
        kind = event.get("t")
        if kind in ("move", "down", "up", "wheel"):
            point = self._point(conn, event)
            if point is not None:
                conn.fake(X_MOTION, 0, point[0], point[1])
        if kind in ("down", "up"):
            button = event.get("b")
            if button not in (1, 2, 3, 8, 9):
                return
            if kind == "down":
                conn.fake(X_BUTTON_PRESS, button)
                self.buttons.add(button)
            else:
                conn.fake(X_BUTTON_RELEASE, button)
                self.buttons.discard(button)
        elif kind == "wheel":
            for amount, minus, plus in ((event.get("dy"), 4, 5), (event.get("dx"), 6, 7)):
                try:
                    steps = int(amount or 0)
                except (TypeError, ValueError):
                    continue
                button = plus if steps > 0 else minus
                for _ in range(min(abs(steps), 20)):
                    conn.fake(X_BUTTON_PRESS, button)
                    conn.fake(X_BUTTON_RELEASE, button)
        elif kind == "key":
            keysym = KEYSYM_BY_CODE.get(str(event.get("code") or ""))
            code = conn.keycode(keysym) if keysym is not None else None
            if code is None:
                return
            if event.get("down"):
                conn.fake(X_KEY_PRESS, code)
                self.keys.add(code)
            else:
                conn.fake(X_KEY_RELEASE, code)
                self.keys.discard(code)
        elif kind == "release":
            self._release_locked()


_screen_inputs = {}
_screen_inputs_lock = threading.Lock()


def screen_input(display):
    with _screen_inputs_lock:
        entry = _screen_inputs.get(display)
        if entry is None:
            entry = _screen_inputs[display] = ScreenInput(display)
        return entry


def screen_lease(key, screen, viewer):
    """What the viewer is told: "you", "human" (another viewer), "bot" or "".
    The bot's side is its bot_input mark (ctl bot_state when it acts)."""
    holder = screen.holder_now()
    if holder is viewer and holder is not None:
        return "you"
    if holder is not None:
        return "human"
    if key:
        age = bot_file_age(key, "bot_input")
        human = bot_file_age(key, "human_input")
        if age is not None and age < INPUT_LEASE_SECONDS and (human is None or human > age):
            return "bot"
    return ""


def clipboard_tool():
    return shutil.which("xclip")


# One xclip at a time. A set forks a selection server; the parent exits.
# Timeout or failure must kill that process group, or the fork stays behind.
_clipboard_lock = threading.Lock()
_clipboard_groups = {}

H264_CLIP_MAX = 1024 * 1024
H264_DROP_MAX = 8 << 20
PNG_MAGIC = b"\x89PNG\r\n\x1a\n"


def png_payload_ok(data, limit):
    """Reject oversized, truncated, or non-PNG bytes before they reach xclip.

    The signature is 8 bytes and IHDR is the chunk type at offset 12. A prefix
    of only ``\\x89PNG`` is not a PNG: GIF and crafted junk can share those
    four bytes and must not become a selection.
    """
    if not isinstance(data, (bytes, bytearray)):
        return "clipboard_invalid"
    if len(data) > limit:
        return "clipboard_too_large"
    if len(data) < 24 or not data.startswith(PNG_MAGIC) or data[12:16] != b"IHDR":
        return "clipboard_invalid"
    return ""


def _clipboard_display(display):
    """Display number for a clipboard call, or None when it cannot be keyed.

    The module-level _display_number rejects anything outside DISPLAY_MIN..MAX
    and returns 0. Clipboard tracking needs the raw number (including a
    DISPLAY fallback) and must not overwrite that validator.
    """
    if display is not None:
        try:
            return int(display)
        except (TypeError, ValueError):
            return None
    raw = os.environ.get("DISPLAY", "").split(":")[-1].split(".")[0]
    if raw.lstrip("-").isdigit():
        return int(raw)
    return None


def _kill_process_group(pgid):
    if not pgid:
        return
    try:
        os.killpg(int(pgid), getattr(signal, "SIGKILL", signal.SIGTERM))
    except (AttributeError, OSError):
        pass


def _xclip_children(pid):
    """Direct children of an xclip parent. Silent mode forks after it owns the selection."""
    kids = []
    if not pid:
        return kids
    try:
        names = os.listdir("/proc")
    except OSError:
        return kids
    needle = "PPid:\t%d\n" % int(pid)
    for name in names:
        if not name.isdigit():
            continue
        try:
            with open("/proc/%s/status" % name, "r", encoding="utf-8", errors="replace") as handle:
                status = handle.read(4096)
        except OSError:
            continue
        if needle in status:
            kids.append(int(name))
    return kids


def _reap_xclip(proc, kill=False):
    """Wait out an xclip parent. On timeout, also kill the selection server it forked.

    Default xclip (silent) calls fork() only after XSetSelectionOwner succeeds,
    then the parent exits. The child does not setsid, so it keeps the parent's
    group when we started a new session — but if the parent has already exited,
    killpg on that pid is ESRCH and the server is left behind. Scan /proc for
    the child before the parent is reaped, and kill that pid directly.
    """
    if proc is None:
        return
    children = []
    if kill:
        parent = int(getattr(proc, "pid", 0) or 0)
        children = _xclip_children(parent)
        _kill_process_group(parent)
        for child in children:
            try:
                os.kill(child, getattr(signal, "SIGKILL", signal.SIGTERM))
            except OSError:
                pass
        if proc.poll() is None:
            try:
                proc.kill()
            except OSError:
                pass
    try:
        proc.wait(timeout=2)
    except subprocess.TimeoutExpired:
        try:
            proc.kill()
        except OSError:
            pass
        try:
            proc.wait(timeout=1)
        except (subprocess.TimeoutExpired, OSError):
            pass
    except OSError:
        pass
    # Parent exit can race the /proc scan. One more pass after wait, then
    # the group kill covers a child that inherited the new session.
    if kill:
        parent = int(getattr(proc, "pid", 0) or 0)
        for child in _xclip_children(parent):
            if child not in children:
                try:
                    os.kill(child, getattr(signal, "SIGKILL", signal.SIGTERM))
                except OSError:
                    pass
        _kill_process_group(parent)


def _drop_clipboard_group(display):
    number = _clipboard_display(display)
    if number is None:
        return
    groups = _clipboard_groups.pop(number, ())
    for pgid in groups:
        _kill_process_group(pgid)


def stop_clipboard_servers(display):
    """Drop selection servers for a display that is going away."""
    with _clipboard_lock:
        _drop_clipboard_group(display)


def xclip_call(argv, data, env, timeout, display=None):
    """Serialize xclip. A timed-out set must not leave its forked server running."""
    output = "-o" in argv
    with _clipboard_lock:
        if not output:
            _drop_clipboard_group(display)
        proc = None
        try:
            proc = subprocess.Popen(
                argv,
                stdin=subprocess.PIPE if data is not None else subprocess.DEVNULL,
                # A set forks and keeps inherited pipes open. DEVNULL lets the
                # parent exit; a get must use a pipe so we can read the bytes.
                stdout=subprocess.PIPE if output else subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                env=env,
                start_new_session=True,
            )
            pgid = proc.pid
            out, _ = proc.communicate(data, timeout=timeout)
        except subprocess.TimeoutExpired:
            _reap_xclip(proc, kill=True)
            return None, "timeout"
        except OSError:
            _reap_xclip(proc, kill=True)
            return None, "error"
        if proc.returncode not in (0, None):
            _reap_xclip(proc, kill=True)
            return None, "error"
        if not output:
            number = _clipboard_display(display)
            if number is not None and pgid:
                _clipboard_groups.setdefault(number, set()).add(int(pgid))
        return out or b"", ""


def clipboard_set(display, text):
    tool = clipboard_tool()
    if tool is None:
        return False
    env = dict(os.environ, DISPLAY=":%d" % display)
    _, err = xclip_call([tool, "-selection", "clipboard", "-i"], text.encode("utf-8"), env, 3, display)
    return err == ""


def clipboard_set_png(display, data):
    """Put one PNG on the desktop clipboard. data is already decoded."""
    tool = clipboard_tool()
    if tool is None or png_payload_ok(data, H264_CLIP_MAX):
        return False
    env = dict(os.environ, DISPLAY=":%d" % display)
    _, err = xclip_call(
        [tool, "-selection", "clipboard", "-t", "image/png", "-i"],
        data, env, 5, display,
    )
    return err == ""


def clipboard_get_png(display):
    tool = clipboard_tool()
    if tool is None:
        return None
    env = dict(os.environ, DISPLAY=":%d" % display)
    out, err = xclip_call(
        [tool, "-selection", "clipboard", "-o", "-t", "image/png"],
        None, env, 3, display,
    )
    if err or png_payload_ok(out, H264_CLIP_MAX):
        return None
    return out


# Windows reserved device names, compared case-insensitively without an extension.
_DROP_RESERVED = {
    "con", "prn", "aux", "nul",
    "com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9",
    "lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9",
}
# Path separators, drive punctuation, and shell/glob metacharacters never
# survive as a filename. A NUL is stripped before this check so it cannot
# truncate the name the kernel sees.
_DROP_BAD = set("\\/:*?\"<>|;$`!&")


def h264_drop_name(name):
    """One safe basename. Paths, '..', and illegal characters never survive.

    Windows and Linux disagree on what a filename may contain. Collapse both
    path styles, including a drive letter, an absolute path, and a traversal
    such as ``../../etc/passwd``, so the drop cannot leave the incoming
    folder. Hidden names, device names, and control characters are refused
    rather than rewritten: a rewritten name would hide what the viewer sent.
    """
    if not isinstance(name, str):
        raise ValueError("name is invalid")
    raw = name.replace("\x00", "").replace("\\", "/")
    # "C:/Windows/notepad.exe" and "C:notepad.exe" both lose the drive.
    if len(raw) >= 2 and raw[1] == ":" and raw[0].isalpha():
        raw = raw[2:]
    raw = raw.split("/")[-1].strip().rstrip(". ")
    if not raw or raw in (".", "..") or raw.startswith(".") or len(raw) > 180:
        raise ValueError("name is invalid")
    if any(ord(ch) < 32 or ch in _DROP_BAD for ch in raw):
        raise ValueError("name is invalid")
    stem = raw.split(".", 1)[0].rstrip(" .").lower()
    if stem in _DROP_RESERVED:
        raise ValueError("name is invalid")
    return raw


def h264_drop_dir():
    """The only directory a player drop may create, mode 0o755."""
    folder = Path(FILE_HOME) / "素材" / "传入"
    folder.mkdir(parents=True, mode=0o755, exist_ok=True)
    try:
        os.chmod(folder, 0o755)
    except OSError:
        pass
    resolved = folder.resolve()
    home = Path(FILE_HOME).resolve()
    if resolved != home / "素材" / "传入":
        raise ValueError("drop directory escaped")
    if not folder.is_dir() or folder.is_symlink():
        raise ValueError("drop directory is not a directory")
    return folder


def h264_drop_path(name):
    """A file dropped onto the player lands in ~/素材/传入, under UploadHardMax.

    The cleaned basename is joined lexically first. resolve() then follows a
    symlink that an earlier drop (or anything else) planted in the incoming
    folder, and that resolved path is refused. The destination itself must
    not already be a symlink either.
    """
    base = h264_drop_name(name)
    folder = h264_drop_dir()
    lexical = folder / base
    if lexical.parent != folder or lexical.name != base:
        raise ValueError("name is invalid")
    path = lexical.resolve()
    if path.parent != folder.resolve() or lexical.is_symlink() or path.is_symlink():
        raise ValueError("name is invalid")
    return str(path)


class _B64Chunks:
    """Decode a base64 string in pieces. The whole file is never one buffer."""

    def __init__(self, payload, limit):
        if not isinstance(payload, str) or not payload.isascii():
            raise ValueError("payload is invalid")
        compact = "".join(payload.split())
        if not compact or len(compact) % 4 or len(compact) > limit * 2:
            raise ValueError("payload is invalid")
        self._payload = compact
        self._limit = limit
        self._at = 0
        self.total = 0

    def read(self, size):
        if self._at >= len(self._payload):
            return b""
        # Keep the slice a multiple of 4 so each decode stands alone.
        take = max(4, (size // 3) * 4)
        piece = self._payload[self._at:self._at + take]
        self._at += len(piece)
        try:
            data = base64.b64decode(piece, validate=True)
        except ValueError as exc:
            raise ValueError("payload is invalid") from exc
        self.total += len(data)
        if self.total > self._limit:
            raise ValueError("file is too large")
        return data


def h264_drop_write(path, payload):
    """Write one drop under the incoming folder, 1 MiB at a time.

    The sibling .partial is renamed only after the whole decode succeeds, so
    a bad or oversized payload never becomes a visible file. The payload is
    decoded in 4-character pieces and copied in 1 MiB reads: neither the
    base64 string nor the file is held as one buffer. A symlink that appears
    between the path check and the rename is unlinked rather than followed.
    """
    folder = h264_drop_dir()
    dest = Path(path)
    if not dest.is_absolute():
        raise ValueError("name is invalid")
    dest = dest.resolve()
    if dest.parent != folder.resolve() or dest.is_symlink():
        raise ValueError("name is invalid")
    if h264_drop_name(dest.name) != dest.name:
        raise ValueError("name is invalid")
    partial = dest.with_name(dest.name + ".partial")
    if partial.parent != folder.resolve() or partial.is_symlink():
        raise ValueError("name is invalid")
    source = _B64Chunks(payload, H264_DROP_MAX)
    fd = None
    try:
        # O_NOFOLLOW is not portable here. Refuse a symlink, open the sibling
        # without creating a parent, then rename over dest so a replaced file
        # cannot be followed. file_write would mkdir the parent, which a
        # dropped payload must never do.
        if dest.is_symlink() or partial.is_symlink():
            raise ValueError("name is invalid")
        flags = os.O_WRONLY | os.O_CREAT | os.O_TRUNC
        if hasattr(os, "O_NOFOLLOW"):
            flags |= os.O_NOFOLLOW
        fd = os.open(str(partial), flags, 0o644)
        while True:
            chunk = source.read(1 << 20)
            if not chunk:
                break
            os.write(fd, chunk)
        if source.total > H264_DROP_MAX or source.total == 0:
            raise ValueError("file is too large" if source.total else "payload is invalid")
        os.fsync(fd)
        os.close(fd)
        fd = None
        if dest.is_symlink():
            dest.unlink()
        os.replace(partial, dest)
    except Exception:
        if fd is not None:
            try:
                os.close(fd)
            except OSError:
                pass
        try:
            if not partial.is_symlink():
                partial.unlink()
        except OSError:
            pass
        raise
    return source.total


def clipboard_get(display):
    tool = clipboard_tool()
    if tool is None:
        return None
    env = dict(os.environ, DISPLAY=":%d" % display)
    try:
        out = subprocess.run([tool, "-selection", "clipboard", "-o"], env=env, stdout=subprocess.PIPE,
                             stderr=subprocess.DEVNULL, timeout=2, check=False).stdout
    except (OSError, subprocess.SubprocessError):
        return None
    return out[:1024 * 1024].decode("utf-8", "replace")


H264_PLAYER = r"""<!doctype html><meta charset=utf-8><meta name=viewport content="width=device-width,initial-scale=1"><title>desktop</title>
<style>html,body{margin:0;height:100%;background:#111;overflow:hidden}#s{position:absolute;inset:0;width:100%;height:100%;object-fit:contain;outline:none;touch-action:none;cursor:default}
#b{position:absolute;top:8px;right:8px;padding:3px 10px;border-radius:12px;font:12px/18px system-ui,sans-serif;color:#fff;background:rgba(0,0,0,.55);pointer-events:none;z-index:2}
#b.you{background:rgba(22,128,61,.85)}#b.bot{background:rgba(180,83,9,.85)}
#m{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;color:#ddd;background:#111;font:14px/1.7 system-ui,sans-serif;text-align:center;padding:0 28px;white-space:pre-line;z-index:1}</style>
<canvas id=s tabindex=0></canvas><div id=m>连接中…</div><div id=b>连接中…</div>
<script>
// MaClaw desktop player (maclaw-h264/1, see docs/desktop-h264-takeover.md).
"use strict";
const Q=new URLSearchParams(location.search),WANT_INPUT=Q.get("view_only")==="0",VNC=Q.get("vnc")||"",MSE=Q.get("mse")==="1";
const MAC=/Mac|iPhone|iPad/.test(navigator.platform||"");
const HAS_WC=typeof VideoDecoder!=="undefined"&&typeof EncodedVideoChunk!=="undefined";
const HAS_MSE=typeof MediaSource!=="undefined"&&MediaSource.isTypeSupported('video/mp4; codecs="avc1.42E029"');
// ?mse=1 opts out of the canvas/WebCodecs path: Android WebView can rasterize
// drawImage(VideoFrame) through a 16-bit ordered-dither fallback (halftone
// dots). The <video> element composites in hardware and looks correct.
const USE_MSE=HAS_MSE&&(MSE||!HAS_WC);
const badge=document.getElementById("b");
let surface=document.getElementById("s"),overlay=document.getElementById("m"),ctx=null,ws=null,decoder=null,needKey=true,lastKeyReq=0,fails=0,gotFrame=false,lastRender=0,connectAt=0,streamStopped=false,renegotiating=false,opened=false;
let seq=Math.floor(Math.random()*1e6),pending=[],flushQueued=false,inputOn=false,lease="",held=new Map(),pasteHold=null,wheelAcc=[0,0];
function status(text){overlay.textContent=text;overlay.style.display=text?"flex":"none"}
function markRender(){gotFrame=true;fails=0;lastRender=performance.now();status("")}
function fallback(){if(VNC){location.replace(VNC);return true}status("此浏览器不支持 H.264 播放\n桌面本身可能仍在运行");return false}
function streamFailed(){if(VNC){location.replace(VNC);return true}status("桌面视频流异常，正在重连\n桌面本身可能仍在运行");noteStream("error");return false}
function noteStream(event){try{parent.postMessage({source:"maclaw-desktop",event:event},"*")}catch(_){}}
function show(){let t,c="";if(!ws||ws.readyState!==1)t="连接中…";else if(lease==="you"){t="你在控制";c="you"}else if(lease==="bot"){t="Bot 正在操作";c="bot"}else if(lease==="human")t="其他人在控制";else t=inputOn?"可以操作":"仅观看";badge.textContent=t;badge.className=c;try{parent.postMessage({type:"maclaw-desktop-lease",holder:lease,input:inputOn},"*")}catch(_){}}
function send(type,payload){if(ws&&ws.readyState===1)ws.send(JSON.stringify(Object.assign({type},payload||{})))}
function requestKey(reason){const n=performance.now();if(n-lastKeyReq<500)return;lastKeyReq=n;send("request_keyframe",{reason:reason||""})}
// ---- video
function parseVideo(buf){const dv=new DataView(buf),hl=dv.getUint32(0),pl=dv.getUint32(4);const h=JSON.parse(new TextDecoder().decode(new Uint8Array(buf,8,hl)));return{h,data:new Uint8Array(buf,8+hl,pl)}}
function resetDecoder(){try{decoder&&decoder.state!=="closed"&&decoder.close()}catch(_){}decoder=null;needKey=true}
function onVideo(buf){const{h,data}=parseVideo(buf);if(h.key&&decoder&&decoder.state!=="closed"&&decoder.decodeQueueSize>4)resetDecoder();
 if(!decoder||decoder.state==="closed"){if(!h.key){requestKey("missing_key");return}
  decoder=new VideoDecoder({output:f=>{try{if(surface.width!==f.displayWidth)surface.width=f.displayWidth;if(surface.height!==f.displayHeight)surface.height=f.displayHeight;ctx.drawImage(f,0,0);markRender()}finally{f.close()}},error:()=>{resetDecoder();requestKey("decoder_error")}});
  decoder.configure({codec:h.codec||"avc1.42C029",optimizeForLatency:true});needKey=true}
 if(needKey&&!h.key){requestKey("missing_key");return}
 if(decoder.decodeQueueSize>4&&!h.key){needKey=true;requestKey("decoder_busy");return}
 if(h.key)needKey=false;
 try{decoder.decode(new EncodedVideoChunk({type:h.key?"key":"delta",timestamp:h.ts||0,data}))}catch(_){resetDecoder();requestKey("decoder_error");return}
 send("frame_ack",{seq:h.seq})}
let ms=null,sb=null,mq=[];
function setupMSE(){const v=document.createElement("video");v.id="s";v.autoplay=v.muted=v.playsInline=true;v.tabIndex=0;v.style.cssText=surface.style.cssText;v.addEventListener("playing",markRender);v.addEventListener("timeupdate",markRender);surface.replaceWith(v);surface=v;ms=new MediaSource();v.src=URL.createObjectURL(ms);
 return new Promise(r=>ms.addEventListener("sourceopen",()=>{sb=ms.addSourceBuffer('video/mp4; codecs="avc1.42E029"');sb.mode="sequence";sb.addEventListener("updateend",pump);r()}))}
function pump(){if(!sb||sb.updating||!mq.length)return;sb.appendBuffer(mq.shift());const b=sb.buffered,v=surface;if(b.length&&v.currentTime<b.end(0)-0.15)v.currentTime=b.end(0)-0.03;if(b.length&&b.end(0)-b.start(0)>30&&!sb.updating){try{sb.remove(b.start(0),b.end(0)-10)}catch(_){}}}
// ---- connection
function watchVideo(){if(!ws||ws.readyState!==1)return;const idle=performance.now()-(gotFrame?lastRender:connectAt);if(idle>1800)requestKey("stalled");if(idle>6000){try{ws.close()}catch(_){}}}
setInterval(watchVideo,1000);
function startAudio(){if(window.__maclawAudio)return;window.__maclawAudio=1;const a=document.createElement("audio");a.autoplay=true;a.src=location.pathname.replace(/h264\.html$/,"audio")+location.search;const go=()=>{a.play().catch(()=>{})};document.addEventListener("pointerdown",go,{once:true});go()}
function connect(){connectAt=performance.now();gotFrame=false;streamStopped=false;const qs=[];if(USE_MSE)qs.push("mse=1");if(WANT_INPUT)qs.push("input=1");for(const k of["w","fps"]){const v=Q.get(k);if(v)qs.push(k+"="+encodeURIComponent(v))}startAudio();const url=location.href.split("#")[0].replace(/^http/,"ws").replace(/h264\.html.*$/,"h264")+(qs.length?"?"+qs.join("&"):"");
 opened=false;ws=new WebSocket(url);ws.binaryType="arraybuffer";show();
 ws.onopen=()=>{opened=true;noteStream("connect")};
 ws.onmessage=e=>{if(typeof e.data==="string"){control(JSON.parse(e.data));return}if(!USE_MSE)onVideo(e.data);else{if(mq.length>=8){mq=[];ws.close();return}mq.push(e.data);pump()}};
 ws.onclose=()=>{mq=[];noteStream("disconnect");const hadOpen=opened;ws=null;resetDecoder();releaseLocal();show();if(streamStopped){status("桌面画面未运行（可能正在休眠）\n桌面任务本身可能仍在继续");setTimeout(connect,5000);return}const quick=renegotiating;renegotiating=false;if(quick){setTimeout(connect,80);return}fails++;if(!gotFrame&&fails>=3&&hadOpen){if(streamFailed())return}else{status(hadOpen?(gotFrame?"视频连接中断，正在重连…":"正在等待桌面画面…"):"桌面通道不可用，正在重连…\n通道恢复后会自动续上")}setTimeout(connect,Math.min(5000,500*fails))}}
// A resize drag produces a stream-resize per frame; each ?w change used to
// close the ws at once, which killed the shared encoder (its key includes the
// output size) and respawned ffmpeg — a continuous black-flash storm while
// the layout was still moving. The canvas already scales visually via
// object-fit, so waiting for the resize to settle costs nothing.
let renegTimer=0;
function renegotiateStream(w){const width=Math.round(w||0);if(width<320||width>3840||streamStopped)return;const next=String(width-width%2);if(Q.get("w")===next)return;Q.set("w",next);clearTimeout(renegTimer);renegTimer=setTimeout(()=>{if(!ws){connect();return}renegotiating=true;try{if(ws.readyState<2)ws.close()}catch(_){}},400)}
window.addEventListener("message",event=>{const data=event.data;if(event.source!==window.parent||!data||data.source!=="maclaw-desktop")return;if(data.type==="stream-ping"){noteStream("pong");return}if(data.type==="stream-resize")renegotiateStream(data.w)});
function control(m){if(m.type==="hello"){inputOn=WANT_INPUT&&!!m.input;if(m.display_state&&m.display_state!=="running"){streamStopped=true;status("桌面画面未运行（可能正在休眠）\n桌面任务本身可能仍在继续");try{ws.close()}catch(_){}}show()}else if(m.type==="display_state"){if(m.state&&m.state!=="running"){streamStopped=true;status("桌面画面未运行（可能正在休眠）\n桌面任务本身可能仍在继续");try{ws.close()}catch(_){}}}else if(m.type==="lease"){const was=lease;lease=m.holder||"";inputOn=WANT_INPUT&&!!m.input;if(was==="you"&&lease!=="you")releaseLocal();show()}
 else if(m.type==="clipboard"&&typeof m.image_base64==="string"&&m.image_base64){if(m.image_base64.length>1048576*2)return;try{const bin=atob(m.image_base64);if(bin.length<24||bin.charCodeAt(0)!==0x89||bin.slice(1,8)!=="PNG\r\n\x1a\n"||bin.slice(12,16)!=="IHDR")return;const bytes=new Uint8Array(bin.length);for(let i=0;i<bin.length;i++)bytes[i]=bin.charCodeAt(i);const item=new ClipboardItem({"image/png":new Blob([bytes],{type:"image/png"})});if(navigator.clipboard&&navigator.clipboard.write)navigator.clipboard.write([item]).catch(()=>{})}catch(_){}}
 else if(m.type==="clipboard"&&typeof m.text==="string"){if(navigator.clipboard&&navigator.clipboard.writeText)navigator.clipboard.writeText(m.text).catch(()=>{})}
 else if(m.type==="input_error"){if(m.code==="sequence_gap"&&typeof m.expected==="number")seq=m.expected}}
// ---- input
function queue(ev){if(!inputOn)return;const last=pending[pending.length-1];if(ev.t==="move"&&last&&last.t==="move")pending[pending.length-1]=ev;else pending.push(ev);if(!flushQueued){flushQueued=true;queueMicrotask(flush)}}
function flush(){flushQueued=false;if(!pending.length)return;const events=pending;pending=[];send("input",{seq,events});seq+=1}
function point(e){const r=surface.getBoundingClientRect(),w=surface.videoWidth||surface.width||1,h=surface.videoHeight||surface.height||1,s=Math.min(r.width/w,r.height/h)||1,ox=(r.width-w*s)/2,oy=(r.height-h*s)/2;
 return{x:Math.min(1,Math.max(0,(e.clientX-r.left-ox)/(w*s))),y:Math.min(1,Math.max(0,(e.clientY-r.top-oy)/(h*s)))}}
const BUTTONS={0:1,1:2,2:3,3:8,4:9};
function mapCode(code){if(MAC&&code==="MetaLeft")return"ControlLeft";if(MAC&&code==="MetaRight")return"ControlRight";return code}
function releaseLocal(){held.clear();pasteHold=null}
function bind(){const el=surface;
 el.addEventListener("pointerdown",e=>{if(!inputOn)return;el.focus();try{el.setPointerCapture(e.pointerId)}catch(_){}const b=BUTTONS[e.button];if(b)queue(Object.assign({t:"down",b},point(e)));e.preventDefault()});
 el.addEventListener("pointermove",e=>{if(inputOn)queue(Object.assign({t:"move"},point(e)))});
 el.addEventListener("pointerup",e=>{if(!inputOn)return;const b=BUTTONS[e.button];if(b)queue(Object.assign({t:"up",b},point(e)));e.preventDefault()});
 el.addEventListener("pointercancel",e=>{if(!inputOn)return;const b=BUTTONS[e.button];if(b)queue(Object.assign({t:"up",b},point(e)))});
 el.addEventListener("contextmenu",e=>e.preventDefault());
 el.addEventListener("wheel",e=>{if(!inputOn)return;e.preventDefault();const k=e.deltaMode===1?33:e.deltaMode===2?400:1;wheelAcc[0]+=e.deltaX*k;wheelAcc[1]+=e.deltaY*k;const dx=Math.trunc(wheelAcc[0]/100),dy=Math.trunc(wheelAcc[1]/100);if(dx||dy){wheelAcc[0]-=dx*100;wheelAcc[1]-=dy*100;queue(Object.assign({t:"wheel",dx,dy},point(e)))}},{passive:false});
 window.addEventListener("keydown",e=>{if(!inputOn)return;const code=mapCode(e.code);if(!code)return;
  if((e.ctrlKey||e.metaKey)&&e.code==="KeyV"){held.set(code,true);pasteHold={code,timer:setTimeout(()=>{if(pasteHold){pasteHold=null;queue({t:"key",code,down:true})}},300)};return}
  e.preventDefault();held.set(code,true);queue({t:"key",code,down:true})});
 window.addEventListener("keyup",e=>{if(!inputOn)return;const code=mapCode(e.code);if(!code)return;e.preventDefault();
  if(pasteHold&&pasteHold.code===code){clearTimeout(pasteHold.timer);pasteHold=null;queue({t:"key",code,down:true})}
  held.delete(code);queue({t:"key",code,down:false});
  if((e.ctrlKey||e.metaKey||code.startsWith("Control"))&&(e.code==="KeyC"||e.code==="KeyX"))setTimeout(()=>send("clipboard_get"),250)});
 function readFileB64(file,done,limit){if(file&&file.size>(limit||1048576)){done("");return}const r=new FileReader();r.onload=()=>{const s=String(r.result||"");done(s.slice(s.indexOf(",")+1))};r.onerror=()=>done("");r.readAsDataURL(file)}
 window.addEventListener("paste",e=>{if(!inputOn)return;e.preventDefault();
  const items=(e.clipboardData&&e.clipboardData.items)||[];let image=null;
  for(let i=0;i<items.length;i++){if(items[i].type==="image/png"){image=items[i].getAsFile();break}}
  if(image){if(image.size>1048576)return;readFileB64(image,b=>{if(b)send("clipboard_set",{image_base64:b})});}
  else{const text=(e.clipboardData&&e.clipboardData.getData("text/plain"))||"";if(text)send("clipboard_set",{text})}
  if(pasteHold){clearTimeout(pasteHold.timer);const code=pasteHold.code;pasteHold=null;queue({t:"key",code,down:true})}});
  function dropName(raw){let name=String(raw||"").replace(/\0/g,"").replace(/\\/g,"/");if(name.length>=2&&name[1]===":"&&/[A-Za-z]/.test(name[0]))name=name.slice(2);name=(name.split("/").pop()||"").trim().replace(/[. ]+$/g,"");if(!name||name==="."||name===".."||name.startsWith(".")||name.length>180)return"";if(/[\u0000-\u001f\\/:*?"<>|;$`!&]/.test(name))return"";const stem=name.split(".")[0].replace(/[. ]+$/g,"").toLowerCase();if(/^(con|prn|aux|nul|com[1-9]|lpt[1-9])$/.test(stem))return"";return name}
  window.addEventListener("dragover",e=>{if(inputOn)e.preventDefault()});
  window.addEventListener("drop",e=>{if(!inputOn)return;e.preventDefault();const files=(e.dataTransfer&&e.dataTransfer.files)||[];
   for(let i=0;i<files.length&&i<8;i++){(function(file){if(!file||file.size<=0||file.size>8388608)return;const name=dropName(file.name);if(!name)return;readFileB64(file,b=>{if(b)send("file_drop",{name:name,data_base64:b})},8388608)})(files[i])}});
 window.addEventListener("blur",()=>{if(held.size||pasteHold){releaseLocal();queue({t:"release"})}})}
async function start(){if(!HAS_WC&&!HAS_MSE){fallback();return}if(USE_MSE)await setupMSE();else ctx=surface.getContext("2d");bind();if(WANT_INPUT)surface.focus();connect()}
start();
</script>"""


class H264SharedEncoder:
    """One ffmpeg per display, fanned out to every Annex B viewer of it.

    10-31 papers: each viewer had its own x11grab + libx264 (four viewers of
    one screen were four encoders), which kept a 1.5-CPU bot container at
    ~107%. It starts with the first viewer and stops when the last one
    leaves. A new viewer starts from the cached frames since the latest IDR,
    so its first frame is a keyframe without restarting the encoder. The
    encoder runs interactive (more fps) while any viewer drives the screen.
    The fragmented-MP4 (MSE) fallback keeps its own encoder: each MSE viewer
    needs its own init segment."""

    GOP_CACHE_MAX = H264_RESYNC_REPLAY_MAX

    def __init__(self, display, width, height, fps):
        self.display = display
        # A scaled viewer (mobile ?w=) gets its own encoder instance keyed
        # below; size is the OUTPUT dims while the grab stays full-res.
        self.size = "%dx%d" % (width, height)
        self.key = (display, width, height, fps)
        self.fps = fps
        self.lock = threading.Lock()
        self.viewers = []
        self.gop = []
        self.proc = None
        self.thread = None
        self.stopped = threading.Event()
        self.restart = threading.Event()
        self.interactive = False
        self.last_restart = 0.0
        self.starts = 0
        self.linger = 0.0

    def _mode(self):
        return any(v.want_input and v.input_allowed() for v in self.viewers)

    def subscribe(self, viewer):
        with self.lock:
            self.linger = 0.0
            self.viewers.append(viewer)
            gop = list(self.gop)
            if gop and gop[0][1] and viewer.replay_gop(gop):
                pass
            else:
                with viewer.cond:
                    viewer._want_idr()
            mode = self._mode()
            start = self.thread is None
            change = not start and mode != self.interactive
            self.interactive = mode
            if start:
                self.stopped.clear()
                self.thread = threading.Thread(target=self.loop, daemon=True)
                self.thread.start()
        if change:
            self.request_restart(force=True)

    def unsubscribe(self, viewer):
        with self.lock:
            if viewer in self.viewers:
                self.viewers.remove(viewer)
            last = not self.viewers
            change = not last and self._mode() != self.interactive
            if last:
                # Linger instead of stopping at once: the player reconnects
                # after every ws drop, and each reconnect used to pay a fresh
                # ffmpeg spawn plus the IDR wait — a visible black beat. While
                # the encoder lingers its GOP cache keeps filling, so a
                # rejoining viewer replays the current chain and gets a frame
                # immediately. Still-empty after the linger, the encoder stops
                # as before.
                self.linger = time.monotonic() + H264_LINGER_SECONDS
                timer = threading.Timer(H264_LINGER_SECONDS + 0.2, self._linger_expired)
                timer.daemon = True
                timer.start()
            else:
                self.interactive = self._mode()
        if change:
            self.request_restart(force=True)

    def _linger_expired(self):
        with self.lock:
            if self.viewers or self.stopped.is_set():
                return
            self.stopped.set()
            self.gop = []
            if _h264_encoders.get(self.key) is self:
                _h264_encoders.pop(self.key, None)
        self.request_restart(force=True)

    def request_restart(self, force=False):
        now = time.monotonic()
        if not force and now - self.last_restart < H264_IDR_WAIT_SECONDS:
            return
        self.last_restart = now
        self.restart.set()
        proc = self.proc
        if proc is not None:
            try:
                proc.kill()
            except OSError:
                pass

    def argv(self):
        fps = max(self.fps, H264_INTERACTIVE_FPS) if self.interactive else self.fps
        grab = "x".join(desktop_geometry().split("x")[:2])
        return h264_ffmpeg_argv(self.display, grab, fps, False, self.interactive, out_size=self.size)

    def fan_out(self, frame, key):
        # Cache update, replay, and live delivery are one serialization order.
        # viewer.offer only touches that viewer's condition variable, never the
        # encoder lock, so holding the encoder lock here cannot deadlock; it is
        # what makes a resynchronized chain contiguous instead of missing the
        # frames produced while the replay was being prepared.
        with self.lock:
            if key:
                self.gop = []
            if len(self.gop) < self.GOP_CACHE_MAX:
                self.gop.append((frame, key))
            viewers = list(self.viewers)
            for viewer in viewers:
                viewer.offer(frame, key)

    def resync(self, viewer):
        """Re-send the current GOP to one consumer without touching ffmpeg.

        H.264 P frames are only useful as a complete chain back to their
        IDR, so the replay is all-or-nothing. fan_out holds this encoder lock
        while offering live frames, which makes the copy-and-replay atomic:
        frames cannot be dropped by the viewer while it is still marked as
        needing an IDR and then be missing from the replayed reference chain.
        """
        with self.lock:
            gop = list(self.gop)
            if not gop or not gop[0][1] or len(gop) > H264_RESYNC_REPLAY_MAX:
                return False
            # Keep the encoder lock through the replay itself. fan_out offers
            # live frames under the same lock, so a frame cannot be dropped by
            # this viewer after the copy but before the replay; such a hole
            # would make the replayed P-chain permanently undecodable.
            return viewer.replay_gop(gop)

    def spawn(self, argv, env):
        return subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                stdin=subprocess.DEVNULL, env=env)

    def loop(self):
        failures = 0
        env = dict(os.environ, DISPLAY=":%d" % self.display)
        while not self.stopped.is_set():
            self.restart.clear()
            started = time.monotonic()
            try:
                proc = self.spawn(self.argv(), env)
            except OSError:
                break
            self.proc = proc
            self.starts += 1
            log_event("h264_encoder_start", display=self.display, interactive=self.interactive,
                      fps=max(self.fps, H264_INTERACTIVE_FPS) if self.interactive else self.fps, viewers=len(self.viewers))
            with self.lock:
                self.gop = []
            splitter = FlvToAnnexB()
            try:
                while not self.stopped.is_set():
                    chunk = proc.stdout.read1(256 * 1024) if hasattr(proc.stdout, "read1") else proc.stdout.read(65536)
                    if not chunk:
                        break
                    for frame, key in splitter.feed(chunk):
                        self.fan_out(frame, key)
            except (OSError, ValueError):
                pass
            finally:
                try:
                    proc.kill()
                except OSError:
                    pass
                proc.wait()
                self.proc = None
            if self.stopped.is_set():
                break
            if not x_display_running("", self.display):
                # Xvfb is the capture source. Once it is gone there is no
                # encoder failure to retry: restarting ffmpeg would only turn a
                # sleeping display into a black-frame restart loop. Tell the
                # viewers the authoritative state before ending the shared
                # encoder.
                log_event("h264_encoder_display_stopped", display=self.display)
                with self.lock:
                    stopped_viewers = list(self.viewers)
                for viewer in stopped_viewers:
                    viewer.display_stopped()
                break
            if self.restart.is_set():
                continue
            failures = failures + 1 if time.monotonic() - started < 5 else 1
            if failures >= 3:
                break
            time.sleep(0.5)
        with self.lock:
            viewers = list(self.viewers)
            self.thread = None
            if _h264_encoders.get(self.key) is self:
                _h264_encoders.pop(self.key, None)
        for viewer in viewers:
            viewer.encoder_finished()


_h264_encoders = {}
_h264_encoders_lock = threading.Lock()
_h264_viewers = {}
_h264_viewers_lock = threading.Lock()


def register_h264_viewer(viewer):
    if not viewer.key:
        return
    with _h264_viewers_lock:
        _h264_viewers.setdefault(viewer.key, set()).add(viewer)


def unregister_h264_viewer(viewer):
    if not viewer.key:
        return
    with _h264_viewers_lock:
        viewers = _h264_viewers.get(viewer.key)
        if viewers is None:
            return
        viewers.discard(viewer)
        if not viewers:
            _h264_viewers.pop(viewer.key, None)


def interactive_viewers_active(key):
    """True while any connected interactive viewer still holds this display."""
    with _h264_viewers_lock:
        return any(v.key == key and v.takes_over for v in _h264_viewers.get(key, ()))


def release_viewer_takeovers(key):
    """Demote every connected interactive viewer after an explicit hand back."""
    with _h264_viewers_lock:
        viewers = list(_h264_viewers.get(key, ()))
    released = 0
    for viewer in viewers:
        if viewer.release_takeover():
            released += 1
    return released


def h264_shared_encoder(display, width, height, fps):
    key = (display, width, height, fps)
    with _h264_encoders_lock:
        enc = _h264_encoders.get(key)
        if enc is None or enc.stopped.is_set():
            enc = H264SharedEncoder(display, width, height, fps)
            _h264_encoders[key] = enc
        return enc


class H264Viewer:
    """One /h264 WebSocket: the shared-encoder subscription, video sender,
    control reader and lease ticker."""

    def __init__(self, client, display, key, owner, mse=False, fps=H264_DEFAULT_FPS, want_input=False, view_width=0):
        self.client = client
        self.display = display
        self.key = key
        self.owner = owner
        # An interactive player on a bot's screen is the person taking over.
        self.want_input = bool(want_input)
        self.takeover_lock = threading.Lock()
        self.takes_over = bool(want_input) and not owner and bool(key)
        self.takeover_held = False
        self.screen = screen_input(display)
        self.touch_takeover()
        self.mse = mse
        self.fps = fps
        self.closed = threading.Event()
        self.send_lock = threading.Lock()
        self.cond = threading.Condition()
        self.queue = []
        self.queued_bytes = 0
        self.need_idr = False
        self.need_idr_since = 0.0
        self.last_resync = 0.0
        self.restart = threading.Event()
        self.finished = False
        self.last_restart = 0.0
        self.proc = None
        self.sequence = 0
        self.sent = 0
        self.acked = None
        self.input_seq = None
        self.lease_sent = None
        width, height = desktop_geometry().split("x")[:2]
        native_w, native_h = int(width), int(height)
        # The grab always covers the real display; view_width only shrinks
        # the encoded output so a slow link carries fewer bytes.
        self.grab_size = "%dx%d" % (native_w, native_h)
        if 320 <= view_width < native_w:
            w = view_width - view_width % 2
            h = native_h * w // native_w
            self.width, self.height = w, max(h - h % 2, 2)
        else:
            self.width, self.height = native_w, native_h

    # -- sending
    def send_raw(self, payload, opcode=0x82):
        with self.send_lock:
            self.client.sendall(ws_server_frame(payload, opcode))

    def send_json(self, message):
        self.send_raw(json.dumps(message, separators=(",", ":")).encode("utf-8"), 0x81)

    def input_allowed(self):
        return self.want_input and h264_input_allowed(self.key, self.owner)

    def touch_takeover(self):
        with self.takeover_lock:
            if not self.takes_over:
                return False
            if self.takeover_held and takeover_state(self.key) is None:
                # ctl takeover_end runs in another supervisor process, so the
                # connected viewer notices the removed marker on its next tick.
                self.takes_over = False
                self.takeover_held = False
            else:
                touch_viewer_takeover(self.key)
                self.takeover_held = True
                return True
        self.screen.release(self)
        return True

    def release_takeover(self):
        with self.takeover_lock:
            if not self.takes_over:
                return False
            self.takes_over = False
            self.takeover_held = False
        self.screen.release(self)
        return True

    # -- frames from the encoder
    def offer(self, frame, key):
        """Queue one access unit, dropping deltas while the viewer is behind."""
        with self.cond:
            behind = len(self.queue) >= H264_MAX_QUEUED
            if self.acked is not None and self.sent - self.acked > H264_MAX_INFLIGHT:
                behind = True
            if behind and not key:
                self.queue = [item for item in self.queue if item[2]]
                self._want_idr()
            if self.need_idr and not key:
                # Sequence numbers describe access units the server actually
                # queued; a frame dropped before enqueue does not get one.
                return
            if key:
                # Everything queued before an IDR is useless after it.
                self.queue = []
                self.need_idr = False
            self.sequence += 1
            self.queue.append((self.sequence, frame, key))
            self.cond.notify()

    def replay_gop(self, gop):
        """Queue a complete cached GOP again for this viewer only."""
        if not gop or len(gop) > H264_RESYNC_REPLAY_MAX:
            return False
        with self.cond:
            if self.closed.is_set():
                return False
            # Any older deltas still waiting here belong to the broken chain.
            self.queue = []
            for frame, key in gop:
                self.sequence += 1
                self.queue.append((self.sequence, frame, key))
            self.need_idr = False
            self.cond.notify_all()
            return True

    def offer_mse(self, chunk):
        with self.cond:
            if self.closed.is_set():
                return False
            if self.queued_bytes >= H264_MAX_QUEUED_MSE_BYTES:
                self.close_reason = "slow_viewer"
                self.closed.set()
                self.cond.notify_all()
                return False
            self.queue.append((0, chunk, True))
            self.queued_bytes += len(chunk)
            self.cond.notify()
            return True

    def _want_idr(self):
        if not self.need_idr:
            self.need_idr = True
            self.need_idr_since = time.monotonic()

    def encoder_finished(self):
        with self.cond:
            self.finished = True
            self.cond.notify_all()

    def _resynchronize(self):
        shared = getattr(self, "shared", None)
        if shared is not None:
            # Consumer desynchronization is not an encoder failure. Replaying
            # the small cached GOP restores this viewer's reference chain while
            # other viewers keep their uninterrupted capture.
            now = time.monotonic()
            if now - self.last_resync < H264_RESYNC_SECONDS:
                return
            self.last_resync = now
            if shared.resync(self):
                self.need_idr_since = now
            return
        now = time.monotonic()
        if now - self.last_restart < H264_IDR_WAIT_SECONDS:
            return
        self.last_restart = now
        self.need_idr_since = now
        self.restart.set()
        proc = self.proc
        if proc is not None:
            try:
                proc.kill()
            except OSError:
                pass

    def encoder_loop(self):
        failures = 0
        env = dict(os.environ, DISPLAY=":%d" % self.display)
        interactive = self.want_input and self.input_allowed()
        fps = max(self.fps, H264_INTERACTIVE_FPS) if interactive else self.fps
        argv = h264_ffmpeg_argv(self.display, self.grab_size, fps, self.mse, interactive,
                                out_size="%dx%d" % (self.width, self.height))
        while not self.closed.is_set():
            self.restart.clear()
            started = time.monotonic()
            try:
                proc = subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                        stdin=subprocess.DEVNULL, env=env)
            except OSError:
                break
            self.proc = proc
            splitter = FlvToAnnexB()
            try:
                while not self.closed.is_set():
                    chunk = proc.stdout.read1(256 * 1024) if hasattr(proc.stdout, "read1") else proc.stdout.read(65536)
                    if not chunk:
                        break
                    if self.mse:
                        if not self.offer_mse(chunk):
                            break
                        continue
                    for frame, key in splitter.feed(chunk):
                        self.offer(frame, key)
            except (OSError, ValueError):
                pass
            finally:
                try:
                    proc.kill()
                except OSError:
                    pass
                proc.wait()
                self.proc = None
            if self.closed.is_set() or self.mse:
                break
            if self.restart.is_set():
                continue
            failures = failures + 1 if time.monotonic() - started < 5 else 1
            if failures >= 3:
                break
            time.sleep(0.5)
        # Let the sender drain what the encoder already produced, then end.
        with self.cond:
            self.finished = True
            self.cond.notify_all()

    def sender_loop(self):
        while not self.closed.is_set():
            with self.cond:
                while not self.queue and not self.closed.is_set() and not self.finished:
                    self.cond.wait(1)
                if self.closed.is_set() or not self.queue:
                    return
                sequence, frame, key = self.queue.pop(0)
                if self.mse:
                    self.queued_bytes -= len(frame)
                if key:
                    self.need_idr = False
            if self.mse:
                self.send_raw(frame)
                self.frames_sent = getattr(self, "frames_sent", 0) + 1
                continue
            header = {"seq": sequence, "key": key, "ts": int(time.monotonic() * 1000000),
                      "codec": self._codec(frame), "w": self.width, "h": self.height}
            self.send_raw(h264_video_message(header, frame))
            self.frames_sent = getattr(self, "frames_sent", 0) + 1
            with self.cond:
                self.sent = sequence

    @staticmethod
    def _codec(frame):
        # profile/compat/level straight from the SPS in front of an IDR.
        marker = frame.find(b"\x00\x00\x01\x67")
        if marker >= 0 and len(frame) >= marker + 7:
            return "avc1.%02X%02X%02X" % (frame[marker + 4], frame[marker + 5], frame[marker + 6])
        return ""

    # -- control from the viewer
    def handle(self, message):
        kind = message.get("type")
        if kind == "frame_ack":
            try:
                value = int(message.get("seq"))
            except (TypeError, ValueError):
                return
            with self.cond:
                self.acked = value if self.acked is None else max(self.acked, value)
        elif kind == "request_keyframe":
            with self.cond:
                self._want_idr()
            # A full decoder is already the congestion signal; adding a replay
            # to it positive-feedbacks. It still needs the next IDR, just not
            # duplicate bandwidth. Decoder loss/stalls get the cached chain.
            if str(message.get("reason") or "") != "decoder_busy":
                self._resynchronize()
        elif kind == "input":
            self.handle_input(message)
        elif kind == "clipboard_set":
            if not self.input_allowed():
                self.send_json({"type": "input_error", "code": "view_only"})
                return
            image = message.get("image_base64")
            if isinstance(image, str) and image:
                # Base64 grows by 4/3. Reject before decoding so a huge string
                # never becomes a buffer, and a non-PNG never reaches xclip.
                if len(image) > H264_CLIP_MAX * 2:
                    self.send_json({"type": "input_error", "code": "clipboard_too_large"})
                    return
                try:
                    data = base64.b64decode(image, validate=True)
                except ValueError:
                    self.send_json({"type": "input_error", "code": "clipboard_invalid"})
                    return
                reason = png_payload_ok(data, H264_CLIP_MAX)
                if reason:
                    self.send_json({"type": "input_error", "code": reason})
                    return
                if not clipboard_set_png(self.display, data):
                    self.send_json({"type": "input_error", "code": "clipboard_unavailable"})
                return
            text = message.get("text")
            if not isinstance(text, str) or len(text) > 1024 * 1024:
                return
            if not clipboard_set(self.display, text):
                self.send_json({"type": "input_error", "code": "clipboard_unavailable"})
        elif kind == "clipboard_get":
            if not self.input_allowed():
                return
            png = clipboard_get_png(self.display)
            if png is not None:
                self.send_json({"type": "clipboard", "mime": "image/png",
                                "image_base64": base64.b64encode(png).decode("ascii")})
                return
            text = clipboard_get(self.display)
            if text is not None:
                self.send_json({"type": "clipboard", "text": text})
        elif kind == "file_drop":
            # View-only never writes. Check that before decoding the payload
            # so a watcher cannot spend memory or disk on a file it cannot save.
            if not self.want_input or not self.input_allowed():
                self.send_json({"type": "input_error", "code": "view_only"})
                return
            name = message.get("name")
            payload = message.get("data_base64")
            if not isinstance(name, str) or not isinstance(payload, str):
                self.send_json({"type": "input_error", "code": "file_rejected"})
                return
            # Length is the cheap gate. Decoding and the path check happen
            # only after it, and both still re-check the decoded size.
            if len(payload) > H264_DROP_MAX * 2:
                self.send_json({"type": "input_error", "code": "file_too_large"})
                return
            try:
                path = h264_drop_path(name)
                written = h264_drop_write(path, payload)
            except ValueError as exc:
                text = str(exc)
                code = "file_too_large" if "too large" in text else "file_rejected"
                self.send_json({"type": "input_error", "code": code})
                return
            except OSError:
                self.send_json({"type": "input_error", "code": "file_rejected"})
                return
            # Tell the viewer the cleaned name, not the container path.
            # name is the cleaned basename. path stays for older players that
            # still render the container location; it is never outside the
            # incoming folder (h264_drop_path already refused that).
            self.send_json({
                "type": "file_saved",
                "name": Path(path).name,
                "path": path,
                "bytes": written,
            })

    def handle_input(self, message):
        try:
            first = int(message.get("seq"))
        except (TypeError, ValueError):
            return
        events = message.get("events")
        if not isinstance(events, list) or len(events) > 512:
            return
        if self.input_seq is not None and first != self.input_seq:
            self.send_json({"type": "input_error", "code": "sequence_gap", "expected": self.input_seq})
            return
        self.input_seq = first + 1
        if not self.input_allowed():
            self.screen.release(self)
            self.send_json({"type": "input_error", "code": "view_only"})
            return
        error = self.screen.apply(self, events)
        if error:
            self.send_json({"type": "input_error", "code": error})
            return
        if self.key:
            with self.takeover_lock:
                live = not self.closed.is_set()
                if live:
                    touch_bot_file(self.key, "human_input")
            if live:
                demo_input_note(self.key, events)
        self.tick_lease()

    def reader_loop(self):
        pending = bytearray()
        try:
            while not self.closed.is_set():
                _, opcode, data = ws_frame(self.client, pending)
                if opcode == 8:
                    self.close_reason = self.close_reason or "viewer_closed"
                    break
                if opcode == 9:
                    self.send_raw(data, 0x8A)
                elif opcode == 1:
                    try:
                        message = json.loads(data.decode("utf-8"))
                    except (UnicodeDecodeError, ValueError):
                        continue
                    if isinstance(message, dict):
                        self.handle(message)
        except (OSError, ValueError, struct.error) as exc:
            self.close_reason = self.close_reason or "read_error:%s" % exc.__class__.__name__
        self.close_reason = self.close_reason or "viewer_gone"
        self.close()

    def tick_lease(self):
        allowed = self.input_allowed()
        if not allowed:
            self.screen.release(self)
        holder = screen_lease(self.key, self.screen, self)
        state = (holder, allowed)
        if state != self.lease_sent:
            if self.lease_sent is not None:
                log_event("lease_change", key=self.key, display=self.display, holder=holder, input=allowed,
                          interactive=self.want_input)
            self.lease_sent = state
            self.send_json({"type": "lease", "holder": holder, "input": allowed,
                            "takeover": bool(self.key) and takeover_state(self.key) is not None})

    def display_stopped(self):
        """Close this stream as a stopped display, not as a video failure."""
        try:
            self.send_json({"type": "display_state", "state": "display_stopped"})
        except OSError:
            pass
        self.close_reason = getattr(self, "close_reason", "") or "display_stopped"
        self.close()

    def display_watch_loop(self):
        """A stream is valid only while its X screen exists.

        ffmpeg can keep a viewer connected across the display's shutdown path
        long enough to present a black canvas; the stream's authoritative
        state is the X screen itself. Closing here makes the player show the
        sleeping/stopped state and retry, instead of treating the loss as a
        video decode problem.
        """
        while not self.closed.wait(1.0):
            if x_display_running(self.key, self.display):
                continue
            self.display_stopped()
            return

    def lease_loop(self):
        try:
            while not self.closed.wait(0.5):
                self.touch_takeover()
                # Watching alone must not refresh activity / block idle-sleep.
                # human_input (real keys/pointer) still counts via handle().
                self.screen.expire()
                self.tick_lease()
        except OSError:
            self.close()

    def close(self):
        # Claim the close under the same lock the lease ticker and the input
        # handler take: neither can refresh viewer_takeover or stamp
        # human_input after the occupancy files are released below.
        with self.takeover_lock:
            if self.closed.is_set():
                return
            self.takes_over = False
            self.takeover_held = False
            self.closed.set()
        input_channel = self.want_input and not self.owner and bool(self.key)
        unregister_h264_viewer(self)
        with self.cond:
            self.cond.notify_all()
        shared = getattr(self, "shared", None)
        if shared is not None:
            shared.unsubscribe(self)
        proc = self.proc
        if proc is not None:
            try:
                proc.kill()
            except OSError:
                pass
        self.screen.release(self)
        if input_channel:
            release_human_occupancy(self.key)
        # Wakes a blocked read; close alone does not.
        try:
            self.client.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass

    def _log_close(self, started, reason):
        if getattr(self, "close_logged", False):
            return
        self.close_logged = True
        log_event("h264_close", key=self.key, display=self.display, interactive=self.want_input,
                  frames=getattr(self, "frames_sent", 0), seconds=round(time.monotonic() - started, 1),
                  reason=reason)

    def run(self):
        register_h264_viewer(self)
        allowed = self.input_allowed()
        started = time.monotonic()
        self.close_reason = ""
        self.close_logged = False
        log_event("h264_open", key=self.key, display=self.display, interactive=self.want_input,
                  takeover=self.takes_over, input=allowed, mse=self.mse,
                  fps=max(self.fps, H264_INTERACTIVE_FPS) if (self.want_input and allowed) else self.fps)
        try:
            self._run_opened(allowed, started)
        except OSError as exc:
            self.close_reason = self.close_reason or "open_error:%s" % exc.__class__.__name__
        except Exception as exc:
            # A non-socket failure used to kill the socket silently: the
            # client saw 101 then 1006 with nothing logged (the takeover
            # stream on af24af, 12-01). Name the fault in events.jsonl.
            self.close_reason = self.close_reason or "crash:%s:%s" % (exc.__class__.__name__, str(exc)[:120])
        finally:
            if self.close_reason:
                self.close()
                self._log_close(started, self.close_reason)

    def _run_opened(self, allowed, started):
        try:
            heal_browser_window(self.key, self.display, "viewer_open")
        except Exception:
            pass
        screen_up = x_display_running(self.key, self.display)
        self.send_json({"type": "hello", "proto": "maclaw-h264/1", "width": self.width, "height": self.height,
                        "fps": self.fps, "mode": "fmp4" if self.mse else "annexb", "input": allowed,
                        "clipboard": clipboard_tool() is not None,
                        "display_state": "running" if screen_up else "display_stopped"})
        if not screen_up:
            log_event("h264_display_stopped", key=self.key, display=self.display)
            self.close()
            self._log_close(started, "display_stopped")
            return
        targets = [self.reader_loop, self.lease_loop, self.display_watch_loop]
        if self.mse:
            targets.append(self.encoder_loop)
        else:
            self.shared = h264_shared_encoder(self.display, self.width, self.height, self.fps)
            self.shared.subscribe(self)
        for target in targets:
            threading.Thread(target=target, daemon=True).start()
        try:
            self.sender_loop()
        except OSError as exc:
            self.close_reason = self.close_reason or "send_error:%s" % exc.__class__.__name__
        finally:
            self.close()
            # An exception still unwinding lands in run()'s crash branch —
            # logging "closed" here would hide the real fault.
            if sys.exc_info()[0] is None:
                self._log_close(started, self.close_reason or "closed")


def serve_h264(client, head, owner_token):
    """Serve the player page, or stream one display over WebSocket."""
    method, _ = request_target(head)
    path = h264_path(head)
    screen = h264_screen(request_bearer(head), owner_token)
    try:
        if screen is None or method != "GET":
            client.sendall(b"HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            return
        if path == "/h264.html" and shutil.which("ffmpeg") is None:
            # Old per-user state images can lack ffmpeg; 404 lets the Hub
            # redirect straight to noVNC instead of a player that cannot stream.
            client.sendall(b"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            return
        if path == "/h264.html":
            body = H264_PLAYER.encode("utf-8")
            client.sendall(b"HTTP/1.1 200 OK\r\nContent-Type: text/html; charset=utf-8\r\nCache-Control: no-store\r\n"
                           b"Content-Length: %d\r\nConnection: close\r\n\r\n" % len(body) + body)
            return
        key = request_header(head, "sec-websocket-key")
        if request_header(head, "upgrade").lower() != "websocket" or not key:
            client.sendall(b"HTTP/1.1 426 Upgrade Required\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            return
        if shutil.which("ffmpeg") is None or not _h264_streams.acquire(blocking=False):
            client.sendall(b"HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
            return
        try:
            query = request_query(head)
            # fps may only be lowered by the client (mobile on a slow link);
            # it can never exceed the env default.
            fps = h264_fps()
            try:
                asked = int(query.get("fps", "0") or 0)
                if 3 <= asked < fps:
                    fps = asked
            except (TypeError, ValueError):
                pass
            try:
                view_width = int(query.get("w", "0") or 0)
            except (TypeError, ValueError):
                view_width = 0
            stream_h264(client, key, screen, mse=query.get("mse") == "1",
                        want_input=query.get("input") == "1" and query.get("view_only") != "1", fps=fps,
                        view_width=view_width)
        finally:
            _h264_streams.release()
    except OSError:
        pass
    finally:
        try:
            client.close()
        except OSError:
            pass


def h264_wake_bot(screen):
    """Viewing must not start a stopped bot display.

    Daniel 2026-11-06: 仅观看 / opening the player must not wake the desktop.
    A stopped screen stays stopped; the GUI shows asleep until a bot step or
    an explicit 唤醒 starts it.
    """
    return screen


def stream_h264(client, key, screen, mse=False, want_input=False, fps=0, view_width=0):
    screen = h264_wake_bot(screen)
    display, screen_key, owner = screen
    client.settimeout(None)
    client.sendall(("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                    "Sec-WebSocket-Accept: %s\r\n\r\n" % ws_accept_key(key)).encode("latin-1"))
    # Watching must not refresh idle. Only bot steps / human_input do.
    try:
        H264Viewer(client, display, screen_key, owner, mse=mse, fps=fps or h264_fps(),
                   want_input=want_input, view_width=view_width).run()
    except Exception as exc:
        # The 101 already went out: a non-socket fault here used to drop the
        # socket with no trace (1006 client-side). Log what killed it.
        if not isinstance(exc, OSError):
            log_event("h264_drop", key=screen_key, display=display, interactive=want_input,
                      error="%s:%s" % (exc.__class__.__name__, str(exc)[:200]))
        raise


# ---------------------------------------------------------------------------
# Per-bot displays (desktop_mode=isolated).
#
# ensure <owner+bot> starts a light display for one bot: Xvfb, a session bus,
# xfwm4 and a working copy of the owner's master profile, with the memory-saving flags. The
# person watches it through the owner's noVNC gate (6080) with the bot's
# token; x11vnc and websockify for that display start only on the first
# view. The bot's CDP goes through the owner's CDP gate (19020) the same way.
# A bot display stops after MACLAW_BOT_IDLE_SECONDS without traffic, never
# while the person has it (takeover), and at most MACLAW_DESKTOP_MAX_BOTS run
# at once (least recently used first, a busy one never).


def touch_bot_file(key, name, force=False):
    path = ROOT / key / name
    try:
        if not force and time.time() - path.stat().st_mtime < 2:
            return
    except OSError:
        pass
    try:
        path.parent.mkdir(mode=0o700, exist_ok=True)
        path.touch()
        os.utime(path, None)
    except OSError:
        pass


def bot_file_age(key, name):
    try:
        return max(0.0, time.time() - (ROOT / key / name).stat().st_mtime)
    except OSError:
        return None


# A person who opens a bot's screen interactively (the app's 人类接管 button,
# h264.html?view_only=0) holds a takeover for as long as that player is
# connected. The gate marks it with a heartbeat file; it lapses
# VIEWER_TAKEOVER_SECONDS after the player leaves, so nothing has to clean up.
VIEWER_TAKEOVER_SECONDS = 5
VIEWER_TAKEOVER_REASON = "人类接管"


def viewer_takeover_active(key):
    age = bot_file_age(key, "viewer_takeover")
    return age is not None and age < VIEWER_TAKEOVER_SECONDS


def touch_viewer_takeover(key):
    path = ROOT / key / "viewer_takeover"
    try:
        path.parent.mkdir(mode=0o700, exist_ok=True)
        path.touch()
        os.utime(path, None)
    except OSError:
        pass


def clear_bot_file(key, name):
    try:
        (ROOT / key / name).unlink()
    except OSError:
        pass


def release_human_occupancy(key):
    """The person's input-taking viewer left the screen (switched to 仅观看,
    closed the player, or handed back). Drop the viewer takeover and the
    human_input auto-yield marker together: leaving either behind kept
    ctl_bot_state answering lease=human / takeover for up to 20s after the
    GUI already showed 仅观看, and one bot step in that window ended its turn
    with person_busy."""
    if not key or interactive_viewers_active(key):
        return
    clear_bot_file(key, "viewer_takeover")
    clear_bot_file(key, "human_input")


# The bot pauses only while the person operates: 90 s after the last input
# (10-31 Daniel: 300 s left the bot waiting while he only watched).
# A login or captcha is the exception: the person may not be at the machine
# yet. Six hours still ends a handoff nobody comes back to.
TAKEOVER_IDLE_SECONDS = 90
LOGIN_TAKEOVER_IDLE_SECONDS = 6 * 60 * 60
# A sign-in takeover whose page is gone can never finish: the tab the person
# was asked to sign in on died with the browser (a restart or a crashed
# renderer leaves about:blank / chrome://newtab). Handing the desktop back is
# the only way out, and it waits long enough that a person who is about to
# open the page is not pushed out.
BLANK_PAGE_HANDBACK_SECONDS = 60
# A payment or checkout takeover is the login class, not the 90 s class:
# paying means reading the order, reaching for a phone, scanning a QR —
# minutes without mouse or keyboard input while fully engaged. 90 idle
# seconds snatched control back mid-payment (2026-12-04: the continuation
# resumed one minute after a payment handoff, the bot grinding scripts on
# the cashier page while the human was still reading it). Two hours matches
# the maclawsrv keepalive TTL default; a walk-away still ends bounded.
PAYMENT_TAKEOVER_IDLE_SECONDS = 2 * 60 * 60


def takeover_state(key):
    try:
        data = json.loads((ROOT / key / "takeover.json").read_text(encoding="utf-8"))
    except (OSError, ValueError):
        data = None
    if isinstance(data, dict):
        return data
    if key and viewer_takeover_active(key):
        return {"reason": VIEWER_TAKEOVER_REASON, "viewer": True}
    return None


def bot_last_activity(key):
    entry = (load_registry().get("users", {}) or {}).get(key) or {}
    last = float(entry.get("last_used") or 0)
    for name in ("activity", "human_input"):
        try:
            last = max(last, (ROOT / key / name).stat().st_mtime)
        except OSError:
            pass
    return last


def bot_busy(key):
    """A bot display that must not be evicted: the person has it, or the bot
    used it within BOT_BUSY_SECONDS (a running task)."""
    if takeover_state(key) is not None:
        return True
    return time.time() - bot_last_activity(key) < BOT_BUSY_SECONDS


def running_bot_keys():
    users = load_registry().get("users", {}) or {}
    return [key for key in users if is_bot_key(key) and desktop_running(key)]


def reclaim_bot_display(users, current):
    """Free the display number of the least recently used stopped bot.

    A bot's registry entry outlives its screen: an idle or evicted bot keeps
    its number, and a re-provisioned bot gets a new key. With only
    DISPLAY_MAX - DISPLAY_MIN numbers, a long-lived container ran out and
    every new bot failed to open ("no free desktop display", papers
    2026-11-11 14:34, 31 entries for :20-:50, two of them running). A
    stopped, idle bot loses its registry entry (number and screen token, as
    the owner path does for other users); its files under /desktops stay,
    and its next ensure gives it a free number and a new token. The entry is
    removed, not left without a number, so nothing falls back to the
    owner's :20 for it. The owner and a running, busy or taken-over bot are
    never touched.
    """
    candidates = []
    for other, item in users.items():
        if other == current or not is_bot_key(other) or not isinstance(item, dict):
            continue
        try:
            number = int(item.get("display") or 0)
        except (TypeError, ValueError):
            continue
        if not (DISPLAY_MIN < number <= DISPLAY_MAX):
            continue
        if desktop_running(other) or bot_busy(other):
            continue
        candidates.append((int(item.get("last_used") or 0), other, number))
    if not candidates:
        return 0
    _, victim, number = min(candidates)
    del users[victim]
    log_event("display_reclaim", key=victim, display=number, kind="bot", to=current)
    return number


def release_bot(key):
    """Give a deleted or re-created bot's display number back now.

    The bot no longer exists, so its registry entry (number and screen
    token) goes; a screen still open is stopped first, its browser login
    written as on any stop. A bot a run or a person is using is never
    touched: the caller gets busy and may retry. Its files under /desktops
    stay. Reclaiming on exhaustion (reclaim_bot_display) stays the fallback.
    """
    with desktop_lock():
        if bot_busy(key):
            return {"released": False, "busy": True}
        if desktop_running(key):
            stop_desktop(key)
        registry = load_registry()
        users = registry.setdefault("users", {})
        entry = users.pop(key, None)
        if entry is None:
            return {"released": False, "busy": False}
        save_registry(registry)
        log_event("display_release", key=key, display=(entry or {}).get("display"), kind="bot")
        return {"released": True, "busy": False, "display": (entry or {}).get("display")}


def prune_bots(keep):
    """Drop the entries of bots that no longer exist (not in keep).

    Only stopped, idle bot entries go; the owner, every kept bot, and any
    screen still running or busy stay, whatever the list says.
    """
    released = []
    with desktop_lock():
        registry = load_registry()
        users = registry.setdefault("users", {})
        for key in list(users):
            if key in keep or not is_bot_key(key):
                continue
            if desktop_running(key) or bot_busy(key):
                continue
            entry = users.pop(key, None) or {}
            released.append({"key": key, "display": entry.get("display")})
            log_event("display_release", key=key, display=entry.get("display"), kind="bot", reason="prune")
        if released:
            save_registry(registry)
    return released


def ensure_bot(key, proxy=""):
    """Open this bot's screen and give it the proxy it must use.

    The proxy argument is this bot's own proxy entry: it is stored in the
    bot's registry entry and used for this browser only, so the owner's
    browser and the owner's other bots keep the container's proxy. An empty
    or unusable argument clears the stored proxy, and the bot then shares
    the container's proxy with the owner's browser.
    """
    if in_tool_workspace():
        return {"display": "", "cdp_port": 0, "token": "", "skipped": "workspace"}
    registry = load_registry()
    users = registry.setdefault("users", {})
    entry = users.get(key)
    try:
        display = int((entry or {}).get("display") or 0)
    except (TypeError, ValueError):
        display = 0
    if entry is None or not (DISPLAY_MIN < display <= DISPLAY_MAX):
        used = {DISPLAY_MIN}
        for other, item in users.items():
            if other != key:
                try:
                    used.add(int(item.get("display") or 0))
                except (TypeError, ValueError):
                    pass
        free = [d for d in range(DISPLAY_MIN + 1, DISPLAY_MAX + 1) if d not in used]
        if not free:
            reclaimed = reclaim_bot_display(users, key)
            if reclaimed:
                free = [reclaimed]
        if not free:
            raise SystemExit("no free desktop display")
        entry = dict(entry or {})
        entry["display"] = free[0]
        users[key] = entry
    display = int(entry["display"])
    entry["bot"] = True
    entry["last_used"] = int(time.time())
    token = entry.get("token")
    if not token or not valid_key(token):
        entry["token"] = secrets.token_hex(16)
    token = entry["token"]
    route = usable_proxy(proxy)
    if route:
        entry["proxy"] = route
    else:
        entry.pop("proxy", None)
    save_registry(registry)
    ensure_gates()
    if not desktop_running(key):
        evict_bots(key)
        # The proxy stored just above is the one this browser must use.
        start_bot_desktop(key, display)
    else:
        ensure_bot_panel(key, display)
        # Chromium reads --proxy-server only when it starts, so a changed
        # route needs a new browser process.
        if bot_proxy_changed(key, display, route):
            restart_bot_browser(key, display, route)
    ensure_watch(key, display)
    touch_bot_file(key, "activity", force=True)
    return {"display": ":%d" % display, "cdp_port": proxy_port(DISPLAY_MIN), "token": token}


def stored_bot_proxy(key):
    """The proxy this bot uses on its own, "" when it uses the container's.

    The entry may come from an older supervisor and carry no proxy field at
    all; that is the same as no proxy of its own.
    """
    entry = (load_registry().get("users", {}) or {}).get(key) or {}
    value = entry.get("proxy")
    return value.strip() if isinstance(value, str) else ""


def browser_proxy_of(profile):
    """The --proxy-server URL the running Chromium of this profile uses, "" for none.

    The running command line is the truth about the route: Chromium reads
    --proxy-server only when it starts, so the registry and the browser can
    disagree.
    """
    pid = browser_pid(profile)
    if not pid:
        return ""
    try:
        raw = (PROC / str(pid) / "cmdline").read_bytes()
    except OSError:
        return ""
    # Chromium rewrites its own command line into one space-joined string
    # (the process title), so the flag is looked for in the whole line and not
    # only in NUL-separated arguments. Reading only the NUL-separated form
    # finds nothing on a real Chromium, and the route then looks changed on
    # every check, which restarts the browser over and over.
    for token in raw.replace(b"\0", b" ").split():
        if token.startswith(b"--proxy-server="):
            return token.split(b"=", 1)[1].decode("utf-8", "replace")
    return ""


def proxy_flag_value(proxy=""):
    """The --proxy-server URL a browser with this proxy would run with, "" for none."""
    host = proxy_target(usable_proxy(proxy) or browser_env_proxy())
    return "http://%s" % host if host else ""


def bot_proxy_changed(key, display, proxy=""):
    """True when the running browser of this bot uses another route than it should.

    Chromium reads --proxy-server only when it starts, so a changed proxy
    needs a new browser process. The running command line decides, not the
    registry: an entry can be newer than the browser, and a bot can have
    been started before it had a proxy of its own.
    """
    profile = profile_for(key, display)
    if profile is None:
        return False
    if not browser_pid(profile):
        return False
    return browser_proxy_of(profile) != proxy_flag_value(proxy)


def restart_bot_browser(key, display, proxy=""):
    """Re-open this bot's Chromium so a new proxy really takes effect.

    Only the Chromium of this display is killed: the X server, the window
    manager and the panel stay up, and the browser opens the same working
    copy again, so the website logins survive. The gate token is not
    touched, so the host keeps talking to the same screen.
    """
    profile = profile_for(key, display)
    if profile is None:
        return False
    pid = browser_pid(profile)
    if not pid:
        return False
    log_event("browser_restart", key=key, display=display, proxy=proxy_log_value(proxy))
    kill_pid(pid)
    release_profile_lock(profile)
    home = ROOT / key
    home.mkdir(mode=0o700, exist_ok=True)
    env = desktop_env(display)
    pids = current_pids(key, display)
    bus = Path("/tmp/.maclaw-dbus-%d" % display)
    if pid_alive(pids.get("dbus")) and bus.exists():
        env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=%s" % bus
    log = open(home / "desktop.log", "ab")
    try:
        start_browser(key, profile, env, log, chrome_cdp_port(display), bot=True, proxy=proxy)
    finally:
        log.close()
    pids = current_pids(key, display)
    pids["chromium"] = browser_pid(profile)
    write_pids(key, pids)
    return True


def set_bot_proxy(key, proxy=""):
    """Store this bot's own proxy and re-open its browser when the route changed.

    Only a bot that is already running is re-opened: this command never
    opens a screen of its own, unlike ensure. A bot that is not running
    picks the proxy up the next time it is ensured.
    """
    registry = load_registry()
    users = registry.setdefault("users", {})
    entry = users.get(key)
    if not entry or not entry.get("display"):
        return {"display": "", "cdp_port": 0, "token": ""}
    route = usable_proxy(proxy)
    if route:
        entry["proxy"] = route
    else:
        entry.pop("proxy", None)
    token = entry.get("token")
    if not token or not valid_key(token):
        token = secrets.token_hex(16)
        entry["token"] = token
    save_registry(registry)
    try:
        display = int(entry.get("display") or 0)
    except (TypeError, ValueError):
        display = 0
    if display and desktop_running(key) and bot_proxy_changed(key, display, route):
        restart_bot_browser(key, display, route)
    log_event("bot_proxy_set", key=key, display=display, proxy=proxy_log_value(route))
    return {"display": ":%d" % display, "cdp_port": proxy_port(DISPLAY_MIN), "token": token}


def reclaim_idle_bot():
    """Stop the least-recently-used idle bot screen for memory pressure.

    Admission normally evicts an idle screen only after a new bot is already
    allowed in. When the container is over its memory line that admission is
    precisely what cannot happen, so desktopd asks for one reclaim first. A
    busy bot and a screen the person has taken over are never victims.
    """
    with desktop_lock():
        idle = [key for key in running_bot_keys() if not bot_busy(key)]
        if not idle:
            return {"stopped": False, "reason": "no idle bot"}
        victim = min(idle, key=bot_last_activity)
        stop_desktop(victim)
        log_event("memory_reclaim", key=victim)
        return {"stopped": True, "key": victim}


def evict_bots(current):
    cap = env_int("MACLAW_DESKTOP_MAX_BOTS", MAX_BOTS_RUNNING)
    running = [key for key in running_bot_keys() if key != current]
    while len(running) + 1 > cap:
        idle = [key for key in running if not bot_busy(key)]
        if not idle:
            # Every other bot is working or with the person: run over the cap
            # rather than kill a task.
            return
        victim = min(idle, key=bot_last_activity)
        stop_desktop(victim)
        running.remove(victim)


def start_bot_desktop(key, display, proxy=""):
    """Start this bot's screen: X, the panel, and its own Chromium.

    The proxy argument wins over the proxy stored for this bot, so a caller
    that knows the route passes it directly; without it the stored one is
    used, and a bot without one shares the container's proxy with its owner.
    """
    route = (proxy or "").strip() or stored_bot_proxy(key)
    log_event("display_start", key=key, display=display, kind="bot")
    home = ROOT / key
    home.mkdir(mode=0o700, exist_ok=True)
    # The bot does not get its own profile. Chrome opens a working copy of
    # the owner's master, and that copy is what gets written back.
    profile = prepare_screen_profile(key, display)
    clear_flush_flag(key)
    release_profile_lock(profile)
    drop_bot_session_files(profile)
    keep_website_login(profile, bot=True)
    log = open(home / "desktop.log", "ab")
    env = desktop_env(display)
    chrome_port = chrome_cdp_port(display)
    pids = current_pids(key, display)
    if not (pid_alive(pids.get("xvfb")) and Path("/tmp/.X11-unix/X%d" % display).exists()):
        for name in ("vnc", "x11vnc", "fcitx", "panel", "panelbus", "fluxbox", "dbus", "xvfb"):
            kill_pid(pids.pop(name, None))
        clear_stale_display(display)
        xvfb = spawn(["Xvfb", ":%d" % display, "-screen", "0", desktop_geometry(), "-ac", "+extension", "GLX", "+render", "-noreset", "-s", "0"], env, log)
        pids["xvfb"] = xvfb.pid
        write_pids(key, pids)
        wait_for(lambda: Path("/tmp/.X11-unix/X%d" % display).exists(), "display :%d" % display)
    keep_screen_awake(display)
    ensure_atspi()
    ensure_office_compat()
    env.update(audio_env(display))
    bus = Path("/tmp/.maclaw-dbus-%d" % display)
    if pid_alive(pids.get("dbus")) and bus.exists():
        env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=%s" % bus
    else:
        kill_pid(pids.pop("dbus", None))
        address, bus_pid = start_session_bus(env, log, display)
        if address:
            env["DBUS_SESSION_BUS_ADDRESS"] = address
            pids["dbus"] = bus_pid
    if not pid_alive(pids.get("fluxbox")):
        wm = ["xfwm4", "--compositor=off"] if shutil.which("xfwm4") else ["fluxbox"]
        pids["fluxbox"] = spawn(wm, env, log).pid
    write_pids(key, pids)
    ensure_bot_panel(key, display, pids, log)
    start_browser(key, profile, env, log, chrome_port, bot=True, proxy=route)
    restore_page_login_background(key)
    pids["chromium"] = browser_pid(profile)
    write_pids(key, pids)


# A bot display has no XFCE session: without a wallpaper a minimized Chromium
# leaves a black screen. Each display gets the theme wallpaper (feh sets the
# root pixmap once and exits) and a bottom-centered rounded translucent Plank
# dock, not the full XFCE taskbar (no menu, window list, tray or clock).
# The owner's dock is started by XFCE autostart; a bot has no session, so the
# supervisor starts Plank once on a private D-Bus with its own config dir.
# A centered Plank does not reserve the full bottom edge, so xfwm4's margin
# keeps a maximized window above the dock. The watch loop only checks that
# the dock is still alive: it does not rewrite it, restart it, or kill it.
# A leftover xfce4-panel from an older supervisor is quit once.
# NO_AT_BRIDGE keeps the dock out of the AT-SPI tree the agent reads.

BOT_PANEL_SIZE = 34
# Icon plus the theme's padding, for both the 36px user dock and the 40px bot
# dock. xfwm4 subtracts this from a maximized window. A centered Plank strut
# does not, so the same value is the no-wmctrl fill fallback.
DOCK_RESERVE_PX = 56
BOT_PANEL_RETRY_SECONDS = 60
BOT_WALLPAPERS = {
    "soft25": "maclaw-soft-25.jpg", "soft40": "maclaw-soft-40.jpg", "soft55": "maclaw-soft-55.jpg",
    "soft-topbar": "maclaw-soft-40.jpg", "dark": "maclaw-dark.jpg", "colorful": "maclaw-colorful.jpg",
    "topbar": "maclaw-colorful.jpg", "clean": "maclaw-soft-25.jpg",
}
# The taskbar every display shows, like a normal XFCE desktop: application
# menu, launchers, window list, tray and clock along the bottom. Launchers
# and menu entries start programs through the display's "run" wrapper.
def bot_panel_xml(launchers):
    ids = [1, 2] + [10 + n for n in range(len(launchers))] + [3, 4, 5, 6, 7]
    plugins = [
        '    <property name="plugin-1" type="string" value="whiskermenu">\n'
        '      <property name="button-title" type="string" value="应用程序"/>\n'
        '      <property name="show-button-title" type="bool" value="true"/>\n'
        '      <property name="button-icon" type="string" value="org.xfce.panel.applicationsmenu"/>\n'
        '    </property>',
        '    <property name="plugin-2" type="string" value="separator"/>',
    ]
    for n, name in enumerate(launchers):
        plugins.append(
            '    <property name="plugin-%d" type="string" value="launcher">\n'
            '      <property name="items" type="array"><value type="string" value="%s"/></property>\n'
            '    </property>' % (10 + n, name))
    plugins += [
        '    <property name="plugin-3" type="string" value="tasklist">\n'
        '      <property name="flat-buttons" type="bool" value="true"/>\n'
        '      <property name="show-handle" type="bool" value="false"/>\n'
        '      <property name="grouping" type="uint" value="0"/>\n'
        '      <property name="show-labels" type="bool" value="true"/>\n'
        '    </property>',
        '    <property name="plugin-4" type="string" value="separator">\n'
        '      <property name="expand" type="bool" value="true"/>\n'
        '      <property name="style" type="uint" value="0"/>\n'
        '    </property>',
        '    <property name="plugin-5" type="string" value="systray">\n'
        '      <property name="square-icons" type="bool" value="true"/>\n'
        '    </property>',
        '    <property name="plugin-6" type="string" value="clock">\n'
        '      <property name="digital-layout" type="uint" value="3"/>\n'
        '      <property name="digital-time-format" type="string" value="%H:%M"/>\n'
        '    </property>',
        '    <property name="plugin-7" type="string" value="showdesktop"/>',
    ]
    return """<?xml version="1.0" encoding="UTF-8"?>
<channel name="xfce4-panel" version="1.0">
  <property name="configver" type="int" value="2"/>
  <property name="panels" type="array">
    <value type="int" value="1"/>
    <property name="dark-mode" type="bool" value="false"/>
    <property name="panel-1" type="empty">
      <property name="position" type="string" value="p=10;x=0;y=0"/>
      <property name="length" type="uint" value="100"/>
      <property name="position-locked" type="bool" value="true"/>
      <property name="size" type="uint" value="%d"/>
      <property name="icon-size" type="uint" value="20"/>
      <property name="background-style" type="uint" value="1"/>
      <property name="background-rgba" type="array">
        <value type="double" value="0.97"/><value type="double" value="0.97"/>
        <value type="double" value="0.98"/><value type="double" value="0.96"/>
      </property>
      <property name="plugin-ids" type="array">%s</property>
    </property>
  </property>
  <property name="plugins" type="empty">
%s
  </property>
</channel>
""" % (BOT_PANEL_SIZE, "".join('<value type="int" value="%d"/>' % n for n in ids), "\n".join(plugins))


BOT_PANEL_XML = bot_panel_xml([])
BOT_PANEL_CSS = """.xfce4-panel, .xfce4-panel label, .xfce4-panel button, .xfce4-panel button label,
#tasklist-button label, .tasklist button label { color: #23262b; }
.xfce4-panel button:checked label, .tasklist button:checked label { color: #000000; font-weight: bold; }
.xfce4-panel { border-top: 1px solid rgba(0,0,0,0.10); }
"""
_bot_panel_tried = {}


def bot_panel_bus(display):
    return "/tmp/.maclaw-panelbus-%d" % int(display)


def bot_wallpaper():
    try:
        theme = Path("/etc/maclaw/theme").read_text(encoding="utf-8").strip()
    except OSError:
        theme = ""
    base = Path("/usr/share/backgrounds/maclaw")
    for name in (BOT_WALLPAPERS.get(theme), BOT_WALLPAPERS["soft25"]):
        if name and (base / name).is_file():
            return str(base / name)
    return ""


def set_bot_wallpaper(display, log):
    env = os.environ.copy()
    env["DISPLAY"] = ":%d" % int(display)
    wall = bot_wallpaper()
    if wall and shutil.which("feh"):
        argv = ["feh", "--no-fehbg", "--bg-fill", wall]
    elif shutil.which("xsetroot"):
        argv = ["xsetroot", "-solid", "#d7dee8"]
    else:
        return
    try:
        subprocess.call(argv, env=env, stdout=log, stderr=subprocess.STDOUT, timeout=10)
    except (OSError, subprocess.TimeoutExpired):
        pass


BOT_DOCK_NAME = "maclaw-botdock"
BOT_DOCK_SETTINGS = """[net/launchpad/plank/docks/dock1]
position='bottom'
alignment='center'
hide-mode='none'
icon-size=40
zoom-enabled=false
theme='MaClaw-Bot'
show-dock-item=false
lock-items=true
pressure-reveal=false
dock-items=[%s]
"""
# Same rounded translucent bar as MaClaw-Light. Plank paints this alpha itself
# only when a compositor is running; ensure_bot_panel starts picom once for the
# bot display and does not restart it. Without picom the same shape is written
# opaque, so the bar does not become a gray box on black.
BOT_DOCK_THEME = """# MaClaw bot dock (MaClaw-Light). Written by /desktop_supervisor.py.
[PlankTheme]
TopRoundness=18
BottomRoundness=18
LineWidth=0
OuterStrokeColor=255;;255;;255;;70
FillStartColor=255;;255;;255;;150
FillEndColor=244;;247;;252;;128
InnerStrokeColor=255;;255;;255;;90

[PlankDockTheme]
HorizPadding=6
TopPadding=2
BottomPadding=3
ItemPadding=8
IndicatorSize=4
IconShadowSize=0
UrgentBounceHeight=0
LaunchBounceHeight=0
FadeOpacity=1
ClickTime=120
UrgentBounceTime=0
LaunchBounceTime=0
ActiveTime=150
SlideTime=150
FadeTime=150
HideTime=150
GlowSize=0
GlowTime=0
GlowPulseTime=2000
"""
BOT_DOCK_THEME_OPAQUE = """# MaClaw bot dock without a compositor. Same shape, opaque fill.
[PlankTheme]
TopRoundness=18
BottomRoundness=18
LineWidth=0
OuterStrokeColor=228;;232;;238;;255
FillStartColor=252;;253;;255;;255
FillEndColor=244;;247;;252;;255
InnerStrokeColor=255;;255;;255;;255

[PlankDockTheme]
HorizPadding=6
TopPadding=2
BottomPadding=3
ItemPadding=8
IndicatorSize=4
IconShadowSize=0
UrgentBounceHeight=0
LaunchBounceHeight=0
FadeOpacity=1
ClickTime=120
UrgentBounceTime=0
LaunchBounceTime=0
ActiveTime=150
SlideTime=150
FadeTime=150
HideTime=150
GlowSize=0
GlowTime=0
GlowPulseTime=2000
"""
# (dock item, Name, Icon, StartupWMClass, command, installed path). {profile}
# and {home} are this display's Chromium profile and the desktop user's home.
# Same order as the owner's dock: app grid first, then the pinned switcher.
# A launcher is shown only when its program is installed. LibreOffice stays
# in the grid, not pinned.
BOT_DOCK_APPS = (
    ("applications", "应用", DOCK_ICON["apps"], "maclaw-apps", ["/desktop_supervisor.py", "apps"], "/desktop_supervisor.py"),
    ("browser", "Chromium", DOCK_ICON["browser"], "chromium ({profile})", ["/usr/bin/maclaw-browser"], "/usr/bin/maclaw-browser"),
    ("terminal", "终端", DOCK_ICON["terminal"], "Xfce4-terminal", ["xfce4-terminal"], "xfce4-terminal"),
    ("files", "文件管理器", DOCK_ICON["files"], "Thunar", ["thunar"], "thunar"),
    ("home", "主目录", DOCK_ICON["home"], "Thunar", ["thunar", "{home}"], "thunar"),
    ("windows", "窗口", DOCK_ICON["windows"], "maclaw-windows", ["/desktop_supervisor.py", "windows"], "/desktop_supervisor.py"),
)


BOT_DOCK_IDS = {'applications': 'maclaw-apps', 'browser': 'maclaw-bot-browser', 'terminal': 'xfce4-terminal', 'files': 'thunar', 'home': 'maclaw-home', 'windows': 'maclaw-windows'}


def bot_app_env_script(display):
    """Launcher wrapper: what the dock starts runs like the bot's Chromium.

    The dock itself runs on a private bus, with its own config dir and
    without the accessibility bridge. Programs started from it must not
    inherit that: they join the bot display's session bus (one Thunar or
    terminal per bot display, not the owner's), use the desktop user's
    config and stay readable over AT-SPI.
    """
    env = desktop_env(display)
    lines = ["#!/bin/sh", "# Written by /desktop_supervisor.py: dock launcher for bot display :%d." % display,
             "unset NO_AT_BRIDGE GSETTINGS_BACKEND XDG_CONFIG_DIRS SESSION_MANAGER"]
    for name in ("HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "PATH", "DISPLAY", "QT_ACCESSIBILITY", "QT_LINUX_ACCESSIBILITY_ALWAYS_ON"):
        lines.append("export %s=%s" % (name, shlex.quote(env[name])))
    lines.append("export DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/.maclaw-dbus-%d" % display)
    lines.append("export XDG_SESSION_TYPE=x11 XDG_CURRENT_DESKTOP=XFCE")
    lines.append('exec "$@"')
    return "\n".join(lines) + "\n"


def write_bot_dock(key, display, cfg):
    """Settings, launchers and desktop entries of one bot display's dock.

    Written only when the dock is started. A later watch does not call this:
    rewriting the keyfile would make Plank reload and look like a restart.
    """
    user = user_key_of(key)
    if not user:
        return False
    profile = screen_profile(user, display)
    home = os.environ.get("HOME") or "/home/desktop"
    run = cfg / "run"
    write_if_changed(run, bot_app_env_script(display), 0o700)
    apps = cfg / "data" / "applications"
    launchers = cfg / "plank" / "dock1" / "launchers"
    items = []
    for item, name, icon, wmclass, argv, needs in BOT_DOCK_APPS:
        if not (os.path.exists(needs) or shutil.which(needs)):
            continue
        cmd = " ".join(shlex.quote(part.format(profile=profile, home=home)) for part in [str(run)] + argv)
        if item == "applications":
            icon = apps_dock_icon()
        elif item in DOCK_ICON and not ensure_dock_icons()[0]:
            icon = {"browser": "chromium", "terminal": "org.xfce.terminal", "files": "org.xfce.thunar", "home": "user-home", "windows": "preferences-system-windows"}.get(item, icon)
        desktop = "\n".join([
            "[Desktop Entry]", "Type=Application", "Name=%s" % name, "Icon=%s" % icon,
            "Exec=%s" % cmd, "StartupWMClass=%s" % wmclass.format(profile=profile), "Terminal=false", "",
        ])
        # The system's desktop id (shadowed in the dock's XDG_DATA_HOME), so
        # bamf puts a started window on its launcher instead of a new icon.
        path = apps / ("%s.desktop" % BOT_DOCK_IDS.get(item, "maclaw-bot-" + item))
        write_if_changed(path, desktop, 0o600)
        write_if_changed(launchers / ("%s.dockitem" % item), "[PlankDockItemPreferences]\nLauncher=file://%s\n" % path, 0o600)
        items.append("'%s.dockitem'" % item)
    theme = BOT_DOCK_THEME if shutil.which("picom") else BOT_DOCK_THEME_OPAQUE
    write_if_changed(cfg / "data" / "plank" / "themes" / "MaClaw-Bot" / "dock.theme", theme, 0o600)
    write_if_changed(cfg / "glib-2.0" / "settings" / "keyfile", BOT_DOCK_SETTINGS % ", ".join(items), 0o600)
    link = cfg / BOT_DOCK_NAME
    if not link.is_symlink():
        try:
            link.unlink()
        except OSError:
            pass
        # Started under its own name: maclaw-theme's "pgrep -x plank" must
        # keep seeing only the owner's dock.
        os.symlink(shutil.which("plank"), str(link))
    return True


def desktop_menu_entry(text, run):
    """A system desktop entry that starts through the display's wrapper."""
    out = []
    for line in text.splitlines():
        if line.startswith("DBusActivatable="):
            continue  # D-Bus activation would start it on the panel's private bus
        if line.startswith("TryExec="):
            continue
        if line.startswith("Exec="):
            line = "Exec=%s %s" % (shlex.quote(str(run)), line[5:])
        out.append(line)
    return "\n".join(out) + "\n"


def quit_display_panels(display):
    """Quit a leftover full taskbar on this display. Never touches Plank.

    An older supervisor started xfce4-panel and killed the dock. After this
    file is deployed the next watch quits that panel once, so an already
    running container converges without a rebuild. The owner's session dock
    and a bot dock are left running.
    """
    for entry in PROC.iterdir():
        if not entry.name.isdigit():
            continue
        pid = int(entry.name)
        argv = proc_argv(pid)
        if not argv or os.path.basename(argv[0]) != "xfce4-panel":
            continue
        try:
            raw = (entry / "environ").read_bytes().split(b"\0")
        except OSError:
            continue
        if ("DISPLAY=:%d" % display).encode() in raw or ("DISPLAY=:%d.0" % display).encode() in raw:
            kill_pid(pid)


def ensure_bot_panel(key, display, pids=None, log=None):
    """Wallpaper and the bottom-centered dock on a running display.

    The owner's Plank is started by XFCE autostart. A bot has no session, so
    this starts Plank once on a private bus. A later watch only checks that
    the recorded dock is still alive. It restarts that dock once when the
    pinned app grid is missing from its keyfile, and does not keep restarting
    it. A leftover xfce4-panel is quit. Never starts the full taskbar and
    never touches Chromium. MACLAW_BOT_PANEL=0 skips the dock.
    """
    if os.environ.get("MACLAW_BOT_PANEL", "1").strip() == "0":
        return
    if not Path("/tmp/.X11-unix/X%d" % display).exists():
        return
    if pids is None:
        pids = current_pids(key, display)
    quit_display_panels(display)
    try:
        reserve_dock_workarea(display)
    except Exception as exc:  # a missing xfconf must not stop the dock
        print("dock margin: %s" % exc, file=sys.stderr)
    if display == DISPLAY_MIN:
        # The session dock is not this process. Leave it alone, including
        # when it has not appeared yet: the next watch must not start a second one.
        # A binary user db ignores the text rewrite, so pin the grid once
        # through the session bus when that bus is already up.
        try:
            pin_session_dock_items(display)
        except Exception as exc:  # a missing dconf must not stop the watch
            print("dock items: %s" % exc, file=sys.stderr)
        try:
            _wrote, changed = ensure_dock_icons()
            if changed:
                reload_dock_icons(display)
        except Exception as exc:  # an old icon must not stop the watch
            print("dock icons: %s" % exc, file=sys.stderr)
        return
    panel = pids.get("panel")
    restart_now = False
    if pid_alive(panel):
        argv = proc_argv(panel) or [""]
        if os.path.basename(argv[0]) == BOT_DOCK_NAME:
            # An already running bot dock keeps its keyfile. Rewrite and
            # restart it once when the app grid is missing, then fall through.
            cfg = ROOT / key / "panel-config"
            keyfile = cfg / "glib-2.0" / "settings" / "keyfile"
            try:
                stale = "applications.dockitem" not in keyfile.read_text(encoding="utf-8")
            except OSError:
                stale = True
            if not stale:
                try:
                    _wrote, changed = ensure_dock_icons()
                    if changed:
                        reload_dock_icons(display)
                except Exception as exc:
                    print("dock icons: %s" % exc, file=sys.stderr)
                return
            try:
                if not write_bot_dock(key, display, cfg):
                    return
            except OSError:
                return
            kill_pid(pids.pop("panel", None))
            kill_pid(pids.pop("panelbus", None))
            restart_now = True
        else:
            # A panel recorded by an older supervisor. Quit it, then start the dock
            # below. A dock that is already the recorded process is never killed.
            kill_pid(pids.pop("panel", None))
            kill_pid(pids.pop("panelbus", None))
    now = time.time()
    if not restart_now and now - _bot_panel_tried.get(key, 0) < BOT_PANEL_RETRY_SECONDS:
        return
    _bot_panel_tried[key] = now
    if shutil.which("plank") is None or shutil.which("dbus-daemon") is None:
        return
    home = ROOT / key
    home.mkdir(mode=0o700, exist_ok=True)
    if log is None:
        log = open(home / "desktop.log", "ab")
    set_bot_wallpaper(display, log)
    cfg = home / "panel-config"
    try:
        if not write_bot_dock(key, display, cfg):
            return
    except OSError as exc:
        print("desktop dock config: %s" % exc, file=sys.stderr)
        return
    env = desktop_env(display)
    env["XDG_CONFIG_HOME"] = str(cfg)
    env["XDG_CONFIG_DIRS"] = str(cfg)
    env["XDG_DATA_HOME"] = str(cfg / "data")
    env["GSETTINGS_BACKEND"] = "keyfile"
    env["NO_AT_BRIDGE"] = "1"
    for name in ("QT_ACCESSIBILITY", "QT_LINUX_ACCESSIBILITY_ALWAYS_ON", "SESSION_MANAGER"):
        env.pop(name, None)
    bus = bot_panel_bus(display)
    kill_pid(pids.pop("panelbus", None))
    try:
        os.unlink(bus)
    except OSError:
        pass
    pids["panelbus"] = spawn(["dbus-daemon", "--session", "--nofork", "--nopidfile", "--address=unix:path=%s" % bus], env, log).pid
    for _ in range(40):
        if Path(bus).exists():
            break
        time.sleep(0.05)
    env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=%s" % bus
    # One compositor for this display, started with the dock and not again.
    # Plank's translucent fill is a gray box on black without it.
    if shutil.which("picom") and not pids.get("picom"):
        picom = ["picom"]
        if Path("/etc/xdg/picom.conf").is_file():
            picom += ["--config", "/etc/xdg/picom.conf"]
        picom += ["--backend", "xrender", "--daemon"]
        pids["picom"] = spawn(picom, env, log).pid
    # The symlink name is what pgrep and desktop_part see. Plank has no
    # --preferences flag; GSETTINGS_BACKEND=keyfile reads the file written above.
    pids["panel"] = spawn([str(cfg / BOT_DOCK_NAME)], env, log).pid
    write_pids(key, pids)
    log_event("desktop_dock_started", key=key, display=display)


def ensure_gates():
    """The owner's CDP and noVNC gates, running the current supervisor code.

    Bot displays reach the outside only through them. They run even while
    the owner's own desktop is stopped. Gates started by an older supervisor
    do not know bot tokens, so they are replaced once.
    """
    owner = owner_key()
    if not owner or in_tool_workspace():
        return
    registry = load_registry()
    users = registry.setdefault("users", {})
    entry = users.get(owner)
    if entry is None:
        entry = {"display": DISPLAY_MIN, "last_used": 0}
        users[owner] = entry
    token = entry.get("token")
    if not token or not valid_key(token):
        token = secrets.token_hex(16)
        entry["token"] = token
        save_registry(registry)
    pids = current_pids(owner, DISPLAY_MIN)
    code = supervisor_code()
    changed = False
    for name, port, target in (
        ("proxy", proxy_port(DISPLAY_MIN), chrome_cdp_port(DISPLAY_MIN)),
        ("vgate", VNC_GATE_PORT, VNC_WEBSOCKIFY_PORT),
    ):
        if pid_alive(pids.get(name)) and pids.get(name + "_code") == code:
            continue
        kill_pid(pids.get(name))
        for _ in range(20):
            if not port_open(port):
                break
            time.sleep(0.1)
        home = ROOT / owner
        home.mkdir(mode=0o700, exist_ok=True)
        log = open(home / "desktop.log", "ab")
        proc = spawn([sys.executable, __file__, "gate", str(port), str(target), token], os.environ.copy(), log)
        pids[name] = proc.pid
        pids[name + "_code"] = code
        changed = True
    if changed:
        write_pids(owner, pids)


def ensure_bot_vnc(key, display):
    """x11vnc + websockify for one bot display, started on the first view."""
    if shutil.which("x11vnc") is None or shutil.which("websockify") is None:
        return 0
    with desktop_lock():
        if not desktop_running(key):
            return 0
        pids = current_pids(key, display)
        ws = vnc_ws_port(display)
        if pid_alive(pids.get("x11vnc")) and pid_alive(pids.get("vnc")):
            return ws
        kill_pid(pids.get("vnc"))
        kill_pid(pids.get("x11vnc"))
        log = open(ROOT / key / "desktop.log", "ab")
        env = os.environ.copy()
        env["DISPLAY"] = ":%d" % display
        rfb = vnc_rfb_port(display)
        # x11vnc carries no audio. The sound card is the same one (audio_env);
        # the browser plays it through the token-checked /audio endpoint.
        x11 = spawn(["x11vnc", "-display", ":%d" % display, "-nopw", "-localhost", "-forever", "-shared", "-rfbport", str(rfb)], env, log)
        web = spawn(["websockify", "--web", "/usr/share/novnc", "127.0.0.1:%d" % ws, "localhost:%d" % rfb], env, log)
        pids["x11vnc"] = x11.pid
        pids["vnc"] = web.pid
        write_pids(key, pids)
        for _ in range(40):
            if port_open(ws) and port_open(rfb):
                break
            time.sleep(0.1)
        return ws


def start_bot_fcitx(key, display):
    """The input method for a person typing on a bot display (lazy)."""
    if shutil.which("fcitx5") is None:
        return
    pids = current_pids(key, display)
    if pid_alive(pids.get("fcitx")):
        return
    env = desktop_env(display)
    bus = Path("/tmp/.maclaw-dbus-%d" % display)
    if bus.exists():
        env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=%s" % bus
    log = open(ROOT / key / "desktop.log", "ab")
    pids["fcitx"] = spawn(["fcitx5"], env, log).pid
    write_pids(key, pids)


def bot_gate_route(listen_port, credential):
    """(local port, bot key) for a bot token on one of the owner's gates."""
    if not credential or listen_port not in (VNC_GATE_PORT, proxy_port(DISPLAY_MIN)):
        return None
    users = load_registry().get("users", {}) or {}
    for key, entry in users.items():
        token = str((entry or {}).get("token") or "")
        if not token or not is_bot_key(key) or not hmac.compare_digest(token, credential):
            continue
        try:
            display = int(entry.get("display") or 0)
        except (TypeError, ValueError):
            return None
        if not (DISPLAY_MIN < display <= DISPLAY_MAX):
            return None
        if listen_port == VNC_GATE_PORT:
            port = ensure_bot_vnc(key, display)
            reap_children()
            return (port, key) if port else None
        port = chrome_cdp_port(display)
        return (port, key) if port else None
    return None


class BotTraffic:
    """Marks bot activity, and person input on a bot's noVNC connection.

    The viewer's bytes are WebSocket frames carrying the RFB client stream.
    A key event, a pointer event with a button down, or a paste is a person
    acting on that display; the bot yields while that is recent.
    """

    SIZES = {0: 20, 3: 10, 4: 8, 5: 6, 150: 10, 248: 12}

    def __init__(self, key, sniff_input):
        self.key = key
        self.sniff = sniff_input
        self.saw_input = False
        self.frames = b""
        self.rfb = b""
        self.stage = 0

    def feed(self, data):
        # Viewing traffic must not reset idle. Input events below still mark
        # human_input so a takeover yields correctly.
        if not self.sniff:
            return
        try:
            self.frames += data
            if len(self.frames) > (1 << 20):
                self.sniff = False
                return
            self._frames()
        except (ValueError, IndexError, struct.error):
            self.sniff = False

    def _frames(self):
        buf = self.frames
        while len(buf) >= 2:
            length = buf[1] & 0x7F
            pos = 2
            if length == 126:
                if len(buf) < 4:
                    break
                length = struct.unpack(">H", buf[2:4])[0]
                pos = 4
            elif length == 127:
                if len(buf) < 10:
                    break
                length = struct.unpack(">Q", buf[2:10])[0]
                pos = 10
            mask = b""
            if buf[1] & 0x80:
                mask = buf[pos:pos + 4]
                pos += 4
            if len(buf) < pos + length:
                break
            payload = buf[pos:pos + length]
            if mask:
                payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
            if buf[0] & 0x0F in (0, 1, 2):
                self.rfb += payload
                self._messages()
            buf = buf[pos + length:]
        self.frames = buf

    def _messages(self):
        data = self.rfb
        while True:
            if self.stage == 0:  # ProtocolVersion
                if len(data) < 12:
                    break
                data, self.stage = data[12:], 1
            elif self.stage in (1, 2):  # security type, ClientInit
                if len(data) < 1:
                    break
                data, self.stage = data[1:], self.stage + 1
            else:
                if not data:
                    break
                kind = data[0]
                if kind in self.SIZES:
                    need = self.SIZES[kind]
                elif kind == 2:
                    if len(data) < 4:
                        break
                    need = 4 + 4 * struct.unpack(">H", data[2:4])[0]
                elif kind == 6:
                    if len(data) < 8:
                        break
                    need = 8 + struct.unpack(">I", data[4:8])[0]
                elif kind == 251:
                    if len(data) < 8:
                        break
                    need = 8 + 16 * data[6]
                else:
                    self.sniff = False
                    break
                if len(data) < need:
                    break
                if kind in (4, 6, 248) or (kind == 5 and data[1] != 0):
                    touch_bot_file(self.key, "human_input")
                    self.saw_input = True
                data = data[need:]
        self.rfb = data


# Browser window self-heal (seen live 10-22: the bot display's Chromium window
# was minimized during a takeover; the viewer showed only the wallpaper and
# nobody could bring it back). On a bot display, a Chromium top-level window
# that exists but is not viewable (minimized / unmapped) while no Chromium
# window is viewable is mapped and activated again. Checked by the bot
# watcher (after it was seen hidden on two ticks), on viewer open, and on
# hand-back. MACLAW_BOT_WINDOW_HEAL=0 disables it.

_heal_hidden_since = {}


def _xdo(display, *args, timeout=3):
    try:
        out = subprocess.run(["xdotool"] + list(args), env=dict(os.environ, DISPLAY=":%d" % display),
                             capture_output=True, text=True, timeout=timeout)
        return out.returncode, out.stdout
    except (OSError, subprocess.SubprocessError):
        return 1, ""


def _window_state(display, wid):
    try:
        out = subprocess.run(["xwininfo", "-id", wid], env=dict(os.environ, DISPLAY=":%d" % display),
                             capture_output=True, text=True, timeout=3).stdout
    except (OSError, subprocess.SubprocessError):
        return "", 0
    state, width = "", 0
    for line in out.splitlines():
        line = line.strip()
        if line.startswith("Map State:"):
            state = line.split(":", 1)[1].strip()
        elif line.startswith("Width:"):
            try:
                width = int(line.split(":", 1)[1])
            except ValueError:
                pass
    return state, width


# Chromium's external-protocol prompt ("Open xdg-open?") is a modal that
# lives INSIDE the browser window: it eats every click meant for the page,
# so a shopping page that fires a deep link wedges the bot until somebody
# answers it. Escape is its cancel button: the deep link is dropped and
# nothing is handed to the OS. Measured on Chromium 156 (2026-12-08): the
# prompt was cancelled this way on a live bot display, and the page below
# it kept working.
#
# The prompt has no X11 window of its own (wmctrl does not see it) and the
# accessibility tree keeps its frame after the prompt closed, so neither
# tells a live prompt from a closed one. The screen is read instead.
EXTERNAL_PROTOCOL_DIALOG_MARKERS = (
    "wants to open this application",  # Chromium's prompt text
    "xdg-open",                        # the app name when no scheme handler exists
    "app deep links",                  # the no-op handler for shopping schemes
)
# The prompt sits in the middle of the browser window; this crop holds its
# title, its text and its checkbox.
EXTERNAL_PROTOCOL_DIALOG_CROP = "700x320+300+50"

_dialog_check_at = {}


def external_protocol_dialog_visible(display):
    """True when Chromium's external-protocol prompt is on screen.

    The screen is captured, the area the prompt is drawn in is cut out and
    read. Reading the whole screen takes seconds; the crop takes a third
    of a second.
    """
    env = dict(os.environ, DISPLAY=":%d" % int(display))
    shot = Path("/tmp/maclaw-dialog-%d.png" % int(display))
    crop = Path("/tmp/maclaw-dialog-%d-crop.png" % int(display))
    deadline = time.time() + 6
    try:
        subprocess.run(["import", "-window", "root", str(shot)], env=env,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                       timeout=max(1, deadline - time.time()))
        subprocess.run(["convert", str(shot), "-crop", EXTERNAL_PROTOCOL_DIALOG_CROP,
                        "+repage", str(crop)],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                       timeout=max(1, deadline - time.time()))
        done = subprocess.run(["tesseract", str(crop), "stdout"], env=env,
                              stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                              timeout=max(1, deadline - time.time()))
    except (OSError, subprocess.SubprocessError):
        return False
    text = (done.stdout or b"").decode("utf-8", "replace").lower()
    return any(marker in text for marker in EXTERNAL_PROTOCOL_DIALOG_MARKERS)


def dismiss_external_protocol_dialog(key, display, min_gap=4.0):
    """Cancel Chromium's external-protocol prompt on this display.

    Returns True when a prompt was cancelled. Only the browser window is
    touched, and only while it has the focus.
    """
    if os.environ.get("MACLAW_EXTERNAL_DIALOG_GUARD", "1").strip() == "0":
        return False
    if shutil.which("xdotool") is None:
        return False
    now = time.time()
    if now - _dialog_check_at.get(display, 0.0) < min_gap:
        return False
    _dialog_check_at[display] = now
    focused = ""
    for probe in ("getwindowfocus", "getactivewindow"):
        code, out = _xdo(display, probe)
        if code == 0 and out.strip():
            focused = out.strip().split()[0]
            break
    if not focused:
        return False
    # Only the browser is touched. The prompt is inside the browser window,
    # so it is the browser that has the focus; a window of its own would
    # carry the prompt's own title.
    code, title = _xdo(display, "getwindowname", focused)
    title = title.strip()
    if code != 0 or not title:
        return False
    if "chromium" not in title.lower():
        return False
    if not external_protocol_dialog_visible(display):
        return False
    _xdo(display, "key", "--clearmodifiers", "Escape")
    log_event("external_protocol_dialog_dismissed", key=key, display=display, window=title[:80])
    return True


def heal_browser_window(key, display, source="watch", wait_ticks=0):
    """Map and activate a hidden Chromium window on a bot display. Returns True
    when a window was restored."""
    if os.environ.get("MACLAW_BOT_WINDOW_HEAL", "1").strip() == "0" or shutil.which("xdotool") is None:
        return False
    if not is_bot_key(key) or not Path("/tmp/.X11-unix/X%d" % display).exists():
        return False
    code, out = _xdo(display, "search", "--class", "chromium")
    if code != 0 or not out.strip():
        _heal_hidden_since.pop(key, None)
        return False
    hidden = []
    for wid in out.split():
        state, width = _window_state(display, wid)
        if width < 200:
            continue  # helper / tooltip windows
        if state == "IsViewable":
            _heal_hidden_since.pop(key, None)
            return False
        _, name = _xdo(display, "getwindowname", wid)
        if name.strip():
            hidden.append((width, wid, name.strip()))
    if not hidden:
        return False
    ticks = _heal_hidden_since.get(key, 0) + 1
    _heal_hidden_since[key] = ticks
    if ticks <= wait_ticks:
        return False
    hidden.sort(reverse=True)
    _, wid, name = hidden[0]
    _xdo(display, "windowmap", wid)
    _xdo(display, "windowactivate", wid)
    _heal_hidden_since.pop(key, None)
    log_event("window_restored", key=key, display=display, source=source, title=name[:80])
    return True


def watch_bot(key, display):
    idle_limit = env_int("MACLAW_BOT_IDLE_SECONDS", BOT_IDLE_SECONDS)
    while desktop_running(key):
        stopped = False
        try:
            dismiss_external_protocol_dialog(key, display)
        except Exception as exc:  # never break the watcher
            print("external dialog guard: %s" % exc, file=sys.stderr)
        with desktop_lock():
            if desktop_running(key):
                ensure_gates()
                keep_screen_awake(display)
                ensure_bot_panel(key, display)
                try:
                    heal_browser_window(key, display, "watch", wait_ticks=1)
                except Exception as exc:  # never break the watcher
                    print("window heal: %s" % exc, file=sys.stderr)
                if takeover_state(key) is None and time.time() - bot_last_activity(key) >= idle_limit:
                    print("bot display %s idle, stopping" % key, file=sys.stderr)
                    log_event("display_idle_timeout", key=key, idle_limit=idle_limit)
                    stop_desktop(key)
                    stopped = True
        reap_children()
        if stopped:
            break
        try:
            takeover_expire_if_idle(key)
        except Exception as exc:  # never break the watcher
            print("takeover expire: %s" % exc, file=sys.stderr)
        time.sleep(5)
    return 0


def ctl_bot_key(request):
    key = str(request.get("key") or "")
    if not is_bot_key(key):
        raise ValueError("this is not a bot display")
    return key


SRV_ID_RE = re.compile(r"^[A-Za-z0-9_.:-]{1,80}$")


def note_srv_ids(key, request):
    """Remember MaClawSrv's bot and run id for this screen key, so later
    supervisor events carry srv_bot / srv_run and join the run file."""
    ids = {}
    for name in ("srv_bot", "srv_run"):
        value = str(request.get(name) or "").strip()
        if value and SRV_ID_RE.match(value):
            ids[name] = value
    if not ids or not key:
        return
    path = ROOT / key / "srv_ids.json"
    try:
        if json.loads(path.read_text(encoding="utf-8")) == ids:
            return
    except (OSError, ValueError):
        pass
    try:
        path.parent.mkdir(mode=0o700, exist_ok=True)
        path.write_text(json.dumps(ids), encoding="utf-8")
    except OSError:
        pass


def srv_ids(key):
    try:
        data = json.loads((ROOT / key / "srv_ids.json").read_text(encoding="utf-8"))
        return data if isinstance(data, dict) else {}
    except (OSError, ValueError):
        return {}


def http_devtools(port, method, path):
    """One request to Chromium's DevTools HTTP endpoint (served by the
    browser process, so it answers even when a tab's renderer is hung)."""
    sock = socket.create_connection(("127.0.0.1", port), 3)
    try:
        sock.settimeout(3)
        sock.sendall(("%s %s HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nContent-Length: 0\r\nConnection: close\r\n\r\n" % (method, path, port)).encode("ascii"))
        buf = bytearray()
        while True:
            try:
                chunk = sock.recv(65536)
            except (TimeoutError, socket.timeout):
                break
            if not chunk:
                break
            buf += chunk
    finally:
        sock.close()
    return bytes(buf)


def pick_hung_page(pages, url):
    """The tab a timed-out step was on: same URL, else same origin, else the
    first listed page (Chromium lists the most recently active first)."""
    want = str(url or "").strip()
    origin = page_origin(want)
    for item in pages:
        if want and str(item.get("url") or "").rstrip("/") == want.rstrip("/"):
            return item
    for item in pages:
        if origin and page_origin(item.get("url") or "") == origin:
            return item
    return pages[0] if pages else None


PAGE_ALIVE_PROBE = (
    "(() => { const filled = [...document.querySelectorAll('input:not([type=hidden]):not([type=password]),textarea,[contenteditable=\"true\"],[contenteditable=\"\"]')]"
    ".some(e => String(e.value || e.innerText || '').trim().length > 0); "
    "return {state: document.readyState, filled: filled, text: (document.body && document.body.innerText || '').length}; })()"
)


def page_alive(target, timeout=8):
    """Ask the tab's renderer for its state. None means it did not answer
    (hung or crashed); otherwise {state, filled, text}."""
    ws = str((target or {}).get("webSocketDebuggerUrl") or "")
    if not ws.startswith("ws://"):
        return None
    try:
        with cdp_connection(ws) as conn:
            conn.sock.settimeout(timeout)
            result = conn.call("Runtime.evaluate", {"expression": PAGE_ALIVE_PROBE, "returnByValue": True})
    except (OSError, ValueError, TypeError):
        return None
    value = cdp_eval_value(result)
    return value if isinstance(value, dict) else None


def page_unstick(key, url):
    """Close a tab whose renderer stopped answering and open its URL again.
    Seen live 10-22: zhuanlan.zhihu.com/write hung while loading, and every
    later screenshot / probe / app_list timed out at 90 s for 8 minutes.
    MaClawSrv asks for this (bot_state unstick=<url>) after a step timeout."""
    if os.environ.get("MACLAW_BOT_PAGE_UNSTICK", "1").strip() == "0":
        return {"done": False, "why": "disabled"}
    port = chrome_debug_port(key)
    try:
        pages = browser_pages(http_json_any("127.0.0.1", port, "/json/list"))
    except (OSError, ValueError, TypeError) as exc:
        return {"done": False, "why": "devtools list failed: %s" % exc}
    target = pick_hung_page(pages, url)
    if target is None:
        return {"done": False, "why": "no page"}
    # A slow step is usually load, not a dead tab (10-31 papers: three
    # reopenings of a filled Xiaohongshu editor). Reopen only a renderer that
    # does not answer; a live page, above all one with entered text, stays.
    alive = page_alive(target)
    if alive is not None:
        why = "alive_with_content" if alive.get("filled") else "alive_slow"
        log_event("page_unstick_skipped", key=key, url=str(target.get("url") or "")[:200], reason=why,
                  state=str(alive.get("state") or ""))
        return {"done": False, "why": why}
    reopen = str(url or "").strip() or str(target.get("url") or "")
    if not reopen.startswith(("http://", "https://")):
        reopen = str(target.get("url") or "")
    try:
        http_devtools(port, "GET", "/json/close/%s" % quote(str(target.get("id") or ""), safe=""))
        new_id = ""
        if reopen.startswith(("http://", "https://")):
            raw = http_devtools(port, "PUT", "/json/new?%s" % quote(reopen, safe=":/?&=%#@+,;~"))
            try:
                new_id = str(json.loads(http_message_body(raw).decode("utf-8")).get("id") or "")
            except (ValueError, UnicodeError, AttributeError):
                new_id = ""
            if new_id:
                http_devtools(port, "GET", "/json/activate/%s" % quote(new_id, safe=""))
    except OSError as exc:
        return {"done": False, "why": "devtools call failed: %s" % exc}
    log_event("page_unstick", key=key, closed=str(target.get("url") or "")[:200], reopened=reopen[:200],
              reason="renderer_not_answering")
    return {"done": True, "closed": str(target.get("url") or "")[:200], "reopened": reopen[:200]}


def ctl_bot_state(request):
    key = ctl_bot_key(request)
    note_srv_ids(key, request)
    if "unstick" in request:
        return {"ok": True, "unstick": page_unstick(key, str(request.get("unstick") or ""))}
    if request.get("watch"):
        # Hub's takeover watcher: read-only, never counts as activity (the
        # display may still idle-stop), and hands out each automatic hand
        # back's resume exactly once.
        state = takeover_state(key)
        return {"ok": True, "takeover": state is not None,
                "since": int((state or {}).get("since") or 0), "resume": pop_bot_json(key, "handback_resume.json")}
    wait_restore_done(key)
    touch_bot_file(key, "activity")
    takeover_expire_if_idle(key)
    handed = pop_auto_handback(key)
    human = bot_file_age(key, "human_input")
    state = takeover_state(key)
    yield_limit = env_int("MACLAW_BOT_HUMAN_YIELD_SECONDS", BOT_HUMAN_YIELD_SECONDS)
    # The input lease between the person and the bot. A takeover or input
    # within INPUT_LEASE_SECONDS is the person's; otherwise the bot, which is
    # asking because it is about to act, takes it (bot_input), and an H.264
    # viewer shows "Bot 正在操作".
    should_yield = state is not None or (human is not None and human < max(yield_limit, INPUT_LEASE_SECONDS))
    if not should_yield:
        touch_bot_file(key, "bot_input", force=True)
    return {
        "ok": True,
        "running": desktop_running(key),
        "takeover": state is not None,
        "reason": str((state or {}).get("reason") or ""),
        "human_input_age": int(human) if human is not None else -1,
        "lease": "human" if should_yield else "bot",
        "lease_ttl": INPUT_LEASE_SECONDS,
        "yield": should_yield,
        "auto_handback": handed is not None,
        "auto_handback_idle": int((handed or {}).get("idle_seconds") or 0),
        "auto_handback_trigger": str((handed or {}).get("trigger") or "idle"),
    }


def takeover_idle_limit():
    """Seconds without person input after which a takeover hands the desktop
    back to the bot by itself. 0 turns it off."""
    raw = os.environ.get("MACLAW_BOT_TAKEOVER_IDLE_SECONDS", "").strip()
    try:
        return max(0, int(raw))
    except ValueError:
        return TAKEOVER_IDLE_SECONDS


def takeover_expire_if_idle(key, now=None):
    """A human takeover is temporary: once nobody has touched the display for
    the idle limit, end it the same way a hand back does. The deadline lives in
    takeover.json (expires_at) so it survives a supervisor restart. Returns
    True when it ended the takeover."""
    path = ROOT / key / "takeover.json"
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return False
    if not isinstance(data, dict):
        return False
    now = time.time() if now is None else now
    # A login or captcha uses the long ceiling, not the 90 s timer. The short
    # one is for someone who opened the screen and walked off. Ending a login
    # that soon stops the display before they arrive, and the next look
    # attaches to that stopped screen.
    # Payment is decided first: a checkout page usually says both ("登录京东
    # 并支付", "支付需要输入验证码"), and the payment ceiling is the long one
    # (2 h) so the bot does not take the screen back while a person pays. The
    # login probe must not end a payment takeover either: a cashier without a
    # password box looks "through" the moment the captcha is solved.
    reason = str(data.get("reason") or "")
    payment = payment_takeover(reason)
    login = login_takeover(reason)
    # A publish handoff ends on its own once the page says the post went
    # through: the person was asked to click the button, the page reports
    # it, and the bot takes its screen back. login_takeover() leaves the
    # publish reasons out (they are not sign-ins), so the probe has to be
    # asked for them on their own - otherwise the published check inside
    # takeover_login_done is dead code and a publish takeover can only end
    # by the idle timer (2026-12-08).
    publish = bool(PUBLISH_TAKEOVER_RE.search(reason))
    if (login or publish) and not payment and takeover_login_done(key, data, now):
        return True
    try:
        limit = int(data.get("idle_seconds") if data.get("idle_seconds") is not None else takeover_idle_limit())
    except (TypeError, ValueError):
        limit = takeover_idle_limit()
    if payment:
        limit = PAYMENT_TAKEOVER_IDLE_SECONDS
    elif login:
        limit = LOGIN_TAKEOVER_IDLE_SECONDS
    if limit <= 0:
        return False
    try:
        since = float(data.get("since") or 0)
    except (TypeError, ValueError):
        since = 0.0
    last = since
    try:
        last = max(last, (ROOT / key / "human_input").stat().st_mtime)
    except OSError:
        pass
    expires = int(last + limit)
    if now < expires:
        if (login or publish) and not payment and takeover_login_done(key, data, now):
            return True
        if data.get("expires_at") != expires:
            data["expires_at"] = expires
            data["idle_seconds"] = limit
            try:
                path.write_text(json.dumps(data), encoding="utf-8")
            except OSError:
                pass
        return False
    log_event("takeover_auto_handback", key=key, idle_seconds=limit,
              reason=str(data.get("reason") or "")[:120], expired_at=expires)
    ctl_takeover_end({"key": key, "source": "auto_handback"})
    note_handback_resume(key, data, "idle", now, idle_seconds=limit)
    try:
        (ROOT / key / "auto_handback.json").write_text(json.dumps(
            {"at": int(now), "idle_seconds": limit, "reason": str(data.get("reason") or "")[:120]}), encoding="utf-8")
    except OSError:
        pass
    return True


# A takeover asked for to sign in or pass a captcha ends by itself once the
# page shows the person is through: the bot need not wait for 交还.
LOGIN_TAKEOVER_RE = re.compile(r"登录|登陆|扫码|二维码|验证码|人机验证|滑块|captcha|log ?in|sign ?in|verif", re.I)
PAYMENT_TAKEOVER_RE = re.compile(r"payment|支付|付款|收银|结算|checkout|cashier", re.I)


def payment_takeover(reason):
    return bool(PAYMENT_TAKEOVER_RE.search(str(reason or "")))
PUBLISH_TAKEOVER_RE = re.compile(r"发布|发表|提交|publish|post\b|submit", re.I)
LOGIN_URL_RE = re.compile(r"login|signin|sign_in|sign-in|passport|/auth|account/|sso\.|captcha|verify|challenge", re.I)
LOGIN_PROBE_SECONDS = 5
LOGIN_PAGE_PROBE = (
    "(() => { const vis = e => { const r = e.getBoundingClientRect(); const st = getComputedStyle(e); "
    "return r.width > 0 && r.height > 0 && st.visibility !== 'hidden' && st.display !== 'none'; }; "
    "const pw = [...document.querySelectorAll('input[type=password]')].some(vis); "
    "const box = [...document.querySelectorAll('[class*=login i],[class*=captcha i],[id*=login i],[id*=captcha i],iframe[src*=captcha i]')]"
    ".some(e => vis(e) && e.getBoundingClientRect().width > 200 && e.getBoundingClientRect().height > 150); "
    "const qr = /扫码登录|二维码登录|验证码登录|安全验证|拖动滑块/.test((document.body && document.body.innerText || '').slice(0, 20000)); "
    "const published = /发布成功|发表成功|已发布|笔记发布成功|published successfully/i.test((document.body && document.body.innerText || '').slice(0, 20000)); "
    "return {url: location.href, state: document.readyState, form: pw || box || qr, published: published}; })()"
)


def login_takeover(reason):
    reason = str(reason or "")
    return bool(LOGIN_TAKEOVER_RE.search(reason)) and not PUBLISH_TAKEOVER_RE.search(reason)


def login_page_state(key):
    """{url, state, form} of the frontmost page, or None when unknown."""
    try:
        pages = browser_pages(http_json_any("127.0.0.1", chrome_debug_port(key), "/json/list"))
    except Exception:
        return None
    if not pages:
        return None
    ws = str(pages[0].get("webSocketDebuggerUrl") or "")
    try:
        with cdp_connection(ws) as conn:
            conn.sock.settimeout(4)
            result = conn.call("Runtime.evaluate", {"expression": LOGIN_PAGE_PROBE, "returnByValue": True})
    except (OSError, ValueError, TypeError):
        return None
    value = cdp_eval_value(result)
    return value if isinstance(value, dict) else None


def bot_screen_has_site_page(key):
    """True when the browser still shows a site page.

    A takeover asked for a sign-in needs one. When every tab is about:blank
    or chrome://newtab the page the person was asked to sign in on is gone
    (the browser restarted, or the renderer crashed), so the handoff can
    never finish. Unknown (the browser cannot be reached) keeps the
    takeover: only a screen that is really blank may end it."""
    try:
        pages = browser_pages(http_json_any("127.0.0.1", chrome_debug_port(key), "/json/list"))
    except Exception:
        return True
    if not pages:
        return True
    for page in pages:
        url = str(page.get("url") or "")
        if url.startswith("http://") or url.startswith("https://"):
            return True
    return False


PUBLISHED_URL_RE = re.compile(r"[?&](published|publish_success|success)=(true|1)\b", re.I)
PUBLISH_YIELD_SECONDS = 3


def page_shows_published(state):
    if not isinstance(state, dict):
        return False
    return bool(PUBLISHED_URL_RE.search(str(state.get("url") or ""))) or bool(state.get("published"))


def page_shows_signed_in(state):
    if not isinstance(state, dict) or state.get("state") != "complete":
        return False
    url = str(state.get("url") or "")
    if not url.startswith("http") or LOGIN_URL_RE.search(url.split("?", 1)[0]):
        return False
    return not state.get("form")


def takeover_login_done(key, data, now):
    """During a login/captcha takeover, end it once the page shows the person
    is signed in and they have not touched the display for the yield window
    (never while they are typing). Probed at most every LOGIN_PROBE_SECONDS."""
    reason = str(data.get("reason") or "")
    publish = bool(PUBLISH_TAKEOVER_RE.search(reason))
    if not publish and not login_takeover(reason):
        return False
    try:
        since = float(data.get("since") or 0)
    except (TypeError, ValueError):
        since = 0.0
    last = since
    try:
        last = max(last, (ROOT / key / "human_input").stat().st_mtime)
    except OSError:
        pass
    if now - last < (PUBLISH_YIELD_SECONDS if publish else BOT_HUMAN_YIELD_SECONDS):
        return False
    probed = _login_probe_at.get(key, 0)
    if now - probed < LOGIN_PROBE_SECONDS:
        return False
    _login_probe_at[key] = now
    state = login_page_state(key)
    trigger = "published" if publish else "signed_in"
    if not (page_shows_published(state) if publish else page_shows_signed_in(state)):
        # A sign-in takeover whose page is gone can never finish: the tab the
        # person was asked to sign in on died with the browser (a restart or a
        # crashed renderer leaves about:blank / chrome://newtab). Holding the
        # desktop for the six hour login ceiling would freeze the bot over a
        # page that no longer exists, so hand it back and let the bot
        # navigate again.
        if not publish and now - since >= BLANK_PAGE_HANDBACK_SECONDS and not bot_screen_has_site_page(key):
            log_event("takeover_auto_handback", key=key, trigger="blank_page",
                      reason=str(data.get("reason") or "")[:120])
            ctl_takeover_end({"key": key, "source": "auto_handback"})
            note_handback_resume(key, data, "blank_page", now)
            try:
                (ROOT / key / "auto_handback.json").write_text(json.dumps(
                    {"at": int(now), "trigger": "blank_page",
                     "reason": str(data.get("reason") or "")[:120]}), encoding="utf-8")
            except OSError:
                pass
            return True
        return False
    url = str(state.get("url") or "")[:200]
    log_event("takeover_auto_handback", key=key, trigger=trigger, url=url,
              reason=str(data.get("reason") or "")[:120])
    ctl_takeover_end({"key": key, "source": "published_detected" if publish else "login_detected"})
    note_handback_resume(key, data, trigger, now, url=url)
    try:
        (ROOT / key / "auto_handback.json").write_text(json.dumps(
            {"at": int(now), "trigger": trigger, "url": url,
             "reason": str(data.get("reason") or "")[:120]}), encoding="utf-8")
    except OSError:
        pass
    return True


_login_probe_at = {}


def pop_bot_json(key, name):
    path = ROOT / key / name
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        path.unlink()
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


def note_handback_resume(key, data, trigger, now, **extra):
    """An automatic hand back resumes the run: Hub's watcher picks this up
    (bot_state watch) and admits the continuation once per takeover."""
    marker = {"since": int(float(data.get("since") or 0)), "trigger": trigger, "at": int(now),
              "reason": str(data.get("reason") or "")[:120]}
    marker.update(extra)
    try:
        (ROOT / key / "handback_resume.json").write_text(json.dumps(marker, ensure_ascii=False), encoding="utf-8")
    except OSError:
        pass


def pop_auto_handback(key):
    """The last automatic hand back not yet reported to MaClawSrv, once."""
    path = ROOT / key / "auto_handback.json"
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        path.unlink()
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


def ctl_takeover_begin(request):
    key = ctl_bot_key(request)
    reason = str(request.get("reason") or "").strip()[:300]
    path = ROOT / key / "takeover.json"
    path.parent.mkdir(mode=0o700, exist_ok=True)
    now = int(time.time())
    limit = takeover_idle_limit()
    path.write_text(json.dumps({"reason": reason, "since": now, "idle_seconds": limit,
                                "expires_at": now + limit if limit > 0 else 0}), encoding="utf-8")
    log_event("takeover_begin", key=key, reason=reason[:120], source="bot")
    pop_bot_json(key, "handback_resume.json")
    entry = (load_registry().get("users", {}) or {}).get(key) or {}
    try:
        display = int(entry.get("display") or 0)
    except (TypeError, ValueError):
        display = 0
    if DISPLAY_MIN < display <= DISPLAY_MAX and desktop_running(key):
        start_bot_fcitx(key, display)
    return {"ok": True, "takeover": True, "reason": reason}


def ctl_takeover_end(request):
    key = ctl_bot_key(request)
    source = "auto_handback" if request.get("source") == "auto_handback" else "handback"
    viewers = release_viewer_takeovers(key)
    log_event("takeover_end", key=key, source=source, viewers=viewers)
    try:
        heal_browser_window(key, display_of(key), "handback")
    except Exception:
        pass
    for name in ("takeover.json", "viewer_takeover", "human_input"):
        clear_bot_file(key, name)
    touch_bot_file(key, "activity", force=True)
    # Login handoff ended. The browser keeps running: quitting it here (the
    # old flush_browser) restarted Chromium, the tabs came back by URL and a
    # filled editor was empty (papers 10-31 05:53 / 05:58, Xiaohongshu
    # publish page: takeover_end -> display_start -> page_login_restore).
    # The login is saved live instead; loginsync carries the cookies to the
    # other screens and the next stop writes them back to the master.
    for save in (persist_website_login, capture_page_login):
        try:
            save(key)
        except Exception:
            pass
    return {"ok": True, "takeover": False}


# ---------------------------------------------------------------------------
# Accessibility (AT-SPI) element tree for programs other than the browser.
#
# "a11y <base64 json>" prints one JSON line. The agent runs it through the
# container bash API, so the answer stays small (the bash output is capped):
# only showing elements with a size on screen, interactive ones first, and
# a node/depth cap. Ids are numbered per probe; the probe writes the path of
# every id (child indexes from the desktop root, plus role and name) so a
# later "act" finds the same element, or reports that it changed.

A11Y_SNAPSHOT = "/tmp/.maclaw-a11y-%d.json"
A11Y_MARKS = "/tmp/.maclaw-a11y-%d.mvg"
A11Y_MAX_NODES = 400
A11Y_DEFAULT_NODES = 120
A11Y_MAX_DEPTH = 40
A11Y_DEFAULT_DEPTH = 25
A11Y_NAME_MAX = 80
A11Y_INTERACTIVE_ROLES = frozenset((
    "push button", "toggle button", "check box", "radio button", "menu item",
    "check menu item", "radio menu item", "menu", "combo box", "text", "entry",
    "password text", "link", "page tab", "list item", "table cell", "tree item",
    "spin button", "slider", "icon", "toggle", "button", "scroll bar",
    "terminal", "document text", "editbar", "tool bar item",
))
A11Y_ACTION_NAMES = ("click", "press", "activate", "toggle", "jump", "open")


def a11y_display():
    raw = os.environ.get("DISPLAY", "") or (":%d" % DISPLAY_MIN)
    try:
        return int(raw.split(":", 1)[1].split(".", 1)[0])
    except (IndexError, ValueError):
        return DISPLAY_MIN


def a11y_prepare_env(display):
    os.environ["DISPLAY"] = ":%d" % display
    bus = "/tmp/.maclaw-dbus-%d" % display
    if not os.environ.get("DBUS_SESSION_BUS_ADDRESS") and Path(bus).exists():
        os.environ["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + bus
    os.environ.pop("NO_AT_BRIDGE", None)


def a11y_clean(text, limit=A11Y_NAME_MAX):
    text = " ".join(str(text or "").split())
    return text if len(text) <= limit else text[: limit - 1] + "\u2026"


def a11y_states(node, pyatspi):
    names = []
    try:
        states = node.getState()
    except Exception:
        return names
    for label, state in (
        ("focused", pyatspi.STATE_FOCUSED), ("focusable", pyatspi.STATE_FOCUSABLE),
        ("selected", pyatspi.STATE_SELECTED), ("checked", pyatspi.STATE_CHECKED),
        ("pressed", pyatspi.STATE_PRESSED), ("expanded", pyatspi.STATE_EXPANDED),
        ("editable", pyatspi.STATE_EDITABLE), ("active", pyatspi.STATE_ACTIVE),
    ):
        if states.contains(state):
            names.append(label)
    if not states.contains(pyatspi.STATE_SENSITIVE):
        names.append("disabled")
    return names


def a11y_showing(node, pyatspi):
    try:
        states = node.getState()
        return states.contains(pyatspi.STATE_SHOWING) and states.contains(pyatspi.STATE_VISIBLE)
    except Exception:
        return False


def a11y_bounds(node, pyatspi):
    try:
        ext = node.queryComponent().getExtents(pyatspi.DESKTOP_COORDS)
        return [int(ext.x), int(ext.y), int(ext.width), int(ext.height)]
    except Exception:
        return None


def a11y_actions(node):
    try:
        action = node.queryAction()
        return [action.getName(i) for i in range(action.nActions)]
    except Exception:
        return []


def a11y_text(node):
    try:
        text = node.queryText()
        return text.getText(0, min(text.characterCount, 200))
    except Exception:
        return ""


def a11y_cdp_app(name):
    """Chromium is read back through CDP. Its accessibility tree is not the field."""
    return a11y_clean(name, 40).lower() in ("chromium", "google chrome", "chrome")


def a11y_real_window(win, pyatspi):
    """A top-level window that is actually on screen. xfwm4 keeps an active
    5x5 helper off screen; that is not a window to read or probe."""
    if win is None or not a11y_showing(win, pyatspi):
        return False
    bounds = a11y_bounds(win, pyatspi)
    return bool(bounds) and bounds[2] > 8 and bounds[3] > 8 and bounds[0] + bounds[2] > 0 and bounds[1] + bounds[3] > 0


def a11y_windows(desktop, scope, pyatspi):
    """Top-level windows to walk: [(path, app name, window)]."""
    out = []
    for ai in range(desktop.childCount):
        try:
            app = desktop.getChildAtIndex(ai)
        except Exception:
            continue
        if app is None:
            continue
        app_name = a11y_clean(app.name, 40)
        # Chromium's own tree is large; the browser stays on CDP.
        if a11y_cdp_app(app_name):
            continue
        for wi in range(app.childCount):
            try:
                win = app.getChildAtIndex(wi)
            except Exception:
                continue
            if not a11y_real_window(win, pyatspi):
                continue
            out.append(([ai, wi], app_name, win))
    if scope == "all":
        return out
    if scope in ("", "focused", "active"):
        active = []
        for item in out:
            try:
                if item[2].getState().contains(pyatspi.STATE_ACTIVE):
                    active.append(item)
            except Exception:
                pass
        if not active:
            # Nothing reports active (a menu popup, the desktop): take the
            # last application window, not the panel or desktop background.
            active = [item for item in out if item[1] not in ("xfce4-panel", "xfdesktop", "xfwm4", "plank")][-1:]
        return active[:1]
    needle = scope.lower()
    return [item for item in out if needle in a11y_clean(item[2].name, 200).lower() or needle == item[1].lower()][:3]


def a11y_probe(request, pyatspi):
    display = a11y_display()
    scope = str(request.get("window") or "focused").strip()
    max_nodes = max(1, min(int(request.get("max_nodes") or A11Y_DEFAULT_NODES), A11Y_MAX_NODES))
    max_depth = max(1, min(int(request.get("max_depth") or A11Y_DEFAULT_DEPTH), A11Y_MAX_DEPTH))
    interactive_only = bool(request.get("interactive_only"))
    desktop = pyatspi.Registry.getDesktop(0)
    windows = a11y_windows(desktop, scope, pyatspi)
    found, visited = [], 0
    for path, app_name, win in windows:
        stack = [(win, path, 0)]
        while stack and visited < 20000:
            node, node_path, depth = stack.pop()
            visited += 1
            if not a11y_showing(node, pyatspi):
                continue
            try:
                role = node.getRoleName()
            except Exception:
                role = ""
            bounds = a11y_bounds(node, pyatspi)
            name = a11y_clean(node.name)
            interactive = role in A11Y_INTERACTIVE_ROLES
            if bounds and bounds[2] > 0 and bounds[3] > 0 and (interactive or name or depth == 0):
                found.append({
                    "path": node_path, "role": role, "name": name, "bounds": bounds,
                    "interactive": interactive, "depth": depth, "app": app_name, "node": node,
                    "order": len(found),
                })
            if depth >= max_depth:
                continue
            try:
                count = min(node.childCount, 500)
            except Exception:
                count = 0
            for ci in range(count - 1, -1, -1):
                try:
                    child = node.getChildAtIndex(ci)
                except Exception:
                    continue
                if child is not None:
                    stack.append((child, node_path + [ci], depth + 1))
    pool = [item for item in found if item["interactive"] or item["depth"] == 0]
    if not interactive_only:
        pool += [item for item in found if not (item["interactive"] or item["depth"] == 0)]
    truncated = len(pool) > max_nodes
    keep = sorted(pool[:max_nodes], key=lambda item: item["order"])
    elements, snapshot = [], {}
    for index, item in enumerate(keep, 1):
        element = {"id": index, "role": item["role"], "name": item["name"], "bounds": item["bounds"]}
        states = a11y_states(item["node"], pyatspi)
        if states:
            element["states"] = states
        if item["depth"] == 0:
            element["window"] = True
            element["app"] = item["app"]
        if item["role"] in ("text", "entry", "document text", "terminal"):
            value = a11y_clean(a11y_text(item["node"]), 60)
            if value:
                element["value"] = value
        elements.append(element)
        snapshot[str(index)] = {"path": item["path"], "role": item["role"], "name": item["name"], "bounds": item["bounds"]}
    write_if_changed(A11Y_SNAPSHOT % display, json.dumps({"time": int(time.time()), "ids": snapshot}), 0o600)
    write_if_changed(A11Y_MARKS % display, a11y_marks_mvg(elements), 0o600)
    return {"ok": True, "scope": scope, "windows": len(windows), "count": len(elements), "truncated": truncated, "elements": elements}


A11Y_MARK_COLORS = ("#e6194b", "#3cb44b", "#4363d8", "#f58231", "#911eb4", "#008080", "#9a6324", "#800000")


def a11y_marks_mvg(elements):
    """ImageMagick draw commands: one numbered box per element (set-of-marks)."""
    lines = ["fill none", "stroke-width 2", "font-size 12"]
    for element in elements:
        if element.get("window"):
            continue
        x, y, w, h = element["bounds"]
        color = A11Y_MARK_COLORS[element["id"] % len(A11Y_MARK_COLORS)]
        label = str(element["id"])
        lines.append("stroke '%s' fill none rectangle %d,%d %d,%d" % (color, x, y, x + w - 1, y + h - 1))
        lw = 7 * len(label) + 4
        lines.append("stroke none fill '%s' rectangle %d,%d %d,%d" % (color, x, y, x + lw, y + 14))
        lines.append("fill white text %d,%d '%s'" % (x + 2, y + 12, label))
    return "\n".join(lines) + "\n"


def a11y_resolve(element_id, pyatspi):
    display = a11y_display()
    try:
        snapshot = json.loads(Path(A11Y_SNAPSHOT % display).read_text(encoding="utf-8"))
        entry = snapshot["ids"][str(int(element_id))]
    except (OSError, ValueError, KeyError, TypeError):
        raise LookupError("element %s is not in the last probe; run app_probe again" % element_id)
    node = pyatspi.Registry.getDesktop(0)
    try:
        for index in entry["path"]:
            node = node.getChildAtIndex(int(index))
            if node is None:
                raise LookupError
    except Exception:
        raise LookupError("element %s is gone; run app_probe again" % element_id)
    try:
        role = node.getRoleName()
    except Exception:
        role = ""
    if role != entry["role"] or a11y_clean(node.name) != entry["name"]:
        raise LookupError("element %s changed (now %s %r); run app_probe again" % (element_id, role, a11y_clean(node.name)))
    return node, entry


def a11y_raise_window(node, center):
    """Activate the managed window that owns node; return its hex id or ""."""
    try:
        pid = int(node.get_process_id())
    except Exception:
        pid = 0
    if pid <= 0:
        return ""
    ids, active = ctl_client_windows()
    best = 0
    for wid in reversed(ids):
        info = ctl_window_info(wid, active)
        if info.get("pid") != pid:
            continue
        x, y, w, h = info["x"], info["y"], info["width"], info["height"]
        inside = x <= center[0] < x + w and y <= center[1] < y + h
        if inside or not best:
            best = wid
            if inside:
                break
    if not best or best == active:
        return ""
    ctl_run(["xdotool", "windowactivate", "--sync", str(best)], timeout=3)
    time.sleep(0.15)
    return "0x%08x" % best


def a11y_act(request, pyatspi):
    """Act on one probed element. Clicks are left to xdotool at the returned
    center when the element is on screen (a real click is what a person does);
    AT-SPI actions are the fallback, and focus / set_text use AT-SPI."""
    op = str(request.get("do") or "").strip()
    node, entry = a11y_resolve(request.get("id"), pyatspi)
    bounds = a11y_bounds(node, pyatspi) or entry["bounds"]
    center = [bounds[0] + bounds[2] // 2, bounds[1] + bounds[3] // 2]
    role = entry["role"]
    result = {"ok": True, "id": int(request.get("id")), "role": role, "name": entry["name"], "bounds": bounds, "center": center}
    if op == "locate":
        result["method"] = "locate"
        return result
    if op in ("click", "focus"):
        # The element's window may sit behind another one (seen: a Thunar
        # menu opened while Thunar stayed behind Chromium, so the next
        # xdotool click at the returned center hit Chromium).
        raised = a11y_raise_window(node, center)
        if raised:
            result["raised"] = raised
    if op == "click":
        names = a11y_actions(node)
        onscreen = bounds[2] > 0 and bounds[3] > 0 and center[0] >= 0 and center[1] >= 0
        if onscreen and not request.get("prefer_action"):
            result["method"] = "xdotool"
            return result
        for wanted in A11Y_ACTION_NAMES:
            if wanted in names:
                node.queryAction().doAction(names.index(wanted))
                result["method"] = "atspi:" + wanted
                return result
        result["method"] = "xdotool"
        return result
    if op == "focus":
        try:
            if node.queryComponent().grabFocus():
                result["method"] = "atspi"
                return result
        except Exception:
            pass
        result["method"] = "xdotool"
        return result
    if op == "set_text":
        if role == "password text":
            raise PermissionError("element %s is a password field; the person types passwords" % request.get("id"))
        text = str(request.get("text") or "")
        try:
            editable = node.queryEditableText()
            if editable.setTextContents(text):
                result["method"] = "atspi"
                return result
        except Exception:
            pass
        result["method"] = "xdotool"
        return result
    raise ValueError("unknown a11y action %r" % op)


# Roles whose text interface is the typed value. A terminal often has no
# STATE_EDITABLE. Buttons, labels, and panels are not that value.
A11Y_VALUE_ROLES = frozenset((
    "text", "entry", "document text", "terminal", "editbar", "paragraph",
))
A11Y_NOT_VALUE_ROLES = frozenset((
    "panel", "frame", "window", "dialog", "filler", "section", "grouping",
    "scroll pane", "tool bar", "menu bar", "menu", "page tab", "layered pane",
    "application", "desktop", "root pane", "split pane", "internal frame",
    "push button", "toggle button", "button", "label", "menu item",
    "check menu item", "radio menu item", "check box", "radio button",
    "link", "icon", "list item", "image", "separator", "password text",
))


def a11y_is_value_node(role, editable):
    if role in A11Y_VALUE_ROLES:
        return True
    if role in A11Y_NOT_VALUE_ROLES:
        return False
    return editable


def a11y_node_value(node):
    """Field text for verify. A short field is read whole. Keystrokes land at
    the caret, so a long field is read at the start, around the caret, and
    at the end rather than only from offset 0."""
    try:
        iface = node.queryText()
        n = int(iface.characterCount)
    except Exception:
        return ""
    if n <= 0:
        return ""
    if n <= 100000:
        try:
            return (iface.getText(0, n) or "").strip()
        except Exception:
            return ""
    spans = [(0, 8000), (max(0, n - 8000), n)]
    try:
        caret = int(iface.caretOffset)
    except Exception:
        caret = -1
    if caret >= 0:
        spans.append((max(0, caret - 100000), min(n, caret + 200)))
    parts, seen = [], set()
    for start, end in spans:
        if end <= start or (start, end) in seen:
            continue
        seen.add((start, end))
        try:
            chunk = iface.getText(start, end) or ""
        except Exception:
            continue
        if chunk.strip():
            parts.append(chunk.strip())
    # The verdict comparison drops whitespace, so a newline would fuse the
    # slices into a string the field never contained.
    return "\u241e".join(parts)


def a11y_active_native_windows(desktop, pyatspi):
    """Active top-level windows outside the CDP browser. A background
    window did not receive the keystrokes, so it is not included."""
    found = []
    if desktop is None:
        return found
    try:
        count = desktop.childCount
    except Exception:
        return found
    for ai in range(count):
        try:
            app = desktop.getChildAtIndex(ai)
        except Exception:
            continue
        if app is None or a11y_cdp_app(getattr(app, "name", "")):
            continue
        try:
            nwin = app.childCount
        except Exception:
            continue
        for wi in range(nwin):
            try:
                win = app.getChildAtIndex(wi)
            except Exception:
                continue
            if not a11y_real_window(win, pyatspi):
                continue
            try:
                active = win.getState().contains(pyatspi.STATE_ACTIVE)
            except Exception:
                active = False
            if active:
                found.append(win)
    return found


def a11y_deep_focused_text(win, pyatspi):
    """Text of the deepest focused value under win. The accessible name is
    never used. A button, a label, a panel, or a hidden node is not the
    field. The caret field is read once; an ancestor's text is not a
    substitute when that field is empty."""
    best = None
    stack = [(win, 0)]
    visited = 0
    while stack and visited < 5000:
        node, depth = stack.pop()
        visited += 1
        try:
            state = node.getState()
        except Exception:
            state = None
        if state is not None and (
            not state.contains(pyatspi.STATE_SHOWING) or not state.contains(pyatspi.STATE_VISIBLE)
        ):
            continue
        focused = editable = False
        if state is not None:
            try:
                focused = state.contains(pyatspi.STATE_FOCUSED)
                editable = state.contains(pyatspi.STATE_EDITABLE)
            except Exception:
                focused = editable = False
        if focused:
            try:
                role = node.getRoleName()
            except Exception:
                role = ""
            if a11y_is_value_node(role, editable) and (best is None or depth >= best[0]):
                best = (depth, node, role)
        try:
            count = min(node.childCount, 500)
        except Exception:
            count = 0
        for i in range(count):
            try:
                child = node.getChildAtIndex(i)
            except Exception:
                continue
            if child is not None:
                stack.append((child, depth + 1))
    if best is None:
        return "", ""
    text = a11y_node_value(best[1])
    if not text:
        return "", ""
    return text, best[2]


def a11y_focused_text(request, pyatspi):
    """Text of the focused field in an active non-browser window.

    Chromium stays on CDP. "" when no focused field exposes text, so the
    caller can read the page. Several fields stay separate: one window's
    text must not count as a hit for another.
    """
    desktop = pyatspi.Registry.getDesktop(0)
    texts, role = [], ""
    for win in a11y_active_native_windows(desktop, pyatspi):
        text, found = a11y_deep_focused_text(win, pyatspi)
        if text:
            texts.append(text)
            role = found
    if len(texts) == 1:
        return {"ok": True, "focused_text": texts[0], "role": role}
    if len(texts) > 1:
        return {"ok": True, "focused_texts": texts}
    return {"ok": True, "focused_text": ""}


def run_a11y(raw):
    try:
        request = json.loads(base64.b64decode(raw.encode("ascii"), validate=True).decode("utf-8"))
        if not isinstance(request, dict):
            raise ValueError("request is not an object")
    except (ValueError, UnicodeError) as exc:
        print(json.dumps({"ok": False, "error": "bad request: %s" % exc}))
        return 2
    a11y_prepare_env(a11y_display())
    try:
        import pyatspi  # noqa: imported here: only the a11y command needs it
    except ImportError:
        print(json.dumps({"ok": False, "error": "pyatspi is not installed in this desktop image"}))
        return 1
    try:
        if request.get("focused_text"):
            result = a11y_focused_text(request, pyatspi)
        elif request.get("op") == "act":
            result = a11y_act(request, pyatspi)
        else:
            result = a11y_probe(request, pyatspi)
    except (LookupError, PermissionError, ValueError) as exc:
        result = {"ok": False, "error": str(exc)}
    except Exception as exc:  # AT-SPI raises its own GLib errors.
        result = {"ok": False, "error": "accessibility bus error: %s" % a11y_clean(exc, 200)}
    print(json.dumps(result, ensure_ascii=False, separators=(",", ":")))
    return 0 if result.get("ok") else 1


# ---------------------------------------------------------------------------
# "ctl <base64 json>": clipboard, windows, screen info, waiting, and the
# person-viewer status, for desktopd's /v1/desktops/ctl. One JSON line out.
# wmctrl is used when the image has it (maclaw-gui:2 built after it was
# added); older containers fall back to xdotool and xprop.

CTL_TEXT_MAX = 256 << 10
CTL_IMAGE_MAX = 4 << 20
CTL_WAIT_MAX = 60.0


def ctl_run(argv, data=None, timeout=10):
    try:
        done = subprocess.run(argv, input=data, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired) as exc:
        return 127, b"", str(exc).encode()
    return done.returncode, done.stdout, done.stderr


def ctl_clipboard_get(request):
    target = str(request.get("type") or "text")
    if target == "image":
        out, err = xclip_call(
            ["xclip", "-selection", "clipboard", "-o", "-t", "image/png"],
            None, os.environ, 3, None,
        )
        if err or not out:
            return {"ok": True, "type": "image", "empty": True}
        if len(out) > CTL_IMAGE_MAX:
            return {"ok": False, "error": "clipboard image is larger than %d bytes" % CTL_IMAGE_MAX}
        if png_payload_ok(out, CTL_IMAGE_MAX):
            return {"ok": True, "type": "image", "empty": True}
        return {"ok": True, "type": "image", "mime": "image/png", "image_base64": base64.b64encode(out).decode()}
    code, out, _ = ctl_run(["xclip", "-selection", "clipboard", "-o", "-t", "UTF8_STRING"])
    if code != 0:
        code, out, _ = ctl_run(["xclip", "-selection", "clipboard", "-o"])
    if code != 0:
        return {"ok": True, "type": "text", "text": "", "empty": True}
    text = out[:CTL_TEXT_MAX].decode("utf-8", "replace")
    return {"ok": True, "type": "text", "text": text, "truncated": len(out) > CTL_TEXT_MAX}


def ctl_clipboard_set(request):
    if request.get("image_base64"):
        raw = request["image_base64"]
        # Same 4/3 bound as the viewer path: reject before decode so a huge
        # string never becomes a buffer.
        if not isinstance(raw, str) or len(raw) > CTL_IMAGE_MAX * 2:
            return {"ok": False, "error": "clipboard image must be a PNG up to %d bytes" % CTL_IMAGE_MAX}
        try:
            data = base64.b64decode(raw, validate=True)
        except ValueError:
            return {"ok": False, "error": "image_base64 is not base64"}
        if png_payload_ok(data, CTL_IMAGE_MAX):
            return {"ok": False, "error": "clipboard image must be a PNG up to %d bytes" % CTL_IMAGE_MAX}
        targets = [("clipboard", "image/png", data)]
    else:
        text = request.get("text")
        if not isinstance(text, str):
            return {"ok": False, "error": "text is required"}
        data = text.encode("utf-8")
        if len(data) > CTL_TEXT_MAX:
            return {"ok": False, "error": "clipboard text is larger than %d bytes" % CTL_TEXT_MAX}
        targets = [("clipboard", "UTF8_STRING", data), ("primary", "UTF8_STRING", data)]
        html_text = request.get("html")
        if isinstance(html_text, str) and html_text.strip():
            # xclip serves one target per selection: the clipboard carries
            # the HTML (a browser paste keeps headings, bold and paragraphs),
            # the primary selection the plain text.
            hdata = html_text.encode("utf-8")
            if len(hdata) > CTL_TEXT_MAX:
                return {"ok": False, "error": "clipboard html is larger than %d bytes" % CTL_TEXT_MAX}
            targets = [("clipboard", "text/html", hdata), ("primary", "UTF8_STRING", data)]
    for selection, mime, payload in targets:
        # xclip forks a selection server. Timeout or a non-zero exit kills
        # that process group so it cannot outlive this docker exec.
        _, err = xclip_call(
            ["xclip", "-selection", selection, "-t", mime, "-i"],
            payload, os.environ, 10, None,
        )
        if err:
            return {"ok": False, "error": "xclip failed"}
    return {"ok": True, "bytes": len(data)}


def ctl_xprop(wid, *names):
    code, out, _ = ctl_run(["xprop", "-id", str(wid)] + list(names), timeout=3)
    return out.decode("utf-8", "replace") if code == 0 else ""


def ctl_window_info(wid, active):
    info = {"id": "0x%08x" % wid, "active": wid == active}
    code, out, _ = ctl_run(["xdotool", "getwindowname", str(wid)], timeout=3)
    info["title"] = out.decode("utf-8", "replace").strip() if code == 0 else ""
    code, out, _ = ctl_run(["xdotool", "getwindowgeometry", "--shell", str(wid)], timeout=3)
    geo = {}
    for line in out.decode().splitlines():
        if "=" in line:
            key, value = line.split("=", 1)
            if value.strip().lstrip("-").isdigit():
                geo[key.strip()] = int(value)
    info["x"], info["y"] = geo.get("X", 0), geo.get("Y", 0)
    info["width"], info["height"] = geo.get("WIDTH", 0), geo.get("HEIGHT", 0)
    props = ctl_xprop(wid, "WM_CLASS", "_NET_WM_PID", "_NET_WM_DESKTOP", "_NET_WM_STATE")
    m = re.search(r'WM_CLASS\(STRING\) = "([^"]*)", "([^"]*)"', props)
    info["class"] = m.group(2) if m else ""
    m = re.search(r"_NET_WM_PID\(CARDINAL\) = (\d+)", props)
    info["pid"] = int(m.group(1)) if m else 0
    m = re.search(r"_NET_WM_DESKTOP\(CARDINAL\) = (\d+)", props)
    info["desktop"] = int(m.group(1)) if m else 0
    state = props.split("_NET_WM_STATE(ATOM) = ", 1)[1].split("\n", 1)[0] if "_NET_WM_STATE(ATOM) = " in props else ""
    info["minimized"] = "_NET_WM_STATE_HIDDEN" in state
    info["maximized"] = "_NET_WM_STATE_MAXIMIZED_VERT" in state and "_NET_WM_STATE_MAXIMIZED_HORZ" in state
    return info


def ctl_client_windows():
    """Managed top-level windows in stacking order, from the window manager."""
    code, out, _ = ctl_run(["xprop", "-root", "_NET_CLIENT_LIST"], timeout=3)
    ids = [int(x, 16) for x in re.findall(r"0x[0-9a-fA-F]+", out.decode())] if code == 0 else []
    code, out, _ = ctl_run(["xprop", "-root", "_NET_ACTIVE_WINDOW"], timeout=3)
    m = re.search(r"0x[0-9a-fA-F]+", out.decode()) if code == 0 else None
    return ids, int(m.group(0), 16) if m else 0


def ctl_windows(request):
    ids, active = ctl_client_windows()
    windows = []
    for wid in ids:
        info = ctl_window_info(wid, active)
        # The desktop background, panels and the Plank dock are not windows to work with.
        if info["class"].lower() in ("xfdesktop", "xfce4-panel", "wrapper-2.0", "plank") and not request.get("all"):
            continue
        windows.append(info)
    return {"ok": True, "windows": windows, "wmctrl": shutil.which("wmctrl") is not None}


DOCK_CHROME_CLASSES = ("xfdesktop", "xfce4-panel", "wrapper-2.0", "plank", "maclaw-windows", "zenity")


def dock_window_rows(windows):
    """Open windows a person can switch, minus the dock, panel and this picker.

    Same classes window_list skips, plus the picker itself so it is not listed
    as a window to switch to. Agent ctl and AT-SPI are not called from here.
    """
    rows = []
    for info in windows or []:
        if str(info.get("class") or "").strip().lower() in DOCK_CHROME_CLASSES:
            continue
        title = str(info.get("title") or info.get("class") or "窗口").replace("\n", " ").strip() or "窗口"
        rows.append((str(info.get("id") or ""), title[:48], bool(info.get("minimized"))))
    return rows


def dock_window_menu(rows):
    """Zenity radio list of open windows. OK prints the hidden id column.

    Bookworm zenity 3.44 does not print the selected row when an extra button
    is pressed, so minimize and close are a second dialog. Empty when nothing
    is open.
    """
    if not rows:
        return ["zenity", "--info", "--title=窗口", "--width=360", "--text=没有已打开的窗口"]
    argv = ["zenity", "--list", "--radiolist", "--title=窗口", "--width=460", "--height=320",
            "--text=选择要操作的窗口",
            "--column=选", "--column=编号", "--column=窗口", "--column=状态",
            "--hide-column=2", "--print-column=2",
            "--ok-label=选择", "--cancel-label=取消"]
    for n, (wid, title, minimized) in enumerate(rows, 1):
        argv.extend(["TRUE" if n == 1 else "FALSE", wid, "%d. %s" % (n, title), "最小化" if minimized else "打开"])
    return argv


def dock_window_action_menu():
    """Second dialog. Extra-button labels are printed; cancel prints nothing."""
    return ["zenity", "--question", "--title=窗口", "--width=360",
            "--text=对这个窗口做什么？",
            "--ok-label=切换", "--cancel-label=取消",
            "--extra-button=最小化", "--extra-button=关闭"]


def dock_window_action(label):
    """Map the picker's button to a ctl window action. Unknown stays a switch."""
    return {"切换": "activate", "最小化": "minimize", "关闭": "close"}.get(str(label or "").strip(), "activate")


def dock_window_choice(returncode, stdout, stderr=""):
    """Question dialog result: switch, minimize, close, or nothing on cancel.

    zenity 3.44 writes an extra-button label with printf (stdout) and exits 1,
    the same code as cancel. OK exits 0 and prints no label.
    """
    label = ""
    for blob in (stdout, stderr):
        for line in (blob or "").splitlines():
            text = line.strip()
            if text in ("最小化", "关闭", "切换"):
                label = text
    if returncode == 0:
        return "activate"
    if label:
        return dock_window_action(label)
    return ""


def dock_window_apply(wid, action):
    """Switch, minimize or politely close one window id from the picker.

    The hidden column is the hex id ctl_window_info prints. A decimal string
    is not accepted: int("42", 16) would aim at a different window.
    """
    if action not in ("activate", "minimize", "close"):
        return
    text = str(wid or "").strip().lower()
    if text.startswith("0x"):
        text = text[2:]
    if not text or any(ch not in "0123456789abcdef" for ch in text):
        return
    try:
        number = int(text, 16)
    except (TypeError, ValueError):
        return
    if number <= 0:
        return
    if shutil.which("wmctrl"):
        if action == "minimize":
            ctl_run(["xdotool", "windowminimize", str(number)])
        elif action == "close":
            ctl_run(["wmctrl", "-i", "-c", wid])
        else:
            ctl_run(["wmctrl", "-i", "-a", wid])
        return
    number = str(number)
    if action == "minimize":
        ctl_run(["xdotool", "windowminimize", number])
    elif action == "close":
        ctl_run(["xdotool", "windowactivate", "--sync", number])
        ctl_run(["xdotool", "key", "--clearmodifiers", "alt+F4"])
    else:
        ctl_run(["xdotool", "windowmap", number])
        ctl_run(["xdotool", "windowactivate", "--sync", number])


APP_MENU_DIRS = (
    "/home/desktop/.local/share/applications",
    "/usr/local/share/applications",
    "/usr/share/applications",
)
APP_MENU_SKIP_IDS = frozenset((
    "maclaw-apps.desktop",
    "maclaw-windows.desktop",
    "maclaw-noop-protocol.desktop",
    "xfce4-appfinder.desktop",
))
APP_MENU_SKIP_CATEGORIES = frozenset((
    "Settings", "DesktopSettings", "X-XFCE-SettingsDialog", "X-XFCE-Settings",
    "X-GNOME-Settings-Panel", "Screensaver",
))
# Session pieces that ship a .desktop file but are not something a person
# starts from the grid. Match the executable and the desktop id, not a
# substring, so an application named Picture Composer stays listed.
APP_MENU_BACKGROUND = frozenset((
    "picom", "compton", "plank", "x11vnc", "x0vncserver", "vino-server",
    "xfce4-panel", "xfce4-session", "xfsettingsd", "xfwm4", "xfdesktop",
    "xfce4-power-manager", "xfce4-notifyd", "xfce4-clipman",
    "nm-applet", "polkit-gnome-authentication-agent-1",
    "fcitx", "fcitx5", "ibus-daemon",
    "at-spi-bus-launcher", "at-spi2-registryd",
    "light-locker", "xscreensaver", "xfce4-screensaver",
    "pulseaudio", "pipewire", "wireplumber",
    "gnome-keyring-daemon", "blueman-applet", "blueman-tray",
    "system-config-printer-applet", "update-notifier",
    "xdg-desktop-portal", "xdg-desktop-portal-gtk",
    "tumblerd",
))


def _png_chunk(tag, data):
    body = tag + data
    return struct.pack(">I", len(data)) + body + struct.pack(">I", zlib.crc32(body) & 0xFFFFFFFF)


def _in_round_rect(x, y, x0, y0, width, height, radius):
    if x < x0 or y < y0 or x >= x0 + width or y >= y0 + height:
        return False
    if x >= x0 + radius and x < x0 + width - radius:
        return True
    if y >= y0 + radius and y < y0 + height - radius:
        return True
    if x < x0 + radius and y < y0 + radius:
        cx, cy = x0 + radius, y0 + radius
    elif x >= x0 + width - radius and y < y0 + radius:
        cx, cy = x0 + width - radius - 1, y0 + radius
    elif x < x0 + radius and y >= y0 + height - radius:
        cx, cy = x0 + radius, y0 + height - radius - 1
    else:
        cx, cy = x0 + width - radius - 1, y0 + height - radius - 1
    dx, dy = x - cx, y - cy
    return dx * dx + dy * dy <= radius * radius


def _blank(size):
    return [[(0, 0, 0, 0) for _x in range(size)] for _y in range(size)]


def _blank_rect(width, height):
    return [[(0, 0, 0, 0) for _x in range(width)] for _y in range(height)]


def _fill(canvas, color, pred):
    size = len(canvas)
    for y in range(size):
        row = canvas[y]
        for x in range(size):
            if pred(x, y):
                row[x] = color
    return canvas


def _fill_rect(canvas, color, pred):
    for y, row in enumerate(canvas):
        for x in range(len(row)):
            if pred(x, y):
                row[x] = color
    return canvas


def _disc(cx, cy, radius):
    limit = radius * radius
    return lambda x, y: (x - cx) * (x - cx) + (y - cy) * (y - cy) <= limit


def _encode_png_rect(canvas):
    raw = bytearray()
    for row in canvas:
        raw.append(0)
        for red, green, blue, alpha in row:
            raw.extend((red, green, blue, alpha))
    compressed = zlib.compress(bytes(raw), 9)
    height = len(canvas)
    width = len(canvas[0]) if height else 0
    header = struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0)
    return b"\x89PNG\r\n\x1a\n" + _png_chunk(b"IHDR", header) + _png_chunk(b"IDAT", compressed) + _png_chunk(b"IEND", b"")


def _encode_png(canvas):
    return _encode_png_rect(canvas)


def apps_grid_png(size=64):
    """Four colored rounded squares. The dock and start-menu grid."""
    canvas = _blank(size)
    tiles = (
        (8, 8, (66, 133, 244)),
        (34, 8, (234, 67, 53)),
        (8, 34, (251, 188, 5)),
        (34, 34, (52, 168, 83)),
    )
    for x0, y0, color in tiles:
        _fill(canvas, color + (255,), lambda x, y, x0=x0, y0=y0: _in_round_rect(x, y, x0, y0, 22, 22, 6))
    return _encode_png(canvas)


def browser_icon_png(size=64):
    """Flat Chrome-like mark: three color wedges around a white center."""
    canvas = _blank(size)
    cx = cy = (size - 1) / 2.0
    outer, inner = 28.0, 11.0
    wedges = ((-90, 30, (66, 133, 244)), (30, 150, (52, 168, 83)), (150, 270, (234, 67, 53)))

    def wedge(x, y, start, end):
        dx, dy = x - cx, y - cy
        dist = math.hypot(dx, dy)
        if dist > outer or dist < inner:
            return False
        angle = (math.degrees(math.atan2(dy, dx)) + 360.0) % 360.0
        return start <= angle < end

    for start, end, color in wedges:
        _fill(canvas, color + (255,), lambda x, y, start=start, end=end: wedge(x, y, start, end))
    _fill(canvas, (255, 255, 255, 255), _disc(cx, cy, 10))
    _fill(canvas, (66, 133, 244, 255), _disc(cx, cy, 6))
    return _encode_png(canvas)


def terminal_icon_png(size=64):
    """Dark rounded square with a light >_ prompt."""
    canvas = _blank(size)
    _fill(canvas, (36, 39, 46, 255), lambda x, y: _in_round_rect(x, y, 6, 6, 52, 52, 14))
    prompt = (
        "0011100000000000",
        "0001110000000000",
        "0000111000001110",
        "0000011100011100",
        "0000001110111000",
        "0000000111110000",
        "0000001110111000",
        "0000011100011100",
        "0000111000001110",
        "0001110000000000",
        "0011100000000000",
    )
    ink = (232, 236, 241, 255)
    for row, bits in enumerate(prompt):
        for col, bit in enumerate(bits):
            if bit == "1":
                x0, y0 = 16 + col * 2, 21 + row * 2
                _fill(canvas, ink, lambda x, y, x0=x0, y0=y0: x0 <= x < x0 + 2 and y0 <= y < y0 + 2)
    return _encode_png(canvas)


def folder_icon_png(size=64, body=(252, 188, 63), tab=(232, 160, 36)):
    """Flat yellow folder. No orange shortcut arrow."""
    canvas = _blank(size)
    _fill(canvas, tab + (255,), lambda x, y: _in_round_rect(x, y, 10, 14, 22, 12, 4))
    _fill(canvas, body + (255,), lambda x, y: _in_round_rect(x, y, 8, 22, 48, 30, 8))
    return _encode_png(canvas)


def home_icon_png(size=64):
    """Light gray rounded tile with a small house."""
    canvas = _blank(size)
    _fill(canvas, (236, 239, 244, 255), lambda x, y: _in_round_rect(x, y, 6, 6, 52, 52, 16))
    ink = (120, 128, 140, 255)
    _fill(canvas, ink, lambda x, y: 18 <= y <= 30 and abs(x - 31.5) <= (y - 16))
    _fill(canvas, (236, 239, 244, 255), lambda x, y: 22 <= y <= 30 and abs(x - 31.5) <= (y - 20))
    _fill(canvas, ink, lambda x, y: _in_round_rect(x, y, 24, 30, 16, 16, 2))
    _fill(canvas, (236, 239, 244, 255), lambda x, y: 36 <= x <= 42 and 36 <= y <= 46)
    return _encode_png(canvas)


def windows_icon_png(size=64):
    """Three flat colored triangles, not a stack of window frames."""
    canvas = _blank(size)
    triangles = (
        ((66, 133, 244), 8, 34, 28, 14, 28, 34),
        ((251, 188, 5), 32, 18, 54, 40, 32, 40),
        ((234, 67, 53), 22, 40, 50, 40, 36, 56),
    )
    for color, x1, y1, x2, y2, x3, y3 in triangles:
        _fill(canvas, color + (255,), lambda x, y, x1=x1, y1=y1, x2=x2, y2=y2, x3=x3, y3=y3: _in_triangle(x, y, x1, y1, x2, y2, x3, y3))
    return _encode_png(canvas)


def _in_triangle(x, y, x1, y1, x2, y2, x3, y3):
    def side(ax, ay, bx, by):
        return (x - bx) * (ay - by) - (ax - bx) * (y - by)

    d1, d2, d3 = side(x1, y1, x2, y2), side(x2, y2, x3, y3), side(x3, y3, x1, y1)
    has_neg = d1 < 0 or d2 < 0 or d3 < 0
    has_pos = d1 > 0 or d2 > 0 or d3 > 0
    return not (has_neg and has_pos)


DOCK_ICON_PNG = {
    "apps": apps_grid_png,
    "browser": browser_icon_png,
    "terminal": terminal_icon_png,
    "files": folder_icon_png,
    "home": home_icon_png,
    "windows": windows_icon_png,
}


def dock_icon_png(name):
    painter = DOCK_ICON_PNG.get(name)
    return painter() if painter else b""


def ensure_dock_icons(root=Path("/")):
    """Write the flat dock set where GTK and Plank look, without an icon cache.

    Returns True when every icon is in place. The second value is True only
    when a file changed, so a running dock can be told to reread once.
    """
    root = Path(root)
    wrote = False
    changed = False
    for name, path in DOCK_ICON.items():
        target = root / path.lstrip("/")
        blob = dock_icon_png(name)
        if not blob:
            continue
        try:
            if target.is_file() and target.read_bytes() == blob:
                wrote = True
                continue
            target.parent.mkdir(parents=True, exist_ok=True)
            temporary = target.with_name("." + target.name + ".tmp")
            temporary.write_bytes(blob)
            os.chmod(str(temporary), 0o644)
            os.replace(str(temporary), str(target))
            wrote = True
            changed = True
        except OSError:
            wrote = wrote or target.is_file()
    return wrote, changed


def ensure_apps_grid_icon(root=Path("/")):
    """Write the grid icon where GTK and Plank look, without an icon cache."""
    wrote, _changed = ensure_dock_icons(root)
    return wrote and (Path(root) / APPS_ICON.lstrip("/")).is_file()


def apps_dock_icon():
    if ensure_apps_grid_icon():
        return APPS_ICON
    return "view-app-grid-symbolic"


def pin_session_dock_items(display):
    """Pin the app grid on a running session dock, once.

    Plank ignores a text rewrite once the user db is binary. The session
    bus write is what an already open desktop picks up. No bus, no write.
    """
    if display in _dock_items_pinned or shutil.which("dconf") is None:
        return False
    bus = Path("/tmp/.maclaw-dbus-%d" % display)
    if not bus.exists():
        return False
    env = desktop_env(display)
    env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=%s" % bus
    try:
        current = subprocess.check_output(
            ["dconf", "read", "/net/launchpad/plank/docks/dock1/dock-items"],
            env=env, stderr=subprocess.DEVNULL, timeout=5,
        )
    except (OSError, subprocess.TimeoutExpired, subprocess.CalledProcessError):
        current = b""
    text = current.decode("utf-8", "replace").strip()
    cleaned = clean_dock_list(text or "[]")
    if text == cleaned and "applications.dockitem" in cleaned:
        _dock_items_pinned.add(display)
        return True
    try:
        code = subprocess.call(
            ["dconf", "write", "/net/launchpad/plank/docks/dock1/dock-items", cleaned],
            env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=5,
        )
    except (OSError, subprocess.TimeoutExpired):
        return False
    if code == 0:
        _dock_items_pinned.add(display)
        return True
    return False


def desktop_entry_fields(text):
    fields = {}
    section = ""
    for line in (text or "").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("[") and line.endswith("]"):
            section = line[1:-1]
            if section != "Desktop Entry" and fields:
                break
            continue
        if section != "Desktop Entry" or "=" not in line:
            continue
        key, value = line.split("=", 1)
        fields.setdefault(key.strip(), value.strip())
    return fields


def desktop_flag(fields, key):
    return str(fields.get(key, "")).strip().lower() in ("true", "1")


def desktop_tokens(value):
    return {part for part in re.split(r"[;,\s]+", value or "") if part}


def app_menu_background(desktop_id, names, exec_line):
    """True for compositors, docks, and remote-desktop daemons.

    picom, Plank, and X11VNC Server show up as ordinary applications. They
    are how the session starts, not entries a person launches from the grid.
    """
    argv = desktop_exec_argv(exec_line)
    binary = os.path.basename(argv[0]).casefold() if argv else ""
    if binary.endswith(".py") and len(argv) > 1:
        binary = os.path.basename(argv[1]).casefold()
    stem = os.path.splitext(os.path.basename(str(desktop_id or "")))[0].casefold()
    if binary in APP_MENU_BACKGROUND or stem in APP_MENU_BACKGROUND:
        return True
    for name in names or ():
        label = " ".join(str(name or "").split()).casefold()
        if label in APP_MENU_BACKGROUND or label == "x11vnc server":
            return True
    return False


def desktop_exec_argv(exec_line):
    """Exec without freedesktop field codes. Empty when it cannot be split."""
    text = re.sub(r"(?<!%)%[fFuUdDnNickvm]", "", exec_line or "").replace("%%", "%").strip()
    if not text:
        return []
    try:
        return shlex.split(text)
    except ValueError:
        return []


def resolve_app_icon(name, roots=None, themes=None):
    name = str(name or "").strip()
    if not name or name.startswith("-"):
        return ""
    if os.path.isabs(name) and os.path.isfile(name):
        return name
    bases = [str(path) for path in (roots or ())] or ["/usr/share/icons", "/usr/share/pixmaps"]
    _root, ext = os.path.splitext(name)
    names = [name]
    if ext.lower() not in (".png", ".svg", ".xpm"):
        names = [name + suffix for suffix in (".png", ".svg", ".xpm")]
    themes = themes or ("Papirus", "Papirus-Light", "Adwaita", "hicolor", "gnome")
    sizes = ("48x48", "64x64", "32x32", "24x24", "128x128", "scalable")
    folders = ("apps", "places", "actions", "devices", "categories", "mimetypes", "status")
    for base in bases:
        for theme in themes:
            for size in sizes:
                for folder in folders:
                    for cand in names:
                        path = os.path.join(base, theme, size, folder, cand)
                        if os.path.isfile(path):
                            return path
        for cand in names:
            path = os.path.join(base, cand)
            if os.path.isfile(path):
                return path
    return ""


def app_menu_rows(dirs=None, icon_fallback=""):
    """Installed applications a person can start from the dock grid.

    Settings, background services, NoDisplay and Hidden entries stay out.
    The row is (name, icon path, desktop id, exec line).
    """
    rows = []
    seen = set()
    for folder in [Path(path) for path in (dirs or APP_MENU_DIRS)]:
        if not folder.is_dir():
            continue
        for path in sorted(folder.glob("*.desktop")):
            if path.name in seen or path.name in APP_MENU_SKIP_IDS:
                continue
            try:
                fields = desktop_entry_fields(path.read_text(encoding="utf-8", errors="replace"))
            except OSError:
                continue
            if fields.get("Type", "") != "Application":
                continue
            if desktop_flag(fields, "NoDisplay") or desktop_flag(fields, "Hidden"):
                continue
            if desktop_tokens(fields.get("Categories", "")) & APP_MENU_SKIP_CATEGORIES:
                continue
            only = desktop_tokens(fields.get("OnlyShowIn", ""))
            if only and not only & {"XFCE", "X-XFCE", "GNOME", "GTK"}:
                continue
            if "XFCE" in desktop_tokens(fields.get("NotShowIn", "")):
                continue
            exec_line = fields.get("Exec", "").strip()
            if not exec_line:
                continue
            if app_menu_background(path.name, (
                fields.get("Name", ""),
                fields.get("Name[zh_CN]", ""),
                fields.get("Name[zh_CN.UTF-8]", ""),
            ), exec_line):
                continue
            try_exec = fields.get("TryExec", "").strip().split()
            if try_exec and shutil.which(try_exec[0]) is None and not os.path.exists(try_exec[0]):
                continue
            name = fields.get("Name[zh_CN]") or fields.get("Name[zh_CN.UTF-8]") or fields.get("Name") or path.stem
            icon = resolve_app_icon(fields.get("Icon", "")) or icon_fallback
            category = app_menu_category(fields.get("Categories", ""))
            seen.add(path.name)
            rows.append((name, icon, path.name, exec_line, category))
    if any(item[2] == "maclaw-browser.desktop" for item in rows):
        rows = [item for item in rows if item[2] != "chromium.desktop"]
    rows.sort(key=lambda item: item[0].casefold())
    return rows[:200]


APP_GRID_COLS = 5
APP_GRID_CELL = 128
APP_GRID_ICON = 64
APP_GRID_PAGE = 20
APP_GRID_WIDTH = APP_GRID_COLS * APP_GRID_CELL
APP_GRID_HEIGHT = 4 * APP_GRID_CELL

# Windows-style start menu. First column is a category; hovering or clicking
# it opens the applications in that category. The first tuple is the main
# freedesktop category; later tokens are more specific and win over a generic
# neighbour such as Utility or System.
APP_MENU_CATEGORIES = (
    ("常用", (), ()),
    ("办公", ("Office",), ("WordProcessor", "Spreadsheet", "Presentation", "Chart", "FlowChart", "ContactManagement")),
    ("图形", ("Graphics",), ("Photography", "RasterGraphics", "VectorGraphics", "2DGraphics", "3DGraphics", "Viewer")),
    ("互联网", ("Network",), ("WebBrowser", "Email", "InstantMessaging", "IRCClient", "FileTransfer", "News", "P2P", "RemoteAccess")),
    ("影音", ("AudioVideo",), ("Audio", "Video", "Player", "Recorder")),
    ("开发", ("Development",), ("IDE", "GUIDesigner", "Profiling", "RevisionControl", "WebDevelopment", "Building", "Debugger")),
    ("系统", ("System",), ("TerminalEmulator", "FileManager", "Monitor", "Security", "Filesystem")),
    ("附件", ("Utility",), ("TextEditor", "Archiving", "Calculator", "Clock", "Accessibility", "Core")),
    ("其他", (), ()),
)
# Colorful category glyphs. ePapirus is the modern set; the drawn fallback
# is only used when that SVG cannot be rasterized.
APP_MENU_CATEGORY_ICONS = (
    ("常用", "emblem-favorite"),
    ("互联网", "applications-internet"),
    ("图形", "applications-graphics"),
    ("办公", "applications-office"),
    ("影音", "applications-multimedia"),
    ("开发", "applications-development"),
    ("系统", "applications-system"),
    ("附件", "applications-accessories"),
    ("其他", "applications-other"),
)
APP_MENU_CATEGORY_ICON = {label: icon for label, icon in APP_MENU_CATEGORY_ICONS}
CATEGORY_ICON_THEMES = ("ePapirus", "Papirus", "Papirus-Light", "Adwaita", "hicolor", "gnome")
MENU_ICON_SIZE = 22
APP_MENU_CATEGORY_RANK = {}
for _index, (_label, _main, _extra) in enumerate(APP_MENU_CATEGORIES):
    for _key in _main:
        APP_MENU_CATEGORY_RANK[_key] = (_index, 1)
    for _key in _extra:
        APP_MENU_CATEGORY_RANK[_key] = (_index, 0)


def app_menu_category(categories):
    """Best matching freedesktop category for the start-menu column.

    A specific token wins over a generic one: TerminalEmulator;Utility is
    系统, not 附件. An empty or unknown Categories line is 其他. Settings
    never reach here; app_menu_rows already drops them.
    """
    tokens = desktop_tokens(categories)
    best = (len(APP_MENU_CATEGORIES) - 1, 1)
    for token in tokens:
        rank = APP_MENU_CATEGORY_RANK.get(token)
        if rank is not None and rank < best:
            best = rank
    return APP_MENU_CATEGORIES[best[0]][0]


# 常用: the applications a person reaches for most, listed first in the start
# menu. Each stays in its own category too. Only the ones installed are shown,
# in this order. The first desktop id found wins for each entry. A missing id
# falls back to an installed entry whose Exec starts the same program, so a
# renamed .desktop (drawing.desktop, pdfarranger.desktop) still appears. An
# entry with no matching file is skipped, never pointed at a path that is not
# there.
APP_MENU_FREQUENT_IDS = (
    ("maclaw-browser.desktop", "chromium.desktop"),
    ("maclaw-files.desktop", "thunar.desktop"),
    ("maclaw-terminal.desktop", "xfce4-terminal.desktop"),
    ("libreoffice-writer.desktop",),
    ("libreoffice-calc.desktop",),
    ("atril.desktop",),
    ("galculator.desktop",),
    ("xfce4-screenshooter.desktop",),
    ("org.flameshot.Flameshot.desktop", "flameshot.desktop"),
    ("com.github.maoschanz.drawing.desktop", "drawing.desktop", "org.gnome.drawing.desktop"),
    ("com.github.jeromerobert.pdfarranger.desktop", "pdfarranger.desktop"),
    ("mpv.desktop",),
    ("xarchiver.desktop",),
    ("mousepad.desktop",),
)
# Basename of Exec when none of the desktop ids above is installed.
APP_MENU_FREQUENT_BINS = (
    ("chromium", "chromium-browser"),
    ("thunar",),
    ("xfce4-terminal",),
    ("libreoffice", "soffice"),
    ("libreoffice", "soffice"),
    ("atril", "evince"),
    ("galculator",),
    ("xfce4-screenshooter",),
    ("flameshot",),
    ("drawing",),
    ("pdfarranger",),
    ("mpv",),
    ("xarchiver",),
    ("mousepad",),
)


def app_menu_exec_bin(exec_line):
    """Basename of the program an Exec line starts, without field codes."""
    argv = desktop_exec_argv(exec_line)
    if not argv:
        return ""
    binary = os.path.basename(argv[0]).casefold()
    if binary in ("env", "gtk-launch", "exo-open") and len(argv) > 1:
        binary = os.path.basename(argv[1]).casefold()
    return binary


def app_menu_frequent(rows):
    """Rows of the installed frequent applications, in APP_MENU_FREQUENT_IDS order.

    Each entry is a real row from app_menu_rows, so its desktop id is a file
    that was listed. A preferred id wins. Otherwise the first row whose Exec
    starts the same program is used. Nothing is invented when neither matches.
    """
    by_id = {item[2]: item for item in rows or ()}
    picked = []
    used = set()
    for index, ids in enumerate(APP_MENU_FREQUENT_IDS):
        chosen = None
        for desktop_id in ids:
            if desktop_id in by_id and desktop_id not in used:
                chosen = by_id[desktop_id]
                break
        if chosen is None and index < len(APP_MENU_FREQUENT_BINS):
            wanted = {name.casefold() for name in APP_MENU_FREQUENT_BINS[index]}
            for item in rows or ():
                if item[2] in used:
                    continue
                if app_menu_exec_bin(item[3]) in wanted:
                    chosen = item
                    break
        if chosen is None:
            continue
        used.add(chosen[2])
        picked.append(chosen)
    return picked


def app_menu_groups(rows):
    """Categories that have at least one application, in column order.

    Each group is (label, rows). A row is (name, icon, desktop id, exec,
    category). The category is the last field so older four-field rows still
    group under 其他. 常用 lists the installed frequent applications first.
    """
    buckets = {label: [] for label, _main, _extra in APP_MENU_CATEGORIES}
    buckets["常用"] = app_menu_frequent(rows)
    for item in rows or ():
        label = item[4] if len(item) > 4 else "其他"
        if label not in buckets:
            label = "其他"
        buckets[label].append(item)
    return [(label, buckets[label]) for label, _main, _extra in APP_MENU_CATEGORIES if buckets[label]]


def app_menu_search(rows, query):
    """Applications whose name or desktop id contains the query. Empty query is empty."""
    needle = app_grid_query(query)
    if not needle:
        return []
    return [item for item in rows or () if needle in item[0].casefold() or needle in item[2].casefold()]


def app_menu_anchor(screen_width, screen_height, dock_width=0, dock_x=-1):
    """Top-left of the leftmost dock icon, so the menu can sit just above it.

    Plank is centered. Without a measured dock, the icon is estimated from the
    six pinned items. A measured dock is preferred when xdotool can see it.
    """
    screen_width = max(320, int(screen_width or 1440))
    screen_height = max(240, int(screen_height or 900))
    icon = 64
    if int(dock_width or 0) > 0 and int(dock_x) >= 0:
        return int(dock_x) + 8, screen_height - DOCK_RESERVE_PX
    estimated = max(280, min(520, icon * 6 + 48))
    return max(8, (screen_width - estimated) // 2 + 8), screen_height - DOCK_RESERVE_PX


def app_menu_panel_box(count, screen_width, screen_height, anchor_x, anchor_y, width=280):
    """Compact category card above the dock icon. It does not fill the screen."""
    screen_width = max(320, int(screen_width or 1440))
    screen_height = max(240, int(screen_height or 900))
    count = max(1, int(count or 1))
    width = min(int(width or 280), max(220, screen_width - 24))
    row_h = 36
    height = min(count * row_h + 96, max(180, int(anchor_y) - 16))
    x = min(max(8, int(anchor_x)), max(8, screen_width - width - 8))
    y = max(8, int(anchor_y) - height - 8)
    return {"x": x, "y": y, "width": width, "height": height, "row_h": row_h}


def app_menu_child_box(parent, count, screen_width, screen_height, width=320, dock_reserve=DOCK_RESERVE_PX):
    """Submenu beside its parent row. Flip left, and stop above the dock."""
    screen_width = max(320, int(screen_width or 1440))
    screen_height = max(240, int(screen_height or 900))
    count = max(1, int(count or 1))
    width = min(int(width or 320), max(220, screen_width - 24))
    row_h = parent.get("row_h", 36)
    bottom = max(24, screen_height - max(0, int(dock_reserve or 0)))
    height = min(count * row_h + 48, max(140, bottom - 16))
    right = int(parent["x"]) + int(parent["width"]) + 6
    if right + width > screen_width - 8:
        right = max(8, int(parent["x"]) - width - 6)
    y = int(parent.get("row_y", parent["y"]))
    if y + height > bottom - 8:
        y = max(8, bottom - height - 8)
    return {"x": right, "y": y, "width": width, "height": height, "row_h": row_h}


def app_grid_query(text):
    """Search box text. Empty when the person did not type."""
    return " ".join(str(text or "").split()).casefold()


def app_grid_filter(rows, query):
    """Name or desktop id contains the query. Empty query keeps the page order."""
    needle = app_grid_query(query)
    if not needle:
        return list(rows)
    return [item for item in rows if needle in item[0].casefold() or needle in item[2].casefold()]


def app_grid_search(rows, query):
    """What the search box shows: matching desktop ids, first page only."""
    matched = app_grid_filter(rows, query)
    return [item[2] for item in matched]


def app_grid_page(rows, query="", page=0, columns=APP_GRID_COLS, page_size=APP_GRID_PAGE):
    """One page of the icon grid. The id is the desktop file, not the label."""
    matched = app_grid_filter(rows, query)
    page = max(0, int(page or 0))
    start = page * page_size
    shown = matched[start:start + page_size]
    return {
        "query": app_grid_query(query),
        "page": page,
        "pages": max(1, (len(matched) + page_size - 1) // page_size) if matched else 1,
        "total": len(matched),
        "columns": columns,
        "cells": [(item[0], item[1], item[2]) for item in shown],
    }


def _grid_font():
    """A CJK bitmap font already in the image. None means a letter tile."""
    for path in (
        "/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
        "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
        "/usr/share/fonts/truetype/noto/NotoSansCJKsc-Regular.otf",
    ):
        if os.path.isfile(path):
            return path
    return ""


def _blit(canvas, src, x0, y0):
    height, width = len(canvas), len(canvas[0])
    for y, row in enumerate(src):
        if y0 + y < 0 or y0 + y >= height:
            continue
        dest = canvas[y0 + y]
        for x, pixel in enumerate(row):
            if x0 + x < 0 or x0 + x >= width or pixel[3] == 0:
                continue
            dest[x0 + x] = pixel
    return canvas


def _paeth(a, b, c):
    estimate = a + b - c
    da, db, dc = abs(estimate - a), abs(estimate - b), abs(estimate - c)
    if da <= db and da <= dc:
        return a
    if db <= dc:
        return b
    return c


def _read_png(data):
    """RGBA rows from an 8-bit PNG. None for anything the grid cannot paint."""
    if not data or data[:8] != b"\x89PNG\r\n\x1a\n":
        return None
    offset = 8
    width = height = bit_depth = color_type = 0
    body = b""
    while offset + 8 <= len(data):
        length = struct.unpack(">I", data[offset:offset + 4])[0]
        tag = data[offset + 4:offset + 8]
        chunk = data[offset + 8:offset + 8 + length]
        offset += 12 + length
        if tag == b"IHDR":
            width, height, bit_depth, color_type = struct.unpack(">IIBB", chunk[:10])
            if bit_depth != 8 or color_type not in (2, 6) or width < 1 or height < 1 or width > 512 or height > 512:
                return None
        elif tag == b"IDAT":
            body += chunk
        elif tag == b"IEND":
            break
    try:
        raw = zlib.decompress(body)
    except zlib.error:
        return None
    channels = 4 if color_type == 6 else 3
    stride = width * channels
    rows = []
    prev = bytearray(stride)
    cursor = 0
    for _y in range(height):
        if cursor + 1 + stride > len(raw):
            return None
        kind = raw[cursor]
        scan = bytearray(raw[cursor + 1:cursor + 1 + stride])
        cursor += 1 + stride
        for i, value in enumerate(scan):
            left = scan[i - channels] if i >= channels else 0
            up = prev[i]
            up_left = prev[i - channels] if i >= channels else 0
            if kind == 1:
                value = (value + left) & 255
            elif kind == 2:
                value = (value + up) & 255
            elif kind == 3:
                value = (value + ((left + up) // 2)) & 255
            elif kind == 4:
                value = (value + _paeth(left, up, up_left)) & 255
            elif kind != 0:
                return None
            scan[i] = value
        prev = scan
        row = []
        for x in range(width):
            pixel = scan[x * channels:(x + 1) * channels]
            if channels == 3:
                row.append((pixel[0], pixel[1], pixel[2], 255))
            else:
                row.append((pixel[0], pixel[1], pixel[2], pixel[3]))
        rows.append(row)
    return rows


def _fit_png(rows, size):
    """Nearest-neighbor fit. The dock icons are already 64, so this is cheap."""
    if not rows or size < 1:
        return None
    height, width = len(rows), len(rows[0])
    fitted = []
    for y in range(size):
        src_y = min(height - 1, y * height // size)
        row = rows[src_y]
        fitted.append(tuple(row[min(width - 1, x * width // size)] for x in range(size)))
    return fitted


def _load_png(path, size):
    """Read a PNG down to size. SVG and anything else become a letter tile."""
    try:
        data = Path(path).read_bytes()
    except OSError:
        return None
    rows = _read_png(data)
    if not rows:
        return None
    return _fit_png(rows, size)


def _letter_tile(name, size=APP_GRID_ICON):
    canvas = _blank(size)
    _fill(canvas, (66, 133, 244, 255), lambda x, y: _in_round_rect(x, y, 4, 4, size - 8, size - 8, 14))
    letter = (name or "?").strip()[:1].upper() or "?"
    return canvas, letter


def app_grid_png(view, font_path=""):
    """Icon card used by tests and as a fallback preview. Names are painted
    by the tkinter grid, not by this PNG. No taskbar, no desktop icons.
    """
    width, height = APP_GRID_WIDTH, APP_GRID_HEIGHT + 72
    canvas = _blank_rect(width, height)
    _fill_rect(canvas, (244, 247, 252, 214), lambda x, y: _in_round_rect(x, y, 0, 0, width, height, 22))
    cells = view.get("cells") or []
    columns = int(view.get("columns") or APP_GRID_COLS)
    for index, cell in enumerate(cells):
        name, icon, _desktop_id = cell
        col, row = index % columns, index // columns
        x0 = col * APP_GRID_CELL + (APP_GRID_CELL - APP_GRID_ICON) // 2
        y0 = 64 + row * APP_GRID_CELL + 8
        tile = _load_png(icon, APP_GRID_ICON) if icon else None
        if tile:
            _blit(canvas, tile, x0, y0)
        else:
            letter, _mark = _letter_tile(name)
            _blit(canvas, letter, x0, y0)
    return _encode_png_rect(canvas), font_path


def app_grid_choice(returncode, stdout, stderr, cells):
    """Map a zenity extra-button exit to a desktop id, a page step, or search.

    Bookworm zenity 3.44 writes the extra-button label to stderr and exits 1,
    the same code as Cancel. A known label launches; empty stderr closes.
    The form's OK is search. The number in the label picks the cell, so two
    applications with the same name still differ.
    """
    # zenity --extra-button exits 0 and prints that label on stdout. The form
    # OK also exits 0, but its stdout is the search entry, not a button label.
    # Cancel is 1. A search that merely looks like a name must not launch.
    if returncode == 0:
        label = (stdout or "").strip().splitlines()[-1].strip() if (stdout or "").strip() else ""
        if label in ("上一页",):
            return ("page", -1)
        if label in ("下一页",):
            return ("page", 1)
        for index, cell in enumerate(cells or []):
            if label == app_grid_button_label(index, cell[0]):
                return ("launch", cell[2])
        return ("search", app_grid_query((stdout or "").split("|", 1)[0]))
    if returncode != 1:
        return ("close", "")
    label = ""
    for line in reversed((stderr or "").splitlines()):
        line = line.strip()
        if line and not line.startswith("("):
            label = line
            break
    if label in ("上一页",):
        return ("page", -1)
    if label in ("下一页",):
        return ("page", 1)
    number = label.split(" ", 1)[0] if label else ""
    if number.isdigit():
        index = int(number) - 1
        if 0 <= index < len(cells or []):
            return ("launch", cells[index][2])
    return ("close", "")


def app_grid_label(name, line_units=22):
    """At most two lines. A shared prefix must not hide the distinguishing tail.

    LibreOffice Writer, Calc, Impress, Draw, and Math stay different names.
    A short name stays on one line. A name that fits two lines breaks at a
    space when that keeps both lines; a longer name keeps its tail.
    """
    text = " ".join(str(name or "应用").split()) or "应用"
    line_units = max(8, int(line_units or 22))

    def units(value):
        return sum(2 if ord(ch) > 127 else 1 for ch in value)

    def take(value, budget):
        used, end = 0, 0
        for index, ch in enumerate(value):
            width = 2 if ord(ch) > 127 else 1
            if used + width > budget:
                break
            used += width
            end = index + 1
        return value[:end]

    if units(text) <= line_units:
        return text
    if units(text) <= line_units * 2:
        split_at = None
        # The last word is what separates Writer from Calc. Prefer a break
        # that puts that word alone on the second line when it fits.
        last_space = text.rfind(" ")
        if last_space >= 4 and units(text[:last_space]) <= line_units and units(text[last_space + 1:]) <= line_units:
            split_at = last_space
        if split_at is None:
            for index, ch in enumerate(text):
                if ch != " " or index < 4:
                    continue
                if units(text[:index]) <= line_units and units(text[index + 1:]) <= line_units:
                    split_at = index
        if split_at:
            return text[:split_at] + "\n" + text[split_at + 1:]
        head = take(text, line_units)
        return head + "\n" + text[len(head):]
    head = take(text, line_units)
    tail_budget = line_units - 1
    used, start = 0, len(text)
    for index in range(len(text) - 1, -1, -1):
        width = 2 if ord(text[index]) > 127 else 1
        if used + width > tail_budget:
            break
        used += width
        start = index
    return head + "\n…" + text[start:]


def app_grid_button_label(index, name):
    """Visible name with a stable number, so a search string is not a button.

    Zenity treats a newline in an extra-button label as a second button.
    Keep one line and cap the width so a long Name cannot break the dialog.
    """
    name = " ".join(str(name or "").split()) or "应用"
    if len(name) > 18:
        name = name[:17] + "…"
    return "%d %s" % (int(index) + 1, name)


def app_grid_uses_zenity_forms():
    """The start menu is a tkinter icon grid, never a zenity form or button row."""
    return False


def app_grid_screen_size():
    """Current desktop size. A missing display still yields a size that fits."""
    width, height = 1440, 900
    try:
        text = desktop_geometry()
        parts = text.split("x")
        if len(parts) >= 2 and parts[0].isdigit() and parts[1].isdigit():
            width, height = int(parts[0]), int(parts[1])
    except (OSError, ValueError):
        pass
    return max(640, width), max(480, height)


def app_grid_layout(total, screen_width, screen_height):
    """Centered frameless card sized to the icon grid, not the screen.

    Five applications are one row. Extra applications add rows, up to four,
    then page. The card stays inside the screen and does not grow to 1280
    just because the desktop is wide.
    """
    screen_width = max(320, int(screen_width))
    screen_height = max(240, int(screen_height))
    total = max(0, int(total or 0))
    cell_w, cell_h = 156, 128
    fit_cols = max(1, min(APP_GRID_COLS, (screen_width - 48) // (cell_w + 12)))
    fit_rows = max(1, min(4, (screen_height - 160) // (cell_h + 8)))
    if total <= 0:
        columns, rows = min(3, fit_cols), 1
    else:
        columns = min(fit_cols, total)
        rows = min(fit_rows, max(1, (total + columns - 1) // columns))
        if rows > 1 and columns < fit_cols:
            columns = fit_cols
            rows = min(fit_rows, max(1, (total + columns - 1) // columns))
    while rows > 1 and rows * (cell_h + 8) + 108 > screen_height - 48:
        rows -= 1
    width = columns * (cell_w + 12) + 36
    height = rows * (cell_h + 8) + 108
    width = min(width, max(200, screen_width - 24))
    height = min(height, max(160, screen_height - 48))
    width = max(min(280, screen_width - 24), width)
    return {
        "width": width,
        "height": height,
        "columns": columns,
        "rows": rows,
        "page_size": columns * rows,
        "x": max(0, (screen_width - width) // 2),
        "y": max(0, (screen_height - height) // 2),
        "cell_w": cell_w,
        "cell_h": cell_h,
        "screen_w": screen_width,
        "screen_h": screen_height,
    }


def _svg_fill(text):
    """First solid fill in a simple icon SVG. Papirus icons are one color."""
    match = re.search(r"fill\s*[:=]\s*[\"']?(#[0-9A-Fa-f]{6})", text or "")
    if not match:
        return (32, 38, 46, 255)
    value = match.group(1)[1:]
    return (int(value[0:2], 16), int(value[2:4], 16), int(value[4:6], 16), 255)


def rasterize_svg_png(text, size):
    """PNG bytes for a solid SVG icon when rsvg-convert and convert are absent.

    The container has both converters. This keeps a displayable PNG, not a
    blue letter tile, if a test or a stripped image has neither tool.
    """
    size = max(16, min(256, int(size or APP_GRID_ICON)))
    color = _svg_fill(text)
    canvas = _blank(size)
    _fill(canvas, color, lambda x, y: _in_round_rect(x, y, 4, 4, size - 8, size - 8, 12))
    return _encode_png(canvas)


def rasterize_icon(path, size=APP_GRID_ICON, dest=None, flat_fallback=True):
    """Turn an SVG (or any ImageMagick image) into a PNG PhotoImage can show.

    PNG and XPM are already displayable. A failed conversion returns "" so the
    grid can fall back to a letter tile instead of a blank blue square.
    flat_fallback draws one solid color when both converters are missing.
    The start menu turns that off and draws a shaped glyph instead.
    """
    path = str(path or "")
    if not path or not os.path.isfile(path):
        return ""
    ext = os.path.splitext(path)[1].lower()
    if ext in (".png", ".xpm") and dest is None:
        return path
    size = max(16, min(256, int(size or APP_GRID_ICON)))
    if dest is None:
        digest = hashlib.sha1(("%s:%d:%d" % (path, size, os.path.getmtime(path))).encode("utf-8")).hexdigest()[:16]
        dest = Path("/tmp/maclaw-app-icons") / ("%s.png" % digest)
    dest = Path(dest)
    try:
        dest.parent.mkdir(parents=True, exist_ok=True)
    except OSError:
        return ""
    commands = []
    if ext == ".svg" and shutil.which("rsvg-convert"):
        commands.append(["rsvg-convert", "-w", str(size), "-h", str(size), "-o", str(dest), path])
    converter = shutil.which("convert") or shutil.which("magick")
    if converter:
        commands.append([converter, "-background", "none", path, "-resize", "%dx%d" % (size, size), str(dest)])
    for argv in commands:
        try:
            subprocess.run(argv, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=8, check=False)
        except (OSError, subprocess.TimeoutExpired):
            continue
        if dest.is_file() and dest.stat().st_size > 32:
            return str(dest)
    if ext == ".svg" and flat_fallback:
        try:
            dest.write_bytes(rasterize_svg_png(Path(path).read_text(encoding="utf-8", errors="replace"), size))
        except OSError:
            return ""
        if dest.is_file() and dest.stat().st_size > 32:
            return str(dest)
    return ""


def app_grid_icon_png(path, size=APP_GRID_ICON):
    """PNG path for one cell. SVG is rasterized; a missing file stays empty."""
    return rasterize_icon(path, size)


def app_grid_menu_script():
    """Tkinter window: search as you type, click an icon or its name to launch.

    The label helper is the same function the tests call, copied into the
    child so a Name is folded the same way on both sides.
    """
    return inspect.getsource(app_grid_label) + r'''
import os, sys
rows, layout, out_path = sys.argv[1], sys.argv[2], sys.argv[3]
try:
    import tkinter as tk
except ImportError:
    open(out_path, "w", encoding="utf-8").write("close\t")
    raise SystemExit(0)

def load_rows(path):
    items = []
    text = open(path, encoding="utf-8").read().splitlines()
    for line in text:
        parts = line.split("\x1f")
        if len(parts) < 3:
            continue
        items.append((parts[0], parts[1], parts[2]))
    return items

def load_layout(path):
    text = open(path, encoding="utf-8").read()
    values = {}
    for line in text.splitlines():
        if "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key.strip()] = int(value.strip())
    return values

items = load_rows(rows)
box = load_layout(layout)
root = tk.Tk()
root.configure(bg="#f4f7fc")
# No title bar. A normal "应用" window is not a start-menu card. picom
# clips this overrideredirect window to the same 16px radius as other windows.
root.overrideredirect(True)
root.geometry("%dx%d+%d+%d" % (box["width"], box["height"], box["x"], box["y"]))
root.resizable(False, False)
try:
    root.attributes("-topmost", True)
except tk.TclError:
    pass
try:
    root.attributes("-alpha", 0.96)
except tk.TclError:
    pass
result = {"action": "close", "value": ""}
images = []
query = tk.StringVar()

def finish(action, value=""):
    result["action"] = action
    result["value"] = value
    try:
        root.grab_release()
    except tk.TclError:
        pass
    root.quit()

def matched():
    needle = " ".join(query.get().split()).casefold()
    if not needle:
        return items
    return [item for item in items if needle in item[0].casefold() or needle in item[2].casefold()]

page = {"n": 0}

def card_for(count_n):
    columns = max(1, box.get("columns", 5))
    max_rows = max(1, box.get("rows", 4))
    # Keep the columns chosen when the menu opened. Shrinking to one column
    # after a search makes the card narrower than the icon and clips the name.
    cols = columns
    rows_n = min(max_rows, max(1, (count_n + cols - 1) // cols)) if count_n else 1
    while rows_n > 1 and rows_n * (box.get("cell_h", 128) + 8) + 108 > box.get("screen_h", box["height"]) - 48:
        rows_n -= 1
    cell_w = box.get("cell_w", 156)
    cell_h = box.get("cell_h", 128)
    screen_w = box.get("screen_w", box["width"])
    screen_h = box.get("screen_h", box["height"])
    width = min(max(200, screen_w - 24), max(min(280, screen_w - 24), cols * (cell_w + 12) + 36))
    height = min(max(160, screen_h - 48), rows_n * (cell_h + 8) + 108)
    return cols, rows_n, width, height, max(0, (screen_w - width) // 2), max(0, (screen_h - height) // 2)

def paint():
    for child in body.winfo_children():
        child.destroy()
    images.clear()
    shown = matched()
    columns, rows_n, width, height, origin_x, origin_y = card_for(len(shown))
    root.geometry("%dx%d+%d+%d" % (width, height, origin_x, origin_y))
    box["width"], box["height"] = width, height
    page_size = columns * rows_n
    pages = max(1, (len(shown) + page_size - 1) // page_size) if shown else 1
    page["n"] = min(page["n"], pages - 1)
    start = page["n"] * page_size
    cells = shown[start:start + page_size]
    count.configure(text="%d 个应用  %d/%d" % (len(shown), page["n"] + 1, pages))
    for index, item in enumerate(cells):
        name, icon, desktop_id = item
        col, row_i = index % columns, index // columns
        cell = tk.Frame(body, bg="#f4f7fc", width=box.get("cell_w", 156), height=box.get("cell_h", 128))
        cell.grid(row=row_i, column=col, padx=6, pady=4)
        cell.grid_propagate(False)
        photo = None
        if icon and os.path.isfile(icon):
            try:
                photo = tk.PhotoImage(file=icon)
            except tk.TclError:
                photo = None
        if photo is not None:
            images.append(photo)
            icon_label = tk.Label(cell, image=photo, bg="#f4f7fc")
        else:
            letter = (name.strip()[:1] or "?").upper()
            icon_label = tk.Label(cell, text=letter, bg="#4285f4", fg="white", width=4, height=2, font=("Noto Sans CJK SC", 16, "bold"))
        icon_label.pack(pady=(6, 2))
        name_label = tk.Label(cell, text=app_grid_label(name), bg="#f4f7fc", fg="#1f2933", font=("Noto Sans CJK SC", 9), justify="center")
        name_label.pack()
        def launch(_event=None, desktop_id=desktop_id):
            finish("launch", desktop_id)
            return "break"
        for widget in (cell, icon_label, name_label):
            launchers.add(widget)
            widget.bind("<Button-1>", launch)
    prev.configure(state=("normal" if page["n"] > 0 else "disabled"))
    nxt.configure(state=("normal" if page["n"] + 1 < pages else "disabled"))

def on_type(*_args):
    page["n"] = 0
    paint()

def step(delta):
    page["n"] = max(0, page["n"] + delta)
    paint()

bar = tk.Frame(root, bg="#f4f7fc")
bar.pack(fill="x", padx=16, pady=(14, 4))
entry = tk.Entry(bar, textvariable=query, font=("Noto Sans CJK SC", 12), relief="flat", bg="white")
entry.pack(side="left", fill="x", expand=True, ipady=6)
entry.focus_set()
count = tk.Label(bar, text="", bg="#f4f7fc", fg="#5f6b7a")
count.pack(side="right", padx=(12, 0))
body = tk.Frame(root, bg="#f4f7fc")
body.pack(fill="both", expand=True, padx=12, pady=4)
foot = tk.Frame(root, bg="#f4f7fc")
foot.pack(fill="x", padx=16, pady=(0, 12))
prev = tk.Button(foot, text="上一页", command=lambda: step(-1), relief="flat", bg="#e7edf5")
prev.pack(side="left")
nxt = tk.Button(foot, text="下一页", command=lambda: step(1), relief="flat", bg="#e7edf5")
nxt.pack(side="left", padx=8)
tk.Button(foot, text="关闭", command=lambda: finish("close"), relief="flat", bg="#e7edf5").pack(side="right")
query.trace_add("write", on_type)
root.bind_all("<Escape>", lambda _event: finish("close"))
root.protocol("WM_DELETE_WINDOW", lambda: finish("close"))
# A click on the empty card, or outside the frameless card, closes.
# A click on an icon or its name launches and must not also close.
launchers = set()

def on_click(event):
    widget = event.widget
    if widget in launchers:
        return
    if widget in (root, body, foot, bar):
        finish("close")
        return
    left, top = root.winfo_rootx(), root.winfo_rooty()
    if event.x_root < left or event.y_root < top or event.x_root >= left + box["width"] or event.y_root >= top + box["height"]:
        finish("close")
root.bind_all("<Button-1>", on_click)
paint()
# overrideredirect drops the title bar and also drops keyboard focus.
# Map first, then a global grab, so Escape and the search box still work.
root.withdraw()
root.update_idletasks()
root.deiconify()
root.geometry("%dx%d+%d+%d" % (box["width"], box["height"], box["x"], box["y"]))
try:
    root.lift()
    root.focus_force()
    entry.focus_set()
    root.grab_set_global()
except tk.TclError:
    try:
        root.grab_set()
    except tk.TclError:
        pass
    entry.focus_set()
if os.environ.get("MACLAW_APP_GRID_SELFTEST") == "1":
    root.after(30, lambda: finish(os.environ.get("MACLAW_APP_GRID_ACTION", "close"), os.environ.get("MACLAW_APP_GRID_VALUE", "")))
root.mainloop()
try:
    root.destroy()
except tk.TclError:
    pass
open(out_path, "w", encoding="utf-8").write("%s\t%s" % (result["action"], result["value"]))
'''


def app_grid_rows_text(rows):
    """One application per line: name, displayable icon, desktop id.

    The separator is a unit separator, not a tab. A Name that contains a tab
    must not shift the icon path into the desktop id.
    """
    lines = []
    for name, icon, desktop_id, _exec in rows:
        shown = rasterize_icon(icon) if icon else ""
        safe_name = " ".join(str(name or "应用").split()) or "应用"
        if "/" in str(desktop_id) or not str(desktop_id).endswith(".desktop"):
            continue
        lines.append("%s\x1f%s\x1f%s" % (safe_name, shown, desktop_id))
    return "\n".join(lines) + "\n"


def app_grid_layout_text(layout):
    return "\n".join("%s=%d" % (key, int(layout[key])) for key in (
        "width", "height", "columns", "rows", "x", "y", "cell_w", "cell_h", "screen_w", "screen_h",
    )) + "\n"


def app_grid_show(rows, query="", page=0):
    """Open the centered icon grid. Returns (action, value).

    action is launch or close. Search and paging happen inside the window,
    so this does not call zenity --forms or paint a row of text buttons.
    """
    del query, page
    screen_w, screen_h = app_grid_screen_size()
    layout = app_grid_layout(len(rows), screen_w, screen_h)
    folder = Path("/tmp/maclaw-app-grid-%d" % os.getpid())
    try:
        folder.mkdir(parents=True, exist_ok=True)
        rows_path = folder / "rows.tsv"
        layout_path = folder / "layout.txt"
        out_path = folder / "choice.txt"
        script_path = folder / "menu.py"
        rows_path.write_text(app_grid_rows_text(rows), encoding="utf-8")
        layout_path.write_text(app_grid_layout_text(layout), encoding="utf-8")
        script_path.write_text(app_grid_menu_script(), encoding="utf-8")
        env = os.environ.copy()
        env.setdefault("DISPLAY", ":20")
        subprocess.run(
            [sys.executable, str(script_path), str(rows_path), str(layout_path), str(out_path)],
            env=env, timeout=180, check=False,
        )
        text = out_path.read_text(encoding="utf-8") if out_path.is_file() else "close\t"
    except (OSError, subprocess.TimeoutExpired):
        return ("close", "")
    finally:
        shutil.rmtree(folder, ignore_errors=True)
    action, _, value = text.strip().partition("\t")
    value = value.strip()
    known = {item[2] for item in rows}
    if action != "launch" or value not in known or "/" in value or "\n" in value:
        return ("close", "")
    return ("launch", value)


def app_menu_command(rows):
    """Command that opens the icon grid. Not zenity, not a text-button list."""
    del rows
    return [sys.executable, os.path.abspath(__file__), "apps"]


def launch_desktop_app(desktop_id, exec_line):
    """Start one listed application. gtk-launch handles field codes."""
    if not desktop_id or "/" in desktop_id or not desktop_id.endswith(".desktop"):
        return False
    env = os.environ.copy()
    env.pop("NO_AT_BRIDGE", None)
    if shutil.which("gtk-launch"):
        argv = ["gtk-launch", desktop_id]
    else:
        argv = desktop_exec_argv(exec_line)
    if not argv or not argv[0]:
        return False
    try:
        subprocess.Popen(argv, env=env, start_new_session=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    except OSError:
        return False
    return True


def dock_app_grid():
    """Leftmost dock item: layered start menu, not an icon grid.

    Kept as the old name so a caller that still says dock_app_grid opens the
    same menu. The grid window is not shown.
    """
    return dock_start_menu()


def start_menu_script():
    """Tkinter cascade above the dock icon. Categories, then applications.

    Search replaces the category column with matching names. A click launches
    and closes. Escape or a click outside closes. The child stays next to its
    parent and is moved back onto the screen. Names are the full desktop Name.
    """
    return r'''
import os, sys
rows_path, layout_path, out_path = sys.argv[1], sys.argv[2], sys.argv[3]
try:
    import tkinter as tk
except ImportError:
    open(out_path, "w", encoding="utf-8").write("close\t")
    raise SystemExit(0)

def load_rows(path):
    items = []
    for line in open(path, encoding="utf-8").read().splitlines():
        parts = line.split("\x1f")
        if len(parts) < 4:
            continue
        items.append((parts[0], parts[1], parts[2], parts[3]))
    return items

def load_layout(path):
    values = {}
    for line in open(path, encoding="utf-8").read().splitlines():
        if "=" not in line:
            continue
        key, value = line.split("=", 1)
        values[key.strip()] = int(value.strip())
    return values

items = load_rows(rows_path)
box = load_layout(layout_path)
icons = {}
if len(sys.argv) > 4 and os.path.isfile(sys.argv[4]):
    for line in open(sys.argv[4], encoding="utf-8").read().splitlines():
        parts = line.split("\x1f")
        if len(parts) >= 2 and parts[1] and os.path.isfile(parts[1]):
            icons[parts[0]] = parts[1]
groups = []
seen = []
for name, icon, desktop_id, category in items:
    if category not in seen:
        seen.append(category)
        groups.append((category, []))
    groups[-1][1].append((name, icon, desktop_id))

# macOS-like frosted card. X11 Tk cannot punch a transparent hole, so the
# window itself is the translucent card and picom clips the large radius.
FROST = "#f4f6fa"
INK = "#1d1d1f"
MUTED = "#6e6e73"
ACCENT = "#0a84ff"
SEARCH_BG = "#e7e9ee"
RADIUS = 16
INSET = 6

root = tk.Tk(className="MaclawMenu")
root.configure(bg=FROST)
root.overrideredirect(True)
root.resizable(False, False)
try:
    root.attributes("-topmost", True)
except tk.TclError:
    pass
try:
    root.attributes("-alpha", 0.94)
except tk.TclError:
    pass
result = {"action": "close", "value": ""}
images = []
query = tk.StringVar()
child = {"win": None, "category": "", "row": None}
inside = {"n": 0}

def finish(action, value=""):
    result["action"] = action
    result["value"] = value
    try:
        root.grab_release()
    except tk.TclError:
        pass
    root.quit()

def rounded(canvas, x1, y1, x2, y2, radius, fill, tag=""):
    radius = max(0, min(int(radius), int((x2 - x1) / 2), int((y2 - y1) / 2)))
    points = [
        x1 + radius, y1, x2 - radius, y1, x2, y1, x2, y1 + radius,
        x2, y2 - radius, x2, y2, x2 - radius, y2, x1 + radius, y2,
        x1, y2, x1, y2 - radius, x1, y1 + radius, x1, y1,
    ]
    return canvas.create_polygon(points, smooth=True, fill=fill, outline=fill, tags=tag or ())

def paint_card(canvas):
    canvas.delete("card")
    w, h = max(0, canvas.winfo_width()), max(0, canvas.winfo_height())
    if w < 8 or h < 8:
        return
    rounded(canvas, 1, 1, w - 2, h - 2, RADIUS, "#ffffff", "card")
    rounded(canvas, 2, 2, w - 3, h - 3, RADIUS - 1, FROST, "card")
    canvas.tag_lower("card")

def round_shell(parent):
    # Frost canvas, not a color-key hole. picom clips the window radius.
    canvas = tk.Canvas(parent, bg=FROST, highlightthickness=0, borderwidth=0)
    canvas.pack(fill="both", expand=True)
    panel = tk.Frame(canvas, bg=FROST)
    window_id = canvas.create_window(8, 8, window=panel, anchor="nw")
    def fit(event):
        paint_card(canvas)
        canvas.itemconfigure(window_id, width=max(20, event.width - 16), height=max(20, event.height - 16))
    canvas.bind("<Configure>", fit)
    return panel

def round_pill(parent):
    holder = tk.Frame(parent, bg=FROST, height=34)
    holder.pack(fill="x", padx=8, pady=(8, 0))
    holder.pack_propagate(False)
    canvas = tk.Canvas(holder, bg=FROST, highlightthickness=0, borderwidth=0, height=34)
    canvas.pack(fill="both", expand=True)
    field = tk.Frame(canvas, bg=SEARCH_BG)
    window_id = canvas.create_window(14, 4, window=field, anchor="nw", height=26)
    def fit(event):
        canvas.delete("pill")
        rounded(canvas, 1, 2, event.width - 2, 32, 15, SEARCH_BG)
        canvas.itemconfigure(window_id, width=max(20, event.width - 28))
        canvas.tag_lower("pill")
    canvas.bind("<Configure>", fit)
    field.canvas = canvas
    return field

def hover(row, on):
    mark = row.mark
    mark.itemconfigure(row.chip, fill=ACCENT if on else FROST, outline=ACCENT if on else FROST)
    for widget in row.parts:
        role = getattr(widget, "role", "")
        # The icon stays above the blue chip. A frost plate would hide it.
        if role == "glyph":
            try:
                widget.configure(bg=ACCENT if on else FROST)
            except tk.TclError:
                pass
            continue
        try:
            widget.configure(bg=ACCENT if on else FROST, fg="#ffffff" if on else (MUTED if role == "arrow" else INK))
        except tk.TclError:
            pass

def menu_row(parent, text, photo, arrow=False):
    row = tk.Frame(parent, bg=FROST, height=box["row_h"])
    row.pack(fill="x", pady=1)
    row.pack_propagate(False)
    mark = tk.Canvas(row, bg=FROST, highlightthickness=0, borderwidth=0)
    mark.place(x=INSET, y=2, relwidth=1, width=-INSET * 2, height=box["row_h"] - 4)
    chip = rounded(mark, 0, 0, 180, box["row_h"] - 4, 8, FROST)
    def resize(event, mark=mark, chip=chip):
        mark.coords(chip, 8, 0, max(16, event.width - 8), 0, event.width, 0, event.width, 8,
                    event.width, max(8, event.height - 8), event.width, event.height,
                    max(16, event.width - 8), event.height, 8, event.height, 0, event.height, 0, max(8, event.height - 8), 0, 8, 0, 0)
    mark.bind("<Configure>", resize)
    parts = []
    if photo is not None:
        glyph = tk.Label(row, image=photo, bg=FROST, borderwidth=0, highlightthickness=0, padx=0, pady=0)
        glyph.role = "glyph"
        glyph.place(x=16, rely=0.5, anchor="w")
        parts.append(glyph)
    label = tk.Label(row, text=text, bg=FROST, fg=INK, anchor="w", font=("Noto Sans CJK SC", 11))
    label.role = "label"
    label.place(x=46 if photo is not None else 16, rely=0.5, anchor="w")
    parts.append(label)
    if arrow:
        caret = tk.Label(row, text="›", bg=FROST, fg=MUTED, font=("Noto Sans CJK SC", 14))
        caret.role = "arrow"
        caret.place(relx=1, x=-16, rely=0.5, anchor="e")
        parts.append(caret)
    for widget in parts:
        widget.lift()
    row.mark, row.chip, row.parts = mark, chip, parts
    return row, parts

def bind_menu(row, parts, enter, leave, click):
    # The highlight canvas sits under the text. Bind it too, or the gap
    # beside a short name never opens the submenu.
    for widget in (row, row.mark) + tuple(parts):
        widget.bind("<Enter>", enter)
        widget.bind("<Leave>", leave)
        if click is not None:
            widget.bind("<Button-1>", click)

def photo_for(path):
    if not path or not os.path.isfile(path):
        return None
    photo = None
    try:
        photo = tk.PhotoImage(file=path)
    except tk.TclError:
        photo = None
    if photo is None:
        try:
            from PIL import Image, ImageTk
            photo = ImageTk.PhotoImage(Image.open(path).convert("RGBA"))
        except Exception:
            return None
    try:
        if photo.width() > 28 and hasattr(photo, "subsample"):
            factor = max(2, int((photo.width() + 23) / 24))
            photo = photo.subsample(factor, factor)
    except (tk.TclError, AttributeError, TypeError):
        pass
    images.append(photo)
    return photo

def place_child(win, row_y, count_n):
    # Sit beside the parent row, aligned to that row, not covering it.
    # Stop above the dock instead of using the full screen height.
    width = min(320, max(220, box["screen_w"] - 24))
    bottom = max(24, box["screen_h"] - box.get("dock", 56))
    height = min(max(1, count_n) * box["row_h"] + 48, max(140, bottom - 16))
    x = box["x"] + box["width"] + 6
    if x + width > box["screen_w"] - 8:
        x = max(8, box["x"] - width - 6)
    y = int(row_y)
    if y < 8:
        y = box["y"]
    if y + height > bottom - 8:
        y = max(8, bottom - height - 8)
    win.geometry("%dx%d+%d+%d" % (width, height, x, y))

def close_child():
    win = child["win"]
    child["win"] = None
    child["category"] = ""
    child["row"] = None
    if win is not None:
        try:
            win.destroy()
        except tk.TclError:
            pass

def open_child(category, apps, row_y):
    close_child()
    if not apps:
        return
    try:
        win = tk.Toplevel(root, class_="MaclawMenu")
    except tk.TclError:
        win = tk.Toplevel(root)
    child["win"] = win
    win.configure(bg=FROST)
    win.overrideredirect(True)
    try:
        win.attributes("-topmost", True)
        win.attributes("-alpha", 0.94)
    except tk.TclError:
        pass
    place_child(win, row_y, len(apps))
    shell = round_shell(win)
    canvas = tk.Canvas(shell, bg=FROST, highlightthickness=0, borderwidth=0)
    canvas.pack(fill="both", expand=True, padx=4, pady=6)
    frame = tk.Frame(canvas, bg=FROST)
    window_id = canvas.create_window((0, 0), window=frame, anchor="nw")
    def fit(_event=None):
        canvas.configure(scrollregion=canvas.bbox("all") or (0, 0, 0, 0))
        canvas.itemconfigure(window_id, width=canvas.winfo_width())
    frame.bind("<Configure>", fit)
    canvas.bind("<Configure>", fit)
    def wheel(event):
        canvas.yview_scroll(int(-event.delta / 120) if event.delta else (-1 if event.num == 4 else 1), "units")
    canvas.bind("<MouseWheel>", wheel)
    canvas.bind("<Button-4>", wheel)
    canvas.bind("<Button-5>", wheel)
    frame.pack_propagate(True)
    for name, icon, desktop_id in apps:
        row, parts = menu_row(frame, name, photo_for(icon))
        def launch(_event, desktop_id=desktop_id):
            finish("launch", desktop_id)
        bind_menu(row, parts, lambda _event, row=row: hover(row, True), lambda _event, row=row: hover(row, False), launch)
    win.bind("<Enter>", lambda _event: inside.__setitem__("n", inside["n"] + 1))
    win.bind("<Escape>", lambda _event: finish("close"))

def matched():
    needle = " ".join(query.get().split()).casefold()
    if not needle:
        return []
    return [item for item in items if needle in item[0].casefold() or needle in item[2].casefold()]

def paint():
    close_child()
    for widget in body.winfo_children():
        widget.destroy()
    found = matched()
    searching = bool(" ".join(query.get().split()))
    if searching:
        if not found:
            empty = tk.Label(body, text="没有匹配的应用", bg=FROST, fg=MUTED, anchor="w", font=("Noto Sans CJK SC", 10))
            empty.pack(fill="x", padx=12, pady=8)
            return
        for name, icon, desktop_id, _category in found:
            row, parts = menu_row(body, name, photo_for(icon))
            def launch(_event, desktop_id=desktop_id):
                finish("launch", desktop_id)
            bind_menu(row, parts, lambda _event, row=row: hover(row, True), lambda _event, row=row: hover(row, False), launch)
        return
    shown = groups
    for category, apps in shown:
        row, parts = menu_row(body, category, photo_for(icons.get(category, "")), arrow=True)
        def enter(_event, category=category, apps=apps, row=row):
            prev = child["row"]
            if prev is not None and prev is not row:
                hover(prev, False)
            hover(row, True)
            if child["category"] == category and child["win"] is not None:
                return
            open_child(category, apps, row.winfo_rooty())
            child["category"] = category
            child["row"] = row
        def leave(event, row=row, category=category):
            x, y = event.x_root, event.y_root
            if row.winfo_rootx() <= x <= row.winfo_rootx() + row.winfo_width() and row.winfo_rooty() <= y <= row.winfo_rooty() + row.winfo_height():
                return
            if child["category"] == category:
                return
            hover(row, False)
        def click(_event, category=category, apps=apps, row=row):
            enter(_event, category, apps, row)
        bind_menu(row, parts, enter, leave, click)

shell = round_shell(root)
pill = round_pill(shell)
search = tk.Entry(pill, textvariable=query, relief="flat", bg=SEARCH_BG, fg=INK,
                   insertbackground=INK, font=("Noto Sans CJK SC", 11), highlightthickness=0, borderwidth=0)
search.pack(fill="x", padx=14, ipady=3)
hint = tk.Label(pill, text="搜索", bg=SEARCH_BG, fg=MUTED, font=("Noto Sans CJK SC", 11))
hint.place(x=16, y=5)
def sync_hint(*_args):
    hint.place_forget() if query.get() else hint.place(x=16, y=5)
query.trace_add("write", sync_hint)
hint.bind("<Button-1>", lambda _event: search.focus_set())
pill.canvas.bind("<Button-1>", lambda _event: search.focus_set())
search.bind("<KeyRelease>", lambda _event: paint())
search.bind("<Escape>", lambda _event: finish("close"))
body = tk.Frame(shell, bg=FROST)
body.pack(fill="both", expand=True, padx=4, pady=(8, 6))
root.geometry("%dx%d+%d+%d" % (box["width"], box["height"], box["x"], box["y"]))
paint()
root.bind("<Escape>", lambda _event: finish("close"))

def hit(win, event):
    try:
        x, y = win.winfo_rootx(), win.winfo_rooty()
        return x <= event.x_root <= x + win.winfo_width() and y <= event.y_root <= y + win.winfo_height()
    except tk.TclError:
        return False

def outside(event):
    # A click on neither card closes the menu. The gap between the two cards
    # is outside. Local grab still delivers that click here, and a click on
    # the submenu is handled by the submenu itself.
    win = child["win"]
    if hit(root, event) or (win is not None and hit(win, event)):
        return
    finish("close")

root.bind("<Button-1>", outside)
root.update_idletasks()
root.deiconify()
try:
    root.grab_set()
except tk.TclError:
    pass
search.focus_set()
root.mainloop()
open(out_path, "w", encoding="utf-8").write("%s\t%s" % (result["action"], result["value"]))
'''


def category_glyph_png(label, size=MENU_ICON_SIZE):
    """Shaped color mark for one category. Transparent outside the mark.

    Used only when ePapirus (then Papirus and the other themes) cannot be
    turned into a PNG. Each category is a different color and a different
    shape, not one solid square.
    """
    size = max(16, min(48, int(size or MENU_ICON_SIZE)))
    canvas = _blank(size)
    cx = (size - 1) / 2.0
    clear = (0, 0, 0, 0)
    white = (255, 255, 255, 255)
    palette = {
        "互联网": (59, 130, 246),
        "图形": (168, 85, 247),
        "办公": (245, 158, 11),
        "影音": (236, 72, 153),
        "开发": (34, 197, 94),
        "系统": (100, 116, 139),
        "附件": (20, 184, 166),
        "其他": (234, 179, 8),
        "常用": (250, 176, 5),
    }
    ink = palette.get(label, palette["其他"]) + (255,)
    if label == "互联网":
        _fill(canvas, ink, _disc(cx, cx, size * 0.46))
        _fill(canvas, clear, _disc(cx, cx, size * 0.32))
        _fill(canvas, ink, lambda x, y: abs(x - cx) <= size * 0.07 and abs(y - cx) <= size * 0.46)
        _fill(canvas, ink, lambda x, y: abs(y - cx) <= size * 0.07 and abs(x - cx) <= size * 0.46)
        _fill(canvas, clear, _disc(cx, cx, size * 0.10))
    elif label == "图形":
        _fill(canvas, ink, lambda x, y: _in_round_rect(x, y, size * 0.10, size * 0.16, size * 0.80, size * 0.66, size * 0.12))
        _fill(canvas, clear, lambda x, y: _in_round_rect(x, y, size * 0.22, size * 0.30, size * 0.56, size * 0.38, size * 0.08))
        _fill(canvas, ink, _disc(size * 0.36, size * 0.42, size * 0.08))
    elif label == "办公":
        _fill(canvas, ink, lambda x, y: _in_round_rect(x, y, size * 0.22, size * 0.08, size * 0.56, size * 0.82, size * 0.08))
        _fill(canvas, white, lambda x, y: size * 0.34 <= x <= size * 0.66 and abs(y - size * 0.36) <= size * 0.045)
        _fill(canvas, white, lambda x, y: size * 0.34 <= x <= size * 0.66 and abs(y - size * 0.54) <= size * 0.045)
        _fill(canvas, white, lambda x, y: size * 0.34 <= x <= size * 0.54 and abs(y - size * 0.72) <= size * 0.045)
    elif label == "影音":
        _fill(canvas, ink, _disc(cx, cx, size * 0.46))
        _fill(canvas, white, lambda x, y: _in_triangle(
            x, y, cx - size * 0.14, cx - size * 0.18, cx - size * 0.14, cx + size * 0.18, cx + size * 0.22, cx,
        ))
    elif label == "开发":
        _fill(canvas, ink, lambda x, y: _in_round_rect(x, y, size * 0.06, size * 0.06, size * 0.88, size * 0.88, size * 0.18))
        _fill(canvas, white, lambda x, y: _in_triangle(
            x, y, size * 0.42, size * 0.28, size * 0.42, size * 0.72, size * 0.18, cx,
        ))
        _fill(canvas, white, lambda x, y: _in_triangle(
            x, y, size * 0.58, size * 0.28, size * 0.58, size * 0.72, size * 0.82, cx,
        ))
    elif label == "系统":
        _fill(canvas, ink, _disc(cx, cx, size * 0.16))
        for step in range(8):
            angle = math.radians(step * 45)
            _fill(canvas, ink, _disc(cx + math.cos(angle) * size * 0.32, cx + math.sin(angle) * size * 0.32, size * 0.07))
    elif label == "常用":
        # Five-point star.
        star = []
        for step in range(10):
            radius = size * (0.46 if step % 2 == 0 else 0.19)
            angle = math.radians(-90 + step * 36)
            star.append((cx + math.cos(angle) * radius, cx + math.sin(angle) * radius))
        for y in range(size):
            for x in range(size):
                inside = False
                j = len(star) - 1
                for i in range(len(star)):
                    xi, yi = star[i]
                    xj, yj = star[j]
                    if (yi > y) != (yj > y) and x < (xj - xi) * (y - yi) / (yj - yi) + xi:
                        inside = not inside
                    j = i
                if inside:
                    canvas[y][x] = ink
    elif label == "附件":
        _fill(canvas, ink, lambda x, y: _in_round_rect(x, y, size * 0.30, size * 0.06, size * 0.28, size * 0.58, size * 0.10))
        _fill(canvas, ink, lambda x, y: _in_round_rect(x, y, size * 0.16, size * 0.52, size * 0.68, size * 0.18, size * 0.06))
    else:
        for ox, oy in ((0.30, 0.30), (0.70, 0.30), (0.30, 0.70), (0.70, 0.70)):
            _fill(canvas, ink, _disc(size * ox, size * oy, size * 0.12))
    return _encode_png(canvas)


def app_badge_png(name, size=24):
    """Small two-tone badge when an application has no displayable icon.

    Corners stay transparent and a white mark sits on the color, so a missing
    icon is not an empty gap or a solid square.
    """
    size = max(16, min(48, int(size or 24)))
    canvas = _blank(size)
    digest = hashlib.sha1((" ".join(str(name or "应用").split()) or "应用").encode("utf-8")).digest()
    color = (48 + digest[0] % 160, 56 + digest[1] % 150, 64 + digest[2] % 150, 255)
    _fill(canvas, color, lambda x, y: _in_round_rect(x, y, 1, 1, size - 2, size - 2, max(4, size // 5)))
    white = (255, 255, 255, 255)
    letter = (" ".join(str(name or "").split())[:1] or "?").upper()
    bits = {
        "A": ("01110", "10001", "10001", "11111", "10001", "10001", "10001"),
        "B": ("11110", "10001", "11110", "10001", "10001", "10001", "11110"),
        "C": ("01111", "10000", "10000", "10000", "10000", "10000", "01111"),
        "D": ("11110", "10001", "10001", "10001", "10001", "10001", "11110"),
        "E": ("11111", "10000", "11110", "10000", "10000", "10000", "11111"),
        "F": ("11111", "10000", "11110", "10000", "10000", "10000", "10000"),
        "G": ("01111", "10000", "10000", "10111", "10001", "10001", "01111"),
        "H": ("10001", "10001", "11111", "10001", "10001", "10001", "10001"),
        "I": ("11111", "00100", "00100", "00100", "00100", "00100", "11111"),
        "L": ("10000", "10000", "10000", "10000", "10000", "10000", "11111"),
        "M": ("10001", "11011", "10101", "10001", "10001", "10001", "10001"),
        "N": ("10001", "11001", "10101", "10011", "10001", "10001", "10001"),
        "O": ("01110", "10001", "10001", "10001", "10001", "10001", "01110"),
        "P": ("11110", "10001", "10001", "11110", "10000", "10000", "10000"),
        "R": ("11110", "10001", "10001", "11110", "10100", "10010", "10001"),
        "S": ("01111", "10000", "10000", "01110", "00001", "00001", "11110"),
        "T": ("11111", "00100", "00100", "00100", "00100", "00100", "00100"),
        "U": ("10001", "10001", "10001", "10001", "10001", "10001", "01110"),
        "W": ("10001", "10001", "10001", "10101", "10101", "11011", "10001"),
        "X": ("10001", "10001", "01010", "00100", "01010", "10001", "10001"),
        "Y": ("10001", "10001", "01010", "00100", "00100", "00100", "00100"),
    }.get(letter)
    if bits:
        scale = 2 if size >= 22 else 1
        x0 = (size - 5 * scale) // 2
        y0 = (size - 7 * scale) // 2
        for y, row in enumerate(bits):
            for x, bit in enumerate(row):
                if bit == "1":
                    _fill(canvas, white, lambda px, py, x0=x0 + x * scale, y0=y0 + y * scale, scale=scale: x0 <= px < x0 + scale and y0 <= py < y0 + scale)
    else:
        for index, (ox, oy) in enumerate(((0.32, 0.34), (0.68, 0.34), (0.50, 0.66))):
            if digest[3 + index] % 2 == 0 or index == 2:
                _fill(canvas, white, _disc(size * ox, size * oy, max(1.4, size * 0.08)))
    return _encode_png(canvas)


def _menu_icon_dir():
    """Where row icons are cached. /tmp in the container, else the process temp."""
    candidates = [Path("/tmp/maclaw-app-icons")]
    temp = os.environ.get("TEMP") or os.environ.get("TMP")
    if temp:
        candidates.append(Path(temp) / "maclaw-app-icons")
    for folder in candidates:
        try:
            folder.mkdir(parents=True, exist_ok=True)
            return folder
        except OSError:
            continue
    return Path(".")


def _png_has_ink(path, minimum=16):
    """False when a conversion wrote a blank image. Unknown PNGs are kept."""
    try:
        data = Path(path).read_bytes()
    except OSError:
        return False
    rows = _read_png(data)
    if not rows:
        return True
    ink = 0
    for row in rows:
        for pixel in row:
            if pixel[3] > 24:
                ink += 1
                if ink >= minimum:
                    return True
    return False


def _write_menu_png(dest, payload):
    dest = Path(dest)
    try:
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(payload)
    except OSError:
        return ""
    if dest.is_file() and dest.stat().st_size > 32:
        return str(dest)
    return ""


def _scaled_png(path, size, dest):
    """Fit a PNG into size. Pillow covers palette PNGs the raw reader skips."""
    fitted = _load_png(path, size)
    if fitted:
        return _write_menu_png(dest, _encode_png(fitted))
    try:
        from PIL import Image
    except ImportError:
        return ""
    try:
        image = Image.open(path).convert("RGBA")
        resample = Image.Resampling.LANCZOS if hasattr(Image, "Resampling") else Image.LANCZOS
        image.thumbnail((size, size), resample)
        canvas = Image.new("RGBA", (size, size), (0, 0, 0, 0))
        canvas.paste(image, ((size - image.size[0]) // 2, (size - image.size[1]) // 2))
        dest = Path(dest)
        dest.parent.mkdir(parents=True, exist_ok=True)
        canvas.save(str(dest), "PNG")
    except (OSError, ValueError):
        return ""
    if dest.is_file() and dest.stat().st_size > 32:
        return str(dest)
    return ""


def menu_shown_icon(icon, name, size=24):
    """PNG a submenu or search row can show. Never an empty path.

    A real PNG is scaled to the row. An SVG goes through rsvg-convert. A
    missing converter does not leave a solid square; the row gets a badge.
    """
    size = max(16, min(48, int(size or 24)))
    icon = str(icon or "")
    shown = rasterize_icon(icon, size, flat_fallback=False) if icon else ""
    if shown and os.path.splitext(shown)[1].lower() == ".png" and not _png_has_ink(shown):
        shown = ""
    if shown and os.path.splitext(shown)[1].lower() == ".png":
        digest = hashlib.sha1(("%s:%d" % (shown, size)).encode("utf-8")).hexdigest()[:16]
        scaled = _scaled_png(shown, size, _menu_icon_dir() / ("%s.png" % digest))
        if scaled:
            return scaled
    if shown and os.path.isfile(shown) and os.path.getsize(shown) > 32:
        return shown
    digest = hashlib.sha1(("badge:%s:%d" % (name, size)).encode("utf-8")).hexdigest()[:16]
    return _write_menu_png(_menu_icon_dir() / ("badge-%s.png" % digest), app_badge_png(name, size))


def menu_category_icon_file(label, folder, roots=None, size=MENU_ICON_SIZE):
    """One category PNG: ePapirus first, then a drawn color mark."""
    size = max(16, min(48, int(size or MENU_ICON_SIZE)))
    folder = Path(folder)
    icon_name = APP_MENU_CATEGORY_ICON.get(label, "applications-other")
    dest = folder / ("%s.png" % icon_name)
    found_png = resolve_app_icon(icon_name + ".png", roots, CATEGORY_ICON_THEMES)
    if found_png:
        scaled = _scaled_png(found_png, size, dest)
        if scaled and _png_has_ink(scaled):
            return scaled
    found = resolve_app_icon(icon_name + ".svg", roots, CATEGORY_ICON_THEMES) or resolve_app_icon(icon_name, roots, CATEGORY_ICON_THEMES)
    shown = rasterize_icon(found, size, dest, flat_fallback=False) if found else ""
    if shown and os.path.isfile(shown) and os.path.getsize(shown) > 32 and os.path.splitext(shown)[1].lower() == ".png" and _png_has_ink(shown):
        return shown
    if shown and os.path.splitext(shown)[1].lower() == ".xpm" and os.path.isfile(shown):
        return shown
    return _write_menu_png(dest, category_glyph_png(label, size))


def menu_category_icon_text(folder, roots=None, size=MENU_ICON_SIZE):
    """label, png path. One line per category, including empty ones."""
    lines = []
    for label, _icon in APP_MENU_CATEGORY_ICONS:
        path = menu_category_icon_file(label, folder, roots, size)
        if path:
            lines.append("%s\x1f%s" % (label, path))
    return "\n".join(lines) + ("\n" if lines else "")


def start_menu_rows_text(rows):
    """One application per line: name, icon, desktop id, category."""
    lines = []
    for item in rows or ():
        name, icon, desktop_id = item[0], item[1], item[2]
        category = item[4] if len(item) > 4 else "其他"
        safe_name = " ".join(str(name or "应用").split()) or "应用"
        shown = menu_shown_icon(icon, safe_name, 24)
        if "/" in str(desktop_id) or not str(desktop_id).endswith(".desktop"):
            continue
        if category not in {label for label, _main, _extra in APP_MENU_CATEGORIES}:
            category = "其他"
        lines.append("%s\x1f%s\x1f%s\x1f%s" % (safe_name, shown, desktop_id, category))
    # The menu groups rows in the order they first appear, so the 常用 copies
    # come first and 常用 is the first category in the column.
    frequent = []
    for item in app_menu_frequent(rows):
        line = next((l for l in lines if l.split("\x1f")[2] == item[2]), None)
        if line is not None:
            frequent.append("\x1f".join(line.split("\x1f")[:3] + ["常用"]))
    lines = frequent + lines
    return "\n".join(lines) + "\n"


def start_menu_layout_text(layout):
    layout = dict(layout)
    layout.setdefault("dock", DOCK_RESERVE_PX)
    return "\n".join("%s=%d" % (key, int(layout[key])) for key in (
        "x", "y", "width", "height", "row_h", "screen_w", "screen_h", "dock",
    )) + "\n"


def start_menu_dock_anchor():
    """Measured left edge of the centered dock, else an estimate."""
    screen_w, screen_h = app_grid_screen_size()
    dock_x, dock_w = -1, 0
    try:
        text = subprocess.run(
            ["xdotool", "search", "--class", "plank"],
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=2, check=False,
            text=True,
        ).stdout
        for line in text.split():
            geo = subprocess.run(
                ["xdotool", "getwindowgeometry", "--shell", line],
                stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=2, check=False,
                text=True,
            ).stdout
            values = {}
            for part in geo.splitlines():
                if "=" in part:
                    key, value = part.split("=", 1)
                    if value.strip().lstrip("-").isdigit():
                        values[key.strip()] = int(value.strip())
            if values.get("WIDTH", 0) > 80 and values.get("Y", 0) > screen_h // 2:
                dock_x, dock_w = values.get("X", -1), values.get("WIDTH", 0)
                break
    except (OSError, subprocess.TimeoutExpired):
        dock_x, dock_w = -1, 0
    return app_menu_anchor(screen_w, screen_h, dock_w, dock_x) + (screen_w, screen_h)


def start_menu_show(rows):
    """Open the cascade above the dock icon. Returns (action, value)."""
    anchor_x, anchor_y, screen_w, screen_h = start_menu_dock_anchor()
    groups = app_menu_groups(rows)
    box = app_menu_panel_box(max(1, len(groups)), screen_w, screen_h, anchor_x, anchor_y)
    box["screen_w"] = screen_w
    box["screen_h"] = screen_h
    folder = Path("/tmp/maclaw-start-menu-%d" % os.getpid())
    try:
        folder.mkdir(parents=True, exist_ok=True)
        rows_path = folder / "rows.txt"
        layout_path = folder / "layout.txt"
        icons_path = folder / "icons.txt"
        out_path = folder / "choice.txt"
        rows_path.write_text(start_menu_rows_text(rows), encoding="utf-8")
        layout_path.write_text(start_menu_layout_text(box), encoding="utf-8")
        icons_path.write_text(menu_category_icon_text(folder / "icons"), encoding="utf-8")
        script = folder / "menu.py"
        script.write_text(start_menu_script(), encoding="utf-8")
        env = os.environ.copy()
        env.setdefault("DISPLAY", ":20")
        subprocess.run(
            [sys.executable, str(script), str(rows_path), str(layout_path), str(out_path), str(icons_path)],
            env=env, timeout=180, check=False,
        )
        text = out_path.read_text(encoding="utf-8") if out_path.is_file() else "close\t"
    except (OSError, subprocess.TimeoutExpired):
        return ("close", "")
    finally:
        shutil.rmtree(folder, ignore_errors=True)
    action, _, value = text.strip().partition("\t")
    value = value.strip()
    known = {item[2] for item in rows}
    if action != "launch" or value not in known or "/" in value or "\n" in value:
        return ("close", "")
    return ("launch", value)


def dock_start_menu():
    """Leftmost dock item: layered start menu just above that icon.

    Categories come from the desktop Categories field. Hover or click opens
    the applications in that category, with a small icon and the full name.
    Search lists matches directly. Does not open an icon grid, start
    xfce4-panel or xfdesktop, or put icons on the wallpaper.
    """
    os.environ.setdefault("DISPLAY", ":20")
    ensure_dock_icons()
    fallback = APPS_ICON if os.path.isfile(APPS_ICON) else ""
    rows = app_menu_rows(icon_fallback=fallback)
    action, value = start_menu_show(rows)
    if action != "launch":
        return 0
    match = next((item for item in rows if item[2] == value), None)
    if match is None:
        return 0
    launch_desktop_app(match[2], match[3])
    return 0


def dock_window_switcher():
    """Pinned dock item: list open windows, then switch, minimize or close one.

    Uses the same polite close as ctl (wmctrl -c, else Alt+F4). It does not
    start xfce4-panel, and it does not rewrite window_list or the AT-SPI tree.
    """
    os.environ.setdefault("DISPLAY", ":20")
    try:
        ids, active = ctl_client_windows()
        windows = [ctl_window_info(wid, active) for wid in ids]
    except OSError:
        windows = []
    rows = dock_window_rows(windows)
    if shutil.which("zenity") is None:
        print("zenity is not installed", file=sys.stderr)
        return 1
    env = os.environ.copy()
    env["NO_AT_BRIDGE"] = "1"
    try:
        picked = subprocess.run(dock_window_menu(rows), env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=120)
    except (OSError, subprocess.TimeoutExpired):
        return 1
    if not rows or picked.returncode != 0:
        return 0
    chosen_lines = [line.strip() for line in picked.stdout.decode("utf-8", "replace").splitlines() if line.strip()]
    wid = chosen_lines[-1] if chosen_lines else ""
    if not wid:
        return 0
    try:
        chosen = subprocess.run(dock_window_action_menu(), env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=120)
    except (OSError, subprocess.TimeoutExpired):
        return 1
    action = dock_window_choice(chosen.returncode, chosen.stdout.decode("utf-8", "replace"), chosen.stderr.decode("utf-8", "replace"))
    if not action:
        return 0
    dock_window_apply(wid, action)
    return 0


def ctl_find_window(request):
    raw = str(request.get("id") or "").strip()
    ids, active = ctl_client_windows()
    if raw:
        try:
            wid = int(raw, 16) if raw.lower().startswith("0x") else int(raw)
        except ValueError:
            raise LookupError("window id %r is invalid" % raw)
        if wid not in ids:
            raise LookupError("window %s is not open" % raw)
        return wid
    title = str(request.get("title") or "").strip().lower()
    if not title:
        if active:
            return active
        raise LookupError("give a window id or title")
    for wid in reversed(ids):
        info = ctl_window_info(wid, active)
        if title in info["title"].lower() or title == info["class"].lower():
            return wid
    raise LookupError("no window matches %r" % request.get("title"))


def ctl_maximize_by_key(wid):
    """Old/state containers may lack wmctrl. xfwm4's maximize toggle
    (alt+F10) sets the real _NET_WM_STATE, so the window reports
    maximized=true, unlike moving and resizing it to the work area."""
    if not ctl_wm_is_xfwm():
        return False
    _, active = ctl_client_windows()
    if ctl_window_info(wid, active)["maximized"]:
        return True
    ctl_run(["xdotool", "windowactivate", "--sync", str(wid)], timeout=3)
    ctl_run(["xdotool", "key", "--clearmodifiers", "alt+F10"], timeout=3)
    for _ in range(10):
        time.sleep(0.1)
        _, active = ctl_client_windows()
        if ctl_window_info(wid, active)["maximized"]:
            return True
    return False


def ctl_wm_is_xfwm():
    code, out, _ = ctl_run(["pgrep", "-x", "xfwm4"], timeout=3)
    return code == 0 and bool(out.strip())


def ctl_window(request):
    op = str(request.get("do") or "").strip()
    wid = ctl_find_window(request)
    wm = shutil.which("wmctrl") is not None
    hexid = "0x%08x" % wid
    steps = []
    if op in ("activate", "focus"):
        steps = [["xdotool", "windowactivate", "--sync", str(wid)]]
    elif op == "minimize":
        steps = [["xdotool", "windowminimize", str(wid)]]
    elif op in ("maximize", "restore"):
        action = "add" if op == "maximize" else "remove"
        if wm:
            steps = [["wmctrl", "-i", "-r", hexid, "-b", action + ",maximized_vert,maximized_horz"]]
            if op == "restore":
                steps.append(["wmctrl", "-i", "-a", hexid])
        elif op == "restore":
            steps = [["xdotool", "windowmap", str(wid)], ["xdotool", "windowactivate", str(wid)]]
        elif ctl_maximize_by_key(wid):
            steps = []
        else:
            # Without wmctrl: fill the work area, still stopping above the dock.
            code, out, _ = ctl_run(["xprop", "-root", "_NET_WORKAREA"], timeout=3)
            nums = [int(n) for n in re.findall(r"\d+", out.decode().split("=", 1)[-1])][:4] if code == 0 else []
            if len(nums) < 4:
                nums = [0, 0] + ctl_screen_size()
            nums = dock_work_area(nums, ctl_screen_size())
            steps = [["xdotool", "windowactivate", str(wid)], ["xdotool", "windowmove", str(wid), str(nums[0]), str(nums[1])],
                     ["xdotool", "windowsize", str(wid), str(nums[2]), str(nums[3])]]
    elif op in ("move", "resize", "move_resize"):
        if op in ("move", "move_resize"):
            steps.append(["xdotool", "windowmove", str(wid), str(int(request.get("x", 0))), str(int(request.get("y", 0)))])
        if op in ("resize", "move_resize"):
            w, h = int(request.get("width", 0)), int(request.get("height", 0))
            if w < 50 or h < 50:
                return {"ok": False, "error": "width and height must be at least 50"}
            if wm:
                ctl_run(["wmctrl", "-i", "-r", hexid, "-b", "remove,maximized_vert,maximized_horz"])
            steps.append(["xdotool", "windowsize", str(wid), str(w), str(h)])
    elif op == "close":
        # A polite close (WM_DELETE_WINDOW): the program may still ask to
        # save. xdotool windowclose destroys the window and loses the work.
        if wm:
            steps = [["wmctrl", "-i", "-c", hexid]]
        else:
            steps = [["xdotool", "windowactivate", "--sync", str(wid)], ["xdotool", "key", "--clearmodifiers", "alt+F4"]]
    else:
        return {"ok": False, "error": "window action must be activate, maximize, minimize, restore, move, resize, move_resize, or close"}
    for argv in steps:
        code, _, err = ctl_run(argv)
        if code != 0:
            return {"ok": False, "error": "%s failed: %s" % (argv[0], err.decode("utf-8", "replace").strip()[:200])}
    time.sleep(0.5 if op == "close" else 0.2)
    ids, active = ctl_client_windows()
    window = ctl_window_info(wid, active) if wid in ids else {"id": hexid, "closed": True}
    if op == "close" and wid in ids:
        window["note"] = "still open: the program may be asking to save; answer its dialog"
    method = "wmctrl" if wm and steps and steps[0][0] == "wmctrl" else ("xfwm-key" if op == "maximize" and not steps else "xdotool")
    if op == "maximize" and not window.get("closed") and not window.get("maximized"):
        # Filled the work area by move+resize: say so instead of a bare
        # maximized=false that reads like a failure.
        window["filled_work_area"] = True
    return {"ok": True, "do": op, "window": window, "method": method}


def dock_work_area(nums, screen):
    """Shrink a full-screen work area so a fill stops above the dock.

    A work area that already ends at or above the reserve is returned as it
    is, so the xfwm4 margin and this fallback are not applied twice.
    """
    try:
        nums = [int(n) for n in list(nums)[:4]]
        height = int(screen[1])
    except (TypeError, ValueError, IndexError):
        return list(nums) if nums is not None else []
    if len(nums) < 4 or height <= 0:
        return nums
    if nums[1] + nums[3] > height - DOCK_RESERVE_PX:
        nums[3] = max(50, height - nums[1] - DOCK_RESERVE_PX)
    return nums


def ctl_screen_size():
    code, out, _ = ctl_run(["xdotool", "getdisplaygeometry"], timeout=3)
    try:
        w, h = out.decode().split()[:2]
        return [int(w), int(h)]
    except ValueError:
        return [0, 0]


def ctl_screen(request):
    w, h = ctl_screen_size()
    code, out, _ = ctl_run(["xdotool", "getmouselocation", "--shell"], timeout=3)
    pos = dict(line.split("=", 1) for line in out.decode().splitlines() if "=" in line)
    # This supervisor only runs inside the Linux desktop container. A tablet
    # or phone is answered by desktopd over adb and never reaches here.
    orient = "landscape" if w > h and h > 0 else "portrait"
    return {"ok": True, "width": w, "height": h, "scale": 1.0, "display": os.environ.get("DISPLAY", ""),
            "cursor": [int(pos.get("X", 0)), int(pos.get("Y", 0))] if pos else None,
            "desktop_type": "", "device": "linux", "device_name": "Linux 电脑桌面",
            "orientation": orient, "orientation_name": "横屏" if orient == "landscape" else "竖屏"}


def ctl_screen_hash():
    code, out, _ = ctl_run(["sh", "-c", "import -window root -resize 160x100! -colorspace gray gray:- 2>/dev/null"], timeout=10)
    return out if code == 0 else b""


def ctl_wait(request):
    timeout = max(0.1, min(float(request.get("timeout") or 10), CTL_WAIT_MAX))
    what = str(request.get("for") or "change")
    deadline = time.time() + timeout
    if what == "window":
        title = str(request.get("title") or "").strip().lower()
        if not title:
            return {"ok": False, "error": "title is required"}
        gone = bool(request.get("gone"))
        while True:
            ids, active = ctl_client_windows()
            match = None
            for wid in ids:
                info = ctl_window_info(wid, active)
                if title in info["title"].lower() or title == info["class"].lower():
                    match = info
                    break
            if (match is None) == gone:
                return {"ok": True, "found": not gone, "window": match, "waited": round(timeout - (deadline - time.time()), 2)}
            if time.time() >= deadline:
                return {"ok": False, "timeout": True, "error": "window %r did not %s within %.1fs" % (request.get("title"), "close" if gone else "appear", timeout)}
            time.sleep(0.3)
    if what != "change":
        return {"ok": False, "error": "wait for must be change or window"}
    threshold = max(0.0001, min(float(request.get("threshold") or 0.005), 1.0))
    first = ctl_screen_hash()
    if not first:
        return {"ok": False, "error": "cannot read the screen"}
    while time.time() < deadline:
        time.sleep(0.4)
        now = ctl_screen_hash()
        if len(now) == len(first):
            changed = sum(1 for a, b in zip(first, now) if abs(a - b) > 24) / float(len(first))
            if changed >= threshold:
                return {"ok": True, "changed": round(changed, 4), "waited": round(timeout - (deadline - time.time()), 2)}
    return {"ok": False, "timeout": True, "error": "the screen did not change within %.1fs" % timeout}


def ctl_status(request):
    """Whether a person has the desktop open in noVNC right now."""
    viewers = 0
    for table in ("/proc/net/tcp", "/proc/net/tcp6"):
        try:
            lines = Path(table).read_text().splitlines()[1:]
        except OSError:
            continue
        for line in lines:
            parts = line.split()
            if len(parts) > 3 and parts[3] == "01" and int(parts[1].rsplit(":", 1)[1], 16) == VNC_GATE_PORT:
                viewers += 1
    return {"ok": True, "viewers": viewers, "screen": ctl_screen_size()}


# Demonstrate-and-narrate recording (MACLAW_DEMO_SKILL). While a recording is
# open for a bot key, the person's H.264 viewer input is appended to
# demo_input.jsonl. Printable keys are stored only as "char": the text a person
# types (passwords included) is never written. Narration carries the values.
DEMO_INPUT_MAX_EVENTS = 20000
DEMO_CHAR_CODE_RE = re.compile(r"^(Key[A-Z]|Digit[0-9]|Numpad[0-9]|Space|Minus|Equal|Bracket(Left|Right)|Backslash|Semicolon|Quote|Backquote|Comma|Period|Slash|NumpadDecimal|NumpadAdd|NumpadSubtract|NumpadMultiply|NumpadDivide)$")


def demo_input_paths(key):
    return ROOT / key / "demo_input.on", ROOT / key / "demo_input.jsonl"


def demo_input_note(key, events):
    marker, log = demo_input_paths(key)
    if not marker.exists():
        return
    now = time.time()
    lines = []
    for event in events:
        if not isinstance(event, dict):
            continue
        kind = event.get("t")
        rec = None
        if kind in ("down", "up"):
            rec = {"t": kind, "b": event.get("b"), "x": event.get("x"), "y": event.get("y")}
        elif kind == "wheel":
            rec = {"t": "wheel", "dx": event.get("dx"), "dy": event.get("dy")}
        elif kind == "key" and event.get("down"):
            code = str(event.get("code") or "")
            rec = {"t": "key", "code": "char" if DEMO_CHAR_CODE_RE.match(code) else code[:32]}
        if rec is not None:
            rec["at"] = now
            lines.append(json.dumps(rec, separators=(",", ":")))
    if not lines:
        return
    try:
        if log.exists() and log.stat().st_size > DEMO_INPUT_MAX_EVENTS * 80:
            return
        with open(log, "a", encoding="utf-8") as fh:
            fh.write("\n".join(lines) + "\n")
    except OSError:
        pass


def ctl_demo_input_begin(request):
    key = ctl_bot_key(request)
    marker, log = demo_input_paths(key)
    marker.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    try:
        log.unlink()
    except OSError:
        pass
    marker.write_text(str(time.time()), encoding="utf-8")
    return {"ok": True}


def ctl_demo_input_end(request):
    key = ctl_bot_key(request)
    marker, log = demo_input_paths(key)
    events = []
    try:
        marker.unlink()
    except OSError:
        pass
    try:
        for line in log.read_text(encoding="utf-8").splitlines()[:DEMO_INPUT_MAX_EVENTS]:
            try:
                events.append(json.loads(line))
            except ValueError:
                continue
        log.unlink()
    except OSError:
        pass
    return {"ok": True, "events": events}


CTL_OPS = {
    "clipboard_get": ctl_clipboard_get,
    "clipboard_set": ctl_clipboard_set,
    "windows": ctl_windows,
    "window": ctl_window,
    "screen": ctl_screen,
    "wait": ctl_wait,
    "status": ctl_status,
    "bot_state": ctl_bot_state,
    "takeover_begin": ctl_takeover_begin,
    "takeover_end": ctl_takeover_end,
    "demo_input_begin": ctl_demo_input_begin,
    "demo_input_end": ctl_demo_input_end,
}


def run_ctl(raw):
    try:
        request = json.loads(base64.b64decode(raw.encode("ascii"), validate=True).decode("utf-8"))
        if not isinstance(request, dict):
            raise ValueError("request is not an object")
    except (ValueError, UnicodeError) as exc:
        print(json.dumps({"ok": False, "error": "bad request: %s" % exc}))
        return 2
    op = str(request.get("op") or "")
    if op in ("a11y_probe", "a11y_act"):
        request["op"] = "act" if op == "a11y_act" else "probe"
        return run_a11y(base64.b64encode(json.dumps(request).encode()).decode())
    handler = CTL_OPS.get(op)
    if handler is None:
        print(json.dumps({"ok": False, "error": "unknown op %r" % op}))
        return 2
    a11y_prepare_env(a11y_display())
    try:
        result = handler(request)
    except (LookupError, ValueError, TypeError) as exc:
        result = {"ok": False, "error": str(exc)}
    print(json.dumps(result, ensure_ascii=False, separators=(",", ":")))
    return 0 if result.get("ok") else 1


# ---------------------------------------------------------------------------
# Live login sync: log in once, every screen of this user has it.
#
# Each screen runs its own Chromium on its own working copy of the owner's
# master profile. Copying happens only when a screen's Chrome starts or exits,
# so a login made on one screen did not reach a screen whose Chrome was
# already running. One loginsync process per container reads every running
# screen's cookies over that screen's browser CDP target and writes changes
# into the other screens with Storage.setCookies. Nothing is restarted.
#
# - State T: cookie key (name, domain, path, partitionKey) -> cookie or a
#   tombstone, with the time the change was seen. Last write wins per key.
# - Anti-echo: after writing into a screen, that screen's snapshot is set to
#   what was written, so the next read does not report it as a new change.
# - Deletions propagate (logout). A Chrome whose pid changed is a new
#   process: its cookies are not compared with the old snapshot; T is written
#   into it instead. A screen that loses most cookies of a site in one read
#   must show the same loss on the next read before it counts.
# - T is kept in login-state.json (encrypted with a per-container key) so a
#   new screen gets T written in before it is handed over.
# - Mode file /desktops/<user>/login-sync: "shared" (default), "isolated"
#   (bot screens are left out; only the owner's screen is tracked), "off".
# ---------------------------------------------------------------------------

LOGINSYNC_FAST_SECONDS = 1.0
LOGINSYNC_SLOW_SECONDS = 3.0
LOGINSYNC_IDLE_SECONDS = 5.0
LOGINSYNC_FAST_WINDOW = 30.0
LOGINSYNC_IDLE_AFTER = 300.0
LOGINSYNC_TOMBSTONE_SECONDS = 7 * 24 * 3600
# Mass-loss guard (owner screen): a site that loses at least half of its
# cookies (2 or more), or 2 or more login-like cookies at once, or 3 or
# more sites losing cookies in the same read, is held for
# LOGINSYNC_HOLD_SECONDS before it counts as a logout. The old guard (4+
# cookies) let CSDN's 3-cookie site-side clear through (10-27 08:29).
LOGINSYNC_MASS_MIN = 2
LOGINSYNC_MASS_FRACTION = 0.5
LOGINSYNC_AUTH_MIN = 2
LOGINSYNC_MASS_SITES = 3
LOGINSYNC_HOLD_SECONDS = 30.0
# A screen that lost a site's cookies is given T back at most this often,
# so a site that clears them on every load does not loop with the sync.
LOGINSYNC_RESTORE_SECONDS = 600.0
LOGINSYNC_AUTH_RE = re.compile(r"(?i)token|sess|auth|login|passport|ticket|sid|jct|uid|user|account|csrf|credential")
# Login pages: a site often clears its own login cookies when one of these
# loads (a stale passport tab on a bot screen logged CSDN out everywhere).
LOGINSYNC_LOGIN_URL_RE = re.compile(
    r"(?i)^https?://(?:[^/?#]*[.\-])?(?:passport|login|signin|sso|account|accounts|auth)[.\-][^/?#]*(?:[/?#]|$)"
    r"|^https?://[^/?#]+/(?:[^?#]*/)?(?:login|signin|sign-in|sign_in|logon|passport|sso|oauth2?|authorize)(?:[/?#.]|$)")
LOGINSYNC_COOKIE_FIELDS = ("value", "domain", "path", "secure", "httpOnly", "sameSite", "expires", "partitionKey", "session")


def loginsync_cookie_key(cookie):
    part = cookie.get("partitionKey")
    if part is not None and not isinstance(part, str):
        part = json.dumps(part, sort_keys=True)
    return "\t".join([str(cookie.get("name") or ""), str(cookie.get("domain") or ""), str(cookie.get("path") or "/"), part or ""])


def loginsync_norm(cookie):
    """The fields that make two cookies the same login. Expiry in whole seconds."""
    out = {"name": cookie.get("name") or ""}
    for field in LOGINSYNC_COOKIE_FIELDS:
        if field in cookie and cookie.get(field) is not None:
            out[field] = cookie.get(field)
    expires = out.get("expires")
    if isinstance(expires, (int, float)):
        if expires <= 0 or out.get("session"):
            out.pop("expires", None)
            out["session"] = True
        else:
            out["expires"] = int(expires)
    out.setdefault("path", "/")
    return out


def loginsync_snapshot(cookies, now):
    snap = {}
    for cookie in cookies or []:
        if not isinstance(cookie, dict) or not cookie.get("name") and not cookie.get("domain"):
            continue
        norm = loginsync_norm(cookie)
        expires = norm.get("expires")
        if isinstance(expires, int) and expires <= now:
            continue
        snap[loginsync_cookie_key(cookie)] = norm
    return snap


def loginsync_site(key):
    domain = key.split("\t")[1].lstrip(".")
    return loginsync_host_site(domain)


def loginsync_host_site(host):
    parts = str(host or "").lower().split(".")
    return ".".join(parts[-2:]) if len(parts) >= 2 else ".".join(parts)


def loginsync_login_sites(urls):
    """Sites with a login page open among these tab URLs."""
    out = set()
    for url in urls or []:
        url = str(url or "")
        if LOGINSYNC_LOGIN_URL_RE.search(url):
            out.add(loginsync_host_site(urlsplit(url).hostname or ""))
    return out


def loginsync_set_param(cookie):
    """Storage.setCookies parameter. A host-only cookie (no leading dot) is set by url."""
    param = {"name": cookie["name"], "value": cookie.get("value", ""), "path": cookie.get("path") or "/"}
    domain = cookie.get("domain") or ""
    if domain.startswith("."):
        param["domain"] = domain
    else:
        scheme = "https" if cookie.get("secure") else "http"
        param["url"] = "%s://%s%s" % (scheme, domain, param["path"])
    for field in ("secure", "httpOnly"):
        if cookie.get(field):
            param[field] = True
    if cookie.get("sameSite") in ("Strict", "Lax", "None"):
        param["sameSite"] = cookie["sameSite"]
    if isinstance(cookie.get("expires"), int) and not cookie.get("session"):
        param["expires"] = cookie["expires"]
    part = cookie.get("partitionKey")
    if part:
        param["partitionKey"] = json.loads(part) if isinstance(part, str) and part.startswith("{") else part
    return param


def loginsync_delete_param(key, old):
    """Deleting through the browser target: the same cookie, expired."""
    name, domain, path, part = key.split("\t")
    cookie = dict(old or {})
    cookie.update({"name": name, "domain": domain, "path": path or "/", "value": "", "session": False, "expires": 1})
    if part:
        cookie["partitionKey"] = part
    return loginsync_set_param(cookie)


class LoginSync:
    """Merge engine. Screen I/O is passed in, so tests can drive it.

    read(screen) -> list of CDP cookies, or None when the screen cannot be read.
    write(screen, params) -> True when Storage.setCookies took them.
    """

    def __init__(self, read, write, now=time.time, state=None, context=None):
        self.read = read
        self.write = write
        self.now = now
        # context(screen) -> {"owner": bool, "tabs": [url, ...]} or None (an
        # owner screen with no known tabs).
        self.context = context or (lambda _s: None)
        state = state if isinstance(state, dict) else {}
        self.cookies = dict(state.get("cookies") or {})  # key -> {"c": cookie|None, "t": ts}
        self.version = int(state.get("version") or 0)
        self.seen = {str(k): int(v) for k, v in (state.get("seen") or {}).items()}
        self.snaps = {}  # screen -> snapshot dict
        self.pids = {}  # screen -> pid at last snapshot
        self.suspect = {}  # screen -> {key: first seen gone} for held mass losses
        self.cleared = {}  # screen -> set of keys a site cleared while its login page was open
        self.restored = {}  # (screen, key) -> when T was last given back
        self.holds = []  # (screen, site, reason, count) of the last tick, for the log
        self.diverged = set()  # screens holding cookies T does not have
        self.last_change = 0.0

    def state(self):
        now = self.now()
        live = {k: v for k, v in self.cookies.items() if v.get("c") is not None or now - v.get("t", 0) < LOGINSYNC_TOMBSTONE_SECONDS}
        return {"version": self.version, "cookies": live, "seen": dict(self.seen), "updated": now}

    def truth(self):
        now = self.now()
        out = {}
        for key, item in self.cookies.items():
            cookie = item.get("c")
            if cookie is None:
                continue
            expires = cookie.get("expires")
            if isinstance(expires, int) and expires <= now:
                continue
            out[key] = cookie
        return out

    def _apply(self, key, cookie, ts):
        current = self.cookies.get(key)
        if current is not None and current.get("t", 0) > ts:
            return False
        if current is not None and current.get("c") == cookie:
            return False
        self.cookies[key] = {"c": cookie, "t": ts}
        return True

    def _changes(self, screen, snap):
        """What this screen changed since its last snapshot, after the guards.

        Returns (ups, dels, held, restore): held keys keep their old value in
        the snapshot (nothing is pushed for them); restore keys are dropped
        from it so the next push gives the screen T back.

        A lost cookie is a logout only when the person did it: on the owner's
        screen, with no login page of that site open, and (for a mass loss)
        still gone after LOGINSYNC_HOLD_SECONDS. A site clearing its cookies
        because its login page loaded, or a bot screen losing them, is not a
        logout of every screen.
        """
        now = self.now()
        ctx = self.context(screen) or {}
        owner = ctx.get("owner", True)
        login_sites = loginsync_login_sites(ctx.get("tabs"))
        old = self.snaps.get(screen) or {}
        ups = {k: v for k, v in snap.items() if old.get(k) != v}
        gone = [k for k in old if k not in snap]
        by_site = {}
        for k in old:
            by_site.setdefault(loginsync_site(k), []).append(k)
        lost = {}
        for k in gone:
            lost.setdefault(loginsync_site(k), []).append(k)
        waiting = self.suspect.get(screen) or {}
        cleared = self.cleared.setdefault(screen, set())
        cleared.difference_update(k for k in list(cleared) if k in snap)
        held, restore, dels, keep_wait = set(), set(), [], {}
        self.holds = [h for h in self.holds if h[0] != screen]
        many_sites = len(lost) >= LOGINSYNC_MASS_SITES
        for site, keys in lost.items():
            if site in login_sites:
                cleared.update(keys)
                held.update(keys)
                self.holds.append((screen, site, "login_page", len(keys)))
                continue
            back = [k for k in keys if k in cleared or not owner]
            if back:
                for k in back:
                    cleared.discard(k)
                    if now - self.restored.get((screen, k), 0) >= LOGINSYNC_RESTORE_SECONDS:
                        self.restored[(screen, k)] = now
                        restore.add(k)
                    else:
                        held.add(k)
                self.holds.append((screen, site, "bot_screen" if not owner else "site_cleared", len(back)))
                keys = [k for k in keys if k not in back]
                if not keys:
                    continue
            total = len(by_site.get(site) or [])
            auth = sum(1 for k in keys if LOGINSYNC_AUTH_RE.search(k.split("\t")[0]))
            mass = many_sites or (len(keys) >= LOGINSYNC_MASS_MIN and len(keys) >= total * LOGINSYNC_MASS_FRACTION) or auth >= LOGINSYNC_AUTH_MIN
            if not mass:
                dels.extend(keys)
                continue
            for k in keys:
                first = waiting.get(k, now)
                if now - first >= LOGINSYNC_HOLD_SECONDS:
                    dels.append(k)
                else:
                    keep_wait[k] = first
                    held.add(k)
            if any(k in keep_wait for k in keys):
                self.holds.append((screen, site, "mass_loss", len(keys)))
        self.suspect[screen] = keep_wait
        return ups, dels, held, restore

    def tick(self, screens):
        """screens: {screen_id: pid}. Returns the number of keys that changed in T."""
        now = self.now()
        changed = 0
        fresh = []
        for screen, pid in screens.items():
            cookies = self.read(screen)
            if cookies is None:
                continue
            snap = loginsync_snapshot(cookies, now)
            if screen not in self.snaps or self.pids.get(screen) != pid:
                # New Chrome (new screen, restart or crash). Its cookies are
                # additions only; missing ones are not a logout.
                self.pids[screen] = pid
                self.suspect.pop(screen, None)
                for key, cookie in snap.items():
                    if key not in self.cookies:
                        changed += self._apply(key, cookie, now)
                self.snaps[screen] = snap
                fresh.append(screen)
                continue
            ups, dels, held, _restore = self._changes(screen, snap)
            for key, cookie in ups.items():
                changed += self._apply(key, cookie, now)
            for key in dels:
                changed += self._apply(key, None, now)
            keep = dict(snap)
            for key in held:
                keep[key] = self.snaps[screen][key]
            # restore keys are left out of the snapshot: the push below
            # writes T's cookie back into this screen.
            self.snaps[screen] = keep
            if held:
                self.diverged.add(screen)
            else:
                self.diverged.discard(screen)
        for screen in list(self.snaps):
            if screen not in screens:
                self.snaps.pop(screen, None)
                self.pids.pop(screen, None)
                self.suspect.pop(screen, None)
                self.cleared.pop(screen, None)
        if changed:
            self.version += 1
            self.last_change = now
        truth = self.truth()
        for screen in screens:
            if screen not in self.snaps:
                continue
            self.push(screen, truth, full=screen in fresh)
        return changed

    def push(self, screen, truth=None, full=False):
        """Write T into one screen: what differs from its snapshot, plus deletions."""
        truth = self.truth() if truth is None else truth
        snap = self.snaps.get(screen) or {}
        params = []
        expect = dict(snap)
        for key, cookie in truth.items():
            if snap.get(key) != cookie:
                params.append(loginsync_set_param(cookie))
                expect[key] = cookie
        for key, item in self.cookies.items():
            if item.get("c") is None and key in snap:
                params.append(loginsync_delete_param(key, snap.get(key)))
                expect.pop(key, None)
        if params:
            if not self.write(screen, params):
                return False
            self.snaps[screen] = expect
        # A screen that is missing cookies T keeps (held) must not write its
        # profile back into the master when its Chrome exits.
        self.seen[str(screen)] = -1 if screen in self.diverged else self.version
        return True


def loginsync_mode(user):
    try:
        text = (ROOT / user / "login-sync").read_text(encoding="utf-8").strip().lower()
    except OSError:
        text = ""
    return text if text in ("shared", "isolated", "off") else "shared"


def loginsync_state_path(user):
    return ROOT / user / "login-state.json"


def _loginsync_secret(user):
    path = ROOT / user / ".login-state.key"
    try:
        data = path.read_bytes()
        if len(data) == 32:
            return data
    except OSError:
        pass
    data = os.urandom(32)
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    tmp = path.with_suffix(".tmp")
    fd = os.open(str(tmp), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "wb") as fh:
        fh.write(data)
    os.replace(str(tmp), str(path))
    return data


def _loginsync_stream(key, nonce, length):
    out = bytearray()
    counter = 0
    while len(out) < length:
        out.extend(hmac.new(key, b"ks" + nonce + struct.pack(">Q", counter), hashlib.sha256).digest())
        counter += 1
    return bytes(out[:length])


def loginsync_seal(user, payload):
    """Encrypt-then-MAC with stdlib only (HMAC-SHA256 keystream + HMAC tag)."""
    secret = _loginsync_secret(user)
    enc = hmac.new(secret, b"enc", hashlib.sha256).digest()
    mac = hmac.new(secret, b"mac", hashlib.sha256).digest()
    nonce = os.urandom(16)
    plain = json.dumps(payload, sort_keys=True).encode("utf-8")
    body = bytes(a ^ b for a, b in zip(plain, _loginsync_stream(enc, nonce, len(plain))))
    tag = hmac.new(mac, nonce + body, hashlib.sha256).digest()
    return json.dumps({"v": 1, "n": base64.b64encode(nonce).decode(), "d": base64.b64encode(body).decode(), "t": base64.b64encode(tag).decode()})


def loginsync_open(user, text):
    try:
        box = json.loads(text)
        secret = _loginsync_secret(user)
        enc = hmac.new(secret, b"enc", hashlib.sha256).digest()
        mac = hmac.new(secret, b"mac", hashlib.sha256).digest()
        nonce = base64.b64decode(box["n"])
        body = base64.b64decode(box["d"])
        if not hmac.compare_digest(base64.b64decode(box["t"]), hmac.new(mac, nonce + body, hashlib.sha256).digest()):
            return None
        plain = bytes(a ^ b for a, b in zip(body, _loginsync_stream(enc, nonce, len(body))))
        data = json.loads(plain.decode("utf-8"))
        return data if isinstance(data, dict) else None
    except (OSError, ValueError, KeyError, TypeError):
        return None


def loginsync_load(user):
    try:
        return loginsync_open(user, loginsync_state_path(user).read_text(encoding="utf-8"))
    except OSError:
        return None


def loginsync_save(user, state):
    path = loginsync_state_path(user)
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    tmp = path.with_suffix(".json.tmp")
    fd = os.open(str(tmp), os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write(loginsync_seal(user, state))
    os.replace(str(tmp), str(path))


def loginsync_screens(user):
    """{display: (key, chrome pid)} for this user's running screens."""
    mode = loginsync_mode(user)
    if mode == "off":
        return {}
    out = {}
    for key, entry in (load_registry().get("users", {}) or {}).items():
        if user_key_of(key) != user:
            continue
        if mode == "isolated" and key != user:
            continue
        number = _display_number((entry or {}).get("display") or 0)
        if not number:
            continue
        pid = browser_pid(screen_profile(user, number))
        if pid:
            out[number] = (key, pid)
    return out


LOGINSYNC_WS = {}  # display -> webSocketDebuggerUrl of that screen's Chrome


def loginsync_ws(display, fresh=False):
    """The browser websocket of one screen, cached until a call on it fails."""
    if not fresh and LOGINSYNC_WS.get(display):
        return LOGINSYNC_WS[display]
    LOGINSYNC_WS.pop(display, None)
    version = http_json("127.0.0.1", chrome_cdp_port(display), "/json/version")
    ws = version.get("webSocketDebuggerUrl") or ""
    if not ws.startswith("ws://"):
        return ""
    LOGINSYNC_WS[display] = ws
    return ws


def loginsync_cdp(display, run):
    """run(conn) on the screen's browser target. A stale cached URL (Chrome
    restarted on that screen) is dropped and looked up once more."""
    for fresh in (False, True):
        try:
            ws = loginsync_ws(display, fresh)
            if not ws:
                return None
            with cdp_connection(ws) as conn:
                return run(conn)
        except (OSError, ValueError, TypeError, KeyError, AttributeError):
            LOGINSYNC_WS.pop(display, None)
    return None


def loginsync_cdp_read(display):
    def read(conn):
        cookies = conn.call("Storage.getCookies", {}).get("cookies")
        return cookies if isinstance(cookies, list) else None
    return loginsync_cdp(display, read)


def loginsync_cdp_tabs(display):
    """URLs of the screen's page tabs (login pages decide whether a lost
    cookie was the person's logout)."""
    def tabs(conn):
        infos = conn.call("Target.getTargets", {}).get("targetInfos") or []
        return [str(i.get("url") or "") for i in infos if i.get("type") == "page"]
    return loginsync_cdp(display, tabs) or []


def loginsync_cdp_write(display, params):
    def write(conn):
        for start in range(0, len(params), 200):
            conn.call("Storage.setCookies", {"cookies": params[start:start + 200]})
        return True
    return bool(loginsync_cdp(display, write))


def loginsync_interval(engine, now):
    quiet = now - engine.last_change
    if quiet < LOGINSYNC_FAST_WINDOW:
        return LOGINSYNC_FAST_SECONDS
    if quiet < LOGINSYNC_IDLE_AFTER:
        return LOGINSYNC_SLOW_SECONDS
    return LOGINSYNC_IDLE_SECONDS


def run_loginsync(user, ticks=0):
    """The container's sync loop. Exits when no screen has run for a while."""
    screens = {}

    def context(display):
        key = (screens.get(display) or ("", 0))[0]
        return {"owner": key == user, "tabs": loginsync_cdp_tabs(display)}

    engine = LoginSync(loginsync_cdp_read, loginsync_cdp_write, state=loginsync_load(user), context=context)
    engine.last_change = time.time()
    empty_since = None
    count = 0
    saved_version = engine.version
    logged_holds = []
    while True:
        screens.clear()
        screens.update(loginsync_screens(user))
        if screens:
            empty_since = None
            try:
                changed = engine.tick({d: pid for d, (_k, pid) in screens.items()})
            except Exception as exc:  # one bad read must not stop the loop
                log_event("loginsync_error", key=user, error=str(exc)[:200])
                changed = 0
            if changed:
                log_event("loginsync_change", key=user, changed=changed, version=engine.version, screens=sorted(screens))
            for hold in engine.holds:
                if hold not in logged_holds:
                    log_event("loginsync_hold", key=user, screen=hold[0], site=hold[1], reason=hold[2], cookies=hold[3])
            logged_holds = list(engine.holds)
            if changed or engine.version != saved_version or count % 30 == 0:
                try:
                    loginsync_save(user, engine.state())
                    saved_version = engine.version
                except OSError:
                    pass
        else:
            empty_since = empty_since or time.time()
            if time.time() - empty_since > 120:
                return 0
        count += 1
        if ticks and count >= ticks:
            return 0
        time.sleep(loginsync_interval(engine, time.time()))


def loginsync_pidfile(user):
    return ROOT / user / "loginsync.pid"


def ensure_loginsync(user):
    """Start the one sync loop of this container, or replace an old-code one."""
    if not user or loginsync_mode(user) == "off":
        return
    path = loginsync_pidfile(user)
    code = supervisor_code()
    try:
        pid_text, _, old_code = path.read_text(encoding="utf-8").strip().partition(" ")
        pid = int(pid_text)
    except (OSError, ValueError):
        pid, old_code = 0, ""
    if pid and pid_alive(pid) and old_code == code and "loginsync" in proc_argv(pid):
        return
    if pid and pid_alive(pid) and "loginsync" in proc_argv(pid):
        kill_pid(pid)
    log = open(ROOT / user / "desktop.log", "ab")
    proc = spawn([sys.executable, __file__, "loginsync", user], os.environ.copy(), log)
    path.write_text("%d %s" % (proc.pid, code), encoding="utf-8")


def loginsync_seed(key, display):
    """Write the saved logins into a screen whose Chrome just started.

    Runs before the screen is handed over, so a new bot screen starts logged
    in even when the master profile has not been written back yet.
    """
    user = user_key_of(key)
    if not user:
        return 0
    mode = loginsync_mode(user)
    if mode == "off" or (mode == "isolated" and key != user):
        return 0
    state = loginsync_load(user)
    if not state:
        return 0
    engine = LoginSync(lambda _s: None, loginsync_cdp_write, state=state)
    current = loginsync_cdp_read(display)
    if current is None:
        return 0
    engine.snaps[display] = loginsync_snapshot(current, time.time())
    before = dict(engine.snaps[display])
    engine.push(display)
    return sum(1 for k, v in engine.snaps.get(display, {}).items() if before.get(k) != v) + len(set(before) - set(engine.snaps.get(display, {})))


def loginsync_on_browser_start(key, chrome_port):
    try:
        display = chrome_port - 18000
        if not _display_number(display):
            return
        loginsync_seed(key, display)
        ensure_loginsync(user_key_of(key))
    except Exception as exc:  # never block a desktop start on sync
        log_event("loginsync_error", key=key, error=str(exc)[:200])


def loginsync_screen_is_stale(user, display):
    """True when T moved on after this screen last took it in.

    Its exit write-back would then put older cookies into the master.
    """
    state = loginsync_load(user)
    if not state:
        return False
    seen = (state.get("seen") or {}).get(str(int(display)))
    if seen is None:
        return False
    return int(seen) < int(state.get("version") or 0)


# ---------------------------------------------------------------------------
# Stale tab cleanup (run start). A login page left open on a bot screen
# (passport.csdn.net from a run two days earlier) made the site clear its
# login cookies when that screen became active again. MaClawSrv calls
# `tidy-tabs` before a run's first desktop step; it closes login pages and
# crashed pages on bot screens. The owner's screen is never touched.
# ---------------------------------------------------------------------------

TIDY_ERROR_URL_RE = re.compile(r"^(chrome-error://|about:blank#blocked)")


def tidy_tab_verdict(url):
    url = str(url or "")
    if LOGINSYNC_LOGIN_URL_RE.search(url):
        return "login_page"
    if TIDY_ERROR_URL_RE.search(url):
        return "error_page"
    return ""


def tidy_tabs_plan(pages):
    """(close, keep) lists of page dicts. At least one tab stays open."""
    close = [p for p in pages if tidy_tab_verdict(p.get("url"))]
    keep = [p for p in pages if p not in close]
    return close, keep


def tidy_tabs_screen_owner(display):
    """True for a user's own screen, False for a bot screen, None unknown."""
    number = _display_number(display)
    for key, entry in (load_registry().get("users", {}) or {}).items():
        if _display_number((entry or {}).get("display") or 0) == number:
            return key == user_key_of(key)
    return None


def tidy_tabs(display):
    if os.environ.get("MACLAW_TIDY_TABS", "1").strip() == "0":
        return {"done": False, "why": "disabled"}
    number = _display_number(str(display).strip().lstrip(":").split(".")[0])
    if not number:
        return {"done": False, "why": "no display"}
    owner = tidy_tabs_screen_owner(number)
    if owner is None:
        return {"done": False, "why": "screen not in the registry"}
    if owner:
        return {"done": False, "why": "owner screen"}
    port = chrome_cdp_port(number)
    try:
        pages = browser_pages(http_json_any("127.0.0.1", port, "/json/list"))
    except (OSError, ValueError, TypeError) as exc:
        return {"done": False, "why": "devtools list failed: %s" % exc}
    close, keep = tidy_tabs_plan(pages)
    if not close:
        return {"done": True, "closed": []}
    closed = []
    try:
        if not keep:
            http_devtools(port, "PUT", "/json/new?about:blank")
        for page in close:
            http_devtools(port, "GET", "/json/close/%s" % quote(str(page.get("id") or ""), safe=""))
            closed.append({"url": str(page.get("url") or "")[:200], "why": tidy_tab_verdict(page.get("url"))})
    except OSError as exc:
        return {"done": False, "why": "devtools call failed: %s" % exc, "closed": closed}
    log_event("tidy_tabs", display=number, closed=[c["url"] for c in closed])
    return {"done": True, "closed": closed}


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv))
    except SystemExit as exc:
        if exc.code not in (None, 0):
            print(exc, file=sys.stderr)
            sys.exit(exc.code if isinstance(exc.code, int) else 1)
        raise
