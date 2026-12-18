import sqlite3, os, json, sys, re

BASE = r"C:\Users\ma139\.maclaw"
targets = [
    ("desktop_bot_local_store", os.path.join(BASE, "data", "desktop_bot_local_store.db")),
    ("pending_replies", os.path.join(BASE, "data", "pending_replies.db")),
]

def dump(db_path, label):
    print("=" * 70)
    print(label, db_path, os.path.exists(db_path))
    if not os.path.exists(db_path):
        return
    con = sqlite3.connect("file:%s?mode=ro" % db_path.replace("\\", "/"), uri=True)
    con.text_factory = str
    tables = [r[0] for r in con.execute("select name from sqlite_master where type='table'")]
    for t in tables:
        try:
            cnt = con.execute('select count(*) from "%s"' % t).fetchone()[0]
        except Exception as e:
            cnt = "err:%s" % e
        cols = [c[1] for c in con.execute('PRAGMA table_info("%s")' % t)]
        print("-- table %s rows=%s cols=%s" % (t, cnt, cols))
    con.close()

for label, p in targets:
    dump(p, label)

print("=" * 70)
print("SEARCH 北京天气 in all dbs")
import glob
dbs = glob.glob(os.path.join(BASE, "data", "**", "*.db"), recursive=True)
for db in dbs:
    try:
        con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
        con.text_factory = str
        tables = [r[0] for r in con.execute("select name from sqlite_master where type='table'")]
        for t in tables:
            cols = [c[1] for c in con.execute('PRAGMA table_info("%s")' % t)]
            textcols = [c for c in cols if c]
            if not textcols:
                continue
            for c in textcols:
                try:
                    rows = con.execute('select rowid, "%s" from "%s" where cast("%s" as text) like ? limit 10' % (c, t, c), ("%北京天气%",)).fetchall()
                except Exception:
                    continue
                for r in rows:
                    print("HIT", db, t, c, "rowid=", r[0])
                    s = str(r[1])
                    i = s.find("北京天气")
                    print(s[max(0, i-600):i+1200])
                    print("-" * 40)
        con.close()
    except Exception as e:
        print("ERR", db, e)
