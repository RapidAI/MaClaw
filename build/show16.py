"""Render cjk16.bin glyphs as ASCII art to eyeball the 16px table."""
import sys

blob = open('buddy/firmware/main/cjk16.bin', 'rb').read()
GLYPH = 32

EXTRAS = [0x00B0, 0x00B7, 0x00D7, 0x2013, 0x2014, 0x2026, 0x2103,
          0x2190, 0x2191, 0x2192, 0x2193, 0x25CB, 0x25CF, 0x2605,
          0x2606, 0x2713, 0x2717]
RANGES = [(0x3000, 0x303F, 112), (0x4E00, 0x9FFF, 176), (0xFF00, 0xFFEF, 21168)]


def index_of(cp):
    if 0x20 <= cp <= 0x7E:
        return cp - 0x20
    if cp in EXTRAS:
        return 95 + EXTRAS.index(cp)
    for lo, hi, base in RANGES:
        if lo <= cp <= hi:
            return base + (cp - lo)
    return None


def rows(cp):
    i = index_of(cp)
    if i is None:
        return None
    off = i * GLYPH
    out = []
    for r in range(16):
        v = (blob[off + r * 2] << 8) | blob[off + r * 2 + 1]
        out.append(''.join('#' if v & (1 << (15 - c)) else '.' for c in range(16)))
    return out


def show(text):
    for cp in [ord(ch) for ch in text]:
        r = rows(cp)
        print(f'U+{cp:04X} {chr(cp) if cp >= 0x20 else ""}')
        if r is None:
            print('  <not in table>')
            continue
        for line in r:
            print('  ' + line)
        print()


if __name__ == '__main__':
    show(sys.argv[1] if len(sys.argv) > 1 else 'AM未连接')
