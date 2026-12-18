"""Which (cell table size, zoom, origin phase) makes the panel show exactly the
ideal reduction of a glyph?

Pipeline (both real):
  buddy_font_draw_cells:  canvas[o + d] = cell[int(d / zoom)]
  buddy_display.stage_row: glass[g]     = canvas[(g * 360) // 240]

Exactness is pure geometry, not ink: glass pixel g shows source row s(g); the
band is exact when s(g) equals the ideal floor reduction of the cell to the
band's glass height, i.e. s(k) == (S * k) // G for k = 0..G-1 where
G = round(S * zoom / 1.5). When no origin gives that, the band is lossy in a
way no glyph survives (a 1px stroke lands on a row the panel never samples).
"""

CANVAS = 360
GLASS = 240


def sequence(S, zoom, origin):
    """Source rows the panel shows for a cell at canvas origin `origin`."""
    cell_px = int(round(S * zoom))
    out = []
    for g in range(GLASS):
        c = (g * CANVAS) // GLASS
        d = c - origin
        if d < 0:
            continue
        s = int(d / zoom)          # C truncation toward zero
        if s >= S:                 # S source rows, not the magnified height
            break
        out.append(s)
    return out


def exact(S, zoom, origin):
    seq = sequence(S, zoom, origin)
    G = int(round(S * zoom * 2 / 3))
    if len(seq) != G:
        return False, len(seq), G
    for k, s in enumerate(seq):
        if s != (S * k) // G:
            return False, len(seq), G
    return True, len(seq), G


print('origin phases that reproduce the ideal reduction exactly')
print(f'{"table":>7} {"zoom":>5} {"glass":>5}  clean origin%3   rows/glass')
for S, zoom in ((24, 1.5), (24, 1.25), (24, 1.0), (16, 1.5), (16, 1.25), (16, 1.875)):
    good = [o for o in range(0, 9) if exact(S, zoom, o)[0]]
    _, n, G = exact(S, zoom, good[0] if good else 0)
    print(f'{S:>7} {zoom:>5} {G:>5}  {sorted({o % 3 for o in good})!s:<14} {n}/{G}')

print()
print('per-origin detail, 24px table @1.0 (task page title today)')
for o in range(0, 7):
    ok, n, G = exact(24, 1.0, o)
    print(f'  origin={o:<3} %3={o % 3}  exact={ok}  rows={n}  glass={G}')
print()
print('per-origin detail, 24px table @1.25 (standby label today)')
for o in range(0, 7):
    ok, n, G = exact(24, 1.25, o)
    print(f'  origin={o:<3} %3={o % 3}  exact={ok}  rows={n}  glass={G}')
print()
print('per-origin detail, 16px table @1.5 (the generated cjk16 table)')
for o in range(0, 7):
    ok, n, G = exact(16, 1.5, o)
    print(f'  origin={o:<3} %3={o % 3}  exact={ok}  rows={n}  glass={G}')
print()
print('per-origin detail, 24px table @1.5 (standby title today)')
for o in range(0, 7):
    ok, n, G = exact(24, 1.5, o)
    print(f'  origin={o:<3} %3={o % 3}  exact={ok}  rows={n}  glass={G}')
