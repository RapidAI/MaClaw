set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
# find all system_settings keys that mention a bot id
raw=cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()[0]
rec=json.loads(raw)
print("=== principals (first 3) ===")
pr=rec.get("principals") or []
print("principals count:", len(pr))
for p in pr[:3]:
    print(json.dumps(p, ensure_ascii=False)[:600])
print()
print("=== hub_identities ===")
hi=rec.get("hub_identities")
print(json.dumps(hi, ensure_ascii=False)[:800])
print()
print("=== desktop ===")
print(json.dumps(rec.get("desktop"), ensure_ascii=False)[:600])
print()
print("=== connection ===")
print(json.dumps(rec.get("connection"), ensure_ascii=False)[:400])
print()
# scan all keys for bot_2fab545e2bf15074
print("=== scan all system_settings for bot_2fab545e2bf15074 ===")
for (k, v) in cur.execute("SELECT key, value_json FROM system_settings WHERE value_json LIKE '%bot_2fab545e2bf15074%'").fetchall():
    print("  key:", k)
print("=== scan other tables ===")
for tbl in ("machines","sessions","chat_messages","admin_audit_logs","node_executions","tenants","users"):
    try:
        cols=[r[1] for r in cur.execute("PRAGMA table_info(%s)"%tbl).fetchall()]
        for c in cols:
            try:
                n=cur.execute("SELECT COUNT(*) FROM %s WHERE CAST(%s AS TEXT) LIKE '%%bot_2fab545e2bf15074%%'"%(tbl,c)).fetchone()[0]
                if n:
                    print("  %s.%s -> %d rows"%(tbl,c,n))
            except Exception:
                pass
    except Exception as e:
        print("  ",tbl,"ERR",e)
PY
