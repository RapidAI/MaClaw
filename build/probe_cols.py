"""Column-axis twin of probe_phase2.

Rows:  glass gy shows canvas floor(1.5*gy)              -> sampled c%3 in {0,1}
Cols:  glass gx shows canvas 359 - floor(1.5*gx)        -> sampled c%3 in {0,2}
       (BUDDY_DISPLAY_FLIP_X compensates the 180 deg mount, so the sampled
        column set is the mirror of the row set)

A band is exact when each glass pixel shows the ideal reduction of the cell,
in either direction: forward for rows, mirrored for columns.
"""
CANVAS = 360
GLASS = 240


def cols_shown(S, zoom, ox):
    cell_px = int(round(S * zoom))
    out = []
    for g in range(GLASS):
        c = (CANVAS - 1) - (g * CANVAS) // GLASS
        d = c - ox
        if d < 0 or d >= cell_px:
            continue
        out.append(int(d / zoom))
    return out


def rows_shown(S, zoom, oy):
    cell_px = int(round(S * zoom))
    out = []
    for g in range(GLASS):
        c = (g * CANVAS) // GLASS
        d = c - oy
        if d < 0 or d >= cell_px:
            continue
        out.append(int(d / zoom))
    return out


def ideal(S, G):
    return [(S * k) // G for k in range(G)]


def exact_rows(S, zoom, oy):
    G = int(round(S * zoom * 2 / 3))
    return rows_shown(S, zoom, oy) == ideal(S, G)


def exact_cols(S, zoom, ox):
    G = int(round(S * zoom * 2 / 3))
    return cols_shown(S, zoom, ox) == list(reversed(ideal(S, G)))


print(f'{"S":>3} {"zoom":>5} {"glass":>6}  rows origin%3   cols origin%3')
for S, zoom in ((24, 1.5), (16, 1.5), (16, 3.0), (24, 1.0), (24, 1.25)):
    r = sorted({o % 3 for o in range(9) if exact_rows(S, zoom, o)})
    c = sorted({o % 3 for o in range(9) if exact_cols(S, zoom, o)})
    G = int(round(S * zoom * 2 / 3))
    print(f'{S:>3} {zoom:>5} {G:>6}  {str(r):<15} {str(c):<15}')

print()
print('detail 16@1.5 columns (mirrored ideal), origin 0..8:')
for ox in range(9):
    print(f'  ox={ox:<3} %3={ox % 3}  exact={exact_cols(16, 1.5, ox)}')
print()
print('detail 24@1.5 columns, origin 0..8:')
for ox in range(9):
    print(f'  ox={ox:<3} %3={ox % 3}  exact={exact_cols(24, 1.5, ox)}')
