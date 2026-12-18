"""Pick the crisp size for each text band by per-axis bijection.

canvas[y0+dy][x0+dx] <- cell[int(dy/zoom)][int(dx/zoom)]   (font renderer)
glass gy  <- canvas (gy*360)//240                          (stage_row, rows)
glass gx  <- canvas 359-(gx*360)//240                      (mirrored cols)

A band is crisp only when every source row/col reaches the glass exactly once:
lost > 0 is a missing stroke, dup > 0 is a thickened one.
"""
CANVAS = 360
GLASS = 240


def axis(zoom, cell, o, mirror):
    order = []
    px = int(round(cell * zoom))
    for g in range(GLASS):
        c = ((CANVAS - 1) - (g * CANVAS) // GLASS) if mirror else ((g * CANVAS) // GLASS)
        d = c - o
        if d < 0 or d >= px:
            continue
        order.append(int(d / zoom))
    return order


def report(zoom, cell, label, glass_px):
    for mirror, name in ((False, 'rows'), (True, 'cols')):
        best = None
        for o in range(9):
            order = axis(zoom, cell, o, mirror)
            dup = len(order) - len(set(order))
            lost = cell - len(set(order))
            if best is None or (lost, dup) < (best[1], best[2]):
                best = (o % 3, lost, dup)
        flag = 'CRISP' if best[1] == 0 and best[2] == 0 else 'lossy'
        print(f'{label:<16} {glass_px:>2} glass px  {name}  best o%3={best[0]} '
              f'lost={best[1]:<2} dup={best[2]:<2} {flag}')


for zoom, cell, label, g in ((1.0, 24, 'cjk24 @1.00', 16),
                             (1.5, 16, 'cjk16 @1.50', 16),
                             (1.25, 24, 'cjk24 @1.25', 20),
                             (1.875, 16, 'cjk16 @1.875', 20),
                             (1.5, 24, 'cjk24 @1.50', 24),
                             (2.25, 16, 'cjk16 @2.25', 24)):
    report(zoom, cell, label, g)

print()
print('16px table @1.5, origin phase detail (rows need 1|2, cols need 0|2):')
for o in range(6):
    r = axis(1.5, 16, o, False)
    c = axis(1.5, 16, o, True)
    print(f'  o={o} o%3={o % 3}  rows lost={16 - len(set(r))} dup={len(r) - len(set(r))}   '
          f'cols lost={16 - len(set(c))} dup={len(c) - len(set(c))}')
