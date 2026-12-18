import sqlite3, json, datetime

db = r"C:\Users\ma139\.maclaw\data\desktop_bot_local_store.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
rows = con.execute("select user_key, bot_id, messages, updated_at from bot_transcript order by updated_at").fetchall()
con.close()

def ts(v):
    try:
        if v and v > 10**15:
            v = v / 1000.0
        return datetime.datetime.fromtimestamp(float(v)).strftime("%m-%d %H:%M:%S")
    except Exception:
        return str(v)

for user_key, bot_id, msgs, upd in rows:
    print("=" * 90)
    print("bot=%s updated=%s" % (bot_id, ts(upd)))
    try:
        arr = json.loads(msgs)
    except Exception:
        print(" raw:", str(msgs)[:300]); continue
    for m in arr[-8:]:
        role = m.get("role")
        c = str(m.get("content"))
        extra = ""
        if m.get("runId"):
            extra += " run=%s" % m.get("runId")
        if m.get("failed"):
            extra += " FAILED=%s" % str(m.get("content"))[:60]
        if m.get("delivery"):
            extra += " delivery=%s" % m.get("delivery")
        print("  [%s] %s%s" % (role, c[:160].replace(chr(10), " "), extra))
