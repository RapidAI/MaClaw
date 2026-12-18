set -u
echo "=== 12950 has the move route? ==="
curl -sS -o /dev/null -w 'GET  /api/admin/bots/servers -> %{http_code}\n' --max-time 6 http://127.0.0.1:9399/api/admin/bots/servers
curl -sS -o /dev/null -w 'POST /api/admin/bots/x/move -> %{http_code}\n' --max-time 6 -X POST -H 'Content-Type: application/json' -d '{"node_id":"091b87794ad36187a8f1fe5cf35b1a13"}' http://127.0.0.1:9399/api/admin/bots/x/move
echo
echo "=== full log window 21:05:30 - 21:07:30 ==="
awk '$0 >= "2026/12/14 21:05:30" && $0 <= "2026/12/14 21:07:30"' /data/soft/hub/data/logs/hub.log 2>/dev/null | grep -a -v "handleMachineHeartbeat" | grep -a -v "token bank auto withdraw" | grep -a -v "heartbeat OK from" | grep -a -v "没有这个 MBot" | cut -c1-300
