import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
MODE = sys.argv[2] if len(sys.argv) > 2 else 'idle'
SECONDS = float(sys.argv[3]) if len(sys.argv) > 3 else 15.0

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
            resets.append(round(time.time() - t0, 2))
        print(round(time.time() - t0, 2), tag, line[:120], flush=True)


if MODE == 'idle':
    pump(SECONDS, 'idle')
elif MODE == 'hello':
    pump(2, 'boot')
    s.write(b'{"type":"hello","proto":2,"host":"probe"}\n')
    pump(SECONDS, 'hello')
elif MODE == 'state':
    pump(2, 'boot')
    s.write(b'{"type":"hello","proto":2,"host":"probe"}\n')
    pump(2, 'hello')
    s.write(b'{"type":"state","seq":1,"counts":{"total":0,"in_progress":0,"pending":0,"paused":0,"done":0,"failed":0},"current":[]}\n')
    pump(SECONDS, 'state')

s.close()
print('RESETS', resets)
