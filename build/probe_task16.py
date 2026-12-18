"""Decide the task-page small text path by what reaches the 240px glass.

Both candidate paths deliver 16 physical px on the NV3023 module:
  A) 24px table, zoom 1.0  -> canvas cell 24 -> glass 16 (8 of 24 source
     rows/cols are never sampled, so it is a lossy floor reduction)
  B) 16px table, zoom 1.5  -> canvas cell 24 -> glass 16 (1:1 when the band
     origin phase is right, see probe_exact16)

Renders the real task-page coordinates and prints the glass pixels plus the
ink actually delivered, next to the ideal reduction of the same glyph.
"""
CANVAS = 360
GLASS = 240

bin16 = open('buddy/firmware/main/cjk16.bin', 'rb').read()
bin24 = open('buddy/firmware/main/cjk24_cjk.bin', 'rb').read()
R16 = [(0x3000, 0x303F, 112), (0x4E00, 0x9FFF, 176), (0xFF00, 0xFFEF, 21168)]
E16 = [0x00B0, 0x00B7, 0x00D7, 0x2013, 0x2014, 0x2026, 0x2103, 0x2190,
       0x2191, 0x2192, 0x2193, 0x25CB, 0x25CF, 0x2605, 0x2606, 0x2713, 0x2717]


def idx16(cp):
    if 0x20 <= cp <= 0x7E:
        return cp - 0x20
    if cp in E16:
        return 95 + E16.index(cp)
    for lo, hi, base in R16:
        if lo <= cp <= hi:
            return base + (cp - lo)
    return None


def g16(cp):
    i = idx16(cp)
    if i is None:
        return None
    off = i * 32
    return [[1 if ((bin16[off + r * 2] << 8) | bin16[off + r * 2 + 1]) & (1 << (15 - c)) else 0
             for c in range(16)] for r in range(16)]


def g24(cp):
    if not (0x4E00 <= cp <= 0x9FFF):
        return None
    off = (cp - 0x4E00) * 72
    return [[1 if ((bin24[off + r * 3] << 16) | (bin24[off + r * 3 + 1] << 8) |
                   bin24[off + r * 3 + 2]) & (1 << (23 - c)) else 0
             for c in range(24)] for r in range(24)]


def draw(fb, src, zoom, x0, y0):
    cell = len(src)
    px = int(round(cell * zoom))
    for dy in range(px):
        sy = int(dy / zoom)
        if sy >= cell:
            continue
        for dx in range(px):
            sx = int(dx / zoom)
            if sx >= cell:
                continue
            if src[sy][sx] and 0 <= y0 + dy < CANVAS and 0 <= x0 + dx < CANVAS:
                fb[y0 + dy][x0 + dx] = 1
    return px


def glass_of(fb, x0, y0, px):
    """What the panel shows for the cell's own window.

    Rows: gy reads canvas (gy*360)//240 (forward).
    Cols: gx reads canvas 359-(gx*360)//240 (mirrored by BUDDY_DISPLAY_FLIP_X),
    so the window is mirrored back to canvas order for a side-by-side print.
    """
    rows = [gy for gy in range(GLASS) if y0 <= (gy * CANVAS) // GLASS < y0 + px]
    cols = [gx for gx in range(GLASS)
            if x0 <= (CANVAS - 1) - (gx * CANVAS) // GLASS < x0 + px]
    return [''.join('#' if fb[(gy * CANVAS) // GLASS][(CANVAS - 1) - (gx * CANVAS) // GLASS]
                    else '.' for gx in reversed(cols)) for gy in rows]


def ideal(src, G):
    S = len(src)
    return [''.join('#' if src[(S * r) // G][(S * c) // G] else '.' for c in range(G))
            for r in range(G)]


def ink(img):
    return sum(r.count('#') for r in img)


def run(label, src, zoom, x0, y0):
    fb = [[0] * CANVAS for _ in range(CANVAS)]
    px = draw(fb, src, zoom, x0, y0)
    got = glass_of(fb, x0, y0, px)
    G = len(got[0])
    want = ideal(src, G)
    print(f'{label:<38} glass {len(got[0])}x{len(got)}  ink {ink(got):>3} / ideal {ink(want):>3}  '
          f'delta {ink(got) - ink(want):+d}')
    for a, b in zip(want, got):
        print(f'   {a}   {b}')
    print()


# Task page: title line 1 at y=206, tail at y=270 (see buddy_ui.c).
for cp, x in ((0x672A, 96), (0x8FDE, 120), (0x63A5, 144)):
    print(f'=== U+{cp:04X} {chr(cp)}  task title line, y=206 ===')
    run(f'A: cjk24 @1.0  x={x} y=206', g24(cp), 1.0, x, 206)
    run(f'B: cjk16 @1.5  x={x} y=205', g16(cp), 1.5, x, 205)

print('=== ASCII "M" (Latin task name) ===')
for label, src, zoom, y in (('A: cjk24 @1.0 y=206', g24(0x672A), 1.0, 206),):
    pass
# ASCII lives in the 16px table only for this comparison: the 24px table has no
# Latin, the 5x7 path is the alternative and is 7px canvas tall by construction.
run('B: cjk16 @1.5 y=205 "M"', g16(ord('M')), 1.5, 96, 205)
