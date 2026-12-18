
import sqlite3, json, urllib.request

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()
hub = json.loads(cfg["remote_hub_url"]).strip('"')
tok = json.loads(cfg["remote_viewer_token"]).strip('"')

def get(path):
    req = urllib.request.Request(hub + path, headers={"Authorization": "Bearer " + tok, "Accept": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except Exception as e:
        return 0, "ERR " + str(e)

for path in ["/api/v1/bots", "/api/v1/bots/overview"]:
    st, body = get(path)
    print("=====", path, "status", st)
    try:
        data = json.loads(body)
    except Exception:
        print(body[:1500]); continue
    items = data.get("items") or data.get("bots") or (data if isinstance(data, list) else [])
    if isinstance(data, dict) and not items:
        print("keys:", list(data.keys()))
        print(json.dumps(data, ensure_ascii=False)[:2500])
        continue
    for b in items:
        if not isinstance(b, dict):
            continue
        keep = {k: b.get(k) for k in ("id","name","instance_id","node_id","computer_node_id","desktop_mode","owner_user_id","tenant_id","srv_id","server_id","created_at") if k in b}
        print(json.dumps(keep, ensure_ascii=False))
