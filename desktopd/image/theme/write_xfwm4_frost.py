#!/usr/bin/env python3
"""Copy Arc's xfwm4 theme to MaClaw-Frost and recolor it.

The improved image has /usr/share/themes/MaClaw-Frost/xfwm4. That directory
is not in git: it is Arc's window theme with the title colors and the close
button recolored. A build must produce it from the arc-theme package already
installed in the image. It must not copy a theme out of a running container.

stdlib only (struct + zlib), same reason as write_gray_gradient.py: a
newline inside a quoted python3 -c string is a new Dockerfile instruction.
"""
import os
import shutil
import struct
import sys
import zlib

SRC = "/usr/share/themes/Arc/xfwm4"
DEST = "/usr/share/themes/MaClaw-Frost/xfwm4"

# Same frost card as the start menu (desktop_supervisor.py FROST / INK /
# MUTED). Arc's title bar is #e7e8eb with gray title text #70788d.
TITLE = (244, 246, 250)
TITLE_EDGE = (231, 233, 238)
ACTIVE_TEXT = "#1d1d1f"
INACTIVE_TEXT = "#6e6e73"
TEXT_SHADOW = "#f4f6fa"

# Arc close glyph is #f46067. The frost close is the menu accent, a blue
# cross instead of a red one. Inactive stays Arc's gray glyph.
CLOSE = {
    "close-active.png": ((244, 96, 103), (10, 132, 255)),
    "close-prelight.png": ((246, 128, 134), (61, 156, 255)),
    "close-pressed.png": ((241, 48, 57), (0, 102, 214)),
}
NEAR = 42


def paeth(a, b, c):
    p = a + b - c
    pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
    if pa <= pb and pa <= pc:
        return a
    if pb <= pc:
        return b
    return c


def read_png(path):
    data = open(path, "rb").read()
    if data[:8] != b"\x89PNG\r\n\x1a\n":
        raise ValueError("not a png: %s" % path)
    pos, width, height, bit_depth, color_type, parts = 8, 0, 0, 0, 0, []
    while pos + 8 <= len(data):
        length = struct.unpack(">I", data[pos:pos + 4])[0]
        tag = data[pos + 4:pos + 8]
        chunk = data[pos + 8:pos + 8 + length]
        if tag == b"IHDR":
            width, height, bit_depth, color_type = struct.unpack(">IIBB", chunk[:10])
        elif tag == b"IDAT":
            parts.append(chunk)
        elif tag == b"IEND":
            break
        pos += 12 + length
    if bit_depth != 8 or color_type != 6:
        raise ValueError("unsupported png: %s" % path)
    raw = zlib.decompress(b"".join(parts))
    stride = width * 4
    rows, offset, previous = [], 0, bytearray(stride)
    for _ in range(height):
        kind = raw[offset]
        scan = bytearray(raw[offset + 1:offset + 1 + stride])
        if kind == 1:
            for i in range(4, stride):
                scan[i] = (scan[i] + scan[i - 4]) & 255
        elif kind == 2:
            for i in range(stride):
                scan[i] = (scan[i] + previous[i]) & 255
        elif kind == 3:
            for i in range(stride):
                left = scan[i - 4] if i >= 4 else 0
                scan[i] = (scan[i] + ((left + previous[i]) // 2)) & 255
        elif kind == 4:
            for i in range(stride):
                left = scan[i - 4] if i >= 4 else 0
                up_left = previous[i - 4] if i >= 4 else 0
                scan[i] = (scan[i] + paeth(left, previous[i], up_left)) & 255
        elif kind != 0:
            raise ValueError("unsupported png filter %s in %s" % (kind, path))
        rows.append(scan)
        previous = scan
        offset += 1 + stride
    return width, height, rows


def write_png(path, width, height, rows):
    raw = b"".join(b"\x00" + bytes(row) for row in rows)
    def chunk(tag, payload):
        return struct.pack(">I", len(payload)) + tag + payload + struct.pack(">I", zlib.crc32(tag + payload) & 0xffffffff)
    png = (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0))
        + chunk(b"IDAT", zlib.compress(raw, 9))
        + chunk(b"IEND", b"")
    )
    with open(path, "wb") as out:
        out.write(png)


def near(pixel, target):
    return pixel[3] > 20 and sum(abs(pixel[i] - target[i]) for i in range(3)) <= NEAR


def recolor_title(rows):
    for row in rows:
        for i in range(0, len(row), 4):
            pixel = tuple(row[i:i + 4])
            if near(pixel, (231, 232, 235)):
                row[i:i + 3] = TITLE
            elif near(pixel, (238, 239, 241)):
                row[i:i + 3] = TITLE_EDGE


def recolor_close(rows, source, dest):
    for row in rows:
        for i in range(0, len(row), 4):
            pixel = tuple(row[i:i + 4])
            if near(pixel, source):
                row[i:i + 3] = dest


def rewrite_themerc(text):
    out = []
    for line in text.splitlines():
        key = line.split("=", 1)[0].strip()
        if key == "active_text_color":
            out.append("active_text_color=%s" % ACTIVE_TEXT)
        elif key == "inactive_text_color":
            out.append("inactive_text_color=%s" % INACTIVE_TEXT)
        elif key in ("active_text_shadow_color", "inactive_text_shadow_color"):
            out.append("%s=%s" % (key, TEXT_SHADOW))
        else:
            out.append(line)
    if not any(line.startswith("active_text_color=") for line in out):
        raise ValueError("Arc themerc has no active_text_color")
    return "\n".join(out) + "\n"


def main(argv):
    src = argv[1] if len(argv) > 1 else SRC
    dest = argv[2] if len(argv) > 2 else DEST
    if not os.path.isdir(src):
        raise SystemExit("Arc xfwm4 theme is missing: %s" % src)
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    if os.path.isdir(dest):
        shutil.rmtree(dest)
    shutil.copytree(src, dest)
    themerc = os.path.join(dest, "themerc")
    with open(themerc, "r", encoding="utf-8") as handle:
        text = rewrite_themerc(handle.read())
    with open(themerc, "w", encoding="utf-8", newline="\n") as handle:
        handle.write(text)
    for name in sorted(os.listdir(dest)):
        path = os.path.join(dest, name)
        if not name.endswith(".png"):
            continue
        width, height, rows = read_png(path)
        recolor_title(rows)
        if name in CLOSE:
            recolor_close(rows, CLOSE[name][0], CLOSE[name][1])
        write_png(path, width, height, rows)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
