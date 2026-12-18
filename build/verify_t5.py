"""T5: post-flash runtime verification for the buddy firmware.

1. Reset the board with esptool (`--after hard-reset`), which boots the flashed
   app; the USB-Serial/JTAG CDC port re-enumerates, so we reopen it afterwards.
2. Capture the unsolicited boot frames (hello / log / heartbeat).
3. Replay a realistic host session using the exact wire shapes from
   buddy/protocol/spec.json and buddy/protocol/protocol.go: state (5 tasks),
   clock, ambient (nested weather), celebrate (nested), sound, back to standby.
4. Assert: version string, applied acks, monotonic uptime, no panic/reset.

Usage: verify_t5.py [COM5]
"""
import json
import re
import subprocess
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
PY = sys.executable

t0 = time.time()
lines = []


def stamp():
    return round(time.time() - t0, 2)


def reset_via_esptool():
    """Hard reset through esptool so the chip runs the app (not the downloader)."""
    cmd = [PY, '-m', 'esptool', '-p', PORT, '-c', 'esp32s3',
           '--before', 'default-reset', '--after', 'hard-reset', 'read-mac']
    out = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
    mac = re.search(r'MAC:\s+([0-9a-f:]+)', out.stdout)
    return out.returncode, (mac.group(1) if mac else '')


def open_port(deadline=15.0):
    end = time.time() + deadline
    while True:
        try:
            s = serial.Serial()
            s.port = PORT
            s.baudrate = 115200
            s.timeout = 0.2
            s.dtr = False
            s.rts = False
            s.open()
            return s
        except Exception:
            if time.time() > end:
                raise
            time.sleep(0.1)


def pump(s, sec, tag):
    end = time.time() + sec
    while time.time() < end:
        try:
            d = s.readline()
        except Exception as exc:
            print('%6.2f %-9s <port error: %s>' % (stamp(), tag, exc), flush=True)
            return
        if not d:
            continue
        line = d.decode('utf-8', 'replace').strip()
        if not line:
            continue
        lines.append((stamp(), tag, line))
        print('%6.2f %-9s %s' % (stamp(), tag, line[:185]), flush=True)


def send(s, obj):
    raw = json.dumps(obj, ensure_ascii=False).encode('utf-8')
    s.write(raw + b'\n')
    print('%6.2f ->        %s' % (stamp(), raw.decode('utf-8')[:185]), flush=True)


rc, mac = reset_via_esptool()
print('esptool reset rc=%d mac=%s' % (rc, mac), flush=True)

s = open_port()
pump(s, 6, 'boot')  # unsolicited hello + log frames right after boot

send(s, {'type': 'hello', 'proto': 2, 'host': 't5-verify'})
pump(s, 2, 'hello')

tasks = [
    {'id': 't%d' % i, 'title': '验证任务 %d 正在执行中的标题' % i, 'phase': '阶段 %d' % i,
     'elapsed': '%dm' % (i + 1), 'progress': i / 4.0}
    for i in range(5)
]
for seq in range(1, 7):
    send(s, {'type': 'state', 'seq': seq,
             'counts': {'total': 5, 'in_progress': 5, 'pending': 0, 'paused': 0,
                        'done': 0, 'failed': 0},
             'current': tasks})
    pump(s, 1.0, 'state%d' % seq)

send(s, {'type': 'clock', 'clock': {'date': '11-02', 'weekday': '星期一'}})
send(s, {'type': 'ambient', 'weather': {'summary': '晴', 'temperatureC': 23, 'location': '北京'}})
pump(s, 3, 'clock+wx')

send(s, {'type': 'celebrate', 'celebrate': {'title': '全部完成', 'seconds': 4}})
pump(s, 6, 'celebrate')

send(s, {'type': 'sound', 'sound': {'master': True}})
pump(s, 2, 'sound')

send(s, {'type': 'state', 'seq': 7,
         'counts': {'total': 0, 'in_progress': 0, 'pending': 0, 'paused': 0,
                    'done': 0, 'failed': 0},
         'current': []})
pump(s, 5, 'standby')
s.close()

texts = [ln for _, _, ln in lines]
hello = [ln for ln in texts if '"type":"hello"' in ln]
fw = sorted({m.group(1) for ln in hello for m in [re.search(r'"fw":"([^"]+)"', ln)] if m})
logs = [ln for ln in texts if '"type":"log"' in ln]
hb = [ln for ln in texts if '"type":"heartbeat"' in ln]
acks = [ln for ln in texts if '"type":"state_ack"' in ln]
pages = sorted({m.group(1) for ln in texts for m in [re.search(r'"page":"([a-z]+)"', ln)] if m})
uptimes = [int(m.group(1)) for ln in hb for m in [re.search(r'"uptime_s":(\d+)', ln)] if m]
monotonic = all(b >= a for a, b in zip(uptimes, uptimes[1:]))
panics = [ln for ln in texts if any(k in ln for k in (
    'Guru Meditation', 'abort()', 'assert failed', 'Stack canary', 'Backtrace',
    'panic', 'rst:0x'))]
warns = [ln for ln in logs if '"level":"warn"' in ln]
errors = [ln for ln in logs if '"level":"error"' in ln]

print('\n==== T5 RUNTIME REPORT ====')
print('device_mac        :', mac)
print('firmware_version  :', fw)
print('boot_log_frames   :', len(logs), [m.group(1) for ln in logs
                                        for m in [re.search(r'"msg":"([^"]+)"', ln)] if m])
print('boot_hello_frames :', len(hello))
print('state_acks        :', len(acks), 'applied:', sum('"applied":true' in a for a in acks))
print('pages_rendered    :', pages)
print('heartbeats        :', len(hb), 'uptime_s:', uptimes, 'monotonic:', monotonic)
print('warn_frames       :', len(warns))
for w in warns:
    print('   ', w[:160])
print('error_frames      :', len(errors))
print('panic/reset_lines :', len(panics), panics[:3])
ok = (fw == ['buddy-0.1.0'] and not panics and not errors and monotonic
      and len(acks) >= 7 and {'tasks', 'standby'} <= set(pages))
print('RESULT            :', 'PASS' if ok else 'FAIL')
