#!/bin/bash
echo "=== maclawsrv version line ==="
journalctl -u maclaw-srv --since "2026-12-10" --no-pager 2>/dev/null | grep -m3 -E "version=" 
systemctl show maclaw-srv -p ExecStart --no-pager
echo "=== desktopd version line (current) ==="
journalctl -u maclaw-desktopd --since "2026-12-14 16:01:00" --no-pager 2>/dev/null | grep -m2 -E "version="
