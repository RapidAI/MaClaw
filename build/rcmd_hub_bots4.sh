set -u
python3 - <<'PY'
import sqlite3, json
DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
raw=cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management:conv:u_1774953507292043644'").fetchone()[0]
rec=json.loads(raw)
print("top keys:", list(rec.keys()))
bots=rec.get("bots") or []
print("bots:", len(bots))
for b in bots:
    keys={k:b.get(k) for k in ("id","name","node_id","instance_id","srv_id","status","owner_user_id","owner_tenant_id","hub_user_id","hub_tenant_id","srv_instance_id","agent_instance_id")}
    print("  -", json.dumps(keys, ensure_ascii=False))
print()
print("full first bot:")
if bots:
    print(json.dumps(bots[0], ensure_ascii=False)[:1200])
PY
