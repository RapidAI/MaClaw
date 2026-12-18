"""Sanity check the generated cjk16.bin against buddy_font16_index.h.

Layout: ASCII 0x20..0x7E, then extras, then 0x3000.., 0x4E00.., 0xFF00..,
then a 1-bit-per-glyph width map (MSB first, 1 = wide).
"""
import re

blob = open('buddy/firmware/main/cjk16.bin', 'rb').read()
hdr = open('buddy/firmware/main/buddy_font16_index.h', encoding='utf-8').read()

count = int(re.search(r'BUDDY16_GLYPH_COUNT (\d+)', hdr).group(1))
extra_base = int(re.search(r'BUDDY16_EXTRA_BASE (\d+)', hdr).group(1))
ranges = [(int(a, 16), int(b, 16), int(c))
          for a, b, c in re.findall(r'\{(0x[0-9A-F]+), (0x[0-9A-F]+), (\d+)\}', hdr)]
extras = [int(v, 16) for v in re.findall(r'(0x[0-9A-F]{4})', hdr.split('s_buddy16_extras')[1])]

GLYPH = 32
glyph_bytes = count * GLYPH
width_bytes = (count + 7) // 8
print(f'blob {len(blob)} bytes; {count} glyphs -> {glyph_bytes} + {width_bytes} = '
      f'{glyph_bytes + width_bytes}')
print('ranges', [(hex(a), hex(b), c) for a, b, c in ranges])
print('extras', [hex(e) for e in extras])


def index_of(cp):
    if 0x20 <= cp <= 0x7E:
        return cp - 0x20
    if cp in extras:
        return extra_base + extras.index(cp)
    for lo, hi, base in ranges:
        if lo <= cp <= hi:
            return base + (cp - lo)
    return None


def wide(idx):
    byte = blob[glyph_bytes + idx // 8]
    return (byte >> (7 - idx % 8)) & 1


def art(cp):
    idx = index_of(cp)
    if idx is None:
        return f'U+{cp:04X}: not in table'
    g = blob[idx * GLYPH:(idx + 1) * GLYPH]
    rows = [((g[r * 2] << 8) | g[r * 2 + 1]) for r in range(16)]
    out = [f'U+{cp:04X} index={idx} wide={wide(idx)}']
    for bits in rows:
        out.append('  ' + ''.join('#' if bits & (1 << (15 - c)) else '.' for c in range(16)))
    return '\n'.join(out)


for cp in (0x4E2D, 0x672A, 0x9A8C, 0x41, 0x30, 0x00B7, 0x2026):
    print(art(cp))
    print()
