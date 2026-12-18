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
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")[:1200]
    except Exception as e:
        return 0, "ERR " + str(e)

for p in ["/api/v1/bots/assignments", "/api/v1/bots/pending", "/api/v1/bots/control-mode"]:
    st, body = get(p)
    print("=" * 70)
    print(p, "->", st)
    try:
        print(json.dumps(json.loads(body), ensure_ascii=False, indent=2)[:3000])
    except Exception:
        print(body[:2000])
