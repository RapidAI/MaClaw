"""Compare 24->G downsample kernels for the NV3023 glass (1-bit output)."""
bin24 = open('buddy/firmware/main/cjk24_cjk.bin', 'rb').read()


def glyph24(cp):
    off = (cp - 0x4E00) * 72
    return [[1 if ((bin24[off + r * 3] << 16) | (bin24[off + r * 3 + 1] << 8) |
                   bin24[off + r * 3 + 2]) & (1 << (23 - c)) else 0
             for c in range(24)] for r in range(24)]


def span(i, g, n=24):
    lo = i * n // g
    hi = max(lo + 1, (i + 1) * n // g)
    return lo, hi


def resample(src, g, mode):
    out = [[0] * g for _ in range(g)]
    for r in range(g):
        r0, r1 = span(r, g)
        for c in range(g):
            c0, c1 = span(c, g)
            ink = sum(src[y][x] for y in range(r0, r1) for x in range(c0, c1))
            area = (r1 - r0) * (c1 - c0)
            if mode == 'or':
                out[r][c] = 1 if ink else 0
            else:
                out[r][c] = 1 if ink * 2 >= area else 0
    return out


def art(rows):
    return [''.join('#' if v else '.' for v in row) for row in rows]


def trim(rows):
    """Rows as strings, cropped to the ink bounding box."""
    if not rows or not any(any(r) for r in rows):
        return []
    ys = [i for i, row in enumerate(rows) if any(row)]
    xs = [i for i in range(len(rows[0])) if any(row[i] for row in rows)]
    return [''.join('#' if rows[y][x] else '.' for x in range(xs[0], xs[-1] + 1))
            for y in range(ys[0], ys[-1] + 1)]


def side(a, b, la, lb):
    a, b = trim(a), trim(b)
    h = max(len(a), len(b))
    w = max(len(a[0]) if a else 0, len(b[0]) if b else 0)
    pad = lambda rows: [(r + '.' * w)[:w] for r in rows] + ['.' * w] * (h - len(rows))
    print(f'  {la:<22}{lb}')
    for x, y in zip(pad(a), pad(b)):
        print(f'  {x}  {y}')


for cp in (0x672A, 0x63A5):
    src = glyph24(cp)
    print(f'--- U+{cp:04X} source 24')
    for line in art(trim(src)):
        print('  ' + line)
    side(resample(src, 20, 'or'), resample(src, 20, 'half'), 'G=20 OR', 'G=20 coverage>=50%')
    side(resample(src, 16, 'or'), resample(src, 16, 'half'), 'G=16 OR', 'G=16 coverage>=50%')
