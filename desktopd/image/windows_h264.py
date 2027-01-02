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
    if kind == "release":
        if held_btns:
            for b in list(held_btns):
                xdo.send("mouseup %d" % b)
            held_btns.clear()
        if held_keys:
            for k in list(held_keys):
                xdo.send("keyup %s" % k)
            held_keys.clear()
        return
    if kind in ("move", "down", "up", "wheel"):
        try:
            fx, fy = float(ev.get("x", 0)), float(ev.get("y", 0))
            x = int(fx * width) if 0.0 <= fx < 1.0 else int(fx)
            y = int(fy * height) if 0.0 <= fy < 1.0 else int(fy)
            x = max(0, min(width - 1, x))
            y = max(0, min(height - 1, y))
            xdo.send("mousemove %d %d" % (x, y))
            if kind == "move":
                return
        except (TypeError, ValueError):
            pass
    if kind == "down":
        b = ev.get("b", 1)
        if b in (1, 2, 3):
            xdo.send("mousedown %d" % b)
            if held_btns is not None:
                held_btns.add(b)
    elif kind == "up":
        b = ev.get("b", 1)
        if b in (1, 2, 3):
            xdo.send("mouseup %d" % b)
            if held_btns is not None:
                held_btns.discard(b)
    elif kind == "wheel":
        try:
            dy = int(ev.get("dy") or 0)
        except (TypeError, ValueError):
            dy = 0
        btn = 5 if dy > 0 else 4
        for _ in range(min(abs(dy), 10)):
            xdo.send("click %d" % btn)
    elif kind == "key":
        ks = KEY_MAP.get(str(ev.get("code") or ""))
        if ks:
            down = bool(ev.get("down"))
            xdo.send("%s %s" % ("keydown" if down else "keyup", ks))
            if held_keys is not None:
                if down:
                    held_keys.add(ks)
                else:
                    held_keys.discard(ks)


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
    accept = base64.b64encode(hashlib.sha1((key + WS_GUID).encode("latin-1")).digest()).decode("ascii")
    client.settimeout(None)
    client.sendall((
        "HTTP/1.1 101 Switching Protocols\r\n"
        "Upgrade: websocket\r\n"
        "Connection: Upgrade\r\n"
        "Sec-WebSocket-Accept: %s\r\n\r\n" % accept
    ).encode("latin-1"))

    send_lock = threading.Lock()
    stop = threading.Event()

    def send_json(obj):
        data = json.dumps(obj, separators=(",", ":")).encode("utf-8")
        with send_lock:
            client.sendall(ws_frame(data, 0x81))

    def send_bin(payload):
        with send_lock:
            client.sendall(ws_frame(payload, 0x82))

    send_json({
        "type": "hello",
        "proto": "maclaw-h264/1",
        "width": width,
        "height": height,
        "fps": fps,
        "mode": "annexb",
        "input": want_input,
        "clipboard": shutil.which("xclip") is not None,
        "display_state": "running",
    })

    argv = [
        "ffmpeg", "-hide_banner", "-loglevel", "error", "-nostdin",
        "-f", "x11grab", "-draw_mouse", "0", "-framerate", str(fps),
        "-video_size", "%dx%d" % (width, height), "-i", display,
        "-vf", "format=yuv420p",
        "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
        "-profile:v", "baseline", "-level", "4.1",
        "-g", str(fps * 2), "-bf", "0",
        "-force_key_frames", "expr:gte(t,n_forced*2)",
        "-crf", "28", "-maxrate", "6M", "-bufsize", "3M",
        "-flush_packets", "1", "-f", "flv", "pipe:1",
    ]
    proc = subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)

    held_keys = set()
    held_btns = set()
    xdo = FastXdo(display) if want_input else None

    def reader():
        try:
            while not stop.is_set():
                op, data = ws_recv(client)
                if op is None or op == 8:
                    stop.set()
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
            stop.set()

    threading.Thread(target=reader, daemon=True).start()
    parser = FlvToAnnexB()
    seq = 0
    try:
        while not stop.is_set():
            chunk = proc.stdout.read(32768)
            if not chunk:
                break
            for annexb, is_key in parser.feed(chunk):
                seq += 1
                hdr = json.dumps({
                    "seq": seq,
                    "key": is_key,
                    "ts": int(time.monotonic() * 1000000),
                    "codec": parser.codec,
                    "w": width,
                    "h": height,
                }, separators=(",", ":")).encode("utf-8")
                send_bin(struct.pack(">II", len(hdr), len(annexb)) + hdr + annexb)
    except OSError:
        pass
    finally:
        stop.set()
        if xdo is not None:
            if held_keys or held_btns:
                handle_input(xdo, width, height, {"t": "release"}, held_keys, held_btns)
            xdo.close()
        try:
            proc.kill()
            proc.wait(timeout=2)
        except (OSError, subprocess.TimeoutExpired):
            pass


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
