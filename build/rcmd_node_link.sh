set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
rec=json.loads(cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()[0])
nl=(rec.get("node_links") or [])
for l in nl:
    print("node_id:", l.get("node_id"))
    print("  base_url:", l.get("base_url"))
    print("  admin_secret set:", bool(l.get("admin_secret")), "len:", len(l.get("admin_secret") or ""))
    print("  maclaw_tenant_id:", l.get("maclaw_tenant_id"))
    conn=l.get("connection") or {}
    print("  connection:", {k:(v if k in ("tenant_id","user_id") else "<len=%d>"%len(str(v or ""))) for k,v in conn.items()})
    for p in (l.get("principals") or []):
        print("   principal: hub_user_id=%s user_id=%s tenant=%s api_key=%s..." % (
            p.get("hub_user_id"), p.get("user_id"), p.get("tenant_id"), (p.get("api_key") or "")[:10]))
print()
print("owner_node pin:", json.dumps(rec.get("owner_node"), ensure_ascii=False))
print("hub_identities:", json.dumps(rec.get("hub_identities"), ensure_ascii=False)[:400])
PY
echo
echo "=== edge_nodes srv_admin_secret vs node_link admin_secret ==="
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
en=json.loads(cur.execute("SELECT value_json FROM system_settings WHERE key='edge_nodes'").fetchone()[0])
rec=json.loads(cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()[0])
for n in en.get("nodes") or []:
    print("node", n.get("id"), "name", n.get("name"), "srv_admin_secret:", (n.get("srv_admin_secret") or "")[:16], "len", len(n.get("srv_admin_secret") or ""))
    for l in (rec.get("node_links") or []):
        if l.get("node_id")==n.get("id"):
            print("   link admin_secret:", (l.get("admin_secret") or "")[:16], "len", len(l.get("admin_secret") or ""))
            print("   equal:", l.get("admin_secret")==n.get("srv_admin_secret"))
PY
