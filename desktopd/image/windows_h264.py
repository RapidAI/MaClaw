#!/usr/bin/env python3
"""Minimal maclaw-h264/1 WebSocket mux for maclaw-win:1.

Listens on 0.0.0.0:<listen_port> (6080) and fronts websockify on
127.0.0.1:<vnc_port> (6081):
  - GET /h264 (WebSocket Upgrade): streams ffmpeg x11grab H.264 Annex B
    frames (exact maclaw-h264/1 wire format) and injects input via xdotool.
  - Everything else (/vnc.html, /websockify, ...): TCP relay to websockify.
"""

import base64
import hashlib
import json
import os
import select
import shutil
import socket
import struct
import subprocess
import sys
import threading
import time

WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
_H264_SEM = threading.BoundedSemaphore(8)
KEY_MAP = {
    "Escape": "Escape", "Tab": "Tab", "CapsLock": "Caps_Lock", "Enter": "Return",
    "Backspace": "BackSpace", "Space": "space", "Minus": "minus", "Equal": "equal",
    "BracketLeft": "bracketleft", "BracketRight": "bracketright", "Backslash": "backslash",
    "Semicolon": "semicolon", "Quote": "apostrophe", "Backquote": "grave",
    "Comma": "comma", "Period": "period", "Slash": "slash",
    "ShiftLeft": "Shift_L", "ShiftRight": "Shift_R",
    "ControlLeft": "Control_L", "ControlRight": "Control_R",
    "AltLeft": "Alt_L", "AltRight": "Alt_R",
    "MetaLeft": "Super_L", "MetaRight": "Super_R", "ContextMenu": "Menu",
    "PrintScreen": "Print", "ScrollLock": "Scroll_Lock", "Pause": "Pause",
    "Insert": "Insert", "Home": "Home", "PageUp": "Prior", "Delete": "Delete",
    "End": "End", "PageDown": "Next",
    "ArrowLeft": "Left", "ArrowUp": "Up", "ArrowRight": "Right", "ArrowDown": "Down",
    "NumLock": "Num_Lock", "NumpadDivide": "KP_Divide", "NumpadMultiply": "KP_Multiply",
    "NumpadSubtract": "KP_Subtract", "NumpadAdd": "KP_Add",
    "NumpadEnter": "KP_Enter", "NumpadDecimal": "KP_Decimal",
}
for _i in range(26):
    _c = chr(65 + _i)
    KEY_MAP["Key" + _c] = _c.lower()
for _i in range(10):
    KEY_MAP["Digit" + str(_i)] = str(_i)
    KEY_MAP["Numpad" + str(_i)] = "KP_" + str(_i)
for _i in range(1, 13):
    KEY_MAP["F" + str(_i)] = "F" + str(_i)


def avcc_config(avcc):
    if len(avcc) < 7:
        raise ValueError("short avcC")
    codec = "avc1.%02X%02X%02X" % (avcc[1], avcc[2], avcc[3])
    length_size = (avcc[4] & 3) + 1
    off = 5
    n_sps = avcc[off] & 0x1F
    off += 1
    sps = []
    for _ in range(n_sps):
        sz = struct.unpack_from(">H", avcc, off)[0]
        sps.append(bytes(avcc[off + 2:off + 2 + sz]))
        off += 2 + sz
    n_pps = avcc[off]
    off += 1
    pps = []
    for _ in range(n_pps):
        sz = struct.unpack_from(">H", avcc, off)[0]
        pps.append(bytes(avcc[off + 2:off + 2 + sz]))
        off += 2 + sz
    return codec, length_size, sps, pps


