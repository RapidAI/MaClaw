"""Pulse EN with IO0 kept high so the ESP32-S3 boots the flashed app, then watch
the console for heartbeats with a fresh (small) uptime_s.

esptool's USBJTAGSerialReset sets DTR=1 (IO0 low) before pulsing RTS, which puts
the chip into the ROM downloader instead of running the app. Here DTR stays 0.

Usage: reset_to_app.py [COM5] [seconds]
"""
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
WINDOW = float(sys.argv[2]) if len(sys.argv) > 2 else 12.0

t0 = time.time()


def stamp():
    return round(time.time() - t0, 2)


s = serial.Serial()
s.port = PORT
s.baudrate = 115200
s.timeout = 0.2
s.dtr = False
s.rts = False
s.open()

lines = []
end = time.time() + 1.5
while time.time() < end:
    d = s.readline()
    if d:
        line = d.decode('utf-8', 'replace').strip()
        if line:
            lines.append(line)
            print('%6.2f pre   %s' % (stamp(), line[:190]), flush=True)

# EN low, IO0 high (DTR written first, then RTS to make Windows propagate it).
s.dtr = False
s.rts = True
time.sleep(0.2)
print('%6.2f reset EN pulsed low with IO0 high' % stamp(), flush=True)
s.reset_input_buffer()
s.rts = False
s.dtr = False
print('%6.2f reset released' % stamp(), flush=True)

end = time.time() + WINDOW
while time.time() < end:
    d = s.readline()
    if not d:
        continue
    line = d.decode('utf-8', 'replace').strip()
    if not line:
        continue
    lines.append(line)
    print('%6.2f post  %s' % (stamp(), line[:190]), flush=True)
s.close()

pre = [ln for ln in lines if '"type":"heartbeat"' in ln]
print('\n==== RESET SUMMARY ====')
print('heartbeat_lines:', len(pre))
for ln in pre[:4]:
    print('   ', ln[:160])
if pre:
    print('last:', pre[-1][:160])
