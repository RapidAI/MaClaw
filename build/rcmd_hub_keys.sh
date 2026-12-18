set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
print("=== system_settings keys ===")
for (k,l) in cur.execute("SELECT key, length(value_json) FROM system_settings ORDER BY key").fetchall():
    print("  %-60s %s" % (k,l))
PY
