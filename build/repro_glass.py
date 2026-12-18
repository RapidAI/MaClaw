"""Reproduce what the NV3023 glass actually shows for a standby line.

Mirrors buddy_font_draw_cells (24px cell, nearest-neighbour zoom) and
buddy_display's 3:2 point sampling of the 360 canvas onto the 240 panel.
"""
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


def panel(fb):
    return [[fb[(gy * CH) // GLASS][(gx * CW) // GLASS] for gx in range(GLASS)]
            for gy in range(GLASS)]


def show(rows, x0, y0, w, h, label):
    print(label)
    for r in rows[y0:y0 + h]:
        print(''.join('#' if v else '.' for v in r[x0:x0 + w]))
    print()


g = glyph24(0x672A)
show(g, 0, 0, 24, 24, 'source 24x24 未')

# zoom 1.5 -> 36 canvas px -> 24 glass px (point-to-point)
fb = canvas_draw(g, 1.5, 60, 8)
p = panel(fb)
show(p, 40, 5, 24, 24, 'zoom 1.5: 36 canvas -> 24 glass (date/brand)')

# zoom 1.25 -> 30 canvas px -> 20 glass px (dropped rows)
fb = canvas_draw(g, 1.25, 60, 46)
p = panel(fb)
show(p, 40, 30, 20, 20, 'zoom 1.25: 30 canvas -> 20 glass (status/weather)')

# zoom 1.0 -> 24 canvas px -> 16 glass px (worst case, 1 in 3 rows dropped)
fb = canvas_draw(g, 1.0, 60, 206)
p = panel(fb)
show(p, 40, 137, 16, 16, 'zoom 1.0: 24 canvas -> 16 glass (task title/tail)')
