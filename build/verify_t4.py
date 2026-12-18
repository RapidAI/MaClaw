"""T4: post-flash verification of the buddy firmware on COM5.

Focus of this task: the `hello` frame's touch / sound fields, and that the app
stays up while a host session runs.

1. Hard-reset through esptool so the chip boots the flashed app (the
   USB-Serial/JTAG CDC handle dies on reset, so the port is reopened after).
2. Capture the unsolicited boot frames: hello + log + heartbeat.
3. Ask for a second hello with a host frame, then replay a full session
   (5-task state, clock, ambient, celebrate, sound, standby) and a soak of
   ~40 state frames at the host's 1.5 s cadence.
4. Assert the hello schema (touch / key / sound_available present and boolean),
   that those booleans agree with the boot log frames (a `false` must be
   accompanied by the matching "unavailable" warn), and that nothing panicked
   or reset (monotonic uptime, non-decreasing heap_min).

Usage: verify_t4.py [COM5]
"""
import json
import os
import re
import subprocess
import sys
import time

import serial

PORT = sys.argv[1] if len(sys.argv) > 1 else 'COM5'
PY = sys.executable
SOAK_FRAMES = int(os.environ.get('T4_SOAK', '40'))

t0 = time.time()
lines = []
# Every captured frame goes to a sidecar file too, so the hello line can be
# re-parsed afterwards with the host's own Go decoder (build/hello_decode).
RAW = open(os.path.join(os.path.dirname(os.path.abspath(__file__)),
                        'buddy-t4-frames.tsv'), 'w', encoding='utf-8')


def stamp():
    return round(time.time() - t0, 2)


def reset_via_esptool():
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
        if RAW is not None:
            RAW.write('%s\t%s\n' % (tag, line))
            RAW.flush()
        print('%6.2f %-9s %s' % (stamp(), tag, line[:200]), flush=True)


def send(s, obj):
    raw = json.dumps(obj, ensure_ascii=False).encode('utf-8')
    s.write(raw + b'\n')
    print('%6.2f ->        %s' % (stamp(), raw.decode('utf-8')[:200]), flush=True)


rc, mac = reset_via_esptool()
print('esptool reset rc=%d mac=%s' % (rc, mac), flush=True)

s = open_port()
pump(s, 7, 'boot')  # unsolicited hello + log frames right after boot

send(s, {'type': 'hello', 'proto': 2, 'host': 't4-verify'})
pump(s, 2, 'hello')

tasks = [
    {'id': 't%d' % i, 'title': '验证任务 %d 正在执行中的标题' % i, 'phase': '阶段 %d' % i,
     'elapsed': '%dm' % (i + 1), 'progress': i / 4.0}
    for i in range(5)
]
counts5 = {'total': 5, 'in_progress': 5, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0}
counts0 = {'total': 0, 'in_progress': 0, 'pending': 0, 'paused': 0, 'done': 0, 'failed': 0}

seq = 1
for _ in range(8):
    send(s, {'type': 'state', 'seq': seq, 'counts': counts5, 'current': tasks})
    pump(s, 1.0, 'state%d' % seq)
    seq += 1

send(s, {'type': 'clock', 'clock': {'date': '11-02', 'weekday': '星期一'}})
send(s, {'type': 'ambient', 'weather': {'summary': '晴', 'temperatureC': 23, 'location': '北京'}})
pump(s, 3, 'clock+wx')

send(s, {'type': 'celebrate', 'celebrate': {'title': '全部完成', 'seconds': 4}})
pump(s, 6, 'celebrate')

send(s, {'type': 'sound', 'sound': {'master': True}})
pump(s, 2, 'sound')

send(s, {'type': 'state', 'seq': seq, 'counts': counts0, 'current': []})
pump(s, 3, 'standby')
seq += 1

# Soak: the real host pushes a state frame every 1.5 s and keeps the app on the
# tasks page, which is the render + rx path that used to reset the chip.
for _ in range(SOAK_FRAMES):
    send(s, {'type': 'state', 'seq': seq, 'counts': counts5,
             'current': [tasks[seq % 5]]})
    pump(s, 1.5, 'soak')
    seq += 1

send(s, {'type': 'state', 'seq': seq, 'counts': counts0, 'current': []})
pump(s, 5, 'settle')
s.close()

texts = [ln for _, _, ln in lines]
parsed = []
for ln in texts:
    if not ln.startswith('{'):
        continue
    try:
        parsed.append(json.loads(ln))
    except ValueError:
        pass

hellos = [p for p in parsed if p.get('type') == 'hello']
logs = [p for p in parsed if p.get('type') == 'log']
hb = [p for p in parsed if p.get('type') == 'heartbeat']
acks = [p for p in parsed if p.get('type') == 'state_ack']
pages = sorted({p.get('page') for p in parsed if isinstance(p.get('page'), str)})

