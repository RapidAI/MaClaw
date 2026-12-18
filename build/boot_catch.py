"""Aggressively capture the ESP32-S3 cold-boot log over USB-Serial/JTAG.

The board has CONFIG_ESP_CONSOLE_UART_NUM=-1, i.e. the console is the USB CDC
peripheral, which re-enumerates on reset. So: pulse EN, then busy-loop reopening
COM5 with no sleep and drain whatever the ROM bootloader / IDF startup emits.

Usage: boot_catch.py [COM5] [seconds]
"""
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
WINDOW = float(sys.argv[2]) if len(sys.argv) > 2 else 6.0

t0 = time.time()
lines = []


def stamp():
    return round(time.time() - t0, 3)


s = serial.Serial()
s.port = PORT
s.baudrate = 115200
s.timeout = 0
s.dtr = False
s.rts = False
s.open()

# EN low while IO0 stays high -> normal boot of the flashed app.
s.dtr = False
s.rts = True
time.sleep(0.2)
print('%7.3f reset   EN low' % stamp(), flush=True)
s.rts = False
s.dtr = False
try:
    s.close()
except Exception:
    pass
print('%7.3f reset   released, hunting for boot output' % stamp(), flush=True)

end = time.time() + WINDOW
s = None
attempts = 0
while time.time() < end:
    if s is None:
        attempts += 1
        try:
            s = serial.Serial()
            s.port = PORT
            s.baudrate = 115200
            s.timeout = 0
            s.dtr = False
            s.rts = False
            s.open()
            print('%7.3f open    after %d attempts' % (stamp(), attempts), flush=True)
        except Exception:
            s = None
            continue
    try:
        n = s.in_waiting
        if n:
            d = s.read(n)
            for raw in d.split(b'\n'):
                line = raw.decode('utf-8', 'replace').strip('\r\x00 ').strip()
                if line:
                    lines.append(line)
                    print('%7.3f rx      %s' % (stamp(), line[:190]), flush=True)
        else:
            time.sleep(0.001)
    except Exception:
        try:
            s.close()
        except Exception:
            pass
        s = None
if s is not None:
    s.close()

print('\n==== BOOT CATCH ====')
print('lines      :', len(lines))
for ln in lines[:40]:
    print('   ', ln[:170])