class FlvToAnnexB:
    def __init__(self):
        self.buf = bytearray()
        self.header_done = False
        self.codec = ""
        self.length_size = 4
        self.ps = b""

    def feed(self, data):
        self.buf.extend(data)
        out = []
        if not self.header_done:
            if len(self.buf) < 9:
                return out
            if bytes(self.buf[:3]) != b"FLV":
                raise ValueError("not FLV")
            skip = struct.unpack_from(">I", self.buf, 5)[0] + 4
            if len(self.buf) < skip:
                return out
            del self.buf[:skip]
            self.header_done = True
        while len(self.buf) >= 11:
            kind = self.buf[0]
            size = int.from_bytes(self.buf[1:4], "big")
            if len(self.buf) < 11 + size + 4:
                break
            body = bytes(self.buf[11:11 + size])
            del self.buf[:11 + size + 4]
            if kind == 9 and len(body) >= 5 and (body[0] & 0x0F) == 7:
                f = self._video(body)
                if f is not None:
                    out.append(f)
        return out

    def _video(self, body):
        pkt = body[1]
        if pkt == 0:
            self.codec, self.length_size, sps, pps = avcc_config(body[5:])
            self.ps = b"".join(b"\x00\x00\x00\x01" + n for n in sps + pps)
            return None
        if pkt != 1 or not self.codec:
            return None
        sample = body[5:]
        annexb = bytearray()
        key = False
        has_ps = False
        off = 0
        slen = self.length_size
        while off + slen <= len(sample):
            sz = int.from_bytes(sample[off:off + slen], "big")
            off += slen
            nal = sample[off:off + sz]
            off += sz
            if not nal:
                continue
            nt = nal[0] & 0x1F
            if nt == 5:
                key = True
            elif nt in (7, 8):
                has_ps = True
            annexb += b"\x00\x00\x00\x01" + nal
        if not annexb:
            return None
        data = bytes(annexb)
        if key and not has_ps:
            data = self.ps + data
        return data, key


def ws_frame(payload, opcode=0x82):
    n = len(payload)
    hdr = bytearray([opcode])
    if n < 126:
        hdr.append(n)
    elif n < 65536:
        hdr.append(126)
        hdr.extend(struct.pack(">H", n))
    else:
        hdr.append(127)
        hdr.extend(struct.pack(">Q", n))
    return bytes(hdr) + payload


def ws_recv(sock):
    def recvn(k):
        buf = bytearray()
        while len(buf) < k:
            chunk = sock.recv(k - len(buf))
            if not chunk:
                return None
            buf.extend(chunk)
        return bytes(buf)

    h = recvn(2)
    if h is None:
        return None, None
    opcode = h[0] & 0x0F
    masked = (h[1] & 0x80) != 0
    n = h[1] & 0x7F
    if n == 126:
        ext = recvn(2)
        if ext is None:
            return None, None
        n = struct.unpack(">H", ext)[0]
    elif n == 127:
        ext = recvn(8)
        if ext is None:
            return None, None
        n = struct.unpack(">Q", ext)[0]
    if n > 8 * 1024 * 1024:
        return None, None
    mask = recvn(4) if masked else b""
    if masked and mask is None:
        return None, None
    data = recvn(n)
    if data is None:
        return None, None
    if masked:
        data = bytes(b ^ mask[i & 3] for i, b in enumerate(data))
    return opcode, data


def parse_http_head(client):
    buf = bytearray()
    while b"\r\n\r\n" not in buf:
        if len(buf) > 65536:
            return None, b""
        chunk = client.recv(4096)
        if not chunk:
            return None, b""
        buf.extend(chunk)
    idx = buf.index(b"\r\n\r\n") + 4
    return bytes(buf[:idx]), bytes(buf[idx:])


def header_val(head, name):
    target = name.lower() + ":"
    for line in head.decode("latin-1").split("\r\n")[1:]:
        if line.lower().startswith(target):
            return line.split(":", 1)[1].strip()
    return ""


def request_line_path(head):
    parts = head.decode("latin-1").split("\r\n", 1)[0].split(" ")
    if len(parts) < 2:
        return "/", ""
    raw = parts[1]
    if "?" in raw:
        p, q = raw.split("?", 1)
        return p, q
    return raw, ""


def relay_tcp(client, initial, target_port):
    upstream = socket.create_connection(("127.0.0.1", target_port), timeout=10)
    try:
        if initial:
            upstream.sendall(initial)
        client.settimeout(None)
        upstream.settimeout(None)
        while True:
            rlist, _, _ = select.select([client, upstream], [], [], 60)
            if not rlist:
                continue
            for src in rlist:
                dst = upstream if src is client else client
                data = src.recv(65536)
                if not data:
                    return
                dst.sendall(data)
    finally:
        upstream.close()


X_KEY_PRESS, X_KEY_RELEASE, X_BUTTON_PRESS, X_BUTTON_RELEASE, X_MOTION = 2, 3, 4, 5, 6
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
for _i in range(26):
    KEYSYM_BY_CODE["Key" + chr(65 + _i)] = 0x61 + _i
