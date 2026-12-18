"""Which source row does each glass row actually show?

buddy_font_draw_cells writes canvas rows via int(dy/zoom); buddy_display then
shows canvas row floor(1.5*gy) at glass row gy. Composing the two gives, per
glass row, the source row that reaches the panel. A crisp band shows a strictly
increasing, evenly spaced sequence; a misaligned band shows duplicated rows
(thick strokes) or skipped rows (missing strokes).
"""
GLASS = 240
CANVAS = 360


def report(label, y, zoom, cell=24):
    """Walk glass rows 0..; canvas row c = 3*gy//2, source row = int((c-y)/zoom)."""
    src = []
    for gy in range(GLASS):
        c = (gy * CANVAS) // GLASS          # stage_row(): src_y
        dy = c - y
        if dy < 0:
            continue
        sy = int(dy / zoom)
        if sy >= cell:
            break
        src.append(sy)
    steps = [b - a for a, b in zip(src, src[1:])]
    dup = sum(1 for st in steps if st == 0)
    skip = sum(1 for st in steps if st >= 2)
    kept = len(set(src))
    verdict = 'CRISP' if dup == 0 and skip == 0 else 'MISALIGNED'
    print(f'{label:<16} y={y:<4} zoom={zoom:<5} phase={y % 3} '
          f'glass rows={len(src):<3} distinct source rows={kept:<3} '
          f'dup={dup:<2} skip={skip:<2} {verdict}')


print('standby (square glass)')
for y in (8, 9, 10):
    report('date/brand', y, 1.5)
for y in (48, 50, 51):
    report('status', y, 1.25)
for y in (290, 291):
    report('weather', y, 1.25)
for y in (321, 322, 323):
    report('location', y, 1.25)
print()
print('task page')
for y in (206, 207):
    report('title line1', y, 1.0)
for y in (234, 235):
    report('title line2', y, 1.0)
for y in (270, 271):
    report('tail', y, 1.0)
for y in (16, 17):
    report('banner header', y, 1.0)
