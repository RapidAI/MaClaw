set -u
python3 - <<'PY'
import sqlite3
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
print("=== system_settings updated_at for bot keys ===")
for r in cur.execute("SELECT key, updated_at, length(value_json) FROM system_settings WHERE key LIKE 'bot%' OR key='edge_nodes' ORDER BY key"):
    print("  ", r)
print()
print("=== max updated_at overall ===")
print(cur.execute("SELECT key, updated_at FROM system_settings ORDER BY updated_at DESC LIMIT 8").fetchall())
PY
echo
echo "=== hub.log tail around restart ==="
ls -la /data/soft/hub/data/logs/hub.log 2>/dev/null
tail -60 /data/soft/hub/data/logs/hub.log 2>/dev/null | cut -c1-220
