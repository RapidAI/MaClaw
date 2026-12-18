"""What would the glass show if buddy_display box-filtered the 360 canvas to
240 instead of point sampling?

Each glass pixel covers exactly 1.5 canvas px per axis, so it is a weighted
average of a 2x2 canvas block with weights (2,1)/(1,2) per axis (9 total).
Printed as intensity: '#' 100%, '+' ~66%, '-' ~33%, '.' empty.
"""
import importlib.util

spec = importlib.util.spec_from_file_location("pp", "build/probe_pick.py")
pp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pp)

CW = CH = 360
GLASS = 240
bin24 = pp.bin24


def span(o):
    """Canvas rows/cols covered by glass index o, with (w0, w1)."""
    start3 = 3 * o
    a = start3 // 2
    if start3 % 2 == 0:
        return a, a + 1, 2, 1
    return a + 1, a + 2, 1, 2


def box(gl):
    out = [[0.0] * GLASS for _ in range(GLASS)]
    for gy in range(GLASS):
        y0, y1, wy0, wy1 = span(gy)
        for gx in range(GLASS):
            x0, x1, wx0, wx1 = span(gx)
            acc = (wy0 * (wx0 * gl[y0][x0] + wx1 * gl[y0][x1]) +
                   wy1 * (wx0 * gl[y1][x0] + wx1 * gl[y1][x1]))
            out[gy][gx] = acc / 9.0
    return out


def art(rows, label):
    ys = [y for y in range(len(rows)) if any(v > 0.05 for v in rows[y])]
    xs = [x for x in range(len(rows[0])) if any(rows[y][x] > 0.05 for y in range(len(rows)))]
    print(label)
    if not ys:
        print('  <empty>')
        return
    for y in range(ys[0], ys[-1] + 1):
        line = ''
        for x in range(xs[0], xs[-1] + 1):
            v = rows[y][x]
            line += '#' if v > 0.85 else ('+' if v > 0.5 else ('-' if v > 0.15 else '.'))
        print('  ' + line)
    print(f'  ink rows {len(ys)}, cols {len(xs)}')


for cp in (0x672A, 0x63A5):
    src = pp.glyph24(cp)
    print(f'=========== U+{cp:04X} ===========')
    art([[float(v) for v in row] for row in src], 'source 24px')
    for zoom, y in ((1.5, 8), (1.25, 50), (1.0, 206)):
        fb = pp.canvas_draw(src, zoom, 60, y)
        art(box(fb), f'glass box-filter  zoom {zoom} (y={y})')
        art([[float(v) for v in row] for row in pp.glass_of(fb)],
            f'glass point-sample zoom {zoom} (y={y})')
