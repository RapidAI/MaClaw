import io, json, os, sqlite3, collections, sys

DB = r"C:\Users\ma139\.maclaw\data\ai_assistant_conversation.db"
OUT = r"D:\workprj\aicoder\experiments\intent_decision\data\real_user_texts.jsonl"

con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
cur = con.cursor()
tables = [r[0] for r in cur.execute("select name from sqlite_master where type='table'")]
print("tables:", tables)
for t in tables:
    try:
        cols = [c[1] for c in cur.execute("pragma table_info('%s')" % t)]
        n = cur.execute("select count(*) from '%s'" % t).fetchone()[0]
        print(" ", t, n, cols)
    except Exception as e:
        print(" ", t, "ERR", e)
