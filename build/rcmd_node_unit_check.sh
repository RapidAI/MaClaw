#!/bin/bash
echo "=== botnode unit: PartOf / After / Restart ==="
systemctl show maclaw-botnode -p PartOf -p After -p Restart -p Requires -p Wants
echo "--- unit file text (filtered) ---"
grep -E '^(PartOf|After|Requires|Wants|ExecStart|EnvironmentFile|Restart)=' /etc/systemd/system/maclaw-botnode.service 2>/dev/null || grep -E '^(PartOf|After|Requires|Wants|ExecStart|EnvironmentFile|Restart)=' /usr/lib/systemd/system/maclaw-botnode.service 2>/dev/null
echo "=== desktopd unit (filtered) ==="
grep -E '^(PartOf|After|Requires|Wants|ExecStart|EnvironmentFile)=' /etc/systemd/system/maclaw-desktopd.service 2>/dev/null || grep -E '^(PartOf|After|Requires|Wants|ExecStart|EnvironmentFile)=' /usr/lib/systemd/system/maclaw-desktopd.service 2>/dev/null

echo "=== desktopd state dir ==="
ls -la /var/lib/maclaw/desktopd/ 2>/dev/null | head -20

echo "=== botnode restart today ==="
journalctl -u maclaw-botnode --since "2026-12-14 15:25:00" --no-pager 2>/dev/null | grep -E 'Stopping|Started|connected|tunnel|enroll' | tail -20
