"""Per-axis bijection test for the cell renderer at a given zoom.

glass[gy][gx] <- canvas[gy*1.5][gx*1.5]   (stage_row, integer floor)
canvas[y0+dy][x0+dx] <- cell[int(dy/zoom)][int(dx/zoom)]

A source row is "seen" once when exactly one sampled canvas row maps to it.
dup (same source row twice) = thick stroke; lost (no sample) = missing stroke.
"""
CANVAS = 360
GLASS = 240


def axis(zoom, cell, o):
    """Return (order, dup, lost) for one axis: origin o, cell rows, zoom."""
    order = []
    for g in range(GLASS):
        c = (g * CANVAS) // GLASS
        d = c - o
        if d < 0:
            continue
        s = int(d / zoom)
        if s >= cell:
            break
        order.append(s)
    dup = len(order) - len(set(order))
    lost = cell - len(set(order))
    return order, dup, lost


def report(zoom, cell, label):
    good = []
    for o in range(3):
        _, dup, lost = axis(zoom, cell, 4 + o)  # any base, phase is what matters
        ok = dup == 0 and lost == 0
        if ok:
            good.append(o)
    print(f'{label:<26} zoom={zoom:<5} cell={cell:<3} clean o%3={good}')
    return good


for zoom, cell, label in ((1.5, 24, 'cjk24 (standby/title)'),
                          (1.5, 16, 'cjk16 (small text)'),
                          (1.25, 24, 'cjk24 label'),
                          (1.0, 24, 'cjk24 @1:1 (task page now)')):
    rows = report(zoom, cell, label + ' rows')
    cols = report(zoom, cell, label + ' cols')
    print(f'{"":26} rows_ok={rows} cols_ok={cols}')

print()
print('detail cjk24 @1.5, origin phase -> (dup, lost):')
for o in range(6, 12):
    _, dup, lost = axis(1.5, 24, o)
    print(f'  origin={o:<3} phase={o % 3} dup={dup:<3} lost={lost:<3}'
          f' {"CLEAN" if dup == 0 and lost == 0 else "dirty"}')
