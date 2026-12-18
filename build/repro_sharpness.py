"""Compare each existing text size against the source glyph, after the panel's
3:2 point sampling. Counts how many glass pixels differ from the source."""
import sys

CW = CH = 360
GLASS = 240
bin24 = open('buddy/firmware/main/cjk24_cjk.bin', 'rb').read()


def glyph24(cp):
    off = (cp - 0x4E00) * 72
    return [[1 if ((bin24[off + r * 3] << 16) | (bin24[off + r * 3 + 1] << 8) |
                   bin24[off + r * 3 + 2]) & (1 << (23 - c)) else 0
             for c in range(24)] for r in range(24)]


def canvas_draw(src, zoom, x, y, cell=24):
    fb = [[0] * CW for _ in range(CH)]
    cell_px = int(round(cell * zoom))
    for dy in range(cell_px):
        sy = int(dy / zoom)
        if sy >= cell:
            continue
        for dx in range(cell_px):
            sx = int(dx / zoom)
            if sx >= cell:
                continue
            if src[sy][sx] and 0 <= y + dy < CH and 0 <= x + dx < CW:
                fb[y + dy][x + dx] = 1
    return fb


def glass_of(fb):
    """What the panel shows, as a 240x240 grid."""
    return [[fb[(gy * CH) // GLASS][(gx * CW) // GLASS] for gx in range(GLASS)]
            for gy in range(GLASS)]


def nearest_downsample(src, out_h):
    n = len(src)
    return [[src[(r * n) // out_h][(c * n) // out_h] for c in range(out_h)]
            for r in range(out_h)]


def compare(label, src, zoom, cx, cy):
    cell = len(src)
    fb = canvas_draw(src, zoom, cx, cy, cell)
    gl = glass_of(fb)
    size = int(round(cell * zoom * 2 / 3))
    # The reference: the same glyph reduced to `size` px the same way the
    # panel reduces the canvas (floor sampling).
    ref = nearest_downsample(src, size)
    # Find the glyph's glass origin by locating the first ink pixel.
    ox = oy = None
    for gy in range(GLASS):
        for gx in range(GLASS):
            if gl[gy][gx]:
                ox, oy = gx, gy
                break
        if ox is not None:
            break
    # Same for the reference.
    rx = ry = None
    for r in range(size):
        for c in range(size):
            if ref[r][c]:
                rx, ry = c, r
                break
        if rx is not None:
            break
    if ox is None or rx is None:
        print(f'{label}: empty')
        return
    diff = 0
    for r in range(size):
        for c in range(size):
            a = gl[oy + r][ox + c] if oy + r < GLASS and ox + c < GLASS else 0
            b = ref[ry + r][rx + c] if ry + r < size and rx + c < size else 0
            if a != b:
                diff += 1
    ink = sum(sum(row) for row in ref)
    print(f'{label}: cell {cell}px @{zoom} -> {size} glass px, '
          f'{diff}/{ink} ink pixels differ ({100 * diff / max(ink, 1):.0f}%)')


g = glyph24(0x672A)
compare('date/brand   24px @1.5 ', g, 1.5, 60, 8)
compare('status       24px @1.25', g, 1.25, 60, 46)
compare('task title   24px @1.0 ', g, 1.0, 20, 206)
