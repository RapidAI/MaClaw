"""Ground truth for the 16px-table path at zoom 1.875 (30 canvas -> 20 glass).

Renders a real string with the same loop buddy_font.c uses, then walks the
panel's actual sampling map and reports which SOURCE rows/columns never reach
the glass. A dropped source row/column is a lost stroke; duplicated ones are
just magnification and are fine.
"""
CANVAS = 360
GLASS = 240

bin16 = open('buddy/firmware/main/cjk16.bin', 'rb').read()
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


def advance(cp, zoom):
    return int(round((12 if cp < 0x80 else 16) * zoom))


def render_line(text, zoom, x0, y0):
    """Canvas framebuffer for a whole line, matching buddy_font_draw_small."""
    px = int(round(16 * zoom))
    fb = [[0] * CANVAS for _ in range(CANVAS)]
    pen = x0
    for ch in text:
        cp = ord(ch)
        if cp < 0x20:
            continue
        cell = g16(cp)
        if cell is None:
            continue
        for dy in range(px):
            sy = int(dy / zoom)
            if sy >= 16:
                continue
            for dx in range(px):
                sx = int(dx / zoom)
                if sx >= 16:
                    continue
                if cell[sy][sx]:
                    fb[y0 + dy][pen + dx] = 1
        pen += advance(cp, zoom)
    return fb, px


def source_hits(text, zoom, x0, y0, px):
    """(glyph index, source row/col) pairs that the glass actually shows."""
    rows, cols = set(), set()
    for gy in range(GLASS):
        c = (gy * CANVAS) // GLASS
        if y0 <= c < y0 + px:
            rows.add(c - y0)
    for gx in range(GLASS):
        c = (CANVAS - 1) - (gx * CANVAS) // GLASS
        if x0 <= c < x0 + px:
            cols.add(c - x0)
    src_rows = {int(r / zoom) for r in rows}
    src_cols = {int(c / zoom) for c in cols}
    lost_r = [r for r in range(16) if r not in src_rows]
    lost_c = [c for c in range(16) if c not in src_cols]
    return lost_r, lost_c


ZOOM = 1.875
print(f'16px table @ zoom {ZOOM}: 30 canvas px -> 20 glass px')
print()
print('row phase (y % 3 -> source rows never sampled):')
for y in range(45, 56):
    lost, _ = source_hits('未连接', ZOOM, 60, y, int(round(16 * ZOOM)))
    print(f'   y={y:<3} y%3={y % 3}  lost rows {lost if lost else "none"}')

print()
print('column phase (x % 3 -> source cols never sampled):')
for x in range(60, 71):
    _, lost = source_hits('未连接', ZOOM, x, 50, int(round(16 * ZOOM)))
    print(f'   x={x:<3} x%3={x % 3}  lost cols {lost if lost else "none"}')

print()
print('real standby strings, centred, at the phases the code would use:')
for text in ('未连接', '未连接 · 静音', '待确认 5', '旧 多云 26°C', '北京市朝阳区'):
    w = sum(advance(ord(c), ZOOM) for c in text if ord(c) >= 0x20)
    x = (CANVAS - w) // 2
    lost_r, lost_c = source_hits(text, ZOOM, x, 50, int(round(16 * ZOOM)))
    print(f'   {text:<12} w={w:<4} x={x:<4} x%3={x % 3}  '
          f'lost rows {lost_r if lost_r else "none"}  lost cols {lost_c if lost_c else "none"}')
