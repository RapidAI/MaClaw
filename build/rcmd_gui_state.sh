set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
# the user's own hub user
U="u_1774953507292043644"
print("=== machines for user", U, "===")
for r in cur.execute("SELECT id, name, status, last_seen_at, app_version, platform FROM machines WHERE user_id=? ORDER BY last_seen_at DESC", (U,)).fetchall():
    print("  ", r)
print()
print("=== machine_heartbeat_log tail for that user ===")
cols=[c[1] for c in cur.execute("PRAGMA table_info(machine_heartbeat_log)").fetchall()]
print("cols:", cols)
try:
    for r in cur.execute("SELECT * FROM machine_heartbeat_log ORDER BY rowid DESC LIMIT 5").fetchall():
        print("  ", str(r)[:200])
except Exception as e:
    print("  ERR", e)
print()
print("=== bots table in conversations? check chat/bot refs in hub.log after 14:00 ===")
PY
echo "=== hub.log: GUI bot list requests (user bot) after 14:00 ==="
grep -a "GET /api/v1/bots " /var/log/nginx/hub.maclaw.top.access.log 2>/dev/null | tail -6 | cut -c1-220
echo
echo "=== all requests 14:0x from GUI ip ==="
grep -a "220.181.41.115" /var/log/nginx/hub.maclaw.top.access.log 2>/dev/null | grep -a "14/Dec/2026:14:" | tail -12 | cut -c1-240
