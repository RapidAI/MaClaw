import os, re, sqlite3, hashlib, json, sys

DB = r"C:\Users\ma139\.minimax\v2\sqlite\runtime-state.sqlite"
con = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
cur = con.cursor()

def fp(s):
    return hashlib.sha256(s.encode("utf-8")).hexdigest()[:16]

needles = ["sunion123", "Sunion321sunion321!!"]
for tbl in ("local_runtime_message_rows",):
    cols = [r[1] for r in cur.execute("PRAGMA table_info(%s)" % tbl).fetchall()]
    print(tbl, cols)
    for i, (mid, sid, role, did) in enumerate(cur.execute(
            "SELECT id, session_id, role, data_json FROM %s" % tbl).fetchall()):
        raw = did
        if isinstance(raw, bytes):
            raw = raw.decode("utf-8", "replace")
        s = str(raw)
        for nd in needles:
            if nd in s:
                # print masked context
                idx = s.find(nd)
                ctx = s[max(0, idx-90): idx+len(nd)+60]
                ctx = ctx.replace(nd, "<CRED len=%d sha=%s>" % (len(nd), fp(nd)))
                print("HIT %s role=%s sid=%s ctx=%r" % (tbl, role, sid[:12], ctx))
                break

print("--- questionnaire / turn_ingress tables for user text ---")
for tbl in ("local_runtime_turn_ingress", "local_runtime_message_search_docs"):
    try:
        cs = [r[1] for r in cur.execute("PRAGMA table_info(%s)" % tbl).fetchall()]
        print(tbl, cs)
    except Exception as e:
        print(tbl, "ERR", e)
