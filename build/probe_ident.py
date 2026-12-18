"""For a cell of S source rows drawn at zoom 1.5 (canvas C=1.5S) and then point
sampled by the panel (glass G = 2C/3 = S), which source row lands on each glass
row? Identity (0..S-1 in order) is what "crisp" means.
"""
GLASS = 240
CANVAS = 360


def seen(S, zoom, y):
    C = round(S * zoom)
    out = []
    for gy in range(GLASS):
        c = (gy * CANVAS) // GLASS       # canvas row the panel samples
        dy = c - y
        if dy < 0:
            continue
        sy = int(dy / zoom)              # buddy_font_draw_cells
        if sy >= C:
            break
        out.append(sy)
    return out


for S in (16, 20, 24):
    print(f'--- S={S} zoom 1.5 (canvas {round(S * 1.5)}, glass {round(S * 1.5 * 2 / 3)})')
    for y in range(0, 9):
        seq = seen(S, 1.5, y)
        ident = seq == list(range(S))
        dup = sum(1 for a, b in zip(seq, seq[1:]) if b == a)
        back = sum(1 for a, b in zip(seq, seq[1:]) if b < a)
        print(f'  y={y:<2} phase={y % 3} rows={len(seq):<3} identity={ident!s:<5} '
              f'dup={dup:<2} backward={back:<2} first={seq[:8]}')
