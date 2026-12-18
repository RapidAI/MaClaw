set -u
python3 - <<'PY'
import sqlite3, json, urllib.request, urllib.error, time, hashlib, base64, hmac, os

DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()

def setting(key):
    r=cur.execute("SELECT value_json FROM system_settings WHERE key=?", (key,)).fetchone()
    if not r: return None
    try: return json.loads(r[0]).get("value")
    except Exception: return None

# machine tokens: the GUI authenticates with X-Machine-ID + a machine token
cols=[c[1] for c in cur.execute("PRAGMA table_info(machines)").fetchall()]
print("machines cols:", cols)
rows=cur.execute("SELECT * FROM machines").fetchall()
for r in rows:
    d=dict(zip(cols,r))
    for k in list(d):
        v=str(d[k] or "")
        if len(v)>24 and k not in ("id",):
            d[k]="<len=%d>"%len(v)
    print("  ", d)
PY
