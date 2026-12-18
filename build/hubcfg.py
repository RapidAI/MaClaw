import sqlite3, json, re

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
rows = con.execute('select key, value_json, updated_at from config_entries').fetchall()
con.close()
print("total keys:", len(rows))
for k, v, upd in rows:
    if re.search(r"hub|remote|token|viewer|server|endpoint", k, re.I):
        s = str(v)
        if re.search(r"token|secret|key", k, re.I):
            print("  %-42s <len %d> updated=%s" % (k, len(s), upd))
        else:
            print("  %-42s %s" % (k, s[:160]))
