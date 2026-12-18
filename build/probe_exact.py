"""Exact-pixel check for the 24px table drawn at zoom 1.5 on the NV3023 glass.

buddy_font_draw_cells:  canvas[x + pen + dx][y + dy] = cell[int(dy/1.5)][int(dx/1.5)]
buddy_display stage_row: glass[gx][gy] = canvas[floor(1.5*gx)][floor(1.5*gy)]

A source pixel (sc, sr) is reproduced exactly when it lands on at least one
sampled canvas pixel and no sampled canvas pixel comes from a different source
pixel. That only happens for particular (x0, y0) phases, and the phases differ
per axis. This prints, for each candidate phase, how many of the 24x24 source
pixels survive and how many glass pixels are wrong.
"""
CW = CH = 360
GLASS = 240
bin24 = open('buddy/firmware/main/cjk24_cjk.bin', 'rb').read()


def glyph24(cp):
    off = (cp - 0x4E00) * 72
    return [[1 if ((bin24[off + r * 3] << 16) | (bin24[off + r * 3 + 1] << 8) |
                   bin24[off + r * 3 + 2]) & (1 << (23 - c)) else 0
             for c in range(24)] for r in range(24)]


def draw(src, zoom, x0, y0, cell=24):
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
            px, py = x0 + dx, y0 + dy
            if 0 <= px < CW and 0 <= py < CH:
                fb[py][px] = src[sy][sx]
    return fb


def glass(fb):
    return [[fb[(gy * CH) // GLASS][(gx * CW) // GLASS] for gx in range(GLASS)]
            for gy in range(GLASS)]


def score(src, x0, y0, zoom=1.5):
    """Compare the glass to the source pixel-for-pixel at 1:1 scale."""
    gl = glass(draw(src, zoom, x0, y0))
    ox, oy = (x0 * GLASS) // CW, (y0 * GLASS) // CW
    ink = sum(sum(r) for r in src)
    lost = 0
    for sr in range(24):
        for sc in range(24):
            if not src[sr][sc]:
                continue
            gx, gy = ox + sc, oy + sr
            if not (0 <= gx < GLASS and 0 <= gy < GLASS) or not gl[gy][gx]:
                lost += 1
    extra = 0
    for gy in range(GLASS):
        for gx in range(GLASS):
            if gl[gy][gx] and not (0 <= gx - ox < 24 and 0 <= gy - oy < 24 and
                                   src[gy - oy][gx - ox]):
                extra += 1
    return lost, extra, ink


src = glyph24(0x672A)
print('24px table @ zoom 1.5 (36 canvas -> 24 glass)')
for y0 in range(8, 14):
    row = []
    for x0 in (18, 19, 20, 21, 24):
        lost, extra, ink = score(src, x0, y0)
        row.append(f'x{x0}:{lost}L/{extra}E')
    print(f'  y={y0:<3} ' + '  '.join(row))

best = []
for y0 in range(6, 20):
    for x0 in range(12, 30):
        lost, extra, _ = score(src, x0, y0)
        if lost == 0 and extra == 0:
            best.append((x0, y0))
print()
print('exact (x0, y0) in 12..29 x 6..19:', best[:12], '...' if len(best) > 12 else '')
print('x0 residues that work:', sorted({x % 3 for x, _ in best}),
      ' y0 residues:', sorted({y % 3 for _, y in best}))
