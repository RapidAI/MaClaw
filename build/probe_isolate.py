import json
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
s = serial.Serial(PORT, 115200, timeout=0.3)
t0 = time.time()
marks = []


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
            marks.append((round(time.time() - t0, 2), tag, line))
        print(round(time.time() - t0, 2), tag, line[:140], flush=True)


def send(obj):
    s.write(json.dumps(obj, ensure_ascii=False).encode('utf-8') + b'\n')


pump(3, 'boot')
send({'type': 'hello', 'proto': 2, 'host': 'probe'})
pump(2, 'hello')

# A: counts with no current task -> standby page
send({'type': 'state', 'seq': 1,
      'counts': {'total': 0, 'in_progress': 0, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
      'current': []})
pump(4, 'A-zero')

# B: one task, empty title is skipped -> current_count 0
send({'type': 'state', 'seq': 2,
      'counts': {'total': 1, 'in_progress': 1, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
      'current': []})
pump(4, 'B-count-only')

# C: one task with title -> tasks page
send({'type': 'state', 'seq': 3,
      'counts': {'total': 1, 'in_progress': 1, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
      'current': [{'id': 't1', 'title': 'ABC', 'phase': 'run', 'elapsed': '1m', 'progress': 0.4}]})
pump(6, 'C-task')
s.close()
print('RESETS', len(marks))
for m in marks:
    print('  ', m[0], m[1], m[2][:100])