for _i in range(10):
    KEYSYM_BY_CODE["Digit" + str(_i)] = 0x30 + _i
    KEYSYM_BY_CODE["Numpad" + str(_i)] = 0xFFB0 + _i
for _i in range(1, 13):
    KEYSYM_BY_CODE["F" + str(_i)] = 0xFFBD + _i


def _pad4(size):
    return (4 - size % 4) % 4


class X11XTest:
    """Direct Unix-socket X11 XTEST client — zero subprocess, zero pipe latency."""

    def __init__(self, display):
        num = int(str(display).lstrip(":").split(".")[0])
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(5)
        self.sock.connect("/tmp/.X11-unix/X%d" % num)
        self.lock = threading.Lock()
        self.seq = 0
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
        self.xtest = self._query_extension(b"XTEST")
        if not self.xtest:
            raise OSError("XTEST unavailable")
        self.keycodes = self._keyboard_map()

    def _recv(self, count):
        buf = bytearray()
        while len(buf) < count:
            chunk = self.sock.recv(count - len(buf))
            if not chunk:
                raise OSError("X11 closed")
            buf.extend(chunk)
        return bytes(buf)

    def _req(self, data):
        self.seq = (self.seq + 1) & 0xFFFF
        self.sock.sendall(data)
        return self.seq

    def _reply(self, seq):
        while True:
            pkt = self._recv(32)
            kind = pkt[0] & 0x7F
            if kind == 1:
                extra = self._recv(struct.unpack_from("<I", pkt, 4)[0] * 4)
                if struct.unpack_from("<H", pkt, 2)[0] == seq:
                    return pkt + extra
            elif kind == 0 and struct.unpack_from("<H", pkt, 2)[0] == seq:
                raise OSError("X11 error %d" % pkt[1])

    def _query_extension(self, name):
        pad = _pad4(len(name))
        data = struct.pack("<BxHHxx", 98, 2 + (len(name) + pad) // 4, len(name)) + name + b"\x00" * pad
        r = self._reply(self._req(data))
        return r[9] if r[8] else 0

    def _keyboard_map(self):
        count = self.max_keycode - self.min_keycode + 1
        r = self._reply(self._req(struct.pack("<BxHBBxx", 101, 2, self.min_keycode, count)))
        per = r[1]
        out = {}
        for i in range(count):
            for col in range(per):
                sym = struct.unpack_from("<I", r, 32 + (i * per + col) * 4)[0]
                if sym and (sym not in out or col < out[sym][1]):
                    out[sym] = (self.min_keycode + i, col)
        return {sym: v[0] for sym, v in out.items()}

    def fake(self, kind, detail, x=0, y=0):
        with self.lock:
            self._req(struct.pack(
                "<BBHBBHIIIIhhIHBB", self.xtest, 2, 9, kind, detail, 0, 0,
                self.root if kind == X_MOTION else 0, 0, 0, x, y, 0, 0, 0, 0,
            ))

    def move(self, x, y):
        self.fake(X_MOTION, 0, x, y)

    def button(self, btn, down):
        self.fake(X_BUTTON_PRESS if down else X_BUTTON_RELEASE, btn)

    def key(self, code_name, down):
        sym = KEYSYM_BY_CODE.get(code_name)
        kc = self.keycodes.get(sym) if sym is not None else None
        if kc is not None:
            self.fake(X_KEY_PRESS if down else X_KEY_RELEASE, kc)

    def close(self):
        with self.lock:
            try:
                self.sock.close()
            except OSError:
                pass


class FastXdo:
    """Persistent `xdotool -` stdin pipe for sub-millisecond input injection."""

    def __init__(self, display):
        self.display = display
        self.lock = threading.Lock()
        self.proc = None
        self.closed = False

    def _ensure(self):
        if self.closed:
            return None
        if self.proc is not None and self.proc.poll() is None:
            return self.proc
        xdotool = shutil.which("xdotool")
        if not xdotool:
            return None
        env = os.environ.copy()
        env["DISPLAY"] = self.display
        self.proc = subprocess.Popen(
            [xdotool, "-"],
            stdin=subprocess.PIPE,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            env=env,
            text=True,
            bufsize=1,
        )
        return self.proc

    def send(self, line):
        with self.lock:
            p = self._ensure()
            if p is None or p.stdin is None:
                return
            try:
                p.stdin.write(line + "\n")
                p.stdin.flush()
            except OSError:
                self._kill_locked()

    def _kill_locked(self):
        p, self.proc = self.proc, None
        if p is not None:
            try:
                if p.stdin:
                    p.stdin.close()
                p.kill()
                p.wait(timeout=1)
            except (OSError, subprocess.TimeoutExpired):
                pass

    def close(self):
        with self.lock:
            self.closed = True
            self._kill_locked()


def handle_input(xdo, width, height, ev, held_keys=None, held_btns=None):
    kind = ev.get("t")
    is_xtest = isinstance(xdo, X11XTest)
    if kind == "release":
        if held_btns:
            for b in list(held_btns):
                xdo.button(b, False) if is_xtest else xdo.send("mouseup %d" % b)
            held_btns.clear()
        if held_keys:
            for k in list(held_keys):
                xdo.key(k, False) if is_xtest else xdo.send("keyup %s" % k)
            held_keys.clear()
        return
    if kind in ("move", "down", "up", "wheel"):
        try:
            fx, fy = float(ev.get("x", 0)), float(ev.get("y", 0))
            x = int(fx * width) if 0.0 <= fx < 1.0 else int(fx)
            y = int(fy * height) if 0.0 <= fy < 1.0 else int(fy)
            x = max(0, min(width - 1, x))
            y = max(0, min(height - 1, y))
            xdo.move(x, y) if is_xtest else xdo.send("mousemove %d %d" % (x, y))
            if kind == "move":
                return
        except (TypeError, ValueError):
            pass
    if kind == "down":
        b = ev.get("b", 1)
        if b in (1, 2, 3, 8, 9):
            xdo.button(b, True) if is_xtest else xdo.send("mousedown %d" % b)
            if held_btns is not None:
                held_btns.add(b)
    elif kind == "up":
        b = ev.get("b", 1)
        if b in (1, 2, 3, 8, 9):
            xdo.button(b, False) if is_xtest else xdo.send("mouseup %d" % b)
            if held_btns is not None:
                held_btns.discard(b)
    elif kind == "wheel":
        try:
            dy = int(ev.get("dy") or 0)
        except (TypeError, ValueError):
            dy = 0
        btn = 5 if dy > 0 else 4
        for _ in range(min(abs(dy), 10)):
            if is_xtest:
                xdo.button(btn, True)
                xdo.button(btn, False)
            else:
                xdo.send("click %d" % btn)
    elif kind == "key":
        code_name = str(ev.get("code") or "")
        down = bool(ev.get("down"))
        if is_xtest:
            if code_name in KEYSYM_BY_CODE:
                xdo.key(code_name, down)
                if held_keys is not None:
                    held_keys.add(code_name) if down else held_keys.discard(code_name)
        else:
            ks = KEY_MAP.get(code_name)
            if ks:
                xdo.send("%s %s" % ("keydown" if down else "keyup", ks))
                if held_keys is not None:
                    held_keys.add(ks) if down else held_keys.discard(ks)


def serve_h264_ws(client, head, query, display, width, height, default_fps):
    key = header_val(head, "sec-websocket-key")
    if header_val(head, "upgrade").lower() != "websocket" or not key:
        client.sendall(b"HTTP/1.1 426 Upgrade Required\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
        return
    if not shutil.which("ffmpeg") or not _H264_SEM.acquire(blocking=False):
        client.sendall(b"HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
        return
    try:
        _serve_h264_stream(client, key, query, display, width, height, default_fps)
    finally:
        _H264_SEM.release()


def _enable_socket_keepalive(sock):
    try:
        sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
    except OSError:
        pass
    try:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1)
        if hasattr(socket, "TCP_KEEPIDLE"):
            sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPIDLE, 30)
        if hasattr(socket, "TCP_KEEPINTVL"):
            sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPINTVL, 10)
        if hasattr(socket, "TCP_KEEPCNT"):
            sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_KEEPCNT, 3)
    except OSError:
        pass


