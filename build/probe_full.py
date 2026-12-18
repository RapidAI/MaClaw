import json
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
s = serial.Serial()
s.port = PORT
s.baudrate = 115200
s.timeout = 0.3
s.dtr = False
s.rts = False
s.open()
t0 = time.time()
resets = []


def pump(sec, tag):
    end = time.time() + sec
    while time.time() < end:
        d = s.readline()
        if not d:
            continue
        line = d.decode('utf-8', 'replace').strip()
        if not line:
            continue
        if 'rst:0x' in line:
            resets.append((round(time.time() - t0, 2), tag))
        print(round(time.time() - t0, 2), tag, line[:150], flush=True)


def send(obj):
    s.write(json.dumps(obj, ensure_ascii=False).encode('utf-8') + b'\n')


pump(2, 'boot')
send({'type': 'hello', 'proto': 2, 'host': 'probe'})
pump(2, 'hello')

tasks = [
    {'id': 't%d' % i, 'title': '任务标题 %d 正在执行中' % i, 'phase': '阶段 %d' % i,
     'elapsed': '%dm' % (i + 1), 'progress': i / 4.0}
    for i in range(5)
]
for seq in range(1, 6):
    send({'type': 'state', 'seq': seq,
          'counts': {'total': 5, 'in_progress': 5, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
          'current': tasks})
    pump(3, 'tasks5-%d' % seq)

# unknown progress + attention row
send({'type': 'state', 'seq': 6,
      'counts': {'total': 3, 'in_progress': 1, 'pending': 1, 'paused': 0, 'done': 1, 'failed': 0},
      'current': [{'id': 'x', 'title': '未知进度任务', 'phase': '', 'elapsed': '', 'progress': -1}],
      'attention': {'kind': 'pending', 'id': 'p1', 'title': '等待确认发布'}})
pump(4, 'attention')

send({'type': 'clock', 'date': '11-02', 'weekday': '星期一', 'has_clock': True})
send({'type': 'ambient', 'weather': {'summary': '晴', 'temp_c': 23, 'location': '北京'}})
pump(4, 'clock-ambient')

send({'type': 'celebrate', 'title': '全部完成', 'seconds': 4})
pump(6, 'celebrate')

send({'type': 'state', 'seq': 7,
      'counts': {'total': 0, 'in_progress': 0, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
      'current': []})
pump(5, 'back-standby')

# 40 consecutive state frames: the real host pushes every 1.5s
for seq in range(8, 48):
    send({'type': 'state', 'seq': seq,
          'counts': {'total': 2, 'in_progress': 1, 'pending': 0, 'paused': 0, 'done': 1, 'failed': 0},
          'current': [{'id': 'a', 'title': '循环任务 %d' % seq, 'phase': 'run',
                       'elapsed': '2m', 'progress': (seq % 10) / 10.0}]})
    pump(0.6, 'loop')
pump(4, 'settle')
s.close()
print('RESETS', resets)
