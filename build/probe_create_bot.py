import sqlite3, json, urllib.request, time

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()
hub = json.loads(cfg["remote_hub_url"]).strip('"')
tok = json.loads(cfg["remote_viewer_token"]).strip('"')

def call(method, path, body=None):
    data = None if body is None else json.dumps(body).encode("utf-8")
    req = urllib.request.Request(hub + path, data=data, method=method, headers={"Authorization": "Bearer " + tok, "Accept": "application/json", "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")
    except Exception as e:
        return 0, "ERR " + str(e)

name = "验证默认绑定-bot"
# 老 GUI 的原样请求体：主机下拉为空 -> node_id 发空串
st, body = call("POST", "/api/v1/bots", {"name": name, "description": "验证新建 bot 默认落在绑定主机", "desktop": True, "node_id": ""})
print("POST /api/v1/bots ->", st)
try:
    created = json.loads(body)
    print("  id       =", created.get("id"))
    print("  node_id  =", created.get("node_id"))
    print("  instance =", created.get("instance_id"))
    print("  mode     =", created.get("desktop_mode"))
except Exception as e:
    print("  raw:", body[:400])

time.sleep(2)
st, body = call("GET", "/api/v1/bots")
d = json.loads(body)
for b in (d.get("items") or []):
    print("list:", b.get("name"), "| node_id=", b.get("node_id"), "| instance=", b.get("instance_id"), "| created=", b.get("created_at"))
