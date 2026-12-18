import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
CASES = [
    ('no-counts', b'{"type":"state","seq":1}\n'),
    ('bad-sum', b'{"type":"state","seq":1,"counts":{"total":5,"in_progress":1,"pending":0,"paused":0,"done":0,"failed":0},"current":[]}\n'),
    ('valid-zero', b'{"type":"state","seq":1,"counts":{"total":0,"in_progress":0,"pending":0,"paused":0,"done":0,"failed":0},"current":[]}\n'),
    ('pet-frame', b'{"type":"pet","pet":{"state":"happy"}}\n'),
    ('clock-frame', b'{"type":"clock","date":"11-02","weekday":"Monday"}\n'),
]

s = serial.Serial()
s.port = PORT
s.baudrate = 115200
s.timeout = 0.3
s.dtr = False
s.rts = False
s.open()
t0 = time.time()


def pump(sec, tag):
    resets = 0
    end = time.time() + sec
    while time.time() < end:
        d = s.readline()
        if not d:
            continue
        line = d.decode('utf-8', 'replace').strip()
        if not line:
            continue
        if 'rst:0x' in line:
            resets += 1
        print('   ', round(time.time() - t0, 2), tag, line[:110], flush=True)
    return resets


pump(2, 'boot')
s.write(b'{"type":"hello","proto":2,"host":"probe"}\n')
pump(2, 'hello')
for name, payload in CASES:
    print('=== CASE', name, flush=True)
    s.write(payload)
    n = pump(4, name)
    print('    reset_after', name, n, flush=True)
s.close()
