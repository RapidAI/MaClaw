import json
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
CASE = sys.argv[2] if len(sys.argv) > 2 else 'standby'
s = serial.Serial(PORT, 115200, timeout=0.3)
t0 = time.time()
reset = False


def pump(sec, tag):
    global reset
    end = time.time() + sec
    while time.time() < end:
        d = s.readline()
        if not d:
            continue
        line = d.decode('utf-8', 'replace').strip()
        if not line:
            continue
        if 'rst:0x' in line:
            reset = True
        print(round(time.time() - t0, 2), tag, line[:130], flush=True)


def send(obj):
    s.write(json.dumps(obj, ensure_ascii=False).encode('utf-8') + b'\n')


pump(3, 'boot')
send({'type': 'hello', 'proto': 2, 'host': 'probe'})
pump(2, 'hello')

if CASE == 'standby':
    # state frame that keeps the standby page: no in-progress work, no attention
    send({'type': 'state', 'seq': 1,
          'counts': {'total': 0, 'in_progress': 0, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
          'current': []})
    pump(6, 'standby-state')
elif CASE == 'noprog':
    send({'type': 'state', 'seq': 1,
          'counts': {'total': 1, 'in_progress': 1, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
          'current': [{'id': 't1', 'title': 'A', 'phase': '', 'elapsed': '', 'progress': -1}]})
    pump(6, 'noprog')
elif CASE == 'bare':
    send({'type': 'state', 'seq': 1,
          'counts': {'total': 1, 'in_progress': 1, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
          'current': [{'id': 't1', 'title': 'A'}]})
    pump(6, 'bare')
s.close()
print('RESET_AFTER_STATE', reset)
