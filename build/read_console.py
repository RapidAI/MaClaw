"""Read the buddy console for N seconds, retrying the port open.

Used right after `esptool --after hard-reset`, which boots the flashed app but
re-enumerates the USB-Serial/JTAG CDC port.
Usage: read_console.py [COM5] [seconds]
"""
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
WINDOW = float(sys.argv[2]) if len(sys.argv) > 2 else 15.0

t0 = time.time()
lines = []
s = None
end = time.time() + WINDOW
while time.time() < end:
    if s is None:
        try:
            s = serial.Serial()
            s.port = PORT
            s.baudrate = 115200
            s.timeout = 0.15
            s.dtr = False
            s.rts = False
            s.open()
            print('%6.2f open   %s' % (round(time.time() - t0, 2), PORT), flush=True)
        except Exception:
            s = None
            time.sleep(0.05)
            continue
    try:
        d = s.readline()
    except Exception as exc:
        print('%6.2f <lost port: %s>' % (round(time.time() - t0, 2), exc), flush=True)
        try:
            s.close()
        except Exception:
            pass
        s = None
        continue
    if not d:
        continue
    line = d.decode('utf-8', 'replace').strip()
    if not line:
        continue
    lines.append(line)
    print('%6.2f rx     %s' % (round(time.time() - t0, 2), line[:190]), flush=True)
if s is not None:
    s.close()

hello = [ln for ln in lines if '"type":"hello"' in ln]
hb = [ln for ln in lines if '"type":"heartbeat"' in ln]
logs = [ln for ln in lines if '"type":"log"' in ln]
print('\n==== CONSOLE SUMMARY ====')
print('total_lines :', len(lines))
print('hello       :', len(hello))
for ln in hello[:2]:
    print('   ', ln[:190])
print('log_frames  :', len(logs))
for ln in logs[:6]:
    print('   ', ln[:190])
print('heartbeats  :', len(hb))
if hb:
    print('first       :', hb[0][:160])
    print('last        :', hb[-1][:160])