HELLO_KEYS = ('touch', 'key', 'sound_available')
fields = {k: [h.get(k) for h in hellos] for k in HELLO_KEYS}
missing = {k: [h.get(k) for h in hellos if k not in h] for k in HELLO_KEYS}
not_bool = {k: [v for v in fields[k] if not isinstance(v, bool)] for k in HELLO_KEYS}
consistent = all(len(set(v)) <= 1 for v in fields.values())

# A `false` in hello must be explained by the matching boot warn, and vice versa.
msgs = [str(p.get('msg', '')) for p in logs]
touch_warn = any('touch controller unavailable' in m for m in msgs)
sound_warn = any('sound codec unavailable' in m for m in msgs)
touch_agrees = bool(hellos) and (hellos[0].get('touch') is (not touch_warn))
sound_agrees = bool(hellos) and (hellos[0].get('sound_available') is (not sound_warn))

uptimes = [p.get('uptime_s') for p in hb]
monotonic = all(b >= a for a, b in zip(uptimes, uptimes[1:]))
heaps = [p.get('heap_min') for p in hb if isinstance(p.get('heap_min'), (int, float))]
heap_noninc = all(b <= a for a, b in zip(heaps, heaps[1:]))  # min-free can only fall
panics = [ln for ln in texts if any(k in ln for k in (
    'Guru Meditation', 'abort()', 'assert failed', 'Stack canary', 'Backtrace',
    'panic', 'rst:0x'))]
errors = [p for p in logs if p.get('level') == 'error']
warns = [p for p in logs if p.get('level') == 'warn']

fw = sorted({h.get('fw') for h in hellos if h.get('fw')})
disp = hellos[0].get('disp', {}) if hellos else {}

# Cross-check the wire frame with the host's own parser (buddy/protocol), so a
# field the firmware emits but the host cannot read would show up here.
go_check = ''
if hellos:
    hello_line = json.dumps(hellos[0], ensure_ascii=False)
    go = subprocess.run(['go', 'run', './build/hello_decode', hello_line],
                        capture_output=True, text=True, cwd=os.path.dirname(
                            os.path.dirname(os.path.abspath(__file__))))
    go_check = (go.stdout or go.stderr).strip()
    if go.returncode != 0:
        go_check = 'go decode FAILED rc=%d %s' % (go.returncode, go_check)

print('\n==== T4 HELLO / STABILITY REPORT ====')
print('device_mac        :', mac)
print('firmware_version  :', fw)
print('hello_frames      :', len(hellos), '(boot + host-triggered)')
print('hello_disp        :', json.dumps(disp, ensure_ascii=False))
print('hello_touch       :', fields['touch'])
print('hello_key         :', fields['key'])
print('hello_sound_avail :', fields['sound_available'])
print('hello_asset_mode  :', [h.get('asset_mode') for h in hellos])
print('missing_keys      :', {k: len(v) for k, v in missing.items()})
print('non_bool_values   :', {k: v for k, v in not_bool.items() if v})
print('stable_across_both:', consistent)
print('touch_warn_seen   :', touch_warn, '| hello matches log:', touch_agrees)
print('sound_warn_seen   :', sound_warn, '| hello matches log:', sound_agrees)
print('boot_log_frames   :', [(p.get('level'), p.get('msg')) for p in logs][:8])
print('state_acks        :', len(acks), 'applied:', sum(bool(a.get('applied')) for a in acks))
print('pages_rendered    :', pages)
print('heartbeats        :', len(hb), 'uptime_s:', uptimes, 'monotonic:', monotonic)
print('heap_min          :', heaps[:1], '->', heaps[-1:], 'non_increasing:', heap_noninc)
print('warn_frames       :', len(warns))
print('error_frames      :', len(errors))
print('panic/reset_lines :', len(panics), panics[:3])
print('host_decode       :')
for ln in go_check.splitlines():
    print('   ', ln)
host_ok = 'FAILED' not in go_check
if hellos:
    expect = 'touch=%s key=%s sound_available=%s' % (
        str(hellos[0].get('touch')).lower(), str(hellos[0].get('key')).lower(),
        str(hellos[0].get('sound_available')).lower())
    host_ok = host_ok and expect in go_check
    print('host_decode_expect:', expect)
ok = (fw == ['buddy-0.1.0'] and len(hellos) >= 2
      and all(not missing[k] for k in HELLO_KEYS)
      and all(not not_bool[k] for k in HELLO_KEYS)
      and consistent and touch_agrees and sound_agrees and host_ok
      and not panics and not errors and monotonic and heap_noninc
      and len(acks) >= 8 and {'tasks', 'standby'} <= set(pages))
print('RESULT            :', 'PASS' if ok else 'FAIL')
RAW.close()
