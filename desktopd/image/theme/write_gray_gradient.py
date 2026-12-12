#!/usr/bin/env python3
"""Write the default desktop wallpaper: light gray-blue diagonal PNG.

Same diagonal as gen_wallpapers.py gray(): t=(x+y)/(W+H), top-left
#eef2f7 (238,242,247) to bottom-right #c5ced9 (197,206,217). Rotating a
linear gradient then cropping fills the bottom-right with the white page
background, so interpolate in place and do not rotate or crop.

stdlib only (struct + zlib). The image build calls this instead of an
inline python3 -c string: a newline inside quotes is a new Dockerfile
instruction, and Docker 20.10 reports "unknown instruction: FOR".
"""
import struct
import sys
import zlib

W, H = 1920, 1200
DEST = "/usr/share/backgrounds/maclaw/gray-gradient.png"
tl = (238, 242, 247)
br = (197, 206, 217)
den = float(W + H)
rows = []
for y in range(H):
    row = bytearray(1 + W * 3)
    o = 1
    for x in range(W):
        t = (x + y) / den
        u = 1 - t
        row[o] = int(u * tl[0] + t * br[0] + 0.5)
        row[o + 1] = int(u * tl[1] + t * br[1] + 0.5)
        row[o + 2] = int(u * tl[2] + t * br[2] + 0.5)
        o += 3
    rows.append(bytes(row))


def chunk(tag, data):
    return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xffffffff)


def main(argv):
    dest = argv[1] if len(argv) > 1 else DEST
    raw = b"".join(rows)
    png = (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", struct.pack(">IIBBBBB", W, H, 8, 2, 0, 0, 0))
        + chunk(b"IDAT", zlib.compress(raw, 9))
        + chunk(b"IEND", b"")
    )
    with open(dest, "wb") as out:
        out.write(png)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
