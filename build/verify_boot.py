"""Reset the buddy board and capture a genuine cold-boot log.

The board's console is CONFIG_ESP_CONSOLE_UART_NUM=-1 (USB-Serial/JTAG), so a
chip reset re-enumerates the CDC port: the old handle dies and the ROM/bootloader
lines are only visible if we re-open fast enough. We therefore keep a watchdog
loop that reopens COM5 as soon as it disappears and drains everything it gets.

Usage: verify_boot.py [COM5] [seconds]
"""
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
WINDOW = float(sys.argv[2]) if len(sys.argv) > 2 else 20.0

t0 = time.time()
lines = []


def stamp():
    return round(time.time() - t0, 2)


def open_port():
    s = serial.Serial()
    s.port = PORT
    s.baudrate = 115200
    s.timeout = 0.2
    s.dtr = False
    s.rts = False
    s.open()
    return s


def drain(s, sec, tag):
    end = time.time() + sec
    got = 0
    while time.time() < end:
        try:
            d = s.readline()
        except Exception as exc:  # port vanished mid-read
            print('%6.2f %-9s <port error: %s>' % (stamp(), tag, exc), flush=True)
            return got
        if not d:
            continue
        line = d.decode('utf-8', 'replace').strip()
        if not line:
            continue
        got += 1
        lines.append((stamp(), tag, line))
        print('%6.2f %-9s %s' % (stamp(), tag, line[:190]), flush=True)
    return got


# --- 1. before: uptime of the running image -------------------------------
s = open_port()
drain(s, 3.0, 'pre')
pre = [ln for _, _, ln in lines if '"type":"heartbeat"' in ln]

# --- 2. hard reset through the USB-Serial/JTAG control lines --------------
# Windows only propagates DTR on an RTS write, so RTS is written last.
try:
    s.dtr = False
    s.rts = False
    time.sleep(0.1)
    s.dtr = True
    s.rts = False
    time.sleep(0.1)
    s.rts = True
    s.dtr = False
    s.rts = True
    time.sleep(0.1)
    s.dtr = False
    s.rts = False
    print('%6.2f reset     EN pulsed via RTS (IO0 kept high)' % stamp(), flush=True)
except Exception as exc:
    print('%6.2f reset     <control-line error: %s>' % (stamp(), exc), flush=True)

try:
    s.close()
except Exception:
    pass

# --- 3. after: reopen as soon as the CDC port comes back ------------------
end = time.time() + WINDOW
s = None
while time.time() < end:
    if s is None:
        try:
            s = open_port()
            print('%6.2f reopen    port %s back' % (stamp(), PORT), flush=True)
        except Exception:
            time.sleep(0.05)
            continue
    try:
        drain(s, 0.5, 'post')
    except Exception as exc:
        print('%6.2f post      <lost port: %s>' % (stamp(), exc), flush=True)
        try:
            s.close()
        except Exception:
            pass
        s = None
if s is not None:
    try:
        s.close()
    except Exception:
        pass

texts = [ln for _, _, ln in lines]
print('\n==== BOOT SUMMARY ====')
rom = [ln for ln in texts if 'rst:0x' in ln or 'ESP-ROM' in ln]
boot = [ln for ln in texts if ln.startswith('I (') or 'boot:' in ln or 'ESP-IDF' in ln]
hello = [ln for ln in texts if '"type":"hello"' in ln]
hb = [ln for ln in texts if '"type":"heartbeat"' in ln]
print('pre_heartbeats      :', len(pre), pre[-1][:90] if pre else '')
print('rom_lines           :', len(rom), rom[:3])
print('bootloader_lines    :', len(boot), boot[:3])
print('unsolicited_hello   :', len(hello), hello[:1])
print('post_heartbeats     :', len(hb))
if hb:
    print('first_post_heartbeat:', hb[0][:120])
    print('last_heartbeat      :', hb[-1][:120])
