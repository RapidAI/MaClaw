import json
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
MODE = sys.argv[2] if len(sys.argv) > 2 else 'ascii'
s = serial.Serial(PORT, 115200, timeout=0.3)
t0 = time.time()
events = []


def pump(sec, tag):
    end = time.time() + sec
    while time.time() < end:
        d = s.readline()
        if not d:
            continue
        line = d.decode('utf-8', 'replace').strip()
        if not line:
            continue
        events.append((round(time.time() - t0, 2), tag, line))
        print(round(time.time() - t0, 2), tag, line[:150], flush=True)


def send(obj):
    s.write(json.dumps(obj, ensure_ascii=False).encode('utf-8') + b'\n')


pump(3, 'boot')
send({'type': 'hello', 'proto': 2, 'host': 'probe'})
pump(2, 'hello')

title = 'Task title' if MODE == 'ascii' else '测试任务'
seq = 1
for i in range(6):
    seq += 1
    send({'type': 'state', 'seq': seq,
          'counts': {'total': 1, 'in_progress': 1, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
          'current': [{'id': 't1', 'title': title, 'phase': 'run', 'elapsed': '1m', 'progress': 0.4}]})
    pump(2, 'state%d' % i)
s.close()

reboots = [e for e in events if 'rst:0x' in e[2] or 'buddy firmware started' in e[2]]
print('REBOOT_MARKERS', len(reboots))
for r in reboots:
    print('  ', r[0], r[2][:120])
