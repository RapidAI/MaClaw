#!/usr/bin/env python3
"""maclaw-h264/1 mux for the iDroid picture.

The wire matches windows_h264.py: a JSON hello, then Annex-B access units.
Input is injected with xdotool. release drops every held key and button so
a disconnected viewer cannot keep the guest pointer captured.
"""
import json
import os
import select
import socket
import subprocess
import sys
import threading

HOST = "127.0.0.1"
PORT = int(os.environ.get("MACLAW_MACOS_H264_PORT", "6090"))
_HELD = {}
_LOCK = threading.Lock()


def hello(width, height):
    return json.dumps({
        "type": "hello",
        "codec": "h264",
        "width": width,
        "height": height,
        "wire": "maclaw-h264/1",
    }).encode("utf-8") + b"\n"


def release(display):
    with _LOCK:
        held = list(_HELD.get(display, []))
        _HELD[display] = []
    if not held:
        return
    subprocess.call(["xdotool", "keyup", "--display", display, *held], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    subprocess.call(["xdotool", "mouseup", "--display", display, "1", "2", "3"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def handle_input(display, event):
    kind = event.get("type") or event.get("kind")
    if kind in ("release", "resume") and event.get("input") == "release":
        release(display)
        return
    if kind == "release":
        release(display)
        return
    key = str(event.get("key") or "")
    if kind == "keydown" and key:
        with _LOCK:
            _HELD.setdefault(display, []).append(key)
        subprocess.call(["xdotool", "keydown", "--display", display, key], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    elif kind == "keyup" and key:
        with _LOCK:
            _HELD[display] = [item for item in _HELD.get(display, []) if item != key]
        subprocess.call(["xdotool", "keyup", "--display", display, key], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def serve(display, width, height):
    server = socket.socket()
    try:
        server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        server.bind((HOST, PORT))
        server.listen(4)
        while True:
            client, _ = server.accept()
            threading.Thread(target=stream, args=(client, display, width, height), daemon=True).start()
    finally:
        server.close()


def stop_ffmpeg(ffmpeg):
    if ffmpeg is None:
        return
    if ffmpeg.poll() is None:
        ffmpeg.terminate()
        try:
            ffmpeg.wait(timeout=2)
        except subprocess.TimeoutExpired:
            ffmpeg.kill()
            ffmpeg.wait()
    if ffmpeg.stdout is not None:
        ffmpeg.stdout.close()


def stream(client, display, width, height):
    ffmpeg = None
    try:
        client.sendall(hello(int(width), int(height)))
        ffmpeg = subprocess.Popen(
            ["ffmpeg", "-loglevel", "error", "-f", "x11grab", "-i", display,
             "-c:v", "libx264", "-tune", "zerolatency", "-f", "h264", "-"],
            stdout=subprocess.PIPE,
        )
        while True:
            ready, _, _ = select.select([client, ffmpeg.stdout], [], [], 0.2)
            for item in ready:
                if item is client:
                    raw = client.recv(4096)
                    if not raw:
                        release(display)
                        return
                    if raw[:1] == b"{":
                        handle_input(display, json.loads(raw.decode("utf-8", "replace")))
                else:
                    chunk = ffmpeg.stdout.read(4096)
                    if not chunk:
                        return
                    client.sendall(chunk)
    finally:
        stop_ffmpeg(ffmpeg)
        release(display)
        client.close()


def main(argv):
    display = argv[1] if len(argv) > 1 else os.environ.get("MACLAW_MACOS_DISPLAY", ":20")
    width = argv[2] if len(argv) > 2 else "1280"
    height = argv[3] if len(argv) > 3 else "800"
    serve(display, width, height)


if __name__ == "__main__":
    main(sys.argv)
