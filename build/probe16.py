"""Does a 16-row glyph drawn at canvas zoom 1.5 survive the panel's 3:2 point
sampling? Compare the glass rows with the source rows, row by row."""
CW = CH = 360
GLASS = 240

bin16 = open('buddy/firmware/main/cjk16.bin', 'rb').read()
bin24 = open('buddy/firmware/main/cjk24_cjk.bin', 'rb').read()

RANGES16 = [(0x3000, 0x303F, 112), (0x4E00, 0x9FFF, 176), (0xFF00, 0xFFEF, 21168)]
EXTRAS16 = [0x00B0, 0x00B7, 0x00D7, 0x2013, 0x2014, 0x2026, 0x2103,
            0x2190, 0x2191, 0x2192, 0x2193, 0x25CB, 0x25CF, 0x2605,
            0x2606, 0x2713, 0x2717]


def idx16(cp):
    if 0x20 <= cp <= 0x7E:
        return cp - 0x20
    if cp in EXTRAS16:
        return 95 + EXTRAS16.index(cp)
    for lo, hi, base in RANGES16:
        if lo <= cp <= hi:
            return base + (cp - lo)
    return None


def glyph16(cp):
    i = idx16(cp)
    off = i * 32
    return [[1 if ((bin16[off + r * 2] << 8) | bin16[off + r * 2 + 1]) & (1 << (15 - c)) else 0
             for c in range(16)] for r in range(16)]


def glyph24(cp):
    off = (cp - 0x4E00) * 72
    return [[1 if ((bin24[off + r * 3] << 16) | (bin24[off + r * 3 + 1] << 8) |
                   bin24[off + r * 3 + 2]) & (1 << (23 - c)) else 0
             for c in range(24)] for r in range(24)]


def canvas(src, zoom, x, y):
    """buddy_font_draw_cells: nearest-neighbour zoom of the cell."""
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


def glass(fb):
    return [[fb[(gy * CH) // GLASS][(gx * CW) // GLASS] for gx in range(GLASS)]
            for gy in range(GLASS)]


def art(rows, x0, y0, w, h):
    return [''.join('#' if v else '.' for v in rows[y0 + r][x0:x0 + w]) for r in range(h)]


def crop(gl):
    """Glass ink bounding box."""
    ys = [y for y in range(GLASS) for x in range(GLASS) if gl[y][x]]
    xs = [x for x in range(GLASS) for y in range(GLASS) if gl[y][x]]
    return min(xs), min(ys), max(xs), max(ys)


def compare(label, src, zoom, cx, cy):
    fb = canvas(src, zoom, cx, cy)
    gl = glass(fb)
    x0, y0, x1, y1 = crop(gl)
    h = y1 - y0 + 1
    w = x1 - x0 + 1
    print(f'--- {label}: cell {len(src)} @ {zoom} -> glass {w}x{h}')
    # Row-by-row: does glass row r equal source row r (scaled)?
    sy = [r * len(src) // h for r in range(h)]
    print('   source rows shown:', sy)
    missing = [r for r in range(len(src)) if r not in sy]
    print('   source rows never shown:', missing)
    print('   ink rows source:', sum(1 for r in src if any(r)),
          ' glass:', sum(1 for r in gl[y0:y1 + 1] if any(r)))
    return gl, x0, y0, w, h


if __name__ == '__main__':
    cp = 0x672A
    g16 = glyph16(cp)
    g24 = glyph24(cp)
    print('source 16-row glyph 未')
    for line in art(g16, 0, 0, 16, 16):
        print('  ' + line)
    compare('cjk16 @1.5 (24 canvas)', g16, 1.5, 60, 9)
    compare('cjk16 @3.0 (48 canvas)', g16, 3.0, 60, 9)
    compare('cjk24 @1.5 (36 canvas)', g24, 1.5, 60, 9)
    compare('cjk24 @1.25 (30 canvas)', g24, 1.25, 60, 9)
    compare('cjk24 @1.0 (24 canvas)', g24, 1.0, 60, 9)
