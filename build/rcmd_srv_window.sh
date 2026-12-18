
echo "=== unit: maclaw-srv ==="
systemctl cat maclaw-srv 2>&1 | head -40
echo
echo "=== log dirs ==="
ls -la /var/lib/maclaw/srv/logs/ 2>&1 | head -30
echo
echo "=== srv data root ==="
ls -la /var/lib/maclaw/srv/ 2>&1 | head -30
echo
echo "=== grep bot-intake anywhere under /var/lib/maclaw ==="
grep -rl "bot-intake" /var/lib/maclaw/ 2>/dev/null | head -20
echo
echo "=== files modified in window 15:50-16:10 today under /var/lib/maclaw ==="
find /var/lib/maclaw -newermt "2026-12-14 15:50:00" ! -newermt "2026-12-14 16:10:00" -type f 2>/dev/null | head -60
echo
echo "=== env keys (names only) ==="
grep -oE '^[A-Z0-9_]+=' /etc/maclaw/maclawsrv.env 2>/dev/null | tr -d '=' | tr '\n' ' '
echo
echo "=== listening sockets ==="
ss -lntp 2>/dev/null | head -20
echo
echo "=== established conns to node srv port ==="
ss -tnp 2>/dev/null | grep -E "18080|18081" | head -20
