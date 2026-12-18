"""Which (cell, zoom) pairs map 1:1 onto the 240px glass?

buddy_display point-samples the 360 canvas down to 240:
    glass row gy <- canvas row (gy*360)//240     (canvas rows with c%3 in {0,1})
    glass col gx <- canvas col 359-(gx*360)//240 (canvas cols with c%3 in {0,2})

A pair is "exact" when the glass pixels of one cell show exactly the ideal
reduction of the source cell (floor(S*g/G)) with no source row or column
dropped twice and none skipped. Pairs that are not exact lose about a third of
the stroke rows, which is what makes a magnified 24px glyph look chewed.

Reports the glass size of each pair so a size can be picked deliberately
instead of arriving at an unmappable zoom by accident.
"""
CANVAS = 360
GLASS = 240


def cell_px(S, zoom):
    return int(round(S * zoom))


def glass_size(S, zoom):
    return int(round(cell_px(S, zoom) * GLASS / CANVAS))


def rows_shown(S, zoom, oy):
    px = cell_px(S, zoom)
    out = []
    for g in range(GLASS):
        c = (g * CANVAS) // GLASS
        d = c - oy
        if 0 <= d < px:
            out.append(int(d / zoom))
    return out


def cols_shown(S, zoom, ox):
    px = cell_px(S, zoom)
    out = []
    for g in range(GLASS):
        c = (CANVAS - 1) - (g * CANVAS) // GLASS
        d = c - ox
        if 0 <= d < px:
            out.append(int(d / zoom))
    return out


def ideal(S, G):
    return [(S * k) // G for k in range(G)]


def exact_rows(S, zoom, oy):
    return rows_shown(S, zoom, oy) == ideal(S, glass_size(S, zoom))


def exact_cols(S, zoom, ox):
    return cols_shown(S, zoom, ox) == list(reversed(ideal(S, glass_size(S, zoom))))


print(f'{"cell":>4} {"zoom":>6} {"canvas":>6} {"glass":>6}  {"row phase":<14} {"col phase":<14}')
for S, zoom in ((16, 1.0), (16, 1.5), (16, 1.875), (16, 2.0), (16, 3.0),
                (24, 1.0), (24, 1.25), (24, 1.5), (24, 2.0)):
    r = [o % 3 for o in range(9) if exact_rows(S, zoom, o)]
    c = [o % 3 for o in range(9) if exact_cols(S, zoom, o)]
    r = sorted(set(r))
    c = sorted(set(c))
    print(f'{S:>4} {zoom:>6} {cell_px(S, zoom):>6} {glass_size(S, zoom):>6}  '
          f'{str(r) if r else "none":<14} {str(c) if c else "none":<14}')

print()
print('16px table at 1.875 zoom, row detail (origin 0..8):')
for oy in range(9):
    print(f'  oy={oy:<3} %3={oy % 3}  exact={exact_rows(16, 1.875, oy)}')
