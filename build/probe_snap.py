"""Which (cell table, zoom, origin phase) survive the 3:2 downsample exactly?

Pipeline:
  buddy_font_draw_cells: canvas[y0 + dy][x0 + dx] = cell[int(dy/zoom)][int(dx/zoom)]
  buddy_display.stage_row: glass[gy][gx] = canvas[gy*1.5][gx*1.5]   (integer)
A band is legible only when the composite map glass -> source is a bijection
(every source row/col appears exactly once: no duplicated stroke, no lost row).
"""
CANVAS = GLASS = 360
GLASS = 240


def rows_seen(zoom, cell, y0):
    out = []
    for gy in range(GLASS):
        c = (gy * CANVAS) // GLASS
        dy = c - y0
        if dy < 0:
            continue
        sy = int(dy / zoom)
        if sy >= cell:
            break
        out.append(sy)
    return out


def verdict(zoom, cell, y0):
    seen = rows_seen(zoom, cell, y0)
    steps = [b - a for a, b in zip(seen, seen[1:])]
    dup = sum(1 for s in steps if s == 0)
    skip = sum(1 for s in steps if s >= 2)
    full = len(set(seen)) == cell
    return dup, skip, full, len(seen)


for cell, zoom, note in ((24, 1.5, 'cjk24 @1.5 -> 24 glass'),
                         (24, 1.25, 'cjk24 @1.25 -> 20 glass'),
                         (24, 1.0, 'cjk24 @1.0 -> 16 glass (ships on the task page)'),
                         (16, 1.5, 'cjk16 @1.5 -> 16 glass'),
                         (16, 1.875, 'cjk16 @1.875 -> 20 glass'),
                         (16, 2.25, 'cjk16 @2.25 -> 24 glass')):
    good, bad = [], []
    for y0 in range(0, 9):
        dup, skip, full, n = verdict(zoom, cell, y0)
        (good if (dup == 0 and skip == 0 and full) else bad).append(y0)
    print(f'{note:<46} clean y%3={sorted({y % 3 for y in good})} '
          f'dirty y%3={sorted({y % 3 for y in bad})}')

print()
print('detail, 24px table at zoom 1.5:')
for y0 in range(6, 13):
    dup, skip, full, n = verdict(1.5, 24, y0)
    print(f'  y0={y0:<3} y%3={y0 % 3} glass rows={n:<3} dup={dup:<2} skip={skip:<2} full={full}')
print()
print('detail, 16px table at zoom 1.5:')
for y0 in range(6, 13):
    dup, skip, full, n = verdict(1.5, 16, y0)
    print(f'  y0={y0:<3} y%3={y0 % 3} glass rows={n:<3} dup={dup:<2} skip={skip:<2} full={full}')
print()
print('detail, 24px table at zoom 1.0 (task page today):')
for y0 in (206, 207, 208):
    dup, skip, full, n = verdict(1.0, 24, y0)
    print(f'  y0={y0:<3} y%3={y0 % 3} glass rows={n:<3} dup={dup:<2} skip={skip:<2} full={full}')
