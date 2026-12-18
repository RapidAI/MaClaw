"""Ink delivered to the glass for each candidate label size -- corrected probe.

The earlier probes mapped the glass window as gx = x0*GLASS/CANVAS, which is
only right for the row axis. Columns are mirrored (BUDDY_DISPLAY_FLIP_X):
    glass gx <- canvas 359 - (gx*360)//240
so a cell drawn at canvas x0 lands near glass gx = (359-x0)*GLASS/CANVAS, and
canvas columns with c%3 == 1 are never sampled at all. Sampling at the wrong
window returned blank images and produced a false "16px table loses rows"
result.

For each candidate this prints the glass pixels the panel actually shows next
to the ideal reduction of the same glyph, so stroke loss is explicit.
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


def draw_cell(fb, src, zoom, x0, y0):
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
            if src[sy][sx]:
                fb[y0 + dy][x0 + dx] = 1


def sampled_cols(x0, px):
    """Glass columns whose canvas source lands inside [x0, x0+px)."""
    out = []
    for gx in range(GLASS):
        c = (CANVAS - 1) - (gx * CANVAS) // GLASS
        if x0 <= c < x0 + px:
            out.append(gx)
    return out


def sampled_rows(y0, px):
    out = []
    for gy in range(GLASS):
        c = (gy * CANVAS) // GLASS
        if y0 <= c < y0 + px:
            out.append(gy)
    return out


def glass_img(fb, x0, y0, px):
    cols = sampled_cols(x0, px)
    rows = sampled_rows(y0, px)
    return [''.join('#' if fb[(gy * CANVAS) // GLASS][(CANVAS - 1) - (gx * CANVAS) // GLASS]
                    else '.' for gx in cols) for gy in rows]


def ideal_img(src, G):
    S = len(src)
    return [''.join('#' if src[(S * r) // G][(S * c) // G] else '.' for c in range(G))
            for r in range(G)]


def ink(img):
    return sum(r.count('#') for r in img)


def run(label, src, zoom, x0, y0):
    fb = [[0] * CANVAS for _ in range(CANVAS)]
    draw_cell(fb, src, zoom, x0, y0)
    px = int(round(len(src) * zoom))
    got = glass_img(fb, x0, y0, px)
    G = int(round(px * GLASS / CANVAS))
    want = ideal_img(src, G)
    print(f'{label:<32} glass {len(got[0])}x{len(got)}  ink got {ink(got):>3} '
          f'ideal {ink(want):>3}  lost {ink(want) - ink(got):>3}')
    for a, b in zip(want, got):
        print(f'   {a}   {b}')
    print()


for cp in (0x672A, 0x8FDE, 0x63A5):
    print(f'=== U+{cp:04X} {chr(cp)} ===')
    run('A: 24px @1.25 (today y=50)', g24(cp), 1.25, 60, 50)
    run('B: 24px @1.50 (y=46)', g24(cp), 1.50, 61, 46)
    run('C: 16px @1.50 (y=50)', g16(cp), 1.50, 61, 50)
