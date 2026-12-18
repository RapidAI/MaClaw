set -u
echo "=== hub log: bot_2fab545e2bf15074 (last 25) ==="
grep -a "bot_2fab545e2bf15074" /data/soft/hub/data/logs/maclaw-hub.out.log 2>/dev/null | tail -25
echo
echo "=== admin_audit_logs: bot actions ==="
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
cols=[r[1] for r in cur.execute("PRAGMA table_info(admin_audit_logs)").fetchall()]
print("cols:", cols)
try:
    rows=cur.execute("SELECT * FROM admin_audit_logs ORDER BY created_at DESC LIMIT 40").fetchall()
    for r in rows:
        d=dict(zip(cols,r))
        print("  ", d.get("created_at"), d.get("action"), json.dumps(d.get("payload_json"), ensure_ascii=False)[:220])
except Exception as e:
    print("ERR", e)
PY
