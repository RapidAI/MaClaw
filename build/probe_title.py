"""Render a real task title through the shipping pipeline and print the glass.

zoom 1.0 (what the task page does today) vs zoom 1.5, both point sampled 3:2
exactly like buddy_display.stage_row.
"""
CANVAS = 360
GLASS = 240
bin24 = open('buddy/firmware/main/cjk24_cjk.bin', 'rb').read()
ext = open('buddy/firmware/main/cjk24_ext.bin', 'rb').read()
EXTRA = [0x00B0, 0x00B7, 0x00D7, 0x2013, 0x2014, 0x2026, 0x2103]
for cp in range(0x3000, 0x3040):
    EXTRA.append(cp)
for cp in range(0xFF00, 0xFF00 + 0xF0):
    EXTRA.append(cp)


def glyph24(cp):
    if 0x4E00 <= cp <= 0x9FFF:
        blob, off = bin24, (cp - 0x4E00) * 72
    elif cp in EXTRA:
        blob, off = ext, EXTRA.index(cp) * 72
    else:
        return None
    return [[1 if ((blob[off + r * 3] << 16) | (blob[off + r * 3 + 1] << 8) |
                   blob[off + r * 3 + 2]) & (1 << (23 - c)) else 0
             for c in range(24)] for r in range(24)]


def ascii_cell(ch):
    return glyph24(ord(ch)) if ord(ch) >= 0x20 else None


def draw_text(text, zoom, x0, y0, max_w):
    fb = [[0] * CANVAS for _ in range(CANVAS)]
    cell_px = int(round(24 * zoom))
    pen = 0
    for ch in text:
        adv = int(round((12 if ch == ' ' else 18) * zoom)) if ord(ch) < 0x80 else int(round(24 * zoom))
        if pen + adv > max_w:
            break
        src = ascii_cell(ch) if ord(ch) < 0x80 else glyph24(ord(ch))
        if src:
            for dy in range(cell_px):
                sy = int(dy / zoom)
                if sy >= 24:
                    continue
                for dx in range(cell_px):
                    sx = int(dx / zoom)
                    if sx >= 24:
                        continue
                    px, py = x0 + pen + dx, y0 + dy
                    if 0 <= px < CANVAS and 0 <= py < CANVAS:
                        fb[py][px] = src[sy][sx]
        pen += adv
    return fb


def glass(fb):
    return [[fb[(gy * CANVAS) // GLASS][(gx * CANVAS) // GLASS] for gx in range(GLASS)]
            for gy in range(GLASS)]


def show(gl, y0, y1, label):
    print(label)
    rows = [r for r in range(y0, y1) if any(gl[r])]
    if not rows:
        print('  <empty>')
        return
    cols = [c for c in range(GLASS) if any(gl[r][c] for r in range(y0, y1))]
    for r in range(rows[0], rows[-1] + 1):
        print('  ' + ''.join('#' if gl[r][c] else '.' for c in range(cols[0], cols[-1] + 1)))


TITLE = '验证任务 0'
for zoom, y in ((1.0, 206), (1.5, 188)):
    fb = draw_text(TITLE, zoom, 20, y, 320)
    gl = glass(fb)
    show(gl, y * 2 // 3, (y * 2 // 3) + 26,
         f'"{TITLE}" zoom {zoom} at canvas y={y} (glass rows {y * 2 // 3}..)')
    print()
