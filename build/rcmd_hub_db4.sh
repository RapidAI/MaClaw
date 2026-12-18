set -u
python3 - <<'PY'
import sqlite3
for DB in ("/data/soft/hub/data/maclaw-hub-maclaw.db", "/data/soft/hub/data/mobile/state.db"):
    print("=====", DB)
    try:
        con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
        cur=con.cursor()
        tabs=[r[0] for r in cur.execute("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")]
        print("tables:", len(tabs))
        for t in tabs:
            if any(k in t.lower() for k in ("bot","node","srv","instance","edge","desktop")):
                print("  *", t)
    except Exception as e:
        print("ERR", e)
PY
