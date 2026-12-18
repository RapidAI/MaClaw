"""Print the glass pixels for a 16px Unifont glyph drawn at zoom 1.5 (24 canvas
px -> 16 glass px) versus the source, for each band phase."""
import importlib.util

spec = importlib.util.spec_from_file_location("pp", "build/probe_pick.py")
pp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pp)


def show(img, label, x0=None, y0=None):
    b = pp.bbox(img)
    if b is None:
        print(label, '<empty>')
        return
    print(label)
    for y in range(b[1], b[3] + 1):
        print('  ' + ''.join('#' if img[y][x] else '.' for x in range(b[0], b[2] + 1)))


cp = 0x672A
g16 = pp.glyph16(cp)
show(g16, 'source unifont 16 (未)')
for y in (206, 207, 208):
    fb = pp.canvas_draw(g16, 1.5, 60, y)
    gl = pp.glass_of(fb)
    show(gl, f'glass: cjk16 zoom1.5 y={y} (phase {y % 3})')
