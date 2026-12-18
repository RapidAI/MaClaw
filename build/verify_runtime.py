"""T5 runtime verification for the freshly flashed buddy firmware.

Resets the ESP32-S3 over USB-Serial/JTAG, captures the boot log, then replays the
protocol frames that used to panic the rx task (5-task state frames), and prints a
pass/fail summary. Usage: verify_runtime.py [COM5]
"""
import json
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
# 'noreset' skips the EN pulse: the port is then already on the running app
# (e.g. right after `esptool --after hard-reset`), which is the only way to keep
# the USB-Serial/JTAG CDC handle alive across a reset.
DO_RESET = (sys.argv[2] if len(sys.argv) > 2 else 'reset') != 'noreset'

s = serial.Serial()
s.port = PORT
s.baudrate = 115200
s.timeout = 0.2
s.dtr = False  # IO0 high -> normal boot
s.rts = False  # EN high
_open_deadline = time.time() + 10
while True:
    try:
        s.open()
        break
    except Exception:
        if time.time() > _open_deadline:
            raise
        time.sleep(0.1)


t0 = time.time()
lines = []


def pump(sec, tag):
    end = time.time() + sec
    while time.time() < end:
        d = s.readline()
        if not d:
            continue
        line = d.decode('utf-8', 'replace').strip()
        if not line:
            continue
        lines.append((round(time.time() - t0, 2), tag, line))
        print('%6.2f %-8s %s' % (lines[-1][0], tag, line[:200]), flush=True)


def send(obj):
    raw = json.dumps(obj, ensure_ascii=False).encode('utf-8')
    s.write(raw + b'\n')
    print('%6.2f ->       %s' % (round(time.time() - t0, 2), raw.decode('utf-8')[:200]), flush=True)


pump(0.5, 'drain')

if DO_RESET:
    # Pulse EN low -> high while keeping IO0 high: plain reset, not download mode.
    s.rts = True
    time.sleep(0.15)
    s.reset_input_buffer()
    s.rts = False
    pump(10, 'boot')
else:
    pump(3, 'boot')


send({'type': 'hello', 'proto': 2, 'host': 'verify'})
pump(3, 'hello')

# Worst case for the rx-task stack: 5 tasks with long CJK titles.
tasks = [
    {'id': 't%d' % i, 'title': '验证任务 %d 正在执行中的标题' % i, 'phase': '阶段 %d' % i,
     'elapsed': '%dm' % (i + 1), 'progress': i / 4.0}
    for i in range(5)
]
for seq in range(1, 9):
    send({'type': 'state', 'seq': seq,
          'counts': {'total': 5, 'in_progress': 5, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
          'current': tasks})
    pump(1.2, 'state%d' % seq)

send({'type': 'state', 'seq': 9,
      'counts': {'total': 0, 'in_progress': 0, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0},
      'current': []})
pump(6, 'settle')
s.close()

boot_idx = None
for i, (_, tag, line) in enumerate(lines):
    if tag == 'boot' and ('rst:0x' in line or 'ESP-ROM' in line or 'boot:' in line):
        boot_idx = i
        break

texts = [ln for _, _, ln in lines]
version = [ln for ln in texts if '"fw"' in ln]
hb = [ln for ln in texts if '"type":"heartbeat"' in ln]
acks = [ln for ln in texts if '"type":"state_ack"' in ln]
panics = [ln for ln in texts if any(k in ln for k in (
    'Guru Meditation', 'abort()', 'assert failed', 'Stack canary', 'Backtrace:',
    'panic', '***ERROR', 'cpu_start: Failed', 'watchdog'))]
# Any reset marker after the very first boot block means the app rebooted on its own.
post_boot = lines[(boot_idx + 1) if boot_idx is not None else 0:]
resets = [(t, ln) for t, _, ln in post_boot if 'rst:0x' in ln]

print('\n==== SUMMARY ====')
print('boot_log_seen      :', boot_idx is not None)
print('reset_markers_boot :', len([ln for _, _, ln in lines if 'rst:0x' in ln]))
print('resets_after_boot  :', len(resets), resets[:3])
uptimes = [int(m.group(1)) for ln in hb for m in [__import__('re').search(r'"uptime_s":(\d+)', ln)] if m]
monotonic = all(b >= a for a, b in zip(uptimes, uptimes[1:]))
print('version_lines      :', len(version))
for v in version[:1]:
    print('   ', v[:200])
print('state_acks         :', len(acks), 'applied=true:', sum('"applied":true' in a for a in acks))
print('heartbeats         :', len(hb), 'uptime_s:', uptimes)
print('uptime_monotonic   :', monotonic)
if hb:
    print('last heartbeat     :', hb[-1][:200])
ok = bool(version) and not panics and not resets and len(acks) >= 10 and monotonic and bool(hb)
print('RESULT             :', 'PASS' if ok else 'FAIL')