def _scale_dims(src_w, src_h, want_w):
    if want_w <= 0 or want_w >= src_w or src_w <= 0 or src_h <= 0:
        return src_w, src_h
    out_w = max(320, min(src_w, want_w))
    out_w -= out_w % 2
    out_h = max(2, int(src_h * out_w / src_w))
    out_h -= out_h % 2
    return out_w, out_h


def _serve_h264_stream(client, key, query, display, width, height, default_fps):
    q = dict(item.split("=", 1) for item in query.split("&") if "=" in item)
    want_input = q.get("input") == "1" and q.get("view_only") != "1"
    fps = max(default_fps, 30) if want_input else default_fps
    try:
        asked = int(q.get("fps") or 0)
        if 3 <= asked < fps:
            fps = asked
    except ValueError:
        pass
    want_w = 0
    try:
        want_w = int(q.get("w") or 0)
    except ValueError:
        want_w = 0
    out_w, out_h = _scale_dims(width, height, want_w)
    accept = base64.b64encode(hashlib.sha1((key + WS_GUID).encode("latin-1")).digest()).decode("ascii")
    client.settimeout(None)
    _enable_socket_keepalive(client)
    client.sendall((
        "HTTP/1.1 101 Switching Protocols\r\n"
        "Upgrade: websocket\r\n"
        "Connection: Upgrade\r\n"
        "Sec-WebSocket-Accept: %s\r\n\r\n" % accept
    ).encode("latin-1"))

    send_lock = threading.Lock()
    stop = threading.Event()
    proc_lock = threading.Lock()
    cur_proc = [None]

    def request_stop():
        stop.set()
        with proc_lock:
            p = cur_proc[0]
        if p is not None:
            try:
                p.kill()
            except OSError:
                pass

    def send_json(obj):
        data = json.dumps(obj, separators=(",", ":")).encode("utf-8")
        with send_lock:
            client.sendall(ws_frame(data, 0x81))

    def send_bin(payload):
        with send_lock:
            client.sendall(ws_frame(payload, 0x82))

    def send_ping():
        while not stop.wait(15.0):
            try:
                with send_lock:
                    client.sendall(ws_frame(b"", 0x89))
            except OSError:
                request_stop()
                return

    send_json({
        "type": "hello",
        "proto": "maclaw-h264/1",
        "width": out_w,
        "height": out_h,
        "fps": fps,
        "mode": "annexb",
        "input": want_input,
        "clipboard": shutil.which("xclip") is not None,
        "display_state": "running",
    })

    vf = "scale=%d:%d,format=yuv420p" % (out_w, out_h) if (out_w != width or out_h != height) else "format=yuv420p"
    maxrate, bufsize = ("6M", "3M") if out_w >= 1000 else ("2M", "1M")
    argv = [
        "ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin",
        "-fflags", "nobuffer", "-flags", "low_delay", "-probesize", "32",
        "-f", "x11grab", "-draw_mouse", "0", "-framerate", str(fps),
        "-video_size", "%dx%d" % (width, height), "-i", display,
        "-vf", vf,
        "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
        "-profile:v", "baseline", "-level", "4.1",
        "-g", str(fps * 2), "-bf", "0",
        "-force_key_frames", "expr:gte(t,n_forced*2)",
        "-crf", "28", "-maxrate", maxrate, "-bufsize", bufsize,
        "-flush_packets", "1", "-f", "flv", "pipe:1",
    ]

    held_keys = set()
    held_btns = set()
    xdo = None
    if want_input:
        try:
            xdo = X11XTest(display)
        except OSError:
            xdo = FastXdo(display)

    def reader():
        try:
            while not stop.is_set():
                op, data = ws_recv(client)
                if op is None or op == 8:
                    request_stop()
                    return
                if op == 9:
                    with send_lock:
                        client.sendall(ws_frame(data, 0x8A))
                    continue
                if op != 1 or not want_input or xdo is None:
                    continue
                try:
                    msg = json.loads(data.decode("utf-8"))
                except Exception:
                    continue
                if msg.get("type") == "input":
                    events = msg.get("events")
                    if isinstance(events, list):
                        batch = [e for e in events[:512] if isinstance(e, dict)]
                        for i, ev in enumerate(batch):
                            # Coalesce consecutive mouse moves so pointer jumps straight to latest.
                            if ev.get("t") == "move" and i + 1 < len(batch) and batch[i + 1].get("t") == "move":
                                continue
                            handle_input(xdo, width, height, ev, held_keys, held_btns)
                    else:
                        handle_input(xdo, width, height, msg, held_keys, held_btns)
        except OSError:
            request_stop()

    threading.Thread(target=reader, daemon=True).start()
    threading.Thread(target=send_ping, daemon=True).start()

    seq = 0
    restarts = 0
    try:
        while not stop.is_set():
            proc = subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
            with proc_lock:
                if stop.is_set():
                    try:
                        proc.kill()
                    except OSError:
                        pass
                cur_proc[0] = proc
            err_tail = bytearray()

            def _drain_err(p=proc, buf=err_tail):
                try:
                    efd = p.stderr.fileno()
                    while True:
                        c = os.read(efd, 4096)
                        if not c:
                            break
                        buf.extend(c)
                        if len(buf) > 2048:
                            del buf[:-2048]
                except (OSError, ValueError):
                    pass

            err_thread = threading.Thread(target=_drain_err, daemon=True)
            err_thread.start()
            parser = FlvToAnnexB()
            fd = proc.stdout.fileno()
            started = time.monotonic()
            try:
                while not stop.is_set():
                    # os.read returns as soon as ffmpeg flushes a single frame;
                    # BufferedReader.read(32768) blocks until 32KB accumulate.
                    chunk = os.read(fd, 65536)
                    if not chunk:
                        break
                    for annexb, is_key in parser.feed(chunk):
                        seq += 1
                        hdr = json.dumps({
                            "seq": seq,
                            "key": is_key,
                            "ts": int(time.monotonic() * 1000000),
                            "codec": parser.codec,
                            "w": out_w,
                            "h": out_h,
                        }, separators=(",", ":")).encode("utf-8")
                        send_bin(struct.pack(">II", len(hdr), len(annexb)) + hdr + annexb)
            finally:
                with proc_lock:
                    cur_proc[0] = None
                try:
                    rc = proc.poll()
                    if rc is None:
                        proc.kill()
                        rc = proc.wait(timeout=2)
                    else:
                        proc.wait(timeout=1)
                    err_thread.join(timeout=0.5)
                    if err_tail and not stop.is_set():
                        sys.stderr.write("[windows_h264] ffmpeg exited (%s): %s\n" % (rc, err_tail[-512:].decode("utf-8", "replace").strip()))
                        sys.stderr.flush()
                except (OSError, subprocess.TimeoutExpired):
                    pass
                for stream in (proc.stdout, proc.stderr):
                    if stream is not None:
                        try:
                            stream.close()
                        except OSError:
                            pass
            if stop.is_set():
                break
            if time.monotonic() - started > 5.0:
                restarts = 1
            else:
                restarts += 1
            if restarts > 3:
                break
            stop.wait(0.3)
    except OSError:
        pass
    finally:
        request_stop()
        try:
            with send_lock:
                client.sendall(ws_frame(b"\x03\xe8", 0x88))
        except OSError:
            pass
        if xdo is not None:
            if held_keys or held_btns:
                handle_input(xdo, width, height, {"t": "release"}, held_keys, held_btns)
            xdo.close()


def handle_client(client, vnc_port, display, width, height, fps):
    try:
        head, rest = parse_http_head(client)
        if head is None:
            return
        path, query = request_line_path(head)
        last = "/" + path.rstrip("/").rsplit("/", 1)[-1]
        if last == "/h264":
            serve_h264_ws(client, head, query, display, width, height, fps)
            return
        relay_tcp(client, head + rest, vnc_port)
    except OSError:
        pass
    finally:
        try:
            client.close()
        except OSError:
            pass


def main():
    listen_port = int(sys.argv[1])
    vnc_port = int(sys.argv[2])
    display = sys.argv[3]
    geom = sys.argv[4].split("x")
    width, height = int(geom[0]), int(geom[1])
    fps = int(os.environ.get("MACLAW_WINDOWS_H264_FPS", "15") or "15")
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("0.0.0.0", listen_port))
    srv.listen(64)
    while True:
        client, _ = srv.accept()
        threading.Thread(target=handle_client, args=(client, vnc_port, display, width, height, fps), daemon=True).start()


if __name__ == "__main__":
    main()
