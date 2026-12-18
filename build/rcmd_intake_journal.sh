
set -e
echo "=== systemd units ==="
systemctl list-units --type=service --all | grep -i maclaw || true
echo
echo "=== maclaw-srv unit state ==="
systemctl show maclaw-srv -p ActiveState -p SubState -p ExecStart -p FragmentPath 2>&1 || true
echo
echo "=== journald maclaw-srv 15:40-16:10 ==="
journalctl -u maclaw-srv --since "2026-12-14 15:40:00" --until "2026-12-14 16:10:00" --no-pager 2>&1 | tail -120 || true
echo
echo "=== bot-intake count today (journal) ==="
journalctl -u maclaw-srv --since "2026-12-14 00:00:00" --no-pager 2>&1 | grep -c "bot-intake" || true
echo
echo "=== instances dirs ==="
ls -la /var/lib/maclaw/srv/tenants/ 2>&1 || true
find /var/lib/maclaw/srv/tenants -maxdepth 4 -type d -name instances 2>/dev/null | while read d; do echo "-- $d"; ls -la "$d" | head -20; done
