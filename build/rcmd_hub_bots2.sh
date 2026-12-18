set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
rows=cur.execute("SELECT key, length(value_json) FROM system_settings WHERE key LIKE '%bot%' OR key LIKE '%node%'").fetchall()
print("candidate keys:", rows)
for (k,) in rows:
    if k!="bot_management":
        continue
    raw=cur.execute("SELECT value_json FROM system_settings WHERE key=?", (k,)).fetchone()[0]
    try:
        rec=json.loads(raw)
    except Exception as e:
        print("parse err", e); continue
    print("=== top-level keys:", list(rec.keys()))
    bots=rec.get("bots") or []
    print("bots:", len(bots))
    for b in bots:
        print("  - id=%s name=%s node_id=%s instance_id=%s srv_id=%s user=%s tenant=%s status=%s" % (
            b.get("id"), b.get("name"), b.get("node_id"), b.get("instance_id"), b.get("srv_id"),
            b.get("owner_user_id") or b.get("hub_user_id"), b.get("owner_tenant_id") or b.get("hub_tenant_id"), b.get("status")))
    print()
    print("node_links:", json.dumps(rec.get("node_links"), ensure_ascii=False)[:800])
    print("owner_node:", json.dumps(rec.get("owner_node"), ensure_ascii=False)[:400])
    print("srv_links:", json.dumps(rec.get("srv_links"), ensure_ascii=False)[:400])
    print("dial_node:", rec.get("dial_node"))
PY
