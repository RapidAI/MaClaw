"""Search every (source rows S, zoom) pair for a band whose glass height G is
reproduced exactly (glass row k shows source row (S*k)//G, i.e. the ideal
reduction) at some canvas origin phase.

That is the only way a 1-bit glyph survives buddy_display's 3:2 point sampling:
the panel never samples 2 of every 3 canvas rows, so a stroke that lands on an
unsampled row disappears.
"""
CANVAS = 360
GLASS = 240


def seq(S, zoom, origin, G):
    cell_px = int(round(S * zoom))
    out = []
    for g in range(GLASS):
        c = (g * CANVAS) // GLASS
        d = c - origin
        if d < 0:
            continue
        s = int(d / zoom)
        if s >= S:
            break
        out.append(s)
    return out


def exact(S, zoom, origin):
    G = int(round(S * zoom * 2 / 3))
    if G <= 0:
        return False, 0, 0
    s = seq(S, zoom, origin, G)
    if len(s) != G:
        return False, len(s), G
    return all(v == (S * k) // G for k, v in enumerate(s)), len(s), G


print(f'{"S":>3} {"zoom":>5} {"glass":>6}  clean origin%3')
rows = []
for S in (16, 24):
    z = 0.50
    while z < 3.001:
        good = [o for o in range(0, 9) if exact(S, z, o)[0]]
        if good:
            G = int(round(S * z * 2 / 3))
            rows.append((G, S, round(z, 3), tuple(sorted({o % 3 for o in good}))))
        z += 0.05
for G, S, z, ph in sorted(set(rows)):
    print(f'{S:>3} {z:>5} {G:>6}  {ph}')

print()
print('any exact band with glass height 18..22?',
      [r for r in sorted(set(rows)) if 18 <= r[0] <= 22] or 'none')
