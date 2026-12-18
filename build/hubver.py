
import sqlite3, json, urllib.request
db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\","/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()
hub = json.loads(cfg["remote_hub_url"]).strip('"')
tok = json.loads(cfg["remote_viewer_token"]).strip('"')
def get(path, auth=True):
    h = {"Accept":"application/json"}
    if auth: h["Authorization"] = "Bearer " + tok
    req = urllib.request.Request(hub + path, headers=h)
    try:
        with urllib.request.urlopen(req, timeout=25) as r:
            return r.status, r.read().decode("utf-8","replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8","replace")
    except Exception as e:
        return 0, "ERR " + str(e)
for p in ["/version","/api/version","/health","/api/v1/health","/api/v1/bots/desktop-node","/api/v1/bots/srv-links"]:
    st, body = get(p)
    print("=====", p, st, body[:700].replace("\n"," "))
