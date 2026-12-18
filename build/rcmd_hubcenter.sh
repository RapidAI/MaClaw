set -u
python3 - <<'PY'
import sqlite3, json, glob, os
for DB in glob.glob("/data/soft/hubcenter/data/*.db") + glob.glob("/data/soft/hub/data/*.db"):
    print("=====", DB)
    try:
        con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
        cur=con.cursor()
        rows=cur.execute("SELECT key, length(value_json) FROM system_settings WHERE key LIKE '%bot%'").fetchall()
        print("  bot keys:", rows)
        for (k,) in cur.execute("SELECT key FROM system_settings WHERE key LIKE '%bot_management%'").fetchall():
            raw=cur.execute("SELECT value_json FROM system_settings WHERE key=?", (k,)).fetchone()[0]
            rec=json.loads(raw)
            bots=rec.get("bots") or []
            print("   key=%s bots=%d" % (k, len(bots)))
            for b in bots:
                print("      -", b.get("id"), repr(b.get("name")), "node=%r" % b.get("node_id"), "inst=%r" % b.get("instance_id"), "owner=%r" % b.get("owner_user_id"))
    except Exception as e:
        print("  ERR", type(e).__name__, e)
PY
