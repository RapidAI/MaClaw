import sqlite3, json, urllib.request, socket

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
        return e.code, e.read().decode("utf-8", "replace")[:800]
    except Exception as e:
        return 0, "ERR " + str(e)

for p in ["/api/admin/llm/services/diagnose", "/api/admin/hub_llm_status", "/api/admin/bots/llm", "/api/v1/bots/credits"]:
    st, body = get(p)
    print("=" * 70)
    print(p, "->", st)
    try:
        print(json.dumps(json.loads(body), ensure_ascii=False, indent=2)[:2000])
    except Exception:
        print(body[:900])

print("=" * 70)
print("DNS codegen.qianxin-inc.cn:")
try:
    print(socket.gethostbyname_ex("codegen.qianxin-inc.cn"))
except Exception as e:
    print("dns err", e)
print("DNS hub.maclaw.top:")
try:
    print(socket.gethostbyname_ex("hub.maclaw.top"))
except Exception as e:
    print("dns err", e)
