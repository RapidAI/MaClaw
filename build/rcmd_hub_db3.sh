set -u
python3 - <<'PY'
import sqlite3
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
tabs=[r[0] for r in cur.execute("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")]
print("ALL TABLES:")
for t in tabs:
    print("  ", t)
PY
