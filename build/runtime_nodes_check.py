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
print("===== GET /api/v1/bots", st)
try:
    d = json.loads(body)
    q = d.get("desktop_quota") or {}
    print("default_node_id  =", q.get("default_node_id"))
    print("default_node_name=", q.get("default_node_name"))
    print("lan_desktop      =", q.get("lan_desktop"))
    for b in (d.get("items") or []):
        print("bot:", b.get("name"), "node_id=", b.get("node_id"), "instance=", b.get("instance_id"))
except Exception as e:
    print("parse err", e, body[:400])

st, body = get("/api/v1/bots/runtime-nodes")
print("===== GET /api/v1/bots/runtime-nodes", st)
print(body[:800])
