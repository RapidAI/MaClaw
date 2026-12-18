"""Side-by-side glass output for the two candidate sources at the two label
sizes: the 24px table resampled (what ships now) versus the 16px table.
"""
import importlib.util

spec = importlib.util.spec_from_file_location("pp", "build/probe_pick.py")
pp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pp)

CP = 0x672A  # 未
g16 = pp.glyph16(CP)
g24 = pp.glyph24(CP)


def crop(img):
    b = pp.bbox(img)
    if b is None:
        return []
    return [''.join('#' if img[y][x] else '.' for x in range(b[0], b[2] + 1))
            for y in range(b[1], b[3] + 1)]


def side(a, b, la, lb):
    a, b = crop(a), crop(b)
    h = max(len(a), len(b))
    w = max(len(a[0]) if a else 0, len(b[0]) if b else 0)
    pad = lambda rows: [r + '.' * (w - len(r)) for r in rows] + ['.' * w] * (h - len(rows))
    print(f'  {la:<26}{lb}')
    for x, y in zip(pad(a), pad(b)):
        print(f'  {x}   {y}')


print('=== 20 glass px band (status / weather) ===')
print('source 16 rows at zoom 1.875 (30 canvas) vs source 24 rows at zoom 1.25')
best = None
for y in range(46, 56):
    fb = pp.canvas_draw(g16, 1.875, 60, y)
    gl = pp.glass_of(fb)
    c = crop(gl)
    print(f'  cjk16@1.875 y={y:<3} rows={len(c)} cols={len(c[0]) if c else 0} phase={y % 3}')
for y in range(46, 56):
    fb = pp.canvas_draw(g24, 1.25, 60, y)
    gl = pp.glass_of(fb)
    c = crop(gl)
    print(f'  cjk24@1.25  y={y:<3} rows={len(c)} cols={len(c[0]) if c else 0} phase={y % 3}')

side(pp.glass_of(pp.canvas_draw(g16, 1.875, 60, 49)),
     pp.glass_of(pp.canvas_draw(g24, 1.25, 60, 50)),
     'cjk16@1.875 y=49', 'cjk24@1.25 y=50 (ships now)')

print()
print('=== 16 glass px band (task page title) ===')
for y in range(204, 212):
    fb = pp.canvas_draw(g16, 1.5, 60, y)
    c = crop(pp.glass_of(fb))
    print(f'  cjk16@1.5 y={y:<3} rows={len(c)} cols={len(c[0]) if c else 0} phase={y % 3}')
side(pp.glass_of(pp.canvas_draw(g16, 1.5, 60, 205)),
     pp.glass_of(pp.canvas_draw(g24, 1.0, 60, 206)),
     'cjk16@1.5 y=205', 'cjk24@1.0 y=206 (ships now)')
