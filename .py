import sqlite3
db = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
con = sqlite3.connect("file:" + db + "?mode=ro", uri=True)
cur = con.cursor()
rows = cur.execute("SELECT name, type FROM sqlite_master WHERE type IN ('table','view')").fetchall()
print("objects:", len(rows))
for n, t in rows:
    print(t, n)
