
import sqlite3, json, urllib.request

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\","/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()
hub = json.loads(cfg["remote_hub_url"]).strip('"')
tok = json.loads(cfg["remote_viewer_token"]).strip('"')
print("hub:", hub)

def get(path):
    req = urllib.request.Request(hub + path, headers={"Authorization": "Bearer " + tok, "Accept": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=25) as r:
            return r.status, r.read().decode("utf-8","replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8","replace")
    except Exception as e:
        return 0, "ERR " + str(e)

paths = [
  "/api/v1/bots/desktop-node",
  "/api/v1/bots/desktop-computer",
  "/api/v1/edge/viewer/091b87794ad36187a8f1fe5cf35b1a13",
  "/api/v1/self-desktop-nodes",
  "/api/v1/bots/overview",
]
for p in paths:
    st, body = get(p)
    print("=====", p, "status", st)
    print(body[:1200])
