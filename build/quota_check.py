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

st, body = get("/api/v1/bots")
print("===== GET /api/v1/bots status", st)
try:
    data = json.loads(body)
    print("desktop_quota:", json.dumps(data.get("desktop_quota"), ensure_ascii=False))
    for b in (data.get("items") or []):
        print("bot:", json.dumps({k: b.get(k) for k in ("id","name","node_id","computer_node_id","desktop_mode","instance_id","created_at")}, ensure_ascii=False))
except Exception as e:
    print("parse err", e, body[:600])

st, body = get("/api/v1/bots/desktop-node")
print("===== GET /api/v1/bots/desktop-node status", st)
try:
    d = json.loads(body)
    print(json.dumps(d, ensure_ascii=False)[:1500])
except Exception as e:
    print("parse err", e, body[:800])
