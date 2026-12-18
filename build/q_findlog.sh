set -u
echo "== /data/soft/hub =="
ls -la /data/soft/hub/ 2>/dev/null | head -30
echo "== start.sh =="
cat /data/soft/hub/start.sh 2>/dev/null | head -40
echo "== systemd units matching maclaw =="
systemctl list-units --type=service --all --no-pager 2>/dev/null | grep -i -E "maclaw|hub" | head -10
echo "== journal units =="
journalctl --no-pager -n 3 2>&1 | head -5
