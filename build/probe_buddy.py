import json
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
s = serial.Serial(PORT, 115200, timeout=0.5)
t0 = time.time()


def pump(sec, tag):
    end = time.time() + sec
    while time.time() < end:
        d = s.readline()
        if d:
            print(tag, round(time.time() - t0, 2), d.decode('utf-8', 'replace').strip()[:160], flush=True)


def send(obj):
    line = json.dumps(obj, ensure_ascii=False)
    s.write(line.encode('utf-8') + b'\n')
    print('->', line[:160], flush=True)


pump(4, 'idle')
send({'type': 'hello', 'proto': 2, 'host': 'probe'})
pump(4, 'hello')
send({'type': 'state', 'seq': 1, 'counts': {'total': 2, 'in_progress': 1, 'pending': 0, 'paused': 0, 'done': 1, 'failed': 0},
      'current': [{'id': 't1', 'title': '测试任务', 'phase': '执行中', 'elapsed': '1m', 'progress': 0.4}]})
pump(5, 'state')
send({'type': 'ambient', 'weather': {'summary': '晴', 'temp_c': 23, 'location': '北京'}})
pump(4, 'ambient')
s.close()
