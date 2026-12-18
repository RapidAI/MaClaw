#!/bin/bash
echo "=== backup binaries ==="
ls -la /opt/maclaw-node/backup/ 2>/dev/null | head -20
echo "=== does any backup binary know desktop_resources.json? ==="
for f in /opt/maclaw-node/backup/desktopd* /opt/maclaw-node/desktopd; do
  [ -f "$f" ] || continue
  n=$(grep -c "desktop_resources.json" "$f" 2>/dev/null || echo 0)
  v=$(strings "$f" 2>/dev/null | grep -m1 "^version=" || echo "")
  echo "$(basename $f): desktop_resources.json hits=$n"
done
echo "=== current desktopd binary: does it know the file? ==="
grep -c "desktop_resources.json" /opt/maclaw-node/desktopd 2>/dev/null || echo 0
echo "=== botnode log since 16:01:30 (tunnel state) ==="
journalctl -u maclaw-botnode --since "2026-12-14 16:01:30" --no-pager 2>/dev/null | tail -12
echo "=== botnode established connections ==="
ss -tnp 2>/dev/null | grep -i botnode | head -10 || true
