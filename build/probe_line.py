"""Render a full UI line through each candidate path, exactly as shipped.

Mirrors buddy_font_draw_cells / buddy_font_draw_small (per-glyph advance from
the table's own metric, nearest-neighbour zoom) and buddy_display.stage_row
(rows forward, cols mirrored). Prints the glass band, so the two paths can be
compared as the panel shows them, not as the canvas holds them.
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


def ascii5x7(ch):
    """Same table family as buddy_font.c: 5 columns, bit0 = top row."""
    return None  # not modelled: 5x7 path is never the candidate below


def draw_line(table, zoom, x0, y0, text):
    """table 'c16' or 'c24'; returns canvas bitmap + total advance."""
    fb = [[0] * CANVAS for _ in range(CANVAS)]
    pen = 0
    for ch in text:
        cp = ord(ch)
        src = g16(cp) if table == 'c16' else g24(cp)
        if src is None:
            # 24px table has no Latin: fall back to a 15px block so the line
            # still has the right advance. Only used for ASCII comparisons.
            src = [[0] * 24 for _ in range(24)]
        cell = len(src)
        adv = round((12 if cp < 0x80 else 16) * zoom) if table == 'c16' \
            else round((18 if cp < 0x80 else 24) * zoom)
        px = int(round(cell * zoom))
        for dy in range(px):
            sy = int(dy / zoom)
            if sy >= cell:
                continue
            for dx in range(px):
                sx = int(dx / zoom)
                if sx >= cell:
                    continue
                if src[sy][sx] and 0 <= y0 + dy < CANVAS and 0 <= x0 + pen + dx < CANVAS:
                    fb[y0 + dy][x0 + pen + dx] = 1
        pen += adv
    return fb, pen


def glass_band(fb, x0, y0, w, h):
    """Panel view of the canvas rect: rows forward, cols mirrored."""
    rows = [gy for gy in range(GLASS) if y0 <= (gy * CANVAS) // GLASS < y0 + h]
    cols = [gx for gx in range(GLASS) if x0 <= (CANVAS - 1) - (gx * CANVAS) // GLASS < x0 + w]
    return [''.join('#' if fb[(gy * CANVAS) // GLASS][(CANVAS - 1) - (gx * CANVAS) // GLASS]
                    else '.' for gx in reversed(cols)) for gy in rows]


def show(label, table, zoom, y0, text, x0=None):
    cell = 16 if table == 'c16' else 24
    width = 0
    for ch in text:
        cp = ord(ch)
        width += round((12 if cp < 0x80 else 16) * zoom) if table == 'c16' \
            else round((18 if cp < 0x80 else 24) * zoom)
    if x0 is None:
        x0 = (CANVAS - width) // 2
    fb, pen = draw_line(table, zoom, x0, y0, text)
    band = glass_band(fb, x0, y0, pen, int(round(cell * zoom)))
    ink = sum(r.count('#') for r in band)
    print(f'{label:<30} x={x0:<4} y={y0:<4} glass {len(band[0])}x{len(band)}  ink {ink}')
    for r in band:
        print('   ' + r)
    print()


print('===== task page small text: title line 1 (y=206) =====')
show('A cjk24 @1.0 (ships now)', 'c24', 1.0, 206, '未连接')
show('B cjk16 @1.5 (ready, unused)', 'c16', 1.5, 206, '未连接')

print('===== task page tail (y=270) =====')
show('A cjk24 @1.0 (ships now)', 'c24', 1.0, 270, '待确认 3')
show('B cjk16 @1.5 (ready, unused)', 'c16', 1.5, 270, '待确认 3')

print('===== standby status (y=50), 20 glass px candidates =====')
show('A cjk24 @1.25 (ships now)', 'c24', 1.25, 50, '未连接')
show('B cjk16 @1.875 (20px, dup only)', 'c16', 1.875, 50, '未连接')
show('C cjk16 @1.5 (16px, crisp)', 'c16', 1.5, 50, '未连接')

print('===== standby brand (y=8), 24 glass px =====')
show('A cjk24 @1.5 (ships now)', 'c24', 1.5, 8, 'MaClaw Buddy')
