set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
tabs=[r[0] for r in cur.execute("SELECT name FROM sqlite_master WHERE type='table'").fetchall()]
needles=["bot_2fab545e2bf15074"]
print("=== full scan for", needles, "===")
for t in tabs:
    try:
        cols=[r[1] for r in cur.execute("PRAGMA table_info(%s)"%t).fetchall()]
    except Exception:
        continue
    for c in cols:
        for nd in needles:
            try:
                rows=cur.execute("SELECT COUNT(*) FROM %s WHERE CAST(%s AS TEXT) LIKE ?"%(t,c), ("%"+nd+"%",)).fetchone()[0]
                if rows:
                    print("  HIT %s.%s -> %d" % (t,c,rows))
            except Exception:
                pass
print()
print("=== chat_channels / chat_members sample ===")
for t in ("chat_channels","experts","chat_presence"):
    try:
        cols=[r[1] for r in cur.execute("PRAGMA table_info(%s)"%t).fetchall()]
        n=cur.execute("SELECT COUNT(*) FROM %s"%t).fetchone()[0]
        print(t, "cols:", cols, "rows:", n)
    except Exception as e:
        print(t, "ERR", e)
PY
