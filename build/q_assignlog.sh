set -u
LOG=/data/soft/hub/data/logs/maclaw-hub.out.log
echo "== lines mentioning desktop-services / assignments / nodes settings =="
grep -a -n -E "assignments|desktop-services|bots/nodes|POST /api/admin" "$LOG" 2>/dev/null | tail -40
echo "== around 15:39 =="
grep -a -n -E "^2026/12/14 15:3[5-9]:" "$LOG" 2>/dev/null | grep -a -E "assign|desktop|node|srv|pin" | tail -30
echo "== around 21:0[0-9] srv / instance / node =="
grep -a -n -E "^2026/12/14 21:0[0-9]:" "$LOG" 2>/dev/null | grep -a -E "node|srv|instance|pin|assign" | tail -40
