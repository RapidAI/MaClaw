set -u
which sqlite3 python3 python 2>/dev/null
echo "---"
python3 - <<'PY'
import sqlite3, os
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
tabs=[r[0] for r in cur.execute("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")]
print("tables:", len(tabs))
cand=[t for t in tabs if any(k in t.lower() for k in ("bot","node","srv","instance"))]
print("candidate tables:", cand)
PY
