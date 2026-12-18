set -u
echo "=== grep bot id under hub data (files) ==="
grep -rl "bot_2fab545e2bf15074" /data/soft/hub/data 2>/dev/null | head -20
echo
echo "=== node tunnel online? (hub log tail) ==="
ls -la /data/soft/hub/data/logs | tail -10
echo
echo "--- recent log lines mentioning the node id ---"
grep -a "091b87794ad36187a8f1fe5cf35b1a13" /data/soft/hub/data/logs/*.log 2>/dev/null | tail -15
