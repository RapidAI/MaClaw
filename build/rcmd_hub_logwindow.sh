set -u
echo "=== hub.log 13:07:30 - 13:11:00 ==="
awk '$0 >= "2026/12/14 13:07:30" && $0 <= "2026/12/14 13:11:00"' /data/soft/hub/data/logs/hub.log 2>/dev/null | grep -a -v "handleMachineHeartbeat" | grep -a -v "token bank auto withdraw" | grep -a -v "heartbeat OK from" | cut -c1-260 | head -80
