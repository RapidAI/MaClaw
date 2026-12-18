#!/bin/bash
echo "=== strings context around desktop_resources.json in backup ==="
strings /opt/maclaw-node/backup/desktopd.bak-20261211-195900 2>/dev/null | grep -n -B2 -A2 "desktop_resources" | head -20
echo "=== in current binary ==="
strings /opt/maclaw-node/desktopd 2>/dev/null | grep -n -B2 -A2 "desktop_resources" | head -20
echo "=== backup binary version string ==="
strings /opt/maclaw-node/backup/desktopd.bak-20261211-195900 2>/dev/null | grep -m3 -E "dev\+|^version=|serviceVersion"
echo "=== current binary version string ==="
strings /opt/maclaw-node/desktopd 2>/dev/null | grep -m3 -E "dev\+|^version=|serviceVersion"
echo "=== binary mtimes ==="
ls -la --time-style=full-iso /opt/maclaw-node/desktopd /opt/maclaw-node/backup/desktopd.bak-20261211-195900
