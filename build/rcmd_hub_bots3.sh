set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
raw=cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()[0]
rec=json.loads(raw)
print("top-level keys:", list(rec.keys()))
bots=rec.get("bots") or []
print("bots:", len(bots))
for b in bots:
    print("  - id=%s name=%r node_id=%s instance_id=%s srv_id=%s user=%s tenant=%s status=%s" % (
        b.get("id"), b.get("name"), b.get("node_id"), b.get("instance_id"), b.get("srv_id"),
        b.get("owner_user_id") or b.get("hub_user_id"), b.get("owner_tenant_id") or b.get("hub_tenant_id"), b.get("status")))
print()
nl=rec.get("node_links") or []
print("node_links: %d" % len(nl))
for l in nl:
    print("  - node_id=%s base_url=%s admin_secret_set=%s name=%s" % (
        l.get("node_id"), l.get("base_url"), bool(l.get("admin_secret")), l.get("name")))
print("owner_node:", json.dumps(rec.get("owner_node"), ensure_ascii=False))
print("srv_links:", json.dumps(rec.get("srv_links"), ensure_ascii=False))
print("dial_node:", rec.get("dial_node"))
print("admin_secret_set(top):", bool(rec.get("admin_secret")), "base_url:", rec.get("base_url"))
print()
print("=== edge_nodes ===")
raw2=cur.execute("SELECT value_json FROM system_settings WHERE key='edge_nodes'").fetchone()[0]
en=json.loads(raw2)
print(json.dumps(en, ensure_ascii=False)[:1500])
PY
