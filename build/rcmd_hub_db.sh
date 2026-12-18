set -u
echo "=== hub data dir ==="
ls -la /data/soft/hub/data | head -30
echo
echo "=== sqlite dbs ==="
find /data/soft/hub/data -maxdepth 2 -name '*.db' -o -maxdepth 2 -name '*.sqlite*' 2>/dev/null | head -20
echo
echo "=== config ==="
grep -E 'db|sqlite|path|data' /data/soft/hub/configs/config.yaml 2>/dev/null | head -30
