"""Definitive check: is each candidate band exact, i.e. does every source row
and column reach the glass exactly once (no drop, no duplicate)?

Earlier probes mixed up the cell size (they assumed a 24px cell for the 16px
table), which produced false "16px loses half its ink" numbers. This one takes
the source cell size as a parameter and compares the glass image against the
source bitmap itself (the ideal, since glass size == source size for the exact
cases), so the verdict is unambiguous.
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


def render(src, zoom, x0, y0):
    """Canvas framebuffer of one cell, using the same loop as buddy_font.c."""
    cell = len(src)
    px = int(round(cell * zoom))
    fb = [[0] * CANVAS for _ in range(CANVAS)]
    for dy in range(px):
        sy = int(dy / zoom)
        if sy >= cell:
            continue
        for dx in range(px):
            sx = int(dx / zoom)
            if sx >= cell:
                continue
            if src[sy][sx]:
                fb[y0 + dy][x0 + dx] = 1
    return fb, px


def glass_view(fb, x0, y0, px):
    """The glass pixels the panel shows for the cell drawn at (x0,y0)."""
    rows, cols = [], []
    for gy in range(GLASS):
        c = (gy * CANVAS) // GLASS
        if y0 <= c < y0 + px:
            rows.append(gy)
    for gx in range(GLASS):
        c = (CANVAS - 1) - (gx * CANVAS) // GLASS
        if x0 <= c < x0 + px:
            cols.append(gx)
    return [''.join('#' if fb[(gy * CANVAS) // GLASS][(CANVAS - 1) - (gx * CANVAS) // GLASS]
                    else '.' for gx in cols) for gy in rows]


def src_img(src):
    return [''.join('#' if v else '.' for v in r) for r in src]


def ink(img):
    return sum(r.count('#') for r in img)


def verdict(label, src, zoom, x0, y0):
    fb, px = render(src, zoom, x0, y0)
    got = glass_view(fb, x0, y0, px)
    want = src_img(src)
    want_r = [r[::-1] for r in want]       # columns are mirrored on this panel
    exact_fwd = got == want
    exact_mir = got == want_r
    G = len(got[0]) if got else 0
    print(f'{label:<38} glass {G:>2}px  ink {ink(got):>3}/{ink(want):>3}  '
          f'{"EXACT" if (exact_fwd or exact_mir) else "LOSSY"}')
    return exact_fwd or exact_mir


print('Standby label line: today vs candidates (24px cell = 16 glass at zoom 1.0)')
print()
for cp in (0x672A, 0x8FDE, 0x63A5, 0x5B57):
    print(f'U+{cp:04X} {chr(cp)}')
    verdict('  now:  24px @1.25 at y=50', g24(cp), 1.25, 60, 50)
    verdict('  24px @1.50 at y=50', g24(cp), 1.50, 60, 50)
    verdict('  24px @1.50 at y=51', g24(cp), 1.50, 60, 51)
    verdict('  16px @1.50 at y=50', g16(cp), 1.50, 60, 50)
    verdict('  16px @1.50 at y=51', g16(cp), 1.50, 60, 51)
    print()
