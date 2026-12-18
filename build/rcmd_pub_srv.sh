set -u
python3 - <<'PY'
import sqlite3, json, urllib.request

DB="/data/soft/hub/data/codeclaw-hub.db"
con=sqlite3.connect("file:"+DB+"?mode=ro", uri=True)
cur=con.cursor()
r=cur.execute("SELECT value_json FROM system_settings WHERE key='bot_management'").fetchone()
rec=json.loads(r[0])
link=[l for l in (rec.get("srv_links") or []) if l.get("id")=="srv_f76660f28719ed88"]
if not link:
    print("no srv link"); raise SystemExit
base=link[0]["base_url"].rstrip("/")
secret=link[0]["admin_secret"]
print("public srv:", base)

def call(path, method="GET", body=None):
    req=urllib.request.Request(base+path, method=method)
    req.add_header("X-MaClaw-Admin-Secret", secret)
    data=None
    if body is not None:
        data=json.dumps(body).encode(); req.add_header("Content-Type","application/json")
    try:
        with urllib.request.urlopen(req, data, timeout=25) as resp:
            return resp.status, resp.read().decode("utf-8","replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8","replace")
    except Exception as e:
        return -1, str(e)

st, body = call("/api/v1/instances")
print("instances ->", st)
try:
    v=json.loads(body)
    items = v if isinstance(v, list) else (v.get("instances") or v.get("items") or [])
    print("count:", len(items))
    for it in items:
        meta=it.get("metadata") or {}
        bid=meta.get("hub_bot_id") or ""
        print("  -", it.get("id"), repr(it.get("name")), "hub_bot_id=%s" % bid, "hub_user_id=%s" % meta.get("hub_user_id"), "tenant=%s" % meta.get("hub_tenant_id"))
except Exception as e:
    print("raw:", body[:700])
PY
