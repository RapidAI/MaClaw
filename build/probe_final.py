"""Side-by-side: the two ways to get 16 glass px, at the exact phase for each.

  A) 24px table drawn at zoom 1.0, origin%3==0 -> glass is the ideal floor
     reduction of the 24px glyph to 16x16 (8 of 24 rows never sampled).
  B) 16px Unifont table drawn at zoom 1.5, origin%3 in {1,2} -> 1:1, every
     source row and column reaches the glass.
"""
CW = CH = 360
GLASS = 240
bin16 = open('buddy/firmware/main/cjk16.bin', 'rb').read()
bin24 = open('buddy/firmware/main/cjk24_cjk.bin', 'rb').read()
R16 = [(0x3000, 0x303F, 112), (0x4E00, 0x9FFF, 176), (0xFF00, 0xFFEF, 21168)]
E16 = [0x00B0, 0x00B7, 0x00D7, 0x2013, 0x2014, 0x2026, 0x2103, 0x2190,
       0x2191, 0x2192, 0x2193, 0x25CB, 0x25CF, 0x2605, 0x2606, 0x2713, 0x2717]


def idx16(cp):
    if 0x20 <= cp <= 0x7E:
        return cp - 0x20
    if cp in E16:
        return 95 + E16.index(cp)
    for lo, hi, base in R16:
        if lo <= cp <= hi:
            return base + (cp - lo)
    return None


def g16(cp):
    i = idx16(cp)
    if i is None:
        return None
    off = i * 32
    return [[1 if ((bin16[off + r * 2] << 8) | bin16[off + r * 2 + 1]) & (1 << (15 - c)) else 0
             for c in range(16)] for r in range(16)]


def g24(cp):
    if not (0x4E00 <= cp <= 0x9FFF):
        return None
    off = (cp - 0x4E00) * 72
    return [[1 if ((bin24[off + r * 3] << 16) | (bin24[off + r * 3 + 1] << 8) |
                   bin24[off + r * 3 + 2]) & (1 << (23 - c)) else 0
             for c in range(24)] for r in range(24)]


def draw(src, zoom, x0, y0):
    cell = len(src)
    px = int(round(cell * zoom))
    fb = [[0] * CW for _ in range(CH)]
    for dy in range(px):
        sy = int(dy / zoom)
        if sy >= cell:
            continue
        for dx in range(px):
            sx = int(dx / zoom)
            if sx >= cell:
                continue
            if src[sy][sx]:
                fb[y0 + dy][x0 + dx] = 1
    return fb


def glass(fb, x0, y0):
    ox, oy = (x0 * GLASS) // CW, (y0 * GLASS) // CH
    return [''.join('#' if fb[(gy * CH) // GLASS][(gx * CW) // GLASS] else '.'
                    for gx in range(ox, ox + 16))
            for gy in range(oy, oy + 16)]


def ink(img):
    return sum(r.count('#') for r in img)


def side(a, b, la, lb):
    print(f'  {la:<22}   {lb}')
    for x, y in zip(a, b):
        print(f'  {x}   {y}')
    print(f'  ink {ink(a):<20}   ink {ink(b)}')


for cp in (0x672A, 0x8FDE, 0x63A5, 0x9A8C, 0x4EFB, 0x52A1):
    print(f'=== U+{cp:04X} {chr(cp)} ===')
    a = glass(draw(g24(cp), 1.0, 60, 207), 60, 207)   # 207 % 3 == 0, exact
    b = glass(draw(g16(cp), 1.5, 60, 205), 60, 205)   # 205 % 3 == 1, exact
    side(a, b, 'A: cjk24 @1.0 (16px)', 'B: cjk16 @1.5 (16px)')
    print()
