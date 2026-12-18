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


def send(obj_bytes):
    s.write(obj_bytes)


pump(2, 'boot')
send(b'{"type":"hello","proto":2,"host":"probe"}\n')
pump(2, 'hello')

# 1. celebrate: changes the page to celebrate without touching state counts
print('=== celebrate', flush=True)
send(b'{"type":"celebrate","title":"done","seconds":3}\n')
print('    resets', pump(5, 'celebrate'), flush=True)

# 2. ambient: weather only
print('=== ambient', flush=True)
send('{"type":"ambient","weather":{"summary":"\u6674","temp_c":23,"location":"\u5317\u4eac"}}\n'.encode('utf-8'))
print('    resets', pump(5, 'ambient'), flush=True)

# 3. state applied once, then a stale repeat of the same seq
print('=== state-first', flush=True)
send(b'{"type":"state","seq":7,"counts":{"total":0,"in_progress":0,"pending":0,"paused":0,"done":0,"failed":0},"current":[]}\n')
print('    resets', pump(5, 'state-first'), flush=True)

print('=== state-stale-repeat', flush=True)
send(b'{"type":"state","seq":7,"counts":{"total":0,"in_progress":0,"pending":0,"paused":0,"done":0,"failed":0},"current":[]}\n')
print('    resets', pump(5, 'state-stale'), flush=True)

s.close()
