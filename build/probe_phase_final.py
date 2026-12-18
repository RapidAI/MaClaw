"""Authoritative phase table for both cell tables at every shipped zoom.

Renderer:  canvas[y0+dy][x0+dx] <- cell[floor(dy/zoom)][floor(dx/zoom)]
Panel:     glass gy <- canvas (gy*360)//240          rows, forward
           glass gx <- canvas 359-(gx*360)//240      cols, mirrored
                                  (BUDDY_DISPLAY_FLIP_X)

A band is crisp when, for its axis origin phase, every source row/col reaches
the glass exactly once (lost==0, dup==0) and the order is the ideal reduction
(s*S//G), so no stroke is dropped and none is doubled.
"""
CANVAS = 360
GLASS = 240


def samples(zoom, cell, o, mirror):
    px = int(round(cell * zoom))
    out = []
    for g in range(GLASS):
        c = ((CANVAS - 1) - (g * CANVAS) // GLASS) if mirror else ((g * CANVAS) // GLASS)
        d = c - o
        if 0 <= d < px:
            out.append(int(d / zoom))
    return out


def verdict(zoom, cell, o, mirror):
    got = samples(zoom, cell, o, mirror)
    G = len(got)
    ideal = [(cell * k) // G for k in range(G)]
    lost = cell - len(set(got))
    dup = len(got) - len(set(got))
    return lost, dup, got == ideal


def table(zoom, cell, glass_px, label):
    print(f'--- {label}: cell {cell}px @ zoom {zoom} -> {glass_px} glass px ---')
    for mirror, axis in ((False, 'rows'), (True, 'cols')):
        line = []
        for phase in range(3):
            lost, dup, ideal_ok = verdict(zoom, cell, 6 + phase, mirror)
            mark = 'CRISP' if (lost == 0 and dup == 0 and ideal_ok) else f'l{lost}/d{dup}'
            line.append(f'o%3={phase}:{mark:<9}')
        print(f'  {axis}  ' + '  '.join(line))
    print()


table(1.5, 24, 24, 'standby brand/date (STANDBY_TITLE_ZOOM)')
table(1.25, 24, 20, 'standby status/weather (STANDBY_LABEL_ZOOM)')
table(1.0, 24, 16, 'task page small text today')
table(1.5, 16, 16, 'cjk16 table, shipped for 16px small text')

print('--- real line origins (task page) ---')
lines = [('banner header_y', 16, 'centered'), ('title line1 y=206', 206, 'text_x 20'),
         ('title line2 y=234', 234, 'text_x 20'), ('tail y=270', 270, 'centered')]
for name, y, xdesc in lines:
    print(f'  {name:<20} y%3={y % 3}  ({xdesc})')

print()
print('--- centered x phase for cjk16@1.5 (cols need x%3 in {0,2}) ---')
for s in ('未连接', '当前没有进行中的任务', '待确认 3', '数据陈旧', '静音',
          'building 1m20s', 'buddy firmware build'):
    w = sum(18 if ord(ch) < 0x80 else 24 for ch in s)
    x = (CANVAS - w) // 2
    print(f'  {s!r:<24} w={w:<4} x={x:<4} x%3={x % 3}  '
          f'{"ok" if x % 3 in (0, 2) else "DIRTY"}')

print()
print('--- centered x phase for cjk24@1.5 (cols need x%3 in {0,2}) ---')
for s in ('MaClaw Buddy', '未连接', '静音', '旧 多云 26°C', '北京市朝阳区',
          '１０月２７日 周二', '正在获取天气'):
    w = sum(18 if ord(ch) < 0x80 else (12 if ch == ' ' else 24) for ch in s)
    x = (CANVAS - w) // 2
    print(f'  {s!r:<24} w={w:<4} x={x:<4} x%3={x % 3}  '
          f'{"ok" if x % 3 in (0, 2) else "DIRTY"}')
