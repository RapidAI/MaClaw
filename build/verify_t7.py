"""T7: verify the NV3023 profile now reports the correct board identity.

The previous round flashed the round-panel EchoEar profile to this NV3023
module, so `hello` claimed board=echoear-2st / panel=st77916-360 / 360x360
round while the glass is a 240x240 single-key module. This script hard-resets
through esptool, reopens the USB-Serial/JTAG CDC port, captures the boot
frames, then asks for a host-triggered hello and checks:

  * board == fangtang-4g, disp.panel == nv3023-240, disp.w/h == 240, round false
  * the frame parses with the host's own Go decoder (buddy/protocol)
  * heartbeats keep a monotonic uptime and a non-rising heap_min (no reset)

Usage: verify_t7.py [COM5]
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
HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(HERE)

t0 = time.time()
lines = []
RAW = open(os.path.join(HERE, 'buddy-t7-frames.tsv'), 'w', encoding='utf-8')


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
        RAW.write('%s\t%s\n' % (tag, line))
        print('%6.2f %-9s %s' % (stamp(), tag, line[:190]), flush=True)


def frames(kind=None):
    out = []
    for _, _, line in lines:
        if not line.startswith('{'):
            continue
        try:
            msg = json.loads(line)
        except Exception:
            continue
        if kind is None or msg.get('type') == kind:
            out.append(msg)
    return out


def main():
    rc, mac = reset_via_esptool()
    print('esptool reset rc=%d mac=%s' % (rc, mac), flush=True)
    time.sleep(1.0)
    s = open_port()
    try:
        pump(s, 8.0, 'boot')
        s.write(b'{"type": "hello", "proto": 2, "host": "t7-verify"}\n')
        s.flush()
        pump(s, 4.0, 'hello')
        for i in range(3):
            s.write(b'{"type": "state", "seq": %d, "counts": {"total": 3, '
                    b'"in_progress": 2, "pending": 0, "paused": 0, "done": 1, '
                    b'"failed": 0}, "current": [{"id": "t0", "title": "\xe9\xaa\x8c'
                    b'\xe8\xaf\x81\xe4\xbb\xbb\xe5\x8a\xa1", "phase": "\xe9\x98\xb6'
                    b'\xe6\xae\xb5"}]}\n' % (i + 1))
            s.flush()
            pump(s, 1.6, 'state')
        pump(s, 3.0, 'tail')
    finally:
        s.close()
        RAW.close()

    hellos = frames('hello')
    logs = frames('log')
    beats = frames('heartbeat')
    acks = frames('state_ack')

    print('\n==== T7 NV3023 IDENTITY REPORT ====')
    print('device_mac        :', mac)
    problems = []

    if not hellos:
        problems.append('no hello frame captured')
        print('hello             : MISSING')
    else:
        h = hellos[0]
        disp = h.get('disp') or {}
        print('hello_board       :', h.get('board'))
        print('hello_panel       :', disp.get('panel'))
        print('hello_geometry    : %sx%s round=%s' % (disp.get('w'), disp.get('h'),
                                                     disp.get('round')))
        print('hello_touch/key   : touch=%s key=%s sound=%s' % (
            h.get('touch'), h.get('key'), h.get('sound_available')))
        if h.get('board') != 'fangtang-4g':
            problems.append('board is %r, expected fangtang-4g' % h.get('board'))
        if disp.get('panel') != 'nv3023-240':
            problems.append('panel is %r, expected nv3023-240' % disp.get('panel'))
        if (disp.get('w'), disp.get('h')) != (240, 240):
            problems.append('geometry is %sx%s, expected 240x240' % (disp.get('w'),
                                                                     disp.get('h')))
        if disp.get('round'):
            problems.append('round is true on a square panel')
        if h.get('touch'):
            problems.append('touch true: this module has no I2C touch panel')
        if not h.get('key'):
            problems.append('key false: the front key did not initialise')

    if len(hellos) > 1:
        a = json.dumps(hellos[0], sort_keys=True)
        b = json.dumps(hellos[1], sort_keys=True)
        print('hello_repeatable  :', 'yes' if a == b else 'NO')
        if a != b:
            problems.append('boot and host-triggered hello disagree')

    warns = [m.get('msg', '') for m in logs if m.get('level') in ('warn', 'error')]
    print('warn/error frames :', len(warns))
    for w in warns:
        print('   ', w)

    print('state_acks        : %d/%d applied' % (
        sum(1 for m in acks if m.get('applied')), len(acks)))

    if beats:
        ups = [m.get('uptime_s') for m in beats]
        heaps = [m.get('heap_min') for m in beats]
        mono = all(b >= a for a, b in zip(ups, ups[1:]))
        heap_ok = all(b <= a for a, b in zip(heaps, heaps[1:]))
        print('heartbeats        : %d, uptime %s->%s monotonic=%s heap_min %s->%s '
              'non_rising=%s' % (len(beats), ups[0], ups[-1], mono, heaps[0],
                                 heaps[-1], heap_ok))
        if not mono:
            problems.append('uptime went backwards: device reset')
        if not heap_ok:
            problems.append('heap_min rose: device reset')
    else:
        problems.append('no heartbeat frame')

    panic = [l for _, _, l in lines if any(k in l for k in (
        'Guru Meditation', 'abort()', 'assert failed', 'Stack canary',
        'Backtrace', 'panic', 'rst:0x'))]
    print('panic/reset marks :', len(panic))

    if hellos:
        hello_line = json.dumps(hellos[0], ensure_ascii=False)
        go = subprocess.run(['go', 'run', './build/hello_decode', hello_line],
                            capture_output=True, text=True, cwd=ROOT)
        print('host_decode       :', (go.stdout or go.stderr).strip()[:200])
        if go.returncode != 0:
            problems.append('host Go decoder rejected the hello frame')

    print('problems          :', len(problems))
    for p in problems:
        print('   -', p)
    print('RESULT            :', 'PASS' if not problems else 'FAIL')
    return 0 if not problems else 1


if __name__ == '__main__':
    sys.exit(main())
