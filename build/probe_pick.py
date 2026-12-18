"""Compare every candidate (source table, zoom, band y) for a standby/UI line
by rendering it exactly like buddy_font_draw_cells + buddy_display's 3:2 point
sampling, then counting ink pixels that differ from an ideal reference.

Candidates are judged on the 240x240 glass this build runs on.
"""
import itertools

CW = CH = 360
GLASS = 240

bin16 = open('buddy/firmware/main/cjk16.bin', 'rb').read()
bin24 = open('buddy/firmware/main/cjk24_cjk.bin', 'rb').read()

R16 = [(0x3000, 0x303F, 112), (0x4E00, 0x9FFF, 176), (0xFF00, 0xFFEF, 21168)]
E16 = [0x00B0, 0x00B7, 0x00D7, 0x2013, 0x2014, 0x2026, 0x2103,
       0x2190, 0x2191, 0x2192, 0x2193, 0x25CB, 0x25CF, 0x2605,
       0x2606, 0x2713, 0x2717]


def idx16(cp):
    if 0x20 <= cp <= 0x7E:
        return cp - 0x20
    if cp in E16:
        return 95 + E16.index(cp)
    for lo, hi, base in R16:
        if lo <= cp <= hi:
            return base + (cp - lo)
    return None


def glyph16(cp):
    i = idx16(cp)
    if i is None:
        return None
    off = i * 32
    return [[1 if ((bin16[off + r * 2] << 8) | bin16[off + r * 2 + 1]) & (1 << (15 - c)) else 0
             for c in range(16)] for r in range(16)]


def glyph24(cp):
    off = (cp - 0x4E00) * 72
    return [[1 if ((bin24[off + r * 3] << 16) | (bin24[off + r * 3 + 1] << 8) |
                   bin24[off + r * 3 + 2]) & (1 << (23 - c)) else 0
             for c in range(24)] for r in range(24)]


def canvas_draw(src, zoom, x, y):
    """buddy_font_draw_cells inner loop, verbatim."""
    cell = len(src)
    px = int(round(cell * zoom))
    fb = [[0] * CW for _ in range(CH)]
    for dy in range(px):
        sy = int(dy / zoom)
        if sy >= cell:
            continue
        for dx in range(px):
            sx = int(dx / zoom)
            if sx >= cell:
                continue
            if src[sy][sx]:
                fb[y + dy][x + dx] = 1
    return fb


def glass_of(fb):
    return [[fb[(gy * CH) // GLASS][(gx * CW) // GLASS] for gx in range(GLASS)]
            for gy in range(GLASS)]


def nearest(src, out):
    n = len(src)
    return [[src[(r * n) // out][(c * n) // out] for c in range(out)] for r in range(out)]


def coverage(src, out):
    n = len(src)
    res = [[0] * out for _ in range(out)]
    for r in range(out):
        r0, r1 = r * n // out, max(r * n // out + 1, (r + 1) * n // out)
        for c in range(out):
            c0, c1 = c * n // out, max(c * n // out + 1, (c + 1) * n // out)
            ink = sum(src[y][x] for y in range(r0, r1) for x in range(c0, c1))
            area = (r1 - r0) * (c1 - c0)
            res[r][c] = 1 if ink * 2 >= area else 0
    return res


def bbox(img):
    ys = [y for y in range(len(img)) if any(img[y])]
    xs = [x for x in range(len(img[0])) if any(img[y][x] for y in range(len(img)))]
    if not ys:
        return None
    return xs[0], ys[0], xs[-1], ys[-1]


def compare(gl, ref):
    """Best alignment within +-2 px; returns (diff, ink, pct)."""
    g = bbox(gl)
    r = bbox(ref)
    if not g or not r:
        return None
    best = None
    for dy in range(-2, 3):
        for dx in range(-2, 3):
            diff = 0
            ink = 0
            for y in range(len(ref)):
                for x in range(len(ref[0])):
                    if not ref[y][x]:
                        continue
                    ink += 1
                    gy = g[1] + (y - r[1]) + dy
                    gx = g[0] + (x - r[0]) + dx
                    v = gl[gy][gx] if 0 <= gy < GLASS and 0 <= gx < GLASS else 0
                    if v != ref[y][x]:
                        diff += 1
            if best is None or diff < best[0]:
                best = (diff, ink)
    return best[0], best[1], 100.0 * best[0] / max(best[1], 1)


def trial(label, src, zoom, size, y0):
    fb = canvas_draw(src, zoom, 60, y0)
    gl = glass_of(fb)
    for name, ref in (('nearest', nearest(src, size)), ('coverage', coverage(src, size))):
        d, ink, pct = compare(gl, ref)
        print(f'{label:<28} y={y0:<4} glass={size:>2} vs {name:<8} {d:>3}/{ink:<4} ink differ {pct:5.1f}%')


cp = 0x672A  # 未: thin verticals, thin horizontals, diagonals
g24 = glyph24(cp)
g16 = glyph16(cp)
print('candidates for a 24 glass px band (brand / date)')
for y0 in (8, 9, 10):
    trial('cjk24 @1.5', g24, 1.5, 24, y0)
print()
print('candidates for a 20 glass px band (status / weather)')
for y0 in (48, 50, 51):
    trial('cjk24 @1.25', g24, 1.25, 20, y0)
    trial('cjk16 @1.875', g16, 1.875, 20, y0)
print()
print('candidates for a 16 glass px band (task page title / tail)')
for y0 in (206, 207, 208):
    trial('cjk24 @1.0', g24, 1.0, 16, y0)
    trial('cjk16 @1.5', g16, 1.5, 16, y0)
