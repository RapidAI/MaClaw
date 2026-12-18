import sqlite3, json, urllib.request, re

db = r"C:\Users\ma139\.maclaw\config.db"
con = sqlite3.connect("file:%s?mode=ro" % db.replace("\\", "/"), uri=True)
con.text_factory = str
cfg = {k: v for k, v, _ in con.execute('select key, value_json, updated_at from config_entries')}
con.close()
hub = json.loads(cfg["remote_hub_url"]).strip('"')
tok = json.loads(cfg["remote_viewer_token"]).strip('"')

def get(path, raw=False):
    req = urllib.request.Request(hub + path, headers={"Authorization": "Bearer " + tok, "Accept": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            body = r.read().decode("utf-8", "replace")
            return r.status, body
    except Exception as e:
        return 0, "ERR " + str(e)

st, body = get("/api/v1/bots/conversation?after=9440")
print("conversation status", st, "len", len(body))
try:
    data = json.loads(body)
except Exception:
    print(body[:2000]); raise SystemExit

def walk(o, path=""):
    if isinstance(o, dict):
        if o.get("requestId", "").startswith("desktop-bot-mxmzbeg2") or o.get("id","").startswith("m-mxmzbeg2"):
            print("=== MATCH", path)
            print(json.dumps(o, ensure_ascii=False, indent=2)[:4000])
        for k, v in o.items():
            walk(v, path + "/" + str(k))
    elif isinstance(o, list):
        for i, v in enumerate(o):
            walk(v, path + "[%d]" % i)

walk(data)
if isinstance(data, dict):
    print("top keys:", list(data.keys()))
    msgs = data.get("messages") or data.get("items") or []
    print("message count:", len(msgs))
    for m in msgs[-8:]:
        print("---", m.get("id"), m.get("role"), repr(str(m.get("content"))[:120]), {k: v for k, v in m.items() if k not in ("content",)})
